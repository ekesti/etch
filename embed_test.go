package etch

import (
	"errors"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	osinput "ekesti.dev/etch/internal/os/input"
)

type stubViewDelegate struct {
	focused bool
	focusN  int
	tabN    []bool
}

func (d *stubViewDelegate) SetBounds(int32, int32, int32, int32, int, bool) {}
func (d *stubViewDelegate) OnVisualChanged(uintptr, uintptr)                {}
func (d *stubViewDelegate) OnMouse(uint32, uint16, uint32, int32, int32) bool {
	return true
}
func (d *stubViewDelegate) Cursor() (uintptr, bool)                               { return 0, false }
func (d *stubViewDelegate) Focus()                                                { d.focused = true; d.focusN++ }
func (d *stubViewDelegate) TabInto(back bool)                                     { d.focused = true; d.tabN = append(d.tabN, back) }
func (d *stubViewDelegate) IsFocused() bool                                       { return d.focused }
func (d *stubViewDelegate) DragEnter(uintptr, uint32, int32, int32, *uint32) bool { return false }
func (d *stubViewDelegate) DragOver(uint32, int32, int32, *uint32) bool           { return false }
func (d *stubViewDelegate) DragLeave()                                            {}
func (d *stubViewDelegate) Drop(uintptr, uint32, int32, int32, *uint32) bool      { return false }

func TestWindowEmbedViewLifecycleAndBridges(t *testing.T) {
	var events []driver.SurfaceEvent
	ct := &hostTestContent{
		onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
			events = append(events, ev)
			return driver.OutcomeHandled
		},
	}
	w, fw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct.AttachContent}})
	fs := fw.FakeSurface()

	if !w.SupportsEmbeddedViews() {
		t.Fatal("expected SupportsEmbeddedViews() == true on mock surface")
	}

	const rawHandle uintptr = 0x123456
	nv, err := w.EmbedView(rawHandle)
	if err != nil {
		t.Fatalf("EmbedView: %v", err)
	}
	if nv.Window() != w {
		t.Fatalf("Window() = %v, want %v", nv.Window(), w)
	}
	if nv.IsDestroyed() {
		t.Fatal("expected new NativeView not destroyed")
	}

	evs := fs.EmbeddedViews()
	if len(evs) != 1 || evs[0].Handle() != rawHandle {
		t.Fatalf("EmbeddedViews() = %+v, want 1 view with handle %#x", evs, rawHandle)
	}

	// Host handle inspection bridge.
	evs[0].SetHandles(driver.EmbeddedViewHandles{
		NSView:      rawHandle,
		NSWindow:    0x777,
		SurfaceHWND: 0x888,
		WindowHWND:  0x999,
		DCompDevice: 0xAAA,
		Visual:      0xBBB,
	})
	handles, ok := host.EmbeddedViewHandles(nv)
	if !ok || handles.NSView != rawHandle || handles.Visual != 0xBBB || handles.SurfaceHWND != 0x888 {
		t.Fatalf("EmbeddedViewHandles = (%+v, %v)", handles, ok)
	}

	// Focus / Blur forwarding.
	nv.Focus()
	if !evs[0].Focused() || evs[0].FocusCalls() != 1 {
		t.Fatalf("Focus not forwarded: focused=%v calls=%d", evs[0].Focused(), evs[0].FocusCalls())
	}
	nv.Blur()
	if evs[0].Focused() || evs[0].BlurCalls() != 1 {
		t.Fatalf("Blur not forwarded: focused=%v calls=%d", evs[0].Focused(), evs[0].BlurCalls())
	}

	// Delegate bridge and ViewInputHost callbacks.
	del := &stubViewDelegate{}
	vh, err := host.SetEmbeddedViewDelegate(nv, del)
	if err != nil || vh == nil {
		t.Fatalf("SetEmbeddedViewDelegate = (%v, %v)", vh, err)
	}
	if evs[0].Delegate() != del {
		t.Fatal("delegate was not installed on mock EmbeddedView")
	}
	vh.NotifyCursorChanged()
	if evs[0].CursorNotified() != 1 {
		t.Fatalf("CursorNotified = %d, want 1", evs[0].CursorNotified())
	}
	onMain(func() {
		vh.TabOut(true)
		vh.UnhandledKey(driver.KeyK, driver.KeyK, osinput.CodeKeyK, driver.ModSuper, false)
	})
	var gotTabOut, gotViewKey bool
	for _, ev := range events {
		if ev.Kind == driver.ViewTabOut && ev.Mods == driver.ModShift && ev.View == evs[0] {
			gotTabOut = true
		}
		if ev.Kind == driver.ViewKey && ev.Key == driver.KeyK && ev.Code == osinput.CodeKeyK && ev.Mods == driver.ModSuper && ev.View == evs[0] {
			gotViewKey = true
		}
	}
	if !gotTabOut || !gotViewKey {
		t.Fatalf("expected ViewTabOut and ViewKey events, got %+v", events)
	}

	// ResolveEmbeddedView succeeds for owning window and rejects another window.
	ct2 := &hostTestContent{}
	w2, _ := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct2.AttachContent}})
	onMain(func() {
		if got := host.ResolveEmbeddedView(nv, ct.conn); got != evs[0] {
			t.Fatalf("ResolveEmbeddedView(owner) = %v, want %v", got, evs[0])
		}
		if got := host.ResolveEmbeddedView(nv, ct2.conn); got != nil {
			t.Fatalf("ResolveEmbeddedView(other window) = %v, want nil", got)
		}
	})
	w2.Destroy()

	// PlaceViews forwards through Conn.PlaceViews to mock.Surface.
	onMain(func() {
		ct.conn.PlaceViews([]driver.ViewPlacement{
			{
				View:    evs[0],
				Frame:   driver.RectF{X: 12, Y: 24, W: 400, H: 300},
				Clip:    driver.RectF{X: 12, Y: 24, W: 400, H: 300},
				Opacity: 1,
				Covers:  []driver.RectF{{X: 20, Y: 30, W: 80, H: 40}},
			},
		})
	})
	if placed := fs.PlacedViews(); len(placed) != 1 || placed[0].Frame.W != 400 || len(placed[0].Covers) != 1 {
		t.Fatalf("PlacedViews() = %+v", placed)
	}

	// Close is idempotent and clears native references.
	if err := nv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !nv.IsDestroyed() || !evs[0].Closed() {
		t.Fatalf("expected NativeView destroyed and closed")
	}
	if _, ok := host.EmbeddedViewHandles(nv); ok {
		t.Fatal("expected EmbeddedViewHandles false after Close")
	}
	if _, err := host.SetEmbeddedViewDelegate(nv, del); !errors.Is(err, ErrWindowClosed) {
		t.Fatalf("SetEmbeddedViewDelegate after Close = %v, want ErrWindowClosed", err)
	}
	_ = nv.Close()
}

