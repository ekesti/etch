package ui

import (
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/motion"
)

func TestChannelAndMixMemoStabilityBothWays(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	type cardProps struct {
		alpha Channel
		bg    Color
	}

	parentTick := NewState(0)
	target := NewState[float32](0)
	var propMemoBuilds, closureMemoBuilds int
	var propNodeID, closureNodeID NodeID

	colA := Hex(0xFF0000)
	colB := Hex(0x0000FF)

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		_ = parentTick.Get(c)
		ch := Spring(c, target.Get(c), SpringSnappy())
		bg := Mix(c, colA, colB, ch)

		// Way 1: passing Channel and Mix Color directly in Memo props must NOT bust Memo on parent rebuild.
		Memo(c, cardProps{alpha: ch, bg: bg}, func(c *Ctx, p cardProps) {
			propMemoBuilds++
			propNodeID = Box(c).Size(Px(40), Px(40)).Bg(p.bg).Bind().Opacity(p.alpha).h.id
		})

		// Way 2: passing Channel and Mix Color indirectly into a clean Memo must NOT strip L1 bindings on emit.
		Memo(c, struct{}{}, func(c *Ctx, _ struct{}) {
			closureMemoBuilds++
			closureNodeID = Box(c).Size(Px(40), Px(40)).Bg(bg).Bind().Opacity(ch).h.id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if propMemoBuilds != 1 || closureMemoBuilds != 1 {
		t.Fatalf("initial builds = (prop=%d, closure=%d), want (1, 1)", propMemoBuilds, closureMemoBuilds)
	}

	// Rebuild parent 5 times with settled channel: neither Memo should rebuild.
	for i := 1; i <= 5; i++ {
		parentTick.Set(i)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if propMemoBuilds != 1 || closureMemoBuilds != 1 {
		t.Fatalf("settled parent rebuilds busted Memo: prop=%d closure=%d, want (1, 1)", propMemoBuilds, closureMemoBuilds)
	}

	// Retarget channel (still at curVal=0 during parent build) -> Memo stays clean AND both L1 bindings stay live!
	target.Set(1)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	if ch, _, ok := v.resolveFloatChannel(v.transforms[closureNodeID].chOpacity, &v.ctx); !ok || !ch.Valid() {
		t.Fatalf("closure Memo lost opacity channel after parent rebuild")
	}
	if ch, _, _, ok := v.resolveColorChannel(v.colorBinds[closureNodeID].bg, &v.ctx); !ok || !ch.Valid() {
		t.Fatalf("closure Memo lost Mix color channel after parent rebuild")
	}
	if ch, _, ok := v.resolveFloatChannel(v.transforms[propNodeID].chOpacity, &v.ctx); !ok || !ch.Valid() {
		t.Fatalf("props Memo lost opacity channel after parent rebuild")
	}
	if ch, _, _, ok := v.resolveColorChannel(v.colorBinds[propNodeID].bg, &v.ctx); !ok || !ch.Valid() {
		t.Fatalf("props Memo lost Mix color channel after parent rebuild")
	}
}

func TestHighScopeCountColorAndFloatExprNoOverflow(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	const totalScopes = 4200
	tick := NewState(0)
	var lastCh Channel
	var lastCol Color
	var lastScopeID scopeID

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		for i := range totalScopes {
			Key(c, i, func() {
				Scope(c, func(c *Ctx) {
					if i == totalScopes-1 {
						_ = tick.Get(c)
						lastScopeID = c.curScope
						lastCh = Spring(c, 0.5, SpringSpec{Instant: true})
						lastCol = Mix(c, Hex(0xFF0000), Hex(0x00FF00), lastCh)
					}
				})
			})
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if lastScopeID < 4096 {
		t.Fatalf("expected scopeID >= 4096 to exercise past 12-bit boundary, got %d", lastScopeID)
	}

	// Incremental rebuilds past 512 iterations must NEVER overflow or drop handles!
	for i := 1; i <= 600; i++ {
		tick.Set(i)
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if ch, _, ok := v.resolveFloatChannel(lastCh, &v.ctx); !ok || !ch.Valid() {
		t.Fatalf("scope %d float channel dropped after 600 incremental rebuilds", lastScopeID)
	}
	if ch, _, _, ok := v.resolveColorChannel(lastCol, &v.ctx); !ok || !ch.Valid() {
		t.Fatalf("scope %d Mix color channel dropped after 600 incremental rebuilds", lastScopeID)
	}
}

func TestOnSettleMultipleListenersAndDeferredBuildFiring(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	target := NewState[float32](0)
	mountFirst := NewState(true)
	var firedA, firedB, firedImmediate atomic.Int32
	var firedMidBuild atomic.Bool
	var root *Root

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		root = c.v
		ch := Spring(c, target.Get(c), SpringSnappy())
		if mountFirst.Get(c) {
			Key(c, "listener-a", func() {
				Scope(c, func(c *Ctx) {
					OnSettle(c, ch, func() {
						if root.inScopeBuild {
							firedMidBuild.Store(true)
						}
						firedA.Add(1)
					})
				})
			})
		}
		Key(c, "listener-b", func() {
			Scope(c, func(c *Ctx) {
				OnSettle(c, ch, func() {
					if root.inScopeBuild {
						firedMidBuild.Store(true)
					}
					firedB.Add(1)
				})
			})
		})

		// Already-settled channel must fire deferred after build, never mid-build!
		settledCh := Spring(c, 10, SpringSnappy())
		OnSettle(c, settledCh, func() {
			if root.inScopeBuild {
				firedMidBuild.Store(true)
			}
			firedImmediate.Add(1)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if firedMidBuild.Load() {
		t.Fatal("OnSettle fired synchronously mid-build")
	}
	if firedImmediate.Load() != 1 || firedA.Load() != 1 || firedB.Load() != 1 {
		t.Fatalf("initial settled counts = (imm=%d, A=%d, B=%d), want (1, 1, 1)",
			firedImmediate.Load(), firedA.Load(), firedB.Load())
	}

	// Retarget and let both listeners arm, then dispose listener A mid-flight: listener B MUST still fire!
	target.Set(1)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	mountFirst.Set(false)
	for range 120 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if firedMidBuild.Load() {
		t.Fatal("OnSettle fired synchronously mid-build after retarget")
	}
	if firedA.Load() != 1 {
		t.Fatalf("disposed listener A fired unexpectedly: count=%d, want 1", firedA.Load())
	}
	if firedB.Load() != 2 {
		t.Fatalf("surviving listener B did not fire after A disposed: count=%d, want 2", firedB.Load())
	}
}

func TestOnSettlePresenceScrollAndExprTargets(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	visible := NewState(true)
	exprTarget := NewState[float32](0)
	scrollTick := NewState(0)
	sc := &ScrollState{}

	var presSettled, scrollSettled, exprSettled atomic.Int32
	var firedMidBuild atomic.Bool
	var root *Root

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		root = c.v
		Presence(c, visible.Get(c), PresenceSpec{
			Enter: SpringSnappy(),
			Exit:  SpringSnappy(),
		}, func(c *Ctx, st PresenceState) {
			OnSettle(c, st.Progress, func() {
				if root.inScopeBuild {
					firedMidBuild.Store(true)
				}
				presSettled.Add(1)
			})
			Box(c).Size(Px(20), Px(20))
		})

		Col(c).Size(Px(100), Px(100)).Scroll(ScrollOpts{State: sc, Axes: ScrollVertical}).Body(func() {
			Box(c).Size(Px(100), Px(400))
		})
		if scrollTick.Get(c) > 0 {
			Key(c, "scroll-settle", func() {
				OnSettle(c, sc.OffsetY(c), func() {
					if root.inScopeBuild {
						firedMidBuild.Store(true)
					}
					scrollSettled.Add(1)
				})
			})
		}

		base := Spring(c, exprTarget.Get(c), SpringSnappy())
		derived := Lerp(c, 10, 50, base)
		OnSettle(c, derived, func() {
			if root.inScopeBuild {
				firedMidBuild.Store(true)
			}
			exprSettled.Add(1)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if firedMidBuild.Load() {
		t.Fatal("OnSettle fired synchronously mid-build")
	}
	if presSettled.Load() != 0 {
		t.Fatalf("Presence OnSettle fired prematurely on frame 1: %d", presSettled.Load())
	}
	if exprSettled.Load() != 1 {
		t.Fatalf("initial settled expr count = %d, want 1", exprSettled.Load())
	}

	// Now that scroll bounds are laid out (contentH=400, vpH=100), animate scroll and attach OnSettle.
	sc.AnimateTo(0, 120, SpringSnappy().ForDIP())
	scrollTick.Set(1)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if scrollSettled.Load() != 0 {
		t.Fatalf("ScrollState OnSettle fired prematurely while mid-flight: %d", scrollSettled.Load())
	}

	// Step until Presence enter and ScrollState AnimateTo settle.
	for range 120 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if presSettled.Load() != 1 {
		t.Fatalf("Presence enter OnSettle = %d, want 1", presSettled.Load())
	}
	if scrollSettled.Load() != 1 {
		t.Fatalf("ScrollState AnimateTo OnSettle = %d, want 1", scrollSettled.Load())
	}

	// Retarget derived ChanExpr (0 -> 1), ScrollState (120 -> 240), and Presence exit (visible -> false).
	exprTarget.Set(1)
	sc.AnimateTo(0, 240, SpringSnappy().ForDIP())
	scrollTick.Set(2)
	visible.Set(false)
	for range 120 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if exprSettled.Load() != 2 {
		t.Fatalf("ChanExpr retarget OnSettle = %d, want 2", exprSettled.Load())
	}
	if scrollSettled.Load() != 2 {
		t.Fatalf("ScrollState second AnimateTo OnSettle = %d, want 2", scrollSettled.Load())
	}
	if presSettled.Load() != 2 {
		t.Fatalf("Presence exit OnSettle = %d, want 2", presSettled.Load())
	}
}

func TestTweenSpecUpdateWhileActiveAndOvershootBounds(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	fromSt := NewState[float32](0)
	var twCh, bouncyCh Channel
	var twID rt.ChannelID

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		twCh = Tween(c, true, fromSt.Get(c), 1, motion.TweenSpec{
			Duration: 200 * time.Millisecond,
			Bezier:   [4]float32{0.34, 1.56, 0.64, 1.0}, // overshoots > 1
		}, 1)
		twID, _, _ = c.v.resolveFloatChannel(twCh, c)
		bouncyCh = Spring(c, 1, SpringBouncy(), 0)
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if !twID.Valid() {
		t.Fatal("expected valid tween channel")
	}
	if fe, ok := v.ctx.floatExprAt(twCh.handle); !ok || fe.hi <= 1.05 {
		t.Fatalf("expected overshooting bezier tween hi > 1.05, got ok=%v hi=%v", ok, fe.hi)
	}
	if fe, ok := v.ctx.floatExprAt(bouncyCh.handle); !ok || fe.hi <= 1.15 {
		t.Fatalf("expected SpringBouncy hi > 1.15 (~1.17), got ok=%v hi=%v", ok, fe.hi)
	}

	// Step halfway, then change `from` while active: tween should re-arm with new from.
	now += 100 * time.Millisecond
	_, _ = v.stepFrame(100*time.Millisecond, now)
	fromSt.Set(0.8)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	val, ok := v.surf.ChannelBank().Value(twID)
	if !ok || val < 0.79 {
		t.Fatalf("expected active Tween to pick up updated from=0.8, got val=%v ok=%v", val, ok)
	}
}

func TestPresenceVisualComposesWithChildBindAndStaysBoundedForBitmapGlyphs(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	open := NewState(true)
	childOpTarget := NewState[float32](0.5)
	childTXTarget := NewState[float32](20)
	childSXTarget := NewState[float32](0.8)
	var childID NodeID

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		chOp := Spring(c, childOpTarget.Get(c), SpringSpec{Instant: true})
		chTX := Spring(c, childTXTarget.Get(c), SpringSpec{Instant: true})
		chSX := Spring(c, childSXTarget.Get(c), SpringSpec{Instant: true})
		Presence(c, open.Get(c), PresenceSpec{
			Enter: SpringSnappy(),
			Exit:  SpringSnappy(),
			From:  PresenceVisual{}.Opacity(0).Scale(0.85).TranslateX(10).Rotate(0.5),
		}, func(c *Ctx, _ PresenceState) {
			childID = Box(c).Size(Px(60), Px(30)).
				Bind().Opacity(chOp).TranslateX(chTX).ScaleX(chSX).Node().
				Bg(Hex(0x3B82F6)).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	tr := v.transforms[childID]
	if tr == nil {
		t.Fatal("expected transform state on Presence child")
	}
	// Downscale reveal (0.85..1.0) must be bounded so bitmap glyphs are used instead of Slug fallback!
	if v.scaleFloatExceedsUnit(tr.chSY) {
		t.Fatalf("expected Presence downscale ScaleY to stay bounded for bitmap glyphs")
	}

	// Step enter to settle: child's own Bind() values (Opacity=0.5, TranslateX=20, ScaleX=0.8) MUST be preserved!
	for range 120 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	bank := v.surf.ChannelBank()
	opVal, ok := bank.Value(tr.chOpacity.ch)
	if !ok || opVal < 0.48 || opVal > 0.52 {
		t.Fatalf("composed Opacity after enter settle = %v (ok=%v), want ~0.5", opVal, ok)
	}
	txVal, ok := bank.Value(tr.chX.ch)
	if !ok || txVal < 19.5 || txVal > 20.5 {
		t.Fatalf("composed TranslateX after enter settle = %v (ok=%v), want ~20", txVal, ok)
	}
	sxVal, ok := bank.Value(tr.chSX.ch)
	if !ok || sxVal < 0.78 || sxVal > 0.82 {
		t.Fatalf("composed ScaleX after enter settle = %v (ok=%v), want ~0.8", sxVal, ok)
	}
}

func TestAnimateAndInteractiveSkipUnchangedEmitDirty(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	tick := NewState(0)
	var animID, interID NodeID

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		_ = tick.Get(c)
		animID = Box(c).Size(Px(40), Px(40)).Bg(Hex(0x112233)).
			Animate(Anim{Props: AnimPos, Spring: SpringSnappy()}).id
		interID = Box(c).Size(Px(40), Px(40)).Bg(Hex(0x445566)).
			Interactive(Interactive{Hover: Visual{}.Bg(Hex(0x778899)), Spring: SpringSnappy()}).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// Verify Anim{Props: AnimPos} does NOT silently include AnimVisual flags.
	if spec, ok := v.anims[animID]; !ok || spec.flags != rt.AnimFlagPos {
		t.Fatalf("Anim{Props: AnimPos} flags = %v (ok=%v), want AnimFlagPos only", spec.flags, ok)
	}

	// Rebuild with identical Animate & Interactive specs: neither node should be dirtied for emit!
	tick.Set(1)
	v.buildDirty()
	if v.hdr(animID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatal("unchanged Animate() unconditionally marked nodeDirtySubtreeEmit")
	}
	if v.hdr(interID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatal("unchanged Interactive() unconditionally marked nodeDirtySubtreeEmit")
	}
}
