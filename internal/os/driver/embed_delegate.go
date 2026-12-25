package driver

import (
	"slices"

	"ekesti.dev/etch/internal/os/input"
)

// ViewPlacementEqual reports whether a and b describe the same placement
// without allocating.
func ViewPlacementEqual(a, b ViewPlacement) bool {
	return a.View == b.View &&
		a.Frame == b.Frame &&
		a.Clip == b.Clip &&
		a.Width == b.Width &&
		a.Height == b.Height &&
		a.Radii == b.Radii &&
		a.Opacity == b.Opacity &&
		slices.Equal(a.Covers, b.Covers)
}

// ViewPlacementsEqual reports whether two placement slices are element-wise
// equal without allocating.
func ViewPlacementsEqual(a, b []ViewPlacement) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !ViewPlacementEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

// WaylandWindow is an optional Window extension implemented by Linux Wayland
// backends to expose raw wl_display* and wl_surface* handles without triggering
// renderer surface initialization.
type WaylandWindow interface {
	WaylandHandles() (display, surface uintptr)
}

// EmbeddedViewHandles holds platform-specific native handles for an embedded view.
type EmbeddedViewHandles struct {
	// macOS: embedded NSView* and dynamically resolved host NSWindow*.
	NSView   uintptr
	NSWindow uintptr

	// Windows: child surface HWND, parent window HWND, IDCompositionDevice*,
	// and host content IDCompositionVisual*.
	SurfaceHWND uintptr
	WindowHWND  uintptr
	DCompDevice uintptr
	Visual      uintptr
}

// NativeEmbeddedView is an optional EmbeddedView extension exposing its
// underlying platform handles.
type NativeEmbeddedView interface {
	NativeHandles() EmbeddedViewHandles
}

// ViewInputDelegate receives layout, mouse/wheel, cursor, focus, and OLE
// drag-and-drop callbacks for a visual-hosted embedded view (Windows
// DirectComposition where the embedded engine has no child HWND of its own).
// All methods run on the OS main thread.
type ViewInputDelegate interface {
	// SetBounds informs the embedded engine of its surface-client pixel bounds,
	// display DPI, and effective visibility (placed in frame AND host visible).
	SetBounds(left, top, right, bottom int32, dpi int, visible bool)
	// OnVisualChanged notifies the engine after DirectComposition device-loss
	// recovery replaced the host IDCompositionDevice* and IDCompositionVisual*.
	OnVisualChanged(device, visual uintptr)
	// OnMouse forwards a Win32 mouse/wheel/leave message in view-local pixels.
	// Returning false lets the host surface handle the message instead.
	OnMouse(msg uint32, keys uint16, data uint32, localX, localY int32) (handled bool)
	// Cursor returns the HCURSOR desired by the embedded view while hovered.
	Cursor() (hcursor uintptr, ok bool)
	// Focus gives keyboard focus to the embedded engine.
	Focus()
	// TabInto moves keyboard focus into the embedded engine.
	TabInto(back bool)
	// IsFocused reports whether the embedded engine currently holds keyboard focus.
	IsFocused() bool
	// DragEnter forwards OLE IDropTarget::DragEnter in view-local pixels.
	DragEnter(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool
	// DragOver forwards OLE IDropTarget::DragOver in view-local pixels.
	DragOver(keys uint32, localX, localY int32, effect *uint32) bool
	// DragLeave forwards OLE IDropTarget::DragLeave when leaving the view or entering a Cover.
	DragLeave()
	// Drop forwards OLE IDropTarget::Drop in view-local pixels.
	Drop(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool
}

// ViewInputHost notifies the Etch host surface of async cursor changes, Tab
// exits, and unhandled keyboard shortcuts originating from a visual-hosted
// embedded view. Methods are safe to call from any goroutine (inline fast path
// on the OS main thread).
type ViewInputHost interface {
	// NotifyCursorChanged re-queries Delegate.Cursor() and applies it immediately
	// if the pointer is currently over this view.
	NotifyCursorChanged()
	// TabOut returns keyboard focus from the embedded view to the Etch surface
	// and emits ViewTabOut (with ModShift when back is true).
	TabOut(back bool)
	// UnhandledKey bubbles an unhandled key press from the embedded view to Etch
	// as ViewKey so Etch handlers and shortcuts see it.
	UnhandledKey(key Key, physical Key, code input.KeyCode, mods Modifiers, repeat bool)
}

// DelegatedEmbeddedView is an optional EmbeddedView extension (implemented on
// Windows DirectComposition embedded views and mock.Surface) allowing an
// external module to attach a ViewInputDelegate.
type DelegatedEmbeddedView interface {
	SetInputDelegate(d ViewInputDelegate) ViewInputHost
}
