//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"

	"ekesti.dev/wlx"
	wlglobals "ekesti.dev/wlx/globals"
	wlloop "ekesti.dev/wlx/loop"
	wloutput "ekesti.dev/wlx/output"
	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/wp"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	"golang.org/x/sys/unix"

	"ekesti.dev/etch/internal/os/driver"
)

// coreBenchTransport is a zero-socket in-process wlx.Transport for deterministic
// microbenchmarking of Wayland client hot paths (SHM presentation, viewport,
// opaque regions, configure, and frame pacing).
type coreBenchTransport struct {
	nextID      uint32
	handlers    map[uint32]wlx.EventHandler
	pendingBuf  uint32
	activeBuf   uint32
	lastFrameCB uint32
	holdBuffers bool // if true, never auto-release buffers (simulates ErrBusy)
	wireOps     uint64
	commits     uint64
	flushes     uint64
}

func newCoreBenchTransport() *coreBenchTransport {
	return &coreBenchTransport{
		nextID:   10,
		handlers: map[uint32]wlx.EventHandler{},
	}
}

func (t *coreBenchTransport) BackendName() string { return "bench" }
func (t *coreBenchTransport) Display() wlx.Object {
	return wlx.NewObject(t, &wlx.CoreDisplayDesc, 1, 1, 0, 1)
}
func (t *coreBenchTransport) DisplayFD() int                             { return -1 }
func (t *coreBenchTransport) MaxVersion(iface *wlx.InterfaceDesc) uint32 { return iface.Version }
func (t *coreBenchTransport) Flush() error                               { t.flushes++; return nil }
func (t *coreBenchTransport) TryFlush() error                            { t.flushes++; return nil }
func (t *coreBenchTransport) Roundtrip() error                           { return nil }
func (t *coreBenchTransport) PrepareRead() (bool, error)                 { return true, nil }
func (t *coreBenchTransport) ReadEvents() error                          { return nil }
func (t *coreBenchTransport) CancelRead()                                {}
func (t *coreBenchTransport) DispatchPending() error                     { return nil }
func (t *coreBenchTransport) Err() error                                 { return nil }
func (t *coreBenchTransport) Close() error                               { return nil }

func (t *coreBenchTransport) SetHandler(obj wlx.Object, fn wlx.EventHandler) {
	if fn == nil {
		delete(t.handlers, obj.ID())
		return
	}
	t.handlers[obj.ID()] = fn
}

func (t *coreBenchTransport) DestroyProxy(obj wlx.Object) {
	delete(t.handlers, obj.ID())
}

func (t *coreBenchTransport) releaseBuffer(id uint32) {
	if id == 0 {
		return
	}
	if h := t.handlers[id]; h != nil {
		h(0, nil) // wl_buffer.release is opcode 0
	}
}

func (t *coreBenchTransport) fireFrameCallback() {
	cb := t.lastFrameCB
	t.lastFrameCB = 0
	if cb == 0 {
		return
	}
	if h := t.handlers[cb]; h != nil {
		var args [1]wlx.Arg
		args[0] = wlx.UintArg(1)
		h(0, args[:]) // wl_callback.done is opcode 0
	}
}

func (t *coreBenchTransport) Marshal(obj wlx.Object, opcode uint16, newIface *wlx.InterfaceDesc, newVersion uint32, args []wlx.Arg) (wlx.Object, error) {
	t.wireOps++
	var created wlx.Object
	if newIface != nil {
		t.nextID++
		created = wlx.NewObject(t, newIface, t.nextID, newVersion, 0, uint64(t.nextID))
	}
	if obj.Interface() == &core.SurfaceInterface {
		switch opcode {
		case 1: // wl_surface.attach(buffer, x, y)
			if len(args) > 0 {
				t.pendingBuf = args[0].Obj.ID()
			}
		case 3: // wl_surface.frame(callback)
			t.lastFrameCB = created.ID()
		case 6: // wl_surface.commit
			t.commits++
			if t.pendingBuf != 0 {
				prev := t.activeBuf
				t.activeBuf = t.pendingBuf
				t.pendingBuf = 0
				if !t.holdBuffers && prev != 0 && prev != t.activeBuf {
					t.releaseBuffer(prev)
				}
			}
		}
	}
	return created, nil
}

type coreBenchWinHandler struct {
	frames int
}

