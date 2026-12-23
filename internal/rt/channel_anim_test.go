package rt

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/motion"
)

func TestAnimNodeVisualPropsAndZeroIdleCleanup(t *testing.T) {
	bank := NewChannelBank()
	grid := &DirtyGrid{}
	grid.Resize(800, 600)

	build := func(snap uint64, bg, fg, border [4]float32, opacity, radius float32) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: 20, Y: 30, W: 120, H: 40}
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: opacity, Bounds: r})
			opIdx := uint32(enc.LastLayerOpIdx())
			clipIdx := enc.PushClipRect([4]float32{20, 30, 120, 40}, [4]float32{radius, radius, radius, radius}, uint32(scene.ClipFlagUniform))
			pid := enc.AllocParam(scene.ParamEntry{Color: bg})
			bgIt := enc.FillRectBorderFlags(r, [4]float32{radius, radius, radius, radius}, bg, 2, border, pid, scene.KindRect, 0, 0)
			// Emit two contiguous Fg items (simulating multi-chunk glyph runs).
			fg0 := enc.FillRect(geom.RectF{X: 28, Y: 40, W: 40, H: 16}, [4]float32{}, fg, 0, scene.KindRect, 0)
			_ = enc.FillRect(geom.RectF{X: 70, Y: 40, W: 40, H: 16}, [4]float32{}, fg, 0, scene.KindRect, 0)
			enc.PopClip()
			enc.PopLayer()

			enc.AddAnimNode(AnimNode{
				Key:            101,
				Flags:          AnimFlagBg | AnimFlagFg | AnimFlagBorder | AnimFlagOpacity | AnimFlagRadius,
				Spring:         motion.SpringSpec{Stiffness: 400, Damping: 36, Mass: 1},
				Rect:           r,
				Bg:             bg,
				Fg:             fg,
				Border:         border,
				Opacity:        opacity,
				Radius:         radius,
				HasBgItem:      true,
				BgItemSlot:     bgIt.Slot,
				BgParamSlot:    uint32(pid),
				FgItemStart:    fg0.Slot,
				FgItemCount:    2,
				HasBorderItem:  true,
				BorderItemSlot: bgIt.Slot,
				HasLayerOp:     true,
				LayerOpSlot:    opIdx,
				HasClip:        true,
				ClipSlot:       clipIdx,
			})
			// Static node (Flags == 0) must be ignored at zero cost.
			enc.AddAnimNode(AnimNode{Key: 202, Flags: 0, Rect: geom.RectF{X: 300, Y: 300, W: 50, H: 50}, Bg: bg})
		})
	}

	bg1, bg2 := [4]float32{0.1, 0.2, 0.3, 1}, [4]float32{0.9, 0.2, 0.3, 1} // only R changes!
	fg1, fg2 := [4]float32{0.2, 0.2, 0.2, 1}, [4]float32{0.8, 0.9, 1.0, 1}
	bd1, bd2 := [4]float32{0.1, 0.1, 0.1, 0.2}, [4]float32{0.2, 0.6, 1.0, 1.0}

	w1, m1 := build(1, bg1, fg1, bd1, 0.25, 4)
	if len(m1.AnimNodes) != 1 {
		t.Fatalf("expected static AnimNode (Flags==0) filtered out, got %d nodes", len(m1.AnimNodes))
	}
	bank.InstallMeta(m1, w1)
	if bank.ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected 0 active leases on initial commit, got %d", bank.ActiveAnimLeaseCount())
	}

	w2, m2 := build(2, bg2, fg2, bd2, 1.0, 16)
	bank.InstallMeta(m2, w2)
	// Changed properties: Bg (1 Oklab) + Fg (1 Oklab) + Border (1 Oklab) + Opacity (1) + Radius (1) = 5 leases.
	if got := bank.ActiveAnimLeaseCount(); got != 5 {
		t.Fatalf("expected 5 changed-property propLeases, got %d", got)
	}
	if !bank.HasImmediateMotion() {
		t.Fatal("expected HasImmediateMotion true while propLeases active")
	}

	// Step mid-flight (~48ms) and verify interpolated visual properties + minimal DirtyGrid damage.
	grid.Commit()
	for range 6 {
		bank.StepAll(8*time.Millisecond, false)
		mut, dmg := bank.applyMetaToScene(m2, w2, grid, true)
		if mut == 0 || dmg.W <= 0 {
			t.Fatalf("expected mutations & damage mid-flight, got mut=%d dmg=%+v", mut, dmg)
		}
		if dmg.W > 140 || dmg.H > 60 {
			t.Fatalf("expected minimal damage bounded near node rect (120x40), got %+v", dmg)
		}
	}
	if !(w2.Items[0].Color0[0] > bg1[0]+0.1 && w2.Items[0].Color0[0] < bg2[0]-0.05) {
		t.Fatalf("expected Bg.R mid-flight between %v and %v, got %v", bg1[0], bg2[0], w2.Items[0].Color0[0])
	}
	if w2.Params[1].Color != w2.Items[0].Color0 {
		t.Fatalf("expected BgParamSlot synced with BgItemSlot: param=%v item=%v", w2.Params[1].Color, w2.Items[0].Color0)
	}
	if !(w2.Items[1].Color0[0] > fg1[0]+0.05 && w2.Items[1].Color0[0] < fg2[0]-0.05) || w2.Items[1].Color0 != w2.Items[2].Color0 {
		t.Fatalf("expected both Fg chunks animating together mid-flight, got chunk0=%v chunk1=%v", w2.Items[1].Color0, w2.Items[2].Color0)
	}
	if !(w2.Items[0].Param[2] > bd1[1]+0.05 && w2.Items[0].Param[2] < bd2[1]-0.05) {
		t.Fatalf("expected Border.G mid-flight, got %v", w2.Items[0].Param[2])
	}
	if !(w2.LayerOps[0].Opacity > 0.3 && w2.LayerOps[0].Opacity < 0.98) {
		t.Fatalf("expected Opacity mid-flight, got %v", w2.LayerOps[0].Opacity)
	}
	if !(w2.Items[0].Extra0 > 5 && w2.Items[0].Extra0 < 15.5) || w2.Clips[0].Radii[0] != w2.Items[0].Extra0 {
		t.Fatalf("expected Radius + ClipRadius animating together, item=%v clip=%v", w2.Items[0].Extra0, w2.Clips[0].Radii[0])
	}

	// Step until settled -> exact committed targets and ZERO idle leases.
	settled := false
	for range 200 {
		active := bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, grid, true)
		if !active && bank.ActiveAnimLeaseCount() == 0 {
			settled = true
			break
		}
	}
	if !settled {
		t.Fatalf("expected all propLeases to settle and compact to 0, remaining=%d", bank.ActiveAnimLeaseCount())
	}
	if bank.HasImmediateMotion() {
		t.Fatal("expected HasImmediateMotion false after settle")
	}
	if w2.Items[0].Color0 != bg2 {
		t.Fatalf("settled Bg = %v, want %v", w2.Items[0].Color0, bg2)
	}
	if w2.Items[1].Color0 != fg2 || w2.Items[2].Color0 != fg2 {
		t.Fatalf("settled Fg = (%v, %v), want %v", w2.Items[1].Color0, w2.Items[2].Color0, fg2)
	}
	if w2.LayerOps[0].Opacity != 1.0 {
		t.Fatalf("settled Opacity = %v, want 1.0", w2.LayerOps[0].Opacity)
	}
	if w2.Items[0].Extra0 != 16 || w2.Clips[0].Radii[0] != 16 {
		t.Fatalf("settled Radius = (item=%v, clip=%v), want 16", w2.Items[0].Extra0, w2.Clips[0].Radii[0])
	}
}

