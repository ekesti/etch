//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"errors"
	"fmt"
	"image"
	"math"
	"time"

	"ekesti.dev/wlx"
	"ekesti.dev/wlx/proto/core"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	wlshm "ekesti.dev/wlx/shm"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

const (
	shmRingSlots        = 4
	shmHistorySize      = 8 // power of 2; tracks damage across up to 8 frames
	shmMaxInlineRects   = 8
	shmFullCopyPctNum   = 6 // fall back to full copy when dirty area >= 60% of frame
	shmFullCopyPctDen   = 10
	immediateFrameDelay = time.Microsecond
)

// shmFrameRecord stores the clamped dirty rectangles committed on one frame.
type shmFrameRecord struct {
	seq       uint64
	fullDirty bool
	count     int
	rects     [shmMaxInlineRects]image.Rectangle
}

type shmBufAge struct {
	buf *wlshm.Buffer
	seq uint64
}

// shmTracker tracks per-buffer age and recent frame damage rects inline
// (zero heap allocations) so partial-damage presents only copy changed regions
// into recycled SHM ring slots instead of copying the entire framebuffer.
type shmTracker struct {
	seq     uint64
	width   int
	height  int
	opaque  bool
	bufAges [shmRingSlots]shmBufAge
	history [shmHistorySize]shmFrameRecord
}

func (t *shmTracker) reset() {
	*t = shmTracker{}
}

func (t *shmTracker) bufSeq(buf *wlshm.Buffer) uint64 {
	for i := range t.bufAges {
		if t.bufAges[i].buf == buf {
			return t.bufAges[i].seq
		}
	}
	return 0
}

func (t *shmTracker) setBufSeq(buf *wlshm.Buffer, seq uint64) {
	oldest := 0
	for i := range t.bufAges {
		if t.bufAges[i].buf == buf {
			t.bufAges[i].seq = seq
			return
		}
		if t.bufAges[i].buf == nil {
			t.bufAges[i] = shmBufAge{buf: buf, seq: seq}
			return
		}
		if t.bufAges[i].seq < t.bufAges[oldest].seq {
			oldest = i
		}
	}
	t.bufAges[oldest] = shmBufAge{buf: buf, seq: seq}
}

func (t *shmTracker) recordFrame(width, height int, opaque bool, damage []image.Rectangle) uint64 {
	if width != t.width || height != t.height || opaque != t.opaque {
		t.reset()
		t.width = width
		t.height = height
		t.opaque = opaque
	}
	t.seq++
	rec := &t.history[t.seq&(shmHistorySize-1)]
	rec.seq = t.seq
	if len(damage) == 0 {
		rec.fullDirty = true
		rec.count = 0
		return t.seq
	}
	bounds := image.Rect(0, 0, width, height)
	rec.fullDirty = false
	n := 0
	var union image.Rectangle
	overflow := false
	for _, r := range damage {
		r = r.Intersect(bounds)
		if r.Empty() {
			continue
		}
		if overflow {
			union = union.Union(r)
			continue
		}
		if n < shmMaxInlineRects {
			rec.rects[n] = r
			n++
			if n == 1 {
				union = r
			} else {
				union = union.Union(r)
			}
		} else {
			overflow = true
			union = union.Union(r)
		}
	}
	if overflow {
		rec.rects[0] = union
		rec.count = 1
	} else {
		rec.count = n
	}
	return t.seq
}

// --- driver.RenderHost & driver.DamageHost ---

func (w *window) Caps() driver.HostCaps {
	return driver.CapDisplayLink | driver.CapNativeDamage | driver.CapImmediateFrames
}

func (w *window) Native() driver.SurfaceNative {
	if w.closed || w.surface.IsZero() {
		return driver.SurfaceNative{}
	}
	var rawDisp, rawSurf uintptr
	if nh, ok := w.b.conn.(wlx.NativeHandles); ok {
		rawDisp = nh.RawDisplay()
		rawSurf = nh.RawSurface(w.surface.Object)
	}
	return driver.SurfaceNative{
		Composed:       w.opts != nil && (w.opts.Transparent || w.opts.Flyout != nil),
		WaylandDisplay: rawDisp,
		WaylandSurface: rawSurf,
	}
}

