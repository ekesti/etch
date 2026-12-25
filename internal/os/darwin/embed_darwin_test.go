//go:build darwin && !ios

package darwin

import (
	"math"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

var (
	mainThreadReq  = make(chan func())
	mainThreadDone = make(chan bool)
	mainThreadInit bool

	testEventOnce   sync.Once
	msgMouseEvent   func(cls id, sel objc.SEL, typ uint, loc NSPoint, flags uint, ts float64, wn int, ctx id, eventNum, clickCount int, pressure float32) id
	testAppInitOnce sync.Once

	testNativeViewOnce  sync.Once
	testNativeViewOrder []string

	testCursorEvOnce sync.Once
	testCursorEvMu   sync.Mutex
	testCursorEvData = map[id]struct {
		loc NSPoint
		ta  id
	}{}
)

type mainAbort struct{}

type mainT struct {
	testing.TB
}

func (m mainT) Fatal(args ...any) {
	m.TB.Helper()
	m.TB.Error(args...)
	panic(mainAbort{})
}

func (m mainT) Fatalf(format string, args ...any) {
	m.TB.Helper()
	m.TB.Errorf(format, args...)
	panic(mainAbort{})
}

func init() {
	// Pin the main test goroutine to OS thread 0 (macOS AppKit main thread).
	runtime.LockOSThread()
}

func TestMain(m *testing.M) {
	mainThreadInit = true
	resCh := make(chan int, 1)
	go func() {
		resCh <- m.Run()
	}()
	for {
		select {
		case fn := <-mainThreadReq:
			aborted := false
			func() {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(mainAbort); ok {
							aborted = true
							return
						}
						panic(r)
					}
				}()
				fn()
			}()
			mainThreadDone <- aborted
		case code := <-resCh:
			os.Exit(code)
		}
	}
}

func runOnMain(t testing.TB, fn func(t mainT)) {
	t.Helper()
	load()
	if !mainThreadInit || pthreadMainNP() != 0 {
		aborted := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					if _, ok := r.(mainAbort); ok {
						aborted = true
						return
					}
					panic(r)
				}
			}()
			fn(mainT{t})
		}()
		if aborted {
			t.FailNow()
		}
		return
	}
	mainThreadReq <- func() { fn(mainT{t}) }
	if <-mainThreadDone {
		t.FailNow()
	}
}

func registerTestNativeViewClass() {
	testNativeViewOnce.Do(func() {
		load()
		classDef("EtchTestNativeView", "NSView", nil, []objc.MethodDef{
			method("acceptsFirstResponder", func(self id, _ objc.SEL) bool { return true }),
			method("acceptsFirstMouse:", func(self id, _ objc.SEL, ev id) bool { return true }),
			method("mouseDown:", func(self id, _ objc.SEL, ev id) {
				testNativeViewOrder = append(testNativeViewOrder, "nativeLeftDown")
			}),
			method("rightMouseDown:", func(self id, _ objc.SEL, ev id) {
				testNativeViewOrder = append(testNativeViewOrder, "nativeRightDown")
			}),
			method("otherMouseDown:", func(self id, _ objc.SEL, ev id) {
				testNativeViewOrder = append(testNativeViewOrder, "nativeOtherDown")
			}),
		})
	})
}

func initTestMouseEvents() {
	testEventOnce.Do(func() {
		load()
		purego.RegisterFunc(&msgMouseEvent, msgSendAddr)
	})
}

type embedTestWindowHandler struct {
	events  []driver.SurfaceEvent
	onEvent func(driver.SurfaceEvent)
}

func (h *embedTestWindowHandler) ShouldClose() bool   { return true }
func (h *embedTestWindowHandler) Closed()             {}
func (h *embedTestWindowHandler) Focused()            {}
func (h *embedTestWindowHandler) Blurred()            {}
func (h *embedTestWindowHandler) MenuItemClicked(int) {}
func (h *embedTestWindowHandler) Resized()            {}
func (h *embedTestWindowHandler) Moved()              {}
func (h *embedTestWindowHandler) Minimized()          {}
func (h *embedTestWindowHandler) Restored()           {}
func (h *embedTestWindowHandler) Maximized()          {}
func (h *embedTestWindowHandler) Unmaximized()        {}
func (h *embedTestWindowHandler) EnteredFullScreen()  {}
func (h *embedTestWindowHandler) LeftFullScreen()     {}
func (h *embedTestWindowHandler) TitleBarChanged()    {}
func (h *embedTestWindowHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	h.events = append(h.events, ev)
	if h.onEvent != nil {
		h.onEvent(ev)
	}
	return driver.OutcomeHandled
}

type embedTestAppHandler struct {
	driver.AppHandler
	queue []func()
}

func (h *embedTestAppHandler) Post(fn func()) bool {
	h.queue = append(h.queue, fn)
	return true
}

func newLiveEmbedWindow(t *testing.T, opts *driver.WindowOptions) (*Backend, *window, *surface, *embedTestWindowHandler) {
	t.Helper()
	var (
		b *Backend
		w *window
		s *surface
		h *embedTestWindowHandler
	)
	runOnMain(t, func(t mainT) {
		load()
		withPool(func() {
			testAppInitOnce.Do(func() {
				app := send(class("NSApplication"), "sharedApplication")
				send(app, "setActivationPolicy:", nsApplicationActivationPolicyProhibited)
				registerWindowClasses()
				registerSurfaceClass()
				registerAccessClass()
			})
			b = New()
			b.h = &embedTestAppHandler{}
			b.app = send(class("NSApplication"), "sharedApplication")
			prev := theBackend
			theBackend = b

			if opts == nil {
				bg := driver.Color{R: 0x20, G: 0x24, B: 0x28, A: 255}
				opts = &driver.WindowOptions{
					Title:           "EmbedTest",
					Width:           400,
					Height:          300,
					UseContentSize:  true,
					Resizable:       true,
					Closable:        true,
					HasShadow:       false,
					BackgroundColor: &bg,
					Surface:         true,
				}
			}
			h = &embedTestWindowHandler{}
			dw, err := b.NewWindow(opts, h)
			if err != nil {
				theBackend = prev
				t.Fatalf("NewWindow: %v", err)
			}
			w = dw.(*window)
			s = w.surface
			t.Cleanup(func() {
				runOnMain(t.TB, func(mainT) {
					withPool(func() {
						if w != nil && !w.closed {
							w.cleanup()
						}
					})
					theBackend = prev
				})
			})
		})
	})
	return b, w, s, h
}

func makeMouseEvent(win id, typ uint, loc NSPoint, flags uint, clickCount int) id {
	initTestMouseEvents()
	wn := 0
	if win != 0 {
		wn = sendInt(win, "windowNumber")
	}
	return msgMouseEvent(
		class("NSEvent"),
		sel("mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:"),
		typ, loc, flags, 0, wn, 0, 1, clickCount, 1.0,
	)
}

