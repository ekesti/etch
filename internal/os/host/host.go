// Package host bridges root package etch with sys/* and native/* without import cycles.
package host

import (
	"errors"
	"image"
	"sync"
	"time"

	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
)

// WindowHandle pairs an *etch.Window (as any) with its native driver.Window.
type WindowHandle struct {
	Win    any
	Native driver.Window
}

// ErrLoopStopped reports that the main event loop has stopped.
var ErrLoopStopped = errors.New("etch: the event loop has stopped")

// MenuEntry describes a dynamic submenu entry (such as Open Recent items)
// built for core menus by an extension package.
type MenuEntry struct {
	Label    string
	ToolTip  string
	Disabled bool
	Click    func()
}

// Path constants matching etch.Path* values.
const (
	PathUserData = "userData"
)

var (
	// Core callbacks registered by package etch at init time.
	Backend                   func() driver.Backend
	IsMainThread              func() bool
	OnMain                    func(func())
	PostMain                  func(func()) bool
	NeedsApp                  func(call string)
	WaitReady                 func()
	WhenReady                 func(func())
	IsReady                   func() bool
	Stopped                   func() bool
	Done                      func() <-chan struct{}
	Initialized               func() bool
	OnQuit                    func(func()) func()
	AppName                   func() string
	AppVersion                func() string
	AppIdentifier             func() string
	IsDev                     func() bool
	AppPath                   func(name string) (string, error)
	PackageInfo               func() (driver.PackageInfo, bool)
	SetPackageMeta            func(name, version, id, schemes, exts string)
	MenuSnapshot              func(menu any) *driver.Menu
	ClearRecentLabel          func() string
	FireOpenFile              func(string)
	FireNotificationClick     func(string)
	DeliverArgs               func(args []string, wd string)
	URLArgs                   func(args []string) []string
	HandleScheme              func(scheme string) bool
	RefreshMenus              func()
	MakeTrayAnchor            func(native func() (driver.Tray, bool)) any
	MakeContent               func(attach func(*content.Conn)) any
	SetWindowThumbBar         func(win any, buttons []driver.ThumbButton, onClick func(int)) error
	WindowThumbButtons        func(win any) []driver.ThumbButton
	SetWindowActiveAppearance func(win any, active bool)
	PopupMenuForSurface       func(surf any, menu any, x, y float64, dispatch func(func())) bool
	ResolveEmbeddedView       func(handle any, conn *content.Conn) driver.EmbeddedView
	EmbeddedViewHandles       func(handle any) (driver.EmbeddedViewHandles, bool)
	SetEmbeddedViewDelegate   func(handle any, d driver.ViewInputDelegate) (driver.ViewInputHost, error)
	EmbeddedViewSnapshotter   func(view input.EmbeddedView) input.NativeViewSnapshotter
	RasterizeSVG              func(doc *svg.Doc, px int, scale float32, opts svg.DrawOptions) *image.NRGBA

	// Testing hooks registered by package etch.
	SetTestBackend func(driver.Backend)
	SetStopGrace   func(time.Duration)
	FireQuitHook   func()
	DrainMainLoop  func()

	// Window & app helpers registered by package etch at init time.
	WindowNative         func(win any) driver.Window
	CloseWindow          func(win any)
	ContentCommand       func(win any, cmd string)
	Windows              func() []WindowHandle
	UpdateBackgrounds    func()
	ContentThemeChanged  func()
	ContentLocaleChanged func()
	ActivationPolicy     func() string
	SetActivationPolicy  func(policy string)

	// Extension hooks registered by sys/* and native/*.
	PowerEvent            func(event string)
	NetworkChanged        func(driver.NetworkStatus)
	HotkeyPressed         func(id int)
	HotkeyBound           func(id int, keys string)
	NotificationClicked   func(id string)
	HandlesScheme         func(scheme string) bool
	RecentMenuEntries     func() []MenuEntry
	TrayMenus             func() []any
	RefreshTrayMenus      func()
	ThemeInvalidate       func()
	ThemeApply            func()
	ThemeChanged          func()
	ThemeReadDark         func() bool
	ThemeCachePreferences func(driver.Preferences)
	ClipboardFlush        func() error
	ClipboardStop         func()
	LocaleStart           func()
	LocaleChanged         func()
	LocaleCurrent         func() string
	LocaleRegion          func() input.Region
	LocaleRTL             func() bool
	LocaleLanguages       func() []string
	LocaleChosen          func() string
	LocalePreferred       func() []string
	LocaleSetDevOverride  func(string) error
	LocaleDevOverride     func() string
	I18nStats             func() any
	AppMenuInit           func()
	AppMenuSnapshot       func() *driver.Menu
	MenuItemClicked       func(id int, win any)
	SnapshotPopupMenu     func(m *driver.Menu, chosen func(int)) *driver.Menu
	PreparePopupMenu      func(menu any, win any, dispatch func(func())) (*driver.Menu, func(int))
	ClickPopupItem        func(id int) bool
	DockMenuSnapshot      func() *driver.Menu
	UpdaterRelaunch       func(args []string) bool
	UpdaterQuit           func()
	UpdaterReady          func()
)

