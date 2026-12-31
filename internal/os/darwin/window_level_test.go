//go:build darwin && !ios

package darwin

import (
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

func TestWindowLevelResolution(t *testing.T) {
	normal := &window{opts: &driver.WindowOptions{}}
	if got := normal.baseLevel(); got != nsNormalWindowLevel {
		t.Fatalf("normal baseLevel = %d, want %d", got, nsNormalWindowLevel)
	}

	floating := &window{opts: &driver.WindowOptions{AlwaysOnTop: true}, onTop: true}
	if got := floating.baseLevel(); got != nsFloatingWindowLevel {
		t.Fatalf("floating baseLevel = %d, want %d", got, nsFloatingWindowLevel)
	}

	trayFlyout := &window{
		opts:   &driver.WindowOptions{Flyout: &driver.Flyout{}},
		flyout: driver.Flyout{Tray: &tray{}},
	}
	if got := trayFlyout.baseLevel(); got != nsPopUpMenuWindowLevel {
		t.Fatalf("tray flyout baseLevel = %d, want %d", got, nsPopUpMenuWindowLevel)
	}

	// Child window inherits a higher parent level, and keeps its own when higher.
	parent := &window{opts: &driver.WindowOptions{}}
	child := &window{opts: &driver.WindowOptions{}, parent: parent}
	if got := child.resolvedLevel(nsFloatingWindowLevel); got != nsFloatingWindowLevel {
		t.Fatalf("child resolvedLevel(floating) = %d, want %d", got, nsFloatingWindowLevel)
	}
	child.onTop = true
	if got := child.resolvedLevel(nsNormalWindowLevel); got != nsFloatingWindowLevel {
		t.Fatalf("floating child resolvedLevel(normal) = %d, want %d", got, nsFloatingWindowLevel)
	}

	// Window modal to a tray flyout inherits the flyout's popup level.
	modal := &window{opts: &driver.WindowOptions{Modal: true}, parent: trayFlyout}
	if got := modal.resolvedLevel(nsPopUpMenuWindowLevel); got != nsPopUpMenuWindowLevel {
		t.Fatalf("modal-to-flyout resolvedLevel(popup) = %d, want %d", got, nsPopUpMenuWindowLevel)
	}
}

func TestWindowCanBecomeKey(t *testing.T) {
	if (*window)(nil).canBecomeKey() {
		t.Fatal("nil window must not report canBecomeKey")
	}
	normal := &window{opts: &driver.WindowOptions{}}
	if !normal.canBecomeKey() {
		t.Fatal("normal window must report canBecomeKey")
	}
	panel := &window{opts: &driver.WindowOptions{Panel: true}}
	if !panel.canBecomeKey() || panel.panelBecomesKeyOnlyIfNeeded() {
		t.Fatal("default panel must take key immediately")
	}
	nonFocusableFlyout := &window{opts: &driver.WindowOptions{Flyout: &driver.Flyout{Focusable: false}}, flyout: driver.Flyout{Focusable: false}}
	if nonFocusableFlyout.canBecomeKey() {
		t.Fatal("non-focusable flyout must not report canBecomeKey")
	}
	focusableFlyout := &window{opts: &driver.WindowOptions{Flyout: &driver.Flyout{Focusable: true}}, flyout: driver.Flyout{Focusable: true}}
	if !focusableFlyout.canBecomeKey() {
		t.Fatal("focusable flyout must report canBecomeKey")
	}
}
