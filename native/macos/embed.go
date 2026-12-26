package macos

import (
	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/host"
)

// EmbeddedViewContext holds the native macOS AppKit handles of an embedded
// *etch.NativeView.
type EmbeddedViewContext struct {
	NSView   uintptr // embedded NSView*
	NSWindow uintptr // host NSWindow* (0 while detached or hidden popover)
}

// EmbeddedViewHandles returns the native AppKit handles for v, or (zero, false)
// when v is nil, destroyed, or not hosted on macOS.
func EmbeddedViewHandles(v *etch.NativeView) (EmbeddedViewContext, bool) {
	if v == nil || v.IsDestroyed() || host.EmbeddedViewHandles == nil {
		return EmbeddedViewContext{}, false
	}
	h, ok := host.EmbeddedViewHandles(v)
	if !ok || h.NSView == 0 {
		return EmbeddedViewContext{}, false
	}
	return EmbeddedViewContext{
		NSView:   h.NSView,
		NSWindow: h.NSWindow,
	}, true
}
