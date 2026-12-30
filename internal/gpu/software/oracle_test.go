package software

import (
	"bytes"
	"math"
	"testing"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func rgbaAt(pix []byte, w, x, y int) [4]uint8 {
	off := (y*w + x) * 4
	return [4]uint8{pix[off], pix[off+1], pix[off+2], pix[off+3]}
}

func makeTestScene(w, h int, scale float32) *scene.GPUScene {
	return &scene.GPUScene{
		LayoutWidth:  float32(w) / scale,
		LayoutHeight: float32(h) / scale,
		Scale:        scale,
		Transforms:   []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), scale, false)},
	}
}

func packRadii4(tl, tr, br, bl uint8) float32 {
	return math.Float32frombits(uint32(tl) | uint32(tr)<<8 | uint32(br)<<16 | uint32(bl)<<24)
}

func TestOracleLifecycleAndCaps(t *testing.T) {
	t.Parallel()
	r := NewRenderer(0, 0, 1)
	if _, err := r.Render(nil, nil, gpu.Resources{}); err != gpu.ErrFrameSkipped {
		t.Fatalf("expected ErrFrameSkipped on 0x0, got %v", err)
	}
	if err := r.Resize(32, 24, 2); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}
	if r.BufferAge() != 0 {
		t.Fatalf("expected BufferAge=0 before render, got %d", r.BufferAge())
	}
	caps := r.Caps()
	if caps.Backend != gpu.BackendSoftware || !caps.SupportsComputeROIBlur || !caps.ExternalYCbCr || !caps.SubtreeExport || !caps.CustomShaders {
		t.Fatalf("unexpected caps: %+v", caps)
	}
	sc := makeTestScene(32, 24, 2)
	sc.ClearColor = [4]float32{0.2, 0.4, 0.6, 1.0}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render nil plan failed: %v", err)
	}
	if err := r.Present(); err != nil || r.BufferAge() != 1 {
		t.Fatalf("Present/BufferAge failed: err=%v age=%d", err, r.BufferAge())
	}
	buf := make([]byte, 32*24*4)
	stride, w, h, ok := r.Readback(buf)
	if !ok || stride != 32*4 || w != 32 || h != 24 {
		t.Fatalf("Readback failed: ok=%v %dx%d stride=%d", ok, w, h, stride)
	}
	if px := rgbaAt(buf, 32, 5, 5); px != [4]uint8{51, 102, 153, 255} {
		t.Fatalf("unexpected clear pixel: %v", px)
	}
	desc, ok := r.ExportOffscreenTexture()
	if !ok || desc.Kind != gpu.ExternalHandleSoftwareBuffer || desc.Width != 32 || desc.Height != 24 {
		t.Fatalf("ExportOffscreenTexture failed: ok=%v %+v", ok, desc)
	}
	r.SetResidency(gpu.ResidencyLowMemory)
	r.Destroy()
	if _, ok := r.ExportOffscreenTexture(); ok {
		t.Fatal("expected ExportOffscreenTexture=false after Destroy")
	}
}

func TestOracleRectVariantsAndParamColor(t *testing.T) {
	t.Parallel()
	const W, H = 160, 64
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	sc.Params = []scene.ParamEntry{
		{},
		{Color: [4]float32{0.0, 0.8, 0.2, 1.0}},
	}
	sc.Items = []scene.Item{
		// 0: 4-radii packed + squircle + param color + solid border
		{
			Geom: [4]float32{4, 4, 48, 48}, Param: [4]float32{3, 1, 0, 0},
			Kind:    scene.PackItemKind(scene.KindRect, 1, 0),
			ClipIdx: scene.ClipNone, Extra0: packRadii4(14, 4, 14, 4),
			XFFlags: scene.PackXFFlags(0, scene.FlagParamColor|scene.FlagRadii4Packed|scene.FlagSquircle),
		},
		// 1: bevel + dashed border
		{
			Geom: [4]float32{60, 4, 48, 48}, Color0: [4]float32{0.1, 0.2, 0.9, 1.0},
			Param:   [4]float32{4, 1, 1, 0},
			Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
			ClipIdx: scene.ClipNone, Extra0: 12,
			XFFlags: scene.PackXFFlags(0, scene.FlagBevel|scene.FlagBorderDashed),
		},
	}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	// Center of rect 0 uses Param[1] green
	if p := rgbaAt(pix, W, 28, 28); p[1] < 200 || p[0] > 5 {
		t.Fatalf("expected green param fill at rect 0 center, got %v", p)
	}
	// Corner (5, 5) clipped by large TL radius 14 -> empty
	if p := rgbaAt(pix, W, 5, 5); p[3] != 0 {
		t.Fatalf("expected rounded TL corner clipped at (5,5), got %v", p)
	}
	// Top-right corner has small radius 4 -> right edge border hits at (50, 15)
	if p := rgbaAt(pix, W, 50, 15); p[0] < 200 || p[1] > 30 {
		t.Fatalf("expected red border near TR small radius, got %v", p)
	}
	// Bevel corner on rect 1 at (61, 5) should be clipped out
	if p := rgbaAt(pix, W, 61, 5); p[3] != 0 {
		t.Fatalf("expected bevel corner clipped at (61,5), got %v", p)
	}
}

func TestOracleGradientsLinearRadialConicOklab(t *testing.T) {
	t.Parallel()
	const W, H = 160, 48
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	sc.GradStops = []scene.GradientStopGPU{
		{Color: scene.SRGBToOklab(1, 0, 0, 1), Offset: 0},
		{Color: scene.SRGBToOklab(0, 1, 0, 1), Offset: 0.5},
		{Color: scene.SRGBToOklab(0, 0, 1, 1), Offset: 1},
	}
	sc.Brushes = []scene.BrushGPU{
		{},
		{
			Kind: scene.BrushLinearGradient,
			P0:   [2]float32{2, 2}, P1: [2]float32{46, 46},
			Color0: [4]float32{1, 0, 0, 1}, Color1: [4]float32{0, 0, 1, 1},
		},
		{
			Kind: scene.BrushRadialGradient, Flags: scene.PackMultiStopBrushFlags(scene.BrushFlagInterpOKLab, 0, 3),
			P0: [2]float32{76, 24}, P1: [2]float32{0, 22},
		},
		{
			Kind: scene.BrushConicGradient,
			P0:   [2]float32{128, 24}, P1: [2]float32{0, 0},
			Color0: [4]float32{1, 1, 0, 1}, Color1: [4]float32{0, 0.5, 1, 1},
		},
	}
	sc.Items = []scene.Item{
		// 0: Linear 2-stop BrushGPU
		{
			Geom: [4]float32{2, 2, 44, 44},
			Kind: scene.PackItemKind(scene.KindGradient, 1, 0), ClipIdx: scene.ClipNone,
		},
		// 1: Radial Oklab multi-stop BrushGPU
		{
			Geom: [4]float32{54, 2, 44, 44},
			Kind: scene.PackItemKind(scene.KindGradient, 2, 0), ClipIdx: scene.ClipNone,
		},
		// 2: Conic 2-stop BrushGPU
		{
			Geom: [4]float32{106, 2, 44, 44},
			Kind: scene.PackItemKind(scene.KindGradient, 3, 0), ClipIdx: scene.ClipNone,
		},
	}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	if left, right := rgbaAt(pix, W, 4, 24), rgbaAt(pix, W, 43, 24); left[0] <= right[0] || right[2] <= left[2] {
		t.Fatalf("linear gradient mismatch: left=%v right=%v", left, right)
	}
	// Radial center is Oklab stop 0 (red), mid-ring is green, edge is blue
	if c, edge := rgbaAt(pix, W, 76, 24), rgbaAt(pix, W, 96, 24); c[0] < 200 || edge[2] < 180 {
		t.Fatalf("radial Oklab gradient mismatch: center=%v edge=%v", c, edge)
	}
	// Conic varies around center
	if a, b := rgbaAt(pix, W, 110, 24), rgbaAt(pix, W, 146, 24); a == b {
		t.Fatalf("conic gradient should vary across angle, both=%v", a)
	}
}

