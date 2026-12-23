//go:build darwin

package metal

import (
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
)

func TestMetalStaticLayerCacheHitAndSoftwareParity(t *testing.T) {
	const W, H = 128, 96
	mr, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer mr.Destroy()
	sr := software.NewRenderer(W, H, 1)
	defer sr.Destroy()

	var mc, scComp gpu.RDGCompiler
	var mPlan, sPlan gpu.RDGPlan

	buildScene := func(snapGen uint64, tx, ty, opacity float32, cacheGen uint64, fill [4]float32) *scene.GPUScene {
		sc := &scene.GPUScene{
			SnapGen:       snapGen,
			StoreVersion:  cacheGen,
			FullPoolDirty: true,
			LayoutWidth:   W,
			LayoutHeight:  H,
			Scale:         1,
			ClearColor:    [4]float32{0.08, 0.08, 0.08, 1},
		}
		xf0 := scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, 1, false)
		xfCard := scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, tx, ty}, 1, false)
		sc.Transforms = []scene.TransformGPU{xf0, xfCard}
		cardRect := geom.RectF{X: float64(tx), Y: float64(ty), W: 48, H: 36}
		sc.Items = []scene.Item{
			{
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				XFFlags: scene.PackXFFlags(1, 0),
				ClipIdx: scene.ClipNone,
				Geom:    [4]float32{0, 0, 48, 36},
				Color0:  fill,
			},
			{
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				XFFlags: scene.PackXFFlags(1, 0),
				ClipIdx: scene.ClipNone,
				Geom:    [4]float32{8, 8, 20, 14},
				Color0:  [4]float32{0.95, 0.85, 0.15, 1},
			},
		}
		sc.Bounds = []scene.CullBounds{
			{LX0: 0, LY0: 0, LX1: 48, LY1: 36, XFFlags: sc.Items[0].XFFlags, SpanID: 0},
			{LX0: 8, LY0: 8, LX1: 28, LY1: 22, XFFlags: sc.Items[1].XFFlags, SpanID: 0},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 2, LayerOpIdx: 0, Bounds: cardRect},
		}
		sc.LayerOps = []scene.LayerOp{
			{
				Kind:     scene.LayerOpPush,
				Opacity:  opacity,
				SpanIdx:  0,
				Bounds:   cardRect,
				CacheKey: 42,
				CacheGen: cacheGen,
			},
			{
				Kind:    scene.LayerOpPop,
				SpanIdx: 1,
			},
		}
		return sc
	}

	renderBoth := func(sc *scene.GPUScene) (gpu.FrameStats, gpu.FrameStats, []byte, []byte) {
		vp := geom.RectF{W: W, H: H}
		mc.Compile(sc, mr.Caps(), scene.CullCPU, vp, &mPlan)
		scComp.Compile(sc, sr.Caps(), scene.CullCPU, vp, &sPlan)
		ms, err := mr.Render(sc, &mPlan, gpu.Resources{})
		if err != nil {
			t.Fatalf("metal Render: %v", err)
		}
		if err := mr.Present(); err != nil {
			t.Fatalf("metal Present: %v", err)
		}
		ss, err := sr.Render(sc, &sPlan, gpu.Resources{})
		if err != nil {
			t.Fatalf("software Render: %v", err)
		}
		mPix := make([]byte, W*H*4)
		sPix := make([]byte, W*H*4)
		if _, _, _, ok := mr.Readback(mPix); !ok {
			t.Fatal("metal Readback failed")
		}
		if _, _, _, ok := sr.Readback(sPix); !ok {
			t.Fatal("software Readback failed")
		}
		return ms, ss, mPix, sPix
	}

	// Frame 1: cold miss on both Metal and Software.
	sc1 := buildScene(1, 12, 10, 1.0, 100, [4]float32{0.2, 0.5, 0.9, 1})
	ms1, ss1, mPix1, sPix1 := renderBoth(sc1)
	if ms1.CachedLayerMisses != 1 || ms1.CachedLayerHits != 0 || ss1.CachedLayerMisses != 1 || ss1.CachedLayerHits != 0 {
		t.Fatalf("frame 1 stats: metal=(h=%d,m=%d) sw=(h=%d,m=%d)", ms1.CachedLayerHits, ms1.CachedLayerMisses, ss1.CachedLayerHits, ss1.CachedLayerMisses)
	}
	assertMetalSWParity(t, "frame1", mPix1, sPix1, 2)

	// Frame 2: translated + faded with same CacheGen -> cache hit on BOTH Metal and Software!
	sc2 := buildScene(2, 44, 26, 0.55, 100, [4]float32{0.2, 0.5, 0.9, 1})
	ms2, ss2, mPix2, sPix2 := renderBoth(sc2)
	if ms2.CachedLayerHits != 1 || ms2.CachedLayerMisses != 0 || ss2.CachedLayerHits != 1 || ss2.CachedLayerMisses != 0 {
		t.Fatalf("frame 2 stats: metal=(h=%d,m=%d) sw=(h=%d,m=%d)", ms2.CachedLayerHits, ms2.CachedLayerMisses, ss2.CachedLayerHits, ss2.CachedLayerMisses)
	}
	assertMetalSWParity(t, "frame2-hit", mPix2, sPix2, 2)

	// Frame 3: bumped CacheGen + new fill color -> re-rasterizes cleanly on both!
	sc3 := buildScene(3, 44, 26, 0.8, 101, [4]float32{0.85, 0.2, 0.25, 1})
	ms3, ss3, mPix3, sPix3 := renderBoth(sc3)
	if ms3.CachedLayerMisses != 1 || ms3.CachedLayerHits != 0 || ss3.CachedLayerMisses != 1 || ss3.CachedLayerHits != 0 {
		t.Fatalf("frame 3 stats: metal=(h=%d,m=%d) sw=(h=%d,m=%d)", ms3.CachedLayerHits, ms3.CachedLayerMisses, ss3.CachedLayerHits, ss3.CachedLayerMisses)
	}
	assertMetalSWParity(t, "frame3-invalidated", mPix3, sPix3, 2)
}

