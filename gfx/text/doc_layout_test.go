package text

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSourceEditsASCIIAndUTF16Coalescing(t *testing.T) {
	t.Parallel()
	initial := "hello world\n你好世界\nemoji 😀🎉 test\nlast line"
	src := NewSource(initial)
	if src.ParagraphCount() != 4 {
		t.Fatalf("ParagraphCount = %d, want 4", src.ParagraphCount())
	}
	if src.String() != initial {
		t.Fatalf("String() mismatch: %q vs %q", src.String(), initial)
	}
	if _, _, _, ok := src.ConsumeDirtyRange(); ok {
		t.Fatal("expected no dirty range initially")
	}

	// Check UTF-16 lengths and ranges for emoji surrogate pairs.
	// "emoji 😀🎉 test": "emoji " (6) + 😀 (2) + 🎉 (2) + " test" (5) = 15 UTF-16 units.
	uStart, uEnd := src.ParagraphUTF16Range(2)
	if uEnd-uStart != 15 {
		t.Fatalf("para 2 utf16 len = %d, want 15", uEnd-uStart)
	}
	bStart, bEnd := src.ParagraphByteRange(2)
	if bEnd-bStart != len("emoji 😀🎉 test") {
		t.Fatalf("para 2 byte len = %d, want %d", bEnd-bStart, len("emoji 😀🎉 test"))
	}

	// UTF-16 edit: replace 🎉 (at para2 local UTF-16 offset 8, 2 units) with "🚀✨".
	src.EditUTF16(uStart+8, 2, "🚀✨")
	want := "hello world\n你好世界\nemoji 😀🚀✨ test\nlast line"
	if src.String() != want {
		t.Fatalf("after EditUTF16 got %q, want %q", src.String(), want)
	}
	sp, oe, ne, ok := src.ConsumeDirtyRange()
	if !ok || sp != 2 || oe != 3 || ne != 3 {
		t.Fatalf("dirty range = (%d, %d, %d, %v), want (2, 3, 3, true)", sp, oe, ne, ok)
	}

	// Coalesced sequential edits: split para 1 (CJK), then delete newline between 0 and 1.
	b1Start, _ := src.ParagraphByteRange(1)
	src.Edit(b1Start+len("你好"), 0, "\n中间\n")
	// Now paragraphs: ["hello world", "你好", "中间", "世界", "emoji ...", "last line"] (delta +2).
	src.Edit(len("hello world"), 1, " ") // merges para 0 and para 1 ("你好") (delta -1)
	want2 := "hello world 你好\n中间\n世界\nemoji 😀🚀✨ test\nlast line"
	if src.String() != want2 {
		t.Fatalf("after coalesced edits got %q, want %q", src.String(), want2)
	}
	sp, oe, ne, ok = src.ConsumeDirtyRange()
	// Original 4 paragraphs -> now 5 paragraphs, touching [0, 2) -> [0, 3).
	if !ok || sp != 0 || oe != 2 || ne != 3 {
		t.Fatalf("coalesced dirty range = (%d, %d, %d, %v), want (0, 2, 3, true)", sp, oe, ne, ok)
	}
	if _, _, _, ok := src.ConsumeDirtyRange(); ok {
		t.Fatal("dirty range should be empty after ConsumeDirtyRange")
	}
}

func TestSourceRandomizedAgainstReference(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(42, 99))
	tokens := []string{"alpha ", "beta", "\n", "汉字", "😀", "line\nbreak", " ", "xyz"}
	var initB strings.Builder
	for i := 0; i < 300; i++ {
		initB.WriteString(tokens[rng.IntN(len(tokens))])
	}
	ref := initB.String()
	src := NewSource(ref)

	assertMatch := func(step int) {
		t.Helper()
		if src.String() != ref {
			t.Fatalf("step %d: String mismatch (len %d vs %d)", step, src.ByteLen(), len(ref))
		}
		if src.ByteLen() != len(ref) {
			t.Fatalf("step %d: ByteLen = %d, want %d", step, src.ByteLen(), len(ref))
		}
		wantParas := strings.Split(ref, "\n")
		if src.ParagraphCount() != len(wantParas) {
			t.Fatalf("step %d: ParagraphCount = %d, want %d", step, src.ParagraphCount(), len(wantParas))
		}
		byteOff := 0
		u16Off := 0
		runeOff := 0
		for i, wp := range wantParas {
			if got := src.Paragraph(i); got != wp {
				t.Fatalf("step %d para %d: %q != %q", step, i, got, wp)
			}
			bs, be := src.ParagraphByteRange(i)
			if bs != byteOff || be != byteOff+len(wp) {
				t.Fatalf("step %d para %d byte range = (%d,%d), want (%d,%d)", step, i, bs, be, byteOff, byteOff+len(wp))
			}
			uLen := utf16LenString(wp)
			us, ue := src.ParagraphUTF16Range(i)
			if us != u16Off || ue != u16Off+uLen {
				t.Fatalf("step %d para %d utf16 range = (%d,%d), want (%d,%d)", step, i, us, ue, u16Off, u16Off+uLen)
			}
			rLen := utf8.RuneCountInString(wp)
			rs, re := src.ParagraphRuneRange(i)
			if rs != runeOff || re != runeOff+rLen {
				t.Fatalf("step %d para %d rune range = (%d,%d), want (%d,%d)", step, i, rs, re, runeOff, runeOff+rLen)
			}
			byteOff += len(wp) + 1
			u16Off += uLen + 1
			runeOff += rLen + 1
		}
	}

	assertMatch(-1)
	var prevParas []string
	prevParas = strings.Split(ref, "\n")
	for step := 0; step < 250; step++ {
		// Pick a valid rune boundary in ref so reference splice stays valid UTF-8.
		runeStarts := make([]int, 0, len(ref)+1)
		for idx := range ref {
			runeStarts = append(runeStarts, idx)
		}
		runeStarts = append(runeStarts, len(ref))
		a := rng.IntN(len(runeStarts))
		b := rng.IntN(len(runeStarts))
		if a > b {
			a, b = b, a
		}
		byteOff := runeStarts[a]
		delLen := runeStarts[b] - byteOff

		var insB strings.Builder
		nTok := rng.IntN(4)
		for k := 0; k < nTok; k++ {
			insB.WriteString(tokens[rng.IntN(len(tokens))])
		}
		ins := insB.String()

		if step%3 == 0 {
			uOff := utf16LenString(ref[:byteOff])
			uDel := utf16LenString(ref[byteOff : byteOff+delLen])
			src.EditUTF16(uOff, uDel, ins)
		} else {
			src.Edit(byteOff, delLen, ins)
		}
		ref = ref[:byteOff] + ins + ref[byteOff+delLen:]

		if step%5 == 4 || step == 249 {
			curParas := strings.Split(ref, "\n")
			sp, oe, ne, ok := src.ConsumeDirtyRange()
			if ok {
				if sp < 0 || oe > len(prevParas) || ne > len(curParas) {
					t.Fatalf("step %d: invalid dirty range (%d, %d, %d) prev=%d cur=%d", step, sp, oe, ne, len(prevParas), len(curParas))
				}
				if ne-oe != len(curParas)-len(prevParas) {
					t.Fatalf("step %d: dirty delta %d != para delta %d", step, ne-oe, len(curParas)-len(prevParas))
				}
				// All prefix paragraphs < sp and suffix paragraphs >= oe must match exactly.
				for i := 0; i < sp; i++ {
					if prevParas[i] != curParas[i] {
						t.Fatalf("step %d: untouched prefix para %d changed", step, i)
					}
				}
				for i := 0; i < len(prevParas)-oe; i++ {
					if prevParas[oe+i] != curParas[ne+i] {
						t.Fatalf("step %d: untouched suffix para %d changed", step, i)
					}
				}
				prevParas = curParas
			}
		}
		if step%25 == 0 {
			assertMatch(step)
		}
	}
	assertMatch(999)
}