func (*coreBenchWinHandler) Resized()            {}
func (*coreBenchWinHandler) Moved()              {}
func (*coreBenchWinHandler) Focused()            {}
func (*coreBenchWinHandler) Blurred()            {}
func (*coreBenchWinHandler) Minimized()          {}
func (*coreBenchWinHandler) Maximized()          {}
func (*coreBenchWinHandler) Unmaximized()        {}
func (*coreBenchWinHandler) Restored()           {}
func (*coreBenchWinHandler) EnteredFullScreen()  {}
func (*coreBenchWinHandler) LeftFullScreen()     {}
func (*coreBenchWinHandler) ShouldClose() bool   { return true }
func (*coreBenchWinHandler) Closed()             {}
func (*coreBenchWinHandler) TitleBarChanged()    {}
func (*coreBenchWinHandler) MenuItemClicked(int) {}
func (h *coreBenchWinHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind == driver.SurfaceFrame {
		h.frames++
	}
	return driver.OutcomeHandled
}

func newCoreBenchWindow(b *testing.B, width, height int) (*Backend, *window, *coreBenchTransport, *coreBenchWinHandler) {
	b.Helper()
	tr := newCoreBenchTransport()
	be := New().(*Backend)
	be.conn = tr
	be.wl = &wlglobals.Globals{
		Compositor: core.CompositorFromObject(wlx.NewObject(tr, &core.CompositorInterface, 2, 6, 0, 2)),
		Shm:        core.ShmFromObject(wlx.NewObject(tr, &core.ShmInterface, 3, 1, 0, 3)),
		Viewporter: wp.ViewporterFromObject(wlx.NewObject(tr, &wp.ViewporterInterface, 4, 1, 0, 4)),
		XdgWmBase:  wlxdg.WmBaseFromObject(wlx.NewObject(tr, &wlxdg.WmBaseInterface, 5, 6, 0, 5)),
	}
	be.outputs = wloutput.New(tr, wloutput.Handler{})
	wh := &coreBenchWinHandler{}
	surf := core.SurfaceFromObject(wlx.NewObject(tr, &core.SurfaceInterface, 20, 6, 0, 20))
	vp := wp.ViewportFromObject(wlx.NewObject(tr, &wp.ViewportInterface, 21, 1, 0, 21))
	xs := wlxdg.SurfaceFromObject(wlx.NewObject(tr, &wlxdg.SurfaceInterface, 22, 6, 0, 22))
	top := wlxdg.ToplevelFromObject(wlx.NewObject(tr, &wlxdg.ToplevelInterface, 23, 6, 0, 23))
	w := &window{
		b:              be,
		id:             1,
		h:              wh,
		surface:        surf,
		viewport:       vp,
		xdgSurface:     xs,
		xdgToplevel:    top,
		width:          width,
		height:         height,
		normalW:        width,
		normalH:        height,
		scale:          1.0,
		configured:     true,
		visible:        true,
		opaque:         true,
		firstFrameDone: true,
		outputs:        map[uint32]bool{},
	}
	be.windows[surf.ID()] = w
	b.Cleanup(func() {
		if w.shm != nil {
			w.shm.Close()
		}
	})
	return be, w, tr, wh
}

// startBenchFakeCompositor spins up an in-process fakeCompositor usable from *testing.B.
func startBenchFakeCompositor(b *testing.B, keepDBus bool) *fakeCompositor {
	b.Helper()
	dir, err := os.MkdirTemp("/tmp", "ewlb-*")
	if err != nil {
		b.Fatalf("MkdirTemp: %v", err)
	}
	b.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockName := "w0"
	sockPath := filepath.Join(dir, sockName)

	lfd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		b.Fatalf("socket: %v", err)
	}
	if err := unix.Bind(lfd, &unix.SockaddrUnix{Name: sockPath}); err != nil {
		_ = unix.Close(lfd)
		b.Fatalf("bind: %v", err)
	}
	if err := unix.Listen(lfd, 4); err != nil {
		_ = unix.Close(lfd)
		b.Fatalf("listen: %v", err)
	}

	fc := &fakeCompositor{
		listenFD:         lfd,
		connFD:           -1,
		doneCh:           make(chan struct{}),
		acceptedCh:       make(chan struct{}),
		nextSrvID:        0xff000000,
		objects:          map[uint32]*wlx.InterfaceDesc{1: &core.DisplayInterface},
		destroyed:        map[uint32]bool{},
		selectionMIMEs:   map[uint32][]string{},
		surfPendingBuf:   map[uint32]uint32{},
		surfXdg:          map[uint32]*fakeXdgState{},
		xdgByID:          map[uint32]*fakeXdgState{},
		toplevelToXdg:    map[uint32]*fakeXdgState{},
		popupToXdg:       map[uint32]*fakeXdgState{},
		layerToSurf:      map[uint32]uint32{},
		surfLayer:        map[uint32]uint32{},
		layerInitSent:    map[uint32]bool{},
		fracScaleBySurf:  map[uint32]uint32{},
		regionRects:      map[uint32][]fakeRegionRect{},
		surfInputRegions: map[uint32][]fakeRegionRect{},
		surfInputNull:    map[uint32]bool{},
		pendingFrames:    map[uint32][]uint32{},
		posSizes:         map[uint32][2]int32{},
		serverOffers:     map[uint32]*fakeOfferData{},
		offerAccepted:    map[uint32]string{},
		offerFinished:    map[uint32]bool{},
		offerDestroyed:   map[uint32]bool{},
		autoConfigure:    true,
		seatCaps:         core.SeatCapabilityPointer | core.SeatCapabilityKeyboard | core.SeatCapabilityTouch,
		outputScale:      2,
		outputTransform:  core.OutputTransformNormal,
		onReqNotify:      make(chan struct{}, 1),
	}

	b.Setenv("XDG_RUNTIME_DIR", dir)
	b.Setenv("WAYLAND_DISPLAY", sockName)
	if prev, had := os.LookupEnv("WAYLAND_SOCKET"); had {
		b.Cleanup(func() { _ = os.Setenv("WAYLAND_SOCKET", prev) })
	}
	_ = os.Unsetenv("WAYLAND_SOCKET")
	if !keepDBus {
		b.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	}

	go fc.serve(lfd)
	b.Cleanup(fc.Close)
	return fc
}

