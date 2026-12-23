package driver_test

import (
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/mock"
)

type testWinHandler struct {
	mu      sync.Mutex
	onSync  func()
	focused atomic.Int32
	blurred atomic.Int32
	resized atomic.Int32
	moved   atomic.Int32
	closed  atomic.Int32
	inFS    atomic.Bool
}

func (h *testWinHandler) ShouldClose() bool { return true }
func (h *testWinHandler) Closed()           { h.closed.Add(1) }
func (h *testWinHandler) Focused()          { h.focused.Add(1) }
func (h *testWinHandler) Blurred()          { h.blurred.Add(1) }
func (h *testWinHandler) MenuItemClicked(int) {
}
func (h *testWinHandler) Resized() {
	h.resized.Add(1)
	h.mu.Lock()
	fn := h.onSync
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (h *testWinHandler) Moved() {
	h.moved.Add(1)
	h.mu.Lock()
	fn := h.onSync
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (h *testWinHandler) Minimized()   {}
func (h *testWinHandler) Restored()    {}
func (h *testWinHandler) Maximized()   {}
func (h *testWinHandler) Unmaximized() {}
func (h *testWinHandler) EnteredFullScreen() {
	h.inFS.Store(true)
}
func (h *testWinHandler) LeftFullScreen() {
	h.inFS.Store(false)
}
func (h *testWinHandler) TitleBarChanged() {}
func (h *testWinHandler) SurfaceEvent(driver.SurfaceEvent) driver.EventOutcome {
	return driver.OutcomeIgnored
}

func (h *testWinHandler) setOnSync(fn func()) {
	h.mu.Lock()
	h.onSync = fn
	h.mu.Unlock()
}

type bareBackend struct {
	driver.Backend
}

func setTestDisplays(t *testing.T, displays []driver.Display) {
	t.Helper()
	prev := mock.Displays
	mock.Displays = displays
	t.Cleanup(func() {
		mock.Displays = prev
	})
}

func newCompanionPair(t *testing.T, attachedSupported bool, parentBounds driver.Rect) (*mock.Backend, *mock.Window, *mock.Window, *testWinHandler, *testWinHandler) {
	t.Helper()
	b := mock.New()
	b.AttachedPanelSupported = attachedSupported

	ph := &testWinHandler{}
	pw, err := b.NewWindow(&driver.WindowOptions{
		Title:  "Parent",
		X:      parentBounds.X,
		Y:      parentBounds.Y,
		Width:  parentBounds.Width,
		Height: parentBounds.Height,
	}, ph)
	if err != nil {
		t.Fatalf("NewWindow(parent) failed: %v", err)
	}

	ch := &testWinHandler{}
	cw, err := b.NewWindow(&driver.WindowOptions{
		Title:         "Companion",
		Parent:        pw,
		Panel:         true,
		AttachedPanel: true,
		Width:         320,
		Height:        parentBounds.Height,
	}, ch)
	if err != nil {
		t.Fatalf("NewWindow(companion) failed: %v", err)
	}

	return b, pw.(*mock.Window), cw.(*mock.Window), ph, ch
}

func TestSupportsAttachedPanel(t *testing.T) {
	if driver.SupportsAttachedPanel(nil) {
		t.Fatal("SupportsAttachedPanel(nil) = true, want false")
	}

	b := mock.New()
	if driver.SupportsAttachedPanel(b) {
		t.Fatal("SupportsAttachedPanel(false) = true, want false")
	}

	b.AttachedPanelSupported = true
	if !driver.SupportsAttachedPanel(b) {
		t.Fatal("SupportsAttachedPanel(true) = false, want true")
	}

	if driver.SupportsAttachedPanel(bareBackend{}) {
		t.Fatal("SupportsAttachedPanel(bareBackend) = true, want false")
	}
}

func TestCompanionTrackerSyncMoveResizeAndEdgeFlip(t *testing.T) {
	setTestDisplays(t, []driver.Display{
		{
			ID:       1,
			Label:    "Primary",
			Primary:  true,
			Bounds:   driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900},
			WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875},
		},
		{
			ID:       2,
			Label:    "Secondary",
			Bounds:   driver.Rect{X: 1440, Y: 0, Width: 1280, Height: 800},
			WorkArea: driver.Rect{X: 1440, Y: 25, Width: 1280, Height: 775},
		},
	})

	for _, attachedSupported := range []bool{true, false} {
		name := "attached_unsupported"
		if attachedSupported {
			name = "attached_supported"
		}
		t.Run(name, func(t *testing.T) {
			b, parent, comp, ph, ch := newCompanionPair(t, attachedSupported, driver.Rect{X: 400, Y: 100, Width: 600, Height: 400})
			if got := driver.SupportsAttachedPanel(b); got != attachedSupported {
				t.Fatalf("SupportsAttachedPanel = %v, want %v", got, attachedSupported)
			}

			comp.ShowInactive()
			if !comp.IsVisible() {
				t.Fatal("expected companion to be visible after ShowInactive")
			}
			if comp.IsFocused() || ch.focused.Load() != 0 {
				t.Fatalf("ShowInactive stole focus: isFocused=%v focusedCallbacks=%d", comp.IsFocused(), ch.focused.Load())
			}

			tr := driver.NewCompanionTracker(b, parent, comp, driver.CompanionRight, driver.Size{Width: 320}, 8)

			// Re-entrant read inside companion Resized callback must not deadlock.
			ch.setOnSync(func() {
				_ = tr.Bounds()
				_ = tr.ActiveEdge()
			})
			ph.setOnSync(func() {
				tr.Sync()
			})

			want := driver.Rect{X: 1008, Y: 100, Width: 320, Height: 400}
			if tr.ActiveEdge() != driver.CompanionRight || tr.Bounds() != want || comp.Bounds() != want {
				t.Fatalf("initial placement = (%+v, %v, comp=%+v), want (%+v, right)", tr.Bounds(), tr.ActiveEdge(), comp.Bounds(), want)
			}

			// Move parent near right edge of primary display -> auto-flip Right -> Left.
			parent.SetBounds(driver.Rect{X: 900, Y: 100, Width: 500, Height: 400})
			wantFlip := driver.Rect{X: 572, Y: 100, Width: 320, Height: 400}
			if tr.ActiveEdge() != driver.CompanionLeft || tr.Bounds() != wantFlip || comp.Bounds() != wantFlip {
				t.Fatalf("flipped placement = (%+v, %v, comp=%+v), want (%+v, left)", tr.Bounds(), tr.ActiveEdge(), comp.Bounds(), wantFlip)
			}

			// Resize parent back where right fits -> returns to CompanionRight with new height.
			parent.SetBounds(driver.Rect{X: 300, Y: 150, Width: 500, Height: 450})
			wantResized := driver.Rect{X: 808, Y: 150, Width: 320, Height: 450}
			if tr.ActiveEdge() != driver.CompanionRight || tr.Bounds() != wantResized || comp.Bounds() != wantResized {
				t.Fatalf("resized placement = (%+v, %v, comp=%+v), want (%+v, right)", tr.Bounds(), tr.ActiveEdge(), comp.Bounds(), wantResized)
			}

			// Move parent onto secondary display near its right edge (X+W = 2650, workR = 2720).
			parent.SetBounds(driver.Rect{X: 2200, Y: 100, Width: 450, Height: 350})
			wantSecondary := driver.Rect{X: 1872, Y: 100, Width: 320, Height: 350}
			if tr.ActiveEdge() != driver.CompanionLeft || tr.Bounds() != wantSecondary || comp.Bounds() != wantSecondary {
				t.Fatalf("secondary display flip = (%+v, %v, comp=%+v), want (%+v, left)", tr.Bounds(), tr.ActiveEdge(), comp.Bounds(), wantSecondary)
			}

			// SetEdge and SetSize immediately re-sync.
			tr.SetEdge(driver.CompanionBottom)
			tr.SetSize(driver.Size{Height: 180})
			wantBottom := driver.Rect{X: 2200, Y: 458, Width: 450, Height: 180}
			if tr.ActiveEdge() != driver.CompanionBottom || tr.Bounds() != wantBottom || comp.Bounds() != wantBottom {
				t.Fatalf("bottom placement = (%+v, %v, comp=%+v), want (%+v, bottom)", tr.Bounds(), tr.ActiveEdge(), comp.Bounds(), wantBottom)
			}

			if comp.IsFocused() || ch.focused.Load() != 0 {
				t.Fatalf("Sync/SetBounds unexpectedly focused companion: isFocused=%v focused=%d", comp.IsFocused(), ch.focused.Load())
			}
		})
	}
}

