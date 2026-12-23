//go:build windows && (amd64 || arm64)

package text

import (
	"cmp"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf16"
	"unsafe"
)

// The renderer IDWriteTextLayout.Draw hands its glyph runs to, which appends
// collected runs into the caller-pinned slice passed as clientDrawingContext.
var (
	rendererOnce sync.Once
	rendererVtbl [10]uintptr
	rendererObj  struct{ vtbl *[10]uintptr }
)

func textRenderer() uintptr {
	rendererOnce.Do(func() {
		rendererVtbl = [10]uintptr{
			syscall.NewCallback(rendererQueryInterface),
			syscall.NewCallback(rendererAddRef),
			syscall.NewCallback(rendererAddRef), // Release
			syscall.NewCallback(rendererIsPixelSnappingDisabled),
			syscall.NewCallback(rendererGetCurrentTransform),
			syscall.NewCallback(rendererGetPixelsPerDip),
			syscall.NewCallback(rendererDrawGlyphRun),
			syscall.NewCallback(rendererDrawDecoration), // DrawUnderline
			syscall.NewCallback(rendererDrawDecoration), // DrawStrikethrough
			syscall.NewCallback(rendererDrawInlineObject),
		}
		rendererObj.vtbl = &rendererVtbl
	})
	return uintptr(unsafe.Pointer(&rendererObj))
}

func rendererQueryInterface(this, iid, out uintptr) uintptr {
	switch *(*guid)(ptr(iid)) {
	case iidIUnknown, iidIDWritePixelSnapping, iidIDWriteTextRenderer:
		*(*uintptr)(ptr(out)) = this
		return 0
	}
	*(*uintptr)(ptr(out)) = 0
	return errNoInterface
}

func rendererAddRef(this uintptr) uintptr { return 1 }

func rendererIsPixelSnappingDisabled(this, context, out uintptr) uintptr {
	*(*int32)(ptr(out)) = 1
	return 0
}

func rendererGetCurrentTransform(this, context, out uintptr) uintptr {
	*(*[6]float32)(ptr(out)) = [6]float32{1, 0, 0, 1, 0, 0}
	return 0
}

func rendererGetPixelsPerDip(this, context, out uintptr) uintptr {
	*(*float32)(ptr(out)) = 1
	return 0
}

// rendererDrawGlyphRun receives (this, context, FLOAT baselineOriginX,
// FLOAT baselineOriginY, measuringMode, glyphRun, glyphRunDescription,
// clientDrawingEffect). A Go callback cannot read the floats: on x64 they
// leave garbage in their argument slots, on ARM64 they take no integer
// register. The run's origin comes from hit testing instead.
func rendererDrawGlyphRun(this, context, a2, a3, a4, a5, a6, a7 uintptr) uintptr {
	run, desc := a5, a6
	if runtime.GOARCH == "arm64" {
		run, desc = a3, a4
	}
	if context != 0 {
		collect((*[]dwRun)(ptr(context)), (*dwGlyphRun)(ptr(run)), (*dwGlyphRunDescription)(ptr(desc)))
	}
	return 0
}

func rendererDrawDecoration(this, context, a2, a3, a4, a5 uintptr) uintptr { return 0 }

func rendererDrawInlineObject(this, context, a2, a3, a4, a5, a6, a7 uintptr) uintptr { return 0 }

// dwRun is a glyph run of a layout, copied.
type dwRun struct {
	face     uintptr
	size     float32
	rtl      bool
	pos, n   uint32 // the run's code units
	glyphs   []uint16
	advances []float32
	offsets  []dwGlyphOffset
	clusters []uint16 // the first glyph of the cluster of each code unit
}

func collect(dst *[]dwRun, run *dwGlyphRun, desc *dwGlyphRunDescription) {
	n := int(run.glyphCount)
	r := dwRun{face: run.fontFace, size: run.fontEmSize, rtl: run.bidiLevel&1 != 0, pos: desc.textPosition, n: desc.textLength}
	if n > 0 {
		r.glyphs = slices.Clone(unsafe.Slice(run.glyphIndices, n))
		r.advances = slices.Clone(unsafe.Slice(run.glyphAdvances, n))
		if run.glyphOffsets != nil {
			r.offsets = slices.Clone(unsafe.Slice(run.glyphOffsets, n))
		}
	}
	if desc.clusterMap != nil && desc.textLength > 0 {
		r.clusters = slices.Clone(unsafe.Slice(desc.clusterMap, desc.textLength))
	}
	*dst = append(*dst, r)
}

