package text

import (
	"slices"
	"unicode/utf8"
)

// InvalidateParagraphs marks [startPara, endPara) dirty so those paragraphs re-shape
// lazily on their next visible window or query without touching Fenwick estimates.
func (d *DocLayout) InvalidateParagraphs(startPara, endPara int) {
	if d == nil || len(d.paras) == 0 {
		return
	}
	startPara = max(startPara, 0)
	endPara = min(endPara, len(d.paras))
	if startPara >= endPara {
		return
	}
	widthStale := false
	for p := startPara; p < endPara; p++ {
		pl := &d.paras[p]
		if pl.shaped {
			d.shapedCount--
			delete(d.shapedSet, p)
			if pl.width >= d.width && d.width > 0 {
				widthStale = true
			}
			pl.shaped = false
		}
		pl.dirty = true
		pl.editLayout = nil
	}
	if widthStale {
		d.recomputeWidth()
	}
	d.materialized = nil
}

func diffUTF8Strings(oldText, newText string) (byteOff, delLen int, insert string, changed bool) {
	if oldText == newText {
		return 0, 0, "", false
	}
	nOld, nNew := len(oldText), len(newText)
	limit := min(nOld, nNew)
	pref := 0
	const chunk = 4096
	for pref+chunk <= limit && oldText[pref:pref+chunk] == newText[pref:pref+chunk] {
		pref += chunk
	}
	for pref < limit && oldText[pref] == newText[pref] {
		pref++
	}
	for pref > 0 && ((pref < nOld && !utf8.RuneStart(oldText[pref])) || (pref < nNew && !utf8.RuneStart(newText[pref]))) {
		pref--
	}

	maxSuff := min(nOld-pref, nNew-pref)
	suff := 0
	for suff+chunk <= maxSuff && oldText[nOld-suff-chunk:nOld-suff] == newText[nNew-suff-chunk:nNew-suff] {
		suff += chunk
	}
	for suff < maxSuff && oldText[nOld-1-suff] == newText[nNew-1-suff] {
		suff++
	}
	for suff > 0 && (!utf8.RuneStart(oldText[nOld-suff]) || !utf8.RuneStart(newText[nNew-suff])) {
		suff--
	}

	return pref, nOld - pref - suff, newText[pref : nNew-suff], true
}

// ApplyStringDiff incrementally updates an owned Source from oldText to newText
// via a UTF-8 safe prefix-suffix diff so single-paragraph edits avoid rebuilding
// the entire DocLayout, Fenwick index, or unaffected shaped paragraphs.
func (d *DocLayout) ApplyStringDiff(oldText, newText string) bool {
	if d == nil || !d.ownsSource {
		return false
	}
	if d.src == nil || d.src.ByteLen() != len(oldText) {
		d.src = NewSource(newText)
		d.materialized = nil
		d.initFromSource()
		return true
	}
	off, delLen, ins, changed := diffUTF8Strings(oldText, newText)
	if !changed {
		return false
	}
	d.src.Edit(off, delLen, ins)
	d.SyncSource()
	return true
}

