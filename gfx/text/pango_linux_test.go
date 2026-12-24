//go:build linux && !android && (amd64 || arm64) && !android

package text

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/ebitengine/purego"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/gomediumitalic"
	"golang.org/x/image/font/gofont/gomonobolditalic"
)

// Punctuation and full-width forms in a language that writes Han get the
// family the language picks before the generic families (#595), and
// nothing else does.
func TestHanPunctRuns(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text  string
		style Style
		spans []Span
		want  []hanRun
	}{
		{"macOS、Windows、Linux", Style{Lang: "zh-Hans"}, nil, []hanRun{{5, 6, "zh-Hans", ""}, {13, 14, "zh-Hans", ""}}},
		{"a（b）c", Style{Lang: "ja", Family: "Inter"}, nil, []hanRun{{1, 2, "ja", "Inter"}, {3, 4, "ja", "Inter"}}},
		{"文件、。编辑", Style{Lang: "zh"}, nil, []hanRun{{2, 4, "zh", ""}}},
		{"macOS、Windows", Style{Lang: "en"}, nil, nil},
		{"macOS、Windows", Style{}, nil, nil},
		{"a、b、c", Style{Lang: "en"}, []Span{{End: 2, Lang: "zh-Hant"}, {End: 5}}, []hanRun{{1, 2, "zh-Hant", ""}}},
		{"a、、b", Style{Lang: "zh-Hans"}, []Span{{End: 2, Family: "serif"}, {End: 4}}, []hanRun{{1, 2, "zh-Hans", "serif"}, {2, 3, "zh-Hans", ""}}},
	} {
		if got := hanPunctRuns([]rune(c.text), c.style, c.spans); !reflect.DeepEqual(got, c.want) {
			t.Errorf("hanPunctRuns(%q, %+v, %+v) = %v, want %v", c.text, c.style, c.spans, got, c.want)
		}
	}
}

func TestPangoFamilyBeforeGeneric(t *testing.T) {
	t.Parallel()
	before := func(generic string) string { return "CJK " + generic }
	for _, c := range []struct{ list, want string }{
		{"", "CJK system-ui,UI,system-ui,sans-serif"},
		{"sans-serif", "CJK sans-serif,sans-serif"},
		{"Inter, monospace, serif", "Inter,CJK monospace,monospace,serif"},
		{"Inter", "Inter,CJK system-ui"},
	} {
		if got := pangoFamily(c.list, "UI", before); got != c.want {
			t.Errorf("pangoFamily(%q) = %q, want %q", c.list, got, c.want)
		}
		if got, want := pangoFamily(c.list, "UI", func(string) string { return "" }), pangoFamily(c.list, "UI", nil); got != want {
			t.Errorf("pangoFamily(%q) without a family = %q, want %q", c.list, got, want)
		}
	}
}

func TestFcHanLang(t *testing.T) {
	t.Parallel()
	for tag, want := range map[string]string{
		"zh": "zh-cn", "zh-Hans": "zh-cn", "zh-CN": "zh-cn", "zh_CN": "zh-cn", "zh-Hans-SG": "zh-sg", "zh-SG": "zh-sg",
		"zh-Hant": "zh-tw", "zh-TW": "zh-tw", "zh-Hant-HK": "zh-hk", "zh-HK": "zh-hk", "zh-MO": "zh-mo", "zh-Hans-HK": "zh-cn",
		"yue": "zh-hk", "yue-Hans": "zh-cn", "cmn-Hant-TW": "zh-tw", "ja": "ja", "ja-JP": "ja", "ko-KR": "ko",
	} {
		if got := fcHanLang(tag); got != want {
			t.Errorf("fcHanLang(%q) = %q, want %q", tag, got, want)
		}
	}
}

// With the system's fonts, an ideographic comma between Latin words in
// Chinese is drawn with the font fontconfig picks for Chinese (#595).
func TestPangoHanPunctBetweenLatin(t *testing.T) {
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	han := e.hanFamily("zh-Hans", "sans-serif")
	if han == "" {
		t.Skip("no font for Chinese")
	}
	want := e.shape([]rune("、"), Style{Family: han, Size: 12, Lang: "zh-Hans"}, nil, 0, false, false)[0].runs[0].font
	text := []rune("macOS、Windows")
	for _, r := range e.shape(text, Style{Family: "sans-serif", Size: 12, Lang: "zh-Hans"}, nil, 0, false, false)[0].runs {
		if r.start <= 5 && 5 < r.end && r.font != want {
			t.Errorf("、 drawn with another font than %s's", han)
		}
	}
}

// A flex item may give text exactly the width of its unconstrained
// layout. Kerning in strings such as "11" must not make Pango wrap it.
func TestPangoLayoutAtMeasuredWidth(t *testing.T) {
	t.Parallel()
	s := newSystem()
	for _, family := range []string{"sans-serif", "serif", "monospace"} {
		for _, size := range []float32{10, 12, 14, 16} {
			for _, value := range []string{"11", "10", "12", "1911", "2011", "2111", "2211", "2001", "2002", "2012", "2021", "2011-04-17", "2011-06-17", "11:30", "2.11.1", "AV", "office"} {
				t.Run(fmt.Sprintf("%s/%g/%s", family, size, value), func(t *testing.T) {
					p := Params{Text: value, Style: Style{Family: family, Size: size}}
					p.Width = s.Layout(p).Width
					for _, maxLines := range []int{0, 1} {
						p.MaxLines = maxLines
						l := s.Layout(p)
						if len(l.Lines) != 1 || l.Truncated || l.Lines[0].End != len(l.Runes) {
							t.Errorf("at measured width %g, MaxLines %d: %d lines, truncated %v, end %d of %d", p.Width, maxLines, len(l.Lines), l.Truncated, l.Lines[0].End, len(l.Runes))
						}
					}
				})
			}
		}
	}
}

