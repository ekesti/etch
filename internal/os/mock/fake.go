// Package fake is an in-memory platform.Backend for testing the public API
// without a GUI. Its event loop runs on the goroutine that calls Run, which
// is treated as the main thread.
package mock

import (
	"bytes"
	"cmp"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

// Backend is a fake platform backend.
type Backend struct {
	h      driver.AppHandler
	mainID atomic.Uint64
	signal chan struct{}
	wake   chan struct{}
	quit   chan struct{}
	// IgnoresQuit makes Quit leave the event loop running, as AppKit's
	// has been seen to; Quits counts the calls.
	IgnoresQuit bool
	Quits       int

	mu             sync.Mutex
	windows        []*Window
	trayIDs        []string
	trayMonospaced int
	trays          []*tray
	// trayOrder is every icon ever made, in order, which TrayStates,
	// ClickTray and RightClickTray count in: Destroy takes an icon out of
	// trays, not out of here.
	trayOrder []*tray
	// TrayImageError injects a failure to give an icon its image, as a
	// system out of room for it.
	TrayImageError   error
	trayDark         bool
	appMenu          *driver.Menu
	popups           []Popup
	updates          []*driver.MenuItem
	hotkeys          map[int]string
	hotkeyNames      map[int]string
	clipboard        transfer.Data
	clipboardRelease func()
	// ClipboardConcealed is whether the last write marked its content
	// confidential.
	ClipboardConcealed bool
	// ClipboardError injects a failed write while preserving existing ownership.
	ClipboardError error
	// ClipboardDuringFlush simulates a toolkit pumping a nested event loop
	// after releasing providers but before its storage operation returns.
	ClipboardDuringFlush func()
	// ClipboardWatchError injects a failure to start observing changes.
	ClipboardWatchError error
	// ClipboardWatchStarts and ClipboardWatchStops count native watches.
	ClipboardWatchStarts, ClipboardWatchStops int
	clipboardChanged                          func()
	theme                                     string
	prefs                                     driver.Preferences
	prefsReads                                int
	// languages and region are the user's (SetSystemLanguages,
	// SetSystemRegion); en-US without them.
	languages []string
	region    *driver.Region
	// KeepsLocale makes the backend keep the app's language, as macOS
	// does, in SavedLocale; without it the core keeps it in a file.
	KeepsLocale bool
	savedLocale string
	// UILanguages are the languages SetLanguages told last, and
	// UIRightToLeft its direction.
	UILanguages   []string
	UIRightToLeft bool
	// Watching reports whether power events were asked for, Awake counts the
	// KeepAwake calls not released yet, and Running the KeepRunning calls.
	Watching bool
	Awake    int
	Running  int
	// Online and Metered are what Network.Status answers with, and
	// WatchingNetwork whether Network.Watch was called.
	Online, Metered bool
	WatchingNetwork bool
	// URLSchemes are the registered URL schemes, by scheme: "id name".
	URLSchemes map[string]string
	// LoginItem is the command that starts the app at login: "id name arg".
	LoginItem string
	// DockMenu is the menu of the Dock icon.
	DockMenu *driver.Menu
	// Active is what App.IsActive answers; SetActive changes it.
	Active bool
	// Background records AppOptions.Background passed to Init.
	Background bool
	// ActivateCalls counts App.Activate calls.
	ActivateCalls int
	badge         string
	// Global cursor monitor mock state.
	CursorMonitorUnsupported bool
	CursorMonitorActive      bool
	CursorMonitorStartCalls  int
	CursorMonitorStopCalls   int
	cursorMoveFn             func(driver.Point)
	cursorPos                driver.Point
	hasCursorPos             bool
	// UnsupportedCaps selectively masks driver.Capability flags reported by
	// Capabilities() so callers and tests can simulate restricted platforms.
	UnsupportedCaps driver.Capability
	// AttachedPanelSupported controls SupportsAttachedPanel on this fake backend.
	AttachedPanelSupported bool
	// FramesOnShow makes a window draw the frame its content asked for as
	// it shows, as AppKit may display a window it orders in. Main thread
	// only.
	FramesOnShow bool
	// ForegroundAllowed counts AllowForeground calls.
	ForegroundAllowed int
	// ActivationToken is the token of WithActivationToken while its
	// function runs.
	ActivationToken string
	// RecentDocuments are the paths AddRecentDocument recorded, in order,
	// without the ones ClearRecentDocuments removed.
	RecentDocuments []string
	// RecentCleared counts ClearRecentDocuments calls.
	RecentCleared int
	// JumpList is the list of the last SetJumpList call, JumpListCommits
	// the number of calls.
	JumpList        driver.JumpList
	JumpListCommits int
	// Dialog results returned by the next dialog.
	OpenResult    []string
	SaveResult    string
	MessageResult driver.MessageBoxResult
	// OnOpenDialog, OnSaveDialog and OnMessageBox, when set, answer the
	// dialogs instead of the results above. They run on the main thread.
	OnOpenDialog func(opts *driver.OpenDialogOptions) []string
	OnSaveDialog func(opts *driver.SaveDialogOptions) string
	OnMessageBox func(opts *driver.MessageBoxOptions) driver.MessageBoxResult
	// NotificationError, when set, is what showing a notification fails
	// with.
	NotificationError error
	// OnNotification, when set, handles delivery on the main thread, allowing
	// tests to model an authorization answer that arrives asynchronously.
	OnNotification func(*driver.Notification, func(error))
	// StartButtons and EndButtons are the desktop's window buttons that
	// WindowButtons reports, as Linux's button layout gives them.
	StartButtons, EndButtons []string
	// notifications are the notifications shown and not yet removed, by
	// id.
	notifications map[string]*driver.Notification
	// secretError, when set, is what every Secrets call fails with.
	secretError error
	// secrets holds the stored secrets by service and account.
	secrets map[[2]string][]byte
}

// New creates a fake backend.
func New() *Backend {
	return &Backend{
		signal:  make(chan struct{}, 1),
		wake:    make(chan struct{}, 1),
		quit:    make(chan struct{}),
		hotkeys: map[int]string{},
	}
}

func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	var id uint64
	for i := len("goroutine "); i < n; i++ {
		c := buf[i]
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}

func (b *Backend) Name() string { return "fake" }

var (
	_ driver.AttachedPanelBackend = (*Backend)(nil)
	_ driver.CapabilityBackend    = (*Backend)(nil)
)

// Capabilities reports driver.CapAll minus any bits in b.UnsupportedCaps.
func (b *Backend) Capabilities() driver.Capability {
	b.mu.Lock()
	disabled := b.UnsupportedCaps
	b.mu.Unlock()
	return driver.CapAll &^ disabled
}

// SupportsAttachedPanel reports b.AttachedPanelSupported for deterministic cross-platform tests.
func (b *Backend) SupportsAttachedPanel() bool { return b.AttachedPanelSupported }

func (b *Backend) Init(h driver.AppHandler, opts driver.AppOptions) error {
	b.h = h
	b.Background = opts.Background
	b.mainID.Store(goroutineID())
	return nil
}

func (b *Backend) Run() error {
	b.h.Ready()
	for {
		select {
		case <-b.quit:
			return nil
		case <-b.signal:
			b.h.Dispatch()
		case <-b.wake:
		}
	}
}

func (b *Backend) Quit() {
	b.Quits++
	if b.IgnoresQuit {
		return
	}
	select {
	case <-b.quit:
	default:
		close(b.quit)
	}
}

func (b *Backend) IsMainThread() bool {
	id := b.mainID.Load()
	return id == 0 || goroutineID() == id
}

func (b *Backend) Signal() {
	select {
	case b.signal <- struct{}{}:
	default:
	}
}

func (b *Backend) Stopping() bool {
	select {
	case <-b.quit:
		return true
	default:
		return false
	}
}

func (b *Backend) Step() {
	select {
	case <-b.quit:
		return
	case <-b.signal:
		b.h.Dispatch()
	case <-b.wake:
	case <-time.After(50 * time.Millisecond):
	}
}

func (b *Backend) Wake() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Post schedules fn to run on the mock backend's main event loop.
func (b *Backend) Post(fn func()) bool {
	if b == nil || b.h == nil || fn == nil {
		return false
	}
	return b.h.Post(fn)
}

// QuitRequested simulates Cmd+Q and reports whether the app agreed.
func (b *Backend) QuitRequested() bool {
	if b.h.QuitRequested() {
		b.Quit()
		return true
	}
	return false
}

// EndSession simulates the OS ending the session (WM_ENDSESSION,
// applicationWillTerminate:): the app is told it terminates, and its event
// loop does not stop first.
func (b *Backend) EndSession() { b.h.Terminating() }

// Windows returns the windows created so far.
func (b *Backend) Windows() []*Window {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*Window(nil), b.windows...)
}

