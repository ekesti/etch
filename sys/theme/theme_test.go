package theme

import (
	"image/color"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/testutil"
)

func TestThemeSourceAndUpdated(t *testing.T) {
	t.Cleanup(func() { SetSource(System) })
	var themed atomic.Int32
	off := OnUpdated(func() { themed.Add(1) })
	defer off()
	SetSource(Dark)
	if !IsDark() || Source() != Dark || themed.Load() != 1 {
		t.Errorf("SetSource(Dark): isDark=%v source=%q updates=%d", IsDark(), Source(), themed.Load())
	}
}

func TestInvalidBackgroundColor(t *testing.T) {
	if w, err := etch.NewWindow(etch.WindowOptions{BackgroundColor: "nope"}); err == nil {
		if w != nil {
			w.Destroy()
		}
		t.Error("expected error for invalid color")
	}
}

func TestBackgroundFollowsTheme(t *testing.T) {
	light, dark := driver.Color{R: 0xf6, G: 0xf7, B: 0xf9, A: 255}, driver.Color{R: 0x0f, G: 0x11, B: 0x15, A: 255}
	w, fw := testWindow(t, etch.WindowOptions{BackgroundColor: "light-dark(#f6f7f9, rgb(15, 17, 21))"})
	if c := fw.Opts.BackgroundColor; c == nil || *c != light {
		t.Errorf("initial background: %v", c)
	}
	SetSource(Dark)
	defer SetSource(System)
	if fw.Background != dark {
		t.Errorf("dark background: %v", fw.Background)
	}
	_, dfw := testWindow(t, etch.WindowOptions{BackgroundColor: "light-dark(#f6f7f9, #0f1115)"})
	if c := dfw.Opts.BackgroundColor; c == nil || *c != dark {
		t.Errorf("background of a window created in dark mode: %v", c)
	}
	_, tfw := testWindow(t, etch.WindowOptions{Transparent: true, BackgroundColor: "light-dark(#f6f7f9, #0f1115)"})
	if err := w.SetBackgroundColor("light-dark(#fff, #000)"); err != nil || fw.Background != (driver.Color{A: 255}) {
		t.Errorf("SetBackgroundColor: %v, %v", fw.Background, err)
	}
	SetSource(Light)
	if fw.Background != (driver.Color{R: 255, G: 255, B: 255, A: 255}) {
		t.Errorf("light background: %v", fw.Background)
	}
	if tfw.Background != (driver.Color{}) {
		t.Errorf("a theme change gave a transparent window a background: %v", tfw.Background)
	}
	if err := w.SetBackgroundColor("light-dark(#fff)"); err == nil {
		t.Error("SetBackgroundColor accepted an invalid color")
	}
}

func TestThemePreferences(t *testing.T) {
	// A desktop that reports no custom accent or accessibility overrides uses default TextScale 1.
	host.OnMain(func() { fb.SetPreferences(driver.Preferences{}) })
	defer host.OnMain(func() { fb.SetPreferences(driver.Preferences{}) })
	if p := Preferences(); p != (Prefs{TextScale: 1}) {
		t.Errorf("Preferences without a desktop = %+v, want TextScale 1", p)
	}

	host.OnMain(func() {
		fb.SetPreferences(driver.Preferences{
			Accent:             driver.Color{R: 255, G: 128, B: 0, A: 255},
			ReduceMotion:       true,
			ReduceTransparency: true,
			HighContrast:       true,
			TextScale:          1.25,
		})
	})
	want := Prefs{
		Accent:             color.NRGBA{R: 255, G: 128, B: 0, A: 255},
		ReduceMotion:       true,
		ReduceTransparency: true,
		HighContrast:       true,
		TextScale:          1.25,
	}
	if p := Preferences(); p != want {
		t.Errorf("Preferences = %+v, want %+v", p, want)
	}

	// Safe from any goroutine.
	done := make(chan Prefs, 1)
	go func() { done <- Preferences() }()
	if p := testutil.For(t, "theme.Preferences from another goroutine", done); p != want {
		t.Errorf("Preferences from another goroutine = %+v, want %+v", p, want)
	}
}

