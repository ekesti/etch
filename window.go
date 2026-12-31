package etch

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	hostdevparam "ekesti.dev/etch/internal/devhost/devparam"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// TitleBarStyle selects how the title bar of a framed window looks.
type TitleBarStyle string

// Title bar styles.
const (
	TitleBarDefault TitleBarStyle = "default"
	// TitleBarHidden gives content the whole window while keeping the
	// window controls, which sit over it (see WindowOptions.TitleBarStyle).
	TitleBarHidden TitleBarStyle = "hidden"
	// TitleBarHiddenInset is TitleBarHidden with the window controls inset
	// further from the edges (macOS; TitleBarHidden elsewhere).
	TitleBarHiddenInset TitleBarStyle = "hiddenInset"
)

// Vibrancy selects a translucent, blurred material drawn behind transparent
// window or flyout content (macOS and Windows 11 22H2).
type Vibrancy string

// Cross-platform vibrancy materials. OS-specific materials (such as Windows
// Mica/Acrylic or extra AppKit materials) live in native/windows and native/macos.
const (
	VibrancyNone       Vibrancy = ""
	VibrancyWindow     Vibrancy = "window"
	VibrancyContent    Vibrancy = "content"
	VibrancySidebar    Vibrancy = "sidebar"
	VibrancyHeader     Vibrancy = "header"
	VibrancyTitlebar   Vibrancy = "titlebar"
	VibrancyMenu       Vibrancy = "menu"
	VibrancyPopover    Vibrancy = "popover"
	VibrancyHUD        Vibrancy = "hud"
	VibrancySheet      Vibrancy = "sheet"
	VibrancyGlass      Vibrancy = "glass"
	VibrancyGlassClear Vibrancy = "glass-clear"
)

// WindowLevel selects a window's stacking tier.
type WindowLevel uint8

// Window stacking tiers.
const (
	// LevelNormal is a standard application window.
	LevelNormal WindowLevel = iota
	// LevelFloating floats above normal application windows.
	LevelFloating
	// LevelStatus floats at the status/menu-bar tier and may overlap the
	// system menu bar or panel exclusive zones (macOS, Wayland).
	LevelStatus
	// LevelPopUp floats at the popup/menu tier above status bars and other
	// application windows.
	LevelPopUp
)

// WindowFocus selects when a window takes keyboard focus.
type WindowFocus uint8

// Window keyboard focus policies.
const (
	// FocusDefault is normal focus behavior (for Panel: takes keyboard on
	// show and click without activating the application).
	FocusDefault WindowFocus = iota
	// FocusOnDemand lets clicks dispatch to controls without stealing keyboard
	// focus from the active application; explicit Window.Focus() or clicking a
	// text input still promotes the window to take keyboard focus.
	FocusOnDemand
	// FocusNever prevents the window from ever taking keyboard focus (pure HUD
	// or non-focusable overlay).
	FocusNever
)

// Point is a position in screen coordinates.
type Point struct{ X, Y int }

// Size is a width and height in DIPs.
type Size struct{ Width, Height int }

// Rectangle is a position and size in screen coordinates (DIPs, origin at
// the top-left corner of the primary display).
type Rectangle struct{ X, Y, Width, Height int }

