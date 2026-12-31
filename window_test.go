package etch

import (
	"errors"
	"image"
	"reflect"
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/sys/transfer"
)

// TestWindowIgnoreMouseEvents checks that a window made with IgnoreMouseEvents
// lets the mouse through from the start, as SetIgnoreMouseEvents(true) does later.
func TestWindowIgnoreMouseEvents(t *testing.T) {
	w, _ := testWindow(t, WindowOptions{})
	if w.IgnoresMouseEvents() {
		t.Error("a window takes the mouse by default, and says it ignores it")
	}
	w.SetIgnoreMouseEvents(true)
	if !w.IgnoresMouseEvents() {
		t.Error("IgnoresMouseEvents is false after SetIgnoreMouseEvents(true)")
	}
	w.SetIgnoreMouseEvents(false)
	if w.IgnoresMouseEvents() {
		t.Error("IgnoresMouseEvents is true after SetIgnoreMouseEvents(false)")
	}

	through, fw := testWindow(t, WindowOptions{IgnoreMouseEvents: true})
	if !fw.IgnoresMouseEvents() {
		t.Error("the backend's window made with IgnoreMouseEvents takes the mouse")
	}
	if !through.IgnoresMouseEvents() {
		t.Error("IgnoresMouseEvents is false for a window made with IgnoreMouseEvents")
	}
	through.Destroy()
	if through.IgnoresMouseEvents() {
		t.Error("a destroyed window says it ignores the mouse")
	}
}

func TestWindowDefaults(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{})
	o := fw.Opts
	if o.Width != 800 || o.Height != 600 || !o.Center || o.Title != "EtchTest" {
		t.Errorf("unexpected defaults: %+v", o)
	}
	if !o.Resizable || !o.Closable || !o.Minimizable || !o.Maximizable || !o.HasShadow || o.Opacity != 1 {
		t.Errorf("unexpected capability defaults: %+v", o)
	}
	if !w.IsVisible() {
		t.Error("window should be shown by default")
	}
	if WindowByID(w.ID()) != w {
		t.Error("WindowByID")
	}
}

// TestMinimizedWindowIsVisible holds IsVisible to what Show and Hide set across
// every backend: a minimized window is still shown, Show does not show it again,
// and Hide hides it.
func TestMinimizedWindowIsVisible(t *testing.T) {
	w, _ := testWindow(t, WindowOptions{})
	var shows, hides atomic.Int32
	w.OnShow(func() { shows.Add(1) })
	w.OnHide(func() { hides.Add(1) })
	w.Minimize()
	if !w.IsMinimized() || !w.IsVisible() {
		t.Fatalf("minimized: IsMinimized %v, IsVisible %v", w.IsMinimized(), w.IsVisible())
	}
	w.ShowInactive()
	if shows.Load() != 0 {
		t.Errorf("ShowInactive on a minimized window fired OnShow %d times", shows.Load())
	}
	w.Hide()
	if w.IsVisible() || hides.Load() != 1 {
		t.Errorf("Hide on a minimized window: IsVisible %v, OnHide %d times", w.IsVisible(), hides.Load())
	}
}

// TestFramelessWindowOptions checks floating panel appearance options: the
// vibrancy material and corner radius of a frameless window (with negative
// radii normalized to zero), and active appearance toggled by SetActiveAppearance.
func TestFramelessWindowOptions(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{Frameless: true, Transparent: true, Vibrancy: VibrancyGlassClear, CornerRadius: 16})
	if o := fw.Opts; o.Vibrancy != "glass-clear" || o.CornerRadius != 16 {
		t.Errorf("vibrancy %q, radius %d", o.Vibrancy, o.CornerRadius)
	}
	if fw.ActiveAppearance() {
		t.Error("drawn as active before setActiveAppearance")
	}
	w.setActiveAppearance(true)
	if !fw.ActiveAppearance() {
		t.Error("setActiveAppearance(true) did not reach the backend")
	}
	_, fw = testWindow(t, WindowOptions{Frameless: true, CornerRadius: -4})
	if o := fw.Opts; o.CornerRadius != 0 {
		t.Errorf("radius %d; want none", o.CornerRadius)
	}
}

// TestWindowCornerRadius verifies that a frameless window reports its configured
// CornerRadius while a titled window reports whatever radius the OS provides.
func TestWindowCornerRadius(t *testing.T) {
	rounded, _ := testWindow(t, WindowOptions{Frameless: true, CornerRadius: 12})
	if r := rounded.CornerRadius(); r != 12 {
		t.Errorf("frameless with CornerRadius 12: %v", r)
	}
	titled, fw := testWindow(t, WindowOptions{TitleBarStyle: TitleBarHiddenInset})
	if r := titled.CornerRadius(); r != 0 {
		t.Errorf("titled, before the system said: %v", r)
	}
	onMain(func() { fw.SetCornerRadius(26) })
	if r := titled.CornerRadius(); r != 26 {
		t.Errorf("titled, the system's 26: %v", r)
	}
}

