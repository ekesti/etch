package overlay_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

// AttachTooltip must not chain duplicate closures or duplicate DescribedBy refs across hover/open/close rebuilds.
func TestAttachTooltipNoDuplicateClosuresOrDescribedBy(t *testing.T) {
	t.Parallel()
	callerHoverEnters := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			el := ui.Box(c).Pos(10, 10).Size(ui.Px(80), ui.Px(28)).Focusable().
				Access(ui.Access{Role: input.RoleButton, Label: "SaveBtn"}).
				Input(ui.Input{
					OnPointerHover: func(entered bool, _ *ui.InputEvent) {
						if entered {
							callerHoverEnters++
						}
					},
				})
			overlay.AttachTooltip(c, el, func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
				h.Size(ui.Px(90), ui.Px(24)).Body(func() {
					ui.Text(c, "Save tip", text.Style{Size: 12})
				})
			}, overlay.TooltipOpts{
				OpenDelay:    0,
				HasOpenDelay: true,
				Label:        "Save tip",
			})
		})
	}, uitest.TestRootOpts{Width: 260, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	ts := time.Duration(0)
	for range 12 {
		ts += 20 * time.Millisecond
		tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 20, Timestamp: ts})
		tv.StepFrame(16 * time.Millisecond)

		tree, _ := tv.Harness().AccessTree()
		var btn, tip *uitest.AccessNode
		for i := range tree.Nodes {
			if tree.Nodes[i].Label == "SaveBtn" {
				btn = &tree.Nodes[i]
			} else if tree.Nodes[i].Role == input.RoleTooltip {
				tip = &tree.Nodes[i]
			}
		}
		if btn == nil || tip == nil || len(btn.DescribedBy) != 1 || btn.DescribedBy[0] != tip.ID {
			t.Fatalf("expected exactly 1 DescribedBy pointing to tooltip, got btn=%+v tip=%+v", btn, tip)
		}

		ts += 20 * time.Millisecond
		tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 220, Y: 140, Timestamp: ts})
		tv.StepFrame(16 * time.Millisecond)
	}

	if callerHoverEnters != 12 {
		t.Fatalf("callerHoverEnters = %d, want 12 (duplicate closures chained)", callerHoverEnters)
	}
}

// TooltipOpts explicit 0ms CloseDelay override via HasCloseDelay.
func TestTooltipExplicitZeroCloseDelayOverride(t *testing.T) {
	t.Parallel()
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		overlay.ProvideTooltipGroup(c, focus.HoverDelayOpts{
			OpenDelay:  200 * time.Millisecond,
			CloseDelay: 300 * time.Millisecond,
		}, func() {
			overlay.Tooltip(c,
				func(c *ui.Ctx, h ui.Node) {
					h.Pos(10, 10).Size(ui.Px(80), ui.Px(28))
				},
				func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
					h.Size(ui.Px(90), ui.Px(24)).Body(func() { ui.Text(c, "Instant", text.Style{Size: 12}) })
				},
				overlay.TooltipOpts{
					OpenDelay:     0,
					HasOpenDelay:  true,
					CloseDelay:    0,
					HasCloseDelay: true,
					Label:         "Instant",
				},
			)
		})
	}, uitest.TestRootOpts{Width: 260, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 20, Timestamp: 10 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "Instant"); !ok {
		t.Fatal("expected instant open with HasOpenDelay=true, OpenDelay=0")
	}

	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 220, Y: 140, Timestamp: 30 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "Instant"); ok {
		t.Fatal("expected instant close with HasCloseDelay=true, CloseDelay=0 overriding group CloseDelay")
	}
}

