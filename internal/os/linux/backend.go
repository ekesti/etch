//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"cmp"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/wlx"
	wldata "ekesti.dev/wlx/data"
	wlglobals "ekesti.dev/wlx/globals"
	wlime "ekesti.dev/wlx/ime"
	wlloop "ekesti.dev/wlx/loop"
	wloutput "ekesti.dev/wlx/output"
	"ekesti.dev/wlx/proto/core"
	wlseat "ekesti.dev/wlx/seat"
	wlshm "ekesti.dev/wlx/shm"
	wlsurf "ekesti.dev/wlx/surface"
	wlsys "ekesti.dev/wlx/sys"
	wlxkb "ekesti.dev/wlx/xkb"
	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/linux/xdg"
)

type errWayland string

func (e errWayland) Error() string { return "wayland: " + string(e) }

const (
	defaultRepeatDelay     = 500 * time.Millisecond
	defaultRepeatRate      = 25
	defaultDoubleClickTime = 400 * time.Millisecond
	defaultDoubleClickDist = 5

	// org.freedesktop.appearance color-scheme values.
	portalColorSchemeNone  = 0
	portalColorSchemeDark  = 1
	portalColorSchemeLight = 2
)

// Backend is the native Wayland + D-Bus/XDG driver.Backend for Linux.
type Backend struct {
	conn        wlx.Transport
	wl          *wlglobals.Globals
	loop        *wlloop.Loop
	repeatTimer *wlloop.Timer
	frameTimer  *wlloop.Timer
	outputs     *wloutput.Manager
	seatMgr     *wlseat.Manager
	dataDev     *wldata.Device
	ime         *wlime.Client
	xkb         *wlxkb.State
	imeSync     imeSyncCache

	// Tracking state.
	h                    driver.AppHandler
	appName              string
	appID                string
	background           bool
	windows              map[uint32]*window
	chromeSurfaces       map[uint32]chromeSurface
	pointerFocus         *window
	chromePointer        chromeSurface
	keyboardFocus        *window
	chromeKeyboard       chromeSurface
	textInputFocus       *window
	touchPts             touchPoints
	pointerX             float64
	pointerY             float64
	pointerButtons       uint8
	swallowedButtons     uint8
	mods                 driver.Modifiers
	heldModSides         uint8
	lastEnterSerial      uint32
	lastButtonSerial     uint32
	lastPressSerial      uint32
	lastPressButtonMask  uint8
	lastInputSerial      uint32
	lastUserEventSerial  uint32
	lastUserEventKind    uint8
	keyEventSeq          uint64
	repeatDelay          time.Duration
	repeatRate           int
	repeatKey            uint32
	repeatActive         bool
	imeComposing         bool
	imeComposingClient   driver.TextInputClient
	imeComposingGen      uint64
	imeInDone            bool
	hasChromeTouch       bool
	chromeTouchSlot      int32
	chromeTouchSurf      chromeSurface
	chromeTouchX         float64
	chromeTouchY         float64
	popupRepositionToken uint32
	pendingToken         string
	appHidden            bool
	activePopup          *popupMenu
	activeModal          *messageBox
	loopErr           error
	quitting          atomic.Bool
	quitMu            sync.Mutex
	quitCh            chan struct{}
	frameTimerArmed   bool
	xdgInitWG         sync.WaitGroup
	bgNotifyWG        sync.WaitGroup
	pendingDoneMu     sync.Mutex
	pendingDoneClosed bool
	pendingDone       map[uint64]func()
	pendingDoneSeq    uint64

	// Software cursor fallback for compositors without wp_cursor_shape_manager_v1.
	cursorSurf          core.Surface
	cursorShm           *wlshm.Ring
	cursorRenderedKind  uint8
	cursorRenderedScale int32
	cursorCommitted     bool

	// Theme & launcher state.
	themeSource string
	badge       string
	progress    float64
	showingProg bool

	// D-Bus / XDG periphery.
	bus       *xdg.Bus
	portal    *xdg.Portal
	notify    *xdg.Notifications
	power     *xdg.Power
	network   *xdg.Network
	secrets   *xdg.Secrets
	atspi     *xdg.ATSPI
	clip      *wlClipboard
	nextWinID uint64
	traysMu   sync.Mutex
	traySeq   int
	trays     []*xdg.Tray
}

var (
	_ driver.Backend              = (*Backend)(nil)
	_ driver.WindowButtonsBackend = (*Backend)(nil)
)