func (b *Backend) NewWindow(o *driver.WindowOptions, h driver.WindowHandler) (driver.Window, error) {
	w := &Window{b: b, H: h, Opts: o, title: o.Title, bounds: driver.Rect{X: o.X, Y: o.Y, Width: o.Width, Height: o.Height}, maximized: o.Maximized, full: o.FullScreen, level: o.Level, opacity: o.Opacity}
	if o.Surface {
		w.surface = &Surface{w: w, Scale: 1}
	}
	if !o.Frameless && (o.TitleBarStyle == "hidden" || o.TitleBarStyle == "hiddenInset") && !o.HideWindowButtons {
		// Three buttons 46 wide at the top right, as on Windows.
		h := cmp.Or(o.TitleBarHeight, 32)
		w.TitleBarRoom = driver.TitleBar{Height: h, Right: 138, Bottom: h}
	}
	if o.Flyout != nil {
		w.place(*o.Flyout, driver.Size{Width: o.Width, Height: o.Height})
	}
	b.mu.Lock()
	b.windows = append(b.windows, w)
	b.mu.Unlock()
	return w, nil
}

// PlaceFlyout places a flyout as the real backends do, against the
// parent's content area and the fake display's work area.
func (w *Window) PlaceFlyout(f driver.Flyout, size driver.Size) {
	if w.Opts.Flyout == nil {
		return
	}
	w.place(f, size)
	w.H.Moved()
}

func (w *Window) place(f driver.Flyout, size driver.Size) {
	anchor := f.Anchor
	if f.Tray != nil {
		anchor = f.Tray.Bounds()
	} else if p, ok := w.Opts.Parent.(*Window); ok {
		c := p.ContentBounds()
		anchor.X += c.X
		anchor.Y += c.Y
	}
	r, _, _ := f.Place(anchor, size, driver.WorkAreaFor(anchor, screen{}.Displays()))
	w.mu.Lock()
	w.Flyout, w.bounds = f, r
	w.mu.Unlock()
}

// AppMenu returns the last application menu.
func (b *Backend) AppMenu() *driver.Menu {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.appMenu
}

// MenuUpdates returns the items passed to UpdateMenuItem.
func (b *Backend) MenuUpdates() []*driver.MenuItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*driver.MenuItem(nil), b.updates...)
}

// ClickMenuItem simulates choosing a menu item.
func (b *Backend) ClickMenuItem(id int) { b.h.MenuItemClicked(id) }

// ClickMenuItem simulates choosing an item of this window's menu.
func (w *Window) ClickMenuItem(id int) { w.H.MenuItemClicked(id) }

func (b *Backend) SetApplicationMenu(m *driver.Menu) {
	b.mu.Lock()
	b.appMenu = m
	b.mu.Unlock()
}

// PopupMenu notes the context menu shown, which Popups returns.
func (b *Backend) PopupMenu(m *driver.Menu, _ driver.Window, pos *driver.Point) {
	b.mu.Lock()
	b.popups = append(b.popups, Popup{Menu: m, Pos: pos})
	b.mu.Unlock()
}

// Popup is a context menu shown at Pos.
type Popup struct {
	Menu *driver.Menu
	Pos  *driver.Point
}

// Popups returns the context menus shown, in order.
func (b *Backend) Popups() []Popup {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.popups)
}

func (b *Backend) UpdateMenuItem(it *driver.MenuItem) {
	b.mu.Lock()
	b.updates = append(b.updates, it)
	b.mu.Unlock()
}

func (b *Backend) App() driver.AppController { return app{b} }
func (b *Backend) Dialogs() driver.Dialogs   { return dialogs{b} }
func (b *Backend) Clipboard() driver.Clipboard {
	return clipboard{b}
}
func (b *Backend) Shell() driver.Shell     { return shell{} }
func (b *Backend) Screen() driver.Screen   { return screen{b} }
func (b *Backend) Theme() driver.Theme     { return theme{b} }
func (b *Backend) Power() driver.Power     { return power{b} }
func (b *Backend) Network() driver.Network { return network{b} }
func (b *Backend) Secrets() driver.Secrets { return secrets{b} }

// Apps are the applications Applications lists, which tests set.
var Apps []driver.Application

func (b *Backend) Applications() ([]driver.Application, error) {
	return append([]driver.Application(nil), Apps...), nil
}

func (b *Backend) NewTray(_ string, h driver.TrayHandler) (driver.Tray, error) {
	t := &tray{b: b, h: h}
	b.mu.Lock()
	b.trays = append(b.trays, t)
	b.trayOrder = append(b.trayOrder, t)
	b.mu.Unlock()
	return t, nil
}

// SetTrayDark turns the menu bar the icons show on dark or light, as the
// system's appearance or the wallpaper does, and tells the icons.
func (b *Backend) SetTrayDark(dark bool) {
	b.mu.Lock()
	changed := b.trayDark != dark
	b.trayDark = dark
	trays := append([]*tray(nil), b.trays...)
	b.mu.Unlock()
	if changed {
		for _, t := range trays {
			t.h.AppearanceChanged()
		}
	}
}

// TrayIDs returns the IDs the tray icons were given, in order.
func (b *Backend) TrayIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.trayIDs...)
}

// MonospacedTrayTitles returns how many tray icons were asked to draw
// their title in the monospaced font.
func (b *Backend) MonospacedTrayTitles() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.trayMonospaced
}

func (b *Backend) RegisterHotkey(id int, acc, description string) error {
	b.mu.Lock()
	b.hotkeys[id] = acc
	if b.hotkeyNames == nil {
		b.hotkeyNames = map[int]string{}
	}
	b.hotkeyNames[id] = description
	b.mu.Unlock()
	return nil
}

func (b *Backend) UnregisterHotkey(id int) {
	b.mu.Lock()
	delete(b.hotkeys, id)
	delete(b.hotkeyNames, id)
	b.mu.Unlock()
}

// hotkey returns the id of a registered global shortcut, -1 without one.
func (b *Backend) hotkey(acc string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, a := range b.hotkeys {
		if a == acc {
			return id
		}
	}
	return -1
}

// HotkeyDescription returns what a global shortcut was said to do.
func (b *Backend) HotkeyDescription(acc string) string {
	id := b.hotkey(acc)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hotkeyNames[id]
}

// BindHotkey simulates a desktop that binds global shortcuts for apps
// telling the keys it has for one, "" for none.
func (b *Backend) BindHotkey(acc, keys string) {
	if id := b.hotkey(acc); id >= 0 {
		b.h.HotkeyBound(id, keys)
	}
}

// PressHotkey simulates a global shortcut.
func (b *Backend) PressHotkey(acc string) {
	if hid := b.hotkey(acc); hid >= 0 {
		b.h.HotkeyPressed(hid)
	}
}

// Notifications are recorded rather than shown, so that a test can see
// what the app asked for and report a click as a platform does.
func (b *Backend) NotificationsSupported() bool { return true }

func (b *Backend) ShowNotification(n *driver.Notification, done func(error)) {
	if b.OnNotification != nil {
		b.OnNotification(n, done)
		return
	}
	b.mu.Lock()
	if err := b.NotificationError; err != nil {
		b.mu.Unlock()
		done(err)
		return
	}
	if b.notifications == nil {
		b.notifications = map[string]*driver.Notification{}
	}
	// A copy, as a real backend keeps its own.
	c := *n
	b.notifications[n.ID] = &c
	b.mu.Unlock()
	done(nil)
}

