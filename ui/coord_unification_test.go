package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestRefBoundsAndContentBoundsScrolledAndTransformed(t *testing.T) {
	var scroll ScrollState
	var itemRef, xformRef Ref

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			Col(c).Size(Px(200), Px(100)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Px(120), Px(150))
				Box(c).Ref(&itemRef).Size(Px(100), Px(40)).PadTRBL(4, 6, 8, 12)
				Box(c).Size(Px(120), Px(200))
			})
			Box(c).Size(Px(200), Px(100)).Translate(30, 20).Body(func() {
				Box(c).Ref(&xformRef).Size(Px(80), Px(30)).PadAll(5)
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame 1: %v", err)
	}

	b0, ok := itemRef.Bounds()
	if !ok || b0.X != 0 || b0.Y != 150 || b0.W != 100 || b0.H != 40 {
		t.Fatalf("initial itemRef.Bounds() = (%+v, ok=%v), want (0,150,100,40)", b0, ok)
	}
	cb0, ok := itemRef.ContentBounds()
	if !ok || cb0.X != 12 || cb0.Y != 154 || cb0.W != 82 || cb0.H != 28 {
		t.Fatalf("initial itemRef.ContentBounds() = (%+v, ok=%v), want (12,154,82,28)", cb0, ok)
	}

	// Scroll via L1 only (no L2 rebuild): Bounds and ContentBounds must reflect scrolled surface DIPs.
	scroll.ScrollTo(0, 120)
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("stepFrame 2: %v", err)
	}

	b1, ok := itemRef.Bounds()
	if !ok || math.Abs(b1.X-0) > 0.5 || math.Abs(b1.Y-30) > 0.5 || b1.W != 100 || b1.H != 40 {
		t.Fatalf("scrolled itemRef.Bounds() = (%+v, ok=%v), want Y=30", b1, ok)
	}
	cb1, ok := itemRef.ContentBounds()
	if !ok || math.Abs(cb1.X-12) > 0.5 || math.Abs(cb1.Y-34) > 0.5 || cb1.W != 82 || cb1.H != 28 {
		t.Fatalf("scrolled itemRef.ContentBounds() = (%+v, ok=%v), want X=12 Y=34 W=82 H=28", cb1, ok)
	}

	// Transformed ancestor: Bounds and ContentBounds must reflect the transform in surface DIPs.
	xb, ok := xformRef.Bounds()
	if !ok || math.Abs(xb.X-30) > 0.5 || math.Abs(xb.Y-120) > 0.5 || xb.W != 80 || xb.H != 30 {
		t.Fatalf("transformed xformRef.Bounds() = (%+v, ok=%v), want (30,120,80,30)", xb, ok)
	}
	xcb, ok := xformRef.ContentBounds()
	if !ok || math.Abs(xcb.X-35) > 0.5 || math.Abs(xcb.Y-125) > 0.5 || xcb.W != 70 || xcb.H != 20 {
		t.Fatalf("transformed xformRef.ContentBounds() = (%+v, ok=%v), want (35,125,70,20)", xcb, ok)
	}
}

func TestOnLayoutHoverScrollPointerMoveAndOcclusion(t *testing.T) {
	var scroll ScrollState
	occlude := NewState(false)
	var events []bool

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(300), Px(200)).Body(func() {
			Col(c).Size(Px(200), Px(100)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Px(200), Px(120))
				Box(c).Size(Px(100), Px(40)).Input(Input{
					OnLayoutHover: func(entered bool, _ *InputEvent) {
						events = append(events, entered)
					},
				})
				Box(c).Size(Px(200), Px(200))
			})
			if occlude.Get(c) {
				Box(c).Absolute().Pos(0, 0).Size(Px(200), Px(100)).Opaque()
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Place pointer at (50, 40) inside scroll viewport; target is currently at Y=120..160 (clipped offscreen).
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 50, Y: 40})
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if len(events) != 0 {
		t.Fatalf("expected no layout hover before scrolling target under pointer, got %v", events)
	}

	// Scroll target to Y=20..60 via L1 scroll only: stationary pointer at (50, 40) must trigger OnLayoutHover(true).
	scroll.ScrollTo(0, 100)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if len(events) != 1 || !events[0] {
		t.Fatalf("expected [true] after L1 scroll brings target under pointer, got %v", events)
	}

	// Occlude target with an opaque sibling: must trigger OnLayoutHover(false).
	occlude.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if len(events) != 2 || events[1] {
		t.Fatalf("expected [true, false] when occluded by opaque sibling, got %v", events)
	}

	// Remove occluder: must trigger OnLayoutHover(true) again.
	occlude.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
	if len(events) != 3 || !events[2] {
		t.Fatalf("expected [true, false, true] after occluder removed, got %v", events)
	}

	// Move pointer away to (250, 150) — updatePointerHover must NOT corrupt layoutHoverChain,
	// so the next layout refresh cleanly delivers OnLayoutHover(false).
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 250, Y: 150})
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 96*time.Millisecond)
	if len(events) != 4 || events[3] {
		t.Fatalf("expected [true, false, true, false] after pointer moved away and layout refreshed, got %v", events)
	}

	// Move pointer back over target, trigger layout hover enter, then PointerLeave must fire exit.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 50, Y: 40})
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 112*time.Millisecond)
	if len(events) != 5 || !events[4] {
		t.Fatalf("expected layout hover enter before PointerLeave, got %v", events)
	}
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerLeave})
	if len(events) != 6 || events[5] {
		t.Fatalf("expected PointerLeave to fire OnLayoutHover(false), got %v", events)
	}
}