func (w *window) Size() (width, height, scale float64) {
	return float64(w.width), float64(w.height), w.scale
}

func (w *window) RefreshRate() float64 {
	if !w.refreshValid {
		w.updateRefreshRate()
	}
	return w.refreshHz
}

func (w *window) updateRefreshRate() {
	var rr float64
	if w.b.outputs != nil {
		rr = w.b.outputs.MaxRefreshHz(w.outputs)
	}
	w.refreshHz = rr
	if rr > 0 {
		w.refreshPeriod = time.Duration(float64(time.Second) / rr)
	} else {
		w.refreshPeriod = 0
	}
	w.refreshValid = true
}

func (w *window) Occluded() bool                  { return !w.visible || w.minimized || w.suspended }
func (*window) WideGamut() bool                   { return false }
func (*window) ShowsMaterial() bool               { return false }
func (*window) SetFrameRate(float64)              {}
func (*window) SetResidency(driver.ResidencyTier) {}
func (*window) SetBackground(driver.Color)        {}
func (w *window) FirstFrame() {
	if w.visible && w.configured {
		w.firstFrameDone = true
		w.unmapped = false
		if !w.bufferCommitted {
			w.bufferCommitted = true
			w.committedW = w.width
			w.committedH = w.height
			w.committedScale = w.scale
		}
	}
}

// --- Frame pacing ---

// canDeliverFrame reports whether it is legal under xdg-shell/layer-shell to
// drive a frame for w. Already-mapped windows unmap on Hide(); attaching or
// presenting while hidden/unconfigured triggers fatal xdg_surface error 3, and
// committing a non-null buffer while !w.visible would map a hidden window
// before Show().
func (w *window) canDeliverFrame() bool {
	return !w.closed && w.configured && w.visible
}

var (
	_ driver.PresentNotifier = (*window)(nil)
	_ driver.IdleTimerHost   = (*window)(nil)
)

// ScheduleIdleTimer schedules fn once on the Wayland epoll main loop via timerfd.
func (w *window) ScheduleIdleTimer(delay time.Duration, fn func()) {
	if w == nil || w.closed || fn == nil || w.b == nil || w.b.loop == nil {
		w.CancelIdleTimer()
		return
	}
	if delay <= 0 {
		delay = time.Millisecond
	}
	if w.idleTimer == nil {
		tmr, err := w.b.loop.AddTimer(w.onIdleTimerTick)
		if err != nil {
			w.idleTimerFn = nil
			return
		}
		w.idleTimer = tmr
	}
	w.idleTimerFn = fn
	w.idleTimer.ArmOnce(delay)
}

// CancelIdleTimer disarms any pending idle residency timer on w.
func (w *window) CancelIdleTimer() {
	if w == nil {
		return
	}
	w.idleTimerFn = nil
	if w.idleTimer != nil {
		w.idleTimer.Disarm()
	}
}

func (w *window) onIdleTimerTick() {
	if w == nil || w.closed {
		return
	}
	fn := w.idleTimerFn
	w.idleTimerFn = nil
	if fn != nil {
		fn()
	}
}

func (w *window) scheduleImmediateFrame(paced bool) {
	if !w.frameImmediate {
		w.framePacedWake = paced
	} else if !paced {
		w.framePacedWake = false
	}
	w.frameImmediate = true
	if w.b.frameTimer != nil && !w.b.frameTimerArmed {
		w.b.frameTimerArmed = true
		w.b.frameTimer.ArmOnce(immediateFrameDelay)
	}
}

