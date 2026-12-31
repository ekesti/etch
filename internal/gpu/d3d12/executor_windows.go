//go:build windows && (amd64 || arm64)

package d3d12

import (
	"fmt"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

var (
	dcompInitOnce   sync.Once
	dcompCreateProc *syscall.LazyProc
)

const (
	slotDCompDevCommit           = 3
	slotDCompDevCheckDeviceState = 26
	slotDCompTgtSetRoot          = 3
	slotDCompVisSetContent       = 15
)

func (r *Renderer) checkDCompState() error {
	if r == nil || !r.composed || r.dcompDev == 0 {
		return nil
	}
	var valid int32
	hr := com2(r.dcompDev, slotDCompDevCheckDeviceState, uintptr(unsafe.Pointer(&valid)))
	if failed(hr) || valid == 0 {
		// D3D12-11: Do NOT call r.dev.MarkLost() unless the D3D12 device itself was
		// removed; returning ErrDeviceLost recreates only this window's DComp tree.
		if r.dev != nil && r.dev.DeviceRemovedReason() != 0 {
			r.dev.MarkLost()
		}
		return gpu.ErrDeviceLost
	}
	return nil
}

func (r *Renderer) attachCompositionSwapChain(hwnd, sc1 uintptr) error {
	dcompInitOnce.Do(func() {
		k32 := syscall.NewLazyDLL("kernel32.dll")
		buf := make([]uint16, syscall.MAX_PATH)
		n, _, _ := k32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		sysDir := `C:\Windows\System32`
		if n > 0 && int(n) <= len(buf) {
			sysDir = syscall.UTF16ToString(buf[:n])
		}
		dcompCreateProc = syscall.NewLazyDLL(sysDir + `\dcomp.dll`).NewProc("DCompositionCreateDevice2")
	})
	if dcompCreateProc == nil || dcompCreateProc.Find() != nil {
		return fmt.Errorf("d3d12: DCompositionCreateDevice2 unavailable")
	}
	iidDComp := parseGUID("c37ea93a-e7aa-450d-b16f-9746cb0407f3")
	if hr, _, _ := dcompCreateProc.Call(0, uintptr(unsafe.Pointer(&iidDComp)), uintptr(unsafe.Pointer(&r.dcompDev))); failed(hr) || r.dcompDev == 0 {
		return hrErr("DCompositionCreateDevice2", hr)
	}
	if hr := com4(r.dcompDev, 6, hwnd, 1, uintptr(unsafe.Pointer(&r.dcompTgt))); failed(hr) {
		return hrErr("IDCompositionDevice::CreateTargetForHwnd", hr)
	}
	if hr := com2(r.dcompDev, 7, uintptr(unsafe.Pointer(&r.dcompVis))); failed(hr) {
		return hrErr("IDCompositionDevice::CreateVisual", hr)
	}
	if hr := com2(r.dcompVis, 15, sc1); failed(hr) {
		return hrErr("IDCompositionVisual::SetContent", hr)
	}
	if hr := com2(r.dcompTgt, 3, r.dcompVis); failed(hr) {
		return hrErr("IDCompositionTarget::SetRoot", hr)
	}
	if hr := com1(r.dcompDev, 3); failed(hr) {
		return hrErr("IDCompositionDevice::Commit", hr)
	}
	return nil
}

func (r *Renderer) addWaitFence(fence, val uint64) {
	if fence == 0 || val == 0 {
		return
	}
	fPtr := uintptr(fence)
	for i := range r.waitFences {
		if r.waitFences[i].fence == fPtr {
			if val > r.waitFences[i].val {
				r.waitFences[i].val = val
			}
			return
		}
	}
	r.waitFences = append(r.waitFences, waitFenceRec{fence: fPtr, val: val})
}

func (r *Renderer) buildActiveDirty(sc *scene.GPUScene, bufAge uint32, vpW, vpH, scale float32) ([]geom.RectF, gpu.DirtyStatus) {
	if bufAge == 0 || r.needFullFrame || len(sc.DirtyRects) == 0 {
		r.activeDirtyBuf = r.activeDirtyBuf[:0]
		r.dirtyPxRects = r.dirtyPxRects[:0]
		return nil, gpu.DirtyFull
	}
	var status gpu.DirtyStatus
	r.activeDirtyBuf, r.dirtyPxRects, status = gpu.ResolveActiveDirtyRects(sc, vpW, vpH, scale, r.width, r.height, r.activeDirtyBuf, r.dirtyPxRects)
	if status != gpu.DirtyPartial {
		return nil, status
	}
	return r.activeDirtyBuf, status
}

func rectOverlapsDirty(rc geom.RectF, dirty []geom.RectF) bool {
	if rc.W <= 0 || rc.H <= 0 {
		return false
	}
	for _, d := range dirty {
		if rc.X < d.X+d.W && rc.X+rc.W > d.X && rc.Y < d.Y+d.H && rc.Y+rc.H > d.Y {
			return true
		}
	}
	return false
}

func (r *Renderer) copyTexBox(dst, src *gpuTex, sx, sy, cw, ch int) {
	r.transitionTex(src, d3d12ResStateCopySource, d3d12BarrierLayoutCopySource, d3d12BarrierSyncCopy, d3d12BarrierAccessCopySource)
	r.transitionTex(dst, d3d12ResStateCopyDest, d3d12BarrierLayoutCopyDest, d3d12BarrierSyncCopy, d3d12BarrierAccessCopyDest)
	dstLoc, srcLoc := d3d12TextureCopyLocation{Resource: dst.res, Type: 0}, d3d12TextureCopyLocation{Resource: src.res, Type: 0}
	srcBox := d3d12Box{Left: uint32(sx), Top: uint32(sy), Right: uint32(sx + cw), Bottom: uint32(sy + ch), Back: 1}
	com7(r.cl, slotCLCopyTextureRegion, uintptr(unsafe.Pointer(&dstLoc)), 0, 0, 0, uintptr(unsafe.Pointer(&srcLoc)), uintptr(unsafe.Pointer(&srcBox)))
}

// stageMainSRVRegion returns a shader-readable texture covering [rx..rx+rw, ry..ry+rh)
// of mainTex. When the swapchain supports DXGI_USAGE_SHADER_INPUT (or offscreen), it
// returns mainTex directly with zero copy; otherwise it copies only the requested ROI.
func (r *Renderer) stageMainSRVRegion(mainTex *gpuTex, rx, ry, rw, rh int, seq uint64) (*gpuTex, int, int) {
	if r.isOffscr || mainTex.srvIdx != 0 {
		return mainTex, 0, 0
	}
	x0 := max(rx, 0)
	y0 := max(ry, 0)
	x1 := min(rx+max(rw, 1), mainTex.w)
	y1 := min(ry+max(rh, 1), mainTex.h)
	cw, ch := max(x1-x0, 1), max(y1-y0, 1)
	if x0+cw > mainTex.w {
		x0 = max(mainTex.w-cw, 0)
	}
	if y0+ch > mainTex.h {
		y0 = max(mainTex.h-ch, 0)
	}
	r.ensureTransientTex(&r.swapCopyTex, max(cw, 64), max(ch, 64), r.pixelFmt, d3d12ResFlagNone, seq)
	if r.swapCopyTex.res == 0 {
		return mainTex, 0, 0
	}
	r.copyTexBox(&r.swapCopyTex, mainTex, x0, y0, cw, ch)
	r.swapCopyTex.validW, r.swapCopyTex.validH = cw, ch
	return &r.swapCopyTex, x0, y0
}

// Render executes sc according to plan and res on D3D12 SM 5.1 with zero steady-state allocations.
func (r *Renderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	var stats gpu.FrameStats
	if r == nil || r.dev == nil || r.dev.fastIsLost() || sc == nil || plan == nil {
		if r != nil && r.dev != nil && r.dev.fastIsLost() {
			return stats, gpu.ErrDeviceLost
		}
		return stats, nil
	}
	if err := r.checkDCompState(); err != nil {
		return stats, err
	}
	r.updateSwapBackgroundColor(sc.ClearColor)

	if r.hasPendingSubmit {
		_ = r.Present()
	}

	slot := &r.slots[r.curSlot]
	if slot.fenceVal > 0 {
		waitFence(r.fence, slot.fenceVal)
		if r.lastTexReg != nil {
			r.lastTexReg.CompleteTimeline(r.texTimeline, slot.fenceVal)
		}
		slot.fenceVal = 0
	}
	completedVal := r.completedFenceVal()
	r.drainRetiredDescHeaps(completedVal, false)
	r.dev.psoRetirer.Drain(false, releaseCOM)
	texTimeline := r.ensureTexTimeline(res.Textures)
	if res.Textures != nil {
		res.Textures.CompleteTimeline(texTimeline, completedVal)
	}
	seq := r.renderSeq.Add(1)
	res.Textures.AdvanceFrame()
	res.Materials.AdvanceFrame()
	if res.Materials != nil {
		r.dev.trackMaterialRegistry(res.Materials)
		regID, evictEpoch := res.Materials.RegistryID(), res.Materials.EvictEpoch()
		if regID != r.lastMatRegID || evictEpoch != r.lastMatEvictEpoch {
			r.dev.sweepEvictedCustomPSOs(res.Materials)
			r.lastMatRegID, r.lastMatEvictEpoch = regID, evictEpoch
		}
	} else {
		r.lastMatRegID, r.lastMatEvictEpoch = 0, 0
	}
	if r.depthTex.res == 0 && r.width > 0 && r.height > 0 {
		if err := r.ensureDepthBuffer(r.width, r.height); err != nil {
			if r.dev.IsLost() {
				r.dev.MarkLost()
				return stats, gpu.ErrDeviceLost
			}
			return stats, err
		}
	}

	var target *gpuTex
	var bufAge uint32
	backBufIdx := -1
	if r.isOffscr {
		if r.offscreenTex.res == 0 {
			return stats, gpu.ErrFrameSkipped
		}
		target = &r.offscreenTex
		if r.offscreenRendered && !r.needFullFrame {
			bufAge = 1
		}
	} else {
		if r.swapChain == 0 {
			return stats, gpu.ErrFrameSkipped
		}
		idx := int(com1(r.swapChain, slotSwapGetCurrentBackBufferIndex))
		if idx < 0 || idx >= swapBufferCount || r.swapBufs[idx].res == 0 {
			return stats, gpu.ErrFrameSkipped
		}
		backBufIdx = idx
		target = &r.swapBufs[idx]
		curPresent := r.presentSeq.Load()
		if !r.needFullFrame && r.seenGen[idx] == r.swapGen && r.seenSeq[idx] != 0 && r.seenSeq[idx] <= curPresent {
			if age := uint32(curPresent-r.seenSeq[idx]) + 1; age <= maxTrackedSwapBufs {
				bufAge = age
			}
		}
	}

	tStart := time.Now()
	if hr := com1(slot.alloc, slotAllocReset); failed(hr) {
		return stats, r.dev.checkDeviceLost("CommandAllocator::Reset", hr)
	}
	if hr := com3(r.cl, slotCLReset, slot.alloc, 0); failed(hr) {
		return stats, r.dev.checkDeviceLost("CommandList::Reset", hr)
	}
	r.hasPendingSubmit = true
	r.pendingBackBufIdx = backBufIdx
	r.frameAllocFailed = false
	r.setRenderBusy(true)
	completed := false
	defer func() {
		if !completed {
			r.abortFrame()
		}
	}()
	r.waitFences = r.waitFences[:0]
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.activeSRVPool = r.srvPool
	r.srvPool.resetDynSlot(r.curSlot)
	slot.cbv.reset(r.dev.dev)
	slot.stage.reset(r.dev.dev)
	slot.stageCopies = slot.stageCopies[:0]
	if !slot.ensureAllStatic(r.dev.dev) {
		return stats, r.checkFrameAllocError("static slot buffers")
	}
	r.store.beginFrame(r.cl, r.curSlot, completedVal, r.fenceSeq.Load()+1)
	if !r.inLiveResize() {
		r.trimIdleTransients(seq)
	}
	whiteTex, zeroTex := r.store.ensureWhiteTex(), r.store.ensureZeroTex()

	if res.MaskAtlas != nil || res.ShapeAtlas != nil || res.ColorAtlas != nil {
		ss := r.atlasSync.Sync(res, r.store)
		stats.UploadedBytes += ss.UploadedBytes
		stats.StagedCopies += ss.PartialRects + ss.FullPages
	}
	r.store.endUploads()
	if r.store.allocFailed {
		return stats, r.checkFrameAllocError("atlas staging")
	}
	r.store.sweepEvicted(res.Images, res.Textures)

	baseScale := max(r.scale, 1)
	scale := posOr(sc.Scale, baseScale)
	vpW := posOr(sc.LayoutWidth, float32(r.width)/baseScale)
	vpH := posOr(sc.LayoutHeight, float32(r.height)/baseScale)
	if len(slot.texSlotClear) > 0 {
		var sm []uint16
		if slot.texSlotMap.ptr != nil {
			sm = unsafe.Slice((*uint16)(slot.texSlotMap.ptr), 65536)
		}
		for _, k := range slot.texSlotClear {
			slot.texSlotShadow[k] = 0
			if sm != nil {
				sm[k] = 0
			}
		}
		slot.texSlotClear = slot.texSlotClear[:0]
	}
	clear(r.boundTexs[:])
	clear(r.texMetasHost[:])
	clear(r.backdropTexs[:])
	r.nextTexIdx, r.nextMetaIdx, r.backdropCount = 0, 8, 0
	r.frameBlurIdx, r.framePerGroupIdx, r.frameCustomBackIdx = 0, 0, 0
	r.hasCustomItems, r.mainPassOpen, r.scratchCleared = false, false, false
	r.inGraphicsPass, r.inComputePass = false, false
	r.lastCBV, r.lastSlotHeapBase = 0, uint32(r.curSlot*heapOffCountPerSlot)

	stats.CacheLayerRejects = plan.CacheLayerRejects
	r.resolveSceneTextures(sc, res, texTimeline, seq, slot, &stats)
	if r.dev.fastIsLost() {
		return stats, gpu.ErrDeviceLost
	}
	activeDirty, dirtyStatus := r.buildActiveDirty(sc, bufAge, vpW, vpH, scale)
	partialDirty := dirtyStatus == gpu.DirtyPartial
	dirtyEmpty := dirtyStatus == gpu.DirtyEmpty
	r.pendingPartialDirty = partialDirty
	nTargets := len(plan.Targets)
	if cap(r.targetSkipped) < nTargets {
		r.targetSkipped = make([]bool, nTargets)
		r.blurTargetSlot, r.perGroupSlot = make([]int32, nTargets), make([]int32, nTargets)
	} else {
		r.targetSkipped = r.targetSkipped[:nTargets]
		r.blurTargetSlot, r.perGroupSlot = r.blurTargetSlot[:nTargets], r.perGroupSlot[:nTargets]
	}
	clear(r.targetSkipped)
	for i := range r.blurTargetSlot {
		r.blurTargetSlot[i], r.perGroupSlot[i] = -1, -1
	}
	if cap(r.cacheTargetHit) < nTargets {
		r.cacheTargetHit = make([]bool, nTargets)
	} else {
		r.cacheTargetHit = r.cacheTargetHit[:nTargets]
		clear(r.cacheTargetHit)
	}
	if !dirtyEmpty {
		for t := range nTargets {
			td := &plan.Targets[t]
			if td.CacheKey == 0 || td.Width == 0 || td.Height == 0 || r.targetSkipped[t] {
				continue
			}
			if crt := r.cacheRTs[td.CacheKey]; crt != nil && crt.tex.res != 0 &&
				crt.gen == td.CacheGen && crt.scale == scale &&
				gpu.CacheDimsMatch(crt.tex.validW, crt.tex.validH, int(td.Width), int(td.Height), td.CacheFlags&scene.LayerCacheScaled != 0) {
				crt.lastUsed = seq
				r.cacheTargetHit[t] = true
				stats.CachedLayerHits++
			} else {
				stats.CachedLayerMisses++
			}
		}
	}
	if partialDirty && len(activeDirty) > 0 {
		gpu.MarkPartialDirtySkippedTargets(plan, activeDirty, r.targetSkipped)
	}
	r.spanCullSpecs = gpu.BuildSpanCullSpecs(plan, len(sc.Spans), r.cacheTargetHit, r.spanCullSpecs)
	if !r.uploadScenePools(sc, activeDirty, slot, seq, &stats) {
		return stats, r.checkFrameAllocError("scene pool buffers")
	}
	hasBackdropBlur := false
	for i := range plan.Passes {
		if plan.Passes[i].Kind == gpu.RDGPassComputeROIBlur && isBackdropBlurPass(sc, plan, i) {
			hasBackdropBlur = true
			break
		}
	}
	nItems, nSpans, dirtyCount := uint32(len(sc.Items)), uint32(len(sc.Spans)), uint32(len(activeDirty))
	useCPU := plan.CullMode == scene.CullCPU || hasBackdropBlur || nItems == 0
	if !r.prepareSpansAndCull(sc, activeDirty, dirtyEmpty, useCPU, slot, nItems, nSpans, vpW, vpH, &stats, res.Materials) {
		return stats, r.checkFrameAllocError("cull buffers")
	}
	r.flushBufferStaging(slot)
	slot.writeDescriptors(r.dev.dev, r.srvPool.cpuStart, r.srvPool.inc, r.curSlot)

	psos, err := r.dev.ensurePSOSet(r.pixelFmt)
	if err != nil {
		if r.dev.IsLost() {
			r.dev.MarkLost()
			return stats, gpu.ErrDeviceLost
		}
		return stats, err
	}
	r.prepareAtlasBindings(slot, whiteTex, zeroTex)
	tinyNoDepth := partialDirty && useCPU && (len(r.drawList.OpaqueIndices) == 0 || len(r.drawList.DrawIndices) <= 64)
	r.mainUseDepth = !tinyNoDepth
	r.mainPreserveDepth = r.mainUseDepth && (plan.MainNeedsDepthPreserve || r.hasCustomItems)

	// Bind shader-visible descriptor heap once per command list (rebound automatically on overflow).
	com3(r.cl, slotCLSetDescriptorHeaps, 1, uintptr(unsafe.Pointer(&r.activeSRVPool.heap)))
	sceneFlags := uint32(0)
	if sc.SceneFlags&scene.SceneFlagHasAxisRectClips != 0 {
		sceneFlags = 1
	} else {
		for i := range sc.Clips {
			if sc.Clips[i].Flags&uint32(scene.ClipFlagAxisRect) != 0 {
				sceneFlags = 1
				break
			}
		}
	}
	if dirtyEmpty {
		sceneFlags |= 1 << 1
	}
	mainOpened := false

	for i := 0; i < len(plan.Passes); i++ {
		p := &plan.Passes[i]
		if dirtyEmpty {
			switch p.Kind {
			case gpu.RDGPassGPUCull:
				if !useCPU && nItems > 0 {
					r.encodeComputeCull(slot, nItems, nSpans, dirtyCount, vpW, vpH, scale, sceneFlags)
				}
			case gpu.RDGPassExport:
				exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
				if exportOnly && p.TargetIdx >= 0 && int(p.TargetIdx) < nTargets && plan.Targets[p.TargetIdx].ExportID != 0 && plan.Targets[p.TargetIdx].Width > 0 && plan.Targets[p.TargetIdx].Height > 0 {
					r.closeMainPass()
					r.encodeExportPass(target, p, plan.Targets[p.TargetIdx], sc, plan, slot, psos, useCPU, vpW, vpH, scale, seq, &stats, res)
				}
			}
			continue
		}
		if p.DstTargetIdx >= 0 && gpu.IsDescendantOfHitCache(plan.Targets, r.cacheTargetHit, p.DstTargetIdx) {
			continue
		}
		hasTgt := p.TargetIdx >= 0 && int(p.TargetIdx) < nTargets
		switch p.Kind {
		case gpu.RDGPassGPUCull:
			if !useCPU && nItems > 0 {
				r.encodeComputeCull(slot, nItems, nSpans, dirtyCount, vpW, vpH, scale, sceneFlags)
			}
		case gpu.RDGPassComputeROIBlur:
			needMain := false
			anyActive := false
			var ux0, uy0, ux1, uy1 int
			hasUnion := false
			batchEnd := i
			for ; batchEnd < len(plan.Passes) && plan.Passes[batchEnd].Kind == gpu.RDGPassComputeROIBlur; batchEnd++ {
				bp := &plan.Passes[batchEnd]
				if bp.TargetIdx < 0 || int(bp.TargetIdx) >= nTargets || plan.Targets[bp.TargetIdx].Width <= 0 || plan.Targets[bp.TargetIdx].Height <= 0 {
					continue
				}
				if r.targetSkipped[bp.TargetIdx] ||
					(bp.SecondaryTargetIdx >= 0 && int(bp.SecondaryTargetIdx) < len(r.targetSkipped) && r.targetSkipped[bp.SecondaryTargetIdx]) {
					r.targetSkipped[bp.TargetIdx] = true
					continue
				}
				roi := bp.CopyROI
				if roi.W <= 0 || roi.H <= 0 {
					roi = plan.Targets[bp.TargetIdx].TempSlotRect
				}
				anyActive = true
				if bp.SecondaryTargetIdx < 0 {
					needMain = true
					bx0 := int(math.Floor(roi.X * float64(scale)))
					by0 := int(math.Floor(roi.Y * float64(scale)))
					bx1 := bx0 + max(int(plan.Targets[bp.TargetIdx].Width), 1)
					by1 := by0 + max(int(plan.Targets[bp.TargetIdx].Height), 1)
					if !hasUnion {
						ux0, uy0, ux1, uy1, hasUnion = bx0, by0, bx1, by1, true
					} else {
						ux0, uy0, ux1, uy1 = min(ux0, bx0), min(uy0, by0), max(ux1, bx1), max(uy1, by1)
					}
				}
			}
			if !anyActive {
				for j := i; j < batchEnd; j++ {
					if isBackdropBlurPass(sc, plan, j) && r.backdropCount < 7 {
						r.backdropCount++
					}
				}
				i = batchEnd - 1
				continue
			}
			var mainSRV *gpuTex
			var mainOffX, mainOffY int
			if needMain {
				r.ensureMainPass(target, &mainOpened, partialDirty, sc, psos.clear, vpW, vpH, &stats)
				r.closeMainPass()
				mainSRV, mainOffX, mainOffY = r.stageMainSRVRegion(target, ux0, uy0, ux1-ux0, uy1-uy0, seq)
				r.transitionTex(mainSRV, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncComputeShading, d3d12BarrierAccessShaderRes)
			} else {
				r.closeMainPass()
			}
			r.inComputePass = true
			com2(r.cl, slotCLSetComputeRootSignature, r.dev.rootSig)
			com2(r.cl, slotCLSetPipelineState, r.dev.psoROIBlur)
			for ; i < batchEnd; i++ {
				bp := &plan.Passes[i]
				if bp.TargetIdx >= 0 && int(bp.TargetIdx) < nTargets && plan.Targets[bp.TargetIdx].Width > 0 && plan.Targets[bp.TargetIdx].Height > 0 {
					if r.targetSkipped[bp.TargetIdx] {
						if isBackdropBlurPass(sc, plan, i) && r.backdropCount < 7 {
							r.backdropCount++
						}
						continue
					}
					r.encodeROIBlur(mainSRV, mainOffX, mainOffY, sc, plan, i, slot, plan.Targets[bp.TargetIdx], bp, scale, seq, &stats)
					stats.BlurPasses++
				}
			}
			r.inComputePass = false
			i--
		case gpu.RDGPassExport:
			if hasTgt && plan.Targets[p.TargetIdx].ExportID != 0 && plan.Targets[p.TargetIdx].Width > 0 && plan.Targets[p.TargetIdx].Height > 0 {
				exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
				if !exportOnly && p.SecondaryTargetIdx < 0 {
					r.ensureMainPass(target, &mainOpened, partialDirty, sc, psos.clear, vpW, vpH, &stats)
				}
				r.closeMainPass()
				r.encodeExportPass(target, p, plan.Targets[p.TargetIdx], sc, plan, slot, psos, useCPU, vpW, vpH, scale, seq, &stats, res)
			}
		case gpu.RDGPassScratchGroup:
			r.encodeScratchGroupComposite(target, &mainOpened, partialDirty, activeDirty, p, sc, plan, slot, psos, vpW, vpH, scale, seq, &stats)
		case gpu.RDGPassMainRender:
			if hasTgt {
				if r.targetSkipped[p.TargetIdx] {
					continue
				}
				r.closeMainPass()
				td := plan.Targets[p.TargetIdx]
				if td.Storage == gpu.RDGStoragePerGroup || td.Storage == gpu.RDGStorageCache {
					var rt *gpuTex
					var needsClear bool
					if td.Storage == gpu.RDGStorageCache {
						rt, needsClear = r.allocCacheTex(td, scale, seq)
					} else {
						rt, needsClear = r.allocPerGroupTex(p.TargetIdx, int(max(td.Width, 1)), int(max(td.Height, 1)), seq)
					}
					if rt != nil && rt.res != 0 {
						r.transitionTex(rt, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
						var ccPtr *[4]float32
						if needsClear {
							var zc [4]float32
							ccPtr = &zc
						}
						r.beginRenderPass(rt, ccPtr, false, false, false)
						uni := frameUniformsGPU{
							ItemCount: nItems, SpanCount: nSpans, VPW: vpW, VPH: vpH, Scale: scale,
							OriginX: float32(p.CopyROI.X), OriginY: float32(p.CopyROI.Y),
							TargetW: float32(rt.w) / scale, TargetH: float32(rt.h) / scale,
							BackdropCount: r.backdropCount, SceneFlags: sceneFlags,
						}
						r.encodeSpanRange(rt, nil, nil, sc, useCPU, p, slot, psos, psos.unifiedNoDepth, 0, psos.backdropNoDepth, uni, false, seq, &stats, res)
						r.endRenderPass()
						r.transitionTex(rt, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
					}
				} else {
					i = r.renderScratchBatch(plan, i, sc, useCPU, slot, psos, psos.unifiedNoDepth, vpW, vpH, scale, sceneFlags, seq, &stats, res)
				}
				continue
			}
			r.ensureMainPass(target, &mainOpened, partialDirty, sc, psos.clear, vpW, vpH, &stats)
			uni := frameUniformsGPU{ItemCount: nItems, SpanCount: nSpans, VPW: vpW, VPH: vpH, Scale: scale, DirtyRectCount: dirtyCount, TargetW: float32(target.w) / scale, TargetH: float32(target.h) / scale, BackdropCount: r.backdropCount, SceneFlags: sceneFlags}
			uniPSO, ezPSO, backdropPSO := psos.unified, psos.earlyZ, psos.backdrop
			if tinyNoDepth {
				uniPSO, ezPSO, backdropPSO = psos.unifiedNoDepth, 0, psos.backdropNoDepth
			}
			r.encodeSpanRange(target, nil, target, sc, useCPU, p, slot, psos, uniPSO, ezPSO, backdropPSO, uni, partialDirty, seq, &stats, res)
		}
	}
	if !mainOpened && !dirtyEmpty {
		r.ensureMainPass(target, &mainOpened, partialDirty, sc, psos.clear, vpW, vpH, &stats)
	}
	r.closeMainPass()
	if !r.isOffscr {
		r.transitionTex(target, d3d12ResStatePresent, d3d12BarrierLayoutPresent, d3d12BarrierSyncNone, d3d12BarrierAccessCommon)
	} else {
		r.transitionTex(target, d3d12ResStateCommon, d3d12BarrierLayoutCommon, d3d12BarrierSyncAll, d3d12BarrierAccessCommon)
	}
	if r.frameAllocFailed || (r.store != nil && r.store.allocFailed) {
		return stats, r.checkFrameAllocError("frame resource")
	}
	completed = true
	stats.EncodeNS = time.Since(tStart).Nanoseconds()
	r.lastCPUEncodeUS = float64(stats.EncodeNS) / 1000.0
	stats.CPUEncodeUS = r.lastCPUEncodeUS
	stats.GPUDurationUS = r.lastGPUDurationUS
	return stats, nil
}

func (r *Renderer) checkFrameAllocError(op string) error {
	if r != nil && r.dev != nil && (r.dev.fastIsLost() || r.dev.DeviceRemovedReason() != 0) {
		r.dev.MarkLost()
		return gpu.ErrDeviceLost
	}
	return fmt.Errorf("d3d12: %s allocation failed", op)
}

func (r *Renderer) writeCBV(slot *frameSlot, src unsafe.Pointer, sz uintptr) (uint64, bool) {
	va, ok := slot.cbv.allocWrite(r.dev.dev, src, sz)
	if !ok || va == 0 {
		r.frameAllocFailed = true
		return 0, false
	}
	return va, true
}

func (r *Renderer) abortFrame() {
	if r == nil || !r.hasPendingSubmit {
		return
	}
	r.slots[r.curSlot].upload.Invalidate()
	if r.inGraphicsPass {
		r.endRenderPass()
	}
	r.mainPassOpen = false
	r.inGraphicsPass, r.inComputePass, r.frameAllocFailed = false, false, false
	if r.cl != 0 {
		_ = com1(r.cl, slotCLClose)
	}
	if r.store != nil {
		r.store.cl = 0
		r.store.dirtyTexs = r.store.dirtyTexs[:0]
		r.store.allocFailed = false
	}
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.retireOverflowPools(r.fenceSeq.Load())
	r.hasPendingSubmit, r.waitFences, r.pendingExportSigVal, r.needFullFrame = false, r.waitFences[:0], 0, true
	r.pendingBackBufIdx, r.pendingPartialDirty = -1, false
	r.setRenderBusy(false)
}

func (r *Renderer) transitionTex(t *gpuTex, wantState, wantLayout, syncAfter, accessAfter uint32) {
	if t == nil || t.res == 0 {
		return
	}
	if r.dev.enhancedBarriers && r.cl7 != 0 {
		if t.curLayout == wantLayout {
			return
		}
		tb := d3d12TextureBarrier{
			SyncBefore:   d3d12BarrierSyncAll,
			SyncAfter:    syncAfter,
			AccessBefore: d3d12BarrierAccessCommon,
			AccessAfter:  accessAfter,
			LayoutBefore: t.curLayout,
			LayoutAfter:  wantLayout,
			Resource:     t.res,
			Subresources: d3d12BarrierSubresourceRange{IndexOrFirstMipLevel: 0xFFFFFFFF},
		}
		bg := d3d12BarrierGroup{Type: d3d12BarrierTypeTexture, NumBarriers: 1, Barriers: unsafe.Pointer(&tb)}
		com3(r.cl7, slotCLBarrier, 1, uintptr(unsafe.Pointer(&bg)))
		t.curLayout, t.curState = wantLayout, wantState
		return
	}
	transitionLegacy(r.cl, t.res, &t.curState, wantState)
	t.curLayout = wantLayout
}

func (r *Renderer) transitionBuf(b *gpuBuf, wantState uint32) {
	if b == nil || b.res == 0 || b.curState == wantState {
		return
	}
	transitionLegacy(r.cl, b.res, &b.curState, wantState)
}

func (r *Renderer) transitionBufs(bufs []*gpuBuf, states []uint32) {
	var bars [24]d3d12ResourceBarrier
	n := 0
	for i, b := range bufs {
		if b == nil || b.res == 0 || b.curState == states[i] {
			continue
		}
		bars[n] = d3d12ResourceBarrier{
			Transition: d3d12ResourceTransitionBarrier{
				Resource: b.res, Subresource: 0xFFFFFFFF, StateBefore: b.curState, StateAfter: states[i],
			},
		}
		b.curState = states[i]
		n++
		if n == len(bars) {
			com3(r.cl, slotCLResourceBarrier, uintptr(n), uintptr(unsafe.Pointer(&bars[0])))
			n = 0
		}
	}
	if n > 0 {
		com3(r.cl, slotCLResourceBarrier, uintptr(n), uintptr(unsafe.Pointer(&bars[0])))
	}
}

func (r *Renderer) flushBufferStaging(slot *frameSlot) {
	if len(slot.stageCopies) == 0 {
		return
	}
	var pending [24]*gpuBuf
	var toCopy [24]uint32
	var toRead [24]uint32
	np := 0
	for i := range slot.stageCopies {
		b := slot.stageCopies[i].dst
		if b != nil && b.res != 0 && !b.inFlushBatch && np < len(pending) {
			b.inFlushBatch = true
			pending[np] = b
			toCopy[np] = d3d12ResStateCopyDest
			toRead[np] = d3d12ResStateAllShaderRes
			np++
		}
	}
	if np == 0 {
		slot.stageCopies = slot.stageCopies[:0]
		return
	}
	r.transitionBufs(pending[:np], toCopy[:np])
	for i := range slot.stageCopies {
		c := slot.stageCopies[i]
		if c.dst != nil && c.dst.res != 0 && c.srcRes != 0 && c.size > 0 {
			com6(r.cl, slotCLCopyBufferRegion, c.dst.res, uintptr(c.dstOff), c.srcRes, uintptr(c.srcOff), uintptr(c.size))
		}
	}
	r.transitionBufs(pending[:np], toRead[:np])
	for i := range np {
		pending[i].inFlushBatch = false
	}
	slot.stageCopies = slot.stageCopies[:0]
}

func (r *Renderer) copyDescToActiveHeap(dstShaderIdx, srcCPUIdx uint32) {
	if srcCPUIdx == 0 || srcCPUIdx == invalidDescIdx {
		srcCPUIdx = r.store.zeroTex.srvIdx
	}
	if srcCPUIdx == 0 || srcCPUIdx == invalidDescIdx || r.activeSRVPool == nil {
		return
	}
	com5(r.dev.dev, slotDevCopyDescriptorsSimple, 1, r.activeSRVPool.cpuAt(dstShaderIdx), r.cpuSRVPool.cpuAt(srcCPUIdx), d3d12DescHeapTypeCBVSRVUAV)
}

func (r *Renderer) allocDynDesc(slot *frameSlot, n uint32) uint32 {
	if idx, ok := r.activeSRVPool.allocDyn(n); ok {
		return idx
	}
	// Allocate a fresh shader-visible overflow heap chunk, populate slot static tables
	// (27 buffer descriptors + 96 texture SRVs from CPU staging heap), bind it, and rebind root tables.
	ovCap := max(uint32(shaderVisDescHeapCap), uint32(heapOffCountPerSlot)+n+64)
	ov, err := newDescPool(r.dev.dev, d3d12DescHeapTypeCBVSRVUAV, ovCap, true, 0, heapOffCountPerSlot, 1)
	if err != nil {
		return invalidDescIdx
	}
	ov.resetDynSlot(0)
	if slot != nil {
		slot.writeDescriptorsForce(r.dev.dev, ov.cpuStart, ov.inc, 0)
	}
	r.activeSRVPool = ov
	r.lastSlotHeapBase = 0
	r.overflowSRVPools = append(r.overflowSRVPools, ov)
	for i := 0; i < maxTexTableSlots; {
		srcStart := r.texTableHost[i]
		if srcStart == 0 || srcStart == invalidDescIdx {
			srcStart = r.store.zeroTex.srvIdx
		}
		if srcStart == 0 || srcStart == invalidDescIdx {
			i++
			continue
		}
		run := 1
		for i+run < maxTexTableSlots {
			nxt := r.texTableHost[i+run]
			if nxt == 0 || nxt == invalidDescIdx {
				nxt = r.store.zeroTex.srvIdx
			}
			if nxt != srcStart+uint32(run) {
				break
			}
			run++
		}
		com5(r.dev.dev, slotDevCopyDescriptorsSimple, uintptr(run), ov.cpuAt(heapOffTexTableStart+uint32(i)), r.cpuSRVPool.cpuAt(srcStart), d3d12DescHeapTypeCBVSRVUAV)
		i += run
	}
	com3(r.cl, slotCLSetDescriptorHeaps, 1, uintptr(unsafe.Pointer(&ov.heap)))
	if r.inGraphicsPass {
		com3(r.cl, slotCLSetGraphicsRootDescTable, 2, uintptr(ov.gpuAt(0)))
		com3(r.cl, slotCLSetGraphicsRootDescTable, 6, uintptr(ov.gpuAt(heapOffTexTableStart)))
	}
	if r.inComputePass {
		com3(r.cl, slotCLSetComputeRootDescTable, 2, uintptr(ov.gpuAt(0)))
		com3(r.cl, slotCLSetComputeRootDescTable, 3, uintptr(ov.gpuAt(heapOffCullCountsUAV)))
	}
	idx, _ := ov.allocDyn(n)
	return idx
}

func (r *Renderer) bindPassTextures(slot *frameSlot, t0, t1, t2, t3 uint32) uint64 {
	base := r.allocDynDesc(slot, 4)
	if base == invalidDescIdx {
		r.frameAllocFailed = true
		return 0
	}
	r.copyDescToActiveHeap(base+0, t0)
	r.copyDescToActiveHeap(base+1, t1)
	r.copyDescToActiveHeap(base+2, t2)
	r.copyDescToActiveHeap(base+3, t3)
	return r.activeSRVPool.gpuAt(base)
}

func (r *Renderer) beginRenderPass(rt *gpuTex, clearColor *[4]float32, useDepth, clearDepth, preserveDepth bool) {
	rtvCPU := uint64(r.rtvPool.cpuAt(rt.rtvIdx))
	var dsvPtr uintptr
	if useDepth && r.depthDSV != 0 && r.depthTex.res != 0 {
		dsvPtr = r.dsvPool.cpuAt(r.depthDSV)
	}
	if r.cl4 != 0 {
		rtBeg := d3d12RenderPassBeginningAccess{Type: d3d12RenderPassBegPreserve}
		if clearColor != nil {
			rtBeg.Type = d3d12RenderPassBegClear
			rtBeg.ClearValue = d3d12ClearValue{Format: rt.fmt, Color: *clearColor}
		}
		rtDesc := d3d12RenderPassRenderTargetDesc{
			CPUDesc:         rtvCPU,
			BeginningAccess: rtBeg,
			EndingAccess:    d3d12RenderPassEndingAccess{Type: d3d12RenderPassEndPreserve},
		}
		var dsDesc d3d12RenderPassDepthStencilDesc
		var dsPtr *d3d12RenderPassDepthStencilDesc
		if useDepth && dsvPtr != 0 {
			dsBeg := d3d12RenderPassBeginningAccess{Type: d3d12RenderPassBegPreserve}
			if clearDepth {
				dsBeg.Type = d3d12RenderPassBegClear
				dsBeg.ClearValue = d3d12ClearValue{Format: dxgiFormatD32Float, Color: [4]float32{1.0, 0, 0, 0}}
			}
			dsEndType := uint32(d3d12RenderPassEndDiscard)
			if preserveDepth {
				dsEndType = d3d12RenderPassEndPreserve
			}
			dsDesc = d3d12RenderPassDepthStencilDesc{
				CPUDesc:                uint64(dsvPtr),
				DepthBeginningAccess:   dsBeg,
				StencilBeginningAccess: d3d12RenderPassBeginningAccess{Type: d3d12RenderPassBegNoAccess},
				DepthEndingAccess:      d3d12RenderPassEndingAccess{Type: dsEndType},
				StencilEndingAccess:    d3d12RenderPassEndingAccess{Type: d3d12RenderPassEndNoAccess},
			}
			dsPtr = &dsDesc
		}
		com5(r.cl4, slotCLBeginRenderPass, 1, uintptr(unsafe.Pointer(&rtDesc)), uintptr(unsafe.Pointer(dsPtr)), 0)
	} else {
		com5(r.cl, slotCLOMSetRenderTargets, 1, uintptr(unsafe.Pointer(&rtvCPU)), 0, dsvPtr)
		if clearColor != nil {
			com5(r.cl, slotCLClearRenderTargetView, uintptr(rtvCPU), uintptr(unsafe.Pointer(&clearColor[0])), 0, 0)
		}
		if useDepth && clearDepth && dsvPtr != 0 {
			comClearDepthStencilView(r.cl, dsvPtr, 1, 1.0, 0, 0, 0)
		}
	}
	r.setViewportAndScissor(0, 0, rt.w, rt.h)
	com2(r.cl, slotCLIASetPrimitiveTopology, d3dPrimTopoTriangleStrip)
	com2(r.cl, slotCLSetGraphicsRootSignature, r.dev.rootSig)
	com3(r.cl, slotCLSetGraphicsRootDescTable, 2, uintptr(r.activeSRVPool.gpuAt(r.lastSlotHeapBase)))
	com3(r.cl, slotCLSetGraphicsRootDescTable, 6, uintptr(r.activeSRVPool.gpuAt(r.lastSlotHeapBase+heapOffTexTableStart)))
	r.inGraphicsPass = true
}

func (r *Renderer) endRenderPass() {
	r.inGraphicsPass = false
	if r.cl4 != 0 {
		com1(r.cl4, slotCLEndRenderPass)
	}
}

func (r *Renderer) setViewportAndScissor(x, y, w, h int) {
	vp := d3d12Viewport{TopLeftX: float32(x), TopLeftY: float32(y), Width: float32(w), Height: float32(h), MaxD: 1.0}
	sc := d3d12Rect{Left: int32(x), Top: int32(y), Right: int32(x + w), Bottom: int32(y + h)}
	com3(r.cl, slotCLRSSetViewports, 1, uintptr(unsafe.Pointer(&vp)))
	com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&sc)))
}