// WindowOptions configures NewWindow. The zero value is a visible,
// resizable 800x600 window centered on screen.
type WindowOptions struct {
	// Title of the window. Defaults to the application name.
	Title string

	// Width and Height of the window in DIPs (default 800x600).
	Width, Height int
	// UseContentSize makes Width and Height describe the content area instead
	// of the whole window.
	UseContentSize bool
	// Position, when set, places the top-left corner at the given screen
	// coordinates (even at 0, 0). Nil centers the window on screen.
	Position            *Point
	MinWidth, MinHeight int
	MaxWidth, MaxHeight int

	// Hidden creates the window without showing it. Call Show, typically
	// from OnReadyToShow, to avoid a blank window.
	Hidden bool
	// ConsumeActivationClick consumes the click that makes a non-key
	// window key, without sending the press to its content (macOS,
	// Windows); system window controls keep their own behavior, while
	// custom title-bar drag regions require the window to be active first.
	// By default the activation click also reaches the content. Other
	// platforms ignore it.
	ConsumeActivationClick bool
	// Frameless removes the title bar and window chrome.
	Frameless bool
	// TitleBarStyle hides the title bar but keeps the window controls, so
	// content fills the window and draws its own title bar under them:
	// the traffic lights on macOS, and minimize, maximize and close at the
	// top corner on Linux and Windows. On Linux Etch renders client-side
	// title buttons following the desktop's button layout, which decides
	// which show and on which side, possibly none.
	TitleBarStyle TitleBarStyle
	// TrafficLightPosition moves the window controls of a window with a
	// hidden title bar (macOS): the top-left corner of the close button
	// goes this far from the top-left corner of the window.
	TrafficLightPosition *Point
	// TitleBarHeight is the height of the title bar in a window with a
	// hidden title bar (Linux, Windows): the window controls fill it on
	// Windows and are centered in it on Linux. Zero is 32 on Windows, as
	// Windows 11's own title bars, and the height of the desktop's header
	// bars on Linux.
	TitleBarHeight int
	// HideWindowButtons hides the window controls of a window with a hidden
	// title bar (TitleBarStyle), which keeps the rest of it: the shadow,
	// the rounded corners and the resizing edges, the top one included,
	// which a Frameless window lacks on Windows. Content can draw its own
	// controls anywhere and call Minimize, Maximize, Unmaximize and Close.
	HideWindowButtons bool

	DisableResize     bool
	DisableMove       bool
	DisableMinimize   bool
	DisableMaximize   bool
	DisableClose      bool
	DisableFullScreen bool
	DisableShadow     bool
	// Level selects the window's stacking tier. LevelNormal is a standard
	// window; LevelFloating floats above normal windows; LevelStatus and
	// LevelPopUp float at or above the system menu bar / panel exclusive zone.
	// Panel defaults to LevelFloating when Level is LevelNormal.
	Level WindowLevel
	// Focus selects when the window takes keyboard focus. FocusDefault is
	// standard focus; FocusOnDemand lets button clicks run without stealing
	// focus while still allowing Focus() and text inputs to take the keyboard;
	// FocusNever keeps the window strictly non-focusable.
	Focus      WindowFocus
	FullScreen bool
	// Maximized creates the window maximized.
	Maximized bool
	// SkipTaskbar hides the window from the taskbar (Linux, Windows).
	SkipTaskbar bool
	// AutoHideMenuBar keeps the window's menu bar out of sight until the
	// user presses Alt or F10, and hides it again once they leave it
	// (Linux, Windows). Its keyboard shortcuts work all along.
	AutoHideMenuBar bool
	// Transparent makes the window background transparent so transparent
	// content shows the desktop through.
	Transparent bool
	// BackgroundColor fills the window until content paints, avoiding a
	// flash of another color while starting up. CSS syntax: "#1e1e1e",
	// "#rgba", "rgb(30 30 30)", or "light-dark(#f5f5f7, #1e1e1e)" to follow
	// light or dark appearance.
	BackgroundColor string
	// Vibrancy puts a translucent, blurred material behind transparent
	// content (macOS and Windows 11 22H2), e.g. VibrancySidebar or
	// native/windows.VibrancyMica.
	// On Windows, only a window created with a material can show one, and it
	// has no menu bar: Alt and F10 open its menus in a popup.
	Vibrancy Vibrancy
	// VibrancyTint tints the material, in the syntax of BackgroundColor:
	// "#80ff0000", "rgba(255, 0, 0, 0.5)", or "light-dark(...)" to follow
	// the appearance. Only macOS 26's Liquid Glass takes a tint; other
	// materials and platforms ignore it.
	VibrancyTint string
	// VibrancyInteractive enables interactive Liquid Glass visual response on
	// macOS 26+ (NSGlassEffectView effectIsInteractive), adding subtle feedback
	// when the user interacts with glass surfaces. Other materials and
	// platforms ignore it.
	VibrancyInteractive bool
	// CornerRadius rounds a frameless window's corners on macOS, in DIPs:
	// its content and material are cut to them, and its shadow follows
	// them, as a launcher's or a floating panel's. The window need not be
	// Transparent: its BackgroundColor fills its content, inside the
	// corners. On a titled window, macOS draws its corners at this radius
	// in place of the system's, and still widens them near the rounded
	// corners of a display, as it does its own. Windows 11 rounds a
	// frameless window given one with the corners of its own windows,
	// whatever the radius; Linux does not round it.
	CornerRadius int
	// Opacity of the window between 0 and 1. Nil defaults to 1 (fully opaque);
	// non-nil values are clamped to [0, 1].
	Opacity *float64
	// IgnoreMouseEvents creates the window letting the mouse through to
	// what is behind it, as SetIgnoreMouseEvents(true) does: an overlay
	// that marks a part of the screen never takes a click, not even
	// between its creation and that call.
	IgnoreMouseEvents bool
	// Parent makes this window a child window that stays on top of it
	// and closes with it. It can go to any display, and stays where it is
	// as its parent moves. On macOS it is ordered above its parent
	// whenever the parent comes in front, stays above a parent at a higher
	// Level, goes with it into full screen, and hides while the
	// parent is minimized or hidden. The Parent may be a flyout, a tray's
	// included: without Position, the window is centered over it, in the
	// work area of its display, and stays above it.
	Parent *Window
	// Modal makes a child window modal to its Parent, which takes no
	// input until it closes: a sheet of the parent on macOS, unless the
	// parent is a flyout. A flyout stays open while a window is modal to
	// it, wherever the keyboard goes, and closing the flyout closes the
	// window: a confirmation a tray's flyout asks for, wider than it.
	Modal bool

	// Panel makes the window a panel, as the windows of launchers and
	// quick entry (Spotlight, Raycast) are: it floats above the windows of
	// all apps, on whichever Space or virtual desktop the user is on, over
	// full-screen apps too, and stays out of the taskbar, the Dock and the
	// app switcher. It cannot be minimized, maximized or go full screen. On
	// macOS, showing or focusing it gives it the keyboard without
	// activating the app, so the app the user was in stays active and gets
	// the keyboard back when the panel hides.
	Panel bool

	// StateKey remembers the window's position, size, and maximized and
	// full screen state under this key, in window-state.json in
	// PathUserData or the store of App.SetWindowStateStore, saved when
	// the window closes and when the app quits. A window created with the
	// same key, for example at the next launch, gets them back as long as
	// it would show on a connected display: they override Position,
	// Width, Height, UseContentSize, Maximized and FullScreen.
	// App.ClearWindowStates forgets them.
	StateKey string

	// Content makes the window show native UI that Etch draws itself, on
	// the GPU where it can, built with package ui.
	Content Content
}

