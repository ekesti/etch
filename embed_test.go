package etch

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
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

func TestNativeViewSetSnapshotterConcurrencyAndCleanup(t *testing.T) {
	ct := &hostTestContent{}
	w, fw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct.AttachContent}})
	nv, err := w.EmbedView(0x42)
	if err != nil {
		t.Fatalf("EmbedView: %v", err)
	}
	ev := fw.FakeSurface().EmbeddedViews()[0]

	if got := host.EmbeddedViewSnapshotter(ev); got != nil {
		t.Fatal("expected nil snapshotter before SetSnapshotter")
	}

	// Nil receiver must be a no-op.
	var nilNV *NativeView
	nilNV.SetSnapshotter(func(context.Context) (image.Image, error) { return nil, nil })

	// Concurrent SetSnapshotter + Resolve + nil clear must be race-free.
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				if i%2 == 0 {
					nv.SetSnapshotter(func(context.Context) (image.Image, error) { return img, nil })
				} else {
					nv.SetSnapshotter(nil)
				}
				if fn := host.EmbeddedViewSnapshotter(ev); fn != nil {
					_, _ = fn(context.Background())
				}
			}
		}()
	}
	wg.Wait()

	nv.SetSnapshotter(func(context.Context) (image.Image, error) { return img, nil })
	if fn := host.EmbeddedViewSnapshotter(ev); fn == nil {
		t.Fatal("expected registered snapshotter via host.EmbeddedViewSnapshotter")
	}

	// Nil clears.
	nv.SetSnapshotter(nil)
	if fn := host.EmbeddedViewSnapshotter(ev); fn != nil {
		t.Fatal("expected nil snapshotter after SetSnapshotter(nil)")
	}

	// Re-register then Close cleans up map entry, and post-Close SetSnapshotter is ignored.
	nv.SetSnapshotter(func(context.Context) (image.Image, error) { return img, nil })
	if err := nv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if fn := host.EmbeddedViewSnapshotter(ev); fn != nil {
		t.Fatal("expected snapshotter cleared after Close")
	}
	nv.SetSnapshotter(func(context.Context) (image.Image, error) { return img, nil })
	if fn := host.EmbeddedViewSnapshotter(ev); fn != nil {
		t.Fatal("expected SetSnapshotter on destroyed NativeView to be ignored")
	}

	// Stress concurrent SetSnapshotter(fn)/SetSnapshotter(nil) racing with Close()
	// across many views to guarantee zero map leaks or lock-order races.
	for i := range 32 {
		nvR, err := w.EmbedView(uintptr(0x500 + i))
		if err != nil {
			t.Fatalf("EmbedView(%d): %v", i, err)
		}
		evs := fw.FakeSurface().EmbeddedViews()
		evR := evs[len(evs)-1]

		var rwg sync.WaitGroup
		start := make(chan struct{})
		for g := range 3 {
			rwg.Add(1)
			go func(worker int) {
				defer rwg.Done()
				<-start
				for j := range 40 {
					if (j+worker)%2 == 0 {
						nvR.SetSnapshotter(func(context.Context) (image.Image, error) { return img, nil })
					} else {
						nvR.SetSnapshotter(nil)
					}
					_ = host.EmbeddedViewSnapshotter(evR)
				}
			}(g)
		}
		rwg.Add(1)
		go func() {
			defer rwg.Done()
			<-start
			_ = nvR.Close()
		}()
		close(start)
		rwg.Wait()

		if fn := host.EmbeddedViewSnapshotter(evR); fn != nil {
			t.Fatalf("view %d leaked snapshotter in viewSnapshotMap after concurrent Close()", i)
		}
	}
}

