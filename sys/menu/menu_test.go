package menu

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"strings"
	"sync"
	"testing"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

func menuLabels(items []*MenuItem) string {
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	return strings.Join(labels, ",")
}

// TestMenuInsert puts an item where requested, clamped to the menu's ends,
// finds it by ID, and updates an already-attached menu.
func TestMenuInsert(t *testing.T) {
	m := NewMenu([]*MenuItem{
		{ID: "a", Label: "A"},
		{ID: "b", Label: "B"},
	})
	m.Insert(1, &MenuItem{ID: "c", Label: "C"})
	if got := menuLabels(m.Items()); got != "A,C,B" {
		t.Fatalf("after the insert the menu is %q", got)
	}
	m.Insert(-1, &MenuItem{ID: "first", Label: "First"})
	m.Insert(99, &MenuItem{ID: "last", Label: "Last"})
	if got := menuLabels(m.Items()); got != "First,A,C,B,Last" {
		t.Fatalf("out-of-range inserts gave %q", got)
	}
	if m.ItemByID("c") == nil {
		t.Fatal("the inserted item is not found by ID")
	}

	w, fw := testWindow(t, etch.WindowOptions{})
	SetWindowMenu(w, m)
	if WindowMenu(w) != m {
		t.Fatal("WindowMenu did not return the attached menu")
	}
	m.Insert(0, &MenuItem{ID: "top", Label: "Top"})
	// The menu is installed again on the main thread, before this runs.
	// Read it there but check it here: t.Fatal on the main thread would end
	// the event loop's goroutine and hang the tests after this one.
	got := host.OnMainValue(fw.Menu)
	if got == nil || len(got.Items) != 6 || got.Items[0].Label != "Top" {
		t.Fatalf("the window's menu was not shown again: %+v", got)
	}

	SetWindowMenu(w, nil)
	if WindowMenu(w) != nil {
		t.Fatal("SetWindowMenu(w, nil) did not clear WindowMenu")
	}
}

// TestMenuItemState verifies that item setters update item state and propagate
// changes to the backend.
func TestMenuItemState(t *testing.T) {
	m := NewMenu([]*MenuItem{{ID: "act", Label: "Act", Accelerator: "CmdOrCtrl+A"}})
	act := m.ItemByID("act")
	if !act.IsEnabled() || !act.IsVisible() {
		t.Fatal("the item starts disabled or hidden")
	}

	act.SetVisible(false)
	if act.IsVisible() {
		t.Fatal("the item is still visible")
	}
	act.SetEnabled(false)
	act.SetAccelerator("CmdOrCtrl+B")
	act.SetLabel("Do")
	host.OnMain(func() {}) // the updates reach the backend on the main thread
	updates := fb.MenuUpdates()
	last := updates[len(updates)-1]
	if last.ID != act.uid || last.Visible || last.Enabled ||
		last.Accelerator != "CmdOrCtrl+B" || last.Label != "Do" {
		t.Fatalf("the setters did not reach the backend: %+v", last)
	}

	act.SetVisible(true)
	if !act.IsVisible() {
		t.Fatal("the item did not come back")
	}
	if act.IsEnabled() {
		t.Fatal("the item came back enabled")
	}
}

// TestMenuItemRadio checks that SetChecked on a radio item unchecks siblings in
// the group and reaches the backend, while a checkbox toggles independently.
func TestMenuItemRadio(t *testing.T) {
	m := NewMenu([]*MenuItem{
		{Label: "View", Submenu: []*MenuItem{
			{ID: "grid", Label: "Grid", Type: MenuItemCheckbox},
			{ID: "small", Label: "Small", Type: MenuItemRadio, Checked: true},
			{ID: "large", Label: "Large", Type: MenuItemRadio},
		}},
	})
	grid, small, large := m.ItemByID("grid"), m.ItemByID("small"), m.ItemByID("large")
	if !small.IsChecked() || large.IsChecked() || grid.IsChecked() {
		t.Fatal("the menu starts checked wrong")
	}
	large.SetChecked(true)
	if !large.IsChecked() || small.IsChecked() {
		t.Fatal("the radio group did not move")
	}
	small.SetChecked(true)
	if !small.IsChecked() || large.IsChecked() {
		t.Fatal("the radio group did not move back")
	}
	grid.SetChecked(true)
	if !grid.IsChecked() {
		t.Fatal("the checkbox did not check")
	}

	host.OnMain(func() {}) // the updates reach the backend on the main thread
	var checked, sibling *driver.MenuItem
	for _, u := range fb.MenuUpdates() {
		if u.ID == small.uid {
			checked = u
		}
		if u.ID == large.uid {
			sibling = u
		}
	}
	if checked == nil || !checked.Checked {
		t.Fatalf("the checked radio did not reach the backend: %+v", checked)
	}
	if sibling == nil || sibling.Checked {
		t.Fatalf("the sibling radio did not reach the backend: %+v", sibling)
	}
}

