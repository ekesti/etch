package scene

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/geom"
)

func TestSelectCullModeRegimes(t *testing.T) {
	t.Parallel()
	tbdr := DefaultTBDRThresholds()
	imr := DefaultIMRThresholds()

	cases := []struct {
		name     string
		total    int
		vis      int
		dirty    float32
		pan      bool
		cfg      CullThresholds
		expected CullMode
	}{
		{"tbdr_partial_low", 100000, 1000, 0.001, false, tbdr, CullCPU},
		{"tbdr_partial_over", 100000, 1001, 0.05, false, tbdr, CullGPU},
		{"imr_partial_5k", 100000, 5000, 0.05, false, imr, CullCPU},
		{"imr_partial_over", 100000, 5001, 0.50, false, imr, CullGPU},
		{"full_small_total", 999, 999, 1.0, false, imr, CullCPU},
		{"full_small_vis", 100000, 999, 0.99, false, imr, CullCPU},
		{"full_large_gpu", 100000, 1000, 1.0, false, imr, CullGPU},
		{"full_threshold_gpu", 1000, 1000, 1.0, false, tbdr, CullGPU},
		{"pan_below_min", 255, 100, 0.001, true, imr, CullCPU},
		{"pan_at_min", 256, 1, 0.001, true, imr, CullGPU},
		{"pan_tbdr_high", 10000, 10, 0.001, true, tbdr, CullGPU},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SelectCullMode(tc.total, tc.vis, tc.dirty, tc.pan, tc.cfg)
			if got != tc.expected {
				t.Fatalf("SelectCullMode(%d, %d, %v, %v) = %v, want %v",
					tc.total, tc.vis, tc.dirty, tc.pan, got, tc.expected)
			}
		})
	}
}

