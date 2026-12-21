package overlay_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestPopoverTriggerToggleScopeIsolationAndAccess(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	rootBuilds := 0
	var reasons []ui.DismissReason
	var trigKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Popover(c, open,
				func(c *ui.Ctx, h ui.Node, isOpen bool) {
					trigKey = h.Key()
					h.Pos(20, 20).Size(ui.Px(100), ui.Px(30)).Body(func() {
						label := "Closed"
						if isOpen {
							label = "Open"
						}
						ui.Text(c, label, text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, p overlay.PopoverContent) {
					p.Handle.Size(ui.Px(140), ui.Px(80)).Body(func() {
						ui.Box(c).Size(ui.Px(60), ui.Px(24)).Focusable().OnClick(func(*ui.InputEvent) {
							p.Close()
						})
					})
				},
				overlay.PopoverOpts{
					Label: "Options",
					OnDismiss: func(r ui.DismissReason) {
						reasons = append(reasons, r)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if rootBuilds != 1 {
		t.Fatalf("initial rootBuilds = %d, want 1", rootBuilds)
	}

	// Verify initial trigger accessibility: HasPopup=PopupDialog, not Expanded, no Controls.
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		var trigNode *uitest.AccessNode
		for i := range tree.Nodes {
			if tree.Nodes[i].HasPopup == input.PopupDialog {
				trigNode = &tree.Nodes[i]
				break
			}
		}
		if trigNode == nil {
			t.Fatal("expected trigger AccessNode with HasPopup=PopupDialog")
		}
		if trigNode.States&input.AccessExpanded != 0 {
			t.Fatal("expected trigger not expanded initially")
		}
		if len(trigNode.Controls) != 0 {
			t.Fatalf("expected empty Controls when closed, got %v", trigNode.Controls)
		}
	}

	// Click trigger to open.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 50, Y: 35})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 50, Y: 35, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 50, Y: 35})
	tv.Settle(60)
	if !open.Peek() {
		t.Fatal("expected trigger click to open Popover")
	}
	if rootBuilds != 1 {
		t.Fatalf("toggling Popover rebuilt root scope: rootBuilds=%d, want 1", rootBuilds)
	}

	// Verify AccessExpanded + Controls pointing to RoleDialog portal.
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		var trigNode, popNode *uitest.AccessNode
		for i := range tree.Nodes {
			if tree.Nodes[i].HasPopup == input.PopupDialog {
				trigNode = &tree.Nodes[i]
			}
			if tree.Nodes[i].Role == input.RoleDialog {
				popNode = &tree.Nodes[i]
			}
		}
		if trigNode == nil || popNode == nil {
			t.Fatalf("expected trigger and dialog access nodes, got trig=%v pop=%v", trigNode, popNode)
		}
		if trigNode.States&input.AccessExpanded == 0 {
			t.Fatal("expected trigger AccessExpanded when open")
		}
		if len(trigNode.Controls) != 1 || trigNode.Controls[0] != popNode.ID {
			t.Fatalf("Controls=%v, want [%d]", trigNode.Controls, popNode.ID)
		}
	}

	// Clicking trigger while non-modal Popover is open must toggle closed (not re-open!).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 50, Y: 35, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 50, Y: 35})
	tv.Settle(60)
	if open.Peek() {
		t.Fatal("clicking trigger while open should close Popover without immediately re-opening")
	}

	// Open via keyboard Enter on trigger, then close via Escape.
	tv.Focus(trigKey)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.Settle(60)
	if !open.Peek() {
		t.Fatal("expected Enter on trigger to open Popover")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.Settle(60)
	if open.Peek() {
		t.Fatal("expected Escape to dismiss Popover")
	}
	if len(reasons) == 0 || reasons[len(reasons)-1] != ui.DismissEscape {
		t.Fatalf("reasons=%v, expected last DismissEscape", reasons)
	}

	// Open and dismiss via outside click.
	open.Set(true)
	tv.Settle(60)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 280, Y: 220})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 280, Y: 220, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 280, Y: 220})
	tv.Settle(60)
	if open.Peek() {
		t.Fatal("expected outside click to dismiss Popover")
	}
	if len(reasons) == 0 || reasons[len(reasons)-1] != ui.DismissOutside {
		t.Fatalf("reasons=%v, expected last DismissOutside", reasons)
	}
}

func TestPopoverAnchorFlipAndModalFocusTrap(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	bgClicks := 0
	var b1, b2 ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			ui.Box(c).Pos(10, 10).Size(ui.Px(60), ui.Px(25)).OnClick(func(*ui.InputEvent) {
				bgClicks++
			})
			overlay.Popover(c, open,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					// Place trigger near bottom edge so AnchorBottom flips to AnchorTop.
					h.Pos(100, 195).Size(ui.Px(80), ui.Px(25))
				},
				func(c *ui.Ctx, p overlay.PopoverContent) {
					p.Handle.Size(ui.Px(120), ui.Px(60)).Body(func() {
						b1 = ui.Box(c).Size(ui.Px(50), ui.Px(20)).Focusable().Key()
						b2 = ui.Box(c).Size(ui.Px(50), ui.Px(20)).Focusable().Key()
					})
				},
				overlay.PopoverOpts{
					Modal:     true,
					FocusTrap: true,
					Label:     "Flipped",
				},
			)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 230, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify popover flipped above trigger (Y < 195).
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		var popBounds *uitest.AccessNode
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleDialog {
				popBounds = &tree.Nodes[i]
				break
			}
		}
		if popBounds == nil {
			t.Fatal("expected RoleDialog node")
		}
		if popBounds.Bounds.Y+popBounds.Bounds.H > 195 {
			t.Fatalf("expected popover to flip above trigger (y=195), got bounds=%+v", popBounds.Bounds)
		}
	}

	// FocusTrap keeps Tab cycling b1 <-> b2.
	tv.Focus(b1)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	if !isFocused(tv, b2) {
		t.Fatal("expected Tab to move to b2")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	if !isFocused(tv, b1) {
		t.Fatal("expected Tab to wrap back to b1 inside FocusTrap")
	}

	// Modal outside click dismisses without clicking bg button.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 20, Y: 20, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 20, Y: 20})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() || bgClicks != 0 {
		t.Fatalf("open=%v bgClicks=%d, want open=false bgClicks=0", open.Peek(), bgClicks)
	}
}

