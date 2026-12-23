package uitest

import (
	"time"

	"ekesti.dev/etch/gfx/geom"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/ui"
)

// MockFlyoutHost captures OS flyouts opened by a TestView through the real
// Surface flyout host bridge without exposing test hooks on ui.View.
type MockFlyoutHost struct {
	Opened []*MockFlyout
}

type mockBeforeCloseSub struct {
	id uint64
	fn func() bool
}

type mockCloseSub struct {
	id uint64
	fn func()
}

// MockFlyout represents one OS flyout window opened by a TestView.
type MockFlyout struct {
	Spec    ui.FlyoutSpec
	Parent  *MockFlyout
	host    *MockFlyoutHost
	surface *rt.Surface
	Width   float64
	Height  float64
	Shown   bool
	Focused bool
	Closed   bool
	now      time.Duration
	lastWall time.Time

	fit           func() bool
	changed       func()
	dispatch      func(osinput.SurfaceEvent)
	detach        func()
	nextSub       uint64
	onBeforeClose []mockBeforeCloseSub
	onClosed      []mockCloseSub
}

// mockFlyoutAdapter adapts *MockFlyout to internal rt.Flyout so MockFlyout's
// public API uses geom.RectF instead of leaking rt.Flyout's [4]float64.
type mockFlyoutAdapter struct {
	f *MockFlyout
}

func (a *mockFlyoutAdapter) Show(focus bool)              { a.f.Show(focus) }
func (a *mockFlyoutAdapter) Focus()                       { a.f.Focus() }
func (a *mockFlyoutAdapter) Invalidate()                  { a.f.Invalidate() }
func (a *mockFlyoutAdapter) Close()                       { a.f.Close() }
func (a *mockFlyoutAdapter) OnBeforeClose(fn func() bool) { _ = a.f.OnBeforeClose(fn) }
func (a *mockFlyoutAdapter) OnClosed(fn func())           { _ = a.f.OnClosed(fn) }
func (a *mockFlyoutAdapter) SetAnchor(r [4]float64) {
	a.f.SetAnchor(geom.RectF{X: r[0], Y: r[1], W: r[2], H: r[3]})
}

// EnableFlyouts attaches a mock OS flyout host to tv via its real Surface
// flyout host bridge so external tests can verify OS flyout menus.
func (tv *TestRoot) EnableFlyouts() *MockFlyoutHost {
	host := &MockFlyoutHost{}
	surf := tv.harness.surface
	env := surf.Env()
	surf.AttachFlyoutHost(env, func(spec rt.FlyoutSpec, child *rt.Surface) rt.Flyout {
		var parent *MockFlyout
		if p, ok := spec.Parent.(*mockFlyoutAdapter); ok {
			parent = p.f
		}
		f := &MockFlyout{
			Spec: ui.FlyoutSpec{
				Anchor:    geom.RectF{X: spec.Anchor[0], Y: spec.Anchor[1], W: spec.Anchor[2], H: spec.Anchor[3]},
				Side:      ui.AnchorSide(spec.Side),
				Align:     ui.AnchorAlign(spec.Align),
				Gap:       spec.Gap,
				Material:  spec.Material,
				Radius:    float32(spec.Radius),
				FadeIn:    spec.FadeIn,
				Focusable: spec.Focusable,
				Popover:   spec.Popover,
				Shadow:    spec.Shadow,
				MinWidth:  spec.MinWidth,
				MinHeight: spec.MinHeight,
				MaxWidth:  spec.MaxWidth,
				MaxHeight: spec.MaxHeight,
			},
			Parent:  parent,
			host:    host,
			surface: child,
			Width:   360,
			Height:  320,
		}
		childEnv := surf.Env()
		childEnv.ShowsMaterial = spec.Material
		childEnv.AccessibilityOn = true
		if child != nil {
			f.fit, f.changed, f.dispatch, f.detach = child.AttachFlyoutChild(
				childEnv,
				func() (float64, float64) { return float64(spec.MinWidth), float64(spec.MaxWidth) },
				func(w, h float64) { f.Width, f.Height = w, h },
			)
		}
		f.lastWall = time.Now()
		f.now = max(time.Since(osinput.FrameEpoch), time.Millisecond)
		host.Opened = append(host.Opened, f)
		return &mockFlyoutAdapter{f: f}
	})
	return host
}

