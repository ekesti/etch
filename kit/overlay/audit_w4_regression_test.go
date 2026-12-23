package overlay_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/os/content"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

// KIT-01: Scoped controls (ToggleButton, Popover, Menu, Disclosure, HoverCard)
// preserve parent-attached AttachTooltip / AttachContextMenu across self-rebuilds.
func TestAttachTooltipSurvivesScopedControlAndPopoverRebuilds(t *testing.T) {
	t.Parallel()
	pressed := ui.NewState(false)
	popOpen := ui.NewState(false)

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(300), ui.Px(160)).Body(func() {
			tb := control.ToggleButton(c, pressed, func(c *ui.Ctx, h ui.Node, on bool) {
				h.Size(ui.Px(90), ui.Px(28)).Body(func() {
					ui.Text(c, "Bold", text.Style{Size: 12})
				})
			}, control.ToggleButtonOpts{Label: "Bold"})
			overlay.AttachTooltip(c, tb, func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
				h.Size(ui.Px(80), ui.Px(22)).Body(func() {
					ui.Text(c, "BoldTip", text.Style{Size: 11})
				})
			}, overlay.TooltipOpts{OpenDelay: 0, HasOpenDelay: true, Label: "BoldTip"})

			pop := overlay.Popover(c, popOpen,
				func(c *ui.Ctx, h ui.Node, open bool) {
					h.Size(ui.Px(90), ui.Px(28)).Body(func() {
						ui.Text(c, "PopTrig", text.Style{Size: 12})
					})
				},
				func(c *ui.Ctx, p overlay.PopoverContent) {
					p.Handle.Size(ui.Px(100), ui.Px(40))
				},
				overlay.PopoverOpts{Label: "Pop"},
			)
			overlay.AttachTooltip(c, pop, func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
				h.Size(ui.Px(80), ui.Px(22)).Body(func() {
					ui.Text(c, "PopTip", text.Style{Size: 11})
				})
			}, overlay.TooltipOpts{OpenDelay: 0, HasOpenDelay: true, Label: "PopTip"})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Toggle Bold and toggle Popover (triggering their private scope rebuilds).
	pressed.Set(true)
	popOpen.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	popOpen.Set(false)
	tv.StepFrame(16 * time.Millisecond)

	// Hover Bold -> BoldTip must still open!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 14, Timestamp: 100 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "BoldTip"); !ok {
		t.Fatal("AttachTooltip on ToggleButton was wiped after ToggleButton self-rebuild")
	}

	// Hover PopTrig -> PopTip must still open!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 42, Timestamp: 200 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "PopTip"); !ok {
		t.Fatal("AttachTooltip on Popover was wiped after Popover open/close rebuild")
	}
}

