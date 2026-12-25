//go:build windows && (amd64 || arm64)

package windows

import (
	"errors"
	"math"
	"runtime"
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/d3d12"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
)

type embedTestDelegate struct {
	boundsCalls []embedBoundsCall
	visualCalls [][2]uintptr
	mouseCalls  []embedMouseCall
	dragCalls   []embedDragCall

	mouseResult   func(msg uint32, keys uint16, data uint32, lx, ly int32) bool
	cursorHandle  uintptr
	cursorOK      bool
	focused       bool
	focusCalls    int
	tabIntoCalls  []bool
	dragAcceptEff uint32
	dragAccept    bool
}

type embedBoundsCall struct {
	left, top, right, bottom int32
	dpi                      int
	visible                  bool
}

type embedMouseCall struct {
	msg    uint32
	keys   uint16
	data   uint32
	lx, ly int32
}

type embedDragCall struct {
	kind   string
	data   uintptr
	keys   uint32
	lx, ly int32
}

func (d *embedTestDelegate) SetBounds(left, top, right, bottom int32, dpi int, visible bool) {
	d.boundsCalls = append(d.boundsCalls, embedBoundsCall{left, top, right, bottom, dpi, visible})
}

func (d *embedTestDelegate) OnVisualChanged(device, visual uintptr) {
	d.visualCalls = append(d.visualCalls, [2]uintptr{device, visual})
}

func (d *embedTestDelegate) OnMouse(msg uint32, keys uint16, data uint32, localX, localY int32) bool {
	d.mouseCalls = append(d.mouseCalls, embedMouseCall{msg, keys, data, localX, localY})
	if d.mouseResult != nil {
		return d.mouseResult(msg, keys, data, localX, localY)
	}
	return true
}

func (d *embedTestDelegate) Cursor() (uintptr, bool) { return d.cursorHandle, d.cursorOK }
func (d *embedTestDelegate) Focus()                  { d.focused = true; d.focusCalls++ }
func (d *embedTestDelegate) TabInto(back bool) {
	d.focused = true
	d.tabIntoCalls = append(d.tabIntoCalls, back)
}
func (d *embedTestDelegate) IsFocused() bool { return d.focused }

func (d *embedTestDelegate) DragEnter(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool {
	d.dragCalls = append(d.dragCalls, embedDragCall{"enter", dataObj, keys, localX, localY})
	if d.dragAccept {
		*effect = d.dragAcceptEff
		return true
	}
	return false
}

func (d *embedTestDelegate) DragOver(keys uint32, localX, localY int32, effect *uint32) bool {
	d.dragCalls = append(d.dragCalls, embedDragCall{"over", 0, keys, localX, localY})
	if d.dragAccept {
		*effect = d.dragAcceptEff
		return true
	}
	return false
}

func (d *embedTestDelegate) DragLeave() {
	d.dragCalls = append(d.dragCalls, embedDragCall{kind: "leave"})
}

func (d *embedTestDelegate) Drop(dataObj uintptr, keys uint32, localX, localY int32, effect *uint32) bool {
	d.dragCalls = append(d.dragCalls, embedDragCall{"drop", dataObj, keys, localX, localY})
	if d.dragAccept {
		*effect = d.dragAcceptEff
		return true
	}
	return false
}

type embedTestHandler struct {
	driver.WindowHandler
	fn func(driver.SurfaceEvent) driver.EventOutcome
}

func (h embedTestHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if h.fn != nil {
		return h.fn(ev)
	}
	return driver.OutcomeIgnored
}

func newSyntheticEmbedSurface(t *testing.T, noRedirect bool, dpi int, onEvent func(driver.SurfaceEvent)) *surface {
	t.Helper()
	origAvail := embedDCompAvailable
	origNewLayer := newEmbedLayerFn
	t.Cleanup(func() {
		embedDCompAvailable = origAvail
		newEmbedLayerFn = origNewLayer
	})
	embedDCompAvailable = func() bool { return true }
	newEmbedLayerFn = func(hwnd uintptr) (*embedLayer, error) {
		return &embedLayer{hwnd: hwnd, lostFn: func() bool { return false }}, nil
	}
	b := New()
	w := &window{
		b:          b,
		noRedirect: noRedirect,
		opts:       &driver.WindowOptions{},
		h: embedTestHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
			if onEvent != nil {
				onEvent(ev)
			}
			if ev.Kind == driver.DragRegionAt {
				return driver.OutcomeIgnored
			}
			return driver.OutcomeHandled
		}},
	}
	s := &surface{w: w}
	s.cachedDPI.Store(int32(dpi))
	w.surface = s
	return s
}

func TestEmbedOpaqueUpgradeTriggersSurfaceRenew(t *testing.T) {
	var events []driver.SurfaceEvent
	s := newSyntheticEmbedSurface(t, false, 96, func(ev driver.SurfaceEvent) {
		events = append(events, ev)
	})
	s.pixels = true
	s.lastPix = make([]byte, 16)

	if s.viaComposition() {
		t.Fatal("opaque surface unexpectedly viaComposition before EmbedView")
	}
	v1, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("first EmbedView(0) failed: %v", err)
	}
	if !s.viaComposition() {
		t.Fatal("expected viaComposition() == true after EmbedView")
	}
	if s.pixels || s.lastPix != nil {
		t.Fatal("expected GDI pixel cache cleared on composition upgrade")
	}
	if len(events) != 1 || events[0].Kind != driver.SurfaceRenew {
		t.Fatalf("events after first EmbedView = %v, want [SurfaceRenew]", events)
	}

	// Second EmbedView must not emit a redundant SurfaceRenew.
	v2, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("second EmbedView(0) failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("second EmbedView emitted extra events: %v", events)
	}

	// Closing views keeps the non-topmost layer alive until window destroy.
	v1.Close()
	v2.Close()
	if !s.viaComposition() {
		t.Fatal("closing embedded views unexpectedly dropped viaComposition before destroy")
	}

	// Already-noRedirect windows must not emit SurfaceRenew on EmbedView.
	events = nil
	s2 := newSyntheticEmbedSurface(t, true, 96, func(ev driver.SurfaceEvent) {
		events = append(events, ev)
	})
	v3, err := s2.EmbedView(0)
	if err != nil {
		t.Fatalf("noRedirect EmbedView(0) failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("noRedirect window unexpectedly emitted %v", events)
	}
	v3.Close()
	s2.closeEmbeddedViews()
}

