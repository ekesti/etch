//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"time"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

func (r *Renderer) addWaitSem(sem vkSemaphore, val uint64) {
	if sem == 0 || val == 0 {
		return
	}
	for i := range r.waitSems {
		if r.waitSems[i].sem == sem {
			if val > r.waitSems[i].val {
				r.waitSems[i].val = val
			}
			return
		}
	}
	r.waitSems = append(r.waitSems, waitSemRec{sem: sem, val: val})
}

func (r *Renderer) ensureAcqSem(idx int) vkSemaphore {
	if idx < 0 || idx >= len(r.acqSems) {
		return 0
	}
	if r.acqSems[idx] != 0 {
		return r.acqSems[idx]
	}
	if r.dev == nil || r.dev.dev == 0 || r.dev.dp.createSemaphore == 0 {
		return 0
	}
	sCI := vkSemaphoreCreateInfo{vkStructureTypeSemaphoreCreateInfo}
	var fresh vkSemaphore
	if vkCall4(r.dev.dp.createSemaphore, r.dev.dev, uintptr(unsafe.Pointer(&sCI)), 0, uintptr(unsafe.Pointer(&fresh))) == vkSuccess {
		r.acqSems[idx] = fresh
	}
	return r.acqSems[idx]
}

func (r *Renderer) acquireRenderTarget(seq uint64) (*vkTex, uint32, error) {
	r.curAcquireSem = 0
	r.waitSems = r.waitSems[:0]
	if r.isOffscreen {
		if r.offscreenTex.img == 0 {
			return nil, 0, gpu.ErrFrameSkipped
		}
		age := uint32(bool2Int(r.offscreenRendered && !r.needFullFrame))
		return &r.offscreenTex, age, nil
	}
	if r.surfaceLost || r.swapDirty || r.swap.swapchain == 0 || r.swap.width != uint32(r.width) || r.swap.height != uint32(r.height) {
		if err := r.rebuildSwapchain(uint32(r.width), uint32(r.height)); err != nil {
			if errors.Is(err, errSwapchainMinimized) {
				return nil, 0, gpu.ErrFrameSkipped
			}
			return nil, 0, err
		}
		if r.swap.swapchain == 0 {
			return nil, 0, gpu.ErrFrameSkipped
		}
	}
	imgIdx, acqSem, acqRes, ok := r.acquirer.take(r.swap.swapchain)
	if !ok {
		acqSem = r.ensureAcqSem(r.nextAcqSem)
		if acqSem == 0 {
			return nil, 0, r.oomError("acquire semaphore creation")
		}
		r.nextAcqSem = (r.nextAcqSem + 1) % len(r.acqSems)
		imgIdx, acqRes = r.acquirer.acquire(r.swap.swapchain, acqSem, ^uint64(0))
	}
	if acqRes == vkSuccess || acqRes == vkSuboptimalKHR {
		r.curAcquireSem = acqSem
	}
	if acqRes == vkErrorSurfaceLostKHR {
		r.surfaceLost = true
		r.swapDirty = true
		if err := r.rebuildSwapchain(uint32(r.width), uint32(r.height)); err != nil {
			if errors.Is(err, errSwapchainMinimized) {
				return nil, 0, gpu.ErrFrameSkipped
			}
			return nil, 0, err
		}
		return nil, 0, gpu.ErrFrameSkipped
	}
	if acqRes == vkErrorOutOfDateKHR {
		_ = r.rebuildSwapchain(uint32(r.width), uint32(r.height))
		return nil, 0, gpu.ErrFrameSkipped
	}
	if acqRes < 0 || int(imgIdx) >= len(r.swap.images) {
		r.drainAcquireSem()
		return nil, 0, gpu.ErrFrameSkipped
	}
	imgView, err := r.swap.ensureImageView(r.dev, imgIdx)
	if err != nil {
		r.drainAcquireSem()
		return nil, 0, err
	}
	prevSeq := r.swap.lastFrames[imgIdx]
	var age uint32
	if !r.needFullFrame && prevSeq > 0 && prevSeq < seq && seq-prevSeq <= 4 {
		age = uint32(seq - prevSeq)
	}
	r.curImgIdx, r.swap.lastFrames[imgIdx] = imgIdx, seq
	r.activeTex = &vkTex{img: r.swap.images[imgIdx], view: imgView, w: r.width, h: r.height, fmt: r.colorFmt, layout: r.swap.layouts[imgIdx], unowned: true}
	return r.activeTex, age, nil
}

