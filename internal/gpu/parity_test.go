//go:build darwin

package gpu_test

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/metal"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/gpu/vulkan"
)

func isVulkanUnavailable(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "dlopen failed") ||
		strings.Contains(s, "VkResult=-9") ||
		strings.Contains(s, "no compatible physical device") ||
		strings.Contains(s, "no physical devices found")
}

func compilePlanFor(r gpu.Renderer, sc *scene.GPUScene, cull scene.CullMode) *gpu.RDGPlan {
	var c gpu.RDGCompiler
	var plan gpu.RDGPlan
	c.Compile(sc, r.Caps(), cull, geom.RectF{W: float64(sc.LayoutWidth), H: float64(sc.LayoutHeight)}, &plan)
	return &plan
}

func fillTestBounds(sc *scene.GPUScene) {
	var oldBuckets []uint32
	if len(sc.Bounds) == len(sc.Items) {
		oldBuckets = make([]uint32, len(sc.Bounds))
		for i, b := range sc.Bounds {
			oldBuckets[i] = b.PSOBucket
		}
	}
	sc.Bounds = sc.Bounds[:0]
	for idx, it := range sc.Items {
		gc := uint32(1)
		if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindGlyphRun {
			gc = uint32(max(int(it.Param[1]), 1))
		}
		var bucket uint32
		if oldBuckets != nil {
			bucket = oldBuckets[idx]
		}
		sc.Bounds = append(sc.Bounds, scene.CullBounds{
			LX0: it.Geom[0] - 8, LY0: it.Geom[1] - 8,
			LX1: it.Geom[0] + it.Geom[2] + 8, LY1: it.Geom[1] + it.Geom[3] + 8,
			XFFlags: it.XFFlags, GlyphCount: gc, PSOBucket: bucket,
		})
	}
	for sIdx, sp := range sc.Spans {
		end := min(int(sp.FirstItem+sp.ItemCount), len(sc.Bounds))
		for i := int(sp.FirstItem); i < end; i++ {
			sc.Bounds[i].SpanID = uint32(sIdx)
		}
	}
}

func maxPixelDiff(a, b []byte) (maxDiff int, diffCount int, gt1Count int) {
	for i := range len(a) {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d > 0 {
			diffCount++
			if d > 1 {
				gt1Count++
			}
			if d > maxDiff {
				maxDiff = d
			}
		}
	}
	return maxDiff, diffCount, gt1Count
}

func TestMetalSoftwareDifferentialFuzz(t *testing.T) {
	const W, H = 192, 192
	mtlR, err := metal.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("metal.NewOffscreenRenderer: %v", err)
	}
	defer mtlR.Destroy()
	swR := software.NewRenderer(W, H, 1)
	defer swR.Destroy()

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	gSlot, _ := maskAtlas.Alloc(8, 8, 1)
	gPix := make([]byte, 64)
	for i := range gPix {
		gPix[i] = 255
	}
	maskAtlas.Put(gSlot, gPix, 8)

	imgs := gpu.NewImageCache(1 << 20)
	imgPix := make([]byte, 16*16*4)
	for i := 0; i < len(imgPix); i += 4 {
		imgPix[i], imgPix[i+1], imgPix[i+2], imgPix[i+3] = 40, 180, 220, 255
	}
	imgs.Put(1, 16, 16, 64, gpu.FormatRGBA8Premul, imgPix)

	ct := scene.NewCurveTable()
	curveID, curveBBox, _ := ct.Intern(7, true, func(cb *scene.CurveBuilder) {
		cb.MoveTo(20, 20)
		cb.LineTo(68, 20)
		cb.LineTo(68, 68)
		cb.LineTo(20, 68)
		cb.Close()
	})
	res := gpu.Resources{MaskAtlas: maskAtlas, Images: imgs}

	// 1. Randomized multi-primitive fuzz across 6 seeds.
	for seed := range uint64(6) {
		rng := rand.New(rand.NewPCG(seed+1, 0x9e3779b97f4a7c15))
		sc := &scene.GPUScene{
			LayoutWidth:  W,
			LayoutHeight: H,
			Scale:        1,
			ClearColor:   [4]float32{0.05, 0.08, 0.12, 1},
			Transforms:   []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Params:       []scene.ParamEntry{{}, {Color: [4]float32{0.2, 0.85, 0.35, 1}}},
			Clips: []scene.ClipNode{
				{Rect: [4]float32{16, 16, 160, 160}, Radii: [4]float32{8, 8, 8, 8}, ParentIdx: -1, XFIdx: 0, Flags: uint32(scene.ClipFlagUniform)},
			},
			GlyphMetrics: []scene.GlyphMetric{
				{U0: float32(gSlot.X) / 64, V0: float32(gSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(gSlot.Page)},
			},
			Glyphs: []scene.GlyphInst{
				{DXQ4: 0, DYQ4: 0, MetricIdx: 0},
				{DXQ4: 10 * 16, DYQ4: 0, MetricIdx: 0},
			},
			CurveShapes:  append([]scene.CurveShapeGPU(nil), ct.Shapes()...),
			CurveSegs:    append([]scene.CurveSegGPU(nil), ct.Segs()...),
			CurveBands:   append([]scene.CurveBandGPU(nil), ct.Bands()...),
			CurveIndices: append([]uint32(nil), ct.Indices()...),
		}

		// Background + randomized solid/clipped/squircle/param-color rects + glyphs + slug curve + image.
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.15, 0.2, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
		})
		for range 12 {
			x := float32(rng.IntN(140))
			y := float32(rng.IntN(140))
			w := float32(16 + rng.IntN(40))
			h := float32(16 + rng.IntN(40))
			var col [4]float32
			col = [4]float32{rng.Float32(), rng.Float32(), rng.Float32(), 1}
			var fl scene.ItemFlags = scene.FlagOpaqueRect
			var pid scene.ParamID
			if rng.IntN(3) == 0 {
				fl |= scene.FlagParamColor
				pid = 1
			}
			clip := scene.ClipNone
			if rng.IntN(3) == 0 {
				clip = 0
				fl &^= scene.FlagOpaqueRect
			}
			sc.Items = append(sc.Items, scene.Item{
				Geom: [4]float32{x, y, w, h}, Color0: col,
				Kind: scene.PackItemKind(scene.KindRect, pid, 0), ClipIdx: clip, Extra0: 4, XFFlags: scene.PackXFFlags(0, fl),
			})
		}
		sc.Items = append(sc.Items,
			scene.Item{
				Geom: [4]float32{24, 24, 24, 12}, Color0: [4]float32{1, 1, 1, 1},
				Param: [4]float32{math.Float32frombits(0), 2, 1, 0},
				Kind:  scene.PackItemKind(scene.KindGlyphRun, 0, 0), ClipIdx: 0,
			},
			scene.Item{
				Geom: [4]float32{20, 20, 48, 48}, Color0: [4]float32{0.9, 0.4, 0.1, 1},
				Param: [4]float32{math.Float32frombits(uint32(curveID)), curveBBox[0], curveBBox[1], 0},
				Kind:  scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone,
			},
			scene.Item{
				Geom: [4]float32{120, 120, 32, 32}, Color0: [4]float32{1, 1, 1, 1},
				Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, 1, 0),
				ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagFilterNearest),
			},
		)
		fillTestBounds(sc)

		if _, err := mtlR.Render(sc, compilePlanFor(mtlR, sc, scene.CullGPU), res); err != nil {
			t.Fatalf("seed=%d metal Render: %v", seed, err)
		}
		_ = mtlR.Present()
		if _, err := swR.Render(sc, compilePlanFor(swR, sc, scene.CullCPU), res); err != nil {
			t.Fatalf("seed=%d sw Render: %v", seed, err)
		}
		_ = swR.Present()

		bufM := make([]byte, W*H*4)
		bufS := make([]byte, W*H*4)
		_, _, _, okM := mtlR.Readback(bufM)
		_, _, _, okS := swR.Readback(bufS)
		if !okM || !okS {
			t.Fatalf("seed=%d Readback okM=%v okS=%v", seed, okM, okS)
		}
		maxD, nDiff, nGt1 := maxPixelDiff(bufM, bufS)
		// Rounded/curve edge AA tolerances can vary by <=4 LSB; 1 LSB half-vs-float quantization rounding is allowed.
		if maxD > 4 || nGt1 > (W*H*4)/20 {
			t.Fatalf("seed=%d parity drift: maxDiff=%d LSB, gt1=%d, diffChannels=%d / %d", seed, maxD, nGt1, nDiff, len(bufM))
		}
		t.Logf("seed=%d parity OK: maxDiff=%d LSB (gt1=%d, diff=%d/%d channels)", seed, maxD, nGt1, nDiff, len(bufM))
	}

	// 2. All 21 W3C BlendModes + ColorFilter parity (interior pixels <= 3 LSB).
	for bm := scene.BlendMode(0); bm <= scene.BlendPlusLighter; bm++ {
		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			ClearColor: [4]float32{0, 0, 0, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.2, 0.5, 0.8, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{16, 16, 160, 160}, Color0: [4]float32{0.8, 0.3, 0.2, 0.8}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: bm, Opacity: 0.85, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{X: 16, Y: 16, W: 160, H: 160}},
				{Kind: scene.LayerOpPop, SpanIdx: 2, Blend: bm, Opacity: 0.85, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{X: 16, Y: 16, W: 160, H: 160}},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
			},
		}
		fillTestBounds(sc)
		if _, err := mtlR.Render(sc, compilePlanFor(mtlR, sc, scene.CullCPU), res); err != nil {
			t.Fatalf("bm=%d metal Render: %v", bm, err)
		}
		_ = mtlR.Present()
		if _, err := swR.Render(sc, compilePlanFor(swR, sc, scene.CullCPU), res); err != nil {
			t.Fatalf("bm=%d sw Render: %v", bm, err)
		}
		_ = swR.Present()
		bufM, bufS := make([]byte, W*H*4), make([]byte, W*H*4)
		mtlR.Readback(bufM)
		swR.Readback(bufS)
		off := (96*W + 96) * 4
		for c := range 4 {
			d := int(bufM[off+c]) - int(bufS[off+c])
			if d < 0 {
				d = -d
			}
			if d > 3 {
				t.Fatalf("blend %d interior ch %d mismatch: metal=%v oracle=%v (diff=%d)", bm, c, bufM[off:off+4], bufS[off:off+4], d)
			}
		}
	}
}

