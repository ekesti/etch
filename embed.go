package etch

import (
	"context"
	"image"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	osinput "ekesti.dev/etch/internal/os/input"
)

var embedLog = logging.New("Etch")

// NativeViewSnapshotter captures the current rendered contents of an embedded
// NativeView as an image.Image so Window.Capture and `etch ctl screenshot` can
// alpha-composite embedded platform views under Etch's punched-hole UI pixels.
// Implementations must respect ctx cancellation.
type NativeViewSnapshotter func(ctx context.Context) (image.Image, error)

var (
	viewSnapshotMu  sync.RWMutex
	viewSnapshotMap map[osinput.EmbeddedView]NativeViewSnapshotter
)

// NativeView is a host-managed native platform view embedded under a window's
// UI surface (an AppKit NSView* on macOS; a DirectComposition visual, surface,
// or swapchain on Windows). Create one with Window.EmbedView and mount it in a
// UI tree with ui.NativeView.
//
// The view remains hidden until placed in a UI frame by ui.NativeView, and is
// automatically closed when its host window closes. NativeView implements
// io.Closer so ui.Use disposes it cleanly on unmount. All methods are safe to
// call from any goroutine.
type NativeView struct {
	w           *Window
	native      driver.EmbeddedView // main thread only; nil once destroyed
	destroyed   atomic.Bool
	misplaced   bool // main thread only; logs cross-window mismatch once
	snapMu      sync.RWMutex
	snapView    driver.EmbeddedView // mirrored under snapMu for goroutine-safe snapshotter binding
	snapshotter NativeViewSnapshotter
}

// SupportsEmbeddedViews reports whether w's surface supports under-surface
// native view embedding (true on macOS and Windows with DirectComposition;
// false on Linux Wayland, destroyed windows, or windows without Content).
func (w *Window) SupportsEmbeddedViews() bool {
	if w == nil || !w.content || w.IsDestroyed() {
		return false
	}
	return get(w, func(n driver.Window) bool {
		s := n.Surface()
		if s == nil {
			return false
		}
		_, ok := s.(driver.ViewSurface)
		return ok && s.Caps().Has(driver.CapEmbeddedViews)
	})
}

// EmbedView attaches a native platform view under w's UI surface and returns a
// handle suitable for ui.NativeView.
//
//   - macOS: handle must be a non-zero NSView* pointer. Etch retains it until
//     Close/Destroy or window close.
//   - Windows: pass 0 to allocate a host DirectComposition IDCompositionVisual*
//     (retrieved via native/windows.EmbeddedViewHandles for visual-hosted
//     engines), or pass a non-zero IDXGISwapChain*, IDCompositionSurface*, or
//     same-device IDCompositionVisual* pointer.
//   - Linux Wayland: returns ErrUnsupported (use zero-copy DMA-BUF external
//     textures via gfx/gpu.ExternalTextureDesc + ui.Texture instead).
func (w *Window) EmbedView(handle uintptr) (*NativeView, error) {
	if w == nil || w.IsDestroyed() {
		return nil, ErrWindowClosed
	}
	if !w.content {
		return nil, errNoContent
	}
	var (
		nv  *NativeView
		err error = ErrLoopStopped
	)
	run := func() {
		w.settleShow()
		if w.native == nil || w.closed {
			err = ErrWindowClosed
			return
		}
		s := w.native.Surface()
		if s == nil {
			err = errNoContent
			return
		}
		vs, ok := s.(driver.ViewSurface)
		if !ok {
			err = driver.Unsupported("etch: embedded native views are not supported on this platform; on Linux Wayland use external DMA-BUF textures with ui.Texture")
			return
		}
		ev, embedErr := vs.EmbedView(handle)
		if embedErr != nil {
			err = embedErr
			return
		}
		nv = &NativeView{w: w, native: ev, snapView: ev}
		w.embeddedViews = append(w.embeddedViews, nv)
		err = nil
	}
	if isMainThread() {
		run()
	} else {
		onMain(run)
	}
	return nv, err
}

// Window returns the host window that owns v.
func (v *NativeView) Window() *Window {
	if v == nil {
		return nil
	}
	return v.w
}

// Focus gives keyboard focus to the embedded native view once visible.
func (v *NativeView) Focus() {
	if v == nil || v.IsDestroyed() {
		return
	}
	run := func() {
		if v.native != nil && !v.destroyed.Load() {
			v.native.Focus()
		}
	}
	if isMainThread() {
		run()
	} else {
		onMain(run)
	}
}

// Blur returns keyboard focus from the embedded native view back to its host
// window's UI surface if the embedded view currently holds focus.
func (v *NativeView) Blur() {
	if v == nil || v.IsDestroyed() {
		return
	}
	run := func() {
		if v.native != nil && !v.destroyed.Load() {
			v.native.Blur()
		}
	}
	if isMainThread() {
		run()
	} else {
		onMain(run)
	}
}

// Destroy detaches and releases the embedded native view from its host window.
// Safe to call multiple times or after the host window closes.
func (v *NativeView) Destroy() {
	if v == nil || v.IsDestroyed() {
		return
	}
	if isMainThread() {
		v.destroy()
	} else {
		onMain(v.destroy)
	}
}

// Close detaches and releases the embedded native view (implements io.Closer).
func (v *NativeView) Close() error {
	v.Destroy()
	return nil
}

// IsDestroyed reports whether v has been destroyed or its host window closed.
func (v *NativeView) IsDestroyed() bool {
	return v == nil || v.destroyed.Load() || (v.w != nil && v.w.IsDestroyed())
}

