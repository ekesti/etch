package text

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestPreLayoutBatchAndDocLayoutParallel(t *testing.T) {
	t.Parallel()
	sys := New()
	defer sys.closeEngine()
	seq := New()
	defer seq.closeEngine()

	params := make([]Params, 64)
	for i := range params {
		params[i] = Params{
			Text:  fmt.Sprintf("Card %03d — mixed 中文排版 and English wrapping metrics for parallel shaping test.", i),
			Style: Style{Size: 12, LineHeight: 1.38},
			Width: 162,
		}
	}

	// Verify concurrent PreLayoutBatch and Layout calls are race-free and match sequential Layout.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		sys.PreLayoutBatch(params[:32])
	}()
	go func() {
		defer wg.Done()
		sys.PreLayoutBatch(params[16:])
	}()
	go func() {
		defer wg.Done()
		_ = sys.Layout(params[0])
	}()
	wg.Wait()

	for i, p := range params {
		got := sys.Layout(p)
		want := seq.Layout(p)
		if len(got.Lines) != len(want.Lines) || got.Height != want.Height || got.Width != want.Width {
			t.Fatalf("param %d mismatch: got (%d lines, %.3fx%.3f), want (%d lines, %.3fx%.3f)",
				i, len(got.Lines), got.Width, got.Height, len(want.Lines), want.Width, want.Height)
		}
	}

	// Verify DocLayout parallel cold EnsureWindow on 72 paragraphs.
	var b strings.Builder
	for i := range 72 {
		fmt.Fprintf(&b, "Paragraph %02d: mixed 中文段落 formatting and multi-line English prose that wraps inside 420 DIPs.\n", i)
	}
	src := NewSource(b.String())
	pDoc := Params{Style: Style{Size: 13, LineHeight: 1.4}, Width: 420}
	docPar := NewDocLayout(sys, pDoc, src)
	docSeq := NewDocLayout(seq, pDoc, NewSource(b.String()))

	docPar.EnsureWindow(0, 8000)
	docSeq.EnsureWindow(0, 8000)

	if docPar.ParagraphCount() != docSeq.ParagraphCount() || docPar.ShapedCount() == 0 {
		t.Fatalf("DocLayout counts mismatch: par=(%d/%d) seq=(%d/%d)",
			docPar.ShapedCount(), docPar.ParagraphCount(), docSeq.ShapedCount(), docSeq.ParagraphCount())
	}
	if docPar.TotalHeight() != docSeq.TotalHeight() {
		t.Fatalf("DocLayout TotalHeight mismatch: par=%.3f seq=%.3f", docPar.TotalHeight(), docSeq.TotalHeight())
	}
}

