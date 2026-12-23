package host

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type stubRetrySurface struct {
	driver.Surface
	frameNowCount atomic.Int32
	frameNowCh    chan struct{}
}

func (s *stubRetrySurface) FrameNow() {
	s.frameNowCount.Add(1)
	select {
	case s.frameNowCh <- struct{}{}:
	default:
	}
}

type stubRetryWindow struct {
	driver.Window
	surf driver.Surface
}

func (w *stubRetryWindow) Surface() driver.Surface { return w.surf }
func (w *stubRetryWindow) Close()                  {}

func TestHostDevhost07PrimaryFrameGuardRetryTimerAndCancel(t *testing.T) {
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		h.Quit()
		h.stopHeadlessMainLoop()
		h.teardownOnce.Do(h.teardownOnMain)
	}()

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	// Drain peer side so sendMsg never blocks.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, rerr := c2.Read(buf); rerr != nil {
				return
			}
		}
	}()

	cc := &clientConn{gen: 1, conn: c1, fw: proto.NewFrameWriter(c1), done: make(chan struct{})}
	h.clientMu.Lock()
	h.client = cc
	h.clientMu.Unlock()

	surf := &stubRetrySurface{frameNowCh: make(chan struct{}, 4)}
	h.runOnMainSafe(func() {
		h.wins[1] = &stubRetryWindow{surf: surf}
	})

	// 1. Guard is RefreshPeriod/2 clamped to [2ms, 6ms].
	// For RefreshPeriod=16ms, guard=6ms; elapsed=8ms must NOT defer!
	h.primaryFrameForwardedNS.Store(int64(driver.MonotonicNow() - 8*time.Millisecond))
	h.deferredFrameRetry.Store(true)
	out := h.forwardSurfaceEventMode(1, driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         true,
		RefreshPeriod: 16 * time.Millisecond,
	}, false)
	if out != driver.OutcomeHandled {
		t.Fatalf("expected elapsed=8ms (>6ms guard) to forward, got %v", out)
	}
	if h.deferredFrameRetry.Load() {
		t.Fatal("expected successful primary SurfaceFrame forward to clear deferredFrameRetry")
	}

	// 2. Immediate next paced tick (within 6ms guard) with pendingFrames==0 returns OutcomeDeferred
	// and arms the one-shot timer calling surf.FrameNow().
	out = h.forwardSurfaceEventMode(1, driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         true,
		RefreshPeriod: 16 * time.Millisecond,
	}, false)
	if out != driver.OutcomeDeferred {
		t.Fatalf("expected immediate paced tick within guard to return OutcomeDeferred, got %v", out)
	}
	select {
	case <-surf.frameNowCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected deferred retry timer to invoke surf.FrameNow() when pendingFrames==0")
	}
	if h.deferredFrameRetry.Load() {
		t.Fatal("expected retry timer firing to clear deferredFrameRetry")
	}

	// 3. Canceling via handleFrameAsync / cancelDeferredRetryTimer suppresses FrameNow().
	prevCount := surf.frameNowCount.Load()
	h.primaryFrameForwardedNS.Store(int64(driver.MonotonicNow()))
	out = h.forwardSurfaceEventMode(1, driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         true,
		RefreshPeriod: 16 * time.Millisecond,
	}, false)
	if out != driver.OutcomeDeferred {
		t.Fatalf("expected second deferred tick, got %v", out)
	}
	h.cancelDeferredRetryTimer()
	h.deferredFrameRetry.Store(false)
	time.Sleep(30 * time.Millisecond)
	if got := surf.frameNowCount.Load(); got != prevCount {
		t.Fatalf("canceled retry timer still invoked FrameNow(): got=%d want=%d", got, prevCount)
	}
}

type spyOverlayHistoryRenderer struct {
	bufAge         uint32
	presentErr     error
	renderErr      error
	lastDirtyRects []geom.RectF
	lastFullPool   bool
	lastCullMode   scene.CullMode
	renders        int
}

