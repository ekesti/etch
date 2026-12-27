// Package menu builds and manages application menus, window menu bars,
// context/popup menus, and menu item state.
package menu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image/png"
	"runtime"
	"slices"
	"sync"
	"weak"

	"ekesti.dev/etch"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// MenuItemType is the kind of a menu item.
type MenuItemType string

// Menu item kinds. The type is inferred when empty: items with a Submenu are
// submenus, everything else is a normal item.
const (
	MenuItemNormal    MenuItemType = "normal"
	MenuItemSeparator MenuItemType = "separator"
	MenuItemSubmenu   MenuItemType = "submenu"
	MenuItemCheckbox  MenuItemType = "checkbox"
	MenuItemRadio     MenuItemType = "radio"
)

// BadgeAlignment is where an item's badge sits in the column the badges of
// its menu share (macOS).
type BadgeAlignment string

const (
	BadgeAlignLeft   BadgeAlignment = "left"
	BadgeAlignCenter BadgeAlignment = "center"
	BadgeAlignRight  BadgeAlignment = "right" // the default
)

// BadgeShape is the background behind a badge.
type BadgeShape string

const (
	BadgeShapeSquare  BadgeShape = "square"
	BadgeShapeRounded BadgeShape = "rounded"
	BadgeShapePill    BadgeShape = "pill"
)

// MenuRole gives a menu item a predefined behavior, label and accelerator.
type MenuRole string

// Menu roles. Roles marked (macOS) are hidden on other platforms.
const (
	RoleUndo               MenuRole = "undo"
	RoleRedo               MenuRole = "redo"
	RoleCut                MenuRole = "cut"
	RoleCopy               MenuRole = "copy"
	RolePaste              MenuRole = "paste"
	RolePasteAndMatchStyle MenuRole = "pasteAndMatchStyle" // (macOS)
	RoleDelete             MenuRole = "delete"
	RoleSelectAll          MenuRole = "selectAll"
	RoleToggleFullScreen   MenuRole = "togglefullscreen"
	RoleMinimize           MenuRole = "minimize"
	RoleZoom               MenuRole = "zoom"
	RoleClose              MenuRole = "close"
	RoleOpenRecent         MenuRole = "openRecent" // submenu of recent documents (sys/shell.RecentDocuments)
	RoleQuit               MenuRole = "quit"
	RoleAbout              MenuRole = "about"         // (macOS)
	RoleHide               MenuRole = "hide"          // (macOS)
	RoleHideOthers         MenuRole = "hideOthers"    // (macOS)
	RoleUnhide             MenuRole = "unhide"        // (macOS)
	RoleFront              MenuRole = "front"         // (macOS)
	RoleServices           MenuRole = "services"      // (macOS) submenu
	RoleStartSpeaking      MenuRole = "startSpeaking" // (macOS)
	RoleStopSpeaking       MenuRole = "stopSpeaking"  // (macOS)
	RoleWindow             MenuRole = "window"        // submenu listing open windows (macOS)
	RoleHelp               MenuRole = "help"          // submenu with the search field (macOS)
	RoleAppMenu            MenuRole = "appMenu"       // default application menu (macOS)
	RoleFileMenu           MenuRole = "fileMenu"      // default File menu
	RoleEditMenu           MenuRole = "editMenu"      // default Edit menu
	RoleViewMenu           MenuRole = "viewMenu"      // default View menu
	RoleWindowMenu         MenuRole = "windowMenu"    // default Window menu
)

