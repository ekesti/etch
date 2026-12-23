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

func TestSC10RT01RetainedSegmentSettlesAnimAndInteractiveLeasesAfterUnrelatedCommit(t *testing.T) {
	t.Run("interactive_lease_settles_on_retained_prefix_after_unrelated_tail_commit", func(t *testing.T) {
		surf := NewSurface(&software.Renderer{}, 400, 300, 1)
		enc := NewEncoder()
		baseCol := [4]float32{0.1, 0.2, 0.3, 1}
		hoverCol := [4]float32{0.9, 0.8, 0.1, 1}

		// Frame 1: Seg 10 (retained prefix with hover bg) + Seg 20 (unrelated sibling).
		txn := surf.BeginScene()
		txn.Gen = 1
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 400, 300, 1
		txn.FullReplace = true
		txn.FullDamage = true
		txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
		enc.BeginScene(txn, true)
		it10 := enc.FillRect(geom.RectF{X: 10, Y: 10, W: 50, H: 30}, [4]float32{}, baseCol, 0, scene.KindRect, scene.BucketUnified)
		testBindHoverColor(enc, it10, 100, 1, baseCol, hoverCol, geom.RectF{X: 10, Y: 10, W: 50, H: 30}, 300, 30)
		enc.CommitSegment(10, 10, 10, false, false, nil)
		enc.FillRect(geom.RectF{X: 100, Y: 10, W: 50, H: 30}, [4]float32{}, [4]float32{0.5, 0.5, 0.5, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(20, 100, 10, false, false, nil)
		enc.EndScene()
		surf.CommitScene(txn)
		_, _ = surf.StepFrame(0, 10*time.Millisecond)

		// Enter hover and advance mid-transition so retained Seg 10's work.Items[0].Color0 is non-base.
		testSetHoverTarget(surf.ChannelBank(), surf.ActiveMeta(), 100, 1)
		_, _ = surf.StepFrame(32*time.Millisecond, 42*time.Millisecond)
		midCol := surf.WorkScene().Items[0].Color0
		if midCol == baseCol {
			t.Fatalf("expected mid-hover color != baseCol, got %+v", midCol)
		}

		// Exit hover, AND in the same frame commit an unrelated structural tail update on Seg 20
		// (triggering InstallMeta + ReapplyActiveLeases, clearing hasApplied while Seg 10 is retained!).
		testSetHoverTarget(surf.ChannelBank(), surf.ActiveMeta(), 0, 0)
		txn = surf.BeginScene()
		txn.Gen = 2
		txn.HasExplicitDamage = true
		txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
		enc.BeginScene(txn, false)
		enc.FillRect(geom.RectF{X: 100, Y: 10, W: 50, H: 30}, [4]float32{}, [4]float32{0.6, 0.6, 0.6, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.FillRect(geom.RectF{X: 160, Y: 10, W: 50, H: 30}, [4]float32{}, [4]float32{0.7, 0.7, 0.7, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(20, 100, 10, false, false, nil)
		enc.EndScene()
		surf.CommitScene(txn)

		// Settle the exit spring in one step (e.g. reducedMotion or long step).
		surf.SetReducedMotion(true)
		_, _ = surf.StepFrame(16*time.Millisecond, 58*time.Millisecond)

		if got := surf.WorkScene().Items[0].Color0; got != baseCol {
			t.Fatalf("RT-01: retained Seg 10 stayed stuck at %+v instead of settling to baseCol %+v", got, baseCol)
		}
		if got := surf.ChannelBank().ActiveInteractiveLeaseCount(); got != 0 {
			t.Fatalf("expected 0 active interactive leases after settle, got %d", got)
		}
	})

	t.Run("anim_node_lease_settles_on_retained_prefix_after_unrelated_tail_commit", func(t *testing.T) {
		surf := NewSurface(&software.Renderer{}, 400, 300, 1)
		enc := NewEncoder()
		c0 := [4]float32{0.1, 0.1, 0.9, 1}
		c1 := [4]float32{0.9, 0.1, 0.1, 1}

		commitSegs := func(gen uint64, col10 [4]float32, seg20Rects int, full, update10 bool) {
			txn := surf.BeginScene()
			txn.Gen = gen
			txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 400, 300, 1
			txn.FullReplace = full
			txn.FullDamage = full
			txn.HasExplicitDamage = true
			txn.Order = []OrderEntry{{ID: 10, BaseClip: scene.ClipNone}, {ID: 20, BaseClip: scene.ClipNone}}
			enc.BeginScene(txn, full)
			if update10 {
				it := enc.FillRect(geom.RectF{X: 10, Y: 10, W: 40, H: 40}, [4]float32{}, col10, 0, scene.KindRect, scene.BucketUnified)
				enc.AddAnimNode(AnimNode{
					Key:           77,
					Flags:         AnimFlagBg,
					Rect:          geom.RectF{X: 10, Y: 10, W: 40, H: 40},
					HasBgItem:     true,
					BgItemSlot:    it.Slot,
					Bg:            col10,
					UseTransition: true,
					Transition:    AnimTransitionSpec{Duration: 100 * time.Millisecond},
				})
				enc.CommitSegment(10, 10, 10, false, false, nil)
			}
			for i := range seg20Rects {
				enc.FillRect(geom.RectF{X: float64(100 + i*20), Y: 10, W: 15, H: 15}, [4]float32{}, [4]float32{0.4, 0.4, 0.4, 1}, 0, scene.KindRect, scene.BucketUnified)
			}
			enc.CommitSegment(20, 100, 10, false, false, nil)
			enc.EndScene()
			surf.CommitScene(txn)
		}

		commitSegs(1, c0, 1, true, true)
		_, _ = surf.StepFrame(0, 10*time.Millisecond)

		// Transition Seg 10 from c0 -> c1 and step halfway (50ms) so retained slot holds midpoint color.
		commitSegs(2, c1, 1, false, true)
		_, _ = surf.StepFrame(50*time.Millisecond, 60*time.Millisecond)
		mid := surf.WorkScene().Items[0].Color0
		if mid == c0 || mid == c1 {
			t.Fatalf("expected midpoint color between c0 and c1, got %+v", mid)
		}

		// Commit unrelated structural change on Seg 20 (Seg 10 retained!) right before Seg 10 settles.
		commitSegs(3, c1, 3, false, false)
		_, _ = surf.StepFrame(60*time.Millisecond, 120*time.Millisecond)

		if got := surf.WorkScene().Items[0].Color0; got != c1 {
			t.Fatalf("RT-01: retained Seg 10 AnimNode stuck at %+v instead of final c1 %+v", got, c1)
		}
		if got := surf.ChannelBank().ActiveAnimLeaseCount(); got != 0 {
			t.Fatalf("expected 0 active anim leases after settle, got %d", got)
		}
	})
}

func TestSC10RT11PreIdleWallDTDoesNotVaporizeDelaysOutsideInStepFrame(t *testing.T) {
	t.Run("idle_to_active_delay", func(t *testing.T) {
		surf := NewSurface(&software.Renderer{}, 400, 300, 1)
		testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, nil)

		// Frame 1 establishes lastStepNow = 10ms, then surface idles for 10 seconds.
		_, _ = surf.StepFrame(0, 10*time.Millisecond)

		// Arm delayed Transition and delayed Tween OUTSIDE BeginSyncFrame..EndSyncFrame (e.g. click handler).
		trCh := surf.CreateChannel(ChanTransition, 0)
		twCh := surf.CreateChannel(ChanTween, 0)
		surf.AnimateChannel(trCh, 1, AnimSpec{
			Kind:       ChanTransition,
			Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond, Delay: 300 * time.Millisecond},
		})
		surf.AnimateChannel(twCh, 1, AnimSpec{
			Kind:  ChanTween,
			Tween: motion.TweenSpec{Duration: 200 * time.Millisecond, Delay: 300 * time.Millisecond},
		})

		// Frame 2 after 10s idle pause: wallDT = 10s, dt = 16ms.
		// Neither Delay may be vaporized by pre-idle wallDT!
		_, _ = surf.StepFrame(16*time.Millisecond, 10*time.Second+16*time.Millisecond)

		if v, ok := surf.ChannelBank().Value(trCh); !ok || v != 0 || !surf.ChannelBank().IsActive(trCh) {
			t.Fatalf("RT-11: ChanTransition delay vaporized after idle: val=%v active=%v", v, surf.ChannelBank().IsActive(trCh))
		}
		if v, ok := surf.ChannelBank().Value(twCh); !ok || v != 0 || !surf.ChannelBank().IsActive(twCh) {
			t.Fatalf("RT-11: ChanTween delay vaporized after idle: val=%v active=%v", v, surf.ChannelBank().IsActive(twCh))
		}
		if wake, ok := surf.ChannelBank().NextWake(); !ok || wake < 250*time.Millisecond {
			t.Fatalf("expected sparse remaining delay wake >= 250ms, got (%v, %v)", wake, ok)
		}
	})

	t.Run("active_tween_restart_and_transition_retarget_delay", func(t *testing.T) {
		surf := NewSurface(&software.Renderer{}, 400, 300, 1)
		testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, nil)

		blinkCh := surf.CreateChannel(ChanTween, 1)
		blinkSpec := AnimSpec{
			Kind: ChanTween,
			Tween: motion.TweenSpec{
				Duration:  1060 * time.Millisecond,
				CurveKind: motion.CurveStep,
				Repeat:    -1,
			},
		}
		trCh := surf.CreateChannel(ChanTransition, 0)
		surf.AnimateChannel(blinkCh, 0, blinkSpec)
		surf.AnimateChannel(trCh, 1, AnimSpec{
			Kind:       ChanTransition,
			Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond, Delay: 800 * time.Millisecond},
		})

		tNow := 10 * time.Millisecond
		_, _ = surf.StepFrame(0, tNow)
		if v, _ := surf.ChannelBank().Value(blinkCh); v != 1 {
			t.Fatalf("initial blink value = %v, want 1", v)
		}

		// Simulate 600ms sparse sleep (> 530ms half-period), then keydown restarts the ALREADY-ACTIVE
		// blink tween and retargets the ALREADY-ACTIVE transition with a fresh 300ms delay outside inStepFrame.
		tNow += 600 * time.Millisecond
		surf.AnimateChannel(blinkCh, 0, blinkSpec)
		surf.AnimateChannel(trCh, 0.5, AnimSpec{
			Kind:       ChanTransition,
			Transition: motion.TransitionSpec{Duration: 200 * time.Millisecond, Delay: 300 * time.Millisecond},
		})
		_, _ = surf.StepFrame(16*time.Millisecond, tNow)

		if v, _ := surf.ChannelBank().Value(blinkCh); v != 1 {
			t.Fatalf("RT-11: active CurveStep tween restart flipped prematurely on 600ms wallDT: got %v, want 1", v)
		}
		if v, _ := surf.ChannelBank().Value(trCh); v != 0 || !surf.ChannelBank().IsActive(trCh) {
			t.Fatalf("RT-11: active ChanTransition retarget with Delay>0 vaporized by 600ms wallDT: val=%v active=%v", v, surf.ChannelBank().IsActive(trCh))
		}
		if wake, ok := surf.ChannelBank().NextWake(); !ok || wake < 250*time.Millisecond {
			t.Fatalf("RT-11: expected sparse wake >= 250ms after active retarget/restart, got (%v, %v)", wake, ok)
		}
	})
}

func TestSC10RT12AnimNodeDelaySparseWakeMT22FreshWallAndZeroSettleVSync(t *testing.T) {
	mr := &mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}}
	ms := &mockDriverSurface{}
	surf := NewSurface(mr, 400, 300, 1)
	surf.AttachConn(&content.Conn{Surface: ms, Post: func(fn func()) { fn() }})
	defer surf.Destroy()

	c0 := [4]float32{0.1, 0.2, 0.3, 1}
	c1 := [4]float32{0.8, 0.4, 0.1, 1}

	commitColor := func(gen uint64, col [4]float32) {
		testCommitSurface(surf, 1, gen, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			it := enc.FillRect(geom.RectF{X: 10, Y: 10, W: 40, H: 40}, [4]float32{}, col, 0, scene.KindRect, scene.BucketUnified)
			enc.AddAnimNode(AnimNode{
				Key:           88,
				Flags:         AnimFlagBg,
				Rect:          geom.RectF{X: 10, Y: 10, W: 40, H: 40},
				HasBgItem:     true,
				BgItemSlot:    it.Slot,
				Bg:            col,
				UseTransition: true,
				Transition:    AnimTransitionSpec{Duration: 120 * time.Millisecond, Delay: 250 * time.Millisecond},
			})
		})
	}

	commitColor(1, c0)
	_, _ = surf.StepFrame(0, 10*time.Millisecond)

	// Idle for 10 seconds, then trigger AnimNode transition with 250ms Delay.
	commitColor(2, c1)
	reqBefore := len(ms.requests)
	_, _ = surf.StepFrame(16*time.Millisecond, 10*time.Second+16*time.Millisecond)

	// 1. MT-22 freshWall guard: 10s pre-idle wallDT MUST NOT vaporize the 250ms Delay!
	if got := surf.WorkScene().Items[0].Color0; got != c0 {
		t.Fatalf("MT-22: AnimNode delay vaporized by pre-idle wallDT: color=%+v want %+v", got, c0)
	}
	// 2. RT-12: During delay, NextWake returns sparse delay (>200ms) and NO VSync FramePaced spin is scheduled!
	if surf.ChannelBank().HasImmediateMotion() {
		t.Fatal("RT-12: HasImmediateMotion unexpectedly true during AnimNode transition Delay")
	}
	if d, ok := surf.ChannelBank().NextWake(); !ok || d < 200*time.Millisecond {
		t.Fatalf("RT-12: NextWake during Delay = (%v, %v), want >= 200ms", d, ok)
	}
	if len(ms.requests) != reqBefore {
		t.Fatalf("RT-12: scheduled %d VSync requests during sparse AnimNode Delay, want 0", len(ms.requests)-reqBefore)
	}
	if surf.MotionActive() {
		t.Fatal("RT-12: MotionActive should be false while sleeping through AnimNode Delay")
	}

	// 3. Advance wall-clock past the remaining delay (250ms): transition enters active interpolation!
	_, _ = surf.StepFrame(16*time.Millisecond, 10*time.Second+266*time.Millisecond)
	if !surf.ChannelBank().HasImmediateMotion() {
		t.Fatal("expected AnimNode transition to enter immediate motion after wall-clock delay")
	}

	// 4. Advance to settle: final color applied, 0 leases, motionHint == false, NO extra VSync request!
	reqBeforeSettle := len(ms.requests)
	_, _ = surf.StepFrame(200*time.Millisecond, 10*time.Second+466*time.Millisecond)
	if got := surf.WorkScene().Items[0].Color0; got != c1 {
		t.Fatalf("expected final AnimNode color %+v on settle, got %+v", c1, got)
	}
	if surf.ChannelBank().ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected 0 active anim leases after settle, got %d", surf.ChannelBank().ActiveAnimLeaseCount())
	}
	if surf.MotionActive() {
		t.Fatal("RT-12: MotionActive remained true on AnimNode settle frame")
	}
	if len(ms.requests) != reqBeforeSettle {
		t.Fatalf("RT-12: wasted %d follow-up VSync frame requests on AnimNode settle, want 0", len(ms.requests)-reqBeforeSettle)
	}
}