func (r *Renderer) ensureMainPass(target *gpuTex, mainOpened *bool, partialDirty bool, sc *scene.GPUScene, clearPSO uintptr, vpW, vpH float32, stats *gpu.FrameStats) {
	if r.mainPassOpen {
		return
	}
	firstOpen := !*mainOpened
	*mainOpened = true
	r.mainPassOpen = true
	r.transitionTex(target, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
	var ccPtr *[4]float32
	if firstOpen && !partialDirty {
		cc := sc.ClearColor
		ccPtr = &cc
	}
	r.beginRenderPass(target, ccPtr, r.mainUseDepth, firstOpen && r.mainUseDepth, r.mainPreserveDepth)
	if firstOpen && partialDirty && clearPSO != 0 {
		r.clearDirtyRects(clearPSO, sc, vpW, vpH, stats)
	}
}

func (r *Renderer) closeMainPass() {
	if !r.mainPassOpen {
		return
	}
	r.endRenderPass()
	r.mainPassOpen = false
}

func (r *Renderer) clearDirtyRects(clearPSO uintptr, sc *scene.GPUScene, _, _ float32, stats *gpu.FrameStats) {
	if len(r.dirtyPxRects) == 0 {
		return
	}
	slot := &r.slots[r.curSlot]
	com2(r.cl, slotCLSetPipelineState, clearPSO)
	fw, fh := float32(r.width), float32(r.height)
	for _, pr := range r.dirtyPxRects {
		rc := d3d12Rect{Left: int32(pr.Min.X), Top: int32(pr.Min.Y), Right: int32(pr.Max.X), Bottom: int32(pr.Max.Y)}
		if rc.Right <= rc.Left || rc.Bottom <= rc.Top {
			continue
		}
		com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&rc)))
		cu := clearUniformsGPU{
			RectDIP: [4]float32{float32(rc.Left), float32(rc.Top), float32(rc.Right - rc.Left), float32(rc.Bottom - rc.Top)},
			Color:   sc.ClearColor,
			VPW:     fw,
			VPH:     fh,
		}
		va, ok := r.writeCBV(slot, unsafe.Pointer(&cu), unsafe.Sizeof(cu))
		if !ok {
			break
		}
		com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
		com5(r.cl, slotCLDrawInstanced, 4, 1, 0, 0)
		stats.Draws++
	}
	full := d3d12Rect{Right: int32(r.width), Bottom: int32(r.height)}
	com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&full)))
}

