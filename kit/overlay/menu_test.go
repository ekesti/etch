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

func TestMenuHeterogeneousItemsNavigationTypeaheadAndSubmenu(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	gridChecked := ui.NewState(false)
	zoomMode := ui.NewState("100%")
	var picked []string
	var trigKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		chk := gridChecked.Get(c)
		zm := zoomMode.Get(c)
		items := []overlay.MenuItem{
			{ID: "hdr", Kind: overlay.MenuGroup, GroupLabel: "View"},
			{ID: "grid", Kind: overlay.MenuCheckbox, Label: "Show Grid", Checked: chk, Shortcut: "⌘G", OnSelect: func() { gridChecked.Set(!chk) }},
			{ID: "sep1", Kind: overlay.MenuSeparator},
			{ID: "dis", Kind: overlay.MenuAction, Label: "Disabled Action", Disabled: true},
			{ID: "z100", Kind: overlay.MenuRadio, Label: "Zoom 100%", Checked: zm == "100%", OnSelect: func() { zoomMode.Set("100%") }},
			{ID: "z200", Kind: overlay.MenuRadio, Label: "Zoom 200%", Checked: zm == "200%", OnSelect: func() { zoomMode.Set("200%") }},
			{
				ID:    "export",
				Kind:  overlay.MenuSubmenu,
				Label: "Export",
				Children: []overlay.MenuItem{
					{ID: "csv", Kind: overlay.MenuAction, Label: "CSV"},
					{ID: "pdf", Kind: overlay.MenuAction, Label: "PDF"},
				},
			},
			{ID: "quit", Kind: overlay.MenuAction, Label: "Quit"},
		}

		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					trigKey = h.Key()
					h.Pos(20, 10).Size(ui.Px(90), ui.Px(28)).Body(func() {
						ui.Text(c, "View", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
					switch item.Kind {
					case overlay.MenuSeparator:
						h.Size(ui.Fill, ui.Px(4))
					case overlay.MenuGroup:
						h.Size(ui.Fill, ui.Px(20)).Body(func() {
							ui.Text(c, item.GroupLabel, text.Style{Size: 11})
						})
					default:
						h.Size(ui.Fill, ui.Px(26)).Body(func() {
							ui.Text(c, item.Label, text.Style{Size: 13})
						})
					}
					_ = st
				},
				overlay.MenuOpts{
					Label: "View Menu",
					OnSelect: func(it overlay.MenuItem) {
						picked = append(picked, it.ID)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Open via keyboard ArrowDown on trigger -> focuses first enabled item ("Show Grid", skipping Group header).
	tv.Focus(trigKey)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("expected ArrowDown on trigger to open Menu")
	}

	// Verify Accessibility roles: RoleMenu, RoleHeading, RoleSeparator, RoleMenuItemCheckBox, RoleMenuItemRadio, RoleMenuItem.
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		var hasMenu, hasCheckbox, hasRadio, hasSep, hasSubTrigger bool
		for i := range tree.Nodes {
			n := tree.Nodes[i]
			switch n.Role {
			case input.RoleMenu:
				hasMenu = true
			case input.RoleMenuItemCheckBox:
				hasCheckbox = true
			case input.RoleMenuItemRadio:
				hasRadio = true
			case input.RoleSeparator:
				hasSep = true
			case input.RoleMenuItem:
				if n.HasPopup == input.PopupMenu && n.Label == "Export" {
					hasSubTrigger = true
				}
			}
		}
		if !hasMenu || !hasCheckbox || !hasRadio || !hasSep || !hasSubTrigger {
			t.Fatalf("missing expected access roles: menu=%v chk=%v rad=%v sep=%v sub=%v",
				hasMenu, hasCheckbox, hasRadio, hasSep, hasSubTrigger)
		}
	}

	// Space toggles checkbox ("Show Grid") and keeps menu open (CloseOnSelect defaults false for checkbox).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv.StepFrame(16 * time.Millisecond)
	if !gridChecked.Peek() || !open.Peek() {
		t.Fatalf("checkbox toggle: checked=%v open=%v, want true, true", gridChecked.Peek(), open.Peek())
	}

	// ArrowDown from "Show Grid" skips Separator AND Disabled Action -> lands on "Zoom 100%"!
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	// ArrowDown once more -> "Zoom 200%". Enter selects it and stays open.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if zoomMode.Peek() != "200%" || !open.Peek() {
		t.Fatalf("radio select: zoom=%q open=%v, want 200%%, true", zoomMode.Peek(), open.Peek())
	}

	// Typeahead "ex" jumps to "Export" submenu; ArrowRight opens submenu and focuses "CSV".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyE, Timestamp: 100 * time.Millisecond})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyX, Timestamp: 150 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)

	// Verify 2 RoleMenu nodes exist (parent + submenu).
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		menus := 0
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleMenu {
				menus++
			}
		}
		if menus != 2 {
			t.Fatalf("expected 2 open RoleMenu nodes (parent + submenu), got %d", menus)
		}
	}

	// ArrowLeft closes ONLY submenu, returning focus to "Export" in parent menu.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		menus := 0
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleMenu {
				menus++
			}
		}
		if menus != 1 {
			t.Fatalf("expected ArrowLeft to close submenu leaving 1 RoleMenu, got %d", menus)
		}
	}

	// Re-open submenu via Enter, ArrowDown to "PDF", Enter selects "pdf" and closes entire menu tree!
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected selecting action in submenu to close entire menu")
	}
	if len(picked) == 0 || picked[len(picked)-1] != "pdf" {
		t.Fatalf("picked=%v, want last 'pdf'", picked)
	}
	if !isFocused(tv, trigKey) {
		t.Fatal("expected focus restored to Menu trigger on selection close")
	}
}