// MenuItem is an entry of a Menu. Fill in the exported fields to build a
// menu template; after the item has been added to a menu, change its state
// with the Set methods so native menus update.
type MenuItem struct {
	// ID identifies the item for Menu.ItemByID.
	ID    string
	Label string
	Type  MenuItemType
	// Role gives the item a predefined behavior; Label and Accelerator
	// default to the role's.
	Role MenuRole
	// Accelerator is a keyboard shortcut such as "CmdOrCtrl+Shift+N".
	Accelerator string
	Disabled    bool
	Hidden      bool
	// Checked is the state of checkbox and radio items. It is toggled
	// before Click is called.
	Checked bool
	// KeepOpen keeps the menu open when the item is chosen (macOS): the
	// item's menu and the menu above it stay up, so choosing a node or
	// starting a test can show its state change without reopening the
	// menus. macOS draws such an item itself, with its label, badge and
	// check mark; items with a submenu, and menus elsewhere, are not
	// affected.
	KeepOpen bool
	ToolTip  string
	// Icon is an image shown beside the label (see NewMenuIcon), nil for
	// none.
	Icon *MenuIcon
	// Subtitle is a second, smaller line under the label: macOS 14 and
	// browsers show it so, and earlier macOS, Windows and Linux after the
	// label, as "Label — Subtitle".
	Subtitle string
	// Badge is text at the trailing edge of the item, such as a count or a
	// latency. macOS puts the badges of a menu in a column after its longest
	// label, aligned as BadgeAlign says, and draws them in a
	// monospaced-digit font; other platforms show the badge after the label
	// and subtitle.
	Badge string
	// BadgeAlign is where Badge sits in that column: BadgeAlignLeft,
	// BadgeAlignCenter, or BadgeAlignRight (the default).
	BadgeAlign BadgeAlignment
	// BadgeShape draws a background behind Badge: BadgeShapeSquare,
	// BadgeShapeRounded or BadgeShapePill. The zero value draws none.
	// macOS system-drawn items show a square background; KeepOpen items
	// round it as asked. Other platforms ignore it.
	BadgeShape BadgeShape
	// BadgeColor is the badge background, as a CSS color (see Window
	// BackgroundColor). Empty uses the system's subtle background.
	BadgeColor string
	// BadgeTextColor is the badge text color, as a CSS color, with or
	// without a background. Empty picks white or black for contrast with
	// BadgeColor, or the menu's color when there is none.
	BadgeTextColor string
	// Swatch is the color the item stands for in a Palette, as a CSS
	// color; empty for none.
	Swatch string
	// Palette shows Submenu as a row of its items' Swatch colors in place
	// of the item, where the menus draw one (macOS); elsewhere it is a
	// submenu as any other.
	Palette bool
	Submenu []*MenuItem
	// Click is called on the main thread when the item is chosen. On Linux
	// and Windows, win is the window whose menu bar or context menu was
	// chosen. Other menus use the focused window, which may be nil.
	Click func(item *MenuItem, win *etch.Window)

	uid    int
	parent *Menu
	sub    *Menu
	// roleLabel is the label the item took from its role, which says it
	// in the language the app shows for as long as the app gives the item
	// no label of its own (relabelMenus).
	roleLabel string
}

// Menu is a list of menu items used as application menu, window menu,
// context menu or tray menu.
type Menu struct {
	items []*MenuItem
	// transient is set on context menus that show once as built: changing
	// them re-installs no menus.
	transient bool
}

// Separator returns a separator item.
func Separator() *MenuItem { return &MenuItem{Type: MenuItemSeparator} }

// menuMu guards the state of all menus and items.
var menuMu sync.Mutex

var menuItems struct {
	next int
	byID map[int]weak.Pointer[MenuItem]
}

type windowMenuEntry struct {
	menu *Menu
	off  func()
}

var (
	appMenuMu    sync.Mutex
	appMenu      *Menu
	windowMenuMu sync.Mutex
	windowMenus  = map[*etch.Window]*windowMenuEntry{}
)

func init() {
	host.MenuSnapshot = func(m any) *driver.Menu {
		if menu, ok := m.(*Menu); ok && menu != nil {
			return menu.snapshot()
		}
		return nil
	}
	host.ClearRecentLabel = func() string { return menuMessages().MenuClearRecent() }
	host.RefreshMenus = refreshMenus
	host.AppMenuInit = initAppMenu
	host.AppMenuSnapshot = func() *driver.Menu { return AppMenu().snapshot() }
	host.MenuItemClicked = menuItemClicked
	host.SnapshotPopupMenu = snapshotPopupMenu
	host.PreparePopupMenu = preparePopupMenu
	host.ClickPopupItem = clickPopupItem
}

