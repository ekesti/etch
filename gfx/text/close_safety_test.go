package text

import (
	"fmt"
	"sync"
	"testing"
)

func TestSystemMethodsSafeAfterCloseEngine(t *testing.T) {
	t.Parallel()

	checkSystem := func(t *testing.T, nonConcurrent bool) {
		t.Helper()
		s := New()
		if nonConcurrent {
			s.mu.Lock()
			e := s.engine()
			s.concurrentRaster = false
			s.engBox.Store(&engineBox{e: e, concurrent: false})
			s.mu.Unlock()
		}

		p := Params{Text: "Hello world", Style: Style{Size: 14}, Width: 200}
		lay := s.Layout(p)
		if lay == nil || len(lay.Lines) == 0 || len(lay.Lines[0].Glyphs) == 0 {
			t.Fatal("expected initial layout before CloseEngine")
		}
		g := lay.Lines[0].Glyphs[0]
		f := g.Font
		if f == nil {
			t.Fatal("expected non-nil Font before CloseEngine")
		}
		img := s.rasterGlyph(f, g.ID, 2, 0, 0, false)

		colorFont := &Font{Size: 14, colorState: fontColorEmoji}
		dl := NewDocLayout(s, Params{Style: Style{Size: 14}, Width: 200}, NewSource("Line 1\nLine 2"))

		// CloseEngine twice (must be idempotent).
		s.closeEngine()
		s.closeEngine()

		// All raster, join, layout, metrics, font, and batch methods must return safe zero values without panicking.
		if got := s.Baseline(10.5); got != 0 {
			t.Fatalf("Baseline after CloseEngine = %v, want 0", got)
		}
		s.lock()
		if got := s.baselineLocked(10.5); got != 0 {
			s.unlock()
			t.Fatalf("baselineLocked after CloseEngine = %v, want 0", got)
		}
		if got := s.glyphBatchLocked(f, g.ID, 2, 0, 0, false); got.OK {
			s.unlock()
			t.Fatalf("glyphBatchLocked after CloseEngine returned OK=true")
		}
		if got := s.glyphRetainedBatchLocked(f, g.ID, 2, 0, false); got.OK {
			s.unlock()
			t.Fatalf("glyphRetainedBatchLocked after CloseEngine returned OK=true")
		}
		s.unlock()

		if s.joinsGlyphs() {
			t.Fatalf("joinsGlyphs after CloseEngine = true, want false")
		}
		if got := s.Origin(f, 2, 12.25, true); got != 12.25 {
			t.Fatalf("Origin after CloseEngine = %v, want 12.25", got)
		}
		if tp := s.textParams(); tp != (textParams{}) {
			t.Fatalf("textParams after CloseEngine = %+v, want zero", tp)
		}
		if _, _, w, h, pix := s.GlyphBitmap(f, g.ID, 2, 0, 0); w != 0 || h != 0 || pix != nil {
			t.Fatalf("GlyphBitmap after CloseEngine = (%d,%d,%v), want zero", w, h, pix)
		}
		if _, _, w, h, pix := s.GlyphBitmap(f, g.ID, 2, 0, 2); w != 0 || h != 0 || pix != nil {
			t.Fatalf("GlyphBitmap(stroke) after CloseEngine = (%d,%d,%v), want zero", w, h, pix)
		}
		if _, _, w, h, pix, ok := s.ColorGlyphBitmap(colorFont, g.ID, 2); ok || w != 0 || h != 0 || pix != nil {
			t.Fatalf("ColorGlyphBitmap after CloseEngine = (%d,%d,%v,%v), want zero", w, h, pix, ok)
		}
		if got := s.rasterGlyph(f, g.ID, 2, 0, 0, false); got.OK {
			t.Fatalf("rasterGlyph after CloseEngine returned OK=true")
		}
		if got := s.strokeGlyph(f, g.ID, 2, 0, 0, false, 2); got.OK {
			t.Fatalf("strokeGlyph after CloseEngine returned OK=true")
		}
		if got := s.shadowGlyph(f, g.ID, 2, 0, 0, false, 2); got.OK {
			t.Fatalf("shadowGlyph after CloseEngine returned OK=true")
		}
		if got := s.glyphRetained(f, g.ID, 2, 0, false); got.OK {
			t.Fatalf("glyphRetained after CloseEngine returned OK=true")
		}
		if got := s.glyphRun(f, []uint32{g.ID}, []float32{0}, 2, 0, false); got.OK {
			t.Fatalf("glyphRun after CloseEngine returned OK=true")
		}
		if got := s.glyphRunRetained(f, []uint32{g.ID}, []float32{0}, 2, 0, false); got.OK {
			t.Fatalf("glyphRunRetained after CloseEngine returned OK=true")
		}
		if s.shares(img, 0, 0, img, 0, 0) {
			t.Fatalf("shares after CloseEngine = true, want false")
		}
		if got := s.mask(1, func() (int, int, []byte) { return 2, 2, []byte{1, 1, 1, 1} }); got.OK {
			t.Fatalf("mask after CloseEngine returned OK=true")
		}
		if got := s.tryMask(2, func() (int, int, []byte) { return 2, 2, []byte{1, 1, 1, 1} }); got.OK {
			t.Fatalf("tryMask after CloseEngine returned OK=true")
		}
		if got := s.maskRetained(3, func() (int, int, []byte) { return 2, 2, []byte{1, 1, 1, 1} }); got.OK {
			t.Fatalf("maskRetained after CloseEngine returned OK=true")
		}
		s.unkeep([]uint64{1, 2, 3})

		if got := s.Layout(p); got != nil {
			t.Fatalf("Layout after CloseEngine = %v, want nil", got)
		}
		if got := s.LayoutFrom(lay, p); got != nil {
			t.Fatalf("LayoutFrom after CloseEngine = %v, want nil", got)
		}
		if got := s.Shape(p); got != nil {
			t.Fatalf("Shape after CloseEngine = %v, want nil", got)
		}
		if w, h, b, _ := s.Measure(p); w != 0 || h != 0 || b != 0 {
			t.Fatalf("Measure after CloseEngine = (%v,%v,%v), want zero", w, h, b)
		}
		if minW, maxW := s.IntrinsicWidths(p); minW != 0 || maxW != 0 {
			t.Fatalf("IntrinsicWidths after CloseEngine = (%v,%v), want zero", minW, maxW)
		}
		if a, d, lh := s.Metrics(Style{Size: 14}); a != 0 || d != 0 || lh != 0 {
			t.Fatalf("Metrics after CloseEngine = (%v,%v,%v), want zero", a, d, lh)
		}
		if ch := s.CapHeight(Style{Size: 14}); ch != 0 {
			t.Fatalf("CapHeight after CloseEngine = %v, want 0", ch)
		}
		if st := s.Decorate(lay, 0, 0, len(lay.Lines[0].Glyphs), 0, 0, 2, Underline, LineStyle{}); st != nil {
			t.Fatalf("Decorate after CloseEngine = %v, want nil", st)
		}
		if st := s.decoratedLocal(lay, 0, 0, len(lay.Lines[0].Glyphs), 2, Underline, LineStyle{}); st != nil {
			t.Fatalf("decoratedLocal after CloseEngine = %v, want nil", st)
		}
		if fams := s.FontFamilies(); fams != nil {
			t.Fatalf("FontFamilies after CloseEngine = %v, want nil", fams)
		}
		if err := s.RegisterFont(nil, "ignored"); err == nil {
			t.Fatalf("RegisterFont after CloseEngine returned nil error")
		}
		if s.ConcurrentShaping() {
			t.Fatalf("ConcurrentShaping after CloseEngine = true, want false")
		}

		batch := make([]Params, 20)
		for i := range batch {
			batch[i] = Params{Text: fmt.Sprintf("item %d", i), Style: Style{Size: 12}}
		}
		s.PreLayoutBatch(batch)
		s.Preload()
		s.SetLanguage("ja")
		_ = s.Language()
		s.SetUIFamily("TestFamily")
		s.SetFontRendering(AntialiasGray, HintingSlight, SubpixelRGB)
		s.SetLayoutTTL(10)
		s.reuse()
		s.Forget()
		s.beginFrame()
		s.endFrame()
		s.ReleaseShaping()
		s.TrimMemory()
		_ = s.Generation()
		_ = s.LayoutsMade()
		_ = s.repackEpoch()
		_ = s.transientUses()
		_ = s.full()
		s.makeRoom()

		// DocLayout backed by a closed System must also not panic.
		dl.EnsureWindow(0, 200)
		_ = dl.ParagraphLines(0)
		_ = dl.MaterializeLayout()

		// Confirm engine was never recreated after CloseEngine.
		s.mu.Lock()
		leaked := s.eng != nil
		s.mu.Unlock()
		if leaked {
			t.Fatal("CloseEngine invariant violated: engine was recreated after close")
		}
	}

	t.Run("default", func(t *testing.T) { checkSystem(t, false) })
	t.Run("non-concurrent", func(t *testing.T) { checkSystem(t, true) })
}