// SyncSourceDelta queries any pending dirty paragraph range since d's last synced
// Source version via Source.DirtyRangeSince (non-destructive, safe for multiple
// DocLayout consumers), updates estimates and the Fenwick tree in O(delta + log P)
// for same-paragraph-count edits (or splices on splits/merges), and returns the
// affected paragraph range.
func (d *DocLayout) SyncSourceDelta() (startPara, oldEndPara, newEndPara int, changed bool) {
	if d == nil || d.src == nil {
		return 0, 0, 0, false
	}
	if d.sys != nil && d.sys.Generation() != d.gen {
		oldLen := len(d.paras)
		d.refreshMetrics()
		d.reestimateAll()
		d.materialized = nil
		return 0, oldLen, len(d.paras), true
	}
	if d.srcVersion == d.src.Version() {
		return 0, 0, 0, false
	}
	startPara, oldEndPara, newEndPara, ok := d.src.DirtyRangeSince(d.srcVersion)
	if !ok {
		oldLen := len(d.paras)
		d.materialized = nil
		d.initFromSource()
		return 0, oldLen, len(d.paras), true
	}
	d.srcVersion = d.src.Version()
	d.materialized = nil

	oldCount := oldEndPara - startPara
	newCount := newEndPara - startPara
	if startPara < 0 || oldCount < 0 || newCount < 0 ||
		oldEndPara > len(d.paras) || newEndPara > d.src.ParagraphCount() ||
		len(d.paras)-oldCount+newCount != d.src.ParagraphCount() {
		oldLen := len(d.paras)
		d.initFromSource()
		return 0, oldLen, len(d.paras), true
	}

	widthStale := false
	deltaRunes := 0
	trackSpans := len(d.spans) > 0

	if oldCount == newCount {
		for p := startPara; p < newEndPara; p++ {
			pl := &d.paras[p]
			if trackSpans {
				deltaRunes -= pl.runeLen + 1
			}
			if pl.shaped {
				d.shapedCount--
				delete(d.shapedSet, p)
				if pl.width >= d.width && d.width > 0 {
					widthStale = true
				}
			}
			estLines, estH, rLen := d.estimateParagraph(p)
			if trackSpans {
				deltaRunes += rLen + 1
			}
			d.totalLineEst += estLines - pl.lineEst
			deltaH := estH - pl.height
			*pl = paraLayout{
				height:  estH,
				lineEst: estLines,
				runeLen: rLen,
				dirty:   true,
			}
			if deltaH != 0 {
				d.fenwickAdd(p, deltaH)
			}
		}
	} else {
		for p := startPara; p < oldEndPara; p++ {
			if trackSpans {
				deltaRunes -= d.paras[p].runeLen + 1
			}
			if d.paras[p].shaped {
				d.shapedCount--
				delete(d.shapedSet, p)
				if d.paras[p].width >= d.width && d.width > 0 {
					widthStale = true
				}
			}
			d.totalLineEst -= d.paras[p].lineEst
		}
		if paraDelta := newCount - oldCount; paraDelta != 0 && len(d.shapedSet) > 0 {
			shifted := make(map[int]struct{}, len(d.shapedSet))
			for k := range d.shapedSet {
				if k >= oldEndPara {
					shifted[k+paraDelta] = struct{}{}
				} else {
					shifted[k] = struct{}{}
				}
			}
			d.shapedSet = shifted
		}
		rep := make([]paraLayout, newCount)
		for i := 0; i < newCount; i++ {
			estLines, estH, rLen := d.estimateParagraph(startPara + i)
			if trackSpans {
				deltaRunes += rLen + 1
			}
			rep[i] = paraLayout{
				height:  estH,
				lineEst: estLines,
				runeLen: rLen,
				dirty:   true,
			}
			d.totalLineEst += estLines
		}
		d.paras = slices.Replace(d.paras, startPara, oldEndPara, rep...)
		d.rebuildFenwick()
	}

	if trackSpans && deltaRunes != 0 && newEndPara < len(d.paras) && len(d.shapedSet) > 0 {
		if lastSpanEnd := d.spans[len(d.spans)-1].End; lastSpanEnd > 0 {
			editStartRune, _ := d.src.ParagraphRuneRange(startPara)
			if editStartRune < lastSpanEnd {
				limitRune := lastSpanEnd + max(deltaRunes, 0)
				if limitRune > 0 {
					lastAffected := d.src.ParagraphAtRune(min(limitRune-1, d.src.RuneLen()))
					if lastAffected >= newEndPara {
						var toDrop []int
						for p := range d.shapedSet {
							if p >= newEndPara && p <= lastAffected {
								toDrop = append(toDrop, p)
							}
						}
						for _, p := range toDrop {
							pl := &d.paras[p]
							if pl.shaped {
								d.shapedCount--
								if pl.width >= d.width && d.width > 0 {
									widthStale = true
								}
								pl.shaped = false
							}
							delete(d.shapedSet, p)
							pl.dirty = true
							pl.editLayout = nil
						}
					}
				}
			}
		}
	}

	if widthStale {
		d.recomputeWidth()
	}
	return startPara, oldEndPara, newEndPara, true
}

