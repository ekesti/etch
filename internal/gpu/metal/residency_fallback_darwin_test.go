//go:build darwin

package metal

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

// TestMetalResidencySetUnavailableFallback exercises the full Metal renderer
// when MTLResidencySet creation fails at runtime — simulating Apple Paravirtual
// GPU on macOS VMs (where MTLResidencySetDescriptor and the selector exist but
// newResidencySetWithDescriptor:error: returns nil) as well as defense-in-depth
// when dev.hasResidencySet is true yet a renderer's residency set is nil.
//
// In both modes, bindless argument-buffer textures (MaskAtlas, ColorAtlas,
// atlas pages > 8, ImageCache, external NV12, dynamic backdrop blur textures)
// and buffers MUST be made resident via per-encoder useResource calls cleanly
// under MTL_DEBUG_LAYER=1 and MTL_SHADER_VALIDATION=1.
func TestMetalResidencySetUnavailableFallback(t *testing.T) {
	cases := []struct {
		name            string
		disableAtDevice bool
		failAtRenderer  bool
	}{
		{name: "DeviceProbeFails", disableAtDevice: true},
		{name: "RendererCreationFailsWithDeviceFlagTrue", failAtRenderer: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forceDisableResidencySet.Store(tc.disableAtDevice)
			forceFailRendererResidencySet.Store(false)
			defer func() {
				forceDisableResidencySet.Store(false)
				forceFailRendererResidencySet.Store(false)
			}()

			dev, err := NewDevice()
			if err != nil {
				t.Fatalf("NewDevice: %v", err)
			}
			defer dev.Close()

			if tc.disableAtDevice && dev.hasResidencySet {
				t.Fatal("expected dev.hasResidencySet=false when probe creation fails")
			}
			if tc.failAtRenderer {
				forceFailRendererResidencySet.Store(true)
			}

			const W, H = 256, 128
			r, err := newOffscreenMode(dev, W, H, 1, false)
			if err != nil {
				t.Fatalf("newOffscreenMode: %v", err)
			}
			defer r.Destroy()

			if r.resSet.active() {
				t.Fatal("expected r.resSet.active()=false in fallback mode")
			}
			if r.Caps().HasResidencySet {
				t.Fatal("expected r.Caps().HasResidencySet=false in fallback mode")
			}

			// Mask + Color atlases spanning 13 pages (page 0 and page 12 > 8).
			maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 32, MaxPageSize: 32})
			colorAtlas := atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 32, MaxPageSize: 32})

			var mSlot0, cSlot0, mSlot12, cSlot12 atlas.Slot
			for i := range 13 {
				ms, ok := maskAtlas.Alloc(30, 30, 1)
				if !ok {
					t.Fatalf("maskAtlas.Alloc[%d] failed", i)
				}
				cs, ok := colorAtlas.Alloc(30, 30, 1)
				if !ok {
					t.Fatalf("colorAtlas.Alloc[%d] failed", i)
				}
				if i == 0 {
					mSlot0, cSlot0 = ms, cs
				}
				mSlot12, cSlot12 = ms, cs
			}
			if mSlot12.Page < 10 || cSlot12.Page < 10 {
				t.Fatalf("expected page >= 10, got mask=%d color=%d", mSlot12.Page, cSlot12.Page)
			}
			mPix := make([]byte, 30*30)
			for i := range mPix {
				mPix[i] = 255
			}
			maskAtlas.Put(mSlot0, mPix, 30)
			maskAtlas.Put(mSlot12, mPix, 30)

			cPix0 := make([]byte, 30*30*4)
			cPix12 := make([]byte, 30*30*4)
			for i := 0; i < len(cPix0); i += 4 {
				cPix0[i], cPix0[i+1], cPix0[i+2], cPix0[i+3] = 250, 200, 10, 255
				cPix12[i], cPix12[i+1], cPix12[i+2], cPix12[i+3] = 20, 230, 180, 255
			}
			colorAtlas.Put(cSlot0, cPix0, 30*4)
			colorAtlas.Put(cSlot12, cPix12, 30*4)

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
			defer mats.Close()
			matH, ok := mats.Register(gpu.MaterialDesc{
				Name: "tint_backdrop", EntryPoint: "_etch_custom_fs", ReadsBackdrop: true,
				MSLSource: `#include <metal_stdlib>
using namespace metal;
struct _CustomIn { float2 uv [[user(loc0)]]; };
fragment float4 _etch_custom_fs(_CustomIn in [[stage_in]],
    texture2d<float> t0 [[texture(0)]], sampler s0 [[sampler(0)]]) {
    float4 b = t0.sample(s0, in.uv);
    return float4(b.b, b.g, b.r, 1.0);
}`,
			})
			if !ok {
				t.Fatal("Register material failed")
			}

			sc := testScene(W, H, 1)
			sc.ClearColor = [4]float32{0, 0, 0, 1}
			sc.GlyphMetrics = []scene.GlyphMetric{
				{U0: float32(mSlot0.X) / 32, V0: float32(mSlot0.Y) / 32, DU: 30.0 / 32, DV: 30.0 / 32, W: 24, H: 24, Page: uint32(mSlot0.Page), AtlasKind: 0},
				{U0: float32(cSlot0.X) / 32, V0: float32(cSlot0.Y) / 32, DU: 30.0 / 32, DV: 30.0 / 32, W: 24, H: 24, Page: uint32(cSlot0.Page), AtlasKind: 2},
				{U0: float32(mSlot12.X) / 32, V0: float32(mSlot12.Y) / 32, DU: 30.0 / 32, DV: 30.0 / 32, W: 24, H: 24, Page: uint32(mSlot12.Page), AtlasKind: 0},
				{U0: float32(cSlot12.X) / 32, V0: float32(cSlot12.Y) / 32, DU: 30.0 / 32, DV: 30.0 / 32, W: 24, H: 24, Page: uint32(cSlot12.Page), AtlasKind: 2},
			}
			sc.Glyphs = []scene.GlyphInst{
				{DXQ4: 0, DYQ4: 0, MetricIdx: 0, Flags: 0},
				{DXQ4: 32 * 16, DYQ4: 0, MetricIdx: 1, Flags: uint16(scene.FlagColorEmoji)},
				{DXQ4: 64 * 16, DYQ4: 0, MetricIdx: 2, Flags: 0},
				{DXQ4: 96 * 16, DYQ4: 0, MetricIdx: 3, Flags: uint16(scene.FlagColorEmoji)},
			}
			// Add >=16 KiB brushes so volatile buffer fallback under Hidden->Active is also covered.
			for range 320 {
				sc.Brushes = append(sc.Brushes, scene.BrushGPU{Kind: scene.BrushSolid, Color0: [4]float32{1, 0, 0, 1}})
			}
			sc.Items = []scene.Item{
				// 0: GlyphRun covering mask page 0, color page 0, mask page 12, color page 12.
				{Geom: [4]float32{8, 8, 128, 28}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{math.Float32frombits(0), 4, 1, 0}, Kind: scene.PackItemKind(scene.KindGlyphRun, 0, 0), ClipIdx: scene.ClipNone},
				// 1: ImageCache image.
				{Geom: [4]float32{144, 8, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, 1, 0), ClipIdx: scene.ClipNone},
				// 2: External NV12 texture.
				{Geom: [4]float32{176, 8, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(nv12ID)), 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex)},
				// 3: Blue base rect for backdrop blur + custom backdrop capture.
				{Geom: [4]float32{8, 48, 96, 48}, Color0: [4]float32{0, 0.2, 0.9, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
				// 4: Backdrop blur over left half of blue rect.
				{Geom: [4]float32{12, 52, 40, 40}, Color0: [4]float32{0, 0, 0, 0}, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
				// 5: Custom shader swapping R/B of right half of blue rect -> orange-red.
				{Geom: [4]float32{60, 52, 40, 40}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone},
				// 6: Opacity scratch layer (imr=true exercises drawScratchPop).
				{Geom: [4]float32{120, 48, 48, 48}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			}
			sc.LayerOps = []scene.LayerOp{
				{Kind: scene.LayerOpBackdrop, SpanIdx: 1, BlurRadius: 4, Bounds: geom.RectF{X: 12, Y: 52, W: 40, H: 40}},
				{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.5, Bounds: geom.RectF{X: 120, Y: 48, W: 48, H: 48}},
				{Kind: scene.LayerOpPop, SpanIdx: 3, Opacity: 0.5, Bounds: geom.RectF{X: 120, Y: 48, W: 48, H: 48}},
			}
			sc.Spans = []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 4, LayerOpIdx: -1},
				{FirstItem: 4, ItemCount: 2, LayerOpIdx: -1},
				{FirstItem: 6, ItemCount: 1, LayerOpIdx: 1},
			}
			addTestBounds(sc)
			sc.Bounds[5].PSOBucket = scene.PackCustomRef(gpu.MaterialID(matH), 0)
			res := gpu.Resources{MaskAtlas: maskAtlas, ColorAtlas: colorAtlas, Images: imgs, Textures: texReg, Materials: mats}

			checkRich := func(stage string, cull scene.CullMode, checkCustom bool) {
				t.Helper()
				if _, err := r.Render(sc, compileTestPlan(r, sc, cull, true), res); err != nil {
					t.Fatalf("%s cull=%v Render: %v", stage, cull, err)
				}
				if err := r.Present(); err != nil {
					t.Fatalf("%s cull=%v Present: %v", stage, cull, err)
				}
				buf := make([]byte, W*H*4)
				if _, _, _, ok := r.Readback(buf); !ok {
					t.Fatalf("%s cull=%v Readback failed", stage, cull)
				}
				if p := pxAt(buf, W, 20, 20); p[0] < 230 || p[1] < 230 || p[2] < 230 {
					t.Fatalf("%s cull=%v mask page 0 wrong: %v", stage, cull, p)
				}
				if p := pxAt(buf, W, 52, 20); p[0] < 220 || p[1] < 180 || p[2] > 30 {
					t.Fatalf("%s cull=%v color page 0 wrong: %v", stage, cull, p)
				}
				if p := pxAt(buf, W, 84, 20); p[0] < 230 || p[1] < 230 || p[2] < 230 {
					t.Fatalf("%s cull=%v mask page %d wrong: %v", stage, cull, mSlot12.Page, p)
				}
				if p := pxAt(buf, W, 116, 20); p[1] < 210 || p[2] < 160 || p[0] > 40 {
					t.Fatalf("%s cull=%v color page %d wrong: %v", stage, cull, cSlot12.Page, p)
				}
				if p := pxAt(buf, W, 156, 20); p[1] < 190 || p[2] < 170 {
					t.Fatalf("%s cull=%v ImageCache pixel wrong: %v", stage, cull, p)
				}
				if p := pxAt(buf, W, 188, 20); p[0] < 220 || p[1] < 220 || p[2] < 220 {
					t.Fatalf("%s cull=%v NV12 pixel wrong: %v", stage, cull, p)
				}
				if p := pxAt(buf, W, 32, 72); p[2] < 180 || p[0] > 20 {
					t.Fatalf("%s cull=%v backdrop blur pixel wrong: %v", stage, cull, p)
				}
				if checkCustom {
					if p := pxAt(buf, W, 80, 72); p[0] < 200 || p[2] > 20 {
						t.Fatalf("%s cull=%v custom backdrop shader pixel wrong: %v", stage, cull, p)
					}
				}
				if p := pxAt(buf, W, 144, 72); p[1] < 110 || p[1] > 145 || p[0] > 10 {
					t.Fatalf("%s cull=%v scratch opacity layer pixel wrong: %v", stage, cull, p)
				}
			}

			for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
				checkRich("initial", cull, cull == scene.CullCPU)
			}

			// Verify Hidden -> OS purge -> Tier1A AND LowMemory -> OS purge -> direct Render
			// recover cleanly without MTLResidencySet.
			r.SetResidency(gpu.ResidencyHidden)
			if tex := r.store.atlasTexture(scene.AtlasMask, uint16(mSlot0.Page)); tex != 0 {
				msg1(tex, selSetPurgeableState, uintptr(mtlPurgeableStateEmpty))
			}
			r.SetResidency(gpu.ResidencyTier1A)
			checkRich("after Hidden->OS purge->Tier1A", scene.CullCPU, true)

			r.SetResidency(gpu.ResidencyLowMemory)
			if tex := r.store.atlasTexture(scene.AtlasMask, uint16(mSlot0.Page)); tex != 0 {
				msg1(tex, selSetPurgeableState, uintptr(mtlPurgeableStateEmpty))
			}
			checkRich("after LowMemory->OS purge->direct Render", scene.CullGPU, false)

			// Verify sparse wake with volatile unused brushes/texSlotMap never passes
			// volatile buffers to useResource (validated by MTL_DEBUG_LAYER=1).
			sparse := testScene(W, H, 1)
			sparse.ClearColor = [4]float32{0, 0, 0, 1}
			sparse.Items = []scene.Item{{
				Geom: [4]float32{8, 8, 48, 48}, Color0: [4]float32{0, 0, 1, 1},
				Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
			}}
			addTestBounds(sparse)
			r.SetResidency(gpu.ResidencyHidden)
			r.SetResidency(gpu.ResidencyActive)
			for _, cull := range []scene.CullMode{scene.CullGPU, scene.CullCPU} {
				if _, err := r.Render(sparse, compileTestPlan(r, sparse, cull, false), gpu.Resources{}); err != nil {
					t.Fatalf("sparse cull=%v Render: %v", cull, err)
				}
				if err := r.Present(); err != nil {
					t.Fatalf("sparse cull=%v Present: %v", cull, err)
				}
				buf := make([]byte, W*H*4)
				if _, _, _, ok := r.Readback(buf); !ok {
					t.Fatalf("sparse cull=%v Readback failed", cull)
				}
				if p := pxAt(buf, W, 32, 32); p[2] < 245 || p[0] > 5 || p[1] > 5 {
					t.Fatalf("sparse cull=%v pixel(32,32)=%v, want blue", cull, p)
				}
			}
		})
	}
}
