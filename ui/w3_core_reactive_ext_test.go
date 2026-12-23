package ui

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/motion"
	sysinput "ekesti.dev/etch/sys/input"
)

// UIEMIT-03: L2 pointer capture (SetCapture, Selectable, OnPan mid-drag disable)
// stays synchronized with L1 hit.Router capture state.
func TestPointerCaptureSyncedWithL1RouterAndPanDisable(t *testing.T) {
	t.Run("SetCaptureAndReleaseSyncedToRouter", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 200, 1)
		var targetID NodeID
		moves := 0
		ups := 0
		v := newView(surf, func(c *Ctx) {
			Box(c).Size(Px(300), Px(200)).Body(func() {
				targetID = Box(c).Size(Px(60), Px(40)).Input(Input{
					OnPointerDown: func(ev *InputEvent) {
						ev.SetCapture()
					},
					OnPointerMove: func(ev *InputEvent) {
						moves++
					},
					OnPointerUp: func(ev *InputEvent) {
						ups++
						ev.ReleaseCapture()
					},
				}).id
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: 20, Y: 20}, 20*time.Millisecond)
		if got := surf.Router().Captured(); got != uint64(targetID) {
			t.Fatalf("after SetCapture: Router.Captured() = %d, want %d", got, targetID)
		}
		// Move far outside target bounds; L1 router must route move to captured node.
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, Buttons: 1, X: 250, Y: 180}, 30*time.Millisecond)
		if moves == 0 {
			t.Fatalf("expected captured node to receive out-of-bounds PointerMove")
		}
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, Button: 0, X: 250, Y: 180}, 40*time.Millisecond)
		if ups == 0 {
			t.Fatalf("expected captured node to receive out-of-bounds PointerUp")
		}
		if got := surf.Router().Captured(); got != 0 {
			t.Fatalf("after ReleaseCapture: Router.Captured() = %d, want 0", got)
		}
	})

	t.Run("PanDisableMidDragClearsL1RouterCapture", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 200, 1)
		enabled := NewState(true)
		panMoves := 0
		panCancels := 0
		underClicks := 0
		var panID NodeID
		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(300), Px(200)).Body(func() {
				panID = Box(c).Size(Px(100), Px(100)).OnPan(PanOpts{
					Disabled: !enabled.Get(c),
					Slop:     1,
					OnPan: func(e *PanEvent) {
						switch e.Phase {
						case PanMove:
							panMoves++
						case PanCancel:
							panCancels++
						}
					},
				}).id
				Box(c).Size(Px(100), Px(100)).OnClick(func(*InputEvent) {
					underClicks++
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: 20, Y: 20}, 20*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, Buttons: 1, X: 35, Y: 20}, 25*time.Millisecond)
		if panMoves == 0 || surf.Router().Captured() != uint64(panID) {
			t.Fatalf("expected active pan capture: panMoves=%d captured=%d want=%d", panMoves, surf.Router().Captured(), panID)
		}

		// Disable pan mid-drag and rebuild.
		enabled.Set(false)
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		if got := surf.Router().Captured(); got != 0 {
			t.Fatalf("mid-drag pan disable leaked L1 Router.Captured() = %d, want 0", got)
		}
		// Drain v.Post(OnCancel) scheduled during build.
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		if panCancels != 1 {
			t.Fatalf("expected OnCancel once on mid-drag disable, got %d", panCancels)
		}
		// Clicking sibling box must now work immediately without stale L1 capture.
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: 150, Y: 50}, 40*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, Button: 0, X: 150, Y: 50}, 48*time.Millisecond)
		if underClicks != 1 {
			t.Fatalf("sibling click after mid-drag pan disable = %d, want 1", underClicks)
		}
	})
}

