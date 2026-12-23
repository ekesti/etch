package host

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/client"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/mock"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/transfer"
)

type noopAppHandler struct{}

func (*noopAppHandler) Ready()                              {}
func (*noopAppHandler) Dispatch()                           {}
func (*noopAppHandler) Post(func()) bool                    { return true }
func (*noopAppHandler) QuitRequested() bool                 { return true }
func (*noopAppHandler) Terminating()                        {}
func (*noopAppHandler) Activated(bool)                      {}
func (*noopAppHandler) DidBecomeActive()                    {}
func (*noopAppHandler) DidResignActive()                    {}
func (*noopAppHandler) OpenURLs([]string)                   {}
func (*noopAppHandler) OpenFiles([]string)                  {}
func (*noopAppHandler) MenuItemClicked(int)                 {}
func (*noopAppHandler) ThemeChanged()                       {}
func (*noopAppHandler) DisplaysChanged()                    {}
func (*noopAppHandler) LocaleChanged()                      {}
func (*noopAppHandler) PowerEvent(string)                   {}
func (*noopAppHandler) NetworkChanged(driver.NetworkStatus) {}
func (*noopAppHandler) HotkeyPressed(int)                   {}
func (*noopAppHandler) HotkeyBound(int, string)             {}
func (*noopAppHandler) NotificationClicked(string)          {}
func (*noopAppHandler) MemoryWarning()                      {}

type noopWinHandler struct{}

func (*noopWinHandler) ShouldClose() bool   { return true }
func (*noopWinHandler) Closed()             {}
func (*noopWinHandler) Focused()            {}
func (*noopWinHandler) Blurred()            {}
func (*noopWinHandler) MenuItemClicked(int) {}
func (*noopWinHandler) Resized()            {}
func (*noopWinHandler) Moved()              {}
func (*noopWinHandler) Minimized()          {}
func (*noopWinHandler) Restored()           {}
func (*noopWinHandler) Maximized()          {}
func (*noopWinHandler) Unmaximized()        {}
func (*noopWinHandler) EnteredFullScreen()  {}
func (*noopWinHandler) LeftFullScreen()     {}
func (*noopWinHandler) TitleBarChanged()    {}
func (*noopWinHandler) SurfaceEvent(driver.SurfaceEvent) driver.EventOutcome {
	return driver.OutcomeHandled
}

func shortSocketAddr(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return "127.0.0.1:0"
	}
	dir, err := os.MkdirTemp("/tmp", "edh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "host.sock")
}

