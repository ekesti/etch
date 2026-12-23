//go:build darwin && !ios

package darwin

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
)

// frameHandler is a window handler that leaves the paced frames it is
// sent to draw later while wait is true.
type frameHandler struct {
	driver.WindowHandler
	wait   bool
	paced  []bool
	events []driver.SurfaceEvent
}

func (h *frameHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind != driver.SurfaceFrame {
		return driver.OutcomeIgnored
	}
	h.paced = append(h.paced, ev.Paced)
	h.events = append(h.events, ev)
	if ev.Paced && h.wait {
		return driver.OutcomeDeferred
	}
	return driver.OutcomeIgnored
}

// TestDeferredFrames checks that the display link keeps running while the
// content leaves a paced frame to draw later, and only then: once FrameNow
// draws it, and once the content draws any other frame instead (as a
// resize's, or a paced one it can draw), which draws what the one left
// would have, as the content then never calls FrameNow for it.
func TestDeferredFrames(t *testing.T) {
	h := &frameHandler{}
	s := &surface{w: &window{h: h}}
	h.wait = true
	s.frameNow(true)
	if !s.deferred {
		t.Fatal("a paced frame left to draw later: not deferred")
	}
	h.wait = false
	s.FrameNow()
	if s.deferred || h.paced[len(h.paced)-1] {
		t.Fatalf("drawn at once: deferred %v, sent paced %v", s.deferred, h.paced[len(h.paced)-1])
	}

	// A frame AppKit displays, not paced, draws the one left.
	h.wait = true
	s.frameNow(true)
	s.frameNow(false)
	if s.deferred {
		t.Fatal("a frame drawn meanwhile left the link running")
	}

	// A paced frame the content draws, as after its renderer was let go.
	s.frameNow(true)
	h.wait = false
	s.frameNow(true)
	if s.deferred {
		t.Fatal("a paced frame drawn left the link running")
	}

	// Refreshes passing while the content waits keep it deferred.
	h.wait = true
	s.frameNow(true)
	s.frameNow(true)
	if !s.deferred {
		t.Fatal("refreshes passing while the content waits: not deferred")
	}
}

type testPostHandler struct {
	driver.AppHandler
	queue []func()
}

func (h *testPostHandler) Post(fn func()) bool {
	h.queue = append(h.queue, fn)
	return true
}

func (h *testPostHandler) drain() {
	for len(h.queue) > 0 {
		fn := h.queue[0]
		h.queue[0] = nil
		h.queue = h.queue[1:]
		fn()
	}
}

// TestDrawSoon checks that a frame asked for after a pause draws from the
// backend's queue, outside AppKit's display of views (#883), once however
// often it is asked for meanwhile, and not at all when another drew
// first, as a resize's does when AppKit displays the view, unless it was
// asked for again after that one.
func TestDrawSoon(t *testing.T) {
	h := &frameHandler{}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	s := &surface{w: &window{b: b, h: h}, view: 1}
	b.bySurface[s.view] = s
	s.drawSoon()
	s.drawSoon()
	if len(h.paced) != 0 {
		t.Fatal("drew at once")
	}
	ph.drain()
	if len(h.paced) != 1 || h.paced[0] {
		t.Fatalf("frames drawn from the queue: %v, want one not paced", h.paced)
	}

	s.drawSoon()
	s.frameNow(false)
	ph.drain()
	if len(h.paced) != 2 {
		t.Fatalf("drew %d frames, want the one drawn meanwhile alone", len(h.paced)-1)
	}

	// One asked for after the frame drawn meanwhile, as once the window
	// whose first frame AppKit drew while the window was out of sight
	// shows (SurfaceShown), still draws: dropped with the first, what
	// moves would stop for good.
	s.drawSoon()
	s.frameNow(false)
	s.drawSoon()
	ph.drain()
	if len(h.paced) != 4 || s.soon {
		t.Fatalf("asked for after the frame drawn meanwhile: drew %d frames from the queue, want 1", len(h.paced)-3)
	}

	// A window closed meanwhile draws none.
	s.drawSoon()
	s.w.closed = true
	ph.drain()
	if len(h.paced) != 4 || s.soon {
		t.Fatalf("a closed window drew %d frames (soon %v)", len(h.paced)-4, s.soon)
	}
}

