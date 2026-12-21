package rt

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/motion"
)

func TestSceneStoreInPlaceGrowShiftAndZeroAlloc(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()

	encodeSeg := func(id SegmentID, x, y, w, h float32, nRects int, color [4]float32) {
		for i := range nRects {
			enc.FillRect(geom.RectF{X: float64(x + float32(i*4)), Y: float64(y), W: float64(w), H: float64(h)}, [4]float32{}, color, 0, scene.KindRect, scene.BucketUnified)
		}
		enc.CommitSegment(id, x, y, false, false, nil)
	}

	// Frame 1: Initial FullReplace with 3 segments.
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	enc.BeginScene(txn, true)
	encodeSeg(101, 10, 10, 40, 20, 2, [4]float32{1, 0, 0, 1})
	encodeSeg(102, 10, 40, 40, 20, 2, [4]float32{0, 1, 0, 1})
	encodeSeg(103, 10, 70, 40, 20, 2, [4]float32{0, 0, 1, 1})
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 1 step failed: rendered=%v err=%v", rendered, err)
	}
	ws := surf.WorkScene()
	if len(ws.Items) != 6 || ws.StoreVersion != 1 || !ws.FullPoolDirty {
		t.Fatalf("frame 1 mismatch: items=%d storeVer=%d fullDirty=%v", len(ws.Items), ws.StoreVersion, ws.FullPoolDirty)
	}

	// Frame 2: In-place patch of middle segment (same size <= cap).
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.HasExplicitDamage = true
	txn.DamageRects = append(txn.DamageRects, geom.RectF{X: 10, Y: 40, W: 50, H: 20})
	enc.BeginScene(txn, false)
	encodeSeg(102, 10, 40, 40, 20, 2, [4]float32{1, 1, 0, 1})
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, 2*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 2 step failed: rendered=%v err=%v", rendered, err)
	}
	if ws.FullPoolDirty || ws.StoreVersion != 2 || len(ws.DirtyItemRanges) != 1 {
		t.Fatalf("expected in-place patch: fullDirty=%v ver=%d ranges=%v", ws.FullPoolDirty, ws.StoreVersion, ws.DirtyItemRanges)
	}
	if ws.DirtyItemRanges[0] != (scene.PoolRange{Start: 2, Count: 2}) {
		t.Fatalf("unexpected dirty item range: %+v", ws.DirtyItemRanges[0])
	}
	if ws.Items[2].Color0 != ([4]float32{1, 1, 0, 1}) {
		t.Fatalf("in-place color patch failed: %+v", ws.Items[2].Color0)
	}

	// Frame 3: Overflow middle segment (2 -> 3 items) preserves prefix [101], re-materializes [102, 103]
	// with headroom (cap -> 6), and does NOT set FullPoolDirty! Frame 4 (3 -> 4 items) stays in-place.
	txn = surf.BeginScene()
	txn.Gen = 3
	txn.FullDamage = true
	enc.BeginScene(txn, false)
	encodeSeg(102, 10, 40, 40, 20, 3, [4]float32{0.5, 0.5, 1, 1})
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, 3*time.Millisecond)
	if ws.FullPoolDirty || len(ws.Items) < 7 || len(ws.DirtyItemRanges) == 0 || ws.DirtyItemRanges[0].Start != 2 {
		t.Fatalf("expected prefix-preserving materialize with headroom: fullDirty=%v len=%d ranges=%+v", ws.FullPoolDirty, len(ws.Items), ws.DirtyItemRanges)
	}

	txn = surf.BeginScene()
	txn.Gen = 4
	txn.HasExplicitDamage = true
	txn.DamageRects = append(txn.DamageRects, geom.RectF{X: 10, Y: 40, W: 60, H: 20})
	enc.BeginScene(txn, false)
	encodeSeg(102, 10, 40, 40, 20, 4, [4]float32{0.2, 0.8, 0.3, 1})
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, 4*time.Millisecond)
	if ws.FullPoolDirty {
		t.Fatalf("expected Frame 4 to stay in-place using headroom, got FullPoolDirty=true")
	}

	// Frame 5: Reorder & Delete without re-encoding segments 103 and 101.
	txn = surf.BeginScene()
	txn.Gen = 5
	txn.FullDamage = true
	txn.Order = append(txn.Order, OrderEntry{ID: 103, BaseClip: scene.ClipNone}, OrderEntry{ID: 101, BaseClip: scene.ClipNone})
	txn.Deletes = append(txn.Deletes, 102)
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, 5*time.Millisecond)
	if len(ws.Items) != 4 || ws.Items[0].Geom[0] != 10 || ws.Items[0].Geom[1] != 70 || ws.Items[2].Geom[1] != 10 {
		t.Fatalf("reorder/delete materialize mismatch: items=%d firstGeom=%v thirdGeom=%v", len(ws.Items), ws.Items[0].Geom, ws.Items[2].Geom)
	}

	// Warm zero-alloc check for direct-to-store in-place encode + Apply.
	var gen uint64 = 6
	doStep := func() {
		gen++
		tx := surf.BeginScene()
		tx.Gen = gen
		tx.HasExplicitDamage = true
		tx.DamageRects = append(tx.DamageRects, geom.RectF{X: 10, Y: 10, W: 40, H: 20})
		enc.BeginScene(tx, false)
		encodeSeg(101, 10, 10, 40, 20, 2, [4]float32{0.9, 0.1, 0.1, 1})
		enc.EndScene()
		surf.store.Apply(tx, &surf.workScene, &surf.sceneMeta, surf.hitIdx, surf.access, &surf.dirty)
	}
	doStep()
	allocs := testing.AllocsPerRun(20, doStep)
	if allocs > 0 {
		t.Fatalf("expected 0 allocs on warm direct-to-store SceneStore.Apply, got %v", allocs)
	}
}

