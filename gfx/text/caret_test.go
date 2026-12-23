package text

import (
	"slices"
	"strings"
	"testing"
)

// Fixed advances keep geometry regressions independent of installed fonts.
func mixedLayout() *Layout {
	runes := []rune("abc אבג def")
	l := &Layout{Runes: runes, Lines: []Line{{Start: 0, End: len(runes), Width: 110, Height: 20}}}
	for i := range runes {
		x, rtl := float32(i*10), i >= 4 && i < 7
		if rtl {
			x = float32((10 - i) * 10)
		}
		l.Lines[0].Glyphs = append(l.Lines[0].Glyphs, Glyph{X: x, Advance: 10, Cluster: i, Runes: 1, RTL: rtl})
	}
	return l
}

func TestVisualCaretAffinityAndNavigation(t *testing.T) {
	t.Parallel()
	l := mixedLayout()
	a, _, _ := l.CaretAt(CaretPosition{4, Upstream})
	b, _, _ := l.CaretAt(CaretPosition{4, Downstream})
	if a != 40 || b != 70 {
		t.Fatalf("bidi edges %v %v", a, b)
	}
	p := CaretPosition{3, Downstream}
	for _, want := range []CaretPosition{{4, Upstream}, {6, Downstream}, {5, Downstream}, {4, Downstream}, {8, Upstream}} {
		p = l.MoveCaret(p, 1)
		if p != want {
			t.Fatalf("right: got %+v want %+v", p, want)
		}
	}
	for _, want := range []CaretPosition{{7, Downstream}, {5, Upstream}, {6, Upstream}, {7, Upstream}, {3, Downstream}} {
		p = l.MoveCaret(p, -1)
		if p != want {
			t.Fatalf("left: got %+v want %+v", p, want)
		}
	}
}

func TestVisualSelectionKeepsBidiGaps(t *testing.T) {
	t.Parallel()
	l := mixedLayout()
	ranges := l.SelectionRanges(CaretPosition{6, Downstream}, CaretPosition{8, Upstream})
	if !slices.Equal(ranges, []Range{{4, 6}, {7, 8}}) {
		t.Fatalf("selection %v", ranges)
	}
	var rects []Rect
	for _, r := range ranges {
		rects = append(rects, l.SelectionVisual(r.Start, r.End, false)...)
	}
	if len(rects) != 2 || rects[0].X != 50 || rects[1].X != 70 {
		t.Fatalf("bidi rectangles %v", rects)
	}
}

func TestVisualCaretFractionalRunEdges(t *testing.T) {
	t.Parallel()
	l := mixedLayout()
	l.Lines[0].Glyphs[4].Advance += 0.00001
	p := l.MoveCaret(CaretPosition{Index: 5}, 1)
	if p != (CaretPosition{Index: 4, Affinity: Downstream}) {
		t.Fatalf("rounding selected the wrong run edge: %+v", p)
	}
}

func TestVisualCaretWrapAndGraphemes(t *testing.T) {
	t.Parallel()
	l := &Layout{Runes: []rune("é😀x"), Lines: []Line{
		{Start: 0, End: 3, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 2}, {X: 10, Advance: 10, Cluster: 2, Runes: 1}}},
		{Start: 3, End: 4, Y: 20, Width: 10, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 3, Runes: 1}}},
	}}
	p := l.MoveCaret(CaretPosition{}, 1)
	if p.Index != 2 {
		t.Fatalf("split grapheme %+v", p)
	}
	_, up, _ := l.CaretAt(CaretPosition{3, Upstream})
	_, down, _ := l.CaretAt(CaretPosition{3, Downstream})
	if up != 0 || down != 20 {
		t.Fatalf("wrap affinity %v %v", up, down)
	}
	p = l.PositionAt(20, 10)
	if p != (CaretPosition{3, Upstream}) {
		t.Fatalf("wrap hit %+v", p)
	}
	p = l.MoveCaret(p, 1)
	if p.Index != 3 || p.Affinity != Downstream {
		t.Fatalf("wrap movement %+v", p)
	}
}

