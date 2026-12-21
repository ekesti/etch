package rt_test

import (
	"image"
	"sync"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
)

func TestRasterizeSVG(t *testing.T) {
	t.Parallel()
	if got := rt.RasterizeSVG(nil, 32, 2, svg.DrawOptions{}); got != nil {
		t.Fatalf("RasterizeSVG(nil) = %v, want nil", got)
	}
	doc := svg.MustParse([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="1" y="1" width="5" height="5" fill="currentColor"/></svg>`))
	if got := rt.RasterizeSVG(doc, 0, 2, svg.DrawOptions{}); got != nil {
		t.Fatalf("RasterizeSVG(px=0) = %v, want nil", got)
	}

	// Solid fill + resize across pixel sizes with zero bleed.
	img16 := rt.RasterizeSVG(doc, 16, 1, svg.DrawOptions{CurrentColor: [4]float32{0.2, 0.4, 0.8, 1}})
	if img16 == nil || img16.Bounds().Dx() != 16 || img16.Bounds().Dy() != 16 {
		t.Fatalf("img16 bounds = %v, want 16x16", img16)
	}
	if px := img16.NRGBAAt(3, 3); px.A < 240 || px.B < 180 {
		t.Fatalf("img16 (3,3) = %+v, want opaque blue", px)
	}
	if px := img16.NRGBAAt(12, 12); px.A != 0 {
		t.Fatalf("img16 (12,12) = %+v, want transparent", px)
	}

	// Gradient SVG + different size/scale.
	gradDoc := svg.MustParse([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#ff0000"/><stop offset="1" stop-color="#00ff00"/></linearGradient></defs><rect x="8" y="8" width="6" height="6" fill="url(#g)"/></svg>`))
	img32 := rt.RasterizeSVG(gradDoc, 32, 2, svg.DrawOptions{})
	if img32 == nil || img32.Bounds().Dx() != 32 || img32.Bounds().Dy() != 32 {
		t.Fatalf("img32 bounds = %v, want 32x32", img32)
	}
	if px := img32.NRGBAAt(5, 5); px.A != 0 {
		t.Fatalf("img32 (5,5) = %+v, want transparent (zero bleed from previous rasterization)", px)
	}
	if px := img32.NRGBAAt(22, 22); px.A < 240 {
		t.Fatalf("img32 (22,22) = %+v, want opaque gradient pixel", px)
	}

	// Concurrent calls across sizes.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				_ = rt.RasterizeSVG(doc, 32, 2, svg.DrawOptions{})
			} else {
				_ = rt.RasterizeSVG(gradDoc, 24, 1.5, svg.DrawOptions{})
			}
		}(i)
	}
	wg.Wait()
}

func makeStrokedClockDoc() *svg.Doc {
	st := svg.StrokeStyle{Width: 2, MiterLimit: 4, Cap: svg.CapRound, Join: svg.JoinRound}
	return svg.NewDoc(24, 24,
		svg.StrokeOp(svg.WrapPath(svg.CirclePath(12, 12, 10)), st, svg.CurrentColorPaint()),
		svg.StrokeOp(svg.WrapPath(svg.MustParsePath("M12 6v6l4 2")), st, svg.CurrentColorPaint()),
	)
}

func countLitPixels(img *image.NRGBA) int {
	n := 0
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] > 16 {
			n++
		}
	}
	return n
}