// IsURLScheme reports whether s satisfies RFC 3986 URL scheme syntax.
func IsURLScheme(s string) bool {
	for i, c := range []byte(s) {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !letter && (i == 0 || (c < '0' || c > '9') && c != '+' && c != '-' && c != '.') {
			return false
		}
	}
	return s != ""
}

// OnMainValue runs fn on the main thread and returns its result.
func OnMainValue[T any](fn func() T) T {
	if IsMainThread == nil || OnMain == nil {
		var zero T
		return zero
	}
	if IsMainThread() {
		return fn()
	}
	var v T
	OnMain(func() { v = fn() })
	return v
}

func backendStopping(b driver.Backend) bool {
	if b == nil {
		return false
	}
	sb, ok := b.(driver.StoppingBackend)
	return ok && sb.Stopping()
}

// Await blocks until a value arrives on ch while pumping native events on the main thread.
func Await[T any](ch <-chan T) T {
	v, _ := AwaitOK(ch)
	return v
}

// AwaitOK blocks until a value arrives on ch while pumping native events on the
// main thread. It returns (zero, false) if the event loop stops before ch delivers.
func AwaitOK[T any](ch <-chan T) (T, bool) {
	var b driver.Backend
	if Backend != nil {
		b = Backend()
	}
	var doneCh <-chan struct{}
	if Done != nil {
		doneCh = Done()
	}
	if IsMainThread == nil || !IsMainThread() {
		select {
		case v := <-ch:
			return v, true
		default:
		}
		if (Stopped != nil && Stopped()) || backendStopping(b) {
			select {
			case v := <-ch:
				return v, true
			default:
				var zero T
				return zero, false
			}
		}
		if doneCh == nil {
			return <-ch, true
		}
		select {
		case v := <-ch:
			return v, true
		case <-doneCh:
			select {
			case v := <-ch:
				return v, true
			default:
				var zero T
				return zero, false
			}
		}
	}
	for {
		select {
		case v := <-ch:
			return v, true
		default:
		}
		stopped := (Stopped != nil && Stopped()) || backendStopping(b)
		if !stopped && doneCh != nil {
			select {
			case <-doneCh:
				stopped = true
			default:
			}
		}
		if stopped {
			select {
			case v := <-ch:
				return v, true
			default:
				var zero T
				return zero, false
			}
		}
		if b == nil {
			if doneCh == nil {
				return <-ch, true
			}
			select {
			case v := <-ch:
				return v, true
			case <-doneCh:
				select {
				case v := <-ch:
					return v, true
				default:
					var zero T
					return zero, false
				}
			}
		}
		b.Step()
	}
}

// Deliver sends v on ch and wakes the main thread in case Await is waiting.
func Deliver[T any](ch chan<- T, v T) {
	ch <- v
	if Backend != nil {
		if b := Backend(); b != nil {
			b.Wake()
		}
	}
}

// Listeners is a goroutine-safe event listener list with cached non-once snapshots.
type Listeners[F any] struct {
	mu   sync.Mutex
	next uint64
	list []listener[F]
	fns  []F
	once int
}

type listener[F any] struct {
	id   uint64
	fn   F
	once bool
}

// Add registers fn and returns a function that removes it.
func (l *Listeners[F]) Add(fn F, once bool) func() {
	l.mu.Lock()
	l.next++
	id := l.next
	l.list = append(l.list, listener[F]{id: id, fn: fn, once: once})
	if once {
		l.once++
	}
	l.fns = nil
	l.mu.Unlock()
	return func() { l.Remove(id) }
}

// Remove deletes the listener with id.
func (l *Listeners[F]) Remove(id uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range l.list {
		if e.id == id {
			if e.once {
				l.once--
			}
			l.list = append(l.list[:i:i], l.list[i+1:]...)
			l.fns = nil
			return
		}
	}
}

// Snapshot returns the active listeners, removing any once-listeners.
func (l *Listeners[F]) Snapshot() []F {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.list) == 0 {
		return nil
	}
	if l.once == 0 {
		if l.fns == nil {
			fns := make([]F, len(l.list))
			for i, e := range l.list {
				fns[i] = e.fn
			}
			l.fns = fns
		}
		return l.fns
	}
	fns := make([]F, len(l.list))
	n := 0
	for i, e := range l.list {
		fns[i] = e.fn
		if !e.once {
			l.list[n] = e
			n++
		}
	}
	clear(l.list[n:])
	l.list = l.list[:n]
	l.once = 0
	l.fns = nil
	return fns
}

// Len reports how many listeners are currently registered.
func (l *Listeners[F]) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.list)
}

// Clear removes all listeners.
func (l *Listeners[F]) Clear() {
	l.mu.Lock()
	l.list = nil
	l.fns = nil
	l.once = 0
	l.mu.Unlock()
}

// Fire invokes zero-argument listeners.
func Fire(l *Listeners[func()]) {
	for _, fn := range l.Snapshot() {
		fn()
	}
}

// Fire1 invokes single-argument listeners.
func Fire1[A any](l *Listeners[func(A)], a A) {
	for _, fn := range l.Snapshot() {
		fn(a)
	}
}
