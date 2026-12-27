package rt

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
)

func assertDisjointSpans(t *testing.T, sc *scene.GPUScene) {
	t.Helper()
	var total uint32
	prevEnd := uint32(0)
	seen := make([]int, len(sc.Items))
	for i, sp := range sc.Spans {
		if sp.FirstItem < prevEnd {
			t.Fatalf("span[%d] FirstItem=%d overlaps previous span ending at %d (spans=%+v)", i, sp.FirstItem, prevEnd, sc.Spans)
		}
		end := sp.FirstItem + sp.ItemCount
		if int(end) > len(sc.Items) {
			t.Fatalf("span[%d] range [%d,%d) exceeds len(Items)=%d", i, sp.FirstItem, end, len(sc.Items))
		}
		for slot := sp.FirstItem; slot < end; slot++ {
			seen[slot]++
			if sc.Bounds[slot].SpanID != uint32(i) {
				t.Fatalf("item[%d] CullBounds.SpanID=%d, want %d", slot, sc.Bounds[slot].SpanID, i)
			}
		}
		total += sp.ItemCount
		prevEnd = end
	}
	if int(total) != len(sc.Items) {
		t.Fatalf("sum(Span.ItemCount)=%d, want len(Items)=%d (spans=%+v)", total, len(sc.Items), sc.Spans)
	}
	for slot, count := range seen {
		if count != 1 {
			t.Fatalf("item[%d] covered by %d spans, want 1 (spans=%+v)", slot, count, sc.Spans)
		}
	}
}