func TestEmbedPlaceViewsZeroAlloc(t *testing.T) {
	s := newSyntheticEmbedSurface(t, false, 96, nil)

	// Unchanged empty PlaceViews on a surface with no embedded views: 0 allocs.
	s.PlaceViews(nil)
	if allocs := testing.AllocsPerRun(20, func() {
		s.PlaceViews(nil)
	}); allocs != 0 {
		t.Fatalf("unchanged empty PlaceViews allocs = %v, want 0", allocs)
	}

	ev, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView failed: %v", err)
	}
	del := &embedTestDelegate{}
	ev.(driver.DelegatedEmbeddedView).SetInputDelegate(del)

	views := []driver.ViewPlacement{{
		View:    ev,
		Frame:   driver.RectF{X: 10, Y: 20, W: 300, H: 200},
		Clip:    driver.RectF{X: 10, Y: 20, W: 300, H: 200},
		Radii:   [4]float64{8, 8, 8, 8},
		Opacity: 1,
		Covers:  []driver.RectF{{X: 20, Y: 30, W: 60, H: 40}},
	}}
	s.PlaceViews(views)
	if len(del.boundsCalls) != 1 {
		t.Fatalf("initial SetBounds calls = %d, want 1", len(del.boundsCalls))
	}

	// Steady-state unchanged PlaceViews: strictly 0 allocs and no redundant SetBounds.
	if allocs := testing.AllocsPerRun(50, func() {
		s.PlaceViews(views)
	}); allocs != 0 {
		t.Fatalf("unchanged PlaceViews allocs = %v, want 0", allocs)
	}
	if len(del.boundsCalls) != 1 {
		t.Fatalf("unchanged PlaceViews invoked SetBounds again (%d calls)", len(del.boundsCalls))
	}

	// Alternating two placements with Covers reuses flat embedCoversBuf with 0 allocs.
	viewsAlt := []driver.ViewPlacement{{
		View:    ev,
		Frame:   driver.RectF{X: 12, Y: 24, W: 300, H: 200},
		Clip:    driver.RectF{X: 12, Y: 24, W: 300, H: 200},
		Radii:   [4]float64{8, 8, 8, 8},
		Opacity: 1,
		Covers:  []driver.RectF{{X: 24, Y: 34, W: 60, H: 40}},
	}}
	// Warm slice capacities once.
	s.PlaceViews(viewsAlt)
	s.PlaceViews(views)
	del.boundsCalls = del.boundsCalls[:0]
	// Replace delegate with nil during alloc probe so test slice append in delegate does not count.
	ev.(driver.DelegatedEmbeddedView).SetInputDelegate(nil)
	if allocs := testing.AllocsPerRun(50, func() {
		s.PlaceViews(viewsAlt)
		s.PlaceViews(views)
	}); allocs != 0 {
		t.Fatalf("warm alternating PlaceViews allocs = %v, want 0", allocs)
	}
	s.closeEmbeddedViews()
}

