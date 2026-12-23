package software

import (
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func buildStripedProgressiveBackdropScene(w, h int, layerRect geom.RectF, blurRadius float32, progDir [2]float32, startFrac float32, withLayerOp bool) *scene.GPUScene {
	sc := makeTestScene(w, h, 1)
	// High-contrast alternating 4px vertical white/black stripes across the full canvas.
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
		{FirstItem: 0, ItemCount: bgCount},
		{FirstItem: bgCount, ItemCount: 1},
	}
	if withLayerOp {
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
	}
	return sc
}

// stripeContrastAtRow measures |whiteStripeCenter - blackStripeCenter| on a scanline inside x=[16..112].
func stripeContrastAtRow(pix []byte, w, y int) int {
	// Stripe 0..4 is white (x=2), stripe 4..8 is black (x=6); sample away from horizontal edges at x=50 (white: 48..52) and x=54 (black: 52..56).
	pw := rgbaAt(pix, w, 50, y)
	pb := rgbaAt(pix, w, 54, y)
	d := int(pw[0]) - int(pb[0])
	if d < 0 {
		return -d
	}
	return d
}

func TestSoftwareProgressiveBackdropBlurDirectionsAndStartFrac(t *testing.T) {
	t.Parallel()
	const W, H = 128, 160
	// Offset layer bounds so CopyROI (padded by 16) != LayerBounds.
	layerRect := geom.RectF{X: 16, Y: 24, W: 96, H: 100}

	t.Run("TopHeaderDirYMinus1", func(t *testing.T) {
		t.Parallel()
		r := NewRenderer(W, H, 1)
		sc := buildStripedProgressiveBackdropScene(W, H, layerRect, 12, [2]float32{0, -1}, 0, true)
		if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
			t.Fatal(err)
		}
		topC := stripeContrastAtRow(r.Pixels(), W, 26)  // v ≈ 0.02 -> t ≈ 0.98 -> full blur
		midC := stripeContrastAtRow(r.Pixels(), W, 74)  // v ≈ 0.50 -> t ≈ 0.50 -> medium blur
		botC := stripeContrastAtRow(r.Pixels(), W, 121) // v ≈ 0.97 -> t ≈ 0.03 -> sharp unblurred
		if topC > 40 {
			t.Fatalf("expected strong blur near top (DirY=-1), got contrast=%d", topC)
		}
		if botC < 245 {
			t.Fatalf("expected sharp unblurred stripes near bottom (DirY=-1), got contrast=%d", botC)
		}
		if !(topC < midC && midC < botC) {
			t.Fatalf("expected strictly increasing sharpness top->mid->bottom, got top=%d mid=%d bot=%d", topC, midC, botC)
		}
	})

	t.Run("BottomFooterDirYPlus1", func(t *testing.T) {
		t.Parallel()
		r := NewRenderer(W, H, 1)
		sc := buildStripedProgressiveBackdropScene(W, H, layerRect, 12, [2]float32{0, 1}, 0, true)
		if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
			t.Fatal(err)
		}
		topC := stripeContrastAtRow(r.Pixels(), W, 26)  // v ≈ 0.02 -> t ≈ 0.02 -> sharp unblurred
		midC := stripeContrastAtRow(r.Pixels(), W, 74)  // v ≈ 0.50 -> t ≈ 0.50 -> medium blur
		botC := stripeContrastAtRow(r.Pixels(), W, 121) // v ≈ 0.97 -> t ≈ 0.97 -> full blur
		if topC < 245 {
			t.Fatalf("expected sharp unblurred stripes near top (DirY=+1), got contrast=%d", topC)
		}
		if botC > 40 {
			t.Fatalf("expected strong blur near bottom (DirY=+1), got contrast=%d", botC)
		}
		if !(botC < midC && midC < topC) {
			t.Fatalf("expected strictly increasing sharpness bottom->mid->top, got bot=%d mid=%d top=%d", botC, midC, topC)
		}
	})

	t.Run("StartFracHalf", func(t *testing.T) {
		t.Parallel()
		r := NewRenderer(W, H, 1)
		sc := buildStripedProgressiveBackdropScene(W, H, layerRect, 12, [2]float32{0, -1}, 0.5, true)
		if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
			t.Fatal(err)
		}
		topC := stripeContrastAtRow(r.Pixels(), W, 26)  // v ≈ 0.02 -> t ≈ 0.98 -> progFrac ≈ 0.96 -> full blur
		midC := stripeContrastAtRow(r.Pixels(), W, 78)  // v ≈ 0.54 -> t ≈ 0.46 <= 0.5 -> progFrac = 0 -> sharp!
		botC := stripeContrastAtRow(r.Pixels(), W, 121) // v ≈ 0.97 -> t ≈ 0.03 <= 0.5 -> progFrac = 0 -> sharp!
		if topC > 40 {
			t.Fatalf("expected strong blur near top with StartFrac=0.5, got contrast=%d", topC)
		}
		if midC != 255 || botC != 255 {
			t.Fatalf("expected completely unblurred contrast=255 for t<=StartFrac, got mid=%d bot=%d", midC, botC)
		}
	})

	t.Run("FallbackWithoutLayerOp", func(t *testing.T) {
		t.Parallel()
		r := NewRenderer(W, H, 1)
		sc := buildStripedProgressiveBackdropScene(W, H, layerRect, 12, [2]float32{0, -1}, 0, false)
		if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
			t.Fatal(err)
		}
		topC := stripeContrastAtRow(r.Pixels(), W, 26)
		botC := stripeContrastAtRow(r.Pixels(), W, 121)
		if topC > 40 || botC < 245 {
			t.Fatalf("fallback progressive backdrop blur mismatch: topC=%d botC=%d", topC, botC)
		}
	})
}