func (s *spyOverlayHistoryRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: gpu.BackendMetal, PartialDamage: true, MaxTextureSize: 4096, MaxInFlight: 3}
}
func (s *spyOverlayHistoryRenderer) Resize(int, int, float32) error { return nil }
func (s *spyOverlayHistoryRenderer) BufferAge() uint32              { return s.bufAge }
func (s *spyOverlayHistoryRenderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, _ gpu.Resources) (gpu.FrameStats, error) {
	s.renders++
	s.lastFullPool = sc.FullPoolDirty
	if plan != nil {
		s.lastCullMode = plan.CullMode
	}
	if sc.DirtyRects == nil {
		s.lastDirtyRects = nil
	} else {
		s.lastDirtyRects = append([]geom.RectF(nil), sc.DirtyRects...)
	}
	return gpu.FrameStats{}, s.renderErr
}
func (s *spyOverlayHistoryRenderer) Present() error                  { return s.presentErr }
func (s *spyOverlayHistoryRenderer) SetResidency(driver.ResidencyTier) {}
func (s *spyOverlayHistoryRenderer) Destroy()                        {}

func TestHostDevhost08OverlayHideDrainsRingAfterPresentAndFullDamage(t *testing.T) {
	spy := &spyOverlayHistoryRenderer{bufAge: 3}
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		h.Quit()
		h.stopHeadlessMainLoop()
		h.teardownOnce.Do(h.teardownOnMain)
	}()

	h.renderer = spy
	h.lastW, h.lastH, h.lastScale = 200, 150, 1
	h.curPkt.Telemetry.BufferAge = 3

	// Seed 3-slot overlay history as if overlay was active on the previous 3 presented frames.
	ovRect := geom.RectF{X: 120, Y: 10, W: 60, H: 24}
	h.ovBoundsRing[0] = []geom.RectF{ovRect}
	h.ovBoundsRing[1] = []geom.RectF{ovRect}
	h.ovBoundsRing[2] = []geom.RectF{ovRect}
	h.ovBoundsCursor = 0

	appDirty := geom.RectF{X: 4, Y: 4, W: 16, H: 16}
	sc := &scene.GPUScene{
		LayoutWidth:  200,
		LayoutHeight: 150,
		Scale:        1,
		DirtyRects:   []geom.RectF{appDirty},
	}

	// 1. Skipped Present must NOT mutate or advance ovBoundsRing!
	spy.presentErr = gpu.ErrFrameSkipped
	_, _, _, _, _, rerr := h.renderSceneOnMain(sc, uint8(scene.CullCPU))
	if rerr != gpu.ErrFrameSkipped {
		t.Fatalf("expected ErrFrameSkipped, got %v", rerr)
	}
	if h.ovBoundsCursor != 0 || len(h.ovBoundsRing[0]) != 1 || len(h.ovBoundsRing[1]) != 1 || len(h.ovBoundsRing[2]) != 1 {
		t.Fatalf("ErrFrameSkipped mutated ovBoundsRing/cursor: cursor=%d lens=[%d,%d,%d]",
			h.ovBoundsCursor, len(h.ovBoundsRing[0]), len(h.ovBoundsRing[1]), len(h.ovBoundsRing[2]))
	}
	spy.presentErr = nil

	// 2. Frames 1, 2, 3 after overlay hide must each repair their backbuffer and drain 1 slot per Present.
	for frame := 1; frame <= 3; frame++ {
		if !h.hasOverlayHistory() {
			t.Fatalf("frame %d: expected overlay history still active before drain completes", frame)
		}
		if _, _, _, _, _, rerr = h.renderSceneOnMain(sc, uint8(scene.CullCPU)); rerr != nil {
			t.Fatalf("frame %d renderSceneOnMain: %v", frame, rerr)
		}
		hasOv := false
		for _, r := range spy.lastDirtyRects {
			if r == ovRect {
				hasOv = true
				break
			}
		}
		if !hasOv {
			t.Fatalf("frame %d: expected overlay bounds unioned into DirtyRects, got %+v", frame, spy.lastDirtyRects)
		}
	}
	if h.hasOverlayHistory() {
		t.Fatal("expected overlay history fully drained after 3 successful presents")
	}

	// 3. Full-damage frame when overlay is hidden also advances one empty slot.
	h.ovBoundsRing[0] = []geom.RectF{ovRect}
	h.ovBoundsRing[1] = nil
	h.ovBoundsRing[2] = nil
	h.ovBoundsCursor = 0
	fullSc := &scene.GPUScene{LayoutWidth: 200, LayoutHeight: 150, Scale: 1}
	if _, _, _, _, _, rerr = h.renderSceneOnMain(fullSc, uint8(scene.CullCPU)); rerr != nil {
		t.Fatalf("full-damage renderSceneOnMain: %v", rerr)
	}
	if h.hasOverlayHistory() || h.ovBoundsCursor != 1 {
		t.Fatalf("expected full-damage present to drain slot 0 and advance cursor to 1: hasHist=%v cursor=%d",
			h.hasOverlayHistory(), h.ovBoundsCursor)
	}

	// 4. bufAge > len(ovBoundsRing) falls back to full damage rather than under-repairing.
	h.ovBoundsRing[0] = []geom.RectF{ovRect}
	h.ovBoundsCursor = 1
	spy.bufAge = 4
	h.curPkt.Telemetry.BufferAge = 4
	if _, _, _, _, _, rerr = h.renderSceneOnMain(sc, uint8(scene.CullCPU)); rerr != nil {
		t.Fatalf("bufAge=4 renderSceneOnMain: %v", rerr)
	}
	if spy.lastDirtyRects != nil {
		t.Fatalf("expected full damage fallback (nil DirtyRects) when bufAge(4) > ringLen(3), got %+v", spy.lastDirtyRects)
	}
}