func utf16LenString(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func TestDocLayoutFenwickAndScrollJump(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	// Build ~1 MiB multi-paragraph document (~10,000 paragraphs).
	doc := buildMultiParaDoc(1<<20, 100)
	src := NewSource(doc)
	p := Params{
		Style: Style{Size: 14},
		Width: 420,
	}
	dl := NewDocLayout(sys, p, src)

	if dl.ShapedCount() != 0 {
		t.Fatalf("expected 0 shaped paragraphs on NewDocLayout, got %d", dl.ShapedCount())
	}
	if dl.ParagraphCount() != src.ParagraphCount() {
		t.Fatalf("ParagraphCount mismatch: %d vs %d", dl.ParagraphCount(), src.ParagraphCount())
	}

	// Verify Fenwick prefix sums and ParagraphAtY before shaping.
	totalH := dl.TotalHeight()
	if totalH <= 0 {
		t.Fatalf("expected positive TotalHeight, got %v", totalH)
	}
	for _, idx := range []int{0, 1, 17, 500, dl.ParagraphCount() / 2, dl.ParagraphCount() - 1} {
		py := dl.ParagraphY(idx)
		got := dl.ParagraphAtY(py + 0.1)
		if got != idx {
			t.Fatalf("ParagraphAtY(ParagraphY(%d)+0.1) = %d, want %d (py=%v)", idx, got, idx, py)
		}
	}

	// Arbitrary scrollbar jump to ~75% down the 1 MiB document.
	jumpY := totalH * 0.75
	winH := float32(600)
	dl.EnsureWindow(jumpY, jumpY+winH)

	shaped := dl.ShapedCount()
	if shaped == 0 {
		t.Fatal("expected EnsureWindow at deep scroll offset to shape visible paragraphs")
	}
	if shaped*20 >= dl.ParagraphCount() {
		t.Fatalf("expected << 5%% paragraphs shaped on deep scroll jump, got %d / %d", shaped, dl.ParagraphCount())
	}

	// Verify ForEachVisibleLine covers [jumpY, jumpY+winH) monotonically.
	var seenLines int
	prevY := float32(-1e9)
	dl.ForEachVisibleLine(jumpY, jumpY+winH, func(lineIdx int, paraIdx int, paraY float32, line *Line) bool {
		ly := paraY + line.Y
		if ly+line.Height <= jumpY || ly >= jumpY+winH {
			t.Fatalf("line (%d, %d) outside window [%v, %v): [%v, %v)", paraIdx, lineIdx, jumpY, jumpY+winH, ly, ly+line.Height)
		}
		if ly < prevY-1e-4 {
			t.Fatalf("non-monotonic line Y: %v < %v", ly, prevY)
		}
		prevY = ly
		seenLines++
		return true
	})
	if seenLines == 0 {
		t.Fatal("expected visible lines after scroll jump")
	}

	// Verify Fenwick sum consistency after shaping a deep window.
	var sum float64
	for i := 0; i < dl.ParagraphCount(); i++ {
		if i%1000 == 0 {
			got := dl.ParagraphY(i)
			if diff := abs(got - float32(sum)); diff > 0.05 {
				t.Fatalf("Fenwick ParagraphY(%d) = %v, direct sum = %v", i, got, sum)
			}
		}
		sum += dl.paras[i].height
	}
	if diff := abs(dl.TotalHeight() - float32(sum)); diff > 0.1 {
		t.Fatalf("Fenwick TotalHeight = %v, direct sum = %v", dl.TotalHeight(), sum)
	}

	// Edit a paragraph inside the visible window and verify only that paragraph is re-shaped.
	targetPara := dl.ParagraphAtY(jumpY + 100)
	bStart, _ := src.ParagraphByteRange(targetPara)
	opsBefore := dl.ShapeOps()
	src.Edit(bStart+5, 0, " [EDITED]")
	if !dl.SyncSource() {
		t.Fatal("expected SyncSource to report dirty change")
	}
	// SyncSource must NOT shape eagerly.
	if dl.ShapeOps() != opsBefore {
		t.Fatalf("SyncSource shaped eagerly: ops %d -> %d", opsBefore, dl.ShapeOps())
	}
	dl.EnsureWindow(jumpY, jumpY+winH)
	opsDelta := dl.ShapeOps() - opsBefore
	if opsDelta == 0 || opsDelta > 4 {
		t.Fatalf("expected only edited visible paragraph(s) shaped, got opsDelta=%d", opsDelta)
	}
}

func TestDocLayoutMaterializeParityWithLayout(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	text := "First indented paragraph wrapping across multiple words to test layout parity.\n" +
		"第二段中文测试换行和字符宽度对齐。\n" +
		"\n" +
		"Final paragraph with 😀 emoji and numbers 12345."
	p := Params{
		Text:   text,
		Style:  Style{Size: 15},
		Width:  260,
		Indent: 18,
		Align:  Start,
	}

	ref := sys.Layout(p)
	dl := NewDocLayout(sys, p, nil)
	dl.EnsureWindow(0, 120)
	mat := dl.MaterializeLayout()

	if len(mat.Runes) != len(ref.Runes) {
		t.Fatalf("Runes len = %d, want %d", len(mat.Runes), len(ref.Runes))
	}
	if len(mat.Lines) != len(ref.Lines) {
		t.Fatalf("Lines len = %d, want %d", len(mat.Lines), len(ref.Lines))
	}
	if abs(mat.Height-ref.Height) > 0.01 || abs(mat.Width-ref.Width) > 0.01 {
		t.Fatalf("Size (%v, %v) != ref (%v, %v)", mat.Width, mat.Height, ref.Width, ref.Height)
	}
	for i := range ref.Lines {
		a, b := &mat.Lines[i], &ref.Lines[i]
		if a.Start != b.Start || a.End != b.End || abs(a.Y-b.Y) > 0.01 || abs(a.X-b.X) > 0.01 || len(a.Glyphs) != len(b.Glyphs) {
			t.Fatalf("line %d mismatch: got %+v, want %+v", i, *a, *b)
		}
	}

	// CaretAt parity on DocLayout without needing full MaterializeLayout.
	// Shape the visible window so preceding paragraphs (e.g. CJK fallback runs
	// whose descent differs slightly from the primary Latin font's lineHeight
	// estimate under DirectWrite) have exact Fenwick heights before checking
	// cross-paragraph Y parity.
	dl2 := NewDocLayout(sys, p, nil)
	dl2.EnsureWindow(0, max(dl2.TotalHeight(), ref.Height)+1)
	if dl2.materialized != nil {
		t.Fatal("EnsureWindow should not materialize full Layout")
	}
	for _, rIdx := range []int{0, 15, len(ref.Runes) / 2, 85, len(ref.Runes)} {
		gx, gy, gh := dl2.CaretAt(CaretPosition{Index: rIdx})
		rx, ry, rh := ref.CaretAt(CaretPosition{Index: rIdx})
		if abs(gx-rx) > 0.05 || abs(gy-ry) > 0.05 || abs(gh-rh) > 0.05 {
			t.Fatalf("CaretAt(%d) = (%v,%v,%v), want (%v,%v,%v)", rIdx, gx, gy, gh, rx, ry, rh)
		}
	}

	// Verify CaretAt on a completely unshaped DocLayout shapes only the target
	// paragraph lazily and still matches X and line height exactly.
	dl3 := NewDocLayout(sys, p, nil)
	gx, _, gh := dl3.CaretAt(CaretPosition{Index: len(ref.Runes)})
	rx, _, rh := ref.CaretAt(CaretPosition{Index: len(ref.Runes)})
	if dl3.ShapedCount() != 1 {
		t.Fatalf("lazy CaretAt shaped %d paragraphs, want 1", dl3.ShapedCount())
	}
	if abs(gx-rx) > 0.05 || abs(gh-rh) > 0.05 {
		t.Fatalf("lazy CaretAt(end) X/H = (%v,%v), want (%v,%v)", gx, gh, rx, rh)
	}
}

func buildMultiParaDoc(targetBytes, approxParaBytes int) string {
	const line = "The quick brown fox jumps over the lazy dog while typing code in Etch. "
	var b strings.Builder
	b.Grow(targetBytes + approxParaBytes + 16)
	i := 0
	for b.Len() < targetBytes {
		fmt.Fprintf(&b, "Para %05d: ", i)
		for b.Len()%approxParaBytes < approxParaBytes-20 && b.Len() < targetBytes {
			b.WriteString(line)
			break
		}
		b.WriteByte('\n')
		i++
	}
	return b.String()
}

func BenchmarkDocLayout1MColdOpen(b *testing.B) {
	sys := newSystem()
	defer sys.closeEngine()
	doc := buildMultiParaDoc(1<<20, 96)
	p := Params{Style: Style{Size: 14}, Width: 640}
	// Warm font lookup once so cold-open measures layout + viewport shaping, not font discovery.
	sys.Metrics(p.Style)

	var lastShaped, lastTotal int
	b.ReportAllocs()
	for b.Loop() {
		src := NewSource(doc)
		dl := NewDocLayout(sys, p, src)
		dl.EnsureWindow(0, 900)
		lastShaped = dl.ShapedCount()
		lastTotal = dl.ParagraphCount()
	}
	b.ReportMetric(float64(lastShaped), "shaped_paras/op")
	b.ReportMetric(float64(lastTotal), "total_paras")
}

func BenchmarkDocLayout1MEdit(b *testing.B) {
	sys := newSystem()
	defer sys.closeEngine()
	doc := buildMultiParaDoc(1<<20, 96)
	p := Params{Style: Style{Size: 14}, Width: 640}
	src := NewSource(doc)
	dl := NewDocLayout(sys, p, src)

	// Jump to the middle of the 1 MiB document and warm the visible window.
	midY := dl.TotalHeight() * 0.5
	dl.EnsureWindow(midY, midY+900)
	midPara := dl.ParagraphAtY(midY + 200)
	bStart, _ := src.ParagraphByteRange(midPara)

	opsBefore := dl.ShapeOps()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if i&1 == 0 {
			src.Edit(bStart+6, 1, "X")
		} else {
			src.Edit(bStart+6, 1, "Y")
		}
		dl.SyncSource()
		dl.EnsureWindow(midY, midY+900)
	}
	b.ReportMetric(float64(dl.ShapeOps()-opsBefore)/float64(b.N), "shaped_paras/op")
}