func registerTestCursorEventClass() {
	testCursorEvOnce.Do(func() {
		load()
		classDef("EtchTestCursorEvent", "NSObject", nil, []objc.MethodDef{
			method("type", func(self id, _ objc.SEL) int { return nsEventTypeCursorUpdate }),
			method("locationInWindow", func(self id, _ objc.SEL) NSPoint {
				testCursorEvMu.Lock()
				pt := testCursorEvData[self].loc
				testCursorEvMu.Unlock()
				return pt
			}),
			method("trackingArea", func(self id, _ objc.SEL) id {
				testCursorEvMu.Lock()
				ta := testCursorEvData[self].ta
				testCursorEvMu.Unlock()
				return ta
			}),
		})
	})
}

func makeCursorUpdateEvent(loc NSPoint, trackingArea id) (id, func()) {
	registerTestCursorEventClass()
	ev := alloc("EtchTestCursorEvent")
	testCursorEvMu.Lock()
	testCursorEvData[ev] = struct {
		loc NSPoint
		ta  id
	}{loc: loc, ta: trackingArea}
	testCursorEvMu.Unlock()
	return ev, func() {
		testCursorEvMu.Lock()
		delete(testCursorEvData, ev)
		testCursorEvMu.Unlock()
		release(ev)
	}
}

func surfacePointToWindow(s *surface, x, y float64) NSPoint {
	return msgPointToPoint(s.view, sel("convertPoint:toView:"), NSPoint{X: x, Y: y})
}

func subviewIndex(parent, child id) int {
	subs := send(parent, "subviews")
	n := sendInt(subs, "count")
	for i := range n {
		if send(subs, "objectAtIndex:", uintptr(i)) == child {
			return i
		}
	}
	return -1
}

// --- Unit Tests (pure logic & zero-alloc checks) ---

func TestEmbedViewNilAndClosedErrors(t *testing.T) {
	s := &surface{w: &window{}}
	if _, err := s.EmbedView(0); err == nil {
		t.Fatal("EmbedView(0) succeeded, want error")
	}
	s.w.closed = true
	if _, err := s.EmbedView(0x1234); err == nil {
		t.Fatal("EmbedView on closed window succeeded, want error")
	}
	var nilWin *window
	if got := nilWin.NativeHandles(); got != (driver.EmbeddedViewHandles{}) {
		t.Fatalf("nil window NativeHandles() = %+v, want zero", got)
	}
	topWin := &window{win: 0x9999}
	if got := topWin.NativeHandles(); got != (driver.EmbeddedViewHandles{}) {
		t.Fatalf("top-level window NativeHandles() = %+v, want zero", got)
	}
}

func TestClampCornerRadiiAndOpacity(t *testing.T) {
	if got := clampOpacity(-0.5); got != 0 {
		t.Fatalf("clampOpacity(-0.5) = %v, want 0", got)
	}
	if got := clampOpacity(1.5); got != 1 {
		t.Fatalf("clampOpacity(1.5) = %v, want 1", got)
	}
	if got := clampOpacity(math.NaN()); got != 1 {
		t.Fatalf("clampOpacity(NaN) = %v, want 1", got)
	}
	if got := clampOpacity(0.4); got != 0.4 {
		t.Fatalf("clampOpacity(0.4) = %v, want 0.4", got)
	}

	// Radii exceeding box dimensions scale proportionally per CSS Backgrounds spec.
	got := clampCornerRadii([4]float64{100, 100, 50, 50}, 100, 80)
	if math.Abs(got[0]-50) > 1e-6 || math.Abs(got[1]-50) > 1e-6 || math.Abs(got[2]-25) > 1e-6 || math.Abs(got[3]-25) > 1e-6 {
		t.Fatalf("clamped radii = %v, want [50 50 25 25]", got)
	}
	// NaN / negative values sanitize to 0.
	got = clampCornerRadii([4]float64{math.NaN(), -5, math.Inf(1), 8}, 100, 100)
	if got != ([4]float64{0, 0, 0, 8}) {
		t.Fatalf("sanitized radii = %v, want [0 0 0 8]", got)
	}
}

func TestPlaceViewsDiffZeroAllocWithCovers(t *testing.T) {
	s := &surface{w: &window{}}
	covers := []driver.RectF{{X: 10, Y: 10, W: 50, H: 40}, {X: 80, Y: 20, W: 30, H: 30}}
	views := []driver.ViewPlacement{
		{
			Frame:   driver.RectF{X: 0, Y: 0, W: 200, H: 150},
			Clip:    driver.RectF{X: 0, Y: 0, W: 200, H: 150},
			Radii:   [4]float64{8, 8, 8, 8},
			Opacity: 1,
			Covers:  covers,
		},
	}

	s.storePlaced(views)
	s.placedHeight = 0
	s.placedInit = true

	// Mutating caller's Covers slice must not mutate s.placed.
	covers[0].X = 999
	if s.placed[0].Covers[0].X != 10 {
		t.Fatalf("storePlaced aliased caller Covers slice: got %v, want 10", s.placed[0].Covers[0].X)
	}
	covers[0].X = 10

	// Unchanged PlaceViews with Covers must short-circuit with 0 allocations.
	allocs := testing.AllocsPerRun(100, func() {
		s.PlaceViews(views)
	})
	if allocs != 0 {
		t.Fatalf("unchanged PlaceViews with Covers allocs = %v, want 0", allocs)
	}

	// Warmed storePlaced reuses s.placedCovers with 0 allocations on updates.
	allocs = testing.AllocsPerRun(100, func() {
		views[0].Frame.X = 12
		s.storePlaced(views)
		views[0].Frame.X = 0
		s.storePlaced(views)
	})
	if allocs != 0 {
		t.Fatalf("warmed storePlaced allocs = %v, want 0", allocs)
	}
}

func TestLayerOpaqueTruthTable(t *testing.T) {
	s := &surface{w: &window{opts: &driver.WindowOptions{}}}
	if !s.layerOpaque() {
		t.Fatal("default opaque window layerOpaque() = false, want true")
	}
	s.SetOpaque(false)
	if s.layerOpaque() {
		t.Fatal("after SetOpaque(false) layerOpaque() = true, want false")
	}
	s.SetOpaque(true)
	if !s.layerOpaque() {
		t.Fatal("after SetOpaque(true) layerOpaque() = false, want true")
	}
	// Material/vibrancy overrides wantOpaque=true.
	s.w.effect = 1
	s.syncOpacity()
	if s.layerOpaque() || s.opaque {
		t.Fatalf("with effect: layerOpaque=%v opaque=%v, want false/false", s.layerOpaque(), s.opaque)
	}
	s.w.effect = 0
	s.syncOpacity()
	if !s.layerOpaque() || !s.opaque {
		t.Fatalf("after removing effect: layerOpaque=%v opaque=%v, want true/true", s.layerOpaque(), s.opaque)
	}
	// Transparent window always stays non-opaque.
	s.w.opts.Transparent = true
	s.syncOpacity()
	if s.layerOpaque() || s.opaque {
		t.Fatalf("transparent window: layerOpaque=%v opaque=%v, want false/false", s.layerOpaque(), s.opaque)
	}
}