// New returns a new native Wayland backend.
func New() driver.Backend {
	return &Backend{
		wl:             &wlglobals.Globals{},
		windows:        map[uint32]*window{},
		chromeSurfaces: map[uint32]chromeSurface{},
		repeatDelay:    defaultRepeatDelay,
		repeatRate:     defaultRepeatRate,
		secrets:        xdg.NewSecrets(),
	}
}

func (*Backend) Name() string { return "linux/wayland" }

func (b *Backend) seat() core.Seat {
	if b.seatMgr == nil {
		return core.Seat{}
	}
	return b.seatMgr.Seat()
}

func (b *Backend) flush() {
	if b.conn != nil {
		_ = b.conn.TryFlush()
	}
}

func (b *Backend) unmapSurface(s core.Surface) {
	wlsurf.Unmap(s)
	b.flush()
}

func (b *Backend) Init(h driver.AppHandler, opts driver.AppOptions) error {
	runtime.LockOSThread()

	b.h = h
	b.background = opts.Background
	b.appName = opts.Name
	if b.appName == "" {
		b.appName = "Etch"
	}
	b.appID = xdg.DesktopEntryID()

	conn, err := wlsys.Connect(wlx.Options{})
	if err != nil {
		return fmt.Errorf("wayland: connect failed (is WAYLAND_DISPLAY set?): %w", err)
	}
	b.conn = conn

	if xkb, err := wlxkb.New(); err == nil {
		b.xkb = xkb
	}

	b.initWayland()
	if err := b.initLoop(); err != nil {
		b.cleanup()
		return err
	}
	b.initXDG()

	wl, err := wlglobals.Bind(conn, b.outputs, b.seatMgr, dataDeviceGlobalProxy{clip: b.clip, dev: b.dataDev}, b.ime)
	if err != nil {
		b.cleanup()
		return err
	}
	b.wl = wl
	if b.seatMgr.HasKeyboard() {
		if err := conn.Roundtrip(); err != nil {
			b.cleanup()
			return fmt.Errorf("wayland: keyboard roundtrip: %w", err)
		}
	}

	if b.wl.Compositor.IsZero() || b.wl.XdgWmBase.IsZero() {
		b.cleanup()
		return errWayland("compositor missing required wl_compositor or xdg_wm_base")
	}

	b.startXDGWatchers()
	return nil
}

func (b *Backend) initWayland() {
	b.clip = newClipboard(b)
	b.outputs = wloutput.New(b.conn, wloutput.Handler{
		OnDone:   func(info *wloutput.Info) { b.onOutputUpdated(info.Output.ID(), false) },
		OnRemove: func(outID uint32) { b.onOutputUpdated(outID, true) },
	})
	b.dataDev = wldata.New(b.conn, wldata.Handler{
		OnSelection: b.clip.onSelectionChanged,
		DnDEnter:    b.clip.onDnDEnter,
		DnDMotion:   b.clip.onDnDMotion,
		DnDLeave:    b.clip.onDnDLeave,
		DnDDrop:     b.clip.onDnDDrop,
	})
	b.ime = wlime.New(b.conn, wlime.Handler{
		Enter:     b.onTextInputEnter,
		Leave:     b.onTextInputLeave,
		Done:      b.onTextInputDone,
		SyncError: b.onTextInputSyncError,
	})
	b.seatMgr = wlseat.New(b.conn, wlseat.Handler{
		OnSeat: func(s core.Seat) {
			b.dataDev.BindSeat(s)
			if b.clip != nil {
				b.clip.onSeatBound()
			}
			b.ime.BindSeat(s)
		},
		OnSeatRemoved: b.onSeatRemoved,
		OnCapabilities: func(caps uint32) {
			if caps&core.SeatCapabilityPointer == 0 {
				b.resetPointerState()
			}
			if caps&core.SeatCapabilityKeyboard == 0 {
				b.resetKeyboardState(true)
			}
			if caps&core.SeatCapabilityTouch == 0 {
				b.resetTouchState()
			}
		},
		PointerEnter:       b.onPointerEnter,
		PointerLeave:       b.onPointerLeave,
		PointerMotion:      b.onPointerMotion,
		PointerButton:      b.onPointerButton,
		PointerAxis:        b.onPointerAxis,
		KeyboardKeymap:     b.onKeyboardKeymap,
		KeyboardEnter:      b.onKeyboardEnter,
		KeyboardLeave:      b.onKeyboardLeave,
		KeyboardKey:        b.onKeyboardKey,
		KeyboardModifiers:  b.onKeyboardModifiers,
		KeyboardRepeatInfo: b.onKeyboardRepeatInfo,
		TouchDown:          b.onTouchDown,
		TouchUp:            b.onTouchUp,
		TouchMotion:        b.onTouchMotion,
		TouchCancel:        b.onTouchCancel,
	})
}