func TestContextMenuSecondaryClickAndKeyboard(t *testing.T) {
	t.Parallel()
	var picked string
	var targetKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := []overlay.MenuItem{
			{ID: "copy", Kind: overlay.MenuAction, Label: "Copy"},
			{ID: "paste", Kind: overlay.MenuAction, Label: "Paste"},
		}
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.ContextMenu(c, items,
				func(c *ui.Ctx, h ui.Node) {
					targetKey = h.Key()
					h.Pos(30, 30).Size(ui.Px(200), ui.Px(140))
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Fill, ui.Px(28)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.ContextMenuOpts{
					Label:      "Canvas context",
					OnSelect:   func(it overlay.MenuItem) { picked = it.ID },
					Transition: ui.TransitionSpec{Duration: 60 * time.Millisecond},
					RenderContainer: func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
						h.Size(ui.Px(110), ui.Hug).Bind().Opacity(st.Progress)
					},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 360, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Right-click (ButtonSecondary) at (120, 90) opens context menu at (120, 90).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 120, Y: 90})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 120, Y: 90, Button: input.ButtonSecondary, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 120, Y: 90, Button: input.ButtonSecondary})
	tv.Settle(30)

	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		var menuNode *uitest.AccessNode
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleMenu {
				menuNode = &tree.Nodes[i]
				break
			}
		}
		if menuNode == nil {
			t.Fatal("expected ContextMenu RoleMenu on secondary click")
		}
		if menuNode.Bounds.X < 119 || menuNode.Bounds.X > 121 || menuNode.Bounds.Y < 89 || menuNode.Bounds.Y > 91 {
			t.Fatalf("expected ContextMenu at (120, 90), got bounds=%+v", menuNode.Bounds)
		}
	}

	// Click "Paste" (second item at y=90+28..146).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 150, Y: 130})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 150, Y: 130, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 150, Y: 130, Button: 0})
	tv.Settle(30)
	if picked != "paste" {
		t.Fatalf("picked=%q, want paste", picked)
	}

	// Shift+F10 on focused target opens ContextMenu via keyboard.
	tv.Focus(targetKey)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyF10, Mods: input.ModShift})
	tv.Settle(30)
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		found := false
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleMenu {
				found = true
			}
		}
		if !found {
			t.Fatal("expected Shift+F10 to open ContextMenu")
		}
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.Settle(30)
	if !isFocused(tv, targetKey) {
		t.Fatal("expected Escape on ContextMenu to restore focus to target")
	}
}

