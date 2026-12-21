package rt

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/motion"
)

func TestInteractiveCompositingHoverPressFocusAndScale(t *testing.T) {
	bank := NewChannelBank()
	grid := &DirtyGrid{}
	grid.Resize(800, 600)

	baseBg := [4]float32{0.2, 0.2, 0.2, 1}
	hoverBg := [4]float32{0.4, 0.4, 0.4, 1}
	pressBg := [4]float32{0.1, 0.3, 0.9, 1}

	baseBorder := [4]float32{0.3, 0.3, 0.3, 1}
	hoverBorder := [4]float32{0.6, 0.6, 0.6, 1}
	focusRing := [4]float32{0.0, 0.6, 1.0, 1}

	baseFg := [4]float32{0.9, 0.9, 0.9, 1}
	pressFg := [4]float32{1.0, 1.0, 0.5, 1}

	r := geom.RectF{X: 100, Y: 50, W: 80, H: 32}
	ox, oy := float32(r.X+r.W/2), float32(r.Y+r.H/2)
	spring := motion.SpringSpec{Stiffness: 500, Damping: 40, Mass: 1}

	var xfSlot uint16
	work, meta := testBuildScene(1, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xfSlot = enc.PushLocalTransform2D(scene.IdentityTransform(), true)
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.9, Bounds: r})
		opIdx := uint32(enc.LastLayerOpIdx())
		bgIt := enc.FillRectBorderFlags(r, [4]float32{6, 6, 6, 6}, baseBg, 2, baseBorder, 0, scene.KindRect, 0, 0)
		fgIt := enc.FillRect(geom.RectF{X: 110, Y: 58, W: 60, H: 16}, [4]float32{}, baseFg, 0, scene.KindRect, 0)
		enc.PopLayer()
		enc.PopTransform()

		// Hover: Bg + Border + Opacity + TranslateY(-2)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: bgIt.Slot,
			NodeID: 10, NodeGen: 1, FromColor: baseBg, ToColor: hoverBg, Bounds: r,
			SpringStiffness: 500, SpringDamping: 40, SpringMass: 1,
		})
		enc.BindChannel(ChannelBind{
			TargetKind: TargetBorderColor, EventMask: EventHover, ItemSlot: bgIt.Slot,
			NodeID: 10, NodeGen: 1, FromColor: baseBorder, ToColor: hoverBorder, Bounds: r,
			SpringStiffness: 500, SpringDamping: 40, SpringMass: 1,
		})
		enc.BindChannel(ChannelBind{
			TargetKind: TargetLayerOpacity, EventMask: EventHover, TargetSlot: opIdx,
			NodeID: 10, NodeGen: 1, FromScalar: [4]float32{0.9}, ToScalar: [4]float32{1.0}, Bounds: r,
			SpringStiffness: 500, SpringDamping: 40, SpringMass: 1,
		})
		enc.BindInteractiveTransform(xfSlot, 10, 1, EventHover, 0, -2, 1, 1, false, true, ox, oy, r, spring)

		// Press: Bg + Fg + Scale(0.95)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor, EventMask: EventPress, ItemSlot: bgIt.Slot,
			NodeID: 10, NodeGen: 1, FromColor: baseBg, ToColor: pressBg, Bounds: r,
			SpringStiffness: 500, SpringDamping: 40, SpringMass: 1,
		})
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor, EventMask: EventPress, ItemSlot: fgIt.Slot,
			NodeID: 10, NodeGen: 1, FromColor: baseFg, ToColor: pressFg, Bounds: r,
			SpringStiffness: 500, SpringDamping: 40, SpringMass: 1,
		})
		enc.BindInteractiveTransform(xfSlot, 10, 1, EventPress, 0, 0, 0.95, 0.95, true, true, ox, oy, r, spring)

		// FocusVisible: Focus ring Border (priority over Hover border).
		enc.BindChannel(ChannelBind{
			TargetKind: TargetBorderColor, EventMask: EventFocusVisible, ItemSlot: bgIt.Slot,
			NodeID: 10, NodeGen: 1, FromColor: baseBorder, ToColor: focusRing, Bounds: r,
			SpringStiffness: 500, SpringDamping: 40, SpringMass: 1,
		})
	})

	bank.InstallMeta(meta, work)
	if bank.ActiveInteractiveLeaseCount() != 0 {
		t.Fatalf("expected 0 idle interactive leases, got %d", bank.ActiveInteractiveLeaseCount())
	}

	stepUntilSettled := func(maxFrames int) {
		for range maxFrames {
			active := bank.StepAll(8*time.Millisecond, false)
			bank.applyMetaToScene(meta, work, grid, true)
			if !active {
				return
			}
		}
	}

	// 1. FocusVisible ONLY -> focus ring animates to focusRing; Bg stays baseBg; Transform stays identity.
	bank.SetInteractiveStateMeta(meta, InteractiveState{FocusedNode: 10, FocusedGen: 1, FocusVisible: true})
	stepUntilSettled(120)
	if math.Abs(float64(work.Items[0].Param[2]-focusRing[1])) > 0.01 || math.Abs(float64(work.Items[0].Param[3]-focusRing[2])) > 0.01 {
		t.Fatalf("expected FocusVisible border = %v, got Param=%v", focusRing, work.Items[0].Param)
	}
	if work.Items[0].Color0 != baseBg {
		t.Fatalf("expected Bg unchanged on FocusVisible, got %v", work.Items[0].Color0)
	}

	// 2. Add Hover while still FocusVisible -> Bg=hoverBg, Opacity=1.0, TY=-2, AND Focus ring stays focusRing!
	bank.SetInteractiveStateMeta(meta, InteractiveState{
		HoveredChain: []uint64{10}, HoveredGen: 1,
		FocusedNode: 10, FocusedGen: 1, FocusVisible: true,
	})
	stepUntilSettled(120)
	if math.Abs(float64(work.Items[0].Color0[0]-hoverBg[0])) > 0.01 {
		t.Fatalf("expected Hover Bg = %v, got %v", hoverBg, work.Items[0].Color0)
	}
	if math.Abs(float64(work.LayerOps[0].Opacity-1.0)) > 0.01 {
		t.Fatalf("expected Hover Opacity = 1.0, got %v", work.LayerOps[0].Opacity)
	}
	if math.Abs(float64(work.Items[0].Param[3]-focusRing[2])) > 0.01 {
		t.Fatalf("expected FocusVisible ring preserved over Hover border, got Param=%v", work.Items[0].Param)
	}
	if math.Abs(float64(work.Transforms[xfSlot].H[1][3]-(-2))) > 0.05 {
		t.Fatalf("expected Hover TranslateY=-2, got H[1][3]=%v", work.Transforms[xfSlot].H[1][3])
	}

	// 3. Add Press while still Hovered + FocusVisible -> Press Bg + Press Fg + Scale(0.95) + Hover TY(-2) + Focus ring!
	bank.SetInteractiveStateMeta(meta, InteractiveState{
		HoveredChain: []uint64{10}, HoveredGen: 1,
		PressedNode: 10, PressedGen: 1,
		FocusedNode: 10, FocusedGen: 1, FocusVisible: true,
	})
	stepUntilSettled(120)
	if math.Abs(float64(work.Items[0].Color0[2]-pressBg[2])) > 0.01 {
		t.Fatalf("expected Press Bg priority over Hover, got %v want %v", work.Items[0].Color0, pressBg)
	}
	if math.Abs(float64(work.Items[1].Color0[2]-pressFg[2])) > 0.01 {
		t.Fatalf("expected Press Fg = %v, got %v", pressFg, work.Items[1].Color0)
	}
	if math.Abs(float64(work.Items[0].Param[3]-focusRing[2])) > 0.01 {
		t.Fatalf("expected FocusVisible ring preserved while pressed, got Param=%v", work.Items[0].Param)
	}
	xf := work.Transforms[xfSlot]
	if math.Abs(float64(xf.H[0][0]-0.95)) > 0.01 || math.Abs(float64(xf.H[1][1]-0.95)) > 0.01 {
		t.Fatalf("expected Press Scale=0.95, got sx=%v sy=%v", xf.H[0][0], xf.H[1][1])
	}
	// Center (ox, oy) shifted only by Hover TY=-2 (because Scale 0.95 is centered around (ox, oy)!).
	cx := xf.H[0][0]*ox + xf.H[0][1]*oy + xf.H[0][3]
	cy := xf.H[1][0]*ox + xf.H[1][1]*oy + xf.H[1][3]
	if math.Abs(float64(cx-ox)) > 0.1 || math.Abs(float64(cy-(oy-2))) > 0.1 {
		t.Fatalf("expected Scale centered at (%v,%v) + Hover TY(-2) -> (%v,%v), got (%v,%v)", ox, oy, ox, oy-2, cx, cy)
	}

	// 4. Release Press while still Hovered + Focused -> smoothly transitions from pressBg to hoverBg (never dipping below min(press,hover)!).
	bank.SetInteractiveStateMeta(meta, InteractiveState{
		HoveredChain: []uint64{10}, HoveredGen: 1,
		FocusedNode: 10, FocusedGen: 1, FocusVisible: true,
	})
	for range 6 {
		bank.StepAll(8*time.Millisecond, false)
		bank.applyMetaToScene(meta, work, grid, true)
		// Blue channel must stay monotonically between hoverBg[2]=0.4 and pressBg[2]=0.9 (never flashing baseBg[2]=0.2!).
		if work.Items[0].Color0[2] < hoverBg[2]-0.02 {
			t.Fatalf("Press->Hover release flashed toward baseBg: got %v", work.Items[0].Color0)
		}
	}
	stepUntilSettled(120)
	if math.Abs(float64(work.Items[0].Color0[0]-hoverBg[0])) > 0.01 {
		t.Fatalf("expected settled release back to hoverBg %v, got %v", hoverBg, work.Items[0].Color0)
	}
	if math.Abs(float64(work.Transforms[xfSlot].H[0][0]-1.0)) > 0.01 {
		t.Fatalf("expected Press Scale restored to 1.0 on release, got %v", work.Transforms[xfSlot].H[0][0])
	}

	// 5. Clear ALL interactive states -> settle to exact base values and 0 active leases!
	bank.SetInteractiveStateMeta(meta, InteractiveState{})
	stepUntilSettled(150)
	if bank.ActiveInteractiveLeaseCount() != 0 {
		t.Fatalf("expected 0 idle interactive leases after clear, got %d", bank.ActiveInteractiveLeaseCount())
	}
	if work.Items[0].Color0 != baseBg {
		t.Fatalf("expected baseBg restored, got %v want %v", work.Items[0].Color0, baseBg)
	}
	if work.Items[1].Color0 != baseFg {
		t.Fatalf("expected baseFg restored, got %v want %v", work.Items[1].Color0, baseFg)
	}
	if math.Abs(float64(work.LayerOps[0].Opacity-0.9)) > 1e-4 {
		t.Fatalf("expected base Opacity 0.9 restored, got %v", work.LayerOps[0].Opacity)
	}
	if math.Abs(float64(work.Transforms[xfSlot].H[0][0]-1.0)) > 1e-4 || math.Abs(float64(work.Transforms[xfSlot].H[1][3])) > 1e-4 {
		t.Fatalf("expected identity transform restored, got H=%+v", work.Transforms[xfSlot].H)
	}
}

