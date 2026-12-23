//go:build darwin

package metal

import (
	"fmt"
	"image"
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

// Custom-item external textures must be uploaded/ensured BEFORE any render pass opens
// (including staged-blit mode !useSharedTextures), and drawCustomItem must never invoke
// ensureExternal / open a blit encoder mid-render-pass.
func TestMetalCustomItemExternalTexturePrePassStagedAndShared(t *testing.T) {
	const W, H = 64, 64
	for _, tc := range []struct {
		name      string
		useShared bool
	}{
		{"SharedUMA", true},
		{"StagedBlitPrivate", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewOffscreenRenderer(W, H, 1)
			if err != nil {
				t.Fatalf("NewOffscreenRenderer: %v", err)
			}
			defer r.Destroy()
			r.store.useSharedTextures = tc.useShared

			texReg := gpu.NewTextureRegistry()
			defer texReg.Close()

			mkPix := func(cr, cg, cb, ca byte) []byte {
				p := make([]byte, 8*8*4)
				for i := 0; i < len(p); i += 4 {
					p[i], p[i+1], p[i+2], p[i+3] = cr, cg, cb, ca
				}
				return p
			}

			texH, ok := texReg.Register(gpu.ExternalTextureDesc{
				Kind:      gpu.ExternalHandleSoftwareBuffer,
				Width:     8,
				Height:    8,
				Format:    gpu.TexFormatRGBA8Premul,
				CPUPixels: mkPix(20, 220, 40, 255),
				CPUStride: 8 * 4,
			})
			if !ok {
				t.Fatal("Register external texture failed")
			}

			mats := gpu.NewMaterialRegistry()
			matH, ok := mats.Register(gpu.MaterialDesc{
				Name:       "sample_t0",
				EntryPoint: "_etch_custom_fs",
				MSLSource: `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]], texture2d<float> t0 [[texture(0)]], sampler s [[sampler(0)]]) {
	return t0.sample(s, in.uv);
}`,
			})
			if !ok {
				t.Fatal("Register material failed")
			}

			sc := testScene(W, H, 1)
			sc.ClearColor = [4]float32{0, 0, 0, 1}
			sc.SceneFlags = scene.SceneFlagHasCustom
			sc.CustomBindings = []scene.CustomTexBinding{
				{},
				{MatID: gpu.MaterialID(matH), Tex: [4]uint16{gpu.TextureID(texH), 0, 0, 0}},
			}
			sc.Items = []scene.Item{
				{
					Geom:    [4]float32{8, 8, 48, 48},
					Color0:  [4]float32{1, 1, 1, 1},
					Kind:    scene.PackItemKind(scene.KindCustom, 0, 0),
					ClipIdx: scene.ClipNone,
				},
			}
			addTestBounds(sc)
			sc.Bounds[0].PSOBucket = scene.PackCustomRef(gpu.MaterialID(matH), 1)
			res := gpu.Resources{Textures: texReg, Materials: mats}

			// Frame 1: green external texture sampled via custom shader.
			if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), res); err != nil {
				t.Fatalf("Render frame 1: %v", err)
			}
			if r.store.activeBlit != 0 {
				t.Fatalf("activeBlit left open after Render")
			}
			if err := r.Present(); err != nil {
				t.Fatalf("Present frame 1: %v", err)
			}
			buf := make([]byte, W*H*4)
			r.Readback(buf)
			if p := pxAt(buf, W, 32, 32); p[0] > 30 || p[1] < 210 || p[2] > 50 || p[3] < 250 {
				t.Fatalf("frame 1 expected green ~(20,220,40,255), got %v", p)
			}

			// Frame 2: update external texture generation to orange and re-render.
			if _, ok := texReg.Update(texH, gpu.ExternalTextureDesc{
				Kind:      gpu.ExternalHandleSoftwareBuffer,
				Width:     8,
				Height:    8,
				Format:    gpu.TexFormatRGBA8Premul,
				CPUPixels: mkPix(240, 120, 10, 255),
				CPUStride: 8 * 4,
			}); !ok {
				t.Fatal("Update external texture failed")
			}
			if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), res); err != nil {
				t.Fatalf("Render frame 2: %v", err)
			}
			if err := r.Present(); err != nil {
				t.Fatalf("Present frame 2: %v", err)
			}
			r.Readback(buf)
			if p := pxAt(buf, W, 32, 32); p[0] < 230 || p[1] < 110 || p[1] > 130 || p[2] > 20 || p[3] < 250 {
				t.Fatalf("frame 2 expected orange ~(240,120,10,255), got %v", p)
			}
		})
	}
}