func TestWindowCaptureCompositesNativeViewFromBackgroundAndMainThread(t *testing.T) {
	var surf *rt.Surface
	attach := func(conn *content.Conn) {
		surf = rt.NewSurface(nil, 160, 120, 1)
		surf.AttachContent(conn)
	}
	w, _ := testWindow(t, WindowOptions{
		Width:   160,
		Height:  120,
		Hidden:  true,
		Content: Content{attach: attach},
	})
	if surf == nil {
		t.Fatal("expected rt.Surface attached")
	}

	nv, err := w.EmbedView(0x777)
	if err != nil {
		t.Fatalf("EmbedView: %v", err)
	}

	// Simulate an AppKit/Win32 snapshotter that dispatches work onto the main
	// thread before delivering its image (must not deadlock even when Capture
	// is invoked from the main thread!).
	var snapCalls atomic.Int32
	nv.SetSnapshotter(func(ctx context.Context) (image.Image, error) {
		snapCalls.Add(1)
		ch := make(chan image.Image, 1)
		PostOnMain(func() {
			img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
			for y := range 8 {
				for x := range 8 {
					img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 220, B: 50, A: 255})
				}
			}
			ch <- img
		})
		select {
		case out := <-ch:
			return out, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	// Commit a scene with opaque blue chrome, punched hole + NativeView at
	// (20,20,100,80), and a red overlay badge at (20,20,24,24), then step 1 frame.
	onMain(func() {
		ev := surf.ResolveEmbeddedView(nv)
		if ev == nil {
			t.Error("ResolveEmbeddedView returned nil")
			return
		}
		enc := rt.NewEncoder()
		txn := surf.BeginScene()
		txn.Gen = 1
		txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 160, 120, 1
		txn.Opaque = true
		txn.ClearColor = [4]float32{0, 0, 0.75, 1}
		txn.HasClearState = true
		txn.FullReplace = true
		txn.FullDamage = true
		enc.BeginScene(txn, true)

		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 160, H: 120}, [4]float32{}, [4]float32{0, 0.1, 0.75, 1}, 0, scene.KindRect, scene.BucketUnified)
		hole := geom.RectF{X: 20, Y: 20, W: 100, H: 80}
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Blend: scene.BlendDstIn, Opacity: 1, Bounds: hole})
		enc.PopLayer()
		enc.AddNativeView(rt.NativeViewDesc{
			NodeID:        10,
			NodeGen:       1,
			View:          ev,
			ContentBox:    hole,
			StaticOpacity: 1,
		})
		enc.FillRect(geom.RectF{X: 20, Y: 20, W: 24, H: 24}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)

		enc.CommitSegment(1, 0, 0, false, false, nil)
		enc.EndScene()
		surf.CommitScene(txn)
		if _, err := surf.StepFrame(0, time.Millisecond); err != nil {
			t.Errorf("StepFrame: %v", err)
		}
	})

	verifyCapture := func(label string, pngBytes []byte) {
		t.Helper()
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("%s: png.Decode: %v", label, err)
		}
		if b := img.Bounds(); b.Dx() != 160 || b.Dy() != 120 {
			t.Fatalf("%s: bounds = %v, want 160x120", label, b)
		}
		// Chrome outside hole is blue.
		r, g, b, a := img.At(5, 5).RGBA()
		if b>>8 < 180 || r>>8 > 10 || a>>8 != 255 {
			t.Fatalf("%s: chrome(5,5) = (%d,%d,%d,%d), want blue", label, r>>8, g>>8, b>>8, a>>8)
		}
		// Inside punched hole is green from NativeView.SetSnapshotter.
		r, g, b, a = img.At(80, 60).RGBA()
		if g>>8 < 210 || r>>8 > 10 || a>>8 != 255 {
			t.Fatalf("%s: native view(80,60) = (%d,%d,%d,%d), want green", label, r>>8, g>>8, b>>8, a>>8)
		}
		// Red floating overlay stays on top of the NativeView.
		r, g, b, a = img.At(30, 30).RGBA()
		if r>>8 < 245 || g>>8 > 10 || a>>8 != 255 {
			t.Fatalf("%s: overlay(30,30) = (%d,%d,%d,%d), want red", label, r>>8, g>>8, b>>8, a>>8)
		}
	}

	// 1. Background goroutine call to Window.Capture().
	pngBg, err := w.Capture()
	if err != nil {
		t.Fatalf("Window.Capture (bg): %v", err)
	}
	verifyCapture("bg", pngBg)

	// 2. Main-thread call to Window.Capture() with a Do()-dispatched snapshotter.
	var pngMain []byte
	var errMain error
	onMain(func() {
		pngMain, errMain = w.Capture()
	})
	if errMain != nil {
		t.Fatalf("Window.Capture (main): %v", errMain)
	}
	verifyCapture("main", pngMain)

	if snapCalls.Load() != 2 {
		t.Fatalf("snapshotter calls = %d, want 2", snapCalls.Load())
	}
}
