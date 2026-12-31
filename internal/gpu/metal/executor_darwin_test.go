//go:build darwin

package metal

import (
	"math"
	"sync"
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
)

func testScene(w, h int, scale float32) *scene.GPUScene {
	return &scene.GPUScene{
		LayoutWidth:  float32(w) / scale,
		LayoutHeight: float32(h) / scale,
		Scale:        scale,
		Transforms:   []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), scale, false)},
	}
}

func testRadii4(tl, tr, br, bl uint8) float32 {
	return math.Float32frombits(uint32(tl) | uint32(tr)<<8 | uint32(br)<<16 | uint32(bl)<<24)
}

func pxAt(pix []byte, w, x, y int) [4]uint8 {
	o := (y*w + x) * 4
	return [4]uint8{pix[o], pix[o+1], pix[o+2], pix[o+3]}
}

func compileTestPlan(r *Renderer, sc *scene.GPUScene, cull scene.CullMode, imr bool) *gpu.RDGPlan {
	caps := r.Caps()
	if imr {
		caps.MaxMemorylessDepth = 0
	}
	var c gpu.RDGCompiler
	plan := &gpu.RDGPlan{}
	c.Compile(sc, caps, cull, geom.RectF{W: float64(sc.LayoutWidth), H: float64(sc.LayoutHeight)}, plan)
	return plan
}

func addTestBounds(sc *scene.GPUScene) {
	sc.Bounds = sc.Bounds[:0]
	for _, it := range sc.Items {
		gc := uint32(1)
		if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindGlyphRun {
			gc = uint32(max(int(it.Param[1]), 1))
		}
		sc.Bounds = append(sc.Bounds, scene.CullBounds{
			LX0: it.Geom[0] - 4, LY0: it.Geom[1] - 4,
			LX1: it.Geom[0] + it.Geom[2] + 4, LY1: it.Geom[1] + it.Geom[3] + 4,
			XFFlags: it.XFFlags, GlyphCount: gc,
		})
	}
}

func TestMetalLifecycleCapsExportAndResidency(t *testing.T) {
	r, err := NewOffscreenRenderer(32, 24, 2)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()
	if r.BufferAge() != 0 {
		t.Fatalf("expected BufferAge=0 before render, got %d", r.BufferAge())
	}
	caps := r.Caps()
	if caps.Backend != gpu.BackendMetal || !caps.BackdropBlur || !caps.SupportsComputeROIBlur || !caps.ExternalYCbCr || !caps.SubtreeExport || !caps.CustomShaders {
		t.Fatalf("unexpected caps: %+v", caps)
	}
	if err := r.Resize(48, 32, 2); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	sc := testScene(48, 32, 2)
	sc.ClearColor = [4]float32{0.2, 0.4, 0.6, 1}
	if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if err := r.Present(); err != nil || r.BufferAge() != 1 {
		t.Fatalf("Present/BufferAge: err=%v age=%d", err, r.BufferAge())
	}
	if r.LastCPUEncodeUS() <= 0 || r.LastGPUDurationUS() < 0 {
		t.Fatalf("invalid timing cpu=%.2fus gpu=%.2fus", r.LastCPUEncodeUS(), r.LastGPUDurationUS())
	}
	buf := make([]byte, 48*32*4)
	if _, w, h, ok := r.Readback(buf); !ok || w != 48 || h != 32 {
		t.Fatalf("Readback failed ok=%v %dx%d", ok, w, h)
	}
	if px := pxAt(buf, 48, 10, 10); px[0] < 45 || px[0] > 57 || px[1] < 96 || px[1] > 108 || px[2] < 147 || px[2] > 159 || px[3] != 255 {
		t.Fatalf("unexpected clear pixel: %v", px)
	}
	if desc, ok := r.ExportOffscreenTexture(); !ok || desc.Width != 48 || desc.Height != 32 || desc.Handle == 0 {
		t.Fatalf("ExportOffscreenTexture failed: ok=%v %+v", ok, desc)
	}

	rIO, err := NewIOSurfaceOffscreenRenderer(nil, 24, 24, 1)
	if err != nil {
		t.Fatalf("NewIOSurfaceOffscreenRenderer: %v", err)
	}
	defer rIO.Destroy()
	if desc, ok := rIO.ExportOffscreenTexture(); !ok || desc.Kind != gpu.ExternalHandleIOSurface || desc.Handle == 0 {
		t.Fatalf("expected IOSurface export desc, got ok=%v %+v", ok, desc)
	}
	r.SetResidency(gpu.ResidencyHidden)
	r.SetResidency(gpu.ResidencyActive)
	r.SetResidency(gpu.ResidencyLowMemory)
}