// WindowState is what WindowOptions.StateKey remembers of a window: its
// bounds in the normal state, which it gets back when it leaves the
// maximized or full screen state, and that state.
type WindowState struct {
	X          int  `json:"x"`
	Y          int  `json:"y"`
	Width      int  `json:"width"`
	Height     int  `json:"height"`
	Maximized  bool `json:"maximized,omitzero"`
	FullScreen bool `json:"fullScreen,omitzero"`
	// PixelX, PixelY, PixelWidth and PixelHeight are the normal bounds in
	// the screen's pixels, which Windows keeps: where displays have
	// different scales, X and Y change with the scales, and earlier
	// versions' cannot tell the displays apart. Without them, a window is
	// centered there when the displays have different scales.
	PixelX      int `json:"pixelX,omitzero"`
	PixelY      int `json:"pixelY,omitzero"`
	PixelWidth  int `json:"pixelWidth,omitzero"`
	PixelHeight int `json:"pixelHeight,omitzero"`
}

// WindowStateStore keeps the states of the windows with a
// WindowOptions.StateKey, by key, for App.SetWindowStateStore. Etch calls
// it on the main thread, so it should return quickly. It keeps every
// field of a state, as JSON does: on Windows, a window whose state lost
// its pixels (WindowState.PixelX) is centered when the displays have
// different scales.
//
// In a quit, the states are saved after the OnBeforeQuit listeners have
// run, as each window closes, and once more after the event loop has
// stopped, right before the OnQuit listeners run: states that the app
// removes from the store itself in OnBeforeQuit are written again.
// App.ClearWindowStates drops them for good instead, from any of those
// listeners or at any other time, through SaveWindowStates with no
// states.
type WindowStateStore interface {
	// LoadWindowStates returns the saved states. It is called once, when
	// the first window with a StateKey is created. Without states (nil, or
	// an error) windows get their options.
	LoadWindowStates() (map[string]WindowState, error)
	// SaveWindowStates replaces the saved states with states, which the
	// store may keep. It is called when a window with a StateKey closes
	// and when the app quits, if a state changed, and with an empty map
	// by App.ClearWindowStates. After an error the next call saves the
	// states again.
	SaveWindowStates(states map[string]WindowState) error
}

// SetWindowStateStore keeps the states of windows (WindowOptions.StateKey)
// in s, such as the app's own database, instead of window-state.json in
// PathUserData. nil restores the file. Call it before the first window
// with a StateKey is created, usually before Run. Browsers keep no window
// state, and never call s.
func (a *Application) SetWindowStateStore(s WindowStateStore) {
	a.mu.Lock()
	a.stateStore = s
	a.mu.Unlock()
}

