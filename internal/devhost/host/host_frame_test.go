package host

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

type spyBufferAgeRenderer struct {
	bufAge         uint32
	lastDirtyRects []geom.RectF
	renders        int
}

func (s *spyBufferAgeRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: gpu.BackendSoftware, PartialDamage: true, MaxTextureSize: 4096, MaxInFlight: 2}
}
func (s *spyBufferAgeRenderer) Resize(w, h int, scale float32) error { return nil }
func (s *spyBufferAgeRenderer) BufferAge() uint32                    { return s.bufAge }
func (s *spyBufferAgeRenderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	s.renders++
	s.lastDirtyRects = append(s.lastDirtyRects[:0], sc.DirtyRects...)
	return gpu.FrameStats{}, nil
}
func (s *spyBufferAgeRenderer) Present() error                     { return nil }
func (s *spyBufferAgeRenderer) SetResidency(driver.ResidencyTier) {}
func (s *spyBufferAgeRenderer) Destroy()                           {}

func TestHostBufferAgeGuardClearsUnderResolvedDirtyRects(t *testing.T) {
	spy := &spyBufferAgeRenderer{bufAge: 3}
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.renderer = spy
	h.lastW, h.lastH, h.lastScale = 128, 128, 1

	origDirty := []geom.RectF{{X: 10, Y: 10, W: 24, H: 24}}
	sc := &scene.GPUScene{
		LayoutWidth:  128,
		LayoutHeight: 128,
		Scale:        1,
		DirtyRects:   origDirty,
	}

	// Process B resolved DirtyRects against BufferAge=1, but live swapchain drawable has age=3.
	h.curPkt.Telemetry.BufferAge = 1
	if _, _, _, bufAge, _, err := h.renderSceneOnMain(sc, uint8(scene.CullCPU)); err != nil || bufAge != 3 {
		t.Fatalf("renderSceneOnMain mismatch: err=%v bufAge=%d", err, bufAge)
	}
	if len(spy.lastDirtyRects) != 0 {
		t.Fatalf("expected BufferAge guard to clear DirtyRects when clientAge(1) < bufAge(3), got %+v", spy.lastDirtyRects)
	}
	if len(sc.DirtyRects) != 1 || sc.DirtyRects[0] != origDirty[0] {
		t.Fatalf("expected original sc.DirtyRects to remain unmutated, got %+v", sc.DirtyRects)
	}

	// When Process B resolved DirtyRects against age >= actual bufAge, partial DirtyRects are preserved.
	spy.bufAge = 2
	h.curPkt.Telemetry.BufferAge = 2
	if _, _, _, bufAge, _, err := h.renderSceneOnMain(sc, uint8(scene.CullCPU)); err != nil || bufAge != 2 {
		t.Fatalf("renderSceneOnMain preserved mismatch: err=%v bufAge=%d", err, bufAge)
	}
	if len(spy.lastDirtyRects) != 1 || spy.lastDirtyRects[0] != origDirty[0] {
		t.Fatalf("expected DirtyRects preserved when clientAge(2) >= bufAge(2), got %+v", spy.lastDirtyRects)
	}
}

type failingDeviceLostRenderer struct {
	resizeErr  error
	renderErr  error
	presentErr error
	destroyed  bool
}

func (f *failingDeviceLostRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: gpu.BackendD3D12, MaxTextureSize: 4096, MaxInFlight: 3}
}
func (f *failingDeviceLostRenderer) Resize(int, int, float32) error { return f.resizeErr }
func (f *failingDeviceLostRenderer) BufferAge() uint32              { return 1 }
func (f *failingDeviceLostRenderer) Render(*scene.GPUScene, *gpu.RDGPlan, gpu.Resources) (gpu.FrameStats, error) {
	return gpu.FrameStats{}, f.renderErr
}
func (f *failingDeviceLostRenderer) Present() error                  { return f.presentErr }
func (f *failingDeviceLostRenderer) SetResidency(gpu.ResidencyTier) {}
func (f *failingDeviceLostRenderer) Destroy()                        { f.destroyed = true }