func TestEncoderNestedLayerSpansSingle(t *testing.T) {
	var nilEnc *Encoder
	if nilEnc.LayerDepth() != 0 {
		t.Fatalf("nil Encoder.LayerDepth() = %d, want 0", nilEnc.LayerDepth())
	}

	sc, _ := testBuildScene(1, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		if enc.LayerDepth() != 0 {
			t.Fatalf("initial LayerDepth = %d, want 0", enc.LayerDepth())
		}

		white := [4]float32{1, 1, 1, 1}
		outerSpan := enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.85})
		if enc.LayerDepth() != 1 || outerSpan != 1 {
			t.Fatalf("after outer PushLayer: depth=%d span=%d, want 1, 1", enc.LayerDepth(), outerSpan)
		}
		enc.FillRect(geom.RectF{X: 10, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // item0

		innerSpan := enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.7})
		if enc.LayerDepth() != 2 || innerSpan != 2 {
			t.Fatalf("after inner PushLayer: depth=%d span=%d, want 2, 2", enc.LayerDepth(), innerSpan)
		}
		enc.FillRect(geom.RectF{X: 40, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // item1

		enc.PopLayer() // Pop Inner -> opens span 3 (Outer continuation)
		if enc.LayerDepth() != 1 || enc.CurrentSpan() != 3 {
			t.Fatalf("after inner PopLayer: depth=%d curSpan=%d, want 1, 3", enc.LayerDepth(), enc.CurrentSpan())
		}
		enc.FillRect(geom.RectF{X: 70, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // item2

		enc.PopLayer() // Pop Outer -> opens span 4 (Root continuation)
		if enc.LayerDepth() != 0 || enc.CurrentSpan() != 4 {
			t.Fatalf("after outer PopLayer: depth=%d curSpan=%d, want 0, 4", enc.LayerDepth(), enc.CurrentSpan())
		}
		enc.FillRect(geom.RectF{X: 100, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // item3
	})
	assertDisjointSpans(t, sc)

	want := [][2]uint32{
		{0, 0}, // root before outer
		{0, 1}, // outer initial (item0 only)
		{1, 1}, // inner (item1 only)
		{2, 1}, // outer continuation (item2 only)
		{3, 1}, // root continuation (item3 only)
	}
	if len(sc.Spans) != len(want) {
		t.Fatalf("len(Spans) = %d, want %d (%+v)", len(sc.Spans), len(want), sc.Spans)
	}
	for i, w := range want {
		if sc.Spans[i].FirstItem != w[0] || sc.Spans[i].ItemCount != w[1] {
			t.Fatalf("Spans[%d] = {FirstItem:%d ItemCount:%d}, want {%d %d}", i, sc.Spans[i].FirstItem, sc.Spans[i].ItemCount, w[0], w[1])
		}
	}
}

func TestEncoderNestedLayerSpansMultiSiblingAndDeep(t *testing.T) {
	white := [4]float32{1, 1, 1, 1}
	rect := func(x float64) geom.RectF { return geom.RectF{X: x, Y: 10, W: 16, H: 16} }

	t.Run("multi_sibling", func(t *testing.T) {
		sc, _ := testBuildScene(1, 600, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			// Outer -> item0 -> B1(item1) -> C1(item2) -> B2(item3) -> C2(item4) -> Pop(Outer) -> item5
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.9})
			enc.FillRect(rect(10), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // 0: outer A
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.7})
			enc.FillRect(rect(30), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // 1: B1
			enc.PopLayer()
			enc.FillRect(rect(50), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // 2: C1
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.6})
			enc.FillRect(rect(70), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // 3: B2
			enc.PopLayer()
			enc.FillRect(rect(90), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // 4: C2
			enc.PopLayer()
			enc.FillRect(rect(110), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // 5: root cont
		})

		assertDisjointSpans(t, sc)
		want := [][2]uint32{
			{0, 0}, // root
			{0, 1}, // A
			{1, 1}, // B1
			{2, 1}, // C1
			{3, 1}, // B2
			{4, 1}, // C2
			{5, 1}, // root cont
		}
		if len(sc.Spans) != len(want) {
			t.Fatalf("len(Spans)=%d, want %d", len(sc.Spans), len(want))
		}
		for i, w := range want {
			sp := sc.Spans[i]
			if sp.FirstItem != w[0] || sp.ItemCount != w[1] {
				t.Fatalf("Spans[%d]={%d,%d}, want {%d,%d}", i, sp.FirstItem, sp.ItemCount, w[0], w[1])
			}
		}
	})

	t.Run("empty_inner_and_deep_3_levels", func(t *testing.T) {
		sc, _ := testBuildScene(1, 600, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.9}) // L1
			enc.FillRect(rect(10), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.8}) // empty inner
			enc.PopLayer()
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.8}) // L2
			enc.FillRect(rect(30), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.7}) // L3
			enc.FillRect(rect(50), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
			enc.PopLayer() // pop L3
			enc.FillRect(rect(70), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
			enc.PopLayer() // pop L2
			enc.FillRect(rect(90), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
			enc.PopLayer() // pop L1
			enc.FillRect(rect(110), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
		})

		assertDisjointSpans(t, sc)
	})

	t.Run("scene_store_materialize_nested", func(t *testing.T) {
		store := &SceneStore{}
		work := &scene.GPUScene{}
		meta := &SceneMeta{}
		dirty := &DirtyGrid{}
		dirty.Resize(600, 200)

		enc := NewEncoder()
		txn := store.BeginTxn(nil)
		txn.Gen = 1
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 600, 200, 1
		txn.FullReplace, txn.HasExplicitDamage = true, true
		txn.Order = []OrderEntry{{ID: 1, BaseClip: scene.ClipNone}}
		enc.BeginScene(txn, true)
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.85})
		enc.FillRect(rect(10), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.7})
		enc.FillRect(rect(40), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
		enc.PopLayer()
		enc.FillRect(rect(70), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
		enc.PopLayer()
		enc.FillRect(rect(100), [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.EndScene()
		store.ApplyTxn(txn, work, meta, nil, nil, dirty, false)

		assertDisjointSpans(t, work)
	})
}

func TestEncoderNestedBoundsPropagationAndGlyphRunExpansion(t *testing.T) {
	var outerOpIdx, innerOpIdx int32
	sc, meta := testBuildScene(1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		// Push a shared translated transform so LayerGeo tracking is exercised too.
		xfIdx := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 50, 40}, false)

		// Outer layer starts with a tight box that does NOT cover the nested glyph run.
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.85, Bounds: geom.RectF{X: 60, Y: 50, W: 20, H: 10}})
		outerOpIdx = enc.LastLayerOpIdx()
		enc.AddLayerGeo(uint32(outerOpIdx), xfIdx, geom.RectF{X: 10, Y: 10, W: 20, H: 10})

		// Inner layer has empty initial bounds; its children must expand Inner AND propagate to Outer.
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.7})
		innerOpIdx = enc.LastLayerOpIdx()
		enc.AddLayerGeo(uint32(innerOpIdx), xfIdx, geom.RectF{X: 10, Y: 10, W: 10, H: 10})

		// Emit a glyph run extending past the layout box (local X in [2, 112], Y in [4, 24], plus SlugEarlyBreakPad).
		mIdx := enc.ResolveGlyphMetric(scene.GlyphMetric{W: 12, H: 20})
		glyphs := []scene.GlyphPosInput{
			{X: 0, Y: 0, MetricIdx: mIdx, LineIdx: 0},
			{X: 98, Y: 0, MetricIdx: mIdx, LineIdx: 0},
		}
		_, chunks := enc.EmitGlyphRun(glyphs, 2, 4, [4]float32{1, 1, 1, 1}, 0, scene.BucketUnified)
		if chunks == 0 {
			t.Fatal("expected non-zero glyph chunks")
		}

		// Also emit a second child under a nested local transform to verify cross-XF localBounds propagation.
		enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, 10, 20}, false)
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.5})
		enc.FillRect(geom.RectF{X: 0, Y: 30, W: 25, H: 15}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopLayer()
		enc.PopTransform()

		enc.PopLayer() // pop Inner
		enc.PopLayer() // pop Outer
		enc.PopTransform()
	})
	assertDisjointSpans(t, sc)

	pad := float64(scene.SlugEarlyBreakPad)
	// Expected world bounds:
	// - glyph run local: [2 - pad, 4 - pad] .. [2+98+12 + pad, 4+20 + pad] = [2-pad, 4-pad] .. [112+pad, 24+pad]
	//   world (+50, +40): [52-pad, 44-pad] .. [162+pad, 64+pad]
	// - nested child rect local (at +10,+20 -> +60,+60 world): [60, 90] .. [85, 105]
	checkEncloses := func(label string, got geom.RectF, wantMinX, wantMinY, wantMaxX, wantMaxY float64) {
		t.Helper()
		const eps = 1e-3
		if got.X > wantMinX+eps || got.Y > wantMinY+eps || got.X+got.W < wantMaxX-eps || got.Y+got.H < wantMaxY-eps {
			t.Fatalf("%s bounds = %+v, want enclosure of [%v,%v]..[%v,%v]", label, got, wantMinX, wantMinY, wantMaxX, wantMaxY)
		}
	}

	innerOp := sc.LayerOps[innerOpIdx]
	outerOp := sc.LayerOps[outerOpIdx]
	checkEncloses("inner LayerOp", innerOp.Bounds, 52-pad, 44-pad, 162+pad, 105)
	checkEncloses("outer LayerOp", outerOp.Bounds, 52-pad, 44-pad, 162+pad, 105)
	checkEncloses("outer SpanDesc", sc.Spans[outerOp.SpanIdx].Bounds, 52-pad, 44-pad, 162+pad, 105)

	// Verify Outer's LayerGeo localBounds was expanded by Inner's glyph run and nested transformed child.
	foundOuterGeo := false
	for _, lg := range meta.LayerGeos {
		if int32(lg.OpIdx) == outerOpIdx {
			foundOuterGeo = true
			checkEncloses("outer LayerGeo.Local", lg.Local, 2-pad, 4-pad, 112+pad, 65)
		}
	}
	if !foundOuterGeo {
		t.Fatal("missing outer LayerGeo")
	}
}

