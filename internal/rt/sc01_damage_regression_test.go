package rt

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
)

type skipCaptureRenderer struct {
	software.Renderer
	skipNext     bool
	bufferAge    uint32
	lastPatches  []scene.PatchRec
	lastEpoch    uint64
	renderCount  int
	lastDirtyLen int
}

func (r *skipCaptureRenderer) BufferAge() uint32 {
	if r.bufferAge > 0 {
		return r.bufferAge
	}
	return r.Renderer.BufferAge()
}

func (r *skipCaptureRenderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	if r.skipNext {
		r.skipNext = false
		return gpu.FrameStats{}, gpu.ErrFrameSkipped
	}
	r.renderCount++
	r.lastEpoch = sc.PoolEpoch
	r.lastPatches = append(r.lastPatches[:0], sc.Patches...)
	r.lastDirtyLen = len(sc.DirtyRects)
	return r.Renderer.Render(sc, plan, res)
}

func TestSC01ErrFrameSkippedPreservesPatchesAndFiltersTailMaterialize(t *testing.T) {
	r := &skipCaptureRenderer{bufferAge: 1}
	surf := NewSurface(r, 800, 600, 1)
	enc := NewEncoder()

	// Frame 1: Seg 10 (prefix, hoverable rect) + Seg 20 (tail, hoverable rect).
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, true)
	it10 := enc.FillRect(geom.RectF{X: 10, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.1, 0.1, 0.1, 1}, 0, scene.KindRect, scene.BucketUnified)
	testBindHoverColor(enc, it10, 100, 1, [4]float32{0.1, 0.1, 0.1, 1}, [4]float32{0.9, 0.2, 0.1, 1}, geom.RectF{X: 10, Y: 10, W: 40, H: 40}, 0, 0)
	enc.CommitSegment(10, 10, 10, false, false, nil)

	it20 := enc.FillRect(geom.RectF{X: 100, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.2, 0.2, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
	testBindHoverColor(enc, it20, 200, 1, [4]float32{0.2, 0.2, 0.2, 1}, [4]float32{0.1, 0.9, 0.2, 1}, geom.RectF{X: 100, Y: 10, W: 40, H: 40}, 0, 0)
	enc.CommitSegment(20, 100, 10, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)
	if rendered, err := surf.StepFrame(0, time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 1 failed: rendered=%v err=%v", rendered, err)
	}
	epochBeforeSkip := r.lastEpoch

	// Frame 2: Trigger instant L1 hover color change on Seg 10 while GPU skips the frame.
	r.skipNext = true
	testSetHoverTarget(surf.ChannelBank(), surf.ActiveMeta(), 100, 1)
	if rendered, err := surf.StepFrame(16*time.Millisecond, 17*time.Millisecond); err != gpu.ErrFrameSkipped || rendered {
		t.Fatalf("expected ErrFrameSkipped on frame 2, got rendered=%v err=%v", rendered, err)
	}
	if len(surf.WorkScene().Patches) == 0 {
		t.Fatal("expected L1 PatchRec to be present after skipped frame")
	}

	// Frame 3: Retry frame without any new changes; PatchRec MUST survive and PoolEpoch MUST advance by 1 (no gap).
	if rendered, err := surf.StepFrame(16*time.Millisecond, 33*time.Millisecond); err != nil || !rendered {
		t.Fatalf("frame 3 retry failed: rendered=%v err=%v", rendered, err)
	}
	if r.lastEpoch != epochBeforeSkip+1 {
		t.Fatalf("expected contiguous PoolEpoch %d across ErrFrameSkipped, got %d", epochBeforeSkip+1, r.lastEpoch)
	}
	foundPrefixPatch := false
	for _, pr := range r.lastPatches {
		if pr.Slot == 0 {
			foundPrefixPatch = true
		}
	}
	if !foundPrefixPatch {
		t.Fatalf("expected L1 PatchRec for slot 0 to be preserved across ErrFrameSkipped, got %+v", r.lastPatches)
	}

	// Now test tail-materialization filtering after ErrFrameSkipped:
	// Hover both Seg 10 (slot 0) and Seg 20 (slot 1) on a skipped frame, then re-materialize tail (Seg 20).
	r.skipNext = true
	surf.ChannelBank().SetInteractiveStateMeta(surf.ActiveMeta(), InteractiveState{HoveredChain: []uint64{100, 200}})
	// Unhover 100 first? Instead toggle 100 off (slot 0 patch) and 200 on (slot 1 patch).
	surf.ChannelBank().SetInteractiveStateMeta(surf.ActiveMeta(), InteractiveState{HoveredChain: []uint64{200}})
	if _, err := surf.StepFrame(16*time.Millisecond, 49*time.Millisecond); err != gpu.ErrFrameSkipped {
		t.Fatalf("expected ErrFrameSkipped on frame 4, got %v", err)
	}
	if len(surf.WorkScene().Patches) < 2 {
		t.Fatalf("expected patches for both prefix and tail slots, got %+v", surf.WorkScene().Patches)
	}

	// CommitScene overflowing Seg 20 (tail materialization with prefixLen == 1, prev.itemEnd == 1).
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.HasExplicitDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, false)
	enc.FillRect(geom.RectF{X: 100, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.3, 0.3, 0.3, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.FillRect(geom.RectF{X: 150, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.4, 0.4, 0.4, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(20, 100, 10, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)

	for _, pr := range surf.WorkScene().Patches {
		if pr.Slot >= 1 {
			t.Fatalf("tail PatchRec slot %d >= prev.itemEnd(1) was not filtered during tail materialization", pr.Slot)
		}
	}
	if len(surf.WorkScene().Patches) == 0 || surf.WorkScene().Patches[0].Slot != 0 {
		t.Fatalf("expected prefix PatchRec slot 0 to survive tail materialization, got %+v", surf.WorkScene().Patches)
	}
}

func TestSC01TailMaterializeBumpsBrushVersionOnlyWhenTailHasBrushes(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()

	encodeGradSeg := func(id SegmentID, c0, c1 [4]float32, extraRects int) {
		b := scene.BrushGPU{
			Color0: c0,
			Color1: c1,
			P0:     [2]float32{0, 0},
			P1:     [2]float32{100, 0},
		}
		bid := enc.AppendBrush(b)
		enc.FillRect(geom.RectF{X: 100, Y: 10, W: 100, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, bid, scene.KindGradient, scene.BucketUnified)
		for i := range extraRects {
			enc.FillRect(geom.RectF{X: float64(210 + i*10), Y: 10, W: 8, H: 8}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		}
		enc.CommitSegment(id, 100, 10, false, false, nil)
	}

	// Frame 1: Seg 10 (plain rect) + Seg 20 (gradient rect).
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, true)
	enc.FillRect(geom.RectF{X: 10, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.5, 0.5, 0.5, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(10, 10, 10, false, false, nil)
	encodeGradSeg(20, [4]float32{1, 0, 0, 1}, [4]float32{0, 0, 1, 1}, 0)
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, time.Millisecond)
	v1 := surf.WorkScene().BrushVersion

	// Frame 2: Overflow Seg 20's Items (0 -> 1 extra rect) while keeping same len(Brushes) == 1 with new colors.
	// Tail materialization (prefixLen == 1) MUST bump BrushVersion!
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.HasExplicitDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, false)
	encodeGradSeg(20, [4]float32{0, 1, 0, 1}, [4]float32{1, 1, 0, 1}, 1)
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, 2*time.Millisecond)
	v2 := surf.WorkScene().BrushVersion
	if v2 <= v1 {
		t.Fatalf("expected tail materialization with gradient to bump BrushVersion: before=%d after=%d", v1, v2)
	}

	// Frame 3: Append a gradient-free Seg 30 in the tail (prefixLen == 2) -> BrushVersion MUST NOT bump.
	txn = surf.BeginScene()
	txn.Gen = 3
	txn.HasExplicitDamage = true
	txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}, {ID: 30, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn, false)
	enc.FillRect(geom.RectF{X: 300, Y: 10, W: 20, H: 20}, [4]float32{}, [4]float32{0.2, 0.2, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(30, 300, 10, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, 3*time.Millisecond)
	if v3 := surf.WorkScene().BrushVersion; v3 != v2 {
		t.Fatalf("expected gradient-free tail materialization to preserve BrushVersion=%d, got %d", v2, v3)
	}
}

func TestSC01RT05TailXFShiftLocalMutationsAndLiveWorkBounds(t *testing.T) {
	t.Run("tail_xf_shift_resolves_pending_local_damage", func(t *testing.T) {
		r := &skipCaptureRenderer{bufferAge: 1}
		surf := NewSurface(r, 800, 600, 1)
		enc := NewEncoder()

		// Frame 1: Seg 10 (no local XF) + Seg 20 (local XF translating +400,+200).
		txn := surf.BeginScene()
		txn.Gen = 1
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
		txn.FullReplace = true
		txn.FullDamage = true
		txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
		enc.BeginScene(txn, true)
		enc.FillRect(geom.RectF{X: 10, Y: 10, W: 20, H: 20}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(10, 0, 0, false, false, nil)

		enc.BeginLeafSegment()
		enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 400, 200}, false)
		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 30, H: 30}, [4]float32{}, [4]float32{0, 1, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopTransform()
		enc.CommitLeafSegment(20, 0, 0, false, false, nil)
		enc.EndScene()
		surf.CommitScene(txn)
		_, _ = surf.StepFrame(0, time.Millisecond)

		// Frame 2: Seg 10 adds a local XF translating (+50,+50) shifting Seg 20's xfOff from 1 -> 2,
		// while Seg 20 edits its rect color under its own local XF (+400,+200).
		txn = surf.BeginScene()
		txn.Gen = 2
		txn.HasExplicitDamage = true
		txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
		enc.BeginScene(txn, false)
		enc.BeginLeafSegment()
		enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 50, 50}, false)
		enc.FillRect(geom.RectF{X: 10, Y: 10, W: 20, H: 20}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopTransform()
		enc.CommitLeafSegment(10, 0, 0, false, false, nil)

		enc.BeginLeafSegment()
		enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 400, 200}, false)
		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 30, H: 30}, [4]float32{}, [4]float32{0, 0, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopTransform()
		enc.CommitLeafSegment(20, 0, 0, false, false, nil)
		enc.EndScene()
		surf.CommitScene(txn)
		_, _ = surf.StepFrame(0, 2*time.Millisecond)

		foundSeg20 := false
		for _, dr := range surf.WorkScene().DirtyRects {
			if dr.X <= 400 && dr.X+dr.W >= 430 && dr.Y <= 200 && dr.Y+dr.H >= 230 {
				foundSeg20 = true
			}
		}
		if !foundSeg20 {
			t.Fatalf("expected Seg 20 damage projected through shifted xfOff (+400,+200), got %+v", surf.WorkScene().DirtyRects)
		}
	})

	t.Run("inplace_local_xf_and_clip_emit_damage_zero_alloc", func(t *testing.T) {
		r := &skipCaptureRenderer{bufferAge: 1}
		surf := NewSurface(r, 800, 600, 1)
		enc := NewEncoder()

		commitLocal := func(gen uint64, tx, clipW float32, full bool) {
			txn := surf.BeginScene()
			txn.Gen = gen
			txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
			txn.FullReplace = full
			txn.FullDamage = full
			txn.HasExplicitDamage = true
			txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
			enc.BeginScene(txn, full)
			// Sibling anchor rect at (10,10) so DirtyRects never falls back to full frame by emptiness.
			enc.FillRect(geom.RectF{X: 10, Y: 10, W: 10, H: 10}, [4]float32{}, [4]float32{float32(gen%2) * 0.5, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.CommitSegment(10, 0, 0, false, false, nil)

			enc.BeginLeafSegment()
			enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, tx, 200}, false)
			enc.PushClipRect([4]float32{0, 0, clipW, 40}, [4]float32{}, 0)
			enc.FillRect(geom.RectF{X: 0, Y: 0, W: 40, H: 40}, [4]float32{}, [4]float32{0, 1, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.PopClip()
			enc.PopTransform()
			enc.CommitLeafSegment(20, 0, 0, false, false, nil)
			enc.EndScene()
			surf.CommitScene(txn)
		}

		commitLocal(1, 300, 20, true)
		_, _ = surf.StepFrame(0, time.Millisecond)

		// Move local XF 300 -> 500 with identical item geometry (in-place path).
		commitLocal(2, 500, 20, false)
		_, _ = surf.StepFrame(0, 2*time.Millisecond)
		var hitOld, hitNew bool
		for _, dr := range surf.WorkScene().DirtyRects {
			if dr.X <= 300 && dr.X+dr.W >= 320 && dr.Y <= 200 && dr.Y+dr.H >= 240 {
				hitOld = true
			}
			if dr.X <= 500 && dr.X+dr.W >= 520 && dr.Y <= 200 && dr.Y+dr.H >= 240 {
				hitNew = true
			}
		}
		if !hitOld || !hitNew {
			t.Fatalf("expected old (x=300) and new (x=500) damage for in-place local XF change, got %+v", surf.WorkScene().DirtyRects)
		}

		// Mutate only local clip width 20 -> 40 (in-place path).
		commitLocal(3, 500, 40, false)
		_, _ = surf.StepFrame(0, 3*time.Millisecond)
		hitClip := false
		for _, dr := range surf.WorkScene().DirtyRects {
			if dr.X <= 500 && dr.X+dr.W >= 540 && dr.Y <= 200 && dr.Y+dr.H >= 240 {
				hitClip = true
			}
		}
		if !hitClip {
			t.Fatalf("expected damage for in-place local Clip change, got %+v", surf.WorkScene().DirtyRects)
		}

		// Warm 0-alloc check on in-place local XF/clip mutation.
		var g uint64 = 10
		allocs := testing.AllocsPerRun(20, func() {
			g++
			tx := surf.BeginScene()
			tx.Gen = g
			tx.HasExplicitDamage = true
			enc.BeginScene(tx, false)
			enc.BeginLeafSegment()
			enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 500 + float32(g%2), 200}, false)
			enc.PushClipRect([4]float32{0, 0, 40, 40}, [4]float32{}, 0)
			enc.FillRect(geom.RectF{X: 0, Y: 0, W: 40, H: 40}, [4]float32{}, [4]float32{0, 1, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.PopClip()
			enc.PopTransform()
			enc.CommitLeafSegment(20, 0, 0, false, false, nil)
			enc.EndScene()
			surf.store.Apply(tx, &surf.workScene, &surf.sceneMeta, surf.hitIdx, surf.access, &surf.dirty)
		})
		if allocs > 0 {
			t.Fatalf("expected 0 allocs on warm in-place local XF/clip edit, got %v", allocs)
		}
	})

	t.Run("live_work_bounds_damaged_on_shrink_and_bails_height_strip", func(t *testing.T) {
		r := &skipCaptureRenderer{bufferAge: 1}
		surf := NewSurface(r, 800, 600, 1)
		enc := NewEncoder()
		hCh := surf.CreateChannel(ChanSpring, 200)

		commitCard := func(gen uint64, h float64, full bool) {
			txn := surf.BeginScene()
			txn.Gen = gen
			txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
			txn.FullReplace = full
			txn.FullDamage = full
			txn.HasExplicitDamage = true
			txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}}
			enc.BeginScene(txn, full)
			it := enc.FillRect(geom.RectF{X: 50, Y: 50, W: 80, H: h}, [4]float32{}, [4]float32{0.3, 0.5, 0.8, 1}, 0, scene.KindRect, scene.BucketUnified)
			if full {
				enc.BindChannel(ChannelBind{
					TargetKind: TargetRectSize,
					ChannelY:   hCh,
					ItemSlot:   it.Slot,
					Bounds:     geom.RectF{X: 50, Y: 50, W: 80, H: h},
				})
			}
			enc.CommitSegment(10, 0, 0, false, false, nil)
			enc.EndScene()
			surf.CommitScene(txn)
		}

		// Static committed height is 40, but TargetRectSize expands live work.Bounds height to 200 (y=50..250).
		commitCard(1, 40, true)
		_, _ = surf.StepFrame(0, time.Millisecond)
		if got := surf.WorkScene().Bounds[0].LY1; got < 249 {
			t.Fatalf("expected live TargetRectSize work.Bounds LY1=250, got %v", got)
		}

		// Now commit static height 40 -> 50 (small static height change, dropping bind):
		// old live area down to y=250 MUST be damaged!
		commitCard(2, 50, false)
		_, _ = surf.StepFrame(0, 2*time.Millisecond)
		coversExpanded := false
		for _, dr := range surf.WorkScene().DirtyRects {
			if dr.X <= 50 && dr.X+dr.W >= 130 && dr.Y <= 50 && dr.Y+dr.H >= 250 {
				coversExpanded = true
			}
		}
		if !coversExpanded {
			t.Fatalf("expected old live expanded work.Bounds [50..250] to be damaged, got %+v", surf.WorkScene().DirtyRects)
		}
	})
}

func TestSC01RT10TargetClipSizeProjectsThroughClipXFNotParentXF(t *testing.T) {
	r := &skipCaptureRenderer{bufferAge: 1}
	surf := NewSurface(r, 800, 600, 1)
	enc := NewEncoder()
	hCh := surf.CreateChannel(ChanSpring, 0)

	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.FullReplace = true
	txn.FullDamage = true
	enc.BeginScene(txn, true)
	// Clip is in root space (XFIdx == 0) with initial height 0, and AxisRect flag set.
	clipIdx := enc.PushClipRect([4]float32{20, 30, 100, 0}, [4]float32{}, uint32(scene.ClipFlagAxisRect))
	// Push a shifted child transform to act as non-zero cb.ParentXF (must NOT be used when cl.XFIdx == 0!).
	childXF := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 500, 400}, false)
	enc.BindChannel(ChannelBind{
		TargetKind: TargetClipSize,
		ChannelY:   hCh,
		TargetSlot: uint32(clipIdx),
		ParentXF:   childXF,
		Bounds:     geom.RectF{X: 20, Y: 30, W: 100, H: 0},
	})
	enc.FillRect(geom.RectF{X: 20, Y: 30, W: 100, H: 200}, [4]float32{}, [4]float32{0.2, 0.6, 0.9, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.PopTransform()
	enc.PopClip()
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, time.Millisecond)

	// Expand clip height 0 -> 200 in root space (y=30..230).
	surf.SetChannel(hCh, 200)
	_, _ = surf.StepFrame(16*time.Millisecond, 17*time.Millisecond)
	drs := surf.WorkScene().DirtyRects
	if len(drs) == 0 {
		t.Fatal("expected TargetClipSize 0->200 to emit damage")
	}
	foundRoot := false
	for _, dr := range drs {
		if dr.X <= 20 && dr.X+dr.W >= 120 && dr.Y <= 30 && dr.Y+dr.H >= 230 {
			foundRoot = true
		}
		if dr.X >= 450 {
			t.Fatalf("TargetClipSize erroneously projected root clip through cb.ParentXF: %+v", drs)
		}
	}
	if !foundRoot {
		t.Fatalf("expected root-space clip damage [20..120, 30..230], got %+v", drs)
	}
	if surf.WorkScene().Clips[clipIdx].Flags&uint32(scene.ClipFlagAxisRect) != 0 {
		t.Fatal("expected dynamic TargetClipSize mutation to clear ClipFlagAxisRect")
	}
}