func TestOracleShadowsOutsetAndInset(t *testing.T) {
	t.Parallel()
	const W, H = 128, 64
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	sc.Items = []scene.Item{
		// Outset shadow
		{
			Geom: [4]float32{16, 16, 32, 32}, Color0: [4]float32{0, 0, 0, 1},
			Param: [4]float32{8, 0, 4, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone,
		},
		// Inset shadow
		{
			Geom: [4]float32{76, 16, 32, 32}, Color0: [4]float32{1, 0, 0, 1},
			Param: [4]float32{8, 2, 4, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(0, scene.FlagInsetShadow),
		},
	}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	if in, halo, far := rgbaAt(pix, W, 32, 32), rgbaAt(pix, W, 13, 32), rgbaAt(pix, W, 1, 1); in[3] <= halo[3] || halo[3] <= far[3] {
		t.Fatalf("outset shadow falloff wrong: in=%v halo=%v far=%v", in, halo, far)
	}
	if out, edge, center := rgbaAt(pix, W, 72, 32), rgbaAt(pix, W, 77, 32), rgbaAt(pix, W, 92, 32); out[3] != 0 || edge[0] <= center[0] {
		t.Fatalf("inset shadow wrong: out=%v edge=%v center=%v", out, edge, center)
	}
}

func TestOracle3DPerspectiveEarlyZAndBackfaceCull(t *testing.T) {
	t.Parallel()
	const W, H = 160, 120
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)

	mFront := scene.Translate3DMat4(80, 60, 0)
	mFront = scene.MulMat4(mFront, scene.PerspectiveMat4(400))
	mFront = scene.MulMat4(mFront, scene.RotateYMat4(35*math.Pi/180))
	xfFront := scene.TransformGPUFromMat4(mFront, 1, true)

	mBack := scene.Translate3DMat4(80, 60, 0)
	mBack = scene.MulMat4(mBack, scene.PerspectiveMat4(400))
	mBack = scene.MulMat4(mBack, scene.RotateYMat4(145*math.Pi/180))
	xfBack := scene.TransformGPUFromMat4(mBack, 1, true)
	if xfBack.FrontFacing != 0 {
		t.Fatalf("expected 145deg Y rotation to be backface culled")
	}

	sc.Transforms = append(sc.Transforms, xfFront, xfBack)
	sc.Items = []scene.Item{
		// 0: backmost large blue rect (will be occluded in center by item 1 Pass A!)
		{
			Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0, 0, 1, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
		},
		// 1: frontmost tilted 3D opaque green rect (Pass A writes z_A > z_B; Pass B must not self-occlude)
		{
			Geom: [4]float32{-40, -35, 80, 70}, Color0: [4]float32{0, 1, 0, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(1, scene.FlagOpaqueRect),
		},
		// 2: backface-culled red rect (must not draw)
		{
			Geom: [4]float32{-30, -30, 60, 60}, Color0: [4]float32{1, 0, 0, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(2, scene.FlagOpaqueRect),
		},
	}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	// Verify every interior pixel of the tilted 3D plane is pure green (0 self-occlusion holes!) and backface red never drew
	for y := 45; y < 75; y++ {
		for x := 60; x < 100; x++ {
			if p := rgbaAt(pix, W, x, y); p != [4]uint8{0, 255, 0, 255} {
				t.Fatalf("expected solid green without Early-Z self-occlusion at (%d,%d), got %v", x, y, p)
			}
		}
	}
	// Verify depth buffer recorded PassADepth(1, 3) at center (80,60), rejecting Pass B on inset interior
	wantZA := scene.PassADepth(1, 3)
	if got := r.depthBuf[60*W+80]; math.Abs(float64(got-wantZA)) > 1e-6 {
		t.Fatalf("depthBuf[center] = %v, want PassADepth(1,3)=%v", got, wantZA)
	}
	// Outer background remains blue
	if p := rgbaAt(pix, W, 5, 5); p != [4]uint8{0, 0, 255, 255} {
		t.Fatalf("expected blue background at (5,5), got %v", p)
	}
}

func TestOracleNestedClipNodeChain(t *testing.T) {
	t.Parallel()
	const W, H = 100, 100
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	mRot := scene.Translate3DMat4(50, 50, 0)
	mRot = scene.MulMat4(mRot, scene.RotateZMat4(45*math.Pi/180))
	sc.Transforms = append(sc.Transforms, scene.TransformGPUFromMat4(mRot, 1, false))
	sc.Clips = []scene.ClipNode{
		// 0: outer rotated squircle clip centered at (50,50)
		{Rect: [4]float32{-30, -30, 60, 60}, Radii: [4]float32{8, 8, 8, 8}, ParentIdx: scene.ClipNone, XFIdx: 1, Flags: uint32(scene.ClipFlagSquircle)},
		// 1: inner axis-aligned bevel clip
		{Rect: [4]float32{30, 30, 40, 40}, Radii: [4]float32{10, 10, 10, 10}, ParentIdx: 0, XFIdx: 0, Flags: uint32(scene.ClipFlagBevel)},
	}
	sc.Items = []scene.Item{
		{
			Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 0, 0, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: 1,
			XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
		},
	}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	if c := rgbaAt(pix, W, 50, 50); c != [4]uint8{255, 0, 0, 255} {
		t.Fatalf("expected red inside nested clip at center, got %v", c)
	}
	// (31,31) is clipped by inner bevel corner; (10,50) is outside inner clip
	if bv, out := rgbaAt(pix, W, 31, 31), rgbaAt(pix, W, 10, 50); bv[3] != 0 || out[3] != 0 {
		t.Fatalf("expected clipped outside nested clip: bevel=%v out=%v", bv, out)
	}
}

func TestOracleBezierAndSlugCurveNonZeroAndEvenOdd(t *testing.T) {
	t.Parallel()
	const W, H = 160, 80
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)

	ct := scene.NewCurveTable()
	addSquare := func(b *scene.CurveBuilder, x0, y0, x1, y1 float32, cw bool) {
		b.MoveTo(x0, y0)
		if cw {
			b.LineTo(x1, y0)
			b.LineTo(x1, y1)
			b.LineTo(x0, y1)
		} else {
			b.LineTo(x0, y1)
			b.LineTo(x1, y1)
			b.LineTo(x1, y0)
		}
		b.Close()
	}
	// Both outer and inner squares share CW winding: NonZero fills hole (winding=2), EvenOdd cuts hole (winding%2=0)!
	shapeID, _, ok := ct.Intern(1, true, func(b *scene.CurveBuilder) {
		addSquare(b, 10, 10, 60, 60, true)
		addSquare(b, 25, 25, 45, 45, true)
	})
	if !ok {
		t.Fatal("CurveTable.Intern failed")
	}
	shapeEO, _, ok := ct.Intern(2, true, func(b *scene.CurveBuilder) {
		addSquare(b, 80, 10, 130, 60, true)
		addSquare(b, 95, 25, 115, 45, true)
	})
	if !ok {
		t.Fatal("CurveTable.Intern EO failed")
	}
	sc.CurveShapes, sc.CurveBands, sc.CurveIndices, sc.CurveSegs = ct.Shapes(), ct.Bands(), ct.Indices(), ct.Segs()
	sc.Items = []scene.Item{
		{Geom: [4]float32{10, 10, 50, 50}, Color0: [4]float32{0, 1, 0, 1}, Param: [4]float32{math.Float32frombits(uint32(shapeID))}, Kind: scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone},
		{Geom: [4]float32{80, 10, 50, 50}, Color0: [4]float32{0, 0, 1, 1}, Param: [4]float32{math.Float32frombits(uint32(shapeEO))}, Kind: scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagCurveEvenOdd)},
		// Quadratic bezier stroke across bottom
		{Geom: [4]float32{10, 72, 80, 62}, Param: [4]float32{150, 72, 2.5, 0}, Color0: [4]float32{1, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindBezier, 0, 0), ClipIdx: scene.ClipNone},
	}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	// NonZero hole (35,35) is filled green; EvenOdd hole (105,35) is empty, while ring (85,35) is blue
	if p := rgbaAt(pix, W, 35, 35); p[1] < 240 {
		t.Fatalf("expected NonZero concentric square filled at (35,35), got %v", p)
	}
	if ring, hole := rgbaAt(pix, W, 85, 35), rgbaAt(pix, W, 105, 35); ring[2] < 240 || hole[3] != 0 {
		t.Fatalf("EvenOdd ring/hole mismatch: ring=%v hole=%v", ring, hole)
	}
	// Bezier midpoint at t=0.5: x = 0.25*10 + 0.5*80 + 0.25*150 = 80, y = 0.25*72 + 0.5*62 + 0.25*72 = 67
	if bz := rgbaAt(pix, W, 80, 67); bz[0] < 240 || bz[1] < 240 {
		t.Fatalf("expected yellow bezier stroke at midpoint (80,67), got %v", bz)
	}
}

func TestOracleGlyphAndGlyphRun8B(t *testing.T) {
	t.Parallel()
	const W, H = 96, 48
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 2})
	colorAtlas := atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 64, MaxPageSize: 64, MaxPages: 2})

	ms, ok := maskAtlas.Alloc(8, 8, 1)
	if !ok {
		t.Fatal("maskAtlas.Alloc failed")
	}
	maskPix := make([]byte, 8*8)
	for i := range maskPix {
		maskPix[i] = 128 // linear mask coverage; platform rasterizers handle stem darkening
	}
	maskAtlas.Put(ms, maskPix, 8)

	cs, ok := colorAtlas.Alloc(8, 8, 1)
	if !ok {
		t.Fatal("colorAtlas.Alloc failed")
	}
	colorPix := make([]byte, 8*8*4)
	for i := 0; i < len(colorPix); i += 4 {
		colorPix[i+0], colorPix[i+1], colorPix[i+2], colorPix[i+3] = 240, 120, 30, 255
	}
	colorAtlas.Put(cs, colorPix, 32)

	sc.GlyphMetrics = []scene.GlyphMetric{
		{U0: float32(ms.X) / 64, V0: float32(ms.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(ms.Page), AtlasKind: uint32(scene.AtlasMask)},
		{U0: float32(cs.X) / 64, V0: float32(cs.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(cs.Page), AtlasKind: uint32(scene.AtlasColor)},
	}
	// Standalone KindGlyph at (4,4) + GlyphRun_8B at (20,20) with 1 grayscale + 1 color emoji
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{4, 4, 8, 8}, Color0: [4]float32{1, 1, 1, 1},
		Param: [4]float32{sc.GlyphMetrics[0].U0, sc.GlyphMetrics[0].V0, sc.GlyphMetrics[0].DU, sc.GlyphMetrics[0].DV},
		Kind:  scene.PackItemKind(scene.KindGlyph, 0, uint8(scene.AtlasMask)), ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 4, LY0: 4, LX1: 12, LY1: 12, GlyphCount: 1})
	scene.EmitGlyphRunChunks(sc, []scene.GlyphPosInput{
		{X: 0, Y: 0, MetricIdx: 0},
		{X: 14, Y: 0, MetricIdx: 1, Flags: uint16(scene.FlagColorEmoji)},
	}, 20, 20, [4]float32{1, 1, 1, 1}, 0, 0, scene.ClipNone, 0, scene.BucketUnified)

	res := gpu.Resources{MaskAtlas: maskAtlas, ColorAtlas: colorAtlas}
	if _, err := r.Render(sc, nil, res); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	wantCov := uint8(128)
	if g0 := rgbaAt(pix, W, 8, 8); g0[3] < wantCov-2 || g0[3] > wantCov+2 {
		t.Fatalf("linear KindGlyph alpha = %d, want ~%d", g0[3], wantCov)
	}
	if g1 := rgbaAt(pix, W, 24, 24); g1[3] < wantCov-2 || g1[3] > wantCov+2 {
		t.Fatalf("linear GlyphRun[0] alpha = %d, want ~%d", g1[3], wantCov)
	}
	if em := rgbaAt(pix, W, 38, 24); em != [4]uint8{240, 120, 30, 255} {
		t.Fatalf("color emoji GlyphRun[1] = %v, want [240 120 30 255]", em)
	}
}