// A trimmed wrap space shares the last visible glyph's edge. Choosing the
// later offset on a tie would copy whitespace the pointer never crossed.
func TestVisualCaretHitBeforeTrimmedWrapSpace(t *testing.T) {
	t.Parallel()
	l := &Layout{Runes: []rune("ab cd"), Lines: []Line{
		{Start: 0, End: 3, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 1}, {X: 10, Advance: 10, Cluster: 1, Runes: 1}}},
		{Start: 3, End: 5, Y: 20, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 3, Runes: 1}, {X: 10, Advance: 10, Cluster: 4, Runes: 1}}},
	}}
	x, y, h := l.Caret(2)
	if p := l.PositionAt(x, y+h/2); p != (CaretPosition{Index: 2, Affinity: Upstream}) {
		t.Fatalf("hit before trimmed space selected %+v", p)
	}
}

// Compare the line filter with the original glyph-by-glyph scan. Fixed geometry
// covers every boundary without depending on platform fonts or shaping engines.
func TestSelectionVisualLineSkipMatchesFullScan(t *testing.T) {
	t.Parallel()
	wrapped := &Layout{Runes: []rune("aaaa bbbb\ncccc dddd")}
	for _, span := range [][2]int{{0, 5}, {5, 9}, {10, 19}} {
		line := Line{Start: span[0], End: span[1], Width: float32((span[1] - span[0]) * 10), Height: 20, Y: float32(len(wrapped.Lines) * 20)}
		for i := span[0]; i < span[1]; i++ {
			line.Glyphs = append(line.Glyphs, Glyph{X: float32((i - span[0]) * 10), Advance: 10, Cluster: i, Runes: 1})
		}
		wrapped.Lines = append(wrapped.Lines, line)
	}
	// The initial and final empty lines and the consecutive newlines all have
	// selectable newline boxes, even though they contain no glyphs.
	emptyLines := &Layout{Runes: []rune("\nx\n\n"), Lines: []Line{
		{Start: 0, End: 0, Height: 20},
		{Start: 1, End: 2, Y: 20, Width: 10, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 1, Runes: 1}}},
		{Start: 3, End: 3, Y: 40, Height: 20, RTL: true},
		{Start: 4, End: 4, Y: 60, Height: 20},
	}}
	// A bidi line between two wrapped lines also has a cluster with multiple
	// glyphs and runes, plus an ellipsis (zero runes) on the final line.
	bidi := mixedLayout()
	bidi.Runes = append([]rune("fi"), append(bidi.Runes, 'x')...)
	bidi.Lines[0].Start, bidi.Lines[0].End = 2, len(bidi.Runes)-1
	bidi.Lines[0].Y = 20
	for i := range bidi.Lines[0].Glyphs {
		bidi.Lines[0].Glyphs[i].Cluster += 2
	}
	bidi.Lines = append([]Line{{Start: 0, End: 2, Width: 20, Height: 20, Glyphs: []Glyph{
		{Advance: 12, Cluster: 0, Runes: 2}, {X: 10, Advance: 10, Cluster: 0, Runes: 2},
	}}}, bidi.Lines...)
	bidi.Lines = append(bidi.Lines, Line{Start: len(bidi.Runes) - 1, End: len(bidi.Runes), Y: 40, Width: 20, Height: 20, Glyphs: []Glyph{
		{Advance: 10, Cluster: len(bidi.Runes) - 1, Runes: 1}, {X: 10, Advance: 10, Cluster: len(bidi.Runes), Runes: 0},
	}})
	for _, tc := range []struct {
		name   string
		layout *Layout
	}{
		{"wrapped", wrapped}, {"empty_lines", emptyLines}, {"bidi_ligature", bidi},
		{"empty", &Layout{Lines: []Line{{Height: 20}}}},
		{"no_lines", &Layout{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for start := -1; start <= len(tc.layout.Runes)+1; start++ {
				for end := -1; end <= len(tc.layout.Runes)+1; end++ {
					for _, on := range []bool{false, true} {
						got := tc.layout.SelectionVisual(start, end, on)
						want := selectionVisualFullScan(tc.layout, start, end, on)
						if !slices.Equal(got, want) {
							t.Fatalf("range %d..%d on=%v: got %v, full scan %v", start, end, on, got, want)
						}
					}
				}
			}
		})
	}
}