func TestSurfaceEndToEndInteractiveRoutingAndFocusState(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 400, 300, 1)
	enc := NewEncoder()

	r := geom.RectF{X: 40, Y: 40, W: 100, H: 40}
	baseBg := [4]float32{0.2, 0.2, 0.2, 1}
	hoverBg := [4]float32{0.5, 0.5, 0.5, 1}
	pressBg := [4]float32{0.1, 0.4, 0.9, 1}
	baseBorder := [4]float32{0, 0, 0, 0}
	focusBorder := [4]float32{0.1, 0.7, 1.0, 1}

	var xfSlot uint16
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 400, 300, 1
	txn.FullReplace = true
	enc.BeginScene(txn, true)
	xfSlot = enc.PushLocalTransform2D(scene.IdentityTransform(), true)
	it := enc.FillRectBorderFlags(r, [4]float32{4, 4, 4, 4}, baseBg, 2, baseBorder, 0, scene.KindRect, 0, 0)
	enc.AddHit(hit.Region{NodeID: 55, Gen: 1, Bounds: r, Flags: hit.FlagHoverable | hit.FlagPressable | hit.FlagFocusable})
	enc.BindChannel(ChannelBind{
		TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: it.Slot,
		NodeID: 55, NodeGen: 1, FromColor: baseBg, ToColor: hoverBg, Bounds: r,
	})
	enc.BindChannel(ChannelBind{
		TargetKind: TargetParamColor, EventMask: EventPress, ItemSlot: it.Slot,
		NodeID: 55, NodeGen: 1, FromColor: baseBg, ToColor: pressBg, Bounds: r,
	})
	enc.BindInteractiveTransform(xfSlot, 55, 1, EventPress, 0, 1, 0.96, 0.96, true, true, 90, 60, r, motion.SpringSpec{Instant: true})
	enc.BindChannel(ChannelBind{
		TargetKind: TargetBorderColor, EventMask: EventFocusVisible, ItemSlot: it.Slot,
		NodeID: 55, NodeGen: 1, FromColor: baseBorder, ToColor: focusBorder, Bounds: r,
	})
	enc.PopTransform()
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)

	now := time.Millisecond
	if _, err := surf.StepFrame(0, now); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	if surf.ChannelBank().ActiveInteractiveLeaseCount() != 0 {
		t.Fatalf("expected 0 idle leases, got %d", surf.ChannelBank().ActiveInteractiveLeaseCount())
	}

	// PointerMove into button -> Hover activates instantaneously with zero L2 rebuild.
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 90, Y: 60}, now)
	if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("hover StepFrame: %v", err)
	}
	if surf.WorkScene().Items[0].Color0 != hoverBg {
		t.Fatalf("expected hoverBg %v after PointerMove, got %v", hoverBg, surf.WorkScene().Items[0].Color0)
	}

	// PointerDown -> Press activates (pressBg + scale 0.96 + ty 1).
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 90, Y: 60, Button: 0, Buttons: 1}, now)
	if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("press StepFrame: %v", err)
	}
	if surf.WorkScene().Items[0].Color0 != pressBg {
		t.Fatalf("expected pressBg %v after PointerDown, got %v", pressBg, surf.WorkScene().Items[0].Color0)
	}
	if math.Abs(float64(surf.WorkScene().Transforms[xfSlot].H[0][0]-0.96)) > 1e-3 {
		t.Fatalf("expected Press scale 0.96, got %v", surf.WorkScene().Transforms[xfSlot].H[0][0])
	}

	// PointerUp -> Press retires, Hover stays active, scale returns to 1.0.
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 90, Y: 60, Button: 0}, now)
	if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("release StepFrame: %v", err)
	}
	if surf.WorkScene().Items[0].Color0 != hoverBg {
		t.Fatalf("expected hoverBg restored on PointerUp, got %v", surf.WorkScene().Items[0].Color0)
	}
	if math.Abs(float64(surf.WorkScene().Transforms[xfSlot].H[0][0]-1.0)) > 1e-3 {
		t.Fatalf("expected scale restored to 1.0 on PointerUp, got %v", surf.WorkScene().Transforms[xfSlot].H[0][0])
	}

	// SetFocusState(55, 1, true) -> FocusVisible ring activates while Hover stays!
	surf.SetFocusState(55, 1, true)
	now += 16 * time.Millisecond
	if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("focus StepFrame: %v", err)
	}
	if math.Abs(float64(surf.WorkScene().Items[0].Param[3]-focusBorder[2])) > 1e-3 {
		t.Fatalf("expected focusBorder applied on SetFocusState, got Param=%v", surf.WorkScene().Items[0].Param)
	}

	// SurfaceBlur clears hover, press, and focusVisible -> 0 idle leases!
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceBlur}, now)
	if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("blur StepFrame: %v", err)
	}
	if surf.ChannelBank().ActiveInteractiveLeaseCount() != 0 {
		t.Fatalf("expected 0 active leases after SurfaceBlur, got %d", surf.ChannelBank().ActiveInteractiveLeaseCount())
	}
	if surf.WorkScene().Items[0].Color0 != baseBg {
		t.Fatalf("expected baseBg restored after SurfaceBlur, got %v", surf.WorkScene().Items[0].Color0)
	}

	// Commit focus state via SceneTxn.HasFocusState -> FocusVisible ring activates on CommitScene.
	txn2 := surf.BeginScene()
	txn2.Gen = 2
	txn2.HasFocusState = true
	txn2.FocusedNode = 55
	txn2.FocusedGen = 1
	txn2.FocusVisible = true
	surf.CommitScene(txn2)
	now += 16 * time.Millisecond
	if _, err := surf.StepFrame(8*time.Millisecond, now); err != nil {
		t.Fatalf("txn focus StepFrame: %v", err)
	}
	if math.Abs(float64(surf.WorkScene().Items[0].Param[3]-focusBorder[2])) > 1e-3 {
		t.Fatalf("expected SceneTxn.HasFocusState to activate focusBorder, got Param=%v", surf.WorkScene().Items[0].Param)
	}
}