func (r *Renderer) renderScratchBatch(plan *gpu.RDGPlan, start int, sc *scene.GPUScene, useCPU bool, slot *frameSlot, psos *corePSOSet, uniPSO uintptr, vpW, vpH, scale float32, sceneFlags uint32, seq uint64, stats *gpu.FrameStats, res gpu.Resources) int {
	end, maxW, maxH := start, 64, 64
	for _, td := range plan.Targets {
		if td.Storage == gpu.RDGStorageScratchAtlas && (td.TempSlotRect.W > 0 || td.TempSlotRect.H > 0) {
			sr := td.TempSlotRect
			maxW, maxH = max(maxW, int(math.Ceil(sr.X+sr.W))), max(maxH, int(math.Ceil(sr.Y+sr.H)))
		}
	}
	maxW, maxH = (maxW+63)&^63, (maxH+63)&^63
	anyActive := false
	for ; end < len(plan.Passes); end++ {
		p := &plan.Passes[end]
		if p.Kind != gpu.RDGPassMainRender || p.TargetIdx < 0 || int(p.TargetIdx) >= len(plan.Targets) || plan.Targets[p.TargetIdx].Storage != gpu.RDGStorageScratchAtlas {
			break
		}
		if !r.targetSkipped[p.TargetIdx] {
			anyActive = true
		}
	}
	if !anyActive {
		return end - 1
	}
	if r.ensureTransientTex(&r.scratchTex, maxW, maxH, r.pixelFmt, d3d12ResFlagAllowRenderTarget, seq) {
		r.scratchCleared = false
	}
	if r.scratchTex.res == 0 {
		return end - 1
	}
	r.transitionTex(&r.scratchTex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
	var ccPtr *[4]float32
	if !r.scratchCleared {
		var zc [4]float32
		ccPtr = &zc
		r.scratchCleared = true
	}
	r.beginRenderPass(&r.scratchTex, ccPtr, false, false, false)
	for idx := start; idx < end; idx++ {
		p := &plan.Passes[idx]
		if int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx] {
			continue
		}
		sr := plan.Targets[p.TargetIdx].TempSlotRect
		var sciss *d3d12Rect
		if sr.W > 0 && sr.H > 0 {
			rc := d3d12Rect{
				Left: max(int32(math.Floor(sr.X)), 0), Top: max(int32(math.Floor(sr.Y)), 0),
				Right: min(int32(math.Ceil(sr.X+sr.W)), int32(r.scratchTex.w)), Bottom: min(int32(math.Ceil(sr.Y+sr.H)), int32(r.scratchTex.h)),
			}
			sciss = &rc
			com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&rc)))
		}
		uni := frameUniformsGPU{
			ItemCount: uint32(len(sc.Items)), SpanCount: uint32(len(sc.Spans)), VPW: vpW, VPH: vpH, Scale: scale,
			OriginX: float32(p.CopyROI.X), OriginY: float32(p.CopyROI.Y),
			TargetW: float32(r.scratchTex.w) / scale, TargetH: float32(r.scratchTex.h) / scale,
			DstOffX: float32(sr.X) / scale, DstOffY: float32(sr.Y) / scale,
			BackdropCount: r.backdropCount, SceneFlags: sceneFlags,
		}
		r.encodeSpanRange(&r.scratchTex, sciss, nil, sc, useCPU, p, slot, psos, uniPSO, 0, psos.backdropNoDepth, uni, false, seq, stats, res)
	}
	r.endRenderPass()
	r.transitionTex(&r.scratchTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
	return end - 1
}

func (r *Renderer) scratchAtlasDims(plan *gpu.RDGPlan) (int, int) {
	maxW, maxH := 64, 64
	for _, td := range plan.Targets {
		if td.Storage == gpu.RDGStorageScratchAtlas && (td.TempSlotRect.W > 0 || td.TempSlotRect.H > 0) {
			sr := td.TempSlotRect
			maxW, maxH = max(maxW, int(math.Ceil(sr.X+sr.W))), max(maxH, int(math.Ceil(sr.Y+sr.H)))
		}
	}
	return (maxW + 63) &^ 63, (maxH + 63) &^ 63
}

func (r *Renderer) resolveTargetTex(plan *gpu.RDGPlan, tgtIdx int32, mainTex *gpuTex, scale float32, seq uint64) (*gpuTex, geom.RectF, bool) {
	if tgtIdx >= 0 && int(tgtIdx) < len(plan.Targets) {
		td := plan.Targets[tgtIdx]
		switch td.Storage {
		case gpu.RDGStorageCache:
			if rt, needsClear := r.allocCacheTex(td, scale, seq); rt != nil && rt.res != 0 {
				return rt, td.ROI, needsClear
			}
		case gpu.RDGStoragePerGroup:
			if rt, needsClear := r.allocPerGroupTex(tgtIdx, int(max(td.Width, 1)), int(max(td.Height, 1)), seq); rt != nil && rt.res != 0 {
				return rt, td.ROI, needsClear
			}
		case gpu.RDGStorageScratchAtlas:
			maxW, maxH := r.scratchAtlasDims(plan)
			if r.ensureTransientTex(&r.scratchTex, maxW, maxH, r.pixelFmt, d3d12ResFlagAllowRenderTarget, seq) {
				r.scratchCleared = false
			}
			if r.scratchTex.res != 0 {
				needsClear := !r.scratchCleared
				r.scratchCleared = true
				return &r.scratchTex, td.ROI, needsClear
			}
		}
	}
	return mainTex, geom.RectF{}, false
}