// selectionVisualFullScan preserves the pre-filter implementation as an oracle:
// changes to which lines are visited must preserve its rectangles exactly.
func selectionVisualFullScan(l *Layout, start, end int, on bool) []Rect {
	if start > end {
		start, end = end, start
	}
	if on {
		end = len(l.Runes) + 1
	}
	var out []Rect
	for li := range l.Lines {
		line := &l.Lines[li]
		var pieces []Rect
		for i := 0; i < len(line.Glyphs); {
			first := line.Glyphs[i]
			x0, x1 := first.X, first.X+first.Advance
			i++
			for i < len(line.Glyphs) && line.Glyphs[i].Cluster == first.Cluster && line.Glyphs[i].Runes == first.Runes {
				x0, x1 = min(x0, line.Glyphs[i].X), max(x1, line.Glyphs[i].X+line.Glyphs[i].Advance)
				i++
			}
			a, z := max(start, first.Cluster), min(end, first.Cluster+first.Runes)
			if a >= z || first.Runes <= 0 {
				continue
			}
			width := x1 - x0
			left, right := float32(a-first.Cluster)/float32(first.Runes), float32(z-first.Cluster)/float32(first.Runes)
			if first.RTL {
				left, right = 1-right, 1-left
			}
			pieces = append(pieces, Rect{x0 + left*width, line.Y, (right - left) * width, line.Height})
		}
		if start <= line.End && end > line.End && (li < len(l.Lines)-1 && l.Lines[li+1].Start > line.End || li == len(l.Lines)-1 && on) {
			x, width := line.X+line.Width, l.Params.Style.FontSize()/3
			if line.RTL {
				x = line.X - width
			}
			pieces = append(pieces, Rect{x, line.Y, width, line.Height})
		}
		slices.SortFunc(pieces, func(a, b Rect) int {
			if a.X < b.X {
				return -1
			}
			if a.X > b.X {
				return 1
			}
			return 0
		})
		for _, r := range pieces {
			if r.W <= 0 {
				continue
			}
			if n := len(out); n > 0 && out[n-1].Y == r.Y && out[n-1].X+out[n-1].W >= r.X-0.01 {
				out[n-1].W = max(out[n-1].X+out[n-1].W, r.X+r.W) - out[n-1].X
			} else {
				out = append(out, r)
			}
		}
	}
	return out
}

// TestVisualStopsMatchesFullScan compares visualStops with the original
// pairwise scan as an oracle, on fixtures for every stop source: glyph
// edges, fractionally split clusters, bidi runs, offsets only the boundary
// sweep visits (trimmed wrap spaces, empty lines) and glyphs outside the
// line's range. Fixed geometry covers every boundary without depending on
// platform fonts or shaping engines.
func TestVisualStopsMatchesFullScan(t *testing.T) {
	t.Parallel()
	var long strings.Builder
	for i := 0; i < 4096; i++ {
		long.WriteRune('a')
		if i%7 == 3 {
			long.WriteRune('\u0301')
		}
	}
	// Duplicate clusters append two stops at one offset, a ligature shares
	// one cluster between glyphs, and the ellipsis has no runes at all.
	ligature := mixedLayout()
	ligature.Runes = append([]rune("fi"), append(ligature.Runes, 'x')...)
	ligature.Lines[0].Start, ligature.Lines[0].End = 2, len(ligature.Runes)-1
	ligature.Lines[0].Y = 20
	for i := range ligature.Lines[0].Glyphs {
		ligature.Lines[0].Glyphs[i].Cluster += 2
	}
	ligature.Lines = append([]Line{{Start: 0, End: 2, Width: 20, Height: 20, Glyphs: []Glyph{
		{Advance: 12, Cluster: 0, Runes: 2}, {X: 10, Advance: 10, Cluster: 0, Runes: 2},
	}}}, ligature.Lines...)
	ligature.Lines = append(ligature.Lines, Line{Start: len(ligature.Runes) - 1, End: len(ligature.Runes), Y: 40, Width: 20, Height: 20, Glyphs: []Glyph{
		{Advance: 10, Cluster: len(ligature.Runes) - 1, Runes: 1}, {X: 10, Advance: 10, Cluster: len(ligature.Runes), Runes: 0},
	}})
	for _, tc := range []struct {
		name   string
		layout *Layout
	}{
		{"ascii", graphemeLayout("hello world")},
		{"crlf", graphemeLayout("a\r\nb")},
		{"emoji_zwj", graphemeLayout("\U0001F468\u200D\U0001F469\u200D\U0001F466x")},
		{"flags", graphemeLayout("🇯🇵🇯🇵")},
		{"cjk", graphemeLayout("你好世界")},
		{"combining", graphemeLayout("a\u0301e\u0327x")},
		{"trailing_spaces", graphemeLayout("ab  ")},
		{"rtl_bidi", mixedLayout()},
		{"long_mixed", graphemeLayout(long.String())},
		{"wrapped_trimmed_space", &Layout{Runes: []rune("ab cd"), Lines: []Line{
			{Start: 0, End: 3, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 1}, {X: 10, Advance: 10, Cluster: 1, Runes: 1}}},
			{Start: 3, End: 5, Y: 20, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 3, Runes: 1}, {X: 10, Advance: 10, Cluster: 4, Runes: 1}}},
		}}},
		{"empty_lines", &Layout{Runes: []rune("\nx\n\n"), Lines: []Line{
			{Start: 0, End: 0, Height: 20},
			{Start: 1, End: 2, Y: 20, Width: 10, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 1, Runes: 1}}},
			{Start: 3, End: 3, Y: 40, Height: 20, RTL: true},
			{Start: 4, End: 4, Y: 60, Height: 20},
		}}},
		{"ligature", ligature},
		{"glyphs_outside_line", &Layout{Runes: []rune("abcd"), Lines: []Line{
			{Start: 0, End: 2, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 3, Runes: 1}}},
			{Start: 2, End: 4, Y: 20, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 1}}},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for li := range tc.layout.Lines {
				got := tc.layout.visualStops(li)
				want := visualStopsFullScan(tc.layout, li)
				if !slices.Equal(got, want) {
					t.Fatalf("line %d: got %v, full scan %v", li, got, want)
				}
			}
		})
	}
}