func (b *Backend) RemoveNotification(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.notifications, id)
}

func (b *Backend) RemoveAllNotifications() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.notifications)
}

// Delivered adds a notification the platform still shows from an earlier
// run of the app, which the app did not show in this one.
func (b *Backend) Delivered(n *driver.Notification) {
	b.ShowNotification(n, func(error) {})
}

// Notifications returns the notifications shown and not yet removed.
func (b *Backend) Notifications() []*driver.Notification {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]*driver.Notification, 0, len(b.notifications))
	for _, n := range b.notifications {
		out = append(out, n)
	}
	return out
}

// Notification returns the notification with an id, or nil.
func (b *Backend) Notification(id string) *driver.Notification {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.notifications[id]
}

// ClickNotification reports a click on a notification, as the platform
// does. It runs on the main thread, like the backends report it.
func (b *Backend) ClickNotification(id string) { b.h.NotificationClicked(id) }

// Window is a fake native window.
type Window struct {
	b    *Backend
	H    driver.WindowHandler
	Opts *driver.WindowOptions
	// Flyout is how a flyout was placed last.
	Flyout driver.Flyout

	mu        sync.Mutex
	active    bool // SetActiveAppearance
	menu      *driver.Menu
	title     string
	bounds    driver.Rect
	visible   bool
	focused   bool
	radius    float64 // SetCornerRadius
	opacity   float64 // WindowOptions.Opacity, then SetOpacity
	minimized bool
	maximized bool
	full      bool
	level     driver.WindowLevel
	closed    bool
	// ignoreMouse is what SetIgnoreMouseEvents was given last.
	ignoreMouse bool
	// Call counters for test assertions on native window show/focus behavior.
	ShowCalls         int
	ShowInactiveCalls int
	FocusCalls        int
	// What the window extras were last set to.
	Background      driver.Color
	Progress        string
	ProgressValue   float64
	Flashing        bool
	SkipsTaskbar    bool
	OnAllWorkspaces bool
	AutoHidesMenu   bool
	Icon            []byte
	// RepresentedFile and DocumentEdited are what SetRepresentedFile and
	// SetDocumentEdited set.
	RepresentedFile string
	DocumentEdited  bool
	// TitleBarRoom is what TitleBar returns: set for windows with a hidden
	// title bar, and changed by tests before they call H.TitleBarChanged.
	TitleBarRoom driver.TitleBar
	// MaximizeButton is where the content last said it shows the maximize
	// button.
	MaximizeButton driver.RectF
	// InputRegion is what SetInputRegion set last: nil for all of the
	// window.
	InputRegion []driver.Rect
	// ThumbBar is what SetThumbBar set last.
	ThumbBar []driver.ThumbButton

	surface *Surface
}

// Surface returns the window's surface, nil unless it was created with
// WindowOptions.Surface.
func (w *Window) Surface() driver.Surface {
	if w.surface == nil {
		return nil
	}
	return w.surface
}

// FakeSurface returns the window's surface, for tests.
func (w *Window) FakeSurface() *Surface { return w.surface }

// Menu returns the menu SetMenu set last.
func (w *Window) Menu() *driver.Menu {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.menu
}

func (w *Window) SetProgressBar(state string, value float64) {
	w.mu.Lock()
	w.Progress, w.ProgressValue = state, value
	w.mu.Unlock()
}
func (w *Window) FlashFrame(v bool)                { w.mu.Lock(); w.Flashing = v; w.mu.Unlock() }
func (w *Window) SetSkipTaskbar(v bool)            { w.mu.Lock(); w.SkipsTaskbar = v; w.mu.Unlock() }
func (w *Window) SetVisibleOnAllWorkspaces(v bool) { w.mu.Lock(); w.OnAllWorkspaces = v; w.mu.Unlock() }
func (w *Window) SetAutoHideMenu(v bool)           { w.mu.Lock(); w.AutoHidesMenu = v; w.mu.Unlock() }
func (w *Window) SetRepresentedFile(p string)      { w.mu.Lock(); w.RepresentedFile = p; w.mu.Unlock() }
func (w *Window) SetDocumentEdited(v bool)         { w.mu.Lock(); w.DocumentEdited = v; w.mu.Unlock() }

// Document returns what SetRepresentedFile and SetDocumentEdited set.
func (w *Window) Document() (path string, edited bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.RepresentedFile, w.DocumentEdited
}
func (w *Window) SetIcon(png []byte) error {
	if png != nil && !bytes.HasPrefix(png, []byte("\x89PNG")) {
		return errors.New("fake: not a PNG image")
	}
	w.mu.Lock()
	w.Icon = png
	w.mu.Unlock()
	return nil
}

// IsClosed reports whether Close was called.
func (w *Window) IsClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *Window) TitleBar() driver.TitleBar {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.TitleBarRoom
}

func (w *Window) Handle() uintptr   { return 1 }
func (w *Window) SetTitle(t string) { w.mu.Lock(); w.title = t; w.mu.Unlock() }
func (w *Window) Title() string     { w.mu.Lock(); defer w.mu.Unlock(); return w.title }
func (w *Window) SetBackgroundColor(c driver.Color) {
	w.mu.Lock()
	w.Background = c
	w.mu.Unlock()
}

func (w *Window) SetBounds(r driver.Rect) {
	w.mu.Lock()
	w.bounds = r
	w.mu.Unlock()
	w.H.Resized()
}
func (w *Window) Bounds() driver.Rect            { w.mu.Lock(); defer w.mu.Unlock(); return w.bounds }
func (w *Window) SetContentBounds(r driver.Rect) { w.SetBounds(r) }
func (w *Window) ContentBounds() driver.Rect     { return w.Bounds() }
func (w *Window) SetMinimumSize(driver.Size)     {}
func (w *Window) SetMaximumSize(driver.Size)     {}
func (w *Window) SetResizable(bool)              {}
func (w *Window) IsResizable() bool              { return w.Opts.Resizable }
func (w *Window) SetMovable(bool)                {}
func (w *Window) IsMovable() bool                { return w.Opts.Movable }
func (w *Window) SetMinimizable(bool)            {}
func (w *Window) IsMinimizable() bool            { return w.Opts.Minimizable }
func (w *Window) SetMaximizable(bool)            {}
func (w *Window) IsMaximizable() bool            { return w.Opts.Maximizable }
func (w *Window) SetClosable(bool)               {}
func (w *Window) IsClosable() bool               { return w.Opts.Closable }
func (w *Window) SetLevel(level driver.WindowLevel) {
	w.mu.Lock()
	w.level = level
	w.mu.Unlock()
}
func (w *Window) Level() driver.WindowLevel {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.level
}
func (w *Window) Show() {
	w.mu.Lock()
	w.ShowCalls++
	w.visible = true
	if w.Opts.Flyout != nil {
		w.focused = w.focused || w.Opts.Flyout.Focusable
	} else if w.Opts.Focus == driver.FocusDefault {
		w.focused = true
	}
	w.mu.Unlock()
	w.framesOnShow()
}
func (w *Window) ShowInactive() {
	w.mu.Lock()
	w.ShowInactiveCalls++
	w.visible = true
	w.mu.Unlock()
	w.framesOnShow()
}

// framesOnShow draws the frame the content asked for with FramesOnShow.
func (w *Window) framesOnShow() {
	if w.b.FramesOnShow && w.surface != nil {
		w.surface.Frame()
	}
}

func (w *Window) Hide()           { w.mu.Lock(); w.visible = false; w.mu.Unlock() }
func (w *Window) IsVisible() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.visible }
func (w *Window) Focus() {
	if w.Opts.Focus == driver.FocusNever || (w.Opts.Flyout != nil && !w.Opts.Flyout.Focusable) {
		return
	}
	w.mu.Lock()
	w.FocusCalls++
	w.focused = true
	w.mu.Unlock()
	w.H.Focused()
}
func (w *Window) Blur() {
	w.mu.Lock()
	w.focused = false
	w.mu.Unlock()
	w.H.Blurred()
}
func (w *Window) IsFocused() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.focused }