func TestOracleImageCacheAndNV12ExternalTexture(t *testing.T) {
	t.Parallel()
	const W, H = 96, 48
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)

	ic := gpu.NewImageCache(64 * 1024)
	bgra := make([]byte, 16*16*4)
	for i := 0; i < len(bgra); i += 4 {
		bgra[i+0], bgra[i+1], bgra[i+2], bgra[i+3] = 250, 20, 10, 255 // B=250, G=20, R=10 -> RGBA (10,20,250,255)
	}
	imgH, ok := ic.AllocHandle(16, 16, 64, gpu.FormatBGRA8Premul, bgra)
	if !ok {
		t.Fatal("AllocHandle failed")
	}

	tr := gpu.NewTextureRegistry()
	// NV12 8x8 YCbCrBT709 Limited pure red (Y~63, Cb~102, Cr~240)
	yPlane := make([]byte, 8*8)
	for i := range yPlane {
		yPlane[i] = 63
	}
	uvPlane := make([]byte, 4*4*2)
	for i := 0; i < len(uvPlane); i += 2 {
		uvPlane[i+0], uvPlane[i+1] = 102, 240
	}
	texH, ok := tr.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 8, Height: 8,
		Format: gpu.TexFormatNV12, ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
		CPUPixels: yPlane, CPUStride: 8, CPUChroma: uvPlane, CPUChromaStride: 8,
	})
	if !ok {
		t.Fatal("TextureRegistry.Register NV12 failed")
	}

	sc.Items = []scene.Item{
		{Geom: [4]float32{4, 4, 16, 16}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.ImageID(imgH)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagFilterNearest)},
		{Geom: [4]float32{30, 4, 16, 16}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(texH)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex)},
	}
	res := gpu.Resources{Images: ic, Textures: tr}
	if _, err := r.Render(sc, nil, res); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	if p := rgbaAt(pix, W, 12, 12); p != [4]uint8{10, 20, 250, 255} {
		t.Fatalf("BGRA8 ImageCache mismatch: got %v", p)
	}
	if p := rgbaAt(pix, W, 38, 12); p[0] < 220 || p[1] > 40 || p[2] > 40 || p[3] != 255 {
		t.Fatalf("NV12 BT709 Cr-saturated pixel expected reddish, got %v", p)
	}
}