// Letter spacing makes a text's measured width fractional, so a flex
// item may lay it out at a width a thousandth of a dip short of its own
// measurement. Truncating the scaled width must not wrap it.
func TestPangoLayoutAtMeasuredWidthWithLetterSpacing(t *testing.T) {
	t.Parallel()
	s := newSystem()
	for _, spacing := range []float32{0.1, 0.25, 0.5, 1, 1.5} {
		for _, value := range []string{"System", "Settings", "Favorites", "Home", "Now Playing"} {
			t.Run(fmt.Sprintf("%g/%s", spacing, value), func(t *testing.T) {
				p := Params{Text: value, Style: Style{Family: "sans-serif", Size: 14, LetterSpacing: spacing}}
				p.Width = s.Layout(p).Width
				for _, maxLines := range []int{0, 1} {
					p.MaxLines = maxLines
					l := s.Layout(p)
					if len(l.Lines) != 1 || l.Truncated || l.Lines[0].End != len(l.Runes) {
						t.Errorf("at measured width %g, MaxLines %d: %d lines, truncated %v, end %d of %d", p.Width, maxLines, len(l.Lines), l.Truncated, l.Lines[0].End, len(l.Runes))
					}
				}
			})
		}
	}
}

// Goroutines that write the same font to the cache at once each find the
// whole font there afterwards (#682).
func TestWriteCacheFileConcurrent(t *testing.T) {
	data := make([]byte, 1<<20)
	for i := range data {
		data[i] = byte(i * 7)
	}
	for round := range 20 {
		dir := t.TempDir()
		path := filepath.Join(dir, "font.font")
		var wg sync.WaitGroup
		errs := make([]error, 16)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := writeCacheFile(dir, path, data); err != nil {
					errs[i] = err
					return
				}
				got, err := os.ReadFile(path)
				if err == nil && !bytes.Equal(got, data) {
					err = fmt.Errorf("read %d bytes, not the font's %d", len(got), len(data))
				}
				errs[i] = err
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d, writer %d: %v", round, i, err)
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("round %d: %d files in the cache, want only the font", round, len(entries))
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o644 {
			t.Fatalf("round %d: font's mode %v, want 0644", round, mode)
		}
	}
}

// Each isolated System registering private fonts uses its own private FcConfig
// without mutating process-global FcConfigGetCurrent() or leaking into sibling
// Systems (TXTPLAT-08). Registering the same font file repeatedly on one System
// adds it to that engine's private FcConfig only once.
func TestPangoRegisterAddsFileOnce(t *testing.T) {
	if _, err := newPango(); err != nil {
		t.Skip(err)
	}
	l := &pangoLib
	if l.fcConfigAppFontAddFile == nil || l.fcFontSetAdd == nil || l.fontMapConfigChanged == nil ||
		l.fcInitLoadConfigAndFonts == nil || l.fontMapSetConfig == nil {
		t.Skip("no fontconfig or PangoFT2")
	}
	const family = "Etch Test Once Mono"
	facesOf := func(cfg uintptr) int32 {
		if cfg == 0 {
			return 0
		}
		set := l.fcConfigGetFonts(cfg, fcSetApplication)
		if set == nil {
			return 0
		}
		return set.nfont
	}
	monospaced := func(s *System) bool {
		width := func(text string) float32 {
			return s.Layout(Params{Text: text, Style: Style{Size: 20, Family: family}}).Lines[0].Width
		}
		i, m := width("iiiiiiii"), width("mmmmmmmm")
		return i > m-0.5 && i < m+0.5
	}

	globalBefore := facesOf(l.fcConfigGetCurrent())
	s1 := New()
	defer s1.Close()
	s1.Layout(Params{Text: "Hello", Style: Style{Size: 20}})
	if err := s1.RegisterFont(gomonobolditalic.TTF, family); err != nil {
		t.Fatal(err)
	}
	if !monospaced(s1) {
		t.Fatal("s1: text does not use the registered font")
	}
	if got := facesOf(l.fcConfigGetCurrent()); got != globalBefore {
		t.Fatalf("RegisterFont mutated process-global FcConfigGetCurrent: %d -> %d", globalBefore, got)
	}

	// Re-registering the same font on s1 adds the file only once to s1's private FcConfig.
	s1.mu.Lock()
	p1 := s1.eng.(*pangoEngine)
	cfg1 := p1.fcConfig
	wantFaces := facesOf(cfg1)
	s1.mu.Unlock()
	if cfg1 == 0 || wantFaces == 0 {
		t.Fatalf("expected non-zero private FcConfig with app fonts, cfg=%#x faces=%d", cfg1, wantFaces)
	}
	if err := s1.RegisterFont(gomonobolditalic.TTF, family); err != nil {
		t.Fatal(err)
	}
	if got := facesOf(cfg1); got != wantFaces {
		t.Fatalf("repeat RegisterFont grew private FcConfig app font count: %d -> %d", wantFaces, got)
	}

	// A sibling isolated System must NOT see s1's private font until it registers it.
	s2 := New()
	defer s2.Close()
	for _, fam := range s2.FontFamilies() {
		if fam.Name == family {
			t.Fatalf("private font %q leaked into sibling System s2", family)
		}
	}
	// Concurrent RegisterFont on s2 while s1 shapes and runs hanFamily must be race-free.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 10 {
			_ = s1.Layout(Params{Text: "macOS、Windows Hello", Style: Style{Size: 16, Family: family, Lang: "zh-Hans"}})
		}
	}()
	go func() {
		defer wg.Done()
		if err := s2.RegisterFont(gomonobolditalic.TTF, family); err != nil {
			t.Errorf("s2.RegisterFont failed: %v", err)
		}
	}()
	wg.Wait()
	if !monospaced(s2) {
		t.Fatal("s2: text does not use its registered font")
	}
}