func TestCPUDrawListBuilder(t *testing.T) {
	t.Parallel()
	var sc GPUScene
	xf2D := TransformGPUFrom2D(IdentityTransform(), 1, false)

	// 3D perspective front-facing transform centered at (200, 200).
	mFront := Translate3DMat4(200, 200, 0)
	mFront = MulMat4(mFront, PerspectiveMat4(600))
	mFront = MulMat4(mFront, RotateYMat4(30*math.Pi/180))
	xfPerspFront := TransformGPUFromMat4(mFront, 1, true)

	// 3D backface-culled transform (rotated 140 deg around Y -> det < 0).
	mBack := Translate3DMat4(200, 200, 0)
	mBack = MulMat4(mBack, PerspectiveMat4(600))
	mBack = MulMat4(mBack, RotateYMat4(140*math.Pi/180))
	xfPerspBack := TransformGPUFromMat4(mBack, 1, true)
	if xfPerspBack.FrontFacing != 0 {
		t.Fatalf("expected rotated-away transform to have FrontFacing=0")
	}

	sc.Transforms = []TransformGPU{xf2D, xfPerspFront, xfPerspBack}

	addRect := func(x0, y0, x1, y1 float32, xf uint16, flags ItemFlags, clip int32, bucket uint32) {
		sc.Items = append(sc.Items, Item{
			Geom:    [4]float32{x0, y0, x1 - x0, y1 - y0},
			Kind:    PackItemKind(KindRect, 0, 0),
			ClipIdx: clip,
			XFFlags: PackXFFlags(xf, flags),
		})
		sc.Bounds = append(sc.Bounds, CullBounds{
			LX0: x0, LY0: y0, LX1: x1, LY1: y1,
			XFFlags: PackXFFlags(xf, flags), GlyphCount: 1, PSOBucket: bucket,
		})
	}

	// Span 0 [0..4):
	addRect(10, 10, 60, 60, 0, FlagOpaqueRect, ClipNone, BucketUnified) // 0: visible, unclipped opaque
	addRect(20, 20, 70, 70, 0, FlagOpaqueRect, 0, BucketUnified)        // 1: visible, clipped opaque (Pass B only)
	addRect(500, 500, 540, 540, 0, FlagOpaqueRect, ClipNone, 0)         // 2: outside dirty rect
	addRect(0, 0, 40, 40, 2, FlagOpaqueRect, ClipNone, BucketUnified)   // 3: backface culled

	// Span 1 [4..5): completely culled off-viewport
	addRect(2000, 2000, 2050, 2050, 0, FlagOpaqueRect, ClipNone, BucketUnified) // 4

	// Span 2 [5..7): 3D perspective + BucketCurve
	addRect(-20, -20, 20, 20, 1, FlagOpaqueRect, ClipNone, BucketUnified) // 5: 3D front-facing opaque
	addRect(-10, -10, 30, 30, 1, 0, ClipNone, BucketCurve)                // 6: 3D front-facing curve bucket

	sc.Spans = []SpanDesc{
		{FirstItem: 0, ItemCount: 4},
		{FirstItem: 4, ItemCount: 1},
		{FirstItem: 5, ItemCount: 2},
	}

	vp := geom.RectF{X: 0, Y: 0, W: 800, H: 600}
	dirty := []geom.RectF{{X: 0, Y: 0, W: 300, H: 300}}
	var builder CPUDrawListBuilder
	var dl CPUDrawList
	builder.Build(&sc, dirty, vp, &dl)

	// OpaqueIndices: 0 and 5 (1 is clipped, 2 misses dirty, 3 backface culled, 4 offscreen, 6 not opaque)
	if len(dl.OpaqueIndices) != 2 || dl.OpaqueIndices[0] != 0 || dl.OpaqueIndices[1] != 5 {
		t.Fatalf("OpaqueIndices = %v, want [0 5]", dl.OpaqueIndices)
	}
	// DrawIndices: 0, 1, 5, 6
	wantDraw := []uint32{0, 1, 5, 6}
	if len(dl.DrawIndices) != len(wantDraw) {
		t.Fatalf("DrawIndices = %v, want %v", dl.DrawIndices, wantDraw)
	}
	for i, w := range wantDraw {
		if dl.DrawIndices[i] != w {
			t.Fatalf("DrawIndices[%d] = %d, want %d", i, dl.DrawIndices[i], w)
		}
	}
	// Buckets must stay scoped per-span so LayerOp barriers cannot merge Span 0 & Span 2:
	// Span 0 -> BucketUnified[0..2), Span 1 -> empty, Span 2 -> BucketUnified[2..3) + BucketCurve[3..4)
	if len(dl.Buckets) != 3 ||
		dl.Buckets[0] != (DrawBucket{PSOBucket: BucketUnified, FirstIdx: 0, Count: 2}) ||
		dl.Buckets[1] != (DrawBucket{PSOBucket: BucketUnified, FirstIdx: 2, Count: 1}) ||
		dl.Buckets[2] != (DrawBucket{PSOBucket: BucketCurve, FirstIdx: 3, Count: 1}) {
		t.Fatalf("Buckets = %+v", dl.Buckets)
	}
	// Spans: 3 spans matching sc.Spans
	if len(dl.Spans) != 3 {
		t.Fatalf("len(Spans) = %d, want 3", len(dl.Spans))
	}
	if dl.Spans[0].OpaqueStart != 0 || dl.Spans[0].OpaqueCount != 1 || dl.Spans[0].DrawStart != 0 || dl.Spans[0].DrawCount != 2 || dl.Spans[0].BucketStart != 0 || dl.Spans[0].BucketCount != 1 {
		t.Fatalf("Span[0] = %+v", dl.Spans[0])
	}
	if dl.Spans[1].OpaqueCount != 0 || dl.Spans[1].DrawCount != 0 || dl.Spans[1].BucketCount != 0 {
		t.Fatalf("Span[1] should be empty, got %+v", dl.Spans[1])
	}
	if dl.Spans[2].OpaqueStart != 1 || dl.Spans[2].OpaqueCount != 1 || dl.Spans[2].DrawStart != 2 || dl.Spans[2].DrawCount != 2 || dl.Spans[2].BucketStart != 1 || dl.Spans[2].BucketCount != 2 {
		t.Fatalf("Span[2] = %+v", dl.Spans[2])
	}
	if dl.Spans[0].ScreenBounds != (geom.RectF{X: 10, Y: 10, W: 60, H: 60}) {
		t.Fatalf("Span[0].ScreenBounds = %+v", dl.Spans[0].ScreenBounds)
	}

	// Single-bucket collapse & empty dirtyRects (full viewport)
	sc.Spans = nil
	sc.Bounds[6].PSOBucket = BucketUnified
	builder.Build(&sc, nil, vp, &dl)
	if len(dl.Buckets) != 1 || dl.Buckets[0].PSOBucket != BucketUnified || dl.Buckets[0].Count != 5 {
		t.Fatalf("expected 1 collapsed BucketUnified with count 5, got %+v", dl.Buckets)
	}
	if len(dl.Spans) != 1 || dl.Spans[0].DrawCount != 5 {
		t.Fatalf("expected 1 implicit span with 5 draws, got %+v", dl.Spans)
	}
}

