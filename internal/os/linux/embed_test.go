//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"testing"

	"ekesti.dev/wlx"

	"ekesti.dev/etch/internal/os/driver"
)

type fakeNativeConn struct {
	wlx.Transport
	disp uintptr
	surf uintptr
}

var _ wlx.NativeHandles = fakeNativeConn{}

func (c fakeNativeConn) RawDisplay() uintptr           { return c.disp }
func (c fakeNativeConn) RawSurface(wlx.Object) uintptr { return c.surf }

func TestLinuxWaylandEmbeddingContract(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	winIface, err := b.NewWindow(&driver.WindowOptions{
		Title:   "Wayland Embed Contract",
		Width:   320,
		Height:  240,
		Surface: true,
	}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := winIface.(*window)
	roundtripOrFail(t, b)

	// Linux Wayland intentionally does not implement under-surface ViewSurface
	// (DMA-BUF ExternalTextureDesc is the primary zero-airspace path).
	if _, ok := any(w).(driver.ViewSurface); ok {
		t.Fatal("linux Wayland window must not implement driver.ViewSurface")
	}
	if w.Caps().Has(driver.CapEmbeddedViews) {
		t.Fatal("linux Wayland surface Caps() must not advertise CapEmbeddedViews")
	}

	// WaylandWindow exposes raw wl_display* and wl_surface* without side effects.
	origConn := b.conn
	b.conn = fakeNativeConn{Transport: origConn, disp: 0xdeadbeef, surf: 0xcafebabe}
	defer func() { b.conn = origConn }()

	ww, ok := any(w).(driver.WaylandWindow)
	if !ok {
		t.Fatal("linux Wayland window must implement driver.WaylandWindow")
	}
	disp, surf := ww.WaylandHandles()
	if disp != 0xdeadbeef || surf != 0xcafebabe {
		t.Fatalf("WaylandHandles() = (%#x, %#x), want (0xdeadbeef, 0xcafebabe)", disp, surf)
	}

	w.Close()
	if d, s := ww.WaylandHandles(); d != 0 || s != 0 {
		t.Fatalf("WaylandHandles() after Close = (%#x, %#x), want (0, 0)", d, s)
	}
}
