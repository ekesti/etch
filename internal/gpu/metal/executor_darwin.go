//go:build darwin

package metal

import (
	"image"
	"math"
	"runtime"
	"time"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

// Render executes sc according to plan and res on Metal 3.0/3.2 with 0 steady-state allocs.
func analyzeMainPassPlan(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources, supportsFBF bool) (tbdrAtts, tbdrTier int, tbdrNeedPrivate, mainNeedStore, needDrawableRead bool) {
	tbdrTier = -1
	mainNeedStore = !supportsFBF && len(plan.Targets) > 0
	if plan.Mode == gpu.RDGLowerTBDRMemoryless && len(plan.Targets) > 0 {
		d, maxD := 0, 0
		for i := range plan.Passes {
			switch p := &plan.Passes[i]; p.Kind {
			case gpu.RDGPassLayerPush:
				d++
				maxD = max(maxD, d)
			case gpu.RDGPassLayerPop:
				d = max(d-1, 0)
			case gpu.RDGPassComputeROIBlur:
				mainNeedStore, tbdrNeedPrivate = true, tbdrNeedPrivate || d > 0
				if p.SecondaryTargetIdx < 0 || int(p.SecondaryTargetIdx) >= len(plan.Targets) || plan.Targets[p.SecondaryTargetIdx].Memoryless {
					needDrawableRead = true
				}
			case gpu.RDGPassExport:
				mainNeedStore, tbdrNeedPrivate = true, tbdrNeedPrivate || d > 0
				exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
				if !exportOnly {
					needDrawableRead = true
				}
			case gpu.RDGPassScratchGroup:
				mainNeedStore, tbdrNeedPrivate = true, tbdrNeedPrivate || d > 0
			case gpu.RDGPassMainRender:
				if tIdx := p.TargetIdx; tIdx >= 0 && int(tIdx) < len(plan.Targets) && !plan.Targets[tIdx].Memoryless {
					mainNeedStore, tbdrNeedPrivate = true, tbdrNeedPrivate || d > 0
				} else if d > 0 && (sc.SnapGen == 0 || len(sc.CustomBindings) > 0 || sc.SceneFlags&scene.SceneFlagHasCustom != 0) {
					// Defense-in-depth (METAL-05): if a custom item still lands inside a
					// TBDR memoryless layer, promote memColorTex to private storage so
					// custom backdrop captures never fail on memoryless textures.
					endSpan := min(int(p.SpanStart+p.SpanCount), len(sc.Spans))
					for s := int(p.SpanStart); s < endSpan && !tbdrNeedPrivate; s++ {
						sp := sc.Spans[s]
						endIt := min(int(sp.FirstItem+sp.ItemCount), len(sc.Items))
						for it := int(sp.FirstItem); it < endIt; it++ {
							if kind, _, _ := scene.UnpackItemKind(sc.Items[it].Kind); kind == scene.KindCustom {
								mainNeedStore, tbdrNeedPrivate = true, true
								break
							}
						}
					}
				}
			}
		}
		tbdrAtts, tbdrTier = [4]int{0, 1, 2, 4}[min(maxD, 3)], [4]int{-1, 0, 1, 2}[min(maxD, 3)]
	} else {
		for i := range plan.Passes {
			p := &plan.Passes[i]
			switch p.Kind {
			case gpu.RDGPassComputeROIBlur:
				mainNeedStore = true
				if p.SecondaryTargetIdx < 0 || int(p.SecondaryTargetIdx) >= len(plan.Targets) || plan.Targets[p.SecondaryTargetIdx].Memoryless {
					needDrawableRead = true
				}
			case gpu.RDGPassExport:
				mainNeedStore = true
				exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
				if !exportOnly {
					needDrawableRead = true
				}
			case gpu.RDGPassScratchGroup:
				if !supportsFBF {
					mainNeedStore = true
					if p.DstTargetIdx < 0 || int(p.DstTargetIdx) >= len(plan.Targets) || plan.Targets[p.DstTargetIdx].Memoryless {
						needDrawableRead = true
					}
				}
			}
		}
	}
	if !needDrawableRead && (sc.SnapGen == 0 || len(sc.CustomBindings) > 0 || sc.SceneFlags&scene.SceneFlagHasCustom != 0) {
		for i := range sc.Items {
			if kind, _, _ := scene.UnpackItemKind(sc.Items[i].Kind); kind != scene.KindCustom {
				continue
			}
			matID, bindID := scene.ResolveCustomItem(sc, uint32(i))
			if res.Materials != nil {
				if me, ok := res.Materials.Get(matID); ok && me.Desc.ReadsBackdrop {
					needDrawableRead = true
					break
				}
			}
			if int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) && sc.CustomBindings[bindID].Flags&scene.CustomBindBackdrop != 0 {
				needDrawableRead = true
				break
			}
		}
	}
	return
}