func BenchmarkBackendInitHeadless(b *testing.B) {
	for range b.N {
		b.StopTimer()
		fc := startBenchFakeCompositor(b, false)
		be := New().(*Backend)
		b.StartTimer()
		if err := be.Init(nil, driver.AppOptions{Name: "bench"}); err != nil {
			b.Fatalf("Init: %v", err)
		}
		b.StopTimer()
		be.cleanup()
		fc.Close()
	}
}

func BenchmarkBackendInitLiveDBus(b *testing.B) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		b.Skip("DBUS_SESSION_BUS_ADDRESS not set")
	}
	for range b.N {
		b.StopTimer()
		fc := startBenchFakeCompositor(b, true)
		be := New().(*Backend)
		b.StartTimer()
		if err := be.Init(nil, driver.AppOptions{Name: "bench"}); err != nil {
			b.Fatalf("Init: %v", err)
		}
		b.StopTimer()
		be.cleanup()
		fc.Close()
	}
}

func BenchmarkNewWindow(b *testing.B) {
	fc := startBenchFakeCompositor(b, false)
	be := New().(*Backend)
	if err := be.Init(nil, driver.AppOptions{Name: "bench"}); err != nil {
		b.Fatalf("Init: %v", err)
	}
	b.Cleanup(func() {
		be.cleanup()
		fc.Close()
	})
	opts := &driver.WindowOptions{Title: "bench", Width: 800, Height: 600, Resizable: true, Surface: true}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		w, err := be.NewWindow(opts, &coreBenchWinHandler{})
		if err != nil {
			b.Fatalf("NewWindow: %v", err)
		}
		b.StopTimer()
		w.Close()
		b.StartTimer()
	}
}

func BenchmarkPresentPixels1080p(b *testing.B) {
	const w, h = 1920, 1080
	_, win, _, _ := newCoreBenchWindow(b, w, h)
	pix := make([]byte, w*h*4)
	// Warm up SHM ring buffers (2 slots for double buffering).
	win.PresentPixels(pix, w*4, w, h)
	win.PresentPixels(pix, w*4, w, h)

	b.SetBytes(w * h * 4)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.PresentPixels(pix, w*4, w, h)
	}
}

func BenchmarkPresentDamageSmall1080p(b *testing.B) {
	const w, h = 1920, 1080
	_, win, _, _ := newCoreBenchWindow(b, w, h)
	pix := make([]byte, w*h*4)
	dmg := []image.Rectangle{image.Rect(400, 300, 464, 332)} // 64x32 caret/button
	// Warm up both double-buffered slots.
	win.PresentPixels(pix, w*4, w, h)
	win.PresentPixels(pix, w*4, w, h)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.PresentDamage(pix, w*4, w, h, dmg)
	}
}

func BenchmarkPresentDamageMultiRect1080p(b *testing.B) {
	const w, h = 1920, 1080
	_, win, _, _ := newCoreBenchWindow(b, w, h)
	pix := make([]byte, w*h*4)
	dmg := []image.Rectangle{
		image.Rect(16, 16, 144, 48),
		image.Rect(300, 200, 428, 232),
		image.Rect(800, 500, 928, 532),
		image.Rect(1500, 980, 1628, 1012),
	}
	win.PresentPixels(pix, w*4, w, h)
	win.PresentPixels(pix, w*4, w, h)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.PresentDamage(pix, w*4, w, h, dmg)
	}
}

func BenchmarkPresentDamageStrided1080p(b *testing.B) {
	const w, h = 1920, 1080
	const stride = w*4 + 256
	_, win, _, _ := newCoreBenchWindow(b, w, h)
	pix := make([]byte, stride*h)
	dmg := []image.Rectangle{image.Rect(400, 300, 464, 332)}
	win.PresentPixels(pix, stride, w, h)
	win.PresentPixels(pix, stride, w, h)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.PresentDamage(pix, stride, w, h, dmg)
	}
}

