//go:build windows && (amd64 || arm64)

package windows

import (
	accelerator "ekesti.dev/etch/internal/os/accel"
	"ekesti.dev/etch/internal/os/driver"
	"strings"
	"unsafe"
)

// menuEntry is a native menu item: WM_COMMAND reports 16-bit command ids,
// which map back to the items they were built from.
type menuEntry struct {
	uid   int
	role  string
	owner int
	menu  uintptr // the HMENU holding the item
	radio bool
	accel string
	// disabled keeps the app's choice when enableEditItems changes the native
	// item's state.
	disabled bool
	// look is how Etch draws the item, nil where Windows does.
	look *menuLook
	// icon is the item's icon, and bmp the bitmap Windows draws of it
	// where it draws the item.
	icon *driver.MenuIcon
	bmp  uintptr
	// dpi is that of the menu's bitmaps, 0 for an item of the menu bar,
	// which shows no icon.
	dpi int
}

type subMenuIcon struct {
	owner int
	menu  uintptr
	pos   uint32
	dpi   int
	icon  *driver.MenuIcon
	bmp   uintptr
}

type menuTable struct {
	entries   map[uint16]*menuEntry
	next      uint16
	nextOwner int
	// looks are the items Etch draws (menudraw.go), by their data.
	looks    map[uintptr]*menuLook
	nextLook uintptr
	// bitmaps are the bitmaps of the icons of Windows 10's menus, by the
	// owner of their items, which frees them (menuicon.go).
	bitmaps  map[uintptr]int
	subIcons []*subMenuIcon
}

func newMenuTable() menuTable { return menuTable{entries: map[uint16]*menuEntry{}} }

func (t *menuTable) newOwner() int {
	t.nextOwner++
	return t.nextOwner
}

func (t *menuTable) add(e *menuEntry) uint16 {
	for {
		t.next++
		if t.next == 0 || t.next >= 0xF000 { // 0xF000 and up are system commands
			t.next = 1
		}
		if t.entries[t.next] == nil {
			t.entries[t.next] = e
			return t.next
		}
	}
}

// drop forgets the items of an owner (a menu bar, popup or tray menu).
func (t *menuTable) drop(owner int) {
	if owner == 0 {
		return
	}
	for id, e := range t.entries {
		if e.owner == owner {
			delete(t.entries, id)
		}
	}
	for key, l := range t.looks {
		if l.owner == owner {
			delete(t.looks, key)
		}
	}
	for bmp, o := range t.bitmaps {
		if o == owner {
			t.freeBitmap(bmp)
		}
	}
	if len(t.subIcons) > 0 {
		n := 0
		for _, si := range t.subIcons {
			if si.owner != owner {
				t.subIcons[n] = si
				n++
			}
		}
		clear(t.subIcons[n:])
		t.subIcons = t.subIcons[:n]
	}
}