func TestEmbedMouseForwardingCoversAndCapture(t *testing.T) {
	var events []driver.SurfaceEvent
	// 144 DPI (1.5x scale) to verify DIP -> physical pixel -> scaled view-local pixel mapping.
	s := newSyntheticEmbedSurface(t, false, 144, func(ev driver.SurfaceEvent) {
		events = append(events, ev)
	})
	ev, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView failed: %v", err)
	}
	del := &embedTestDelegate{
		cursorHandle: 0xBEEF,
		cursorOK:     true,
		mouseResult: func(msg uint32, _ uint16, _ uint32, _, _ int32) bool {
			// Decline horizontal wheel to verify pass-through to Etch scroll.
			return msg != wmMouseHWheel
		},
	}
	host := ev.(driver.DelegatedEmbeddedView).SetInputDelegate(del)

	// Frame is scaled 2x relative to layout Size (Width=100, Height=50 -> Frame 200x100 DIPs).
	// At 1.5x DPI: Frame origin = (15, 30) px; layout size = (150, 75) px; visual scale = (2, 2).
	// Cover rect blocks DIPs [10..60, 20..60] (pixels [15..90, 30..90]).
	s.PlaceViews([]driver.ViewPlacement{{
		View:    ev,
		Frame:   driver.RectF{X: 10, Y: 20, W: 200, H: 100},
		Clip:    driver.RectF{X: 10, Y: 20, W: 200, H: 100},
		Width:   100,
		Height:  50,
		Radii:   [4]float64{20, 0, 0, 0},
		Opacity: 1,
		Covers:  []driver.RectF{{X: 10, Y: 20, W: 50, H: 40}},
	}})

	if len(del.boundsCalls) != 1 {
		t.Fatalf("SetBounds calls = %d, want 1", len(del.boundsCalls))
	}
	if b := del.boundsCalls[0]; b != (embedBoundsCall{left: 15, top: 30, right: 165, bottom: 105, dpi: 144, visible: true}) {
		t.Fatalf("SetBounds = %+v, want {15 30 165 105 144 true}", b)
	}

	makeLP := func(x, y int16) uintptr {
		return uintptr(uint16(x)) | uintptr(uint16(y))<<16
	}

	// 1. Point inside Cover rect -> NOT forwarded to delegate; goes to Etch surface.
	events = nil
	s.message(0, wmMouseMove, 0, makeLP(30, 45)) // DIP (20, 30) inside Cover [10..60, 20..60]
	if len(del.mouseCalls) != 0 {
		t.Fatalf("mouse over Cover unexpectedly forwarded: %+v", del.mouseCalls)
	}
	if len(events) != 1 || events[0].Kind != driver.PointerMove {
		t.Fatalf("expected Etch PointerMove over Cover, got %+v", events)
	}

	// 2. Point inside uncovered region -> forwarded with view-local scaled pixels!
	// Pixel (115, 110) -> offset from (15, 30) = (100, 80) -> /2 = (50, 40).
	events = nil
	s.message(0, wmMouseMove, 0, makeLP(115, 110))
	if len(del.mouseCalls) != 1 || del.mouseCalls[0] != (embedMouseCall{msg: wmMouseMove, lx: 50, ly: 40}) {
		t.Fatalf("mouse move forwarded = %+v, want [{wmMouseMove 0 0 50 40}]", del.mouseCalls)
	}
	// Etch also gets PointerMove so hovered Etch widgets clear.
	if len(events) != 1 || events[0].Kind != driver.PointerMove {
		t.Fatalf("expected hover-clearing PointerMove on Etch, got %+v", events)
	}
	// Touch finger over delegated embedded view bypasses touch gesture capture
	// without dispatching DragRegionAt; over Cover rect it queries DragRegionAt.
	events = nil
	if !s.leavesFinger(100, 75) {
		t.Fatal("expected leavesFinger == true over delegated embedded view")
	}
	if len(events) != 0 {
		t.Fatalf("leavesFinger over embedded view unexpectedly sent %+v", events)
	}
	if s.leavesFinger(20, 30) {
		t.Fatal("expected leavesFinger == false over Cover rect")
	}
	if len(events) != 1 || events[0].Kind != driver.DragRegionAt {
		t.Fatalf("expected DragRegionAt query over Cover rect, got %+v", events)
	}

	// 3. WM_SETCURSOR while hovered returns handled (1, true) and guards SetCursor.
	if r, ok := s.message(0, wmSetCursor, 0, htClient); r != 1 || !ok {
		t.Fatalf("wmSetCursor over embedded view = (%d, %v), want (1, true)", r, ok)
	}
	if !s.embedCursorActive() {
		t.Fatal("expected embedCursorActive() == true while hovered")
	}
	host.NotifyCursorChanged()

	// 4. Button down emits ViewPress (with View: ev), focuses delegate, captures, and forwards OnMouse.
	events = nil
	del.mouseCalls = nil
	s.message(0, wmLButtonDown, mkLButton, makeLP(115, 110))
	if len(events) != 1 || events[0].Kind != driver.ViewPress || events[0].View != ev || events[0].Button != 0 {
		t.Fatalf("expected ViewPress with View=ev, got %+v", events)
	}
	if !del.focused || del.focusCalls != 1 {
		t.Fatalf("expected delegate focused once, got focused=%v calls=%d", del.focused, del.focusCalls)
	}
	if s.embedCapture == nil {
		t.Fatal("expected embedCapture active on button down")
	}

	// 5. While captured, moving outside Frame still routes to captured view until button up.
	del.mouseCalls = nil
	s.message(0, wmMouseMove, mkLButton, makeLP(5, 5))
	if len(del.mouseCalls) != 1 || del.mouseCalls[0].msg != wmMouseMove {
		t.Fatalf("captured drag move not forwarded: %+v", del.mouseCalls)
	}
	del.mouseCalls = nil
	s.message(0, wmLButtonUp, 0, makeLP(5, 5))
	if s.embedCapture != nil {
		t.Fatal("embedCapture not released on button up")
	}
	// Button up + mouse leave since cursor ended outside the view.
	if len(del.mouseCalls) != 2 || del.mouseCalls[0].msg != wmLButtonUp || del.mouseCalls[1].msg != wmMouseLeave {
		t.Fatalf("button up outside view mouseCalls = %+v, want [wmLButtonUp, wmMouseLeave]", del.mouseCalls)
	}

	// 6. Wheel consumed vs wheel pass-through.
	del.mouseCalls = nil
	events = nil
	wpWheel := uintptr(uint32(120) << 16)
	s.message(0, wmMouseWheel, wpWheel, makeLP(115, 110))
	if len(del.mouseCalls) != 1 || del.mouseCalls[0].msg != wmMouseWheel || int32(del.mouseCalls[0].data) != 120 {
		t.Fatalf("wheel forwarded = %+v, want wheel delta 120", del.mouseCalls)
	}
	if len(events) != 0 {
		t.Fatalf("consumed wheel unexpectedly reached Etch: %+v", events)
	}

	// Declined horizontal wheel falls through to Etch PointerScroll.
	del.mouseCalls = nil
	events = nil
	s.message(0, wmMouseHWheel, wpWheel, makeLP(115, 110))
	if len(events) != 1 || events[0].Kind != driver.PointerScroll {
		t.Fatalf("declined hwheel did not fall through to PointerScroll: %+v", events)
	}

	// 7. Moving onto Cover sends wmMouseLeave to embedded view.
	del.mouseCalls = nil
	s.message(0, wmMouseMove, 0, makeLP(30, 45))
	if len(del.mouseCalls) != 1 || del.mouseCalls[0].msg != wmMouseLeave {
		t.Fatalf("moving onto Cover did not send wmMouseLeave: %+v", del.mouseCalls)
	}
	s.closeEmbeddedViews()
}