// --- Live macOS AppKit NSView Embedding Tests ---

func TestLiveEmbedSetOpaqueAndMetalLayerBackground(t *testing.T) {
	_, w, s, _ := newLiveEmbedWindow(t, nil)
	runOnMain(t, func(t mainT) {
		withPool(func() {
			// Lazily create dedicated CAMetalLayer.
			nat := s.Native()
			if nat.View == 0 || nat.Layer == 0 || nat.MetalLayer == 0 {
				t.Fatalf("Native() = %+v, want non-zero View, Layer, and MetalLayer", nat)
			}
			rootLayer := id(nat.Layer)
			metalLayer := id(nat.MetalLayer)

			s.SetBackground(driver.Color{R: 0x30, G: 0x40, B: 0x50, A: 255})
			s.SetOpaque(true)
			if !sendBool(rootLayer, "isOpaque") || !sendBool(metalLayer, "isOpaque") {
				t.Fatalf("SetOpaque(true): root.opaque=%v metal.opaque=%v, want true/true",
					sendBool(rootLayer, "isOpaque"), sendBool(metalLayer, "isOpaque"))
			}
			if send(rootLayer, "backgroundColor") == 0 || send(metalLayer, "backgroundColor") == 0 {
				t.Fatalf("SetOpaque(true) with opaque bg: root.bg=%#x metal.bg=%#x, want non-nil",
					send(rootLayer, "backgroundColor"), send(metalLayer, "backgroundColor"))
			}

			// SetOpaque(false) for hole-punched embedded views MUST clear both
			// opaque AND backgroundColor on root CALayer and CAMetalLayer so the
			// embedded NSView beneath EtchSurfaceView is never occluded.
			s.SetOpaque(false)
			if sendBool(rootLayer, "isOpaque") || sendBool(metalLayer, "isOpaque") {
				t.Fatalf("SetOpaque(false): root.opaque=%v metal.opaque=%v, want false/false",
					sendBool(rootLayer, "isOpaque"), sendBool(metalLayer, "isOpaque"))
			}
			if send(rootLayer, "backgroundColor") != 0 || send(metalLayer, "backgroundColor") != 0 {
				t.Fatalf("SetOpaque(false): root.bg=%#x metal.bg=%#x, want 0/0",
					send(rootLayer, "backgroundColor"), send(metalLayer, "backgroundColor"))
			}

			// Updating SetBackground while SetOpaque(false) is active must NOT
			// re-paint an opaque backgroundColor onto the surface/metal layers.
			s.SetBackground(driver.Color{R: 0x80, G: 0x90, B: 0xA0, A: 255})
			if send(rootLayer, "backgroundColor") != 0 || send(metalLayer, "backgroundColor") != 0 {
				t.Fatalf("SetBackground while SetOpaque(false): root.bg=%#x metal.bg=%#x, want 0/0",
					send(rootLayer, "backgroundColor"), send(metalLayer, "backgroundColor"))
			}

			// Restoring SetOpaque(true) when no embedded views remain restores
			// both opaque=YES and the opaque fallback backgroundColor.
			s.SetOpaque(true)
			if !sendBool(rootLayer, "isOpaque") || !sendBool(metalLayer, "isOpaque") {
				t.Fatalf("restored SetOpaque(true): root.opaque=%v metal.opaque=%v, want true/true",
					sendBool(rootLayer, "isOpaque"), sendBool(metalLayer, "isOpaque"))
			}
			if send(rootLayer, "backgroundColor") == 0 || send(metalLayer, "backgroundColor") == 0 {
				t.Fatalf("restored SetOpaque(true): root.bg=%#x metal.bg=%#x, want non-nil",
					send(rootLayer, "backgroundColor"), send(metalLayer, "backgroundColor"))
			}

			// Vibrancy forces non-opaque + clear background even while wantOpaque=true,
			// and removing vibrancy restores opaque=true + backgroundColor.
			w.SetVibrancy("sidebar")
			if sendBool(rootLayer, "isOpaque") || sendBool(metalLayer, "isOpaque") {
				t.Fatalf("with sidebar vibrancy: root.opaque=%v metal.opaque=%v, want false/false",
					sendBool(rootLayer, "isOpaque"), sendBool(metalLayer, "isOpaque"))
			}
			if send(rootLayer, "backgroundColor") != 0 || send(metalLayer, "backgroundColor") != 0 {
				t.Fatalf("with sidebar vibrancy: root.bg=%#x metal.bg=%#x, want 0/0",
					send(rootLayer, "backgroundColor"), send(metalLayer, "backgroundColor"))
			}
			w.SetVibrancy("")
			if !sendBool(rootLayer, "isOpaque") || !sendBool(metalLayer, "isOpaque") {
				t.Fatalf("after clearing vibrancy: root.opaque=%v metal.opaque=%v, want true/true",
					sendBool(rootLayer, "isOpaque"), sendBool(metalLayer, "isOpaque"))
			}
		})
	})
}