// ClearWindowStates forgets the states of the windows
// (WindowOptions.StateKey), as an app's "Reset settings" does: it saves
// no states to the store (window-state.json, or the store of
// SetWindowStateStore, with an empty map), and the windows save theirs no
// more for the rest of the run. The windows open keep their bounds; those
// created afterwards, as those of the next launch, get their options.
// It may be called at any time, from any goroutine, from the OnBeforeQuit,
// OnWillQuit and OnQuit listeners too, which run before the quit's last
// save, and before Run. It returns the store's error; the next save, when
// a window closes or the app quits, tries again.
func (a *Application) ClearWindowStates() error {
	if !a.initialized.Load() || isMainThread() {
		return clearWindowStates()
	}
	return onMainValue(clearWindowStates)
}

// Window is a native window hosting Content. Create windows with
// NewWindow once the application is ready.
type Window struct {
	id     int
	parent *Window
	// flyout places a window NewFlyout created, at flyoutSize, the size
	// it asked for. Main thread only.
	flyout     *driver.Flyout
	flyoutSize driver.Size
	// panel is WindowOptions.Panel, focus is WindowOptions.Focus.
	panel bool
	focus WindowFocus
	// cornerRadius is WindowOptions.CornerRadius: the content rounds its
	// own corners to it where the system does not (Windows 10).
	cornerRadius int
	// transparent is WindowOptions.Transparent: the window shows what is
	// behind it, so that the arc of its corners has something to show.
	// frameless is WindowOptions.Frameless.
	transparent, frameless bool
	// active tells that the window is drawn as active (active.go);
	// focusKnown, that it had the keyboard once or showed without it;
	// keepActive, that setActiveAppearance keeps it active. Main thread
	// only.
	active, focusKnown, keepActive bool
	// focusedAt orders the windows by when they last had the keyboard,
	// from focusCount, 0 for never: raiseApp shows the latest. Main
	// thread only.
	focusedAt uint64
	// fit sizes a flyout that takes its content's size (FitContent), nil
	// for others. Main thread only.
	fit *fitContent
	// native is only accessed on the main thread; nil once destroyed.
	content         bool
	conn            atomic.Pointer[content.Conn]
	embeddedViews   []*NativeView
	invalidating    atomic.Bool
	accessibilityOn atomic.Bool

	// native is only accessed on the main thread (and read under windows.Mutex
	// by host.Windows); nil once destroyed.
	native        driver.Window
	destroyed     atomic.Bool
	visible       atomic.Bool
	lastFocusSeq  atomic.Uint64
	closing       bool // re-entrancy guard in close()/ShouldClose(); main thread only.
	closed        bool // re-entrancy guard in Closed()/destroy(); main thread only.
	shown         bool
	visTouched    bool // Show/ShowInactive/Hide called explicitly (e.g. from OnWindowCreated); main thread only.
	restoredState bool // restored from a valid saved StateKey entry; main thread only.
	readyShow     bool
	// showLater tells that NewWindow left showing the window of native UI
	// to the main loop's next turn (settleShow), and framing that its
	// content draws a frame. Main thread only.
	showLater, framing bool
	// background is the BackgroundColor, if any. Main thread only.
	background *driver.Background
	// vibrancyTint is VibrancyTint, if any. Main thread only.
	vibrancyTint *driver.Background
	// hiddenTitleBar is a TitleBarStyle that hides the title bar; hideWindowButtons mirrors WindowOptions. Main thread only.
	hiddenTitleBar    bool
	hideWindowButtons bool
	// thumbButtons and thumbClick track Windows taskbar thumbnail buttons when set via native/windows.SetThumbBar.
	thumbButtons []driver.ThumbButton
	thumbClick   func(int)
	// title is the title the app set; representedFile and documentEdited are
	// the document the window shows (stateMu guards read-only getters).
	stateMu         sync.RWMutex
	title           string
	representedFile string
	documentEdited  bool
	// stateKey is WindowOptions.StateKey; stateTimer captures the state
	// once it settled. Main thread only.
	stateKey   string
	stateTimer *time.Timer

	onClose           listeners[func(*CloseEvent)]
	onClosed          listeners[func()]
	onFocus           listeners[func()]
	onBlur            listeners[func()]
	onShow            listeners[func()]
	onHide            listeners[func()]
	onReadyToShow     listeners[func()]
	onResize          listeners[func()]
	onFileDrop        listeners[func(*FileDropEvent)]
	onMove            listeners[func()]
	onMaximize        listeners[func()]
	onUnmaximize      listeners[func()]
	onMinimize        listeners[func()]
	onRestore         listeners[func()]
	onEnterFullScreen listeners[func()]
	onLeaveFullScreen listeners[func()]
}

var windows struct {
	sync.Mutex
	nextID  int
	flyouts int
	list    []*Window
	focused *Window
}

var windowSnapshotPool = sync.Pool{
	New: func() any { return new([]*Window) },
}

