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
