//go:build windows && (amd64 || arm64)

package windows

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
)

// Backend is the Windows (Win32) implementation of platform.Backend.
type Backend struct {
	h    driver.AppHandler
	name string
	// background is AppOptions.Background (etch dev -background):
	// ShowInactive orders windows in behind another app's foreground
	// window (behindForeground).
	background bool
	appHwnd    atomic.Uintptr // hidden window receiving app level messages
	running    bool
	quitting   atomic.Bool
	// exiting is set by Exiting: the windows get only the default
	// window procedure while they are destroyed.
	exiting bool

	signaled        atomic.Bool
	dispatchSeq     atomic.Uint64
	signalMu        sync.Mutex
	signalRetry     *time.Timer
	signalRetryGen  uint64
	signalRetrySeq  uint64
	signalClosed    bool
	signalRetryStep time.Duration                                   // test hook; 0 uses 5ms
	postMsgFn       func(hwnd uintptr, m uint32, w, l uintptr) bool // test hook; nil uses postMessage

	windows   map[uintptr]*window // by HWND
	languages []string
	appMenu   *driver.Menu

	menus menuTable

	trays          map[uint32]*tray
	nextTray       uint32
	taskbarCreated uint32

	// ITaskbarList3 (taskbar.go) and the message telling a window its
	// taskbar button exists.
	taskbarList          uintptr
	taskbarFailed        bool
	taskbarButtonCreated uint32

	watchingPower bool
	// keepRunning counts the KeepRunning holders, and throttlingBefore is
	// the power throttling policy the process had before the first of
	// them, if throttlingKnown, which the last release puts back (power.go).
	keepRunning       int
	throttlingBefore  powerThrottlingState
	throttlingKnown   bool
	clipboardWatchers map[uint64]func()
	notifications     map[string]*notification

	themeSource       string
	darkValid         bool
	darkValue         bool
	uiFontName        string
	uiFontValid       bool
	clipboardWatchGen uint64
	badge             string
	hidden            []*window
	icon              uintptr // default window icon (SetDockIcon)

	// captions are the windows of the controls of windows with a hidden
	// title bar (titlebar.go), captionFonts their glyphs by DPI.
	captions map[uintptr]*captionBar
	// topEdges are the windows over the top resize borders of windows
	// without a caption (topedge.go), and their windows.
	topEdges     map[uintptr]*window
	captionFonts map[int]captionFont
	// menuFonts are the fonts of the menu items Etch draws by DPI,
	// menuExtra how much Windows widens them by DPI, and menuBrushes the
	// brushes of menus' backgrounds by color (menudraw.go).
	menuFonts   map[int]menuFonts
	menuExtra   map[int]int32
	menuBrushes map[uint32]uintptr
	// menuHook hooks the main thread while menus show, and menuGlass is
	// whether they show the material behind them. menuWindows are the
	// windows of menus it subclassed, and popups counts the popup menus
	// Etch is showing: TrackPopupMenuEx runs the menu loop that creates
	// their windows, and their submenus', unlike the loops of a menu bar's
	// dropdowns and of Windows' window menu, which are not Etch's
	// (menuProc). popupDPI is the DPI of the monitor the popup shows on
	// while one does, 0 otherwise (trackPopup).
	menuHook       uintptr
	menuHookDepth  int
	menuDropShadow bool
	menuGlass      bool
	menuWindows    map[uintptr]*menuWindow
	popups         int
	popupDPI       int
	// comp shows the controls of windows with a material behind them
	// (compositor.go). compRetry is when to try making it again after
	// compFails failures in a row, and composeAt when timerCompose draws
	// again the controls that could not draw, zero when it is not set.
	comp                 *composition
	compRetry, composeAt time.Time
	compFails            int

	// Global pointer monitor state (cursor_monitor.go).
	cursorHook    uintptr
	cursorMoveFn  func(driver.Point)
	lastCursor    driver.Point
	hasLastCursor bool

	// surfaces are the windows of the content Etch draws (surface.go).
	surfaces map[uintptr]*surface
}

var (
	theBackend   *Backend
	mainThreadID = currentThreadID() // package initialization runs on the main thread
)

// New creates the Windows backend.
func New() *Backend {
	return &Backend{
		windows:       map[uintptr]*window{},
		trays:         map[uint32]*tray{},
		notifications: map[string]*notification{},
		menus:         newMenuTable(),
		themeSource:   "system",
		captions:      map[uintptr]*captionBar{},
		topEdges:      map[uintptr]*window{},
		captionFonts:  map[int]captionFont{},
		surfaces:      map[uintptr]*surface{},
	}
}