func TestEmbedFocusBlurTabOutAndUnhandledKey(t *testing.T) {
	var events []driver.SurfaceEvent
	s := newSyntheticEmbedSurface(t, false, 96, func(ev driver.SurfaceEvent) {
		events = append(events, ev)
	})
	ev, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView failed: %v", err)
	}
	del := &embedTestDelegate{}
	host := ev.(driver.DelegatedEmbeddedView).SetInputDelegate(del)

	// Unshown view ignores Focus/TabInto.
	ev.Focus()
	ev.TabInto(false)
	if del.focusCalls != 0 || len(del.tabIntoCalls) != 0 {
		t.Fatalf("hidden view should not focus/tabInto: focus=%d tab=%v", del.focusCalls, del.tabIntoCalls)
	}

	// Place visible, then Focus, TabInto, TabOut, UnhandledKey, Blur.
	s.PlaceViews([]driver.ViewPlacement{{
		View:    ev,
		Frame:   driver.RectF{X: 0, Y: 0, W: 200, H: 100},
		Clip:    driver.RectF{X: 0, Y: 0, W: 200, H: 100},
		Opacity: 1,
	}})
	ev.Focus()
	ev.TabInto(true)
	if del.focusCalls != 1 || len(del.tabIntoCalls) != 1 || !del.tabIntoCalls[0] {
		t.Fatalf("Focus/TabInto mismatch: focus=%d tab=%v", del.focusCalls, del.tabIntoCalls)
	}

	events = nil
	host.TabOut(false)
	host.TabOut(true)
	host.UnhandledKey(driver.KeyEscape, driver.KeyEscape, input.CodeEscape, driver.ModCtrl, true)
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}
	if events[0].Kind != driver.ViewTabOut || events[0].Key != driver.KeyTab || events[0].Mods != 0 || events[0].View != ev {
		t.Fatalf("forward TabOut event = %+v", events[0])
	}
	if events[1].Kind != driver.ViewTabOut || events[1].Key != driver.KeyTab || events[1].Mods != driver.ModShift || events[1].View != ev {
		t.Fatalf("backward TabOut event = %+v", events[1])
	}
	if events[2].Kind != driver.ViewKey || events[2].Key != driver.KeyEscape || events[2].Code != input.CodeEscape || events[2].Mods != driver.ModCtrl || !events[2].Repeat || events[2].View != ev {
		t.Fatalf("UnhandledKey event = %+v", events[2])
	}

	// Blur on focused view runs safely; hiding view updates delegate visible=false.
	ev.Blur()
	s.PlaceViews(nil)
	if last := del.boundsCalls[len(del.boundsCalls)-1]; last.visible {
		t.Fatalf("expected visible=false after PlaceViews(nil), got %+v", last)
	}

	// Close detaches and suppresses further host callbacks.
	ev.Close()
	events = nil
	host.TabOut(false)
	host.UnhandledKey(driver.KeyA, driver.KeyA, input.CodeKeyA, 0, false)
	if len(events) != 0 {
		t.Fatalf("closed view host still delivered events: %+v", events)
	}
	s.closeEmbeddedViews()
}

type recordingPostAppHandler struct {
	driver.AppHandler
	posted chan func()
}

func (h recordingPostAppHandler) Post(fn func()) bool {
	h.posted <- fn
	return true
}

func TestEmbedInputHostOffThreadMarshaling(t *testing.T) {
	var events []driver.SurfaceEvent
	s := newSyntheticEmbedSurface(t, false, 96, func(ev driver.SurfaceEvent) {
		events = append(events, ev)
	})
	posted := make(chan func(), 4)
	s.w.b.h = recordingPostAppHandler{posted: posted}

	ev, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView failed: %v", err)
	}
	events = nil // ignore initial SurfaceRenew from opaque->composed upgrade
	del := &embedTestDelegate{cursorHandle: 1, cursorOK: true}
	host := ev.(driver.DelegatedEmbeddedView).SetInputDelegate(del)

	// Run ViewInputHost methods from a dedicated OS thread distinct from mainThreadID.
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		host.NotifyCursorChanged()
		host.TabOut(true)
		host.UnhandledKey(driver.KeyEscape, driver.KeyEscape, input.CodeEscape, 0, false)
	}()
	<-done

	// Drain posted main-thread tasks (works whether the goroutine ran on a different
	// OS thread and posted, or happened to run on mainThreadID inline).
	for len(posted) > 0 {
		fn := <-posted
		fn()
	}
	if len(events) != 2 {
		t.Fatalf("events after off-thread host calls = %d, want 2 (%+v)", len(events), events)
	}
	if events[0].Kind != driver.ViewTabOut || events[0].Mods != driver.ModShift || events[0].View != ev {
		t.Fatalf("off-thread TabOut = %+v", events[0])
	}
	if events[1].Kind != driver.ViewKey || events[1].Key != driver.KeyEscape || events[1].View != ev {
		t.Fatalf("off-thread UnhandledKey = %+v", events[1])
	}
	s.closeEmbeddedViews()
}

