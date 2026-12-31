package overlay_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func newOverlayTV(t *testing.T, w, h int, build func(c *ui.Ctx)) *uitest.TestRoot {
	t.Helper()
	tv, err := uitest.NewTestRoot(build, uitest.TestRootOpts{Width: w, Height: h, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	t.Cleanup(tv.Close)
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)
	return tv
}

func isFocused(tv *uitest.TestRoot, key ui.NodeKey) bool {
	k, ok := tv.Root().FocusedKey()
	return ok && k == key
}

func step(tv *uitest.TestRoot, d time.Duration) {
	for el := time.Duration(0); el < d; el += 16 * time.Millisecond {
		tv.StepFrame(16 * time.Millisecond)
	}
}

// Regression: an instant (untransitioned) Dialog/AlertDialog/Sheet freed its
// subtree in the same frame it closed, so the focus trap dropped its restore
// target and focus was lost (focused node 0) instead of returning to the
// element focused before the dialog opened.
func TestDialogInstantCloseRestoresPriorFocus(t *testing.T) {
	t.Parallel()
	kinds := []string{"dialog", "alert", "sheet"}
	for _, kind := range kinds {
		for _, viaEscape := range []bool{false, true} {
			name := kind + "/close"
			if viaEscape {
				name = kind + "/escape"
			}
			kind, viaEscape := kind, viaEscape
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				open := ui.NewState(false)
				var trigKey ui.NodeKey
				var closeFn func()
				var reasons []ui.DismissReason
				tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
					ui.Box(c).Fill().Body(func() {
						trigKey = ui.Box(c).Pos(10, 10).Size(ui.Px(80), ui.Px(28)).Focusable().Key()
						render := func(c *ui.Ctx, d overlay.DialogParts) {
							closeFn = d.Close
							d.Panel.Size(ui.Px(160), ui.Px(90)).Body(func() {
								ui.Box(c).Size(ui.Px(60), ui.Px(24)).Focusable()
							})
						}
						o := overlay.DialogOpts{Label: kind, OnDismiss: func(r ui.DismissReason) { reasons = append(reasons, r) }}
						switch kind {
						case "alert":
							overlay.AlertDialog(c, open, render, o)
						case "sheet":
							overlay.Sheet(c, open, overlay.SheetRight, render, o)
						default:
							overlay.Dialog(c, open, render, o)
						}
					})
				})
				tv.Focus(trigKey)
				tv.StepFrame(16 * time.Millisecond)
				open.Set(true)
				tv.Settle(30)
				if isFocused(tv, trigKey) {
					t.Fatal("dialog did not take focus on open")
				}
				if viaEscape {
					tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
				} else {
					closeFn()
				}
				tv.Settle(30)
				if open.Peek() {
					t.Fatal("dialog still open")
				}
				if !isFocused(tv, trigKey) {
					k, ok := tv.Root().FocusedKey()
					t.Fatalf("focus not restored to trigger after close: focused=%v ok=%v", k, ok)
				}
				want := ui.DismissProgrammatic
				if viaEscape {
					want = ui.DismissEscape
				}
				if len(reasons) != 1 || reasons[0] != want {
					t.Fatalf("reasons=%v, want [%v]", reasons, want)
				}
				if _, ok := tv.FindByRole(input.RoleDialog, kind); ok {
					t.Fatal("dialog panel still in access tree after settle")
				}
			})
		}
	}
}