func TestDocLayoutApplyStringDiffUTF8AndNewlines(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	var sb strings.Builder
	for i := range 80 {
		if i == 3 {
			sb.WriteString("Para 003: 中文排版汉与法 shared-leading-byte edit check.\n")
		} else {
			fmt.Fprintf(&sb, "Para %03d: Steady unchanged wrapped text across the viewport.\n", i)
		}
	}
	orig := sb.String()
	p := Params{Style: Style{Size: 14}, Width: 360}
	dl := NewDocLayout(sys, p, nil)
	// Seed owned source with orig cleanly.
	pOrig := p
	pOrig.Text = orig
	dl = NewDocLayout(sys, pOrig, nil)
	dl.EnsureWindow(0, 600)

	// Edit a multi-byte UTF-8 character sharing the 0xE6 leading byte ("汉" -> "法") in Para 003.
	editedCJK := strings.Replace(orig, "汉", "法", 1)
	opsBefore := dl.ShapeOps()
	if !dl.ApplyStringDiff(orig, editedCJK) {
		t.Fatal("expected ApplyStringDiff to report change")
	}
	dl.EnsureWindow(0, 600)
	if dl.Source().String() != editedCJK {
		t.Fatalf("Source mismatch after CJK diff")
	}
	if ops := dl.ShapeOps() - opsBefore; ops != 1 {
		t.Fatalf("expected only 1 dirty paragraph re-shaped on single-para CJK diff, got %d", ops)
	}

	// Verify SetParams with updated p.Text also routes through ApplyStringDiff cleanly.
	withNewline := strings.Replace(editedCJK, "shared-leading-byte", "shared-\nleading-byte", 1)
	p2 := p
	p2.Text = withNewline
	dl.SetParams(p2)
	dl.EnsureWindow(0, 600)
	if dl.Source().String() != withNewline {
		t.Fatalf("Source mismatch after SetParams newline diff")
	}
	fresh := NewDocLayout(sys, p2, nil)
	if got, want := dl.MaterializeLayout(), fresh.MaterializeLayout(); abs(got.Height-want.Height) > 0.05 || len(got.Lines) != len(want.Lines) {
		t.Fatalf("materialized layout drift: got (h=%v lines=%d), want (h=%v lines=%d)", got.Height, len(got.Lines), want.Height, len(want.Lines))
	}
}

