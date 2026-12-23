package etch

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ekesti.dev/etch/internal/os/appfile"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// Window state is what WindowOptions.StateKey remembers of a window, kept
// by the WindowStateStore, in window-state.json in PathUserData unless the
// app set its own. It is captured shortly after the window moves, resizes
// or changes state, when it settled (maximizing and full screen
// transitions resize the window on the way), and when it closes; it is
// saved when a window closes and when the app quits, until
// App.ClearWindowStates.

const windowStateFile = "window-state.json"

// How long a window's state must stay unchanged to be captured.
var windowStateDelay = 300 * time.Millisecond

// windowStates are the states of the store, loaded on first use. Guarded by mu.
var windowStates struct {
	mu     sync.Mutex
	loaded bool
	byKey  map[string]WindowState
	dirty  bool
	rev    uint64
	// cleared: App.ClearWindowStates dropped the states, and the windows
	// capture none for the rest of the run.
	cleared   bool
	deferSave int
}

func beginDeferWindowStateSave() {
	windowStates.mu.Lock()
	windowStates.deferSave++
	windowStates.mu.Unlock()
}

func endDeferWindowStateSave() {
	windowStates.mu.Lock()
	windowStates.deferSave--
	windowStates.mu.Unlock()
}

func loadWindowStates() {
	windowStates.mu.Lock()
	if windowStates.loaded {
		windowStates.mu.Unlock()
		return
	}
	windowStates.loaded = true
	windowStates.mu.Unlock()

	states, err := App.windowStateStore().LoadWindowStates()
	if err != nil || states == nil { // without states, windows get their options
		states = map[string]WindowState{}
	}
	windowStates.mu.Lock()
	if !windowStates.cleared {
		windowStates.byKey = states
	} else if windowStates.byKey == nil {
		windowStates.byKey = map[string]WindowState{}
	}
	windowStates.mu.Unlock()
}

// saveWindowStates saves the states if they changed. A save that fails
// keeps them for the next one, at the latest when the app quits.
func saveWindowStates() {
	windowStates.mu.Lock()
	if !windowStates.dirty {
		windowStates.mu.Unlock()
		return
	}
	snap := maps.Clone(windowStates.byKey)
	snapRev := windowStates.rev
	windowStates.mu.Unlock()

	err := App.windowStateStore().SaveWindowStates(snap)
	windowStates.mu.Lock()
	if err != nil {
		windowStates.dirty = true
	} else if windowStates.rev == snapRev {
		windowStates.dirty = false
	}
	windowStates.mu.Unlock()
}

// clearWindowStates drops the states, in the store too, and keeps the
// windows from capturing theirs again (App.ClearWindowStates). A save
// that fails is tried again by the next one.
func clearWindowStates() error {
	windowStates.mu.Lock()
	windowStates.loaded, windowStates.cleared = true, true
	windowStates.byKey = map[string]WindowState{}
	windowStates.rev++
	snapRev := windowStates.rev
	windowStates.mu.Unlock()

	err := App.windowStateStore().SaveWindowStates(map[string]WindowState{})
	windowStates.mu.Lock()
	if err != nil {
		windowStates.dirty = true
	} else if windowStates.rev == snapRev {
		windowStates.dirty = false
	}
	windowStates.mu.Unlock()
	return err
}

// windowStateStore is the store of App.SetWindowStateStore, or the file.
func (a *Application) windowStateStore() WindowStateStore {
	a.mu.Lock()
	s := a.stateStore
	a.mu.Unlock()
	if s == nil {
		return stateFile{}
	}
	return s
}

// stateFile is the default WindowStateStore: window-state.json in
// PathUserData.
type stateFile struct{}

func (stateFile) path() (string, error) {
	if host.AppPath != nil {
		dir, err := host.AppPath(host.PathUserData)
		return filepath.Join(dir, windowStateFile), err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, App.Name(), windowStateFile), nil
}

func (f stateFile) LoadWindowStates() (map[string]WindowState, error) {
	path, err := f.path()
	if err != nil {
		return nil, err
	}
	data, err := appfile.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var states map[string]WindowState
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, err // a damaged file is ignored, and replaced by the next save
	}
	return states, nil
}