func TestLiveEmbedPlacementScalingLiveResizeAndTeardown(t *testing.T) {
	_, w, s, _ := newLiveEmbedWindow(t, nil)
	runOnMain(t, func(t mainT) {
		withPool(func() {
			nsView := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{10, 10}})
			defer release(nsView)

			ev, err := s.EmbedView(uintptr(nsView))
			if err != nil {
				t.Fatalf("EmbedView: %v", err)
			}
			v := ev.(*window)

			handles := v.NativeHandles()
			if handles.NSView != uintptr(nsView) || handles.NSWindow != uintptr(w.win) {
				t.Fatalf("NativeHandles() = %+v, want NSView=%#x NSWindow=%#x", handles, nsView, w.win)
			}
			if !sendBool(v.clip, "isHidden") {
				t.Fatal("newly embedded clip view should start hidden")
			}
			if send(nsView, "superview") != v.pane {
				t.Fatalf("embedded view superview = %#x, want pane %#x", send(nsView, "superview"), v.pane)
			}

			// Place with non-identity scale (Frame 200x100, layout size 400x200),
			// clipped to [30, 50, 180, 90], opacity 0.75.
			s.PlaceViews([]driver.ViewPlacement{{
				View:    v,
				Frame:   driver.RectF{X: 20, Y: 40, W: 200, H: 100},
				Clip:    driver.RectF{X: 30, Y: 50, W: 180, H: 90},
				Width:   400,
				Height:  200,
				Opacity: 0.75,
			}})

			if sendBool(v.clip, "isHidden") {
				t.Fatal("clip view still hidden after PlaceViews")
			}
			contentH := msgRect(w.view, sel("bounds")).Size.Height
			clipFrame := msgRect(v.clip, sel("frame"))
			wantClipY := contentH - 50 - 90
			if math.Abs(clipFrame.Origin.X-30) > 1e-6 || math.Abs(clipFrame.Origin.Y-wantClipY) > 1e-6 ||
				math.Abs(clipFrame.Size.Width-180) > 1e-6 || math.Abs(clipFrame.Size.Height-90) > 1e-6 {
				t.Fatalf("clip frame = %+v, want Origin(30, %v) Size(180, 90)", clipFrame, wantClipY)
			}
			paneFrame := msgRect(v.pane, sel("frame"))
			if math.Abs(paneFrame.Origin.X-(-10)) > 1e-6 || math.Abs(paneFrame.Origin.Y-(-10)) > 1e-6 ||
				math.Abs(paneFrame.Size.Width-200) > 1e-6 || math.Abs(paneFrame.Size.Height-100) > 1e-6 {
				t.Fatalf("pane frame = %+v, want Origin(-10, -10) Size(200, 100)", paneFrame)
			}
			paneBounds := msgRect(v.pane, sel("bounds"))
			if math.Abs(paneBounds.Size.Width-400) > 1e-6 || math.Abs(paneBounds.Size.Height-200) > 1e-6 {
				t.Fatalf("pane bounds = %+v, want Size(400, 200)", paneBounds)
			}
			childFrame := msgRect(nsView, sel("frame"))
			if math.Abs(childFrame.Size.Width-400) > 1e-6 || math.Abs(childFrame.Size.Height-200) > 1e-6 {
				t.Fatalf("embedded NSView frame = %+v, want Size(400, 200)", childFrame)
			}
			if alpha := msgFloat(v.clip, sel("alphaValue")); math.Abs(alpha-0.75) > 1e-6 {
				t.Fatalf("clip alphaValue = %v, want 0.75", alpha)
			}

			// Simulate live resize of host window and verify flipped Y recomputes cleanly.
			s.handleWillStartLiveResize()
			msgSetSize(w.win, sel("setContentSize:"), NSSize{Width: 520, Height: 420})
			s.PlaceViews([]driver.ViewPlacement{{
				View:    v,
				Frame:   driver.RectF{X: 20, Y: 40, W: 200, H: 100},
				Clip:    driver.RectF{X: 30, Y: 50, W: 180, H: 90},
				Width:   400,
				Height:  200,
				Opacity: 0.75,
			}})
			s.handleDidEndLiveResize()

			newH := msgRect(w.view, sel("bounds")).Size.Height
			if math.Abs(newH-420) > 1e-6 {
				t.Fatalf("resized content height = %v, want 420", newH)
			}
			clipFrame = msgRect(v.clip, sel("frame"))
			if math.Abs(clipFrame.Origin.Y-(420-50-90)) > 1e-6 {
				t.Fatalf("post-resize clip.Origin.Y = %v, want %v", clipFrame.Origin.Y, 420-50-90)
			}

			// Empty Clip hides the view cleanly instead of showing a 0x0 view.
			s.PlaceViews([]driver.ViewPlacement{{
				View:    v,
				Frame:   driver.RectF{X: 20, Y: 40, W: 200, H: 100},
				Clip:    driver.RectF{X: 30, Y: 50, W: 0, H: 90},
				Opacity: 1,
			}})
			if !sendBool(v.clip, "isHidden") {
				t.Fatal("empty-clip placement did not hide clip view")
			}

			// Close detaches view, removes clip, clears host lists, and is idempotent.
			v.Close()
			v.Close()
			if !v.closed {
				t.Fatal("v.closed = false after Close")
			}
			if send(nsView, "superview") != 0 {
				t.Fatalf("embedded NSView still attached after Close: superview=%#x", send(nsView, "superview"))
			}
			if len(w.embeddedViews) != 0 || len(s.placed) != 0 {
				t.Fatalf("after Close: embeddedViews=%d placed=%d, want 0/0", len(w.embeddedViews), len(s.placed))
			}
			if got := v.NativeHandles(); got != (driver.EmbeddedViewHandles{}) {
				t.Fatalf("NativeHandles after Close = %+v, want zero", got)
			}
		})
	})
}

func TestLiveEmbedZOrderWithVibrancyAndGlass(t *testing.T) {
	_, w, s, _ := newLiveEmbedWindow(t, nil)
	runOnMain(t, func(t mainT) {
		withPool(func() {
			w.SetVibrancy("sidebar")
			if w.effect == 0 {
				t.Fatal("expected NSVisualEffectView after SetVibrancy(sidebar)")
			}
			nv1 := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{})
			nv2 := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{})
			defer release(nv1)
			defer release(nv2)

			ev1, err := s.EmbedView(uintptr(nv1))
			if err != nil {
				t.Fatalf("EmbedView 1: %v", err)
			}
			ev2, err := s.EmbedView(uintptr(nv2))
			if err != nil {
				t.Fatalf("EmbedView 2: %v", err)
			}
			v1, v2 := ev1.(*window), ev2.(*window)

			p1 := driver.ViewPlacement{View: v1, Frame: driver.RectF{X: 10, Y: 10, W: 120, H: 100}, Clip: driver.RectF{X: 10, Y: 10, W: 120, H: 100}, Opacity: 1}
			p2 := driver.ViewPlacement{View: v2, Frame: driver.RectF{X: 50, Y: 50, W: 120, H: 100}, Clip: driver.RectF{X: 50, Y: 50, W: 120, H: 100}, Opacity: 1}

			assertOrder := func(label string, effect id, clips ...id) {
				t.Helper()
				effIdx := subviewIndex(w.view, effect)
				surfIdx := subviewIndex(w.view, s.view)
				if effect != 0 && effIdx < 0 {
					t.Fatalf("%s: effect view missing from content view", label)
				}
				if surfIdx < 0 {
					t.Fatalf("%s: surface view missing from content view", label)
				}
				prev := effIdx
				for i, c := range clips {
					ci := subviewIndex(w.view, c)
					if ci <= prev || ci >= surfIdx {
						t.Fatalf("%s: clip[%d] idx=%d not strictly between prev=%d and surface=%d", label, i, ci, prev, surfIdx)
					}
					prev = ci
				}
			}

			s.PlaceViews([]driver.ViewPlacement{p1, p2})
			assertOrder("sidebar [v1, v2]", w.effect, v1.clip, v2.clip)

			// Reverse paint order [v2, v1] and verify firstResponder preservation.
			tf := msgInitRect(send(class("NSTextField"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{80, 24}})
			defer release(tf)
			send(nv1, "addSubview:", uintptr(tf))
			v1.Focus()
			wasFocused := v1.hasKeyboard()

			s.PlaceViews([]driver.ViewPlacement{p2, p1})
			assertOrder("sidebar [v2, v1]", w.effect, v2.clip, v1.clip)
			if wasFocused && !v1.hasKeyboard() {
				t.Fatal("stackViews reorder dropped firstResponder from focused embedded view")
			}

			// Deliberately move v1.clip above s.view, then place ONLY [v1] (len==1):
			// stackViews must repair single-view ordering too!
			retain(v1.clip)
			send(v1.clip, "removeFromSuperview")
			send(w.view, "addSubview:", uintptr(v1.clip)) // puts v1.clip ABOVE s.view
			release(v1.clip)
			if subviewIndex(w.view, v1.clip) <= subviewIndex(w.view, s.view) {
				t.Fatal("setup failed: expected v1.clip above s.view")
			}
			s.PlaceViews([]driver.ViewPlacement{p1})
			assertOrder("single-view repair [v1]", w.effect, v1.clip)

			// Verify macOS 26+ NSGlassEffectView z-order & transparency when supported.
			if GlassSupported() {
				w.SetVibrancy("glass")
				if w.effect == 0 || !w.glass {
					t.Fatalf("SetVibrancy(glass): effect=%#x glass=%v, want non-zero/true", w.effect, w.glass)
				}
				s.PlaceViews([]driver.ViewPlacement{p1, p2})
				assertOrder("glass [v1, v2]", w.effect, v1.clip, v2.clip)
				rootLayer := send(s.view, "layer")
				if sendBool(rootLayer, "isOpaque") || send(rootLayer, "backgroundColor") != 0 {
					t.Fatalf("with glass vibrancy: rootLayer opaque=%v bg=%#x, want false/0",
						sendBool(rootLayer, "isOpaque"), send(rootLayer, "backgroundColor"))
				}
			}
		})
	})
}