func TestEmbedOLEDragDropDelegation(t *testing.T) {
	var events []driver.SurfaceEvent
	s := newSyntheticEmbedSurface(t, false, 96, func(ev driver.SurfaceEvent) {
		events = append(events, ev)
	})
	v1, _ := s.EmbedView(0)
	v2, _ := s.EmbedView(0)
	d1 := &embedTestDelegate{dragAccept: true, dragAcceptEff: dropEffectCopy}
	d2 := &embedTestDelegate{dragAccept: true, dragAcceptEff: dropEffectMove}
	v1.(driver.DelegatedEmbeddedView).SetInputDelegate(d1)
	v2.(driver.DelegatedEmbeddedView).SetInputDelegate(d2)

	s.PlaceViews([]driver.ViewPlacement{
		{
			View:    v1,
			Frame:   driver.RectF{X: 0, Y: 0, W: 100, H: 100},
			Clip:    driver.RectF{X: 0, Y: 0, W: 100, H: 100},
			Opacity: 1,
			Covers:  []driver.RectF{{X: 0, Y: 0, W: 20, H: 20}},
		},
		{
			View:    v2,
			Frame:   driver.RectF{X: 100, Y: 0, W: 100, H: 100},
			Clip:    driver.RectF{X: 100, Y: 0, W: 100, H: 100},
			Opacity: 1,
		},
	})

	dt := &dropTarget{s: s, drag: &driver.DataDragEvent{}}
	packPt := func(x, y int32) uintptr { return uintptr(uint32(x)) | uintptr(uint32(y))<<32 }

	// 1. Start over Cover [0..20, 0..20] -> routed to Etch surface.
	eff := uint32(dropEffectCopy | dropEffectMove)
	dt.dragOverTarget(0x111, mkControl, packPt(10, 10), uintptr(unsafe.Pointer(&eff)))
	if !dt.inSurface || dt.embedView != nil || len(d1.dragCalls) != 0 {
		t.Fatalf("drag over Cover misrouted: inSurface=%v embedView=%v d1=%+v", dt.inSurface, dt.embedView, d1.dragCalls)
	}

	// 2. Move onto v1 at (50, 40) -> Etch gets DataDragLeave, v1 gets DragEnter at local (50, 40).
	events = nil
	eff = dropEffectCopy | dropEffectMove
	dt.dragOverTarget(0x111, mkControl, packPt(50, 40), uintptr(unsafe.Pointer(&eff)))
	if eff != dropEffectCopy {
		t.Fatalf("v1 DragEnter effect = %d, want %d", eff, dropEffectCopy)
	}
	if len(events) != 1 || events[0].Kind != driver.DataDragLeave {
		t.Fatalf("expected DataDragLeave when moving from surface to v1, got %+v", events)
	}
	if len(d1.dragCalls) != 1 || d1.dragCalls[0] != (embedDragCall{"enter", 0x111, mkControl, 50, 40}) {
		t.Fatalf("d1 enter calls = %+v", d1.dragCalls)
	}

	// 3. Move within v1 -> DragOver.
	dt.dragOverTarget(0x111, mkShift, packPt(60, 45), uintptr(unsafe.Pointer(&eff)))
	if len(d1.dragCalls) != 2 || d1.dragCalls[1] != (embedDragCall{"over", 0, mkShift, 60, 45}) {
		t.Fatalf("d1 over calls = %+v", d1.dragCalls)
	}

	// 4. Move from v1 onto v2 at (130, 25) -> v1 gets DragLeave, v2 gets DragEnter at local (30, 25).
	eff = dropEffectCopy | dropEffectMove
	dt.dragOverTarget(0x111, 0, packPt(130, 25), uintptr(unsafe.Pointer(&eff)))
	if eff != dropEffectMove {
		t.Fatalf("v2 DragEnter effect = %d, want %d", eff, dropEffectMove)
	}
	if len(d1.dragCalls) != 3 || d1.dragCalls[2].kind != "leave" {
		t.Fatalf("d1 did not receive leave: %+v", d1.dragCalls)
	}
	if len(d2.dragCalls) != 1 || d2.dragCalls[0] != (embedDragCall{"enter", 0x111, 0, 30, 25}) {
		t.Fatalf("d2 enter calls = %+v", d2.dragCalls)
	}

	// 5. Drop on v2 -> v2 receives Drop at local (35, 30).
	eff = dropEffectMove
	dt.dropTarget(0x111, 0, packPt(135, 30), uintptr(unsafe.Pointer(&eff)))
	if eff != dropEffectMove || len(d2.dragCalls) != 2 || d2.dragCalls[1] != (embedDragCall{"drop", 0x111, 0, 35, 30}) {
		t.Fatalf("d2 drop calls = %+v eff=%d", d2.dragCalls, eff)
	}

	// 6. DragLeave on v1 delivers delegate DragLeave without spurious Etch DataDragLeave.
	d1.dragCalls = nil
	events = nil
	eff = dropEffectCopy
	dt.dragOverTarget(0x222, 0, packPt(50, 50), uintptr(unsafe.Pointer(&eff)))
	dt.dragLeaveTarget()
	if len(d1.dragCalls) != 2 || d1.dragCalls[1].kind != "leave" {
		t.Fatalf("d1 leave sequence = %+v", d1.dragCalls)
	}
	if len(events) != 0 {
		t.Fatalf("spurious Etch events on embedded DragLeave: %+v", events)
	}
	s.closeEmbeddedViews()
}