func (f stateFile) SaveWindowStates(states map[string]WindowState) error {
	path, err := f.path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return appfile.Write(path, func(w io.Writer) error {
		return json.MarshalWrite(w, states, jsontext.WithIndent("  "))
	})
}

// restoreWindowState applies the state saved under key to p, if the
// window would show on a connected display, fitted to that display's
// work area. Otherwise the window keeps its saved size, as far as the
// display allows, and is centered.
func restoreWindowState(key string, p *driver.WindowOptions) {
	loadWindowStates()
	windowStates.mu.Lock()
	st, ok := windowStates.byKey[key]
	windowStates.mu.Unlock()
	if !ok || st.Width <= 0 || st.Height <= 0 {
		return
	}
	restoreWindowStateFrom(st, p, backend())
}

// restoreWindowStateFrom applies st to p, through b. A backend that
// places windows in pixels (Windows) restores the state's pixels. It
// takes X and Y only for a state without pixels while every display has
// the same scale: where scales differ, DIPs change with them, and
// earlier versions' were in the scale of the window's display.
func restoreWindowStateFrom(st WindowState, p *driver.WindowOptions, b driver.Backend) {
	w, h := driver.ClampWindowSize(st.Width, st.Height, p.MinSize, p.MaxSize)
	r := Rectangle{st.X, st.Y, w, h}
	p.UseContentSize = false
	p.Maximized, p.FullScreen = st.Maximized, st.FullScreen
	p.Width, p.Height = r.Width, r.Height
	pixels := driver.Rect{X: st.PixelX, Y: st.PixelY, Width: st.PixelWidth, Height: st.PixelHeight}
	native, inPixels := b.(driver.WindowStateBackend)
	if inPixels && native.RestoreWindowState(p, pixels) {
		return
	}
	displays := b.Screen().Displays()
	if b == backend() {
		displays = Screen.rawSnapshot()
	}
	if work, ok := displayOf(r, displays); ok && (!inPixels || (pixels.Width <= 0 && sameScale(displays))) {
		// The display may not be the one the state was saved on, or be
		// smaller now: a window taller than it would have its title bar
		// under the menu bar, out of reach.
		f := driver.FitWindow(driver.Rect(r), work, 100, 50)
		p.X, p.Y, p.Width, p.Height = f.X, f.Y, f.Width, f.Height
		p.Center = false
		return
	}
	for _, d := range displays {
		if d.Primary {
			if d.WorkArea.Width > 0 {
				p.Width = min(r.Width, d.WorkArea.Width)
			}
			if d.WorkArea.Height > 0 {
				p.Height = min(r.Height, d.WorkArea.Height)
			}
		}
	}
	p.Center = true
}

// sameScale reports whether all the displays have the same scale.
func sameScale(displays []driver.Display) bool {
	for _, d := range displays {
		if d.ScaleFactor != displays[0].ScaleFactor {
			return false
		}
	}
	return true
}

// displayOf returns the work area of the display with the most of r,
// among those where enough of r shows to reach it, and whether there is
// one.
func displayOf(r Rectangle, displays []driver.Display) (driver.Rect, bool) {
	var work driver.Rect
	largest := -1
	for _, d := range displays {
		a := d.WorkArea
		w := min(a.X+a.Width, r.X+r.Width) - max(a.X, r.X)
		h := min(a.Y+a.Height, r.Y+r.Height) - max(a.Y, r.Y)
		if w >= min(100, r.Width) && h >= min(50, r.Height) && w*h > largest {
			work, largest = a, w*h
		}
	}
	return work, largest >= 0
}

// initState records the state of a window just created with the options
// p. A window restored from an existing valid state keeps it untouched until
// shown (preventing async fullscreen/maximized transitions on macOS/Wayland
// from clobbering saved flags before Show). A brand-new window that starts
// maximized or full screen has not shown its normal bounds yet, so they are
// the requested ones.
func (w *Window) initState(p *driver.WindowOptions) {
	if w.stateKey == "" {
		return
	}
	windowStates.mu.Lock()
	if windowStates.cleared {
		windowStates.mu.Unlock()
		return
	}
	prev, ok := windowStates.byKey[w.stateKey]
	windowStates.mu.Unlock()
	if ok && prev.Width > 0 && prev.Height > 0 {
		w.restoredState = true
		return
	}
	if p.Maximized || p.FullScreen {
		st := requestedState(p)
		windowStates.mu.Lock()
		if !windowStates.cleared {
			if windowStates.byKey == nil {
				windowStates.byKey = map[string]WindowState{}
			}
			windowStates.byKey[w.stateKey] = st
			windowStates.rev++
			windowStates.dirty = true
		}
		windowStates.mu.Unlock()
		return
	}
	w.captureState()
}