func (r *Renderer) buildActiveDirty(sc *scene.GPUScene, bufAge uint32, vpW, vpH, scale float32) ([]geom.RectF, gpu.DirtyStatus) {
	if bufAge == 0 || (r.lastReportedAge > 0 && bufAge > r.lastReportedAge) || r.needFullFrame || len(sc.DirtyRects) == 0 {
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

func (r *Renderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	var stats gpu.FrameStats
	if r == nil || r.dev == nil || r.dev.closed.Load() || r.dev.lost.Load() || sc == nil || plan == nil {
		return stats, nil
	}
	if r.activeSlot != nil {
		_ = r.Present()
	}
	slot := &r.slots[r.curSlot]
	if slot.submitVal > 0 {
		if err := r.waitTimeline(r.timelineSem, slot.submitVal); err != nil {
			slot.submitVal = 0
			return stats, err
		}
		if r.lastTexReg != nil && r.texTimeline != 0 {
			r.lastTexReg.CompleteTimeline(r.texTimeline, slot.submitVal)
		}
		slot.submitVal = 0
	}
	completedVal := r.completedTimeline(r.timelineSem)
	r.dev.psoRetirer.Drain(false, r.dev.destroyPipeline)
	if res.Textures != nil {
		tid := r.ensureTexTimeline(res.Textures)
		res.Textures.CompleteTimeline(tid, completedVal)
	} else if r.lastTexReg != nil && r.texTimeline != 0 {
		r.lastTexReg.CompleteTimeline(r.texTimeline, completedVal)
	}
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
	nextSeq := r.frameSeq.Load() + 1
	mainTex, bufAge, err := r.acquireRenderTarget(nextSeq)
	if err != nil {
		return stats, err
	}
	seq := r.frameSeq.Add(1)
	if seq != nextSeq && !r.isOffscreen && int(r.curImgIdx) < len(r.swap.lastFrames) {
		r.swap.lastFrames[r.curImgIdx] = seq
	}
	tStart := time.Now()
	if !slot.ensureAllStatic(r.dev) {
		r.abortFrame()
		return stats, r.oomError("static buffer allocation")
	}
	vkCall3NoPtr(r.dev.dp.resetCommandPool, r.dev.dev, uintptr(slot.cmdPool), 0)
	r.sc.cbi = vkCommandBufferBeginInfo{vkStructureTypeCommandBufferBeginInfo, 0, vkCommandBufferUsageOneTimeSubmitBit}
	if err := r.dev.vkErr("vkBeginCommandBuffer", vkCall2(r.dev.dp.beginCommandBuffer, slot.cmd, uintptr(unsafe.Pointer(&r.sc.cbi)))); err != nil {
		r.abortFrame()
		return stats, err
	}
	r.activeSlot, r.activeDS = slot, &r.dsSlots[r.curSlot]
	r.setRenderBusy(true)
	completed := false
	defer func() {
		if !completed {
			r.abortFrame()
		}
	}()
	r.activeDS.layer.used, r.activeDS.tbdrLayer.used, r.activeDS.tbdrInput.used, r.activeDS.blur.used, r.activeDS.custom.used = 0, 0, 0, 0, 0
	r.activeDS.tex.used = min(1, len(r.activeDS.tex.sets))
	r.activeDS.cachedTexUsedThisFrame = false
	r.nextTexIdx, r.nextMetaIdx, r.backdropCount = 0, 8, 0
	r.frameBlurIdx, r.framePerGroupIdx, r.frameCustomBackIdx = 0, 0, 0
	r.hasCustomItems, r.mainOpened, r.mainOpen, r.scratchCleared, r.exportDirty = false, false, false, false, false
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.curTBDRTier, r.curTBDRNumAtts, r.curTBDRWriteSlot, r.curLayerDepth, r.tbdrNeedPrivate = -1, 1, 0, 0, false
	r.store.beginFrame(slot.cmd, r.curSlot, completedVal, r.timelineVal.Load()+1)
	r.trimIdleTransients(seq)
	whiteTex, zeroTex := r.store.ensureFallbacks()
	if res.MaskAtlas != nil || res.ShapeAtlas != nil || res.ColorAtlas != nil {
		ss := r.atlasSync.Sync(res, r.store)
		stats.UploadedBytes, stats.StagedCopies = stats.UploadedBytes+ss.UploadedBytes, stats.StagedCopies+ss.PartialRects+ss.FullPages
	}
	r.store.sweepEvicted(res.Images, res.Textures)
	baseScale := max(r.scale, 1)
	scale, vpW, vpH := posOr(sc.Scale, baseScale), posOr(sc.LayoutWidth, float32(r.width)/baseScale), posOr(sc.LayoutHeight, float32(r.height)/baseScale)
	if slot.texSlotMap.ptr != nil && len(slot.texSlotClear) > 0 {
		sm := unsafe.Slice((*uint16)(slot.texSlotMap.ptr), 65536)
		for _, k := range slot.texSlotClear {
			sm[k] = 0
		}
		slot.texSlotClear = slot.texSlotClear[:0]
	}
	clear(r.boundTexs[:])
	clear(r.texMetasHost[:])
	clear(r.backdropTexs[:])
	stats.CacheLayerRejects = plan.CacheLayerRejects
	r.resolveSceneTextures(sc, res, seq, slot, &stats)
	psos, err := r.dev.ensurePSOSet(r.colorFmt)
	if err != nil {
		return stats, err
	}
	nTargets := len(plan.Targets)
	if cap(r.targetSkipped) < nTargets {
		r.targetSkipped = make([]bool, nTargets)
		r.blurTargetSlot, r.perGroupSlot, r.targetSlots = make([]int32, nTargets), make([]int32, nTargets), make([]uint8, nTargets)
	} else {
		r.targetSkipped = r.targetSkipped[:nTargets]
		r.blurTargetSlot, r.perGroupSlot, r.targetSlots = r.blurTargetSlot[:nTargets], r.perGroupSlot[:nTargets], r.targetSlots[:nTargets]
	}
	clear(r.targetSkipped)
	clear(r.targetSlots)
	for i := range r.blurTargetSlot {
		r.blurTargetSlot[i], r.perGroupSlot[i] = -1, -1
	}
	// Decide TBDR activation BEFORE ResolveActiveDirtyRects / culling (VK-MG-01).
	if caps := r.Caps(); plan.Mode == gpu.RDGLowerTBDRMemoryless && len(sc.LayerOps) > 0 && caps.HasLazilyAllocated && caps.MaxMemorylessDepth > 0 {
		d, maxD := 0, 0
		for i := range plan.Passes {
			switch plan.Passes[i].Kind {
			case gpu.RDGPassLayerPush:
				d++
				maxD = max(maxD, d)
			case gpu.RDGPassLayerPop:
				if d > 0 {
					d--
				}
			case gpu.RDGPassComputeROIBlur, gpu.RDGPassExport, gpu.RDGPassScratchGroup:
				if d > 0 {
					r.tbdrNeedPrivate = true
				}
			case gpu.RDGPassMainRender:
				if tIdx := plan.Passes[i].TargetIdx; tIdx >= 0 && int(tIdx) < nTargets && !plan.Targets[tIdx].Memoryless && d > 0 {
					r.tbdrNeedPrivate = true
				}
				if r.hasCustomItems && d > 0 {
					r.tbdrNeedPrivate = true
				}
			}
		}
		if maxD > 0 && maxD <= min(int(caps.MaxMemorylessDepth), 4) {
			tier := [5]int{-1, 0, 1, 2, 2}[min(maxD, 4)]
			if _, err = r.dev.ensureTBDRTier(psos, r.colorFmt, tier); err != nil {
				return stats, err
			}
			if r.ensureTBDRTexs(tbdrTierSpec[tier].extraAtts, r.tbdrNeedPrivate) {
				r.curTBDRTier = tier
				r.curTBDRNumAtts = tbdrTierSpec[tier].numAtts
			}
		}
	}
	// Skip offscreen IMR scratch groups whose live opacity is 0 (e.g. faded-out L1 BindOpacity layers)
	// or whose clipped viewport rect is empty, along with any blur or child scratch pass feeding exclusively into them.
	for t := range nTargets {
		if !plan.Targets[t].Memoryless && plan.Targets[t].ExportID == 0 && (plan.Targets[t].Width == 0 || plan.Targets[t].Height == 0) {
			r.targetSkipped[t] = true
		}
	}
	for i := len(plan.Passes) - 1; i >= 0; i-- {
		p := &plan.Passes[i]
		if p.TargetIdx < 0 || int(p.TargetIdx) >= nTargets || plan.Targets[p.TargetIdx].Memoryless {
			continue
		}
		switch p.Kind {
		case gpu.RDGPassScratchGroup:
			if p.DstTargetIdx >= 0 && int(p.DstTargetIdx) < nTargets && r.targetSkipped[p.DstTargetIdx] {
				r.targetSkipped[p.TargetIdx] = true
				continue
			}
			if p.Blend == scene.BlendNormal && p.Mask == 0 {
				if alpha, cf, isMask := layerOpAttrs(p, sc); !isMask && alpha <= 1e-4 && cf == [4]float32{} {
					r.targetSkipped[p.TargetIdx] = true
				}
			}
		case gpu.RDGPassComputeROIBlur:
			if r.targetSkipped[p.TargetIdx] && p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < nTargets && !plan.Targets[p.SecondaryTargetIdx].Memoryless {
				r.targetSkipped[p.SecondaryTargetIdx] = true
			}
		}
	}
	activeDirty, dirtyStatus := r.buildActiveDirty(sc, bufAge, vpW, vpH, scale)
	partialDirty := dirtyStatus == gpu.DirtyPartial
	dirtyEmpty := dirtyStatus == gpu.DirtyEmpty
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
			if crt := r.cacheRTs[td.CacheKey]; crt != nil && crt.tex.img != 0 &&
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
		return stats, r.oomError("scene pool upload")
	}
	hasBackdropBlur := false
	for i := range plan.Passes {
		if plan.Passes[i].Kind == gpu.RDGPassComputeROIBlur && isBackdropBlurPass(sc, plan, i) {
			hasBackdropBlur = true
			break
		}
	}
	nItems, nSpans, dirtyCount := uint32(len(sc.Items)), uint32(len(sc.Spans)), uint32(len(activeDirty))
	useCPU := plan.CullMode == scene.CullCPU || hasBackdropBlur || nItems == 0 || !r.dev.hasDrawIndirectFirstInstance || !r.dev.hasSubgroupComputeArith || r.dev.psoCull == 0
	if !r.prepareSpansAndCull(sc, activeDirty, dirtyEmpty, useCPU, slot, nItems, nSpans, vpW, vpH, &stats, res.Materials) {
		return stats, r.oomError("cull buffer allocation")
	}
	r.store.endUploads()
	if slot.stageOff > 0 {
		cmdMemBarrier2With(&r.sc.memBar, &r.sc.dep, r.dev, slot.cmd, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit, vkPipelineStage2ComputeShaderBit|vkPipelineStage2VertexShaderBit|vkPipelineStage2FragmentShaderBit, vkAccess2ShaderStorageReadBit)
	}
	if slot.sceneDirty {
		if !r.updateSceneDescriptorSet(slot) {
			return stats, r.oomError("scene descriptor set")
		}
		slot.sceneDirty = false
	}
	curTexDS, err := r.updateSceneTexDescriptorSet(whiteTex, zeroTex)
	if err != nil || curTexDS == 0 {
		if err == nil {
			err = r.oomError("scene texture descriptor set")
		}
		return stats, err
	}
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
	tinyNoDepth := partialDirty && useCPU && r.curTBDRTier < 0 && (len(r.drawList.OpaqueIndices) == 0 || len(r.drawList.DrawIndices) <= 64)
	r.mainUseDepth = !tinyNoDepth
	r.mainPreserveDepth = r.mainUseDepth && (plan.MainNeedsDepthPreserve || r.hasCustomItems)
	gpuSpanCount := nSpans
	if !useCPU {
		gpuSpanCount = uint32(len(r.cullPlan.Spans))
	}
	baseU := frameUniformsGPU{ItemCount: nItems, SpanCount: gpuSpanCount, VPW: vpW, VPH: vpH, Scale: scale, DirtyRectCount: dirtyCount, TargetW: float32(r.width) / scale, TargetH: float32(r.height) / scale, ChunkCount: uint32(len(r.cullPlan.Chunks)), SceneFlags: sceneFlags}
	for i := 0; i < len(plan.Passes); i++ {
		p := &plan.Passes[i]
		if dirtyEmpty {
			switch p.Kind {
			case gpu.RDGPassGPUCull:
				if !useCPU && nItems > 0 {
					gx := max(baseU.ChunkCount, 1)
					r.dispatchCull(slot, curTexDS, r.dev.psoCull, gx, baseU, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageReadBit)
					r.dispatchCull(slot, curTexDS, r.dev.psoCullSpans, 1, baseU, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageReadBit)
					r.dispatchCull(slot, curTexDS, r.dev.psoCullScatter, gx, baseU, vkPipelineStage2DrawIndirectBit|vkPipelineStage2VertexShaderBit, vkAccess2IndirectCommandReadBit|vkAccess2ShaderStorageReadBit)
				}
			case gpu.RDGPassExport:
				exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
				if exportOnly && p.TargetIdx >= 0 && int(p.TargetIdx) < nTargets && plan.Targets[p.TargetIdx].ExportID != 0 && plan.Targets[p.TargetIdx].Width > 0 && plan.Targets[p.TargetIdx].Height > 0 {
					r.closeMainTarget()
					r.encodeExportPass(mainTex, p, plan.Targets[p.TargetIdx], sc, plan, slot, psos, curTexDS, baseU, useCPU, partialDirty, seq, &stats, res)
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
				gx := max(baseU.ChunkCount, 1)
				r.dispatchCull(slot, curTexDS, r.dev.psoCull, gx, baseU, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageReadBit)
				r.dispatchCull(slot, curTexDS, r.dev.psoCullSpans, 1, baseU, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageReadBit)
				r.dispatchCull(slot, curTexDS, r.dev.psoCullScatter, gx, baseU, vkPipelineStage2DrawIndirectBit|vkPipelineStage2VertexShaderBit, vkAccess2IndirectCommandReadBit|vkAccess2ShaderStorageReadBit)
			}
		case gpu.RDGPassComputeROIBlur:
			needMain := false
			anyActive := false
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
				anyActive = true
				sec := bp.SecondaryTargetIdx
				if sec < 0 || (int(sec) < nTargets && plan.Targets[sec].Memoryless) {
					needMain = true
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
			if needMain {
				r.ensureMainTarget(mainTex, sc, partialDirty, &stats)
				r.closeMainTarget()
				r.transitionTex(mainTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderSampledReadBit)
			} else {
				r.closeMainTarget()
			}
			for ; i < batchEnd; i++ {
				if bp := &plan.Passes[i]; bp.TargetIdx >= 0 && int(bp.TargetIdx) < nTargets && plan.Targets[bp.TargetIdx].Width > 0 && plan.Targets[bp.TargetIdx].Height > 0 {
					if r.targetSkipped[bp.TargetIdx] {
						if isBackdropBlurPass(sc, plan, i) && r.backdropCount < 7 {
							r.backdropCount++
						}
						continue
					}
					r.encodeROIBlur(mainTex, sc, plan, i, slot, plan.Targets[bp.TargetIdx], bp, scale, seq, &stats)
					stats.BlurPasses++
				}
			}
			i--
			curTexDS, err = r.updateSceneTexDescriptorSet(whiteTex, zeroTex)
			if err != nil || curTexDS == 0 {
				if err == nil {
					err = r.oomError("blur texture descriptor set")
				}
				return stats, err
			}
		case gpu.RDGPassExport:
			if hasTgt && plan.Targets[p.TargetIdx].ExportID != 0 && plan.Targets[p.TargetIdx].Width > 0 && plan.Targets[p.TargetIdx].Height > 0 {
				r.closeMainTarget()
				r.encodeExportPass(mainTex, p, plan.Targets[p.TargetIdx], sc, plan, slot, psos, curTexDS, baseU, useCPU, partialDirty, seq, &stats, res)
			}
		case gpu.RDGPassLayerPush, gpu.RDGPassLayerPop:
			r.encodeTBDRLayerOp(mainTex, p, sc, plan, psos, scale, partialDirty, &stats)
		case gpu.RDGPassScratchGroup:
			if r.curTBDRTier >= 0 && (p.DstTargetIdx < 0 || (int(p.DstTargetIdx) < nTargets && plan.Targets[p.DstTargetIdx].Memoryless)) {
				r.encodeTBDRScratchPop(mainTex, p, sc, plan, psos, scale, seq, partialDirty, &stats)
			} else {
				r.encodeScratchGroupPop(mainTex, p, sc, plan, psos, scale, seq, partialDirty, activeDirty, &stats)
			}
		case gpu.RDGPassMainRender:
			if hasTgt && !plan.Targets[p.TargetIdx].Memoryless {
				if r.targetSkipped[p.TargetIdx] {
					continue
				}
				r.closeMainTarget()
				td := plan.Targets[p.TargetIdx]
				if td.Storage == gpu.RDGStoragePerGroup || td.Storage == gpu.RDGStorageCache {
					var rt *vkTex
					var needsClear bool
					if td.Storage == gpu.RDGStorageCache {
						rt, needsClear = r.allocCacheTex(td, scale, seq)
					} else {
						rt, needsClear = r.allocPerGroupTex(p.TargetIdx, int(max(td.Width, 1)), int(max(td.Height, 1)), seq)
					}
					if rt != nil && rt.img != 0 {
						r.renderTargetPass(rt, needsClear, sc, useCPU, p, slot, psos.unifiedNoDepth, psos.backdropNoDepth, curTexDS, baseU, float32(p.CopyROI.X), float32(p.CopyROI.Y), float32(rt.w)/scale, float32(rt.h)/scale, seq, &stats, res)
						r.transitionTex(rt, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
					}
				} else {
					i = r.renderScratchBatch(plan, i, sc, useCPU, slot, psos, curTexDS, baseU, scale, seq, &stats, res)
				}
				continue
			}
			r.ensureMainTarget(mainTex, sc, partialDirty, &stats)
			uniPSO, ezPSO, backdropPSO, activeSlot := psos.unified, psos.earlyZ, psos.backdrop, 0
			useDepth := r.mainUseDepth
			if r.curTBDRTier >= 0 {
				if hasTgt {
					activeSlot = int(r.slotAt(p.TargetIdx, uint32(min(r.curLayerDepth, r.curTBDRNumAtts-1))))
				}
				t := &psos.tbdr[r.curTBDRTier]
				uniPSO, ezPSO, backdropPSO = t.unified[activeSlot], t.earlyZ[activeSlot], t.backdrop[activeSlot]
				r.setTBDRWriteSlot(slot.cmd, activeSlot)
			} else if tinyNoDepth {
				uniPSO, ezPSO, backdropPSO = psos.unifiedNoDepth, 0, psos.backdropNoDepth
			}
			u := baseU
			u.BackdropCount = r.backdropCount
			r.encodeSpanRange(mainTex, nil, mainTex, sc, useCPU, p, slot, uniPSO, ezPSO, backdropPSO, curTexDS, u, useDepth, partialDirty && activeSlot == 0, r.curTBDRNumAtts, activeSlot, seq, &stats, res)
		}
	}
	if !r.mainOpened && !dirtyEmpty {
		r.ensureMainTarget(mainTex, sc, partialDirty, &stats)
	}
	r.closeMainTarget()
	if r.isOffscreen {
		r.transitionTex(mainTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
	} else {
		r.transitionTex(mainTex, vkImageLayoutPresentSrcKHR, vkPipelineStage2BottomOfPipeBit, vkAccess2None)
		r.swap.layouts[r.curImgIdx] = mainTex.layout
	}
	if err := r.dev.vkErr("vkEndCommandBuffer", vkCall1(r.dev.dp.endCommandBuffer, slot.cmd)); err != nil {
		return stats, err
	}
	completed = true
	r.offscreenRendered, r.needFullFrame = r.offscreenRendered || r.isOffscreen, false
	stats.EncodeNS = time.Since(tStart).Nanoseconds()
	r.lastCPUEncodeUS = float64(stats.EncodeNS) / 1000.0
	stats.CPUEncodeUS = r.lastCPUEncodeUS
	return stats, nil
}

func (r *Renderer) drainOrReplaceAcquireSem(sem vkSemaphore, markSwapDirty bool) {
	if r == nil || sem == 0 {
		return
	}
	if markSwapDirty && !r.isOffscreen {
		r.swapDirty = true
	}
	if r.dev == nil || r.dev.dev == 0 || r.dev.closed.Load() || r.dev.lost.Load() {
		return
	}
	drained := false
	if r.dev.queue != 0 && r.dev.dp.queueSubmit2 != 0 {
		waitInfo := vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, sem, 0, vkPipelineStage2ColorAttOutputBit}
		var val uint64
		var sigInfo vkSemaphoreSubmitInfo
		var sigN, sigPtr uint64
		if r.timelineSem != 0 {
			val = r.timelineVal.Load() + 1
			sigInfo = vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, r.timelineSem, val, vkPipelineStage2AllCommandsBit}
			sigN, sigPtr = 1, uint64(uintptr(unsafe.Pointer(&sigInfo)))
		}
		sub := vkSubmitInfo2{vkStructureTypeSubmitInfo2, 0, u64(0, 1), uint64(uintptr(unsafe.Pointer(&waitInfo))), 0, 0, sigN, sigPtr}
		r.dev.queueMu.Lock()
		res := vkCall4(r.dev.dp.queueSubmit2, r.dev.queue, 1, uintptr(unsafe.Pointer(&sub)), 0)
		r.dev.queueMu.Unlock()
		runtime.KeepAlive(&waitInfo)
		runtime.KeepAlive(&sigInfo)
		runtime.KeepAlive(&sub)
		if r.dev.vkErr("vkQueueSubmit2(drainAcquire)", res) == nil {
			if r.timelineSem != 0 {
				r.timelineVal.Store(val)
				r.lastSubmittedFence.Store(val)
				if r.waitTimeline(r.timelineSem, val) == nil {
					drained = true
				}
			} else {
				r.dev.waitIdle()
				drained = true
			}
		}
	}
	if drained || r.dev.lost.Load() {
		return
	}
	// If queue submit or timeline wait failed, fall back to device waitIdle (never
	// waitAllInFlight alone — VUID-vkDestroySemaphore-semaphore-05149) and recreate
	// that exact semaphore slot so no signaled binary semaphore remains in r.acqSems.
	r.dev.waitIdle()
	for i := range r.acqSems {
		if r.acqSems[i] != sem {
			continue
		}
		r.dev.destroyHandles(r.dev.dp.destroySemaphore, sem)
		r.acqSems[i] = 0
		if r.dev.dp.createSemaphore != 0 {
			sCI := vkSemaphoreCreateInfo{vkStructureTypeSemaphoreCreateInfo}
			var fresh vkSemaphore
			if vkCall4(r.dev.dp.createSemaphore, r.dev.dev, uintptr(unsafe.Pointer(&sCI)), 0, uintptr(unsafe.Pointer(&fresh))) == vkSuccess {
				r.acqSems[i] = fresh
			}
		}
		break
	}
}

func (r *Renderer) drainAcquireSem() {
	if r == nil || r.curAcquireSem == 0 {
		return
	}
	sem := r.curAcquireSem
	r.curAcquireSem = 0
	r.drainOrReplaceAcquireSem(sem, true)
}

func (r *Renderer) oomError(op string) error {
	if r != nil && r.dev != nil && r.dev.lost.Load() {
		return gpu.ErrDeviceLost
	}
	return fmt.Errorf("vulkan: %s failed", op)
}

func (r *Renderer) abortFrame() {
	if r == nil || (r.activeSlot == nil && r.curAcquireSem == 0) {
		return
	}
	if slot := r.activeSlot; slot != nil {
		slot.upload.Invalidate()
		if r.mainOpen && r.dev != nil && r.dev.dp.cmdEndRendering != 0 {
			vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
			r.mainOpen = false
		}
		if r.dev != nil && r.dev.dev != 0 {
			if r.dev.dp.endCommandBuffer != 0 {
				_ = vkCall1(r.dev.dp.endCommandBuffer, slot.cmd)
			}
			if r.dev.dp.resetCommandPool != 0 && slot.cmdPool != 0 {
				vkCall3NoPtr(r.dev.dp.resetCommandPool, r.dev.dev, uintptr(slot.cmdPool), 0)
			}
		}
		if r.store != nil {
			r.store.rollbackPendingAcquires()
			r.store.activeCmd, r.store.dirtyTransfers = 0, r.store.dirtyTransfers[:0]
		}
		r.activeSlot, r.activeDS, r.activeTex, r.waitSems, r.exportDirty, r.needFullFrame = nil, nil, nil, r.waitSems[:0], false, true
		r.pendingExportIDs = r.pendingExportIDs[:0]
		r.setRenderBusy(false)
	}
	r.drainAcquireSem()
}

func (r *Renderer) Present() error {
	if r == nil || r.activeSlot == nil {
		return nil
	}
	slot := r.activeSlot
	acqSem := r.curAcquireSem
	submitVal := r.timelineVal.Load() + 1
	r.activeSlot, r.curAcquireSem = nil, 0
	r.waitSemInfos = r.waitSemInfos[:0]
	if acqSem != 0 {
		r.waitSemInfos = append(r.waitSemInfos, vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, acqSem, 0, vkPipelineStage2ColorAttOutputBit})
	}
	for _, ws := range r.waitSems {
		r.waitSemInfos = append(r.waitSemInfos, vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, ws.sem, ws.val, vkPipelineStage2FragmentShaderBit})
	}
	waitN, sigN := uint32(len(r.waitSemInfos)), uint32(1)
	var waitPtr uint64
	if waitN > 0 {
		waitPtr = uint64(uintptr(unsafe.Pointer(&r.waitSemInfos[0])))
	}
	r.sigSemInfos[0] = vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, r.timelineSem, submitVal, vkPipelineStage2AllCommandsBit}
	if !r.isOffscreen && int(r.curImgIdx) < len(r.swap.renderDoneSems) {
		r.sigSemInfos[sigN], sigN = vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, r.swap.renderDoneSems[r.curImgIdx], 0, vkPipelineStage2AllCommandsBit}, sigN+1
	}
	var exportSigVal uint64
	if r.exportDirty && r.exportSem != 0 {
		exportSigVal = r.exportVal.Load() + 1
		r.sigSemInfos[sigN], sigN = vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, r.exportSem, exportSigVal, vkPipelineStage2AllCommandsBit}, sigN+1
	}
	r.sc.cbInfo = vkCommandBufferSubmitInfo{vkStructureTypeCommandBufferSubmitInfo, 0, uint64(slot.cmd)}
	r.sc.sub = vkSubmitInfo2{vkStructureTypeSubmitInfo2, 0, u64(0, waitN), waitPtr, 1, uint64(uintptr(unsafe.Pointer(&r.sc.cbInfo))), uint64(sigN), uint64(uintptr(unsafe.Pointer(&r.sigSemInfos[0])))}
	var presFence vkFence
	if !r.isOffscreen && r.swap.swapchain != 0 && r.dev.hasSwapchainMaint1 && r.dev.dp.createFence != 0 {
		presFence = r.swap.acquirePresentFence(r.dev)
	}
	var notifier driver.PresentNotifier
	if !r.isOffscreen && r.swap.swapchain != 0 {
		if pn, ok := r.host.(driver.PresentNotifier); ok {
			notifier = pn
			notifier.WillPresent()
		}
	}
	r.dev.queueMu.Lock()
	res := vkCall4(r.dev.dp.queueSubmit2, r.dev.queue, 1, uintptr(unsafe.Pointer(&r.sc.sub)), 0)
	var presRes vkResult
	presented := false
	if res == vkSuccess && !r.isOffscreen && r.swap.swapchain != 0 {
		var piNext uint64
		if r.dev.hasIncrementalPresent && !r.needFullFrame && len(r.dirtyPxRects) > 0 && len(r.dirtyPxRects) <= len(r.sc.presentRects) {
			n := 0
			for _, dr := range r.dirtyPxRects {
				w, h := dr.Dx(), dr.Dy()
				if w <= 0 || h <= 0 {
					continue
				}
				r.sc.presentRects[n] = vkRectLayerKHR{
					Offset: vkOffset2D{X: int32(dr.Min.X), Y: int32(dr.Min.Y)},
					Extent: vkExtent2D{Width: uint32(w), Height: uint32(h)},
				}
				n++
			}
			if n > 0 {
				r.sc.presentRegion = vkPresentRegionKHR{
					RectangleCount: uint32(n),
					PRectangles:    uintptr(unsafe.Pointer(&r.sc.presentRects[0])),
				}
				r.sc.presentRegions = vkPresentRegionsKHR{
					SType:          vkStructureTypePresentRegionsKHR,
					SwapchainCount: 1,
					PRegions:       uintptr(unsafe.Pointer(&r.sc.presentRegion)),
				}
				piNext = uint64(uintptr(unsafe.Pointer(&r.sc.presentRegions)))
			}
		}
		if presFence != 0 {
			r.sc.presentFence = presFence
			r.sc.presentFenceInfo = vkSwapchainPresentFenceInfoEXT{
				SType:          vkStructureTypeSwapchainPresentFenceInfoEXT,
				PNext:          uintptr(piNext),
				SwapchainCount: 1,
				PFences:        uintptr(unsafe.Pointer(&r.sc.presentFence)),
			}
			piNext = uint64(uintptr(unsafe.Pointer(&r.sc.presentFenceInfo)))
		}
		r.sc.pi = vkPresentInfoKHR{vkStructureTypePresentInfoKHR, piNext, 1, uint64(uintptr(unsafe.Pointer(&r.swap.renderDoneSems[r.curImgIdx]))), 1, uint64(uintptr(unsafe.Pointer(&r.swap.swapchain))), uint64(uintptr(unsafe.Pointer(&r.curImgIdx)))}
		presentQ := r.swap.presentQueue
		if presentQ == 0 {
			presentQ = r.dev.queue
		}
		presRes = vkCall2(r.dev.dp.queuePresentKHR, presentQ, uintptr(unsafe.Pointer(&r.sc.pi)))
		runtime.KeepAlive(&r.sc.presentRects)
		runtime.KeepAlive(&r.sc.presentRegion)
		runtime.KeepAlive(&r.sc.presentRegions)
		runtime.KeepAlive(&r.sc.presentFence)
		runtime.KeepAlive(&r.sc.presentFenceInfo)
		presented = presRes == vkSuccess || presRes == vkSuboptimalKHR
	}
	r.dev.queueMu.Unlock()
	if notifier != nil {
		notifier.DidPresent(presented)
	}
	if res == vkSuccess {
		r.timelineVal.Store(submitVal)
		slot.submitVal = submitVal
		r.lastSubmittedFence.Store(submitVal)
		r.store.commitPendingAcquires()
		if exportSigVal != 0 {
			r.exportVal.Store(exportSigVal)
			for _, id := range r.pendingExportIDs {
				if ert := r.exportRTs[id]; ert != nil {
					ert.signalVal = exportSigVal
				}
			}
		}
		if !r.isOffscreen && r.swap.swapchain != 0 {
			if presFence != 0 {
				if presented {
					r.swap.presentFences = append(r.swap.presentFences, presFence)
					r.swap.reapPresentFences(r.dev)
				} else {
					// Never retain or await a fence from a failed vkQueuePresentKHR (MT-11).
					r.dev.destroyHandles(r.dev.dp.destroyFence, presFence)
					r.swap.presentFailed = true
				}
			} else {
				// Either VK_EXT_swapchain_maintenance1 is absent, fence allocation failed,
				// or present failed; require device/queue idle before destroying retired swapchains.
				r.swap.presentFailed = true
			}
		} else if presFence != 0 {
			r.dev.destroyHandles(r.dev.dp.destroyFence, presFence)
		}
	} else {
		if presFence != 0 {
			r.dev.destroyHandles(r.dev.dp.destroyFence, presFence)
		}
		slot.submitVal = 0
		slot.upload.Invalidate()
		r.store.rollbackPendingAcquires()
		r.needFullFrame = true
		if acqSem != 0 {
			r.drainOrReplaceAcquireSem(acqSem, true)
		}
	}
	r.exportDirty = false
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.setRenderBusy(false)
	if presRes == vkErrorSurfaceLostKHR {
		r.surfaceLost = true
		r.swapDirty = true
		r.needFullFrame = true
	} else if presRes == vkErrorOutOfDateKHR || presRes == vkSuboptimalKHR {
		r.swapDirty = true
	} else if presRes < 0 {
		return r.dev.vkErr("vkQueuePresentKHR", presRes)
	}
	if res != vkSuccess {
		return r.dev.vkErr("vkQueueSubmit2", res)
	}
	r.curSlot = (r.curSlot + 1) % maxInFlight
	if !r.isOffscreen && r.swap.swapchain != 0 {
		r.swap.reclaimRetired(r.dev, r.completedTimeline(r.timelineSem), false)
		nowNS := time.Now().UnixNano()
		recentResize := r.lastResizeNS != 0 && nowNS-r.lastResizeNS <= int64(250*time.Millisecond)
		if r.motionActive && !r.swapDirty && !recentResize {
			if nextSem := r.ensureAcqSem(r.nextAcqSem); nextSem != 0 && r.acquirer.start(r.swap.swapchain, nextSem) {
				r.nextAcqSem = (r.nextAcqSem + 1) % len(r.acqSems)
			}
		}
		r.lastPresentNS = nowNS
	}
	if r.host != nil && !r.firstSent {
		r.firstSent = true
		r.host.FirstFrame()
	}
	return nil
}