func TestMetalUnifiedPrimitivesAndS4Smoke(t *testing.T) {
	const W, H = 320, 200
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// Build atlases, curve, brushes, images, external textures, and custom shader.
	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	colorAtlas := atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	gSlot, _ := maskAtlas.Alloc(8, 8, 1)
	gPix := make([]byte, 64)
	for i := range gPix {
		gPix[i] = 200
	}
	maskAtlas.Put(gSlot, gPix, 8)
	eSlot, _ := colorAtlas.Alloc(8, 8, 1)
	ePix := make([]byte, 8*8*4)
	for i := 0; i < len(ePix); i += 4 {
		ePix[i], ePix[i+1], ePix[i+2], ePix[i+3] = 250, 200, 10, 255
	}
	colorAtlas.Put(eSlot, ePix, 32)

	imgs := gpu.NewImageCache(1 << 20)
	imgPix := make([]byte, 16*16*4)
	for i := 0; i < len(imgPix); i += 4 {
		imgPix[i], imgPix[i+1], imgPix[i+2], imgPix[i+3] = 30, 220, 200, 255
	}
	imgs.Put(1, 16, 16, 64, gpu.FormatRGBA8Premul, imgPix)

	texReg := gpu.NewTextureRegistry()
	yPlane := make([]byte, 8*8)
	for i := range yPlane {
		yPlane[i] = 235
	}
	uvPlane := make([]byte, 4*4*2)
	for i := 0; i < len(uvPlane); i += 2 {
		uvPlane[i], uvPlane[i+1] = 128, 128
	}
	nv12ID, _ := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 8, Height: 8, Format: gpu.TexFormatNV12,
		ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
		CPUPixels: yPlane, CPUStride: 8, CPUChroma: uvPlane, CPUChromaStride: 8,
	})

	mats := gpu.NewMaterialRegistry()
	matH, ok := mats.Register(gpu.MaterialDesc{
		Name: "solid_magenta", EntryPoint: "_etch_custom_fs",
		MSLSource: `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]]) { return float4(0.9, 0.1, 0.8, 1.0); }`,
	})
	if !ok {
		t.Fatal("Register material failed")
	}

	bt := scene.NewBrushTable()
	linID, _ := bt.AllocMultiStopLinear(112, 10, 152, 10, scene.BrushFlagInterpOKLab, []scene.GradientStopGPU{
		{Offset: 0, Color: scene.SRGBToOklab(1, 0, 0, 1)},
		{Offset: 0.5, Color: scene.SRGBToOklab(0, 1, 0, 1)},
		{Offset: 1, Color: scene.SRGBToOklab(0, 0, 1, 1)},
	})
	radID, _ := bt.AllocMultiStopRadial(180, 30, 2, 20, 0, []scene.GradientStopGPU{
		{Offset: 0, Color: [4]float32{1, 1, 0, 1}},
		{Offset: 1, Color: [4]float32{0.5, 0, 0.5, 1}},
	})
	conID, _ := bt.AllocConicGradient(228, 30, 0, float32(math.Pi*2), 0, []scene.GradientStopGPU{
		{Offset: 0, Color: [4]float32{0, 1, 1, 1}},
		{Offset: 1, Color: [4]float32{1, 0, 0, 1}},
	})

	ct := scene.NewCurveTable()
	curveID, curveBBox, _ := ct.Intern(42, true, func(cb *scene.CurveBuilder) {
		cb.MoveTo(60, 70)
		cb.LineTo(92, 70)
		cb.LineTo(92, 102)
		cb.LineTo(60, 102)
		cb.Close()
	})

	sc := testScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.Params = []scene.ParamEntry{{}, {Color: [4]float32{0.1, 0.9, 0.2, 1}}}
	sc.Clips = []scene.ClipNode{
		{Rect: [4]float32{10, 10, 40, 40}, Radii: [4]float32{4, 4, 4, 4}, ParentIdx: -1, XFIdx: 0, Flags: uint32(scene.ClipFlagUniform | scene.ClipFlagSquircle)},
	}
	sc.GlyphMetrics = []scene.GlyphMetric{
		{U0: float32(gSlot.X) / 64, V0: float32(gSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(gSlot.Page), AtlasKind: 0},
		{U0: float32(eSlot.X) / 64, V0: float32(eSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(eSlot.Page), AtlasKind: 2},
	}
	sc.Glyphs = []scene.GlyphInst{
		{DXQ4: 0, DYQ4: 0, MetricIdx: 0, Flags: 0},
		{DXQ4: 16 * 16, DYQ4: 0, MetricIdx: 1, Flags: uint16(scene.FlagColorEmoji)},
	}
	sc.Brushes = append([]scene.BrushGPU(nil), bt.Entries()...)
	sc.GradStops = append([]scene.GradientStopGPU(nil), bt.Stops()...)
	sc.CurveShapes = append([]scene.CurveShapeGPU(nil), ct.Shapes()...)
	sc.CurveSegs = append([]scene.CurveSegGPU(nil), ct.Segs()...)
	sc.CurveBands = append([]scene.CurveBandGPU(nil), ct.Bands()...)
	sc.CurveIndices = append([]uint32(nil), ct.Indices()...)

	sc.Items = []scene.Item{
		// 0: Clipped Squircle ParamColor rect + solid border
		{Geom: [4]float32{4, 4, 52, 52}, Param: [4]float32{2, 1, 0, 0}, Kind: scene.PackItemKind(scene.KindRect, 1, 0), ClipIdx: 0, Extra0: testRadii4(6, 6, 6, 6), XFFlags: scene.PackXFFlags(0, scene.FlagParamColor|scene.FlagRadii4Packed|scene.FlagSquircle)},
		// 1: Bevel + dashed border rect
		{Geom: [4]float32{64, 10, 40, 40}, Color0: [4]float32{0.1, 0.3, 0.9, 1}, Param: [4]float32{3, 1, 1, 0}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, Extra0: 8, XFFlags: scene.PackXFFlags(0, scene.FlagBevel|scene.FlagBorderDashed)},
		// 2: Multi-stop Oklab linear gradient
		{Geom: [4]float32{112, 10, 40, 40}, Kind: scene.PackItemKind(scene.KindGradient, scene.ParamID(linID), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagGradMultiStop|scene.FlagGradOklab)},
		// 3: Radial gradient
		{Geom: [4]float32{160, 10, 40, 40}, Kind: scene.PackItemKind(scene.KindGradient, scene.ParamID(radID), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagGradMultiStop|scene.FlagGradRadial)},
		// 4: Conic gradient
		{Geom: [4]float32{208, 10, 40, 40}, Kind: scene.PackItemKind(scene.KindGradient, scene.ParamID(conID), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagGradMultiStop|scene.FlagGradConic)},
		// 5: Shadow (outset) + Inset shadow
		{Geom: [4]float32{256, 12, 36, 36}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 6, 2}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
		{Geom: [4]float32{256, 60, 36, 36}, Color0: [4]float32{1, 0, 0, 1}, Param: [4]float32{0, 0, 6, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagInsetShadow)},
		// 7: GlyphRun (mask + emoji)
		{Geom: [4]float32{10, 70, 32, 12}, Color0: [4]float32{0, 0, 1, 1}, Param: [4]float32{math.Float32frombits(0), 2, 1, 0}, Kind: scene.PackItemKind(scene.KindGlyphRun, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
		// 8: Slug Curve (non-zero)
		{Geom: [4]float32{60, 70, 32, 32}, Color0: [4]float32{0.9, 0.5, 0.1, 1}, Param: [4]float32{math.Float32frombits(uint32(curveID)), curveBBox[0], curveBBox[1], 0}, Kind: scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
		// 9: Quadratic Bezier stroke
		{Geom: [4]float32{110, 70, 140, 100}, Color0: [4]float32{0, 1, 0.5, 1}, Param: [4]float32{130, 72, 3, 0}, Kind: scene.PackItemKind(scene.KindBezier, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
		// 10: ImageCache image
		{Geom: [4]float32{155, 70, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, 1, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
		// 11: External NV12 YCbCr texture (luma 235 -> white)
		{Geom: [4]float32{190, 70, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(nv12ID)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex)},
		// 12: Custom MSL3 shader
		{Geom: [4]float32{225, 70, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
	}
	addTestBounds(sc)
	sc.Bounds[len(sc.Bounds)-1].PSOBucket = scene.PackCustomRef(gpu.MaterialID(matH), 0)
	res := gpu.Resources{MaskAtlas: maskAtlas, ColorAtlas: colorAtlas, Images: imgs, Textures: texReg, Materials: mats}

	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		stats, err := r.Render(sc, compileTestPlan(r, sc, cull, false), res)
		if err != nil {
			t.Fatalf("Render cull=%v: %v", cull, err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present cull=%v: %v", cull, err)
		}
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		// Check Clipped green rect inside clip (30,30) vs clipped out (6,6).
		if pIn, pOut := pxAt(buf, W, 30, 30), pxAt(buf, W, 6, 6); pIn[1] < 200 || pOut[1] > 10 {
			t.Fatalf("cull=%v clip check failed in=%v out=%v", cull, pIn, pOut)
		}
		// Check Oklab gradient center (132, 30) non-black, radial center yellow (180,30), Slug curve (76,86), Image (165,80), NV12 white (200,80).
		if pGrad := pxAt(buf, W, 132, 30); int(pGrad[0])+int(pGrad[1])+int(pGrad[2]) < 80 {
			t.Fatalf("cull=%v gradient pixel dark: %v", cull, pGrad)
		}
		if pCurve := pxAt(buf, W, 76, 86); pCurve[0] < 200 || pCurve[1] < 100 {
			t.Fatalf("cull=%v curve pixel wrong: %v", cull, pCurve)
		}
		if pImg := pxAt(buf, W, 165, 80); pImg[1] < 180 || pImg[2] < 170 {
			t.Fatalf("cull=%v image pixel wrong: %v", cull, pImg)
		}
		if pNV12 := pxAt(buf, W, 200, 80); pNV12[0] < 220 || pNV12[1] < 220 || pNV12[2] < 220 {
			t.Fatalf("cull=%v NV12 pixel wrong: %v", cull, pNV12)
		}
		if pEmoji := pxAt(buf, W, 30, 74); pEmoji[0] < 220 || pEmoji[1] < 180 {
			t.Fatalf("cull=%v emoji glyph pixel wrong: %v (stats=%+v)", cull, pEmoji, stats)
		}
		if pCust := pxAt(buf, W, 237, 82); pCust[0] < 200 || pCust[2] < 180 || stats.CustomDraws == 0 {
			t.Fatalf("cull=%v custom shader check failed px=%v stats=%+v", cull, pCust, stats)
		}
		if cull == scene.CullGPU && !r.lastUsedGPUCull {
			t.Fatalf("expected GPU compute culling to stay active with KindCustom items")
		}
	}
}

func TestMetalAll21BlendsColorFilterMaskTBDRAndIMR(t *testing.T) {
	const W, H = 64, 64
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	for _, imr := range []bool{false, true} {
		// Verify all 21 W3C BlendModes + ColorFilter compile, validate under MTL_DEBUG_LAYER=1, and produce valid output.
		for bm := scene.BlendMode(0); bm <= scene.BlendLuminosity; bm++ {
			sc := testScene(W, H, 1)
			sc.Items = []scene.Item{
				{Geom: [4]float32{0, 0, 64, 64}, Color0: [4]float32{0.2, 0.5, 0.8, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{8, 8, 48, 48}, Color0: [4]float32{0.8, 0.3, 0.2, 0.8}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, 0)},
			}
			sc.LayerOps = []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: bm, Opacity: 0.9, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{W: 64, H: 64}},
				{Kind: scene.LayerOpPop, SpanIdx: 2, Blend: bm, Opacity: 0.9, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{W: 64, H: 64}},
			}
			sc.Spans = []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
			}
			addTestBounds(sc)
			if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, imr), gpu.Resources{}); err != nil {
				t.Fatalf("imr=%v bm=%d Render: %v", imr, bm, err)
			}
			_ = r.Present()
			buf := make([]byte, W*H*4)
			r.Readback(buf)
			if p := pxAt(buf, W, 32, 32); p[3] == 0 || (bm == scene.BlendNormal && p[0] < 140) {
				t.Fatalf("imr=%v bm=%d blend center unexpected %v", imr, bm, p)
			}
		}
		// Verify MaskLayer modes (MaskAlpha, MaskLuminance, MaskInvertedAlpha) in TBDR mode.
		if !imr {
			for _, mm := range []scene.MaskMode{scene.MaskAlpha, scene.MaskLuminance, scene.MaskInvertedAlpha} {
				sc := testScene(W, H, 1)
				sc.Items = []scene.Item{
					{Geom: [4]float32{0, 0, 64, 64}, Color0: [4]float32{0, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					{Geom: [4]float32{8, 8, 48, 48}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
					{Geom: [4]float32{8, 8, 24, 48}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				}
				sc.LayerOps = []scene.LayerOp{
					{Kind: scene.LayerOpPush, SpanIdx: 1, Mask: mm, Opacity: 1, Bounds: geom.RectF{W: 64, H: 64}},
					{Kind: scene.LayerOpMaskBegin, SpanIdx: 2, Mask: mm, Bounds: geom.RectF{W: 64, H: 64}},
					{Kind: scene.LayerOpMaskEnd, SpanIdx: 3, Mask: mm, Bounds: geom.RectF{W: 64, H: 64}},
					{Kind: scene.LayerOpPop, SpanIdx: 3, Mask: mm, Opacity: 1, Bounds: geom.RectF{W: 64, H: 64}},
				}
				sc.Spans = []scene.SpanDesc{
					{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
					{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
					{FirstItem: 2, ItemCount: 1, LayerOpIdx: 1},
				}
				addTestBounds(sc)
				plan := compileTestPlan(r, sc, scene.CullCPU, false)
				if _, err := r.Render(sc, plan, gpu.Resources{}); err != nil {
					t.Fatalf("mask=%d Render: %v", mm, err)
				}
				_ = r.Present()
				buf := make([]byte, W*H*4)
				r.Readback(buf)
				pIn, pOut := pxAt(buf, W, 20, 32), pxAt(buf, W, 44, 32)
				if mm == scene.MaskInvertedAlpha {
					if pIn[1] > 10 || pOut[1] < 240 {
						t.Fatalf("MaskInvertedAlpha mismatch in=%v out=%v", pIn, pOut)
					}
				} else if pIn[1] < 240 || pOut[1] > 10 {
					t.Fatalf("Mask mode %d mismatch in=%v out=%v", mm, pIn, pOut)
				}
			}
		}
	}
}

func TestMetalK32SpanEarlyZAnd3DPerspective(t *testing.T) {
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	persp := scene.MulMat4(scene.PerspectiveMat4(400), scene.RotateXMat4(0.15))
	sc := testScene(W, H, 1)
	sc.Transforms = append(sc.Transforms, scene.TransformGPUFromMat4(persp, 1, false))
	for s := range 32 {
		col := [4]float32{0.05, 0.2, 0.9, 1}
		xf := uint16(0)
		if s == 31 {
			col, xf = [4]float32{0.9, 0.1, 0.1, 1}, 1
		}
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{16, 16, 96, 96}, Color0: col,
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(xf, scene.FlagOpaqueRect),
		})
		sc.Spans = append(sc.Spans, scene.SpanDesc{FirstItem: uint32(s), ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true})
	}
	addTestBounds(sc)
	if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullGPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("K=32 Render: %v", err)
	}
	_ = r.Present()
	buf := make([]byte, W*H*4)
	r.Readback(buf)
	if p := pxAt(buf, W, 64, 64); p[0] < 210 || p[2] > 30 {
		t.Fatalf("K=32 front span occluded or wrong: %v", p)
	}
}

func TestMetalBackdropBlurAndExportPassSharedEvent(t *testing.T) {
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	sc := testScene(W, H, 1)
	sc.Items = []scene.Item{
		// Split screen background: red left, blue right
		{Geom: [4]float32{0, 0, 64, 128}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{64, 0, 64, 128}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		// Blurred backdrop pane straddling the boundary
		{Geom: [4]float32{48, 32, 32, 64}, Color0: [4]float32{0, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
		// Exported green badge
		{Geom: [4]float32{0, 0, 32, 32}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
	}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpEffect, SpanIdx: 1, BlurRadius: 6, EffectPad: 12, Bounds: geom.RectF{X: 48, Y: 32, W: 32, H: 64}},
		{Kind: scene.LayerOpExport, SpanIdx: 3, ExportID: 77, Bounds: geom.RectF{W: 32, H: 32}},
	}
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1},
		{FirstItem: 2, ItemCount: 1, LayerOpIdx: -1},
		{FirstItem: 3, ItemCount: 1, LayerOpIdx: -1},
	}
	addTestBounds(sc)
	stats, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), gpu.Resources{})
	if err != nil {
		t.Fatalf("Render blur/export: %v", err)
	}
	_ = r.Present()
	if stats.BlurPasses == 0 {
		t.Fatalf("expected BlurPasses > 0, got %+v", stats)
	}
	buf := make([]byte, W*H*4)
	r.Readback(buf)
	if p := pxAt(buf, W, 64, 64); p[0] < 50 || p[2] < 50 {
		t.Fatalf("expected blurred R+B mix at boundary, got %v", p)
	}
	expDesc, ok := r.ExportPassTexture(77)
	if !ok || expDesc.SyncFence == 0 || expDesc.SyncValue == 0 || expDesc.Width != 32 || expDesc.Height != 32 {
		t.Fatalf("ExportPassTexture invalid: ok=%v %+v", ok, expDesc)
	}
	expBuf := make([]byte, 32*32*4)
	if _, ew, eh, eok := r.ReadbackExportPass(77, expBuf); !eok || ew != 32 || eh != 32 {
		t.Fatalf("ReadbackExportPass failed: ok=%v %dx%d", eok, ew, eh)
	}
	if ep := pxAt(expBuf, 32, 16, 16); ep[1] < 240 {
		t.Fatalf("exported green pixel wrong: %v", ep)
	}
}

func TestMetalStagingRingScatterPatchPartialDamageAndO1Pan(t *testing.T) {
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// 1,000 items: warm SnapGen=1, then patch slot 999 in place (single-authority CPU pool + PatchRec) + O(1) pan.
	sc := testScene(W, H, 1)
	sc.SnapGen = 1
	for range 1000 {
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{0, 0, 32, 32}, Color0: [4]float32{0.1, 0.1, 0.8, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
		})
	}
	addTestBounds(sc)
	if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullGPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("Render initial: %v", err)
	}
	_ = r.Present()

	patchedItem := scene.Item{
		Geom: [4]float32{40, 40, 32, 32}, Color0: [4]float32{0, 1, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
	}
	sc.Items[999] = patchedItem
	sc.Bounds[999] = scene.CullBounds{LX0: 36, LY0: 36, LX1: 76, LY1: 76, XFFlags: patchedItem.XFFlags, GlyphCount: 1}
	sc.Patches = []scene.PatchRec{{
		Item:   patchedItem,
		Bounds: [4]float32{36, 36, 76, 76},
		Slot:   999, GlyphCount: 1, Flags: uint32(scene.PatchItem | scene.PatchBounds),
	}}
	stPatch, err := r.Render(sc, compileTestPlan(r, sc, scene.CullGPU, false), gpu.Resources{})
	if err != nil {
		t.Fatalf("Render patch: %v", err)
	}
	_ = r.Present()
	if stPatch.UploadedBytes >= uint64(len(sc.Items))*uint64(unsafe.Sizeof(scene.Item{})) {
		t.Fatalf("expected sparse patch upload, got full upload %d bytes", stPatch.UploadedBytes)
	}
	buf := make([]byte, W*H*4)
	r.Readback(buf)
	if p := pxAt(buf, W, 56, 56); p[1] < 240 {
		t.Fatalf("patched rect not visible at (56,56): %v", p)
	}

	// O(1) pan: mutate only TransformGPU[0] without touching Items.
	sc.Patches = sc.Patches[:0]
	sc.Transforms[0] = scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 20, 20}, 1, false)
	if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullGPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("Render O(1) pan: %v", err)
	}
	_ = r.Present()
	r.Readback(buf)
	if p := pxAt(buf, W, 76, 76); p[1] < 240 {
		t.Fatalf("panned rect not visible at (76,76): %v", p)
	}
}

func BenchmarkMetalEncode(b *testing.B) {
	r, err := NewOffscreenRenderer(2560, 1600, 2)
	if err != nil {
		b.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	sc := testScene(2560, 1600, 2)
	for i := range 64 {
		x, y := float32((i%8)*80), float32((i/8)*40)
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{x, y, 72, 32}, Color0: [4]float32{0.2, 0.5, 0.9, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
		})
	}
	addTestBounds(sc)
	plan := compileTestPlan(r, sc, scene.CullGPU, false)
	for range 4 {
		_, _ = r.Render(sc, plan, gpu.Resources{})
		_ = r.Present()
	}

	var sumEncodeNS int64
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if r.slots[r.curSlot].cmd != 0 {
			b.StopTimer()
			r.finishCmd(r.slots[r.curSlot].cmd)
			r.slots[r.curSlot].cmd = 0
			b.StartTimer()
		}
		st, err := r.Render(sc, plan, gpu.Resources{})
		if err != nil {
			b.Fatalf("Render: %v", err)
		}
		sumEncodeNS += st.EncodeNS
		msg0(r.curCmd, selCommit)
		r.slots[r.curSlot].cmd, r.curSlot = r.curCmd, (r.curSlot+1)%maxInFlight
		r.curCmd = 0
		r.clearPassDescriptorTextures(false)
	}
	b.StopTimer()
	r.waitAllInFlight()
	b.ReportMetric(float64(sumEncodeNS)/float64(b.N)/1000.0, "encode_us/op")
	b.ReportMetric(r.LastCPUEncodeUS(), "last_cpu_us")
}

func TestLiveDrawableBufferAgePartialResolution(t *testing.T) {
	r := &Renderer{isOffscreen: false}
	r.seenDrawableIDs = [maxTrackedDrawables]uint32{101, 102, 103, 0}
	r.seenDrawableSeq = [maxTrackedDrawables]uint64{8, 9, 10, 0}
	r.seenNext = 3
	r.frameSeq.Store(10)

	// BufferAge queries surfA=101 -> age=3 (10-8+1). Matching resolve on seq=11 yields canPartial=true.
	r.lastQueriedSurfID, r.lastQueriedAge = 101, 3
	if !r.resolveLiveDrawablePartial(101, 11) {
		t.Fatal("expected matching queried surfID=101 to allow partial damage")
	}
	// Query surfA=101 (age=3), but WindowServer hands back unseen surfB=204 -> must reject partial damage!
	r.lastQueriedSurfID, r.lastQueriedAge = 101, 3
	if r.resolveLiveDrawablePartial(204, 12) {
		t.Fatal("expected unseen surfID=204 to reject partial damage when BufferAge predicted surfID=101")
	}
	// Empty peekTexture (lastQueriedSurfID=0) on known surfID=102 -> must still reject partial damage so DirtyGrid full-frame matches!
	r.lastQueriedSurfID, r.lastQueriedAge = 0, 0
	if r.resolveLiveDrawablePartial(102, 13) {
		t.Fatal("expected unqueried BufferAge (0) to reject partial damage")
	}
}

func renderMetalAndSoftware(t *testing.T, r *Renderer, sc *scene.GPUScene, cull scene.CullMode, w, h int, scale float32) (metalPix, swPix []byte) {
	t.Helper()
	if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
		t.Fatalf("Metal Render(cull=%v): %v", cull, err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Metal Present: %v", err)
	}
	metalPix = make([]byte, w*h*4)
	if _, rw, rh, ok := r.Readback(metalPix); !ok || rw != w || rh != h {
		t.Fatalf("Metal Readback failed: ok=%v %dx%d", ok, rw, rh)
	}
	sw := software.NewRenderer(w, h, scale)
	defer sw.Destroy()
	if _, err := sw.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Software Render: %v", err)
	}
	swPix = append([]byte(nil), sw.Pixels()...)
	return metalPix, swPix
}