func TestAnimNodeVelocityPreservingInterruption(t *testing.T) {
	bank := NewChannelBank()
	build := func(snap uint64, x float64, tx, opacity float32) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: x, Y: 20, W: 80, H: 40}
			xf := enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, tx, 0}, true)
			enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: opacity, Bounds: r})
			opIdx := uint32(enc.LastLayerOpIdx())
			_ = enc.FillRect(r, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, 0)
			enc.PopLayer()
			enc.PopTransform()

			enc.AddAnimNode(AnimNode{
				Key:           42,
				Flags:         AnimFlagPos | AnimFlagTX | AnimFlagOpacity,
				Spring:        motion.SpringSpec{Stiffness: 220, Damping: 22, Mass: 1, RetargetMode: motion.RetargetPreserveVelocity},
				Rect:          r,
				RelRect:       r,
				TX:            tx,
				Opacity:       opacity,
				TransformSlot: xf,
				HasLayerOp:    true,
				LayerOpSlot:   opIdx,
			})
		})
	}

	// Frame 1: initial at X=0, TX=0, Opacity=0.
	w1, m1 := build(1, 0, 0, 0)
	bank.applyMetaToScene(m1, w1, nil, true)

	// Frame 2: move to X=200, TX=100, Opacity=1.
	w2, m2 := build(2, 200, 100, 1)
	bank.applyMetaToScene(m2, w2, nil, true)

	// Step 10 frames (~80ms) to build strong positive velocity.
	for range 10 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
	}
	posLeaseBefore := bank.findPropLeaseLocked(42, animPropPosX)
	txLeaseBefore := bank.findPropLeaseLocked(42, animPropTX)
	opLeaseBefore := bank.findPropLeaseLocked(42, animPropOpacity)
	if posLeaseBefore == nil || txLeaseBefore == nil || opLeaseBefore == nil {
		t.Fatal("expected active PosX, TX, and Opacity leases mid-flight")
	}
	velPosBefore := posLeaseBefore.spring.Velocity()
	velTXBefore := txLeaseBefore.spring.Velocity()
	velOpBefore := opLeaseBefore.spring.Velocity()
	visPosBefore := 200.0 + posLeaseBefore.spring.Value()
	if velPosBefore <= 50 || velTXBefore <= 50 || velOpBefore <= 0.5 {
		t.Fatalf("expected significant mid-flight velocity, got pos=%v tx=%v op=%v", velPosBefore, velTXBefore, velOpBefore)
	}

	// Frame 3: interrupt mid-flight, reversing target back to X=0, TX=0, Opacity=0!
	w3, m3 := build(3, 0, 0, 0)
	bank.InstallMeta(m3, w3)

	posLeaseAfter := bank.findPropLeaseLocked(42, animPropPosX)
	txLeaseAfter := bank.findPropLeaseLocked(42, animPropTX)
	opLeaseAfter := bank.findPropLeaseLocked(42, animPropOpacity)
	if posLeaseAfter == nil || txLeaseAfter == nil || opLeaseAfter == nil {
		t.Fatal("expected leases preserved across retarget")
	}
	// Exact velocity preservation on interruption (zero discontinuity!).
	if math.Abs(posLeaseAfter.spring.Velocity()-velPosBefore) > 1e-6 {
		t.Fatalf("PosX velocity not preserved on interruption: before=%v after=%v", velPosBefore, posLeaseAfter.spring.Velocity())
	}
	if math.Abs(txLeaseAfter.spring.Velocity()-velTXBefore) > 1e-6 {
		t.Fatalf("TX velocity not preserved on interruption: before=%v after=%v", velTXBefore, txLeaseAfter.spring.Velocity())
	}
	if math.Abs(opLeaseAfter.spring.Velocity()-velOpBefore) > 1e-6 {
		t.Fatalf("Opacity velocity not preserved on interruption: before=%v after=%v", velOpBefore, opLeaseAfter.spring.Velocity())
	}
	// Visual FLIP position must remain continuous at the instant of interruption (0 + newOffset == visPosBefore).
	visPosAfter := 0.0 + posLeaseAfter.spring.Value()
	if math.Abs(visPosAfter-visPosBefore) > 1e-3 {
		t.Fatalf("FLIP visual position jumped on interruption: before=%v after=%v", visPosBefore, visPosAfter)
	}
}

