package mock

import (
	"slices"
	"sync"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
)

// EmbeddedView is an in-memory driver.EmbeddedView hosted by mock.Surface.
type EmbeddedView struct {
	s      *Surface
	handle uintptr

	mu             sync.Mutex
	handles        driver.EmbeddedViewHandles
	focused        bool
	focusCalls     int
	blurCalls      int
	tabIntoCalls   []bool
	closed         bool
	delegate       driver.ViewInputDelegate
	cursorNotified int
}

var (
	_ driver.EmbeddedView          = (*EmbeddedView)(nil)
	_ driver.NativeEmbeddedView    = (*EmbeddedView)(nil)
	_ driver.DelegatedEmbeddedView = (*EmbeddedView)(nil)
)

// SetUnsupportedViews makes EmbedView return driver.ErrUnsupported and omits
// driver.CapEmbeddedViews from Caps() so tests can verify Linux/unsupported paths.
func (s *Surface) SetUnsupportedViews(unsupported bool) {
	s.mu.Lock()
	s.unsupportedViews = unsupported
	s.mu.Unlock()
}

// EmbedView creates a mock embedded view under s.
func (s *Surface) EmbedView(view uintptr) (driver.EmbeddedView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsupportedViews {
		return nil, driver.ErrUnsupported
	}
	ev := &EmbeddedView{
		s:      s,
		handle: view,
		handles: driver.EmbeddedViewHandles{
			NSView: view,
			Visual: view,
		},
	}
	s.embeddedViews = append(s.embeddedViews, ev)
	return ev, nil
}

// PlaceViews records the latest embedded view placements on s.
func (s *Surface) PlaceViews(views []driver.ViewPlacement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.placeCalls++
	if len(views) == 0 {
		clear(s.placedViews)
		s.placedViews = s.placedViews[:0]
		return
	}
	cloned := make([]driver.ViewPlacement, len(views))
	for i, p := range views {
		if len(p.Covers) > 0 {
			p.Covers = slices.Clone(p.Covers)
		}
		cloned[i] = p
	}
	s.placedViews = cloned
}

// EmbeddedViews returns a snapshot of views created via EmbedView on s.
func (s *Surface) EmbeddedViews() []*EmbeddedView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*EmbeddedView(nil), s.embeddedViews...)
}

// PlacedViews returns a deep copy of the last placements delivered to PlaceViews.
func (s *Surface) PlacedViews() []driver.ViewPlacement {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.placedViews) == 0 {
		return nil
	}
	out := make([]driver.ViewPlacement, len(s.placedViews))
	for i, p := range s.placedViews {
		if len(p.Covers) > 0 {
			p.Covers = slices.Clone(p.Covers)
		}
		out[i] = p
	}
	return out
}

// PlaceCalls returns the number of PlaceViews invocations recorded on s.
func (s *Surface) PlaceCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.placeCalls
}

func (e *EmbeddedView) Focus() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.focused = true
	e.focusCalls++
	d := e.delegate
	e.mu.Unlock()
	if d != nil {
		d.Focus()
	}
}

func (e *EmbeddedView) Blur() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.focused = false
	e.blurCalls++
	e.mu.Unlock()
}

func (e *EmbeddedView) TabInto(back bool) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.focused = true
	e.tabIntoCalls = append(e.tabIntoCalls, back)
	d := e.delegate
	e.mu.Unlock()
	if d != nil {
		d.TabInto(back)
	}
}

func (e *EmbeddedView) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	e.focused = false
	s := e.s
	e.mu.Unlock()
	if s != nil {
		s.mu.Lock()
		s.placedViews = slices.DeleteFunc(s.placedViews, func(p driver.ViewPlacement) bool {
			return p.View == driver.EmbeddedView(e)
		})
		s.mu.Unlock()
	}
}

func (e *EmbeddedView) NativeHandles() driver.EmbeddedViewHandles {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return driver.EmbeddedViewHandles{}
	}
	return e.handles
}

// SetHandles overrides the handles returned by NativeHandles in tests.
func (e *EmbeddedView) SetHandles(h driver.EmbeddedViewHandles) {
	e.mu.Lock()
	e.handles = h
	e.mu.Unlock()
}

func (e *EmbeddedView) SetInputDelegate(d driver.ViewInputDelegate) driver.ViewInputHost {
	e.mu.Lock()
	e.delegate = d
	e.mu.Unlock()
	return &mockViewInputHost{v: e}
}

func (e *EmbeddedView) Handle() uintptr { return e.handle }

func (e *EmbeddedView) Focused() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.focused
}

func (e *EmbeddedView) FocusCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.focusCalls
}

func (e *EmbeddedView) BlurCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.blurCalls
}

func (e *EmbeddedView) TabIntoCalls() []bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]bool(nil), e.tabIntoCalls...)
}

func (e *EmbeddedView) Closed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

func (e *EmbeddedView) Delegate() driver.ViewInputDelegate {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.delegate
}

func (e *EmbeddedView) CursorNotified() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cursorNotified
}

type mockViewInputHost struct {
	v *EmbeddedView
}

func (h *mockViewInputHost) NotifyCursorChanged() {
	h.v.mu.Lock()
	closed := h.v.closed
	if !closed {
		h.v.cursorNotified++
	}
	h.v.mu.Unlock()
}

func (h *mockViewInputHost) TabOut(back bool) {
	h.v.mu.Lock()
	closed := h.v.closed
	h.v.focused = false
	s := h.v.s
	h.v.mu.Unlock()
	if closed || s == nil {
		return
	}
	ev := driver.SurfaceEvent{Kind: driver.ViewTabOut, Key: driver.KeyTab, View: h.v}
	if back {
		ev.Mods = driver.ModShift
	}
	s.Send(ev)
}

func (h *mockViewInputHost) UnhandledKey(key driver.Key, physical driver.Key, code input.KeyCode, mods driver.Modifiers, repeat bool) {
	h.v.mu.Lock()
	closed := h.v.closed
	s := h.v.s
	h.v.mu.Unlock()
	if closed || s == nil {
		return
	}
	s.Send(driver.SurfaceEvent{
		Kind:        driver.ViewKey,
		Key:         key,
		PhysicalKey: physical,
		Code:        code,
		Mods:        mods,
		Repeat:      repeat,
		View:        h.v,
	})
}