func absDiffU8(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestMetalReusedBlurTargetNoVerticalSquashAndBoundedPool(t *testing.T) {
	if sz := unsafe.Sizeof(blurParamsGPU{}); sz != 80 {
		t.Fatalf("expected blurParamsGPU size 80, got %d", sz)
	}
	const W, H = 128, 480
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// Frame 1: tall H=400 backdrop blur over red (top) / blue (bottom) background.
	sc1 := testScene(W, H, 1)
	sc1.ClearColor = [4]float32{0, 0, 0, 1}
	sc1.Items = []scene.Item{
		{Geom: [4]float32{0, 0, W, 240}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{0, 240, W, 240}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{16, 20, 96, 400}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{4, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
	}
	sc1.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpBackdrop, SpanIdx: 1, BlurRadius: 4, EffectPad: 8, Bounds: geom.RectF{X: 16, Y: 20, W: 96, H: 400}},
	}
	sc1.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1},
		{FirstItem: 2, ItemCount: 1, LayerOpIdx: -1},
	}
	addTestBounds(sc1)
	if _, err := r.Render(sc1, compileTestPlan(r, sc1, scene.CullCPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("Frame 1 Render: %v", err)
	}
	_ = r.Present()

	// Frame 2: short H=64 backdrop blur reusing the tall H~416 blur texture on pure green (top) / magenta (bottom).
	// If UV sub-rect clamping is broken, vertical squashing will sample stale blue/black pixels from y>=80.
	sc2 := testScene(W, H, 1)
	sc2.ClearColor = [4]float32{0, 0, 0, 1}
	sc2.Items = []scene.Item{
		{Geom: [4]float32{0, 0, W, 140}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{0, 140, W, H - 140}, Color0: [4]float32{1, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{16, 20, 96, 64}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{4, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
	}
	sc2.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpBackdrop, SpanIdx: 1, BlurRadius: 4, EffectPad: 8, Bounds: geom.RectF{X: 16, Y: 20, W: 96, H: 64}},
	}
	sc2.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1},
		{FirstItem: 2, ItemCount: 1, LayerOpIdx: -1},
	}
	addTestBounds(sc2)
	mPix, swPix := renderMetalAndSoftware(t, r, sc2, scene.CullCPU, W, H, 1)
	for y := 22; y < 82; y++ {
		for x := 18; x < 110; x++ {
			mp, sp := pxAt(mPix, W, x, y), pxAt(swPix, W, x, y)
			for c := range 4 {
				if d := absDiffU8(mp[c], sp[c]); d > 2 {
					t.Fatalf("Frame 2 reused blur target mismatch at (%d,%d): metal=%v software=%v", x, y, mp, sp)
				}
			}
		}
	}

	// Frame 3: shift TargetIdx via preceding LayerOpPush/Pop and confirm blurPool stays bounded (<= 1 slot).
	sc3 := testScene(W, H, 1)
	sc3.ClearColor = [4]float32{0, 0, 0, 1}
	sc3.Items = []scene.Item{
		{Geom: [4]float32{0, 0, W, 140}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{0, 140, W, H - 140}, Color0: [4]float32{1, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{0, 200, 32, 32}, Color0: [4]float32{1, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		{Geom: [4]float32{16, 20, 96, 64}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{4, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
	}
	sc3.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.9, Bounds: geom.RectF{X: 0, Y: 200, W: 32, H: 32}},
		{Kind: scene.LayerOpPop, SpanIdx: 2, Opacity: 0.9, Bounds: geom.RectF{X: 0, Y: 200, W: 32, H: 32}},
		{Kind: scene.LayerOpBackdrop, SpanIdx: 2, BlurRadius: 4, EffectPad: 8, Bounds: geom.RectF{X: 16, Y: 20, W: 96, H: 64}},
	}
	sc3.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1},
		{FirstItem: 2, ItemCount: 1, LayerOpIdx: 0},
		{FirstItem: 3, ItemCount: 1, LayerOpIdx: -1},
	}
	addTestBounds(sc3)
	mPix3, swPix3 := renderMetalAndSoftware(t, r, sc3, scene.CullCPU, W, H, 1)
	if len(r.blurPool) != 1 {
		t.Fatalf("expected bounded blurPool len=1 across shifted TargetIdx, got %d", len(r.blurPool))
	}
	for y := 22; y < 82; y++ {
		mp, sp := pxAt(mPix3, W, 64, y), pxAt(swPix3, W, 64, y)
		for c := range 4 {
			if d := absDiffU8(mp[c], sp[c]); d > 2 {
				t.Fatalf("Frame 3 shifted TargetIdx blur mismatch at (64,%d): metal=%v software=%v", y, mp, sp)
			}
		}
	}
}

func buildMetalStripedProgressiveScene(w, h int, layerRect geom.RectF, blurRadius float32, progDir [2]float32, startFrac float32) *scene.GPUScene {
	sc := testScene(w, h, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	const stripeW = 4
	for x := 0; x < w; x += stripeW {
		c := float32(0)
		if (x/stripeW)%2 == 0 {
			c = 1
		}
		sc.Items = append(sc.Items, scene.Item{
			Geom:    [4]float32{float32(x), 0, stripeW, float32(h)},
			Color0:  [4]float32{c, c, c, 1},
			Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
			ClipIdx: scene.ClipNone,
		})
	}
	bgCount := uint32(len(sc.Items))
	sc.Items = append(sc.Items, scene.Item{
		Geom:    [4]float32{float32(layerRect.X), float32(layerRect.Y), float32(layerRect.W), float32(layerRect.H)},
		Color0:  [4]float32{0, 0, 0, 0},
		Param:   [4]float32{blurRadius, progDir[0], progDir[1], startFrac},
		Kind:    scene.PackItemKind(scene.KindBackdrop, 0, 0),
		ClipIdx: scene.ClipNone,
	})
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: bgCount, LayerOpIdx: -1},
		{FirstItem: bgCount, ItemCount: 1, LayerOpIdx: -1},
	}
	sc.LayerOps = []scene.LayerOp{
		{
			Kind:          scene.LayerOpBackdrop,
			SpanIdx:       1,
			EffectPad:     16,
			BlurRadius:    blurRadius,
			ProgDir:       progDir,
			ProgStartFrac: startFrac,
			Bounds:        layerRect,
		},
	}
	addTestBounds(sc)
	return sc
}