// TestThemeWindowButtons checks that WindowButtons reports the backend's
// button layout (or empty under a tiling window manager) and falls back cleanly.
func TestThemeWindowButtons(t *testing.T) {
	defer host.OnMain(func() { fb.StartButtons, fb.EndButtons = nil, nil })
	host.OnMain(func() { fb.StartButtons, fb.EndButtons = []string{"close"}, []string{"minimize", "maximize"} })
	b := WindowButtons()
	if !slices.Equal(b.Start, []WindowButton{WindowButtonClose}) || !slices.Equal(b.End, []WindowButton{WindowButtonMinimize, WindowButtonMaximize}) {
		t.Errorf("WindowButtons = %+v, want the backend's layout", b)
	}
	if b.Empty() || !b.Has(WindowButtonClose) || !b.Has(WindowButtonMaximize) {
		t.Errorf("Empty, Has of %+v", b)
	}
	host.OnMain(func() { fb.StartButtons, fb.EndButtons = nil, nil })
	if b := WindowButtons(); !b.Empty() || b.Has(WindowButtonClose) {
		t.Errorf("WindowButtons with none = %+v, want empty", b)
	}
	if b := defaultWindowButtons("windows"); !slices.Equal(b.End, []WindowButton{WindowButtonMinimize, WindowButtonMaximize, WindowButtonClose}) || len(b.Start) != 0 {
		t.Errorf("defaultWindowButtons(windows) = %+v", b)
	}
	if b := defaultWindowButtons("darwin"); !slices.Equal(b.Start, []WindowButton{WindowButtonClose, WindowButtonMinimize, WindowButtonMaximize}) {
		t.Errorf("defaultWindowButtons(darwin) = %+v", b)
	}
}

// TestThemePreferencesAreReadOnce checks that the desktop is queried once per
// preference change and cached until the backend invalidates it.
func TestThemePreferencesAreReadOnce(t *testing.T) {
	host.OnMain(func() { fb.SetPreferences(driver.Preferences{Accent: driver.Color{R: 1, G: 2, B: 3, A: 255}}) })
	defer host.OnMain(func() { fb.SetPreferences(driver.Preferences{}) })
	var changed atomic.Int32
	off := OnUpdated(func() { changed.Add(1) })
	defer off()

	if p := Preferences(); p.Accent.R != 1 {
		t.Fatalf("Preferences = %+v", p)
	}
	before := fb.PreferenceReads()
	for range 3 {
		if p := Preferences(); p.Accent.R != 1 {
			t.Fatalf("Preferences = %+v", p)
		}
	}
	if n := fb.PreferenceReads() - before; n != 0 {
		t.Errorf("Preferences read the desktop %d more times, want 0", n)
	}

	host.OnMain(func() { fb.SetPreferences(driver.Preferences{Accent: driver.Color{G: 9, A: 255}, TextScale: 2}) })
	if p := Preferences(); p.Accent.G != 9 || p.TextScale != 2 {
		t.Errorf("Preferences after a change = %+v", p)
	}
	if n := changed.Load(); n != 1 {
		t.Errorf("OnUpdated fired %d times, want 1", n)
	}
	before = fb.PreferenceReads()
	_ = Preferences()
	if n := fb.PreferenceReads() - before; n != 0 {
		t.Errorf("Preferences read the desktop %d times after a change, want 0", n)
	}
}

func TestSystemIsDarkBeforeInitSafe(t *testing.T) {
	origInit := host.Initialized
	origBackend := host.Backend
	origOnMain := host.OnMain
	origIsMain := host.IsMainThread
	t.Cleanup(func() {
		host.Initialized = origInit
		host.Backend = origBackend
		host.OnMain = origOnMain
		host.IsMainThread = origIsMain
	})

	host.Initialized = func() bool { return false }
	host.Backend = func() driver.Backend {
		t.Fatal("SystemIsDark called host.Backend() before App.Run initialization")
		return nil
	}
	host.OnMain = func(fn func()) {
		t.Fatal("SystemIsDark called host.OnMain() before App.Run initialization")
	}

	// Main-thread pre-init check (would SIGSEGV on Linux nil portal without Initialized guard).
	host.IsMainThread = func() bool { return true }
	if SystemIsDark() {
		t.Fatal("SystemIsDark() before init on main thread = true, want false")
	}

	// Off-main pre-init check (would deadlock waiting for unstarted event loop without Initialized guard).
	host.IsMainThread = func() bool { return false }
	done := make(chan bool, 1)
	go func() { done <- SystemIsDark() }()
	select {
	case dark := <-done:
		if dark {
			t.Fatal("SystemIsDark() before init off-main = true, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SystemIsDark() before init off-main deadlocked")
	}
}
