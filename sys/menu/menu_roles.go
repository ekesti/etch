package menu

import (
	"runtime"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/host"
)

// menuItemClicked runs on the main thread when the backend reports a click.
func menuItemClicked(uid int, winAny any) {
	it := lookupMenuItem(uid)
	if it == nil {
		clickPopupItem(uid)
		return
	}
	win, _ := winAny.(*etch.Window)
	switch it.Type {
	case MenuItemCheckbox:
		it.SetChecked(!it.IsChecked())
	case MenuItemRadio:
		it.SetChecked(true)
	}
	performRole(it.Role, win)
	if it.Click != nil {
		it.Click(it, win)
	}
}

// performRole implements roles that backends report back to Go.
func performRole(role MenuRole, win *etch.Window) {
	switch role {
	case RoleQuit:
		etch.App.Quit()
		return
	case "":
		return
	}
	if win == nil {
		return
	}
	n := host.WindowNative(win)
	if n == nil {
		return
	}
	switch role {
	case RoleToggleFullScreen:
		n.SetFullScreen(!n.IsFullScreen())
	case RoleMinimize:
		n.Minimize()
	case RoleZoom:
		if n.IsMaximized() {
			n.Unmaximize()
		} else {
			n.Maximize()
		}
	case RoleClose:
		if host.CloseWindow != nil {
			host.CloseWindow(win)
		}
	case RoleUndo, RoleRedo, RoleCut, RoleCopy, RolePaste, RoleDelete, RoleSelectAll, RolePasteAndMatchStyle:
		if host.ContentCommand != nil {
			host.ContentCommand(win, editRoleCommand(role))
		}
	}
}

func editRoleCommand(role MenuRole) string {
	switch role {
	case RoleUndo:
		return "undo"
	case RoleRedo:
		return "redo"
	case RoleCut:
		return "cut"
	case RoleCopy:
		return "copy"
	case RolePaste:
		return "paste"
	case RoleDelete:
		return "delete"
	case RoleSelectAll:
		return "selectAll"
	case RolePasteAndMatchStyle:
		return "pasteAndMatchStyle"
	default:
		return ""
	}
}

// roleSpeechMenu is an internal role for macOS's Edit -> Speech submenu so
// relabelMenus updates its label on runtime locale switches.
const roleSpeechMenu MenuRole = "speechMenu"

var macOnlyRoles = map[MenuRole]bool{
	RoleAbout: true, RoleHide: true, RoleHideOthers: true, RoleUnhide: true, RoleFront: true,
	RoleServices: true, RoleStartSpeaking: true, RoleStopSpeaking: true, RoleAppMenu: true,
	RolePasteAndMatchStyle: true, RoleWindow: true, RoleHelp: true, roleSpeechMenu: true,
}

func menuAppName() string {
	if host.AppName != nil {
		return host.AppName()
	}
	return ""
}

