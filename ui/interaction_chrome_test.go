package ui

import (
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	pubinput "ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/transfer"
)

func TestWakeAfterConditionalAndLerpActive(t *testing.T) {
	armed := NewState(false)
	target := NewState[float32](0)
	builds := 0
	lerpActive := false

	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		builds++
		if armed.Get(c) {
			c.WakeAfter(50 * time.Millisecond)
		}
		sp := Spring(c, target.Get(c), SpringSpec{Stiffness: 300, Damping: 30, Mass: 1})
		derived := Lerp(c, 10, 100, sp)
		lerpActive = derived.Active(c)
		Box(c).Size(Px(40), Px(40)).Bind().TranslateX(derived)
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if lerpActive {
		t.Fatal("expected idle Lerp to be inactive")
	}

	armed.Set(true)
	target.Set(1)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !lerpActive {
		t.Fatal("expected active spring Lerp to report Active(c)=true")
	}
	beforeWakeBuilds := builds

	// Advance past WakeAfter(50ms).
	v.stepFrame(60*time.Millisecond, 92*time.Millisecond)
	if builds <= beforeWakeBuilds {
		t.Fatalf("expected WakeAfter to dirty scope; builds stayed at %d", builds)
	}
}

func TestBorderOverlayPassThroughSubtreeAndRetainedClipDraw(t *testing.T) {
	pass := NewState(true)
	childHits := 0
	drawCalls := 0
	var innerBounds geom.RectF

	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		Box(c).Size(Px(200), Px(100)).
			Clip(ClipRounded).Radius(12).
			Border(Border{Width: 4, Color: RGBA(1, 0, 0, 1), Position: BorderOverlay}).
			PassThroughSubtree(pass.Get(c)).
			Body(func() {
				Box(c).Fill().
					OnLayout(func(b, _ geom.RectF) { innerBounds = b }).
					OnClick(func(*InputEvent) { childHits++ }).
					Draw(func(cv *Canvas, r geom.RectF) {
						drawCalls++
						cv.PushClip(r)
						cv.FillRect(r, RGBA(0, 1, 0, 1))
						cv.PopClip()
					})
			})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if innerBounds.W != 200 || innerBounds.H != 100 {
		t.Fatalf("BorderOverlay should not inset layout; got %+v", innerBounds)
	}

	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 50, Y: 50, Button: 0})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 50, Y: 50, Button: 0})
	if childHits != 0 {
		t.Fatalf("PassThroughSubtree(true) failed to suppress child click; hits=%d", childHits)
	}

	pass.Set(false)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 50, Y: 50, Button: 0})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 50, Y: 50, Button: 0})
	if childHits != 1 {
		t.Fatalf("PassThroughSubtree(false) should restore child click; hits=%d", childHits)
	}
	if drawCalls == 0 {
		t.Fatal("expected Draw callback to execute")
	}
}