func TestPopoverStationaryRepeatedToggleWithFrameBetweenDownAndUp(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(300), ui.Px(200)).Body(func() {
			overlay.Popover(c, open,
				func(c *ui.Ctx, h ui.Node, isOpen bool) {
					h.Pos(10, 10).Size(ui.Px(90), ui.Px(30)).Bg(ui.Hex(0x16a34a))
				},
				func(c *ui.Ctx, p overlay.PopoverContent) {
					p.Handle.Size(ui.Px(140), ui.Px(70)).Bg(ui.Hex(0xffffff))
				},
			)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	clickHold := func(x, y float64, clicks int) {
		tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: x, Y: y, Button: 0, Buttons: 1, Clicks: clicks})
		tv.StepFrame(16 * time.Millisecond)
		tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: x, Y: y, Button: 0, Buttons: 0, Clicks: clicks})
		tv.StepFrame(16 * time.Millisecond)
	}

	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 22})
	tv.StepFrame(16 * time.Millisecond)
	for i := range 6 {
		want := (i % 2) == 0
		clickHold(40, 22, (i%2)+1)
		if open.Peek() != want {
			t.Fatalf("Popover stationary click %d: open=%v, want %v", i+1, open.Peek(), want)
		}
	}

	// Press down on open trigger, drag off, release outside -> next click on trigger opens immediately.
	clickHold(40, 22, 1)
	if !open.Peek() {
		t.Fatal("expected Popover open before drag-off check")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 22, Button: 0, Buttons: 1, Clicks: 1})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 250, Y: 180, Button: 0, Buttons: 1})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 250, Y: 180, Button: 0, Buttons: 0, Clicks: 1})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected Popover closed after drag-off")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 22})
	tv.StepFrame(16 * time.Millisecond)
	clickHold(40, 22, 1)
	if !open.Peek() {
		t.Fatal("expected Popover to open on next click after drag-off release")
	}
}