func TestHostDevhost09ScrubFullPoolDirtyDeepCopyAndCullMode(t *testing.T) {
	// 1. deepCopyScene must copy all 8 previously-dropped metadata/range fields cleanly.
	src := scene.GPUScene{
		SnapGen:              7,
		StoreVersion:         12,
		CurveVersion:         3,
		CurveCompactEpoch:    4,
		MetricVersion:        5,
		BrushVersion:         6,
		PoolEpoch:            99,
		DirtyTracked:         scene.DirtyTrackTransforms | scene.DirtyTrackClips,
		DirtyTransformRanges: []scene.PoolRange{{Start: 1, Count: 2}},
		DirtyClipRanges:      []scene.PoolRange{{Start: 3, Count: 4}},
		LayoutWidth:          320,
		LayoutHeight:         240,
		Scale:                2,
	}
	var dst scene.GPUScene
	deepCopyScene(&dst, &src)
	if dst.PoolEpoch != 99 || dst.DirtyTracked != src.DirtyTracked ||
		dst.CurveVersion != 3 || dst.CurveCompactEpoch != 4 ||
		dst.MetricVersion != 5 || dst.BrushVersion != 6 ||
		len(dst.DirtyTransformRanges) != 1 || dst.DirtyTransformRanges[0] != src.DirtyTransformRanges[0] ||
		len(dst.DirtyClipRanges) != 1 || dst.DirtyClipRanges[0] != src.DirtyClipRanges[0] {
		t.Fatalf("deepCopyScene dropped fields: %+v", dst)
	}
	// Mutate source slices to verify deep copy isolation.
	src.DirtyTransformRanges[0].Start = 777
	src.DirtyClipRanges[0].Start = 888
	if dst.DirtyTransformRanges[0].Start != 1 || dst.DirtyClipRanges[0].Start != 3 {
		t.Fatal("deepCopyScene aliased DirtyTransformRanges/DirtyClipRanges slices")
	}

	// 2. sliceSceneForScrub sets FullPoolDirty=true and DirtyRects=nil.
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		h.Quit()
		h.stopHeadlessMainLoop()
		h.teardownOnce.Do(h.teardownOnMain)
	}()

	var sliced scene.GPUScene
	src.FullPoolDirty = false
	src.DirtyRects = []geom.RectF{{X: 1, Y: 2, W: 3, H: 4}}
	h.sliceSceneForScrub(&sliced, &src, -1, -1)
	if !sliced.FullPoolDirty || sliced.DirtyRects != nil {
		t.Fatalf("sliceSceneForScrub expected FullPoolDirty=true & DirtyRects=nil, got full=%v dirty=%+v",
			sliced.FullPoolDirty, sliced.DirtyRects)
	}

	// 3. processStagedFrameOnMain while scrubActive uses scrubPkt.Telemetry.CullMode (not curPkt's)
	// and FullPoolDirty=true.
	spy := &spyOverlayHistoryRenderer{bufAge: 1}
	h.renderer = spy
	h.lastW, h.lastH, h.lastScale = 200, 150, 1
	h.scrubActive = true
	h.scrubMaxItem = -1
	h.scrubMaxSpan = -1
	h.scrubPkt = proto.FramePacket{
		Scene: scene.GPUScene{
			LayoutWidth:  200,
			LayoutHeight: 150,
			Scale:        1,
		},
		Telemetry: proto.FrameTelemetry{CullMode: uint8(scene.CullGPU)},
	}

	livePkt := proto.FramePacket{
		Header: proto.FrameHeader2{FrameSeq: 1},
		Scene: scene.GPUScene{
			LayoutWidth:  200,
			LayoutHeight: 150,
			Scale:        1,
		},
		Telemetry: proto.FrameTelemetry{CullMode: uint8(scene.CullCPU)},
	}
	raw := proto.EncodeETCHFRM2(&livePkt)
	if _, ok := h.processStagedFrameOnMain(nil, proto.FrameReady{WinID: 1, FrameSeq: 1}, raw, 0); !ok {
		t.Fatal("processStagedFrameOnMain failed while scrubbing")
	}
	if !spy.lastFullPool {
		t.Fatal("expected FullPoolDirty=true when rendering scrubbed scene")
	}
	if spy.lastCullMode != scene.CullGPU {
		t.Fatalf("expected scrubbed CullMode=%v, got %v (used curPkt CullMode instead of scrubPkt)", scene.CullGPU, spy.lastCullMode)
	}
}