func (e *dwrite) shape(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	if lines := e.shapeNumber(text, style, spans, width, rtl); lines != nil {
		return lines
	}
	if wrapsFromWhole(text, style, spans, width, rtl, wholeWords) {
		if lines := e.wrapWhole(text, style, width); lines != nil {
			return lines
		}
	}
	if width > 0 && len(text) >= longParagraphThreshold && !keepsAnyWords(style.Lang, spans) {
		return e.shapeWindows(text, style, spans, width, rtl, wholeWords)
	}
	return e.shapeText(text, style, spans, width, rtl, wholeWords)
}

// shapeText has DirectWrite shape text.
func (e *dwrite) shapeText(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	format := e.format(style)
	if format == 0 || len(text) == 0 {
		return nil
	}
	u16, index := utf16Text(text)
	// A line as wide as the width fits it: the layout that gave the width
	// summed the same advances, and may come out a rounding under them, which
	// would wrap the line's last cluster (as canvas_js.go allows too).
	wrapAt := width
	if width > 0 {
		wrapAt = width + 1e-3
	}
	// The layout's inline objects, unpinned after it is released.
	var objects layoutObjects
	defer objects.unpin()
	var layout uintptr
	hr := dwCreateTextLayout(e.factory, &u16[0], uint32(len(u16)), format, wrapAt, maxLayoutHeight, &layout)
	if failed(hr) {
		return nil
	}
	defer release(layout)
	wrapping := uintptr(wordWrappingWrap)
	switch {
	case width <= 0:
		wrapping = wordWrappingNoWrap
	case wholeWords:
		wrapping = wordWrappingWholeWord
	}
	call(layout, formatSetWordWrapping, wrapping)
	if style.tabStop > 0 {
		// Every stop at multiples of it, from the start of each line.
		dwFormatSetIncrementalTab(layout, style.tabStop)
	}
	e.typeset(&objects, layout, style, spans, text)
	if rtl {
		// Trailing alignment keeps the lines at the left, as left-to-right
		// lines are.
		call(layout, formatSetReadingDirection, readingDirectionRTL)
		call(layout, formatSetTextAlignment, textAlignmentTrailing)
	}

	var count uint32
	if hr := call(layout, layoutGetLineMetrics, 0, 0, uintptr(unsafe.Pointer(&count))); failed(hr) && uint32(hr) != errNotSufficientBuffer || count == 0 {
		return nil
	}
	metrics := make([]dwLineMetrics, count)
	if failed(call(layout, layoutGetLineMetrics, uintptr(unsafe.Pointer(&metrics[0])), uintptr(count), uintptr(unsafe.Pointer(&count)))) {
		return nil
	}
	if count > 1 && keepsAnyWords(style.Lang, spans) {
		if lines := e.keepWords(layout, text, style, spans, wrapAt, rtl, wholeWords, metrics, index); lines != nil {
			return lines
		}
	}

	var runs []dwRun
	var pinner runtime.Pinner
	pinner.Pin(&runs)
	dwLayoutDraw(layout, uintptr(unsafe.Pointer(&runs)), textRenderer(), 0, 0)
	pinner.Unpin()
	runs = tabRuns(layout, u16, runs)

	lines := make([]shapedLine, len(metrics))
	ends := make([]uint32, len(metrics)) // the code unit ending each line
	pos := uint32(0)
	for i, m := range metrics {
		lines[i].start = index[min(int(pos), len(u16))]
		pos += m.length
		ends[i] = pos
		lines[i].end = index[min(int(pos), len(u16))]
	}
	lefts := make([][]float32, len(lines)) // the left of each run of a line
	for _, r := range runs {
		li, _ := slices.BinarySearch(ends, r.pos+1)
		if li >= len(lines) || int(r.pos+r.n) > len(u16) {
			continue
		}
		// A left-to-right run starts where its first glyph's code unit
		// does: code units before it, as a tab, have no glyph in it.
		at := r.pos
		if !r.rtl {
			at += r.firstGlyphUnit()
		}
		var x, y float32
		var hit dwHitTestMetrics
		call(layout, layoutHitTestTextPosition, uintptr(at), 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y)), uintptr(unsafe.Pointer(&hit)))
		run, left := e.run(layout, u16, r, x, index)
		// The runs of a line go from left to right, whatever order
		// DirectWrite draws them in: a line is few runs, nearly in order,
		// insertion sorted.
		ls := append(lefts[li], left)
		rs := append(lines[li].runs, run)
		for k := len(ls) - 1; k > 0 && ls[k-1] > ls[k]; k-- {
			ls[k-1], ls[k] = ls[k], ls[k-1]
			rs[k-1], rs[k] = rs[k], rs[k-1]
		}
		lefts[li], lines[li].runs = ls, rs
	}
	if len(objects.objects) > 0 {
		units := make([]uint32, len(text)+1)
		for i, r := range text {
			units[i+1] = units[i] + 1
			if r >= 0x10000 {
				units[i+1]++
			}
		}
		objectRuns(layout, lines, ends, spans, units, index)
	}
	return lines
}