func TestInteractiveTransformScalePriorityAndMinimalDamage(t *testing.T) {
	bank := NewChannelBank()
	grid := &DirtyGrid{}
	grid.Resize(800, 600)

	r := geom.RectF{X: 200, Y: 100, W: 100, H: 40}
	ox, oy := float32(250), float32(120)
	sp := motion.SpringSpec{Stiffness: 600, Damping: 42, Mass: 1}

	var xfSlot uint16
	work, meta := testBuildScene(1, 800, 600, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xfSlot = enc.PushLocalTransform2D(scene.IdentityTransform(), true)
		_ = enc.FillRect(r, [4]float32{}, [4]float32{0.4, 0.4, 0.4, 1}, 0, scene.KindRect, 0)
		enc.BindInteractiveTransform(xfSlot, 77, 1, EventHover, 0, 0, 1.04, 1.04, true, true, ox, oy, r, sp)
		enc.BindInteractiveTransform(xfSlot, 77, 1, EventPress, 0, 0, 0.96, 0.96, true, true, ox, oy, r, sp)
		enc.PopTransform()
	})
	bank.InstallMeta(meta, work)

	settle := func() (lastDmg geom.RectF) {
		for range 120 {
			active := bank.StepAll(8*time.Millisecond, false)
			_, dmg := bank.applyMetaToScene(meta, work, grid, true)
			if dmg.W > 0 {
				lastDmg = unionRectF(lastDmg, dmg)
			}
			if !active {
				return lastDmg
			}
		}
		return lastDmg
	}

	// Hover -> Scale 1.04 with minimal damage around r.
	grid.Commit()
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{77}, HoveredGen: 1})
	dmg := settle()
	if math.Abs(float64(work.Transforms[xfSlot].H[0][0]-1.04)) > 0.01 {
		t.Fatalf("expected Hover scale 1.04, got %v", work.Transforms[xfSlot].H[0][0])
	}
	if dmg.W <= 0 || dmg.W > 130 || dmg.H > 70 {
		t.Fatalf("expected minimal transform damage near 100x40 rect, got %+v", dmg)
	}

	// Press while Hovered -> Scale reaches exact 0.96 (Press wins over Hover).
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{77}, HoveredGen: 1, PressedNode: 77, PressedGen: 1})
	settle()
	if math.Abs(float64(work.Transforms[xfSlot].H[0][0]-0.96)) > 0.01 {
		t.Fatalf("expected Press scale 0.96 over Hover 1.04, got %v", work.Transforms[xfSlot].H[0][0])
	}

	// Release Press while still Hovered -> returns to exact 1.04.
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{77}, HoveredGen: 1})
	settle()
	if math.Abs(float64(work.Transforms[xfSlot].H[0][0]-1.04)) > 0.01 {
		t.Fatalf("expected release back to Hover scale 1.04, got %v", work.Transforms[xfSlot].H[0][0])
	}

	// Clear all -> settles back to 1.0 with 0 active leases.
	bank.SetInteractiveStateMeta(meta, InteractiveState{})
	settle()
	if bank.ActiveInteractiveLeaseCount() != 0 {
		t.Fatalf("expected 0 interactive leases after settle, got %d", bank.ActiveInteractiveLeaseCount())
	}
	if math.Abs(float64(work.Transforms[xfSlot].H[0][0]-1.0)) > 1e-4 {
		t.Fatalf("expected identity scale 1.0 after settle, got %v", work.Transforms[xfSlot].H[0][0])
	}
}

