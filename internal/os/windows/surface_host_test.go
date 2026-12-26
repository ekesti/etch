//go:build windows && (amd64 || arm64)

package windows

import (
	"testing"
	"time"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
)

func TestSurfaceCaps(t *testing.T) {
	origBuild := windowsBuild
	origEmbedAvail := embedDCompAvailable
	t.Cleanup(func() {
		windowsBuild = origBuild
		embedDCompAvailable = origEmbedAvail
	})

	for _, tc := range []struct {
		name       string
		build      uint32
		noRedirect bool
		hasEmbed   bool
		dcompAvail bool
		vibrancy   string
		want       driver.HostCaps
	}{
		{
			name:       "redirected_dcomp_available",
			build:      26100,
			dcompAvail: true,
			want:       driver.CapRefreshWait | driver.CapImmediateFrames | driver.CapEmbeddedViews,
		},
		{
			name:       "redirected_dcomp_unavailable",
			build:      26100,
			dcompAvail: false,
			want:       driver.CapRefreshWait | driver.CapImmediateFrames,
		},
		{
			name:       "redirected_with_embedded_view",
			build:      26100,
			hasEmbed:   true,
			dcompAvail: true,
			want:       driver.CapRefreshWait | driver.CapImmediateFrames | driver.CapDirectComposition | driver.CapEmbeddedViews,
		},
		{
			name:       "direct_composition_no_material",
			build:      26100,
			noRedirect: true,
			dcompAvail: true,
			want:       driver.CapRefreshWait | driver.CapImmediateFrames | driver.CapDirectComposition | driver.CapEmbeddedViews,
		},
		{
			name:       "direct_composition_vibrancy_win10",
			build:      19045,
			noRedirect: true,
			dcompAvail: true,
			vibrancy:   "mica",
			want:       driver.CapRefreshWait | driver.CapImmediateFrames | driver.CapDirectComposition | driver.CapEmbeddedViews,
		},
		{
			name:       "direct_composition_vibrancy_win11",
			build:      22621,
			noRedirect: true,
			dcompAvail: true,
			vibrancy:   "mica",
			want:       driver.CapRefreshWait | driver.CapImmediateFrames | driver.CapDirectComposition | driver.CapVibrancy | driver.CapEmbeddedViews,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			windowsBuild = func() uint32 { return tc.build }
			embedDCompAvailable = func() bool { return tc.dcompAvail }
			s := &surface{w: &window{noRedirect: tc.noRedirect, vibrancy: tc.vibrancy}}
			if tc.hasEmbed {
				s.embed = &embedLayer{}
			}
			if got := s.Caps(); got != tc.want {
				t.Fatalf("Caps() = %#x, want %#x", got, tc.want)
			}
		})
	}
}

func TestSurfaceSetOpaque(t *testing.T) {
	origBuild := windowsBuild
	t.Cleanup(func() { windowsBuild = origBuild })
	windowsBuild = func() uint32 { return 26100 }

	plain := &surface{w: &window{}}
	plain.SetOpaque(true)
	if !plain.opaqueSet || !plain.opaque {
		t.Fatalf("plain SetOpaque(true): opaque=%v opaqueSet=%v, want true/true", plain.opaque, plain.opaqueSet)
	}
	plain.SetOpaque(false)
	if !plain.opaqueSet || plain.opaque {
		t.Fatalf("plain SetOpaque(false): opaque=%v opaqueSet=%v, want false/true", plain.opaque, plain.opaqueSet)
	}

	material := &surface{w: &window{noRedirect: true, vibrancy: "mica"}}
	material.SetOpaque(true)
	if !material.opaqueSet || material.opaque {
		t.Fatalf("material SetOpaque(true): opaque=%v opaqueSet=%v, want false/true", material.opaque, material.opaqueSet)
	}
	material.w.vibrancy = ""
	material.syncOpacity()
	if !material.opaque {
		t.Fatal("clearing vibrancy should restore opaque=true via syncOpacity")
	}
	material.w.vibrancy = "mica"
	material.syncOpacity()
	if material.opaque {
		t.Fatal("enabling vibrancy should force opaque=false via syncOpacity")
	}
}

