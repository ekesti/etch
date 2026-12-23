package text

import (
	"fmt"
	"math"
	"testing"
)

func TestSimpleRunMeasureTrailingSpaceCJKJustifyAndChecked(t *testing.T) {
	t.Parallel()

	// 1. Deterministic platform-independent unit test of simpleRunFont.measureText
	// covering TXTCORE-06: trailing space after CJK/fallback glyph, Justify bailout,
	// f.checked warmup on wrapped-only fonts, disagreement detection, and shapeSimpleLine MaxLines.
	latinFont := &Font{Ascent: 11, Descent: 3}
	cjkFont := &Font{Ascent: 12, Descent: 3}
	glyphAdvance := func(r rune) (float32, *Font) {
		switch {
		case r == ' ':
			return 3.5, latinFont
		case isSimpleCJKRune(r):
			return 14.0, cjkFont
		default:
			return 8.0, latinFont
		}
	}
	var shapeCalls int
	stubShape := func(runes []rune, style Style, width float32) []shapedLine {
		shapeCalls++
		makeLine := func(start, end int) shapedLine {
			var runs []shapedRun
			x := float32(0)
			for i := start; i < end; i++ {
				adv, fnt := glyphAdvance(runes[i])
				g := Glyph{Font: fnt, ID: uint32(runes[i]), X: x, Advance: adv, Cluster: i}
				x += adv
				if len(runs) > 0 && runs[len(runs)-1].font == fnt {
					runs[len(runs)-1].end = i + 1
					runs[len(runs)-1].glyphs = append(runs[len(runs)-1].glyphs, g)
				} else {
					runs = append(runs, shapedRun{font: fnt, start: i, end: i + 1, glyphs: []Glyph{g}})
				}
			}
			return shapedLine{start: start, end: end, runs: runs}
		}
		if width <= 0 {
			return []shapedLine{makeLine(0, len(runes))}
		}
		// Simple space-delimited word wrapper matching measureText's ASCII wrapping.
		var lines []shapedLine
		lineStart := 0
		for lineStart < len(runes) {
			pen := float32(0)
			lastBreak := -1
			i := lineStart
			for i < len(runes) {
				adv, _ := glyphAdvance(runes[i])
				if runes[i] == ' ' {
					lastBreak = i + 1
				}
				if pen+adv > width+1e-3 && runes[i] != ' ' {
					break
				}
				pen += adv
				i++
			}
			if i == len(runes) {
				lines = append(lines, makeLine(lineStart, len(runes)))
				break
			}
			if lastBreak > lineStart {
				lines = append(lines, makeLine(lineStart, lastBreak))
				lineStart = lastBreak
			} else {
				lines = append(lines, makeLine(lineStart, max(i, lineStart+1)))
				lineStart = max(i, lineStart+1)
			}
		}
		return lines
	}

	style := Style{Size: 14}
	m := lineMetrics{ascent: 11, descent: 3, lineHeight: 16}

	// Verify canFastMeasureParams rejects Justify.
	if canFastMeasureParams(Params{Text: "hello world", Width: 100, Justify: true, Style: style}, style) {
		t.Fatal("canFastMeasureParams must reject Justify=true")
	}

	// Verify wrapped-only font warms up f.checked to simpleCheckedFirst and then skips shaper calls.
	var wrappedFont simpleRunFont
	for i := range simpleCheckedFirst {
		p := Params{
			Text:  fmt.Sprintf("alpha beta gamma delta %02d", i),
			Style: style,
			Width: 90,
		}
		_, _, _, _, _ = wrappedFont.measureText(p, style, m, stubShape)
	}
	if wrappedFont.disagreed {
		t.Fatal("wrapped-only warmup unexpectedly disagreed")
	}
	if wrappedFont.checked < simpleCheckedFirst {
		t.Fatalf("wrapped-only font stuck at checked=%d, want >= %d", wrappedFont.checked, simpleCheckedFirst)
	}
	// Warm measurement on trailing-space CJK (unwrapped & wrapped) must use prevG.advance (14), not curG.advance (3.5).
	w, _, _, single, ok := wrappedFont.measureText(Params{Text: "中 ", Style: style, NoWrap: true}, style, m, stubShape)
	if !ok || !single || math.Abs(float64(w-14.0)) > 1e-3 {
		t.Fatalf(`measureText("中 ", NoWrap) = (w=%.3f, single=%v, ok=%v), want (14.0, true, true)`, w, single, ok)
	}
	w2, _, _, single2, ok2 := wrappedFont.measureText(Params{Text: "a中  ", Style: style, NoWrap: true}, style, m, stubShape)
	if !ok2 || !single2 || math.Abs(float64(w2-22.0)) > 1e-3 {
		t.Fatalf(`measureText("a中  ", NoWrap) = (w=%.3f, single=%v, ok=%v), want (22.0, true, true)`, w2, single2, ok2)
	}
	// After warmup, distinct wrapped ASCII lines must hit fast path with 0 shaper calls.
	callsBefore := shapeCalls
	w3, _, _, single3, ok3 := wrappedFont.measureText(Params{Text: "alpha beta gamma delta", Style: style, Width: 90}, style, m, stubShape)
	if !ok3 || single3 || w3 <= 0 {
		t.Fatalf("warm wrapped measureText failed: w=%v single=%v ok=%v", w3, single3, ok3)
	}
	if shapeCalls != callsBefore {
		t.Fatalf("warm wrapped measureText called shaper %d times, want 0", shapeCalls-callsBefore)
	}

	// Verify shapeSimpleLine rejects overflowing NoWrap + MaxLines > 0 even without Ellipsis.
	var dst [16]Glyph
	if _, _, _, _, ok := wrappedFont.shapeSimpleLine(Params{
		Text:     "alpha",
		Style:    style,
		Width:    20,
		NoWrap:   true,
		MaxLines: 1,
	}, m, dst[:]); ok {
		t.Fatal("shapeSimpleLine must reject overflowing NoWrap + MaxLines>0")
	}

	// Verify cold measureText catches advance mismatch and permanently disables fast path.
	var badFont simpleRunFont
	// Pre-populate a corrupted glyph advance for 'a' (99 vs stub 8).
	badFont.ascii['a'-simpleASCIIStart] = simpleGlyph{font: latinFont, id: 'a', advance: 99, known: true, usable: true}
	if _, _, _, _, ok := badFont.measureText(Params{Text: "a", Style: style, NoWrap: true}, style, m, stubShape); ok {
		t.Fatal("expected corrupted cold measureText to fail verification")
	}
	if !badFont.disagreed {
		t.Fatal("expected badFont.disagreed = true after verification mismatch")
	}

	// 2. End-to-end System.Measure parity against System.Layout for CJK trailing spaces & Justify.
	sys := newSystem()
	defer sys.closeEngine()
	ref := newSystem()
	defer ref.closeEngine()

	parityCases := []Params{
		{Text: "中 ", Style: Style{Size: 14}, NoWrap: true},
		{Text: "你好世界 ", Style: Style{Size: 14}, NoWrap: true},
		{Text: "Order 中文  ", Style: Style{Size: 14}, NoWrap: true},
		{Text: "中 ", Style: Style{Size: 14}, Width: 200},
		{Text: "Hello world justification parity test across multiple wrapped lines.", Style: Style{Size: 14}, Width: 140, Justify: true},
	}
	for _, p := range parityCases {
		// Run enough times to exercise both cold and warmed states.
		for range simpleCheckedFirst + 2 {
			gw, gh, gbase, gsingle := sys.Measure(p)
			want := ref.Layout(p)
			var wbase float32
			if len(want.Lines) > 0 {
				wbase = want.Lines[0].Baseline
			}
			wsingle := len(want.Lines) <= 1
			if math.Abs(float64(gw-want.Width)) > 1e-2 ||
				math.Abs(float64(gh-want.Height)) > 1e-2 ||
				math.Abs(float64(gbase-wbase)) > 1e-2 ||
				gsingle != wsingle {
				t.Fatalf("Measure(%+v) = (%.3f, %.3f, %.3f, %v), want (%.3f, %.3f, %.3f, %v)",
					p, gw, gh, gbase, gsingle, want.Width, want.Height, wbase, wsingle)
			}
		}
	}
}