func TestPopoverAnchorsToTransformedContainerTrigger(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	txSt := ui.NewState(float32(400))
	tySt := ui.NewState(float32(120))
	var portalRef *ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		tx := txSt.Get(c)
		ty := tySt.Get(c)
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			// Mirror Field-style transformed card: Pos(0,0) + Translate + Scale around (0,0).
			ui.Box(c).Absolute().Pos(0, 0).Size(ui.Px(300), ui.Px(200)).
				TransformOrigin(0, 0).ScaleXY(0.8, 0.8).Translate(tx, ty).Body(func() {
				overlay.Popover(c, open,
					func(c *ui.Ctx, h ui.Node, _ bool) {
						h.Absolute().Pos(200, 100).Size(ui.Px(100), ui.Px(30)).Bg(ui.Hex(0x16a34a))
					},
					func(c *ui.Ctx, p overlay.PopoverContent) {
						portalRef = ui.Use[ui.Ref](c)
						p.Handle.Ref(portalRef).Size(ui.Px(180), ui.Px(90)).Bg(ui.Hex(0xffffff))
					},
					overlay.PopoverOpts{
						Anchor: ui.AnchorOpts{
							Side:   ui.AnchorBottom,
							Align:  ui.AnchorEnd,
							Offset: 4,
							Margin: 8,
						},
					},
				)
			})
		})
	}, uitest.TestRootOpts{Width: 900, Height: 600, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Trigger local rect is (200, 100, 100, 30); scaled 0.8 around (0,0) + translated (400, 120):
	// world rect is X=400+160=560, Y=120+80=200, W=80, H=24.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 600, Y: 212})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 600, Y: 212, Button: 0, Buttons: 1, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 600, Y: 212, Button: 0, Buttons: 0, Clicks: 1})
	tv.Settle(30)
	if !open.Peek() {
		t.Fatal("expected click on transformed trigger to open Popover")
	}
	b, ok := portalRef.Bounds()
	if !ok {
		t.Fatal("expected portalRef bounds")
	}
	// AnchorBottom + AnchorEnd: X = (560+80)-180 = 460, Y = (200+24)+4 = 228.
	if b.X < 459 || b.X > 461 || b.Y < 227 || b.Y > 229 {
		t.Fatalf("popover bounds = %+v, want near X=460 Y=228 (anchored to transformed trigger)", b)
	}

	// Moving the transformed ancestor without relayout must update the anchored popover too.
	txSt.Set(460)
	tySt.Set(150)
	tv.Settle(30)
	b2, ok := portalRef.Bounds()
	if !ok {
		t.Fatal("expected updated portalRef bounds")
	}
	if b2.X < 519 || b2.X > 521 || b2.Y < 257 || b2.Y > 259 {
		t.Fatalf("popover bounds after translate = %+v, want near X=520 Y=258", b2)
	}
}