func TestPointerCancelOnDragOutAndDragSourceChildClick(t *testing.T) {
	pressed := false
	canceled := 0
	closeClicks := 0
	dragsStarted := 0
	droppedLocal := ""
	seenActiveDrag := false

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Scope(c, func(c *Ctx) {
			_, seenActiveDrag = c.ActiveDrag()
		})
		Col(c).Fill().Body(func() {
			// Button 1: uncaptured press -> drag out -> release outside must fire OnPointerCancel.
			Box(c).Size(Px(100), Px(40)).Input(Input{
				OnPointerDown:   func(*InputEvent) { pressed = true },
				OnPointerUp:     func(*InputEvent) { pressed = false },
				OnPointerCancel: func(*InputEvent) { pressed = false; canceled++ },
			})
			// Row 2: DragSource parent with an interactive close button child + DropTarget sibling.
			Row(c).Size(Px(200), Px(40)).
				DragSource(DragSource{
					Threshold: 3,
					OnDragStart: func(*InputEvent) (DragPayload, bool) {
						dragsStarted++
						return DragPayload{Local: "card-42"}, true
					},
				}).
				Body(func() {
					Box(c).Size(Px(24), Px(24)).OnClick(func(*InputEvent) { closeClicks++ })
				})
			Box(c).Size(Px(200), Px(60)).DropTarget(DropTarget{
				AcceptFormats: []transfer.Format{"application/x-custom"},
				OnDrop: func(de *DragEvent) bool {
					if s, ok := de.Local.(string); ok {
						droppedLocal = s
						return true
					}
					return false
				},
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. Press inside button 1 (Y=20), release outside (Y=250).
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 20, Button: 0})
	if !pressed {
		t.Fatal("expected pressed=true after PointerDown")
	}
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 250, Button: 0})
	if pressed || canceled != 1 {
		t.Fatalf("expected drag-out release to cancel pressed state; pressed=%v canceled=%d", pressed, canceled)
	}

	// 2. Press on child close button (X=10, Y=50) with 6px jitter inside close button -> must click, not drag.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 10, Y: 50, Button: 0})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 16, Y: 52})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 16, Y: 52, Button: 0})
	if closeClicks != 1 || dragsStarted != 0 {
		t.Fatalf("expected child button click without parent drag; closeClicks=%d dragsStarted=%d", closeClicks, dragsStarted)
	}

	// 3. Drag parent row (X=100, Y=55) onto DropTarget (X=100, Y=110) with local-only payload.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 100, Y: 55, Button: 0})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 100, Y: 110})
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !seenActiveDrag {
		t.Fatal("expected Scope reading ActiveDrag() to rebuild when drag starts without Preview")
	}
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 100, Y: 110, Button: 0})
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if droppedLocal != "card-42" || seenActiveDrag {
		t.Fatalf("expected local drop and ActiveDrag reset; dropped=%q active=%v", droppedLocal, seenActiveDrag)
	}
}