// TestPanelOptions gives a panel's backend a window above others, out of the
// taskbar, that cannot minimize, maximize or go full screen.
func TestPanelOptions(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{Panel: true})
	o := fw.Opts
	if !w.IsPanel() || !o.Panel || o.Level != driver.LevelFloating || !o.SkipTaskbar || o.Minimizable || o.Maximizable || o.Fullscreenable {
		t.Errorf("panel: IsPanel %v, options %+v", w.IsPanel(), o)
	}
	if o.Focus != driver.FocusDefault || !o.Resizable || !o.Closable {
		t.Errorf("a panel lost abilities it keeps: %+v", o)
	}
	wStatus, fwStatus := testWindow(t, WindowOptions{Panel: true, Level: LevelStatus, Focus: FocusOnDemand})
	if fwStatus.Opts.Level != driver.LevelStatus || wStatus.Level() != LevelStatus {
		t.Errorf("status panel level = %v / %v, want LevelStatus", fwStatus.Opts.Level, wStatus.Level())
	}
	if fwStatus.Opts.Focus != driver.FocusOnDemand {
		t.Errorf("status panel focus = %v, want FocusOnDemand", fwStatus.Opts.Focus)
	}
	if wStatus.IsFocused() {
		t.Error("FocusOnDemand window must not be focused on initial Show")
	}
	wStatus.Focus()
	if !wStatus.IsFocused() {
		t.Error("FocusOnDemand window must take focus on explicit Focus()")
	}
	wNever, fwNever := testWindow(t, WindowOptions{Panel: true, Focus: FocusNever})
	if fwNever.Opts.Focus != driver.FocusNever || wNever.IsFocused() {
		t.Errorf("FocusNever window: opt=%v focused=%v", fwNever.Opts.Focus, wNever.IsFocused())
	}
	wNever.Focus()
	if wNever.IsFocused() {
		t.Error("FocusNever window must never take focus")
	}
	w, fw = testWindow(t, WindowOptions{})
	if w.IsPanel() || fw.Opts.Panel {
		t.Error("a window without Panel is a panel")
	}
}

// TestInputRegion passes a transparent window's hit-testable region to the
// backend as an isolated copy without empty rectangles, keeping nil (whole
// window) distinct from an empty slice (click-through everywhere).
func TestInputRegion(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{Frameless: true, Transparent: true, Level: LevelFloating})
	region := func() []driver.Rect {
		return onMainValue(func() []driver.Rect { return fw.InputRegion })
	}
	if region() != nil {
		t.Fatalf("a new window has region %v", region())
	}
	rects := []Rectangle{{X: 10, Y: 80, Width: 120, Height: 140}, {X: 0, Y: 0, Width: 0, Height: 40}, {X: 5, Y: 5, Width: 160, Height: -1}, {X: 0, Y: 0, Width: 200, Height: 60}}
	w.SetInputRegion(rects)
	rects[0].X = 99 // the caller's slice is its own
	if got, want := region(), []driver.Rect{{X: 10, Y: 80, Width: 120, Height: 140}, {X: 0, Y: 0, Width: 200, Height: 60}}; !reflect.DeepEqual(got, want) {
		t.Errorf("region %v, want %v", got, want)
	}
	w.SetInputRegion([]Rectangle{{Width: 0, Height: 10}})
	if got := region(); got == nil || len(got) != 0 {
		t.Errorf("region %#v, want an empty one", got)
	}
	w.SetInputRegion(nil)
	if got := region(); got != nil {
		t.Errorf("region %v, want nil", got)
	}
}

func TestWindowPosition(t *testing.T) {
	_, fw := testWindow(t, WindowOptions{Position: &Point{}})
	if o := fw.Opts; o.X != 0 || o.Y != 0 || o.Center {
		t.Errorf("at %d,%d, centered %v; want 0,0 as given", o.X, o.Y, o.Center)
	}
	_, fw = testWindow(t, WindowOptions{Position: &Point{X: 30, Y: 40}})
	if o := fw.Opts; o.X != 30 || o.Y != 40 || o.Center {
		t.Errorf("at %d,%d, centered %v; want 30,40", o.X, o.Y, o.Center)
	}
	_, fw = testWindow(t, WindowOptions{})
	if o := fw.Opts; !o.Center {
		t.Error("the zero value is not centered")
	}
}