// Consecutive toasts with identical remaining delay must both expire,
// and hovering a surviving toast after an earlier toast is pruned must still pause it.
func TestToasterSameDelayRearmAndStableEntryPointer(t *testing.T) {
	t.Parallel()
	store := overlay.NewToastStore()
	id1 := store.Push(overlay.ToastSpec{Title: "First", Duration: 100 * time.Millisecond})
	id2 := store.Push(overlay.ToastSpec{Title: "Second", Duration: 200 * time.Millisecond})

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill)
		overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
			p.Handle.Size(ui.Px(180), ui.Px(32)).Body(func() {
				ui.Text(c, p.Item.Spec.Title, text.Style{Size: 13})
			})
		}, overlay.ToasterOpts{Position: overlay.ToastTopLeft, Margin: ui.EdgeAll(10), Gap: 6})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Advance 110ms -> First (100ms) expires; Second now has ~100ms remaining (identical to First's initial delay).
	stepDuration(tv, 110*time.Millisecond)
	items := store.Items(nil)
	if len(items) != 1 || items[0].ID != id2 {
		t.Fatalf("after 110ms expected only Second (%d) remaining, got %+v (id1=%d)", id2, items, id1)
	}

	// Advance another 130ms -> Second must ALSO expire (re-armed via c.WakeAfter).
	stepDuration(tv, 130*time.Millisecond)
	if got := store.Items(nil); len(got) != 0 {
		t.Fatalf("Second toast with identical remaining delay never expired: %+v", got)
	}

	// Dismiss first toast so slot.entries compacts, then hover surviving second toast -> must pause cleanly.
	a := store.Push(overlay.ToastSpec{Title: "DropMe", Duration: 500 * time.Millisecond})
	b := store.Push(overlay.ToastSpec{Title: "KeepMe", Duration: 500 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)

	store.Dismiss(a)
	tv.StepFrame(16 * time.Millisecond)

	// KeepMe is now at top-left (10..190, 10..42). Hover it and verify store marks it Paused.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 22, Timestamp: 400 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	snap := store.Items(nil)
	if len(snap) != 1 || snap[0].ID != b || !snap[0].Paused {
		t.Fatalf("hover after compaction failed to pause surviving toast: %+v", snap)
	}
}

func TestToasterZeroPollingDuringCountdown(t *testing.T) {
	t.Parallel()
	// Toaster with a 4s toast must NOT trigger intermediate builds across idle frame steps.
	store := overlay.NewToastStore()
	var renderCount int
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
				h := p.Handle
				renderCount++
				h.Size(ui.Px(160), ui.Px(36))
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView toaster: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	store.Push(overlay.ToastSpec{Title: "Saved", Duration: 4 * time.Second})
	tv.StepFrame(16 * time.Millisecond)
	baseRenders := renderCount
	for range 20 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if renderCount != baseRenders {
		t.Fatalf("Toaster polled/rebuilt during countdown: renders %d -> %d", baseRenders, renderCount)
	}
}

func TestSubmenuHoverIntentAndContextMenuFlipControlled(t *testing.T) {
	t.Parallel()
	menuOpen := ui.NewState(true)
	ctxOpen := ui.NewState(false)
	var picked string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		menuItems := []overlay.MenuItem{
			{
				ID:    "share",
				Kind:  overlay.MenuSubmenu,
				Label: "Share",
				Children: []overlay.MenuItem{
					{ID: "email", Kind: overlay.MenuAction, Label: "Email"},
					{ID: "copy", Kind: overlay.MenuAction, Label: "Copy Link"},
				},
			},
			{ID: "delete", Kind: overlay.MenuAction, Label: "Delete"},
		}
		ctxItems := []overlay.MenuItem{
			{ID: "inspect", Kind: overlay.MenuAction, Label: "Inspect"},
			{ID: "reload", Kind: overlay.MenuAction, Label: "Reload"},
		}

		ui.Col(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, menuOpen, menuItems,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(20, 20).Size(ui.Px(80), ui.Px(26))
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
					h.TestID("item-"+item.ID).Size(ui.Px(100), ui.Px(26)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 12})
					})
				},
				overlay.MenuOpts{
					RenderContainer: func(_ *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
						h.Size(ui.Px(110), ui.Hug)
					},
				},
			)

			overlay.ContextMenu(c, ctxItems,
				func(c *ui.Ctx, h ui.Node) {
					h.TestID("ctx-target").Pos(20, 120).Size(ui.Px(300), ui.Px(120))
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.TestID("ctx-"+item.ID).Size(ui.Px(100), ui.Px(28)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 12})
					})
				},
				overlay.ContextMenuOpts{
					Open:  ctxOpen,
					Label: "Ctx",
					RenderContainer: func(_ *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
						h.Size(ui.Px(110), ui.Hug)
					},
					OnSelect: func(it overlay.MenuItem) { picked = it.ID },
				},
			)
		})
	}, uitest.TestRootOpts{Width: 340, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Hover Share submenu -> submenu opens.
	shareItem := tv.MustFindByTestID(t, "item-share")
	tv.Hover(shareItem)
	tv.Settle(20)
	emailItem := tv.MustFindByTestID(t, "item-email")

	// Move diagonally across Delete sibling toward the submenu then into submenu item -> submenu MUST stay open.
	delItem := tv.MustFindByTestID(t, "item-delete")
	tv.MoveTo(delItem.Bounds.X+delItem.Bounds.W-6, delItem.Bounds.Y+4)
	tv.StepFrame(50 * time.Millisecond)
	tv.MustFindByTestID(t, "item-email")
	tv.Hover(emailItem)
	tv.StepFrame(300 * time.Millisecond)
	tv.MustFindByTestID(t, "item-email")

	// Move back onto sibling Delete (from submenu -> left/away) -> submenu closes immediately.
	tv.Hover(delItem)
	tv.Settle(20)
	if _, ok := tv.FindByTestID("item-email"); ok {
		t.Fatal("expected submenu closed immediately when returning to sibling from submenu")
	}

	// Dismiss top menu, then right-click near bottom-right corner of ContextMenu -> NoFlip=false keeps menu inside viewport.
	menuOpen.Set(false)
	tv.Settle(20)
	tv.RightClickAt(310, 235)
	tv.Settle(20)
	if !ctxOpen.Peek() {
		t.Fatal("expected controlled ContextMenu Open state true after right click")
	}
	insp := tv.MustFindByTestID(t, "ctx-inspect")
	if insp.Bounds.X+insp.Bounds.W > 340 || insp.Bounds.Y+insp.Bounds.H > 260 {
		t.Fatalf("ContextMenu overflowed viewport despite NoFlip=false: bounds=%+v", insp.Bounds)
	}
	tv.Click(insp)
	if picked != "inspect" {
		t.Fatalf("picked = %q, want inspect", picked)
	}
}

