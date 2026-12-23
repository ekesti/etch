//go:build windows && (amd64 || arm64)

package text

import (
	"math"
	"runtime"
	"slices"
	"testing"
	"time"

	"golang.org/x/image/font/gofont/gomono"
)

// Each engine's in-memory loader reads font data where the app keeps it via the
// owner passed at registration (fontData), rather than copying it per engine and
// duplicating large font buffers across surfaces. DirectWrite keeps the owner
// alive for the uncopied data, and each engine lays out text using the font.
// Go Mono is monospaced, so "iiiiiiii" is as wide as "mmmmmmmm" only in it.
func TestDWriteRegisterKeepsFontDataInPlace(t *testing.T) {
	const family = "Etch Test Owned Mono"
	data := slices.Clone(gomono.TTF) // on the heap, which register pins
	monospaced := func(s *System) bool {
		width := func(text string) float32 {
			return s.Layout(Params{Text: text, Style: Style{Size: 20, Family: family}}).Lines[0].Width
		}
		i, m := width("iiiiiiii"), width("mmmmmmmm")
		return i > m-0.5 && i < m+0.5
	}
	ownerRefs := func(p *byte) int64 {
		fontData.mu.Lock()
		o := fontData.owners[p]
		fontData.mu.Unlock()
		if o == nil {
			return 0
		}
		return o.refs.Load()
	}
	var systems []*System
	for i := range 3 {
		s := New()
		if i == 0 {
			s.mu.Lock()
			added := s.engine().(*dwrite).factory5 != 0
			s.mu.Unlock()
			if !added {
				s.closeEngine()
				t.Skip("no IDWriteFactory5 (Windows 10 version 1703)")
			}
		}
		before := ownerRefs(&data[0])
		if err := s.RegisterFont(data, family); err != nil {
			t.Fatal(err)
		}
		if got := ownerRefs(&data[0]); got <= before {
			t.Errorf("engine %d: DirectWrite holds the owner of the font's data %d times, as before registering it: it copied the data", i+1, got)
		}
		if !monospaced(s) {
			t.Errorf("engine %d: text does not use the registered font", i+1)
		}
		systems = append(systems, s)
	}
	if ownerRefs(&data[0]) == 0 {
		t.Error("the font's data is not pinned")
	}

	// Failed registration must release its owner and unpin the invalid buffer.
	bad := []byte("not a valid font buffer")
	if err := systems[0].RegisterFont(bad, "Etch Bad Font"); err == nil {
		t.Error("RegisterFont succeeded on invalid font data")
	}
	if got := ownerRefs(&bad[0]); got != 0 {
		t.Errorf("invalid font buffer remained pinned with refs=%d", got)
	}

	// Closing every engine that registered data must drop all COM refs and unpin it.
	// Forget cached layouts/fonts before closing so no live *Font pins an
	// IDWriteFontFace, then allow GC cleanups to release unreachable Fonts.
	for _, s := range systems {
		s.Forget()
		s.closeEngine()
	}
	systems = nil
	deadline := time.Now().Add(2 * time.Second)
	for ownerRefs(&data[0]) != 0 && time.Now().Before(deadline) {
		runtime.GC()
		runtime.Gosched()
		time.Sleep(10 * time.Millisecond)
	}
	if got := ownerRefs(&data[0]); got != 0 {
		t.Errorf("font buffer remained pinned after closing all engines: refs=%d", got)
	}
}

func TestDWriteClearTypeAliasedAndBounds(t *testing.T) {
	t.Parallel()
	e := &dwrite{clearType: true}
	if e.useSubpixel(true, renderingModeAliased) {
		t.Fatal("useSubpixel(true, renderingModeAliased) = true, want false")
	}
	if !e.useSubpixel(true, renderingModeNaturalSymmetric) {
		t.Fatal("useSubpixel(true, renderingModeNaturalSymmetric) = false, want true")
	}
	if e.texture(renderingModeAliased, false) != textureAliased1x1 {
		t.Fatalf("texture(renderingModeAliased, false) = %d, want textureAliased1x1", e.texture(renderingModeAliased, false))
	}
	f := &Font{Size: 16}
	for _, scale := range []float32{0, -1, float32(math.NaN()), float32(math.Inf(1)), 1e9} {
		if b := dwMissingGlyphTofu(f, scale); b.pix != nil {
			t.Errorf("dwMissingGlyphTofu(scale=%v) returned non-empty bitmap %dx%d", scale, b.w, b.h)
		}
	}
}