// ReturnFocus overrides the restore target and also works without a focus
// trap; focus is not stolen back when it already left the dialog.
func TestDialogReturnFocusRef(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	var otherKey, inputKey ui.NodeKey
	var closeFn func()
	tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
		ret := ui.Use[ui.Ref](c)
		ui.Box(c).Fill().Body(func() {
			ui.Col(c).Body(func() {
				otherKey = ui.Box(c).Size(ui.Px(80), ui.Px(28)).Focusable().Key()
				inputKey = ui.Box(c).Ref(ret).Size(ui.Px(80), ui.Px(28)).Focusable().Key()
			})
			overlay.Dialog(c, open, func(c *ui.Ctx, d overlay.DialogParts) {
				closeFn = d.Close
				d.Panel.Size(ui.Px(120), ui.Px(60))
			}, overlay.DialogOpts{Label: "rf", NonModal: true, NoFocusTrap: true, ReturnFocus: ret})
		})
	})
	tv.Focus(otherKey)
	tv.StepFrame(16 * time.Millisecond)
	open.Set(true)
	tv.Settle(30)
	closeFn()
	tv.Settle(30)
	if !isFocused(tv, inputKey) {
		t.Fatal("expected ReturnFocus ref to receive focus on close")
	}

	// Focus moved outside the (non-modal) dialog before closing: no steal.
	open.Set(true)
	tv.Settle(30)
	tv.Focus(otherKey)
	tv.StepFrame(16 * time.Millisecond)
	open.Set(false)
	tv.Settle(30)
	if !isFocused(tv, otherKey) {
		t.Fatal("dialog close stole focus that had already left the dialog")
	}
}

// OnBeforeDismiss vetoes dismissals; reasons are the exact ui.DismissReason
// (Escape is never misreported as Outside).
func TestDialogOnBeforeDismissVeto(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	allow := false
	var asked, got []ui.DismissReason
	tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.Dialog(c, open, func(c *ui.Ctx, d overlay.DialogParts) {
				d.Panel.Size(ui.Px(160), ui.Px(80))
			}, overlay.DialogOpts{
				Label:           "veto",
				OnBeforeDismiss: func(r ui.DismissReason) bool { asked = append(asked, r); return allow },
				OnDismiss:       func(r ui.DismissReason) { got = append(got, r) },
			})
		})
	})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	tv.ClickAt(5, 5) // backdrop
	tv.StepFrame(16 * time.Millisecond)
	if !open.Peek() || len(got) != 0 {
		t.Fatalf("vetoed dismissals closed dialog: open=%v got=%v", open.Peek(), got)
	}
	if len(asked) != 2 || asked[0] != ui.DismissEscape || asked[1] != ui.DismissOutside {
		t.Fatalf("asked=%v, want [Escape Outside]", asked)
	}
	allow = true
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() || len(got) != 1 || got[0] != ui.DismissEscape {
		t.Fatalf("allowed Escape: open=%v got=%v, want closed [Escape]", open.Peek(), got)
	}
}

// AttachPopover toggles exactly once per click across scope-only rebuilds,
// honors Disabled, OnBeforeDismiss, and reports ui.DismissReason.
func TestAttachPopoverToggleDisabledAndVeto(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	disabled := ui.NewState(false)
	allowClose := true
	var got []ui.DismissReason
	var ret ui.Node
	tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
		dis := disabled.Get(c)
		ui.Box(c).Fill().Body(func() {
			el := ui.Box(c).Pos(10, 10).Size(ui.Px(80), ui.Px(28)).TestID("btn")
			ret = overlay.AttachPopover(c, el, open, func(c *ui.Ctx, p overlay.PopoverContent) {
				p.Handle.Size(ui.Px(100), ui.Px(50)).TestID("pop")
			}, overlay.PopoverOpts{
				Label:           "More",
				Disabled:        dis,
				OnBeforeDismiss: func(ui.DismissReason) bool { return allowClose },
				OnDismiss:       func(r ui.DismissReason) { got = append(got, r) },
			})
		})
	})
	if ret.Key() == 0 {
		t.Fatal("AttachPopover returned zero handle")
	}
	btn := tv.MustFindByTestID(t, "btn")
	if btn.Role != input.RoleButton || btn.Label != "More" {
		t.Fatalf("attached trigger semantics = role %v label %q", btn.Role, btn.Label)
	}
	for i := range 3 {
		tv.Click(btn)
		tv.StepFrame(16 * time.Millisecond)
		if open.Peek() {
			if _, ok := tv.FindByTestID("pop"); !ok {
				t.Fatalf("click %d: open but no content", i)
			}
		}
		tv.Click(btn)
		tv.StepFrame(16 * time.Millisecond)
		if open.Peek() {
			t.Fatalf("cycle %d: second click did not close (double-toggle?)", i)
		}
	}
	// Re-clicking the trigger closes via the portal's outside-press dismissal
	// (the following click is suppressed), exactly once per cycle.
	if len(got) != 3 || got[0] != ui.DismissOutside || got[2] != ui.DismissOutside {
		t.Fatalf("dismiss reasons = %v, want 3x Outside", got)
	}

	allowClose = false
	tv.Click(btn)
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("vetoed Escape closed popover")
	}

	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Disabled did not close the open popover")
	}
	tv.Click(btn)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Disabled popover opened on click")
	}
}

