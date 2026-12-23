package text

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"unsafe"
)

func assertLayoutBitExact(t *testing.T, name string, got, want *Layout) {
	t.Helper()
	if string(got.Runes) != string(want.Runes) {
		t.Fatalf("%s: Runes mismatch len=%d vs %d", name, len(got.Runes), len(want.Runes))
	}
	if len(got.Lines) != len(want.Lines) {
		t.Fatalf("%s: line count=%d, want=%d", name, len(got.Lines), len(want.Lines))
	}
	if math.Abs(float64(got.Width-want.Width)) > 1e-3 {
		t.Fatalf("%s: layout Width=%.5f, want=%.5f", name, got.Width, want.Width)
	}
	if math.Abs(float64(got.Height-want.Height)) > 1e-2 {
		t.Fatalf("%s: layout Height=%.5f, want=%.5f", name, got.Height, want.Height)
	}
	for i := range want.Lines {
		gl, wl := &got.Lines[i], &want.Lines[i]
		if gl.Start != wl.Start || gl.End != wl.End || gl.RTL != wl.RTL {
			t.Fatalf("%s line %d bounds=(%d..%d, rtl=%v), want=(%d..%d, rtl=%v)",
				name, i, gl.Start, gl.End, gl.RTL, wl.Start, wl.End, wl.RTL)
		}
		if math.Abs(float64(gl.X-wl.X)) > 1e-3 ||
			math.Abs(float64(gl.Y-wl.Y)) > 1e-3 ||
			math.Abs(float64(gl.Width-wl.Width)) > 1e-3 ||
			math.Abs(float64(gl.Height-wl.Height)) > 1e-3 ||
			math.Abs(float64(gl.Baseline-wl.Baseline)) > 1e-3 {
			t.Fatalf("%s line %d geom=(%.4f,%.4f,%.4f,%.4f,base=%.4f), want=(%.4f,%.4f,%.4f,%.4f,base=%.4f)",
				name, i, gl.X, gl.Y, gl.Width, gl.Height, gl.Baseline, wl.X, wl.Y, wl.Width, wl.Height, wl.Baseline)
		}
		if len(gl.Glyphs) != len(wl.Glyphs) {
			t.Fatalf("%s line %d glyphs=%d, want=%d", name, i, len(gl.Glyphs), len(wl.Glyphs))
		}
		for gi := range wl.Glyphs {
			gg, wg := &gl.Glyphs[gi], &wl.Glyphs[gi]
			gc, wc := gl.GlyphCluster(*gg), wl.GlyphCluster(*wg)
			gy, wy := gl.GlyphY(*gg), wl.GlyphY(*wg)
			if gg.ID != wg.ID || gc != wc || gg.Runes != wg.Runes || gg.RTL != wg.RTL || gg.Object != wg.Object {
				t.Fatalf("%s line %d glyph %d meta=(%d,%d,%d,%v), want=(%d,%d,%d,%v)",
					name, i, gi, gg.ID, gc, gg.Runes, gg.RTL, wg.ID, wc, wg.Runes, wg.RTL)
			}
			if math.Abs(float64(gg.X-wg.X)) > 1e-3 ||
				math.Abs(float64(gy-wy)) > 1e-3 ||
				math.Abs(float64(gg.Advance-wg.Advance)) > 1e-3 {
				t.Fatalf("%s line %d glyph %d pos=(%.4f,%.4f,adv=%.4f), want=(%.4f,%.4f,adv=%.4f)",
					name, i, gi, gg.X, gy, gg.Advance, wg.X, wy, wg.Advance)
			}
		}
	}
}