func TestEmbedDeviceLossRecovery(t *testing.T) {
	lost := false
	layerCreations := 0
	s := newSyntheticEmbedSurface(t, false, 96, nil)
	newEmbedLayerFn = func(hwnd uintptr) (*embedLayer, error) {
		layerCreations++
		return &embedLayer{
			hwnd:   hwnd,
			lostFn: func() bool { return lost },
		}, nil
	}
	s.w.b.surfaces[1] = s

	ev, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView failed: %v", err)
	}
	del := &embedTestDelegate{}
	ev.(driver.DelegatedEmbeddedView).SetInputDelegate(del)
	s.PlaceViews([]driver.ViewPlacement{{
		View:    ev,
		Frame:   driver.RectF{X: 0, Y: 0, W: 120, H: 80},
		Clip:    driver.RectF{X: 0, Y: 0, W: 120, H: 80},
		Opacity: 1,
	}})

	// D3D12 TDR where embedLayer stays valid must NOT tear down embedLayer.
	s.w.b.loseComposition(errors.New("d3d12 only TDR"))
	if s.embed == nil || s.embedNeedsRecover || len(del.visualCalls) != 0 {
		t.Fatalf("healthy embedLayer unexpectedly torn down: embed=%v needsRecover=%v visualCalls=%d", s.embed, s.embedNeedsRecover, len(del.visualCalls))
	}

	// DWM reset where embedLayer becomes lost triggers invalidation & recovery via recompose.
	lost = true
	s.w.b.loseComposition(errors.New("dwm reset"))
	if s.embed != nil || !s.embedNeedsRecover {
		t.Fatalf("expected embed invalidated on DWM reset: embed=%v needsRecover=%v", s.embed, s.embedNeedsRecover)
	}
	lost = false
	s.w.b.recompose()
	if s.embed == nil || s.embedNeedsRecover {
		t.Fatalf("expected embed recovered by recompose: embed=%v needsRecover=%v", s.embed, s.embedNeedsRecover)
	}
	if layerCreations != 2 {
		t.Fatalf("layerCreations = %d, want 2", layerCreations)
	}
	if len(del.visualCalls) != 1 {
		t.Fatalf("delegate OnVisualChanged calls = %d, want 1", len(del.visualCalls))
	}
	s.closeEmbeddedViews()
}

func TestEmbedClampCornerRadii(t *testing.T) {
	// Huge pill radii scale proportionally to fit width/height.
	got := clampCornerRadii(100, 40, [4]float32{999, 999, 999, 999})
	for i, r := range got {
		if math.Abs(float64(r-20)) > 1e-4 {
			t.Fatalf("pill corner[%d] = %v, want 20", i, r)
		}
	}
	// Negative/NaN/Inf values clamp safely to 0.
	got = clampCornerRadii(100, 100, [4]float32{-5, float32(math.NaN()), float32(math.Inf(1)), 12})
	if got != ([4]float32{0, 0, 0, 12}) {
		t.Fatalf("sanitized corners = %v, want [0 0 0 12]", got)
	}
}

func TestEmbedLateDelegateSync(t *testing.T) {
	s := newSyntheticEmbedSurface(t, false, 96, nil)
	v, err := s.EmbedView(0)
	if err != nil {
		t.Fatalf("EmbedView failed: %v", err)
	}
	s.PlaceViews([]driver.ViewPlacement{{
		View:    v,
		Frame:   driver.RectF{X: 10, Y: 20, W: 100, H: 50},
		Clip:    driver.RectF{X: 10, Y: 20, W: 100, H: 50},
		Opacity: 1,
	}})
	del := &embedTestDelegate{}
	v.(driver.DelegatedEmbeddedView).SetInputDelegate(del)
	if len(del.boundsCalls) != 1 || del.boundsCalls[0] != (embedBoundsCall{left: 10, top: 20, right: 110, bottom: 70, dpi: 96, visible: true}) {
		t.Fatalf("late SetInputDelegate boundsCalls = %+v, want immediate visible bounds", del.boundsCalls)
	}
	// Host visibility toggle notifies delegate without waiting for a new frame.
	s.w.state = sizeMinimized
	s.w.hwnd = 1 // enable non-headless visibility check
	s.syncEmbedVisibility()
	if len(del.boundsCalls) != 2 || del.boundsCalls[1].visible {
		t.Fatalf("after minimize boundsCalls = %+v, want visible=false", del.boundsCalls)
	}
	s.w.hwnd = 0
	v.Close()
	s.closeEmbeddedViews()
}

type noopWindowHandler struct {
	driver.WindowHandler
	onSurface func(driver.SurfaceEvent)
}

func (noopWindowHandler) ShouldClose() bool   { return true }
func (noopWindowHandler) Closed()             {}
func (noopWindowHandler) Focused()            {}
func (noopWindowHandler) Blurred()            {}
func (noopWindowHandler) MenuItemClicked(int) {}
func (noopWindowHandler) Resized()            {}
func (noopWindowHandler) Moved()              {}
func (noopWindowHandler) Minimized()          {}
func (noopWindowHandler) Restored()           {}
func (noopWindowHandler) Maximized()          {}
func (noopWindowHandler) Unmaximized()        {}
func (noopWindowHandler) EnteredFullScreen()  {}
func (noopWindowHandler) LeftFullScreen()     {}
func (noopWindowHandler) TitleBarChanged()    {}
func (h noopWindowHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if h.onSurface != nil {
		h.onSurface(ev)
	}
	return driver.OutcomeHandled
}

type liveEmbedAppHandler struct {
	driver.AppHandler
}

func (liveEmbedAppHandler) Ready()              {}
func (liveEmbedAppHandler) Dispatch()           {}
func (liveEmbedAppHandler) Post(fn func()) bool { fn(); return true }

