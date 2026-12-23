package text

import (
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	preLayoutMinBatch = 16
	docParaMinBatch   = 64
)

// ConcurrentShaping reports whether parallel text shaping across isolated worker
// engines is supported and safe on this System.
func (s *System) ConcurrentShaping() bool {
	if s == nil || s.closed.Load() {
		return false
	}
	if box := s.engBox.Load(); box != nil {
		return box.concurrent
	}
	if s.ensureEngine() == nil {
		return false
	}
	box := s.engBox.Load()
	return box != nil && box.concurrent
}

func (s *System) newWorkerSystem(uiFamily string, hasRen bool, renCopy FontRendering, lang string) *System {
	w := &System{
		id:           nextSystemID.Add(1),
		apart:        true,
		uiFamily:     uiFamily,
		rendering:    renCopy,
		hasRendering: hasRen,
		lang:         lang,
		closer:       closeWhenUnreachable,
		fonts:        map[Style]*Font{},
		layouts:      map[layoutKey]*cached{},
		marks:        map[markKey]float32{},
		pool:         &atlasPool{},
	}
	w.renderingKey.Store(packFontRendering(hasRen, renCopy))
	return w
}

func fnv1aString(s string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

func hashParams(p Params) uint64 {
	const prime64 = 1099511628211
	f32 := func(v float32) uint64 {
		return uint64(math.Float32bits(cleanFloat32(v)))
	}
	h := fnv1aString(p.Text)
	h = (h ^ f32(p.Width)) * prime64
	h = (h ^ f32(p.Indent)) * prime64
	h = (h ^ uint64(p.MaxLines)) * prime64
	h = (h ^ f32(p.Style.Size)) * prime64
	h = (h ^ uint64(p.Style.Weight)) * prime64
	h = (h ^ f32(p.Style.LineHeight)) * prime64
	h = (h ^ f32(p.Style.LetterSpacing)) * prime64
	h = (h ^ f32(p.Style.TabSize)) * prime64
	var flags uint64 = uint64(p.Align)
	if p.Style.Italic {
		flags |= 1 << 4
	}
	if p.TruncateMiddle {
		flags |= 1 << 5
	}
	if p.TruncateStart {
		flags |= 1 << 6
	}
	if p.NoWrap {
		flags |= 1 << 7
	}
	if p.RTL {
		flags |= 1 << 8
	}
	if p.KeepSpaces {
		flags |= 1 << 9
	}
	if p.NoBreakWords {
		flags |= 1 << 10
	}
	if p.Justify {
		flags |= 1 << 11
	}
	if p.Balance {
		flags |= 1 << 12
	}
	if p.Pretty {
		flags |= 1 << 13
	}
	h = (h ^ flags) * prime64
	if p.Ellipsis != "" {
		h ^= fnv1aString(p.Ellipsis)
		h *= prime64
	}
	if p.Style.Family != "" {
		h ^= fnv1aString(p.Style.Family)
		h *= prime64
	}
	if p.Style.Features != "" {
		h ^= fnv1aString(p.Style.Features)
		h *= prime64
	}
	if p.Style.Lang != "" {
		h ^= fnv1aString(p.Style.Lang)
		h *= prime64
	}
	if len(p.Spans) > 0 {
		h ^= fnv1aString(encodeSpansKey(p.Spans))
		h *= prime64
	}
	return h
}

func (s *System) batchWorkerCount() int {
	n := min(runtime.GOMAXPROCS(0), 6)
	if n < 2 {
		return 1
	}
	return n
}

func (w *System) syncWorkerConfig(uiFamily string, hasRen bool, renCopy FontRendering, lang string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed.Load() {
		return
	}
	if w.lang != lang {
		w.lang = lang
		w.gen++
		w.clearLayouts()
		clear(w.marks)
	}
	changedEngine := false
	if w.uiFamily != uiFamily {
		w.uiFamily = uiFamily
		if u, ok := w.eng.(uiFamilySetter); ok {
			u.setUIFamily(uiFamily)
		}
		w.gen++
		clear(w.fonts)
		w.clearLayouts()
		clear(w.marks)
		changedEngine = true
	}
	if w.hasRendering != hasRen || (hasRen && w.rendering != renCopy) {
		w.hasRendering = hasRen
		w.rendering = renCopy
		w.renderingKey.Store(packFontRendering(hasRen, renCopy))
		if f, ok := w.eng.(fontRenderer); ok {
			if hasRen {
				f.setFontRendering(renCopy)
			} else {
				f.setFontRendering(FontRendering{})
			}
		}
		w.gen++
		clear(w.fonts)
		w.clearLayouts()
		clear(w.marks)
		changedEngine = true
	}
	if changedEngine {
		if k, ok := w.eng.(shapingKeeper); ok {
			k.releaseShaping()
		}
	}
}

func (s *System) acquireAffinityWorkers(n int, uiFamily string, hasRen bool, renCopy FontRendering, lang string) []*System {
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	for len(s.workers) < n {
		s.workers = append(s.workers, s.newWorkerSystem(uiFamily, hasRen, renCopy, lang))
	}
	for i := range n {
		w := s.workers[i]
		if w == nil || w.closed.Load() {
			s.workers[i] = s.newWorkerSystem(uiFamily, hasRen, renCopy, lang)
			continue
		}
		w.syncWorkerConfig(uiFamily, hasRen, renCopy, lang)
	}
	s.batchWorkers = append(s.batchWorkers[:0], s.workers[:n]...)
	s.hasWorkers.Store(true)
	return s.batchWorkers
}

func (s *System) releaseWorkerShaping() {
	if s == nil || !s.hasWorkers.Load() {
		return
	}
	s.batchRunMu.Lock()
	defer s.batchRunMu.Unlock()
	s.workerMu.Lock()
	for _, w := range s.workers {
		if w != nil && !w.closed.Load() {
			w.mu.Lock()
			if !w.closed.Load() {
				if k, ok := w.eng.(shapingKeeper); ok {
					k.releaseShaping()
				}
				if f, ok := w.eng.(fontForgetter); ok {
					f.releaseFonts()
				}
			}
			w.mu.Unlock()
		}
	}
	s.workerMu.Unlock()
}

// endFrameWorkers runs end-of-frame shaping and font maintenance on persistent
// batch workers outside s.mu (preserving batchRunMu -> workerMu -> w.mu and
// batchRunMu -> s.pool.mu lock ordering) and evicts any trimmed worker Fonts
// from s.pool rather than workers' dummy pool.
func (s *System) endFrameWorkers() {
	if s == nil || !s.hasWorkers.Load() {
		return
	}
	s.batchRunMu.Lock()
	defer s.batchRunMu.Unlock()
	var allEvicted []*Font
	s.workerMu.Lock()
	for _, w := range s.workers {
		if w == nil || w.closed.Load() {
			continue
		}
		w.mu.Lock()
		if !w.closed.Load() {
			if k, ok := w.eng.(shapingKeeper); ok {
				k.endFrame()
			}
			if f, ok := w.eng.(fontForgetter); ok {
				f.releaseFonts()
				if f.fontCount() > maxFonts {
					if trimmer, ok := w.eng.(fontTrimmer); ok {
						evicted := trimmer.trimFonts(3 * maxFonts / 4)
						if len(evicted) > 0 {
							gone := make(map[*Font]struct{}, len(evicted))
							for _, ef := range evicted {
								gone[ef] = struct{}{}
							}
							for k, wf := range w.fonts {
								if _, ok := gone[wf]; ok {
									delete(w.fonts, k)
								}
							}
							allEvicted = append(allEvicted, evicted...)
						}
					} else {
						clear(w.fonts)
						f.forgetFonts()
					}
				}
			}
		}
		w.mu.Unlock()
	}
	s.workerMu.Unlock()
	if len(allEvicted) > 0 && s.pool != nil {
		s.pool.mu.Lock()
		s.pool.deleteFontEntriesLocked(allEvicted)
		s.pool.mu.Unlock()
	}
}

// forgetWorkers clears shaping, font, and layout caches on persistent batch
// workers outside s.mu (matching ReleaseShaping and TrimMemory lock ordering).
func (s *System) forgetWorkers() {
	if s == nil || !s.hasWorkers.Load() {
		return
	}
	s.batchRunMu.Lock()
	defer s.batchRunMu.Unlock()
	s.workerMu.Lock()
	for _, w := range s.workers {
		if w == nil || w.closed.Load() {
			continue
		}
		w.mu.Lock()
		if !w.closed.Load() {
			w.clearLayouts()
			clear(w.marks)
			clear(w.fonts)
			if k, ok := w.eng.(shapingKeeper); ok {
				k.releaseShaping()
			}
			if f, ok := w.eng.(fontForgetter); ok {
				f.forgetFonts()
				f.releaseFonts()
			}
		}
		w.mu.Unlock()
	}
	s.workerMu.Unlock()
}

func (s *System) closeWorkers() {
	s.batchRunMu.Lock()
	defer s.batchRunMu.Unlock()
	s.workerMu.Lock()
	ws := s.workers
	s.workers = nil
	s.batchWorkers = nil
	s.hasWorkers.Store(false)
	s.workerMu.Unlock()
	for _, w := range ws {
		if w != nil {
			w.closeEngine()
		}
	}
}

// PreLayoutBatch warms s's layout cache in parallel for uncached Params when at
// least preLayoutMinBatch unique misses exist and concurrent shaping is supported.
func (s *System) PreLayoutBatch(params []Params) {
	if s == nil || len(params) < preLayoutMinBatch || s.closed.Load() || !s.ConcurrentShaping() {
		return
	}

	s.batchRunMu.Lock()
	defer s.batchRunMu.Unlock()

	s.mu.Lock()
	if s.closed.Load() || s.hasPrivateFonts {
		s.mu.Unlock()
		return
	}
	s.takeAppFonts()
	uiFamily := s.uiFamily
	hasRen := s.hasRendering
	renCopy := s.rendering
	lang := s.lang
	gen := s.gen

	if s.batchMissSeen == nil {
		s.batchMissSeen = make(map[uint64]int, 64)
	} else {
		clear(s.batchMissSeen)
	}
	misses := s.batchMisses[:0]
	missHashes := s.batchMissHashes[:0]
	for i := range params {
		p := sanitizeParams(params[i])
		if p.Text == "" {
			continue
		}
		pk := paramsKey(&p)
		if _, ok := s.layouts[pk]; ok {
			continue
		}
		if p.Width > 0 {
			if uc, ok := s.layouts[unwrappedKey(pk)]; ok && alike(&uc.layout, p) {
				continue
			}
		}
		h := hashParams(p)
		if first, dup := s.batchMissSeen[h]; dup {
			matched := false
			for j := first; j < len(misses); j++ {
				if missHashes[j] == h && misses[j].Equal(p) {
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		} else {
			s.batchMissSeen[h] = len(misses)
		}
		misses = append(misses, cloneParamsStrings(p, true))
		missHashes = append(missHashes, h)
	}
	s.batchMisses = misses
	s.batchMissHashes = missHashes
	clear(s.batchMissSeen)
	s.mu.Unlock()

	nMiss := len(misses)
	if nMiss < preLayoutMinBatch {
		clear(misses)
		s.batchMisses = misses[:0]
		return
	}

	nWorkers := min(s.batchWorkerCount(), max((nMiss+23)/24, 1))
	if nWorkers < 2 {
		for i := range misses {
			s.LayoutFrom(nil, misses[i])
		}
		clear(misses)
		s.batchMisses = misses[:0]
		return
	}

	if cap(s.batchResults) < nMiss {
		s.batchResults = make([]*cached, nMiss)
	}
	results := s.batchResults[:nMiss]
	clear(results)

	for len(s.batchBuckets) < nWorkers {
		s.batchBuckets = append(s.batchBuckets, nil)
	}
	buckets := s.batchBuckets[:nWorkers]
	for i := range buckets {
		buckets[i] = buckets[i][:0]
	}
	for i := range misses {
		shard := int(fnv1aString(misses[i].Text) % uint64(nWorkers))
		buckets[shard] = append(buckets[shard], i)
	}

	workers := s.acquireAffinityWorkers(nWorkers, uiFamily, hasRen, renCopy, lang)
	var wg sync.WaitGroup
	firstBucket := -1
	for wi := range workers {
		shard := buckets[wi]
		if len(shard) == 0 {
			continue
		}
		if firstBucket < 0 {
			firstBucket = wi
			continue
		}
		w := workers[wi]
		wg.Add(1)
		go func(w *System, shard []int) {
			defer wg.Done()
			w.takeAppFonts()
			for _, idx := range shard {
				c := w.layout(misses[idx])
				c.bytes = layoutBytes(c)
				results[idx] = c
			}
			if eng := w.eng; eng != nil {
				eng.resetScratch()
			}
		}(w, shard)
	}
	if firstBucket >= 0 {
		w := workers[firstBucket]
		w.takeAppFonts()
		for _, idx := range buckets[firstBucket] {
			c := w.layout(misses[idx])
			c.bytes = layoutBytes(c)
			results[idx] = c
		}
		if eng := w.eng; eng != nil {
			eng.resetScratch()
		}
	}
	wg.Wait()

	s.mu.Lock()
	if !s.closed.Load() && s.gen == gen {
		s.made += uint64(nMiss)
		for _, c := range results {
			if c == nil {
				continue
			}
			ck := paramsKey(&c.layout.Params)
			if _, exists := s.layouts[ck]; exists {
				continue
			}
			if c.bytes <= maxLayoutBytes || c.bytes <= maxLargeLayoutBytes && s.roomBesideLive(c.bytes) {
				for s.oldest != nil && (s.overLayoutBudget(c.bytes) || len(s.layouts) >= maxLayouts) {
					s.removeLayout(s.oldest)
				}
				c.layout.gen = gen
				c.layout.inCache = true
				s.layouts[ck] = c
				s.layoutBytes += c.bytes
				s.useLayout(c)
			}
		}
	}
	s.mu.Unlock()

	clear(results)
	s.batchResults = results[:0]
	clear(misses)
	s.batchMisses = misses[:0]
}

type docParaJob struct {
	idx       int
	text      string
	spans     []Span
	style     ParagraphStyle
	hasStyle  bool
	continues bool
}

type docParaResult struct {
	lines       []Line
	width       float32
	y           float32
	box         float32
	align       Align
	marginLeft  float32
	marginRight float32
	indent      float32
	runes       int
}

// preShapeParagraphs shapes uncached DocLayout paragraphs in parallel across isolated worker engines.
func (d *DocLayout) preShapeParagraphs(todo []int) {
	if len(todo) < docParaMinBatch || d.sys == nil || d.sys.closed.Load() || !d.sys.ConcurrentShaping() {
		return
	}
	d.sys.mu.Lock()
	if d.sys.closed.Load() || d.sys.hasPrivateFonts {
		d.sys.mu.Unlock()
		return
	}
	d.sys.takeAppFonts()
	d.sys.mu.Unlock()

	startSrcVer := d.srcVersion
	startGen := d.gen
	jobs := make([]docParaJob, 0, len(todo))
	hasStyler := d.styler != nil
	for _, p := range todo {
		if p < 0 || p >= len(d.paras) || d.src.Version() != startSrcVer {
			break
		}
		paraText := d.src.Paragraph(p)
		var (
			ps        ParagraphStyle
			paraSpans []Span
		)
		if hasStyler {
			ps = d.styler(p, paraText)
			if d.src.Version() != startSrcVer || d.srcVersion != startSrcVer || d.gen != startGen {
				return
			}
			paraSpans = ps.Spans
		}
		if paraSpans == nil && len(d.spans) > 0 {
			rStart, rEnd := d.src.ParagraphRuneRange(p)
			paraSpans = spansIn(d.spans, rStart, rEnd)
		}
		jobs = append(jobs, docParaJob{
			idx:       p,
			text:      paraText,
			spans:     paraSpans,
			style:     ps,
			hasStyle:  hasStyler,
			continues: p < len(d.paras)-1,
		})
	}
	if len(jobs) < docParaMinBatch || d.src.Version() != startSrcVer || d.srcVersion != startSrcVer || d.gen != startGen {
		return
	}

	d.sys.batchRunMu.Lock()
	defer d.sys.batchRunMu.Unlock()
	d.sys.mu.Lock()
	if d.sys.closed.Load() || d.sys.hasPrivateFonts {
		d.sys.mu.Unlock()
		return
	}
	d.sys.takeAppFonts()
	uiFamily := d.sys.uiFamily
	hasRen := d.sys.hasRendering
	renCopy := d.sys.rendering
	lang := d.sys.lang
	d.sys.mu.Unlock()

	nWorkers := min(d.sys.batchWorkerCount(), max((len(jobs)+15)/16, 1))
	if nWorkers < 2 {
		return
	}
	baseParams := d.params
	if baseParams.Style.Lang == "" {
		baseParams.Style.Lang = lang
	}

	workers := d.sys.acquireAffinityWorkers(nWorkers, uiFamily, hasRen, renCopy, lang)
	res := make([]docParaResult, len(jobs))
	var next atomic.Uint32
	var wg sync.WaitGroup
	wg.Add(len(workers))
	for wi := range workers {
		w := workers[wi]
		go func() {
			defer wg.Done()
			w.takeAppFonts()
			eng := w.engine()
			if eng == nil {
				return
			}
			defer eng.resetScratch()
			baseM := metricsOf(w.font(baseParams.Style), baseParams.Style)
			for {
				ji := int(next.Add(1) - 1)
				if ji >= len(jobs) {
					return
				}
				eng.resetScratch()
				jb := jobs[ji]
				var (
					wp Params
					m  lineMetrics
				)
				if jb.hasStyle {
					var changed bool
					wp, changed = applyParagraphStyle(baseParams, jb.idx, jb.style, lang)
					if changed {
						m = metricsOf(w.font(wp.Style), wp.Style)
					} else {
						m = baseM
					}
				} else {
					wp = baseParams
					wp.Text = ""
					if jb.idx > 0 {
						wp.Indent = 0
					}
					m = baseM
				}
				if wp.Style.TabSize > 0 && strings.ContainsRune(jb.text, '\t') {
					wp.Style.tabStop = w.tabStop(wp.Style)
				}
				paraRunes := []rune(jb.text)
				var y float32
				lines, _ := w.paragraph(nil, wp, jb.spans, paraRunes, 0, len(paraRunes), 0, jb.continues, m, &y)

				indent := float32(0)
				if jb.idx == 0 || (jb.hasStyle && jb.style.Indent != 0) {
					indent = max(wp.Indent, 0)
				}
				var paraW float32
				for li := range lines {
					lw := lines[li].Width
					if li == 0 {
						lw += indent
					}
					if lw > paraW {
						paraW = lw
					}
				}
				box := wp.Width
				if box <= 0 {
					availW := d.width
					if jb.hasStyle {
						availW = max(d.width-jb.style.MarginLeft-jb.style.MarginRight, 0)
					}
					box = max(availW, paraW)
				}
				justify := wp.Justify && wp.Width > 0 && !wp.NoWrap
				for li := range lines {
					alignIdx := 1
					if (jb.idx == 0 || (jb.hasStyle && jb.style.Indent != 0)) && li == 0 {
						alignIdx = 0
					}
					last := li == len(lines)-1
					if alignLine(&lines[li], paraRunes, wp, alignIdx, box, indent, justify, last) {
						lw := lines[li].Width
						if li == 0 {
							lw += indent
						}
						if lw > paraW {
							paraW = lw
						}
					}
				}
				var marginLeft, marginRight float32
				if jb.hasStyle {
					y, paraW = shiftStyledLines(lines, jb.style, y, paraW)
					marginLeft = jb.style.MarginLeft
					marginRight = jb.style.MarginRight
				}
				res[ji] = docParaResult{
					lines:       lines,
					width:       paraW,
					y:           y,
					box:         box,
					align:       wp.Align,
					marginLeft:  marginLeft,
					marginRight: marginRight,
					indent:      indent,
					runes:       len(paraRunes),
				}
			}
		}()
	}
	wg.Wait()

	if d.src.Version() != startSrcVer || d.srcVersion != startSrcVer || d.gen != startGen {
		return
	}
	for ji, jb := range jobs {
		if jb.idx < 0 || jb.idx >= len(d.paras) {
			continue
		}
		r := res[ji]
		pl := &d.paras[jb.idx]
		oldEst := pl.lineEst
		if !pl.shaped {
			d.shapedCount++
			d.markShaped(jb.idx)
		}
		pl.lines = r.lines
		pl.height = float64(r.y)
		pl.width = r.width
		pl.alignedBox = r.box
		pl.align = r.align
		pl.marginLeft = r.marginLeft
		pl.marginRight = r.marginRight
		pl.indent = r.indent
		pl.lineEst = len(r.lines)
		pl.runeLen = r.runes
		pl.shaped = true
		pl.dirty = false
		pl.gen = d.nextParaGen()
		pl.editLayout = nil
		d.totalLineEst += len(r.lines) - oldEst
		if r.width > d.width {
			d.width = r.width
		}
		d.shapeOps++
	}
	d.sys.mu.Lock()
	d.sys.made += uint64(len(jobs))
	d.sys.mu.Unlock()
	d.rebuildFenwick()
}