func TestLayoutFromMultiParagraphIncrementalParity(t *testing.T) {
	t.Parallel()
	sys := newSystem()

	var doc strings.Builder
	for i := range 16 {
		if i%5 == 3 {
			doc.WriteString("\n") // empty paragraph
			continue
		}
		fmt.Fprintf(&doc, "Paragraph %02d: Mixed ASCII and 中文排版 incremental check line %d.\n", i, i)
	}
	doc.WriteString("Final paragraph without trailing newline")
	baseText := doc.String()

	configs := []struct {
		name  string
		width float32
		align Align
		just  bool
		ind   float32
	}{
		{"start_wrap", 320, Start, false, 0},
		{"center_wrap", 320, Center, false, 0},
		{"end_wrap", 320, End, false, 0},
		{"justify_wrap", 300, Start, true, 0},
		{"indent_wrap", 320, Start, false, 18},
		{"nowrap_left", 0, Left, false, 0},
	}

	for _, cfg := range configs {
		t.Run(cfg.name, func(t *testing.T) {
			p0 := Params{
				Text:    baseText,
				Style:   Style{Size: 14, LineHeight: 1.4},
				Width:   cfg.width,
				Align:   cfg.align,
				Justify: cfg.just,
				Indent:  cfg.ind,
			}
			prev := sys.LayoutFrom(nil, p0)

			edits := []struct {
				name string
				fn   func(string) string
			}{
				{"insert_mid_wrap", func(s string) string {
					return strings.Replace(s, "Paragraph 07:", "Paragraph 07: [INSERTED 汉字 wrapping text here]", 1)
				}},
				{"delete_mid", func(s string) string {
					return strings.Replace(s, " [INSERTED 汉字 wrapping text here]", "", 1)
				}},
				{"split_newline", func(s string) string {
					return strings.Replace(s, "Paragraph 04: ", "Paragraph 04:\nNew split ", 1)
				}},
				{"merge_newline", func(s string) string {
					return strings.Replace(s, "Paragraph 04:\nNew split ", "Paragraph 04: ", 1)
				}},
				{"edit_empty_para", func(s string) string {
					return strings.Replace(s, "\n\n", "\nFilled empty line\n", 1)
				}},
				{"edit_first_para", func(s string) string {
					return "Edited " + s
				}},
				{"edit_last_para", func(s string) string {
					return s + " + tail edit"
				}},
				{"add_trailing_nl", func(s string) string {
					return s + "\n"
				}},
			}

			for _, ed := range edits {
				nextP := p0
				nextP.Text = ed.fn(prev.Params.Text)
				got := sys.LayoutFrom(prev, nextP)
				want := sys.Shape(nextP)
				assertLayoutBitExact(t, ed.name, got, want)
				prev = got
			}
		})
	}

	// Styled Spans + CRLF incremental parity.
	crlfBase := "Alpha paragraph\r\nBeta bold word here\r\nGamma final paragraph"
	spansBase := []Span{
		{End: 22},
		{End: 26, Weight: 700},
		{End: len([]rune(crlfBase))},
	}
	spPrev := sys.LayoutFrom(nil, Params{
		Text:  crlfBase,
		Spans: spansBase,
		Style: Style{Size: 15, LineHeight: 1.45},
		Width: 260,
	})
	editedCRLF := "Alpha paragraph\r\nBeta bold 汉字 expanded word here\r\nGamma final paragraph"
	editedSpans := []Span{
		{End: 22},
		{End: 26, Weight: 700},
		{End: len([]rune(editedCRLF))},
	}
	spNext := Params{
		Text:  editedCRLF,
		Spans: editedSpans,
		Style: Style{Size: 15, LineHeight: 1.45},
		Width: 260,
	}
	assertLayoutBitExact(t, "spans_crlf", sys.LayoutFrom(spPrev, spNext), sys.Shape(spNext))
}

