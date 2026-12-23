//go:build windows && (amd64 || arm64)

package windows

import (
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

// TestWorkAreaMaximized checks that a window Windows maximizes over a
// whole monitor, as it does one without a maximize box, moves into the
// work area with the same invisible borders around it, and that other
// rectangles stay.
func TestWorkAreaMaximized(t *testing.T) {
	monitor := rect{0, 0, 3840, 2160}
	bottom := rect{0, 0, 3840, 2064} // a taskbar 96 px high at 200%
	for _, c := range []struct {
		name         string
		r, mon, work rect
		want         rect
		ok           bool
	}{
		{"over the monitor, taskbar at the bottom", rect{-16, -16, 3856, 2176}, monitor, bottom, rect{-16, -16, 3856, 2080}, true},
		{"over the monitor, taskbar on the left", rect{-16, -16, 3856, 2176}, monitor, rect{120, 0, 3840, 2160}, rect{104, -16, 3856, 2176}, true},
		{"over the monitor, no borders", rect{0, 0, 3840, 2160}, monitor, bottom, bottom, true},
		{"a secondary monitor", rect{3832, -88, 5768, 1008}, rect{3840, -80, 5760, 1000}, rect{3840, -80, 5760, 952}, rect{3832, -88, 5768, 960}, true},
		{"already in the work area", rect{-16, -16, 3856, 2080}, monitor, bottom, rect{-16, -16, 3856, 2080}, false},
		{"a work area as large as the monitor", rect{-16, -16, 3856, 2176}, monitor, monitor, rect{-16, -16, 3856, 2176}, false},
		{"a window smaller than the monitor", rect{100, 100, 900, 700}, monitor, bottom, rect{100, 100, 900, 700}, false},
	} {
		got, ok := workAreaMaximized(c.r, c.mon, c.work)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: workAreaMaximized(%+v) = %+v, %v; want %+v, %v", c.name, c.r, got, ok, c.want, c.ok)
		}
	}
}

// TestWIN05WorkAreaFitRectAndReentrancy verifies deterministic border insets
// (replacing stale DWMWA_EXTENDED_FRAME_BOUNDS) and the fitWorkArea re-entrancy guard.
func TestWIN05WorkAreaFitRectAndReentrancy(t *testing.T) {
	work := rect{0, 0, 1920, 1032}
	// Borderless / non-thickframe window aligns directly to work area.
	if got := workAreaFitRect(work, false, 4, 4, 4, 0); got != work {
		t.Fatalf("non-thickframe fit = %+v, want %+v", got, work)
	}
	// Thickframe Win11 (visibleBorder=0): 8px overhang on all 4 sides.
	wantWin11 := rect{-8, -8, 1928, 1040}
	if got := workAreaFitRect(work, true, 4, 4, 4, 0); got != wantWin11 {
		t.Fatalf("thickframe Win11 fit = %+v, want %+v", got, wantWin11)
	}
	// Thickframe Win10 frameless (visibleBorder=1): 7px left/right/bottom, 8px top.
	wantWin10 := rect{-7, -8, 1927, 1039}
	if got := workAreaFitRect(work, true, 4, 4, 4, 1); got != wantWin10 {
		t.Fatalf("thickframe Win10 fit = %+v, want %+v", got, wantWin10)
	}
	// Re-entrancy guard returns immediately when fittingWorkArea is already true.
	w := &window{fittingWorkArea: true}
	w.fitWorkArea()
	if !w.fittingWorkArea {
		t.Fatal("re-entrant fitWorkArea unexpectedly cleared outer fittingWorkArea guard")
	}
}