// Cluster metrics' flags.
const (
	clusterCanWrapLineAfter = 1 << iota
	clusterIsWhitespace
	clusterIsNewline
)

// keepWords breaks text, which layout laid out in lines of metrics, at
// most wrapAt DIPs wide, into lines between words, where it is in a
// language that keeps them whole (keepWordsWhole) and DirectWrite broke a
// line within a word: as DirectWrite breaks lines, at the breaks it finds
// but those, a word too long for a line within it unless wholeWords. It
// shapes each line apart. It returns nil when every line of the layout
// ends where the language lets it.
func (e *dwrite) keepWords(layout uintptr, text []rune, style Style, spans []Span, wrapAt float32, rtl, wholeWords bool, metrics []dwLineMetrics, index []int) []shapedLine {
	var count uint32
	if hr := call(layout, layoutGetClusterMetrics, 0, 0, uintptr(unsafe.Pointer(&count))); failed(hr) && uint32(hr) != errNotSufficientBuffer || count == 0 {
		return nil
	}
	clusters := make([]dwClusterMetrics, count)
	if failed(call(layout, layoutGetClusterMetrics, uintptr(unsafe.Pointer(&clusters[0])), uintptr(count), uintptr(unsafe.Pointer(&count)))) {
		return nil
	}
	clusters = clusters[:count]
	n := len(index) - 1
	// The code unit each cluster starts at, and where DirectWrite may
	// break lines, by rune, but those the language takes out.
	starts := make([]int, len(clusters)+1)
	breaks := make([]bool, len(text)+1)
	for k, c := range clusters {
		u := min(starts[k]+int(c.length), n)
		starts[k+1] = u
		breaks[index[u]] = c.flags&(clusterCanWrapLineAfter|clusterIsNewline) != 0
	}
	if !keepWordsWhole(breaks, text, style.Lang, spans) {
		return nil
	}
	within := false
	u := 0
	for _, m := range metrics[:len(metrics)-1] {
		u += int(m.length)
		if u <= 0 || u >= n || !breakAt(breaks, index, u) {
			within = true
			break
		}
	}
	if !within {
		return nil
	}
	// after reports whether a line may break after cluster k.
	after := func(k int) bool {
		u := starts[k+1]
		return u >= n || clusters[k].flags&clusterIsNewline != 0 || breakAt(breaks, index, u)
	}
	var lines []shapedLine
	for k0 := 0; k0 < len(clusters); {
		end := len(clusters) // the cluster after the line
		last := -1           // the cluster after the last break in the line
		w := float32(0)
		for k := k0; k < len(clusters); k++ {
			c := clusters[k]
			// Whitespace ending a line hangs past it.
			if k > k0 && c.flags&clusterIsWhitespace == 0 && w+c.width > wrapAt {
				switch {
				case last > k0:
					end = last
				case !wholeWords:
					end = k
				default:
					// A word kept whole overflows the line.
					end = k
					for end < len(clusters) && !after(end-1) {
						end++
					}
				}
				break
			}
			w += c.width
			if c.flags&clusterIsNewline != 0 {
				end = k + 1
				break
			}
			if after(k) {
				last = k + 1
			}
		}
		start, stop := index[starts[k0]], index[starts[end]]
		if stop <= start {
			break
		}
		line := e.shape(text[start:stop], style, spansIn(spans, start, stop), 0, rtl, false)
		offsetLines(line, start)
		lines = append(lines, line...)
		k0 = end
	}
	return lines
}