// CornerRadius is the frameless window's WindowOptions.CornerRadius, as
// macOS rounds it, or SetCornerRadius's.
func (w *Window) CornerRadius() float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.radius != 0 {
		return w.radius
	}
	if w.Opts != nil && w.Opts.Frameless {
		return float64(w.Opts.CornerRadius)
	}
	return 0
}

// SetCornerRadius makes CornerRadius r, as a system that rounds the window.
func (w *Window) SetCornerRadius(r float64) { w.mu.Lock(); w.radius = r; w.mu.Unlock() }

func (w *Window) Minimize()                     { w.mu.Lock(); w.minimized = true; w.mu.Unlock(); w.H.Minimized() }
func (w *Window) IsMinimized() bool             { w.mu.Lock(); defer w.mu.Unlock(); return w.minimized }
func (w *Window) Maximize()                     { w.mu.Lock(); w.maximized = true; w.mu.Unlock(); w.H.Maximized() }
func (w *Window) Unmaximize()                   { w.mu.Lock(); w.maximized = false; w.mu.Unlock(); w.H.Unmaximized() }
func (w *Window) IsMaximized() bool             { w.mu.Lock(); defer w.mu.Unlock(); return w.maximized }
func (w *Window) Restore()                      { w.mu.Lock(); w.minimized = false; w.mu.Unlock(); w.H.Restored() }
func (w *Window) SetFullScreen(v bool)          { w.mu.Lock(); w.full = v; w.mu.Unlock() }
func (w *Window) IsFullScreen() bool            { w.mu.Lock(); defer w.mu.Unlock(); return w.full }
func (w *Window) Center()                       {}
func (w *Window) SetOpacity(v float64)          { w.mu.Lock(); w.opacity = v; w.mu.Unlock() }
func (w *Window) Opacity() float64              { w.mu.Lock(); defer w.mu.Unlock(); return w.opacity }
func (w *Window) SetHasShadow(bool)             {}
func (w *Window) HasShadow() bool               { return true }
func (w *Window) SetIgnoreMouseEvents(v bool)   { w.mu.Lock(); w.ignoreMouse = v; w.mu.Unlock() }
func (w *Window) IgnoresMouseEvents() bool      { w.mu.Lock(); defer w.mu.Unlock(); return w.ignoreMouse }
func (w *Window) SetContentProtection(bool)     {}
func (w *Window) SetVibrancy(string)            {}
func (w *Window) SetVibrancyTint(*driver.Color) {}
func (w *Window) SetActiveAppearance(v bool)    { w.mu.Lock(); w.active = v; w.mu.Unlock() }

func (w *Window) SetWindowButtonsTheme(string) {}

func (w *Window) SetInputRegion(r []driver.Rect) { w.mu.Lock(); w.InputRegion = r; w.mu.Unlock() }

func (w *Window) SetThumbBar(buttons []driver.ThumbButton) error {
	w.mu.Lock()
	w.ThumbBar = append([]driver.ThumbButton(nil), buttons...)
	w.mu.Unlock()
	return nil
}

// ActiveAppearance reports what SetActiveAppearance set last.
func (w *Window) ActiveAppearance() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.active }
func (w *Window) SetMenu(m *driver.Menu) { w.mu.Lock(); w.menu = m; w.mu.Unlock() }
func (w *Window) StartDrag()             {}
func (w *Window) TitleBarDoubleClicked() {}

func (w *Window) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.mu.Unlock()
	w.H.Closed()
}

// UserClose simulates a click on the close button.
func (w *Window) UserClose() bool {
	if !w.H.ShouldClose() {
		return false
	}
	w.Close()
	return true
}

type app struct{ b *Backend }

func (app) SetActivationPolicy(string) {}
func (a app) Activate() {
	a.b.mu.Lock()
	a.b.ActivateCalls++
	a.b.mu.Unlock()
	a.b.SetActive(true)
}
func (a app) AllowForeground() { a.b.ForegroundAllowed++ }
func (a app) WithActivationToken(token string, fn func()) {
	prev := a.b.ActivationToken
	a.b.ActivationToken = token
	defer func() { a.b.ActivationToken = prev }()
	fn()
}
func (app) Hide()            {}
func (app) Unhide()          {}
func (app) IsHidden() bool   { return false }
func (a app) IsActive() bool { return a.b.Active }
func (a app) SetBadge(label string) {
	a.b.mu.Lock()
	a.b.badge = label
	a.b.mu.Unlock()
}
func (a app) Badge() string {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	return a.b.badge
}
func (app) Bounce(bool) int                         { return 0 }
func (app) CancelBounce(int)                        {}
func (app) SetDockIcon([]byte) error                { return nil }
func (app) ShowAboutPanel(driver.AboutPanelOptions) {}
func (app) Package() (driver.PackageInfo, bool)     { return driver.PackageInfo{}, false }

func (a app) PreferredLanguages() []string {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	if a.b.languages == nil {
		return []string{"en-US"}
	}
	return append([]string(nil), a.b.languages...)
}

func (a app) Region() driver.Region {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	if a.b.region == nil {
		return driver.Region{Locale: "en-US", FirstWeekday: 0, HourCycle: 12}
	}
	return *a.b.region
}

func (a app) SavedLocale() (string, bool) {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	return a.b.savedLocale, a.b.KeepsLocale
}

func (a app) SaveLocale(tag string) bool {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	if !a.b.KeepsLocale {
		return false
	}
	a.b.savedLocale = tag
	return true
}

func (a app) SetLanguages(tags []string, rtl bool) {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	a.b.UILanguages = append([]string(nil), tags...)
	a.b.UIRightToLeft = rtl
}

func (a app) RegisterURLScheme(scheme, id, name string) error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	if a.b.URLSchemes == nil {
		a.b.URLSchemes = map[string]string{}
	}
	a.b.URLSchemes[scheme] = id + " " + name
	return nil
}

func (a app) UnregisterURLScheme(scheme, id, name string) error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	delete(a.b.URLSchemes, scheme)
	return nil
}

func (a app) SetOpenAtLogin(open bool, id, name, arg string) error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	a.b.LoginItem = ""
	if open {
		a.b.LoginItem = id + " " + name + " " + arg
	}
	return nil
}

func (a app) OpenAtLogin(id, name, arg string) bool {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	return a.b.LoginItem == id+" "+name+" "+arg
}

func (app) OpenedAtLogin() bool { return false }

func (a app) SetDockMenu(m *driver.Menu) { a.b.mu.Lock(); a.b.DockMenu = m; a.b.mu.Unlock() }

func (a app) IsURLSchemeRegistered(scheme, id, name string) bool {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	return a.b.URLSchemes[scheme] == id+" "+name
}

func (a app) AddRecentDocument(path string) error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	a.b.RecentDocuments = append(a.b.RecentDocuments, path)
	return nil
}

func (a app) ClearRecentDocuments() error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	a.b.RecentDocuments = nil
	a.b.RecentCleared++
	return nil
}

func (a app) SetJumpList(list driver.JumpList) error {
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	a.b.JumpList = list
	a.b.JumpListCommits++
	return nil
}

type dialogs struct{ b *Backend }

func (d dialogs) ShowOpenDialog(_ driver.Window, o *driver.OpenDialogOptions, cb func([]string, error)) {
	if f := d.b.OnOpenDialog; f != nil {
		cb(f(o), nil)
		return
	}
	cb(d.b.OpenResult, nil)
}
func (d dialogs) ShowSaveDialog(_ driver.Window, o *driver.SaveDialogOptions, cb func(string, error)) {
	if f := d.b.OnSaveDialog; f != nil {
		cb(f(o), nil)
		return
	}
	cb(d.b.SaveResult, nil)
}
func (d dialogs) ShowMessageBox(_ driver.Window, o *driver.MessageBoxOptions, cb func(driver.MessageBoxResult, error)) {
	if f := d.b.OnMessageBox; f != nil {
		cb(f(o), nil)
		return
	}
	cb(d.b.MessageResult, nil)
}

type clipboard struct{ b *Backend }