func TestCPUDrawListBuilderSkipsTransparentParamColor(t *testing.T) {
	t.Parallel()
	var sc GPUScene
	sc.Transforms = []TransformGPU{TransformGPUFrom2D(IdentityTransform(), 1, false)}
	sc.Params = []ParamEntry{
		{},
		{Color: [4]float32{0, 0, 0, 0}},   // pid 1: transparent
		{Color: [4]float32{0.5, 0, 0, 0}}, // pid 2: additive premul (rgb > 0)
		{Color: [4]float32{0, 0, 1, 1}},   // pid 3: opaque blue
	}
	addItem := func(kind ItemKind, pid ParamID, flags ItemFlags, param [4]float32) {
		sc.Items = append(sc.Items, Item{
			Geom:    [4]float32{10, 10, 30, 30},
			Param:   param,
			Kind:    PackItemKind(kind, pid, 0),
			ClipIdx: ClipNone,
			XFFlags: PackXFFlags(0, flags),
		})
		sc.Bounds = append(sc.Bounds, CullBounds{
			LX0: 10, LY0: 10, LX1: 40, LY1: 40,
			XFFlags: PackXFFlags(0, flags), GlyphCount: 1, PSOBucket: BucketUnified,
		})
	}

	addItem(KindCurve, 1, FlagParamColor, [4]float32{})              // 0: transparent curve -> culled
	addItem(KindRect, 1, FlagParamColor, [4]float32{})               // 1: transparent borderless rect -> culled
	addItem(KindRect, 1, FlagParamColor, [4]float32{1, 1, 1, 1})     // 2: bordered rect -> kept
	addItem(KindBackdrop, 1, FlagParamColor, [4]float32{4, 0, 0, 0}) // 3: backdrop -> kept
	addItem(KindCurve, 2, FlagParamColor, [4]float32{})              // 4: additive premul curve -> kept
	addItem(KindCurve, 3, FlagParamColor, [4]float32{})              // 5: opaque curve -> kept

	vp := geom.RectF{X: 0, Y: 0, W: 100, H: 100}
	var builder CPUDrawListBuilder
	var dl CPUDrawList
	builder.Build(&sc, nil, vp, &dl)

	want := []uint32{2, 3, 4, 5}
	if len(dl.DrawIndices) != len(want) {
		t.Fatalf("DrawIndices = %v, want %v", dl.DrawIndices, want)
	}
	for i, w := range want {
		if dl.DrawIndices[i] != w {
			t.Fatalf("DrawIndices[%d] = %d, want %d", i, dl.DrawIndices[i], w)
		}
	}

	// Revealing pid 1 must restore items 0 and 1.
	sc.Params[1].Color = [4]float32{0.2, 0.4, 0.8, 1}
	builder.Build(&sc, nil, vp, &dl)
	if len(dl.DrawIndices) != 6 {
		t.Fatalf("DrawIndices after reveal = %v, want 6 items", dl.DrawIndices)
	}
}