func TestHostDeviceLostRecoveryAcrossResizeRenderPresent(t *testing.T) {
	cases := []struct {
		name      string
		fail      func() *failingDeviceLostRenderer
		lastW     int
		lastH     int
		lastScale float32
	}{
		{
			name:      "resize",
			fail:      func() *failingDeviceLostRenderer { return &failingDeviceLostRenderer{resizeErr: gpu.ErrDeviceLost} },
			lastW:     64,
			lastH:     64,
			lastScale: 1,
		},
		{
			name:      "render",
			fail:      func() *failingDeviceLostRenderer { return &failingDeviceLostRenderer{renderErr: gpu.ErrDeviceLost} },
			lastW:     128,
			lastH:     128,
			lastScale: 1,
		},
		{
			name:      "present",
			fail:      func() *failingDeviceLostRenderer { return &failingDeviceLostRenderer{presentErr: gpu.ErrDeviceLost} },
			lastW:     128,
			lastH:     128,
			lastScale: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := New(Config{GPUPref: "software"})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer h.Quit()

			dead := tc.fail()
			h.renderer = dead
			h.lastW, h.lastH, h.lastScale = tc.lastW, tc.lastH, tc.lastScale

			sc := &scene.GPUScene{
				LayoutWidth:  128,
				LayoutHeight: 128,
				Scale:        1,
				ClearColor:   [4]float32{0.1, 0.2, 0.3, 1},
			}
			raw := proto.AppendETCHFRM2(nil, &proto.FramePacket{Scene: *sc})
			ack, ok := h.processStagedFrameOnMain(nil, proto.FrameReady{WinID: 1, FrameSeq: 1}, raw, 0)
			if ok || !ack.Contended || ack.BufferAge != 0 {
				t.Fatalf("expected contended ack with BufferAge=0 on %s device lost, got ok=%v ack=%+v", tc.name, ok, ack)
			}
			if !dead.destroyed {
				t.Fatalf("expected lost renderer to be destroyed on %s device lost", tc.name)
			}
			if h.renderer == nil || h.renderer == dead {
				t.Fatalf("expected fresh replacement renderer after %s device lost", tc.name)
			}

			// Subsequent resubmitted frame must succeed on the recreated renderer.
			ack2, ok2 := h.processStagedFrameOnMain(nil, proto.FrameReady{WinID: 1, FrameSeq: 2}, raw, 0)
			if !ok2 || ack2.Contended {
				t.Fatalf("expected resubmitted frame to succeed after %s recovery, got ok=%v ack=%+v", tc.name, ok2, ack2)
			}
		})
	}
}

func TestHostRenderSceneOnMainReturnsDeviceLostError(t *testing.T) {
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	dead := &failingDeviceLostRenderer{presentErr: gpu.ErrDeviceLost}
	h.renderer = dead
	h.lastW, h.lastH, h.lastScale = 64, 64, 1
	sc := &scene.GPUScene{LayoutWidth: 64, LayoutHeight: 64, Scale: 1}
	_, _, _, _, nextAge, rerr := h.renderSceneOnMain(sc, uint8(scene.CullCPU))
	if !errors.Is(rerr, gpu.ErrDeviceLost) || nextAge != 0 || !dead.destroyed || h.renderer == dead {
		t.Fatalf("unexpected device-lost recovery result: err=%v nextAge=%d destroyed=%v same=%v", rerr, nextAge, dead.destroyed, h.renderer == dead)
	}
}

type spyFrameWaiterRenderer struct {
	mu         sync.Mutex
	ready      bool
	presentErr error
	wake       func()
	readyCalls int
}

func (s *spyFrameWaiterRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: gpu.BackendD3D12, MaxTextureSize: 4096, MaxInFlight: 3}
}
func (s *spyFrameWaiterRenderer) Resize(int, int, float32) error { return nil }
func (s *spyFrameWaiterRenderer) BufferAge() uint32              { return 1 }
func (s *spyFrameWaiterRenderer) Render(*scene.GPUScene, *gpu.RDGPlan, gpu.Resources) (gpu.FrameStats, error) {
	return gpu.FrameStats{}, nil
}
func (s *spyFrameWaiterRenderer) Present() error                  { return s.presentErr }
func (s *spyFrameWaiterRenderer) SetResidency(gpu.ResidencyTier) {}
func (s *spyFrameWaiterRenderer) Destroy()                        {}
func (s *spyFrameWaiterRenderer) Ready(wake func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readyCalls++
	if s.ready {
		return true
	}
	s.wake = wake
	return false
}