func TestMenuRolesAndState(t *testing.T) {
	var clicks []string
	var mu sync.Mutex
	click := func(item *MenuItem, win *etch.Window) {
		mu.Lock()
		clicks = append(clicks, item.ID)
		mu.Unlock()
	}
	menu := NewMenu([]*MenuItem{
		{Label: "File", Submenu: []*MenuItem{
			{ID: "new", Label: "New", Accelerator: "CmdOrCtrl+N", Click: click},
			Separator(),
			{Role: RoleQuit},
		}},
		{Label: "View", Submenu: []*MenuItem{
			{ID: "grid", Label: "Grid", Type: MenuItemCheckbox, Click: click},
			{ID: "small", Label: "Small", Type: MenuItemRadio, Checked: true},
			{ID: "large", Label: "Large", Type: MenuItemRadio},
		}},
		{Role: RoleEditMenu},
	})
	snap := menu.snapshot()
	if snap.Items[0].Type != driver.MenuItemSubmenu || snap.Items[0].Submenu.Items[1].Type != driver.MenuItemSeparator {
		t.Errorf("types not inferred: %+v", snap.Items[0])
	}
	quit := snap.Items[0].Submenu.Items[2]
	if !strings.HasPrefix(quit.Label, "Quit") && quit.Label != "Exit" {
		t.Errorf("quit label = %q", quit.Label)
	}
	edit := snap.Items[2]
	if edit.Label != "Edit" || len(edit.Submenu.Items) < 6 || edit.Submenu.Items[0].Accelerator != "CmdOrCtrl+Z" {
		t.Errorf("edit menu not expanded: %+v", edit)
	}

	grid := menu.ItemByID("grid")
	small, large := menu.ItemByID("small"), menu.ItemByID("large")
	host.OnMain(func() { fb.ClickMenuItem(grid.uid) })
	if !grid.IsChecked() {
		t.Error("checkbox not toggled")
	}
	host.OnMain(func() { fb.ClickMenuItem(large.uid) })
	if !large.IsChecked() || small.IsChecked() {
		t.Error("radio group not exclusive")
	}
	host.OnMain(func() { fb.ClickMenuItem(menu.ItemByID("new").uid) })
	mu.Lock()
	if strings.Join(clicks, ",") != "grid,new" {
		t.Errorf("clicks = %v", clicks)
	}
	mu.Unlock()

	menu.ItemByID("new").SetEnabled(false)
	host.OnMain(func() {}) // the update reaches the backend on the main thread
	updates := fb.MenuUpdates()
	last := updates[len(updates)-1]
	if last.ID != menu.ItemByID("new").uid || last.Enabled {
		t.Errorf("SetEnabled not propagated: %+v", last)
	}
}

