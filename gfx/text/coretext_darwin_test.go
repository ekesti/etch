//go:build darwin && !ios

package text

import (
	"bytes"
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCoreTextSyntheticItalic(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ family, text string }{
		{"PingFang SC", "口中文斜体"}, {"system-ui", "口中文斜体"}, {"Helvetica, PingFang SC", "口中文斜体"}, {"PingFang SC", "gy"},
	} {
		t.Run(tc.family+tc.text, func(t *testing.T) {
			s := newSystem()
			e := s.engine().(*coreText)
			style := Style{Family: tc.family, Size: 64}
			plain := s.Layout(Params{Text: tc.text, Style: style})
			style.Italic = true
			italic := s.Layout(Params{Text: tc.text, Style: style})
			if len(plain.Lines[0].Glyphs) != len(italic.Lines[0].Glyphs) {
				t.Fatal("italic changed glyph count")
			}
			for i, g := range italic.Lines[0].Glyphs {
				p := plain.Lines[0].Glyphs[i]
				if p.Font == g.Font || ctFontGetMatrix(g.Font.native).c != obliqueSkew {
					t.Fatalf("glyph %d did not get a separate synthetic font", i)
				}
				if tc.text == "gy" {
					id := uint16(g.ID)
					var bounds cgRect
					ctFontGetBoundingRects(g.Font.native, ctFontOrientationDefault, &id, &bounds, 1)
					if bounds.y >= 0 {
						t.Fatal("descender case has no negative-y ink")
					}
				}
				a := e.glyph(p.Font, p.ID, 2, 0, shadeFlat, false)
				b := e.glyph(g.Font, g.ID, 2, 0, shadeFlat, false)
				if bytes.Equal(a.pix, b.pix) {
					t.Fatal("upright and italic pixels are identical")
				}
				for y := range b.h {
					for x := range b.w {
						if (x == 0 || x == b.w-1 || y == 0 || y == b.h-1) && b.pix[y*b.w+x] != 0 {
							t.Fatal("synthetic ink touches bitmap boundary")
						}
					}
				}
				// Exercise the atlas cache in both orders as well, small enough
				// for every glyph to fit the test system's 256×256 atlas.
				pi := s.rasterGlyph(p.Font, p.ID, 0.5, 0, shadeFlat, false)
				ii := s.rasterGlyph(g.Font, g.ID, 0.5, 0, shadeFlat, false)
				if !pi.OK || !ii.OK || (pi.X == ii.X && pi.Y == ii.Y) {
					t.Fatalf("upright and italic share an atlas entry: %+v %+v", pi, ii)
				}
				if again := s.rasterGlyph(p.Font, p.ID, 0.5, 0, shadeFlat, false); again != pi {
					t.Fatal("italic replaced upright cache entry")
				}
				if i == 0 && tc.text != "gy" {
					// 口 has matching vertical sides, so compare their
					// centroids near the top and bottom of the ink.
					top, bottom := inkCentroid(b, 0.2), inkCentroid(b, 0.8)
					if math.IsNaN(top) || math.IsNaN(bottom) || top-bottom < 10 {
						t.Fatalf("glyph top is not tilted right: top %v bottom %v", top, bottom)
					}
				}
			}
		})
	}
}

func inkCentroid(b bitmap, fraction float64) float64 {
	lo, hi := b.h, 0
	for y := range b.h {
		for x := range b.w {
			if b.pix[y*b.w+x] > 128 {
				lo, hi = min(lo, y), max(hi, y)
			}
		}
	}
	y := lo + int(float64(hi-lo)*fraction)
	var sum, weight float64
	for x := range b.w {
		v := float64(b.pix[y*b.w+x])
		sum += float64(x+b.left) * v
		weight += v
	}
	if weight == 0 {
		return math.NaN()
	}
	return sum / weight
}

func TestCoreTextTrueItalic(t *testing.T) {
	t.Parallel()
	s := newSystem()
	l := s.Layout(Params{Text: "italic", Style: Style{Family: "system-ui", Size: 48, Italic: true}})
	identity := cgAffineTransform{a: 1, d: 1}
	for _, g := range l.Lines[0].Glyphs {
		if ctFontGetSymbolicTraits(g.Font.native)&ctFontItalicTrait == 0 {
			t.Fatal("system Latin italic did not select a true italic face")
		}
		if m := ctFontGetMatrix(g.Font.native); m != identity {
			t.Fatalf("true italic was transformed: %+v", m)
		}
	}
}

func TestCoreTextItalicFallbackSpans(t *testing.T) {
	t.Parallel()
	s := newSystem()
	// In PingFang SC, both spans are in one font, which Core Text would
	// shape as one run.
	for _, family := range []string{"Helvetica", "PingFang SC"} {
		for _, text := range []string{"中文中文", "😀文中文"} {
			l := s.Layout(Params{Text: text, Style: Style{Family: family, Size: 32},
				Spans: []Span{{End: 2}, {End: 4, FontStyle: StyleItalic}}})
			for _, g := range l.Lines[0].Glyphs {
				want := float64(0)
				if g.Cluster >= 2 {
					want = obliqueSkew
				}
				if got := ctFontGetMatrix(g.Font.native).c; got != want {
					t.Fatalf("%s %q cluster %d: skew %v, want %v", family, text, g.Cluster, got, want)
				}
			}
		}
	}

	// StyleNormal must turn italic OFF inside an italic base style (both true italic and synthetic fallback).
	lNorm := s.Layout(Params{
		Text:  "ab文文",
		Style: Style{Family: "Helvetica", Size: 32, Italic: true},
		Spans: []Span{{End: 1}, {End: 3, FontStyle: StyleNormal}, {End: 4}},
	})
	for _, g := range lNorm.Lines[0].Glyphs {
		isItalic := ctFontGetSymbolicTraits(g.Font.native)&ctFontItalicTrait != 0 || ctFontGetMatrix(g.Font.native).c != 0
		wantItalic := g.Cluster < 1 || g.Cluster >= 3
		if isItalic != wantItalic {
			t.Fatalf("StyleNormal override cluster %d: italic=%v, want %v", g.Cluster, isItalic, wantItalic)
		}
	}
}