func TestSceneStoreHeightOnlyRectGeometricDamage(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()
	scrollCh := surf.CreateChannel(ChanScroll, 0)
	surf.ConfigureScroll(scrollCh, motion.ScrollSpec{MaxOffset: 30000, ViewportSize: 600})

	commitDocCard := func(gen uint64, w, h float32, color [4]float32, full bool) {
		txn := surf.BeginScene()
		txn.Gen = gen
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
		txn.FullReplace = full
		txn.FullDamage = full
		txn.HasExplicitDamage = true
		enc.BeginScene(txn, true)
		xf := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, true)
		enc.ResetOpenSegmentBase()
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			Channel:       scrollCh,
			TargetSlot:    uint32(xf),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0},
			AxisY:         -1,
			Bounds:        geom.RectF{W: 800, H: 600},
		})
		// Static header rect + dynamic bordered rounded doc card rect.
		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 800, H: 40}, [4]float32{}, [4]float32{0.9, 0.9, 0.9, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.FillRectBorder(geom.RectF{X: 40, Y: 20, W: float64(w), H: float64(h)}, [4]float32{12, 12, 12, 12}, color, 1, [4]float32{0.8, 0.8, 0.8, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopTransform()
		enc.CommitSegment(201, 0, 0, false, false, nil)
		txn.Order = append(txn.Order, OrderEntry{ID: 201, BaseXF: xf, BaseClip: scene.ClipNone})
		enc.EndScene()
		surf.CommitScene(txn)
	}

	commitDocCard(1, 300, 20000, [4]float32{1, 1, 1, 1}, true)
	_, _ = surf.StepFrame(0, time.Millisecond)

	// Scroll to midpoint (ty = -10000), settle once.
	surf.SetChannel(scrollCh, 10000)
	_, _ = surf.StepFrame(0, 2*time.Millisecond)
	surf.dirty.CommitAndResolve(0, nil)

	// Grow card height by 22 DIP while scrolled at 10000: bottom edge is at y=20020-10000 > 600 (offscreen) -> 0 visible damage.
	commitDocCard(2, 300, 20022, [4]float32{1, 1, 1, 1}, false)
	_, _ = surf.StepFrame(0, 3*time.Millisecond)
	if len(surf.WorkScene().DirtyRects) != 0 {
		t.Fatalf("expected offscreen height growth under scroll transform to produce 0 DirtyRects, got %+v", surf.WorkScene().DirtyRects)
	}

	// Scroll near bottom so bottom edge (y=20022 -> screen y=422) IS on screen, then grow height 20022 -> 20044.
	surf.SetChannel(scrollCh, 19600)
	_, _ = surf.StepFrame(0, 4*time.Millisecond)
	surf.dirty.CommitAndResolve(0, nil)

	commitDocCard(3, 300, 20044, [4]float32{1, 1, 1, 1}, false)
	_, _ = surf.StepFrame(0, 5*time.Millisecond)
	drs := surf.WorkScene().DirtyRects
	if len(drs) != 1 || drs[0].H >= 80 || drs[0].Y < 380 || drs[0].Y > 460 {
		t.Fatalf("expected narrow bottom edge strip around screen y=442, got %+v", drs)
	}

	// Changing width damages full visible clipped card (H ~ 464, < 55% viewport area).
	commitDocCard(4, 280, 20044, [4]float32{1, 1, 1, 1}, false)
	_, _ = surf.StepFrame(0, 6*time.Millisecond)
	drs = surf.WorkScene().DirtyRects
	if len(drs) == 0 || drs[0].H < 400 {
		t.Fatalf("expected width change to damage full visible card, got %+v", drs)
	}
}

func TestSceneStorePrefixMaterializeTailAppendAndTruncate(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()

	encodeSeg := func(id SegmentID, x, y, w, h float32, nRects int, color [4]float32) {
		for i := range nRects {
			enc.FillRect(geom.RectF{X: float64(x + float32(i*4)), Y: float64(y), W: float64(w), H: float64(h)}, [4]float32{}, color, 0, scene.KindRect, scene.BucketUnified)
		}
		enc.CommitSegment(id, x, y, false, false, nil)
	}

	// Base scene: segments 10 (5 items) and 20 (3 items).
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	enc.BeginScene(txn, true)
	encodeSeg(10, 0, 0, 20, 20, 5, [4]float32{1, 0, 0, 1})
	encodeSeg(20, 0, 30, 20, 20, 3, [4]float32{0, 1, 0, 1})
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 1 failed: %v", err)
	}
	ws := surf.WorkScene()
	if len(ws.Items) != 8 || !ws.FullPoolDirty {
		t.Fatalf("frame 1: len=%d fullDirty=%v", len(ws.Items), ws.FullPoolDirty)
	}

	// Tail append (portal mount) + in-place prefix patch on segment 10.
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.HasExplicitDamage = true
	txn.DamageRects = append(txn.DamageRects, geom.RectF{X: 100, Y: 100, W: 60, H: 40})
	txn.Order = append(txn.Order, OrderEntry{ID: 10, BaseClip: scene.ClipNone}, OrderEntry{ID: 20, BaseClip: scene.ClipNone}, OrderEntry{ID: 30, BaseClip: scene.ClipNone})
	enc.BeginScene(txn, false)
	encodeSeg(10, 0, 0, 20, 20, 5, [4]float32{0.5, 0.5, 0.5, 1})
	encodeSeg(30, 100, 100, 30, 30, 2, [4]float32{0, 0, 1, 1})
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, 2*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 2 failed: %v", err)
	}
	if ws.FullPoolDirty || len(ws.Items) != 10 {
		t.Fatalf("expected tail append without FullPoolDirty: fullDirty=%v len=%d", ws.FullPoolDirty, len(ws.Items))
	}
	if ws.Items[0].Color0 != ([4]float32{0.5, 0.5, 0.5, 1}) || ws.Items[8].Color0 != ([4]float32{0, 0, 1, 1}) {
		t.Fatalf("unexpected item colors after prefix patch + tail append: %+v %+v", ws.Items[0].Color0, ws.Items[8].Color0)
	}

	// Tail truncate (portal unmount) truncates back to 8 items, marks FullPoolDirty for L0 pool shrink sync, and marks old tail damage.
	surf.dirty.CommitAndResolve(0, nil)
	txn = surf.BeginScene()
	txn.Gen = 3
	txn.HasExplicitDamage = true
	txn.Deletes = append(txn.Deletes, 30)
	txn.Order = append(txn.Order, OrderEntry{ID: 10, BaseClip: scene.ClipNone}, OrderEntry{ID: 20, BaseClip: scene.ClipNone})
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, 3*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 3 failed: %v", err)
	}
	if !ws.FullPoolDirty || len(ws.Items) != 8 || len(ws.DirtyRects) == 0 {
		t.Fatalf("expected tail truncate with FullPoolDirty and tail damage: fullDirty=%v len=%d dmg=%+v", ws.FullPoolDirty, len(ws.Items), ws.DirtyRects)
	}
}