// tabRuns adds to the runs DirectWrite drew of a layout of text a run for
// each tab it drew no glyph of: a run may cover a tab whose cluster has no
// glyph, its advance only showing in where the run's glyphs start, so a
// line starting with tabs would lose them and tabs would add nothing to a
// line's width. The run is the space glyph of the nearest drawn run's
// font, as wide as hit testing finds the tab.
func tabRuns(layout uintptr, u16 []uint16, runs []dwRun) []dwRun {
	if len(runs) == 0 || !slices.Contains(u16, '\t') {
		return runs
	}
	// The code units starting a cluster with a glyph: a run may cover a
	// tab whose cluster has none.
	drawn := make([]bool, len(u16))
	for _, r := range runs {
		if r.clusters == nil {
			for u := r.pos; u < r.pos+r.n && int(u) < len(drawn); u++ {
				drawn[u] = true
			}
		}
		for k, g := range r.clusters {
			if u := int(r.pos) + k; int(g) < len(r.glyphs) && (k == 0 || r.clusters[k-1] != g) && u < len(drawn) {
				drawn[u] = true
			}
		}
	}
	n := len(runs)
	for i, c := range u16 {
		if c != '\t' || drawn[i] {
			continue
		}
		near := &runs[0]
		for k := range runs[:n] {
			if d, best := distance(runs[k], uint32(i)), distance(*near, uint32(i)); d < best {
				near = &runs[k]
			}
		}
		space := uint32(' ')
		var id uint16
		call(near.face, faceGetGlyphIndices, uintptr(unsafe.Pointer(&space)), 1, uintptr(unsafe.Pointer(&id)))
		if id == 0 {
			continue
		}
		var x, y float32
		var hit dwHitTestMetrics
		call(layout, layoutHitTestTextPosition, uintptr(i), 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y)), uintptr(unsafe.Pointer(&hit)))
		runs = append(runs, dwRun{face: near.face, size: near.size, rtl: hit.bidiLevel&1 != 0, pos: uint32(i), n: 1,
			glyphs: []uint16{id}, advances: []float32{hit.width}, clusters: []uint16{0}})
	}
	return runs
}

// firstGlyphUnit returns the code unit of the run, from its start, whose
// cluster holds its first glyph.
func (r *dwRun) firstGlyphUnit() uint32 {
	for k, g := range r.clusters {
		if g == 0 {
			return uint32(k)
		}
	}
	return 0
}

// distance returns how many code units lie between a run and code unit i.
func distance(r dwRun, i uint32) uint32 {
	switch {
	case i < r.pos:
		return r.pos - i
	case i >= r.pos+r.n:
		return i - (r.pos + r.n) + 1
	}
	return 0
}

// typeset applies a style's letter spacing and OpenType features to a text
// layout of text, and the styles of its spans to their ranges, keeping its
// inline objects in objects.
func (e *dwrite) typeset(objects *layoutObjects, layout uintptr, style Style, spans []Span, text []rune) {
	// The code unit of each rune, and a DWRITE_TEXT_RANGE of runes, passed
	// in a register.
	units := make([]uint32, len(text)+1)
	for i, r := range text {
		units[i+1] = units[i] + 1
		if r >= 0x10000 {
			units[i+1]++
		}
	}
	textRange := func(from, to int) uintptr {
		return uintptr(units[from]) | uintptr(units[to]-units[from])<<32
	}
	all := textRange(0, len(text))
	e.weightAxes(layout, style, spans, text, textRange)
	e.spacing(layout, style.LetterSpacing, false, all)
	e.typography(layout, style.Features, all)
	from := 0
	for _, sp := range spans {
		spanFrom := from
		to := max(from, min(sp.End, len(text)))
		r := textRange(from, to)
		from = to
		if r>>32 == 0 {
			continue
		}
		if sp.Family != "" {
			e.applySpanFamily(layout, style, sp, text, spanFrom, to, textRange)
		}
		if sp.Weight > 0 {
			call(layout, layoutSetFontWeight, uintptr(min(sp.Weight, 999)), r)
		}
		switch sp.FontStyle {
		case StyleItalic:
			call(layout, layoutSetFontStyle, fontStyleItalic, r)
		case StyleNormal:
			call(layout, layoutSetFontStyle, fontStyleNormal, r)
		}
		if sp.Size > 0 {
			dwLayoutSetFontSize(layout, sp.Size, r)
		}
		e.spacing(layout, sp.LetterSpacing, sp.SpacingSet, r)
		e.typography(layout, sp.Features, r)
	}
	// Assign "Segoe UI Emoji" (from the system collection) pre-layout to
	// emoji-presentation clusters so DirectWrite line-breaking, run origins,
	// RTL placement, inline objects, tabs, and vertical metrics all use the
	// true color emoji font without post-shaping overlap.
	e.applyEmojiPresentation(layout, style, spans, text, textRange)
	// The runes in other languages than the format's: those of spans, and
	// Han characters in a language that does not write them, which keep
	// the user's locale.
	for _, run := range langRuns(text, style.Lang, spans) {
		name := e.localeName(run.lang)
		call(layout, layoutSetLocaleName, uintptr(unsafe.Pointer(&name[0])), textRange(run.start, run.end))
		runtime.KeepAlive(name)
	}
	// Han characters left in the user's locale take the first of the
	// user's languages that writes them, when the locale does not (#1454),
	// read the first time a text has some (#1479).
	if !e.hanRead || e.han != nil {
		if runs := userHanRuns(text, style.Lang, spans); len(runs) > 0 {
			if han := e.userHan(); han != nil {
				for _, run := range runs {
					call(layout, layoutSetLocaleName, uintptr(unsafe.Pointer(&han[0])), textRange(run.start, run.end))
				}
			}
		}
	}
	setObjects(objects, layout, spans, units)
}