func TestLayoutIncrementalZeroCopySuffixAndQueries(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	base := "First paragraph\nMiddle paragraph before edit\nSuffix paragraph one with 汉字 and Latin\nSuffix paragraph two final line"
	p0 := Params{
		Text:  base,
		Style: Style{Size: 15, LineHeight: 1.4},
		Width: 320,
	}
	prev := sys.LayoutFrom(nil, p0)

	// Edit middle paragraph to change both vertical offset (wraps onto 2 lines -> dy != 0)
	// and suffix rune offsets (dRunes != 0).
	edited := strings.Replace(base, "Middle paragraph before edit", "Middle paragraph expanded enough to wrap onto a second line for dy shift", 1)
	p1 := p0
	p1.Text = edited
	got := sys.LayoutFrom(prev, p1)
	freshSys := newSystem()
	want := freshSys.Shape(p1)
	assertLayoutBitExact(t, "zero_copy_suffix", got, want)

	// Locate first suffix line in prev and got and verify Glyph slices share backing array.
	oldSuffixIdx := len(prev.Lines) - 1
	newSuffixIdx := len(got.Lines) - 1
	gl, pl := &got.Lines[newSuffixIdx], &prev.Lines[oldSuffixIdx]
	if len(gl.Glyphs) == 0 || &gl.Glyphs[0] != &pl.Glyphs[0] {
		t.Fatalf("expected zero-copy suffix Glyph slice sharing, got %p vs prev %p", gl.Glyphs, pl.Glyphs)
	}
	if gl.GlyphYOffset == 0 || gl.GlyphClusterOffset == 0 {
		t.Fatalf("expected non-zero suffix offsets, got YOff=%v ClusterOff=%d", gl.GlyphYOffset, gl.GlyphClusterOffset)
	}

	// Verify Caret, PositionAt, and Selection match fresh Layout on shifted suffix line.
	selStart := gl.Start + 2
	selEnd := gl.End - 1
	cxGot, cyGot, chGot := got.Caret(selStart)
	cxWant, cyWant, chWant := want.Caret(selStart)
	if math.Abs(float64(cxGot-cxWant)) > 1e-3 || math.Abs(float64(cyGot-cyWant)) > 1e-3 || math.Abs(float64(chGot-chWant)) > 1e-3 {
		t.Fatalf("Caret mismatch on shifted suffix: got=(%.3f,%.3f,%.3f) want=(%.3f,%.3f,%.3f)",
			cxGot, cyGot, chGot, cxWant, cyWant, chWant)
	}
	if pGot, pWant := got.PositionAt(cxGot, cyGot+chGot*0.5), want.PositionAt(cxWant, cyWant+chWant*0.5); pGot != pWant {
		t.Fatalf("PositionAt mismatch on shifted suffix: got=%+v want=%+v", pGot, pWant)
	}
	if sGot, sWant := got.Selection(selStart, selEnd), want.Selection(selStart, selEnd); !reflect.DeepEqual(sGot, sWant) {
		t.Fatalf("Selection mismatch on shifted suffix: got=%+v want=%+v", sGot, sWant)
	}
}

func TestPackedTextStructSizes(t *testing.T) {
	t.Parallel()
	if sz := unsafe.Sizeof(Glyph{}); sz > 48 {
		t.Fatalf("Glyph size=%d, want <= 48", sz)
	}
	if sz := unsafe.Sizeof(Line{}); sz > 96 {
		t.Fatalf("Line size=%d, want <= 96", sz)
	}
}