func TestDocLayoutParagraphStylerAndDelta(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	var sb strings.Builder
	const totalParas = 1000
	for i := range totalParas {
		if i > 0 {
			sb.WriteByte('\n')
		}
		switch i % 12 {
		case 0:
			fmt.Fprintf(&sb, "Heading %04d: Rich Section Overview", i)
		case 5:
			fmt.Fprintf(&sb, "Quoted %04d: Graceful degradation and incremental updates hold steady under reflow.", i)
		case 9:
			fmt.Fprintf(&sb, "func renderBlock%04d(w float32) float32 { return w * 1.46 }", i)
		default:
			fmt.Fprintf(&sb, "Paragraph %04d with **bold** inline phrasing, \uFFFC pill box, and calm prose wrapping cleanly across lines.", i)
		}
	}
	src := NewSource(sb.String())

	stylerCalls := 0
	styler := func(paraIdx int, paraText string) ParagraphStyle {
		stylerCalls++
		switch paraIdx % 12 {
		case 0:
			return ParagraphStyle{
				Style:       Style{Size: 22, Weight: 700, LineHeight: 1.3},
				SpaceBefore: 10,
				SpaceAfter:  4,
			}
		case 5:
			return ParagraphStyle{
				Style:       Style{Italic: true},
				MarginLeft:  24,
				SpaceBefore: 4,
				SpaceAfter:  4,
			}
		case 9:
			return ParagraphStyle{
				Style:       Style{Size: 13},
				MarginLeft:  14,
				MarginRight: 14,
				SpaceBefore: 6,
				SpaceAfter:  6,
				NoWrap:      true,
			}
		default:
			rLen := utf8.RuneCountInString(paraText)
			var spans []Span
			if obj := strings.IndexRune(paraText, '\uFFFC'); obj >= 0 {
				rObj := utf8.RuneCountInString(paraText[:obj])
				spans = append(spans,
					Span{End: rObj, Weight: 700},
					Span{End: rObj + 1, ObjectWidth: 28, ObjectHeight: 14, ObjectDescent: 2},
					Span{End: rLen},
				)
			}
			return ParagraphStyle{Spans: spans}
		}
	}

	baseParams := Params{Style: Style{Size: 15, LineHeight: 1.45}, Width: 420}
	dl := NewDocLayout(sys, baseParams, src)
	dl.SetParagraphStyler(styler)
	if stylerCalls != 0 || dl.ShapedCount() != 0 {
		t.Fatalf("expected zero eager styler/shape calls on setup, got calls=%d shaped=%d", stylerCalls, dl.ShapedCount())
	}

	// Sequential small window (< docParaMinBatch).
	dl.EnsureWindow(0, 480)
	if dl.ShapedCount() == 0 || dl.ShapedCount() >= totalParas/10 {
		t.Fatalf("unexpected ShapedCount=%d on initial window out of %d", dl.ShapedCount(), totalParas)
	}
	if !dl.ParagraphShaped(0) || dl.ParagraphShaped(900) {
		t.Fatalf("expected para 0 shaped and para 900 unshaped")
	}

	// Verify MarginLeft + SpaceBefore geometry on Heading (0) and Blockquote (5).
	h0 := dl.ParagraphHeight(0)
	lines0 := dl.ParagraphLines(0)
	if len(lines0) == 0 || lines0[0].Y < 9.5 || h0 <= lines0[len(lines0)-1].Y+lines0[len(lines0)-1].Height+3.5 {
		t.Fatalf("expected Heading SpaceBefore/SpaceAfter reflected in line Y and ParagraphHeight: h0=%v lines=%+v", h0, lines0)
	}
	rStart5, _ := src.ParagraphRuneRange(5)
	cx5, cy5, ch5 := dl.CaretAt(CaretPosition{Index: rStart5})
	if cx5 < 23.5 || cy5 < dl.ParagraphY(5)+3.5 || ch5 <= 0 {
		t.Fatalf("expected CaretAt quote to include MarginLeft=24 and SpaceBefore=4, got (%v, %v, %v) vs paraY=%v", cx5, cy5, ch5, dl.ParagraphY(5))
	}
	pos5 := dl.PositionAt(cx5+1, cy5+ch5*0.5)
	if pos5.Index < rStart5 || pos5.Index > rStart5+2 {
		t.Fatalf("PositionAt round-trip missed quote para start %d: got %+v", rStart5, pos5)
	}

	// Verify ForEachVisibleParagraph with visible range queries.
	var visParas []int
	dl.ForEachVisibleParagraph(0, 480, func(paraIdx int, paraY, paraH float32) bool {
		visParas = append(visParas, paraIdx)
		if paraIdx == 0 && abs(paraY) > 0.01 {
			t.Fatalf("expected para 0 paraY=0, got %v", paraY)
		}
		if paraH <= 0 {
			t.Fatalf("expected positive paraH on para %d, got %v", paraIdx, paraH)
		}
		return true
	})
	if len(visParas) < 5 {
		t.Fatalf("expected at least 5 visible paragraphs, got %d", len(visParas))
	}

	// Verify SyncSourceDelta & InvalidateParagraphs.
	b5, _ := src.ParagraphByteRange(5)
	src.Edit(b5+len("Quoted 0005:"), 0, " updated")
	sp, oe, ne, changed := dl.SyncSourceDelta()
	if !changed || sp != 5 || oe != 6 || ne != 6 {
		t.Fatalf("SyncSourceDelta = (%d,%d,%d,%v), want (5,6,6,true)", sp, oe, ne, changed)
	}
	if dl.ParagraphShaped(5) {
		t.Fatal("expected edited para 5 to be marked dirty/unshaped")
	}
	dl.EnsureWindow(0, 480)
	if !dl.ParagraphShaped(5) {
		t.Fatal("expected edited para 5 to re-shape inside EnsureWindow")
	}
	dl.InvalidateParagraphs(2, 4)
	if dl.ParagraphShaped(2) || dl.ParagraphShaped(3) || !dl.ParagraphShaped(1) || !dl.ParagraphShaped(4) {
		t.Fatal("InvalidateParagraphs did not scope invalidation strictly to [2, 4)")
	}

	// Verify parallel preShapeParagraphs parity against sequential per-paragraph shaping (>= 64 unshaped paragraphs).
	sysSeq := newSystem()
	defer sysSeq.closeEngine()
	sysPar := newSystem()
	defer sysPar.closeEngine()

	dlSeq := NewDocLayout(sysSeq, baseParams, src)
	dlPar := NewDocLayout(sysPar, baseParams, src)
	dlSeq.SetParagraphStyler(styler)
	dlPar.SetParagraphStyler(styler)

	for p := 400; p < 485; p++ {
		dlSeq.ensurePara(p)
	}
	// Cover both the estimated and shaped end of [400, 485) so wider fonts
	// wrapping earlier paragraphs to multiple lines still shape through para 484
	// while exercising parallel preShapeParagraphs (>= 64 unshaped paragraphs).
	dlPar.EnsureWindow(dlPar.ParagraphY(400), max(dlPar.ParagraphY(485), dlSeq.ParagraphY(485))+1)
	for p := 400; p < 485; p++ {
		if !dlPar.ParagraphShaped(p) {
			t.Fatalf("expected EnsureWindow to shape para %d", p)
		}
		if abs(dlSeq.ParagraphHeight(p)-dlPar.ParagraphHeight(p)) > 0.05 {
			t.Fatalf("parallel vs sequential height mismatch at para %d: par=%v seq=%v", p, dlPar.ParagraphHeight(p), dlSeq.ParagraphHeight(p))
		}
		ls, lp := dlSeq.ParagraphLines(p), dlPar.ParagraphLines(p)
		if len(ls) != len(lp) {
			t.Fatalf("parallel vs sequential line count mismatch at para %d: par=%d seq=%d", p, len(lp), len(ls))
		}
		for li := range ls {
			if abs(ls[li].X-lp[li].X) > 0.05 || abs(ls[li].Y-lp[li].Y) > 0.05 || abs(ls[li].Width-lp[li].Width) > 0.05 {
				t.Fatalf("parallel vs sequential line geometry mismatch at (%d,%d): par=%+v seq=%+v", p, li, lp[li], ls[li])
			}
		}
		if dlPar.ParagraphGen(p) == 0 {
			t.Fatalf("expected parallel-shaped para %d to have non-zero ParagraphGen", p)
		}
	}
}