func TestDialogInitialFocusAndModalExemptToaster(t *testing.T) {
	t.Parallel()
	dlgOpen := ui.NewState(false)
	store := overlay.NewToastStore()
	dismissClicks := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Dialog(c, dlgOpen,
				func(c *ui.Ctx, d overlay.DialogParts) {
					d.Panel.Size(ui.Px(220), ui.Px(120)).Body(func() {
						fhRef := ui.Use[ui.Ref](c)
						ui.Box(c).Ref(fhRef).TestID("dlg-field").Focusable().Size(ui.Px(120), ui.Px(28))
						d.SetInitialFocus(fhRef)
					})
				},
				overlay.DialogOpts{
					Label: "Rename",
				},
			)

			overlay.Toaster(c, store,
				func(c *ui.Ctx, p overlay.ToastParts) {
					h, dismiss := p.Handle, p.Dismiss
					h.TestID("toast-card").Size(ui.Px(180), ui.Px(40)).Body(func() {
						ui.Row(c).TestID("toast-dismiss").Focusable().Size(ui.Px(60), ui.Px(24)).OnClick(func(*ui.InputEvent) {
							dismissClicks++
							dismiss()
						})
					})
				},
			)
		})
	}, uitest.TestRootOpts{Width: 400, Height: 300, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Open modal Dialog with InitialFocus -> focuses dlg-field rather than panel.
	dlgOpen.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	field := tv.MustFindByTestID(t, "dlg-field")
	if fk, _ := tv.Root().FocusedKey(); fk != field.Key {
		t.Fatalf("InitialFocus failed: focused=%v, want %v", fk, field.Key)
	}

	// Push toast while modal Dialog is open -> toast stays AT-visible AND dismiss button stays clickable.
	store.Push(overlay.ToastSpec{Title: "Saved!", Severity: overlay.ToastInfo})
	tv.StepFrame(16 * time.Millisecond)

	tree := tv.AccessTree()
	hasToastAX := false
	for _, n := range tree.Nodes {
		if n.Role == input.RoleStatus && n.Label == "Saved!" {
			hasToastAX = true
			break
		}
	}
	if !hasToastAX {
		t.Fatal("expected Toaster Status node exposed in AccessTree even while modal Dialog is open")
	}

	tv.ClickTestID(t, "toast-dismiss")
	tv.StepFrame(16 * time.Millisecond)
	if dismissClicks != 1 || !dlgOpen.Peek() {
		t.Fatalf("expected toast dismiss click without closing modal dialog: dismissClicks=%d dlgOpen=%v", dismissClicks, dlgOpen.Peek())
	}
}