var layoutSync = [8][2]vkFlags64{
	vkImageLayoutUndefined:              {vkPipelineStage2TopOfPipeBit, vkAccess2None},
	vkImageLayoutGeneral:                {vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageWriteBit},
	vkImageLayoutColorAttachmentOptimal: {vkPipelineStage2ColorAttOutputBit, vkAccess2ColorAttachmentWriteBit},
	vkImageLayoutShaderReadOnlyOptimal:  {vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit},
	vkImageLayoutTransferSrcOptimal:     {vkPipelineStage2AllTransferBit, vkAccess2TransferReadBit},
	vkImageLayoutTransferDstOptimal:     {vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit},
}

func (r *Renderer) transitionTex(t *vkTex, newLayout uint32, dstStage, dstAccess vkFlags64) {
	if t == nil || t.img == 0 || t.layout == newLayout {
		return
	}
	r.barrierTexLayout(t, newLayout, dstStage, dstAccess)
}

func resolveBarrierSrcSync(isSwapchainTarget bool, curLayout uint32) (vkFlags64, vkFlags64) {
	if isSwapchainTarget && (curLayout == vkImageLayoutUndefined || curLayout == vkImageLayoutPresentSrcKHR) {
		// Synchronization2 TOP_OF_PIPE == NONE in the first scope and does not chain with acqSem's
		// COLOR_ATTACHMENT_OUTPUT wait; chain explicitly at COLOR_ATTACHMENT_OUTPUT instead.
		return vkPipelineStage2ColorAttOutputBit, vkAccess2None
	}
	if curLayout == vkImageLayoutRenderingLocalRead {
		return vkPipelineStage2ColorAttOutputBit | vkPipelineStage2FragmentShaderBit,
			vkAccess2ColorAttachmentReadBit | vkAccess2ColorAttachmentWriteBit | vkAccess2InputAttachmentReadBit
	}
	if int(curLayout) < len(layoutSync) && layoutSync[curLayout][0] != 0 {
		return layoutSync[curLayout][0], layoutSync[curLayout][1]
	}
	return vkPipelineStage2BottomOfPipeBit, vkAccess2None
}

func (r *Renderer) barrierTexLayout(t *vkTex, newLayout uint32, dstStage, dstAccess vkFlags64) {
	if t == nil || t.img == 0 {
		return
	}
	isSwapTarget := !r.isOffscreen && r.activeTex != nil && t == r.activeTex
	srcStage, srcAccess := resolveBarrierSrcSync(isSwapTarget, t.layout)
	cmdImageBarrier2With(&r.sc.imgBar, &r.sc.dep, r.dev, r.activeSlot.cmd, t.img, vkImageAspectColorBit, t.layout, newLayout, srcStage, srcAccess, dstStage, dstAccess)
	t.layout = newLayout
}

func (r *Renderer) copyTexRect(src, dst *vkTex, sx, sy, w, h int32) {
	r.transitionTex(src, vkImageLayoutTransferSrcOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferReadBit)
	r.transitionTex(dst, vkImageLayoutTransferDstOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit)
	r.sc.ic = vkImageCopy{vkImageSubresourceLayers{vkImageAspectColorBit, 0, 0, 1}, vkOffset3D{sx, sy, 0}, vkImageSubresourceLayers{vkImageAspectColorBit, 0, 0, 1}, vkOffset3D{}, vkExtent3D{uint32(w), uint32(h), 1}}
	vkCall7(r.dev.dp.cmdCopyImage, r.activeSlot.cmd, uintptr(src.img), vkImageLayoutTransferSrcOptimal, uintptr(dst.img), vkImageLayoutTransferDstOptimal, 1, uintptr(unsafe.Pointer(&r.sc.ic)))
}

func (r *Renderer) setScissor(cmd vkCommandBuffer, x, y int32, w, h uint32) {
	r.sc.scRect = vkRect2D{vkOffset2D{x, y}, vkExtent2D{w, h}}
	vkCall4(r.dev.dp.cmdSetScissor, cmd, 0, 1, uintptr(unsafe.Pointer(&r.sc.scRect)))
}

func (r *Renderer) beginDynamicRender(cAtts *vkRenderingAttachmentInfo, nAtts uint32, depth *vkTex, depthLoadOp, depthStoreOp uint32, w, h int) {
	cmd := r.activeSlot.cmd
	r.sc.ri = vkRenderingInfo{SType: vkStructureTypeRenderingInfo, RenderArea: vkRect2D{Extent: vkExtent2D{uint32(w), uint32(h)}}, LayerCount: 1, ColorAttachmentCount: nAtts, PColorAttachments: cAtts}
	if depth != nil && depth.img != 0 {
		cmdImageBarrier2With(&r.sc.imgBar, &r.sc.dep, r.dev, cmd, depth.img, vkImageAspectDepthBit, depth.layout, vkImageLayoutDepthStencilAttachmentOptimal,
			vkPipelineStage2EarlyFragmentTestsBit|vkPipelineStage2LateFragmentTestsBit, vkAccess2DepthStencilAttWriteBit, vkPipelineStage2EarlyFragmentTestsBit|vkPipelineStage2LateFragmentTestsBit, vkAccess2DepthStencilAttReadBit|vkAccess2DepthStencilAttWriteBit)
		depth.layout = vkImageLayoutDepthStencilAttachmentOptimal
		r.sc.dAtt = vkRenderingAttachmentInfo{vkStructureTypeRenderingAttachmentInfo, 0, depth.view, vkImageLayoutDepthStencilAttachmentOptimal, 0, u64(0, depthLoadOp), uint64(depthStoreOp) | (uint64(math.Float32bits(1)) << 32)}
		r.sc.ri.PDepthAttachment = &r.sc.dAtt
	}
	vkCall2(r.dev.dp.cmdBeginRendering, cmd, uintptr(unsafe.Pointer(&r.sc.ri)))
	r.sc.vp = vkViewport{Width: float32(w), Height: float32(h), MaxDepth: 1.0}
	vkCall4(r.dev.dp.cmdSetViewport, cmd, 0, 1, uintptr(unsafe.Pointer(&r.sc.vp)))
	r.setScissor(cmd, 0, 0, uint32(w), uint32(h))
}

func (r *Renderer) openDynamicRender(t, depth *vkTex, loadOp, depthLoadOp, depthStoreOp uint32, cc [4]float32, w, h int) {
	r.transitionTex(t, vkImageLayoutColorAttachmentOptimal, vkPipelineStage2ColorAttOutputBit, vkAccess2ColorAttachmentReadBit|vkAccess2ColorAttachmentWriteBit)
	r.sc.cAtt = vkRenderingAttachmentInfo{vkStructureTypeRenderingAttachmentInfo, 0, t.view, vkImageLayoutColorAttachmentOptimal, 0, u64(0, loadOp), vkAttachmentStoreOpStore}
	*(*[4]float32)(unsafe.Add(unsafe.Pointer(&r.sc.cAtt), 52)) = cc
	r.beginDynamicRender(&r.sc.cAtt, 1, depth, depthLoadOp, depthStoreOp, w, h)
}

func (r *Renderer) ensureTBDRTexs(extraAtts int, needPrivate bool) bool {
	if extraAtts <= 0 || extraAtts > len(r.tbdrTex) {
		return false
	}
	usage := uint32(vkImageUsageColorAttachmentBit | vkImageUsageInputAttachmentBit | vkImageUsageTransientAttachmentBit)
	reqMem := uint32(vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyLazilyAllocatedBit)
	if needPrivate {
		usage = vkImageUsageColorAttachmentBit | vkImageUsageInputAttachmentBit | vkImageUsageSampledBit | vkImageUsageTransferSrcBit
		reqMem = vkMemoryPropertyDeviceLocalBit
	}
	if r.tbdrPrivate != needPrivate {
		for i := range r.tbdrTex {
			r.retireTex(r.tbdrTex[i])
			r.tbdrTex[i] = vkTex{}
		}
		r.tbdrPrivate = needPrivate
	}
	for i := range extraAtts {
		t := &r.tbdrTex[i]
		if t.img != 0 && t.w == r.width && t.h == r.height && t.fmt == r.colorFmt {
			continue
		}
		r.retireTex(*t)
		var ok bool
		if *t, ok = r.dev.createTexture2DMem(uint32(r.width), uint32(r.height), r.colorFmt, usage, reqMem, 0, false); !ok {
			return false
		}
	}
	return true
}

func (r *Renderer) slotAt(idx int32, fb uint32) uint32 {
	if idx >= 0 && int(idx) < len(r.targetSlots) && r.targetSlots[idx] != 0 {
		return uint32(r.targetSlots[idx])
	}
	return fb
}

func (r *Renderer) setTBDRWriteSlot(cmd vkCommandBuffer, activeSlot int) {
	if r.curTBDRTier < 0 || r.curTBDRWriteSlot == activeSlot {
		return
	}
	for i := range r.curTBDRNumAtts {
		r.sc.attLocs[i] = vkAttachmentUnused
	}
	r.sc.attLocs[activeSlot] = 0
	r.sc.attLocInfo = vkRenderingAttachmentLocationInfo{SType: vkStructureTypeRenderingAttachmentLocationInfo, ColorAttachmentCount: uint32(r.curTBDRNumAtts), PColorAttachmentLocations: &r.sc.attLocs[0]}
	vkCall2(r.dev.dp.cmdSetRenderingAttachmentLocations, cmd, uintptr(unsafe.Pointer(&r.sc.attLocInfo)))
	r.curTBDRWriteSlot = activeSlot
}

func (r *Renderer) emitTBDRSelfBarrier(cmd vkCommandBuffer, srcStage, srcAccess, dstStage, dstAccess vkFlags64) {
	r.sc.memBar = vkMemoryBarrier2{vkStructureTypeMemoryBarrier2, 0, srcStage, srcAccess, dstStage, dstAccess}
	r.sc.dep = vkDependencyInfo{vkStructureTypeDependencyInfo, 0, u64(vkDependencyByRegionBit, 1), uint64(uintptr(unsafe.Pointer(&r.sc.memBar)))}
	vkCall2(r.dev.dp.cmdPipelineBarrier2, cmd, uintptr(unsafe.Pointer(&r.sc.dep)))
}

func (r *Renderer) closeMainTarget() {
	if r.mainOpen {
		vkCall1(r.dev.dp.cmdEndRendering, r.activeSlot.cmd)
		r.mainOpen = false
	}
}

func (r *Renderer) ensureMainTarget(mainTex *vkTex, sc *scene.GPUScene, partialDirty bool, stats *gpu.FrameStats) {
	if r.mainOpen {
		return
	}
	var depthPtr *vkTex
	depthStoreOp := uint32(vkAttachmentStoreOpDontCare)
	if r.mainUseDepth {
		if r.depthTex.img == 0 || r.depthTex.w != r.width || r.depthTex.h != r.height {
			r.retireTex(r.depthTex)
			r.depthTex = vkTex{}
			r.depthTex, _ = r.dev.createTexture2D(uint32(r.width), uint32(r.height), vkFormatD32Sfloat, vkImageUsageDepthStencilAttachmentBit, vkComponentMapping{})
		}
		depthPtr = &r.depthTex
		if r.mainPreserveDepth {
			depthStoreOp = vkAttachmentStoreOpStore
		}
	}
	loadOp, depthLoadOp, firstOpen := uint32(vkAttachmentLoadOpLoad), uint32(vkAttachmentLoadOpLoad), !r.mainOpened
	if r.mainOpened = true; firstOpen {
		depthLoadOp = vkAttachmentLoadOpClear
		if !partialDirty {
			loadOp = vkAttachmentLoadOpClear
		}
	}
	if r.curTBDRTier < 0 {
		r.openDynamicRender(mainTex, depthPtr, loadOp, depthLoadOp, depthStoreOp, sc.ClearColor, r.width, r.height)
	} else {
		localStage := vkFlags64(vkPipelineStage2ColorAttOutputBit | vkPipelineStage2FragmentShaderBit)
		localAcc := vkFlags64(vkAccess2ColorAttachmentReadBit | vkAccess2ColorAttachmentWriteBit | vkAccess2InputAttachmentReadBit)
		r.barrierTexLayout(mainTex, vkImageLayoutRenderingLocalRead, localStage, localAcc)
		r.sc.cAtts[0] = vkRenderingAttachmentInfo{vkStructureTypeRenderingAttachmentInfo, 0, mainTex.view, vkImageLayoutRenderingLocalRead, 0, u64(0, loadOp), vkAttachmentStoreOpStore}
		*(*[4]float32)(unsafe.Add(unsafe.Pointer(&r.sc.cAtts[0]), 52)) = sc.ClearColor
		memLoad, memStore := uint32(vkAttachmentLoadOpDontCare), uint32(vkAttachmentStoreOpDontCare)
		if r.tbdrNeedPrivate {
			memStore = vkAttachmentStoreOpStore
			if !firstOpen {
				memLoad = vkAttachmentLoadOpLoad
			}
		}
		for k := 1; k < r.curTBDRNumAtts; k++ {
			t := &r.tbdrTex[k-1]
			r.barrierTexLayout(t, vkImageLayoutRenderingLocalRead, localStage, localAcc)
			r.sc.cAtts[k] = vkRenderingAttachmentInfo{vkStructureTypeRenderingAttachmentInfo, 0, t.view, vkImageLayoutRenderingLocalRead, 0, u64(0, memLoad), uint64(memStore)}
		}
		r.beginDynamicRender(&r.sc.cAtts[0], uint32(r.curTBDRNumAtts), depthPtr, depthLoadOp, depthStoreOp, r.width, r.height)
		r.curTBDRWriteSlot = -1
	}
	r.mainOpen = true
	if firstOpen && partialDirty && len(r.dirtyPxRects) > 0 {
		if r.curTBDRTier >= 0 {
			r.setTBDRWriteSlot(r.activeSlot.cmd, 0)
		}
		r.clearRects = r.clearRects[:0]
		for _, rc := range r.dirtyPxRects {
			r.clearRects = append(r.clearRects, vkClearRect{vkRect2D{vkOffset2D{int32(rc.Min.X), int32(rc.Min.Y)}, vkExtent2D{uint32(rc.Dx()), uint32(rc.Dy())}}, 0, 1})
		}
		if len(r.clearRects) > 0 {
			r.sc.clrAtt = vkClearAttachment{AspectMask: vkImageAspectColorBit}
			*(*[4]float32)(unsafe.Pointer(&r.sc.clrAtt.ClearValue[0])) = sc.ClearColor
			vkCall5(r.dev.dp.cmdClearAttachments, r.activeSlot.cmd, 1, uintptr(unsafe.Pointer(&r.sc.clrAtt)), uintptr(len(r.clearRects)), uintptr(unsafe.Pointer(&r.clearRects[0])))
			stats.Draws++
		}
	}
}

func (r *Renderer) writeTBDRLayerDS(mainTex *vkTex, srcView, maskView vkImageView) (vkDescriptorSet, error) {
	ds, err := r.allocDSChunkEx(r.activeDS, &r.activeDS.tbdrLayer, r.dev.dslLayerTBDR, 16, 2, 0, 1, 5)
	if err != nil {
		return 0, err
	}
	for i := range 5 {
		v := mainTex.view
		if i > 0 && i < r.curTBDRNumAtts && r.tbdrTex[i-1].view != 0 {
			v = r.tbdrTex[i-1].view
		}
		r.scImgInfos[i] = vkDescriptorImageInfo{ImageView: v, ImageLayout: vkImageLayoutRenderingLocalRead}
		r.scWrites[i] = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, ds, u64(uint32(i), 0), u64(1, vkDescriptorTypeInputAttachment), uint64(uintptr(unsafe.Pointer(&r.scImgInfos[i])))}
	}
	r.scImgInfos[5] = vkDescriptorImageInfo{ImageView: srcView, ImageLayout: vkImageLayoutShaderReadOnlyOptimal}
	r.scWrites[5] = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, ds, u64(5, 0), u64(1, vkDescriptorTypeSampledImage), uint64(uintptr(unsafe.Pointer(&r.scImgInfos[5])))}
	r.scImgInfos[6] = vkDescriptorImageInfo{ImageView: maskView, ImageLayout: vkImageLayoutShaderReadOnlyOptimal}
	r.scWrites[6] = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, ds, u64(6, 0), u64(1, vkDescriptorTypeSampledImage), uint64(uintptr(unsafe.Pointer(&r.scImgInfos[6])))}
	vkCall5(r.dev.dp.updateDescriptorSets, r.dev.dev, 7, uintptr(unsafe.Pointer(&r.scWrites[0])), 0, 0)
	return ds, nil
}

