package rt

import (
	"math"
	"reflect"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/motion"
)

func hasGoPointer(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.Slice, reflect.Map,
		reflect.Chan, reflect.Func, reflect.Interface, reflect.String:
		return true
	case reflect.Array:
		return hasGoPointer(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if hasGoPointer(t.Field(i).Type) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func TestChannelSlotAndBindArePointerFree(t *testing.T) {
	if hasGoPointer(reflect.TypeFor[channelSlot]()) {
		t.Fatalf("channelSlot must be 100%% Go-pointer-free")
	}
	if hasGoPointer(reflect.TypeFor[ChannelBind]()) {
		t.Fatalf("ChannelBind must be 100%% Go-pointer-free")
	}
}

func TestChannelBankTopologicalExprAndCycleGuard(t *testing.T) {
	bank := NewChannelBank()
	// Create dependent expression BEFORE its inputs to verify topological sorting, not slot order.
	sum := bank.Create(ChanExpr, 0)
	doubled := bank.Create(ChanExpr, 0)
	a := bank.Create(ChanConst, 2)
	c := bank.Create(ChanConst, 5)
	tt := bank.Create(ChanConst, 0.5)
	lerped := bank.Create(ChanExpr, 0)

	bank.SetExpr(sum, ExprAdd, a, c, 0, 0, 0)
	bank.SetExpr(doubled, ExprAdd, sum, sum, 0, 0, 0)
	bank.SetExpr(lerped, ExprLerp, a, doubled, tt, 0, 0)

	bank.StepAll(time.Millisecond*8, false)
	if v, ok := bank.Value(sum); !ok || v != 7 {
		t.Fatalf("sum = %v (ok=%v), want 7", v, ok)
	}
	if v, ok := bank.Value(doubled); !ok || v != 14 {
		t.Fatalf("doubled = %v (ok=%v), want 14", v, ok)
	}
	if v, ok := bank.Value(lerped); !ok || v != 8 {
		t.Fatalf("lerped = %v (ok=%v), want 8", v, ok)
	}

	// Self/mutual cycle must terminate safely without stack overflow.
	x := bank.Create(ChanExpr, 1)
	y := bank.Create(ChanExpr, 2)
	bank.SetExpr(x, ExprAdd, y, 0, 0, 0, 1)
	bank.SetExpr(y, ExprAdd, x, 0, 0, 0, 1)
	bank.StepAll(time.Millisecond*8, false)
}

func TestChannelBankImmediateReleaseRecycleAndABA(t *testing.T) {
	bank := NewChannelBank()
	c1 := bank.Create(ChanConst, 10)
	slot1 := c1.Slot()
	if !bank.Release(c1) {
		t.Fatalf("Release failed")
	}
	if bank.Valid(c1) {
		t.Fatalf("released channel still Valid")
	}
	if bank.Release(c1) {
		t.Fatalf("double Release must return false")
	}

	// Slot recycles immediately on Release with incremented 12-bit generation.
	c2 := bank.Create(ChanConst, 20)
	if c2.Slot() != slot1 {
		t.Fatalf("expected immediately recycled slot %d, got %d", slot1, c2.Slot())
	}
	if c2.Gen() == c1.Gen() {
		t.Fatalf("generation failed to increment on reuse: %d", c2.Gen())
	}
	if bank.Valid(c1) {
		t.Fatalf("stale handle c1 must never pass ABA check")
	}

	// ChanScroll frees and recycles its external scrollIdx immediately on Release.
	sc1 := bank.Create(ChanScroll, 0)
	idx1 := bank.slots[sc1.Slot()].scrollIdx
	if idx1 <= 0 {
		t.Fatalf("expected valid scrollIdx, got %d", idx1)
	}
	if !bank.Release(sc1) {
		t.Fatalf("scroll Release failed")
	}
	sc2 := bank.Create(ChanScroll, 0)
	if idx2 := bank.slots[sc2.Slot()].scrollIdx; idx2 != idx1 {
		t.Fatalf("expected recycled scrollIdx %d, got %d", idx1, idx2)
	}
}

func TestTransientHoverLeasingZeroIdleCostAndRetirement(t *testing.T) {
	const rows = 50000
	bank := NewChannelBank()
	base := [4]float32{0.1, 0.1, 0.1, 1}
	hover := [4]float32{0.3, 0.6, 0.9, 1}
	work, meta := testBuildScene(1, 1280, 800, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		for i := range rows {
			y := float64(i * 24)
			r := geom.RectF{X: 0, Y: y, W: 400, H: 22}
			item := enc.FillRect(r, [4]float32{}, base, 0, scene.KindRect, 0)
			testBindHoverColor(enc, item, uint64(i+1), 1, base, hover, r, 400, 35)
		}
	})
	grid := &DirtyGrid{}
	grid.Resize(1280, 800)

	bank.InstallMeta(meta, work)
	if bank.ActiveInteractiveLeases != 0 {
		t.Fatalf("idle interactive leases = %d, want 0", bank.ActiveInteractiveLeases)
	}

	// Hover row #42.
	if !testSetHoverTarget(bank, meta, 43, 1) {
		t.Fatalf("expected hover target activation")
	}
	if bank.ActiveInteractiveLeases != 1 {
		t.Fatalf("active interactive leases = %d, want 1", bank.ActiveInteractiveLeases)
	}
	for range 30 {
		bank.StepAll(time.Millisecond*8, false)
		mut, _ := bank.applyMetaToScene(meta, work, grid, true)
		if mut > 1 {
			t.Fatalf("unexpected broad mutation count %d for single hovered row", mut)
		}
	}
	if work.Items[42].Color0[2] <= 0.5 {
		t.Fatalf("expected hovered item #42 color blend toward hover, got %v", work.Items[42].Color0)
	}

	// Unhover and settle back -> lease param retires after 3 frames.
	testSetHoverTarget(bank, meta, 0, 0)
	for range 120 {
		active := bank.StepAll(time.Millisecond*8, false)
		bank.applyMetaToScene(meta, work, grid, true)
		if !active && bank.ActiveInteractiveLeases == 0 {
			break
		}
	}
	if bank.ActiveInteractiveLeases != 0 {
		t.Fatalf("expected hover lease to settle and retire, remaining=%d", bank.ActiveInteractiveLeases)
	}
}

func TestTransientHoverInstantSnap(t *testing.T) {
	bank := NewChannelBank()
	base := [4]float32{0.1, 0.1, 0.1, 1}
	hover := [4]float32{0.2, 0.4, 0.9, 1}
	work, meta := testBuildScene(1, 1280, 800, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		r := geom.RectF{X: 0, Y: 0, W: 400, H: 22}
		item := enc.FillRect(r, [4]float32{}, base, 0, scene.KindRect, 0)
		testBindHoverColor(enc, item, 43, 1, base, hover, r, 0, 0)
	})
	grid := &DirtyGrid{}
	grid.Resize(1280, 800)

	bank.InstallMeta(meta, work)
	if !testSetHoverTarget(bank, meta, 43, 1) {
		t.Fatalf("expected instant hover target activation")
	}
	if active := bank.StepAll(time.Millisecond*8, false); active {
		t.Fatalf("expected instant hover snap to require zero ongoing spring steps")
	}
	mut, _ := bank.applyMetaToScene(meta, work, grid, true)
	if mut != 1 {
		t.Fatalf("expected 1 mutation on instant hover, got %d", mut)
	}
	if work.Items[0].Color0 != hover {
		t.Fatalf("expected immediate snap to %v, got %v", hover, work.Items[0].Color0)
	}

	if !testSetHoverTarget(bank, meta, 0, 0) {
		t.Fatalf("expected unhover activation")
	}
	if active := bank.StepAll(time.Millisecond*8, false); active {
		t.Fatalf("expected instant unhover snap to settle immediately")
	}
	mut, _ = bank.applyMetaToScene(meta, work, grid, true)
	if mut != 1 {
		t.Fatalf("expected 1 mutation on instant unhover, got %d", mut)
	}
	if work.Items[0].Color0 != base {
		t.Fatalf("expected immediate snap back to %v, got %v", base, work.Items[0].Color0)
	}
	if bank.ActiveInteractiveLeases != 0 {
		t.Fatalf("expected instant hover lease retired in 1 frame, remaining=%d", bank.ActiveInteractiveLeases)
	}
}