func TestSC10RT16CommitSceneLiveTransformsAndAdvanceRenderSplitMT22(t *testing.T) {
	surf := NewSurface(&software.Renderer{}, 800, 600, 1)
	enc := NewEncoder()
	scrollCh := surf.CreateChannel(ChanScroll, 120)
	surf.ConfigureScroll(scrollCh, motion.ScrollSpec{MaxOffset: 2000, ViewportSize: 600})

	commitScene := func(gen uint64, portalY float64, badgeAlpha float32, full bool) uint16 {
		txn := surf.BeginScene()
		txn.Gen = gen
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
		txn.FullReplace = full
		txn.FullDamage = full
		txn.HasExplicitDamage = true
		enc.BeginScene(txn, true)
		// Base scroll transform is emitted as identity (scroll = 0), matching ui/emit_node.go:821.
		scrollXF := enc.PushTransform2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, true)
		enc.ResetOpenSegmentBase()
		enc.BindChannel(ChannelBind{
			TargetKind:    TargetTransform2D,
			Channel:       scrollCh,
			TargetSlot:    uint32(scrollXF),
			BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0},
			AxisY:         -1,
			Bounds:        geom.RectF{W: 400, H: 600},
		})
		enc.FillRect(geom.RectF{X: 20, Y: 200, W: 80, H: 30}, [4]float32{}, [4]float32{0.2, 0.4, 0.8, badgeAlpha}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopTransform()
		enc.CommitSegment(10, 0, 0, false, false, nil)

		// Anchored portal segment at portalY.
		enc.ResetOpenSegmentBase()
		enc.FillRect(geom.RectF{X: 120, Y: portalY, W: 60, H: 30}, [4]float32{}, [4]float32{0.9, 0.2, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(20, 0, 0, false, false, nil)

		txn.Order = []OrderEntry{
			{ID: 10, BaseXF: scrollXF, BaseClip: scene.ClipNone},
			{ID: 20, BaseXF: 0, BaseClip: scene.ClipNone},
		}
		enc.EndScene()
		surf.CommitScene(txn)
		return scrollXF
	}

	// 1. RT-16: Immediately after CommitScene (BEFORE StepFrame!), WorkScene().Transforms[scrollXF]
	//    MUST reflect live scrollCh = 120 (ty = -120), NOT stale scroll = 0!
	scrollXF := commitScene(1, 80, 1.0, true)
	if gotTY := surf.WorkScene().Transforms[scrollXF].H[1][3]; math.Abs(float64(gotTY-(-120))) > 1e-3 {
		t.Fatalf("RT-16: post-CommitScene transform ty = %v before StepFrame, want -120", gotTY)
	}
	_, _ = surf.StepFrame(0, 16*time.Millisecond)

	// 2. MT-22 #1: Unrelated CommitScene with unchanged scrollCh MUST keep live ty = -120
	//    AND report XFMutated == false on AdvanceChannels (no false portal re-emit).
	scrollXF = commitScene(2, 80, 0.5, false)
	if gotTY := surf.WorkScene().Transforms[scrollXF].H[1][3]; math.Abs(float64(gotTY-(-120))) > 1e-3 {
		t.Fatalf("RT-16: post-rebuild transform ty = %v, want -120", gotTY)
	}
	adv := surf.AdvanceChannels(16*time.Millisecond, 32*time.Millisecond)
	if adv.XFMutated || surf.ChannelBank().AnyXFMutated() {
		t.Fatalf("MT-22: unchanged scroll CommitScene falsely reported XFMutated=true")
	}
	_, _ = surf.RenderFrame(32 * time.Millisecond)

	commitPortalOnly := func(gen uint64, portalY float64, scrollXF uint16) {
		txn := surf.BeginScene()
		txn.Gen = gen
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 800, 600, 1
		txn.HasExplicitDamage = true
		enc.BeginScene(txn, false)
		enc.ResetOpenSegmentBase()
		enc.FillRect(geom.RectF{X: 120, Y: portalY, W: 60, H: 30}, [4]float32{}, [4]float32{0.9, 0.2, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.CommitSegment(20, 0, 0, false, false, nil)
		txn.Order = []OrderEntry{
			{ID: 10, BaseXF: scrollXF, BaseClip: scene.ClipNone},
			{ID: 20, BaseXF: 0, BaseClip: scene.ClipNone},
		}
		enc.EndScene()
		surf.CommitScene(txn)
	}

	// 3. MT-22 #2: Scroll changes 120 -> 240 AND two CommitScenes run before AdvanceChannels:
	//    AdvanceChannels MUST still report XFMutated == true!
	surf.SetChannel(scrollCh, 240)
	scrollXF = commitScene(3, 80, 0.8, false)
	// Second retained-prefix CommitScene (updates only portal segment 20) before AdvanceChannels:
	commitPortalOnly(4, 85, scrollXF)
	if gotTY := surf.WorkScene().Transforms[scrollXF].H[1][3]; math.Abs(float64(gotTY-(-240))) > 1e-3 {
		t.Fatalf("RT-16: post-scroll CommitScene ty = %v, want -240", gotTY)
	}
	adv = surf.AdvanceChannels(16*time.Millisecond, 48*time.Millisecond)
	if !adv.XFMutated || !surf.ChannelBank().AnyXFMutated() {
		t.Fatal("MT-22: consecutive CommitScenes suppressed AnyXFMutated after scroll change")
	}
	_, _ = surf.RenderFrame(48 * time.Millisecond)

	// 4. Two-phase AdvanceChannels -> syncAnchoredPortals retained-prefix CommitScene -> RenderFrame:
	//    Verify same-frame portal placement AND that DirtyTransformRanges for retained scrollXF
	//    survive the inter-phase CommitScene into RenderFrame!
	surf.SetChannel(scrollCh, 300)
	adv = surf.AdvanceChannels(16*time.Millisecond, 64*time.Millisecond)
	if !adv.XFMutated {
		t.Fatal("expected AdvanceChannels XFMutated=true after scroll 240->300")
	}
	if gotTY := surf.WorkScene().Transforms[scrollXF].H[1][3]; math.Abs(float64(gotTY-(-300))) > 1e-3 {
		t.Fatalf("AdvanceChannels transform ty = %v, want -300", gotTY)
	}
	// Simulate Wave 3 syncAnchoredPortals updating ONLY portal segment 20 (segment 10 retained!)
	// BEFORE RenderFrame.
	commitPortalOnly(5, 300, scrollXF)
	// DirtyTransformRanges MUST still cover scrollXF after the inter-phase CommitScene!
	xfCovered := false
	for _, r := range surf.WorkScene().DirtyTransformRanges {
		if uint32(scrollXF) >= r.Start && uint32(scrollXF) < r.Start+r.Count {
			xfCovered = true
			break
		}
	}
	if !xfCovered {
		t.Fatalf("inter-phase CommitScene wiped DirtyTransformRanges for retained scrollXF=%d (ranges=%v)", scrollXF, surf.WorkScene().DirtyTransformRanges)
	}
	rendered, err := surf.RenderFrame(64 * time.Millisecond)
	if err != nil || !rendered {
		t.Fatalf("RenderFrame failed: rendered=%v err=%v", rendered, err)
	}
	// Portal item (slot 1) MUST already be at Y=300 in the rendered WorkScene on THIS frame!
	if gotY := surf.WorkScene().Items[1].Geom[1]; gotY != 300 {
		t.Fatalf("same-frame inter-phase CommitScene portal Y = %v, want 300", gotY)
	}
	if !surf.ChannelBank().AnyXFMutated() {
		t.Fatal("expected AnyXFMutated preserved across RenderFrame inter-phase CommitScene")
	}
}