func TestRenderHostAndCompositorCaps(t *testing.T) {
	s := &surface{w: &window{}}
	var host driver.RenderHost = s
	var comp driver.CompositorHost = s
	if host == nil || comp == nil {
		t.Fatal("surface must satisfy RenderHost and CompositorHost")
	}

	caps := s.Caps()
	wantBase := driver.CapEmbeddedViews | driver.CapMetalLayer | driver.CapImmediateFrames
	if !caps.Has(wantBase) {
		t.Fatalf("Caps() = %#x, missing base caps %#x", caps, wantBase)
	}
	if caps.Has(driver.CapCompositorTree) {
		t.Fatalf("Caps() unexpectedly set CapCompositorTree before Darwin native layer promotion: %#x", caps)
	}
	if caps.Has(driver.CapDisplayLink) || caps.Has(driver.CapFrameRateControl) {
		t.Fatalf("Caps() without display link unexpectedly set link caps: %#x", caps)
	}
	if caps.Has(driver.CapVibrancy) {
		t.Fatalf("Caps() without material unexpectedly set CapVibrancy: %#x", caps)
	}

	s.link = 1
	s.w.effect = 1
	caps = s.Caps()
	wantFull := wantBase | driver.CapDisplayLink | driver.CapFrameRateControl | driver.CapVibrancy
	if !caps.Has(wantFull) {
		t.Fatalf("Caps() = %#x, missing expected caps %#x", caps, wantFull)
	}

	s.metal = 42
	native := s.Native()
	if native.View != 0 || native.Layer != 0 || native.MetalLayer != 42 {
		t.Fatalf("Native() = %+v, want MetalLayer=42 and zero View/Layer", native)
	}
}

func TestRequestFrameImmediateVsPaced(t *testing.T) {
	h := &frameHandler{}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	s := &surface{w: &window{b: b, h: h}}
	b.bySurface[0] = s

	// Recently drew: FramePaced schedules a paced timer without queuing drawSoon.
	s.lastFrame = time.Now()
	s.RequestFrame(driver.FramePaced)
	if !s.timing || s.soon {
		t.Fatalf("FramePaced with recent frame: timing=%v soon=%v, want timing=true soon=false", s.timing, s.soon)
	}
	ph.drain()
	if len(h.events) != 0 {
		t.Fatalf("FramePaced drained %d frames immediately, want 0", len(h.events))
	}

	// FrameImmediate bypasses a pending paced fallback timer and queues drawSoon.
	s.lastFrame = time.Now()
	s.RequestFrame(driver.FrameImmediate)
	if !s.soon {
		t.Fatalf("FrameImmediate while timing=true: soon=%v, want true", s.soon)
	}
	s.timing = false
	ph.drain()
	if len(h.events) != 1 {
		t.Fatalf("FrameImmediate drained %d frames, want 1", len(h.events))
	}
	ev := h.events[0]
	if ev.Paced {
		t.Fatal("FrameImmediate event unexpectedly marked Paced=true")
	}
	if ev.Timestamp <= 0 {
		t.Fatalf("FrameImmediate Timestamp = %v, want > 0", ev.Timestamp)
	}
	if ev.RefreshPeriod <= 0 {
		t.Fatalf("FrameImmediate RefreshPeriod = %v, want > 0", ev.RefreshPeriod)
	}

	// Closed window ignores RequestFrame completely.
	s.w.closed = true
	s.RequestFrame(driver.FrameImmediate)
	if s.soon || s.timing {
		t.Fatalf("closed window RequestFrame set soon=%v timing=%v", s.soon, s.timing)
	}
}

func TestDisplayLinkTiming(t *testing.T) {
	now := 10 * time.Second
	fallback := time.Second / 60

	target, refresh := displayLinkTiming(now, 100.0, 100.0+1.0/120.0, true, 1.0/120.0, fallback)
	if refresh < 8*time.Millisecond || refresh > 9*time.Millisecond {
		t.Fatalf("120Hz refresh = %v, want ~8.33ms", refresh)
	}
	if target <= now || target-now != refresh {
		t.Fatalf("target = %v (delta %v), want now+%v", target, target-now, refresh)
	}

	// Negative delta snaps TargetPresent ahead by at least refreshPeriod.
	target, refresh = displayLinkTiming(now, 100.010, 100.005, true, 0, fallback)
	if target != now+fallback {
		t.Fatalf("clamped target = %v, want %v", target, now+fallback)
	}
	if refresh != fallback {
		t.Fatalf("fallback refresh = %v, want %v", refresh, fallback)
	}
}

