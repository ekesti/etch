package etch

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"

	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
)

// IsPanel reports whether the window was created with
// WindowOptions.Panel.
func (w *Window) IsPanel() bool { return w.panel }

// IsVisible reports whether the window is shown: Show or ShowInactive
// (or WindowOptions) showed it and Hide did not hide it since. A
// minimized window is still shown, on every platform, as is one on
// another desktop or covered by other windows. To ask whether it is
// minimized, use IsMinimized.
func (w *Window) IsVisible() bool { return get(w, driver.Window.IsVisible) }

// Focus focuses the window.
func (w *Window) Focus() {
	w.do(func(n driver.Window) {
		if appBackgroundMode() && !backend().App().IsActive() {
			if !n.IsVisible() {
				w.showQuiet()
			}
			setVirtualFocus(w)
			return
		}
		n.Focus()
	})
}

// Blur removes focus from the window.
func (w *Window) Blur() {
	w.do(func(n driver.Window) {
		if isVirtuallyFocused(w) {
			clearVirtualFocus()
			return
		}
		n.Blur()
	})
}

// IsFocused reports whether the window has keyboard focus.
func (w *Window) IsFocused() bool {
	if vf := ctlVirtualFocus.Load(); vf != nil {
		return vf == w && !w.destroyed.Load()
	}
	return get(w, driver.Window.IsFocused)
}

// CornerRadius returns the radius, in DIPs, that the window's corners are
// rounded to on screen, for content inset from its edges to round its own
// corners concentric with them: a card inset by d takes CornerRadius less
// d. On macOS it is the window's WindowOptions.CornerRadius, or the one
// the system draws the window with, which depends on the system
// and the title bar (on macOS 26, 26 with TitleBarHiddenInset's toolbar
// and 16 without one); on Windows 11, the 8 of its rounded windows. It is 0
// where the corners are square (full screen, a maximized window on Windows,
// Linux) or the system does not tell it: a transparent frameless window on
// Windows 10 rounds its content's corners itself, at its
// WindowOptions.CornerRadius, as the system keeps them square.
func (w *Window) CornerRadius() float64 { return get(w, driver.Window.CornerRadius) }

// Minimize minimizes the window.
func (w *Window) Minimize() { w.do(driver.Window.Minimize) }

// IsMinimized reports whether the window is minimized.
func (w *Window) IsMinimized() bool { return get(w, driver.Window.IsMinimized) }

// Maximize maximizes the window.
func (w *Window) Maximize() { w.do(driver.Window.Maximize) }

// Unmaximize restores a maximized window.
func (w *Window) Unmaximize() { w.do(driver.Window.Unmaximize) }

// ToggleMaximize maximizes the window or restores it if it is maximized.
func (w *Window) ToggleMaximize() {
	w.do(func(n driver.Window) {
		if n.IsMaximized() {
			n.Unmaximize()
		} else {
			n.Maximize()
		}
	})
}

// IsMaximized reports whether the window is maximized.
func (w *Window) IsMaximized() bool { return get(w, driver.Window.IsMaximized) }

// Restore restores a minimized window.
func (w *Window) Restore() { w.do(driver.Window.Restore) }

// SetFullScreen enters or leaves full screen.
func (w *Window) SetFullScreen(v bool) {
	w.do(func(n driver.Window) { n.SetFullScreen(v) })
}

// ToggleFullScreen enters full screen or leaves it.
func (w *Window) ToggleFullScreen() {
	w.do(func(n driver.Window) { n.SetFullScreen(!n.IsFullScreen()) })
}

// IsFullScreen reports whether the window is in full screen.
func (w *Window) IsFullScreen() bool { return get(w, driver.Window.IsFullScreen) }

// Center moves the window to the center of its screen.
func (w *Window) Center() { w.do(driver.Window.Center) }

// SetTitle sets the native window title.
func (w *Window) SetTitle(title string) {
	w.do(func(n driver.Window) {
		w.stateMu.Lock()
		w.title = title
		w.stateMu.Unlock()
		w.applyTitle(n)
	})
}

// Title returns the window title, without the mark of an edited document
// (see SetDocumentEdited).
func (w *Window) Title() string {
	w.stateMu.RLock()
	defer w.stateMu.RUnlock()
	if w.destroyed.Load() {
		return ""
	}
	return w.title
}

