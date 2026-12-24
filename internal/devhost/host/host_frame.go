package host

import (
	"errors"
	"math"
	"runtime"
	"runtime/debug"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

const maxPooledStageBytes = 2 * 1024 * 1024

func (h *Host) acquireStageBuf(n int) *[]byte {
	if n < 0 {
		n = 0
	}
	if bp, ok := h.stagePool.Get().(*[]byte); ok && bp != nil {
		b := *bp
		if cap(b) >= n {
			*bp = b[:n]
			return bp
		}
	}
	b := make([]byte, n)
	return &b
}

func (h *Host) releaseStageBuf(bp *[]byte) {
	if bp == nil || cap(*bp) > maxPooledStageBytes {
		return
	}
	*bp = (*bp)[:0]
	h.stagePool.Put(bp)
}

func (h *Host) stageFrameBytes(ready proto.FrameReady, inline []byte) (*[]byte, bool) {
	if ready.Slot >= 0 {
		h.shmMu.RLock()
		shm := h.shm
		if shm == nil || int(ready.Slot) >= 2 || int(ready.ByteLen) > shm.SlotSize() {
			h.shmMu.RUnlock()
			return nil, false
		}
		buf := h.acquireStageBuf(int(ready.ByteLen))
		copy(*buf, shm.SlotBytes(int(ready.Slot))[:ready.ByteLen])
		h.shmMu.RUnlock()
		return buf, true
	}
	if uint32(len(inline)) < ready.ByteLen {
		return nil, false
	}
	buf := h.acquireStageBuf(int(ready.ByteLen))
	copy(*buf, inline[:ready.ByteLen])
	return buf, true
}

func (h *Host) wakeDrawableForPrimary() {
	if h == nil || h.closedOrQuitting() || !h.frameNowPosted.CompareAndSwap(false, true) {
		return
	}
	h.postMain(func() {
		h.frameNowPosted.Store(false)
		if h.closedOrQuitting() {
			return
		}
		if win := h.primaryWindowOnMain(); win != nil {
			if surf := win.Surface(); surf != nil {
				surf.FrameNow()
			}
		}
	})
}

// handleFrameAsync stages SHM/inline frame bytes on the network reader goroutine
// and dispatches decode + GPU render strictly onto the OS main thread. FrameAck is
// always sent after Host's renderer completes Present() so Process B is paced 1:1
// to VSync-paced swapchains (preventing multi-frame D3D12/Vulkan/Metal queue pileup)
// and receives the exact next-slot BufferAge for partial-damage preservation.
func (h *Host) handleFrameAsync(cc *clientConn, ready proto.FrameReady, inline []byte) {
	if !h.isClientActive(cc) {
		return
	}
	if ready.WinID <= 1 {
		h.primaryFrameForwardedNS.Store(0)
		h.cancelDeferredRetryTimer()
	}
	stagedBuf, stagedOK := h.stageFrameBytes(ready, inline)
	if !stagedOK {
		queueWait := computeFrameQueueWaitNS(cc, ready.SubmitNS, int64(driver.MonotonicNow()))
		h.renderErrors.Add(1)
		h.sendFrameAck(cc, proto.FrameAck{
			WinID:       ready.WinID,
			FrameSeq:    ready.FrameSeq,
			Contended:   true,
			HostQueueNS: queueWait,
		})
		return
	}

	if ready.WinID > 1 {
		h.postMain(func() {
			defer h.releaseStageBuf(stagedBuf)
			queueWait := computeFrameQueueWaitNS(cc, ready.SubmitNS, int64(driver.MonotonicNow()))
			ack, ok := h.processChildFrameOnMain(cc, ready, *stagedBuf, queueWait)
			if !ok {
				ack.WinID = ready.WinID
				ack.FrameSeq = ready.FrameSeq
				ack.Contended = true
			}
			h.sendFrameAck(cc, ack)
		})
		return
	}

	h.pendingFrames.Add(1)
	h.postMain(func() {
		defer h.releaseStageBuf(stagedBuf)
		queueWait := computeFrameQueueWaitNS(cc, ready.SubmitNS, int64(driver.MonotonicNow()))
		ack, ok := h.processStagedFrameOnMain(cc, ready, *stagedBuf, queueWait)
		if !ok {
			ack.WinID = ready.WinID
			ack.FrameSeq = ready.FrameSeq
			ack.Contended = true
		}
		h.sendFrameAck(cc, ack)
		if h.pendingFrames.Add(-1) == 0 && h.deferredFrameRetry.Swap(false) && !h.closedOrQuitting() {
			if win := h.primaryWindowOnMain(); win != nil {
				if surf := win.Surface(); surf != nil {
					surf.RequestFrame(driver.FramePaced)
				}
			}
		}
	})
}

func computeFrameQueueWaitNS(cc *clientConn, submitNS, hostRecvNS int64) int64 {
	if submitNS <= 0 {
		return 0
	}
	if cc != nil && cc.hasClockOffset.Load() {
		offset := cc.clockOffsetNS.Load()
		submitHostNS := submitNS + offset
		if hostRecvNS < submitHostNS {
			// Frame arrived faster than initial handshake RTT bias; tighten offset floor.
			cc.clockOffsetNS.Store(hostRecvNS - submitNS)
			return 0
		}
		return hostRecvNS - submitHostNS
	}
	if hostRecvNS > submitNS {
		return hostRecvNS - submitNS
	}
	return 0
}

// handleFrame synchronously stages and executes a frame on the main thread (used by unit tests).
func (h *Host) handleFrame(ready proto.FrameReady, inline []byte) (proto.FrameAck, bool) {
	tRecv := driver.MonotonicNow()
	queueWait := int64(0)
	if ready.SubmitNS > 0 && int64(tRecv) > ready.SubmitNS {
		queueWait = int64(tRecv) - ready.SubmitNS
	}
	stagedBuf, ok := h.stageFrameBytes(ready, inline)
	if !ok {
		return proto.FrameAck{}, false
	}
	defer h.releaseStageBuf(stagedBuf)
	type syncRes struct {
		ack proto.FrameAck
		ok  bool
	}
	res, ran := runOnMainResult(h, func() syncRes {
		if ready.WinID > 1 {
			ack, ok := h.processChildFrameOnMain(nil, ready, *stagedBuf, queueWait)
			return syncRes{ack: ack, ok: ok}
		}
		ack, ok := h.processStagedFrameOnMain(nil, ready, *stagedBuf, queueWait)
		return syncRes{ack: ack, ok: ok}
	})
	if !ran {
		return proto.FrameAck{}, false
	}
	return res.ack, res.ok
}

func (h *Host) sendFrameAck(cc *clientConn, ack proto.FrameAck) {
	if cc == nil || cc.closed.Load() {
		return
	}
	var buf [proto.FrameAckBytes]byte
	raw := proto.AppendFrameAck(buf[:0], ack)
	_ = cc.sendMsg(proto.MsgFrameAck, raw)
}

func (h *Host) processStagedFrameOnMain(cc *clientConn, ready proto.FrameReady, rawBytes []byte, queueWait int64) (proto.FrameAck, bool) {
	if !h.isClientActive(cc) {
		return proto.FrameAck{Contended: true}, false
	}

	isFullReset := (proto.FrameFlags2(ready.Flags) & proto.FrameFlagFullReset) != 0
	isClientSwap := cc != nil && cc.gen != 0 && h.lastRenderedClientGen != 0 && h.lastRenderedClientGen != cc.gen
	if isClientSwap || h.needReset.CompareAndSwap(true, false) || (isFullReset && h.hasAppFrame.Load() && cc != nil && !cc.hadFrame.Load()) {
		h.resetAppStateForNewClientOnMain(true)
	} else if isFullReset && h.hasAppFrame.Load() {
		h.resetAppStateForNewClientOnMain(false)
	}

	tDec0 := driver.MonotonicNow()
	if err := proto.DecodeETCHFRM2Into(rawBytes, &h.curPkt); err != nil {
		h.renderErrors.Add(1)
		return proto.FrameAck{Contended: true}, false
	}
	if cc != nil {
		cc.hadFrame.Store(true)
		if cc.gen != 0 {
			h.lastRenderedClientGen = cc.gen
		}
	}
	h.hasPkt = true
	h.curPktClientBufAge = h.curPkt.Telemetry.BufferAge
	h.hasAppFrame.Store(true)
	h.clientReqFrame.Store(false)
	h.standbyCreated = false

	proto.ApplyResourcesWithOffset(h.res, h.curPkt.Resources, h.genOffset)
	// Do not retain decoded atlas/image byte slices on h.curPkt across frames.
	h.curPkt.Resources.Reset()
	decodeNS := int64(driver.MonotonicNow() - tDec0)

	// Record resource-stripped frame into bounded .etch-snap ring buffer.
	stripped := proto.StripResourcesETCHFRM2(rawBytes)
	h.recordSnapBytes(stripped)

	if h.hotPatching.CompareAndSwap(true, false) {
		h.diffMu.Lock()
		prevSigs := h.hotPatchPrevSigs
		h.hotPatchPrevSigs = nil
		h.diffMu.Unlock()
		if h.diffEnabled.Load() && len(prevSigs) > 0 {
			boxes := computeSceneDiffBoxes(prevSigs, snapshotSceneSigs(&h.curPkt.Scene))
			h.diffMu.Lock()
			h.diffBoxes = boxes
			h.diffShownUntil = h.nowFn().Add(diffOverlayDuration)
			h.diffMu.Unlock()
			if h.overlay != nil {
				h.overlay.SetDiffBoxes(boxes)
			}
		}
	}

	activeScene := &h.curPkt.Scene
	cullMode := h.curPkt.Telemetry.CullMode
	if h.scrubActive {
		h.sliceSceneForScrub(&h.scrubScene, &h.scrubPkt.Scene, h.scrubMaxItem, h.scrubMaxSpan)
		activeScene = &h.scrubScene
		cullMode = h.scrubPkt.Telemetry.CullMode
	} else {
		if h.forceFullAfterScrub {
			h.forceFullAfterScrub = false
			activeScene.FullPoolDirty = true
			activeScene.DirtyRects = nil
		}
		if h.overlay != nil {
			h.overlay.RecordFrameDamage(activeScene.DirtyRects, float64(activeScene.LayoutWidth), float64(activeScene.LayoutHeight), h.nowFn())
		}
	}

	stats, renderNS, presentNS, bufAge, nextBufAge, rerr := h.renderSceneOnMain(activeScene, cullMode)
	if rerr != nil {
		if !errors.Is(rerr, gpu.ErrFrameSkipped) {
			h.renderErrors.Add(1)
		}
		return proto.FrameAck{
			WinID:         ready.WinID,
			FrameSeq:      ready.FrameSeq,
			Contended:     true,
			HostQueueNS:   queueWait,
			HostDecodeNS:  decodeNS,
			HostRenderNS:  renderNS,
			HostPresentNS: presentNS,
			BufferAge:     nextBufAge,
		}, false
	}

	if h.xray != nil {
		h.xray.maybeCaptureOnMain(&h.curPkt, &h.rdgPlan, h.nowFn().UnixNano())
	}

	ageHits := h.curPkt.Telemetry.BufferAgeHits
	if bufAge > 0 && ageHits == 0 {
		ageHits = h.bufferAgeCount
	}
	h.curPkt.Telemetry.BufferAge = bufAge
	h.curPkt.Telemetry.BufferAgeHits = ageHits
	h.curPkt.Telemetry.CullMode = uint8(h.rdgPlan.CullMode)
	h.curPkt.Telemetry.RDGMode = uint8(h.rdgPlan.Mode)
	h.curPkt.Telemetry.ScratchRTBytes = uint64(h.rdgPlan.ScratchBytesUsed)

	h.lastBufferAge.Store(nextBufAge)
	h.lastPresentNS.Store(presentNS)
	h.lastCullMode.Store(uint32(h.rdgPlan.CullMode))
	h.lastRDGMode.Store(uint32(h.rdgPlan.Mode))
	h.lastScratchBytes.Store(h.rdgPlan.ScratchBytesUsed)

	h.recordProbeFrameOnMain(stats, decodeNS, renderNS, presentNS, bufAge)
	h.recordHostTimingLocked(ready.FrameSeq, queueWait, decodeNS, renderNS, presentNS, bufAge, stats)
	if h.ctlSrv != nil {
		h.ctlSrv.NotifyHostFrame()
	}
	if h.mount != nil {
		h.mount.OnAppFrame()
	}

	ack := proto.FrameAck{
		WinID:           ready.WinID,
		CullMode:        uint8(h.rdgPlan.CullMode),
		RDGMode:         uint8(h.rdgPlan.Mode),
		MemorylessDepth: h.curPkt.Telemetry.MemorylessDepth,
		FrameSeq:        ready.FrameSeq,
		HostQueueNS:     queueWait,
		HostDecodeNS:    decodeNS,
		HostRenderNS:    renderNS,
		HostPresentNS:   presentNS,
		BufferAge:       nextBufAge,
		ScratchRTBytes:  h.rdgPlan.ScratchBytesUsed,
	}
	return ack, true
}

func (h *Host) processChildFrameOnMain(cc *clientConn, ready proto.FrameReady, rawBytes []byte, queueWait int64) (proto.FrameAck, bool) {
	if !h.isClientActive(cc) {
		return proto.FrameAck{WinID: ready.WinID, FrameSeq: ready.FrameSeq, Contended: true}, false
	}
	win := h.wins[ready.WinID]
	if h.cfg.Backend != nil && win == nil {
		return proto.FrameAck{WinID: ready.WinID, FrameSeq: ready.FrameSeq, Contended: true}, false
	}

	tDec0 := driver.MonotonicNow()
	if err := proto.DecodeETCHFRM2Into(rawBytes, &h.childPkt); err != nil {
		h.renderErrors.Add(1)
		return proto.FrameAck{WinID: ready.WinID, FrameSeq: ready.FrameSeq, Contended: true}, false
	}

	sc := &h.childPkt.Scene
	lwF := max(float64(sc.LayoutWidth), 1)
	lhF := max(float64(sc.LayoutHeight), 1)
	scale := posScale(sc.Scale)
	pxW := max(int(math.Round(lwF*float64(scale))), 1)
	pxH := max(int(math.Round(lhF*float64(scale))), 1)

	cr := h.ensureChildRendererOnMain(ready.WinID, win, pxW, pxH, scale)
	if (proto.FrameFlags2(ready.Flags)&proto.FrameFlagFullReset) != 0 && cr.hasFrame {
		if sr, ok := cr.r.(gpu.SessionResetter); ok && sr != nil {
			sr.ResetSession()
		}
		cr.genOffset += 1 << 32
		resetHostResources(cr.res, 0)
	}
	cr.hasFrame = true
	proto.ApplyResourcesWithOffset(cr.res, h.childPkt.Resources, cr.genOffset)
	h.childPkt.Resources.Reset()
	decodeNS := int64(driver.MonotonicNow() - tDec0)
	if pxW != cr.w || pxH != cr.h || scale != cr.scale {
		if rerr := cr.r.Resize(pxW, pxH, scale); errors.Is(rerr, gpu.ErrDeviceLost) {
			h.recoverChildDeviceLostOnMain(ready.WinID, win, pxW, pxH, scale)
			return proto.FrameAck{
				WinID:        ready.WinID,
				FrameSeq:     ready.FrameSeq,
				Contended:    true,
				HostQueueNS:  queueWait,
				HostDecodeNS: decodeNS,
				BufferAge:    0,
			}, false
		}
		cr.w, cr.h, cr.scale = pxW, pxH, scale
	}
	if win != nil && sc.ClearColor[3] >= 0.999 {
		wantBG := clearColorToDriver(sc.ClearColor)
		if !cr.hasBG || cr.lastBG != wantBG {
			if surf := win.Surface(); surf != nil {
				surf.SetBackground(wantBG)
				cr.lastBG = wantBG
				cr.hasBG = true
			}
		}
	}

	tRend0 := driver.MonotonicNow()
	bufAge := cr.r.BufferAge()
	if len(sc.DirtyRects) > 0 && bufAge > 0 && h.childPkt.Telemetry.BufferAge < bufAge {
		sc.DirtyRects = nil
	}
	vp := geom.RectF{W: lwF, H: lhF}
	h.rdg.Compile(sc, cr.r.Caps(), scene.CullMode(h.childPkt.Telemetry.CullMode), vp, &h.childPlan)
	_, rerr := cr.r.Render(sc, &h.childPlan, cr.res)
	renderNS := int64(driver.MonotonicNow() - tRend0)
	if rerr != nil {
		nextAge := bufAge
		if errors.Is(rerr, gpu.ErrDeviceLost) {
			h.recoverChildDeviceLostOnMain(ready.WinID, win, pxW, pxH, scale)
			nextAge = 0
		}
		return proto.FrameAck{
			WinID:        ready.WinID,
			FrameSeq:     ready.FrameSeq,
			Contended:    true,
			HostQueueNS:  queueWait,
			HostDecodeNS: decodeNS,
			HostRenderNS: renderNS,
			BufferAge:    nextAge,
		}, false
	}

	tPres0 := driver.MonotonicNow()
	var presErr error
	if cr.r.Caps().Backend == gpu.BackendSoftware {
		presentedSW := false
		if rr, ok := cr.r.(gpu.ReadbackRenderer); ok && win != nil {
			if surf := win.Surface(); surf != nil {
				need := pxW * pxH * 4
				if cap(h.childPix) < need {
					h.childPix = make([]byte, need)
				}
				h.childPix = h.childPix[:need]
				if st, w, ht, ok := rr.Readback(h.childPix); ok {
					h.childBGRA = swizzleRGBAToBGRA(h.childBGRA, h.childPix, st, w, ht)
					surf.PresentPixels(h.childBGRA, st, w, ht)
					presentedSW = true
				}
			}
		}
		if !presentedSW {
			presErr = cr.r.Present()
		}
	} else {
		presErr = cr.r.Present()
	}
	presentNS := int64(driver.MonotonicNow() - tPres0)
	if errors.Is(presErr, gpu.ErrDeviceLost) {
		h.recoverChildDeviceLostOnMain(ready.WinID, win, pxW, pxH, scale)
		return proto.FrameAck{
			WinID:         ready.WinID,
			FrameSeq:      ready.FrameSeq,
			Contended:     true,
			HostQueueNS:   queueWait,
			HostDecodeNS:  decodeNS,
			HostRenderNS:  renderNS,
			HostPresentNS: presentNS,
			BufferAge:     0,
		}, false
	}
	nextBufAge := postPresentBufferAge(cr.r)

	return proto.FrameAck{
		WinID:          ready.WinID,
		CullMode:       uint8(h.childPlan.CullMode),
		RDGMode:        uint8(h.childPlan.Mode),
		FrameSeq:       ready.FrameSeq,
		HostQueueNS:    queueWait,
		HostDecodeNS:   decodeNS,
		HostRenderNS:   renderNS,
		HostPresentNS:  presentNS,
		BufferAge:      nextBufAge,
		ScratchRTBytes: h.childPlan.ScratchBytesUsed,
	}, true
}

func (h *Host) ensureChildRendererOnMain(winID uint32, win driver.Window, pxW, pxH int, scale float32) *childRendState {
	if cr := h.childRenderers[winID]; cr != nil && cr.r != nil {
		return cr
	}
	if h.childRenderers == nil {
		h.childRenderers = make(map[uint32]*childRendState)
	}
	var surf driver.Surface
	if win != nil {
		surf = win.Surface()
	}
	r := rt.NewHostRenderer(h.cfg.GPUPref, surf, pxW, pxH, scale)
	cr := &childRendState{r: r, res: newHostResources(), w: pxW, h: pxH, scale: scale}
	h.childRenderers[winID] = cr
	return cr
}

func (h *Host) recordSnapBytes(blob []byte) {
	if len(blob) == 0 {
		return
	}
	h.snapMu.Lock()
	defer h.snapMu.Unlock()
	if h.snapMaxBytes > 0 && int64(len(blob)) > h.snapMaxBytes {
		return
	}
	for len(h.snapRing) > 0 && (len(h.snapRing) >= h.snapMax || (h.snapMaxBytes > 0 && h.snapBytes+int64(len(blob)) > h.snapMaxBytes)) {
		h.snapBytes -= int64(len(h.snapRing[0]))
		copy(h.snapRing, h.snapRing[1:])
		h.snapRing[len(h.snapRing)-1] = nil
		h.snapRing = h.snapRing[:len(h.snapRing)-1]
	}
	h.snapRing = append(h.snapRing, blob)
	h.snapBytes += int64(len(blob))
}

func resetHostResources(res gpu.Resources, keepTexID uint16) {
	for _, pa := range []*atlas.PagedAtlas{res.MaskAtlas, res.ShapeAtlas, res.ColorAtlas} {
		if pa == nil {
			continue
		}
		for id := atlas.PageID(0); id < atlas.MaxPages; id++ {
			pa.ReleasePageSnapshot(id)
		}
	}
	if res.Images != nil {
		_, _ = res.Images.TrimTo(0)
	}
	if res.Textures != nil {
		var toDelete []uint16
		res.Textures.ForEach(func(e gpu.TextureEntry) bool {
			if e.ID != 0 && e.ID != keepTexID {
				toDelete = append(toDelete, e.ID)
			}
			return true
		})
		for _, id := range toDelete {
			res.Textures.Delete(id)
		}
	}
}

func (h *Host) resetAppStateForNewClientOnMain(closeTransient bool) {
	if closeTransient {
		h.closeTransientWindowsOnMain()
	}
	if sr, ok := h.renderer.(gpu.SessionResetter); ok && sr != nil {
		sr.ResetSession()
	}
	h.genOffset += 1 << 32
	resetHostResources(h.res, gpu.TextureID(h.overlayTex))
	h.firstSent = false
	h.hasPkt = false
	h.curPktClientBufAge = 0
	h.curPkt.Reset()
	h.compositeScene.Reset()
	h.scrubPkt.Reset()
	h.scrubScene.Reset()
	h.snapMu.Lock()
	h.snapRing = nil
	h.snapBytes = 0
	h.snapMu.Unlock()
	h.bufferAgeCount = 0
	h.lastBufferAge.Store(0)
	h.lastCompAppItems = 0
	h.lastCompAppTransforms = 0
	h.lastCompOverlayID = 0
	h.lastCompScale = 0
	h.compFullPoolFrames = 0
	h.lastRenderedPoolEpoch = 0
	h.lastRenderedComposite = false
	h.hasSurfaceBG = false
	h.lastSurfaceBG = driver.Color{}
	for i := range h.ovBoundsRing {
		h.ovBoundsRing[i] = h.ovBoundsRing[i][:0]
	}
	h.ovBoundsCursor = 0
	h.unrenderedOverwrites.Store(0)
	h.drawableDeferrals.Store(0)
	h.renderErrors.Store(0)
	h.deferredFrameRetry.Store(false)
	h.primaryFrameForwardedNS.Store(0)
	h.lastSeenJankTotal.Store(0)
	h.lastSeenJankSeq.Store(0)
	h.clearAllWinTextInput()

	h.timingMu.Lock()
	h.timingHead = 0
	h.timingCount = 0
	h.timingRing = [hostTimingRingCap]ctl.HostFrameTiming{}
	h.timingMu.Unlock()

	if h.xray != nil {
		h.xray.resetForReload()
	}
	h.scrubActive = false
	h.scrubCaptureID = 0
	h.scrubMaxItem = -1
	h.scrubMaxSpan = -1
	if h.overlay != nil {
		h.overlay.SetScrubActive(false)
		h.overlay.ClearDebugOverlayState()
	}
	if h.mount != nil && h.mount.Store() != nil {
		h.mount.Store().ResetForReload()
	}
	go func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()
}

func clearColorToDriver(c [4]float32) driver.Color {
	clamp := func(v float32) uint8 {
		if v <= 0 {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint8(math.Round(float64(v) * 255))
	}
	return driver.Color{R: clamp(c[0]), G: clamp(c[1]), B: clamp(c[2]), A: clamp(c[3])}
}

func (h *Host) renderSceneOnMain(sc *scene.GPUScene, cullMode uint8) (stats gpu.FrameStats, renderNS, presentNS int64, bufAge, nextBufAge uint32, err error) {
	if sc == nil {
		return stats, 0, 0, 0, 0, errors.New("host: nil scene")
	}
	lwF := max(float64(sc.LayoutWidth), 1)
	lhF := max(float64(sc.LayoutHeight), 1)
	scale := posScale(sc.Scale)
	pxW := max(int(math.Round(lwF*float64(scale))), 1)
	pxH := max(int(math.Round(lhF*float64(scale))), 1)
	lw, lh := max(int(math.Round(lwF)), 1), max(int(math.Round(lhF)), 1)

	if sc.ClearColor[3] >= 0.999 {
		wantBG := clearColorToDriver(sc.ClearColor)
		if !h.hasSurfaceBG || h.lastSurfaceBG != wantBG {
			if win := h.primaryWindowOnMain(); win != nil {
				if surf := win.Surface(); surf != nil {
					surf.SetBackground(wantBG)
					h.lastSurfaceBG = wantBG
					h.hasSurfaceBG = true
				}
			}
		}
	}

	if err := h.ensureRendererOnMain(pxW, pxH, scale); err != nil {
		return stats, 0, 0, 0, 0, err
	}
	if pxW != h.lastW || pxH != h.lastH || scale != h.lastScale {
		if rerr := h.renderer.Resize(pxW, pxH, scale); errors.Is(rerr, gpu.ErrDeviceLost) {
			h.recoverDeviceLostOnMain(pxW, pxH, scale)
			return stats, 0, 0, 0, 0, rerr
		}
		h.lastW, h.lastH, h.lastScale = pxW, pxH, scale
	}

	tRend0 := driver.MonotonicNow()
	bufAge = h.renderer.BufferAge()
	if bufAge > 0 {
		h.bufferAgeCount++
	}

	renderScene := sc
	overlayRendered := false
	overlayCompositedGPU := false
	var compCommit compRenderCommit
	hostCaps := h.renderer.Caps()
	useGPUOverlay := hostCaps.Backend != gpu.BackendSoftware && hostCaps.ExternalTexture
	if h.overlay != nil && h.overlay.Active(h.nowFn()) {
		if h.overlay.RenderForBackend(lw, lh, scale, hostCaps.Backend, h.nowFn()) {
			overlayRendered = true
			if useGPUOverlay {
				if desc, ok := h.overlay.ExportTexture(); ok {
					if h.res.Textures == nil {
						h.res.Textures = gpu.NewTextureRegistry()
					}
					if !h.overlayTex.Valid() {
						h.overlayTex = h.res.Textures.Alloc()
					}
					if h.overlayTex.Valid() && extTexDescChanged(desc, h.lastOverlayDesc) {
						if updated, uok := h.res.Textures.Update(h.overlayTex, desc); uok {
							h.overlayTex = updated
							h.lastOverlayDesc = desc
						}
					}
					if h.overlayTex.Valid() {
						compCommit = h.buildCompositeSceneOnMain(sc, lw, lh, scale, bufAge)
						renderScene = &h.compositeScene
						overlayCompositedGPU = true
					}
				}
			}
		}
	}
	pendingOvAdvance := overlayCompositedGPU
	if !overlayCompositedGPU && h.hasOverlayHistory() {
		pendingOvAdvance = true
		h.pendingOvBounds = h.pendingOvBounds[:0]
		if len(sc.DirtyRects) > 0 {
			// Overlay disappeared on a partial-damage frame: union prior swapchain overlay bounds
			// (or fall back to full damage if swapchain bufAge exceeds ring history depth).
			h.compositeScene = *sc
			if int(bufAge) > len(h.ovBoundsRing) {
				h.compositeScene.DirtyRects = nil
			} else {
				h.compDirtyRects = append(h.compDirtyRects[:0], sc.DirtyRects...)
				h.compDirtyRects = h.appendOverlayHistoryDamage(h.compDirtyRects, bufAge)
				h.compositeScene.DirtyRects = h.compDirtyRects
			}
			h.compositeScene.FullPoolDirty = sc.FullPoolDirty
			renderScene = &h.compositeScene
		}
	}

	clientBufAge := h.curPktClientBufAge
	if clientBufAge == 0 {
		clientBufAge = h.curPkt.Telemetry.BufferAge
	}
	if len(renderScene.DirtyRects) > 0 && bufAge > 0 && clientBufAge < bufAge {
		// Actual swapchain drawable age exceeds what Process B resolved DirtyRects against;
		// force a full redraw on this frame without mutating sc.
		if renderScene == sc {
			h.compositeScene = *sc
			renderScene = &h.compositeScene
		}
		renderScene.DirtyRects = nil
	}

	vp := geom.RectF{W: lwF, H: lhF}
	h.lastRenderedComposite = renderScene == &h.compositeScene
	h.rdg.Compile(renderScene, h.renderer.Caps(), scene.CullMode(cullMode), vp, &h.rdgPlan)
	stats, rerr := h.renderer.Render(renderScene, &h.rdgPlan, h.res)
	renderNS = int64(driver.MonotonicNow() - tRend0)
	if rerr != nil {
		if errors.Is(rerr, gpu.ErrFrameSkipped) {
			h.drawableDeferrals.Add(1)
		} else if errors.Is(rerr, gpu.ErrDeviceLost) {
			h.recoverDeviceLostOnMain(pxW, pxH, scale)
			return stats, renderNS, 0, bufAge, 0, rerr
		}
		return stats, renderNS, 0, bufAge, postPresentBufferAge(h.renderer), rerr
	}

	tPres0 := driver.MonotonicNow()
	var presErr error
	if hostCaps.Backend == gpu.BackendSoftware {
		presentedSW := false
		if rr, ok := h.renderer.(gpu.ReadbackRenderer); ok {
			need := pxW * pxH * 4
			if cap(h.lastPix) < need {
				h.lastPix = make([]byte, need)
			}
			h.lastPix = h.lastPix[:need]
			if st, w, ht, ok := rr.Readback(h.lastPix); ok {
				if overlayRendered && !overlayCompositedGPU && h.overlay != nil {
					if ovPix, _, ow, oh, ook := h.overlay.ReadbackPixels(h.overlayPixBuf); ook && ow == w && oh == ht {
						h.overlayPixBuf = ovPix
						blendPremulRGBAOver(h.lastPix, ovPix, need)
					}
				}
				h.lastStride, h.lastW, h.lastH, h.lastScale = st, w, ht, scale
				if win := h.primaryWindowOnMain(); win != nil {
					if surf := win.Surface(); surf != nil {
						h.bgraScratch = swizzleRGBAToBGRA(h.bgraScratch, h.lastPix, st, w, ht)
						surf.PresentPixels(h.bgraScratch, st, w, ht)
						presentedSW = true
					}
				}
			}
		}
		if !presentedSW {
			presErr = h.renderer.Present()
		}
	} else {
		presErr = h.renderer.Present()
	}
	presentNS = int64(driver.MonotonicNow() - tPres0)
	if errors.Is(presErr, gpu.ErrDeviceLost) {
		h.recoverDeviceLostOnMain(pxW, pxH, scale)
		return stats, renderNS, presentNS, bufAge, 0, presErr
	}
	if errors.Is(presErr, gpu.ErrFrameSkipped) {
		h.drawableDeferrals.Add(1)
		if fw, ok := h.renderer.(gpu.FrameWaiter); ok {
			_ = fw.Ready(h.wakeDrawableForPrimary)
		}
		return stats, renderNS, presentNS, bufAge, postPresentBufferAge(h.renderer), presErr
	}
	if presErr == nil {
		if pendingOvAdvance {
			h.ovBoundsRing[h.ovBoundsCursor] = append(h.ovBoundsRing[h.ovBoundsCursor][:0], h.pendingOvBounds...)
			h.ovBoundsCursor = (h.ovBoundsCursor + 1) % len(h.ovBoundsRing)
		}
		h.commitCompositeRenderOnMain(compCommit)
		h.lastRenderedPoolEpoch = sc.PoolEpoch
	}
	nextBufAge = postPresentBufferAge(h.renderer)
	h.syncOverlayAnimTimerOnMain()
	return stats, renderNS, presentNS, bufAge, nextBufAge, nil
}

func postPresentBufferAge(r gpu.Renderer) uint32 {
	if r == nil {
		return 0
	}
	if rep, ok := r.(gpu.PostPresentAgeReporter); ok {
		return rep.PostPresentBufferAge()
	}
	return r.BufferAge()
}

func swizzleRGBAToBGRA(dst, src []byte, stride, w, h int) []byte {
	need := stride * h
	if need <= 0 || len(src) < need || w <= 0 || h <= 0 {
		return dst[:0]
	}
	if cap(dst) < need {
		dst = make([]byte, need)
	}
	dst = dst[:need]
	for y := range h {
		rowOff := y * stride
		sRow := src[rowOff : rowOff+stride]
		dRow := dst[rowOff : rowOff+stride]
		for x := range w {
			o := x * 4
			dRow[o+0] = sRow[o+2] // B
			dRow[o+1] = sRow[o+1] // G
			dRow[o+2] = sRow[o+0] // R
			dRow[o+3] = sRow[o+3] // A
		}
	}
	return dst
}

func extTexDescChanged(a, b gpu.ExternalTextureDesc) bool {
	return a.Kind != b.Kind || a.Handle != b.Handle || a.AuxHandle != b.AuxHandle ||
		a.Width != b.Width || a.Height != b.Height || a.Format != b.Format ||
		a.SyncFence != b.SyncFence || a.SyncValue != b.SyncValue
}

func (h *Host) hasOverlayHistory() bool {
	for i := range h.ovBoundsRing {
		if len(h.ovBoundsRing[i]) > 0 {
			return true
		}
	}
	return false
}

func (h *Host) appendOverlayHistoryDamage(dst []geom.RectF, bufAge uint32) []geom.RectF {
	lookback := len(h.ovBoundsRing)
	if bufAge > 0 && int(bufAge) < lookback {
		lookback = int(bufAge)
	}
	for k := 1; k <= lookback; k++ {
		idx := (h.ovBoundsCursor - k + len(h.ovBoundsRing)*2) % len(h.ovBoundsRing)
		if len(h.ovBoundsRing[idx]) > 0 {
			dst = append(dst, h.ovBoundsRing[idx]...)
		}
	}
	return dst
}

const compFullPoolHistory = 4 // matches gpu.poolSyncHistory

type compRenderCommit struct {
	active       bool
	appItems     int
	appTransforms int
	overlayID    uint16
	scale        float32
	triggerFull  bool
}

func (h *Host) commitCompositeRenderOnMain(c compRenderCommit) {
	if !c.active {
		h.lastCompAppItems = 0
		h.lastCompAppTransforms = 0
		h.lastCompOverlayID = 0
		h.lastCompScale = 0
		h.compFullPoolFrames = 0
		return
	}
	h.lastCompAppItems = c.appItems
	h.lastCompAppTransforms = c.appTransforms
	h.lastCompOverlayID = c.overlayID
	h.lastCompScale = c.scale
	if c.triggerFull {
		// This presented frame updated 1 swapchain slot; latch the remaining
		// swapchain slots so multi-buffered PoolSlotState entries at the same
		// PoolEpoch all receive a full pool upload for the updated overlay state.
		h.compFullPoolFrames = compFullPoolHistory - 1
	} else if h.compFullPoolFrames > 0 {
		h.compFullPoolFrames--
	}
}

func (h *Host) buildCompositeSceneOnMain(sc *scene.GPUScene, lw, lh int, scale float32, bufAge uint32) compRenderCommit {
	appItems := len(sc.Items)
	h.compositeScene = *sc
	h.compItems = append(h.compItems[:0], sc.Items...)
	h.compBounds = append(h.compBounds[:0], sc.Bounds...)
	h.compTransforms = append(h.compTransforms[:0], sc.Transforms...)
	h.compSpans = append(h.compSpans[:0], sc.Spans...)

	xfIdx := uint16(len(h.compTransforms))
	h.compTransforms = append(h.compTransforms, scene.TransformGPUFrom2D(scene.IdentityTransform(), scale, false))

	spanIdx := uint32(len(h.compSpans))
	firstItem := uint32(len(h.compItems))
	w, ht := float32(lw), float32(lh)
	h.compSpans = append(h.compSpans, scene.SpanDesc{
		FirstItem:      firstItem,
		ItemCount:      1,
		Bounds:         geom.RectF{X: 0, Y: 0, W: float64(lw), H: float64(lh)},
		LayerOpIdx:     -1,
		DepthBiasPassA: true,
	})
	xfFlags := scene.PackXFFlags(xfIdx, scene.FlagExternalTex)
	ovTexID := gpu.TextureID(h.overlayTex)
	h.compItems = append(h.compItems, scene.Item{
		Geom:    [4]float32{0, 0, w, ht},
		Color0:  [4]float32{1, 1, 1, 1},
		Param:   [4]float32{0, 0, 1, 1},
		Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(ovTexID), 0),
		ClipIdx: scene.ClipNone,
		XFFlags: xfFlags,
	})
	h.compBounds = append(h.compBounds, scene.CullBounds{
		LX0: 0, LY0: 0, LX1: w, LY1: ht,
		XFFlags:   xfFlags,
		SpanID:    spanIdx,
		PSOBucket: scene.BucketUnified,
	})

	h.compositeScene.Items = h.compItems
	h.compositeScene.Bounds = h.compBounds
	h.compositeScene.Transforms = h.compTransforms
	h.compositeScene.Spans = h.compSpans
	h.compositeScene.SceneFlags |= scene.SceneFlagHasImages

	// Preserve Process B partial damage (DirtyRects) and StoreVersion incremental ranges!
	ovChanged := h.overlay != nil && h.overlay.LastRenderChanged()
	curOvBounds := h.overlay.AppendContentBounds(h.pendingOvBounds[:0])
	h.pendingOvBounds = curOvBounds
	if len(sc.DirtyRects) > 0 {
		if int(bufAge) > len(h.ovBoundsRing) && h.hasOverlayHistory() {
			h.compositeScene.DirtyRects = nil
		} else {
			h.compDirtyRects = append(h.compDirtyRects[:0], sc.DirtyRects...)
			if ovChanged || (h.hasOverlayHistory() && h.lastCompOverlayID != ovTexID) {
				h.compDirtyRects = h.appendOverlayHistoryDamage(h.compDirtyRects, bufAge)
				h.compDirtyRects = append(h.compDirtyRects, curOvBounds...)
			}
			h.compositeScene.DirtyRects = h.compDirtyRects
		}
	}

	sameEpochOverlayChange := sc.PoolEpoch != 0 &&
		sc.PoolEpoch == h.lastRenderedPoolEpoch &&
		(h.lastCompOverlayID == 0 || h.lastCompOverlayID != ovTexID || h.lastCompScale != scale)
	needFullPool := sameEpochOverlayChange || h.compFullPoolFrames > 0
	if sc.StoreVersion != 0 && !sc.FullPoolDirty && !needFullPool {
		h.compDirtyItemRange = append(h.compDirtyItemRange[:0], sc.DirtyItemRanges...)
		// If app items grew over the slot where the previous overlay item lived, upload that slot too.
		if h.lastCompOverlayID != 0 && h.lastCompAppItems < appItems {
			h.compDirtyItemRange = append(h.compDirtyItemRange, scene.PoolRange{Start: uint32(h.lastCompAppItems), Count: 1})
		}
		h.compDirtyItemRange = append(h.compDirtyItemRange, scene.PoolRange{Start: uint32(appItems), Count: 1})
		h.compositeScene.DirtyItemRanges = h.compDirtyItemRange
		if sc.DirtyTracked&scene.DirtyTrackTransforms != 0 {
			h.compDirtyTransformRange = append(h.compDirtyTransformRange[:0], sc.DirtyTransformRanges...)
			if h.lastCompOverlayID != 0 && h.lastCompAppTransforms < int(xfIdx) {
				h.compDirtyTransformRange = append(h.compDirtyTransformRange, scene.PoolRange{Start: uint32(h.lastCompAppTransforms), Count: 1})
			}
			h.compDirtyTransformRange = append(h.compDirtyTransformRange, scene.PoolRange{Start: uint32(xfIdx), Count: 1})
			h.compositeScene.DirtyTransformRanges = h.compDirtyTransformRange
		}
		h.compositeScene.FullPoolDirty = false
	} else {
		h.compositeScene.FullPoolDirty = true
	}
	return compRenderCommit{
		active:        true,
		appItems:      appItems,
		appTransforms: int(xfIdx),
		overlayID:     ovTexID,
		scale:         scale,
		triggerFull:   sameEpochOverlayChange,
	}
}

func (h *Host) ensureRendererOnMain(pxW, pxH int, scale float32) error {
	if h.renderer != nil {
		return nil
	}
	var surf driver.Surface
	if win := h.primaryWindowOnMain(); win != nil {
		surf = win.Surface()
	}
	r := rt.NewHostRenderer(h.cfg.GPUPref, surf, pxW, pxH, scale)
	h.renderer = r
	h.cachedCaps = r.Caps()
	h.hasCachedCaps = true
	return nil
}

func (h *Host) recoverDeviceLostOnMain(pxW, pxH int, scale float32) {
	if h.renderer != nil {
		h.renderer.Destroy()
		h.renderer = nil
	}
	h.lastW, h.lastH, h.lastScale = 0, 0, 0
	h.firstSent = false
	h.bufferAgeCount = 0
	h.lastBufferAge.Store(0)
	h.lastOverlayDesc = gpu.ExternalTextureDesc{}
	h.lastCompAppItems = 0
	h.lastCompAppTransforms = 0
	h.lastCompOverlayID = 0
	h.lastCompScale = 0
	h.compFullPoolFrames = 0
	h.lastRenderedPoolEpoch = 0
	h.lastRenderedComposite = false
	for i := range h.ovBoundsRing {
		h.ovBoundsRing[i] = h.ovBoundsRing[i][:0]
	}
	h.ovBoundsCursor = 0

	var surf driver.Surface
	if win := h.primaryWindowOnMain(); win != nil {
		surf = win.Surface()
	}
	r := rt.NewHostRenderer(h.cfg.GPUPref, surf, pxW, pxH, scale)
	if r == nil {
		r = rt.NewHostRenderer("software", surf, pxW, pxH, scale)
	}
	if r != nil && r.Caps().Backend != gpu.BackendSoftware {
		if err := r.Resize(pxW, pxH, scale); errors.Is(err, gpu.ErrDeviceLost) {
			r.Destroy()
			r = rt.NewHostRenderer("software", surf, pxW, pxH, scale)
		}
	}
	h.renderer = r
	if r != nil {
		h.cachedCaps = r.Caps()
		h.hasCachedCaps = true
		h.lastW, h.lastH, h.lastScale = pxW, pxH, scale
	}
}

func (h *Host) recoverChildDeviceLostOnMain(winID uint32, win driver.Window, pxW, pxH int, scale float32) {
	cr := h.childRenderers[winID]
	if cr == nil {
		return
	}
	if cr.r != nil {
		cr.r.Destroy()
		cr.r = nil
	}
	var surf driver.Surface
	if win != nil {
		surf = win.Surface()
	}
	r := rt.NewHostRenderer(h.cfg.GPUPref, surf, pxW, pxH, scale)
	if r == nil {
		r = rt.NewHostRenderer("software", surf, pxW, pxH, scale)
	}
	if r != nil && r.Caps().Backend != gpu.BackendSoftware {
		if err := r.Resize(pxW, pxH, scale); errors.Is(err, gpu.ErrDeviceLost) {
			r.Destroy()
			r = rt.NewHostRenderer("software", surf, pxW, pxH, scale)
		}
	}
	cr.r = r
	cr.w, cr.h, cr.scale = pxW, pxH, scale
}

func (h *Host) probeHostCapsOnMain() gpu.Caps {
	if h.hasCachedCaps {
		return h.cachedCaps
	}
	if h.renderer != nil {
		h.cachedCaps = h.renderer.Caps()
		h.hasCachedCaps = true
		return h.cachedCaps
	}
	caps := rt.ProbeHostCaps(h.cfg.GPUPref)
	h.cachedCaps = caps
	h.hasCachedCaps = true
	return caps
}

func (h *Host) recordProbeFrameOnMain(stats gpu.FrameStats, decodeNS, renderNS, presentNS int64, bufAge uint32) {
	if h.rec == nil {
		return
	}
	tel := h.curPkt.Telemetry
	nowNS := int64(driver.MonotonicNow())
	h.lastFrameAtNS = nowNS

	total := time.Duration(decodeNS + renderNS + presentNS)
	ageHits := tel.BufferAgeHits
	if bufAge > 0 && ageHits == 0 {
		ageHits = h.bufferAgeCount
	}
	var phases [probe.PhaseCount]time.Duration
	phases[probe.PhaseGPUEncode] = time.Duration(renderNS)
	phases[probe.PhaseGPUPresent] = time.Duration(presentNS)

	h.rec.Record(probe.FrameRecord{
		Timestamp:         time.Duration(nowNS),
		Total:             total,
		Phases:            phases,
		Draws:             stats.Draws,
		Instances:         stats.Instances,
		UploadedBytes:     stats.UploadedBytes,
		DamageRects:       stats.DamageRects,
		ItemCount:         tel.ItemCount,
		ParamCount:        tel.ParamCount,
		TransformCount:    tel.TransformCount,
		ClipCount:         tel.ClipCount,
		GlyphRunCount:     tel.GlyphRunCount,
		ActiveChannels:    tel.ActiveChannels,
		ActiveInteractiveLeases: tel.ActiveInteractiveLeases,
		BufferAgeHits:     ageHits,
		CullMode:          uint8(h.rdgPlan.CullMode),
		MemorylessDepth:   tel.MemorylessDepth,
		ScratchRTBytes:    uint64(h.rdgPlan.ScratchBytesUsed),
		SnapshotBuildNS:   tel.SnapshotBuildNS,
	})
}