func TestSetOpaqueCachingAndMaterialOverride(t *testing.T) {
	s := &surface{w: &window{}}

	// Initial opaque=true applies cleanly.
	s.SetOpaque(true)
	if !s.opaqueSet || !s.opaque {
		t.Fatalf("after SetOpaque(true): opaqueSet=%v opaque=%v, want true/true", s.opaqueSet, s.opaque)
	}

	// Redundant call with identical effective opacity is a no-op (even if a fake
	// metal id were present, it must not dereference ObjC).
	s.metal = 1
	s.SetOpaque(true)
	if !s.opaqueSet || !s.opaque {
		t.Fatalf("redundant SetOpaque(true): opaqueSet=%v opaque=%v", s.opaqueSet, s.opaque)
	}
	s.metal = 0

	// Enabling vibrancy (ShowsMaterial) forces effective opacity to false.
	s.w.effect = 1
	s.SetOpaque(true)
	if !s.opaqueSet || s.opaque {
		t.Fatalf("with vibrancy SetOpaque(true): opaqueSet=%v opaque=%v, want true/false", s.opaqueSet, s.opaque)
	}

	// Calling SetOpaque(false) while vibrancy already forced effective=false is redundant.
	s.metal = 1
	s.SetOpaque(false)
	s.metal = 0

	// Removing vibrancy restores wantOpaque automatically via syncOpacity().
	s.SetOpaque(true)
	s.w.effect = 0
	s.syncOpacity()
	if !s.opaque {
		t.Fatal("after clearing vibrancy, syncOpacity() should restore opaque=true")
	}
	// Enabling vibrancy forces opaque=false automatically via syncOpacity().
	s.w.effect = 1
	s.syncOpacity()
	if s.opaque {
		t.Fatal("after enabling vibrancy, syncOpacity() should force opaque=false")
	}
}

func TestSetResidencyTransitions(t *testing.T) {
	s := &surface{w: &window{}}

	// Active and Tier1A keep a running link active.
	s.linkRunning = true
	s.SetResidency(driver.ResidencyActive)
	if s.residency != driver.ResidencyActive || !s.linkRunning {
		t.Fatalf("ResidencyActive: residency=%v linkRunning=%v", s.residency, s.linkRunning)
	}
	s.SetResidency(driver.ResidencyTier1A)
	if s.residency != driver.ResidencyTier1A || !s.linkRunning {
		t.Fatalf("ResidencyTier1A: residency=%v linkRunning=%v", s.residency, s.linkRunning)
	}

	// Tier1B does not pause while a frame is due or deferred.
	s.due = true
	s.SetResidency(driver.ResidencyTier1B)
	if s.residency != driver.ResidencyTier1B || !s.linkRunning {
		t.Fatalf("ResidencyTier1B while due: residency=%v linkRunning=%v", s.residency, s.linkRunning)
	}
	s.due = false
	s.deferred = true
	s.SetResidency(driver.ResidencyTier1B)
	if !s.linkRunning {
		t.Fatal("ResidencyTier1B while deferred unexpectedly paused link")
	}

	// Tier1B pauses when neither due nor deferred.
	s.deferred = false
	s.SetResidency(driver.ResidencyTier1B)
	if s.linkRunning {
		t.Fatal("ResidencyTier1B while idle did not pause link")
	}

	// ResidencyHidden pauses link immediately.
	s.linkRunning = true
	s.due = true
	s.SetResidency(driver.ResidencyHidden)
	if s.residency != driver.ResidencyHidden || s.linkRunning {
		t.Fatalf("ResidencyHidden: residency=%v linkRunning=%v, want paused", s.residency, s.linkRunning)
	}

	// ResidencyLowMemory pauses link immediately.
	s.linkRunning = true
	s.deferred = true
	s.SetResidency(driver.ResidencyLowMemory)
	if s.residency != driver.ResidencyLowMemory || s.linkRunning {
		t.Fatalf("ResidencyLowMemory: residency=%v linkRunning=%v, want paused", s.residency, s.linkRunning)
	}
}