func TestScaleLockHysteresisAndFLIPTransition(t *testing.T) {
	bank := NewChannelBank()
	scaleCh := bank.Create(ChanConst, 0)
	var xf uint16
	work, m1 := testBuildScene(1, 800, 600, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xf = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 10.3, 20}, true)
		r := geom.RectF{X: 10, Y: 20, W: 100, H: 40}
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			Channel:       scaleCh,
			TargetSlot:    uint32(xf),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 10.3, 20},
			HasScale:      true,
			ScaleBase:     2.0,
			ScaleSpan:     1.0,
			Bounds:        r,
		})
		enc.AddAnimNode(AnimNode{
			Key: 99, Flags: AnimFlagPos, TransformSlot: xf, Rect: r, RelRect: r,
		})
	})
	bank.applyMetaToScene(m1, work, nil, true)
	if got := work.Transforms[xf].H[0][0]; got != 2.0 {
		t.Fatalf("initial scale = %v, want 2.0", got)
	}
	if tx := work.Transforms[xf].H[0][3]; math.Abs(float64(tx-10.5)) > 1e-4 {
		t.Fatalf("settled snapped tx = %v, want 10.5", tx)
	}
	// Dynamic scale updates smoothly to exact live value without quantized hysteresis lock.
	bank.Set(scaleCh, 0.4)
	bank.applyMetaToScene(m1, work, nil, true)
	if got := work.Transforms[xf].H[0][0]; math.Abs(float64(got-2.4)) > 1e-4 {
		t.Fatalf("smooth scale = %v, want 2.4", got)
	}
	// During an active spring animation on the channel, SnapText suppresses pixel snapping until settled.
	bank.Animate(scaleCh, 1.0, AnimSpec{Kind: ChanSpring, Spring: motion.SpringSpec{Stiffness: 400, Damping: 35, Mass: 1}})
	bank.StepAll(time.Millisecond*4, false)
	bank.applyMetaToScene(m1, work, nil, true)
	if tx := work.Transforms[xf].H[0][3]; math.Abs(float64(tx-10.3)) > 1e-4 {
		t.Fatalf("animating unsnapped tx = %v, want 10.3", tx)
	}
	for range 240 {
		if !bank.StepAll(time.Millisecond*8, false) {
			break
		}
	}
	bank.applyMetaToScene(m1, work, nil, true)
	if got := work.Transforms[xf].H[0][0]; math.Abs(float64(got-3.0)) > 1e-2 {
		t.Fatalf("settled scale = %v, want 3.0", got)
	}
	if tx := work.Transforms[xf].H[0][3]; math.Abs(float64(tx-10.5)) > 1e-4 {
		t.Fatalf("re-settled snapped tx = %v, want 10.5", tx)
	}

	// Publish second scene moving AnimNode key=99 from X=10 -> X=210.
	var xf2 uint16
	work2, m2 := testBuildScene(2, 800, 600, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xf2 = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 210, 20}, false)
		r := geom.RectF{X: 210, Y: 20, W: 100, H: 40}
		enc.AddAnimNode(AnimNode{
			Key: 99, Flags: AnimFlagPos, TransformSlot: xf2, Rect: r, RelRect: r,
		})
	})
	bank.InstallMeta(m2, work2)
	if bank.ActiveAnimLeaseCount() != 1 {
		t.Fatalf("expected 1 FLIP transition, got %d", bank.ActiveAnimLeaseCount())
	}
	mut, _ := bank.applyMetaToScene(m2, work2, nil, true)
	if mut == 0 || work2.Transforms[xf2].H[0][3] >= 200 {
		t.Fatalf("expected L1 FLIP offset pulling X back toward 10, got tx=%v", work2.Transforms[xf2].H[0][3])
	}

	// Third scene with AnimFlagInstant suppresses FLIP spawn while updating animPrev.
	work3, m3 := testBuildScene(3, 800, 600, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xf3 := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 350, 20}, false)
		r := geom.RectF{X: 350, Y: 20, W: 100, H: 40}
		enc.AddAnimNode(AnimNode{
			Key: 99, Flags: AnimFlagPos | AnimFlagInstant, TransformSlot: xf3, Rect: r, RelRect: r,
		})
	})
	bank.InstallMeta(m3, work3)
	if bank.ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected 0 FLIP transitions when AnimFlagInstant=true, got %d", bank.ActiveAnimLeaseCount())
	}
	if prev, ok := bank.animPrev[99]; !ok || prev.rect.X != 350 {
		t.Fatalf("expected animPrev[99].X updated to 350, got %+v ok=%v", prev, ok)
	}
}

func TestDirtyGridCoalesceAndBufferAgeRing(t *testing.T) {
	var g DirtyGrid
	g.Resize(1600, 1000)
	var rects [16]geom.RectF

	// BufferAge == 0 forces full redraw.
	got, frac, full := g.CommitAndResolve(0, rects[:0])
	if !full || frac != 1.0 || len(got) != 0 {
		t.Fatalf("age=0 got full=%v frac=%v len=%d", full, frac, len(got))
	}

	// Clear history via steady clean frames.
	for range dirtyRingLen {
		_, _, _ = g.CommitAndResolve(1, rects[:0])
	}

	// Dirty one 100x100 cell -> age=2 includes this frame + previous clean frame = single tile.
	g.MarkRect(geom.RectF{X: 110, Y: 110, W: 50, H: 50})
	got, frac, full = g.CommitAndResolve(2, rects[:0])
	if full || len(got) != 1 || frac <= 0 || frac > 0.02 {
		t.Fatalf("expected single dirty tile rect, full=%v len=%d frac=%v", full, len(got), frac)
	}
	// Two distant disjoint damage rects remain separate (<= 4 rects).
	g.MarkRect(geom.RectF{X: 10, Y: 20, W: 40, H: 20})
	g.MarkRect(geom.RectF{X: 800, Y: 600, W: 50, H: 30})
	got, frac, full = g.CommitAndResolve(1, rects[:0])
	if full || len(got) != 2 || frac <= 0 || frac > 0.01 {
		t.Fatalf("expected 2 disjoint rects, full=%v got=%+v frac=%v", full, got, frac)
	}
	// Five disjoint small rects coalesce cleanly down to <= 4 with zero allocs.
	allocs := testing.AllocsPerRun(20, func() {
		for k := range 5 {
			g.MarkRect(geom.RectF{X: float64(k * 200), Y: float64(k * 150), W: 20, H: 20})
		}
		got, frac, full = g.CommitAndResolve(1, rects[:0])
	})
	if full || len(got) != 4 || allocs != 0 {
		t.Fatalf("expected 4 coalesced rects with 0 allocs, full=%v len=%d allocs=%.1f", full, len(got), allocs)
	}
}