func TestInteractiveColorUsesOklab(t *testing.T) {
	bank := NewChannelBank()
	blue := [4]float32{0, 0, 1, 1}
	yellow := [4]float32{1, 1, 0, 1}
	r := geom.RectF{X: 10, Y: 10, W: 80, H: 40}
	work, meta := testBuildScene(1, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		it := enc.FillRectBorderFlags(r, [4]float32{}, blue, 2, blue, 0, scene.KindRect, 0, 0)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetParamColor, EventMask: EventHover, ItemSlot: it.Slot,
			NodeID: 31, NodeGen: 1, FromColor: blue, ToColor: yellow, Bounds: r,
			SpringStiffness: 200, SpringDamping: 26, SpringMass: 1,
		})
		enc.BindChannel(ChannelBind{
			TargetKind: TargetBorderColor, EventMask: EventHover, ItemSlot: it.Slot,
			NodeID: 31, NodeGen: 1, FromColor: blue, ToColor: yellow, Bounds: r,
			SpringStiffness: 200, SpringDamping: 26, SpringMass: 1,
		})
	})
	bank.InstallMeta(meta, work)
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{31}, HoveredGen: 1})
	bank.StepAll(48*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, nil, true)

	// Retrieve spring weight from the active hover lease and compare against OklabPremulLerp.
	w := float32(bank.interactiveLeases[0].spring.Value())
	if w <= 0.1 || w >= 0.9 {
		t.Fatalf("unexpected mid-flight interactive weight %v", w)
	}
	want := scene.OklabPremulLerp(blue, yellow, w)
	gotBg := work.Items[0].Color0
	gotBorder := [3]float32{work.Items[0].Param[1], work.Items[0].Param[2], work.Items[0].Param[3]}
	for c := range 4 {
		if math.Abs(float64(gotBg[c]-want[c])) > 1e-3 {
			t.Fatalf("interactive Bg ch %d = %v, want Oklab %v (w=%v)", c, gotBg[c], want[c], w)
		}
	}
	for c := range 3 {
		if math.Abs(float64(gotBorder[c]-want[c])) > 1e-3 {
			t.Fatalf("interactive Border ch %d = %v, want Oklab %v (w=%v)", c, gotBorder[c], want[c], w)
		}
	}
}