func (r *Renderer) Render(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources) (gpu.FrameStats, error) {
	var stats gpu.FrameStats
	if r == nil || r.dev == nil || r.dev.closed.Load() || sc == nil || plan == nil {
		return stats, nil
	}
	if r.deviceLost.Load() {
		return stats, gpu.ErrDeviceLost
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	// Self-heal residency set on direct Render() from Hidden/LowMemory without an
	// intervening SetResidency(Active) call (METAL-07 / MT-03).
	r.resSet.ensureAttached()
	// Guard repeated Render() calls without an intervening Present() so in-flight cmd/drawable never leak.
	if r.curCmd != 0 {
		if r.store != nil {
			r.store.activeCmd = 0
		}
		ev := r.stageExportSignal(r.curCmd)
		r.resSet.commit()
		msg0(r.curCmd, selCommit)
		r.publishPendingExports(ev)
		r.setRenderBusy(false)
		if r.isOffscreen {
			r.finishSlot(r.curSlot, r.curCmd)
		} else {
			r.slots[r.curSlot].cmd, r.curSlot = r.curCmd, (r.curSlot+1)%maxInFlight
		}
		releaseObj(r.curDrawable)
		r.curCmd, r.curDrawable, r.curSync = 0, 0, false
		if r.deviceLost.Load() {
			return stats, gpu.ErrDeviceLost
		}
	}
	tbdrAtts, tbdrTier, tbdrNeedPrivate, mainNeedStore, needDrawableRead := analyzeMainPassPlan(sc, plan, res, r.dev.supportsFramebufferFetch)
	if r.isOffscreen && r.offscreenTex == 0 {
		return stats, gpu.ErrFrameSkipped
	}
	// Complete the current ring slot and warm core PSOs BEFORE acquiring a CAMetalDrawable
	// so drawables are never held across GPU waits or cold PSO compilation (METAL-16),
	// while keeping fetcher.take() strictly before resolveLiveDrawablePartial, atlasSync.Sync,
	// and uploadScenePools so ErrFrameSkipped never commits or drops uploads.
	r.finishSlot(r.curSlot, r.slots[r.curSlot].cmd)
	r.slots[r.curSlot].cmd = 0
	if r.deviceLost.Load() {
		return stats, gpu.ErrDeviceLost
	}
	psos, err := r.dev.ensurePSOSet(r.pixelFmt, tbdrAtts)
	if err != nil {
		return stats, err
	}
	var targetTex, drawable id
	inLive := !r.isOffscreen && r.inLiveResize()
	frameSync := false
	if r.isOffscreen {
		targetTex = r.offscreenTex
	} else {
		if r.metalLayer != 0 {
			if needDrawableRead {
				r.noBackdropFrames = 0
			} else if r.layerBackdrop {
				r.noBackdropFrames++
			}
			wantBackdrop := needDrawableRead || (r.layerBackdrop && r.noBackdropFrames < backdropReleaseFrames)
			if r.setLayerBackdrop(wantBackdrop) {
				r.fetcher.drain()
				r.layerChanged = true
				r.needFullFrame = true
			}
		}
		wantSync := r.layerChanged || r.needFullFrame || inLive
		if r.txMode != wantSync {
			r.fetcher.drain()
			if r.metalLayer != 0 {
				msg1(r.metalLayer, selSetPresentsWithTransaction, uintptr(bool2Int(wantSync)))
				r.txMode = wantSync
			}
		}
		frameSync = wantSync
		if drawable = r.fetcher.take(r.metalLayer); drawable == 0 {
			return stats, gpu.ErrFrameSkipped
		}
		targetTex = msg0(drawable, selTexture)
	}
	slot, seq := &r.slots[r.curSlot], r.frameSeq.Add(1)
	r.curFrameSeq = seq
	r.fence, r.computeFence, r.blitFence = slot.fence, slot.computeFence, slot.blitFence
	slot.ensureAllStatic(r.dev.mtlDev, r.resSet)
	texTimeline := r.ensureTexTimeline(res.Textures)
	res.Textures.AdvanceFrame()
	res.Materials.AdvanceFrame()
	var canPartial bool
	if r.isOffscreen {
		canPartial = !r.needFullFrame && r.offscreenRendered && r.offscreenTex != 0
	} else {
		canPartial = r.resolveLiveDrawablePartial(textureIOSurfaceID(targetTex), seq)
	}
	r.lastQueriedSurfID, r.lastQueriedAge = 0, 0
	tStart := time.Now()
	cmd := msg0(r.dev.queue, selCommandBufferWithUnretainedRefs)
	if cmd == 0 {
		r.deviceLost.Store(true)
		releaseObj(drawable)
		return stats, gpu.ErrDeviceLost
	}
	msg0(cmd, selRetain)
	r.setRenderBusy(true)
	r.startedSeq.Store(seq)
	r.slotSeqs[r.curSlot] = seq
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.store.beginFrame(cmd, r.curSlot)
	whiteTex, whiteRID := r.store.ensureWhiteTexRID()
	zeroTex, zeroRID := r.store.ensureZeroTexRID()
	if r.store.hasVolatileAtlas && reclaimVolatileAtlases(r.store, &r.atlasSync) {
		r.needFullFrame = true
		canPartial = false
	}
	if res.MaskAtlas != nil || res.ShapeAtlas != nil || res.ColorAtlas != nil {
		ss := r.atlasSync.Sync(res, r.store)
		stats.UploadedBytes, stats.StagedCopies = stats.UploadedBytes+ss.UploadedBytes, stats.StagedCopies+ss.PartialRects+ss.FullPages
	}
	r.store.sweepEvicted(res.Images, res.Textures)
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
	r.trimIdleTransients(seq)
	baseScale := max(r.scale, 1)
	scale, vpW, vpH := posOr(sc.Scale, baseScale), posOr(sc.LayoutWidth, float32(r.width)/baseScale), posOr(sc.LayoutHeight, float32(r.height)/baseScale)
	if slot.texSlotMap.buf != 0 && !slot.texSlotMap.volatile && slot.texSlotMap.ptr != nil && slot.texSlotMap.capBytes >= 65536*2 && len(slot.texSlotClear) > 0 {
		sm := unsafe.Slice((*uint16)(slot.texSlotMap.ptr), 65536)
		for _, k := range slot.texSlotClear {
			sm[k] = 0
		}
		slot.texSlotClear = slot.texSlotClear[:0]
	}
	clear(r.boundTexs[:])
	clear(r.boundTexRIDs[:])
	clear(r.boundTexW[:])
	clear(r.boundTexH[:])
	clear(r.texMetasHost[:8])
	resetSlice := func(n int) {
		if cap(r.targetSlots) < n {
			r.targetSlots = make([]uint8, n)
		} else {
			r.targetSlots = r.targetSlots[:n]
			clear(r.targetSlots)
		}
		if cap(r.blurTargetSlot) < n {
			r.blurTargetSlot = make([]int32, n)
		} else {
			r.blurTargetSlot = r.blurTargetSlot[:n]
			clear(r.blurTargetSlot)
		}
	}
	resetSlice(len(plan.Targets))
	r.frameBlurIdx, r.frameCustomBackIdx, r.waitEvents = 0, 0, r.waitEvents[:0]
	r.nextTexIdx, r.nextMetaIdx, r.backdropCount, r.curLayerDepth = 0, 8, 0, 0
	r.hasCustomItems, r.mainRE, r.mainOpened, r.waitCompute, r.waitRenderFence, r.waitBlit, r.scratchCleared, r.uniBound = false, 0, false, false, false, false, false, false
	stats.CacheLayerRejects = plan.CacheLayerRejects
	r.resolveSceneTextures(sc, res, texTimeline, seq, slot, &mainNeedStore, &stats)
	r.tbdrForcePrivate, r.mainPassStore = tbdrNeedPrivate, mainNeedStore || tbdrNeedPrivate
	r.updatePrivateStorageHysteresis(tbdrAtts)
	var activeDirty []geom.RectF
	var dirtyPx []image.Rectangle
	dirtyStatus := gpu.DirtyFull
	if canPartial && len(sc.DirtyRects) > 0 && !r.needFullFrame && tbdrAtts == 0 {
		r.activeDirtyBuf, r.dirtyPxRects, dirtyStatus = gpu.ResolveActiveDirtyRects(sc, vpW, vpH, scale, r.width, r.height, r.activeDirtyBuf, r.dirtyPxRects)
	} else {
		r.activeDirtyBuf, r.dirtyPxRects = r.activeDirtyBuf[:0], r.dirtyPxRects[:0]
	}
	partialDirty := dirtyStatus == gpu.DirtyPartial
	dirtyEmpty := dirtyStatus == gpu.DirtyEmpty
	if partialDirty {
		activeDirty, dirtyPx = r.activeDirtyBuf, r.dirtyPxRects
	}
	if cap(r.cacheTargetHit) < len(plan.Targets) {
		r.cacheTargetHit = make([]bool, len(plan.Targets))
		r.targetSkipped = make([]bool, len(plan.Targets))
	} else {
		r.cacheTargetHit = r.cacheTargetHit[:len(plan.Targets)]
		r.targetSkipped = r.targetSkipped[:len(plan.Targets)]
		clear(r.cacheTargetHit)
		clear(r.targetSkipped)
	}
	if !dirtyEmpty {
		for ti := range plan.Targets {
			td := &plan.Targets[ti]
			if td.CacheKey == 0 || td.Width == 0 || td.Height == 0 {
				continue
			}
			if crt := r.cacheRTs[td.CacheKey]; crt != nil && crt.tex.tex != 0 &&
				crt.gen == td.CacheGen && crt.scale == scale &&
				gpu.CacheDimsMatch(crt.tex.validW, crt.tex.validH, int(td.Width), int(td.Height), td.CacheFlags&scene.LayerCacheScaled != 0) {
				crt.lastUsed = seq
				r.cacheTargetHit[ti] = true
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
	r.uploadScenePools(sc, activeDirty, slot, seq, &stats)
	hasBackdropBlur := false
	for i := range plan.Passes {
		if plan.Passes[i].Kind == gpu.RDGPassComputeROIBlur && isBackdropBlurPass(sc, plan, i) {
			hasBackdropBlur = true
			break
		}
	}
	nItems, nSpans, dirtyCount := uint32(len(sc.Items)), uint32(len(sc.Spans)), uint32(len(activeDirty))
	needCPUBackdropSplit := false
	if hasBackdropBlur || r.hasCustomItems {
		spanCount := max(int(nSpans), 1)
		if cap(r.spanSpecial) < spanCount {
			r.spanSpecial = make([]uint8, spanCount)
		} else {
			r.spanSpecial = r.spanSpecial[:spanCount]
			clear(r.spanSpecial)
		}
		classifyRange := func(si int, first, count uint32) {
			end := min(uint32(len(sc.Items)), first+count)
			var fl uint8
			for idx := first; idx < end; idx++ {
				k, _, _ := scene.UnpackItemKind(sc.Items[idx].Kind)
				switch k {
				case scene.KindCustom:
					fl |= spanFlagCustom | spanFlagNonBackdrop
				case scene.KindBackdrop:
					fl |= spanFlagBackdrop
				default:
					fl |= spanFlagNonBackdrop
				}
				if fl == (spanFlagCustom | spanFlagBackdrop | spanFlagNonBackdrop) {
					break
				}
			}
			r.spanSpecial[si] = fl
			if fl&(spanFlagBackdrop|spanFlagNonBackdrop) == (spanFlagBackdrop | spanFlagNonBackdrop) {
				needCPUBackdropSplit = true
			}
		}
		if nSpans == 0 {
			classifyRange(0, 0, nItems)
		} else {
			for si, sp := range sc.Spans {
				classifyRange(si, sp.FirstItem, sp.ItemCount)
			}
		}
	} else {
		r.spanSpecial = r.spanSpecial[:0]
	}
	useCPU := plan.CullMode == scene.CullCPU || needCPUBackdropSplit
	r.lastUsedGPUCull = !useCPU && nItems > 0
	r.prepareSpansAndCull(sc, activeDirty, dirtyEmpty, useCPU, slot, nItems, nSpans, vpW, vpH, &stats, res.Materials)
	r.waitBlit = r.store.endBlitWithFence(r.blitFence)
	r.resSet.commit()
	for _, we := range r.waitEvents {
		msg2(cmd, selEncodeWaitForEventValue, uintptr(we.evt), uintptr(we.val))
	}
	r.prepareAtlasBindings(slot, whiteTex, whiteRID, zeroTex, zeroRID)
	tinyNoDepth := partialDirty && useCPU && (len(r.drawList.OpaqueIndices) == 0 || len(r.drawList.DrawIndices) <= 64)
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
	var clearPSO id
	dLoad := uint64(mtlLoadActionClear)
	if tinyNoDepth {
		clearPSO, dLoad = psos.clearNoDepth, 0
	} else {
		clearPSO = r.dev.corePSO(psos, corePSOClear1)
	}
	for i := 0; i < len(plan.Passes); i++ {
		p := &plan.Passes[i]
		if dirtyEmpty {
			switch p.Kind {
			case gpu.RDGPassGPUCull:
				if !useCPU && nItems > 0 {
					r.encodeComputeCull(cmd, slot, nItems, nSpans, dirtyCount, vpW, vpH, scale, sceneFlags)
					r.waitCompute = true
				}
			case gpu.RDGPassExport:
				exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
				if exportOnly && p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets) && plan.Targets[p.TargetIdx].ExportID != 0 && plan.Targets[p.TargetIdx].Width > 0 && plan.Targets[p.TargetIdx].Height > 0 {
					r.encodeExportPass(cmd, targetTex, tbdrAtts, clearPSO, dLoad, p, plan.Targets[p.TargetIdx], sc, plan, slot, psos, useCPU, vpW, vpH, partialDirty, dirtyPx, &stats, res)
				}
			}
			continue
		}
		if p.DstTargetIdx >= 0 && gpu.IsDescendantOfHitCache(plan.Targets, r.cacheTargetHit, p.DstTargetIdx) {
			continue
		}
		hasTgt := p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets)
		switch p.Kind {
		case gpu.RDGPassGPUCull:
			if !useCPU && nItems > 0 {
				r.encodeComputeCull(cmd, slot, nItems, nSpans, dirtyCount, vpW, vpH, scale, sceneFlags)
				r.waitCompute = true
			}
		case gpu.RDGPassComputeROIBlur:
			needMain := false
			anyActive := false
			batchEnd := i
			for ; batchEnd < len(plan.Passes) && plan.Passes[batchEnd].Kind == gpu.RDGPassComputeROIBlur; batchEnd++ {
				bp := &plan.Passes[batchEnd]
				if bp.TargetIdx < 0 || int(bp.TargetIdx) >= len(plan.Targets) || plan.Targets[bp.TargetIdx].Width == 0 || plan.Targets[bp.TargetIdx].Height == 0 {
					continue
				}
				if r.targetSkipped[bp.TargetIdx] ||
					(bp.SecondaryTargetIdx >= 0 && int(bp.SecondaryTargetIdx) < len(r.targetSkipped) && r.targetSkipped[bp.SecondaryTargetIdx]) {
					r.targetSkipped[bp.TargetIdx] = true
					continue
				}
				anyActive = true
				if bp.SecondaryTargetIdx < 0 || (int(bp.SecondaryTargetIdx) < len(plan.Targets) && plan.Targets[bp.SecondaryTargetIdx].Memoryless) {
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
				r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, dirtyPx, vpW, vpH, partialDirty, &stats)
			}
			r.closeMainRE(true)
			if blurPSO, berr := r.dev.ensureROIBlurPSO(); berr == nil && blurPSO != 0 {
				ce := msg0(cmd, selComputeCommandEncoder)
				if r.waitRenderFence {
					msg1(ce, selWaitForFence, uintptr(r.fence))
					r.waitRenderFence = false
				}
				if r.waitCompute {
					msg1(ce, selWaitForFence, uintptr(r.computeFence))
					r.waitCompute = false
				}
				msg1(ce, selSetComputePipelineState, uintptr(blurPSO))
				for ; i < batchEnd; i++ {
					if bp := &plan.Passes[i]; bp.TargetIdx >= 0 && int(bp.TargetIdx) < len(plan.Targets) && plan.Targets[bp.TargetIdx].Width > 0 && plan.Targets[bp.TargetIdx].Height > 0 {
						if r.targetSkipped[bp.TargetIdx] {
							if isBackdropBlurPass(sc, plan, i) && r.backdropCount < 7 {
								r.backdropCount++
							}
							continue
						}
						r.encodeROIBlur(ce, targetTex, sc, plan, i, slot, plan.Targets[bp.TargetIdx], bp, scale, &stats)
						stats.BlurPasses++
					}
				}
				i--
				msg1(ce, selUpdateFence, uintptr(r.computeFence))
				msg0(ce, selEndEncoding)
				r.waitCompute = true
			} else {
				i = batchEnd - 1
			}
		case gpu.RDGPassExport:
			if hasTgt && plan.Targets[p.TargetIdx].ExportID != 0 && plan.Targets[p.TargetIdx].Width > 0 && plan.Targets[p.TargetIdx].Height > 0 {
				r.encodeExportPass(cmd, targetTex, tbdrAtts, clearPSO, dLoad, p, plan.Targets[p.TargetIdx], sc, plan, slot, psos, useCPU, vpW, vpH, partialDirty, dirtyPx, &stats, res)
			}
		case gpu.RDGPassLayerPush, gpu.RDGPassLayerPop, gpu.RDGPassScratchGroup:
			r.encodeLayerOp(cmd, targetTex, tbdrAtts, tbdrTier, dLoad, clearPSO, p, sc, plan, slot, psos, vpW, vpH, partialDirty, dirtyPx, &stats)
		case gpu.RDGPassMainRender:
			if hasTgt && !plan.Targets[p.TargetIdx].Memoryless {
				if r.targetSkipped[p.TargetIdx] {
					continue
				}
				r.closeMainRE(false)
				i = r.renderScratchBatch(cmd, plan, i, sc, useCPU, slot, psos, vpW, vpH, scale, &stats, res)
				continue
			}
			re := r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, dirtyPx, vpW, vpH, partialDirty, &stats)
			var ezPSO, uniPSO, backdropPSO id
			attIdx := 0
			if tbdrTier >= 0 {
				ds := 0
				if hasTgt {
					ds = min(int(r.slotAt(p.TargetIdx, 0)), 4)
				}
				attIdx = ds
				ezPSO, uniPSO = r.dev.tbdrPSO(psos, tbdrTier, tbdrPSOEarlyZ, ds), r.dev.tbdrPSO(psos, tbdrTier, tbdrPSOUnified, ds)
				if hasBackdropBlur {
					backdropPSO = r.dev.tbdrPSO(psos, tbdrTier, tbdrPSOBackdrop, ds)
				}
			} else if tinyNoDepth {
				ezPSO, uniPSO = 0, psos.unifiedNoDepth
				if hasBackdropBlur {
					backdropPSO = r.dev.corePSO(psos, corePSOBackdropNoDepth)
				}
			} else {
				ezPSO, uniPSO = r.dev.corePSO(psos, corePSOEarlyZ1), r.dev.corePSO(psos, corePSOUnified1)
				if hasBackdropBlur {
					backdropPSO = r.dev.corePSO(psos, corePSOBackdrop1)
				}
			}
			numAtts := 1
			if tbdrTier >= 0 {
				numAtts = tbdrSpec[tbdrTier].numAtts
			}
			r.binds.uni = frameUniformsGPU{ItemCount: nItems, SpanCount: nSpans, VPW: vpW, VPH: vpH, Scale: scale, DirtyRectCount: dirtyCount, TargetW: float32(r.width) / scale, TargetH: float32(r.height) / scale, BackdropCount: r.backdropCount, SceneFlags: sceneFlags}
			r.encodeSpanRange(cmd, activePassCtx{targetTex: targetTex, w: r.width, h: r.height, validW: r.width, validH: r.height, tbdrAtts: tbdrAtts, pixelFmt: r.pixelFmt, dLoad: dLoad, isMain: true}, re, sc, useCPU, p, slot, psos, uniPSO, ezPSO, backdropPSO, numAtts, attIdx, dirtyPx, &stats, res)
		}
	}
	if !r.mainOpened && !dirtyEmpty {
		r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, dirtyPx, vpW, vpH, partialDirty, &stats)
	}
	r.closeMainRE(false)
	if res.Textures != nil {
		rv := r.eventVal.Add(1)
		r.slotRetireVals[r.curSlot] = rv
		msg2(cmd, selEncodeSignalEventValue, uintptr(r.sharedEvent), uintptr(rv))
	}
	r.store.endBlitIfOpen()
	r.store.activeCmd = 0
	r.curCmd, r.curDrawable, r.curSync = cmd, drawable, frameSync
	r.offscreenRendered, r.needFullFrame = r.offscreenRendered || r.isOffscreen, false
	stats.EncodeNS = time.Since(tStart).Nanoseconds()
	r.lastCPUEncodeUS = float64(stats.EncodeNS) / 1000.0
	stats.CPUEncodeUS = r.lastCPUEncodeUS
	stats.GPUDurationUS = r.lastGPUDurationUS
	return stats, nil
}
func (r *Renderer) resolveLiveDrawablePartial(surfID uint32, seq uint64) bool {
	if surfID == 0 {
		return false
	}
	si, prevSeq := r.seenNext, uint64(0)
	for i, id := range r.seenDrawableIDs {
		if id == surfID {
			si, prevSeq = i, r.seenDrawableSeq[i]
			break
		}
	}
	if si == r.seenNext && r.seenDrawableIDs[si] != surfID {
		r.seenNext = (r.seenNext + 1) % maxTrackedDrawables
	}
	r.seenDrawableIDs[si], r.seenDrawableSeq[si] = surfID, seq
	if r.needFullFrame || prevSeq == 0 || prevSeq >= seq || seq-prevSeq > maxTrackedBufferAge {
		return false
	}
	drawableAge := uint32(seq - prevSeq)
	return (r.lastQueriedSurfID == 0 || surfID == r.lastQueriedSurfID) && drawableAge <= r.lastQueriedAge
}
func (r *Renderer) closeMainRE(sig bool) {
	if r.mainRE == 0 {
		return
	}
	if sig {
		msg2(r.mainRE, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
		r.waitRenderFence = true
	}
	msg0(r.mainRE, selEndEncoding)
	r.mainRE = 0
}
func (r *Renderer) ensureMainRE(cmd, targetTex id, slot *frameSlot, tbdrAtts int, clearPSO id, dLoad uint64, sc *scene.GPUScene, dirtyRects []image.Rectangle, vpW, vpH float32, partialDirty bool, stats *gpu.FrameStats) id {
	if r.mainRE != 0 {
		return r.mainRE
	}
	cLoad, firstOpen := uint64(mtlLoadActionLoad), !r.mainOpened
	if r.mainOpened = true; firstOpen && !partialDirty {
		cLoad = mtlLoadActionClear
	}
	passDLoad := dLoad
	if !firstOpen && dLoad != 0 && r.mainPassStore {
		passDLoad = mtlLoadActionLoad
	}
	r.mainRE = r.beginMainRenderPass(cmd, targetTex, r.width, r.height, cLoad, sc.ClearColor, passDLoad, tbdrAtts)
	r.waitFences(r.mainRE, mtlRenderStageVertex|mtlRenderStageFragment)
	r.bindAllMainResources(r.mainRE, slot)
	r.uniBound = false
	if firstOpen && partialDirty {
		r.clearDirtyRects(r.mainRE, clearPSO, sc, dirtyRects, vpW, vpH, stats)
	}
	return r.mainRE
}
func setScissorBounds(enc id, x0, y0, x1, y1 int) {
	if x1 > x0 && y1 > y0 {
		setScissor(enc, mtlScissorRect{uint64(x0), uint64(y0), uint64(x1 - x0), uint64(y1 - y0)})
	}
}
func (r *Renderer) clearDirtyRects(re, clearPSO id, sc *scene.GPUScene, dirtyRects []image.Rectangle, vpW, vpH float32, stats *gpu.FrameStats) {
	if clearPSO == 0 || len(dirtyRects) == 0 {
		return
	}
	scale := posOr(sc.Scale, max(r.scale, 1))
	clearVPW, clearVPH := float32(r.width)/scale, float32(r.height)/scale
	bound := false
	for _, rc := range dirtyRects {
		x0, y0, x1, y1 := rc.Min.X, rc.Min.Y, rc.Max.X, rc.Max.Y
		if x1 <= x0 || y1 <= y0 {
			continue
		}
		if !bound {
			msg1(re, selSetDepthStencilState, uintptr(r.dev.dssDisabled))
			msg1(re, selSetRenderPipelineState, uintptr(clearPSO))
			bound = true
		}
		setScissorBounds(re, x0, y0, x1, y1)
		r.binds.cu = clearUniformsGPU{[4]float32{float32(x0) / scale, float32(y0) / scale, float32(x1-x0) / scale, float32(y1-y0) / scale}, sc.ClearColor, clearVPW, clearVPH, 0, 0}
		msg3(re, selSetVertexBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.cu)), unsafe.Sizeof(r.binds.cu), 15)
		msg3(re, selSetFragmentBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.cu)), unsafe.Sizeof(r.binds.cu), 15)
		msg5(re, selDrawPrimitivesInstanced, uintptr(mtlPrimitiveTypeTriangleStrip), 0, 4, 1, 0)
		stats.Draws++
	}
	if bound {
		setScissorBounds(re, 0, 0, r.width, r.height)
	}
}

type activePassCtx struct {
	targetTex       id
	w, h            int
	validW, validH  int
	tbdrAtts        int
	pixelFmt, dLoad uint64
	isMain          bool
}