func TestOracleAll21BlendModesColorFilterAndSlugMasks(t *testing.T) {
	t.Parallel()
	const W, H = 64, 64
	ct := scene.NewCurveTable()
	shapeID, _, ok := ct.Intern(9, true, func(b *scene.CurveBuilder) {
		b.MoveTo(16, 16)
		b.LineTo(48, 16)
		b.LineTo(48, 48)
		b.LineTo(16, 48)
		b.Close()
	})
	if !ok {
		t.Fatal("CurveTable.Intern failed")
	}

	// Test both TBDRMemoryless (Metal) and IMRL2Scratch (Vulkan) RDG lowering across all 21 BlendModes!
	capsList := []gpu.Caps{
		{Backend: gpu.BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: 4},
		{Backend: gpu.BackendVulkan, IMRScratchBudgetBytes: gpu.DefaultIMRScratchBudgetBytes},
	}
	for _, caps := range capsList {
		r := NewRenderer(W, H, 1)
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		for mode := scene.BlendNormal; mode <= scene.BlendPlusLighter; mode++ {
			sc := makeTestScene(W, H, 1)
			sc.Items = []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.2, 0.4, 0.7, 0.8}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				{Geom: [4]float32{8, 8, 48, 48}, Color0: [4]float32{0.6, 0.3, 0.1, 0.7}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			}
			sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}, {FirstItem: 1, ItemCount: 1}}
			sc.LayerOps = []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: mode, Opacity: 0.9, ColorFilter: [4]float32{0.8, 0.2, 0.05, 1}, Bounds: geom.RectF{W: W, H: H}},
				{Kind: scene.LayerOpPop, SpanIdx: 2},
			}
			comp.Compile(sc, caps, scene.CullCPU, geom.RectF{W: W, H: H}, &plan)
			if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
				t.Fatalf("caps=%v mode=%d Render failed: %v", caps.Backend, mode, err)
			}
			got := rgbaAt(r.Pixels(), W, 32, 32)
			// Verify valid premul RGB <= A and matches evalBlendMode directly
			if int(got[0]) > int(got[3])+1 || int(got[1]) > int(got[3])+1 || int(got[2]) > int(got[3])+1 {
				t.Fatalf("mode=%d invalid premul pixel %v", mode, got)
			}
			sr, sg, sb := applyColorFilterPremul(0.6*0.9, 0.3*0.9, 0.1*0.9, 0.7*0.9, [4]float32{0.8, 0.2, 0.05, 1})
			or, og, ob, oa := evalBlendMode(mode, sr, sg, sb, 0.7*0.9, 0.2, 0.4, 0.7, 0.8)
			if absInt(int(got[0])-int(toUint8(or))) > 2 || absInt(int(got[3])-int(toUint8(oa))) > 2 {
				t.Fatalf("caps=%v mode=%d pixel=%v want=(%d,%d,%d,%d)", caps.Backend, mode, got, toUint8(or), toUint8(og), toUint8(ob), toUint8(oa))
			}
		}
	}

	// Test all 3 MaskModes (MaskAlpha, MaskLuminance, MaskInvertedAlpha) with Slug curve mask!
	for _, mm := range []scene.MaskMode{scene.MaskAlpha, scene.MaskLuminance, scene.MaskInvertedAlpha} {
		r := NewRenderer(W, H, 1)
		sc := makeTestScene(W, H, 1)
		sc.CurveShapes, sc.CurveBands, sc.CurveIndices, sc.CurveSegs = ct.Shapes(), ct.Bands(), ct.Indices(), ct.Segs()
		sc.Items = []scene.Item{
			// Span 0 (mask): Slug square [16..48] with lum ~ 0.5
			{Geom: [4]float32{16, 16, 32, 32}, Color0: [4]float32{0.5, 0.5, 0.5, 1.0}, Param: [4]float32{math.Float32frombits(uint32(shapeID))}, Kind: scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone},
			// Span 1 (content): full-screen red
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}, {FirstItem: 1, ItemCount: 1}}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Blend: scene.BlendNormal, Opacity: 1, Bounds: geom.RectF{W: W, H: H}},
			{Kind: scene.LayerOpMaskBegin, SpanIdx: 0, Mask: mm, Opacity: 1, Bounds: geom.RectF{W: W, H: H}},
			{Kind: scene.LayerOpMaskEnd, SpanIdx: 1},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		}
		if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
			t.Fatal(err)
		}
		inside := rgbaAt(r.Pixels(), W, 32, 32)
		outside := rgbaAt(r.Pixels(), W, 4, 4)
		switch mm {
		case scene.MaskAlpha:
			if inside[0] < 245 || outside[3] != 0 {
				t.Fatalf("MaskAlpha mismatch: inside=%v outside=%v", inside, outside)
			}
		case scene.MaskLuminance:
			if inside[0] < 120 || inside[0] > 136 || outside[3] != 0 {
				t.Fatalf("MaskLuminance mismatch: inside=%v outside=%v", inside, outside)
			}
		case scene.MaskInvertedAlpha:
			if inside[3] != 0 || outside[0] < 245 {
				t.Fatalf("MaskInvertedAlpha mismatch: inside=%v outside=%v", inside, outside)
			}
		}
	}
}

