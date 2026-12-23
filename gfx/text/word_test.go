package text

import (
	"slices"
	"testing"
)

func TestStandsAlone(t *testing.T) {
	t.Parallel()
	for _, r := range "我们公园今日直骨々あをはカタナーｶｰ" {
		if !StandsAlone(r) || !IsWordRune(r) {
			t.Errorf("%q: StandsAlone %v, IsWordRune %v", r, StandsAlone(r), IsWordRune(r))
		}
	}
	// Spaced scripts, Hangul among them, digits, punctuation and spaces.
	for _, r := range "aZé_9жω한글ไทย，。、「」 \n　！１" {
		if StandsAlone(r) {
			t.Errorf("%q stands alone", r)
		}
	}
}

func TestWordBoundary(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b rune
		want bool
	}{
		{'a', 'b', false}, {'a', '_', false}, {'9', 'x', false}, {'한', '글', false},
		{'a', ' ', true}, {',', ' ', false}, {'a', '中', true}, {'中', 'a', true},
		{'今', '日', true}, {'は', '直', true}, {'カ', 'タ', true}, {'中', '，', true},
	} {
		if got := WordBoundary(c.a, c.b); got != c.want {
			t.Errorf("WordBoundary(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// words walks s with next from 0 (and prev from its end) and returns the
// offsets it stops at.
func words(s string, step func(*Boundaries, int) int, from int) []int {
	var b Boundaries
	b.Reset([]rune(s))
	var stops []int
	for i := from; ; {
		j := step(&b, i)
		if j == i {
			return stops
		}
		stops, i = append(stops, j), j
	}
}

func TestWordMovement(t *testing.T) {
	t.Parallel()
	next := (*Boundaries).NextWord
	prev := (*Boundaries).PrevWord
	for _, c := range []struct {
		s           string
		right, left []int
	}{
		{"hello brave new_world", []int{5, 11, 21}, []int{12, 6, 0}},
		{"한국어 문장", []int{3, 6}, []int{4, 0}},
		{"我们去公园", []int{1, 2, 3, 4, 5}, []int{4, 3, 2, 1, 0}},
		{"今天，好", []int{1, 2, 4}, []int{3, 1, 0}},
		{"今日は直接骨を見た", []int{1, 2, 3, 4, 5, 6, 7, 8, 9}, []int{8, 7, 6, 5, 4, 3, 2, 1, 0}},
		{"Go语言 is fun", []int{2, 3, 4, 7, 11}, []int{8, 5, 3, 2, 0}},
		{"カタカナとabc", []int{1, 2, 3, 4, 5, 8}, []int{5, 4, 3, 2, 1, 0}},
	} {
		n := len([]rune(c.s))
		if got := words(c.s, next, 0); !slices.Equal(got, c.right) {
			t.Errorf("%q: NextWord stops at %v, want %v", c.s, got, c.right)
		}
		if got := words(c.s, prev, n); !slices.Equal(got, c.left) {
			t.Errorf("%q: PrevWord stops at %v, want %v", c.s, got, c.left)
		}
	}
}

func TestWordAtCJK(t *testing.T) {
	t.Parallel()
	s := "say 我们去，ok_1\nx"
	var b Boundaries
	b.Reset([]rune(s))
	for _, c := range []struct{ i, start, end int }{
		{0, 0, 3}, {3, 3, 4}, {4, 4, 5}, {5, 5, 6}, {6, 6, 7}, {7, 7, 8}, {8, 8, 12}, {11, 8, 12}, {12, 12, 12}, {13, 13, 14},
	} {
		if a, z := b.WordAt(c.i); a != c.start || z != c.end {
			t.Errorf("WordAt(%d) = %d, %d, want %d, %d", c.i, a, z, c.start, c.end)
		}
	}
}

// TXTCORE-13: verify NextWord/PrevWord/WordAt clamp out-of-range indices without
// panicking, and AppendLineRangeRects does not corrupt or merge across prior dst entries.
func TestWordClampingAndAppendLineRangeRects(t *testing.T) {
	t.Parallel()
	var b Boundaries
	b.Reset([]rune("hello world"))
	if got := b.NextWord(-5); got != 5 {
		t.Fatalf("NextWord(-5) = %d, want 5", got)
	}
	if got := b.NextWord(999); got != 11 {
		t.Fatalf("NextWord(999) = %d, want 11", got)
	}
	if got := b.PrevWord(-5); got != 0 {
		t.Fatalf("PrevWord(-5) = %d, want 0", got)
	}
	if got := b.PrevWord(999); got != 6 {
		t.Fatalf("PrevWord(999) = %d, want 6", got)
	}
	if a, z := b.WordAt(-5); a != 0 || z != 5 {
		t.Fatalf("WordAt(-5) = (%d, %d), want (0, 5)", a, z)
	}
	if a, z := b.WordAt(999); a != 6 || z != 11 {
		t.Fatalf("WordAt(999) = (%d, %d), want (6, 11)", a, z)
	}

	s := newSystem()
	defer s.closeEngine()
	// DocLayout.AppendLineRangeRects across 2 paragraphs must not merge/drop paragraph 1
	// onto paragraph 0's Y==0 rect before shifting by paraY.
	dl := NewDocLayout(s, Params{Style: Style{Size: 14}}, NewSource("First paragraph text\nSecond paragraph text"))
	dl.EnsureWindow(0, 200)
	y0 := dl.ParagraphY(0)
	y1 := dl.ParagraphY(1)
	if y1 <= y0 {
		t.Fatalf("expected paragraph 1 below paragraph 0: y0=%v y1=%v", y0, y1)
	}
	rStart1, _ := dl.Source().ParagraphRuneRange(1)
	var dst []Rect
	dst = dl.AppendLineRangeRects(dst, 0, 0, y0, 6, 15)              // "paragraph" on para 0 (X > 0, Y == 0)
	dst = dl.AppendLineRangeRects(dst, 1, 0, y1, rStart1, rStart1+6) // "Second" on para 1 (X == 0, local Y == 0)
	if len(dst) != 2 {
		t.Fatalf("DocLayout.AppendLineRangeRects across 2 paras returned %d rects (%+v), want 2", len(dst), dst)
	}
	if dst[1].Y != y1 || dst[1].W <= 0 {
		t.Fatalf("paragraph 1 rect corrupted: got %+v, want Y=%v W>0", dst[1], y1)
	}
}

// TXTCORE-14: verify isRTL distinguishes Arabic-Indic digits from RTL letters
// and handles RLM (U+200F), ALM (U+061C), and LRM (U+200E).
func TestIsRTLMarksAndDigits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text    string
		neutral bool
		want    bool
	}{
		{"\u0661\u0662\u0663 hello", false, false}, // Arabic-Indic digits + Latin -> LTR
		{"\u066A hello", false, false},             // Arabic percent sign + Latin -> LTR
		{"\u200f123", false, true},                 // RLM -> RTL
		{"\u061c123", false, true},                 // ALM -> RTL
		{"\u200eمرحبا", true, false},               // LRM -> LTR
		{"مرحبا", false, true},                     // Arabic letters -> RTL
		{"שלום", false, true},                      // Hebrew letters -> RTL
		{"12345", true, true},                      // Neutral preserves default
		{"12345", false, false},
	}
	for _, tc := range cases {
		if got := isRTL([]rune(tc.text), tc.neutral); got != tc.want {
			t.Errorf("isRTL(%q, %v) = %v, want %v", tc.text, tc.neutral, got, tc.want)
		}
	}
}

// TXTCORE-10: verify ellipsis adjacent to ObjectWidth spans never turns into an
// inline object, TruncateStart never falls through to end-truncation on narrow
// overflowing paragraphs while keeping end-ellipsis when paragraph 1 fits, and
// small-span text inside a large base Style still ellipsizes cleanly.
func TestEllipsisObjectsTruncateStartAndSpanSize(t *testing.T) {
	t.Parallel()
	s := newSystem()
	defer s.closeEngine()

	// 1. Ellipsis adjacent to an inline-object span (End, Middle, Start) must emit a non-object ellipsis glyph.
	for _, mode := range []struct {
		name          string
		middle, start bool
	}{
		{"end", false, false},
		{"middle", true, false},
		{"start", false, true},
	} {
		txt := "\uFFFC\uFFFC\uFFFC\uFFFC\uFFFC"
		l := s.Layout(Params{
			Text:           txt,
			Style:          Style{Size: 14},
			Width:          55,
			MaxLines:       1,
			TruncateMiddle: mode.middle,
			TruncateStart:  mode.start,
			Spans:          []Span{{End: len([]rune(txt)), ObjectWidth: 20, ObjectHeight: 14}},
		})
		if !l.Truncated || len(l.Lines) != 1 {
			t.Fatalf("%s object ellipsis: expected 1 truncated line, got lines=%d trunc=%v", mode.name, len(l.Lines), l.Truncated)
		}
		foundMark := false
		for _, g := range l.Lines[0].Glyphs {
			if g.Runes == 0 {
				if g.Object {
					t.Errorf("%s object ellipsis turned ellipsis glyph into Object: %+v", mode.name, g)
				}
				foundMark = true
			}
		}
		if !foundMark {
			t.Errorf("%s object ellipsis missing ellipsis glyph (Runes==0): glyphs=%+v", mode.name, l.Lines[0].Glyphs)
		}
	}

	// 2. TruncateStart on "iWWWWWW" where "i…" fits width but "…W" does not must emit bare "…", NOT "i…".
	wI := s.Layout(Params{Text: "i…", Style: Style{Size: 16}}).Width
	wW := s.Layout(Params{Text: "…W", Style: Style{Size: 16}}).Width
	if wI+0.5 < wW {
		narrow := (wI + wW) / 2
		lStart := s.Layout(Params{
			Text:          "iWWWWWW",
			Style:         Style{Size: 16},
			Width:         narrow,
			MaxLines:      1,
			TruncateStart: true,
		})
		if !lStart.Truncated || len(lStart.Lines) != 1 {
			t.Fatalf("TruncateStart narrow: expected 1 truncated line")
		}
		for _, g := range lStart.Lines[0].Glyphs {
			if g.Runes > 0 {
				t.Fatalf("TruncateStart fell through to end-truncation keeping rune cluster %d (want bare ellipsis only)", g.Cluster)
			}
		}
	}

	// Multi-paragraph TruncateStart where paragraph 1 fits must keep ellipsis at line end.
	lMulti := s.Layout(Params{
		Text:          "ab\ncd",
		Style:         Style{Size: 16},
		Width:         200,
		MaxLines:      1,
		TruncateStart: true,
	})
	if !lMulti.Truncated || len(lMulti.Lines) != 1 || len(lMulti.Lines[0].Glyphs) < 3 {
		t.Fatalf("multi-para TruncateStart unexpected layout: %+v", lMulti.Lines)
	}
	if last := lMulti.Lines[0].Glyphs[len(lMulti.Lines[0].Glyphs)-1]; last.Runes != 0 {
		t.Fatalf("multi-para TruncateStart did not place ellipsis at end: last glyph=%+v", last)
	}

	// 3. Large base Style.Size with small Span must not prematurely return an empty line.
	smallEll := s.Layout(Params{Text: "Hello…", Style: Style{Size: 10}}).Width
	bigEll := s.Layout(Params{Text: "…", Style: Style{Size: 64}}).Width
	if smallEll+2 < bigEll {
		wBetween := (smallEll + bigEll) / 2
		lSpan := s.Layout(Params{
			Text:     "Hello world from a small span",
			Style:    Style{Size: 64},
			Width:    wBetween,
			MaxLines: 1,
			Spans:    []Span{{End: 29, Size: 10}},
		})
		if !lSpan.Truncated || len(lSpan.Lines) != 1 || len(lSpan.Lines[0].Glyphs) < 2 {
			t.Fatalf("small span under large base style returned empty/untruncated line: lines=%+v", lSpan.Lines)
		}
	}
}