func validTexRect(t *gpuTex, fbW, fbH int) geom.RectF {
	vw, vh := t.validW, t.validH
	if vw <= 0 || vh <= 0 {
		vw, vh = fbW, fbH
	}
	return geom.RectF{W: float64(vw), H: float64(vh)}
}

func (r *Renderer) cacheTexForTarget(plan *gpu.RDGPlan, tgtIdx int32, seq uint64) *gpuTex {
	if tgtIdx < 0 || int(tgtIdx) >= len(plan.Targets) {
		return nil
	}
	key := plan.Targets[tgtIdx].CacheKey
	if key == 0 {
		return nil
	}
	if crt := r.cacheRTs[key]; crt != nil && crt.tex.res != 0 && crt.lastUsed == seq {
		return &crt.tex
	}
	return nil
}

func (r *Renderer) allocCacheTex(td gpu.RDGTargetDesc, scale float32, seq uint64) (*gpuTex, bool) {
	if r.cacheRTs == nil {
		r.cacheRTs = make(map[uint64]*cachedD3D12RT, 8)
	}
	crt := r.cacheRTs[td.CacheKey]
	if crt == nil {
		crt = &cachedD3D12RT{}
		r.cacheRTs[td.CacheKey] = crt
	}
	wasCurFrame := crt.tex.res != 0 && crt.tex.frameSeq == seq
	pw, ph := int(max(td.Width, 1)), int(max(td.Height, 1))
	realloc := r.ensureTransientTex(&crt.tex, pw, ph, r.pixelFmt, d3d12ResFlagAllowRenderTarget, seq)
	if crt.tex.res != 0 {
		crt.tex.validW, crt.tex.validH, crt.tex.frameSeq = pw, ph, seq
		crt.gen, crt.scale, crt.lastUsed = td.CacheGen, scale, seq
	}
	return &crt.tex, realloc || !wasCurFrame
}

func (r *Renderer) encodeScratchGroupComposite(target *gpuTex, mainOpened *bool, partialDirty bool, activeDirty []geom.RectF, p *gpu.RDGPass, sc *scene.GPUScene, plan *gpu.RDGPlan, slot *frameSlot, psos *corePSOSet, vpW, vpH, scale float32, seq uint64, stats *gpu.FrameStats) {
	alpha, cf, isMask := float32(1), [4]float32{}, false
	if p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) {
		op := sc.LayerOps[p.LayerOpIdx]
		alpha, cf, isMask = min(max(op.Opacity, 0), 1), op.ColorFilter, op.Kind == scene.LayerOpMaskBegin
	}
	if isMask {
		return
	}
	dstIsMain := p.DstTargetIdx < 0 || (int(p.DstTargetIdx) < len(plan.Targets) && plan.Targets[p.DstTargetIdx].Memoryless)
	if p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx] {
		return
	}
	if !dstIsMain && p.DstTargetIdx >= 0 && int(p.DstTargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.DstTargetIdx] {
		return
	}
	if partialDirty && dstIsMain && len(activeDirty) > 0 && !rectOverlapsDirty(p.CopyROI, activeDirty) {
		return
	}
	var srcTD gpu.RDGTargetDesc
	hasSrcTD := p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets)
	if hasSrcTD {
		srcTD = plan.Targets[p.TargetIdx]
	}
	srcTex, atlasRect := &r.store.zeroTex, geom.RectF{W: 1, H: 1}
	scratchW, scratchH := float32(1), float32(1)
	if bt := r.blurTexForTarget(p.TargetIdx, seq); bt != nil {
		srcTex, atlasRect, scratchW, scratchH = bt, validTexRect(bt, bt.w, bt.h), float32(bt.w), float32(bt.h)
	} else if ct := r.cacheTexForTarget(plan, p.TargetIdx, seq); ct != nil {
		srcTex, atlasRect, scratchW, scratchH = ct, validTexRect(ct, ct.w, ct.h), float32(ct.w), float32(ct.h)
	} else if hasSrcTD && srcTD.Storage == gpu.RDGStoragePerGroup {
		if pgt := r.perGroupTexForTarget(p.TargetIdx, seq); pgt != nil {
			srcTex, atlasRect, scratchW, scratchH = pgt, validTexRect(pgt, int(srcTD.Width), int(srcTD.Height)), float32(pgt.w), float32(pgt.h)
		}
	} else if hasSrcTD && srcTD.Storage == gpu.RDGStorageScratchAtlas && srcTD.HasDraws && r.scratchCleared && r.scratchTex.res != 0 {
		srcTex, atlasRect, scratchW, scratchH = &r.scratchTex, p.AtlasSlotRect, float32(r.scratchTex.w), float32(r.scratchTex.h)
	}
	if srcTex == nil || srcTex.res == 0 {
		return
	}

	var maskTexPtr *gpuTex
	maskTex, maskRect := r.store.zeroTex, geom.RectF{W: 1, H: 1}
	if p.Mask != scene.MaskNone && p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		mtd := plan.Targets[p.SecondaryTargetIdx]
		if mtd.Storage == gpu.RDGStoragePerGroup {
			if mt := r.perGroupTexForTarget(p.SecondaryTargetIdx, seq); mt != nil {
				maskTexPtr = mt
				maskTex, maskRect = *mt, validTexRect(mt, int(mtd.Width), int(mtd.Height))
			}
		} else if mtd.Storage == gpu.RDGStorageCache {
			if mct := r.cacheTexForTarget(plan, p.SecondaryTargetIdx, seq); mct != nil {
				maskTexPtr = mct
				maskTex, maskRect = *mct, validTexRect(mct, int(mtd.Width), int(mtd.Height))
			}
		} else if mtd.Storage == gpu.RDGStorageScratchAtlas && mtd.HasDraws && r.scratchCleared && r.scratchTex.res != 0 {
			maskTexPtr = &r.scratchTex
			maskTex, maskRect = r.scratchTex, p.MaskSlotRect
		}
	}

	dstTex, parentROI, dstNeedsClear := r.resolveTargetTex(plan, p.DstTargetIdx, target, scale, seq)
	// Guard against D3D12 RTV+SRV simultaneous binding hazard on the same subresource.
	if srcTex == dstTex || maskTexPtr == dstTex {
		if dstNeedsClear {
			if srcTex == dstTex {
				srcTex, atlasRect, scratchW, scratchH = &r.store.zeroTex, geom.RectF{W: 1, H: 1}, 1, 1
			}
			if maskTexPtr == dstTex {
				maskTexPtr, maskTex, maskRect = nil, r.store.zeroTex, geom.RectF{W: 1, H: 1}
			}
		} else {
			r.closeMainPass()
			r.ensureTransientTex(&r.swapCopyTex, max(dstTex.w, 64), max(dstTex.h, 64), r.pixelFmt, d3d12ResFlagNone, seq)
			if r.swapCopyTex.res != 0 {
				r.copyTexBox(&r.swapCopyTex, dstTex, 0, 0, dstTex.w, dstTex.h)
				r.transitionTex(&r.swapCopyTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
				if srcTex == dstTex {
					srcTex, scratchW, scratchH = &r.swapCopyTex, float32(r.swapCopyTex.w), float32(r.swapCopyTex.h)
				}
				if maskTexPtr == dstTex {
					maskTexPtr, maskTex = &r.swapCopyTex, r.swapCopyTex
				}
			}
		}
	}
	dstOffPxX, dstOffPxY := p.CopyROI.X*float64(scale), p.CopyROI.Y*float64(scale)
	dstVPW, dstVPH := float32(dstTex.w)/scale, float32(dstTex.h)/scale
	dstRectDIP := geom.RectF{X: p.CopyROI.X, Y: p.CopyROI.Y, W: p.CopyROI.W, H: p.CopyROI.H}
	if dstTex != target && p.DstTargetIdx >= 0 {
		dstOffPxX, dstOffPxY = (p.CopyROI.X-parentROI.X)*float64(scale), (p.CopyROI.Y-parentROI.Y)*float64(scale)
		if dstTex == &r.scratchTex && int(p.DstTargetIdx) < len(plan.Targets) {
			sr := plan.Targets[p.DstTargetIdx].TempSlotRect
			dstOffPxX, dstOffPxY = dstOffPxX+sr.X, dstOffPxY+sr.Y
		}
		dstRectDIP = geom.RectF{X: dstOffPxX / float64(scale), Y: dstOffPxY / float64(scale), W: p.CopyROI.W, H: p.CopyROI.H}
	}
	roiW := max(int(math.Ceil(p.CopyROI.W*float64(scale)-1e-4)), 1)
	roiH := max(int(math.Ceil(p.CopyROI.H*float64(scale)-1e-4)), 1)
	srcX := max(int(math.Floor(dstOffPxX+1e-4)), 0)
	srcY := max(int(math.Floor(dstOffPxY+1e-4)), 0)
	endX := min(int(math.Ceil(dstOffPxX+float64(roiW)-1e-4)), dstTex.w)
	endY := min(int(math.Ceil(dstOffPxY+float64(roiH)-1e-4)), dstTex.h)
	copyW := endX - srcX
	copyH := endY - srcY
	if copyW <= 0 || copyH <= 0 {
		return
	}

	useHWBlend := p.Blend == scene.BlendNormal
	needSrcBarrier := srcTex.curState != d3d12ResStateAllShaderRes || (maskTexPtr != nil && maskTexPtr.curState != d3d12ResStateAllShaderRes)
	pso := psos.layerNormal
	var dstCopySRV uint32

	if useHWBlend && dstTex == target {
		// Hardware-blended BlendNormal directly on the open main render pass:
		// zero dstCopyTex copy and zero render-pass break when inputs are already SRV.
		if needSrcBarrier {
			r.closeMainPass()
			r.transitionTex(srcTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
			if maskTexPtr != nil {
				r.transitionTex(maskTexPtr, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
			}
		}
		r.ensureMainPass(target, mainOpened, partialDirty, sc, psos.clear, vpW, vpH, stats)
	} else {
		if dstTex == target {
			r.ensureMainPass(target, mainOpened, partialDirty, sc, psos.clear, vpW, vpH, stats)
		}
		r.closeMainPass()
		r.transitionTex(srcTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
		if maskTexPtr != nil {
			r.transitionTex(maskTexPtr, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
		}
		if !useHWBlend {
			pso = psos.layerScratch
			if dstNeedsClear {
				r.transitionTex(dstTex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
				var zc [4]float32
				r.beginRenderPass(dstTex, &zc, false, false, false)
				r.endRenderPass()
				dstNeedsClear = false
			}
			r.ensureTransientTex(&r.dstCopyTex, max(copyW, 64), max(copyH, 64), r.pixelFmt, d3d12ResFlagNone, seq)
			if r.dstCopyTex.res == 0 {
				return
			}
			r.copyTexBox(&r.dstCopyTex, dstTex, srcX, srcY, copyW, copyH)
			r.transitionTex(&r.dstCopyTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
			dstCopySRV = r.dstCopyTex.srvIdx
		}
		r.transitionTex(dstTex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
		useMainDepth := dstTex == target && r.mainUseDepth
		var dstCC *[4]float32
		if dstNeedsClear {
			var zc [4]float32
			dstCC = &zc
		}
		r.beginRenderPass(dstTex, dstCC, useMainDepth, false, dstTex == target && r.mainPreserveDepth)
		if dstTex == target {
			r.mainPassOpen = true
		}
	}

	gop := groupOpUniformsGPU{
		Rect:        [4]float32{float32(dstRectDIP.X), float32(dstRectDIP.Y), float32(dstRectDIP.W), float32(dstRectDIP.H)},
		AtlasRect:   [4]float32{float32(atlasRect.X), float32(atlasRect.Y), float32(atlasRect.W), float32(atlasRect.H)},
		MaskRect:    [4]float32{float32(maskRect.X), float32(maskRect.Y), float32(maskRect.W), float32(maskRect.H)},
		ColorFilter: cf, VPW: dstVPW, VPH: dstVPH, Alpha: alpha,
		BlendMode: uint32(p.Blend), MaskMode: uint32(p.Mask),
		ScratchW: scratchW, ScratchH: scratchH, EffectPad: float32(p.EffectPad),
	}
	va, ok := r.writeCBV(slot, unsafe.Pointer(&gop), unsafe.Sizeof(gop))
	texGPU := uint64(0)
	if ok {
		texGPU = r.bindPassTextures(slot, srcTex.srvIdx, maskTex.srvIdx, dstCopySRV, 0)
	}
	if !ok || texGPU == 0 {
		if dstTex != target {
			r.endRenderPass()
			r.transitionTex(dstTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
		}
		return
	}
	com2(r.cl, slotCLSetPipelineState, pso)
	com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
	com3(r.cl, slotCLSetGraphicsRootDescTable, 4, uintptr(texGPU))
	idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisAllSRV, 0, 0, 0, uint32(srcX), uint32(srcY)}
	com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)

	rc := d3d12Rect{Left: int32(srcX), Top: int32(srcY), Right: int32(srcX + copyW), Bottom: int32(srcY + copyH)}
	if partialDirty && dstTex == target && len(r.dirtyPxRects) > 0 {
		for _, pr := range r.dirtyPxRects {
			ir := d3d12Rect{
				Left:   max(rc.Left, int32(pr.Min.X)),
				Top:    max(rc.Top, int32(pr.Min.Y)),
				Right:  min(rc.Right, int32(pr.Max.X)),
				Bottom: min(rc.Bottom, int32(pr.Max.Y)),
			}
			if ir.Right <= ir.Left || ir.Bottom <= ir.Top {
				continue
			}
			com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&ir)))
			com5(r.cl, slotCLDrawInstanced, 4, 1, 0, 0)
			stats.Draws++
		}
	} else {
		com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&rc)))
		com5(r.cl, slotCLDrawInstanced, 4, 1, 0, 0)
		stats.Draws++
	}
	if dstTex != target {
		r.endRenderPass()
		r.transitionTex(dstTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
	} else {
		full := d3d12Rect{Right: int32(dstTex.w), Bottom: int32(dstTex.h)}
		com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&full)))
	}
}

