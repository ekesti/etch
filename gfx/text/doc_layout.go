package text

import (
	"slices"
	"strings"
)

// ParagraphStyle customizes typography, spacing, wrapping, margins, and inline
// spans for an individual paragraph shaped lazily by DocLayout. Zero fields
// inherit the DocLayout's base Params / Style.
type ParagraphStyle struct {
	Style       Style
	Indent      float32
	MarginLeft  float32
	MarginRight float32
	SpaceBefore float32
	SpaceAfter  float32
	Align       Align
	NoWrap      bool
	Spans       []Span
}

// ParagraphStyler supplies optional per-paragraph styling lazily when DocLayout
// shapes paragraph paraIdx. Callers only pay for paragraphs actually shaped.
type ParagraphStyler func(paraIdx int, paraText string) ParagraphStyle

type paraLayout struct {
	lines       []Line
	height      float64
	width       float32
	alignedBox  float32
	align       Align
	marginLeft  float32
	marginRight float32
	indent      float32
	lineEst     int
	runeLen     int
	shaped      bool
	dirty       bool
	gen         uint64
	editLayout  *Layout
}

// DocLayout is a lazy, viewport-only paragraph layout engine backed by a Source
// and a Fenwick tree (Binary Indexed Tree) over per-paragraph heights.
// Unshaped paragraphs use O(1) deterministic height estimates and are only shaped
// when their Y bounds intersect EnsureWindow / ForEachVisibleLine.
type DocLayout struct {
	sys          *System
	src          *Source
	ownsSource   bool
	params       Params
	spans        []Span
	styler       ParagraphStyler
	gen          uint64
	paraGen      uint64
	srcVersion   uint64
	metrics      lineMetrics
	lineHeight   float32
	paras        []paraLayout
	bit          []float64 // 1-indexed Fenwick tree over paras[i].height
	totalLineEst int
	width        float32
	shapeOps     uint64
	shapedCount  int
	shapedSet    map[int]struct{}
	materialized *Layout
	matVersion   uint64
	matGen       uint64
	runeScratch  []rune
	fontScratch  []*Font
}

// NewDocLayout constructs a lazy DocLayout backed by src (or seeded from params.Text when src == nil).
func NewDocLayout(sys *System, params Params, src *Source) *DocLayout {
	owns := false
	if src == nil {
		src = NewSource(params.Text)
		owns = true
	}
	storedParams := sanitizeParams(params)
	storedParams.Text = ""
	storedParams.Spans = cloneSpans(storedParams.Spans)
	d := &DocLayout{
		sys:        sys,
		src:        src,
		ownsSource: owns,
		params:     storedParams,
		spans:      storedParams.Spans,
	}
	d.refreshMetrics()
	d.initFromSource()
	return d
}

// Source returns the underlying Source buffer.
func (d *DocLayout) Source() *Source {
	if d == nil {
		return nil
	}
	return d.src
}

// SetSource rebinds d to src and re-initializes the Fenwick height index lazily.
func (d *DocLayout) SetSource(src *Source) {
	if d == nil {
		return
	}
	if src != nil && d.src == src {
		return
	}
	if src == nil {
		src = NewSource("")
		d.ownsSource = true
	} else {
		d.ownsSource = false
	}
	d.src = src
	d.materialized = nil
	d.initFromSource()
}

// Params returns the layout parameters (with Text cleared; read text via Source()).
func (d *DocLayout) Params() Params {
	if d == nil {
		return Params{}
	}
	return d.params
}

// SetParams updates layout formatting parameters and invalidates shaped paragraphs lazily.
func (d *DocLayout) SetParams(p Params) {
	if d == nil {
		return
	}
	if p.Text != "" && d.ownsSource {
		d.ApplyStringDiff(d.src.String(), p.Text)
	}
	p = sanitizeParams(p)
	p.Text = ""
	if d.params.Equal(p) && (d.sys == nil || d.gen == d.sys.Generation()) {
		return
	}
	p.Spans = cloneSpans(p.Spans)
	d.params = p
	d.spans = p.Spans
	d.materialized = nil
	d.refreshMetrics()
	d.reestimateAll()
}

// SetParagraphStyler installs an optional lazy per-paragraph styler callback and
// invalidates cached paragraph shapes without eagerly invoking fn.
func (d *DocLayout) SetParagraphStyler(fn ParagraphStyler) {
	if d == nil {
		return
	}
	if d.styler == nil && fn == nil {
		return
	}
	d.styler = fn
	d.materialized = nil
	d.reestimateAll()
}