func TestSurfaceCadenceAmbientSkipsIdleTicks(t *testing.T) {
	ms := &mockDriverSurface{}
	s := NewSurface(nil, 800, 600, 1)
	defer s.Destroy()
	s.AttachConn(&content.Conn{Surface: ms})
	ch := s.CreateChannel(ChanTween, 0)
	s.AnimateChannel(ch, 1, AnimSpec{
		Kind:  ChanTween,
		Tween: motion.TweenSpec{Duration: 1200 * time.Millisecond, Repeat: -1, Cadence: motion.CadenceAmbient, CurveKind: motion.CurveCosine},
	})
	testCommitSurface(s, 1, 1, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, nil)

	const dt = 8333 * time.Microsecond
	reqBefore := len(ms.requests)
	renderedCount := 0
	for i := range 60 {
		ok, err := s.StepFrame(dt, time.Duration(i+1)*dt)
		if err != nil {
			t.Fatalf("StepFrame[%d]: %v", i, err)
		}
		if ok {
			renderedCount++
		}
		if s.motionActive.Load() {
			t.Fatalf("StepFrame[%d]: expected motionActive=false for ambient-paced tween (must not spin VSync/ProMotion)", i)
		}
	}
	if len(ms.requests) != reqBefore {
		t.Fatalf("expected 0 VSync requestFrame calls for ambient tween, got %d -> %d", reqBefore, len(ms.requests))
	}
	if d, ok := s.ChannelBank().NextWake(); !ok || d <= 0 {
		t.Fatalf("ambient tween NextWake = (%v, %v), want (>0, true)", d, ok)
	}
	if renderedCount < 14 || renderedCount > 20 {
		t.Fatalf("renderedCount=%d in 60 120Hz frames for 30Hz ambient tween, want ~15-17", renderedCount)
	}
}

func TestChannelSetResetsSettledSpringForReanimation(t *testing.T) {
	bank := NewChannelBank()
	ch := bank.Create(ChanSpring, 0)
	sp := motion.SpringSpec{Stiffness: 220, Damping: 26, Mass: 1, SettleEps: 0.001, VelocityEps: 0.005}
	bank.Animate(ch, 1, AnimSpec{Kind: ChanSpring, Spring: sp})
	for range 120 {
		if !bank.StepAll(16*time.Millisecond, false) {
			break
		}
	}
	v, ok := bank.Value(ch)
	if !ok || v < 0.99 {
		t.Fatalf("after settle: val=%v ok=%v, want ~1", v, ok)
	}

	bank.Set(ch, 0)
	if v0, _ := bank.Value(ch); v0 != 0 {
		t.Fatalf("after Set(0): val=%v, want 0", v0)
	}
	bank.Animate(ch, 1, AnimSpec{Kind: ChanSpring, Spring: sp})
	active := bank.StepAll(16*time.Millisecond, false)
	v1, _ := bank.Value(ch)
	if !active || v1 <= 0 || v1 >= 1 {
		t.Fatalf("after Set(0)+Animate(1)+Step: active=%v val=%v, want active in (0, 1)", active, v1)
	}
}

func TestNestedParentXFCompositionScrollFLIPAndDynamicChild(t *testing.T) {
	bank := NewChannelBank()
	scrollCh := bank.Create(ChanScroll, 0)
	bank.ConfigureScroll(scrollCh, motion.ScrollSpec{MaxOffset: 500, ViewportSize: 200})

	build := func(gen uint64, childX float32) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(gen, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			scrollXF := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, true)
			enc.BindChannel(ChannelBind{
				TargetKind:    TargetTransform2D,
				ChannelY:      scrollCh,
				TargetSlot:    uint32(scrollXF),
				BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0},
				AxisY:         -1,
				Bounds:        geom.RectF{W: 400, H: 300},
			})
			childXF := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, childX, 20}, false)
			r := geom.RectF{X: float64(childX), Y: 20, W: 80, H: 30}
			enc.AddAnimNode(AnimNode{
				Key:           777,
				Flags:         AnimFlagPos,
				TransformSlot: childXF,
				ParentXF:      scrollXF,
				Rect:          r,
				RelRect:       r,
			})
			enc.PopTransform()
			enc.PopTransform()
		})
	}

	w1, m1 := build(1, 10)
	bank.InstallMeta(m1, w1)
	bank.applyMetaToScene(m1, w1, nil, true)

	bank.Set(scrollCh, 35)
	w2, m2 := build(2, 110)
	bank.InstallMeta(m2, w2)
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(m2, w2, nil, true)
	got := w2.Transforms[2]
	if got.H[0][3] >= 109.5 || got.H[1][3] != -15 {
		t.Fatalf("composed child transform = (%v, %v), want X < 109.5 (FLIP pulled left) and Y == -15 (20 - 35 scroll)", got.H[0][3], got.H[1][3])
	}
}

func TestActiveFLIPRemapsAndGuardsTargetSlotZero(t *testing.T) {
	bank := NewChannelBank()

	w1, m1 := testBuildScene(1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xf1 := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 10, 10}, false)
		r := geom.RectF{X: 10, Y: 10, W: 40, H: 20}
		enc.AddAnimNode(AnimNode{Key: 55, Flags: AnimFlagPos, TransformSlot: xf1, Rect: r, RelRect: r})
	})
	bank.InstallMeta(m1, w1)
	bank.applyMetaToScene(m1, w1, nil, true)

	w2, m2 := testBuildScene(2, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xf2 := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 210, 10}, false)
		r := geom.RectF{X: 210, Y: 10, W: 40, H: 20}
		enc.AddAnimNode(AnimNode{Key: 55, Flags: AnimFlagPos, TransformSlot: xf2, Rect: r, RelRect: r})
	})
	bank.InstallMeta(m2, w2)

	// Scene 3 prepends an unrelated AnimNode (TransformSlot=0) and moves key 55 to index 1 (xfIdx=2).
	var xf3 uint16
	w3, m3 := testBuildScene(3, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		enc.AddAnimNode(AnimNode{Key: 99, Flags: AnimFlagPos, TransformSlot: 0, Rect: geom.RectF{W: 10, H: 10}})
		_ = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, false)
		xf3 = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 210, 10}, false)
		r := geom.RectF{X: 210, Y: 10, W: 40, H: 20}
		enc.AddAnimNode(AnimNode{Key: 55, Flags: AnimFlagPos, TransformSlot: xf3, Rect: r, RelRect: r})
	})
	ident := w3.Transforms[0]
	bank.InstallMeta(m3, w3)
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(m3, w3, nil, true)

	if w3.Transforms[0] != ident || w3.Transforms[0].FrontFacing == 0 {
		t.Fatalf("work.Transforms[0] corrupted after ChannelBinds reorder: %+v != %+v", w3.Transforms[0], ident)
	}
	if w3.Transforms[xf3].H[0][3] >= 209.5 {
		t.Fatalf("remapped FLIP transform slot %d did not animate: tx=%v", xf3, w3.Transforms[xf3].H[0][3])
	}
}

