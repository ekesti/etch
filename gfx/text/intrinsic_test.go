package text_test

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/text"
)

func TestIntrinsicWidths(t *testing.T) {
	t.Parallel()
	sys := text.New()
	defer sys.Close()

	// Empty text returns 0, 0.
	if minW, maxW := sys.IntrinsicWidths(text.Params{Style: text.Style{Size: 14}}); minW != 0 || maxW != 0 {
		t.Fatalf("empty IntrinsicWidths = (%v, %v), want (0, 0)", minW, maxW)
	}

	// Single word has minW == maxW.
	pSingle := text.Params{Text: "Architecture", Style: text.Style{Size: 16}}
	minS, maxS := sys.IntrinsicWidths(pSingle)
	if minS <= 0 || minS != maxS {
		t.Fatalf("single word IntrinsicWidths = (%v, %v), want minW == maxW > 0", minS, maxS)
	}

	// Multi-word sentence has minW matching longest word (< maxW) and shapes only once.
	beforeMade := sys.LayoutsMade()
	pMulti := text.Params{Text: "hi extraordinary ok", Style: text.Style{Size: 16}}
	minM, maxM := sys.IntrinsicWidths(pMulti)
	afterMade := sys.LayoutsMade()
	if minM <= 0 || !(minM < maxM) {
		t.Fatalf("multi-word IntrinsicWidths = (%v, %v), want 0 < minW < maxW", minM, maxM)
	}
	longWord := sys.Layout(text.Params{Text: "extraordinary", Style: text.Style{Size: 16}})
	if diff := minM - longWord.Width; diff < -1.5 || diff > 1.5 {
		t.Fatalf("minW = %v, want ~longest word width %v", minM, longWord.Width)
	}
	if afterMade-beforeMade != 1 {
		t.Fatalf("IntrinsicWidths shaped %d layouts, want 1", afterMade-beforeMade)
	}

	// Subsequent wide Layout call hits the cached unwrapped entry (no extra shaping beyond realign/wrap).
	wide := sys.Layout(text.Params{Text: "hi extraordinary ok", Style: text.Style{Size: 16}, Width: maxM + 20})
	if wide.Width > maxM+0.5 || wide.Width < maxM-0.5 {
		t.Fatalf("wide Layout.Width = %v, want ~%v", wide.Width, maxM)
	}

	// Multi-line text with newlines measures across all lines.
	minPara, maxPara := sys.IntrinsicWidths(text.Params{Text: "short\nsupercalifragilistic", Style: text.Style{Size: 14}})
	if minPara <= 0 || minPara != maxPara {
		t.Fatalf("two-line single-word paragraphs: got (%v, %v), want minW == maxW > 0", minPara, maxPara)
	}

	// NoWrap forces minW == maxW.
	minNW, maxNW := sys.IntrinsicWidths(text.Params{Text: "one two three four", Style: text.Style{Size: 14}, NoWrap: true})
	if minNW <= 0 || minNW != maxNW {
		t.Fatalf("NoWrap IntrinsicWidths = (%v, %v), want minW == maxW > 0", minNW, maxNW)
	}

	// Indent on first line contributes to minW / maxW on single-word line 0.
	pInd := text.Params{Text: "abc", Style: text.Style{Size: 14}, Indent: 24}
	minNoInd, _ := sys.IntrinsicWidths(text.Params{Text: "abc", Style: text.Style{Size: 14}})
	minInd, maxInd := sys.IntrinsicWidths(pInd)
	if minInd < minNoInd+20 || maxInd < minNoInd+20 {
		t.Fatalf("Indent IntrinsicWidths = (%v, %v), expected >= %v+20", minInd, maxInd, minNoInd)
	}

	// CJK stands alone: minW is ~single character width, strictly less than multi-char maxW.
	minCJK, maxCJK := sys.IntrinsicWidths(text.Params{Text: "日本語レイアウトテスト", Style: text.Style{Size: 16}})
	if minCJK <= 0 || !(minCJK*3 < maxCJK) {
		t.Fatalf("CJK IntrinsicWidths = (%v, %v), expected minW << maxW", minCJK, maxCJK)
	}

	// RTL text does not panic and yields finite positive bounds.
	minRTL, maxRTL := sys.IntrinsicWidths(text.Params{Text: "مرحبا بالعالم", Style: text.Style{Size: 16}, RTL: true})
	if minRTL <= 0 || !(minRTL < maxRTL) {
		t.Fatalf("RTL IntrinsicWidths = (%v, %v), want 0 < minW < maxW", minRTL, maxRTL)
	}

	// TXTCORE-14: Non-breaking spaces (NBSP, NNBSP, Figure Space) must not break minW.
	for _, tc := range []struct {
		name string
		txt  string
	}{
		{"NBSP", "100\u00A0km"},
		{"NNBSP", "100\u202Fkm"},
		{"FigureSpace", "100\u2007km"},
	} {
		minNB, maxNB := sys.IntrinsicWidths(text.Params{Text: tc.txt, Style: text.Style{Size: 16}})
		if minNB <= 0 || minNB < maxNB-0.5 {
			t.Errorf("%s IntrinsicWidths(%q) = (%v, %v), want minW == maxW (unbreakable)", tc.name, tc.txt, minNB, maxNB)
		}
	}

	// TXTCORE-14: Padded spans must include PaddingX and PaddingStart in minW.
	pPlainChip := text.Params{Text: "Tag", Style: text.Style{Size: 14}}
	_, chipTextW := sys.IntrinsicWidths(pPlainChip)
	minChip, maxChip := sys.IntrinsicWidths(text.Params{
		Text:  "Tag",
		Style: text.Style{Size: 14},
		Spans: []text.Span{{End: 3, PaddingX: 8, PaddingStart: 4}},
	})
	if minChip < chipTextW+19 || maxChip < chipTextW+19 {
		t.Errorf("padded chip IntrinsicWidths = (%v, %v), want >= %v+20", minChip, maxChip, chipTextW)
	}

	// TXTCORE-14: RTL Indent on line 0 must attach to the logical first word, not the visually leftmost word.
	rtlShort := "ش"
	rtlLong := "بالعالمالعربي"
	_, shortW := sys.IntrinsicWidths(text.Params{Text: rtlShort, Style: text.Style{Size: 16}, RTL: true})
	_, longW := sys.IntrinsicWidths(text.Params{Text: rtlLong, Style: text.Style{Size: 16}, RTL: true})
	const ind = float32(30)
	if shortW+ind < longW {
		minRTLInd, _ := sys.IntrinsicWidths(text.Params{
			Text:   rtlShort + " " + rtlLong,
			Style:  text.Style{Size: 16},
			RTL:    true,
			Indent: ind,
		})
		// Since rtlShort+indent < longW, minW should stay ~longW, NOT longW+indent!
		if minRTLInd > longW+5 {
			t.Errorf("RTL Indent attached to visually leftmost word: minW=%v, longW=%v (indent=%v)", minRTLInd, longW, ind)
		}
	}

	// TXTCORE-12 / TXTCORE-14: A span with NaN PaddingX/PaddingStart alongside a
	// padded span must never poison wordW to NaN and under-report minW.
	nan := float32(math.NaN())
	_, longWordW := sys.IntrinsicWidths(text.Params{Text: "extraordinary", Style: text.Style{Size: 16}})
	minNaNPad, maxNaNPad := sys.IntrinsicWidths(text.Params{
		Text:  "hi extraordinary",
		Style: text.Style{Size: 16},
		Spans: []text.Span{
			{End: 2, PaddingX: 4},
			{End: 3},
			{End: 16, PaddingX: nan, PaddingStart: nan},
		},
	})
	if math.IsNaN(float64(minNaNPad)) || math.IsNaN(float64(maxNaNPad)) || minNaNPad < longWordW-0.5 {
		t.Errorf("NaN span padding poisoned IntrinsicWidths: got (%v, %v), want minW >= %v", minNaNPad, maxNaNPad, longWordW)
	}
}

func BenchmarkIntrinsicWidthsCached(b *testing.B) {
	sys := text.New()
	defer sys.Close()

	p := text.Params{Text: "Column Header Value Example", Style: text.Style{Size: 13}}
	_, _ = sys.IntrinsicWidths(p)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = sys.IntrinsicWidths(p)
	}
}
