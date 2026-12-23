//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	xdraw "golang.org/x/image/draw"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	sniWatcherDest  = "org.kde.StatusNotifierWatcher"
	sniWatcherPath  = dbus.ObjectPath("/StatusNotifierWatcher")
	sniWatcherIface = "org.kde.StatusNotifierWatcher"

	sniObjectPath = dbus.ObjectPath("/StatusNotifierItem")
	sniIface      = "org.kde.StatusNotifierItem"

	dbusMenuObjectPath = dbus.ObjectPath("/MenuBar")
	dbusMenuIface      = "com.canonical.dbusmenu"
)

var nextTraySeq atomic.Int64

type sniPixmap struct {
	Width  int32
	Height int32
	Pixels []byte
}

type sniToolTip struct {
	IconName    string
	IconPixmap  []sniPixmap
	Title       string
	Description string
}

func encodeSNIPixmap(pngData []byte, template, darkPanel bool) (sniPixmap, error) {
	if len(pngData) == 0 {
		return sniPixmap{}, fmt.Errorf("etch: empty tray icon")
	}
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return sniPixmap{}, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return sniPixmap{}, fmt.Errorf("etch: invalid tray icon dimensions")
	}
	rgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.Copy(rgba, image.Point{}, img, b, xdraw.Src, nil)

	pix := make([]byte, w*h*4)
	for y := range h {
		row := rgba.Pix[y*rgba.Stride:]
		for x := range w {
			si := x * 4
			di := (y*w + x) * 4
			r, g, bl, a := row[si], row[si+1], row[si+2], row[si+3]
			if a == 0 {
				r, g, bl = 0, 0, 0
			} else if template && darkPanel {
				r, g, bl = 255, 255, 255
			}
			// Network byte order ARGB32 (straight alpha): [A, R, G, B].
			pix[di] = a
			pix[di+1] = r
			pix[di+2] = g
			pix[di+3] = bl
		}
	}
	return sniPixmap{Width: int32(w), Height: int32(h), Pixels: pix}, nil
}

// Tray implements driver.Tray over org.kde.StatusNotifierItem and
// com.canonical.dbusmenu.
type Tray struct {
	bus         *Bus
	portal      *Portal
	handler     driver.TrayHandler
	onMenuClick func(id int)
	dispatch    func(func())

	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	conn        *dbus.Conn
	serviceName string
	unsubWatch  func()
	destroyed   bool

	id          string
	title       string
	tooltip     string
	iconPNG     []byte
	template    bool
	pixmaps     []sniPixmap
	activatable bool
	dark        bool

	hasMenu        bool
	menuRev        uint32
	menuRTL        bool
	menuNodes      map[int32]*trayMenuNode
	menuItemToDBus map[int]int32
	menuNext       int32
}

var _ driver.Tray = (*Tray)(nil)