func TestEncoderNestedOpacitySoftwareRender(t *testing.T) {
	const W, H = 140, 40
	sc, _ := testBuildScene(1, W, H, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		white := [4]float32{1, 1, 1, 1}
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.85, Blend: scene.BlendNormal})
		enc.FillRect(geom.RectF{X: 10, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // outer only

		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.70, Blend: scene.BlendNormal})
		enc.FillRect(geom.RectF{X: 40, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // nested 0.85 * 0.70 = 0.595
		enc.PopLayer()

		enc.FillRect(geom.RectF{X: 70, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // outer continuation
		enc.PopLayer()

		enc.FillRect(geom.RectF{X: 100, Y: 10, W: 20, H: 20}, [4]float32{}, white, 0, scene.KindRect, scene.BucketUnified) // root continuation
	})
	assertDisjointSpans(t, sc)

	sr := software.NewRenderer(W, H, 1)
	defer sr.Destroy()

	var rdg gpu.RDGCompiler
	var plan gpu.RDGPlan
	rdg.Compile(sc, sr.Caps(), scene.CullCPU, geom.RectF{W: W, H: H}, &plan)
	if _, err := sr.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("software.Render failed: %v", err)
	}

	pix := make([]byte, W*H*4)
	stride, rw, rh, ok := sr.Readback(pix)
	if !ok || rw != W || rh != H {
		t.Fatalf("Readback failed: ok=%v size=%dx%d", ok, rw, rh)
	}

	sampleR := func(x, y int) uint8 {
		return pix[y*stride+x*4]
	}
	assertNear := func(name string, got uint8, want float64, tol int) {
		t.Helper()
		diff := int(math.Abs(float64(got) - want))
		if diff > tol {
			t.Fatalf("%s: got R=%d (%.3f), want ~%.1f (%.3f) ±%d", name, got, float64(got)/255.0, want, want/255.0, tol)
		}
	}

	// Outer-only rect: 0.85 * 255 = 216.75
	assertNear("outer initial rect", sampleR(20, 20), 0.85*255.0, 3)
	// Nested inner rect: 0.85 * 0.70 * 255 = 151.725 (double-blending bug would produce ~228+)
	nestedR := sampleR(50, 20)
	assertNear("nested opacity rect (0.85*0.70)", nestedR, 0.85*0.70*255.0, 4)
	// Outer continuation rect: 0.85 * 255 = 216.75 (bug left continuation span empty or double-drawn)
	assertNear("outer continuation rect", sampleR(80, 20), 0.85*255.0, 3)
	// Root continuation rect: 1.0 * 255 = 255
	assertNear("root continuation rect", sampleR(110, 20), 255.0, 2)
}