func TestDocLayoutParagraphGenAndCachedSize(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	var sb strings.Builder
	for i := range 24 {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "Para %02d: Some mixed 汉字 and Latin prose wrapping cleanly.", i)
	}
	src := NewSource(sb.String())
	dl := NewDocLayout(sys, Params{Style: Style{Size: 15, LineHeight: 1.4}, Width: 360}, src)

	if dl.ParagraphGen(0) != 0 || dl.ParagraphGen(-1) != 0 || dl.ParagraphGen(99) != 0 {
		t.Fatalf("expected 0 generation before shaping/out-of-range")
	}

	dl.EnsureWindow(0, 300)
	gen0 := dl.ParagraphGen(0)
	gen1 := dl.ParagraphGen(1)
	gen2 := dl.ParagraphGen(2)
	if gen0 == 0 || gen1 == 0 || gen2 == 0 {
		t.Fatalf("expected non-zero visible generations: (%d,%d,%d)", gen0, gen1, gen2)
	}

	// Edit paragraph 1 and check CachedSize before SyncSource/EnsureWindow.
	cachedW, cachedH := dl.CachedSize()
	b1Start, _ := src.ParagraphByteRange(1)
	src.Edit(b1Start+len("Para 01:"), 0, "\nInserted line")
	opsBeforeCached := dl.ShapeOps()
	cw2, ch2 := dl.CachedSize()
	if cw2 != cachedW || ch2 != cachedH || dl.ShapeOps() != opsBeforeCached {
		t.Fatalf("CachedSize mutated layout or shaped paragraphs: (%v,%v)->(%v,%v) ops %d->%d", cachedW, cachedH, cw2, ch2, opsBeforeCached, dl.ShapeOps())
	}

	dl.SyncSource()
	if dl.ParagraphGen(1) != 0 {
		t.Fatalf("expected dirty para 1 generation=0 before EnsureWindow, got %d", dl.ParagraphGen(1))
	}
	dl.EnsureWindow(0, 300)
	// Paragraph 0 remained untouched; paragraph 1 (inserted -> became 1 & 2) got new gens; old para 2 became 3 and kept gen2.
	if dl.ParagraphGen(0) != gen0 {
		t.Fatalf("unaffected para 0 generation changed: %d -> %d", gen0, dl.ParagraphGen(0))
	}
	if dl.ParagraphGen(1) <= gen2 || dl.ParagraphGen(2) <= gen2 {
		t.Fatalf("expected edited/inserted paras to advance generation beyond %d, got %d, %d", gen2, dl.ParagraphGen(1), dl.ParagraphGen(2))
	}
	if dl.ParagraphGen(3) != gen2 {
		t.Fatalf("expected shifted unchanged para 3 to preserve gen %d, got %d", gen2, dl.ParagraphGen(3))
	}
	if _, newH := dl.CachedSize(); newH <= cachedH {
		t.Fatalf("expected CachedSize height to grow after newline insertion: %v -> %v", cachedH, newH)
	}

	dl.InvalidateParagraphs(0, 1)
	if dl.ParagraphGen(0) != 0 {
		t.Fatalf("expected Invalidated para 0 gen=0, got %d", dl.ParagraphGen(0))
	}
	dl.EnsureWindow(0, 300)
	if dl.ParagraphGen(0) <= gen0 {
		t.Fatalf("expected re-shaped para 0 to advance gen past %d, got %d", gen0, dl.ParagraphGen(0))
	}

	prevGen3 := dl.ParagraphGen(3)
	dl.SetParams(Params{Style: Style{Size: 16, LineHeight: 1.4}, Width: 360})
	if dl.ParagraphGen(3) != 0 {
		t.Fatalf("expected SetParams to reset ParagraphGen to 0")
	}
	dl.EnsureWindow(0, 300)
	if dl.ParagraphGen(3) <= prevGen3 {
		t.Fatalf("expected re-shaped para 3 after SetParams to advance gen past %d, got %d", prevGen3, dl.ParagraphGen(3))
	}

	dl.SetParagraphStyler(func(int, string) ParagraphStyle { return ParagraphStyle{} })
	if dl.ParagraphGen(0) != 0 {
		t.Fatalf("expected SetParagraphStyler to reset ParagraphGen to 0")
	}
}

func TestDocLayoutStylerReentrantSystemCalls(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	var sb strings.Builder
	for i := range 96 {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "Paragraph %03d: Reentrant styler calls into System must never self-deadlock.", i)
	}
	src := NewSource(sb.String())

	var stylerCalls int
	styler := func(paraIdx int, paraText string) ParagraphStyle {
		stylerCalls++
		_ = sys.Generation()
		_ = sys.Language()
		_, _, _ = sys.Metrics(Style{Size: 12})
		l := sys.Layout(Params{Text: "probe", Style: Style{Size: 12}})
		if l == nil || len(l.Lines) == 0 {
			panic("expected non-empty layout from reentrant sys.Layout inside ParagraphStyler")
		}
		return ParagraphStyle{
			Style:       Style{Size: 14, LineHeight: 1.3},
			SpaceBefore: 2,
			SpaceAfter:  2,
		}
	}

	dl := NewDocLayout(sys, Params{Style: Style{Size: 14, LineHeight: 1.3}, Width: 320}, src)
	dl.SetParagraphStyler(styler)

	done := make(chan struct{})
	go func() {
		defer close(done)
		// 1. Sequential EnsureWindow (< docParaMinBatch unshaped paragraphs).
		dl.EnsureWindow(0, 120)
		// 2. Direct single-paragraph ensurePara (via ParagraphLines and CaretAt).
		if lines := dl.ParagraphLines(20); len(lines) == 0 {
			panic("expected ParagraphLines(20) to shape paragraph")
		}
		rStart, _ := src.ParagraphRuneRange(21)
		_, _, _ = dl.CaretAt(CaretPosition{Index: rStart})
		// 3. Parallel EnsureWindow (>= docParaMinBatch unshaped paragraphs).
		dl.EnsureWindow(0, 5000)
		// 4. MaterializeLayout on fresh unshaped paragraphs.
		dl.InvalidateParagraphs(0, dl.ParagraphCount())
		if mat := dl.MaterializeLayout(); mat == nil || len(mat.Lines) < 96 {
			panic("expected MaterializeLayout to shape all paragraphs")
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock detected when ParagraphStyler called System methods")
	}
	if stylerCalls == 0 {
		t.Fatal("expected ParagraphStyler to be invoked")
	}
}