// buildMenu creates a native menu bar or popup menu, for a window at dpi.
func (b *Backend) buildMenu(m *driver.Menu, bar bool, owner int, accels map[accelKey][]uint16, dpi int) uintptr {
	var h uintptr
	if bar {
		h, _, _ = procCreateMenu.Call()
	} else {
		h, _, _ = procCreatePopupMenu.Call()
	}
	// Etch draws the items of popup menus (menudraw.go), which leave room
	// for checks when any item has one.
	drawn := !bar && fluentMenus()
	column, icons := false, false
	for _, it := range m.Items {
		column = column || it.Visible && (it.Type == driver.MenuItemCheckbox || it.Type == driver.MenuItemRadio || it.Checked)
		icons = icons || it.Visible && it.Icon != nil && it.Type != driver.MenuItemSeparator
	}
	// The items of a menu bar show no icons; Windows 10 draws those of its
	// menus' as bitmaps.
	icons = icons && !bar
	var tint uint32
	if icons && !drawn {
		tint = b.menuTextColor()
	}
	bitmap := func(it *driver.MenuItem, item uint32, byPosition bool) uintptr {
		if !icons || drawn || it.Icon == nil {
			return 0
		}
		bmp := b.menus.addBitmap(owner, it.Icon, dpi, tint)
		if bmp != 0 {
			setItemBitmap(h, item, byPosition, bmp)
		}
		return bmp
	}
	pos := 0
	var looks []*menuLook
	look := func(l *menuLook) *menuLook {
		defer func() { pos++ }()
		if !drawn {
			return nil
		}
		l.owner, l.column, l.icons, l.menu, l.pos = owner, column, icons, h, pos
		looks = append(looks, l)
		ownerDraw(h, pos, l.ftype(), b.menus.addLook(l))
		return l
	}
	for _, it := range m.Items {
		if !it.Visible {
			continue
		}
		if it.Type == driver.MenuItemSeparator {
			procAppendMenuW.Call(h, mfSeparator, 0, 0)
			look(&menuLook{separator: true})
			continue
		}
		flags := uintptr(mfString)
		if !it.Enabled {
			flags |= mfGrayed
		}
		if it.Submenu != nil {
			sub := b.buildMenu(it.Submenu, false, owner, accels, dpi)
			procAppendMenuW.Call(h, flags|mfPopup, sub, uintptr(unsafe.Pointer(u16(menuLabel(it)))))
			if bmp := bitmap(it, uint32(pos), true); bmp != 0 && it.Icon != nil && it.Icon.Template {
				b.menus.subIcons = append(b.menus.subIcons, &subMenuIcon{
					owner: owner, menu: h, pos: uint32(pos), dpi: dpi, icon: it.Icon, bmp: bmp,
				})
			}
			look(&menuLook{label: menuLabel(it), submenu: true, icon: it.Icon})
			continue
		}
		if it.Checked {
			flags |= mfChecked
		}
		e := &menuEntry{uid: it.ID, role: it.Role, owner: owner, menu: h, radio: it.Type == driver.MenuItemRadio, disabled: !it.Enabled, icon: it.Icon}
		if !bar {
			e.dpi = dpi
		}
		cmd := b.menus.add(e)
		label := menuLabel(it)
		if a, err := accelerator.Parse(it.Accelerator, "windows"); err == nil && it.Accelerator != "" {
			e.accel = acceleratorText(a)
			label += "\t" + e.accel
			if vk, ok := virtualKey(a.Key); ok && accels != nil {
				k := accelKey{vk: vk, mods: a.Modifiers}
				accels[k] = append(accels[k], cmd)
			}
		}
		procAppendMenuW.Call(h, flags, uintptr(cmd), uintptr(unsafe.Pointer(u16(label))))
		e.bmp = bitmap(it, uint32(cmd), false)
		e.look = look(&menuLook{label: menuLabel(it), accel: e.accel, radio: e.radio, icon: it.Icon})
		if e.radio && e.look == nil {
			setItemInfo(h, cmd, label, it.Enabled, it.Checked, true, false)
		}
	}
	if len(looks) > 0 {
		looks[0].first, looks[len(looks)-1].last = true, true
	}
	return h
}

func setItemInfo(menu uintptr, cmd uint16, label string, enabled, checked, radio, drawn bool) {
	mi := menuItemInfo{Mask: miimState | miimFType | miimString, TypeData: u16(label)}
	mi.Size = uint32(unsafe.Sizeof(mi))
	if radio {
		mi.Type = mftRadioCheck
	}
	if drawn {
		mi.Type |= mftOwnerDraw
	}
	if checked {
		mi.State |= mfsChecked
	}
	if !enabled {
		mi.State |= mfsDisabled
	}
	procSetMenuItemInfoW.Call(menu, uintptr(cmd), 0, uintptr(unsafe.Pointer(&mi)))
}

// installMenu shows m as the window's menu bar (nil removes it). If a menu
// loop is currently active on w (including popupMenuBar borrowing w.hmenu's
// submenus), installation is deferred until the menu loop exits so live HMENU
// handles and owner-draw menuLook entries are never destroyed mid-tracking.
func (w *window) installMenu(m *driver.Menu) {
	if w.inMenuLoop() {
		w.pendingMenu = m
		w.hasPendingMenu = true
		return
	}
	w.pendingMenu = nil
	w.hasPendingMenu = false
	old := w.hmenu
	w.b.menus.drop(w.owner)
	w.menu, w.hmenu, w.owner, w.accels = m, 0, 0, map[accelKey][]uint16{}
	if m != nil && len(m.Items) > 0 {
		w.owner = w.b.menus.newOwner()
		w.hmenu = w.b.buildMenu(m, true, w.owner, w.accels, dpiOf(w.hwnd))
	}
	w.attachMenu()
	if old != 0 {
		procDestroyMenu.Call(old)
	}
}

// flushPendingMenu applies any deferred installMenu once no menu loop is active.
func (w *window) flushPendingMenu() {
	if w.closed || w.destroying || w.inMenuLoop() || !w.hasPendingMenu {
		return
	}
	m := w.pendingMenu
	w.pendingMenu = nil
	w.hasPendingMenu = false
	w.installMenu(m)
}