func TestMenuBarRovingAndHoverSwitch(t *testing.T) {
	t.Parallel()
	var openSec int = -1
	var selected string
	var secKeys [3]ui.NodeKey

	sections := []overlay.MenuBarSection{
		{ID: "file", Label: "File", Items: []overlay.MenuItem{
			{ID: "new", Kind: overlay.MenuAction, Label: "New"},
		}},
		{ID: "edit", Label: "Edit", Items: []overlay.MenuItem{
			{ID: "undo", Kind: overlay.MenuAction, Label: "Undo"},
		}},
		{ID: "help", Label: "Help", Disabled: true},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.MenuBar(c, sections,
				func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
					h, sec, idx := p.Handle, p.Section, p.Index
					secKeys[idx] = h.Key()
					h.Size(ui.Px(70), ui.Px(28)).Body(func() {
						ui.Text(c, sec.Label, text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Fill, ui.Px(26)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuBarOpts{
					Label:        "App menu",
					OnOpenChange: func(idx int) { openSec = idx },
					OnSelect:     func(sec overlay.MenuBarSection, it overlay.MenuItem) { selected = sec.ID + ":" + it.ID },
				},
			).Size(ui.Hug, ui.Px(28))
		})
	}, uitest.TestRootOpts{Width: 360, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify RoleMenuBar exists.
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		foundBar := false
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleMenuBar {
				foundBar = true
			}
		}
		if !foundBar {
			t.Fatal("expected RoleMenuBar node")
		}
	}

	// Click File (x=35, y=14) -> opens section 0.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 35, Y: 14})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 35, Y: 14, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 35, Y: 14})
	tv.StepFrame(16 * time.Millisecond)
	if openSec != 0 {
		t.Fatalf("openSec=%d, want 0", openSec)
	}

	// Hover Edit (x=105, y=14) while File is open -> immediately switches to section 1!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 105, Y: 14})
	tv.StepFrame(16 * time.Millisecond)
	if openSec != 1 {
		t.Fatalf("hover-switch openSec=%d, want 1", openSec)
	}

	// ArrowLeft inside Edit's menu switches back to File (section 0), ArrowRight skips disabled Help? No, Loops back or goes to File!
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if openSec != 0 {
		t.Fatalf("ArrowLeft in open menuBar menu: openSec=%d, want 0", openSec)
	}

	// Enter activates "New" -> selected="file:new", openSec=-1.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if selected != "file:new" || openSec != -1 {
		t.Fatalf("selected=%q openSec=%d, want file:new, -1", selected, openSec)
	}

	// Roving ArrowRight on closed bar from File skips disabled Help? From File -> Edit; from Edit -> loops to File (skipping disabled Help).
	tv.Focus(secKeys[0])
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !isFocused(tv, secKeys[1]) {
		t.Fatal("expected ArrowRight to focus Edit")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !isFocused(tv, secKeys[0]) {
		t.Fatal("expected ArrowRight from Edit to skip disabled Help and loop to File")
	}
}