func TestLiveEmbedCornerRadiiAndRetinaMaskScale(t *testing.T) {
	_, _, s, _ := newLiveEmbedWindow(t, nil)
	runOnMain(t, func(t mainT) {
		withPool(func() {
			nsView := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{})
			defer release(nsView)
			ev, err := s.EmbedView(uintptr(nsView))
			if err != nil {
				t.Fatalf("EmbedView: %v", err)
			}
			v := ev.(*window)
			paneLayer := send(v.pane, "layer")

			place := func(radii [4]float64) {
				s.PlaceViews([]driver.ViewPlacement{{
					View:    v,
					Frame:   driver.RectF{X: 20, Y: 20, W: 200, H: 120},
					Clip:    driver.RectF{X: 20, Y: 20, W: 200, H: 120},
					Radii:   radii,
					Opacity: 1,
				}})
			}

			// 1. Uniform continuous corners.
			place([4]float64{16, 16, 16, 16})
			if v.mask != 0 {
				t.Fatalf("uniform radii created CAShapeLayer mask %#x, want 0", v.mask)
			}
			if got := msgFloat(paneLayer, sel("cornerRadius")); math.Abs(got-16) > 1e-6 {
				t.Fatalf("uniform cornerRadius = %v, want 16", got)
			}
			if curve := goString(send(paneLayer, "cornerCurve")); curve != "continuous" {
				t.Fatalf("cornerCurve = %q, want continuous", curve)
			}
			if masked := uint(send(paneLayer, "maskedCorners")); masked != 0xF {
				t.Fatalf("maskedCorners = %#x, want 0xF", masked)
			}

			// 2. Partial uniform corners (only 2 corners rounded).
			place([4]float64{12, 0, 12, 0})
			if v.mask != 0 {
				t.Fatalf("partial uniform radii created CAShapeLayer mask %#x, want 0", v.mask)
			}
			if got := msgFloat(paneLayer, sel("cornerRadius")); math.Abs(got-12) > 1e-6 {
				t.Fatalf("partial uniform cornerRadius = %v, want 12", got)
			}
			if masked := uint(send(paneLayer, "maskedCorners")); masked == 0 || masked == 0xF {
				t.Fatalf("partial uniform maskedCorners = %#x, want exactly 2 corner bits", masked)
			}

			// 3. Non-uniform radii -> CAShapeLayer mask with synced contentsScale.
			place([4]float64{20, 8, 12, 4})
			if v.mask == 0 {
				t.Fatal("non-uniform radii did not create CAShapeLayer mask")
			}
			if send(paneLayer, "mask") != v.mask {
				t.Fatalf("paneLayer.mask = %#x, want %#x", send(paneLayer, "mask"), v.mask)
			}
			if got := msgFloat(paneLayer, sel("cornerRadius")); got != 0 {
				t.Fatalf("non-uniform paneLayer.cornerRadius = %v, want 0", got)
			}
			wantScale := s.scale()
			if got := msgFloat(v.mask, sel("contentsScale")); math.Abs(got-wantScale) > 1e-6 {
				t.Fatalf("mask contentsScale = %v, want %v", got, wantScale)
			}

			// Simulate backing property change via handleResize -> syncEmbeddedScale.
			msgSetFloat(v.mask, sel("setContentsScale:"), 0.5)
			s.handleResize()
			if got := msgFloat(v.mask, sel("contentsScale")); math.Abs(got-wantScale) > 1e-6 {
				t.Fatalf("after handleResize mask contentsScale = %v, want %v", got, wantScale)
			}

			// 4. Oversized non-uniform radii clamp cleanly without NaN/crash.
			place([4]float64{999, 500, 200, 100})
			if v.mask == 0 || send(v.mask, "path") == 0 {
				t.Fatal("oversized non-uniform radii left nil mask path")
			}

			// 5. Clearing radii back to zero removes and releases CAShapeLayer mask.
			place([4]float64{})
			if v.mask != 0 || send(paneLayer, "mask") != 0 {
				t.Fatalf("cleared radii left mask: v.mask=%#x layer.mask=%#x", v.mask, send(paneLayer, "mask"))
			}
		})
	})
}