func TestMetalBidirectionalExportChain(t *testing.T) {
	const W, H = 64, 64
	prodR, err := metal.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("producer NewOffscreenRenderer: %v", err)
	}
	defer prodR.Destroy()
	consR, err := metal.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("consumer NewOffscreenRenderer: %v", err)
	}
	defer consR.Destroy()

	// Import IOSurface RGBA8 + NV12 YCbCr external textures into producer, render + ExportLayer.
	texReg := gpu.NewTextureRegistry()
	surfBGRA := metal.CreateBGRAIOSurface(16, 16)
	if surfBGRA == 0 {
		t.Fatal("CreateBGRAIOSurface returned 0")
	}
	bgraBytes := make([]byte, 16*16*4)
	for i := 0; i < len(bgraBytes); i += 4 {
		bgraBytes[i+0], bgraBytes[i+1], bgraBytes[i+2], bgraBytes[i+3] = 255, 151, 42, 255 // BGRA -> RGBA(42,151,255,255)
	}
	fillBGRA := unsafe.Pointer(&bgraBytes[0])
	_ = fillBGRA
	// Use SoftwareBuffer for deterministic IOSurface vs YUV check alongside IOSurface handle export.
	rgbaH, ok := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 16, Height: 16, Format: gpu.TexFormatRGBA8Premul,
		CPUPixels: bgraBytes, CPUStride: 16 * 4,
	})
	if !ok {
		t.Fatal("Register external RGBA8 failed")
	}
	yPlane := make([]byte, 8*8)
	for i := range yPlane {
		yPlane[i] = 235
	}
	uvPlane := make([]byte, 4*4*2)
	for i := 0; i < len(uvPlane); i += 2 {
		uvPlane[i], uvPlane[i+1] = 128, 128
	}
	nv12H, _ := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 8, Height: 8, Format: gpu.TexFormatNV12,
		ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
		CPUPixels: yPlane, CPUStride: 8, CPUChroma: uvPlane, CPUChromaStride: 8,
	})

	scProd := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{
			{Geom: [4]float32{0, 0, 32, 64}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(rgbaH)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex|scene.FlagFilterNearest|scene.FlagOpaqueRect)},
			{Geom: [4]float32{32, 0, 32, 64}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(nv12H)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex|scene.FlagFilterNearest|scene.FlagOpaqueRect)},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpExport, SpanIdx: 1, ExportID: 101, Bounds: geom.RectF{W: W, H: H}},
		},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1}},
	}
	fillTestBounds(scProd)
	if _, err := prodR.Render(scProd, compilePlanFor(prodR, scProd, scene.CullCPU), gpu.Resources{Textures: texReg}); err != nil {
		t.Fatalf("prod Render: %v", err)
	}
	_ = prodR.Present()

	expDesc, ok := prodR.ExportPassTexture(101)
	if !ok || expDesc.SyncFence == 0 || expDesc.SyncValue == 0 {
		t.Fatalf("ExportPassTexture missing sync: ok=%v %+v", ok, expDesc)
	}

	consTexReg := gpu.NewTextureRegistry()
	consExt, ok := consTexReg.Register(expDesc)
	if !ok {
		t.Fatal("consumer Register exported MTLTexture failed")
	}
	scCons := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(consExt)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex|scene.FlagFilterNearest|scene.FlagOpaqueRect)},
		},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
	}
	fillTestBounds(scCons)
	if _, err := consR.Render(scCons, compilePlanFor(consR, scCons, scene.CullCPU), gpu.Resources{Textures: consTexReg}); err != nil {
		t.Fatalf("consumer Render: %v", err)
	}
	_ = consR.Present()

	out := make([]byte, W*H*4)
	consR.Readback(out)
	left := (16*W + 16) * 4
	right := (16*W + 48) * 4
	if out[left+0] != 255 || out[left+1] != 151 || out[left+2] != 42 || out[left+3] != 255 {
		t.Fatalf("consumer left pixel = %v, want [255 151 42 255]", out[left:left+4])
	}
	if out[right+0] < 250 || out[right+1] < 250 || out[right+2] < 250 || out[right+3] != 255 {
		t.Fatalf("consumer NV12 right pixel = %v, want ~[255 255 255 255]", out[right:right+4])
	}
	_ = surfBGRA
}

func renderThreeWay(t *testing.T, label string, mtlR, vkR, swR gpu.Renderer, sc *scene.GPUScene, res gpu.Resources, cullGPU scene.CullMode, w, h int) (bufM, bufV, bufS []byte) {
	t.Helper()
	fillTestBounds(sc)
	if _, err := mtlR.Render(sc, compilePlanFor(mtlR, sc, cullGPU), res); err != nil {
		t.Fatalf("%s metal Render: %v", label, err)
	}
	if err := mtlR.Present(); err != nil {
		t.Fatalf("%s metal Present: %v", label, err)
	}
	if _, err := vkR.Render(sc, compilePlanFor(vkR, sc, cullGPU), res); err != nil {
		t.Fatalf("%s vulkan Render: %v", label, err)
	}
	if err := vkR.Present(); err != nil {
		t.Fatalf("%s vulkan Present: %v", label, err)
	}
	if _, err := swR.Render(sc, compilePlanFor(swR, sc, scene.CullCPU), res); err != nil {
		t.Fatalf("%s software Render: %v", label, err)
	}
	_ = swR.Present()
	bufM, bufV, bufS = make([]byte, w*h*4), make([]byte, w*h*4), make([]byte, w*h*4)
	if _, _, _, ok := mtlR.(gpu.ReadbackRenderer).Readback(bufM); !ok {
		t.Fatalf("%s metal Readback failed", label)
	}
	if _, _, _, ok := vkR.(gpu.ReadbackRenderer).Readback(bufV); !ok {
		t.Fatalf("%s vulkan Readback failed", label)
	}
	if _, _, _, ok := swR.(gpu.ReadbackRenderer).Readback(bufS); !ok {
		t.Fatalf("%s software Readback failed", label)
	}
	return bufM, bufV, bufS
}