func menuItemRender(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
	h.Size(ui.Px(100), ui.Px(26)).Body(func() {
		ui.Text(c, item.Label, text.Style{Size: 13})
	})
}

// MenuItem.OnSelectEvent receives the activating event alongside OnSelect;
// OnBeforeDismiss can veto selection/Escape closes; Disabled blocks opening.
func TestMenuOnSelectEventVetoAndDisabled(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	disabled := ui.NewState(false)
	allow := false
	var selected int
	var evs []*ui.InputEvent
	var asked []focus.DismissReason
	var ret ui.Node
	tv := newOverlayTV(t, 420, 320, func(c *ui.Ctx) {
		dis := disabled.Get(c)
		items := []overlay.MenuItem{
			{ID: "copy", Label: "Copy", OnSelect: func() { selected++ }, OnSelectEvent: func(ev *ui.InputEvent) { evs = append(evs, ev) }},
			{ID: "paste", Label: "Paste"},
		}
		ui.Box(c).Fill().Body(func() {
			ret = overlay.Menu(c, open, items, func(c *ui.Ctx, h ui.Node, _ bool) {
				h.Pos(20, 10).Size(ui.Px(90), ui.Px(28)).TestID("menu-trig")
			}, menuItemRender, overlay.MenuOpts{
				Label:           "Edit",
				Disabled:        dis,
				OnBeforeDismiss: func(r focus.DismissReason) bool { asked = append(asked, r); return allow },
			})
		})
	})
	if ret.Key() == 0 {
		t.Fatal("Menu returned zero trigger handle")
	}
	trig := tv.MustFindByTestID(t, "menu-trig")
	tv.Click(trig)
	tv.StepFrame(16 * time.Millisecond)
	cp, ok := tv.FindByRole(input.RoleMenuItem, "Copy")
	if !ok {
		t.Fatal("menu did not open")
	}
	tv.Click(cp)
	tv.StepFrame(16 * time.Millisecond)
	if selected != 1 || len(evs) != 1 || evs[0] == nil {
		t.Fatalf("selected=%d evs=%v, want OnSelect and non-nil OnSelectEvent", selected, evs)
	}
	if !open.Peek() {
		t.Fatal("vetoed selection closed the menu")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("vetoed Escape closed the menu")
	}
	if len(asked) < 2 || asked[0] != focus.DismissSelection || asked[1] != focus.DismissEscape {
		t.Fatalf("asked=%v, want [Selection Escape ...]", asked)
	}

	// Keyboard activation passes the key event.
	allow = true
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() || len(evs) != 2 || evs[1] == nil {
		t.Fatalf("keyboard select: open=%v evs=%d", open.Peek(), len(evs))
	}

	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	tv.Click(trig)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Disabled menu opened on click")
	}
}