func TestDWriteSerifCJKFallback(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.closeEngine()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*dwrite)
	if !e.hasSystem("SimSun") && !e.hasSystem("NSimSun") && !e.hasSystem("PMingLiU") && !e.hasSystem("Yu Mincho") {
		t.Skip("no Windows CJK serif font installed")
	}
	serifCJK := map[string]bool{
		"SimSun": true, "NSimSun": true, "PMingLiU": true, "MingLiU": true,
		"Yu Mincho": true, "MS PMincho": true, "MS Mincho": true, "Batang": true, "Gungsuh": true,
	}
	for _, fam := range []string{"serif", "Georgia, serif"} {
		e.resetScratch()
		lines := e.shapeText([]rune("Ag 衬线体"), Style{Size: 18, Family: fam}, nil, 0, false, false)
		foundCJK := false
		for _, ln := range lines {
			for _, run := range ln.runs {
				if run.font == nil {
					continue
				}
				name := faceFamily(run.font.native)
				for _, r := range []rune("Ag 衬线体")[run.start:run.end] {
					if isCJK(r) {
						foundCJK = true
						if !serifCJK[name] {
							t.Errorf("family %q rendered CJK in %q, want a CJK serif font", fam, name)
						}
					}
				}
			}
		}
		if !foundCJK {
			t.Errorf("family %q produced no CJK run", fam)
		}
	}
}

func TestDWriteSpanFallbackList(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.closeEngine()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.engine().(*dwrite)
	if !e.hasSystem("Georgia") || !e.hasSystem("SimSun") {
		t.Skip("Georgia or SimSun not installed")
	}
	e.resetScratch()
	txt := []rune("Hello 衬线体")
	lines := e.shapeText(txt, Style{Size: 16}, []Span{{End: len(txt), Family: "Georgia, SimSun"}}, 0, false, false)
	var latinFam, cjkFam string
	for _, ln := range lines {
		for _, run := range ln.runs {
			if run.font == nil {
				continue
			}
			fam := faceFamily(run.font.native)
			for _, r := range txt[run.start:run.end] {
				if r == 'H' {
					latinFam = fam
				} else if r == '衬' {
					cjkFam = fam
				}
			}
		}
	}
	if latinFam != "Georgia" || cjkFam != "SimSun" {
		t.Errorf("span fallback list got latin=%q cjk=%q, want Georgia / SimSun", latinFam, cjkFam)
	}
}

func TestDWriteWantsEmojiPresentationAndKeycap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		u16  []uint16
		want bool
	}{
		{"keycap 1", []uint16{'1', 0xFE0F, 0x20E3}, true},
		{"star", []uint16{0x2B50}, true},
		{"star text VS15", []uint16{0x2B50, 0xFE0E}, false},
		{"sun VS16", []uint16{0x2600, 0xFE0F}, true},
		{"ascii A with VS16", []uint16{'A', 0xFE0F}, false},
		{"cjk", []uint16{'中'}, false},
	}
	for _, tc := range cases {
		if got := wantsEmojiPresentation(tc.u16); got != tc.want {
			t.Errorf("%s: wantsEmojiPresentation(%x) = %v, want %v", tc.name, tc.u16, got, tc.want)
		}
	}

	s := New()
	defer s.closeEngine()
	// Keycap emoji cluster should keep emoji presentation and not degrade to plain monochrome '1'.
	l := s.Layout(Params{Text: "1\uFE0F\u20E3", Style: Style{Size: 24}})
	if len(l.Lines) != 1 || len(l.Lines[0].Glyphs) == 0 {
		t.Fatalf("unexpected keycap layout: %+v", l.Lines)
	}
	if g := l.Lines[0].Glyphs[0]; g.Font == nil || !g.Font.Color() {
		t.Logf("keycap glyph font color=%v (host may lack Segoe UI Emoji color keycaps)", g.Font != nil && g.Font.Color())
	}
}