func (c clipboard) WatchChanges(changed func()) (func(), error) {
	if c.b.ClipboardWatchError != nil {
		return nil, c.b.ClipboardWatchError
	}
	c.b.ClipboardWatchStarts++
	c.b.clipboardChanged = changed
	return func() {
		c.b.ClipboardWatchStops++
		c.b.clipboardChanged = nil
	}, nil
}

// EmitClipboardChange simulates a native change without reading clipboard
// providers. Like native callbacks, it must run on the main thread.
func (b *Backend) EmitClipboardChange() {
	if b.clipboardChanged != nil {
		b.clipboardChanged()
	}
}

func (c clipboard) ReadText() string   { b, _ := c.b.clipboard.Read(transfer.Text); return string(b) }
func (c clipboard) WriteText(s string) { _ = c.WriteData(transfer.TextData(s), false, nil) }
func (c clipboard) ReadHTML() string   { b, _ := c.b.clipboard.Read(transfer.HTML); return string(b) }
func (c clipboard) WriteHTML(s string) {
	_ = c.WriteData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.HTML, []byte(s)))), false, nil)
}
func (c clipboard) ReadImage() []byte { b, _ := c.b.clipboard.Read(transfer.PNG); return b }
func (c clipboard) WriteImage(b []byte) error {
	return c.WriteData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b))), false, nil)
}
func (c clipboard) Clear() { _ = c.WriteData(transfer.Data{}, false, nil) }
func (c clipboard) AvailableFormats() []string {
	var out []string
	for _, f := range c.Formats() {
		out = append(out, string(f))
	}
	return out
}
func (c clipboard) Formats() []transfer.Format { return c.b.clipboard.Formats() }
func (c clipboard) ReadData(formats []transfer.Format) (transfer.Data, error) {
	if len(formats) == 0 {
		formats = c.Formats()
		if len(formats) == 0 {
			return transfer.Data{}, nil
		}
	}
	return c.b.clipboard.Materialize(formats)
}
func (c clipboard) WriteData(d transfer.Data, concealed bool, released func()) error {
	if c.b.ClipboardError != nil {
		return c.b.ClipboardError
	}
	previous := c.b.clipboardRelease
	c.b.clipboard, c.b.ClipboardConcealed, c.b.clipboardRelease = d, concealed, released
	if previous != nil {
		previous()
	}
	if len(d.Formats()) == 0 {
		c.release()
	}
	c.b.EmitClipboardChange()
	return nil
}
func (c clipboard) release() {
	if fn := c.b.clipboardRelease; fn != nil {
		c.b.clipboardRelease = nil
		fn()
	}
}
func (c clipboard) Flush() error {
	if len(c.Formats()) == 0 {
		return nil
	}
	d, err := c.ReadData(nil)
	if err != nil {
		return err
	}
	c.b.clipboard = d
	c.release()
	if fn := c.b.ClipboardDuringFlush; fn != nil {
		fn()
	}
	return nil
}
func (c clipboard) Close() {
	if c.b.clipboardRelease != nil {
		c.b.clipboard = transfer.Data{}
		c.release()
	}
}

type shell struct{}

// OpenedExternal are the URLs OpenExternal was given. Main thread only.
var OpenedExternal []string

func (shell) OpenExternal(url string) error {
	OpenedExternal = append(OpenedExternal, url)
	return nil
}

// Revealed are the paths ShowItemInFolder was given.
var Revealed []string

func (shell) OpenPath(string) error { return nil }
func (shell) ShowItemInFolder(path string) error {
	Revealed = append(Revealed, path)
	return nil
}
func (shell) Beep() {}

// Trashed are the paths TrashItem was given.
var Trashed []string

func (shell) TrashItem(path string) error {
	Trashed = append(Trashed, path)
	return nil
}

func (shell) TrashItemResult(path string) (string, error) {
	Trashed = append(Trashed, path)
	// Return a synthetic trash path so callers can test restore without a real Trash.
	return filepath.Join(os.Getenv("HOME"), ".Trash", filepath.Base(path)), nil
}

// Previewed are the paths PreviewItem was given.
var Previewed []string

func (shell) PreviewItem(path string) error {
	Previewed = append(Previewed, path)
	return nil
}

// Opened are the paths OpenApplication was given.
var Opened []string

func (shell) OpenApplication(path string) error {
	Opened = append(Opened, path)
	return nil
}

// DefaultAppURLs are the URLs DefaultApp was asked about, in order.
var DefaultAppURLs []string

func (shell) DefaultApp(url string) (driver.Application, error) {
	DefaultAppURLs = append(DefaultAppURLs, url)
	return driver.Application{Name: "Default", ID: "app.default", Path: "/Applications/Default.app"}, nil
}

// FileIcon returns a transparent PNG of the size asked for, or the error of
// a path that does not exist.
func (shell) FileIcon(path string, size int) ([]byte, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return shell{}.TypeIcon("", size)
}

// TypeIcon returns a transparent PNG of the size asked for.
func (shell) TypeIcon(ext string, size int) ([]byte, error) {
	var buf bytes.Buffer
	err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, size, size)))
	return buf.Bytes(), err
}

type power struct{ b *Backend }

func (p power) Watch() { p.b.mu.Lock(); p.b.Watching = true; p.b.mu.Unlock() }
func (p power) KeepAwake(display bool, reason string) func() {
	p.b.mu.Lock()
	p.b.Awake++
	p.b.mu.Unlock()
	return func() { p.b.mu.Lock(); p.b.Awake--; p.b.mu.Unlock() }
}
func (p power) KeepRunning(reason string) func() {
	p.b.mu.Lock()
	p.b.Running++
	p.b.mu.Unlock()
	return func() { p.b.mu.Lock(); p.b.Running--; p.b.mu.Unlock() }
}
func (power) OnBattery() bool         { return false }
func (power) IdleTime() time.Duration { return 42 * time.Second }

// EmitPower simulates a power or session event.
func (b *Backend) EmitPower(event string) { b.h.PowerEvent(event) }

type network struct{ b *Backend }

func (n network) Status() driver.NetworkStatus {
	n.b.mu.Lock()
	defer n.b.mu.Unlock()
	return driver.NetworkStatus{Online: n.b.Online, Metered: n.b.Metered}
}

func (n network) Watch() {
	n.b.mu.Lock()
	defer n.b.mu.Unlock()
	n.b.WatchingNetwork = true
}

// EmitNetwork reports a network status to the app, as a backend does when
// it may have changed.
func (b *Backend) EmitNetwork(status driver.NetworkStatus) { b.h.NetworkChanged(status) }

// Displays are the displays Screen lists, which tests set; without them
// it is the one fake display below.
var Displays []driver.Display

// DisplaysChanged reports displays as added, removed or changed, as a
// backend does.
func (b *Backend) DisplaysChanged() { b.h.DisplaysChanged() }

type screen struct{ b *Backend }

func (screen) Displays() []driver.Display {
	if len(Displays) > 0 {
		return append([]driver.Display(nil), Displays...)
	}
	return []driver.Display{{
		ID: 1, Label: "Fake", Primary: true, ScaleFactor: 2,
		Bounds:   driver.Rect{Width: 1440, Height: 900},
		WorkArea: driver.Rect{Y: 25, Width: 1440, Height: 875},
	}}
}
func (s screen) CursorPoint() driver.Point {
	if s.b != nil {
		s.b.mu.Lock()
		has := s.b.hasCursorPos
		pt := s.b.cursorPos
		s.b.mu.Unlock()
		if has {
			return pt
		}
	}
	return driver.Point{X: 10, Y: 20}
}

func (s screen) StartCursorMonitor(onMove func(driver.Point)) error {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.b.CursorMonitorUnsupported {
		return driver.ErrUnsupported
	}
	s.b.CursorMonitorStartCalls++
	s.b.CursorMonitorActive = true
	s.b.cursorMoveFn = onMove
	return nil
}

func (s screen) StopCursorMonitor() {
	s.b.mu.Lock()
	s.b.CursorMonitorStopCalls++
	s.b.CursorMonitorActive = false
	s.b.cursorMoveFn = nil
	s.b.mu.Unlock()
}