func TestPortalDirectChildOfScrollAndL1ScrollAnchorTracking(t *testing.T) {
	var scroll ScrollState
	var anchorRef, anchoredPortalRef, insetPortalRef, subAnchorRef, chainedPortalRef Ref

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Px(200), Px(100))
				Box(c).Ref(&anchorRef).Size(Px(80), Px(24))
				Box(c).Size(Px(200), Px(300))

				// Direct-child anchored Portal inside a .Scroll() node.
				Box(c).Ref(&anchoredPortalRef).Size(Px(100), Px(40)).Portal(PortalOpts{
					AnchorRef: &anchorRef,
					Anchor:    AnchorOpts{Side: AnchorBottom, Align: AnchorStart, Offset: 4, NoFlip: true, NoClamp: true},
				}).Body(func() {
					Box(c).Ref(&subAnchorRef).Size(Px(100), Px(20))
				})

				// Direct-child inset Portal inside a .Scroll() node.
				Box(c).Ref(&insetPortalRef).InsetTop(10).InsetLeft(15).Size(Px(50), Px(30)).Portal(PortalOpts{})

				// Chained Portal anchored to a node inside anchoredPortalRef.
				Box(c).Ref(&chainedPortalRef).Size(Px(70), Px(25)).Portal(PortalOpts{
					AnchorRef: &subAnchorRef,
					Anchor:    AnchorOpts{Side: AnchorRight, Align: AnchorStart, Offset: 6, NoFlip: true, NoClamp: true},
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Initial: anchor is at Y=100..124, so anchoredPortal is at Y=128, chainedPortal at X=106 Y=128, insetPortal at (15, 10).
	pb0, ok := anchoredPortalRef.Bounds()
	if !ok || math.Abs(pb0.X-0) > 0.5 || math.Abs(pb0.Y-128) > 0.5 {
		t.Fatalf("initial anchoredPortalRef.Bounds() = (%+v, ok=%v), want (0,128)", pb0, ok)
	}
	ib0, ok := insetPortalRef.Bounds()
	if !ok || math.Abs(ib0.X-15) > 0.5 || math.Abs(ib0.Y-10) > 0.5 {
		t.Fatalf("initial insetPortalRef.Bounds() = (%+v, ok=%v), want (15,10)", ib0, ok)
	}
	cb0, ok := chainedPortalRef.Bounds()
	if !ok || math.Abs(cb0.X-106) > 0.5 || math.Abs(cb0.Y-128) > 0.5 {
		t.Fatalf("initial chainedPortalRef.Bounds() = (%+v, ok=%v), want (106,128)", cb0, ok)
	}

	// L1-only scroll by 60 DIPs (NO L2 state dirty):
	// anchor moves to Y=40..64 -> anchoredPortal MUST track to Y=68 (not frozen at 128, not drifted by -parentScroll to 8!).
	// chainedPortal MUST track to (106, 68) in the same frame!
	scroll.ScrollTo(0, 60)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	pb1, ok := anchoredPortalRef.Bounds()
	if !ok || math.Abs(pb1.X-0) > 0.5 || math.Abs(pb1.Y-68) > 0.5 {
		t.Fatalf("after L1 scroll anchoredPortalRef.Bounds() = (%+v, ok=%v), want (0,68)", pb1, ok)
	}
	cb1, ok := chainedPortalRef.Bounds()
	if !ok || math.Abs(cb1.X-106) > 0.5 || math.Abs(cb1.Y-68) > 0.5 {
		t.Fatalf("after L1 scroll chainedPortalRef.Bounds() = (%+v, ok=%v), want (106,68)", cb1, ok)
	}

	// Also verify after a full L2 layout pass while scrolled: direct-child portals inside .Scroll() stay exact (no -parentScroll drift).
	v.markLayoutDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)

	pb2, _ := anchoredPortalRef.Bounds()
	if math.Abs(pb2.X-0) > 0.5 || math.Abs(pb2.Y-68) > 0.5 {
		t.Fatalf("after L2 relayout while scrolled anchoredPortalRef.Bounds() = %+v, want (0,68)", pb2)
	}
	ib2, _ := insetPortalRef.Bounds()
	if math.Abs(ib2.X-15) > 0.5 || math.Abs(ib2.Y-10) > 0.5 {
		t.Fatalf("after L2 relayout while scrolled insetPortalRef.Bounds() = %+v, want (15,10)", ib2)
	}
	cb2, _ := chainedPortalRef.Bounds()
	if math.Abs(cb2.X-106) > 0.5 || math.Abs(cb2.Y-68) > 0.5 {
		t.Fatalf("after L2 relayout while scrolled chainedPortalRef.Bounds() = %+v, want (106,68)", cb2)
	}
}