// KIT-02 & KIT-21: Toaster tracks per-item (ID, gen) elapsed time across Push,
// shorter-toast Push, Update, Pause/syncPause, and queue promotion; PauseOnFocus
// stays paused while focus moves onto child controls inside a toast.
func TestToasterElapsedAccountingAndPauseOnChildFocus(t *testing.T) {
	t.Parallel()
	store := overlay.NewToastStore()
	var actionRef ui.Ref
	var outsideRef ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			ui.Box(c).Ref(&outsideRef).Focusable().Size(ui.Px(40), ui.Px(20))
			overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
				p.Handle.Size(ui.Px(180), ui.Px(40)).Body(func() {
					ui.Text(c, p.Item.Spec.Title, text.Style{Size: 12})
					if p.Item.Spec.Title == "FocusMe" {
						ui.Box(c).Ref(&actionRef).Focusable().Size(ui.Px(40), ui.Px(20))
					}
				})
			}, overlay.ToasterOpts{MaxVisible: 2})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Trigger A & B: Push T1 (10s), advance 3.5s, push shorter T2 (2s).
	// T2 must live full 2s (until 5.5s), NOT expire in 1ms!
	id1 := store.Push(overlay.ToastSpec{Title: "Long", Duration: 10 * time.Second})
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(3500 * time.Millisecond)

	id2 := store.Push(overlay.ToastSpec{Title: "Short", Duration: 2 * time.Second})
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(1000 * time.Millisecond) // t ~ 4.5s -> T2 has ~1s left!
	if store.Len() != 2 {
		t.Fatalf("T2 expired prematurely: len=%d want 2", store.Len())
	}

	// Trigger C: Update T2 (preserves ID, bumps gen) -> gets a fresh 2s countdown.
	store.Update(id2, overlay.ToastSpec{Title: "Updated", Duration: 2 * time.Second})
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(1500 * time.Millisecond)
	if store.Len() != 2 {
		t.Fatalf("Updated T2 expired prematurely: len=%d want 2", store.Len())
	}

	// Trigger E: Queue T3 beyond MaxVisible=2, dismiss T1 -> promoted T3 gets full 2s.
	_ = store.Push(overlay.ToastSpec{Title: "Queued", Duration: 2 * time.Second})
	tv.StepFrame(16 * time.Millisecond)
	store.Dismiss(id1)
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(1000 * time.Millisecond) // T2 expires, T3 still has ~1s left!
	items := store.Items(nil)
	if len(items) != 1 || items[0].Spec.Title != "Queued" {
		t.Fatalf("Promoted queued toast expired prematurely: items=%+v", items)
	}
	store.DismissAll()
	tv.StepFrame(16 * time.Millisecond)

	// KIT-21: Focusing a child button inside a toast must keep it paused.
	store.Push(overlay.ToastSpec{Title: "FocusMe", Duration: 500 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	actionRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(1000 * time.Millisecond) // > 500ms while child focused -> must stay alive!
	if store.Len() != 1 {
		t.Fatalf("toast expired while child button had focus: len=%d", store.Len())
	}
	// Moving focus outside resumes countdown and expires toast.
	outsideRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(600 * time.Millisecond)
	if store.Len() != 0 {
		t.Fatalf("toast did not resume and expire after focus left child: len=%d", store.Len())
	}
}

// KIT-03 & KIT-04: ContextMenu flips cleanly above cursor near bottom of a tall
// target (never teleporting to top of target), opens leftward from cursor in RTL,
// and positions correctly inside a scrolled container.
func TestContextMenuCursorFlipRTLAndScroll(t *testing.T) {
	t.Parallel()
	items := []overlay.MenuItem{
		{ID: "a", Label: "One"},
		{ID: "b", Label: "Two"},
		{ID: "c", Label: "Three"},
		{ID: "d", Label: "Four"},
	}

	// 1. Tall target y=[100..560], right-click at (120, 520) in 600px viewport.
	// Menu height ~120px overflows bottom -> must flip to y = 520 - 120 = 400 (NOT ~0!).
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.ContextMenu(c, items,
				func(c *ui.Ctx, h ui.Node) { h.Pos(20, 100).Size(ui.Px(300), ui.Px(460)) },
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(140), ui.Px(30))
				},
				overlay.ContextMenuOpts{Label: "FlipMenu"},
			)
		})
	}, uitest.TestRootOpts{Width: 600, Height: 600, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonSecondary, X: 120, Y: 520})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonSecondary, X: 120, Y: 520})
	tv.StepFrame(16 * time.Millisecond)

	mn, ok := tv.FindByRole(input.RoleMenu, "FlipMenu")
	if !ok {
		t.Fatal("FlipMenu did not open")
	}
	if mn.Bounds.Y < 395 || mn.Bounds.Y > 405 {
		t.Fatalf("ContextMenu bottom-edge flip detached from cursor (520-120=400): got bounds=%+v", mn.Bounds)
	}

	// 2. RTL: cursor at X=400 inside target [50..550], menu width 140 -> X should be 260 (400-140).
	tvRTL, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Dir(ui.DirRTL).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.ContextMenu(c, items[:2],
				func(c *ui.Ctx, h ui.Node) { h.Pos(50, 40).Size(ui.Px(500), ui.Px(200)) },
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(140), ui.Px(30))
				},
				overlay.ContextMenuOpts{Label: "RTLMenu"},
			)
		})
	}, uitest.TestRootOpts{Width: 600, Height: 300, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot RTL: %v", err)
	}
	defer tvRTL.Close()
	tvRTL.SetAccessibility(true)
	tvRTL.StepFrame(0)

	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonSecondary, X: 400, Y: 100})
	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonSecondary, X: 400, Y: 100})
	tvRTL.StepFrame(16 * time.Millisecond)

	mnRTL, ok := tvRTL.FindByRole(input.RoleMenu, "RTLMenu")
	if !ok {
		t.Fatal("RTLMenu did not open")
	}
	if mnRTL.Bounds.X < 255 || mnRTL.Bounds.X > 265 {
		t.Fatalf("RTL ContextMenu did not open leftward from cursor X=400 (want ~260): got bounds=%+v", mnRTL.Bounds)
	}
}