// NewTray creates and registers a StatusNotifierItem tray icon. If id is empty,
// a stable default identifier is generated from bus.AppName() and a sequence number.
func NewTray(
	bus *Bus,
	portal *Portal,
	id string,
	handler driver.TrayHandler,
	onMenuClick func(id int),
	dispatch func(func()),
) (*Tray, error) {
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, fmt.Errorf("etch: tray requires a D-Bus session: %w: %w", driver.ErrUnsupported, err)
	}

	seq := nextTraySeq.Add(1)
	if id == "" {
		id = fmt.Sprintf("%s-%d", bus.AppName(), seq)
	}

	dark := true
	if portal != nil {
		if scheme, ok := portal.ColorScheme(); ok && scheme == 2 {
			dark = false
		}
	}

	t := &Tray{
		bus:         bus,
		portal:      portal,
		handler:     handler,
		onMenuClick: onMenuClick,
		dispatch:    dispatch,
		ctx:         ctx,
		cancel:      cancel,
		conn:        conn,
		id:          id,
		dark:        dark,
		menuRev:     1,
	}
	t.rebuildMenuLocked(nil)

	// Export SNI and DBusMenu interfaces before claiming a well-known bus name
	// so watchers cannot observe a half-exported service.
	if err := t.exportObjects(); err != nil {
		cancel()
		_ = conn.Close()
		return nil, err
	}

	svcName := fmt.Sprintf("org.kde.StatusNotifierItem-%d-%d", os.Getpid(), seq)
	reqCtx, reqCancel := context.WithTimeout(ctx, time.Second)
	var reply uint32
	err = conn.BusObject().CallWithContext(reqCtx, dbusDest+".RequestName", 0, svcName, uint32(dbus.NameFlagDoNotQueue)).Store(&reply)
	reqCancel()
	if err != nil || (dbus.RequestNameReply(reply) != dbus.RequestNameReplyPrimaryOwner && dbus.RequestNameReply(reply) != dbus.RequestNameReplyAlreadyOwner) {
		// Fall back to unique bus name if well-known name acquisition failed.
		if names := conn.Names(); len(names) > 0 {
			svcName = names[0]
		}
	}
	t.serviceName = svcName

	// Subscribe and register with StatusNotifierWatcher asynchronously so
	// NewTray does not block the UI thread on watcher D-Bus roundtrips.
	go func() {
		if t.destroyedOrCanceled() {
			return
		}
		if bus != nil {
			unsub, _ := bus.subscribeNameOwnerChangedContext(ctx, sniWatcherDest, func(_, newOwner string) {
				if newOwner != "" {
					go t.registerWithWatcher()
				}
			})
			t.mu.Lock()
			if t.destroyed {
				t.mu.Unlock()
				if unsub != nil {
					unsub()
				}
				return
			}
			t.unsubWatch = unsub
			t.mu.Unlock()
		}
		t.registerWithWatcher()
	}()
	return t, nil
}

// NotifyAppearanceChanged refreshes the tray's dark/light panel state (called
// when the Settings portal color-scheme changes).
func (t *Tray) NotifyAppearanceChanged(dark bool) {
	t.mu.Lock()
	if t.destroyed || t.dark == dark {
		t.mu.Unlock()
		return
	}
	t.dark = dark
	var pngCopy []byte
	if t.template && len(t.iconPNG) > 0 {
		pngCopy = append([]byte(nil), t.iconPNG...)
	}
	t.mu.Unlock()

	if len(pngCopy) > 0 {
		if pm, err := encodeSNIPixmap(pngCopy, true, dark); err == nil {
			t.mu.Lock()
			var conn *dbus.Conn
			if !t.destroyed && t.template && t.dark == dark && bytes.Equal(t.iconPNG, pngCopy) {
				t.pixmaps = []sniPixmap{pm}
				conn = t.conn
			}
			t.mu.Unlock()
			if conn != nil {
				_ = conn.Emit(sniObjectPath, sniIface+".NewIcon")
			}
		}
	}
	if t.handler != nil {
		t.runMain(t.handler.AppearanceChanged)
	}
}

func (t *Tray) runMain(fn func()) {
	if fn == nil || t.Destroyed() {
		return
	}
	wrapped := func() {
		if t.Destroyed() {
			return
		}
		fn()
	}
	if t.dispatch != nil {
		t.dispatch(wrapped)
	} else {
		wrapped()
	}
}

func (t *Tray) destroyedOrCanceled() bool {
	t.mu.Lock()
	dead := t.destroyed
	t.mu.Unlock()
	return dead
}

func (t *Tray) registerWithWatcher() {
	t.mu.Lock()
	if t.destroyed || t.conn == nil {
		t.mu.Unlock()
		return
	}
	conn := t.conn
	ctx := t.ctx
	arg := t.serviceName
	if strings.HasPrefix(arg, ":") {
		arg = string(sniObjectPath)
	}
	t.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = conn.Object(sniWatcherDest, sniWatcherPath).CallWithContext(
		callCtx, sniWatcherIface+".RegisterStatusNotifierItem", 0, arg,
	).Err
}