func TestEmitGlyphRunChunksInvariants(t *testing.T) {
	t.Parallel()
	var sc GPUScene
	sc.Transforms = []TransformGPU{TransformGPUFrom2D(IdentityTransform(), 1, false)}
	sc.GlyphMetrics = []GlyphMetric{{W: 8, H: 14}, {W: 10, H: 14}}

	// 1) 35 glyphs on same line -> 16 + 16 + 3 = 3 chunks
	glyphs35 := make([]GlyphPosInput, 35)
	for i := range glyphs35 {
		glyphs35[i] = GlyphPosInput{X: float32(i) * 8, Y: 0, MetricIdx: 0, LineIdx: 0}
	}
	cnt := EmitGlyphRunChunks(&sc, glyphs35, 10, 20, [4]float32{1, 1, 1, 1}, 3, 0, ClipNone, 7, BucketUnified)
	if cnt != 3 || len(sc.Items) != 3 || len(sc.Glyphs) != 35 {
		t.Fatalf("got cnt=%d items=%d glyphs=%d, want 3/3/35", cnt, len(sc.Items), len(sc.Glyphs))
	}
	if sc.Bounds[0].GlyphCount != 16 || sc.Bounds[1].GlyphCount != 16 || sc.Bounds[2].GlyphCount != 3 {
		t.Fatalf("unexpected chunk counts: %d, %d, %d", sc.Bounds[0].GlyphCount, sc.Bounds[1].GlyphCount, sc.Bounds[2].GlyphCount)
	}
	if sc.Items[0].Geom[0] != 10 || sc.Items[0].Geom[1] != 20 || sc.Items[1].Geom[0] != 10+16*8 {
		t.Fatalf("unexpected chunk anchors: %v, %v", sc.Items[0].Geom, sc.Items[1].Geom)
	}
	// Verify tight bbox + SlugEarlyBreakPad on chunk 0: x in [10, 10 + 15*8 + 8], y in [20, 20 + 14]
	if sc.Bounds[0].LX0 != 10-SlugEarlyBreakPad || sc.Bounds[0].LX1 != 10+15*8+8+SlugEarlyBreakPad ||
		sc.Bounds[0].LY0 != 20-SlugEarlyBreakPad || sc.Bounds[0].LY1 != 20+14+SlugEarlyBreakPad {
		t.Fatalf("unexpected chunk 0 CullBounds: %+v", sc.Bounds[0])
	}

	// Verify CPUDrawListBuilder expands GlyphCount into DrawIndices
	var builder CPUDrawListBuilder
	var dl CPUDrawList
	builder.Build(&sc, nil, geom.RectF{X: 0, Y: 0, W: 1000, H: 500}, &dl)
	if len(dl.DrawIndices) != 35 || len(dl.OpaqueIndices) != 0 || len(dl.Buckets) != 1 || dl.Buckets[0].Count != 35 {
		t.Fatalf("GlyphRun draw expansion mismatch: draws=%d opq=%d buckets=%+v", len(dl.DrawIndices), len(dl.OpaqueIndices), dl.Buckets)
	}
	if dl.DrawIndices[15] != (0|(15<<20)) || dl.DrawIndices[16] != 1 {
		t.Fatalf("unexpected subIdx encoding at boundary: %x, %x", dl.DrawIndices[15], dl.DrawIndices[16])
	}

	// 2) Line-boundary split even when < 16 glyphs
	sc.Reset()
	sc.GlyphMetrics = []GlyphMetric{{W: 8, H: 14}}
	lineGlyphs := []GlyphPosInput{
		{X: 0, Y: 0, LineIdx: 0},
		{X: 8, Y: 0, LineIdx: 0},
		{X: 0, Y: 16, LineIdx: 1},
		{X: 8, Y: 16, LineIdx: 1},
		{X: 0, Y: 32, LineIdx: 2},
	}
	cnt = EmitGlyphRunChunks(&sc, lineGlyphs, 0, 0, [4]float32{1, 1, 1, 1}, 0, 0, ClipNone, 0, BucketUnified)
	if cnt != 3 || sc.Bounds[0].GlyphCount != 2 || sc.Bounds[1].GlyphCount != 2 || sc.Bounds[2].GlyphCount != 1 {
		t.Fatalf("line-boundary split failed: cnt=%d bounds=%+v", cnt, sc.Bounds)
	}

	// 3) |dx| > 2000 and |dy| > 2000 anti-overflow split (int16 12.4 safety)
	sc.Reset()
	sc.GlyphMetrics = []GlyphMetric{{W: 8, H: 14}}
	wideGlyphs := []GlyphPosInput{
		{X: 0, Y: 0, LineIdx: 0},
		{X: 1999.5, Y: 0, LineIdx: 0},    // |dx| = 1999.5 <= 2000 -> same chunk
		{X: 2001.0, Y: 0, LineIdx: 0},    // |dx| = 2001 > 2000 -> new chunk anchored at 2001
		{X: -100.0, Y: 0, LineIdx: 0},    // |dx| = 2101 > 2000 -> new chunk anchored at -100
		{X: -100.0, Y: 2050, LineIdx: 0}, // |dy| = 2050 > 2000 -> new chunk anchored at (-100, 2050)
	}
	cnt = EmitGlyphRunChunks(&sc, wideGlyphs, 0, 0, [4]float32{1, 1, 1, 1}, 0, 0, ClipNone, 0, BucketUnified)
	if cnt != 4 {
		t.Fatalf("anti-overflow split cnt = %d, want 4", cnt)
	}
	for i, gi := range sc.Glyphs {
		if gi.DXQ4 > 32000 || gi.DXQ4 < -32000 || gi.DYQ4 > 32000 || gi.DYQ4 < -32000 {
			t.Fatalf("GlyphInst[%d] out of safe 12.4 range: %+v", i, gi)
		}
	}
}