func metalStripeContrastAtRow(pix []byte, w, y int) int {
	pw := pxAt(pix, w, 50, y)
	pb := pxAt(pix, w, 54, y)
	return absDiffU8(pw[0], pb[0])
}

func TestMetalProgressiveBackdropBlurParityWithSoftware(t *testing.T) {
	const W, H = 128, 160
	layerRect := geom.RectF{X: 16, Y: 24, W: 96, H: 100}
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	t.Run("DirYMinus1", func(t *testing.T) {
		sc := buildMetalStripedProgressiveScene(W, H, layerRect, 12, [2]float32{0, -1}, 0)
		mPix, swPix := renderMetalAndSoftware(t, r, sc, scene.CullCPU, W, H, 1)
		topC, midC, botC := metalStripeContrastAtRow(mPix, W, 26), metalStripeContrastAtRow(mPix, W, 74), metalStripeContrastAtRow(mPix, W, 121)
		swTop, swMid, swBot := metalStripeContrastAtRow(swPix, W, 26), metalStripeContrastAtRow(swPix, W, 74), metalStripeContrastAtRow(swPix, W, 121)
		if topC > 40 || botC < 245 || !(topC < midC && midC < botC) {
			t.Fatalf("DirY=-1 contrast profile mismatch: metal=(top=%d mid=%d bot=%d) software=(top=%d mid=%d bot=%d)", topC, midC, botC, swTop, swMid, swBot)
		}
		if d := absDiffU8(uint8(min(midC, 255)), uint8(min(swMid, 255))); d > 25 {
			t.Fatalf("DirY=-1 mid contrast diverged from software: metal=%d software=%d", midC, swMid)
		}
	})

	t.Run("DirYPlus1", func(t *testing.T) {
		sc := buildMetalStripedProgressiveScene(W, H, layerRect, 12, [2]float32{0, 1}, 0)
		mPix, swPix := renderMetalAndSoftware(t, r, sc, scene.CullCPU, W, H, 1)
		topC, midC, botC := metalStripeContrastAtRow(mPix, W, 26), metalStripeContrastAtRow(mPix, W, 74), metalStripeContrastAtRow(mPix, W, 121)
		swTop, swMid, swBot := metalStripeContrastAtRow(swPix, W, 26), metalStripeContrastAtRow(swPix, W, 74), metalStripeContrastAtRow(swPix, W, 121)
		if topC < 245 || botC > 40 || !(botC < midC && midC < topC) {
			t.Fatalf("DirY=+1 contrast profile mismatch: metal=(top=%d mid=%d bot=%d) software=(top=%d mid=%d bot=%d)", topC, midC, botC, swTop, swMid, swBot)
		}
		if d := absDiffU8(uint8(min(midC, 255)), uint8(min(swMid, 255))); d > 25 {
			t.Fatalf("DirY=+1 mid contrast diverged from software: metal=%d software=%d", midC, swMid)
		}
	})

	t.Run("StartFracHalf", func(t *testing.T) {
		sc := buildMetalStripedProgressiveScene(W, H, layerRect, 12, [2]float32{0, -1}, 0.5)
		mPix, swPix := renderMetalAndSoftware(t, r, sc, scene.CullCPU, W, H, 1)
		topC, midC, botC := metalStripeContrastAtRow(mPix, W, 26), metalStripeContrastAtRow(mPix, W, 78), metalStripeContrastAtRow(mPix, W, 121)
		swTop, swMid, swBot := metalStripeContrastAtRow(swPix, W, 26), metalStripeContrastAtRow(swPix, W, 78), metalStripeContrastAtRow(swPix, W, 121)
		if topC > 40 || midC != 255 || botC != 255 {
			t.Fatalf("StartFrac=0.5 mismatch: metal=(top=%d mid=%d bot=%d) software=(top=%d mid=%d bot=%d)", topC, midC, botC, swTop, swMid, swBot)
		}
	})

	t.Run("NestedTBDRBackdrop", func(t *testing.T) {
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.Items = []scene.Item{
			// Outer background: dark gray
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.1, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			// Inside TBDR layer: red left, blue right
			{Geom: [4]float32{16, 16, 48, 96}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{64, 16, 48, 96}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Nested backdrop straddling red/blue split inside TBDR layer
			{Geom: [4]float32{48, 32, 32, 64}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{6, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.9, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
			{Kind: scene.LayerOpBackdrop, SpanIdx: 2, BlurRadius: 6, EffectPad: 8, Bounds: geom.RectF{X: 48, Y: 32, W: 32, H: 64}},
			{Kind: scene.LayerOpPop, SpanIdx: 3, Opacity: 0.9, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 2, LayerOpIdx: 0},
			{FirstItem: 3, ItemCount: 1, LayerOpIdx: 0},
		}
		addTestBounds(sc)
		mPix, swPix := renderMetalAndSoftware(t, r, sc, scene.CullCPU, W, H, 1)
		mp, sp := pxAt(mPix, W, 64, 64), pxAt(swPix, W, 64, 64)
		// Must sample blurred red+blue from memColorTex[0], not dark gray from mainFB!
		if mp[0] < 70 || mp[2] < 70 {
			t.Fatalf("nested TBDR backdrop failed to sample memColorTex: metal=%v software=%v", mp, sp)
		}
		for c := range 4 {
			if d := absDiffU8(mp[c], sp[c]); d > 12 {
				t.Fatalf("nested TBDR backdrop diverged from software: metal=%v software=%v", mp, sp)
			}
		}
	})
}

func TestMetalNestedLayerPushOpacityParityCPUGPU(t *testing.T) {
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// Warm up with a 1-target scene so targetSlots reslice+clear is exercised when jumping to 2 targets.
	warm := testScene(W, H, 1)
	warm.ClearColor = [4]float32{1, 1, 1, 1}
	warm.Items = []scene.Item{
		{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		{Geom: [4]float32{10, 10, 40, 40}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
	}
	warm.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.5, Bounds: geom.RectF{X: 10, Y: 10, W: 40, H: 40}},
		{Kind: scene.LayerOpPop, SpanIdx: 2, Opacity: 0.5, Bounds: geom.RectF{X: 10, Y: 10, W: 40, H: 40}},
	}
	warm.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
		{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
	}
	addTestBounds(warm)
	if _, err := r.Render(warm, compileTestPlan(r, warm, scene.CullCPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("warmup Render: %v", err)
	}
	_ = r.Present()

	sc := testScene(W, H, 1)
	sc.ClearColor = [4]float32{1, 1, 1, 1}
	sc.Items = []scene.Item{
		// Span 0: solid white background
		{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		// Span 1 (outer layer 0.85): red rect
		{Geom: [4]float32{16, 16, 96, 96}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// Span 2 (inner layer 0.7): green rect
		{Geom: [4]float32{32, 32, 64, 64}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// Span 3 (inner layer 0.7): translucent blue rect
		{Geom: [4]float32{48, 48, 32, 32}, Color0: [4]float32{0, 0, 0.5, 0.5}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// Span 4 (outer layer 0.85, after inner pop): yellow badge
		{Geom: [4]float32{20, 84, 24, 24}, Color0: [4]float32{1, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
	}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.85, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
		{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.7, Bounds: geom.RectF{X: 32, Y: 32, W: 64, H: 64}},
		{Kind: scene.LayerOpPop, SpanIdx: 4, Opacity: 0.7, Bounds: geom.RectF{X: 32, Y: 32, W: 64, H: 64}},
		{Kind: scene.LayerOpPop, SpanIdx: 5, Opacity: 0.85, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
	}
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
		{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
		{FirstItem: 2, ItemCount: 1, LayerOpIdx: 1},
		{FirstItem: 3, ItemCount: 1, LayerOpIdx: 1},
		{FirstItem: 4, ItemCount: 1, LayerOpIdx: 0},
	}
	addTestBounds(sc)

	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		mPix, swPix := renderMetalAndSoftware(t, r, sc, cull, W, H, 1)
		for _, pt := range [][2]int{{8, 8}, {24, 24}, {40, 40}, {64, 64}, {30, 96}} {
			mp, sp := pxAt(mPix, W, pt[0], pt[1]), pxAt(swPix, W, pt[0], pt[1])
			for c := range 4 {
				if d := absDiffU8(mp[c], sp[c]); d > 2 {
					t.Fatalf("cull=%v nested LayerOpPush mismatch at (%d,%d): metal=%v software=%v", cull, pt[0], pt[1], mp, sp)
				}
			}
		}
	}
}

func TestMetalPartialDirtyOverlappingAndFractionalNoDoubleBlend(t *testing.T) {
	const W, H = 128, 128
	const scale = 2
	r, err := NewOffscreenRenderer(W, H, scale)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		// Force full frame first so offscreen texture has baseline 50% premul red over black.
		r.needFullFrame = true
		sc := testScene(W, H, scale)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.Items = []scene.Item{
			{Geom: [4]float32{0, 0, 64, 64}, Color0: [4]float32{0.5, 0, 0, 0.5}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}}
		addTestBounds(sc)
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v full Render: %v", cull, err)
		}
		_ = r.Present()

		// Frame 2: overlapping + pixel-adjacent fractional DIP DirtyRects under partialDirty.
		// Rect 0 and Rect 1 overlap in DIP; Rect 1 (x1=25.3 -> px 51) and Rect 2 (x0=25.4 -> floor(50.8)=50) overlap on pixel col 50!
		sc.DirtyRects = []geom.RectF{
			{X: 5.3, Y: 5.3, W: 14.4, H: 14.4},
			{X: 12.2, Y: 8.1, W: 13.1, H: 14.3},
			{X: 25.4, Y: 8.1, W: 8.2, H: 14.3},
		}
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v partial Render: %v", cull, err)
		}
		_ = r.Present()
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		for y := range H {
			for x := range W {
				p := pxAt(buf, W, x, y)
				if absDiffU8(p[0], 128) > 3 || p[1] != 0 || p[2] != 0 || p[3] != 255 {
					t.Fatalf("cull=%v double-blend or fractional edge corruption at (%d,%d): got %v want ~[128 0 0 255]", cull, x, y, p)
				}
			}
		}
	}
}

func TestMetalFullPoolDirtySameStoreVersionUploads(t *testing.T) {
	const W, H = 64, 64
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	sc := testScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.StoreVersion = 7
	sc.FullPoolDirty = true
	sc.Items = []scene.Item{
		{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
	}
	addTestBounds(sc)
	for range 2 {
		if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), gpu.Resources{}); err != nil {
			t.Fatalf("Render red: %v", err)
		}
		_ = r.Present()
		sc.FullPoolDirty = false
	}
	// Mutate item to blue while keeping StoreVersion unchanged (7) and setting FullPoolDirty=true (DevHost composite transition).
	sc.Items[0].Color0 = [4]float32{0, 0, 1, 1}
	sc.FullPoolDirty = true
	if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("Render blue transition: %v", err)
	}
	_ = r.Present()
	buf := make([]byte, W*H*4)
	r.Readback(buf)
	if p := pxAt(buf, W, 32, 32); p[0] > 5 || p[2] < 250 {
		t.Fatalf("FullPoolDirty with unchanged StoreVersion failed to upload blue: got %v", p)
	}
}

func TestPurgedMaskAtlasRecoversOnTier1AAndDirectRender(t *testing.T) {
	const W, H = 64, 64
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	gSlot, _ := maskAtlas.Alloc(16, 16, 1)
	gPix := make([]byte, 16*16)
	for i := range gPix {
		gPix[i] = 255
	}
	maskAtlas.Put(gSlot, gPix, 16)
	res := gpu.Resources{MaskAtlas: maskAtlas}

	sc := testScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.Items = []scene.Item{{
		Geom:    [4]float32{16, 16, 16, 16},
		Color0:  [4]float32{1, 1, 1, 1},
		Param:   [4]float32{float32(gSlot.X) / 64, float32(gSlot.Y) / 64, 16.0 / 64, 16.0 / 64},
		Kind:    scene.PackItemKind(scene.KindGlyph, 0, uint8(scene.AtlasMask)),
		ClipIdx: scene.ClipNone,
		Extra0:  float32(gSlot.Page),
	}}
	addTestBounds(sc)

	renderAndCheckWhite := func(stage string) {
		t.Helper()
		if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), res); err != nil {
			t.Fatalf("%s: Render: %v", stage, err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("%s: Present: %v", stage, err)
		}
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		if px := pxAt(buf, W, 24, 24); px[0] < 220 || px[1] < 220 || px[2] < 220 {
			t.Fatalf("%s: glyph vanished after volatile purge! got pixel=%v, want white", stage, px)
		}
	}

	// 1. Initial render populates MaskAtlas GPU texture.
	renderAndCheckWhite("initial")

	// 2. Simulate hours idle in background: Hidden marks volatile, macOS purges backing store to Empty,
	//    then unoccluding transitions Hidden -> ResidencyTier1A (without Active!).
	r.SetResidency(gpu.ResidencyHidden)
	tex := r.store.atlasTexture(scene.AtlasMask, uint16(gSlot.Page))
	if tex == 0 {
		t.Fatal("expected live MaskAtlas texture")
	}
	msg1(tex, selSetPurgeableState, uintptr(mtlPurgeableStateEmpty))
	r.SetResidency(gpu.ResidencyTier1A)
	renderAndCheckWhite("after Hidden -> OS purge -> Tier1A")

	// 3. Simulate Render() arriving directly after LowMemory + OS purge before any Active transition.
	r.SetResidency(gpu.ResidencyLowMemory)
	tex = r.store.atlasTexture(scene.AtlasMask, uint16(gSlot.Page))
	if tex == 0 {
		t.Fatal("expected live MaskAtlas texture before second purge")
	}
	msg1(tex, selSetPurgeableState, uintptr(mtlPurgeableStateEmpty))
	renderAndCheckWhite("after LowMemory -> OS purge -> direct Render")
}

func TestMetalI420PlanarYUVMatchesNV12AndSoftware(t *testing.T) {
	const W, H = 64, 64
	const texW, texH = 16, 16
	cw, ch := gpu.ChromaSize420(texW, texH)
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()
	sw := software.NewRenderer(W, H, 1)
	defer sw.Destroy()
	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()

	cases := []struct {
		name string
		cs   gpu.YCbCrColorSpace
		rng  gpu.YCbCrRange
		y    byte
		u    byte
		v    byte
		pad  int
	}{
		{"BT709_Limited_Color", gpu.YCbCrBT709, gpu.YCbCrRangeLimited, 140, 80, 200, 0},
		{"BT601_Limited_Padded", gpu.YCbCrBT601, gpu.YCbCrRangeLimited, 160, 210, 90, 4},
		{"BT2020_Full_Color", gpu.YCbCrBT2020, gpu.YCbCrRangeFull, 180, 60, 190, 2},
		{"BT709_Limited_White", gpu.YCbCrBT709, gpu.YCbCrRangeLimited, 235, 128, 128, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			yStride := texW + tc.pad
			uStride := cw + tc.pad
			nvStride := cw*2 + tc.pad
			yBuf := make([]byte, yStride*texH)
			uBuf := make([]byte, uStride*ch)
			vBuf := make([]byte, uStride*ch)
			nvUV := make([]byte, nvStride*ch)
			for row := range texH {
				for col := range texW {
					yBuf[row*yStride+col] = tc.y
				}
			}
			for row := range ch {
				for col := range cw {
					uBuf[row*uStride+col] = tc.u
					vBuf[row*uStride+col] = tc.v
					nvUV[row*nvStride+col*2] = tc.u
					nvUV[row*nvStride+col*2+1] = tc.v
				}
			}

			hI420, ok := texReg.Register(gpu.ExternalTextureDesc{
				Kind:            gpu.ExternalHandleSoftwareBuffer,
				Width:           texW,
				Height:          texH,
				Format:          gpu.TexFormatI420,
				ColorSpace:      tc.cs,
				Range:           tc.rng,
				CPUPixels:       yBuf,
				CPUStride:       yStride,
				CPUChroma:       uBuf,
				CPUChromaV:      vBuf,
				CPUChromaStride: uStride,
			})
			if !ok {
				t.Fatal("Register I420 failed")
			}
			hNV12, ok := texReg.Register(gpu.ExternalTextureDesc{
				Kind:            gpu.ExternalHandleSoftwareBuffer,
				Width:           texW,
				Height:          texH,
				Format:          gpu.TexFormatNV12,
				ColorSpace:      tc.cs,
				Range:           tc.rng,
				CPUPixels:       yBuf,
				CPUStride:       yStride,
				CPUChroma:       nvUV,
				CPUChromaStride: nvStride,
			})
			if !ok {
				t.Fatal("Register NV12 failed")
			}
			res := gpu.Resources{Textures: texReg}

			sc := testScene(W, H, 1)
			sc.SceneFlags = scene.SceneFlagHasImages
			sc.Items = []scene.Item{
				{
					Geom:    [4]float32{4, 4, 24, 24},
					Color0:  [4]float32{1, 1, 1, 1},
					Param:   [4]float32{0, 0, 1, 1},
					Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(hI420)), 0),
					ClipIdx: scene.ClipNone,
					XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
				},
				{
					Geom:    [4]float32{36, 4, 24, 24},
					Color0:  [4]float32{1, 1, 1, 1},
					Param:   [4]float32{0, 0, 1, 1},
					Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(hNV12)), 0),
					ClipIdx: scene.ClipNone,
					XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
				},
			}
			addTestBounds(sc)

			if _, err := sw.Render(sc, nil, res); err != nil {
				t.Fatalf("software Render: %v", err)
			}
			swI420 := pxAt(sw.Pixels(), W, 16, 16)

			for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
				if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), res); err != nil {
					t.Fatalf("cull=%v Render: %v", cull, err)
				}
				_ = r.Present()
				buf := make([]byte, W*H*4)
				r.Readback(buf)
				pI420 := pxAt(buf, W, 16, 16)
				pNV12 := pxAt(buf, W, 48, 16)
				for c := range 4 {
					dNV := int(pI420[c]) - int(pNV12[c])
					if dNV < 0 {
						dNV = -dNV
					}
					if dNV > 1 {
						t.Fatalf("cull=%v I420 vs NV12 mismatch ch=%d: i420=%v nv12=%v", cull, c, pI420, pNV12)
					}
					dSW := int(pI420[c]) - int(swI420[c])
					if dSW < 0 {
						dSW = -dSW
					}
					if dSW > 2 {
						t.Fatalf("cull=%v Metal I420 vs Software I420 mismatch ch=%d: metal=%v sw=%v", cull, c, pI420, swI420)
					}
				}
			}
		})
	}
}

