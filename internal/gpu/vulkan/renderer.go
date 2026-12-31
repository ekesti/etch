//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

const initLayerDSPerSlot, initTBDRDSPerSlot, initTBDRInputDSPerSlot, initBlurDSPerSlot, initCustomDSPerSlot, initTexDSPerSlot = 64, 32, 16, 16, 32, 8

type (
	cachedVkRT struct {
		tex      vkTex
		gen      uint64
		scale    float32
		lastUsed uint64
	}
	exportRT struct {
		tex       vkTex
		w, h      int
		signalVal uint64
	}
	waitSemRec struct {
		sem vkSemaphore
		val uint64
	}
	dsBank struct {
		sets []vkDescriptorSet
		used int
	}
	dsPoolSlot struct {
		pools                  []vkDescriptorPool
		layer                  dsBank
		tbdrLayer              dsBank
		tbdrInput              dsBank
		blur                   dsBank
		custom                 dsBank
		tex                    dsBank
		cachedTexDS            vkDescriptorSet
		lastTexViews           [maxTexSlots]vkImageView
		lastViewGen            uint64
		cachedTexValid         bool
		cachedTexUsedThisFrame bool
	}
	vkScratch struct {
		cbi              vkCommandBufferBeginInfo
		cAtt             vkRenderingAttachmentInfo
		cAtts            [5]vkRenderingAttachmentInfo
		dAtt             vkRenderingAttachmentInfo
		ri               vkRenderingInfo
		vp               vkViewport
		scRect           vkRect2D
		clrAtt           vkClearAttachment
		attLocs          [5]uint32
		attLocInfo       vkRenderingAttachmentLocationInfo
		ic               vkImageCopy
		gop              groupOpUniformsGPU
		bp               blurParamsGPU
		uni              frameUniformsGPU
		sets             [3]vkDescriptorSet
		wSet             vkWriteDescriptorSet
		cbInfo           vkCommandBufferSubmitInfo
		sub              vkSubmitInfo2
		pi               vkPresentInfoKHR
		presentRects     [16]vkRectLayerKHR
		presentRegion    vkPresentRegionKHR
		presentRegions   vkPresentRegionsKHR
		presentFence     vkFence
		presentFenceInfo vkSwapchainPresentFenceInfoEXT
		wi               vkSemaphoreWaitInfo
		wiSem            vkSemaphore
		wiVal            uint64
		imgBar           vkImageMemoryBarrier2
		memBar           vkMemoryBarrier2
		dep              vkDependencyInfo
	}
	Renderer struct {
		dev                                                                                                                *Device
		host                                                                                                               driver.RenderHost
		isOffscreen, needFullFrame, offscreenRendered, offscreenExported, passExported                                     bool
		firstSent, motionActive, swapDirty, surfaceLost, mainOpened, mainOpen, scratchCleared, hasCustomItems, exportDirty bool
		mainUseDepth, mainPreserveDepth                                                                                    bool
		colorFmt, lastReportedAge                                                                                          uint32
		width, height, curSlot, nextAcqSem, nextTexIdx, nextMetaIdx                                                        int
		curTBDRTier, curTBDRNumAtts, curTBDRWriteSlot, curLayerDepth                                                       int
		tbdrNeedPrivate, tbdrPrivate                                                                                       bool
		curImgIdx, backdropCount                                                                                           uint32
		curAcquireSem, timelineSem, exportSem                                                                              vkSemaphore
		scale                                                                                                              float32
		lastCPUEncodeUS                                                                                                    float64
		lastPresentNS, lastResizeNS                                                                                        int64
		timelineVal, exportVal, frameSeq, lastSubmittedFence, renderGen                                                    atomic.Uint64
		destroyed                                                                                                          atomic.Bool
		destroyOnce                                                                                                        sync.Once
		sceneUpload                                                                                                        gpu.SceneUploadTracker
		swap                                                                                                               vkSwapchainState
		acquirer                                                                                                           swapchainAcquirer
		acqSems                                                                                                            []vkSemaphore
		store                                                                                                              *vkUploadStore
		lastTexReg                                                                                                         *gpu.TextureRegistry
		texTimeline                                                                                                        uint64
		pendingExportIDs                                                                                                   []uint16
		atlasSync                                                                                                          gpu.AtlasSync
		cpuCull                                                                                                            scene.CPUDrawListBuilder
		drawList                                                                                                           scene.CPUDrawList
		offscreenTex, depthTex, scratchTex, dstCopyTex, blurPingTex, selfCopyTex                                           vkTex
		tbdrTex                                                                                                            [4]vkTex
		targetSlots                                                                                                        []uint8
		readbackBuf                                                                                                        vkBufferMem
		perGroupPool, blurPool, customBackPool                                                                             []*vkTex
		perGroupSlot, blurTargetSlot                                                                                       []int32
		framePerGroupIdx, frameBlurIdx, frameCustomBackIdx                                                                 int
		backdropTexs                                                                                                       [8]*vkTex
		lastMatRegID, lastMatEvictEpoch                                                                                    uint64
		exportRTs                                                                                                          map[uint16]*exportRT
		cacheRTs                                                                                                           map[uint64]*cachedVkRT
		cacheTargetHit                                                                                                     []bool
		boundTexWarn                                                                                                       gpu.WarnLimiter
		residency                                                                                                          atomic.Int32
		slots                                                                                                              [maxInFlight]frameSlot
		dsSlots                                                                                                            [maxInFlight]dsPoolSlot
		activeSlot                                                                                                         *frameSlot
		activeDS                                                                                                           *dsPoolSlot
		activeTex                                                                                                          *vkTex
		targetSkipped                                                                                                      []bool
		boundTexs                                                                                                          [maxBoundTextures]vkImageView
		texMetasHost                                                                                                       [64]texMetaGPU
		dirtyHost                                                                                                          [][4]float32
		activeDirtyBuf                                                                                                     []geom.RectF
		dirtyPxRects                                                                                                       []image.Rectangle
		waitSems                                                                                                           []waitSemRec
		cullPlan                                                                                                           gpu.CullSpanPlan
		spanCullSpecs                                                                                                      []scene.SpanCullSpec
		clearRects                                                                                                         []vkClearRect
		scImgInfos                                                                                                         [maxTexSlots]vkDescriptorImageInfo
		scBufInfos                                                                                                         [24]vkDescriptorBufferInfo
		scWrites                                                                                                           [24]vkWriteDescriptorSet
		waitSemInfos                                                                                                       []vkSemaphoreSubmitInfo
		sigSemInfos                                                                                                        [4]vkSemaphoreSubmitInfo
		sc                                                                                                                 vkScratch
	}
)