// SyncSource consumes any pending dirty paragraph range from Source, updates
// estimates and the Fenwick tree in O(delta + log P), and leaves offscreen
// paragraphs unshaped.
func (d *DocLayout) SyncSource() bool {
	_, _, _, changed := d.SyncSourceDelta()
	return changed
}

func (d *DocLayout) paraShim(paraIdx int) *Layout {
	pl := &d.paras[paraIdx]
	if pl.editLayout != nil && pl.editLayout.gen == d.gen {
		return pl.editLayout
	}
	paraText := d.src.Paragraph(paraIdx)
	var p Params
	if d.styler != nil {
		ps := d.styler(paraIdx, paraText)
		defaultLang := ""
		if d.sys != nil {
			defaultLang = d.sys.Language()
		}
		p, _ = applyParagraphStyle(d.params, paraIdx, ps, defaultLang)
		if ps.Spans != nil {
			p.Spans = ps.Spans
		} else if len(d.spans) > 0 {
			rStart, rEnd := d.src.ParagraphRuneRange(paraIdx)
			if localSpans := spansIn(d.spans, rStart, rEnd); len(localSpans) > 0 {
				p.Spans = localSpans
			}
		}
	} else {
		p = d.params
		if paraIdx > 0 {
			p.Indent = 0
		}
		if len(d.spans) > 0 {
			rStart, rEnd := d.src.ParagraphRuneRange(paraIdx)
			p.Spans = spansIn(d.spans, rStart, rEnd)
		} else {
			p.Spans = nil
		}
	}
	p.Text = paraText
	pl.editLayout = &Layout{
		Params:    p,
		Runes:     []rune(paraText),
		Lines:     pl.lines,
		Width:     pl.width,
		Height:    float32(pl.height),
		gen:       d.gen,
		validUTF8: utf8.ValidString(paraText),
	}
	return pl.editLayout
}

// LineAt returns the (paraIdx, lineIdx) holding document rune index runeIdx.
func (d *DocLayout) LineAt(runeIdx int) (paraIdx, lineIdx int) {
	if d == nil || d.src == nil {
		return -1, -1
	}
	d.syncIfNeeded()
	if len(d.paras) == 0 {
		return -1, -1
	}
	runeIdx = max(0, min(runeIdx, d.src.RuneLen()))
	paraIdx = d.src.ParagraphAtRune(runeIdx)
	if paraIdx < 0 || paraIdx >= len(d.paras) {
		return -1, -1
	}
	d.ensurePara(paraIdx)
	if paraIdx >= len(d.paras) {
		return -1, -1
	}
	rStart, _ := d.src.ParagraphRuneRange(paraIdx)
	shim := d.paraShim(paraIdx)
	return paraIdx, shim.LineAt(runeIdx - rStart)
}

// CaretAt computes caret geometry (x, y, h) in document-local DIPs while shaping
// only the single paragraph containing pos.Index.
func (d *DocLayout) CaretAt(pos CaretPosition) (x, y, h float32) {
	if d == nil || d.src == nil {
		return 0, 0, 0
	}
	d.syncIfNeeded()
	if len(d.paras) == 0 {
		return 0, 0, 0
	}
	pos.Index = max(0, min(pos.Index, d.src.RuneLen()))
	paraIdx := d.src.ParagraphAtRune(pos.Index)
	if paraIdx < 0 || paraIdx >= len(d.paras) {
		return 0, 0, 0
	}
	d.ensurePara(paraIdx)
	if paraIdx >= len(d.paras) {
		return 0, 0, 0
	}
	d.maybeRealignPara(paraIdx)
	rStart, _ := d.src.ParagraphRuneRange(paraIdx)
	shim := d.paraShim(paraIdx)
	cx, cy, ch := shim.CaretAt(CaretPosition{Index: pos.Index - rStart, Affinity: pos.Affinity})
	return cx, d.ParagraphY(paraIdx) + cy, ch
}