func TestAnimNodeTransitionSpecSizeFLIPAndTransforms(t *testing.T) {
	bank := NewChannelBank()
	trans := AnimTransitionFromMotion(motion.TransitionSpec{Duration: 160 * time.Millisecond, Bezier: motion.EaseStandard()})

	build := func(snap uint64, w, h float64, sx, sy, rot float32, flags AnimFlags) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, 800, 600, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: 100, Y: 50, W: w, H: h}
			xf := enc.PushLocalTransform2D(scene.Transform2D{sx, 0, 0, sy, 0, 0}, true)
			cl := enc.PushClipRect([4]float32{100, 50, float32(w), float32(h)}, [4]float32{}, 0)
			it := enc.FillRect(r, [4]float32{}, [4]float32{0.3, 0.5, 0.8, 1}, 0, scene.KindRect, 0)
			enc.PopClip()
			enc.PopTransform()

			enc.AddAnimNode(AnimNode{
				Key:           7,
				Flags:         flags,
				UseTransition: true,
				Transition:    trans,
				Rect:          r,
				RelRect:       r,
				SX:            sx,
				SY:            sy,
				Rot:           rot,
				TransformSlot: xf,
				HasOrigin:     true,
				OriginX:       float32(r.X + r.W/2),
				OriginY:       float32(r.Y + r.H/2),
				HasBgItem:     true,
				BgItemSlot:    it.Slot,
				BgBaseW:       float32(w),
				BgBaseH:       float32(h),
				HasClip:       true,
				ClipSlot:      cl,
				ClipBaseW:     float32(w),
				ClipBaseH:     float32(h),
			})
		})
	}

	flags := AnimFlagSize | AnimFlagSX | AnimFlagSY | AnimFlagRot
	w1, m1 := build(1, 100, 40, 1, 1, 0, flags)
	bank.applyMetaToScene(m1, w1, nil, true)

	// Grow size 100x40 -> 200x80 and scale/rotate.
	w2, m2 := build(2, 200, 80, 1.5, 1.5, float32(math.Pi/4), flags)
	bank.applyMetaToScene(m2, w2, nil, true)

	// Halfway through 160ms transition (~80ms).
	for range 10 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
	}
	if !(w2.Items[0].Geom[2] > 110 && w2.Items[0].Geom[2] < 195) {
		t.Fatalf("expected Size FLIP width mid-transition between 100 and 200, got %v", w2.Items[0].Geom[2])
	}
	if math.Abs(float64(w2.Clips[0].Rect[2]-w2.Items[0].Geom[2])) > 0.1 {
		t.Fatalf("expected Clip size synced with Size FLIP: item=%v clip=%v", w2.Items[0].Geom[2], w2.Clips[0].Rect[2])
	}
	// Rotation + scale should make off-diagonal transform term H[1][0] non-zero.
	if math.Abs(float64(w2.Transforms[1].H[1][0])) < 0.05 {
		t.Fatalf("expected active animated rotation in transform matrix, got H=%+v", w2.Transforms[1].H)
	}

	// Finish transition (another 120ms) -> exact targets and 0 leases.
	for range 20 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
	}
	if bank.ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected TransitionSpec leases retired on settle, remaining=%d", bank.ActiveAnimLeaseCount())
	}
	if w2.Items[0].Geom[2] != 200 || w2.Items[0].Geom[3] != 80 {
		t.Fatalf("expected settled Size FLIP 200x80, got %vx%v", w2.Items[0].Geom[2], w2.Items[0].Geom[3])
	}

	// AnimFlagInstant snaps immediately with zero leases.
	w3, m3 := build(3, 50, 20, 1, 1, 0, flags|AnimFlagInstant)
	bank.InstallMeta(m3, w3)
	if bank.ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected 0 leases with AnimFlagInstant, got %d", bank.ActiveAnimLeaseCount())
	}
}

func TestAnimNodeInPlaceStorePatchAndSegmentRebasing(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 600, 400, 1)
	enc := NewEncoder()

	commit := func(gen uint64, bg2 [4]float32, full bool) CommitResult {
		txn := surf.BeginScene()
		txn.Gen = gen
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 600, 400, 1
		txn.FullReplace = full
		txn.HasExplicitDamage = true
		enc.BeginScene(txn, full)
		if full {
			// Segment 1: static prefix segment (shifts Segment 2 item slots).
			_ = enc.FillRect(geom.RectF{X: 0, Y: 0, W: 50, H: 50}, [4]float32{}, [4]float32{0.5, 0.5, 0.5, 1}, 0, scene.KindRect, 0)
			_ = enc.FillRect(geom.RectF{X: 60, Y: 0, W: 50, H: 50}, [4]float32{}, [4]float32{0.5, 0.5, 0.5, 1}, 0, scene.KindRect, 0)
			enc.CommitSegment(1, 0, 0, false, false, nil)
		}
		// Segment 2: animated node whose BgItemSlot must rebase past Segment 1.
		r := geom.RectF{X: 200, Y: 100, W: 80, H: 32}
		it := enc.FillRect(r, [4]float32{}, bg2, 0, scene.KindRect, 0)
		enc.AddAnimNode(AnimNode{
			Key:        999,
			Flags:      AnimFlagBg,
			Spring:     motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
			Rect:       r,
			Bg:         bg2,
			HasBgItem:  true,
			BgItemSlot: it.Slot,
		})
		enc.CommitSegment(2, 200, 100, false, true, nil)
		enc.EndScene()
		return surf.CommitScene(txn)
	}

	c1 := [4]float32{0.1, 0.1, 0.1, 1}
	c2 := [4]float32{0.9, 0.1, 0.1, 1}
	commit(1, c1, true)
	if _, err := surf.StepFrame(0, time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}

	// Second commit patches ONLY Segment 2 in-place (no FullReplace, no FullMaterialize).
	res := commit(2, c2, false)
	if res.FullMaterialize {
		t.Fatal("expected in-place patch for AnimNode property update, got FullMaterialize")
	}
	if !res.StructuralBindsDiff {
		t.Fatal("expected StructuralBindsDiff true when AnimNode Bg changed")
	}
	if surf.ChannelBank().ActiveAnimLeaseCount() != 1 {
		t.Fatalf("expected 1 active AnimNode lease after in-place commit, got %d", surf.ChannelBank().ActiveAnimLeaseCount())
	}

	// Advance 5 frames at 120Hz: verify rebased item slot animates without touching Segment 1 items.
	now := 2 * time.Millisecond
	for range 5 {
		now += 8 * time.Millisecond
		if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
			t.Fatalf("StepFrame anim: %v", err)
		}
	}
	ws := surf.WorkScene()
	if ws.Items[0].Color0 != ([4]float32{0.5, 0.5, 0.5, 1}) {
		t.Fatalf("Segment 1 item 0 corrupted by rebased AnimNode: %v", ws.Items[0].Color0)
	}
	seg2Start := surf.store.byID[2].itemStart
	if !(ws.Items[seg2Start].Color0[0] > 0.2 && ws.Items[seg2Start].Color0[0] < 0.85) {
		t.Fatalf("expected rebased Segment 2 item %d animating mid-flight, got %v", seg2Start, ws.Items[seg2Start].Color0)
	}

	// Settle to completion -> 0 active leases and exact target color.
	for range 120 {
		now += 8 * time.Millisecond
		if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
			t.Fatalf("StepFrame settle: %v", err)
		}
		if surf.ChannelBank().ActiveAnimLeaseCount() == 0 {
			break
		}
	}
	if surf.ChannelBank().ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected 0 active AnimNode leases after settle, got %d", surf.ChannelBank().ActiveAnimLeaseCount())
	}
	if ws.Items[seg2Start].Color0 != c2 {
		t.Fatalf("settled Segment 2 color = %v, want %v", ws.Items[seg2Start].Color0, c2)
	}
}