// isCJKRangeRune reports whether r falls within dwCJKRanges.
func isCJKRangeRune(r rune) bool {
	u := uint32(r)
	for _, rng := range dwCJKRanges {
		if u >= rng[0] && u <= rng[1] {
			return true
		}
	}
	return false
}

// hasEmojiCandidate performs a zero-allocation fast scan to skip grapheme
// segmentation on pure ASCII/Latin/CJK paragraphs that contain no emoji.
func hasEmojiCandidate(text []rune) bool {
	for _, r := range text {
		if r == 0xFE0F || r == 0x20E3 || r == 0x200D ||
			(r >= 0x1F000 && r <= 0x1FAFF) ||
			(r >= 0x231A && r <= 0x2BFF) ||
			r == 0x00A9 || r == 0x00AE {
			return true
		}
	}
	return false
}

// findEmojiPresentationRanges returns the rune [start, end) ranges of extended
// grapheme clusters in text that want color emoji presentation per UTS #51.
func findEmojiPresentationRanges(text []rune) [][2]int {
	if !hasEmojiCandidate(text) {
		return nil
	}
	var b Boundaries
	b.Reset(text)
	offsets := b.graphemes
	var out [][2]int
	for k := 0; k+1 < len(offsets); k++ {
		start, end := offsets[k], offsets[k+1]
		if wantsEmojiPresentationRunes(text[start:end]) {
			out = append(out, [2]int{start, end})
		}
	}
	return out
}

func faceHasRune(face uintptr, r rune) bool {
	if face == 0 {
		return false
	}
	ch := uint32(r)
	var gid uint16
	return !failed(call(face, faceGetGlyphIndices, uintptr(unsafe.Pointer(&ch)), 1, uintptr(unsafe.Pointer(&gid)))) && gid != 0
}

func faceHasClusterRunes(face uintptr, cluster []rune) bool {
	if face == 0 || len(cluster) == 0 {
		return false
	}
	checked := false
	for _, r := range cluster {
		if r == 0xFE0F || r == 0x200D {
			continue
		}
		checked = true
		if !faceHasRune(face, r) {
			return false
		}
	}
	return checked
}

// clusterHandledByStyle reports whether the active style/span at [gStart, gEnd)
// already handles the cluster (inline object, color font, or app-registered
// custom font supplying the cluster's glyph(s)), in which case we must not
// override it with Segoe UI Emoji.
func (e *dwrite) clusterHandledByStyle(style Style, spans []Span, text []rune, gStart, gEnd int) bool {
	for i := gStart; i < gEnd; i++ {
		if k := spanIndex(spans, i); k < len(spans) && spans[k].ObjectWidth > 0 {
			return true
		}
	}
	famList := style.Family
	weight := style.weight()
	italic := style.Italic
	if k := spanIndex(spans, gStart); k < len(spans) {
		sp := spans[k]
		if sp.Family != "" {
			famList = sp.Family
		}
		if sp.Weight > 0 {
			weight = min(sp.Weight, 999)
		}
		switch sp.FontStyle {
		case StyleItalic:
			italic = true
		case StyleNormal:
			italic = false
		}
	}
	chain, _ := e.resolveFamilyChain(famList)
	if len(chain) == 0 {
		fam, custom := e.family(famList)
		chain = []dwFamilyRef{{name: fam, custom: custom}}
	}
	cluster := text[gStart:gEnd]
	for idx, ref := range chain {
		cf := e.face(ref.name, ref.custom, weight, italic).face
		if cf == 0 {
			continue
		}
		if isColor(cf) {
			if idx == 0 || faceHasRune(cf, cluster[0]) {
				return true
			}
		}
		if ref.custom && faceHasClusterRunes(cf, cluster) {
			return true
		}
	}
	return false
}