func TestOracleEffectPadBackdropScatterExportAndCustom(t *testing.T) {
	t.Parallel()
	const W, H = 128, 96
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)

	mr := gpu.NewMaterialRegistry()
	matH, ok := mr.Register(gpu.MaterialDesc{
		Name: "tint_u", BlendMode: gpu.MaterialBlendAdd,
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
			return [4]float32{in.U0[0] * in.UV[0], in.U1[1], in.U2[2], 1}
		},
	})
	if !ok {
		t.Fatal("MaterialRegistry.Register failed")
	}
	sc.Params = []scene.ParamEntry{{}, {Color: [4]float32{0, 0.25, 0, 1}, Scalars: [4]float32{0, 0, 0.5, 0}}}
	sc.Items = []scene.Item{
		// 0: placeholder replaced by ScatterPatch!
		{Geom: [4]float32{0, 0, 40, 96}, Color0: [4]float32{0, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// 1: white bar right inside the EffectPad apron [36..44] around backdrop [40..80]!
		{Geom: [4]float32{32, 16, 10, 64}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// 2: KindBackdrop sampling coalesced ROI blur [40..80] with EffectPad=8
		{Geom: [4]float32{40, 16, 40, 64}, Color0: [4]float32{0, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone, Extra0: 6},
		// 3: KindCustom additive shader at [88..120]
		{Geom: [4]float32{88, 16, 32, 64}, Param: [4]float32{0.5, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindCustom, 1, 0), ClipIdx: scene.ClipNone},
	}
	sc.Bounds = []scene.CullBounds{
		{LX0: 0, LY0: 0, LX1: 40, LY1: 96},
		{LX0: 32, LY0: 16, LX1: 42, LY1: 80},
		{LX0: 40, LY0: 16, LX1: 80, LY1: 80},
		{LX0: 88, LY0: 16, LX1: 120, LY1: 80, PSOBucket: scene.PackCustomRef(gpu.MaterialID(matH), 0)},
	}
	patched0 := scene.Item{Geom: [4]float32{0, 0, 32, 96}, Color0: [4]float32{0, 0, 0.5, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone}
	sc.Items[0] = patched0
	sc.Bounds[0] = scene.CullBounds{LX0: 0, LY0: 0, LX1: 32, LY1: 96}
	sc.Patches = []scene.PatchRec{{
		Slot: 0, Flags: uint32(scene.PatchItem),
		Item: patched0,
	}}
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 2},
		{FirstItem: 2, ItemCount: 1},
		{FirstItem: 3, ItemCount: 1},
	}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpBackdrop, SpanIdx: 1, EffectPad: 8, BlurRadius: 10, Bounds: geom.RectF{X: 40, Y: 16, W: 40, H: 64}},
		{Kind: scene.LayerOpExport, SpanIdx: 2, ExportID: 42, Bounds: geom.RectF{X: 40, Y: 16, W: 40, H: 64}},
	}
	res := gpu.Resources{Materials: mr}
	stats, err := r.Render(sc, nil, res)
	if err != nil {
		t.Fatal(err)
	}
	if stats.BlurPasses != 1 || stats.CustomDraws != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if sc.Items[0].Color0[2] != 0.5 {
		t.Fatal("Render unexpectedly mutated caller's sc.Items")
	}
	if p := rgbaAt(r.Pixels(), W, 10, 10); p[2] < 120 {
		t.Fatalf("ScatterPatch blue rect expected at (10,10), got %v", p)
	}
	// Backdrop edge at x=43 receives blurred white glow from apron bar x=[32..42]
	if bd := rgbaAt(r.Pixels(), W, 43, 48); bd[0] < 10 {
		t.Fatalf("expected EffectPad apron blur bleed at x=43, got %v", bd)
	}
	// ExportLayer ReadbackExportPass(42)
	expBuf := make([]byte, 40*64*4)
	stride, ew, eh, ok := r.ReadbackExportPass(42, expBuf)
	if !ok || stride != 40*4 || ew != 40 || eh != 64 {
		t.Fatalf("ReadbackExportPass failed: ok=%v %dx%d stride=%d", ok, ew, eh, stride)
	}
	if ep, mainP := rgbaAt(expBuf, 40, 3, 32), rgbaAt(r.Pixels(), W, 43, 48); ep != mainP {
		t.Fatalf("ExportLayer pixel %v != main framebuffer %v", ep, mainP)
	}
	if _, ok := r.ExportPassTexture(42); !ok {
		t.Fatal("ExportPassTexture(42) failed")
	}
	// Custom shader additive pixel at (104, 48)
	if cp := rgbaAt(r.Pixels(), W, 104, 48); cp[1] < 50 || cp[2] < 120 {
		t.Fatalf("KindCustom output mismatch: %v", cp)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestOracleSinglePatchAuthorityDoesNotReapplyPatches(t *testing.T) {
	t.Parallel()
	const W, H = 32, 32
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	sc.Items = []scene.Item{
		{Geom: [4]float32{0, 0, 32, 32}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
	}
	// Stale/mirror PatchRec with red; CPU pool sc.Items (green) must remain authoritative.
	sc.Patches = []scene.PatchRec{{
		Slot:  0,
		Flags: uint32(scene.PatchItem),
		Item:  scene.Item{Geom: [4]float32{0, 0, 32, 32}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
	}}
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	if p := rgbaAt(r.Pixels(), W, 16, 16); p != [4]uint8{0, 255, 0, 255} {
		t.Fatalf("expected authoritative sc.Items green pixel, got %v", p)
	}
}

func TestOracleSubpixelGlyphRGBBlending(t *testing.T) {
	t.Parallel()
	const W, H = 64, 32
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	// Fill opaque white background.
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 1, 1, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
	})

	colorAtlas := atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 32, MaxPageSize: 32, MaxPages: 1})
	cs, ok := colorAtlas.Alloc(6, 6, 1)
	if !ok {
		t.Fatal("colorAtlas.Alloc failed")
	}
	// Distinct R, G, B subpixel coverages: R=204 (0.8), G=102 (0.4), B=51 (0.2), Mean=119.
	subPix := make([]byte, 6*6*4)
	for i := 0; i < len(subPix); i += 4 {
		subPix[i+0], subPix[i+1], subPix[i+2], subPix[i+3] = 204, 102, 51, 119
	}
	colorAtlas.Put(cs, subPix, 6*4)

	sc.GlyphMetrics = []scene.GlyphMetric{
		{U0: float32(cs.X) / 32, V0: float32(cs.Y) / 32, DU: 6.0 / 32, DV: 6.0 / 32, W: 6, H: 6, Page: uint32(cs.Page), AtlasKind: uint32(scene.AtlasColor)},
	}
	// Black ink over white bg with per-channel RGB subpixel coverage:
	// dst = 0*cov + 1*(1-cov) = (0.2, 0.6, 0.8) -> (51, 153, 204).
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{4, 4, 6, 6}, Color0: [4]float32{0, 0, 0, 1},
		Param:   [4]float32{sc.GlyphMetrics[0].U0, sc.GlyphMetrics[0].V0, sc.GlyphMetrics[0].DU, sc.GlyphMetrics[0].DV},
		Kind:    scene.PackItemKind(scene.KindGlyph, 0, uint8(scene.AtlasColor)),
		ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagSubpixel),
	})
	// Same subpixel glyph inside a KindGlyphRun at (20, 4).
	scene.EmitGlyphRunChunks(sc, []scene.GlyphPosInput{
		{X: 0, Y: 0, MetricIdx: 0, Flags: uint16(scene.FlagSubpixel)},
	}, 20, 4, [4]float32{0, 0, 0, 1}, 0, 0, scene.ClipNone, 0, scene.BucketUnified)

	if _, err := r.Render(sc, nil, gpu.Resources{ColorAtlas: colorAtlas}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	for _, pt := range [][2]int{{7, 7}, {23, 7}} {
		got := rgbaAt(pix, W, pt[0], pt[1])
		if absInt(int(got[0])-51) > 2 || absInt(int(got[1])-153) > 2 || absInt(int(got[2])-204) > 2 || got[3] != 255 {
			t.Fatalf("subpixel blend at (%d,%d) = %v, want ~(51,153,204,255)", pt[0], pt[1], got)
		}
	}
}

func TestOracleLowDPICurveRGSSAndThinStemContrast(t *testing.T) {
	t.Parallel()
	const W, H = 48, 32
	r := NewRenderer(W, H, 1)
	sc := makeTestScene(W, H, 1)
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 1, 1, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
	})
	ct := scene.NewCurveTable()
	// 0.65px-thick horizontal bar (like a 16px NewCMMath arrow shaft at 1x DPI) positioned off pixel center.
	shapeID, bbox, ok := ct.Intern(77, true, func(b *scene.CurveBuilder) {
		b.MoveTo(4, 10.1)
		b.LineTo(24, 10.1)
		b.LineTo(24, 10.75)
		b.LineTo(4, 10.75)
		b.Close()
	})
	if !ok {
		t.Fatal("CurveTable.Intern failed")
	}
	sc.CurveShapes, sc.CurveBands, sc.CurveIndices, sc.CurveSegs = ct.Shapes(), ct.Bands(), ct.Indices(), ct.Segs()
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{bbox[0], bbox[1], bbox[2] - bbox[0], bbox[3] - bbox[1]}, Color0: [4]float32{0, 0, 0, 1},
		Param: [4]float32{math.Float32frombits(uint32(shapeID))}, Kind: scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone,
	})
	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	pix := r.Pixels()
	for x := 6; x <= 22; x++ {
		p := rgbaAt(pix, W, x, 10)
		// Thin 0.65px dark stroke must be clearly darkened (well below white 255) and uniform along x.
		if p[0] > 110 {
			t.Fatalf("thin 1x DPI curve stroke too faint at (%d,10): got %v, want R <= 110", x, p)
		}
	}
}