func (b *Backend) initLoop() error {
	lp, err := wlloop.New(b.conn, func() {
		if b.h != nil {
			b.h.Dispatch()
		}
	})
	if err != nil {
		return err
	}
	b.loop = lp
	if b.repeatTimer, err = lp.AddTimer(b.onKeyRepeatTick); err != nil {
		return err
	}
	if b.frameTimer, err = lp.AddTimer(b.onFrameTimerTick); err != nil {
		return err
	}
	return nil
}

// initXDG wires pure-Go D-Bus/XDG periphery, marshaling callbacks onto the
// Wayland epoll main thread.
func (b *Backend) initXDG() {
	post := func(fn func()) { b.loop.Post(fn) }
	b.bus = xdg.NewBus(post)
	b.bus.SetAppName(b.appName)
	b.portal = xdg.NewPortal(b.bus)
	b.portal.SetHotkeyCallbacks(
		func(id int, token string) {
			b.WithActivationToken(token, func() {
				if b.h != nil {
					b.h.HotkeyPressed(id)
				}
			})
		},
		func(id int, trigger string) {
			if b.h != nil {
				b.h.HotkeyBound(id, trigger)
			}
		},
	)
	b.notify = xdg.NewNotifications(b.bus, func(id string) {
		if b.h != nil {
			b.h.NotificationClicked(id)
		}
	})
	b.power = xdg.NewPower(b.bus, b.portal, func(ev string) {
		if b.h != nil {
			b.h.PowerEvent(ev)
		}
	})
	b.network = xdg.NewNetwork(b.bus, func(st driver.NetworkStatus) {
		if b.h != nil {
			b.h.NetworkChanged(st)
		}
	})
	b.atspi = xdg.NewATSPI(b.bus, post, func(on bool) {
		notify := func() {
			if b.Stopping() {
				return
			}
			kind := driver.AccessibilityOff
			if on {
				kind = driver.AccessibilityOn
			}
			for _, w := range b.windows {
				if !w.closed && w.h != nil {
					w.h.SurfaceEvent(driver.SurfaceEvent{Kind: kind})
				}
			}
		}
		if b.loop != nil && !b.loop.IsMainThread() {
			post(notify)
			return
		}
		notify()
	})
}

// startXDGWatchers subscribes to Desktop Portal settings, AT-SPI2 status,
// power signals, and warms D-Bus/font caches off the main thread so startup
// and subsequent UI-thread queries do not block on D-Bus/subprocess roundtrips.
func (b *Backend) startXDGWatchers() {
	portal, atspi, power, notify := b.portal, b.atspi, b.power, b.notify
	if portal == nil && atspi == nil && power == nil && notify == nil {
		return
	}
	b.xdgInitWG.Add(1)
	go func() {
		defer b.xdgInitWG.Done()
		if b.Stopping() {
			return
		}
		if portal != nil {
			portal.WatchSettings(b.onPortalSettingChanged)
			if !b.Stopping() {
				_ = portal.Version(xdg.GlobalShortcutsPortalIface)
			}
		}
		if b.Stopping() {
			return
		}
		if notify != nil {
			_ = notify.Supported()
		}
		if b.Stopping() {
			return
		}
		if b.bus != nil {
			_ = b.bus.ServiceAvailable(xdg.SNIWatcherDest)
			if !b.Stopping() {
				_ = b.bus.ServiceAvailable(xdg.SecretServiceDest)
			}
		}
		if b.Stopping() {
			return
		}
		if atspi != nil {
			atspi.Watch()
		}
		if b.Stopping() {
			return
		}
		if power != nil {
			power.WatchShutdown(func() {
				if b.Stopping() {
					return
				}
				if b.h != nil {
					b.h.Terminating()
				}
				b.Quit()
			})
		}
		if b.Stopping() {
			return
		}
		chromeFonts.Warmup()
	}()
}