func TestSceneStoreMidOrderGrowthExactDamageAndInPlaceResize(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()
	encodeSeg := func(id SegmentID, x, y float32, nItems int, col [4]float32, localDmg []geom.RectF) {
		for i := range nItems {
			enc.FillRect(geom.RectF{X: float64(x + float32(i)*12), Y: float64(y), W: 10, H: 10}, [4]float32{}, col, 0, scene.KindRect, scene.BucketUnified)
		}
		enc.CommitSegment(id, x, y, false, false, localDmg)
	}

	// Frame 1: Seg10 (left), Seg20 (middle chart), Seg30 (right untouched table at X=600).
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}, {ID: 30, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, true)
	encodeSeg(10, 10, 10, 1, [4]float32{1, 0, 0, 1}, nil)
	encodeSeg(20, 100, 100, 2, [4]float32{0, 1, 0, 1}, nil)
	encodeSeg(30, 600, 400, 3, [4]float32{0, 0, 1, 1}, nil)
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 1 failed: %v", err)
	}

	// Frame 2: Middle Seg20 grows from 2 -> 4 items; Seg30 is re-emitted unchanged
	// (identical items/bounds, simulating flushChrome on unchanged trailing chrome).
	// Only Seg20's bounds should be marked dirty; Seg30 at X=600 must NOT be damaged.
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.HasExplicitDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}, {ID: 30, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, false)
	encodeSeg(20, 100, 100, 4, [4]float32{0, 1, 0, 1}, []geom.RectF{{X: 100, Y: 100, W: 50, H: 10}})
	encodeSeg(30, 600, 400, 3, [4]float32{0, 0, 1, 1}, nil)
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, 2*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 2 failed: %v", err)
	}
	ws := surf.WorkScene()
	if len(ws.DirtyRects) == 0 {
		t.Fatal("frame 2 expected partial dirty rects on WorkScene, got none")
	}
	for _, r := range ws.DirtyRects {
		if r.X >= 500 || r.Y >= 300 {
			t.Fatalf("untouched trailing Seg30 falsely marked dirty: %+v (all=%+v)", r, ws.DirtyRects)
		}
	}

	// Frame 3: In-place patch with new LayoutWidth/LayoutHeight updates WorkScene layout dims.
	txn = surf.BeginScene()
	txn.Gen = 3
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 1024, 720, 1
	txn.HasExplicitDamage = true
	enc.BeginScene(txn, false)
	encodeSeg(10, 10, 10, 1, [4]float32{0.5, 0.5, 0.5, 1}, []geom.RectF{{X: 10, Y: 10, W: 10, H: 10}})
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, 3*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 3 failed: %v", err)
	}
	if ws.LayoutWidth != 1024 || ws.LayoutHeight != 720 {
		t.Fatalf("in-place fast path failed to update WorkScene layout dims: got %.0fx%.0f, want 1024x720", ws.LayoutWidth, ws.LayoutHeight)
	}
}