func TestSourceMultiConsumerDirtyRingAndOverflow(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	var sb strings.Builder
	for i := range 20 {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "Para %02d: multi-consumer source sync check", i)
	}
	src := NewSource(sb.String())
	p := Params{Style: Style{Size: 14}, Width: 360}
	dl1 := NewDocLayout(sys, p, src)
	dl2 := NewDocLayout(sys, p, src)
	dl1.EnsureWindow(0, 400)
	dl2.EnsureWindow(0, 400)

	dl1Gen0 := dl1.ParagraphGen(0)
	dl2Gen0 := dl2.ParagraphGen(0)
	dl2Gen5 := dl2.ParagraphGen(5)

	// Edit 1: split paragraph 2 -> 21 paragraphs.
	b2, _ := src.ParagraphByteRange(2)
	src.Edit(b2+5, 0, "\ninserted")
	// Legacy ConsumeDirtyRange must NOT disturb multi-consumer DocLayouts.
	if sp, oe, ne, ok := src.ConsumeDirtyRange(); !ok || sp != 2 || oe != 3 || ne != 4 {
		t.Fatalf("ConsumeDirtyRange = (%d,%d,%d,%v), want (2,3,4,true)", sp, oe, ne, ok)
	}
	// dl1 syncs edit 1 incrementally.
	sp1, oe1, ne1, ch1 := dl1.SyncSourceDelta()
	if !ch1 || sp1 != 2 || oe1 != 3 || ne1 != 4 {
		t.Fatalf("dl1 SyncSourceDelta = (%d,%d,%d,%v), want (2,3,4,true)", sp1, oe1, ne1, ch1)
	}
	if dl1.ParagraphGen(0) != dl1Gen0 {
		t.Fatal("dl1 lost unaffected para 0 shape (fell back to full rebuild)")
	}

	// Edit 2: modify paragraph 1 (no para count change).
	b1, _ := src.ParagraphByteRange(1)
	src.Edit(b1+5, 0, " edited")

	// dl2 still at original version: must coalesce edits 1+2 incrementally without full rebuild!
	sp2, oe2, ne2, ch2 := dl2.SyncSourceDelta()
	if !ch2 || sp2 != 1 || oe2 != 3 || ne2 != 4 {
		t.Fatalf("dl2 coalesced SyncSourceDelta = (%d,%d,%d,%v), want (1,3,4,true)", sp2, oe2, ne2, ch2)
	}
	if dl2.ParagraphGen(0) != dl2Gen0 || dl2.ParagraphGen(6) != dl2Gen5 {
		t.Fatalf("dl2 fell back to full rebuild instead of incremental splice: gen0=%d(want %d) gen6=%d(want %d)",
			dl2.ParagraphGen(0), dl2Gen0, dl2.ParagraphGen(6), dl2Gen5)
	}

	// dl1 syncs edit 2 incrementally.
	sp1, oe1, ne1, ch1 = dl1.SyncSourceDelta()
	if !ch1 || sp1 != 1 || oe1 != 2 || ne1 != 2 {
		t.Fatalf("dl1 second SyncSourceDelta = (%d,%d,%d,%v), want (1,2,2,true)", sp1, oe1, ne1, ch1)
	}
	if dl1.ParagraphCount() != src.ParagraphCount() || dl2.ParagraphCount() != src.ParagraphCount() {
		t.Fatalf("para count drift: src=%d dl1=%d dl2=%d", src.ParagraphCount(), dl1.ParagraphCount(), dl2.ParagraphCount())
	}

	// Overflow edit ring (> sourceEditRingSize edits) -> DirtyRangeSince returns ok=false,
	// and SyncSourceDelta falls back cleanly to initFromSource.
	oldVer := dl2.Version()
	for i := 0; i < sourceEditRingSize+10; i++ {
		src.Edit(0, 0, "a")
	}
	if _, _, _, ok := src.DirtyRangeSince(oldVer); ok {
		t.Fatal("expected DirtyRangeSince to return ok=false after ring overflow")
	}
	if _, _, _, changed := dl2.SyncSourceDelta(); !changed {
		t.Fatal("expected SyncSourceDelta to rebuild after ring overflow")
	}
	if dl2.Version() != src.Version() || dl2.ParagraphCount() != src.ParagraphCount() {
		t.Fatalf("post-overflow sync mismatch: ver=%d/%d paras=%d/%d", dl2.Version(), src.Version(), dl2.ParagraphCount(), src.ParagraphCount())
	}
}

func TestDocLayoutSetParamsAfterEditNoDoubleSplice(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	// Exact TXTCORE-01 single-frame trigger (ui/layout_intrinsic.go:454-457, 536-542):
	// Source edit splits paragraphs -> SetParams re-estimates -> EnsureWindow must NOT double-splice.
	src := NewSource("para0\npara1\npara2\npara3")
	dl := NewDocLayout(sys, Params{Style: Style{Size: 14}, Width: 240}, src)
	dl.EnsureWindow(0, 300)

	b1, _ := src.ParagraphByteRange(1)
	src.Edit(b1+2, 0, "\nsplitA\nsplitB") // 4 -> 6 paragraphs
	dl.SetParams(Params{Style: Style{Size: 15}, Width: 300})
	dl.EnsureWindow(0, 600)
	if dl.ParagraphCount() != 6 {
		t.Fatalf("double-splice on split: ParagraphCount=%d, want 6", dl.ParagraphCount())
	}
	if _, _, _, changed := dl.SyncSourceDelta(); changed {
		t.Fatal("expected SyncSourceDelta changed=false after SetParams synced version")
	}

	// Same scenario with paragraph merge/deletion (6 -> 2 paragraphs: merge paras 0..4, keep para 5).
	b1Start, _ := src.ParagraphByteRange(1)
	_, b4End := src.ParagraphByteRange(4)
	src.Edit(b1Start-1, b4End-(b1Start-1), " ") // deletes '\n'+para1..para4 -> 2 paragraphs total
	if src.ParagraphCount() != 2 {
		t.Fatalf("expected 2 paragraphs after merge, got %d", src.ParagraphCount())
	}
	dl.SetParams(Params{Style: Style{Size: 16}, Width: 320})
	dl.EnsureWindow(0, 600)
	if dl.ParagraphCount() != 2 {
		t.Fatalf("double-splice on merge: ParagraphCount=%d, want 2", dl.ParagraphCount())
	}
	if pi, _ := dl.LineAt(src.RuneLen()); pi != 1 {
		t.Fatalf("LineAt(end) = para %d, want 1", pi)
	}

	// No-op SetSource(sameSrc) must NOT discard pending incremental edits.
	dl.EnsureWindow(0, 600)
	gen0 := dl.ParagraphGen(0)
	bLast, _ := src.ParagraphByteRange(src.ParagraphCount() - 1)
	src.Edit(bLast, 0, "tail ")
	dl.SetSource(src)
	if dl.Version() == src.Version() {
		t.Fatal("no-op SetSource unexpectedly reset version")
	}
	dl.SyncSource()
	if dl.ParagraphGen(0) != gen0 {
		t.Fatal("no-op SetSource forced full rebuild instead of incremental sync")
	}
}