func TestLayoutFromLargeDocBypassCache(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	var sb strings.Builder
	for i := range 320 {
		fmt.Fprintf(&sb, "Paragraph %03d: Incremental text editing over large buffers must skip map hash churn.\n", i)
	}
	base := sb.String()
	if len(base) <= largeIncrementalBypassBytes {
		t.Fatalf("test setup too short: len=%d", len(base))
	}
	p0 := Params{Text: base, Width: 520, Style: Style{Size: 13}}
	l0 := sys.LayoutFrom(nil, p0)
	if !l0.inCache || sys.layoutBytes == 0 {
		t.Fatalf("expected initial LayoutFrom(nil) to cache large doc (inCache=%v layoutBytes=%d)", l0.inCache, sys.layoutBytes)
	}
	made0 := sys.LayoutsMade()
	if same := sys.LayoutFrom(l0, p0); same != l0 || sys.LayoutsMade() != made0 {
		t.Fatalf("expected unchanged Params fast return to preserve pointer & zero LayoutsMade")
	}

	edited1 := strings.Replace(base, "Paragraph 010:", "Paragraph 010 edited:", 1)
	p1 := Params{Text: edited1, Width: 520, Style: Style{Size: 13}}
	l1 := sys.LayoutFrom(l0, p1)
	if l1.inCache || sys.layoutBytes != 0 || len(sys.layouts) != 0 {
		t.Fatalf("expected large incremental edit to evict l0 and bypass s.layouts: inCache=%v layoutBytes=%d len=%d",
			l1.inCache, sys.layoutBytes, len(sys.layouts))
	}
	assertLayoutBitExact(t, "large_doc_edit1", l1, sys.Shape(p1))

	edited2 := strings.Replace(edited1, "Paragraph 020:", "Paragraph 020 edited again:", 1)
	p2 := Params{Text: edited2, Width: 520, Style: Style{Size: 13}}
	l2 := sys.LayoutFrom(l1, p2)
	if l2.inCache || sys.layoutBytes != 0 || len(sys.layouts) != 0 {
		t.Fatalf("expected subsequent large incremental edit to keep s.layouts empty: inCache=%v layoutBytes=%d len=%d",
			l2.inCache, sys.layoutBytes, len(sys.layouts))
	}
	assertLayoutBitExact(t, "large_doc_edit2", l2, sys.Shape(p2))
}