// Core Text draws color glyphs upright whatever the font's matrix, so
// emoji in italic text keep the upright font, as in WebKit.
func TestCoreTextItalicColorGlyphs(t *testing.T) {
	t.Parallel()
	s := newSystem()
	for _, family := range []string{"PingFang SC", "Helvetica"} {
		l := s.Layout(Params{Text: "中😀", Style: Style{Family: family, Size: 32, Italic: true}})
		for _, g := range l.Lines[0].Glyphs {
			want := obliqueSkew
			if g.Cluster == 1 {
				want = 0
			}
			if got := ctFontGetMatrix(g.Font.native).c; got != want {
				t.Fatalf("%s cluster %d: skew %v, want %v", family, g.Cluster, got, want)
			}
		}
	}
}

// TestCoreTextLanguage holds the glyphs of Han characters to the language
// of the text: 直 and 骨 are drawn apart in Japanese and in Chinese, by
// the fonts Core Text falls back to and by a font's own forms for the
// language. A language that writes no Han characters leaves them as text
// without a language has them, and Latin letters keep their glyphs.
func TestCoreTextLanguage(t *testing.T) {
	t.Parallel()
	s := newSystem()
	ids := func(family, lang string, spans []Span) []uint32 {
		l := s.Layout(Params{Text: "直骨 Ag", Style: Style{Family: family, Size: 32, Lang: lang}, Spans: spans})
		var out []uint32
		for _, g := range l.Lines[0].Glyphs {
			out = append(out, g.ID)
		}
		return out
	}
	for _, family := range []string{"system-ui", "Helvetica"} {
		none, en, ja, hans := ids(family, "", nil), ids(family, "en", nil), ids(family, "ja", nil), ids(family, "zh-Hans", nil)
		if !slices.Equal(none, en) {
			t.Errorf("%s: English %v, without a language %v", family, en, none)
		}
		if slices.Equal(ja[:2], hans[:2]) {
			t.Errorf("%s: Japanese and Chinese Han glyphs are the same: %v", family, ja)
		}
		if !slices.Equal(ja[2:], hans[2:]) || !slices.Equal(ja[2:], none[2:]) {
			t.Errorf("%s: Latin glyphs changed with the language: %v %v %v", family, none, ja, hans)
		}
		// A span in Japanese in a Chinese text, and the other way round.
		if got := ids(family, "zh-Hans", []Span{{End: 2, Lang: "ja"}}); !slices.Equal(got, ja) {
			t.Errorf("%s: a Japanese span in Chinese text: %v, want %v", family, got, ja)
		}
		if got := ids(family, "ja", []Span{{End: 1}, {End: 2, Lang: "zh-Hans"}}); got[0] != ja[0] || got[1] != hans[1] {
			t.Errorf("%s: a Chinese span in Japanese text: %v", family, got)
		}
	}
	// The system's language for text without one.
	s.SetLanguage("ja")
	if got := ids("system-ui", "", nil); !slices.Equal(got, ids("system-ui", "ja", nil)) {
		t.Errorf("text without a language in a Japanese system: %v", got)
	}
}

// TestCoreTextLanguageSpacing checks that the room Core Text leaves
// between Han and Latin letters in Chinese and Japanese text counts in the
// width of a line, so that text laid out as wide as it measured stays on
// one line.
func TestCoreTextLanguageSpacing(t *testing.T) {
	t.Parallel()
	s := newSystem()
	for _, lang := range []string{"", "zh-Hans", "ja"} {
		p := Params{Text: "2026年1月5日星期一", Style: Style{Size: 13, Lang: lang}}
		l := s.Layout(p)
		gs := l.Lines[0].Glyphs
		last := gs[len(gs)-1]
		if end := last.X + last.Advance - gs[0].X; end > l.Width+1e-3 {
			t.Errorf("%q: the pen ends at %v, past the line's width %v", lang, end, l.Width)
		}
		p.Width = l.Width
		if n := len(s.Layout(p).Lines); n != 1 {
			t.Errorf("%q: laid out as wide as it measured, the text takes %d lines", lang, n)
		}
	}
}

// A text wrapped again at another width takes its typesetter from before,
// and lays out as the same text does when shaped anew, in every script and
// direction and with what a style gives its attributes.
func TestCoreTextKeptTypesetter(t *testing.T) {
	t.Parallel()
	texts := []string{
		"The quick brown fox jumps over the lazy dog, and then some more words follow to wrap the paragraph.",
		"你好世界，这段中文会换行。The fonts fall back within a line 日本語のテキストも含む。",
		"مرحبا بالعالم، هذا نص طويل يلتف على عدة أسطر من اليمين إلى اليسار في الفقرة",
		"Emoji 😀🎉👩‍👩‍👧‍👦 and a verylongwordthatdoesnotfitalineandmustbreakorhang somewhere",
	}
	styles := []Style{{Size: 14}, {Size: 14, Italic: true}, {Size: 14, Weight: 700}, {Size: 14, LetterSpacing: 2}, {Size: 14, Features: "kern=0"}, {Size: 14, Lang: "ja"}}
	widths := []float32{300, 120, 450, 120, 77}
	kept := newSystem()
	for _, text := range texts {
		for _, style := range styles {
			for _, width := range widths {
				p := Params{Text: text, Width: width, Style: style}
				// Without the layouts' cache, which would answer the second
				// time a width comes.
				kept.mu.Lock()
				got := &kept.layout(p).layout
				kept.mu.Unlock()
				fresh := newSystem()
				fresh.mu.Lock()
				want := &fresh.layout(p).layout
				fresh.mu.Unlock()
				if len(got.Lines) != len(want.Lines) || got.Width != want.Width || got.Height != want.Height {
					t.Fatalf("%q in %+v at %v: %d lines, %v×%v, shaped anew %d lines, %v×%v", text, style, width, len(got.Lines), got.Width, got.Height, len(want.Lines), want.Width, want.Height)
				}
				for i := range got.Lines {
					a, b := got.Lines[i].Glyphs, want.Lines[i].Glyphs
					if len(a) != len(b) {
						t.Fatalf("%q in %+v at %v: line %d has %d glyphs, shaped anew %d", text, style, width, i, len(a), len(b))
					}
					for k := range a {
						if a[k].ID != b[k].ID || a[k].X != b[k].X || a[k].Y != b[k].Y || a[k].Advance != b[k].Advance || a[k].Cluster != b[k].Cluster {
							t.Fatalf("%q in %+v at %v: line %d glyph %d is %+v, shaped anew %+v", text, style, width, i, k, a[k], b[k])
						}
					}
				}
			}
		}
	}
	e := kept.engine().(*coreText)
	// The first text is all ASCII: in Japanese, it shapes as in no language.
	if want := len(texts)*len(styles) - 1; len(e.typesetters) != want {
		t.Errorf("%d typesetters kept, want one for each of the %d shapings", len(e.typesetters), want)
	}
}