func initAppMenu() {
	appMenuMu.Lock()
	if appMenu == nil {
		appMenu = defaultMenu()
	}
	appMenuMu.Unlock()
}

// AppMenuSupported reports whether the active backend displays an
// application-wide menu bar installed via SetAppMenu (true on macOS and
// Windows; false on Linux, where SetAppMenu is a no-op and applications should
// handle menu accelerators directly in-window).
// Safe to call before App.Run and from any goroutine.
func AppMenuSupported() bool {
	return hasMenuCapability(driver.CapAppMenu, runtime.GOOS == "darwin" || runtime.GOOS == "windows")
}

// WindowMenuSupported reports whether the active backend displays per-window
// native menu bars installed via SetWindowMenu (true on Windows; false on
// macOS, which uses a single screen-top application menu bar, and false on
// Linux).
// Safe to call before App.Run and from any goroutine.
func WindowMenuSupported() bool {
	return hasMenuCapability(driver.CapWindowMenu, runtime.GOOS == "windows")
}

func hasMenuCapability(cap driver.Capability, fallback bool) bool {
	if host.IsReady != nil && host.IsReady() && host.Backend != nil {
		return host.OnMainValue(func() bool {
			if cb, ok := host.Backend().(driver.CapabilityBackend); ok {
				return cb.Capabilities()&cap != 0
			}
			return fallback
		})
	}
	return fallback
}

// SetAppMenu sets the application-wide menu bar. See AppMenuSupported to check
// whether the active platform displays an application menu bar (on Linux it is
// a no-op).
func SetAppMenu(m *Menu) {
	appMenuMu.Lock()
	appMenu = m
	appMenuMu.Unlock()
	if host.IsReady != nil && host.IsReady() {
		host.OnMain(func() {
			host.Backend().SetApplicationMenu(m.snapshot())
		})
	}
}

// AppMenu returns the application-wide menu bar, or nil if none is set.
func AppMenu() *Menu {
	appMenuMu.Lock()
	defer appMenuMu.Unlock()
	return appMenu
}

// SetWindowMenu sets the menu bar of w; nil removes it. See
// WindowMenuSupported to check whether the active platform displays per-window
// menu bars (true on Windows; no-op on macOS and Linux).
func SetWindowMenu(w *etch.Window, m *Menu) {
	if w == nil || w.IsDestroyed() {
		return
	}
	var needHook bool
	var offToCancel func()
	windowMenuMu.Lock()
	entry := windowMenus[w]
	if m == nil {
		if entry != nil {
			offToCancel = entry.off
			delete(windowMenus, w)
		}
	} else if entry == nil {
		entry = &windowMenuEntry{menu: m}
		windowMenus[w] = entry
		needHook = true
	} else {
		entry.menu = m
	}
	windowMenuMu.Unlock()

	if offToCancel != nil {
		offToCancel()
	}
	if needHook {
		off := w.OnClosed(func() {
			windowMenuMu.Lock()
			if cur := windowMenus[w]; cur == entry {
				delete(windowMenus, w)
			}
			windowMenuMu.Unlock()
		})
		windowMenuMu.Lock()
		if w.IsDestroyed() {
			if cur := windowMenus[w]; cur == entry {
				delete(windowMenus, w)
			}
			windowMenuMu.Unlock()
			off()
			return
		}
		if cur := windowMenus[w]; cur == entry {
			cur.off = off
		} else {
			windowMenuMu.Unlock()
			off()
			goto apply
		}
		windowMenuMu.Unlock()
	}

apply:
	host.OnMain(func() {
		if n := host.WindowNative(w); n != nil {
			n.SetMenu(m.snapshot())
		}
	})
}

