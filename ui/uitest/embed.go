package uitest

import (
	"context"
	"image"
	"slices"
	"sync"

	"ekesti.dev/etch/gfx/geom"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// MockNativeViewPlacement captures a single embedded native view placement
// delivered to a MockNativeViewHost.
type MockNativeViewPlacement struct {
	View          *MockNativeView
	Frame, Clip   geom.RectF
	Width, Height float64
	Radii         [4]float64
	Opacity       float64
	Covers        []geom.RectF
}

// MockNativeViewHost captures embedded native view placements, surface opacity
// transitions, and synthetic native-view input events for a TestRoot without
// requiring real OS windows.
type MockNativeViewHost struct {
	tv *TestRoot

	mu          sync.Mutex
	views       map[osinput.EmbeddedView]*MockNativeView
	placed      []MockNativeViewPlacement
	placeCalls  int
	opaque      bool
	opaqueCalls []bool
}

// MockNativeView is an in-memory ui.NativeViewHandle hosted by MockNativeViewHost.
type MockNativeView struct {
	host *MockNativeViewHost
	ev   *mockEmbeddedView
}

var _ ui.NativeViewHandle = (*MockNativeView)(nil)

type mockEmbeddedView struct {
	mu           sync.Mutex
	focused      bool
	focusCalls   int
	blurCalls    int
	tabIntoCalls []bool
	destroyed    bool
	snapshotter  osinput.NativeViewSnapshotter
}

var (
	_ osinput.EmbeddedView         = (*mockEmbeddedView)(nil)
	_ osinput.SnapshotEmbeddedView = (*mockEmbeddedView)(nil)
)

func (m *mockEmbeddedView) Focus() {
	m.mu.Lock()
	if !m.destroyed {
		m.focused = true
		m.focusCalls++
	}
	m.mu.Unlock()
}

func (m *mockEmbeddedView) Blur() {
	m.mu.Lock()
	if !m.destroyed {
		m.focused = false
		m.blurCalls++
	}
	m.mu.Unlock()
}

func (m *mockEmbeddedView) TabInto(back bool) {
	m.mu.Lock()
	if !m.destroyed {
		m.focused = true
		m.tabIntoCalls = append(m.tabIntoCalls, back)
	}
	m.mu.Unlock()
}

func (m *mockEmbeddedView) Close() {
	m.mu.Lock()
	m.destroyed = true
	m.focused = false
	m.snapshotter = nil
	m.mu.Unlock()
}

func (m *mockEmbeddedView) Snapshotter() osinput.NativeViewSnapshotter {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.destroyed {
		return nil
	}
	return m.snapshotter
}

// EnableNativeViews attaches a mock embedded-view host to tv via its Surface
// bridge so tests can mount ui.NativeView and inspect PlaceViews, SetOpaque,
// Covers, focus/Tab loops, and native-view input routing headlessly.
func (tv *TestRoot) EnableNativeViews() *MockNativeViewHost {
	h := &MockNativeViewHost{
		tv:     tv,
		views:  make(map[osinput.EmbeddedView]*MockNativeView, 4),
		opaque: true,
	}
	if tv == nil || tv.harness == nil || tv.harness.surface == nil {
		return h
	}
	tv.harness.surface.SetNativeViewTestHost(
		func(handle any) osinput.EmbeddedView {
			mv, ok := handle.(*MockNativeView)
			if !ok || mv == nil || mv.host != h || mv.IsDestroyed() {
				return nil
			}
			return mv.ev
		},
		func(views []rt.NativeViewPlacement) {
			h.recordPlaceViews(views)
		},
		func(opaque bool) {
			h.mu.Lock()
			h.opaque = opaque
			h.opaqueCalls = append(h.opaqueCalls, opaque)
			h.mu.Unlock()
		},
	)
	return h
}

func (h *MockNativeViewHost) recordPlaceViews(views []rt.NativeViewPlacement) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.placeCalls++
	if len(views) == 0 {
		clear(h.placed)
		h.placed = h.placed[:0]
		return
	}
	out := make([]MockNativeViewPlacement, len(views))
	for i, p := range views {
		var covers []geom.RectF
		if len(p.Covers) > 0 {
			covers = slices.Clone(p.Covers)
		}
		out[i] = MockNativeViewPlacement{
			View:    h.views[p.View],
			Frame:   p.Frame,
			Clip:    p.Clip,
			Width:   p.Width,
			Height:  p.Height,
			Radii:   p.Radii,
			Opacity: p.Opacity,
			Covers:  covers,
		}
	}
	h.placed = out
}

// NewView creates a live MockNativeView owned by h for mounting in ui.NativeView.
func (h *MockNativeViewHost) NewView() *MockNativeView {
	ev := &mockEmbeddedView{}
	mv := &MockNativeView{host: h, ev: ev}
	if h != nil {
		h.mu.Lock()
		h.views[ev] = mv
		h.mu.Unlock()
	}
	return mv
}

// Placed returns a deep copy of the latest placements delivered to PlaceViews.
func (h *MockNativeViewHost) Placed() []MockNativeViewPlacement {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.placed) == 0 {
		return nil
	}
	out := make([]MockNativeViewPlacement, len(h.placed))
	for i, p := range h.placed {
		if len(p.Covers) > 0 {
			p.Covers = slices.Clone(p.Covers)
		}
		out[i] = p
	}
	return out
}

// PlaceCalls returns the number of PlaceViews invocations recorded by h.
func (h *MockNativeViewHost) PlaceCalls() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.placeCalls
}