func menuItemByID(m *driver.Menu, id int) *driver.MenuItem {
	if m == nil {
		return nil
	}
	for _, x := range m.Items {
		if x.ID == id {
			return x
		}
		if found := menuItemByID(x.Submenu, id); found != nil {
			return found
		}
	}
	return nil
}

// rebuildAccels re-synchronizes w.accels from w.menu and its live entries.
func (w *window) rebuildAccels() {
	w.accels = map[accelKey][]uint16{}
	if w.menu == nil || w.owner == 0 {
		return
	}
	// Map uid -> command ids belonging to this window's menu owner.
	byUID := make(map[int][]uint16)
	for cmd, e := range w.b.menus.entries {
		if e.owner == w.owner {
			byUID[e.uid] = append(byUID[e.uid], cmd)
		}
	}
	var walk func(m *driver.Menu)
	walk = func(m *driver.Menu) {
		if m == nil {
			return
		}
		for _, it := range m.Items {
			if !it.Visible || it.Type == driver.MenuItemSeparator {
				continue
			}
			if it.Submenu != nil {
				walk(it.Submenu)
				continue
			}
			if it.Accelerator == "" {
				continue
			}
			if a, err := accelerator.Parse(it.Accelerator, "windows"); err == nil {
				if vk, ok := virtualKey(a.Key); ok {
					k := accelKey{vk: vk, mods: a.Modifiers}
					for _, cmd := range byUID[it.ID] {
						w.accels[k] = append(w.accels[k], cmd)
					}
				}
			}
		}
	}
	walk(w.menu)
}

// menuShown reports whether the menu bar is on the window. One that hides
// is there only while the keyboard is in it, and a window without a caption,
// in full screen or with a material behind its page has none.
func (w *window) menuShown() bool {
	return w.hmenu != 0 && !w.barless() && (!w.autoHideMenu || w.revealed)
}

// barless reports a window that has no menu bar: Alt and F10 open its menus
// in a popup instead. A window without a caption, or in full screen, has no
// room for it, and one without a redirection bitmap would not show what GDI
// draws of it, though it took clicks.
func (w *window) barless() bool { return w.captionless() || w.fullScreen || w.noRedirect }

// attachMenu puts the menu bar on the window, or takes it off one whose bar
// hides. Its shortcuts work either way: they come from the webview.
func (w *window) attachMenu() {
	bar := uintptr(0)
	if w.menuShown() {
		bar = w.hmenu
	}
	procSetMenu.Call(w.hwnd, bar)
}

// revealMenu shows a menu bar that hides for the menu loop, which Alt or
// F10 starts with SC_KEYMENU and which runs inside DefWindowProc.
func (w *window) revealMenu(wp, lp uintptr) uintptr {
	w.revealed = true
	w.attachMenu()
	r, _, _ := procDefWindowProcW.Call(w.hwnd, wmSysCommand, wp, lp)
	w.revealed = false
	if !w.closed {
		w.attachMenu()
	}
	return r
}

// popupMenuBar opens the menus of the menu bar from the top-left corner of
// a window without room for the bar, below the title bar the page draws,
// when Alt or F10 would take the keyboard to the bar; Alt and a letter
// (key) open the menu of the letter in it, as in the bar. The popup holds
// the bar's own submenus, so their items keep their states and commands,
// and gives them back before it is destroyed.
func (w *window) popupMenuBar(key uintptr) {
	n, _, _ := procGetMenuItemCount.Call(w.hmenu)
	count := int(int32(n))
	if count <= 0 {
		return
	}
	popup, _, _ := procCreatePopupMenu.Call()
	owner := w.b.menus.newOwner()
	defer w.b.menus.drop(owner)
	w.popupBarActive = true
	for i := range count {
		buf := make([]uint16, 256)
		procGetMenuStringW.Call(w.hmenu, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), mfByPosition)
		state, _, _ := procGetMenuState.Call(w.hmenu, uintptr(i), mfByPosition)
		flags := uintptr(mfString) | state&mfGrayed
		item, _, _ := procGetSubMenu.Call(w.hmenu, uintptr(i))
		if item != 0 {
			flags |= mfPopup
		} else {
			item, _, _ = procGetMenuItemID.Call(w.hmenu, uintptr(i))
		}
		procAppendMenuW.Call(popup, flags, item, uintptr(unsafe.Pointer(&buf[0])))
		if fluentMenus() {
			l := &menuLook{owner: owner, label: string(utf16Decode(buf)), submenu: flags&mfPopup != 0, first: i == 0, last: i == count-1, menu: popup}
			ownerDraw(popup, i, 0, w.b.menus.addLook(l))
		}
	}
	pt := point{Y: toPx(w.TitleBar().Height, dpiOf(w.hwnd))}
	procClientToScreen.Call(w.hwnd, uintptr(unsafe.Pointer(&pt)))
	if key != 0 {
		// The menu loop takes the letter as typed in the popup.
		w.menuKey = menuKey{popup: popup, key: key}
		postMessage(w.hwnd, wmChar, key, 0)
	}
	cmd := w.b.trackPopup(popup, w.hwnd, pt, 0, nil)
	w.menuKey = menuKey{}
	for i := count - 1; i >= 0; i-- {
		procRemoveMenu.Call(popup, uintptr(i), mfByPosition)
	}
	procDestroyMenu.Call(popup)
	w.popupBarActive = false
	w.flushPendingMenu()
	if cmd != 0 && !w.closed {
		w.b.menuCommand(cmd, w)
	}
}