func TestDocLayoutUnsyncedQueriesGrowShrinkAndReadOnlyCachedSize(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	// Grow without calling SyncSource first: CachedSize/TotalHeight must stay read-only,
	// while ensurePara/LineAt/CaretAt/PositionAt/AppendSelection/ParagraphLines must not panic.
	makeBase := func(n int) (*Source, *DocLayout) {
		var sb strings.Builder
		for i := range n {
			if i > 0 {
				sb.WriteByte('\n')
			}
			fmt.Fprintf(&sb, "Paragraph %02d sample text", i)
		}
		src := NewSource(sb.String())
		dl := NewDocLayout(sys, Params{Style: Style{Size: 14}, Width: 300}, src)
		dl.EnsureWindow(0, 1000)
		return src, dl
	}

	// 1. Read-only CachedSize / TotalHeight contract.
	srcRO, dlRO := makeBase(4)
	cw, ch := dlRO.CachedSize()
	th := dlRO.TotalHeight()
	verBefore := dlRO.Version()
	opsBefore := dlRO.ShapeOps()
	srcRO.Edit(srcRO.ByteLen(), 0, "\nextra1\nextra2\nextra3")
	if cw2, ch2 := dlRO.CachedSize(); cw2 != cw || ch2 != ch {
		t.Fatalf("CachedSize mutated before SyncSource: (%v,%v) -> (%v,%v)", cw, ch, cw2, ch2)
	}
	if th2 := dlRO.TotalHeight(); th2 != th {
		t.Fatalf("TotalHeight mutated before SyncSource: %v -> %v", th, th2)
	}
	if dlRO.Version() != verBefore || dlRO.ShapeOps() != opsBefore {
		t.Fatalf("CachedSize/TotalHeight synced or shaped: ver %d->%d ops %d->%d", verBefore, dlRO.Version(), opsBefore, dlRO.ShapeOps())
	}

	// 2. Unsynced grow queries.
	grow := func() (*Source, *DocLayout) {
		s, d := makeBase(3)
		s.Edit(s.ByteLen(), 0, "\nnew3\nnew4\nnew5\nnew6")
		return s, d
	}
	if s, d := grow(); true {
		if pi, li := d.LineAt(s.RuneLen()); pi != 6 || li < 0 {
			t.Fatalf("unsynced grow LineAt(end) = (%d,%d), want para 6", pi, li)
		}
	}
	if s, d := grow(); true {
		if _, _, h := d.CaretAt(CaretPosition{Index: s.RuneLen()}); h <= 0 {
			t.Fatalf("unsynced grow CaretAt(end) height = %v, want > 0", h)
		}
	}
	if s, d := grow(); true {
		if rects := d.AppendSelection(nil, 0, s.RuneLen(), 0, 0); len(rects) < 7 {
			t.Fatalf("unsynced grow AppendSelection rects = %d, want >= 7", len(rects))
		}
	}
	if _, d := grow(); true {
		if lines := d.ParagraphLines(6); len(lines) == 0 {
			t.Fatal("unsynced grow ParagraphLines(6) returned empty")
		}
	}

	// 3. Unsynced shrink queries.
	shrink := func() (*Source, *DocLayout, float32) {
		s, d := makeBase(10)
		oldH := d.TotalHeight()
		b2, _ := s.ParagraphByteRange(2)
		s.Edit(b2-1, s.ByteLen()-(b2-1), "") // shrink 10 -> 2 paragraphs
		return s, d, oldH
	}
	if _, d, oldH := shrink(); true {
		pos := d.PositionAt(10, oldH-1)
		if pos.Index < 0 || pos.Index > d.Source().RuneLen() {
			t.Fatalf("unsynced shrink PositionAt out of range: %+v", pos)
		}
	}
	if _, d, _ := shrink(); true {
		if lines := d.ParagraphLines(8); lines != nil {
			t.Fatalf("unsynced shrink ParagraphLines(8) = %d lines, want nil", len(lines))
		}
	}
	if s, d, _ := shrink(); true {
		if pi, li := d.LineAt(s.RuneLen()); pi != 1 || li < 0 {
			t.Fatalf("unsynced shrink LineAt(end) = (%d,%d), want para 1", pi, li)
		}
	}
	if s, d, _ := shrink(); true {
		if _, _, h := d.CaretAt(CaretPosition{Index: s.RuneLen()}); h <= 0 {
			t.Fatalf("unsynced shrink CaretAt(end) height = %v, want > 0", h)
		}
	}
	if s, d, _ := shrink(); true {
		if rects := d.AppendSelection(nil, 0, s.RuneLen(), 0, 0); len(rects) < 2 {
			t.Fatalf("unsynced shrink AppendSelection rects = %d, want >= 2", len(rects))
		}
	}
}

func TestDocLayoutStyledRealignAndMaterializeImmutability(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	// 1. Styled unwrapped DocLayout with base Align=Left, per-paragraph Align=Center/Right,
	// MarginLeft/MarginRight, and Indent on p > 0.
	src := NewSource("short\nindented\nvery long paragraph that sets the wider document box")
	dl := NewDocLayout(sys, Params{Style: Style{Size: 14}, Align: Left}, src)
	dl.SetParagraphStyler(func(paraIdx int, _ string) ParagraphStyle {
		switch paraIdx {
		case 0:
			return ParagraphStyle{Align: Center, MarginLeft: 20, MarginRight: 10}
		case 1:
			return ParagraphStyle{Align: Right, MarginLeft: 12, Indent: 18}
		default:
			return ParagraphStyle{Align: Left}
		}
	})
	// Shape para 0 alone first (d.width == para 0's width).
	lines0Init := dl.ParagraphLines(0)
	if len(lines0Init) != 1 {
		t.Fatalf("para 0 lines = %d, want 1", len(lines0Init))
	}
	// On first render when para 0 is the widest paragraph, it must sit at MarginLeft (20),
	// NOT shifted by a bogus dx from comparing alignedBox against d.width (paraW + MarginLeft).
	if lines0Init[0].X < 19.5 || lines0Init[0].X > 20.5 {
		t.Fatalf("para 0 initial X = %v, want ~20 (MarginLeft)", lines0Init[0].X)
	}
	// Now materialize BEFORE para 2 widens d.width, and snapshot its glyph X coords.
	dl.ParagraphLines(1)
	mat := dl.MaterializeLayout()
	if mat == nil || len(mat.Lines) < 3 {
		t.Fatalf("MaterializeLayout unexpected: %+v", mat)
	}
	matSnap0 := make([]float32, len(mat.Lines[0].Glyphs))
	for i, g := range mat.Lines[0].Glyphs {
		matSnap0[i] = g.X
	}

	// Para 2 is much wider -> para 0 (Center) must now center within [20, d.width-10],
	// and para 1 (Right, MarginLeft=12, Indent=18) must right-align to d.width.
	// Check para 0's centered X against the exact box formula.
	lines0Wide := dl.ParagraphLines(0)
	x0Wide := lines0Wide[0].X
	wWide := dl.Width()
	wantX0 := float32(20) + (wWide-20-10-lines0Wide[0].Width)/2
	if d := x0Wide - wantX0; d < -0.5 || d > 0.5 {
		t.Fatalf("para 0 centered X = %v, want %v (d.width=%v lineW=%v)", x0Wide, wantX0, wWide, lines0Wide[0].Width)
	}
	// Verify para 1 (Right, MarginLeft=12) right edge reaches d.width.
	lines1Wide := dl.ParagraphLines(1)
	if right1 := lines1Wide[0].X + lines1Wide[0].Width; right1 < wWide-0.5 || right1 > wWide+0.5 {
		t.Fatalf("para 1 right edge = %v, want ~%v", right1, wWide)
	}

	// Widening para 2 further after MaterializeLayout must NOT mutate mat.Lines[0].Glyphs!
	b2, _ := src.ParagraphByteRange(2)
	src.Edit(b2, 0, "EVEN LONGER PREFIX MAKING DOCUMENT MUCH WIDER ")
	dl.EnsureWindow(0, 400)
	lines0Wider := dl.ParagraphLines(0)
	if lines0Wider[0].X <= x0Wide+10 {
		t.Fatalf("expected para 0 to shift right when para 2 widened: %v -> %v", x0Wide, lines0Wider[0].X)
	}
	for i, g := range mat.Lines[0].Glyphs {
		if g.X != matSnap0[i] {
			t.Fatalf("maybeRealignPara mutated earlier MaterializeLayout glyph %d X: %v -> %v", i, matSnap0[i], g.X)
		}
	}

	// 2. Styled Center base + MarginLeft on single paragraph: first render must stay at MarginLeft.
	src2 := NewSource("only para")
	dl2 := NewDocLayout(sys, Params{Style: Style{Size: 14}, Align: Center}, src2)
	dl2.SetParagraphStyler(func(int, string) ParagraphStyle {
		return ParagraphStyle{MarginLeft: 30, MarginRight: 15}
	})
	l2 := dl2.ParagraphLines(0)
	if len(l2) != 1 || l2[0].X < 29.5 || l2[0].X > 30.5 {
		t.Fatalf("single margined centered para X = %v, want ~30", l2[0].X)
	}

	// 3. Parallel batch path (>= docParaMinBatch styled paragraphs): verify
	// preShapeParagraphs preserves align/margins/indent for maybeRealignPara.
	var batchSB strings.Builder
	for i := range 72 {
		if i > 0 {
			batchSB.WriteByte('\n')
		}
		if i == 70 {
			batchSB.WriteString("a very wide paragraph in the parallel batch to expand document width")
		} else {
			fmt.Fprintf(&batchSB, "p%02d", i)
		}
	}
	src3 := NewSource(batchSB.String())
	dl3 := NewDocLayout(sys, Params{Style: Style{Size: 14}, Align: Left}, src3)
	dl3.SetParagraphStyler(func(paraIdx int, _ string) ParagraphStyle {
		if paraIdx == 5 {
			return ParagraphStyle{Align: Center, MarginLeft: 16, MarginRight: 8}
		}
		return ParagraphStyle{}
	})
	dl3.EnsureWindow(0, 4000)
	l5 := dl3.ParagraphLines(5)
	if len(l5) != 1 {
		t.Fatalf("batch para 5 lines = %d, want 1", len(l5))
	}
	wantX5 := float32(16) + (dl3.Width()-16-8-l5[0].Width)/2
	if d := l5[0].X - wantX5; d < -0.5 || d > 0.5 {
		t.Fatalf("batch styled para 5 X = %v, want %v (d.width=%v)", l5[0].X, wantX5, dl3.Width())
	}
}