func TestLiveEmbedHitTestCoversViewPressAndCursorIsolation(t *testing.T) {
	_, w, s, h := newLiveEmbedWindow(t, nil)
	runOnMain(t, func(t mainT) {
		registerTestNativeViewClass()
		withPool(func() {
			// Generic NSView container hosting a non-blocking native child that
			// consumes mouseDown: without bubbling to EtchClipView.
			container := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{200, 160}})
			defer release(container)
			child := msgInitRect(send(class("EtchTestNativeView"), "alloc"), sel("initWithFrame:"), NSRect{Origin: NSPoint{10, 10}, Size: NSSize{180, 140}})
			defer release(child)
			send(container, "addSubview:", uintptr(child))

			ev, err := s.EmbedView(uintptr(container))
			if err != nil {
				t.Fatalf("EmbedView: %v", err)
			}
			v := ev.(*window)

			// Place at (40, 40, 200, 160) with radius 20 and a Cover rect (120, 80, 80, 60).
			s.PlaceViews([]driver.ViewPlacement{{
				View:    v,
				Frame:   driver.RectF{X: 40, Y: 40, W: 200, H: 160},
				Clip:    driver.RectF{X: 40, Y: 40, W: 200, H: 160},
				Radii:   [4]float64{20, 20, 20, 20},
				Opacity: 1,
				Covers:  []driver.RectF{{X: 120, Y: 80, W: 80, H: 60}},
			}})

			// Verify hitTest: through EtchSurfaceView and the full window hierarchy.
			// (80, 100) is inside the uncovered embedded view.
			ptUncovered := surfacePointToWindow(s, 80, 100)
			if hit := msgFloat2ID(s.view, sel("hitTest:"), ptUncovered.X, ptUncovered.Y); hit != 0 {
				t.Fatalf("EtchSurfaceView hitTest at uncovered (80,100) = %#x, want 0 (passthrough)", hit)
			}
			rootView := w.view
			for p := send(rootView, "superview"); p != 0; p = send(rootView, "superview") {
				rootView = p
			}
			hitChild := msgFloat2ID(rootView, sel("hitTest:"), ptUncovered.X, ptUncovered.Y)
			if hitChild != child {
				t.Fatalf("root hitTest at uncovered (80,100) = %#x (%s), want child %#x",
					hitChild, goString(send(hitChild, "className")), child)
			}
			if !w.hitTestInClip(makeMouseEvent(w.win, nsEventTypeLeftMouseDown, ptUncovered, 0, 1), v.clip) {
				t.Fatal("window hitTestInClip at uncovered (80,100) = false, want true")
			}

			// Keep window invisible/offscreen so NSWindow.sendEvent: delivers
			// mouseDown: to hit-tested subviews without showing anything on screen.
			msgSetFloat(w.win, sel("setAlphaValue:"), 0)
			msgSetPoint(w.win, sel("setFrameOrigin:"), NSPoint{X: -10000, Y: -10000})
			send(w.win, "orderBack:", 0)

			// (150, 100) is inside Covers -> EtchSurfaceView intercepts it!
			ptCovered := surfacePointToWindow(s, 150, 100)
			if hit := msgFloat2ID(s.view, sel("hitTest:"), ptCovered.X, ptCovered.Y); hit != s.view {
				t.Fatalf("EtchSurfaceView hitTest at covered (150,100) = %#x, want s.view %#x", hit, s.view)
			}

			// (42, 42) is outside the 20pt rounded top-left corner -> EtchSurfaceView intercepts it!
			ptCorner := surfacePointToWindow(s, 42, 42)
			if hit := msgFloat2ID(s.view, sel("hitTest:"), ptCorner.X, ptCorner.Y); hit != s.view {
				t.Fatalf("EtchSurfaceView hitTest outside rounded corner (42,42) = %#x, want s.view %#x", hit, s.view)
			}

			// Dispatch real NSEvents through EtchWindow.sendEvent: to verify ViewPress
			// fires BEFORE the embedded NSView handles mouseDown:.
			h.events = nil
			testNativeViewOrder = nil
			h.onEvent = func(e driver.SurfaceEvent) {
				if e.Kind == driver.ViewPress {
					testNativeViewOrder = append(testNativeViewOrder, "ViewPress")
				}
			}
			defer func() { h.onEvent = nil }()
			leftEv := makeMouseEvent(w.win, nsEventTypeLeftMouseDown, ptUncovered, 0, 1)
			send(w.win, "sendEvent:", uintptr(leftEv))
			var presses []driver.SurfaceEvent
			for _, e := range h.events {
				if e.Kind == driver.ViewPress {
					presses = append(presses, e)
				}
			}
			if len(presses) != 1 {
				t.Fatalf("left-click on embedded view emitted %d ViewPress events (%+v), want 1", len(presses), h.events)
			}
			if presses[0].View != driver.EmbeddedView(v) || presses[0].Button != 0 ||
				math.Abs(presses[0].X-80) > 0.5 || math.Abs(presses[0].Y-100) > 0.5 {
				t.Fatalf("left ViewPress = %+v, want View=v Button=0 at ~(80,100)", presses[0])
			}
			if len(testNativeViewOrder) != 2 || testNativeViewOrder[0] != "ViewPress" || testNativeViewOrder[1] != "nativeLeftDown" {
				t.Fatalf("dispatch order = %v, want [ViewPress nativeLeftDown]", testNativeViewOrder)
			}

			// Right-click, Control+left-click (both Button=1), and OtherMouseDown.
			h.events = nil
			rightEv := makeMouseEvent(w.win, nsEventTypeRightMouseDown, ptUncovered, 0, 1)
			send(w.win, "sendEvent:", uintptr(rightEv))
			ctrlLeftEv := makeMouseEvent(w.win, nsEventTypeLeftMouseDown, ptUncovered, 1<<18 /* ModCtrl */, 1)
			send(w.win, "sendEvent:", uintptr(ctrlLeftEv))
			otherEv := makeMouseEvent(w.win, nsEventTypeOtherMouseDown, ptUncovered, 0, 1)
			send(w.win, "sendEvent:", uintptr(otherEv))
			presses = nil
			for _, e := range h.events {
				if e.Kind == driver.ViewPress {
					presses = append(presses, e)
				}
			}
			if len(presses) != 3 || presses[0].Button != 1 || presses[1].Button != 1 || presses[1].Mods&driver.ModCtrl == 0 {
				t.Fatalf("right / ctrl+left / other ViewPress events = %+v, want 3 events (first two Button=1)", presses)
			}

			// Clicking inside Covers MUST NOT fire ViewPress; EtchSurfaceView gets PointerDown!
			h.events = nil
			coverEv := makeMouseEvent(w.win, nsEventTypeLeftMouseDown, ptCovered, 0, 1)
			send(w.win, "sendEvent:", uintptr(coverEv))
			gotPointerDown := false
			for _, e := range h.events {
				if e.Kind == driver.ViewPress {
					t.Fatalf("click inside Covers unexpectedly fired ViewPress: %+v", e)
				}
				if e.Kind == driver.PointerDown {
					gotPointerDown = true
				}
			}
			if !gotPointerDown {
				t.Fatalf("click inside Covers did not deliver PointerDown to EtchSurfaceView: %+v", h.events)
			}

			// Covered CursorUpdate suppression: real NSTrackingArea owned by embedded child.
			ta := msgInitMenuTrack(
				send(class("NSTrackingArea"), "alloc"),
				sel("initWithRect:options:owner:userInfo:"),
				NSRect{Size: NSSize{180, 140}}, 0x04|0x40, child, 0,
			)
			defer release(ta)
			curCoveredEv, freeCovered := makeCursorUpdateEvent(ptCovered, ta)
			defer freeCovered()
			if !w.handleEmbedWindowEvent(curCoveredEv) {
				t.Fatal("CursorUpdate owned by embedded view inside Covers was not suppressed")
			}
			curUncoveredEv, freeUncovered := makeCursorUpdateEvent(ptUncovered, ta)
			defer freeUncovered()
			if w.handleEmbedWindowEvent(curUncoveredEv) {
				t.Fatal("CursorUpdate owned by embedded view at uncovered point was unexpectedly suppressed")
			}

			// Overlapping rounded embedded views: v2 on top of v1 with rounded corners.
			// Clicking in v2's clipped-out corner must hit v1.clip, not v2.clip.
			under := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{})
			defer release(under)
			evUnder, err := s.EmbedView(uintptr(under))
			if err != nil {
				t.Fatalf("EmbedView under: %v", err)
			}
			vUnder := evUnder.(*window)
			s.PlaceViews([]driver.ViewPlacement{
				{
					View:    vUnder,
					Frame:   driver.RectF{X: 20, Y: 20, W: 260, H: 220},
					Clip:    driver.RectF{X: 20, Y: 20, W: 260, H: 220},
					Opacity: 1,
				},
				{
					View:    v,
					Frame:   driver.RectF{X: 40, Y: 40, W: 200, H: 160},
					Clip:    driver.RectF{X: 40, Y: 40, W: 200, H: 160},
					Radii:   [4]float64{24, 24, 24, 24},
					Opacity: 1,
				},
			})
			// (42, 42) is outside v's 24pt corner radius, so it hits vUnder!
			h.events = nil
			cornerEv := makeMouseEvent(w.win, nsEventTypeLeftMouseDown, ptCorner, 0, 1)
			send(w.win, "sendEvent:", uintptr(cornerEv))
			presses = nil
			for _, e := range h.events {
				if e.Kind == driver.ViewPress {
					presses = append(presses, e)
				}
			}
			if len(presses) != 1 || presses[0].View != driver.EmbeddedView(vUnder) {
				t.Fatalf("click in rounded-off corner of top view = %+v, want ViewPress on underlying vUnder", presses)
			}
		})
	})
}