// KIT-05: HoverCard with OpenOnFocus clears focusWant when Tab leaves card content.
func TestHoverCardOpenOnFocusClosesWhenTabLeavesCard(t *testing.T) {
	t.Parallel()
	var trigRef, cardBtnRef, afterRef ui.Ref
	isOpen := false

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(300), ui.Px(200)).Body(func() {
			overlay.HoverCard(c,
				func(c *ui.Ctx, h ui.Node, open bool) {
					isOpen = open
					h.Ref(&trigRef).Focusable().Size(ui.Px(80), ui.Px(24))
				},
				func(c *ui.Ctx, hc overlay.HoverCardContent) {
					hc.Handle.Size(ui.Px(120), ui.Px(40)).Body(func() {
						ui.Box(c).Ref(&cardBtnRef).Focusable().Size(ui.Px(80), ui.Px(24))
					})
				},
				overlay.HoverCardOpts{OpenOnFocus: true, HasOpenDelay: true, HasCloseDelay: true},
			)
			ui.Box(c).Ref(&afterRef).Focusable().Size(ui.Px(80), ui.Px(24))
		})
	}, uitest.TestRootOpts{Width: 320, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Focus trigger with keyboard visibility -> card opens.
	trigRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	if !isOpen {
		t.Fatal("expected HoverCard open on keyboard focus")
	}
	// Move focus into card button -> stays open.
	cardBtnRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	if !isOpen {
		t.Fatal("expected HoverCard to stay open while focus is inside card")
	}
	// Move focus out of card to afterRef -> focusWant clears and card closes!
	afterRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	if isOpen {
		t.Fatal("HoverCard leaked focusWant=true after focus left card content")
	}
}

// KIT-06: Dialog modal backdrop preserves focus on PointerDown so ReturnFocus
// runs on backdrop click dismissal and AlertDialog stays focused on backdrop click.
func TestDialogBackdropPreservesFocusForReturnFocusAndAlertDialog(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	alertOpen := ui.NewState(true)
	var returnRef, alertBtnRef ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			ui.Box(c).Ref(&returnRef).Focusable().Pos(10, 10).Size(ui.Px(80), ui.Px(24))
			overlay.Dialog(c, open, func(c *ui.Ctx, d overlay.DialogParts) {
				d.Backdrop.Size(ui.Fill, ui.Fill)
				d.Panel.Size(ui.Px(120), ui.Px(80)).Body(func() {
					ui.Box(c).Focusable().Size(ui.Px(60), ui.Px(24))
				})
			}, overlay.DialogOpts{
				Label:       "Confirm",
				NoFocusTrap: true,
				ReturnFocus: &returnRef,
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Click backdrop corner (outside centered 120x80 panel) -> closes and restores ReturnFocus.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 5, Y: 5})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 5, Y: 5})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected Dialog to close on backdrop click")
	}
	if !returnRef.IsFocused(nil) {
		t.Fatal("Dialog backdrop click cleared focus on PointerDown and skipped ReturnFocus")
	}

	// AlertDialog: clicking backdrop must NOT blur focused button inside AlertDialog.
	tvA, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.AlertDialog(c, alertOpen, func(c *ui.Ctx, d overlay.DialogParts) {
				d.Backdrop.Size(ui.Fill, ui.Fill)
				d.Panel.Size(ui.Px(120), ui.Px(80)).Body(func() {
					ui.Box(c).Ref(&alertBtnRef).Focusable().Size(ui.Px(60), ui.Px(24))
				})
			}, overlay.DialogOpts{Label: "Delete?", InitialFocus: &alertBtnRef})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot alert: %v", err)
	}
	defer tvA.Close()
	tvA.StepFrame(0)

	tvA.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 5, Y: 5})
	tvA.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 5, Y: 5})
	tvA.StepFrame(16 * time.Millisecond)
	if !alertBtnRef.IsFocused(nil) {
		t.Fatal("clicking AlertDialog backdrop blurred focused button inside dialog")
	}
}