// Re-registering already-edited faces on the same private FcConfig leaves them
// untouched (no redundant fcPatternDel mutations), and keeps family isolation
// intact across sibling Systems (TXTPLAT-08).
func TestPangoRegisterLeavesEditedFacesAlone(t *testing.T) {
	if _, err := newPango(); err != nil {
		t.Skip(err)
	}
	l := &pangoLib
	if l.fcConfigAppFontAddFile == nil || l.fcFontSetAdd == nil || l.fontMapConfigChanged == nil ||
		l.fcPatternDel == nil || l.fcInitLoadConfigAndFonts == nil || l.fontMapSetConfig == nil {
		t.Skip("no fontconfig or PangoFT2")
	}
	register := func(s *System) {
		t.Helper()
		// The italic face's own family, Go Medium, goes to the upright, as
		// in TestRegisterFontUnderOwnFamily.
		if err := s.RegisterFont(gomediumitalic.TTF, "Etch Test Given Medium Italic"); err != nil {
			t.Fatal(err)
		}
		if err := s.RegisterFont(gomedium.TTF, "Go Medium"); err != nil {
			t.Fatal(err)
		}
	}
	width := func(s *System, family string, italic bool) float32 {
		return s.Layout(Params{Text: "The quick brown fox jumps over the lazy dog", Style: Style{Size: 40, Family: family, Weight: 500, Italic: italic}}).Width
	}
	first := New()
	defer first.Close()
	register(first)
	upright, italic := width(first, "Go Medium", false), width(first, "Etch Test Given Medium Italic", true)
	if upright == italic {
		t.Fatalf("Go Medium's faces are alike: %v", upright)
	}
	if got := width(first, "Go Medium", true); got == italic {
		t.Errorf("Go Medium, italic: width %v matched face registered under another family", got)
	}

	// Re-registering the same pair on first must not re-edit already-edited patterns.
	del := l.fcPatternDel
	t.Cleanup(func() { l.fcPatternDel = del })
	var dels int
	l.fcPatternDel = func(pattern uintptr, object string) int32 {
		dels++
		return del(pattern, object)
	}
	register(first)
	if dels != 0 {
		t.Fatalf("repeat RegisterFont on same System re-edited faces: %d deletions", dels)
	}
	if got := width(first, "Go Medium", true); got == italic {
		t.Errorf("Go Medium, italic after repeat: width %v, the face registered under another family", got)
	}
	if got := width(first, "Etch Test Given Medium Italic", true); got != italic {
		t.Errorf("Etch Test Given Medium Italic after repeat: width %v, want %v", got, italic)
	}
}

// lcdFilterRule gives subpixel glyphs FreeType's LCD filter where
// fontconfig names no filter, as cairo 1.17 and later do by default, and
// keeps a filter fontconfig names (#1025).
func TestLCDFilterRule(t *testing.T) {
	if _, err := newPango(); err != nil {
		t.Skip(err)
	}
	l := &pangoLib
	if l.cairoVersion() < 11700 || l.fcConfigParseFromMemory == nil {
		t.Skip("needs cairo 1.17 or later, whose default filter is FreeType's")
	}
	draw := func() []byte {
		e, err := newPango()
		if err != nil {
			t.Fatal(err)
		}
		e.setFontRendering(FontRendering{Antialias: AntialiasSubpixel, Hinting: HintingSlight, Subpixels: SubpixelRGB})
		var out []byte
		for _, r := range e.shape([]rune("Illumination 测试"), Style{Family: "sans-serif", Size: 13}, nil, 0, false, false)[0].runs {
			for _, g := range r.glyphs {
				if b := e.draw(r.font, g.ID, 1, 0, true); b.pix != nil {
					if !b.subpixel {
						t.Fatal("glyph not drawn with subpixel antialiasing")
					}
					out = append(out, b.pix...)
				}
			}
		}
		return out
	}
	// Rules loaded later apply later, as the user's after the system's.
	rule := func(xml string) {
		t.Helper()
		if l.fcConfigParseFromMemory(l.fcConfigGetCurrent(), xml, int32(gTrue)) == 0 {
			t.Fatalf("fontconfig refused %s", xml)
		}
	}
	set := func(edit string) string {
		return `<?xml version="1.0"?><!DOCTYPE fontconfig SYSTEM "fonts.dtd"><fontconfig><match target="font">` + edit + `</match></fontconfig>`
	}
	rule(set(`<edit name="lcdfilter" mode="assign"><const>lcdlegacy</const></edit>`))
	legacy := draw()
	rule(lcdFilterRule)
	if !bytes.Equal(draw(), legacy) {
		t.Error("lcdFilterRule replaced the legacy filter fontconfig names")
	}
	rule(set(`<edit name="lcdfilter" mode="delete"/>`))
	unnamed := draw()
	if bytes.Equal(unnamed, legacy) {
		t.Fatal("cairo draws subpixel glyphs with the legacy filter by default")
	}
	rule(lcdFilterRule)
	if !bytes.Equal(draw(), unnamed) {
		t.Error("where fontconfig names no filter, lcdFilterRule draws otherwise than cairo's default")
	}
	rule(set(`<edit name="lcdfilter" mode="assign"><const>lcddefault</const></edit>`))
	if !bytes.Equal(draw(), unnamed) {
		t.Error("cairo's default filter is not FreeType's")
	}
}