func TestOracleI420MatchesNV12AndColorMatrices(t *testing.T) {
	t.Parallel()
	const W, H = 64, 48
	const texW, texH = 9, 7
	cw, ch := gpu.ChromaSize420(texW, texH) // 5x4

	yStride := texW + 3
	uvStrideI420 := cw + 2
	uvStrideNV12 := cw*2 + 4

	yPlane := make([]byte, texH*yStride)
	uPlane := make([]byte, ch*uvStrideI420)
	vPlane := make([]byte, ch*uvStrideI420)
	nv12UV := make([]byte, ch*uvStrideNV12)
	for y := range texH {
		for x := range texW {
			yPlane[y*yStride+x] = uint8(32 + (x*19+y*23)%180)
		}
	}
	for y := range ch {
		for x := range cw {
			u := uint8(80 + (x*29+y*17)%110)
			v := uint8(90 + (x*13+y*31)%120)
			uPlane[y*uvStrideI420+x] = u
			vPlane[y*uvStrideI420+x] = v
			nv12UV[y*uvStrideNV12+x*2+0] = u
			nv12UV[y*uvStrideNV12+x*2+1] = v
		}
	}

	for _, nearest := range []bool{false, true} {
		tr := gpu.NewTextureRegistry()
		hNV12, ok := tr.Register(gpu.ExternalTextureDesc{
			Kind: gpu.ExternalHandleSoftwareBuffer, Width: texW, Height: texH,
			Format: gpu.TexFormatNV12, ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
			CPUPixels: yPlane, CPUStride: yStride, CPUChroma: nv12UV, CPUChromaStride: uvStrideNV12,
		})
		if !ok {
			t.Fatal("Register NV12 failed")
		}
		hI420, ok := tr.Register(gpu.ExternalTextureDesc{
			Kind: gpu.ExternalHandleSoftwareBuffer, Width: texW, Height: texH,
			Format: gpu.TexFormatI420, ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
			CPUPixels: yPlane, CPUStride: yStride, CPUChroma: uPlane, CPUChromaV: vPlane, CPUChromaStride: uvStrideI420,
		})
		if !ok {
			t.Fatal("Register I420 failed")
		}
		var flags scene.ItemFlags = scene.FlagExternalTex
		if nearest {
			flags |= scene.FlagFilterNearest
		}
		renderTex := func(id uint16) []byte {
			r := NewRenderer(W, H, 1)
			sc := makeTestScene(W, H, 1)
			sc.Items = []scene.Item{{
				Geom: [4]float32{4, 4, 54, 40}, Color0: [4]float32{1, 1, 1, 1},
				Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(id), 0), ClipIdx: scene.ClipNone,
				XFFlags: scene.PackXFFlags(0, flags),
			}}
			if _, err := r.Render(sc, nil, gpu.Resources{Textures: tr}); err != nil {
				t.Fatal(err)
			}
			return bytes.Clone(r.Pixels())
		}
		nvPix := renderTex(gpu.TextureID(hNV12))
		i420Pix := renderTex(gpu.TextureID(hI420))
		if !bytes.Equal(nvPix, i420Pix) {
			t.Fatalf("nearest=%v: I420 output differs from equivalent NV12", nearest)
		}
	}

	// Sanity check BT601/BT709/BT2020 x Limited/Full and short CPUChromaV validation.
	for _, cs := range []gpu.YCbCrColorSpace{gpu.YCbCrBT601, gpu.YCbCrBT709, gpu.YCbCrBT2020} {
		for _, rng := range []gpu.YCbCrRange{gpu.YCbCrRangeLimited, gpu.YCbCrRangeFull} {
			tr := gpu.NewTextureRegistry()
			// Y=16, U=128, V=128 -> black in limited, ~16 dark grey in full.
			yP := make([]byte, 4*4)
			uP := make([]byte, 2*2)
			vP := make([]byte, 2*2)
			for i := range yP {
				yP[i] = 16
			}
			for i := range uP {
				uP[i], vP[i] = 128, 128
			}
			h, _ := tr.Register(gpu.ExternalTextureDesc{
				Kind: gpu.ExternalHandleSoftwareBuffer, Width: 4, Height: 4,
				Format: gpu.TexFormatI420, ColorSpace: cs, Range: rng,
				CPUPixels: yP, CPUChroma: uP, CPUChromaV: vP,
			})
			r := NewRenderer(16, 16, 1)
			sc := makeTestScene(16, 16, 1)
			sc.Items = []scene.Item{{
				Geom: [4]float32{0, 0, 16, 16}, Color0: [4]float32{1, 1, 1, 1},
				Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(h)), 0), ClipIdx: scene.ClipNone,
				XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
			}}
			if _, err := r.Render(sc, nil, gpu.Resources{Textures: tr}); err != nil {
				t.Fatal(err)
			}
			px := rgbaAt(r.Pixels(), 16, 8, 8)
			if rng == gpu.YCbCrRangeLimited {
				if px != [4]uint8{0, 0, 0, 255} {
					t.Fatalf("cs=%v limited Y=16 got %v, want black", cs, px)
				}
			} else if absInt(int(px[0])-16) > 2 || absInt(int(px[1])-16) > 2 || absInt(int(px[2])-16) > 2 || px[3] != 255 {
				t.Fatalf("cs=%v full Y=16 got %v, want ~16 grey", cs, px)
			}
		}
	}
	// Verify BT601 / BT709 / BT2020 color matrices produce distinct, expected saturated pixels.
	sampleSolidI420 := func(yV, uV, vV uint8, cs gpu.YCbCrColorSpace, rng gpu.YCbCrRange) [4]uint8 {
		tr := gpu.NewTextureRegistry()
		yP := make([]byte, 4*4)
		uP := make([]byte, 2*2)
		vP := make([]byte, 2*2)
		for i := range yP {
			yP[i] = yV
		}
		for i := range uP {
			uP[i], vP[i] = uV, vV
		}
		h, _ := tr.Register(gpu.ExternalTextureDesc{
			Kind: gpu.ExternalHandleSoftwareBuffer, Width: 4, Height: 4,
			Format: gpu.TexFormatI420, ColorSpace: cs, Range: rng,
			CPUPixels: yP, CPUChroma: uP, CPUChromaV: vP,
		})
		r := NewRenderer(16, 16, 1)
		sc := makeTestScene(16, 16, 1)
		sc.Items = []scene.Item{{
			Geom: [4]float32{0, 0, 16, 16}, Color0: [4]float32{1, 1, 1, 1},
			Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(h)), 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
		}}
		if _, err := r.Render(sc, nil, gpu.Resources{Textures: tr}); err != nil {
			t.Fatal(err)
		}
		return rgbaAt(r.Pixels(), 16, 8, 8)
	}
	p601 := sampleSolidI420(140, 80, 200, gpu.YCbCrBT601, gpu.YCbCrRangeLimited)
	p709 := sampleSolidI420(140, 80, 200, gpu.YCbCrBT709, gpu.YCbCrRangeLimited)
	p2020 := sampleSolidI420(140, 80, 200, gpu.YCbCrBT2020, gpu.YCbCrRangeLimited)
	if p601 == p709 || p709 == p2020 || p601 == p2020 {
		t.Fatalf("expected distinct BT601/BT709/BT2020 outputs, got 601=%v 709=%v 2020=%v", p601, p709, p2020)
	}

	// Short CPUChromaV must fail validation cleanly without drawing or panicking.
	trShort := gpu.NewTextureRegistry()
	hBad, _ := trShort.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 4, Height: 4,
		Format: gpu.TexFormatI420, CPUPixels: make([]byte, 16), CPUChroma: make([]byte, 4), CPUChromaV: make([]byte, 2),
	})
	rBad := NewRenderer(16, 16, 1)
	scBad := makeTestScene(16, 16, 1)
	scBad.Items = []scene.Item{{
		Geom: [4]float32{0, 0, 16, 16}, Color0: [4]float32{1, 1, 1, 1},
		Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(hBad)), 0), ClipIdx: scene.ClipNone,
		XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
	}}
	if _, err := rBad.Render(scBad, nil, gpu.Resources{Textures: trShort}); err != nil {
		t.Fatal(err)
	}
	if px := rgbaAt(rBad.Pixels(), 16, 8, 8); px != [4]uint8{0, 0, 0, 0} {
		t.Fatalf("expected invalid I420 to skip sampling, got %v", px)
	}
}

