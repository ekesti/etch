package ui

import (
	"testing"
	"time"

	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestPortalExplicitZOrderPropagatesToHdrAndModalClickable(t *testing.T) {
	var modalRef, dragPreviewRef Ref
	var innerClicks, dismissed int

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Body(func() {
			Box(c).Ref(&modalRef).Pos(50, 50).Size(Px(120), Px(80)).Portal(PortalOpts{
				ZOrder:           500,
				Modal:            true,
				DismissOnOutside: true,
				OnDismiss:        func(DismissReason) { dismissed++ },
			}).Body(func() {
				Box(c).Size(Px(100), Px(40)).OnClick(func(*InputEvent) { innerClicks++ })
			})
			Box(c).Ref(&dragPreviewRef).Pos(0, 0).Size(Px(20), Px(20)).Portal(PortalOpts{ZOrder: 1000000}).PassThroughSubtree()
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if got := v.hdr(modalRef.nodeID()).ZOrder; got != 500 {
		t.Fatalf("modal Portal hdr.ZOrder = %d, want 500", got)
	}
	if got := v.hdr(dragPreviewRef.nodeID()).ZOrder; got != 1000000 {
		t.Fatalf("dragPreview Portal hdr.ZOrder = %d, want 1000000", got)
	}

	// Clicking inside the modal (with explicit ZOrder: 500 and no separate .ZOrder(500)) must hit the button, NOT dismiss.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 70, Y: 70, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 70, Y: 70, Button: 0, Buttons: 0, Clicks: 1})
	if innerClicks != 1 || dismissed != 0 {
		t.Fatalf("innerClicks=%d dismissed=%d, want 1/0", innerClicks, dismissed)
	}
}

func TestPortalSortedModalRouterOrderAndModalExemptHitTesting(t *testing.T) {
	showLowModal := NewState(false)
	var exemptClicks, highClicks, lowClicks, highDismissed, lowDismissed int

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(400), Px(300)).Body(func() {
			// Mounted FIRST with lower auto zOrder (~1001), marked ModalExempt: must stay clickable while higher modals are open!
			Box(c).Pos(10, 10).Size(Px(80), Px(40)).Portal(PortalOpts{
				ModalExempt: true,
			}).Body(func() {
				Box(c).Size(Px(80), Px(40)).OnClick(func(*InputEvent) { exemptClicks++ })
			})

			// High modal (ZOrder: 2000) mounted BEFORE low modal (ZOrder: 1500).
			Box(c).Pos(200, 50).Size(Px(100), Px(80)).Portal(PortalOpts{
				ZOrder:           2000,
				Modal:            true,
				DismissOnOutside: true,
				OnDismiss:        func(DismissReason) { highDismissed++ },
			}).Body(func() {
				Box(c).Size(Px(100), Px(80)).OnClick(func(*InputEvent) { highClicks++ })
			})

			if showLowModal.Get(c) {
				// Mounted AFTER high modal, with lower explicit ZOrder (1500 < 2000).
				Box(c).Pos(50, 150).Size(Px(100), Px(80)).Portal(PortalOpts{
					ZOrder:           1500,
					Modal:            true,
					DismissOnOutside: true,
					OnDismiss:        func(DismissReason) { lowDismissed++ },
				}).Body(func() {
					Box(c).Size(Px(100), Px(80)).OnClick(func(*InputEvent) { lowClicks++ })
				})
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Mount low modal (ZOrder 1500) after high modal (ZOrder 2000).
	showLowModal.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// 1. Clicking inside ModalExempt portal (auto zOrder < 2000) must succeed AND must NOT dismiss either modal.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 30, Y: 25, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 30, Y: 25, Button: 0, Buttons: 0, Clicks: 1})
	if exemptClicks != 1 || highDismissed != 0 || lowDismissed != 0 {
		t.Fatalf("ModalExempt click: exemptClicks=%d highDismissed=%d lowDismissed=%d, want 1/0/0", exemptClicks, highDismissed, lowDismissed)
	}

	// 2. Clicking inside high modal (ZOrder 2000) must succeed.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 220, Y: 70, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 220, Y: 70, Button: 0, Buttons: 0, Clicks: 1})
	if highClicks != 1 || highDismissed != 0 {
		t.Fatalf("high modal click: highClicks=%d highDismissed=%d, want 1/0", highClicks, highDismissed)
	}

	// 3. Because portalStack is sorted BEFORE pushing to hit.Router, top modal is high (2000), NOT low (1500).
	// Clicking inside low modal (1500 < 2000) must be blocked by high modal and trigger highDismissed (NOT lowClicks).
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 80, Y: 180, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 80, Y: 180, Button: 0, Buttons: 0, Clicks: 1})
	if lowClicks != 0 || highDismissed != 1 {
		t.Fatalf("click on lower modal under higher modal: lowClicks=%d highDismissed=%d, want 0/1", lowClicks, highDismissed)
	}
}

func TestSyncPortalStackCachedAcrossPointerMoves(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(300), Px(200)).Input(Input{
			OnPointerMove: func(*InputEvent) {},
		}).Body(func() {
			Box(c).Pos(10, 10).Size(Px(60), Px(40)).Portal(PortalOpts{})
			Box(c).Pos(90, 10).Size(Px(60), Px(40)).Portal(PortalOpts{ZOrder: 500})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	syncsBefore := v.portalStackSyncs
	for i := range 50 {
		v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: float64(10 + i), Y: 100})
	}
	if v.portalStackSyncs != syncsBefore {
		t.Fatalf("syncPortalStack ran %d times across 50 PointerMoves, want 0 (cached)", v.portalStackSyncs-syncsBefore)
	}
}

func TestPortalFocusTrapRespectsFocusNodeRestoreFocusFalse(t *testing.T) {
	showTrap := NewState(false)
	var trigRef, insideRef Ref

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(300), Px(200)).Body(func() {
			Box(c).Ref(&trigRef).Size(Px(80), Px(30)).Focusable()
			if showTrap.Get(c) {
				Box(c).Pos(50, 50).Size(Px(120), Px(80)).
					Portal(PortalOpts{FocusTrap: true}).
					Focus(FocusNode{Trap: true, RestoreFocus: false}).
					Body(func() {
						Box(c).Ref(&insideRef).Size(Px(80), Px(30)).Focusable()
					})
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	trigRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !trigRef.IsFocused(nil) {
		t.Fatal("expected trigger focused initially")
	}

	showTrap.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	insideRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if !insideRef.IsFocused(nil) {
		t.Fatal("expected inside button focused inside trap")
	}

	// Closing trap with FocusNode{Trap: true, RestoreFocus: false} must NOT restore focus to trigRef.
	showTrap.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
	if trigRef.IsFocused(nil) {
		t.Fatal("expected RestoreFocus: false to prevent restoring focus to trigger")
	}
}