func withWindowsSnapshot(fn func([]*Window)) {
	bp := windowSnapshotPool.Get().(*[]*Window)
	windows.Lock()
	buf := append((*bp)[:0], windows.list...)
	windows.Unlock()
	defer func() {
		clear(buf)
		*bp = buf[:0]
		windowSnapshotPool.Put(bp)
	}()
	fn(buf)
}

// focusCount counts the times a window took the keyboard
// (Window.focusedAt). Main thread only.
var focusCount uint64

// NewWindow creates a window. It must be called after the application is
// ready (see Application.WhenReady); when called from another goroutine it
// waits for that.
func NewWindow(opts WindowOptions) (*Window, error) {
	// Validate in the caller's goroutine so mistakes point at the call.
	bg, err := backgroundOption(opts.BackgroundColor)
	if err != nil {
		return nil, err
	}
	tint, err := backgroundOption(opts.VibrancyTint)
	if err != nil {
		return nil, err
	}
	return createWindow("NewWindow", opts, bg, tint, nil)
}

// createWindow creates a window, or a flyout, once the application is
// ready.
func createWindow(caller string, opts WindowOptions, bg, tint *driver.Background, flyout *flyoutOptions) (*Window, error) {
	main := isMainThread()
	if !main {
		App.waitReady()
		if loop.stopped() {
			return nil, ErrLoopStopped
		}
	} else if !App.IsReady() {
		if loop.stopped() {
			return nil, ErrLoopStopped
		}
		return nil, errors.New("etch: " + caller + " called before the application is ready; create windows in App.WhenReady")
	}
	var (
		w   *Window
		err error
		ran bool
	)
	onMain(func() {
		ran = true
		w, err = newWindow(opts, bg, tint, flyout)
		if err == nil && !main {
			// Called from another goroutine, NewWindow returns while the
			// main thread goes on drawing: the window of native UI shows
			// before it does.
			w.settleShow()
		}
	})
	if !ran {
		return nil, ErrLoopStopped
	}
	return w, err
}

func backgroundOption(s string) (*driver.Background, error) {
	if s == "" {
		return nil, nil
	}
	bg, err := driver.ParseBackground(s)
	if err != nil {
		return nil, err
	}
	return &bg, nil
}

func themeIsDark() bool {
	if host.ThemeReadDark != nil {
		return host.ThemeReadDark()
	}
	return backend().Theme().IsDark()
}

// backgroundColor returns the window's background for the current
// appearance, or nil. Main thread only.
func (w *Window) backgroundColor() *driver.Color {
	if w.background == nil {
		return nil
	}
	c := w.background.Light
	if w.background.Dark != c && themeIsDark() {
		c = w.background.Dark
	}
	return &c
}

// vibrancyTintColor returns the window's material tint for the current
// appearance, or nil. Main thread only.
func (w *Window) vibrancyTintColor() *driver.Color {
	if w.vibrancyTint == nil {
		return nil
	}
	c := w.vibrancyTint.Light
	if w.vibrancyTint.Dark != c && themeIsDark() {
		c = w.vibrancyTint.Dark
	}
	return &c
}

// updateBackgrounds gives windows with a light and a dark background the
// one of the current appearance. Main thread only.
func updateBackgrounds() {
	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			if bg := w.background; w.native != nil && bg != nil && bg.Light != bg.Dark {
				w.native.SetBackgroundColor(*w.backgroundColor())
			}
			if tint := w.vibrancyTint; w.native != nil && tint != nil && tint.Light != tint.Dark {
				w.native.SetVibrancyTint(w.vibrancyTintColor())
			}
		}
	})
}