func (b *Backend) onOutputUpdated(outID uint32, removed bool) {
	for _, w := range b.windows {
		w.refreshValid = false
		if !w.outputs[outID] {
			continue
		}
		if removed {
			delete(w.outputs, outID)
		}
		if !w.closed && w.fractionalScale.IsZero() {
			w.syncOutputScale()
		}
	}
	if b.h != nil {
		b.h.DisplaysChanged()
	}
}

func (b *Backend) onPortalSettingChanged(ns, key string, _ dbus.Variant) {
	if b.Stopping() {
		return
	}
	if ns != xdg.AppearanceSettingsNS && ns != xdg.GnomeInterfaceSettingsNS && ns != xdg.GnomeWMSettingsNS {
		return
	}
	if (ns == xdg.AppearanceSettingsNS || ns == xdg.GnomeInterfaceSettingsNS) && key == "color-scheme" {
		dark := true
		if scheme, ok := b.portal.ColorScheme(); ok && scheme == portalColorSchemeLight {
			dark = false
		}
		for _, tr := range b.liveTrays() {
			tr.NotifyAppearanceChanged(dark)
		}
	}
	buttonLayoutChanged := ns == xdg.GnomeWMSettingsNS && key == "button-layout"
	for _, w := range b.windows {
		w.onSettingsChanged(buttonLayoutChanged)
	}
	if b.h != nil {
		b.h.ThemeChanged()
	}
}

func (b *Backend) onFrameTimerTick() {
	b.frameTimerArmed = false
	var buf [8]*window
	due := buf[:0]
	for _, w := range b.windows {
		if !w.closed && w.frameRequested && w.frameImmediate {
			due = append(due, w)
		}
	}
	for _, w := range due {
		if !w.closed && w.frameRequested && w.frameImmediate {
			w.deliverFrame(w.framePacedWake)
		}
	}
}

func (b *Backend) stepLoop() error {
	if b.loopErr != nil {
		return b.loopErr
	}
	if b.loop == nil || b.loop.Quitting() {
		return nil
	}
	if err := b.loop.Step(); err != nil {
		b.loopErr = err
		b.markQuitting()
		return err
	}
	return nil
}

func (b *Backend) grabSerial() uint32 {
	if b.lastUserEventSerial != 0 {
		return b.lastUserEventSerial
	}
	if b.lastPressSerial != 0 {
		return b.lastPressSerial
	}
	return b.lastInputSerial
}

func (b *Backend) Run() error {
	if b.h != nil {
		b.h.Ready()
	}
	for !b.loop.Quitting() && b.loopErr == nil {
		if err := b.stepLoop(); err != nil {
			b.cleanup()
			return err
		}
	}
	err := b.loopErr
	b.cleanup()
	return err
}

func (b *Backend) quitSignal() <-chan struct{} {
	b.quitMu.Lock()
	if b.quitCh == nil {
		b.quitCh = make(chan struct{})
		if b.quitting.Load() {
			close(b.quitCh)
		}
	}
	ch := b.quitCh
	b.quitMu.Unlock()
	return ch
}

func (b *Backend) markQuitting() {
	b.quitting.Store(true)
	b.quitMu.Lock()
	if b.quitCh == nil {
		b.quitCh = make(chan struct{})
		close(b.quitCh)
	} else {
		select {
		case <-b.quitCh:
		default:
			close(b.quitCh)
		}
	}
	b.quitMu.Unlock()
}

func (b *Backend) Quit() {
	b.markQuitting()
	if b.loop != nil {
		b.loop.Quit()
	}
}

// Stopping reports whether the Wayland event loop is quitting or has failed.
func (b *Backend) Stopping() bool {
	return b.quitting.Load() || (b.loop != nil && b.loop.Quitting())
}

// postOrFinishOnStop posts fn to the Wayland main loop while guaranteeing fn
// still runs exactly once if the loop quits or closes before draining it.
func (b *Backend) postOrFinishOnStop(fn func()) {
	if fn == nil {
		return
	}
	b.pendingDoneMu.Lock()
	if b.pendingDoneClosed || b.Stopping() || b.loop == nil {
		b.pendingDoneMu.Unlock()
		fn()
		return
	}
	b.pendingDoneSeq++
	id := b.pendingDoneSeq
	if b.pendingDone == nil {
		b.pendingDone = map[uint64]func(){}
	}
	b.pendingDone[id] = fn
	b.pendingDoneMu.Unlock()

	b.loop.Post(func() {
		b.pendingDoneMu.Lock()
		cb := b.pendingDone[id]
		delete(b.pendingDone, id)
		b.pendingDoneMu.Unlock()
		if cb != nil {
			cb()
		}
	})
}