func TestCompanionTrackerFullScreenFallbackAndRestore(t *testing.T) {
	setTestDisplays(t, []driver.Display{
		{
			ID:       1,
			Primary:  true,
			Bounds:   driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900},
			WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875},
		},
	})

	for _, attachedSupported := range []bool{true, false} {
		name := "attached_unsupported"
		if attachedSupported {
			name = "attached_supported"
		}
		t.Run(name, func(t *testing.T) {
			b, parent, comp, _, ch := newCompanionPair(t, attachedSupported, driver.Rect{X: 200, Y: 100, Width: 600, Height: 400})
			tr := driver.NewCompanionTracker(b, parent, comp, driver.CompanionRight, driver.Size{Width: 300}, 8)

			// 1. Visible companion hides on FS enter (fallback=true) and restores inactive on exit (fallback=false).
			comp.ShowInactive()
			if !comp.IsVisible() {
				t.Fatal("expected companion visible")
			}

			if !tr.OnParentFullScreen(true) {
				t.Fatal("OnParentFullScreen(true) = false, want true (in-window fallback)")
			}
			if comp.IsVisible() {
				t.Fatal("expected companion hidden while parent is in full screen")
			}

			// Parent resizing in full screen should not show or reposition the hidden companion.
			parent.SetBounds(driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900})
			tr.Sync()
			if comp.IsVisible() {
				t.Fatal("companion became visible during full-screen Sync")
			}

			// Restore parent bounds and exit full screen.
			parent.SetBounds(driver.Rect{X: 250, Y: 120, Width: 620, Height: 420})
			if tr.OnParentFullScreen(false) {
				t.Fatal("OnParentFullScreen(false) = true, want false")
			}
			if !comp.IsVisible() {
				t.Fatal("expected companion restored via ShowInactive on full screen exit")
			}
			if comp.IsFocused() || ch.focused.Load() != 0 {
				t.Fatalf("full-screen restore stole focus: isFocused=%v focused=%d", comp.IsFocused(), ch.focused.Load())
			}
			wantRestored := driver.Rect{X: 878, Y: 120, Width: 300, Height: 420}
			if tr.Bounds() != wantRestored || comp.Bounds() != wantRestored {
				t.Fatalf("restored bounds = (%+v, comp=%+v), want %+v", tr.Bounds(), comp.Bounds(), wantRestored)
			}

			// 2. Hidden companion stays hidden after exiting full screen.
			comp.Hide()
			if !tr.OnParentFullScreen(true) {
				t.Fatal("OnParentFullScreen(true) while hidden = false, want true")
			}
			if tr.OnParentFullScreen(false) {
				t.Fatal("OnParentFullScreen(false) while hidden = true, want false")
			}
			if comp.IsVisible() {
				t.Fatal("explicitly hidden companion must stay hidden after full screen exit")
			}

			// 3. Closed companion stays closed/hidden after exiting full screen.
			comp.ShowInactive()
			if !tr.OnParentFullScreen(true) {
				t.Fatal("OnParentFullScreen(true) = false, want true")
			}
			comp.Close()
			if tr.OnParentFullScreen(false) {
				t.Fatal("OnParentFullScreen(false) after close = true, want false")
			}
			if comp.IsVisible() {
				t.Fatal("closed companion must not become visible after full screen exit")
			}
		})
	}
}