// Typesetters go once their text stopped wrapping again, and all of them as
// windows go idle, and what does not wrap keeps none.
func TestCoreTextTypesettersGo(t *testing.T) {
	t.Parallel()
	s := newSystem()
	e := s.engine().(*coreText)
	wrapped := Params{Text: "A paragraph that wraps", Width: 60, Style: Style{Size: 14}}
	s.Layout(wrapped)
	s.Layout(Params{Text: "A label on one line", Style: Style{Size: 14}})
	if len(e.typesetters) != 1 {
		t.Fatalf("%d typesetters kept, want that of the text that wraps", len(e.typesetters))
	}
	for range keptTypesetterFrames {
		s.endFrame()
	}
	if len(e.typesetters) != 1 {
		t.Fatalf("gone after %d frames, which another window's may be", keptTypesetterFrames)
	}
	s.endFrame()
	if len(e.typesetters) != 0 {
		t.Fatalf("%d typesetters kept after their text stopped wrapping", len(e.typesetters))
	}
	s.Layout(Params{Text: wrapped.Text, Width: 70, Style: wrapped.Style})
	s.ReleaseShaping()
	if len(e.typesetters) != 0 {
		t.Fatalf("%d typesetters kept once idle", len(e.typesetters))
	}
}

// Text whose language the engine is not told, for it changes nothing
// (languageShapes), lays out as it does when the engine is told, in the fonts
// of the system, so that leaving it out costs no one a glyph or a line break.
func TestCoreTextLanguageLeftOut(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text  string
		langs []string
	}{
		{"The quick brown fox -- jumps/over the lazy dog's back, e.g. at 10:30 (or 22:30); fi fl ffi 1,234.50 well-known \"quotes\" and a verylongwordthatoverflowsitsline.", []string{"en", "en-GB", "zh-Hans", "zh-Hant", "ja", "ko", "de", "fr", "ru", "ar", "fi", "sv"}},
		{"Über die Straße, déjà vu à la crème: señor, naïve, fjörd, Ærø, garçon, ¿qué? ¡sí! 50 % × 2 ÷ 4 ± 1 °C", []string{"en", "de", "fr", "es", "pt", "it", "sv", "fi", "da", "nb"}},
	}
	for _, c := range cases {
		text := []rune(c.text)
		for _, lang := range c.langs {
			if languageShapes(text, lang) {
				t.Errorf("%q in %s tells the engine", c.text, lang)
				continue
			}
			for _, width := range []float32{0, 90, 233, 400} {
				told := shapedWithLanguage(t, text, lang, width)
				s := newSystem()
				s.mu.Lock()
				left := s.engine().shape(text, Style{Size: 14, Lang: lang}, nil, width, false, false)
				if !sameShape(told, left) {
					t.Errorf("%q in %s at %v shapes apart from when the engine is told", c.text, lang, width)
				}
				s.mu.Unlock()
			}
		}
	}
	for text, lang := range map[string]string{"直骨": "ja", "“quoted”": "zh-Hans", "kind fi": "tr", "ijs": "nl", "Привет": "ru", "شكرا": "ar"} {
		if !languageShapes([]rune(text), lang) {
			t.Errorf("%q in %s does not tell the engine", text, lang)
		}
	}
}

// shapedWithLanguage shapes text with the language in its attributes, as
// shape does for a text whose language changes it.
func shapedWithLanguage(t *testing.T, text []rune, lang string, width float32) []shapedLine {
	t.Helper()
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)
	style := Style{Size: 14, Lang: lang}
	font := e.ctFont(style)
	e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
	u16, index := e.u16, e.index
	typesetter := e.newTypesetter(font, u16, text, style, nil, false, lang)
	if typesetter == 0 {
		t.Fatal("no typesetter")
	}
	defer cfRelease(typesetter)
	var out []shapedLine
	n := len(u16)
	for start := 0; start < n; {
		count := n - start
		if width > 0 {
			count = max(ctSuggestLineBreak(typesetter, start, float64(width)+1.0/1024), 1)
		}
		line := ctTypesetterCreateLine(typesetter, cfRange{start, count})
		out = append(out, cloneLine(e.line(line, index, n, false)))
		cfRelease(line)
		start += count
	}
	return out
}

// cloneLine copies a line out of the engine's scratch.
func cloneLine(l shapedLine) shapedLine {
	l.runs = slices.Clone(l.runs)
	for i := range l.runs {
		l.runs[i].glyphs = slices.Clone(l.runs[i].glyphs)
	}
	return l
}

func sameShape(a, b []shapedLine) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].start != b[i].start || a[i].end != b[i].end || len(a[i].runs) != len(b[i].runs) {
			return false
		}
		for j := range a[i].runs {
			x, y := a[i].runs[j].glyphs, b[i].runs[j].glyphs
			if len(x) != len(y) {
				return false
			}
			for k := range x {
				if x[k].ID != y[k].ID || x[k].X != y[k].X || x[k].Y != y[k].Y || x[k].Advance != y[k].Advance || x[k].Cluster != y[k].Cluster || x[k].Font.Ascent != y[k].Font.Ascent {
					return false
				}
			}
		}
	}
	return true
}

// A number put together glyph by glyph is what Core Text shapes, in every
// font and style, whatever the kerning between its characters, as each of
// them is checked here rather than only the first of a font.
func TestCoreTextNumbers(t *testing.T) {
	t.Parallel()
	numbers := []string{"0", "7", "11", "1,234,567.89", "-42.5%", "+3.14", "$1,000", "1.1.1.1", "$-0.50", "%%", "--", "..", "1+1-1", "00000000000000000000000000000000", "12.345", "98765.4321"}
	styles := []Style{{Size: 11}, {Size: 13}, {Size: 13, Weight: 700}, {Size: 14, Italic: true}, {Size: 14, Family: "Menlo"}, {Size: 16, Family: "Helvetica Neue"}, {Size: 15, Family: "Georgia"}, {Size: 13, Lang: "zh-Hans"}, {Size: 13, Lang: "en"}}
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)
	for _, style := range styles {
		for _, number := range numbers {
			text := []rune(number)
			e.resetScratch()
			lines := e.shapeNumber(text, style, nil, 0, false)
			if lines == nil {
				t.Fatalf("%q in %+v was not put together", number, style)
			}
			if !sameNumber(lines, e.shapeText(text, style, nil, 0, false, false)) {
				t.Errorf("%q in %+v put together is not what Core Text shapes", number, style)
			}
		}
	}
	for _, f := range e.numbers {
		if f.disagreed {
			t.Error("a font disagreed with Core Text")
		}
	}
}