func TestSyncCompositorZeroAllocAndFallback(t *testing.T) {
	s := &surface{w: &window{}}

	if !s.SyncCompositor(nil) {
		t.Fatal("SyncCompositor(nil) returned false, want true")
	}

	layers := []driver.CompositorLayer{
		{
			ID:      1,
			Kind:    driver.CompositorVibrancy,
			Opacity: 1,
			Rect:    driver.RectF{X: 0, Y: 0, W: 240, H: 600},
		},
		{
			ID:      2,
			Kind:    driver.CompositorNativeView,
			ZOrder:  1,
			Opacity: 1,
			Handle:  0x1234,
			Rect:    driver.RectF{X: 240, Y: 0, W: 600, H: 600},
		},
	}

	// Unpromoted layers currently fall back cleanly to GPU rendering (false) with zero allocs.
	if s.SyncCompositor(layers) {
		t.Fatal("SyncCompositor unexpectedly claimed native promotion")
	}
	allocs := testing.AllocsPerRun(100, func() {
		if s.SyncCompositor(layers) {
			t.Fatal("unchanged rejected SyncCompositor returned true")
		}
	})
	if allocs != 0 {
		t.Fatalf("unchanged SyncCompositor allocs = %v, want 0", allocs)
	}
	if !s.SyncCompositor(nil) {
		t.Fatal("SyncCompositor(nil) returned false, want true")
	}
}

func TestPlaceViewsDiffZeroAlloc(t *testing.T) {
	s := &surface{w: &window{}}

	// Initial empty placement initializes state without AppKit calls.
	s.PlaceViews(nil)
	if !s.placedInit || len(s.placed) != 0 {
		t.Fatalf("after PlaceViews(nil): placedInit=%v len=%d", s.placedInit, len(s.placed))
	}
	allocs := testing.AllocsPerRun(100, func() {
		s.PlaceViews(nil)
	})
	if allocs != 0 {
		t.Fatalf("unchanged empty PlaceViews allocs = %v, want 0", allocs)
	}

	// Unchanged non-empty placement short-circuits with zero AppKit calls and zero allocs.
	views := []driver.ViewPlacement{
		{
			Frame:   driver.RectF{X: 10, Y: 20, W: 300, H: 200},
			Clip:    driver.RectF{X: 10, Y: 20, W: 300, H: 200},
			Opacity: 1,
		},
	}
	s.placed = append(s.placed[:0], views...)
	s.placedHeight = 0
	s.placedInit = true
	allocs = testing.AllocsPerRun(100, func() {
		s.PlaceViews(views)
	})
	if allocs != 0 {
		t.Fatalf("unchanged PlaceViews allocs = %v, want 0", allocs)
	}
}

func TestMemoryPressureMonitorAndBroadcast(t *testing.T) {
	var got []driver.SurfaceEventKind
	b := &Backend{
		bySurface: map[id]*surface{
			1: {w: &window{h: eventFuncHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev.Kind)
				return driver.OutcomeHandled
			}}}},
			2: {w: &window{h: eventFuncHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev.Kind)
				return driver.OutcomeHandled
			}}}},
			3: {w: &window{closed: true, h: eventFuncHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev.Kind)
				return driver.OutcomeHandled
			}}}},
		},
	}

	b.startMemoryPressureMonitor()
	if !memPressureAvailable {
		t.Skip("libdispatch memorypressure symbol unavailable")
	}
	if b.memPressureSrc == 0 || b.memPressureQueue == 0 {
		t.Fatalf("expected memory pressure source & queue initialized, got src=%v q=%v", b.memPressureSrc, b.memPressureQueue)
	}
	// Idempotent second start.
	srcBefore := b.memPressureSrc
	b.startMemoryPressureMonitor()
	if b.memPressureSrc != srcBefore {
		t.Fatalf("second startMemoryPressureMonitor replaced source: %v -> %v", srcBefore, b.memPressureSrc)
	}

	b.broadcastLowMemory()
	if len(got) != 2 {
		t.Fatalf("broadcastLowMemory delivered %d events (%v), want 2 (closed skipped)", len(got), got)
	}
	for i, k := range got {
		if k != driver.SurfaceLowMemory {
			t.Fatalf("event[%d] Kind = %v, want SurfaceLowMemory", i, k)
		}
	}

	b.stopMemoryPressureMonitor()
	if b.memPressureSrc != 0 || b.memPressureQueue != 0 {
		t.Fatalf("stopMemoryPressureMonitor left non-zero handles: src=%v q=%v", b.memPressureSrc, b.memPressureQueue)
	}
	// Second stop is a safe no-op.
	b.stopMemoryPressureMonitor()

	// When AppHandler is attached, broadcastLowMemory dispatches MemoryWarning.
	var warned int
	bh := &memoryWarningHandler{onWarn: func() { warned++ }}
	b.h = bh
	b.broadcastLowMemory()
	if warned != 1 {
		t.Fatalf("broadcastLowMemory with AppHandler called MemoryWarning %d times, want 1", warned)
	}
}