func TestSoftwareRenderAdvancesTexturesAndMaterials(t *testing.T) {
	t.Parallel()
	r := NewRenderer(32, 32, 1)
	defer r.Destroy()

	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()
	matReg := gpu.NewMaterialRegistry()
	defer matReg.Close()

	var texRel, fencedTexRel, matRel atomic.Int32
	pix := make([]byte, 4*4*4)
	hTex, ok := texReg.Register(gpu.ExternalTextureDesc{
		Kind:      gpu.ExternalHandleSoftwareBuffer,
		Width:     4,
		Height:    4,
		Format:    gpu.TexFormatRGBA8Premul,
		CPUPixels: pix,
		OnRelease: func() { texRel.Add(1) },
	})
	if !ok {
		t.Fatal("TextureRegistry.Register failed")
	}
	if _, ok := texReg.Update(hTex, gpu.ExternalTextureDesc{
		Kind:      gpu.ExternalHandleSoftwareBuffer,
		Width:     4,
		Height:    4,
		Format:    gpu.TexFormatRGBA8Premul,
		CPUPixels: pix,
		OnRelease: func() { fencedTexRel.Add(1) },
	}); !ok {
		t.Fatal("TextureRegistry.Update failed")
	}
	texReg.RetireOnFence(gpu.TextureID(hTex), 2)
	texReg.Delete(gpu.TextureID(hTex))

	hMat, ok := matReg.Register(gpu.MaterialDesc{
		Name:         "test_mat",
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 { return in.Color },
		OnRelease:    func() { matRel.Add(1) },
	})
	if !ok {
		t.Fatal("MaterialRegistry.Register failed")
	}
	if !matReg.DeleteHandle(hMat) {
		t.Fatal("MaterialRegistry.DeleteHandle failed")
	}

	sc := makeTestScene(32, 32, 1)
	res := gpu.Resources{Textures: texReg, Materials: matReg}
	for range 3 {
		if _, err := r.Render(sc, nil, res); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
	}
	if texRel.Load() != 1 {
		t.Fatalf("expected retired texture OnRelease=1 after 3 software frames, got %d", texRel.Load())
	}
	if fencedTexRel.Load() != 1 {
		t.Fatalf("expected fence-retired texture OnRelease=1 after software CompleteFence, got %d", fencedTexRel.Load())
	}
	if matRel.Load() != 1 {
		t.Fatalf("expected retired material OnRelease=1 after 3 software frames, got %d", matRel.Load())
	}
}

func TestSoftwareCustomBackdropTransformedUVs(t *testing.T) {
	t.Parallel()
	const W, H = 128, 64
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	matReg := gpu.NewMaterialRegistry()
	defer matReg.Close()
	matH, ok := matReg.Register(gpu.MaterialDesc{
		Name:          "sample_backdrop",
		ReadsBackdrop: true,
		BlendMode:     gpu.MaterialBlendOpaque,
		SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 {
			return in.SampleTex0(in.UV[0], in.UV[1])
		},
	})
	if !ok {
		t.Fatal("MaterialRegistry.Register failed")
	}

	sc := makeTestScene(W, H, 1)
	// Transform 1 translates local (0,0,32,32) to world (80,16,32,32).
	sc.Transforms = append(sc.Transforms, scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 80, 16}, 1, false))
	sc.CustomBindings = []scene.CustomTexBinding{
		{},
		{Flags: scene.CustomBindBackdrop},
	}

	// Background: [0..64) red, [64..80) blue, [80..128) green.
	// Backdrop ROI covers [64..128) x [0..64): left strip is blue, [80..112) is green.
	// If custom backdrop UV mistakenly used untransformed it.Geom (x=0), u0 would be negative
	// and clamp to the blue strip instead of sampling the green region under (80..112)!
	sc.Items = []scene.Item{
		{Geom: [4]float32{0, 0, 64, H}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		{Geom: [4]float32{64, 0, 16, H}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		{Geom: [4]float32{80, 0, 48, H}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		{
			Geom:    [4]float32{0, 0, 32, 32},
			Color0:  [4]float32{1, 1, 1, 1},
			XFFlags: scene.PackXFFlags(1, scene.FlagFilterNearest),
			Kind:    scene.PackItemKind(scene.KindCustom, 0, 0),
			ClipIdx: scene.ClipNone,
		},
	}
	sc.Bounds = []scene.CullBounds{
		{SpanID: 0},
		{SpanID: 0},
		{SpanID: 0},
		{SpanID: 1, PSOBucket: scene.PackCustomRef(gpu.MaterialID(matH), 1)},
	}
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: 3},
		{FirstItem: 3, ItemCount: 1},
	}
	sc.LayerOps = []scene.LayerOp{
		{
			Kind:       scene.LayerOpBackdrop,
			SpanIdx:    1,
			BlurRadius: 0,
			Bounds:     geom.RectF{X: 64, Y: 0, W: 64, H: H},
		},
	}

	if _, err := r.Render(sc, nil, gpu.Resources{Materials: matReg}); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	got := rgbaAt(r.Pixels(), W, 96, 32)
	if got[0] > 10 || got[1] < 240 || got[2] > 10 || got[3] < 250 {
		t.Fatalf("transformed custom backdrop sampled wrong pixel at (96,32): got RGBA=%v, want green ~(0,255,0,255)", got)
	}
}

