package etch

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/testutil"
)

func TestWindowState(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, windowStateFile)
	prevAppPath := host.AppPath
	host.AppPath = func(string) (string, error) { return dir, nil }
	delay := windowStateDelay
	windowStateDelay = 20 * time.Millisecond
	forget := func() {
		windowStates.loaded, windowStates.byKey, windowStates.dirty, windowStates.cleared = false, nil, false, false
	}
	onMain(forget)
	// A new process: the states are written as when the app quits, and read
	// again.
	relaunch := func() { onMain(func() { saveWindowStates(); forget() }) }
	// Runs once the test's windows closed and wrote their states in dir.
	t.Cleanup(func() {
		onMain(forget)
		host.AppPath = prevAppPath
		windowStateDelay = delay
	})
	saved := func() map[string]WindowState {
		t.Helper()
		var m map[string]WindowState
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	captured := func(key string, want WindowState) {
		t.Helper()
		var got WindowState
		if !testutil.Poll(func() bool {
			got = onMainValue(func() WindowState { return windowStates.byKey[key] })
			return got == want
		}) {
			t.Fatalf("%s captured as %+v, want %+v", key, got, want)
		}
	}

	// Nothing saved: the options apply. The window is remembered once it
	// settled, and written when it closes.
	w, fw := testWindow(t, WindowOptions{StateKey: "main", Position: &Point{X: 100, Y: 120}, Width: 700, Height: 500})
	if o := fw.Opts; o.X != 100 || o.Y != 120 || o.Width != 700 || o.Maximized {
		t.Errorf("first window options = %+v", o)
	}
	onMain(func() { fw.SetBounds(driver.Rect{X: 200, Y: 150, Width: 800, Height: 600}) })
	captured("main", WindowState{X: 200, Y: 150, Width: 800, Height: 600})
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("states written before a window closed: %v", err)
	}
	// Maximized, it keeps its normal bounds.
	onMain(func() {
		fw.Maximize()
		fw.SetBounds(driver.Rect{Y: 25, Width: 1440, Height: 875})
	})
	w.Destroy()
	if got, want := saved()["main"], (WindowState{X: 200, Y: 150, Width: 800, Height: 600, Maximized: true}); got != want {
		t.Errorf("saved %+v, want %+v", got, want)
	}

	// The next launch gets it back.
	relaunch()
	_, fw = testWindow(t, WindowOptions{StateKey: "main", Width: 400, Height: 300, UseContentSize: true})
	if o := fw.Opts; o.X != 200 || o.Y != 150 || o.Width != 800 || o.Height != 600 || !o.Maximized || o.Center || o.UseContentSize {
		t.Errorf("restored options = %+v", o)
	}

	// Off every display: centered, with its size as far as it fits.
	onMain(func() { windowStates.byKey["gone"] = WindowState{X: 5000, Y: 100, Width: 2000, Height: 700} })
	_, fw = testWindow(t, WindowOptions{StateKey: "gone"})
	if o := fw.Opts; !o.Center || o.Width != 1440 || o.Height != 700 {
		t.Errorf("off screen options = %+v", o)
	}

	// Created maximized, the requested bounds are its normal ones.
	testWindow(t, WindowOptions{StateKey: "max", Maximized: true, Width: 1000, Height: 700})
	if got, want := onMainValue(func() WindowState { return windowStates.byKey["max"] }), (WindowState{X: 220, Y: 112, Width: 1000, Height: 700, Maximized: true}); got != want {
		t.Errorf("maximized at creation: %+v, want %+v", got, want)
	}

	// A damaged file is ignored.
	relaunch()
	if err := os.WriteFile(file, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, fw = testWindow(t, WindowOptions{StateKey: "main", Position: &Point{X: 10, Y: 30}})
	if o := fw.Opts; o.X != 10 || o.Y != 30 || o.Maximized {
		t.Errorf("options with a damaged file = %+v", o)
	}

	// A save that fails, as when Windows cannot replace a file that another
	// program has open, keeps the states for the next one.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o755); err != nil { // replace over target directory fails
		t.Fatal(err)
	}
	want := WindowState{X: 1, Y: 2, Width: 300, Height: 200}
	kept := onMainValue(func() bool {
		windowStates.byKey["failed"] = want
		windowStates.dirty = true
		saveWindowStates()
		return windowStates.dirty
	})
	if !kept {
		t.Error("a failed save drops the states")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	onMain(saveWindowStates)
	if got := saved()["failed"]; got != want {
		t.Errorf("saved %+v after a failed save, want %+v", got, want)
	}
}

// memoryStates is a WindowStateStore in memory, such as an app's database.
// Main thread only.
type memoryStates struct {
	loads  int
	states map[string]WindowState
	err    error
}

func (m *memoryStates) LoadWindowStates() (map[string]WindowState, error) {
	m.loads++
	return maps.Clone(m.states), nil
}