func TestMenuBadge(t *testing.T) {
	menu := NewMenu([]*MenuItem{{
		ID: "node", Label: "Node", Badge: "120 ms", BadgeAlign: BadgeAlignLeft,
		BadgeShape: BadgeShapePill, BadgeColor: "#34c759", BadgeTextColor: "#fff",
	}})
	snap := menu.snapshot()
	if got := snap.Items[0].Badge; got != "120 ms" {
		t.Fatalf("badge = %q", got)
	}
	if got := snap.Items[0].BadgeAlign; got != driver.BadgeAlignLeft {
		t.Fatalf("badge align = %q", got)
	}
	if pill := snap.Items[0]; pill.BadgeShape != driver.BadgeShapePill || pill.BadgeColor == nil ||
		*pill.BadgeColor != (driver.Color{R: 0x34, G: 0xc7, B: 0x59, A: 255}) ||
		pill.BadgeTextColor == nil || *pill.BadgeTextColor != (driver.Color{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("badge pill = %+v", pill)
	}
	item := menu.ItemByID("node")
	item.SetBadge("1.2s")
	item.SetBadgeAlign(BadgeAlignCenter)
	item.SetBadgeShape("")
	item.SetBadgeColor("")
	item.SetBadgeTextColor("#000")
	host.OnMain(func() {}) // the updates reach the backend on the main thread
	updates := fb.MenuUpdates()
	last := updates[len(updates)-1]
	if last.ID != item.uid || last.Badge != "1.2s" || last.BadgeAlign != driver.BadgeAlignCenter ||
		last.BadgeShape != "" || last.BadgeColor != nil ||
		last.BadgeTextColor == nil || *last.BadgeTextColor != (driver.Color{R: 0, G: 0, B: 0, A: 255}) {
		t.Errorf("badge updates not propagated: %+v", last)
	}
}

func TestMenuKeepOpen(t *testing.T) {
	t.Parallel()
	menu := NewMenu([]*MenuItem{{ID: "node", Label: "Node", KeepOpen: true}})
	if !menu.snapshot().Items[0].KeepOpen {
		t.Error("KeepOpen lost in the snapshot")
	}
}

func TestDefaultMenu(t *testing.T) {
	m := fb.AppMenu()
	if runtime.GOOS != "darwin" {
		if m != nil {
			t.Error("no default menu expected outside macOS")
		}
		return
	}
	if m == nil || len(m.Items) != 5 || m.Items[0].Label != "EtchTest" {
		t.Fatalf("default menu: %+v", m)
	}
}

func TestAppMenuAndPopup(t *testing.T) {
	prev := AppMenu()
	t.Cleanup(func() { SetAppMenu(prev) })

	custom := NewMenu([]*MenuItem{{ID: "custom", Label: "Custom"}})
	SetAppMenu(custom)
	if AppMenu() != custom {
		t.Fatal("AppMenu did not return custom menu")
	}
	if snap := fb.AppMenu(); snap == nil || len(snap.Items) != 1 || snap.Items[0].Label != "Custom" {
		t.Fatalf("backend AppMenu = %+v", snap)
	}

	w, _ := testWindow(t, etch.WindowOptions{Hidden: true})
	before := len(fb.Popups())
	custom.Popup(w)
	custom.PopupAt(w, 12, 34)
	popups := fb.Popups()[before:]
	if len(popups) != 2 || popups[0].Pos != nil || popups[1].Pos == nil || *popups[1].Pos != (driver.Point{X: 12, Y: 34}) {
		t.Fatalf("Popups = %+v", popups)
	}
}

func TestWindowMenuActivation(t *testing.T) {
	w, fw := testWindow(t, etch.WindowOptions{Hidden: true})
	other, otherNative := testWindow(t, etch.WindowOptions{Hidden: true})
	other.Focus()
	var clicked *etch.Window
	var checked, minimized bool
	clicks := 0
	menu := NewMenu([]*MenuItem{{Label: "Window", Submenu: []*MenuItem{
		{ID: "small", Label: "Small", Type: MenuItemRadio, Checked: true},
		{ID: "min", Label: "Minimize", Type: MenuItemRadio, Role: RoleMinimize, Click: func(it *MenuItem, win *etch.Window) {
			clicked, checked = win, it.IsChecked()
			if win != nil {
				minimized = win.IsMinimized()
			}
			clicks++
		}},
	}}})
	SetWindowMenu(w, menu)
	item := menu.ItemByID("min")
	host.OnMain(func() { fw.ClickMenuItem(item.uid) })
	if clicked != w || !checked || !minimized || menu.ItemByID("small").IsChecked() {
		t.Errorf("click = (%v, checked %v, minimized %v), want the menu's window after its state and role changed", clicked, checked, minimized)
	}
	if other.IsMinimized() {
		t.Error("the role changed the focused window instead of the menu's window")
	}
	if etch.FocusedWindow() != other {
		t.Error("choosing a menu item changed window focus")
	}

	// A submenu taking focus clears FocusedWindow; its owner still applies.
	host.OnMain(otherNative.Blur)
	if etch.FocusedWindow() != nil {
		t.Fatal("a window still has focus")
	}
	host.OnMain(func() { fw.ClickMenuItem(item.uid) })
	if clicked != w || !minimized {
		t.Errorf("click without focus = (%v, minimized %v), want the menu's window", clicked, minimized)
	}

	// Application and tray menus without a window use the focused window.
	other.Focus()
	host.OnMain(func() { fb.ClickMenuItem(item.uid) })
	if clicked != other || !other.IsMinimized() {
		t.Errorf("application click = (%v, minimized %v), want the focused window", clicked, other.IsMinimized())
	}
	host.OnMain(otherNative.Blur)
	host.OnMain(func() { fb.ClickMenuItem(item.uid) })
	if clicked != nil {
		t.Error("a menu without a window supplied one while none had focus")
	}

	w.Destroy()
	if WindowMenu(w) != nil {
		t.Error("destroyed window still had a menu tracked in windowMenus")
	}
	before := clicks
	host.OnMain(func() { fw.ClickMenuItem(item.uid) })
	if clicks != before {
		t.Error("a destroyed window still delivered a menu click")
	}
}

func TestContentPopupMenu(t *testing.T) {
	badge := driver.Color{R: 12, G: 34, B: 56, A: 255}
	swatch := driver.Color{R: 90, G: 80, B: 70, A: 255}
	m := &driver.Menu{
		Items: []*driver.MenuItem{
			{ID: 41, Label: "Copy", Enabled: true, Visible: true, BadgeColor: &badge, Swatch: &swatch},
			{Type: driver.MenuItemSeparator, Visible: true},
			{
				ID: 99, Label: "More", Type: driver.MenuItemSubmenu, Enabled: true, Visible: true,
				Submenu: &driver.Menu{
					Items: []*driver.MenuItem{
						{ID: 42, Label: "Inspect", Enabled: true, Visible: true},
					},
				},
			},
		},
	}
	var got []int
	snap := snapshotPopupMenu(m, func(id int) { got = append(got, id) })
	if snap.Items[0].BadgeColor == nil || *snap.Items[0].BadgeColor != badge || snap.Items[0].Swatch == nil || *snap.Items[0].Swatch != swatch {
		t.Fatalf("popup colors = (%v, %v), want (%v, %v)", snap.Items[0].BadgeColor, snap.Items[0].Swatch, badge, swatch)
	}
	host.OnMain(func() {
		fb.ClickMenuItem(snap.Items[0].ID)
		fb.ClickMenuItem(snap.Items[2].Submenu.Items[0].ID)
	})
	if len(got) != 2 || got[0] != 41 || got[1] != 42 {
		t.Fatalf("popup clicks = %v, want [41 42]", got)
	}
}

func TestContentPopupMenuPaletteSwatches(t *testing.T) {
	var clicked []int
	m := NewMenu([]*MenuItem{
		{ID: "rename", Label: "Rename"},
		{
			ID:      "color",
			Label:   "Color",
			Palette: true,
			Submenu: []*MenuItem{
				{ID: "red", Label: "Red", Type: MenuItemRadio, Swatch: "#ef4444", Checked: true, Click: func(*MenuItem, *etch.Window) { clicked = append(clicked, 1) }},
				{ID: "blue", Label: "Blue", Type: MenuItemRadio, Swatch: "#3b82f6", Click: func(*MenuItem, *etch.Window) { clicked = append(clicked, 2) }},
			},
		},
	})
	rawSnap := m.snapshot()
	pal := rawSnap.Items[1]
	if pal.Submenu == nil || !pal.Submenu.Palette {
		t.Fatalf("palette submenu = %+v, want Palette=true", pal.Submenu)
	}
	if sw := pal.Submenu.Items[0]; sw.Swatch == nil || sw.Icon == nil || len(sw.Icon.PNG) == 0 {
		t.Fatalf("expected swatch color and fallback SwatchIcon on %+v", sw)
	}
	// Clear Type to MenuItemNormal on a raw driver palette item to verify
	// clonePopupMenuLocked still recurses whenever Submenu != nil.
	pal.Type = driver.MenuItemNormal
	var chosenIDs []int
	popupSnap := snapshotPopupMenu(rawSnap, func(origID int) {
		chosenIDs = append(chosenIDs, origID)
		menuItemClicked(origID, nil)
	})
	sw0 := popupSnap.Items[1].Submenu.Items[0]
	sw1 := popupSnap.Items[1].Submenu.Items[1]
	host.OnMain(func() {
		fb.ClickMenuItem(sw0.ID)
		fb.ClickMenuItem(sw1.ID)
	})
	if len(chosenIDs) != 2 || len(clicked) != 2 || clicked[0] != 1 || clicked[1] != 2 {
		t.Fatalf("palette popup click mismatch: chosen=%v clicked=%v", chosenIDs, clicked)
	}
}

func TestMenuRelabelOnLocaleChange(t *testing.T) {
	origLocale := host.LocaleCurrent
	loc := "en"
	host.LocaleCurrent = func() string { return loc }
	t.Cleanup(func() {
		host.LocaleCurrent = origLocale
		refreshMenus()
	})

	m := NewMenu([]*MenuItem{{ID: "copy", Role: RoleCopy}})
	if got := m.ItemByID("copy").Label; got != "Copy" {
		t.Fatalf("initial Copy label = %q", got)
	}
	loc = "ja"
	host.RefreshMenus()
	if got := m.ItemByID("copy").Label; got != "コピー" {
		t.Errorf("relabeled Copy label = %q, want コピー", got)
	}
}

func TestMenuNilSafetyAndLockedGetters(t *testing.T) {
	m := NewMenu([]*MenuItem{nil, {ID: "a", Label: "Alpha", Subtitle: "Sub", Badge: "3", Submenu: []*MenuItem{nil, {ID: "c", Label: "Child"}}}})
	m.Append(nil, &MenuItem{ID: "b", Label: "Beta"})
	m.Insert(0, nil)
	m.Insert(1, &MenuItem{ID: "mid", Label: "Mid"})
	if got := len(m.Items()); got != 3 {
		t.Fatalf("len(Items) = %d, want 3", got)
	}
	it := m.ItemByID("a")
	if it.GetLabel() != "Alpha" || it.GetSubtitle() != "Sub" || it.GetBadge() != "3" {
		t.Errorf("getters = (%q, %q, %q)", it.GetLabel(), it.GetSubtitle(), it.GetBadge())
	}
	it.SetLabel("Alpha2")
	it.SetSubtitle("Sub2")
	it.SetBadge("4")
	if it.GetLabel() != "Alpha2" || it.GetSubtitle() != "Sub2" || it.GetBadge() != "4" {
		t.Errorf("updated getters = (%q, %q, %q)", it.GetLabel(), it.GetSubtitle(), it.GetBadge())
	}
	var nilItem *MenuItem
	if nilItem.GetLabel() != "" || nilItem.GetSubtitle() != "" || nilItem.GetBadge() != "" {
		t.Error("nil MenuItem getters should return empty strings")
	}
	var nilMenu *Menu
	nilMenu.Append(&MenuItem{Label: "x"})
	nilMenu.Insert(0, &MenuItem{Label: "x"})
	nilMenu.Remove("x")
	nilMenu.Popup(nil)
	nilMenu.PopupAt(nil, 0, 0)
	if nilMenu.Items() != nil || nilMenu.ItemByID("x") != nil {
		t.Error("nil Menu queries should return nil")
	}
}

func TestMenuCapabilityProbes(t *testing.T) {
	t.Cleanup(func() {
		host.OnMain(func() { fb.UnsupportedCaps = 0 })
	})
	if !AppMenuSupported() || !WindowMenuSupported() {
		t.Fatalf("with CapAll: AppMenuSupported=%v WindowMenuSupported=%v, want true/true",
			AppMenuSupported(), WindowMenuSupported())
	}
	host.OnMain(func() { fb.UnsupportedCaps = driver.CapWindowMenu })
	if !AppMenuSupported() || WindowMenuSupported() {
		t.Fatalf("with CapWindowMenu disabled: AppMenuSupported=%v WindowMenuSupported=%v, want true/false",
			AppMenuSupported(), WindowMenuSupported())
	}
	host.OnMain(func() { fb.UnsupportedCaps = driver.CapAppMenu | driver.CapWindowMenu })
	if AppMenuSupported() || WindowMenuSupported() {
		t.Fatalf("with both disabled: AppMenuSupported=%v WindowMenuSupported=%v, want false/false",
			AppMenuSupported(), WindowMenuSupported())
	}
}

func TestAllMenuRolesHaveDefaults(t *testing.T) {
	t.Parallel()
	roles := []MenuRole{
		RoleUndo, RoleRedo, RoleCut, RoleCopy, RolePaste, RolePasteAndMatchStyle,
		RoleDelete, RoleSelectAll, RoleToggleFullScreen, RoleMinimize, RoleZoom,
		RoleClose, RoleOpenRecent, RoleQuit, RoleAbout, RoleHide, RoleHideOthers,
		RoleUnhide, RoleFront, RoleServices, RoleStartSpeaking, RoleStopSpeaking,
		RoleWindow, RoleHelp, RoleAppMenu, RoleFileMenu, RoleEditMenu,
		RoleViewMenu, RoleWindowMenu,
	}
	for _, r := range roles {
		m := NewMenu([]*MenuItem{{Role: r}})
		it := m.Items()[0]
		if it.Label == "" {
			t.Errorf("role %q produced empty label", r)
		}
	}
}

func decodeMenuIconPNG(t *testing.T, ic *MenuIcon) (*image.NRGBA, bool) {
	t.Helper()
	if ic == nil || ic.p == nil {
		t.Fatal("MenuIcon is nil")
	}
	snap := NewMenu([]*MenuItem{{Label: "X", Icon: ic}}).snapshot()
	if snap == nil || len(snap.Items) != 1 || snap.Items[0].Icon == nil {
		t.Fatalf("Menu snapshot missing icon: %+v", snap)
	}
	drvIcon := snap.Items[0].Icon
	decoded, err := png.Decode(bytes.NewReader(drvIcon.PNG))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	nrgba, ok := decoded.(*image.NRGBA)
	if !ok {
		b := decoded.Bounds()
		nrgba = image.NewNRGBA(b)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				nrgba.Set(x, y, color.NRGBAModel.Convert(decoded.At(x, y)))
			}
		}
	}
	return nrgba, drvIcon.Template
}