func TestLiveEmbedFocusBlurTabLoopAndViewKey(t *testing.T) {
	_, w, s, h := newLiveEmbedWindow(t, nil)
	runOnMain(t, func(t mainT) {
		withPool(func() {
			// 1. Single focusable view (NSTextField).
			tfSingle := msgInitRect(send(class("NSTextField"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{150, 24}})
			defer release(tfSingle)
			ev1, err := s.EmbedView(uintptr(tfSingle))
			if err != nil {
				t.Fatalf("EmbedView single: %v", err)
			}
			v1 := ev1.(*window)

			// 2. Non-focusable container NSView with two NSTextField children wired tfA -> tfB.
			container := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{200, 80}})
			defer release(container)
			tfA := msgInitRect(send(class("NSTextField"), "alloc"), sel("initWithFrame:"), NSRect{Origin: NSPoint{0, 0}, Size: NSSize{180, 24}})
			tfB := msgInitRect(send(class("NSTextField"), "alloc"), sel("initWithFrame:"), NSRect{Origin: NSPoint{0, 36}, Size: NSSize{180, 24}})
			defer release(tfA)
			defer release(tfB)
			send(container, "addSubview:", uintptr(tfA))
			send(container, "addSubview:", uintptr(tfB))
			send(tfA, "setNextKeyView:", uintptr(tfB))

			ev2, err := s.EmbedView(uintptr(container))
			if err != nil {
				t.Fatalf("EmbedView container: %v", err)
			}
			v2 := ev2.(*window)

			s.PlaceViews([]driver.ViewPlacement{
				{View: v1, Frame: driver.RectF{X: 10, Y: 10, W: 150, H: 24}, Clip: driver.RectF{X: 10, Y: 10, W: 150, H: 24}, Opacity: 1},
				{View: v2, Frame: driver.RectF{X: 10, Y: 50, W: 200, H: 80}, Clip: driver.RectF{X: 10, Y: 50, W: 200, H: 80}, Opacity: 1},
			})

			// Focus & Blur on direct focusable view.
			v1.Focus()
			if !v1.hasKeyboard() {
				t.Fatal("v1.Focus() did not give keyboard focus to tfSingle")
			}
			v1.Blur()
			if v1.hasKeyboard() {
				t.Fatal("v1.Blur() left keyboard focus inside v1")
			}
			if fr := send(w.win, "firstResponder"); fr != s.view {
				t.Fatalf("after v1.Blur() firstResponder = %#x, want s.view %#x", fr, s.view)
			}

			// Focus on non-focusable container NSView falls back to first focusable child (tfA).
			v2.Focus()
			if !v2.hasKeyboard() {
				t.Fatal("v2.Focus() did not fall back to focusable child inside container")
			}
			v2.Blur()
			if v2.hasKeyboard() || send(w.win, "firstResponder") != s.view {
				t.Fatal("v2.Blur() did not restore firstResponder to s.view")
			}

			// Forward Tab loop through multi-subview container:
			// TabInto(false) -> tfA -> internal Tab -> tfB -> Tab out -> ViewTabOut (forward).
			h.events = nil
			v2.TabInto(false)
			if !v2.hasKeyboard() {
				t.Fatal("v2.TabInto(false) did not focus container child")
			}
			// Stepping forward from tfA stays inside container (moves to tfB), no ViewTabOut.
			send(w.win, "selectKeyViewFollowingView:", uintptr(tfA))
			for _, e := range h.events {
				if e.Kind == driver.ViewTabOut {
					t.Fatalf("internal Tab from tfA -> tfB prematurely fired ViewTabOut: %+v", e)
				}
			}
			// Stepping forward from tfB exits container -> fires ViewTabOut (Mods==0) and restores s.view.
			send(w.win, "selectKeyViewFollowingView:", uintptr(tfB))
			var tabOuts []driver.SurfaceEvent
			for _, e := range h.events {
				if e.Kind == driver.ViewTabOut {
					tabOuts = append(tabOuts, e)
				}
			}
			if len(tabOuts) != 1 || tabOuts[0].Mods != 0 || tabOuts[0].View != driver.EmbeddedView(v2) {
				t.Fatalf("forward TabOut = %+v, want 1 forward ViewTabOut for v2", tabOuts)
			}
			if send(w.win, "firstResponder") != s.view {
				t.Fatal("forward ViewTabOut did not restore firstResponder to s.view")
			}

			// Backward Tab loop through multi-subview container:
			// TabInto(true) -> tfB -> internal Shift+Tab -> tfA -> Shift+Tab out -> ViewTabOut (ModShift).
			h.events = nil
			v2.TabInto(true)
			if !v2.hasKeyboard() {
				t.Fatal("v2.TabInto(true) did not focus container child")
			}
			send(w.win, "selectKeyViewPrecedingView:", uintptr(tfB))
			for _, e := range h.events {
				if e.Kind == driver.ViewTabOut {
					t.Fatalf("internal Shift+Tab from tfB -> tfA prematurely fired ViewTabOut: %+v", e)
				}
			}
			send(w.win, "selectKeyViewPrecedingView:", uintptr(tfA))
			tabOuts = nil
			for _, e := range h.events {
				if e.Kind == driver.ViewTabOut {
					tabOuts = append(tabOuts, e)
				}
			}
			if len(tabOuts) != 1 || tabOuts[0].Mods != driver.ModShift || tabOuts[0].View != driver.EmbeddedView(v2) {
				t.Fatalf("backward TabOut = %+v, want 1 backward ViewTabOut for v2", tabOuts)
			}

			// Hiding a focused embedded view returns keyboard focus to s.view.
			v1.Focus()
			if !v1.hasKeyboard() {
				t.Fatal("v1.Focus() failed before hide check")
			}
			s.PlaceViews(nil)
			if v1.hasKeyboard() || send(w.win, "firstResponder") != s.view {
				t.Fatal("PlaceViews(nil) did not return keyboard focus from hidden embedded view to s.view")
			}

			// Unhandled keyDown: on EtchClipView emits driver.ViewKey with Code, Key, PhysicalKey, Mods, View.
			h.events = nil
			const kVK_ANSI_K = 0x28
			keyEv := msgKeyEvent(
				class("NSEvent"),
				sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
				10, NSPoint{}, 1<<20 /* ModSuper */, 0, sendInt(w.win, "windowNumber"), 0,
				nsString("k"), nsString("k"), false, kVK_ANSI_K,
			)
			send(v1.clip, "keyDown:", uintptr(keyEv))
			var viewKeys []driver.SurfaceEvent
			for _, e := range h.events {
				if e.Kind == driver.ViewKey {
					viewKeys = append(viewKeys, e)
				}
			}
			if len(viewKeys) != 1 {
				t.Fatalf("unhandled keyDown emitted %d ViewKey events (%+v), want 1", len(viewKeys), h.events)
			}
			if vk := viewKeys[0]; vk.Key != driver.KeyK || vk.PhysicalKey != driver.KeyK ||
				vk.Code != driver.CodeKeyK || vk.Mods != driver.ModSuper || vk.View != driver.EmbeddedView(v1) {
				t.Fatalf("ViewKey = %+v, want KeyK/CodeKeyK/ModSuper/v1", vk)
			}

			// Tab key on EtchClipView must NOT emit ViewKey (handled by AppKit key-view loop).
			h.events = nil
			tabEv := msgKeyEvent(
				class("NSEvent"),
				sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
				10, NSPoint{}, 0, 0, sendInt(w.win, "windowNumber"), 0,
				nsString("\t"), nsString("\t"), false, 0x30, /* kVK_Tab */
			)
			send(v1.clip, "keyDown:", uintptr(tabEv))
			for _, e := range h.events {
				if e.Kind == driver.ViewKey {
					t.Fatalf("Tab keyDown unexpectedly emitted ViewKey: %+v", e)
				}
			}

			// cancelOperation: on EtchClipView emits ViewKey(KeyEscape, CodeEscape).
			h.events = nil
			send(v1.clip, "cancelOperation:", 0)
			viewKeys = nil
			for _, e := range h.events {
				if e.Kind == driver.ViewKey {
					viewKeys = append(viewKeys, e)
				}
			}
			if len(viewKeys) != 1 || viewKeys[0].Key != driver.KeyEscape || viewKeys[0].Code != driver.CodeEscape || viewKeys[0].View != driver.EmbeddedView(v1) {
				t.Fatalf("cancelOperation ViewKey = %+v, want KeyEscape/CodeEscape/v1", viewKeys)
			}

			// Host window cleanup cascades closeEmbeddedViews cleanly without leaks.
			w.cleanup()
			if !v1.closed || !v2.closed || len(w.embeddedViews) != 0 {
				t.Fatalf("after host cleanup: v1.closed=%v v2.closed=%v remaining=%d", v1.closed, v2.closed, len(w.embeddedViews))
			}
			if send(tfSingle, "superview") != 0 || send(container, "superview") != 0 {
				t.Fatal("embedded NSViews remained attached after host window cleanup")
			}
		})
	})
}