// requestedState is the state of a window that the options p ask for,
// centered on the primary display for Center.
func requestedState(p *driver.WindowOptions) WindowState {
	st := WindowState{X: p.X, Y: p.Y, Width: p.Width, Height: p.Height, Maximized: p.Maximized, FullScreen: p.FullScreen}
	if p.Center {
		for _, d := range backend().Screen().Displays() {
			if d.Primary {
				st.X = d.WorkArea.X + (d.WorkArea.Width-st.Width)/2
				st.Y = d.WorkArea.Y + (d.WorkArea.Height-st.Height)/2
			}
		}
	}
	return st
}

// stateChanged captures the window's state once it stopped changing.
func (w *Window) stateChanged() {
	if w.stateKey == "" {
		return
	}
	if w.stateTimer != nil {
		w.stateTimer.Reset(windowStateDelay)
		return
	}
	w.stateTimer = time.AfterFunc(windowStateDelay, func() { PostOnMain(w.captureState) })
}

// captureState records the window's current state under its key.
func (w *Window) captureState() {
	n := w.native
	if w.stateKey == "" || n == nil {
		return
	}
	if w.restoredState && !w.shown {
		return
	}
	windowStates.mu.Lock()
	cleared := windowStates.cleared
	windowStates.mu.Unlock()
	if cleared {
		return
	}
	loadWindowStates()
	windowStates.mu.Lock()
	if windowStates.cleared {
		windowStates.mu.Unlock()
		return
	}
	prev, ok := windowStates.byKey[w.stateKey]
	windowStates.mu.Unlock()
	st := captureWindowState(prev, n)
	if st.Width <= 0 || st.Height <= 0 {
		return
	}
	windowStates.mu.Lock()
	if !windowStates.cleared {
		if cur, has := windowStates.byKey[w.stateKey]; !has || !ok || cur != st {
			if windowStates.byKey == nil {
				windowStates.byKey = map[string]WindowState{}
			}
			windowStates.byKey[w.stateKey] = st
			windowStates.rev++
			windowStates.dirty = true
		}
	}
	windowStates.mu.Unlock()
}

// captureWindowState takes the current state from n into st. A minimized
// window preserves both its normal bounds and pre-minimize Maximized/FullScreen
// flags (on Windows IsZoomed is false while IsIconic is true). A maximized or
// full screen window keeps st's normal bounds, and so does one whose bounds or
// pixels the system does not give.
func captureWindowState(st WindowState, n driver.Window) WindowState {
	if n.IsMinimized() {
		return st
	}
	st.Maximized, st.FullScreen = n.IsMaximized(), n.IsFullScreen()
	if st.Maximized || st.FullScreen {
		return st
	}
	b := n.Bounds()
	var px driver.Rect
	if w, ok := n.(driver.WindowStateWindow); ok {
		px = w.WindowStateBounds()
		if px.Width <= 0 || px.Height <= 0 {
			return st
		}
	}
	if b.Width > 0 && b.Height > 0 {
		st.X, st.Y, st.Width, st.Height = b.X, b.Y, b.Width, b.Height
		st.PixelX, st.PixelY, st.PixelWidth, st.PixelHeight = px.X, px.Y, px.Width, px.Height
	}
	return st
}

// closeState captures the state of a closing window for the last time,
// and writes the states.
func (w *Window) closeState() {
	if w.stateTimer != nil {
		w.stateTimer.Stop()
		w.stateTimer = nil
	}
	if !w.restoredState || w.shown {
		w.captureState()
	}
	windowStates.mu.Lock()
	deferred := windowStates.deferSave
	windowStates.mu.Unlock()
	if deferred == 0 {
		saveWindowStates()
	}
}
