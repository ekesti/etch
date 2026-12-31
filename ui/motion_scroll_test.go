package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestAnimateFloatBouncyDrivesScopeThroughTargetCrossing(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var samples []float32
	v := newView(surf, func(c *Ctx) {
		val := Spring(c, 100, SpringBouncy().ForDIP(), 0).Observe(c)
		samples = append(samples, val)
		Box(c).Size(Px(100), Px(40))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	var maxSeen float32
	for range 120 {
		now += 8333 * time.Microsecond
		if _, err := v.stepFrame(8333*time.Microsecond, now); err != nil {
			t.Fatalf("StepFrame: %v", err)
		}
		if len(samples) > 0 && samples[len(samples)-1] > maxSeen {
			maxSeen = samples[len(samples)-1]
		}
	}
	if maxSeen <= 105 {
		t.Fatalf("expected SpringBouncy Observe to overshoot > 105 without freezing at target crossing, maxSeen=%v", maxSeen)
	}
	if last := samples[len(samples)-1]; last != 100 {
		t.Fatalf("expected final settled value 100, got %v", last)
	}
}

func TestInteractiveAsymmetricHoverAndPressedSuppression(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 200, 1)
	pressed := NewState(false)
	baseCol := RGBA(0.1, 0.1, 0.1, 1)
	hoverCol := RGBA(0.9, 0.9, 0.9, 1)
	pressCol := RGBA(0.2, 0.3, 0.8, 1)

	v := newView(surf, func(c *Ctx) {
		isPressed := pressed.Get(c)
		bg := baseCol
		if isPressed {
			bg = pressCol
		}
		Box(c).Size(Px(120), Px(40)).Bg(bg).Interactive(Interactive{
			Hover:  Visual{}.Bg(hoverCol).HoverOut(SpringSpec{Stiffness: 120, Damping: 22, Mass: 1}).SuppressHover(isPressed),
			Spring: SpringSpec{Stiffness: 900, Damping: 60, Mass: 1},
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)

	// Hover the box.
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 20, Y: 20}, 8*time.Millisecond)
	now = 8 * time.Millisecond
	for range 30 {
		now += 8 * time.Millisecond
		_, _ = v.stepFrame(8*time.Millisecond, now)
	}
	ws := surf.WorkScene()
	if len(ws.Items) == 0 || ws.Items[0].Color0[0] < 0.8 {
		t.Fatalf("expected hovered item color near hoverCol, got %+v", ws.Items)
	}

	// Press while hovered: pressed fill must NOT be clobbered by hover lease.
	pressed.Set(true)
	now += 8 * time.Millisecond
	_, _ = v.stepFrame(8*time.Millisecond, now)
	if ws.Items[0].Color0 != pressCol.Premul() {
		t.Fatalf("expected pressed fill %v while hovered, got %v", pressCol.Premul(), ws.Items[0].Color0)
	}

	// Release while still hovered: hover fill resumes immediately.
	pressed.Set(false)
	now += 8 * time.Millisecond
	_, _ = v.stepFrame(8*time.Millisecond, now)
	if ws.Items[0].Color0[0] < 0.8 {
		t.Fatalf("expected hover fill resumed after release, got %v", ws.Items[0].Color0)
	}
}

func TestScrollOptsSpringAndAnimatedScrollIntoView(t *testing.T) {
	surf := rt.NewSurface(nil, 200, 100, 1)
	sc := &ScrollState{}
	targetRef := &Ref{}

	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(200), Px(100)).Scroll(ScrollOpts{
			State:  sc,
			Axes:   ScrollVertical,
			Spring: SpringSpec{Stiffness: 260, Damping: 32, Mass: 1},
		}).Body(func() {
			Box(c).Size(Px(200), Px(400))
			Box(c).Size(Px(200), Px(40)).Ref(targetRef)
			Box(c).Size(Px(200), Px(200))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)

	// Animated ScrollIntoView glides smoothly rather than snapping on frame 0.
	targetRef.ScrollIntoView(ScrollIntoOpts{Margin: EdgeAll(4), Animate: true})
	_, y0 := sc.Offset()
	if y0 != 0 {
		t.Fatalf("expected animated ScrollIntoView to start gliding from 0, got %v", y0)
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	_, yMid := sc.Offset()
	if yMid <= 0 || yMid >= 340 {
		t.Fatalf("expected mid-flight animated ScrollIntoView offset in (0, 340), got %v", yMid)
	}
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	_, yEnd := sc.Offset()
	if yEnd < 340 || yEnd > 348 {
		t.Fatalf("expected settled ScrollIntoView near 344, got %v", yEnd)
	}

	// Default (Animate: false) still snaps immediately.
	sc.ScrollTo(0, 0)
	targetRef.ScrollIntoView(ScrollIntoOpts{Margin: EdgeAll(4)})
	_, ySnap := sc.Offset()
	if ySnap < 340 || ySnap > 348 {
		t.Fatalf("expected instant ScrollIntoView near 344, got %v", ySnap)
	}
}

func TestAnimatePositionSizeAndClip(t *testing.T) {
	wSt := NewState[float32](120)
	builds := 0
	surf := rt.NewSurface(nil, 400, 120, 1)
	v := newView(surf, func(c *Ctx) {
		builds++
		w := wSt.Get(c)
		Row(c).Size(Px(400), Px(120)).Align(AlignCenter, AlignCenter).Body(func() {
			Key(c, "pill", func() {
				Box(c).
					Size(Px(w), Px(36)).
					Bg(Hex(0x222222)).
					Border(Border{Width: 1, Color: Hex(0x555555)}).
					Radius(10).
					Clip(ClipRounded).
					Animate(Anim{
						Props:  AnimPos | AnimSize,
						Spring: SpringSpec{Stiffness: 240, Damping: 26, Mass: 1},
					})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if builds != 1 {
		t.Fatalf("expected 1 initial build, got %d", builds)
	}

	// Grow pill from 120 -> 240: frame 0 after commit must start near 120 (zero flash) and glide to 240 with 0 L2 rebuilds.
	wSt.Set(240)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	buildsAfterCommit := builds

	findPillWidths := func() (itemW, clipW float32) {
		ws := surf.WorkScene()
		for i := range ws.Items {
			if ws.Items[i].Geom[3] >= 35 && ws.Items[i].Geom[3] <= 37 {
				itemW = ws.Items[i].Geom[2]
				break
			}
		}
		if len(ws.Clips) > 0 {
			clipW = ws.Clips[len(ws.Clips)-1].Rect[2]
		}
		return itemW, clipW
	}

	w0, c0 := findPillWidths()
	if w0 > 180 || c0 > 180 {
		t.Fatalf("expected FLIP size start without snap to 240, got itemW=%v clipW=%v", w0, c0)
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	wMid, cMid := findPillWidths()
	if wMid <= w0 || wMid >= 239 || cMid <= c0 || cMid >= 237 {
		t.Fatalf("expected mid-flight size+clip glide in (%v, 240), got itemW=%v clipW=%v", w0, wMid, cMid)
	}
	for range 120 {
		now += 8333 * time.Microsecond
		_, _ = v.stepFrame(8333*time.Microsecond, now)
	}
	wEnd, cEnd := findPillWidths()
	if wEnd < 239.5 || wEnd > 240.5 || cEnd < 237.5 || cEnd > 238.5 {
		t.Fatalf("expected settled itemW=240 clipW=238, got itemW=%v clipW=%v", wEnd, cEnd)
	}
	if builds != buildsAfterCommit {
		t.Fatalf("expected 0 L2 rebuilds during L1 LayoutTransition flight, got %d -> %d", buildsAfterCommit, builds)
	}
}

func TestAnimateIdleWakeZeroDtRequestsFollowUpFrame(t *testing.T) {
	posX := NewState(float32(40))
	surf := rt.NewSurface(nil, 400, 120, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(120)).Body(func() {
			Key(c, "pill", func() {
				Box(c).Absolute().Pos(posX.Get(c), 20).Size(Px(80), Px(32)).Bg(Hex(0x333333)).
					Animate(Anim{Props: AnimPos, Spring: SpringSpec{Stiffness: 240, Damping: 26, Mass: 1}})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(0, 0)
	var reqCount int
	surf.SetWakeFunc(func() { reqCount++ })

	posX.Set(200)
	reqCount = 0
	// Idle wake delivers dt=0 on the commit frame; active FLIP MUST still schedule a paced follow-up frame.
	_, _ = v.stepFrame(0, 100*time.Millisecond)
	if reqCount == 0 {
		t.Fatalf("expected active FLIP on dt=0 idle wake to request a follow-up frame, got reqCount=0")
	}
}

func TestScaleDefaultsToCenterOrigin(t *testing.T) {
	dynScale := NewState(float32(0.5))
	v := newHeadlessView(nil, 400, 200, 1, func(c *Ctx) {
		Box(c).Size(Px(400), Px(200)).Body(func() {
			Box(c).Absolute().Pos(200, 100).Size(Px(40), Px(20)).Scale(0.5).Bg(Hex(0x112233))
			Box(c).Absolute().Pos(300, 100).Size(Px(40), Px(20)).Bg(Hex(0x223344)).Bind().Scale(Spring(c, dynScale.Get(c), SpringSpec{Instant: true}))
			Box(c).Absolute().Pos(100, 100).Size(Px(40), Px(20)).TransformOrigin(0, 0).Scale(0.5).Bg(Hex(0x334455))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	ws := v.surf.WorkScene()
	var got [][2]float32
	for _, it := range ws.Items {
		xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
		if xfIdx == 0 || int(xfIdx) >= len(ws.Transforms) {
			continue
		}
		m := ws.Transforms[xfIdx]
		// Project box center (cx, cy) through transform (row0/row1 in DIPs).
		cx := it.Geom[0] + it.Geom[2]*0.5
		cy := it.Geom[1] + it.Geom[3]*0.5
		px, py, _, ok := scene.ProjectPointH(m, cx, cy)
		if !ok {
			t.Fatalf("failed to project point (%v, %v)", cx, cy)
		}
		got = append(got, [2]float32{px, py})
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 scaled items, got %d", len(got))
	}
	// Static Scale(0.5) at (200,100,40,20): center must remain (220, 110).
	if got[0][0] < 219.5 || got[0][0] > 220.5 || got[0][1] < 109.5 || got[0][1] > 110.5 {
		t.Fatalf("static Scale(0.5) center shifted: got %v, want (220, 110)", got[0])
	}
	// BindScale(0.5) at (300,100,40,20): center must remain (320, 110).
	if got[1][0] < 319.5 || got[1][0] > 320.5 || got[1][1] < 109.5 || got[1][1] > 110.5 {
		t.Fatalf("BindScale(0.5) center shifted: got %v, want (320, 110)", got[1])
	}
	// Explicit TransformOrigin(0,0).Scale(0.5) at (100,100,40,20): center moves to (110, 105).
	if got[2][0] < 109.5 || got[2][0] > 110.5 || got[2][1] < 104.5 || got[2][1] > 105.5 {
		t.Fatalf("TransformOrigin(0,0).Scale(0.5) center: got %v, want (110, 105)", got[2])
	}
}

func TestScrollOptsWheelOverscrollZeroRebuildsAndAllocs(t *testing.T) {
	const dt16 = 16 * time.Millisecond

	// 1. Default WheelOverscroll:false still clamps discrete mouse wheel at 0.
	{
		surf := rt.NewSurface(nil, 400, 300, 1)
		sc := &ScrollState{}
		v := newView(surf, func(c *Ctx) {
			Col(c).Size(Px(400), Px(300)).Scroll(ScrollOpts{State: sc, Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Px(400), Px(1000)).Bg(Hex(0x222222))
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		now := time.Duration(0)
		_, _ = v.stepFrame(0, now)
		now += dt16
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DY: -99, Precise: false}, now)
		for range 10 {
			now += dt16
			_, _ = v.stepFrame(dt16, now)
			if _, y := sc.Offset(); y < 0 {
				t.Fatalf("expected default WheelOverscroll:false to clamp at 0, got y=%v", y)
			}
		}
	}

	// 2. Opt-in WheelOverscroll:true bounces crisply on discrete wheel with 0 L2 rebuilds & 0 steady-state allocs.
	surf := rt.NewSurface(nil, 400, 600, 1)
	sc := &ScrollState{}
	builds := 0
	v := newView(surf, func(c *Ctx) {
		builds++
		Col(c).Size(Px(400), Px(600)).Scroll(ScrollOpts{
			State:           sc,
			Axes:            ScrollVertical,
			WheelOverscroll: true,
		}).Body(func() {
			Box(c).Size(Px(400), Px(1400)).Bg(Hex(0x222222))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)
	if builds != 1 {
		t.Fatalf("expected 1 initial build, got %d", builds)
	}

	now += dt16
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DY: -99, Precise: false}, now)
	var minY float32
	peakFrame := 0
	settledFrame := -1
	for f := 1; f <= 45; f++ {
		now += dt16
		if _, err := v.stepFrame(dt16, now); err != nil {
			t.Fatalf("stepFrame: %v", err)
		}
		_, y := sc.Offset()
		if y > 0.01 {
			t.Fatalf("frame %d crossed past 0 on return: y=%v", f, y)
		}
		if y < minY {
			minY = y
			peakFrame = f
		}
		if minY < -1 && y == 0 && settledFrame < 0 {
			settledFrame = f
			break
		}
	}
	if minY > -10 {
		t.Fatalf("expected WheelOverscroll dip <= -10 DIPs, got minY=%v", minY)
	}
	if peakFrame > 7 {
		t.Fatalf("expected quick peak <= 7 frames (112ms), got frame %d", peakFrame)
	}
	if settledFrame < 0 || settledFrame > 32 {
		t.Fatalf("expected settle <= 32 frames (512ms), got frame %d (minY=%v)", settledFrame, minY)
	}
	if builds != 1 {
		t.Fatalf("expected 0 L2 rebuilds during L1 WheelOverscroll bounce, got %d builds", builds)
	}

	// Steady-state L1 WheelOverscroll bounce allocates 0 bytes on the heap.
	allocs := testing.AllocsPerRun(10, func() {
		now += dt16
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DY: -99, Precise: false}, now)
		for range 32 {
			now += dt16
			_, _ = v.stepFrame(dt16, now)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 steady-state allocs during L1 WheelOverscroll bounce, got %v", allocs)
	}
	if builds != 1 {
		t.Fatalf("expected 0 L2 rebuilds across steady-state alloc test, got %d builds", builds)
	}
}

func TestScrollRebuildPreservesActivePreciseOverscrollHold(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	surf := rt.NewSurface(nil, 400, 300, 1)
	sc := &ScrollState{}
	tick := NewState(0)
	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		Row(c).Size(Px(400), Px(300)).Scroll(ScrollOpts{
			State:           sc,
			Axes:            ScrollHorizontal,
			WheelOverscroll: true,
		}).Body(func() {
			Box(c).Size(Px(1000), Px(300)).Bg(Hex(0x222222))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	now := time.Duration(0)
	_, _ = v.stepFrame(0, now)

	// Precise overscroll hold at left edge.
	now += dt16
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DX: -80, Precise: true, ScrollPhase: input.ScrollPhaseChanged}, now)
	pulledX, _ := sc.Offset()
	if pulledX >= -10 {
		t.Fatalf("expected held horizontal overscroll < -10, got %v", pulledX)
	}

	// Trigger an L2 rebuild while the precise gesture is still held.
	tick.Set(1)
	now += dt16
	if _, err := v.stepFrame(dt16, now); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	afterRebuildX, _ := sc.Offset()
	if afterRebuildX != pulledX {
		t.Fatalf("L2 rebuild during precise overscroll hold snapped offset from %v to %v", pulledX, afterRebuildX)
	}

	// End gesture: bounces smoothly back to 0.
	now += dt16
	surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, Precise: true, ScrollPhase: input.ScrollPhaseEnded}, now)
	for range 60 {
		now += dt16
		_, _ = v.stepFrame(dt16, now)
	}
	finalX, _ := sc.Offset()
	if finalX != 0 {
		t.Fatalf("expected settled at 0 after ScrollPhaseEnded, got %v", finalX)
	}
}

func TestBindWidthAndObserveCanvasStayInSameFrameSync(t *testing.T) {
	for _, sameScope := range []bool{false, true} {
		name := "sibling-scope"
		if sameScope {
			name = "same-scope"
		}
		t.Run(name, func(t *testing.T) {
			const W, H = 200, 60
			sr := software.NewRenderer(W, H, 1)
			defer sr.Destroy()

			target := NewState(float32(20))
			var boundRef Ref
			var lastObserved float32

			v := newHeadlessView(sr, W, H, 1, func(c *Ctx) {
				sp := Spring(c, target.Get(c), SpringSnappy().ForDIP())
				Col(c).Size(Px(W), Px(H)).Bg(Hex(0x000000)).Body(func() {
					Box(c).Ref(&boundRef).Size(Px(20), Px(20)).Bg(RGBA(1, 0, 0, 1)).Bind().Width(sp)
					drawCanvas := func(c *Ctx) {
						w := sp.Observe(c)
						lastObserved = w
						Box(c).Size(Px(W), Px(20)).Draw(func(cv *Canvas, rect geom.RectF) {
							cv.FillRect(geom.RectF{X: 0, Y: 0, W: float64(w), H: rect.H}, RGBA(0, 0, 1, 1))
						})
					}
					if sameScope {
						drawCanvas(c)
					} else {
						Scope(c, drawCanvas)
					}
				})
			}, RootOpts{DisableTasks: true})
			defer v.Detach()

			const dt = 16 * time.Millisecond
			now := dt
			if _, err := v.stepFrame(dt, now); err != nil {
				t.Fatalf("init stepFrame: %v", err)
			}

			// Helper: count lit red pixels in row y=10 (Bind().Width box) and blue pixels in row y=30 (Canvas Observe).
			measureBars := func() (redW, blueW int) {
				rgba := sr.Pixels()
				for x := range W {
					oR := (10*W + x) * 4
					if rgba[oR] > 200 && rgba[oR+2] < 50 {
						redW = x + 1
					}
					oB := (30*W + x) * 4
					if rgba[oB+2] > 200 && rgba[oB] < 50 {
						blueW = x + 1
					}
				}
				return redW, blueW
			}

			target.Set(140)
			var sawMidAnimation bool
			for frame := range 45 {
				now += dt
				if _, err := v.stepFrame(dt, now); err != nil {
					t.Fatalf("frame %d stepFrame: %v", frame, err)
				}
				id := boundRef.nodeID()
				boundRect, ok := v.surf.ResolveNodeBoundsSync(uint64(id), v.hdr(id).Gen)
				if !ok {
					t.Fatalf("frame %d: ResolveNodeBoundsSync unavailable", frame)
				}
				boundW := boundRect.W
				if math.Abs(boundW-float64(lastObserved)) > 1e-3 {
					t.Fatalf("frame %d: Bind().Width=%v != Observe=%v (1-frame phase skew)", frame, boundW, lastObserved)
				}
				redW, blueW := measureBars()
				if redW != blueW {
					t.Fatalf("frame %d: rendered pixel width mismatch Bind().Width=%dpx vs Canvas(Observe)=%dpx (val=%.2f)", frame, redW, blueW, lastObserved)
				}
				if lastObserved > 25 && lastObserved < 135 {
					sawMidAnimation = true
				}
			}
			if !sawMidAnimation {
				t.Fatalf("test never observed mid-animation frames; lastObserved=%v", lastObserved)
			}
			if math.Abs(float64(lastObserved-140)) > 0.5 {
				t.Fatalf("expected settled at 140, got %v", lastObserved)
			}
		})
	}
}