func TestAttachOverlaysKeyedByHandle(t *testing.T) {
	t.Parallel()
	attachAll := ui.NewState(false)
	useHandleB := ui.NewState(false)
	popOpen := ui.NewState(false)
	var afterStateVal int
	var ctxPicked string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			var el ui.Node
			if !useHandleB.Get(c) {
				ui.Key(c, "handle-a", func() {
					el = ui.Box(c).Pos(10, 10).Size(ui.Px(80), ui.Px(28)).Focusable().
						Access(ui.Access{Role: input.RoleButton, Label: "HandleA"})
				})
			} else {
				ui.Key(c, "handle-b", func() {
					el = ui.Box(c).Pos(10, 10).Size(ui.Px(80), ui.Px(28)).Focusable().
						Access(ui.Access{Role: input.RoleButton, Label: "HandleB"})
				})
			}

			if attachAll.Get(c) {
				el = overlay.AttachTooltip(c, el, func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
					h.Size(ui.Px(80), ui.Px(24)).Body(func() {
						ui.Text(c, "Tip", text.Style{Size: 12})
					})
				}, overlay.TooltipOpts{OpenDelay: 0, HasOpenDelay: true, Label: "Tip"})
				el = overlay.AttachPopover(c, el, popOpen, func(c *ui.Ctx, p overlay.PopoverContent) {
					p.Handle.TestID("pop-panel").Size(ui.Px(100), ui.Px(40))
				}, overlay.PopoverOpts{Label: "Pop"})
				overlay.AttachContextMenu(c, el, []overlay.MenuItem{{ID: "copy", Label: "Copy"}},
					func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
						h.TestID("ctx-" + item.ID).Size(ui.Px(80), ui.Px(24)).Body(func() {
							ui.Text(c, item.Label, text.Style{Size: 12})
						})
					},
					overlay.ContextMenuOpts{
						Label:    "Ctx",
						OnSelect: func(it overlay.MenuItem) { ctxPicked = it.ID },
					},
				)
			}

			// Must retain its value across conditional Attach* toggling.
			s := ui.UseState(c, 42)
			if s.Peek() == 42 {
				s.Set(99)
			}
			afterStateVal = s.Get(c)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)
	if afterStateVal != 99 {
		t.Fatalf("initial afterStateVal = %d, want 99", afterStateVal)
	}

	// 1. Toggle conditional attachment on -> subsequent UseState slot must not shift.
	attachAll.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if afterStateVal != 99 {
		t.Fatalf("after enabling Attach*: afterStateVal = %d, want 99 (hook slot shifted)", afterStateVal)
	}

	// 2. Composing AttachTooltip + AttachPopover + AttachContextMenu on one handle works without collision.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 20, Timestamp: 20 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "Tip"); !ok {
		t.Fatal("expected composed AttachTooltip to open on hover")
	}
	tv.RightClickAt(30, 20)
	tv.Settle(10)
	copyItem, ok := tv.FindByRole(input.RoleMenuItem, "Copy")
	if !ok {
		t.Fatal("expected composed AttachContextMenu item Copy to open on right click")
	}
	tv.Click(copyItem)
	tv.Settle(10)
	if ctxPicked != "copy" {
		t.Fatalf("expected composed AttachContextMenu pick=copy, got %q", ctxPicked)
	}
	tv.ClickAt(30, 20)
	tv.Settle(10)
	if !popOpen.Peek() {
		t.Fatal("expected composed AttachPopover to open on click")
	}
	tv.MustFindByTestID(t, "pop-panel")

	// 3. Re-open tooltip & context menu on handle-a, then swap to handle-b -> no state aliasing.
	popOpen.Set(false)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 250, Y: 180, Timestamp: 40 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 20, Timestamp: 60 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "Tip"); !ok {
		t.Fatal("expected tooltip open on handle-a before swap")
	}
	tv.RightClickAt(30, 20)
	tv.Settle(10)
	if _, ok := tv.FindByRole(input.RoleMenuItem, "Copy"); !ok {
		t.Fatal("expected context menu open on handle-a before swap")
	}

	useHandleB.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleTooltip, "Tip"); ok {
		t.Fatal("tooltip open state aliased from handle-a to handle-b")
	}
	if _, ok := tv.FindByRole(input.RoleMenuItem, "Copy"); ok {
		t.Fatal("context menu open state aliased from handle-a to handle-b")
	}
	if afterStateVal != 99 {
		t.Fatalf("after handle swap: afterStateVal = %d, want 99", afterStateVal)
	}
}