// SetSnapshotter registers an optional snapshot callback for v used by
// Window.Capture and `etch ctl screenshot` to composite v's current visual
// contents under Etch's punched-hole surface. Passing nil clears any previously
// registered snapshotter. Safe to call from any goroutine.
func (v *NativeView) SetSnapshotter(fn NativeViewSnapshotter) {
	if v == nil {
		return
	}
	// Strict lock order: v.snapMu -> viewSnapshotMu (matches destroy()).
	v.snapMu.Lock()
	defer v.snapMu.Unlock()
	ev := v.snapView
	if ev == nil || v.destroyed.Load() {
		v.snapshotter = nil
		return
	}
	v.snapshotter = fn
	if rt := reflect.TypeOf(ev); rt == nil || !rt.Comparable() {
		return
	}
	viewSnapshotMu.Lock()
	if fn == nil {
		delete(viewSnapshotMap, ev)
	} else {
		if viewSnapshotMap == nil {
			viewSnapshotMap = make(map[osinput.EmbeddedView]NativeViewSnapshotter, 4)
		}
		viewSnapshotMap[ev] = fn
	}
	viewSnapshotMu.Unlock()
}

func embeddedViewSnapshotter(ev osinput.EmbeddedView) osinput.NativeViewSnapshotter {
	if ev == nil {
		return nil
	}
	viewSnapshotMu.RLock()
	if len(viewSnapshotMap) == 0 {
		viewSnapshotMu.RUnlock()
		return nil
	}
	var fn NativeViewSnapshotter
	if rt := reflect.TypeOf(ev); rt != nil && rt.Comparable() {
		fn = viewSnapshotMap[ev]
	}
	viewSnapshotMu.RUnlock()
	if fn == nil {
		return nil
	}
	return osinput.NativeViewSnapshotter(fn)
}

// destroy closes the native embedded view and unregisters it from its host window.
// Main thread only.
func (v *NativeView) destroy() {
	if v == nil || !v.destroyed.CompareAndSwap(false, true) {
		return
	}
	// Strict lock order: v.snapMu -> viewSnapshotMu (matches SetSnapshotter()).
	v.snapMu.Lock()
	snapEv := v.snapView
	v.snapView = nil
	v.snapshotter = nil
	if snapEv != nil {
		if rt := reflect.TypeOf(snapEv); rt != nil && rt.Comparable() {
			viewSnapshotMu.Lock()
			delete(viewSnapshotMap, snapEv)
			viewSnapshotMu.Unlock()
		}
	}
	v.snapMu.Unlock()
	if n := v.native; n != nil {
		v.native = nil
		n.Close()
	}
	if w := v.w; w != nil {
		w.embeddedViews = slices.DeleteFunc(w.embeddedViews, func(x *NativeView) bool { return x == v })
	}
}

// destroyEmbeddedViews closes all embedded views owned by w before its native
// window closes. Main thread only.
func (w *Window) destroyEmbeddedViews() {
	for len(w.embeddedViews) > 0 {
		w.embeddedViews[len(w.embeddedViews)-1].destroy()
	}
}

// surfaceView resolves v's underlying driver.EmbeddedView for conn, returning nil
// if destroyed or mounted in a different window's UI root. Main thread only.
func (v *NativeView) surfaceView(conn *content.Conn) driver.EmbeddedView {
	if v == nil || v.destroyed.Load() || v.native == nil || conn == nil {
		return nil
	}
	if v.w == nil || v.w.IsDestroyed() {
		return nil
	}
	if conn.Window != nil && conn.Window.ID() != v.w.id {
		if !v.misplaced {
			v.misplaced = true
			embedLog.Warn("attempted to mount NativeView owned by another window",
				"window", conn.Window.ID(), "owner", v.w.id)
		}
		return nil
	}
	return v.native
}

func resolveEmbeddedView(handle any, conn *content.Conn) driver.EmbeddedView {
	switch h := handle.(type) {
	case *NativeView:
		return h.surfaceView(conn)
	case content.EmbeddedView:
		return h.SurfaceView(conn)
	default:
		return nil
	}
}

func embeddedViewHandles(handle any) (driver.EmbeddedViewHandles, bool) {
	v, ok := handle.(*NativeView)
	if !ok || v == nil || v.IsDestroyed() {
		return driver.EmbeddedViewHandles{}, false
	}
	var (
		res driver.EmbeddedViewHandles
		got bool
	)
	run := func() {
		if v.destroyed.Load() || v.native == nil {
			return
		}
		if nev, ok := v.native.(driver.NativeEmbeddedView); ok {
			res = nev.NativeHandles()
			got = res != (driver.EmbeddedViewHandles{})
		}
	}
	if isMainThread() {
		run()
	} else {
		onMain(run)
	}
	return res, got
}

func setEmbeddedViewDelegate(handle any, d driver.ViewInputDelegate) (driver.ViewInputHost, error) {
	v, ok := handle.(*NativeView)
	if !ok || v == nil || v.IsDestroyed() {
		return nil, ErrWindowClosed
	}
	var (
		vh  driver.ViewInputHost
		err error = ErrLoopStopped
	)
	run := func() {
		if v.destroyed.Load() || v.native == nil {
			err = ErrWindowClosed
			return
		}
		dev, ok := v.native.(driver.DelegatedEmbeddedView)
		if !ok {
			err = driver.ErrUnsupported
			return
		}
		vh = dev.SetInputDelegate(d)
		err = nil
	}
	if isMainThread() {
		run()
	} else {
		onMain(run)
	}
	return vh, err
}