func TestMetalIncrementalPoolUploadsAndNoFalseBrushReupload(t *testing.T) {
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	if got := r.Caps().MaxInFlight; got != 3 {
		t.Fatalf("Caps().MaxInFlight = %d, want 3", got)
	}

	sc := testScene(W, H, 1)
	sc.StoreVersion = 1
	sc.BrushVersion = 1
	sc.FullPoolDirty = true
	// Populate large pools so full uploads are unmistakable vs incremental ranges.
	sc.Transforms = make([]scene.TransformGPU, 64)
	for i := range sc.Transforms {
		sc.Transforms[i] = scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)
	}
	sc.Clips = make([]scene.ClipNode, 32)
	for i := range sc.Clips {
		sc.Clips[i] = scene.ClipNode{Rect: [4]float32{0, 0, W, H}, ParentIdx: -1, Flags: uint32(scene.ClipFlagAxisRect)}
	}
	sc.Params = make([]scene.ParamEntry, 64)
	sc.Params[3] = scene.ParamEntry{Color: [4]float32{1, 0, 0, 1}}
	sc.Brushes = make([]scene.BrushGPU, 64)
	sc.Brushes[1] = scene.BrushGPU{
		Kind:   scene.BrushLinearGradient,
		P0:     [2]float32{0, 0},
		P1:     [2]float32{32, 0},
		Color0: [4]float32{0, 0, 1, 1},
		Color1: [4]float32{0, 0, 1, 1},
	}
	sc.GradStops = make([]scene.GradientStopGPU, 128)
	sc.Items = make([]scene.Item, 64)
	sc.Items[0] = scene.Item{
		Geom: [4]float32{0, 0, 32, 32}, Kind: scene.PackItemKind(scene.KindGradient, 1, 0),
		ClipIdx: scene.ClipNone,
	}
	sc.Items[1] = scene.Item{
		Geom: [4]float32{40, 0, 32, 32}, Color0: [4]float32{1, 0, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
	}
	sc.Items[2] = scene.Item{
		Geom: [4]float32{80, 0, 32, 32},
		Kind: scene.PackItemKind(scene.KindRect, 3, 0), ClipIdx: scene.ClipNone,
		XFFlags: scene.PackXFFlags(0, scene.FlagParamColor),
	}
	addTestBounds(sc)

	stepSlot := func() (gpu.FrameStats, []byte) {
		t.Helper()
		st, err := r.Render(sc, compileTestPlan(r, sc, scene.CullGPU, false), gpu.Resources{})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present: %v", err)
		}
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		r.curSlot = (r.curSlot + 1) % maxInFlight
		return st, buf
	}

	// Warm all 3 in-flight slots with epoch 1.
	sc.BeginPoolEpoch(scene.DirtyTrackAll)
	sc.MarkPoolDirty(scene.DirtyTrackTransforms, 0, uint32(len(sc.Transforms)))
	sc.MarkPoolDirty(scene.DirtyTrackClips, 0, uint32(len(sc.Clips)))
	sc.MarkPoolDirty(scene.DirtyTrackParams, 0, uint32(len(sc.Params)))
	for range maxInFlight {
		stepSlot()
		sc.FullPoolDirty = false
	}

	// Unrelated StoreVersion bump (item 1 -> green) + 1 dirty param (param 3 -> yellow).
	// BrushVersion stays 1 -> Brushes/GradStops/Transforms/Clips must NOT re-upload!
	sc.StoreVersion = 2
	sc.DirtyItemRanges = []scene.PoolRange{{Start: 1, Count: 1}}
	sc.Items[1].Color0 = [4]float32{0, 1, 0, 1}
	sc.Params[3].Color = [4]float32{1, 1, 0, 1}
	sc.BeginPoolEpoch(scene.DirtyTrackAll)
	sc.MarkPoolDirty(scene.DirtyTrackParams, 3, 1)
	st, buf := stepSlot()
	wantSparse := uint64(unsafe.Sizeof(scene.Item{}) + unsafe.Sizeof(scene.CullBounds{}) + unsafe.Sizeof(scene.ParamEntry{}))
	if st.UploadedBytes != wantSparse {
		t.Fatalf("unrelated StoreVersion bump uploaded %d bytes, want exact sparse %d bytes (no Brushes/Stops/Transforms/Clips re-upload)", st.UploadedBytes, wantSparse)
	}
	if p := pxAt(buf, W, 56, 16); p[1] < 240 || p[0] > 10 {
		t.Fatalf("item 1 not green after sparse update: %v", p)
	}
	if p := pxAt(buf, W, 96, 16); p[0] < 240 || p[1] < 240 || p[2] > 10 {
		t.Fatalf("item 2 param color not yellow after sparse DirtyParamRanges update: %v", p)
	}

	// BrushVersion bump -> uploads Brushes+GradStops without re-uploading all 64 Items/Bounds.
	sc.DirtyItemRanges = nil
	sc.StoreVersion = 3
	sc.BrushVersion = 2
	sc.Brushes[1].Color0 = [4]float32{0, 1, 1, 1}
	sc.Brushes[1].Color1 = [4]float32{0, 1, 1, 1}
	sc.BeginPoolEpoch(scene.DirtyTrackAll)
	stBrush, buf := stepSlot()
	fullItemsAndBounds := uint64(len(sc.Items)) * (uint64(unsafe.Sizeof(scene.Item{})) + uint64(unsafe.Sizeof(scene.CullBounds{})))
	brushesAndStops := uint64(len(sc.Brushes))*uint64(unsafe.Sizeof(scene.BrushGPU{})) + uint64(len(sc.GradStops))*uint64(unsafe.Sizeof(scene.GradientStopGPU{}))
	if stBrush.UploadedBytes >= brushesAndStops+fullItemsAndBounds {
		t.Fatalf("BrushVersion bump re-uploaded full Items/Bounds: got %d bytes", stBrush.UploadedBytes)
	}
	if p := pxAt(buf, W, 16, 16); p[1] < 240 || p[2] < 240 || p[0] > 10 {
		t.Fatalf("brush 1 gradient not cyan after BrushVersion bump: %v", p)
	}

	// Single-authority CPU PatchRec across all 3 slots (slot catches up even when another slot applied the patch).
	sc.Items[1].Color0 = [4]float32{1, 0, 1, 1}
	sc.Patches = []scene.PatchRec{{Item: sc.Items[1], Slot: 1, GlyphCount: 1, Flags: uint32(scene.PatchItem | scene.PatchBounds)}}
	sc.BeginPoolEpoch(scene.DirtyTrackAll)
	for s := range maxInFlight {
		stP, bufP := stepSlot()
		sc.Patches = sc.Patches[:0]
		if s == 2 && stP.UploadedBytes > 256 {
			t.Fatalf("expected sparse patch catch-up on slot 2, got %d bytes", stP.UploadedBytes)
		}
		if p := pxAt(bufP, W, 56, 16); p[0] < 240 || p[2] < 240 || p[1] > 10 {
			t.Fatalf("slot %d missed CPU PatchRec catch-up: got %v", s, p)
		}
	}

	// sameSnap length-change guard: growing Items without bumping SnapGen must still upload the new item.
	scSnap := testScene(W, H, 1)
	scSnap.SnapGen = 99
	scSnap.Items = []scene.Item{{
		Geom: [4]float32{0, 0, 32, 32}, Color0: [4]float32{1, 0, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
	}}
	addTestBounds(scSnap)
	if _, err := r.Render(scSnap, compileTestPlan(r, scSnap, scene.CullGPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("sameSnap frame 1: %v", err)
	}
	_ = r.Present()
	scSnap.Items = append(scSnap.Items, scene.Item{
		Geom: [4]float32{48, 48, 32, 32}, Color0: [4]float32{0, 1, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
	})
	addTestBounds(scSnap)
	if _, err := r.Render(scSnap, compileTestPlan(r, scSnap, scene.CullGPU, false), gpu.Resources{}); err != nil {
		t.Fatalf("sameSnap frame 2: %v", err)
	}
	_ = r.Present()
	buf2 := make([]byte, W*H*4)
	r.Readback(buf2)
	if p := pxAt(buf2, W, 64, 64); p[1] < 240 {
		t.Fatalf("sameSnap failed to detect Items growth: got %v", p)
	}
}

func TestMetalPartialDirtyCachedAndScratchNoWipeOrDoubleBlend(t *testing.T) {
	// METAL-04 Sub-bugs 1 & 2: partial dirty with cached layers must neither wipe the
	// preserved framebuffer nor double-blend disjoint translucent cached layers.
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		r.needFullFrame = true
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		// Span 0 (cached layer A on left [8..48], 50% red premul): disjoint from frame-2 dirty rect!
		// Span 1 (cached layer B on right [72..112], blue): overlaps frame-2 dirty rect!
		// Span 2 (background green rect at [8..48, 72..112]): outside dirty rect, must NOT be wiped!
		sc.Items = []scene.Item{
			{Geom: [4]float32{8, 8, 40, 40}, Color0: [4]float32{0.5, 0, 0, 0.5}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{72, 8, 40, 40}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{8, 72, 40, 40}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 2},
			{FirstItem: 2, ItemCount: 1, LayerOpIdx: -1},
		}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, Blend: scene.BlendNormal, CacheKey: 101, CacheGen: 1, Bounds: geom.RectF{X: 8, Y: 8, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 1},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1, Blend: scene.BlendNormal, CacheKey: 102, CacheGen: 1, Bounds: geom.RectF{X: 72, Y: 8, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		}
		addTestBounds(sc)

		// Frame 1: full frame populates baseline and bakes both cached layers.
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v frame 1: %v", cull, err)
		}
		_ = r.Present()

		// Frame 2..4: partial dirty strictly over cached layer B [72..112, 8..48].
		// Layer B opens mainRE first as RDGPassScratchGroup; must NOT wipe green rect (20, 90)
		// and must NOT double-blend disjoint 50% red layer A (20, 20).
		sc.Items[1].Color0 = [4]float32{1, 1, 0, 1}
		sc.LayerOps[2].CacheGen = 2
		sc.DirtyRects = []geom.RectF{{X: 72, Y: 8, W: 40, H: 40}}
		for frame := 0; frame < 3; frame++ {
			if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
				t.Fatalf("cull=%v partial frame %d: %v", cull, frame, err)
			}
			_ = r.Present()
		}
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		// Disjoint 50% red cached layer A must stay ~128 (NOT darkened to ~192/224 by double-blending!).
		if pA := pxAt(buf, W, 24, 24); absDiffU8(pA[0], 128) > 3 || pA[1] != 0 || pA[2] != 0 || pA[3] != 255 {
			t.Fatalf("cull=%v disjoint cached layer A double-blended/corrupted at (24,24): got %v want ~[128 0 0 255]", cull, pA)
		}
		// Unrelated preserved green rect at (24, 90) must NOT be wiped to clear color.
		if pG := pxAt(buf, W, 24, 90); pG[1] < 245 || pG[0] > 5 || pG[2] > 5 {
			t.Fatalf("cull=%v preserved mainFB wiped at (24,90): got %v want ~[0 255 0 255]", cull, pG)
		}
		// Dirty cached layer B at (90, 24) must update to yellow.
		if pB := pxAt(buf, W, 90, 24); pB[0] < 245 || pB[1] < 245 || pB[2] > 5 {
			t.Fatalf("cull=%v dirty cached layer B not updated at (90,24): got %v want ~[255 255 0 255]", cull, pB)
		}
	}
}