// applyEmojiPresentation binds "Segoe UI Emoji" from e.system on rune clusters
// that want color emoji presentation before DirectWrite performs line-breaking
// and glyph positioning.
func (e *dwrite) applyEmojiPresentation(layout uintptr, style Style, spans []Span, text []rune, textRange func(from, to int) uintptr) {
	if !hasEmojiCandidate(text) || !e.hasSystem("Segoe UI Emoji") {
		return
	}
	emojiFace := e.face("Segoe UI Emoji", false, 400, false).face
	if emojiFace == 0 || !isColor(emojiFace) {
		return
	}
	ranges := findEmojiPresentationRanges(text)
	if len(ranges) == 0 {
		return
	}
	var emojiName []uint16
	apply := func(from, to int) {
		if from >= to {
			return
		}
		if emojiName == nil {
			emojiName = utf16z("Segoe UI Emoji")
		}
		r := textRange(from, to)
		call(layout, layoutSetFontCollection, e.system, r)
		call(layout, layoutSetFontFamilyName, uintptr(unsafe.Pointer(&emojiName[0])), r)
		runtime.KeepAlive(emojiName)
	}
	runStart, runEnd := -1, -1
	for _, rng := range ranges {
		gStart, gEnd := rng[0], rng[1]
		cluster := text[gStart:gEnd]
		if !faceHasRune(emojiFace, cluster[0]) {
			continue
		}
		if slices.Contains(cluster, 0x20E3) && !faceHasRune(emojiFace, 0x20E3) {
			continue
		}
		if e.clusterHandledByStyle(style, spans, text, gStart, gEnd) {
			continue
		}
		if runEnd == gStart {
			runEnd = gEnd
		} else {
			apply(runStart, runEnd)
			runStart, runEnd = gStart, gEnd
		}
	}
	apply(runStart, runEnd)
}

// applySpanFamily applies sp.Family to [spanFrom, to) on layout, honoring
// secondary fallback families in sp.Family (and CJK serif fallbacks when
// sp.Family includes "serif") for runes the primary span family lacks.
func (e *dwrite) applySpanFamily(layout uintptr, style Style, sp Span, text []rune, spanFrom, to int, textRange func(from, to int) uintptr) {
	chain, hasSerif := e.resolveFamilyChain(sp.Family)
	if len(chain) == 0 {
		fam, custom := e.family(sp.Family)
		chain = []dwFamilyRef{{name: fam, custom: custom}}
	}
	setRange := func(f dwFamilyRef, from, end int) {
		name := utf16z(f.name)
		r := textRange(from, end)
		call(layout, layoutSetFontCollection, e.collection(f.custom), r)
		call(layout, layoutSetFontFamilyName, uintptr(unsafe.Pointer(&name[0])), r)
		runtime.KeepAlive(name)
	}
	setRange(chain[0], spanFrom, to)

	type candidate struct {
		ref     dwFamilyRef
		cjkOnly bool
	}
	var secondary []candidate
	for _, f := range chain[1:] {
		secondary = append(secondary, candidate{ref: f})
	}
	if hasSerif {
		spanLang := cmp.Or(sp.Lang, style.Lang)
		for _, fam := range e.cjkSerifForLang(spanLang) {
			secondary = append(secondary, candidate{ref: dwFamilyRef{name: fam, custom: false}, cjkOnly: true})
		}
	}
	if len(secondary) == 0 || spanFrom >= to {
		return
	}

	weight := style.weight()
	if sp.Weight > 0 {
		weight = min(sp.Weight, 999)
	}
	italic := style.Italic
	switch sp.FontStyle {
	case StyleItalic:
		italic = true
	case StyleNormal:
		italic = false
	}

	n := to - spanFrom
	primary := e.face(chain[0].name, chain[0].custom, weight, italic).face
	if primary == 0 {
		return
	}
	runes := make([]uint32, n)
	for i, r := range text[spanFrom:to] {
		runes[i] = uint32(r)
	}
	glyphs := make([]uint16, n)
	if failed(call(primary, faceGetGlyphIndices, uintptr(unsafe.Pointer(&runes[0])), uintptr(n), uintptr(unsafe.Pointer(&glyphs[0])))) {
		return
	}

	// Track which secondary candidate (index+1) handles each missing rune.
	chosen := make([]int, n)
	missing := 0
	for _, g := range glyphs {
		if g == 0 {
			missing++
		}
	}
	if missing == 0 {
		return
	}

	var candGlyphs []uint16
	for ci, cand := range secondary {
		if missing == 0 {
			break
		}
		cf := e.face(cand.ref.name, cand.ref.custom, weight, italic).face
		if cf == 0 {
			continue
		}
		if len(candGlyphs) < n {
			candGlyphs = make([]uint16, n)
		}
		if failed(call(cf, faceGetGlyphIndices, uintptr(unsafe.Pointer(&runes[0])), uintptr(n), uintptr(unsafe.Pointer(&candGlyphs[0])))) {
			continue
		}
		for i := range n {
			if glyphs[i] != 0 || chosen[i] != 0 || candGlyphs[i] == 0 {
				continue
			}
			if cand.cjkOnly && !isCJKRangeRune(text[spanFrom+i]) {
				continue
			}
			chosen[i] = ci + 1
			missing--
		}
	}

	for i := 0; i < n; {
		c := chosen[i]
		if c == 0 {
			i++
			continue
		}
		j := i + 1
		for j < n && chosen[j] == c {
			j++
		}
		setRange(secondary[c-1].ref, spanFrom+i, spanFrom+j)
		i = j
	}
}