func TestBindInteractiveTransformSuppressHoverAndOutSpring(t *testing.T) {
	bank := NewChannelBank()
	r := geom.RectF{X: 20, Y: 20, W: 100, H: 40}
	var xfSupp, xfOut uint16
	work, meta := testBuildScene(1, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		xfSupp = enc.PushLocalTransform2D(scene.IdentityTransform(), false)
		_ = enc.FillRect(r, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, 0)
		enc.BindInteractiveTransform(xfSupp, 91, 1, EventHover, 10, 0, 1.1, 1.1, true, false, 0, 0, r, motion.SpringSpec{Instant: true}, InteractiveTransformOpts{SuppressHover: true})
		enc.BindInteractiveTransform(xfSupp, 91, 1, EventPress, 0, 0, 0.95, 0.95, true, false, 0, 0, r, motion.SpringSpec{Instant: true})
		enc.PopTransform()

		xfOut = enc.PushLocalTransform2D(scene.IdentityTransform(), false)
		_ = enc.FillRect(r, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, 0)
		enc.BindInteractiveTransform(
			xfOut, 92, 1, EventHover, 0, 0, 1.1, 1.1, true, false, 0, 0, r,
			motion.SpringSpec{Stiffness: 200, Damping: 26, Mass: 1},
			InteractiveTransformOpts{HasOutSpring: true, OutSpring: motion.SpringSpec{Instant: true}},
		)
		enc.PopTransform()
	})
	bank.InstallMeta(meta, work)

	// Node 91: Hover is suppressed, so scale remains 1.0; Press still scales to 0.95.
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{91}, HoveredGen: 1})
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, nil, true)
	if math.Abs(float64(work.Transforms[xfSupp].H[0][0]-1.0)) > 1e-4 {
		t.Fatalf("SuppressHover failed on BindInteractiveTransform: got scale=%v, want 1.0", work.Transforms[xfSupp].H[0][0])
	}
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{91}, HoveredGen: 1, PressedNode: 91, PressedGen: 1})
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, nil, true)
	if math.Abs(float64(work.Transforms[xfSupp].H[0][0]-0.95)) > 1e-4 {
		t.Fatalf("Press transform failed with SuppressHover: got scale=%v, want 0.95", work.Transforms[xfSupp].H[0][0])
	}

	// Node 92: Hover enters via spring (not instant), then HoverOut snaps instantly via OutSpring{Instant: true}.
	bank.SetInteractiveStateMeta(meta, InteractiveState{HoveredChain: []uint64{92}, HoveredGen: 1})
	bank.StepAll(16*time.Millisecond, false)
	bank.applyMetaToScene(meta, work, nil, true)
	if got := work.Transforms[xfOut].H[0][0]; got <= 1.0 || got >= 1.099 {
		t.Fatalf("expected spring hover-in intermediate scale in (1.0, 1.1), got %v", got)
	}
	bank.SetInteractiveStateMeta(meta, InteractiveState{})
	bank.StepAll(0, false)
	bank.applyMetaToScene(meta, work, nil, true)
	if got := work.Transforms[xfOut].H[0][0]; math.Abs(float64(got-1.0)) > 1e-4 {
		t.Fatalf("expected instant HoverOut snap back to 1.0, got %v", got)
	}
}

