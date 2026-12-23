package shell

import (
	"sync"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/sys/menu"
)

// TrayOptions configures NewTray.
type TrayOptions struct {
	ID              string
	Icon            []byte
	IconIsTemplate  bool
	Title           string
	MonospacedTitle bool
	ToolTip         string
	Menu            *menu.Menu
}

// Tray is an icon in the menu bar or notification area.
type Tray struct {
	mu           sync.Mutex
	native       driver.Tray
	menu         *menu.Menu
	onClick      host.Listeners[func()]
	onRight      host.Listeners[func()]
	onAppearance host.Listeners[func()]
}

type trayHandler struct{ t *Tray }

func (h trayHandler) Clicked()           { host.Fire(&h.t.onClick) }
func (h trayHandler) RightClicked()      { host.Fire(&h.t.onRight) }
func (h trayHandler) AppearanceChanged() { host.Fire(&h.t.onAppearance) }

var liveTrays struct {
	mu  sync.Mutex
	set map[*Tray]struct{}
}

func activeTrayMenus() []any {
	liveTrays.mu.Lock()
	trays := make([]*Tray, 0, len(liveTrays.set))
	for t := range liveTrays.set {
		trays = append(trays, t)
	}
	liveTrays.mu.Unlock()
	var out []any
	for _, t := range trays {
		if m := t.Menu(); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// refreshTrayMenus re-snapshots and calls SetMenu on every live tray on the
// main thread so dynamic submenu changes (such as RoleOpenRecent) rebuild
// native submenus across macOS, Windows, and Linux.
func refreshTrayMenus() {
	liveTrays.mu.Lock()
	trays := make([]*Tray, 0, len(liveTrays.set))
	for t := range liveTrays.set {
		trays = append(trays, t)
	}
	liveTrays.mu.Unlock()
	for _, t := range trays {
		if t.native == nil {
			continue
		}
		if m := t.Menu(); m != nil {
			t.native.SetMenu(host.MenuSnapshot(m))
		}
	}
}

// NewTray adds an icon to the menu bar or notification area.
func NewTray(opts TrayOptions) (*Tray, error) {
	if !host.IsMainThread() {
		host.WaitReady()
	} else if !host.IsReady() {
		panic("etch: NewTray called before the application is ready; create trays in App.WhenReady")
	}
	t := &Tray{menu: opts.Menu}
	var err error
	host.OnMain(func() {
		t.native, err = host.Backend().NewTray(opts.ID, trayHandler{t})
		if err != nil {
			return
		}
		if opts.ID != "" {
			t.native.SetID(opts.ID)
		}
		if len(opts.Icon) > 0 {
			if err = t.native.SetImage(opts.Icon, opts.IconIsTemplate); err != nil {
				t.native.Destroy()
				t.native = nil
				return
			}
		}
		if opts.MonospacedTitle {
			t.native.SetTitleMonospaced(true)
		}
		if opts.Title != "" {
			t.native.SetTitle(opts.Title)
		}
		if opts.ToolTip != "" {
			t.native.SetToolTip(opts.ToolTip)
		}
		if opts.Menu != nil {
			t.native.SetMenu(host.MenuSnapshot(opts.Menu))
		}
	})
	if err != nil {
		return nil, err
	}
	if t.native == nil {
		return nil, host.ErrLoopStopped
	}
	liveTrays.mu.Lock()
	if liveTrays.set == nil {
		liveTrays.set = map[*Tray]struct{}{}
	}
	liveTrays.set[t] = struct{}{}
	liveTrays.mu.Unlock()
	return t, nil
}

// Anchor returns a flyout anchor referencing t for etch.FlyoutOptions.Tray.
func (t *Tray) Anchor() *etch.TrayAnchor {
	return host.MakeTrayAnchor(func() (driver.Tray, bool) {
		return t.native, t.native != nil
	}).(*etch.TrayAnchor)
}

func (t *Tray) do(fn func(n driver.Tray)) {
	host.OnMain(func() {
		if t.native != nil {
			fn(t.native)
		}
	})
}

// SetIcon replaces the tray icon with a PNG image.
func (t *Tray) SetIcon(png []byte, template bool) error {
	var err error
	t.do(func(n driver.Tray) { err = n.SetImage(png, template) })
	return err
}

// SetTitle sets the text next to the icon (macOS).
func (t *Tray) SetTitle(title string) { t.do(func(n driver.Tray) { n.SetTitle(title) }) }

// SetToolTip sets the hover text.
func (t *Tray) SetToolTip(tip string) { t.do(func(n driver.Tray) { n.SetToolTip(tip) }) }

// SetMenu sets the menu shown when the icon is clicked; nil removes it.
func (t *Tray) SetMenu(m *menu.Menu) {
	t.mu.Lock()
	t.menu = m
	t.mu.Unlock()
	t.do(func(n driver.Tray) { n.SetMenu(host.MenuSnapshot(t.Menu())) })
}

// Menu returns the menu last assigned via TrayOptions or SetMenu.
func (t *Tray) Menu() *menu.Menu {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.menu
}

// PopUpMenu shows the tray menu programmatically.
func (t *Tray) PopUpMenu() {
	t.do(func(n driver.Tray) { n.PopUpMenu(host.MenuSnapshot(t.Menu())) })
}

// Bounds returns the tray icon's screen rectangle.
func (t *Tray) Bounds() etch.Rectangle {
	return host.OnMainValue(func() etch.Rectangle {
		if t.native == nil {
			return etch.Rectangle{}
		}
		return etch.Rectangle(t.native.Bounds())
	})
}

// Destroy removes the tray icon.
func (t *Tray) Destroy() {
	liveTrays.mu.Lock()
	delete(liveTrays.set, t)
	liveTrays.mu.Unlock()
	host.OnMain(func() {
		if t.native != nil {
			t.native.Destroy()
			t.native = nil
		}
	})
}

// OnClick is called when the icon is clicked and has no menu.
func (t *Tray) OnClick(fn func()) func() {
	off := t.onClick.Add(fn, false)
	t.activatable()
	return func() {
		off()
		t.activatable()
	}
}

func (t *Tray) activatable() {
	t.do(func(n driver.Tray) { n.SetActivatable(t.onClick.Len() > 0) })
}

// OnRightClick is called when the icon is right-clicked.
func (t *Tray) OnRightClick(fn func()) (off func()) { return t.onRight.Add(fn, false) }

// Dark reports whether the panel/taskbar behind the icon is dark.
func (t *Tray) Dark() bool {
	return host.OnMainValue(func() bool { return t.native != nil && t.native.Dark() })
}

// OnAppearanceChange is called when the bar behind the icon changes between light and dark.
func (t *Tray) OnAppearanceChange(fn func()) (off func()) { return t.onAppearance.Add(fn, false) }
