package windows

import (
	"errors"
	"testing"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/sys/input"
)

type testWinDelegate struct {
	boundsCalls int
	visualDev   uintptr
	visualPtr   uintptr
	mouseCalls  int
	focused     bool
	tabCalls    []bool
	dragEntered bool
}

func (d *testWinDelegate) SetBounds(int32, int32, int32, int32, int, bool) { d.boundsCalls++ }
func (d *testWinDelegate) OnVisualChanged(dev, vis uintptr)                { d.visualDev, d.visualPtr = dev, vis }
func (d *testWinDelegate) OnMouse(uint32, uint16, uint32, int32, int32) bool {
	d.mouseCalls++
	return true
}
func (d *testWinDelegate) Cursor() (uintptr, bool) { return 0x42, true }
func (d *testWinDelegate) Focus()                  { d.focused = true }
func (d *testWinDelegate) TabInto(back bool)       { d.focused = true; d.tabCalls = append(d.tabCalls, back) }
func (d *testWinDelegate) IsFocused() bool         { return d.focused }
func (d *testWinDelegate) DragEnter(uintptr, uint32, int32, int32, *uint32) bool {
	d.dragEntered = true
	return true
}
func (d *testWinDelegate) DragOver(uint32, int32, int32, *uint32) bool      { return true }
func (d *testWinDelegate) DragLeave()                                       { d.dragEntered = false }
func (d *testWinDelegate) Drop(uintptr, uint32, int32, int32, *uint32) bool { return true }

func TestEmbeddedViewHandlesAndDelegate(t *testing.T) {
	if ctx, ok := EmbeddedViewHandles(nil); ok || ctx != (EmbeddedViewContext{}) {
		t.Fatalf("EmbeddedViewHandles(nil) = (%+v, %v), want zero/false", ctx, ok)
	}
	if _, err := SetEmbeddedViewDelegate(nil, nil); !errors.Is(err, etch.ErrWindowClosed) {
		t.Fatalf("SetEmbeddedViewDelegate(nil) err = %v, want ErrWindowClosed", err)
	}

	var events []driver.SurfaceEvent
	ct := host.MakeContent(func(conn *content.Conn) {
		conn.Event = func(ev driver.SurfaceEvent) driver.EventOutcome {
			events = append(events, ev)
			return driver.OutcomeHandled
		}
	}).(etch.Content)
	w, fw := testWindow(t, etch.WindowOptions{Hidden: true, Content: ct})
	fs := fw.FakeSurface()

	nv, err := w.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView(0): %v", err)
	}
	evs := fs.EmbeddedViews()
	if len(evs) != 1 {
		t.Fatalf("EmbeddedViews len = %d, want 1", len(evs))
	}

	evs[0].SetHandles(driver.EmbeddedViewHandles{
		SurfaceHWND: 0x1001,
		WindowHWND:  0x1002,
		DCompDevice: 0x1003,
		Visual:      0x1004,
	})
	ctx, ok := EmbeddedViewHandles(nv)
	if !ok || ctx.SurfaceHWND != 0x1001 || ctx.WindowHWND != 0x1002 || ctx.DCompDevice != 0x1003 || ctx.Visual != 0x1004 {
		t.Fatalf("EmbeddedViewHandles = (%+v, %v)", ctx, ok)
	}

	// Attach delegate and exercise both directions.
	del := &testWinDelegate{}
	vh, err := SetEmbeddedViewDelegate(nv, del)
	if err != nil || vh == nil {
		t.Fatalf("SetEmbeddedViewDelegate: vh=%v err=%v", vh, err)
	}

	nv.Focus()
	if !del.focused {
		t.Fatal("Focus did not reach EmbeddedViewDelegate")
	}
	if d := evs[0].Delegate(); d == nil {
		t.Fatal("expected non-nil driver delegate")
	} else {
		d.SetBounds(0, 0, 100, 80, 96, true)
		d.OnVisualChanged(0x2001, 0x2002)
		if !d.OnMouse(0x201, 0, 0, 10, 20) {
			t.Fatal("OnMouse returned false")
		}
		if cur, has := d.Cursor(); !has || cur != 0x42 {
			t.Fatalf("Cursor = (%#x, %v), want (0x42, true)", cur, has)
		}
		var eff uint32
		if !d.DragEnter(0, 0, 1, 2, &eff) || !del.dragEntered {
			t.Fatal("DragEnter not forwarded")
		}
		d.DragLeave()
		if del.dragEntered {
			t.Fatal("DragLeave not forwarded")
		}
	}
	if del.boundsCalls != 1 || del.visualDev != 0x2001 || del.visualPtr != 0x2002 || del.mouseCalls != 1 {
		t.Fatalf("unexpected delegate state: %+v", del)
	}

	// Host callbacks -> SurfaceEvents.
	vh.NotifyCursorChanged()
	if evs[0].CursorNotified() != 1 {
		t.Fatalf("CursorNotified = %d, want 1", evs[0].CursorNotified())
	}
	vh.TabOut(true)
	vh.UnhandledKey(input.KeyK, input.KeyK, input.CodeKeyK, input.ModCtrl, false)
	if len(events) < 2 {
		t.Fatalf("expected >= 2 events from ViewInputHost, got %+v", events)
	}
	last2 := events[len(events)-2:]
	if last2[0].Kind != driver.ViewTabOut || last2[0].Mods != input.ModShift {
		t.Fatalf("unexpected ViewTabOut event: %+v", last2[0])
	}
	if last2[1].Kind != driver.ViewKey || last2[1].Key != input.KeyK || last2[1].Code != input.CodeKeyK || last2[1].Mods != input.ModCtrl {
		t.Fatalf("unexpected ViewKey event: %+v", last2[1])
	}

	// Detach delegate cleanly with nil.
	if _, err := SetEmbeddedViewDelegate(nv, nil); err != nil {
		t.Fatalf("SetEmbeddedViewDelegate(nil): %v", err)
	}
	if evs[0].Delegate() != nil {
		t.Fatal("expected nil driver delegate after detach")
	}

	// Destroyed view returns ErrWindowClosed / false.
	nv.Destroy()
	if ctx, ok := EmbeddedViewHandles(nv); ok || ctx != (EmbeddedViewContext{}) {
		t.Fatalf("destroyed EmbeddedViewHandles = (%+v, %v), want zero/false", ctx, ok)
	}
	if _, err := SetEmbeddedViewDelegate(nv, del); !errors.Is(err, etch.ErrWindowClosed) {
		t.Fatalf("destroyed SetEmbeddedViewDelegate err = %v, want ErrWindowClosed", err)
	}
}