// TestWIN11FullScreenStyleAndShowCmd verifies fullscreen strips WS_MAXIMIZE,
// preserves live styles like WS_VISIBLE and dynamic flags on exit, and promotes
// SW_HIDE to SW_SHOWNORMAL for windows started fullscreen then shown.
func TestWIN11FullScreenStyleAndShowCmd(t *testing.T) {
	// Maximized window entering fullscreen must strip WS_MAXIMIZE alongside frame bits.
	cur := uintptr(wsOverlappedWindow | wsVisible | wsMaximize)
	newStyle, stripped := fullScreenEnterStyle(cur)
	if newStyle&(wsCaption|wsThickFrame|wsMaximize) != 0 {
		t.Fatalf("enter fullscreen left frame/maximize bits: %#x", newStyle)
	}
	if stripped != (wsCaption | wsThickFrame) {
		t.Fatalf("stripped = %#x, want %#x", stripped, wsCaption|wsThickFrame)
	}

	// Exiting fullscreen after started-hidden -> shown must preserve WS_VISIBLE,
	// preserve a dynamic WS_MINIMIZEBOX removal, and promote SW_HIDE -> SW_SHOWNORMAL.
	startHidden := uintptr(wsOverlappedWindow)
	_, startStripped := fullScreenEnterStyle(startHidden)
	liveAfterShow := (startHidden &^ (wsCaption | wsThickFrame | wsMinimizeBox)) | wsVisible
	restored, showCmd := fullScreenExitStyleAndShowCmd(liveAfterShow, startStripped, swHide)
	if restored&wsVisible == 0 {
		t.Fatal("exit fullscreen dropped WS_VISIBLE")
	}
	if restored&wsMinimizeBox != 0 {
		t.Fatal("exit fullscreen clobbered dynamic SetMinimizable(false)")
	}
	if restored&(wsCaption|wsThickFrame) != (wsCaption | wsThickFrame) {
		t.Fatalf("exit fullscreen did not restore frame bits: %#x", restored)
	}
	if showCmd != swShowNormal {
		t.Fatalf("exit fullscreen showCmd = %d, want swShowNormal(%d)", showCmd, swShowNormal)
	}

	// If window was never shown, SW_HIDE stays SW_HIDE.
	_, hiddenCmd := fullScreenExitStyleAndShowCmd(liveAfterShow&^wsVisible, startStripped, swHide)
	if hiddenCmd != swHide {
		t.Fatalf("hidden exit fullscreen showCmd = %d, want swHide(%d)", hiddenCmd, swHide)
	}

	// SetResizable while fullscreen mutates saved.stripped rather than live HWND border.
	w := &window{fullScreen: true, opts: &driver.WindowOptions{}}
	w.saved.stripped = wsCaption | wsThickFrame
	w.SetResizable(false)
	if w.IsResizable() || w.saved.stripped&wsThickFrame != 0 {
		t.Fatalf("SetResizable(false) while fullscreen failed: resizable=%v stripped=%#x", w.IsResizable(), w.saved.stripped)
	}
	w.SetResizable(true)
	if !w.IsResizable() || w.saved.stripped&wsThickFrame == 0 {
		t.Fatalf("SetResizable(true) while fullscreen failed: resizable=%v stripped=%#x", w.IsResizable(), w.saved.stripped)
	}
}

// TestGateG16FlyoutCornerRadiusOnWin11 verifies Gate G-16 / MT-29:
// Windows 11 flyouts report 8 DIP corners ONLY when HasShadow is true;
// Shadow: false flyouts report 0 even when CornerRadius > 0.
func TestGateG16FlyoutCornerRadiusOnWin11(t *testing.T) {
	origBuild := windowsBuild
	t.Cleanup(func() { windowsBuild = origBuild })
	windowsBuild = func() uint32 { return 22621 }

	shadowlessFlyout := &window{
		frameless: true,
		opts:      &driver.WindowOptions{Frameless: true, CornerRadius: 12, HasShadow: false, Flyout: &driver.Flyout{}},
	}
	if got := shadowlessFlyout.CornerRadius(); got != 0 {
		t.Fatalf("Win11 shadowless flyout CornerRadius() = %v, want 0", got)
	}
	shadowFlyout := &window{
		frameless: true,
		opts:      &driver.WindowOptions{Frameless: true, CornerRadius: 0, HasShadow: true, Flyout: &driver.Flyout{}},
	}
	if got := shadowFlyout.CornerRadius(); got != 8 {
		t.Fatalf("Win11 shadowed flyout CornerRadius() = %v, want 8", got)
	}
	framelessNonFlyout := &window{
		frameless: true,
		opts:      &driver.WindowOptions{Frameless: true, CornerRadius: 12},
	}
	if got := framelessNonFlyout.CornerRadius(); got != 8 {
		t.Fatalf("Win11 frameless non-flyout CornerRadius() = %v, want 8", got)
	}

	windowsBuild = func() uint32 { return 19045 }
	if got := shadowFlyout.CornerRadius(); got != 0 {
		t.Fatalf("Win10 shadowed flyout CornerRadius() = %v, want 0", got)
	}
}