func newWindow(opts WindowOptions, bg, tint *driver.Background, flyout *flyoutOptions) (*Window, error) {
	if opts.Parent != nil && (opts.Parent.native == nil || opts.Parent.IsDestroyed()) {
		return nil, fmt.Errorf("etch: parent window: %w", ErrWindowClosed)
	}
	windows.Lock()
	windows.nextID++
	id := windows.nextID
	windows.Unlock()

	w := &Window{id: id, parent: opts.Parent, stateKey: opts.StateKey, background: bg, vibrancyTint: tint, content: opts.Content.Valid(), panel: opts.Panel && flyout == nil, focus: opts.Focus, active: true, cornerRadius: opts.CornerRadius, transparent: opts.Transparent, frameless: opts.Frameless}
	if flyout != nil {
		w.fit = flyout.fit
		if flyout.onBeforeClose != nil {
			fn := flyout.onBeforeClose
			w.OnClose(func(e *CloseEvent) {
				if !fn() {
					e.PreventDefault()
				}
			})
		}
		if flyout.onClosed != nil {
			w.OnClosed(flyout.onClosed)
		}
	}
	w.hiddenTitleBar = !opts.Frameless && (opts.TitleBarStyle == TitleBarHidden || opts.TitleBarStyle == TitleBarHiddenInset)
	w.hideWindowButtons = opts.HideWindowButtons
	popts := w.platformOptions(&opts)
	popts.BackgroundColor = w.backgroundColor()
	popts.Surface = opts.Content.Valid()
	if opts.Transparent {
		// Backends keep transparent windows clear; so do theme changes.
		w.background = nil
	}
	if flyout != nil {
		w.flyout = flyout.flyout
		if t := flyout.tray; t != nil {
			nt, ok := t.get()
			if !ok || nt == nil {
				return nil, errors.New("etch: NewFlyout: the tray was destroyed")
			}
			w.flyout.Tray = nt
		}
		w.flyoutSize = driver.Size{Width: popts.Width, Height: popts.Height}
		popts.Flyout = w.flyout
		if !w.flyout.Focusable {
			popts.Focus = driver.FocusNever
		}
		popts.Center = false
	}
	if w.stateKey != "" {
		restoreWindowState(w.stateKey, popts)
	}
	if hostdevparam.IsDev() && flyout == nil {
		restoreDevWindowState(devWindowKey(w), popts)
	}
	popts.Maximized = popts.Maximized && popts.Maximizable
	popts.FullScreen = popts.FullScreen && popts.Fullscreenable
	w.title = popts.Title
	nw, err := backend().NewWindow(popts, &windowHandler{w})
	if err != nil {
		return nil, fmt.Errorf("etch: cannot create window: %w", err)
	}
	w.native = nw
	w.visible.Store(nw.IsVisible())
	if opts.IgnoreMouseEvents {
		// Before the window shows, and on the turn that made it: no click
		// reaches it in between.
		nw.SetIgnoreMouseEvents(true)
	}
	if w.stateKey != "" {
		w.initState(popts)
	}
	if w.content {
		w.attachContent(opts.Content)
	}

	windows.Lock()
	windows.list = append(windows.list, w)
	if w.flyout != nil {
		windows.flyouts++
	}
	windows.Unlock()

	fire1(&App.onWindowCreated, w)
	if !w.visTouched && w.native != nil {
		switch {
		case opts.Hidden:
		case w.content:
			// The window of native UI shows, and its view runs for the first
			// frame, once NewWindow returned on the main thread, so that the
			// view can use what NewWindow returns (#1053): shown now, the
			// window would draw its first frame at once on some systems, as
			// AppKit may display a window it orders in and Windows a window
			// maximized as it shows. The frame the content asked for draws on
			// that turn as well, while the window is still hidden, as a
			// window made Hidden draws its first, or as it shows.
			w.showLater = true
			PostOnMain(w.settleShow)
		default:
			w.Show()
		}
	}
	return w, nil
}

func (w *Window) platformOptions(o *WindowOptions) *driver.WindowOptions {
	var x, y int
	center := true
	if o.Position != nil {
		x, y, center = o.Position.X, o.Position.Y, false
	}
	opacity := 1.0
	if o.Opacity != nil {
		opacity = min(max(*o.Opacity, 0), 1)
	}
	width, height := o.Width, o.Height
	if width <= 0 {
		width = 800
	}
	if height <= 0 {
		height = 600
	}
	minSize := driver.Size{Width: max(o.MinWidth, 0), Height: max(o.MinHeight, 0)}
	maxSize := driver.Size{Width: max(o.MaxWidth, 0), Height: max(o.MaxHeight, 0)}
	width, height = driver.ClampWindowSize(width, height, minSize, maxSize)
	p := &driver.WindowOptions{
		Title:                  o.Title,
		X:                      x,
		Y:                      y,
		Width:                  width,
		Height:                 height,
		Center:                 center,
		UseContentSize:         o.UseContentSize,
		MinSize:                minSize,
		MaxSize:                maxSize,
		Resizable:              !o.DisableResize,
		Movable:                !o.DisableMove,
		Minimizable:            !o.DisableMinimize,
		Maximizable:            !o.DisableMaximize,
		Closable:               !o.DisableClose,
		Focus:                  driver.WindowFocus(o.Focus),
		Fullscreenable:         !o.DisableFullScreen,
		Level:                  driver.WindowLevel(o.Level),
		FullScreen:             o.FullScreen,
		Maximized:              o.Maximized,
		SkipTaskbar:            o.SkipTaskbar,
		AutoHideMenu:           o.AutoHideMenuBar,
		HasShadow:              !o.DisableShadow,
		Frameless:              o.Frameless,
		Transparent:            o.Transparent,
		TitleBarStyle:          string(o.TitleBarStyle),
		TitleBarHeight:         max(o.TitleBarHeight, 0),
		HideWindowButtons:      o.HideWindowButtons,
		Vibrancy:               string(o.Vibrancy),
		VibrancyTint:           w.vibrancyTintColor(),
		VibrancyInteractive:    o.VibrancyInteractive,
		CornerRadius:           max(o.CornerRadius, 0),
		Opacity:                opacity,
		Modal:                  o.Modal,
		Panel:                  o.Panel,
		ConsumeActivationClick: o.ConsumeActivationClick,
	}
	if o.Panel {
		p.Minimizable, p.Maximizable, p.Fullscreenable = false, false, false
		if p.Level == driver.LevelNormal {
			p.Level = driver.LevelFloating
		}
		p.SkipTaskbar = true
	}
	if p.Title == "" {
		p.Title = App.Name()
	}
	if o.TrafficLightPosition != nil {
		p.TrafficLightPosition = &driver.Point{X: o.TrafficLightPosition.X, Y: o.TrafficLightPosition.Y}
	}
	if o.Parent != nil && o.Parent.native != nil {
		p.Parent = o.Parent.native
		if o.Parent.flyout != nil && p.Center {
			p.Center = false
			p.X, p.Y = overFlyout(o.Parent.native.Bounds(), driver.Size{Width: p.Width, Height: p.Height})
		}
	}
	return p
}