// menuKey is the letter of Alt and a letter that opened popupMenuBar, and
// the popup.
type menuKey struct{ popup, key uintptr }

// menuChar answers WM_MENUCHAR, which a menu sends its window for a letter
// that names none of its items. Alt and a letter that names no menu of the
// bar open none, as in the bar: the popup closes. A letter typed in it
// later cannot be that one, which names none of its items.
func (w *window) menuChar(wp, lp uintptr) (uintptr, bool) {
	if k := w.menuKey; k.popup != 0 && lp == k.popup && wp&0xFFFF == k.key {
		return mncClose << 16, true
	}
	return 0, false
}

func (b *Backend) SetApplicationMenu(m *driver.Menu) {
	b.appMenu = m
	for _, w := range b.windows {
		if !w.ownMenu && w.hasAppMenu() {
			w.installMenu(m)
		}
	}
}

func (b *Backend) UpdateMenuItem(it *driver.MenuItem) {
	// Detect visibility and accelerator changes BEFORE Apply mutates the
	// shared menu snapshots (windows using b.appMenu share the same pointer).
	var rebuildWindows []*window
	var accelWindows []*window
	rebuiltSet := map[*window]bool{}
	for _, w := range b.windows {
		if w.menu == nil {
			continue
		}
		old := menuItemByID(w.menu, it.ID)
		if old == nil {
			continue
		}
		if old.Visible != it.Visible {
			rebuildWindows = append(rebuildWindows, w)
			rebuiltSet[w] = true
		} else if old.Accelerator != it.Accelerator {
			accelWindows = append(accelWindows, w)
		}
	}
	// The menus built later, of trays and of new windows, from the
	// snapshots kept, show the item as it is now.
	b.appMenu.Apply(it)
	for _, w := range b.windows {
		if w.menu != b.appMenu {
			w.menu.Apply(it)
		}
	}
	for _, t := range b.trays {
		t.menu.Apply(it)
	}
	for _, w := range rebuildWindows {
		w.installMenu(w.menu)
	}
	var accelStr string
	if it.Accelerator != "" {
		if a, err := accelerator.Parse(it.Accelerator, "windows"); err == nil {
			accelStr = acceleratorText(a)
		}
	}
	for cmd, e := range b.menus.entries {
		if e.uid != it.ID {
			continue
		}
		e.accel = accelStr
		label := menuLabel(it)
		if e.accel != "" {
			label += "\t" + e.accel
		}
		if e.look != nil {
			e.look.label, e.look.accel, e.look.icon = menuLabel(it), e.accel, it.Icon
			if it.Icon != nil && !e.look.icons {
				b.menus.iconColumn(e.menu)
			}
		} else if it.Icon != e.icon && e.dpi != 0 {
			b.menus.freeBitmap(e.bmp)
			e.bmp = 0
			if it.Icon != nil {
				e.bmp = b.menus.addBitmap(e.owner, it.Icon, e.dpi, b.menuTextColor())
			}
			setItemBitmap(e.menu, uint32(cmd), false, e.bmp)
		}
		e.icon, e.disabled = it.Icon, !it.Enabled
		setItemInfo(e.menu, cmd, label, it.Enabled, it.Checked, e.radio, e.look != nil)
	}
	for _, w := range accelWindows {
		if !rebuiltSet[w] {
			w.rebuildAccels()
		}
	}
	for _, w := range b.windows {
		if w.menuShown() {
			procDrawMenuBar.Call(w.hwnd)
		}
	}
}

