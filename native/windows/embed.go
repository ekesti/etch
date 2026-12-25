package windows

import (
	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/sys/input"
)

// EmbeddedViewContext holds the native Windows DirectComposition handles of an
// embedded *etch.NativeView.
type EmbeddedViewContext struct {
	SurfaceHWND uintptr // child surface HWND hosting DirectComposition targets
	WindowHWND  uintptr // parent top-level window HWND
	DCompDevice uintptr // IDCompositionDevice* owning Visual
	Visual      uintptr // host content IDCompositionVisual*
}

// EmbeddedViewHandles returns the native Windows DirectComposition handles for
// v, or (zero, false) when v is nil, destroyed, or not hosted on Windows.
func EmbeddedViewHandles(v *etch.NativeView) (EmbeddedViewContext, bool) {
	if v == nil || v.IsDestroyed() || host.EmbeddedViewHandles == nil {
		return EmbeddedViewContext{}, false
	}
	h, ok := host.EmbeddedViewHandles(v)
	if !ok || (h.SurfaceHWND == 0 && h.WindowHWND == 0 && h.DCompDevice == 0 && h.Visual == 0) {
		return EmbeddedViewContext{}, false
	}
	return EmbeddedViewContext{
		SurfaceHWND: h.SurfaceHWND,
		WindowHWND:  h.WindowHWND,
		DCompDevice: h.DCompDevice,
		Visual:      h.Visual,
	}, true
}

// EmbeddedViewDelegate receives layout, mouse/wheel, cursor, focus, and OLE
// drag-and-drop callbacks for a visual-hosted embedded view on Windows
// DirectComposition. All methods run on the OS main thread.
type EmbeddedViewDelegate interface {
	SetBounds(left, top, right, bottom int32, dpi int, visible bool)
	OnVisualChanged(device, visual uintptr)
	OnMouse(msg uint32, keys uint16, data uint32, localX, localY int32) (handled bool)
	Cursor() (hcursor uintptr, ok bool)
	Focus()
	TabInto(back bool)
	IsFocused() bool
	DragEnter(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool
	DragOver(keys uint32, localX, localY int32, effect *uint32) bool
	DragLeave()
	Drop(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool
}

// EmbeddedViewHost notifies the Etch host surface of async cursor changes, Tab
// exits, and unhandled keyboard shortcuts originating from a visual-hosted
// embedded view. Safe to call from any goroutine.
type EmbeddedViewHost interface {
	NotifyCursorChanged()
	TabOut(back bool)
	UnhandledKey(key input.Key, physical input.Key, code input.KeyCode, mods input.Modifiers, repeat bool)
}

type viewDelegateAdapter struct {
	d EmbeddedViewDelegate
}

func (a viewDelegateAdapter) SetBounds(left, top, right, bottom int32, dpi int, visible bool) {
	a.d.SetBounds(left, top, right, bottom, dpi, visible)
}
func (a viewDelegateAdapter) OnVisualChanged(device, visual uintptr) {
	a.d.OnVisualChanged(device, visual)
}
func (a viewDelegateAdapter) OnMouse(msg uint32, keys uint16, data uint32, localX, localY int32) bool {
	return a.d.OnMouse(msg, keys, data, localX, localY)
}
func (a viewDelegateAdapter) Cursor() (uintptr, bool) { return a.d.Cursor() }
func (a viewDelegateAdapter) Focus()                  { a.d.Focus() }
func (a viewDelegateAdapter) TabInto(back bool)       { a.d.TabInto(back) }
func (a viewDelegateAdapter) IsFocused() bool         { return a.d.IsFocused() }
func (a viewDelegateAdapter) DragEnter(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool {
	return a.d.DragEnter(dataObj, keys, localX, localY, effect)
}
func (a viewDelegateAdapter) DragOver(keys uint32, localX, localY int32, effect *uint32) bool {
	return a.d.DragOver(keys, localX, localY, effect)
}
func (a viewDelegateAdapter) DragLeave() { a.d.DragLeave() }
func (a viewDelegateAdapter) Drop(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool {
	return a.d.Drop(dataObj, keys, localX, localY, effect)
}

type viewHostAdapter struct {
	h driver.ViewInputHost
}

func (a viewHostAdapter) NotifyCursorChanged() { a.h.NotifyCursorChanged() }
func (a viewHostAdapter) TabOut(back bool)     { a.h.TabOut(back) }
func (a viewHostAdapter) UnhandledKey(key input.Key, physical input.Key, code input.KeyCode, mods input.Modifiers, repeat bool) {
	a.h.UnhandledKey(key, physical, code, mods, repeat)
}

// SetEmbeddedViewDelegate attaches d to a visual-hosted embedded view on
// Windows (or detaches it when d is nil) and returns the host callback bridge.
// Returns etch.ErrWindowClosed if v is nil or destroyed, or etch.ErrUnsupported
// when the active backend does not support visual-hosted input delegation.
func SetEmbeddedViewDelegate(v *etch.NativeView, d EmbeddedViewDelegate) (EmbeddedViewHost, error) {
	if v == nil || v.IsDestroyed() {
		return nil, etch.ErrWindowClosed
	}
	if host.SetEmbeddedViewDelegate == nil {
		return nil, etch.ErrUnsupported
	}
	var drv driver.ViewInputDelegate
	if d != nil {
		drv = viewDelegateAdapter{d: d}
	}
	vh, err := host.SetEmbeddedViewDelegate(v, drv)
	if err != nil {
		return nil, err
	}
	if vh == nil {
		return nil, nil
	}
	return viewHostAdapter{h: vh}, nil
}