func (m *memoryStates) SaveWindowStates(states map[string]WindowState) error {
	if m.err != nil {
		return m.err
	}
	m.states = states
	return nil
}

func TestWindowStateStore(t *testing.T) {
	dir := t.TempDir()
	prevAppPath := host.AppPath
	host.AppPath = func(string) (string, error) { return dir, nil }
	forget := func() {
		windowStates.loaded, windowStates.byKey, windowStates.dirty, windowStates.cleared = false, nil, false, false
	}
	onMain(forget)
	store := &memoryStates{states: map[string]WindowState{"main": {X: 30, Y: 40, Width: 640, Height: 480, Maximized: true}}}
	App.SetWindowStateStore(store)
	// Runs once the test's windows closed and saved their states.
	t.Cleanup(func() {
		onMain(forget)
		App.SetWindowStateStore(nil)
		host.AppPath = prevAppPath
		if _, err := os.Stat(filepath.Join(dir, windowStateFile)); !os.IsNotExist(err) {
			t.Errorf("%s written with a store: %v", windowStateFile, err)
		}
	})

	// The store's states apply, loaded once.
	_, fw := testWindow(t, WindowOptions{StateKey: "main", Width: 400, Height: 300})
	if o := fw.Opts; o.X != 30 || o.Y != 40 || o.Width != 640 || o.Height != 480 || !o.Maximized || o.Center {
		t.Errorf("restored options = %+v", o)
	}
	w, _ := testWindow(t, WindowOptions{StateKey: "other", Position: &Point{X: 10, Y: 20}, Width: 500, Height: 400})
	if loads := onMainValue(func() int { return store.loads }); loads != 1 {
		t.Errorf("states loaded %d times, want once", loads)
	}

	// A closing window saves all of them.
	w.Destroy()
	saved := onMainValue(func() map[string]WindowState { return store.states })
	if got, want := saved["other"], (WindowState{X: 10, Y: 20, Width: 500, Height: 400}); got != want {
		t.Errorf("saved %+v, want %+v", got, want)
	}
	if _, ok := saved["main"]; !ok {
		t.Errorf("saved %v without main", saved)
	}
	// The store may keep them.
	onMain(func() { windowStates.byKey["later"] = WindowState{Width: 1, Height: 1} })
	if _, ok := saved["later"]; ok {
		t.Error("the saved states change with the windows'")
	}

	// A save that fails keeps the states for the next one.
	want := WindowState{X: 1, Y: 2, Width: 300, Height: 200}
	kept := onMainValue(func() bool {
		store.err = errors.New("database is locked")
		windowStates.byKey["failed"] = want
		windowStates.dirty = true
		saveWindowStates()
		store.err = nil
		return windowStates.dirty
	})
	if !kept {
		t.Error("a failed save drops the states")
	}
	onMain(saveWindowStates)
	if got := onMainValue(func() WindowState { return store.states["failed"] }); got != want {
		t.Errorf("saved %+v after a failed save, want %+v", got, want)
	}
}

// TestClearWindowStates: ClearWindowStates empties the store, and no
// window saves its state again in the run, as one that moves and closes
// after it, the quit's last save, or one created then with options
// that would capture a state.
func TestClearWindowStates(t *testing.T) {
	forget := func() {
		windowStates.loaded, windowStates.byKey, windowStates.dirty, windowStates.cleared = false, nil, false, false
	}
	onMain(forget)
	store := &memoryStates{states: map[string]WindowState{"main": {X: 30, Y: 40, Width: 640, Height: 480}, "other": {Width: 300, Height: 200}}}
	App.SetWindowStateStore(store)
	t.Cleanup(func() {
		onMain(forget)
		App.SetWindowStateStore(nil)
	})
	saved := func() map[string]WindowState {
		return onMainValue(func() map[string]WindowState { return store.states })
	}

	w, fw := testWindow(t, WindowOptions{StateKey: "main", Width: 400, Height: 300})
	if o := fw.Opts; o.X != 30 || o.Width != 640 {
		t.Fatalf("restored options = %+v", o)
	}
	// A failed save is tried again by the next one.
	onMain(func() { store.err = errors.New("database is locked") })
	if err := App.ClearWindowStates(); err == nil || len(saved()) != 2 {
		t.Fatalf("ClearWindowStates with a failing store = %v, saved %v", err, saved())
	}
	onMain(func() { store.err = nil })

	onMain(func() {
		fw.SetBounds(driver.Rect{X: 200, Y: 150, Width: 800, Height: 600})
		w.captureState() // as once the move settled
	})
	w.Destroy()
	if s := saved(); len(s) != 0 {
		t.Errorf("saved %v after ClearWindowStates", s)
	}
	_, fw = testWindow(t, WindowOptions{StateKey: "other", Maximized: true, Position: &Point{X: 5, Y: 6}, Width: 500, Height: 400})
	if o := fw.Opts; o.Width != 500 || o.Height != 400 || o.X != 5 {
		t.Errorf("a window created after ClearWindowStates got %+v, want its options", o)
	}
	onMain(saveWindowStates) // as when the app quits
	if s := saved(); len(s) != 0 {
		t.Errorf("the quit saved %v after ClearWindowStates", s)
	}
	if loads := onMainValue(func() int { return store.loads }); loads != 1 {
		t.Errorf("states loaded %d times", loads)
	}
}