// TXTCORE-12: verify padded span split/merge invalidation in incremental layout,
// indented+justified width accounting, and NaN float sanitization in LayoutFrom / PreLayoutBatch.
func TestIncrementalPaddedSpansIndentJustifyAndNaNParams(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	// 1. Splitting one padded span into two adjacent identical padded spans must invalidate the affected paragraph.
	txt := "Line one\nHelloWorld\nLine three"
	pMerged := Params{
		Text:  txt,
		Style: Style{Size: 14},
		Width: 300,
		Spans: []Span{
			{End: 9},
			{End: 19, PaddingX: 6},
			{End: len(txt)},
		},
	}
	pSplit := Params{
		Text:  txt,
		Style: Style{Size: 14},
		Width: 300,
		Spans: []Span{
			{End: 9},
			{End: 14, PaddingX: 6},
			{End: 19, PaddingX: 6},
			{End: len(txt)},
		},
	}
	lMerged := sys.LayoutFrom(nil, pMerged)
	lSplit := sys.LayoutFrom(lMerged, pSplit)
	wantSplit := sys.Shape(pSplit)
	assertLayoutBitExact(t, "padded_span_split", lSplit, wantSplit)
	if lSplit.Lines[1].Width <= lMerged.Lines[1].Width+10 {
		t.Fatalf("split padded span did not add extra pad edges: merged=%v split=%v", lMerged.Lines[1].Width, lSplit.Lines[1].Width)
	}

	// 2. Incremental edit on paragraph 0 with Indent > 0 and Justify: true must include indent in l.Width.
	pJust0 := Params{
		Text:    "alpha beta gamma delta epsilon zeta eta theta iota\nsecond paragraph",
		Style:   Style{Size: 14},
		Width:   180,
		Indent:  24,
		Justify: true,
	}
	pJust1 := pJust0
	pJust1.Text = "alpha beta gamma delta epsilon zeta eta theta kappa\nsecond paragraph"
	lj0 := sys.LayoutFrom(nil, pJust0)
	lj1 := sys.LayoutFrom(lj0, pJust1)
	wantJ1 := sys.Shape(pJust1)
	assertLayoutBitExact(t, "indent_justify_incremental", lj1, wantJ1)

	// 3. NaN float parameters must be sanitized so s.layouts never accumulates undeletable entries.
	nanSys := newSystem()
	nanSys.eng = &stubEngine{}
	nan := float32(math.NaN())
	for i := range 20 {
		l := nanSys.Layout(Params{
			Text:   fmt.Sprintf("nan-%d", i),
			Width:  nan,
			Indent: nan,
			Style:  Style{Size: nan, LineHeight: nan, LetterSpacing: nan, TabSize: nan},
			Spans:  []Span{{End: 3, Size: nan, PaddingX: nan, BaselineShift: nan}},
		})
		if l == nil || math.IsNaN(float64(l.Width)) || math.IsNaN(float64(l.Height)) {
			t.Fatalf("NaN layout produced invalid dimensions: %+v", l)
		}
	}
	nanSys.clearLayouts()
	if len(nanSys.layouts) != 0 || nanSys.layoutBytes != 0 {
		t.Fatalf("NaN params left undeletable entries in s.layouts: len=%d bytes=%d", len(nanSys.layouts), nanSys.layoutBytes)
	}
	// Evicting via removeLayout must actually reduce len(s.layouts).
	nanP := Params{Text: "evict-me", Width: nan, Style: Style{Size: nan}}
	_ = nanSys.Layout(nanP)
	if len(nanSys.layouts) != 1 {
		t.Fatalf("expected 1 cached entry, got %d", len(nanSys.layouts))
	}
	nanSys.removeLayout(nanSys.oldest)
	if len(nanSys.layouts) != 0 {
		t.Fatalf("removeLayout failed to delete sanitized NaN entry: len=%d", len(nanSys.layouts))
	}

	// 4. hashParams must distinguish all Params/Style fields and canonicalize -0.0 to +0.0 (TXTCORE-17).
	negZero := float32(math.Copysign(0, -1))
	base := Params{Text: "hash-check", Width: 0, Indent: 0, Style: Style{Size: 14, LineHeight: 0, LetterSpacing: 0, TabSize: 0}}
	negP := Params{Text: "hash-check", Width: negZero, Indent: negZero, Style: Style{Size: 14, LineHeight: negZero, LetterSpacing: negZero, TabSize: negZero}}
	if hashParams(base) != hashParams(negP) {
		t.Fatal("hashParams disagreed between +0.0 and -0.0")
	}
	hBase := hashParams(base)
	variants := []Params{
		func() Params { p := base; p.Style.Italic = true; return p }(),
		func() Params { p := base; p.MaxLines = 2; return p }(),
		func() Params { p := base; p.RTL = true; return p }(),
		func() Params { p := base; p.NoWrap = true; return p }(),
		func() Params { p := base; p.Ellipsis = "..."; return p }(),
		func() Params { p := base; p.Indent = 10; return p }(),
		func() Params { p := base; p.Justify = true; return p }(),
		func() Params { p := base; p.Style.LetterSpacing = 1; return p }(),
		func() Params { p := base; p.Style.Features = "tnum"; return p }(),
		func() Params { p := base; p.Style.Lang = "ja"; return p }(),
		func() Params { p := base; p.Style.TabSize = 4; return p }(),
	}
	for i, vp := range variants {
		if hashParams(vp) == hBase {
			t.Errorf("hashParams variant %d collided with base hash", i)
		}
	}

	// 5. decoratedLocal must bound l.decoCache size to maxLayoutDecoCache (TXTCORE-17).
	ld := sys.Layout(Params{Text: "Decoration cache cap", Style: Style{Size: 14}})
	for i := range maxLayoutDecoCache + 32 {
		_ = sys.decoratedLocal(ld, 0, 0, len(ld.Lines[0].Glyphs), float32(1)+float32(i)*0.01, Underline, LineStyle{})
	}
	mu := ld.lazyLocker()
	mu.Lock()
	decoLen := len(ld.decoCache)
	mu.Unlock()
	if decoLen > maxLayoutDecoCache {
		t.Fatalf("l.decoCache grew past cap: got %d, want <= %d", decoLen, maxLayoutDecoCache)
	}
}