func TestMetalExportOnlyOnDirtyEmptyAndOffViewportCachedLayerGPUCull(t *testing.T) {
	// METAL-04 Sub-bugs 3 & 4 + MT-05: ExportOnly on DirtyEmpty & partially off-viewport
	// cached layer under >=1000 items (CullGPU) and CullCPU.
	const W, H = 128, 128
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		r.needFullFrame = true
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		// Add >=1000 filler rects in span 0 (mainFB) to exercise full CullGPU pipeline.
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{0, 0, 128, 128}, Color0: [4]float32{0, 0, 1, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		})
		for i := 0; i < 1024; i++ {
			x := float32((i % 32) * 2)
			y := float32((i / 32) * 2)
			sc.Items = append(sc.Items, scene.Item{
				Geom: [4]float32{x, y, 1, 1}, Color0: [4]float32{0, 0, 1, 1},
				Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			})
		}
		// Span 1: partially off-viewport cached layer [-32..64, 16..64], solid green.
		cachedItemIdx := uint32(len(sc.Items))
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{-32, 16, 96, 48}, Color0: [4]float32{0, 1, 0, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		})
		// Span 2: ExportOnly red rect [200..232, 200..232] (completely outside main viewport!).
		expItemIdx := uint32(len(sc.Items))
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{200, 200, 32, 32}, Color0: [4]float32{1, 0, 0, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		})
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: cachedItemIdx, LayerOpIdx: -1},
			{FirstItem: cachedItemIdx, ItemCount: 1, LayerOpIdx: 0},
			{FirstItem: expItemIdx, ItemCount: 1, LayerOpIdx: 2},
		}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1, Blend: scene.BlendNormal, CacheKey: 777, CacheGen: 1, Bounds: geom.RectF{X: -32, Y: 16, W: 96, H: 48}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpExport, SpanIdx: 2, SpanCount: 1, ExportID: 9, ExportOnly: true, Bounds: geom.RectF{X: 200, Y: 200, W: 32, H: 32}},
		}
		addTestBounds(sc)

		// Frame 1: full render bakes partially off-viewport cached layer [-32..64] AND ExportOnly [200..232].
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v frame 1: %v", cull, err)
		}
		_ = r.Present()

		// Frame 2: DirtyEmpty (offscreen dirty rect [500, 500, 20, 20]), mutate ExportOnly to magenta.
		// MainFB must stay untouched (blue at (100,100), green at (16,32)), while ExportOnly MUST update to magenta!
		sc.Items[expItemIdx].Color0 = [4]float32{1, 0, 1, 1}
		sc.Items[0].Color0 = [4]float32{1, 1, 1, 1} // would turn mainFB white if DirtyEmpty wrongly fell back to DirtyFull!
		sc.DirtyRects = []geom.RectF{{X: 500, Y: 500, W: 20, H: 20}}
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v DirtyEmpty frame 2: %v", cull, err)
		}
		_ = r.Present()

		mainBuf := make([]byte, W*H*4)
		r.Readback(mainBuf)
		if p := pxAt(mainBuf, W, 100, 100); p[2] < 245 || p[0] > 5 || p[1] > 5 {
			t.Fatalf("cull=%v DirtyEmpty overwrote preserved mainFB at (100,100): got %v want ~[0 0 255 255]", cull, p)
		}
		expBuf := make([]byte, 32*32*4)
		if _, ew, eh, ok := r.ReadbackExportPass(9, expBuf); !ok || ew != 32 || eh != 32 {
			t.Fatalf("cull=%v ReadbackExportPass(9) failed: ok=%v %dx%d", cull, ok, ew, eh)
		}
		if pE := pxAt(expBuf, 32, 16, 16); pE[0] < 245 || pE[2] < 245 || pE[1] > 5 {
			t.Fatalf("cull=%v ExportOnly on DirtyEmpty culled blank/stale at (16,16): got %v want ~[255 0 255 255]", cull, pE)
		}

		// Frame 3: scroll cached layer right by +40 so its previously off-viewport [-32..0) strip
		// now sits at [+8..+40) in mainFB via a CACHE HIT (same CacheKey=777, CacheGen=1)!
		sc.Items[0].Color0 = [4]float32{0, 0, 1, 1}
		sc.LayerOps[0].Bounds = geom.RectF{X: 8, Y: 16, W: 96, H: 48}
		sc.DirtyRects = nil
		r.needFullFrame = true
		st3, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{})
		if err != nil {
			t.Fatalf("cull=%v scrolled cache-hit frame 3: %v", cull, err)
		}
		_ = r.Present()
		if st3.CachedLayerHits != 1 {
			t.Fatalf("cull=%v expected CachedLayerHits=1 on scrolled cached layer, got %d", cull, st3.CachedLayerHits)
		}
		r.Readback(mainBuf)
		// Pixel (16, 32) came from the [-32..0) off-viewport strip baked on Frame 1!
		if pS := pxAt(mainBuf, W, 16, 32); pS[1] < 245 || pS[0] > 5 || pS[2] > 5 {
			t.Fatalf("cull=%v off-viewport strip of cached layer was truncated during bake: got %v want ~[0 255 0 255]", cull, pS)
		}
	}
}