// Version returns the latest synced Source version.
func (d *DocLayout) Version() uint64 {
	if d == nil || d.src == nil {
		return 0
	}
	return d.srcVersion
}

// ParagraphCount returns the number of paragraphs tracked by d.
func (d *DocLayout) ParagraphCount() int {
	if d == nil {
		return 0
	}
	return len(d.paras)
}

// ShapedCount returns how many paragraphs are currently shaped in memory.
func (d *DocLayout) ShapedCount() int {
	if d == nil {
		return 0
	}
	return d.shapedCount
}

// ShapeOps returns the cumulative number of paragraph shaping calls performed.
func (d *DocLayout) ShapeOps() uint64 {
	if d == nil {
		return 0
	}
	return d.shapeOps
}

// Width returns the maximum shaped line width in DIPs observed so far.
func (d *DocLayout) Width() float32 {
	if d == nil {
		return 0
	}
	return d.width
}

// CachedSize returns the currently cached width and Fenwick total height in DIPs
// without syncing pending Source edits or shaping additional paragraphs.
func (d *DocLayout) CachedSize() (w, h float32) {
	if d == nil {
		return 0, 0
	}
	if len(d.paras) == 0 {
		return d.width, 0
	}
	return d.width, float32(d.fenwickSum(len(d.paras)))
}

// TotalHeight returns the total document height in DIPs in O(log P).
func (d *DocLayout) TotalHeight() float32 {
	if d == nil || len(d.paras) == 0 {
		return 0
	}
	return float32(d.fenwickSum(len(d.paras)))
}

// LineCountEstimate returns the estimated (and shaped where available) total line count.
func (d *DocLayout) LineCountEstimate() int {
	if d == nil {
		return 0
	}
	return d.totalLineEst
}

// ParagraphY returns the starting Y coordinate in DIPs of paragraph i in O(log P).
func (d *DocLayout) ParagraphY(i int) float32 {
	if d == nil || i <= 0 || len(d.paras) == 0 {
		return 0
	}
	if i > len(d.paras) {
		i = len(d.paras)
	}
	return float32(d.fenwickSum(i))
}

// ParagraphHeight returns the current height (shaped or estimated) of paragraph i in DIPs.
func (d *DocLayout) ParagraphHeight(paraIdx int) float32 {
	if d == nil || paraIdx < 0 || paraIdx >= len(d.paras) {
		return 0
	}
	return float32(d.paras[paraIdx].height)
}

// ParagraphShaped reports whether paragraph paraIdx currently holds an up-to-date shape.
func (d *DocLayout) ParagraphShaped(paraIdx int) bool {
	if d == nil || paraIdx < 0 || paraIdx >= len(d.paras) {
		return false
	}
	pl := &d.paras[paraIdx]
	return pl.shaped && !pl.dirty
}

func (d *DocLayout) nextParaGen() uint64 {
	d.paraGen++
	if d.paraGen == 0 {
		d.paraGen = 1
	}
	return d.paraGen
}

// ParagraphGen returns a monotonic generation counter for paragraph paraIdx's
// current shaped lines, or 0 if out of range, unshaped, or dirty.
func (d *DocLayout) ParagraphGen(paraIdx int) uint64 {
	if d == nil || paraIdx < 0 || paraIdx >= len(d.paras) {
		return 0
	}
	pl := &d.paras[paraIdx]
	if !pl.shaped || pl.dirty {
		return 0
	}
	return pl.gen
}