// MoveCursor updates the mock cursor position and notifies any active
// CursorMonitorScreen listener.
func (b *Backend) MoveCursor(p driver.Point) {
	b.mu.Lock()
	b.cursorPos = p
	b.hasCursorPos = true
	fn := b.cursorMoveFn
	b.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

// WindowButtons returns StartButtons and EndButtons, as Linux's desktop
// layout gives them (platform.WindowButtonsBackend).
func (b *Backend) WindowButtons() (start, end []string) { return b.StartButtons, b.EndButtons }

type theme struct{ b *Backend }

func (t theme) IsDark() bool {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	return t.b.theme == "dark"
}
func (theme) UIFont() string { return "" }

func (theme) FontRendering() driver.FontRendering { return driver.FontRendering{} }

func (t theme) SetSource(s string) {
	t.b.mu.Lock()
	t.b.theme = s
	t.b.mu.Unlock()
	t.b.h.ThemeChanged()
}

func (t theme) Preferences() driver.Preferences {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.b.prefsReads++
	return t.b.prefs
}

// SetPreferences changes the desktop's preferences, as the user does in
// the system's settings.
func (b *Backend) SetPreferences(p driver.Preferences) {
	b.mu.Lock()
	b.prefs = p
	b.mu.Unlock()
	b.h.ThemeChanged()
}

// SetActive makes the app the active one, or not, and reports it as the
// system does when it changes (main thread).
func (b *Backend) SetActive(active bool) {
	if b.Active == active {
		return
	}
	b.Active = active
	if active {
		b.h.DidBecomeActive()
	} else {
		b.h.DidResignActive()
	}
}

// SetSystemLanguages changes the languages the user prefers, as the user
// does in the system's settings, and reports it; none goes back to en-US.
func (b *Backend) SetSystemLanguages(tags ...string) {
	b.mu.Lock()
	b.languages = append([]string(nil), tags...)
	if len(tags) == 0 {
		b.languages = nil
	}
	b.mu.Unlock()
	b.h.LocaleChanged()
}

// SetSystemRegion changes the user's regional formats, as the user does
// in the system's settings, and reports it.
func (b *Backend) SetSystemRegion(r driver.Region) {
	b.mu.Lock()
	b.region = &r
	b.mu.Unlock()
	b.h.LocaleChanged()
}

// SetSavedLocale sets what the system keeps of the app's language, as the
// user does choosing it in macOS's System Settings while the app is not
// running.
func (b *Backend) SetSavedLocale(tag string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.savedLocale = tag
}

// PreferenceReads returns how many times Preferences() read the backend,
// for tests.
func (b *Backend) PreferenceReads() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prefsReads
}

// tray is a fake tray icon: it records what it was told, which tests
// read through TrayStates. Only the main thread tells it anything.
type tray struct {
	b *Backend
	h driver.TrayHandler
	// What the icon was told, in the order of the calls.
	id              string
	image           []byte
	imageIsTemplate bool
	title           string
	toolTip         string
	menu            *driver.Menu
	activatable     bool
	popUps          int
	destroyed       bool
}

func (t *tray) Dark() bool {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	return t.b.trayDark
}

func (t *tray) SetID(id string) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.id = id
	t.b.trayIDs = append(t.b.trayIDs, id)
}
func (t *tray) SetTitleMonospaced(on bool) {
	if on {
		t.b.mu.Lock()
		t.b.trayMonospaced++
		t.b.mu.Unlock()
	}
}

func (t *tray) SetImage(png []byte, template bool) error {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	if t.b.TrayImageError != nil {
		return t.b.TrayImageError
	}
	t.image, t.imageIsTemplate = png, template
	return nil
}
func (t *tray) SetTitle(title string) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.title = title
}
func (t *tray) SetToolTip(tip string) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.toolTip = tip
}
func (t *tray) SetMenu(m *driver.Menu) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.menu = m
}
func (t *tray) PopUpMenu(*driver.Menu) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.popUps++
}
func (t *tray) SetActivatable(on bool) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.activatable = on
}

// Bounds puts the icon in the menu bar above the fake display's work area.
func (*tray) Bounds() driver.Rect { return driver.Rect{X: 1300, Width: 30, Height: 25} }
func (t *tray) Destroy() {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.destroyed = true
	t.b.trays = slices.DeleteFunc(t.b.trays, func(x *tray) bool { return x == t })
}

// TrayState is what a fake tray icon was told.
type TrayState struct {
	ID              string
	Image           []byte
	ImageIsTemplate bool
	Title           string
	ToolTip         string
	Menu            *driver.Menu
	Activatable     bool
	PopUps          int
	Destroyed       bool
}

// TrayStates returns what each tray icon was told, in the order they
// were made, whether they were destroyed since or not.
func (b *Backend) TrayStates() []TrayState {
	b.mu.Lock()
	defer b.mu.Unlock()
	states := make([]TrayState, len(b.trayOrder))
	for i, t := range b.trayOrder {
		states[i] = TrayState{
			ID: t.id, Image: t.image, ImageIsTemplate: t.imageIsTemplate,
			Title: t.title, ToolTip: t.toolTip, Menu: t.menu,
			Activatable: t.activatable, PopUps: t.popUps, Destroyed: t.destroyed,
		}
	}
	return states
}

// ClickTray simulates the user clicking the i-th tray icon made, and
// RightClickTray a right click of it, which reach the Tray's listeners.
func (b *Backend) ClickTray(i int) {
	b.mu.Lock()
	var h driver.TrayHandler
	if i >= 0 && i < len(b.trayOrder) {
		h = b.trayOrder[i].h
	}
	b.mu.Unlock()
	if h != nil {
		h.Clicked()
	}
}

func (b *Backend) RightClickTray(i int) {
	b.mu.Lock()
	var h driver.TrayHandler
	if i >= 0 && i < len(b.trayOrder) {
		h = b.trayOrder[i].h
	}
	b.mu.Unlock()
	if h != nil {
		h.RightClicked()
	}
}

type DefinitionRecord struct {
	Text string
	X, Y float64
	Font driver.DefinitionFont
}

// Surface is a fake window surface: it records what the content asks of
// it, and tests deliver events through Send, Frame, and StepFrame.
type Surface struct {
	w *Window
	// Scale is the device pixels per DIP.
	Scale float64

	mu               sync.Mutex
	requests         int
	frames           int
	pixels           []byte
	pixW             int
	pixH             int
	cursor           driver.Cursor
	textInput        driver.TextInputState
	definitions      []DefinitionRecord
	access           *driver.AccessTree
	accessN          int
	announcements    []string
	alerts           []string
	rate             float64
	frameRate        float64
	dataDrag         *driver.DragRequest
	dropFormats      []transfer.Format
	clock            time.Duration
	lastUrgency      driver.FrameUrgency
	urgencyHistory   []driver.FrameUrgency
	residency        driver.ResidencyTier
	residencyHistory []driver.ResidencyTier
	opaque           bool
	bg               driver.Color
	occluded         bool
	wideGamut        bool
	showsMaterial    bool
	firstFrames      int
	compositor       driver.CompositorState
	compositorSyncs  int
	compositorReject bool
	overlayLayers    []driver.OverlayLayer
	overlaySyncs     int
	overlayAccept    bool
	damageCalls      int
	lastDamage       []image.Rectangle
	unsupportedViews bool
	embeddedViews    []*EmbeddedView
	placedViews      []driver.ViewPlacement
	placeCalls       int
}

var (
	_ driver.RenderHost        = (*Surface)(nil)
	_ driver.Surface           = (*Surface)(nil)
	_ driver.DamageHost        = (*Surface)(nil)
	_ driver.CompositorHost    = (*Surface)(nil)
	_ driver.OverlayHost       = (*Surface)(nil)
	_ driver.DefinitionSurface = (*Surface)(nil)
	_ driver.ViewSurface       = (*Surface)(nil)
)

