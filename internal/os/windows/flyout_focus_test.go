//go:build windows && (amd64 || arm64)

package windows

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
)

// TestFlyoutPressKeepsKeyboard presses the surface of a flyout, with the
// mouse and with a finger: one that is not focusable leaves the keyboard
// in its parent, and a focusable one takes it (#2462).
func TestFlyoutPressKeepsKeyboard(t *testing.T) {
	runtime.LockOSThread() // the keyboard's focus is the thread's
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	create := func(ex uintptr) uintptr {
		h, _, err := procCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(class)), 0, wsPopup|wsVisible, 0, 0, 100, 100, 0, 0, 0, 0)
		if h == 0 {
			t.Fatalf("CreateWindowEx: %v", err)
		}
		t.Cleanup(func() { procDestroyWindow.Call(h) })
		return h
	}
	parent := create(0)
	for _, focusable := range []bool{false, true} {
		for _, input := range []string{"mouse", "finger"} {
			fly := create(wsExNoActivate)
			s := &surface{hwnd: fly, w: &window{h: &touchHandler{}, opts: &driver.WindowOptions{Flyout: &driver.Flyout{Focusable: focusable}}}}
			procSetFocus.Call(parent)
			if f, _, _ := procGetFocus.Call(); f != parent {
				t.Fatalf("the parent did not take the keyboard: %#x has it", f)
			}
			if input == "mouse" {
				lp := uintptr(10)<<16 | 10
				s.message(fly, wmLButtonDown, 1, lp)
				s.message(fly, wmLButtonUp, 0, lp)
			} else {
				s.sendTouch([]driver.SurfaceEvent{{Kind: driver.PointerDown, X: 10, Y: 10}}, 0.5, 0)
			}
			procReleaseCapture.Call()
			want, who := parent, "the parent"
			if focusable {
				want, who = fly, "the flyout"
			}
			if f, _, _ := procGetFocus.Call(); f != want {
				t.Errorf("focusable %v, a press of the %s: %#x has the keyboard, not %s (%#x)", focusable, input, f, who, want)
			}
			if h := s.w.h.(*touchHandler); len(h.events) == 0 || h.events[0].Kind != driver.PointerDown {
				t.Errorf("focusable %v, a press of the %s: the content got %v, not the press", focusable, input, h.events)
			}
		}
	}
}

type dismissSpyHandler struct {
	driver.WindowHandler
	shouldCloseCalls int
	allowClose       bool
}

func (h *dismissSpyHandler) ShouldClose() bool {
	h.shouldCloseCalls++
	return h.allowClose
}

// TestWIN08NestedFocusableFlyoutDismissChainAndStaleGuard verifies WIN-08:
// deactivating nested focusable flyouts produces a child-to-parent dismissal
// chain stopping before the newly activated ancestor or modal-blocked flyout,
// and dismissFlyout ignores stale wmAppDismiss messages when active or modal.
func TestWIN08NestedFocusableFlyoutDismissChainAndStaleGuard(t *testing.T) {
	b := &Backend{windows: map[uintptr]*window{}}
	root := &window{b: b, hwnd: 1, opts: &driver.WindowOptions{}}
	f1 := &window{
		b:      b,
		hwnd:   2,
		parent: root,
		opts:   &driver.WindowOptions{Flyout: &driver.Flyout{Focusable: true}},
		flyout: driver.Flyout{Focusable: true},
	}
	f2 := &window{
		b:      b,
		hwnd:   3,
		parent: f1,
		opts:   &driver.WindowOptions{Flyout: &driver.Flyout{Focusable: true}},
		flyout: driver.Flyout{Focusable: true},
	}
	b.windows[1], b.windows[2], b.windows[3] = root, f1, f2

	// Clicking outside onto root or another app dismisses child-to-parent: [f2, f1].
	if chain := f2.flyoutDismissChain(root); len(chain) != 2 || chain[0] != f2 || chain[1] != f1 {
		t.Fatalf("chain(root) = %v, want [f2, f1]", chain)
	}
	if chain := f2.flyoutDismissChain(nil); len(chain) != 2 || chain[0] != f2 || chain[1] != f1 {
		t.Fatalf("chain(nil) = %v, want [f2, f1]", chain)
	}
	// Clicking back onto f1 dismisses ONLY f2.
	if chain := f2.flyoutDismissChain(f1); len(chain) != 1 || chain[0] != f2 {
		t.Fatalf("chain(f1) = %v, want [f2]", chain)
	}

	// Modal child over f1 stops the dismissal chain before f1.
	modal := &window{b: b, hwnd: 4, parent: f1, opts: &driver.WindowOptions{Modal: true}}
	b.windows[4] = modal
	if chain := f2.flyoutDismissChain(nil); len(chain) != 1 || chain[0] != f2 {
		t.Fatalf("chain with modal on f1 = %v, want [f2]", chain)
	}
	delete(b.windows, 4)

	// Stale wmAppDismiss must not call ShouldClose while w.active is true.
	spy := &dismissSpyHandler{allowClose: true}
	f2.h = spy
	f2.active = true
	f2.dismissFlyout()
	if spy.shouldCloseCalls != 0 {
		t.Fatalf("stale dismissFlyout while active invoked ShouldClose %d times, want 0", spy.shouldCloseCalls)
	}
}