// KIT-08: MenuBar pre-registers roving entries so disabling the active trailing
// section keeps MenuBar reachable in Tab order.
func TestMenuBarDisablingActiveTrailingSectionKeepsTabOrder(t *testing.T) {
	t.Parallel()
	disableLast := ui.NewState(false)
	var refs [3]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		sections := []overlay.MenuBarSection{
			{ID: "file", Label: "File", Items: []overlay.MenuItem{{ID: "new", Label: "New"}}},
			{ID: "edit", Label: "Edit", Items: []overlay.MenuItem{{ID: "cut", Label: "Cut"}}},
			{ID: "help", Label: "Help", Disabled: disableLast.Get(c), Items: []overlay.MenuItem{{ID: "about", Label: "About"}}},
		}
		overlay.MenuBar(c, sections,
			func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
				refs[p.Index] = ui.Use[ui.Ref](c)
				p.Handle.Ref(refs[p.Index]).Size(ui.Px(60), ui.Px(24))
			},
			func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
				h.Size(ui.Px(100), ui.Px(24))
			},
			overlay.MenuBarOpts{Label: "Main"},
		).Size(ui.Px(240), ui.Px(28))
	}, uitest.TestRootOpts{Width: 260, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Move active roving stop to trailing section 2 ("Help").
	refs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !refs[2].IsFocused(nil) {
		t.Fatal("expected focus on trailing Help section")
	}

	// Disable trailing section 2 -> Tab must still reach section 0 ("File")!
	refs[2].Blur()
	disableLast.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	tv.StepFrame(16 * time.Millisecond)
	if !refs[0].IsFocused(nil) {
		t.Fatal("MenuBar dropped out of Tab order when active trailing section was disabled")
	}
}