func TestLiveSHMFrameTransferDevToolsPickSnapScrubAndReload(t *testing.T) {
	t.Parallel()
	mockB := mock.New()
	shmDir := t.TempDir()

	liveHost, err := New(Config{
		Backend: mockB,
		Addr:    shortSocketAddr(t),
		CtlAddr: shortSocketAddr(t),
		SHMDir:  shmDir,
		GPUPref: "software",
		AppName: "HostE2E",
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	hostErr := make(chan error, 1)
	go func() { hostErr <- liveHost.Run() }()
	defer func() {
		liveHost.Quit()
		<-hostErr
	}()

	// --- Session 1 (Process B #1): connect, send StateVault key, render 2 SHM ETCHFRM2 frames ---
	cli1 := client.NewBackend(liveHost.Addr())
	if err := cli1.Init(&noopAppHandler{}, driver.AppOptions{Name: "Child1"}); err != nil {
		t.Fatalf("cli1.Init: %v", err)
	}
	win1, err := cli1.NewWindow(&driver.WindowOptions{Title: "Child1", Width: 320, Height: 200, Surface: true}, &noopWinHandler{})
	if err != nil {
		t.Fatalf("cli1.NewWindow: %v", err)
	}
	if !liveHost.ActiveClientConnected() || len(mockB.Windows()) != 1 {
		t.Fatalf("expected connected client and 1 persistent window: connected=%v wins=%d", liveHost.ActiveClientConnected(), len(mockB.Windows()))
	}
	if err := cli1.StatePut("session:scroll", []byte(`{"y":128}`)); err != nil {
		t.Fatalf("StatePut: %v", err)
	}

	rr := client.NewRenderer(win1.Surface().(driver.RenderHost))
	if rr == nil {
		t.Fatal("NewRenderer returned nil")
	}
	surf := rt.NewSurface(rr, 320, 200, 1)

	// Build a scene with a 3D perspective + pan TransformGPU at index 1 mapped to DevNode 777.
	m3d := scene.IdentityMat4()
	m3d[3] = 0.001 // perspective w row tilt
	m3d[12] = 60   // pan X
	m3d[13] = 30   // pan Y
	t1 := scene.TransformGPUFromMat4(m3d, 1, true)

	enc := rt.NewEncoder()
	commitFrame := func(gen uint64, col [4]float32) {
		txn := surf.BeginScene()
		txn.Gen, txn.LayoutWidth, txn.LayoutHeight, txn.Scale, txn.ClearColor, txn.FullReplace = gen, 320, 200, 1, [4]float32{0.05, 0.05, 0.05, 1}, true
		enc.BeginScene(txn, true)
		enc.PushClipRect([4]float32{0, 0, 320, 200}, [4]float32{}, 0)
		enc.PushLocalTransformMat4(m3d, true)
		item := enc.FillRect(geom.RectF{X: 10, Y: 10, W: 140, H: 100}, [4]float32{}, col, 0, scene.KindRect, 0)
		enc.TagDevItem(item.Slot, 777)
		enc.PopTransform()
		enc.PopClip()
		enc.CommitSegment(1, 0, 0, true, false, nil)
		enc.EndScene()
		surf.CommitScene(txn)
	}

	rr.SetDevItemToNode([]uint64{777})
	rr.SetTelemetry(proto.FrameTelemetry{
		GlyphRunCount:     2,
		ActiveChannels:    3,
		ActiveInteractiveLeases: 1,
		MemorylessDepth:   1,
		SnapshotBuildNS:   450_000,
		Channels: []proto.ChannelSample{
			{ID: 1, Kind: 1, Active: true, Value: 60},
		},
	})
	commitFrame(1, [4]float32{0.15, 0.78, 0.43, 1})
	if rendered, err := surf.StepFrame(16*time.Millisecond, 16*time.Millisecond); !rendered || err != nil {
		t.Fatalf("StepFrame #1 failed: rendered=%v err=%v", rendered, err)
	}

	// Render a 2nd frame to verify BufferAge > 0 & BufferAgeHits increment + multi-frame .etch-snap.
	commitFrame(2, [4]float32{0.15, 0.80, 0.43, 1})
	if rendered, err := surf.StepFrame(16*time.Millisecond, 32*time.Millisecond); !rendered || err != nil {
		t.Fatalf("StepFrame #2 failed: rendered=%v err=%v", rendered, err)
	}

	// Verify pixels rendered by host software renderer.
	pix, stride, w, ht, ok := liveHost.LastPixels()
	if !ok || w != 320 || ht != 200 || len(pix) < 200*stride {
		t.Fatalf("LastPixels invalid: ok=%v w=%d h=%d stride=%d", ok, w, ht, stride)
	}

	// Project local point (60, 50) inside rect [10..150, 10..110] through pan+3D Transform[1]
	// and verify PickAt resolves NodeID 777 & pixel color is green!
	lx, ly := float32(60), float32(50)
	hx := t1.H[0][0]*lx + t1.H[0][1]*ly + t1.H[0][3]
	hy := t1.H[1][0]*lx + t1.H[1][1]*ly + t1.H[1][3]
	hw := t1.H[2][0]*lx + t1.H[2][1]*ly + t1.H[2][3]
	wx, wy := hx/hw, hy/hw

	pxOff := int(wy)*stride + int(wx)*4
	if pxOff+4 >= len(pix) || pix[pxOff+1] < 150 {
		t.Fatalf("projected pixel (%v,%v) not rendered green: rgba=%v", wx, wy, pix[pxOff:pxOff+4])
	}

	hit, ok := liveHost.PickAt(wx, wy)
	if !ok || !hit.Hit || hit.NodeID != 777 || hit.Transform != 1 {
		t.Fatalf("PickAt(%v,%v) failed under TransformGPU pan+3D: ok=%v hit=%+v", wx, wy, ok, hit)
	}

	// Verify ChannelBank + RDG telemetry captured on Host & Probe Recorder.
	tel, ok := liveHost.LastTelemetry()
	if !ok || tel.ItemCount != 1 || tel.ParamCount != 1 || tel.TransformCount != 2 || tel.ClipCount != 1 ||
		tel.GlyphRunCount != 2 || tel.ActiveChannels != 3 || tel.ActiveInteractiveLeases != 1 || tel.BufferAgeHits == 0 ||
		tel.SnapshotBuildNS != 450_000 {
		t.Fatalf("unexpected LastTelemetry: ok=%v %+v", ok, tel)
	}
	recFrames := liveHost.Recorder().Recent(nil)
	if len(recFrames) < 2 || recFrames[len(recFrames)-1].ActiveChannels != 3 || recFrames[len(recFrames)-1].ItemCount != 1 {
		t.Fatalf("probe Recorder did not record telemetry: %+v", recFrames)
	}

	// Verify .etch-snap bundle export + scrubber inspection!
	if liveHost.RecordedFrames() != 2 {
		t.Fatalf("RecordedFrames = %d, want 2", liveHost.RecordedFrames())
	}
	snapPath := filepath.Join(t.TempDir(), "live.etch-snap")
	if err := liveHost.WriteSnapBundle(snapPath); err != nil {
		t.Fatalf("WriteSnapBundle: %v", err)
	}
	scrubber, err := proto.ReadSnapFile(snapPath)
	if err != nil {
		t.Fatalf("ReadSnapFile: %v", err)
	}
	var scrubbed proto.FramePacket
	if err := scrubber.Scrub(0, &scrubbed); err != nil {
		t.Fatalf("Scrub(0): %v", err)
	}
	if scrubbed.Header.SnapGen != 1 || len(scrubbed.Telemetry.Channels) != 1 || scrubbed.Telemetry.Channels[0].Value != 60 {
		t.Fatalf("scrubbed frame 0 mismatch: header=%+v tel=%+v", scrubbed.Header, scrubbed.Telemetry)
	}
	scrubHit := proto.PickSceneNode(&scrubbed.Scene, scrubbed.DevItemToNode, wx, wy)
	if !scrubHit.Hit || scrubHit.NodeID != 777 {
		t.Fatalf("scrubbed PickSceneNode failed: %+v", scrubHit)
	}

	// --- Session 2 (Reload): disconnect cli1, connect cli2 -> persistent window reused & StateVault intact ---
	cli1.Quit()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && liveHost.ActiveClientConnected() {
		time.Sleep(10 * time.Millisecond)
	}

	cli2 := client.NewBackend(liveHost.Addr())
	if err := cli2.Init(&noopAppHandler{}, driver.AppOptions{Name: "Child2"}); err != nil {
		t.Fatalf("cli2.Init: %v", err)
	}
	defer cli2.Quit()
	if _, err := cli2.NewWindow(&driver.WindowOptions{Title: "Child2", Width: 320, Height: 200, Surface: true}, &noopWinHandler{}); err != nil {
		t.Fatalf("cli2.NewWindow: %v", err)
	}
	if got := len(mockB.Windows()); got != 1 {
		t.Fatalf("expected 1 persistent window across reload, got %d", got)
	}
	gotState, found, err := cli2.StateGet("session:scroll")
	if err != nil || !found || string(gotState) != `{"y":128}` {
		t.Fatalf("StateVault lost across reload: found=%v err=%v val=%q", found, err, gotState)
	}

	_ = fmt.Sprintf // keep fmt available if expanded
}

type dragSpySurface struct {
	driver.Surface
	w, h, sc float64
}

func (s *dragSpySurface) Size() (float64, float64, float64) { return s.w, s.h, s.sc }
func (s *dragSpySurface) RefreshRate() float64              { return 60 }
func (s *dragSpySurface) Caps() driver.HostCaps             { return 0 }
func (s *dragSpySurface) Occluded() bool                    { return false }
func (s *dragSpySurface) WideGamut() bool                   { return false }
func (s *dragSpySurface) ShowsMaterial() bool               { return false }

type dragSpyWindow struct {
	driver.Window
	surf       driver.Surface
	startDrags atomic.Int32
	titleDbls  atomic.Int32
}

func (w *dragSpyWindow) Surface() driver.Surface { return w.surf }
func (w *dragSpyWindow) StartDrag()              { w.startDrags.Add(1) }
func (w *dragSpyWindow) TitleBarDoubleClicked()  { w.titleDbls.Add(1) }
func (w *dragSpyWindow) Close()                  {}
func (w *dragSpyWindow) SetTitle(string)         {}
func (w *dragSpyWindow) Bounds() driver.Rect     { return driver.Rect{} }
func (w *dragSpyWindow) ContentBounds() driver.Rect {
	return driver.Rect{}
}
func (w *dragSpyWindow) TitleBar() driver.TitleBar { return driver.TitleBar{} }
func (w *dragSpyWindow) CornerRadius() float64     { return 0 }
func (w *dragSpyWindow) IsVisible() bool           { return true }
func (w *dragSpyWindow) IsFocused() bool           { return false }
func (w *dragSpyWindow) IsMinimized() bool         { return false }
func (w *dragSpyWindow) IsMaximized() bool         { return false }
func (w *dragSpyWindow) IsFullScreen() bool        { return false }

func TestHostDragOpsAndZeroSizeResize(t *testing.T) {
	t.Parallel()
	mockB := mock.New()
	liveHost, err := New(Config{
		Backend: mockB,
		Addr:    shortSocketAddr(t),
		CtlAddr: shortSocketAddr(t),
		SHMDir:  t.TempDir(),
		GPUPref: "software",
		AppName: "DragResizeTest",
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	hostErr := make(chan error, 1)
	go func() { hostErr <- liveHost.Run() }()
	defer func() {
		liveHost.Quit()
		<-hostErr
	}()
	<-liveHost.backendReady

	spy := &dragSpyWindow{surf: &dragSpySurface{w: 1280, h: 760, sc: 2}}
	liveHost.runOnMainSafe(func() {
		liveHost.setPrimaryWindowOnMain(spy)
	})

	liveHost.handleWindowOp(nil, proto.WindowOp{WinID: 1, Kind: proto.WinOpStartDrag})
	liveHost.handleWindowOp(nil, proto.WindowOp{WinID: 1, Kind: proto.WinOpTitleDouble})
	liveHost.runOnMainSafe(func() {})
	if spy.startDrags.Load() != 1 || spy.titleDbls.Load() != 1 {
		t.Fatalf("drag ops not forwarded: startDrags=%d titleDbls=%d", spy.startDrags.Load(), spy.titleDbls.Load())
	}

	cli := client.NewBackend(liveHost.Addr())
	if err := cli.Init(&noopAppHandler{}, driver.AppOptions{Name: "ResizeChild"}); err != nil {
		t.Fatalf("cli.Init: %v", err)
	}
	defer cli.Quit()
	cliDone := make(chan error, 1)
	go func() { cliDone <- cli.Run() }()
	defer func() {
		cli.Quit()
		<-cliDone
	}()

	gotResize := make(chan driver.SurfaceEvent, 1)
	if _, err := cli.NewWindow(&driver.WindowOptions{Title: "W", Width: 800, Height: 600, Surface: true}, &resizeCaptureHandler{ch: gotResize}); err != nil {
		t.Fatalf("cli.NewWindow: %v", err)
	}
	liveHost.runOnMainSafe(func() {
		liveHost.setPrimaryWindowOnMain(spy)
		liveHost.forwardSurfaceEvent(1, driver.SurfaceEvent{Kind: driver.SurfaceResize})
	})

	select {
	case ev := <-gotResize:
		if ev.Width != 1280 || ev.Height != 760 || ev.Scale != 2 {
			t.Fatalf("forwarded SurfaceResize = (%v, %v, %v), want (1280, 760, 2)", ev.Width, ev.Height, ev.Scale)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forwarded SurfaceResize")
	}
}

type resizeCaptureHandler struct {
	noopWinHandler
	ch chan driver.SurfaceEvent
}

func (h *resizeCaptureHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind == driver.SurfaceResize {
		select {
		case h.ch <- ev:
		default:
		}
	}
	return driver.OutcomeHandled
}

func TestHostSnapshotMetricsForwardsTitleBarAndCornerRadius(t *testing.T) {
	t.Parallel()
	mockB := mock.New()
	liveHost, err := New(Config{
		Backend: mockB,
		Addr:    shortSocketAddr(t),
		CtlAddr: shortSocketAddr(t),
		SHMDir:  t.TempDir(),
		GPUPref: "software",
		AppName: "TitleBarMetricsTest",
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	hostErr := make(chan error, 1)
	go func() { hostErr <- liveHost.Run() }()
	defer func() {
		liveHost.Quit()
		<-hostErr
	}()

	cli := client.NewBackend(liveHost.Addr())
	if err := cli.Init(&noopAppHandler{}, driver.AppOptions{Name: "TitleBarChild"}); err != nil {
		t.Fatalf("cli.Init: %v", err)
	}
	cliDone := make(chan error, 1)
	go func() { cliDone <- cli.Run() }()
	defer func() {
		cli.Quit()
		<-cliDone
	}()

	win, err := cli.NewWindow(&driver.WindowOptions{
		Title:         "TitleBar",
		Width:         800,
		Height:        600,
		Surface:       true,
		TitleBarStyle: "hiddenInset",
		CornerRadius:  12,
	}, &noopWinHandler{})
	if err != nil {
		t.Fatalf("cli.NewWindow: %v", err)
	}
	defer win.Close()

	wins := mockB.Windows()
	if len(wins) == 0 {
		t.Fatal("expected mock window to be created")
	}
	mw := wins[0]

	if got := win.TitleBar(); got != mw.TitleBarRoom || got.Height <= 0 {
		t.Fatalf("initial remoteWindow.TitleBar() = %+v, want %+v", got, mw.TitleBarRoom)
	}
	if got := win.CornerRadius(); got != mw.CornerRadius() {
		t.Fatalf("initial remoteWindow.CornerRadius() = %v, want %v", got, mw.CornerRadius())
	}
	if !win.IsVisible() {
		t.Fatal("expected remoteWindow.IsVisible() to be true")
	}

	wantTB := driver.TitleBar{Height: 38, Left: 78, Bottom: 38}
	mw.TitleBarRoom = wantTB
	mw.SetCornerRadius(16)
	mw.H.TitleBarChanged()

	waitUntil(t, 2*time.Second, func() bool {
		return win.TitleBar() == wantTB && win.CornerRadius() == 16
	}, "client receives updated TitleBar and CornerRadius metrics")
}

type dragRegionHandler struct {
	noopWinHandler
	maxY float64
}

func (h *dragRegionHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	switch ev.Kind {
	case driver.DragRegionAt:
		if ev.Y < h.maxY {
			return driver.OutcomeHandled
		}
		return driver.OutcomeIgnored
	case driver.PointerLookUp:
		if ev.X < 200 {
			return driver.OutcomeHandled
		}
		return driver.OutcomeIgnored
	}
	return driver.OutcomeHandled
}

func TestHostDragRegionAtSyncReplyAndOverlayIsolation(t *testing.T) {
	t.Parallel()
	mockB := mock.New()
	liveHost, err := New(Config{
		Backend: mockB,
		Addr:    shortSocketAddr(t),
		CtlAddr: shortSocketAddr(t),
		SHMDir:  t.TempDir(),
		GPUPref: "software",
		AppName: "DragRegionTest",
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	hostErr := make(chan error, 1)
	go func() { hostErr <- liveHost.Run() }()
	defer func() {
		liveHost.Quit()
		<-hostErr
	}()

	cli := client.NewBackend(liveHost.Addr())
	if err := cli.Init(&noopAppHandler{}, driver.AppOptions{Name: "DragRegionChild"}); err != nil {
		t.Fatalf("cli.Init: %v", err)
	}
	cliDone := make(chan error, 1)
	go func() { cliDone <- cli.Run() }()
	defer func() {
		cli.Quit()
		<-cliDone
	}()

	win, err := cli.NewWindow(&driver.WindowOptions{
		Title:   "DragRegion",
		Width:   800,
		Height:  600,
		Surface: true,
	}, &dragRegionHandler{maxY: 40})
	if err != nil {
		t.Fatalf("cli.NewWindow: %v", err)
	}
	defer win.Close()

	queryDrag := func(x, y float64) driver.EventOutcome {
		var out driver.EventOutcome
		liveHost.runOnMainSafe(func() {
			out = liveHost.SurfaceEvent(driver.SurfaceEvent{
				Kind: driver.DragRegionAt,
				X:    x,
				Y:    y,
			})
		})
		return out
	}

	// Normal canvas clicks must receive OutcomeIgnored so OS backends deliver PointerDown.
	if got := queryDrag(120, 120); got != driver.OutcomeIgnored {
		t.Fatalf("DragRegionAt(120, 120) = %v, want OutcomeIgnored", got)
	}
	// Genuine app drag regions must still receive OutcomeHandled synchronously.
	if got := queryDrag(120, 16); got != driver.OutcomeHandled {
		t.Fatalf("DragRegionAt(120, 16) = %v, want OutcomeHandled", got)
	}
	// PointerLookUp must likewise propagate Process B's real outcome synchronously.
	var lookHandled, lookIgnored driver.EventOutcome
	liveHost.runOnMainSafe(func() {
		lookHandled = liveHost.SurfaceEvent(driver.SurfaceEvent{Kind: driver.PointerLookUp, X: 80, Y: 120})
		lookIgnored = liveHost.SurfaceEvent(driver.SurfaceEvent{Kind: driver.PointerLookUp, X: 320, Y: 120})
	})
	if lookHandled != driver.OutcomeHandled || lookIgnored != driver.OutcomeIgnored {
		t.Fatalf("PointerLookUp outcomes = (%v, %v), want (OutcomeHandled, OutcomeIgnored)", lookHandled, lookIgnored)
	}

	// Active HostPicker must never fall through to an app drag region.
	liveHost.picker.SetActive(true)
	if got := queryDrag(120, 16); got != driver.OutcomeIgnored {
		t.Fatalf("DragRegionAt(120, 16) with active picker = %v, want OutcomeIgnored", got)
	}
	liveHost.picker.SetActive(false)

	// Active Error overlay covers the surface and must block window drag queries.
	liveHost.SetError("build failed", "compile error")
	if got := queryDrag(120, 16); got != driver.OutcomeIgnored {
		t.Fatalf("DragRegionAt(120, 16) with error overlay = %v, want OutcomeIgnored", got)
	}
	liveHost.overlay.DismissError()
	if got := queryDrag(120, 16); got != driver.OutcomeHandled {
		t.Fatalf("DragRegionAt(120, 16) after DismissError = %v, want OutcomeHandled", got)
	}
}

func TestHostNewCtlErrorNoDeadlockAndCleansSHM(t *testing.T) {
	// Use a path inside a non-existent parent directory so ctl.Listen fails immediately on all OSes.
	badCtl := filepath.Join(t.TempDir(), "missing-parent", "ctl.sock")

	for _, tc := range []struct {
		name    string
		backend driver.Backend
	}{
		{name: "headless", backend: nil},
		{name: "gui", backend: mock.New()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shmDir := t.TempDir()
			errCh := make(chan error, 1)
			go func() {
				h, err := New(Config{
					Addr:    "127.0.0.1:0",
					CtlAddr: badCtl,
					SHMDir:  shmDir,
					Backend: tc.backend,
				})
				if h != nil {
					h.Quit()
				}
				errCh <- err
			}()

			select {
			case err := <-errCh:
				if err == nil {
					t.Fatal("expected New() error for invalid CtlAddr")
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("host.New(%s) deadlocked on ctl bridge error", tc.name)
			}

			entries, err := os.ReadDir(shmDir)
			if err != nil {
				t.Fatalf("ReadDir(%q): %v", shmDir, err)
			}
			if len(entries) != 0 {
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Fatalf("host.New(%s) error path leaked SHM files: %v", tc.name, names)
			}
		})
	}
}

func TestHandleSurfaceOpStartDataDragValidation(t *testing.T) {
	b := mock.New()
	win, err := b.NewWindow(&driver.WindowOptions{Width: 320, Height: 240, Surface: true}, &mockWinNoopHandler{})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	surf := win.Surface().(*mock.Surface)

	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()

	cc := &clientConn{
		conn: srvConn,
		fw:   proto.NewFrameWriter(srvConn),
	}
	h := &Host{
		wins:   map[uint32]driver.Window{1: win},
		client: cc,
		res:    newHostResources(),
	}
	// Headless-style synchronous main dispatch for testing handleSurfaceOp directly.
	h.headlessWake = make(chan struct{}, 1)
	h.headlessDone = make(chan struct{})
	h.quitCh = make(chan struct{})
	started := make(chan struct{})
	go h.runHeadlessMainLoop(started)
	<-started
	defer func() {
		h.quitOnce.Do(func() { close(h.quitCh) })
		h.stopHeadlessMainLoop()
	}()

	fr := proto.NewFrameReader(cliConn)
	readDragDone := func(t *testing.T) proto.DragDone {
		t.Helper()
		_ = cliConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		kind, payload, err := fr.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if kind != proto.MsgDragDone {
			t.Fatalf("kind = %v, want MsgDragDone", kind)
		}
		dd, err := proto.DecodeJSON[proto.DragDone](payload)
		if err != nil {
			t.Fatalf("DecodeJSON(DragDone): %v", err)
		}
		return dd
	}

	getDrag := func() *driver.DragRequest {
		var got *driver.DragRequest
		_ = h.runOnMainSafe(func() {
			got = surf.DataDrag()
		})
		return got
	}

	validItem := proto.DragItemWire{Formats: map[transfer.Format][]byte{transfer.Text: []byte("ok")}}
	for _, tc := range []struct {
		name string
		drag *proto.DragStartWire
	}{
		{
			name: "undersized preview",
			drag: &proto.DragStartWire{
				Operations: transfer.Copy,
				Items:      []proto.DragItemWire{validItem},
				Preview:    []byte{1, 2, 3},
				Width:      2,
				Height:     2,
			},
		},
		{
			name: "oversized preview dims",
			drag: &proto.DragStartWire{
				Operations: transfer.Copy,
				Items:      []proto.DragItemWire{validItem},
				Preview:    make([]byte, 4),
				Width:      driver.MaxDragPreviewDim + 1,
				Height:     1,
			},
		},
		{
			name: "empty items",
			drag: &proto.DragStartWire{
				Operations: transfer.Copy,
			},
		},
		{
			name: "invalid format key with NUL",
			drag: &proto.DragStartWire{
				Operations: transfer.Copy,
				Items:      []proto.DragItemWire{{Formats: map[transfer.Format][]byte{"bad\x00fmt": []byte("x")}}},
			},
		},
		{
			name: "reserved session format",
			drag: &proto.DragStartWire{
				Operations: transfer.Copy,
				Items:      []proto.DragItemWire{{Formats: map[transfer.Format][]byte{driver.DragSessionFormat: []byte("tok")}}},
			},
		},
		{
			name: "no supported operation",
			drag: &proto.DragStartWire{
				Operations: transfer.Operation(1 << 7),
				Items:      []proto.DragItemWire{validItem},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.handleSurfaceOp(cc, proto.SurfaceOp{
				WinID: 1,
				Kind:  proto.SurfOpStartDataDrag,
				Drag:  tc.drag,
			})
			dd := readDragDone(t)
			if !dd.Canceled || dd.Err == "" {
				t.Fatalf("DragDone = %+v, want Canceled=true and non-empty Err", dd)
			}
			if getDrag() != nil {
				t.Fatalf("invalid wire drag %q reached surf.StartDataDrag", tc.name)
			}
		})
	}

	// Valid wire drag passes validation and reaches surf.StartDataDrag.
	h.handleSurfaceOp(cc, proto.SurfaceOp{
		WinID: 1,
		Kind:  proto.SurfOpStartDataDrag,
		Drag: &proto.DragStartWire{
			Session:    "sess-ok",
			Operations: transfer.Copy,
			Items:      []proto.DragItemWire{validItem},
			Preview:    make([]byte, 16),
			Width:      2,
			Height:     2,
		},
	})
	var got *driver.DragRequest
	deadline := time.Now().Add(2 * time.Second)
	for got == nil && time.Now().Before(deadline) {
		got = getDrag()
		if got == nil {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if got == nil || got.Session != "sess-ok" || got.Width != 2 || got.Height != 2 {
		t.Fatalf("valid drag did not reach surface cleanly: %+v", got)
	}
	_ = h.runOnMainSafe(func() {
		surf.FinishDataDrag(transfer.Result{Operation: transfer.Copy})
	})
	dd := readDragDone(t)
	if dd.Canceled || dd.Err != "" || dd.Operation != transfer.Copy {
		t.Fatalf("valid DragDone = %+v, want Operation=Copy without error", dd)
	}
}

type mockWinNoopHandler struct{}

func (*mockWinNoopHandler) ShouldClose() bool                         { return true }
func (*mockWinNoopHandler) Closed()                                   {}
func (*mockWinNoopHandler) Focused()                                  {}
func (*mockWinNoopHandler) Blurred()                                  {}
func (*mockWinNoopHandler) MenuItemClicked(int)                       {}
func (*mockWinNoopHandler) Resized()                                  {}
func (*mockWinNoopHandler) Moved()                                    {}
func (*mockWinNoopHandler) Minimized()                                {}
func (*mockWinNoopHandler) Restored()                                 {}
func (*mockWinNoopHandler) Maximized()                                {}
func (*mockWinNoopHandler) Unmaximized()                              {}
func (*mockWinNoopHandler) EnteredFullScreen()                        {}
func (*mockWinNoopHandler) LeftFullScreen()                           {}
func (*mockWinNoopHandler) SurfaceEvent(driver.SurfaceEvent) driver.EventOutcome {
	return driver.OutcomeIgnored
}
func (*mockWinNoopHandler) TitleBarChanged()                          {}
func (*mockWinNoopHandler) ThumbButtonClicked(int)                    {}