func TestRebaseSegBindBorderColorAfterDynamicTextHeadroom(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()

	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	txn.Order = []OrderEntry{{ID: 1, BaseClip: scene.ClipNone}, {ID: 2, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, true)

	// Seg 1 is Dynamic (gets 2x headroom on Items) and emits a KindGlyphRun item at local index 0.
	mIdx := enc.ResolveGlyphMetric(scene.GlyphMetric{W: 10, H: 16})
	enc.EmitGlyphRun([]scene.GlyphPosInput{{X: 0, Y: 0, MetricIdx: mIdx}}, 20, 20, [4]float32{1, 1, 1, 1}, 0, scene.BucketUnified)
	enc.FillRect(geom.RectF{X: 20, Y: 40, W: 20, H: 20}, [4]float32{}, [4]float32{0.2, 0.2, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(1, 20, 20, false, true, nil)

	// Seg 2 starts at pool item index > 2 because Seg 1 received headroom slack.
	// Its border rect is at Seg 2 local index 0, with a TargetBorderColor hover bind.
	borderIt := enc.FillRectBorderFlags(geom.RectF{X: 100, Y: 20, W: 40, H: 40}, [4]float32{}, [4]float32{}, 2, [4]float32{0.1, 0.1, 0.1, 1}, 0, scene.KindRect, 0, scene.BucketUnified)
	enc.BindChannel(ChannelBind{
		TargetKind:      TargetBorderColor,
		EventMask:       EventHover,
		NodeID:          200,
		NodeGen:         1,
		ItemSlot:        borderIt.Slot,
		FromColor:       [4]float32{0.1, 0.1, 0.1, 1},
		ToColor:         [4]float32{0.2, 0.8, 0.3, 1},
		SpringStiffness: 0, // instant snap
		Bounds:          geom.RectF{X: 100, Y: 20, W: 40, H: 40},
	})
	enc.CommitSegment(2, 100, 20, false, false, nil)
	enc.EndScene()

	surf.CommitScene(txn)
	if _, err := surf.StepFrame(0, time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}

	// Trigger hover on NodeID 200 and advance one frame so TargetBorderColor mutates target item.
	surf.bank.SetInteractiveStateMeta(surf.curMeta, InteractiveState{HoveredChain: []uint64{200}})
	if _, err := surf.StepFrame(16*time.Millisecond, 17*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	ws := surf.WorkScene()
	if gotScale := ws.Items[0].Param[2]; math.Abs(float64(gotScale-1.0)) > 1e-6 {
		t.Fatalf("Seg 1 KindGlyphRun Param[2] overwritten by unrebased TargetBorderColor: got %v, want 1.0", gotScale)
	}
	seg2 := surf.store.byID[2]
	if seg2 == nil || int(seg2.itemStart) >= len(ws.Items) {
		t.Fatalf("missing seg2 in WorkScene: %+v", seg2)
	}
	if p := ws.Items[seg2.itemStart].Param; math.Abs(float64(p[2]-0.8)) > 1e-3 {
		t.Fatalf("Seg 2 TargetBorderColor not applied to rebased ItemSlot %d: Param=%+v", seg2.itemStart, p)
	}
}

func TestSceneStoreSharedXFsChangeEmitsOldAndNewDamage(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()

	commitAt := func(gen uint64, tx, ty float32, full bool) {
		txn := surf.BeginScene()
		txn.Gen = gen
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
		txn.FullReplace = full
		txn.FullDamage = full
		txn.HasExplicitDamage = true
		enc.BeginScene(txn, true)
		xf := enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, tx, ty}, false)
		enc.ResetOpenSegmentBase()
		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 40, H: 20}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.PopTransform()
		enc.EndScene()
		txn.Order = []OrderEntry{{ID: 1, BaseXF: xf, BaseClip: scene.ClipNone}}
		surf.CommitScene(txn)
	}

	commitAt(1, 20, 20, true)
	if _, err := surf.StepFrame(0, time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}
	// Move shared XF #1 from (20,20) to (220,180) with identical segment items.
	commitAt(2, 220, 180, false)
	if _, err := surf.StepFrame(0, 2*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	ws := surf.WorkScene()
	if len(ws.DirtyRects) == 0 {
		t.Fatal("expected dirty rects when shared transform moved")
	}
	coversPoint := func(x, y float64) bool {
		for _, r := range ws.DirtyRects {
			if x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H {
				return true
			}
		}
		return false
	}
	if !coversPoint(30, 30) || !coversPoint(240, 190) {
		t.Fatalf("shared XF change must cover both old (30,30) and new (240,190) bounds: DirtyRects=%+v", ws.DirtyRects)
	}
}

func TestSurfaceCompositorAndOverlayProjectionAndEmptyClear(t *testing.T) {
	mr := &mockRenderer{bufferAge: 1}
	surf := NewSurface(mr, 800, 600, 1)
	var gotComp [][]scene.CompositorLayer
	var gotOv [][]scene.DriverOverlayLayer
	surf.AttachConn(&content.Conn{
		Surface: &mockDriverSurface{},
		SyncCompositor: func(l []scene.CompositorLayer) bool {
			cp := append([]scene.CompositorLayer(nil), l...)
			gotComp = append(gotComp, cp)
			return true
		},
		SyncOverlays: func(l []scene.DriverOverlayLayer) bool {
			cp := append([]scene.DriverOverlayLayer(nil), l...)
			gotOv = append(gotOv, cp)
			return true
		},
	})

	scrollCh := surf.CreateChannel(ChanScroll, 0)
	surf.ConfigureScroll(scrollCh, motion.ScrollSpec{MaxOffset: 1000, ViewportSize: 600})
	enc := NewEncoder()

	// Frame 1: Promoted compositor layer + driver overlay under a live scroll transform.
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace, txn.FullDamage = true, true
	enc.BeginScene(txn, true)
	sxf := enc.PushLocalTransform2D(scene.IdentityTransform(), false)
	enc.ResetOpenSegmentBase()
	enc.BindChannel(ChannelBind{
		TargetKind: TargetTransform2D, ChannelY: scrollCh, TargetSlot: uint32(sxf),
		BaseTransform: scene.IdentityTransform(), AxisY: -1, Bounds: geom.RectF{W: 800, H: 600},
	})
	enc.AddCompositorLayer(scene.CompositorLayer{
		ID: 1, Kind: scene.CompositorVibrancy, Flags: scene.CompositorFlagClipped,
		Rect: geom.RectF{X: 10, Y: 200, W: 120, H: 40},
		Clip: geom.RectF{X: 0, Y: 100, W: 200, H: 200},
	})
	enc.AddOverlayLayer(scene.OverlayLayer{
		ID: 3, Rect: geom.RectF{X: 15, Y: 250, W: 80, H: 30},
		Clip: geom.RectF{X: 0, Y: 100, W: 200, H: 250},
	})
	enc.AddDriverOverlay(scene.DriverOverlayLayer{
		ID: 2, Rect: geom.RectF{X: 20, Y: 300, W: 50, H: 30},
		HasClip: true, ClipRect: geom.RectF{X: 0, Y: 100, W: 200, H: 300},
	})
	enc.FillRect(geom.RectF{X: 10, Y: 200, W: 120, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.PopTransform()
	enc.EndScene()
	txn.Order = []OrderEntry{{ID: 1, BaseXF: sxf, BaseClip: scene.ClipNone}}
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(8*time.Millisecond, 8*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 1 failed: rendered=%v err=%v", rendered, err)
	}
	if len(gotComp) != 1 || len(gotComp[0]) != 1 || gotComp[0][0].Rect.Y != 200 {
		t.Fatalf("frame 1 compositor sync unexpected: %+v", gotComp)
	}
	if len(gotOv) != 1 || len(gotOv[0]) != 1 || gotOv[0][0].Rect.Y != 300 {
		t.Fatalf("frame 1 overlay sync unexpected: %+v", gotOv)
	}

	// Frame 2: Scroll down 75px in L1 (no L2 commit!) -> both OS layers must re-project through live TransformBuf.
	surf.SetChannel(scrollCh, 75)
	if rendered, err := surf.StepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 2 scroll failed: rendered=%v err=%v", rendered, err)
	}
	if len(gotComp) != 2 || math.Abs(gotComp[1][0].Rect.Y-125) > 0.5 || math.Abs(gotComp[1][0].Clip.Y-25) > 0.5 {
		t.Fatalf("frame 2 compositor layer did not project through live scroll transform: %+v", gotComp[len(gotComp)-1])
	}
	if len(gotOv) != 2 || math.Abs(gotOv[1][0].Rect.Y-225) > 0.5 || math.Abs(gotOv[1][0].ClipRect.Y-25) > 0.5 {
		t.Fatalf("frame 2 overlay layer did not project through live scroll transform: %+v", gotOv[len(gotOv)-1])
	}
	ws := surf.WorkScene()
	if len(ws.OverlayLayers) != 1 || math.Abs(ws.OverlayLayers[0].Rect.Y-175) > 0.5 || math.Abs(ws.OverlayLayers[0].Clip.Y-25) > 0.5 {
		t.Fatalf("frame 2 WorkScene.OverlayLayers did not project through live scroll transform: %+v", ws.OverlayLayers)
	}

	// Verify PoolEpoch & DirtyTransformRanges were emitted for the L1 scroll transform write.
	if ws.DirtyTracked != scene.DirtyTrackAll || ws.PoolEpoch == 0 || len(ws.DirtyTransformRanges) == 0 {
		t.Fatalf("expected DirtyTransformRanges on L1 scroll transform mutation: tracked=%d epoch=%d ranges=%+v", ws.DirtyTracked, ws.PoolEpoch, ws.DirtyTransformRanges)
	}

	// Frame 3: Commit with 0 promoted OS layers -> must call SyncCompositor(nil) and SyncOverlays(nil) to tear down stale OS layers!
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.HasExplicitDamage = true
	enc.BeginScene(txn, true)
	enc.FillRect(geom.RectF{X: 10, Y: 200, W: 120, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	txn.Order = []OrderEntry{{ID: 1, BaseXF: 0, BaseClip: scene.ClipNone}}
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 3 clear failed: rendered=%v err=%v", rendered, err)
	}
	if len(gotComp) != 3 || len(gotComp[2]) != 0 {
		t.Fatalf("expected SyncCompositor(nil) when layers become empty, got %+v", gotComp)
	}
	if len(gotOv) != 3 || len(gotOv[2]) != 0 {
		t.Fatalf("expected SyncOverlays(nil) when overlays become empty, got %+v", gotOv)
	}
}

func TestStoreSharedXFInPlacePatchAndL1ClearsFullPoolDirty(t *testing.T) {
	mr := &mockRenderer{bufferAge: 1}
	surf := NewSurface(mr, 800, 600, 1)
	enc := NewEncoder()
	ch := surf.CreateChannel(ChanSpring, 0)

	commit := func(gen uint64, tx float32, full bool) {
		txn := surf.BeginScene()
		txn.Gen = gen
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
		txn.FullReplace, txn.FullDamage, txn.HasExplicitDamage = full, full, true
		enc.BeginScene(txn, true)
		// Static background rect on root XF 0.
		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 800, H: 600}, [4]float32{}, [4]float32{0.1, 0.1, 0.1, 1}, 0, scene.KindRect, scene.BucketUnified)
		// Moving box on shared XF 1.
		xf := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, tx, 0}, false)
		enc.BindChannel(ChannelBind{TargetKind: TargetTransform2D, Channel: ch, TargetSlot: uint32(xf), BaseTransform: scene.Transform2D{1, 0, 0, 1, tx, 0}, AxisX: 1, Bounds: geom.RectF{X: 10, Y: 10, W: 40, H: 20}})
		enc.FillRect(geom.RectF{X: 10, Y: 10, W: 40, H: 20}, [4]float32{}, [4]float32{0.2, 0.6, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopTransform()
		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.EndScene()
		txn.Order = []OrderEntry{{ID: 1, BaseXF: 0, BaseClip: scene.ClipNone}}
		surf.CommitScene(txn)
	}

	commit(1, 0, true)
	if rendered, err := surf.StepFrame(8*time.Millisecond, 8*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 1 failed: rendered=%v err=%v", rendered, err)
	}
	if !surf.WorkScene().FullPoolDirty {
		t.Fatal("expected FullPoolDirty=true on initial frame 1")
	}

	// Frame 2: L1-only channel mutation must clear FullPoolDirty so GPU backends do not re-upload all pools.
	surf.SetChannel(ch, 5)
	if rendered, err := surf.StepFrame(8*time.Millisecond, 16*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 2 failed: rendered=%v err=%v", rendered, err)
	}
	if surf.WorkScene().FullPoolDirty {
		t.Fatal("L1-only StepFrame must clear FullPoolDirty")
	}

	// Frame 3: L2 commit mutating only shared XF 1 value (same XF count & order) must stay in-place without FullPoolDirty or full-screen damage.
	commit(2, 60, false)
	if rendered, err := surf.StepFrame(8*time.Millisecond, 24*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 3 failed: rendered=%v err=%v", rendered, err)
	}
	ws := surf.WorkScene()
	if ws.FullPoolDirty {
		t.Fatal("in-place shared XF value change must not set FullPoolDirty")
	}
	if len(ws.DirtyTransformRanges) == 0 {
		t.Fatal("expected DirtyTransformRanges for in-place shared XF update")
	}
	if len(ws.DirtyRects) == 0 {
		t.Fatal("expected bounded partial DirtyRects, got full redraw")
	}
	for _, r := range ws.DirtyRects {
		if r.W > 200 || r.H > 100 {
			t.Fatalf("untouched 800x600 sibling should not be damaged by XF 1 move: DirtyRects=%+v", ws.DirtyRects)
		}
	}
}

func TestStoreInPlaceSceneFlagsPreservedAcrossPartialMaterialize(t *testing.T) {
	st := &SceneStore{}
	enc := NewEncoder()
	work := &scene.GPUScene{}
	meta := &SceneMeta{}

	emitPrefix := func(txn *SceneTxn, withImage, withCustom bool) {
		enc.FillRect(geom.RectF{X: 10, Y: 10, W: 100, H: 140}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		if withImage {
			enc.EmitItem(scene.KindImage, 0, 0, 0, [4]float32{10, 10, 100, 140}, [4]float32{1, 1, 1, 1}, [4]float32{0, 0, 1, 1}, 0, [4]float32{10, 10, 110, 150}, scene.BucketUnified)
		}
		if withCustom {
			enc.EmitItem(scene.KindCustom, 0, 0, 0, [4]float32{10, 10, 100, 140}, [4]float32{1, 1, 1, 1}, [4]float32{}, 0, [4]float32{10, 10, 110, 150}, scene.BucketUnified)
		}
		// dynamic=true gives seg 1 itemCap headroom so adding/removing items patches in-place.
		enc.CommitSegment(1, 0, 0, false, true, nil)
	}

	emitTail := func(id SegmentID, itemCount int) {
		for i := range itemCount {
			y := float64(200 + i*20)
			enc.FillRect(geom.RectF{X: 10, Y: y, W: 80, H: 16}, [4]float32{}, [4]float32{0.5, 0.5, 0.5, 1}, 0, scene.KindRect, scene.BucketUnified)
		}
		enc.CommitSegment(id, 0, 0, false, false, nil)
	}

	apply := func(gen uint64, full bool, order []OrderEntry, build func(txn *SceneTxn)) CommitResult {
		txn := st.BeginTxn(nil)
		txn.Gen = gen
		txn.LayoutWidth = 800
		txn.LayoutHeight = 600
		txn.Scale = 1
		txn.FullReplace = full
		txn.FullDamage = full
		txn.HasExplicitDamage = true
		txn.Order = order
		enc.BeginScene(txn, true)
		build(txn)
		enc.EndScene()
		return st.Apply(txn, work, meta, nil, nil, nil)
	}

	order12 := []OrderEntry{
		{ID: 1, BaseXF: 0, BaseClip: scene.ClipNone},
		{ID: 2, BaseXF: 0, BaseClip: scene.ClipNone},
	}

	// Frame 1: Initial materialize. Seg 1 has 1 rect (dynamic headroom -> itemCap >= 4), seg 2 has 1 rect.
	res := apply(1, true, order12, func(txn *SceneTxn) {
		emitPrefix(txn, false, false)
		emitTail(2, 1)
	})
	if !res.FullMaterialize {
		t.Fatal("frame 1: expected FullMaterialize")
	}
	if work.SceneFlags&(scene.SceneFlagHasImages|scene.SceneFlagHasCustom) != 0 {
		t.Fatalf("frame 1: expected no image/custom flags, got %#x", work.SceneFlags)
	}
	if st.byID[1].itemCap < 3 {
		t.Fatalf("frame 1: expected seg 1 headroom itemCap >= 3, got %d", st.byID[1].itemCap)
	}

	// (a) Frame 2: Pure in-place patch adds KindImage to seg 1.
	res = apply(2, false, nil, func(txn *SceneTxn) {
		emitPrefix(txn, true, false)
	})
	if res.FullMaterialize {
		t.Fatal("frame 2: expected pure in-place patch, got FullMaterialize")
	}
	if work.SceneFlags&scene.SceneFlagHasImages == 0 {
		t.Fatalf("frame 2: expected SceneFlagHasImages set after pure in-place add, got %#x", work.SceneFlags)
	}

	// (a) Frame 3: Tail-only partial materializeFrom(prefixLen=1) must preserve seg 1's SceneFlagHasImages.
	res = apply(3, false, order12, func(txn *SceneTxn) {
		emitTail(2, 2)
	})
	if res.FullMaterialize {
		t.Fatal("frame 3: expected partial materialize (prefixLen=1), got FullMaterialize")
	}
	if work.SceneFlags&scene.SceneFlagHasImages == 0 {
		t.Fatalf("frame 3: tail-only materializeFrom clobbered SceneFlagHasImages: got %#x", work.SceneFlags)
	}

	// (a) Frame 4: Pure in-place patch removes the last KindImage from seg 1 -> flag must clear.
	res = apply(4, false, nil, func(txn *SceneTxn) {
		emitPrefix(txn, false, false)
	})
	if res.FullMaterialize {
		t.Fatal("frame 4: expected pure in-place patch, got FullMaterialize")
	}
	if work.SceneFlags&scene.SceneFlagHasImages != 0 {
		t.Fatalf("frame 4: expected SceneFlagHasImages cleared after pure in-place remove, got %#x", work.SceneFlags)
	}

	// (a) Frame 5: Subsequent tail-only materializeFrom(prefixLen=1) must keep SceneFlagHasImages cleared.
	res = apply(5, false, order12, func(txn *SceneTxn) {
		emitTail(2, 6)
	})
	if res.FullMaterialize {
		t.Fatal("frame 5: expected partial materialize (prefixLen=1), got FullMaterialize")
	}
	if work.SceneFlags&scene.SceneFlagHasImages != 0 {
		t.Fatalf("frame 5: stale endSceneFlags resurrected SceneFlagHasImages: got %#x", work.SceneFlags)
	}

	// (b) Frame 6: Same-txn in-place prefix patch adding KindImage+KindCustom + tail-only materializeFrom(prefixLen=1).
	order123 := append(append([]OrderEntry{}, order12...), OrderEntry{ID: 3, BaseXF: 0, BaseClip: scene.ClipNone})
	res = apply(6, false, order123, func(txn *SceneTxn) {
		emitPrefix(txn, true, true)
		emitTail(3, 1)
	})
	if res.FullMaterialize {
		t.Fatal("frame 6: expected partial materialize (prefixLen=1), got FullMaterialize")
	}
	wantBoth := scene.SceneFlagHasImages | scene.SceneFlagHasCustom
	if work.SceneFlags&wantBoth != wantBoth {
		t.Fatalf("frame 6: same-txn prefix patch + tail materialize lost flags: got %#x, want bits %#x", work.SceneFlags, wantBoth)
	}

	// (b) Frame 7: Same-txn in-place prefix patch removing KindImage+KindCustom + tail-only materializeFrom(prefixLen=1).
	order1234 := append(append([]OrderEntry{}, order123...), OrderEntry{ID: 4, BaseXF: 0, BaseClip: scene.ClipNone})
	res = apply(7, false, order1234, func(txn *SceneTxn) {
		emitPrefix(txn, false, false)
		emitTail(4, 1)
	})
	if res.FullMaterialize {
		t.Fatal("frame 7: expected partial materialize (prefixLen=1), got FullMaterialize")
	}
	if work.SceneFlags&wantBoth != 0 {
		t.Fatalf("frame 7: same-txn prefix remove + tail materialize failed to clear flags: got %#x", work.SceneFlags)
	}
}

func TestCompositorLayerClipProjectsThroughClipTransformNotNodeTransform(t *testing.T) {
	mr := &mockRenderer{bufferAge: 1}
	surf := NewSurface(mr, 800, 600, 1)
	defer surf.Destroy()
	var gotComp []scene.CompositorLayer
	surf.AttachConn(&content.Conn{
		Surface: &mockDriverSurface{},
		SyncCompositor: func(l []scene.CompositorLayer) bool {
			gotComp = append(gotComp[:0], l...)
			return true
		},
	})

	enc := NewEncoder()
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace, txn.FullDamage = true, true
	enc.BeginScene(txn, true)
	// Outer scroll container clip at (10, 20, 200, 150) in root/outer transform (xf=0).
	enc.PushClipRect([4]float32{10, 20, 200, 150}, [4]float32{}, 0)
	// Child MaterialNativeGlass node with its own transform (translate +40, +30).
	nodeXF := enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, 40, 30}, false)
	enc.AddCompositorLayer(scene.CompositorLayer{
		ID:       7,
		Kind:     scene.CompositorVibrancy,
		Material: scene.CompositorMaterialGlassRegular,
		Opacity:  1,
		Rect:     geom.RectF{X: 20, Y: 30, W: 100, H: 40},
		// Deliberately leave CompositorFlagClipped unset (matching ui/emit_node.go when node hasXF).
	})
	enc.FillRect(geom.RectF{X: 20, Y: 30, W: 100, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.PopTransform()
	enc.PopClip()
	enc.EndScene()
	txn.Order = []OrderEntry{{ID: 1, BaseXF: nodeXF, BaseClip: 0}}
	surf.CommitScene(txn)

	if rendered, err := surf.StepFrame(8*time.Millisecond, 8*time.Millisecond); err != nil || !rendered {
		t.Fatalf("StepFrame failed: rendered=%v err=%v", rendered, err)
	}
	if len(gotComp) != 1 {
		t.Fatalf("got %d compositor layers, want 1", len(gotComp))
	}
	cl := gotComp[0]
	// Rect must project through nodeXF (+40, +30) -> (60, 60, 100, 40).
	if cl.Rect != (geom.RectF{X: 60, Y: 60, W: 100, H: 40}) {
		t.Fatalf("compositor Rect = %+v, want {60, 60, 100, 40}", cl.Rect)
	}
	// Clip must stay in outer clip transform (10, 20, 200, 150), NOT shifted by nodeXF!
	if cl.Flags&scene.CompositorFlagClipped == 0 {
		t.Fatal("expected CompositorFlagClipped set from active GPU clip chain")
	}
	if cl.Clip != (geom.RectF{X: 10, Y: 20, W: 200, H: 150}) {
		t.Fatalf("compositor Clip = %+v, want {10, 20, 200, 150} (unshifted by node transform)", cl.Clip)
	}
}