func TestNewMenuIconSVG(t *testing.T) {
	t.Parallel()

	for _, bad := range [][]byte{
		nil,
		{},
		[]byte("not svg"),
		[]byte("<html><body/></html>"),
		[]byte("<svg><rect"),
	} {
		if ic, err := NewMenuIconSVG(bad, true); err == nil || ic != nil {
			t.Fatalf("NewMenuIconSVG(%q) = (%v, %v), want error", bad, ic, err)
		}
	}

	leftBox := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="1" y="1" width="5" height="5" fill="#dc3c50"/></svg>`)
	rightBox := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="10" y="10" width="5" height="5" fill="#dc3c50"/></svg>`)
	lucideStroke := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4 4h16v16H4z"/></svg>`)
	gradSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#ff0000"/><stop offset="1" stop-color="#0000ff"/></linearGradient></defs><rect x="2" y="2" width="12" height="12" fill="url(#g)"/></svg>`)

	// Template mode overrides explicit colors to opaque black while preserving alpha.
	ic1, err := NewMenuIconSVG(leftBox, true)
	if err != nil {
		t.Fatalf("NewMenuIconSVG(leftBox, template=true): %v", err)
	}
	img1, tmpl1 := decodeMenuIconPNG(t, ic1)
	if !tmpl1 || img1.Bounds().Dx() != 32 || img1.Bounds().Dy() != 32 {
		t.Fatalf("img1 bounds=%v template=%v, want 32x32 template=true", img1.Bounds(), tmpl1)
	}
	if px := img1.NRGBAAt(7, 7); px.A < 240 || px.R != 0 || px.G != 0 || px.B != 0 {
		t.Fatalf("template icon pixel (7,7) = %+v, want opaque black", px)
	}
	if px := img1.NRGBAAt(25, 25); px.A != 0 {
		t.Fatalf("template icon corner pixel (25,25) = %+v, want transparent", px)
	}

	// Non-template mode keeps SVG colors and shows zero bleed from previous rasterization.
	ic2, err := NewMenuIconSVG(rightBox, false)
	if err != nil {
		t.Fatalf("NewMenuIconSVG(rightBox, template=false): %v", err)
	}
	img2, tmpl2 := decodeMenuIconPNG(t, ic2)
	if tmpl2 {
		t.Fatal("color icon should have Template=false")
	}
	if px := img2.NRGBAAt(25, 25); px.A < 240 || px.R < 200 || px.G > 80 || px.B > 100 {
		t.Fatalf("color icon pixel (25,25) = %+v, want red fill", px)
	}
	if px := img2.NRGBAAt(7, 7); px.A != 0 {
		t.Fatalf("previous icon bled into (7,7): %+v", px)
	}

	// Deduplication: identical SVG + template flag shares the underlying *driver.MenuIcon,
	// whereas different template flags produce distinct *driver.MenuIcon entries.
	ic1Again, err := NewMenuIconSVG(leftBox, true)
	if err != nil {
		t.Fatalf("NewMenuIconSVG(leftBox, true) repeat: %v", err)
	}
	if ic1Again.p != ic1.p {
		t.Fatal("repeated NewMenuIconSVG did not share underlying *driver.MenuIcon")
	}
	ic1Color, err := NewMenuIconSVG(leftBox, false)
	if err != nil {
		t.Fatalf("NewMenuIconSVG(leftBox, false): %v", err)
	}
	if ic1Color.p == ic1.p {
		t.Fatal("template=false and template=true unexpectedly shared *driver.MenuIcon")
	}

	// Stroke-only Lucide-style icon: opaque stroke pixels with transparent interior & exterior.
	ic3, err := NewMenuIconSVG(lucideStroke, true)
	if err != nil {
		t.Fatalf("NewMenuIconSVG(lucideStroke): %v", err)
	}
	img3, tmpl3 := decodeMenuIconPNG(t, ic3)
	if !tmpl3 {
		t.Fatal("lucideStroke template icon should have Template=true")
	}
	if px := img3.NRGBAAt(16, 16); px.A != 0 {
		t.Fatalf("stroke-only icon interior (16,16) = %+v, want transparent", px)
	}
	if px := img3.NRGBAAt(1, 1); px.A != 0 {
		t.Fatalf("stroke-only icon exterior (1,1) = %+v, want transparent", px)
	}
	strokeOpaque := 0
	for x := 4; x <= 7; x++ {
		if px := img3.NRGBAAt(x, 16); px.A >= 200 && px.R == 0 && px.G == 0 && px.B == 0 {
			strokeOpaque++
		}
	}
	if strokeOpaque == 0 {
		t.Fatal("expected opaque black stroke pixels along left edge of lucideStroke icon")
	}

	// Gradient SVG renders colors when template=false and black mask when template=true.
	icGrad, err := NewMenuIconSVG(gradSVG, false)
	if err != nil {
		t.Fatalf("NewMenuIconSVG(gradSVG, false): %v", err)
	}
	imgGrad, _ := decodeMenuIconPNG(t, icGrad)
	if left, right := imgGrad.NRGBAAt(6, 16), imgGrad.NRGBAAt(25, 16); left.A < 240 || right.A < 240 || left.R <= left.B || right.B <= right.R {
		t.Fatalf("gradient icon pixels left=%+v right=%+v, want red->blue gradient", left, right)
	}

	// Concurrent calls must be race-free.
	var wg sync.WaitGroup
	svgs := [][]byte{leftBox, rightBox, lucideStroke, gradSVG}
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ic, gerr := NewMenuIconSVG(svgs[i%len(svgs)], i%2 == 0)
			if gerr != nil || ic == nil {
				t.Errorf("concurrent NewMenuIconSVG(%d): (%v, %v)", i, ic, gerr)
			}
		}(i)
	}
	wg.Wait()
}