func TestPushClipRectFractionalScaleAxisAndMerging(t *testing.T) {
	// 1. Viewport-edge clip at 1.75x where 975*1.75 = 1706.25 >= round(1706.25)=1706
	// must qualify as ClipFlagAxisRect so dynamic children (e.g. animated panels) keep Early-Z.
	sc1, _ := testBuildScene(1, 1084, 975, 1.75, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		c0 := enc.PushClipRect([4]float32{0, 0, 1084, 975}, [4]float32{}, 0)
		if c0 != 0 {
			t.Fatalf("expected root clip idx 0, got %d", c0)
		}
		enc.PopClip()
	})
	if len(sc1.Clips) != 1 {
		t.Fatalf("len(sc1.Clips) = %d, want 1", len(sc1.Clips))
	}
	wantFlags := uint32(scene.ClipFlagAxisRect | scene.ClipFlagUniform)
	if sc1.Clips[0].Flags != wantFlags || sc1.Clips[0].ParentIdx != scene.ClipNone {
		t.Fatalf("sc1.Clips[0] = %+v, want Flags=%#x ParentIdx=-1", sc1.Clips[0], wantFlags)
	}
	if sc1.SceneFlags&scene.SceneFlagHasAxisRectClips == 0 {
		t.Fatalf("expected SceneFlagHasAxisRectClips set, got %#x", sc1.SceneFlags)
	}

	// 2. Non-pixel-aligned xf==0 clip (1645*1.75 = 2878.75 < 2879) must still set ClipFlagUniform,
	// unwind strictly-inside static items, and merge/promote pixel-aligned child clips to ClipFlagAxisRect.
	var innerItem ItemHandle
	var childClip int32
	sc2, _ := testBuildScene(2, 1645, 1028, 1.75, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		enc.PushClipRect([4]float32{0, 0, 1645, 1028}, [4]float32{}, 0)
		innerItem = enc.FillRect(geom.RectF{X: 20, Y: 20, W: 100, H: 80}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		childClip = enc.PushClipRect([4]float32{16, 16, 400, 400}, [4]float32{}, 0)
		enc.PopClip()
		enc.PopClip()
	})
	if sc2.Clips[0].Flags != uint32(scene.ClipFlagUniform) {
		t.Fatalf("non-pixel-aligned outer clip flags = %#x, want ClipFlagUniform (%#x)", sc2.Clips[0].Flags, scene.ClipFlagUniform)
	}
	if sc2.Items[innerItem.Slot].ClipIdx != scene.ClipNone {
		t.Fatalf("strictly-inside item ClipIdx = %d, want ClipNone (-1)", sc2.Items[innerItem.Slot].ClipIdx)
	}
	if sc2.Clips[childClip].ParentIdx != scene.ClipNone || sc2.Clips[childClip].Flags != wantFlags {
		t.Fatalf("pixel-aligned child clip = %+v, want ParentIdx=-1 Flags=%#x", sc2.Clips[childClip], wantFlags)
	}
}