func TestMetalPartialDirtyDisjointCacheMissNestedChildNoHalfBake(t *testing.T) {
	// Regression test for partial-dirty cache poisoning: a cache-miss static cached layer T0
	// disjoint from activeDirty containing a nested child opacity+blur layer T1 BEFORE a direct
	// span S1 of T0 must skip T1, T1's blur, T1->T0 composite, and S1 completely — never
	// allocating a half-baked r.cacheRTs[T0] entry missing S1.
	const W, H = 128, 64
	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		r, err := NewOffscreenRenderer(W, H, 1)
		if err != nil {
			t.Fatalf("cull=%v NewOffscreenRenderer: %v", cull, err)
		}
		defer r.Destroy()

		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 1, 1}
		sc.Items = []scene.Item{
			// Span 0 (mainFB): left-side indicator [0..32, 0..64]
			{Geom: [4]float32{0, 0, 32, 64}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Span 1 (child T1 inside T0): left half of T0 [64..96, 0..64], solid red inside 50% opacity + blur child
			{Geom: [4]float32{64, 0, 32, 64}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Span 2 (direct span S1 of T0): right half of T0 [96..128, 0..64], solid green
			{Geom: [4]float32{96, 0, 32, 64}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 1},
			{FirstItem: 2, ItemCount: 1, LayerOpIdx: 0},
		}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1, Blend: scene.BlendNormal, CacheKey: 888, CacheGen: 1, Bounds: geom.RectF{X: 64, Y: 0, W: 64, H: 64}},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.5, Blend: scene.BlendNormal, BlurRadius: 2, Bounds: geom.RectF{X: 64, Y: 0, W: 32, H: 64}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
		}
		addTestBounds(sc)

		// Frame 1: establish mainFB baseline, then evict T0 from cacheRTs via Hidden->Active
		// (simulating LRU/residency eviction while offscreenTex stays preserved for partialDirty).
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v frame 1: %v", cull, err)
		}
		_ = r.Present()
		r.SetResidency(gpu.ResidencyHidden)
		r.SetResidency(gpu.ResidencyActive)
		if r.cacheRTs[888] != nil {
			t.Fatalf("cull=%v expected cacheRTs[888] evicted under ResidencyHidden", cull)
		}

		// Frame 2: partialDirty on [0..32, 0..64] strictly disjoint from T0 [64..128, 0..64].
		// Must NOT allocate/poison cacheRTs[888] and must skip the nested blur pass!
		sc.Items[0].Color0 = [4]float32{1, 1, 0, 1}
		sc.DirtyRects = []geom.RectF{{X: 0, Y: 0, W: 32, H: 64}}
		st2, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{})
		if err != nil {
			t.Fatalf("cull=%v frame 2 partialDirty: %v", cull, err)
		}
		_ = r.Present()
		if r.cacheRTs[888] != nil {
			t.Fatalf("cull=%v disjoint partialDirty frame half-baked cacheRTs[888]!", cull)
		}
		if st2.BlurPasses != 0 {
			t.Fatalf("cull=%v disjoint partialDirty executed %d blur passes inside skipped cached layer, want 0", cull, st2.BlurPasses)
		}

		// Frame 3: partialDirty touching T0 [64..128, 0..64] -> full bake of T0 (T1 + S1).
		sc.DirtyRects = []geom.RectF{{X: 64, Y: 0, W: 64, H: 64}}
		st3, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{})
		if err != nil {
			t.Fatalf("cull=%v frame 3 bake: %v", cull, err)
		}
		_ = r.Present()
		if st3.CachedLayerHits != 0 || st3.CachedLayerMisses != 1 {
			t.Fatalf("cull=%v frame 3 expected clean cache miss (hits=%d misses=%d)", cull, st3.CachedLayerHits, st3.CachedLayerMisses)
		}

		// Frame 4: full render hits cached T0 — BOTH child T1 (50% red over blue) AND direct span S1 (solid green) must be present!
		sc.DirtyRects = nil
		r.needFullFrame = true
		st4, err := r.Render(sc, compileTestPlan(r, sc, cull, false), gpu.Resources{})
		if err != nil {
			t.Fatalf("cull=%v frame 4 cache hit: %v", cull, err)
		}
		_ = r.Present()
		if st4.CachedLayerHits != 1 {
			t.Fatalf("cull=%v frame 4 expected CachedLayerHits=1, got %d", cull, st4.CachedLayerHits)
		}

		buf := make([]byte, W*H*4)
		if _, _, _, ok := r.Readback(buf); !ok {
			t.Fatalf("cull=%v Readback frame 4 failed", cull)
		}
		// Direct span S1 at (112, 32) MUST be solid green (not missing from a half-baked cache)!
		if pS1 := pxAt(buf, W, 112, 32); pS1[1] < 245 || pS1[0] > 5 || pS1[2] > 5 {
			t.Fatalf("cull=%v cached layer direct span S1 missing (half-baked cache!): got %v want ~[0 255 0 255]", cull, pS1)
		}
		// Nested child T1 at (80, 32) MUST be ~50% red over blue (~128, 0, 128, 255).
		if pT1 := pxAt(buf, W, 80, 32); pT1[0] < 100 || pT1[0] > 155 || pT1[2] < 100 || pT1[2] > 155 || pT1[1] > 10 {
			t.Fatalf("cull=%v cached layer nested child T1 corrupted: got %v want ~[128 0 128 255]", cull, pT1)
		}
	}
}