func BenchmarkPresentDamageBusyBurst1080p(b *testing.B) {
	const w, h = 1920, 1080
	_, win, tr, _ := newCoreBenchWindow(b, w, h)
	pix := make([]byte, w*h*4)
	dmg := []image.Rectangle{image.Rect(400, 300, 464, 332)}
	tr.holdBuffers = true
	// Fill all 4 ring slots so the next present hits ErrBusy.
	for range shmRingSlots {
		win.PresentPixels(pix, w*4, w, h)
	}
	busyBuf := tr.activeBuf

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.PresentDamage(pix, w*4, w, h, dmg)
		tr.releaseBuffer(busyBuf)
		busyBuf = tr.activeBuf
	}
}

func BenchmarkRequestFrameImmediateAndTick(b *testing.B) {
	be, win, _, _ := newCoreBenchWindow(b, 1280, 720)
	// Attach a real timerfd so ArmOnce syscall overhead is measured authentically.
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		b.Fatalf("socketpair: %v", err)
	}
	b.Cleanup(func() {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
	})
	fdConn := &coreBenchFDTransport{coreBenchTransport: newCoreBenchTransport(), fd: fds[0]}
	lp, err := wlloop.New(fdConn, nil)
	if err != nil {
		b.Fatalf("wlloop.New: %v", err)
	}
	b.Cleanup(lp.Close)
	tmr, err := lp.AddTimer(be.onFrameTimerTick)
	if err != nil {
		b.Fatalf("AddTimer: %v", err)
	}
	be.loop = lp
	be.frameTimer = tmr

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		// Simulate coalesced immediate requests within a frame + timer tick.
		win.RequestFrame(driver.FrameImmediate)
		win.RequestFrame(driver.FrameImmediate)
		win.RequestFrame(driver.FrameImmediate)
		be.onFrameTimerTick()
	}
}

type coreBenchFDTransport struct {
	*coreBenchTransport
	fd int
}

func (t *coreBenchFDTransport) DisplayFD() int { return t.fd }

func BenchmarkRequestFramePacedCycle(b *testing.B) {
	_, win, tr, _ := newCoreBenchWindow(b, 1280, 720)
	// Warm up cached viewport/opaque/geometry state so steady-state pacing measures
	// only wl_surface.frame + wl_callback.done + deliverFrame.
	win.WillPresent()
	win.DidPresent(true)
	tr.fireFrameCallback()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.WillPresent()
		win.DidPresent(true)
		win.RequestFrame(driver.FramePaced)
		tr.fireFrameCallback()
	}
}

func BenchmarkXdgConfigureSteadyState(b *testing.B) {
	_, win, _, _ := newCoreBenchWindow(b, 1280, 720)
	// Encoded activated state (4 bytes little-endian = 4).
	states := []byte{4, 0, 0, 0}
	win.handleToplevelConfigure(1280, 720, states)
	win.handleXdgSurfaceConfigure(1)

	b.ReportAllocs()
	b.ResetTimer()
	var serial uint32 = 2
	for b.Loop() {
		win.handleToplevelConfigure(1280, 720, states)
		win.handleXdgSurfaceConfigure(serial)
		serial++
	}
}

func BenchmarkApplyInputRegion(b *testing.B) {
	_, win, _, _ := newCoreBenchWindow(b, 1280, 720)
	rects := []driver.Rect{
		{X: 0, Y: 0, Width: 200, Height: 40},
		{X: 200, Y: 0, Width: 400, Height: 40},
		{X: 0, Y: 40, Width: 1280, Height: 640},
		{X: 0, Y: 680, Width: 1280, Height: 40},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		win.SetInputRegion(rects)
	}
}

func BenchmarkLocaleRegion(b *testing.B) {
	b.Setenv("LC_ALL", "")
	b.Setenv("LANG", "C.UTF-8")
	b.Setenv("LC_TIME", "C.UTF-8")
	ctrl := appController{}
	// Warm up purego dlsym.
	_ = ctrl.Region()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = ctrl.Region()
	}
}