func assertMetalSWParity(t *testing.T, label string, a, b []byte, tol int) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("%s: len mismatch %d vs %d", label, len(a), len(b))
	}
	maxDiff := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d > maxDiff {
			maxDiff = d
		}
	}
	if maxDiff > tol {
		t.Fatalf("%s: Metal vs Software max channel diff = %d > %d", label, maxDiff, tol)
	}
}

// TestMetalCachedLayerWithNestedOpacityMatchesSoftware guards against a TBDR
// lowering bug where a nested Opacity<1 layer inside a CacheLayer/CacheScaled
// parent was lowered as Memoryless into mainFB instead of into the parent
// cached RT—causing nested children to disappear behind opaque cached cards
// and leak as ghost pixels when cached cards fade to opacity 0.
func TestMetalCachedLayerWithNestedOpacityMatchesSoftware(t *testing.T) {
	const W, H = 128, 96
	mr, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer mr.Destroy()
	sr := software.NewRenderer(W, H, 1)
	defer sr.Destroy()

	var mc, scComp gpu.RDGCompiler
	var mPlan, sPlan gpu.RDGPlan

	buildScene := func(snapGen uint64, tx, ty, outerOpacity float32, cacheGen uint64) *scene.GPUScene {
		sc := &scene.GPUScene{
			SnapGen:       snapGen,
			StoreVersion:  cacheGen,
			FullPoolDirty: true,
			LayoutWidth:   W,
			LayoutHeight:  H,
			Scale:         1,
			ClearColor:    [4]float32{0.08, 0.08, 0.08, 1},
		}
		xf0 := scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, 1, false)
		xfCard := scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, tx, ty}, 1, false)
		sc.Transforms = []scene.TransformGPU{xf0, xfCard}
		cardRect := geom.RectF{X: float64(tx), Y: float64(ty), W: 56, H: 40}
		innerRect := geom.RectF{X: float64(tx + 10), Y: float64(ty + 18), W: 28, H: 12}
		sc.Items = []scene.Item{
			// Span 0: outer cached card background (opaque dark blue).
			{
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				XFFlags: scene.PackXFFlags(1, 0),
				ClipIdx: scene.ClipNone,
				Geom:    [4]float32{0, 0, 56, 40},
				Color0:  [4]float32{0.12, 0.24, 0.48, 1},
			},
			// Span 1: nested Opacity:0.7 child (bright yellow, e.g. card word counter).
			{
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				XFFlags: scene.PackXFFlags(1, 0),
				ClipIdx: scene.ClipNone,
				Geom:    [4]float32{10, 18, 28, 12},
				Color0:  [4]float32{1.0, 0.92, 0.15, 1},
			},
			// Span 2: trailing card item after nested layer pops (green badge).
			{
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				XFFlags: scene.PackXFFlags(1, 0),
				ClipIdx: scene.ClipNone,
				Geom:    [4]float32{42, 4, 10, 10},
				Color0:  [4]float32{0.2, 0.85, 0.35, 1},
			},
		}
		sc.Bounds = []scene.CullBounds{
			{LX0: 0, LY0: 0, LX1: 56, LY1: 40, XFFlags: sc.Items[0].XFFlags, SpanID: 0},
			{LX0: 10, LY0: 18, LX1: 38, LY1: 30, XFFlags: sc.Items[1].XFFlags, SpanID: 1},
			{LX0: 42, LY0: 4, LX1: 52, LY1: 14, XFFlags: sc.Items[2].XFFlags, SpanID: 2},
		}
		sc.Spans = []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0, Bounds: cardRect},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 1, Bounds: innerRect},
			{FirstItem: 2, ItemCount: 1, LayerOpIdx: 0, Bounds: cardRect},
		}
		sc.LayerOps = []scene.LayerOp{
			{
				Kind:       scene.LayerOpPush,
				Opacity:    outerOpacity,
				SpanIdx:    0,
				Bounds:     cardRect,
				CacheKey:   77,
				CacheGen:   cacheGen,
				CacheFlags: scene.LayerCacheScaled,
			},
			{
				Kind:    scene.LayerOpPush,
				Opacity: 0.7,
				SpanIdx: 1,
				Bounds:  innerRect,
			},
			{
				Kind:    scene.LayerOpPop,
				SpanIdx: 2,
			},
			{
				Kind:    scene.LayerOpPop,
				SpanIdx: 3,
			},
		}
		return sc
	}

	renderBoth := func(sc *scene.GPUScene) (gpu.FrameStats, gpu.FrameStats, []byte, []byte) {
		vp := geom.RectF{W: W, H: H}
		mc.Compile(sc, mr.Caps(), scene.CullCPU, vp, &mPlan)
		scComp.Compile(sc, sr.Caps(), scene.CullCPU, vp, &sPlan)
		ms, err := mr.Render(sc, &mPlan, gpu.Resources{})
		if err != nil {
			t.Fatalf("metal Render: %v", err)
		}
		if err := mr.Present(); err != nil {
			t.Fatalf("metal Present: %v", err)
		}
		ss, err := sr.Render(sc, &sPlan, gpu.Resources{})
		if err != nil {
			t.Fatalf("software Render: %v", err)
		}
		mPix := make([]byte, W*H*4)
		sPix := make([]byte, W*H*4)
		if _, _, _, ok := mr.Readback(mPix); !ok {
			t.Fatal("metal Readback failed")
		}
		if _, _, _, ok := sr.Readback(sPix); !ok {
			t.Fatal("software Readback failed")
		}
		return ms, ss, mPix, sPix
	}

	pixAt := func(buf []byte, x, y int) (r, g, b byte) {
		off := (y*W + x) * 4
		return buf[off], buf[off+1], buf[off+2]
	}

	// Frame 1: cold miss with outerOpacity=1.0 -> nested 0.7 yellow child MUST be
	// visible on top of the blue card (not overwritten by the card RT!).
	ms1, ss1, mPix1, sPix1 := renderBoth(buildScene(1, 14, 12, 1.0, 200))
	if ms1.CachedLayerMisses != 1 || ms1.CachedLayerHits != 0 || ss1.CachedLayerMisses != 1 || ss1.CachedLayerHits != 0 {
		t.Fatalf("frame1 stats: metal=(h=%d,m=%d) sw=(h=%d,m=%d)", ms1.CachedLayerHits, ms1.CachedLayerMisses, ss1.CachedLayerHits, ss1.CachedLayerMisses)
	}
	assertMetalSWParity(t, "nested-frame1-miss", mPix1, sPix1, 2)
	if r, g, _ := pixAt(mPix1, 14+20, 12+24); r < 160 || g < 160 {
		t.Fatalf("frame1 nested 0.7 yellow child missing on Metal: got rgb=(%d,%d)", r, g)
	}

	// Frame 2: translated card -> cache hit, nested 0.7 child MUST stay visible inside moved card.
	ms2, ss2, mPix2, sPix2 := renderBoth(buildScene(2, 48, 30, 1.0, 200))
	if ms2.CachedLayerHits != 1 || ms2.CachedLayerMisses != 0 || ss2.CachedLayerHits != 1 || ss2.CachedLayerMisses != 0 {
		t.Fatalf("frame2 stats: metal=(h=%d,m=%d) sw=(h=%d,m=%d)", ms2.CachedLayerHits, ms2.CachedLayerMisses, ss2.CachedLayerHits, ss2.CachedLayerMisses)
	}
	assertMetalSWParity(t, "nested-frame2-hit", mPix2, sPix2, 2)
	if r, g, _ := pixAt(mPix2, 48+20, 30+24); r < 160 || g < 160 {
		t.Fatalf("frame2 nested 0.7 yellow child missing on cache hit: got rgb=(%d,%d)", r, g)
	}

	// Frame 3: outer card fades to opacity=0.0 on a cache MISS (new CacheGen) ->
	// nested 0.7 child MUST NOT leak onto the main framebuffer as ghost pixels!
	ms3, ss3, mPix3, sPix3 := renderBoth(buildScene(3, 48, 30, 0.0, 201))
	if ms3.CachedLayerMisses != 1 || ss3.CachedLayerMisses != 1 {
		t.Fatalf("frame3 stats: metal=(h=%d,m=%d) sw=(h=%d,m=%d)", ms3.CachedLayerHits, ms3.CachedLayerMisses, ss3.CachedLayerHits, ss3.CachedLayerMisses)
	}
	assertMetalSWParity(t, "nested-frame3-outer-zero", mPix3, sPix3, 2)
	if r, g, b := pixAt(mPix3, 48+20, 30+24); r > 24 || g > 24 || b > 24 {
		t.Fatalf("frame3 ghost pixel leaked when outer cached card opacity=0: got rgb=(%d,%d,%d)", r, g, b)
	}
}