// Where the desktop's settings leave antialiasing to fontconfig (no
// XSETTINGS value) and fontconfig gives fonts subpixel antialiasing
// (rgba), glyphs are drawn in grayscale, not in the colors of their
// subpixels, which made them color glyphs, white whatever the text's
// color (#1426).
func TestGrayGlyphsWhereFontconfigAsksForSubpixels(t *testing.T) {
	if _, err := newPango(); err != nil {
		t.Skip(err)
	}
	l := &pangoLib
	if l.fcConfigParseFromMemory == nil {
		t.Skip("no FcConfigParseAndLoadFromMemory")
	}
	rgba := `<?xml version="1.0"?><!DOCTYPE fontconfig SYSTEM "fonts.dtd"><fontconfig><match target="font">` +
		`<edit name="rgba" mode="assign"><const>rgb</const></edit></match></fontconfig>`
	if l.fcConfigParseFromMemory(l.fcConfigGetCurrent(), rgba, int32(gTrue)) == 0 {
		t.Fatalf("fontconfig refused %s", rgba)
	}
	for _, r := range []FontRendering{
		{},
		{Antialias: AntialiasGray, Hinting: HintingSlight},
		{Antialias: AntialiasSubpixel, Hinting: HintingSlight, Subpixels: SubpixelRGB},
		{Antialias: AntialiasNone, Hinting: HintingFull, Subpixels: SubpixelRGB},
	} {
		e, err := newPango()
		if err != nil {
			t.Fatal(err)
		}
		e.setFontRendering(r)
		_, subpixel := e.textParams()
		drawn := 0
		for _, run := range e.shape([]rune("Candle 显示右侧边栏"), Style{Family: "sans-serif", Size: 13}, nil, 0, false, false)[0].runs {
			for _, g := range run.glyphs {
				b := e.glyph(run.font, g.ID, 1, 0, 0, subpixel)
				if b.pix == nil {
					continue
				}
				if b.color {
					t.Errorf("settings %+v: glyph %d drawn as a color glyph", r, g.ID)
				}
				// Pango emits PANGO_GLYPH_UNKNOWN_FLAG for missing characters
				// (e.g. CJK without fonts-noto-cjk); glyph renders those via
				// missingGlyphTofu, a grayscale outline without subpixels.
				if g.ID&pangoGlyphUnknow != 0 {
					continue
				}
				drawn++
				if b.subpixel != subpixel {
					t.Errorf("settings %+v: glyph %d drawn with subpixels %v, want %v", r, g.ID, b.subpixel, subpixel)
				}
			}
		}
		if drawn == 0 {
			t.Skip("no glyphs drawn")
		}
	}
}

func TestGrayscaleFontPreservesColorGlyphs(t *testing.T) {
	t.Parallel()
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	found := false
	for _, f := range e.fontMapFamilies() {
		if f.Name == "Noto Color Emoji" {
			found = true
			break
		}
	}
	if !found {
		t.Skip("needs Noto Color Emoji")
	}
	e.setFontRendering(FontRendering{Antialias: AntialiasGray, Hinting: HintingSlight, Subpixels: SubpixelRGB})
	drawn := 0
	for _, run := range e.shape([]rune("😀"), Style{Family: "Noto Color Emoji", Size: 20}, nil, 0, false, false)[0].runs {
		for _, g := range run.glyphs {
			b := e.glyph(run.font, g.ID, 1, 0, 0, false)
			if b.pix == nil {
				continue
			}
			drawn++
			if !b.color || b.subpixel {
				t.Errorf("emoji glyph %d: color=%v, subpixel=%v", g.ID, b.color, b.subpixel)
			}
		}
	}
	if drawn == 0 {
		t.Fatal("no emoji glyphs drawn")
	}
}

func TestPangoShapePreservesPriorScratch(t *testing.T) {
	t.Parallel()
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	defer e.close()
	e.resetScratch()
	first := e.shape([]rune("First line"), Style{Size: 14}, nil, 0, false, false)
	if len(first) == 0 || len(first[0].runs) == 0 || len(first[0].runs[0].glyphs) == 0 {
		t.Fatal("missing first shape result")
	}
	snapshot := append([]Glyph(nil), first[0].runs[0].glyphs...)

	second := e.shape([]rune("Totally different second text"), Style{Size: 14}, nil, 0, false, false)
	if len(second) == 0 {
		t.Fatal("missing second shape result")
	}
	if !reflect.DeepEqual(first[0].runs[0].glyphs, snapshot) {
		t.Fatalf("second shape clobbered first scratch glyphs: got %+v, want %+v", first[0].runs[0].glyphs, snapshot)
	}
}

func TestPangoPreservesFractionalGlyphPositions(t *testing.T) {
	t.Parallel()
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	defer e.close()
	lines := e.shape([]rune("Scroll Choreography Header"), Style{Family: "sans-serif", Size: 15}, nil, 0, false, false)
	if len(lines) == 0 || len(lines[0].runs) == 0 {
		t.Fatal("missing shaped runs")
	}
	fractional := false
	for _, run := range lines[0].runs {
		for _, g := range run.glyphs {
			if g.X != float32(int(g.X)) || g.Advance != float32(int(g.Advance)) {
				fractional = true
				break
			}
		}
	}
	if !fractional {
		t.Fatalf("all glyph positions and advances were snapped to whole DIPs")
	}
}

