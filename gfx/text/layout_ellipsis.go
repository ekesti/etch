package text

import (
	"slices"
	"unicode"
)

// ellipsis ends text cut short, unless Params.Ellipsis gives another.
var ellipsis = []rune{'…'}

// ellipsisSpan strips inline-object, padding, and baseline-shift box fields
// from sp so the ellipsis inherits adjacent typography without turning into an
// invisible inline object box or absorbing span padding (TXTCORE-10).
func ellipsisSpan(sp Span, end int) Span {
	sp.End = end
	sp.ObjectWidth = 0
	sp.ObjectHeight = 0
	sp.ObjectDescent = 0
	sp.PaddingX = 0
	sp.PaddingStart = 0
	sp.BaselineShift = 0
	return sp
}

func hasBoxSpanFields(sp Span) bool {
	return sp.ObjectWidth > 0 || sp.PaddingX != 0 || sp.PaddingStart != 0 || sp.BaselineShift != 0
}

// ellipsize lays out the paragraph text from rune start on one line ending
// with an ellipsis: as many of its graphemes as fit width with it (all of
// them for 0), or nothing where width leaves no room for the ellipsis
// itself. With Params.TruncateMiddle or TruncateStart the ellipsis stands
// in the middle or at the start of the line instead, where ellipsizeInside
// finds room for it.
func (s *System) ellipsize(text []rune, spans []Span, start int, p Params, width float32, rtl bool) shapedLine {
	mark := markOf(p)
	rest := text[start:]
	restSpans := spansIn(spans, start, len(text))
	var baseEllipsis float32
	if width > 0 {
		baseEllipsis = s.markWidthStyle(p.Style, p.Ellipsis, mark, rtl)
		if baseEllipsis > width {
			fitsAnySpan := false
			for _, sp := range restSpans {
				if s.markWidthStyle(sp.style(p.Style), p.Ellipsis, mark, rtl) <= width {
					fitsAnySpan = true
					break
				}
			}
			if !fitsAnySpan {
				return shapedLine{start: start, end: start, mark: start}
			}
		}
	}
	if (p.TruncateMiddle || p.TruncateStart) && width > 0 {
		if l, ok := s.ellipsizeInside(text, spans, start, p, width, rtl); ok {
			return l
		}
	}
	e := s.engine()
	if e == nil {
		return shapedLine{start: start, end: start, mark: start}
	}
	cut := len(rest)
	var cuts []int
	if width > 0 {
		advances := s.clusterAdvances(rest, restSpans, p, rtl)
		var b Boundaries
		b.Reset(rest)
		w := float32(0)
		cut = 0
		// The padding of the spans' pieces before the cut, and the span of
		// the last, which the ellipsis ends.
		pads, k := padded(restSpans), -1
		hasSpans := len(restSpans) > 0
		for cut < len(rest) {
			next := b.NextGrapheme(cut)
			gw := float32(0)
			for _, a := range advances[cut:next] {
				gw += a
			}
			j := k
			if pads || hasSpans {
				j = spanIndex(restSpans, cut)
				if pads && j != k {
					gw += padEnd(restSpans, k) + padBegin(restSpans, j)
				}
			}
			ellW := baseEllipsis
			if hasSpans && j >= 0 && j < len(restSpans) {
				ellW = s.markWidthStyle(restSpans[j].style(p.Style), p.Ellipsis, mark, rtl)
			}
			if w+gw+padEnd(restSpans, j)+ellW > width {
				break
			}
			cuts = append(cuts, cut)
			w += gw
			k = j
			cut = next
		}
	}
	for cut > 0 && unicode.IsSpace(rest[cut-1]) {
		cut--
	}
	shapeCut := func(cut int) shapedLine {
		t := append(append(s.ellipsized[:0], rest[:cut]...), mark...)
		s.ellipsized = t
		out := shapedLine{start: start, end: start + cut, mark: start + cut}
		// The ellipsis takes the typographic style of the text it ends without
		// inheriting inline-object/padding/baseline-shift box fields.
		tSpans := spansIn(restSpans, 0, cut)
		if n := len(tSpans); n > 0 && tSpans[n-1].End == cut {
			if hasBoxSpanFields(tSpans[n-1]) {
				tSpans = append(tSpans, ellipsisSpan(tSpans[n-1], cut+len(mark)))
			} else {
				tSpans[n-1].End += len(mark)
			}
		} else if cut == 0 && len(restSpans) > 0 && restSpans[0].End > 0 {
			tSpans = append(tSpans, ellipsisSpan(restSpans[0], len(mark)))
		}
		for _, l := range e.shape(t, p.Style, tSpans, 0, rtl, false) {
			for _, run := range l.runs {
				run.start, run.end = start+min(run.start, cut), start+min(run.end, cut)
				for i := range run.glyphs {
					if g := &run.glyphs[i]; g.Cluster >= cut {
						g.Cluster = -1
					} else {
						g.Cluster += start
					}
				}
				out.runs = append(out.runs, run)
			}
		}
		return out
	}
	out := shapeCut(cut)
	if width > 0 {
		for {
			w, pad := linePaddedWidth(out, text, spans, p.KeepSpaces)
			if w+pad <= width+1e-3 {
				break
			}
			if cut == 0 {
				return shapedLine{start: start, end: start, mark: start}
			}
			for len(cuts) > 0 && cuts[len(cuts)-1] >= cut {
				cuts = cuts[:len(cuts)-1]
			}
			if len(cuts) > 0 {
				cut = cuts[len(cuts)-1]
				cuts = cuts[:len(cuts)-1]
			} else {
				cut = 0
			}
			for cut > 0 && unicode.IsSpace(rest[cut-1]) {
				cut--
			}
			out = shapeCut(cut)
		}
	}
	return out
}