// AttachContextMenu opens on secondary click of an existing handle without
// overriding its semantics; Disabled suppresses it.
func TestAttachContextMenu(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	disabled := ui.NewState(false)
	tv := newOverlayTV(t, 420, 320, func(c *ui.Ctx) {
		dis := disabled.Get(c)
		ui.Box(c).Fill().Body(func() {
			el := ui.Box(c).Pos(20, 20).Size(ui.Px(120), ui.Px(60)).TestID("row").
				Access(ui.Access{Role: input.RoleListItem, Label: "Row 1"})
			overlay.AttachContextMenu(c, el, []overlay.MenuItem{{ID: "del", Label: "Delete"}}, menuItemRender,
				overlay.ContextMenuOpts{Open: open, Disabled: dis})
		})
	})
	row := tv.MustFindByTestID(t, "row")
	if row.Role != input.RoleListItem || row.Label != "Row 1" {
		t.Fatalf("AttachContextMenu overrode semantics: role=%v label=%q", row.Role, row.Label)
	}
	for i := range 3 {
		tv.RightClick(row)
		tv.StepFrame(16 * time.Millisecond)
		if !open.Peek() {
			t.Fatalf("cycle %d: secondary click did not open attached context menu", i)
		}
		if _, ok := tv.FindByRole(input.RoleMenuItem, "Delete"); !ok {
			t.Fatalf("cycle %d: context menu item missing", i)
		}
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
		tv.StepFrame(16 * time.Millisecond)
		if open.Peek() {
			t.Fatalf("cycle %d: Escape did not close attached context menu", i)
		}
	}
	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	tv.RightClick(row)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("Disabled context menu opened")
	}
}

// Regression: Menu computed pointInSafeTriangle and discarded the result, so a
// pointer travelling diagonally from a submenu trigger toward its submenu
// across a sibling item closed the submenu after the normal 220ms. Heading
// toward the submenu must extend the grace; heading away must not.
func TestMenuSafeTriangleHonored(t *testing.T) {
	t.Parallel()
	for _, toward := range []bool{true, false} {
		toward := toward
		name := "away"
		if toward {
			name = "toward"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			open := ui.NewState(true)
			items := []overlay.MenuItem{
				{ID: "export", Kind: overlay.MenuSubmenu, Label: "Export", Children: []overlay.MenuItem{
					{ID: "csv", Label: "CSV"}, {ID: "pdf", Label: "PDF"}, {ID: "png", Label: "PNG"},
				}},
				{ID: "quit", Label: "Quit"},
			}
			tv := newOverlayTV(t, 480, 360, func(c *ui.Ctx) {
				ui.Box(c).Fill().Body(func() {
					overlay.Menu(c, open, items, func(c *ui.Ctx, h ui.Node, _ bool) {
						h.Pos(20, 10).Size(ui.Px(90), ui.Px(28))
					}, menuItemRender)
				})
			})
			exp, ok := tv.FindByRole(input.RoleMenuItem, "Export")
			if !ok {
				t.Fatal("no Export item")
			}
			tv.Hover(exp)
			tv.StepFrame(16 * time.Millisecond)
			if _, ok := tv.FindByRole(input.RoleMenuItem, "CSV"); !ok {
				t.Fatal("hover did not open submenu")
			}
			quit, _ := tv.FindByRole(input.RoleMenuItem, "Quit")
			ex, ey := exp.Bounds.X, exp.Bounds.Y
			ax, ay := ex+50, ey+exp.Bounds.H-4
			tv.MoveTo(ax, ay)
			px := ax + 30 // toward the submenu on the right
			if !toward {
				px = ax - 30
			}
			tv.MoveTo(px, quit.Bounds.Y+4)
			step(tv, 320*time.Millisecond)
			_, stillOpen := tv.FindByRole(input.RoleMenuItem, "CSV")
			if toward && !stillOpen {
				t.Fatal("submenu closed while pointer was heading into it (safe triangle ignored)")
			}
			if !toward && stillOpen {
				t.Fatal("submenu stayed open although pointer moved away from it")
			}
			if toward {
				step(tv, 500*time.Millisecond)
				if _, ok := tv.FindByRole(input.RoleMenuItem, "CSV"); ok {
					t.Fatal("submenu never closed after the safe-triangle grace expired")
				}
			}
		})
	}
}