func TestPreLayoutBatchWorkerConfigRefreshAndParaShimRace(t *testing.T) {
	t.Parallel()
	sys := New()
	defer sys.closeEngine()

	// Warm affinity workers under initial language ("zh-Hans").
	sys.SetLanguage("zh-Hans")
	batch1 := make([]Params, 24)
	for i := range batch1 {
		batch1[i] = Params{
			Text:  fmt.Sprintf("直骨 %02d sample text", i),
			Style: Style{Size: 24},
		}
	}
	sys.PreLayoutBatch(batch1)

	seqHans := New()
	defer seqHans.closeEngine()
	seqHans.SetLanguage("zh-Hans")
	wantHans := seqHans.Layout(batch1[0])

	gotHans := sys.Layout(batch1[0])
	if len(gotHans.Lines) != len(wantHans.Lines) || gotHans.Width != wantHans.Width {
		t.Fatalf("initial zh-Hans batch mismatch: got %.3f want %.3f", gotHans.Width, wantHans.Width)
	}

	// Change language, UI family, and font rendering on the parent System.
	sys.SetLanguage("ja")
	sys.SetUIFamily("EtchTestUIFamily")
	sys.SetFontRendering(AntialiasGray, HintingSlight, SubpixelRGB)

	// Re-run PreLayoutBatch on the same params (cleared by SetLanguage) and verify workers immediately pick up new config.
	sys.PreLayoutBatch(batch1)

	seqJa := New()
	defer seqJa.closeEngine()
	seqJa.SetLanguage("ja")
	seqJa.SetUIFamily("EtchTestUIFamily")
	seqJa.SetFontRendering(AntialiasGray, HintingSlight, SubpixelRGB)
	wantJa := seqJa.Layout(batch1[0])

	gotJa := sys.Layout(batch1[0])
	if len(gotJa.Lines) != len(wantJa.Lines) || len(gotJa.Lines[0].Glyphs) != len(wantJa.Lines[0].Glyphs) {
		t.Fatalf("post-SetLanguage ja batch glyph count mismatch: got %d want %d", len(gotJa.Lines[0].Glyphs), len(wantJa.Lines[0].Glyphs))
	}
	for i := range wantJa.Lines[0].Glyphs {
		if gotJa.Lines[0].Glyphs[i].ID != wantJa.Lines[0].Glyphs[i].ID {
			t.Fatalf("post-SetLanguage ja glyph[%d] ID mismatch: got %d want %d (stale worker config?)",
				i, gotJa.Lines[0].Glyphs[i].ID, wantJa.Lines[0].Glyphs[i].ID)
		}
	}

	// Verify all allocated affinity workers reflect the updated configuration.
	sys.workerMu.Lock()
	for i, w := range sys.workers {
		if w == nil {
			continue
		}
		w.mu.Lock()
		wLang, wUI, wHasRen, wRen := w.lang, w.uiFamily, w.hasRendering, w.rendering
		w.mu.Unlock()
		if wLang != "ja" || wUI != "EtchTestUIFamily" || !wHasRen ||
			wRen != (FontRendering{Antialias: AntialiasGray, Hinting: HintingSlight, Subpixels: SubpixelRGB}) {
			sys.workerMu.Unlock()
			t.Fatalf("worker[%d] stale config: lang=%q uiFamily=%q hasRen=%v ren=%+v", i, wLang, wUI, wHasRen, wRen)
		}
	}
	sys.workerMu.Unlock()

	// Verify DocLayout parallel preShapeParagraphs picks up SetLanguage immediately as well.
	var sb strings.Builder
	for i := range 72 {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "直骨 %02d paragraph text", i)
	}
	docText := sb.String()
	docPar := NewDocLayout(sys, Params{Style: Style{Size: 24}}, NewSource(docText))
	docSeq := NewDocLayout(seqJa, Params{Style: Style{Size: 24}}, NewSource(docText))
	docPar.EnsureWindow(0, 8000)
	docSeq.EnsureWindow(0, 8000)
	lp0 := docPar.ParagraphLines(0)
	ls0 := docSeq.ParagraphLines(0)
	if len(lp0) == 0 || len(ls0) == 0 || len(lp0[0].Glyphs) != len(ls0[0].Glyphs) {
		t.Fatalf("DocLayout post-SetLanguage line mismatch: par=%d seq=%d", len(lp0), len(ls0))
	}
	for i := range ls0[0].Glyphs {
		if lp0[0].Glyphs[i].ID != ls0[0].Glyphs[i].ID {
			t.Fatalf("DocLayout post-SetLanguage glyph[%d] mismatch: got %d want %d", i, lp0[0].Glyphs[i].ID, ls0[0].Glyphs[i].ID)
		}
	}

	// Verify concurrent SetLanguage + DocLayout.paraShim (with ParagraphStyler) + PreLayoutBatch is race-free under -race.
	dl := NewDocLayout(sys, Params{Style: Style{Size: 14}, Width: 300}, NewSource("Line one\nLine two\nLine three"))
	dl.SetParagraphStyler(func(paraIdx int, paraText string) ParagraphStyle {
		return ParagraphStyle{Style: Style{Size: 14}}
	})
	dl.EnsureWindow(0, 200)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		langs := []string{"ja", "zh-Hans", "ko", ""}
		for i := range 40 {
			sys.SetLanguage(langs[i%len(langs)])
			sys.SetUIFamily(fmt.Sprintf("UI-%d", i%3))
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 40 {
			dl.InvalidateParagraphs(0, 1)
			_, _, _ = dl.CaretAt(CaretPosition{Index: i % 5})
		}
	}()
	go func() {
		defer wg.Done()
		for range 10 {
			sys.PreLayoutBatch(batch1)
		}
	}()
	wg.Wait()
}

// TXTCORE-11: verify endFrame and Forget maintain batch workers outside s.mu
// without deadlocking against concurrent PreLayoutBatch/Layout calls.
func TestBatchWorkersEndFrameAndForgetConcurrentNoDeadlock(t *testing.T) {
	t.Parallel()
	sys := New()
	defer sys.closeEngine()

	batch := make([]Params, 32)
	for i := range batch {
		batch[i] = Params{
			Text:  fmt.Sprintf("Worker maintenance row %02d with wrapping text", i),
			Style: Style{Size: float32(12 + i%6)},
			Width: 160,
		}
	}
	sys.PreLayoutBatch(batch)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 20 {
			sys.endFrame()
		}
	}()
	go func() {
		defer wg.Done()
		for range 10 {
			sys.Forget()
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 20 {
			sys.PreLayoutBatch(batch)
			_ = sys.Layout(batch[i%len(batch)])
		}
	}()
	wg.Wait()
}