func TestHostForwardSurfaceFrameRespectsFrameWaiterReadyAndBackpressure(t *testing.T) {
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c2.Read(buf); err != nil {
				return
			}
		}
	}()
	cc := &clientConn{conn: c1, fw: proto.NewFrameWriter(c1)}
	h.clientMu.Lock()
	h.client = cc
	h.clientMu.Unlock()

	waiter := &spyFrameWaiterRenderer{ready: false}
	h.renderer = waiter

	// Paced frame while FrameWaiter is not ready must defer and capture wake callback.
	out := h.forwardSurfaceEventMode(1, driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         true,
		RefreshPeriod: 16 * time.Millisecond,
	}, false)
	if out != driver.OutcomeDeferred {
		t.Fatalf("expected OutcomeDeferred when FrameWaiter not ready, got %v", out)
	}
	if h.drawableDeferrals.Load() != 1 {
		t.Fatalf("expected drawableDeferrals=1, got %d", h.drawableDeferrals.Load())
	}
	waiter.mu.Lock()
	hasWake := waiter.wake != nil
	waiter.ready = true
	waiter.mu.Unlock()
	if !hasWake {
		t.Fatal("expected Ready() to receive wakeDrawableForPrimary callback")
	}

	// Once ready, paced frame forwards cleanly and sets the IPC in-flight guard.
	out = h.forwardSurfaceEventMode(1, driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         true,
		RefreshPeriod: 16 * time.Millisecond,
	}, false)
	if out != driver.OutcomeHandled {
		t.Fatalf("expected OutcomeHandled when FrameWaiter ready, got %v", out)
	}
	// Duplicate paced frame during IPC flight must defer without flooding Process B.
	out = h.forwardSurfaceEventMode(1, driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         true,
		RefreshPeriod: 16 * time.Millisecond,
	}, false)
	if out != driver.OutcomeDeferred || !h.deferredFrameRetry.Load() {
		t.Fatalf("expected duplicate paced frame during IPC flight to defer with retry, got out=%v retry=%v", out, h.deferredFrameRetry.Load())
	}

	// Clearing forwarded timestamp and setting pendingFrames=1 must still defer.
	h.primaryFrameForwardedNS.Store(0)
	h.deferredFrameRetry.Store(false)
	h.pendingFrames.Store(1)
	out = h.forwardSurfaceEventMode(1, driver.SurfaceEvent{Kind: driver.SurfaceFrame, Paced: false}, false)
	if out != driver.OutcomeDeferred || !h.deferredFrameRetry.Load() {
		t.Fatalf("expected OutcomeDeferred with retry when pendingFrames=1, got out=%v retry=%v", out, h.deferredFrameRetry.Load())
	}
	h.pendingFrames.Store(0)
}

func TestHostPresentFrameSkippedArmsWaiterWithoutRenderError(t *testing.T) {
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	waiter := &spyFrameWaiterRenderer{ready: false, presentErr: gpu.ErrFrameSkipped}
	h.renderer = waiter
	h.lastW, h.lastH, h.lastScale = 128, 128, 1

	sc := &scene.GPUScene{LayoutWidth: 128, LayoutHeight: 128, Scale: 1}
	raw := proto.AppendETCHFRM2(nil, &proto.FramePacket{Scene: *sc})
	ack, ok := h.processStagedFrameOnMain(nil, proto.FrameReady{WinID: 1, FrameSeq: 7}, raw, 1234)
	if ok || !ack.Contended {
		t.Fatalf("expected Contended ack on ErrFrameSkipped, got ok=%v ack=%+v", ok, ack)
	}
	if h.renderErrors.Load() != 0 {
		t.Fatalf("expected renderErrors=0 on ErrFrameSkipped, got %d", h.renderErrors.Load())
	}
	if h.drawableDeferrals.Load() != 1 {
		t.Fatalf("expected drawableDeferrals=1 on ErrFrameSkipped, got %d", h.drawableDeferrals.Load())
	}
	waiter.mu.Lock()
	armed := waiter.wake != nil && waiter.readyCalls == 1
	waiter.mu.Unlock()
	if !armed {
		t.Fatal("expected ErrFrameSkipped on Present() to arm FrameWaiter.Ready(wake)")
	}
}