func TestSoftwareEmptyCachedPorterDuffAndExportOnlyContract(t *testing.T) {
	t.Parallel()
	const W, H = 64, 64
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	// 1. Frame 1 populates cached layer (CacheKey=7, CacheGen=1) with bright red.
	sc1 := makeTestScene(W, H, 1)
	sc1.ClearColor = [4]float32{0, 0, 1, 1}
	sc1.Items = []scene.Item{{
		Geom: [4]float32{8, 8, 32, 32}, Color0: [4]float32{1, 0, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
	}}
	sc1.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0}}
	sc1.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, CacheKey: 7, CacheGen: 1, Bounds: geom.RectF{X: 8, Y: 8, W: 32, H: 32}},
		{Kind: scene.LayerOpPop, SpanIdx: 1},
	}
	if _, err := r.Render(sc1, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render(1): %v", err)
	}
	if px := rgbaAt(r.Pixels(), W, 20, 20); px[0] < 245 || px[2] > 10 {
		t.Fatalf("frame 1 cached red missing: %v", px)
	}

	// 2. Frame 2: cache miss (CacheGen=2) with 0 spans -> must NOT ghost red;
	// also run empty BlendSrcIn over [40..56, 8..24] -> must clear dst to (0,0,0,0).
	sc2 := makeTestScene(W, H, 1)
	sc2.ClearColor = [4]float32{0, 0, 1, 1}
	sc2.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, CacheKey: 7, CacheGen: 2, Bounds: geom.RectF{X: 8, Y: 8, W: 32, H: 32}},
		{Kind: scene.LayerOpPop, SpanIdx: 0},
		{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, Blend: scene.BlendSrcIn, Bounds: geom.RectF{X: 40, Y: 8, W: 16, H: 16}},
		{Kind: scene.LayerOpPop, SpanIdx: 0},
	}
	if _, err := r.Render(sc2, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render(2): %v", err)
	}
	if px := rgbaAt(r.Pixels(), W, 20, 20); px[0] > 5 || px[2] < 245 {
		t.Fatalf("empty cached miss ghosted red: %v", px)
	}
	if px := rgbaAt(r.Pixels(), W, 48, 16); px != ([4]byte{0, 0, 0, 0}) {
		t.Fatalf("empty BlendSrcIn did not clear dst: %v", px)
	}

	// 3. Empty ExportOnly (SpanCount==0) must clear export RT to transparent WITHOUT erasing mainFB!
	sc3 := makeTestScene(W, H, 1)
	sc3.ClearColor = [4]float32{0, 1, 0, 1}
	sc3.Items = []scene.Item{{
		Geom: [4]float32{0, 0, 24, 24}, Color0: [4]float32{1, 0, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
	}}
	sc3.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0}}
	sc3.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpExport, SpanIdx: 0, SpanCount: 1, ExportID: 3, ExportOnly: true, Bounds: geom.RectF{X: 0, Y: 0, W: 24, H: 24}},
	}
	if _, err := r.Render(sc3, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render(3): %v", err)
	}
	sc4 := makeTestScene(W, H, 1)
	sc4.ClearColor = [4]float32{0, 1, 0, 1}
	sc4.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpExport, SpanIdx: 0, SpanCount: 0, ExportID: 3, ExportOnly: true, Bounds: geom.RectF{X: 0, Y: 0, W: 24, H: 24}},
	}
	if _, err := r.Render(sc4, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render(4): %v", err)
	}
	if px := rgbaAt(r.Pixels(), W, 12, 12); px[0] > 5 || px[1] < 245 || px[2] > 5 || px[3] != 255 {
		t.Fatalf("empty ExportOnly erased or corrupted mainFB: got %v, want green", px)
	}
	exp := make([]byte, 24*24*4)
	if _, _, _, ok := r.ReadbackExportPass(3, exp); !ok {
		t.Fatal("ReadbackExportPass(3) failed")
	}
	if px := rgbaAt(exp, 24, 12, 12); px != ([4]byte{0, 0, 0, 0}) {
		t.Fatalf("empty ExportOnly export RT not cleared to transparent: got %v", px)
	}
}