func (t *Tray) lockedPropsTable(expectedIface string, propsLocked func() map[string]dbus.Variant) map[string]any {
	getAll := func() map[string]dbus.Variant {
		t.mu.Lock()
		defer t.mu.Unlock()
		return propsLocked()
	}
	return map[string]any{
		"Get": func(iface, prop string) (dbus.Variant, *dbus.Error) {
			if iface != "" && iface != expectedIface {
				return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("unknown interface %q", iface))
			}
			v, ok := getAll()[prop]
			if !ok {
				return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("unknown property %q", prop))
			}
			return v, nil
		},
		"GetAll": func(iface string) (map[string]dbus.Variant, *dbus.Error) {
			if iface != "" && iface != expectedIface {
				return map[string]dbus.Variant{}, nil
			}
			return getAll(), nil
		},
		"Set": func(iface, prop string, _ dbus.Variant) *dbus.Error {
			return dbus.MakeFailedError(fmt.Errorf("property %s.%s is read-only", iface, prop))
		},
	}
}

func (t *Tray) exportObjects() error {
	exports := []struct {
		path    dbus.ObjectPath
		iface   string
		methods map[string]any
	}{
		{sniObjectPath, sniIface, map[string]any{
			"Activate":          t.sniActivate,
			"SecondaryActivate": func(int32, int32) *dbus.Error { return nil }, // middle-click; distinct from RightClicked
			"ContextMenu":       t.sniContextMenu,
			"Scroll":            func(int32, string) *dbus.Error { return nil },
		}},
		{sniObjectPath, dbusPropsIface, t.lockedPropsTable(sniIface, t.sniPropsLocked)},
		{sniObjectPath, "org.freedesktop.DBus.Introspectable", map[string]any{
			"Introspect": func() (string, *dbus.Error) { return sniIntrospectXML, nil },
		}},
		{dbusMenuObjectPath, dbusMenuIface, map[string]any{
			"GetLayout":          t.menuGetLayout,
			"GetGroupProperties": t.menuGetGroupProperties,
			"GetProperty":        t.menuGetProperty,
			"Event":              t.menuEvent,
			"EventGroup":         t.menuEventGroup,
			"AboutToShow":        func(int32) (bool, *dbus.Error) { return false, nil },
			"AboutToShowGroup":   func([]int32) ([]int32, []int32, *dbus.Error) { return []int32{}, []int32{}, nil },
		}},
		{dbusMenuObjectPath, dbusPropsIface, t.lockedPropsTable(dbusMenuIface, t.menuPropsLocked)},
		{dbusMenuObjectPath, "org.freedesktop.DBus.Introspectable", map[string]any{
			"Introspect": func() (string, *dbus.Error) { return dbusMenuIntrospectXML, nil },
		}},
	}
	for _, exp := range exports {
		if err := t.conn.ExportMethodTable(exp.methods, exp.path, exp.iface); err != nil {
			return err
		}
	}
	return nil
}

// --- driver.Tray implementation ---

// ID returns the tray's exported StatusNotifierItem Id.
func (t *Tray) ID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.id
}

func (t *Tray) SetID(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	t.id = id
	t.mu.Unlock()
}

func (t *Tray) Dark() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dark
}

// Destroyed reports whether Destroy has been called on the tray.
func (t *Tray) Destroyed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.destroyed
}

func (t *Tray) SetImage(pngData []byte, template bool) error {
	t.mu.Lock()
	dark := t.dark
	t.mu.Unlock()

	for {
		pm, err := encodeSNIPixmap(pngData, template, dark)
		if err != nil {
			return err
		}
		t.mu.Lock()
		if t.destroyed {
			t.mu.Unlock()
			return nil
		}
		if template && t.dark != dark {
			dark = t.dark
			t.mu.Unlock()
			continue
		}
		t.iconPNG = append([]byte(nil), pngData...)
		t.template = template
		t.pixmaps = []sniPixmap{pm}
		conn := t.conn
		t.mu.Unlock()

		if conn != nil {
			_ = conn.Emit(sniObjectPath, sniIface+".NewIcon")
		}
		return nil
	}
}