// PositionAt hit-tests document coordinates (x, y) while shaping only the hit paragraph.
func (d *DocLayout) PositionAt(x, y float32) CaretPosition {
	if d == nil || d.src == nil {
		return CaretPosition{}
	}
	d.syncIfNeeded()
	if len(d.paras) == 0 {
		return CaretPosition{}
	}
	paraIdx := d.ParagraphAtY(y)
	if paraIdx < 0 || paraIdx >= len(d.paras) {
		return CaretPosition{}
	}
	d.ensurePara(paraIdx)
	if paraIdx >= len(d.paras) {
		return CaretPosition{}
	}
	d.maybeRealignPara(paraIdx)
	paraY := d.ParagraphY(paraIdx)
	shim := d.paraShim(paraIdx)
	localPos := shim.PositionAt(x, y-paraY)
	rStart, _ := d.src.ParagraphRuneRange(paraIdx)
	return CaretPosition{Index: rStart + localPos.Index, Affinity: localPos.Affinity}
}

// AppendLineRangeRects appends visual highlight rectangles for document rune range
// [start, end) on (paraIdx, lineIdx), shifted by paraY in DIPs.
func (d *DocLayout) AppendLineRangeRects(dst []Rect, paraIdx, lineIdx int, paraY float32, start, end int) []Rect {
	if d == nil || d.src == nil || paraIdx < 0 || paraIdx >= len(d.paras) {
		return dst
	}
	pl := &d.paras[paraIdx]
	if lineIdx < 0 || lineIdx >= len(pl.lines) {
		return dst
	}
	rStart, _ := d.src.ParagraphRuneRange(paraIdx)
	shim := d.paraShim(paraIdx)
	prev := len(dst)
	dst = shim.AppendLineRangeRects(dst, lineIdx, start-rStart, end-rStart)
	if paraY != 0 {
		for k := prev; k < len(dst); k++ {
			dst[k].Y += paraY
		}
	}
	return dst
}

// AppendSelection appends visual selection rectangles for document rune range [start, end)
// restricted to paragraphs intersecting [y0, y1) (or all selected paragraphs when y1 <= y0).
func (d *DocLayout) AppendSelection(dst []Rect, start, end int, y0, y1 float32) []Rect {
	if d == nil || d.src == nil {
		return dst
	}
	if start > end {
		start, end = end, start
	}
	if start == end {
		return dst
	}
	d.syncIfNeeded()
	if len(d.paras) == 0 {
		return dst
	}
	pStart := d.src.ParagraphAtRune(start)
	pEnd := d.src.ParagraphAtRune(end)
	if y1 > y0 {
		d.EnsureWindow(y0, y1)
		if len(d.paras) == 0 {
			return dst
		}
		wy0 := d.ParagraphAtY(y0)
		wy1 := d.ParagraphAtY(y1)
		pStart = max(pStart, wy0)
		pEnd = min(pEnd, wy1)
	}
	pStart = max(pStart, 0)
	pEnd = min(pEnd, len(d.paras)-1)
	if pStart > pEnd {
		return dst
	}
	curY := d.fenwickSum(pStart)
	for p := pStart; p <= pEnd; p++ {
		if p >= len(d.paras) {
			break
		}
		paraY := float32(curY)
		if y1 > y0 && paraY >= y1 {
			break
		}
		d.ensurePara(p)
		if p >= len(d.paras) {
			break
		}
		d.maybeRealignPara(p)
		pl := &d.paras[p]
		if y1 <= y0 || curY+pl.height > float64(y0) {
			rStart, rEnd := d.src.ParagraphRuneRange(p)
			localStart := max(start-rStart, 0)
			localEnd := min(end-rStart, rEnd-rStart)
			on := p < len(d.paras)-1 && end > rEnd
			shim := d.paraShim(p)
			prev := len(dst)
			dst = shim.AppendSelection(dst, localStart, localEnd, on)
			if paraY != 0 {
				for k := prev; k < len(dst); k++ {
					dst[k].Y += paraY
				}
			}
		}
		curY += pl.height
	}
	return dst
}