func newCoreTestWindow(t *testing.T, width, height int) (*Backend, *window, *coreBenchTransport, *coreBenchWinHandler) {
	t.Helper()
	tr := newCoreBenchTransport()
	be := New().(*Backend)
	be.conn = tr
	be.wl = &wlglobals.Globals{
		Compositor: core.CompositorFromObject(wlx.NewObject(tr, &core.CompositorInterface, 2, 6, 0, 2)),
		Shm:        core.ShmFromObject(wlx.NewObject(tr, &core.ShmInterface, 3, 1, 0, 3)),
		Viewporter: wp.ViewporterFromObject(wlx.NewObject(tr, &wp.ViewporterInterface, 4, 1, 0, 4)),
		XdgWmBase:  wlxdg.WmBaseFromObject(wlx.NewObject(tr, &wlxdg.WmBaseInterface, 5, 6, 0, 5)),
	}
	be.outputs = wloutput.New(tr, wloutput.Handler{})
	wh := &coreBenchWinHandler{}
	surf := core.SurfaceFromObject(wlx.NewObject(tr, &core.SurfaceInterface, 20, 6, 0, 20))
	vp := wp.ViewportFromObject(wlx.NewObject(tr, &wp.ViewportInterface, 21, 1, 0, 21))
	xs := wlxdg.SurfaceFromObject(wlx.NewObject(tr, &wlxdg.SurfaceInterface, 22, 6, 0, 22))
	top := wlxdg.ToplevelFromObject(wlx.NewObject(tr, &wlxdg.ToplevelInterface, 23, 6, 0, 23))
	w := &window{
		b:              be,
		id:             1,
		h:              wh,
		surface:        surf,
		viewport:       vp,
		xdgSurface:     xs,
		xdgToplevel:    top,
		width:          width,
		height:         height,
		normalW:        width,
		normalH:        height,
		scale:          1.0,
		configured:     true,
		visible:        true,
		opaque:         true,
		firstFrameDone: true,
		outputs:        map[uint32]bool{},
	}
	be.windows[surf.ID()] = w
	t.Cleanup(func() {
		if w.shm != nil {
			w.shm.Close()
		}
	})
	return be, w, tr, wh
}

func committedBufferPixels(w *window, bufID uint32) []byte {
	for i := range w.shmState.bufAges {
		b := w.shmState.bufAges[i].buf
		if b != nil && b.WL.ID() == bufID {
			return b.Pixels()
		}
	}
	return nil
}

func paintRectBGRA(pix []byte, stride, width, height int, r image.Rectangle, tag byte) {
	r = r.Intersect(image.Rect(0, 0, width, height))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			off := y*stride + x*4
			pix[off+0] = byte(x) ^ tag
			pix[off+1] = byte(y) ^ tag
			pix[off+2] = tag
			pix[off+3] = 0xff
		}
	}
}

func assertBufferMatches(t *testing.T, label string, dst []byte, pix []byte, stride, width, height int) {
	t.Helper()
	if dst == nil {
		t.Fatalf("%s: committed buffer pixels not found", label)
	}
	rowBytes := width * 4
	if len(dst) < rowBytes*height {
		t.Fatalf("%s: dst len %d < %d", label, len(dst), rowBytes*height)
	}
	for y := range height {
		got := dst[y*rowBytes : (y+1)*rowBytes]
		want := pix[y*stride : y*stride+rowBytes]
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: pixel mismatch at row %d", label, y)
		}
	}
}