// graphemeLayout lays out s as one line of fixed-advance glyphs, one per
// grapheme at the offsets the segmenter reports, so multi-rune graphemes
// split their edge positions fractionally.
func graphemeLayout(s string) *Layout {
	runes := []rune(s)
	var b Boundaries
	b.Reset(runes)
	offsets := b.GraphemeOffsets()
	l := &Layout{Runes: runes, Lines: []Line{{Start: 0, End: len(runes), Width: float32(len(runes)) * 10, Height: 20}}}
	for k := 0; k+1 < len(offsets); k++ {
		l.Lines[0].Glyphs = append(l.Lines[0].Glyphs, Glyph{X: float32(offsets[k]) * 10, Advance: 10, Cluster: offsets[k], Runes: offsets[k+1] - offsets[k]})
	}
	return l
}

// visualStopsFullScan preserves the pre-mask implementation as an oracle:
// it rebuilds a line's stops with the original pairwise ContainsFunc scan,
// without touching the cache.
func visualStopsFullScan(l *Layout, li int) []caretStop {
	line := &l.Lines[li]
	if l.boundaries == nil {
		var b Boundaries
		b.Reset(l.Runes)
		l.boundaries = b.GraphemeOffsets()
	}
	var stops []caretStop
	ed := line.ensureEdit()
	ed.upstream = slices.Clone(line.lineCarets())
	for i := 0; i < len(line.Glyphs); {
		g := line.Glyphs[i]
		x0, x1 := g.X, g.X+g.Advance
		i++
		for i < len(line.Glyphs) && line.Glyphs[i].Cluster == g.Cluster && line.Glyphs[i].Runes == g.Runes {
			x0 = min(x0, line.Glyphs[i].X)
			x1 = max(x1, line.Glyphs[i].X+line.Glyphs[i].Advance)
			i++
		}
		if g.Runes <= 0 {
			continue
		}
		for k := 0; k <= g.Runes; k++ {
			at := g.Cluster + k
			if _, ok := slices.BinarySearch(l.boundaries, at); !ok {
				continue
			}
			x := x0 + (x1-x0)*float32(k)/float32(g.Runes)
			if g.RTL {
				x = x1 - (x1-x0)*float32(k)/float32(g.Runes)
			}
			affinity, arrival := Downstream, 0
			if k == 0 {
				arrival = -1
			}
			if k == g.Runes {
				affinity, arrival = Upstream, 1
			}
			if g.RTL {
				arrival = -arrival
			}
			if affinity == Upstream && at >= line.Start && at <= line.End {
				ed.upstream[at-line.Start] = x
			}
			stops = append(stops, caretStop{CaretPosition{at, affinity}, x, arrival})
		}
	}
	// Keep trimmed spaces and empty lines navigable too.
	carets := line.lineCarets()
	first, _ := slices.BinarySearch(l.boundaries, line.Start)
	for k := first; k < len(l.boundaries) && l.boundaries[k] <= line.End; k++ {
		at := l.boundaries[k]
		if !slices.ContainsFunc(stops, func(s caretStop) bool { return s.position.Index == at }) {
			aff := Downstream
			if at == line.End && line.End > line.Start {
				aff = Upstream
			}
			stops = append(stops, caretStop{CaretPosition{at, aff}, carets[at-line.Start], 0})
		}
	}
	if len(stops) == 0 {
		stops = append(stops, caretStop{CaretPosition{line.Start, Downstream}, line.X, 0})
	}
	slices.SortStableFunc(stops, func(a, b caretStop) int {
		if a.x < b.x {
			return -1
		}
		if a.x > b.x {
			return 1
		}
		return 0
	})
	return stops
}