func TestMenuStationaryRepeatedToggleWithFrameBetweenDownAndUp(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	items := []overlay.MenuItem{
		{ID: "csv", Kind: overlay.MenuAction, Label: "Export CSV"},
		{ID: "json", Kind: overlay.MenuAction, Label: "Export JSON"},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(300), ui.Px(200)).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, isOpen bool) {
					h.Pos(10, 10).Size(ui.Px(90), ui.Px(30)).Bg(ui.Hex(0x4f46e5))
				},
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(120), ui.Px(26)).Bg(ui.Hex(0xffffff))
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

	// Stationary repeated toggle on trigger with frame rendered between PointerDown and PointerUp.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 22})
	tv.StepFrame(16 * time.Millisecond)
	for i := range 6 {
		want := (i % 2) == 0
		clickHold(40, 22, (i%2)+1)
		if open.Peek() != want {
			t.Fatalf("Menu stationary click %d: open=%v, want %v", i+1, open.Peek(), want)
		}
	}

	// Open -> press down on trigger -> drag off & release outside (OnClick never fires) -> next click must open immediately.
	clickHold(40, 22, 1)
	if !open.Peek() {
		t.Fatal("expected Menu open before drag-off check")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 22, Button: 0, Buttons: 1, Clicks: 1})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 250, Y: 180, Button: 0, Buttons: 1})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 250, Y: 180, Button: 0, Buttons: 0, Clicks: 1})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected Menu closed after press-and-drag-off")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 22})
	tv.StepFrame(16 * time.Millisecond)
	clickHold(40, 22, 1)
	if !open.Peek() {
		t.Fatal("expected Menu to open on next trigger click after drag-off release")
	}

	// Click outside to dismiss, then click trigger -> must open cleanly.
	clickHold(260, 180, 1)
	if open.Peek() {
		t.Fatal("expected outside click to dismiss Menu")
	}
	clickHold(40, 22, 1)
	if !open.Peek() {
		t.Fatal("expected trigger click after outside dismiss to open Menu")
	}
}

func TestMenuBarStationaryRepeatedToggleWithFrameBetweenDownAndUp(t *testing.T) {
	t.Parallel()
	openSec := -1
	sections := []overlay.MenuBarSection{
		{
			ID:    "file",
			Label: "File",
			Items: []overlay.MenuItem{{ID: "new", Kind: overlay.MenuAction, Label: "New"}},
		},
		{
			ID:    "edit",
			Label: "Edit",
			Items: []overlay.MenuItem{{ID: "undo", Kind: overlay.MenuAction, Label: "Undo"}},
		},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(320), ui.Px(220)).Body(func() {
			overlay.MenuBar(c, sections,
				func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
					p.Handle.Size(ui.Px(60), ui.Px(28)).Bg(ui.Hex(0x1e293b))
				},
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(100), ui.Px(24)).Bg(ui.Hex(0xffffff))
				},
				overlay.MenuBarOpts{
					OnOpenChange: func(idx int) { openSec = idx },
				},
			).Size(ui.Px(200), ui.Px(28))
		})
	}, uitest.TestRootOpts{Width: 320, Height: 220, Scale: 1, Backend: "software"})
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

	// Stationary repeated clicks on Section 0 (File at x=30, y=14).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 30, Y: 14})
	tv.StepFrame(16 * time.Millisecond)
	for i := range 6 {
		want := -1
		if i%2 == 0 {
			want = 0
		}
		clickHold(30, 14, (i%2)+1)
		if openSec != want {
			t.Fatalf("MenuBar stationary click %d: openSec=%d, want %d", i+1, openSec, want)
		}
	}

	// Open Section 0, then click directly on Section 1 (x=90, y=14) without prior hover:
	// must dismiss Section 0 on PointerDown and open Section 1 on PointerUp (not swallow it).
	clickHold(30, 14, 1)
	if openSec != 0 {
		t.Fatalf("expected Section 0 open, got %d", openSec)
	}
	clickHold(90, 14, 1)
	if openSec != 1 {
		t.Fatalf("expected Section 1 open when clicked while Section 0 was open, got %d", openSec)
	}
}