func (r *Renderer) encodeExportPass(target *gpuTex, p *gpu.RDGPass, td gpu.RDGTargetDesc, sc *scene.GPUScene, plan *gpu.RDGPlan, slot *frameSlot, psos *corePSOSet, useCPU bool, vpW, vpH, scale float32, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	w, h := max(int(td.Width), 1), max(int(td.Height), 1)
	ert := r.exportRTs[td.ExportID]
	if ert == nil || ert.tex.w != w || ert.tex.h != h || ert.tex.res == 0 {
		if ert != nil {
			r.retireTex(ert.tex)
		}
		t := createTex2D(r.dev.dev, r.cpuSRVPool, rtvPoolOrNil(r.rtvPool), dxgiFormatB8G8R8A8Unorm, w, h, d3d12ResFlagAllowRenderTarget, d3d12ResStateCommon, d3d12BarrierLayoutCommon, true, d3d12DefaultCompMap4)
		if t.res == 0 {
			return
		}
		ert = &exportRT{tex: t}
		r.exportRTs[td.ExportID] = ert
	}
	if exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly; exportOnly {
		bgraPSOs := psos
		if p.SpanCount > 0 && r.pixelFmt != dxgiFormatB8G8R8A8Unorm {
			var err error
			if bgraPSOs, err = r.dev.ensurePSOSet(dxgiFormatB8G8R8A8Unorm); err != nil {
				return
			}
		}
		r.transitionTex(&ert.tex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
		var zero [4]float32
		r.beginRenderPass(&ert.tex, &zero, false, false, false)
		if p.SpanCount > 0 {
			uni := frameUniformsGPU{
				ItemCount: uint32(len(sc.Items)), SpanCount: uint32(len(sc.Spans)), VPW: vpW, VPH: vpH, Scale: scale,
				OriginX: float32(p.CopyROI.X), OriginY: float32(p.CopyROI.Y),
				TargetW: float32(ert.tex.w) / scale, TargetH: float32(ert.tex.h) / scale, BackdropCount: r.backdropCount,
			}
			r.encodeSpanRange(&ert.tex, nil, target, sc, useCPU, p, slot, bgraPSOs, bgraPSOs.unifiedNoDepth, 0, bgraPSOs.backdropNoDepth, uni, false, seq, stats, res)
		}
		r.endRenderPass()
	} else {
		ex := int(math.Floor(p.CopyROI.X * float64(scale)))
		ey := int(math.Floor(p.CopyROI.Y * float64(scale)))
		var srcTex *gpuTex
		var offX, offY int
		var srcValidW, srcValidH float32
		if p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
			secDesc := plan.Targets[p.SecondaryTargetIdx]
			if bt := r.blurTexForTarget(p.SecondaryTargetIdx, seq); bt != nil {
				srcTex = bt
				ex = int(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(scale)))
				ey = int(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(scale)))
				srcValidW, srcValidH = float32(bt.validW), float32(bt.validH)
			} else if ct := r.cacheTexForTarget(plan, p.SecondaryTargetIdx, seq); ct != nil {
				srcTex = ct
				ex = int(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(scale)))
				ey = int(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(scale)))
				srcValidW, srcValidH = float32(ct.validW), float32(ct.validH)
			} else if pgt := r.perGroupTexForTarget(p.SecondaryTargetIdx, seq); pgt != nil {
				srcTex = pgt
				ex = int(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(scale)))
				ey = int(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(scale)))
				srcValidW, srcValidH = float32(pgt.validW), float32(pgt.validH)
			} else if secDesc.Storage == gpu.RDGStorageScratchAtlas && secDesc.HasDraws && r.scratchCleared && r.scratchTex.res != 0 {
				srcTex = &r.scratchTex
				ex = int(math.Floor(secDesc.TempSlotRect.X)) + int(math.Floor((p.CopyROI.X-secDesc.ROI.X)*float64(scale)))
				ey = int(math.Floor(secDesc.TempSlotRect.Y)) + int(math.Floor((p.CopyROI.Y-secDesc.ROI.Y)*float64(scale)))
				srcValidW, srcValidH = float32(r.scratchTex.w), float32(r.scratchTex.h)
			}
		}
		if srcTex == nil || srcTex.res == 0 {
			srcTex, offX, offY = r.stageMainSRVRegion(target, ex, ey, ert.tex.w, ert.tex.h, seq)
			if srcTex != target && srcTex.validW > 0 && srcTex.validH > 0 {
				srcValidW, srcValidH = float32(srcTex.validW), float32(srcTex.validH)
			} else {
				srcValidW, srcValidH = float32(target.w), float32(target.h)
			}
		}
		r.transitionTex(srcTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
		r.transitionTex(&ert.tex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
		var zero [4]float32
		r.beginRenderPass(&ert.tex, &zero, false, false, false)
		gop := groupOpUniformsGPU{
			Rect:      [4]float32{0, 0, float32(ert.tex.w), float32(ert.tex.h)},
			AtlasRect: [4]float32{float32(ex - offX), float32(ey - offY), float32(ert.tex.w), float32(ert.tex.h)},
			VPW:       float32(ert.tex.w), VPH: float32(ert.tex.h), Alpha: 1,
			ScratchW: srcValidW, ScratchH: srcValidH,
		}
		va, ok := r.writeCBV(slot, unsafe.Pointer(&gop), unsafe.Sizeof(gop))
		texGPU := uint64(0)
		if ok {
			texGPU = r.bindPassTextures(slot, srcTex.srvIdx, 0, 0, 0)
		}
		if ok && texGPU != 0 {
			com2(r.cl, slotCLSetPipelineState, psos.blitBGRA8)
			com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
			com3(r.cl, slotCLSetGraphicsRootDescTable, 4, uintptr(texGPU))
			idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisAllSRV}
			com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
			com5(r.cl, slotCLDrawInstanced, 4, 1, 0, 0)
			stats.Draws++
		}
		r.endRenderPass()
	}
	r.transitionTex(&ert.tex, d3d12ResStateCommon, d3d12BarrierLayoutCommon, d3d12BarrierSyncAll, d3d12BarrierAccessCommon)
	r.pendingExportIDs = append(r.pendingExportIDs, td.ExportID)
}

func isBackdropBlurPass(sc *scene.GPUScene, plan *gpu.RDGPlan, passIdx int) bool {
	p := &plan.Passes[passIdx]
	if p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) {
		op := sc.LayerOps[p.LayerOpIdx]
		if op.Kind == scene.LayerOpBackdrop {
			return true
		}
		if op.Kind == scene.LayerOpEffect && op.Flags&scene.LayerOpFlagStandalone != 0 {
			return true
		}
	}
	if p.SecondaryTargetIdx < 0 {
		return true
	}
	for j := passIdx + 1; j < len(plan.Passes); j++ {
		if plan.Passes[j].Kind == gpu.RDGPassScratchGroup && plan.Passes[j].TargetIdx == p.TargetIdx {
			return false
		}
	}
	return true
}

func rtvPoolOrNil(p *descPool) *descPool { return p }

// computeROIBlurPlan mirrors Metal's exact progressive maxDS cap, numPasses variance
// splitting, and anisotropic sigmaScaleXY math for cs_roi_blur.
func computeROIBlurPlan(srcW, srcH int32, blurRadius, scale float32, progDir [2]float32) (ds, dstW, dstH int32, numPasses int, radPx float32, sigmaScaleXY [2]float32) {
	srcW, srcH = max(srcW, 1), max(srcH, 1)
	radPx = max(blurRadius*scale, 0)
	ds, maxDS := int32(1), int32(8)
	if progDir[0] != 0 || progDir[1] != 0 {
		if radPx <= 24 {
			maxDS = 2
		} else if radPx <= 48 {
			maxDS = 4
		}
	}
	for radPx > 4.5*float32(ds) && ds < maxDS {
		ds *= 2
	}
	dstW, dstH = max((srcW+ds-1)/ds, 1), max((srcH+ds-1)/ds, 1)
	actualDSX := max(float64(srcW)/float64(dstW), 1.0)
	actualDSY := max(float64(srcH)/float64(dstH), 1.0)
	effDS := actualDSX
	if dstW == 1 && dstH > 1 {
		effDS = actualDSY
	} else if dstH > 1 {
		effDS = min(actualDSX, actualDSY)
	}
	numPasses = 1
	for (float64(radPx)*0.5/effDS)/math.Sqrt(float64(numPasses)) > 2.25 && numPasses < 7 {
		numPasses += 2
	}
	invSqrtN := 1.0 / math.Sqrt(float64(numPasses))
	sigmaScaleXY = [2]float32{
		float32(invSqrtN / actualDSX),
		float32(invSqrtN / actualDSY),
	}
	return ds, dstW, dstH, numPasses, radPx, sigmaScaleXY
}

func (r *Renderer) dispatchBlurPass(srcTex, dstTex *gpuTex, slot *frameSlot, ox, oy, srcW, srcH, dstW, dstH int32, radPx float32, sigmaScaleXY [2]float32, roi, layerBounds geom.RectF, progDir [2]float32, progStart float32) bool {
	bp := blurParamsGPU{
		ROIOriginPx:   [2]int32{ox, oy},
		SrcSizePx:     [2]int32{srcW, srcH},
		DstSizePx:     [2]int32{dstW, dstH},
		RadiusPx:      radPx,
		ProgStartFrac: progStart,
		CopyROI:       [4]float32{float32(roi.X), float32(roi.Y), float32(roi.W), float32(roi.H)},
		LayerBounds:   [4]float32{float32(layerBounds.X), float32(layerBounds.Y), float32(layerBounds.W), float32(layerBounds.H)},
		ProgDir:       progDir,
		SigmaScaleXY:  sigmaScaleXY,
	}
	va, ok := r.writeCBV(slot, unsafe.Pointer(&bp), unsafe.Sizeof(bp))
	if !ok {
		return false
	}
	// Allocate SRV table [0..3] and UAV slot [4] atomically BEFORE transitioning dstTex to UAV,
	// so allocation failure never leaves dstTex stuck in UNORDERED_ACCESS.
	base := r.allocDynDesc(slot, 5)
	if base == invalidDescIdx {
		r.frameAllocFailed = true
		return false
	}
	r.transitionTex(srcTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncComputeShading, d3d12BarrierAccessShaderRes)
	r.transitionTex(dstTex, d3d12ResStateUnorderedAccess, d3d12BarrierLayoutUnorderedAccess, d3d12BarrierSyncComputeShading, d3d12BarrierAccessUnorderedAcc)
	com3(r.cl, slotCLSetComputeRootCBV, 0, uintptr(va))
	r.copyDescToActiveHeap(base+0, srcTex.srvIdx)
	r.copyDescToActiveHeap(base+1, 0)
	r.copyDescToActiveHeap(base+2, 0)
	r.copyDescToActiveHeap(base+3, 0)
	r.copyDescToActiveHeap(base+4, dstTex.uavIdx)
	com3(r.cl, slotCLSetComputeRootDescTable, 4, uintptr(r.activeSRVPool.gpuAt(base)))
	com3(r.cl, slotCLSetComputeRootDescTable, 5, uintptr(r.activeSRVPool.gpuAt(base+4)))
	com4(r.cl, slotCLDispatch, uintptr((uint32(dstW)+15)/16), uintptr((uint32(dstH)+15)/16), 1)
	r.transitionTex(dstTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncComputeShading|d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
	return true
}

func (r *Renderer) encodeROIBlur(mainSRV *gpuTex, mainOffX, mainOffY int, sc *scene.GPUScene, plan *gpu.RDGPlan, passIdx int, slot *frameSlot, td gpu.RDGTargetDesc, p *gpu.RDGPass, scale float32, seq uint64, stats *gpu.FrameStats) {
	roi := p.CopyROI
	if roi.W <= 0 || roi.H <= 0 {
		roi = td.TempSlotRect
	}
	layerBounds := p.LayerBounds
	if layerBounds.W <= 0 || layerBounds.H <= 0 {
		layerBounds = roi
	}
	srcTex := mainSRV
	ox, oy := int32(math.Floor(roi.X*float64(scale)))-int32(mainOffX), int32(math.Floor(roi.Y*float64(scale)))-int32(mainOffY)
	srcW, srcH := max(int32(td.Width), 1), max(int32(td.Height), 1)
	isBackdrop := isBackdropBlurPass(sc, plan, passIdx)
	isPopBlur := !isBackdrop
	if p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		secDesc := plan.Targets[p.SecondaryTargetIdx]
		resolved := false
		clampNestedBackdrop := func(tex *gpuTex, parOx, parOy, parW, parH int32) {
			if !isBackdrop {
				srcTex, ox, oy, resolved = tex, parOx, parOy, true
				if parW > 0 && parH > 0 && secDesc.Storage != gpu.RDGStorageScratchAtlas {
					srcW, srcH = parW, parH
				}
				return
			}
			relX := int32(math.Floor((roi.X - secDesc.ROI.X) * float64(scale)))
			relY := int32(math.Floor((roi.Y - secDesc.ROI.Y) * float64(scale)))
			cx0, cy0 := max(relX, int32(0)), max(relY, int32(0))
			cx1, cy1 := min(relX+srcW, parW), min(relY+srcH, parH)
			if cx1 <= cx0 || cy1 <= cy0 {
				return
			}
			if cx0 != relX || cy0 != relY || cx1 != relX+srcW || cy1 != relY+srcH {
				roi = geom.RectF{
					X: secDesc.ROI.X + float64(cx0)/float64(scale),
					Y: secDesc.ROI.Y + float64(cy0)/float64(scale),
					W: float64(cx1-cx0) / float64(scale),
					H: float64(cy1-cy0) / float64(scale),
				}
			}
			srcTex, ox, oy, srcW, srcH, resolved = tex, parOx+cx0, parOy+cy0, cx1-cx0, cy1-cy0, true
		}
		if b2 := r.blurTexForTarget(p.SecondaryTargetIdx, seq); b2 != nil {
			pw, ph := int32(b2.validW), int32(b2.validH)
			if pw <= 0 || ph <= 0 {
				pw, ph = max(int32(b2.w), 1), max(int32(b2.h), 1)
			}
			clampNestedBackdrop(b2, 0, 0, pw, ph)
		} else if secDesc.Storage == gpu.RDGStorageCache {
			if ct := r.cacheTexForTarget(plan, p.SecondaryTargetIdx, seq); ct != nil {
				pw, ph := int32(ct.validW), int32(ct.validH)
				if pw <= 0 || ph <= 0 {
					pw, ph = max(int32(ct.w), 1), max(int32(ct.h), 1)
				}
				clampNestedBackdrop(ct, 0, 0, pw, ph)
			}
		} else if secDesc.Storage == gpu.RDGStoragePerGroup {
			if pgt := r.perGroupTexForTarget(p.SecondaryTargetIdx, seq); pgt != nil {
				pw, ph := int32(pgt.validW), int32(pgt.validH)
				if pw <= 0 || ph <= 0 {
					pw, ph = max(int32(pgt.w), 1), max(int32(pgt.h), 1)
				}
				clampNestedBackdrop(pgt, 0, 0, pw, ph)
			}
		} else if secDesc.Storage == gpu.RDGStorageScratchAtlas && secDesc.HasDraws && r.scratchCleared && r.scratchTex.res != 0 {
			sr := secDesc.TempSlotRect
			clampNestedBackdrop(&r.scratchTex, int32(math.Floor(sr.X)), int32(math.Floor(sr.Y)), max(int32(math.Ceil(sr.W)), 1), max(int32(math.Ceil(sr.H)), 1))
		}
		if !resolved {
			if isPopBlur {
				return
			}
			srcTex, ox, oy, srcW, srcH = &r.store.zeroTex, 0, 0, 1, 1
		}
	}
	if srcTex == nil || srcTex.res == 0 {
		return
	}
	_, dstW, dstH, numPasses, radPx, sigmaScaleXY := computeROIBlurPlan(srcW, srcH, p.BlurRadius, scale, p.ProgDir)
	bt := r.allocBlurTex(p.TargetIdx, int(dstW), int(dstH), seq)
	if bt == nil || bt.res == 0 {
		return
	}
	if !r.dispatchBlurPass(srcTex, bt, slot, ox, oy, srcW, srcH, dstW, dstH, radPx, sigmaScaleXY, roi, layerBounds, p.ProgDir, p.ProgStartFrac) {
		return
	}
	for pass := 1; pass < numPasses; pass += 2 {
		r.ensureTransientTex(&r.blurPingTex, int(dstW), int(dstH), dxgiFormatR8G8B8A8Unorm, d3d12ResFlagAllowUnorderedAccess, seq)
		if r.blurPingTex.res == 0 {
			break
		}
		if !r.dispatchBlurPass(bt, &r.blurPingTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, roi, layerBounds, p.ProgDir, p.ProgStartFrac) ||
			!r.dispatchBlurPass(&r.blurPingTex, bt, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, roi, layerBounds, p.ProgDir, p.ProgStartFrac) {
			return
		}
	}

	if !isPopBlur && r.backdropCount < 7 {
		if r.nextTexIdx < maxBoundTextures {
			r.backdropCount++
			idx := r.nextTexIdx
			r.nextTexIdx++
			bt.inTexTable = true
			r.boundTexs[idx] = bt.srvIdx
			r.backdropTexs[r.backdropCount] = bt
			tblOff := atlasTexTableSlots + idx
			r.texTableHost[tblOff] = bt.srvIdx
			r.copyDescToActiveHeap(r.lastSlotHeapBase+heapOffTexTableStart+uint32(tblOff), bt.srvIdx)
			if r.activeSRVPool == r.srvPool {
				slot.lastTexTable[tblOff] = bt.srvIdx
			}
			r.texMetasHost[r.backdropCount] = texMetaGPU{
				TexIdx:   uint32(idx),
				UVTexIdx: uint32(dstW),
				VTexIdx:  uint32(dstH),
				ROIRect:  [4]float32{float32(roi.X), float32(roi.Y), float32(roi.W), float32(roi.H)},
			}
			if slot.texMetas.ptr != nil {
				copy(unsafe.Slice((*texMetaGPU)(slot.texMetas.ptr), 64), r.texMetasHost[:])
			}
		} else {
			stats.DroppedTextures++
			gpu.WarnBoundTexturesDropped(log, &r.boundTexWarn, 1, maxBoundTextures)
		}
	}
}