func TestMenuVerticalMoveFromSubmenuClosesAndTransfersHoverImmediately(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		dx   float64
	}{
		{"straight_down", 0},
		{"minor_right_wobble", 2},
		{"slight_left", -3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			open := ui.NewState(true)
			items := []overlay.MenuItem{
				{ID: "move", Kind: overlay.MenuSubmenu, Label: "Move To", Children: []overlay.MenuItem{
					{ID: "a", Label: "Eng"}, {ID: "b", Label: "Jou"}, {ID: "c", Label: "Rec"},
					{ID: "d", Label: "Trav"}, {ID: "e", Label: "Mus"}, {ID: "f", Label: "Evil"},
				}},
				{ID: "export", Label: "Export"},
			}
			var moveSt, exportSt overlay.MenuRenderItemState
			tv := newOverlayTV(t, 480, 360, func(c *ui.Ctx) {
				ui.Box(c).Fill().Body(func() {
					overlay.Menu(c, open, items, func(c *ui.Ctx, h ui.Node, _ bool) {
						h.Pos(20, 10).Size(ui.Px(140), ui.Px(28))
					}, func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
						switch item.ID {
						case "move":
							moveSt = st
						case "export":
							exportSt = st
						}
						menuItemRender(c, h, item, st)
					})
				})
			})
			mv, ok := tv.FindByRole(input.RoleMenuItem, "Move To")
			if !ok {
				t.Fatal("no Move To item")
			}
			tv.Hover(mv)
			tv.StepFrame(16 * time.Millisecond)
			if _, ok := tv.FindByRole(input.RoleMenuItem, "Eng"); !ok {
				t.Fatal("hover did not open submenu")
			}
			exp, ok := tv.FindByRole(input.RoleMenuItem, "Export")
			if !ok {
				t.Fatal("no Export item")
			}
			// Move downward from Move To onto Export: submenu must close and hover must transfer on the very next frame (no 220ms/600ms lag).
			startX := mv.Bounds.X + mv.Bounds.W*0.5
			tv.MoveTo(startX, mv.Bounds.Y+mv.Bounds.H*0.5)
			tv.MoveTo(startX+tc.dx, exp.Bounds.Y+exp.Bounds.H*0.5)
			tv.StepFrame(16 * time.Millisecond)
			if _, stillOpen := tv.FindByRole(input.RoleMenuItem, "Eng"); stillOpen {
				t.Fatalf("%s: submenu stayed open after moving vertically onto Export", tc.name)
			}
			if moveSt.Highlighted || moveSt.SubmenuOpen {
				t.Fatalf("%s: Move To kept highlight/SubmenuOpen=%+v after moving onto Export", tc.name, moveSt)
			}
			if !exportSt.Highlighted {
				t.Fatalf("%s: Export was not highlighted immediately after moving onto it: %+v", tc.name, exportSt)
			}
		})
	}
}