func TestMetalVolatileBufferResidencyAndDirectWakeup(t *testing.T) {
	// METAL-07 + MT-03: verify that:
	// 1. SetResidency(Hidden) detaches r1.resSet from the shared queue and removes volatile
	//    buffers/images from r1.resSet so sibling renderer r2 on the same dev.queue is unaffected.
	// 2. Waking r1 with a sparse scene where previously >=16 KiB buffers (brushes, clips,
	//    texSlotMap) remain volatile substitutes zeroBuf cleanly (never binds volatile buffers
	//    or keeps them in an attached residency set).
	// 3. Direct Render() + Readback() from ResidencyLowMemory without SetResidency(Active)
	//    self-heals r1.resSet under MTL_DEBUG_LAYER=1.
	const W, H = 64, 64
	dev, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	defer dev.Close()

	r1, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		t.Fatalf("newOffscreenMode(r1): %v", err)
	}
	defer r1.Destroy()
	r2, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		t.Fatalf("newOffscreenMode(r2): %v", err)
	}
	defer r2.Destroy()

	imgs := gpu.NewImageCache(1 << 20)
	redPix := make([]byte, 16*16*4)
	for i := 0; i < len(redPix); i += 4 {
		redPix[i], redPix[i+3] = 255, 255
	}
	imgs.Put(1, 16, 16, 64, gpu.FormatRGBA8Premul, redPix)
	resWithImg := gpu.Resources{Images: imgs}

	// Build a rich scene with >=16 KiB brushes, clips, params, items, plus an image (128 KiB texSlotMap).
	rich := testScene(W, H, 1)
	rich.ClearColor = [4]float32{0, 0, 0, 1}
	for range 320 {
		rich.Brushes = append(rich.Brushes, scene.BrushGPU{Kind: scene.BrushSolid, Color0: [4]float32{1, 0, 0, 1}})
		rich.GradStops = append(rich.GradStops, scene.GradientStopGPU{Color: [4]float32{1, 0, 0, 1}})
		rich.Clips = append(rich.Clips, scene.ClipNode{Rect: [4]float32{0, 0, W, H}, ParentIdx: scene.ClipNone, Flags: uint32(scene.ClipFlagAxisRect)})
		rich.Params = append(rich.Params, scene.ParamEntry{Scalars: [4]float32{1, 2, 3, 4}})
	}
	rich.Items = append(rich.Items, scene.Item{
		Geom:    [4]float32{8, 8, 32, 32},
		Color0:  [4]float32{1, 1, 1, 1},
		Param:   [4]float32{0, 0, 1, 1},
		Kind:    scene.PackItemKind(scene.KindImage, 1, 0),
		ClipIdx: 0,
	})
	addTestBounds(rich)

	// Build a sparse scene (no brushes, no gradStops, no clips, no params, no images)
	// that leaves those >=16 KiB buffers volatile on wake.
	sparse := testScene(W, H, 1)
	sparse.ClearColor = [4]float32{0, 0, 0, 1}
	sparse.Items = []scene.Item{{
		Geom:    [4]float32{8, 8, 48, 48},
		Color0:  [4]float32{0, 0, 1, 1},
		Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
		ClipIdx: scene.ClipNone,
	}}
	addTestBounds(sparse)

	for _, cull := range []scene.CullMode{scene.CullGPU, scene.CullCPU} {
		if _, err := r1.Render(rich, compileTestPlan(r1, rich, cull, false), resWithImg); err != nil {
			t.Fatalf("cull=%v rich Render: %v", cull, err)
		}
		if err := r1.Present(); err != nil {
			t.Fatalf("cull=%v rich Present: %v", cull, err)
		}
		if r1.Caps().HasResidencySet != dev.hasResidencySet {
			t.Fatalf("cull=%v Caps().HasResidencySet=%v want %v", cull, r1.Caps().HasResidencySet, dev.hasResidencySet)
		}
		if dev.hasResidencySet {
			if !r1.resSet.active() || !r1.resSet.attached || !r1.resSet.resident {
				t.Fatalf("cull=%v expected r1.resSet attached & resident after rich render", cull)
			}
		} else if r1.resSet.active() || r1.resSet.attached || r1.resSet.resident {
			t.Fatalf("cull=%v expected inactive r1.resSet when device lacks MTLResidencySet", cull)
		}
		buf := make([]byte, W*H*4)
		if _, _, _, ok := r1.Readback(buf); !ok {
			t.Fatalf("cull=%v rich Readback failed", cull)
		}
		if p := pxAt(buf, W, 24, 24); p[0] < 245 || p[1] > 5 || p[2] > 5 {
			t.Fatalf("cull=%v rich image pixel(24,24)=%v, want red (useResource fallback check)", cull, p)
		}

		// Transition r1 to Hidden -> detaches residency set and marks slot buffers volatile + removed.
		r1.SetResidency(gpu.ResidencyHidden)
		if dev.hasResidencySet && (r1.resSet.attached || r1.resSet.resident) {
			t.Fatalf("cull=%v expected r1.resSet detached under ResidencyHidden", cull)
		}
		slot := &r1.slots[r1.curSlot]
		if !slot.brushes.volatile || !slot.texSlotMap.volatile {
			t.Fatalf("cull=%v expected brushes/texSlotMap volatile under Hidden", cull)
		}
		if dev.hasResidencySet {
			if _, ok := r1.resSet.tracked[slot.brushes.buf]; ok {
				t.Fatalf("cull=%v volatile brushes buffer still tracked in r1.resSet", cull)
			}
			if _, ok := r1.resSet.tracked[slot.texSlotMap.buf]; ok {
				t.Fatalf("cull=%v volatile texSlotMap buffer still tracked in r1.resSet", cull)
			}
		}

		// Sibling r2 renders on the same shared dev.queue while r1 is Hidden.
		if _, err := r2.Render(sparse, compileTestPlan(r2, sparse, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v sibling r2 Render while r1 Hidden: %v", cull, err)
		}
		if err := r2.Present(); err != nil {
			t.Fatalf("cull=%v sibling r2 Present: %v", cull, err)
		}

		// Case A: Hidden -> Active with sparse scene (unused brushes/texSlotMap stay volatile;
		// liveBuf must substitute zeroBuf and never re-add them to r1.resSet).
		r1.SetResidency(gpu.ResidencyActive)
		if _, err := r1.Render(sparse, compileTestPlan(r1, sparse, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v sparse Render after Hidden->Active: %v", cull, err)
		}
		if err := r1.Present(); err != nil {
			t.Fatalf("cull=%v sparse Present after Hidden->Active: %v", cull, err)
		}
		if !slot.brushes.volatile || liveBuf(&slot.brushes, r1.zeroBuf.buf) != r1.zeroBuf.buf {
			t.Fatalf("cull=%v expected unused volatile brushes buffer to fall back to zeroBuf", cull)
		}
		if dev.hasResidencySet {
			if _, ok := r1.resSet.tracked[slot.brushes.buf]; ok {
				t.Fatalf("cull=%v unused volatile brushes buffer re-entered r1.resSet", cull)
			}
		}
		if _, _, _, ok := r1.Readback(buf); !ok {
			t.Fatalf("cull=%v Readback after Active failed", cull)
		}
		if p := pxAt(buf, W, 32, 32); p[2] < 245 || p[0] > 5 || p[1] > 5 {
			t.Fatalf("cull=%v Active sparse render pixel(32,32)=%v, want blue", cull, p)
		}

		// Case B: LowMemory -> direct Render() + Readback() WITHOUT SetResidency(Active) (MT-03).
		sparse.Items[0].Color0 = [4]float32{0, 1, 0, 1}
		r1.SetResidency(gpu.ResidencyLowMemory)
		if dev.hasResidencySet && (r1.resSet.attached || r1.resSet.resident) {
			t.Fatalf("cull=%v expected r1.resSet detached under LowMemory", cull)
		}
		if _, err := r1.Render(sparse, compileTestPlan(r1, sparse, cull, false), gpu.Resources{}); err != nil {
			t.Fatalf("cull=%v direct Render from LowMemory: %v", cull, err)
		}
		if err := r1.Present(); err != nil {
			t.Fatalf("cull=%v direct Present from LowMemory: %v", cull, err)
		}
		if dev.hasResidencySet && (!r1.resSet.attached || !r1.resSet.resident) {
			t.Fatalf("cull=%v expected direct Render from LowMemory to self-heal r1.resSet", cull)
		}
		if _, _, _, ok := r1.Readback(buf); !ok {
			t.Fatalf("cull=%v Readback after direct LowMemory Render failed", cull)
		}
		if p := pxAt(buf, W, 32, 32); p[1] < 245 || p[0] > 5 || p[2] > 5 {
			t.Fatalf("cull=%v direct LowMemory render pixel(32,32)=%v, want green", cull, p)
		}
		sparse.Items[0].Color0 = [4]float32{0, 0, 1, 1}
	}
}

func TestMetalHiddenActiveImageTexSlotMapNoAliasing(t *testing.T) {
	// METAL-MISSED-01: when texSlotMap survives Hidden -> Active (setPurgeableState
	// returns NonVolatile without reallocation), ensureTexSlotMap MUST sparsely clear
	// stale slot.texSlotClear entries so KindImage items never vanish or alias stale slots.
	const W, H = 64, 64
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	imgs := gpu.NewImageCache(1 << 20)
	mkSolid := func(r, g, b byte) []byte {
		p := make([]byte, 16*16*4)
		for i := 0; i < len(p); i += 4 {
			p[i], p[i+1], p[i+2], p[i+3] = r, g, b, 255
		}
		return p
	}
	imgs.Put(1, 16, 16, 64, gpu.FormatRGBA8Premul, mkSolid(255, 0, 0))
	imgs.Put(2, 16, 16, 64, gpu.FormatRGBA8Premul, mkSolid(0, 255, 0))
	res := gpu.Resources{Images: imgs}

	mkImgScene := func(leftID, rightID uint16) *scene.GPUScene {
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.Items = []scene.Item{
			{Geom: [4]float32{4, 16, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(leftID), 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{36, 16, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(rightID), 0), ClipIdx: scene.ClipNone},
		}
		addTestBounds(sc)
		return sc
	}

	// Frame 1: left=red(1), right=green(2).
	sc1 := mkImgScene(1, 2)
	if _, err := r.Render(sc1, compileTestPlan(r, sc1, scene.CullCPU, false), res); err != nil {
		t.Fatalf("Frame 1 Render: %v", err)
	}
	_ = r.Present()
	if len(r.slots[r.curSlot].texSlotClear) == 0 {
		t.Fatal("expected non-empty texSlotClear after image render")
	}

	// Hidden -> Active without forcing OS purge (texSlotMap survives in place!).
	r.SetResidency(gpu.ResidencyHidden)
	if !r.slots[r.curSlot].texSlotMap.volatile {
		t.Fatal("expected texSlotMap to be volatile under ResidencyHidden")
	}
	r.SetResidency(gpu.ResidencyActive)

	// Frame 2: swap images (left=green(2), right=red(1)). Stale texSlotMap entries would
	// skip binding/uploading images and render blank or swapped colors!
	sc2 := mkImgScene(2, 1)
	if _, err := r.Render(sc2, compileTestPlan(r, sc2, scene.CullCPU, false), res); err != nil {
		t.Fatalf("Frame 2 Render after Hidden->Active: %v", err)
	}
	_ = r.Present()

	buf := make([]byte, W*H*4)
	if _, _, _, ok := r.Readback(buf); !ok {
		t.Fatal("Readback Frame 2 failed")
	}
	if pL := pxAt(buf, W, 16, 28); pL[1] < 245 || pL[0] > 5 || pL[2] > 5 {
		t.Fatalf("Frame 2 left image (ID 2 green) aliased/vanished after Hidden->Active: got %v want ~[0 255 0 255]", pL)
	}
	if pR := pxAt(buf, W, 48, 28); pR[0] < 245 || pR[1] > 5 || pR[2] > 5 {
		t.Fatalf("Frame 2 right image (ID 1 red) aliased/vanished after Hidden->Active: got %v want ~[255 0 0 255]", pR)
	}

	// Hidden -> ResetSession -> Active -> Frame 3 must also recover cleanly.
	r.SetResidency(gpu.ResidencyHidden)
	r.ResetSession()
	r.SetResidency(gpu.ResidencyActive)
	if _, err := r.Render(sc1, compileTestPlan(r, sc1, scene.CullCPU, false), res); err != nil {
		t.Fatalf("Frame 3 Render after Hidden->ResetSession->Active: %v", err)
	}
	_ = r.Present()
	if _, _, _, ok := r.Readback(buf); !ok {
		t.Fatal("Readback Frame 3 failed")
	}
	if pL := pxAt(buf, W, 16, 28); pL[0] < 245 || pL[1] > 5 || pL[2] > 5 {
		t.Fatalf("Frame 3 left image (ID 1 red) failed after ResetSession: got %v", pL)
	}
}

func TestMetalResidencyReadyConcurrentRace(t *testing.T) {
	// METAL-10: concurrent Ready() vs SetResidency() must be race-free under -race.
	r, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			_ = r.Ready(nil)
		}
	}()
	go func() {
		defer wg.Done()
		tiers := []gpu.ResidencyTier{gpu.ResidencyTier1A, gpu.ResidencyActive, gpu.ResidencyHidden, gpu.ResidencyActive}
		for i := range 20 {
			r.SetResidency(tiers[i%len(tiers)])
		}
	}()
	wg.Wait()
}

func TestMetalBackdropROIAlignmentAndPureSpanGPUCull(t *testing.T) {
	const W, H = 200, 160
	const scale = 2
	r, err := NewOffscreenRenderer(W*scale, H*scale, scale)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// Fractional backdrop origin (Y=33.3 DIP -> 66.6 px -> ox=0, oy=66 px -> 33.0 DIP)
	// in its own pure KindBackdrop span must:
	// 1. Keep GPU culling enabled (no forced CPU drawList expansion).
	// 2. Align texMetasHost[1].ROIRect with the exact floored sampled DIP origin (33.0, not 33.3).
	sc := testScene(W, H, scale)
	sc.ClearColor = [4]float32{0.1, 0.1, 0.1, 1}
	sc.Items = []scene.Item{
		{
			Geom:    [4]float32{0, 0, W, H},
			Color0:  [4]float32{0.2, 0.4, 0.8, 1},
			Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
			ClipIdx: scene.ClipNone,
		},
		{
			Geom:    [4]float32{0, 33.3, W, 32},
			Color0:  [4]float32{0, 0, 0, 0},
			Param:   [4]float32{8, 0, -1, 0},
			Kind:    scene.PackItemKind(scene.KindBackdrop, 0, 0),
			ClipIdx: scene.ClipNone,
		},
	}
	addTestBounds(sc)
	sc.LayerOps = []scene.LayerOp{
		{
			Kind:       scene.LayerOpBackdrop,
			BlurRadius: 8,
			EffectPad:  0,
			ProgDir:    [2]float32{0, -1},
			Bounds:     geom.RectF{X: 0, Y: 33.3, W: W, H: 32},
			SpanIdx:    1,
		},
	}
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
		{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0, DepthBiasPassA: false, Bounds: geom.RectF{X: 0, Y: 33.3, W: W, H: 32}},
	}
	plan := compileTestPlan(r, sc, scene.CullGPU, false)
	if _, err := r.Render(sc, plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if len(r.drawList.DrawIndices) != 0 {
		t.Fatalf("pure-backdrop span unexpectedly forced CPU culling (DrawIndices=%d)", len(r.drawList.DrawIndices))
	}
	if r.backdropCount != 1 {
		t.Fatalf("backdropCount = %d, want 1", r.backdropCount)
	}
	gotROI := r.texMetasHost[1].ROIRect
	// Check that ROIRect.Y is an exact physical pixel boundary (multiple of 0.5 DIP at scale=2).
	if py := float64(gotROI[1]) * scale; math.Abs(py-math.Round(py)) > 1e-4 {
		t.Fatalf("texMetasHost[1].ROIRect.Y = %v (%.4f px), want exact physical pixel boundary", gotROI[1], py)
	}
	buf := make([]byte, W*scale*H*scale*4)
	if _, _, _, ok := r.Readback(buf); !ok {
		t.Fatal("Readback failed")
	}
	if px := pxAt(buf, W*scale, W, 90); px[2] < 150 {
		t.Fatalf("expected blurred blue backdrop pixel at (W,90), got %v", px)
	}
}