type memoryWarningHandler struct {
	driver.AppHandler
	onWarn func()
}

func (h *memoryWarningHandler) MemoryWarning() {
	if h.onWarn != nil {
		h.onWarn()
	}
}

type eventFuncHandler struct {
	driver.WindowHandler
	fn func(driver.SurfaceEvent) driver.EventOutcome
}

func (f eventFuncHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	return f.fn(ev)
}

func TestProMotionFrameRateRange(t *testing.T) {
	if r, ok := proMotionFrameRateRange(0, 120, true); !ok || r != (caFrameRateRange{Minimum: 120, Maximum: 120, Preferred: 120}) {
		t.Fatalf("active ProMotion range = %+v (ok=%v), want 120..120/120", r, ok)
	}
	if r, ok := proMotionFrameRateRange(0, 120, false); !ok || r != (caFrameRateRange{}) {
		t.Fatalf("idle ProMotion range = %+v (ok=%v), want default zero range", r, ok)
	}
	if r, ok := proMotionFrameRateRange(0, 60, true); !ok || r != (caFrameRateRange{}) {
		t.Fatalf("60Hz range = %+v (ok=%v), want default zero range", r, ok)
	}
	if r, ok := proMotionFrameRateRange(60, 120, true); !ok || r != (caFrameRateRange{Minimum: 60, Maximum: 60, Preferred: 60}) {
		t.Fatalf("custom 60fps override = %+v (ok=%v)", r, ok)
	}
}

func TestDisplayLinkIdleCoastHysteresis(t *testing.T) {
	h := &frameHandler{}
	s := &surface{w: &window{h: h}, linkRunning: true}

	for i := range displayLinkIdleCoastTicks {
		s.handleDisplayLinkTick(0)
		if !s.linkRunning {
			t.Fatalf("tick %d paused link early before %d coast ticks", i+1, displayLinkIdleCoastTicks)
		}
		if s.idleTicks != uint8(i+1) {
			t.Fatalf("tick %d idleTicks = %d, want %d", i+1, s.idleTicks, i+1)
		}
		if len(h.events) != 0 {
			t.Fatalf("tick %d dispatched unexpected frame events: %d", i+1, len(h.events))
		}
	}

	// A due frame resets idleTicks and keeps the link running.
	s.due = true
	s.handleDisplayLinkTick(0)
	if len(h.events) != 1 || !s.linkRunning || s.idleTicks != 0 {
		t.Fatalf("due tick: events=%d linkRunning=%v idleTicks=%d", len(h.events), s.linkRunning, s.idleTicks)
	}

	// Deferred frames keep the link running without incrementing idleTicks.
	h.wait = true
	s.deferred = true
	for i := range displayLinkIdleCoastTicks + 2 {
		s.handleDisplayLinkTick(0)
		if !s.linkRunning || s.idleTicks != 0 {
			t.Fatalf("deferred tick %d: linkRunning=%v idleTicks=%d", i+1, s.linkRunning, s.idleTicks)
		}
	}

	// Clearing deferred allows displayLinkIdleCoastTicks empty ticks before pausing on the next.
	h.wait = false
	s.deferred = false
	for range displayLinkIdleCoastTicks {
		s.handleDisplayLinkTick(0)
		if !s.linkRunning {
			t.Fatal("link paused before coast window elapsed after deferred cleared")
		}
	}
	s.handleDisplayLinkTick(0)
	if s.linkRunning || s.idleTicks != 0 {
		t.Fatalf("after coast elapsed: linkRunning=%v idleTicks=%d, want false/0", s.linkRunning, s.idleTicks)
	}
}