// WindowMenu returns the menu bar last assigned to w via SetWindowMenu.
func WindowMenu(w *etch.Window) *Menu {
	if w == nil {
		return nil
	}
	windowMenuMu.Lock()
	defer windowMenuMu.Unlock()
	if entry := windowMenus[w]; entry != nil {
		return entry.menu
	}
	return nil
}

// NewMenu builds a menu from a template:
//
//	m := menu.NewMenu([]*menu.MenuItem{
//		{Role: menu.RoleAppMenu},
//		{Label: "File", Submenu: []*menu.MenuItem{
//			{Label: "New Window", Accelerator: "CmdOrCtrl+N", Click: newWindow},
//			menu.Separator(),
//			{Role: menu.RoleClose},
//		}},
//		{Role: menu.RoleEditMenu},
//	})
func NewMenu(items []*MenuItem) *Menu {
	var recentEntries []host.MenuEntry
	if itemsNeedRecentEntries(items) && host.RecentMenuEntries != nil {
		recentEntries = host.RecentMenuEntries()
	}
	m := &Menu{}
	menuMu.Lock()
	for _, it := range items {
		if it == nil {
			continue
		}
		m.items = append(m.items, prepareItemWithRecent(it, m, recentEntries))
	}
	menuMu.Unlock()
	return m
}

// Items returns the items of the menu.
func (m *Menu) Items() []*MenuItem {
	if m == nil {
		return nil
	}
	menuMu.Lock()
	defer menuMu.Unlock()
	return append([]*MenuItem(nil), m.items...)
}

// Append adds items at the end of the menu.
func (m *Menu) Append(items ...*MenuItem) {
	if m == nil {
		return
	}
	var recentEntries []host.MenuEntry
	if itemsNeedRecentEntries(items) && host.RecentMenuEntries != nil {
		recentEntries = host.RecentMenuEntries()
	}
	menuMu.Lock()
	added := false
	for _, it := range items {
		if it == nil {
			continue
		}
		m.items = append(m.items, prepareItemWithRecent(it, m, recentEntries))
		added = true
	}
	menuMu.Unlock()
	if added {
		m.refresh()
	}
}

// Insert adds item at position pos.
func (m *Menu) Insert(pos int, item *MenuItem) {
	if m == nil || item == nil {
		return
	}
	var recentEntries []host.MenuEntry
	if itemsNeedRecentEntries([]*MenuItem{item}) && host.RecentMenuEntries != nil {
		recentEntries = host.RecentMenuEntries()
	}
	menuMu.Lock()
	pos = min(max(pos, 0), len(m.items))
	m.items = append(m.items[:pos], append([]*MenuItem{prepareItemWithRecent(item, m, recentEntries)}, m.items[pos:]...)...)
	menuMu.Unlock()
	m.refresh()
}

// Remove removes the items with these IDs from the menu and its submenus.
func (m *Menu) Remove(ids ...string) {
	if m == nil {
		return
	}
	menuMu.Lock()
	m.remove(ids)
	menuMu.Unlock()
	m.refresh()
}

func (m *Menu) remove(ids []string) {
	m.items = slices.DeleteFunc(m.items, func(it *MenuItem) bool { return it.ID != "" && slices.Contains(ids, it.ID) })
	for _, it := range m.items {
		if it.sub != nil {
			it.sub.remove(ids)
		}
	}
}

// refresh re-installs the menus in use after m's items changed without
// re-statting recent documents on every unrelated menu mutation.
func (m *Menu) refresh() {
	if !m.transient {
		reinstallMenus()
	}
}

// ItemByID finds an item by ID in the menu and its submenus.
func (m *Menu) ItemByID(id string) *MenuItem {
	if m == nil {
		return nil
	}
	menuMu.Lock()
	defer menuMu.Unlock()
	return m.itemByID(id)
}