func TestMenuSafeTriangleCancelsImmediatelyWhenPointerReverses(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	items := []overlay.MenuItem{
		{ID: "move", Kind: overlay.MenuSubmenu, Label: "Move To", Children: []overlay.MenuItem{
			{ID: "a", Label: "Eng"}, {ID: "b", Label: "Jou"}, {ID: "c", Label: "Evil"},
		}},
		{ID: "export", Label: "Export"},
	}
	var moveSt, exportSt overlay.MenuRenderItemState
	tv := newOverlayTV(t, 480, 360, func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.Menu(c, open, items, func(c *ui.Ctx, h ui.Node, _ bool) {
				h.Pos(20, 10).Size(ui.Px(140), ui.Px(28))
			}, func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
				switch item.ID {
				case "move":
					moveSt = st
				case "export":
					exportSt = st
				}
				menuItemRender(c, h, item, st)
			})
		})
	})
	mv, _ := tv.FindByRole(input.RoleMenuItem, "Move To")
	tv.Hover(mv)
	tv.StepFrame(16 * time.Millisecond)
	exp, _ := tv.FindByRole(input.RoleMenuItem, "Export")

	// Enter Export diagonally toward submenu: grace keeps submenu open and highlight on Move To.
	ax, ay := mv.Bounds.X+50, mv.Bounds.Y+mv.Bounds.H-4
	tv.MoveTo(ax, ay)
	tv.MoveTo(ax+30, exp.Bounds.Y+4)
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleMenuItem, "Eng"); !ok {
		t.Fatal("submenu closed during diagonal safe-triangle travel")
	}
	if !moveSt.Highlighted || exportSt.Highlighted {
		t.Fatalf("expected highlight held on Move To during safe-triangle travel: move=%+v export=%+v", moveSt, exportSt)
	}

	// Now move downward/left inside Export -> must cancel grace immediately without waiting for timeout.
	tv.MoveTo(ax+28, exp.Bounds.Y+14)
	tv.StepFrame(16 * time.Millisecond)
	if _, stillOpen := tv.FindByRole(input.RoleMenuItem, "Eng"); stillOpen {
		t.Fatal("submenu stayed open after pointer reversed out of safe triangle inside Export")
	}
	if moveSt.Highlighted || moveSt.SubmenuOpen || !exportSt.Highlighted {
		t.Fatalf("expected hover transferred to Export immediately on reversal: move=%+v export=%+v", moveSt, exportSt)
	}
}

func TestToastStoreUpdateAndToasterTestID(t *testing.T) {
	t.Parallel()
	store := overlay.NewToastStore()
	id := store.Push(overlay.ToastSpec{Title: "Saving…", Duration: time.Second})
	store.Step(600 * time.Millisecond)
	if !store.Update(id, overlay.ToastSpec{Title: "Saved", Duration: time.Second}) {
		t.Fatal("Update of active toast returned false")
	}
	if store.Update(id+99, overlay.ToastSpec{Title: "x"}) {
		t.Fatal("Update of unknown toast returned true")
	}
	items := store.Items(nil)
	if len(items) != 1 || items[0].Spec.Title != "Saved" || items[0].Elapsed != 0 {
		t.Fatalf("after Update items=%+v, want Saved with Elapsed reset", items)
	}
	store.Step(600 * time.Millisecond)
	if store.Len() != 1 {
		t.Fatal("Update did not restart the countdown")
	}

	var titles []string
	tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
		overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
			titles = append(titles, p.Item.Spec.Title)
			p.Handle.Size(ui.Px(120), ui.Px(30))
		}, overlay.ToasterOpts{TestID: "toasts"})
	})
	tv.MustFindByTestID(t, "toasts")
	if len(titles) == 0 || titles[len(titles)-1] != "Saved" {
		t.Fatalf("renderToast titles=%v", titles)
	}
}