func TestCompanionTrackerTextFocusAndConcurrency(t *testing.T) {
	setTestDisplays(t, []driver.Display{
		{
			ID:       1,
			Primary:  true,
			Bounds:   driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900},
			WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875},
		},
	})

	b, parent, comp, ph, _ := newCompanionPair(t, true, driver.Rect{X: 200, Y: 100, Width: 600, Height: 400})
	tr := driver.NewCompanionTracker(b, parent, comp, driver.CompanionRight, driver.Size{Width: 300}, 8)

	tr.BeginTextFocus()
	if !parent.ActiveAppearance() {
		t.Fatal("expected parent ActiveAppearance=true during BeginTextFocus")
	}
	if ph.focused.Load() != 0 {
		t.Fatalf("BeginTextFocus unexpectedly focused parent: %d", ph.focused.Load())
	}

	tr.EndTextFocus()
	if parent.ActiveAppearance() {
		t.Fatal("expected parent ActiveAppearance=false after EndTextFocus")
	}
	if ph.focused.Load() != 1 {
		t.Fatalf("EndTextFocus parent Focus() count = %d, want 1", ph.focused.Load())
	}

	// Concurrent Sync and read operations under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if idx%2 == 0 {
					tr.Sync()
				} else {
					_ = tr.Bounds()
					_ = tr.ActiveEdge()
				}
			}
		}(i)
	}
	wg.Wait()
}