func TestEncoderCulledGlyphRunChunkNeverLeaksUnclipped(t *testing.T) {
	const W, H = 200, 40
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

	sc, _ := testBuildScene(1, W, H, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		mIdx := enc.ResolveGlyphMetric(scene.GlyphMetric{
			U0: float32(slot.X) / 32, V0: float32(slot.Y) / 32,
			DU: 8.0 / 32, DV: 8.0 / 32, W: 8, H: 8, Page: uint32(slot.Page),
		})
		// Emit 40 glyphs across x=[10..330) so multiple 16-glyph chunks are emitted,
		// with trailing chunks strictly past the nested clip right edge x=100.
		glyphs := make([]scene.GlyphPosInput, 40)
		for i := range glyphs {
			glyphs[i] = scene.GlyphPosInput{X: float32(i * 8), Y: 0, MetricIdx: mIdx}
		}
		enc.PushClipRect([4]float32{0, 0, 100, H}, [4]float32{}, 0)
		enc.PushClipRect([4]float32{10, 0, 90, H}, [4]float32{}, 0)
		_, chunks := enc.EmitGlyphRun(glyphs, 10, 12, [4]float32{1, 1, 1, 1}, 0, scene.BucketUnified)
		if chunks < 2 {
			t.Fatalf("expected >= 2 glyph chunks, got %d", chunks)
		}
		enc.PopClip()
		enc.PopClip()
	})

	culledChunks := 0
	for i, it := range sc.Items {
		if sc.Bounds[i].LX1 <= sc.Bounds[i].LX0 {
			culledChunks++
			if it.ClipIdx == scene.ClipNone {
				t.Fatalf("culled glyph chunk %d reset ClipIdx to ClipNone", i)
			}
			if it.Param[1] != 0 || it.Geom[3] != 0 || sc.Bounds[i].GlyphCount != 0 {
				t.Fatalf("culled glyph chunk %d still has active count: param=%v geom=%v glyphCount=%d",
					i, it.Param, it.Geom, sc.Bounds[i].GlyphCount)
			}
		}
	}
	if culledChunks == 0 {
		t.Fatal("expected at least one culled trailing glyph chunk past x=100")
	}

	sr := software.NewRenderer(W, H, 1)
	defer sr.Destroy()
	var rdg gpu.RDGCompiler
	var plan gpu.RDGPlan
	rdg.Compile(sc, sr.Caps(), scene.CullCPU, geom.RectF{W: W, H: H}, &plan)
	if _, err := sr.Render(sc, &plan, gpu.Resources{MaskAtlas: maskAtlas}); err != nil {
		t.Fatalf("software.Render: %v", err)
	}
	pix := make([]byte, W*H*4)
	stride, _, _, ok := sr.Readback(pix)
	if !ok {
		t.Fatal("software.Readback failed")
	}
	for y := 0; y < H; y++ {
		for x := 101; x < W; x++ {
			off := y*stride + x*4
			if pix[off] != 0 || pix[off+1] != 0 || pix[off+2] != 0 {
				t.Fatalf("leaked glyph pixel at (%d,%d) = %v past nested clip x=100", x, y, pix[off:off+4])
			}
		}
	}
}