func TestChannelBankAnimateImmediateSettlePublishes(t *testing.T) {
	bank := NewChannelBank()
	ch := bank.Create(ChanSpring, 0)
	bank.Set(ch, 280.64264)
	spec := motion.SpringSpec{Stiffness: 300, Damping: 30, Mass: 1, SettleEps: 0.001, VelocityEps: 0.005}
	bank.Animate(ch, 280.64267, AnimSpec{Kind: ChanSpring, Spring: spec})
	got, ok := bank.Value(ch)
	if !ok || got != 280.64267 {
		t.Fatalf("immediate-settle Animate published %v (ok=%v), want 280.64267", got, ok)
	}
}

func TestSurfaceAccessTreeRefreshesBoundsAfterL1Transform(t *testing.T) {
	s := NewSurface(nil, 400, 300, 1)
	s.HandleEvent(input.SurfaceEvent{Kind: input.AccessibilityOn}, 0)
	chY := s.CreateChannel(ChanConst, 0)

	testCommitSurface(s, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xf := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, false)
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			ChannelY:      chY,
			TargetSlot:    uint32(xf),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0},
			AxisY:         1,
			Bounds:        geom.RectF{X: 10, Y: 20, W: 80, H: 30},
		})
		enc.AddHit(hit.Region{NodeID: 42, Gen: 1, Bounds: geom.RectF{X: 10, Y: 20, W: 80, H: 30}, Flags: hit.FlagPressable, HasHandler: true})
		enc.AddAccessNode(input.AccessNode{ID: 42, Role: input.RoleButton, Label: "Btn", Bounds: geom.RectF{X: 10, Y: 20, W: 80, H: 30}})
		// Non-hit plain text AccessNode under the same transform must also track live L1 bounds.
		enc.AddAccessNode(input.AccessNode{ID: 43, Role: input.RoleText, Label: "Txt", Bounds: geom.RectF{X: 15, Y: 25, W: 40, H: 16}})
		enc.PopTransform()
	})
	if _, err := s.StepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}

	s.SetChannel(chY, 120)
	if _, err := s.StepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	tree := s.AccessTree()
	if tree == nil || len(tree.Nodes) < 2 {
		t.Fatalf("expected 2 AccessTree nodes, got %+v", tree)
	}
	for _, n := range tree.Nodes {
		switch n.ID {
		case 42:
			if n.Bounds.Y != 140 {
				t.Fatalf("projected AccessNode 42 bounds = %+v, want Y == 140 after L1 SetChannel(120)", n.Bounds)
			}
		case 43:
			if n.Bounds.Y != 145 {
				t.Fatalf("projected non-hit AccessNode 43 bounds = %+v, want Y == 145 after L1 SetChannel(120)", n.Bounds)
			}
		}
	}
}

func TestChannelBankPerXFDirtyAndHoverChannelO1(t *testing.T) {
	bank := NewChannelBank()
	chA := bank.Create(ChanConst, 0)
	chB := bank.Create(ChanConst, 0)
	chH1 := bank.Create(ChanConst, 0)
	chH2 := bank.Create(ChanConst, 0)

	var xfA, xfB, xfBChild uint16
	work, meta := testBuildScene(1, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xfA = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, false)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetTransform2D, Channel: chA, TargetSlot: uint32(xfA),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0}, AxisX: 1,
			Bounds: geom.RectF{X: 0, Y: 0, W: 50, H: 50},
		})
		enc.PopTransform()

		xfB = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 100, 0}, false)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetTransform2D, Channel: chB, TargetSlot: uint32(xfB),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 100, 0}, AxisX: 1,
			Bounds: geom.RectF{X: 100, Y: 0, W: 50, H: 50},
		})
		xfBChild = enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 110, 20}, false)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetTransform2D, ParentXF: xfB, TargetSlot: uint32(xfBChild),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 10, 20},
			Bounds:        geom.RectF{X: 110, Y: 20, W: 20, H: 20},
		})
		enc.PopTransform()
		enc.PopTransform()

		enc.BindChannel(ChannelBind{TargetKind: TargetHoverChannel, NodeID: 501, Channel: chH1})
		enc.BindChannel(ChannelBind{TargetKind: TargetHoverChannel, NodeID: 502, Channel: chH2})
	})

	var grid DirtyGrid
	grid.Resize(800, 600)
	bank.InstallMeta(meta, work)
	bank.applyMetaToScene(meta, work, &grid, true)

	// Mutating xfA only must NOT mark xfB or xfBChild dirty.
	bank.Set(chA, 40)
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, &grid, true)
	if !bank.XFWasMutated(xfA) || bank.XFWasMutated(xfB) || bank.XFWasMutated(xfBChild) {
		t.Fatalf("XFWasMutated mismatch on chA move: A=%v B=%v child=%v", bank.XFWasMutated(xfA), bank.XFWasMutated(xfB), bank.XFWasMutated(xfBChild))
	}

	// Mutating xfB must propagate to xfBChild and mark both dirty.
	bank.Set(chB, 25)
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, &grid, true)
	if !bank.XFWasMutated(xfB) || !bank.XFWasMutated(xfBChild) {
		t.Fatalf("expected xfBChild to inherit xfB dirty propagation: B=%v child=%v", bank.XFWasMutated(xfB), bank.XFWasMutated(xfBChild))
	}
	if tx := work.Transforms[xfBChild].H[0][3]; tx != 135 {
		t.Fatalf("xfBChild tx = %v, want 135", tx)
	}

	// O(1) indexed hover channels: hover chain {502, 501} activates both, switching to {501} clears 502.
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{502, 501}})
	v1, _ := bank.Value(chH1)
	v2, _ := bank.Value(chH2)
	if v1 != 1 || v2 != 1 {
		t.Fatalf("SetInteractiveStateMeta({502,501}) -> v1=%v v2=%v, want 1, 1", v1, v2)
	}
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{501}})
	v1, _ = bank.Value(chH1)
	v2, _ = bank.Value(chH2)
	if v1 != 1 || v2 != 0 {
		t.Fatalf("SetInteractiveStateMeta({501}) -> v1=%v v2=%v, want 1, 0", v1, v2)
	}
}