func (s *Surface) StartDataDrag(r driver.DragRequest) { s.dataDrag = &r }
func (s *Surface) CancelDataDrag() {
	p := screen{}.CursorPoint()
	s.FinishDataDrag(transfer.Result{Canceled: true, Escaped: true, Point: image.Point{X: p.X, Y: p.Y}})
}
func (s *Surface) SetDropFormats(f []transfer.Format) {
	s.dropFormats = append([]transfer.Format(nil), f...)
}

// DropFormats returns the transfer formats registered by SetDropFormats.
func (s *Surface) DropFormats() []transfer.Format {
	return append([]transfer.Format(nil), s.dropFormats...)
}

// DataDrag returns the active native-source request. Main thread only.
func (s *Surface) DataDrag() *driver.DragRequest { return s.dataDrag }

// FinishDataDrag delivers the native source's result once. Main thread only.
func (s *Surface) FinishDataDrag(r transfer.Result) {
	if d := s.dataDrag; d != nil {
		s.dataDrag = nil
		if d.Done != nil {
			d.Done(r)
		}
	}
}

func (s *Surface) Native() driver.SurfaceNative { return driver.SurfaceNative{} }

// SetMaximizeButton records the button in the window's MaximizeButton
// (platform.MaximizeButtonSurface).
func (s *Surface) SetMaximizeButton(r driver.RectF) { s.w.MaximizeButton = r }

func (s *Surface) Size() (float64, float64, float64) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	return float64(s.w.bounds.Width), float64(s.w.bounds.Height), s.Scale
}

// RefreshRate returns the display's refresh rate, 60 unless
// SetRefreshRate set another.
func (s *Surface) RefreshRate() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rate == 0 {
		return 60
	}
	return s.rate
}

// SetRefreshRate sets the display's refresh rate.
func (s *Surface) SetRefreshRate(hz float64) {
	s.mu.Lock()
	s.rate = hz
	s.mu.Unlock()
}

// SetFrameRate records the frames a second the content asks for
// (platform.FrameRateSurface), which FrameRate returns.
func (s *Surface) SetFrameRate(fps float64) {
	s.mu.Lock()
	s.frameRate = fps
	s.mu.Unlock()
}

// FrameRate returns what SetFrameRate last set, 0 for the display's rate.
func (s *Surface) FrameRate() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frameRate
}

func (s *Surface) refreshPeriodLocked() time.Duration {
	hz := s.rate
	if hz <= 0 {
		hz = 60
	}
	return time.Duration(float64(time.Second) / hz)
}

func (s *Surface) Caps() driver.HostCaps {
	s.mu.Lock()
	wideGamut := s.wideGamut
	showsMaterial := s.showsMaterial
	unsupportedViews := s.unsupportedViews
	s.mu.Unlock()
	caps := driver.CapFrameRateControl | driver.CapNativeDamage | driver.CapCompositorTree
	if !unsupportedViews {
		caps |= driver.CapEmbeddedViews
	}
	if wideGamut {
		caps |= driver.CapWideGamut
	}
	if showsMaterial {
		caps |= driver.CapVibrancy
	}
	return caps
}

func (s *Surface) Occluded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.occluded
}

func (s *Surface) WideGamut() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wideGamut
}

func (s *Surface) ShowsMaterial() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.showsMaterial
}

func (s *Surface) FrameNow() {
	s.mu.Lock()
	now := s.clock
	period := s.refreshPeriodLocked()
	s.mu.Unlock()
	s.Send(driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         false,
		Timestamp:     now,
		RefreshPeriod: period,
	})
}

func (s *Surface) SetResidency(tier driver.ResidencyTier) {
	s.mu.Lock()
	if tier != s.residency || len(s.residencyHistory) == 0 {
		s.residency = tier
		s.residencyHistory = append(s.residencyHistory, tier)
	}
	s.mu.Unlock()
}

func (s *Surface) SetBackground(c driver.Color) {
	s.mu.Lock()
	s.bg = c
	s.mu.Unlock()
}

func (s *Surface) SetOpaque(opaque bool) {
	s.mu.Lock()
	s.opaque = opaque
	s.mu.Unlock()
}

func (s *Surface) FirstFrame() {
	s.mu.Lock()
	s.firstFrames++
	s.mu.Unlock()
}

func (s *Surface) RequestFrame(urgency driver.FrameUrgency) {
	s.mu.Lock()
	s.requests++
	s.lastUrgency = urgency
	s.urgencyHistory = append(s.urgencyHistory, urgency)
	s.mu.Unlock()
}

func (s *Surface) storePixelsLocked(pix []byte, stride, width, height int) {
	s.frames++
	s.pixW, s.pixH = width, height
	need := 4 * width * height
	if cap(s.pixels) < need || cap(s.pixels) > need*2 {
		s.pixels = make([]byte, need)
	} else {
		s.pixels = s.pixels[:need]
	}
	for y := 0; y < height; y++ {
		copy(s.pixels[y*4*width:(y+1)*4*width], pix[y*stride:])
	}
}

func (s *Surface) PresentPixels(pix []byte, stride, width, height int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storePixelsLocked(pix, stride, width, height)
}

func (s *Surface) PresentDamage(pix []byte, stride, width, height int, damage []image.Rectangle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.damageCalls++
	s.lastDamage = append(s.lastDamage[:0], damage...)
	if s.frames > 0 && s.pixW == width && s.pixH == height && len(s.pixels) == 4*width*height && len(damage) > 0 {
		s.frames++
		rowBytes := width * 4
		for _, dr := range damage {
			x0 := max(dr.Min.X, 0)
			y0 := max(dr.Min.Y, 0)
			x1 := min(dr.Max.X, width)
			y1 := min(dr.Max.Y, height)
			if x0 >= x1 || y0 >= y1 {
				continue
			}
			xOff := x0 * 4
			span := (x1 - x0) * 4
			for y := y0; y < y1; y++ {
				dstOff := y*rowBytes + xOff
				srcOff := y*stride + xOff
				copy(s.pixels[dstOff:dstOff+span], pix[srcOff:srcOff+span])
			}
		}
		return
	}
	s.storePixelsLocked(pix, stride, width, height)
}

func (s *Surface) SyncCompositor(layers []driver.CompositorLayer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.compositorReject {
		return false
	}
	if s.compositor.Sync(layers) {
		s.compositorSyncs++
	}
	return true
}

func (s *Surface) SyncOverlays(layers []driver.OverlayLayer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.overlayAccept && len(layers) > 0 {
		return false
	}
	s.overlaySyncs++
	if len(layers) == 0 {
		s.overlayLayers = nil
		return true
	}
	cloned := make([]driver.OverlayLayer, len(layers))
	for i, l := range layers {
		l.Anims = slices.Clone(l.Anims)
		cloned[i] = l
	}
	s.overlayLayers = cloned
	return true
}

func (s *Surface) SetCursor(c driver.Cursor) {
	s.mu.Lock()
	s.cursor = c
	s.mu.Unlock()
}

func (s *Surface) SetTextInput(t driver.TextInputState) {
	s.mu.Lock()
	s.textInput = t
	s.mu.Unlock()
}

func (s *Surface) UpdateAccessibility(tree *driver.AccessTree) {
	s.mu.Lock()
	s.access = tree
	s.accessN++
	if tree != nil {
		for _, a := range tree.Announcements {
			if a != "" {
				s.announcements = append(s.announcements, a)
			}
		}
		for _, a := range tree.Alerts {
			if a != "" {
				s.alerts = append(s.alerts, a)
			}
		}
	}
	s.mu.Unlock()
}

func (s *Surface) ApplyAccessibilityDelta(delta *driver.AccessDelta) {
	s.mu.Lock()
	s.access = delta.Apply(s.access)
	s.accessN++
	if delta != nil {
		for _, a := range delta.Announcements {
			if a != "" {
				s.announcements = append(s.announcements, a)
			}
		}
		for _, a := range delta.Alerts {
			if a != "" {
				s.alerts = append(s.alerts, a)
			}
		}
	}
	s.mu.Unlock()
}

// Send delivers an event to the window's content, on the main thread, and
// returns what the content answered.
func (s *Surface) Send(ev driver.SurfaceEvent) driver.EventOutcome {
	return s.w.H.SurfaceEvent(ev)
}