// Opaque returns the latest RenderHost.SetOpaque value recorded by h.
func (h *MockNativeViewHost) Opaque() bool {
	if h == nil {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.opaque
}

// OpaqueCalls returns a copy of every SetOpaque transition recorded by h.
func (h *MockNativeViewHost) OpaqueCalls() []bool {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool(nil), h.opaqueCalls...)
}

// Press dispatches a synthetic ViewPress event for v at surface DIPs (x, y).
func (h *MockNativeViewHost) Press(v *MockNativeView, x, y float64, button int, mods input.Modifiers) {
	if h == nil || h.tv == nil || h.tv.view == nil || h.tv.harness == nil {
		return
	}
	if !h.tv.harness.steppedAny {
		h.tv.harness.StepFrame(0)
	}
	var ev osinput.EmbeddedView
	if v != nil && !v.IsDestroyed() {
		ev = v.ev
		if button == 0 {
			v.ev.mu.Lock()
			if !v.ev.destroyed {
				v.ev.focused = true
			}
			v.ev.mu.Unlock()
		}
	}
	uibridge.DispatchEvent(h.tv.view, osinput.SurfaceEvent{
		Kind:      osinput.ViewPress,
		X:         x,
		Y:         y,
		Button:    button,
		Mods:      mods,
		View:      ev,
		Timestamp: h.tv.harness.now,
	})
}

// Key dispatches a synthetic ViewKey event bubbling an unhandled key press from v.
func (h *MockNativeViewHost) Key(v *MockNativeView, key, physical input.Key, code input.KeyCode, mods input.Modifiers, repeat bool) {
	if h == nil || h.tv == nil || h.tv.view == nil || h.tv.harness == nil {
		return
	}
	if !h.tv.harness.steppedAny {
		h.tv.harness.StepFrame(0)
	}
	var ev osinput.EmbeddedView
	if v != nil && !v.IsDestroyed() {
		ev = v.ev
	}
	uibridge.DispatchEvent(h.tv.view, osinput.SurfaceEvent{
		Kind:        osinput.ViewKey,
		Key:         key,
		PhysicalKey: physical,
		Code:        code,
		Mods:        mods,
		Repeat:      repeat,
		View:        ev,
		Timestamp:   h.tv.harness.now,
	})
}

// TabOut dispatches a synthetic ViewTabOut event as Tab/Shift+Tab leaves v.
func (h *MockNativeViewHost) TabOut(v *MockNativeView, back bool) {
	if h == nil || h.tv == nil || h.tv.view == nil || h.tv.harness == nil {
		return
	}
	if !h.tv.harness.steppedAny {
		h.tv.harness.StepFrame(0)
	}
	var ev osinput.EmbeddedView
	if v != nil && !v.IsDestroyed() {
		ev = v.ev
		v.ev.mu.Lock()
		v.ev.focused = false
		v.ev.mu.Unlock()
	}
	var mods input.Modifiers
	if back {
		mods = input.ModShift
	}
	uibridge.DispatchEvent(h.tv.view, osinput.SurfaceEvent{
		Kind:      osinput.ViewTabOut,
		Key:       input.KeyTab,
		Mods:      mods,
		View:      ev,
		Timestamp: h.tv.harness.now,
	})
}

func (v *MockNativeView) IsDestroyed() bool {
	if v == nil || v.ev == nil {
		return true
	}
	v.ev.mu.Lock()
	defer v.ev.mu.Unlock()
	return v.ev.destroyed
}

func (v *MockNativeView) Focus() {
	if v != nil && v.ev != nil {
		v.ev.Focus()
	}
}

func (v *MockNativeView) Blur() {
	if v != nil && v.ev != nil {
		v.ev.Blur()
	}
}

func (v *MockNativeView) Close() error {
	if v != nil && v.ev != nil {
		v.ev.Close()
	}
	return nil
}

// SetSnapshotter registers a synthetic snapshot callback for v used when
// testing composited screenshots and Window.Capture headlessly. Passing nil
// clears any previously registered snapshotter. Safe from any goroutine.
func (v *MockNativeView) SetSnapshotter(fn func(context.Context) (image.Image, error)) {
	if v == nil || v.ev == nil {
		return
	}
	v.ev.mu.Lock()
	if !v.ev.destroyed {
		v.ev.snapshotter = fn
	} else {
		v.ev.snapshotter = nil
	}
	v.ev.mu.Unlock()
}

// Focused reports whether v currently holds simulated native keyboard focus.
func (v *MockNativeView) Focused() bool {
	if v == nil || v.ev == nil {
		return false
	}
	v.ev.mu.Lock()
	defer v.ev.mu.Unlock()
	return v.ev.focused
}

// FocusCalls returns how many times Focus() was invoked on v.
func (v *MockNativeView) FocusCalls() int {
	if v == nil || v.ev == nil {
		return 0
	}
	v.ev.mu.Lock()
	defer v.ev.mu.Unlock()
	return v.ev.focusCalls
}

// BlurCalls returns how many times Blur() was invoked on v.
func (v *MockNativeView) BlurCalls() int {
	if v == nil || v.ev == nil {
		return 0
	}
	v.ev.mu.Lock()
	defer v.ev.mu.Unlock()
	return v.ev.blurCalls
}

// TabIntoCalls returns the sequence of back flags passed to TabInto on v.
func (v *MockNativeView) TabIntoCalls() []bool {
	if v == nil || v.ev == nil {
		return nil
	}
	v.ev.mu.Lock()
	defer v.ev.mu.Unlock()
	return append([]bool(nil), v.ev.tabIntoCalls...)
}