func TestSceneStoreResetsAccessGeosOnFullMaterialize(t *testing.T) {
	var store SceneStore
	var work scene.GPUScene
	var meta SceneMeta
	acc := NewAccessSync()
	enc := NewEncoder()

	t1 := store.BeginTxn(nil)
	t1.Gen, t1.FullReplace = 1, true
	t1.Order = []OrderEntry{{ID: 1, BaseClip: scene.ClipNone}}
	enc.BeginScene(t1, false)
	enc.AddAccessNodeAt(input.AccessNode{ID: 101, Label: "A", Bounds: geom.RectF{X: 10, Y: 20, W: 50, H: 20}}, geom.RectF{X: 10, Y: 20, W: 50, H: 20})
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	store.Apply(t1, &work, &meta, nil, acc, nil)
	if len(meta.AccessGeos) != 1 || len(meta.AccessNodes) != 1 {
		t.Fatalf("pass 1 len(AccessGeos)=%d len(AccessNodes)=%d, want 1/1", len(meta.AccessGeos), len(meta.AccessNodes))
	}

	t2 := store.BeginTxn(nil)
	t2.Gen, t2.FullReplace = 2, true
	t2.Order = []OrderEntry{{ID: 2, BaseClip: scene.ClipNone}}
	enc.BeginScene(t2, false)
	enc.AddAccessNodeAt(input.AccessNode{ID: 101, Label: "A", Bounds: geom.RectF{X: 99, Y: 20, W: 50, H: 20}}, geom.RectF{X: 99, Y: 20, W: 50, H: 20})
	enc.CommitSegment(2, 0, 0, false, false, nil)
	enc.EndScene()
	store.Apply(t2, &work, &meta, nil, acc, nil)
	if len(meta.AccessGeos) != len(meta.AccessNodes) || len(meta.AccessGeos) != 1 {
		t.Fatalf("pass 2 len(AccessGeos)=%d len(AccessNodes)=%d, want 1/1", len(meta.AccessGeos), len(meta.AccessNodes))
	}
	if g, ok := acc.LookupGeo(101); !ok || g.Local.X != 99 {
		t.Fatalf("LookupGeo(101) = (%+v, ok=%v), want Local.X=99", g, ok)
	}
}

type sizedMockDriverSurface struct {
	mockDriverSurface
	w, h, scale float64
}

func (m *sizedMockDriverSurface) Size() (float64, float64, float64) {
	return m.w, m.h, m.scale
}

func TestSurfaceZeroSizeResizeQueriesSurfaceAndPreservesBounds(t *testing.T) {
	surf := NewSurface(nil, 800, 600, 1)
	ms := &sizedMockDriverSurface{w: 1325, h: 820, scale: 2}
	surf.AttachConn(&content.Conn{Surface: ms})

	surf.Resize(0, 0, 1)
	if vp := surf.DIPViewport(); vp.W != 800 || vp.H != 600 {
		t.Fatalf("zero Resize corrupted viewport: %+v, want preserved 800x600", vp)
	}

	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceResize}, 16*time.Millisecond)
	if vp := surf.DIPViewport(); vp.W != 1325 || vp.H != 820 {
		t.Fatalf("SurfaceResize(0,0) with sized conn = %+v, want 1325x820", vp)
	}

	ms.w, ms.h = 0, 0
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceResize}, 32*time.Millisecond)
	if vp := surf.DIPViewport(); vp.W != 1325 || vp.H != 820 {
		t.Fatalf("SurfaceResize(0,0) when conn reports 0 = %+v, want preserved 1325x820", vp)
	}
}

func TestInstantPreAppliedTransformEmitsOldAndNewDamage(t *testing.T) {
	bank := NewChannelBank()
	_ = bank.Create(ChanConst, 0)

	buildAt := func(gen uint64, tx, ty float32) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(gen, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			xf := enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, tx, ty}, false)
			enc.FillRect(geom.RectF{X: 10, Y: 10, W: 40, H: 20}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.BindChannel(ChannelBind{
				TargetKind:    TargetTransform2D,
				NodeID:        77,
				NodeGen:       1,
				TargetSlot:    uint32(xf),
				BaseTransform: scene.Transform2D{1, 0, 0, 1, tx, ty},
				Bounds:        geom.RectF{X: 10, Y: 10, W: 40, H: 20},
			})
			enc.PopTransform()
		})
	}

	work1, meta1 := buildAt(1, 0, 0)
	bank.applyMetaToScene(meta1, work1, nil, true)

	// Frame 2 pre-applies moved transform directly in BaseTransform (work.Transforms == xfGPU),
	// simulating Instant drag updates (e.g. EdgeDock) where L2 already wrote the moved transform.
	work2, meta2 := buildAt(2, 150, 80)
	var grid DirtyGrid
	grid.Resize(400, 300)
	grid.MarkFull()
	grid.CommitAndResolve(1, nil)
	_, dmg := bank.applyMetaToScene(meta2, work2, &grid, true)
	if dmg.W <= 0 || dmg.H <= 0 {
		t.Fatalf("expected non-empty damage for pre-applied instant transform move, got %+v", dmg)
	}
	rects, _, _ := grid.CommitAndResolve(1, nil)
	covers := func(x, y float64) bool {
		for _, r := range rects {
			if x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H {
				return true
			}
		}
		return false
	}
	if !covers(20, 20) || !covers(170, 100) {
		t.Fatalf("instant pre-applied transform move must damage both old (20,20) and new (170,100): rects=%+v", rects)
	}
}

func TestChildScrollTransformPreservesParentSubpixelAnimation(t *testing.T) {
	bank := NewChannelBank()
	scrollCh := bank.Create(ChanScroll, 0)
	bank.Set(scrollCh, 12.0)

	var childXF uint16
	work, meta := testBuildScene(1, 800, 600, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		parXF := enc.PushLocalTransform2D(scene.Transform2D{0.97, 0, 0, 0.97, 10.23, 20.17}, false)
		childXF = enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, true)
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			ChannelY:      scrollCh,
			TargetSlot:    uint32(childXF),
			ParentXF:      parXF,
			BaseTransform: scene.IdentityTransform(),
			AxisY:         -1,
			Bounds:        geom.RectF{X: 0, Y: 0, W: 400, H: 300},
		})
	})

	bank.applyMetaToScene(meta, work, nil, true)

	gotTX := work.Transforms[childXF].H[0][3]
	gotTY := work.Transforms[childXF].H[1][3]
	wantTX := float32(10.23)
	wantTY := float32(20.17 - 0.97*12.0)
	if math.Abs(float64(gotTX-wantTX)) > 1e-3 || math.Abs(float64(gotTY-wantTY)) > 1e-3 {
		t.Fatalf("child scroll quantized parent animation: got=(%.4f, %.4f), want=(%.4f, %.4f)", gotTX, gotTY, wantTX, wantTY)
	}
}