func (r *Renderer) encodeComputeCull(slot *frameSlot, nItems, nSpans, dirtyCount uint32, vpW, vpH, scale float32, sceneFlags uint32) {
	nChunks, gpuSpans := uint32(len(r.cullPlan.Chunks)), uint32(len(r.cullPlan.Spans))
	uni := frameUniformsGPU{ItemCount: nItems, SpanCount: gpuSpans, VPW: vpW, VPH: vpH, Scale: scale, DirtyRectCount: dirtyCount, ChunkCount: nChunks, SceneFlags: sceneFlags}
	va, ok := r.writeCBV(slot, unsafe.Pointer(&uni), unsafe.Sizeof(uni))
	if !ok {
		return
	}
	r.inComputePass = true
	com2(r.cl, slotCLSetComputeRootSignature, r.dev.rootSig)
	com3(r.cl, slotCLSetComputeRootCBV, 0, uintptr(va))
	com3(r.cl, slotCLSetComputeRootDescTable, 2, uintptr(r.activeSRVPool.gpuAt(r.lastSlotHeapBase)))
	com3(r.cl, slotCLSetComputeRootDescTable, 3, uintptr(r.activeSRVPool.gpuAt(r.lastSlotHeapBase+heapOffCullCountsUAV)))
	idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisAllSRV}
	com5(r.cl, slotCLSetComputeRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
	gx := uintptr(max(nChunks, 1))

	// Batch 1: transition all 5 GPU-cull UAV targets to UNORDERED_ACCESS in one barrier call.
	r.transitionBufs(
		[]*gpuBuf{&slot.cullCounts, &slot.cullOffsets, &slot.indArgs, &slot.visAllIds, &slot.visOpqIds},
		[]uint32{d3d12ResStateUnorderedAccess, d3d12ResStateUnorderedAccess, d3d12ResStateUnorderedAccess, d3d12ResStateUnorderedAccess, d3d12ResStateUnorderedAccess},
	)
	com2(r.cl, slotCLSetPipelineState, r.dev.psoCull)
	com4(r.cl, slotCLDispatch, gx, 1, 1)

	// Batch 2: cullCounts -> SRV for prefix-sum span dispatch.
	r.transitionBuf(&slot.cullCounts, d3d12ResStateAllShaderRes)
	com2(r.cl, slotCLSetPipelineState, r.dev.psoCullSpans)
	com4(r.cl, slotCLDispatch, 1, 1, 1)

	// Batch 3: cullOffsets -> SRV, indArgs -> INDIRECT_ARGUMENT.
	r.transitionBufs(
		[]*gpuBuf{&slot.cullOffsets, &slot.indArgs},
		[]uint32{d3d12ResStateAllShaderRes, d3d12ResStateIndirectArg},
	)
	com2(r.cl, slotCLSetPipelineState, r.dev.psoCullScatter)
	com4(r.cl, slotCLDispatch, gx, 1, 1)

	// Batch 4: visAllIds + visOpqIds -> SRV for graphics passes.
	r.transitionBufs(
		[]*gpuBuf{&slot.visAllIds, &slot.visOpqIds},
		[]uint32{d3d12ResStateAllShaderRes, d3d12ResStateAllShaderRes},
	)
	r.inComputePass = false
}

func (r *Renderer) encodeSpanRange(targetTex *gpuTex, targetScissor *d3d12Rect, mainTarget *gpuTex, sc *scene.GPUScene, useCPU bool, p *gpu.RDGPass, slot *frameSlot, psos *corePSOSet, uniPSO, ezPSO, backdropPSO uintptr, uni frameUniformsGPU, partialDirty bool, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	if len(sc.Items) == 0 {
		return
	}
	if !useCPU && slot.indArgs.res == 0 {
		r.frameAllocFailed = true
		return
	}
	va, ok := r.writeCBV(slot, unsafe.Pointer(&uni), unsafe.Sizeof(uni))
	if !ok {
		return
	}
	com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))

	startSpan, endSpan := int(p.SpanStart), int(p.SpanStart+p.SpanCount)
	if endSpan == startSpan && len(sc.Spans) == 0 && len(sc.Items) > 0 {
		endSpan = 1
	}
	splitCustom := r.hasCustomItems && res.Materials != nil
	splitBackdrop := r.backdropCount > 0 && backdropPSO != 0
	const cmdStride = unsafe.Sizeof(indirectCmdArgsGPU{})
	drawOne := func(activeScissor *d3d12Rect) {
		if ezPSO != 0 {
			com2(r.cl, slotCLSetPipelineState, ezPSO)
			idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisOpqSRV}
			com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
			for s := endSpan - 1; s >= startSpan; s-- {
				if s < len(sc.Spans) && !sc.Spans[s].DepthBiasPassA {
					continue
				}
				if useCPU {
					if s >= len(r.drawList.Spans) || r.drawList.Spans[s].OpaqueCount == 0 {
						continue
					}
					com4(r.cl, slotCLSetGraphicsRoot32BitConst, 1, uintptr(r.drawList.Spans[s].OpaqueStart), 0)
					com5(r.cl, slotCLDrawInstanced, 4, uintptr(r.drawList.Spans[s].OpaqueCount), 0, 0)
					stats.Draws++
					continue
				}
				gsStart, gsEnd := r.cullPlan.SpanRange(s)
				for gs := gsEnd - 1; gs >= gsStart; gs-- {
					if r.cullPlan.Info[gs].Kind != gpu.CullSpanUnified {
						continue
					}
					argOff := uintptr(uint64(gs*2+1) * uint64(cmdStride))
					com7(r.cl, slotCLExecuteIndirect, r.dev.cmdSig, 1, slot.indArgs.res, argOff, 0, 0)
					stats.Draws++
				}
			}
		}

		com2(r.cl, slotCLSetPipelineState, uniPSO)
		idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisAllSRV}
		com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
		for s := startSpan; s < endSpan; s++ {
			if !useCPU {
				gsStart, gsEnd := r.cullPlan.SpanRange(s)
				for gs := gsStart; gs < gsEnd; gs++ {
					info := r.cullPlan.Info[gs]
					if info.Kind == gpu.CullSpanCustom {
						if !splitCustom {
							continue
						}
						argOff := uint64(gs*2) * uint64(cmdStride)
						r.drawCustomSpan(targetTex, mainTarget, activeScissor, sc, false, 0, 0, argOff, r.cullPlan.Spans[gs].FirstItem, info.MatID, info.BindID, info.Backdrop, slot, psos, ezPSO != 0, uni, va, seq, stats, res)
						com2(r.cl, slotCLSetPipelineState, uniPSO)
						com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
						com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
						continue
					}
					argOff := uintptr(uint64(gs*2) * uint64(cmdStride))
					com7(r.cl, slotCLExecuteIndirect, r.dev.cmdSig, 1, slot.indArgs.res, argOff, 0, 0)
					stats.Draws++
				}
				continue
			}
			var cnt, base uint32
			if len(sc.Spans) == 0 {
				cnt = uint32(len(r.drawList.DrawIndices))
			} else if s < len(r.drawList.Spans) {
				cnt, base = r.drawList.Spans[s].DrawCount, r.drawList.Spans[s].DrawStart
			}
			if cnt == 0 {
				continue
			}
			if !splitCustom && !splitBackdrop {
				com4(r.cl, slotCLSetGraphicsRoot32BitConst, 1, uintptr(base), 0)
				com5(r.cl, slotCLDrawInstanced, 4, uintptr(cnt), 0, 0)
				stats.Draws++
				continue
			}
			// Split Pass B around KindCustom and KindBackdrop items to preserve exact painter's Z-order
			// while giving KindBackdrop dual-source lerp matching Software (SW-03).
			end := min(int(base+cnt), len(r.drawList.DrawIndices))
			batchStart := int(base)
			for idx := int(base); idx < end; idx++ {
				itemIdx := r.drawList.DrawIndices[idx] & 0xFFFFF
				if int(itemIdx) >= len(sc.Items) {
					continue
				}
				kind, _, _ := scene.UnpackItemKind(sc.Items[itemIdx].Kind)
				if kind == scene.KindCustom && splitCustom {
					if idx > batchStart {
						com4(r.cl, slotCLSetGraphicsRoot32BitConst, 1, uintptr(batchStart), 0)
						com5(r.cl, slotCLDrawInstanced, 4, uintptr(idx-batchStart), 0, 0)
						stats.Draws++
					}
					runEnd := gpu.CustomRunEnd(sc, res.Materials, r.drawList.DrawIndices, idx, end)
					matID, bindID := scene.ResolveCustomItem(sc, itemIdx)
					backdrop := gpu.CustomReadsBackdrop(sc, res.Materials, matID, bindID)
					r.drawCustomSpan(targetTex, mainTarget, activeScissor, sc, true, uint32(idx), uint32(runEnd-idx), 0, itemIdx, matID, bindID, backdrop, slot, psos, ezPSO != 0, uni, va, seq, stats, res)
					com2(r.cl, slotCLSetPipelineState, uniPSO)
					com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
					com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
					idx = runEnd - 1
					batchStart = runEnd
				} else if kind == scene.KindBackdrop && splitBackdrop {
					if idx > batchStart {
						com4(r.cl, slotCLSetGraphicsRoot32BitConst, 1, uintptr(batchStart), 0)
						com5(r.cl, slotCLDrawInstanced, 4, uintptr(idx-batchStart), 0, 0)
						stats.Draws++
					}
					runEnd := idx + 1
					for runEnd < end {
						nxtIdx := r.drawList.DrawIndices[runEnd] & 0xFFFFF
						if int(nxtIdx) >= len(sc.Items) {
							break
						}
						if nk, _, _ := scene.UnpackItemKind(sc.Items[nxtIdx].Kind); nk != scene.KindBackdrop {
							break
						}
						runEnd++
					}
					com2(r.cl, slotCLSetPipelineState, backdropPSO)
					com4(r.cl, slotCLSetGraphicsRoot32BitConst, 1, uintptr(idx), 0)
					com5(r.cl, slotCLDrawInstanced, 4, uintptr(runEnd-idx), 0, 0)
					stats.Draws++
					com2(r.cl, slotCLSetPipelineState, uniPSO)
					idx = runEnd - 1
					batchStart = runEnd
				}
			}
			if end > batchStart {
				com4(r.cl, slotCLSetGraphicsRoot32BitConst, 1, uintptr(batchStart), 0)
				com5(r.cl, slotCLDrawInstanced, 4, uintptr(end-batchStart), 0, 0)
				stats.Draws++
			}
		}
	}
	if partialDirty && mainTarget != nil && targetTex == mainTarget && len(r.dirtyPxRects) > 0 {
		for _, pr := range r.dirtyPxRects {
			rc := d3d12Rect{Left: int32(pr.Min.X), Top: int32(pr.Min.Y), Right: int32(pr.Max.X), Bottom: int32(pr.Max.Y)}
			com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&rc)))
			drawOne(&rc)
		}
		full := d3d12Rect{Right: int32(r.width), Bottom: int32(r.height)}
		com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(&full)))
		return
	}
	drawOne(targetScissor)
}

func (r *Renderer) allocCustomBackTex(w, h int, pf, flags uint32, seq uint64) *gpuTex {
	w, h = max(w, 1), max(h, 1)
	idx := r.frameCustomBackIdx
	r.frameCustomBackIdx++
	for len(r.customBackPool) <= idx {
		r.customBackPool = append(r.customBackPool, &gpuTex{})
	}
	t := r.customBackPool[idx]
	if t.res == 0 || t.w != w || t.h != h || t.fmt != pf || t.flags != flags {
		r.retireTex(*t)
		*t = createTex2D(r.dev.dev, r.cpuSRVPool, r.rtvPool, pf, w, h, flags, d3d12ResStateCommon, d3d12BarrierLayoutCommon, false, d3d12DefaultCompMap4)
	}
	t.validW, t.validH, t.frameSeq, t.lastUsedSeq = w, h, seq, seq
	return t
}

func customItemScreenRect(sc *scene.GPUScene, it scene.Item) geom.RectF {
	sr := geom.RectF{X: float64(it.Geom[0]), Y: float64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])}
	xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
	if int(xfIdx) < len(sc.Transforms) {
		if proj, ok := scene.ProjectRectH(sc.Transforms[xfIdx], sr); ok && proj.W > 0 && proj.H > 0 {
			return proj
		}
	}
	return sr
}

func (r *Renderer) findBackdropForItem(sr geom.RectF) (tex *gpuTex, meta texMetaGPU, exact bool) {
	if r.backdropCount == 0 || sr.W <= 0 || sr.H <= 0 {
		return nil, texMetaGPU{}, false
	}
	for bi := int(min(r.backdropCount, 7)); bi >= 1; bi-- {
		tm := r.texMetasHost[bi]
		rr := tm.ROIRect
		if float64(rr[0]) <= sr.X+0.5 && float64(rr[1]) <= sr.Y+0.5 &&
			float64(rr[0]+rr[2]) >= sr.X+sr.W-0.5 && float64(rr[1]+rr[3]) >= sr.Y+sr.H-0.5 {
			bt := r.backdropTexs[bi]
			if bt == nil || bt.res == 0 {
				continue
			}
			isExact := math.Abs(float64(rr[0])-sr.X) <= 0.5 && math.Abs(float64(rr[1])-sr.Y) <= 0.5 &&
				math.Abs(float64(rr[2])-sr.W) <= 0.5 && math.Abs(float64(rr[3])-sr.H) <= 0.5 &&
				bt.w == int(tm.UVTexIdx) && bt.h == int(tm.VTexIdx)
			return bt, tm, isExact
		}
	}
	return nil, texMetaGPU{}, false
}