func (b *Backend) drainPendingDone() {
	b.pendingDoneMu.Lock()
	b.pendingDoneClosed = true
	leftover := b.pendingDone
	b.pendingDone = nil
	b.pendingDoneMu.Unlock()
	for _, cb := range leftover {
		cb()
	}
}

func (b *Backend) cleanup() {
	b.markQuitting()
	// Stop portal/AT-SPI/D-Bus background watchers and wait for startup warmup
	// before tearing down windows so no concurrent D-Bus/portal goroutine can
	// race against window or chrome destruction.
	if b.portal != nil {
		b.portal.Close()
	}
	if b.atspi != nil {
		b.atspi.Close()
	}
	if b.bus != nil {
		b.bus.Close()
	}
	b.xdgInitWG.Wait()
	b.bgNotifyWG.Wait()
	b.drainPendingDone()

	b.abortActivePopup()
	// Close child popups deepest-first before their parent toplevel/layer
	// surfaces so compositors never raise xdg_wm_base::not_the_topmost_popup
	// or defunct_surfaces errors.
	var popups, others []*window
	for _, w := range b.windows {
		if !w.xdgPopup.IsZero() {
			popups = append(popups, w)
		} else {
			others = append(others, w)
		}
	}
	slices.SortFunc(popups, func(a, c *window) int {
		if da, dc := a.popupDepth(), c.popupDepth(); da != dc {
			return dc - da
		}
		return cmp.Compare(c.id, a.id)
	})
	for _, w := range popups {
		w.Close()
	}
	for _, w := range others {
		w.Close()
	}
	b.traysMu.Lock()
	trays := b.trays
	b.trays = nil
	b.traysMu.Unlock()
	for _, tr := range trays {
		tr.Destroy()
	}
	if b.clip != nil {
		b.clip.Close()
	}
	b.destroyCursorSurface()
	if b.xkb != nil {
		b.xkb.Close()
		b.xkb = nil
	}
	if b.ime != nil {
		b.ime.Close()
	}
	if b.loop != nil {
		b.loop.Close()
		b.repeatTimer = nil
		b.frameTimer = nil
		b.frameTimerArmed = false
	}
	if b.outputs != nil {
		b.outputs.Close()
	}
	if b.conn != nil {
		_ = b.conn.Close()
		b.conn = nil
	}
}

func (b *Backend) IsMainThread() bool {
	return b.loop.IsMainThread()
}

func (b *Backend) Signal() {
	b.loop.Signal()
}

func (b *Backend) Step() {
	if b.Stopping() {
		return
	}
	_ = b.stepLoop()
}

func (b *Backend) Wake() {
	b.loop.Wake()
}

func (*Backend) SetApplicationMenu(*driver.Menu) {}
func (b *Backend) PopupMenu(m *driver.Menu, w driver.Window, pos *driver.Point) {
	b.showPopupMenu(m, w, pos)
}
func (b *Backend) pruneTraysLocked() {
	b.trays = slices.DeleteFunc(b.trays, func(tr *xdg.Tray) bool {
		return tr == nil || tr.Destroyed()
	})
}

func (b *Backend) liveTrays() []*xdg.Tray {
	b.traysMu.Lock()
	b.pruneTraysLocked()
	trays := append([]*xdg.Tray(nil), b.trays...)
	b.traysMu.Unlock()
	return trays
}

func (b *Backend) UpdateMenuItem(item *driver.MenuItem) {
	if item == nil {
		return
	}
	for _, tr := range b.liveTrays() {
		tr.UpdateItem(item)
	}
}

func (b *Backend) App() driver.AppController                 { return appController{b} }
func (b *Backend) Dialogs() driver.Dialogs                   { return dialogs{b} }
func (b *Backend) Clipboard() driver.Clipboard               { return b.clip }
func (b *Backend) Shell() driver.Shell                       { return shell{b} }
func (b *Backend) Screen() driver.Screen                     { return screen{b} }
func (b *Backend) Theme() driver.Theme                       { return theme{b} }
func (b *Backend) Power() driver.Power                       { return b.power }
func (b *Backend) Network() driver.Network                   { return b.network }
func (b *Backend) Secrets() driver.Secrets                   { return b.secrets }
func (*Backend) Applications() ([]driver.Application, error) { return xdg.Applications() }