func (f *MockFlyout) Show(focus bool) {
	f.Shown = true
	if f.fit != nil {
		f.fit()
	}
	f.stepFrame(0)
	if focus {
		f.Focus()
	}
}
func (f *MockFlyout) Focus() {
	if f == nil || f.Closed {
		return
	}
	if f.host != nil {
		for _, other := range f.host.Opened {
			if other != f && other.Focused && !other.Closed {
				other.Focused = false
				if other.dispatch != nil {
					other.dispatch(osinput.SurfaceEvent{Kind: osinput.SurfaceBlur})
				}
			}
		}
	}
	if !f.Focused {
		f.Focused = true
		if f.dispatch != nil {
			f.dispatch(osinput.SurfaceEvent{Kind: osinput.SurfaceFocus})
		}
	}
}
func (f *MockFlyout) SetAnchor(a geom.RectF) {
	f.Spec.Anchor = a
}
func (f *MockFlyout) Invalidate() {
	if f.changed != nil {
		f.changed()
	}
	f.stepFrame(0)
}
func (f *MockFlyout) Close() {
	if f.Closed {
		return
	}
	before := append([]mockBeforeCloseSub(nil), f.onBeforeClose...)
	for _, s := range before {
		if s.fn != nil && !s.fn() {
			return
		}
	}
	f.Closed = true
	f.Focused = false
	if f.detach != nil {
		f.detach()
	}
	subs := append([]mockCloseSub(nil), f.onClosed...)
	f.onClosed = nil
	f.onBeforeClose = nil
	for _, s := range subs {
		if s.fn != nil {
			s.fn()
		}
	}
}
func (f *MockFlyout) OnBeforeClose(fn func() bool) (off func()) {
	if f == nil || fn == nil || f.Closed {
		return func() {}
	}
	f.nextSub++
	id := f.nextSub
	f.onBeforeClose = append(f.onBeforeClose, mockBeforeCloseSub{id: id, fn: fn})
	return func() {
		for i, s := range f.onBeforeClose {
			if s.id == id {
				f.onBeforeClose = append(f.onBeforeClose[:i], f.onBeforeClose[i+1:]...)
				break
			}
		}
	}
}
func (f *MockFlyout) OnClosed(fn func()) (off func()) {
	if f == nil || fn == nil || f.Closed {
		return func() {}
	}
	f.nextSub++
	id := f.nextSub
	f.onClosed = append(f.onClosed, mockCloseSub{id: id, fn: fn})
	return func() {
		for i, s := range f.onClosed {
			if s.id == id {
				f.onClosed = append(f.onClosed[:i], f.onClosed[i+1:]...)
				break
			}
		}
	}
}

func (f *MockFlyout) stepFrame(dt time.Duration) {
	if f.surface == nil || f.Closed {
		return
	}
	if dt < 0 {
		dt = 0
	}
	nowWall := time.Now()
	if !f.lastWall.IsZero() {
		if elapsed := nowWall.Sub(f.lastWall); elapsed > 0 {
			f.now += elapsed
		}
	}
	f.lastWall = nowWall
	if wall := time.Since(osinput.FrameEpoch); wall > f.now {
		f.now = wall
	}
	f.now += dt
	if f.Width > 0 && f.Height > 0 {
		f.surface.Resize(float32(f.Width), float32(f.Height), f.surface.Scale())
	}
	if f.dispatch != nil {
		f.dispatch(osinput.SurfaceEvent{Kind: osinput.SurfaceFrame, Timestamp: f.now})
		return
	}
	f.surface.StepFrame(dt, f.now)
}

// StepFrame advances the flyout's virtual clock (default 16ms when dt is omitted)
// and drives a layout/emit/render tick on the flyout's child surface.
func (f *MockFlyout) StepFrame(dt ...time.Duration) {
	step := 16 * time.Millisecond
	if len(dt) > 0 {
		step = dt[0]
	}
	f.stepFrame(step)
}

// DispatchEvent delivers an input event to the flyout's child view.
func (f *MockFlyout) DispatchEvent(ev Event) {
	if f.dispatch != nil && !f.Closed {
		f.dispatch(toOSSurfaceEvent(ev))
	}
}

// AccessTree returns the flyout's current accessibility tree snapshot.
func (f *MockFlyout) AccessTree() *AccessTree {
	if f.surface == nil {
		return nil
	}
	return fromOSAccessTree(f.surface.AccessTree())
}