func (b *Backend) Name() string { return "windows" }

func (b *Backend) IsMainThread() bool { return currentThreadID() == mainThreadID }

func (b *Backend) Init(h driver.AppHandler, opts driver.AppOptions) error {
	b.h = h
	b.name = opts.Name
	b.background = opts.Background
	theBackend = b
	procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if has(procSetProcessDpiAwarenessContext) {
		procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorAwareV2)
	}
	activateCommonControls()
	if err := registerClasses(); err != nil {
		return err
	}
	hwnd := createWindow(0, appClass, "", wsOverlapped, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		return fmt.Errorf("etch: cannot create the application window")
	}
	b.appHwnd.Store(hwnd)
	b.taskbarCreated = registerWindowMessage("TaskbarCreated")
	b.taskbarButtonCreated = registerWindowMessage("TaskbarButtonCreated")
	b.applyMenuTheme() // for the menus of trays too, before any window
	// Clipboard and drag/drop share startup-created OLE callback tables.
	dropOnce.Do(initDropTarget)
	return nil
}

func (b *Backend) Run() error {
	b.quitting.Store(false)
	b.signalMu.Lock()
	b.signalClosed = false
	b.signalMu.Unlock()
	b.running = true
	postMessage(b.appHwnd.Load(), wmAppReady, 0, 0)
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	b.running = false
	return nil
}

// Quit ends the event loop. Modal loops (dialogs, menus) end too: they
// forward WM_QUIT to the loop they run in.
func (b *Backend) Quit() {
	b.quitting.Store(true)
	b.cancelSignalRetry(false)
	procPostQuitMessage.Call(0)
}

// Stopping reports whether Quit or WM_QUIT has been received.
func (b *Backend) Stopping() bool { return b.quitting.Load() }

func (b *Backend) postMsg(hwnd uintptr, m uint32, w, l uintptr) bool {
	if b.postMsgFn != nil {
		return b.postMsgFn(hwnd, m, w, l)
	}
	return postMessage(hwnd, m, w, l)
}

func (b *Backend) signalRetryInterval() time.Duration {
	if b.signalRetryStep > 0 {
		return b.signalRetryStep
	}
	return 5 * time.Millisecond
}

func (b *Backend) cancelSignalRetry(permanent bool) {
	b.signalMu.Lock()
	b.signalRetryGen++
	if permanent {
		b.signalClosed = true
	}
	if b.signalRetry != nil {
		b.signalRetry.Stop()
		b.signalRetry = nil
	}
	b.signalMu.Unlock()
}

// scheduleSignalRetry arms a single coalesced backoff timer to re-post
// wmAppDispatch after a transient PostMessageW failure (e.g. Win32's 10,000
// message queue cap). Retrying at the backend layer guarantees mainLoop's
// signaled latch in loop.go cannot stay permanently wedged even though
// subsequent Posts do not re-call Backend.Signal() until Dispatch() drains.
func (b *Backend) scheduleSignalRetry(seq uint64, delay time.Duration) {
	if b.quitting.Load() || b.appHwnd.Load() == 0 {
		return
	}
	b.signalMu.Lock()
	defer b.signalMu.Unlock()
	if b.signalClosed || b.quitting.Load() || b.appHwnd.Load() == 0 {
		return
	}
	if seq >= b.signalRetrySeq {
		b.signalRetrySeq = seq
	}
	if b.signalRetry != nil {
		return
	}
	if delay <= 0 {
		delay = b.signalRetryInterval()
	}
	b.signalRetryGen++
	gen := b.signalRetryGen
	b.signalRetry = time.AfterFunc(delay, func() {
		b.signalMu.Lock()
		if b.signalRetryGen != gen {
			b.signalMu.Unlock()
			return
		}
		b.signalRetry = nil
		closed := b.signalClosed
		wantSeq := b.signalRetrySeq
		b.signalMu.Unlock()
		if closed || b.quitting.Load() || b.dispatchSeq.Load() > wantSeq {
			return
		}
		hwnd := b.appHwnd.Load()
		if hwnd == 0 {
			return
		}
		if !b.signaled.CompareAndSwap(false, true) {
			return
		}
		if !b.postMsg(hwnd, wmAppDispatch, 0, 0) {
			b.signaled.Store(false)
			next := min(delay*2, 50*time.Millisecond)
			b.scheduleSignalRetry(wantSeq, next)
		}
	})
}

