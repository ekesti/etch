//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"testing"

	"ekesti.dev/wlx/proto/core"
	wlseat "ekesti.dev/wlx/seat"

	"ekesti.dev/etch/internal/os/driver"
)

type stubChromeSurf struct {
	leaves int
	moves  int
	clicks int
}

func (s *stubChromeSurf) onPointerMove(x, y float64)                            { s.moves++ }
func (s *stubChromeSurf) onPointerButton(btn int, pressed bool, x, y float64, serial uint32) { s.clicks++ }
func (s *stubChromeSurf) onPointerLeave()                                       { s.leaves++ }
func (s *stubChromeSurf) onKey(key driver.Key, pressed bool) {}

func TestLINUX08PointerAndKeyboardLeaveSurfaceMatching(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	h1 := &recordingWindowHandler{}
	w1, err := b.NewWindow(&driver.WindowOptions{Width: 200, Height: 100}, h1)
	if err != nil {
		t.Fatal(err)
	}
	win1 := w1.(*window)

	h2 := &recordingWindowHandler{}
	w2, err := b.NewWindow(&driver.WindowOptions{Width: 200, Height: 100}, h2)
	if err != nil {
		t.Fatal(err)
	}
	win2 := w2.(*window)

	// Pointer entered win2; stale leave for win1 must NOT clear pointerFocus.
	b.onPointerEnter(1, win2.surface, 10, 10)
	b.onPointerLeave(2, win1.surface)
	if b.pointerFocus != win2 {
		t.Fatalf("stale pointer leave for win1 cleared pointerFocus on win2")
	}

	// Wildcard zero surface MUST still clear focus (preserves os_contract_test.go).
	b.onPointerLeave(3, core.Surface{})
	if b.pointerFocus != nil {
		t.Fatal("wildcard onPointerLeave(core.Surface{}) did not clear pointerFocus")
	}

	// Chrome surface active for pointer & keyboard; stale leave for win1 must NOT clear it.
	cs := &stubChromeSurf{}
	b.chromeSurfaces[9999] = cs
	b.chromePointer = cs
	b.chromeKeyboard = cs
	b.onPointerLeave(4, win1.surface)
	if b.chromePointer != cs || cs.leaves != 0 {
		t.Fatalf("stale pointer leave for win1 cleared chromePointer (leaves=%d)", cs.leaves)
	}
	b.onKeyboardLeave(5, win1.surface)
	if b.chromeKeyboard != cs {
		t.Fatal("stale keyboard leave for win1 cleared chromeKeyboard")
	}
}

func TestLINUX08SingleFrameAxisWithStopEmitsEnded(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	h := &recordingWindowHandler{}
	w, err := b.NewWindow(&driver.WindowOptions{Width: 200, Height: 100}, h)
	if err != nil {
		t.Fatal(err)
	}
	win := w.(*window)
	win.Show()
	b.onPointerEnter(1, win.surface, 10, 10)
	h.events = nil

	// Single wl_pointer.frame carrying both axis delta and axis_stop must emit
	// ScrollPhaseBegan followed by ScrollPhaseEnded and clear win.scrolling.
	b.onPointerAxis(wlseat.AxisFrame{
		HasSource: true,
		Source:    core.PointerAxisSourceFinger,
		HasAxis:   true,
		DY:        12,
		StopY:     true,
	})
	if win.scrolling {
		t.Fatal("win.scrolling stayed true after single-frame axis+stop")
	}
	var phases []driver.ScrollPhase
	for _, ev := range h.events {
		if ev.Kind == driver.PointerScroll {
			phases = append(phases, ev.ScrollPhase)
		}
	}
	if len(phases) != 2 || phases[0] != driver.ScrollPhaseBegan || phases[1] != driver.ScrollPhaseEnded {
		t.Fatalf("scroll phases = %v, want [Began Ended]", phases)
	}
}

func TestLINUX08SwallowedButtonsOnModalBlockedPress(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	hp := &recordingWindowHandler{}
	wp, err := b.NewWindow(&driver.WindowOptions{Width: 300, Height: 200}, hp)
	if err != nil {
		t.Fatal(err)
	}
	parent := wp.(*window)
	parent.Show()

	hm := &recordingWindowHandler{}
	wm, err := b.NewWindow(&driver.WindowOptions{Width: 150, Height: 100, Parent: parent, Modal: true}, hm)
	if err != nil {
		t.Fatal(err)
	}
	modal := wm.(*window)
	modal.Show()

	b.onPointerEnter(1, parent.surface, 50, 50)
	hp.events = nil

	// Press left button while blocked by modal -> swallowed.
	b.onPointerButton(2, 100, btnLeft, true)
	// Close modal before button release.
	modal.Close()
	// Release button -> must NOT deliver unmatched PointerUp to parent.
	b.onPointerButton(3, 120, btnLeft, false)
	for _, ev := range hp.events {
		if ev.Kind == driver.PointerUp || ev.Kind == driver.PointerDown {
			t.Fatalf("unexpected pointer event after modal-swallowed press: %+v", ev)
		}
	}
}