func TestAnimNodeReparentAndResizeSuppressFLIPAndComposeWithInteractive(t *testing.T) {
	bank := NewChannelBank()
	build := func(snap uint64, layoutW float32, x float64, parentKey uint64, bg, hoverBg [4]float32) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, layoutW, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: x, Y: 20, W: 80, H: 32}
			xf := enc.PushLocalTransform2D(scene.IdentityTransform(), true)
			it := enc.FillRect(r, [4]float32{}, bg, 0, scene.KindRect, 0)
			enc.BindChannel(ChannelBind{
				TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: it.Slot,
				NodeID: 88, NodeGen: 1, FromColor: bg, ToColor: hoverBg, Bounds: r,
			})
			enc.PopTransform()
			enc.AddAnimNode(AnimNode{
				Key:           88,
				ParentKey:     parentKey,
				Flags:         AnimFlagPos | AnimFlagBg,
				Spring:        motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
				Rect:          r,
				RelRect:       r,
				Bg:            bg,
				TransformSlot: xf,
				HasBgItem:     true,
				BgItemSlot:    it.Slot,
			})
		})
	}

	c1 := [4]float32{0.1, 0.1, 0.1, 1}
	c2 := [4]float32{0.9, 0.1, 0.1, 1}
	hv := [4]float32{0.5, 0.8, 1.0, 1}

	w1, m1 := build(1, 800, 0, 1, c1, hv)
	bank.InstallMeta(m1, w1)

	// Reparent (ParentKey 1 -> 2) suppresses Pos FLIP.
	w2, m2 := build(2, 800, 150, 2, c1, hv)
	bank.InstallMeta(m2, w2)
	if bank.ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected reparenting to suppress FLIP, got %d leases", bank.ActiveAnimLeaseCount())
	}

	// Window resize (800 -> 1000) suppresses Pos FLIP while still allowing Bg animation!
	w3, m3 := build(3, 1000, 300, 2, c2, hv)
	bank.InstallMeta(m3, w3)
	if bank.findPropLeaseLocked(88, animPropPosX) != nil {
		t.Fatal("expected window resize to suppress Pos FLIP lease")
	}
	if bank.findPropLeaseLocked(88, animPropBg) == nil {
		t.Fatal("expected visual Bg lease to still spawn on window resize")
	}

	// Interactive Hover composes cleanly over simultaneously animating Bg without being clobbered.
	bank.SetInteractiveStateMeta(m3, InteractiveState{HoveredChain: []uint64{88}, HoveredGen: 1})
	bank.StepAll(8*time.Millisecond, false)
	bank.applyMetaToScene(m3, w3, nil, true)
	if w3.Items[0].Color0 != hv {
		t.Fatalf("expected instant Hover (%v) to compose cleanly over animating Bg, got %v", hv, w3.Items[0].Color0)
	}
}

func TestAnimNodeShrinkSizeExpandsLayerOpAndSpanBounds(t *testing.T) {
	// Test both LayerGeo-absent (curXF == 0, Layout: false, Size: true) and LayerGeo-present (curXF != 0, Layout: true, Size: true).
	for _, withXF := range []bool{false, true} {
		name := "noLayerGeo"
		if withXF {
			name = "withLayerGeo"
		}
		t.Run(name, func(t *testing.T) {
			bank := NewChannelBank()
			grid := &DirtyGrid{}
			grid.Resize(800, 600)

			build := func(snap uint64, x, w float64) (*scene.GPUScene, *SceneMeta) {
				return testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
					var xf uint16
					if withXF {
						xf = enc.PushLocalTransform2D(scene.IdentityTransform(), false)
					}
					r := geom.RectF{X: x, Y: 40, W: w, H: 40}
					enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, Bounds: r})
					opIdx := uint32(enc.LastLayerOpIdx())
					if withXF {
						enc.AddLayerGeo(opIdx, xf, r)
					}
					cl := enc.PushClipRect([4]float32{float32(x), 40, float32(w), 40}, [4]float32{}, 0)
					it := enc.FillRect(r, [4]float32{}, [4]float32{0.2, 0.5, 0.9, 1}, 0, scene.KindRect, 0)
					enc.PopClip()
					enc.PopLayer()
					if withXF {
						enc.PopTransform()
					}
					flags := AnimFlagSize | AnimFlagOpacity
					if withXF {
						flags |= AnimFlagPos
					}
					enc.AddAnimNode(AnimNode{
						Key:           555,
						Flags:         flags,
						Spring:        motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
						Rect:          r,
						RelRect:       r,
						Opacity:       1,
						TransformSlot: xf,
						HasBgItem:     true,
						BgItemSlot:    it.Slot,
						BgBaseW:       float32(w),
						BgBaseH:       40,
						HasLayerOp:    true,
						LayerOpSlot:   opIdx,
						HasClip:       true,
						ClipSlot:      cl,
						ClipBaseW:     float32(w),
						ClipBaseH:     40,
					})
				})
			}

			w1, m1 := build(1, 100, 156)
			bank.applyMetaToScene(m1, w1, grid, true)

			// Shrink 156px -> 76px (and shift X 100 -> 140 when withXF).
			x2 := 100.0
			if withXF {
				x2 = 140.0
			}
			w2, m2 := build(2, x2, 76)
			bank.InstallMeta(m2, w2)

			// Step 3 frames (~24ms): LayerOp.Bounds.W and Span.Bounds.W must stay expanded to cover the animated width (> 100px, never clipped to 76px!).
			for range 3 {
				bank.StepAll(8*time.Millisecond, false)
				bank.applyMetaToScene(m2, w2, grid, true)
			}
			animW := float64(w2.Items[0].Geom[2])
			op := w2.LayerOps[0]
			sp := w2.Spans[op.SpanIdx]
			if animW <= 100 {
				t.Fatalf("expected item width mid-shrink > 100, got %v", animW)
			}
			if op.Bounds.W < animW-0.5 {
				t.Fatalf("LayerOp.Bounds.W clipped shrinking item: layerW=%v < itemW=%v", op.Bounds.W, animW)
			}
			if sp.Bounds.W < animW-0.5 {
				t.Fatalf("Span.Bounds.W clipped shrinking item: spanW=%v < itemW=%v", sp.Bounds.W, animW)
			}

			// Step until settled -> exact 76px LayerOp & Span bounds and 0 leases.
			for range 160 {
				active := bank.StepAll(8*time.Millisecond, false)
				bank.applyMetaToScene(m2, w2, grid, true)
				if !active && bank.ActiveAnimLeaseCount() == 0 {
					break
				}
			}
			if bank.ActiveAnimLeaseCount() != 0 {
				t.Fatalf("expected 0 active leases on settle, got %d", bank.ActiveAnimLeaseCount())
			}
			if math.Abs(w2.LayerOps[0].Bounds.W-76) > 1e-3 || math.Abs(w2.Spans[w2.LayerOps[0].SpanIdx].Bounds.W-76) > 1e-3 {
				t.Fatalf("expected settled LayerOp/Span width 76, got op=%v span=%v", w2.LayerOps[0].Bounds.W, w2.Spans[w2.LayerOps[0].SpanIdx].Bounds.W)
			}
		})
	}
}