func (r *Renderer) waitFences(enc id, computeStages uint64) {
	if r.waitBlit && r.blitFence != 0 {
		msg2(enc, selWaitForFenceBeforeStages, uintptr(r.blitFence), uintptr(mtlRenderStageFragment))
	}
	if r.waitCompute {
		msg2(enc, selWaitForFenceBeforeStages, uintptr(r.computeFence), uintptr(computeStages))
		r.waitCompute = false
	}
	if r.waitRenderFence {
		msg2(enc, selWaitForFenceBeforeStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
		r.waitRenderFence = false
	}
}
func (r *Renderer) blitTextureCopy(cmd, srcTex, dstTex id, srcX, srcY, w, h int, pso id, stats *gpu.FrameStats) {
	r.blitTextureCopyValid(cmd, srcTex, dstTex, srcX, srcY, w, h, 0, 0, pso, stats)
}
func (r *Renderer) blitTextureCopyValid(cmd, srcTex, dstTex id, srcX, srcY, w, h, srcValidW, srcValidH int, pso id, stats *gpu.FrameStats) {
	bpe := r.beginSimplePass(cmd, dstTex, w, h, mtlLoadActionDontCare)
	if r.waitRenderFence {
		msg2(bpe, selWaitForFenceBeforeStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
		r.waitRenderFence = false
	}
	if r.waitCompute {
		msg2(bpe, selWaitForFenceBeforeStages, uintptr(r.computeFence), uintptr(mtlRenderStageFragment))
		r.waitCompute = false
	}
	if !r.resSet.active() {
		r.resSet.useRenderResource(bpe, srcTex, mtlResourceUsageRead)
	}
	msg2(bpe, selSetFragmentTextureAtIndex, uintptr(srcTex), 0)
	oldGop := r.binds.gop
	r.binds.gop = groupOpUniformsGPU{Rect: [4]float32{0, 0, float32(w), float32(h)}, AtlasRect: [4]float32{float32(srcX), float32(srcY), float32(w), float32(h)}, VPW: float32(w), VPH: float32(h), Alpha: 1, ScratchW: float32(srcValidW), ScratchH: float32(srcValidH)}
	r.drawLayerQuad(bpe, pso, true, stats)
	r.binds.gop = oldGop
	msg2(bpe, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
	r.waitRenderFence = true
	msg0(bpe, selEndEncoding)
}
func (r *Renderer) blitSubRectLinear(cmd, srcTex, dstTex id, srcX, srcY, srcW, srcH, srcValidW, srcValidH float32, dstW, dstH int, pso id, stats *gpu.FrameStats) {
	bpe := r.beginSimplePass(cmd, dstTex, dstW, dstH, mtlLoadActionDontCare)
	if r.waitRenderFence {
		msg2(bpe, selWaitForFenceBeforeStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
		r.waitRenderFence = false
	}
	if r.waitCompute {
		msg2(bpe, selWaitForFenceBeforeStages, uintptr(r.computeFence), uintptr(mtlRenderStageFragment))
		r.waitCompute = false
	}
	if !r.resSet.active() {
		r.resSet.useRenderResource(bpe, srcTex, mtlResourceUsageRead)
	}
	msg2(bpe, selSetFragmentTextureAtIndex, uintptr(srcTex), 0)
	oldGop := r.binds.gop
	r.binds.gop = groupOpUniformsGPU{Rect: [4]float32{0, 0, float32(dstW), float32(dstH)}, AtlasRect: [4]float32{srcX, srcY, srcW, srcH}, VPW: float32(dstW), VPH: float32(dstH), Alpha: 1, ScratchW: srcValidW, ScratchH: srcValidH}
	r.drawLayerQuad(bpe, pso, true, stats)
	r.binds.gop = oldGop
	msg2(bpe, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
	r.waitRenderFence = true
	msg0(bpe, selEndEncoding)
}
func (r *Renderer) drawScratchPop(enc, srcTex, maskTex, dstCopy, popPSO id, stats *gpu.FrameStats) {
	if !r.resSet.active() {
		r.resSet.useRenderResource(enc, srcTex, mtlResourceUsageRead)
		r.resSet.useRenderResource(enc, maskTex, mtlResourceUsageRead)
		r.resSet.useRenderResource(enc, dstCopy, mtlResourceUsageRead)
	}
	msg2(enc, selSetFragmentTextureAtIndex, uintptr(srcTex), 0)
	msg2(enc, selSetFragmentTextureAtIndex, uintptr(maskTex), 1)
	if dstCopy != 0 {
		msg2(enc, selSetFragmentTextureAtIndex, uintptr(dstCopy), 2)
	}
	if popPSO != 0 {
		r.drawLayerQuad(enc, popPSO, true, stats)
	}
}
func (r *Renderer) ensureScratchTex(plan *gpu.RDGPlan) (id, uint64) {
	maxW, maxH := 64, 64
	for _, td := range plan.Targets {
		if td.Storage == gpu.RDGStorageScratchAtlas && (td.TempSlotRect.W > 0 || td.TempSlotRect.H > 0) {
			sr := td.TempSlotRect
			maxW, maxH = max(maxW, int(math.Ceil(sr.X+sr.W))), max(maxH, int(math.Ceil(sr.Y+sr.H)))
		}
	}
	maxW, maxH = (maxW+63)&^63, (maxH+63)&^63
	sTex, reallocated := r.ensureTransientTex(&r.scratchTex, maxW, maxH, r.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
	if reallocated {
		r.scratchCleared = false
	}
	loadAct := uint64(mtlLoadActionLoad)
	if !r.scratchCleared {
		loadAct, r.scratchCleared = mtlLoadActionClear, true
	}
	return sTex, loadAct
}
func (r *Renderer) cacheTargetAt(plan *gpu.RDGPlan, tgtIdx int32) *cachedMetalRT {
	if tgtIdx < 0 || int(tgtIdx) >= len(plan.Targets) {
		return nil
	}
	key := plan.Targets[tgtIdx].CacheKey
	if key == 0 {
		return nil
	}
	if crt := r.cacheRTs[key]; crt != nil && crt.tex.tex != 0 && crt.lastUsed == r.curFrameSeq {
		return crt
	}
	return nil
}

func (r *Renderer) renderScratchBatch(cmd id, plan *gpu.RDGPlan, start int, sc *scene.GPUScene, useCPU bool, slot *frameSlot, psos *corePSOs, vpW, vpH, scale float32, stats *gpu.FrameStats, res gpu.Resources) int {
	ps, uniPSO := &plan.Passes[start], psos.unifiedNoDepth
	td := plan.Targets[ps.TargetIdx]
	if td.Storage == gpu.RDGStoragePerGroup || td.Storage == gpu.RDGStorageCache {
		if r.targetSkipped[ps.TargetIdx] {
			return start
		}
		pw, ph := max(int(td.Width), 1), max(int(td.Height), 1)
		var pt *transientTex
		if td.Storage == gpu.RDGStorageCache {
			if r.cacheRTs == nil {
				r.cacheRTs = make(map[uint64]*cachedMetalRT, 8)
			}
			crt := r.cacheRTs[td.CacheKey]
			if crt == nil {
				crt = &cachedMetalRT{}
				r.cacheRTs[td.CacheKey] = crt
			}
			crt.gen, crt.scale, crt.lastUsed = td.CacheGen, scale, r.curFrameSeq
			pt = &crt.tex
		} else {
			pt = r.perGroupRTs[ps.TargetIdx]
			if pt == nil {
				pt = &transientTex{}
				r.perGroupRTs[ps.TargetIdx] = pt
			}
		}
		pTex, realloc := r.ensureTransientTex(pt, pw, ph, r.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
		loadAct := uint64(mtlLoadActionClear)
		if !realloc && pt.frameSeq == r.curFrameSeq {
			loadAct = mtlLoadActionLoad
		}
		pt.validW, pt.validH, pt.frameSeq = pw, ph, r.curFrameSeq
		sre := r.beginSimplePass(cmd, pTex, pt.w, pt.h, loadAct)
		r.waitFences(sre, mtlRenderStageVertex|mtlRenderStageFragment)
		r.bindAllMainResources(sre, slot)
		r.uniBound = false
		r.binds.uni = frameUniformsGPU{ItemCount: uint32(len(sc.Items)), SpanCount: uint32(len(sc.Spans)), VPW: vpW, VPH: vpH, Scale: scale, OriginX: float32(ps.CopyROI.X), OriginY: float32(ps.CopyROI.Y), TargetW: float32(pt.w) / scale, TargetH: float32(pt.h) / scale, BackdropCount: r.backdropCount}
		var backdropPSO id
		if r.backdropCount > 0 {
			backdropPSO = r.dev.corePSO(psos, corePSOBackdropNoDepth)
		}
		sre = r.encodeSpanRange(cmd, activePassCtx{targetTex: pTex, w: pt.w, h: pt.h, validW: pt.validW, validH: pt.validH, pixelFmt: r.pixelFmt}, sre, sc, useCPU, ps, slot, psos, uniPSO, 0, backdropPSO, 1, 0, nil, stats, res)
		msg2(sre, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
		r.waitRenderFence = true
		msg0(sre, selEndEncoding)
		return start
	}
	end := start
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
	sTex, loadAct := r.ensureScratchTex(plan)
	sre := r.beginSimplePass(cmd, sTex, r.scratchTex.w, r.scratchTex.h, loadAct)
	r.waitFences(sre, mtlRenderStageVertex|mtlRenderStageFragment)
	r.bindAllMainResources(sre, slot)
	r.uniBound = false
	passCtx := activePassCtx{targetTex: sTex, w: r.scratchTex.w, h: r.scratchTex.h, validW: r.scratchTex.w, validH: r.scratchTex.h, pixelFmt: r.pixelFmt}
	var scRect [1]image.Rectangle
	for idx := start; idx < end; idx++ {
		p := &plan.Passes[idx]
		if int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx] {
			continue
		}
		sr := plan.Targets[p.TargetIdx].TempSlotRect
		var scSlice []image.Rectangle
		if sr.W > 0 && sr.H > 0 {
			if scRect[0] = image.Rect(max(int(math.Floor(sr.X)), 0), max(int(math.Floor(sr.Y)), 0), min(int(math.Ceil(sr.X+sr.W)), r.scratchTex.w), min(int(math.Ceil(sr.Y+sr.H)), r.scratchTex.h)); !scRect[0].Empty() {
				scSlice = scRect[:1]
			}
		}
		r.binds.uni = frameUniformsGPU{ItemCount: uint32(len(sc.Items)), SpanCount: uint32(len(sc.Spans)), VPW: vpW, VPH: vpH, Scale: scale, OriginX: float32(p.CopyROI.X), OriginY: float32(p.CopyROI.Y), TargetW: float32(r.scratchTex.w) / scale, TargetH: float32(r.scratchTex.h) / scale, DstOffX: float32(sr.X) / scale, DstOffY: float32(sr.Y) / scale, BackdropCount: r.backdropCount}
		var backdropPSO id
		if r.backdropCount > 0 {
			backdropPSO = r.dev.corePSO(psos, corePSOBackdropNoDepth)
		}
		sre = r.encodeSpanRange(cmd, passCtx, sre, sc, useCPU, p, slot, psos, uniPSO, 0, backdropPSO, 1, 0, scSlice, stats, res)
	}
	msg2(sre, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
	r.waitRenderFence = true
	msg0(sre, selEndEncoding)
	return end - 1
}
func (r *Renderer) encodeExportPass(cmd, targetTex id, tbdrAtts int, clearPSO id, dLoad uint64, p *gpu.RDGPass, td gpu.RDGTargetDesc, sc *scene.GPUScene, plan *gpu.RDGPlan, slot *frameSlot, psos *corePSOs, useCPU bool, vpW, vpH float32, partialDirty bool, dirtyPx []image.Rectangle, stats *gpu.FrameStats, res gpu.Resources) {
	w, h := int(td.Width), int(td.Height)
	ert := r.exportRTs[td.ExportID]
	if ert == nil || ert.w != w || ert.h != h || ert.tex == 0 {
		if ert != nil {
			r.store.retireObj(ert.tex)
			r.store.retireCFRef(ert.iosurf)
		}
		surf := CreateBGRAIOSurface(w, h)
		tex := createIOSurfaceTexture2D(r.dev.mtlDev, mtlPixelFormatBGRA8Unorm, w, h, surf, 0)
		if tex == 0 {
			cfRelease(surf)
			surf, tex = 0, createTexture2DWithSwizzle(r.dev.mtlDev, mtlPixelFormatBGRA8Unorm, w, h, mtlStorageModePrivate, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead, 0)
		}
		r.resSet.add(tex)
		r.resSet.commit()
		ert = &exportRT{tex, surf, w, h, 0}
		r.exportRTs[td.ExportID] = ert
	}
	if ert.tex == 0 {
		return
	}
	scale := posOr(sc.Scale, max(r.scale, 1))
	if exportOnly := p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly; exportOnly {
		r.closeMainRE(false)
		bgraPSOs := psos
		if p.SpanCount > 0 && r.pixelFmt != mtlPixelFormatBGRA8Unorm {
			var err error
			if bgraPSOs, err = r.dev.ensurePSOSet(mtlPixelFormatBGRA8Unorm, 0); err != nil {
				return
			}
		}
		sre := r.beginSimplePass(cmd, ert.tex, ert.w, ert.h, mtlLoadActionClear)
		if p.SpanCount > 0 {
			if r.waitBlit && r.blitFence != 0 {
				msg2(sre, selWaitForFenceBeforeStages, uintptr(r.blitFence), uintptr(mtlRenderStageFragment))
			}
			if r.waitCompute {
				msg2(sre, selWaitForFenceBeforeStages, uintptr(r.computeFence), uintptr(mtlRenderStageVertex|mtlRenderStageFragment))
			}
			r.bindAllMainResources(sre, slot)
			r.binds.uni = frameUniformsGPU{ItemCount: uint32(len(sc.Items)), SpanCount: uint32(len(sc.Spans)), VPW: vpW, VPH: vpH, Scale: scale, OriginX: float32(p.CopyROI.X), OriginY: float32(p.CopyROI.Y), TargetW: float32(ert.w) / scale, TargetH: float32(ert.h) / scale, BackdropCount: r.backdropCount}
			r.uniBound = false
			passCtx := activePassCtx{targetTex: ert.tex, w: ert.w, h: ert.h, validW: ert.w, validH: ert.h, pixelFmt: mtlPixelFormatBGRA8Unorm, isMain: false}
			var backdropPSO id
			if r.backdropCount > 0 {
				backdropPSO = r.dev.corePSO(bgraPSOs, corePSOBackdropNoDepth)
			}
			sre = r.encodeSpanRange(cmd, passCtx, sre, sc, useCPU, p, slot, bgraPSOs, bgraPSOs.unifiedNoDepth, 0, backdropPSO, 1, 0, nil, stats, res)
		}
		msg0(sre, selEndEncoding)
		r.pendingExportIDs = append(r.pendingExportIDs, td.ExportID)
		return
	}
	srcTex := targetTex
	srcX := int(math.Floor(p.CopyROI.X * float64(scale)))
	srcY := int(math.Floor(p.CopyROI.Y * float64(scale)))
	srcValidW, srcValidH := r.width, r.height
	needMain := true
	if p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		secDesc := plan.Targets[p.SecondaryTargetIdx]
		if secDesc.Storage == gpu.RDGStorageTBDRMemoryless {
			if ms := r.slotAt(p.SecondaryTargetIdx, 0); ms > 0 && int(ms-1) < len(r.memColorTex) && r.memColorTex[ms-1] != 0 {
				srcTex = r.memColorTex[ms-1]
			}
		} else if bt := r.blurTargetAt(p.SecondaryTargetIdx, r.curFrameSeq); bt != nil {
			srcTex = bt.tex
			srcX = int(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(scale)))
			srcY = int(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(scale)))
			srcValidW, srcValidH, needMain = bt.validW, bt.validH, false
		} else if crt := r.cacheTargetAt(plan, p.SecondaryTargetIdx); crt != nil {
			srcTex = crt.tex.tex
			srcX = int(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(scale)))
			srcY = int(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(scale)))
			srcValidW, srcValidH, needMain = crt.tex.validW, crt.tex.validH, false
		} else if secDesc.Storage == gpu.RDGStoragePerGroup {
			if pgt := r.perGroupRTs[p.SecondaryTargetIdx]; pgt != nil && pgt.tex != 0 && pgt.frameSeq == r.curFrameSeq {
				srcTex = pgt.tex
				srcX = int(math.Floor((p.CopyROI.X - secDesc.ROI.X) * float64(scale)))
				srcY = int(math.Floor((p.CopyROI.Y - secDesc.ROI.Y) * float64(scale)))
				srcValidW, srcValidH, needMain = pgt.validW, pgt.validH, false
			}
		} else if secDesc.Storage == gpu.RDGStorageScratchAtlas && secDesc.HasDraws && r.scratchCleared && r.scratchTex.tex != 0 {
			srcTex = r.scratchTex.tex
			srcX = int(math.Floor(secDesc.TempSlotRect.X)) + int(math.Floor((p.CopyROI.X-secDesc.ROI.X)*float64(scale)))
			srcY = int(math.Floor(secDesc.TempSlotRect.Y)) + int(math.Floor((p.CopyROI.Y-secDesc.ROI.Y)*float64(scale)))
			srcValidW, srcValidH, needMain = r.scratchTex.w, r.scratchTex.h, false
		}
	}
	if needMain {
		r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, dirtyPx, vpW, vpH, partialDirty, stats)
	}
	r.closeMainRE(true)
	r.blitTextureCopyValid(cmd, srcTex, ert.tex, srcX, srcY, ert.w, ert.h, srcValidW, srcValidH, r.dev.corePSO(psos, corePSOBlitBGRA8), stats)
	r.pendingExportIDs = append(r.pendingExportIDs, td.ExportID)
}
func (r *Renderer) encodeLayerOp(cmd, targetTex id, tbdrAtts, tbdrTier int, dLoad uint64, clearPSO id, p *gpu.RDGPass, sc *scene.GPUScene, plan *gpu.RDGPlan, slot *frameSlot, psos *corePSOs, vpW, vpH float32, partialDirty bool, dirtyPx []image.Rectangle, stats *gpu.FrameStats) {
	alpha, cf, isMask := float32(1), [4]float32{}, false
	if p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) {
		op := sc.LayerOps[p.LayerOpIdx]
		alpha, cf, isMask = op.Opacity, op.ColorFilter, op.Kind == scene.LayerOpMaskBegin
		if !(alpha >= 0) {
			alpha = 0
		} else if alpha > 1 {
			alpha = 1
		}
	}
	scale := posOr(sc.Scale, max(r.scale, 1))
	mainVPW, mainVPH := float32(r.width)/scale, float32(r.height)/scale
	if p.Kind == gpu.RDGPassLayerPush && tbdrTier >= 0 {
		re := r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, nil, vpW, vpH, false, stats)
		r.curLayerDepth++
		ds := uint32(min(r.curLayerDepth, 4))
		if p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.targetSlots) {
			r.targetSlots[p.TargetIdx] = uint8(ds)
		}
		r.binds.gop = groupOpUniformsGPU{Rect: [4]float32{float32(p.CopyROI.X), float32(p.CopyROI.Y), float32(p.CopyROI.W), float32(p.CopyROI.H)}, VPW: mainVPW, VPH: mainVPH, DstSlot: ds}
		r.drawLayerQuad(re, r.dev.tbdrPSO(psos, tbdrTier, tbdrPSOPush, int(ds)), false, stats)
		return
	}
	if p.Kind == gpu.RDGPassLayerPop && r.curLayerDepth > 0 {
		r.curLayerDepth--
	}
	if isMask || (p.Kind != gpu.RDGPassScratchGroup && tbdrTier < 0) {
		return
	}
	ds := uint32(0)
	dstVpW, dstVpH := mainVPW, mainVPH
	if p.DstTargetIdx >= 0 && int(p.DstTargetIdx) < len(plan.Targets) {
		dt := plan.Targets[p.DstTargetIdx]
		if dt.Memoryless {
			ds = r.slotAt(p.DstTargetIdx, uint32(min(r.curLayerDepth, 4)))
		}
	}
	r.binds.gop = groupOpUniformsGPU{
		[4]float32{float32(p.CopyROI.X), float32(p.CopyROI.Y), float32(p.CopyROI.W), float32(p.CopyROI.H)},
		[4]float32{float32(p.AtlasSlotRect.X), float32(p.AtlasSlotRect.Y), float32(p.AtlasSlotRect.W), float32(p.AtlasSlotRect.H)},
		[4]float32{float32(p.MaskSlotRect.X), float32(p.MaskSlotRect.Y), float32(p.MaskSlotRect.W), float32(p.MaskSlotRect.H)},
		cf, dstVpW, dstVpH, alpha, uint32(p.Blend), uint32(p.Mask), ds, 0, 0, 0, 0, 0, 0,
	}
	if p.Kind == gpu.RDGPassScratchGroup {
		zeroTex := r.store.ensureZeroTex()
		var srcTex id
		var srcTD gpu.RDGTargetDesc
		hasSrcTD := p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets)
		if hasSrcTD {
			srcTD = plan.Targets[p.TargetIdx]
		}
		if bt := r.blurTargetAt(p.TargetIdx, r.curFrameSeq); bt != nil {
			srcTex = bt.tex
			r.binds.gop.AtlasRect = [4]float32{0, 0, float32(bt.validW), float32(bt.validH)}
			r.binds.gop.ScratchW, r.binds.gop.ScratchH = float32(bt.w), float32(bt.h)
		} else if crt := r.cacheTargetAt(plan, p.TargetIdx); crt != nil {
			srcTex = crt.tex.tex
			r.binds.gop.AtlasRect = [4]float32{0, 0, float32(crt.tex.validW), float32(crt.tex.validH)}
			r.binds.gop.ScratchW, r.binds.gop.ScratchH = float32(crt.tex.w), float32(crt.tex.h)
		} else if hasSrcTD && srcTD.Storage == gpu.RDGStoragePerGroup {
			if pgt := r.perGroupRTs[p.TargetIdx]; pgt != nil && pgt.tex != 0 && pgt.frameSeq == r.curFrameSeq {
				srcTex = pgt.tex
				r.binds.gop.AtlasRect = [4]float32{0, 0, float32(pgt.validW), float32(pgt.validH)}
				r.binds.gop.ScratchW, r.binds.gop.ScratchH = float32(pgt.w), float32(pgt.h)
			} else {
				srcTex = zeroTex
				r.binds.gop.AtlasRect = [4]float32{0, 0, 1, 1}
				r.binds.gop.ScratchW, r.binds.gop.ScratchH = 1, 1
			}
		} else if hasSrcTD && srcTD.Storage == gpu.RDGStorageScratchAtlas && srcTD.HasDraws && r.scratchCleared && r.scratchTex.tex != 0 {
			srcTex = r.scratchTex.tex
			r.binds.gop.ScratchW, r.binds.gop.ScratchH = float32(r.scratchTex.w), float32(r.scratchTex.h)
		} else {
			srcTex = zeroTex
			r.binds.gop.AtlasRect = [4]float32{0, 0, 1, 1}
			r.binds.gop.ScratchW, r.binds.gop.ScratchH = 1, 1
		}
		maskTex := zeroTex
		if p.Mask != scene.MaskNone && p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
			mtd := plan.Targets[p.SecondaryTargetIdx]
			if mtd.Storage == gpu.RDGStoragePerGroup {
				if mgt := r.perGroupRTs[p.SecondaryTargetIdx]; mgt != nil && mgt.tex != 0 && mgt.frameSeq == r.curFrameSeq {
					maskTex = mgt.tex
					r.binds.gop.MaskRect = [4]float32{0, 0, float32(mgt.validW), float32(mgt.validH)}
				} else {
					r.binds.gop.MaskRect = [4]float32{0, 0, 1, 1}
				}
			} else if mtd.Storage == gpu.RDGStorageCache {
				if mct := r.cacheTargetAt(plan, p.SecondaryTargetIdx); mct != nil {
					maskTex = mct.tex.tex
					r.binds.gop.MaskRect = [4]float32{0, 0, float32(mct.tex.validW), float32(mct.tex.validH)}
				} else {
					r.binds.gop.MaskRect = [4]float32{0, 0, 1, 1}
				}
			} else if mtd.Storage == gpu.RDGStorageScratchAtlas && mtd.HasDraws && r.scratchCleared && r.scratchTex.tex != 0 {
				maskTex = r.scratchTex.tex
			} else {
				r.binds.gop.MaskRect = [4]float32{0, 0, 1, 1}
			}
		}
		// Composite into non-memoryless offscreen parent target (per-group RT or shared scratchTex).
		if p.DstTargetIdx >= 0 && int(p.DstTargetIdx) < len(plan.Targets) && !plan.Targets[p.DstTargetIdx].Memoryless {
			if (p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx]) ||
				(int(p.DstTargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.DstTargetIdx]) {
				return
			}
			r.closeMainRE(true)
			dt := plan.Targets[p.DstTargetIdx]
			parentSc := dt.Storage == gpu.RDGStoragePerGroup || dt.Storage == gpu.RDGStorageCache
			parentROI := dt.ROI
			var dstTex id
			var dstW, dstH int
			var loadAct uint64
			var clipSR geom.RectF
			if parentSc {
				pw, ph := max(int(dt.Width), 1), max(int(dt.Height), 1)
				var dstPgt *transientTex
				if dt.Storage == gpu.RDGStorageCache {
					if r.cacheRTs == nil {
						r.cacheRTs = make(map[uint64]*cachedMetalRT, 8)
					}
					crt := r.cacheRTs[dt.CacheKey]
					if crt == nil {
						crt = &cachedMetalRT{}
						r.cacheRTs[dt.CacheKey] = crt
					}
					crt.gen, crt.scale, crt.lastUsed = dt.CacheGen, scale, r.curFrameSeq
					dstPgt = &crt.tex
				} else {
					dstPgt = r.perGroupRTs[p.DstTargetIdx]
					if dstPgt == nil {
						dstPgt = &transientTex{}
						r.perGroupRTs[p.DstTargetIdx] = dstPgt
					}
				}
				var realloc bool
				dstTex, realloc = r.ensureTransientTex(dstPgt, pw, ph, r.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
				loadAct = [2]uint64{mtlLoadActionLoad, mtlLoadActionClear}[bool2Int(realloc || dstPgt.frameSeq != r.curFrameSeq)]
				dstPgt.validW, dstPgt.validH, dstPgt.frameSeq = pw, ph, r.curFrameSeq
				dstW, dstH = dstPgt.w, dstPgt.h
				r.binds.gop.VPW, r.binds.gop.VPH = float32(dstW)/scale, float32(dstH)/scale
				r.binds.gop.Rect = [4]float32{float32(p.CopyROI.X - parentROI.X), float32(p.CopyROI.Y - parentROI.Y), float32(p.CopyROI.W), float32(p.CopyROI.H)}
			} else {
				dstTex, loadAct = r.ensureScratchTex(plan)
				dstW, dstH, clipSR = r.scratchTex.w, r.scratchTex.h, dt.TempSlotRect
				r.binds.gop.VPW, r.binds.gop.VPH = float32(dstW)/scale, float32(dstH)/scale
				r.binds.gop.Rect = [4]float32{float32(p.CopyROI.X - parentROI.X + clipSR.X/float64(scale)), float32(p.CopyROI.Y - parentROI.Y + clipSR.Y/float64(scale)), float32(p.CopyROI.W), float32(p.CopyROI.H)}
			}
			if dstTex != 0 && srcTex != 0 {
				var dstCopy id
				if !r.dev.supportsFramebufferFetch || srcTex == dstTex || maskTex == dstTex {
					dstCopy, _ = r.ensureTransientTex(&r.dstCopyTex, dstW, dstH, r.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
					if loadAct == mtlLoadActionClear {
						msg0(r.beginSimplePass(cmd, dstCopy, dstW, dstH, mtlLoadActionClear), selEndEncoding)
					} else {
						r.blitTextureCopy(cmd, dstTex, dstCopy, 0, 0, dstW, dstH, r.dev.corePSO(psos, corePSOBlitFmt), stats)
					}
					if srcTex == dstTex {
						srcTex = dstCopy
					}
					if maskTex == dstTex {
						maskTex = dstCopy
					}
				}
				sre := r.beginSimplePass(cmd, dstTex, dstW, dstH, loadAct)
				r.waitFences(sre, mtlRenderStageFragment)
				if clipSR.W > 0 && clipSR.H > 0 {
					setScissorBounds(sre, max(int(math.Floor(clipSR.X)), 0), max(int(math.Floor(clipSR.Y)), 0), min(int(math.Ceil(clipSR.X+clipSR.W)), dstW), min(int(math.Ceil(clipSR.Y+clipSR.H)), dstH))
				}
				popPSO := r.dev.corePSO(psos, corePSOScratchPopNoDepth)
				if !r.dev.supportsFramebufferFetch && dstCopy != 0 {
					popPSO = r.dev.corePSO(psos, corePSOScratchPopNoFBFNoDepth)
				} else {
					dstCopy = 0
				}
				r.drawScratchPop(sre, srcTex, maskTex, dstCopy, popPSO, stats)
				msg2(sre, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
				r.waitRenderFence = true
				msg0(sre, selEndEncoding)
			}
			return
		}
		// Composite into mainFB (or TBDR attachment): strictly when dst == mainFB (ds == 0),
		// skip pops disjoint from dirtyPx and scissor overlapping pops to dirtyPx (METAL-04).
		var popPx image.Rectangle
		clipToDirty := partialDirty && ds == 0 && len(dirtyPx) > 0
		if clipToDirty {
			if p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.targetSkipped) && r.targetSkipped[p.TargetIdx] {
				return
			}
			popPx = image.Rect(
				max(int(math.Floor(p.CopyROI.X*float64(scale))), 0),
				max(int(math.Floor(p.CopyROI.Y*float64(scale))), 0),
				min(int(math.Ceil((p.CopyROI.X+p.CopyROI.W)*float64(scale))), r.width),
				min(int(math.Ceil((p.CopyROI.Y+p.CopyROI.H)*float64(scale))), r.height),
			)
			overlaps := false
			if !popPx.Empty() {
				for _, rc := range dirtyPx {
					if !popPx.Intersect(rc).Empty() {
						overlaps = true
						break
					}
				}
			}
			if !overlaps {
				return
			}
		}
		var dstCopy id
		if !r.dev.supportsFramebufferFetch && tbdrTier < 0 {
			r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, dirtyPx, vpW, vpH, partialDirty, stats)
			r.closeMainRE(true)
			dstCopy, _ = r.ensureTransientTex(&r.dstCopyTex, r.width, r.height, r.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
			r.blitTextureCopy(cmd, targetTex, dstCopy, 0, 0, r.width, r.height, r.dev.corePSO(psos, corePSOBlitFmt), stats)
		}
		re := r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, dirtyPx, vpW, vpH, partialDirty, stats)
		if r.waitCompute {
			msg2(re, selWaitForFenceBeforeStages, uintptr(r.computeFence), uintptr(mtlRenderStageFragment))
			r.waitCompute = false
		}
		if srcTex != 0 {
			var popPSO id
			if tbdrTier >= 0 {
				popPSO, dstCopy = r.dev.tbdrPSO(psos, tbdrTier, tbdrPSOScratchPop, int(ds)), 0
			} else if !r.dev.supportsFramebufferFetch && dstCopy != 0 {
				popPSO = r.dev.corePSO(psos, [2]corePSOKind{corePSOScratchPopNoFBFNoDepth, corePSOScratchPopNoFBF}[bool2Int(dLoad != 0)])
			} else {
				popPSO, dstCopy = r.dev.corePSO(psos, [2]corePSOKind{corePSOScratchPopNoDepth, corePSOScratchPop}[bool2Int(dLoad != 0)]), 0
			}
			if clipToDirty {
				for _, rc := range dirtyPx {
					if sub := popPx.Intersect(rc); !sub.Empty() {
						setScissorBounds(re, sub.Min.X, sub.Min.Y, sub.Max.X, sub.Max.Y)
						r.drawScratchPop(re, srcTex, maskTex, dstCopy, popPSO, stats)
					}
				}
				setScissorBounds(re, 0, 0, r.width, r.height)
			} else {
				r.drawScratchPop(re, srcTex, maskTex, dstCopy, popPSO, stats)
			}
		}
	} else {
		re := r.ensureMainRE(cmd, targetTex, slot, tbdrAtts, clearPSO, dLoad, sc, nil, vpW, vpH, false, stats)
		r.binds.gop.DstSlot, r.binds.gop.SrcSlot = ds, r.slotAt(p.TargetIdx, uint32(min(r.curLayerDepth+1, 4)))
		if p.Mask != scene.MaskNone {
			r.binds.gop.MaskSlot = r.slotAt(p.SecondaryTargetIdx, 0)
		}
		r.drawLayerQuad(re, r.dev.tbdrPSO(psos, tbdrTier, tbdrPSOPop, int(ds)), true, stats)
	}
}
func posOr(v, fb float32) float32 {
	if v > 0 {
		return v
	}
	return fb
}
func (r *Renderer) slotAt(idx int32, fb uint32) uint32 {
	if idx >= 0 && int(idx) < len(r.targetSlots) && r.targetSlots[idx] != 0 {
		return uint32(r.targetSlots[idx])
	}
	return fb
}
func (r *Renderer) drawLayerQuad(re, pso id, fragBytes bool, stats *gpu.FrameStats) {
	msg1(re, selSetDepthStencilState, uintptr(r.dev.dssDisabled))
	msg1(re, selSetRenderPipelineState, uintptr(pso))
	msg3(re, selSetVertexBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.gop)), unsafe.Sizeof(r.binds.gop), 15)
	if fragBytes {
		msg3(re, selSetFragmentBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.gop)), unsafe.Sizeof(r.binds.gop), 15)
	}
	msg5(re, selDrawPrimitivesInstanced, uintptr(mtlPrimitiveTypeTriangleStrip), 0, 4, 1, 0)
	stats.Draws++
}
func uploadRanges[T any](b *umaBuffer, s []T, rgs []scene.PoolRange) (bytes uint64) {
	for _, rg := range rgs {
		bytes += uploadRange(b, s, rg)
	}
	return bytes
}
func uploadTrackedPool[T any](d id, rs *residencySet, ps *gpu.PoolSync, st *gpu.PoolSlotState, sc *scene.GPUScene, k gpu.PoolSyncKind, b *umaBuffer, s []T) uint64 {
	var z T
	bufReset := len(s) > 0 && (b.buf == 0 || b.volatile || b.ptr == nil || b.capBytes < uint64(len(s))*uint64(unsafe.Sizeof(z)))
	if full, rgs := ps.Plan(st, sc, k, bufReset); full {
		return uploadSlice(d, rs, b, s)
	} else {
		return uploadRanges(b, s, rgs)
	}
}
func patchItemsAndBounds(slot *frameSlot, sc *scene.GPUScene, patchSlots []uint32) (uploaded uint64) {
	for _, idx := range patchSlots {
		if i := int(idx); i < len(sc.Items) && slot.items.ptr != nil {
			unsafe.Slice((*scene.Item)(slot.items.ptr), len(sc.Items))[i] = sc.Items[i]
			uploaded += uint64(unsafe.Sizeof(scene.Item{}))
		}
		if i := int(idx); i < len(sc.Bounds) && slot.bounds.ptr != nil {
			unsafe.Slice((*scene.CullBounds)(slot.bounds.ptr), len(sc.Bounds))[i] = sc.Bounds[i]
			uploaded += uint64(unsafe.Sizeof(scene.CullBounds{}))
		}
	}
	return uploaded
}
func (r *Renderer) uploadSecondaryPools(d id, rs *residencySet, slot *frameSlot, sc *scene.GPUScene, plan gpu.SceneUploadPlan) (uploaded uint64) {
	if plan.BrushesFull {
		uploaded += uploadSlice(d, rs, &slot.brushes, sc.Brushes) + uploadSlice(d, rs, &slot.gradStops, sc.GradStops)
	}
	if plan.CurvesFull {
		uploaded += uploadSlice(d, rs, &slot.curveShapes, sc.CurveShapes) + uploadSlice(d, rs, &slot.curveSegs, sc.CurveSegs) + uploadSlice(d, rs, &slot.curveBands, sc.CurveBands) + uploadSlice(d, rs, &slot.curveIndices, sc.CurveIndices)
	} else {
		if plan.CurveShapesTail.Count > 0 {
			uploaded += uploadRange(&slot.curveShapes, sc.CurveShapes, plan.CurveShapesTail)
		}
		if plan.CurveSegsTail.Count > 0 {
			uploaded += uploadRange(&slot.curveSegs, sc.CurveSegs, plan.CurveSegsTail)
		}
		if plan.CurveBandsTail.Count > 0 {
			uploaded += uploadRange(&slot.curveBands, sc.CurveBands, plan.CurveBandsTail)
		}
		if plan.CurveIndicesTail.Count > 0 {
			uploaded += uploadRange(&slot.curveIndices, sc.CurveIndices, plan.CurveIndicesTail)
		}
	}
	if plan.MetricsFull {
		uploaded += uploadSlice(d, rs, &slot.glyphMetrics, sc.GlyphMetrics)
	} else if plan.MetricsTail.Count > 0 {
		uploaded += uploadRange(&slot.glyphMetrics, sc.GlyphMetrics, plan.MetricsTail)
	}
	return uploaded
}
func (r *Renderer) uploadScenePools(sc *scene.GPUScene, dirtyRects []geom.RectF, slot *frameSlot, seq uint64, stats *gpu.FrameStats) {
	d, rs := r.dev.mtlDev, r.resSet
	r.dirtyHost = gpu.PackDirtyRectsF32(r.dirtyHost, dirtyRects)
	bufFits := func(b *umaBuffer, n int, elemBytes uint64) bool {
		return n == 0 || (b.buf != 0 && !b.volatile && b.ptr != nil && uint64(n)*elemBytes <= b.capBytes)
	}
	curvesOK := bufFits(&slot.curveShapes, len(sc.CurveShapes), uint64(unsafe.Sizeof(scene.CurveShapeGPU{}))) && bufFits(&slot.curveSegs, len(sc.CurveSegs), uint64(unsafe.Sizeof(scene.CurveSegGPU{}))) && bufFits(&slot.curveBands, len(sc.CurveBands), uint64(unsafe.Sizeof(scene.CurveBandGPU{}))) && bufFits(&slot.curveIndices, len(sc.CurveIndices), 4)
	fits := gpu.SceneSlotFits{
		BaseOK:        bufFits(&slot.items, len(sc.Items), uint64(unsafe.Sizeof(scene.Item{}))) && bufFits(&slot.bounds, len(sc.Bounds), uint64(unsafe.Sizeof(scene.CullBounds{}))) && bufFits(&slot.glyphInsts, len(sc.Glyphs), uint64(unsafe.Sizeof(scene.GlyphInst{}))),
		BrushesOK:     bufFits(&slot.brushes, len(sc.Brushes), uint64(unsafe.Sizeof(scene.BrushGPU{}))) && bufFits(&slot.gradStops, len(sc.GradStops), uint64(unsafe.Sizeof(scene.GradientStopGPU{}))),
		CurvesOK:      curvesOK,
		CurvesTailOK:  curvesOK,
		MetricsOK:     bufFits(&slot.glyphMetrics, len(sc.GlyphMetrics), uint64(unsafe.Sizeof(scene.GlyphMetric{}))),
		MetricsPrevOK: bufFits(&slot.glyphMetrics, slot.upload.UploadedGlyphMetrics(), uint64(unsafe.Sizeof(scene.GlyphMetric{}))),
	}
	plan := r.sceneUpload.Plan(r.curSlot, maxInFlight, &slot.upload, sc, seq, fits)
	var uploaded uint64
	switch plan.Mode {
	case gpu.SceneUploadDelta:
		uploaded += uploadRanges(&slot.items, sc.Items, plan.ItemRanges) + uploadRanges(&slot.bounds, sc.Bounds, plan.BoundRanges) + uploadRanges(&slot.glyphInsts, sc.Glyphs, plan.GlyphRanges) + patchItemsAndBounds(slot, sc, plan.PatchSlots) +
			r.uploadSecondaryPools(d, rs, slot, sc, plan)
	case gpu.SceneUploadPatchOnly:
		uploaded += patchItemsAndBounds(slot, sc, plan.PatchSlots)
	default:
		uploaded += uploadSlice(d, rs, &slot.items, sc.Items) + uploadSlice(d, rs, &slot.bounds, sc.Bounds) + uploadSlice(d, rs, &slot.glyphInsts, sc.Glyphs) +
			r.uploadSecondaryPools(d, rs, slot, sc, plan)
	}
	uploaded += uploadTrackedPool(d, rs, &r.sceneUpload.Pools, &slot.upload.Pools, sc, gpu.PoolSyncTransforms, &slot.xforms, sc.Transforms) + uploadTrackedPool(d, rs, &r.sceneUpload.Pools, &slot.upload.Pools, sc, gpu.PoolSyncClips, &slot.clips, sc.Clips) + uploadTrackedPool(d, rs, &r.sceneUpload.Pools, &slot.upload.Pools, sc, gpu.PoolSyncParams, &slot.params, sc.Params) + uploadSlice(d, rs, &slot.dirtyRects, r.dirtyHost)
	r.sceneUpload.Commit(&slot.upload, sc, seq, plan.Mode)
	stats.UploadedBytes += uploaded
}
func (r *Renderer) prepareSpansAndCull(sc *scene.GPUScene, dirtyRects []geom.RectF, dirtyEmpty, useCPU bool, slot *frameSlot, nItems, nSpans uint32, vpW, vpH float32, stats *gpu.FrameStats, mats *gpu.MaterialRegistry) {
	d, rs := r.dev.mtlDev, r.resSet
	if useCPU {
		r.cpuCull.BuildWithDomains(sc, dirtyRects, dirtyEmpty, geom.RectF{W: float64(vpW), H: float64(vpH)}, r.spanCullSpecs, &r.drawList)
		uploadSlice(d, rs, &slot.visAllIds, r.drawList.DrawIndices)
		uploadSlice(d, rs, &slot.visOpqIds, r.drawList.OpaqueIndices)
		stats.Instances = uint32(len(r.drawList.DrawIndices))
		return
	}
	r.cullPlan.Build(sc, r.spanCullSpecs, mats)
	uploadSlice(d, rs, &slot.spans, r.cullPlan.Spans)
	uploadSlice(d, rs, &slot.chunks, r.cullPlan.Chunks)
	gpuSpans := max(uint32(len(r.cullPlan.Spans)), 1)
	nChunks, indBytes := max(uint32(len(r.cullPlan.Chunks)), 1), max(uint64(gpuSpans)*2*16, 64)
	slot.cullCounts.ensure(d, rs, uint64(nChunks)*8)
	slot.cullOffsets.ensure(d, rs, uint64(nChunks)*8)
	maxVisAll := max(uint64(len(sc.Items)), r.cullPlan.ItemSum) + uint64(len(sc.Glyphs))
	maxVisOpq := max(uint64(nItems), r.cullPlan.ItemSum)
	slot.visAllIds.ensure(d, rs, max(maxVisAll*4, 64))
	slot.visOpqIds.ensure(d, rs, max(maxVisOpq*4, 64))
	slot.indArgs.ensure(d, rs, indBytes)
	if slot.indArgs.ptr != nil {
		clear(unsafe.Slice((*byte)(slot.indArgs.ptr), indBytes))
	}
	stats.Instances = nItems
}
func dispatchCompute(ce, pso id, gridX, tgX uint64, uni *frameUniformsGPU, uniIdx uintptr, bufs [8]id, nBuf int, extraBuf id, extraIdx uintptr) {
	msg1(ce, selSetComputePipelineState, uintptr(pso))
	for i := range nBuf {
		msg3(ce, selSetComputeBufferOffsetAtIndex, uintptr(bufs[i]), 0, uintptr(i))
	}
	if extraBuf != 0 {
		msg3(ce, selSetComputeBufferOffsetAtIndex, uintptr(extraBuf), 0, extraIdx)
	}
	msg3(ce, selSetComputeBytesLengthAtIndex, uintptr(unsafe.Pointer(uni)), unsafe.Sizeof(*uni), uniIdx)
	dispatchThreadgroups(ce, mtlSize{gridX, 1, 1}, mtlSize{tgX, 1, 1})
}
func (r *Renderer) encodeComputeCull(cmd id, slot *frameSlot, nItems, nSpans, dirtyCount uint32, vpW, vpH, scale float32, sceneFlags uint32) {
	ce := msg0(cmd, selComputeCommandEncoder)
	if r.waitCompute {
		msg1(ce, selWaitForFence, uintptr(r.computeFence))
	}
	zb := r.zeroBuf.buf
	nChunks, gpuSpans := uint32(len(r.cullPlan.Chunks)), uint32(len(r.cullPlan.Spans))
	r.binds.uni = frameUniformsGPU{ItemCount: nItems, SpanCount: gpuSpans, VPW: vpW, VPH: vpH, Scale: scale, DirtyRectCount: dirtyCount, ChunkCount: nChunks, SceneFlags: sceneFlags}
	if !r.resSet.active() {
		if zb != 0 {
			msg2(ce, selUseResourceUsage, uintptr(zb), uintptr(mtlResourceUsageRead))
		}
		for _, b := range slot.allBufs() {
			if b.buf != 0 && !b.volatile {
				msg2(ce, selUseResourceUsage, uintptr(b.buf), uintptr(mtlResourceUsageReadWrite))
			}
		}
	}
	psoCull, psoCullSpans, psoCullScatter, err := r.dev.ensureCullPSOs()
	if err != nil {
		msg0(ce, selEndEncoding)
		return
	}
	gx := uint64(max(nChunks, 1))
	msg3(ce, selSetComputeBufferOffsetAtIndex, uintptr(liveBuf(&slot.params, zb)), 0, 8)
	msg3(ce, selSetComputeBufferOffsetAtIndex, uintptr(liveBuf(&slot.spans, zb)), 0, 9)
	dispatchCompute(ce, psoCull, gx, 64, &r.binds.uni, 6, [8]id{liveBuf(&slot.bounds, zb), liveBuf(&slot.xforms, zb), liveBuf(&slot.dirtyRects, zb), liveBuf(&slot.cullCounts, zb), liveBuf(&slot.items, zb), liveBuf(&slot.chunks, zb)}, 6, liveBuf(&slot.clips, zb), 7)
	dispatchCompute(ce, psoCullSpans, 1, 1, &r.binds.uni, 4, [8]id{liveBuf(&slot.cullCounts, zb), liveBuf(&slot.cullOffsets, zb), liveBuf(&slot.indArgs, zb), liveBuf(&slot.spans, zb)}, 4, 0, 0)
	msg3(ce, selSetComputeBufferOffsetAtIndex, uintptr(liveBuf(&slot.params, zb)), 0, 10)
	msg3(ce, selSetComputeBufferOffsetAtIndex, uintptr(liveBuf(&slot.spans, zb)), 0, 11)
	dispatchCompute(ce, psoCullScatter, gx, 64, &r.binds.uni, 8, [8]id{liveBuf(&slot.bounds, zb), liveBuf(&slot.xforms, zb), liveBuf(&slot.dirtyRects, zb), liveBuf(&slot.cullOffsets, zb), liveBuf(&slot.visAllIds, zb), liveBuf(&slot.visOpqIds, zb), liveBuf(&slot.items, zb), liveBuf(&slot.chunks, zb)}, 8, liveBuf(&slot.clips, zb), 9)
	msg1(ce, selUpdateFence, uintptr(r.computeFence))
	msg0(ce, selEndEncoding)
}
func (r *Renderer) blurTargetAt(idx int32, seq uint64) *transientTex {
	if idx < 0 || int(idx) >= len(r.blurTargetSlot) {
		return nil
	}
	s := r.blurTargetSlot[idx]
	if s <= 0 || int(s-1) >= len(r.blurPool) {
		return nil
	}
	bt := &r.blurPool[s-1]
	if bt.tex == 0 || bt.frameSeq != seq {
		return nil
	}
	return bt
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
func computeROIBlurPlan(srcW, srcH int32, radPx float32, progDir [2]float32) (dstW, dstH int32, numPasses int, sigmaScaleXY [2]float32) {
	radPx = max(radPx, 0)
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
	return dstW, dstH, numPasses, sigmaScaleXY
}
func (r *Renderer) dispatchBlur(ce, srcTex, dstTex id, ox, oy, srcW, srcH, dstW, dstH int32, radPx float32, sigmaScaleXY [2]float32, copyROI, layerBounds [4]float32, progDir [2]float32, progStartFrac float32) {
	if !r.resSet.active() {
		msg2(ce, selUseResourceUsage, uintptr(srcTex), uintptr(mtlResourceUsageRead))
		msg2(ce, selUseResourceUsage, uintptr(dstTex), uintptr(mtlResourceUsageReadWrite))
	}
	msg2(ce, selSetComputeTextureAtIndex, uintptr(srcTex), 0)
	msg2(ce, selSetComputeTextureAtIndex, uintptr(dstTex), 1)
	r.binds.bp = blurParamsGPU{[2]int32{ox, oy}, [2]int32{srcW, srcH}, [2]int32{dstW, dstH}, radPx, progStartFrac, copyROI, layerBounds, progDir, sigmaScaleXY}
	msg3(ce, selSetComputeBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.bp)), unsafe.Sizeof(r.binds.bp), 0)
	dispatchThreadgroups(ce, mtlSize{(uint64(dstW) + 15) / 16, (uint64(dstH) + 15) / 16, 1}, mtlSize{16, 16, 1})
}
func (r *Renderer) encodeROIBlur(ce, targetTex id, sc *scene.GPUScene, plan *gpu.RDGPlan, passIdx int, slot *frameSlot, td gpu.RDGTargetDesc, p *gpu.RDGPass, scale float32, stats *gpu.FrameStats) {
	roi, lb := p.CopyROI, p.LayerBounds
	if roi.W <= 0 || roi.H <= 0 {
		roi = td.TempSlotRect
	}
	if lb.W <= 0 || lb.H <= 0 {
		lb = roi
	}
	srcTex := targetTex
	isBackdrop := isBackdropBlurPass(sc, plan, passIdx)
	isPopBlur := !isBackdrop
	ox, oy, srcW, srcH := int32(math.Floor(roi.X*float64(scale))), int32(math.Floor(roi.Y*float64(scale))), max(int32(td.Width), 1), max(int32(td.Height), 1)
	if isBackdrop && p.SecondaryTargetIdx < 0 {
		roi = geom.RectF{
			X: float64(ox) / float64(scale),
			Y: float64(oy) / float64(scale),
			W: float64(srcW) / float64(scale),
			H: float64(srcH) / float64(scale),
		}
	}
	if p.SecondaryTargetIdx >= 0 && int(p.SecondaryTargetIdx) < len(plan.Targets) {
		secDesc := plan.Targets[p.SecondaryTargetIdx]
		resolved := false
		clampNestedBackdrop := func(tex id, parOx, parOy, parW, parH int32) {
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
			roi = geom.RectF{
				X: secDesc.ROI.X + float64(cx0)/float64(scale),
				Y: secDesc.ROI.Y + float64(cy0)/float64(scale),
				W: float64(cx1-cx0) / float64(scale),
				H: float64(cy1-cy0) / float64(scale),
			}
			srcTex, ox, oy, srcW, srcH, resolved = tex, parOx+cx0, parOy+cy0, cx1-cx0, cy1-cy0, true
		}
		if b2 := r.blurTargetAt(p.SecondaryTargetIdx, r.curFrameSeq); b2 != nil {
			clampNestedBackdrop(b2.tex, 0, 0, max(int32(b2.validW), 1), max(int32(b2.validH), 1))
		} else if secDesc.Storage == gpu.RDGStorageTBDRMemoryless {
			if ms := r.slotAt(p.SecondaryTargetIdx, 0); ms > 0 && int(ms-1) < len(r.memColorTex) && r.memColorTex[ms-1] != 0 {
				srcTex, resolved = r.memColorTex[ms-1], true
				if isBackdrop {
					roi = geom.RectF{
						X: float64(ox) / float64(scale),
						Y: float64(oy) / float64(scale),
						W: float64(srcW) / float64(scale),
						H: float64(srcH) / float64(scale),
					}
				}
			}
		} else if secDesc.Storage == gpu.RDGStorageCache {
			if crt := r.cacheTargetAt(plan, p.SecondaryTargetIdx); crt != nil {
				clampNestedBackdrop(crt.tex.tex, 0, 0, max(int32(crt.tex.validW), 1), max(int32(crt.tex.validH), 1))
			}
		} else if secDesc.Storage == gpu.RDGStoragePerGroup {
			if pgt := r.perGroupRTs[p.SecondaryTargetIdx]; pgt != nil && pgt.tex != 0 && pgt.frameSeq == r.curFrameSeq {
				clampNestedBackdrop(pgt.tex, 0, 0, max(int32(pgt.validW), 1), max(int32(pgt.validH), 1))
			}
		} else if secDesc.Storage == gpu.RDGStorageScratchAtlas && secDesc.HasDraws && r.scratchCleared && r.scratchTex.tex != 0 {
			clampNestedBackdrop(r.scratchTex.tex, int32(math.Floor(secDesc.TempSlotRect.X)), int32(math.Floor(secDesc.TempSlotRect.Y)), max(int32(math.Ceil(secDesc.TempSlotRect.W)), 1), max(int32(math.Ceil(secDesc.TempSlotRect.H)), 1))
		}
		if !resolved {
			if isPopBlur {
				return
			}
			srcTex, ox, oy, srcW, srcH = r.store.ensureZeroTex(), 0, 0, 1, 1
		}
	}
	blurSlot := r.frameBlurIdx
	r.frameBlurIdx++
	if blurSlot >= len(r.blurPool) {
		r.blurPool = append(r.blurPool, transientTex{})
	}
	bt := &r.blurPool[blurSlot]
	radPx := max(p.BlurRadius*scale, 0)
	dstW, dstH, numPasses, sigmaScaleXY := computeROIBlurPlan(srcW, srcH, radPx, p.ProgDir)
	bTex, _ := r.ensureTransientTex(bt, int(dstW), int(dstH), mtlPixelFormatRGBA8Unorm, mtlTextureUsageShaderRead|mtlTextureUsageShaderWrite)
	bt.validW, bt.validH, bt.frameSeq = int(dstW), int(dstH), r.curFrameSeq
	if p.TargetIdx >= 0 && int(p.TargetIdx) < len(r.blurTargetSlot) {
		r.blurTargetSlot[p.TargetIdx] = int32(blurSlot + 1)
	}
	copyROI4, layerBounds4 := [4]float32{float32(roi.X), float32(roi.Y), float32(roi.W), float32(roi.H)}, [4]float32{float32(lb.X), float32(lb.Y), float32(lb.W), float32(lb.H)}
	r.dispatchBlur(ce, srcTex, bTex, ox, oy, srcW, srcH, dstW, dstH, radPx, sigmaScaleXY, copyROI4, layerBounds4, p.ProgDir, p.ProgStartFrac)
	for pass := 1; pass < numPasses; pass += 2 {
		pingTex, _ := r.ensureTransientTex(&r.blurPingTex, int(dstW), int(dstH), mtlPixelFormatRGBA8Unorm, mtlTextureUsageShaderRead|mtlTextureUsageShaderWrite)
		r.blurPingTex.frameSeq = r.curFrameSeq
		r.dispatchBlur(ce, bTex, pingTex, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, copyROI4, layerBounds4, p.ProgDir, p.ProgStartFrac)
		r.dispatchBlur(ce, pingTex, bTex, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, copyROI4, layerBounds4, p.ProgDir, p.ProgStartFrac)
	}
	if !isPopBlur && r.backdropCount < 7 {
		if r.nextTexIdx < maxBoundTextures {
			r.backdropCount++
			idx := r.nextTexIdx
			r.nextTexIdx++
			rid := bt.rid
			r.boundTexs[idx], r.boundTexRIDs[idx], r.boundTexW[idx], r.boundTexH[idx] = bTex, rid, uint32(bt.w), uint32(bt.h)
			r.binds.ftexs[texTableBoundOff+idx], r.binds.texTable[texTableBoundOff+idx] = uintptr(bTex), rid
			if slot.texTable.ptr != nil {
				unsafe.Slice((*uint64)(slot.texTable.ptr), texTableTotalSlots)[texTableBoundOff+idx] = rid
			}
			r.resSet.commit()
			r.texMetasHost[r.backdropCount] = texMetaGPU{TexIdx: uint32(idx), UVTexIdx: uint32(dstW), Pad: uint32(dstH), ROIRect: copyROI4}
			if slot.texMetas.ptr != nil {
				copy(unsafe.Slice((*texMetaGPU)(slot.texMetas.ptr), 64), r.texMetasHost[:])
			}
		} else {
			stats.DroppedTextures++
			gpu.WarnBoundTexturesDropped(log, &r.boundTexWarn, 1, maxBoundTextures)
		}
	}
}
func (r *Renderer) addWaitEvent(evt id, val uint64) {
	if evt == 0 || val == 0 {
		return
	}
	for i := range r.waitEvents {
		if r.waitEvents[i].evt == evt {
			if val > r.waitEvents[i].val {
				r.waitEvents[i].val = val
			}
			return
		}
	}
	r.waitEvents = append(r.waitEvents, waitEventRec{evt, val})
}
func (r *Renderer) resolveSceneTextures(sc *scene.GPUScene, res gpu.Resources, texTimeline, seq uint64, slot *frameSlot, mainNeedStore *bool, stats *gpu.FrameStats) {
	if sc.SnapGen != 0 && len(sc.CustomBindings) == 0 && sc.SceneFlags&(scene.SceneFlagHasImages|scene.SceneFlagHasCustom) == 0 {
		return
	}
	retireVal := uint64(0)
	if res.Textures != nil {
		retireVal = r.eventVal.Load() + 1
	}
	var slotMap []uint16
	ensureSlotMap := func() []uint16 {
		if slotMap == nil {
			slot.ensureTexSlotMap(r.dev.mtlDev, r.resSet)
			if slot.texSlotMap.ptr != nil {
				slotMap = unsafe.Slice((*uint16)(slot.texSlotMap.ptr), 65536)
			}
		}
		return slotMap
	}
	var dropped uint32
	for i := range sc.Items {
		kind, pidRaw, _ := scene.UnpackItemKind(sc.Items[i].Kind)
		if kind == scene.KindCustom {
			r.hasCustomItems = true
			matID, bindID := scene.ResolveCustomItem(sc, uint32(i))
			if res.Materials != nil {
				if me, ok := res.Materials.Get(matID); ok && me.Desc.ReadsBackdrop {
					*mainNeedStore = true
				}
			}
			if int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) {
				cb := sc.CustomBindings[bindID]
				if cb.Flags&scene.CustomBindBackdrop != 0 {
					*mainNeedStore = true
				}
				if res.Textures != nil {
					for _, tid := range cb.Tex {
						if tid != 0 {
							if ext, ok := r.store.ensureExternal(res.Textures, tid, seq); ok {
								r.addWaitEvent(ext.syncEvent, ext.syncValue)
								res.Textures.RetireOnTimeline(texTimeline, tid, retireVal)
							}
						}
					}
				}
			}
			continue
		}
		if kind != scene.KindImage {
			continue
		}
		sm := ensureSlotMap()
		if sm == nil || (res.Images == nil && res.Textures == nil) {
			continue
		}
		_, flags := scene.UnpackXFFlags(sc.Items[i].XFFlags)
		pid, isExt := uint16(pidRaw), flags&scene.FlagExternalTex != 0
		if pid == 0 {
			continue
		}
		packed := sm[pid]
		if (!isExt && packed&0xFF != 0) || (isExt && packed>>8 != 0) {
			continue
		}
		if r.nextMetaIdx >= 64 || r.nextTexIdx >= maxBoundTextures {
			dropped++
			continue
		}
		var tex, texUV, texV id
		var rid, ridUV, ridV uint64
		var tf uint32
		if !isExt {
			tex, rid = r.store.ensureImageRID(res.Images, pid, seq)
		} else if ext, ok := r.store.ensureExternal(res.Textures, pid, seq); ok {
			r.addWaitEvent(ext.syncEvent, ext.syncValue)
			res.Textures.RetireOnTimeline(texTimeline, pid, retireVal)
			tex, texUV, texV = ext.tex, ext.texUV, ext.texV
			rid, ridUV, ridV = ext.rid, ext.ridUV, ext.ridV
			csRange := [3]uint32{0, 1 << 3, 1 << 4}[min(int(ext.cs), 2)] | uint32(bool2Int(ext.rng == gpu.YCbCrRangeFull))<<5
			if ext.fmt == gpu.TexFormatNV12 && texUV != 0 {
				tf = (1 << 2) | csRange
			} else if ext.fmt == gpu.TexFormatI420 && texUV != 0 && texV != 0 {
				tf = (1 << 6) | csRange
			}
		}
		if tex == 0 {
			continue
		}
		needSlots := 1 + bool2Int(texUV != 0) + bool2Int(texV != 0)
		if r.nextTexIdx+needSlots > maxBoundTextures {
			dropped++
			continue
		}
		tIdx, mIdx, uvIdx, vIdx := r.nextTexIdx, r.nextMetaIdx, uint32(0), uint32(0)
		r.nextTexIdx, r.nextMetaIdx, r.boundTexs[tIdx], r.boundTexRIDs[tIdx] = tIdx+1, mIdx+1, tex, rid
		if texUV != 0 {
			uvIdx, r.boundTexs[r.nextTexIdx], r.boundTexRIDs[r.nextTexIdx] = uint32(r.nextTexIdx), texUV, ridUV
			r.nextTexIdx++
		}
		if texV != 0 {
			vIdx, r.boundTexs[r.nextTexIdx], r.boundTexRIDs[r.nextTexIdx] = uint32(r.nextTexIdx), texV, ridV
			r.nextTexIdx++
		}
		r.texMetasHost[mIdx] = texMetaGPU{TexIdx: uint32(tIdx), UVTexIdx: uvIdx, Flags: tf, Pad: vIdx}
		if packed == 0 {
			slot.texSlotClear = append(slot.texSlotClear, pid)
		}
		sm[pid] = [2]uint16{(packed & 0xFF00) | uint16(mIdx), (packed & 0x00FF) | (uint16(mIdx) << 8)}[bool2Int(isExt)]
	}
	if dropped > 0 {
		stats.DroppedTextures += dropped
		gpu.WarnBoundTexturesDropped(log, &r.boundTexWarn, dropped, maxBoundTextures)
	}
	if slot.texMetas.ptr != nil {
		copy(unsafe.Slice((*texMetaGPU)(slot.texMetas.ptr), 64), r.texMetasHost[:])
	}
}
func (r *Renderer) prepareAtlasBindings(slot *frameSlot, whiteTex id, wRID uint64, zeroTex id, zRID uint64) {
	for i := range maxTrackedAtlasPages {
		r.binds.ftexs[i], r.binds.texTable[i] = uintptr(whiteTex), wRID
		r.binds.ftexs[texTableShapeOff+i], r.binds.texTable[texTableShapeOff+i] = uintptr(whiteTex), wRID
		r.binds.ftexs[texTableColorOff+i], r.binds.texTable[texTableColorOff+i] = uintptr(zeroTex), zRID
		if mt, mrid := r.store.atlasTextureWithRID(scene.AtlasMask, uint16(i)); mt != 0 {
			r.binds.ftexs[i], r.binds.texTable[i] = uintptr(mt), mrid
		}
		if st, srid := r.store.atlasTextureWithRID(scene.AtlasShape, uint16(i)); st != 0 {
			r.binds.ftexs[texTableShapeOff+i], r.binds.texTable[texTableShapeOff+i] = uintptr(st), srid
		}
		if ct, crid := r.store.atlasTextureWithRID(scene.AtlasColor, uint16(i)); ct != 0 {
			r.binds.ftexs[texTableColorOff+i], r.binds.texTable[texTableColorOff+i] = uintptr(ct), crid
		}
	}
	for i, t := range r.boundTexs {
		r.binds.ftexs[texTableBoundOff+i], r.binds.texTable[texTableBoundOff+i] = uintptr(zeroTex), zRID
		if t != 0 {
			r.binds.ftexs[texTableBoundOff+i], r.binds.texTable[texTableBoundOff+i] = uintptr(t), r.boundTexRIDs[i]
		}
	}
	if slot.texTable.ptr != nil {
		copy(unsafe.Slice((*uint64)(slot.texTable.ptr), texTableTotalSlots), r.binds.texTable[:])
	}
}
func (r *Renderer) bindAllMainResources(enc id, slot *frameSlot) {
	zb := r.zeroBuf.buf
	r.binds.vbufs = [8]uintptr{uintptr(liveBuf(&slot.items, zb)), uintptr(liveBuf(&slot.xforms, zb)), uintptr(liveBuf(&slot.glyphInsts, zb)), uintptr(liveBuf(&slot.glyphMetrics, zb)), uintptr(liveBuf(&slot.curveShapes, zb)), uintptr(liveBuf(&slot.visAllIds, zb))}
	r.binds.voffs, r.binds.foffs = [8]uintptr{}, [8]uintptr{}
	r.binds.setVertexBuffers(enc, 0, 6)
	msg3(enc, selSetVertexBufferOffsetAtIndex, uintptr(liveBuf(&slot.params, zb)), 0, 7)
	msg3(enc, selSetVertexBufferOffsetAtIndex, uintptr(liveBuf(&slot.clips, zb)), 0, 8)
	r.binds.fbufs = [8]uintptr{uintptr(liveBuf(&slot.items, zb)), uintptr(liveBuf(&slot.xforms, zb)), uintptr(liveBuf(&slot.clips, zb)), uintptr(liveBuf(&slot.params, zb)), uintptr(liveBuf(&slot.glyphInsts, zb)), uintptr(liveBuf(&slot.glyphMetrics, zb)), uintptr(liveBuf(&slot.curveShapes, zb)), uintptr(liveBuf(&slot.curveSegs, zb))}
	r.binds.setFragmentBuffers(enc, 0, 8)
	r.binds.fbufs = [8]uintptr{uintptr(liveBuf(&slot.curveBands, zb)), uintptr(liveBuf(&slot.curveIndices, zb)), uintptr(liveBuf(&slot.brushes, zb)), uintptr(liveBuf(&slot.gradStops, zb)), uintptr(liveBuf(&slot.texSlotMap, zb)), uintptr(liveBuf(&slot.texMetas, zb))}
	r.binds.setFragmentBuffers(enc, 8, 6)
	msg3(enc, selSetFragmentBufferOffsetAtIndex, uintptr(liveBuf(&slot.texTable, zb)), 0, 16)
	if !r.resSet.active() {
		r.resSet.useRenderResource(enc, zb, mtlResourceUsageRead)
		for _, b := range slot.allBufs() {
			if b.buf != 0 && !b.volatile {
				r.resSet.useRenderResource(enc, b.buf, mtlResourceUsageRead)
			}
		}
		wt, zt := r.store.whiteTex, r.store.zeroTex
		r.resSet.useRenderResource(enc, wt, mtlResourceUsageRead)
		r.resSet.useRenderResource(enc, zt, mtlResourceUsageRead)
		for _, raw := range r.binds.ftexs {
			if t := id(raw); t != 0 && t != wt && t != zt {
				r.resSet.useRenderResource(enc, t, mtlResourceUsageRead)
			}
		}
	}
}
func (r *Renderer) bindSpanUniforms(enc id) {
	msg3(enc, selSetVertexBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.uni)), unsafe.Sizeof(r.binds.uni), 6)
	msg3(enc, selSetFragmentBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.uni)), unsafe.Sizeof(r.binds.uni), 14)
}
func setSpanState(enc, idxBuf, dss, pso id) {
	msg3(enc, selSetVertexBufferOffsetAtIndex, uintptr(idxBuf), 0, 5)
	msg1(enc, selSetDepthStencilState, uintptr(dss))
	msg1(enc, selSetRenderPipelineState, uintptr(pso))
}
func drawSpanPass(enc, indBuf id, useCPU bool, cnt, base uint32, indOff int, stats *gpu.FrameStats) {
	if useCPU {
		msg5(enc, selDrawPrimitivesInstanced, uintptr(mtlPrimitiveTypeTriangleStrip), 0, 4, uintptr(cnt), uintptr(base))
	} else {
		msg3(enc, selDrawPrimitivesIndirect, uintptr(mtlPrimitiveTypeTriangleStrip), uintptr(indBuf), uintptr(indOff))
	}
	stats.Draws++
}
func (r *Renderer) encodeSpanRange(cmd id, passCtx activePassCtx, enc id, sc *scene.GPUScene, useCPU bool, p *gpu.RDGPass, slot *frameSlot, psos *corePSOs, uniPSO, ezPSO, backdropPSO id, numAtts, activeAtt int, scissorRects []image.Rectangle, stats *gpu.FrameStats, res gpu.Resources) id {
	if !r.uniBound || r.lastUni != r.binds.uni {
		r.bindSpanUniforms(enc)
		r.uniBound, r.lastUni = true, r.binds.uni
	}
	startSpan, endSpan := int(p.SpanStart), int(p.SpanStart+p.SpanCount)
	if endSpan == startSpan && len(sc.Spans) == 0 && len(sc.Items) > 0 {
		endSpan = 1
	}
	splitCustom := r.hasCustomItems && res.Materials != nil
	splitBackdrop := r.backdropCount > 0 && backdropPSO != 0
	curEnc := enc
	drawOne := func(activeRc *image.Rectangle) {
		dsPassB := r.dev.dssDisabled
		for s := endSpan - 1; ezPSO != 0 && s >= startSpan; s-- {
			var cnt, base uint32
			if s == endSpan-1 {
				dsPassB = r.dev.dssPassBTestLE
				setSpanState(curEnc, liveBuf(&slot.visOpqIds, r.zeroBuf.buf), r.dev.dssPassAWriteLess, ezPSO)
			}
			if (s < len(sc.Spans) && !sc.Spans[s].DepthBiasPassA) || (useCPU && (s >= len(r.drawList.Spans) || r.drawList.Spans[s].OpaqueCount == 0)) {
				continue
			}
			if useCPU {
				cnt, base = r.drawList.Spans[s].OpaqueCount, r.drawList.Spans[s].OpaqueStart
				drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, cnt, base, 0, stats)
				continue
			}
			gsStart, gsEnd := r.cullPlan.SpanRange(s)
			for gs := gsEnd - 1; gs >= gsStart; gs-- {
				if r.cullPlan.Info[gs].Kind != gpu.CullSpanUnified {
					continue
				}
				drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), false, 0, 0, (gs*2+1)*16, stats)
			}
		}
		setSpanState(curEnc, liveBuf(&slot.visAllIds, r.zeroBuf.buf), dsPassB, uniPSO)
		for s := startSpan; s < endSpan; s++ {
			var spFl uint8
			if s < len(r.spanSpecial) {
				spFl = r.spanSpecial[s]
			}
			if !useCPU {
				gsStart, gsEnd := r.cullPlan.SpanRange(s)
				for gs := gsStart; gs < gsEnd; gs++ {
					info := r.cullPlan.Info[gs]
					if info.Kind == gpu.CullSpanCustom {
						if !splitCustom {
							continue
						}
						curEnc = r.drawCustomSpan(cmd, passCtx, curEnc, sc, false, 0, 0, (gs*2)*16, r.cullPlan.Spans[gs].FirstItem, info.MatID, info.BindID, info.Backdrop, slot, psos, numAtts, activeAtt, ezPSO != 0, activeRc, stats, res)
						r.bindAllMainResources(curEnc, slot)
						r.bindSpanUniforms(curEnc)
						setSpanState(curEnc, liveBuf(&slot.visAllIds, r.zeroBuf.buf), dsPassB, uniPSO)
						continue
					}
					if splitBackdrop && spFl&spanFlagBackdrop != 0 {
						msg1(curEnc, selSetRenderPipelineState, uintptr(backdropPSO))
						drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), false, 0, 0, (gs*2)*16, stats)
						msg1(curEnc, selSetRenderPipelineState, uintptr(uniPSO))
						continue
					}
					drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), false, 0, 0, (gs*2)*16, stats)
				}
				continue
			}
			if s >= len(r.drawList.Spans) || r.drawList.Spans[s].DrawCount == 0 {
				continue
			}
			cnt, base := r.drawList.Spans[s].DrawCount, r.drawList.Spans[s].DrawStart
			needSplit := (splitCustom && (len(r.spanSpecial) == 0 || spFl&spanFlagCustom != 0)) ||
				(splitBackdrop && (len(r.spanSpecial) == 0 || spFl&spanFlagBackdrop != 0))
			if !needSplit {
				drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, cnt, base, (s*2)*16, stats)
				continue
			}
			if splitBackdrop && spFl == spanFlagBackdrop {
				msg1(curEnc, selSetRenderPipelineState, uintptr(backdropPSO))
				drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, cnt, base, (s*2)*16, stats)
				msg1(curEnc, selSetRenderPipelineState, uintptr(uniPSO))
				continue
			}
			// Split Pass B around KindCustom and KindBackdrop items to preserve exact painter's Z-order
			// while giving KindBackdrop true lerp (FBF / dual-source) matching Software (SW-03).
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
						drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, uint32(idx-batchStart), uint32(batchStart), 0, stats)
					}
					runEnd := gpu.CustomRunEnd(sc, res.Materials, r.drawList.DrawIndices, idx, end)
					matID, bindID := scene.ResolveCustomItem(sc, itemIdx)
					backdrop := gpu.CustomReadsBackdrop(sc, res.Materials, matID, bindID)
					curEnc = r.drawCustomSpan(cmd, passCtx, curEnc, sc, true, uint32(idx), uint32(runEnd-idx), 0, itemIdx, matID, bindID, backdrop, slot, psos, numAtts, activeAtt, ezPSO != 0, activeRc, stats, res)
					r.bindAllMainResources(curEnc, slot)
					r.bindSpanUniforms(curEnc)
					setSpanState(curEnc, liveBuf(&slot.visAllIds, r.zeroBuf.buf), dsPassB, uniPSO)
					idx = runEnd - 1
					batchStart = runEnd
				} else if kind == scene.KindBackdrop && splitBackdrop {
					if idx > batchStart {
						drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, uint32(idx-batchStart), uint32(batchStart), 0, stats)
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
					msg1(curEnc, selSetRenderPipelineState, uintptr(backdropPSO))
					drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, uint32(runEnd-idx), uint32(idx), 0, stats)
					msg1(curEnc, selSetRenderPipelineState, uintptr(uniPSO))
					idx = runEnd - 1
					batchStart = runEnd
				}
			}
			if end > batchStart {
				drawSpanPass(curEnc, liveBuf(&slot.indArgs, r.zeroBuf.buf), true, uint32(end-batchStart), uint32(batchStart), 0, stats)
			}
		}
	}
	if len(scissorRects) == 0 {
		drawOne(nil)
		return curEnc
	}
	for i := range scissorRects {
		rc := scissorRects[i]
		if !rc.Empty() {
			setScissorBounds(curEnc, rc.Min.X, rc.Min.Y, rc.Max.X, rc.Max.Y)
			drawOne(&rc)
		}
	}
	setScissorBounds(curEnc, 0, 0, passCtx.w, passCtx.h)
	return curEnc
}
func (r *Renderer) allocCustomBackSlot(w, h int, pf, usage uint64) *transientTex {
	w, h = max(w, 1), max(h, 1)
	idx := r.frameCustomBackIdx
	r.frameCustomBackIdx++
	if idx >= len(r.customBackPool) {
		r.customBackPool = append(r.customBackPool, transientTex{})
	}
	cb := &r.customBackPool[idx]
	if cb.tex == 0 || cb.w != w || cb.h != h || cb.fmt != pf || cb.usage != usage {
		r.store.retireObj(cb.tex)
		tex := createTexture2DWithSwizzle(r.dev.mtlDev, pf, w, h, mtlStorageModePrivate, usage, 0)
		r.resSet.add(tex)
		r.resSet.commit()
		*cb = transientTex{tex: tex, rid: texRID(tex), w: w, h: h, validW: w, validH: h, fmt: pf, usage: usage}
	}
	cb.validW, cb.validH, cb.frameSeq = w, h, r.curFrameSeq
	return cb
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
func (r *Renderer) findBackdropForItem(sr geom.RectF) (tex id, meta texMetaGPU, exact bool) {
	if r.backdropCount == 0 || sr.W <= 0 || sr.H <= 0 {
		return 0, texMetaGPU{}, false
	}
	for bi := int(min(r.backdropCount, 7)); bi >= 1; bi-- {
		tm := r.texMetasHost[bi]
		rr := tm.ROIRect
		if float64(rr[0]) <= sr.X+0.5 && float64(rr[1]) <= sr.Y+0.5 &&
			float64(rr[0]+rr[2]) >= sr.X+sr.W-0.5 && float64(rr[1]+rr[3]) >= sr.Y+sr.H-0.5 {
			t := r.boundTexs[tm.TexIdx]
			if t == 0 {
				continue
			}
			isExact := math.Abs(float64(rr[0])-sr.X) <= 0.5 && math.Abs(float64(rr[1])-sr.Y) <= 0.5 &&
				math.Abs(float64(rr[2])-sr.W) <= 0.5 && math.Abs(float64(rr[3])-sr.H) <= 0.5 &&
				r.boundTexW[tm.TexIdx] == tm.UVTexIdx && r.boundTexH[tm.TexIdx] == tm.Pad
			return t, tm, isExact
		}
	}
	return 0, texMetaGPU{}, false
}
func (r *Renderer) reopenPassAfterCustomCapture(cmd id, passCtx activePassCtx, sc *scene.GPUScene, activeRc *image.Rectangle) id {
	var newEnc id
	if passCtx.isMain {
		passDLoad := passCtx.dLoad
		if passDLoad != 0 && r.mainPassStore {
			passDLoad = mtlLoadActionLoad
		}
		newEnc = r.beginMainRenderPass(cmd, passCtx.targetTex, passCtx.w, passCtx.h, mtlLoadActionLoad, sc.ClearColor, passDLoad, passCtx.tbdrAtts)
		r.mainRE = newEnc
	} else {
		newEnc = r.beginSimplePass(cmd, passCtx.targetTex, passCtx.w, passCtx.h, mtlLoadActionLoad)
	}
	r.waitFences(newEnc, mtlRenderStageFragment)
	if activeRc != nil && !activeRc.Empty() {
		setScissorBounds(newEnc, activeRc.Min.X, activeRc.Min.Y, activeRc.Max.X, activeRc.Max.Y)
	}
	return newEnc
}
func (r *Renderer) captureCustomBackdrop(cmd id, passCtx activePassCtx, enc id, sc *scene.GPUScene, it scene.Item, blurDIP float32, activeAtt int, slot *frameSlot, psos *corePSOs, activeRc *image.Rectangle, stats *gpu.FrameStats) (newEnc, backTex id) {
	if (psos == nil || psos.colorFmt != passCtx.pixelFmt) && r.dev != nil {
		psos, _ = r.dev.ensurePSOSet(passCtx.pixelFmt, passCtx.tbdrAtts)
	}
	scale := r.binds.uni.Scale
	if scale <= 0 {
		scale = 1
	}
	sr := customItemScreenRect(sc, it)
	bx := int(math.Floor((sr.X - float64(r.binds.uni.OriginX) + float64(r.binds.uni.DstOffX)) * float64(scale)))
	by := int(math.Floor((sr.Y - float64(r.binds.uni.OriginY) + float64(r.binds.uni.DstOffY)) * float64(scale)))
	bw := max(int(math.Ceil(sr.W*float64(scale))), 1)
	bh := max(int(math.Ceil(sr.H*float64(scale))), 1)

	// Reuse matching pre-blurred LayerOpBackdrop when no per-item blur override is set.
	if blurDIP <= 0 {
		if bTex, tm, exact := r.findBackdropForItem(sr); bTex != 0 {
			if exact {
				return enc, bTex
			}
			if passCtx.isMain {
				r.closeMainRE(true)
			} else if enc != 0 {
				msg2(enc, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
				r.waitRenderFence = true
				msg0(enc, selEndEncoding)
			}
			cbSlot := r.allocCustomBackSlot(bw, bh, passCtx.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
			backTex = cbSlot.tex
			if psos != nil && backTex != 0 {
				if linPSO := r.dev.corePSO(psos, corePSOBlitLinearFmt); linPSO != 0 {
					rr := tm.ROIRect
					vw, vh := float32(tm.UVTexIdx), float32(tm.Pad)
					if vw <= 0 {
						vw = float32(max(r.boundTexW[tm.TexIdx], 1))
					}
					if vh <= 0 {
						vh = float32(max(r.boundTexH[tm.TexIdx], 1))
					}
					u0 := float32((sr.X - float64(rr[0])) / max(float64(rr[2]), 1e-4))
					v0 := float32((sr.Y - float64(rr[1])) / max(float64(rr[3]), 1e-4))
					uW := float32(sr.W / max(float64(rr[2]), 1e-4))
					vH := float32(sr.H / max(float64(rr[3]), 1e-4))
					r.blitSubRectLinear(cmd, bTex, backTex, u0*vw, v0*vh, uW*vw, vH*vh, vw, vh, bw, bh, linPSO, stats)
				}
			}
			return r.reopenPassAfterCustomCapture(cmd, passCtx, sc, activeRc), backTex
		}
	}

	srcTex := passCtx.targetTex
	if passCtx.isMain && activeAtt > 0 && activeAtt-1 < len(r.memColorTex) && r.memColorTex[activeAtt-1] != 0 {
		srcTex = r.memColorTex[activeAtt-1]
	}
	if passCtx.isMain {
		r.closeMainRE(true)
	} else if enc != 0 {
		msg2(enc, selUpdateFenceAfterStages, uintptr(r.fence), uintptr(mtlRenderStageFragment))
		r.waitRenderFence = true
		msg0(enc, selEndEncoding)
	}
	if blurDIP > 0 {
		radPx := max(blurDIP*scale, 0)
		dstW, dstH, numPasses, sigmaScaleXY := computeROIBlurPlan(int32(bw), int32(bh), radPx, [2]float32{})
		cbSlot := r.allocCustomBackSlot(int(dstW), int(dstH), mtlPixelFormatRGBA8Unorm, mtlTextureUsageShaderRead|mtlTextureUsageShaderWrite)
		backTex = cbSlot.tex
		srcValidW, srcValidH := passCtx.validW, passCtx.validH
		if srcValidW <= 0 || srcValidH <= 0 {
			srcValidW, srcValidH = passCtx.w, passCtx.h
		}
		blurSrc, blurOx, blurOy := srcTex, int32(bx), int32(by)
		stageOK := true
		if backTex != 0 && (bx < 0 || by < 0 || bx+bw > srcValidW || by+bh > srcValidH) {
			// Overhanging or bucketed-RT boundary: edge-clamp-blit the exact bw x bh ROI into dstCopyTex
			// so cs_roi_blur_fused never reads uninitialized bucket padding beyond srcValidW x srcValidH
			// while preserving exact [0,1] frag.uv alignment (MT-07).
			stageOK = false
			if psos != nil {
				if blitPSO := r.dev.corePSO(psos, corePSOBlitFmt); blitPSO != 0 {
					if stageTex, _ := r.ensureTransientTex(&r.dstCopyTex, bw, bh, passCtx.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead); stageTex != 0 {
						r.dstCopyTex.frameSeq = r.curFrameSeq
						r.blitTextureCopyValid(cmd, srcTex, stageTex, bx, by, bw, bh, srcValidW, srcValidH, blitPSO, stats)
						blurSrc, blurOx, blurOy, stageOK = stageTex, 0, 0, true
					}
				}
			}
		}
		if blurPSO, berr := r.dev.ensureROIBlurPSO(); stageOK && berr == nil && blurPSO != 0 && backTex != 0 {
			ce := msg0(cmd, selComputeCommandEncoder)
			if r.waitRenderFence {
				msg1(ce, selWaitForFence, uintptr(r.fence))
				r.waitRenderFence = false
			}
			if r.waitCompute {
				msg1(ce, selWaitForFence, uintptr(r.computeFence))
				r.waitCompute = false
			}
			msg1(ce, selSetComputePipelineState, uintptr(blurPSO))
			r.dispatchBlur(ce, blurSrc, backTex, blurOx, blurOy, int32(bw), int32(bh), dstW, dstH, radPx, sigmaScaleXY, [4]float32{}, [4]float32{}, [2]float32{}, 0)
			for pass := 1; pass < numPasses; pass += 2 {
				pingTex, _ := r.ensureTransientTex(&r.blurPingTex, int(dstW), int(dstH), mtlPixelFormatRGBA8Unorm, mtlTextureUsageShaderRead|mtlTextureUsageShaderWrite)
				if pingTex == 0 {
					break
				}
				r.blurPingTex.frameSeq = r.curFrameSeq
				r.dispatchBlur(ce, backTex, pingTex, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, [4]float32{}, [4]float32{}, [2]float32{}, 0)
				r.dispatchBlur(ce, pingTex, backTex, 0, 0, dstW, dstH, dstW, dstH, radPx, sigmaScaleXY, [4]float32{}, [4]float32{}, [2]float32{}, 0)
			}
			msg1(ce, selUpdateFence, uintptr(r.computeFence))
			msg0(ce, selEndEncoding)
			r.waitCompute = true
		}
	} else {
		cbSlot := r.allocCustomBackSlot(bw, bh, passCtx.pixelFmt, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead)
		backTex = cbSlot.tex
		if psos != nil && backTex != 0 {
			if blitPSO := r.dev.corePSO(psos, corePSOBlitFmt); blitPSO != 0 {
				r.blitTextureCopyValid(cmd, srcTex, backTex, bx, by, bw, bh, passCtx.validW, passCtx.validH, blitPSO, stats)
			}
		}
	}
	return r.reopenPassAfterCustomCapture(cmd, passCtx, sc, activeRc), backTex
}
func (r *Renderer) drawCustomSpan(cmd id, passCtx activePassCtx, enc id, sc *scene.GPUScene, useCPU bool, drawListIdx, instanceCount uint32, indOff int, itemIdx uint32, matID, bindID uint16, readsBackdrop bool, slot *frameSlot, psos *corePSOs, numAtts, activeAtt int, useDepth bool, activeRc *image.Rectangle, stats *gpu.FrameStats, res gpu.Resources) id {
	if int(itemIdx) >= len(sc.Items) || matID == 0 {
		return enc
	}
	entry, ok := res.Materials.Get(matID)
	if !ok {
		return enc
	}
	pso, err := r.dev.customPipeline(entry, passCtx.pixelFmt, numAtts, activeAtt, useDepth)
	if err != nil || pso == 0 {
		return enc
	}
	var cb scene.CustomTexBinding
	if int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) {
		cb = sc.CustomBindings[bindID]
	}
	readsBackdrop = readsBackdrop || entry.Desc.ReadsBackdrop || cb.Flags&scene.CustomBindBackdrop != 0
	var backdropTex id
	if readsBackdrop {
		enc, backdropTex = r.captureCustomBackdrop(cmd, passCtx, enc, sc, sc.Items[itemIdx], cb.BackdropBlur, activeAtt, slot, psos, activeRc, stats)
	}
	zeroTex := r.store.ensureZeroTex()
	msg2(enc, selSetFragmentSamplerStateAtIndex, uintptr(r.dev.samplerLinear), 0)
	msg2(enc, selSetFragmentSamplerStateAtIndex, uintptr(r.dev.samplerNearest), 1)
	msg1(enc, selSetRenderPipelineState, uintptr(pso))
	msg1(enc, selSetDepthStencilState, uintptr([2]id{r.dev.dssDisabled, r.dev.dssPassBTestLE}[bool2Int(useDepth)]))
	zb := r.zeroBuf.buf
	indBuf := liveBuf(&slot.indArgs, zb)
	r.binds.vbufs = [8]uintptr{uintptr(liveBuf(&slot.items, zb)), uintptr(liveBuf(&slot.xforms, zb)), uintptr(liveBuf(&slot.params, zb)), uintptr(liveBuf(&slot.visAllIds, zb))}
	r.binds.setVertexBuffers(enc, 0, 4)
	msg3(enc, selSetVertexBytesLengthAtIndex, uintptr(unsafe.Pointer(&r.binds.uni)), unsafe.Sizeof(r.binds.uni), 4)
	msg3(enc, selSetVertexBufferOffsetAtIndex, uintptr(liveBuf(&slot.clips, zb)), 0, 5)
	msg3(enc, selSetFragmentBufferOffsetAtIndex, uintptr(liveBuf(&slot.xforms, zb)), 0, 1)
	msg3(enc, selSetFragmentBufferOffsetAtIndex, uintptr(liveBuf(&slot.clips, zb)), 0, 2)
	if !r.resSet.active() {
		if readsBackdrop {
			r.resSet.useRenderResource(enc, zb, mtlResourceUsageRead)
			for _, b := range [5]*umaBuffer{&slot.items, &slot.xforms, &slot.params, &slot.visAllIds, &slot.clips} {
				if b.buf != 0 && !b.volatile {
					r.resSet.useRenderResource(enc, b.buf, mtlResourceUsageRead)
				}
			}
		}
		if !useCPU && indBuf != 0 {
			r.resSet.useRenderResource(enc, indBuf, mtlResourceUsageRead)
		}
	}
	for t := range 4 {
		tex := zeroTex
		if t == 0 && readsBackdrop && backdropTex != 0 {
			tex = backdropTex
		} else if cb.Tex[t] != 0 {
			if ext, ok := r.store.lookupExternal(cb.Tex[t]); ok && ext.tex != 0 {
				tex = ext.tex
			}
		}
		if !r.resSet.active() && tex != 0 {
			r.resSet.useRenderResource(enc, tex, mtlResourceUsageRead)
		}
		msg2(enc, selSetFragmentTextureAtIndex, uintptr(tex), uintptr(t))
	}
	if useCPU {
		msg5(enc, selDrawPrimitivesInstanced, uintptr(mtlPrimitiveTypeTriangleStrip), 0, 4, uintptr(instanceCount), uintptr(drawListIdx))
	} else {
		msg3(enc, selDrawPrimitivesIndirect, uintptr(mtlPrimitiveTypeTriangleStrip), uintptr(indBuf), uintptr(indOff))
	}
	stats.CustomDraws++
	return enc
}
func (r *Renderer) ensureTransientTex(t *transientTex, minW, minH int, pf, usage uint64) (id, bool) {
	if t.tex != 0 && t.w >= minW && t.h >= minH && t.fmt == pf && (t.usage&usage) == usage {
		t.validW, t.validH = minW, minH
		return t.tex, false
	}
	r.store.retireObj(t.tex)
	tex := createTexture2DWithSwizzle(r.dev.mtlDev, pf, minW, minH, mtlStorageModePrivate, usage, 0)
	r.resSet.add(tex)
	r.resSet.commit()
	*t = transientTex{tex: tex, rid: texRID(tex), w: minW, h: minH, validW: minW, validH: minH, fmt: pf, usage: usage}
	return tex, true
}