func TestOracleSDFAOTParity(t *testing.T) {
	t.Parallel()
	// Reference Go evaluation of the AOT WGSL prelude's _etch_sd_rounded_box4_ext.
	evalAOT := func(px, py, bx, by float32, r [4]float32, isSquircle, isBevel bool) float32 {
		rx0, rx1 := r[0], r[3]
		if px >= 0 {
			rx0, rx1 = r[1], r[2]
		}
		rad := rx0
		if py >= 0 {
			rad = rx1
		}
		mmin := min(bx, by)
		rad = min(max(rad, 0), mmin)
		if rad <= 0.001 {
			qx, qy := abs32(px)-bx, abs32(py)-by
			mx, my := max(qx, 0), max(qy, 0)
			return float32(math.Sqrt(float64(mx*mx+my*my))) + min(max(qx, qy), 0)
		}
		if isBevel {
			qx, qy := abs32(px)-bx+rad, abs32(py)-by+rad
			mx, my := max(qx, 0), max(qy, 0)
			if qx > 0 && qy > 0 {
				return (mx + my - rad) * 0.70710678
			}
			return float32(math.Sqrt(float64(mx*mx+my*my))) + min(max(qx, qy), 0) - rad
		}
		if isSquircle {
			s := min(rad*1.528665, mmin)
			qx, qy := abs32(px)-bx+s, abs32(py)-by+s
			if qx > 0 && qy > 0 {
				t := float64(s / rad)
				if t <= 1.0005 {
					return float32(math.Sqrt(float64(qx*qx+qy*qy))) - s
				}
				invN := -math.Log2(1.0 - 0.29289322/t)
				n := 1.0 / invN
				ux, uy := float64(qx/s), float64(qy/s)
				g := math.Pow(math.Pow(ux, n)+math.Pow(uy, n), invN)
				nm1 := n - 1.0
				gx := math.Pow(ux/g, nm1)
				gy := math.Pow(uy/g, nm1)
				gradLen := math.Sqrt(gx*gx + gy*gy)
				w := min(g, 1.0)
				denom := 1.0 + (gradLen-1.0)*w
				return float32((g - 1.0) * float64(s) / max(denom, 1e-4))
			}
			mx, my := max(qx, 0), max(qy, 0)
			return float32(math.Sqrt(float64(mx*mx+my*my))) + min(max(qx, qy), 0) - s
		}
		qx, qy := abs32(px)-bx+rad, abs32(py)-by+rad
		mx, my := max(qx, 0), max(qy, 0)
		return float32(math.Sqrt(float64(mx*mx+my*my))) + min(max(qx, qy), 0) - rad
	}

	radiiCases := [][4]float32{
		{0, 0, 0, 0},
		{12, 12, 12, 12},
		{18, 4, 14, 0},
		{0.0005, 8, 0, 20},
	}
	modes := []struct{ sq, bv bool }{{false, false}, {true, false}, {false, true}}
	samples := [][2]float32{
		{0, 0}, {15, 0}, {0, 19}, {20, 0}, {0, 20},
		{-25, -18}, {25, -18}, {25, 18}, {-25, 18},
		{-29, -19}, {29, 19}, {-35, -25}, {32, 22},
	}
	const hx, hy = float32(30), float32(20)
	for _, r4 := range radiiCases {
		for _, m := range modes {
			for _, pt := range samples {
				got := sdBoxExt(pt[0], pt[1], hx, hy, r4, m.sq, m.bv)
				want := evalAOT(pt[0], pt[1], hx, hy, r4, m.sq, m.bv)
				if diff := math.Abs(float64(got - want)); diff > 1e-5 {
					t.Fatalf("r4=%v sq=%v bv=%v pt=%v: sdBoxExt=%v != AOT=%v (diff=%v)", r4, m.sq, m.bv, pt, got, want, diff)
				}
			}
		}
	}
}

func TestContinuousCornerSDFInvariants(t *testing.T) {
	t.Parallel()
	const hx, hy, r = float32(40), float32(24), float32(8)
	r4 := [4]float32{r, r, r, r}

	// 1. 45-degree corner apex matches circular radius r (no "smaller radius" shrinkage).
	diagInset := r * (1 - float32(math.Sqrt2)*0.5)
	apexX, apexY := hx-diagInset, hy-diagInset
	dCirc := sdBoxExt(apexX, apexY, hx, hy, r4, false, false)
	dCont := sdBoxExt(apexX, apexY, hx, hy, r4, true, false)
	if math.Abs(float64(dCirc)) > 1e-4 || math.Abs(float64(dCont)) > 1e-3 {
		t.Fatalf("45-deg apex mismatch: dCirc=%v dCont=%v, want ~0", dCirc, dCont)
	}

	// 2. Tangent run-in starts earlier (~1.5287*r) than circular arc (r), so at x=hx-1.2*r, y=hy
	// circular is still flat (d==0) while continuous has already curved smoothly inward (d>0).
	dCircRun := sdBoxExt(hx-1.2*r, hy, hx, hy, r4, false, false)
	dContRun := sdBoxExt(hx-1.2*r, hy, hx, hy, r4, true, false)
	if dCircRun > 1e-4 || dContRun <= 0.01 {
		t.Fatalf("expected continuous run-in before r: dCirc=%v dCont=%v", dCircRun, dContRun)
	}

	// 3. Pills & circles (r == min(hx, hy)) relax cleanly to exact circular arcs.
	pillR := [4]float32{hy, hy, hy, hy}
	for _, pt := range [][2]float32{{hx - 4, hy - 4}, {hx - 12, hy - 2}, {hx - 2, hy - 12}, {hx, hy}} {
		dc := sdBoxExt(pt[0], pt[1], hx, hy, pillR, false, false)
		ds := sdBoxExt(pt[0], pt[1], hx, hy, pillR, true, false)
		if math.Abs(float64(dc-ds)) > 1e-4 {
			t.Fatalf("pill corner pt=%v: circular=%v continuous=%v, want exact circle", pt, dc, ds)
		}
	}

	// 4. Unit boundary gradient |∇d| ≈ 1 at 45° for crisp 1px AA & uniform border strokes.
	const eps = float32(1e-3)
	gx := (sdBoxExt(apexX+eps, apexY, hx, hy, r4, true, false) - sdBoxExt(apexX-eps, apexY, hx, hy, r4, true, false)) / (2 * eps)
	gy := (sdBoxExt(apexX, apexY+eps, hx, hy, r4, true, false) - sdBoxExt(apexX, apexY-eps, hx, hy, r4, true, false)) / (2 * eps)
	gLen := math.Hypot(float64(gx), float64(gy))
	if math.Abs(gLen-1.0) > 0.02 {
		t.Fatalf("boundary gradient magnitude at 45° = %v, want 1.0 ± 0.02", gLen)
	}

	// 5. C0 continuity across corner-box seam (q.x == 0, q.y > 0) and deep interior origin.
	s := r * continuousCornerRunIn
	seamX := hx - s
	for _, dy := range []float32{0.5, 4.0, s - 0.5} {
		py := hy - s + dy
		dLeft := sdBoxExt(seamX-1e-4, py, hx, hy, r4, true, false)
		dRight := sdBoxExt(seamX+1e-4, py, hx, hy, r4, true, false)
		if math.Abs(float64(dLeft-dRight)) > 1e-3 {
			t.Fatalf("seam discontinuity at dy=%v: left=%v right=%v", dy, dLeft, dRight)
		}
	}
}