// Regression: closing an instant modal Dialog via Escape enters a 1-frame hold
// so FocusTrap can restore focus. Neither the invisible panel nor its children
// may swallow clicks aimed at underlying controls immediately after Escape.
func TestDialogCloseDoesNotSwallowUnderlyingClick(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	bgClicks := 0
	dlgClicks := 0
	var triggerRef *ui.Ref
	tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
		triggerRef = ui.Use[ui.Ref](c)
		ui.Box(c).Fill().Center().Body(func() {
			ui.Box(c).Ref(triggerRef).Size(ui.Px(140), ui.Px(40)).Focusable().
				Access(ui.Access{Role: input.RoleButton, Label: "Underneath", TestID: "underneath"}).
				OnClick(func(*ui.InputEvent) { bgClicks++ })
			overlay.Dialog(c, open, func(c *ui.Ctx, d overlay.DialogParts) {
				d.Panel.Size(ui.Px(200), ui.Px(120)).Center().Body(func() {
					ui.Box(c).Size(ui.Px(140), ui.Px(40)).Focusable().
						Access(ui.Access{Role: input.RoleButton, Label: "Inner", TestID: "inner"}).
						OnClick(func(*ui.InputEvent) { dlgClicks++ })
				})
			}, overlay.DialogOpts{Label: "Instant Modal"})
		})
	})

	// Escape closes the instant modal dialog (entering the 1-frame focus-restore hold).
	tv.PressKey(input.KeyEscape)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected Escape to close instant modal Dialog")
	}

	// Immediately click the underlying button at the center of the viewport (where
	// the dialog panel and inner button sat) without waiting extra frames.
	under := tv.MustFindByTestID(t, "underneath")
	tv.Click(under)
	tv.StepFrame(16 * time.Millisecond)
	if bgClicks != 1 || dlgClicks != 0 {
		t.Fatalf("underlying click after Escape: bgClicks=%d dlgClicks=%d, want 1, 0", bgClicks, dlgClicks)
	}
}

func TestAttachMenuOnControlButtonLazyItemsNativeOpenAndToggle(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	itemsBuilt := 0
	nativeHandled := false
	var nativeAnchor geom.RectF
	var picked string

	tv := newOverlayTV(t, 320, 240, func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			btn := control.Button(c, nil, control.ButtonOpts{
				Label:       "Actions",
				Description: "Open actions menu",
				TestID:      "menu-btn",
			}).Pos(16, 18).Size(ui.Px(90), ui.Px(28))
			overlay.AttachMenu(c, btn, open, nil, menuItemRender, overlay.MenuOpts{
				ItemsFunc: func() []overlay.MenuItem {
					itemsBuilt++
					return []overlay.MenuItem{
						{ID: "rename", Label: "Rename", OnSelect: func() { picked = "rename" }},
						{ID: "delete", Label: "Delete", OnSelect: func() { picked = "delete" }},
					}
				},
				OnNativeOpen: func(anchor geom.RectF) bool {
					nativeAnchor = anchor
					return nativeHandled
				},
			})
		})
	})

	// While closed, ItemsFunc must NOT run and control.Button Access must be preserved + merged.
	if itemsBuilt != 0 {
		t.Fatalf("ItemsFunc called while closed: %d", itemsBuilt)
	}
	btn := tv.MustFindByTestID(t, "menu-btn")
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
	btnAX := findAccessByTestID("menu-btn")
	if btnAX.Role != input.RoleButton || btnAX.Label != "Actions" || btnAX.Description != "Open actions menu" {
		t.Fatalf("AttachMenu clobbered Button Access: role=%v label=%q desc=%q", btnAX.Role, btnAX.Label, btnAX.Description)
	}
	if btnAX.HasPopup != input.PopupMenu {
		t.Fatalf("expected HasPopup=PopupMenu, got %v", btnAX.HasPopup)
	}

	// OnNativeOpen returning true suppresses drawn menu and receives trigger anchor rect.
	nativeHandled = true
	tv.Click(btn)
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() || itemsBuilt != 0 {
		t.Fatalf("expected OnNativeOpen=true to keep drawn menu closed: open=%v itemsBuilt=%d", open.Peek(), itemsBuilt)
	}
	if nativeAnchor.X != 16 || nativeAnchor.Y != 18 || nativeAnchor.W != 90 || nativeAnchor.H != 28 {
		t.Fatalf("unexpected OnNativeOpen anchor = %+v, want (16,18,90,28)", nativeAnchor)
	}

	// OnNativeOpen returning false falls back to drawn menu, calls ItemsFunc lazily, and toggles cleanly.
	nativeHandled = false
	for i := range 3 {
		tv.Click(btn)
		tv.StepFrame(16 * time.Millisecond)
		if !open.Peek() {
			t.Fatalf("cycle %d: expected click to open AttachMenu", i)
		}
		if itemsBuilt == 0 {
			t.Fatalf("cycle %d: expected ItemsFunc to run when open", i)
		}
		btnOpenAX := findAccessByTestID("menu-btn")
		if btnOpenAX.Label != "Actions" || btnOpenAX.States&input.AccessExpanded == 0 {
			t.Fatalf("open trigger Access mismatch: label=%q states=%v", btnOpenAX.Label, btnOpenAX.States)
		}
		tv.Click(btn)
		tv.StepFrame(16 * time.Millisecond)
		if open.Peek() {
			t.Fatalf("cycle %d: second click should close AttachMenu without re-opening", i)
		}
	}

	// Open and activate an item.
	tv.Click(btn)
	tv.StepFrame(16 * time.Millisecond)
	item := tv.MustFindByTestID(t, "rename")
	tv.Click(item)
	tv.StepFrame(16 * time.Millisecond)
	if picked != "rename" || open.Peek() {
		t.Fatalf("item activation: picked=%q open=%v, want rename, false", picked, open.Peek())
	}
}