func assertThreeWayBoxDiff(t *testing.T, label string, bufM, bufV, bufS []byte, stride, x0, y0, x1, y1, maxLSB int) {
	t.Helper()
	pairs := [3]struct {
		name string
		a, b []byte
	}{{"Metal/Oracle", bufM, bufS}, {"Vulkan/Oracle", bufV, bufS}, {"Metal/Vulkan", bufM, bufV}}
	for _, p := range pairs {
		worst, wx, wy := 0, 0, 0
		var wa, wb [4]byte
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				o := (y*stride + x) * 4
				for c := range 4 {
					d := int(p.a[o+c]) - int(p.b[o+c])
					if d < 0 {
						d = -d
					}
					if d > worst {
						worst, wx, wy = d, x, y
						copy(wa[:], p.a[o:o+4])
						copy(wb[:], p.b[o:o+4])
					}
				}
			}
		}
		if worst > maxLSB {
			t.Fatalf("%s [%s] drift at (%d,%d): maxDiff=%d > %d (a=%v b=%v)", label, p.name, wx, wy, worst, maxLSB, wa, wb)
		}
	}
}

func TestThreeWayDifferentialFuzz(t *testing.T) {
	const W, H = 192, 192
	mtlR, err := metal.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("metal.NewOffscreenRenderer: %v", err)
	}
	defer mtlR.Destroy()
	vkR, err := vulkan.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		if isVulkanUnavailable(err) {
			t.Skipf("vulkan unavailable: %v", err)
		}
		t.Fatalf("vulkan.NewOffscreenRenderer: %v", err)
	}
	defer vkR.Destroy()
	swR := software.NewRenderer(W, H, 1)
	defer swR.Destroy()

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	gSlot, _ := maskAtlas.Alloc(8, 8, 1)
	gPix := make([]byte, 64)
	for i := range gPix {
		gPix[i] = 255
	}
	maskAtlas.Put(gSlot, gPix, 8)

	imgs := gpu.NewImageCache(1 << 20)
	imgPix := make([]byte, 16*16*4)
	for i := 0; i < len(imgPix); i += 4 {
		imgPix[i], imgPix[i+1], imgPix[i+2], imgPix[i+3] = 40, 180, 220, 255
	}
	imgs.Put(1, 16, 16, 64, gpu.FormatRGBA8Premul, imgPix)

	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()
	extPix := make([]byte, 16*16*4)
	for y := range 16 {
		for x := range 16 {
			o := (y*16 + x) * 4
			extPix[o], extPix[o+1], extPix[o+2], extPix[o+3] = 80, 200, 140, 255
		}
	}
	extH, ok := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 16, Height: 16, Format: gpu.TexFormatRGBA8Premul,
		CPUPixels: extPix, CPUStride: 64,
	})
	if !ok {
		t.Fatal("Register RGBA8 external texture failed")
	}
	yPlane := make([]byte, 8*8)
	for i := range yPlane {
		yPlane[i] = 235
	}
	uvPlane := make([]byte, 4*4*2)
	for i := 0; i < len(uvPlane); i += 2 {
		uvPlane[i], uvPlane[i+1] = 128, 128
	}
	nv12H, ok := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 8, Height: 8, Format: gpu.TexFormatNV12,
		ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
		CPUPixels: yPlane, CPUStride: 8, CPUChroma: uvPlane, CPUChromaStride: 8,
	})
	if !ok {
		t.Fatal("Register NV12 external texture failed")
	}

	matReg := gpu.NewMaterialRegistry()
	defer matReg.Close()
	matDesc := gpu.MaterialDesc{
		Name:            "threeway_naga_tex",
		EntryPoint:      "_etch_custom_fs",
		MSLSource:       parityTexMSL,
		SPIRV:           parityTexSPIRV,
		ExpectsTextures: 1,
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
			s := in.SampleTex0(in.UV[0], in.UV[1])
			return [4]float32{s[0] * in.Color[0], s[1] * in.Color[1], s[2] * in.Color[2], 1}
		},
	}
	matH, ok := matReg.Register(matDesc)
	if !ok {
		t.Fatal("Register portable custom material failed")
	}

	ct := scene.NewCurveTable()
	curveID, curveBBox, _ := ct.Intern(7, true, func(cb *scene.CurveBuilder) {
		cb.MoveTo(20, 20)
		cb.LineTo(68, 20)
		cb.LineTo(68, 68)
		cb.LineTo(20, 68)
		cb.Close()
	})
	res := gpu.Resources{MaskAtlas: maskAtlas, Images: imgs, Textures: texReg, Materials: matReg}
	persp := scene.MulMat4(scene.Translate3DMat4(120, 40, 0), scene.MulMat4(scene.PerspectiveMat4(300), scene.RotateYMat4(0.35)))

	// 1. 6-seed randomized multi-primitive + 3D Early-Z fuzz (Metal 3 == Vulkan 1.3 == Software Oracle).
	for seed := range uint64(6) {
		rng := rand.New(rand.NewPCG(seed+101, 0x9e3779b97f4a7c15))
		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			ClearColor: [4]float32{0.05, 0.08, 0.12, 1},
			Transforms: []scene.TransformGPU{
				scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
				scene.TransformGPUFromMat4(persp, 1, false),
			},
			Params: []scene.ParamEntry{{}, {Color: [4]float32{0.2, 0.85, 0.35, 1}}},
			Clips: []scene.ClipNode{
				{Rect: [4]float32{16, 16, 160, 160}, Radii: [4]float32{8, 8, 8, 8}, ParentIdx: -1, XFIdx: 0, Flags: uint32(scene.ClipFlagUniform)},
			},
			GlyphMetrics: []scene.GlyphMetric{
				{U0: float32(gSlot.X) / 64, V0: float32(gSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(gSlot.Page)},
			},
			Glyphs: []scene.GlyphInst{
				{DXQ4: 0, DYQ4: 0, MetricIdx: 0},
				{DXQ4: 10 * 16, DYQ4: 0, MetricIdx: 0},
			},
			CurveShapes:  append([]scene.CurveShapeGPU(nil), ct.Shapes()...),
			CurveSegs:    append([]scene.CurveSegGPU(nil), ct.Segs()...),
			CurveBands:   append([]scene.CurveBandGPU(nil), ct.Bands()...),
			CurveIndices: append([]uint32(nil), ct.Indices()...),
		}
		sc.Items = append(sc.Items,
			scene.Item{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.15, 0.2, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			// 3D rotated front quad vs back quad (Early-Z Pass A depth ordering)
			scene.Item{Geom: [4]float32{8, 8, 44, 32}, Color0: [4]float32{0.9, 0.2, 0.3, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(1, scene.FlagOpaqueRect)},
		)
		for range 12 {
			x, y := float32(rng.IntN(140)), float32(rng.IntN(140))
			w, h := float32(16+rng.IntN(40)), float32(16+rng.IntN(40))
			col := [4]float32{rng.Float32(), rng.Float32(), rng.Float32(), 1}
			fl := scene.FlagOpaqueRect
			var pid scene.ParamID
			if rng.IntN(3) == 0 {
				fl |= scene.FlagParamColor
				pid = 1
			}
			clip := scene.ClipNone
			if rng.IntN(3) == 0 {
				clip = 0
				fl &^= scene.FlagOpaqueRect
			}
			sc.Items = append(sc.Items, scene.Item{
				Geom: [4]float32{x, y, w, h}, Color0: col,
				Kind: scene.PackItemKind(scene.KindRect, pid, 0), ClipIdx: clip, Extra0: 4, XFFlags: scene.PackXFFlags(0, fl),
			})
		}
		sc.Items = append(sc.Items,
			scene.Item{Geom: [4]float32{24, 24, 24, 12}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{math.Float32frombits(0), 2, 1, 0}, Kind: scene.PackItemKind(scene.KindGlyphRun, 0, 0), ClipIdx: 0},
			scene.Item{Geom: [4]float32{20, 20, 48, 48}, Color0: [4]float32{0.9, 0.4, 0.1, 1}, Param: [4]float32{math.Float32frombits(uint32(curveID)), curveBBox[0], curveBBox[1], 0}, Kind: scene.PackItemKind(scene.KindCurve, 0, 0), ClipIdx: scene.ClipNone},
			scene.Item{Geom: [4]float32{120, 120, 32, 32}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, 1, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagFilterNearest)},
		)
		sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: uint32(len(sc.Items)), LayerOpIdx: -1, DepthBiasPassA: true, Bounds: geom.RectF{W: W, H: H}}}
		bufM, bufV, bufS := renderThreeWay(t, "fuzz", mtlR, vkR, swR, sc, res, scene.CullGPU, W, H)
		for _, p := range [3]struct {
			name string
			a, b []byte
		}{{"Metal/Oracle", bufM, bufS}, {"Vulkan/Oracle", bufV, bufS}, {"Metal/Vulkan", bufM, bufV}} {
			maxD, nDiff, nGt1 := maxPixelDiff(p.a, p.b)
			if maxD > 4 || nGt1 > (W*H*4)/20 {
				var wx, wy int
				var wa, wb [4]byte
				for y := range H {
					for x := range W {
						o := (y*W + x) * 4
						for c := range 4 {
							if d := int(p.a[o+c]) - int(p.b[o+c]); d > maxD-1 || d < -(maxD-1) {
								wx, wy = x, y
								copy(wa[:], p.a[o:o+4])
								copy(wb[:], p.b[o:o+4])
							}
						}
					}
				}
				t.Errorf("seed=%d %s parity drift at (%d,%d) a=%v b=%v: maxDiff=%d LSB, gt1=%d, diffChannels=%d/%d", seed, p.name, wx, wy, wa, wb, maxD, nGt1, nDiff, len(bufM))
			}
		}
	}

	// 2. All 21 W3C BlendModes + ColorFilter parity across all 3 backends (<= 3 LSB).
	for bm := scene.BlendMode(0); bm <= scene.BlendPlusLighter; bm++ {
		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			ClearColor: [4]float32{0, 0, 0, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.2, 0.5, 0.8, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{16, 16, 160, 160}, Color0: [4]float32{0.8, 0.3, 0.2, 0.8}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: bm, Opacity: 0.85, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{X: 16, Y: 16, W: 160, H: 160}},
				{Kind: scene.LayerOpPop, SpanIdx: 2, Blend: bm, Opacity: 0.85, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{X: 16, Y: 16, W: 160, H: 160}},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
			},
		}
		bufM, bufV, bufS := renderThreeWay(t, "blend", mtlR, vkR, swR, sc, res, scene.CullCPU, W, H)
		assertThreeWayBoxDiff(t, fmt.Sprintf("blend_%d", bm), bufM, bufV, bufS, W, 90, 90, 102, 102, 3)
	}

	// 3. MaskLayer (Alpha, Luminance, InvertedAlpha) + LayerOpEffect Gaussian Blur.
	for _, mm := range []scene.MaskMode{scene.MaskAlpha, scene.MaskLuminance, scene.MaskInvertedAlpha} {
		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.1, 0.15, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{16, 16, 96, 96}, Color0: [4]float32{0.1, 0.9, 0.2, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				{Geom: [4]float32{16, 16, 48, 96}, Color0: [4]float32{0.8, 0.8, 0.8, 0.6}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Mask: mm, Opacity: 1, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
				{Kind: scene.LayerOpMaskBegin, SpanIdx: 2, Mask: mm, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
				{Kind: scene.LayerOpMaskEnd, SpanIdx: 3, Mask: mm, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
				{Kind: scene.LayerOpPop, SpanIdx: 3, Mask: mm, Opacity: 1, Bounds: geom.RectF{X: 16, Y: 16, W: 96, H: 96}},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
				{FirstItem: 2, ItemCount: 1, LayerOpIdx: 1},
			},
		}
		bufM, bufV, bufS := renderThreeWay(t, "mask", mtlR, vkR, swR, sc, res, scene.CullCPU, W, H)
		assertThreeWayBoxDiff(t, "mask_inside", bufM, bufV, bufS, W, 24, 24, 56, 104, 4)
		assertThreeWayBoxDiff(t, "mask_outside", bufM, bufV, bufS, W, 72, 24, 104, 104, 4)
	}

	scBlur := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{
			{Geom: [4]float32{0, 0, 96, H}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			{Geom: [4]float32{96, 0, 96, H}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			{Geom: [4]float32{72, 48, 48, 96}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{6, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpEffect, SpanIdx: 1, BlurRadius: 6, EffectPad: 12, Bounds: geom.RectF{X: 72, Y: 48, W: 48, H: 96}},
		},
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1},
			{FirstItem: 2, ItemCount: 1, LayerOpIdx: -1},
		},
	}
	bufM, bufV, bufS := renderThreeWay(t, "blur", mtlR, vkR, swR, scBlur, res, scene.CullCPU, W, H)
	assertThreeWayBoxDiff(t, "blur_interior", bufM, bufV, bufS, W, 78, 56, 114, 136, 6)

	// 4. ExternalTexture (RGBA8 + NV12 YCbCr) + ExportLayer (ExportOnly).
	scExp := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.1, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			{Geom: [4]float32{16, 16, 32, 32}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(extH)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex|scene.FlagFilterNearest|scene.FlagOpaqueRect)},
			{Geom: [4]float32{48, 16, 32, 32}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(nv12H)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex|scene.FlagFilterNearest|scene.FlagOpaqueRect)},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpExport, ExportOnly: true, ExportID: 55, SpanIdx: 1, Opacity: 1, Bounds: geom.RectF{X: 16, Y: 16, W: 64, H: 32}},
		},
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 2, LayerOpIdx: 0, Bounds: geom.RectF{X: 16, Y: 16, W: 64, H: 32}},
		},
	}
	renderThreeWay(t, "export", mtlR, vkR, swR, scExp, res, scene.CullCPU, W, H)
	expM, expV, expS := make([]byte, 64*32*4), make([]byte, 64*32*4), make([]byte, 64*32*4)
	if _, ew, eh, ok := mtlR.ReadbackExportPass(55, expM); !ok || ew != 64 || eh != 32 {
		t.Fatalf("metal ReadbackExportPass(55) failed: ok=%v %dx%d", ok, ew, eh)
	}
	if _, ew, eh, ok := vkR.ReadbackExportPass(55, expV); !ok || ew != 64 || eh != 32 {
		t.Fatalf("vulkan ReadbackExportPass(55) failed: ok=%v %dx%d", ok, ew, eh)
	}
	if _, ew, eh, ok := swR.ReadbackExportPass(55, expS); !ok || ew != 64 || eh != 32 {
		t.Fatalf("software ReadbackExportPass(55) failed: ok=%v %dx%d", ok, ew, eh)
	}
	assertThreeWayBoxDiff(t, "export_rgba_nv12", expM, expV, expS, 64, 4, 4, 60, 28, 4)

	// 5. Portable CustomMaterial sampling bound external texture across Metal, Vulkan, Software.
	scMat := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		CustomBindings: []scene.CustomTexBinding{
			{},
			{Tex: [4]uint16{gpu.TextureID(extH)}},
		},
		Items: []scene.Item{
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.05, 0.05, 0.05, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			{Geom: [4]float32{32, 32, 64, 64}, Color0: [4]float32{0.75, 0.5, 1.0, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagFilterNearest)},
		},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1}},
	}
	fillTestBounds(scMat)
	scMat.Bounds[1].PSOBucket = scene.PackCustomRef(gpu.MaterialID(matH), 1)
	bufM, bufV, bufS = renderThreeWay(t, "custom_mat", mtlR, vkR, swR, scMat, res, scene.CullCPU, W, H)
	assertThreeWayBoxDiff(t, "custom_mat", bufM, bufV, bufS, W, 38, 38, 90, 90, 3)
}