func (t *Tray) SetTitle(title string) {
	t.mu.Lock()
	if t.destroyed {
		t.mu.Unlock()
		return
	}
	t.title = title
	noTip := t.tooltip == ""
	conn := t.conn
	t.mu.Unlock()

	if conn != nil {
		_ = conn.Emit(sniObjectPath, sniIface+".NewTitle")
		if noTip {
			_ = conn.Emit(sniObjectPath, sniIface+".NewToolTip")
		}
	}
}

func (*Tray) SetTitleMonospaced(bool) {}

func (t *Tray) SetToolTip(tip string) {
	t.mu.Lock()
	if t.destroyed {
		t.mu.Unlock()
		return
	}
	t.tooltip = tip
	conn := t.conn
	t.mu.Unlock()

	if conn != nil {
		_ = conn.Emit(sniObjectPath, sniIface+".NewToolTip")
	}
}

func (t *Tray) SetMenu(m *driver.Menu) {
	t.mu.Lock()
	if t.destroyed {
		t.mu.Unlock()
		return
	}
	prevHasMenu := t.hasMenu
	t.menuRev++
	rev := t.menuRev
	t.rebuildMenuLocked(m)
	hasMenu := t.hasMenu
	activatable := t.activatable
	menuPath := t.menuObjectPathLocked()
	conn := t.conn
	t.mu.Unlock()

	if conn != nil {
		_ = conn.Emit(dbusMenuObjectPath, dbusMenuIface+".LayoutUpdated", rev, int32(0))
		if hasMenu != prevHasMenu {
			emitSNIPropsChanged(conn, map[string]dbus.Variant{
				"Menu":       dbus.MakeVariant(menuPath),
				"ItemIsMenu": dbus.MakeVariant(!activatable && hasMenu),
			})
		}
	}
}

func (t *Tray) PopUpMenu(m *driver.Menu) {
	// StatusNotifierItem hosts open the exported DBusMenu on click; updating
	// the exported menu ensures the host sees the requested menu tree.
	t.SetMenu(m)
}

func (t *Tray) SetActivatable(on bool) {
	t.mu.Lock()
	if t.destroyed || t.activatable == on {
		t.mu.Unlock()
		return
	}
	t.activatable = on
	hasMenu := t.hasMenu
	conn := t.conn
	t.mu.Unlock()

	if conn != nil {
		emitSNIPropsChanged(conn, map[string]dbus.Variant{
			"ItemIsMenu": dbus.MakeVariant(!on && hasMenu),
		})
	}
}

func (*Tray) Bounds() driver.Rect { return driver.Rect{} }