func TestStaleServeClientDeferDoesNotWipeActiveClient2(t *testing.T) {
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	c1a, c1b := net.Pipe()
	defer c1a.Close()
	defer c1b.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c1b.Read(buf); err != nil {
				return
			}
		}
	}()

	c2a, c2b := net.Pipe()
	defer c2a.Close()
	defer c2b.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c2b.Read(buf); err != nil {
				return
			}
		}
	}()

	cc1 := &clientConn{gen: 1, conn: c1a, fw: proto.NewFrameWriter(c1a), done: make(chan struct{})}
	cc2 := &clientConn{gen: 2, conn: c2a, fw: proto.NewFrameWriter(c2a), done: make(chan struct{})}

	// Client 1 connects and renders Frame #1 with image ID 10.
	h.clientMu.Lock()
	h.client = cc1
	h.clientMu.Unlock()

	pkt1 := sampleScenePacket(1)
	pkt1.Resources.Images = []proto.ImageDelta{{
		ID: 10, Format: gpu.FormatRGBA8Premul, Width: 1, Height: 1, Stride: 4, Gen: 1, Pix: []byte{255, 0, 0, 255},
	}}
	raw1 := proto.EncodeETCHFRM2(&pkt1)
	if ok, _ := runOnMainResult(h, func() bool {
		_, ok := h.processStagedFrameOnMain(cc1, proto.FrameReady{WinID: 1, FrameSeq: 1, Flags: uint32(proto.FrameFlagFullReset)}, raw1, 0)
		return ok
	}); !ok {
		t.Fatal("client 1 frame 1 failed")
	}

	// Client 2 replaces Client 1 before Client 1's serveClient defer runs.
	h.clientMu.Lock()
	h.client = cc2
	h.clientMu.Unlock()

	// Client 2 delivers Frame #1 with image ID 20 -> must reset Client 1's state ONCE.
	pkt2a := sampleScenePacket(1)
	pkt2a.Resources.Images = []proto.ImageDelta{{
		ID: 20, Format: gpu.FormatRGBA8Premul, Width: 1, Height: 1, Stride: 4, Gen: 1, Pix: []byte{0, 255, 0, 255},
	}}
	raw2a := proto.EncodeETCHFRM2(&pkt2a)
	var genAfterC2F1 uint64
	if ok, _ := runOnMainResult(h, func() bool {
		_, ok := h.processStagedFrameOnMain(cc2, proto.FrameReady{WinID: 1, FrameSeq: 1, Flags: uint32(proto.FrameFlagFullReset)}, raw2a, 0)
		genAfterC2F1 = h.genOffset
		return ok
	}); !ok {
		t.Fatal("client 2 frame 1 failed")
	}
	if genAfterC2F1 == 0 {
		t.Fatal("expected client swap to bump genOffset on client 2 frame 1")
	}
	if _, hasOld := h.res.Images.Get(10, 0); hasOld {
		t.Fatal("client 1 image 10 survived swap onto client 2")
	}
	if _, hasNew := h.res.Images.Get(20, 0); !hasNew {
		t.Fatal("client 2 image 20 missing after client 2 frame 1")
	}

	// Simulate stale serveClient(cc1) exiting AFTER client 2 Frame #1.
	cc1.close()
	h.wg.Add(1)
	go h.serveClient(cc1) // returns immediately on closed conn, running defer
	time.Sleep(30 * time.Millisecond)

	// Client 2 delivers incremental Frame #2 (no resources) -> MUST NOT reset/wipe image 20!
	pkt2b := sampleScenePacket(2)
	raw2b := proto.EncodeETCHFRM2(&pkt2b)
	var genAfterC2F2 uint64
	if ok, _ := runOnMainResult(h, func() bool {
		_, ok := h.processStagedFrameOnMain(cc2, proto.FrameReady{WinID: 1, FrameSeq: 2}, raw2b, 0)
		genAfterC2F2 = h.genOffset
		return ok
	}); !ok {
		t.Fatal("client 2 frame 2 failed")
	}
	if genAfterC2F2 != genAfterC2F1 {
		t.Fatalf("stale serveClient(cc1) defer wiped client 2 mid-session: genOffset %d -> %d", genAfterC2F1, genAfterC2F2)
	}
	if _, hasNew := h.res.Images.Get(20, 0); !hasNew {
		t.Fatal("stale serveClient(cc1) defer wiped client 2 image 20 on incremental frame 2")
	}
}

