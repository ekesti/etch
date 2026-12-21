package ui

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/transfer"
)

func TestUnifiedClockAndTimerHeap(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	wakeBuilds := 0
	baseGoroutines := runtime.NumGoroutine()

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		wakeBuilds++
		if wakeBuilds == 1 {
			c.WakeAfter(50 * time.Millisecond)
		} else if wakeBuilds == 2 {
			c.WakeAfter(100 * time.Millisecond)
		}
		Box(c).Size(Px(32), Px(32))
	}, RootOpts{DisableTasks: true})

	// Initial build happens at 0ms.
	if _, err := v.stepFrame(16*time.Millisecond, 0); err != nil {
		t.Fatalf("StepFrame 0ms: %v", err)
	}
	if wakeBuilds != 1 || len(v.timerHeap) != 1 {
		t.Fatalf("at 0ms: builds=%d heap=%d, want 1/1", wakeBuilds, len(v.timerHeap))
	}

	// Step past 50ms -> first WakeAfter fires and arms 100ms WakeAfter.
	if _, err := v.stepFrame(16*time.Millisecond, 60*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 60ms: %v", err)
	}
	if wakeBuilds != 2 {
		t.Fatalf("at 60ms: wakeBuilds=%d, want 2", wakeBuilds)
	}

	// Simulate a 10s stall jump -> second WakeAfter fires once cleanly and heap drains to 0.
	if _, err := v.stepFrame(16*time.Millisecond, 10*time.Second); err != nil {
		t.Fatalf("StepFrame 10s: %v", err)
	}
	if wakeBuilds != 3 {
		t.Fatalf("after 10s jump: wakeBuilds=%d, want 3", wakeBuilds)
	}
	if len(v.timerHeap) != 0 {
		t.Fatalf("expected 0 timers left in min-heap after one-shot WakeAfters fired, got %d", len(v.timerHeap))
	}

	v.Detach()
	runtime.Gosched()
	time.Sleep(15 * time.Millisecond)
	if g := runtime.NumGoroutine(); g > baseGoroutines+2 {
		t.Fatalf("goroutine leak after Detach with timers: before=%d after=%d", baseGoroutines, g)
	}
}