func TestSimultaneousFLIPsDescendingSlotOrderNoAliasing(t *testing.T) {
	bank := NewChannelBank()

	build := func(gen uint64, x1, y1, x2, y2, x3, y3 float32) (*scene.GPUScene, *SceneMeta, uint16, uint16, uint16) {
		var xf1, xf2, xf3 uint16
		w, m := testBuildScene(gen, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			xf1 = enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, x1, y1}, false)
			r1 := geom.RectF{X: float64(x1), Y: float64(y1), W: 40, H: 20}
			enc.AddAnimNode(AnimNode{Key: 101, Flags: AnimFlagPos, TransformSlot: xf1, Rect: r1, RelRect: r1})
			enc.PopTransform()

			xf2 = enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, x2, y2}, false)
			r2 := geom.RectF{X: float64(x2), Y: float64(y2), W: 40, H: 20}
			enc.AddAnimNode(AnimNode{Key: 102, Flags: AnimFlagPos, TransformSlot: xf2, Rect: r2, RelRect: r2})
			enc.PopTransform()

			xf3 = enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, x3, y3}, false)
			r3 := geom.RectF{X: float64(x3), Y: float64(y3), W: 40, H: 20}
			enc.AddAnimNode(AnimNode{Key: 103, Flags: AnimFlagPos, TransformSlot: xf3, Rect: r3, RelRect: r3})
			enc.PopTransform()
		})
		return w, m, xf1, xf2, xf3
	}

	w1, m1, _, _, _ := build(1, 10, 10, 100, 20, 300, 50)
	bank.InstallMeta(m1, w1)
	bank.applyMetaToScene(m1, w1, nil, true)

	// Move all 3 simultaneously in orthogonal/opposite directions:
	// slot 1: X 10 -> 110 (dx = -100, dy = 0)
	// slot 2: Y 20 -> 220 (dx = 0, dy = -200)
	// slot 3: X 300 -> 50 (dx = +250, dy = 0)
	w2, m2, xf1, xf2, xf3 := build(2, 110, 10, 100, 220, 50, 50)
	bank.InstallMeta(m2, w2)
	if bank.ActiveAnimLeaseCount() != 3 {
		t.Fatalf("expected 3 active FLIP leases, got %d", bank.ActiveAnimLeaseCount())
	}

	for frame := range 3 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
		if bank.ActiveAnimLeaseCount() != 3 {
			t.Fatalf("frame %d: expected 3 active FLIP leases, got %d", frame, bank.ActiveAnimLeaseCount())
		}
		seen := map[uint64]bool{}
		for _, pl := range bank.animLeases {
			seen[pl.key] = true
		}
		if len(seen) != 3 {
			t.Fatalf("frame %d: duplicate/corrupted FLIP keys in %+v", frame, bank.animLeases)
		}
		tx1, ty1 := w2.Transforms[xf1].H[0][3], w2.Transforms[xf1].H[1][3]
		tx2, ty2 := w2.Transforms[xf2].H[0][3], w2.Transforms[xf2].H[1][3]
		tx3, ty3 := w2.Transforms[xf3].H[0][3], w2.Transforms[xf3].H[1][3]
		if tx1 >= 109 || ty1 != 10 {
			t.Fatalf("frame %d: slot 1 FLIP corrupted: got (%v, %v), want tx < 109, ty == 10", frame, tx1, ty1)
		}
		if tx2 != 100 || ty2 >= 219 {
			t.Fatalf("frame %d: slot 2 FLIP corrupted: got (%v, %v), want tx == 100, ty < 219", frame, tx2, ty2)
		}
		if tx3 <= 51 || ty3 != 50 {
			t.Fatalf("frame %d: slot 3 FLIP corrupted: got (%v, %v), want tx > 51, ty == 50", frame, tx3, ty3)
		}
	}
}

func TestChannelBindNegativeScaleAndBaseSRT(t *testing.T) {
	bank := NewChannelBank()
	sxCh := bank.Create(ChanConst, -1)
	rotCh := bank.Create(ChanConst, float32(math.Pi/2))

	var xfDirect, xfSRT, xfRot uint16
	work, meta := testBuildScene(1, 200, 100, 1, [4]float32{0, 0, 0, 1}, false, func(enc *Encoder) {
		r := geom.RectF{X: 0, Y: 0, W: 24, H: 24}

		// 1. Direct rt.ChannelBind without BaseSRT: negative independent ScaleX must not clamp to 1e-4.
		xfDirect = enc.PushTransform2D(scene.IdentityTransform(), false)
		enc.BindChannel(ChannelBind{
			TargetKind:       TargetTransform2D,
			ChannelScale:     sxCh,
			TargetSlot:       uint32(xfDirect),
			BaseTransform:    scene.IdentityTransform(),
			HasScale:         true,
			IndependentScale: true,
			HasOrigin:        true,
			OriginX:          12,
			OriginY:          12,
			ScaleSpan:        1,
			Bounds:           r,
		})
		enc.PopTransform()

		// 2. HasBaseSRT with negative BaseScaleX=-1 and ChannelScale=-1 must not double-negate.
		xfSRT = enc.PushTransform2D(scene.Transform2D{-1, 0, 0, 1, 24, 0}, false)
		enc.BindChannel(ChannelBind{
			TargetKind:       TargetTransform2D,
			ChannelScale:     sxCh,
			TargetSlot:       uint32(xfSRT),
			BaseTransform:    scene.Transform2D{-1, 0, 0, 1, 0, 0},
			HasScale:         true,
			IndependentScale: true,
			HasOrigin:        true,
			OriginX:          12,
			OriginY:          12,
			HasBaseSRT:       true,
			BaseScaleX:       -1,
			BaseScaleY:       1,
			ScaleSpan:        1,
			Bounds:           r,
		})
		enc.PopTransform()

		// 3. HasBaseSRT with static BaseScaleX=-1 composed with dynamic Rotate(pi/2).
		xfRot = enc.PushTransform2D(scene.Transform2D{-1, 0, 0, 1, 24, 0}, false)
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			ChannelRot:    rotCh,
			TargetSlot:    uint32(xfRot),
			BaseTransform: scene.Transform2D{-1, 0, 0, 1, 0, 0},
			HasScale:      true,
			HasRot:        true,
			HasOrigin:     true,
			OriginX:       12,
			OriginY:       12,
			HasBaseSRT:    true,
			BaseScaleX:    -1,
			BaseScaleY:    1,
			ScaleSpan:     1,
			Bounds:        r,
		})
		enc.PopTransform()
	})

	bank.applyMetaToScene(meta, work, nil, true)

	g1 := work.Transforms[xfDirect]
	if g1.FrontFacing != 1 || math.Abs(float64(g1.H[0][0]+1)) > 1e-4 || math.Abs(float64(g1.H[1][1]-1)) > 1e-4 || math.Abs(float64(g1.H[0][3]-24)) > 1e-4 {
		t.Fatalf("direct negative ScaleX(-1) = %+v, want H00=-1 H11=1 H03=24 FrontFacing=1", g1)
	}

	g2 := work.Transforms[xfSRT]
	if g2.FrontFacing != 1 || math.Abs(float64(g2.H[0][0]+1)) > 1e-4 || math.Abs(float64(g2.H[1][1]-1)) > 1e-4 || math.Abs(float64(g2.H[0][3]-24)) > 1e-4 {
		t.Fatalf("HasBaseSRT negative ScaleX(-1) double-negated or corrupted: %+v", g2)
	}

	g3 := work.Transforms[xfRot]
	if g3.FrontFacing != 1 || math.Abs(float64(g3.H[0][0])) > 1e-4 || math.Abs(float64(g3.H[1][0]+1)) > 1e-4 || math.Abs(float64(g3.H[0][1]+1)) > 1e-4 || math.Abs(float64(g3.H[1][1])) > 1e-4 {
		t.Fatalf("static ScaleX(-1) + Rotate(pi/2) = %+v, want H00=0 H10=-1 H01=-1 H11=0", g3)
	}

	// Zero-crossing mid-flip must evaluate cleanly to 0 without clamping to 1e-4.
	bank.Set(sxCh, 0)
	bank.applyMetaToScene(meta, work, nil, true)
	if got := work.Transforms[xfDirect].H[0][0]; got != 0 {
		t.Fatalf("zero ScaleX = %v, want 0", got)
	}
}