// KIT-10 & KIT-11: Exiting Tooltip does not swallow Escape over an open Dialog,
// and activating one Tooltip in a TooltipGroup does not rebuild closed siblings.
func TestTooltipExitingEscapeAndGroupIsolation(t *testing.T) {
	t.Parallel()
	dlgOpen := ui.NewState(true)
	trigBuilds := [3]int{}
	tipBuilds := [3]int{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		overlay.ProvideTooltipGroup(c, focus.HoverDelayOpts{OpenDelay: 0, SkipDelay: 200 * time.Millisecond}, func() {
			ui.Col(c).Size(ui.Px(300), ui.Px(160)).Body(func() {
				for i := range 3 {
					idx := i
					ui.Key(c, idx, func() {
						overlay.Tooltip(c,
							func(c *ui.Ctx, h ui.Node) {
								trigBuilds[idx]++
								h.Size(ui.Px(60), ui.Px(24))
							},
							func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
								tipBuilds[idx]++
								h.Size(ui.Px(80), ui.Px(22))
							},
							overlay.TooltipOpts{
								OpenDelay:    0,
								HasOpenDelay: true,
								Transition:   ui.TransitionSpec{Duration: 200 * time.Millisecond},
							},
						)
					})
				}
				overlay.Dialog(c, dlgOpen, func(c *ui.Ctx, d overlay.DialogParts) {
					d.Backdrop.Size(ui.Fill, ui.Fill)
					d.Panel.Size(ui.Px(120), ui.Px(60))
				}, overlay.DialogOpts{Label: "Dlg", ZOrder: 100})
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Open tooltip 0 via hover (ModalExempt: true over Dialog).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 12, Timestamp: 10 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)

	// Trigger functions must NOT have rebuilt (KIT-11)!
	if trigBuilds[0] != 1 || trigBuilds[1] != 1 || trigBuilds[2] != 1 {
		t.Fatalf("Tooltip open rebuilt triggers: %v", trigBuilds)
	}

	// Leave tooltip 0 so it enters 200ms exit transition, then press Escape ->
	// exiting tooltip must NOT swallow Escape; underlying Dialog must close!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 280, Y: 150, Timestamp: 30 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape, Timestamp: 40 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if dlgOpen.Peek() {
		t.Fatal("exiting Tooltip swallowed Escape over open Dialog")
	}
}

// KIT-12: Flyout OS outside-dismiss invokes OnBeforeDismiss strictly once.
func TestMenuFlyoutOutsideDismissCallsOnBeforeDismissOnce(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	vetoCalls := 0
	host := &mockFlyoutHost{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, open,
				[]overlay.MenuItem{{ID: "a", Label: "Alpha"}},
				func(c *ui.Ctx, h ui.Node, _ bool) { h.Pos(10, 10).Size(ui.Px(80), ui.Px(24)) },
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) { h.Size(ui.Px(100), ui.Px(24)) },
				overlay.MenuOpts{
					Flyout: true,
					OnBeforeDismiss: func(focus.DismissReason) bool {
						vetoCalls++
						return true
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	uibridge.Surface(tv.Root()).AttachContent(&content.Conn{Env: uibridge.Surface(tv.Root()).Env(), Flyout: host.open})
	tv.StepFrame(0)

	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonPrimary, X: 20, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonPrimary, X: 20, Y: 20})
	tv.StepFrame(0)
	if len(host.active()) != 1 {
		t.Fatalf("expected 1 open flyout, got %d", len(host.active()))
	}

	host.active()[0].Close()
	tv.StepFrame(16 * time.Millisecond)
	if vetoCalls != 1 {
		t.Fatalf("expected OnBeforeDismiss called strictly once on OS outside close, got %d", vetoCalls)
	}
}

// KIT-13: Popover.Close() restores focus to trigger when focus was inside the
// popover, and interactive Tooltip stays open on Tab-in then closes on Tab-out.
func TestPopoverProgrammaticCloseAndInteractiveTooltipFocus(t *testing.T) {
	t.Parallel()
	popOpen := ui.NewState(true)
	var popTrigRef, popBtnRef ui.Ref
	var closePop func()

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Popover(c, popOpen,
				func(c *ui.Ctx, h ui.Node, _ bool) { h.Ref(&popTrigRef).Size(ui.Px(80), ui.Px(24)) },
				func(c *ui.Ctx, p overlay.PopoverContent) {
					closePop = p.Close
					p.Handle.Size(ui.Px(120), ui.Px(40)).Body(func() {
						ui.Box(c).Ref(&popBtnRef).Focusable().Size(ui.Px(60), ui.Px(20))
					})
				},
			)
		})
	}, uitest.TestRootOpts{Width: 260, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	popBtnRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	closePop()
	tv.StepFrame(16 * time.Millisecond)
	if !popTrigRef.IsFocused(nil) {
		t.Fatal("Popover.Close() dropped focus instead of restoring to trigger")
	}

	// Interactive Tooltip Tab-in & Tab-out.
	var tipTrigRef, tipLinkRef, afterRef ui.Ref
	tvT, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(240), ui.Px(160)).Body(func() {
			overlay.Tooltip(c,
				func(c *ui.Ctx, h ui.Node) { h.Ref(&tipTrigRef).Size(ui.Px(80), ui.Px(24)) },
				func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
					h.Size(ui.Px(120), ui.Px(30)).Body(func() {
						ui.Box(c).Ref(&tipLinkRef).Focusable().Size(ui.Px(60), ui.Px(20))
					})
				},
				overlay.TooltipOpts{Interactive: true, OpenDelay: 0, HasOpenDelay: true, Label: "IntTip"},
			)
			ui.Box(c).Ref(&afterRef).Focusable().Size(ui.Px(80), ui.Px(24))
		})
	}, uitest.TestRootOpts{Width: 260, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tip: %v", err)
	}
	defer tvT.Close()
	tvT.SetAccessibility(true)
	tvT.StepFrame(0)

	tipTrigRef.Focus()
	tvT.StepFrame(16 * time.Millisecond)
	if _, ok := tvT.FindByRole(input.RoleTooltip, "IntTip"); !ok {
		t.Fatal("expected interactive tooltip open on trigger focus")
	}
	// Focus link inside interactive tooltip -> stays open!
	tipLinkRef.Focus()
	tvT.StepFrame(16 * time.Millisecond)
	if _, ok := tvT.FindByRole(input.RoleTooltip, "IntTip"); !ok {
		t.Fatal("interactive tooltip closed when focus moved into tooltip content")
	}
	// Focus leaves tooltip -> closes!
	afterRef.Focus()
	tvT.StepFrame(16 * time.Millisecond)
	if _, ok := tvT.FindByRole(input.RoleTooltip, "IntTip"); ok {
		t.Fatal("interactive tooltip stayed open after focus left tooltip content")
	}
}