func TestRequestFrameAndAnimateFloatZeroSpin(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	target := NewState(float32(0))
	var builds atomic.Int32
	var lastAnim float32
	var ctxRef *Ctx

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		ctxRef = c
		builds.Add(1)
		lastAnim = Spring(c, target.Get(c), SpringSpec{Stiffness: 400, Damping: 35, Mass: 1}).Observe(c)
		Box(c).Size(Px(32), Px(32)).Translate(lastAnim, 0)
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	if _, err := v.stepFrame(16*time.Millisecond, now); err != nil {
		t.Fatalf("init StepFrame: %v", err)
	}
	b0 := builds.Load()

	// RequestFrame marks VSync pending without immediate dirty build spin until next StepFrame.
	ctxRef.RequestFrame()
	if !v.hasNextFrame.Load() {
		t.Fatal("expected hasNextFrame=true after RequestFrame")
	}
	if v.needsBuild.Load() {
		t.Fatal("RequestFrame should defer rebuild to VSync promoteVSyncScopes, not spin needsBuild")
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if builds.Load() != b0+1 {
		t.Fatalf("expected 1 rebuild on next VSync after RequestFrame, got %d -> %d", b0, builds.Load())
	}

	// Changing target registers driven channel and animates on StepFrame without dirty-scope spin between frames.
	target.Set(100)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if len(v.drivenChans) == 0 {
		t.Fatal("expected Channel.Observe to register driven channel")
	}
	if v.hasAsyncDirtyScopes() {
		t.Fatal("Channel.Observe must not enqueue dirty scope continuously during build")
	}
	for range 4 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if lastAnim <= 0 {
		t.Fatalf("expected Channel.Observe to advance across VSync frames, got %v", lastAnim)
	}
}

func TestStateComparableOklabAndLeafDetach(t *testing.T) {
	type cmpPair struct {
		A int
		B string
	}
	st := NewState(cmpPair{A: 1, B: "x"})
	var builds atomic.Int32
	v0 := newHeadlessView(nil, 64, 64, 1, func(c *Ctx) {
		builds.Add(1)
		_ = st.Get(c)
		Box(c).Size(Px(16), Px(16))
	}, RootOpts{DisableTasks: true})
	_, _ = v0.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if builds.Load() != 1 {
		t.Fatalf("init builds=%d, want 1", builds.Load())
	}
	st.Set(cmpPair{A: 1, B: "x"})
	_, _ = v0.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if builds.Load() != 1 {
		t.Fatalf("equal struct Set triggered rebuild: builds=%d, want 1", builds.Load())
	}
	v0.Detach()

	// Premultiplied Oklab interpolation against transparent black must scale alpha & chromas without black fringe.
	mid := scene.OklabPremulLerp([4]float32{0, 0, 0, 0}, [4]float32{0.8, 0.2, 0.2, 1}, 0.5)
	if mid[3] < 0.45 || mid[3] > 0.55 || mid[0] <= mid[1] {
		t.Fatalf("unexpected OklabPremulLerp transparent midpoint: %+v", mid)
	}

	// Scope + Text/Bg reactive updates from background goroutine are race-free, and switching to static detaches subscriptions.
	sr := software.NewRenderer(128, 64, 1)
	defer sr.Destroy()
	usePlain := NewState(false)
	dynTxt := NewState("one")
	dynCol := NewState(RGBA(1, 0, 0, 1))
	v := newHeadlessView(sr, 128, 64, 1, func(c *Ctx) {
		if usePlain.Get(c) {
			Box(c).Size(Px(128), Px(64)).Bg(RGBA(0, 1, 0, 1)).Body(func() {
				Text(c, "plain")
			})
		} else {
			Scope(c, func(c *Ctx) {
				Box(c).Size(Px(128), Px(64)).Bg(dynCol.Get(c)).Body(func() {
					Text(c, dynTxt.Get(c))
				})
			})
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 20 {
			if i%2 == 0 {
				dynTxt.Set("two")
				dynCol.Set(RGBA(0, 0, 1, 1))
			} else {
				dynTxt.Set("three")
				dynCol.Set(RGBA(1, 0, 0, 1))
			}
			time.Sleep(time.Millisecond)
		}
	}()
	for i := range 10 {
		_, _ = v.stepFrame(16*time.Millisecond, time.Duration(32+i*16)*time.Millisecond)
	}
	wg.Wait()

	// Switch to plain Text + static Bg -> scope subscriptions detach cleanly.
	usePlain.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 256*time.Millisecond)
	dynTxt.mu.RLock()
	nTxtSubs := len(dynTxt.scopeSubs)
	dynTxt.mu.RUnlock()
	if nTxtSubs != 0 {
		t.Fatalf("expected all scopeSubs detached after switching to plain nodes, got %d", nTxtSubs)
	}
}

func TestSelectableSurvivesRebuild(t *testing.T) {
	sr := software.NewRenderer(200, 64, 1)
	defer sr.Destroy()

	tick := NewState(0)
	var txtNode NodeID
	v := newHeadlessView(sr, 200, 64, 1, func(c *Ctx) {
		_ = tick.Get(c)
		h := Text(c, "hello selectable world").Size(Px(180), Px(32)).Selectable()
		txtNode = h.id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	setNodeSelectionRange(v, txtNode, 2, 7)
	tick.Set(1)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if tx := v.nodeText(txtNode); tx == nil || !tx.selectable || tx.selStart != 2 || tx.selEnd != 7 {
		t.Fatalf("expected selection (2,7) preserved across rebuild, got %+v", tx)
	}
}

func TestContextDeepCleanIntermediateScope(t *testing.T) {
	themeKey := NewEnvKey("light")
	theme := NewState("light")
	var leafValue string
	var leafBuilds, midBuilds atomic.Int32

	v := newHeadlessView(nil, 64, 64, 1, func(c *Ctx) {
		Provide(c, themeKey, theme.Get(c), func() {
			Memo(c, 0, func(c *Ctx, _ int) {
				midBuilds.Add(1)
				Memo(c, 0, func(c *Ctx, _ int) {
					Memo(c, 0, func(c *Ctx, _ int) {
						leafBuilds.Add(1)
						leafValue = themeKey.Get(c)
						Box(c).Size(Px(16), Px(16))
					})
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if leafValue != "light" || leafBuilds.Load() != 1 || midBuilds.Load() != 1 {
		t.Fatalf("unexpected initial state val=%q leaf=%d mid=%d", leafValue, leafBuilds.Load(), midBuilds.Load())
	}

	theme.Set("dark")
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if leafValue != "dark" || leafBuilds.Load() != 2 {
		t.Fatalf("expected context update through clean intermediate scopes, val=%q leafBuilds=%d", leafValue, leafBuilds.Load())
	}
}

func TestPresenceZeroIdleChannelSettleAndExiting(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	show := NewState(false)
	var btnNode NodeID
	var clicks atomic.Int32
	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		Box(c).Size(Px(128), Px(128)).Body(func() {
			Presence(c, show.Get(c), PresenceSpec{
				Enter: SpringSpec{Stiffness: 500, Damping: 40, Mass: 1},
				Exit:  SpringSpec{Stiffness: 500, Damping: 40, Mass: 1},
			}, func(c *Ctx, ps PresenceState) {
				Scope(c, func(c *Ctx) {
					btn := Box(c).Size(Px(60), Px(40)).Focusable().OnClick(func(*InputEvent) {
						clicks.Add(1)
					})
					btn.Bind().Opacity(ps.Progress)
					btnNode = btn.id
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if btnNode != 0 || v.surf.ChannelBank().ActiveChannelCount != 0 {
		t.Fatalf("idle Presence should allocate 0 channels and 0 child nodes: btn=%d chans=%d", btnNode, v.surf.ChannelBank().ActiveChannelCount)
	}

	// Show -> allocates 1 spring channel and focusable child.
	show.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if btnNode == 0 || !v.isNodeFocusable(btnNode) {
		t.Fatalf("expected mounted child focusable while visible, btn=%d", btnNode)
	}
	if got := v.surf.ChannelBank().ActiveChannelCount; got != 1 {
		t.Fatalf("expected 1 active channel while shown, got %d", got)
	}

	// Hide -> exiting suppresses focusability and hit/click delivery.
	show.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if v.isNodeFocusable(btnNode) {
		t.Fatal("expected exiting Presence child to not be focusable")
	}
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 10, Y: 10, Button: 0})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 10, Y: 10, Button: 0})
	if clicks.Load() != 0 {
		t.Fatalf("expected clicks blocked on exiting Presence subtree, got %d", clicks.Load())
	}

	// Stale settle notification from previous generation is ignored.
	for ch, ent := range v.settleScopes {
		origGen := ent.gen
		ent.gen = origGen + 99
		v.settleScopes[ch] = ent
		v.onChannelSettled(ch)
		if ent.mem.settled {
			t.Fatal("stale settle generation should have been ignored")
		}
		v.settleScopes[ch] = settleScopeEntry{scope: ent.scope, mem: ent.mem, gen: origGen}
		v.surf.SetChannelNotifySettle(ch, true)
	}

	// Advance until settled -> channel is released completely.
	for i := range 90 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		if v.surf.ChannelBank().ActiveChannelCount == 0 {
			break
		}
		_ = i
	}
	if v.surf.ChannelBank().ActiveChannelCount != 0 {
		t.Fatalf("expected Presence channel released on settle, remaining=%d", v.surf.ChannelBank().ActiveChannelCount)
	}
}

func TestPresenceInterruptExitRestoresNestedScopeMemoPortalClicksAndFocus(t *testing.T) {
	sr := software.NewRenderer(240, 120, 1)
	defer sr.Destroy()

	open := NewState(true)
	var scopeBtn, memoBtn, portalBtn NodeID
	var scopeClicks, memoClicks, portalClicks, memoBuilds atomic.Int32

	memoLeaf := func(c *Ctx, _ int) {
		memoBuilds.Add(1)
		b := Box(c).Size(Px(60), Px(40)).Focusable().OnClick(func(*InputEvent) {
			memoClicks.Add(1)
		})
		memoBtn = b.id
	}

	v := newHeadlessView(sr, 240, 120, 1, func(c *Ctx) {
		Row(c).Size(Px(240), Px(120)).Body(func() {
			Presence(c, open.Get(c), PresenceTransition(TransitionSpec{
				Duration: 240 * time.Millisecond,
			}), func(c *Ctx, ps PresenceState) {
				row := Row(c).Size(Px(240), Px(120))
				row.Bind().Opacity(ps.Progress)
				row.Body(func() {
					// Nested ui.Scope (reused nodeScope on interrupted exit).
					Scope(c, func(c *Ctx) {
						b := Box(c).Size(Px(60), Px(40)).Focusable().OnClick(func(*InputEvent) {
							scopeClicks.Add(1)
						})
						scopeBtn = b.id
					})
					// Clean ui.Memo whose body never re-runs during exit or cancel.
					Memo(c, 1, memoLeaf)
					// Portal inside Presence emitted via portalStack.
					pb := Box(c).Absolute().Portal(PortalOpts{ZOrder: 10}).Pos(140, 10).Size(Px(60), Px(40)).Focusable().OnClick(func(*InputEvent) {
						portalClicks.Add(1)
					})
					portalBtn = pb.id
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	step := func(n int) {
		for range n {
			now += 16 * time.Millisecond
			_, _ = v.stepFrame(16*time.Millisecond, now)
		}
	}
	clickAt := func(x, y float64) {
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: x, Y: y})
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: x, Y: y, Button: 0})
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: x, Y: y, Button: 0})
	}
	assertFocusAndHit := func(phase string, want bool) {
		t.Helper()
		for _, tc := range []struct {
			name string
			id   NodeID
		}{
			{"scope", scopeBtn},
			{"memo", memoBtn},
			{"portal", portalBtn},
		} {
			if got := v.isNodeFocusable(tc.id); got != want {
				t.Fatalf("%s: %s isNodeFocusable=%v, want %v", phase, tc.name, got, want)
			}
			if got := v.buildDevNodeInfo(tc.id).HitTarget; got != want {
				t.Fatalf("%s: %s DevNodeInfo.HitTarget=%v, want %v", phase, tc.name, got, want)
			}
		}
		v.focus.sync(v)
		gotTab := v.focus.nextFocusNode(v, v.rootNode, 0, false)
		if want && gotTab == 0 {
			t.Fatalf("%s: expected Tab focus traversal to find focusable node inside Presence", phase)
		}
		if !want && gotTab != 0 {
			t.Fatalf("%s: expected Tab focus traversal to skip exiting Presence subtree, got node %d", phase, gotTab)
		}
	}

	// 1. Initially open: all 3 controls clickable & focusable.
	step(20)
	if memoBuilds.Load() != 1 {
		t.Fatalf("expected 1 initial Memo build, got %d", memoBuilds.Load())
	}
	assertFocusAndHit("initial-open", true)
	clickAt(30, 20)
	clickAt(90, 20)
	clickAt(170, 30)
	if scopeClicks.Load() != 1 || memoClicks.Load() != 1 || portalClicks.Load() != 1 {
		t.Fatalf("initial clicks = (scope=%d memo=%d portal=%d), want (1,1,1)",
			scopeClicks.Load(), memoClicks.Load(), portalClicks.Load())
	}

	// 2. Start closing (mid-flight ~80ms): clicks, focusability, Tab order, and HitTarget must all be blocked.
	open.Set(false)
	step(5)
	assertFocusAndHit("mid-exit", false)
	clickAt(30, 20)
	clickAt(90, 20)
	clickAt(170, 30)
	if scopeClicks.Load() != 1 || memoClicks.Load() != 1 || portalClicks.Load() != 1 {
		t.Fatalf("mid-exit clicks should be blocked, got (scope=%d memo=%d portal=%d)",
			scopeClicks.Load(), memoClicks.Load(), portalClicks.Load())
	}

	// 3. Interrupt exit mid-flight (open -> closing -> open): all 3 must immediately recover without unmounting.
	open.Set(true)
	step(1)
	assertFocusAndHit("cancel-exit-immediate", true)
	clickAt(30, 20)
	clickAt(90, 20)
	clickAt(170, 30)
	if scopeClicks.Load() != 2 || memoClicks.Load() != 2 || portalClicks.Load() != 2 {
		t.Fatalf("post-interrupt clicks = (scope=%d memo=%d portal=%d), want (2,2,2)",
			scopeClicks.Load(), memoClicks.Load(), portalClicks.Load())
	}
	if memoBuilds.Load() != 1 {
		t.Fatalf("expected clean Memo body to stay at 1 build across exit+cancel, got %d", memoBuilds.Load())
	}

	// 4. After settling back open, clicks & focus still work.
	step(20)
	assertFocusAndHit("cancel-exit-settled", true)
	clickAt(30, 20)
	clickAt(90, 20)
	clickAt(170, 30)
	if scopeClicks.Load() != 3 || memoClicks.Load() != 3 || portalClicks.Load() != 3 {
		t.Fatalf("settled post-interrupt clicks = (scope=%d memo=%d portal=%d), want (3,3,3)",
			scopeClicks.Load(), memoClicks.Load(), portalClicks.Load())
	}
}

func TestMotionDisambiguationSpecChangeAndOnSettle(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	keyed := false
	stiff := NewState(float32(300))
	tgt := NewState(float32(0))
	var chA, chB rt.ChannelID
	var settled atomic.Int32

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		f1 := Spring(c, tgt.Get(c), SpringSpec{Stiffness: float64(stiff.Get(c)), Damping: 30, Mass: 1})
		chA, _, _ = vresolveFloatForTest(c, f1)
		_ = keyed
		Key(c, 7, func() {
			f2 := Spring(c, 50, SpringSpec{Stiffness: 400, Damping: 30, Mass: 1})
			chB, _, _ = vresolveFloatForTest(c, f2)
			OnSettle(c, f2, func() { settled.Add(1) })
		})
		// Intentional same-key sibling call inside same build frame must disambiguate instead of colliding.
		Key(c, 7, func() {
			f3 := Spring(c, 75, SpringSpec{Stiffness: 400, Damping: 30, Mass: 1})
			chC, _, _ := vresolveFloatForTest(c, f3)
			if chC == chB {
				t.Fatalf("duplicate keyed motion collided on channel %v", chC)
			}
		})
		Box(c).Size(Px(32), Px(32))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if !chA.Valid() || !chB.Valid() || chA == chB {
		t.Fatalf("invalid channels chA=%v chB=%v", chA, chB)
	}

	// Spec change re-triggers AnimateChannel cleanly.
	tgt.Set(100)
	stiff.Set(600)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// Already-at-target OnSettle fires without polling spin.
	if settled.Load() != 1 {
		t.Fatalf("expected OnSettle already at target to fire once without spinning, got %d", settled.Load())
	}
	if v.hasAsyncDirtyScopes() {
		t.Fatal("OnSettle should not continuously spin dirty scopes")
	}
}

func TestScrollSeqSyncSpringDisposeAndUncontrolled(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	sc := &ScrollState{}
	hasScroll := NewState(true)
	var onOffCalls int
	var lastOffY float32

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		if hasScroll.Get(c) {
			Col(c).Size(Px(100), Px(100)).Scroll(ScrollOpts{
				State: sc,
				Axes:  ScrollVertical,
				OnOffset: func(_, y float32) {
					onOffCalls++
					lastOffY = y
				},
			}).Body(func() {
				Box(c).Size(Px(100), Px(600))
			})
		} else {
			Box(c).Size(Px(100), Px(100))
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// ScrollTo applies synchronously so Offset() reflects it immediately without waiting for StepFrame.
	sc.ScrollTo(0, 40)
	if _, gotY := sc.Offset(); gotY != 40 {
		t.Fatalf("after synchronous ScrollTo Offset().y = %v, want 40", gotY)
	}

	// AnimateTo triggers spring rather than snapping immediately.
	sc.AnimateTo(0, 200)
	if _, gotY := sc.Offset(); gotY != 40 {
		t.Fatalf("before StepFrame AnimateTo Offset().y = %v, want starting offset 40", gotY)
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	_, midY := sc.Offset()
	if midY <= 40 || midY >= 200 {
		t.Fatalf("expected AnimateTo spring mid-flight offset in (40,200), got %v", midY)
	}
	if onOffCalls == 0 {
		t.Fatalf("expected ScrollOpts.OnOffset to fire during post-frame lifecycle, lastOffY=%v", lastOffY)
	}
	sc.Dispose()

	// Test uncontrolled scroll container channel release when HasScroll turns off.
	unctl := NewState(true)
	var unctlID NodeID
	v2 := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		h := Box(c).Size(Px(100), Px(100))
		unctlID = h.id
		if unctl.Get(c) {
			h.Scroll(ScrollOpts{Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Px(100), Px(400))
			})
		}
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	_, _ = v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	sn := v2.scrolls[unctlID]
	if sn == nil || !sn.chY.Valid() {
		t.Fatalf("expected uncontrolled scroll channel created, sn=%+v", sn)
	}
	chY := sn.chY
	if _, ok := v2.surf.ChannelBank().Value(chY); !ok {
		t.Fatalf("expected uncontrolled scroll channel %v live in ChannelBank", chY)
	}
	unctl.Set(false)
	_, _ = v2.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if _, ok := v2.surf.ChannelBank().Value(chY); ok {
		t.Fatalf("expected uncontrolled scroll channel %v released after HasScroll cleared", chY)
	}
}

func TestTransformedLocalCoordsAndDnDQuery(t *testing.T) {
	sr := software.NewRenderer(200, 200, 1)
	defer sr.Destroy()

	var boxNode NodeID
	var dropLX, dropLY float32
	var gotDrop atomic.Bool

	v := newHeadlessView(sr, 200, 200, 1, func(c *Ctx) {
		b := Box(c).Size(Px(100), Px(100)).Translate(40, 30).
			DragSource(DragSource{
				Threshold: 2,
				OnDragStart: func(*InputEvent) (DragPayload, bool) {
					return DragPayload{Local: "item", Operations: transfer.Copy}, true
				},
			}).
			DropTarget(DropTarget{
				OnDrop: func(de *DragEvent) bool {
					dropLX, dropLY = de.LocalX, de.LocalY
					gotDrop.Store(true)
					return true
				},
			})
		boxNode = b.id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	lx, ly := v.nodeLocalCoords(boxNode, 65, 55)
	if lx != 25 || ly != 25 {
		t.Fatalf("transformed nodeLocalCoords = (%v,%v), want (25,25)", lx, ly)
	}
	id, dlx, dly := v.findMatchingDropTarget(65, 55, nil, true, nil)
	if id != boxNode || dlx != 25 || dly != 25 {
		t.Fatalf("QueryDropTargets mismatch id=%d (%v,%v), want (%d, 25, 25)", id, dlx, dly, boxNode)
	}

	// Dispatch drag start + drop without relying on global syncDragPtr.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 50, Y: 40, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 65, Y: 55, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 65, Y: 55, Button: 0})
	if !gotDrop.Load() || dropLX != 25 || dropLY != 25 {
		t.Fatalf("expected drop hit at local (25,25), gotDrop=%v local=(%v,%v)", gotDrop.Load(), dropLX, dropLY)
	}
}

type detachCleanupHook struct {
	fn func()
}

func (h *detachCleanupHook) Dispose() {
	if h.fn != nil {
		h.fn()
	}
}

func TestSparseLifecycleHoverExitAndDetachDispose(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	showHover := NewState(true)
	var hoverExits atomic.Int32
	var disposed atomic.Int32

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		Use(c, func(h *detachCleanupHook) {
			h.fn = func() { disposed.Add(1) }
		})
		Col(c).Size(Px(128), Px(128)).Body(func() {
			Box(c).Size(Px(40), Px(40)).
				Focus(FocusNode{Trap: true, CaptureShortcuts: true})

			if showHover.Get(c) {
				Box(c).Size(Px(60), Px(60)).Input(Input{
					OnPointerHover: func(entered bool, _ *InputEvent) {
						if !entered {
							hoverExits.Add(1)
						}
					},
					OnLayoutHover: func(entered bool, _ *InputEvent) {
						if !entered {
							hoverExits.Add(1)
						}
					},
				})
			}
		})
	}, RootOpts{})

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if len(v.focusTrapNodes) != 1 || len(v.layoutHoverNodes) != 1 || len(v.shortcutCaptureNodes) != 1 {
		t.Fatalf("expected sparse node registration counts 1/1/1, got %d/%d/%d",
			len(v.focusTrapNodes), len(v.layoutHoverNodes), len(v.shortcutCaptureNodes))
	}

	// Move pointer into hovered box (populates both hoverChain and via StepFrame layoutHoverChain), then unmount it.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 20, Y: 55})
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 24*time.Millisecond)
	showHover.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if hoverExits.Load() == 0 {
		t.Fatal("expected unmounting hovered node to fire hover exit callback")
	}

	v.Detach()
	if disposed.Load() != 1 {
		t.Fatalf("expected Use.Dispose on Detach, disposed=%d", disposed.Load())
	}
}
