// Package content connects a window's retained UI content to package etch
// without either importing the other's internals.
package content

import (
	"sync/atomic"

	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/transfer"
)

type (
	Region     = input.Region
	EnvMask    = input.EnvMask
	DirtyScope = input.DirtyScope
	Env        = input.Env
)

const (
	EnvDark           = input.EnvDark
	EnvPreferences    = input.EnvPreferences
	EnvLocale         = input.EnvLocale
	EnvRegion         = input.EnvRegion
	EnvRightToLeft    = input.EnvRightToLeft
	EnvUIFont         = input.EnvUIFont
	EnvFontRendering  = input.EnvFontRendering
	EnvTitleBar       = input.EnvTitleBar
	EnvActive         = input.EnvActive
	EnvContentCorners = input.EnvContentCorners
	EnvVibrancy       = input.EnvVibrancy
	EnvScale          = input.EnvScale
	EnvWideGamut      = input.EnvWideGamut
	EnvRefreshPeriod  = input.EnvRefreshPeriod
	EnvOccluded       = input.EnvOccluded
	EnvFocused        = input.EnvFocused
	EnvAccessibility  = input.EnvAccessibility
	EnvWindowButtons  = input.EnvWindowButtons

	EnvTheme = input.EnvTheme
	EnvIntl  = input.EnvIntl
	EnvAll   = input.EnvAll

	DirtyNone   = input.DirtyNone
	DirtyParam  = input.DirtyParam
	DirtyLayout = input.DirtyLayout
	DirtyTree   = input.DirtyTree
	DirtyAccess = input.DirtyAccess
	DirtyPaint  = input.DirtyPaint
	DirtyMotion = input.DirtyMotion
	DirtyAll    = input.DirtyAll
)

// WindowHost is the typed host window interface exposed on Conn.Window.
type WindowHost interface {
	ID() int
	Show()
	Hide()
	Close()
	Invalidate()
	Update(fn func())
	SetTitle(title string)
	MinSize(w, h int)
	MaxSize(w, h int)
	SetSize(w, h int)
	Center()
	Focus()
	Minimize()
	Maximize()
	Restore()
	IsMaximized() bool
	SetFullScreen(bool)
	IsFullScreen() bool
}

// Conn is a window's side of the connection. Package etch fills it before
// calling Content.AttachContent; the content sets the hooks it handles.
// Everything runs on the main thread, except Invalidate, MarkDirty, and Post.
type Conn struct {
	Surface driver.Surface
	Host    driver.RenderHost
	Window  WindowHost
	// FocusOnDemand reports that the window was created with FocusOnDemand so
	// pointer clicks on text inputs promote it to key on demand.
	FocusOnDemand bool
	// Env holds the latest pushed desktop/window state; EnvChanged runs when
	// any field updates.
	Env   Env
	dirty atomic.Uint32
	// Clipboard is the system clipboard.
	Clipboard driver.Clipboard
	// StartDrag moves the window with the pointer, for drag regions;
	// TitleBarDoubleClicked does what a double click on a title bar does.
	StartDrag             func()
	TitleBarDoubleClicked func()
	// Escape is called with an Escape that no element or shortcut of the
	// content handled, which closes a flyout.
	Escape func()
	// StartDataDrag connects a UI source to the core's process-local
	// registry. local never leaves the process.
	StartDataDrag  func(transfer.Data, any, transfer.DragOptions, float64, float64) error
	CancelDataDrag func()
	// OpenURL opens a link in the default browser, and gives done, unless
	// nil, what came of it on the main thread.
	OpenURL func(url string, done func(error))
	// Invalidate asks for a frame; it is safe from any goroutine.
	Invalidate func()
	// Changed asks for a frame built anew after the app changed the state
	// the content shows (Window.Update, Window.Invalidate); the content
	// sets it, else the window asks the surface for a frame.
	Changed func()
	// Post runs fn on the main thread soon, unless the window has closed;
	// it is safe from any goroutine.
	Post func(fn func())
	// Ready tells that the content presented its first frame: the window
	// is ready to show (Window.OnReadyToShow).
	Ready func()
	// PopupMenu shows m as a context menu at (x, y) in the surface, in
	// DIPs, once the event being handled returns. chosen receives the ID of
	// the item chosen, if one is.
	PopupMenu func(m *driver.Menu, x, y float64, chosen func(id int))
	// Flyout opens a flyout of the window, or of a flyout it opened,
	// showing content, placed as spec says and hidden until shown.
	Flyout func(spec FlyoutSpec, content Content) Flyout
	// PlaceViews shows the window's embedded views where the content's
	// last frame shows them.
	PlaceViews func(views []driver.ViewPlacement)
	// SyncCompositor submits promoted OS compositor layers in paint order and
	// reports whether the host accepted native promotion.
	SyncCompositor func(layers []driver.CompositorLayer) bool
	// SyncOverlays submits idle compositor-lowered leaf overlays (or nil to
	// demote) and reports whether the host accepted native lowering.
	SyncOverlays func(layers []driver.OverlayLayer) bool
	// ContentSize, set by a window that takes its content's size
	// (etch.FlyoutOptions.FitContent), nil in others, hears the size
	// the content takes, in DIPs.
	ContentSize func(width, height float64)
	FitWidth    func() (min, max float64)
	// Fit, set by the content where ContentSize is, builds and lays out
	// at once the frame the content waits to draw, if one waits, as in a
	// hidden window, which tells ContentSize the size it takes if that
	// changed, and reports whether it did build one.
	Fit func() bool

	// Event receives the surface's events, and Focus and Blur of the
	// window. It reports a platform.EventOutcome as WindowHandler.SurfaceEvent does.
	Event func(ev driver.SurfaceEvent) driver.EventOutcome
	// EnvChanged is called whenever Env updates, with a bitmask of changed fields.
	EnvChanged func(Env, EnvMask)
	// Capture renders the content as it is now into premultiplied RGBA.
	Capture func() (width, height int, rgba []byte)
	// FrameStats returns a read-only snapshot of the most recently rendered frame's GPU telemetry.
	// Safe to call from any goroutine.
	FrameStats func() gpu.FrameStats
	// Detach is called once the window is closed.
	Detach func()
}