func (m *Menu) itemByID(id string) *MenuItem {
	for _, it := range m.items {
		if it.ID == id {
			return it
		}
		if it.sub != nil {
			if found := it.sub.itemByID(id); found != nil {
				return found
			}
		}
	}
	return nil
}

// Popup shows the menu as a context menu at the mouse position over win.
// It returns once the menu is closed.
func (m *Menu) Popup(win *etch.Window) {
	if m == nil {
		return
	}
	host.NeedsApp("Menu.Popup")
	m.popup(win, nil, false)
}

// PopupAt shows the menu as a context menu at a position relative to the
// top-left corner of win's page area.
func (m *Menu) PopupAt(win *etch.Window, x, y int) {
	if m == nil {
		return
	}
	host.NeedsApp("Menu.PopupAt")
	m.popup(win, &driver.Point{X: x, Y: y}, false)
}

// popup shows the menu at pos, laid out right to left when rtl is set.
func (m *Menu) popup(win *etch.Window, pos *driver.Point, rtl bool) {
	if m == nil {
		return
	}
	snap := m.snapshot()
	if snap == nil {
		return
	}
	snap.RightToLeft = rtl
	host.OnMain(func() {
		host.Backend().PopupMenu(snap, host.WindowNative(win), pos)
	})
	runtime.KeepAlive(m)
}

func (m *Menu) collectItemsByUIDLocked(out map[int]*MenuItem) {
	for _, it := range m.items {
		if it.Type == MenuItemSeparator {
			continue
		}
		if it.uid != 0 {
			out[it.uid] = it
		}
		if it.sub != nil {
			it.sub.collectItemsByUIDLocked(out)
		}
	}
}

func preparePopupMenu(rawMenu any, rawWin any, dispatch func(func())) (*driver.Menu, func(int)) {
	m, ok := rawMenu.(*Menu)
	if !ok || m == nil {
		return nil, nil
	}
	win, _ := rawWin.(*etch.Window)
	menuMu.Lock()
	byUID := make(map[int]*MenuItem, len(m.items))
	snap := m.snapshotLocked()
	m.collectItemsByUIDLocked(byUID)
	menuMu.Unlock()
	return snap, func(origID int) {
		it := byUID[origID]
		if it == nil {
			return
		}
		switch it.Type {
		case MenuItemCheckbox:
			it.SetChecked(!it.IsChecked())
		case MenuItemRadio:
			it.SetChecked(true)
		}
		performRole(it.Role, win)
		if it.Click == nil {
			return
		}
		run := func() { it.Click(it, win) }
		if dispatch != nil {
			dispatch(run)
		} else {
			run()
		}
	}
}

// SetEnabled enables or disables the item.
func (it *MenuItem) SetEnabled(v bool) { it.update(func() { it.Disabled = !v }) }

// IsEnabled reports whether the item is enabled.
func (it *MenuItem) IsEnabled() bool { return !it.get(func() bool { return it.Disabled }) }

// SetVisible shows or hides the item.
func (it *MenuItem) SetVisible(v bool) { it.update(func() { it.Hidden = !v }) }

// IsVisible reports whether the item is visible.
func (it *MenuItem) IsVisible() bool { return !it.get(func() bool { return it.Hidden }) }

// SetChecked checks or unchecks a checkbox or radio item.
func (it *MenuItem) SetChecked(v bool) {
	it.update(func() {
		if v && it.Type == MenuItemRadio {
			it.uncheckRadioSiblings()
		}
		it.Checked = v
	})
}

// IsChecked reports whether a checkbox or radio item is checked.
func (it *MenuItem) IsChecked() bool { return it.get(func() bool { return it.Checked }) }

// SetLabel changes the label of the item.
func (it *MenuItem) SetLabel(label string) { it.update(func() { it.Label = label }) }

// GetLabel returns the item's label safely under the menu lock.
func (it *MenuItem) GetLabel() string {
	if it == nil {
		return ""
	}
	menuMu.Lock()
	defer menuMu.Unlock()
	return it.Label
}