var (
	_ gpu.Renderer                = (*Renderer)(nil)
	_ gpu.ReadbackRenderer        = (*Renderer)(nil)
	_ gpu.FrameWaiter             = (*Renderer)(nil)
	_ gpu.MotionHint              = (*Renderer)(nil)
	_ gpu.OffscreenTargetExporter = (*Renderer)(nil)
	_ gpu.ExportPassReader        = (*Renderer)(nil)
)

func NewHostRenderer(host driver.RenderHost) (*Renderer, error) { return NewRenderer(nil, host) }

func NewOffscreenRenderer(w, h int, scale float32) (*Renderer, error) {
	return newRenderer(nil, nil, true, max(w, 1), max(h, 1), posOr(scale, 1))
}

func NewRenderer(dev *Device, host driver.RenderHost) (*Renderer, error) {
	if host == nil {
		return nil, fmt.Errorf("vulkan: RenderHost is nil")
	}
	w, h, scale := host.Size()
	scale = max(scale, 1)
	return newRenderer(dev, host, false, max(int(math.Round(w*scale)), 1), max(int(math.Round(h*scale)), 1), float32(scale))
}

func newRenderer(dev *Device, host driver.RenderHost, offscreen bool, w, h int, scale float32) (*Renderer, error) {
	var err error
	if dev == nil {
		if dev, err = SharedDevice(); err != nil {
			return nil, err
		}
	}
	cf := uint32(vkFormatB8G8R8A8Unorm)
	if offscreen {
		cf = vkFormatR8G8B8A8Unorm
	}
	r := &Renderer{dev: dev, host: host, isOffscreen: offscreen, colorFmt: cf, width: w, height: h, scale: scale, needFullFrame: true, store: newUploadStore(dev), exportRTs: make(map[uint16]*exportRT, 4), cacheRTs: make(map[uint64]*cachedVkRT, 8)}
	r.residency.Store(int32(gpu.ResidencyActive))
	dev.psoRetirer.Register(r)
	if !offscreen {
		if r.swap.surface, err = createPlatformSurface(dev, host.Native()); err != nil {
			r.Destroy()
			return nil, err
		}
		r.acquirer = swapchainAcquirer{dev: dev}
	}
	if err = r.initSyncAndSlots(); err == nil {
		if offscreen {
			err = r.Resize(w, h, scale)
		} else {
			if err = r.swap.probeSurface(dev); err == nil {
				r.colorFmt = r.swap.chosenFormat.Format
				r.swapDirty = true
			}
		}
	}
	if err != nil {
		r.Destroy()
		return nil, err
	}
	return r, nil
}

func (r *Renderer) createTimelineSemaphore() (vkSemaphore, error) {
	tci := vkSemaphoreTypeCreateInfo{vkStructureTypeSemaphoreTypeCreateInfo, 0, vkSemaphoreTypeTimeline, 0}
	sci := vkSemaphoreCreateInfo{vkStructureTypeSemaphoreCreateInfo, uint64(uintptr(unsafe.Pointer(&tci)))}
	var sem vkSemaphore
	err := r.dev.vkErr("vkCreateSemaphore(timeline)", vkCall4(r.dev.dp.createSemaphore, r.dev.dev, uintptr(unsafe.Pointer(&sci)), 0, uintptr(unsafe.Pointer(&sem))))
	runtime.KeepAlive(&tci)
	runtime.KeepAlive(&sci)
	return sem, err
}