// What is not a number, wraps, or takes more than its characters' glyphs is
// left to Core Text, and a font it disagrees with stays with it.
func TestCoreTextNumbersLeftOut(t *testing.T) {
	t.Parallel()
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)
	style := Style{Size: 13}
	for _, c := range []struct {
		text  string
		style Style
		spans []Span
		width float32
		rtl   bool
	}{
		{text: "12a", style: style},
		{text: "12:30", style: style},
		{text: "١٢٣", style: style},
		{text: "123", style: style, rtl: true},
		{text: "123", style: style, spans: []Span{{End: 1, Weight: 700}}},
		{text: "123", style: Style{Size: 13, LetterSpacing: 1}},
		{text: "123", style: Style{Size: 13, Features: "tnum"}},
		{text: "123", style: Style{Size: 13, Lang: "tr"}},
		{text: "123456", style: style, width: 5},
		{text: strings.Repeat("1", maxNumber+1), style: style},
	} {
		e.resetScratch()
		if e.shapeNumber([]rune(c.text), c.style, c.spans, c.width, c.rtl) != nil {
			t.Errorf("%q in %+v (width %v, RTL %v) was put together", c.text, c.style, c.width, c.rtl)
		}
	}

	text := []rune("42")
	e.resetScratch()
	want := e.shapeText(text, style, nil, 0, false, false)
	wantX := want[0].runs[0].glyphs[1].X
	if e.shapeNumber(text, style, nil, 0, false) == nil {
		t.Fatal("42 was not put together")
	}
	f := e.numbers[numberKey{e.ctFont(style), false}]
	f.pairs[numberSlots['4']-1][numberSlots['2']-1].advance += 5
	e.resetScratch()
	got := e.shapeNumber(text, style, nil, 0, false)
	if !f.disagreed {
		t.Error("a number wrong by 5 did not count as a disagreement")
	}
	if x := got[0].runs[0].glyphs[1].X; x != wantX {
		t.Errorf("the second digit of a number that disagrees is at %v, Core Text puts it at %v", x, wantX)
	}
	e.resetScratch()
	if e.shapeNumber(text, style, nil, 0, false) != nil {
		t.Error("a font that disagreed still has numbers put together")
	}
}

// Latin text wrapped from one line is what Core Text wraps, for any text made
// of what wrapping takes, at any width, in a font's first checks and beyond.
func TestCoreTextWrapFuzz(t *testing.T) {
	t.Parallel()
	iterations := 400
	if n, err := strconv.Atoi(os.Getenv("ETCH_WRAP_FUZZ")); err == nil {
		iterations = n
	}
	words := []string{"a", "I", "to", "the", "window", "layout", "AVATAR", "Type", "fi", "ffl", "office", "don't", "well-known", "e.g.", "U.S.A.", "1,234.56", "3.14", "$5", "50%", "a/b", "http://example.com/path?q=1&r=2", "(paren)", "[box]", "{curly}", "\"quoted\"", "'single'", "end.", "yes,", "stop;", "wait:", "what?", "no!", "x+y", "a=b", "#tag", "@me", "under_score", "<tag>", "~", "*star*", "pipe|", "back\\slash", "café", "Über", "señor", "naïve", "Ærø", "garçon", "verylongwordthatdoesnotfitalineandhastobrokenbycoretext", "--", "-", "...", "A-1", "1-2", "T.", "V,", "Y.", "L'", "f)", "ß"}
	seps := []string{" ", " ", " ", " ", "  ", "   ", "", "-", "/"}
	styles := []Style{{Size: 13}, {Size: 14, Weight: 700}, {Size: 13, Italic: true}, {Size: 15, Family: "Georgia"}, {Size: 12, Family: "Helvetica Neue"}, {Size: 13, Family: "Menlo"}, {Size: 16, Family: "Times New Roman"}}
	rng := rand.New(rand.NewPCG(1, 2))
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)
	wrapped, leftOut := 0, 0
	defer func() { t.Logf("%d wrappings compared, %d left to Core Text", wrapped, leftOut) }()
	for it := range iterations {
		var b strings.Builder
		for range 1 + rng.IntN(80) {
			b.WriteString(words[rng.IntN(len(words))])
			b.WriteString(seps[rng.IntN(len(seps))])
		}
		text := []rune(b.String())
		style := styles[it%len(styles)]
		e.resetScratch()
		font := e.ctFont(style)
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
		typesetter := e.newTypesetter(font, e.u16, text, style, nil, false, "")
		kept := &keptTypesetter{typesetter: typesetter, font: font}
		for _, width := range []float32{float32(20 + rng.IntN(100)), float32(100 + rng.IntN(400)), float32(300+rng.IntN(500)) + rng.Float32()} {
			e.resetScratch()
			// Every wrapping checked by the test, not only some.
			f := e.wrapFonts[font]
			if f != nil {
				f.checked = wrapCheckedFirst
				f.lines = 1
			}
			got := e.wrapKept(kept, text, style, width)
			if got == nil {
				// What does not shape as a glyph for each rune stays with
				// Core Text.
				leftOut++
				continue
			}
			wrapped++
			e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
			want := e.typesetLines(typesetter, len(e.u16), width, nil, false, false, e.index, style.Italic)
			if !sameLines(got, want) {
				report(t, text, style, width, got, want)
				return
			}
		}
		cfRelease(typesetter)
	}
}