func (t *Tray) Destroy() {
	t.mu.Lock()
	if t.destroyed {
		t.mu.Unlock()
		return
	}
	t.destroyed = true
	cancel := t.cancel
	conn := t.conn
	unsub := t.unsubWatch
	t.conn = nil
	t.unsubWatch = nil
	t.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if unsub != nil {
		unsub()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// --- SNI D-Bus callbacks and properties ---

func emitSNIPropsChanged(conn *dbus.Conn, changed map[string]dbus.Variant) {
	_ = conn.Emit(sniObjectPath, dbusPropsIface+".PropertiesChanged",
		sniIface, changed, []string{},
	)
	// Plasma refreshes cached SNI properties when NewTitle is emitted.
	_ = conn.Emit(sniObjectPath, sniIface+".NewTitle")
}

func (t *Tray) sniActivate(x, y int32) *dbus.Error {
	if t.handler != nil {
		t.runMain(t.handler.Clicked)
	}
	return nil
}

func (t *Tray) sniContextMenu(x, y int32) *dbus.Error {
	if t.handler != nil {
		t.runMain(t.handler.RightClicked)
	}
	return nil
}

func (t *Tray) sniPropsLocked() map[string]dbus.Variant {
	pix := t.pixmaps
	if pix == nil {
		pix = []sniPixmap{}
	}
	emptyPix := []sniPixmap{}
	tipTitle := t.tooltip
	if tipTitle == "" {
		tipTitle = t.title
	}
	return map[string]dbus.Variant{
		"Category":            dbus.MakeVariant("ApplicationStatus"),
		"Id":                  dbus.MakeVariant(t.id),
		"Title":               dbus.MakeVariant(t.title),
		"Status":              dbus.MakeVariant("Active"),
		"WindowId":            dbus.MakeVariant(int32(0)),
		"IconName":            dbus.MakeVariant(""),
		"IconPixmap":          dbus.MakeVariant(pix),
		"OverlayIconName":     dbus.MakeVariant(""),
		"OverlayIconPixmap":   dbus.MakeVariant(emptyPix),
		"AttentionIconName":   dbus.MakeVariant(""),
		"AttentionIconPixmap": dbus.MakeVariant(emptyPix),
		"AttentionMovieName":  dbus.MakeVariant(""),
		"ToolTip":             dbus.MakeVariant(sniToolTip{IconPixmap: emptyPix, Title: tipTitle}),
		"ItemIsMenu":          dbus.MakeVariant(!t.activatable && t.hasMenu),
		"Menu":                dbus.MakeVariant(t.menuObjectPathLocked()),
	}
}

const dbusStandardIntrospectXML = `  <interface name="org.freedesktop.DBus.Introspectable">
    <method name="Introspect"><arg name="data" type="s" direction="out"/></method>
  </interface>
  <interface name="org.freedesktop.DBus.Properties">
    <method name="Get"><arg name="interface" type="s" direction="in"/><arg name="propname" type="s" direction="in"/><arg name="value" type="v" direction="out"/></method>
    <method name="GetAll"><arg name="interface" type="s" direction="in"/><arg name="props" type="a{sv}" direction="out"/></method>
    <method name="Set"><arg name="interface" type="s" direction="in"/><arg name="propname" type="s" direction="in"/><arg name="value" type="v" direction="in"/></method>
  </interface>
`

const sniIntrospectXML = "<node>\n" + dbusStandardIntrospectXML + `  <interface name="org.kde.StatusNotifierItem">
    <method name="Activate"><arg name="x" type="i" direction="in"/><arg name="y" type="i" direction="in"/></method>
    <method name="SecondaryActivate"><arg name="x" type="i" direction="in"/><arg name="y" type="i" direction="in"/></method>
    <method name="ContextMenu"><arg name="x" type="i" direction="in"/><arg name="y" type="i" direction="in"/></method>
    <method name="Scroll"><arg name="delta" type="i" direction="in"/><arg name="orientation" type="s" direction="in"/></method>
    <signal name="NewTitle"/>
    <signal name="NewIcon"/>
    <signal name="NewToolTip"/>
    <signal name="NewStatus"><arg name="status" type="s"/></signal>
    <property name="Category" type="s" access="read"/>
    <property name="Id" type="s" access="read"/>
    <property name="Title" type="s" access="read"/>
    <property name="Status" type="s" access="read"/>
    <property name="WindowId" type="i" access="read"/>
    <property name="IconName" type="s" access="read"/>
    <property name="IconPixmap" type="a(iiay)" access="read"/>
    <property name="OverlayIconName" type="s" access="read"/>
    <property name="OverlayIconPixmap" type="a(iiay)" access="read"/>
    <property name="AttentionIconName" type="s" access="read"/>
    <property name="AttentionIconPixmap" type="a(iiay)" access="read"/>
    <property name="AttentionMovieName" type="s" access="read"/>
    <property name="ToolTip" type="(sa(iiay)ss)" access="read"/>
    <property name="ItemIsMenu" type="b" access="read"/>
    <property name="Menu" type="o" access="read"/>
  </interface>
</node>`