func TestPresentDamagePartialRingPixelAccuracy(t *testing.T) {
	const w, h = 128, 96
	_, win, tr, _ := newCoreTestWindow(t, w, h)
	stride := w * 4
	pix := make([]byte, stride*h)

	// Frame 0: initial full frame.
	paintRectBGRA(pix, stride, w, h, image.Rect(0, 0, w, h), 0x11)
	win.PresentPixels(pix, stride, w, h)
	assertBufferMatches(t, "frame0-full", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)

	// Frame 1: single small rect (acquires slot 2 -> fresh full copy).
	r1 := image.Rect(10, 12, 42, 36)
	paintRectBGRA(pix, stride, w, h, r1, 0x22)
	win.PresentDamage(pix, stride, w, h, []image.Rectangle{r1})
	assertBufferMatches(t, "frame1-slot2", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)

	// Frame 2: small rect on recycled slot 1 (must pick up BOTH r1 and r2!).
	r2 := image.Rect(60, 40, 104, 72)
	paintRectBGRA(pix, stride, w, h, r2, 0x33)
	win.PresentDamage(pix, stride, w, h, []image.Rectangle{r2})
	assertBufferMatches(t, "frame2-partial-pingpong", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)

	// Frame 3: full-width contiguous band fast path (recycled slot 2 -> must pick up r2 + band).
	r3 := image.Rect(0, 50, w, 68)
	paintRectBGRA(pix, stride, w, h, r3, 0x44)
	win.PresentDamage(pix, stride, w, h, []image.Rectangle{r3})
	assertBufferMatches(t, "frame3-fullwidth-band", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)

	// Frame 4: > shmMaxInlineRects (10 rects -> union fallback) + out-of-bounds clamping.
	var many []image.Rectangle
	for i := range 10 {
		r := image.Rect(i*12, i*8, i*12+10, i*8+10)
		paintRectBGRA(pix, stride, w, h, r, byte(0x50+i))
		many = append(many, r)
	}
	many = append(many, image.Rect(-10, -10, 8, 8)) // partially out of bounds
	paintRectBGRA(pix, stride, w, h, image.Rect(0, 0, 8, 8), 0x5f)
	win.PresentDamage(pix, stride, w, h, many)
	assertBufferMatches(t, "frame4-many-rects", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)

	// Frame 5: padded stride > width*4.
	padStride := stride + 64
	padPix := make([]byte, padStride*h)
	for y := range h {
		copy(padPix[y*padStride:y*padStride+stride], pix[y*stride:(y+1)*stride])
	}
	r5 := image.Rect(20, 20, 52, 44)
	paintRectBGRA(padPix, padStride, w, h, r5, 0x66)
	win.PresentDamage(padPix, padStride, w, h, []image.Rectangle{r5})
	assertBufferMatches(t, "frame5-strided", committedBufferPixels(win, tr.activeBuf), padPix, padStride, w, h)
	for y := range h {
		copy(pix[y*stride:(y+1)*stride], padPix[y*padStride:y*padStride+stride])
	}

	// Frame 6: ErrBusy burst coalescing into pendingShm, then flushing on wl_buffer.release.
	tr.holdBuffers = true
	var held []uint32
	held = append(held, tr.activeBuf)
	for i := range shmRingSlots - 1 {
		ri := image.Rect(i*8, 0, i*8+8, 8)
		paintRectBGRA(pix, stride, w, h, ri, byte(0x70+i))
		win.PresentDamage(pix, stride, w, h, []image.Rectangle{ri})
		held = append(held, tr.activeBuf)
	}
	// Now all 4 slots are busy; next two partial presents must coalesce in pendingShm.
	rb1 := image.Rect(80, 10, 96, 26)
	paintRectBGRA(pix, stride, w, h, rb1, 0x81)
	win.PresentDamage(pix, stride, w, h, []image.Rectangle{rb1})
	rb2 := image.Rect(90, 20, 112, 40)
	paintRectBGRA(pix, stride, w, h, rb2, 0x82)
	win.PresentDamage(pix, stride, w, h, []image.Rectangle{rb2})
	if !win.hasPendingShm {
		t.Fatal("expected hasPendingShm=true while all ring slots are busy")
	}
	// Release oldest slot -> triggers flushPendingShm.
	tr.holdBuffers = false
	tr.releaseBuffer(held[0])
	if win.hasPendingShm {
		t.Fatal("expected hasPendingShm=false after buffer release flushed pending frame")
	}
	assertBufferMatches(t, "frame6-busy-flush", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)

	// Frame 7: opaque flag flip (XRGB8888 -> ARGB8888) resets tracker and copies cleanly.
	win.SetOpaque(false)
	r7 := image.Rect(4, 4, 20, 20)
	paintRectBGRA(pix, stride, w, h, r7, 0x99)
	win.PresentDamage(pix, stride, w, h, []image.Rectangle{r7})
	assertBufferMatches(t, "frame7-format-flip", committedBufferPixels(win, tr.activeBuf), pix, stride, w, h)
}

func TestViewportAndOpaqueRegionCacheInvalidation(t *testing.T) {
	_, win, tr, _ := newCoreTestWindow(t, 800, 600)
	win.applyViewport()
	win.applyOpaqueRegion()
	opsAfterFirst := tr.wireOps

	// Unchanged calls must emit 0 wire requests.
	win.applyViewport()
	win.applyOpaqueRegion()
	if tr.wireOps != opsAfterFirst {
		t.Fatalf("redundant applyViewport/applyOpaqueRegion emitted %d wire ops, want 0", tr.wireOps-opsAfterFirst)
	}

	// Size change invalidates both caches.
	win.width = 1024
	win.applyViewport()
	win.applyOpaqueRegion()
	if tr.wireOps == opsAfterFirst {
		t.Fatal("size change did not re-emit viewport/opaque region")
	}

	// Hide + remap resets caches so remapped surface re-emits state.
	win.Hide()
	win.configured = false
	opsBeforeRemap := tr.wireOps
	win.completeRemap(false, false)
	if !win.opaqueApplied || tr.wireOps <= opsBeforeRemap {
		t.Fatal("completeRemap did not re-apply opaque region")
	}
}

func attachTestFrameTimer(t *testing.T, be *Backend) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	t.Cleanup(func() {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
	})
	lp, err := wlloop.New(&coreBenchFDTransport{coreBenchTransport: newCoreBenchTransport(), fd: fds[0]}, nil)
	if err != nil {
		t.Fatalf("wlloop.New: %v", err)
	}
	t.Cleanup(lp.Close)
	tmr, err := lp.AddTimer(be.onFrameTimerTick)
	if err != nil {
		t.Fatalf("AddTimer: %v", err)
	}
	be.loop = lp
	be.frameTimer = tmr
}