func TestPangoRasterInvalidScaleAndBounds(t *testing.T) {
	t.Parallel()
	f := &Font{Size: 16}
	badScales := []float32{0, -1, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), 1e9, math.MaxFloat32}
	for _, sc := range badScales {
		if b := missingGlyphTofu(f, sc); b.pix != nil || b.w != 0 || b.h != 0 {
			t.Errorf("missingGlyphTofu(scale=%v) = %dx%d, want empty", sc, b.w, b.h)
		}
	}
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	defer e.close()
	lines := e.shape([]rune("A"), Style{Size: 16}, nil, 0, false, false)
	if len(lines) == 0 || len(lines[0].runs) == 0 || len(lines[0].runs[0].glyphs) == 0 {
		t.Fatal("missing shaped glyph")
	}
	run := lines[0].runs[0]
	gid := run.glyphs[0].ID
	for _, sc := range badScales {
		if b := e.glyph(run.font, gid, sc, 0, 0, false); b.pix != nil || b.w != 0 || b.h != 0 {
			t.Errorf("pangoEngine.glyph(scale=%v) = %dx%d, want empty", sc, b.w, b.h)
		}
	}
}

// TXTPLAT-07: verify pangoEngine.fontOf queries FcPatternGetBool("color")
// eagerly so Font.Color(), ColorGlyphBitmap(), GlyphPath(), and faceFlagsOf()
// classify color emoji accurately BEFORE the first glyph is rasterized, and
// hybrid monochrome glyphs never revert a color font back to monochrome.
func TestPangoEagerColorFontDetection(t *testing.T) {
	t.Parallel()
	s := newSystem()
	defer s.closeEngine()

	// Plain ASCII font must be eagerly classified as known monochrome before rasterization.
	plain := s.Layout(Params{Text: "A", Style: Style{Size: 20}})
	if len(plain.Lines) != 1 || len(plain.Lines[0].Glyphs) == 0 || plain.Lines[0].Glyphs[0].Font == nil {
		t.Fatal("missing plain ASCII glyph")
	}
	pf := plain.Lines[0].Glyphs[0].Font
	if pangoLib.fcPatternGetBool != nil {
		if known, color := pf.colorInfo(); !known || color {
			t.Fatalf("plain ASCII font colorInfo = (known=%v, color=%v), want (true, false)", known, color)
		}
	}
	if pf.Color() {
		t.Fatal("plain ASCII font reported Color() == true")
	}

	// Color emoji must report Color() == true, faceFlagColor, nil GlyphPath, and
	// succeed in ColorGlyphBitmap BEFORE any Rasterize/GlyphAt call.
	emoji := s.Layout(Params{Text: "😀", Style: Style{Size: 24}})
	if len(emoji.Lines) != 1 || len(emoji.Lines[0].Glyphs) == 0 || emoji.Lines[0].Glyphs[0].Font == nil {
		t.Skip("no emoji glyph shaped on host")
	}
	eg := emoji.Lines[0].Glyphs[0]
	ef := eg.Font
	// Check via Fontconfig whether the resolved emoji font is actually a color font on this host.
	isColorHost, knownHost := fcFontColor(ef.native)
	if !knownHost || !isColorHost {
		t.Skip("host resolved monochrome emoji font (no color emoji font installed)")
	}
	if !ef.Color() {
		t.Fatal("color emoji font reported Color() == false before first rasterization")
	}
	if faceFlagsOf(ef)&faceFlagColor == 0 {
		t.Fatal("faceFlagsOf(ef) missing faceFlagColor before first rasterization")
	}
	if segs := GlyphPath(ef, eg.ID); segs != nil {
		t.Fatalf("GlyphPath returned %d segs for color emoji font before rasterization, want nil", len(segs))
	}
	if _, _, _, _, _, ok := s.ColorGlyphBitmap(ef, eg.ID, 1); !ok {
		t.Fatal("ColorGlyphBitmap failed on color emoji font before first rasterization")
	}

	// Hybrid-font invariant: rasterizing a space / monochrome glyph from ef must
	// never revert ef.Color() back to false.
	s.mu.Lock()
	eng := s.engine().(*pangoEngine)
	_ = eng.glyph(ef, pangoGlyphEmpty, 1, 0, 0, true)
	s.mu.Unlock()
	if !ef.Color() {
		t.Fatal("ef.Color() reverted to false after monochrome/empty glyph")
	}
}