func (w *window) RequestFrame(urgency driver.FrameUrgency) {
	if w.closed {
		return
	}
	w.frameRequested = true
	if !w.canDeliverFrame() {
		// Hold the request until Show() -> ack_configure completes.
		return
	}
	if urgency == driver.FrameImmediate {
		if w.vulkanPresent && !driver.PacingUncapped && w.firstFrameDone && !w.unmapped && !w.Occluded() && !w.frameCallback.IsZero() {
			return
		}
		w.scheduleImmediateFrame(false)
		return
	}
	w.armFrameCallback()
}

// WillPresent flushes deferred buffer-coupled surface state (viewport/scale,
// opaque region, window geometry) and arms a Wayland wl_surface.frame callback
// right before Vulkan's vkQueuePresentKHR commits the surface so all state
// updates attach atomically to the presented frame without an extra empty
// wl_surface.commit.
func (w *window) WillPresent() {
	w.vulkanPresent = true
	w.armedThisPresent = false
	w.pendingVulkanPresent = false
	if w.closed || w.surface.IsZero() || !w.canDeliverFrame() {
		return
	}
	w.flushSurfaceStateForPresent(0, 0)
	w.pendingPresentW = w.width
	w.pendingPresentH = w.height
	w.pendingPresentS = w.scale
	w.pendingVulkanPresent = true
	if driver.PacingUncapped || !w.frameCallback.IsZero() {
		return
	}
	cb, err := w.surface.Frame()
	if err != nil {
		return
	}
	if w.frameHandler == nil {
		w.frameHandler = w.onFrameCallbackEvent
	}
	w.frameCallback = cb
	cb.SetHandler(w.frameHandler)
	w.armedThisPresent = true
}

// DidPresent reconciles surface state after Vulkan's present attempt. On
// failure it cancels any newly armed frame callback and invalidates applied
// viewport/opaque/geometry caches so the next present re-emits them cleanly.
func (w *window) DidPresent(committed bool) {
	if committed {
		if w.pendingVulkanPresent {
			w.bufferCommitted = true
			w.firstFrameDone = true
			w.unmapped = false
			w.failedPresentPending = false
			w.committedW = w.pendingPresentW
			w.committedH = w.pendingPresentH
			w.committedScale = w.pendingPresentS
		}
	} else {
		if w.armedThisPresent {
			cancelCallback(&w.frameCallback)
		}
		if w.pendingVulkanPresent {
			w.failedPresentPending = true
			w.invalidateAppliedSurfaceState()
		}
	}
	w.armedThisPresent = false
	w.pendingVulkanPresent = false
}

func (w *window) FrameNow() {
	if w.closed || !w.frameDeferred {
		return
	}
	w.frameDeferred = false
	w.frameRequested = true
	w.deliverFrame(false)
}

func (w *window) onFrameCallbackEvent(opcode uint16, _ []wlx.Arg) {
	if opcode != 0 { // wl_callback.done
		return
	}
	cb := w.frameCallback
	w.frameCallback = core.Callback{}
	cb.DestroyProxy()
	w.deliverFrame(true)
}

func (w *window) armFrameCallback() {
	if w.surface.IsZero() || !w.canDeliverFrame() {
		return
	}
	// On Wayland, wl_surface.frame never fires for an unmapped/bufferless surface
	// (initial map before FirstFrame, or remap after Hide()). Drive those frames
	// with the loop timer so the surface attaches a buffer and maps immediately.
	if driver.PacingUncapped || !w.firstFrameDone || w.unmapped {
		w.scheduleImmediateFrame(false)
		return
	}
	if !w.frameCallback.IsZero() {
		return
	}
	// Both Vulkan (via WillPresent) and software SHM (via presentShm) arm
	// wl_surface.frame atomically on the actual buffer-attach commit, so an
	// idle wakeup schedules via frameTimer instead of issuing a bare
	// wl_surface.commit (which would stall a refresh cycle or commit pending
	// geometry/scale state against a stale buffer).
	w.scheduleImmediateFrame(true)
}