// report tells the first line where wrapped text differs from Core Text's.
func report(t *testing.T, text []rune, style Style, width float32, got, want []shapedLine) {
	t.Helper()
	for i := range min(len(got), len(want)) {
		if got[i].start != want[i].start || got[i].end != want[i].end {
			t.Fatalf("in %+v at %v, line %d is %q, Core Text's %q", style, width, i, string(text[got[i].start:got[i].end]), string(text[want[i].start:want[i].end]))
		}
		if !sameLines(got[i:i+1], want[i:i+1]) {
			x, y := got[i].runs, want[i].runs
			t.Errorf("in %+v at %v, line %d %q has %d runs, Core Text's %d", style, width, i, string(text[got[i].start:got[i].end]), len(x), len(y))
			if len(x) == 1 && len(y) == 1 {
				for k := range min(len(x[0].glyphs), len(y[0].glyphs)) {
					g, h := x[0].glyphs[k], y[0].glyphs[k]
					if g.ID != h.ID || g.X != h.X || g.Advance != h.Advance {
						t.Errorf("  glyph %d (%q): id %d/%d x %v/%v advance %v/%v", k, string(text[g.Cluster]), g.ID, h.ID, g.X, h.X, g.Advance, h.Advance)
					}
				}
			}
			t.FailNow()
		}
	}
	t.Fatalf("in %+v at %v, %d lines, Core Text's %d", style, width, len(got), len(want))
}

// A long text is typeset a window at a time, into the lines one typesetter
// of the whole text breaks it into, shorter than where Core Text shapes a
// long text apart; with spans, words kept whole, and a line longer than a
// window.
func TestCoreTextLongTextTypesetsByWindow(t *testing.T) {
	t.Parallel()
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)
	words := []string{"a", "the", "window", "layout", "office", "well-known", "e.g.", "1,234.56", "café", "Über", "(paren)", "end.", "verylongwordthatdoesnotfitalineandhastobrokenbycoretext"}
	rng := rand.New(rand.NewPCG(3, 4))
	var b strings.Builder
	for b.Len() < 9000 {
		b.WriteString(words[rng.IntN(len(words))])
		b.WriteString(" ")
	}
	text := []rune(b.String())[:typesetLong+500]
	spans := []Span{{End: 3000}, {End: 3100, FontStyle: StyleItalic}, {End: 6000}, {End: 6200, Weight: 700}, {End: len(text)}}
	style := Style{Size: 15}
	for _, c := range []struct {
		spans      []Span
		width      float32
		wholeWords bool
	}{{nil, 600, false}, {spans, 600, false}, {spans, 120, true}, {nil, 1e6, false}} {
		e.resetScratch()
		got := e.shapeText(text, style, c.spans, c.width, false, c.wholeWords)
		font := e.ctFont(style)
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
		typesetter := e.newTypesetter(font, e.u16, text, style, c.spans, false, "")
		var breaks []bool
		keepWords := false
		if c.wholeWords {
			e.breaks = lineBreaks(&e.seg, e.breaks, text)
			breaks = e.breaks
		}
		want := e.typesetLines(typesetter, len(e.u16), c.width, breaks, c.wholeWords, keepWords, e.index, false)
		cfRelease(typesetter)
		if len(c.spans) > 0 {
			e.delegates.done()
		}
		if !sameLines(got, want) {
			report(t, text, style, c.width, got, want)
		}
	}
}

// A long text changed a little is typeset into the lines it would be from
// nothing, though only the lines about the change are typeset again.
func TestCoreTextLongTextChangedTypesetsAsAnew(t *testing.T) {
	t.Parallel()
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)
	words := []string{"a", "the", "window", "layout", "office", "well-known", "e.g.", "café", "(paren)", "end.", "verylongwordthatdoesnotfitalineandhastobrokenbycoretext"}
	rng := rand.New(rand.NewPCG(5, 6))
	var b strings.Builder
	for b.Len() < 20000 {
		b.WriteString(words[rng.IntN(len(words))])
		b.WriteString(" ")
	}
	text := []rune(b.String())
	spans := []Span{{End: 5000}, {End: 5100, FontStyle: StyleItalic}, {End: len(text)}}
	style := Style{Size: 15}
	shape := func(text []rune, spans []Span, fresh bool) []shapedLine {
		if fresh {
			e.long = nil
		}
		e.resetScratch()
		lines := e.shapeText(text, style, spans, 600, false, false)
		if len(spans) > 0 {
			e.delegates.done()
		}
		return ownLines(lines, 0)
	}
	shape(text, spans, true)
	for step := range 60 {
		at := rng.IntN(len(text))
		switch step % 3 {
		case 0:
			text = slices.Insert(text, at, []rune(words[rng.IntN(len(words))]+" ")...)
		case 1:
			text = slices.Delete(text, at, min(len(text), at+1+rng.IntN(40)))
		case 2:
			// A span made bold, the text as it was.
			spans = []Span{{End: at}, {End: min(len(text), at+30), Weight: 700}, {End: len(text)}}
		}
		if spans[len(spans)-1].End != len(text) {
			spans = []Span{{End: len(text)}}
		}
		got := shape(text, spans, false)
		want := shape(text, spans, true)
		if !sameLines(got, want) {
			report(t, text, style, 600, got, want)
		}
	}
}

func TestCoreTextCloseReleasesContexts(t *testing.T) {
	t.Parallel()
	e, err := newCoreText()
	if err != nil {
		t.Fatal(err)
	}
	mono := e.shape([]rune("A"), Style{Size: 16}, nil, 0, false, false)
	if len(mono) > 0 && len(mono[0].runs) > 0 && len(mono[0].runs[0].glyphs) > 0 {
		g := mono[0].runs[0].glyphs[0]
		_ = e.glyph(g.Font, g.ID, 1, 0, shadeFlat, false)
	}
	color := e.shape([]rune("😀"), Style{Size: 20}, nil, 0, false, false)
	if len(color) > 0 && len(color[0].runs) > 0 && len(color[0].runs[0].glyphs) > 0 {
		g := color[0].runs[0].glyphs[0]
		_ = e.glyph(g.Font, g.ID, 1, 0, shadeFlat, false)
	}
	e.close()
	if e.maskCtx != 0 || e.colorCtx != 0 || e.maskBuf != nil || e.colorBuf != nil || e.glyphOut != nil {
		t.Fatalf("close left scratch contexts/buffers alive: maskCtx=%#x colorCtx=%#x", e.maskCtx, e.colorCtx)
	}
}