func TestSystemConcurrentCloseEngineRace(t *testing.T) {
	t.Parallel()
	for iter := range 4 {
		s := New()
		p := Params{Text: fmt.Sprintf("Race check %d", iter), Style: Style{Size: 14}}
		lay := s.Layout(p)
		if lay == nil || len(lay.Lines) == 0 || len(lay.Lines[0].Glyphs) == 0 {
			s.closeEngine()
			t.Fatal("expected initial layout")
		}
		g := lay.Lines[0].Glyphs[0]
		f := g.Font
		colorFont := &Font{Size: 14, colorState: fontColorEmoji}

		var wg sync.WaitGroup
		start := make(chan struct{})
		for worker := range 4 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				<-start
				for j := range 20 {
					_ = s.Baseline(float32(j) + 0.5)
					_ = s.joinsGlyphs()
					_ = s.Origin(f, 2, float32(j)*0.25, j%2 == 0)
					_ = s.textParams()
					_, _, _, _, _ = s.GlyphBitmap(f, g.ID, 2, 0, float32(j%2))
					_, _, _, _, _, _ = s.ColorGlyphBitmap(colorFont, g.ID, 2)
					_ = s.rasterGlyph(f, g.ID, 2, float32(j)*0.25, 0, false)
					_ = s.strokeGlyph(f, g.ID, 2, float32(j)*0.25, 0, false, 1.5)
					_ = s.shadowGlyph(f, g.ID, 2, float32(j)*0.25, 0, false, 1.5)
					_ = s.glyphRetained(f, g.ID, 2, 0, false)
					_ = s.glyphRun(f, []uint32{g.ID}, []float32{0}, 2, 0, false)
					_ = s.glyphRunRetained(f, []uint32{g.ID}, []float32{0}, 2, 0, false)
					_ = s.Layout(Params{Text: fmt.Sprintf("w%d-%d", id, j), Style: Style{Size: 13}})
					_, _, _, _ = s.Measure(p)
					_, _, _ = s.Metrics(Style{Size: 13})
					_ = s.Decorate(lay, 0, 0, 1, 0, 0, 2, Underline, LineStyle{})
				}
			}(worker)
		}

		close(start)
		s.closeEngine()
		wg.Wait()
	}
}

func TestSharedCloseIsSafeNoOp(t *testing.T) {
	s := Shared()
	s.Close()
	lay := s.Layout(Params{Text: "Shared stays alive", Style: Style{Size: 14}, Width: 200})
	if lay == nil || len(lay.Lines) == 0 || len(lay.Lines[0].Glyphs) == 0 {
		t.Fatal("Shared().Close() corrupted the shared text system")
	}
}