// trayName builds a stable, collision-free StatusNotifierItem Id from the
// caller-supplied id, program name, and tray sequence number.
func (b *Backend) trayName(id, prog string, seq int) string {
	if prog == "" {
		prog = "etch"
	}
	base := prog + "-" + id
	if id == "" {
		base = prog + "-" + strconv.Itoa(seq)
	}
	used := func(name string) bool {
		for _, tr := range b.trays {
			if tr != nil && !tr.Destroyed() && tr.ID() == name {
				return true
			}
		}
		return false
	}
	if !used(base) {
		return base
	}
	for n := 2; ; n++ {
		cand := base + "-" + strconv.Itoa(n)
		if !used(cand) {
			return cand
		}
	}
}

func (b *Backend) NewTray(id string, h driver.TrayHandler) (driver.Tray, error) {
	b.traysMu.Lock()
	b.pruneTraysLocked()
	b.traySeq++
	name := b.trayName(id, b.appName, b.traySeq)
	b.traysMu.Unlock()

	tr, err := xdg.NewTray(b.bus, b.portal, name, h, func(itemID int) {
		if b.h != nil {
			b.h.MenuItemClicked(itemID)
		}
	}, func(fn func()) {
		if b.loop != nil {
			b.loop.Post(fn)
		} else {
			fn()
		}
	})
	if err != nil {
		return nil, err
	}
	b.traysMu.Lock()
	b.trays = append(b.trays, tr)
	b.traysMu.Unlock()
	return tr, nil
}

func (b *Backend) RegisterHotkey(id int, acc, description string) error {
	return b.portal.RegisterHotkey(id, acc, description)
}

func (b *Backend) UnregisterHotkey(id int) {
	b.portal.UnregisterHotkey(id)
}

var _ driver.CapabilityBackend = (*Backend)(nil)

func (b *Backend) NotificationsSupported() bool { return b.notify.Supported() }

// Capabilities reports desktop features supported on the current Linux session.
func (b *Backend) Capabilities() driver.Capability {
	caps := driver.CapClipboardWatch | driver.CapTrash | driver.CapLoginItem
	if b.bus != nil {
		if b.bus.ServiceAvailable(xdg.SNIWatcherDest) {
			caps |= driver.CapTray
		}
		if b.bus.ServiceAvailable(xdg.SecretServiceDest) {
			caps |= driver.CapSecrets
		}
	}
	if b.portal != nil && b.portal.Version(xdg.GlobalShortcutsPortalIface) > 0 {
		caps |= driver.CapGlobalShortcut
	}
	return caps
}
func cloneDriverNotification(n *driver.Notification) *driver.Notification {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Image) > 0 {
		cp.Image = append([]byte(nil), n.Image...)
	}
	if n.Sender != nil {
		s := *n.Sender
		if len(n.Sender.Avatar) > 0 {
			s.Avatar = append([]byte(nil), n.Sender.Avatar...)
		}
		cp.Sender = &s
	}
	return &cp
}

func (b *Backend) ShowNotification(n *driver.Notification, done func(error)) {
	if b.notify == nil {
		if done != nil {
			done(driver.ErrUnsupported)
		}
		return
	}
	if b.Stopping() {
		if done != nil {
			done(errors.New("etch: event loop stopped"))
		}
		return
	}
	notifCopy := cloneDriverNotification(n)
	b.bgNotifyWG.Add(1)
	go func() {
		defer b.bgNotifyWG.Done()
		err := b.notify.Show(notifCopy)
		if done == nil {
			return
		}
		var once sync.Once
		finish := func() { once.Do(func() { done(err) }) }
		b.postOrFinishOnStop(finish)
	}()
}
func (b *Backend) RemoveNotification(id string) { b.notify.Remove(id) }
func (b *Backend) RemoveAllNotifications()      { b.notify.RemoveAll() }

// WindowButtons implements driver.WindowButtonsBackend.
func (b *Backend) WindowButtons() (leading, trailing []string) {
	if isTilingDesktop() {
		return nil, nil
	}
	start, end := b.portal.ButtonLayout()
	return parseButtonTokens(start, false), parseButtonTokens(end, false)
}

func (b *Backend) doubleClick() driver.DoubleClick {
	if b.portal != nil {
		return b.portal.DoubleClick()
	}
	return driver.DoubleClick{Time: defaultDoubleClickTime, DX: defaultDoubleClickDist, DY: defaultDoubleClickDist}
}

