package linux

import (
	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// WaylandContext holds raw Wayland client handles for a Linux window so
// external GPU/DMA-BUF producers (e.g. WPE WebKit, GStreamer, Vulkan/EGL
// bridges) can share the compositor connection alongside VulkanHandles.
type WaylandContext struct {
	Display uintptr // wl_display* (0 when unavailable)
	Surface uintptr // wl_surface* (0 when unavailable)
}

// WaylandHandles returns the raw Wayland wl_display* and wl_surface* pointers
// backing w, or (zero, false) off Linux, after w is closed, or when the active
// Wayland connection does not expose libwayland C handles.
func WaylandHandles(w *etch.Window) (WaylandContext, bool) {
	if w == nil || w.IsDestroyed() || host.WindowNative == nil || host.IsMainThread == nil || host.OnMain == nil {
		return WaylandContext{}, false
	}
	ctx := host.OnMainValue(func() WaylandContext {
		nw := host.WindowNative(w)
		if nw == nil {
			return WaylandContext{}
		}
		ww, ok := nw.(driver.WaylandWindow)
		if !ok {
			return WaylandContext{}
		}
		disp, surf := ww.WaylandHandles()
		return WaylandContext{Display: disp, Surface: surf}
	})
	return ctx, ctx.Display != 0 && ctx.Surface != 0
}