func TestCullAndGlyphRunZeroAllocs(t *testing.T) {
	var sc GPUScene
	sc.Transforms = []TransformGPU{TransformGPUFrom2D(IdentityTransform(), 1, false)}
	sc.GlyphMetrics = []GlyphMetric{{W: 8, H: 14}}
	glyphs := make([]GlyphPosInput, 35)
	for i := range glyphs {
		glyphs[i] = GlyphPosInput{X: float32(i) * 8, Y: 0}
	}
	EmitGlyphRunChunks(&sc, glyphs, 10, 20, [4]float32{1, 1, 1, 1}, 0, 0, ClipNone, 0, BucketUnified)

	allocsEmit := testing.AllocsPerRun(50, func() {
		sc.Items = sc.Items[:0]
		sc.Bounds = sc.Bounds[:0]
		sc.Glyphs = sc.Glyphs[:0]
		EmitGlyphRunChunks(&sc, glyphs, 10, 20, [4]float32{1, 1, 1, 1}, 0, 0, ClipNone, 0, BucketUnified)
	})
	if allocsEmit != 0 {
		t.Fatalf("warm EmitGlyphRunChunks allocs = %v, want 0", allocsEmit)
	}

	vp := geom.RectF{X: 0, Y: 0, W: 800, H: 600}
	dirty := []geom.RectF{{X: 0, Y: 0, W: 400, H: 400}}
	var builder CPUDrawListBuilder
	var dl CPUDrawList
	builder.Build(&sc, dirty, vp, &dl)

	allocsCull := testing.AllocsPerRun(50, func() {
		builder.Build(&sc, dirty, vp, &dl)
	})
	if allocsCull != 0 {
		t.Fatalf("warm CPUDrawListBuilder.Build allocs = %v, want 0", allocsCull)
	}
}