func (b *Backend) hasFocusedWindow() bool {
	for _, w := range b.windows {
		if w.focused && !w.closed {
			return true
		}
	}
	return false
}

func (b *Backend) suppressActivation() bool {
	return b != nil && b.background && !b.hasFocusedWindow()
}

func (b *Backend) activateWithPendingToken(w *window) {
	if b.pendingToken == "" || b.wl.Activation.IsZero() || w == nil || w.surface.IsZero() {
		return
	}
	tok := b.pendingToken
	b.pendingToken = ""
	_ = b.wl.Activation.Activate(tok, w.surface)
	b.flush()
}

func (b *Backend) WithActivationToken(token string, fn func()) {
	prev := b.pendingToken
	b.pendingToken = token
	defer func() { b.pendingToken = prev }()
	fn()
}

func (b *Backend) setProgress(state string, value float64) {
	b.showingProg = state != "" && state != "none"
	if state == "indeterminate" {
		value = 1
	} else {
		value = min(max(value, 0), 1)
	}
	b.progress = value
	xdg.UpdateLauncherEntry(b.bus, b.progress, b.showingProg, b.badge)
}

// --- AppController ---

type appController struct{ b *Backend }

func (appController) SetActivationPolicy(string) {}
func (a appController) Activate() {
	for _, w := range a.b.windows {
		if w.visible && !w.closed {
			a.b.activateWithPendingToken(w)
			return
		}
	}
}
func (appController) AllowForeground() {}
func (a appController) WithActivationToken(token string, fn func()) {
	a.b.WithActivationToken(token, fn)
}
func (a appController) Hide() {
	a.b.appHidden = true
	for _, w := range a.b.windows {
		if !w.closed && w.visible {
			w.appHid = true
			w.Hide()
		}
	}
}
func (a appController) Unhide() {
	a.b.appHidden = false
	for _, w := range a.b.windows {
		if !w.closed && w.appHid {
			w.appHid = false
			w.Show()
		}
	}
}
func (a appController) IsHidden() bool { return a.b.appHidden }
func (a appController) IsActive() bool { return a.b.hasFocusedWindow() }
func (a appController) SetBadge(label string) {
	a.b.badge = label
	xdg.UpdateLauncherEntry(a.b.bus, a.b.progress, a.b.showingProg, a.b.badge)
}
func (a appController) Badge() string                         { return a.b.badge }
func (appController) Bounce(bool) int                         { return 0 }
func (appController) CancelBounce(int)                        {}
func (appController) SetDockIcon([]byte) error                { return driver.ErrUnsupported }
func (appController) SetDockMenu(*driver.Menu)                {}
func (appController) ShowAboutPanel(driver.AboutPanelOptions) {}
func (appController) RegisterURLScheme(scheme, id, name string) error {
	return xdg.RegisterURLScheme(scheme, id, name)
}
func (appController) UnregisterURLScheme(scheme, id, name string) error {
	return xdg.UnregisterURLScheme(scheme, id, name)
}
func (appController) IsURLSchemeRegistered(scheme, id, name string) bool {
	return xdg.IsURLSchemeRegistered(scheme, id)
}
func (appController) SetOpenAtLogin(open bool, id, name, arg string) error {
	return xdg.SetOpenAtLogin(open, id, name, arg)
}
func (appController) OpenAtLogin(id, name, arg string) bool { return xdg.OpenAtLogin(id) }
func (appController) OpenedAtLogin() bool                   { return false }
func (appController) Package() (driver.PackageInfo, bool)   { return driver.PackageInfo{}, false }
func (appController) AddRecentDocument(string) error        { return driver.ErrUnsupported }
func (appController) ClearRecentDocuments() error           { return driver.ErrUnsupported }
func (appController) SetJumpList(driver.JumpList) error     { return driver.ErrUnsupported }

// --- Dialogs (Portal FileChooser) ---

type dialogs struct{ b *Backend }

func (d dialogs) ShowOpenDialog(parent driver.Window, opts *driver.OpenDialogOptions, cb func([]string, error)) {
	pw, _ := parent.(*window)
	pw.exportForeignHandle(func(parentID string, unexport func()) {
		d.b.portal.ShowOpenDialog(parentID, opts, func(paths []string, err error) {
			if unexport != nil {
				unexport()
			}
			cb(paths, err)
		})
	})
}