func TestAnimTransformComposesWithBindTransform(t *testing.T) {
	bank := NewChannelBank()
	chX := bank.Create(ChanSpring, 50)
	chScale := bank.Create(ChanSpring, 0.8)

	build := func(snap uint64, sx, tx float32, bindTranslate bool) (*scene.GPUScene, *SceneMeta, uint16) {
		var xf uint16
		w, m := testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: 0, Y: 0, W: 100, H: 40}
			xf = enc.PushLocalTransform2D(scene.Transform2D{sx, 0, 0, sx, tx, 0}, false)
			_ = enc.FillRect(r, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, 0)
			if bindTranslate {
				enc.BindChannel(ChannelBind{
					TargetKind: TargetTransform2D, TargetSlot: uint32(xf),
					Channel: chX, AxisX: 1,
					BaseTransform: scene.Transform2D{sx, 0, 0, sx, tx, 0},
					Bounds:        r,
				})
			} else {
				enc.BindChannel(ChannelBind{
					TargetKind: TargetTransform2D, TargetSlot: uint32(xf),
					ChannelScale: chScale, HasScale: true, ScaleSpan: 1,
					BaseTransform: scene.Transform2D{sx, 0, 0, sx, tx, 0},
					Bounds:        r,
				})
			}
			enc.PopTransform()
			enc.AddAnimNode(AnimNode{
				Key:           707,
				Flags:         AnimFlagSX | AnimFlagSY | AnimFlagTX,
				UseTransition: true,
				Transition:    AnimTransitionFromMotion(motion.TransitionSpec{Duration: 200 * time.Millisecond}),
				Rect:          r,
				RelRect:       r,
				TX:            tx,
				SX:            sx,
				SY:            sx,
				TransformSlot: xf,
			})
		})
		return w, m, xf
	}

	// Case 1: Bind().TranslateX(chX=50) + Anim scaling 1.0 -> 2.0 (at midpoint 100ms, sx=1.5 AND tx must remain 50!).
	w1, m1, _ := build(1, 1.0, 0, true)
	bank.applyMetaToScene(m1, w1, nil, true)
	w2, m2, xf2 := build(2, 2.0, 0, true)
	bank.InstallMeta(m2, w2)
	bank.StepAll(100*time.Millisecond, false)
	bank.applyMetaToScene(m2, w2, nil, true)
	if gotSX := w2.Transforms[xf2].H[0][0]; math.Abs(float64(gotSX-1.5)) > 0.05 {
		t.Fatalf("case 1 mid-flight scale = %v, want ~1.5", gotSX)
	}
	if gotTX := w2.Transforms[xf2].H[0][3]; math.Abs(float64(gotTX-50)) > 0.5 {
		t.Fatalf("case 1 Anim scale clobbered Bind().TranslateX: got tx=%v, want 50", gotTX)
	}

	// Case 2: Bind().Scale(chScale=0.8) + Anim translating 0 -> 40 (at midpoint 100ms, tx=20 AND sx must remain 0.8!).
	bank2 := NewChannelBank()
	chScale2 := bank2.Create(ChanSpring, 0.8)
	build2 := func(snap uint64, tx float32) (*scene.GPUScene, *SceneMeta, uint16) {
		var xf uint16
		w, m := testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: 0, Y: 0, W: 100, H: 40}
			xf = enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, tx, 0}, false)
			_ = enc.FillRect(r, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, 0)
			enc.BindChannel(ChannelBind{
				TargetKind: TargetTransform2D, TargetSlot: uint32(xf),
				ChannelScale: chScale2, HasScale: true, ScaleSpan: 1,
				BaseTransform: scene.Transform2D{1, 0, 0, 1, tx, 0},
				Bounds:        r,
			})
			enc.PopTransform()
			enc.AddAnimNode(AnimNode{
				Key:           808,
				Flags:         AnimFlagTX,
				UseTransition: true,
				Transition:    AnimTransitionFromMotion(motion.TransitionSpec{Duration: 200 * time.Millisecond}),
				Rect:          r,
				RelRect:       r,
				TX:            tx,
				SX:            1,
				SY:            1,
				TransformSlot: xf,
			})
		})
		return w, m, xf
	}
	w3, m3, _ := build2(1, 0)
	bank2.applyMetaToScene(m3, w3, nil, true)
	w4, m4, xf4 := build2(2, 40)
	bank2.InstallMeta(m4, w4)
	bank2.StepAll(100*time.Millisecond, false)
	bank2.applyMetaToScene(m4, w4, nil, true)
	if gotTX := w4.Transforms[xf4].H[0][3]; math.Abs(float64(gotTX-20)) > 0.5 {
		t.Fatalf("case 2 mid-flight tx = %v, want ~20", gotTX)
	}
	if gotSX := w4.Transforms[xf4].H[0][0]; math.Abs(float64(gotSX-0.8)) > 0.02 {
		t.Fatalf("case 2 Anim translate clobbered Bind().Scale: got sx=%v, want 0.8", gotSX)
	}
}