// MarkDirty coalesces dirty scopes onto Conn thread-safely and reports
// whether Conn transitioned from DirtyNone to non-empty dirty state.
func (c *Conn) MarkDirty(scope DirtyScope) bool {
	if scope == DirtyNone {
		return false
	}
	for {
		old := c.dirty.Load()
		next := old | uint32(scope)
		if next == old {
			return false
		}
		if c.dirty.CompareAndSwap(old, next) {
			return old == 0
		}
	}
}

// Dirty returns the coalesced pending DirtyScope flags without clearing them.
func (c *Conn) Dirty() DirtyScope {
	return DirtyScope(c.dirty.Load())
}

// DrainDirty atomically reads and clears the coalesced DirtyScope flags.
func (c *Conn) DrainDirty() DirtyScope {
	return DirtyScope(c.dirty.Swap(0))
}

// DrainDirtyMask atomically reads and clears only the bits in mask from the
// coalesced DirtyScope, leaving other pending bits intact.
func (c *Conn) DrainDirtyMask(mask DirtyScope) DirtyScope {
	if mask == DirtyNone {
		return DirtyNone
	}
	for {
		old := c.dirty.Load()
		hit := old & uint32(mask)
		if hit == 0 {
			return DirtyNone
		}
		if c.dirty.CompareAndSwap(old, old&^uint32(mask)) {
			return DirtyScope(hit)
		}
	}
}

// Content is implemented by retained UI roots attached to a window.
type Content interface {
	AttachContent(conn *Conn)
}

// FlyoutSpec places a flyout Conn.Flyout opens: against Anchor, a
// rectangle in DIPs of the content area of Parent (a flyout Conn.Flyout
// returned, or of the window when Parent is nil), on Side and aligned by
// Align (etch.AnchorSide / etch.AnchorAlign), Gap DIPs from it.
type FlyoutSpec struct {
	Parent   Flyout
	Anchor   [4]float64 // x, y, width, height
	Side     uint8
	Align    uint8
	Gap      int
	Material bool
	Radius   float64
	// FadeIn fades it in as it shows (FlyoutOptions.FadeIn).
	FadeIn bool
	// Focusable gives keyboard focus and outside-click dismissal to the flyout.
	Focusable bool
	// Popover requests native popover presentation when supported (AppKit NSPopover).
	Popover bool
	// Shadow enables the system flyout window shadow.
	Shadow bool
	// Min/Max fit-content bounds in DIPs (0 = unbounded).
	MinWidth, MinHeight int
	MaxWidth, MaxHeight int
}

// Flyout is a flyout Conn.Flyout opened. Main thread only.
type Flyout interface {
	// Show shows it, taking the keyboard when focus is set.
	Show(focus bool)
	// Focus gives it the keyboard.
	Focus()
	// SetAnchor updates the anchor rectangle in DIPs relative to Parent.
	SetAnchor(anchor [4]float64)
	// Invalidate asks its content for a frame built anew.
	Invalidate()
	// Close closes it and the flyouts it holds.
	Close()
	// OnBeforeClose registers a cancelable close listener; returning false vetoes close.
	OnBeforeClose(fn func() bool)
	// OnClosed has fn called once after it closes, by Close or as the user
	// dismisses it.
	OnClosed(fn func())
}

// EmbeddedView is an embedded platform view placed by content.
type EmbeddedView interface {
	// SurfaceView returns the view's native side when it is of the window
	// of conn and not destroyed, else nil. Main thread only.
	SurfaceView(conn *Conn) driver.EmbeddedView
}