// TestLiveWindowsDirectCompositionEmbed exercises real Win32 HWND creation,
// D3D12 CreateSwapChainForHwnd -> SurfaceRenew -> CreateSwapChainForComposition
// upgrade, non-topmost IDCompositionTarget visual hosting, rounded corners,
// opacity effect groups, swapchain/same-device/cross-device visual attachment,
// software compositor fallback, and DirectComposition device-loss recovery.
func TestLiveWindowsDirectCompositionEmbed(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	comInit(t)
	if !has(procDCompositionCreateDevice2) {
		t.Skip("DCompositionCreateDevice2 unavailable")
	}

	origBackend := theBackend
	b := New()
	if err := b.Init(liveEmbedAppHandler{}, driver.AppOptions{Name: "embed-live-test"}); err != nil {
		t.Fatalf("Backend.Init failed: %v", err)
	}
	defer func() {
		if h := b.appHwnd.Swap(0); h != 0 {
			procDestroyWindow.Call(h)
		}
		theBackend = origBackend
	}()

	var renewCount int
	dw, err := b.NewWindow(&driver.WindowOptions{
		Title:     "EmbedLiveTest",
		Width:     320,
		Height:    240,
		Resizable: true,
		Surface:   true,
	}, noopWindowHandler{
		onSurface: func(ev driver.SurfaceEvent) {
			if ev.Kind == driver.SurfaceRenew {
				renewCount++
			}
		},
	})
	if err != nil {
		t.Fatalf("NewWindow failed: %v", err)
	}
	w := dw.(*window)
	s := w.surface
	defer w.destroy()

	if w.noRedirect {
		t.Fatal("expected plain opaque window to start with noRedirect == false")
	}
	if !s.Caps().Has(driver.CapEmbeddedViews) {
		t.Fatalf("expected CapEmbeddedViews in Caps(), got %#x", s.Caps())
	}
	if s.viaComposition() {
		t.Fatal("expected viaComposition() == false before EmbedView")
	}

	// 1. Start a real D3D12 renderer using CreateSwapChainForHwnd (Composed: false).
	renderFrame := func(r *d3d12.Renderer, clearCol [4]float32) error {
		sc := &scene.GPUScene{
			Scale:         1,
			LayoutWidth:   320,
			LayoutHeight:  240,
			ClearColor:    clearCol,
			FullPoolDirty: true,
			Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 320, H: 240}, &plan)
		if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
			return err
		}
		return r.Present()
	}
	d3dRend, d3dErr := d3d12.NewHostRenderer(s)
	if d3dErr == nil {
		if err := renderFrame(d3dRend, [4]float32{0.1, 0.2, 0.3, 1}); err != nil {
			d3dRend.Destroy()
			t.Fatalf("initial non-composed D3D12 frame failed: %v", err)
		}
	}

	// 2. Embed visual-hosted view (view == 0) on live opaque HWND -> triggers SurfaceRenew!
	ev0, err := s.EmbedView(0)
	if err != nil {
		if d3dRend != nil {
			d3dRend.Destroy()
		}
		// Failed first EmbedView must leave opaque state untouched (no stray SurfaceRenew).
		if renewCount != 0 || s.viaComposition() {
			t.Fatalf("failed EmbedView mutated surface state: renewCount=%d viaComp=%v", renewCount, s.viaComposition())
		}
		// Non-interactive SSH / Session 0 denies DCompositionCreateDevice2 with E_ACCESSDENIED.
		var probe uintptr
		if hr, _, _ := procDCompositionCreateDevice2.Call(0, uintptr(unsafe.Pointer(&iidIDCompositionDevice)), uintptr(unsafe.Pointer(&probe))); failed(hr) {
			t.Skipf("DirectComposition unavailable in this Windows session (HRESULT %#08x): %v", uint32(hr), err)
		}
		release(probe)
		t.Fatalf("EmbedView(0) failed: %v", err)
	}
	if renewCount != 1 {
		t.Fatalf("SurfaceRenew count = %d, want 1", renewCount)
	}
	if !s.viaComposition() || !s.Caps().Has(driver.CapDirectComposition) {
		t.Fatalf("expected DirectComposition active after EmbedView, caps=%#x", s.Caps())
	}

	handles := ev0.(driver.NativeEmbeddedView).NativeHandles()
	if handles.SurfaceHWND != s.hwnd || handles.WindowHWND != w.hwnd || handles.DCompDevice == 0 || handles.Visual == 0 {
		t.Fatalf("unexpected NativeHandles: %+v", handles)
	}

	// 3. Complete SurfaceRenew: destroy old HWND swapchain renderer FIRST, then create Composed D3D12 renderer!
	if d3dRend != nil {
		d3dRend.Destroy()
		d3dRend = nil
		if !s.Native().Composed {
			t.Fatal("expected SurfaceNative.Composed == true after EmbedView")
		}
		d3dComp, err := d3d12.NewHostRenderer(s)
		if err != nil {
			t.Fatalf("SurfaceRenew composed d3d12.NewHostRenderer failed: %v", err)
		}
		if err := renderFrame(d3dComp, [4]float32{0.1, 0.2, 0.3, 0}); err != nil {
			d3dComp.Destroy()
			t.Fatalf("composed D3D12 frame failed: %v", err)
		}
		d3dComp.Destroy()

		// Verify Destroy() detached the topmost DComp target cleanly so a second
		// composed renderer (e.g. post-TDR recreation) can re-bind immediately.
		d3dComp2, err := d3d12.NewHostRenderer(s)
		if err != nil {
			t.Fatalf("second composed d3d12.NewHostRenderer after Destroy failed: %v", err)
		}
		if err := renderFrame(d3dComp2, [4]float32{0.1, 0.2, 0.3, 0}); err != nil {
			d3dComp2.Destroy()
			t.Fatalf("second composed D3D12 frame failed: %v", err)
		}
		d3dComp2.Destroy()
	}

	// 4. Test EmbedView(sameDeviceVisual) succeeds via QI(IDCompositionVisual) + AddVisual.
	sameVis, err := s.embed.createVisual()
	if err != nil || sameVis == 0 {
		t.Fatalf("createVisual failed: %v", err)
	}
	evVis, err := s.EmbedView(sameVis)
	release(sameVis) // EmbedView took its own ref via QI
	if err != nil {
		t.Fatalf("EmbedView(sameDeviceVisual) failed: %v", err)
	}
	if evVis.(*embeddedView).childVisual == 0 {
		t.Fatal("expected EmbedView(sameDeviceVisual) to take AddVisual path (childVisual != 0)")
	}

	// 5. Test EmbedView(otherDeviceVisual): either succeeds and commits cleanly
	// (same-process device-less DComp) or rejects cleanly with an error without
	// leaving leaked visuals or invalidating the host embed layer.
	var otherDComp, otherVis uintptr
	hr, _, _ := procDCompositionCreateDevice2.Call(0, uintptr(unsafe.Pointer(&iidIDCompositionDevice)), uintptr(unsafe.Pointer(&otherDComp)))
	if !failed(hr) && otherDComp != 0 {
		comCall(otherDComp, dcompDevCreateVisual, uintptr(unsafe.Pointer(&otherVis)))
		if otherVis != 0 {
			if otherEv, err := s.EmbedView(otherVis); err == nil {
				if err := s.embed.commit(); err != nil {
					otherEv.Close()
					release(otherVis)
					release(otherDComp)
					t.Fatalf("commit after cross-device visual EmbedView failed: %v", err)
				}
				otherEv.Close()
			}
			release(otherVis)
		}
		release(otherDComp)
	}

	// 6. Test EmbedView(real DXGI composition swapchain) via IDCompositionVisual::SetContent.
	var evSC driver.EmbeddedView
	if dev := b.composition(); dev != nil && dev.factory != 0 && dev.core != nil {
		desc := dxgiCompSwapChainDesc1{
			Width: 64, Height: 64, Format: dxgiFormatB8G8R8A8,
			SampleDesc:  [2]uint32{1, 0},
			BufferUsage: dxgiUsageRenderTargetOut,
			BufferCount: 2,
			SwapEffect:  dxgiSwapEffectFlipSeq,
			AlphaMode:   dxgiAlphaPremultiplied,
		}
		var sc1 uintptr
		hr := comCall(dev.factory, dxgiFactory2CreateSwapChainForComposition,
			dev.core.CommandQueue(), uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&sc1)))
		if !failed(hr) && sc1 != 0 {
			evSC, err = s.EmbedView(sc1)
			release(sc1) // EmbedView AddRef'd sc1
			if err != nil {
				t.Fatalf("EmbedView(IDXGISwapChain) failed: %v", err)
			}
			if evSC.(*embeddedView).content == 0 {
				t.Fatal("expected EmbedView(IDXGISwapChain) to take SetContent path (content != 0)")
			}
		}
	}

	// 7. PlaceViews with rounded corners, partial clip, opacity, scale, and multi-view z-order.
	del := &embedTestDelegate{cursorHandle: 1, cursorOK: true}
	ev0.(driver.DelegatedEmbeddedView).SetInputDelegate(del)
	placements := []driver.ViewPlacement{
		{
			View:    ev0,
			Frame:   driver.RectF{X: 16, Y: 16, W: 160, H: 120},
			Clip:    driver.RectF{X: 20, Y: 20, W: 140, H: 100},
			Width:   80,
			Height:  60,
			Radii:   [4]float64{12, 8, 4, 16},
			Opacity: 0.75,
			Covers:  []driver.RectF{{X: 30, Y: 30, W: 20, H: 20}},
		},
		{
			View:    evVis,
			Frame:   driver.RectF{X: 100, Y: 50, W: 120, H: 90},
			Clip:    driver.RectF{X: 100, Y: 50, W: 120, H: 90},
			Opacity: 1,
		},
	}
	if evSC != nil {
		placements = append(placements, driver.ViewPlacement{
			View:    evSC,
			Frame:   driver.RectF{X: 10, Y: 140, W: 64, H: 64},
			Clip:    driver.RectF{X: 10, Y: 140, W: 64, H: 64},
			Opacity: 1,
		})
	}
	s.PlaceViews(placements)
	if !s.embed.isValid() {
		t.Fatal("embedLayer invalid after real DirectComposition PlaceViews + Commit")
	}

	// Remove rounded corners and opacity back to 1.0 cleanly.
	placements[0].Radii = [4]float64{}
	placements[0].Opacity = 1
	s.PlaceViews(placements)

	// 8. Exercise live DirectComposition device-loss recovery on real COM objects!
	oldVis := handles.Visual
	if !s.recoverEmbedLayer() {
		t.Fatal("live recoverEmbedLayer() failed")
	}
	if len(del.visualCalls) != 1 || del.visualCalls[0][0] == 0 || del.visualCalls[0][1] == 0 {
		t.Fatalf("expected live OnVisualChanged with non-zero (device, visual), got %+v", del.visualCalls)
	}
	newHandles := ev0.(driver.NativeEmbeddedView).NativeHandles()
	if newHandles.Visual == 0 || newHandles.Visual == oldVis {
		t.Fatalf("expected new visual handle after recovery: old=%#x new=%#x", oldVis, newHandles.Visual)
	}

	// 9. Verify software PresentPixels routes through topmost DirectComposition compositor over s.embed.
	pix := make([]byte, 320*240*4)
	s.PresentPixels(pix, 320*4, 320, 240)
	if s.comp == nil {
		t.Fatal("expected PresentPixels on composed surface to allocate s.comp")
	}

	// 10. Clean teardown.
	s.PlaceViews(nil)
	if evSC != nil {
		evSC.Close()
	}
	evVis.Close()
	ev0.Close()
	s.closeEmbeddedViews()
	s.freeComp()
	if b.comp != nil {
		b.comp.release()
		b.comp = nil
	}
}