func TestOnLayoutVisibleTracksL1ScrollAndScopeLocalRelayout(t *testing.T) {
	// Case 1: Pure L1 scroll (no OnOffset rebuild) must still deliver updated visible rects to OnLayout.
	t.Run("pure_L1_scroll", func(t *testing.T) {
		var scroll ScrollState
		var visEvents []geom.RectF

		surf := rt.NewSurface(nil, 400, 300, 1)
		v := newView(surf, func(c *Ctx) {
			Box(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
				Col(c).W(Pct(1)).Body(func() {
					Box(c).Size(Px(200), Px(300))
					Box(c).Size(Px(200), Px(200)).OnLayout(func(_, vis geom.RectF) {
						visEvents = append(visEvents, vis)
					})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		if len(visEvents) != 1 || visEvents[0].H != 0 {
			t.Fatalf("initial OnLayout visible = %+v, want 1 empty rect", visEvents)
		}

		// Scroll 250 DIPs down via L1 wheel so the second box (Y=300..500) enters viewport (0..200).
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DY: 250, Precise: true, ScrollPhase: input.ScrollPhaseChanged, Timestamp: 20 * time.Millisecond})
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		if len(visEvents) < 2 || visEvents[len(visEvents)-1].H <= 0 {
			t.Fatalf("after L1 scroll into view, visEvents = %+v, want non-empty visible rect", visEvents)
		}
		if got := visEvents[len(visEvents)-1]; got.Y != 0 || math.Abs(got.H-150) > 1 {
			t.Fatalf("after L1 scroll by 250, visible = %+v, want Y=0 H=150", got)
		}

		// Scroll back to top: second box leaves viewport and OnLayout must report empty visible rect.
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DY: -250, Precise: true, ScrollPhase: input.ScrollPhaseChanged, Timestamp: 40 * time.Millisecond})
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		if got := visEvents[len(visEvents)-1]; got.W != 0 || got.H != 0 {
			t.Fatalf("after scrolling back to top, visible = %+v, want empty rect", got)
		}
	})

	// Case 2: Scope-local rebuild driven by ScrollOpts.OnOffset (zero layout-dirty fast path
	// in tryScopeLocalRelayout) must compute live visible rects for OnLayout before Draw runs.
	t.Run("scope_local_relayout_on_offset", func(t *testing.T) {
		var scroll ScrollState
		scrollRev := NewState(uint64(0))
		page2Visible := true
		page2DrawnVisible := false

		surf := rt.NewSurface(nil, 400, 300, 1)
		v := newView(surf, func(c *Ctx) {
			Box(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{
				State: &scroll,
				Axes:  ScrollVertical,
				OnOffset: func(_, _ float32) {
					scrollRev.Touch()
				},
			}).Body(func() {
				Scope(c, func(c *Ctx) {
					_ = scrollRev.Get(c)
					Col(c).W(Pct(1)).Body(func() {
						Box(c).Size(Px(200), Px(300))
						Box(c).Size(Px(200), Px(200)).
							OnLayout(func(_, vis geom.RectF) {
								page2Visible = vis.W > 0 && vis.H > 0
							}).
							Draw(func(_ *Canvas, _ geom.RectF) {
								if page2Visible {
									page2DrawnVisible = true
								}
							})
					})
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()

		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		if page2Visible || page2DrawnVisible {
			t.Fatalf("before scroll: page2Visible=%v page2DrawnVisible=%v, want both false", page2Visible, page2DrawnVisible)
		}

		// Wheel scroll 250 DIPs (< overscan threshold), then step frames so OnOffset rebuilds the inner Scope.
		v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 100, Y: 100, DY: 250, Precise: true, ScrollPhase: input.ScrollPhaseChanged, Timestamp: 20 * time.Millisecond})
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)

		if !page2Visible || !page2DrawnVisible {
			t.Fatalf("after scroll into view: page2Visible=%v page2DrawnVisible=%v, want both true", page2Visible, page2DrawnVisible)
		}
	})
}