func TestNextAndPrevGraphemeBoundaries(t *testing.T) {
	t.Parallel()
	zwjFamily := "\U0001F469\u200D\U0001F469\u200D\U0001F467"
	samples := []string{
		"",
		"abcdef\nghi",
		"a\r\nb\nc",
		"e\u0301x\u0301",
		"a" + zwjFamily + "b",
	}
	for _, s := range samples {
		runes := []rune(s)
		var b Boundaries
		b.Reset(runes)
		l := graphemeLayout(s)
		for i := -1; i <= len(runes)+2; i++ {
			gotLayout := l.NextGrapheme(i)
			gotBound := b.NextGrapheme(i)
			if gotLayout != gotBound {
				t.Fatalf("%q i=%d: Layout.NextGrapheme=%d, Boundaries.NextGrapheme=%d", s, i, gotLayout, gotBound)
			}
			// Compare PrevGrapheme against direct scan of GraphemeOffsets.
			offsets := b.GraphemeOffsets()
			wantPrev := 0
			for _, g := range offsets {
				if g >= i {
					break
				}
				wantPrev = g
			}
			if gotPrev := b.PrevGrapheme(i); gotPrev != wantPrev {
				t.Fatalf("%q i=%d: PrevGrapheme=%d, want %d", s, i, gotPrev, wantPrev)
			}
		}
	}
	// Verify ASCII fast path matches LF and does not fold CRLF.
	var lf, crlf Boundaries
	lf.Reset([]rune("ab\ncd"))
	crlf.Reset([]rune("ab\r\ncd"))
	if !slices.Equal(lf.GraphemeOffsets(), []int{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("LF offsets = %v, want [0 1 2 3 4 5]", lf.GraphemeOffsets())
	}
	if !slices.Equal(crlf.GraphemeOffsets(), []int{0, 1, 2, 4, 5, 6}) {
		t.Fatalf("CRLF offsets = %v, want [0 1 2 4 5 6]", crlf.GraphemeOffsets())
	}
	if got := (&Layout{Runes: []rune("a\r\nb")}).NextGrapheme(1); got != 3 {
		t.Fatalf("CRLF NextGrapheme(1) = %d, want 3", got)
	}
}

func TestMoveCaretAcrossTrimmedWrapSpaceLTRAndRTL(t *testing.T) {
	t.Parallel()
	// LTR wrapped line with trimmed wrap space [2, 3).
	ltr := &Layout{Runes: []rune("ab cd"), Lines: []Line{
		{Start: 0, End: 3, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 1}, {X: 10, Advance: 10, Cluster: 1, Runes: 1}}},
		{Start: 3, End: 5, Y: 20, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 3, Runes: 1}, {X: 10, Advance: 10, Cluster: 4, Runes: 1}}},
	}}
	// Moving left from line 1 start must land on line 0 with Upstream affinity
	// instead of returning {3, Downstream} and trapping the caret.
	p := CaretPosition{Index: 3, Affinity: Downstream}
	p = ltr.MoveCaret(p, -1)
	if p != (CaretPosition{Index: 3, Affinity: Upstream}) {
		t.Fatalf("LTR left across trimmed wrap space = %+v, want {3 Upstream}", p)
	}
	if li := ltr.CaretLine(p); li != 0 {
		t.Fatalf("LTR CaretLine(%+v) = %d, want 0", p, li)
	}
	p = ltr.MoveCaret(p, -1)
	if p != (CaretPosition{Index: 1, Affinity: Downstream}) {
		t.Fatalf("LTR second left on line 0 = %+v, want {1 Downstream}", p)
	}
	p = ltr.MoveCaret(p, -1)
	if p != (CaretPosition{Index: 0, Affinity: Downstream}) {
		t.Fatalf("LTR third left to start = %+v, want {0 Downstream}", p)
	}
	// Moving right from line 0 end returns to line 1 start.
	if r := ltr.MoveCaret(CaretPosition{Index: 3, Affinity: Upstream}, 1); r != (CaretPosition{Index: 3, Affinity: Downstream}) {
		t.Fatalf("LTR right from {3 Upstream} = %+v, want {3 Downstream}", r)
	}
	// Multi-space trimmed wrap ("ab  cd").
	multi := &Layout{Runes: []rune("ab  cd"), Lines: []Line{
		{Start: 0, End: 4, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 1}, {X: 10, Advance: 10, Cluster: 1, Runes: 1}}},
		{Start: 4, End: 6, Y: 20, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 4, Runes: 1}, {X: 10, Advance: 10, Cluster: 5, Runes: 1}}},
	}}
	if mp := multi.MoveCaret(CaretPosition{Index: 4, Affinity: Downstream}, -1); mp != (CaretPosition{Index: 4, Affinity: Upstream}) {
		t.Fatalf("LTR multi-space left = %+v, want {4 Upstream}", mp)
	}

	// RTL symmetric wrapped line with trimmed wrap space [2, 3).
	rtl := &Layout{Runes: []rune("אב גד"), Lines: []Line{
		{Start: 0, End: 3, Width: 20, Height: 20, RTL: true, Glyphs: []Glyph{
			{X: 0, Advance: 10, Cluster: 1, Runes: 1, RTL: true},
			{X: 10, Advance: 10, Cluster: 0, Runes: 1, RTL: true},
		}},
		{Start: 3, End: 5, Y: 20, Width: 20, Height: 20, RTL: true, Glyphs: []Glyph{
			{X: 0, Advance: 10, Cluster: 4, Runes: 1, RTL: true},
			{X: 10, Advance: 10, Cluster: 3, Runes: 1, RTL: true},
		}},
	}}
	// Hit before trimmed space on RTL line 0 must still pick index 2.
	if hit := rtl.PositionAt(0, 10); hit != (CaretPosition{Index: 2, Affinity: Upstream}) {
		t.Fatalf("RTL hit before trimmed space = %+v, want {2 Upstream}", hit)
	}
	// Moving right (+1) from RTL line 1 start enters line 0 at {3, Upstream}.
	rp := rtl.MoveCaret(CaretPosition{Index: 3, Affinity: Downstream}, 1)
	if rp != (CaretPosition{Index: 3, Affinity: Upstream}) {
		t.Fatalf("RTL right across trimmed wrap space = %+v, want {3 Upstream}", rp)
	}
	if li := rtl.CaretLine(rp); li != 0 {
		t.Fatalf("RTL CaretLine(%+v) = %d, want 0", rp, li)
	}
	rp = rtl.MoveCaret(rp, 1)
	if rp != (CaretPosition{Index: 1, Affinity: Downstream}) {
		t.Fatalf("RTL second right on line 0 = %+v, want {1 Downstream}", rp)
	}
	rp = rtl.MoveCaret(rp, 1)
	if rp != (CaretPosition{Index: 0, Affinity: Downstream}) {
		t.Fatalf("RTL third right to start = %+v, want {0 Downstream}", rp)
	}
	// Moving left (-1) from RTL line 0 end enters line 1 start.
	if back := rtl.MoveCaret(CaretPosition{Index: 3, Affinity: Upstream}, -1); back != (CaretPosition{Index: 3, Affinity: Downstream}) {
		t.Fatalf("RTL left from {3 Upstream} = %+v, want {3 Downstream}", back)
	}
}