func TestDisplayLinkImmediateWakeStaysPausedAndBypassesCoast(t *testing.T) {
	if displayLinkIdleCoastTicks != 10 {
		t.Fatalf("displayLinkIdleCoastTicks = %d, want 10", displayLinkIdleCoastTicks)
	}
	h := &frameHandler{}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	s := &surface{w: &window{b: b, h: h}}
	b.bySurface[0] = s

	// 1. Isolated FrameImmediate while link is paused draws via drawSoon without starting CADisplayLink.
	s.lastFrame = time.Now()
	s.requestFrameDisplayLink(driver.FrameImmediate, true)
	if !s.soon || s.linkRunning || s.due {
		t.Fatalf("isolated immediate wake: soon=%v linkRunning=%v due=%v, want true/false/false", s.soon, s.linkRunning, s.due)
	}
	ph.drain()
	if len(h.events) != 1 || h.events[0].Paced {
		t.Fatalf("isolated immediate wake events = %+v, want 1 unpaced event", h.events)
	}

	// 2. Follow-up FramePaced within 2*refresh starts the display link.
	s.lastFrame = time.Now()
	s.requestFrameDisplayLink(driver.FramePaced, true)
	if !s.linkRunning || !s.due || s.soon {
		t.Fatalf("paced follow-up: linkRunning=%v due=%v soon=%v, want true/true/false", s.linkRunning, s.due, s.soon)
	}

	// 3. Cold FrameImmediate arriving during idle coasting (!due && !deferred) bypasses the coast tick via drawSoon.
	s.due = false
	s.deferred = false
	s.lastFrame = time.Now().Add(-time.Second)
	s.requestFrameDisplayLink(driver.FrameImmediate, true)
	if !s.soon || s.due {
		t.Fatalf("cold immediate during coast: soon=%v due=%v, want true/false", s.soon, s.due)
	}
	ph.drain()
	// 4. Warm FrameImmediate arriving while link is running & coasting (!due && !deferred) also bypasses coast via drawSoon.
	s.due = false
	s.deferred = false
	s.soon = false
	s.lastFrame = time.Now()
	s.requestFrameDisplayLink(driver.FrameImmediate, true)
	if !s.soon || s.due {
		t.Fatalf("warm immediate during idle coast: soon=%v due=%v, want true/false", s.soon, s.due)
	}
	ph.drain()
	if len(h.events) != 3 || h.events[2].Paced {
		t.Fatalf("expected third unpaced immediate event during warm idle coast, got %+v", h.events)
	}

	// 5. Cold FramePaced while paused (e.g. slow scroll with >2*refresh gaps) draws immediately
	//    via drawSoon AND arms CADisplayLink so ProMotion stays locked for follow-up ticks.
	s.linkRunning = false
	s.due = false
	s.deferred = false
	s.soon = false
	s.lastFrame = time.Now().Add(-time.Second)
	s.requestFrameDisplayLink(driver.FramePaced, true)
	if !s.soon || !s.linkRunning || s.due {
		t.Fatalf("cold FramePaced while paused: soon=%v linkRunning=%v due=%v, want true/true/false", s.soon, s.linkRunning, s.due)
	}
	ph.drain()
	if len(h.events) != 4 || h.events[3].Paced {
		t.Fatalf("expected fourth immediate cold FramePaced event, got %+v", h.events)
	}
}

func TestInFramePacedRequestUsesDisplayLinkEvenAfterSlowFrame(t *testing.T) {
	h := &frameHandler{}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	s := &surface{w: &window{b: b, h: h}}
	b.bySurface[0] = s

	// Simulate being inside a frame whose duration exceeded 2*refresh while CADisplayLink is paused.
	s.inFrame = true
	s.lastFrame = time.Now().Add(-50 * time.Millisecond)
	s.requestFrameDisplayLink(driver.FramePaced, true)
	s.inFrame = false

	if s.soon || len(ph.queue) != 0 {
		t.Fatalf("in-frame FramePaced fell back to drawSoon (soon=%v queued=%d), risking main-loop spin", s.soon, len(ph.queue))
	}
	if !s.linkRunning || !s.due {
		t.Fatalf("in-frame FramePaced did not engage CADisplayLink: linkRunning=%v due=%v", s.linkRunning, s.due)
	}
}