func TestAnimColorUsesOklabInterpolation(t *testing.T) {
	bank := NewChannelBank()
	build := func(snap uint64, bg [4]float32) (*scene.GPUScene, *SceneMeta) {
		return testBuildScene(snap, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			r := geom.RectF{X: 10, Y: 10, W: 80, H: 40}
			it := enc.FillRect(r, [4]float32{}, bg, 0, scene.KindRect, 0)
			enc.AddAnimNode(AnimNode{
				Key:           909,
				Flags:         AnimFlagBg,
				UseTransition: true,
				Transition:    AnimTransitionFromMotion(motion.TransitionSpec{Duration: 200 * time.Millisecond}),
				Rect:          r,
				Bg:            bg,
				HasBgItem:     true,
				BgItemSlot:    it.Slot,
			})
		})
	}
	blue := [4]float32{0, 0, 1, 1}
	yellow := [4]float32{1, 1, 0, 1}
	w1, m1 := build(1, blue)
	bank.applyMetaToScene(m1, w1, nil, true)
	w2, m2 := build(2, yellow)
	bank.InstallMeta(m2, w2)
	bank.StepAll(100*time.Millisecond, false)
	bank.applyMetaToScene(m2, w2, nil, true)

	want := scene.OklabPremulLerp(blue, yellow, 0.5)
	got := w2.Items[0].Color0
	for c := range 4 {
		if math.Abs(float64(got[c]-want[c])) > 1e-3 {
			t.Fatalf("Anim Bg midpoint ch %d = %v, want Oklab %v (full got=%v want=%v)", c, got[c], want[c], got, want)
		}
	}
}