func (r *Renderer) writeTBDRInputDS(mainTex *vkTex) (vkDescriptorSet, error) {
	ds, err := r.allocDSChunkEx(r.activeDS, &r.activeDS.tbdrInput, r.dev.dslTBDRInputs, 16, 0, 0, 0, 5)
	if err != nil {
		return 0, err
	}
	for i := range 5 {
		v := mainTex.view
		if i > 0 && i < r.curTBDRNumAtts && r.tbdrTex[i-1].view != 0 {
			v = r.tbdrTex[i-1].view
		}
		r.scImgInfos[i] = vkDescriptorImageInfo{ImageView: v, ImageLayout: vkImageLayoutRenderingLocalRead}
		r.scWrites[i] = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, ds, u64(uint32(i), 0), u64(1, vkDescriptorTypeInputAttachment), uint64(uintptr(unsafe.Pointer(&r.scImgInfos[i])))}
	}
	vkCall5(r.dev.dp.updateDescriptorSets, r.dev.dev, 5, uintptr(unsafe.Pointer(&r.scWrites[0])), 0, 0)
	return ds, nil
}

func layerOpAttrs(p *gpu.RDGPass, sc *scene.GPUScene) (alpha float32, cf [4]float32, isMask bool) {
	alpha = 1
	if p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) {
		op := sc.LayerOps[p.LayerOpIdx]
		return min(max(op.Opacity, 0), 1), op.ColorFilter, op.Kind == scene.LayerOpMaskBegin
	}
	return alpha, cf, false
}

func validTexRect(t *vkTex, fbW, fbH int) geom.RectF {
	vw, vh := t.validW, t.validH
	if vw <= 0 || vh <= 0 {
		vw, vh = fbW, fbH
	}
	return geom.RectF{W: float64(vw), H: float64(vh)}
}

func (r *Renderer) cacheTexForTarget(plan *gpu.RDGPlan, tgtIdx int32, seq uint64) *vkTex {
	if tgtIdx < 0 || int(tgtIdx) >= len(plan.Targets) {
		return nil
	}
	key := plan.Targets[tgtIdx].CacheKey
	if key == 0 {
		return nil
	}
	if crt := r.cacheRTs[key]; crt != nil && crt.tex.img != 0 && crt.lastUsed == seq {
		return &crt.tex
	}
	return nil
}

func (r *Renderer) allocCacheTex(td gpu.RDGTargetDesc, scale float32, seq uint64) (*vkTex, bool) {
	if r.cacheRTs == nil {
		r.cacheRTs = make(map[uint64]*cachedVkRT, 8)
	}
	crt := r.cacheRTs[td.CacheKey]
	if crt == nil {
		crt = &cachedVkRT{}
		r.cacheRTs[td.CacheKey] = crt
	}
	wasCurFrame := crt.tex.img != 0 && crt.tex.frameSeq == seq
	pw, ph := int(max(td.Width, 1)), int(max(td.Height, 1))
	t, realloc := r.ensureTransientTex(&crt.tex, pw, ph, r.colorFmt, vkImageUsageColorAttachmentBit|vkImageUsageSampledBit|vkImageUsageTransferSrcBit|vkImageUsageTransferDstBit, seq)
	if t != nil && t.img != 0 {
		t.validW, t.validH, t.frameSeq = pw, ph, seq
		crt.gen, crt.scale, crt.lastUsed = td.CacheGen, scale, seq
	}
	return t, realloc || !wasCurFrame
}

func (r *Renderer) resolveLayerSrcAndMask(p *gpu.RDGPass, plan *gpu.RDGPlan, seq uint64) (srcTex *vkTex, atlasRect geom.RectF, maskTex *vkTex, maskRect geom.RectF, zeroTex vkTex) {
	zeroTex = r.store.zeroTex
	srcTex, atlasRect = &r.store.zeroTex, geom.RectF{W: 1, H: 1}
	maskRect = geom.RectF{W: 1, H: 1}
	var srcTD gpu.RDGTargetDesc
	hasSrcTD := p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets)
	if hasSrcTD {
		srcTD = plan.Targets[p.TargetIdx]
	}
	if bt := r.blurTexForTarget(p.TargetIdx, seq); bt != nil {
		srcTex, atlasRect = bt, validTexRect(bt, bt.w, bt.h)
	} else if ct := r.cacheTexForTarget(plan, p.TargetIdx, seq); ct != nil {
		srcTex, atlasRect = ct, validTexRect(ct, ct.w, ct.h)
	} else if hasSrcTD && srcTD.Storage == gpu.RDGStoragePerGroup {
		if rt := r.perGroupTexForTarget(p.TargetIdx, seq); rt != nil {
			srcTex, atlasRect = rt, validTexRect(rt, int(srcTD.Width), int(srcTD.Height))
		}
	} else if hasSrcTD && srcTD.Storage == gpu.RDGStorageScratchAtlas && srcTD.HasDraws && r.scratchCleared && r.scratchTex.img != 0 {
		srcTex, atlasRect = &r.scratchTex, p.AtlasSlotRect
	}
	if p.Mask != scene.MaskNone && p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		mtd := plan.Targets[p.SecondaryTargetIdx]
		if mtd.Storage == gpu.RDGStoragePerGroup {
			if mt := r.perGroupTexForTarget(p.SecondaryTargetIdx, seq); mt != nil {
				maskTex, maskRect = mt, validTexRect(mt, int(mtd.Width), int(mtd.Height))
			}
		} else if mtd.Storage == gpu.RDGStorageCache {
			if mct := r.cacheTexForTarget(plan, p.SecondaryTargetIdx, seq); mct != nil {
				maskTex, maskRect = mct, validTexRect(mct, int(mtd.Width), int(mtd.Height))
			}
		} else if mtd.Storage == gpu.RDGStorageScratchAtlas && mtd.HasDraws && r.scratchCleared && r.scratchTex.img != 0 {
			maskTex, maskRect = &r.scratchTex, p.MaskSlotRect
		}
	}
	return srcTex, atlasRect, maskTex, maskRect, zeroTex
}

func (r *Renderer) drawTBDRQuad(mainTex *vkTex, srcView, maskView vkImageView, pso vkPipeline, dstSlot, ox, oy, cw, ch int, srcStage, srcAcc, dstStage, dstAcc vkFlags64, gop groupOpUniformsGPU, stats *gpu.FrameStats) {
	cmd := r.activeSlot.cmd
	r.emitTBDRSelfBarrier(cmd, srcStage, srcAcc, dstStage, dstAcc)
	tbdrDS, err := r.writeTBDRLayerDS(mainTex, srcView, maskView)
	if err != nil {
		return
	}
	r.setTBDRWriteSlot(cmd, dstSlot)
	r.setScissor(cmd, int32(ox), int32(oy), uint32(cw), uint32(ch))
	r.sc.sets[0] = tbdrDS
	r.sc.gop = gop
	r.bindAndPush(cmd, vkPipelineBindPointGraphics, r.dev.plLayerTBDR, pso, 1, vkShaderStageVertexBit|vkShaderStageFragmentBit, unsafe.Pointer(&r.sc.gop), unsafe.Sizeof(r.sc.gop))
	vkCall5NoPtr(r.dev.dp.cmdDraw, cmd, 4, 1, 0, 0)
	r.setScissor(cmd, 0, 0, uint32(r.width), uint32(r.height))
	stats.Draws++
}

func (r *Renderer) drawTBDRPop(mainTex *vkTex, srcView, maskView vkImageView, psos *corePSOs, dstSlot uint32, ox, oy, cw, ch int, gop groupOpUniformsGPU, stats *gpu.FrameStats) {
	r.drawTBDRQuad(mainTex, srcView, maskView, psos.tbdr[r.curTBDRTier].pop[dstSlot], int(dstSlot), ox, oy, cw, ch,
		vkPipelineStage2ColorAttOutputBit, vkAccess2ColorAttachmentWriteBit,
		vkPipelineStage2FragmentShaderBit|vkPipelineStage2ColorAttOutputBit, vkAccess2InputAttachmentReadBit|vkAccess2ColorAttachmentReadBit|vkAccess2ColorAttachmentWriteBit,
		gop, stats)
}

func (r *Renderer) boxOverlapsDirtyPx(ox, oy, cw, ch int) bool {
	if cw <= 0 || ch <= 0 {
		return false
	}
	for _, pr := range r.dirtyPxRects {
		if max(ox, pr.Min.X) < min(ox+cw, pr.Max.X) && max(oy, pr.Min.Y) < min(oy+ch, pr.Max.Y) {
			return true
		}
	}
	return false
}

func (r *Renderer) drawTBDRPopClipped(mainTex *vkTex, srcView, maskView vkImageView, psos *corePSOs, dstSlot uint32, ox, oy, cw, ch int, partialDirty bool, gop groupOpUniformsGPU, stats *gpu.FrameStats) {
	if !(partialDirty && dstSlot == 0 && len(r.dirtyPxRects) > 0) {
		r.drawTBDRPop(mainTex, srcView, maskView, psos, dstSlot, ox, oy, cw, ch, gop, stats)
		return
	}
	if !r.boxOverlapsDirtyPx(ox, oy, cw, ch) {
		return
	}
	// Emit TBDR self-barrier, descriptor write, and pipeline bind ONCE outside the dirty-rect loop (VK-MG-01 / VK-12).
	cmd := r.activeSlot.cmd
	r.emitTBDRSelfBarrier(cmd,
		vkPipelineStage2ColorAttOutputBit, vkAccess2ColorAttachmentWriteBit,
		vkPipelineStage2FragmentShaderBit|vkPipelineStage2ColorAttOutputBit, vkAccess2InputAttachmentReadBit|vkAccess2ColorAttachmentReadBit|vkAccess2ColorAttachmentWriteBit)
	tbdrDS, err := r.writeTBDRLayerDS(mainTex, srcView, maskView)
	if err != nil {
		return
	}
	r.setTBDRWriteSlot(cmd, int(dstSlot))
	r.sc.sets[0] = tbdrDS
	r.sc.gop = gop
	r.bindAndPush(cmd, vkPipelineBindPointGraphics, r.dev.plLayerTBDR, psos.tbdr[r.curTBDRTier].pop[dstSlot], 1, vkShaderStageVertexBit|vkShaderStageFragmentBit, unsafe.Pointer(&r.sc.gop), unsafe.Sizeof(r.sc.gop))
	for _, pr := range r.dirtyPxRects {
		ix0, iy0 := max(ox, pr.Min.X), max(oy, pr.Min.Y)
		ix1, iy1 := min(ox+cw, pr.Max.X), min(oy+ch, pr.Max.Y)
		if ix1 <= ix0 || iy1 <= iy0 {
			continue
		}
		r.setScissor(cmd, int32(ix0), int32(iy0), uint32(ix1-ix0), uint32(iy1-iy0))
		vkCall5NoPtr(r.dev.dp.cmdDraw, cmd, 4, 1, 0, 0)
		stats.Draws++
	}
	r.setScissor(cmd, 0, 0, uint32(r.width), uint32(r.height))
}

func (r *Renderer) tbdrDstSlot(p *gpu.RDGPass, plan *gpu.RDGPlan) uint32 {
	if p.DstTargetIdx >= 0 && int(p.DstTargetIdx) < len(plan.Targets) && plan.Targets[p.DstTargetIdx].Memoryless {
		return r.slotAt(p.DstTargetIdx, uint32(min(r.curLayerDepth, r.curTBDRNumAtts-1)))
	}
	return 0
}

func (r *Renderer) encodeTBDRLayerOp(mainTex *vkTex, p *gpu.RDGPass, sc *scene.GPUScene, plan *gpu.RDGPlan, psos *corePSOs, scale float32, partialDirty bool, stats *gpu.FrameStats) {
	if r.curTBDRTier < 0 {
		return
	}
	alpha, cf, isMask := layerOpAttrs(p, sc)
	_, zt := r.store.whiteTex, r.store.zeroTex
	if p.Kind == gpu.RDGPassLayerPush {
		r.ensureMainTarget(mainTex, sc, partialDirty, stats)
		r.curLayerDepth++
		ds := min(r.curLayerDepth, r.curTBDRNumAtts-1)
		if p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.targetSlots) {
			r.targetSlots[p.TargetIdx] = uint8(ds)
		}
		ox, oy := max(int(math.Floor(p.CopyROI.X*float64(scale))), 0), max(int(math.Floor(p.CopyROI.Y*float64(scale))), 0)
		cw := min(max(int(math.Ceil(p.CopyROI.W*float64(scale))), 1), mainTex.w-ox)
		ch := min(max(int(math.Ceil(p.CopyROI.H*float64(scale))), 1), mainTex.h-oy)
		if cw <= 0 || ch <= 0 {
			return
		}
		r.drawTBDRQuad(mainTex, zt.view, zt.view, psos.tbdr[r.curTBDRTier].push[ds], ds, ox, oy, cw, ch,
			vkPipelineStage2FragmentShaderBit|vkPipelineStage2ColorAttOutputBit, vkAccess2InputAttachmentReadBit|vkAccess2ColorAttachmentWriteBit,
			vkPipelineStage2ColorAttOutputBit, vkAccess2ColorAttachmentReadBit|vkAccess2ColorAttachmentWriteBit,
			groupOpUniformsGPU{Rect: [4]float32{float32(ox), float32(oy), float32(cw), float32(ch)}, VPW: float32(mainTex.w), VPH: float32(mainTex.h)}, stats)
		return
	}
	if p.Kind == gpu.RDGPassLayerPop && r.curLayerDepth > 0 {
		r.curLayerDepth--
	}
	if isMask {
		return
	}
	ox, oy := max(int(math.Floor(p.CopyROI.X*float64(scale))), 0), max(int(math.Floor(p.CopyROI.Y*float64(scale))), 0)
	cw := min(max(int(math.Ceil(p.CopyROI.W*float64(scale))), 1), mainTex.w-ox)
	ch := min(max(int(math.Ceil(p.CopyROI.H*float64(scale))), 1), mainTex.h-oy)
	if cw <= 0 || ch <= 0 {
		return
	}
	dstSlot := r.tbdrDstSlot(p, plan)
	if partialDirty && dstSlot == 0 && len(r.dirtyPxRects) > 0 && !r.boxOverlapsDirtyPx(ox, oy, cw, ch) {
		return
	}
	r.ensureMainTarget(mainTex, sc, partialDirty, stats)
	srcSlot := r.slotAt(p.TargetIdx, uint32(min(r.curLayerDepth+1, r.curTBDRNumAtts-1)))
	var maskSlot uint32
	if p.Mask != scene.MaskNone {
		maskSlot = r.slotAt(p.SecondaryTargetIdx, 0)
	}
	r.drawTBDRPopClipped(mainTex, zt.view, zt.view, psos, dstSlot, ox, oy, cw, ch, partialDirty, groupOpUniformsGPU{
		Rect: [4]float32{float32(ox), float32(oy), float32(cw), float32(ch)}, ColorFilter: cf,
		VPW: float32(mainTex.w), VPH: float32(mainTex.h), Alpha: alpha,
		BlendMode: uint32(p.Blend), MaskMode: uint32(p.Mask),
		DstOffX: dstSlot, DstOffY: srcSlot, PadU: maskSlot,
	}, stats)
}