// menuCommand runs the item behind a command id.
func (b *Backend) menuCommand(cmd uint16, w *window) {
	e := b.menus.entries[cmd]
	if e == nil {
		return
	}
	if w == nil {
		w = b.focusedWindow()
	}
	if w != nil && editRole(w, e.role) {
		return
	}
	if w != nil {
		w.h.MenuItemClicked(e.uid)
	} else {
		b.h.MenuItemClicked(e.uid)
	}
}

func (b *Backend) focusedWindow() *window {
	fg, _, _ := procGetForegroundWindow.Call()
	return b.windows[fg]
}

// editRole sends the edit roles to the native UI surface.
func editRole(w *window, role string) bool {
	if w.surface != nil {
		if !driver.EditCommands[role] {
			return false
		}
		w.h.SurfaceEvent(driver.SurfaceEvent{Kind: driver.SurfaceCommand, Text: role})
		return true
	}
	return false
}

// enableEditItems enables the items of the edit roles in menu, of the
// window's menu bar or a popup over it, as the native UI the window shows
// can act on them.
func (w *window) enableEditItems(menu uintptr) {
	native := w.surface != nil
	for cmd, e := range w.b.menus.entries {
		if e.menu != menu || !driver.EditCommands[e.role] {
			continue
		}
		on := !e.disabled
		if on && native {
			on = w.h.SurfaceEvent(driver.SurfaceEvent{Kind: driver.SurfaceCommandEnabled, Text: e.role}).Consumed()
		}
		flags := uintptr(mfByCommand)
		if !on {
			flags |= mfGrayed
		}
		procEnableMenuItem.Call(e.menu, uintptr(cmd), flags)
	}
}

func (b *Backend) PopupMenu(m *driver.Menu, pw driver.Window, pos *driver.Point) {
	owner := b.appHwnd.Load()
	w, _ := pw.(*window)
	if w != nil && !w.closed {
		owner = w.hwnd
	} else {
		w = nil
	}
	id := b.menus.newOwner()
	defer b.menus.drop(id)
	var pt point
	if pos != nil && w != nil {
		dpi := dpiOf(w.hwnd)
		pt = point{toPx(pos.X, dpi), toPx(pos.Y, dpi)}
		procClientToScreen.Call(w.hwnd, uintptr(unsafe.Pointer(&pt)))
	} else {
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	}
	menu := b.buildMenu(m, false, id, nil, monitorDPI(monitorAt(int(pt.X), int(pt.Y))))
	defer procDestroyMenu.Call(menu)
	var flags uintptr
	if m.RightToLeft {
		// Its right edge at the point, laid out from the right.
		flags = tpmRightAlign | tpmLayoutRTL
	}
	cmd := b.trackPopup(menu, owner, pt, flags, nil)
	if cmd != 0 && (w == nil || !w.closed) {
		b.menuCommand(cmd, w)
	}
}

// trackPopup shows a popup menu, with TrackPopupMenuEx's flags besides
// those it always gives, out of the rectangle exclude unless it is nil,
// and returns the chosen command, or 0.
func (b *Backend) trackPopup(menu, owner uintptr, pt point, flags uintptr, exclude *rect) uint16 {
	// The owner must be in the foreground, or the menu does not close
	// when the user clicks elsewhere.
	procSetForegroundWindow.Call(owner)
	// Windows creates the menu's window before WM_ENTERMENULOOP.
	b.hookMenus(true)
	defer b.hookMenus(false)
	// The windows the loop creates meanwhile are a popup's, which stays
	// open on Alt (menuProc).
	b.popups++
	defer func() { b.popups-- }()
	// Its items are measured and drawn at the DPI of the monitor it shows
	// on, as buildMenu made their icons, not at the owner's: the hidden
	// application window, which owns the menus of trays and those without
	// a window, has the DPI of the monitor at 0,0 as the app started.
	old := b.popupDPI
	b.popupDPI = monitorDPI(monitorAt(int(pt.X), int(pt.Y)))
	defer func() { b.popupDPI = old }()
	var params *tpmParams
	if exclude != nil {
		params = &tpmParams{Exclude: *exclude}
		params.Size = uint32(unsafe.Sizeof(*params))
	}
	cmd, _, _ := procTrackPopupMenuEx.Call(menu, tpmReturnCmd|tpmRightButton|flags, uintptr(pt.X), uintptr(pt.Y), owner, uintptr(unsafe.Pointer(params)))
	postMessage(owner, 0, 0, 0) // WM_NULL, as the documentation asks
	return uint16(cmd)
}