func TestSurfaceFrameEvent(t *testing.T) {
	s := &surface{w: &window{}}

	ev0 := s.frameEvent(false)
	if ev0.Kind != driver.SurfaceFrame {
		t.Fatalf("Kind = %v, want %v", ev0.Kind, driver.SurfaceFrame)
	}
	if ev0.Paced {
		t.Fatalf("Paced = true, want false")
	}
	if ev0.Timestamp <= 0 {
		t.Fatalf("Timestamp = %v, want > 0", ev0.Timestamp)
	}
	if ev0.RefreshPeriod != 0 {
		t.Fatalf("RefreshPeriod = %v with unknown rate, want 0", ev0.RefreshPeriod)
	}

	s.cachedRefresh = 120
	s.cachedRefreshValid = true
	ev1 := s.frameEvent(true)
	if !ev1.Paced {
		t.Fatalf("Paced = false, want true")
	}
	if ev1.Timestamp < ev0.Timestamp {
		t.Fatalf("Timestamp regressed: %v < %v", ev1.Timestamp, ev0.Timestamp)
	}
	want120 := time.Second / 120
	if ev1.RefreshPeriod != want120 {
		t.Fatalf("RefreshPeriod = %v, want %v", ev1.RefreshPeriod, want120)
	}

	// invalidateScreenSpace bumps screenSpaceGen past cachedRefreshGen.
	s.cachedRefreshGen = screenSpaceGen
	invalidateScreenSpace()
	if s.cachedRefreshGen == screenSpaceGen {
		t.Fatal("invalidateScreenSpace did not advance screenSpaceGen")
	}

	// Display and DPI transitions must invalidate cached refresh rate.
	s.message(0, wmDisplayChange, 0, 0)
	if s.cachedRefresh != 0 || s.cachedRefreshValid {
		t.Fatalf("wmDisplayChange did not clear cachedRefresh (%v, valid=%v)", s.cachedRefresh, s.cachedRefreshValid)
	}
	s.cachedRefresh = 60
	s.cachedRefreshValid = true
	s.message(0, wmDpiChanged, 0, 0)
	if s.cachedRefresh != 0 || s.cachedRefreshValid {
		t.Fatalf("wmDpiChanged did not clear cachedRefresh (%v, valid=%v)", s.cachedRefresh, s.cachedRefreshValid)
	}
}