func TestCoreTextUnwrappedCTLineParity(t *testing.T) {
	t.Parallel()
	s := newSystem()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*coreText)

	cases := []struct {
		name  string
		text  string
		style Style
		spans []Span
		rtl   bool
	}{
		{name: "latin", text: "Revenue $12,480 · +14.2%", style: Style{Size: 14}},
		{name: "cjk", text: "订单管理 · 实时数据看板", style: Style{Size: 14}},
		{name: "arabic_rtl", text: "مرحبا بالعالم ١٢٣", style: Style{Size: 14}, rtl: true},
		{name: "emoji", text: "🚀 Launch 📊 Metrics", style: Style{Size: 16}},
		{name: "spanned", text: "Hello Bold World", style: Style{Size: 14}, spans: []Span{{End: 6}, {End: 10, Weight: 700}, {End: 16}}},
	}

	for _, tc := range cases {
		runes := []rune(tc.text)
		gotRaw := e.shapeText(runes, tc.style, tc.spans, 0, tc.rtl, false)
		got := make([]shapedLine, len(gotRaw))
		for i, l := range gotRaw {
			got[i] = cloneLine(l)
		}

		// Compare directly against CTTypesetter + CTTypesetterCreateLine reference path.
		font := e.ctFont(tc.style)
		lang := tc.style.Lang
		if ct.languageName == 0 || !languageShapes(runes, lang) {
			lang = ""
		}
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], runes)
		ts := e.newTypesetter(font, e.u16, runes, tc.style, tc.spans, tc.rtl, lang)
		if ts == 0 {
			t.Fatalf("%s: nil typesetter", tc.name)
		}
		if len(tc.spans) > 0 {
			e.delegates.done()
		}
		line := ctTypesetterCreateLine(ts, cfRange{0, len(e.u16)})
		want := []shapedLine{cloneLine(e.line(line, e.index, len(e.u16), tc.style.Italic))}
		cfRelease(line)
		cfRelease(ts)

		if !sameShape(got, want) {
			t.Fatalf("%s: CTLineCreateWithAttributedString mismatch vs CTTypesetter:\n  got=%+v\n  want=%+v", tc.name, got, want)
		}
	}
}

func TestCoreTextNamedDescCache(t *testing.T) {
	t.Parallel()
	s := newSystem()
	e := s.engine().(*coreText)

	for _, sz := range []float32{13, 19, 34, 46} {
		_ = s.Layout(Params{Text: "Ag Serif", Style: Style{Family: "Times New Roman, MissingFallbackFamilyXYZ", Size: sz}})
	}
	hitKey := descKey{family: "Times New Roman", weight: 400, italic: false}
	missKey := descKey{family: "MissingFallbackFamilyXYZ", weight: 400, italic: false}
	if desc, ok := e.namedDescs[hitKey]; !ok || desc == 0 {
		t.Fatalf("expected cached non-zero descriptor for %+v, got (%v, %v)", hitKey, desc, ok)
	}
	if desc, ok := e.namedDescs[missKey]; !ok || desc != 0 {
		t.Fatalf("expected cached zero miss descriptor for %+v, got (%v, %v)", missKey, desc, ok)
	}

	e.close()
	if len(e.namedDescs) != 0 {
		t.Fatalf("close() did not clear namedDescs: len=%d", len(e.namedDescs))
	}
}

func TestCoreTextSyntheticItalicStackAndCFReleaseZero(t *testing.T) {
	t.Parallel()
	s := newSystem()
	defer s.closeEngine()
	e := s.engine().(*coreText)

	// TXTPLAT-15: cfRelease(0) must be a safe no-op, never aborting CoreFoundation.
	cfRelease(0)

	// TXTPLAT-01: syntheticItalic must pass &matrix as a typed pointer (heap-escaped)
	// so stack growth cannot leave a dangling uintptr.
	font := e.ctFont(Style{Family: "PingFang SC", Size: 24})
	if font == 0 {
		t.Skip("PingFang SC unavailable")
	}
	var growAndSlant func(depth int) uintptr
	growAndSlant = func(depth int) uintptr {
		var pad [256]byte
		pad[depth&255] = byte(depth)
		if depth > 0 {
			return growAndSlant(depth-1) + uintptr(pad[0]) - uintptr(pad[0])
		}
		return syntheticItalic(font)
	}
	for i := range 32 {
		with := growAndSlant(64 + i%16)
		if with == 0 {
			t.Fatalf("iter %d: syntheticItalic returned 0", i)
		}
		m := ctFontGetMatrix(with)
		cfRelease(with)
		if math.Abs(m.c-obliqueSkew) > 1e-4 {
			t.Fatalf("iter %d: matrix.c = %v, want %v", i, m.c, obliqueSkew)
		}
	}
}

func TestCoreTextRasterScaleAndBoundsGuards(t *testing.T) {
	t.Parallel()
	s := newSystem()
	defer s.closeEngine()
	l := s.Layout(Params{Text: "A", Style: Style{Size: 16}})
	if len(l.Lines) == 0 || len(l.Lines[0].Glyphs) == 0 {
		t.Fatal("layout produced no glyphs")
	}
	g := l.Lines[0].Glyphs[0]
	e := s.engine().(*coreText)

	badScales := []float32{0, -1, -0.25, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), 1e9, math.MaxFloat32}
	for _, sc := range badScales {
		if _, _, w, h, pix := s.GlyphBitmap(g.Font, g.ID, sc, 0, 0); w != 0 || h != 0 || pix != nil {
			t.Errorf("GlyphBitmap(scale=%v) = %dx%d, want empty", sc, w, h)
		}
		if _, _, w, h, pix, ok := s.ColorGlyphBitmap(g.Font, g.ID, sc); ok || w != 0 || h != 0 || pix != nil {
			t.Errorf("ColorGlyphBitmap(scale=%v) = ok=%v %dx%d, want empty", sc, ok, w, h)
		}
		if img := s.rasterGlyph(g.Font, g.ID, sc, 0, 0, false); img.OK {
			t.Errorf("rasterGlyph(scale=%v) returned OK", sc)
		}
		if img := s.glyphRetained(g.Font, g.ID, sc, 0, false); img.OK {
			t.Errorf("glyphRetained(scale=%v) returned OK", sc)
		}
		if b := e.glyph(g.Font, g.ID, sc, 0, 0, false); b.pix != nil || b.w != 0 || b.h != 0 {
			t.Errorf("coreText.glyph(scale=%v) = %dx%d, want empty", sc, b.w, b.h)
		}
	}
	for _, dx := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		if _, _, w, h, pix := s.GlyphBitmap(g.Font, g.ID, 1, dx, 0); w != 0 || h != 0 || pix != nil {
			t.Errorf("GlyphBitmap(dx=%v) = %dx%d, want empty", dx, w, h)
		}
		if b := e.glyph(g.Font, g.ID, 1, dx, 0, false); b.pix != nil {
			t.Errorf("coreText.glyph(dx=%v) returned non-empty bitmap", dx)
		}
	}
}