type boundsSpyWindow struct {
	driver.Window
	mu       sync.Mutex
	bounds   driver.Rect
	setCalls atomic.Int32
}

func newBoundsSpyWindow(w driver.Window) *boundsSpyWindow {
	return &boundsSpyWindow{Window: w, bounds: w.Bounds()}
}

func (s *boundsSpyWindow) Bounds() driver.Rect {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bounds
}

func (s *boundsSpyWindow) SetBounds(r driver.Rect) {
	s.setCalls.Add(1)
	s.mu.Lock()
	s.bounds = r
	s.mu.Unlock()
	s.Window.SetBounds(r)
}

func (s *boundsSpyWindow) translateNative(dx, dy int) {
	s.mu.Lock()
	s.bounds.X += dx
	s.bounds.Y += dy
	s.mu.Unlock()
}

func TestCompanionTrackerSkipsRedundantSetBoundsAndDefaultGap(t *testing.T) {
	setTestDisplays(t, []driver.Display{
		{
			ID:       1,
			Primary:  true,
			Bounds:   driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900},
			WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875},
		},
	})

	b, parent, comp, _, _ := newCompanionPair(t, true, driver.Rect{X: 400, Y: 100, Width: 600, Height: 400})
	spy := newBoundsSpyWindow(comp)

	// Negative gap sentinel defaults to DefaultCompanionGap (2 DIPs).
	tr := driver.NewCompanionTracker(b, parent, spy, driver.CompanionRight, driver.Size{Width: 320}, -1)
	wantInit := driver.Rect{X: 1002, Y: 100, Width: 320, Height: 400}
	if tr.Bounds() != wantInit || spy.Bounds() != wantInit {
		t.Fatalf("initial flush placement = (%+v, spy=%+v), want %+v", tr.Bounds(), spy.Bounds(), wantInit)
	}
	if got := spy.setCalls.Load(); got != 1 {
		t.Fatalf("initial SetBounds calls = %d, want 1", got)
	}

	// Redundant Sync without movement skips SetBounds.
	tr.Sync()
	if got := spy.setCalls.Load(); got != 1 {
		t.Fatalf("redundant Sync SetBounds calls = %d, want 1", got)
	}

	// Parent-only drag where native child window already translated in lockstep -> skips SetBounds.
	parent.SetBounds(driver.Rect{X: 430, Y: 120, Width: 600, Height: 400})
	spy.translateNative(30, 20)
	tr.Sync()
	wantDragged := driver.Rect{X: 1032, Y: 120, Width: 320, Height: 400}
	if tr.ActiveEdge() != driver.CompanionRight || tr.Bounds() != wantDragged || spy.Bounds() != wantDragged {
		t.Fatalf("dragged placement = (%+v, %v, spy=%+v), want (%+v, right)", tr.Bounds(), tr.ActiveEdge(), spy.Bounds(), wantDragged)
	}
	if got := spy.setCalls.Load(); got != 1 {
		t.Fatalf("lockstep drag SetBounds calls = %d, want 1 (skipped)", got)
	}

	// Drag near right edge -> flips Right -> Left and calls SetBounds with Gap: 2.
	parent.SetBounds(driver.Rect{X: 900, Y: 120, Width: 500, Height: 400})
	spy.translateNative(470, 0)
	tr.Sync()
	wantFlipped := driver.Rect{X: 578, Y: 120, Width: 320, Height: 400}
	if tr.ActiveEdge() != driver.CompanionLeft || tr.Bounds() != wantFlipped || spy.Bounds() != wantFlipped {
		t.Fatalf("flipped placement = (%+v, %v, spy=%+v), want (%+v, left)", tr.Bounds(), tr.ActiveEdge(), spy.Bounds(), wantFlipped)
	}
	if got := spy.setCalls.Load(); got != 2 {
		t.Fatalf("edge-flip SetBounds calls = %d, want 2", got)
	}

	// Resize parent -> updates companion height and calls SetBounds.
	parent.SetBounds(driver.Rect{X: 300, Y: 150, Width: 500, Height: 520})
	tr.Sync()
	wantResized := driver.Rect{X: 802, Y: 150, Width: 320, Height: 520}
	if tr.ActiveEdge() != driver.CompanionRight || tr.Bounds() != wantResized || spy.Bounds() != wantResized {
		t.Fatalf("resized placement = (%+v, %v, spy=%+v), want (%+v, right)", tr.Bounds(), tr.ActiveEdge(), spy.Bounds(), wantResized)
	}
	if got := spy.setCalls.Load(); got != 3 {
		t.Fatalf("resize SetBounds calls = %d, want 3", got)
	}

	// Explicit 0 gap is preserved verbatim (not overridden to 2).
	_, parent0, comp0, _, _ := newCompanionPair(t, true, driver.Rect{X: 400, Y: 100, Width: 600, Height: 400})
	tr0 := driver.NewCompanionTracker(b, parent0, comp0, driver.CompanionRight, driver.Size{Width: 320}, 0)
	wantZero := driver.Rect{X: 1000, Y: 100, Width: 320, Height: 400}
	if tr0.Bounds() != wantZero || comp0.Bounds() != wantZero {
		t.Fatalf("explicit zero-gap placement = (%+v, comp=%+v), want %+v", tr0.Bounds(), comp0.Bounds(), wantZero)
	}
}

