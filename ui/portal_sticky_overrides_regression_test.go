package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
	sysinput "ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/transfer"
)

func almostEq32(a, b, tol float32) bool {
	return float32(math.Abs(float64(a-b))) <= tol
}

// UIEMIT-07: Static Fg/Bg/Border/Opacity/Radius/Translate/Scale/Rotate overrides clear prior L1 channel binds cleanly.
func TestStaticOverridesClearPriorChannelBinds(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var bgNode, fgNode, brdNode, keepBrdNode, xfNode NodeID

	v := newView(surf, func(c *Ctx) {
		ch := Spring(c, 0.5, SpringSpec{Instant: true})
		dynCol := Mix(c, RGBA(1, 0, 0, 1), RGBA(0, 0, 1, 1), ch)

		Col(c).Size(Px(400), Px(300)).Body(func() {
			bgNode = Box(c).Size(Px(40), Px(40)).Bg(dynCol).Bg(RGBA(0, 1, 0, 1)).id
			fgNode = Text(c, "hello").Fg(dynCol).Fg(RGBA(0, 0, 1, 1)).id
			brdNode = Box(c).Size(Px(40), Px(40)).
				Border(Border{Width: 2, Color: dynCol}).
				Border(Border{Width: 2, Color: RGBA(1, 0, 0, 1)}).id
			keepBrdNode = Box(c).Size(Px(40), Px(40)).
				Border(Border{Width: 2, Color: dynCol}).
				Bg(RGBA(1, 1, 1, 1)).id
			xfNode = Box(c).Size(Px(40), Px(40)).Bg(RGBA(1, 1, 1, 1)).
				Bind().Opacity(ch).Radius(ch).TranslateX(ch).TranslateY(ch).Scale(ch).Rotate(ch).Node().
				Opacity(0.75).Radius(6).Translate(10, 20).Scale(1.5).Rotate(0.25).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if v.hdr(bgNode).SparseMask&sparseColorBind != 0 {
		t.Fatalf("static Bg override left sparseColorBind set on node %d", bgNode)
	}
	if v.hdr(fgNode).SparseMask&sparseColorBind != 0 {
		t.Fatalf("static Fg override left sparseColorBind set on node %d", fgNode)
	}
	if v.hdr(brdNode).SparseMask&sparseColorBind != 0 {
		t.Fatalf("static Border override left sparseColorBind set on node %d", brdNode)
	}
	if v.hdr(keepBrdNode).SparseMask&sparseColorBind == 0 {
		t.Fatalf("static Bg cleared sparseColorBind needed by dynamic Border on node %d", keepBrdNode)
	}
	tr := v.transforms[xfNode]
	if tr == nil {
		t.Fatal("expected transform state on xfNode")
	}
	if tr.chOpacity.handle != 0 || tr.chRadius.handle != 0 || tr.chX.handle != 0 || tr.chY.handle != 0 || tr.chSX.handle != 0 || tr.chSY.handle != 0 || tr.chRot.handle != 0 {
		t.Fatalf("static transform/opacity/radius overrides failed to clear channels: %+v", *tr)
	}
	for _, cb := range surf.ActiveMeta().ChannelBinds {
		if cb.NodeID == uint64(bgNode) || cb.NodeID == uint64(fgNode) || cb.NodeID == uint64(brdNode) || cb.NodeID == uint64(xfNode) {
			t.Fatalf("unexpected residual L1 ChannelBind on statically overridden node %d: %+v", cb.NodeID, cb)
		}
	}
}

// UIEMIT-08: Multi-side borders bind all sides (not just slot 0), live BorderOpacity, non-protruding BorderOutside, non-overlapping corners.
func TestMultiSideBorderBindsAllSidesAndOutsideStripGeometry(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var bopCh rt.ChannelID
	var multiOpID, multiHoverID, outsideID, insetCornerID NodeID

	v := newView(surf, func(c *Ctx) {
		ch := Spring(c, 1.0, SpringSpec{Instant: true})
		bopCh = ch.ch
		Col(c).Size(Px(400), Px(300)).Body(func() {
			multiOpID = Box(c).Size(Px(100), Px(50)).
				Border(Border{Sides: [4]float32{2, 4, 2, 4}, Color: RGBA(1, 0, 0, 1)}).
				Bind().BorderOpacity(ch).Node().id

			multiHoverID = Box(c).Size(Px(100), Px(50)).
				Border(Border{Sides: [4]float32{2, 4, 2, 4}, Color: RGBA(1, 0, 0, 1)}).
				Interactive(Interactive{
					Hover:  Visual{}.Border(Border{Sides: [4]float32{2, 4, 2, 4}, Color: RGBA(0, 1, 0, 1)}),
					Spring: SpringSpec{Instant: true},
				}).id

			outsideID = Box(c).Pos(20, 30).Absolute().Size(Px(100), Px(40)).
				Border(Border{Sides: [4]float32{0, 0, 4, 0}, Position: BorderOutside, Color: RGBA(0, 0, 1, 1)}).id

			insetCornerID = Box(c).Pos(20, 100).Absolute().Size(Px(100), Px(60)).
				Border(Border{Sides: [4]float32{4, 2, 4, 2}, Position: BorderInside, Color: RGBA(1, 0, 0, 0.5)}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Drive BorderOpacity live on L1 to 0.5 and re-emit to verify initial color reads live L1 value.
	surf.SetChannel(bopCh, 0.5)
	v.markNodeDirty(multiOpID, nodeDirtySubtreeEmit)
	v.orderEmitDirty = true
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	meta := surf.ActiveMeta()
	ws := surf.WorkScene()
	var opBindCount, hoverBindCount int
	var opFirstSlot uint32
	for _, cb := range meta.ChannelBinds {
		if cb.NodeID == uint64(multiOpID) && cb.Channel == bopCh {
			if opBindCount == 0 {
				opFirstSlot = cb.ItemSlot
			}
			opBindCount++
		}
		if cb.NodeID == uint64(multiHoverID) && cb.EventMask == rt.EventHover {
			hoverBindCount++
		}
	}
	if opBindCount != 4 {
		t.Fatalf("multi-side BorderOpacity bound %d slots, want 4", opBindCount)
	}
	if hoverBindCount != 4 {
		t.Fatalf("multi-side Interactive hover Border bound %d slots, want 4", hoverBindCount)
	}
	if int(opFirstSlot) < len(ws.Items) {
		it := ws.Items[opFirstSlot]
		if !almostEq32(it.Color0[0], 0.5, 0.02) || !almostEq32(it.Color0[3], 0.5, 0.02) {
			t.Fatalf("multiOp initial emitted border color = %v, want ~[0.5 0 0 0.5] from live L1 channel", it.Color0)
		}
	}

	// Verify single-side BorderOutside strip does not protrude left/right beyond rect {20, 30, 100, 40}.
	foundOutside := false
	var cornerRects [][4]float32
	for _, it := range ws.Items {
		if scene.ItemKind(it.Kind) != scene.KindRect || it.Param[0] != 0 {
			continue
		}
		// Blue outside bottom border strip:
		if almostEq32(it.Color0[2], 1, 0.01) && almostEq32(it.Color0[0], 0, 0.01) {
			foundOutside = true
			if !almostEq32(it.Geom[0], 20, 0.01) || !almostEq32(it.Geom[1], 70, 0.01) || !almostEq32(it.Geom[2], 100, 0.01) || !almostEq32(it.Geom[3], 4, 0.01) {
				t.Fatalf("single-side BorderOutside strip geom = %v, want [20 70 100 4]", it.Geom)
			}
		}
		// Translucent red inside strips for insetCornerID at {20, 100, 100, 60}:
		if almostEq32(it.Color0[0], 0.5, 0.01) && almostEq32(it.Color0[3], 0.5, 0.01) && it.Geom[1] >= 100 {
			cornerRects = append(cornerRects, it.Geom)
		}
	}
	if !foundOutside {
		t.Fatal("expected single-side BorderOutside strip item in scene")
	}
	if len(cornerRects) != 4 {
		t.Fatalf("expected 4 border strips for insetCornerID, got %d: %v", len(cornerRects), cornerRects)
	}
	// Left & right strips must be inset vertically [104, 156] (H=52) so corners never double-blend.
	verticalInsetCount := 0
	for _, g := range cornerRects {
		if almostEq32(g[2], 2, 0.01) {
			if !almostEq32(g[1], 104, 0.01) || !almostEq32(g[3], 52, 0.01) {
				t.Fatalf("vertical border strip overlapped corners: geom=%v, want y=104 h=52", g)
			}
			verticalInsetCount++
		}
	}
	if verticalInsetCount != 2 {
		t.Fatalf("expected 2 vertically inset side strips, got %d (%v)", verticalInsetCount, cornerRects)
	}
	_ = outsideID
	_ = insetCornerID

	// Verify multi-side border with Bind().Width/Height or CornerCircular+Bind().Radius disables strip fast path (Param[0] > 0).
	s2 := rt.NewSurface(nil, 400, 300, 1)
	var dynSizeID, dynRadID NodeID
	v2 := newView(s2, func(c *Ctx) {
		wCh := Spring(c, 100, SpringSpec{Instant: true})
		rCh := Spring(c, 0, SpringSpec{Instant: true})
		Col(c).Size(Px(400), Px(300)).Body(func() {
			dynSizeID = Box(c).Size(Px(100), Px(50)).
				Border(Border{Sides: [4]float32{2, 4, 2, 4}, Color: RGBA(1, 0, 0, 1)}).
				Bind().Width(wCh).Height(wCh).Node().id
			dynRadID = Box(c).Size(Px(100), Px(50)).
				CornerStyle(CornerCircular).
				Border(Border{Sides: [4]float32{2, 4, 2, 4}, Color: RGBA(0, 1, 0, 1)}).
				Bind().Radius(rCh).Node().id
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	_, _ = v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	ws2 := s2.WorkScene()
	var sizeStrokeCount, radStrokeCount int
	for _, cb := range s2.ActiveMeta().ChannelBinds {
		if cb.NodeID == uint64(dynSizeID) && cb.TargetKind == rt.TargetRectSize {
			if int(cb.ItemSlot) >= len(ws2.Items) || ws2.Items[cb.ItemSlot].Param[0] == 0 {
				t.Fatalf("multi-side border + Bind().Width/Height wrongly took strip fast path (slot=%d)", cb.ItemSlot)
			}
			sizeStrokeCount++
		}
		if cb.NodeID == uint64(dynRadID) && cb.TargetKind == rt.TargetItemRadius {
			if int(cb.ItemSlot) >= len(ws2.Items) || ws2.Items[cb.ItemSlot].Param[0] == 0 {
				t.Fatalf("multi-side border + CornerCircular + Bind().Radius wrongly took strip fast path (slot=%d)", cb.ItemSlot)
			}
			radStrokeCount++
		}
	}
	if sizeStrokeCount != 4 {
		t.Fatalf("dynSize multi-side stroked border TargetRectSize binds = %d, want 4", sizeStrokeCount)
	}
	if radStrokeCount != 4 {
		t.Fatalf("dynRad multi-side stroked border TargetItemRadius binds = %d, want 4", radStrokeCount)
	}
}

// UIEMIT-09: Modal portals block background OnCapture/OnHover, and portals inside DragWindow() cannot drag the window.
func TestModalPortalIsolatesCaptureHoverAndDragWindow(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var bgCaptures, bgHovers, modalClicks int
	showModal := NewState(true)

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).DragWindow().
			Input(Input{
				OnCapture: func(ev *InputEvent) {
					bgCaptures++
				},
			}).
			OnHover(func(entered bool) {
				if entered {
					bgHovers++
				}
			}).
			Body(func() {
				if showModal.Get(c) {
					Box(c).Pos(50, 50).Size(Px(120), Px(80)).Portal(PortalOpts{Modal: true, ZOrder: 2000}).Body(func() {
						Box(c).Size(Px(120), Px(80)).OnClick(func(*InputEvent) { modalClicks++ })
					})
				} else {
					// Non-modal portal inside a DragWindow titlebar must also stop DragWindow propagation.
					Box(c).Pos(50, 50).Size(Px(120), Px(80)).Portal(PortalOpts{ZOrder: 1500}).Body(func() {
						Box(c).Size(Px(120), Px(80)).Opaque()
					})
				}
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Move and click inside the modal portal.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 80, Y: 80})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 80, Y: 80, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 80, Y: 80, Button: 0, Buttons: 0, Clicks: 1})
	if modalClicks != 1 {
		t.Fatalf("modalClicks = %d, want 1", modalClicks)
	}
	if bgCaptures != 0 {
		t.Fatalf("background OnCapture leaked through modal portal (%d times)", bgCaptures)
	}
	if bgHovers != 0 {
		t.Fatalf("background OnHover leaked through modal portal (%d times)", bgHovers)
	}
	if v.isDragRegionAt(80, 80) {
		t.Fatal("modal portal inside DragWindow() wrongly reported as window drag region")
	}

	// Switch to non-modal portal inside DragWindow() and verify it also does not inherit DragWindow().
	showModal.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v.isDragRegionAt(80, 80) {
		t.Fatal("non-modal portal inside DragWindow() wrongly reported as window drag region")
	}
	if !v.isDragRegionAt(10, 10) {
		t.Fatal("background DragWindow() region outside portal should remain draggable")
	}
}

// UIEMIT-13: Disabled or exiting CaptureShortcuts nodes do NOT invert to block OnWindowShortcut.
func TestDisabledAndExitingCaptureShortcutsDoNotBlockWindowShortcuts(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	var shortcutHits int
	capDisabled := NewState(true)
	var capRef Ref

	v := newView(surf, func(c *Ctx) {
		OnWindowShortcut(c, sysinput.KeyK, sysinput.ModPrimary, func() {
			shortcutHits++
		})
		Box(c).Size(Px(300), Px(200)).Body(func() {
			Box(c).Ref(&capRef).Size(Px(80), Px(30)).
				Focus(FocusNode{CaptureShortcuts: true}).
				Disabled(capDisabled.Get(c))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if v.isShortcutCaptureActive() {
		t.Fatal("disabled unfocused CaptureShortcuts node must not activate shortcut capture")
	}
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: osinput.KeyK, Mods: sysinput.ModPrimary})
	if shortcutHits != 1 {
		t.Fatalf("OnWindowShortcut hits = %d with disabled CaptureShortcuts node, want 1", shortcutHits)
	}

	// Enable and focus the node: now shortcut capture MUST engage.
	capDisabled.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	capRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if !v.isShortcutCaptureActive() {
		t.Fatal("focused enabled CaptureShortcuts node should activate shortcut capture")
	}

	// Mark the focused CaptureShortcuts node exiting: must immediately deactivate capture.
	v.setNodeExiting(capRef.nodeID(), true)
	if v.isShortcutCaptureActive() {
		t.Fatal("exiting CaptureShortcuts node must not block window shortcuts")
	}
}

// UIEMIT-14: PointerUp during an active native OS drag must NOT fire internal drop, OnClick, or end drag prematurely.
func TestNativeDragDoesNotDropOrClickOnPointerUp(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	var drops, clicks int

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(300), Px(200)).
			DropTarget(DropTarget{
				AcceptFormats: []transfer.Format{transfer.Text},
				OnDrop: func(*DragEvent) bool {
					drops++
					return true
				},
			}).
			OnClick(func(*InputEvent) {
				clicks++
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Simulate an active native drag session.
	v.activeDrag.state.Active = true
	v.activeDrag.state.Payload = DragPayload{
		Native:     true,
		Operations: transfer.Copy,
	}
	v.activeDrag.formats = []transfer.Format{transfer.Text}

	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 50, Y: 50, Button: 0, Buttons: 0})
	if drops != 0 || clicks != 0 {
		t.Fatalf("PointerUp during active native drag fired drops=%d clicks=%d, want 0/0", drops, clicks)
	}
	if !v.activeDrag.state.Active {
		t.Fatal("PointerUp prematurely ended active native drag session")
	}
}

// UIEMIT-24: Exiting modal portals must stop trapping focus and blocking outside hits.
func TestExitingModalPortalStopsTrappingFocusAndBlockingOutside(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var bgRef, modalBtnRef Ref
	var wrapID NodeID
	var bgClicks int

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Body(func() {
			Box(c).Ref(&bgRef).Pos(10, 10).Size(Px(80), Px(40)).Focusable().OnClick(func(*InputEvent) { bgClicks++ })
			wrapID = Box(c).Size(Px(1), Px(1)).Body(func() {
				Box(c).Pos(150, 50).Size(Px(120), Px(80)).Portal(PortalOpts{
					Modal:            true,
					FocusTrap:        true,
					DismissOnOutside: true,
					ZOrder:           2000,
				}).Body(func() {
					Box(c).Ref(&modalBtnRef).Size(Px(100), Px(40)).Focusable()
				})
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if v.topModalPortal() == nil {
		t.Fatal("expected active modal portal before exit")
	}
	if !v.isDescendantOrEqual(modalBtnRef.nodeID(), v.activeTrapRoot()) || v.activeTrapRoot() == v.rootNode {
		t.Fatalf("expected activeTrapRoot inside modal portal, got %d", v.activeTrapRoot())
	}

	// Mark wrapper exiting (as ui.Presence does on close).
	v.setNodeExiting(wrapID, true)
	v.syncPortalStack()
	if v.topModalPortal() != nil {
		t.Fatal("exiting modal portal must not remain topModalPortal")
	}
	if v.activeTrapRoot() != v.rootNode {
		t.Fatalf("exiting modal portal must not keep trapping focus; activeTrapRoot=%d want root=%d", v.activeTrapRoot(), v.rootNode)
	}
	// Background button is now immediately clickable.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 30, Y: 25, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 30, Y: 25, Button: 0, Buttons: 0, Clicks: 1})
	if bgClicks != 1 {
		t.Fatalf("bgClicks after modal exit = %d, want 1", bgClicks)
	}
}

// UISTATE-09: dev_bounds uses default (0.5, 0.5) origin for scaled/rotated nodes without explicit TransformOrigin.
func TestDefaultTransformOriginCenterForBoundsAndAnchor(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var targetRef, popRef Ref

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Body(func() {
			Box(c).Ref(&targetRef).Pos(50, 50).Absolute().Size(Px(100), Px(40)).Scale(2)
			Box(c).Ref(&popRef).Size(Px(60), Px(20)).Portal(PortalOpts{
				AnchorRef: &targetRef,
				Anchor:    AnchorOpts{Side: AnchorBottom, Align: AnchorStart, NoFlip: true, NoClamp: true},
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Target rect [50, 50, 100, 40] scaled 2x around center (100, 70) -> [0, 30, 200, 80].
	b, ok := targetRef.Bounds()
	if !ok || !almostEq32(float32(b.X), 0, 0.5) || !almostEq32(float32(b.Y), 30, 0.5) ||
		!almostEq32(float32(b.W), 200, 0.5) || !almostEq32(float32(b.H), 80, 0.5) {
		t.Fatalf("scaled target Ref.Bounds() = %+v (ok=%v), want {X:0 Y:30 W:200 H:80}", b, ok)
	}
	pb := v.box(popRef.nodeID())
	if !almostEq32(pb.AbsX, 0, 0.5) || !almostEq32(pb.AbsY, 110, 0.5) {
		t.Fatalf("anchored portal on centered-scaled target Abs = (%v, %v), want (0, 110)", pb.AbsX, pb.AbsY)
	}
}

// UIEMIT-MISSED-01 == UISTATE-11: PassThroughSubtree(false) & Cursor removal in retained Scope restore hits and cursor cleanly.
func TestPassThroughSubtreeToggleAndCursorRemovalInRetainedScope(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	pt := NewState(true)
	withCursor := NewState(true)
	var clicks int
	var curNodeID NodeID

	v := newView(surf, func(c *Ctx) {
		Scope(c, func(c *Ctx) {
			Box(c).Size(Px(300), Px(200)).PassThroughSubtree(pt.Get(c)).Body(func() {
				btn := Box(c).Size(Px(100), Px(50)).OnClick(func(*InputEvent) { clicks++ })
				if withCursor.Get(c) {
					btn = btn.Cursor(sysinput.CursorPointer)
				}
				curNodeID = btn.id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Frame 1: PassThroughSubtree(true) -> clicks must miss.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 25, Y: 25, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 25, Y: 25, Button: 0, Buttons: 0, Clicks: 1})
	if clicks != 0 {
		t.Fatalf("clicks with PassThroughSubtree(true) = %d, want 0", clicks)
	}

	// Frame 2: Toggle PassThroughSubtree(false) on reused node -> clicks must now land!
	pt.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 25, Y: 25, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 25, Y: 25, Button: 0, Buttons: 0, Clicks: 1})
	if clicks != 1 {
		t.Fatalf("clicks after PassThroughSubtree(false) = %d, want 1", clicks)
	}
	// Check emitted hit cursor is CursorPointer.
	findCursor := func() osinput.Cursor {
		ws := surf.WorkScene()
		var buf [8]hit.Region
		hits := surf.Router().QueryHits(surf.HitIndex(), ws.Transforms, ws.Clips, surf.DIPViewport(), 25, 25, true, buf[:0])
		for _, hr := range hits {
			if hr.NodeID == uint64(curNodeID) {
				return hr.Cursor
			}
		}
		return osinput.Cursor(255)
	}
	if got := findCursor(); got != osinput.CursorPointer {
		t.Fatalf("hit cursor before removal = %v, want CursorPointer", got)
	}

	// Frame 3: Remove .Cursor(...) on reused node -> hit cursor must revert to CursorDefault (0).
	withCursor.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if got := findCursor(); got != osinput.CursorDefault {
		t.Fatalf("hit cursor after removal = %v, want CursorDefault (0)", got)
	}
}

// LAYOUT-07: Sticky inside Scope/Memo/For survives scrolling past 1024px without deferral or clip-cull and honors insets.
func TestStickyInsideScopeMemoForPast1024AndInsets(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var scrollSt ScrollState
	var scopeStickyID, forStickyID NodeID
	var scrollID NodeID
	rows := make([]int, 80)
	for i := range rows {
		rows[i] = i
	}

	v := newView(surf, func(c *Ctx) {
		scrollID = Col(c).Size(Px(400), Px(300)).
			Border(Border{Width: 4, Position: BorderInside, Color: RGBA(0, 0, 0, 1)}).
			PadAll(10).
			Scroll(ScrollOpts{State: &scrollSt, Axes: ScrollVertical}).
			Body(func() {
				// Section 1: Sticky inside Scope -> Memo inside a tall section (2400px).
				Col(c).Size(Fill, Hug).PadAll(6).Body(func() {
					Scope(c, func(c *Ctx) {
						Memo(c, 1, func(c *Ctx, _ int) {
							scopeStickyID = Box(c).Size(Fill, Px(30)).Bg(RGBA(1, 0, 0, 1)).Sticky(StickyTop(0)).id
						})
					})
					Box(c).Size(Fill, Px(2400)).Bg(RGBA(0.2, 0.2, 0.2, 1))
				})
				// Section 2: For list whose item 0 is a Sticky header followed by 79 rows.
				For(c, rows, func(i int) int { return i }, func(c *Ctx, i int) {
					if i == 0 {
						forStickyID = Box(c).Size(Fill, Px(30)).Bg(RGBA(0, 1, 0, 1)).Sticky(StickyTop(0)).id
					} else {
						Box(c).Size(Fill, Px(40))
					}
				})
			}).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Verify resolveStickyClamp on scopeStickyID walked past Scope/Memo to the section Col,
	// honored scroll border (vpY0=4) and section padding (6px), and computed non-zero maxDY.
	sid, _, _, _, _, hasY, offY, _, maxDY := v.resolveStickyClamp(scopeStickyID, v.stickies[scopeStickyID])
	if sid != scrollID || !hasY {
		t.Fatalf("resolveStickyClamp(scopeStickyID) sid=%d want %d, hasY=%v", sid, scrollID, hasY)
	}
	// relY = 4(scroll border) + 10(scroll pad) + 6(section pad) = 20; vpY0 = 4 -> offY = 4 - 20 = -16.
	if !almostEq32(offY, -16, 0.5) {
		t.Fatalf("scopeStickyID offY = %v, want -16 (vpY0=4, relY=20)", offY)
	}
	// Section inner height = 30 + 2400 = 2430, so maxDY = 2400.
	if !almostEq32(maxDY, 2400, 1) {
		t.Fatalf("scopeStickyID maxDY = %v, want 2400 (walked past transparent Scope+Memo)", maxDY)
	}

	// Scroll to y=1600 (past 1024px overscan!) and verify scopeStickyID is neither deferred nor clip-culled.
	scrollSt.ScrollTo(0, 1600)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v.hdr(scopeStickyID).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatal("scopeStickyID was wrongly deferred after scrolling past 1024px")
	}
	foundStickyBind := false
	for _, cb := range surf.ActiveMeta().ChannelBinds {
		if cb.HasSticky && cb.NodeID == uint64(scopeStickyID) {
			foundStickyBind = true
			break
		}
	}
	if !foundStickyBind {
		t.Fatal("scopeStickyID was clip-culled and missing from emitted sticky ChannelBinds at scrollY=1600")
	}

	// Scroll to y=4200 (past 1024px into the For section!) and verify forStickyID (index 0) is NOT deferred.
	scrollSt.ScrollTo(0, 4200)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if v.hdr(forStickyID).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatal("forStickyID inside For list was wrongly deferred after scrolling past 1024px")
	}
	_, _, _, _, _, hasForY, _, _, forMaxDY := v.resolveStickyClamp(forStickyID, v.stickies[forStickyID])
	if !hasForY || forMaxDY < 2000 {
		t.Fatalf("forStickyID clamp failed to escape For wrapper Scope: hasY=%v maxDY=%v", hasForY, forMaxDY)
	}

	// Part C: Multi-child sticky container scrolled past 1024px must NOT defer its children,
	// and Cross(AlignEnd) sticky item in For must preserve its cross alignment.
	s2 := rt.NewSurface(nil, 400, 300, 1)
	var scrollSt2 ScrollState
	var child1ID, child2ID, alignForStickyID NodeID
	v2 := newView(s2, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Cross(AlignEnd).
			Scroll(ScrollOpts{State: &scrollSt2, Axes: ScrollVertical}).
			Body(func() {
				Col(c).Size(Fill, Px(60)).Sticky(StickyTop(0)).Body(func() {
					child1ID = Box(c).Size(Fill, Px(30)).Bg(RGBA(1, 0, 0, 1)).id
					child2ID = Box(c).Size(Fill, Px(30)).Bg(RGBA(0, 0, 1, 1)).id
				})
				Box(c).Size(Fill, Px(1800))
				For(c, rows, func(i int) int { return i }, func(c *Ctx, i int) {
					if i == 0 {
						alignForStickyID = Box(c).Size(Px(120), Px(30)).Bg(RGBA(0, 1, 0, 1)).Sticky(StickyTop(0)).id
					} else {
						Box(c).Size(Px(120), Px(40))
					}
				})
			})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	_, _ = v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	wantCrossX := v2.box(v2.hdr(alignForStickyID).Parent).Rect[0]
	if !almostEq32(wantCrossX, 280, 0.5) {
		t.Fatalf("initial Cross(AlignEnd) For sticky X = %v, want 280", wantCrossX)
	}
	scrollSt2.ScrollTo(0, 1600)
	_, _ = v2.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if v2.hdr(child1ID).Flags&nodeFlagDeferredLayout != 0 || v2.hdr(child2ID).Flags&nodeFlagDeferredLayout != 0 {
		t.Fatalf("children of multi-child sticky container were deferred at scrollY=1600 (c1=%x c2=%x)",
			v2.hdr(child1ID).Flags, v2.hdr(child2ID).Flags)
	}
	if v2.hdr(child1ID).Flags&nodeFlagEmitted == 0 || v2.hdr(child2ID).Flags&nodeFlagEmitted == 0 {
		t.Fatalf("children of multi-child sticky container were not emitted at scrollY=1600")
	}
	scrollSt2.ScrollTo(0, 3500)
	_, _ = v2.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if gotX := v2.box(v2.hdr(alignForStickyID).Parent).Rect[0]; !almostEq32(gotX, 280, 0.5) {
		t.Fatalf("Cross(AlignEnd) For sticky X clobbered to %v at scrollY=3500, want 280", gotX)
	}
}

// LAYOUT-19: Portal VisibleRect, Sticky Ref.Bounds() without mutating AbsY, and >32-depth defer window.
func TestPortalVisibleRectStickyBoundsAndDeepDeferWindow(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	var scrollSt ScrollState
	var portalID, deepLeafID NodeID
	var stickyRef Ref

	var buildDeep func(c *Ctx, depth int)
	buildDeep = func(c *Ctx, depth int) {
		if depth == 0 {
			deepLeafID = Box(c).Size(Px(40), Px(20)).id
			return
		}
		Box(c).Size(Fill, Hug).Body(func() {
			buildDeep(c, depth-1)
		})
	}

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Body(func() {
			// Offset parent (200, 150) containing an inset portal at (15, 10).
			Box(c).Pos(200, 150).Absolute().Size(Px(100), Px(80)).Body(func() {
				portalID = Box(c).InsetTop(10).InsetLeft(15).Size(Px(80), Px(40)).Portal(PortalOpts{}).id
			})
			// Scroll container with sticky header and 40-level nested subtree.
			Col(c).Size(Px(200), Px(150)).Scroll(ScrollOpts{State: &scrollSt, Axes: ScrollVertical}).Body(func() {
				Box(c).Ref(&stickyRef).Size(Fill, Px(30)).Sticky(StickyTop(0))
				Box(c).Size(Fill, Px(500))
				buildDeep(c, 40)
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	visR := v.computeNodeVisibleRect(portalID)
	if visR != (geom.RectF{X: 0, Y: 0, W: 80, H: 40}) {
		t.Fatalf("computeNodeVisibleRect(portalID) = %+v, want {0 0 80 40}", visR)
	}

	// Scroll sticky container by 100px: box.AbsY stays at 0 (unshifted), while Ref.Bounds().Y reflects pinned Y=0!
	scrollSt.ScrollTo(0, 100)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if gotAbsY := v.box(stickyRef.nodeID()).AbsY; !almostEq32(gotAbsY, 0, 0.01) {
		t.Fatalf("sticky box.AbsY mutated to %v, want 0", gotAbsY)
	}
	sb, ok := stickyRef.Bounds()
	if !ok || !almostEq32(float32(sb.Y), 0, 0.5) {
		t.Fatalf("sticky Ref.Bounds().Y at scroll=100 = %v (ok=%v), want 0 (pinned at top)", sb.Y, ok)
	}

	// Deep (>32 levels) defer window must still find the Scroll ancestor.
	win := v.computeDeferWindowForNode(deepLeafID, 400, 300)
	if !win.active || win.scrollNode == 0 {
		t.Fatalf("computeDeferWindowForNode at depth 40 failed to locate Scroll ancestor: %+v", win)
	}
}

// LAYOUT-20: Collapsed modal portal does not lock input, anchored submenu click keeps parent popover open, non-inset portal sizes to viewport.
func TestCollapsedModalPortalSubmenuDismissAndNonInsetPortalSizing(t *testing.T) {
	surf := rt.NewSurface(nil, 800, 600, 1)
	var bgClicks, popDismissed, subClicks int
	var popItemRef Ref
	var nonInsetPortalID NodeID

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(800), Px(600)).Body(func() {
			// Background button at (10, 10).
			Box(c).Pos(10, 10).Size(Px(80), Px(40)).OnClick(func(*InputEvent) { bgClicks++ })

			// Collapsed modal portal must NOT lock out input!
			Box(c).Portal(PortalOpts{Modal: true, ZOrder: 5000}).Collapsed().Size(Px(100), Px(100))

			// Parent Popover (DismissOnOutside) with an anchor item inside it.
			Box(c).Pos(100, 100).Size(Px(120), Px(80)).Portal(PortalOpts{
				ZOrder:           1200,
				DismissOnOutside: true,
				OnDismiss:        func(DismissReason) { popDismissed++ },
			}).Body(func() {
				Box(c).Ref(&popItemRef).Size(Px(120), Px(40))
			})

			// Sibling Submenu anchored to popItemRef (logical descendant of Popover!).
			Box(c).Size(Px(100), Px(60)).Portal(PortalOpts{
				ZOrder:           1300,
				AnchorRef:        &popItemRef,
				Anchor:           AnchorOpts{Side: AnchorRight, Align: AnchorStart, NoFlip: true, NoClamp: true},
				DismissOnOutside: true,
			}).Body(func() {
				Box(c).Size(Px(100), Px(60)).OnClick(func(*InputEvent) { subClicks++ })
			})

			// Non-inset Portal().Size(Fill, Fill) inside a small 100x80 parent must size to viewport 800x600.
			Box(c).Pos(300, 300).Absolute().Size(Px(100), Px(80)).Body(func() {
				nonInsetPortalID = Box(c).Size(Fill, Fill).Portal(PortalOpts{}).PassThroughSubtree().id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. Collapsed modal must not block background clicks.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 25, Y: 25, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 25, Y: 25, Button: 0, Buttons: 0, Clicks: 1})
	if bgClicks != 1 {
		t.Fatalf("bgClicks with Collapsed() modal portal = %d, want 1", bgClicks)
	}

	// Reset popDismissed (the background click above was outside popover).
	popDismissed = 0

	// 2. Clicking inside the sibling anchored submenu at (240, 120) must NOT dismiss parent popover!
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 240, Y: 120, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 240, Y: 120, Button: 0, Buttons: 0, Clicks: 1})
	if subClicks != 1 || popDismissed != 0 {
		t.Fatalf("submenu click: subClicks=%d popDismissed=%d, want 1/0", subClicks, popDismissed)
	}

	// 3. Non-inset Fill portal must size to viewport (800x600), not 100x80 parent.
	pr := v.box(nonInsetPortalID).Rect
	if !almostEq32(pr[2], 800, 0.5) || !almostEq32(pr[3], 600, 0.5) {
		t.Fatalf("non-inset Fill portal size = (%v, %v), want (800, 600)", pr[2], pr[3])
	}
}

// LAYOUT-21: Mid-drag disable emits deferred PanCancel & releases capture; slop crossing avoids StepX double-count; pause zeroes VelX/VelY.
func TestOnPanMidDragDisableSlopStepAndPauseVelocity(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 300, 1)
	disabled := NewState(false)
	var events []PanEvent

	var panNodeID NodeID
	v := newView(surf, func(c *Ctx) {
		panNodeID = Box(c).Size(Px(400), Px(300)).OnPan(PanOpts{
			Slop:     4,
			Disabled: disabled.Get(c),
			OnPan: func(pe *PanEvent) {
				events = append(events, *pe)
			},
		}).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. Slop crossing: start=100, move 102 (<4), move 106 (>=4), move 110 -> sum of StepX == 10 == DX.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 100, Y: 50, Button: 0, Buttons: 1, Timestamp: 10 * time.Millisecond})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 102, Y: 50, Buttons: 1, Timestamp: 20 * time.Millisecond})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 106, Y: 50, Buttons: 1, Timestamp: 30 * time.Millisecond})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 110, Y: 50, Buttons: 1, Timestamp: 40 * time.Millisecond})
	// Pause 300ms before releasing: velocity must decay to 0!
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 110, Y: 50, Button: 0, Buttons: 0, Timestamp: 340 * time.Millisecond})

	if len(events) != 4 {
		t.Fatalf("expected 4 PanEvents (Start, Move, Move, End), got %d: %+v", len(events), events)
	}
	if events[0].Phase != PanStart || events[0].StepX != 0 {
		t.Fatalf("events[0] = %+v, want PanStart with StepX=0", events[0])
	}
	if events[1].Phase != PanMove || !almostEq32(events[1].StepX, 6, 0.01) {
		t.Fatalf("events[1] = %+v, want PanMove with StepX=6", events[1])
	}
	if events[2].Phase != PanMove || !almostEq32(events[2].StepX, 4, 0.01) {
		t.Fatalf("events[2] = %+v, want PanMove with StepX=4", events[2])
	}
	if events[3].Phase != PanEnd || events[3].VelX != 0 || events[3].VelY != 0 {
		t.Fatalf("events[3] after 300ms pause = %+v, want PanEnd with VelX=0 VelY=0", events[3])
	}

	// 2. Mid-drag disable releases capture and delivers deferred PanCancel with accurate DX.
	events = events[:0]
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 50, Y: 50, Button: 0, Buttons: 1, Timestamp: 400 * time.Millisecond})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 70, Y: 60, Buttons: 1, Timestamp: 416 * time.Millisecond})
	if v.capturedNodeID() == 0 {
		t.Fatal("expected pointer capture during active pan")
	}
	disabled.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 432*time.Millisecond)
	if v.capturedNodeID() != 0 {
		t.Fatalf("capture still held (%d) after OnPan Disabled mid-drag", v.capturedNodeID())
	}
	if v.hdr(panNodeID).HitFlags&uint16(hit.FlagCapturable) != 0 {
		t.Fatal("disabled OnPan node must not set hit.FlagCapturable")
	}
	// Drain deferred post (runs on next frame/drainPosts).
	_, _ = v.stepFrame(16*time.Millisecond, 448*time.Millisecond)
	last := events[len(events)-1]
	if last.Phase != PanCancel || !almostEq32(last.DX, 20, 0.01) || !almostEq32(last.DY, 10, 0.01) {
		t.Fatalf("mid-drag disable PanCancel = %+v, want Phase=PanCancel DX=20 DY=10", last)
	}
}

// LAYOUT-MISSED-01: Deterministic nested/anchored inset portal resolution order & post-anchor L1 scroll stability.
func TestNestedAndAnchoredInsetPortalDeterministicOrder(t *testing.T) {
	// Part A: Inset Dialog inside Anchored Popover stays pinned to viewport across initial mount AND L1 scroll.
	surf := rt.NewSurface(nil, 800, 600, 1)
	var scrollSt ScrollState
	var btnRef Ref
	var popID, dialogID, tipID NodeID
	var dlgBtnRef Ref

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(800), Px(600)).Body(func() {
			Col(c).Size(Px(400), Px(300)).Scroll(ScrollOpts{State: &scrollSt, Axes: ScrollVertical}).Body(func() {
				Box(c).Size(Px(100), Px(100))
				Box(c).Ref(&btnRef).Size(Px(100), Px(40))
				Box(c).Size(Px(100), Px(600))
			})
			// Anchored Popover containing an Inset Dialog, which contains a button with an Anchored Tooltip!
			popID = Box(c).Size(Px(200), Px(100)).Portal(PortalOpts{
				AnchorRef: &btnRef,
				Anchor:    AnchorOpts{Side: AnchorBottom, Align: AnchorStart, NoFlip: true, NoClamp: true},
			}).Body(func() {
				dialogID = Box(c).InsetTop(20).InsetLeft(30).Size(Px(150), Px(80)).Portal(PortalOpts{}).Body(func() {
					Box(c).Ref(&dlgBtnRef).Pos(10, 15).Absolute().Size(Px(50), Px(20))
					tipID = Box(c).Size(Px(40), Px(20)).Portal(PortalOpts{
						AnchorRef: &dlgBtnRef,
						Anchor:    AnchorOpts{Side: AnchorBottom, Align: AnchorStart, NoFlip: true, NoClamp: true},
					}).id
				}).id
			}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if pb := v.box(popID); !almostEq32(pb.AbsX, 0, 0.5) || !almostEq32(pb.AbsY, 140, 0.5) {
		t.Fatalf("initial popover Abs = (%v, %v), want (0, 140)", pb.AbsX, pb.AbsY)
	}
	if db := v.box(dialogID); !almostEq32(db.AbsX, 30, 0.5) || !almostEq32(db.AbsY, 20, 0.5) {
		t.Fatalf("initial inset dialog inside anchored popover Abs = (%v, %v), want (30, 20)", db.AbsX, db.AbsY)
	}
	// Tooltip anchored to button at local (10, 15, 50, 20) inside dialog at (30, 20) -> world (40, 55).
	if tb := v.box(tipID); !almostEq32(tb.AbsX, 40, 0.5) || !almostEq32(tb.AbsY, 55, 0.5) {
		t.Fatalf("tooltip anchored inside inset dialog Abs = (%v, %v), want (40, 55)", tb.AbsX, tb.AbsY)
	}

	// Scroll L1 by 80px and run syncAnchoredPortals: popover moves to Y=60, dialog MUST stay pinned at (30, 20)!
	scrollSt.ScrollTo(0, 80)
	v.syncAnchoredPortals()
	if pb := v.box(popID); !almostEq32(pb.AbsY, 60, 0.5) {
		t.Fatalf("popover AbsY after scroll=80 = %v, want 60", pb.AbsY)
	}
	if db := v.box(dialogID); !almostEq32(db.AbsX, 30, 0.5) || !almostEq32(db.AbsY, 20, 0.5) {
		t.Fatalf("inset dialog drifted on L1 anchor scroll: Abs = (%v, %v), want (30, 20)", db.AbsX, db.AbsY)
	}
	if tb := v.box(tipID); !almostEq32(tb.AbsX, 40, 0.5) || !almostEq32(tb.AbsY, 55, 0.5) {
		t.Fatalf("tooltip inside inset dialog drifted on scroll: Abs = (%v, %v), want (40, 55)", tb.AbsX, tb.AbsY)
	}

	// Part B: Repeated runs of nested inset Dialog P2 inside inset Dialog P1 under offset parent (200, 150)
	// must resolve deterministically regardless of map iteration order.
	for iter := range 20 {
		s2 := rt.NewSurface(nil, 800, 600, 1)
		var p1, p2 NodeID
		v2 := newView(s2, func(c *Ctx) {
			Box(c).Size(Px(800), Px(600)).Body(func() {
				Box(c).Pos(200, 150).Absolute().Size(Px(100), Px(100)).Body(func() {
					p1 = Box(c).InsetTop(10).InsetLeft(15).Size(Px(200), Px(150)).Portal(PortalOpts{}).Body(func() {
						p2 = Box(c).InsetTop(40).InsetLeft(50).Size(Px(100), Px(60)).Portal(PortalOpts{}).id
					}).id
				})
			})
		}, RootOpts{DisableTasks: true})
		_, _ = v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		b1, b2 := *v2.box(p1), *v2.box(p2)
		v2.Detach()
		if !almostEq32(b1.AbsX, 15, 0.5) || !almostEq32(b1.AbsY, 10, 0.5) ||
			!almostEq32(b2.AbsX, 50, 0.5) || !almostEq32(b2.AbsY, 40, 0.5) {
			t.Fatalf("iter %d: nested inset portals Abs p1=(%v,%v) p2=(%v,%v), want (15,10) and (50,40)",
				iter, b1.AbsX, b1.AbsY, b2.AbsX, b2.AbsY)
		}
	}
}