func (r *Renderer) captureCustomBackdrop(targetTex, mainTarget *gpuTex, activeScissor *d3d12Rect, sc *scene.GPUScene, it scene.Item, blurDIP float32, slot *frameSlot, psos *corePSOSet, useDepth bool, uni frameUniformsGPU, cbVA uint64, seq uint64) *gpuTex {
	if targetTex == nil || targetTex.res == 0 {
		return nil
	}
	scale := uni.Scale
	if scale <= 0 {
		scale = max(r.scale, 1)
	}
	sr := customItemScreenRect(sc, it)
	bx := int(math.Floor((sr.X - float64(uni.OriginX) + float64(uni.DstOffX)) * float64(scale)))
	by := int(math.Floor((sr.Y - float64(uni.OriginY) + float64(uni.DstOffY)) * float64(scale)))
	bw := max(int(math.Ceil(sr.W*float64(scale))), 1)
	bh := max(int(math.Ceil(sr.H*float64(scale))), 1)

	reopenMain := func() {
		r.transitionTex(targetTex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
		r.beginRenderPass(targetTex, nil, useDepth && targetTex == mainTarget, false, targetTex == mainTarget && r.mainPreserveDepth)
		com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(cbVA))
		if activeScissor != nil {
			com3(r.cl, slotCLRSSetScissorRects, 1, uintptr(unsafe.Pointer(activeScissor)))
		}
	}

	if blurDIP <= 0 {
		if bt, tm, exact := r.findBackdropForItem(sr); bt != nil && bt.res != 0 {
			if exact {
				return bt
			}
			r.endRenderPass()
			cbTex := r.allocCustomBackTex(bw, bh, targetTex.fmt, d3d12ResFlagAllowRenderTarget, seq)
			if cbTex == nil || cbTex.res == 0 {
				reopenMain()
				return nil
			}
			r.transitionTex(bt, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
			r.transitionTex(cbTex, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
			r.beginRenderPass(cbTex, nil, false, false, false)
			rr := tm.ROIRect
			vw, vh := float32(tm.UVTexIdx), float32(tm.VTexIdx)
			if vw <= 0 {
				vw = float32(max(bt.w, 1))
			}
			if vh <= 0 {
				vh = float32(max(bt.h, 1))
			}
			u0 := float32((sr.X - float64(rr[0])) / max(float64(rr[2]), 1e-4))
			v0 := float32((sr.Y - float64(rr[1])) / max(float64(rr[3]), 1e-4))
			uW := float32(sr.W / max(float64(rr[2]), 1e-4))
			vH := float32(sr.H / max(float64(rr[3]), 1e-4))
			gop := groupOpUniformsGPU{
				Rect:      [4]float32{0, 0, float32(bw), float32(bh)},
				AtlasRect: [4]float32{u0 * vw, v0 * vh, uW * vw, vH * vh},
				VPW:       float32(bw), VPH: float32(bh), Alpha: 1,
				ScratchW: vw, ScratchH: vh,
			}
			va, ok := r.writeCBV(slot, unsafe.Pointer(&gop), unsafe.Sizeof(gop))
			texGPU := uint64(0)
			if ok {
				texGPU = r.bindPassTextures(slot, bt.srvIdx, 0, 0, 0)
			}
			if ok && texGPU != 0 {
				com2(r.cl, slotCLSetPipelineState, psos.blitLinearFmt)
				com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
				com3(r.cl, slotCLSetGraphicsRootDescTable, 4, uintptr(texGPU))
				idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisAllSRV}
				com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
				com5(r.cl, slotCLDrawInstanced, 4, 1, 0, 0)
			}
			r.endRenderPass()
			r.transitionTex(cbTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
			reopenMain()
			return cbTex
		}
	}

	r.endRenderPass()
	srcValidW, srcValidH := targetTex.validW, targetTex.validH
	if srcValidW <= 0 || srcValidH <= 0 {
		srcValidW, srcValidH = targetTex.w, targetTex.h
	}
	clampBlitToRT := func(src, dst *gpuTex, lx, ly int, validW, validH float32) bool {
		r.transitionTex(src, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
		r.transitionTex(dst, d3d12ResStateRenderTarget, d3d12BarrierLayoutRenderTarget, d3d12BarrierSyncRenderTarget, d3d12BarrierAccessRenderTarget)
		r.beginRenderPass(dst, nil, false, false, false)
		r.setViewportAndScissor(0, 0, bw, bh)
		gop := groupOpUniformsGPU{
			Rect:      [4]float32{0, 0, float32(bw), float32(bh)},
			AtlasRect: [4]float32{float32(lx), float32(ly), float32(bw), float32(bh)},
			VPW:       float32(bw), VPH: float32(bh), Alpha: 1,
			ScratchW: validW, ScratchH: validH,
		}
		va, ok := r.writeCBV(slot, unsafe.Pointer(&gop), unsafe.Sizeof(gop))
		texGPU := uint64(0)
		if ok {
			texGPU = r.bindPassTextures(slot, src.srvIdx, 0, 0, 0)
		}
		if ok && texGPU != 0 {
			com2(r.cl, slotCLSetPipelineState, psos.blitFmt)
			com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(va))
			com3(r.cl, slotCLSetGraphicsRootDescTable, 4, uintptr(texGPU))
			idxVals := [8]uint32{0, r.lastSlotHeapBase, heapOffVisAllSRV}
			com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
			com5(r.cl, slotCLDrawInstanced, 4, 1, 0, 0)
		}
		r.endRenderPass()
		return ok && texGPU != 0
	}
	if blurDIP > 0 {
		// MT-06: custom backdrop blur UAV MUST use RGBA8_UNORM (never BGRA8_UNORM UAV).
		_, dstW, dstH, numPasses, radPx, sigmaScaleXY := computeROIBlurPlan(int32(bw), int32(bh), blurDIP, scale, [2]float32{})
		cbTex := r.allocCustomBackTex(int(dstW), int(dstH), dxgiFormatR8G8B8A8Unorm, d3d12ResFlagAllowUnorderedAccess, seq)
		if cbTex == nil || cbTex.res == 0 {
			reopenMain()
			return nil
		}
		srcTex, offX, offY := r.stageMainSRVRegion(targetTex, bx, by, bw, bh, seq)
		effValidW, effValidH := srcValidW, srcValidH
		if srcTex != targetTex && srcTex.validW > 0 && srcTex.validH > 0 {
			effValidW, effValidH = srcTex.validW, srcTex.validH
		}
		blurSrc, blurOx, blurOy := srcTex, int32(bx-offX), int32(by-offY)
		if blurOx < 0 || blurOy < 0 || int(blurOx)+bw > effValidW || int(blurOy)+bh > effValidH {
			// Overhanging or bucketed-RT boundary: edge-clamp-blit the exact bw x bh ROI into dstCopyTex
			// so cs_roi_blur never reads uninitialized bucket padding beyond effValidW x effValidH while
			// preserving exact [0,1] frag.uv alignment (MT-07).
			r.ensureTransientTex(&r.dstCopyTex, bw, bh, targetTex.fmt, d3d12ResFlagAllowRenderTarget, seq)
			if r.dstCopyTex.res == 0 || !clampBlitToRT(srcTex, &r.dstCopyTex, int(blurOx), int(blurOy), float32(effValidW), float32(effValidH)) {
				reopenMain()
				return nil
			}
			blurSrc, blurOx, blurOy = &r.dstCopyTex, 0, 0
		}
		r.inComputePass = true
		com2(r.cl, slotCLSetComputeRootSignature, r.dev.rootSig)
		com2(r.cl, slotCLSetPipelineState, r.dev.psoROIBlur)
		ok := r.dispatchBlurPass(blurSrc, cbTex, slot, blurOx, blurOy, int32(bw), int32(bh), dstW, dstH, radPx, sigmaScaleXY, geom.RectF{}, geom.RectF{}, [2]float32{}, 0)
		for pass := 1; ok && pass < numPasses; pass += 2 {
			r.ensureTransientTex(&r.blurPingTex, int(dstW), int(dstH), dxgiFormatR8G8B8A8Unorm, d3d12ResFlagAllowUnorderedAccess, seq)
			if r.blurPingTex.res == 0 {
				break
			}
			ok = r.dispatchBlurPass(cbTex, &r.blurPingTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, geom.RectF{}, geom.RectF{}, [2]float32{}, 0) &&
				r.dispatchBlurPass(&r.blurPingTex, cbTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, geom.RectF{}, geom.RectF{}, [2]float32{}, 0)
		}
		r.inComputePass = false
		reopenMain()
		return cbTex
	}

	cbTex := r.allocCustomBackTex(bw, bh, targetTex.fmt, d3d12ResFlagAllowRenderTarget, seq)
	if cbTex == nil || cbTex.res == 0 {
		reopenMain()
		return nil
	}
	if bx >= 0 && by >= 0 && bx+bw <= srcValidW && by+bh <= srcValidH {
		r.copyTexBox(cbTex, targetTex, bx, by, bw, bh)
	} else {
		srcTex, offX, offY := r.stageMainSRVRegion(targetTex, bx, by, bw, bh, seq)
		svw, svh := float32(srcValidW), float32(srcValidH)
		if srcTex != targetTex {
			if srcTex.validW > 0 && srcTex.validH > 0 {
				svw, svh = float32(srcTex.validW), float32(srcTex.validH)
			} else {
				svw = float32(min(max(srcValidW-offX, 1), srcTex.w))
				svh = float32(min(max(srcValidH-offY, 1), srcTex.h))
			}
		}
		_ = clampBlitToRT(srcTex, cbTex, bx-offX, by-offY, svw, svh)
	}
	r.transitionTex(cbTex, d3d12ResStateAllShaderRes, d3d12BarrierLayoutShaderResource, d3d12BarrierSyncPixelShading, d3d12BarrierAccessShaderRes)
	reopenMain()
	return cbTex
}

func (r *Renderer) drawCustomSpan(targetTex, mainTarget *gpuTex, activeScissor *d3d12Rect, sc *scene.GPUScene, useCPU bool, drawListIdx, instanceCount uint32, indOff uint64, itemIdx uint32, matID, bindID uint16, readsBackdrop bool, slot *frameSlot, psos *corePSOSet, useDepth bool, uni frameUniformsGPU, cbVA uint64, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	if int(itemIdx) >= len(sc.Items) || matID == 0 {
		return
	}
	entry, ok := res.Materials.Get(matID)
	if !ok {
		return
	}
	pso, err := r.dev.customPipeline(entry, targetTex.fmt, useDepth)
	if err != nil || pso == 0 {
		return
	}
	var cb scene.CustomTexBinding
	if int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) {
		cb = sc.CustomBindings[bindID]
	}
	readsBackdrop = readsBackdrop || entry.Desc.ReadsBackdrop || cb.Flags&scene.CustomBindBackdrop != 0
	var backTex *gpuTex
	if readsBackdrop {
		backTex = r.captureCustomBackdrop(targetTex, mainTarget, activeScissor, sc, sc.Items[itemIdx], cb.BackdropBlur, slot, psos, useDepth, uni, cbVA, seq)
	}
	zeroTex := r.store.zeroTex
	com2(r.cl, slotCLSetPipelineState, pso)
	com3(r.cl, slotCLSetGraphicsRootCBV, 0, uintptr(cbVA))
	tblBase := r.allocDynDesc(slot, 4)
	if tblBase == invalidDescIdx {
		r.frameAllocFailed = true
		return
	}
	for t := range 4 {
		src, pf := zeroTex.res, zeroTex.fmt
		if t == 0 && readsBackdrop && backTex != nil && backTex.res != 0 {
			src, pf = backTex.res, backTex.fmt
		} else if cb.Tex[t] != 0 {
			if ext, ok := r.store.lookupExternal(cb.Tex[t]); ok && ext.tex.res != 0 {
				src, pf = ext.tex.res, ext.tex.fmt
			}
		}
		if src != 0 {
			createTexSRV(r.dev.dev, src, pf, 0, d3d12DefaultCompMap4, r.activeSRVPool.cpuAt(tblBase+uint32(t)))
		}
	}
	com3(r.cl, slotCLSetGraphicsRootDescTable, 4, uintptr(r.activeSRVPool.gpuAt(tblBase)))
	idxVals := [8]uint32{drawListIdx, r.lastSlotHeapBase, heapOffVisAllSRV}
	com5(r.cl, slotCLSetGraphicsRoot32BitConsts, 1, 8, uintptr(unsafe.Pointer(&idxVals[0])), 0)
	if useCPU {
		com5(r.cl, slotCLDrawInstanced, 4, uintptr(instanceCount), 0, 0)
	} else {
		com7(r.cl, slotCLExecuteIndirect, r.dev.cmdSig, 1, slot.indArgs.res, uintptr(indOff), 0, 0)
	}
	stats.CustomDraws++
}

func (r *Renderer) resolveSceneTextures(sc *scene.GPUScene, res gpu.Resources, texTimeline, seq uint64, slot *frameSlot, stats *gpu.FrameStats) {
	if sc.SnapGen != 0 && sc.SceneFlags&(scene.SceneFlagHasImages|scene.SceneFlagHasCustom) == 0 && len(sc.CustomBindings) == 0 {
		return
	}
	retireVal := r.fenceSeq.Load() + 1
	var slotMap []uint16
	if slot.texSlotMap.ptr != nil {
		slotMap = unsafe.Slice((*uint16)(slot.texSlotMap.ptr), 65536)
	}
	var dropped uint32
	for i := range sc.Items {
		kind, pidRaw, _ := scene.UnpackItemKind(sc.Items[i].Kind)
		if kind == scene.KindCustom {
			r.hasCustomItems = true
			_, bindID := scene.ResolveCustomItem(sc, uint32(i))
			if int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) && res.Textures != nil {
				for _, tid := range sc.CustomBindings[bindID].Tex {
					if tid != 0 {
						if ext, ok := r.store.ensureExternal(res.Textures, tid, seq); ok {
							r.addWaitFence(ext.syncFence, ext.syncVal)
							res.Textures.RetireOnTimeline(texTimeline, tid, retireVal)
						}
					}
				}
			}
			continue
		}
		if slotMap == nil || (res.Images == nil && res.Textures == nil) {
			continue
		}
		_, flags := scene.UnpackXFFlags(sc.Items[i].XFFlags)
		pid, isExt := uint16(pidRaw), flags&scene.FlagExternalTex != 0
		if kind != scene.KindImage || pid == 0 {
			continue
		}
		if packed := slot.texSlotShadow[pid]; (!isExt && packed&0xFF != 0) || (isExt && packed>>8 != 0) {
			continue
		}
		if r.nextMetaIdx >= 64 || r.nextTexIdx >= maxBoundTextures {
			dropped++
			continue
		}
		var tex, texUV, texV gpuTex
		var tf uint32
		if !isExt {
			tex = r.store.ensureImage(res.Images, pid, seq)
			tf = uint32(bool2Int(tex.fmt == dxgiFormatR8Unorm)) << 1
		} else if ext, ok := r.store.ensureExternal(res.Textures, pid, seq); ok {
			tex, texUV, texV = ext.tex, ext.texUV, ext.texV
			r.addWaitFence(ext.syncFence, ext.syncVal)
			res.Textures.RetireOnTimeline(texTimeline, pid, retireVal)
			csFlags := [3]uint32{0, 1 << 3, 1 << 4}[min(int(ext.cs), 2)] | uint32(bool2Int(ext.rng == gpu.YCbCrRangeFull))<<5
			if ext.fmt == gpu.TexFormatI420 && texUV.res != 0 && texV.res != 0 {
				tf = (1 << 6) | csFlags
			} else if ext.fmt == gpu.TexFormatNV12 && texUV.res != 0 {
				tf = (1 << 2) | csFlags
			}
		}
		if tex.res == 0 {
			continue
		}
		needSlots := 1 + bool2Int(texUV.res != 0) + bool2Int(texV.res != 0)
		if r.nextTexIdx+needSlots > maxBoundTextures {
			dropped++
			continue
		}
		tIdx, mIdx, uvIdx, vIdx := r.nextTexIdx, r.nextMetaIdx, uint32(0), uint32(0)
		r.nextTexIdx, r.nextMetaIdx, r.boundTexs[tIdx] = tIdx+1, mIdx+1, tex.srvIdx
		if texUV.res != 0 {
			uvIdx, r.boundTexs[r.nextTexIdx] = uint32(r.nextTexIdx), texUV.srvIdx
			r.nextTexIdx++
		}
		if texV.res != 0 {
			vIdx, r.boundTexs[r.nextTexIdx] = uint32(r.nextTexIdx), texV.srvIdx
			r.nextTexIdx++
		}
		r.texMetasHost[mIdx] = texMetaGPU{TexIdx: uint32(tIdx), UVTexIdx: uvIdx, Flags: tf, VTexIdx: vIdx}
		packed := slot.texSlotShadow[pid]
		var nextPacked uint16
		if packed == 0 {
			slot.texSlotClear = append(slot.texSlotClear, pid)
			nextPacked = [2]uint16{uint16(mIdx), uint16(mIdx) << 8}[bool2Int(isExt)]
		} else {
			nextPacked = [2]uint16{(packed & 0xFF00) | uint16(mIdx), (packed & 0x00FF) | (uint16(mIdx) << 8)}[bool2Int(isExt)]
		}
		slot.texSlotShadow[pid] = nextPacked
		slotMap[pid] = nextPacked // write-only to WC UPLOAD heap (zero CPU WC reads)
	}
	if dropped > 0 {
		stats.DroppedTextures += dropped
		gpu.WarnBoundTexturesDropped(log, &r.boundTexWarn, dropped, maxBoundTextures)
	}
	if slot.texMetas.ptr != nil {
		copy(unsafe.Slice((*texMetaGPU)(slot.texMetas.ptr), 64), r.texMetasHost[:])
	}
}

func (r *Renderer) prepareAtlasBindings(slot *frameSlot, whiteTex, zeroTex gpuTex) {
	kinds, fbs := [3]scene.AtlasKind{scene.AtlasMask, scene.AtlasColor, scene.AtlasShape}, [3]uint32{whiteTex.srvIdx, zeroTex.srvIdx, whiteTex.srvIdx}
	for k, kind := range kinds {
		for i := range maxTrackedAtlasPages {
			v := fbs[k]
			if s := r.store.atlasSRV(kind, uint16(i)); s != 0 {
				v = s
			}
			r.texTableHost[k*maxTrackedAtlasPages+i] = v
		}
	}
	for i, b := range r.boundTexs {
		if b == 0 {
			b = zeroTex.srvIdx
		}
		r.texTableHost[atlasTexTableSlots+i] = b
	}
	if r.cpuSRVPool != nil && slot.lastTexTableEpoch != r.cpuSRVPool.texTableReuseEpoch {
		clear(slot.lastTexTable[:])
		slot.lastTexTableEpoch = r.cpuSRVPool.texTableReuseEpoch
	}
	texBase := r.lastSlotHeapBase + heapOffTexTableStart
	for i := 0; i < maxTexTableSlots; {
		srcStart := r.texTableHost[i]
		if srcStart == 0 || srcStart == invalidDescIdx {
			srcStart = zeroTex.srvIdx
		}
		if slot.lastTexTable[i] == srcStart {
			i++
			continue
		}
		if srcStart == 0 || srcStart == invalidDescIdx {
			i++
			continue
		}
		run := 1
		for i+run < maxTexTableSlots {
			nxt := r.texTableHost[i+run]
			if nxt == 0 || nxt == invalidDescIdx {
				nxt = zeroTex.srvIdx
			}
			if slot.lastTexTable[i+run] == nxt || nxt != srcStart+uint32(run) {
				break
			}
			run++
		}
		com5(r.dev.dev, slotDevCopyDescriptorsSimple, uintptr(run), r.activeSRVPool.cpuAt(texBase+uint32(i)), r.cpuSRVPool.cpuAt(srcStart), d3d12DescHeapTypeCBVSRVUAV)
		for k := range run {
			slot.lastTexTable[i+k] = srcStart + uint32(k)
		}
		i += run
	}
}