func TestFocusScopeDirtyQuietBuildFocusAndPortalWithin(t *testing.T) {
	ctxKey := NewEnvKey(false)
	quietFocus := NewState(false)
	var btnA, btnB, popItem, hostBox Ref
	var aFocused, aVisible, hostWithin, gotCtx bool

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Provide(c, ctxKey, true, func() {
			if quietFocus.Get(c) {
				btnA.Focus(FocusOpts{Quiet: true, PreventScroll: true})
			}
			Col(c).Ref(&hostBox).Fill().Body(func() {
				Scope(c, func(c *Ctx) {
					gotCtx = ctxKey.Get(c)
					aFocused = btnA.IsFocused(c)
					aVisible = btnA.IsFocusVisible(c)
					hostWithin = hostBox.FocusWithin(c)
					Box(c).Ref(&btnA).Size(Px(80), Px(30)).Focusable()
					Box(c).Ref(&btnB).Size(Px(80), Px(30)).Focusable().TextInput(TextInputOpts{NoInputMethod: true})
				})
			})
			Box(c).Absolute().Portal(PortalOpts{AnchorRef: &btnA}).Body(func() {
				Box(c).Ref(&popItem).Size(Px(80), Px(30)).Focusable()
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.dispatchEvent(input.SurfaceEvent{Kind: input.SurfaceFocus})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if !gotCtx {
		t.Fatal("expected Provide value to be readable in child Scope")
	}

	// Tab focuses btnA with visible ring and rebuilds focus-reading Scope automatically.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyTab})
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !aFocused || !aVisible {
		t.Fatalf("expected Tab focus to update Scope; focused=%v visible=%v", aFocused, aVisible)
	}

	// Focus inside Portal anchored to btnA counts as FocusWithin(hostBox).
	popItem.Focus()
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if !hostWithin {
		t.Fatal("expected FocusWithin to follow Portal AnchorRef back to hostBox")
	}

	// Build-time Focus(Quiet: true) focuses btnA with IsFocusVisible()==false in the same frame.
	quietFocus.Set(true)
	v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if !aFocused || aVisible {
		t.Fatalf("expected build-time Quiet focus to settle in-frame; focused=%v visible=%v", aFocused, aVisible)
	}

	// NoInputMethod with nil Client still routes printable keys to OutcomeTextInput.
	btnB.Focus()
	out := v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyA, Text: "a"})
	if out != input.OutcomeTextInput {
		t.Fatalf("expected NoInputMethod printable key to return OutcomeTextInput, got %v", out)
	}
}

func TestAccessPressEventKindFloatExprBoundsAndConcurrentResources(t *testing.T) {
	var btnRef Ref
	var capturedKind EventKind
	var resStore Resources
	scrollSt := &ScrollState{}
	clicked := false
	var exceedClamped, exceedRemap, exceedSubtlePop, exceedUpscale, exceedUnbounded, exceedBezierOvershoot, exceedCustomCurve bool

	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		resStore = c.Resources()
		raw := Spring(c, 0, SpringSpec{Stiffness: 300, Damping: 30, Mass: 1})
		clampedLerp := Lerp(c, 0.38, 1.0, raw.Clamp(c, 0, 1))
		prog := Spring(c, 1, SpringSpec{Stiffness: 380, Damping: 32, Mass: 1}, 0)
		remapped := prog.Remap(c, 0, 1, 0.9, 1.0)
		subtlePop := Lerp(c, 1.0, 1.08, prog)
		upscale := Lerp(c, 0.9, 2.0, prog)
		unboundedF := scrollSt.OffsetY(c)
		bezierOver := Transition(c, 1.45, TransitionSpec{Duration: 200 * time.Millisecond, Bezier: [4]float32{0.34, 1.56, 0.64, 1}}, 0)
		customCurve := Transition(c, 1, TransitionSpec{Duration: 200 * time.Millisecond, Curve: func(u float32) float32 { return u * 1.4 }}, 0.8)
		exceedClamped = c.v.scaleFloatExceedsUnit(clampedLerp)
		exceedRemap = c.v.scaleFloatExceedsUnit(remapped)
		exceedSubtlePop = c.v.scaleFloatExceedsUnit(subtlePop)
		exceedUpscale = c.v.scaleFloatExceedsUnit(upscale)
		exceedUnbounded = c.v.scaleFloatExceedsUnit(unboundedF)
		exceedBezierOvershoot = c.v.scaleFloatExceedsUnit(bezierOver)
		exceedCustomCurve = c.v.scaleFloatExceedsUnit(customCurve)

		Col(c).Fill().Scroll(ScrollOpts{State: scrollSt, Axes: ScrollVertical}).Input(Input{
			OnCapture: func(ev *InputEvent) {
				if ev != nil {
					capturedKind = ev.Kind
				}
			},
		}).Body(func() {
			Box(c).Ref(&btnRef).Size(Px(80), Px(30)).
				Access(Access{Role: pubinput.RoleButton, Label: "Act"}).
				OnClick(func(*InputEvent) { clicked = true })
			Box(c).Size(Px(80), Px(600))
		})
	}, RootOpts{})
	defer v.Detach()

	v.dispatchEvent(input.SurfaceEvent{Kind: input.AccessibilityOn})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if resStore == nil {
		t.Fatal("expected non-nil Ctx.Resources()")
	}
	if exceedClamped || exceedRemap || exceedSubtlePop || !exceedUpscale || !exceedUnbounded || !exceedBezierOvershoot || !exceedCustomCurve {
		t.Fatalf("unexpected scaleFloatExceedsUnit results: clamped=%v remap=%v subtlePop=%v upscale=%v unbounded=%v bezierOver=%v custom=%v",
			exceedClamped, exceedRemap, exceedSubtlePop, exceedUpscale, exceedUnbounded, exceedBezierOvershoot, exceedCustomCurve)
	}

	v.dispatchEvent(input.SurfaceEvent{
		Kind:   input.AccessAction,
		ID:     uint64(btnRef.nodeID()),
		Action: pubinput.AccessPress,
	})
	if !clicked || capturedKind != EventPointerUp {
		t.Fatalf("expected AccessPress to dispatch synthetic EventPointerUp click; clicked=%v kind=%v", clicked, capturedKind)
	}

	res := resStore
	pix := make([]byte, 4*4*4)
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 16 {
				h, err := res.UploadImageBytes(4, 4, pix, gpu.TexFormatRGBA8Premul)
				if err != nil {
					t.Errorf("UploadImageBytes failed: %v", err)
					return
				}
				_ = v.surf.ResolvedResources()
				res.DeleteImage(h)
				scrollSt.ScrollTo(0, float32(i*4))
			}
		}()
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	for ts := 32 * time.Millisecond; ; ts += 16 * time.Millisecond {
		select {
		case <-done:
			goto finished
		default:
			v.markScopeDirtyFlag(1)
			v.markBuildDirty()
			v.stepFrame(16*time.Millisecond, ts)
		}
	}
finished:
}