func TestSC01RT19PillClampedHeightDiffBailsStrip(t *testing.T) {
	oldIt := scene.Item{
		Geom:   [4]float32{20, 100, 120, 36},
		Extra0: 24,
		Kind:   scene.PackItemKind(scene.KindRect, 0, 0),
	}
	newIt := oldIt
	newIt.Geom[3] = 48
	oldB := scene.CullBounds{LX0: 20, LY0: 100, LX1: 140, LY1: 136}
	newB := scene.CullBounds{LX0: 20, LY0: 100, LX1: 140, LY1: 148}
	if _, ok := rectHeightDiffStrip(&oldIt, &newIt, &oldB, &newB); ok {
		t.Fatal("expected rectHeightDiffStrip to bail out when 2*radius > min(oldH, newH)")
	}
}

type bgRecordingHost struct {
	driver.RenderHost
	bgs []driver.Color
}

func (h *bgRecordingHost) SetBackground(c driver.Color) {
	h.bgs = append(h.bgs, c)
}

func (h *bgRecordingHost) SetOpaque(bool) {}

func TestSC01RT20ScaleOnlyResizeDirtyInvalidationAndOpaqueToggle(t *testing.T) {
	r := &skipCaptureRenderer{bufferAge: 1}
	surf := NewSurface(r, 800, 600, 1)
	host := &bgRecordingHost{}
	surf.AttachConn(&content.Conn{Host: host})

	// Commit opaque scene with ClearColor = white.
	enc := NewEncoder()
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
	txn.ClearColor = [4]float32{1, 1, 1, 1}
	txn.Opaque = true
	txn.HasClearState = true
	txn.FullReplace = true
	txn.FullDamage = true
	enc.BeginScene(txn, true)
	enc.FillRect(geom.RectF{X: 10, Y: 10, W: 20, H: 20}, [4]float32{}, [4]float32{0.5, 0.5, 0.5, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)
	_, _ = surf.StepFrame(0, time.Millisecond)

	// Scale-only Resize MUST invalidate DirtyGrid.
	surf.Resize(800, 600, 2)
	_, _, full := surf.Dirty().Resolve(1, nil)
	if !full {
		t.Fatal("expected scale-only Surface.Resize to invalidate DirtyGrid")
	}

	// NaN MarkRect MUST NOT pollute DirtyGrid.
	var dg DirtyGrid
	dg.Resize(800, 600)
	dg.Commit()
	dg.MarkRect(geom.RectF{X: math.NaN(), Y: 0, W: 10, H: 10})
	rects, frac, isFull := dg.Resolve(1, nil)
	if isFull || len(rects) != 0 || math.IsNaN(float64(frac)) {
		t.Fatalf("NaN rect polluted DirtyGrid: rects=%+v frac=%v full=%v", rects, frac, isFull)
	}

	// Non-FullReplace, non-FullDamage CommitScene with HasClearState toggling Opaque true -> false
	// (unchanged ClearColor) MUST update ActiveMeta().Opaque, Host background, and mark full damage.
	surf.Dirty().Commit()
	txn = surf.BeginScene()
	txn.Gen = 2
	txn.ClearColor = [4]float32{1, 1, 1, 1}
	txn.Opaque = false
	txn.HasClearState = true
	txn.HasExplicitDamage = true
	res := surf.CommitScene(txn)
	if !res.AnyChange || surf.ActiveMeta().Opaque {
		t.Fatalf("expected Opaque true->false commit to apply: AnyChange=%v Opaque=%v", res.AnyChange, surf.ActiveMeta().Opaque)
	}
	if _, _, fullAfter := surf.Dirty().Resolve(1, nil); !fullAfter {
		t.Fatal("expected Opaque toggle to mark DirtyGrid full")
	}
	if len(host.bgs) < 2 || host.bgs[len(host.bgs)-1] != (driver.Color{}) {
		t.Fatalf("expected Host.SetBackground to clear opaque bg, got %+v", host.bgs)
	}
}