func (w *window) deliverFrame(paced bool) {
	if !w.frameRequested || w.h == nil || !w.canDeliverFrame() {
		return
	}
	w.frameRequested = false
	w.frameImmediate = false
	w.framePacedWake = false
	if w.visible {
		w.unmapped = false
	}
	if !w.refreshValid {
		w.updateRefreshRate()
	}
	ts := driver.MonotonicNow()
	period := w.refreshPeriod
	var targetPresent time.Duration
	if period > 0 {
		targetPresent = ts + period
	}
	out := w.h.SurfaceEvent(driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         paced,
		Timestamp:     ts,
		TargetPresent: targetPresent,
		RefreshPeriod: period,
	})
	w.frameDeferred = out == driver.OutcomeDeferred
}

// --- Software wl_shm presentation ---

func (w *window) clearPendingShm() {
	w.hasPendingShm = false
}

func (w *window) dropPendingShm() {
	w.hasPendingShm = false
	w.pendingShm = nil
}

func (w *window) PresentPixels(pix []byte, stride, width, height int) {
	w.PresentDamage(pix, stride, width, height, nil)
}

func validateShmBuffer(pix []byte, stride, width, height int) (int, error) {
	if width <= 0 || height <= 0 || width > math.MaxInt32 || height > math.MaxInt32 {
		return 0, fmt.Errorf("wlx/shm: invalid dimensions %dx%d", width, height)
	}
	rowBytes64 := int64(width) * 4
	if rowBytes64 > math.MaxInt32 || int64(stride) < rowBytes64 {
		return 0, fmt.Errorf("wlx/shm: stride %d smaller than row width %d", stride, rowBytes64)
	}
	rowBytes := int(rowBytes64)
	if height > 1 && stride > (math.MaxInt-rowBytes)/(height-1) {
		return 0, fmt.Errorf("wlx/shm: stride %d overflows buffer size for height %d", stride, height)
	}
	if len(pix) < (height-1)*stride+rowBytes {
		return 0, fmt.Errorf("wlx/shm: pixel buffer len %d smaller than required", len(pix))
	}
	return rowBytes, nil
}

func (w *window) PresentDamage(pix []byte, stride, width, height int, damage []image.Rectangle) {
	if w.closed || !w.configured || w.surface.IsZero() || w.b.wl.Shm.IsZero() || width <= 0 || height <= 0 {
		return
	}
	if _, err := validateShmBuffer(pix, stride, width, height); err != nil {
		return
	}
	w.vulkanPresent = false
	var mergeBuf [shmMaxInlineRects * 2]image.Rectangle
	effDamage := w.mergePendingDamage(width, height, damage, mergeBuf[:0])
	if !w.visible {
		// Retain the latest software frame offscreen until Show(); attaching a
		// non-null buffer while hidden maps the Wayland surface prematurely.
		w.pendingShm = w.pendingShm.store(pix, stride, width, height, w.opaque, effDamage, int32(w.width), int32(w.height), w.scale)
		w.hasPendingShm = true
		return
	}
	if w.shm == nil {
		w.shm = wlshm.NewRing(w.b.wl.Shm, shmRingSlots)
		w.shm.SetOnRelease(w.flushPendingShm)
	}
	err := w.presentShm(pix, stride, width, height, w.opaque, effDamage)
	if errors.Is(err, wlshm.ErrBusy) {
		w.pendingShm = w.pendingShm.store(pix, stride, width, height, w.opaque, effDamage, int32(w.width), int32(w.height), w.scale)
		w.hasPendingShm = true
		return
	}
	w.clearPendingShm()
	w.b.flush()
}

func (w *window) mergePendingDamage(width, height int, damage, scratch []image.Rectangle) []image.Rectangle {
	if !w.hasPendingShm || w.pendingShm == nil {
		return damage
	}
	if w.pendingShm.fullDirty || len(damage) == 0 || w.pendingShm.width != width || w.pendingShm.height != height {
		return nil
	}
	need := len(w.pendingShm.damage) + len(damage)
	if need <= cap(scratch) {
		out := append(scratch[:0], w.pendingShm.damage...)
		return append(out, damage...)
	}
	out := make([]image.Rectangle, 0, need)
	out = append(out, w.pendingShm.damage...)
	return append(out, damage...)
}