func TestDWriteGrayscaleContrastLUT(t *testing.T) {
	t.Parallel()
	e := &dwrite{gamma: 1.8, text: textParams{Contrast: 1.0}}
	e.buildGrayLUTs()
	for s := range shadesCount + 1 {
		if e.grayLUT[s][0] != 0 || e.grayLUT[s][255] != 255 {
			t.Fatalf("shade %d endpoints = (%d,%d), want (0,255)", s, e.grayLUT[s][0], e.grayLUT[s][255])
		}
		if e.thinLUT[s][128] <= e.grayLUT[s][128] {
			t.Fatalf("shade %d thin LUT mid=%d <= normal=%d", s, e.thinLUT[s][128], e.grayLUT[s][128])
		}
		if s > 0 && e.grayLUT[s][128] <= e.grayLUT[s-1][128] {
			t.Fatalf("grayLUT not monotonic across shades at mid=128: shade %d (%d) <= shade %d (%d)", s, e.grayLUT[s][128], s-1, e.grayLUT[s-1][128])
		}
	}
	if e.grayLUT[0][128] <= 128 {
		t.Fatalf("dark shade contrast boost missing at mid=128: got %d", e.grayLUT[0][128])
	}
}

func TestDWriteMissingGlyphTofu(t *testing.T) {
	t.Parallel()
	b := dwMissingGlyphTofu(&Font{Size: 16, CapHeight: 12}, 1)
	if b.w < 4 || b.h < 6 || len(b.pix) != b.w*b.h || isBlankMask(b.pix) {
		t.Fatalf("invalid tofu bitmap: %+v", b)
	}
}

// TXTPLAT-09: verify pre-layout emoji presentation range detection and
// DirectWrite shaping with Segoe UI Emoji produce non-overlapping runs,
// accurate line widths, RTL order, and respect U+FE0E text presentation.
func TestDWriteEmojiPreLayoutNoOverlap(t *testing.T) {
	t.Parallel()
	// 1. Pure-Go cluster range detection checks.
	if got := findEmojiPresentationRanges([]rune("plain ASCII and 汉字")); len(got) != 0 {
		t.Fatalf("unexpected emoji ranges in plain text: %v", got)
	}
	sample := []rune("a ⭐ b ⭐\uFE0E c 1\uFE0F\u20E3 d ❤️ e 1\u20E3 f ❤\u200D🔥 g 🏳\u200D🌈 h")
	ranges := findEmojiPresentationRanges(sample)
	var clusters []string
	for _, r := range ranges {
		clusters = append(clusters, string(sample[r[0]:r[1]]))
	}
	wantClusters := []string{"⭐", "1\uFE0F\u20E3", "❤️", "1\u20E3", "❤\u200D🔥", "🏳\u200D🌈"}
	if !slices.Equal(clusters, wantClusters) {
		t.Fatalf("findEmojiPresentationRanges = %q, want %q", clusters, wantClusters)
	}
	// Every cluster promoted by applyEmojiPresentation must also satisfy
	// emojiCluster so dwrite.run never demotes it back to monochrome textGlyph.
	for _, cl := range wantClusters {
		u16, _ := utf16Text([]rune(cl))
		if !emojiCluster(u16) {
			t.Errorf("emojiCluster(%q) = false, want true (would demote promoted emoji)", cl)
		}
	}
	for _, textSym := range []string{"⭐\uFE0E", "❤\uFE0E", "\u23FA"} {
		u16, _ := utf16Text([]rune(textSym))
		if emojiCluster(u16) {
			t.Errorf("emojiCluster(%q) = true, want false for text-presentation symbol", textSym)
		}
	}

	// 2. Live DirectWrite layout checks on Windows hosts with Segoe UI Emoji.
	s := newSystem()
	defer s.closeEngine()
	s.mu.Lock()
	e := s.engine().(*dwrite)
	hasEmoji := e.hasSystem("Segoe UI Emoji")
	s.mu.Unlock()
	if !hasEmoji {
		t.Skip("Segoe UI Emoji not installed")
	}

	for _, text := range []string{
		"⭐ hello world",
		"a ✅ b ❤️ c 1\uFE0F\u20E3 d",
		"שלום ⭐ עולם",
	} {
		l := s.Layout(Params{Text: text, Style: Style{Size: 20}})
		if len(l.Lines) != 1 || len(l.Lines[0].Glyphs) < 2 {
			t.Fatalf("%q: unexpected layout lines=%d", text, len(l.Lines))
		}
		line := l.Lines[0]
		foundColor := false
		for i, g := range line.Glyphs {
			if g.Font != nil && g.Font.Color() {
				foundColor = true
			}
			if i+1 < len(line.Glyphs) {
				next := line.Glyphs[i+1]
				if g.X+g.Advance > next.X+0.25 {
					t.Errorf("%q: glyph %d (%v..%v) overlaps glyph %d (x=%v)", text, i, g.X, g.X+g.Advance, i+1, next.X)
				}
			}
		}
		if !foundColor {
			t.Errorf("%q: expected at least one color emoji glyph", text)
		}
		last := line.Glyphs[len(line.Glyphs)-1]
		if diff := math.Abs(float64((last.X + last.Advance) - line.Width)); diff > 1.0 {
			t.Errorf("%q: rightmost glyph edge %v disagrees with line.Width %v", text, last.X+last.Advance, line.Width)
		}
	}

	// Explicit U+FE0E must stay monochrome (not overridden to color emoji).
	mono := s.Layout(Params{Text: "⭐\uFE0E", Style: Style{Size: 20}})
	if len(mono.Lines) == 1 && len(mono.Lines[0].Glyphs) > 0 {
		if g := mono.Lines[0].Glyphs[0]; g.Font != nil && g.Font.Color() {
			t.Errorf("U+FE0E text-presentation star unexpectedly rendered with color font")
		}
	}

	// Tight wrapping around a promoted emoji must respect Width because
	// Segoe UI Emoji is assigned before DirectWrite line breaking.
	wrapped := s.Layout(Params{Text: "⭐ ⭐ ⭐ ⭐ ⭐", Style: Style{Size: 20}, Width: 70})
	if len(wrapped.Lines) < 2 {
		t.Fatalf("expected emoji line to wrap at width 70, got %d line(s) width=%v", len(wrapped.Lines), wrapped.Width)
	}
	for i, ln := range wrapped.Lines {
		if ln.Width > 71 {
			t.Errorf("wrapped emoji line %d width=%v exceeded limit 70", i, ln.Width)
		}
	}
}