func TestStaleClientOpsGatedAndCreateWindowNeverBlocks(t *testing.T) {
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer h.Quit()

	c1a, c1b := net.Pipe()
	defer c1a.Close()
	defer c1b.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c1b.Read(buf); err != nil {
				return
			}
		}
	}()

	c2a, c2b := net.Pipe()
	defer c2a.Close()
	defer c2b.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c2b.Read(buf); err != nil {
				return
			}
		}
	}()

	cc1 := &clientConn{gen: 1, conn: c1a, fw: proto.NewFrameWriter(c1a), done: make(chan struct{})}
	cc2 := &clientConn{gen: 2, conn: c2a, fw: proto.NewFrameWriter(c2a), done: make(chan struct{})}

	// Install cc2 as the active client and simulate an active primary window + forwarded timestamp.
	h.clientMu.Lock()
	h.client = cc2
	h.clientMu.Unlock()

	spy := &dragSpyWindow{surf: &dragSpySurface{w: 640, h: 480, sc: 1}}
	h.runOnMainSafe(func() {
		h.setPrimaryWindowOnMain(spy)
		h.winCreated = true
	})

	// 1. Stale handleCreateWindow must return promptly without blocking (even when cc1.done is NOT closed)
	// and must not claim windows or mutate h.winMetrics.
	doneCreate := make(chan struct{})
	go func() {
		h.handleCreateWindow(cc1, proto.CreateWindow{Width: 300, Height: 200})
		close(doneCreate)
	}()
	select {
	case <-doneCreate:
	case <-time.After(2 * time.Second):
		t.Fatal("stale handleCreateWindow blocked forever")
	}
	if cc1.ownsWin(1) || cc1.ownsWin(2) {
		t.Fatal("stale client unexpectedly claimed a window")
	}

	// 2. Also test TOCTOU race: cc1 is active when handleCreateWindow enters, then becomes stale
	// BEFORE the postMain closure runs (main thread blocked temporarily). Must still signal ch and unblock!
	blockMain := make(chan struct{})
	inMain := make(chan struct{})
	h.postMain(func() {
		close(inMain)
		<-blockMain
	})
	<-inMain

	h.clientMu.Lock()
	h.client = cc1
	h.clientMu.Unlock()

	toctouDone := make(chan struct{})
	go func() {
		h.handleCreateWindow(cc1, proto.CreateWindow{Width: 320, Height: 240, Panel: true})
		close(toctouDone)
	}()
	// Wait briefly so handleCreateWindow posts its closure onto postQ, then swap active client to cc2
	// WITHOUT closing cc1.done, and release the main thread!
	time.Sleep(30 * time.Millisecond)
	h.clientMu.Lock()
	h.client = cc2
	h.clientMu.Unlock()
	close(blockMain)

	select {
	case <-toctouDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleCreateWindow deadlocked when client became stale before postMain ran (missing ch write)")
	}
	if cc1.ownsWin(2) {
		t.Fatal("stale TOCTOU handleCreateWindow leaked a child window")
	}

	// 3. Stale WinOpClose / WinOpStartDrag must NOT close or mutate active client's primary window.
	h.handleWindowOp(cc1, proto.WindowOp{WinID: 1, Kind: proto.WinOpStartDrag})
	h.handleWindowOp(cc1, proto.WindowOp{WinID: 1, Kind: proto.WinOpClose})
	h.handleSurfaceOp(cc1, proto.SurfaceOp{WinID: 1, Kind: proto.SurfOpRequestFrame, Urgency: driver.FrameImmediate})
	h.runOnMainSafe(func() {})
	if spy.startDrags.Load() != 0 {
		t.Fatalf("stale WinOpStartDrag reached active window: %d", spy.startDrags.Load())
	}
	stillAlive, _ := runOnMainResult(h, func() bool {
		return h.wins[1] == spy
	})
	if !stillAlive {
		t.Fatal("stale WinOpClose tore down active client's primary window")
	}

	// 4. Stale handleFrameAsync must NOT clear primaryFrameForwardedNS or bump pendingFrames.
	h.primaryFrameForwardedNS.Store(999999)
	pkt := sampleScenePacket(9)
	raw := proto.EncodeETCHFRM2(&pkt)
	h.handleFrameAsync(cc1, proto.FrameReady{WinID: 1, Slot: -1, ByteLen: uint32(len(raw)), FrameSeq: 9}, raw)
	h.runOnMainSafe(func() {})
	if got := h.primaryFrameForwardedNS.Load(); got != 999999 {
		t.Fatalf("stale handleFrameAsync cleared primaryFrameForwardedNS: got %d, want 999999", got)
	}
	if got := h.pendingFrames.Load(); got != 0 {
		t.Fatalf("stale handleFrameAsync left pendingFrames=%d, want 0", got)
	}
}

