//go:build darwin

package metal

import (
	"testing"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func TestMetalCustomShaderGPUCullAndInstancedBatching(t *testing.T) {
	const W, H = 160, 120
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	mats := gpu.NewMaterialRegistry()
	tintMSL := `#include <metal_stdlib>
using namespace metal;
struct _CustomIn {
    float2 uv    [[user(loc0)]];
    float4 color [[user(loc3), flat]];
};
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]]) { return in.color; }`

	matA, ok := mats.Register(gpu.MaterialDesc{
		Name:       "tint_a",
		EntryPoint: "_etch_custom_fs",
		MSLSource:  tintMSL,
	})
	if !ok {
		t.Fatal("register matA failed")
	}
	matB, ok := mats.Register(gpu.MaterialDesc{
		Name:       "tint_b",
		EntryPoint: "_etch_custom_fs",
		MSLSource:  tintMSL,
	})
	if !ok {
		t.Fatal("register matB failed")
	}
	matBackdrop, ok := mats.Register(gpu.MaterialDesc{
		Name:          "backdrop_invert",
		EntryPoint:    "_etch_custom_fs",
		ReadsBackdrop: true,
		MSLSource: `#include <metal_stdlib>
using namespace metal;
struct _CustomIn {
    float2 uv [[user(loc0)]];
};
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]],
                                texture2d<float> tex0 [[texture(0)]],
                                sampler s0 [[sampler(0)]]) {
    float4 bg = tex0.sample(s0, in.uv);
    return float4(1.0 - bg.r, 1.0 - bg.g, 1.0 - bg.b, 1.0);
}`,
	})
	if !ok {
		t.Fatal("register matBackdrop failed")
	}

	texReg := gpu.NewTextureRegistry()
	texPix := []byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255}
	extH, ok := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 2, Height: 2, Format: gpu.TexFormatRGBA8Premul,
		CPUPixels: texPix, CPUStride: 8,
	})
	if !ok {
		t.Fatal("register external texture failed")
	}

	idA, idB, idBack := gpu.MaterialID(matA), gpu.MaterialID(matB), gpu.MaterialID(matBackdrop)
	res := gpu.Resources{Materials: mats, Textures: texReg}

	t.Run("BatchSameMaterialAndKeepGPUCull", func(t *testing.T) {
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.Items = []scene.Item{
			// 0: Background rect behind custom items
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0.1, 0.1, 0.1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			// 1..4: Four consecutive same-material custom items (including #4 offscreen to test GPU culling)
			{Geom: [4]float32{10, 10, 24, 24}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{44, 10, 24, 24}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{78, 10, 24, 24}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{500, 10, 24, 24}, Color0: [4]float32{1, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			// 5: Foreground rect overlapping item #1's right edge to verify painter's order is preserved
			{Geom: [4]float32{28, 10, 10, 24}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: uint32(len(sc.Items)), LayerOpIdx: -1, DepthBiasPassA: true}}
		addTestBounds(sc)
		for idx := 1; idx <= 4; idx++ {
			sc.Bounds[idx].PSOBucket = scene.PackCustomRef(idA, 0)
		}

		for _, cull := range []scene.CullMode{scene.CullGPU, scene.CullCPU} {
			stats, err := r.Render(sc, compileTestPlan(r, sc, cull, false), res)
			if err != nil {
				t.Fatalf("Render cull=%v: %v", cull, err)
			}
			if err := r.Present(); err != nil {
				t.Fatalf("Present cull=%v: %v", cull, err)
			}
			if cull == scene.CullGPU && !r.lastUsedGPUCull {
				t.Fatalf("expected GPU compute culling to remain active for non-backdrop KindCustom")
			}
			if stats.CustomDraws != 1 {
				t.Fatalf("cull=%v expected 4 consecutive same-material custom items to batch into 1 draw, got CustomDraws=%d", cull, stats.CustomDraws)
			}
			buf := make([]byte, W*H*4)
			r.Readback(buf)
			if p1 := pxAt(buf, W, 18, 22); p1[0] < 240 || p1[1] > 10 || p1[2] > 10 {
				t.Fatalf("cull=%v custom[0] red mismatch: %v", cull, p1)
			}
			if p2 := pxAt(buf, W, 56, 22); p2[1] < 240 || p2[0] > 10 || p2[2] > 10 {
				t.Fatalf("cull=%v custom[1] green mismatch: %v", cull, p2)
			}
			if p3 := pxAt(buf, W, 90, 22); p3[2] < 240 || p3[0] > 10 || p3[1] > 10 {
				t.Fatalf("cull=%v custom[2] blue mismatch: %v", cull, p3)
			}
			if pFg := pxAt(buf, W, 31, 22); pFg[0] < 240 || pFg[1] < 240 || pFg[2] < 240 {
				t.Fatalf("cull=%v foreground rect painter order broken over custom[0]: %v", cull, pFg)
			}
		}
	})

	t.Run("SplitOnMaterialOrBindingChange", func(t *testing.T) {
		sc := testScene(W, H, 1)
		sc.CustomBindings = []scene.CustomTexBinding{
			{},
			{Tex: [4]uint16{gpu.TextureID(extH), 0, 0, 0}},
		}
		sc.Items = []scene.Item{
			{Geom: [4]float32{10, 10, 20, 20}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{36, 10, 20, 20}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{62, 10, 20, 20}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
		}
		addTestBounds(sc)
		sc.Bounds[0].PSOBucket = scene.PackCustomRef(idA, 0)
		sc.Bounds[1].PSOBucket = scene.PackCustomRef(idA, 1) // different binding -> split
		sc.Bounds[2].PSOBucket = scene.PackCustomRef(idB, 0) // different material -> split

		for _, cull := range []scene.CullMode{scene.CullGPU, scene.CullCPU} {
			stats, err := r.Render(sc, compileTestPlan(r, sc, cull, false), res)
			if err != nil {
				t.Fatalf("Render cull=%v: %v", cull, err)
			}
			_ = r.Present()
			if stats.CustomDraws != 3 {
				t.Fatalf("cull=%v expected 3 custom draws across material/binding changes, got %d", cull, stats.CustomDraws)
			}
		}
	})

	t.Run("BackdropCustomNeverBatchesAndReadsOwnBackdrop", func(t *testing.T) {
		sc := testScene(W, H, 1)
		sc.ClearColor = [4]float32{0, 0, 0, 1}
		sc.Items = []scene.Item{
			// Left half red, right half green
			{Geom: [4]float32{0, 0, 80, H}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			{Geom: [4]float32{80, 0, 80, H}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
			// Two consecutive backdrop-inverting custom items over red and green respectively
			{Geom: [4]float32{20, 20, 40, 40}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
			{Geom: [4]float32{100, 20, 40, 40}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
		}
		sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: uint32(len(sc.Items)), LayerOpIdx: -1}}
		addTestBounds(sc)
		sc.Bounds[2].PSOBucket = scene.PackCustomRef(idBack, 0)
		sc.Bounds[3].PSOBucket = scene.PackCustomRef(idBack, 0)

		for _, cull := range []scene.CullMode{scene.CullGPU, scene.CullCPU} {
			stats, err := r.Render(sc, compileTestPlan(r, sc, cull, false), res)
			if err != nil {
				t.Fatalf("Render cull=%v: %v", cull, err)
			}
			_ = r.Present()
			if stats.CustomDraws != 2 {
				t.Fatalf("cull=%v expected 2 isolated backdrop custom draws, got %d", cull, stats.CustomDraws)
			}
			buf := make([]byte, W*H*4)
			r.Readback(buf)
			// Over red (1,0,0) -> inverted to cyan (0,1,1)
			if pL := pxAt(buf, W, 40, 40); pL[0] > 20 || pL[1] < 235 || pL[2] < 235 {
				t.Fatalf("cull=%v left backdrop custom mismatch (want cyan): %v", cull, pL)
			}
			// Over green (0,1,0) -> inverted to magenta (1,0,1)
			if pR := pxAt(buf, W, 120, 40); pR[0] < 235 || pR[1] > 20 || pR[2] < 235 {
				t.Fatalf("cull=%v right backdrop custom mismatch (want magenta): %v", cull, pR)
			}
		}
	})
}