func (d dialogs) ShowSaveDialog(parent driver.Window, opts *driver.SaveDialogOptions, cb func(string, error)) {
	pw, _ := parent.(*window)
	pw.exportForeignHandle(func(parentID string, unexport func()) {
		d.b.portal.ShowSaveDialog(parentID, opts, func(path string, err error) {
			if unexport != nil {
				unexport()
			}
			cb(path, err)
		})
	})
}

func (d dialogs) ShowMessageBox(parent driver.Window, opts *driver.MessageBoxOptions, cb func(driver.MessageBoxResult, error)) {
	d.b.showMessageBox(parent, opts, cb)
}

// --- Shell ---

type shell struct{ b *Backend }

func (s shell) OpenExternal(url string) error {
	return xdg.OpenExternal(s.b.bus, url, s.b.pendingToken)
}
func (s shell) OpenPath(path string) error { return xdg.OpenPath(s.b.bus, path, s.b.pendingToken) }
func (s shell) ShowItemInFolder(path string) error {
	return xdg.ShowItemInFolder(s.b.bus, path, s.b.pendingToken)
}
func (shell) TrashItem(path string) error                       { return xdg.TrashItem(path) }
func (shell) TrashItemResult(path string) (string, error)       { return xdg.TrashItemResult(path) }
func (shell) PreviewItem(string) error                          { return driver.ErrUnsupported }
func (shell) Beep()                                             {}
func (s shell) FileIcon(path string, size int) ([]byte, error) {
	return xdg.FileIconWithTheme(path, s.b.portal.IconTheme(), size)
}
func (s shell) TypeIcon(ext string, size int) ([]byte, error) {
	return xdg.TypeIconWithTheme(ext, s.b.portal.IconTheme(), size)
}
func (s shell) OpenApplication(path string) error               { return xdg.OpenApplication(path, s.b.pendingToken) }
func (shell) DefaultApp(url string) (driver.Application, error) { return xdg.DefaultApp(url) }

// --- Screen ---

type screen struct{ b *Backend }

func (s screen) Displays() []driver.Display {
	if s.b.outputs == nil {
		return nil
	}
	list := s.b.outputs.List()
	out := make([]driver.Display, 0, len(list))
	for i, o := range list {
		x, y, w, h := o.LogicalBounds()
		rect := driver.Rect{X: x, Y: y, Width: w, Height: h}
		out = append(out, driver.Display{
			ID:          int64(o.NameID),
			Label:       o.Label,
			Bounds:      rect,
			WorkArea:    rect,
			ScaleFactor: o.ScaleFactor(),
			Rotation:    o.RotationDegrees(),
			Internal:    o.IsInternal(),
			Primary:     i == 0,
		})
	}
	return out
}

func (s screen) CursorPoint() driver.Point {
	return driver.Point{X: int(s.b.pointerX), Y: int(s.b.pointerY)}
}

// --- Theme ---

type theme struct{ b *Backend }

func (t theme) IsDark() bool {
	switch t.b.themeSource {
	case "light":
		return false
	case "dark":
		return true
	}
	return t.SystemIsDark()
}

func (t theme) SystemIsDark() bool {
	if scheme, ok := t.b.portal.ColorScheme(); ok && scheme != portalColorSchemeNone {
		return scheme == portalColorSchemeDark
	}
	return false
}

func (t theme) SetSource(source string) {
	t.b.themeSource = source
	for _, w := range t.b.windows {
		if !w.closed {
			w.renderChrome()
		}
	}
	if t.b.h != nil {
		t.b.h.ThemeChanged()
	}
}

func (t theme) UIFont() string                      { return t.b.portal.UIFont() }
func (t theme) FontRendering() driver.FontRendering { return t.b.portal.FontRendering() }

func (t theme) Preferences() driver.Preferences {
	p := t.b.portal.Preferences()
	var caps uint32
	if t.b.seatMgr != nil {
		caps = t.b.seatMgr.Capabilities()
	}
	if caps&core.SeatCapabilityPointer != 0 {
		p.Pointer = driver.PointerFine
		p.AnyPointer = driver.PointerFine
	} else if caps&core.SeatCapabilityTouch != 0 {
		p.Pointer = driver.PointerCoarse
		p.AnyPointer = driver.PointerCoarse
		p.NoHover = true
		p.NoAnyHover = true
	}
	return p
}