func (w *window) flushPendingShm() {
	if !w.hasPendingShm || w.pendingShm == nil || w.closed || !w.configured || !w.visible || w.surface.IsZero() || w.b.wl.Shm.IsZero() {
		return
	}
	p := w.pendingShm
	// Discard stale frames queued before a window resize or scale change so we
	// never attach an old buffer size under a new viewport/buffer_scale.
	if p.logW != int32(w.width) || p.logH != int32(w.height) || p.scale != w.scale {
		w.dropPendingShm()
		return
	}
	if w.shm == nil {
		w.shm = wlshm.NewRing(w.b.wl.Shm, shmRingSlots)
		w.shm.SetOnRelease(w.flushPendingShm)
	}
	var dmg []image.Rectangle
	if !p.fullDirty {
		dmg = p.damage
	}
	w.clearPendingShm()
	if err := w.presentShm(p.pix, p.width*4, p.width, p.height, p.opaque, dmg); err == nil {
		w.b.flush()
	} else if errors.Is(err, wlshm.ErrBusy) {
		w.hasPendingShm = true
	}
}

func (w *window) presentShm(pix []byte, stride, width, height int, opaque bool, damage []image.Rectangle) error {
	rowBytes, err := validateShmBuffer(pix, stride, width, height)
	if err != nil {
		return err
	}

	format := uint32(core.ShmFormatArgb8888)
	if opaque {
		format = core.ShmFormatXrgb8888
	}
	buf, err := w.shm.Acquire(int32(width), int32(height), format)
	if err != nil {
		return err
	}
	if buf == nil {
		return wlshm.ErrBusy
	}

	curSeq := w.shmState.recordFrame(width, height, opaque, damage)
	lastSeq := w.shmState.bufSeq(buf)
	dst := buf.Pixels()
	dstStride := int(buf.Stride)

	fullCopy := lastSeq == 0 || curSeq-lastSeq >= shmHistorySize
	var copyRects [shmMaxInlineRects * 2]image.Rectangle
	nRects := 0
	if !fullCopy {
		var dirtyArea int64
		for s := lastSeq + 1; s <= curSeq; s++ {
			rec := &w.shmState.history[s&(shmHistorySize-1)]
			if rec.seq != s || rec.fullDirty {
				fullCopy = true
				break
			}
			for i := range rec.count {
				r := rec.rects[i]
				dirtyArea += int64(r.Dx()) * int64(r.Dy())
				if nRects < len(copyRects) {
					copyRects[nRects] = r
					nRects++
				} else {
					copyRects[0] = copyRects[0].Union(r)
				}
			}
		}
		if !fullCopy && dirtyArea*shmFullCopyPctDen >= int64(width)*int64(height)*shmFullCopyPctNum {
			fullCopy = true
		}
	}

	if fullCopy {
		copyShmFull(dst, dstStride, pix, stride, rowBytes, height)
	} else {
		copyShmRects(dst, dstStride, pix, stride, rowBytes, width, copyRects[:nRects])
	}

	w.flushSurfaceStateForPresent(width, height)
	_ = w.surface.Attach(buf.WL, 0, 0)
	if w.surface.Version() >= 4 {
		if len(damage) == 0 {
			_ = w.surface.DamageBuffer(0, 0, int32(width), int32(height))
		} else {
			for _, rect := range damage {
				if rect.Empty() {
					continue
				}
				_ = w.surface.DamageBuffer(int32(rect.Min.X), int32(rect.Min.Y), int32(rect.Dx()), int32(rect.Dy()))
			}
		}
	} else {
		_ = w.surface.Damage(0, 0, math.MaxInt32, math.MaxInt32)
	}
	armedFrame := false
	if !driver.PacingUncapped && w.frameCallback.IsZero() {
		if cb, cbErr := w.surface.Frame(); cbErr == nil {
			if w.frameHandler == nil {
				w.frameHandler = w.onFrameCallbackEvent
			}
			w.frameCallback = cb
			cb.SetHandler(w.frameHandler)
			armedFrame = true
		}
	}
	w.shm.MarkCommitted(buf)
	if err := w.surface.Commit(); err != nil {
		w.shm.Cancel(buf)
		w.shmState.reset()
		if armedFrame {
			cancelCallback(&w.frameCallback)
		}
		w.failedPresentPending = true
		w.invalidateAppliedSurfaceState()
		return err
	}
	w.unmapped = false
	w.firstFrameDone = true
	w.bufferCommitted = true
	w.failedPresentPending = false
	if !w.viewportDirty() {
		w.committedW = w.width
		w.committedH = w.height
		w.committedScale = w.scale
	}
	w.shmState.setBufSeq(buf, curSeq)
	return nil
}