// ellipsizeInside lays out the paragraph text from rune start on one line
// with an ellipsis in its middle (Params.TruncateMiddle): as many of the
// graphemes starting it and ending it as fit width with the ellipsis
// between them, each going to the side that is the narrower so far, as
// long as it fits. With Params.TruncateStart the line keeps none of
// those starting it, which puts the ellipsis at its start. The line
// holds the runes the ellipsis hides. It reports false where all of them
// fit, which leaves the ellipsis to end the line.
func (s *System) ellipsizeInside(text []rune, spans []Span, start int, p Params, width float32, rtl bool) (shapedLine, bool) {
	rest := text[start:]
	restSpans := spansIn(spans, start, len(text))
	mark := markOf(p)
	markStyle := p.Style
	if len(restSpans) > 0 {
		if p.TruncateStart {
			if idx := spanIndex(restSpans, max(len(rest)-1, 0)); idx < len(restSpans) {
				markStyle = restSpans[idx].style(p.Style)
			}
		} else if restSpans[0].End > 0 {
			markStyle = restSpans[0].style(p.Style)
		}
	}
	room := width - s.markWidthStyle(markStyle, p.Ellipsis, mark, rtl)
	advances := s.clusterAdvances(rest, restSpans, p, rtl)
	var b Boundaries
	b.Reset(rest)
	g := b.graphemes // the start of each grapheme, then len(rest)
	pads := padded(restSpans)
	// The span of grapheme i, where spans pad their pieces.
	span := func(i int) int {
		if !pads {
			return -1
		}
		return spanIndex(restSpans, g[i])
	}
	// The padding between graphemes of spans j and k: the end of j's piece
	// and the start of k's, or none within a span.
	between := func(j, k int) float32 {
		if j == k {
			return 0
		}
		return padEnd(restSpans, j) + padBegin(restSpans, k)
	}
	advance := func(i int) float32 {
		w := float32(0)
		for _, a := range advances[g[i]:g[i+1]] {
			w += a
		}
		return w
	}
	// The line keeps graphemes [0, head) and [tail, n), as wide as headW
	// and tailW with the padding within them, and those of the spans of
	// head's last and tail's first, hk and tk, around the ellipsis.
	n := len(g) - 1
	head, tail := 0, n
	headW, tailW := float32(0), float32(0)
	hk, tk := -1, -1
	for head < tail {
		hj, tj := span(head), span(tail-1)
		hw := headW + advance(head) + between(hk, hj)
		tw := tailW + advance(tail-1) + between(tj, tk)
		headFits := !p.TruncateStart && hw+tailW+between(hj, tk) <= room
		tailFits := headW+tw+between(hk, tj) <= room
		if headFits && (headW <= tailW || !tailFits) {
			headW, hk, head = hw, hj, head+1
		} else if tailFits {
			tailW, tk, tail = tw, tj, tail-1
		} else {
			break
		}
	}
	// When the entire paragraph fits (head == tail), only following paragraphs
	// are cut, so leave ellipsis at line end per Params documentation.
	if head == tail {
		return shapedLine{}, false
	}
	shapeInside := func(head, tail int) (shapedLine, bool) {
		// The ellipsis takes the place of the spaces beside it.
		cut, resume := g[head], g[tail]
		for cut > 0 && unicode.IsSpace(rest[cut-1]) {
			cut--
		}
		for resume < len(rest) && unicode.IsSpace(rest[resume]) {
			resume++
		}
		if head == tail {
			return shapedLine{}, false
		}
		if resume == len(rest) && !p.TruncateStart && head > 0 {
			return shapedLine{}, false
		}
		t := append(append(append(s.ellipsized[:0], rest[:cut]...), mark...), rest[resume:]...)
		s.ellipsized = t
		// The ellipsis takes the typographic style of the text before it, or of
		// the text after it where it starts the line, without inheriting
		// inline-object/padding/baseline-shift box fields; the text after it
		// keeps its own.
		shift := cut + len(mark)
		tSpans := spansIn(restSpans, 0, cut)
		after := spansIn(restSpans, resume, len(rest))
		if k := len(tSpans); k > 0 && tSpans[k-1].End == cut {
			if hasBoxSpanFields(tSpans[k-1]) {
				tSpans = append(tSpans, ellipsisSpan(tSpans[k-1], shift))
			} else {
				tSpans[k-1].End = shift
			}
		} else if cut == 0 && len(after) > 0 {
			tSpans = append(tSpans, ellipsisSpan(after[0], shift))
		} else if cut == 0 && len(restSpans) > 0 {
			idx := spanIndex(restSpans, max(len(rest)-1, 0))
			if idx < len(restSpans) {
				tSpans = append(tSpans, ellipsisSpan(restSpans[idx], shift))
			}
		} else if len(after) > 0 && cut > 0 {
			tSpans = append(tSpans, Span{End: shift})
		}
		for _, sp := range after {
			sp.End += shift
			tSpans = append(tSpans, sp)
		}
		out := shapedLine{start: start, end: len(text), mark: start + cut}
		// A rune of t, as one of the paragraph: those of the ellipsis are at
		// the runes it hides.
		at := func(i int) int {
			if i <= cut {
				return start + i
			}
			return start + resume + max(i-shift, 0)
		}
		if eng := s.engine(); eng != nil {
			for _, l := range eng.shape(t, p.Style, tSpans, 0, rtl, false) {
				for _, run := range l.runs {
					run.start, run.end = at(run.start), at(run.end)
					for i := range run.glyphs {
						if g := &run.glyphs[i]; g.Cluster >= cut && g.Cluster < shift {
							g.Cluster = -1
						} else {
							g.Cluster = at(g.Cluster)
						}
					}
					out.runs = append(out.runs, run)
				}
			}
		}
		return out, true
	}
	for {
		out, ok := shapeInside(head, tail)
		if !ok {
			return shapedLine{}, false
		}
		w, pad := linePaddedWidth(out, text, spans, p.KeepSpaces)
		if w+pad <= width+1e-3 {
			return out, true
		}
		switch {
		case head > 0 && (tail == n || headW >= tailW):
			head--
			headW -= advance(head)
		case tail < n:
			tailW -= advance(tail)
			tail++
		default:
			if p.TruncateStart {
				return shapedLine{start: start, end: start, mark: start}, true
			}
			return shapedLine{}, false
		}
	}
}