// SetRepresentedFile tells which file the window shows, "" for none. On
// macOS the title bar shows its icon, which the user can drag, and
// Command-clicking the title lists the folders it is in. Other platforms
// show nothing.
func (w *Window) SetRepresentedFile(path string) {
	if path != "" {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	w.do(func(n driver.Window) {
		w.stateMu.Lock()
		w.representedFile = path
		w.stateMu.Unlock()
		n.SetRepresentedFile(path)
	})
}

// RepresentedFile returns the path SetRepresentedFile set.
func (w *Window) RepresentedFile() string {
	w.stateMu.RLock()
	defer w.stateMu.RUnlock()
	if w.destroyed.Load() {
		return ""
	}
	return w.representedFile
}

// SetDocumentEdited tells whether the window's document has unsaved
// changes: a dot in the close button on macOS, and a "*" before the title
// on Linux and Windows, as Notepad and gedit show it.
func (w *Window) SetDocumentEdited(edited bool) {
	w.do(func(n driver.Window) {
		w.stateMu.Lock()
		changed := w.documentEdited != edited
		w.documentEdited = edited
		w.stateMu.Unlock()
		if !changed {
			return
		}
		n.SetDocumentEdited(edited)
		w.applyTitle(n)
	})
}

// IsDocumentEdited reports what SetDocumentEdited set.
func (w *Window) IsDocumentEdited() bool {
	w.stateMu.RLock()
	defer w.stateMu.RUnlock()
	if w.destroyed.Load() {
		return false
	}
	return w.documentEdited
}

// applyTitle gives the native window its title, marked when the document
// is edited where the title bar has no other mark. Main thread only.
func (w *Window) applyTitle(n driver.Window) {
	title := w.title
	if w.documentEdited && runtime.GOOS != "darwin" {
		title = "*" + title
	}
	n.SetTitle(title)
}

// SetBounds moves and resizes the window.
func (w *Window) SetBounds(r Rectangle) {
	w.do(func(n driver.Window) { n.SetBounds(driver.Rect(r)) })
}

// Bounds returns the position and size of the window.
func (w *Window) Bounds() Rectangle {
	return get(w, func(n driver.Window) Rectangle { return Rectangle(n.Bounds()) })
}

// SetContentBounds moves and resizes the window so the content area has the
// given bounds.
func (w *Window) SetContentBounds(r Rectangle) {
	w.do(func(n driver.Window) { n.SetContentBounds(driver.Rect(r)) })
}

// ContentBounds returns the bounds of the content area.
func (w *Window) ContentBounds() Rectangle {
	return get(w, func(n driver.Window) Rectangle { return Rectangle(n.ContentBounds()) })
}

// SetSize resizes the window.
func (w *Window) SetSize(width, height int) {
	w.do(func(n driver.Window) {
		if w.setFlyoutSize(width, height) {
			return
		}
		b := n.Bounds()
		b.Width, b.Height = width, height
		n.SetBounds(b)
	})
}

// Size returns the size of the window.
func (w *Window) Size() (width, height int) {
	b := w.Bounds()
	return b.Width, b.Height
}

// SetContentSize resizes the window so the content area has the given size,
// in the window's DIPs.
func (w *Window) SetContentSize(width, height int) {
	w.do(func(n driver.Window) {
		if w.setFlyoutSize(width, height) {
			return
		}
		b := n.ContentBounds()
		b.Width, b.Height = width, height
		n.SetContentBounds(b)
	})
}

// ContentSize returns the size of the content area, in the window's DIPs.
func (w *Window) ContentSize() (width, height int) {
	b := w.ContentBounds()
	return b.Width, b.Height
}

// SetPosition moves the window's top-left corner.
func (w *Window) SetPosition(x, y int) {
	w.do(func(n driver.Window) {
		b := n.Bounds()
		b.X, b.Y = x, y
		n.SetBounds(b)
	})
}

// Position returns the window's top-left corner.
func (w *Window) Position() (x, y int) {
	b := w.Bounds()
	return b.X, b.Y
}

// SetMinimumSize limits how small the window can be resized; 0 means no
// limit.
func (w *Window) SetMinimumSize(width, height int) {
	w.do(func(n driver.Window) { n.SetMinimumSize(driver.Size{Width: width, Height: height}) })
}

// SetMaximumSize limits how large the window can be resized; 0 means no
// limit.
func (w *Window) SetMaximumSize(width, height int) {
	w.do(func(n driver.Window) { n.SetMaximumSize(driver.Size{Width: width, Height: height}) })
}

// SetResizable sets whether the user can resize the window.
func (w *Window) SetResizable(v bool) { w.do(func(n driver.Window) { n.SetResizable(v) }) }

// IsResizable reports whether the user can resize the window.
func (w *Window) IsResizable() bool { return get(w, driver.Window.IsResizable) }

// SetMovable sets whether the user can move the window.
func (w *Window) SetMovable(v bool) { w.do(func(n driver.Window) { n.SetMovable(v) }) }

// IsMovable reports whether the user can move the window.
func (w *Window) IsMovable() bool { return get(w, driver.Window.IsMovable) }

// SetMinimizable sets whether the window can be minimized.
func (w *Window) SetMinimizable(v bool) { w.do(func(n driver.Window) { n.SetMinimizable(v) }) }

// IsMinimizable reports whether the window can be minimized.
func (w *Window) IsMinimizable() bool { return get(w, driver.Window.IsMinimizable) }

// SetMaximizable sets whether the window can be maximized.
func (w *Window) SetMaximizable(v bool) { w.do(func(n driver.Window) { n.SetMaximizable(v) }) }

// IsMaximizable reports whether the window can be maximized.
func (w *Window) IsMaximizable() bool { return get(w, driver.Window.IsMaximizable) }

// SetClosable sets whether the user can close the window.
func (w *Window) SetClosable(v bool) { w.do(func(n driver.Window) { n.SetClosable(v) }) }

// IsClosable reports whether the user can close the window.
func (w *Window) IsClosable() bool { return get(w, driver.Window.IsClosable) }

// SetLevel changes the window's stacking tier.
func (w *Window) SetLevel(level WindowLevel) {
	w.do(func(n driver.Window) { n.SetLevel(driver.WindowLevel(level)) })
}

// Level returns the window's stacking tier.
func (w *Window) Level() WindowLevel { return WindowLevel(get(w, driver.Window.Level)) }

// SetBackgroundColor sets the color shown behind the window content, in the
// syntax of WindowOptions.BackgroundColor.
func (w *Window) SetBackgroundColor(color string) error {
	bg, err := driver.ParseBackground(color)
	if err != nil {
		return err
	}
	w.do(func(n driver.Window) {
		w.background = &bg
		n.SetBackgroundColor(*w.backgroundColor())
	})
	return nil
}

// SetOpacity sets the window opacity between 0 and 1.
func (w *Window) SetOpacity(v float64) {
	w.do(func(n driver.Window) { n.SetOpacity(min(max(v, 0), 1)) })
}

// Opacity returns the window opacity.
func (w *Window) Opacity() float64 { return get(w, driver.Window.Opacity) }

// SetHasShadow sets whether the window has a shadow. On Linux a window
// keeps the shadow it was created with (DisableShadow).
func (w *Window) SetHasShadow(v bool) { w.do(func(n driver.Window) { n.SetHasShadow(v) }) }

// HasShadow reports whether the window has a shadow.
func (w *Window) HasShadow() bool { return get(w, driver.Window.HasShadow) }

// SetIgnoreMouseEvents makes the window transparent to mouse events. It
// wins over SetInputRegion.
func (w *Window) SetIgnoreMouseEvents(v bool) {
	w.do(func(n driver.Window) { n.SetIgnoreMouseEvents(v) })
}

// IgnoresMouseEvents reports whether the window lets the mouse through, as
// SetIgnoreMouseEvents or WindowOptions.IgnoreMouseEvents made it. A
// window with an input region (SetInputRegion) takes the mouse on a part
// of it, and does not ignore it.
func (w *Window) IgnoresMouseEvents() bool { return get(w, driver.Window.IgnoresMouseEvents) }

// SetInputRegion limits the part of the window that takes the mouse to
// rects, in DIPs from the top-left corner of its content: presses, moves
// and the wheel elsewhere go through to what is behind the window, as
// with SetIgnoreMouseEvents, another app's window or the desktop.
//
// nil gives the window all of it back, as it starts; an empty slice none
// of it. Rectangles without area are dropped. Set the region again as
// what takes clicks moves or changes size.
//
// On Linux, the window's input shape is the region (X11's SHAPE
// extension, Wayland's input region). macOS and Windows shape no window's
// input: the window takes the mouse or lets all of it through, switched
// as the pointer comes into the region or leaves it, which macOS tells as
// it moves and Windows is asked at each tick of its clock (15.6 ms) while
// the window shows. A button held keeps it as it is, so that a drag that
// started on an element ends there; the release settles it.
func (w *Window) SetInputRegion(rects []Rectangle) {
	var region []driver.Rect
	if rects != nil {
		region = make([]driver.Rect, 0, len(rects))
		for _, r := range rects {
			if r.Width > 0 && r.Height > 0 {
				region = append(region, driver.Rect(r))
			}
		}
	}
	w.do(func(n driver.Window) {
		if n, ok := n.(driver.InputRegionWindow); ok {
			n.SetInputRegion(region)
		}
	})
}

func setWindowActiveAppearance(win any, v bool) {
	w, ok := win.(*Window)
	if !ok || w == nil {
		return
	}
	w.setActiveAppearance(v)
}

func (w *Window) setActiveAppearance(v bool) {
	w.do(func(n driver.Window) {
		n.SetActiveAppearance(v)
		w.keepActive = v
		scheduleActive()
	})
}

// WindowButtonsTheme selects the light or dark style for system window control
// buttons on windows with a hidden title bar (Windows, Linux).
type WindowButtonsTheme string

// Window button themes.
const (
	ButtonsThemeSystem WindowButtonsTheme = "system"
	ButtonsThemeLight  WindowButtonsTheme = "light"
	ButtonsThemeDark   WindowButtonsTheme = "dark"
)

// SetWindowButtonsTheme draws the window controls of a window with a
// hidden title bar (TitleBarStyle) for a light or a dark background,
// whatever the app's appearance: ButtonsThemeDark draws light glyphs,
// ButtonsThemeLight dark ones, and ButtonsThemeSystem follows the app's
// appearance again (sys/theme.SetSource). Windows and Linux only; macOS
// traffic lights follow the app's appearance.
func (w *Window) SetWindowButtonsTheme(theme WindowButtonsTheme) {
	if theme == "" {
		theme = ButtonsThemeSystem
	}
	w.do(func(n driver.Window) { n.SetWindowButtonsTheme(string(theme)) })
}

// SetContentProtection keeps the window content out of screenshots and
// screen recordings.
func (w *Window) SetContentProtection(v bool) {
	w.do(func(n driver.Window) { n.SetContentProtection(v) })
}

// SetVibrancy sets the material behind the window content; VibrancyNone removes it.
// On Windows, it changes the material of a window created with one, and shows
// none in other windows. See WindowOptions.Vibrancy.
func (w *Window) SetVibrancy(v Vibrancy) {
	w.do(func(n driver.Window) {
		n.SetVibrancy(string(v))
		if c := w.conn.Load(); c != nil {
			c.Env.ShowsMaterial = c.Host != nil && c.Host.ShowsMaterial()
			if c.EnvChanged != nil {
				c.EnvChanged(c.Env, content.EnvVibrancy)
				return
			}
		}
		w.Invalidate()
	})
}

// SetVibrancyTint tints the window's material, in the syntax of
// BackgroundColor, or "" to remove the tint. Only macOS 26's Liquid Glass
// takes one; other materials and platforms ignore it. See
// WindowOptions.VibrancyTint.
func (w *Window) SetVibrancyTint(color string) error {
	tint, err := backgroundOption(color)
	if err != nil {
		return err
	}
	w.do(func(n driver.Window) {
		w.vibrancyTint = tint
		n.SetVibrancyTint(w.vibrancyTintColor())
	})
	return nil
}

// ProgressState is the state of a progress bar; see ProgressBar.
type ProgressState string

// Progress states.
const (
	ProgressNone          ProgressState = ""
	ProgressNormal        ProgressState = "normal"
	ProgressIndeterminate ProgressState = "indeterminate"
	// ProgressPaused and ProgressError color the bar yellow and red on
	// Windows, and show it like ProgressNormal elsewhere.
	ProgressPaused ProgressState = "paused"
	ProgressError  ProgressState = "error"
)

// ProgressBar is the progress of a task, shown on the window's taskbar
// button (Windows), on the application's Dock icon (macOS) or on its
// launcher entry (Linux docks that implement the Unity launcher API, such
// as KDE Plasma's and Ubuntu's). The zero value shows no progress.
type ProgressBar struct {
	// State defaults to ProgressNormal when Value is above 0, else to
	// ProgressNone.
	State ProgressState
	// Value is the fraction done, between 0 and 1.
	Value float64
}

// SetProgressBar shows the progress of a task:
//
//	win.SetProgressBar(etch.ProgressBar{Value: done / total})
//	win.SetProgressBar(etch.ProgressBar{}) // done: remove it
//
// On macOS and Linux the progress belongs to the application: the window
// that set it last wins.
func (w *Window) SetProgressBar(p ProgressBar) {
	state, value := p.State, min(max(p.Value, 0), 1)
	if state == ProgressNone && p.Value > 0 {
		state = ProgressNormal
	}
	w.do(func(n driver.Window) { n.SetProgressBar(string(state), value) })
}

// FlashFrame draws the user's attention to the window, or stops doing so:
// its taskbar button flashes until it is focused (Windows), it is marked
// urgent (Linux), or the Dock icon bounces (macOS, while the app is not
// active).
func (w *Window) FlashFrame(flash bool) {
	w.do(func(n driver.Window) { n.FlashFrame(flash) })
}

// SetSkipTaskbar hides the window from the taskbar, or shows it there again
// (Linux, Windows). See WindowOptions.SkipTaskbar.
func (w *Window) SetSkipTaskbar(v bool) {
	w.do(func(n driver.Window) { n.SetSkipTaskbar(v) })
}

// SetVisibleOnAllWorkspaces shows the window on every workspace (macOS
// Spaces, Linux virtual desktops), or on the current one only. On macOS it
// also shows over other apps in full screen, even with DisableFullScreen,
// if the app is an accessory (ActivationPolicyAccessory, Dock.Hide): macOS
// shows no windows of regular apps there.
func (w *Window) SetVisibleOnAllWorkspaces(v bool) {
	w.do(func(n driver.Window) { n.SetVisibleOnAllWorkspaces(v) })
}

// SetIcon sets the icon of the window, shown in its title bar and taskbar
// button on Windows, from a PNG image; nil restores the application icon.
//
// On Linux/Wayland, SetIcon returns ErrUnsupported because Wayland compositors
// derive window icons from the application's .desktop file app ID rather than
// per-window pixel buffers (X11 compositors, when applicable, support window
// icons). macOS windows show no icon of their own and SetIcon is a no-op
// returning nil.
func (w *Window) SetIcon(png []byte) error {
	if w == nil || w.IsDestroyed() {
		return ErrWindowClosed
	}
	err := ErrLoopStopped
	onMain(func() {
		w.settleShow()
		if w.native == nil {
			err = ErrWindowClosed
			return
		}
		err = w.native.SetIcon(png)
	})
	return err
}

func setWindowThumbBar(win any, buttons []driver.ThumbButton, onClick func(int)) error {
	w, ok := win.(*Window)
	if !ok || w == nil || w.IsDestroyed() {
		return ErrWindowClosed
	}
	err := ErrLoopStopped
	onMain(func() {
		w.settleShow()
		if w.native == nil {
			err = ErrWindowClosed
			return
		}
		tb, ok := w.native.(driver.ThumbBarWindow)
		if !ok {
			err = driver.ErrUnsupported
			return
		}
		if err = tb.SetThumbBar(buttons); err == nil {
			w.thumbButtons = buttons
			w.thumbClick = onClick
		}
	})
	return err
}

func windowThumbButtons(win any) []driver.ThumbButton {
	w, ok := win.(*Window)
	if !ok || w == nil {
		return nil
	}
	return onMainValue(func() []driver.ThumbButton { return slices.Clone(w.thumbButtons) })
}

// SetAutoHideMenuBar keeps the menu bar of this window out of sight until
// the user presses Alt or F10, or shows it for good again (Linux,
// Windows). See WindowOptions.AutoHideMenuBar.
func (w *Window) SetAutoHideMenuBar(v bool) {
	w.do(func(n driver.Window) { n.SetAutoHideMenu(v) })
}

// NativeHandle returns the native window handle: NSWindow* on macOS,
// the Wayland wl_surface* / surface ID on Linux, and HWND on Windows.
func (w *Window) NativeHandle() uintptr { return get(w, driver.Window.Handle) }

// FrameStats returns a read-only snapshot of the most recently rendered
// frame's GPU telemetry for the window's Content, or the zero value if the
// window has no Content, has not rendered yet, or has been destroyed.
// Safe to call from any goroutine with zero allocations.
func (w *Window) FrameStats() gpu.FrameStats {
	if w == nil || w.destroyed.Load() {
		return gpu.FrameStats{}
	}
	if c := w.conn.Load(); c != nil && c.FrameStats != nil {
		return c.FrameStats()
	}
	return gpu.FrameStats{}
}

// Capture returns a PNG screenshot of the window's rendered UI content.
func (w *Window) Capture() ([]byte, error) {
	if w.IsDestroyed() {
		return nil, ErrWindowClosed
	}
	if !w.content {
		return nil, errNoContent
	}
	return w.captureContent()
}

var (
	errDestroyed = ErrWindowClosed
	errNoContent = errors.New("etch: the window has no Content")
)