func TestOraclePartialDamagePixelParity(t *testing.T) {
	t.Parallel()
	const W, H = 128, 96

	buildFrame1 := func() *scene.GPUScene {
		sc := makeTestScene(W, H, 1)
		sc.ClearColor = [4]float32{0.05, 0.1, 0.15, 1}
		sc.Brushes = []scene.BrushGPU{
			{},
			{
				Kind: scene.BrushLinearGradient, P0: [2]float32{4, 4}, P1: [2]float32{44, 44},
				Color0: [4]float32{0.8, 0.2, 0.1, 1}, Color1: [4]float32{0.1, 0.3, 0.9, 1},
			},
		}
		sc.Items = []scene.Item{
			// Static gradient rect at top-left (outside Frame 2 dirty rects)
			{Geom: [4]float32{4, 4, 40, 40}, Kind: scene.PackItemKind(scene.KindGradient, 1, 0), ClipIdx: scene.ClipNone, Extra0: 6},
			// Moving/changing rect initially at [60..80, 12..32]
			{Geom: [4]float32{60, 12, 20, 20}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, Extra0: 4},
			// Static overlapping shadow+rect at bottom-right
			{Geom: [4]float32{84, 52, 32, 32}, Color0: [4]float32{0.2, 0.8, 0.3, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Half-transparent overlay spanning across dirty boundary [20..90, 50..70]
			{Geom: [4]float32{20, 50, 70, 20}, Color0: [4]float32{0.5, 0.5, 0.0, 0.5}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		}
		return sc
	}
	buildFrame2 := func(dirty []geom.RectF) *scene.GPUScene {
		sc := buildFrame1()
		// Move item 1 to [14..34, 62..82] and recolor to cyan; touches old [60..80,12..32] and new [14..34,62..82].
		sc.Items[1].Geom = [4]float32{14, 62, 20, 20}
		sc.Items[1].Color0 = [4]float32{0, 0.9, 0.9, 1}
		sc.DirtyRects = dirty
		return sc
	}

	rPartial := NewRenderer(W, H, 1)
	if st1, err := rPartial.Render(buildFrame1(), nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if !st1.FullDamage || st1.DamageRects != 1 {
		t.Fatalf("first frame must be FullDamage=true DamageRects=1, got %+v", st1)
	}

	// Frame 2 with 2 overlapping + 1 disjoint dirty rects (covering old & new positions of item 1).
	dirty := []geom.RectF{
		{X: 58, Y: 10, W: 24, H: 24},
		{X: 12, Y: 60, W: 16, H: 24},
		{X: 20, Y: 60, W: 16, H: 24}, // overlaps previous rect -> merges into 2 disjoint rects
	}
	st2, err := rPartial.Render(buildFrame2(dirty), nil, gpu.Resources{})
	if err != nil {
		t.Fatal(err)
	}
	if st2.FullDamage || st2.DamageRects != 2 {
		t.Fatalf("expected partial damage with 2 merged rects, got %+v", st2)
	}

	rFull := NewRenderer(W, H, 1)
	if stFull, err := rFull.Render(buildFrame2(nil), nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if !stFull.FullDamage || stFull.DamageRects != 1 {
		t.Fatalf("empty DirtyRects must fall back to full damage, got %+v", stFull)
	}

	if !bytes.Equal(rPartial.Pixels(), rFull.Pixels()) {
		for y := range H {
			for x := range W {
				gp := rgbaAt(rPartial.Pixels(), W, x, y)
				wp := rgbaAt(rFull.Pixels(), W, x, y)
				if gp != wp {
					t.Fatalf("partial vs full mismatch at (%d,%d): partial=%v full=%v", x, y, gp, wp)
				}
			}
		}
	}

	// Verify outside-dirty retention: render a frame omitting static rect 0 while dirty rect is elsewhere.
	scRetain := buildFrame2([]geom.RectF{{X: 84, Y: 52, W: 16, H: 16}})
	scRetain.Items = scRetain.Items[1:] // remove rect 0 at (4..44, 4..44)
	if st3, err := rPartial.Render(scRetain, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if st3.FullDamage {
		t.Fatalf("expected partial damage, got FullDamage=true")
	}
	if retained, fullRef := rgbaAt(rPartial.Pixels(), W, 20, 20), rgbaAt(rFull.Pixels(), W, 20, 20); retained != fullRef {
		t.Fatalf("expected retained pixel outside dirty rect at (20,20): got %v want %v", retained, fullRef)
	}

	// FullPoolDirty must force full damage even when DirtyRects is non-empty.
	scFullPool := buildFrame2([]geom.RectF{{X: 4, Y: 4, W: 10, H: 10}})
	scFullPool.FullPoolDirty = true
	if stFP, err := rPartial.Render(scFullPool, nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if !stFP.FullDamage {
		t.Fatalf("FullPoolDirty must force FullDamage=true, got %+v", stFP)
	}

	// Empty DirtyRects forces full damage.
	if stEmpty, err := rPartial.Render(buildFrame2(nil), nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if !stEmpty.FullDamage {
		t.Fatalf("empty DirtyRects must force FullDamage=true, got %+v", stEmpty)
	}

	// >= 55% dirty area forces full damage.
	if stBig, err := rPartial.Render(buildFrame2([]geom.RectF{{X: 0, Y: 0, W: 100, H: 80}}), nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if !stBig.FullDamage {
		t.Fatalf(">=55%% dirty area must force FullDamage=true, got %+v", stBig)
	}

	// Resize forces BufferAge=0 and FullDamage=true on next frame.
	if err := rPartial.Resize(W+8, H, 1); err != nil {
		t.Fatal(err)
	}
	if rPartial.BufferAge() != 0 {
		t.Fatalf("expected BufferAge=0 after Resize, got %d", rPartial.BufferAge())
	}
	if stResize, err := rPartial.Render(buildFrame2([]geom.RectF{{X: 4, Y: 4, W: 10, H: 10}}), nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	} else if !stResize.FullDamage {
		t.Fatalf("first render after Resize must be FullDamage=true, got %+v", stResize)
	}
}

func TestSoftwareCapsPartialDamageAndExportOnlyOnDirtyEmpty(t *testing.T) {
	// SW-07 + GFX-16: Caps reports PartialDamage=true and DirtyEmpty preserves mainFB while running ExportOnly.
	const W, H = 64, 64
	r := NewRenderer(W, H, 1)
	if !r.Caps().PartialDamage {
		t.Fatal("SW-07: expected software.Renderer.Caps().PartialDamage == true")
	}

	makeScene := func(bg [4]float32, expCol [4]float32, dirty []geom.RectF) *scene.GPUScene {
		sc := &scene.GPUScene{
			Scale: 1, LayoutWidth: W, LayoutHeight: H, ClearColor: [4]float32{0, 0, 0, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: bg, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				{Geom: [4]float32{200, 200, 16, 16}, Color0: expCol, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpExport, SpanIdx: 1, SpanCount: 1, ExportID: 5, ExportOnly: true, Bounds: geom.RectF{X: 200, Y: 200, W: 16, H: 16}},
			},
			DirtyRects: dirty,
		}
		for _, it := range sc.Items {
			sc.Bounds = append(sc.Bounds, scene.CullBounds{
				LX0: it.Geom[0], LY0: it.Geom[1], LX1: it.Geom[0] + it.Geom[2], LY1: it.Geom[1] + it.Geom[3],
				XFFlags: it.XFFlags, GlyphCount: 1,
			})
		}
		return sc
	}

	if _, err := r.Render(makeScene([4]float32{0, 0, 1, 1}, [4]float32{1, 0, 0, 1}, nil), nil, gpu.Resources{}); err != nil {
		t.Fatal(err)
	}
	// Frame 2: offscreen dirty rect -> DirtyEmpty. MainFB stays blue; ExportOnly updates to green!
	st, err := r.Render(makeScene([4]float32{1, 1, 1, 1}, [4]float32{0, 1, 0, 1}, []geom.RectF{{X: 500, Y: 500, W: 10, H: 10}}), nil, gpu.Resources{})
	if err != nil {
		t.Fatal(err)
	}
	if st.FullDamage || st.DamageRects != 0 {
		t.Fatalf("DirtyEmpty stats = %+v, want FullDamage=false DamageRects=0", st)
	}
	if got := rgbaAt(r.Pixels(), W, 32, 32); got != [4]uint8{0, 0, 255, 255} {
		t.Fatalf("DirtyEmpty overwrote mainFB at (32,32): got %v want [0 0 255 255]", got)
	}
	expBuf := make([]byte, 16*16*4)
	if _, ew, eh, ok := r.ReadbackExportPass(5, expBuf); !ok || ew != 16 || eh != 16 {
		t.Fatalf("ReadbackExportPass(5) failed: ok=%v %dx%d", ok, ew, eh)
	}
	if got := rgbaAt(expBuf, 16, 8, 8); got != [4]uint8{0, 255, 0, 255} {
		t.Fatalf("ExportOnly did not update on DirtyEmpty: got %v want [0 255 0 255]", got)
	}
}
