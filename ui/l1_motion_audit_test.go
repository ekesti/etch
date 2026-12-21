package ui

import (
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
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

func TestLeafOpDoesNotDropMixBgOrFightInteractiveBg(t *testing.T) {
	t.Parallel()
	// 1. Childless Box with Bg(Mix) + Bind().Opacity(ch) must keep BOTH the Mix color channel and opacity!
	sr1 := software.NewRenderer(64, 64, 1)
	defer sr1.Destroy()
	surf1 := rt.NewSurface(sr1, 64, 64, 1)
	var mixID, opID rt.ChannelID
	v1 := newView(surf1, func(c *Ctx) {
		mixCh := Spring(c, 0, SpringSpec{Instant: true})
		opCh := Spring(c, 1, SpringSpec{Instant: true})
		mixID, opID = mixCh.ch, opCh.ch
		Box(c).Size(Px(40), Px(40)).Bg(Mix(c, Hex(0xFF0000), Hex(0x0000FF), mixCh)).Bind().Opacity(opCh)
	}, RootOpts{DisableTasks: true})
	defer v1.Detach()

	now := time.Duration(0)
	_, _ = v1.stepFrame(0, now)
	r, _, b, _ := samplePixelRGBA(sr1, 64, 20, 20)
	if r < 240 || b > 10 {
		t.Fatalf("initial Mix+Opacity pixel = (%d, _, %d), want red", r, b)
	}
	// Drive Mix to 1 (blue) and Opacity to 0.5: must render semi-transparent blue, NOT dropped red!
	surf1.SetChannel(mixID, 1)
	surf1.SetChannel(opID, 0.5)
	now += 16 * time.Millisecond
	_, _ = v1.stepFrame(16*time.Millisecond, now)
	r, _, b, a := samplePixelRGBA(sr1, 64, 20, 20)
	if b < 110 || r > 15 || a < 110 || a > 145 {
		t.Fatalf("driven Mix=1 + Opacity=0.5 pixel = (r=%d, b=%d, a=%d), want semi-transparent blue", r, b, a)
	}

	// 2. Childless Box with Interactive(Hover.Bg) + Bind().Opacity(ch): fading opCh -> 0 while hovered must fade to 0!
	sr2 := software.NewRenderer(64, 64, 1)
	defer sr2.Destroy()
	surf2 := rt.NewSurface(sr2, 64, 64, 1)
	var op2ID rt.ChannelID
	v2 := newView(surf2, func(c *Ctx) {
		opCh := Spring(c, 1, SpringSpec{Instant: true})
		op2ID = opCh.ch
		Box(c).Size(Px(40), Px(40)).Bg(Hex(0xFF0000)).
			Interactive(Interactive{Hover: Visual{}.Bg(Hex(0x00FF00)), Spring: SpringSpec{Instant: true}}).
			Bind().Opacity(opCh)
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()

	now = 0
	_, _ = v2.stepFrame(0, now)
	surf2.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 20, Y: 20}, now+8*time.Millisecond)
	now += 16 * time.Millisecond
	_, _ = v2.stepFrame(16*time.Millisecond, now)
	_, g, _, a := samplePixelRGBA(sr2, 64, 20, 20)
	if g < 240 || a < 240 {
		t.Fatalf("hovered Interactive.Bg pixel = (g=%d, a=%d), want opaque green", g, a)
	}
	surf2.SetChannel(op2ID, 0)
	now += 16 * time.Millisecond
	_, _ = v2.stepFrame(16*time.Millisecond, now)
	_, g, _, a = samplePixelRGBA(sr2, 64, 20, 20)
	if a > 5 || g > 5 {
		t.Fatalf("hovered Interactive.Bg with opCh=0 stayed opaque: (g=%d, a=%d), want transparent", g, a)
	}
}

func TestBoundOpacityComposesWithInteractiveOpacity(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()
	surf := rt.NewSurface(sr, 64, 64, 1)
	var opID rt.ChannelID

	v := newView(surf, func(c *Ctx) {
		opCh := Spring(c, 1, SpringSpec{Instant: true})
		opID = opCh.ch
		Box(c).Size(Px(40), Px(40)).Bg(Hex(0x00FF00)).
			Interactive(Interactive{Hover: Visual{}.Opacity(0.5), Spring: SpringSpec{Instant: true}}).
			Bind().Opacity(opCh)
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	_, g, _, a := samplePixelRGBA(sr, 64, 20, 20)
	if g < 240 || a < 240 {
		t.Fatalf("unhovered pixel = (g=%d, a=%d), want opaque green", g, a)
	}

	// Hovering while Bind().Opacity(1) is active must dim opacity to 0.5!
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 20, Y: 20}, now+8*time.Millisecond)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	_, g, _, a = samplePixelRGBA(sr, 64, 20, 20)
	if a < 110 || a > 145 || g < 110 || g > 145 {
		t.Fatalf("hovered composed opacity pixel = (g=%d, a=%d), want ~128", g, a)
	}

	// Setting opCh=0.5 while hovered (0.5) must multiply to ~0.25!
	surf.SetChannel(opID, 0.5)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	_, _, _, a = samplePixelRGBA(sr, 64, 20, 20)
	if a < 50 || a > 80 {
		t.Fatalf("composed 0.5*0.5 opacity alpha = %d, want ~64", a)
	}
}

func TestCustomHitAndNegativeZOrderHitEmitAndInteractiveTransformOpts(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()
	surf := rt.NewSurface(sr, 128, 128, 1)

	var bgClicks, fgClicks, customClicks atomic.Int32
	v := newView(surf, func(c *Ctx) {
		ZStack(c).Size(Px(128), Px(128)).Body(func() {
			// Negative ZOrder backdrop declared AFTER normal foreground must still hit BEHIND it!
			Box(c).Size(Px(50), Px(50)).OnClick(func(*InputEvent) { fgClicks.Add(1) })
			Box(c).Size(Px(50), Px(50)).ZOrder(-1).OnClick(func(*InputEvent) { bgClicks.Add(1) })

			// CustomHit node at (60, 0, 50x50): only accepts local x >= 25!
			Box(c).Pos(60, 0).Size(Px(50), Px(50)).OnClick(func(*InputEvent) { bgClicks.Add(10) })
			Box(c).Pos(60, 0).Size(Px(50), Px(50)).Input(Input{
				CustomHit: func(lx, ly float32) bool { return lx >= 25 },
				OnClick:   func(*InputEvent) { customClicks.Add(1) },
			})

			// Interactive transform with HoverOut and SuppressHover must forward options to ChannelBind!
			Box(c).Pos(0, 60).Size(Px(40), Px(40)).Interactive(Interactive{
				Hover:  Visual{}.Scale(1.1).HoverOut(SpringGentle()).SuppressHover(true),
				Spring: SpringSnappy(),
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// Click at (25, 25): must hit ZOrder(0) foreground, NOT ZOrder(-1) backdrop!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 25, Y: 25, Button: 0, Buttons: 1, Timestamp: now})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 25, Y: 25, Button: 0, Timestamp: now + time.Millisecond})
	if fgClicks.Load() != 1 || bgClicks.Load() != 0 {
		t.Fatalf("negative ZOrder click = (fg=%d, bg=%d), want (1, 0)", fgClicks.Load(), bgClicks.Load())
	}

	// Click CustomHit at (70, 25) -> local x = 10 < 25 -> rejected, falls through to underlying node!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 70, Y: 25, Button: 0, Buttons: 1, Timestamp: now + 2*time.Millisecond})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 70, Y: 25, Button: 0, Timestamp: now + 3*time.Millisecond})
	if customClicks.Load() != 0 || bgClicks.Load() != 10 {
		t.Fatalf("CustomHit reject click = (custom=%d, bg=%d), want (0, 10)", customClicks.Load(), bgClicks.Load())
	}

	// Click CustomHit at (95, 25) -> local x = 35 >= 25 -> accepted!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 95, Y: 25, Button: 0, Buttons: 1, Timestamp: now + 4*time.Millisecond})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 95, Y: 25, Button: 0, Timestamp: now + 5*time.Millisecond})
	if customClicks.Load() != 1 {
		t.Fatalf("CustomHit accept click = %d, want 1", customClicks.Load())
	}

	// Verify BindInteractiveTransform forwarded SuppressHover and HasOutSpring.
	foundXFOpts := false
	for _, cb := range surf.ActiveMeta().ChannelBinds {
		if cb.TargetKind == rt.TargetTransform2D && cb.EventMask == rt.EventHover {
			if cb.SuppressHover && cb.HasOutSpring {
				foundXFOpts = true
				break
			}
		}
	}
	if !foundXFOpts {
		t.Fatal("expected BindInteractiveTransform to forward SuppressHover and HasOutSpring")
	}
}

func TestPaddedSubpixelDocLayoutInPlaceEmitSucceeds(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(200, 120, 1)
	defer sr.Destroy()

	src := text.NewSource("Hello world\nSecond paragraph\nThird paragraph")
	var docNodeID NodeID
	v := newHeadlessView(sr, 200, 120, 1.5, func(c *Ctx) {
		docNodeID = TextSource(c, src, text.Style{Size: 14}).
			Pos(3.3, 4.7).
			Size(Px(160), Px(80)).
			PadAll(8).
			Fg(Hex(0xFFFFFF)).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// Mark doc node dirty after a source edit: padded + subpixel DocLayout must qualify for inPlaceOnly!
	src.Edit(6, 5, "edited")
	v.markNodeDirty(docNodeID, nodeDirtyEmitSelf)
	if !v.canEmitRetainedSeedsInPlace(1.5, v.surf.AccessibilityOn(), v.devEmitItemNodesActive()) {
		t.Fatal("padded/subpixel DocLayout failed canEmitRetainedSeedsInPlace")
	}
}

func TestUnifiedZeroAllocMaterialShaderAndUiShaderSugar(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	tick := NewState(0)
	var mat gpu.MaterialHandle
	var tex gpu.TextureHandle
	var chID rt.ChannelID
	var shaderNodeID, matNodeID NodeID

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		_ = tick.Get(c)
		if !mat.Valid() {
			var err error
			mat, err = c.Resources().RegisterMaterial(gpu.MaterialDesc{Name: "unified-shader-test"})
			if err != nil {
				t.Fatalf("RegisterMaterial: %v", err)
			}
		}
		if !tex.Valid() {
			var err error
			tex, err = c.Resources().RegisterTexture(gpu.ExternalTextureDesc{
				Kind:      gpu.ExternalHandleSoftwareBuffer,
				Width:     1,
				Height:    1,
				Format:    gpu.TexFormatRGBA8Premul,
				CPUPixels: []byte{255, 255, 255, 255},
				CPUStride: 4,
			})
			if err != nil {
				t.Fatalf("RegisterTexture: %v", err)
			}
		}
		ch := Spring(c, 0.25, SpringSpec{Instant: true})
		chID = ch.ch

		// 1. ui.Shader must be backed by MaterialShader (0 Draw closures) and honor chained .Radius() and .CornerStyle()!
		shaderNodeID = Shader(c, mat, ShaderOpts{
			Width:           48,
			Height:          48,
			BackdropBlur:    6,
			FilterNearest:   true,
			Tex0:            tex,
			UniformChannels: [3][4]Channel{0: {1: ch}},
		}).Radius(14).CornerStyle(CornerContinuous).id

		// 2. MaterialShader directly supports UniformChannels, Tex0..3, FilterNearest, BackdropBlur without touching BlurRadius!
		ms := MaterialShader(mat, ShaderOpts{
			BackdropBlur:    8,
			FilterNearest:   true,
			Tex0:            tex,
			UniformChannels: [3][4]Channel{1: {2: ch}},
		})
		if ms.BlurRadius != 0 {
			t.Fatalf("MaterialShader mutated BlurRadius=%v, want 0 (BackdropBlur=%v)", ms.BlurRadius, ms.BackdropBlur)
		}
		matNodeID = Box(c).Size(Px(48), Px(48)).Radius(10).CornerStyle(CornerBevel).Material(ms).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)

	// Verify ui.Shader allocated ZERO Draw closures!
	if v.draws[shaderNodeID] != nil {
		t.Fatal("ui.Shader allocated a Draw closure instead of using MaterialShader")
	}

	ws := v.surf.WorkScene()
	var customCount int
	var sawSquircle, sawBevel, sawNearest, sawBackdrop bool
	for _, it := range ws.Items {
		k, _, _ := scene.UnpackItemKind(it.Kind)
		if k != scene.KindCustom {
			continue
		}
		customCount++
		_, fl := scene.UnpackXFFlags(it.XFFlags)
		if fl&scene.FlagFilterNearest != 0 {
			sawNearest = true
		}
		if fl&scene.FlagSquircle != 0 {
			sawSquircle = true
		}
		if fl&scene.FlagBevel != 0 {
			sawBevel = true
		}
	}
	for _, cb := range ws.CustomBindings {
		if cb.Flags&scene.CustomBindBackdrop != 0 && cb.BackdropBlur > 0 && cb.Tex[0] != 0 {
			sawBackdrop = true
		}
	}
	if customCount != 2 || !sawSquircle || !sawBevel || !sawNearest || !sawBackdrop {
		t.Fatalf("unified shader flags mismatch: count=%d squircle=%v bevel=%v nearest=%v backdrop=%v",
			customCount, sawSquircle, sawBevel, sawNearest, sawBackdrop)
	}

	// Verify L1 UniformChannel updates drive BOTH ui.Shader and MaterialShader without rebuild!
	v.surf.SetChannel(chID, 0.75)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	ws = v.surf.WorkScene()
	var sawU0, sawU1 bool
	for _, it := range ws.Items {
		k, pid, _ := scene.UnpackItemKind(it.Kind)
		if k != scene.KindCustom {
			continue
		}
		if it.Param[1] > 0.74 && it.Param[1] < 0.76 {
			sawU0 = true
		}
		if pid > 0 && ws.Params[pid].Color[2] > 0.74 && ws.Params[pid].Color[2] < 0.76 {
			sawU1 = true
		}
	}
	if !sawU0 || !sawU1 {
		t.Fatalf("expected UniformChannels to update both ui.Shader (sawU0=%v) and MaterialShader (sawU1=%v)", sawU0, sawU1)
	}

	// Unchanged rebuild must NOT mark shader/material nodes dirty for emit!
	tick.Set(1)
	v.buildDirty()
	if v.hdr(shaderNodeID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatal("unchanged ui.Shader marked nodeDirtySubtreeEmit")
	}
	if v.hdr(matNodeID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatal("unchanged MaterialShader marked nodeDirtySubtreeEmit")
	}
}