func (r *Renderer) encodeTBDRScratchPop(mainTex *vkTex, p *gpu.RDGPass, sc *scene.GPUScene, plan *gpu.RDGPlan, psos *corePSOs, scale float32, seq uint64, partialDirty bool, stats *gpu.FrameStats) {
	alpha, cf, isMask := layerOpAttrs(p, sc)
	if isMask {
		return
	}
	if p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx] {
		return
	}
	dstOffPxX, dstOffPxY := p.CopyROI.X*float64(scale), p.CopyROI.Y*float64(scale)
	roiPxW, roiPxH := max(int(math.Ceil(p.CopyROI.W*float64(scale)-1e-4)), 1), max(int(math.Ceil(p.CopyROI.H*float64(scale)-1e-4)), 1)
	ox, oy := max(int(math.Floor(dstOffPxX+1e-4)), 0), max(int(math.Floor(dstOffPxY+1e-4)), 0)
	ex, ey := min(int(math.Ceil(dstOffPxX+float64(roiPxW)-1e-4)), mainTex.w), min(int(math.Ceil(dstOffPxY+float64(roiPxH)-1e-4)), mainTex.h)
	cw, ch := ex-ox, ey-oy
	if cw <= 0 || ch <= 0 {
		return
	}
	dstSlot := r.tbdrDstSlot(p, plan)
	if partialDirty && dstSlot == 0 && len(r.dirtyPxRects) > 0 && !r.boxOverlapsDirtyPx(ox, oy, cw, ch) {
		return
	}
	srcTex, atlasRect, maskTex, maskRect, zt := r.resolveLayerSrcAndMask(p, plan, seq)
	if srcTex == nil || srcTex.img == 0 {
		return
	}
	if srcTex.layout != vkImageLayoutShaderReadOnlyOptimal || (maskTex != nil && maskTex.layout != vkImageLayoutShaderReadOnlyOptimal) {
		r.closeMainTarget()
		r.transitionTex(srcTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		if maskTex != nil {
			r.transitionTex(maskTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		}
	}
	maskView := zt.view
	if maskTex != nil {
		maskView = maskTex.view
	}
	r.ensureMainTarget(mainTex, sc, partialDirty, stats)
	r.drawTBDRPopClipped(mainTex, srcTex.view, maskView, psos, dstSlot, ox, oy, cw, ch, partialDirty, groupOpUniformsGPU{
		[4]float32{float32(dstOffPxX), float32(dstOffPxY), float32(roiPxW), float32(roiPxH)},
		[4]float32{float32(atlasRect.X), float32(atlasRect.Y), float32(atlasRect.W), float32(atlasRect.H)},
		[4]float32{float32(maskRect.X), float32(maskRect.Y), float32(maskRect.W), float32(maskRect.H)},
		cf, float32(mainTex.w), float32(mainTex.h), alpha, uint32(p.Blend), uint32(p.Mask), dstSlot, 0, 1 << 8, 0, 0, float32(p.EffectPad), 0,
	}, stats)
}

func (r *Renderer) renderTargetPass(t *vkTex, clearFirst bool, sc *scene.GPUScene, useCPU bool, p *gpu.RDGPass, slot *frameSlot, pso, backdropPSO vkPipeline, texDS vkDescriptorSet, u frameUniformsGPU, ox, oy, tw, th float32, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	u.OriginX, u.OriginY, u.TargetW, u.TargetH, u.BackdropCount = ox, oy, tw, th, r.backdropCount
	loadOp := uint32(vkAttachmentLoadOpLoad)
	if clearFirst {
		loadOp = vkAttachmentLoadOpClear
	}
	r.openDynamicRender(t, nil, loadOp, 0, vkAttachmentStoreOpDontCare, [4]float32{}, t.w, t.h)
	r.encodeSpanRange(t, nil, nil, sc, useCPU, p, slot, pso, 0, backdropPSO, texDS, u, false, false, 1, 0, seq, stats, res)
	vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
}

func (r *Renderer) renderScratchBatch(plan *gpu.RDGPlan, start int, sc *scene.GPUScene, useCPU bool, slot *frameSlot, psos *corePSOs, texDS vkDescriptorSet, u frameUniformsGPU, scale float32, seq uint64, stats *gpu.FrameStats, res gpu.Resources) int {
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
	sTex, reallocated := r.ensureTransientTex(&r.scratchTex, maxW, maxH, r.colorFmt, vkImageUsageColorAttachmentBit|vkImageUsageSampledBit|vkImageUsageTransferSrcBit|vkImageUsageTransferDstBit, seq)
	if reallocated {
		r.scratchCleared = false
	}
	loadOp := uint32(vkAttachmentLoadOpLoad)
	if !r.scratchCleared {
		loadOp, r.scratchCleared = vkAttachmentLoadOpClear, true
	}
	r.openDynamicRender(sTex, nil, loadOp, 0, vkAttachmentStoreOpDontCare, [4]float32{}, sTex.w, sTex.h)
	u.TargetW, u.TargetH, u.BackdropCount = float32(sTex.w)/scale, float32(sTex.h)/scale, r.backdropCount
	for idx := start; idx < end; idx++ {
		p := &plan.Passes[idx]
		if int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx] {
			continue
		}
		sr := plan.Targets[p.TargetIdx].TempSlotRect
		var sciss *vkRect2D
		if sr.W > 0 && sr.H > 0 {
			x0, y0 := max(int32(math.Floor(sr.X)), 0), max(int32(math.Floor(sr.Y)), 0)
			if x1, y1 := min(int32(math.Ceil(sr.X+sr.W)), int32(sTex.w)), min(int32(math.Ceil(sr.Y+sr.H)), int32(sTex.h)); x1 > x0 && y1 > y0 {
				srPx := vkRect2D{vkOffset2D{x0, y0}, vkExtent2D{uint32(x1 - x0), uint32(y1 - y0)}}
				sciss = &srPx
				r.setScissor(slot.cmd, x0, y0, uint32(x1-x0), uint32(y1-y0))
			}
		}
		u.OriginX, u.OriginY, u.DstOffX, u.DstOffY = float32(p.CopyROI.X), float32(p.CopyROI.Y), float32(sr.X)/scale, float32(sr.Y)/scale
		r.encodeSpanRange(sTex, sciss, nil, sc, useCPU, p, slot, psos.unifiedNoDepth, 0, psos.backdropNoDepth, texDS, u, false, false, 1, 0, seq, stats, res)
	}
	vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
	r.transitionTex(sTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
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

func (r *Renderer) resolveTargetTex(plan *gpu.RDGPlan, tgtIdx int32, mainTex *vkTex, scale float32, seq uint64) (*vkTex, geom.RectF, bool) {
	if tgtIdx >= 0 && int(tgtIdx) < len(plan.Targets) {
		td := plan.Targets[tgtIdx]
		switch td.Storage {
		case gpu.RDGStorageCache:
			if rt, needsClear := r.allocCacheTex(td, scale, seq); rt != nil && rt.img != 0 {
				return rt, td.ROI, needsClear
			}
		case gpu.RDGStoragePerGroup:
			if rt, needsClear := r.allocPerGroupTex(tgtIdx, int(max(td.Width, 1)), int(max(td.Height, 1)), seq); rt != nil && rt.img != 0 {
				return rt, td.ROI, needsClear
			}
		case gpu.RDGStorageScratchAtlas:
			maxW, maxH := r.scratchAtlasDims(plan)
			sTex, realloc := r.ensureTransientTex(&r.scratchTex, maxW, maxH, r.colorFmt, vkImageUsageColorAttachmentBit|vkImageUsageSampledBit|vkImageUsageTransferSrcBit|vkImageUsageTransferDstBit, seq)
			if realloc {
				r.scratchCleared = false
			}
			if sTex != nil && sTex.img != 0 {
				needsClear := !r.scratchCleared
				r.scratchCleared = true
				return sTex, td.ROI, needsClear
			}
		}
	}
	return mainTex, geom.RectF{}, false
}

func (r *Renderer) encodeScratchGroupPop(mainTex *vkTex, p *gpu.RDGPass, sc *scene.GPUScene, plan *gpu.RDGPlan, psos *corePSOs, scale float32, seq uint64, partialDirty bool, activeDirty []geom.RectF, stats *gpu.FrameStats) {
	alpha, cf, isMask := layerOpAttrs(p, sc)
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
	dstTex, parentROI, dstNeedsClear := r.resolveTargetTex(plan, p.DstTargetIdx, mainTex, scale, seq)
	srcTex, atlasRect, maskTex, maskRect, zt := r.resolveLayerSrcAndMask(p, plan, seq)
	if srcTex == nil || srcTex.img == 0 {
		return
	}
	// Guard against binding the same VkImage as both ColorAttachment and SampledImage.
	if srcTex == dstTex || maskTex == dstTex {
		if dstNeedsClear {
			if srcTex == dstTex {
				srcTex, atlasRect = &r.store.zeroTex, geom.RectF{W: 1, H: 1}
			}
			if maskTex == dstTex {
				maskTex, maskRect = nil, geom.RectF{W: 1, H: 1}
			}
		} else {
			r.closeMainTarget()
			if copyTex, _ := r.ensureTransientTex(&r.selfCopyTex, dstTex.w, dstTex.h, r.colorFmt, vkImageUsageTransferDstBit|vkImageUsageSampledBit, seq); copyTex != nil && copyTex.img != 0 {
				r.copyTexRect(dstTex, copyTex, 0, 0, int32(dstTex.w), int32(dstTex.h))
				r.transitionTex(copyTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
				if srcTex == dstTex {
					srcTex = copyTex
				}
				if maskTex == dstTex {
					maskTex = copyTex
				}
			}
		}
	}
	dstOffPxX, dstOffPxY := p.CopyROI.X*float64(scale), p.CopyROI.Y*float64(scale)
	if dstTex != mainTex && p.DstTargetIdx >= 0 {
		dstOffPxX, dstOffPxY = (p.CopyROI.X-parentROI.X)*float64(scale), (p.CopyROI.Y-parentROI.Y)*float64(scale)
		if dstTex == &r.scratchTex && int(p.DstTargetIdx) < len(plan.Targets) {
			sr := plan.Targets[p.DstTargetIdx].TempSlotRect
			dstOffPxX, dstOffPxY = dstOffPxX+sr.X, dstOffPxY+sr.Y
		}
	}
	roiPxW, roiPxH := max(int(math.Ceil(p.CopyROI.W*float64(scale)-1e-4)), 1), max(int(math.Ceil(p.CopyROI.H*float64(scale)-1e-4)), 1)
	ox, oy := max(int(math.Floor(dstOffPxX+1e-4)), 0), max(int(math.Floor(dstOffPxY+1e-4)), 0)
	ex, ey := min(int(math.Ceil(dstOffPxX+float64(roiPxW)-1e-4)), dstTex.w), min(int(math.Ceil(dstOffPxY+float64(roiPxH)-1e-4)), dstTex.h)
	cw, ch := ex-ox, ey-oy
	if cw <= 0 || ch <= 0 {
		return
	}
	maskView := zt.view
	if maskTex != nil {
		maskView = maskTex.view
	}
	useInMainPass := p.Blend == scene.BlendNormal && dstTex == mainTex
	dstCopy, pso, effectiveBlend := &zt, psos.layerNormal, scene.BlendNormal
	if useInMainPass {
		// Keep BlendNormal scratch composite inside the open main render pass with zero render-pass break
		// when srcTex/maskTex are already SHADER_READ_ONLY_OPTIMAL.
		if srcTex.layout != vkImageLayoutShaderReadOnlyOptimal || (maskTex != nil && maskTex.layout != vkImageLayoutShaderReadOnlyOptimal) {
			r.closeMainTarget()
			r.transitionTex(srcTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
			if maskTex != nil {
				r.transitionTex(maskTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
			}
		}
		r.ensureMainTarget(mainTex, sc, partialDirty, stats)
		if r.mainUseDepth {
			pso = psos.layerNormalDepth
		}
	} else {
		if dstTex == mainTex && !r.mainOpened {
			r.ensureMainTarget(mainTex, sc, partialDirty, stats)
		}
		r.closeMainTarget()
		r.transitionTex(srcTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		if maskTex != nil {
			r.transitionTex(maskTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		}
		if p.Blend != scene.BlendNormal && (r.isOffscreen || dstTex != mainTex || r.swap.canTransferSrc) {
			if dstNeedsClear {
				r.openDynamicRender(dstTex, nil, vkAttachmentLoadOpClear, 0, vkAttachmentStoreOpDontCare, [4]float32{}, dstTex.w, dstTex.h)
				vkCall1(r.dev.dp.cmdEndRendering, r.slots[r.curSlot].cmd)
				dstNeedsClear = false
			}
			if dc, _ := r.ensureTransientTex(&r.dstCopyTex, cw, ch, r.colorFmt, vkImageUsageTransferDstBit|vkImageUsageSampledBit, seq); dc != nil && dc.img != 0 {
				dstCopy, pso, effectiveBlend = dc, psos.layerBlend, p.Blend
				r.copyTexRect(dstTex, dstCopy, int32(ox), int32(oy), int32(cw), int32(ch))
				r.transitionTex(dstCopy, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
			}
		}
		loadOp := uint32(vkAttachmentLoadOpLoad)
		if dstNeedsClear {
			loadOp = vkAttachmentLoadOpClear
		}
		r.openDynamicRender(dstTex, nil, loadOp, 0, vkAttachmentStoreOpDontCare, [4]float32{}, dstTex.w, dstTex.h)
	}
	layerDS, err := r.allocDSChunk(r.activeDS, &r.activeDS.layer, r.dev.dslLayer, 32, 3, 0, 1)
	if err != nil {
		if !useInMainPass {
			vkCall1(r.dev.dp.cmdEndRendering, r.activeSlot.cmd)
		}
		return
	}
	r.sc.sets[0] = layerDS
	r.writeImageBindings(r.sc.sets[0], 3, [4]vkImageView{srcTex.view, maskView, dstCopy.view}, 0)
	r.sc.gop = groupOpUniformsGPU{
		[4]float32{float32(dstOffPxX), float32(dstOffPxY), float32(roiPxW), float32(roiPxH)},
		[4]float32{float32(atlasRect.X), float32(atlasRect.Y), float32(atlasRect.W), float32(atlasRect.H)},
		[4]float32{float32(maskRect.X), float32(maskRect.Y), float32(maskRect.W), float32(maskRect.H)},
		cf, float32(dstTex.w), float32(dstTex.h), alpha, uint32(effectiveBlend), uint32(p.Mask), uint32(ox), uint32(oy), 0, 0, 0, float32(p.EffectPad), 0,
	}
	r.bindAndPush(r.activeSlot.cmd, vkPipelineBindPointGraphics, r.dev.plLayer, pso, 1, vkShaderStageVertexBit|vkShaderStageFragmentBit, unsafe.Pointer(&r.sc.gop), unsafe.Sizeof(r.sc.gop))
	if partialDirty && dstTex == mainTex && len(r.dirtyPxRects) > 0 {
		for _, pr := range r.dirtyPxRects {
			ix0, iy0 := max(ox, pr.Min.X), max(oy, pr.Min.Y)
			ix1, iy1 := min(ox+cw, pr.Max.X), min(oy+ch, pr.Max.Y)
			if ix1 <= ix0 || iy1 <= iy0 {
				continue
			}
			r.setScissor(r.activeSlot.cmd, int32(ix0), int32(iy0), uint32(ix1-ix0), uint32(iy1-iy0))
			vkCall5NoPtr(r.dev.dp.cmdDraw, r.activeSlot.cmd, 4, 1, 0, 0)
			stats.Draws++
		}
	} else {
		r.setScissor(r.activeSlot.cmd, int32(ox), int32(oy), uint32(cw), uint32(ch))
		vkCall5NoPtr(r.dev.dp.cmdDraw, r.activeSlot.cmd, 4, 1, 0, 0)
		stats.Draws++
	}
	if useInMainPass {
		r.setScissor(r.activeSlot.cmd, 0, 0, uint32(r.width), uint32(r.height))
	} else {
		vkCall1(r.dev.dp.cmdEndRendering, r.activeSlot.cmd)
		if dstTex != mainTex {
			r.transitionTex(dstTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		}
	}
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

// computeROIBlurPlan mirrors Metal/D3D12 progressive maxDS cap, numPasses variance
// splitting, and anisotropic sigmaScaleXY math for blur.comp.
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

func (r *Renderer) dispatchBlurPass(srcTex, dstTex *vkTex, slot *frameSlot, ox, oy, srcW, srcH, dstW, dstH int32, radPx float32, sigmaScaleXY [2]float32, roi, layerBounds geom.RectF, progDir [2]float32, progStart float32) {
	r.transitionTex(srcTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderSampledReadBit)
	r.transitionTex(dstTex, vkImageLayoutGeneral, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageWriteBit)
	blurDS, err := r.allocDSChunk(r.activeDS, &r.activeDS.blur, r.dev.dslBlur, 16, 1, 1, 1)
	if err != nil {
		return
	}
	r.sc.sets[0] = blurDS
	r.writeImageBindings(r.sc.sets[0], 2, [4]vkImageView{srcTex.view, dstTex.view}, 1<<1)
	r.sc.bp = blurParamsGPU{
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
	blurPSO, err := r.dev.ensureBlurPSO()
	if err != nil {
		return
	}
	r.bindAndPush(slot.cmd, vkPipelineBindPointCompute, r.dev.plBlur, blurPSO, 1, vkShaderStageComputeBit, unsafe.Pointer(&r.sc.bp), unsafe.Sizeof(r.sc.bp))
	vkCall4(r.dev.dp.cmdDispatch, slot.cmd, uintptr((dstW+15)/16), uintptr((dstH+15)/16), 1)
	r.transitionTex(dstTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit|vkPipelineStage2ComputeShaderBit, vkAccess2ShaderSampledReadBit)
}

func (r *Renderer) encodeROIBlur(mainTex *vkTex, sc *scene.GPUScene, plan *gpu.RDGPlan, passIdx int, slot *frameSlot, td gpu.RDGTargetDesc, p *gpu.RDGPass, scale float32, seq uint64, stats *gpu.FrameStats) {
	roi := p.CopyROI
	if roi.W <= 0 || roi.H <= 0 {
		roi = td.TempSlotRect
	}
	layerBounds := p.LayerBounds
	if layerBounds.W <= 0 || layerBounds.H <= 0 {
		layerBounds = roi
	}
	srcTex := mainTex
	ox, oy := int32(math.Floor(roi.X*float64(scale))), int32(math.Floor(roi.Y*float64(scale)))
	srcW, srcH := max(int32(td.Width), 1), max(int32(td.Height), 1)
	isBackdrop := isBackdropBlurPass(sc, plan, passIdx)
	isPopBlur := !isBackdrop
	if p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		secDesc := plan.Targets[p.SecondaryTargetIdx]
		resolved := false
		clampNestedBackdrop := func(tex *vkTex, parOx, parOy, parW, parH int32) {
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
		if secDesc.Storage == gpu.RDGStorageTBDRMemoryless {
			if sl := int(r.slotAt(p.SecondaryTargetIdx, 0)); sl > 0 && sl-1 < len(r.tbdrTex) && r.tbdrTex[sl-1].img != 0 {
				srcTex, resolved = &r.tbdrTex[sl-1], true
			}
		} else if b2 := r.blurTexForTarget(p.SecondaryTargetIdx, seq); b2 != nil {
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
		} else if secDesc.Storage == gpu.RDGStorageScratchAtlas && secDesc.HasDraws && r.scratchCleared && r.scratchTex.img != 0 {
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
	_, dstW, dstH, numPasses, radPx, sigmaScaleXY := computeROIBlurPlan(srcW, srcH, p.BlurRadius, scale, p.ProgDir)
	bTex := r.allocBlurTex(p.TargetIdx, int(dstW), int(dstH), seq)
	if bTex == nil || bTex.img == 0 {
		return
	}
	r.dispatchBlurPass(srcTex, bTex, slot, ox, oy, srcW, srcH, dstW, dstH, radPx, sigmaScaleXY, roi, layerBounds, p.ProgDir, p.ProgStartFrac)
	for pass := 1; pass < numPasses; pass += 2 {
		pingTex, _ := r.ensureTransientTex(&r.blurPingTex, int(dstW), int(dstH), vkFormatR8G8B8A8Unorm, vkImageUsageSampledBit|vkImageUsageStorageBit, seq)
		if pingTex == nil || pingTex.img == 0 {
			break
		}
		r.dispatchBlurPass(bTex, pingTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, roi, layerBounds, p.ProgDir, p.ProgStartFrac)
		r.dispatchBlurPass(pingTex, bTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, roi, layerBounds, p.ProgDir, p.ProgStartFrac)
	}
	if !isPopBlur && r.backdropCount < 7 {
		if r.nextTexIdx < maxBoundTextures {
			r.backdropCount++
			idx := r.nextTexIdx
			r.nextTexIdx++
			r.boundTexs[idx] = bTex.view
			r.backdropTexs[r.backdropCount] = bTex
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

func (r *Renderer) encodeExportPass(mainTex *vkTex, p *gpu.RDGPass, td gpu.RDGTargetDesc, sc *scene.GPUScene, plan *gpu.RDGPlan, slot *frameSlot, psos *corePSOs, texDS vkDescriptorSet, u frameUniformsGPU, useCPU, partialDirty bool, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	if r.exportRTs[td.ExportID] == nil {
		r.exportRTs[td.ExportID] = &exportRT{}
	}
	w, h, ert := max(int(td.Width), 1), max(int(td.Height), 1), r.exportRTs[td.ExportID]
	usage := uint32(vkImageUsageColorAttachmentBit | vkImageUsageSampledBit | vkImageUsageTransferSrcBit | vkImageUsageTransferDstBit)
	// VK-06: allocate ert.tex at exact w x h (not bucketed transient dims) so normalized
	// [0,1] sampling, viewport/SDF coordinates, and readback match td.Width x td.Height 1:1.
	if ert.tex.img == 0 || ert.tex.w != w || ert.tex.h != h || ert.tex.fmt != r.colorFmt || (ert.tex.usage&usage) != usage {
		if r.passExported && ert.tex.img != 0 {
			r.dev.waitIdle()
		}
		r.retireTex(ert.tex)
		var ok bool
		ert.tex, ok = r.dev.createTexture2D(uint32(w), uint32(h), r.colorFmt, usage, vkComponentMapping{})
		if !ok || ert.tex.img == 0 {
			ert.tex = vkTex{}
			return
		}
	}
	ert.tex.lastUsed = seq
	ert.w, ert.h = w, h
	exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
	if exportOnly {
		if p.SpanCount > 0 {
			r.renderTargetPass(&ert.tex, true, sc, useCPU, p, slot, psos.unifiedNoDepth, psos.backdropNoDepth, texDS, u, float32(p.CopyROI.X), float32(p.CopyROI.Y), float32(w)/u.Scale, float32(h)/u.Scale, seq, stats, res)
		} else {
			// Empty ExportOnly: always clear ert.tex to transparent (0,0,0,0) without reading mainTex.
			r.openDynamicRender(&ert.tex, nil, vkAttachmentLoadOpClear, 0, vkAttachmentStoreOpDontCare, [4]float32{}, w, h)
			vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
		}
		r.transitionTex(&ert.tex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		r.pendingExportIDs = append(r.pendingExportIDs, td.ExportID)
		r.exportDirty = true
		return
	}
	srcTex := mainTex
	ox := int32(math.Floor(p.CopyROI.X * float64(u.Scale)))
	oy := int32(math.Floor(p.CopyROI.Y * float64(u.Scale)))
	srcValidW, srcValidH := mainTex.w, mainTex.h
	needMain := true
	if p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		secDesc := plan.Targets[p.SecondaryTargetIdx]
		if secDesc.Storage == gpu.RDGStorageTBDRMemoryless {
			if sl := int(r.slotAt(p.SecondaryTargetIdx, 0)); sl > 0 && sl-1 < len(r.tbdrTex) && r.tbdrTex[sl-1].img != 0 {
				srcTex = &r.tbdrTex[sl-1]
				srcValidW, srcValidH = srcTex.w, srcTex.h
			}
		} else if bt := r.blurTexForTarget(p.SecondaryTargetIdx, seq); bt != nil {
			srcTex = bt
			ox = int32(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(u.Scale)))
			oy = int32(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(u.Scale)))
			srcValidW, srcValidH, needMain = max(bt.validW, 1), max(bt.validH, 1), false
		} else if ct := r.cacheTexForTarget(plan, p.SecondaryTargetIdx, seq); ct != nil {
			srcTex = ct
			ox = int32(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(u.Scale)))
			oy = int32(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(u.Scale)))
			srcValidW, srcValidH, needMain = max(ct.validW, 1), max(ct.validH, 1), false
		} else if pgt := r.perGroupTexForTarget(p.SecondaryTargetIdx, seq); pgt != nil {
			srcTex = pgt
			ox = int32(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(u.Scale)))
			oy = int32(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(u.Scale)))
			srcValidW, srcValidH, needMain = max(pgt.validW, 1), max(pgt.validH, 1), false
		} else if secDesc.Storage == gpu.RDGStorageScratchAtlas && secDesc.HasDraws && r.scratchCleared && r.scratchTex.img != 0 {
			srcTex = &r.scratchTex
			ox = int32(math.Floor(secDesc.TempSlotRect.X)) + int32(math.Floor((p.CopyROI.X-secDesc.ROI.X)*float64(u.Scale)))
			oy = int32(math.Floor(secDesc.TempSlotRect.Y)) + int32(math.Floor((p.CopyROI.Y-secDesc.ROI.Y)*float64(u.Scale)))
			srcValidW, srcValidH, needMain = r.scratchTex.w, r.scratchTex.h, false
		}
	}
	isMainSwap := srcTex == mainTex && !r.isOffscreen
	if isMainSwap && !r.swap.canTransferSrc && !r.swap.canSample {
		return
	}
	if needMain && !r.mainOpened {
		r.ensureMainTarget(mainTex, sc, partialDirty, stats)
	}
	r.closeMainTarget()
	canTransfer := (!isMainSwap && (srcTex.usage&vkImageUsageTransferSrcBit) != 0) || (srcTex == mainTex && (r.isOffscreen || r.swap.canTransferSrc))
	if canTransfer && srcTex.fmt == ert.tex.fmt {
		srcX0, srcY0 := max(ox, 0), max(oy, 0)
		srcX1, srcY1 := min(ox+int32(w), int32(srcValidW)), min(oy+int32(h), int32(srcValidH))
		cw, ch := srcX1-srcX0, srcY1-srcY0
		if srcX0 != ox || srcY0 != oy || cw < int32(w) || ch < int32(h) {
			r.openDynamicRender(&ert.tex, nil, vkAttachmentLoadOpClear, 0, vkAttachmentStoreOpDontCare, [4]float32{}, w, h)
			vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
		}
		if cw > 0 && ch > 0 {
			r.transitionTex(srcTex, vkImageLayoutTransferSrcOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferReadBit)
			r.transitionTex(&ert.tex, vkImageLayoutTransferDstOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit)
			r.sc.ic = vkImageCopy{
				vkImageSubresourceLayers{vkImageAspectColorBit, 0, 0, 1}, vkOffset3D{srcX0, srcY0, 0},
				vkImageSubresourceLayers{vkImageAspectColorBit, 0, 0, 1}, vkOffset3D{srcX0 - ox, srcY0 - oy, 0},
				vkExtent3D{uint32(cw), uint32(ch), 1},
			}
			vkCall7(r.dev.dp.cmdCopyImage, slot.cmd, uintptr(srcTex.img), vkImageLayoutTransferSrcOptimal, uintptr(ert.tex.img), vkImageLayoutTransferDstOptimal, 1, uintptr(unsafe.Pointer(&r.sc.ic)))
		}
	} else {
		layerDS, err := r.allocDSChunk(r.activeDS, &r.activeDS.layer, r.dev.dslLayer, 32, 3, 0, 1)
		if err != nil {
			return
		}
		r.transitionTex(srcTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		zt := r.store.zeroTex
		r.sc.sets[0] = layerDS
		r.writeImageBindings(layerDS, 3, [4]vkImageView{srcTex.view, zt.view, zt.view}, 0)
		r.openDynamicRender(&ert.tex, nil, vkAttachmentLoadOpClear, 0, vkAttachmentStoreOpDontCare, [4]float32{}, w, h)
		r.sc.gop = groupOpUniformsGPU{
			Rect:      [4]float32{0, 0, float32(w), float32(h)},
			AtlasRect: [4]float32{float32(ox), float32(oy), float32(w), float32(h)},
			VPW:       float32(w), VPH: float32(h), Alpha: 1,
			ScratchW: float32(srcValidW), ScratchH: float32(srcValidH),
		}
		r.bindAndPush(slot.cmd, vkPipelineBindPointGraphics, r.dev.plLayer, psos.layerBlend, 1, vkShaderStageVertexBit|vkShaderStageFragmentBit, unsafe.Pointer(&r.sc.gop), unsafe.Sizeof(r.sc.gop))
		vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, 1, 0, 0)
		vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
	}
	r.transitionTex(&ert.tex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
	r.pendingExportIDs = append(r.pendingExportIDs, td.ExportID)
	r.exportDirty = true
}

func (r *Renderer) resolveSceneTextures(sc *scene.GPUScene, res gpu.Resources, seq uint64, slot *frameSlot, stats *gpu.FrameStats) {
	if sc.SnapGen != 0 && sc.SceneFlags&(scene.SceneFlagHasImages|scene.SceneFlagHasCustom) == 0 && len(sc.CustomBindings) == 0 {
		return
	}
	retireVal := r.timelineVal.Load() + 1
	texTimeline := r.ensureTexTimeline(res.Textures)
	var slotMap []uint16
	if slot.texSlotMap.ptr != nil {
		slotMap = unsafe.Slice((*uint16)(slot.texSlotMap.ptr), 65536)
	}
	pushTex := func(v vkImageView) uint32 {
		if v == 0 || r.nextTexIdx >= maxBoundTextures {
			return 0
		}
		idx := uint32(r.nextTexIdx)
		r.boundTexs[idx], r.nextTexIdx = v, r.nextTexIdx+1
		return idx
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
							r.addWaitSem(ext.syncSem, ext.syncVal)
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
		if kind != scene.KindImage || pid == 0 || (!isExt && slotMap[pid]&0xFF != 0) || (isExt && slotMap[pid]>>8 != 0) {
			continue
		}
		if r.nextMetaIdx >= 64 || r.nextTexIdx >= maxBoundTextures {
			dropped++
			continue
		}
		var tex, texUV, texV vkTex
		var tf uint32
		if !isExt {
			tex = r.store.ensureImage(res.Images, pid, seq)
			tf = uint32(bool2Int(tex.fmt == vkFormatR8Unorm)) << 1
		} else if ext, ok := r.store.ensureExternal(res.Textures, pid, seq); ok {
			r.addWaitSem(ext.syncSem, ext.syncVal)
			res.Textures.RetireOnTimeline(texTimeline, pid, retireVal)
			tex, texUV, texV = ext.tex, ext.texUV, ext.texV
			cs := [3]uint32{0, 1 << 3, 1 << 4}[min(int(ext.cs), 2)] | uint32(bool2Int(ext.rng == gpu.YCbCrRangeFull))<<5
			if ext.fmt == gpu.TexFormatI420 && texUV.view != 0 && texV.view != 0 {
				tf = (1 << 6) | cs
			} else if ext.fmt == gpu.TexFormatNV12 && texUV.view != 0 {
				tf = (1 << 2) | cs
			}
		}
		if tex.view == 0 {
			continue
		}
		needSlots := 1 + bool2Int(texUV.view != 0) + bool2Int(texV.view != 0)
		if r.nextTexIdx+needSlots > maxBoundTextures {
			dropped++
			continue
		}
		mIdx := r.nextMetaIdx
		r.nextMetaIdx++
		r.texMetasHost[mIdx] = texMetaGPU{TexIdx: pushTex(tex.view), UVTexIdx: pushTex(texUV.view), Flags: tf, VTexIdx: pushTex(texV.view)}
		if slotMap[pid] == 0 {
			slot.texSlotClear = append(slot.texSlotClear, pid)
		}
		slotMap[pid] = [2]uint16{(slotMap[pid] & 0xFF00) | uint16(mIdx), (slotMap[pid] & 0x00FF) | (uint16(mIdx) << 8)}[bool2Int(isExt)]
	}
	if dropped > 0 {
		stats.DroppedTextures += dropped
		gpu.WarnBoundTexturesDropped(log, &r.boundTexWarn, dropped, maxBoundTextures)
	}
	if slot.texMetas.ptr != nil {
		copy(unsafe.Slice((*texMetaGPU)(slot.texMetas.ptr), 64), r.texMetasHost[:])
	}
}

func (r *Renderer) uploadSecondaryPools(d *Device, cmd vkCommandBuffer, slot *frameSlot, sc *scene.GPUScene, plan gpu.SceneUploadPlan) (uploaded uint64, ok bool) {
	ok = true
	add := func(n uint64, stepOK bool) {
		uploaded += n
		if !stepOK {
			ok = false
		}
	}
	if plan.BrushesFull {
		add(uploadHostSlice(d, cmd, slot, &slot.brushes, sc.Brushes))
		add(uploadHostSlice(d, cmd, slot, &slot.gradStops, sc.GradStops))
	}
	if plan.CurvesFull {
		add(uploadHostSlice(d, cmd, slot, &slot.curveShapes, sc.CurveShapes))
		add(uploadHostSlice(d, cmd, slot, &slot.curveSegs, sc.CurveSegs))
		add(uploadHostSlice(d, cmd, slot, &slot.curveBands, sc.CurveBands))
		add(uploadHostSlice(d, cmd, slot, &slot.curveIndices, sc.CurveIndices))
	} else {
		if plan.CurveShapesTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveShapesTail}
			add(uploadHostSliceRanges(d, cmd, slot, &slot.curveShapes, sc.CurveShapes, rg[:]))
		}
		if plan.CurveSegsTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveSegsTail}
			add(uploadHostSliceRanges(d, cmd, slot, &slot.curveSegs, sc.CurveSegs, rg[:]))
		}
		if plan.CurveBandsTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveBandsTail}
			add(uploadHostSliceRanges(d, cmd, slot, &slot.curveBands, sc.CurveBands, rg[:]))
		}
		if plan.CurveIndicesTail.Count > 0 {
			rg := [1]scene.PoolRange{plan.CurveIndicesTail}
			add(uploadHostSliceRanges(d, cmd, slot, &slot.curveIndices, sc.CurveIndices, rg[:]))
		}
	}
	if plan.MetricsFull {
		add(uploadHostSlice(d, cmd, slot, &slot.glyphMetrics, sc.GlyphMetrics))
	} else if plan.MetricsTail.Count > 0 {
		tail := [1]scene.PoolRange{plan.MetricsTail}
		add(uploadHostSliceRanges(d, cmd, slot, &slot.glyphMetrics, sc.GlyphMetrics, tail[:]))
	}
	return uploaded, ok
}

func (r *Renderer) uploadScenePools(sc *scene.GPUScene, dirtyRects []geom.RectF, slot *frameSlot, seq uint64, stats *gpu.FrameStats) bool {
	r.dirtyHost = gpu.PackDirtyRectsF32(r.dirtyHost, dirtyRects)
	bufFits := func(b *vkBufferMem, n int, elemBytes uint64) bool {
		return n == 0 || (b.buf != 0 && b.capBytes >= uint64(n)*elemBytes)
	}
	curvesOK := bufFits(&slot.curveShapes, len(sc.CurveShapes), uint64(unsafe.Sizeof(scene.CurveShapeGPU{}))) &&
		bufFits(&slot.curveSegs, len(sc.CurveSegs), uint64(unsafe.Sizeof(scene.CurveSegGPU{}))) &&
		bufFits(&slot.curveBands, len(sc.CurveBands), uint64(unsafe.Sizeof(scene.CurveBandGPU{}))) &&
		bufFits(&slot.curveIndices, len(sc.CurveIndices), 4)
	fits := gpu.SceneSlotFits{
		BaseOK: bufFits(&slot.items, len(sc.Items), uint64(unsafe.Sizeof(scene.Item{}))) &&
			bufFits(&slot.bounds, len(sc.Bounds), uint64(unsafe.Sizeof(scene.CullBounds{}))) &&
			bufFits(&slot.glyphInsts, len(sc.Glyphs), uint64(unsafe.Sizeof(scene.GlyphInst{}))),
		BrushesOK: bufFits(&slot.brushes, len(sc.Brushes), uint64(unsafe.Sizeof(scene.BrushGPU{}))) &&
			bufFits(&slot.gradStops, len(sc.GradStops), uint64(unsafe.Sizeof(scene.GradientStopGPU{}))),
		CurvesOK:      curvesOK,
		CurvesTailOK:  curvesOK,
		MetricsOK:     bufFits(&slot.glyphMetrics, len(sc.GlyphMetrics), uint64(unsafe.Sizeof(scene.GlyphMetric{}))),
		MetricsPrevOK: bufFits(&slot.glyphMetrics, slot.upload.UploadedGlyphMetrics(), uint64(unsafe.Sizeof(scene.GlyphMetric{}))),
		ForceFull:     slot.sceneDirty,
	}
	plan := r.sceneUpload.Plan(r.curSlot, maxInFlight, &slot.upload, sc, seq, fits)
	d, cmd := r.dev, slot.cmd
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
		add(uploadHostSliceRanges(d, cmd, slot, &slot.items, sc.Items, plan.ItemRanges))
		add(uploadHostSliceRanges(d, cmd, slot, &slot.bounds, sc.Bounds, plan.BoundRanges))
		add(uploadHostSliceRanges(d, cmd, slot, &slot.glyphInsts, sc.Glyphs, plan.GlyphRanges))
		add(patchHostSlice(d, cmd, slot, &slot.items, sc.Items, plan.PatchSlots))
		add(patchHostSlice(d, cmd, slot, &slot.bounds, sc.Bounds, plan.PatchSlots))
		add(r.uploadSecondaryPools(d, cmd, slot, sc, plan))
	case gpu.SceneUploadPatchOnly:
		add(patchHostSlice(d, cmd, slot, &slot.items, sc.Items, plan.PatchSlots))
		add(patchHostSlice(d, cmd, slot, &slot.bounds, sc.Bounds, plan.PatchSlots))
	default:
		add(uploadHostSlice(d, cmd, slot, &slot.items, sc.Items))
		add(uploadHostSlice(d, cmd, slot, &slot.bounds, sc.Bounds))
		add(uploadHostSlice(d, cmd, slot, &slot.glyphInsts, sc.Glyphs))
		add(r.uploadSecondaryPools(d, cmd, slot, sc, plan))
	}
	// Transforms / Clips / Params: epoch dirty-range contract (gfx/scene/gpuscene.go).
	// PatchRec is never uploaded: patched Items/Bounds slots were copied above.
	add(uploadPool(r, d, cmd, slot, &slot.xforms, sc, gpu.PoolSyncTransforms, sc.Transforms))
	add(uploadPool(r, d, cmd, slot, &slot.clips, sc, gpu.PoolSyncClips, sc.Clips))
	add(uploadPool(r, d, cmd, slot, &slot.params, sc, gpu.PoolSyncParams, sc.Params))
	add(uploadHostSlice(d, cmd, slot, &slot.dirtyRects, r.dirtyHost))
	if !allOK {
		return false
	}
	r.sceneUpload.Commit(&slot.upload, sc, seq, plan.Mode)
	stats.UploadedBytes += uploaded
	return true
}

// uploadPool uploads one epoch-tracked pool into slot buffer b: only the union of
// the dirty ranges this slot missed, or the whole pool when PoolSync requires it.
func uploadPool[T any](r *Renderer, d *Device, cmd vkCommandBuffer, slot *frameSlot, b *vkBufferMem, sc *scene.GPUScene, k gpu.PoolSyncKind, s []T) (uint64, bool) {
	var z T
	bufReset := b.buf == 0 || b.capBytes < uint64(len(s))*uint64(unsafe.Sizeof(z))
	if full, rgs := r.sceneUpload.Pools.Plan(&slot.upload.Pools, sc, k, bufReset); !full {
		return uploadHostSliceRanges(d, cmd, slot, b, s, rgs)
	}
	return uploadHostSlice(d, cmd, slot, b, s)
}

func (r *Renderer) prepareSpansAndCull(sc *scene.GPUScene, dirtyRects []geom.RectF, dirtyEmpty, useCPU bool, slot *frameSlot, nItems, nSpans uint32, vpW, vpH float32, stats *gpu.FrameStats, mats *gpu.MaterialRegistry) bool {
	d, cmd := r.dev, slot.cmd
	if useCPU {
		r.cpuCull.BuildWithDomains(sc, dirtyRects, dirtyEmpty, geom.RectF{W: float64(vpW), H: float64(vpH)}, r.spanCullSpecs, &r.drawList)
		if _, ok := uploadHostSlice(d, cmd, slot, &slot.visAllIds, r.drawList.DrawIndices); !ok {
			return false
		}
		if _, ok := uploadHostSlice(d, cmd, slot, &slot.visOpqIds, r.drawList.OpaqueIndices); !ok {
			return false
		}
		stats.Instances = uint32(len(r.drawList.DrawIndices))
		return true
	}
	r.cullPlan.Build(sc, r.spanCullSpecs, mats)
	if _, ok := uploadHostSlice(d, cmd, slot, &slot.spans, r.cullPlan.Spans); !ok {
		return false
	}
	if _, ok := uploadHostSlice(d, cmd, slot, &slot.chunks, r.cullPlan.Chunks); !ok {
		return false
	}
	nChunks := max(uint64(len(r.cullPlan.Chunks)), 1)
	gpuSpans := max(uint64(len(r.cullPlan.Spans)), 1)
	visAllCap := max(uint64(len(sc.Items)+len(sc.Glyphs)), r.cullPlan.ItemSum+uint64(len(sc.Glyphs)))
	visOpqCap := max(uint64(nItems), r.cullPlan.ItemSum)
	g1, ok1 := slot.cullCounts.ensureDeviceLocal(d, nChunks*8, vkBufferUsageStorageBufferBit|vkBufferUsageTransferDstBit)
	g2, ok2 := slot.cullOffsets.ensureDeviceLocal(d, nChunks*8, vkBufferUsageStorageBufferBit|vkBufferUsageTransferDstBit)
	g3, ok3 := slot.visAllIds.ensureDevicePool(d, max(visAllCap*4, 64), vkBufferUsageStorageBufferBit)
	g4, ok4 := slot.visOpqIds.ensureDevicePool(d, max(visOpqCap*4, 64), vkBufferUsageStorageBufferBit)
	g5, ok5 := slot.indArgs.ensureDeviceLocal(d, max(gpuSpans*2*16, 64), vkBufferUsageStorageBufferBit|vkBufferUsageIndirectBufferBit|vkBufferUsageTransferDstBit)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return false
	}
	if g1 || g2 || g3 || g4 || g5 {
		slot.sceneDirty = true
	}
	stats.Instances = nItems
	return true
}

func (r *Renderer) bindAndPush(cmd vkCommandBuffer, bp uint32, pl vkPipelineLayout, pso vkPipeline, nSets, pcStages uint32, pc unsafe.Pointer, pcSize uintptr) {
	vkCall3NoPtr(r.dev.dp.cmdBindPipeline, cmd, uintptr(bp), uintptr(pso))
	vkCall8(r.dev.dp.cmdBindDescriptorSets, cmd, uintptr(bp), uintptr(pl), 0, uintptr(nSets), uintptr(unsafe.Pointer(&r.sc.sets[0])), 0, 0)
	vkCall6(r.dev.dp.cmdPushConstants, cmd, uintptr(pl), uintptr(pcStages), 0, pcSize, uintptr(pc))
}

func (r *Renderer) dispatchCull(slot *frameSlot, texDS vkDescriptorSet, pso vkPipeline, gx uint32, u frameUniformsGPU, dstStage, dstAcc vkFlags64) {
	r.sc.sets[0], r.sc.sets[1], r.sc.uni = slot.sceneDS, texDS, u
	r.bindAndPush(slot.cmd, vkPipelineBindPointCompute, r.dev.plScene, pso, 2, vkShaderStageVertexBit|vkShaderStageFragmentBit|vkShaderStageComputeBit, unsafe.Pointer(&r.sc.uni), unsafe.Sizeof(r.sc.uni))
	vkCall4(r.dev.dp.cmdDispatch, slot.cmd, uintptr(max(gx, 1)), 1, 1)
	cmdMemBarrier2With(&r.sc.memBar, &r.sc.dep, r.dev, slot.cmd, vkPipelineStage2ComputeShaderBit, vkAccess2ShaderStorageWriteBit, dstStage, dstAcc)
}

func (r *Renderer) encodeSpanRange(targetTex *vkTex, targetScissor *vkRect2D, mainTex *vkTex, sc *scene.GPUScene, useCPU bool, p *gpu.RDGPass, slot *frameSlot, uniPSO, ezPSO, backdropPSO vkPipeline, texDS vkDescriptorSet, uni frameUniformsGPU, useDepth, partialDirty bool, numAtts, activeSlot int, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	if len(sc.Items) == 0 {
		return
	}
	bindMain := func(pso vkPipeline) {
		r.sc.sets[0], r.sc.sets[1], r.sc.uni = slot.sceneDS, texDS, uni
		r.bindAndPush(slot.cmd, vkPipelineBindPointGraphics, r.dev.plScene, pso, 2, vkShaderStageVertexBit|vkShaderStageFragmentBit|vkShaderStageComputeBit, unsafe.Pointer(&r.sc.uni), unsafe.Sizeof(r.sc.uni))
	}
	startSpan, endSpan := int(p.SpanStart), int(p.SpanStart+p.SpanCount)
	if endSpan == startSpan && len(sc.Spans) == 0 && len(sc.Items) > 0 {
		endSpan = 1
	}
	splitCustom := r.hasCustomItems && res.Materials != nil
	splitBackdrop := r.backdropCount > 0 && backdropPSO != 0
	drawOne := func(activeScissor *vkRect2D) {
		for pass := range 2 {
			isEZ := pass == 0
			if isEZ && (ezPSO == 0 || !useDepth) {
				continue
			}
			bound := !isEZ
			if !isEZ {
				bindMain(uniPSO)
			}
			for s := startSpan; s < endSpan; s++ {
				spIdx := s
				if isEZ {
					if spIdx = endSpan - 1 - (s - startSpan); spIdx < len(sc.Spans) && !sc.Spans[spIdx].DepthBiasPassA {
						continue
					}
				}
				if !useCPU && spIdx < len(sc.Spans) && sc.Spans[spIdx].ItemCount == 0 {
					continue
				}
				cnt, base := uint32(0), uint32(0)
				if useCPU {
					if len(sc.Spans) == 0 {
						cnt = uint32(len(r.drawList.DrawIndices))
						if isEZ {
							cnt = uint32(len(r.drawList.OpaqueIndices))
						}
					} else if spIdx < len(r.drawList.Spans) {
						ds := r.drawList.Spans[spIdx]
						cnt, base = ds.DrawCount, ds.DrawStart
						if isEZ {
							cnt, base = ds.OpaqueCount, ds.OpaqueStart
						}
					}
					if cnt == 0 {
						continue
					}
				}
				if !useCPU {
					gsStart, gsEnd := r.cullPlan.SpanRange(spIdx)
					if isEZ {
						for gs := gsEnd - 1; gs >= gsStart; gs-- {
							if r.cullPlan.Info[gs].Kind != gpu.CullSpanUnified {
								continue
							}
							if !bound {
								bindMain(ezPSO)
								bound = true
							}
							vkCall5NoPtr(r.dev.dp.cmdDrawIndirect, slot.cmd, uintptr(slot.indArgs.buf), uintptr(uint64(gs*2+1)*16), 1, 16)
							stats.Draws++
						}
						continue
					}
					for gs := gsStart; gs < gsEnd; gs++ {
						info := r.cullPlan.Info[gs]
						if info.Kind == gpu.CullSpanCustom {
							if !splitCustom {
								continue
							}
							r.drawCustomSpan(targetTex, activeScissor, mainTex, sc, false, 0, 0, uint64(gs*2)*16, r.cullPlan.Spans[gs].FirstItem, info.MatID, info.BindID, info.Backdrop, slot, uni, useDepth, numAtts, activeSlot, seq, stats, res)
							bindMain(uniPSO)
							continue
						}
						vkCall5NoPtr(r.dev.dp.cmdDrawIndirect, slot.cmd, uintptr(slot.indArgs.buf), uintptr(uint64(gs*2)*16), 1, 16)
						stats.Draws++
					}
					continue
				}
				if !bound {
					bindMain(ezPSO)
					bound = true
				}
				if isEZ || (!splitCustom && !splitBackdrop) {
					vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, uintptr(cnt), 0, uintptr(base))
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
							vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, uintptr(idx-batchStart), 0, uintptr(batchStart))
							stats.Draws++
						}
						runEnd := gpu.CustomRunEnd(sc, res.Materials, r.drawList.DrawIndices, idx, end)
						matID, bindID := scene.ResolveCustomItem(sc, itemIdx)
						backdrop := gpu.CustomReadsBackdrop(sc, res.Materials, matID, bindID)
						r.drawCustomSpan(targetTex, activeScissor, mainTex, sc, true, uint32(idx), uint32(runEnd-idx), 0, itemIdx, matID, bindID, backdrop, slot, uni, useDepth, numAtts, activeSlot, seq, stats, res)
						bindMain(uniPSO)
						idx = runEnd - 1
						batchStart = runEnd
					} else if kind == scene.KindBackdrop && splitBackdrop {
						if idx > batchStart {
							vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, uintptr(idx-batchStart), 0, uintptr(batchStart))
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
						if targetTex == mainTex && mainTex != nil && r.curTBDRTier >= 0 {
							if tbdrInDS, err := r.writeTBDRInputDS(mainTex); err == nil {
								r.sc.sets[0], r.sc.sets[1], r.sc.sets[2] = slot.sceneDS, texDS, tbdrInDS
								r.sc.uni = uni
								r.sc.uni.Reserved0 = uint32(activeSlot)
								r.bindAndPush(slot.cmd, vkPipelineBindPointGraphics, r.dev.plSceneTBDR, backdropPSO, 3, vkShaderStageVertexBit|vkShaderStageFragmentBit|vkShaderStageComputeBit, unsafe.Pointer(&r.sc.uni), unsafe.Sizeof(r.sc.uni))
								for bi := idx; bi < runEnd; bi++ {
									r.emitTBDRSelfBarrier(slot.cmd,
										vkPipelineStage2ColorAttOutputBit|vkPipelineStage2FragmentShaderBit, vkAccess2ColorAttachmentWriteBit|vkAccess2InputAttachmentReadBit,
										vkPipelineStage2FragmentShaderBit|vkPipelineStage2ColorAttOutputBit, vkAccess2InputAttachmentReadBit|vkAccess2ColorAttachmentReadBit|vkAccess2ColorAttachmentWriteBit)
									vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, 1, 0, uintptr(bi))
									stats.Draws++
								}
								r.emitTBDRSelfBarrier(slot.cmd,
									vkPipelineStage2FragmentShaderBit|vkPipelineStage2ColorAttOutputBit, vkAccess2InputAttachmentReadBit|vkAccess2ColorAttachmentWriteBit,
									vkPipelineStage2ColorAttOutputBit, vkAccess2ColorAttachmentReadBit|vkAccess2ColorAttachmentWriteBit)
								bindMain(uniPSO)
							}
						} else {
							vkCall3NoPtr(r.dev.dp.cmdBindPipeline, slot.cmd, vkPipelineBindPointGraphics, uintptr(backdropPSO))
							vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, uintptr(runEnd-idx), 0, uintptr(idx))
							stats.Draws++
							vkCall3NoPtr(r.dev.dp.cmdBindPipeline, slot.cmd, vkPipelineBindPointGraphics, uintptr(uniPSO))
						}
						idx = runEnd - 1
						batchStart = runEnd
					}
				}
				if end > batchStart {
					vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, uintptr(end-batchStart), 0, uintptr(batchStart))
					stats.Draws++
				}
			}
		}
	}
	if partialDirty && mainTex != nil && targetTex == mainTex && len(r.dirtyPxRects) > 0 {
		for _, rc := range r.dirtyPxRects {
			dr := vkRect2D{vkOffset2D{int32(rc.Min.X), int32(rc.Min.Y)}, vkExtent2D{uint32(rc.Dx()), uint32(rc.Dy())}}
			r.setScissor(slot.cmd, dr.Offset.X, dr.Offset.Y, dr.Extent.Width, dr.Extent.Height)
			drawOne(&dr)
		}
		r.setScissor(slot.cmd, 0, 0, uint32(r.width), uint32(r.height))
		return
	}
	drawOne(targetScissor)
}