func TestDWMTimingAndScrollPhase(t *testing.T) {
	if got := unsafe.Sizeof(dwmTimingInfo{}); got != 292 {
		t.Fatalf("dwmTimingInfo size = %d, want 292", got)
	}
	nowTS := 5 * time.Second
	freq := uint64(10_000_000) // 10 MHz QPC (100 ns/tick)
	period := uint64(83_333)   // ~120 Hz (8.3333 ms)
	nowQPC := uint64(100_000_000)

	// Case 1: qpcCompose in the future.
	tp, rp := computeDWMTargetPresent(nowTS, nowQPC, freq, nowQPC+50_000, period)
	if tp != nowTS+5*time.Millisecond {
		t.Fatalf("future compose TargetPresent = %v, want %v", tp, nowTS+5*time.Millisecond)
	}
	if wantRP := qpcToDuration(period, freq); rp != wantRP {
		t.Fatalf("RefreshPeriod = %v, want %v", rp, wantRP)
	}

	// Case 2: qpcCompose in the past advances by integral periods past nowQPC.
	tpPast, _ := computeDWMTargetPresent(nowTS, nowQPC, freq, nowQPC-period-10_000, period)
	wantDelta := qpcToDuration(period-10_000, freq)
	if tpPast != nowTS+wantDelta {
		t.Fatalf("past compose TargetPresent = %v, want %v", tpPast, nowTS+wantDelta)
	}

	// Case 3: zero frequency returns zeros safely.
	if tp0, rp0 := computeDWMTargetPresent(nowTS, nowQPC, 0, nowQPC+50_000, period); tp0 != 0 || rp0 != 0 {
		t.Fatalf("zero freq returned (%v, %v), want (0, 0)", tp0, rp0)
	}

	// ScrollPhase transitions: Began -> Changed -> Ended, then Began -> Cancelled.
	var got []driver.ScrollPhase
	h := scrollTestHandler{fn: func(ev driver.SurfaceEvent) {
		if ev.Kind == driver.PointerScroll {
			got = append(got, ev.ScrollPhase)
		}
	}}
	s := &surface{w: &window{h: h}}

	ev1 := driver.SurfaceEvent{Kind: driver.PointerScroll, X: 10, Y: 20, Precise: true}
	if ph := s.nextPreciseScrollPhase(0, ev1); ph != driver.ScrollPhaseBegan {
		t.Fatalf("first phase = %v, want ScrollPhaseBegan", ph)
	}
	got = append(got, driver.ScrollPhaseBegan)
	if ph := s.nextPreciseScrollPhase(0, ev1); ph != driver.ScrollPhaseChanged {
		t.Fatalf("second phase = %v, want ScrollPhaseChanged", ph)
	}
	got = append(got, driver.ScrollPhaseChanged)
	s.message(0, wmTimer, timerScrollEnd, 0)
	if s.scrolling {
		t.Fatal("s.scrolling still true after timerScrollEnd")
	}

	if ph := s.nextPreciseScrollPhase(0, ev1); ph != driver.ScrollPhaseBegan {
		t.Fatalf("post-end phase = %v, want ScrollPhaseBegan", ph)
	}
	got = append(got, driver.ScrollPhaseBegan)
	s.cancelScroll(0)
	if s.scrolling {
		t.Fatal("s.scrolling still true after cancelScroll")
	}

	want := []driver.ScrollPhase{
		driver.ScrollPhaseBegan,
		driver.ScrollPhaseChanged,
		driver.ScrollPhaseEnded,
		driver.ScrollPhaseBegan,
		driver.ScrollPhaseCancelled,
	}
	if len(got) != len(want) {
		t.Fatalf("phases = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("phase[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

type scrollTestHandler struct {
	driver.WindowHandler
	fn func(driver.SurfaceEvent)
}

func (f scrollTestHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	f.fn(ev)
	return driver.OutcomeHandled
}

func TestSurfacePointerUpEchoesClickCount(t *testing.T) {
	var got []driver.SurfaceEvent
	s := &surface{
		w: &window{
			h:    scrollTestHandler{fn: func(ev driver.SurfaceEvent) { got = append(got, ev) }},
			opts: &driver.WindowOptions{},
		},
	}
	lp := uintptr(40<<16 | 20)
	s.pointer(driver.PointerDown, lp, 0, 0)
	s.pointer(driver.PointerUp, lp, 0, 0)
	s.pointer(driver.PointerDown, lp, 0, 0)
	s.pointer(driver.PointerUp, lp, 0, 0)
	if len(got) != 4 {
		t.Fatalf("events = %d, want 4", len(got))
	}
	if got[0].Clicks != 1 || got[1].Clicks != 1 {
		t.Fatalf("first click down/up = (%d,%d), want (1,1)", got[0].Clicks, got[1].Clicks)
	}
	if got[2].Clicks != 2 || got[3].Clicks != 2 {
		t.Fatalf("double click down/up = (%d,%d), want (2,2)", got[2].Clicks, got[3].Clicks)
	}
	// Cancel clears pending pressClicks so a stray release reports 0.
	s.pointer(driver.PointerDown, lp, 0, 0)
	s.cancelPress()
	s.pointer(driver.PointerUp, lp, 0, 0)
	if last := got[len(got)-1]; last.Clicks != 0 {
		t.Fatalf("post-cancel release Clicks = %d, want 0", last.Clicks)
	}
}

func TestSurfaceEffectiveBgBrushFallbackAndInLiveResize(t *testing.T) {
	w := &window{bgBrush: 0x1111}
	s := &surface{w: w}

	var lr interface{ InLiveResize() bool } = s
	if lr.InLiveResize() {
		t.Fatal("InLiveResize() = true before inSizeMove, want false")
	}
	w.inSizeMove = true
	if lr.InLiveResize() {
		t.Fatal("InLiveResize() = true during pure titlebar move (inSizeMove without liveResizing), want false")
	}
	w.liveResizing = true
	if !lr.InLiveResize() {
		t.Fatal("InLiveResize() = false during active liveResizing, want true")
	}
	w.liveResizing = false
	w.inSizeMove = false
	if lr.InLiveResize() {
		t.Fatal("InLiveResize() = true after inSizeMove/liveResizing cleared, want false")
	}
	if ((*surface)(nil)).InLiveResize() {
		t.Fatal("nil surface InLiveResize() = true, want false")
	}

	// Falls back to parent window brush when surface bgBrush is 0.
	if got := s.effectiveBgBrush(); got != 0x1111 {
		t.Fatalf("effectiveBgBrush() fallback = %#x, want %#x", got, 0x1111)
	}
	// Prefers surface bgBrush once set.
	s.bgBrush = 0x2222
	if got := s.effectiveBgBrush(); got != 0x2222 {
		t.Fatalf("effectiveBgBrush() surface = %#x, want %#x", got, 0x2222)
	}
	// RequestFrame is suppressed while resizing immediately before drawNow().
	s.resizing = true
	s.RequestFrame(driver.FrameImmediate)
	if s.immediateReq {
		t.Fatal("RequestFrame should be suppressed while s.resizing is true")
	}
}

func TestOverlayDiffAndSurfaceReuseHelpers(t *testing.T) {
	anims := []driver.OverlayAnim{{
		Prop:     driver.OverlayPropOpacity,
		Curve:    driver.OverlayCurveCosine,
		From:     1,
		To:       0.2,
		Duration: 500 * time.Millisecond,
		Repeat:   -1,
	}}
	ol := driver.OverlayLayer{
		ID:           7,
		Rect:         driver.RectF{X: 10, Y: 20, W: 2, H: 18},
		CornerRadius: 1,
		Color:        [4]float32{0.9, 0.9, 0.9, 1},
		Opacity:      1,
		ScaleX:       1,
		ScaleY:       1,
		Anims:        anims,
	}
	wPx, hPx, radPx := overlaySurfaceMetrics(ol, 1.25)
	it := winOverlayItem{
		layer:      cloneOverlayLayer(ol),
		scale:      1.25,
		surfW:      wPx,
		surfH:      hPx,
		surfColor:  ol.Color,
		surfRadius: radPx,
		surface:    0xCAFE,
	}

	// Mutating caller's Anims slice must not mutate cloned snapshot.
	anims[0].To = 0.8
	if it.layer.Anims[0].To != 0.2 {
		t.Fatalf("cloneOverlayLayer aliased Anims slice: got %v, want 0.2", it.layer.Anims[0].To)
	}
	ol.Anims = []driver.OverlayAnim{{
		Prop:     driver.OverlayPropOpacity,
		Curve:    driver.OverlayCurveCosine,
		From:     1,
		To:       0.2,
		Duration: 500 * time.Millisecond,
		Repeat:   -1,
	}}

	if !overlayItemsMatchLayers([]winOverlayItem{it}, []driver.OverlayLayer{ol}, 1.25) {
		t.Fatal("expected exact match for identical overlay and scale")
	}
	if overlayItemsMatchLayers([]winOverlayItem{it}, []driver.OverlayLayer{ol}, 1.5) {
		t.Fatal("scale mismatch must not match")
	}

	// Moving X/Y breaks exact match but stays swapchain-surface compatible.
	moved := ol
	moved.Rect.X += 40
	moved.Rect.Y += 12
	if overlayItemsMatchLayers([]winOverlayItem{it}, []driver.OverlayLayer{moved}, 1.25) {
		t.Fatal("moved overlay must not match as unchanged")
	}
	if !overlayItemSurfaceCompatible(&it, moved, 1.25) {
		t.Fatal("moved overlay with identical size/color/radius must reuse swapchain surface")
	}

	// Changing pixel size or color invalidates surface reuse.
	resized := ol
	resized.Rect.W = 10
	if overlayItemSurfaceCompatible(&it, resized, 1.25) {
		t.Fatal("resized overlay must not be marked surface compatible")
	}
	recolored := ol
	recolored.Color[0] = 0.1
	if overlayItemSurfaceCompatible(&it, recolored, 1.25) {
		t.Fatal("recolored overlay must not be marked surface compatible")
	}

	// Empty SyncOverlays on an already-empty hidden overlay host is a clean no-op.
	s := &surface{hwnd: 1, w: &window{b: &Backend{}}, overlay: &winOverlayHost{}}
	if !s.SyncOverlays(nil) {
		t.Fatal("SyncOverlays(nil) on empty overlay host returned false, want true")
	}
}

func TestSurfaceIdleTimerHost(t *testing.T) {
	w := &window{}
	s := &surface{w: w}
	var host driver.IdleTimerHost = s

	var fired int
	host.ScheduleIdleTimer(50*time.Millisecond, func() {
		fired++
		// Re-arming inside the callback must not be wiped by post-callback cleanup.
		host.ScheduleIdleTimer(100*time.Millisecond, func() {
			fired += 10
		})
	})
	if s.idleTimerFn == nil {
		t.Fatal("expected idleTimerFn set after ScheduleIdleTimer")
	}

	s.message(0, wmTimer, timerIdleResidency, 0)
	if fired != 1 {
		t.Fatalf("first timer tick fired = %d, want 1", fired)
	}
	if s.idleTimerFn == nil {
		t.Fatal("re-armed idleTimerFn was unexpectedly cleared")
	}

	s.message(0, wmTimer, timerIdleResidency, 0)
	if fired != 11 {
		t.Fatalf("second re-armed timer tick fired = %d, want 11", fired)
	}

	// CancelIdleTimer prevents subsequent tick from running callback.
	host.ScheduleIdleTimer(25*time.Millisecond, func() { fired += 100 })
	host.CancelIdleTimer()
	s.message(0, wmTimer, timerIdleResidency, 0)
	if fired != 11 {
		t.Fatalf("canceled timer still ran callback: fired=%d", fired)
	}

	// Closed window ignores ScheduleIdleTimer.
	w.closed = true
	host.ScheduleIdleTimer(25*time.Millisecond, func() { fired += 1000 })
	if s.idleTimerFn != nil {
		t.Fatal("closed window unexpectedly armed idleTimerFn")
	}
}