func TestBorderBindingOrderCompositionOpaqueFlagAndModalGlidedClick(t *testing.T) {
	bwState := NewState[float32](0)
	bopState := NewState[float32](0.5)
	opState := NewState[float32](0.5)
	glideY := NewState[float32](10)
	modalOpen := NewState(false)
	bgClicks := 0

	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		Box(c).Fill().Body(func() {
			// Bind().BorderWidth + BorderOpacity called BEFORE .Border(...), combined with Bind().Opacity on a leaf.
			h := Box(c).Size(Px(100), Px(60)).Bg(RGBA(0.2, 0.3, 0.4, 1))
			h.Bind().
				Opacity(Spring(c, opState.Get(c), SpringSpec{Instant: true})).
				BorderWidth(Spring(c, bwState.Get(c), SpringSpec{Instant: true})).
				BorderOpacity(Spring(c, bopState.Get(c), SpringSpec{Instant: true}))
			h.Border(Border{Color: RGBA(1, 0, 0, 1), Position: BorderOverlay})

			// Glided target button underneath an optional modal portal.
			Box(c).Absolute().Pos(10, glideY.Get(c)).Size(Px(80), Px(30)).
				OnClick(func(*InputEvent) { bgClicks++ })

			if modalOpen.Get(c) {
				Box(c).Absolute().Portal(PortalOpts{Modal: true}).Body(func() {
					Box(c).Absolute().Pos(0, 0).Size(Px(300), Px(200)).Opaque()
				})
			}
		})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	ws := v.surf.WorkScene()
	meta := v.surf.ActiveMeta()
	hasLayerOp, borderColorBinds := false, 0
	for _, cb := range meta.ChannelBinds {
		if cb.TargetKind == rt.TargetLayerOpacity {
			hasLayerOp = true
		}
		if cb.TargetKind == rt.TargetBorderColor {
			borderColorBinds++
		}
	}
	if !hasLayerOp || borderColorBinds != 1 {
		t.Fatalf("expected BindOpacity + BindBorderOpacity to compose via 1 TargetLayerOpacity and 1 TargetBorderColor; hasLayerOp=%v borderColorBinds=%d",
			hasLayerOp, borderColorBinds)
	}

	// Raising dynamic border width from 0 -> 3 must clear FlagOpaqueRect on the rect item.
	bwState.Set(0)
	opState.Set(1)
	bopState.Set(1)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	bwState.Set(3)
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	for i := range ws.Items {
		if ws.Items[i].Param[0] >= 2.9 {
			if _, fl := scene.UnpackXFFlags(ws.Items[i].XFFlags); fl&scene.FlagOpaqueRect != 0 {
				t.Fatal("expected FlagOpaqueRect cleared when TargetBorderWidth > 0")
			}
		}
	}

	// Press glided button at (20, 20), then open modal AND glide button away before stationary PointerUp:
	// modal must block stationaryOnGlidedDown click-through!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1})
	glideY.Set(120)
	modalOpen.Set(true)
	v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 20, Button: 0})
	if bgClicks != 0 {
		t.Fatalf("expected modal to block stationaryOnGlidedDown click, got bgClicks=%d", bgClicks)
	}
}