// SetBadge changes the badge of the item, empty to remove it.
func (it *MenuItem) SetBadge(badge string) { it.update(func() { it.Badge = badge }) }

// GetBadge returns the item's badge safely under the menu lock.
func (it *MenuItem) GetBadge() string {
	if it == nil {
		return ""
	}
	menuMu.Lock()
	defer menuMu.Unlock()
	return it.Badge
}

// SetBadgeAlign changes where the badge sits in the menu's badge column:
// BadgeAlignLeft, BadgeAlignCenter or BadgeAlignRight (the default).
func (it *MenuItem) SetBadgeAlign(align BadgeAlignment) {
	it.update(func() { it.BadgeAlign = align })
}

// SetBadgeShape draws a background behind the badge: BadgeShapeSquare,
// BadgeShapeRounded, BadgeShapePill, or "" for none.
func (it *MenuItem) SetBadgeShape(shape BadgeShape) {
	it.update(func() { it.BadgeShape = shape })
}

// SetBadgeColor changes the badge background, as a CSS color; "" uses the
// system's subtle background.
func (it *MenuItem) SetBadgeColor(color string) {
	it.update(func() { it.BadgeColor = color })
}

// SetBadgeTextColor changes the badge text color, as a CSS color; "" picks
// white or black for contrast with BadgeColor.
func (it *MenuItem) SetBadgeTextColor(color string) {
	it.update(func() { it.BadgeTextColor = color })
}

// SetAccelerator changes the keyboard shortcut of the item.
func (it *MenuItem) SetAccelerator(acc string) { it.update(func() { it.Accelerator = acc }) }

// SetSubtitle changes the second line of the item; "" removes it.
func (it *MenuItem) SetSubtitle(subtitle string) { it.update(func() { it.Subtitle = subtitle }) }

// GetSubtitle returns the item's subtitle safely under the menu lock.
func (it *MenuItem) GetSubtitle() string {
	if it == nil {
		return ""
	}
	menuMu.Lock()
	defer menuMu.Unlock()
	return it.Subtitle
}

// SetIcon replaces the image beside the label; nil removes it.
func (it *MenuItem) SetIcon(icon *MenuIcon) { it.update(func() { it.Icon = icon }) }

func (it *MenuItem) get(fn func() bool) bool {
	menuMu.Lock()
	defer menuMu.Unlock()
	return fn()
}

func (it *MenuItem) update(fn func()) {
	menuMu.Lock()
	fn()
	if it.uid == 0 {
		menuMu.Unlock()
		return
	}
	if it.Type != MenuItemRadio || it.parent == nil {
		snap := it.snapshotLocked()
		menuMu.Unlock()
		host.PostMain(func() { host.Backend().UpdateMenuItem(snap) })
		return
	}
	snaps := []*driver.MenuItem{it.snapshotLocked()}
	for _, s := range it.radioGroup() {
		if s != it {
			snaps = append(snaps, s.snapshotLocked())
		}
	}
	menuMu.Unlock()
	host.PostMain(func() {
		for _, s := range snaps {
			host.Backend().UpdateMenuItem(s)
		}
	})
}

// radioGroup returns the run of adjacent radio items containing it.
func (it *MenuItem) radioGroup() []*MenuItem {
	items := it.parent.items
	idx := -1
	for i, x := range items {
		if x == it {
			idx = i
			break
		}
	}
	if idx < 0 {
		return []*MenuItem{it}
	}
	start, end := idx, idx
	for start > 0 && items[start-1].Type == MenuItemRadio {
		start--
	}
	for end < len(items)-1 && items[end+1].Type == MenuItemRadio {
		end++
	}
	return items[start : end+1]
}

func (it *MenuItem) uncheckRadioSiblings() {
	if it.parent == nil {
		return
	}
	for _, s := range it.radioGroup() {
		s.Checked = false
	}
}