func TestMetalAndSoftwareEmptyCachedScratchBlurredAndExportOnlyContract(t *testing.T) {
	const W, H = 96, 96
	mr, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer mr.Destroy()
	sr := software.NewRenderer(W, H, 1)
	defer sr.Destroy()

	var mc, scComp gpu.RDGCompiler
	var mPlan, sPlan gpu.RDGPlan
	vp := geom.RectF{W: W, H: H}

	renderBoth := func(sc *scene.GPUScene) ([]byte, []byte) {
		mc.Compile(sc, mr.Caps(), scene.CullCPU, vp, &mPlan)
		scComp.Compile(sc, sr.Caps(), scene.CullCPU, vp, &sPlan)
		if _, err := mr.Render(sc, &mPlan, gpu.Resources{}); err != nil {
			t.Fatalf("metal Render: %v", err)
		}
		if err := mr.Present(); err != nil {
			t.Fatalf("metal Present: %v", err)
		}
		if _, err := sr.Render(sc, &sPlan, gpu.Resources{}); err != nil {
			t.Fatalf("software Render: %v", err)
		}
		mPix := make([]byte, W*H*4)
		sPix := make([]byte, W*H*4)
		if _, _, _, ok := mr.Readback(mPix); !ok {
			t.Fatal("metal Readback failed")
		}
		if _, _, _, ok := sr.Readback(sPix); !ok {
			t.Fatal("software Readback failed")
		}
		return mPix, sPix
	}
	rgbaAt := func(buf []byte, w, x, y int) [4]byte {
		o := (y*w + x) * 4
		return [4]byte{buf[o], buf[o+1], buf[o+2], buf[o+3]}
	}
	idXF := []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)}
	mkRect := func(x, y, w, h float32, col [4]float32, spanID uint32) (scene.Item, scene.CullBounds) {
		it := scene.Item{
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), XFFlags: scene.PackXFFlags(0, 0),
			ClipIdx: scene.ClipNone, Geom: [4]float32{x, y, w, h}, Color0: col,
		}
		cb := scene.CullBounds{LX0: x, LY0: y, LX1: x + w, LY1: y + h, XFFlags: it.XFFlags, SpanID: spanID, GlyphCount: 1}
		return it, cb
	}

	// 1. METAL-13: Empty cache miss must NOT ghost prior cached layer pixels.
	itRed, cbRed := mkRect(16, 16, 48, 48, [4]float32{1, 0, 0, 1}, 0)
	scCache1 := &scene.GPUScene{
		SnapGen: 1, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 0.5, 1}, Transforms: idXF,
		Items: []scene.Item{itRed}, Bounds: []scene.CullBounds{cbRed},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, CacheKey: 55, CacheGen: 1, Bounds: geom.RectF{X: 16, Y: 16, W: 48, H: 48}},
			{Kind: scene.LayerOpPop, SpanIdx: 1},
		},
	}
	m1, s1 := renderBoth(scCache1)
	assertMetalSWParity(t, "cache-populated", m1, s1, 2)
	if px := rgbaAt(m1, W, 32, 32); px[0] < 245 || px[2] > 10 {
		t.Fatalf("expected red cached layer on frame 1, got %v", px)
	}
	// Frame 2: CacheGen bumped (miss) AND 0 spans inside Push..Pop -> must show blue background, zero red ghost!
	scCacheEmpty := &scene.GPUScene{
		SnapGen: 2, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 0.5, 1}, Transforms: idXF,
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, CacheKey: 55, CacheGen: 2, Bounds: geom.RectF{X: 16, Y: 16, W: 48, H: 48}},
			{Kind: scene.LayerOpPop, SpanIdx: 0},
		},
	}
	m2, s2 := renderBoth(scCacheEmpty)
	assertMetalSWParity(t, "cache-empty-miss", m2, s2, 2)
	if px := rgbaAt(m2, W, 32, 32); px[0] > 5 || px[2] < 120 {
		t.Fatalf("METAL-13 ghost: emptied cached layer leaked prior frame on Metal: %v (sw=%v)", px, rgbaAt(s2, W, 32, 32))
	}

	// 2. METAL-MISSED-02: Emptied blurred scratch-atlas layer must NOT ghost prior r.scratchTex pixels.
	itGreen, cbGreen := mkRect(20, 20, 40, 40, [4]float32{0, 1, 0, 1}, 0)
	scBlur1 := &scene.GPUScene{
		SnapGen: 3, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 0.4, 1}, Transforms: idXF,
		Items: []scene.Item{itGreen}, Bounds: []scene.CullBounds{cbGreen},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, BlurRadius: 4, EffectPad: 12, Bounds: geom.RectF{X: 20, Y: 20, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 1},
		},
	}
	m3, s3 := renderBoth(scBlur1)
	if px := rgbaAt(m3, W, 40, 40); px[1] < 200 {
		t.Fatalf("expected green blurred layer on frame 3, got %v", px)
	}
	_ = s3
	scBlurEmpty := &scene.GPUScene{
		SnapGen: 4, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 0.4, 1}, Transforms: idXF,
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, BlurRadius: 4, EffectPad: 12, Bounds: geom.RectF{X: 20, Y: 20, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 0},
		},
	}
	m4, s4 := renderBoth(scBlurEmpty)
	assertMetalSWParity(t, "blur-empty-no-ghost", m4, s4, 2)
	if px := rgbaAt(m4, W, 40, 40); px[1] > 5 || px[2] < 95 {
		t.Fatalf("METAL-MISSED-02 ghost: emptied blurred scratch layer leaked prior frame on Metal: %v (sw=%v)", px, rgbaAt(s4, W, 40, 40))
	}

	// 3. Porter-Duff empty SrcIn clears ROI to (0,0,0,0) and empty MaskInvertedAlpha preserves full source.
	itRedRight, cbRedRight := mkRect(56, 16, 28, 28, [4]float32{1, 0, 0, 1}, 0)
	scPD := &scene.GPUScene{
		SnapGen: 5, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 1, 1}, Transforms: idXF,
		Items: []scene.Item{itRedRight}, Bounds: []scene.CullBounds{cbRedRight},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: 2}},
		LayerOps: []scene.LayerOp{
			// Empty SrcIn scratch layer over [8..44, 16..44] -> must clear dst to transparent black.
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, Blend: scene.BlendSrcIn, EffectPad: 2, Bounds: geom.RectF{X: 10, Y: 18, W: 32, H: 24}},
			{Kind: scene.LayerOpPop, SpanIdx: 0},
			// Non-empty red layer with EMPTY MaskInvertedAlpha -> 1 - 0 = 1.0 -> full red visible!
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, EffectPad: 2, Bounds: geom.RectF{X: 56, Y: 16, W: 28, H: 28}},
			{Kind: scene.LayerOpMaskBegin, SpanIdx: 1, Mask: scene.MaskInvertedAlpha, Bounds: geom.RectF{X: 56, Y: 16, W: 28, H: 28}},
			{Kind: scene.LayerOpMaskEnd, SpanIdx: 1},
			{Kind: scene.LayerOpPop, SpanIdx: 1},
		},
	}
	m5, s5 := renderBoth(scPD)
	assertMetalSWParity(t, "empty-porter-duff-and-inv-mask", m5, s5, 2)
	if px := rgbaAt(m5, W, 24, 30); px != ([4]byte{0, 0, 0, 0}) {
		t.Fatalf("empty BlendSrcIn did not clear dst to transparent: metal=%v sw=%v", px, rgbaAt(s5, W, 24, 30))
	}
	if px := rgbaAt(m5, W, 70, 30); px[0] < 245 || px[1] > 5 || px[2] > 5 || px[3] != 255 {
		t.Fatalf("empty MaskInvertedAlpha did not preserve full red source: metal=%v sw=%v", px, rgbaAt(s5, W, 70, 30))
	}
	if px := rgbaAt(m5, W, 4, 4); px[2] < 245 || px[3] != 255 {
		t.Fatalf("background outside empty SrcIn corrupted: metal=%v", px)
	}

	// 4. ExportOnly with SpanCount==0 clears export RT to (0,0,0,0) and NEVER erases mainFB.
	itExp, cbExp := mkRect(0, 0, 32, 32, [4]float32{1, 0.5, 0, 1}, 0)
	scExp1 := &scene.GPUScene{
		SnapGen: 6, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 1, 1}, Transforms: idXF,
		Items: []scene.Item{itExp}, Bounds: []scene.CullBounds{cbExp},
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpExport, SpanIdx: 0, SpanCount: 1, ExportID: 7, ExportOnly: true, Bounds: geom.RectF{X: 0, Y: 0, W: 32, H: 32}},
		},
	}
	_, _ = renderBoth(scExp1)
	scExpEmpty := &scene.GPUScene{
		SnapGen: 7, FullPoolDirty: true, Scale: 1, LayoutWidth: W, LayoutHeight: H,
		ClearColor: [4]float32{0, 0, 1, 1}, Transforms: idXF,
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpExport, SpanIdx: 0, SpanCount: 0, ExportID: 7, ExportOnly: true, Bounds: geom.RectF{X: 0, Y: 0, W: 32, H: 32}},
		},
	}
	m7, s7 := renderBoth(scExpEmpty)
	assertMetalSWParity(t, "empty-export-only-mainfb", m7, s7, 2)
	if px := rgbaAt(m7, W, 16, 16); px[0] > 5 || px[1] > 5 || px[2] < 245 || px[3] != 255 {
		t.Fatalf("empty ExportOnly damaged mainFB: metal=%v sw=%v", px, rgbaAt(s7, W, 16, 16))
	}
	mExp := make([]byte, 32*32*4)
	sExp := make([]byte, 32*32*4)
	if _, _, _, ok := mr.ReadbackExportPass(7, mExp); !ok {
		t.Fatal("metal ReadbackExportPass(7) failed")
	}
	if _, _, _, ok := sr.ReadbackExportPass(7, sExp); !ok {
		t.Fatal("software ReadbackExportPass(7) failed")
	}
	assertMetalSWParity(t, "empty-export-only-rt", mExp, sExp, 0)
	if px := rgbaAt(mExp, 32, 16, 16); px != ([4]byte{0, 0, 0, 0}) {
		t.Fatalf("empty ExportOnly export RT not cleared to transparent: metal=%v sw=%v", px, rgbaAt(sExp, 32, 16, 16))
	}
}