func TestSurfaceLiveResizeHookGravityAndBackground(t *testing.T) {
	if got := topLeftContentsGravity(true); got != "bottomLeft" {
		t.Fatalf("topLeftContentsGravity(flipped=true) = %q, want bottomLeft", got)
	}
	if got := topLeftContentsGravity(false); got != "topLeft" {
		t.Fatalf("topLeftContentsGravity(flipped=false) = %q, want topLeft", got)
	}

	h := &frameHandler{}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	winBg := driver.Color{R: 0x17, G: 0x17, B: 0x16, A: 255}
	w := &window{b: b, h: h, opts: &driver.WindowOptions{BackgroundColor: &winBg}}
	s := &surface{w: w}
	b.bySurface[0] = s

	var lr interface{ InLiveResize() bool } = s
	if lr.InLiveResize() {
		t.Fatal("InLiveResize() = true initially, want false")
	}

	// viewWillStartLiveResize latches liveResizing so Metal keeps presentsWithTransaction=true
	// and RequestFrame suppresses out-of-band resize draws.
	s.handleWillStartLiveResize()
	if !lr.InLiveResize() {
		t.Fatal("InLiveResize() = false after handleWillStartLiveResize, want true")
	}
	s.resized = true
	s.RequestFrame(driver.FrameImmediate)
	if s.soon || len(ph.queue) != 0 {
		t.Fatalf("RequestFrame during live resize queued out-of-band frame: soon=%v queue=%d", s.soon, len(ph.queue))
	}

	// viewDidEndLiveResize clears liveResizing and flushes pending resize frame.
	s.handleDidEndLiveResize()
	if lr.InLiveResize() {
		t.Fatal("InLiveResize() = true after handleDidEndLiveResize, want false")
	}
	if !s.soon || len(ph.queue) != 1 {
		t.Fatalf("handleDidEndLiveResize did not schedule pending resize frame: soon=%v queue=%d", s.soon, len(ph.queue))
	}
	ph.drain()
	if len(h.events) != 1 {
		t.Fatalf("expected 1 post-live-resize frame event, got %d", len(h.events))
	}

	// Clean live resize exit with no pending work schedules nothing.
	s.handleWillStartLiveResize()
	s.handleDidEndLiveResize()
	if s.soon || len(ph.queue) != 0 {
		t.Fatalf("clean handleDidEndLiveResize unexpectedly scheduled frame: soon=%v queue=%d", s.soon, len(ph.queue))
	}

	// effectiveBg falls back to window options, then tracks SetBackground updates.
	if bg, ok := s.effectiveBg(); !ok || bg != winBg {
		t.Fatalf("effectiveBg() fallback = (%+v, %v), want (%+v, true)", bg, ok, winBg)
	}
	lightBg := driver.Color{R: 0xFA, G: 0xF9, B: 0xF5, A: 255}
	s.SetBackground(lightBg)
	if bg, ok := s.effectiveBg(); !ok || bg != lightBg {
		t.Fatalf("effectiveBg() after SetBackground = (%+v, %v), want (%+v, true)", bg, ok, lightBg)
	}
	s.SetBackground(driver.Color{})
	if _, ok := s.effectiveBg(); ok {
		t.Fatal("effectiveBg() after transparent SetBackground = ok, want false")
	}
}