// markOf returns the ellipsis of a text, "…" unless Params.Ellipsis gives
// another.
func markOf(p Params) []rune {
	if p.Ellipsis != "" {
		return []rune(p.Ellipsis)
	}
	return ellipsis
}

// markWidth returns the advance of mark, the ellipsis of p, kept for its
// style and direction.
func (s *System) markWidth(p Params, mark []rune, rtl bool) float32 {
	return s.markWidthStyle(p.Style, p.Ellipsis, mark, rtl)
}

func (s *System) markWidthStyle(style Style, markStr string, mark []rune, rtl bool) float32 {
	key := markKey{style: style, mark: markStr, rtl: rtl}
	w, ok := s.marks[key]
	if !ok {
		if eng := s.engine(); eng != nil {
			for _, l := range eng.shape(mark, style, nil, 0, rtl, false) {
				w = max(w, advance(l))
			}
		}
		if len(s.marks) >= 256 {
			clear(s.marks)
		}
		s.marks[key] = w
	}
	return w
}

// clusterAdvances returns the advance of each cluster of text, shaped on
// one line, at its first rune, in a buffer of the system.
func (s *System) clusterAdvances(text []rune, spans []Span, p Params, rtl bool) []float32 {
	s.advances = slices.Grow(s.advances[:0], len(text))[:len(text)]
	advances := s.advances
	clear(advances)
	eng := s.engine()
	if eng == nil {
		return advances
	}
	for _, l := range eng.shape(text, p.Style, spans, 0, rtl, false) {
		for _, run := range l.runs {
			for _, g := range run.glyphs {
				if g.Cluster >= 0 && g.Cluster < len(text) {
					advances[g.Cluster] += g.Advance
				}
			}
		}
	}
	return advances
}

// advance returns the width a shaped line's glyphs take.
func advance(l shapedLine) float32 {
	var width float32
	for _, run := range l.runs {
		for _, g := range run.glyphs {
			width += g.Advance
		}
	}
	return max(width, 0)
}