func roleDefaults(r MenuRole) (label, accel string) {
	mac := runtime.GOOS == "darwin"
	name := menuAppName()
	tx := menuMessages()
	switch r {
	case RoleUndo:
		return tx.MenuUndo(), "CmdOrCtrl+Z"
	case RoleRedo:
		if runtime.GOOS == "windows" {
			return tx.MenuRedo(), "Ctrl+Y"
		}
		return tx.MenuRedo(), "Shift+CmdOrCtrl+Z"
	case RoleCut:
		return tx.MenuCut(), "CmdOrCtrl+X"
	case RoleCopy:
		return tx.MenuCopy(), "CmdOrCtrl+C"
	case RolePaste:
		return tx.MenuPaste(), "CmdOrCtrl+V"
	case RolePasteAndMatchStyle:
		return tx.MenuPasteAndMatchStyle(), "Shift+Alt+CmdOrCtrl+V"
	case RoleDelete:
		return tx.MenuDelete(), ""
	case RoleSelectAll:
		return tx.MenuSelectAll(), "CmdOrCtrl+A"
	case RoleToggleFullScreen:
		if mac {
			return tx.MenuToggleFullScreen(), "Ctrl+Cmd+F"
		}
		return tx.MenuToggleFullScreen(), "F11"
	case RoleMinimize:
		return tx.MenuMinimize(), "CmdOrCtrl+M"
	case RoleZoom:
		return tx.MenuZoom(), ""
	case RoleClose:
		return tx.MenuCloseWindow(), "CmdOrCtrl+W"
	case RoleOpenRecent:
		return tx.MenuOpenRecent(), ""
	case RoleQuit:
		if mac {
			return tx.MenuQuitApp(name), "Cmd+Q"
		}
		if runtime.GOOS == "windows" {
			return tx.MenuExit(), ""
		}
		return tx.MenuQuit(), "Ctrl+Q"
	case RoleAbout:
		return tx.MenuAbout(name), ""
	case RoleHide:
		return tx.MenuHide(name), "Cmd+H"
	case RoleHideOthers:
		return tx.MenuHideOthers(), "Alt+Cmd+H"
	case RoleUnhide:
		return tx.MenuShowAll(), ""
	case RoleFront:
		return tx.MenuBringAllToFront(), ""
	case RoleServices:
		return tx.MenuServices(), ""
	case RoleStartSpeaking:
		return tx.MenuStartSpeaking(), ""
	case RoleStopSpeaking:
		return tx.MenuStopSpeaking(), ""
	case RoleWindow, RoleWindowMenu:
		return tx.MenuWindow(), ""
	case RoleHelp:
		return tx.MenuHelp(), ""
	case RoleAppMenu:
		return name, ""
	case RoleFileMenu:
		return tx.MenuFile(), ""
	case RoleEditMenu:
		return tx.MenuEdit(), ""
	case RoleViewMenu:
		return tx.MenuView(), ""
	case roleSpeechMenu:
		return tx.MenuSpeech(), ""
	}
	return string(r), ""
}

// roleSubmenu returns the default items of submenu roles.
func roleSubmenu(r MenuRole) []*MenuItem {
	mac := runtime.GOOS == "darwin"
	switch r {
	case RoleAppMenu:
		return []*MenuItem{
			{Role: RoleAbout},
			Separator(),
			{Role: RoleServices},
			Separator(),
			{Role: RoleHide},
			{Role: RoleHideOthers},
			{Role: RoleUnhide},
			Separator(),
			{Role: RoleQuit},
		}
	case RoleFileMenu:
		if mac {
			return []*MenuItem{{Role: RoleClose}}
		}
		return []*MenuItem{{Role: RoleQuit}}
	case RoleOpenRecent:
		return recentMenuItems()
	case RoleEditMenu:
		items := []*MenuItem{
			{Role: RoleUndo},
			{Role: RoleRedo},
			Separator(),
			{Role: RoleCut},
			{Role: RoleCopy},
			{Role: RolePaste},
		}
		if mac {
			return append(items,
				&MenuItem{Role: RolePasteAndMatchStyle},
				&MenuItem{Role: RoleDelete},
				&MenuItem{Role: RoleSelectAll},
				Separator(),
				&MenuItem{Role: roleSpeechMenu, Submenu: []*MenuItem{
					{Role: RoleStartSpeaking},
					{Role: RoleStopSpeaking},
				}},
			)
		}
		return append(items, &MenuItem{Role: RoleDelete}, Separator(), &MenuItem{Role: RoleSelectAll})
	case RoleViewMenu:
		return []*MenuItem{
			{Role: RoleToggleFullScreen},
		}
	case RoleWindowMenu:
		if mac {
			return []*MenuItem{
				{Role: RoleMinimize},
				{Role: RoleZoom},
				Separator(),
				{Role: RoleFront},
			}
		}
		return []*MenuItem{{Role: RoleMinimize}, {Role: RoleClose}}
	}
	return nil
}

// defaultMenu is installed when the app does not set one. Only macOS gets a
// default menu bar: it hosts the standard shortcuts (copy, paste, quit, ...).
func defaultMenu() *Menu {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return NewMenu([]*MenuItem{
		{Role: RoleAppMenu},
		{Role: RoleFileMenu},
		{Role: RoleEditMenu},
		{Role: RoleViewMenu},
		{Role: RoleWindowMenu},
	})
}

// walkMenu calls fn with every item of m and its submenus.
func walkMenu(m *Menu, fn func(*MenuItem)) {
	if m == nil {
		return
	}
	for _, it := range m.Items() {
		fn(it)
		menuMu.Lock()
		sub := it.sub
		menuMu.Unlock()
		walkMenu(sub, fn)
	}
}