type spyPostPresentAgeRenderer struct {
	bufAge           uint32
	postPresentAge   uint32
	bufAgeCalls      int
	postPresentCalls int
	lastDirtyRects   []geom.RectF
}

func (s *spyPostPresentAgeRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: gpu.BackendMetal, PartialDamage: true, MaxTextureSize: 4096, MaxInFlight: 3}
}
func (s *spyPostPresentAgeRenderer) Resize(w, h int, scale float32) error { return nil }
func (s *spyPostPresentAgeRenderer) BufferAge() uint32 {
	s.bufAgeCalls++
	return s.bufAge
}
func (s *spyPostPresentAgeRenderer) PostPresentBufferAge() uint32 {
	s.postPresentCalls++
	return s.postPresentAge
}
func (s *spyPostPresentAgeRenderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	s.lastDirtyRects = append(s.lastDirtyRects[:0], sc.DirtyRects...)
	return gpu.FrameStats{}, nil
}
func (s *spyPostPresentAgeRenderer) Present() error                     { return nil }
func (s *spyPostPresentAgeRenderer) SetResidency(driver.ResidencyTier) {}
func (s *spyPostPresentAgeRenderer) Destroy()                           {}

func TestHostUsesPostPresentAgeReporterAndPreservesClientBufAge(t *testing.T) {
	spy := &spyPostPresentAgeRenderer{bufAge: 2, postPresentAge: 3}
	h, err := New(Config{GPUPref: "software"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.renderer = spy
	h.lastW, h.lastH, h.lastScale = 128, 128, 1

	pkt := sampleScenePacket(1)
	pkt.Scene.DirtyRects = []geom.RectF{{X: 8, Y: 8, W: 24, H: 24}}
	pkt.Telemetry.BufferAge = 3
	raw := proto.EncodeETCHFRM2(&pkt)

	ack, ok := h.processStagedFrameOnMain(nil, proto.FrameReady{WinID: 1, Slot: -1, ByteLen: uint32(len(raw)), FrameSeq: 1}, raw, 0)
	if !ok {
		t.Fatal("processStagedFrameOnMain failed")
	}
	if ack.BufferAge != 3 {
		t.Fatalf("ack.BufferAge = %d, want 3 from PostPresentBufferAge", ack.BufferAge)
	}
	if spy.bufAgeCalls != 1 || spy.postPresentCalls != 1 {
		t.Fatalf("BufferAge calls = %d, PostPresentBufferAge calls = %d, want (1, 1)", spy.bufAgeCalls, spy.postPresentCalls)
	}
	if len(spy.lastDirtyRects) != 1 {
		t.Fatalf("expected partial DirtyRects preserved on first render, got %+v", spy.lastDirtyRects)
	}

	// Telemetry.BufferAge was updated to actual pre-render bufAge (2), while Process B
	// originally resolved DirtyRects against age 3. A subsequent overlay-only composite
	// on a drawable with age 3 must still preserve partial DirtyRects.
	spy.bufAge = 3
	if _, _, _, _, nextAge, rerr := h.renderSceneOnMain(&h.curPkt.Scene, h.curPkt.Telemetry.CullMode); rerr != nil || nextAge != 3 {
		t.Fatalf("overlay-only renderSceneOnMain: err=%v nextAge=%d", rerr, nextAge)
	}
	if len(spy.lastDirtyRects) != 1 {
		t.Fatalf("expected partial DirtyRects preserved across overlay composite (clientBufAge=3 >= bufAge=3), got %+v", spy.lastDirtyRects)
	}
}
