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
	if normal.allowsOverMenuBar() {
		t.Fatal("normal window must not bypass menu-bar constraint")
	}

	floating := &window{opts: &driver.WindowOptions{Level: driver.LevelFloating}, level: driver.LevelFloating}
	if got := floating.baseLevel(); got != nsFloatingWindowLevel {
		t.Fatalf("floating baseLevel = %d, want %d", got, nsFloatingWindowLevel)
	}
	if floating.allowsOverMenuBar() {
		t.Fatal("floating window must not bypass menu-bar constraint")
	}

	status := &window{opts: &driver.WindowOptions{Level: driver.LevelStatus}, level: driver.LevelStatus}
	if got := status.baseLevel(); got != nsStatusWindowLevel {
		t.Fatalf("status baseLevel = %d, want %d", got, nsStatusWindowLevel)
	}
	if !status.allowsOverMenuBar() {
		t.Fatal("status window must bypass menu-bar constraint")
	}

	popup := &window{opts: &driver.WindowOptions{Level: driver.LevelPopUp}, level: driver.LevelPopUp}
	if got := popup.baseLevel(); got != nsPopUpMenuWindowLevel {
		t.Fatalf("popup baseLevel = %d, want %d", got, nsPopUpMenuWindowLevel)
	}
	if !popup.allowsOverMenuBar() {
		t.Fatal("popup window must bypass menu-bar constraint")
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
	if got := child.resolvedLevel(nsStatusWindowLevel); got != nsStatusWindowLevel {
		t.Fatalf("child resolvedLevel(status) = %d, want %d", got, nsStatusWindowLevel)
	}
	child.level = driver.LevelPopUp
	if got := child.resolvedLevel(nsFloatingWindowLevel); got != nsPopUpMenuWindowLevel {
		t.Fatalf("popup child resolvedLevel(floating) = %d, want %d", got, nsPopUpMenuWindowLevel)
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
	onDemandPanel := &window{opts: &driver.WindowOptions{Panel: true, Focus: driver.FocusOnDemand}}
	if !onDemandPanel.canBecomeKey() || !onDemandPanel.panelBecomesKeyOnlyIfNeeded() {
		t.Fatal("FocusOnDemand panel must allow key on demand and set becomesKeyOnlyIfNeeded")
	}
	neverPanel := &window{opts: &driver.WindowOptions{Panel: true, Focus: driver.FocusNever}}
	if neverPanel.canBecomeKey() || neverPanel.panelBecomesKeyOnlyIfNeeded() {
		t.Fatal("FocusNever panel must never become key")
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

func TestLiveWindowLevelAndMenuBarConstraint(t *testing.T) {
	_, panel, _, _ := newLiveEmbedWindow(t, &driver.WindowOptions{
		Title:     "StatusPanel",
		X:         100,
		Y:         0,
		Width:     240,
		Height:    36,
		Frameless: true,
		Panel:     true,
		Level:     driver.LevelStatus,
		Focus:     driver.FocusOnDemand,
	})
	runOnMain(t, func(t mainT) {
		if !sendBool(panel.win, "becomesKeyOnlyIfNeeded") {
			t.Fatal("FocusOnDemand panel must have becomesKeyOnlyIfNeeded=YES")
		}
		if !sendBool(panel.win, "canBecomeKeyWindow") {
			t.Fatal("FocusOnDemand panel must still allow canBecomeKeyWindow=YES")
		}
		if got := sendInt(panel.win, "level"); got != nsStatusWindowLevel {
			t.Fatalf("status panel NSWindow.level = %d, want %d", got, nsStatusWindowLevel)
		}
		if got := panel.Bounds().Y; got != 0 {
			t.Fatalf("status panel Bounds().Y = %d, want 0 (menu-bar clamp should be bypassed)", got)
		}
		panel.SetLevel(driver.LevelPopUp)
		if got := sendInt(panel.win, "level"); got != nsPopUpMenuWindowLevel {
			t.Fatalf("after SetLevel(LevelPopUp), NSWindow.level = %d, want %d", got, nsPopUpMenuWindowLevel)
		}
		if got := panel.Level(); got != driver.LevelPopUp {
			t.Fatalf("panel.Level() = %v, want LevelPopUp", got)
		}
	})

	_, normal, _, _ := newLiveEmbedWindow(t, &driver.WindowOptions{
		Title:  "NormalWin",
		X:      100,
		Y:      0,
		Width:  240,
		Height: 120,
		Level:  driver.LevelNormal,
	})
	runOnMain(t, func(t mainT) {
		if got := sendInt(normal.win, "level"); got != nsNormalWindowLevel {
			t.Fatalf("normal window NSWindow.level = %d, want %d", got, nsNormalWindowLevel)
		}
		// Raising to LevelStatus allows moving over y=0.
		normal.SetLevel(driver.LevelStatus)
		normal.SetBounds(driver.Rect{X: 100, Y: 0, Width: 240, Height: 120})
		if got := normal.Bounds().Y; got != 0 {
			t.Fatalf("after SetLevel(LevelStatus), Bounds().Y = %d, want 0", got)
		}
	})
}