func TestRendererFeaturesThreeWayParity(t *testing.T) {
	const W, H = 192, 192
	mtlR, err := metal.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("metal.NewOffscreenRenderer: %v", err)
	}
	defer mtlR.Destroy()
	vkR, err := vulkan.NewOffscreenRenderer(W, H, 1)
	if err != nil {
		if isVulkanUnavailable(err) {
			t.Skipf("vulkan unavailable: %v", err)
		}
		t.Fatalf("vulkan.NewOffscreenRenderer: %v", err)
	}
	defer vkR.Destroy()
	swR := software.NewRenderer(W, H, 1)
	defer swR.Destroy()

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	mSlot, _ := maskAtlas.Alloc(8, 8, 1)
	mPix := make([]byte, 64)
	for i := range mPix {
		mPix[i] = 255
	}
	maskAtlas.Put(mSlot, mPix, 8)

	shapeAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	sSlot, _ := shapeAtlas.Alloc(8, 8, 1)
	sPix := make([]byte, 64)
	for y := range 8 {
		for x := range 8 {
			if x >= 1 && x <= 6 && y >= 1 && y <= 6 {
				sPix[y*8+x] = 200
			}
		}
	}
	shapeAtlas.Put(sSlot, sPix, 8)

	colorAtlas := atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 64, MaxPageSize: 64, MaxPages: 1})
	cSlot, _ := colorAtlas.Alloc(8, 8, 1)
	cPix := make([]byte, 8*8*4)
	for i := 0; i < len(cPix); i += 4 {
		cPix[i], cPix[i+1], cPix[i+2], cPix[i+3] = 240, 180, 40, 255
	}
	colorAtlas.Put(cSlot, cPix, 32)

	imgs := gpu.NewImageCache(1 << 20)
	a8Pix := make([]byte, 16*16)
	for y := range 16 {
		for x := range 16 {
			if x >= 2 && x < 14 && y >= 2 && y < 14 {
				a8Pix[y*16+x] = 180
			}
		}
	}
	imgs.Put(2, 16, 16, 16, gpu.FormatA8, a8Pix)

	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()
	extPix := make([]byte, 16*16*4)
	for i := 0; i < len(extPix); i += 4 {
		extPix[i], extPix[i+1], extPix[i+2], extPix[i+3] = 40, 200, 120, 255
	}
	extH, ok := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 16, Height: 16, Format: gpu.TexFormatRGBA8Premul,
		CPUPixels: extPix, CPUStride: 64,
	})
	if !ok {
		t.Fatal("Register external texture failed")
	}

	matReg := gpu.NewMaterialRegistry()
	defer matReg.Close()
	backdropMatDesc := gpu.MaterialDesc{
		Name:          "backdrop_tint",
		EntryPoint:    "_etch_custom_fs",
		ReadsBackdrop: true,
		MSLSource:     parityBackdropMSL,
		SPIRV:         parityBackdropSPIRV,
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
			b := in.SampleTex0(in.UV[0], in.UV[1])
			return [4]float32{b[0]*0.5 + 0.15, b[1] + 0.05, b[2] * 0.75, 1}
		},
	}
	bdMatH, ok := matReg.Register(backdropMatDesc)
	if !ok {
		t.Fatal("Register backdrop custom material failed")
	}

	res := gpu.Resources{
		MaskAtlas:  maskAtlas,
		ShapeAtlas: shapeAtlas,
		ColorAtlas: colorAtlas,
		Images:     imgs,
		Textures:   texReg,
		Materials:  matReg,
	}

	for _, cullMode := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		modeName := "CullCPU"
		if cullMode == scene.CullGPU {
			modeName = "CullGPU"
		}

		// 1. L0-01 / L0-02: Paired LayerOpEffect Gaussian blur inside nested LayerOpPush/Pop.
		t.Run(modeName+"/NestedEffectBlur", func(t *testing.T) {
			sc := &scene.GPUScene{
				LayoutWidth: W, LayoutHeight: H, Scale: 1,
				Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
				Items: []scene.Item{
					{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.05, 0.05, 0.08, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					{Geom: [4]float32{32, 32, 64, 128}, Color0: [4]float32{0.95, 0.1, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					{Geom: [4]float32{96, 32, 64, 128}, Color0: [4]float32{0.1, 0.1, 0.95, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				},
				LayerOps: []scene.LayerOp{
					{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: scene.BlendNormal, Opacity: 0.92, Bounds: geom.RectF{X: 24, Y: 24, W: 144, H: 144}},
					{Kind: scene.LayerOpEffect, SpanIdx: 2, BlurRadius: 6, EffectPad: 12, Opacity: 1, Bounds: geom.RectF{X: 32, Y: 32, W: 128, H: 128}},
					{Kind: scene.LayerOpPop, SpanIdx: 3, Opacity: 1, Bounds: geom.RectF{X: 32, Y: 32, W: 128, H: 128}},
					{Kind: scene.LayerOpPop, SpanIdx: 4, Blend: scene.BlendNormal, Opacity: 0.92, Bounds: geom.RectF{X: 24, Y: 24, W: 144, H: 144}},
				},
				Spans: []scene.SpanDesc{
					{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
					{FirstItem: 1, ItemCount: 0, LayerOpIdx: 0, Bounds: geom.RectF{X: 24, Y: 24, W: 144, H: 144}},
					{FirstItem: 1, ItemCount: 2, LayerOpIdx: 1, Bounds: geom.RectF{X: 32, Y: 32, W: 128, H: 128}},
					{FirstItem: 3, ItemCount: 0, LayerOpIdx: 2},
					{FirstItem: 3, ItemCount: 0, LayerOpIdx: 3},
				},
			}
			bufM, bufV, bufS := renderThreeWay(t, "nested_blur_"+modeName, mtlR, vkR, swR, sc, res, cullMode, W, H)
			assertThreeWayBoxDiff(t, "nested_blur_interior_"+modeName, bufM, bufV, bufS, W, 64, 64, 128, 128, 6)
			// Seam center (96, 96) must be blurred (both R and B significant, proving 5-tap hack is gone).
			o := (96*W + 96) * 4
			if bufM[o] < 60 || bufM[o+2] < 60 {
				t.Fatalf("metal seam pixel (96,96) = %v, expected Gaussian blur blend of red & blue", bufM[o:o+4])
			}
			if bufV[o] < 60 || bufV[o+2] < 60 {
				t.Fatalf("vulkan seam pixel (96,96) = %v, expected Gaussian blur blend of red & blue", bufV[o:o+4])
			}
		})

		// 2. L0-05 / L0-06 / L0-07 / L0-08: Mixed Mask/Shape/ColorEmoji GlyphRun, FormatA8, BorderAlpha, Shadows, Oklab Brushes, Custom Z-order + Clip + ReadsBackdrop.
		t.Run(modeName+"/MixedPrimitivesAndCustom", func(t *testing.T) {
			stops := []scene.GradientStopGPU{
				{Color: [4]float32{1, 0.1, 0.1, 1}, Offset: 0},
				{Color: [4]float32{0.1, 0.95, 0.2, 1}, Offset: 0.5},
				{Color: [4]float32{0.1, 0.2, 1, 1}, Offset: 1},
			}
			sc := &scene.GPUScene{
				LayoutWidth: W, LayoutHeight: H, Scale: 1,
				Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
				Clips: []scene.ClipNode{
					{Rect: [4]float32{12, 108, 72, 72}, Radii: [4]float32{12, 12, 12, 12}, ParentIdx: -1, XFIdx: 0, Flags: uint32(scene.ClipFlagUniform)},
				},
				GlyphMetrics: []scene.GlyphMetric{
					{U0: float32(mSlot.X) / 64, V0: float32(mSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(mSlot.Page), AtlasKind: uint32(scene.AtlasMask)},
					{U0: float32(sSlot.X) / 64, V0: float32(sSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(sSlot.Page), AtlasKind: uint32(scene.AtlasShape)},
					{U0: float32(cSlot.X) / 64, V0: float32(cSlot.Y) / 64, DU: 8.0 / 64, DV: 8.0 / 64, W: 8, H: 8, Page: uint32(cSlot.Page), AtlasKind: uint32(scene.AtlasColor)},
				},
				Glyphs: []scene.GlyphInst{
					{DXQ4: 0, DYQ4: 0, MetricIdx: 0},
					{DXQ4: 12 * 16, DYQ4: 0, MetricIdx: 1},
					{DXQ4: 24 * 16, DYQ4: 0, MetricIdx: 2, Flags: uint16(scene.FlagColorEmoji)},
				},
				Brushes: []scene.BrushGPU{
					{},
					{Kind: scene.BrushLinearGradient, Flags: scene.BrushSpreadClamp, P0: [2]float32{104, 16}, P1: [2]float32{176, 16}, Color0: [4]float32{1, 0, 0, 1}, Color1: [4]float32{0, 0, 1, 1}, Stops: [2]float32{0, 1}},
					{Kind: scene.BrushLinearGradient, Flags: scene.PackMultiStopBrushFlags(scene.BrushSpreadClamp|scene.BrushFlagInterpOKLab, 0, 3), P0: [2]float32{104, 56}, P1: [2]float32{176, 56}},
				},
				GradStops: stops,
				Items: []scene.Item{
					{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.08, 0.1, 0.14, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					// Mixed GlyphRun: AtlasMask + AtlasShape + FlagColorEmoji
					{Geom: [4]float32{12, 16, 40, 16}, Color0: [4]float32{0.9, 0.95, 1.0, 1}, Param: [4]float32{math.Float32frombits(0), 3, 1, 0}, Kind: scene.PackItemKind(scene.KindGlyphRun, 0, 0), ClipIdx: scene.ClipNone},
					// FormatA8 tinted image
					{Geom: [4]float32{64, 12, 24, 24}, Color0: [4]float32{1.0, 0.5, 0.25, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, 2, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagFilterNearest)},
					// Border alpha 0.0 (transparent border, NOT inherited as solid black!) vs 0.5 border
					{Geom: [4]float32{12, 42, 36, 24}, Color0: [4]float32{0.8, 0.2, 0.2, 1}, Param: [4]float32{4, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindRect, 0, scene.PackBorderAlpha(0)), ClipIdx: scene.ClipNone},
					{Geom: [4]float32{54, 42, 36, 24}, Color0: [4]float32{0.2, 0.2, 0.8, 1}, Param: [4]float32{4, 1, 1, 0}, Kind: scene.PackItemKind(scene.KindRect, 0, scene.PackBorderAlpha(0.5)), ClipIdx: scene.ClipNone},
					// Inset squircle shadow + bevel shadow
					{Geom: [4]float32{12, 74, 36, 24}, Color0: [4]float32{0.9, 0.9, 0.2, 0.8}, Param: [4]float32{4, 0, 6, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagInsetShadow|scene.FlagSquircle)},
					{Geom: [4]float32{54, 74, 36, 24}, Color0: [4]float32{0.2, 0.9, 0.9, 0.8}, Param: [4]float32{4, 1, 6, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagBevel)},
					// 2-stop + multi-stop Oklab BrushGPU gradients
					{Geom: [4]float32{104, 16, 72, 28}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindGradient, 1, 0), ClipIdx: scene.ClipNone},
					{Geom: [4]float32{104, 56, 72, 28}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindGradient, 2, 0), ClipIdx: scene.ClipNone},
					// Custom backdrop test: red backdrop behind custom item + clipped/rounded custom + semi-transparent white overlay after
					{Geom: [4]float32{12, 108, 72, 72}, Color0: [4]float32{0.2, 0.6, 0.9, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					{Geom: [4]float32{20, 116, 56, 56}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: 0, Extra0: 10},
					{Geom: [4]float32{36, 132, 32, 32}, Color0: [4]float32{0.4, 0.4, 0.4, 0.4}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				},
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 12, LayerOpIdx: -1}},
			}
			fillTestBounds(sc)
			sc.Bounds[10].PSOBucket = scene.PackCustomRef(gpu.MaterialID(bdMatH), 0)
			bufM, bufV, bufS := renderThreeWay(t, "mixed_"+modeName, mtlR, vkR, swR, sc, res, cullMode, W, H)
			assertThreeWayBoxDiff(t, "glyph_run_mask_"+modeName, bufM, bufV, bufS, W, 13, 17, 19, 23, 3)
			assertThreeWayBoxDiff(t, "glyph_run_shape_"+modeName, bufM, bufV, bufS, W, 25, 17, 31, 23, 3)
			assertThreeWayBoxDiff(t, "glyph_run_emoji_"+modeName, bufM, bufV, bufS, W, 37, 17, 43, 23, 3)
			assertThreeWayBoxDiff(t, "a8_image_"+modeName, bufM, bufV, bufS, W, 68, 16, 84, 32, 3)
			assertThreeWayBoxDiff(t, "border_alpha0_"+modeName, bufM, bufV, bufS, W, 13, 43, 47, 65, 3)
			assertThreeWayBoxDiff(t, "border_alpha05_"+modeName, bufM, bufV, bufS, W, 55, 43, 89, 65, 3)
			assertThreeWayBoxDiff(t, "grad_2stop_"+modeName, bufM, bufV, bufS, W, 108, 20, 172, 40, 3)
			assertThreeWayBoxDiff(t, "grad_oklab_"+modeName, bufM, bufV, bufS, W, 108, 60, 172, 80, 3)
			assertThreeWayBoxDiff(t, "custom_backdrop_z_"+modeName, bufM, bufV, bufS, W, 26, 122, 70, 166, 3)
			// Verify transparent border item kept red fill at its border edge (13, 54) instead of inheriting black fill alpha=1.
			bo := (54*W + 13) * 4
			if bufM[bo] < 190 || bufM[bo+1] > 60 {
				t.Fatalf("transparent border alpha=0 inherited fill alpha at border pixel: got %v", bufM[bo:bo+4])
			}
		})

		// 3. L0-03 / L0-10: Partial damage cull + disjoint scissor + BufferAge + versioned updates.
		t.Run(modeName+"/PartialDamageDisjointScissor", func(t *testing.T) {
			mkScene := func(ver uint64, colL, colR [4]float32, dirty []geom.RectF, ranges []scene.PoolRange) *scene.GPUScene {
				s := &scene.GPUScene{
					StoreVersion: ver, DirtyItemRanges: ranges, LayoutWidth: W, LayoutHeight: H, Scale: 1,
					Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
					DirtyRects: dirty,
					Items: []scene.Item{
						{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.12, 0.16, 0.22, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
						{Geom: [4]float32{16, 16, 32, 32}, Color0: colL, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
						{Geom: [4]float32{128, 128, 48, 48}, Color0: colR, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					},
					Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 3, LayerOpIdx: -1}},
				}
				return s
			}
			f1 := mkScene(1, [4]float32{0.8, 0.2, 0.2, 1}, [4]float32{0.2, 0.8, 0.2, 1}, nil, nil)
			renderThreeWay(t, "dmg_f1_"+modeName, mtlR, vkR, swR, f1, res, cullMode, W, H)
			if mtlR.BufferAge() == 0 || vkR.BufferAge() == 0 {
				t.Fatalf("expected BufferAge >= 1 after frame 1, got metal=%d vulkan=%d", mtlR.BufferAge(), vkR.BufferAge())
			}
			f2 := mkScene(2, [4]float32{0.2, 0.3, 0.95, 1}, [4]float32{0.95, 0.85, 0.1, 1}, []geom.RectF{
				{X: 16, Y: 16, W: 32, H: 32},
				{X: 128, Y: 128, W: 48, H: 48},
			}, []scene.PoolRange{{Start: 1, Count: 2}})
			bufM, bufV, bufS := renderThreeWay(t, "dmg_f2_"+modeName, mtlR, vkR, swR, f2, res, cullMode, W, H)
			assertThreeWayBoxDiff(t, "dmg_left_"+modeName, bufM, bufV, bufS, W, 20, 20, 44, 44, 3)
			assertThreeWayBoxDiff(t, "dmg_right_"+modeName, bufM, bufV, bufS, W, 132, 132, 172, 172, 3)
			assertThreeWayBoxDiff(t, "dmg_center_"+modeName, bufM, bufV, bufS, W, 80, 80, 112, 112, 3)
		})

		// 4. L0-09: Perspective near-plane clip (w <= 0 behind camera).
		t.Run(modeName+"/PerspectiveNearPlaneClip", func(t *testing.T) {
			mat := scene.MulMat4(scene.Translate3DMat4(96, 96, 150), scene.MulMat4(scene.PerspectiveMat4(220), scene.RotateXMat4(1.15)))
			sc := &scene.GPUScene{
				LayoutWidth: W, LayoutHeight: H, Scale: 1,
				Transforms: []scene.TransformGPU{
					scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
					scene.TransformGPUFromMat4(mat, 1, false),
				},
				Items: []scene.Item{
					{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.06, 0.08, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					{Geom: [4]float32{-48, -280, 96, 360}, Color0: [4]float32{0.9, 0.45, 0.15, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(1, 0)},
				},
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1}},
			}
			bufM, bufV, bufS := renderThreeWay(t, "persp_near_"+modeName, mtlR, vkR, swR, sc, res, cullMode, W, H)
			assertThreeWayBoxDiff(t, "persp_near_on_screen_"+modeName, bufM, bufV, bufS, W, 72, 92, 120, 124, 4)
		})

		t.Run("RotatedFlagOpaqueRectClippedAndUnclipped/"+modeName, func(t *testing.T) {
			c, s := float32(math.Cos(0.45)), float32(math.Sin(0.45))
			rotXF := scene.TransformGPUFrom2D(scene.Transform2D{c, s, -s, c, 96, 96}, 1, false)
			sc := &scene.GPUScene{
				LayoutWidth: W, LayoutHeight: H, Scale: 1,
				SceneFlags: scene.SceneFlagHasAxisRectClips,
				Transforms: []scene.TransformGPU{
					scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false),
					rotXF,
				},
				Clips: []scene.ClipNode{
					{Rect: [4]float32{80, 24, 92, 144}, ParentIdx: scene.ClipNone, Flags: uint32(scene.ClipFlagAxisRect)},
				},
				Items: []scene.Item{
					{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.08, 0.1, 0.12, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					// Unclipped rotated rect with FlagOpaqueRect.
					{Geom: [4]float32{-48, -28, 40, 56}, Color0: [4]float32{0.2, 0.75, 0.45, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(1, scene.FlagOpaqueRect)},
					// Axis-clipped rotated rect with FlagOpaqueRect (live gating must exclude Early-Z clamp and evaluate clip in Pass B).
					{Geom: [4]float32{-10, -34, 68, 68}, Color0: [4]float32{0.92, 0.35, 0.25, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: 0, XFFlags: scene.PackXFFlags(1, scene.FlagOpaqueRect)},
				},
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 3, LayerOpIdx: -1, DepthBiasPassA: true}},
			}
			bufM, bufV, bufS := renderThreeWay(t, "rot_opaque_"+modeName, mtlR, vkR, swR, sc, res, cullMode, W, H)
			assertThreeWayBoxDiff(t, "rot_unclipped_interior_"+modeName, bufM, bufV, bufS, W, 66, 80, 78, 92, 3)
			assertThreeWayBoxDiff(t, "rot_clipped_interior_"+modeName, bufM, bufV, bufS, W, 108, 96, 130, 118, 3)
			assertThreeWayBoxDiff(t, "rot_clipped_out_"+modeName, bufM, bufV, bufS, W, 176, 40, 188, 150, 3)
		})
	}

	// 5. L0-04: Rapid Resize + external texture & custom PSO replacement under in-flight frames (0 validation errors).
	t.Run("InFlightResizeAndResourceRetirement", func(t *testing.T) {
		sizes := [][2]int{{160, 128}, {224, 192}, {192, 192}}
		for i, sz := range sizes {
			w, h := sz[0], sz[1]
			if err := mtlR.Resize(w, h, 1); err != nil {
				t.Fatalf("metal Resize(%dx%d): %v", w, h, err)
			}
			if err := vkR.Resize(w, h, 1); err != nil {
				t.Fatalf("vulkan Resize(%dx%d): %v", w, h, err)
			}
			tmpMat := gpu.MaterialDesc{
				Name:       fmt.Sprintf("transient_mat_%d", i),
				EntryPoint: "_etch_custom_fs",
				MSLSource:  parityTransientMSL,
				SPIRV:      parityTransientSPIRV,
				SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
					return [4]float32{in.UV[0] * in.Color[0], in.UV[1] * in.Color[1], 0.5 * in.Color[2], in.Color[3]}
				},
			}
			mh, ok := matReg.Register(tmpMat)
			if !ok {
				t.Fatal("transient Register material failed")
			}
			th, ok := texReg.Register(gpu.ExternalTextureDesc{
				Kind: gpu.ExternalHandleSoftwareBuffer, Width: 16, Height: 16, Format: gpu.TexFormatRGBA8Premul,
				CPUPixels: extPix, CPUStride: 64,
			})
			if !ok {
				t.Fatal("transient Register tex failed")
			}
			sc := &scene.GPUScene{
				StoreVersion: uint64(i + 1), LayoutWidth: float32(w), LayoutHeight: float32(h), Scale: 1,
				Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
				Items: []scene.Item{
					{Geom: [4]float32{0, 0, float32(w), float32(h)}, Color0: [4]float32{0.1, 0.2, 0.3, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
					{Geom: [4]float32{16, 16, 48, 48}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(th)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex)},
					{Geom: [4]float32{72, 16, 48, 48}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
				},
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 3, LayerOpIdx: -1}},
			}
			fillTestBounds(sc)
			sc.Bounds[2].PSOBucket = scene.PackCustomRef(gpu.MaterialID(mh), 0)
			if _, err := mtlR.Render(sc, compilePlanFor(mtlR, sc, scene.CullCPU), res); err != nil {
				t.Fatalf("metal Render %d: %v", i, err)
			}
			_ = mtlR.Present()
			if _, err := vkR.Render(sc, compilePlanFor(vkR, sc, scene.CullCPU), res); err != nil {
				t.Fatalf("vulkan Render %d: %v", i, err)
			}
			_ = vkR.Present()
			matReg.DeleteHandle(mh)
			texReg.DeleteHandle(th)
		}
		_ = extH
	})

	// 6. SC-03 / SW-03 / METAL-11 / MT-12: 3-way transparent-background KIND_BACKDROP true lerp parity.
	t.Run("ThreeWayBackdropLerpTransparentParity", func(t *testing.T) {
		if err := mtlR.Resize(W, H, 1); err != nil {
			t.Fatalf("metal Resize: %v", err)
		}
		if err := vkR.Resize(W, H, 1); err != nil {
			t.Fatalf("vulkan Resize: %v", err)
		}
		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			ClearColor: [4]float32{0, 0, 0, 0},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				// Semi-transparent 50% blue background (premultiplied: 0, 0, 0.5, 0.5).
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0, 0, 0.5, 0.5}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				// Rounded untinted KindBackdrop over semi-transparent background:
				// true lerp yields alpha ~128 (NOT premul double-composite ~191!).
				{Geom: [4]float32{32, 32, 64, 64}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{4, 0, 0, 0}, Extra0: 12, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
				// Rounded tinted KindBackdrop (25% red tint premul) over semi-transparent background.
				{Geom: [4]float32{104, 32, 64, 64}, Color0: [4]float32{0.25, 0, 0, 0.25}, Param: [4]float32{4, 0, 0, 0}, Extra0: 12, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpBackdrop, SpanIdx: 1, BlurRadius: 4, EffectPad: 8, Bounds: geom.RectF{X: 24, Y: 24, W: 152, H: 80}},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 2, LayerOpIdx: -1},
			},
		}
		bufM, bufV, bufS := renderThreeWay(t, "backdrop_lerp_trans", mtlR, vkR, swR, sc, res, scene.CullCPU, W, H)
		// Verify center of untinted backdrop is ~128 alpha (no double-composite inflation to ~191) across all 3.
		for name, buf := range map[string][]byte{"metal": bufM, "vulkan": bufV, "software": bufS} {
			off := (64*W + 64) * 4
			if buf[off+3] < 120 || buf[off+3] > 136 || buf[off+2] < 120 || buf[off+2] > 136 {
				t.Fatalf("%s untinted transparent backdrop center = %v, want ~(0,0,128,128) (no alpha inflation)", name, buf[off:off+4])
			}
		}
		// Full-frame parity including rounded AA corners and tinted backdrop.
		assertThreeWayBoxDiff(t, "backdrop_lerp_full", bufM, bufV, bufS, W, 24, 24, 176, 104, 4)
	})

	// 7. SC-03 / D3D12-15 / VK-13 / SW-05 #1: Squircle & bevel inset/outer KindShadow without FlagRadii4Packed.
	t.Run("ThreeWayShadowSquircleBevelInsetParity", func(t *testing.T) {
		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			ClearColor: [4]float32{0.95, 0.95, 0.95, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				// Outer squircle shadow with uniform radius in Param[2]=16, Extra0=0 (no FlagRadii4Packed).
				{Geom: [4]float32{20, 20, 64, 64}, Color0: [4]float32{0.1, 0.1, 0.3, 0.8}, Param: [4]float32{6, 2, 16, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagSquircle)},
				// Inset squircle shadow with uniform radius in Param[2]=18, Extra0=0 (no FlagRadii4Packed).
				{Geom: [4]float32{104, 20, 68, 68}, Color0: [4]float32{0.6, 0.1, 0.1, 0.85}, Param: [4]float32{8, 4, 18, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagInsetShadow|scene.FlagSquircle)},
				// Inset bevel shadow with uniform radius in Param[2]=18, Extra0=0.
				{Geom: [4]float32{20, 108, 68, 68}, Color0: [4]float32{0.1, 0.5, 0.1, 0.85}, Param: [4]float32{6, 4, 18, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagInsetShadow|scene.FlagBevel)},
				// Outer bevel shadow with uniform radius in Param[2]=16, Extra0=0.
				{Geom: [4]float32{108, 108, 64, 64}, Color0: [4]float32{0.3, 0.1, 0.5, 0.8}, Param: [4]float32{6, 2, 16, 0}, Kind: scene.PackItemKind(scene.KindShadow, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagBevel)},
			},
			Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 4, LayerOpIdx: -1}},
		}
		bufM, bufV, bufS := renderThreeWay(t, "shadow_sq_bv_inset", mtlR, vkR, swR, sc, res, scene.CullCPU, W, H)
		// Top-left corner of inset squircle shadow (105, 21) is outside radius-18 corner -> must remain background white!
		for name, buf := range map[string][]byte{"metal": bufM, "vulkan": bufV, "software": bufS} {
			off := (21*W + 105) * 4
			if buf[off] < 235 || buf[off+1] < 235 || buf[off+2] < 235 {
				t.Fatalf("%s inset squircle corner (105,21) = %v, want unclipped white background ~(242,242,242,255)", name, buf[off:off+4])
			}
		}
		assertThreeWayBoxDiff(t, "shadow_sq_bv_inset_all", bufM, bufV, bufS, W, 0, 0, W, H, 3)
	})

	// 8. SC-03 / SW-05 #4: MaterialBlendOpaque rounded AA edge parity across Metal, Vulkan, Software.
	t.Run("ThreeWayMaterialBlendOpaqueRoundedAAParity", func(t *testing.T) {
		opaqueMatH, ok := matReg.Register(gpu.MaterialDesc{
			Name:       "parity_opaque_rounded",
			EntryPoint: "_etch_custom_fs",
			BlendMode:  gpu.MaterialBlendOpaque,
			MSLSource:  parityTransientMSL,
			SPIRV:      parityTransientSPIRV,
			SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
				return [4]float32{in.UV[0] * in.Color[0], in.UV[1] * in.Color[1], 0.5 * in.Color[2], in.Color[3]}
			},
		})
		if !ok {
			t.Fatal("Register parity_opaque_rounded failed")
		}
		defer matReg.DeleteHandle(opaqueMatH)

		sc := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			SceneFlags: scene.SceneFlagHasCustom,
			ClearColor: [4]float32{1, 0, 0, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{32, 32, 96, 96}, Color0: [4]float32{0, 1, 0, 1}, Extra0: 18, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			},
			Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1}},
		}
		fillTestBounds(sc)
		sc.Bounds[1].PSOBucket = scene.PackCustomRef(gpu.MaterialID(opaqueMatH), 0)
		bufM, bufV, bufS := renderThreeWay(t, "opaque_custom_aa", mtlR, vkR, swR, sc, res, scene.CullCPU, W, H)
		// Every pixel on the opaque red canvas (including rounded custom AA corners) MUST keep alpha == 255 (no dark transparent fringe!).
		for name, buf := range map[string][]byte{"metal": bufM, "vulkan": bufV, "software": bufS} {
			for y := 30; y < 130; y++ {
				for x := 30; x < 130; x++ {
					if a := buf[(y*W+x)*4+3]; a < 253 {
						t.Fatalf("%s MaterialBlendOpaque AA pixel (%d,%d) alpha=%d, want ~255 (dark fringe bug)", name, x, y, a)
					}
				}
			}
		}
		assertThreeWayBoxDiff(t, "opaque_custom_aa_full", bufM, bufV, bufS, W, 28, 28, 132, 132, 3)
	})

	// 9. SC-03 / MT-07: Right/bottom overhanging custom BackdropBlur > 0 on a bucketed
	// cache RT whose padding [validW..w, validH..h) contains stale vivid magenta from a
	// prior larger frame. Must edge-clamp strictly to validW x validH with zero padding
	// bleed and 3-way parity across Metal, Vulkan, and Software.
	t.Run("ThreeWayCustomBackdropBlurOverhangBucketedRT", func(t *testing.T) {
		// Frame 1: populate cache key 0xC0DE with a 110x110 bright magenta layer so the
		// allocated bucketed texture (>=110x110) has vivid magenta in [70..110, 70..110).
		sc1 := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			ClearColor: [4]float32{0.05, 0.05, 0.08, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.05, 0.05, 0.08, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{10, 10, 110, 110}, Color0: [4]float32{1.0, 0.0, 1.0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: scene.BlendNormal, Opacity: 1, Bounds: geom.RectF{X: 10, Y: 10, W: 110, H: 110}, CacheKey: 0xC0DE, CacheGen: 1},
				{Kind: scene.LayerOpPop, SpanIdx: 2, Blend: scene.BlendNormal, Opacity: 1, Bounds: geom.RectF{X: 10, Y: 10, W: 110, H: 110}},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0, Bounds: geom.RectF{X: 10, Y: 10, W: 110, H: 110}},
				{FirstItem: 2, ItemCount: 0, LayerOpIdx: 1},
			},
		}
		_, _, _ = renderThreeWay(t, "overhang_prime", mtlR, vkR, swR, sc1, res, scene.CullCPU, W, H)

		// Frame 2: shrink the same cache key 0xC0DE (CacheGen=2) to 70x70 pure green and
		// draw a custom item with BackdropBlur=8 overhanging right/bottom by 18px into the
		// stale magenta padding region [70..88, 70..88).
		sc2 := &scene.GPUScene{
			LayoutWidth: W, LayoutHeight: H, Scale: 1,
			SceneFlags: scene.SceneFlagHasCustom,
			ClearColor: [4]float32{0.05, 0.05, 0.08, 1},
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			CustomBindings: []scene.CustomTexBinding{
				{},
				{MatID: gpu.MaterialID(bdMatH), Flags: scene.CustomBindBackdrop, BackdropBlur: 8},
			},
			Items: []scene.Item{
				{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.05, 0.05, 0.08, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{10, 10, 70, 70}, Color0: [4]float32{0.0, 0.9, 0.0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
				{Geom: [4]float32{50, 50, 48, 48}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: scene.BlendNormal, Opacity: 1, Bounds: geom.RectF{X: 10, Y: 10, W: 70, H: 70}, CacheKey: 0xC0DE, CacheGen: 2},
				{Kind: scene.LayerOpPop, SpanIdx: 2, Blend: scene.BlendNormal, Opacity: 1, Bounds: geom.RectF{X: 10, Y: 10, W: 70, H: 70}},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 2, LayerOpIdx: 0, Bounds: geom.RectF{X: 10, Y: 10, W: 70, H: 70}},
				{FirstItem: 3, ItemCount: 0, LayerOpIdx: 1},
			},
		}
		fillTestBounds(sc2)
		sc2.Bounds[2].PSOBucket = scene.PackCustomRef(gpu.MaterialID(bdMatH), 1)
		bufM, bufV, bufS := renderThreeWay(t, "overhang_bucketed_blur", mtlR, vkR, swR, sc2, res, scene.CullCPU, W, H)

		// Near the right/bottom edge of the 70x70 layer (74, 74): backdrop is pure green
		// (0, 0.9, 0), so backdrop_tint returns (0.15, 0.95, 0, 1) -> ~(38, 242, 0, 255).
		// Any leak from stale magenta padding (1, 0, 1) would spike R > 60 and B > 30!
		for name, buf := range map[string][]byte{"metal": bufM, "vulkan": bufV, "software": bufS} {
			off := (74*W + 74) * 4
			if buf[off] > 55 || buf[off+1] < 220 || buf[off+2] > 12 {
				t.Fatalf("%s overhanging bucketed blur pixel (74,74) = %v, want ~(38,242,0,255) with zero magenta padding bleed", name, buf[off:off+4])
			}
		}
		assertThreeWayBoxDiff(t, "overhang_bucketed_blur_roi", bufM, bufV, bufS, W, 10, 10, 80, 80, 4)
	})
}