func TestWindowEmbedViewUnsupportedAndWindowCloseCascade(t *testing.T) {
	// Window without Content returns errNoContent.
	wPlain, _ := testWindow(t, WindowOptions{Hidden: true})
	if wPlain.SupportsEmbeddedViews() {
		t.Fatal("expected SupportsEmbeddedViews false without Content")
	}
	if _, err := wPlain.EmbedView(1); err == nil {
		t.Fatal("expected error embedding into window without Content")
	}
	wPlain.Destroy()

	// Unsupported surface returns ErrUnsupported.
	ct := &hostTestContent{}
	w, fw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct.AttachContent}})
	fs := fw.FakeSurface()
	fs.SetUnsupportedViews(true)
	if w.SupportsEmbeddedViews() {
		t.Fatal("expected SupportsEmbeddedViews false when backend reports unsupported")
	}
	if _, err := w.EmbedView(1); !errors.Is(err, ErrUnsupported) || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("EmbedView on unsupported surface = %v, want ErrUnsupported", err)
	}

	// Re-enable and verify Window.Destroy cascades to live NativeViews.
	fs.SetUnsupportedViews(false)
	nv, err := w.EmbedView(0x99)
	if err != nil {
		t.Fatalf("EmbedView: %v", err)
	}
	ev := fs.EmbeddedViews()[0]
	w.Destroy()
	if !nv.IsDestroyed() || !ev.Closed() {
		t.Fatalf("expected Window.Destroy to close embedded view (destroyed=%v closed=%v)", nv.IsDestroyed(), ev.Closed())
	}
	if _, err := w.EmbedView(0x100); !errors.Is(err, ErrWindowClosed) {
		t.Fatalf("EmbedView on destroyed window = %v, want ErrWindowClosed", err)
	}

	// OS-initiated window close (entering WindowHandler.Closed directly) also
	// destroys live embedded views.
	ctOS := &hostTestContent{}
	wOS, fwOS := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ctOS.AttachContent}})
	nvOS, err := wOS.EmbedView(0x200)
	if err != nil {
		t.Fatalf("EmbedView(OS close): %v", err)
	}
	evOS := fwOS.FakeSurface().EmbeddedViews()[0]
	onMain(func() {
		fwOS.Close()
	})
	if !nvOS.IsDestroyed() || !evOS.Closed() {
		t.Fatalf("expected OS-initiated Closed() to destroy embedded view (destroyed=%v closed=%v)", nvOS.IsDestroyed(), evOS.Closed())
	}
	if _, ok := host.EmbeddedViewHandles(nvOS); ok {
		t.Fatal("expected EmbeddedViewHandles false after OS-initiated window close")
	}
}