func TestEditMenuItems(t *testing.T) {
	t.Parallel()
	var ran []string
	items := overlay.EditMenuItems(
		func(cmd string) bool { return cmd != "cut" },
		func(cmd string) { ran = append(ran, cmd) },
	)
	if len(items) != 4 {
		t.Fatalf("EditMenuItems len = %d, want 4", len(items))
	}
	if !items[0].Disabled || items[1].Disabled || items[2].Disabled || items[3].Disabled {
		t.Fatalf("unexpected disabled states: %+v", items)
	}
	if items[0].ID != "cut" || items[1].ID != "copy" || items[2].ID != "paste" || items[3].ID != "selectAll" {
		t.Fatalf("unexpected item IDs: %+v", items)
	}
	items[2].OnSelect()
	items[3].OnSelect()
	if len(ran) != 2 || ran[0] != "paste" || ran[1] != "selectAll" {
		t.Fatalf("ran = %v, want [paste selectAll]", ran)
	}
}

func TestContextMenuNonFocusableAndItemID(t *testing.T) {
	t.Parallel()
	var targetKey, otherKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Fill, ui.Fill).Body(func() {
			otherKey = ui.Box(c).Size(ui.Px(120), ui.Px(30)).Focusable().Key()
			overlay.ContextMenu(c,
				[]overlay.MenuItem{{ID: "action-one", Kind: overlay.MenuAction, Label: "One"}},
				func(c *ui.Ctx, h ui.Node) {
					targetKey = h.Key()
					h.Size(ui.Px(200), ui.Px(120))
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Fill, ui.Px(26)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.ContextMenuOpts{
					NonFocusable: true,
				},
			)
		})
	}, uitest.TestRootOpts{Width: 240, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tv.Focus(otherKey)
	// Clicking non-focusable ContextMenu target does not steal focus.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 60})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 60, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 40, Y: 60, Button: 0})
	if isFocused(tv, targetKey) {
		t.Fatal("non-focusable ContextMenu target must not become focused")
	}

	// Right-click opens menu with TestID propagated from MenuItem.ID.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 60, Button: input.ButtonSecondary, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 40, Y: 60, Button: input.ButtonSecondary})
	tv.Settle(30)
	if _, ok := tv.FindByTestID("action-one"); !ok {
		t.Fatal("expected menu item with TestID action-one")
	}
}

func TestContextMenuPreservedWhenTargetSetsInput(t *testing.T) {
	t.Parallel()
	targetDowns := 0
	items := []overlay.MenuItem{
		{ID: "preserved-item", Label: "Preserved Item"},
	}
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.ContextMenu(c, items, func(c *ui.Ctx, h ui.Node) {
				h.Size(ui.Px(160), ui.Px(80)).
					Input(ui.Input{
						OnPointerDown: func(ev *ui.InputEvent) {
							targetDowns++
						},
					}).
					Body(func() { ui.Text(c, "Target", text.Style{Size: 13}) })
			}, func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, st overlay.MenuRenderItemState) {
				h.Size(ui.Px(120), ui.Px(24)).Body(func() { ui.Text(c, it.Label, text.Style{Size: 13}) })
			}, overlay.ContextMenuOpts{Label: "TargetMenu"})
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tv.RightClickAt(40, 40)
	tv.Settle(30)
	if targetDowns != 1 {
		t.Fatalf("targetDowns = %d, want 1", targetDowns)
	}
	if _, ok := tv.FindByTestID("preserved-item"); !ok {
		t.Fatal("expected ContextMenu item to open even though renderTarget called h.Input")
	}
}