func itemsNeedRecentEntries(items []*MenuItem) bool {
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Role == RoleOpenRecent && it.Submenu == nil {
			return true
		}
		if len(it.Submenu) > 0 && itemsNeedRecentEntries(it.Submenu) {
			return true
		}
	}
	return false
}

// prepareItem registers an item and expands its role. menuMu must be held.
func prepareItem(it *MenuItem, parent *Menu) *MenuItem {
	return prepareItemWithRecent(it, parent, nil)
}

func prepareItemWithRecent(it *MenuItem, parent *Menu, recentEntries []host.MenuEntry) *MenuItem {
	it.parent = parent
	if it.uid == 0 {
		if menuItems.byID == nil {
			menuItems.byID = map[int]weak.Pointer[MenuItem]{}
		}
		menuItems.next++
		it.uid = menuItems.next
		menuItems.byID[it.uid] = weak.Make(it)
		if len(menuItems.byID) > 256 && len(menuItems.byID)&255 == 0 {
			for id, wp := range menuItems.byID {
				if wp.Value() == nil {
					delete(menuItems.byID, id)
				}
			}
		}
	}
	if it.Role != "" {
		label, accel := roleDefaults(it.Role)
		if it.Label == "" {
			it.Label, it.roleLabel = label, label
		}
		if it.Accelerator == "" {
			it.Accelerator = accel
		}
		if it.Submenu == nil {
			if it.Role == RoleOpenRecent {
				it.Submenu = menuItemsFromEntries(recentEntries)
			} else {
				it.Submenu = roleSubmenu(it.Role)
			}
		}
		if runtime.GOOS != "darwin" && macOnlyRoles[it.Role] {
			it.Hidden = true
		}
	}
	if it.Type == "" {
		it.Type = MenuItemNormal
		if it.Submenu != nil {
			it.Type = MenuItemSubmenu
		}
	}
	if it.Submenu != nil {
		sub := &Menu{}
		for _, child := range it.Submenu {
			if child == nil {
				continue
			}
			sub.items = append(sub.items, prepareItemWithRecent(child, sub, recentEntries))
		}
		it.sub = sub
	}
	return it
}

// MenuIcon is an image a menu item shows beside its label, made once and
// given to any number of items (MenuItem.Icon, SetIcon).
type MenuIcon struct{ p *driver.MenuIcon }

// NewMenuIcon makes an icon for menu items of a PNG image, which it copies.
// The image is shown in its own colors, as a flag; with template, it is a
// black and transparent image shown in the color of the menu's text, white
// in a dark menu and on the highlight, as macOS tints template images
// (Linux shows it as it is). It returns an error for data that is not a
// PNG image.
//
// The image fits a box of 16 by 16 points, keeping its aspect: give it at
// least 32 by 32 pixels, for high-resolution displays. A checkbox or radio
// item shows its check as well. Etch decodes each image once, however many
// items show it and however often their menus open or are made again, and
// frees what it made of it once neither the app nor a menu holds the icon.
//
// macOS shows icons on every menu. The menu bars of Windows and Linux show
// none on their own items, only in their menus. Windows 10 draws an icon in
// the column of checks: a checked item shows its icon framed as checked.
// On Linux, a tray icon's menu shows icons where the panel does, as GNOME
// Shell's AppIndicator extension and KDE Plasma.
func NewMenuIcon(data []byte, template bool) (*MenuIcon, error) {
	if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	menuMu.Lock()
	defer menuMu.Unlock()
	return &MenuIcon{menuIcon(data, template)}, nil
}

