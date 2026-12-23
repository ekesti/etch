package text

import (
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

func (s *System) layout(p Params) *cached {
	eng := s.engine()
	if eng == nil {
		return &cached{layout: Layout{Params: p, validUTF8: utf8.ValidString(p.Text)}}
	}
	s.made++
	eng.resetScratch()
	m := metricsOf(s.font(p.Style), p.Style)
	runes := []rune(p.Text)
	spans := p.Spans
	c := &cached{layout: Layout{Params: p, Runes: runes, gen: s.gen, validUTF8: utf8.ValidString(p.Text)}}
	l := &c.layout
	// The layout keeps its parameters as they came; the engine shapes in
	// the system's language where they name none.
	if p.Style.Lang == "" {
		p.Style.Lang = s.lang
	}
	if p.Style.TabSize > 0 && strings.ContainsRune(p.Text, '\t') {
		p.Style.tabStop = s.tabStop(p.Style)
	}
	l.Lines = c.line[:0]
	y := float32(0)
	for start := 0; start <= len(runes); {
		end := start
		for end < len(runes) && runes[end] != '\n' {
			end++
		}
		maxLines := 0
		if p.MaxLines > 0 {
			maxLines = p.MaxLines - len(l.Lines)
		}
		var truncated bool
		l.Lines, truncated = s.paragraph(l.Lines, p, spans, runes, start, end, maxLines, end < len(runes), m, &y)
		if truncated {
			l.Truncated = true
			break
		}
		start = end + 1
	}
	indent := posFloat32(p.Indent)
	for i, line := range l.Lines {
		if i == 0 {
			line.Width += indent
		}
		l.Width = max(l.Width, line.Width)
	}
	l.Height = y
	// Align each line within the wrap width, or the longest line, the
	// first beside its indent.
	box := l.Width
	if p.Width > 0 {
		box = p.Width
	}
	justify, justified := p.Justify && p.Width > 0 && !p.NoWrap, false
	for i := range l.Lines {
		line := &l.Lines[i]
		// The last line of a paragraph, and a line an ellipsis ends, keep
		// the alignment.
		last := line.End == len(runes) || runes[line.End] == '\n' || l.Truncated && i == len(l.Lines)-1
		if alignLine(line, runes, p, i, box, indent, justify, last) {
			justified = true
		}
	}
	l.fonts = appendLineFonts(l.fonts, l.Lines)
	s.touchLayoutFonts(l.fonts)
	if justified {
		// The lines stretched are as wide as the width, or wider by the
		// whitespace they keep.
		for i, line := range l.Lines {
			if i == 0 {
				line.Width += indent
			}
			l.Width = max(l.Width, line.Width)
		}
	}
	return c
}

// alignLine horizontally positions line i within box (respecting indent on line 0
// and optional justification for non-final lines), returning whether line was
// justified.
func alignLine(line *Line, runes []rune, p Params, i int, box, indent float32, justify, last bool) bool {
	lo, hi := float32(0), box
	if i == 0 {
		if line.RTL {
			hi -= indent
		} else {
			lo += indent
		}
	}
	align := p.Align
	if line.RTL {
		switch align {
		case Start:
			align = End
		case End:
			align = Start
		}
	}
	justified := false
	if justify && !last {
		if left, ok := justifyLine(line, runes, hi-lo); ok {
			// Its words fill the room, whatever its whitespace's end.
			align, lo, justified = Left, lo-left, true
		}
	}
	var dx float32
	switch align {
	case Center:
		dx = lo + (hi-lo-line.Width)/2
	case End, Right:
		dx = hi - line.Width
	default:
		dx = lo
	}
	if dx != 0 {
		line.X += dx
		for j := range line.Glyphs {
			line.Glyphs[j].X += dx
		}
	}
	return justified
}

func appendLineFonts(fonts []*Font, lines []Line) []*Font {
	var lastFont *Font
	for i := range lines {
		for j := range lines[i].Glyphs {
			f := lines[i].Glyphs[j].Font
			if f == nil || f == lastFont {
				continue
			}
			lastFont = f
			if !slices.Contains(fonts, f) {
				fonts = append(fonts, f)
			}
		}
	}
	return fonts
}

func (s *System) touchLayoutFonts(fonts []*Font) {
	useSeq := s.fontUseSeq.Add(1)
	for _, f := range fonts {
		atomic.StoreUint64(&f.lastUsed, useSeq)
	}
}

// tabStop returns the distance between the tab stops of a style, TabSize
// spaces of its font.
func (s *System) tabStop(style Style) float32 {
	n := style.TabSize
	style.TabSize, style.tabStop = 0, 0
	key := markKey{style: style, space: true}
	space, ok := s.marks[key]
	if !ok {
		if eng := s.engine(); eng != nil {
			for _, l := range eng.shape([]rune{' '}, style, nil, 0, false, false) {
				space += advance(l)
			}
		}
		if len(s.marks) >= 256 {
			clear(s.marks)
		}
		s.marks[key] = space
	}
	if space <= 0 {
		space = style.FontSize() / 4
	}
	return space * n
}

// paragraph lays out runes[start:end], a paragraph without newlines, in at
// most maxLines lines (0 is unlimited) from *y down, appends them to out,
// and moves *y past it. It reports whether it cut the text, which
// continues after the paragraph when continues is set.
func (s *System) paragraph(out []Line, p Params, spans []Span, runes []rune, start, end, maxLines int, continues bool, m lineMetrics, y *float32) ([]Line, bool) {
	text := runes[start:end]
	// A carriage return before the newline is part of it.
	if n := len(text); n > 0 && text[n-1] == '\r' {
		text = text[:n-1]
	}
	rtl := isRTL(text, p.RTL)
	spans = spansIn(spans, start, start+len(text))
	var hy *hyphens
	if slices.Contains(text, softHyphen) {
		if eng := s.engine(); eng != nil {
			hy = &hyphens{e: eng, style: p.Style, spans: spans}
		}
	}
	var shaped []shapedLine
	indent := float32(0)
	if start == 0 {
		indent = posFloat32(p.Indent)
	}
	if len(text) > 0 {
		width := posFloat32(p.Width)
		if p.NoWrap {
			width = 0
		}
		shaped = s.breakLines(text, p.Style, spans, width, indent, rtl, p.NoBreakWords, hy)
		if p.Balance && width > 0 && len(shaped) > 1 && (maxLines <= 0 || len(shaped) <= maxLines) {
			shaped = s.balance(text, p, spans, width, indent, rtl, hy, shaped)
		} else if p.Pretty && width > 0 && len(shaped) > 1 && (maxLines <= 0 || len(shaped) <= maxLines) {
			shaped = s.prettyLines(text, p, spans, width, indent, rtl, hy, shaped)
		}
	}
	if len(shaped) == 0 {
		shaped = []shapedLine{{end: len(text)}}
	}
	// A paragraph ending with a line separator has an empty line after it:
	// the break moves the pen to a line of its own, which an editor shows
	// with the caret on it. Engines that already end the paragraph with an
	// empty line report one that starts at the text's end.
	if len(text) > 0 && text[len(text)-1] == '\u2028' && shaped[len(shaped)-1].start < len(text) {
		shaped = append(shaped, shapedLine{start: len(text), end: len(text)})
	}
	truncated := false
	if maxLines > 0 {
		overflows := len(shaped) > maxLines || len(shaped) == maxLines && continues
		if !overflows && len(shaped) == maxLines && p.Width > 0 {
			limit := p.Width
			if shaped[maxLines-1].start == 0 {
				limit -= indent
			}
			w, pad := linePaddedWidth(shaped[maxLines-1], text, spans, p.KeepSpaces)
			overflows = w+pad > 0 && w+pad > limit+1e-3
		}
		if overflows {
			from, width := shaped[maxLines-1].start, p.Width
			if from == 0 && width > 0 {
				// The first line, beside its indent.
				width -= indent
			}
			var last shapedLine
			if p.Width > 0 && width <= 0 {
				last = shapedLine{start: from, end: from, mark: from}
			} else {
				last = s.ellipsize(text, spans, from, p, width, rtl)
			}
			shaped = append(shaped[:maxLines-1:maxLines-1], last)
			truncated = true
		}
	}
	if hy != nil {
		for k := range shaped {
			broken := !truncated || k < len(shaped)-1
			shaped[k] = hy.place(shaped[k], text, broken && softBreak(shaped[k], text) >= 0, rtl)
		}
	}
	// The glyphs of the lines share one allocation.
	n := 0
	for _, sl := range shaped {
		n += glyphCount(sl)
	}
	var room []Glyph
	if n > 0 {
		room = make([]Glyph, n)
	}
	first := len(out)
	pads := padded(spans)
	for _, sl := range shaped {
		k := glyphCount(sl)
		out = append(out, line(p, text, sl, start, rtl, m, y, room[:0:k], &s.starts, spans))
		if pads {
			padLine(&out[len(out)-1], spans, start)
		}
		room = room[k:]
	}
	lines := out[first:]
	// Runes between lines, if an engine left any out, belong to the line
	// before.
	for i := 0; i < len(lines)-1; i++ {
		lines[i].End = max(lines[i].End, lines[i+1].Start)
	}
	if !truncated {
		lines[len(lines)-1].End = end
	}
	return out, truncated
}

// balanceStep is how close to the narrowest width keeping a paragraph's
// lines as many balance finds it, in DIPs.
const balanceStep = 0.25

// balance returns the lines of text, which shaped holds wrapped at width,
// wrapped at the narrowest width that keeps them as many, found by
// bisection: about ten layouts of the paragraph, once, as its layout is
// kept (Params.Balance).
func (s *System) balance(text []rune, p Params, spans []Span, width, indent float32, rtl bool, hy *hyphens, shaped []shapedLine) []shapedLine {
	n := len(shaped)
	// The lines hold all the glyphs, whose advances, but for those of
	// the whitespace ending lines, take no more room than n lines do.
	total := float32(0)
	for _, sl := range shaped {
		for _, run := range sl.runs {
			for _, g := range run.glyphs {
				total += g.Advance
			}
		}
	}
	lo, hi := min(total/float32(n)/2, width), width
	for hi-lo > balanceStep {
		mid := (lo + hi) / 2
		lines := s.breakLines(text, p.Style, spans, mid, indent, rtl, p.NoBreakWords, hy)
		if len(lines) <= n {
			hi, shaped = mid, lines
		} else {
			lo = mid
		}
	}
	return shaped
}

// prettyLines returns the lines of text, which shaped holds wrapped at width,
// with the last holding more than one word where the line before can give
// it one: those two lines wrapped again at the widest width at which the
// last holds more, found by bisection, as for balance, as long as they
// stay two; the lines before them stay as they are (Params.Pretty).
func (s *System) prettyLines(text []rune, p Params, spans []Span, width, indent float32, rtl bool, hy *hyphens, shaped []shapedLine) []shapedLine {
	n := len(shaped)
	if lineWords(text, shaped[n-1]) > 1 {
		return shaped
	}
	from := shaped[n-2].start
	if n > 2 {
		indent = 0 // only the first line is indented
	}
	rest, restSpans := text[from:], spansIn(spans, from, len(text))
	var restHy *hyphens
	if hy != nil {
		restHy = &hyphens{e: hy.e, style: hy.style, spans: restSpans}
	}
	// Narrower, the line before gives the last its words, until the two
	// take three lines: the widest width at which either happened.
	var best []shapedLine
	lo, hi := float32(1), width
	for hi-lo > balanceStep {
		mid := (lo + hi) / 2
		lines := s.breakLines(rest, p.Style, restSpans, mid, indent, rtl, p.NoBreakWords, restHy)
		if len(lines) == 0 {
			break
		}
		if len(lines) > 2 || lineWords(rest, lines[len(lines)-1]) > 1 {
			lo, best = mid, lines
		} else {
			hi = mid
		}
	}
	if len(best) != 2 || best[1].start == 0 || !hangs(rest[best[1].start-1]) {
		// The line before has no word to spare, only a part of one.
		return shaped
	}
	best = offsetLinesCopy(best, from)
	return append(shaped[:n-2:n-2], best...)
}

// lineWords returns how many words the line sl of text holds, up to two: its
// runs of runes between whitespace, the whitespace ending it left out.
func lineWords(text []rune, sl shapedLine) int {
	n, in := 0, false
	for _, r := range text[sl.start:min(sl.end, len(text))] {
		switch {
		case hangs(r):
			in = false
		case !in:
			in, n = true, n+1
			if n > 1 {
				return n
			}
		}
	}
	return n
}

// hangs reports whether r, ending a line, takes no room in it: any
// whitespace but a no-break space, which CSS neither collapses nor hangs.
func hangs(r rune) bool { return unicode.IsSpace(r) && r != '\u00a0' }

// glyphCount returns how many glyphs a shaped line has.
func glyphCount(sl shapedLine) int {
	n := 0
	for _, run := range sl.runs {
		n += len(run.glyphs)
	}
	return n
}

// line positions a line of the paragraph text, which starts at rune
// offset of the layout, with its top at *y, and moves *y past it. Its
// glyphs go to room, which has room for those of sl; buf is a buffer.
func line(p Params, text []rune, sl shapedLine, offset int, rtl bool, m lineMetrics, y *float32, room []Glyph, buf *[]int, spans []Span) Line {
	line := Line{Start: offset + sl.start, End: offset + sl.end, RTL: rtl, Ascent: m.ascent, Descent: m.descent}
	if cap(room) > 0 {
		line.Glyphs = room
	}
	// Whitespace ending a line takes no room, unless kept.
	trim := sl.end
	if !p.KeepSpaces {
		for trim > sl.start && hangs(text[trim-1]) {
			trim--
		}
	}
	size := p.Style.FontSize()
	x0 := float32(math.MaxFloat32)
	starts := *buf
	for _, run := range sl.runs {
		runSize := size
		if f := run.font; f != nil {
			line.Ascent = max(line.Ascent, f.Ascent)
			line.Descent = max(line.Descent, f.Descent)
			if f.Size > 0 {
				runSize = f.Size // a span of another size
			}
		}
		// A cluster holds the runes up to the next one of its run: the next
		// glyph's, as for most text, whose clusters ascend one to a glyph.
		ascending := clustersAscend(run.glyphs)
		if !ascending {
			starts = starts[:0]
			for _, g := range run.glyphs {
				if g.Cluster >= 0 {
					starts = append(starts, g.Cluster)
				} else {
					// The runes before the ellipsis end where it stands.
					starts = append(starts, sl.mark)
				}
			}
			slices.Sort(starts)
			starts = slices.Compact(starts)
		}
		for k, g := range run.glyphs {
			if g.Cluster < 0 { // the ellipsis
				g.Cluster = offset + sl.mark
			} else {
				if g.Cluster >= trim && g.Cluster < sl.end {
					continue
				}
				next := run.end
				if ascending {
					if k+1 < len(run.glyphs) {
						next = run.glyphs[k+1].Cluster
					}
				} else if i, _ := slices.BinarySearch(starts, g.Cluster); i+1 < len(starts) {
					next = starts[i+1]
				}
				g.Runes = max(next-g.Cluster, 1)
				if sp := spanAt(spans, g.Cluster); sp != nil {
					// A span shifted off the baseline takes its glyphs and
					// the room they need with it.
					shift := sp.BaselineShift
					switch {
					case sp.ObjectWidth > 0:
						// An inline object stands on the baseline, as high
						// as it is and as deep, whatever font its run took.
						g.Object, g.Advance, g.ID = true, sp.ObjectWidth, 0
						line.Ascent = max(line.Ascent, sp.ObjectHeight+shift)
						line.Descent = max(line.Descent, sp.ObjectDescent-shift)
					case shift != 0 && g.Font != nil:
						line.Ascent = max(line.Ascent, g.Font.Ascent+shift)
						line.Descent = max(line.Descent, g.Font.Descent-shift)
					}
					g.Y -= shift
				}
				g.Cluster += offset
			}
			g.Size = runSize
			x0 = min(x0, g.X)
			// Logical width follows the pen, not the glyphs' drawing
			// offsets. Pango may kern "11" by offsetting its second glyph
			// while keeping whole-pixel advances for line breaking.
			line.Width += g.Advance
			line.Glyphs = append(line.Glyphs, g)
		}
	}
	if len(line.Glyphs) == 0 {
		x0 = 0
	}
	line.Width = max(line.Width, 0)
	line.Height = max(m.lineHeight, line.Ascent+line.Descent)
	line.Y = *y
	line.Baseline = *y + (line.Height-line.Ascent-line.Descent)/2 + line.Ascent
	for i := range line.Glyphs {
		line.Glyphs[i].X -= x0
		line.Glyphs[i].Y += line.Baseline
	}
	*y += line.Height
	*buf = starts
	return line
}

// clustersAscend reports whether glyphs have a cluster each, ascending.
func clustersAscend(glyphs []Glyph) bool {
	last := -1
	for i := range glyphs {
		c := glyphs[i].Cluster
		if c <= last {
			return false
		}
		last = c
	}
	return true
}