func TestSelectionRangesWrappedSpacesAndZeroWidth(t *testing.T) {
	t.Parallel()
	// LTR soft wrap with trimmed wrap space [2, 3).
	ltr := &Layout{Runes: []rune("ab cd"), Lines: []Line{
		{Start: 0, End: 3, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 0, Runes: 1}, {X: 10, Advance: 10, Cluster: 1, Runes: 1}}},
		{Start: 3, End: 5, Y: 20, Width: 20, Height: 20, Glyphs: []Glyph{{Advance: 10, Cluster: 3, Runes: 1}, {X: 10, Advance: 10, Cluster: 4, Runes: 1}}},
	}}
	// Multi-line selection must include the wrapped space [2, 3).
	if got := ltr.SelectionRanges(CaretPosition{0, Downstream}, CaretPosition{5, Upstream}); !slices.Equal(got, []Range{{0, 5}}) {
		t.Fatalf("LTR multi-line selection = %v, want [{0 5}]", got)
	}
	if got := ltr.SelectionRanges(CaretPosition{2, Upstream}, CaretPosition{4, Upstream}); !slices.Equal(got, []Range{{2, 4}}) {
		t.Fatalf("LTR selection starting before trimmed space = %v, want [{2 4}]", got)
	}
	// Same-line selection ending at the trimmed space edge must NOT pull in [2, 3).
	if got := ltr.SelectionRanges(CaretPosition{0, Downstream}, CaretPosition{2, Upstream}); !slices.Equal(got, []Range{{0, 2}}) {
		t.Fatalf("LTR same-line selection = %v, want [{0 2}]", got)
	}
	// Empty selection at trimmed space edge must stay empty.
	if got := ltr.SelectionRanges(CaretPosition{2, Upstream}, CaretPosition{2, Upstream}); len(got) != 0 {
		t.Fatalf("LTR empty selection = %v, want empty", got)
	}

	// RTL soft wrap with trimmed wrap space [2, 3).
	rtl := &Layout{Runes: []rune("אב גד"), Lines: []Line{
		{Start: 0, End: 3, Width: 20, Height: 20, RTL: true, Glyphs: []Glyph{
			{X: 0, Advance: 10, Cluster: 1, Runes: 1, RTL: true},
			{X: 10, Advance: 10, Cluster: 0, Runes: 1, RTL: true},
		}},
		{Start: 3, End: 5, Y: 20, Width: 20, Height: 20, RTL: true, Glyphs: []Glyph{
			{X: 0, Advance: 10, Cluster: 4, Runes: 1, RTL: true},
			{X: 10, Advance: 10, Cluster: 3, Runes: 1, RTL: true},
		}},
	}}
	if got := rtl.SelectionRanges(CaretPosition{0, Downstream}, CaretPosition{5, Upstream}); !slices.Equal(got, []Range{{0, 5}}) {
		t.Fatalf("RTL multi-line selection = %v, want [{0 5}]", got)
	}
	if got := rtl.SelectionRanges(CaretPosition{0, Downstream}, CaretPosition{2, Upstream}); !slices.Equal(got, []Range{{0, 2}}) {
		t.Fatalf("RTL same-line selection = %v, want [{0 2}]", got)
	}

	// Zero-width interior grapheme (U+200B) is included when strictly inside
	// the visual span, and excluded on boundary/empty selections.
	zw := &Layout{Runes: []rune("ab\u200Bcd"), Lines: []Line{
		{Start: 0, End: 5, Width: 40, Height: 20, Glyphs: []Glyph{
			{X: 0, Advance: 10, Cluster: 0, Runes: 1},
			{X: 10, Advance: 10, Cluster: 1, Runes: 1},
			{X: 20, Advance: 10, Cluster: 3, Runes: 1},
			{X: 30, Advance: 10, Cluster: 4, Runes: 1},
		}},
	}}
	if got := zw.SelectionRanges(CaretPosition{0, Downstream}, CaretPosition{5, Upstream}); !slices.Equal(got, []Range{{0, 5}}) {
		t.Fatalf("interior zero-width selection = %v, want [{0 5}]", got)
	}
	if got := zw.SelectionRanges(CaretPosition{0, Downstream}, CaretPosition{2, Upstream}); !slices.Equal(got, []Range{{0, 2}}) {
		t.Fatalf("boundary zero-width selection = %v, want [{0 2}]", got)
	}
	if got := zw.SelectionRanges(CaretPosition{2, Downstream}, CaretPosition{2, Downstream}); len(got) != 0 {
		t.Fatalf("empty zero-width selection = %v, want empty", got)
	}
}