func TestEffectiveDirInheritanceMemoAndForN(t *testing.T) {
	outerDir := NewState(DirAuto)
	unrelated := NewState(0)
	items := []int{0, 1}
	var (
		memoBuilds int
		memoDir    Dir
		forBuilds  int
		forDir     Dir
		forNBuilds int
		forNDir    Dir
		nestedLTR  Dir
		nestedRTL  Dir
	)

	surf := rt.NewSurface(nil, 240, 160, 1)
	v := newView(surf, func(c *Ctx) {
		_ = unrelated.Get(c)
		Col(c).Fill().Dir(outerDir.Get(c)).Body(func() {
			Memo(c, struct{}{}, func(c *Ctx, _ struct{}) {
				memoBuilds++
				memoDir = c.EffectiveDir()
				Box(c).Dir(DirLTR).Body(func() { nestedLTR = c.EffectiveDir() })
				Box(c).Dir(DirRTL).Body(func() { nestedRTL = c.EffectiveDir() })
			})
			Col(c).W(Fill).H(Px(40)).Body(func() {
				For(c, items, func(idx int) int { return idx }, func(c *Ctx, idx int) {
					if idx == 0 {
						forBuilds++
						forDir = c.EffectiveDir()
					}
					Box(c).Size(Px(40), Px(20))
				})
			})
			Memo(c, struct{}{}, func(c *Ctx, _ struct{}) {
				Col(c).W(Fill).H(Px(40)).Body(func() {
					ForN(c, 2, func(c *Ctx, idx int) {
						if idx == 0 {
							forNBuilds++
							forNDir = c.EffectiveDir()
						}
						Box(c).Size(Px(40), Px(20))
					}, ForOpts{UniformExtent: 20})
				})
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if memoDir != DirLTR || forDir != DirLTR || forNDir != DirLTR || nestedLTR != DirLTR || nestedRTL != DirRTL {
		t.Fatalf("initial dirs mismatch: memo=%v for=%v forN=%v nestedLTR=%v nestedRTL=%v", memoDir, forDir, forNDir, nestedLTR, nestedRTL)
	}
	if memoBuilds != 1 || forBuilds != 1 || forNBuilds != 1 {
		t.Fatalf("expected 1 initial build, got memo=%d for=%d forN=%d", memoBuilds, forBuilds, forNBuilds)
	}

	// Unrelated root rebuild must keep Memo, comparable For, and Memo-wrapped ForN clean.
	unrelated.Set(1)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if memoBuilds != 1 || forBuilds != 1 || forNBuilds != 1 {
		t.Fatalf("unrelated root rebuild should keep Memo/For/Memo(ForN) clean, got memo=%d for=%d forN=%d", memoBuilds, forBuilds, forNBuilds)
	}

	// Unrelated OS Env change (EnvDark) must NOT wake EffectiveDir subscribers.
	surf.SetEnv(input.Env{Dark: true}, input.EnvDark)
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if memoBuilds != 1 || forBuilds != 1 || forNBuilds != 1 {
		t.Fatalf("EnvDark should not wake EffectiveDir subscribers, got memo=%d for=%d forN=%d", memoBuilds, forBuilds, forNBuilds)
	}

	// Ancestor Node.Dir change (DirAuto -> DirRTL) must invalidate Memo, For, and ForN.
	outerDir.Set(DirRTL)
	v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if memoDir != DirRTL || forDir != DirRTL || forNDir != DirRTL || memoBuilds != 2 || forBuilds != 2 || forNBuilds != 2 {
		t.Fatalf("after outerDir=DirRTL: memo=(%v,%d) for=(%v,%d) forN=(%v,%d)", memoDir, memoBuilds, forDir, forBuilds, forNDir, forNBuilds)
	}

	// Ancestor returns to DirAuto (resolves back to DirLTR from surface), then OS EnvRightToLeft flips to true.
	outerDir.Set(DirAuto)
	v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
	if memoDir != DirLTR || forDir != DirLTR || forNDir != DirLTR {
		t.Fatalf("after outerDir=DirAuto: memo=%v for=%v forN=%v, want DirLTR", memoDir, forDir, forNDir)
	}
	surf.SetEnv(input.Env{Dark: true, RightToLeft: true}, input.EnvRightToLeft)
	v.stepFrame(16*time.Millisecond, 96*time.Millisecond)
	if memoDir != DirRTL || forDir != DirRTL || forNDir != DirRTL {
		t.Fatalf("after EnvRightToLeft=true: memo=%v for=%v forN=%v, want DirRTL", memoDir, forDir, forNDir)
	}
}

func TestInertChildUnderExplicitZDoesNotInterceptPointerDown(t *testing.T) {
	editorDowns := 0
	backClicks := 0

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Box(c).Fill().Body(func() {
			// Earlier sibling: editor with an inert DrawOver child inside a ZOrder(1).PassThrough() wrapper.
			Box(c).Fill().Input(Input{
				OnPointerDown: func(ev *InputEvent) {
					editorDowns++
					ev.StopPropagation()
				},
			}).Body(func() {
				Box(c).Absolute().Fill().ZOrder(1).PassThrough().Body(func() {
					Box(c).Fill().DrawOver(func(*Canvas, geom.RectF) {})
				})
			})
			// Later sibling at ZOrder(0): header button overlapping the top-left of the editor.
			Box(c).Absolute().Pos(0, 0).Size(Px(400), Px(40)).DragWindow().Body(func() {
				Box(c).Pos(20, 4).Size(Px(32), Px(32)).PreserveFocus().OnClick(func(*InputEvent) {
					backClicks++
				})
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 36, Y: 20, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 36, Y: 20, Button: 0})

	if backClicks != 1 {
		t.Fatalf("expected header button click=1, got %d", backClicks)
	}
	if editorDowns != 0 {
		t.Fatalf("inert child under ZOrder(1) hijacked PointerDown into editor: editorDowns=%d", editorDowns)
	}
}

func TestPositiveZOrderSortsSiblingPaintOrder(t *testing.T) {
	var paintOrder []string
	v := newView(rt.NewSurface(nil, 200, 200, 1), func(c *Ctx) {
		Box(c).Fill().Body(func() {
			// Earlier sibling with higher positive ZOrder must paint LAST (on top).
			Box(c).Absolute().Fill().ZOrder(2).Draw(func(*Canvas, geom.RectF) {
				paintOrder = append(paintOrder, "z2-panel")
			})
			// Later sibling with lower positive ZOrder paints beneath z2-panel.
			Box(c).Absolute().Fill().ZOrder(1).Draw(func(*Canvas, geom.RectF) {
				paintOrder = append(paintOrder, "z1-guard")
			})
			// Default ZOrder(0) sibling built after both paints FIRST (beneath guard).
			Box(c).Absolute().Fill().Draw(func(*Canvas, geom.RectF) {
				paintOrder = append(paintOrder, "z0-status")
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	want := []string{"z0-status", "z1-guard", "z2-panel"}
	if len(paintOrder) != len(want) || paintOrder[0] != want[0] || paintOrder[1] != want[1] || paintOrder[2] != want[2] {
		t.Fatalf("positive ZOrder sibling paint order = %v, want %v", paintOrder, want)
	}
}

func TestScrollStopPropagationBlocksAncestorScrollFallback(t *testing.T) {
	var strip ScrollState
	childVertical := 0
	stripObserved := 0

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Box(c).Fill().Scroll(ScrollOpts{
			State: &strip,
			Axes:  ScrollHorizontal,
		}).Input(Input{
			OnScroll: func(*InputEvent) {
				stripObserved++
			},
		}).Body(func() {
			Box(c).Size(Px(400), Px(300)).Input(Input{
				OnScroll: func(ev *InputEvent) {
					if ev.DX*ev.DX <= ev.DY*ev.DY {
						childVertical++
						ev.StopPropagation()
					}
				},
			})
		})
	}, RootOpts{})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Vertical trackpad scroll with slight DX wobble: child consumes and stops propagation.
	// Ancestor horizontal scroll container must NOT receive DX overscroll.
	out := v.dispatchEvent(input.SurfaceEvent{
		Kind: input.PointerScroll, X: 200, Y: 150,
		DX: 4, DY: -20, Precise: true, ScrollPhase: input.ScrollPhaseChanged, Timestamp: 16 * time.Millisecond,
	})
	if out != input.OutcomeHandled {
		t.Fatalf("vertical scroll outcome = %v, want OutcomeHandled", out)
	}
	if childVertical != 1 || stripObserved != 0 {
		t.Fatalf("childVertical=%d stripObserved=%d, want 1/0", childVertical, stripObserved)
	}
	if sx, _ := strip.Offset(); sx != 0 {
		t.Fatalf("ancestor horizontal scroll leaked on child StopPropagation: offsetX=%v, want 0", sx)
	}

	// Deliberate horizontal scroll: child does NOT stop propagation, so ancestor observes and scrolls.
	out = v.dispatchEvent(input.SurfaceEvent{
		Kind: input.PointerScroll, X: 200, Y: 150,
		DX: 20, DY: -2, Precise: true, ScrollPhase: input.ScrollPhaseChanged, Timestamp: 32 * time.Millisecond,
	})
	if out != input.OutcomeHandled {
		t.Fatalf("horizontal scroll outcome = %v, want OutcomeHandled", out)
	}
	if stripObserved != 1 {
		t.Fatalf("expected ancestor observer to run on horizontal scroll, stripObserved=%d", stripObserved)
	}
	if sx, _ := strip.Offset(); sx == 0 {
		t.Fatalf("expected ancestor horizontal scroll to move/overscroll on horizontal swipe, got offsetX=0")
	}
}
