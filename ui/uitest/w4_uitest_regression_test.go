package uitest_test

import (
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestUISTATE16OverrideEnvPreservesA11yScaleCopiesPointersAndLiveFlyoutEnv(t *testing.T) {
	var darkSeen bool
	var flyoutDarkSeen bool
	var openFlyout func()
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		darkSeen = c.Env().Dark
		openFlyout = func() {
			c.OpenFlyout(ui.FlyoutSpec{Anchor: geom.RectF{X: 10, Y: 10, W: 40, H: 20}}, func(fc *ui.Ctx) {
				flyoutDarkSeen = fc.Env().Dark
				ui.Box(fc).Size(ui.Px(80), ui.Px(40))
			})
		}
		ui.Box(c).Fill().Bg(ui.RGBA(0.2, 0.4, 0.6, 1))
	}, uitest.TestRootOpts{Width: 100, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	host := tv.EnableFlyouts()
	tv.StepFrame(0)

	// 1. Enable AccessibilityOn, then call SetDark -> AccessibilityOn must remain true!
	tv.SetAccessibility(true)
	tv.StepFrame(0)
	if !uibridge.Surface(tv.Root()).AccessibilityOn() {
		t.Fatal("expected AccessibilityOn == true after SetAccessibility(true)")
	}
	tv.SetDark(true)
	if !darkSeen {
		t.Fatal("expected Dark == true after SetDark(true)")
	}
	if !uibridge.Surface(tv.Root()).AccessibilityOn() {
		t.Fatal("SetDark/OverrideEnv silently disabled AccessibilityOn")
	}

	// 2. EnableFlyouts must read live surf.Env() when opening a flyout (not stale initial Env).
	openFlyout()
	if len(host.Opened) != 1 {
		t.Fatalf("expected 1 opened flyout, got %d", len(host.Opened))
	}
	host.Opened[0].Show(true)
	if !flyoutDarkSeen {
		t.Fatal("expected flyout opened after SetDark(true) to observe live Dark == true")
	}
	host.Opened[0].Close()

	// 3. Pointer aliasing: mutating caller's bool/float after OverrideEnv must not mutate saved override.
	sc := 2.0
	tv.OverrideEnv(uitest.EnvOverride{Scale: &sc})
	sc = 1.0 // mutate caller variable
	// Renderer & screenshot physical dimensions must reflect Scale=2 (200x160)!
	shot := tv.Screenshot()
	if shot.Bounds().Dx() != 200 || shot.Bounds().Dy() != 160 {
		t.Fatalf("after OverrideEnv(Scale=2): screenshot = %dx%d, want 200x160", shot.Bounds().Dx(), shot.Bounds().Dy())
	}
	// Another override must not see mutated caller variable sc=1.0!
	tv.SetRTL(true)
	if got := uibridge.Surface(tv.Root()).Scale(); got != 2 {
		t.Fatalf("caller pointer mutation corrupted saved Scale override: got %v, want 2", got)
	}

	// 4. Resize must update baseEnv.Scale and clear stale override.Scale so SetDark doesn't revert scale.
	tv.Resize(120, 90, 1.5)
	tv.SetDark(false)
	if got := uibridge.Surface(tv.Root()).Scale(); got != 1.5 {
		t.Fatalf("after Resize(..., 1.5) + SetDark(false): scale = %v, want 1.5", got)
	}
	if !uibridge.Surface(tv.Root()).AccessibilityOn() {
		t.Fatal("AccessibilityOn lost after Resize + SetDark")
	}

	// 5. ResetEnvOverrides must preserve AccessibilityOn and sync renderer scale back to baseEnv.Scale.
	sc2 := 2.0
	tv.OverrideEnv(uitest.EnvOverride{Scale: &sc2})
	tv.ResetEnvOverrides()
	if !uibridge.Surface(tv.Root()).AccessibilityOn() {
		t.Fatal("ResetEnvOverrides silently disabled AccessibilityOn")
	}
	shot2 := tv.Screenshot()
	if shot2.Bounds().Dx() != 180 || shot2.Bounds().Dy() != 135 {
		t.Fatalf("after ResetEnvOverrides to 120x90@1.5x: screenshot = %dx%d, want 180x135", shot2.Bounds().Dx(), shot2.Bounds().Dy())
	}
}