func TestMountManagerDevhost14ProbeDeltaMaskTrackingAndClosedPreservesOverlayTimer(t *testing.T) {
	prevGlobal := probe.GlobalMask()
	probe.SetGlobalMask(probe.MaskOff)
	defer probe.SetGlobalMask(prevGlobal)

	// Start upstream ctl server simulating Process B with user `--probe frame,jank`.
	upRec1 := probe.NewRecorderMask(probe.MaskFrame | probe.MaskJank)
	upSrv1, err := ctl.ListenWithOptions("127.0.0.1:0", upRec1, ctl.ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("upSrv1: %v", err)
	}
	defer upSrv1.Close()

	h, err := New(Config{GPUPref: "software", CtlAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	defer func() {
		h.Quit()
		h.stopHeadlessMainLoop()
		h.teardownOnce.Do(h.teardownOnMain)
	}()
	h.bridge.SetUpstream(upSrv1.Addr())
	m := h.mount

	drainWorker := func() {
		done := make(chan struct{})
		m.enqueueAsync(func() { close(done) }, nil)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out draining mountManager worker")
		}
	}
	drainWorker()

	// 1. Open DevTools: must add ONLY MaskInput (delta) and preserve user's MaskFrame|MaskJank.
	m.syncUpstreamProbeAsync(true)
	drainWorker()
	if got := upRec1.Mask(); got != (probe.MaskFrame | probe.MaskJank | probe.MaskInput) {
		t.Fatalf("after DevTools open mask = %v, want Frame|Jank|Input", got)
	}

	// 2. Pin `rebuilds` overlay: must add MaskAttribution.
	_ = m.st.SetOverlayMask("rebuilds")
	drainWorker()
	if got := upRec1.Mask(); got != (probe.MaskFrame | probe.MaskJank | probe.MaskInput | probe.MaskAttribution) {
		t.Fatalf("after rebuilds overlay mask = %v, want Frame|Jank|Input|Attr", got)
	}

	// 3. Simulate external DevTools window Closed() while `rebuilds` overlay is STILL active:
	//    - liveTimer MUST be preserved (overlay still needs refreshes)
	//    - DevTools' MaskInput delta MUST be cleared
	//    - Overlay's MaskAttribution and user's MaskFrame|MaskJank MUST remain active!
	m.liveMu.Lock()
	m.liveTimer = time.AfterFunc(time.Hour, func() {})
	m.liveMu.Unlock()
	m.mu.Lock()
	m.cfg.Open = true
	m.active = m.cfg
	m.mu.Unlock()
	gen := m.winGen.Add(1)
	wh := &devToolsWinHandler{m: m, gen: gen}
	wh.Closed()
	drainWorker()

	m.liveMu.Lock()
	timerKept := m.liveTimer != nil
	m.liveMu.Unlock()
	if !timerKept {
		t.Fatal("devToolsWinHandler.Closed() stopped liveTimer while debug overlay was active")
	}
	if got := upRec1.Mask(); got != (probe.MaskFrame | probe.MaskJank | probe.MaskAttribution) {
		t.Fatalf("after DevTools Closed() with rebuilds overlay mask = %v, want Frame|Jank|Attr", got)
	}

	// 4. Turn overlay off -> MaskAttribution cleared, user's MaskFrame|MaskJank untouched!
	_ = m.st.SetOverlayMask("off")
	drainWorker()
	if got := upRec1.Mask(); got != (probe.MaskFrame | probe.MaskJank) {
		t.Fatalf("after overlay off mask = %v, want user's Frame|Jank preserved", got)
	}

	// 5. Closing DevTools when NO overlay is active DOES stop liveTimer.
	m.liveMu.Lock()
	m.liveTimer = time.AfterFunc(time.Hour, func() {})
	m.liveMu.Unlock()
	wh2 := &devToolsWinHandler{m: m, gen: m.winGen.Add(1)}
	wh2.Closed()
	m.liveMu.Lock()
	timerStopped := m.liveTimer == nil
	m.liveMu.Unlock()
	if !timerStopped {
		t.Fatal("devToolsWinHandler.Closed() failed to stop liveTimer when no overlay active")
	}

	// 6. Upstream reload (new addr) resets delta tracking cleanly.
	upRec2 := probe.NewRecorderMask(probe.MaskOff)
	upSrv2, err := ctl.ListenWithOptions("127.0.0.1:0", upRec2, ctl.ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("upSrv2: %v", err)
	}
	defer upSrv2.Close()
	h.bridge.SetUpstream(upSrv2.Addr())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		m.syncUpstreamProbeAsync(true)
	}()
	wg.Wait()
	drainWorker()
	if got := upRec2.Mask(); got != (probe.MaskFrame | probe.MaskJank | probe.MaskInput) {
		t.Fatalf("after reload + open mask = %v, want Frame|Jank|Input", got)
	}
	m.syncUpstreamProbeAsync(false)
	drainWorker()
	if got := upRec2.Mask(); got != probe.MaskOff {
		t.Fatalf("after reload + close mask = %v, want MaskOff", got)
	}

	// 7. Disconnect while open -> close DevTools while disconnected -> reconnect to Process B #3:
	// stale workerDevToolsOpen must NOT re-enable probe bits when DevTools is closed!
	m.syncUpstreamProbeAsync(true)
	drainWorker()
	h.bridge.SetUpstream("") // Process B disconnected
	m.syncUpstreamProbeAsync(false)
	drainWorker()

	upRec3 := probe.NewRecorderMask(probe.MaskOff)
	upSrv3, err := ctl.ListenWithOptions("127.0.0.1:0", upRec3, ctl.ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("upSrv3: %v", err)
	}
	defer upSrv3.Close()
	h.bridge.SetUpstream(upSrv3.Addr())
	drainWorker()
	if got := upRec3.Mask(); got != probe.MaskOff {
		t.Fatalf("stale workerDevToolsOpen enabled mask %v on reconnected Process B while DevTools closed", got)
	}
}