func TestFrameTimerCoalescingAndReentrantArm(t *testing.T) {
	be, win, _, _ := newCoreTestWindow(t, 640, 480)
	attachTestFrameTimer(t, be)

	rearmed := false
	win.h = &reentrantFrameHandler{onFrame: func() {
		if !rearmed {
			rearmed = true
			win.RequestFrame(driver.FrameImmediate)
		}
	}}

	win.RequestFrame(driver.FrameImmediate)
	if !be.frameTimerArmed {
		t.Fatal("expected frameTimerArmed=true after RequestFrame(FrameImmediate)")
	}
	// Tick clears frameTimerArmed before deliverFrame, so re-entrant RequestFrame re-arms it.
	be.onFrameTimerTick()
	if !rearmed || !be.frameTimerArmed {
		t.Fatalf("re-entrant immediate request did not re-arm timer: rearmed=%v armed=%v", rearmed, be.frameTimerArmed)
	}
	// Second tick without re-requesting leaves frameTimerArmed=false.
	be.onFrameTimerTick()
	if be.frameTimerArmed {
		t.Fatal("expected frameTimerArmed=false after tick with no new requests")
	}
}

type reentrantFrameHandler struct {
	coreBenchWinHandler
	onFrame func()
}

func (h *reentrantFrameHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind == driver.SurfaceFrame && h.onFrame != nil {
		h.onFrame()
	}
	return driver.OutcomeHandled
}

func TestLocaleRegionCacheRespectsEnvChange(t *testing.T) {
	ctrl := appController{}
	t.Setenv("LC_ALL", "")
	t.Setenv("LANG", "C.UTF-8")
	t.Setenv("LC_TIME", "C.UTF-8")
	r1 := ctrl.Region()
	r2 := ctrl.Region()
	if r1 != r2 || r1.Locale != "C.UTF-8" || r1.HourCycle != 24 {
		t.Fatalf("cached Region mismatch: r1=%+v r2=%+v", r1, r2)
	}
	t.Setenv("LC_TIME", "xx_YY.UTF-8")
	r3 := ctrl.Region()
	if r3.Locale != "xx_YY.UTF-8" || r3.HourCycle != 0 || r3.FirstWeekday != -1 {
		t.Fatalf("Region cache did not invalidate on LC_TIME change: %+v", r3)
	}
}