// MaterializeLayout builds and returns a full *Layout containing all Runes and Lines
// for legacy callers requiring whole-document Layout slices.
func (d *DocLayout) MaterializeLayout() *Layout {
	if d == nil || d.src == nil {
		return nil
	}
	if d.src.Version() != d.srcVersion {
		d.SyncSource()
	}
	curGen := uint64(0)
	if d.sys != nil {
		curGen = d.sys.Generation()
	}
	if d.materialized != nil && d.matVersion == d.srcVersion && d.matGen == curGen {
		return d.materialized
	}

	fullP := d.params
	fullP.Text = d.src.String()

	if d.sys == nil {
		runes := []rune(fullP.Text)
		d.materialized = &Layout{
			Params:    fullP,
			Runes:     runes,
			validUTF8: utf8.ValidString(fullP.Text),
		}
		d.matVersion = d.srcVersion
		d.matGen = curGen
		return d.materialized
	}
	if d.params.MaxLines > 0 {
		d.materialized = d.sys.Layout(fullP)
		d.matVersion = d.srcVersion
		d.matGen = d.sys.Generation()
		return d.materialized
	}

	// Ensure every paragraph is shaped (reusing already-shaped paragraphs).
	if (d.shapedCount < len(d.paras) || d.sys.Generation() != d.gen) && !d.sys.closed.Load() {
		if d.sys.Generation() != d.gen {
			d.refreshMetrics()
			d.reestimateAll()
		}
		if d.styler == nil {
			d.sys.mu.Lock()
			if !d.sys.closed.Load() {
				d.sys.takeAppFonts()
				if eng := d.sys.engine(); eng != nil {
					for p := range d.paras {
						if !d.paras[p].shaped || d.paras[p].dirty {
							eng.resetScratch()
							d.shapeParaLocked(p, d.src.Paragraph(p), ParagraphStyle{}, false)
						}
					}
					eng.resetScratch()
				}
			}
			d.sys.mu.Unlock()
		} else {
			type pendingPara struct {
				idx  int
				text string
				ps   ParagraphStyle
			}
			var pending []pendingPara
			for p := range d.paras {
				if !d.paras[p].shaped || d.paras[p].dirty {
					paraText := d.src.Paragraph(p)
					pending = append(pending, pendingPara{
						idx:  p,
						text: paraText,
						ps:   d.styler(p, paraText),
					})
				}
			}
			if len(pending) > 0 {
				d.sys.mu.Lock()
				if !d.sys.closed.Load() {
					d.sys.takeAppFonts()
					if eng := d.sys.engine(); eng != nil {
						for _, item := range pending {
							if item.idx < len(d.paras) && (!d.paras[item.idx].shaped || d.paras[item.idx].dirty) {
								eng.resetScratch()
								d.shapeParaLocked(item.idx, item.text, item.ps, true)
							}
						}
						eng.resetScratch()
					}
				}
				d.sys.mu.Unlock()
			}
		}
	}

	totalRunes := d.src.RuneLen()
	runes := make([]rune, 0, totalRunes)
	totalLines := 0
	for p := range d.paras {
		totalLines += len(d.paras[p].lines)
	}
	lines := make([]Line, 0, totalLines)

	var y float64
	var maxW float32
	var fonts []*Font
	for p := range d.paras {
		d.maybeRealignPara(p)
		pl := &d.paras[p]
		rStart := len(runes)
		if p > 0 {
			runes = append(runes, '\n')
			rStart = len(runes)
		}
		paraText := d.src.Paragraph(p)
		for _, r := range paraText {
			runes = append(runes, r)
		}
		paraY := float32(y)
		for i := range pl.lines {
			ln := pl.lines[i]
			ln.edit = nil
			ln.Start += rStart
			ln.End += rStart
			ln.Y += paraY
			ln.Baseline += paraY
			ln.GlyphYOffset += paraY
			ln.GlyphClusterOffset += rStart
			lines = append(lines, ln)
		}
		if pl.width > maxW {
			maxW = pl.width
		}
		y += pl.height
		fonts = appendLineFonts(fonts, pl.lines)
	}

	l := &Layout{
		Params:    fullP,
		Runes:     runes,
		Lines:     lines,
		Width:     maxW,
		Height:    float32(y),
		gen:       d.gen,
		validUTF8: utf8.ValidString(fullP.Text),
		fonts:     fonts,
	}
	d.materialized = l
	d.matVersion = d.srcVersion
	d.matGen = d.gen
	return l
}