func TestEncoderRotatedAndPerspective4CornerUnproject(t *testing.T) {
	rot2D := func(rad float64) scene.Transform2D {
		c, s := float32(math.Cos(rad)), float32(math.Sin(rad))
		return scene.Transform2D{c, s, -s, c, 0, 0}
	}
	assertEncloses := func(t *testing.T, label string, got geom.RectF, wantMinX, wantMinY, wantMaxX, wantMaxY float64) {
		t.Helper()
		const eps = 1e-2
		if math.IsNaN(got.X) || math.IsNaN(got.Y) || math.IsNaN(got.W) || math.IsNaN(got.H) ||
			math.IsInf(got.X, 0) || math.IsInf(got.Y, 0) || math.IsInf(got.W, 0) || math.IsInf(got.H, 0) {
			t.Fatalf("%s produced non-finite bounds: %+v", label, got)
		}
		if got.W <= 0 || got.H <= 0 {
			t.Fatalf("%s collapsed bounds: %+v", label, got)
		}
		if got.X > wantMinX+eps || got.Y > wantMinY+eps || got.X+got.W < wantMaxX-eps || got.Y+got.H < wantMaxY-eps {
			t.Fatalf("%s bounds = %+v, want enclosure of [%v,%v]..[%v,%v]", label, got, wantMinX, wantMinY, wantMaxX, wantMaxY)
		}
	}

	// 1. ±45° counterexample in expandActiveSpanBounds AND PopLayer (explicit world Bounds):
	// previously 2-corner diagonal unprojection collapsed relR.H == 0 (+45°) or relR.W == 0 (-45°).
	for _, tc := range []struct {
		name string
		rad  float64
	}{
		{"plus45", math.Pi / 4},
		{"minus45", -math.Pi / 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const a = 50.0
			wantHalf := math.Sqrt2 * a

			// (a) expandActiveSpanBounds: outer layer at ±45°, child item at identity world [-a,a]^2.
			var exportOpIdx int32
			_, metaA := testBuildScene(1, 400, 400, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
				enc.PushTransform2D(rot2D(tc.rad), false)
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpExport, ExportOnly: true})
				// Child resets to identity so item world AABB is [-a,a]^2 while outer localBaseXF is ±45°.
				enc.PushTransform2D(scene.IdentityTransform(), false)
				enc.FillRect(geom.RectF{X: -a, Y: -a, W: 2 * a, H: 2 * a}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
				enc.PopTransform()
				enc.PopLayer()
				exportOpIdx = enc.LastLayerOpIdx()
				enc.PopTransform()
			})
			found := false
			for _, lg := range metaA.LayerGeos {
				if int32(lg.OpIdx) == exportOpIdx {
					found = true
					assertEncloses(t, "expandActiveSpanBounds "+tc.name, lg.Local, -wantHalf, -wantHalf, wantHalf, wantHalf)
				}
			}
			if !found {
				t.Fatalf("expandActiveSpanBounds %s dropped LayerGeo (collapsed localBounds)", tc.name)
			}

			// (b) PopLayer fallback (unprojectWorldRect): inner layer carries explicit world Bounds [-a,a]^2.
			var outerOpIdx int32
			_, metaB := testBuildScene(2, 400, 400, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
				outerXF := enc.PushTransform2D(rot2D(tc.rad), false)
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.8})
				outerOpIdx = enc.LastLayerOpIdx()
				enc.AddLayerGeo(uint32(outerOpIdx), outerXF, geom.RectF{X: -1, Y: -1, W: 2, H: 2})
				enc.PushTransform2D(scene.IdentityTransform(), false)
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.5, Bounds: geom.RectF{X: -a, Y: -a, W: 2 * a, H: 2 * a}})
				enc.PopLayer()
				enc.PopTransform()
				enc.PopLayer()
				enc.PopTransform()
			})
			found = false
			for _, lg := range metaB.LayerGeos {
				if int32(lg.OpIdx) == outerOpIdx {
					found = true
					assertEncloses(t, "PopLayer "+tc.name, lg.Local, -wantHalf, -wantHalf, wantHalf, wantHalf)
				}
			}
			if !found {
				t.Fatalf("PopLayer %s missing outer LayerGeo", tc.name)
			}
		})
	}

	// 2. Same-rotation nested translation must map tightly without 2x double-AABB bloat.
	t.Run("no_double_aabb_bloat_45deg", func(t *testing.T) {
		var exportOpIdx int32
		_, meta := testBuildScene(3, 600, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			enc.PushTransform2D(rot2D(math.Pi/4), false)
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpExport, ExportOnly: true})
			enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, 20, 10}, false)
			enc.FillRect(geom.RectF{X: 0, Y: 0, W: 100, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.PopTransform()
			enc.PopLayer()
			exportOpIdx = enc.LastLayerOpIdx()
			enc.PopTransform()
		})
		found := false
		for _, lg := range meta.LayerGeos {
			if int32(lg.OpIdx) == exportOpIdx {
				found = true
				if math.Abs(lg.Local.X-20) > 0.1 || math.Abs(lg.Local.Y-10) > 0.1 ||
					math.Abs(lg.Local.W-100) > 0.1 || math.Abs(lg.Local.H-40) > 0.1 {
					t.Fatalf("expected tight local bounds [20,10,100,40], got %+v", lg.Local)
				}
			}
		}
		if !found {
			t.Fatal("missing LayerGeo for rotated export layer")
		}
	})

	// 3. 3D perspective layer with nested child transform + behind-near-plane bailout safety.
	t.Run("perspective_and_near_plane_bailout", func(t *testing.T) {
		var exportOpIdx int32
		persp := scene.MulMat4(scene.Translate3DMat4(200, 200, 0),
			scene.MulMat4(scene.PerspectiveMat4(800), scene.RotateYMat4(float32(math.Pi/6))))
		_, meta := testBuildScene(4, 600, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			enc.PushLocalTransformMat4(persp, false)
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpExport, ExportOnly: true})
			enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, 15, 25}, false)
			enc.FillRect(geom.RectF{X: 0, Y: 0, W: 80, H: 50}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.PopTransform()
			enc.PopLayer()
			exportOpIdx = enc.LastLayerOpIdx()
			enc.PopTransform()
		})
		found := false
		for _, lg := range meta.LayerGeos {
			if int32(lg.OpIdx) == exportOpIdx {
				found = true
				assertEncloses(t, "perspective", lg.Local, 15, 25, 95, 75)
			}
		}
		if !found {
			t.Fatal("missing LayerGeo for perspective export layer")
		}

		// Singular/uninvertible base transform must bail cleanly without NaN/Inf.
		singular := scene.TransformGPU{}
		if _, ok := unprojectWorldRect(singular, geom.RectF{X: 0, Y: 0, W: 50, H: 50}); ok {
			t.Fatal("expected singular transform unprojectWorldRect to bail out")
		}
		if _, ok := mapLocalRectBetweenXFs(scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false), singular, geom.RectF{X: 0, Y: 0, W: 50, H: 50}); ok {
			t.Fatal("expected singular dstXF mapLocalRectBetweenXFs to bail out")
		}
	})

	// 4. Zero heap allocations for 4-corner unproject helpers.
	base45 := scene.TransformGPUFrom2D(rot2D(math.Pi/4), 1, false)
	childXF := scene.TransformGPUFrom2D(rot2D(math.Pi/6), 1, false)
	r := geom.RectF{X: -50, Y: -50, W: 100, H: 100}
	if allocs := testing.AllocsPerRun(200, func() {
		_, _ = unprojectWorldRect(base45, r)
		_, _ = mapLocalRectBetweenXFs(childXF, base45, r)
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs in unproject helpers, got %v", allocs)
	}
}