func TestSurfaceSparseCurveStepSleepsPacerAndFlipsOnWallClock(t *testing.T) {
	ms := &mockDriverSurface{}
	s := NewSurface(nil, 400, 200, 1)
	defer s.Destroy()
	s.AttachConn(&content.Conn{Surface: ms})

	ch := s.CreateChannel(ChanTween, 1)
	s.AnimateChannel(ch, 0, AnimSpec{
		Kind:  ChanTween,
		Tween: motion.TweenSpec{Duration: 1060 * time.Millisecond, Repeat: -1, CurveKind: motion.CurveStep},
	})
	testCommitSurface(s, 1, 1, 400, 200, 1, [4]float32{0.9, 0.2, 0.1, 1}, true, func(enc *Encoder) {
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor,
			Channel:    ch,
			ItemSlot:   0,
			FromColor:  [4]float32{0, 0, 0, 0},
			ToColor:    [4]float32{0.9, 0.2, 0.1, 1},
			Bounds:     geom.RectF{X: 10, Y: 10, W: 2, H: 16},
		})
	})

	// Initial frame renders visible caret, sleeps VSync pacer (motionActive=false), and arms sparse timer.
	now := 100 * time.Millisecond
	reqBefore := len(ms.requests)
	rendered, err := s.StepFrame(0, now)
	if err != nil || !rendered {
		t.Fatalf("initial StepFrame: rendered=%v err=%v", rendered, err)
	}
	if s.motionActive.Load() {
		t.Fatal("expected motionActive=false while CurveStep holds plateau")
	}
	if len(ms.requests) != reqBefore {
		t.Fatalf("expected 0 VSync requestFrame calls during CurveStep hold, got %d -> %d", reqBefore, len(ms.requests))
	}
	if d, ok := s.ChannelBank().NextWake(); !ok || d != 530*time.Millisecond {
		t.Fatalf("NextWake = (%v, %v), want (530ms, true)", d, ok)
	}
	if s.ChannelBank().HasImmediateMotion() {
		t.Fatal("expected HasImmediateMotion=false during CurveStep plateau")
	}

	// Simulate sleeping 530ms on an OS host where frame dt is clamped to 33ms while wall `now` advances 530ms.
	now += 530 * time.Millisecond
	rendered, err = s.StepFrame(33*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("flip-off StepFrame: rendered=%v err=%v", rendered, err)
	}
	if v, ok := s.ChannelBank().Value(ch); !ok || v != 0 {
		t.Fatalf("after 530ms wall wake: channel value = %v (ok=%v), want 0", v, ok)
	}
	if s.motionActive.Load() {
		t.Fatal("expected motionActive=false after CurveStep flip")
	}

	// Another 530ms sleep flips back to 1.
	now += 530 * time.Millisecond
	rendered, err = s.StepFrame(33*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("flip-on StepFrame: rendered=%v err=%v", rendered, err)
	}
	if v, ok := s.ChannelBank().Value(ch); !ok || v != 1 {
		t.Fatalf("after 1060ms wall wake: channel value = %v (ok=%v), want 1", v, ok)
	}
}

func TestSyncFrameNewlyArmedAnimationsSkipPreIdleDTAndWallDT(t *testing.T) {
	s := NewSurface(nil, 400, 200, 1)
	defer s.Destroy()
	testCommitSurface(s, 1, 1, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, nil)

	// Render initial idle frame at t=100ms, then sleep idle for 5 seconds.
	now := 100 * time.Millisecond
	if _, err := s.StepFrame(0, now); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}

	now += 5 * time.Second
	s.BeginSyncFrame()
	trCh := s.CreateChannel(ChanTransition, 0)
	delayCh := s.CreateChannel(ChanTransition, 0)
	spCh := s.CreateChannel(ChanSpring, 0)
	s.AnimateChannel(trCh, 100, AnimSpec{
		Kind:       ChanTransition,
		Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond},
	})
	s.AnimateChannel(delayCh, 100, AnimSpec{
		Kind:       ChanTransition,
		Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond, Delay: 150 * time.Millisecond},
	})
	s.AnimateChannel(spCh, 100, AnimSpec{
		Kind:   ChanSpring,
		Spring: motion.SpringSpec{Stiffness: 300, Damping: 30, Mass: 1},
	})

	// Frame 0 right after a 5s idle gap (with clamped 33ms dt and 5s wallDT):
	// newly-armed sync-frame animations must start cleanly at 0 and keep full Delay.
	if _, err := s.StepFrame(33*time.Millisecond, now); err != nil {
		t.Fatalf("wake StepFrame: %v", err)
	}
	s.EndSyncFrame()

	for name, id := range map[string]ChannelID{"transition": trCh, "delayed": delayCh, "spring": spCh} {
		if v, ok := s.ChannelBank().Value(id); !ok || v != 0 {
			t.Fatalf("%s moved on creation frame after idle gap: got %v (ok=%v), want 0", name, v, ok)
		}
	}
	if !s.MotionActive() {
		t.Fatal("expected MotionActive=true after Frame 0 of newly-armed animations")
	}

	// Next frame (16ms later): immediate transition & spring advance normally, while 150ms delay still holds at 0.
	now += 16 * time.Millisecond
	if _, err := s.StepFrame(16*time.Millisecond, now); err != nil {
		t.Fatalf("frame 1 StepFrame: %v", err)
	}
	if v, _ := s.ChannelBank().Value(trCh); v <= 0 || v >= 50 {
		t.Fatalf("transition after 16ms = %v, want small positive progress in (0, 50)", v)
	}
	if v, _ := s.ChannelBank().Value(spCh); v <= 0 || v >= 50 {
		t.Fatalf("spring after 16ms = %v, want small positive progress in (0, 50)", v)
	}
	if v, _ := s.ChannelBank().Value(delayCh); v != 0 {
		t.Fatalf("delayed transition after 16ms (delay=150ms) = %v, want 0", v)
	}
}

