package software

import (
	"math"
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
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

// Verifies SW-01: Pass B never writes depth so overlapping glyphs in a KindGlyphRun composite cleanly.
func TestSoftwarePassBOverlappingGlyphsNotDiscarded(t *testing.T) {
	t.Parallel()
	const W, H = 48, 48
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 32, MaxPageSize: 32, MaxPages: 1})
	slot, ok := maskAtlas.Alloc(8, 8, 1)
	if !ok {
		t.Fatal("maskAtlas.Alloc failed")
	}
	gPix := make([]byte, 8*8)
	for i := range gPix {
		gPix[i] = 128 // 50% coverage so two overlapping glyphs composite to ~75% (~192)
	}
	maskAtlas.Put(slot, gPix, 8)

	sc := makeTestScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 0}
	sc.GlyphMetrics = []scene.GlyphMetric{{
		U0: float32(slot.X) / 32, V0: float32(slot.Y) / 32,
		DU: 8.0 / 32, DV: 8.0 / 32, W: 8, H: 8, Page: uint32(slot.Page),
	}}
	// Two overlapping glyphs in the same KindGlyphRun sharing identical zB:
	// glyph 0 at x=8..16, glyph 1 at x=12..20 -> overlap at x=12..16!
	sc.Glyphs = []scene.GlyphInst{
		{DXQ4: 0, DYQ4: 0, MetricIdx: 0},
		{DXQ4: 4 * 16, DYQ4: 0, MetricIdx: 0},
	}
	sc.Items = []scene.Item{{
		Geom:    [4]float32{8, 8, 12, 8},
		Color0:  [4]float32{1, 1, 1, 1},
		Param:   [4]float32{0, 2, 1, 0},
		Kind:    scene.PackItemKind(scene.KindGlyphRun, 0, 0),
		ClipIdx: scene.ClipNone,
	}}
	sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true}}

	if _, err := r.Render(sc, nil, gpu.Resources{MaskAtlas: maskAtlas}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	single := rgbaAt(r.Pixels(), W, 10, 12)
	overlap := rgbaAt(r.Pixels(), W, 14, 12)
	if single[3] < 115 || single[3] > 140 {
		t.Fatalf("single glyph pixel = %v, want ~128 alpha", single)
	}
	if overlap[3] < 180 || overlap[3] > 205 {
		t.Fatalf("overlapping glyph pixel = %v, want ~192 alpha (SW-01 Pass B depth discard regression)", overlap)
	}
}

func TestSoftwareSkipsCulledGlyphRunBounds(t *testing.T) {
	t.Parallel()
	const W, H = 64, 32
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 32, MaxPageSize: 32, MaxPages: 1})
	slot, ok := maskAtlas.Alloc(8, 8, 1)
	if !ok {
		t.Fatal("maskAtlas.Alloc failed")
	}
	gPix := make([]byte, 8*8)
	for i := range gPix {
		gPix[i] = 255
	}
	maskAtlas.Put(slot, gPix, 8)

	sc := makeTestScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.GlyphMetrics = []scene.GlyphMetric{{
		U0: float32(slot.X) / 32, V0: float32(slot.Y) / 32,
		DU: 8.0 / 32, DV: 8.0 / 32, W: 8, H: 8, Page: uint32(slot.Page),
	}}
	sc.Glyphs = []scene.GlyphInst{{DXQ4: 0, DYQ4: 0, MetricIdx: 0}}
	sc.Items = []scene.Item{{
		Geom:    [4]float32{36, 8, 0, 1},
		Color0:  [4]float32{1, 1, 1, 1},
		Param:   [4]float32{0, 1, 1, 0},
		Kind:    scene.PackItemKind(scene.KindGlyphRun, 0, 0),
		ClipIdx: scene.ClipNone,
	}}
	// Empty CullBounds signals a culled item (matching GPU culler behavior).
	sc.Bounds = []scene.CullBounds{{LX0: 36, LY0: 8, LX1: 36, LY1: 16, GlyphCount: 1}}
	sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1, DepthBiasPassA: true}}

	if _, err := r.Render(sc, nil, gpu.Resources{MaskAtlas: maskAtlas}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if px := rgbaAt(r.Pixels(), W, 40, 12); px != [4]byte{0, 0, 0, 255} {
		t.Fatalf("culled KindGlyphRun with empty Bounds leaked pixels: got %v, want [0 0 0 255]", px)
	}
}