func TestCPUDrawListBuilderCullDomainsAndDirtyEmpty(t *testing.T) {
	var sc GPUScene
	sc.Transforms = []TransformGPU{TransformGPUFrom2D(IdentityTransform(), 1, false)}
	addRect := func(x0, y0, x1, y1 float32) {
		sc.Items = append(sc.Items, Item{
			Geom:    [4]float32{x0, y0, x1 - x0, y1 - y0},
			Kind:    PackItemKind(KindRect, 0, 0),
			ClipIdx: ClipNone,
			XFFlags: PackXFFlags(0, FlagOpaqueRect),
		})
		sc.Bounds = append(sc.Bounds, CullBounds{
			LX0: x0, LY0: y0, LX1: x1, LY1: y1,
			XFFlags: PackXFFlags(0, FlagOpaqueRect), GlyphCount: 1, PSOBucket: BucketUnified,
		})
	}
	// Span 0 (CullViewportDirty): inside main VP [0..100], outside dirty [200..220]
	addRect(10, 10, 40, 40) // 0
	// Span 1 (CullTargetROI): partially off-viewport [-40..20] AND outside main dirty!
	addRect(-35, 10, -5, 40)  // 1: inside target ROI [-40..60], outside main VP!
	addRect(500, 500, 520, 520) // 2: outside target ROI -> culled
	// Span 2 (CullNone): off-viewport [-500..-480], survives CullNone
	addRect(-500, -500, -480, -480) // 3

	sc.Spans = []SpanDesc{
		{FirstItem: 0, ItemCount: 1},
		{FirstItem: 1, ItemCount: 2},
		{FirstItem: 3, ItemCount: 1},
	}
	specs := []SpanCullSpec{
		{Domain: CullViewportDirty},
		{Domain: CullTargetROI, Rect: geom.RectF{X: -40, Y: 0, W: 100, H: 60}},
		{Domain: CullNone},
	}
	vp := geom.RectF{X: 0, Y: 0, W: 100, H: 100}
	var b CPUDrawListBuilder
	var dl CPUDrawList

	// DirtyEmpty culls Span 0 completely while preserving Span 1 (CullTargetROI) and Span 2 (CullNone).
	b.BuildWithDomains(&sc, nil, true, vp, specs, &dl)
	if len(dl.Spans) != 3 || dl.Spans[0].DrawCount != 0 || dl.Spans[1].DrawCount != 1 || dl.Spans[2].DrawCount != 1 {
		t.Fatalf("dirtyEmpty spans = %+v, want counts [0, 1, 1]", dl.Spans)
	}
	if len(dl.DrawIndices) != 2 || dl.DrawIndices[0] != 1 || dl.DrawIndices[1] != 3 {
		t.Fatalf("dirtyEmpty DrawIndices = %v, want [1 3]", dl.DrawIndices)
	}

	// Warm BuildWithDomains allocates 0 times.
	allocs := testing.AllocsPerRun(50, func() {
		b.BuildWithDomains(&sc, nil, true, vp, specs, &dl)
	})
	if allocs != 0 {
		t.Fatalf("warm BuildWithDomains allocs = %v, want 0", allocs)
	}
}

func BenchmarkCPUDrawListBuilder(b *testing.B) {
	const total = 100_000
	var sc GPUScene
	sc.Transforms = []TransformGPU{TransformGPUFrom2D(IdentityTransform(), 1, false)}
	sc.Items = make([]Item, total)
	sc.Bounds = make([]CullBounds, total)
	// Place 100k items in a 1000x100 grid of 10x10 rects; 0.1% dirty rect hits ~100 items.
	for i := range total {
		x := float32((i % 1000) * 10)
		y := float32((i / 1000) * 10)
		flags := ItemFlags(0)
		if i%2 == 0 {
			flags = FlagOpaqueRect
		}
		sc.Items[i] = Item{Geom: [4]float32{x, y, 10, 10}, ClipIdx: ClipNone, XFFlags: PackXFFlags(0, flags)}
		sc.Bounds[i] = CullBounds{LX0: x, LY0: y, LX1: x + 10, LY1: y + 10, XFFlags: PackXFFlags(0, flags), GlyphCount: 1}
	}
	vp := geom.RectF{X: 0, Y: 0, W: 10000, H: 1000}
	dirty := []geom.RectF{{X: 0, Y: 0, W: 100, H: 100}} // 0.1% of 10000x1000
	var builder CPUDrawListBuilder
	var dl CPUDrawList
	builder.Build(&sc, dirty, vp, &dl)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		builder.Build(&sc, dirty, vp, &dl)
	}
}

func BenchmarkEmitGlyphRunChunks(b *testing.B) {
	var sc GPUScene
	sc.GlyphMetrics = []GlyphMetric{{W: 8, H: 14}}
	glyphs := make([]GlyphPosInput, 256)
	for i := range glyphs {
		glyphs[i] = GlyphPosInput{X: float32(i%64) * 8, Y: float32(i/64) * 16, LineIdx: uint32(i / 64)}
	}
	EmitGlyphRunChunks(&sc, glyphs, 0, 0, [4]float32{1, 1, 1, 1}, 0, 0, ClipNone, 0, BucketUnified)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		sc.Items = sc.Items[:0]
		sc.Bounds = sc.Bounds[:0]
		sc.Glyphs = sc.Glyphs[:0]
		EmitGlyphRunChunks(&sc, glyphs, 0, 0, [4]float32{1, 1, 1, 1}, 0, 0, ClipNone, 0, BucketUnified)
	}
}