// weightAxes gives the runes that a variable font draws at a weight none
// of its named instances has (dwFace.axis) that weight as the value of
// its weight axis, which DirectWrite instances the font at. Only those
// runes: the axis's value takes part in matching too, and families
// without the axis match a weight differently with it, the fallback's
// among them (Yu Gothic UI's 650 would draw its Semilight, 350, rather
// than its Bold).
func (e *dwrite) weightAxes(layout uintptr, style Style, spans []Span, text []rune, textRange func(from, to int) uintptr) {
	faceOf := func(list string, weight int, italic bool) dwFace {
		family, custom := e.family(list)
		return e.face(family, custom, weight, italic)
	}
	type segment struct {
		from, to, weight int
		face             dwFace
	}
	base := segment{weight: style.weight(), face: faceOf(style.Family, style.weight(), style.Italic)}
	var segments []segment
	add := func(sg segment) {
		if sg.face.axis && sg.to > sg.from {
			segments = append(segments, sg)
		}
	}
	from := 0
	for _, sp := range spans {
		to := max(from, min(sp.End, len(text)))
		sg := base
		if sp.Family != "" || sp.Weight > 0 || sp.FontStyle != StyleInherit {
			list := cmp.Or(sp.Family, style.Family)
			if sp.Weight > 0 {
				sg.weight = min(sp.Weight, 999)
			}
			it := style.Italic
			switch sp.FontStyle {
			case StyleItalic:
				it = true
			case StyleNormal:
				it = false
			}
			sg.face = faceOf(list, sg.weight, it)
		}
		sg.from, sg.to = from, to
		add(sg)
		from = to
	}
	base.from, base.to = from, len(text)
	add(base)
	if len(segments) == 0 {
		return
	}
	l4 := queryInterface(layout, &iidIDWriteTextLayout4) // Windows 10 1803
	if l4 == 0 {
		return
	}
	defer release(l4)
	for _, sg := range segments {
		// The runes the face has a glyph for, which it draws.
		runes := make([]uint32, sg.to-sg.from)
		for i, r := range text[sg.from:sg.to] {
			runes[i] = uint32(r)
		}
		glyphs := make([]uint16, len(runes))
		if failed(call(sg.face.face, faceGetGlyphIndices, uintptr(unsafe.Pointer(&runes[0])), uintptr(len(runes)), uintptr(unsafe.Pointer(&glyphs[0])))) {
			continue
		}
		v := weightAxis(sg.weight)
		for i := 0; i < len(glyphs); {
			if glyphs[i] == 0 {
				i++
				continue
			}
			j := i + 1
			for j < len(glyphs) && glyphs[j] != 0 {
				j++
			}
			call(l4, layout4SetFontAxisValues, uintptr(unsafe.Pointer(&v)), 1, textRange(sg.from+i, sg.from+j))
			i = j
		}
	}
}

// spacing adds letter spacing to a range of a text layout, or, set, makes
// it that of the range, zero included.
func (e *dwrite) spacing(layout uintptr, spacing float32, set bool, r uintptr) {
	if spacing == 0 && !set {
		return
	}
	// IDWriteTextLayout1 came with Windows 8.
	if l1 := queryInterface(layout, &iidIDWriteTextLayout1); l1 != 0 {
		dwLayout1SetCharacterSpacing(l1, 0, spacing, 0, r)
		release(l1)
	}
}

// typography sets OpenType features over a range of a text layout.
func (e *dwrite) typography(layout uintptr, list string, r uintptr) {
	fs := features(list)
	if len(fs) == 0 {
		return
	}
	var typography uintptr
	if failed(call(e.factory, factoryCreateTypography, uintptr(unsafe.Pointer(&typography)))) {
		return
	}
	defer release(typography)
	for _, f := range fs {
		// DWRITE_FONT_FEATURE{nameTag, parameter}, the tag in the byte order
		// of DWRITE_MAKE_OPENTYPE_TAG.
		tag := uint32(f.tag[0]) | uint32(f.tag[1])<<8 | uint32(f.tag[2])<<16 | uint32(f.tag[3])<<24
		call(typography, typographyAddFontFeature, uintptr(tag)|uintptr(f.value)<<32)
	}
	call(layout, layoutSetTypography, typography, r)
}