func TestCompanionTrackerPreservesManualResizeAcrossParentDrag(t *testing.T) {
	setTestDisplays(t, []driver.Display{
		{
			ID:       1,
			Primary:  true,
			Bounds:   driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900},
			WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875},
		},
	})

	b, parent, comp, _, _ := newCompanionPair(t, true, driver.Rect{X: 200, Y: 100, Width: 600, Height: 420})
	tr := driver.NewCompanionTracker(b, parent, comp, driver.CompanionRight, driver.Size{Width: 320}, 2)
	wantInit := driver.Rect{X: 802, Y: 100, Width: 320, Height: 420}
	if comp.Bounds() != wantInit {
		t.Fatalf("initial bounds = %+v, want %+v", comp.Bounds(), wantInit)
	}

	// 1. User manually widens wing to 480 -> height still follows parent until manually changed.
	comp.SetBounds(driver.Rect{X: 802, Y: 100, Width: 480, Height: 420})
	sz, changed := tr.AdoptCurrentSize()
	if !changed || sz.Width != 480 || sz.Height != 0 {
		t.Fatalf("expected adopted width=480 height=0, got %+v changed=%v", sz, changed)
	}

	// Drag parent window -> wing moves along and keeps Width=480!
	parent.SetBounds(driver.Rect{X: 260, Y: 140, Width: 600, Height: 420})
	tr.Sync()
	wantMovedW := driver.Rect{X: 862, Y: 140, Width: 480, Height: 420}
	if comp.Bounds() != wantMovedW {
		t.Fatalf("after parent drag expected Width=480 preserved, got %+v want %+v", comp.Bounds(), wantMovedW)
	}

	// 2. User manually resizes BOTH width=450 and height=310 -> subsequent parent drags preserve BOTH!
	comp.SetBounds(driver.Rect{X: 862, Y: 140, Width: 450, Height: 310})
	sz2, changed2 := tr.AdoptCurrentSize()
	if !changed2 || sz2.Width != 450 || sz2.Height != 310 {
		t.Fatalf("expected adopted 450x310, got %+v changed=%v", sz2, changed2)
	}

	parent.SetBounds(driver.Rect{X: 180, Y: 160, Width: 600, Height: 500})
	tr.Sync()
	wantMovedWH := driver.Rect{X: 782, Y: 160, Width: 450, Height: 310}
	if comp.Bounds() != wantMovedWH {
		t.Fatalf("after parent drag+resize expected 450x310 preserved, got %+v want %+v", comp.Bounds(), wantMovedWH)
	}
}