func TestSC05Darwin10OccludedDisplayLinkSuppressionAndMT02(t *testing.T) {
	h := &frameHandler{}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	s := &surface{w: &window{b: b, h: h}}
	b.bySurface[0] = s

	// 1. Before FirstFrame (!s.drawn), occluded RequestFrame still draws first frame via drawSoon.
	s.lastFrame = time.Now()
	s.requestFrameDisplayLink(driver.FrameImmediate, false)
	if !s.soon || s.linkRunning {
		t.Fatalf("pre-first-frame occluded request: soon=%v linkRunning=%v, want true/false", s.soon, s.linkRunning)
	}
	ph.drain()

	// 2. After FirstFrame (s.drawn == true), occluded FramePaced and FrameImmediate MUST NOT
	//    start CADisplayLink or queue drawSoon; they only record s.due = true and pause if running.
	s.FirstFrame()
	s.due = false
	s.soon = false
	s.lastFrame = time.Now()
	s.requestFrameDisplayLink(driver.FramePaced, false)
	if !s.due || s.linkRunning || s.soon {
		t.Fatalf("occluded drawn FramePaced: due=%v linkRunning=%v soon=%v, want true/false/false", s.due, s.linkRunning, s.soon)
	}

	s.linkRunning = true
	s.requestFrameDisplayLink(driver.FrameImmediate, false)
	if !s.due || s.linkRunning || s.soon {
		t.Fatalf("occluded drawn FrameImmediate while running: due=%v linkRunning=%v soon=%v, want true/false/false", s.due, s.linkRunning, s.soon)
	}

	// 3. MT-02: Visible window under ResidencyLowMemory or ResidencyHidden MUST STILL render normally!
	s.due = false
	s.soon = false
	s.SetResidency(driver.ResidencyLowMemory)
	s.lastFrame = time.Now()
	s.requestFrameDisplayLink(driver.FramePaced, true)
	if !s.linkRunning || !s.due {
		t.Fatalf("MT-02 regression: visible ResidencyLowMemory blocked CADisplayLink: linkRunning=%v due=%v", s.linkRunning, s.due)
	}
	s.linkRunning = false
	s.due = false
	s.SetResidency(driver.ResidencyHidden)
	s.requestFrameDisplayLink(driver.FrameImmediate, true)
	if !s.soon {
		t.Fatal("MT-02 regression: visible ResidencyHidden blocked FrameImmediate")
	}
}

func TestSC05Darwin13PopoverSurfaceShownWakesDueOrDeferred(t *testing.T) {
	var kinds []driver.SurfaceEventKind
	h := eventFuncHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
		kinds = append(kinds, ev.Kind)
		return driver.OutcomeHandled
	}}
	ph := &testPostHandler{}
	b := &Backend{h: ph, bySurface: map[id]*surface{}}
	w := &window{b: b, h: h}
	s := &surface{w: w, due: true}
	w.surface = s
	b.bySurface[0] = s

	// Showing popover with s.due == true sends SurfaceShown AND wakes FrameImmediate (drawSoon).
	w.tellPopoverOcclusionFor(true)
	if len(kinds) != 1 || kinds[0] != driver.SurfaceShown {
		t.Fatalf("expected SurfaceShown, got %v", kinds)
	}
	if !s.soon {
		t.Fatal("expected SurfaceShown with due=true to schedule immediate frame")
	}

	// Hide then show again with deferred=true wakes immediate frame as well.
	s.due = false
	s.soon = false
	ph.drain()
	w.tellPopoverOcclusionFor(false)
	s.deferred = true
	w.tellPopoverOcclusionFor(true)
	if !s.soon {
		t.Fatal("expected SurfaceShown with deferred=true to schedule immediate frame")
	}

	// Hide then show with !due && !deferred does NOT schedule spurious frame.
	s.deferred = false
	s.soon = false
	ph.drain()
	w.tellPopoverOcclusionFor(false)
	w.tellPopoverOcclusionFor(true)
	if s.soon {
		t.Fatal("expected SurfaceShown with !due && !deferred not to schedule spurious frame")
	}
}

func TestSC05DarwinMemoryPressureNormalBroadcast(t *testing.T) {
	var got []driver.SurfaceEventKind
	b := &Backend{
		bySurface: map[id]*surface{
			1: {w: &window{h: eventFuncHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev.Kind)
				return driver.OutcomeHandled
			}}}},
			2: {w: &window{closed: true, h: eventFuncHandler{fn: func(ev driver.SurfaceEvent) driver.EventOutcome {
				got = append(got, ev.Kind)
				return driver.OutcomeHandled
			}}}},
		},
	}

	b.handleMemoryPressure(dispatchMemoryPressureNormal)
	if len(got) != 1 || got[0] != driver.SurfaceMemoryNormal {
		t.Fatalf("handleMemoryPressure(NORMAL) delivered %v, want [SurfaceMemoryNormal]", got)
	}

	got = nil
	b.handleMemoryPressure(dispatchMemoryPressureWarn)
	if len(got) != 1 || got[0] != driver.SurfaceLowMemory {
		t.Fatalf("handleMemoryPressure(WARN) delivered %v, want [SurfaceLowMemory]", got)
	}
}