func TestPopoverOnOpenChangeSyncsBeforeParentRebuild(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	blurTick := ui.NewState(0)
	externalOpen := false
	var events []bool
	var inputRef *ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		_ = blurTick.Get(c)
		// Mirror Incipit's dual-state sync: parent mirrors externalOpen into open on rebuild.
		if open.Peek() != externalOpen {
			open.Set(externalOpen)
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			inputRef = ui.Use[ui.Ref](c)
			ui.Box(c).Ref(inputRef).Absolute().Pos(10, 10).Size(ui.Px(120), ui.Px(28)).
				Focusable().
				OnBlur(func() { blurTick.Set(blurTick.Peek() + 1) })
			overlay.Popover(c, open,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Absolute().Pos(10, 60).Size(ui.Px(100), ui.Px(30)).Bg(ui.Hex(0x16a34a))
				},
				func(c *ui.Ctx, p overlay.PopoverContent) {
					p.Handle.Size(ui.Px(120), ui.Px(60)).Bg(ui.Hex(0xffffff))
				},
				overlay.PopoverOpts{
					OnOpenChange: func(next bool) {
						externalOpen = next
						events = append(events, next)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Focus the sibling input first so clicking the Popover trigger blurs it and rebuilds parent.
	inputRef.Focus()
	tv.Settle(10)

	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 50, Y: 75})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 50, Y: 75, Button: 0, Buttons: 1, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 50, Y: 75, Button: 0, Buttons: 0, Clicks: 1})
	tv.Settle(30)
	if !open.Peek() || !externalOpen {
		t.Fatalf("expected OnOpenChange to sync externalOpen before parent rebuild; open=%v externalOpen=%v events=%v", open.Peek(), externalOpen, events)
	}
	if len(events) != 1 || !events[0] {
		t.Fatalf("events = %v, want [true]", events)
	}

	// Dismiss via Escape -> OnOpenChange(false) fires synchronously.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.Settle(30)
	if open.Peek() || externalOpen {
		t.Fatalf("expected Escape to close Popover; open=%v externalOpen=%v", open.Peek(), externalOpen)
	}
	if len(events) != 2 || events[1] {
		t.Fatalf("events = %v, want [true false]", events)
	}
}

func TestAttachPopoverPreservesExistingTargetAccess(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	customActionHits := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			el := ui.Box(c).Pos(10, 10).Size(ui.Px(100), ui.Px(30)).
				Focusable().
				Access(ui.Access{
					Role:        input.RoleButton,
					Label:       "Settings",
					Description: "Configure workspace",
					TestID:      "btn-settings",
					OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
						if kind == input.AccessShowMenu {
							customActionHits++
							return true
						}
						return false
					},
				})
			overlay.AttachPopover(c, el, open, func(c *ui.Ctx, p overlay.PopoverContent) {
				p.Handle.Size(ui.Px(120), ui.Px(60)).TestID("settings-pop")
			}, overlay.PopoverOpts{
				Label: "Popover Fallback Label",
			})
		})
	}, uitest.TestRootOpts{Width: 280, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	findAccessByTestID := func(id string) *uitest.AccessNode {
		tree := tv.AccessTree()
		for i := range tree.Nodes {
			if tree.Nodes[i].TestID == id {
				return &tree.Nodes[i]
			}
		}
		t.Fatalf("AccessNode with TestID %q not found", id)
		return nil
	}
	btn := tv.MustFindByTestID(t, "btn-settings")
	btnAX := findAccessByTestID("btn-settings")
	if btnAX.Label != "Settings" || btnAX.Description != "Configure workspace" || btnAX.HasPopup != input.PopupDialog {
		t.Fatalf("initial AttachPopover Access = label:%q desc:%q popup:%v", btnAX.Label, btnAX.Description, btnAX.HasPopup)
	}

	// Open popover -> existing Label/Description/TestID must survive scope-only rebuild!
	tv.Click(btn)
	tv.StepFrame(16 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("expected click to open AttachPopover")
	}
	btnOpenAX := findAccessByTestID("btn-settings")
	if btnOpenAX.Label != "Settings" || btnOpenAX.Description != "Configure workspace" || btnOpenAX.States&input.AccessExpanded == 0 {
		t.Fatalf("open AttachPopover Access = label:%q desc:%q states:%v", btnOpenAX.Label, btnOpenAX.Description, btnOpenAX.States)
	}

	// Existing custom OnAction must still be reachable through merged OnAction.
	tv.DispatchAccessAction(btnOpenAX.ID, input.AccessShowMenu)
	if customActionHits != 1 {
		t.Fatalf("custom OnAction hits = %d, want 1", customActionHits)
	}
}