// TestClearWindowStatesOnQuit: states cleared in OnBeforeQuit stay
// cleared, while the windows close and the app finishes after it.
func TestClearWindowStatesOnQuit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "ETCH_TEST_CLEAR_WINDOW_STATES="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, windowStateFile))
	if err != nil {
		t.Fatal(err)
	}
	var states map[string]WindowState
	if err := json.Unmarshal(data, &states); err != nil || len(states) != 0 {
		t.Errorf("%s after the quit: %s (%v)", windowStateFile, data, err)
	}
}

// clearWindowStatesOnQuit is a helper process for
// TestClearWindowStatesOnQuit: with a window whose state was saved in
// dir, it quits, clearing the states in OnBeforeQuit.
func clearWindowStatesOnQuit(dir string) {
	host.AppPath = func(string) (string, error) { return dir, nil }
	App.WhenReady(func() {
		w, err := NewWindow(WindowOptions{StateKey: "main", Position: &Point{X: 10, Y: 20}, Width: 500, Height: 400})
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		w.closeState()
		if _, err := os.Stat(filepath.Join(dir, windowStateFile)); err != nil {
			fmt.Println("not saved:", err)
			os.Exit(1)
		}
		App.OnBeforeQuit(func(*QuitEvent) {
			if err := App.ClearWindowStates(); err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
		})
		App.Quit()
	})
	if err := App.Run(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	os.Exit(0)
}

// pixelScreen, pixelBackend and pixelWindow stand for a backend that
// places windows in pixels, as Windows does.
type pixelScreen struct {
	driver.Screen
	displays []driver.Display
}

func (s pixelScreen) Displays() []driver.Display { return s.displays }

type pixelBackend struct {
	driver.Backend
	displays []driver.Display
	accept   bool
	pixels   driver.Rect // what RestoreWindowState was given
}

func (b *pixelBackend) Screen() driver.Screen { return pixelScreen{displays: b.displays} }

func (b *pixelBackend) RestoreWindowState(o *driver.WindowOptions, pixels driver.Rect) bool {
	b.pixels = pixels
	if !b.accept || pixels.Width <= 0 {
		return false
	}
	o.StateBounds, o.Center = &pixels, false
	return true
}

type pixelWindow struct {
	driver.Window
	bounds, pixels                   driver.Rect
	maximized, fullScreen, minimized bool
}

func (w *pixelWindow) Bounds() driver.Rect            { return w.bounds }
func (w *pixelWindow) WindowStateBounds() driver.Rect { return w.pixels }
func (w *pixelWindow) IsMaximized() bool              { return w.maximized }
func (w *pixelWindow) IsFullScreen() bool             { return w.fullScreen }
func (w *pixelWindow) IsMinimized() bool              { return w.minimized }

// TestWindowStatePixels restores a state's pixels, read back from JSON,
// through a backend that places windows in pixels, whatever its DIPs.
func TestWindowStatePixels(t *testing.T) {
	data, err := json.Marshal(WindowState{X: 2286, Y: 57, Width: 900, Height: 600, Maximized: true, PixelX: 4000, PixelY: 100, PixelWidth: 1575, PixelHeight: 1050})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"x":2286,"y":57,"width":900,"height":600,"maximized":true,"pixelX":4000,"pixelY":100,"pixelWidth":1575,"pixelHeight":1050}`; string(data) != want {
		t.Errorf("JSON = %s, want %s", data, want)
	}
	var st WindowState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	b := &pixelBackend{accept: true, displays: []driver.Display{{Primary: true, WorkArea: driver.Rect{Width: 1920, Height: 1040}, ScaleFactor: 2}}}
	p := &driver.WindowOptions{Width: 1180, Height: 780, Center: true, UseContentSize: true}
	restoreWindowStateFrom(st, p, b)
	want := driver.Rect{X: 4000, Y: 100, Width: 1575, Height: 1050}
	if b.pixels != want || p.StateBounds == nil || *p.StateBounds != want {
		t.Fatalf("pixels = %+v, StateBounds = %+v, want %+v", b.pixels, p.StateBounds, want)
	}
	if p.Center || p.UseContentSize || !p.Maximized || p.Width != 900 || p.Height != 600 {
		t.Errorf("restored options = %+v", *p)
	}
}

// TestWindowStateWithoutPixels takes the DIPs of a state without pixels
// only where every display has the same scale, and centers the window
// whose pixels show on no display.
func TestWindowStateWithoutPixels(t *testing.T) {
	primary := driver.Display{Primary: true, WorkArea: driver.Rect{Width: 1920, Height: 1040}, ScaleFactor: 2}
	tests := []struct {
		name     string
		pixels   driver.Rect
		displays []driver.Display
		want     driver.WindowOptions
	}{
		{
			name:     "same scale",
			displays: []driver.Display{{Primary: true, WorkArea: driver.Rect{Width: 3840, Height: 2080}, ScaleFactor: 2}},
			want:     driver.WindowOptions{X: 100, Y: 100, Width: 2200, Height: 1200, FullScreen: true},
		},
		{
			name:     "different scales",
			displays: []driver.Display{primary, {WorkArea: driver.Rect{X: 1920, Width: 1280, Height: 720}, ScaleFactor: 1.25}},
			want:     driver.WindowOptions{Center: true, Width: 1920, Height: 1040, FullScreen: true},
		},
		{
			name:     "disconnected display",
			pixels:   driver.Rect{X: 8000, Y: 100, Width: 2200, Height: 1200},
			displays: []driver.Display{primary},
			want:     driver.WindowOptions{Center: true, Width: 1920, Height: 1040, FullScreen: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := WindowState{X: 100, Y: 100, Width: 2200, Height: 1200, FullScreen: true,
				PixelX: tt.pixels.X, PixelY: tt.pixels.Y, PixelWidth: tt.pixels.Width, PixelHeight: tt.pixels.Height}
			p := &driver.WindowOptions{}
			restoreWindowStateFrom(st, p, &pixelBackend{displays: tt.displays})
			if !reflect.DeepEqual(*p, tt.want) {
				t.Errorf("restored options = %+v, want %+v", *p, tt.want)
			}
		})
	}
	if !sameScale(nil) {
		t.Error("sameScale(nil) = false")
	}
}

// dipBackend places windows in DIPs, as macOS and Linux do.
type dipBackend struct {
	driver.Backend
	displays []driver.Display
}

func (b *dipBackend) Screen() driver.Screen { return pixelScreen{displays: b.displays} }

// TestWindowStateFitsDisplay fits a restored window to the work area of
// the display with the most of it (#2439): saved on a display that is no
// longer there, part of it on the built-in one, it would be taller than
// that one, with its title bar under the menu bar.
func TestWindowStateFitsDisplay(t *testing.T) {
	// A 1800 × 1125 built-in display with a notch, its menu bar 38 tall.
	builtIn := driver.Display{Primary: true, Bounds: driver.Rect{Width: 1800, Height: 1125}, WorkArea: driver.Rect{Y: 38, Width: 1800, Height: 1087}, ScaleFactor: 2}
	right := driver.Display{Bounds: driver.Rect{X: 1800, Width: 2560, Height: 1440}, WorkArea: driver.Rect{X: 1800, Y: 25, Width: 2560, Height: 1415}, ScaleFactor: 2}
	tests := []struct {
		name     string
		saved    Rectangle
		displays []driver.Display
		want     driver.Rect
	}{
		{
			name:  "external display gone",
			saved: Rectangle{-790, 266, 1296, 1410}, displays: []driver.Display{builtIn},
			want: driver.Rect{X: -790, Y: 38, Width: 1296, Height: 1087},
		},
		{
			name:  "title bar under the menu bar",
			saved: Rectangle{108, 30, 1543, 1095}, displays: []driver.Display{builtIn},
			want: driver.Rect{X: 108, Y: 38, Width: 1543, Height: 1087},
		},
		{
			name:  "wider and taller than the display",
			saved: Rectangle{-300, 0, 2400, 1300}, displays: []driver.Display{builtIn},
			want: driver.Rect{X: 0, Y: 38, Width: 1800, Height: 1087},
		},
		{
			name:  "fits: stays where it was",
			saved: Rectangle{200, 150, 800, 600}, displays: []driver.Display{builtIn, right},
			want: driver.Rect{X: 200, Y: 150, Width: 800, Height: 600},
		},
		{
			name:  "left partly off a side",
			saved: Rectangle{1500, 900, 800, 600}, displays: []driver.Display{builtIn},
			want: driver.Rect{X: 1500, Y: 900, Width: 800, Height: 600},
		},
		{
			name:  "on the larger display",
			saved: Rectangle{1900, 100, 2000, 1300}, displays: []driver.Display{builtIn, right},
			want: driver.Rect{X: 1900, Y: 100, Width: 2000, Height: 1300},
		},
		{
			name:  "fitted to the display with the most of it",
			saved: Rectangle{1700, 10, 2000, 1500}, displays: []driver.Display{builtIn, right},
			want: driver.Rect{X: 1700, Y: 25, Width: 2000, Height: 1415},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.saved
			p := &driver.WindowOptions{Center: true}
			restoreWindowStateFrom(WindowState{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height, FullScreen: true}, p, &dipBackend{displays: tt.displays})
			want := driver.WindowOptions{X: tt.want.X, Y: tt.want.Y, Width: tt.want.Width, Height: tt.want.Height, FullScreen: true}
			if !reflect.DeepEqual(*p, want) {
				t.Errorf("restored options = %+v, want %+v", *p, want)
			}
		})
	}
}

// TestWindowStatePixelCapture captures a window's DIPs and pixels
// together, and keeps both while the window is maximized, full screen or
// minimized, or the system gives no pixels.
func TestWindowStatePixelCapture(t *testing.T) {
	n := &pixelWindow{
		bounds: driver.Rect{X: 2286, Y: 57, Width: 900, Height: 600},
		pixels: driver.Rect{X: 4001, Y: 101, Width: 1575, Height: 1050},
	}
	saved := captureWindowState(WindowState{}, n)
	want := WindowState{X: 2286, Y: 57, Width: 900, Height: 600, PixelX: 4001, PixelY: 101, PixelWidth: 1575, PixelHeight: 1050}
	if saved != want {
		t.Fatalf("captured %+v, want %+v", saved, want)
	}
	n.bounds, n.pixels = driver.Rect{Width: 1920, Height: 1040}, driver.Rect{Width: 3840, Height: 2080}
	for _, state := range []string{"maximized", "full screen", "minimized"} {
		n.maximized, n.fullScreen, n.minimized = state == "maximized", state == "full screen", state == "minimized"
		st := captureWindowState(saved, n)
		st.Maximized, st.FullScreen = false, false
		if st != saved {
			t.Errorf("%s: captured %+v, want the normal bounds %+v", state, st, saved)
		}
	}
	n.maximized, n.fullScreen, n.minimized = false, false, false
	n.pixels = driver.Rect{}
	if st := captureWindowState(saved, n); st != saved {
		t.Errorf("without pixels: captured %+v, want %+v", st, saved)
	}
}

func TestWindowExtras(t *testing.T) {
	w, fw := testWindow(t, WindowOptions{SkipTaskbar: true, AutoHideMenuBar: true})
	if !fw.Opts.SkipTaskbar {
		t.Error("SkipTaskbar option not passed")
	}
	if !fw.Opts.AutoHideMenu {
		t.Error("AutoHideMenuBar option not passed")
	}
	for _, c := range []struct {
		p     ProgressBar
		state string
		value float64
	}{
		{ProgressBar{Value: 0.25}, "normal", 0.25},
		{ProgressBar{State: ProgressNormal}, "normal", 0},
		{ProgressBar{State: ProgressError, Value: 2}, "error", 1},
		{ProgressBar{State: ProgressIndeterminate}, "indeterminate", 0},
		{ProgressBar{Value: -1}, "", 0},
		{ProgressBar{}, "", 0},
	} {
		w.SetProgressBar(c.p)
		if st, v := onMainValue(func() string { return fw.Progress }), onMainValue(func() float64 { return fw.ProgressValue }); st != c.state || v != c.value {
			t.Errorf("SetProgressBar(%+v) = %q %v, want %q %v", c.p, st, v, c.state, c.value)
		}
	}
	w.FlashFrame(true)
	w.SetSkipTaskbar(false)
	w.SetVisibleOnAllWorkspaces(true)
	w.SetAutoHideMenuBar(true)
	if !onMainValue(func() bool { return fw.Flashing && !fw.SkipsTaskbar && fw.OnAllWorkspaces && fw.AutoHidesMenu }) {
		t.Error("window extras not applied")
	}
	if err := w.SetIcon([]byte("not a png")); err == nil {
		t.Error("SetIcon accepted a bad image")
	}
}

func TestWindowStateClampsToMinAndMax(t *testing.T) {
	builtIn := driver.Display{Primary: true, Bounds: driver.Rect{Width: 1800, Height: 1125}, WorkArea: driver.Rect{Y: 38, Width: 1800, Height: 1087}, ScaleFactor: 2}
	tiny := driver.Display{Primary: true, Bounds: driver.Rect{Width: 500, Height: 400}, WorkArea: driver.Rect{Y: 24, Width: 500, Height: 376}, ScaleFactor: 1}

	t.Run("dip restore", func(t *testing.T) {
		tests := []struct {
			name       string
			saved      WindowState
			minS, maxS driver.Size
			displays   []driver.Display
			want       driver.WindowOptions
		}{
			{
				name:     "below min size",
				saved:    WindowState{X: 283, Y: 100, Width: 340, Height: 680},
				minS:     driver.Size{Width: 640, Height: 480},
				displays: []driver.Display{builtIn},
				want:     driver.WindowOptions{X: 283, Y: 100, Width: 640, Height: 680, MinSize: driver.Size{Width: 640, Height: 480}},
			},
			{
				name:     "above max size",
				saved:    WindowState{X: 100, Y: 100, Width: 1600, Height: 1000},
				maxS:     driver.Size{Width: 1000, Height: 700},
				displays: []driver.Display{builtIn},
				want:     driver.WindowOptions{X: 100, Y: 100, Width: 1000, Height: 700, MaxSize: driver.Size{Width: 1000, Height: 700}},
			},
			{
				name:     "clamped to max leaves display and centers on primary",
				saved:    WindowState{X: -1500, Y: 100, Width: 2000, Height: 600},
				maxS:     driver.Size{Width: 1000, Height: 700},
				displays: []driver.Display{builtIn},
				want:     driver.WindowOptions{Center: true, Width: 1000, Height: 600, MaxSize: driver.Size{Width: 1000, Height: 700}},
			},
			{
				name:     "offscreen below min centers with min size",
				saved:    WindowState{X: 5000, Y: 100, Width: 340, Height: 300},
				minS:     driver.Size{Width: 640, Height: 480},
				displays: []driver.Display{builtIn},
				want:     driver.WindowOptions{Center: true, Width: 640, Height: 480, MinSize: driver.Size{Width: 640, Height: 480}},
			},
			{
				name:     "offscreen min larger than tiny work area caps to work area",
				saved:    WindowState{X: 5000, Y: 100, Width: 340, Height: 300},
				minS:     driver.Size{Width: 640, Height: 480},
				displays: []driver.Display{tiny},
				want:     driver.WindowOptions{Center: true, Width: 500, Height: 376, MinSize: driver.Size{Width: 640, Height: 480}},
			},
			{
				name:     "min overrides max",
				saved:    WindowState{X: 100, Y: 100, Width: 340, Height: 300},
				minS:     driver.Size{Width: 640, Height: 480},
				maxS:     driver.Size{Width: 500, Height: 400},
				displays: []driver.Display{builtIn},
				want:     driver.WindowOptions{X: 100, Y: 100, Width: 640, Height: 480, MinSize: driver.Size{Width: 640, Height: 480}, MaxSize: driver.Size{Width: 500, Height: 400}},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				p := &driver.WindowOptions{Center: true, MinSize: tt.minS, MaxSize: tt.maxS}
				restoreWindowStateFrom(tt.saved, p, &dipBackend{displays: tt.displays})
				if !reflect.DeepEqual(*p, tt.want) {
					t.Errorf("restored options = %+v, want %+v", *p, tt.want)
				}
			})
		}
	})

	t.Run("pixel backend receives clamped DIPs", func(t *testing.T) {
		b := &pixelBackend{
			accept:   true,
			displays: []driver.Display{{Primary: true, WorkArea: driver.Rect{Width: 1920, Height: 1040}, ScaleFactor: 2}},
		}
		p := &driver.WindowOptions{
			Width:   1180,
			Height:  780,
			Center:  true,
			MinSize: driver.Size{Width: 640, Height: 480},
			MaxSize: driver.Size{Width: 1200, Height: 900},
		}
		st := WindowState{X: 200, Y: 100, Width: 340, Height: 1100, PixelX: 400, PixelY: 200, PixelWidth: 680, PixelHeight: 2200}
		restoreWindowStateFrom(st, p, b)
		if p.Width != 640 || p.Height != 900 {
			t.Errorf("restored DIP size = %dx%d, want 640x900", p.Width, p.Height)
		}
		if p.Center || p.StateBounds == nil {
			t.Errorf("expected pixel backend restore, got Center=%v StateBounds=%+v", p.Center, p.StateBounds)
		}
	})
}

func TestNewWindowClampsInitialSize(t *testing.T) {
	tests := []struct {
		name         string
		opts         WindowOptions
		wantW, wantH int
	}{
		{
			name:  "below min",
			opts:  WindowOptions{Width: 340, Height: 300, MinWidth: 640, MinHeight: 480},
			wantW: 640, wantH: 480,
		},
		{
			name:  "above max",
			opts:  WindowOptions{Width: 1600, Height: 1200, MaxWidth: 1000, MaxHeight: 800},
			wantW: 1000, wantH: 800,
		},
		{
			name:  "default 800x600 clamped to min",
			opts:  WindowOptions{MinWidth: 960, MinHeight: 720},
			wantW: 960, wantH: 720,
		},
		{
			name:  "default 800x600 clamped to max",
			opts:  WindowOptions{MaxWidth: 500, MaxHeight: 400},
			wantW: 500, wantH: 400,
		},
		{
			name:  "negative size uses default then clamps",
			opts:  WindowOptions{Width: -10, Height: -20, MinWidth: 900},
			wantW: 900, wantH: 600,
		},
		{
			name:  "min overrides max",
			opts:  WindowOptions{Width: 400, Height: 400, MinWidth: 640, MaxWidth: 500, MinHeight: 480, MaxHeight: 300},
			wantW: 640, wantH: 480,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, fw := testWindow(t, tt.opts)
			if fw.Opts.Width != tt.wantW || fw.Opts.Height != tt.wantH {
				t.Errorf("initial size = %dx%d, want %dx%d", fw.Opts.Width, fw.Opts.Height, tt.wantW, tt.wantH)
			}
		})
	}
}

// TestWindowStatePreservesRestoredFlagsBeforeShowAndWhileHidden verifies SHELL-04:
// restoring a saved FullScreen/Maximized window must not clobber those flags in
// initState before Show, nor when a Hidden restored window closes without showing.
func TestWindowStatePreservesRestoredFlagsBeforeShowAndWhileHidden(t *testing.T) {
	forget := func() {
		windowStates.mu.Lock()
		windowStates.loaded, windowStates.byKey, windowStates.dirty, windowStates.cleared, windowStates.rev = false, nil, false, false, 0
		windowStates.mu.Unlock()
	}
	onMain(forget)
	store := &memoryStates{states: map[string]WindowState{
		"fs":      {X: 100, Y: 120, Width: 800, Height: 600, FullScreen: true},
		"corrupt": {Width: 0, Height: 0},
	}}
	App.SetWindowStateStore(store)
	t.Cleanup(func() {
		onMain(forget)
		App.SetWindowStateStore(nil)
	})

	// Hidden window restored from FullScreen: mock starts IsFullScreen()==false
	// until entered; initState and closeState while unshown must preserve FullScreen.
	w, fw := testWindow(t, WindowOptions{StateKey: "fs", Width: 400, Height: 300, Hidden: true})
	if !fw.Opts.FullScreen {
		t.Fatalf("restored Opts.FullScreen = false, want true")
	}
	onMain(func() {
		// Simulate macOS/Wayland async fullscreen where IsFullScreen() is still false.
		fw.SetFullScreen(false)
		w.captureState()
	})
	if got := onMainValue(func() WindowState { return windowStates.byKey["fs"] }); !got.FullScreen || got.Width != 800 {
		t.Fatalf("after initState/captureState before Show: got %+v, want FullScreen=true Width=800", got)
	}
	if dirty := onMainValue(func() bool { return windowStates.dirty }); dirty {
		t.Fatal("initState unexpectedly marked restored state dirty")
	}
	w.Destroy()
	if got := onMainValue(func() WindowState { return windowStates.byKey["fs"] }); !got.FullScreen || got.Width != 800 {
		t.Fatalf("closing Hidden restored window clobbered state: %+v", got)
	}

	// Corrupt zero-size saved entry must still capture requestedState when Maximized.
	testWindow(t, WindowOptions{StateKey: "corrupt", Maximized: true, Width: 900, Height: 650})
	if got := onMainValue(func() WindowState { return windowStates.byKey["corrupt"] }); !got.Maximized || got.Width != 900 || got.Height != 650 {
		t.Fatalf("corrupt saved entry with Maximized=true got %+v, want 900x650 Maximized=true", got)
	}
}

// TestWindowStateMinimizePreservesMaximizedAndFullScreen verifies SHELL-05:
// minimizing (where Win32 IsZoomed reports false while IsIconic is true) must
// preserve both normal bounds and saved Maximized/FullScreen flags.
func TestWindowStateMinimizePreservesMaximizedAndFullScreen(t *testing.T) {
	savedMax := WindowState{X: 50, Y: 60, Width: 900, Height: 600, Maximized: true}
	n := &pixelWindow{
		bounds:    driver.Rect{X: -32000, Y: -32000, Width: 160, Height: 28},
		pixels:    driver.Rect{X: -32000, Y: -32000, Width: 160, Height: 28},
		minimized: true,
		maximized: false, // Win32 IsZoomed() == false while IsIconic() == true
	}
	if got := captureWindowState(savedMax, n); got != savedMax {
		t.Fatalf("minimized maximized window clobbered state: got %+v, want %+v", got, savedMax)
	}
	savedFS := WindowState{X: 50, Y: 60, Width: 900, Height: 600, FullScreen: true}
	if got := captureWindowState(savedFS, n); got != savedFS {
		t.Fatalf("minimized fullscreen window clobbered state: got %+v, want %+v", got, savedFS)
	}
}

// TestWindowStateFileCreatesMissingParentDir verifies SHELL-08:
// stateFile.SaveWindowStates calls os.MkdirAll for missing UserData dirs, while
// LoadWindowStates does not create directories on first-run read.
func TestWindowStateFileCreatesMissingParentDir(t *testing.T) {
	nested := filepath.Join(t.TempDir(), "nested", "userdata")
	prevAppPath := host.AppPath
	host.AppPath = func(string) (string, error) { return nested, nil }
	t.Cleanup(func() { host.AppPath = prevAppPath })

	sf := stateFile{}
	states, err := sf.LoadWindowStates()
	if err != nil || states != nil {
		t.Fatalf("LoadWindowStates on missing dir = (%v, %v), want (nil, nil)", states, err)
	}
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("LoadWindowStates unexpectedly created %q", nested)
	}

	want := map[string]WindowState{"main": {X: 10, Y: 20, Width: 700, Height: 500}}
	if err := sf.SaveWindowStates(want); err != nil {
		t.Fatalf("SaveWindowStates with missing parent dir failed: %v", err)
	}
	got, err := sf.LoadWindowStates()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round-tripped states = (%+v, %v), want %+v", got, err, want)
	}
}

type mutatingStateStore struct {
	onSave func(map[string]WindowState) error
}

func (m *mutatingStateStore) LoadWindowStates() (map[string]WindowState, error) { return nil, nil }
func (m *mutatingStateStore) SaveWindowStates(s map[string]WindowState) error {
	return m.onSave(s)
}

// TestWindowStateCapabilitiesZeroWorkAreaAndDirtyRev verifies SHELL-16:
// capability flags clamp restored Maximized/FullScreen, zero WorkArea does not
// zero restored dimensions, and concurrent/re-entrant updates during save keep
// dirty set via revision tracking.
func TestWindowStateCapabilitiesZeroWorkAreaAndDirtyRev(t *testing.T) {
	forget := func() {
		windowStates.mu.Lock()
		windowStates.loaded, windowStates.byKey, windowStates.dirty, windowStates.cleared, windowStates.rev = false, nil, false, false, 0
		windowStates.mu.Unlock()
	}
	onMain(forget)
	t.Cleanup(func() {
		onMain(forget)
		App.SetWindowStateStore(nil)
	})

	// 1. Panel / DisableMaximize / DisableFullScreen clamp restored Maximized/FullScreen.
	App.SetWindowStateStore(&memoryStates{states: map[string]WindowState{
		"panel": {X: 100, Y: 100, Width: 500, Height: 400, Maximized: true, FullScreen: true},
	}})
	_, fwPanel := testWindow(t, WindowOptions{StateKey: "panel", Panel: true, Hidden: true})
	if fwPanel.Opts.Maximized || fwPanel.Opts.FullScreen {
		t.Fatalf("panel restored Maximized=%v FullScreen=%v, want false/false", fwPanel.Opts.Maximized, fwPanel.Opts.FullScreen)
	}
	_, fwCaps := testWindow(t, WindowOptions{StateKey: "panel", DisableMaximize: true, DisableFullScreen: true, Hidden: true})
	if fwCaps.Opts.Maximized || fwCaps.Opts.FullScreen {
		t.Fatalf("disabled caps restored Maximized=%v FullScreen=%v, want false/false", fwCaps.Opts.Maximized, fwCaps.Opts.FullScreen)
	}

	// 2. Zero WorkArea on primary display must not clamp Width/Height to 0.
	p := &driver.WindowOptions{Center: true}
	b := &dipBackend{displays: []driver.Display{{Primary: true, WorkArea: driver.Rect{}}}}
	restoreWindowStateFrom(WindowState{X: 5000, Y: 5000, Width: 640, Height: 480}, p, b)
	if p.Width != 640 || p.Height != 480 || !p.Center {
		t.Fatalf("zero WorkArea restore = %+v, want 640x480 Center=true", p)
	}

	// 3. Revision tracking keeps dirty=true if byKey mutates while SaveWindowStates runs.
	onMain(forget)
	var savedSnaps []map[string]WindowState
	App.SetWindowStateStore(&mutatingStateStore{
		onSave: func(s map[string]WindowState) error {
			savedSnaps = append(savedSnaps, maps.Clone(s))
			if len(savedSnaps) == 1 {
				windowStates.mu.Lock()
				windowStates.byKey["b"] = WindowState{Width: 320, Height: 240}
				windowStates.rev++
				windowStates.dirty = true
				windowStates.mu.Unlock()
			}
			return nil
		},
	})
	dirtyAfterFirst := onMainValue(func() bool {
		windowStates.mu.Lock()
		windowStates.loaded = true
		windowStates.byKey = map[string]WindowState{"a": {Width: 200, Height: 100}}
		windowStates.rev++
		windowStates.dirty = true
		windowStates.mu.Unlock()
		saveWindowStates()
		windowStates.mu.Lock()
		defer windowStates.mu.Unlock()
		return windowStates.dirty
	})
	if !dirtyAfterFirst {
		t.Fatal("saveWindowStates cleared dirty despite concurrent revision bump")
	}
	onMain(saveWindowStates)
	if len(savedSnaps) != 2 || savedSnaps[1]["b"].Width != 320 {
		t.Fatalf("second save did not flush updated state: %+v", savedSnaps)
	}
}