func TestCoreTextGlyphAndPathKeepAliveUnderGC(t *testing.T) {
	t.Parallel()
	s := newSystem()
	defer s.closeEngine()
	l := s.Layout(Params{Text: "Ag", Style: Style{Size: 20}})
	if len(l.Lines) == 0 || len(l.Lines[0].Glyphs) == 0 {
		t.Fatal("layout produced no glyphs")
	}
	g := l.Lines[0].Glyphs[0]
	for range 16 {
		runtime.GC()
		segs := GlyphPath(g.Font, g.ID)
		if len(segs) == 0 {
			t.Fatal("GlyphPath returned empty segments")
		}
		_, _, w, h, pix := s.GlyphBitmap(g.Font, g.ID, 2, 0, 0)
		if w <= 0 || h <= 0 || len(pix) == 0 {
			t.Fatalf("GlyphBitmap returned empty %dx%d", w, h)
		}
	}
}

// TXTPLAT-03: verify forgetPrimary, forgetFonts, and trimFonts clear stale
// CTFontRef / *Font entries from simpleRuns, segCache, typesetters, and long,
// and mid-call forgetPrimary inside shapeText with >256 span styles is safe.
func TestCoreTextCacheInvalidationAndMidCallForgetPrimary(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.closeEngine()

	// Warm simpleRuns, segCache, and typesetters.
	_ = s.Layout(Params{Text: "Simple run label", Style: Style{Size: 14}})
	_ = s.Layout(Params{Text: "Segment cache wrapped line with multiple words across width.", Style: Style{Size: 14}, Width: 120})
	_ = s.Layout(Params{Text: "Typesetter kept paragraph\u00a0with non-breaking space wrapping.", Style: Style{Size: 14}, Width: 110})

	s.mu.Lock()
	ct := s.engine().(*coreText)
	if len(ct.simpleRuns) == 0 && len(ct.segCache.fonts) == 0 {
		s.mu.Unlock()
		t.Fatal("expected simpleRuns or segCache.fonts to be populated")
	}
	prevFontID := ct.segCache.nextFontID
	ct.forgetPrimary()
	if len(ct.simpleRuns) != 0 || len(ct.segCache.fonts) != 0 || len(ct.typesetters) != 0 {
		s.mu.Unlock()
		t.Fatalf("forgetPrimary left stale caches: simpleRuns=%d segCache.fonts=%d typesetters=%d",
			len(ct.simpleRuns), len(ct.segCache.fonts), len(ct.typesetters))
	}
	if ct.segCache.nextFontID < prevFontID {
		s.mu.Unlock()
		t.Fatalf("segCache.nextFontID regressed: %d -> %d", prevFontID, ct.segCache.nextFontID)
	}
	s.mu.Unlock()

	// Re-warm and verify forgetFonts clears simpleRuns, segCache, and typesetters.
	_ = s.Layout(Params{Text: "Simple run again", Style: Style{Size: 15}})
	_ = s.Layout(Params{Text: "Another wrapped paragraph for segCache warmup.", Style: Style{Size: 15}, Width: 120})
	s.mu.Lock()
	ct.forgetFonts()
	if len(ct.simpleRuns) != 0 || len(ct.segCache.fonts) != 0 || len(ct.typesetters) != 0 || len(ct.long) != 0 {
		s.mu.Unlock()
		t.Fatalf("forgetFonts left stale caches: simpleRuns=%d segCache.fonts=%d typesetters=%d long=%d",
			len(ct.simpleRuns), len(ct.segCache.fonts), len(ct.typesetters), len(ct.long))
	}
	s.mu.Unlock()

	// Re-warm and verify trimFonts clears segCache and drops evicted typesetter/long refs.
	for i := range 20 {
		_ = s.Layout(Params{Text: "Trim warmup line with wrapping words.", Style: Style{Size: float32(10 + i)}, Width: 100})
	}
	s.mu.Lock()
	evicted := ct.trimFonts(2)
	if len(evicted) == 0 {
		s.mu.Unlock()
		t.Fatal("expected trimFonts(2) to evict fonts")
	}
	if len(ct.segCache.fonts) != 0 || len(ct.segCache.entries) != 0 || len(ct.segCache.paras) != 0 {
		s.mu.Unlock()
		t.Fatalf("trimFonts left segCache populated: fonts=%d entries=%d paras=%d",
			len(ct.segCache.fonts), len(ct.segCache.entries), len(ct.segCache.paras))
	}
	s.mu.Unlock()

	// Mid-call forgetPrimary inside long shapeText with >256 distinct span sizes must not UAF.
	var sb strings.Builder
	var spans []Span
	for i := range 270 {
		s0 := sb.Len()
		sb.WriteString("abcdefghij abcdefghij abcdefghij ")
		spans = append(spans, Span{End: s0 + 33, Size: 10 + float32(i)*0.1})
	}
	if sb.Len() <= typesetLong {
		sb.WriteString(strings.Repeat("x ", (typesetLong-sb.Len())/2+10))
	}
	lLong := s.Layout(Params{Text: sb.String(), Style: Style{Size: 14}, Width: 300, Spans: spans})
	if len(lLong.Lines) == 0 {
		t.Fatal("long span layout triggering mid-call forgetPrimary returned 0 lines")
	}
}