// UIEMIT-10: PreventDefault on PointerDown must prevent focus transfer in BOTH L2 and L1.
func TestPointerDownPreventDefaultKeepsL1AndL2FocusSynced(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 120, 1)
	var firstRef Ref
	var firstID, secondID NodeID
	v := newView(surf, func(c *Ctx) {
		Row(c).Size(Px(300), Px(120)).Body(func() {
			firstID = Box(c).Ref(&firstRef).Size(Px(100), Px(60)).Focusable().id
			secondID = Box(c).Size(Px(100), Px(60)).Focusable().OnPointerDown(func(ev *InputEvent) {
				ev.PreventDefault()
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	firstRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v.focusedID() != firstID || surf.Router().Focused() != uint64(firstID) {
		t.Fatalf("initial focus mismatch: L2=%d L1=%d want=%d", v.focusedID(), surf.Router().Focused(), firstID)
	}

	// PointerDown on second focusable calls PreventDefault; focus must stay on first in BOTH L2 and L1.
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: 140, Y: 30}, 40*time.Millisecond)
	if v.focusedID() != firstID {
		t.Fatalf("L2 focus moved to %d despite PreventDefault, want %d", v.focusedID(), firstID)
	}
	if surf.Router().Focused() != uint64(firstID) {
		t.Fatalf("L1 Router focus desynced to %d (second=%d), want %d", surf.Router().Focused(), secondID, firstID)
	}
}

// UIEMIT-11: Interactive{Press: ...} without Go click/pointer/focus callbacks still emits FlagPressable.
func TestInteractivePressSetsFlagPressableWithoutGoCallbacks(t *testing.T) {
	surf := rt.NewSurface(nil, 200, 100, 1)
	var btnID NodeID
	v := newView(surf, func(c *Ctx) {
		btnID = Box(c).Size(Px(100), Px(40)).Interactive(Interactive{
			Press: Visual{}.Opacity(0.5),
		}).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	found := false
	for _, r := range surf.ActiveMeta().Hits {
		if r.NodeID == uint64(btnID) {
			found = true
			if r.Flags&hit.FlagPressable == 0 {
				t.Fatalf("Interactive.Press node %d missing hit.FlagPressable (flags=%v)", btnID, r.Flags)
			}
		}
	}
	if !found {
		t.Fatalf("no hit region emitted for Interactive.Press node %d", btnID)
	}
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: 20, Y: 20}, 20*time.Millisecond)
	if got := surf.Router().Pressed(); got != uint64(btnID) {
		t.Fatalf("L1 Router.Pressed() = %d, want %d", got, btnID)
	}
}

// MT-21: Modal/opaque Portal roots emit FlagPortalBarrier, while non-modal sticky/ZOrder
// opaque headers do NOT block wheel scrolling from propagating to the scroll container.
func TestPortalBarrierBlocksScrollWhileNonModalStickyOpaqueAllowsScroll(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	showModal := NewState(false)
	var scrollState ScrollState
	var stickyID, portalID NodeID

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(300), Px(200)).Body(func() {
			Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: &scrollState, Axes: ScrollVertical}).Body(func() {
				stickyID = Box(c).Size(Px(300), Px(40)).ZOrder(2).Opaque().Sticky(StickyTop(0)).id
				Box(c).Size(Px(300), Px(800))
			})
			if showModal.Get(c) {
				portalID = Box(c).Size(Px(300), Px(200)).Portal(PortalOpts{Modal: true, ZOrder: 10}).id
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	for _, r := range surf.ActiveMeta().Hits {
		if r.NodeID == uint64(stickyID) && r.Flags&hit.FlagPortalBarrier != 0 {
			t.Fatalf("non-modal sticky ZOrder opaque node %d unexpectedly emitted FlagPortalBarrier", stickyID)
		}
	}
	// Scroll wheel directly over non-modal sticky header must still scroll the container.
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerScroll, X: 50, Y: 20, DY: 40, Precise: true, ScrollPhase: osinput.ScrollPhaseChanged}, 24*time.Millisecond)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	_, sy := scrollState.Offset()
	if sy <= 0 {
		t.Fatalf("expected scroll through non-modal sticky opaque header, got offsetY=%v", sy)
	}

	// Opening modal portal emits FlagPortalBarrier and blocks background wheel scrolling.
	showModal.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	foundBarrier := false
	for _, r := range surf.ActiveMeta().Hits {
		if r.NodeID == uint64(portalID) && r.Flags&hit.FlagPortalBarrier != 0 {
			foundBarrier = true
		}
	}
	if !foundBarrier {
		t.Fatalf("modal portal node %d missing hit.FlagPortalBarrier", portalID)
	}
	beforeY := sy
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerScroll, X: 50, Y: 20, DY: 80, Precise: true, ScrollPhase: osinput.ScrollPhaseChanged}, 56*time.Millisecond)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	_, afterY := scrollState.Offset()
	if afterY != beforeY {
		t.Fatalf("modal portal with FlagPortalBarrier allowed background scroll: before=%v after=%v", beforeY, afterY)
	}
}