func (b *Backend) Signal() {
	hwnd := b.appHwnd.Load()
	if hwnd == 0 || b.quitting.Load() {
		return
	}
	if !b.signaled.CompareAndSwap(false, true) {
		return
	}
	seq := b.dispatchSeq.Load()
	if !b.postMsg(hwnd, wmAppDispatch, 0, 0) {
		b.signaled.Store(false)
		b.scheduleSignalRetry(seq, 0)
	}
}

// post schedules fn on the main thread via the application's unified queue.
func (b *Backend) post(fn func()) {
	if b.h != nil {
		b.h.Post(fn)
	}
}

func (b *Backend) Step() {
	if b.quitting.Load() {
		return
	}
	if b.pumpMessages() {
		return
	}
	procMsgWaitForMultipleObjectsEx.Call(0, 0, 500, qsAllInput, mwmoInputAvailable)
	b.pumpMessages()
}

func (b *Backend) pumpMessages() bool {
	var m msg
	drained := false
	for {
		r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
		if r == 0 {
			return drained
		}
		drained = true
		if m.Message == wmQuit {
			b.quitting.Store(true)
			procPostQuitMessage.Call(m.WParam) // for the loop running outside
			return true
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (b *Backend) Wake() {
	if hwnd := b.appHwnd.Load(); hwnd != 0 {
		postMessage(hwnd, wmAppWake, 0, 0)
	}
}

func (b *Backend) App() driver.AppController   { return appController{b} }
func (b *Backend) Dialogs() driver.Dialogs     { return dialogs{b} }
func (b *Backend) Clipboard() driver.Clipboard { return clipboard{b} }
func (b *Backend) Shell() driver.Shell         { return shell{} }
func (b *Backend) Screen() driver.Screen       { return screen{b} }
func (b *Backend) Theme() driver.Theme         { return theme{b} }

// Window classes and the window procedure, created once.
const (
	appClass    = "EtchApp"
	windowClass = "EtchWindow"
)

var wndProcCallback uintptr

func registerClasses() error {
	if wndProcCallback != 0 {
		return nil
	}
	wndProcCallback = syscall.NewCallback(wndProc)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	icon, _, _ := procLoadIconW.Call(instance(), 1) // the icon resource `etch build` embeds
	for _, name := range []string{appClass, windowClass, captionClass, flyoutShadowClass} {
		style := uint32(0x0003) // CS_HREDRAW | CS_VREDRAW
		switch name {
		case captionClass:
			style = 0x0008 // CS_DBLCLKS: a double click on the top edge
		case flyoutShadowClass:
			style |= 0x00020000 // CS_DROPSHADOW
		}
		wc := wndClassEx{
			Style:     style,
			WndProc:   wndProcCallback,
			Instance:  instance(),
			Cursor:    cursor,
			Icon:      icon,
			IconSm:    icon,
			ClassName: u16(name),
		}
		wc.Size = uint32(unsafe.Sizeof(wc))
		if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			return fmt.Errorf("etch: cannot register the window class: %v", err)
		}
	}
	return nil
}

func createWindow(exStyle uint32, class, title string, style uint32, x, y, w, h int32, parent uintptr) uintptr {
	hwnd, _, _ := procCreateWindowExW.Call(uintptr(exStyle),
		uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(title))), uintptr(style),
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), parent, 0, instance(), 0)
	return hwnd
}

func registerWindowMessage(name string) uint32 {
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(u16(name))))
	return uint32(r)
}