func (r *Renderer) initSyncAndSlots() error {
	var err error
	if r.timelineSem, err = r.createTimelineSemaphore(); err != nil {
		return err
	}
	if r.exportSem, err = r.createTimelineSemaphore(); err != nil {
		return err
	}
	d := r.dev
	for i := range maxInFlight {
		cpci := vkCommandPoolCreateInfo{vkStructureTypeCommandPoolCreateInfo, 0, u64(vkCommandPoolCreateResetCommandBufferBit, d.qFamily)}
		if err = d.vkErr("vkCreateCommandPool", vkCall4(d.dp.createCommandPool, d.dev, uintptr(unsafe.Pointer(&cpci)), 0, uintptr(unsafe.Pointer(&r.slots[i].cmdPool)))); err != nil {
			return err
		}
		cbai := vkCommandBufferAllocateInfo{vkStructureTypeCommandBufferAllocateInfo, 0, r.slots[i].cmdPool, u64(vkCommandBufferLevelPrimary, 1)}
		if err = d.vkErr("vkAllocateCommandBuffers", vkCall3(d.dp.allocateCommandBuffers, d.dev, uintptr(unsafe.Pointer(&cbai)), uintptr(unsafe.Pointer(&r.slots[i].cmd)))); err != nil {
			return err
		}
		if err = r.initSlotDescriptors(i); err != nil {
			return err
		}
	}
	if !r.isOffscreen {
		sCI := vkSemaphoreCreateInfo{vkStructureTypeSemaphoreCreateInfo}
		r.acqSems = make([]vkSemaphore, maxInFlight+3)
		for i := range r.acqSems {
			if err = d.vkErr("vkCreateSemaphore(acq)", vkCall4(d.dp.createSemaphore, d.dev, uintptr(unsafe.Pointer(&sCI)), 0, uintptr(unsafe.Pointer(&r.acqSems[i])))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) nextRetireVal() uint64 {
	return r.timelineVal.Load() + uint64(bool2Int(r.activeSlot != nil))
}

func (r *Renderer) retireTex(ts ...vkTex) {
	if r != nil && r.store != nil {
		r.store.retireTexAt(r.nextRetireVal(), ts...)
	}
}

func (r *Renderer) retireTexPool(pool *[]*vkTex) {
	for _, t := range *pool {
		if t != nil && t.img != 0 {
			r.retireTex(*t)
		}
	}
	*pool = (*pool)[:0]
}
func (r *Renderer) destroyTexPool(pool *[]*vkTex) {
	for _, t := range *pool {
		if t != nil {
			r.dev.destroyTexture(t)
		}
	}
	*pool = (*pool)[:0]
}
func (r *Renderer) setRenderBusy(busy bool) {
	if r != nil && (r.renderGen.Load()&1 == 1) != busy {
		r.renderGen.Add(1)
	}
}
func (r *Renderer) ensureTexTimeline(reg *gpu.TextureRegistry) uint64 {
	if reg == nil {
		return 0
	}
	if r.lastTexReg != reg {
		if r.lastTexReg != nil {
			r.waitAllInFlight()
		}
		r.detachTexTimeline()
		r.lastTexReg = reg
		r.texTimeline = reg.RegisterTimeline()
	} else if r.texTimeline == 0 {
		r.texTimeline = reg.RegisterTimeline()
	}
	if r.store != nil {
		r.store.texTimeline = r.texTimeline
	}
	return r.texTimeline
}

func (r *Renderer) detachTexTimeline() {
	if r.lastTexReg != nil {
		if r.texTimeline != 0 {
			if f := r.lastSubmittedFence.Load(); f > 0 {
				r.lastTexReg.CompleteTimeline(r.texTimeline, f)
			}
			r.lastTexReg.UnregisterTimeline(r.texTimeline)
		}
		r.lastTexReg = nil
	}
	r.texTimeline = 0
	if r.store != nil {
		r.store.texTimeline = 0
	}
}

func (r *Renderer) completeLastTexReg() {
	if r.lastTexReg != nil && r.texTimeline != 0 {
		if f := r.lastSubmittedFence.Load(); f > 0 {
			r.lastTexReg.CompleteTimeline(r.texTimeline, f)
		}
	}
}
func (r *Renderer) FrameFenceState() (uint64, uint64, uint64, bool) {
	return r.renderGen.Load(), r.lastSubmittedFence.Load(), r.completedTimeline(r.timelineSem), !r.destroyed.Load()
}

func (r *Renderer) allocDSChunk(ds *dsPoolSlot, bank *dsBank, dsl vkDescriptorSetLayout, count int, sampledPerSet, storagePerSet, samplerPerSet uint32) (vkDescriptorSet, error) {
	return r.allocDSChunkEx(ds, bank, dsl, count, sampledPerSet, storagePerSet, samplerPerSet, 0)
}

func (r *Renderer) allocDSChunkEx(ds *dsPoolSlot, bank *dsBank, dsl vkDescriptorSetLayout, count int, sampledPerSet, storagePerSet, samplerPerSet, inputAttPerSet uint32) (vkDescriptorSet, error) {
	if bank.used < len(bank.sets) {
		out := bank.sets[bank.used]
		bank.used++
		return out, nil
	}
	var sizes [4]vkDescriptorPoolSize
	nSizes := 0
	for _, e := range [4]struct{ t, n uint32 }{{vkDescriptorTypeSampledImage, sampledPerSet}, {vkDescriptorTypeStorageImage, storagePerSet}, {vkDescriptorTypeSampler, samplerPerSet}, {vkDescriptorTypeInputAttachment, inputAttPerSet}} {
		if e.n > 0 {
			sizes[nSizes], nSizes = vkDescriptorPoolSize{e.t, e.n * uint32(count)}, nSizes+1
		}
	}
	pf := uint32(bool2Int(r.dev.hasBindless && dsl == r.dev.dslSceneTex)) * vkDescriptorPoolCreateUpdateAfterBindBit
	dpci := vkDescriptorPoolCreateInfo{vkStructureTypeDescriptorPoolCreateInfo, 0, u64(pf, uint32(count)), uint64(nSizes), uint64(uintptr(unsafe.Pointer(&sizes[0])))}
	var pool vkDescriptorPool
	err := r.dev.vkErr("vkCreateDescriptorPool(grow)", vkCall4(r.dev.dp.createDescriptorPool, r.dev.dev, uintptr(unsafe.Pointer(&dpci)), 0, uintptr(unsafe.Pointer(&pool))))
	runtime.KeepAlive(&sizes)
	runtime.KeepAlive(&dpci)
	if err != nil {
		return 0, err
	}
	ds.pools = append(ds.pools, pool)
	layouts := make([]vkDescriptorSetLayout, count)
	for i := range layouts {
		layouts[i] = dsl
	}
	start := len(bank.sets)
	bank.sets = append(bank.sets, make([]vkDescriptorSet, count)...)
	ai := vkDescriptorSetAllocateInfo{vkStructureTypeDescriptorSetAllocateInfo, 0, pool, uint64(count), uint64(uintptr(unsafe.Pointer(&layouts[0])))}
	err = r.dev.vkErr("vkAllocateDescriptorSets(grow)", vkCall3(r.dev.dp.allocateDescriptorSets, r.dev.dev, uintptr(unsafe.Pointer(&ai)), uintptr(unsafe.Pointer(&bank.sets[start]))))
	runtime.KeepAlive(layouts)
	runtime.KeepAlive(&ai)
	if err != nil {
		bank.sets = bank.sets[:start]
		ds.pools = ds.pools[:len(ds.pools)-1]
		r.dev.destroyHandles(r.dev.dp.destroyDescriptorPool, pool)
		return 0, err
	}
	out := bank.sets[bank.used]
	bank.used++
	return out, nil
}

func (r *Renderer) initSlotDescriptors(slotIdx int) error {
	d, ds := r.dev, &r.dsSlots[slotIdx]
	sizes := [5]vkDescriptorPoolSize{
		{vkDescriptorTypeStorageBuffer, sceneBufCount},
		{vkDescriptorTypeSampledImage, maxTexSlots*initTexDSPerSlot + 3*initLayerDSPerSlot + 2*initTBDRDSPerSlot + initBlurDSPerSlot + 4*initCustomDSPerSlot},
		{vkDescriptorTypeStorageImage, initBlurDSPerSlot},
		{vkDescriptorTypeSampler, 2*initTexDSPerSlot + initLayerDSPerSlot + initTBDRDSPerSlot + initBlurDSPerSlot + 2*initCustomDSPerSlot},
		{vkDescriptorTypeInputAttachment, 5 * (initTBDRDSPerSlot + initTBDRInputDSPerSlot)},
	}
	pf := uint32(bool2Int(d.hasBindless)) * vkDescriptorPoolCreateUpdateAfterBindBit
	dpci := vkDescriptorPoolCreateInfo{vkStructureTypeDescriptorPoolCreateInfo, 0, u64(pf, 1+initTexDSPerSlot+initLayerDSPerSlot+initTBDRDSPerSlot+initTBDRInputDSPerSlot+initBlurDSPerSlot+initCustomDSPerSlot), 5, uint64(uintptr(unsafe.Pointer(&sizes[0])))}
	var pool vkDescriptorPool
	err := d.vkErr("vkCreateDescriptorPool", vkCall4(d.dp.createDescriptorPool, d.dev, uintptr(unsafe.Pointer(&dpci)), 0, uintptr(unsafe.Pointer(&pool))))
	runtime.KeepAlive(&sizes)
	runtime.KeepAlive(&dpci)
	if err != nil {
		return err
	}
	ds.pools = append(ds.pools, pool)
	var sceneOut [1]vkDescriptorSet
	ds.tex.sets = make([]vkDescriptorSet, initTexDSPerSlot)
	ds.layer.sets = make([]vkDescriptorSet, initLayerDSPerSlot)
	ds.tbdrLayer.sets = make([]vkDescriptorSet, initTBDRDSPerSlot)
	ds.tbdrInput.sets = make([]vkDescriptorSet, initTBDRInputDSPerSlot)
	ds.blur.sets = make([]vkDescriptorSet, initBlurDSPerSlot)
	ds.custom.sets = make([]vkDescriptorSet, initCustomDSPerSlot)
	var layouts [initLayerDSPerSlot]vkDescriptorSetLayout
	for _, g := range [7]struct {
		dsl vkDescriptorSetLayout
		dst []vkDescriptorSet
	}{{d.dslScene, sceneOut[:]}, {d.dslSceneTex, ds.tex.sets}, {d.dslLayer, ds.layer.sets}, {d.dslLayerTBDR, ds.tbdrLayer.sets}, {d.dslTBDRInputs, ds.tbdrInput.sets}, {d.dslBlur, ds.blur.sets}, {d.dslCustomTex, ds.custom.sets}} {
		for i := range g.dst {
			layouts[i] = g.dsl
		}
		ai := vkDescriptorSetAllocateInfo{vkStructureTypeDescriptorSetAllocateInfo, 0, pool, uint64(len(g.dst)), uint64(uintptr(unsafe.Pointer(&layouts[0])))}
		err = d.vkErr("vkAllocateDescriptorSets", vkCall3(d.dp.allocateDescriptorSets, d.dev, uintptr(unsafe.Pointer(&ai)), uintptr(unsafe.Pointer(&g.dst[0]))))
		runtime.KeepAlive(&layouts)
		runtime.KeepAlive(&ai)
		if err != nil {
			return err
		}
	}
	r.slots[slotIdx].sceneDS = sceneOut[0]
	return nil
}

func (r *Renderer) waitTimeline(sem vkSemaphore, val uint64) error {
	if val != 0 && sem != 0 && r.dev != nil && r.dev.dev != 0 && r.dev.dp.waitSemaphores != 0 {
		if r.dev.lost.Load() {
			return r.dev.vkErr("vkWaitSemaphores", vkErrorDeviceLost)
		}
		r.sc.wiSem, r.sc.wiVal = sem, val
		r.sc.wi = vkSemaphoreWaitInfo{vkStructureTypeSemaphoreWaitInfo, 0, u64(0, 1), uint64(uintptr(unsafe.Pointer(&r.sc.wiSem))), uint64(uintptr(unsafe.Pointer(&r.sc.wiVal)))}
		res := vkCall3(r.dev.dp.waitSemaphores, r.dev.dev, uintptr(unsafe.Pointer(&r.sc.wi)), ^uintptr(0))
		return r.dev.vkErr("vkWaitSemaphores", res)
	}
	return nil
}

func (r *Renderer) completedTimeline(sem vkSemaphore) uint64 {
	if sem == 0 || r.dev == nil || r.dev.dev == 0 || r.dev.dp.getSemaphoreCounterValue == 0 {
		return 0
	}
	var v uint64
	_ = vkCall3(r.dev.dp.getSemaphoreCounterValue, r.dev.dev, uintptr(sem), uintptr(unsafe.Pointer(&v)))
	return v
}

func (r *Renderer) waitAllInFlight() {
	if r != nil && r.dev != nil && r.dev.dev != 0 {
		_ = r.waitTimeline(r.timelineSem, r.timelineVal.Load())
		for i := range maxInFlight {
			r.slots[i].submitVal = 0
		}
	}
}

func (r *Renderer) Caps() gpu.Caps {
	d, maxTex := r.dev, 8192
	if d != nil && d.pdProps.Limits.MaxImageDimension2D > 0 {
		maxTex = int(d.pdProps.Limits.MaxImageDimension2D)
	}
	hasTBDR := d != nil && d.hasLazilyAllocated && d.hasLocalRead && (r.isOffscreen || r.swap.canInputAttachment)
	var maxMemDepth uint8
	if hasTBDR {
		mc := d.pdProps.Limits.MaxColorAttachments
		for _, sp := range tbdrTierSpec {
			if uint32(sp.numAtts) <= mc {
				maxMemDepth = uint8(sp.extraAtts)
			}
		}
		hasTBDR = maxMemDepth > 0
	}
	return gpu.Caps{
		Backend: gpu.BackendVulkan, UnifiedMemory: d != nil && d.unifiedMemory, PartialDamage: true, BackdropBlur: true,
		NativeCompositor: true, ExternalTexture: true, ExternalYCbCr: true, SubtreeExport: true, CustomShaders: true,
		SupportsComputeROIBlur: true, HasLazilyAllocated: hasTBDR, MaxMemorylessDepth: maxMemDepth,
		IMRScratchBudgetBytes: gpu.DefaultIMRScratchBudgetBytes, MaxTextureSize: maxTex, MaxInFlight: maxInFlight, HardwareMSAA: 1,
	}
}

func (r *Renderer) LastCPUEncodeUS() float64 { return r.lastCPUEncodeUS }
func (r *Renderer) SetMotionActive(a bool) {
	if r != nil {
		r.motionActive = a
	}
}
func (r *Renderer) residencyTier() gpu.ResidencyTier {
	return gpu.ResidencyTier(r.residency.Load())
}

func (r *Renderer) Ready(wake func()) bool {
	return r == nil || r.isOffscreen || r.swapDirty || r.swap.swapchain == 0 || r.residencyTier() != gpu.ResidencyActive || r.acquirer.ready(r.swap.swapchain, wake)
}

func (r *Renderer) BufferAge() uint32 {
	if r == nil || r.needFullFrame || r.swapDirty {
		if r != nil {
			r.lastReportedAge = 0
		}
		return 0
	}
	if r.isOffscreen {
		age := uint32(bool2Int(r.offscreenRendered && r.offscreenTex.img != 0))
		r.lastReportedAge = age
		return age
	}
	cur := r.frameSeq.Load()
	if imgIdx, ok := r.acquirer.peek(r.swap.swapchain); ok && int(imgIdx) < len(r.swap.lastFrames) {
		last := r.swap.lastFrames[imgIdx]
		if last == 0 || last > cur || cur-last+1 > 4 {
			r.lastReportedAge = 0
			return 0
		}
		age := uint32(cur-last) + 1
		r.lastReportedAge = age
		return age
	}
	// When no speculative image is pre-acquired (e.g. idle -> hover wakeup), report
	// the conservative maximum age across recently rendered swapchain images. If
	// acquireRenderTarget later receives an untouched or older image, buildActiveDirty
	// automatically falls back to a full-frame render.
	if r.swap.swapchain == 0 || len(r.swap.lastFrames) == 0 {
		r.lastReportedAge = 0
		return 0
	}
	var maxAge uint32
	for _, last := range r.swap.lastFrames {
		if last == 0 || last > cur || cur-last+1 > 4 {
			continue
		}
		if a := uint32(cur-last) + 1; a > maxAge {
			maxAge = a
		}
	}
	r.lastReportedAge = maxAge
	return maxAge
}

func (r *Renderer) recreateSurface() error {
	if r.isOffscreen || r.host == nil || r.dev == nil {
		return fmt.Errorf("vulkan: cannot recreate surface without host/device")
	}
	r.surfaceLost = true
	r.swapDirty = true
	r.swap.destroyAll(r.dev)
	surf, err := createPlatformSurface(r.dev, r.host.Native())
	if err != nil {
		return err
	}
	r.swap.surface = surf
	if err := r.swap.probeSurface(r.dev); err != nil {
		r.swap.destroyAll(r.dev)
		return err
	}
	r.colorFmt = r.swap.chosenFormat.Format
	r.surfaceLost = false
	r.needFullFrame = true
	return nil
}

func (r *Renderer) rebuildSwapchain(w, h uint32) error {
	if discardedSem, hadAcquired := r.acquirer.invalidate(); hadAcquired {
		r.drainOrReplaceAcquireSem(discardedSem, true)
	}
	recreated := false
	if r.surfaceLost {
		if err := r.recreateSurface(); err != nil {
			return err
		}
		recreated = true
	}
	opaque, paced := true, true
	if r.host != nil {
		// Honor Native().Composed so transparent windows and flyouts on Wayland/X11
		// request premultiplied/inherit compositeAlpha instead of OPAQUE (VK-10).
		opaque = !r.host.ShowsMaterial() && !r.host.Native().Composed
		paced = r.host.Caps()&driver.CapDisplayLink != 0
	}
	err := r.swap.initOrRebuild(r.dev, w, h, opaque, paced, r.timelineVal.Load())
	if err != nil && r.swap.surfaceLost && !recreated {
		r.surfaceLost = true
		r.swapDirty = true
		if recErr := r.recreateSurface(); recErr != nil {
			return recErr
		}
		err = r.swap.initOrRebuild(r.dev, w, h, opaque, paced, r.timelineVal.Load())
	}
	if err != nil {
		if errors.Is(err, errSwapchainMinimized) {
			// Preserve swapDirty=true and requested width/height without marking surface lost (VK-03).
			r.swapDirty = true
			return err
		}
		if r.swap.surfaceLost {
			r.surfaceLost = true
			r.swapDirty = true
		}
		return err
	}
	r.surfaceLost = false
	r.swapDirty = false
	if r.swap.swapchain != 0 {
		r.colorFmt, r.width, r.height = r.swap.format, int(r.swap.width), int(r.swap.height)
	}
	return nil
}

func (r *Renderer) Resize(width, height int, scale float32) error {
	width, height = max(width, 1), max(height, 1)
	scaleChanged := scale > 0 && scale != r.scale
	if scale > 0 {
		r.scale = scale
	}
	sameSize := width == r.width && height == r.height && (!r.isOffscreen || r.offscreenTex.img != 0)
	if sameSize && !scaleChanged {
		return nil
	}
	// DPI-only scale change with unchanged physical pixel dimensions: keep depth/swapchain intact.
	if sameSize && scaleChanged {
		r.needFullFrame = true
		r.offscreenRendered = false
		return nil
	}
	r.width, r.height, r.needFullFrame, r.offscreenRendered = width, height, true, false
	r.retireTex(r.depthTex)
	r.depthTex = vkTex{}
	for i := range r.tbdrTex {
		r.retireTex(r.tbdrTex[i])
		r.tbdrTex[i] = vkTex{}
	}
	r.tbdrPrivate = false
	if !r.isOffscreen {
		// Coalesce rapid configure/resize events to a single swapchain rebuild in acquireRenderTarget.
		r.swapDirty = true
		r.lastResizeNS = time.Now().UnixNano()
		return nil
	}
	if r.offscreenExported && r.offscreenTex.img != 0 {
		// Ensure any consumer renderer on SharedDevice() finishes sampling the exported VkImage before retirement.
		r.dev.waitIdle()
	}
	r.retireTex(r.offscreenTex)
	r.offscreenTex = vkTex{}
	var ok bool
	usage := uint32(vkImageUsageColorAttachmentBit | vkImageUsageSampledBit | vkImageUsageTransferSrcBit | vkImageUsageTransferDstBit)
	if r.dev.hasLazilyAllocated && r.dev.hasLocalRead {
		usage |= vkImageUsageInputAttachmentBit
	}
	if r.offscreenTex, ok = r.dev.createTexture2D(uint32(width), uint32(height), r.colorFmt, usage, vkComponentMapping{}); !ok {
		return fmt.Errorf("vulkan: offscreen color %dx%d failed", width, height)
	}
	return nil
}

func (r *Renderer) releaseTransients() uint64 {
	var released uint64
	for _, p := range [4]*vkTex{&r.scratchTex, &r.dstCopyTex, &r.blurPingTex, &r.selfCopyTex} {
		if p.img != 0 {
			released += p.byteSize
			r.dev.destroyTexture(p)
		}
	}
	for _, pool := range [3]*[]*vkTex{&r.blurPool, &r.perGroupPool, &r.customBackPool} {
		for _, t := range *pool {
			if t != nil && t.img != 0 {
				released += t.byteSize
				r.dev.destroyTexture(t)
			}
		}
		*pool = (*pool)[:0]
	}
	r.frameCustomBackIdx = 0
	for i := range r.dsSlots {
		r.dsSlots[i].cachedTexValid = false
	}
	if r.store != nil {
		r.store.viewGen++
	}
	return released
}

func (r *Renderer) SetResidency(tier gpu.ResidencyTier) {
	if r == nil {
		return
	}
	r.residency.Store(int32(tier))
	if tier != gpu.ResidencyActive {
		r.abortFrame()
		if !r.isOffscreen {
			if discardedSem, hadAcquired := r.acquirer.invalidate(); hadAcquired {
				r.drainOrReplaceAcquireSem(discardedSem, true)
			}
		}
	}
	applyResidency(r.dev, tier, r.frameSeq.Load(), r.store, &r.atlasSync, r.waitAllInFlight, r.releaseTransients)
	if tier != gpu.ResidencyActive {
		limit := uint64(bool2Int(tier < gpu.ResidencyHidden)) * maxIdleStagingBytes
		for i := range r.slots {
			if r.slots[i].stageBuf.capBytes > limit {
				r.waitAllInFlight()
				r.slots[i].stageBuf.destroy(r.dev)
			}
		}
	}
	if tier >= gpu.ResidencyHidden {
		r.waitAllInFlight()
		reclaimed := false
		for _, c := range r.cacheRTs {
			if c != nil && c.tex.img != 0 {
				r.dev.destroyTexture(&c.tex)
				reclaimed = true
			}
		}
		clear(r.cacheRTs)
		if r.readbackBuf.buf != 0 {
			r.readbackBuf.destroy(r.dev)
		}
		if r.depthTex.img != 0 {
			r.dev.destroyTexture(&r.depthTex)
			reclaimed = true
		}
		for i := range r.tbdrTex {
			if r.tbdrTex[i].img != 0 {
				r.dev.destroyTexture(&r.tbdrTex[i])
				reclaimed = true
			}
		}
		r.tbdrPrivate = false
		r.swap.reclaimRetired(r.dev, 0, true)
		if reclaimed {
			for i := range r.dsSlots {
				r.dsSlots[i].cachedTexValid = false
			}
			if r.store != nil {
				r.store.viewGen++
			}
		}
	}
}

// ResetSession implements gpu.SessionResetter for Process B reload transitions
// without recreating the persistent swapchain or Vulkan device.
func (r *Renderer) ResetSession() {
	if r == nil {
		return
	}
	r.abortFrame()
	r.waitAllInFlight()
	if (r.isOffscreen && r.offscreenExported) || r.passExported || (runtime.GOOS == "darwin" && r.timelineVal.Load() > 0) {
		r.dev.waitIdle()
	}
	r.detachTexTimeline()
	r.needFullFrame, r.firstSent, r.offscreenRendered, r.exportDirty = true, false, false, false
	r.lastMatRegID, r.lastMatEvictEpoch = 0, 0
	r.pendingExportIDs = r.pendingExportIDs[:0]
	clear(r.swap.lastFrames)
	r.sceneUpload.Reset()
	for i := range r.slots {
		r.slots[i].upload.Invalidate()
		r.slots[i].sceneDirty = true
		r.dsSlots[i].cachedTexValid = false
		if r.slots[i].texSlotMap.ptr != nil && len(r.slots[i].texSlotClear) > 0 {
			sm := unsafe.Slice((*uint16)(r.slots[i].texSlotMap.ptr), 65536)
			for _, k := range r.slots[i].texSlotClear {
				sm[k] = 0
			}
			r.slots[i].texSlotClear = r.slots[i].texSlotClear[:0]
		}
	}
	r.atlasSync.Reset()
	for _, p := range [5]*vkTex{&r.depthTex, &r.scratchTex, &r.dstCopyTex, &r.blurPingTex, &r.selfCopyTex} {
		r.dev.destroyTexture(p)
	}
	for i := range r.tbdrTex {
		r.dev.destroyTexture(&r.tbdrTex[i])
	}
	r.tbdrPrivate = false
	r.destroyTexPool(&r.blurPool)
	r.destroyTexPool(&r.perGroupPool)
	r.destroyTexPool(&r.customBackPool)
	r.frameCustomBackIdx = 0
	for _, e := range r.exportRTs {
		r.dev.destroyTexture(&e.tex)
	}
	clear(r.exportRTs)
	r.passExported = false
	for _, c := range r.cacheRTs {
		r.dev.destroyTexture(&c.tex)
	}
	clear(r.cacheRTs)
	if r.store != nil {
		for k := range r.store.atlasPages {
			for p := range r.store.atlasPages[k] {
				r.dev.destroyTexture(&r.store.atlasPages[k][p])
			}
		}
		for _, img := range r.store.images {
			r.dev.destroyTexture(&img)
		}
		for _, ext := range r.store.extImages {
			r.store.destroyTexs(&ext.tex, &ext.texUV, &ext.texV)
		}
		clear(r.store.images)
		clear(r.store.extImages)
		r.store.drainRetired(0, true)
		r.store.viewGen++
		r.store.lastImgEvict, r.store.lastExtEvict = 0, 0
	}
}

func (r *Renderer) Destroy() {
	if r == nil {
		return
	}
	r.destroyOnce.Do(func() {
		r.abortFrame()
		if !r.isOffscreen {
			if discardedSem, hadAcquired := r.acquirer.invalidate(); hadAcquired {
				r.drainOrReplaceAcquireSem(discardedSem, false)
			}
			r.acquirer.stop()
		}
		r.waitAllInFlight()
		if (r.isOffscreen && r.offscreenExported) || r.passExported || len(r.acqSems) > 0 || (runtime.GOOS == "darwin" && r.timelineVal.Load() > 0) {
			r.dev.waitIdle()
		}
		r.detachTexTimeline()
		r.pendingExportIDs = nil
		r.destroyed.Store(true)
		if r.dev != nil {
			r.dev.psoRetirer.Unregister(r, r.dev.destroyPipeline)
		}
		r.swap.destroyAll(r.dev)
		r.dev.destroyHandles(r.dev.dp.destroySemaphore, r.acqSems...)
		r.acqSems = nil
		for _, p := range [6]*vkTex{&r.offscreenTex, &r.depthTex, &r.scratchTex, &r.dstCopyTex, &r.blurPingTex, &r.selfCopyTex} {
			r.dev.destroyTexture(p)
		}
		for i := range r.tbdrTex {
			r.dev.destroyTexture(&r.tbdrTex[i])
		}
		r.destroyTexPool(&r.perGroupPool)
		r.destroyTexPool(&r.blurPool)
		r.destroyTexPool(&r.customBackPool)
		r.perGroupPool, r.blurPool, r.customBackPool = nil, nil, nil
		for _, e := range r.exportRTs {
			r.dev.destroyTexture(&e.tex)
		}
		clear(r.exportRTs)
		for _, c := range r.cacheRTs {
			r.dev.destroyTexture(&c.tex)
		}
		clear(r.cacheRTs)
		r.readbackBuf.destroy(r.dev)
		r.store.destroy()
		for i := range r.dsSlots {
			r.dev.destroyHandles(r.dev.dp.destroyDescriptorPool, r.dsSlots[i].pools...)
			r.dsSlots[i] = dsPoolSlot{}
			r.slots[i].destroy(r.dev)
		}
		r.dev.destroyHandles(r.dev.dp.destroySemaphore, r.timelineSem, r.exportSem)
		r.timelineSem, r.exportSem = 0, 0
	})
}

func (r *Renderer) exportTexDesc(t *vkTex, w, h int, sem vkSemaphore, val uint64) gpu.ExternalTextureDesc {
	f := [2]gpu.TextureFormat{gpu.TexFormatRGBA8Premul, gpu.TexFormatBGRA8Premul}[bool2Int(r.colorFmt == vkFormatB8G8R8A8Unorm)]
	return gpu.ExternalTextureDesc{Kind: gpu.ExternalHandleVkImage, Width: w, Height: h, Format: f, BackendHint: gpu.BackendVulkan, Handle: uintptr(t.img), AuxHandle: uintptr(t.view), SyncFence: uintptr(sem), SyncValue: val}
}

func (r *Renderer) ExportOffscreenTexture() (gpu.ExternalTextureDesc, bool) {
	if r == nil || !r.isOffscreen || r.offscreenTex.img == 0 {
		return gpu.ExternalTextureDesc{}, false
	}
	r.offscreenExported = true
	return r.exportTexDesc(&r.offscreenTex, r.width, r.height, r.timelineSem, r.lastSubmittedFence.Load()), true
}

func (r *Renderer) ExportPassTexture(exportID uint16) (gpu.ExternalTextureDesc, bool) {
	if r == nil || exportID == 0 || r.exportRTs[exportID] == nil || r.exportRTs[exportID].tex.img == 0 {
		return gpu.ExternalTextureDesc{}, false
	}
	r.passExported = true
	e := r.exportRTs[exportID]
	return r.exportTexDesc(&e.tex, e.w, e.h, r.exportSem, e.signalVal), true
}

func (r *Renderer) Readback(dst []byte) (int, int, int, bool) {
	if r == nil || !r.isOffscreen {
		return 0, 0, 0, false
	}
	return r.readbackTexture(&r.offscreenTex, r.width, r.height, dst)
}

func (r *Renderer) ReadbackExportPass(exportID uint16, dst []byte) (int, int, int, bool) {
	if r == nil || exportID == 0 || r.exportRTs[exportID] == nil {
		return 0, 0, 0, false
	}
	e := r.exportRTs[exportID]
	return r.readbackTexture(&e.tex, e.w, e.h, dst)
}

func (r *Renderer) readbackTexture(t *vkTex, w, h int, dst []byte) (int, int, int, bool) {
	stride, need := w*4, w*4*h
	if t == nil || t.img == 0 || w <= 0 || h <= 0 || len(dst) < need || r.dev == nil || r.dev.closed.Load() || r.dev.lost.Load() {
		return stride, w, h, false
	}
	if r.activeSlot != nil {
		_ = r.Present()
	}
	r.waitAllInFlight()
	if r.dev.lost.Load() {
		return stride, w, h, false
	}
	if _, ok := r.readbackBuf.ensure(r.dev, uint64(need), vkBufferUsageTransferDstBit, 0); !ok || r.readbackBuf.buf == 0 || r.readbackBuf.ptr == nil || r.readbackBuf.capBytes < uint64(need) {
		return stride, w, h, false
	}
	slot := &r.slots[r.curSlot]
	vkCall3NoPtr(r.dev.dp.resetCommandPool, r.dev.dev, uintptr(slot.cmdPool), 0)
	r.sc.cbi = vkCommandBufferBeginInfo{vkStructureTypeCommandBufferBeginInfo, 0, vkCommandBufferUsageOneTimeSubmitBit}
	if r.dev.vkErr("vkBeginCommandBuffer", vkCall2(r.dev.dp.beginCommandBuffer, slot.cmd, uintptr(unsafe.Pointer(&r.sc.cbi)))) != nil {
		return stride, w, h, false
	}
	cmdImageBarrier2With(&r.sc.imgBar, &r.sc.dep, r.dev, slot.cmd, t.img, vkImageAspectColorBit, t.layout, vkImageLayoutTransferSrcOptimal, vkPipelineStage2AllCommandsBit, vkAccess2ColorAttachmentWriteBit|vkAccess2ShaderWriteBit|vkAccess2TransferWriteBit, vkPipelineStage2AllTransferBit, vkAccess2TransferReadBit)
	bic := vkBufferImageCopy{ImageSubresource: vkImageSubresourceLayers{vkImageAspectColorBit, 0, 0, 1}, ImageExtent: vkExtent3D{uint32(w), uint32(h), 1}}
	vkCall6(r.dev.dp.cmdCopyImageToBuffer, slot.cmd, uintptr(t.img), vkImageLayoutTransferSrcOptimal, uintptr(r.readbackBuf.buf), 1, uintptr(unsafe.Pointer(&bic)))
	cmdImageBarrier2With(&r.sc.imgBar, &r.sc.dep, r.dev, slot.cmd, t.img, vkImageAspectColorBit, vkImageLayoutTransferSrcOptimal, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferReadBit, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
	if r.dev.vkErr("vkEndCommandBuffer", vkCall1(r.dev.dp.endCommandBuffer, slot.cmd)) != nil {
		return stride, w, h, false
	}
	val := r.timelineVal.Load() + 1
	r.sc.cbInfo = vkCommandBufferSubmitInfo{vkStructureTypeCommandBufferSubmitInfo, 0, uint64(slot.cmd)}
	r.sigSemInfos[0] = vkSemaphoreSubmitInfo{vkStructureTypeSemaphoreSubmitInfo, 0, r.timelineSem, val, vkPipelineStage2AllCommandsBit}
	r.sc.sub = vkSubmitInfo2{vkStructureTypeSubmitInfo2, 0, 0, 0, 1, uint64(uintptr(unsafe.Pointer(&r.sc.cbInfo))), 1, uint64(uintptr(unsafe.Pointer(&r.sigSemInfos[0])))}
	r.dev.queueMu.Lock()
	res := vkCall4(r.dev.dp.queueSubmit2, r.dev.queue, 1, uintptr(unsafe.Pointer(&r.sc.sub)), 0)
	r.dev.queueMu.Unlock()
	if r.dev.vkErr("vkQueueSubmit2", res) != nil {
		return stride, w, h, false
	}
	r.timelineVal.Store(val)
	r.lastSubmittedFence.Store(val)
	t.layout = vkImageLayoutShaderReadOnlyOptimal
	if r.waitTimeline(r.timelineSem, val) != nil {
		return stride, w, h, false
	}
	copy(dst[:need], unsafe.Slice((*byte)(r.readbackBuf.ptr), need))
	if t.fmt == vkFormatB8G8R8A8Unorm {
		for i := 0; i+3 < need; i += 4 {
			dst[i], dst[i+2] = dst[i+2], dst[i]
		}
	}
	return stride, w, h, true
}