// Verifies SW-04 / MT-12: Pass A shrinks fractional axis-rect clips inward and skips sub-1px clips.
func TestSoftwarePassAFractionalAndSubPixelAxisClip(t *testing.T) {
	t.Parallel()
	const W, H = 48, 48
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	sc := makeTestScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.Clips = []scene.ClipNode{
		// Clip 0: fractional axis-rect starting at x=10.7 (pixel 10 center is 10.5 < 10.7 -> must NOT be 100% red!).
		{Rect: [4]float32{10.7, 10.7, 10.0, 10.0}, ParentIdx: scene.ClipNone, XFIdx: 0, Flags: uint32(scene.ClipFlagAxisRect)},
		// Clip 1: sub-1px axis-rect [30.3..30.7] -> minX=31 > maxX=30, must NOT invert via image.Rect!
		{Rect: [4]float32{30.3, 30.3, 0.4, 0.4}, ParentIdx: scene.ClipNone, XFIdx: 0, Flags: uint32(scene.ClipFlagAxisRect)},
	}
	sc.Items = []scene.Item{
		// Background green rect behind clipped red rects.
		{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0, 1, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// Opaque red rect under fractional clip 0.
		{Geom: [4]float32{4, 4, 24, 24}, Color0: [4]float32{1, 0, 0, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: 0, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
		// Opaque blue rect under sub-1px clip 1.
		{Geom: [4]float32{24, 24, 16, 16}, Color0: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: 1, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect)},
	}
	sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 3, LayerOpIdx: -1, DepthBiasPassA: true}}

	if _, err := r.Render(sc, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	// Pixel (10,12): center (10.5, 12.5) is 0.2px outside x=10.7 -> analytical cov = 0.3, NOT 1.0!
	edgePx := rgbaAt(r.Pixels(), W, 10, 12)
	if edgePx[0] > 100 || edgePx[1] < 150 {
		t.Fatalf("fractional clip edge pixel (10,12) = %v, want blended green/red (~76,179,0,255), got Pass A opaque bleed", edgePx)
	}
	// Pixel (30,30) under sub-1px clip [30.3..30.7]: center (30.5,30.5) has SDF d=-0.2 -> analytical cov=0.7
	// (~[0, 77, 178, 255]); an inverted Pass A image.Rect would overwrite it with 100% opaque [0, 0, 255, 255]!
	subPx := rgbaAt(r.Pixels(), W, 30, 30)
	if subPx[1] < 65 || subPx[1] > 90 || subPx[2] < 165 || subPx[2] > 190 {
		t.Fatalf("sub-1px clip pixel (30,30) = %v, want analytical ~[0 77 178 255] (no inverted Pass A bleed)", subPx)
	}
}

// Verifies SW-05 #2a (rotated unrounded image AA) and #3 (emissive alpha==0 rect).
func TestSoftwareEmissiveRectAndRotatedImageAA(t *testing.T) {
	t.Parallel()
	const W, H = 64, 64
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	imgs := gpu.NewImageCache(1 << 20)
	imgPix := make([]byte, 16*16*4)
	for i := 0; i < len(imgPix); i += 4 {
		imgPix[i], imgPix[i+1], imgPix[i+2], imgPix[i+3] = 255, 255, 255, 255
	}
	imgs.Put(1, 16, 16, 64, gpu.FormatRGBA8Premul, imgPix)

	c, s := float32(math.Cos(0.5)), float32(math.Sin(0.5))
	sc := makeTestScene(W, H, 1)
	sc.ClearColor = [4]float32{0, 0, 0, 1}
	sc.Transforms = append(sc.Transforms, scene.TransformGPUFrom2D(scene.Transform2D{c, s, -s, c, 40, 32}, 1, false))
	sc.Items = []scene.Item{
		// Emissive premul rect: alpha==0, RGB=(0.5, 0.25, 0) must still blend additively!
		{Geom: [4]float32{4, 4, 16, 16}, Color0: [4]float32{0.5, 0.25, 0, 0}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
		// Rotated unrounded image: must have intermediate anti-aliased edge pixels.
		{Geom: [4]float32{-12, -12, 24, 24}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1}, Kind: scene.PackItemKind(scene.KindImage, 1, 0), ClipIdx: scene.ClipNone, XFFlags: scene.PackXFFlags(1, 0)},
	}
	sc.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 2, LayerOpIdx: -1}}

	if _, err := r.Render(sc, nil, gpu.Resources{Images: imgs}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	em := rgbaAt(r.Pixels(), W, 10, 10)
	if em[0] < 120 || em[1] < 58 || em[2] != 0 {
		t.Fatalf("emissive alpha==0 rect pixel = %v, want ~(128,64,0,255)", em)
	}
	// Count anti-aliased intermediate edge pixels on rotated unrounded image.
	aaPixels := 0
	for y := 12; y < 52; y++ {
		for x := 22; x < 60; x++ {
			v := rgbaAt(r.Pixels(), W, x, y)[0]
			if v > 10 && v < 245 {
				aaPixels++
			}
		}
	}
	if aaPixels == 0 {
		t.Fatal("rotated unrounded image produced zero anti-aliased edge pixels (SW-05 #2a)")
	}
}