// UIEMIT-26 / MT-22: Anchored portals track L1 channel-driven anchor movement on the
// exact same frame (AdvanceChannels -> syncAnchoredPortals -> RenderFrame) without double-stepping.
func TestAnchoredPortalTracksL1ChannelMovementSameFrame(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var anchorRef Ref
	var portalID NodeID
	targetX := NewState(float32(0))
	var chID rt.ChannelID

	v := newView(surf, func(c *Ctx) {
		ch := Tween(c, targetX.Get(c) > 0, 0, 100, motion.TweenSpec{Duration: 100 * time.Millisecond}, 0)
		chID = ch.ch
		Box(c).Size(Px(400), Px(300)).Body(func() {
			Box(c).Pos(20, 40).Size(Px(60), Px(20)).Ref(&anchorRef).Bind().TranslateX(ch)
			portalID = Box(c).Size(Px(80), Px(20)).Portal(PortalOpts{
				AnchorRef: &anchorRef,
				Anchor:    AnchorOpts{Side: AnchorBottom, Align: AnchorStart, Offset: 4},
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Start tween (100ms duration; first step arms with deferFirstStep=true at 0).
	targetX.Set(100)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	// Next step advances 50ms -> channel should be at ~50 (not 100 from double-step!),
	// and anchored portal must already be positioned at 20 + chVal on this EXACT frame!
	_, _ = v.stepFrame(50*time.Millisecond, 82*time.Millisecond)
	chVal, ok := surf.ChannelBank().Value(chID)
	if !ok || chVal < 30 || chVal > 75 {
		t.Fatalf("channel value after 50ms of 100ms tween = %v (ok=%v), want mid-flight ~50 (no double-step)", chVal, ok)
	}
	wantX := float32(20) + chVal
	gotX := v.box(portalID).AbsX
	if math.Abs(float64(gotX-wantX)) > 1.0 {
		t.Fatalf("anchored portal lagged behind L1 channel on same frame: portal AbsX=%v, want ~%v (chVal=%v)", gotX, wantX, chVal)
	}
}

// UISTATE-01: Concurrent State.Set racing initial State.Get must never lose wakeup.
func TestStateGetConcurrentSetNoLostWakeup(t *testing.T) {
	for iter := range 150 {
		st := NewState(0)
		var readVal int
		surf := rt.NewSurface(nil, 100, 100, 1)
		v := newView(surf, func(c *Ctx) {
			readVal = st.Get(c)
		}, RootOpts{DisableTasks: true})

		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			st.Set(1)
		}()
		close(start)
		v.rebuildFrame()
		wg.Wait()
		// Drain any post-build dirty wakeup scheduled by Set(1).
		v.rebuildFrame()
		v.Detach()
		if readVal != 1 {
			t.Fatalf("iter %d: lost wakeup on concurrent State.Set during initial State.Get (readVal=%d, want 1)", iter, readVal)
		}
	}
}

// Gate G-09 (UISTATE-02 + UISTATE-MISSED-01):
// 1. Skipped Memo/For expanding a child Scope reads live updated context.
// 2. 3-level Root(Provide K) -> MemoA -> MemoB -> ScopeC where MemoA rebuilds while MemoB skips
//    preserves live context propagation on subsequent Root K updates.
// 3. Shadowed Provide blocks outer invalidation without corrupting shadowed descendants.
func TestContextPropagationThroughSkippedMemoAndMultiLevelChain(t *testing.T) {
	t.Run("SkippedMemoExpandingChildReadsLiveContext", func(t *testing.T) {
		ctxKey := NewEnvKey(10)
		theme := NewState(1)
		expand := NewState(false)
		var childRead int
		var memoBuilds int

		v := New(func(c *Ctx) {
			Provide(c, ctxKey, theme.Get(c), func() {
				Memo(c, 0, func(c *Ctx, _ int) {
					memoBuilds++
					Scope(c, func(c *Ctx) {
						if expand.Get(c) {
							childRead = ctxKey.Get(c)
						}
					})
				})
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		if memoBuilds != 1 {
			t.Fatalf("initial memoBuilds = %d, want 1", memoBuilds)
		}

		// Update context while inner Scope has not read it yet; Memo skips.
		theme.Set(42)
		v.rebuildFrame()
		if memoBuilds != 1 {
			t.Fatalf("memo rebuilt unnecessarily before child read context: builds=%d", memoBuilds)
		}

		// Expand inner Scope while Memo still skips; child must read live 42, not stale 1!
		expand.Set(true)
		v.rebuildFrame()
		if childRead != 42 {
			t.Fatalf("expanded child under skipped Memo read stale context %d, want 42", childRead)
		}

		// Subsequent context update must propagate down into the expanded child.
		theme.Set(99)
		v.rebuildFrame()
		if childRead != 99 {
			t.Fatalf("subsequent context update failed to propagate to expanded child: got %d, want 99", childRead)
		}
	})

	t.Run("ThreeLevelMemoARebuildsMemoBSkipsThenRootUpdates", func(t *testing.T) {
		ctxKey := NewEnvKey(0)
		rootVal := NewState(1)
		bumpA := NewState(0)
		var leafVal int
		var buildsA, buildsB int

		v := New(func(c *Ctx) {
			Provide(c, ctxKey, rootVal.Get(c), func() {
				Memo(c, bumpA.Get(c), func(c *Ctx, _ int) {
					buildsA++
					Memo(c, 0, func(c *Ctx, _ int) {
						buildsB++
						Scope(c, func(c *Ctx) {
							leafVal = ctxKey.Get(c)
						})
					})
				})
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		if leafVal != 1 {
			t.Fatalf("initial leafVal = %d, want 1", leafVal)
		}

		// Update Root context to 2: propagates through MemoA -> MemoB -> ScopeC.
		rootVal.Set(2)
		v.rebuildFrame()
		if leafVal != 2 {
			t.Fatalf("after rootVal=2: leafVal = %d, want 2", leafVal)
		}

		// Rebuild ONLY MemoA while MemoB skips (UISTATE-MISSED-01 trigger!).
		prevB := buildsB
		bumpA.Set(1)
		v.rebuildFrame()
		if buildsB != prevB {
			t.Fatalf("expected MemoB to skip on unrelated MemoA rebuild: buildsB %d -> %d", prevB, buildsB)
		}

		// Now update Root context to 3: must still propagate through MemoA -> MemoB -> ScopeC!
		rootVal.Set(3)
		v.rebuildFrame()
		if leafVal != 3 {
			t.Fatalf("UISTATE-MISSED-01 regression: after MemoA rebuild + MemoB skip, rootVal=3 gave leafVal=%d, want 3", leafVal)
		}
	})

	t.Run("ShadowedContextBlocksOuterInvalidation", func(t *testing.T) {
		ctxKey := NewEnvKey(0)
		outerVal := NewState(1)
		var innerVal int
		innerBuilds := 0

		v := New(func(c *Ctx) {
			Provide(c, ctxKey, outerVal.Get(c), func() {
				Provide(c, ctxKey, 777, func() {
					Memo(c, 0, func(c *Ctx, _ int) {
						innerBuilds++
						innerVal = ctxKey.Get(c)
					})
				})
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		if innerVal != 777 || innerBuilds != 1 {
			t.Fatalf("initial shadowed state: innerVal=%d builds=%d", innerVal, innerBuilds)
		}
		outerVal.Set(2)
		v.rebuildFrame()
		if innerVal != 777 || innerBuilds != 1 {
			t.Fatalf("outer change invalidated shadowed Memo: innerVal=%d builds=%d", innerVal, innerBuilds)
		}
	})
}

// UISTATE-03: PresenceSpec.From over clean Memo (and KeepMounted close/reopen,
// child Bind, and hasFrom true->false) never creates ChanExpr cycles and settles cleanly.
func TestPresenceFromOverCleanMemoNoCycleAndRestoresBase(t *testing.T) {
	surf := rt.NewSurface(nil, 200, 200, 1)
	visible := NewState(true)
	useFrom := NewState(true)
	keepMounted := NewState(true)
	childTick := NewState(0)
	var boxID NodeID

	v := newView(surf, func(c *Ctx) {
		var from PresenceVisual
		if useFrom.Get(c) {
			from = PresenceVisual{}.Opacity(0).TranslateY(12).Scale(0.95)
		}
		tr := TransitionSpec{Duration: 48 * time.Millisecond}
		Presence(c, visible.Get(c), PresenceSpec{
			KeepMounted:     keepMounted.Get(c),
			From:            from,
			EnterTransition: &tr,
			ExitTransition:  &tr,
		}, func(c *Ctx, _ PresenceState) {
			Memo(c, 0, func(c *Ctx, _ int) {
				_ = childTick.Get(c)
				boxID = Box(c).Size(Px(80), Px(40)).Opacity(0.8).TranslateY(4).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	step := func(n int) {
		for range n {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
	}

	step(6)
	// Repeatedly toggle visible while Memo remains clean (re-running applyPresenceFrom on same child node).
	for range 3 {
		visible.Set(false)
		step(6)
		visible.Set(true)
		step(6)
	}
	if active, _ := surf.ChannelBank().ActiveCounts(); active != 0 {
		t.Fatalf("Presence From over clean Memo left %d active channels (possible ChanExpr cycle)", active)
	}

	// Standalone child Memo rebuild during active Presence transition must not drop Presence binding.
	visible.Set(false)
	step(1)
	childTick.Set(1)
	step(6)
	if active, _ := surf.ChannelBank().ActiveCounts(); active != 0 {
		t.Fatalf("standalone child Memo rebuild during Presence left %d active channels", active)
	}

	// Re-open, then toggle From true -> false while child Memo stays skipped: must restore child base Opacity(0.8), TranslateY(4).
	visible.Set(true)
	step(6)
	useFrom.Set(false)
	step(2)
	if math.Abs(float64(v.vis(boxID).Opacity-0.8)) > 0.01 {
		t.Fatalf("toggling Presence.From off did not restore child Opacity(0.8): got %v", v.vis(boxID).Opacity)
	}
	if tr := v.transforms[boxID]; tr == nil || math.Abs(float64(tr.ty-4)) > 0.01 || tr.chY.handle != 0 || tr.chOpacity.handle != 0 {
		t.Fatalf("toggling Presence.From off left stale transform/channel on child: %+v", tr)
	}
}

// UISTATE-04: Sequential h.Body(fn1).Body(fn2) (and >4 sibling containers) preserves
// fn2's UseState, NodeID, focus, and hook ordinals without remounting or spurious dirtying.
func TestSequentialBodyPreservesStateFocusAndMoreThanFourContainers(t *testing.T) {
	tick := NewState(0)
	showSecond := NewState(true)
	var fn2State *State[int]
	var fn2BoxRef Ref
	var fn2IDs []NodeID
	var c1SecondIDs []NodeID

	v := New(func(c *Ctx) {
		_ = tick.Get(c)
		Col(c).Body(func() {
			h := Box(c)
			h.Body(func() {
				_ = UseState(c, 10)
				Box(c).Size(Px(20), Px(20))
			})
			if showSecond.Get(c) {
				h.Body(func() {
					fn2State = UseState(c, 99)
					id := Box(c).Ref(&fn2BoxRef).Focusable().Size(Px(20), Px(20)).id
					fn2IDs = append(fn2IDs, id)
				})
			}

			// >4 sibling containers before second Body on c1.
			c1 := Box(c)
			c2 := Box(c)
			c3 := Box(c)
			c4 := Box(c)
			c5 := Box(c)
			c1.Body(func() { Box(c) })
			c2.Body(func() { Box(c) })
			c3.Body(func() { Box(c) })
			c4.Body(func() { Box(c) })
			c5.Body(func() { Box(c) })
			c1.Body(func() {
				c1SecondIDs = append(c1SecondIDs, Box(c).id)
			})
		})
	})
	defer v.Detach()
	v.rebuildFrame()

	fn2State.Set(123)
	fn2BoxRef.Focus()
	v.rebuildFrame()
	if v.focusedID() != fn2IDs[0] {
		t.Fatalf("expected fn2 box focused (%d), got %d", fn2IDs[0], v.focusedID())
	}

	// Rebuild parent: fn2's state, NodeID, focus, and >4 container c1's second Body must ALL survive in place!
	tick.Set(1)
	v.rebuildFrame()
	if len(fn2IDs) < 2 || fn2IDs[len(fn2IDs)-1] != fn2IDs[0] {
		t.Fatalf("sequential Body remounted fn2: IDs=%v", fn2IDs)
	}
	if fn2State.Peek() != 123 {
		t.Fatalf("sequential Body wiped fn2 UseState: got %d, want 123", fn2State.Peek())
	}
	if v.focusedID() != fn2IDs[0] {
		t.Fatalf("sequential Body lost focus on fn2: got %d, want %d", v.focusedID(), fn2IDs[0])
	}
	if len(c1SecondIDs) < 2 || c1SecondIDs[len(c1SecondIDs)-1] != c1SecondIDs[0] {
		t.Fatalf(">4 sibling containers remounted c1's second Body: IDs=%v", c1SecondIDs)
	}

	// Removing fn2 must prune its subtree cleanly.
	showSecond.Set(false)
	v.rebuildFrame()
	if v.nodeAlive(fn2IDs[0]) {
		t.Fatalf("removed sequential Body child %d was not pruned", fn2IDs[0])
	}
}

// UISTATE-10: ForN(count<=0) (uniform-window & Fenwick), Task(fn==nil), and
// OnSettle(const) must preserve trailing sibling hook ordinals.
func TestEmptyForNTaskNilAndConstOnSettlePreserveTrailingHooks(t *testing.T) {
	count := NewState(5)
	enableTask := NewState(true)
	enableSettle := NewState(true)
	var tailUniform, tailFenwick, tailTask, tailSettle *State[int]

	surf := rt.NewSurface(nil, 200, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(200), Px(200)).Body(func() {
			// 1. Uniform-window ForN inside scroll container
			Col(c).Size(Px(200), Px(80)).Scroll().Body(func() {
				ForN(c, count.Get(c), func(c *Ctx, i int) {
					Box(c).Size(Px(100), Px(20))
				}, ForOpts{UniformExtent: 20})
				tailUniform = UseState(c, 111)
			})
			// 2. Fenwick ForN (non-uniform)
			Col(c).Size(Px(200), Px(60)).Body(func() {
				ForN(c, count.Get(c), func(c *Ctx, i int) {
					Box(c).Size(Px(100), Px(10))
				})
				tailFenwick = UseState(c, 222)
			})
			// 3. Task(fn==nil)
			Box(c).Body(func() {
				var taskFn func(context.Context)
				if enableTask.Get(c) {
					taskFn = func(ctx context.Context) { <-ctx.Done() }
				}
				Task(c, "k", taskFn)
				tailTask = UseState(c, 333)
			})
			// 4. OnSettle(ConstChannel(0))
			Box(c).Body(func() {
				ch := ConstChannel(0)
				if enableSettle.Get(c) {
					ch = Spring(c, 1, SpringSnappy())
				} else {
					_ = Spring(c, 1, SpringSnappy())
				}
				OnSettle(c, ch, func() {})
				tailSettle = UseState(c, 444)
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()

	tailUniform.Set(1111)
	tailFenwick.Set(2222)
	tailTask.Set(3333)
	tailSettle.Set(4444)

	count.Set(0)
	enableTask.Set(false)
	enableSettle.Set(false)
	v.rebuildFrame()

	if tailUniform.Peek() != 1111 || tailFenwick.Peek() != 2222 || tailTask.Peek() != 3333 || tailSettle.Peek() != 4444 {
		t.Fatalf("trailing hooks shifted on empty/inactive transitions: uniform=%d fenwick=%d task=%d settle=%d",
			tailUniform.Peek(), tailFenwick.Peek(), tailTask.Peek(), tailSettle.Peek())
	}

	// Re-enabling must keep the exact same hook slots.
	count.Set(3)
	enableTask.Set(true)
	enableSettle.Set(true)
	v.rebuildFrame()
	if tailUniform.Peek() != 1111 || tailFenwick.Peek() != 2222 || tailTask.Peek() != 3333 || tailSettle.Peek() != 4444 {
		t.Fatalf("trailing hooks shifted on re-enable: uniform=%d fenwick=%d task=%d settle=%d",
			tailUniform.Peek(), tailFenwick.Peek(), tailTask.Peek(), tailSettle.Peek())
	}
}

// UISTATE-13 Pts 1-2: auditIdle reports Idle=true on virtualized For with deferred rows
// (with diagnostics off), and "State.Set" records probe.ReasonStateMutation.
func TestAuditIdleDeferredForAndStateSetAttribution(t *testing.T) {
	items := make([]int, 200)
	for i := range items {
		items[i] = i
	}
	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(200), Px(100)).Scroll().Body(func() {
			For(c, items, func(i int) int { return i }, func(c *Ctx, i int) {
				Box(c).Size(Px(200), Px(30))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	// Ensure diagnostics are off so For lazy virtualization actually defers offscreen rows.
	v.Dev().SetDiagnostics(false)
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	deferredCount := 0
	for i := 1; i < len(v.scopes); i++ {
		if v.scopes[i].alive && v.scopes[i].forDeferred {
			deferredCount++
		}
	}
	if deferredCount == 0 {
		t.Fatalf("expected virtualized For to keep offscreen rows forDeferred")
	}
	res := v.Dev().auditIdle()
	if !res.Idle || res.PendingScopes != 0 {
		t.Fatalf("auditIdle failed on virtualized For with %d deferred rows: %+v", deferredCount, res)
	}

	// Part 2: State.Set must record probe.ReasonStateMutation under probe.MaskAttribution.
	rec := probe.Default()
	prevEnabled := rec.Enabled()
	prevMask := rec.Mask()
	rec.SetEnabled(true)
	rec.SetMask(probe.MaskAttribution)
	defer func() {
		rec.SetMask(prevMask)
		rec.SetEnabled(prevEnabled)
	}()

	tick := NewState(0)
	v2 := New(func(c *Ctx) {
		Scope(c, func(c *Ctx) {
			_ = tick.Get(c)
			Box(c)
		})
	})
	defer v2.Detach()
	v2.rebuildFrame()
	tick.Set(1)
	v2.rebuildFrame()

	attrs := rec.RecentAttributions(nil)
	foundState := false
	for _, a := range attrs {
		if a.Reason == probe.ReasonStateMutation {
			foundState = true
			break
		}
	}
	if !foundState {
		t.Fatalf("State.Set did not record probe.ReasonStateMutation (got %d attributions)", len(attrs))
	}
}

// KIT-01 Foundation (MT-24): Cross-scope external attachments survive child Scope/Memo
// self-rebuilds without handler duplication, update when parent rebuilds over skipped Memo,
// and clean up cleanly on unmount.
func TestExtAttachSurvivesChildScopeSelfRebuildAndCleansUp(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)

	childState := NewState(false)
	parentTint := NewState(false)
	attachExt := NewState(true)
	mountChild := NewState(true)
	var errRef, rootRef Ref
	var rootID NodeID
	var childClicks, parentClicks atomic.Int32

	scopedToggle := func(c *Ctx) Node {
		cached := Use[Node](c)
		Memo(c, 0, func(c *Ctx, _ int) {
			on := childState.Get(c)
			bg := RGBA(0.2, 0.2, 0.2, 1)
			if on {
				bg = RGBA(0.2, 0.8, 0.2, 1)
			}
			*cached = Box(c).Size(Px(80), Px(32)).Bg(bg).Focusable().OnClick(func(*InputEvent) {
				childClicks.Add(1)
			}).Access(Access{Role: sysinput.RoleButton, Label: "toggle"})
		})
		return *cached
	}

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(300), Px(200)).Body(func() {
			Box(c).Ref(&errRef).Access(Access{Role: sysinput.RoleText, Label: "Required"})
			if mountChild.Get(c) {
				n := scopedToggle(c)
				rootID = n.id
				if attachExt.Get(c) {
					n = n.Ref(&rootRef).
						W(Px(140)).
						TabIndex(5).
						AddDescribedBy(&errRef).
						SetInvalid(true).
						OnClick(func(*InputEvent) {
							parentClicks.Add(1)
						})
					if parentTint.Get(c) {
						n = n.Bg(RGBA(0.9, 0.1, 0.1, 1))
					}
				}
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Verify initial parent modifiers applied.
	if v.sty(rootID).W != Px(140) {
		t.Fatalf("initial ext W = %v, want 140px", v.sty(rootID).W)
	}
	if in := v.nodeInteractIf(rootID); in == nil || !in.hasTabIndex || in.tabIndex != 5 {
		t.Fatalf("initial ext TabIndex not applied")
	}

	// Self-rebuild child Memo 3 times (parent does NOT rebuild): external modifiers MUST survive with zero duplication!
	for i := range 3 {
		childState.Set(i%2 == 0)
		_, _ = v.stepFrame(16*time.Millisecond, time.Duration(32+i*16)*time.Millisecond)
		if v.sty(rootID).W != Px(140) {
			t.Fatalf("after child self-rebuild %d: ext W lost (%v)", i, v.sty(rootID).W)
		}
		if in := v.nodeInteractIf(rootID); in == nil || !in.hasTabIndex || in.tabIndex != 5 {
			t.Fatalf("after child self-rebuild %d: ext TabIndex lost", i)
		}
		rel := v.accessRels[rootID]
		if !rel.invalid || len(rel.describedBy) != 1 || rel.describedBy[0] != &errRef {
			t.Fatalf("after child self-rebuild %d: ext accessRel lost: %+v", i, rel)
		}
		if rootRef.nodeID() != rootID {
			t.Fatalf("after child self-rebuild %d: ext Ref lost", i)
		}
	}

	// Clicking once must invoke child handler ONCE and parent handler ONCE (no duplicated chaining).
	childClicks.Store(0)
	parentClicks.Store(0)
	b := v.box(rootID)
	cx, cy := float64(b.AbsX+b.Rect[2]/2), float64(b.AbsY+b.Rect[3]/2)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: cx, Y: cy}, 100*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, Button: 0, X: cx, Y: cy}, 108*time.Millisecond)
	if childClicks.Load() != 1 || parentClicks.Load() != 1 {
		t.Fatalf("click counts after child self-rebuilds: child=%d parent=%d, want 1,1", childClicks.Load(), parentClicks.Load())
	}

	// Parent rebuilds while child Memo skips: parent Bg override applies cleanly and does not duplicate OnClick.
	parentTint.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 128*time.Millisecond)
	if v.vis(rootID).BgRGBA[0] < 0.85 {
		t.Fatalf("parent Bg override over skipped child Memo did not apply: %v", v.vis(rootID).BgRGBA)
	}
	childClicks.Store(0)
	parentClicks.Store(0)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: cx, Y: cy}, 130*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, Button: 0, X: cx, Y: cy}, 136*time.Millisecond)
	if childClicks.Load() != 1 || parentClicks.Load() != 1 {
		t.Fatalf("click counts after parent rebuild over skipped child: child=%d parent=%d, want 1,1", childClicks.Load(), parentClicks.Load())
	}

	// Removing external attachments restores child's ownerBase (W=80, no TabIndex, no parent click).
	attachExt.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 144*time.Millisecond)
	if v.sty(rootID).W != Px(80) {
		t.Fatalf("removing ext attachments did not restore ownerBase W=80: got %v", v.sty(rootID).W)
	}
	if len(v.extAttaches) != 0 {
		t.Fatalf("removing ext attachments left stale extAttaches entries: %d", len(v.extAttaches))
	}
	parentClicks.Store(0)
	childClicks.Store(0)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, Button: 0, Buttons: 1, X: cx, Y: cy}, 150*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, Button: 0, X: cx, Y: cy}, 156*time.Millisecond)
	if childClicks.Load() != 1 || parentClicks.Load() != 0 {
		t.Fatalf("after removing ext attachments: child=%d parent=%d, want 1,0", childClicks.Load(), parentClicks.Load())
	}

	// Re-attach then unmount child: extAttaches map must clean up with zero leaks.
	attachExt.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 160*time.Millisecond)
	if len(v.extAttaches) == 0 {
		t.Fatalf("expected extAttaches populated after re-attach")
	}
	mountChild.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 176*time.Millisecond)
	if len(v.extAttaches) != 0 {
		t.Fatalf("unmounting child leaked %d extAttaches entries", len(v.extAttaches))
	}
	if v.extDeferDirtyDepth != 0 {
		t.Fatalf("extDeferDirtyDepth leaked: %d, want 0", v.extDeferDirtyDepth)
	}
}

// KIT-01 / MT-24: Unchanged parent rebuild over skipped Memo causes zero layout/emit/focus
// dirty storm, while removing external overrides over an ownerBase that already has those
// sparse bits/InteractIdx properly dirties layout, emit, focus, and AT state.
func TestExtAttachZeroDirtyStormAndOverrideRemovalDiff(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)

	parentTick := NewState(0)
	overrideVisual := NewState(true)
	overrideFocus := NewState(true)
	overrideAccess := NewState(true)
	var errRef Ref
	var rootID NodeID
	var childScope scopeID

	scopedControl := func(c *Ctx) Node {
		cached := Use[Node](c)
		Memo(c, 0, func(c *Ctx, _ int) {
			childScope = c.curScope
			*cached = Box(c).
				Size(Px(100), Px(36)).
				Bg(RGBA(0.2, 0.2, 0.2, 1)).
				Border(Border{Width: 1, Position: BorderInside, Color: RGBA(0.5, 0.5, 0.5, 1)}).
				Shadow(Shadow{Blur: 4, Color: RGBA(0, 0, 0, 0.3)}).
				Clip(ClipRect).
				CornerStyle(CornerCircular).
				HitSlop(EdgeAll(2)).
				Focusable().
				TabIndex(1).
				TestID("base-tid").
				Access(Access{Role: sysinput.RoleButton, Label: "Base"}).
				Interactive(Interactive{Hover: Visual{}.Opacity(0.9)})
		})
		return *cached
	}

	v := newView(surf, func(c *Ctx) {
		_ = parentTick.Get(c)
		Col(c).Size(Px(300), Px(200)).Body(func() {
			Box(c).Ref(&errRef).Access(Access{Role: sysinput.RoleText, Label: "Err"})
			n := scopedControl(c)
			rootID = n.id
			if overrideVisual.Get(c) {
				n = n.
					Border(Border{Width: 4, Position: BorderInside, Color: RGBA(1, 0, 0, 1)}).
					Shadow(Shadow{Blur: 12, Color: RGBA(0, 0, 0, 0.6)}).
					Clip(ClipRounded).
					CornerStyle(CornerContinuous).
					HitSlop(EdgeAll(10)).
					Interactive(Interactive{Hover: Visual{}.Opacity(0.5)})
			}
			if overrideFocus.Get(c) {
				n = n.TabIndex(7)
			}
			if overrideAccess.Get(c) {
				n = n.TestID("ext-tid").Access(Access{Role: sysinput.RoleButton, Label: "Ext"}).AddDescribedBy(&errRef)
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	// Initialize focusOrderIndex so we can assert zero focus-scope dirtying on unchanged rebuilds.
	_ = v.handleTabNavigation(false)
	v.focus.sync(v)

	// 1. Unchanged parent rebuild over skipped Memo: MUST NOT dirty layout, emit, orderEmit, or focus!
	parentTick.Set(1)
	v.orderEmitDirty = false
	v.buildDirty()
	if v.hdr(rootID).Dirty&(nodeDirtyLayout|nodeDirtySubtreeEmit) != 0 {
		t.Fatalf("unchanged parent rebuild over skipped Memo dirtied node %d (Dirty=%v)", rootID, v.hdr(rootID).Dirty)
	}
	if v.orderEmitDirty {
		t.Fatalf("unchanged parent rebuild over skipped Memo set orderEmitDirty=true")
	}
	if int(childScope) < len(v.focus.scopes) && v.focus.scopes[childScope].dirty {
		t.Fatalf("unchanged parent rebuild over skipped Memo dirtied focus scope %d", childScope)
	}
	if v.extDeferDirtyDepth != 0 {
		t.Fatalf("extDeferDirtyDepth = %d after buildDirty, want 0", v.extDeferDirtyDepth)
	}
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// 2. Removing visual overrides (Border/Shadow/Clip/CornerStyle/HitSlop/Interactive) where ownerBase
	// already has those sparse bits MUST mark layout & emit dirty and restore ownerBase values!
	overrideVisual.Set(false)
	v.buildDirty()
	if v.hdr(rootID).Dirty&nodeDirtyLayout == 0 {
		t.Fatalf("removing Border override failed to mark nodeDirtyLayout")
	}
	if v.hdr(rootID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("removing visual overrides failed to mark nodeDirtySubtreeEmit")
	}
	if v.hdr(rootID).ClipMode != ClipRect || v.hdr(rootID).CornerStyle != CornerCircular || v.box(rootID).HitSlop != [4]float32{2, 2, 2, 2} {
		t.Fatalf("removing visual overrides did not restore ownerBase: clip=%v corner=%v slop=%v",
			v.hdr(rootID).ClipMode, v.hdr(rootID).CornerStyle, v.box(rootID).HitSlop)
	}
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)

	// 3. Removing TabIndex override where ownerBase already has InteractIdx != 0 MUST dirty focus & emit!
	v.focus.sync(v)
	overrideFocus.Set(false)
	v.buildDirty()
	if v.hdr(rootID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("removing TabIndex override failed to mark nodeDirtySubtreeEmit")
	}
	if int(childScope) < len(v.focus.scopes) && !v.focus.scopes[childScope].dirty {
		t.Fatalf("removing TabIndex override failed to mark focus scope %d dirty", childScope)
	}
	if in := v.nodeInteractIf(rootID); in == nil || in.tabIndex != 1 {
		t.Fatalf("removing TabIndex override did not restore ownerBase TabIndex(1)")
	}
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)

	// 4. Removing Access/TestID/DescribedBy override where ownerBase already has Access/TestID MUST dirty emit and update AccessTree!
	overrideAccess.Set(false)
	v.buildDirty()
	if v.hdr(rootID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("removing Access/TestID override failed to mark nodeDirtySubtreeEmit")
	}
	_, _ = v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
	foundBase := false
	for _, n := range surf.AccessTree().Nodes {
		if n.ID == uint64(rootID) {
			if n.Label != "Base" || n.TestID != "base-tid" || len(n.DescribedBy) != 0 {
				t.Fatalf("AccessTree after removing Access/TestID override = %+v, want Label=Base TestID=base-tid DescribedBy=[]", n)
			}
			foundBase = true
		}
	}
	if !foundBase {
		t.Fatalf("node %d missing from AccessTree after removing Access override", rootID)
	}
}

// Verifier #400 regression: withExtSuppress must NOT suppress layout/emit dirtying
// on first-time conditional .W()/.Focusable() over a skipped Memo OR on Presence.From
// toggling false->true over a retained clean Memo.
func TestWithExtSuppressDoesNotDropFirstTimeExtOrPresenceFromDirtying(t *testing.T) {
	t.Run("FirstTimeConditionalWAndFocusableOverSkippedMemo", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 120, 1)
		applyExt := NewState(false)
		var rootID NodeID

		scopedBox := func(c *Ctx) Node {
			cached := Use[Node](c)
			Memo(c, 0, func(c *Ctx, _ int) {
				*cached = Box(c).Size(Px(60), Px(30)).Bg(RGBA(0.2, 0.4, 0.8, 1))
			})
			return *cached
		}

		v := newView(surf, func(c *Ctx) {
			Col(c).Size(Px(300), Px(120)).Body(func() {
				n := scopedBox(c)
				rootID = n.id
				if applyExt.Get(c) {
					n = n.W(Px(180)).Focusable()
				}
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		if v.box(rootID).Rect[2] != 60 {
			t.Fatalf("initial width = %v, want 60", v.box(rootID).Rect[2])
		}

		// First-time attachment (no prior extTargets entry) via withExtSuppress methods (.W, .Focusable).
		applyExt.Set(true)
		v.buildDirty()
		if v.hdr(rootID).Dirty&nodeDirtyLayout == 0 {
			t.Fatalf("first-time conditional .W() over skipped Memo dropped nodeDirtyLayout")
		}
		if v.hdr(rootID).Dirty&nodeDirtySubtreeEmit == 0 {
			t.Fatalf("first-time conditional .Focusable() over skipped Memo dropped nodeDirtySubtreeEmit")
		}
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		if v.box(rootID).Rect[2] != 180 {
			t.Fatalf("width after first-time conditional .W(180) = %v, want 180", v.box(rootID).Rect[2])
		}
	})

	t.Run("PresenceFromFalseToTrueDirtiesRetainedCleanMemo", func(t *testing.T) {
		surf := rt.NewSurface(nil, 200, 120, 1)
		useFrom := NewState(false)
		var childID NodeID

		v := newView(surf, func(c *Ctx) {
			var from PresenceVisual
			if useFrom.Get(c) {
				from = PresenceVisual{}.Opacity(0).TranslateY(20)
			}
			tr := TransitionSpec{Duration: 64 * time.Millisecond}
			Presence(c, true, PresenceSpec{
				From:            from,
				EnterTransition: &tr,
				ExitTransition:  &tr,
			}, func(c *Ctx, _ PresenceState) {
				Memo(c, 0, func(c *Ctx, _ int) {
					childID = Box(c).Size(Px(80), Px(30)).Bg(RGBA(0.3, 0.6, 0.3, 1)).id
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		useFrom.Set(true)
		v.buildDirty()
		if v.hdr(childID).Dirty&nodeDirtySubtreeEmit == 0 {
			t.Fatalf("Presence.From false->true over retained clean Memo dropped nodeDirtySubtreeEmit")
		}
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		foundBind := false
		for _, cb := range surf.ActiveMeta().ChannelBinds {
			if cb.NodeID == uint64(childID) || cb.TargetKind == rt.TargetTransform2D {
				foundBind = true
				break
			}
		}
		if !foundBind {
			t.Fatalf("Presence.From false->true over retained clean Memo did not emit L1 channel bind")
		}
	})
}

// KITEDIT-06 UI Prep (MT-27): Opt-in ui.TextOpts.KeepSpaces preserves trailing spaces
// while default KeepSpaces=false stays untouched; MergeTextStyle merges non-zero fields.
func TestTextOptsKeepSpacesAndMergeTextStyle(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 120, 1)
	var defID, keepID NodeID
	v := newView(surf, func(c *Ctx) {
		Col(c).Body(func() {
			defID = Text(c, "abc     ", TextStyle{Size: 16}).NoWrap().id
			keepID = Text(c, "abc     ", TextStyle{Size: 16}).TextOpts(TextOpts{NoWrap: true, KeepSpaces: true}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	defW := v.box(defID).Rect[2]
	keepW := v.box(keepID).Rect[2]
	if keepW <= defW+1 {
		t.Fatalf("KeepSpaces=true width (%v) did not exceed default trimmed width (%v)", keepW, defW)
	}

	merged := MergeTextStyle(
		TextStyle{Family: "Inter", Size: 14, Weight: 400},
		TextStyle{Size: 18, Italic: true},
	)
	if merged.Family != "Inter" || merged.Size != 18 || merged.Weight != 400 || !merged.Italic {
		t.Fatalf("MergeTextStyle unexpected result: %+v", merged)
	}
}