func TestEditMenuItemsStructuredShortcutAndNativeAccelerator(t *testing.T) {
	t.Parallel()
	items := overlay.EditMenuItems(func(string) bool { return true }, nil)
	want := []struct {
		id    string
		key   input.Key
		accel string
	}{
		{"cut", input.KeyX, "CmdOrCtrl+X"},
		{"copy", input.KeyC, "CmdOrCtrl+C"},
		{"paste", input.KeyV, "CmdOrCtrl+V"},
		{"selectAll", input.KeyA, "CmdOrCtrl+A"},
	}
	if len(items) != len(want) {
		t.Fatalf("len(EditMenuItems) = %d, want %d", len(items), len(want))
	}
	for i, w := range want {
		it := items[i]
		if it.ID != w.id || it.ShortcutKey != w.key || it.ShortcutMods != input.ModPrimary || it.Accelerator != w.accel || it.NativeAccelerator() != w.accel {
			t.Fatalf("item[%d] = %+v, want id=%q key=%v mods=ModPrimary accel=%q", i, it, w.id, w.key, w.accel)
		}
	}
	custom := overlay.MenuItem{
		Label:        "New Window",
		ShortcutKey:  input.KeyN,
		ShortcutMods: input.ModSuper | input.ModShift,
	}
	if got := custom.NativeAccelerator(); got != "Super+Shift+N" {
		t.Fatalf("NativeAccelerator() = %q, want Super+Shift+N", got)
	}
}

func TestPopupContextMenuOnNativeOpenRisingEdge(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	nativeCalls := 0
	nativeReturn := true
	var gotX, gotY float32

	tv := newOverlayTV(t, 300, 200, func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.PopupContextMenu(c, overlay.PopupContextMenuOpts{
				ContextMenuOpts: overlay.ContextMenuOpts{
					Open: open,
					OnNativeOpen: func(x, y float32) bool {
						nativeCalls++
						gotX, gotY = x, y
						return nativeReturn
					},
					ItemsFunc: func() []overlay.MenuItem {
						return []overlay.MenuItem{{ID: "act", Label: "Act"}}
					},
				},
				X:          42,
				Y:          64,
				RenderItem: menuItemRender,
			})
		})
	})

	// Rising edge handled natively: OnNativeOpen runs once and closes open.
	open.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if nativeCalls != 1 || gotX != 42 || gotY != 64 || open.Peek() {
		t.Fatalf("native handled: calls=%d pos=(%.0f,%.0f) open=%v", nativeCalls, gotX, gotY, open.Peek())
	}

	// Rising edge falling back to drawn menu: OnNativeOpen runs once and does not re-fire across frames.
	nativeReturn = false
	open.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(16 * time.Millisecond)
	if nativeCalls != 2 || !open.Peek() {
		t.Fatalf("native fallback: calls=%d open=%v, want 2, true", nativeCalls, open.Peek())
	}
	tv.MustFindByTestID(t, "act")
}