// TXTPLAT-11 / TXTPLAT-14: verify pangoEngine.positions returns (4, true) for
// antialiased non-color glyphs below 48px and (1, true) for aliased, full-hint,
// color, and >=48px glyphs; and verify setFontRendering clears e.fonts,
// e.inkCache, e.scaled, and e.scratchCr.
func TestPangoPositionsAndSetFontRenderingInvalidation(t *testing.T) {
	t.Parallel()
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	defer e.close()

	monoSmall := &Font{Size: 14, colorState: fontColorMono}
	monoLarge := &Font{Size: 48, colorState: fontColorMono}
	colorSmall := &Font{Size: 16, colorState: fontColorEmoji}

	e.setFontRendering(FontRendering{Antialias: AntialiasGray, Hinting: HintingSlight})
	if n, round := e.positions(monoSmall, 1, false); n != 4 || !round {
		t.Fatalf("positions(14px gray slight) = (%d, %v), want (4, true)", n, round)
	}
	if n, round := e.positions(monoSmall, 4, false); n != 1 || !round {
		t.Fatalf("positions(14px*4=56px) = (%d, %v), want (1, true)", n, round)
	}
	if n, round := e.positions(monoLarge, 1, false); n != 1 || !round {
		t.Fatalf("positions(48px) = (%d, %v), want (1, true)", n, round)
	}
	if n, round := e.positions(colorSmall, 1, false); n != 1 || !round {
		t.Fatalf("positions(color) = (%d, %v), want (1, true)", n, round)
	}

	e.setFontRendering(FontRendering{Antialias: AntialiasNone, Hinting: HintingSlight})
	if n, round := e.positions(monoSmall, 1, false); n != 1 || !round {
		t.Fatalf("positions(aliased) = (%d, %v), want (1, true)", n, round)
	}

	e.setFontRendering(FontRendering{Antialias: AntialiasGray, Hinting: HintingFull})
	if n, round := e.positions(monoSmall, 1, false); n != 1 || !round {
		t.Fatalf("positions(full hinting) = (%d, %v), want (1, true)", n, round)
	}
	e.setFontRendering(FontRendering{Antialias: AntialiasGray, Hinting: HintingSlight})
	if n, round := e.positions(&Font{Size: 0, colorState: fontColorMono}, 1, false); n != 1 || !round {
		t.Fatalf("positions(size=0) = (%d, %v), want (1, true)", n, round)
	}
	if n, round := e.positions(monoSmall, 0, false); n != 1 || !round {
		t.Fatalf("positions(scale=0) = (%d, %v), want (1, true)", n, round)
	}
	if n, round := e.positions(monoSmall, float32(math.NaN()), false); n != 1 || !round {
		t.Fatalf("positions(scale=NaN) = (%d, %v), want (1, true)", n, round)
	}

	// Populate e.fonts, e.scaled, e.inkCache, e.scratchCr, then verify setFontRendering clears them.
	lines := e.shape([]rune("Hello"), Style{Size: 16}, nil, 0, false, false)
	if len(lines) == 0 || len(lines[0].runs) == 0 || len(lines[0].runs[0].glyphs) == 0 {
		t.Fatal("missing shaped glyphs")
	}
	f := lines[0].runs[0].font
	gid := lines[0].runs[0].glyphs[0].ID
	_, _, _ = e.ink(f, gid)
	_ = e.glyph(f, gid, 1, 0, 0, false)
	if len(e.fonts) == 0 || len(e.scaled) == 0 {
		t.Fatalf("expected populated caches before setFontRendering: fonts=%d scaled=%d", len(e.fonts), len(e.scaled))
	}
	e.setFontRendering(FontRendering{Antialias: AntialiasGray, Hinting: HintingNone})
	if len(e.fonts) != 0 || len(e.scaled) != 0 || e.scratchCr != 0 {
		t.Fatalf("setFontRendering left stale caches: fonts=%d scaled=%d scratchCr=%#x", len(e.fonts), len(e.scaled), e.scratchCr)
	}
	for i, ce := range e.inkCache {
		if ce.font != 0 {
			t.Fatalf("setFontRendering left stale inkCache[%d]: %+v", i, ce)
		}
	}

	// Switching AntialiasNone -> AntialiasDefault on a caller-retained *Font must
	// not stay stuck aliased when Fontconfig permits antialiasing (TXTPLAT-11).
	e.setFontRendering(FontRendering{Antialias: AntialiasNone, Hinting: HintingSlight})
	aliasedLines := e.shape([]rune("Hello"), Style{Size: 16}, nil, 0, false, false)
	if len(aliasedLines) == 0 || len(aliasedLines[0].runs) == 0 {
		t.Fatal("missing aliased run")
	}
	fRetained := aliasedLines[0].runs[0].font
	e.setFontRendering(FontRendering{Antialias: AntialiasDefault, Hinting: HintingSlight})
	sf := e.scaledFont(fRetained, 1, false)
	if sf == 0 {
		t.Fatal("scaledFont returned 0 for retained font after AntialiasNone -> AntialiasDefault")
	}
	l := &pangoLib
	var pat uintptr
	if l.gObjectGetPointer != nil {
		l.gObjectGetPointer(fRetained.native, "pattern", &pat, 0)
	}
	fcAllowsAA := true
	if pat != 0 && l.fcPatternGetBool != nil {
		var aaVal int32
		if l.fcPatternGetBool(pat, "antialias", 0, &aaVal) == fcResultMatch && aaVal == 0 {
			fcAllowsAA = false
		}
	}
	if pat != 0 && l.fcPatternGetBool != nil && fcAllowsAA && l.cairoFontOptionsGetAntialias != nil {
		opts := l.cairoFontOptionsCreate()
		l.cairoScaledFontOptions(sf, opts)
		gotAA := l.cairoFontOptionsGetAntialias(opts)
		l.cairoFontOptionsDestroy(opts)
		if gotAA == cairoAntialiasNone {
			t.Fatalf("retained Font stayed stuck at cairoAntialiasNone after AntialiasNone -> AntialiasDefault")
		}
	}
}

var (
	cairoTestOptOnce      sync.Once
	cairoTestGetHintMets  func(options uintptr) int32
	cairoTestGetHintStyle func(options uintptr) int32
	cairoTestGetSubpixel  func(options uintptr) int32
)