func TestSurfaceFocusPreserveRestoreAcrossWindowBlur(t *testing.T) {
	surf := NewSurface(nil, 400, 200, 1)
	defer surf.Destroy()

	baseBorder := [4]float32{0.2, 0.2, 0.2, 1}
	focusBorder := [4]float32{0.1, 0.5, 1.0, 1}
	r := geom.RectF{X: 20, Y: 20, W: 100, H: 40}
	testCommitSurface(surf, 1, 1, 400, 200, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		it := enc.FillRectBorderFlags(r, [4]float32{}, [4]float32{0.1, 0.1, 0.1, 1}, 2, baseBorder, 0, scene.KindRect, 0, 0)
		enc.BindChannel(ChannelBind{
			TargetKind: TargetBorderColor, EventMask: EventFocusVisible, ItemSlot: it.Slot,
			NodeID: 55, NodeGen: 3, FromColor: baseBorder, ToColor: focusBorder, Bounds: r,
		})
	})

	now := 16 * time.Millisecond
	surf.SetFocusState(55, 3, true)
	_, _ = surf.StepFrame(16*time.Millisecond, now)
	if id, gen, vis := surf.FocusState(); id != 55 || gen != 3 || !vis {
		t.Fatalf("initial FocusState = (%d, %d, %v), want (55, 3, true)", id, gen, vis)
	}

	// Window blur hides L1 focus visuals and clears active focus-visible leases.
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceBlur}, now)
	_, _ = surf.StepFrame(16*time.Millisecond, now)
	if id, _, vis := surf.FocusState(); id != 0 || vis {
		t.Fatalf("after SurfaceBlur FocusState = (%d, %v), want (0, false)", id, vis)
	}
	if surf.ChannelBank().ActiveInteractiveLeaseCount() != 0 {
		t.Fatalf("expected 0 active leases while blurred, got %d", surf.ChannelBank().ActiveInteractiveLeaseCount())
	}

	// Window refocus restores L1 focusedNode, focusedGen, focusVisible, Router.Focused, and :focus-visible lease!
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceFocus}, now)
	_, _ = surf.StepFrame(16*time.Millisecond, now)
	if id, gen, vis := surf.FocusState(); id != 55 || gen != 3 || !vis {
		t.Fatalf("after SurfaceFocus FocusState = (%d, %d, %v), want (55, 3, true)", id, gen, vis)
	}
	if surf.Router().Focused() != 55 {
		t.Fatalf("after SurfaceFocus Router.Focused = %d, want 55", surf.Router().Focused())
	}
	if got := surf.WorkScene().Items[0].Param[3]; math.Abs(float64(got-focusBorder[2])) > 1e-3 {
		t.Fatalf("after SurfaceFocus expected focusBorder restored, got Param=%v", surf.WorkScene().Items[0].Param)
	}

	// Explicit SetFocusState while blurred overrides saved blur focus.
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceBlur}, now)
	surf.SetFocusState(0, 0, false)
	now += 16 * time.Millisecond
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceFocus}, now)
	if id, _, vis := surf.FocusState(); id != 0 || vis {
		t.Fatalf("explicit clear while blurred should not restore old focus, got (%d, %v)", id, vis)
	}
}
