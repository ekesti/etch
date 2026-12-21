package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestHandleAnimateVisualAndInterruption(t *testing.T) {
	toggled := NewState(false)
	builds := 0
	surf := rt.NewSurface(nil, 400, 200, 1)

	colA := RGBA(0.1, 0.2, 0.9, 1)
	colB := RGBA(0.9, 0.2, 0.1, 1)
	brdA := RGBA(0.2, 0.8, 0.2, 1)
	brdB := RGBA(0.9, 0.8, 0.1, 1)

	v := newView(surf, func(c *Ctx) {
		builds++
		on := toggled.Get(c)
		bg, brd, op, rad, tx, sc := colA, brdA, float32(1.0), float32(4), float32(0), float32(1.0)
		if on {
			bg, brd, op, rad, tx, sc = colB, brdB, float32(0.4), float32(20), float32(60), float32(1.25)
		}
		Key(c, "card", func() {
			Box(c).
				Size(Px(100), Px(50)).
				Bg(bg).
				Border(Stroke(2, brd)).
				Opacity(op).
				Radius(rad).
				TranslateX(tx).
				Scale(sc).
				Animate(Anim{
					Spring: SpringSpec{Stiffness: 220, Damping: 26, Mass: 1},
				})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if surf.ChannelBank().ActiveAnimLeaseCount() != 0 {
		t.Fatalf("expected 0 active anim leases on initial mount, got %d", surf.ChannelBank().ActiveAnimLeaseCount())
	}

	// Trigger visual state change: must animate smoothly without snapping and with 0 L2 rebuilds.
	toggled.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	buildsAfterCommit := builds
	if surf.ChannelBank().ActiveAnimLeaseCount() == 0 {
		t.Fatal("expected active anim leases after visual property change")
	}

	// Step mid-flight (~48ms total) and verify intermediate values.
	for range 3 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	ws := surf.WorkScene()
	if len(ws.Items) == 0 || len(ws.LayerOps) == 0 {
		t.Fatalf("expected emitted items and layerOps, got items=%d layers=%d", len(ws.Items), len(ws.LayerOps))
	}
	midR := ws.Items[0].Color0[0]
	midRad := ws.Items[0].Extra0
	midOp := ws.LayerOps[0].Opacity
	if midR <= 0.12 || midR >= 0.88 {
		t.Fatalf("expected mid-flight Bg.R in (0.12, 0.88), got %v", midR)
	}
	if midRad <= 4.5 || midRad >= 19.5 {
		t.Fatalf("expected mid-flight Radius in (4.5, 19.5), got %v", midRad)
	}
	if midOp <= 0.42 || midOp >= 0.98 {
		t.Fatalf("expected mid-flight Opacity in (0.42, 0.98), got %v", midOp)
	}
	if builds != buildsAfterCommit {
		t.Fatalf("expected 0 L2 rebuilds during visual animation flight, got %d -> %d", buildsAfterCommit, builds)
	}

	// Mid-flight interruption: reverse target back to false!
	toggled.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	buildsAfterInterrupt := builds
	afterIntR := surf.WorkScene().Items[0].Color0[0]
	if math.Abs(float64(afterIntR-midR)) > 0.35 {
		t.Fatalf("mid-flight interruption snapped Bg.R from %v to %v", midR, afterIntR)
	}

	// Settle completely -> back to initial state with 0 active anim leases and 0 rebuilds.
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	if builds != buildsAfterInterrupt {
		t.Fatalf("expected 0 L2 rebuilds during interrupted settle, got %d -> %d", buildsAfterInterrupt, builds)
	}
	if got := surf.ChannelBank().ActiveAnimLeaseCount(); got != 0 {
		t.Fatalf("expected 0 idle anim leases after settle, got %d", got)
	}
	ws = surf.WorkScene()
	if math.Abs(float64(ws.Items[0].Color0[0]-0.1)) > 0.02 {
		t.Fatalf("settled Bg.R = %v, want ~0.1", ws.Items[0].Color0[0])
	}
	if math.Abs(float64(ws.LayerOps[0].Opacity-1.0)) > 0.02 {
		t.Fatalf("settled Opacity = %v, want ~1.0", ws.LayerOps[0].Opacity)
	}
}

func TestHandleAnimateTextFgTransition(t *testing.T) {
	active := NewState(false)
	builds := 0
	surf := rt.NewSurface(nil, 300, 100, 1)
	tr := TransitionSpec{Duration: 120 * time.Millisecond}

	v := newView(surf, func(c *Ctx) {
		builds++
		fg := RGBA(0.1, 0.1, 0.1, 1)
		if active.Get(c) {
			fg = RGBA(0.9, 0.1, 0.1, 1)
		}
		Key(c, "lbl", func() {
			Text(c, "Status").Fg(fg).Animate(Anim{Transition: &tr})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	active.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	buildsAfterCommit := builds

	now += 40 * time.Millisecond
	_, _ = v.stepFrame(40*time.Millisecond, now)
	ws := surf.WorkScene()
	foundGlyph := false
	for _, it := range ws.Items {
		k, _, _ := scene.UnpackItemKind(it.Kind)
		if k == scene.KindGlyphRun {
			foundGlyph = true
			if it.Color0[0] <= 0.15 || it.Color0[0] >= 0.85 {
				t.Fatalf("expected mid-transition glyph Fg.R in (0.15, 0.85), got %v", it.Color0[0])
			}
			break
		}
	}
	if !foundGlyph {
		t.Fatal("expected KindGlyphRun item for animated Text")
	}
	for range 20 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if builds != buildsAfterCommit {
		t.Fatalf("expected 0 L2 rebuilds during Text Fg transition, got %d -> %d", buildsAfterCommit, builds)
	}
	if got := surf.ChannelBank().ActiveAnimLeaseCount(); got != 0 {
		t.Fatalf("expected 0 idle anim leases after Text Fg transition settle, got %d", got)
	}
}

func TestHandleInteractiveHoverPressFocusAndTransform(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 200, 1)
	var btnRef Ref
	builds := 0

	baseBg := RGBA(0.1, 0.1, 0.1, 1)
	hoverBg := RGBA(0.2, 0.5, 0.9, 1)
	pressBg := RGBA(0.9, 0.2, 0.2, 1)
	focusBrd := RGBA(0.1, 0.9, 0.3, 1)

	v := newView(surf, func(c *Ctx) {
		builds++
		Box(c).
			Ref(&btnRef).
			Size(Px(120), Px(40)).
			Bg(baseBg).
			Border(Stroke(2, RGBA(0.3, 0.3, 0.3, 1))).
			Focusable().
			Interactive(Interactive{
				Hover:  Visual{}.Bg(hoverBg).Scale(1.08).TranslateY(-4),
				Press:  Visual{}.Bg(pressBg).Scale(0.92).TranslateY(2),
				Focus:  Visual{}.Border(Stroke(2, focusBrd)),
				Spring: SpringSpec{Stiffness: 900, Damping: 60, Mass: 1},
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	initialBuilds := builds
	if got := surf.ChannelBank().ActiveInteractiveLeaseCount(); got != 0 {
		t.Fatalf("expected 0 idle interactive leases on mount, got %d", got)
	}

	stepMany := func(n int) {
		for range n {
			now += 8 * time.Millisecond
			_, _ = v.stepFrame(8*time.Millisecond, now)
		}
	}

	// 1. Hover: Bg -> hoverBg, Scale -> ~1.08, TranslateY -> < 0, with 0 L2 rebuilds!
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 30, Y: 20}, now+8*time.Millisecond)
	stepMany(30)
	ws := surf.WorkScene()
	if len(ws.Items) == 0 || ws.Items[0].Color0[2] < 0.8 {
		t.Fatalf("expected hovered Bg near hoverBg %v, got %+v", hoverBg.Premul(), ws.Items[0].Color0)
	}
	xfIdx, _ := scene.UnpackXFFlags(ws.Items[0].XFFlags)
	if int(xfIdx) >= len(ws.Transforms) || ws.Transforms[xfIdx].H[0][0] < 1.05 {
		t.Fatalf("expected hover Scale ~1.08 on transform slot %d, got %+v", xfIdx, ws.Transforms[xfIdx].H)
	}

	// 2. Press while hovered: Press Bg overrides Hover Bg AND Scale drops < 0.95!
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 30, Y: 20, Button: 0, Buttons: 1}, now+8*time.Millisecond)
	stepMany(30)
	ws = surf.WorkScene()
	if ws.Items[0].Color0[0] < 0.8 {
		t.Fatalf("expected pressed Bg.R near 0.9 over hover, got %v", ws.Items[0].Color0)
	}
	if ws.Transforms[xfIdx].H[0][0] > 0.95 {
		t.Fatalf("expected press Scale ~0.92, got %v", ws.Transforms[xfIdx].H[0][0])
	}

	// Release pointer while staying hovered.
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 30, Y: 20, Button: 0, Buttons: 0}, now+8*time.Millisecond)
	stepMany(30)

	// 3. Keyboard FocusVisible while hovered: Focus border ring (green) renders cleanly over hover!
	btnRef.Focus()
	stepMany(30)
	ws = surf.WorkScene()
	// Border RGB is stored in Param[1..3] on fused rect items.
	if ws.Items[0].Param[2] < 0.8 {
		t.Fatalf("expected FocusVisible green border Param[2] near 0.9, got %v", ws.Items[0].Param)
	}
	if builds != initialBuilds {
		t.Fatalf("expected 0 L2 rebuilds across Hover + Press + FocusVisible leases, got %d -> %d", initialBuilds, builds)
	}

	// 4. Leave + Blur -> settles back to base with 0 active interactive leases!
	btnRef.Blur()
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 350, Y: 180}, now+8*time.Millisecond)
	stepMany(50)
	if got := surf.ChannelBank().ActiveInteractiveLeaseCount(); got != 0 {
		t.Fatalf("expected 0 active interactive leases after leave+blur settle, got %d", got)
	}
}

func TestPresenceSpecFromDeclarativeOpacityScaleTranslate(t *testing.T) {
	open := NewState(true)
	builds := 0
	surf := rt.NewSurface(nil, 300, 200, 1)

	v := newView(surf, func(c *Ctx) {
		builds++
		Presence(c, open.Get(c), PresenceSpec{
			Enter: SpringSpec{Stiffness: 260, Damping: 26, Mass: 1},
			Exit:  SpringSpec{Stiffness: 260, Damping: 26, Mass: 1},
			From:  PresenceVisual{}.Opacity(0).Scale(0.85).TranslateY(16),
		}, func(c *Ctx, _ PresenceState) {
			Box(c).Size(Px(100), Px(40)).Bg(Hex(0x3B82F6))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	// Frame 0 on enter starts at From values (Opacity=0, Scale=0.85, TranslateY=16).
	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	buildsAfterMount := builds
	ws := surf.WorkScene()
	if len(ws.Items) == 0 {
		t.Fatal("expected Presence child item on enter")
	}
	if ws.Items[0].Color0[3] > 0.05 {
		t.Fatalf("expected enter frame 0 alpha near 0, got %v", ws.Items[0].Color0[3])
	}
	xfIdx, _ := scene.UnpackXFFlags(ws.Items[0].XFFlags)
	if int(xfIdx) >= len(ws.Transforms) || math.Abs(float64(ws.Transforms[xfIdx].H[0][0]-0.85)) > 0.05 {
		t.Fatalf("expected enter frame 0 Scale near 0.85, got %v", ws.Transforms[xfIdx].H[0][0])
	}

	// Step enter to settle -> Opacity=1, Scale=1, TranslateY=0, 0 L2 rebuilds!
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	if builds != buildsAfterMount {
		t.Fatalf("expected 0 L2 rebuilds during Presence From enter, got %d -> %d", buildsAfterMount, builds)
	}
	ws = surf.WorkScene()
	if ws.Items[0].Color0[3] < 0.95 {
		t.Fatalf("expected settled enter alpha near 1, got %v", ws.Items[0].Color0[3])
	}
	if math.Abs(float64(ws.Transforms[xfIdx].H[0][0]-1.0)) > 0.02 {
		t.Fatalf("expected settled enter Scale near 1.0, got %v", ws.Transforms[xfIdx].H[0][0])
	}

	// Exit: remains mounted while animating back to From, then unmounts on settle!
	open.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	now += 32 * time.Millisecond
	_, _ = v.stepFrame(32*time.Millisecond, now)
	ws = surf.WorkScene()
	if len(ws.Items) == 0 {
		t.Fatal("expected Presence child to remain mounted mid-exit")
	}
	if ws.Items[0].Color0[3] >= 0.95 || ws.Items[0].Color0[3] <= 0.02 {
		t.Fatalf("expected mid-exit alpha in (0.02, 0.95), got %v", ws.Items[0].Color0[3])
	}

	for range 150 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	if len(surf.WorkScene().Items) != 0 {
		t.Fatalf("expected Presence child unmounted after exit settle, got %d items", len(surf.WorkScene().Items))
	}
}

func TestHandleAnimateShrinkSizeAndConditionalOpacityLayer(t *testing.T) {
	// 1. Shrinking 156 -> 76 with Animate(Anim{Props: AnimSize}) must NOT push an unnecessary
	//    LayerOpPush and must animate width smoothly down from 156 toward 76.
	wide := NewState(true)
	surf := rt.NewSurface(nil, 300, 120, 1)
	v := newView(surf, func(c *Ctx) {
		w := float32(76)
		if wide.Get(c) {
			w = 156
		}
		Key(c, "dock", func() {
			Box(c).Size(Px(w), Px(40)).Bg(Hex(0x222222)).Radius(12).Clip(ClipRounded).
				Animate(Anim{Props: AnimSize, Spring: SpringSpec{Stiffness: 240, Damping: 26, Mass: 1}})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if len(surf.WorkScene().LayerOps) != 0 {
		t.Fatalf("non-opacity Animate node pushed %d redundant LayerOps, want 0", len(surf.WorkScene().LayerOps))
	}

	wide.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	ws := surf.WorkScene()
	if len(ws.LayerOps) != 0 {
		t.Fatalf("shrinking non-opacity Animate node pushed %d redundant LayerOps, want 0", len(ws.LayerOps))
	}
	if len(ws.Items) == 0 || ws.Items[0].Geom[2] <= 100 {
		t.Fatalf("expected shrinking Animate node to start near 156 (not snap to 76), got W=%v", ws.Items[0].Geom[2])
	}
	if len(ws.Clips) == 0 || ws.Clips[0].Rect[2] <= 100 {
		t.Fatalf("expected shrinking Animate clip to start near 156 (not snap to 76), got clipW=%v", ws.Clips[0].Rect[2])
	}
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	if gotW := surf.WorkScene().Items[0].Geom[2]; math.Abs(float64(gotW-76)) > 0.5 {
		t.Fatalf("expected settled shrink width ~76, got %v", gotW)
	}

	// 2. Conditional Opacity (omitted -> 0.3 -> omitted) animates both 1.0->0.3 and 0.3->1.0
	//    while avoiding LayerOpPush on initial non-dimmed mount.
	dimmed := NewState(false)
	surf2 := rt.NewSurface(nil, 200, 100, 1)
	v2 := newView(surf2, func(c *Ctx) {
		Key(c, "fade", func() {
			h := Box(c).Size(Px(80), Px(40)).Bg(Hex(0x3B82F6))
			if dimmed.Get(c) {
				h.Opacity(0.3)
			}
			h.Animate(Anim{Spring: SpringSpec{Stiffness: 220, Damping: 26, Mass: 1}})
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()

	now = 0
	_, _ = v2.stepFrame(0, now)
	if len(surf2.WorkScene().LayerOps) != 0 {
		t.Fatalf("initial non-dimmed node pushed %d LayerOps, want 0", len(surf2.WorkScene().LayerOps))
	}
	dimmed.Set(true)
	now += 16 * time.Millisecond
	_, _ = v2.stepFrame(16*time.Millisecond, now)
	now += 32 * time.Millisecond
	_, _ = v2.stepFrame(32*time.Millisecond, now)
	if ops := surf2.WorkScene().LayerOps; len(ops) == 0 || ops[0].Opacity <= 0.32 || ops[0].Opacity >= 0.98 {
		t.Fatalf("expected 1.0->0.3 mid-flight opacity in (0.32, 0.98), got %+v", ops)
	}
	for range 100 {
		now += 8333 * time.Microsecond
		_, _ = v2.stepFrame(8333*time.Microsecond, now)
	}

	// Remove .Opacity(0.3) conditionally -> must still animate smoothly 0.3 -> 1.0!
	dimmed.Set(false)
	now += 16 * time.Millisecond
	_, _ = v2.stepFrame(16*time.Millisecond, now)
	now += 32 * time.Millisecond
	_, _ = v2.stepFrame(32*time.Millisecond, now)
	if ops := surf2.WorkScene().LayerOps; len(ops) == 0 || ops[0].Opacity <= 0.32 || ops[0].Opacity >= 0.98 {
		t.Fatalf("expected 0.3->1.0 mid-flight opacity in (0.32, 0.98), got %+v", ops)
	}
}

func TestHandleAnimateSizeWithChildScopes(t *testing.T) {
	// Regression test: an Animate(Anim{Props: AnimSize}) container with nested Scope children
	// must NOT split its pre-children BgItem/ClipSlot and post-children AddAnimNode across
	// separate retained segments (which breaks slot rebasing on grow and shrink).
	wide := NewState(false)
	surf := rt.NewSurface(nil, 300, 120, 1)
	v := newView(surf, func(c *Ctx) {
		isWide := wide.Get(c)
		w := float32(76)
		if isWide {
			w = 156
		}
		Key(c, "dock-with-scopes", func() {
			Row(c).Size(Px(w), Px(40)).Bg(Hex(0x222222)).Radius(12).Clip(ClipRounded).
				Animate(Anim{Props: AnimSize, Spring: SpringSpec{Stiffness: 240, Damping: 26, Mass: 1}}).
				Body(func() {
					Scope(c, func(sc *Ctx) {
						Box(sc).Size(Px(24), Px(24)).Bg(Hex(0x4F46E5))
					})
					if isWide {
						Scope(c, func(sc *Ctx) {
							Box(sc).Size(Px(60), Px(24)).Bg(Hex(0x22C55E))
						})
					}
				})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	dockBgWidth := func() float32 {
		ws := surf.WorkScene()
		for _, it := range ws.Items {
			if it.Geom[3] >= 39 && it.Geom[3] <= 41 {
				return it.Geom[2]
			}
		}
		return -1
	}

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if w := dockBgWidth(); math.Abs(float64(w-76)) > 0.5 {
		t.Fatalf("initial dock width = %v, want 76", w)
	}

	// Grow 76 -> 156: must start near 76 (not snap to 156) and glide smoothly.
	wide.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	wGrow0 := dockBgWidth()
	if wGrow0 <= 75 || wGrow0 >= 120 {
		t.Fatalf("growing dock with child Scopes snapped instead of starting near 76: got %v", wGrow0)
	}
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	if w := dockBgWidth(); math.Abs(float64(w-156)) > 0.5 {
		t.Fatalf("settled grown dock width = %v, want 156", w)
	}

	// Shrink 156 -> 76: must start near 156 (not snap to 76) and glide smoothly.
	wide.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	wShrink0 := dockBgWidth()
	if wShrink0 <= 110 || wShrink0 >= 157 {
		t.Fatalf("shrinking dock with child Scopes snapped instead of starting near 156: got %v", wShrink0)
	}
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	if w := dockBgWidth(); math.Abs(float64(w-76)) > 0.5 {
		t.Fatalf("settled shrunk dock width = %v, want 76", w)
	}
}