// Verifies SW-06: horizontal progressive blur LUT accuracy, zero-pin customSamplers, and idle scratch trim.
func TestSoftwareProgressiveBlurLUTZeroPinAndIdleTrim(t *testing.T) {
	t.Parallel()
	const W, H = 96, 64
	r := NewRenderer(W, H, 1)
	defer r.Destroy()

	// 1. Horizontal progressive blur (dx=1, dy=0) exercises LUT + column-major pass 2.
	scBlur := buildStripedProgressiveBackdropScene(W, H, geom.RectF{X: 0, Y: 0, W: W, H: H}, 12, [2]float32{1, 0}, 0.2, true)
	if _, err := r.Render(scBlur, nil, gpu.Resources{}); err != nil {
		t.Fatalf("Render(progBlur): %v", err)
	}
	if len(r.blurLUT.rads) == 0 || len(r.blurLUT.rads) > 128 {
		t.Fatalf("unexpected blurLUT bucket count: %d", len(r.blurLUT.rads))
	}
	// Left side (x=8, before startFrac=0.2) should stay sharp high contrast; right side (x=84) heavily blurred.
	leftMin, leftMax := 255, 0
	for x := 4; x < 16; x++ {
		v := int(rgbaAt(r.Pixels(), W, x, H/2)[0])
		leftMin, leftMax = min(leftMin, v), max(leftMax, v)
	}
	rightMin, rightMax := 255, 0
	for x := 76; x < 92; x++ {
		v := int(rgbaAt(r.Pixels(), W, x, H/2)[0])
		rightMin, rightMax = min(rightMin, v), max(rightMax, v)
	}
	if leftMax-leftMin < 220 || rightMax-rightMin > 60 {
		t.Fatalf("horizontal progressive blur contrast mismatch: left=%d right=%d", leftMax-leftMin, rightMax-rightMin)
	}

	// 2. drawCustom must clear r.customSamplers immediately after return (zero pinned CPUPixels).
	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()
	matReg := gpu.NewMaterialRegistry()
	defer matReg.Close()
	extPix := make([]byte, 4*4*4)
	texH, _ := texReg.Register(gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleSoftwareBuffer, Width: 4, Height: 4, Format: gpu.TexFormatRGBA8Premul, CPUPixels: extPix, CPUStride: 16,
	})
	matH, _ := matReg.Register(gpu.MaterialDesc{
		Name: "probe_pin", SoftwareFrag: func(in gpu.CustomFragInput) [4]float32 { return in.SampleTex0(in.UV[0], in.UV[1]) },
	})
	scCust := makeTestScene(W, H, 1)
	scCust.CustomBindings = []scene.CustomTexBinding{{}, {MatID: gpu.MaterialID(matH), Tex: [4]uint16{gpu.TextureID(texH)}}}
	scCust.Items = []scene.Item{{Geom: [4]float32{0, 0, 16, 16}, Color0: [4]float32{1, 1, 1, 1}, Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone}}
	scCust.Bounds = []scene.CullBounds{{PSOBucket: scene.PackCustomRef(gpu.MaterialID(matH), 1)}}
	scCust.Spans = []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}}
	if _, err := r.Render(scCust, nil, gpu.Resources{Textures: texReg, Materials: matReg}); err != nil {
		t.Fatalf("Render(custom): %v", err)
	}
	for i := range r.customSamplers {
		if r.customSamplers[i].desc.CPUPixels != nil || r.customSamplers[i].img.Pix != nil || r.customSamplers[i].ready {
			t.Fatalf("customSamplers[%d] not cleared after drawCustom (pins external pixel slice)", i)
		}
	}

	// 3. Idle scratch trimming after >120 plain frames releases blurTmp/blurLUT/targets without touching mainTarget.
	scPlain := makeTestScene(W, H, 1)
	for range 160 {
		if _, err := r.Render(scPlain, nil, gpu.Resources{}); err != nil {
			t.Fatalf("Render(plain): %v", err)
		}
	}
	if r.blurTmp != nil || r.blurLUT.weights != nil || r.customBack != nil {
		t.Fatalf("expected idle scratch buffers trimmed: blurTmp=%v blurLUT=%v customBack=%v", r.blurTmp != nil, r.blurLUT.weights != nil, r.customBack != nil)
	}
	if len(r.buf) == 0 || r.mainTarget.buf == nil {
		t.Fatal("idle trim must never release mainTarget framebuffer")
	}
}