func TestContextMenuOnNativeOpenInterceptAndFallback(t *testing.T) {
	t.Parallel()
	intercept := true
	nativeCalls := 0
	var gotX, gotY float32
	items := []overlay.MenuItem{
		{ID: "native-fallback", Label: "Fallback Item"},
	}
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.ContextMenu(c, items, func(c *ui.Ctx, h ui.Node) {
				h.Size(ui.Px(160), ui.Px(80)).Body(func() { ui.Text(c, "Target", text.Style{Size: 13}) })
			}, func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, st overlay.MenuRenderItemState) {
				h.Size(ui.Px(120), ui.Px(24)).Body(func() { ui.Text(c, it.Label, text.Style{Size: 13}) })
			}, overlay.ContextMenuOpts{
				Label: "NativeMenu",
				OnNativeOpen: func(x, y float32) bool {
					nativeCalls++
					gotX, gotY = x, y
					return intercept
				},
			})
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Returning true from OnNativeOpen intercepts and prevents drawn portal from opening.
	tv.RightClickAt(45, 55)
	tv.Settle(10)
	if nativeCalls != 1 || gotX != 45 || gotY != 55 {
		t.Fatalf("nativeCalls=%d pos=(%v,%v), want 1 at (45,55)", nativeCalls, gotX, gotY)
	}
	if _, ok := tv.FindByTestID("native-fallback"); ok {
		t.Fatal("expected drawn menu portal to stay closed when OnNativeOpen returns true")
	}

	// Returning false falls back to the drawn portal cleanly.
	intercept = false
	tv.RightClickAt(45, 55)
	tv.Settle(30)
	if nativeCalls != 2 {
		t.Fatalf("nativeCalls = %d, want 2", nativeCalls)
	}
	if _, ok := tv.FindByTestID("native-fallback"); !ok {
		t.Fatal("expected drawn menu portal fallback when OnNativeOpen returns false")
	}
}

func TestMenuOpenCloseReopenHasNoHookTypeMismatch(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	items := []overlay.MenuItem{
		{ID: "a", Kind: overlay.MenuAction, Label: "First"},
		{ID: "b", Kind: overlay.MenuAction, Label: "Second"},
	}
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(300), ui.Px(200)).Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(10, 10).Size(ui.Px(80), ui.Px(28))
				},
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(100), ui.Px(24)).Body(func() { ui.Text(c, it.Label, text.Style{Size: 13}) })
				},
				overlay.MenuOpts{
					Transition: ui.TransitionSpec{Duration: 100 * time.Millisecond},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	for range 2 {
		open.Set(true)
		tv.Settle(20)
		open.Set(false)
		tv.Settle(20)
	}
	for _, w := range tv.DevWarnings() {
		if w.Kind == "hook_type_mismatch" {
			t.Fatalf("unexpected dev warning %s: %s", w.Kind, w.Message)
		}
	}
}