func TestAnimFlagSizeShrinkExpandsAndRestoresAncestorLayerOps(t *testing.T) {
	// 1. Nested ancestors (cached grandparent LayerOpPush + parent LayerOpEffect) without LayerGeo:
	//    must expand during child shrink, track downward tightly, and restore exact committed base Bounds on settle.
	t.Run("nested_ancestors_no_layer_geo", func(t *testing.T) {
		bank := NewChannelBank()
		grid := &DirtyGrid{}
		grid.Resize(800, 600)

		var gpOp, parOp, childOp uint32
		build := func(snap uint64, w, h float64) (*scene.GPUScene, *SceneMeta) {
			return testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
				r := geom.RectF{X: 20, Y: 30, W: w, H: h}
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.9, CacheKey: 77, Bounds: r})
				gpOp = uint32(enc.LastLayerOpIdx())
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpEffect, Opacity: 1, BlurRadius: 4, EffectPad: 8, Bounds: r})
				parOp = uint32(enc.LastLayerOpIdx())
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.8, Bounds: r})
				childOp = uint32(enc.LastLayerOpIdx())
				it := enc.FillRect(r, [4]float32{}, [4]float32{0.2, 0.6, 0.9, 1}, 0, scene.KindRect, 0)
				enc.PopLayer()
				enc.PopLayer()
				enc.PopLayer()

				enc.AddAnimNode(AnimNode{
					Key:         1001,
					Flags:       AnimFlagSize,
					Spring:      motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
					Rect:        r,
					RelRect:     r,
					HasBgItem:   true,
					BgItemSlot:  it.Slot,
					BgBaseW:     float32(w),
					BgBaseH:     float32(h),
					HasLayerOp:  true,
					LayerOpSlot: childOp,
				})
			})
		}

		w1, m1 := build(1, 200, 80)
		bank.applyMetaToScene(m1, w1, grid, true)

		// Shrink 200x80 -> 80x40 (committed ancestor LayerOps shrink tightly to 80x40).
		w2, m2 := build(2, 80, 40)
		bank.InstallMeta(m2, w2)

		// Early mid-shrink: both ancestors and child must expand to enclose animated item.
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, grid, true)
		midW1 := float64(w2.Items[0].Geom[2])
		midH1 := float64(w2.Items[0].Geom[3])
		if midW1 <= 150 || midH1 <= 60 {
			t.Fatalf("expected early mid-shrink size > 150x60, got %.1fx%.1f", midW1, midH1)
		}
		for _, idx := range []uint32{gpOp, parOp, childOp} {
			op := w2.LayerOps[idx]
			if op.Bounds.W < midW1-0.5 || op.Bounds.H < midH1-0.5 {
				t.Fatalf("layer %d clipped shrinking child: layer=%+v item=%.1fx%.1f", idx, op.Bounds, midW1, midH1)
			}
			if sp := w2.Spans[op.SpanIdx]; sp.Bounds.W < midW1-0.5 || sp.Bounds.H < midH1-0.5 {
				t.Fatalf("span for layer %d clipped shrinking child: span=%+v item=%.1fx%.1f", idx, sp.Bounds, midW1, midH1)
			}
		}

		// Later mid-shrink: ancestors must shrink downward tightly rather than staying stuck at peak.
		for range 8 {
			bank.StepAll(8*time.Millisecond, false)
			bank.applyMetaToScene(m2, w2, grid, true)
		}
		midW2 := float64(w2.Items[0].Geom[2])
		if !(midW2 > 82 && midW2 < midW1-20) {
			t.Fatalf("expected later mid-shrink width strictly between 82 and %.1f, got %.1f", midW1-20, midW2)
		}
		if w2.LayerOps[gpOp].Bounds.W >= midW1-5 || w2.LayerOps[parOp].Bounds.W >= midW1-5 {
			t.Fatalf("ancestor LayerOps stayed bloated at peak %.1f instead of tracking %.1f: gp=%+v par=%+v",
				midW1, midW2, w2.LayerOps[gpOp].Bounds, w2.LayerOps[parOp].Bounds)
		}

		// Step until settled: exact committed base bounds restored and 0 leaked ancestor entries!
		for range 200 {
			active := bank.StepAll(8*time.Millisecond, false)
			bank.applyMetaToScene(m2, w2, grid, true)
			if !active && bank.ActiveAnimLeaseCount() == 0 {
				break
			}
		}
		wantBase := geom.RectF{X: 20, Y: 30, W: 80, H: 40}
		for _, idx := range []uint32{gpOp, parOp, childOp} {
			if got := w2.LayerOps[idx].Bounds; got != wantBase {
				t.Fatalf("layer %d permanently bloated after settle: got %+v, want %+v", idx, got, wantBase)
			}
			if got := w2.Spans[w2.LayerOps[idx].SpanIdx].Bounds; got != wantBase {
				t.Fatalf("span for layer %d permanently bloated after settle: got %+v, want %+v", idx, got, wantBase)
			}
		}
		if len(bank.animAncestorBases) != 0 {
			t.Fatalf("expected 0 active animAncestorBases after settle, got %d", len(bank.animAncestorBases))
		}
	})

	// 2. Ancestor WITH LayerGeo whose transform translates simultaneously during child shrink.
	t.Run("ancestor_with_moving_layer_geo", func(t *testing.T) {
		bank := NewChannelBank()
		chX := bank.Create(ChanConst, 0)
		var parOp uint32

		build := func(snap uint64, w float64) (*scene.GPUScene, *SceneMeta) {
			return testBuildScene(snap, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
				r := geom.RectF{X: 10, Y: 20, W: w, H: 40}
				xf := enc.PushLocalTransform2D(scene.IdentityTransform(), false)
				enc.BindChannel(ChannelBind{
					TargetKind:    TargetTransform2D,
					TargetSlot:    uint32(xf),
					Channel:       chX,
					AxisX:         1,
					BaseTransform: scene.IdentityTransform(),
					Bounds:        r,
				})
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.7, Bounds: r})
				parOp = uint32(enc.LastLayerOpIdx())
				enc.AddLayerGeo(parOp, xf, r)
				it := enc.FillRect(r, [4]float32{}, [4]float32{0.8, 0.3, 0.2, 1}, 0, scene.KindRect, 0)
				enc.PopLayer()
				enc.PopTransform()

				enc.AddAnimNode(AnimNode{
					Key:        1002,
					Flags:      AnimFlagSize,
					Spring:     motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
					Rect:       r,
					RelRect:    r,
					ParentXF:   xf,
					HasBgItem:  true,
					BgItemSlot: it.Slot,
					BgBaseW:    float32(w),
					BgBaseH:    40,
				})
			})
		}

		w1, m1 := build(1, 200)
		bank.applyMetaToScene(m1, w1, nil, true)

		w2, m2 := build(2, 80)
		bank.InstallMeta(m2, w2)
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
		if w2.LayerOps[parOp].Bounds.W <= 150 {
			t.Fatalf("expected expanded ancestor LayerOp during shrink, got %+v", w2.LayerOps[parOp].Bounds)
		}

		// Translate parent +50px mid-shrink.
		bank.Set(chX, 50)
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(m2, w2, nil, true)
		if math.Abs(w2.LayerOps[parOp].Bounds.X-60) > 0.5 || w2.LayerOps[parOp].Bounds.W <= 120 {
			t.Fatalf("expected translated+expanded ancestor at X=60 W>120, got %+v", w2.LayerOps[parOp].Bounds)
		}

		// Settle -> exact translated committed bounds {60, 20, 80, 40}.
		for range 200 {
			active := bank.StepAll(8*time.Millisecond, false)
			bank.applyMetaToScene(m2, w2, nil, true)
			if !active && bank.ActiveAnimLeaseCount() == 0 {
				break
			}
		}
		want := geom.RectF{X: 60, Y: 20, W: 80, H: 40}
		if got := w2.LayerOps[parOp].Bounds; got != want {
			t.Fatalf("settled moving ancestor LayerOp = %+v, want %+v", got, want)
		}
		if len(bank.animAncestorBases) != 0 {
			t.Fatalf("expected 0 animAncestorBases after settle, got %d", len(bank.animAncestorBases))
		}
	})

	// 3. Retained-segment CommitScene (unrelated sibling in-place patch) mid-shrink must NOT
	//    capture the temporarily expanded ancestor bounds as permanent base bounds!
	t.Run("retained_segment_commit_mid_shrink", func(t *testing.T) {
		surf := NewSurface(&software.Renderer{}, 600, 400, 1)
		defer surf.Destroy()
		enc := NewEncoder()
		var ancOpIdx int32

		commit := func(gen uint64, childW float64, badgeCol [4]float32, full bool) {
			txn := surf.BeginScene()
			txn.Gen = gen
			txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 600, 400, 1
			txn.FullReplace = full
			txn.HasExplicitDamage = true
			enc.BeginScene(txn, full)
			if full {
				r := geom.RectF{X: 10, Y: 10, W: childW, H: 40}
				enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.85, Bounds: r})
				ancOpIdx = enc.LastLayerOpIdx()
				it := enc.FillRect(r, [4]float32{}, [4]float32{0.2, 0.5, 0.8, 1}, 0, scene.KindRect, 0)
				enc.PopLayer()
				enc.AddAnimNode(AnimNode{
					Key:        1003,
					Flags:      AnimFlagSize,
					Spring:     motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
					Rect:       r,
					RelRect:    r,
					HasBgItem:  true,
					BgItemSlot: it.Slot,
					BgBaseW:    float32(childW),
					BgBaseH:    40,
				})
				enc.CommitSegment(1, 0, 0, false, false, nil)
			}
			// Segment 2: unrelated sibling badge patched in-place mid-shrink.
			enc.FillRect(geom.RectF{X: 300, Y: 10, W: 30, H: 30}, [4]float32{}, badgeCol, 0, scene.KindRect, 0)
			enc.CommitSegment(2, 300, 10, false, true, nil)
			enc.EndScene()
			surf.CommitScene(txn)
		}

		now := time.Millisecond
		commit(1, 200, [4]float32{0.1, 0.1, 0.1, 1}, true)
		_, _ = surf.StepFrame(0, now)

		// Shrink child 200 -> 80.
		commit(2, 80, [4]float32{0.1, 0.1, 0.1, 1}, true)
		now += 8 * time.Millisecond
		_, _ = surf.StepFrame(8*time.Millisecond, now)
		expandedW := surf.WorkScene().LayerOps[ancOpIdx].Bounds.W
		if expandedW <= 150 {
			t.Fatalf("expected expanded ancestor mid-shrink > 150, got %v", expandedW)
		}

		// Patch ONLY unrelated Segment 2 in-place while Segment 1 is retained mid-shrink!
		commit(3, 80, [4]float32{0.9, 0.2, 0.2, 1}, false)
		now += 8 * time.Millisecond
		_, _ = surf.StepFrame(8*time.Millisecond, now)

		// Step until settled -> ancestor MUST restore to 80 (never permanently stuck at expandedW!).
		for range 200 {
			now += 8 * time.Millisecond
			_, _ = surf.StepFrame(8*time.Millisecond, now)
			if surf.ChannelBank().ActiveAnimLeaseCount() == 0 {
				break
			}
		}
		if got := surf.WorkScene().LayerOps[ancOpIdx].Bounds.W; math.Abs(got-80) > 1e-3 {
			t.Fatalf("retained ancestor permanently bloated after mid-shrink sibling commit: got W=%v, want 80 (was expanded to %v)", got, expandedW)
		}
		if len(surf.ChannelBank().animAncestorBases) != 0 {
			t.Fatalf("expected 0 animAncestorBases after settle, got %d", len(surf.ChannelBank().animAncestorBases))
		}
	})

	// 4. Ancestor WITH LayerGeo under a translated channel + mid-shrink CommitScene
	//    (both full rebuild and retained-segment in-place patch).
	for _, fullRebuild := range []bool{true, false} {
		mode := "retained_patch"
		if fullRebuild {
			mode = "full_rebuild"
		}
		t.Run("layer_geo_mid_shrink_commit_"+mode, func(t *testing.T) {
			surf := NewSurface(&software.Renderer{}, 600, 400, 1)
			defer surf.Destroy()
			chX := surf.CreateChannel(ChanConst, 50)
			enc := NewEncoder()
			var ancOpIdx int32

			commit := func(gen uint64, childW float64, badgeCol [4]float32, full bool) {
				txn := surf.BeginScene()
				txn.Gen = gen
				txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 600, 400, 1
				txn.FullReplace = full
				txn.HasExplicitDamage = true
				enc.BeginScene(txn, full)
				if full {
					r := geom.RectF{X: 10, Y: 20, W: childW, H: 40}
					xf := enc.PushLocalTransform2D(scene.IdentityTransform(), false)
					enc.BindChannel(ChannelBind{
						TargetKind:    TargetTransform2D,
						TargetSlot:    uint32(xf),
						Channel:       chX,
						AxisX:         1,
						BaseTransform: scene.IdentityTransform(),
						Bounds:        r,
					})
					enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.85, Bounds: r})
					ancOpIdx = enc.LastLayerOpIdx()
					enc.AddLayerGeo(uint32(ancOpIdx), xf, r)
					it := enc.FillRect(r, [4]float32{}, [4]float32{0.2, 0.5, 0.8, 1}, 0, scene.KindRect, 0)
					enc.PopLayer()
					enc.PopTransform()
					enc.AddAnimNode(AnimNode{
						Key:        1004,
						Flags:      AnimFlagSize,
						Spring:     motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1},
						Rect:       r,
						RelRect:    r,
						ParentXF:   xf,
						HasBgItem:  true,
						BgItemSlot: it.Slot,
						BgBaseW:    float32(childW),
						BgBaseH:    40,
					})
					enc.CommitSegment(1, 0, 0, false, false, nil)
				}
				enc.FillRect(geom.RectF{X: 400, Y: 20, W: 30, H: 30}, [4]float32{}, badgeCol, 0, scene.KindRect, 0)
				enc.CommitSegment(2, 400, 20, false, true, nil)
				enc.EndScene()
				surf.CommitScene(txn)
			}

			now := time.Millisecond
			commit(1, 200, [4]float32{0.1, 0.1, 0.1, 1}, true)
			_, _ = surf.StepFrame(0, now)
			if got := surf.WorkScene().LayerOps[ancOpIdx].Bounds; got != (geom.RectF{X: 60, Y: 20, W: 200, H: 40}) {
				t.Fatalf("initial projected ancestor bounds = %+v, want {60,20,200,40}", got)
			}

			// Start shrink 200 -> 80.
			commit(2, 80, [4]float32{0.1, 0.1, 0.1, 1}, true)
			now += 8 * time.Millisecond
			_, _ = surf.StepFrame(8*time.Millisecond, now)
			prevApplied := surf.WorkScene().LayerOps[ancOpIdx].Bounds
			if math.Abs(prevApplied.X-60) > 1e-3 || prevApplied.W <= 150 {
				t.Fatalf("expected mid-shrink projected ancestor at X=60 W>150, got %+v", prevApplied)
			}

			// Trigger mid-shrink CommitScene (either full rebuild OR retained-segment patch).
			commit(3, 80, [4]float32{0.9, 0.2, 0.2, 1}, fullRebuild)
			now += 8 * time.Millisecond
			// Step animation and inspect DirtyGrid BEFORE Commit() via bank/surface.
			if !fullRebuild {
				// On retained patch, verify old prevApplied right edge is damaged during StepFrame.
				_, _ = surf.StepFrame(8*time.Millisecond, now)
				sl := surf.dirty.slots[surf.dirty.ringCursor]
				if !sl.full {
					coveredOldRight := false
					for i := 0; i < sl.count; i++ {
						dr := sl.rects[i]
						if dr.X <= prevApplied.X+1e-2 && dr.X+dr.W >= prevApplied.X+prevApplied.W-1e-2 {
							coveredOldRight = true
							break
						}
					}
					if !coveredOldRight {
						t.Fatalf("retained mid-shrink commit skipped damaging old appliedBounds %+v; dirty slot=%+v", prevApplied, sl.rects[:sl.count])
					}
				}
			} else {
				_, _ = surf.StepFrame(8*time.Millisecond, now)
			}
			midAfterCommit := surf.WorkScene().LayerOps[ancOpIdx].Bounds
			if math.Abs(midAfterCommit.X-60) > 1e-3 || midAfterCommit.W <= 120 {
				t.Fatalf("post-commit ancestor corrupted (expected projected X=60 W>120), got %+v", midAfterCommit)
			}

			// Step until settled -> MUST settle to exact projected {60, 20, 80, 40} (NOT unprojected {10, 20, 80, 40}!).
			for range 200 {
				now += 8 * time.Millisecond
				_, _ = surf.StepFrame(8*time.Millisecond, now)
				if surf.ChannelBank().ActiveAnimLeaseCount() == 0 {
					break
				}
			}
			want := geom.RectF{X: 60, Y: 20, W: 80, H: 40}
			if got := surf.WorkScene().LayerOps[ancOpIdx].Bounds; got != want {
				t.Fatalf("settled LayerGeo ancestor after %s = %+v, want %+v", mode, got, want)
			}
			if len(surf.ChannelBank().animAncestorBases) != 0 {
				t.Fatalf("expected 0 animAncestorBases after settle, got %d", len(surf.ChannelBank().animAncestorBases))
			}
		})
	}
}