func loadCairoTestOptionGetters() {
	cairoTestOptOnce.Do(func() {
		lib, err := purego.Dlopen("libcairo.so.2", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		bind := func(fn any, name string) {
			if p, err := purego.Dlsym(lib, name); err == nil && p != 0 {
				purego.RegisterFunc(fn, p)
			}
		}
		bind(&cairoTestGetHintMets, "cairo_font_options_get_hint_metrics")
		bind(&cairoTestGetHintStyle, "cairo_font_options_get_hint_style")
		bind(&cairoTestGetSubpixel, "cairo_font_options_get_subpixel_order")
	})
}

// TXTPLAT-11 / TXTPLAT-14: verify scaledFont applies exact Cairo font options
// (cairoHintMetricsOff, hint style, subpixel order, and antialias without
// subpixel fringes on !subpixel draws) and System placement switches cleanly
// between quarter-pixel phases and whole-pixel snapping across SetFontRendering.
func TestPangoScaledFontOptionsAndSubpixelPlacement(t *testing.T) {
	t.Parallel()
	e, err := newPango()
	if err != nil {
		t.Skip(err)
	}
	defer e.close()
	loadCairoTestOptionGetters()

	lines := e.shape([]rune("l"), Style{Size: 13}, nil, 0, false, false)
	if len(lines) == 0 || len(lines[0].runs) == 0 || lines[0].runs[0].font == nil {
		t.Fatal("missing shaped font")
	}
	fRetained := lines[0].runs[0].font

	l := &pangoLib
	var pat uintptr
	if l.gObjectGetPointer != nil {
		l.gObjectGetPointer(fRetained.native, "pattern", &pat, 0)
	}
	fcAllowsAA := true
	if pat != 0 && l.fcPatternGetBool != nil {
		var aaVal int32
		if l.fcPatternGetBool(pat, "antialias", 0, &aaVal) == fcResultMatch && aaVal == 0 {
			fcAllowsAA = false
		}
	}

	checkOpts := func(name string, r FontRendering, subpixel bool, wantHint, wantSub, wantAA int32) {
		t.Helper()
		e.setFontRendering(r)
		sf := e.scaledFont(fRetained, 2, subpixel)
		if sf == 0 {
			t.Fatalf("%s: scaledFont returned 0", name)
		}
		opts := l.cairoFontOptionsCreate()
		defer l.cairoFontOptionsDestroy(opts)
		l.cairoScaledFontOptions(sf, opts)
		if cairoTestGetHintMets != nil {
			if got := cairoTestGetHintMets(opts); got != cairoHintMetricsOff {
				t.Errorf("%s: hint_metrics = %d, want %d (cairoHintMetricsOff)", name, got, cairoHintMetricsOff)
			}
		}
		if cairoTestGetHintStyle != nil {
			if got := cairoTestGetHintStyle(opts); got != wantHint {
				t.Errorf("%s: hint_style = %d, want %d", name, got, wantHint)
			}
		}
		if cairoTestGetSubpixel != nil {
			if got := cairoTestGetSubpixel(opts); got != wantSub {
				t.Errorf("%s: subpixel_order = %d, want %d", name, got, wantSub)
			}
		}
		if l.cairoFontOptionsGetAntialias != nil {
			gotAA := l.cairoFontOptionsGetAntialias(opts)
			if !subpixel && gotAA == cairoAntialiasSubpixel {
				t.Errorf("%s: !subpixel scaledFont leaked cairoAntialiasSubpixel", name)
			}
			if fcAllowsAA && gotAA != wantAA {
				t.Errorf("%s: antialias = %d, want %d", name, gotAA, wantAA)
			}
			if !fcAllowsAA && gotAA != cairoAntialiasNone {
				t.Errorf("%s: fontconfig antialias=false overridden to %d", name, gotAA)
			}
		}
	}

	checkOpts("gray/slight/!subpixel", FontRendering{Antialias: AntialiasGray, Hinting: HintingSlight, Subpixels: SubpixelRGB}, false, cairoHintStyleSlight, 1, cairoAntialiasGray)
	checkOpts("subpixel/none/!subpixel", FontRendering{Antialias: AntialiasSubpixel, Hinting: HintingNone, Subpixels: SubpixelBGR}, false, cairoHintStyleNone, 2, cairoAntialiasGray)
	checkOpts("subpixel/none/subpixel", FontRendering{Antialias: AntialiasSubpixel, Hinting: HintingNone, Subpixels: SubpixelBGR}, true, cairoHintStyleNone, 2, cairoAntialiasSubpixel)
	checkOpts("none/full/!subpixel", FontRendering{Antialias: AntialiasNone, Hinting: HintingFull, Subpixels: SubpixelRGB}, false, cairoHintStyleFull, 1, cairoAntialiasNone)
	checkOpts("default/medium/!subpixel", FontRendering{Antialias: AntialiasDefault, Hinting: HintingMedium}, false, cairoHintStyleMedium, 0, cairoAntialiasGray)

	// End-to-end System quarter-pixel placement and SetFontRendering transitions.
	s := newSystem()
	defer s.closeEngine()
	layoutGlyph := func() (*Font, uint32) {
		t.Helper()
		lay := s.Layout(Params{Text: "l", Style: Style{Size: 13}})
		if len(lay.Lines) == 0 || len(lay.Lines[0].Glyphs) == 0 || lay.Lines[0].Glyphs[0].Font == nil {
			t.Fatal("missing shaped glyph")
		}
		g := lay.Lines[0].Glyphs[0]
		return g.Font, g.ID
	}
	f, gid := layoutGlyph()
	for _, tc := range []struct{ x, want float32 }{
		{10.0, 10.0},
		{10.12, 10.0},
		{10.13, 10.25},
		{10.37, 10.25},
		{10.38, 10.5},
		{10.62, 10.5},
		{10.63, 10.75},
		{10.87, 10.75},
		{10.88, 11.0},
	} {
		if got := s.Origin(f, 2, tc.x, false); got != tc.want {
			t.Errorf("default Origin(%v) = %v, want %v", tc.x, got, tc.want)
		}
	}

	// Switching to full hinting must immediately snap both retained and newly laid-out fonts.
	s.SetFontRendering(AntialiasGray, HintingFull, SubpixelDefault)
	if got := s.Origin(f, 2, 10.49, false); got != 10 {
		t.Errorf("retained full-hint Origin(10.49) = %v, want 10", got)
	}
	if got := s.Origin(f, 2, 10.5, false); got != 11 {
		t.Errorf("retained full-hint Origin(10.5) = %v, want 11", got)
	}
	f, gid = layoutGlyph()
	g0 := s.rasterGlyph(f, gid, 2, 10, 0, false)
	g49 := s.rasterGlyph(f, gid, 2, 10.49, 0, false)
	g50 := s.rasterGlyph(f, gid, 2, 10.5, 0, false)
	if !g0.OK || g0.X != g49.X || g0.Y != g49.Y || g0.Left != g49.Left {
		t.Errorf("full-hint 10 vs 10.49 differed: %+v vs %+v", g0, g49)
	}
	if g50.X != g0.X || g50.Y != g0.Y || g50.Left != g0.Left+1 {
		t.Errorf("full-hint 10.5 did not carry +1 from 10: %+v vs %+v", g50, g0)
	}

	// Aliased rendering also snaps to whole pixels.
	s.SetFontRendering(AntialiasNone, HintingSlight, SubpixelDefault)
	f, _ = layoutGlyph()
	if got := s.Origin(f, 2, 10.49, false); got != 10 {
		t.Errorf("aliased Origin(10.49) = %v, want 10", got)
	}
	if got := s.Origin(f, 2, 10.5, false); got != 11 {
		t.Errorf("aliased Origin(10.5) = %v, want 11", got)
	}

	// Restoring default/slight antialiasing restores quarter-pixel placement.
	s.SetFontRendering(AntialiasDefault, HintingSlight, SubpixelDefault)
	f, _ = layoutGlyph()
	if got := s.Origin(f, 2, 10.13, false); got != 10.25 {
		t.Errorf("restored Origin(10.13) = %v, want 10.25", got)
	}
	if got := s.Origin(f, 2, 10.49, false); got != 10.5 {
		t.Errorf("restored Origin(10.49) = %v, want 10.5", got)
	}
}

// The JP and SC faces of Noto Sans CJK share Latin glyphs. Only SC has
// a nonzero face index, so JP is a reference for intermediate weights.
func TestPangoVariableTTCFontWeights(t *testing.T) {
	const sc, jp = "Noto Sans CJK SC", "Noto Sans CJK JP"
	s := New()
	defer s.Close()
	s.SetUIFamily(sc)
	l := &pangoLib
	if pangoLoaded() != nil || l.fontGetHBFont == nil || l.hbFontGetDesignAxisCoords == nil || l.fcPatternGetString == nil {
		t.Skip("no Pango variable font support")
	}
	variableFile := func(family string) string {
		layout := s.Layout(Params{Text: "Stroke", Style: Style{Family: family, Size: 12, Weight: 400}})
		font := layout.Lines[0].Glyphs[0].Font.native
		var pat uintptr
		l.gObjectGetPointer(font, "pattern", &pat, 0)
		var file, name *byte
		_, single := singleAxisCoord(font)
		if !single || pat == 0 || l.fcPatternGetString(pat, "family", 0, &name) != fcResultMatch || cString(name) != family ||
			l.fcPatternGetString(pat, "file", 0, &file) != fcResultMatch {
			t.Skipf("needs variable %s", family)
		}
		return cString(file)
	}
	if variableFile(sc) != variableFile(jp) {
		t.Skip("needs both faces in one collection")
	}
	for _, p := range []Params{
		{Text: "Stroke", Style: Style{Size: 12, Weight: 600}},
		{Text: "AVATAR", Style: Style{Size: 12, Weight: 450, LetterSpacing: 0.5}},
		{Text: "office", Style: Style{Size: 12, Weight: 800, Features: "liga=0"}},
		{Text: "Stroke Collections Stroke", Style: Style{Size: 12, Weight: 600}, Width: 80},
		{Text: "Stroke", Style: Style{Size: 12, Weight: 400}, Spans: []Span{{End: 6, Weight: 600}}},
		{Text: "Stroke Stroke Stroke", Style: Style{Size: 12, Weight: 600}, Spans: []Span{{End: 6, Weight: 400}, {End: 13, Weight: 550}}},
	} {
		got := s.Layout(p)
		p.Style.Family = jp
		want := s.Layout(p)
		if !sameLayout(got, want) {
			t.Errorf("%q weight %d spans %+v: SC and JP placement differs (widths %g and %g)", p.Text, p.Style.Weight, p.Spans, got.Width, want.Width)
		}
		if p.Text == "Stroke" && layoutInk(t, s, got) != layoutInk(t, s, want) {
			t.Errorf("%q weight %d spans %+v: SC and JP raster coverage differs", p.Text, p.Style.Weight, p.Spans)
		}
	}
}