// Clock returns the surface's deterministic virtual monotonic clock.
func (s *Surface) Clock() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

// Advance advances the surface's virtual monotonic clock by dt and returns the
// updated reading.
func (s *Surface) Advance(dt time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if dt > 0 {
		s.clock += dt
	}
	return s.clock
}

// StepFrame advances the virtual clock by dt and, if a frame request is pending,
// clears pending requests and dispatches a SurfaceFrame carrying Paced,
// Timestamp, TargetPresent, and RefreshPeriod.
func (s *Surface) StepFrame(dt time.Duration) bool {
	s.mu.Lock()
	if dt > 0 {
		s.clock += dt
	}
	pending := s.requests > 0
	urgency := s.lastUrgency
	now := s.clock
	period := s.refreshPeriodLocked()
	s.requests = 0
	s.mu.Unlock()
	if pending {
		s.Send(driver.SurfaceEvent{
			Kind:          driver.SurfaceFrame,
			Paced:         urgency == driver.FramePaced,
			Timestamp:     now,
			TargetPresent: now + period,
			RefreshPeriod: period,
		})
	}
	return pending
}

// Frame draws a frame when the content asked for one since the last, as
// the display would, and reports whether it did.
func (s *Surface) Frame() bool {
	s.mu.Lock()
	pending := s.requests > 0
	now := s.clock
	period := s.refreshPeriodLocked()
	s.requests = 0
	s.mu.Unlock()
	if pending {
		s.Send(driver.SurfaceEvent{
			Kind:          driver.SurfaceFrame,
			Timestamp:     now,
			RefreshPeriod: period,
		})
	}
	return pending
}

// SetOccluded configures whether the fake surface reports itself occluded.
func (s *Surface) SetOccluded(occluded bool) {
	s.mu.Lock()
	s.occluded = occluded
	s.mu.Unlock()
}

// SetWideGamut configures whether the fake surface reports wide-gamut support.
func (s *Surface) SetWideGamut(wide bool) {
	s.mu.Lock()
	s.wideGamut = wide
	s.mu.Unlock()
}

// SetShowsMaterial configures whether the fake surface reports native vibrancy material.
func (s *Surface) SetShowsMaterial(shows bool) {
	s.mu.Lock()
	s.showsMaterial = shows
	s.mu.Unlock()
}

// SetCompositorAccept configures whether SyncCompositor accepts native promotion.
func (s *Surface) SetCompositorAccept(accept bool) {
	s.mu.Lock()
	s.compositorReject = !accept
	s.mu.Unlock()
}

// SetOverlayAccept configures whether SyncOverlays accepts native overlay lowering.
func (s *Surface) SetOverlayAccept(accept bool) {
	s.mu.Lock()
	s.overlayAccept = accept
	s.mu.Unlock()
}

// LastUrgency returns the urgency passed to the most recent RequestFrame call.
func (s *Surface) LastUrgency() driver.FrameUrgency {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUrgency
}

// UrgencyHistory returns a copy of all FrameUrgency values passed to RequestFrame.
func (s *Surface) UrgencyHistory() []driver.FrameUrgency {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.urgencyHistory)
}

// Residency returns the last ResidencyTier passed to SetResidency.
func (s *Surface) Residency() driver.ResidencyTier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.residency
}

// ResidencyHistory returns a copy of the recorded ResidencyTier transitions.
func (s *Surface) ResidencyHistory() []driver.ResidencyTier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.residencyHistory)
}

// Opaque returns what SetOpaque last set.
func (s *Surface) Opaque() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opaque
}

// Background returns what SetBackground last set.
func (s *Surface) Background() driver.Color {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bg
}

// FirstFrames returns how many times FirstFrame was called.
func (s *Surface) FirstFrames() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.firstFrames
}

// CompositorLayers returns a copy of the currently synced compositor layers.
func (s *Surface) CompositorLayers() []driver.CompositorLayer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.compositor.Layers())
}

// CompositorSyncs returns how many times SyncCompositor observed a layer change.
func (s *Surface) CompositorSyncs() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compositorSyncs
}

// OverlayLayers returns a copy of the currently lowered overlay layers.
func (s *Surface) OverlayLayers() []driver.OverlayLayer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.overlayLayers)
}

// OverlaySyncs returns how many times SyncOverlays was invoked.
func (s *Surface) OverlaySyncs() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overlaySyncs
}

// DamageCalls returns how many times PresentDamage was called.
func (s *Surface) DamageCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.damageCalls
}

// LastDamage returns a copy of the damage rectangles passed to the last PresentDamage call.
func (s *Surface) LastDamage() []image.Rectangle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.lastDamage)
}

// Frames returns how many frames were presented.
func (s *Surface) Frames() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frames
}

// Pixel returns the color of a pixel of the last frame, as BGRA.
func (s *Surface) Pixel(x, y int) [4]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x < 0 || y < 0 || x >= s.pixW || y >= s.pixH {
		return [4]byte{}
	}
	p := s.pixels[(y*s.pixW+x)*4:]
	return [4]byte{p[0], p[1], p[2], p[3]}
}

// Cursor returns the pointer shape the content set; TextInput whether it
// asked for text input.
func (s *Surface) Cursor() driver.Cursor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}

// TextInput reports whether text input is on, and the caret.
func (s *Surface) TextInput() (bool, driver.RectF) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.textInput.Active, s.textInput.Caret
}

// TextInputState returns the last state of text input the content set.
func (s *Surface) TextInputState() driver.TextInputState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.textInput
}

func (s *Surface) ShowDefinition(text string, x, y float64, font driver.DefinitionFont) bool {
	s.mu.Lock()
	s.definitions = append(s.definitions, DefinitionRecord{Text: text, X: x, Y: y, Font: font})
	s.mu.Unlock()
	return true
}

func (s *Surface) Definitions() []DefinitionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.definitions)
}

// Accessibility returns the last accessibility tree the content gave, and
// how many it gave.
func (s *Surface) Accessibility() (*driver.AccessTree, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.access, s.accessN
}

// Announcements returns copies of non-empty accessibility announcements and alerts
// captured across UpdateAccessibility and ApplyAccessibilityDelta calls.
func (s *Surface) Announcements() (announcements, alerts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.announcements) > 0 {
		announcements = append([]string(nil), s.announcements...)
	}
	if len(s.alerts) > 0 {
		alerts = append([]string(nil), s.alerts...)
	}
	return announcements, alerts
}

// ClearAnnouncements discards previously captured announcements and alerts.
func (s *Surface) ClearAnnouncements() {
	s.mu.Lock()
	clear(s.announcements)
	clear(s.alerts)
	s.announcements = s.announcements[:0]
	s.alerts = s.alerts[:0]
	s.mu.Unlock()
}

// secrets keeps secrets in memory. Like the real stores it may be called
// from any goroutine.
type secrets struct{ b *Backend }

func (s secrets) SetSecret(service, account string, secret []byte) error {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.b.secretError != nil {
		return s.b.secretError
	}
	if s.b.secrets == nil {
		s.b.secrets = map[[2]string][]byte{}
	}
	s.b.secrets[[2]string{service, account}] = bytes.Clone(secret)
	return nil
}

func (s secrets) Secret(service, account string) ([]byte, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.b.secretError != nil {
		return nil, s.b.secretError
	}
	v, ok := s.b.secrets[[2]string{service, account}]
	if !ok {
		return nil, driver.ErrSecretNotFound
	}
	return bytes.Clone(v), nil
}

func (s secrets) DeleteSecret(service, account string) error {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.b.secretError != nil {
		return s.b.secretError
	}
	delete(s.b.secrets, [2]string{service, account})
	return nil
}

// StoredSecret returns the secret stored for service and account, as the
// system's store would show it.
func (b *Backend) StoredSecret(service, account string) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.secrets[[2]string{service, account}]
	return bytes.Clone(v), ok
}

// SetSecretError makes every Secrets call fail with err, or work again
// when err is nil. It may be called from any goroutine.
func (b *Backend) SetSecretError(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.secretError = err
}