func TestAnimateFreshRetargetDoesNotStarveActiveChannels(t *testing.T) {
	bank := NewChannelBank()
	spCh := bank.Create(ChanSpring, 0)
	trCh := bank.Create(ChanTransition, 0)
	scCh := bank.Create(ChanScroll, 0)
	bank.ConfigureScroll(scCh, motion.ScrollSpec{MaxOffset: 500})

	spSpec := AnimSpec{Kind: ChanSpring, Spring: motion.SpringSpec{Stiffness: 300, Damping: 30, Mass: 1}}
	trSpec := AnimSpec{Kind: ChanTransition, Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond}}
	scSpec := AnimSpec{Kind: ChanScroll, Spring: motion.SpringSpec{Stiffness: 300, Damping: 30, Mass: 1}}

	// Idle -> active start via AnimateFresh must defer first-step dt/wallDT.
	bank.AnimateFresh(spCh, 100, spSpec)
	bank.AnimateFresh(trCh, 100, trSpec)
	bank.AnimateFresh(scCh, 100, scSpec)
	// Same-frame retarget before first StepAllWithClock must preserve first-step deferral.
	bank.AnimateFresh(spCh, 110, spSpec)
	bank.AnimateFresh(trCh, 110, trSpec)
	bank.AnimateFresh(scCh, 110, scSpec)

	bank.StepAllWithClock(33*time.Millisecond, 5*time.Second, false)
	for name, id := range map[string]ChannelID{"spring": spCh, "transition": trCh, "scroll": scCh} {
		if v, _ := bank.Value(id); v != 0 {
			t.Fatalf("%s idle->active AnimateFresh moved on frame 0: got %v, want 0", name, v)
		}
		if !bank.IsActive(id) {
			t.Fatalf("%s expected active after frame 0", name)
		}
	}

	// Retargeting already-active channels on consecutive frames with AnimateFresh
	// must NOT re-arm s.fresh or starve motion.
	prevSp, prevTr, prevSc := float32(0), float32(0), float32(0)
	for i := 1; i <= 5; i++ {
		target := float32(110 + i*10)
		bank.AnimateFresh(spCh, target, spSpec)
		bank.AnimateFresh(trCh, target, trSpec)
		bank.AnimateFresh(scCh, target, scSpec)
		bank.StepAllWithClock(16*time.Millisecond, 16*time.Millisecond, false)

		spV, _ := bank.Value(spCh)
		trV, _ := bank.Value(trCh)
		scV, _ := bank.Value(scCh)
		if spV <= prevSp {
			t.Fatalf("frame %d: spring retarget starved (prev=%v, cur=%v, target=%v)", i, prevSp, spV, target)
		}
		if trV <= prevTr {
			t.Fatalf("frame %d: transition retarget starved (prev=%v, cur=%v, target=%v)", i, prevTr, trV, target)
		}
		if scV <= prevSc {
			t.Fatalf("frame %d: scroll retarget starved (prev=%v, cur=%v, target=%v)", i, prevSc, scV, target)
		}
		prevSp, prevTr, prevSc = spV, trV, scV
	}
}

func TestChannelSwitchTransitionSpringTransitionNoTeleport(t *testing.T) {
	bank := NewChannelBank()
	ch := bank.Create(ChanTransition, 0)
	trSpec := AnimSpec{Kind: ChanTransition, Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond}}
	spSpec := AnimSpec{Kind: ChanSpring, Spring: motion.SpringSnappy()}

	// Phase 1: Transition 0 -> 1, interrupt mid-flight (~0.4).
	bank.Animate(ch, 1, trSpec)
	bank.StepAll(80*time.Millisecond, false)
	v1, _ := bank.Value(ch)
	if v1 <= 0.2 || v1 >= 0.8 {
		t.Fatalf("phase 1 mid-flight = %v, want in (0.2, 0.8)", v1)
	}

	// Phase 2: Switch to Spring toward 0, advance until well below v1.
	bank.Animate(ch, 0, spSpec)
	for range 12 {
		bank.StepAll(16*time.Millisecond, false)
	}
	v2, _ := bank.Value(ch)
	if v2 >= v1-0.1 {
		t.Fatalf("phase 2 spring value = %v, expected well below %v", v2, v1)
	}

	// Phase 3: Switch back to Transition toward 1 (same target as Phase 1!).
	// Must start smoothly from v2 without teleporting back to stale v1 or snapping in 0 frames.
	bank.Animate(ch, 1, trSpec)
	if !bank.IsActive(ch) {
		t.Fatal("phase 3 transition unexpectedly inactive (0-frame snap)")
	}
	bank.StepAll(16*time.Millisecond, false)
	v3, _ := bank.Value(ch)
	if v3 < v2 || v3 > v2+0.25 {
		t.Fatalf("phase 3 first step = %v (from v2=%v, stale v1=%v): teleported or snapped", v3, v2, v1)
	}
	bank.StepAll(200*time.Millisecond, false)
	vEnd, _ := bank.Value(ch)
	if bank.IsActive(ch) || vEnd != 1 {
		t.Fatalf("phase 3 settled = (%v, active=%v), want (1, false)", vEnd, bank.IsActive(ch))
	}
}

func TestChannelSetExprNoOpSkipsTopoAndWake(t *testing.T) {
	ms := &mockDriverSurface{}
	s := NewSurface(nil, 400, 200, 1)
	defer s.Destroy()
	s.AttachConn(&content.Conn{Surface: ms})

	base := s.CreateChannel(ChanScroll, 0)
	expr := s.CreateChannel(ChanExpr, 0)
	s.SetExpr(expr, ExprMul, base, 0, 0, 0, 0.01)
	testCommitSurface(s, 1, 1, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, nil)

	// Render initial frame to clear dirty state and build topo.
	if _, err := s.StepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	reqBefore := len(ms.requests)
	skipsBefore := s.IdleSkips

	// Re-applying identical SetExpr must not mark topoDirty, bankChanged, or wake Surface.
	if changed := s.SetExpr(expr, ExprMul, base, 0, 0, 0, 0.01); changed {
		t.Fatal("unchanged SetExpr returned true")
	}
	if s.ChannelBank().topoDirty {
		t.Fatal("unchanged SetExpr marked topoDirty")
	}
	if s.ChannelBank().HasPendingChanges() {
		t.Fatal("unchanged SetExpr marked HasPendingChanges")
	}
	if len(ms.requests) != reqBefore {
		t.Fatalf("unchanged SetExpr triggered wake (%d -> %d)", reqBefore, len(ms.requests))
	}
	rendered, err := s.StepFrame(16*time.Millisecond, 32*time.Millisecond)
	if err != nil || rendered || s.IdleSkips != skipsBefore+1 {
		t.Fatalf("expected IdleSkip after unchanged SetExpr: rendered=%v err=%v skips=%d->%d", rendered, err, skipsBefore, s.IdleSkips)
	}
}

func TestTargetRectSizeExpandsEnclosingLayerOpBounds(t *testing.T) {
	s := NewSurface(nil, 400, 300, 1)
	defer s.Destroy()
	wCh := s.CreateChannel(ChanSpring, 100)
	hCh := s.CreateChannel(ChanSpring, 50)

	var opIdx int32
	testCommitSurface(s, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.5, Bounds: geom.RectF{X: 10, Y: 20, W: 100, H: 50}})
		opIdx = enc.LastLayerOpIdx()
		it := enc.EmitItem(scene.KindRect, 0, 0, 0, [4]float32{10, 20, 100, 50}, [4]float32{1, 0, 0, 1}, [4]float32{}, 0, [4]float32{10, 20, 110, 70}, 0)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetRectSize,
			NodeID:     1,
			ItemSlot:   it.Slot,
			Channel:    wCh,
			ChannelY:   hCh,
			Bounds:     geom.RectF{X: 10, Y: 20, W: 100, H: 50},
		})
		enc.PopLayer()
	})

	if _, err := s.StepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	// Grow bound width/height beyond initial LayerOp.Bounds.
	s.SetChannel(wCh, 240)
	s.SetChannel(hCh, 120)
	if _, err := s.StepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("grow StepFrame: %v", err)
	}
	got := s.workScene.LayerOps[opIdx].Bounds
	if got.W < 240 || got.H < 120 {
		t.Fatalf("LayerOp.Bounds = %+v after TargetRectSize growth, want W>=240 H>=120", got)
	}
	spBounds := s.workScene.Spans[s.workScene.LayerOps[opIdx].SpanIdx].Bounds
	if spBounds != got {
		t.Fatalf("Span.Bounds = %+v, want matching LayerOp.Bounds %+v", spBounds, got)
	}
}
