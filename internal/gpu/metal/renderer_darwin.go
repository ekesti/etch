//go:build darwin

package metal

import (
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/driver"
)

var log = logging.New("GPU").With("backend", "Metal")

const (
	maxTrackedDrawables    = 4
	maxTrackedBufferAge    = 4
	backdropReleaseFrames  = 120
	privateDowngradeFrames = 180
	unsetLoadAction        = ^uint64(0)
	spanFlagCustom         = uint8(1 << 0)
	spanFlagBackdrop       = uint8(1 << 1)
	spanFlagNonBackdrop    = uint8(1 << 2)
)

type waitEventRec struct {
	evt id
	val uint64
}

// Renderer executes GPUScene + RDGPlan on Metal 3.0/3.2 using c0-only FFI.
type cachedMetalRT struct {
	tex      transientTex
	gen      uint64
	scale    float32
	lastUsed uint64
}

type Renderer struct {
	dev                                                                                                                                                            *Device
	binds                                                                                                                                                          bindScratch
	isOffscreen, isIOSurface, wideGamut, needFullFrame, layerChanged, txMode, offscreenRendered, firstSent, hasCustomItems, motionActive, curSync, metalLayerOwned bool
	mainOpened, waitCompute, waitRenderFence, waitBlit, scratchCleared, uniBound, tbdrForcePrivate, mainPassStore, depthIsPrivate, memIsPrivate, layerBackdrop     bool
	lastUsedGPUCull                                                                                                                                                bool
	host                                                                                                                                                           driver.RenderHost
	metalLayer, fence, computeFence, blitFence, sharedEvent, mainRE, mainRPD, mainColorAtt, mainDepthAtt, mainColorTex, mainDepthTex                               id
	simpleRPD, simpleColorAtt, simpleColorTex, offscreenTex, depthTex, curCmd, curDrawable                                                                         id
	resSet                                                                                                                                                         *residencySet
	pixelFmt, mainColorLoad, mainDepthLoad, simpleLoad                                                                                                             uint64
	width, height, seenNext, curSlot, curLayerDepth, nextTexIdx, nextMetaIdx, frameBlurIdx, frameCustomBackIdx, noBackdropFrames, depthPrivateIdle, memPrivateIdle int
	backdropCount, lastQueriedSurfID, lastQueriedAge                                                                                                               uint32
	scale                                                                                                                                                          float32
	lastCPUEncodeUS, lastGPUDurationUS                                                                                                                             float64
	seenDrawableIDs                                                                                                                                                [maxTrackedDrawables]uint32
	seenDrawableSeq                                                                                                                                                [maxTrackedDrawables]uint64
	eventVal, frameSeq, startedSeq, completedSeq, renderGen                                                                                                        atomic.Uint64
	deviceLost, destroyed                                                                                                                                          atomic.Bool
	destroyOnce                                                                                                                                                    sync.Once
	curFrameSeq                                                                                                                                                    uint64
	slotSeqs                                                                                                                                                       [maxInFlight]uint64
	sceneUpload                                                                                                                                                    gpu.SceneUploadTracker
	store                                                                                                                                                          *stagedUploadStore
	atlasSync                                                                                                                                                      gpu.AtlasSync
	cpuCull                                                                                                                                                        scene.CPUDrawListBuilder
	drawList                                                                                                                                                       scene.CPUDrawList
	memColorTex, memColorAtt, boundMemTex                                                                                                                          [4]id
	offscreenIOSurf                                                                                                                                                uintptr
	zeroBuf, readbackBuf                                                                                                                                           umaBuffer
	scratchTex, dstCopyTex                                                                                                                                         transientTex
	customBackPool                                                                                                                                                 []transientTex
	blurPingTex                                                                                                                                                    transientTex
	blurPool                                                                                                                                                       []transientTex
	blurTargetSlot                                                                                                                                                 []int32
	perGroupRTs                                                                                                                                                    map[int32]*transientTex
	cacheRTs                                                                                                                                                       map[uint64]*cachedMetalRT
	cacheTargetHit                                                                                                                                                 []bool
	targetSkipped                                                                                                                                                  []bool
	exportRTs                                                                                                                                                      map[uint16]*exportRT
	pendingExportIDs                                                                                                                                               []uint16
	boundTexs                                                                                                                                                      [maxBoundTextures]id
	boundTexRIDs                                                                                                                                                   [maxBoundTextures]uint64
	boundTexW, boundTexH                                                                                                                                           [maxBoundTextures]uint32
	texMetasHost                                                                                                                                                   [64]texMetaGPU
	lastUni                                                                                                                                                        frameUniformsGPU
	cullPlan                                                                                                                                                       gpu.CullSpanPlan
	spanCullSpecs                                                                                                                                                  []scene.SpanCullSpec
	spanSpecial                                                                                                                                                    []uint8
	dirtyHost                                                                                                                                                      [][4]float32
	activeDirtyBuf                                                                                                                                                 []geom.RectF
	dirtyPxRects                                                                                                                                                   []image.Rectangle
	targetSlots                                                                                                                                                    []uint8
	waitEvents                                                                                                                                                     []waitEventRec
	lastTexReg                                                                                                                                                     *gpu.TextureRegistry
	texTimeline, lastMatRegID, lastMatEvictEpoch                                                                                                                   uint64
	slotRetireVals                                                                                                                                                 [maxInFlight]uint64
	slots                                                                                                                                                          [maxInFlight]frameSlot
	fetcher                                                                                                                                                        drawableFetcher
	lastPresentNS                                                                                                                                                  int64
	boundTexWarn                                                                                                                                                   gpu.WarnLimiter
	residency                                                                                                                                                      atomic.Int32
}

func (r *Renderer) residencyTier() driver.ResidencyTier {
	return driver.ResidencyTier(r.residency.Load())
}