// overFlyout returns where a window of size goes over a flyout at
// bounds: centered on it, and moved into the work area of its display,
// which a dialog wider than a flyout at the edge of the screen, as a
// tray's, would cross.
func overFlyout(bounds driver.Rect, size driver.Size) (x, y int) {
	r := driver.Rect{X: bounds.X + (bounds.Width-size.Width)/2, Y: bounds.Y + (bounds.Height-size.Height)/2, Width: size.Width, Height: size.Height}
	if wa := driver.WorkAreaFor(bounds, Screen.rawSnapshot()); wa.Width > 0 && wa.Height > 0 {
		r.X = max(min(r.X, wa.X+wa.Width-r.Width), wa.X)
		r.Y = max(min(r.Y, wa.Y+wa.Height-r.Height), wa.Y)
	}
	return r.X, r.Y
}

// Windows returns all open windows in creation order.
func Windows() []*Window {
	windows.Lock()
	defer windows.Unlock()
	return append([]*Window(nil), windows.list...)
}

func hasWindows() bool {
	windows.Lock()
	n := len(windows.list)
	windows.Unlock()
	return n > 0
}

// FocusedWindow returns the focused window of this application, or nil.
func FocusedWindow() *Window {
	windows.Lock()
	defer windows.Unlock()
	return windows.focused
}

// WindowByID returns the window with the given id, or nil.
func WindowByID(id int) *Window {
	windows.Lock()
	defer windows.Unlock()
	for _, w := range windows.list {
		if w.id == id {
			return w
		}
	}
	return nil
}

// ID returns the unique id of the window. The page sees it as
// window.etch.windowId.
func (w *Window) ID() int { return w.id }

// IsDestroyed reports whether the window has been closed.
func (w *Window) IsDestroyed() bool { return w.destroyed.Load() }

// Parent returns the parent window, or nil.
func (w *Window) Parent() *Window { return w.parent }

// do runs fn with the native window on the main thread, unless the window
// has been destroyed.
func (w *Window) do(fn func(n driver.Window)) {
	if isMainThread() {
		w.doNow(fn)
		return
	}
	onMain(func() { w.doNow(fn) })
}

func (w *Window) doNow(fn func(n driver.Window)) {
	w.settleShow()
	if w.native != nil {
		fn(w.native)
	}
}

// get is do for functions returning a value.
func get[T any](w *Window, fn func(n driver.Window) T) T {
	if isMainThread() {
		return getNow(w, fn)
	}
	return onMainValue(func() T { return getNow(w, fn) })
}

func getNow[T any](w *Window, fn func(n driver.Window) T) T {
	w.settleShow()
	if w.native == nil {
		var zero T
		return zero
	}
	return fn(w.native)
}

// settleShow shows the window that NewWindow left to show on the main
// loop's next turn, unless Show, ShowInactive or Hide came first: the
// methods acting on the native window show it first, so that they find it
// shown, as NewWindow returned it. Not from the first frame, drawn while
// the window is hidden, whose view may call them (Title): the system may
// draw a frame as the window shows, which would run within that one. Main
// thread only.
func (w *Window) settleShow() {
	if w.showLater && !w.framing {
		w.show()
	}
}