func TestDocLayoutWidthShrinksAndSpansSuffixInvalidation(t *testing.T) {
	t.Parallel()
	sys := newSystem()
	defer sys.closeEngine()

	// 1. TXTCORE-15 Part 1: d.width shrinks when the widest paragraph is shortened
	// or deleted, and centered/right paragraphs realign cleanly.
	src := NewSource("short\nthis is a very long widest line in the document\nanother")
	dl := NewDocLayout(sys, Params{Style: Style{Size: 14}, Align: Center}, src)
	dl.EnsureWindow(0, 400)
	wideW := dl.Width()
	x0Wide := dl.ParagraphLines(0)[0].X

	// Shorten para 1 so d.width must shrink.
	b1s, b1e := src.ParagraphByteRange(1)
	src.Edit(b1s, b1e-b1s, "tiny")
	dl.SyncSource()
	dl.EnsureWindow(0, 400)
	shrunkW := dl.Width()
	if shrunkW >= wideW*0.5 {
		t.Fatalf("d.width did not shrink after shortening widest para: %v -> %v", wideW, shrunkW)
	}
	x0Shrunk := dl.ParagraphLines(0)[0].X
	if x0Shrunk >= x0Wide-10 {
		t.Fatalf("para 0 did not realign left after d.width shrank: %v -> %v", x0Wide, x0Shrunk)
	}

	// Delete the widest paragraph entirely (paragraph merge/deletion).
	b2s, b2e := src.ParagraphByteRange(2)
	src.Edit(b2s, b2e-b2s, "super wide last paragraph to be deleted completely")
	dl.EnsureWindow(0, 400)
	wBeforeDel := dl.Width()
	b2s, b2e = src.ParagraphByteRange(2)
	src.Edit(b2s-1, b2e-(b2s-1), "") // delete "\n" + para 2
	dl.SyncSource()
	dl.EnsureWindow(0, 400)
	if dl.Width() >= wBeforeDel*0.5 {
		t.Fatalf("d.width did not shrink after deleting widest para: %v -> %v", wBeforeDel, dl.Width())
	}

	// 2. TXTCORE-15 Part 2: d.spans suffix invalidation on insertions and deletions.
	// Para 0: "aaaa" [0..4), '\n' at 4
	// Para 1: "bbbb" [5..9), '\n' at 9
	// Para 2: "cccc" [10..14)
	// Span covers [0..10) with large Size=28 -> initially covers Para 0 and Para 1, NOT Para 2.
	srcSp := NewSource("aaaa\nbbbb\ncccc")
	dlSp := NewDocLayout(sys, Params{
		Style: Style{Size: 12},
		Spans: []Span{{End: 10, Size: 28}},
	}, srcSp)
	dlSp.EnsureWindow(0, 400)
	h1Large := dlSp.ParagraphHeight(1)
	h2Small := dlSp.ParagraphHeight(2)
	if h1Large <= h2Small*1.5 {
		t.Fatalf("expected para 1 (spanned 28px, h=%v) much taller than para 2 (base 12px, h=%v)", h1Large, h2Small)
	}

	// Insert 10 runes into Para 0 -> Para 1 shifts from [5..9) to [15..19), OUTSIDE [0..10)!
	// SyncSourceDelta MUST invalidate Para 1 even though only Para 0 was edited.
	srcSp.Edit(0, 0, "0123456789")
	dlSp.SyncSource()
	if dlSp.ParagraphShaped(1) {
		t.Fatal("expected para 1 to be invalidated when insertion shifted it out of d.spans")
	}
	dlSp.EnsureWindow(0, 400)
	if h1After := dlSp.ParagraphHeight(1); h1After >= h1Large*0.8 {
		t.Fatalf("para 1 retained stale large span height after shift out: %v (was %v, base %v)", h1After, h1Large, h2Small)
	}

	// Delete 10 runes from Para 0 -> Para 1 shifts BACK into [5..9), INSIDE [0..10)!
	srcSp.Edit(0, 10, "")
	dlSp.SyncSource()
	if dlSp.ParagraphShaped(1) {
		t.Fatal("expected para 1 to be invalidated when deletion shifted it back into d.spans")
	}
	dlSp.EnsureWindow(0, 400)
	if h1Back := dlSp.ParagraphHeight(1); h1Back <= h2Small*1.5 {
		t.Fatalf("para 1 did not regain large span height after shift in: %v (base %v)", h1Back, h2Small)
	}
}