func TestWindowOptions(t *testing.T) {
	parent, _ := testWindow(t, WindowOptions{})
	_, fw := testWindow(t, WindowOptions{
		Title: "Custom", Width: 300, Height: 200, Position: &Point{X: 10, Y: 20},
		Hidden: true, DisableResize: true, BackgroundColor: "#11223380",
		Opacity: new(0.0),
		Parent:  parent,
	})
	o := fw.Opts
	if o.Title != "Custom" || o.Width != 300 || o.Center || o.Resizable || o.Opacity != 0 {
		t.Errorf("options not applied: %+v", o)
	}
	if c := o.BackgroundColor; c == nil || *c != (driver.Color{R: 0x11, G: 0x22, B: 0x33, A: 0x80}) {
		t.Errorf("background color: %v", c)
	}
	if o.Parent == nil {
		t.Error("parent not passed")
	}
	if fw.IsVisible() {
		t.Error("hidden window was shown")
	}
}

func TestConsumeActivationClickOption(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		_, fw := testWindow(t, WindowOptions{ConsumeActivationClick: enabled})
		if fw.Opts.ConsumeActivationClick != enabled {
			t.Errorf("ConsumeActivationClick = %v, want %v", fw.Opts.ConsumeActivationClick, enabled)
		}
	}
}

func TestCloseCanBePrevented(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{})
	var allow atomic.Bool
	var closed atomic.Int32
	w.OnClose(func(e *CloseEvent) {
		if e.Window != w {
			t.Error("wrong window in CloseEvent")
		}
		if !allow.Load() {
			e.PreventDefault()
		}
	})
	w.OnClosed(func() { closed.Add(1) })

	w.Close()
	if w.IsDestroyed() || fw.IsClosed() {
		t.Fatal("close was not prevented")
	}
	if onMainValue(fw.UserClose) {
		t.Fatal("user close was not prevented")
	}
	allow.Store(true)
	w.Close()
	if !w.IsDestroyed() || !fw.IsClosed() || closed.Load() != 1 {
		t.Fatalf("window not closed: destroyed=%v closed=%v events=%d", w.IsDestroyed(), fw.IsClosed(), closed.Load())
	}
	for _, x := range Windows() {
		if x == w {
			t.Error("closed window still listed")
		}
	}
	// Methods on destroyed windows are no-ops.
	w.SetTitle("ignored")
	if w.Title() != "" || w.IsVisible() {
		t.Error("destroyed window should report zero values")
	}
}

func TestDestroyClosesChildren(t *testing.T) {
	parent, _ := testWindow(t, WindowOptions{})
	child, _ := testWindow(t, WindowOptions{Parent: parent})
	parent.Destroy()
	if !child.IsDestroyed() {
		t.Error("child window survived its parent")
	}
}

func TestWindowAllClosedOnce(t *testing.T) {
	if n := len(Windows()); n != 0 {
		t.Skipf("%d windows are open", n)
	}
	var count atomic.Int32
	off := App.OnWindowAllClosed(func() { count.Add(1) })
	defer off()
	parent, err := NewWindow(WindowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	child, err := NewWindow(WindowOptions{Parent: parent})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewWindow(WindowOptions{Parent: child}); err != nil {
		t.Fatal(err)
	}
	parent.Close()
	onMain(func() {})
	if n := len(Windows()); n != 0 {
		t.Fatalf("%d windows left", n)
	}
	if n := count.Load(); n != 1 {
		t.Errorf("OnWindowAllClosed fired %d times", n)
	}
}

// TestWindowOnMove checks that the window is told when it was moved, and
// that a listener turned off is not told again.
func TestWindowOnMove(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{})
	moves := 0
	off := w.OnMove(func() { moves++ })
	onMain(func() { fw.H.Moved() })
	if moves != 1 {
		t.Errorf("OnMove ran %d times, want 1", moves)
	}
	off()
	onMain(func() { fw.H.Moved() })
	if moves != 1 {
		t.Errorf("the listener turned off was told of the move again: %d times", moves)
	}
}

func TestStartDataDragInvalidPreviewAndSentinelErrors(t *testing.T) {
	if !errors.Is(host.ErrLoopStopped, ErrLoopStopped) {
		t.Fatal("ErrLoopStopped does not match host.ErrLoopStopped")
	}
	if !errors.Is(driver.ErrUnsupported, ErrUnsupported) {
		t.Fatal("ErrUnsupported does not match driver.ErrUnsupported")
	}
	w, _ := testWindow(t, WindowOptions{})
	emptyImg := image.NewRGBA(image.Rect(0, 0, 0, 0))
	if err := w.StartDataDrag(transfer.TextData("hi"), transfer.DragOptions{Preview: emptyImg}); err == nil {
		t.Fatal("expected error for 0x0 drag preview")
	}
	hugeImg := image.NewRGBA(image.Rect(0, 0, 4097, 1))
	if err := w.StartDataDrag(transfer.TextData("hi"), transfer.DragOptions{Preview: hugeImg}); err == nil {
		t.Fatal("expected error for oversized drag preview")
	}
}