// ParagraphAtY binary-lifts the Fenwick tree in O(log P) to find the paragraph containing y.
func (d *DocLayout) ParagraphAtY(y float32) int {
	n := len(d.paras)
	if n == 0 || y <= 0 {
		return 0
	}
	target := float64(y)
	idx := 0
	var acc float64
	bitMask := 1
	for bitMask<<1 <= n {
		bitMask <<= 1
	}
	for ; bitMask > 0; bitMask >>= 1 {
		next := idx + bitMask
		if next <= n && acc+d.bit[next] <= target {
			idx = next
			acc += d.bit[next]
		}
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func (d *DocLayout) refreshMetrics() {
	if d.sys != nil {
		a, desc, lh := d.sys.Metrics(d.params.Style)
		d.metrics = lineMetrics{ascent: a, descent: desc, lineHeight: lh}
		d.lineHeight = lh
		d.gen = d.sys.Generation()
	} else {
		d.metrics = metricsOf(nil, d.params.Style)
		d.lineHeight = d.metrics.lineHeight
	}
	if d.lineHeight <= 0 {
		d.lineHeight = d.params.Style.FontSize()
	}
}

func (d *DocLayout) markShaped(p int) {
	if d.shapedSet == nil {
		d.shapedSet = make(map[int]struct{})
	}
	d.shapedSet[p] = struct{}{}
}

func (d *DocLayout) recomputeWidth() {
	var maxW float32
	for p := range d.shapedSet {
		if p >= 0 && p < len(d.paras) && d.paras[p].shaped && !d.paras[p].dirty {
			if w := d.paras[p].width; w > maxW {
				maxW = w
			}
		}
	}
	d.width = maxW
}

func (d *DocLayout) initFromSource() {
	if d.src == nil {
		d.paras = nil
		d.bit = nil
		d.totalLineEst = 0
		d.width = 0
		d.shapedCount = 0
		clear(d.shapedSet)
		return
	}
	n := d.src.ParagraphCount()
	d.paras = make([]paraLayout, n)
	d.totalLineEst = 0
	d.width = 0
	d.shapedCount = 0
	clear(d.shapedSet)
	for i := 0; i < n; i++ {
		estLines, estH, rLen := d.estimateParagraph(i)
		d.paras[i] = paraLayout{
			height:  estH,
			lineEst: estLines,
			runeLen: rLen,
			dirty:   true,
		}
		d.totalLineEst += estLines
	}
	d.srcVersion = d.src.Version()
	d.rebuildFenwick()
}

func (d *DocLayout) reestimateAll() {
	if d.src == nil {
		return
	}
	n := d.src.ParagraphCount()
	if len(d.paras) != n {
		d.initFromSource()
		return
	}
	d.totalLineEst = 0
	d.width = 0
	d.shapedCount = 0
	clear(d.shapedSet)
	for i := 0; i < n; i++ {
		estLines, estH, rLen := d.estimateParagraph(i)
		d.paras[i] = paraLayout{
			height:  estH,
			lineEst: estLines,
			runeLen: rLen,
			dirty:   true,
		}
		d.totalLineEst += estLines
	}
	d.srcVersion = d.src.Version()
	d.rebuildFenwick()
}

func (d *DocLayout) estimateParagraph(i int) (estLines int, estH float64, runeLen int) {
	bStart, bEnd := d.src.ParagraphByteRange(i)
	rStart, rEnd := d.src.ParagraphRuneRange(i)
	bLen := bEnd - bStart
	rLen := rEnd - rStart
	lh := float64(d.lineHeight)
	if rLen <= 0 || d.params.NoWrap || d.params.Width <= 0 {
		return 1, lh, rLen
	}
	avail := d.params.Width
	if i == 0 && d.params.Indent > 0 {
		avail = max(avail-d.params.Indent, d.params.Style.FontSize())
	}
	fontSize := d.params.Style.FontSize()
	avgCharW := fontSize * 0.47
	if bLen > rLen {
		nonASCII := min(float32(bLen-rLen)/float32(rLen), 1)
		avgCharW = fontSize * (0.47 + 0.43*nonASCII)
	}
	charsPerLine := max(int(avail/max(avgCharW, 1)), 1)
	lines := max((rLen+charsPerLine-1)/charsPerLine, 1)
	return lines, float64(lines) * lh, rLen
}

func (d *DocLayout) rebuildFenwick() {
	n := len(d.paras)
	if cap(d.bit) < n+1 {
		d.bit = make([]float64, n+1)
	} else {
		d.bit = d.bit[:n+1]
		clear(d.bit)
	}
	for i := 1; i <= n; i++ {
		d.bit[i] += d.paras[i-1].height
		if j := i + (i & -i); j <= n {
			d.bit[j] += d.bit[i]
		}
	}
}

func (d *DocLayout) fenwickAdd(idx int, delta float64) {
	n := len(d.paras)
	for i := idx + 1; i <= n; i += i & -i {
		d.bit[i] += delta
	}
}

func (d *DocLayout) fenwickSum(count int) float64 {
	if count <= 0 {
		return 0
	}
	if count > len(d.paras) {
		count = len(d.paras)
	}
	var sum float64
	for i := count; i > 0; i -= i & -i {
		sum += d.bit[i]
	}
	return sum
}

func (d *DocLayout) syncIfNeeded() {
	if d == nil || d.src == nil {
		return
	}
	if d.src.Version() != d.srcVersion {
		d.SyncSource()
	}
	if d.sys != nil && d.sys.Generation() != d.gen {
		d.refreshMetrics()
		d.reestimateAll()
	}
}

// EnsureWindow shapes only unshaped or dirty paragraphs whose Y bounds overlap [y0, y1).
func (d *DocLayout) EnsureWindow(y0, y1 float32) {
	if d == nil || d.sys == nil || d.src == nil {
		return
	}
	d.syncIfNeeded()
	if len(d.paras) == 0 || y1 <= y0 || y1 <= 0 {
		return
	}
	totalH := d.TotalHeight()
	if totalH > 0 && y0 >= totalH {
		return
	}

	p0 := d.ParagraphAtY(y0)
	curY := d.fenwickSum(p0)

	// Cold multi-paragraph windows (>= docParaMinBatch unshaped paragraphs) shape in parallel.
	unshaped := 0
	scanY := curY
	for p := p0; p < len(d.paras); p++ {
		if float32(scanY) >= y1 {
			break
		}
		pl := &d.paras[p]
		if scanY+pl.height > float64(y0) && (!pl.shaped || pl.dirty) {
			unshaped++
		}
		scanY += pl.height
	}
	if unshaped >= docParaMinBatch && d.sys.ConcurrentShaping() {
		todo := make([]int, 0, unshaped)
		scanY = curY
		for p := p0; p < len(d.paras); p++ {
			if float32(scanY) >= y1 {
				break
			}
			pl := &d.paras[p]
			if scanY+pl.height > float64(y0) && (!pl.shaped || pl.dirty) {
				todo = append(todo, p)
			}
			scanY += pl.height
		}
		d.preShapeParagraphs(todo)
		curY = d.fenwickSum(p0)
	}

	if d.styler == nil {
		locked := false
		var eng engine
		defer func() {
			if locked {
				if eng != nil {
					eng.resetScratch()
				}
				d.sys.mu.Unlock()
			}
		}()

		for p := p0; p < len(d.paras); p++ {
			if float32(curY) >= y1 {
				break
			}
			pl := &d.paras[p]
			if curY+pl.height <= float64(y0) {
				curY += pl.height
				continue
			}
			if !pl.shaped || pl.dirty {
				if !locked {
					d.sys.mu.Lock()
					if d.sys.closed.Load() {
						d.sys.mu.Unlock()
						return
					}
					locked = true
					d.sys.takeAppFonts()
					eng = d.sys.engine()
					if eng == nil {
						return
					}
				}
				eng.resetScratch()
				d.shapeParaLocked(p, d.src.Paragraph(p), ParagraphStyle{}, false)
			}
			curY += d.paras[p].height
		}
		return
	}

	for p := p0; p < len(d.paras); p++ {
		if float32(curY) >= y1 {
			break
		}
		pl := &d.paras[p]
		if curY+pl.height <= float64(y0) {
			curY += pl.height
			continue
		}
		if !pl.shaped || pl.dirty {
			if d.sys.closed.Load() {
				return
			}
			paraText := d.src.Paragraph(p)
			ps := d.styler(p, paraText)
			d.sys.mu.Lock()
			if d.sys.closed.Load() {
				d.sys.mu.Unlock()
				return
			}
			d.sys.takeAppFonts()
			eng := d.sys.engine()
			if eng == nil {
				d.sys.mu.Unlock()
				return
			}
			eng.resetScratch()
			d.shapeParaLocked(p, paraText, ps, true)
			eng.resetScratch()
			d.sys.mu.Unlock()
		}
		curY += d.paras[p].height
	}
}

func (d *DocLayout) ensurePara(p int) {
	if d == nil || d.sys == nil || d.src == nil || p < 0 || d.sys.closed.Load() {
		return
	}
	d.syncIfNeeded()
	if p >= len(d.paras) {
		return
	}
	pl := &d.paras[p]
	if pl.shaped && !pl.dirty {
		return
	}
	srcVer := d.srcVersion
	paraText := d.src.Paragraph(p)
	var ps ParagraphStyle
	hasStyler := d.styler != nil
	if hasStyler {
		ps = d.styler(p, paraText)
		if d.src.Version() != srcVer {
			d.syncIfNeeded()
		}
		if p >= len(d.paras) {
			return
		}
		if d.srcVersion != srcVer {
			paraText = d.src.Paragraph(p)
		}
	}
	d.sys.mu.Lock()
	if d.sys.closed.Load() || p >= len(d.paras) {
		d.sys.mu.Unlock()
		return
	}
	d.sys.takeAppFonts()
	eng := d.sys.engine()
	if eng == nil {
		d.sys.mu.Unlock()
		return
	}
	eng.resetScratch()
	d.shapeParaLocked(p, paraText, ps, hasStyler)
	eng.resetScratch()
	d.sys.mu.Unlock()
}

func mergeParagraphStyle(base, over Style) (Style, bool) {
	out := base
	metricsChanged := false
	if over.Family != "" && over.Family != out.Family {
		out.Family = over.Family
		metricsChanged = true
	}
	if over.Size > 0 && over.Size != out.Size {
		out.Size = over.Size
		metricsChanged = true
	}
	if over.Weight > 0 && over.Weight != out.Weight {
		out.Weight = over.Weight
		metricsChanged = true
	}
	if over.Italic && !out.Italic {
		out.Italic = true
		metricsChanged = true
	}
	if over.LineHeight > 0 && over.LineHeight != out.LineHeight {
		out.LineHeight = over.LineHeight
		metricsChanged = true
	}
	if over.LetterSpacing != 0 {
		out.LetterSpacing = over.LetterSpacing
	}
	if over.TabSize > 0 {
		out.TabSize = over.TabSize
	}
	if over.Lang != "" {
		out.Lang = over.Lang
	}
	if over.Features != "" {
		out.Features = over.Features
	}
	return out, metricsChanged
}

func applyParagraphStyle(base Params, p int, ps ParagraphStyle, defaultLang string) (Params, bool) {
	wp := base
	wp.Text = ""
	wp.Spans = nil
	if p > 0 {
		wp.Indent = 0
	}
	if ps.Indent != 0 {
		wp.Indent = ps.Indent
	}
	if ps.Align != 0 {
		wp.Align = ps.Align
	}
	if ps.NoWrap {
		wp.NoWrap = true
	}
	if wp.Width > 0 && (ps.MarginLeft > 0 || ps.MarginRight > 0) {
		wp.Width = max(wp.Width-ps.MarginLeft-ps.MarginRight, 1)
	}
	var metricsChanged bool
	wp.Style, metricsChanged = mergeParagraphStyle(wp.Style, ps.Style)
	if wp.Style.Lang == "" {
		wp.Style.Lang = defaultLang
	}
	return wp, metricsChanged
}

func shiftStyledLines(lines []Line, ps ParagraphStyle, rawH, rawW float32) (h, w float32) {
	if ps.MarginLeft != 0 || ps.SpaceBefore != 0 {
		for i := range lines {
			ln := &lines[i]
			if ps.MarginLeft != 0 {
				ln.X += ps.MarginLeft
				for j := range ln.Glyphs {
					ln.Glyphs[j].X += ps.MarginLeft
				}
			}
			if ps.SpaceBefore != 0 {
				ln.Y += ps.SpaceBefore
				ln.Baseline += ps.SpaceBefore
				ln.GlyphYOffset += ps.SpaceBefore
			}
		}
	}
	return ps.SpaceBefore + rawH + ps.SpaceAfter, ps.MarginLeft + rawW
}

func (d *DocLayout) shapeParaLocked(p int, paraText string, ps ParagraphStyle, hasStyler bool) {
	pl := &d.paras[p]
	oldH := pl.height
	oldW := pl.width
	oldEst := pl.lineEst
	wasShaped := pl.shaped

	d.runeScratch = d.runeScratch[:0]
	for _, r := range paraText {
		d.runeScratch = append(d.runeScratch, r)
	}
	paraRunes := d.runeScratch

	var (
		workP      Params
		m          lineMetrics
		paraSpans  []Span
		hasMetrics bool
	)
	if !hasStyler {
		workP = d.params
		workP.Text = ""
		if workP.Style.Lang == "" {
			workP.Style.Lang = d.sys.lang
		}
		if p > 0 {
			workP.Indent = 0
		}
		m = d.metrics
		if len(d.spans) > 0 {
			rStart, rEnd := d.src.ParagraphRuneRange(p)
			paraSpans = spansIn(d.spans, rStart, rEnd)
		}
	} else {
		workP, hasMetrics = applyParagraphStyle(d.params, p, ps, d.sys.lang)
		if hasMetrics {
			m = metricsOf(d.sys.font(workP.Style), workP.Style)
		} else {
			m = d.metrics
		}
		if ps.Spans != nil {
			paraSpans = ps.Spans
		} else if len(d.spans) > 0 {
			rStart, rEnd := d.src.ParagraphRuneRange(p)
			paraSpans = spansIn(d.spans, rStart, rEnd)
		}
	}
	if workP.Style.TabSize > 0 && strings.ContainsRune(paraText, '\t') {
		workP.Style.tabStop = d.sys.tabStop(workP.Style)
	}

	var y float32
	continues := p < len(d.paras)-1
	lines, _ := d.sys.paragraph(pl.lines[:0], workP, paraSpans, paraRunes, 0, len(paraRunes), 0, continues, m, &y)

	indent := float32(0)
	if p == 0 || (hasStyler && ps.Indent != 0) {
		indent = max(workP.Indent, 0)
	}
	var paraW float32
	for i := range lines {
		w := lines[i].Width
		if i == 0 {
			w += indent
		}
		if w > paraW {
			paraW = w
		}
	}

	box := workP.Width
	if box <= 0 {
		availW := d.width
		if hasStyler {
			availW = max(d.width-ps.MarginLeft-ps.MarginRight, 0)
		}
		box = max(availW, paraW)
	}
	justify := workP.Justify && workP.Width > 0 && !workP.NoWrap
	for i := range lines {
		alignIdx := 1
		if (p == 0 || (hasStyler && ps.Indent != 0)) && i == 0 {
			alignIdx = 0
		}
		last := i == len(lines)-1
		if alignLine(&lines[i], paraRunes, workP, alignIdx, box, indent, justify, last) {
			w := lines[i].Width
			if i == 0 {
				w += indent
			}
			if w > paraW {
				paraW = w
			}
		}
	}

	if hasStyler {
		y, paraW = shiftStyledLines(lines, ps, y, paraW)
	}

	d.fontScratch = appendLineFonts(d.fontScratch[:0], lines)
	d.sys.touchLayoutFonts(d.fontScratch)

	if !wasShaped {
		d.shapedCount++
		d.markShaped(p)
	}
	pl.lines = lines
	pl.height = float64(y)
	pl.width = paraW
	pl.alignedBox = box
	pl.align = workP.Align
	if hasStyler {
		pl.marginLeft = ps.MarginLeft
		pl.marginRight = ps.MarginRight
	} else {
		pl.marginLeft = 0
		pl.marginRight = 0
	}
	pl.indent = indent
	pl.lineEst = len(lines)
	pl.runeLen = len(paraRunes)
	pl.shaped = true
	pl.dirty = false
	pl.gen = d.nextParaGen()
	pl.editLayout = nil

	d.totalLineEst += len(lines) - oldEst
	if paraW > d.width {
		d.width = paraW
	} else if wasShaped && oldW >= d.width && paraW < oldW {
		d.recomputeWidth()
	}
	d.shapeOps++
	d.sys.made++

	if delta := pl.height - oldH; delta != 0 {
		d.fenwickAdd(p, delta)
	}
}

func (d *DocLayout) maybeRealignPara(p int) {
	if d.params.Width > 0 {
		return
	}
	pl := &d.paras[p]
	if !pl.shaped {
		return
	}
	rawW := max(pl.width-pl.marginLeft, 0)
	newBox := max(max(d.width-pl.marginLeft-pl.marginRight, 0), rawW)
	if pl.alignedBox == newBox {
		return
	}
	if pl.align == Left {
		pl.alignedBox = newBox
		return
	}
	if pl.align == Start {
		hasRTL := false
		for i := range pl.lines {
			if pl.lines[i].RTL {
				hasRTL = true
				break
			}
		}
		if !hasRTL {
			pl.alignedBox = newBox
			return
		}
	}
	oldBox := pl.alignedBox
	indent := pl.indent
	shifted := false
	for i := range pl.lines {
		line := &pl.lines[i]
		loOld, hiOld := float32(0), oldBox
		loNew, hiNew := float32(0), newBox
		if i == 0 && indent > 0 {
			if line.RTL {
				hiOld -= indent
				hiNew -= indent
			} else {
				loOld += indent
				loNew += indent
			}
		}
		align := pl.align
		if line.RTL {
			switch align {
			case Start:
				align = End
			case End:
				align = Start
			}
		}
		var xOld, xNew float32
		switch align {
		case Center:
			xOld = loOld + (hiOld-loOld-line.Width)/2
			xNew = loNew + (hiNew-loNew-line.Width)/2
		case End, Right:
			xOld = hiOld - line.Width
			xNew = hiNew - line.Width
		default:
			xOld = loOld
			xNew = loNew
		}
		dx := xNew - xOld
		if dx != 0 {
			line.X += dx
			line.Glyphs = slices.Clone(line.Glyphs)
			for j := range line.Glyphs {
				line.Glyphs[j].X += dx
			}
			line.edit = nil
			pl.editLayout = nil
			shifted = true
		}
	}
	pl.alignedBox = newBox
	if shifted {
		pl.gen = d.nextParaGen()
	}
}

// ForEachVisibleParagraph ensures paragraphs intersecting [y0, y1) are shaped
// and invokes fn with each paragraph's document-local Y offset and height in DIPs.
func (d *DocLayout) ForEachVisibleParagraph(y0, y1 float32, fn func(paraIdx int, paraY, paraH float32) bool) {
	if d == nil || fn == nil || d.src == nil || y1 <= y0 || y1 <= 0 {
		return
	}
	d.EnsureWindow(y0, y1)
	if len(d.paras) == 0 {
		return
	}
	totalH := d.TotalHeight()
	if totalH > 0 && y0 >= totalH {
		return
	}
	p0 := d.ParagraphAtY(y0)
	curY := d.fenwickSum(p0)
	for p := p0; p < len(d.paras); p++ {
		paraY := float32(curY)
		if paraY >= y1 {
			break
		}
		pl := &d.paras[p]
		if curY+pl.height > float64(y0) {
			d.maybeRealignPara(p)
			if !fn(p, paraY, float32(pl.height)) {
				return
			}
		}
		curY += pl.height
	}
}

// ForEachVisibleLine ensures visible paragraphs intersecting [y0, y1) are shaped
// and invokes fn for every visible line in order until fn returns false.
// lineIdx is the paragraph-local line index within paraIdx, and paraY is the
// paragraph's document-local Y offset in DIPs.
func (d *DocLayout) ForEachVisibleLine(y0, y1 float32, fn func(lineIdx int, paraIdx int, paraY float32, line *Line) bool) {
	if d == nil || fn == nil || d.src == nil || y1 <= y0 || y1 <= 0 {
		return
	}
	d.EnsureWindow(y0, y1)
	if len(d.paras) == 0 {
		return
	}
	totalH := d.TotalHeight()
	if totalH > 0 && y0 >= totalH {
		return
	}
	p0 := d.ParagraphAtY(y0)
	curY := d.fenwickSum(p0)
	for p := p0; p < len(d.paras); p++ {
		paraY := float32(curY)
		if paraY >= y1 {
			break
		}
		pl := &d.paras[p]
		if curY+pl.height > float64(y0) {
			d.maybeRealignPara(p)
			for li := range pl.lines {
				ln := &pl.lines[li]
				ly0 := paraY + ln.Y
				ly1 := ly0 + ln.Height
				if ly1 <= y0 {
					continue
				}
				if ly0 >= y1 {
					return
				}
				if !fn(li, p, paraY, ln) {
					return
				}
			}
		}
		curY += pl.height
	}
}

// ParagraphLines ensures paragraph paraIdx is shaped and returns its paragraph-local lines.
func (d *DocLayout) ParagraphLines(paraIdx int) []Line {
	if d == nil || d.src == nil || paraIdx < 0 {
		return nil
	}
	d.syncIfNeeded()
	if paraIdx >= len(d.paras) {
		return nil
	}
	d.ensurePara(paraIdx)
	if paraIdx >= len(d.paras) {
		return nil
	}
	d.maybeRealignPara(paraIdx)
	return d.paras[paraIdx].lines
}