// Keyboard accelerators.

type accelKey struct {
	vk   uint32
	mods accelerator.Modifiers
}

func currentModifiers() accelerator.Modifiers {
	return currentModifiersFor(false)
}

func currentModifiersFor(surfaceAltGr bool) accelerator.Modifiers {
	down := func(vk uintptr) bool {
		r, _, _ := procGetKeyState.Call(vk)
		return int16(r) < 0
	}
	var m accelerator.Modifiers
	if !isAltGrDown(surfaceAltGr) {
		if down(vkControl) {
			m |= accelerator.Ctrl
		}
		if down(vkMenu) {
			m |= accelerator.Alt
		}
	}
	if down(vkShift) {
		m |= accelerator.Shift
	}
	if down(vkLWin) || down(vkRWin) {
		m |= accelerator.Super
	}
	return m
}

func acceleratorText(a accelerator.Accelerator) string {
	var parts []string
	if a.Has(accelerator.Ctrl) {
		parts = append(parts, "Ctrl")
	}
	if a.Has(accelerator.Alt) {
		parts = append(parts, "Alt")
	}
	if a.Has(accelerator.Shift) {
		parts = append(parts, "Shift")
	}
	if a.Has(accelerator.Super) {
		parts = append(parts, "Win")
	}
	key := a.Key
	if len(key) == 1 {
		key = strings.ToUpper(key)
	}
	return strings.Join(append(parts, key), "+")
}

var namedVirtualKeys = map[string]uint32{
	"Enter": 0x0D, "Tab": 0x09, "Space": 0x20, "Backspace": 0x08, "Delete": 0x2E, "Insert": 0x2D,
	"Escape": 0x1B, "Up": 0x26, "Down": 0x28, "Left": 0x25, "Right": 0x27, "Home": 0x24, "End": 0x23,
	"PageUp": 0x21, "PageDown": 0x22, "VolumeUp": 0xAF, "VolumeDown": 0xAE, "VolumeMute": 0xAD,
	"MediaNextTrack": 0xB0, "MediaPreviousTrack": 0xB1, "MediaStop": 0xB2, "MediaPlayPause": 0xB3,
	"PrintScreen": 0x2C, "NumDec": 0x6E, "NumAdd": 0x6B, "NumSub": 0x6D, "NumMult": 0x6A, "NumDiv": 0x6F,
	"CapsLock": 0x14, "NumLock": 0x90, "ScrollLock": 0x91,
	",": 0xBC, "-": 0xBD, ".": 0xBE, "=": 0xBB, "+": 0xBB, ";": 0xBA, "/": 0xBF, "`": 0xC0,
	"[": 0xDB, "\\": 0xDC, "]": 0xDD, "'": 0xDE,
}

// virtualKey returns the virtual-key code of an accelerator key.
func virtualKey(key string) (uint32, bool) {
	if vk, ok := namedVirtualKeys[key]; ok {
		return vk, true
	}
	if len(key) == 1 {
		c := key[0]
		switch {
		case c >= 'a' && c <= 'z':
			return uint32(c - 'a' + 'A'), true
		case c >= '0' && c <= '9':
			return uint32(c), true
		}
	}
	if strings.HasPrefix(key, "F") {
		if n := atoi(key[1:]); n >= 1 && n <= 24 {
			return 0x70 + uint32(n-1), true
		}
	}
	if strings.HasPrefix(key, "Num") {
		if n := atoi(key[3:]); n >= 0 && n <= 9 && len(key) == 4 {
			return 0x60 + uint32(n), true
		}
	}
	return 0, false
}

func atoi(s string) int {
	if s == "" {
		return -1
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// menuLabel is the text of an item's menu entry: its label, in which an
// ampersand marks the mnemonic, and its subtitle and badge after it, in
// which it is an ampersand.
func menuLabel(it *driver.MenuItem) string {
	label := it.Label
	if it.Subtitle != "" {
		label += " — " + strings.ReplaceAll(it.Subtitle, "&", "&&")
	}
	if it.Badge != "" {
		label += "  " + strings.ReplaceAll(it.Badge, "&", "&&")
	}
	return label
}
