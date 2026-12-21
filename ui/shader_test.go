package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	pubgpu "ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/menu"
)

func TestShaderCustomBindingsAndCtxResources(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	var (
		mat gpu.MaterialHandle
		tex gpu.TextureHandle
	)

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		if !mat.Valid() {
			var err error
			mat, err = c.Resources().RegisterMaterial(gpu.MaterialDesc{
				Name:            "test-tex0-u1",
				ExpectsTextures: 1,
				BlendMode:       gpu.MaterialBlendPremul,
				SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
					s := in.SampleTex0(0.5, 0.5)
					return [4]float32{
						s[0] * in.U0[0],
						in.U1[1],
						in.U2[2],
						1,
					}
				},
			})
			if err != nil {
				t.Fatalf("failed to register custom material: %v", err)
			}
		}
		if !tex.Valid() {
			// 1x1 bright red RGBA8 premul texture.
			var err error
			tex, err = c.Resources().RegisterTexture(gpu.ExternalTextureDesc{
				Kind:      gpu.ExternalHandleSoftwareBuffer,
				Width:     1,
				Height:    1,
				Format:    gpu.TexFormatRGBA8Premul,
				CPUPixels: []byte{255, 0, 0, 255},
				CPUStride: 4,
			})
			if err != nil {
				t.Fatalf("failed to register custom texture: %v", err)
			}
		}
		Box(c).Size(Px(128), Px(128)).Bg(RGBA(0, 0, 0, 1)).Body(func() {
			Shader(c, mat, ShaderOpts{
				Width:  64,
				Height: 64,
				Uniforms: [3][4]float32{
					{0.5, 0, 0, 0},
					{0, 0.75, 0, 0},
					{0, 0, 0.25, 0},
				},
				Tex0: tex,
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.rebuildFrame()
	if !mat.Valid() || !tex.Valid() {
		t.Fatalf("expected valid material and texture handles, got mat=%+v tex=%+v", mat, tex)
	}
	if rendered, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); !rendered || err != nil {
		t.Fatalf("StepFrame: rendered=%v err=%v", rendered, err)
	}
	ws := v.surf.WorkScene()
	if len(ws.CustomBindings) < 2 || ws.CustomBindings[1].Tex[0] != gpu.TextureID(tex) {
		t.Fatalf("expected propagated CustomBindings[1].Tex[0]=%d, got %+v", gpu.TextureID(tex), ws.CustomBindings)
	}

	var pixBuf []byte
	w, h, rgba := gpu.ReadbackPixels(sr, 128, 128, &pixBuf)
	if w != 128 || h != 128 || len(rgba) < 128*128*4 {
		t.Fatalf("ReadbackPixels failed: %dx%d len=%d", w, h, len(rgba))
	}
	// Sample pixel (32, 32) inside the 64x64 shader box.
	off := (32*128 + 32) * 4
	r, g, b, a := rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]
	if r < 115 || r > 140 || g < 180 || g > 205 || b < 55 || b > 75 || a != 255 {
		t.Fatalf("unexpected custom shader pixel at (32,32): rgba=(%d,%d,%d,%d)", r, g, b, a)
	}

	// Verify headless/disconnected PopupMenu safely returns false without panic.
	var c *Ctx
	_ = c.PopupMenu(menu.NewMenu(nil), 10, 10)
	var s *rt.Surface
	if s.Resources().Images != nil {
		t.Fatalf("nil Surface must return zero Resources")
	}
}

func testAssetFragRed(in pubgpu.CustomFragInput) [4]float32 {
	return [4]float32{in.U0[0], 0, 0, 1}
}

func testAssetFragGreen(in pubgpu.CustomFragInput) [4]float32 {
	return [4]float32{0, in.U0[1], 0, 1}
}

func TestShaderAssetAutoRegistrationAndDetach(t *testing.T) {
	sr := software.NewRenderer(128, 64, 1)
	defer sr.Destroy()

	baseAsset := pubgpu.NewCompiledShader("test_asset", 0x1122334455667788, pubgpu.MaterialBlendPremul, 0, false, pubgpu.CompiledPayload{})
	redAsset := baseAsset.WithSoftware(testAssetFragRed)
	greenAsset := baseAsset.WithSoftware(testAssetFragGreen)

	var (
		used1, used2, usedGreen pubgpu.MaterialHandle
		zeroAsset               pubgpu.ShaderAsset
	)

	v := newHeadlessView(sr, 128, 64, 1, func(c *Ctx) {
		// Repeated UseShader with inline WithSoftware(pkgFunc) must hit cache.
		used1 = c.Resources().UseShader(baseAsset.WithSoftware(testAssetFragRed))
		used2 = c.Resources().UseShader(redAsset)
		usedGreen = c.Resources().UseShader(greenAsset)

		// Zero / nil shader sources safely no-op.
		if h := c.Resources().UseShader(zeroAsset); h.Valid() {
			t.Fatalf("expected invalid handle for zero ShaderAsset, got %+v", h)
		}
		_ = Shader(c, zeroAsset, ShaderOpts{Width: 10, Height: 10})
		_ = Shader(c, nil, ShaderOpts{Width: 10, Height: 10})

		Row(c).Size(Px(128), Px(64)).Bg(RGBA(0, 0, 0, 1)).Body(func() {
			// 1. Direct ui.Shader with ShaderAsset (left 40px: red = 0.5).
			Shader(c, redAsset, ShaderOpts{
				Width:    40,
				Height:   64,
				Uniforms: [3][4]float32{{0.5, 0, 0, 0}},
			})
			// 2. Direct ui.MaterialShader with ShaderAsset (middle 40px: green = 0.75).
			Box(c).Size(Px(40), Px(64)).Material(MaterialShader(greenAsset, ShaderOpts{Uniforms: [3][4]float32{{0, 0.75, 0, 0}}}))
			// 3. Direct Canvas.DrawShader with ShaderAsset (right 48px: red = 1.0).
			Box(c).Size(Px(48), Px(64)).Draw(func(cv *Canvas, rect geom.RectF) {
				cv.DrawShader(rect, zeroAsset)
				cv.DrawShader(rect, nil)
				cv.DrawShader(rect, redAsset, ShaderOpts{
					Uniforms: [3][4]float32{{1.0, 0, 0, 0}},
				})
			})
		})
	}, RootOpts{DisableTasks: true})

	v.rebuildFrame()
	if !used1.Valid() || used1 != used2 {
		t.Fatalf("expected UseShader cache hit: used1=%+v used2=%+v", used1, used2)
	}
	if !usedGreen.Valid() || usedGreen == used1 {
		t.Fatalf("expected distinct MaterialHandle for distinct software fallback: red=%+v green=%+v", used1, usedGreen)
	}
	if got := v.surf.Resources().Materials.Len(); got != 2 {
		t.Fatalf("Materials.Len() = %d, want 2 (redAsset + greenAsset)", got)
	}

	if rendered, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); !rendered || err != nil {
		t.Fatalf("StepFrame: rendered=%v err=%v", rendered, err)
	}

	// Rebuild a second frame to ensure zero duplicate registrations.
	v.markScopeDirtyFlag(1)
	v.markBuildDirty()
	v.rebuildFrame()
	if got := v.surf.Resources().Materials.Len(); got != 2 {
		t.Fatalf("Materials.Len() after second frame = %d, want 2", got)
	}

	var pixBuf []byte
	w, h, rgba := gpu.ReadbackPixels(sr, 128, 64, &pixBuf)
	if w != 128 || h != 64 || len(rgba) < 128*64*4 {
		t.Fatalf("ReadbackPixels failed: %dx%d len=%d", w, h, len(rgba))
	}
	pxAt := func(x, y int) (byte, byte, byte, byte) {
		off := (y*128 + x) * 4
		return rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]
	}

	// Left region (x=20, y=32): ui.Shader(redAsset, U0.x=0.5) -> R~128, G=0, B=0, A=255
	if r, g, b, a := pxAt(20, 32); r < 120 || r > 136 || g != 0 || b != 0 || a != 255 {
		t.Fatalf("ui.Shader pixel (20,32) = (%d,%d,%d,%d), want (~128,0,0,255)", r, g, b, a)
	}
	// Middle region (x=60, y=32): MaterialShader(greenAsset, U0.y=0.75) -> R=0, G~191, B=0, A=255
	if r, g, b, a := pxAt(60, 32); r != 0 || g < 185 || g > 198 || b != 0 || a != 255 {
		t.Fatalf("MaterialShader pixel (60,32) = (%d,%d,%d,%d), want (0,~191,0,255)", r, g, b, a)
	}
	// Right region (x=100, y=32): Canvas.DrawShader(redAsset, U0.x=1.0) -> R=255, G=0, B=0, A=255
	if r, g, b, a := pxAt(100, 32); r != 255 || g != 0 || b != 0 || a != 255 {
		t.Fatalf("Canvas.DrawShader pixel (100,32) = (%d,%d,%d,%d), want (255,0,0,255)", r, g, b, a)
	}

	// Detach must delete all auto-registered materials and block subsequent registrations.
	mats := v.surf.Resources().Materials
	v.Detach()
	if got := mats.Len(); got != 0 {
		t.Fatalf("Materials.Len() after Detach = %d, want 0", got)
	}
	if h := v.UseShader(redAsset); h.Valid() {
		t.Fatalf("expected invalid handle from UseShader after Detach, got %+v", h)
	}
	if got := mats.Len(); got != 0 {
		t.Fatalf("Materials.Len() after post-Detach UseShader = %d, want 0", got)
	}
}