func TestRasterizeSVGProgrammaticParityAndStrokeWidth(t *testing.T) {
	t.Parallel()
	progDoc := makeStrokedClockDoc()
	xmlDoc := svg.MustParseBasic([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/></svg>`))

	col := [4]float32{0.9, 0.2, 0.3, 1}
	imgProg := rt.RasterizeSVG(progDoc, 48, 2, svg.DrawOptions{CurrentColor: col})
	imgXML := rt.RasterizeSVG(xmlDoc, 48, 2, svg.DrawOptions{CurrentColor: col})
	if len(imgProg.Pix) != len(imgXML.Pix) {
		t.Fatalf("pixel length mismatch: %d vs %d", len(imgProg.Pix), len(imgXML.Pix))
	}
	for i := range imgProg.Pix {
		if imgProg.Pix[i] != imgXML.Pix[i] {
			t.Fatalf("pixel byte %d differs between programmatic and XML doc: %d vs %d", i, imgProg.Pix[i], imgXML.Pix[i])
		}
	}

	// Optical StrokeWidth overrides produce strictly increasing pixel coverage.
	imgThin := rt.RasterizeSVG(progDoc, 48, 2, svg.DrawOptions{CurrentColor: col, StrokeWidth: 1.25})
	imgMed := rt.RasterizeSVG(progDoc, 48, 2, svg.DrawOptions{CurrentColor: col, StrokeWidth: 2.0})
	imgThick := rt.RasterizeSVG(progDoc, 48, 2, svg.DrawOptions{CurrentColor: col, StrokeWidth: 3.0})
	cThin, cMed, cThick := countLitPixels(imgThin), countLitPixels(imgMed), countLitPixels(imgThick)
	if !(cThin > 0 && cThin < cMed && cMed < cThick) {
		t.Fatalf("expected strictly increasing lit pixels for StrokeWidth 1.25/2.0/3.0, got %d / %d / %d", cThin, cMed, cThick)
	}

	// Concurrent RasterizeSVG across widths and sizes.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := []float32{1.25, 1.5, 2.0, 2.5}[i%4]
			sz := []int{24, 32, 48}[i%3]
			img := rt.RasterizeSVG(progDoc, sz, 2, svg.DrawOptions{CurrentColor: col, StrokeWidth: w})
			if countLitPixels(img) == 0 {
				t.Errorf("empty rasterized output for w=%v sz=%d", w, sz)
			}
		}(i)
	}
	wg.Wait()
}

func TestEmitSVGStrokeCacheZeroAllocs(t *testing.T) {
	doc := makeStrokedClockDoc()
	var store rt.SceneStore
	var txn *rt.SceneTxn
	enc := rt.NewEncoder()
	curveTbl := scene.NewCurveTable()

	opts := svg.DrawOptions{
		CurrentColor: [4]float32{1, 1, 1, 1},
		StrokeWidth:  1.5,
	}
	sizes := []geom.RectF{
		{W: 16, H: 16},
		{W: 20, H: 20},
		{W: 24, H: 24},
		{W: 48, H: 48},
	}

	// Warm up encoder buffers, curve table, and Doc stroke cache across sizes.
	for range 2 {
		txn = store.BeginTxn(txn)
		txn.Gen, txn.LayoutWidth, txn.LayoutHeight, txn.Scale, txn.FullReplace = 1, 100, 100, 1, true
		enc.BeginScene(txn, true)
		enc.SetCurveTable(curveTbl)
		for _, r := range sizes {
			if n := rt.EmitSVG(enc, doc, r, 1, opts, nil); n != 2 {
				t.Fatalf("EmitSVG emitted %d curves, want 2", n)
			}
		}
		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.EndScene()
	}

	// Steady-state EmitSVG on cached stroked Doc must allocate 0 times.
	allocs := testing.AllocsPerRun(100, func() {
		txn = store.BeginTxn(txn)
		txn.Gen, txn.LayoutWidth, txn.LayoutHeight, txn.Scale, txn.FullReplace = 1, 100, 100, 1, true
		enc.BeginScene(txn, true)
		enc.SetCurveTable(curveTbl)
		for _, r := range sizes {
			rt.EmitSVG(enc, doc, r, 1, opts, nil)
		}
		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.EndScene()
	})
	if allocs > 0 {
		t.Fatalf("steady-state EmitSVG allocated %.2f times/run, want 0", allocs)
	}
}

func TestRasterizeSVGExpandedStrokeEdgeCases(t *testing.T) {
	t.Parallel()
	col := [4]float32{1, 1, 1, 1}
	st := svg.StrokeStyle{Width: 2, MiterLimit: 4, Cap: svg.CapRound, Join: svg.JoinRound}

	// 1. Normal circle (r=8 > hw=1): ring filled, center hollow.
	ringDoc := svg.NewDoc(24, 24, svg.StrokeOp(svg.WrapPath(svg.CirclePath(12, 12, 8)), st, svg.CurrentColorPaint()))
	ringImg := rt.RasterizeSVG(ringDoc, 48, 2, svg.DrawOptions{CurrentColor: col})
	if px := ringImg.NRGBAAt(24, 24); px.A != 0 {
		t.Fatalf("normal circle center = %+v, want hollow transparent", px)
	}
	if px := ringImg.NRGBAAt(40, 24); px.A < 240 {
		t.Fatalf("normal circle ring (40,24) = %+v, want opaque stroke", px)
	}

	// 2. Tiny circle (r=0.5 < hw=1): inner offset must NOT invert and punch a hole at center.
	tinyDoc := svg.NewDoc(24, 24, svg.StrokeOp(svg.WrapPath(svg.CirclePath(12, 12, 0.5)), st, svg.CurrentColorPaint()))
	tinyImg := rt.RasterizeSVG(tinyDoc, 48, 2, svg.DrawOptions{CurrentColor: col})
	if px := tinyImg.NRGBAAt(24, 24); px.A < 240 {
		t.Fatalf("tiny circle (r<hw) center = %+v, want solid opaque (no inverted inner hole)", px)
	}

	// 3. Thin closed pill (16x1 with stroke-width=2): interior must stay solid with no hole.
	thinDoc := svg.NewDoc(24, 24, svg.StrokeOp(svg.WrapPath(svg.RectPath(4, 11.5, 16, 1, 0, 0)), st, svg.CurrentColorPaint()))
	thinImg := rt.RasterizeSVG(thinDoc, 48, 2, svg.DrawOptions{CurrentColor: col})
	if px := thinImg.NRGBAAt(24, 24); px.A < 240 {
		t.Fatalf("thin closed rect (h<strokeWidth) center = %+v, want solid opaque", px)
	}

	// 4. Self-intersecting X / figure-8 stroke: crossing must stay solid under NonZero fill.
	crossDoc := svg.NewDoc(24, 24, svg.StrokeOp(svg.WrapPath(svg.MustParsePath("M 4 4 L 20 20 L 20 4 L 4 20 Z")), st, svg.CurrentColorPaint()))
	crossImg := rt.RasterizeSVG(crossDoc, 48, 2, svg.DrawOptions{CurrentColor: col})
	if px := crossImg.NRGBAAt(24, 24); px.A < 240 {
		t.Fatalf("self-intersecting crossing center = %+v, want solid opaque", px)
	}
}

func BenchmarkEmitSVGStrokedCached(b *testing.B) {
	doc := makeStrokedClockDoc()
	var store rt.SceneStore
	var txn *rt.SceneTxn
	enc := rt.NewEncoder()
	curveTbl := scene.NewCurveTable()
	opts := svg.DrawOptions{CurrentColor: [4]float32{1, 1, 1, 1}, StrokeWidth: 1.5}
	rect := geom.RectF{W: 24, H: 24}

	// Warm up stroke cache and CurveTable.
	txn = store.BeginTxn(txn)
	txn.Gen, txn.LayoutWidth, txn.LayoutHeight, txn.Scale, txn.FullReplace = 1, 100, 100, 1, true
	enc.BeginScene(txn, true)
	enc.SetCurveTable(curveTbl)
	rt.EmitSVG(enc, doc, rect, 1, opts, nil)
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		txn = store.BeginTxn(txn)
		txn.Gen, txn.LayoutWidth, txn.LayoutHeight, txn.Scale, txn.FullReplace = 1, 100, 100, 1, true
		enc.BeginScene(txn, true)
		enc.SetCurveTable(curveTbl)
		rt.EmitSVG(enc, doc, rect, 1, opts, nil)
		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.EndScene()
	}
}
