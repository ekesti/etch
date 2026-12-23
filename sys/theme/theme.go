// Package theme reads and overrides the system light/dark appearance,
// desktop accessibility preferences, and window control button layout.
package theme

import (
	"image/color"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// Mode selects the appearance of the app.
type Mode string

// Theme modes.
const (
	System Mode = "system"
	Light  Mode = "light"
	Dark   Mode = "dark"
)

// Prefs holds the accent color and accessibility settings of the
// desktop, which an app and its UI follow.
type Prefs struct {
	Accent             color.NRGBA
	ReduceMotion       bool
	ReduceTransparency bool
	HighContrast       bool
	TextScale          float64
}

type module struct {
	mu        sync.Mutex
	source    Mode
	onUpdated host.Listeners[func()]

	dark  atomic.Int32 // 0 unset, 1 light, 2 dark
	prefs atomic.Pointer[Prefs]
}

var defaultTheme = &module{}

func init() {
	host.ThemeInvalidate = defaultTheme.invalidate
	host.ThemeApply = defaultTheme.apply
	host.ThemeChanged = defaultTheme.changed
	host.ThemeReadDark = defaultTheme.readDark
	host.ThemeCachePreferences = func(raw driver.Preferences) { defaultTheme.cachePreferences(raw) }
}

func needsApp(call string) {
	if host.NeedsApp != nil {
		host.NeedsApp(call)
	}
}

func hostReady() bool {
	return host.Backend != nil && host.OnMain != nil && host.IsMainThread != nil && host.Backend() != nil
}

// IsDark reports whether the app currently uses a dark appearance.
func IsDark() bool {
	needsApp("theme.IsDark")
	if v := defaultTheme.dark.Load(); v != 0 {
		return v == 2
	}
	if !hostReady() {
		return false
	}
	return host.OnMainValue(defaultTheme.readDark)
}

// SystemIsDark reports whether the underlying desktop OS appearance is dark,
// ignoring any app-level SetSource(Light) or SetSource(Dark) override. It is
// safe to call before App.Run (returning false when the backend is not ready).
func SystemIsDark() bool {
	if host.Initialized == nil || !host.Initialized() || !hostReady() {
		return false
	}
	return host.OnMainValue(func() bool {
		if host.Initialized == nil || !host.Initialized() || host.Backend == nil || host.Backend() == nil {
			return false
		}
		th := host.Backend().Theme()
		if st, ok := th.(interface{ SystemIsDark() bool }); ok {
			return st.SystemIsDark()
		}
		return th.IsDark()
	})
}

func (t *module) readDark() bool {
	if v := t.dark.Load(); v != 0 {
		return v == 2
	}
	if host.Backend == nil || host.Backend() == nil {
		return false
	}
	dark := host.Backend().Theme().IsDark()
	if dark {
		t.dark.Store(2)
	} else {
		t.dark.Store(1)
	}
	return dark
}

// Preferences returns the accent color and accessibility settings of the
// desktop, all read at once.
func Preferences() Prefs {
	needsApp("theme.Preferences")
	if p := defaultTheme.prefs.Load(); p != nil {
		return *p
	}
	if !hostReady() {
		return Prefs{TextScale: 1}
	}
	return host.OnMainValue(defaultTheme.readPreferences)
}

func (t *module) readPreferences() Prefs {
	if p := t.prefs.Load(); p != nil {
		return *p
	}
	if host.Backend == nil || host.Backend() == nil {
		return Prefs{TextScale: 1}
	}
	return t.cachePreferences(host.Backend().Theme().Preferences())
}

func (t *module) cachePreferences(raw driver.Preferences) Prefs {
	p := toPreferences(raw)
	t.prefs.Store(&p)
	return p
}

func (t *module) invalidate() {
	t.dark.Store(0)
	t.prefs.Store(nil)
}

func toPreferences(p driver.Preferences) Prefs {
	prefs := Prefs{
		Accent:             color.NRGBA{R: p.Accent.R, G: p.Accent.G, B: p.Accent.B, A: p.Accent.A},
		ReduceMotion:       p.ReduceMotion,
		ReduceTransparency: p.ReduceTransparency,
		HighContrast:       p.HighContrast,
		TextScale:          p.TextScale,
	}
	if prefs.TextScale <= 0 {
		prefs.TextScale = 1
	}
	return prefs
}

// Source returns the appearance override.
func Source() Mode {
	t := defaultTheme
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.source == "" {
		return System
	}
	return t.source
}

// SetSource forces a light or dark appearance, or follows the system.
func SetSource(m Mode) {
	t := defaultTheme
	if m == "" {
		m = System
	}
	t.mu.Lock()
	t.source = m
	t.mu.Unlock()
	if host.Initialized == nil || !host.Initialized() || host.OnMain == nil {
		return
	}
	host.OnMain(func() {
		if host.Initialized == nil || !host.Initialized() {
			return
		}
		t.invalidate()
		t.apply()
		if host.UpdateBackgrounds != nil {
			host.UpdateBackgrounds()
		}
		if host.ContentThemeChanged != nil {
			host.ContentThemeChanged()
		}
	})
}

func (t *module) apply() {
	t.mu.Lock()
	s := t.source
	t.mu.Unlock()
	if s != "" && host.Backend != nil {
		if b := host.Backend(); b != nil {
			b.Theme().SetSource(string(s))
		}
	}
}

// WindowButton identifies a standard window control button in a title bar.
type WindowButton string

// Standard window control buttons.
const (
	WindowButtonClose    WindowButton = "close"
	WindowButtonMinimize WindowButton = "minimize"
	WindowButtonMaximize WindowButton = "maximize"
)

// ButtonLayout describes the window controls the desktop puts in title bars.
type ButtonLayout struct {
	Start, End []WindowButton
}

// Has reports whether the desktop puts button (WindowButtonMinimize,
// WindowButtonMaximize, or WindowButtonClose) in title bars.
func (b ButtonLayout) Has(button WindowButton) bool {
	return slices.Contains(b.Start, button) || slices.Contains(b.End, button)
}

// Empty reports whether the desktop puts no buttons in title bars.
func (b ButtonLayout) Empty() bool { return len(b.Start) == 0 && len(b.End) == 0 }

func toWindowButtons(raw []string) []WindowButton {
	if len(raw) == 0 {
		return nil
	}
	out := make([]WindowButton, len(raw))
	for i, s := range raw {
		out[i] = WindowButton(s)
	}
	return out
}

// WindowButtons returns the window controls the desktop's title bars have.
func WindowButtons() ButtonLayout {
	needsApp("theme.WindowButtons")
	if !hostReady() {
		return defaultWindowButtons(runtime.GOOS)
	}
	if wb, ok := host.Backend().(driver.WindowButtonsBackend); ok {
		return host.OnMainValue(func() ButtonLayout {
			start, end := wb.WindowButtons()
			return ButtonLayout{Start: toWindowButtons(start), End: toWindowButtons(end)}
		})
	}
	return defaultWindowButtons(runtime.GOOS)
}

func defaultWindowButtons(goos string) ButtonLayout {
	if goos == "darwin" {
		return ButtonLayout{Start: []WindowButton{WindowButtonClose, WindowButtonMinimize, WindowButtonMaximize}}
	}
	return ButtonLayout{End: []WindowButton{WindowButtonMinimize, WindowButtonMaximize, WindowButtonClose}}
}

// OnUpdated is called when the effective appearance or desktop preferences
// change.
func OnUpdated(fn func()) (off func()) { return defaultTheme.onUpdated.Add(fn, false) }

func (t *module) changed() {
	host.Fire(&t.onUpdated)
}