func (r *Renderer) allocCustomBackTex(w, h int, vkFmt, usage uint32, seq uint64) *vkTex {
	w, h = max(w, 1), max(h, 1)
	idx := r.frameCustomBackIdx
	r.frameCustomBackIdx++
	for len(r.customBackPool) <= idx {
		r.customBackPool = append(r.customBackPool, &vkTex{})
	}
	t := r.customBackPool[idx]
	if t.img == 0 || t.w != w || t.h != h || t.fmt != vkFmt || (t.usage&usage) != usage {
		r.retireTex(*t)
		*t, _ = r.dev.createTexture2D(uint32(w), uint32(h), vkFmt, usage, vkComponentMapping{})
	}
	t.validW, t.validH, t.frameSeq, t.lastUsed = w, h, seq, seq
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

func (r *Renderer) findBackdropForItem(sr geom.RectF) (tex *vkTex, meta texMetaGPU, exact bool) {
	if r.backdropCount == 0 || sr.W <= 0 || sr.H <= 0 {
		return nil, texMetaGPU{}, false
	}
	for bi := int(min(r.backdropCount, 7)); bi >= 1; bi-- {
		tm := r.texMetasHost[bi]
		rr := tm.ROIRect
		if float64(rr[0]) <= sr.X+0.5 && float64(rr[1]) <= sr.Y+0.5 &&
			float64(rr[0]+rr[2]) >= sr.X+sr.W-0.5 && float64(rr[1]+rr[3]) >= sr.Y+sr.H-0.5 {
			bt := r.backdropTexs[bi]
			if bt == nil || bt.view == 0 {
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

func (r *Renderer) captureCustomBackdrop(targetTex *vkTex, activeScissor *vkRect2D, mainTex *vkTex, sc *scene.GPUScene, it scene.Item, blurDIP float32, slot *frameSlot, uni frameUniformsGPU, useDepth bool, activeSlot int, seq uint64) vkImageView {
	if targetTex == nil || targetTex.img == 0 {
		return 0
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

	closePass := func() {
		if targetTex == mainTex && r.mainOpen {
			r.closeMainTarget()
		} else {
			vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
		}
	}
	reopenPass := func() {
		if targetTex == mainTex && r.curTBDRTier >= 0 {
			var dummy gpu.FrameStats
			r.ensureMainTarget(mainTex, sc, false, &dummy)
			r.setTBDRWriteSlot(slot.cmd, activeSlot)
		} else {
			var depthPtr *vkTex
			depthStoreOp := uint32(vkAttachmentStoreOpDontCare)
			if useDepth && targetTex == mainTex && r.depthTex.img != 0 {
				depthPtr = &r.depthTex
				if r.mainPreserveDepth {
					depthStoreOp = vkAttachmentStoreOpStore
				}
			}
			r.openDynamicRender(targetTex, depthPtr, vkAttachmentLoadOpLoad, vkAttachmentLoadOpLoad, depthStoreOp, sc.ClearColor, targetTex.w, targetTex.h)
			if targetTex == mainTex {
				r.mainOpen = true
			}
		}
		if activeScissor != nil {
			r.setScissor(slot.cmd, activeScissor.Offset.X, activeScissor.Offset.Y, activeScissor.Extent.Width, activeScissor.Extent.Height)
		}
	}

	if blurDIP <= 0 {
		if bt, tm, exact := r.findBackdropForItem(sr); bt != nil && bt.view != 0 {
			if exact {
				return bt.view
			}
			closePass()
			cbTex := r.allocCustomBackTex(bw, bh, r.colorFmt, vkImageUsageColorAttachmentBit|vkImageUsageSampledBit, seq)
			if cbTex == nil || cbTex.img == 0 {
				reopenPass()
				return 0
			}
			if psos, err := r.dev.ensurePSOSet(r.colorFmt); err == nil {
				if layerDS, err := r.allocDSChunk(r.activeDS, &r.activeDS.layer, r.dev.dslLayer, 32, 3, 0, 1); err == nil {
					r.transitionTex(bt, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
					zt := r.store.zeroTex
					r.sc.sets[0] = layerDS
					r.writeImageBindings(layerDS, 3, [4]vkImageView{bt.view, zt.view, zt.view}, 0)
					r.openDynamicRender(cbTex, nil, vkAttachmentLoadOpDontCare, 0, vkAttachmentStoreOpDontCare, [4]float32{}, bw, bh)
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
					r.sc.gop = groupOpUniformsGPU{
						Rect:      [4]float32{0, 0, float32(bw), float32(bh)},
						AtlasRect: [4]float32{u0 * vw, v0 * vh, uW * vw, vH * vh},
						VPW:       float32(bw), VPH: float32(bh), Alpha: 1,
						ScratchW: vw, ScratchH: vh,
					}
					r.bindAndPush(slot.cmd, vkPipelineBindPointGraphics, r.dev.plLayer, psos.layerBlend, 1, vkShaderStageVertexBit|vkShaderStageFragmentBit, unsafe.Pointer(&r.sc.gop), unsafe.Sizeof(r.sc.gop))
					vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, 1, 0, 0)
					vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
				}
			}
			r.transitionTex(cbTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
			reopenPass()
			return cbTex.view
		}
	}

	srcTarget := targetTex
	if targetTex == mainTex && r.curTBDRTier >= 0 && activeSlot > 0 && activeSlot-1 < len(r.tbdrTex) && r.tbdrTex[activeSlot-1].img != 0 {
		srcTarget = &r.tbdrTex[activeSlot-1]
	}
	isMainSwap := srcTarget == mainTex && !r.isOffscreen
	canTransfer := !isMainSwap || r.swap.canTransferSrc
	canSample := !isMainSwap || r.swap.canSample
	if !canTransfer && !canSample {
		return 0
	}
	srcValidW, srcValidH := srcTarget.validW, srcTarget.validH
	if srcValidW <= 0 || srcValidH <= 0 {
		srcValidW, srcValidH = srcTarget.w, srcTarget.h
	}
	closePass()

	stageNonSampleable := func() (*vkTex, int, int, int, int) {
		x0, y0 := max(bx, 0), max(by, 0)
		x1, y1 := min(bx+bw, srcValidW), min(by+bh, srcValidH)
		cw, ch := max(x1-x0, 1), max(y1-y0, 1)
		if x0+cw > srcValidW {
			x0 = max(srcValidW-cw, 0)
		}
		if y0+ch > srcValidH {
			y0 = max(srcValidH-ch, 0)
		}
		stTex, _ := r.ensureTransientTex(&r.selfCopyTex, cw, ch, r.colorFmt, vkImageUsageTransferDstBit|vkImageUsageSampledBit, seq)
		if stTex == nil || stTex.img == 0 {
			return nil, 0, 0, 0, 0
		}
		r.copyTexRect(srcTarget, stTex, int32(x0), int32(y0), int32(cw), int32(ch))
		return stTex, bx - x0, by - y0, cw, ch
	}
	clampBlitToRT := func(src, dst *vkTex, lx, ly, validW, validH int) bool {
		psos, err := r.dev.ensurePSOSet(r.colorFmt)
		if err != nil {
			return false
		}
		layerDS, err := r.allocDSChunk(r.activeDS, &r.activeDS.layer, r.dev.dslLayer, 32, 3, 0, 1)
		if err != nil {
			return false
		}
		r.transitionTex(src, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		zt := r.store.zeroTex
		r.sc.sets[0] = layerDS
		r.writeImageBindings(layerDS, 3, [4]vkImageView{src.view, zt.view, zt.view}, 0)
		r.openDynamicRender(dst, nil, vkAttachmentLoadOpDontCare, 0, vkAttachmentStoreOpDontCare, [4]float32{}, bw, bh)
		r.sc.gop = groupOpUniformsGPU{
			Rect:      [4]float32{0, 0, float32(bw), float32(bh)},
			AtlasRect: [4]float32{float32(lx), float32(ly), float32(bw), float32(bh)},
			VPW:       float32(bw), VPH: float32(bh), Alpha: 1,
			ScratchW: float32(validW), ScratchH: float32(validH),
		}
		r.bindAndPush(slot.cmd, vkPipelineBindPointGraphics, r.dev.plLayer, psos.layerBlend, 1, vkShaderStageVertexBit|vkShaderStageFragmentBit, unsafe.Pointer(&r.sc.gop), unsafe.Sizeof(r.sc.gop))
		vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, 1, 0, 0)
		vkCall1(r.dev.dp.cmdEndRendering, slot.cmd)
		return true
	}

	if blurDIP > 0 {
		_, dstW, dstH, numPasses, radPx, sigmaScaleXY := computeROIBlurPlan(int32(bw), int32(bh), blurDIP, scale, [2]float32{})
		cbTex := r.allocCustomBackTex(int(dstW), int(dstH), vkFormatR8G8B8A8Unorm, vkImageUsageSampledBit|vkImageUsageStorageBit, seq)
		if cbTex == nil || cbTex.img == 0 {
			reopenPass()
			return 0
		}
		blurSrc, blurOx, blurOy := srcTarget, int32(bx), int32(by)
		effValidW, effValidH := srcValidW, srcValidH
		if !canSample {
			// Swapchain supports TRANSFER_SRC but not SAMPLED: stage intersection into selfCopyTex first.
			stTex, lx, ly, cw, ch := stageNonSampleable()
			if stTex == nil {
				reopenPass()
				return 0
			}
			blurSrc, blurOx, blurOy, effValidW, effValidH = stTex, int32(lx), int32(ly), cw, ch
		}
		if blurOx < 0 || blurOy < 0 || int(blurOx)+bw > effValidW || int(blurOy)+bh > effValidH {
			// Overhanging or bucketed-RT boundary: edge-clamp-blit the exact bw x bh ROI into dstCopyTex
			// so blur.comp never reads uninitialized bucket padding beyond effValidW x effValidH while
			// preserving exact [0,1] frag.uv alignment (MT-07).
			stageRT, _ := r.ensureTransientTex(&r.dstCopyTex, bw, bh, r.colorFmt, vkImageUsageColorAttachmentBit|vkImageUsageTransferDstBit|vkImageUsageSampledBit, seq)
			if stageRT == nil || stageRT.img == 0 || !clampBlitToRT(blurSrc, stageRT, int(blurOx), int(blurOy), effValidW, effValidH) {
				reopenPass()
				return 0
			}
			blurSrc, blurOx, blurOy = stageRT, 0, 0
		}
		r.dispatchBlurPass(blurSrc, cbTex, slot, blurOx, blurOy, int32(bw), int32(bh), dstW, dstH, radPx, sigmaScaleXY, geom.RectF{}, geom.RectF{}, [2]float32{}, 0)
		for pass := 1; pass < numPasses; pass += 2 {
			pingTex, _ := r.ensureTransientTex(&r.blurPingTex, int(dstW), int(dstH), vkFormatR8G8B8A8Unorm, vkImageUsageSampledBit|vkImageUsageStorageBit, seq)
			if pingTex == nil || pingTex.img == 0 {
				break
			}
			r.dispatchBlurPass(cbTex, pingTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, geom.RectF{}, geom.RectF{}, [2]float32{}, 0)
			r.dispatchBlurPass(pingTex, cbTex, slot, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, geom.RectF{}, geom.RectF{}, [2]float32{}, 0)
		}
		reopenPass()
		return cbTex.view
	}

	usage := uint32(vkImageUsageTransferDstBit | vkImageUsageSampledBit | vkImageUsageColorAttachmentBit)
	cbTex := r.allocCustomBackTex(bw, bh, r.colorFmt, usage, seq)
	if cbTex == nil || cbTex.img == 0 {
		reopenPass()
		return 0
	}
	if canTransfer && bx >= 0 && by >= 0 && bx+bw <= srcValidW && by+bh <= srcValidH {
		r.copyTexRect(srcTarget, cbTex, int32(bx), int32(by), int32(bw), int32(bh))
	} else if canSample {
		_ = clampBlitToRT(srcTarget, cbTex, bx, by, srcValidW, srcValidH)
	} else if canTransfer {
		if stTex, lx, ly, cw, ch := stageNonSampleable(); stTex != nil {
			_ = clampBlitToRT(stTex, cbTex, lx, ly, cw, ch)
		}
	}
	r.transitionTex(cbTex, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
	reopenPass()
	return cbTex.view
}

func (r *Renderer) drawCustomSpan(targetTex *vkTex, activeScissor *vkRect2D, mainTex *vkTex, sc *scene.GPUScene, useCPU bool, drawListIdx, instanceCount uint32, indOff uint64, itemIdx uint32, matID, bindID uint16, readsBackdrop bool, slot *frameSlot, uni frameUniformsGPU, useDepth bool, numAtts, activeSlot int, seq uint64, stats *gpu.FrameStats, res gpu.Resources) {
	if int(itemIdx) >= len(sc.Items) || matID == 0 {
		return
	}
	entry, ok := res.Materials.Get(matID)
	if !ok {
		return
	}
	pso, err := r.dev.customPipeline(entry, r.colorFmt, useDepth, numAtts, activeSlot)
	if err != nil || pso == 0 {
		return
	}
	var cb scene.CustomTexBinding
	if int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) {
		cb = sc.CustomBindings[bindID]
	}
	readsBackdrop = readsBackdrop || entry.Desc.ReadsBackdrop || cb.Flags&scene.CustomBindBackdrop != 0
	var backdropView vkImageView
	if readsBackdrop {
		backdropView = r.captureCustomBackdrop(targetTex, activeScissor, mainTex, sc, sc.Items[itemIdx], cb.BackdropBlur, slot, uni, useDepth, activeSlot, seq)
	}
	zeroTex := r.store.zeroTex
	var texViews [4]vkImageView
	for t := range 4 {
		texViews[t] = zeroTex.view
		if t == 0 && readsBackdrop && backdropView != 0 {
			texViews[0] = backdropView
		} else if cb.Tex[t] != 0 {
			if ext, ok := r.store.lookupExternal(cb.Tex[t]); ok && ext.tex.view != 0 {
				texViews[t] = ext.tex.view
			}
		}
	}
	cds, err := r.allocDSChunk(r.activeDS, &r.activeDS.custom, r.dev.dslCustomTex, 16, 4, 0, 2)
	if err != nil {
		return
	}
	r.writeImageBindings(cds, 4, texViews, 0)
	r.sc.sets[0], r.sc.sets[1], r.sc.uni = slot.sceneDS, cds, uni
	r.bindAndPush(slot.cmd, vkPipelineBindPointGraphics, r.dev.plCustom, pso, 2, vkShaderStageVertexBit|vkShaderStageFragmentBit|vkShaderStageComputeBit, unsafe.Pointer(&r.sc.uni), unsafe.Sizeof(r.sc.uni))
	if useCPU {
		vkCall5NoPtr(r.dev.dp.cmdDraw, slot.cmd, 4, uintptr(instanceCount), 0, uintptr(drawListIdx))
	} else {
		vkCall5NoPtr(r.dev.dp.cmdDrawIndirect, slot.cmd, uintptr(slot.indArgs.buf), uintptr(indOff), 1, 16)
	}
	stats.CustomDraws++
}

func poolTexForTarget(slots []int32, pool []*vkTex, tgtIdx int32, seq uint64) *vkTex {
	if tgtIdx < 0 || int(tgtIdx) >= len(slots) {
		return nil
	}
	if slot := slots[tgtIdx]; slot >= 0 && int(slot) < len(pool) {
		if t := pool[slot]; t != nil && t.img != 0 && t.frameSeq == seq {
			return t
		}
	}
	return nil
}

func (r *Renderer) blurTexForTarget(tgtIdx int32, seq uint64) *vkTex {
	return poolTexForTarget(r.blurTargetSlot, r.blurPool, tgtIdx, seq)
}

func (r *Renderer) perGroupTexForTarget(tgtIdx int32, seq uint64) *vkTex {
	return poolTexForTarget(r.perGroupSlot, r.perGroupPool, tgtIdx, seq)
}

func (r *Renderer) allocPoolTex(slots []int32, pool *[]*vkTex, next *int, tgtIdx int32, minW, minH int, vkFmt, usage uint32, seq uint64) (*vkTex, bool) {
	if tgtIdx < 0 || int(tgtIdx) >= len(slots) {
		return nil, false
	}
	slot := int(slots[tgtIdx])
	if slot < 0 {
		slot, *next = *next, *next+1
		for len(*pool) <= slot {
			*pool = append(*pool, &vkTex{})
		}
		slots[tgtIdx] = int32(slot)
	}
	wasCurFrame := (*pool)[slot].img != 0 && (*pool)[slot].frameSeq == seq
	t, realloc := r.ensureTransientTex((*pool)[slot], minW, minH, vkFmt, usage, seq)
	if t != nil && t.img != 0 {
		t.validW, t.validH, t.frameSeq = minW, minH, seq
	}
	return t, !wasCurFrame || realloc
}

func (r *Renderer) allocBlurTex(tgtIdx int32, minW, minH int, seq uint64) *vkTex {
	t, _ := r.allocPoolTex(r.blurTargetSlot, &r.blurPool, &r.frameBlurIdx, tgtIdx, minW, minH, vkFormatR8G8B8A8Unorm, vkImageUsageSampledBit|vkImageUsageStorageBit, seq)
	return t
}

func (r *Renderer) allocPerGroupTex(tgtIdx int32, minW, minH int, seq uint64) (*vkTex, bool) {
	return r.allocPoolTex(r.perGroupSlot, &r.perGroupPool, &r.framePerGroupIdx, tgtIdx, minW, minH, r.colorFmt, vkImageUsageColorAttachmentBit|vkImageUsageSampledBit|vkImageUsageTransferSrcBit|vkImageUsageTransferDstBit, seq)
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

func (r *Renderer) ensureTransientTex(t *vkTex, minW, minH int, vkFmt, usage uint32, seq uint64) (*vkTex, bool) {
	if t.img != 0 && t.w >= minW && t.h >= minH && t.fmt == vkFmt && (t.usage&usage) == usage {
		t.lastUsed = seq
		return t, false
	}
	bw, bh := bucketTransientDim(minW), bucketTransientDim(minH)
	if t.img != 0 && t.fmt == vkFmt {
		bw, bh = max(bw, t.w), max(bh, t.h)
	}
	r.retireTex(*t)
	*t, _ = r.dev.createTexture2D(uint32(bw), uint32(bh), vkFmt, usage, vkComponentMapping{})
	t.lastUsed = seq
	return t, true
}

const vkTransientIdleTrimFrames = 120

func (r *Renderer) trimIdleTransients(seq uint64) {
	if seq <= vkTransientIdleTrimFrames {
		return
	}
	trimOne := func(t *vkTex) {
		if t.img != 0 && seq > t.lastUsed && seq-t.lastUsed >= vkTransientIdleTrimFrames {
			r.retireTex(*t)
			*t = vkTex{}
		}
	}
	trimOne(&r.scratchTex)
	trimOne(&r.dstCopyTex)
	trimOne(&r.blurPingTex)
	trimOne(&r.selfCopyTex)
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
		if crt.tex.img != 0 && seq > crt.lastUsed && seq-crt.lastUsed >= vkTransientIdleTrimFrames {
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
		if crt := r.cacheRTs[oldestKey]; crt != nil && crt.tex.img != 0 {
			r.retireTex(crt.tex)
		}
		delete(r.cacheRTs, oldestKey)
	}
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

func (r *Renderer) updateSceneDescriptorSet(slot *frameSlot) bool {
	bufs := slot.allBufs()
	for i, b := range bufs {
		if b.buf == 0 {
			return false
		}
		r.scBufInfos[i] = vkDescriptorBufferInfo{b.buf, 0, vkWholeSize}
		r.scWrites[i] = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, slot.sceneDS, u64(sceneBindings[i], 0), u64(1, vkDescriptorTypeStorageBuffer), 0, uint64(uintptr(unsafe.Pointer(&r.scBufInfos[i])))}
	}
	vkCall5(r.dev.dp.updateDescriptorSets, r.dev.dev, uintptr(len(bufs)), uintptr(unsafe.Pointer(&r.scWrites[0])), 0, 0)
	return true
}

func (r *Renderer) updateSceneTexDescriptorSet(whiteTex, zeroTex vkTex) (vkDescriptorSet, error) {
	kinds := [3]scene.AtlasKind{scene.AtlasMask, scene.AtlasColor, scene.AtlasShape}
	fbs := [3]vkImageView{whiteTex.view, zeroTex.view, whiteTex.view}
	var wantViews [maxTexSlots]vkImageView
	for i := range maxTexSlots {
		v := zeroTex.view
		if i < atlasTexSlotCount {
			k := i / maxAtlasPagesPerKind
			v = fbs[k]
			if av := r.store.atlasPages[kinds[k]][i%maxAtlasPagesPerKind].view; av != 0 {
				v = av
			}
		} else if bv := r.boundTexs[i-atlasTexSlotCount]; bv != 0 {
			v = bv
		}
		wantViews[i] = v
	}
	if r.activeDS.cachedTexValid && r.activeDS.lastViewGen == r.store.viewGen && r.activeDS.lastTexViews == wantViews {
		r.activeDS.cachedTexUsedThisFrame = true
		return r.activeDS.cachedTexDS, nil
	}
	var ds vkDescriptorSet
	cacheIntoSlot0 := !r.activeDS.cachedTexUsedThisFrame && len(r.activeDS.tex.sets) > 0
	if cacheIntoSlot0 {
		ds = r.activeDS.tex.sets[0]
	} else {
		var err error
		if ds, err = r.allocDSChunk(r.activeDS, &r.activeDS.tex, r.dev.dslSceneTex, 8, maxTexSlots, 0, 2); err != nil {
			return 0, err
		}
	}
	if ds == 0 {
		return 0, r.oomError("scene texture descriptor set")
	}
	for i := range maxTexSlots {
		r.scImgInfos[i] = vkDescriptorImageInfo{ImageView: wantViews[i], ImageLayout: vkImageLayoutShaderReadOnlyOptimal}
	}
	r.sc.wSet = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, ds, 0, u64(maxTexSlots, vkDescriptorTypeSampledImage), uint64(uintptr(unsafe.Pointer(&r.scImgInfos[0])))}
	vkCall5(r.dev.dp.updateDescriptorSets, r.dev.dev, 1, uintptr(unsafe.Pointer(&r.sc.wSet)), 0, 0)
	if cacheIntoSlot0 {
		r.activeDS.cachedTexDS = ds
		r.activeDS.lastTexViews = wantViews
		r.activeDS.lastViewGen = r.store.viewGen
		r.activeDS.cachedTexValid = true
		r.activeDS.cachedTexUsedThisFrame = true
	}
	return ds, nil
}

func (r *Renderer) writeImageBindings(ds vkDescriptorSet, n int, views [4]vkImageView, storageMask uint32) {
	for i := range n {
		layout, dtype := uint32(vkImageLayoutShaderReadOnlyOptimal), uint32(vkDescriptorTypeSampledImage)
		if storageMask&(1<<i) != 0 {
			layout, dtype = vkImageLayoutGeneral, vkDescriptorTypeStorageImage
		}
		r.scImgInfos[i] = vkDescriptorImageInfo{ImageView: views[i], ImageLayout: layout}
		r.scWrites[i] = vkWriteDescriptorSet{vkStructureTypeWriteDescriptorSet, 0, ds, u64(uint32(i), 0), u64(1, dtype), uint64(uintptr(unsafe.Pointer(&r.scImgInfos[i])))}
	}
	vkCall5(r.dev.dp.updateDescriptorSets, r.dev.dev, uintptr(n), uintptr(unsafe.Pointer(&r.scWrites[0])), 0, 0)
}

func posOr(v, fb float32) float32 {
	if v > 0 {
		return v
	}
	return fb
}
func bool2Int(b bool) int {
	if b {
		return 1
	}
	return 0
}