func (r *Renderer) uploadSecondaryPools(d uintptr, slot *frameSlot, sc *scene.GPUScene, plan gpu.SceneUploadPlan) (uploaded uint64, ok bool) {
	ok = true
	add := func(n uint64, stepOK bool) {
		uploaded += n
		if !stepOK {
			ok = false
		}
	}
	if plan.BrushesFull {
		add(uploadSlice(d, slot, &slot.brushes, 64, sc.Brushes))
		add(uploadSlice(d, slot, &slot.gradStops, 32, sc.GradStops))
	}
	if plan.CurvesFull {
		add(uploadSlice(d, slot, &slot.curveShapes, 32, sc.CurveShapes))
		add(uploadSlice(d, slot, &slot.curveSegs, 32, sc.CurveSegs))
		add(uploadSlice(d, slot, &slot.curveBands, 8, sc.CurveBands))
		add(uploadSlice(d, slot, &slot.curveIndices, 4, sc.CurveIndices))
	} else {
		if plan.CurveShapesTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveShapesTail}
			add(uploadSliceRanges(d, slot, &slot.curveShapes, 32, sc.CurveShapes, rg[:]))
		}
		if plan.CurveSegsTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveSegsTail}
			add(uploadSliceRanges(d, slot, &slot.curveSegs, 32, sc.CurveSegs, rg[:]))
		}
		if plan.CurveBandsTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveBandsTail}
			add(uploadSliceRanges(d, slot, &slot.curveBands, 8, sc.CurveBands, rg[:]))
		}
		if plan.CurveIndicesTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveIndicesTail}
			add(uploadSliceRanges(d, slot, &slot.curveIndices, 4, sc.CurveIndices, rg[:]))
		}
	}
	if plan.MetricsFull {
		add(uploadSlice(d, slot, &slot.glyphMetrics, 32, sc.GlyphMetrics))
	} else if plan.MetricsTail.Count > 0 {
		tail := [1]scene.PoolRange{plan.MetricsTail}
		add(uploadSliceRanges(d, slot, &slot.glyphMetrics, 32, sc.GlyphMetrics, tail[:]))
	}
	return uploaded, ok
}

func (r *Renderer) uploadScenePools(sc *scene.GPUScene, dirtyRects []geom.RectF, slot *frameSlot, seq uint64, stats *gpu.FrameStats) bool {
	d := r.dev.dev
	r.dirtyHost = gpu.PackDirtyRectsF32(r.dirtyHost, dirtyRects)
	bufFits := func(b *gpuBuf, n int, elemBytes uint64) bool {
		return n == 0 || (b.res != 0 && (b.stagedDefault || b.gpuOnly || b.ptr != nil) && b.capBytes >= uint64(n)*elemBytes)
	}
	curvesOK := bufFits(&slot.curveShapes, len(sc.CurveShapes), 32) &&
		bufFits(&slot.curveSegs, len(sc.CurveSegs), 32) &&
		bufFits(&slot.curveBands, len(sc.CurveBands), 8) &&
		bufFits(&slot.curveIndices, len(sc.CurveIndices), 4)
	fits := gpu.SceneSlotFits{
		BaseOK: bufFits(&slot.items, len(sc.Items), 64) &&
			bufFits(&slot.bounds, len(sc.Bounds), 32) &&
			bufFits(&slot.glyphInsts, len(sc.Glyphs), 8),
		BrushesOK: bufFits(&slot.brushes, len(sc.Brushes), 64) &&
			bufFits(&slot.gradStops, len(sc.GradStops), 32),
		CurvesOK:      curvesOK,
		CurvesTailOK:  curvesOK,
		MetricsOK:     bufFits(&slot.glyphMetrics, len(sc.GlyphMetrics), 32),
		MetricsPrevOK: bufFits(&slot.glyphMetrics, slot.upload.UploadedGlyphMetrics(), 32),
	}
	plan := r.sceneUpload.Plan(r.curSlot, maxInFlight, &slot.upload, sc, seq, fits)
	var uploaded uint64
	allOK := true
	add := func(n uint64, ok bool) {
		uploaded += n
		if !ok {
			allOK = false
		}
	}
	switch plan.Mode {
	case gpu.SceneUploadDelta:
		add(uploadSliceRanges(d, slot, &slot.items, 64, sc.Items, plan.ItemRanges))
		add(uploadSliceRanges(d, slot, &slot.bounds, 32, sc.Bounds, plan.BoundRanges))
		add(uploadSliceRanges(d, slot, &slot.glyphInsts, 8, sc.Glyphs, plan.GlyphRanges))
		add(patchSlice(d, slot, &slot.items, sc.Items, plan.PatchSlots))
		add(patchSlice(d, slot, &slot.bounds, sc.Bounds, plan.PatchSlots))
		add(r.uploadSecondaryPools(d, slot, sc, plan))
	case gpu.SceneUploadPatchOnly:
		add(patchSlice(d, slot, &slot.items, sc.Items, plan.PatchSlots))
		add(patchSlice(d, slot, &slot.bounds, sc.Bounds, plan.PatchSlots))
	default:
		add(uploadSlice(d, slot, &slot.items, 64, sc.Items))
		add(uploadSlice(d, slot, &slot.bounds, 32, sc.Bounds))
		add(uploadSlice(d, slot, &slot.glyphInsts, 8, sc.Glyphs))
		add(r.uploadSecondaryPools(d, slot, sc, plan))
	}
	// Transforms / Clips / Params: epoch dirty-range contract (gfx/scene/gpuscene.go).
	// PatchRec is never uploaded: patched Items/Bounds slots were copied above.
	add(uploadPool(r, d, slot, &slot.xforms, sc, gpu.PoolSyncTransforms, 112, sc.Transforms))
	add(uploadPool(r, d, slot, &slot.clips, sc, gpu.PoolSyncClips, 48, sc.Clips))
	add(uploadPool(r, d, slot, &slot.params, sc, gpu.PoolSyncParams, 32, sc.Params))
	add(uploadSlice(d, slot, &slot.dirtyRects, 16, r.dirtyHost))
	if !allOK {
		return false
	}
	r.sceneUpload.Commit(&slot.upload, sc, seq, plan.Mode)
	stats.UploadedBytes += uploaded
	return true
}

// uploadPool uploads one epoch-tracked pool into slot buffer b: only the union of
// the dirty ranges this slot missed, or the whole pool when PoolSync requires it.
func uploadPool[T any](r *Renderer, d uintptr, slot *frameSlot, b *gpuBuf, sc *scene.GPUScene, k gpu.PoolSyncKind, stride uint32, s []T) (uint64, bool) {
	var z T
	bufReset := b.res == 0 || (!b.stagedDefault && !b.gpuOnly && b.ptr == nil) || b.capBytes < uint64(len(s))*uint64(unsafe.Sizeof(z))
	if full, rgs := r.sceneUpload.Pools.Plan(&slot.upload.Pools, sc, k, bufReset); !full {
		return uploadSliceRanges(d, slot, b, stride, s, rgs)
	}
	return uploadSlice(d, slot, b, stride, s)
}

func (r *Renderer) prepareSpansAndCull(sc *scene.GPUScene, dirtyRects []geom.RectF, dirtyEmpty, useCPU bool, slot *frameSlot, nItems, nSpans uint32, vpW, vpH float32, stats *gpu.FrameStats, mats *gpu.MaterialRegistry) bool {
	d := r.dev.dev
	if useCPU {
		r.cpuCull.BuildWithDomains(sc, dirtyRects, dirtyEmpty, geom.RectF{W: float64(vpW), H: float64(vpH)}, r.spanCullSpecs, &r.drawList)
		if _, ok := uploadSlice(d, slot, &slot.visAllIds, 4, r.drawList.DrawIndices); !ok {
			return false
		}
		if _, ok := uploadSlice(d, slot, &slot.visOpqIds, 4, r.drawList.OpaqueIndices); !ok {
			return false
		}
		stats.Instances = uint32(len(r.drawList.DrawIndices))
		return true
	}
	r.cullPlan.Build(sc, r.spanCullSpecs, mats)
	if _, ok := uploadSlice(d, slot, &slot.spans, uint32(unsafe.Sizeof(spanDescGPU{})), r.cullPlan.Spans); !ok {
		return false
	}
	if _, ok := uploadSlice(d, slot, &slot.chunks, 16, r.cullPlan.Chunks); !ok {
		return false
	}
	nChunks := max(uint32(len(r.cullPlan.Chunks)), 1)
	gpuSpans := max(uint32(len(r.cullPlan.Spans)), 1)
	visAllCap := max(uint64(len(sc.Items)+len(sc.Glyphs)), r.cullPlan.ItemSum+uint64(len(sc.Glyphs)))
	visOpqCap := max(uint64(nItems), r.cullPlan.ItemSum)
	indStride := uint32(unsafe.Sizeof(indirectCmdArgsGPU{}))
	indBytes := max(uint64(gpuSpans)*2*uint64(indStride), 256)
	if _, ok := slot.cullCounts.ensure(d, uint64(nChunks)*8, 4); !ok {
		return false
	}
	slot.cullCounts.elemCount = nChunks * 2
	if _, ok := slot.cullOffsets.ensure(d, uint64(nChunks)*8, 4); !ok {
		return false
	}
	slot.cullOffsets.elemCount = nChunks * 2
	if _, ok := slot.visAllIds.ensure(d, max(visAllCap*4, 256), 4); !ok {
		return false
	}
	slot.visAllIds.elemCount = uint32(max(visAllCap, 1))
	if _, ok := slot.visOpqIds.ensure(d, max(visOpqCap*4, 256), 4); !ok {
		return false
	}
	slot.visOpqIds.elemCount = uint32(max(visOpqCap, 1))
	if _, ok := slot.indArgs.ensure(d, indBytes, indStride); !ok || slot.indArgs.res == 0 {
		return false
	}
	slot.indArgs.elemCount = gpuSpans * 2
	stats.Instances = nItems
	return true
}

func poolTexForTarget(slots []int32, pool []*gpuTex, tgtIdx int32, seq uint64) *gpuTex {
	if tgtIdx < 0 || int(tgtIdx) >= len(slots) {
		return nil
	}
	if slot := slots[tgtIdx]; slot >= 0 && int(slot) < len(pool) {
		if t := pool[slot]; t != nil && t.res != 0 && t.frameSeq == seq {
			return t
		}
	}
	return nil
}

func (r *Renderer) blurTexForTarget(tgtIdx int32, seq uint64) *gpuTex {
	return poolTexForTarget(r.blurTargetSlot, r.blurPool, tgtIdx, seq)
}

func (r *Renderer) perGroupTexForTarget(tgtIdx int32, seq uint64) *gpuTex {
	return poolTexForTarget(r.perGroupSlot, r.perGroupPool, tgtIdx, seq)
}

func (r *Renderer) allocPoolTex(slots []int32, pool *[]*gpuTex, next *int, tgtIdx int32, minW, minH int, pf, flags uint32, seq uint64) (*gpuTex, bool) {
	if tgtIdx < 0 || int(tgtIdx) >= len(slots) {
		return nil, false
	}
	slot := int(slots[tgtIdx])
	if slot < 0 {
		slot, *next = *next, *next+1
		for len(*pool) <= slot {
			*pool = append(*pool, &gpuTex{})
		}
		slots[tgtIdx] = int32(slot)
	}
	t := (*pool)[slot]
	wasCurFrame := t.res != 0 && t.frameSeq == seq
	realloc := r.ensureTransientTex(t, minW, minH, pf, flags, seq)
	if t.res != 0 {
		t.validW, t.validH, t.frameSeq = minW, minH, seq
	}
	return t, !wasCurFrame || realloc
}

func (r *Renderer) allocBlurTex(tgtIdx int32, minW, minH int, seq uint64) *gpuTex {
	t, _ := r.allocPoolTex(r.blurTargetSlot, &r.blurPool, &r.frameBlurIdx, tgtIdx, minW, minH, dxgiFormatR8G8B8A8Unorm, d3d12ResFlagAllowUnorderedAccess, seq)
	return t
}

func (r *Renderer) allocPerGroupTex(tgtIdx int32, minW, minH int, seq uint64) (*gpuTex, bool) {
	return r.allocPoolTex(r.perGroupSlot, &r.perGroupPool, &r.framePerGroupIdx, tgtIdx, minW, minH, r.pixelFmt, d3d12ResFlagAllowRenderTarget, seq)
}

func bucketTransientDim(n int) int {
	if n <= 64 {
		return 64
	}
	if n <= 512 {
		return (n + 63) &^ 63
	}
	return (n + 127) &^ 127
}

func (r *Renderer) ensureTransientTex(t *gpuTex, minW, minH int, pf, flags uint32, seq uint64) bool {
	if t.res != 0 && t.w >= minW && t.h >= minH && t.fmt == pf && (t.flags&flags) == flags {
		t.lastUsedSeq = seq
		return false
	}
	bw, bh := max(bucketTransientDim(minW), t.w), max(bucketTransientDim(minH), t.h)
	r.retireTex(*t)
	*t = createTex2D(r.dev.dev, r.cpuSRVPool, r.rtvPool, pf, bw, bh, flags, d3d12ResStateCommon, d3d12BarrierLayoutCommon, false, d3d12DefaultCompMap4)
	t.lastUsedSeq = seq
	return true
}

const transientIdleTrimFrames = 120

func (r *Renderer) trimIdleTransients(seq uint64) {
	if seq <= transientIdleTrimFrames {
		return
	}
	trimOne := func(t *gpuTex) {
		if t.res != 0 && seq > t.lastUsedSeq && seq-t.lastUsedSeq >= transientIdleTrimFrames {
			r.retireTex(*t)
			*t = gpuTex{}
		}
	}
	trimOne(&r.scratchTex)
	trimOne(&r.dstCopyTex)
	trimOne(&r.swapCopyTex)
	trimOne(&r.blurPingTex)
	for _, t := range r.customBackPool {
		if t != nil {
			trimOne(t)
		}
	}
	for _, t := range r.blurPool {
		if t != nil {
			trimOne(t)
		}
	}
	for _, t := range r.perGroupPool {
		if t != nil {
			trimOne(t)
		}
	}
	for k, crt := range r.cacheRTs {
		if crt.tex.res != 0 && seq > crt.lastUsed && seq-crt.lastUsed >= transientIdleTrimFrames {
			r.retireTex(crt.tex)
			delete(r.cacheRTs, k)
		}
	}
	for len(r.cacheRTs) > 64 {
		var oldestKey uint64
		var oldestSeq uint64 = ^uint64(0)
		for k, crt := range r.cacheRTs {
			if crt.lastUsed < oldestSeq {
				oldestSeq, oldestKey = crt.lastUsed, k
			}
		}
		if crt := r.cacheRTs[oldestKey]; crt != nil && crt.tex.res != 0 {
			r.retireTex(crt.tex)
		}
		delete(r.cacheRTs, oldestKey)
	}
	if r.depthTex.res != 0 {
		wantDW, wantDH := bucketDepthDim(r.width), bucketDepthDim(r.height)
		if r.depthTex.w > wantDW+256 || r.depthTex.h > wantDH+256 {
			if r.depthOversizeSince == 0 {
				r.depthOversizeSince = seq
			} else if seq-r.depthOversizeSince >= transientIdleTrimFrames {
				_ = r.reallocDepthBuffer(wantDW, wantDH)
			}
		} else {
			r.depthOversizeSince = 0
		}
	}
}

func posOr(v, fb float32) float32 {
	if v > 0 {
		return v
	}
	return fb
}