// NewMenuIconSVG makes an icon for menu items by rasterizing an SVG document
// at 32 by 32 pixels (16 by 16 points at 2x scale) into a PNG-backed MenuIcon.
// With template, all paints render in opaque black preserving relative alpha
// so macOS (and Windows template tinting) tint the mask to match menu text;
// without template, the SVG's own colors are kept (with currentColor resolving
// to opaque black). It returns an error for data that is not a valid SVG
// document.
//
// As with NewMenuIcon, identical icons are deduplicated via weak references
// so native menu handles are decoded once and freed once no longer referenced.
// Safe to call before App.Run and from any goroutine.
func NewMenuIconSVG(svgData []byte, template bool) (*MenuIcon, error) {
	key := svgMenuIconKey{sum: sha256.Sum256(svgData), template: template}
	menuMu.Lock()
	if ic := svgMenuIcons[key].Value(); ic != nil {
		menuMu.Unlock()
		return &MenuIcon{ic}, nil
	}
	menuMu.Unlock()

	doc, err := svg.Parse(svgData)
	if err != nil {
		return nil, err
	}
	rasterize := host.RasterizeSVG
	if rasterize == nil {
		return nil, etch.ErrUnsupported
	}
	const scale, px = 2, 2 * driver.MenuIconSize
	opts := svg.DrawOptions{
		Fit:      svg.FitContain,
		AlignX:   0.5,
		AlignY:   0.5,
		HasAlign: true,
	}
	if template {
		black := [4]float32{0, 0, 0, 1}
		opts.CurrentColor = black
		opts.HasCurrentColor = true
		opts.OverrideColor = black
		opts.HasOverride = true
	}
	img := rasterize(doc, px, scale, opts)
	if img == nil {
		return nil, errors.New("menu: failed to rasterize SVG icon")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}

	menuMu.Lock()
	defer menuMu.Unlock()
	if ic := svgMenuIcons[key].Value(); ic != nil {
		return &MenuIcon{ic}, nil
	}
	ic := menuIcon(buf.Bytes(), template)
	if svgMenuIcons == nil {
		svgMenuIcons = map[svgMenuIconKey]weak.Pointer[driver.MenuIcon]{}
	}
	svgMenuIcons[key] = weak.Make(ic)
	if len(svgMenuIcons) > 64 && len(svgMenuIcons)&63 == 0 {
		for k, wp := range svgMenuIcons {
			if wp.Value() == nil {
				delete(svgMenuIcons, k)
			}
		}
	}
	return &MenuIcon{ic}, nil
}

type svgMenuIconKey struct {
	sum      [sha256.Size]byte
	template bool
}

// svgMenuIcons caches rasterized SVG menu icons by SHA-256 + template flag
// using weak pointers so repeated calls skip re-parsing and rasterization while
// still allowing unused icons to be reclaimed. menuMu guards it.
var svgMenuIcons map[svgMenuIconKey]weak.Pointer[driver.MenuIcon]

// menuIcons are the images of menu items by their hash, so that icons of
// the same image share what the backend makes of it, which it makes once,
// even as an app makes its icons again. menuMu guards it.
var menuIcons map[uint64]weak.Pointer[driver.MenuIcon]

// menuIcon returns the icon of an image, shared with the items that show
// the same. menuMu must be held.
func menuIcon(data []byte, template bool) *driver.MenuIcon {
	h := uint64(14695981039346656037) // FNV-1a
	for _, c := range data {
		h = (h ^ uint64(c)) * 1099511628211
	}
	if template {
		h = ^h
	}
	if ic := menuIcons[h].Value(); ic != nil && ic.Template == template && bytes.Equal(ic.PNG, data) {
		return ic
	}
	if menuIcons == nil {
		menuIcons = map[uint64]weak.Pointer[driver.MenuIcon]{}
	}
	ic := &driver.MenuIcon{PNG: bytes.Clone(data), Template: template}
	menuIcons[h] = weak.Make(ic)
	if len(menuIcons) > 64 && len(menuIcons)&63 == 0 {
		for k, wp := range menuIcons {
			if wp.Value() == nil {
				delete(menuIcons, k)
			}
		}
	}
	return ic
}

func lookupMenuItem(uid int) *MenuItem {
	menuMu.Lock()
	defer menuMu.Unlock()
	return menuItems.byID[uid].Value()
}