func TestLiveEmbedTrafficLightsExcludedAndAccessibilityGraft(t *testing.T) {
	bg := driver.Color{R: 0x20, G: 0x20, B: 0x20, A: 255}
	_, w, s, _ := newLiveEmbedWindow(t, &driver.WindowOptions{
		Title:           "HiddenTitleBarEmbed",
		Width:           400,
		Height:          300,
		UseContentSize:  true,
		Closable:        true,
		Minimizable:     true,
		Resizable:       true,
		TitleBarStyle:   "hidden",
		BackgroundColor: &bg,
		Surface:         true,
	})
	runOnMain(t, func(t mainT) {
		withPool(func() {
			nv := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{})
			defer release(nv)
			ev, err := s.EmbedView(uintptr(nv))
			if err != nil {
				t.Fatalf("EmbedView: %v", err)
			}
			v := ev.(*window)
			// Place embedded view covering the full window including under traffic lights.
			s.PlaceViews([]driver.ViewPlacement{{
				View:    v,
				Frame:   driver.RectF{X: 0, Y: 0, W: 400, H: 300},
				Clip:    driver.RectF{X: 0, Y: 0, W: 400, H: 300},
				Opacity: 1,
			}})

			// Clicking the standard close traffic light button must NOT report hitTestInClip.
			if closeBtn := send(w.win, "standardWindowButton:", 0); closeBtn != 0 {
				btnBounds := msgRect(closeBtn, sel("bounds"))
				centerInWin := msgConvertRectView(closeBtn, sel("convertRect:toView:"), NSRect{
					Origin: NSPoint{X: btnBounds.Size.Width / 2, Y: btnBounds.Size.Height / 2},
					Size:   NSSize{Width: 1, Height: 1},
				}, 0)
				btnEv := makeMouseEvent(w.win, nsEventTypeLeftMouseDown, centerInWin.Origin, 0, 1)
				if w.hitTestInClip(btnEv, v.clip) {
					t.Fatal("click on close traffic-light button falsely matched hitTestInClip")
				}
			}

			// Verify accessibility grafting: EtchClipView hides duplicate children,
			// while UpdateAccessibility grafts v.embeddedView under the AccessNode.
			clipChildren := send(v.clip, "accessibilityChildren")
			if sendInt(clipChildren, "count") != 0 {
				t.Fatalf("EtchClipView.accessibilityChildren count = %d, want 0", sendInt(clipChildren, "count"))
			}
			s.UpdateAccessibility(&driver.AccessTree{
				Nodes: []driver.AccessNode{
					{ID: 1, Parent: -1, Role: driver.RoleGroup, View: v, Bounds: driver.RectF{W: 400, H: 300}},
				},
			})
			el := s.elements[1]
			if el == nil {
				t.Fatal("missing accessibility element for embedded view node")
			}
			if v.accessParent != el.obj {
				t.Fatalf("v.accessParent = %#x, want %#x", v.accessParent, el.obj)
			}
			nodeKids := send(el.obj, "accessibilityChildren")
			if sendInt(nodeKids, "count") != 1 || send(nodeKids, "objectAtIndex:", 0) != nv {
				t.Fatalf("accessibility element children did not graft embedded NSView %#x", nv)
			}
		})
	})
}