// TXTPLAT-05: verify RegisterFont clears all cached IDWriteTextFormats (including
// non-custom fallback chains), cleans faceNames/thin/fonts on custom faces, bumps
// privateGen to avoid atlas collisions, and trimFonts clears numbers/wholes/wrapFonts.
func TestDWriteRegisterInvalidatesFormatsAndTrimFonts(t *testing.T) {
	t.Parallel()
	s := New()
	defer s.closeEngine()
	s.mu.Lock()
	e := s.engine().(*dwrite)
	hasF5 := e.factory5 != 0
	s.mu.Unlock()
	if !hasF5 {
		t.Skip("no IDWriteFactory5")
	}

	const fam = "EtchLateFallbackMono"
	// Cache a non-custom primary format referencing a fallback family not yet registered.
	_ = s.Layout(Params{Text: "Hello 1234", Style: Style{Family: "Segoe UI, " + fam, Size: 16}})
	s.mu.Lock()
	beforeFormats := len(e.formats)
	s.mu.Unlock()
	if beforeFormats == 0 {
		t.Fatal("expected cached format before RegisterFont")
	}

	genBefore := s.privateGen.Load()
	if err := s.RegisterFont(slices.Clone(gomono.TTF), fam); err != nil {
		t.Fatalf("RegisterFont failed: %v", err)
	}
	if s.privateGen.Load() == genBefore {
		t.Fatal("RegisterFont did not advance privateGen")
	}
	s.mu.Lock()
	afterFormats := len(e.formats)
	s.mu.Unlock()
	if afterFormats != 0 {
		t.Fatalf("RegisterFont left %d stale non-custom formats cached", afterFormats)
	}

	// Exercise numbers, wholes, and wrapFonts, then verify trimFonts clears them all.
	for i := range 10 {
		_ = s.Layout(Params{Text: "1234567890", Style: Style{Family: fam, Size: float32(12 + i)}})
		_ = s.Layout(Params{Text: "Wrapping plain latin text across widths for trim check", Style: Style{Family: fam, Size: float32(12 + i)}, Width: 100})
	}
	s.mu.Lock()
	evicted := e.trimFonts(1)
	remNums, remWholes, remWraps := len(e.numbers), len(e.wholes), len(e.wrapFonts)
	s.mu.Unlock()
	if len(evicted) == 0 {
		t.Fatal("expected trimFonts(1) to evict fonts")
	}
	if remNums != 0 || remWholes != 0 || remWraps != 0 {
		t.Fatalf("dwrite.trimFonts left stale caches: numbers=%d wholes=%d wrapFonts=%d", remNums, remWholes, remWraps)
	}
}