func TestViewPlacementZeroFrameNoNaN(t *testing.T) {
	vp := driver.ViewPlacement{
		Frame:  driver.RectF{X: 10, Y: 20, W: 0, H: 100},
		Clip:   driver.RectF{X: 0, Y: 0, W: 200, H: 200},
		Width:  100,
		Height: 100,
		Radii:  [4]float64{8, 8, 8, 8},
	}
	sx, sy := vp.Scale()
	if math.IsNaN(sx) || math.IsNaN(sy) || sx != 1 || sy != 1 {
		t.Fatalf("Scale() on zero-width Frame = (%v, %v), want (1, 1)", sx, sy)
	}
	if vp.At(10, 20) {
		t.Fatal("At() on zero-width Frame returned true, want false")
	}
	vx, vy := vp.ToView(10, 20)
	if math.IsNaN(vx) || math.IsNaN(vy) || math.IsInf(vx, 0) || math.IsInf(vy, 0) {
		t.Fatalf("ToView() on zero-width Frame produced non-finite coords (%v, %v)", vx, vy)
	}
}

type reentrantVisibleWindow struct {
	driver.Window
	onIsVisible func()
}

func (w *reentrantVisibleWindow) IsVisible() bool {
	if w.onIsVisible != nil {
		w.onIsVisible()
	}
	return w.Window.IsVisible()
}

func TestCompanionTrackerOnParentFullScreenReleasesLockBeforeDriver(t *testing.T) {
	setTestDisplays(t, []driver.Display{
		{
			ID:       1,
			Primary:  true,
			Bounds:   driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900},
			WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875},
		},
	})
	b, parent, comp, _, _ := newCompanionPair(t, true, driver.Rect{X: 200, Y: 100, Width: 600, Height: 420})
	comp.Show()
	var tr *driver.CompanionTracker
	reentered := false
	wrap := &reentrantVisibleWindow{
		Window: comp,
		onIsVisible: func() {
			// Re-acquiring tr's lock inside IsVisible must not deadlock.
			reentered = tr.Bounds().Width > 0
		},
	}
	tr = driver.NewCompanionTracker(b, parent, wrap, driver.CompanionRight, driver.Size{Width: 320}, 2)
	if !tr.OnParentFullScreen(true) {
		t.Fatal("OnParentFullScreen(true) returned false")
	}
	if !reentered {
		t.Fatal("reentrant IsInFullScreen inside IsVisible was not called or returned false")
	}
	if comp.IsVisible() {
		t.Fatal("companion should be hidden during parent fullscreen")
	}
	if tr.OnParentFullScreen(false) {
		t.Fatal("OnParentFullScreen(false) returned true")
	}
	if !comp.IsVisible() {
		t.Fatal("companion should be restored after leaving parent fullscreen")
	}
}