func copyShmFull(dst []byte, dstStride int, pix []byte, stride, rowBytes, height int) {
	if stride == rowBytes && dstStride == rowBytes {
		copy(dst[:rowBytes*height], pix[:rowBytes*height])
		return
	}
	srcOff, dstOff := 0, 0
	for range height {
		copy(dst[dstOff:dstOff+rowBytes], pix[srcOff:srcOff+rowBytes])
		srcOff += stride
		dstOff += dstStride
	}
}

func copyShmRects(dst []byte, dstStride int, pix []byte, stride, rowBytes, width int, rects []image.Rectangle) {
	for _, r := range rects {
		if r.Min.X == 0 && r.Max.X == width && stride == rowBytes && dstStride == rowBytes {
			start := r.Min.Y * rowBytes
			end := r.Max.Y * rowBytes
			copy(dst[start:end], pix[start:end])
			continue
		}
		xOff := r.Min.X * 4
		wBytes := r.Dx() * 4
		srcOff := r.Min.Y*stride + xOff
		dstOff := r.Min.Y*dstStride + xOff
		for y := r.Min.Y; y < r.Max.Y; y++ {
			copy(dst[dstOff:dstOff+wBytes], pix[srcOff:srcOff+wBytes])
			srcOff += stride
			dstOff += dstStride
		}
	}
}

// --- driver.SurfaceInput, accessibility & DnD ---

func (w *window) SetCursor(c driver.Cursor) {
	w.cursor = c
	if w.b.pointerFocus == w && w.resizeEdge == wlxdg.ToplevelResizeEdgeNone {
		w.b.applyCursor(c)
	}
}

func (w *window) SetTextInput(t driver.TextInputState) {
	prev := w.textInputState
	switched := prev.Active && (!t.Active || prev.Client != t.Client || prev.Purpose != t.Purpose || t.NoInputMethod)
	if switched {
		if prev.Client != nil {
			w.clientComposition.Cancel(prev.Client)
		}
		w.clientComposition.Reset()
		w.hasLastIMESurr = false
		if w.b.textInputFocus == w {
			w.b.imeComposing = false
		}
	}
	if switched || (!prev.Active && t.Active) {
		w.textInputGen++
	}
	w.textInputState = t
	if w.b.textInputFocus == w {
		w.b.syncTextInput(w, switched && t.Active && !t.NoInputMethod)
	}
}

func (w *window) UpdateAccessibility(tree *driver.AccessTree) {
	if w.b.atspi != nil && !w.closed {
		w.b.atspi.UpdateTree(w.id, w.title, tree)
	}
}

func (w *window) ApplyAccessibilityDelta(delta *driver.AccessDelta) {
	if w.b.atspi != nil && !w.closed {
		w.b.atspi.ApplyDelta(w.id, w.title, delta)
	}
}

func (w *window) StartDataDrag(req driver.DragRequest) { w.b.clip.startDrag(w, req) }
func (w *window) CancelDataDrag()                      { w.b.clip.cancelDrag(w) }
func (w *window) SetDropFormats(formats []transfer.Format) {
	if len(formats) == 0 {
		w.dropFormats = nil
		return
	}
	w.dropFormats = append([]transfer.Format(nil), formats...)
}