func NewHostRenderer(host driver.RenderHost) (*Renderer, error) { return NewRenderer(nil, host) }
func NewOffscreenRenderer(w, h int, scale float32) (*Renderer, error) {
	return newOffscreenMode(nil, w, h, scale, false)
}
func NewIOSurfaceOffscreenRenderer(dev *Device, w, h int, scale float32) (*Renderer, error) {
	return newOffscreenMode(dev, w, h, scale, true)
}
func NewRenderer(dev *Device, host driver.RenderHost) (*Renderer, error) {
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	var err error
	if dev == nil {
		if dev, err = SharedDevice(); err != nil {
			return nil, err
		}
	}
	if host == nil || host.Native().MetalLayer == 0 {
		return nil, fmt.Errorf("metal: RenderHost or CAMetalLayer is nil")
	}
	w, h, scale := host.Size()
	scale = max(scale, 1)
	physW, physH, sync := max(int(math.Round(w*scale)), 1), max(int(math.Round(h*scale)), 1), uintptr(1)
	if os.Getenv("ETCH_UNCAPPED") == "1" {
		sync = 0
	}
	layer := id(host.Native().MetalLayer)
	for _, kv := range [7][2]uintptr{{uintptr(selSetDevice), uintptr(dev.mtlDev)}, {uintptr(selSetPixelFormat), uintptr(mtlPixelFormatBGRA8Unorm)}, {uintptr(selSetMaximumDrawableCount), 3}, {uintptr(selSetDisplaySyncEnabled), sync}, {uintptr(selSetFramebufferOnly), 1}, {uintptr(selSetAllowsNextDrawableTimeout), 1}, {uintptr(selSetPresentsWithTransaction), 1}} {
		msg1(layer, sel(kv[0]), kv[1])
	}
	setLayerColorSpaceSRGB(layer)
	setLayerDrawableSizeAtomic(layer, float64(physW), float64(physH))
	r := newRendererBase(dev, false, false, mtlPixelFormatBGRA8Unorm, physW, physH, float32(scale))
	msg0(layer, selRetain)
	r.host, r.metalLayer, r.metalLayerOwned, r.layerChanged, r.txMode = host, layer, true, true, true
	return r, nil
}
func newOffscreenMode(dev *Device, w, h int, scale float32, ioSurf bool) (*Renderer, error) {
	var err error
	if dev == nil {
		if dev, err = SharedDevice(); err != nil {
			return nil, err
		}
	}
	if scale <= 0 {
		scale = 1
	}
	r := newRendererBase(dev, true, ioSurf, mtlPixelFormatRGBA8Unorm, max(w, 1), max(h, 1), scale)
	if err = r.Resize(max(w, 1), max(h, 1), scale); err != nil {
		r.Destroy()
		return nil, err
	}
	return r, nil
}
func newRendererBase(dev *Device, offscreen, ioSurf bool, pf uint64, w, h int, scale float32) *Renderer {
	rs := newResidencySet(dev)
	store := newStagedUploadStoreWithMode(dev.mtlDev, useSharedMode(dev.mtlDev))
	store.resSet, store.queue = rs, dev.queue
	r := &Renderer{
		dev: dev, isOffscreen: offscreen, isIOSurface: ioSurf, pixelFmt: pf,
		mainColorLoad: unsetLoadAction, mainDepthLoad: unsetLoadAction, simpleLoad: unsetLoadAction,
		width: w, height: h, scale: scale,
		needFullFrame: true, resSet: rs, sharedEvent: msg0(dev.mtlDev, selNewSharedEvent),
		store: store, perGroupRTs: make(map[int32]*transientTex, 4), cacheRTs: make(map[uint64]*cachedMetalRT, 8), exportRTs: make(map[uint16]*exportRT, 4),
		targetSlots: make([]uint8, 64), blurTargetSlot: make([]int32, 64),
	}
	r.residency.Store(int32(driver.ResidencyActive))
	r.zeroBuf.ensureExact(dev.mtlDev, rs, 256)
	if r.zeroBuf.ptr != nil {
		clear(unsafe.Slice((*byte)(r.zeroBuf.ptr), 256))
	}
	for i := range r.slots {
		r.slots[i].fence = msg0(dev.mtlDev, selNewFence)
		r.slots[i].computeFence = msg0(dev.mtlDev, selNewFence)
		r.slots[i].blitFence = msg0(dev.mtlDev, selNewFence)
		r.slots[i].initWriteCombined()
	}
	dev.psoRetirer.Register(r)
	return r
}
func (r *Renderer) Caps() gpu.Caps {
	return gpu.Caps{
		Backend: gpu.BackendMetal, UnifiedMemory: r.dev != nil && r.dev.hasUnifiedMemory, PartialDamage: true, MemorylessStencil: true,
		BackdropBlur: true, NativeCompositor: true, WideGamut: r.wideGamut, ExternalTexture: true, ExternalYCbCr: true, SubtreeExport: true,
		CustomShaders: true, HasResidencySet: r.resSet.active(), SupportsComputeROIBlur: true,
		MaxMemorylessDepth: gpu.DefaultMaxMemorylessDepth, IMRScratchBudgetBytes: gpu.DefaultIMRScratchBudgetBytes,
		MaxTextureSize: 16384, MaxInFlight: maxInFlight, HardwareMSAA: 1,
	}
}
func (r *Renderer) LastGPUDurationUS() float64 { return r.lastGPUDurationUS }
func (r *Renderer) LastCPUEncodeUS() float64   { return r.lastCPUEncodeUS }
func (r *Renderer) SetMotionActive(a bool) {
	if r != nil {
		r.motionActive = a
	}
}
func (r *Renderer) inLiveResize() bool {
	if r != nil && r.host != nil {
		if lr, ok := r.host.(interface{ InLiveResize() bool }); ok {
			return lr.InLiveResize()
		}
	}
	return false
}
func (r *Renderer) Ready(wake func()) bool {
	return r == nil || r.isOffscreen || r.metalLayer == 0 || r.residencyTier() != driver.ResidencyActive || r.layerChanged || r.inLiveResize() || r.fetcher.ready(r.metalLayer, wake)
}
func (r *Renderer) lookupDrawableAge(surfID uint32, curSeq uint64) uint32 {
	if surfID == 0 {
		return 0
	}
	for i, id := range r.seenDrawableIDs {
		if id == surfID && r.seenDrawableSeq[i] != 0 && r.seenDrawableSeq[i] <= curSeq && curSeq-r.seenDrawableSeq[i]+1 <= maxTrackedBufferAge {
			return uint32(curSeq-r.seenDrawableSeq[i]) + 1
		}
	}
	return 0
}
func (r *Renderer) conservativeBufferAge(curSeq uint64) uint32 {
	var maxAge uint32
	for i, id := range r.seenDrawableIDs {
		if id == 0 || r.seenDrawableSeq[i] == 0 || r.seenDrawableSeq[i] > curSeq {
			continue
		}
		if delta := curSeq - r.seenDrawableSeq[i] + 1; delta <= maxTrackedBufferAge && uint32(delta) > maxAge {
			maxAge = uint32(delta)
		}
	}
	return maxAge
}
func (r *Renderer) BufferAge() uint32 {
	r.lastQueriedSurfID, r.lastQueriedAge = 0, 0
	if r.needFullFrame || r.layerChanged || r.txMode || r.inLiveResize() {
		return 0
	}
	if r.isOffscreen {
		if r.offscreenRendered && r.offscreenTex != 0 {
			return 1
		}
		return 0
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	curSeq := r.frameSeq.Load()
	tex, fetching := r.fetcher.peekOrAcquireTexture(r.metalLayer)
	if tex != 0 {
		if surfID := textureIOSurfaceID(tex); surfID != 0 {
			if age := r.lookupDrawableAge(surfID, curSeq); age > 0 {
				r.lastQueriedSurfID, r.lastQueriedAge = surfID, age
				return age
			}
		}
		return 0
	}
	if fetching {
		if age := r.conservativeBufferAge(curSeq); age > 0 {
			r.lastQueriedAge = age
			return age
		}
	}
	return 0
}

// PostPresentBufferAge implements gpu.PostPresentAgeReporter without eagerly
// acquiring a CAMetalDrawable while idle or returning 0 during async prefetch.
func (r *Renderer) PostPresentBufferAge() uint32 {
	if r.needFullFrame || r.layerChanged || r.txMode || r.inLiveResize() {
		return 0
	}
	if r.isOffscreen {
		if r.offscreenRendered && r.offscreenTex != 0 {
			return 1
		}
		return 0
	}
	curSeq := r.frameSeq.Load()
	if tex := r.fetcher.peekTexture(r.metalLayer); tex != 0 {
		runtime.LockOSThread()
		pool := poolPush()
		surfID := textureIOSurfaceID(tex)
		poolPop(pool)
		runtime.UnlockOSThread()
		return r.lookupDrawableAge(surfID, curSeq)
	}
	return r.conservativeBufferAge(curSeq)
}
func (r *Renderer) Resize(width, height int, scale float32) error {
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	width, height = max(width, 1), max(height, 1)
	scaleChanged := scale > 0 && scale != r.scale
	if scale > 0 {
		r.scale = scale
	}
	sameSize := width == r.width && height == r.height && (!r.isOffscreen || r.offscreenTex != 0)
	if sameSize && !scaleChanged {
		return nil
	}
	if !r.isOffscreen {
		r.fetcher.drain()
		if r.metalLayer != 0 {
			setLayerDrawableSizeAtomic(r.metalLayer, float64(width), float64(height))
			r.layerChanged = true
		}
		if sameSize {
			return nil
		}
	}
	r.waitAllInFlight()
	if r.deviceLost.Load() {
		return gpu.ErrDeviceLost
	}
	r.width, r.height, r.seenDrawableIDs, r.seenDrawableSeq, r.seenNext, r.lastQueriedSurfID, r.lastQueriedAge, r.needFullFrame, r.offscreenRendered = width, height, [maxTrackedDrawables]uint32{}, [maxTrackedDrawables]uint64{}, 0, 0, 0, true, false
	r.clearPassDescriptorTextures(true)
	r.releaseSizeTargets()
	r.releaseBlurAndGroupTargets()
	r.releaseTransientTargets()
	if !r.isOffscreen {
		return nil
	}
	if !r.isIOSurface {
		r.offscreenTex = createTexture2DWithSwizzle(r.dev.mtlDev, r.pixelFmt, width, height, mtlStorageModePrivate, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead, 0)
		r.resSet.add(r.offscreenTex)
		return nil
	}
	surf := CreateRGBAIOSurface(width, height)
	tex := createIOSurfaceTexture2D(r.dev.mtlDev, r.pixelFmt, width, height, surf, 0)
	if surf == 0 || tex == 0 {
		cfRelease(surf)
		return fmt.Errorf("metal: IOSurface offscreen %dx%d failed", width, height)
	}
	r.offscreenIOSurf, r.offscreenTex = surf, tex
	r.resSet.add(tex)
	return nil
}
func (r *Renderer) releaseSizeTargets() {
	for _, p := range [6]*id{&r.depthTex, &r.offscreenTex, &r.memColorTex[0], &r.memColorTex[1], &r.memColorTex[2], &r.memColorTex[3]} {
		r.resSet.releaseTex(*p)
		*p = 0
	}
	r.depthIsPrivate, r.memIsPrivate, r.depthPrivateIdle, r.memPrivateIdle = false, false, 0, 0
	cfRelease(r.offscreenIOSurf)
	r.offscreenIOSurf = 0
}
func (r *Renderer) releaseBlurAndGroupTargets() {
	r.resSet.releaseTex(r.blurPingTex.tex)
	r.blurPingTex = transientTex{}
	for i := range r.blurPool {
		r.resSet.releaseTex(r.blurPool[i].tex)
	}
	r.blurPool = r.blurPool[:0]
	clear(r.blurTargetSlot)
	r.frameBlurIdx = 0
	for _, pgt := range r.perGroupRTs {
		r.resSet.releaseTex(pgt.tex)
	}
	clear(r.perGroupRTs)
	for _, crt := range r.cacheRTs {
		r.resSet.releaseTex(crt.tex.tex)
	}
	clear(r.cacheRTs)
}
func (r *Renderer) releaseTransientTargets() {
	r.resSet.releaseTex(r.scratchTex.tex)
	r.resSet.releaseTex(r.dstCopyTex.tex)
	for i := range r.customBackPool {
		r.resSet.releaseTex(r.customBackPool[i].tex)
	}
	r.customBackPool = r.customBackPool[:0]
	r.frameCustomBackIdx = 0
	r.scratchTex, r.dstCopyTex = transientTex{}, transientTex{}
	r.readbackBuf.destroy(r.resSet)
}
func (r *Renderer) trimIdleTransients(seq uint64) {
	const idleFrames = 120
	if seq&63 != 0 {
		return
	}
	for i := range r.blurPool {
		if bt := &r.blurPool[i]; bt.tex != 0 && seq > bt.frameSeq && seq-bt.frameSeq >= idleFrames {
			r.store.retireObj(bt.tex)
			*bt = transientTex{}
		}
	}
	for i := range r.customBackPool {
		if cb := &r.customBackPool[i]; cb.tex != 0 && seq > cb.frameSeq && seq-cb.frameSeq >= idleFrames {
			r.store.retireObj(cb.tex)
			*cb = transientTex{}
		}
	}
	if r.blurPingTex.tex != 0 && seq > r.blurPingTex.frameSeq && seq-r.blurPingTex.frameSeq >= idleFrames {
		r.store.retireObj(r.blurPingTex.tex)
		r.blurPingTex = transientTex{}
	}
	for k, pgt := range r.perGroupRTs {
		if pgt.tex != 0 && seq > pgt.frameSeq && seq-pgt.frameSeq >= idleFrames {
			r.store.retireObj(pgt.tex)
			delete(r.perGroupRTs, k)
		}
	}
	for k, crt := range r.cacheRTs {
		if crt.tex.tex != 0 && seq > crt.lastUsed && seq-crt.lastUsed >= idleFrames {
			r.store.retireObj(crt.tex.tex)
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
		if crt := r.cacheRTs[oldestKey]; crt != nil && crt.tex.tex != 0 {
			r.store.retireObj(crt.tex.tex)
		}
		delete(r.cacheRTs, oldestKey)
	}
}
func (r *Renderer) SetResidency(tier gpu.ResidencyTier) {
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	r.residency.Store(int32(tier))
	needWait := tier >= driver.ResidencyTier1B
	if tier == driver.ResidencyTier1A && r.store != nil {
		// Elide GPU pipeline stall on Tier1A when no staging buffer exceeds the
		// idle threshold and no volatile atlas needs reclamation (METAL-16).
		needWait = r.store.hasVolatileAtlas
		for i := range maxInFlight {
			if r.store.stageBuf[i].capBytes > maxIdleStagingBytes {
				needWait = true
				break
			}
		}
	}
	if tier != driver.ResidencyActive {
		if !r.isOffscreen {
			r.fetcher.discardAsync()
		}
		if needWait {
			r.waitAllInFlight()
		}
	}
	if tier >= driver.ResidencyHidden {
		// Detach residency set from the shared queue BEFORE marking buffers/textures
		// volatile so sibling windows on dev.queue never keep volatile resources resident (METAL-07).
		r.resSet.detach()
		r.clearPassDescriptorTextures(true)
		r.releaseBlurAndGroupTargets()
		r.releaseTransientTargets()
		if r.depthTex != 0 && r.depthIsPrivate {
			r.resSet.releaseTex(r.depthTex)
			r.depthTex, r.depthIsPrivate, r.depthPrivateIdle = 0, false, 0
		}
		if r.memIsPrivate {
			for i := range r.memColorTex {
				r.resSet.releaseTex(r.memColorTex[i])
				r.memColorTex[i] = 0
			}
			r.memIsPrivate, r.memPrivateIdle = false, 0
		}
		if r.setLayerBackdrop(false) {
			r.layerChanged = true
		}
		for i := range r.slots {
			for _, b := range r.slots[i].allBufs() {
				if b.buf != 0 {
					setVolatile(b.buf, &b.volatile, true)
					r.resSet.remove(b.buf)
				}
			}
		}
	}
	if _, needResync := applyResidency(tier, r.frameSeq.Load(), r.store, &r.atlasSync); needResync {
		r.needFullFrame = true
	}
	if tier < driver.ResidencyHidden {
		r.resSet.ensureAttached()
	}
}

// ResetSession implements gpu.SessionResetter for Process B reload transitions
// without recreating the persistent CAMetalLayer or device.
func (r *Renderer) ResetSession() {
	if r == nil {
		return
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	// Abort any uncommitted command buffer before tearing down textures (METAL-14 / MT-15).
	if r.curCmd != 0 {
		if r.store != nil {
			r.store.endBlitIfOpen()
			r.store.activeCmd = 0
		}
		releaseObj(r.curCmd)
		releaseObj(r.curDrawable)
		r.curCmd, r.curDrawable, r.curSync = 0, 0, false
		r.slotSeqs[r.curSlot] = 0
		r.slotRetireVals[r.curSlot] = 0
		r.pendingExportIDs = r.pendingExportIDs[:0]
		r.setRenderBusy(false)
	}
	if !r.isOffscreen {
		r.fetcher.drain()
	}
	r.waitAllInFlight()
	r.detachTexTimeline()
	r.lastMatRegID, r.lastMatEvictEpoch = 0, 0
	r.needFullFrame, r.firstSent, r.offscreenRendered, r.seenNext, r.lastQueriedSurfID, r.lastQueriedAge = true, false, false, 0, 0, 0
	r.seenDrawableIDs, r.seenDrawableSeq = [maxTrackedDrawables]uint32{}, [maxTrackedDrawables]uint64{}
	r.sceneUpload.Reset()
	for i := range r.slots {
		r.slots[i].upload.Invalidate()
		if r.slots[i].texSlotMap.volatile {
			r.slots[i].texSlotMap.destroy(r.resSet)
			r.slots[i].texSlotClear = r.slots[i].texSlotClear[:0]
		} else if r.slots[i].texSlotMap.ptr != nil && r.slots[i].texSlotMap.capBytes >= 65536*2 && len(r.slots[i].texSlotClear) > 0 {
			sm := unsafe.Slice((*uint16)(r.slots[i].texSlotMap.ptr), 65536)
			for _, k := range r.slots[i].texSlotClear {
				sm[k] = 0
			}
			r.slots[i].texSlotClear = r.slots[i].texSlotClear[:0]
		}
	}
	r.atlasSync.Reset()
	r.clearPassDescriptorTextures(true)
	for _, p := range [5]*id{&r.depthTex, &r.memColorTex[0], &r.memColorTex[1], &r.memColorTex[2], &r.memColorTex[3]} {
		r.resSet.releaseTex(*p)
		*p = 0
	}
	r.depthIsPrivate, r.memIsPrivate, r.depthPrivateIdle, r.memPrivateIdle = false, false, 0, 0
	r.releaseBlurAndGroupTargets()
	r.releaseTransientTargets()
	for _, ert := range r.exportRTs {
		r.resSet.releaseTex(ert.tex)
		cfRelease(ert.iosurf)
	}
	clear(r.exportRTs)
	r.pendingExportIDs = r.pendingExportIDs[:0]
	if r.store != nil {
		r.store.endBlitIfOpen()
		r.store.activeCmd = 0
		for k := range r.store.atlasPages {
			for p := range r.store.atlasPages[k] {
				r.store.resSet.releaseTex(r.store.atlasPages[k][p].tex)
			}
			r.store.atlasPages[k] = [maxTrackedAtlasPages]gpuAtlasPage{}
		}
		for _, img := range r.store.images {
			r.store.resSet.releaseTex(img.tex)
		}
		for _, ext := range r.store.extImages {
			r.store.retireExt(ext)
		}
		clear(r.store.images)
		clear(r.store.extImages)
		for i := range maxInFlight {
			r.store.drainSlot(i)
		}
		r.store.lastEvictEpoch, r.store.lastExtEvictEpoch = 0, 0
	}
	r.resSet.commit()
}
func (r *Renderer) Destroy() {
	if r == nil {
		return
	}
	r.destroyOnce.Do(func() {
		runtime.LockOSThread()
		pool := poolPush()
		defer func() { poolPop(pool); runtime.UnlockOSThread() }()
		if !r.isOffscreen {
			r.fetcher.stop()
		}
		if r.curCmd != 0 {
			r.pendingExportIDs = r.pendingExportIDs[:0]
			r.setRenderBusy(false)
		}
		r.waitAllInFlight()
		r.detachTexTimeline()
		r.destroyed.Store(true)
		r.setRenderBusy(false)
		if r.dev != nil {
			r.dev.psoRetirer.Unregister(r, releaseCustomPSO)
		}
		r.clearPassDescriptorTextures(true)
		r.releaseSizeTargets()
		r.releaseBlurAndGroupTargets()
		r.releaseTransientTargets()
		for _, ert := range r.exportRTs {
			r.resSet.releaseTex(ert.tex)
			cfRelease(ert.iosurf)
		}
		clear(r.exportRTs)
		for i := range r.slots {
			r.slots[i].destroy(r.resSet)
		}
		r.zeroBuf.destroy(r.resSet)
		if r.store != nil {
			r.store.destroy()
		}
		r.resSet.destroy()
		for _, p := range [5]*id{&r.curDrawable, &r.curCmd, &r.sharedEvent, &r.mainRPD, &r.simpleRPD} {
			releaseObj(*p)
			*p = 0
		}
		if r.metalLayerOwned && r.metalLayer != 0 {
			releaseObj(r.metalLayer)
		}
		r.metalLayer, r.metalLayerOwned = 0, false
		r.fence, r.computeFence, r.blitFence = 0, 0, 0
		r.curSync = false
	})
}
func (r *Renderer) stageExportSignal(cmd id) uint64 {
	if len(r.pendingExportIDs) == 0 || r.sharedEvent == 0 {
		return 0
	}
	ev := r.eventVal.Add(1)
	msg2(cmd, selEncodeSignalEventValue, uintptr(r.sharedEvent), uintptr(ev))
	return ev
}
func (r *Renderer) publishPendingExports(ev uint64) {
	if ev != 0 {
		for _, expID := range r.pendingExportIDs {
			if ert := r.exportRTs[expID]; ert != nil {
				ert.signalVal = ev
			}
		}
	}
	r.pendingExportIDs = r.pendingExportIDs[:0]
}
func (r *Renderer) Present() error {
	if r.curCmd == 0 {
		if r != nil && r.deviceLost.Load() {
			return gpu.ErrDeviceLost
		}
		return nil
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	cmd, drawable, sync := r.curCmd, r.curDrawable, r.curSync
	r.curCmd, r.curDrawable, r.curSync = 0, 0, false
	if r.store != nil {
		r.store.activeCmd = 0
	}
	ev := r.stageExportSignal(cmd)
	r.resSet.commit()
	if r.isOffscreen {
		msg0(cmd, selCommit)
		r.publishPendingExports(ev)
		r.setRenderBusy(false)
		r.finishSlot(r.curSlot, cmd)
		releaseObj(drawable)
	} else {
		if drawable != 0 {
			r.layerChanged = false
			if !sync {
				msg1(cmd, selPresentDrawable, uintptr(drawable))
			}
		}
		msg0(cmd, selCommit)
		r.publishPendingExports(ev)
		r.setRenderBusy(false)
		if drawable != 0 && sync {
			msg0(cmd, selWaitUntilScheduled)
			msg0(drawable, selPresent)
		}
		releaseObj(drawable)
		r.slots[r.curSlot].cmd, r.curSlot = cmd, (r.curSlot+1)%maxInFlight
		nowNS := time.Now().UnixNano()
		if !sync && !r.inLiveResize() && r.metalLayer != 0 && (r.motionActive || (r.lastPresentNS != 0 && nowNS-r.lastPresentNS <= int64(250*time.Millisecond))) {
			r.fetcher.start(r.metalLayer)
		}
		r.lastPresentNS = nowNS
	}
	if !r.isOffscreen {
		r.clearPassDescriptorTextures(false)
	}
	if r.host != nil && !r.firstSent {
		r.firstSent = true
		r.host.FirstFrame()
	}
	if r.deviceLost.Load() {
		return gpu.ErrDeviceLost
	}
	return nil
}
func (r *Renderer) setRenderBusy(busy bool) {
	if r != nil && (r.renderGen.Load()&1 == 1) != busy {
		r.renderGen.Add(1)
	}
}
func (r *Renderer) ensureTexTimeline(reg *gpu.TextureRegistry) uint64 {
	if reg == nil {
		if r.store != nil {
			r.store.texTimeline = 0
		}
		return 0
	}
	if r.lastTexReg == reg && r.texTimeline != 0 {
		if r.store != nil {
			r.store.texTimeline = r.texTimeline
		}
		return r.texTimeline
	}
	if r.lastTexReg != nil && r.lastTexReg != reg {
		r.waitAllInFlight()
		r.detachTexTimeline()
	}
	r.lastTexReg = reg
	r.texTimeline = reg.RegisterTimeline()
	if r.store != nil {
		r.store.texTimeline = r.texTimeline
	}
	return r.texTimeline
}
func (r *Renderer) detachTexTimeline() {
	if r.lastTexReg != nil && r.texTimeline != 0 {
		r.lastTexReg.UnregisterTimeline(r.texTimeline)
	}
	r.lastTexReg, r.texTimeline = nil, 0
	if r.store != nil {
		r.store.texTimeline = 0
	}
}
func (r *Renderer) FrameFenceState() (uint64, uint64, uint64, bool) {
	return r.renderGen.Load(), r.startedSeq.Load(), r.completedSeq.Load(), !r.destroyed.Load()
}
func (r *Renderer) markCompleted(seq uint64) {
	for cur := r.completedSeq.Load(); seq > cur && !r.completedSeq.CompareAndSwap(cur, seq); cur = r.completedSeq.Load() {
	}
}
func (r *Renderer) finishSlot(slotIdx int, cmd id) {
	r.finishCmd(cmd)
	if s := r.slotSeqs[slotIdx]; s != 0 {
		r.slotSeqs[slotIdx] = 0
		r.markCompleted(s)
		if r.dev != nil {
			r.dev.psoRetirer.Drain(false, releaseCustomPSO)
		}
	}
	if r.lastTexReg != nil && r.slotRetireVals[slotIdx] != 0 {
		r.lastTexReg.CompleteTimeline(r.texTimeline, r.slotRetireVals[slotIdx])
		r.slotRetireVals[slotIdx] = 0
	}
}
func (r *Renderer) checkCmdStatus(cmd id) bool {
	if cmd == 0 {
		return true
	}
	if status := uint64(msg0(cmd, selStatus)); status == mtlCommandBufferStatusError {
		errObj := msg0(cmd, selError)
		log.Error("command buffer failed", "error", nsErrorMessage(errObj))
		r.deviceLost.Store(true)
		return false
	}
	return true
}
func (r *Renderer) finishCmd(cmd id) {
	if cmd != 0 {
		msg0(cmd, selWaitUntilCompleted)
		r.checkCmdStatus(cmd)
		if t0, t1 := msgF64(cmd, selGPUStartTime), msgF64(cmd, selGPUEndTime); t1 > t0 {
			r.lastGPUDurationUS = (t1 - t0) * 1e6
		}
		releaseObj(cmd)
	}
}
func (r *Renderer) waitAllInFlight() {
	for k := range maxInFlight {
		i := (r.curSlot + k) % maxInFlight
		r.finishSlot(i, r.slots[i].cmd)
		r.slots[i].cmd = 0
	}
	if r.curCmd == 0 {
		r.markCompleted(r.startedSeq.Load())
		if r.dev != nil {
			r.dev.psoRetirer.Drain(false, releaseCustomPSO)
		}
	}
}
func extDesc(tex id, iosurf uintptr, w, h int, f gpu.TextureFormat, evt id, sig uint64) (gpu.ExternalTextureDesc, bool) {
	if tex == 0 || w <= 0 || h <= 0 {
		return gpu.ExternalTextureDesc{}, false
	}
	k, hdl := [2]gpu.ExternalHandleKind{gpu.ExternalHandleMTLTexture, gpu.ExternalHandleIOSurface}[bool2Int(iosurf != 0)], uintptr(tex)
	if iosurf != 0 {
		hdl = iosurf
	}
	return gpu.ExternalTextureDesc{Kind: k, Width: w, Height: h, Format: f, BackendHint: gpu.BackendMetal, Handle: hdl, SyncFence: uintptr(evt), SyncValue: sig}, true
}
func (r *Renderer) ExportOffscreenTexture() (gpu.ExternalTextureDesc, bool) {
	if r == nil || !r.isOffscreen {
		return gpu.ExternalTextureDesc{}, false
	}
	return extDesc(r.offscreenTex, r.offscreenIOSurf, r.width, r.height, [2]gpu.TextureFormat{gpu.TexFormatRGBA8Premul, gpu.TexFormatBGRA8Premul}[bool2Int(r.pixelFmt == mtlPixelFormatBGRA8Unorm)], 0, 0)
}
func (r *Renderer) ExportPassTexture(exportID uint16) (gpu.ExternalTextureDesc, bool) {
	if r == nil || exportID == 0 || r.exportRTs[exportID] == nil {
		return gpu.ExternalTextureDesc{}, false
	}
	rt := r.exportRTs[exportID]
	return extDesc(rt.tex, rt.iosurf, rt.w, rt.h, gpu.TexFormatBGRA8Premul, r.sharedEvent, rt.signalVal)
}
func (r *Renderer) ReadbackExportPass(exportID uint16, dst []byte) (int, int, int, bool) {
	if r == nil || exportID == 0 || r.exportRTs[exportID] == nil {
		return 0, 0, 0, false
	}
	rt := r.exportRTs[exportID]
	return r.readbackTexture(rt.tex, rt.w, rt.h, true, dst)
}
func (r *Renderer) Readback(dst []byte) (int, int, int, bool) {
	if r == nil || !r.isOffscreen {
		return 0, 0, 0, false
	}
	return r.readbackTexture(r.offscreenTex, r.width, r.height, r.pixelFmt == mtlPixelFormatBGRA8Unorm, dst)
}
func (r *Renderer) readbackTexture(tex id, w, h int, swapRB bool, dst []byte) (int, int, int, bool) {
	stride, need := w*4, w*4*h
	if tex == 0 || w <= 0 || h <= 0 || len(dst) < need {
		return stride, w, h, false
	}
	if r.curCmd != 0 {
		_ = r.Present()
	} else {
		r.waitAllInFlight()
	}
	if r.deviceLost.Load() {
		return stride, w, h, false
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	r.resSet.ensureAttached()
	r.readbackBuf.ensureExact(r.dev.mtlDev, r.resSet, uint64(need))
	r.resSet.commit()
	cmd := msg0(r.dev.queue, selCommandBuffer)
	if cmd == 0 {
		r.deviceLost.Store(true)
		return stride, w, h, false
	}
	blit := msg0(cmd, selBlitCommandEncoder)
	blitCopyTextureToBuffer(blit, tex, 0, 0, mtlOrigin{}, mtlSize{uint64(w), uint64(h), 1}, r.readbackBuf.buf, 0, uint64(stride), uint64(need))
	msg0(blit, selEndEncoding)
	msg0(cmd, selCommit)
	msg0(cmd, selWaitUntilCompleted)
	if !r.checkCmdStatus(cmd) {
		return stride, w, h, false
	}
	copy(dst[:need], unsafe.Slice((*byte)(r.readbackBuf.ptr), need))
	if need > 1<<20 {
		msg1(r.readbackBuf.buf, selSetPurgeableState, uintptr(mtlPurgeableStateEmpty))
		r.readbackBuf.destroy(r.resSet)
		r.resSet.commit()
	}
	if swapRB {
		for i := 0; i+3 < need; i += 4 {
			dst[i], dst[i+2] = dst[i+2], dst[i]
		}
	}
	return stride, w, h, true
}
func (r *Renderer) clearPassDescriptorTextures(all bool) {
	for i, a := range [7]id{r.mainColorAtt, r.simpleColorAtt, r.mainDepthAtt, r.memColorAtt[0], r.memColorAtt[1], r.memColorAtt[2], r.memColorAtt[3]} {
		if (i < 2 || all) && a != 0 {
			msg1(a, selSetTexture, 0)
		}
	}
	r.mainColorTex, r.simpleColorTex, r.mainColorLoad, r.simpleLoad = 0, 0, unsetLoadAction, unsetLoadAction
	if all {
		r.boundMemTex, r.mainDepthTex, r.mainDepthLoad = [4]id{}, 0, unsetLoadAction
	}
}
func allocPassAtt(rpd id, idx int, store uint64) id {
	att := msg1(msg0(rpd, selColorAttachments), selObjectAtIndexedSubscript, uintptr(idx))
	msg1(att, selSetStoreAction, uintptr(store))
	return att
}
func setPassAtt(att id, curTex *id, wantTex id, curLoad *uint64, wantLoad uint64) {
	if *curTex != wantTex {
		msg1(att, selSetTexture, uintptr(wantTex))
		*curTex = wantTex
	}
	if *curLoad != wantLoad {
		msg1(att, selSetLoadAction, uintptr(wantLoad))
		*curLoad = wantLoad
	}
}
func (r *Renderer) setLayerBackdrop(on bool) bool {
	if r == nil || r.isOffscreen || r.metalLayer == 0 || r.layerBackdrop == on {
		return false
	}
	fbOnly := uintptr(1)
	if on {
		fbOnly = 0
	}
	if clsCATransaction != 0 {
		msg0(id(clsCATransaction), selBegin)
		msg1(id(clsCATransaction), selSetDisableActions, 1)
		msg1(r.metalLayer, selSetFramebufferOnly, fbOnly)
		msg0(id(clsCATransaction), selCommit)
	} else {
		msg1(r.metalLayer, selSetFramebufferOnly, fbOnly)
	}
	r.layerBackdrop = on
	if !on {
		r.noBackdropFrames = 0
	}
	return true
}
func (r *Renderer) updatePrivateStorageHysteresis(tbdrAtts int) {
	if r.mainPassStore {
		r.depthPrivateIdle = 0
	} else if r.depthIsPrivate {
		r.depthPrivateIdle++
		if r.depthPrivateIdle >= privateDowngradeFrames {
			if r.depthTex != 0 {
				if r.mainDepthAtt != 0 {
					msg1(r.mainDepthAtt, selSetTexture, 0)
				}
				r.store.retireObj(r.depthTex)
				r.depthTex = 0
				r.mainDepthTex = 0
			}
			r.depthIsPrivate, r.depthPrivateIdle = false, 0
		}
	}
	if tbdrAtts > 0 && r.tbdrForcePrivate {
		r.memPrivateIdle = 0
	} else if r.memIsPrivate {
		r.memPrivateIdle++
		if r.memPrivateIdle >= privateDowngradeFrames {
			for i := range 4 {
				if r.memColorTex[i] != 0 {
					if r.memColorAtt[i] != 0 {
						msg1(r.memColorAtt[i], selSetTexture, 0)
					}
					r.store.retireObj(r.memColorTex[i])
					r.memColorTex[i] = 0
					r.boundMemTex[i] = 0
				}
			}
			r.memIsPrivate, r.memPrivateIdle = false, 0
		}
	}
}
func (r *Renderer) beginMainRenderPass(cmd, targetTex id, w, h int, cLoad uint64, cc [4]float32, dLoad uint64, tbdrAtts int) id {
	if r.mainRPD == 0 {
		r.mainRPD = msg0(msg0(id(clsMTLRenderPassDescriptor), selAlloc), selInit)
		r.mainColorAtt, r.mainDepthAtt = allocPassAtt(r.mainRPD, 0, mtlStoreActionStore), msg0(r.mainRPD, selDepthAttachment)
		msg1(r.mainDepthAtt, selSetStoreAction, uintptr(mtlStoreActionDontCare))
		for i := range 4 {
			r.memColorAtt[i] = allocPassAtt(r.mainRPD, i+1, mtlStoreActionDontCare)
			msg1(r.memColorAtt[i], selSetLoadAction, uintptr(mtlLoadActionDontCare))
		}
	}
	var dTex id
	depthStore := uint64(mtlStoreActionDontCare)
	if dLoad != 0 {
		// Upgrade Memoryless -> Private immediately when store is required; keep Private
		// across animation start/end (with hysteresis in updatePrivateStorageHysteresis)
		// while still using StoreActionDontCare when !mainPassStore for TBDR efficiency.
		if r.depthTex != 0 && r.mainPassStore && !r.depthIsPrivate {
			if r.mainDepthAtt != 0 {
				msg1(r.mainDepthAtt, selSetTexture, 0)
			}
			r.store.retireObj(r.depthTex)
			r.depthTex = 0
			r.mainDepthTex = 0
		}
		if r.depthTex == 0 {
			wantPriv := r.mainPassStore || r.depthIsPrivate
			sm := uint64(mtlStorageModeMemoryless)
			if wantPriv {
				sm = mtlStorageModePrivate
			}
			r.depthTex = createTexture2DWithSwizzle(r.dev.mtlDev, mtlPixelFormatDepth32Float, w, h, sm, mtlTextureUsageRenderTarget, 0)
			r.depthIsPrivate = wantPriv
		}
		dTex = r.depthTex
		if r.mainPassStore {
			depthStore = mtlStoreActionStore
		}
	} else {
		dLoad = mtlLoadActionDontCare
	}
	msg1(r.mainDepthAtt, selSetStoreAction, uintptr(depthStore))
	setPassAtt(r.mainColorAtt, &r.mainColorTex, targetTex, &r.mainColorLoad, cLoad)
	setPassAtt(r.mainDepthAtt, &r.mainDepthTex, dTex, &r.mainDepthLoad, dLoad)
	if cLoad == mtlLoadActionClear {
		setClearColor(r.mainColorAtt, float64(cc[0]), float64(cc[1]), float64(cc[2]), float64(cc[3]))
	}
	if dLoad == mtlLoadActionClear {
		setClearDepth(r.mainDepthAtt, 1.0)
	}
	// Only upgrade existing Memoryless attachments to Private when required. Keep Private
	// attachments alive across tbdrAtts==0 and !tbdrForcePrivate transitions until hysteresis
	// expires, detaching unused slots and keeping Load/Store DontCare for TBDR bandwidth.
	if tbdrAtts > 0 && r.tbdrForcePrivate && !r.memIsPrivate {
		for i := range 4 {
			if r.memColorTex[i] != 0 {
				if r.memColorAtt[i] != 0 {
					msg1(r.memColorAtt[i], selSetTexture, 0)
				}
				r.store.retireObj(r.memColorTex[i])
				r.memColorTex[i] = 0
				r.boundMemTex[i] = 0
			}
		}
		r.memIsPrivate = true
	}
	memSM, memUsage := uint64(mtlStorageModeMemoryless), uint64(mtlTextureUsageRenderTarget)
	if r.memIsPrivate {
		memSM, memUsage = mtlStorageModePrivate, mtlTextureUsageRenderTarget|mtlTextureUsageShaderRead
	}
	memLoad, memStore := uint64(mtlLoadActionDontCare), uint64(mtlStoreActionDontCare)
	if r.tbdrForcePrivate {
		memLoad, memStore = mtlLoadActionLoad, mtlStoreActionStore
		if cLoad == mtlLoadActionClear {
			memLoad = mtlLoadActionClear
		}
	}
	addedMem := false
	for i := range 4 {
		var want id
		slotLoad, slotStore := uint64(mtlLoadActionDontCare), uint64(mtlStoreActionDontCare)
		if i < tbdrAtts {
			if r.memColorTex[i] == 0 {
				r.memColorTex[i] = createTexture2DWithSwizzle(r.dev.mtlDev, r.pixelFmt, w, h, memSM, memUsage, 0)
				if r.memIsPrivate {
					r.resSet.add(r.memColorTex[i])
					addedMem = true
				}
			}
			want, slotLoad, slotStore = r.memColorTex[i], memLoad, memStore
		}
		if r.boundMemTex[i] != want {
			msg1(r.memColorAtt[i], selSetTexture, uintptr(want))
			r.boundMemTex[i] = want
		}
		msg1(r.memColorAtt[i], selSetLoadAction, uintptr(slotLoad))
		msg1(r.memColorAtt[i], selSetStoreAction, uintptr(slotStore))
	}
	if addedMem {
		r.resSet.commit()
	}
	re := msg1(cmd, selRenderCommandEncoderWithDesc, uintptr(r.mainRPD))
	setViewport(re, mtlViewport{Width: float64(w), Height: float64(h), ZFar: 1.0})
	return re
}
func (r *Renderer) beginSimplePass(cmd, tex id, w, h int, loadAct uint64) id {
	if r.simpleRPD == 0 {
		r.simpleRPD = msg0(msg0(id(clsMTLRenderPassDescriptor), selAlloc), selInit)
		r.simpleColorAtt = allocPassAtt(r.simpleRPD, 0, mtlStoreActionStore)
		setClearColor(r.simpleColorAtt, 0, 0, 0, 0)
	}
	setPassAtt(r.simpleColorAtt, &r.simpleColorTex, tex, &r.simpleLoad, loadAct)
	re := msg1(cmd, selRenderCommandEncoderWithDesc, uintptr(r.simpleRPD))
	setViewport(re, mtlViewport{Width: float64(w), Height: float64(h), ZFar: 1.0})
	return re
}