func TestPresentNotifierWaylandPacingLifecycle(t *testing.T) {
	be, win, tr, _ := newCoreTestWindow(t, 640, 480)
	attachTestFrameTimer(t, be)

	var gotEvents []driver.SurfaceEvent
	win.h = &captureFrameHandler{onEv: func(ev driver.SurfaceEvent) {
		if ev.Kind == driver.SurfaceFrame {
			gotEvents = append(gotEvents, ev)
		}
	}}

	// 1. WillPresent flushes deferred viewport/opaque/geometry state and arms
	//    wl_surface.frame without an extra wl_surface.commit; DidPresent(false)
	//    cancels the newly armed callback AND resets applied state so the next
	//    present reconciles cleanly.
	commitsBefore := tr.commits
	win.WillPresent()
	if !win.vulkanPresent || win.frameCallback.IsZero() {
		t.Fatalf("WillPresent did not arm frame callback: vulkanPresent=%v cbZero=%v", win.vulkanPresent, win.frameCallback.IsZero())
	}
	if tr.commits != commitsBefore {
		t.Fatalf("WillPresent emitted %d wl_surface.commit ops, want 0", tr.commits-commitsBefore)
	}
	if !win.viewportApplied || !win.opaqueApplied || !win.geomApplied {
		t.Fatalf("WillPresent did not flush surface state: vp=%v opaque=%v geom=%v",
			win.viewportApplied, win.opaqueApplied, win.geomApplied)
	}
	win.DidPresent(false)
	if !win.frameCallback.IsZero() {
		t.Fatal("DidPresent(false) did not cancel newly armed frame callback")
	}
	if win.viewportApplied || win.opaqueApplied || win.geomApplied || !win.failedPresentPending {
		t.Fatalf("DidPresent(false) did not reset applied caches: vp=%v opaque=%v geom=%v failed=%v",
			win.viewportApplied, win.opaqueApplied, win.geomApplied, win.failedPresentPending)
	}
	// Bare commits (such as SetInputRegion) must be suppressed while a failed present is pending.
	commitsBefore = tr.commits
	win.SetInputRegion([]driver.Rect{{X: 0, Y: 0, Width: 10, Height: 10}})
	if tr.commits != commitsBefore {
		t.Fatalf("SetInputRegion committed while failedPresentPending=true: delta=%d", tr.commits-commitsBefore)
	}

	// 2. Idle wakeup for a Vulkan-presented window uses frameTimer with Paced=true
	//    instead of issuing an empty wl_surface.commit and waiting a full refresh.
	opsBefore := tr.wireOps
	win.RequestFrame(driver.FramePaced)
	if !be.frameTimerArmed || tr.wireOps != opsBefore {
		t.Fatalf("idle Vulkan wakeup: timerArmed=%v wireDelta=%d, want true, 0", be.frameTimerArmed, tr.wireOps-opsBefore)
	}
	be.onFrameTimerTick()
	if len(gotEvents) != 1 || !gotEvents[0].Paced {
		t.Fatalf("idle Vulkan wakeup events = %+v, want 1 Paced=true SurfaceFrame", gotEvents)
	}

	// 3. Committed present keeps wl_surface.frame armed and reconciles applied state;
	//    RequestFrame while armed emits zero wire ops and waits for compositor wl_callback.done.
	win.WillPresent()
	win.DidPresent(true)
	if win.failedPresentPending || !win.viewportApplied || !win.opaqueApplied || !win.geomApplied {
		t.Fatalf("DidPresent(true) state mismatch: failed=%v vp=%v opaque=%v geom=%v",
			win.failedPresentPending, win.viewportApplied, win.opaqueApplied, win.geomApplied)
	}
	opsBefore = tr.wireOps
	win.RequestFrame(driver.FramePaced)
	if be.frameTimerArmed || tr.wireOps != opsBefore {
		t.Fatalf("RequestFrame while armed: timerArmed=%v wireDelta=%d, want false, 0", be.frameTimerArmed, tr.wireOps-opsBefore)
	}
	tr.fireFrameCallback()
	if len(gotEvents) != 2 || !gotEvents[1].Paced || !win.frameCallback.IsZero() {
		t.Fatalf("after wl_callback.done: events=%+v cbZero=%v", gotEvents, win.frameCallback.IsZero())
	}

	// Steady-state WillPresent (no geometry/scale/opaque changes) emits only wl_surface.frame (1 wire op, 0 commits).
	opsBefore = tr.wireOps
	commitsBefore = tr.commits
	win.WillPresent()
	if tr.wireOps-opsBefore != 1 || tr.commits != commitsBefore {
		t.Fatalf("steady-state WillPresent: wireDelta=%d commitDelta=%d, want 1, 0",
			tr.wireOps-opsBefore, tr.commits-commitsBefore)
	}
	win.DidPresent(true)
	tr.fireFrameCallback()

	// 4. Falling back to software SHM clears vulkanPresent and mirrors Vulkan pacing:
	//    presentShm arms wl_surface.frame atomically on commit, RequestFrame while armed
	//    emits zero wire ops, and idle RequestFrame(FramePaced) wakes via frameTimer with
	//    Paced=true and zero bare wl_surface.commit ops.
	pix := make([]byte, 16*16*4)
	win.PresentDamage(pix, 16*4, 16, 16, nil)
	if win.vulkanPresent {
		t.Fatal("PresentDamage did not clear vulkanPresent")
	}
	if win.frameCallback.IsZero() {
		t.Fatal("PresentDamage did not arm wl_surface.frame atomically on commit")
	}
	opsBefore = tr.wireOps
	win.RequestFrame(driver.FramePaced)
	if be.frameTimerArmed || tr.wireOps != opsBefore {
		t.Fatalf("software RequestFrame while armed: timerArmed=%v wireDelta=%d, want false, 0",
			be.frameTimerArmed, tr.wireOps-opsBefore)
	}
	tr.fireFrameCallback()
	if len(gotEvents) != 3 || !gotEvents[2].Paced || !win.frameCallback.IsZero() {
		t.Fatalf("software wl_callback.done: events=%+v cbZero=%v", gotEvents, win.frameCallback.IsZero())
	}
	// Idle software wakeup uses frameTimer with Paced=true and zero bare commits.
	opsBefore = tr.wireOps
	commitsBefore = tr.commits
	win.RequestFrame(driver.FramePaced)
	if !be.frameTimerArmed || tr.wireOps != opsBefore || tr.commits != commitsBefore {
		t.Fatalf("idle software wakeup: timerArmed=%v wireDelta=%d commitDelta=%d, want true, 0, 0",
			be.frameTimerArmed, tr.wireOps-opsBefore, tr.commits-commitsBefore)
	}
	be.onFrameTimerTick()
	if len(gotEvents) != 4 || !gotEvents[3].Paced {
		t.Fatalf("idle software wakeup events = %+v, want 4th Paced=true SurfaceFrame", gotEvents)
	}
}

type captureFrameHandler struct {
	coreBenchWinHandler
	onEv func(driver.SurfaceEvent)
}

func (h *captureFrameHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if h.onEv != nil {
		h.onEv(ev)
	}
	return driver.OutcomeHandled
}