// Modified Enter/Space on Popover, Menu trigger, Menu item, and MenuBar trigger
// must NOT activate them and MUST allow ui.OnWindowShortcut to fire.
func TestModifiedActivateKeysPassThroughToWindowShortcut(t *testing.T) {
	t.Parallel()
	mods := []input.Modifiers{input.ModCtrl, input.ModSuper, input.ModAlt}

	t.Run("Popover", func(t *testing.T) {
		t.Parallel()
		open := ui.NewState(false)
		var trigKey ui.NodeKey
		var hits int
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Fill().Body(func() {
				for _, m := range mods {
					ui.OnWindowShortcut(c, input.KeyEnter, m, func() { hits++ })
					ui.OnWindowShortcut(c, input.KeySpace, m, func() { hits++ })
				}
				trigKey = overlay.Popover(c, open,
					func(c *ui.Ctx, h ui.Node, _ bool) {
						h.Pos(10, 10).Size(ui.Px(80), ui.Px(28))
					},
					func(c *ui.Ctx, p overlay.PopoverContent) {
						p.Handle.Size(ui.Px(100), ui.Px(40))
					},
					overlay.PopoverOpts{Label: "Pop"},
				).Key()
			})
		}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "noop"})
		if err != nil {
			t.Fatalf("NewTestView: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(trigKey)
		for _, m := range mods {
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter, Mods: m})
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace, Mods: m})
		}
		tv.StepFrame(16 * time.Millisecond)
		if open.Peek() || hits != len(mods)*2 {
			t.Fatalf("Popover modified Enter/Space: open=%v hits=%d, want false %d", open.Peek(), hits, len(mods)*2)
		}
		// Plain Enter still opens.
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
		tv.StepFrame(16 * time.Millisecond)
		if !open.Peek() {
			t.Fatal("expected plain Enter to open Popover")
		}
		tv.AssertNoDevWarnings(t)
	})

	t.Run("MenuTriggerAndItem", func(t *testing.T) {
		t.Parallel()
		open := ui.NewState(false)
		var trigKey ui.NodeKey
		var hits, picked int
		items := []overlay.MenuItem{
			{ID: "run", Label: "Run", OnSelect: func() { picked++ }},
		}
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Fill().Body(func() {
				for _, m := range mods {
					ui.OnWindowShortcut(c, input.KeyEnter, m, func() { hits++ })
					ui.OnWindowShortcut(c, input.KeySpace, m, func() { hits++ })
				}
				trigKey = overlay.Menu(c, open, items,
					func(c *ui.Ctx, h ui.Node, _ bool) {
						h.Pos(10, 10).Size(ui.Px(80), ui.Px(28))
					},
					func(c *ui.Ctx, h ui.Node, _ overlay.MenuItem, _ overlay.MenuRenderItemState) {
						h.Size(ui.Px(100), ui.Px(24))
					},
					overlay.MenuOpts{Label: "Actions"},
				).Key()
			})
		}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "noop"})
		if err != nil {
			t.Fatalf("NewTestView: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(trigKey)
		// Trigger: modified Enter/Space must not open menu.
		for _, m := range mods {
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter, Mods: m})
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace, Mods: m})
		}
		tv.StepFrame(16 * time.Millisecond)
		if open.Peek() || hits != len(mods)*2 {
			t.Fatalf("Menu trigger modified Enter/Space: open=%v hits=%d, want false %d", open.Peek(), hits, len(mods)*2)
		}
		// Plain Enter opens menu and highlights first item.
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
		tv.Settle(10)
		if !open.Peek() {
			t.Fatal("expected plain Enter to open Menu")
		}
		// Item: modified Enter/Space must not activate item and must fire OnWindowShortcut.
		hits = 0
		for _, m := range mods {
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter, Mods: m})
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace, Mods: m})
		}
		tv.StepFrame(16 * time.Millisecond)
		if picked != 0 || !open.Peek() || hits != len(mods)*2 {
			t.Fatalf("Menu item modified Enter/Space: picked=%d open=%v hits=%d, want 0 true %d", picked, open.Peek(), hits, len(mods)*2)
		}
		// Plain Enter activates item.
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
		tv.Settle(10)
		if picked != 1 || open.Peek() {
			t.Fatalf("expected plain Enter to activate Menu item: picked=%d open=%v", picked, open.Peek())
		}
		tv.AssertNoDevWarnings(t)
	})

	t.Run("MenuBarTrigger", func(t *testing.T) {
		t.Parallel()
		var trigKey ui.NodeKey
		var activeIdx = -1
		var hits int
		sections := []overlay.MenuBarSection{
			{ID: "file", Label: "File", Items: []overlay.MenuItem{{ID: "new", Label: "New"}}},
		}
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Fill().Body(func() {
				for _, m := range mods {
					ui.OnWindowShortcut(c, input.KeyEnter, m, func() { hits++ })
					ui.OnWindowShortcut(c, input.KeySpace, m, func() { hits++ })
				}
				overlay.MenuBar(c, sections,
					func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
						trigKey = p.Handle.Key()
						p.Handle.Pos(10, 10).Size(ui.Px(60), ui.Px(24))
					},
					func(c *ui.Ctx, h ui.Node, _ overlay.MenuItem, _ overlay.MenuRenderItemState) {
						h.Size(ui.Px(100), ui.Px(24))
					},
					overlay.MenuBarOpts{
						Label:        "Main",
						OnOpenChange: func(i int) { activeIdx = i },
					},
				)
			})
		}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "noop"})
		if err != nil {
			t.Fatalf("NewTestView: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(trigKey)
		for _, m := range mods {
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter, Mods: m})
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace, Mods: m})
		}
		tv.StepFrame(16 * time.Millisecond)
		if activeIdx != -1 || hits != len(mods)*2 {
			t.Fatalf("MenuBar trigger modified Enter/Space: activeIdx=%d hits=%d, want -1 %d", activeIdx, hits, len(mods)*2)
		}
		// Plain Space opens section.
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
		tv.Settle(10)
		if activeIdx != 0 {
			t.Fatalf("expected plain Space to open MenuBar section, activeIdx=%d", activeIdx)
		}
		tv.AssertNoDevWarnings(t)
	})
}