// run positions the glyphs of a run of a layout of u16 whose origin, on
// the right for a right-to-left run, is at x, in visual order, and returns
// them with the left of the run's advances. DirectWrite gives the glyphs of
// a run in logical order, those of a right-to-left run from the right. A
// tab's glyph has no advance of its own, its stop moving the origin of
// what follows, which a run's pen cannot see: its place and width are
// those hit testing finds.
func (e *dwrite) run(layout uintptr, u16 []uint16, r dwRun, x float32, index []int) (shapedRun, float32) {
	f := e.fontOf(r.face, r.size, false, false)
	// The glyphs last until the next layout, which takes them into its lines.
	out := shapedRun{font: f, start: index[r.pos], end: index[r.pos+r.n], glyphs: e.glyphRoom(len(r.glyphs))}
	// The code unit starting the cluster of each glyph.
	e.firsts = slices.Grow(e.firsts[:0], len(r.glyphs))[:len(r.glyphs)]
	first := e.firsts
	clear(first)
	for k := 0; k < len(r.clusters); {
		g0 := int(r.clusters[k])
		k1 := k + 1
		for k1 < len(r.clusters) && int(r.clusters[k1]) == g0 {
			k1++
		}
		g1 := len(r.glyphs)
		if k1 < len(r.clusters) {
			g1 = int(r.clusters[k1])
		}
		for g := g0; g < min(g1, len(first)); g++ {
			first[g] = uint32(k)
		}
		k = k1
	}
	pen := x
	outGlyphs := out.glyphs[:0]
	for i, id := range r.glyphs {
		var off dwGlyphOffset
		if r.offsets != nil {
			off = r.offsets[i]
		}
		gf, gid, adv := f, uint32(id), r.advances[i]
		clusterIdx := index[r.pos+first[i]]
		var c []uint16
		if len(r.clusters) > 0 {
			k := first[i]
			end := k + 1
			for int(end) < len(r.clusters) && r.clusters[end] == r.clusters[k] {
				end++
			}
			c = u16[r.pos+k : r.pos+end]
			alone := (i == 0 || first[i-1] != k) && (i+1 == len(first) || first[i+1] != k)
			if f.isColor() && !emojiCluster(c) {
				gf, gid = e.textGlyph(r, c, gid, adv, alone)
			}
		}
		if gid == 0 && isVisibleCluster(c) {
			gid = dwGlyphMissing
		}
		g := Glyph{Font: gf, ID: gid, Advance: adv, Y: -off.ascenderOffset, Cluster: clusterIdx, RTL: r.rtl}
		if u := r.pos + first[i]; !r.rtl && int(u) < len(u16) && u16[u] == '\t' && (i == 0 || first[i-1] != first[i]) {
			var tx, ty float32
			var hit dwHitTestMetrics
			call(layout, layoutHitTestTextPosition, uintptr(u), 0, uintptr(unsafe.Pointer(&tx)), uintptr(unsafe.Pointer(&ty)), uintptr(unsafe.Pointer(&hit)))
			pen, g.Advance = hit.left, hit.width
		}
		if r.rtl {
			pen -= g.Advance
			g.X = pen - off.advanceOffset
		} else {
			g.X = pen + off.advanceOffset
			pen += g.Advance
		}
		outGlyphs = append(outGlyphs, g)
	}
	out.glyphs = outGlyphs
	if r.rtl {
		// From the left, as Pango and Core Text give them: the pen
		// stopped at the run's left.
		slices.Reverse(out.glyphs)
		return out, pen
	}
	return out, x
}

// isVisibleCluster reports whether a UTF-16 cluster starts with a printable
// (non-whitespace, non-control, non-format) character that should render a
// missing-glyph tofu box if the font's .notdef glyph has no ink.
func isVisibleCluster(c []uint16) bool {
	if len(c) == 0 {
		return false
	}
	r := rune(c[0])
	if utf16.IsSurrogate(r) && len(c) > 1 {
		r = utf16.DecodeRune(r, rune(c[1]))
	}
	return r != 0 && !unicode.IsSpace(r) && !unicode.IsControl(r) && !unicode.In(r, unicode.Cf)
}