func wndProc(hwnd, m, wp, lp uintptr) uintptr {
	b := theBackend
	if b != nil && !b.exiting {
		if hwnd == b.appHwnd.Load() {
			if r, ok := b.appMessage(uint32(m), wp, lp); ok {
				return r
			}
		} else if w := b.windows[hwnd]; w != nil {
			if r, ok := w.message(uint32(m), wp, lp); ok {
				return r
			}
		} else if c := b.captions[hwnd]; c != nil {
			if r, ok := c.message(hwnd, uint32(m), wp, lp); ok {
				return r
			}
		} else if w := b.topEdges[hwnd]; w != nil {
			if r, ok := w.topEdgeMessage(uint32(m), wp, lp); ok {
				return r
			}
		} else if s := b.surfaces[hwnd]; s != nil {
			if r, ok := s.message(hwnd, uint32(m), wp, lp); ok {
				return r
			}
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

// Exiting destroys the windows of Etch's classes still there, the hidden
// application window last, before the process exits (#1896). A window
// left alive takes its Go window procedure into ExitProcess: a DLL that
// destroys a child of it while it unloads (an input method's helper
// window, a child of the application window) has Windows call that
// procedure on the thread already inside the runtime's exit, and the
// runtime deadlocks there, leaving the process behind. Destroyed now, the
// children go with them while the runtime still runs. Nothing of the app
// handles their messages anymore: the app has finished.
func (b *Backend) Exiting() {
	hwnd := b.appHwnd.Load()
	if b.exiting || hwnd == 0 {
		return
	}
	thread, _, _ := procGetWindowThreadProcessId.Call(hwnd, 0)
	if uint32(thread) != currentThreadID() {
		return // a window can be destroyed only on its own thread
	}
	b.exiting = true
	b.cancelSignalRetry(true)
	// Flush delayed-render clipboard content so copied data survives process exit.
	if currentWinClipboard() != nil {
		_ = (clipboard{b}).Flush()
	}
	// Remove tray icons via NIM_DELETE so no ghost icons linger in the taskbar.
	if len(b.trays) > 0 {
		trays := make([]*tray, 0, len(b.trays))
		for _, t := range b.trays {
			trays = append(trays, t)
		}
		for _, t := range trays {
			t.Destroy()
		}
	}
	// Clear appHwnd and cancel NCSI threadpool callbacks before destroying
	// windows so background threads stop posting to a dying HWND and no OS
	// callback enters Go during ExitProcess (#1896).
	if cursorMonitorStop != nil {
		cursorMonitorStop(b)
	}
	b.appHwnd.Store(0)
	cancelNetworkWatch()
	var hwnds []uintptr
	enum := syscall.NewCallback(func(h, _ uintptr) uintptr {
		if h != hwnd && ownClass(h) {
			hwnds = append(hwnds, h)
		}
		return 1
	})
	procEnumThreadWindows.Call(thread, enum, 0)
	for _, h := range append(hwnds, hwnd) {
		procDestroyWindow.Call(h)
	}
}

// ownClass reports whether hwnd is of one of the window classes that
// registerClasses registers.
func ownClass(hwnd uintptr) bool {
	var buf [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	name := syscall.UTF16ToString(buf[:n])
	for _, c := range []string{appClass, windowClass, captionClass, flyoutShadowClass} {
		if name == c {
			return true
		}
	}
	return false
}

// appMessage handles the messages of the application window.
func (b *Backend) appMessage(m uint32, wp, lp uintptr) (uintptr, bool) {
	if r, ok := b.menuItemMessage(b.appHwnd.Load(), m, wp, lp); ok {
		return r, true
	}
	switch m {
	case wmAppReady:
		b.h.Ready()
		return 0, true
	case wmAppDispatch:
		b.dispatchSeq.Add(1)
		b.signaled.Store(false)
		b.h.Dispatch()
		return 0, true
	case wmAppWake:
		return 0, true
	case wmClipboardUpdate:
		if len(b.clipboardWatchers) > 0 {
			watchers := make([]func(), 0, len(b.clipboardWatchers))
			for _, fn := range b.clipboardWatchers {
				watchers = append(watchers, fn)
			}
			for _, fn := range watchers {
				fn()
			}
		}
		return 0, true
	case wmAppTray:
		b.trayMessage(uint32(wp), uint32(loword(lp)))
		return 0, true
	case wmAppTrayAdd:
		b.addNewTrays()
		return 0, true
	case wmHotkey:
		b.h.HotkeyPressed(int(wp))
		return 0, true
	case wmPowerBroadcast, wmWTSSessionChange:
		b.powerMessage(m, wp)
		return 1, false // TRUE for power broadcasts, and default handling
	case wmSettingChange:
		surfaceWheelLinesQueried = false
		surfaceWheelCharsQueried = false
		invalidateScreenSpace()
		if preferencesChanged(wp, lp) {
			b.uiFontValid = false
			b.dropMenuFonts() // the size of text, or the menu font
		}
		switch {
		case lp != 0 && wstr(lp) == settingImmersiveColorSet:
			b.darkValid = false
			b.applyTheme()
			b.h.ThemeChanged()
			b.traysAppearance()
		case lp != 0 && wstr(lp) == settingIntl:
			// The display languages or the regional formats.
			b.uiFontValid = false
			b.h.LocaleChanged()
		case preferencesChanged(wp, lp):
			b.darkValid = false
			b.applyTheme()
			b.h.ThemeChanged()
			b.traysAppearance()
		}
		return 0, false
	case wmDisplayChange:
		invalidateScreenSpace()
		b.h.DisplaysChanged()
		return 0, false
	case wmTimer:
		if wp == timerCompose {
			b.recompose()
			return 0, true
		}
	case wmAppDeviceRemoved:
		b.deviceRemoved(wp)
		return 0, true
	case wmAppNetwork:
		b.h.NetworkChanged(b.Network().Status())
		return 0, true
	case wmAppCursorMoved:
		b.dispatchCursorMoved()
		return 0, true
	case wmQueryEndSession:
		return 1, true
	case wmEndSession:
		if wp != 0 {
			b.h.Terminating()
			b.Quit()
		}
		return 0, true
	}
	if m == b.taskbarCreated && m != 0 {
		// Explorer started, or restarted: the notification area forgot our
		// icons, or refused them while it was away. A temporary icon, which
		// only carries a notification's balloon, has lost that balloon with
		// the rest of explorer, so it is not added again: what is left of it
		// is reclaimed on its own timer.
		for _, t := range b.trays {
			if !t.temporary {
				t.add()
			}
		}
		return 0, true
	}
	return 0, false
}

// activateCommonControls activates version 6 of the common controls
// (themed controls, task dialogs) for executables without a manifest
// asking for it, like `go run` builds: shell32.dll carries such a
// manifest as resource 124.
func activateCommonControls() {
	if !has(procCreateActCtxW) {
		return
	}
	type actCtx struct {
		Size                  uint32
		Flags                 uint32
		Source                *uint16
		ProcessorArchitecture uint16
		LangID                uint16
		AssemblyDirectory     *uint16
		ResourceName          uintptr
		ApplicationName       *uint16
		Module                uintptr
	}
	const (
		actCtxFlagResourceNameValid      = 0x008
		actCtxFlagAssemblyDirectoryValid = 0x004
	)
	dir := u16(sysDir)
	ctx := actCtx{
		Flags:             actCtxFlagResourceNameValid | actCtxFlagAssemblyDirectoryValid,
		Source:            u16(sysDir + `\shell32.dll`),
		AssemblyDirectory: dir,
		ResourceName:      124,
	}
	ctx.Size = uint32(unsafe.Sizeof(ctx))
	h, _, _ := procCreateActCtxW.Call(uintptr(unsafe.Pointer(&ctx)))
	if h == ^uintptr(0) { // INVALID_HANDLE_VALUE
		return
	}
	var cookie uintptr
	procActivateActCtx.Call(h, uintptr(unsafe.Pointer(&cookie)))
}

type appController struct{ b *Backend }

func (a appController) SetActivationPolicy(string) {}

// AllowForeground passes the app's right to the foreground on to the next
// process to ask (ASFW_ANY). Only the process in front has it to pass on,
// so an app passes it before it closes its windows: a process it starts
// once they closed could no longer take it from the app.
func (a appController) AllowForeground() {
	const asfwAny = ^uintptr(0)
	procAllowSetForegroundWindow.Call(asfwAny)
}

func (a appController) WithActivationToken(_ string, fn func()) { fn() }

// Activate brings the app forward as macOS does, with its windows in their
// order: a window of the app already in front stays there, else the one
// the user had last, the highest of them in the z-order, comes forward.
// Flyouts that never take the keyboard bring nothing forward.
func (a appController) Activate() {
	if fg, _, _ := procGetForegroundWindow.Call(); a.b.windows[fg] != nil {
		return
	}
	const gwHwndNext = 2
	h, _, _ := procGetTopWindow.Call(0)
	for ; h != 0; h, _, _ = procGetNextWindow.Call(h, gwHwndNext) {
		w := a.b.windows[h]
		if w == nil || !w.IsVisible() {
			continue
		}
		if w.skipsActivationOnClick() {
			continue
		}
		w.focusForeground()
		return
	}
}

func (a appController) Hide() {
	a.b.hidden = nil
	for _, w := range a.b.windows {
		if w.IsVisible() {
			a.b.hidden = append(a.b.hidden, w)
			w.Hide()
		}
	}
}

func (a appController) Unhide() {
	for _, w := range a.b.hidden {
		if !w.closed {
			w.ShowInactive()
		}
	}
	a.b.hidden = nil
}

func (a appController) IsHidden() bool { return len(a.b.hidden) > 0 }
func (a appController) SetBadge(label string) {
	a.b.badge = label
	for _, w := range a.b.windows {
		w.applyBadge()
	}
}

func (a appController) Badge() string { return a.b.badge }

// IsActive reports whether the window in front is one of the app's (including
// native modal dialogs such as file pickers or message boxes owned by this process).
func (a appController) IsActive() bool {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 {
		return false
	}
	if a.b.windows[fg] != nil {
		return true
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
	return pid == uint32(os.Getpid())
}

const (
	flashwStop      = 0
	flashwTray      = 0x2
	flashwAll       = 0x3
	flashwTimerNoFG = 0xC
)

func (a appController) Bounce(critical bool) int {
	flags := uint32(flashwTray | flashwTimerNoFG)
	if critical {
		flags = flashwAll | flashwTimerNoFG
	}
	for _, w := range a.b.windows {
		fi := flashWInfo{HWnd: w.hwnd, Flags: flags}
		fi.Size = uint32(unsafe.Sizeof(fi))
		procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
	}
	return 1
}

func (a appController) CancelBounce(int) {
	for _, w := range a.b.windows {
		fi := flashWInfo{HWnd: w.hwnd, Flags: flashwStop}
		fi.Size = uint32(unsafe.Sizeof(fi))
		procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
	}
}

// SetDockMenu does nothing: there is no Dock.
func (a appController) SetDockMenu(*driver.Menu) {}

func (a appController) SetDockIcon(png []byte) error {
	icon, err := iconFromPNG(png, 0)
	if err != nil {
		return err
	}
	if a.b.icon != 0 {
		procDestroyIcon.Call(a.b.icon)
	}
	a.b.icon = icon
	for _, w := range a.b.windows {
		w.setIcon(icon)
	}
	return nil
}

func (a appController) ShowAboutPanel(o driver.AboutPanelOptions) {
	detail := o.ApplicationVersion
	if o.Version != "" {
		detail += " (" + o.Version + ")"
	}
	for _, s := range []string{o.Copyright, o.Credits} {
		if s != "" {
			detail += "\n" + s
		}
	}
	tx := driver.CurrentTexts()
	title := strings.Replace(tx.About, "\x00", o.ApplicationName, 1)
	a.b.messageBox(0, &driver.MessageBoxOptions{Type: "info", Title: title, Message: o.ApplicationName, Detail: detail, Buttons: []string{tx.OK}})
}

// Package reads the version resource `etch build` embeds in the
// executable.
func (a appController) Package() (driver.PackageInfo, bool) {
	exe, err := os.Executable()
	if err != nil {
		return driver.PackageInfo{}, false
	}
	path := u16(exe)
	size, _, _ := procGetFileVersionInfoSizeW.Call(uintptr(unsafe.Pointer(path)), 0)
	if size == 0 {
		return driver.PackageInfo{}, false
	}
	data := make([]byte, size)
	defer runtime.KeepAlive(data)
	if r, _, _ := procGetFileVersionInfoW.Call(uintptr(unsafe.Pointer(path)), 0, size, uintptr(unsafe.Pointer(&data[0]))); r == 0 {
		return driver.PackageInfo{}, false
	}
	value := func(path string) (uintptr, uint32) {
		var p uintptr
		var n uint32
		if r, _, _ := procVerQueryValueW.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(u16(path))), uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
			return 0, 0
		}
		return p, n
	}
	// The strings of the app's own language, the first of its
	// translations: en-US and Unicode (040904b0) before it shipped others.
	table := "040904b0"
	if p, n := value(`\VarFileInfo\Translation`); n >= 4 {
		lang, codePage := *(*uint16)(native(p)), *(*uint16)(native(p + 2))
		table = fmt.Sprintf("%04x%04x", lang, codePage)
	}
	query := func(key string) string {
		if p, _ := value(`\StringFileInfo\` + table + `\` + key); p != 0 {
			return wstr(p)
		}
		return ""
	}
	info := driver.PackageInfo{Name: query("ProductName"), Version: query("ProductVersion"), Identifier: query("EtchIdentifier")}
	if info.Identifier == "" {
		return driver.PackageInfo{}, false // not built by etch build
	}
	return info, true
}