// TXTPLAT-12 / MT-16: verify macOS generic fallback families (e.g. "Custom, monospace")
// are preserved in kCTFontCascadeListAttribute, "serif" adds Lang-ordered CJK serif
// cascade entries keyed by Lang in e.primary, and emoji stay color (not stolen by cascade).
func TestCoreTextGenericFallbackAndCJKSerifCascadeByLang(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.closeEngine()

	// 1. Generic fallback family after a non-CJK font: "Times New Roman, monospace"
	// and "EtchUnknownFamily, monospace" must resolve monospace cleanly.
	monoFallback := s.Layout(Params{Text: "iiii", Style: Style{Family: "EtchUnknownFamily, monospace", Size: 18}})
	monoWide := s.Layout(Params{Text: "mmmm", Style: Style{Family: "EtchUnknownFamily, monospace", Size: 18}})
	if math.Abs(float64(monoFallback.Width-monoWide.Width)) > 0.5 {
		t.Fatalf("generic fallback monospace not monospaced: iiii=%v mmmm=%v", monoFallback.Width, monoWide.Width)
	}

	// 2. "serif" CJK cascade must select CJK serif fonts and keep distinct per-Lang
	// entries in e.primary (zh-Hans vs ja vs zh-Hant must not poison one another).
	psFor := func(lang, sample string) string {
		l := s.Layout(Params{Text: sample, Style: Style{Family: "serif", Size: 20, Lang: lang}})
		if len(l.Lines) == 0 || len(l.Lines[0].Glyphs) == 0 {
			t.Fatalf("empty layout for lang=%q sample=%q", lang, sample)
		}
		return l.Lines[0].Glyphs[0].Font.face.faceName
	}
	psHans := psFor("zh-Hans", "衬线体")
	psJa := psFor("ja", "明朝体")
	psHant := psFor("zh-Hant", "明體字")
	if strings.Contains(psHans, "PingFang") || strings.Contains(psHans, "HiraginoSans") {
		t.Errorf("zh-Hans serif fell back to sans-serif %q instead of CJK serif", psHans)
	}
	if strings.Contains(psJa, "PingFang") || strings.Contains(psJa, "HiraginoSans") {
		t.Errorf("ja serif fell back to sans-serif %q instead of CJK serif", psJa)
	}
	if psHans == psJa {
		t.Errorf("zh-Hans (%q) and ja (%q) serif resolved to identical font (e.primary Lang key missing?)", psHans, psJa)
	}
	if psHant == psJa {
		t.Errorf("zh-Hant (%q) and ja (%q) serif resolved to identical font", psHant, psJa)
	}

	// 3. Emoji safety: CJK serif and monospace cascades must NOT steal UTS #51 color emoji.
	for _, fam := range []string{"serif", "Helvetica, serif", "Helvetica, monospace"} {
		le := s.Layout(Params{Text: "A 😀 ⭐ ❤️", Style: Style{Family: fam, Size: 20, Lang: "zh-Hans"}})
		colorCount := 0
		for _, g := range le.Lines[0].Glyphs {
			if g.Font != nil && g.Font.Color() {
				colorCount++
			}
		}
		if colorCount < 3 {
			t.Errorf("family %q rendered only %d/3 color emoji glyphs (cascade stole emoji?)", fam, colorCount)
		}
	}
}

// TXTPLAT-13: verify macOS namedDesc weight/bold trait matching, Span.Features
// kerning restoration (removing kern=0), and outline_darwin.go guards.
func TestCoreTextNamedDescSpanFeaturesAndOutlineGuards(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.closeEngine()

	// 1. namedDesc weights across Helvetica Neue: 700 must have bold trait and
	// 400/500/700 must not all collapse to the same PostScript face.
	psWeight := func(w int, italic bool) (string, uint32) {
		l := s.Layout(Params{Text: "Ag", Style: Style{Family: "Helvetica Neue", Size: 20, Weight: w, Italic: italic}})
		f := l.Lines[0].Glyphs[0].Font
		return f.face.faceName, ctFontGetSymbolicTraits(f.native)
	}
	ps400, tr400 := psWeight(400, false)
	ps500, _ := psWeight(500, false)
	ps700, tr700 := psWeight(700, false)
	if tr400&ctFontBoldTrait != 0 {
		t.Errorf("Helvetica Neue 400 unexpectedly has bold trait: %q", ps400)
	}
	if tr700&ctFontBoldTrait == 0 {
		t.Errorf("Helvetica Neue 700 missing bold trait: %q", ps700)
	}
	if ps400 == ps700 {
		t.Errorf("Helvetica Neue 400 and 700 collapsed to same face %q", ps400)
	}
	if ps500 == ps700 {
		t.Errorf("Helvetica Neue 500 snapped to 700 (%q)", ps500)
	}

	// 2. Span.Features "kern=1" must remove base Style's "kern=0" attribute while
	// an empty Span.Features continues inheriting "kern=0".
	sample := "AVAVAVAV"
	baseKernOff := s.Layout(Params{Text: sample, Style: Style{Family: "Times New Roman", Size: 48, Features: "kern=0"}})
	baseKernOn := s.Layout(Params{Text: sample, Style: Style{Family: "Times New Roman", Size: 48}})
	if baseKernOff.Width <= baseKernOn.Width+0.5 {
		t.Skipf("Times New Roman kerning delta too small on host: off=%v on=%v", baseKernOff.Width, baseKernOn.Width)
	}
	spanRestored := s.Layout(Params{
		Text:  sample,
		Style: Style{Family: "Times New Roman", Size: 48, Features: "kern=0"},
		Spans: []Span{{End: len(sample), Features: "kern=1"}},
	})
	if math.Abs(float64(spanRestored.Width-baseKernOn.Width)) > 0.5 {
		t.Fatalf("Span.Features kern=1 did not restore kerning: got=%v want=%v (kern=0 was %v)",
			spanRestored.Width, baseKernOn.Width, baseKernOff.Width)
	}
	spanInherited := s.Layout(Params{
		Text:  sample,
		Style: Style{Family: "Times New Roman", Size: 48, Features: "kern=0"},
		Spans: []Span{{End: len(sample)}},
	})
	if math.Abs(float64(spanInherited.Width-baseKernOff.Width)) > 0.5 {
		t.Fatalf("empty Span.Features failed to inherit base kern=0: got=%v want=%v",
			spanInherited.Width, baseKernOff.Width)
	}

	// 3. outline_darwin.go guards: Size<=0, color font, and id > 0xFFFF must return nil.
	l := s.Layout(Params{Text: "H", Style: Style{Size: 24}})
	g := l.Lines[0].Glyphs[0]
	if segs := GlyphPath(g.Font, g.ID); len(segs) == 0 {
		t.Fatal("expected valid outline for 'H'")
	}
	if segs := GlyphPath(g.Font, 0x10000); segs != nil {
		t.Fatalf("GlyphPath(id=0x10000) returned %d segs, want nil", len(segs))
	}
	zeroSize := *g.Font
	zeroSize.Size = 0
	if segs := GlyphPath(&zeroSize, g.ID); segs != nil {
		t.Fatalf("GlyphPath(Size=0) returned %d segs, want nil", len(segs))
	}
	colorCopy := *g.Font
	colorCopy.setColor(true)
	if segs := GlyphPath(&colorCopy, g.ID); segs != nil {
		t.Fatalf("GlyphPath(color=true) returned %d segs, want nil", len(segs))
	}
}