func TestContextMenuReopensDuringExitTransition(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	picked := 0
	items := []overlay.MenuItem{
		{ID: "one", Kind: overlay.MenuAction, Label: "One", OnSelect: func() { picked++ }},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.ContextMenu(c, items,
				func(c *ui.Ctx, h ui.Node) {
					h.Pos(20, 20).Size(ui.Px(100), ui.Px(40)).Body(func() {
						ui.Text(c, "Target", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(100), ui.Px(24)).Body(func() {
						ui.Text(c, it.Label, text.Style{Size: 13})
					})
				},
				overlay.ContextMenuOpts{
					Open:       open,
					Transition: ui.TransitionSpec{Duration: 200 * time.Millisecond},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	tv.RightClickAt(50, 35)
	if !open.Peek() {
		t.Fatal("first RightClick did not open ContextMenu")
	}
	it, ok := tv.FindByRole(input.RoleMenuItem, "")
	if !ok {
		t.Fatal("expected RoleMenuItem after RightClick")
	}
	tv.Click(it)
	if picked != 1 || open.Peek() {
		t.Fatalf("after select: picked=%d open=%v, want picked=1 open=false", picked, open.Peek())
	}

	// Re-open immediately during the 200ms exit transition.
	tv.StepFrame(16 * time.Millisecond)
	tv.RightClickAt(50, 35)
	if !open.Peek() {
		t.Fatal("RightClick during exit transition failed to reopen ContextMenu")
	}
	if _, ok := tv.FindByRole(input.RoleMenuItem, ""); !ok {
		t.Fatal("expected RoleMenuItem after immediate reopen")
	}
}

func TestMenuSubmenuResetsOnRapidCloseReopen(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	items := []overlay.MenuItem{
		{
			ID:    "export",
			Kind:  overlay.MenuSubmenu,
			Label: "Export",
			Children: []overlay.MenuItem{
				{ID: "csv", Kind: overlay.MenuAction, Label: "CSV"},
			},
		},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(20, 10).Size(ui.Px(90), ui.Px(28)).Body(func() {
						ui.Text(c, "MenuBtn", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Px(100), ui.Px(26)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuOpts{
					Transition: ui.TransitionSpec{Duration: 180 * time.Millisecond},
				},
			)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 320, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	open.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	exp, ok := tv.FindByRole(input.RoleMenuItem, "Export")
	if !ok {
		t.Fatal("expected Export submenu trigger")
	}
	tv.Hover(exp)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := tv.FindByRole(input.RoleMenuItem, "CSV"); !ok {
		t.Fatal("expected CSV submenu item after opening Export")
	}

	// Close and rapidly reopen during exit transition: stale openSub must be reset.
	open.Set(false)
	tv.StepFrame(16 * time.Millisecond)
	open.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if expReopened, ok := tv.FindByRole(input.RoleMenuItem, "Export"); !ok || expReopened.IsExpanded() {
		t.Fatalf("Export submenu remained expanded after close+reopen: ok=%v expanded=%v", ok, expReopened.IsExpanded())
	}
	for range 15 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if _, ok := tv.FindByRole(input.RoleMenuItem, "CSV"); ok {
		t.Fatal("submenu CSV remained open after closing and reopening menu")
	}
}

func TestMenuPaletteLeftRightArrowAndEnterSpaceSelection(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	var picked []string
	var lastPaletteIdx int
	items := []overlay.MenuItem{
		{ID: "rename", Label: "Rename"},
		{
			ID:    "color",
			Kind:  overlay.MenuPalette,
			Label: "Color",
			Children: []overlay.MenuItem{
				{ID: "red", Kind: overlay.MenuRadio, Label: "Red", Swatch: ui.Hex(0xEF4444), OnSelect: func() { picked = append(picked, "red") }},
				{ID: "disabled-gold", Kind: overlay.MenuRadio, Label: "Gold", Disabled: true, Swatch: ui.Hex(0xF59E0B), OnSelect: func() { picked = append(picked, "gold") }},
				{ID: "blue", Kind: overlay.MenuRadio, Label: "Blue", Checked: true, Swatch: ui.Hex(0x3B82F6), OnSelect: func() { picked = append(picked, "blue") }},
				{ID: "green", Kind: overlay.MenuRadio, Label: "Green", Swatch: ui.Hex(0x10B981), OnSelect: func() { picked = append(picked, "green") }},
			},
		},
		{ID: "delete", Label: "Delete"},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.Menu(c, open, items,
				func(c *ui.Ctx, h ui.Node, _ bool) {
					h.Pos(10, 10).Size(ui.Px(80), ui.Px(28)).Body(func() {
						ui.Text(c, "Menu", text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
					if item.Kind == overlay.MenuPalette {
						lastPaletteIdx = st.PaletteIndex
					}
					h.Size(ui.Px(140), ui.Px(26)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuOpts{
					OnSelect: func(it overlay.MenuItem) { picked = append(picked, "menu:"+it.ID) },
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

	// Hover Color palette row -> initializes PaletteIndex to checked swatch (index 2: Blue).
	colorRow, ok := tv.FindByRole(input.RoleMenuItem, "Color")
	if !ok {
		t.Fatal("expected Color palette row")
	}
	tv.Hover(colorRow)
	tv.StepFrame(16 * time.Millisecond)
	if lastPaletteIdx != 2 {
		t.Fatalf("initial PaletteIndex = %d, want 2 (checked Blue)", lastPaletteIdx)
	}

	// ArrowRight -> Green (3), ArrowRight wraps -> Red (0), ArrowRight skips disabled Gold (1) -> Blue (2).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if lastPaletteIdx != 3 {
		t.Fatalf("after Right, PaletteIndex = %d, want 3 (Green)", lastPaletteIdx)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if lastPaletteIdx != 0 {
		t.Fatalf("after wrap Right, PaletteIndex = %d, want 0 (Red)", lastPaletteIdx)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if lastPaletteIdx != 2 {
		t.Fatalf("after Right skipping disabled Gold, PaletteIndex = %d, want 2 (Blue)", lastPaletteIdx)
	}

	// ArrowLeft skips disabled Gold (1) -> Red (0), Enter selects Red and closes menu.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if lastPaletteIdx != 0 {
		t.Fatalf("after Left skipping disabled Gold, PaletteIndex = %d, want 0 (Red)", lastPaletteIdx)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected Enter on palette swatch to close menu")
	}
	if len(picked) != 2 || picked[0] != "red" || picked[1] != "menu:red" {
		t.Fatalf("picked after Enter = %v, want [red menu:red]", picked)
	}

	// Reopen, move down to Color, Right to Green, Space selects Green.
	picked = nil
	open.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	colorRow, ok = tv.FindByRole(input.RoleMenuItem, "Color")
	if !ok {
		t.Fatal("expected Color palette row on reopen")
	}
	tv.Hover(colorRow)
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv.StepFrame(16 * time.Millisecond)
	if open.Peek() {
		t.Fatal("expected Space on palette swatch to close menu")
	}
	if len(picked) != 2 || picked[0] != "green" || picked[1] != "menu:green" {
		t.Fatalf("picked after Space = %v, want [green menu:green]", picked)
	}
}

func TestMenuBarHoverSwitchQuietFocusAndKeyboardVisibleFocus(t *testing.T) {
	t.Parallel()
	openSec := -1
	var secRefs [2]*ui.Ref
	sections := []overlay.MenuBarSection{
		{ID: "file", Label: "File", Items: []overlay.MenuItem{
			{ID: "new", Kind: overlay.MenuAction, Label: "New"},
		}},
		{ID: "edit", Label: "Edit", Items: []overlay.MenuItem{
			{ID: "undo", Kind: overlay.MenuAction, Label: "Undo"},
		}},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.MenuBar(c, sections,
				func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
					secRefs[p.Index] = ui.Use[ui.Ref](c)
					p.Handle.Ref(secRefs[p.Index]).Size(ui.Px(70), ui.Px(28)).Body(func() {
						ui.Text(c, p.Section.Label, text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, _ overlay.MenuRenderItemState) {
					h.Size(ui.Fill, ui.Px(26)).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				overlay.MenuBarOpts{
					Label:        "App menu",
					OnOpenChange: func(idx int) { openSec = idx },
				},
			).Size(ui.Hug, ui.Px(28))
		})
	}, uitest.TestRootOpts{Width: 320, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Click File (x=35, y=14) -> opens section 0 without keyboard focus ring.
	tv.ClickAt(35, 14)
	if openSec != 0 {
		t.Fatalf("openSec = %d, want 0", openSec)
	}
	if secRefs[0].IsFocusVisible(nil) {
		t.Fatal("clicking MenuBar section flashed keyboard focus ring")
	}

	// Hover Edit (x=105, y=14) while File is open -> switches to section 1 quietly.
	tv.MoveTo(105, 14)
	if openSec != 1 {
		t.Fatalf("hover-switch openSec = %d, want 1", openSec)
	}
	if secRefs[1].IsFocusVisible(nil) {
		t.Fatal("hover-switching MenuBar section flashed keyboard focus ring")
	}

	// Close menu and navigate triggers via keyboard ArrowRight -> FocusVisible == true.
	tv.PressKey(input.KeyEscape)
	if openSec != -1 {
		t.Fatalf("Escape did not close MenuBar menu: openSec=%d", openSec)
	}
	secRefs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyRight)
	if !secRefs[1].IsFocused(nil) || !secRefs[1].IsFocusVisible(nil) {
		t.Fatalf("ArrowRight on MenuBar: focused=%v visible=%v, want true/true",
			secRefs[1].IsFocused(nil), secRefs[1].IsFocusVisible(nil))
	}
	tv.AssertNoDevWarnings(t)
}