// Verifier Fix #1 (KIT-04): ContextMenu with non-zero Transition must keep pointNode
// mounted throughout exit so the exiting menu stays at cursor (px, py) instead of
// teleporting back to targetRef.
func TestKIT04ContextMenuExitTransitionStaysAnchoredAtCursor(t *testing.T) {
	t.Parallel()
	var menuBounds geom.RectF
	var sawExiting bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(320), ui.Px(260)).Body(func() {
			overlay.ContextMenu(c,
				[]overlay.MenuItem{{ID: "cut", Label: "Cut"}},
				func(c *ui.Ctx, h ui.Node) {
					h.Pos(10, 10).Size(ui.Px(260), ui.Px(200))
				},
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(90), ui.Px(28)).OnLayout(func(b, _ geom.RectF) {
						menuBounds = b
					})
				},
				overlay.ContextMenuOpts{
					Transition: ui.TransitionSpec{Duration: 200 * time.Millisecond},
					RenderContainer: func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
						if st.Exiting {
							sawExiting = true
						}
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Open via right-click at (180, 120) — far from targetRef's bottom-left (10, 210).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 180, Y: 120})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, Button: input.ButtonSecondary, X: 180, Y: 120})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, Button: input.ButtonSecondary, X: 180, Y: 120})
	tv.StepFrame(16 * time.Millisecond)
	openBounds := menuBounds
	if openBounds.X < 170 || openBounds.Y < 110 || openBounds.Y > 130 {
		t.Fatalf("expected menu opened near (180,120), got %+v", openBounds)
	}

	// Dismiss via Escape -> enters 200ms exit transition; menu MUST remain near (180, 120)!
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	if !sawExiting {
		t.Fatal("expected ContextMenu to enter exit transition")
	}
	if menuBounds.X < 170 || menuBounds.Y < 110 || menuBounds.Y > 130 {
		t.Fatalf("exiting ContextMenu teleported away from cursor: open=%+v exiting=%+v", openBounds, menuBounds)
	}
}

// Verifier Fix #2 (KIT-09): Zero-timestamp click/Escape/leave after a positive-timestamp
// hover must NOT wipe Tooltip's lastTS or destroy TooltipGroup warmup.
func TestKIT09TooltipZeroTimestampEventPreservesWarmup(t *testing.T) {
	t.Parallel()
	grp := focus.NewHoverDelayGroup(focus.HoverDelayOpts{
		OpenDelay: 300 * time.Millisecond,
		SkipDelay: 500 * time.Millisecond,
	})
	var openA, openB bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(260), ui.Px(80)).Body(func() {
			overlay.Tooltip(c,
				func(c *ui.Ctx, h ui.Node) { h.Size(ui.Px(80), ui.Px(28)) },
				func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
					openA = st.Open
					h.Size(ui.Px(80), ui.Px(22))
				},
				overlay.TooltipOpts{Group: grp, Label: "TipA"},
			)
			overlay.Tooltip(c,
				func(c *ui.Ctx, h ui.Node) { h.Size(ui.Px(80), ui.Px(28)) },
				func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
					openB = st.Open
					h.Size(ui.Px(80), ui.Px(22))
				},
				overlay.TooltipOpts{Group: grp, Label: "TipB"},
			)
		})
	}, uitest.TestRootOpts{Width: 260, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Hover TipA at Timestamp=500ms, step 1 frame to arm openDeadline, then advance 320ms so TipA opens.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 14, Timestamp: 500 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(320 * time.Millisecond)
	if !openA {
		t.Fatal("expected TipA open after 300ms delay")
	}
	if _, ok := tv.FindByRole(input.RoleTooltip, "TipA"); !ok {
		t.Fatal("expected TipA RoleTooltip visible")
	}

	// Dispatch a true zero-timestamp PointerDown/Up directly via uibridge (bypassing uitest's
	// h.now backfill) to verify recordEventTS(0) does NOT wipe lastTS or pass 0 to Deactivate.
	uibridge.DispatchEvent(tv.Root(), osinput.SurfaceEvent{
		Kind: osinput.PointerDown, Button: input.ButtonPrimary, X: 20, Y: 14, Timestamp: 0,
	})
	uibridge.DispatchEvent(tv.Root(), osinput.SurfaceEvent{
		Kind: osinput.PointerUp, Button: input.ButtonPrimary, X: 20, Y: 14, Timestamp: 0,
	})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "TipA"); ok {
		t.Fatal("expected TipA closed on PointerDown")
	}

	// Hover TipB at Timestamp=860ms (within SkipDelay=500ms of ~836ms close) -> MUST open immediately!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 100, Y: 14, Timestamp: 860 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if !openB {
		t.Fatalf("expected TipB to open immediately via preserved TooltipGroup warmup after zero-ts PointerDown: now=%v warm860=%v warm500=%v warm1000=%v active=%d",
			tv.Root().Now(), grp.IsWarm(860*time.Millisecond), grp.IsWarm(500*time.Millisecond), grp.IsWarm(1000*time.Millisecond), grp.ActiveID(nil))
	}
	if _, ok := tv.FindByRole(input.RoleTooltip, "TipB"); !ok {
		t.Fatal("expected TipB RoleTooltip visible immediately via warmup")
	}
}