// Close closes the window as if the user clicked its close button, so
// OnClose listeners can cancel it.
func (w *Window) Close() { onMain(func() { w.close() }) }

// close runs on the main thread and reports whether the window was closed.
func (w *Window) close() bool {
	if w.native == nil {
		return true
	}
	if w.closing {
		return false
	}
	w.closing = true
	defer func() { w.closing = false }()
	e := &CloseEvent{Window: w}
	fire1(&w.onClose, e)
	if w.native == nil {
		return true
	}
	if e.prevented {
		return false
	}
	w.destroy()
	return true
}

// Destroy closes the window without emitting OnClose.
func (w *Window) Destroy() { onMain(w.destroy) }

// SetVibrancyInteractive enables or disables interactive Liquid Glass feedback
// on macOS 26+ (NSGlassEffectView effectIsInteractive). Other materials and
// platforms ignore it. See WindowOptions.VibrancyInteractive.
func (w *Window) SetVibrancyInteractive(v bool) {
	w.do(func(n driver.Window) {
		if gw, ok := n.(driver.GlassWindow); ok {
			gw.SetVibrancyInteractive(v)
		}
	})
}

func (w *Window) destroy() {
	if w.closed {
		return
	}
	if n := w.native; n != nil {
		w.closeState()
		w.destroyEmbeddedViews()
		w.detachContent()
		n.Close()
		// Backends report Closed synchronously, but be defensive.
		(&windowHandler{w}).Closed()
	}
}

// Show shows and focuses the window.
func (w *Window) Show() { onMain(w.show) }

func (w *Window) show() {
	w.visTouched = true
	w.showLater = false
	if w.native == nil {
		return
	}
	visible := w.native.IsVisible()
	if w.fitShow(visible); w.native == nil {
		return // the frame it laid out closed it
	}
	if appBackgroundMode() && !backend().App().IsActive() {
		w.native.ShowInactive()
	} else {
		w.native.Show()
	}
	w.shown = true
	w.visible.Store(true)
	if !visible {
		fire(&w.onShow)
	}
	w.maybeEngageBackgroundVirtualFocus()
}

// showQuiet shows the window without OS activation or marking it explicitly
// unfocused, for simulated ctl focus when the target window was hidden.
// Main thread only.
func (w *Window) showQuiet() {
	w.visTouched = true
	w.showLater = false
	if w.native == nil {
		return
	}
	visible := w.native.IsVisible()
	if w.fitShow(visible); w.native == nil {
		return // the frame it laid out closed it
	}
	w.native.ShowInactive()
	w.shown = true
	w.visible.Store(true)
	if !visible {
		fire(&w.onShow)
	}
}

// ShowInactive shows the window without focusing it.
func (w *Window) ShowInactive() { onMain(w.showInactive) }

func (w *Window) showInactive() {
	w.visTouched = true
	w.showLater = false
	if w.native == nil {
		return
	}
	visible := w.native.IsVisible()
	if w.fitShow(visible); w.native == nil {
		return // the frame it laid out closed it
	}
	w.native.ShowInactive()
	w.shown = true
	w.visible.Store(true)
	if !w.focusKnown {
		w.focusKnown = true
		scheduleActive()
	}
	if !visible {
		fire(&w.onShow)
	}
}

// fitShow sizes a hidden flyout of native UI that takes its content's
// size to that content before it shows (fitContent.show). Main thread
// only.
func (w *Window) fitShow(visible bool) {
	if f := w.fit; f != nil && f.show != nil && !visible {
		f.show(w)
	}
}

// Hide hides the window. Called right after NewWindow, it keeps a window
// of native UI from showing at all.
func (w *Window) Hide() {
	onMain(func() {
		w.visTouched = true
		w.showLater = false
		if w.native == nil || !w.native.IsVisible() {
			return
		}
		w.visible.Store(false)
		w.native.Hide()
		releaseVirtualFocusForHiddenWindow(w)
		fire(&w.onHide)
	})
}

// contentCorners returns the radius, in DIPs, that a transparent frameless
// window rounds its own corners to on Windows 10 (Windows 11 rounds natively).
func (w *Window) contentCorners() float64 {
	if runtime.GOOS != "windows" || !w.transparent || !w.frameless || w.cornerRadius <= 0 {
		return 0
	}
	nw := w.native
	if nw == nil || nw.CornerRadius() != 0 || nw.IsMaximized() || nw.IsFullScreen() {
		return 0
	}
	return float64(w.cornerRadius)
}