// captureCustomBackdrop must reopen the actual active pass target (scratch or export,
// never attaching main window depthTex when r.mainOpened is true) and return the live
// encoder so callers never double-endEncoding.
func TestMetalCustomBackdropInScratchLayerAndExportAfterMainOpen(t *testing.T) {
	const W, H = 128, 96
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	mats := gpu.NewMaterialRegistry()
	// Reads backdrop from t0 and swaps R and B channels so blue (20,40,220) -> red (220,40,20).
	swapRB, ok := mats.Register(gpu.MaterialDesc{
		Name:          "backdrop_swap_rb",
		EntryPoint:    "_etch_custom_fs",
		ReadsBackdrop: true,
		MSLSource: `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]], texture2d<float> t0 [[texture(0)]], sampler s [[sampler(0)]]) {
	float4 b = t0.sample(s, in.uv);
	return float4(b.b, b.g, b.r, 1.0);
}`,
	})
	if !ok {
		t.Fatal("Register swapRB material failed")
	}
	res := gpu.Resources{Materials: mats}

	t.Run("ScratchOpacityLayerAfterMainOpen", func(t *testing.T) {
		for _, blur := range []float32{0, 2} {
			sc := testScene(W, H, 1)
			sc.ClearColor = [4]float32{0.05, 0.05, 0.05, 1}
			sc.SceneFlags = scene.SceneFlagHasCustom
			sc.CustomBindings = []scene.CustomTexBinding{
				{},
				{MatID: gpu.MaterialID(swapRB), Flags: scene.CustomBindBackdrop, BackdropBlur: blur},
			}
			// Span 0 (mainFB): dark gray background rect -> opens mainRE before scratch layer!
			// Span 1 (IMR scratch opacity layer): blue rect, then custom backdrop-reading shader on top.
			sc.Items = []scene.Item{
				{
					Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.1, 0.1, 1},
					Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
					XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
				},
				{
					Geom: [4]float32{20, 16, 80, 60}, Color0: [4]float32{20.0 / 255, 40.0 / 255, 220.0 / 255, 1},
					Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
				},
				{
					Geom: [4]float32{32, 24, 48, 40}, Color0: [4]float32{1, 1, 1, 1},
					Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
				},
			}
			sc.Spans = []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
				{FirstItem: 1, ItemCount: 2, LayerOpIdx: 0},
			}
			sc.LayerOps = []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.99, Bounds: geom.RectF{X: 20, Y: 16, W: 80, H: 60}},
				{Kind: scene.LayerOpPop, SpanIdx: 2, Opacity: 0.99, Bounds: geom.RectF{X: 20, Y: 16, W: 80, H: 60}},
			}
			addTestBounds(sc)
			sc.Bounds[2].PSOBucket = scene.PackCustomRef(gpu.MaterialID(swapRB), 1)

			// Force IMR mode so opacity layer uses scratchTex (non-memoryless) AND test nested per-group too.
			plan := compileTestPlan(r, sc, scene.CullCPU, true)
			if _, err := r.Render(sc, plan, res); err != nil {
				t.Fatalf("blur=%v Render: %v", blur, err)
			}
			if err := r.Present(); err != nil {
				t.Fatalf("blur=%v Present: %v", blur, err)
			}
			buf := make([]byte, W*H*4)
			r.Readback(buf)
			// Inside custom shader rect (32..80, 24..64): blue (20,40,220) swapped to red (220,40,20).
			if p := pxAt(buf, W, 56, 44); p[0] < 200 || p[2] > 40 || p[3] < 250 {
				t.Fatalf("blur=%v scratch custom backdrop mismatch: got %v, want red ~(220,40,20,255)", blur, p)
			}
			// Outside custom shader but inside blue rect: remains blue.
			if p := pxAt(buf, W, 24, 20); p[2] < 200 || p[0] > 40 {
				t.Fatalf("blur=%v surrounding scratch rect corrupted: got %v", blur, p)
			}
		}
	})

	t.Run("NestedPerGroupScratchBackdropAfterMainOpen", func(t *testing.T) {
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.SceneFlags = scene.SceneFlagHasCustom
		sc.CustomBindings = []scene.CustomTexBinding{
			{},
			{MatID: gpu.MaterialID(swapRB), Flags: scene.CustomBindBackdrop},
		}
		sc.Items = []scene.Item{
			// MainFB item to ensure mainOpened == true
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.1, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Outer scratch layer item
			{Geom: [4]float32{10, 10, 100, 76}, Color0: [4]float32{0.2, 0.2, 0.2, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Inner per-group RT: blue rect + custom backdrop shader
			{Geom: [4]float32{24, 20, 64, 48}, Color0: [4]float32{20.0 / 255, 40.0 / 255, 220.0 / 255, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{32, 26, 40, 32}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
			{FirstItem: 2, ItemCount: 2, LayerOpIdx: 1},
		}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.99, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 76}},
			{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.99, Bounds: geom.RectF{X: 24, Y: 20, W: 64, H: 48}},
			{Kind: scene.LayerOpPop, SpanIdx: 3, Opacity: 0.99, Bounds: geom.RectF{X: 24, Y: 20, W: 64, H: 48}},
			{Kind: scene.LayerOpPop, SpanIdx: 3, Opacity: 0.99, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 76}},
		}
		addTestBounds(sc)
		sc.Bounds[3].PSOBucket = scene.PackCustomRef(gpu.MaterialID(swapRB), 1)

		plan := compileTestPlan(r, sc, scene.CullCPU, true)
		if _, err := r.Render(sc, plan, res); err != nil {
			t.Fatalf("Render nested per-group backdrop: %v", err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present nested per-group backdrop: %v", err)
		}
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		if p := pxAt(buf, W, 52, 42); p[0] < 200 || p[2] > 40 || p[3] < 250 {
			t.Fatalf("nested per-group custom backdrop mismatch: got %v, want red ~(220,40,20,255)", p)
		}
	})

	t.Run("ExportOnlyPassAfterMainOpen", func(t *testing.T) {
		const expID = uint16(9)
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0.1, 0.1, 0.1, 1}
		sc.SceneFlags = scene.SceneFlagHasCustom
		sc.CustomBindings = []scene.CustomTexBinding{
			{},
			{MatID: gpu.MaterialID(swapRB), Flags: scene.CustomBindBackdrop},
		}
		// Span 0 runs on mainFB (128x96 RGBA8Unorm with depthTex), opening r.mainOpened = true.
		// Span 1 runs in ExportOnly pass (64x48 BGRA8Unorm, no depthTex!) with a backdrop-reading custom shader.
		sc.Items = []scene.Item{
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.2, 0.3, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			{Geom: [4]float32{10, 10, 64, 48}, Color0: [4]float32{20.0 / 255, 40.0 / 255, 220.0 / 255, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{22, 18, 36, 28}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true},
			{FirstItem: 1, ItemCount: 2, LayerOpIdx: 0},
		}
		sc.LayerOps = []scene.LayerOp{
			{Kind: scene.LayerOpExport, SpanIdx: 1, SpanCount: 1, ExportID: expID, ExportOnly: true, Bounds: geom.RectF{X: 10, Y: 10, W: 64, H: 48}},
		}
		addTestBounds(sc)
		sc.Bounds[2].PSOBucket = scene.PackCustomRef(gpu.MaterialID(swapRB), 1)

		plan := compileTestPlan(r, sc, scene.CullCPU, false)
		if _, err := r.Render(sc, plan, res); err != nil {
			t.Fatalf("Render export backdrop: %v", err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present export backdrop: %v", err)
		}
		expBuf := make([]byte, 64*48*4)
		_, ew, eh, ok := r.ReadbackExportPass(expID, expBuf)
		if !ok || ew != 64 || eh != 48 {
			t.Fatalf("ReadbackExportPass failed ok=%v %dx%d", ok, ew, eh)
		}
		// Export ROI origin is (10,10), custom shader rect is (22..58, 18..46) -> local (12..48, 8..36).
		if p := pxAt(expBuf, 64, 30, 22); p[0] < 200 || p[2] > 40 || p[3] < 250 {
			t.Fatalf("export pass custom backdrop mismatch: got %v, want red ~(220,40,20,255)", p)
		}
		// Outside custom shader inside export blue rect -> blue.
		if p := pxAt(expBuf, 64, 4, 4); p[2] < 200 || p[0] > 40 {
			t.Fatalf("export pass background rect corrupted: got %v", p)
		}
	})
}

// Nested offscreen layers (both parent in scratchTex AND parent in perGroupRTs,
// both with and without framebuffer fetch) at 2x Retina scale must match software parity
// with exact logical DIP offsets (no double division by r.scale).
func TestMetalNestedOffscreenLayers2xRetinaParity(t *testing.T) {
	const W, H = 240, 180
	const scale float32 = 2.0

	buildNestedScene := func(threeLevel bool) *scene.GPUScene {
		sc := testScene(W, H, scale) // 120x90 logical DIPs at 2x Retina
		sc.ClearColor = [4]float32{0.08, 0.10, 0.14, 1}
		if !threeLevel {
			// 2-level: Parent in scratchTex at (16, 12, 88, 66) DIPs, Child in perGroupRTs at (30, 22, 52, 40) DIPs,
			// with parent items BOTH before AND after child pop!
			sc.Items = []scene.Item{
				// Span 0: main background
				{Geom: [4]float32{0, 0, 120, 90}, Color0: [4]float32{0.1, 0.15, 0.2, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				// Span 1: outer layer (before child) - solid blue
				{Geom: [4]float32{16, 12, 88, 66}, Color0: [4]float32{0.1, 0.2, 0.9, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				// Span 2: inner child layer - bright red
				{Geom: [4]float32{30, 22, 52, 40}, Color0: [4]float32{0.95, 0.15, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				// Span 3: outer layer (after child pop) - green badge overlapping right side of child
				{Geom: [4]float32{64, 34, 30, 24}, Color0: [4]float32{0.1, 0.9, 0.2, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			}
			sc.Spans = []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
				{FirstItem: 2, ItemCount: 1, LayerOpIdx: 1},
				{FirstItem: 3, ItemCount: 1, LayerOpIdx: 0},
			}
			sc.LayerOps = []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.75, Bounds: geom.RectF{X: 16, Y: 12, W: 88, H: 66}},
				{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.60, Bounds: geom.RectF{X: 30, Y: 22, W: 52, H: 40}},
				{Kind: scene.LayerOpPop, SpanIdx: 3, Opacity: 0.60, Bounds: geom.RectF{X: 30, Y: 22, W: 52, H: 40}},
				{Kind: scene.LayerOpPop, SpanIdx: 4, Opacity: 0.75, Bounds: geom.RectF{X: 16, Y: 12, W: 88, H: 66}},
			}
		} else {
			// 3-level: Grandparent in scratchTex (12, 10, 96, 70), Parent in perGroupRTs (24, 18, 72, 54),
			// Child in perGroupRTs (40, 28, 36, 30). Specifically exercises perGroupRT -> perGroupRT HiDPI offset!
			sc.Items = []scene.Item{
				{Geom: [4]float32{0, 0, 120, 90}, Color0: [4]float32{0.05, 0.08, 0.12, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				{Geom: [4]float32{12, 10, 96, 70}, Color0: [4]float32{0.15, 0.25, 0.85, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				{Geom: [4]float32{24, 18, 72, 54}, Color0: [4]float32{0.15, 0.80, 0.30, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				{Geom: [4]float32{40, 28, 36, 30}, Color0: [4]float32{0.95, 0.85, 0.10, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			}
			sc.Spans = []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
				{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
				{FirstItem: 2, ItemCount: 1, LayerOpIdx: 1},
				{FirstItem: 3, ItemCount: 1, LayerOpIdx: 2},
			}
			sc.LayerOps = []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.85, Bounds: geom.RectF{X: 12, Y: 10, W: 96, H: 70}},
				{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.70, Bounds: geom.RectF{X: 24, Y: 18, W: 72, H: 54}},
				{Kind: scene.LayerOpPush, SpanIdx: 3, Opacity: 0.80, Bounds: geom.RectF{X: 40, Y: 28, W: 36, H: 30}},
				{Kind: scene.LayerOpPop, SpanIdx: 4, Opacity: 0.80, Bounds: geom.RectF{X: 40, Y: 28, W: 36, H: 30}},
				{Kind: scene.LayerOpPop, SpanIdx: 4, Opacity: 0.70, Bounds: geom.RectF{X: 24, Y: 18, W: 72, H: 54}},
				{Kind: scene.LayerOpPop, SpanIdx: 4, Opacity: 0.85, Bounds: geom.RectF{X: 12, Y: 10, W: 96, H: 70}},
			}
		}
		addTestBounds(sc)
		return sc
	}

	sw := software.NewRenderer(W, H, scale)
	defer sw.Destroy()

	for _, fbf := range []bool{true, false} {
		for _, threeLevel := range []bool{false, true} {
			name := fmt.Sprintf("FBF=%v_Levels=%d", fbf, 2+bool2Int(threeLevel))
			t.Run(name, func(t *testing.T) {
				dev, err := NewDevice()
				if err != nil {
					t.Fatalf("NewDevice: %v", err)
				}
				defer dev.Close()
				if !fbf {
					dev.supportsFramebufferFetch = false
				}
				r, err := newOffscreenMode(dev, W, H, scale, false)
				if err != nil {
					t.Fatalf("newOffscreenMode: %v", err)
				}
				defer r.Destroy()

				sc := buildNestedScene(threeLevel)
				if _, err := sw.Render(sc, nil, gpu.Resources{}); err != nil {
					t.Fatalf("software Render: %v", err)
				}
				swPix := sw.Pixels()

				plan := compileTestPlan(r, sc, scene.CullCPU, true)
				if _, err := r.Render(sc, plan, gpu.Resources{}); err != nil {
					t.Fatalf("Metal Render: %v", err)
				}
				if err := r.Present(); err != nil {
					t.Fatalf("Metal Present: %v", err)
				}
				gpuPix := make([]byte, W*H*4)
				r.Readback(gpuPix)

				maxDiff := 0
				mismatches := 0
				var sampleErr string
				for y := range H {
					for x := range W {
						gp := pxAt(gpuPix, W, x, y)
						sp := pxAt(swPix, W, x, y)
						for c := range 4 {
							d := int(gp[c]) - int(sp[c])
							if d < 0 {
								d = -d
							}
							if d > maxDiff {
								maxDiff = d
							}
							if d > 3 {
								mismatches++
								if sampleErr == "" {
									sampleErr = fmt.Sprintf("px(%d,%d) gpu=%v sw=%v", x, y, gp, sp)
								}
								break
							}
						}
					}
				}
				if mismatches > 0 {
					t.Fatalf("%s: %d pixel mismatches vs 2x Retina software (maxDiff=%d, first=%s)", name, mismatches, maxDiff, sampleErr)
				}
			})
		}
	}
}

// Multi-window shared Device.customPSOs must NOT release old PSOs while another
// live Renderer still has an uncompleted frame referencing them, and concurrent
// rendering + Material updates across multiple windows must be race- and UAF-free.
func TestMetalMultiWindowCustomMaterialUpdateNoUAF(t *testing.T) {
	const W, H = 48, 48
	dev, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	defer dev.Close()

	mats := gpu.NewMaterialRegistry()
	mkMat := func(r, g, b float32) gpu.MaterialDesc {
		return gpu.MaterialDesc{
			Name:       "multi_win_mat",
			EntryPoint: "_etch_custom_fs",
			MSLSource: fmt.Sprintf(`#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]]) {
	return float4(%f, %f, %f, 1.0);
}`, r, g, b),
		}
	}
	matH, ok := mats.Register(mkMat(0.95, 0.05, 0.05)) // gen 1: red
	if !ok {
		t.Fatal("Register material failed")
	}
	res := gpu.Resources{Materials: mats}

	mkScene := func() *scene.GPUScene {
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.SceneFlags = scene.SceneFlagHasCustom
		sc.Items = []scene.Item{{
			Geom: [4]float32{4, 4, 40, 40}, Color0: [4]float32{1, 1, 1, 1},
			Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
		}}
		addTestBounds(sc)
		sc.Bounds[0].PSOBucket = scene.PackCustomRef(gpu.MaterialID(matH), 0)
		return sc
	}

	// Part 1: Deterministic deferred-release verification across two windows.
	r1, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		t.Fatalf("r1: %v", err)
	}
	r2, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		r1.Destroy()
		t.Fatalf("r2: %v", err)
	}
	defer r2.Destroy()

	sc1, sc2 := mkScene(), mkScene()
	// Both render gen 1 (red). r2 keeps its command buffer uncommitted/in-flight!
	if _, err := r1.Render(sc1, compileTestPlan(r1, sc1, scene.CullCPU, false), res); err != nil {
		t.Fatalf("r1 gen1 Render: %v", err)
	}
	_ = r1.Present()
	if _, err := r2.Render(sc2, compileTestPlan(r2, sc2, scene.CullCPU, false), res); err != nil {
		t.Fatalf("r2 gen1 Render: %v", err)
	}

	// Update material to gen 2 (green) while r2 still holds gen 1 cmd buffer!
	relBefore := customPSOReleases.Load()
	if _, ok := mats.Update(matH, mkMat(0.05, 0.95, 0.05)); !ok {
		t.Fatal("mats.Update failed")
	}

	// r1 renders & completes 5 full frames with gen 2, then is Destroy()ed!
	for i := range 5 {
		if _, err := r1.Render(sc1, compileTestPlan(r1, sc1, scene.CullCPU, false), res); err != nil {
			t.Fatalf("r1 gen2 Render[%d]: %v", i, err)
		}
		_ = r1.Present()
	}
	r1.Destroy()

	// Gen 1 PSO MUST STILL BE RETAINED on dev until r2 completes its gen 1 frame!
	if customPSOReleases.Load() != relBefore {
		t.Fatal("gen 1 custom PSO was prematurely released while r2 still had an uncompleted gen 1 command buffer")
	}

	// Now r2 commits & completes its gen 1 frame — must render clean red with 0 UAF/validation error!
	if err := r2.Present(); err != nil {
		t.Fatalf("r2 gen1 Present: %v", err)
	}
	buf2 := make([]byte, W*H*4)
	r2.Readback(buf2)
	if p := pxAt(buf2, W, 24, 24); p[0] < 230 || p[1] > 25 || p[2] > 25 {
		t.Fatalf("r2 gen1 readback corrupted: got %v, want red", p)
	}
	if customPSOReleases.Load() == relBefore {
		t.Fatal("gen 1 custom PSO was not drained after r2 completed its gen 1 frame")
	}

	// Part 2: Concurrent multi-window rendering + repeated material updates under -race.
	w1, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		t.Fatalf("w1: %v", err)
	}
	defer w1.Destroy()
	w2, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		t.Fatalf("w2: %v", err)
	}
	defer w2.Destroy()

	var wg sync.WaitGroup
	errCh := make(chan error, 3)
	runWin := func(win *Renderer) {
		defer wg.Done()
		sc := mkScene()
		for range 16 {
			if _, err := win.Render(sc, compileTestPlan(win, sc, scene.CullCPU, false), res); err != nil {
				errCh <- err
				return
			}
			if err := win.Present(); err != nil {
				errCh <- err
				return
			}
		}
	}
	wg.Add(3)
	go runWin(w1)
	go runWin(w2)
	go func() {
		defer wg.Done()
		for i := range 8 {
			c := float32(i%4+1) * 0.2
			mats.Update(matH, mkMat(c, 1.0-c, 0.5))
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent multi-window error: %v", err)
	}
}

// Atlas pages 8..15 (default PagedAtlas MaxPages=16) and beyond must bind and
// sample accurately rather than being silently dropped at the old 8-page cap.
func TestMetalAtlasPagesBeyond8(t *testing.T) {
	const W, H = 96, 64
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// Default MaxPages (0 -> 16) with 32x32 pages so 13 full 30x30 allocations reach page 12.
	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 32, MaxPageSize: 32})
	colorAtlas := atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 32, MaxPageSize: 32})

	var mSlot, cSlot atlas.Slot
	for i := range 13 {
		var ok bool
		mSlot, ok = maskAtlas.Alloc(30, 30, 1)
		if !ok {
			t.Fatalf("maskAtlas.Alloc[%d] failed", i)
		}
		cSlot, ok = colorAtlas.Alloc(30, 30, 1)
		if !ok {
			t.Fatalf("colorAtlas.Alloc[%d] failed", i)
		}
	}
	if mSlot.Page < 10 || cSlot.Page < 10 {
		t.Fatalf("expected page >= 10, got mask=%d color=%d", mSlot.Page, cSlot.Page)
	}
	mPix := make([]byte, 30*30)
	for i := range mPix {
		mPix[i] = 255
	}
	maskAtlas.Put(mSlot, mPix, 30)
	cPix := make([]byte, 30*30*4)
	for i := 0; i < len(cPix); i += 4 {
		cPix[i], cPix[i+1], cPix[i+2], cPix[i+3] = 20, 230, 180, 255
	}
	colorAtlas.Put(cSlot, cPix, 30*4)

	sc := testScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.GlyphMetrics = []scene.GlyphMetric{
		{U0: float32(mSlot.X) / 32, V0: float32(mSlot.Y) / 32, DU: 30.0 / 32, DV: 30.0 / 32, W: 30, H: 30, Page: uint32(mSlot.Page), AtlasKind: 0},
		{U0: float32(cSlot.X) / 32, V0: float32(cSlot.Y) / 32, DU: 30.0 / 32, DV: 30.0 / 32, W: 30, H: 30, Page: uint32(cSlot.Page), AtlasKind: 2},
	}
	sc.Glyphs = []scene.GlyphInst{
		{DXQ4: 0, DYQ4: 0, MetricIdx: 0, Flags: 0},
		{DXQ4: 40 * 16, DYQ4: 0, MetricIdx: 1, Flags: uint16(scene.FlagColorEmoji)},
	}
	sc.Items = []scene.Item{{
		Geom:    [4]float32{8, 12, 76, 36},
		Color0:  [4]float32{0.95, 0.2, 0.1, 1},
		Param:   [4]float32{math.Float32frombits(0), 2, 1, 0},
		Kind:    scene.PackItemKind(scene.KindGlyphRun, 0, 0),
		ClipIdx: scene.ClipNone,
	}}
	addTestBounds(sc)
	res := gpu.Resources{MaskAtlas: maskAtlas, ColorAtlas: colorAtlas}

	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		if _, err := r.Render(sc, compileTestPlan(r, sc, cull, false), res); err != nil {
			t.Fatalf("cull=%v Render: %v", cull, err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("cull=%v Present: %v", cull, err)
		}
		buf := make([]byte, W*H*4)
		r.Readback(buf)
		// Mask glyph on page >= 10: red ~(242, 51, 25, 255)
		if p := pxAt(buf, W, 20, 24); p[0] < 220 || p[1] > 70 || p[3] < 240 {
			t.Fatalf("cull=%v mask glyph on page %d rendered wrong/blank: %v", cull, mSlot.Page, p)
		}
		// Color glyph on page >= 10: teal ~(20, 230, 180, 255)
		if p := pxAt(buf, W, 60, 24); p[1] < 215 || p[2] < 165 || p[0] > 35 {
			t.Fatalf("cull=%v color glyph on page %d rendered wrong/blank: %v", cull, cSlot.Page, p)
		}
	}
}

// Newly allocated atlas textures AND reused slot.tex on generation bump must be
// zero-cleared so bilinear sampling never reads stale/uninitialized VRAM texels.
func TestMetalAtlasClearNewAndGenBump(t *testing.T) {
	dev, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	defer dev.Close()

	readTexRGBA := func(tex id, w, h int, shared bool) []byte {
		out := make([]byte, w*h*4)
		if shared {
			texGetBytes(tex, unsafe.Pointer(&out[0]), uint64(w*4), mtlRegion{Size: mtlSize{uint64(w), uint64(h), 1}}, 0)
			return out
		}
		rb := msg2(dev.mtlDev, selNewBufferWithLengthOptions, uintptr(len(out)), uintptr(mtlResourceStorageModeShared))
		defer releaseObj(rb)
		cmd := msg0(dev.queue, selCommandBuffer)
		blit := msg0(cmd, selBlitCommandEncoder)
		blitCopyTextureToBuffer(blit, tex, 0, 0, mtlOrigin{}, mtlSize{uint64(w), uint64(h), 1}, rb, 0, uint64(w*4), uint64(len(out)))
		msg0(blit, selEndEncoding)
		msg0(cmd, selCommit)
		msg0(cmd, selWaitUntilCompleted)
		copy(out, unsafe.Slice((*byte)(msgPtr0(rb, selContents)), len(out)))
		return out
	}

	for _, shared := range []bool{false, true} {
		name := "PrivateStaged"
		if shared {
			if !dev.hasUnifiedMemory {
				continue
			}
			name = "SharedUMA"
		}
		t.Run(name, func(t *testing.T) {
			const sz = 32
			store := newStagedUploadStoreWithMode(dev.mtlDev, shared)
			defer store.destroy()

			// Gen 1: fill entire 32x32 page with 0xFF.
			full := make([]byte, sz*sz*4)
			for i := range full {
				full[i] = 0xFF
			}
			cmd1 := msg0(dev.queue, selCommandBuffer)
			store.beginFrame(cmd1, 0)
			store.EnsurePage(scene.AtlasColor, 0, sz, sz, 4, 1)
			store.UploadRect(scene.AtlasColor, 0, image.Rect(0, 0, sz, sz), full, sz*4)
			store.endBlitIfOpen()
			msg0(cmd1, selCommit)
			msg0(cmd1, selWaitUntilCompleted)
			texGen1 := store.atlasTexture(scene.AtlasColor, 0)
			if texGen1 == 0 {
				t.Fatal("gen 1 texture is 0")
			}

			// Gen 2: bump generation keeping identical 32x32 size (private mode reuses slot.tex!),
			// and upload ONLY a 4x4 partial rect at (0,0) with 0xAA.
			part := make([]byte, 4*4*4)
			for i := range part {
				part[i] = 0xAA
			}
			cmd2 := msg0(dev.queue, selCommandBuffer)
			store.beginFrame(cmd2, 1)
			store.EnsurePage(scene.AtlasColor, 0, sz, sz, 4, 2)
			store.UploadRect(scene.AtlasColor, 0, image.Rect(0, 0, 4, 4), part, 4*4)
			store.endBlitIfOpen()
			msg0(cmd2, selCommit)
			msg0(cmd2, selWaitUntilCompleted)

			texGen2 := store.atlasTexture(scene.AtlasColor, 0)
			if !shared && texGen2 != texGen1 {
				t.Fatalf("expected private mode to reuse slot.tex on same-size gen bump")
			}
			got := readTexRGBA(texGen2, sz, sz, shared)
			for y := range sz {
				for x := range sz {
					p := pxAt(got, sz, x, y)
					if x < 4 && y < 4 {
						if p != [4]uint8{0xAA, 0xAA, 0xAA, 0xAA} {
							t.Fatalf("inside dirty rect (%d,%d): got %v, want 0xAA", x, y, p)
						}
					} else if p != [4]uint8{0, 0, 0, 0} {
						t.Fatalf("stale/uncleared texel at (%d,%d) after gen bump: got %v, want 0", x, y, p)
					}
				}
			}
		})
	}
}

// Verifies METAL-12 Pt 1 + GFX-13: MaterialRegistry.Delete (EvictEpoch) and
// MaterialRegistry.Close (RegisterCloseHook) sweep cached custom PSOs cleanly.
func TestMetalCustomPSOSweepOnDeleteAndRegistryClose(t *testing.T) {
	const W, H = 64, 64
	dev, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	defer dev.Close()
	r, err := newOffscreenMode(dev, W, H, 1, false)
	if err != nil {
		t.Fatalf("newOffscreenMode: %v", err)
	}
	defer r.Destroy()

	const solidMSL = `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]]) { return float4(0.8, 0.2, 0.1, 1.0); }`

	mats := gpu.NewMaterialRegistry()
	m1, ok := mats.Register(gpu.MaterialDesc{Name: "m1", EntryPoint: "_etch_custom_fs", MSLSource: solidMSL})
	if !ok {
		t.Fatal("Register m1 failed")
	}
	m2, ok := mats.Register(gpu.MaterialDesc{Name: "m2", EntryPoint: "_etch_custom_fs", MSLSource: solidMSL})
	if !ok {
		t.Fatal("Register m2 failed")
	}
	res := gpu.Resources{Materials: mats}

	renderMat := func(h gpu.MaterialHandle) {
		sc := testScene(W, H, 1)
		sc.SceneFlags = scene.SceneFlagHasCustom
		sc.Items = []scene.Item{{
			Geom: [4]float32{4, 4, 32, 32}, Color0: [4]float32{1, 1, 1, 1},
			Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
		}}
		addTestBounds(sc)
		sc.Bounds[0].PSOBucket = scene.PackCustomRef(gpu.MaterialID(h), 0)
		if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), res); err != nil {
			t.Fatalf("Render: %v", err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present: %v", err)
		}
	}
	renderMat(m1)
	renderMat(m2)

	dev.customPSOMu.Lock()
	nCached := len(dev.customPSOs)
	dev.customPSOMu.Unlock()
	if nCached != 2 {
		t.Fatalf("expected 2 cached custom PSOs, got %d", nCached)
	}

	// Delete m1 -> next Render must sweep m1's PSO via EvictEpoch while keeping m2.
	relBefore := customPSOReleases.Load()
	mats.DeleteHandle(m1)
	renderMat(m2)
	dev.customPSOMu.Lock()
	nAfterDel := len(dev.customPSOs)
	dev.customPSOMu.Unlock()
	if nAfterDel != 1 || customPSOReleases.Load() <= relBefore {
		t.Fatalf("DeleteHandle sweep failed: cached=%d (want 1), releases=%d->%d", nAfterDel, relBefore, customPSOReleases.Load())
	}

	// Close registry -> RegisterCloseHook must immediately evict m2 even without another Render!
	relBeforeClose := customPSOReleases.Load()
	mats.Close()
	dev.customPSOMu.Lock()
	nAfterClose := len(dev.customPSOs)
	dev.customPSOMu.Unlock()
	if nAfterClose != 0 || customPSOReleases.Load() <= relBeforeClose {
		t.Fatalf("MaterialRegistry.Close hook eviction failed: cached=%d (want 0), releases=%d->%d", nAfterClose, relBeforeClose, customPSOReleases.Load())
	}
}

// Verifies METAL-05/08/11 + MT-07: multiple custom backdrop captures of different
// sizes in one frame (plus off-edge negative origin & multi-pass blur) use exact
// per-slot customBackPool textures and preserve [0,1] frag.uv ABI.
func TestMetalCustomBackdropPoolMultiSizesAndOffEdge(t *testing.T) {
	const W, H = 128, 96
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	mats := gpu.NewMaterialRegistry()
	defer mats.Close()
	swapRB, ok := mats.Register(gpu.MaterialDesc{
		Name:          "pool_swap_rb",
		EntryPoint:    "_etch_custom_fs",
		ReadsBackdrop: true,
		MSLSource: `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]], texture2d<float> t0 [[texture(0)]], sampler s [[sampler(0)]]) {
	float4 b = t0.sample(s, in.uv);
	return float4(b.b, b.g, b.r, 1.0);
}`,
	})
	if !ok {
		t.Fatal("Register swapRB failed")
	}

	sc := testScene(W, H, 1)
	sc.SceneFlags = scene.SceneFlagHasCustom
	sc.CustomBindings = []scene.CustomTexBinding{
		{},
		{MatID: gpu.MaterialID(swapRB), Flags: scene.CustomBindBackdrop, BackdropBlur: 0},
		{MatID: gpu.MaterialID(swapRB), Flags: scene.CustomBindBackdrop, BackdropBlur: 12},
	}
	sc.Items = []scene.Item{
		// Left half blue, right half green.
		{Geom: [4]float32{0, 0, 64, H}, Color0: [4]float32{0.05, 0.1, 0.95, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		{Geom: [4]float32{64, 0, 64, H}, Color0: [4]float32{0.05, 0.95, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		// Custom 1: larger rect straddling left edge (negative X!) -> swaps blue to red.
		{Geom: [4]float32{-8, 8, 56, 40}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
		// Custom 2: smaller rect inside right half with large blur=12 -> swaps green to green (R<30, G>220, B<30).
		{Geom: [4]float32{76, 56, 24, 20}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
	}
	addTestBounds(sc)
	sc.Bounds[2].PSOBucket = scene.PackCustomRef(gpu.MaterialID(swapRB), 1)
	sc.Bounds[3].PSOBucket = scene.PackCustomRef(gpu.MaterialID(swapRB), 2)

	res := gpu.Resources{Materials: mats}
	if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), res); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if len(r.customBackPool) < 2 {
		t.Fatalf("expected >= 2 customBackPool slots, got %d", len(r.customBackPool))
	}
	buf := make([]byte, W*H*4)
	r.Readback(buf)
	// Inside Custom 1 (x=24, y=28): blue background swapped to red.
	if p := pxAt(buf, W, 24, 28); p[0] < 220 || p[2] > 30 {
		t.Fatalf("custom1 off-edge pixel (24,28) = %v, want red", p)
	}
	// Inside Custom 2 (x=88, y=66): green background blurred & swapped -> still green.
	if p := pxAt(buf, W, 88, 66); p[1] < 210 || p[0] > 40 || p[2] > 40 {
		t.Fatalf("custom2 blurred pixel (88,66) = %v, want green", p)
	}
}

// Verifies METAL-09: CoreGraphics sRGB CGColorSpace singleton loads cleanly for CAMetalLayer.colorspace.
func TestMetalSRGBColorSpaceSingleton(t *testing.T) {
	cs1 := cgSRGBColorSpace()
	if cs1 == 0 {
		t.Fatal("cgSRGBColorSpace() returned 0; expected valid kCGColorSpaceSRGB CGColorSpaceRef")
	}
	if cs2 := cgSRGBColorSpace(); cs2 != cs1 {
		t.Fatalf("cgSRGBColorSpace() not cached: %#x != %#x", cs2, cs1)
	}
	setLayerColorSpaceSRGB(0)
}

// Verifies concurrent MaterialRegistry.Close() vs Device.Close() teardown has zero
// races or leaked/dangling PSO releases under -race.
func TestMetalConcurrentMaterialCloseAndDeviceClose(t *testing.T) {
	const solidMSL = `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]]) { return float4(0.2, 0.7, 0.4, 1.0); }`

	for iter := range 6 {
		dev, err := NewDevice()
		if err != nil {
			t.Fatalf("iter %d NewDevice: %v", iter, err)
		}
		r, err := newOffscreenMode(dev, 32, 32, 1, false)
		if err != nil {
			dev.Close()
			t.Fatalf("iter %d newOffscreenMode: %v", iter, err)
		}
		mats := gpu.NewMaterialRegistry()
		h, ok := mats.Register(gpu.MaterialDesc{Name: "race_mat", EntryPoint: "_etch_custom_fs", MSLSource: solidMSL})
		if !ok {
			r.Destroy()
			dev.Close()
			t.Fatal("Register failed")
		}
		sc := testScene(32, 32, 1)
		sc.SceneFlags = scene.SceneFlagHasCustom
		sc.Items = []scene.Item{{
			Geom: [4]float32{2, 2, 16, 16}, Color0: [4]float32{1, 1, 1, 1},
			Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
		}}
		addTestBounds(sc)
		sc.Bounds[0].PSOBucket = scene.PackCustomRef(gpu.MaterialID(h), 0)
		if _, err := r.Render(sc, compileTestPlan(r, sc, scene.CullCPU, false), gpu.Resources{Materials: mats}); err != nil {
			r.Destroy()
			mats.Close()
			dev.Close()
			t.Fatalf("iter %d Render: %v", iter, err)
		}
		if err := r.Present(); err != nil {
			r.Destroy()
			mats.Close()
			dev.Close()
			t.Fatalf("iter %d Present: %v", iter, err)
		}
		r.Destroy()

		start := make(chan struct{})
		done := make(chan struct{}, 2)
		go func() {
			<-start
			mats.Close()
			done <- struct{}{}
		}()
		go func() {
			<-start
			dev.Close()
			done <- struct{}{}
		}()
		close(start)
		<-done
		<-done
	}
}
