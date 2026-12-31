//go:build windows && (amd64 || arm64)

package d3d12

import (
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

const swapBufferCount = 3

type (
	waitFenceRec struct {
		fence uintptr
		val   uint64
	}
	retiredDescHeapRec struct {
		pool     *descPool
		fenceVal uint64
	}
	cachedD3D12RT struct {
		tex      gpuTex
		gen      uint64
		scale    float32
		lastUsed uint64
	}
)

// Renderer executes GPUScene + RDGPlan on Direct3D 12 SM 5.1 using c0rt COM calls.
type Renderer struct {
	dev        *Device
	ownsDevRef bool
	host       driver.RenderHost
	cal        CalConfig
	isOffscr   bool
	composed   bool
	wideGam    bool

	swapChain                uintptr
	waitableObj              uintptr
	waitStopEv               uintptr
	waitCancelEv             uintptr
	waitArmEv                uintptr
	waitMu                   sync.Mutex
	waitCond                 *sync.Cond
	waitClosed               bool
	waitCanceling            bool
	waitTokenHeld            bool
	waitArmed                bool
	waitActive               bool
	waitWake                 func()
	waitGen                  uint64
	waitWG                   sync.WaitGroup
	swapBgColor              [4]float32
	hasSwapBgColor           bool
	dcompDev                 uintptr
	dcompTgt                 uintptr
	dcompVis                 uintptr
	swapFlags                uint32
	swapShaderInput          bool
	swapPresentedAfterCreate bool
	swapBufs                 [swapBufferCount]gpuTex
	seenGen                  [swapBufferCount]uint64
	seenSeq                  [swapBufferCount]uint64
	swapGen                  uint64

	offscreenTex       gpuTex
	depthTex           gpuTex
	depthDSV           uint32
	depthOversizeSince uint64
	scratchTex         gpuTex
	dstCopyTex         gpuTex
	swapCopyTex        gpuTex
	blurPingTex        gpuTex
	customBackPool     []*gpuTex
	frameCustomBackIdx int
	readbackBuf        gpuBuf
	perGroupPool       []*gpuTex
	blurPool           []*gpuTex
	perGroupSlot       []int32
	blurTargetSlot     []int32
	framePerGroupIdx   int
	frameBlurIdx       int
	exportRTs          map[uint16]*exportRT
	pendingExportIDs   []uint16
	cacheRTs           map[uint64]*cachedD3D12RT
	cacheTargetHit     []bool

	srvPool, cpuSRVPool, rtvPool, dsvPool *descPool
	activeSRVPool                         *descPool
	overflowSRVPools                      []*descPool
	retiredDescHeaps                      []retiredDescHeapRec
	store                                 *stagedUploadStore
	lastTexReg                            *gpu.TextureRegistry
	texTimeline                           uint64
	atlasSync                             gpu.AtlasSync
	sceneUpload                           gpu.SceneUploadTracker
	cpuCull                               scene.CPUDrawListBuilder
	drawList                              scene.CPUDrawList

	cl, cl4, cl7                                                                   uintptr
	fence, sharedFence                                                             uintptr
	sharedFenceHandle                                                              uintptr
	fenceSeq, exportFenceSeq, renderSeq, presentSeq, lastSubmittedFence, renderGen atomic.Uint64
	destroyed                                                                      atomic.Bool
	destroyOnce                                                                    sync.Once
	pendingExportSigVal                                                            uint64
	offscreenSignalVal                                                             uint64
	pendingBackBufIdx                                                              int
	pendingPartialDirty                                                            bool
	slots                                                                          [maxInFlight]frameSlot
	curSlot                                                                        int
	pixelFmt                                                                       uint32
	width, height                                                                  int
	scale                                                                          float32
	needFullFrame                                                                  bool
	offscreenRendered                                                              bool
	firstSent                                                                      bool
	motionActive                                                                   bool
	hasPendingSubmit                                                               bool
	hasCustomItems                                                                 bool
	scratchCleared                                                                 bool
	mainPassOpen                                                                   bool
	mainUseDepth                                                                   bool
	mainPreserveDepth                                                              bool
	inGraphicsPass                                                                 bool
	inComputePass                                                                  bool
	frameAllocFailed                                                               bool
	lastCBV                                                                        uint64
	lastSlotHeapBase                                                               uint32
	backdropCount                                                                  uint32
	backdropTexs                                                                   [8]*gpuTex
	nextTexIdx                                                                     int
	nextMetaIdx                                                                    int
	boundTexs                                                                      [maxBoundTextures]uint32
	texMetasHost                                                                   [64]texMetaGPU
	texTableHost                                                                   [maxTexTableSlots]uint32
	targetSkipped                                                                  []bool
	activeDirtyBuf                                                                 []geom.RectF
	dirtyPxRects                                                                   []image.Rectangle
	presentDirtyRects                                                              []d3d12Rect
	waitFences                                                                     []waitFenceRec
	cullPlan                                                                       gpu.CullSpanPlan
	spanCullSpecs                                                                  []scene.SpanCullSpec
	dirtyHost                                                                      [][4]float32
	lastCPUEncodeUS                                                                float64
	lastGPUDurationUS                                                              float64
	lastMatRegID                                                                   uint64
	lastMatEvictEpoch                                                              uint64
	boundTexWarn                                                                   gpu.WarnLimiter
	residency                                                                      atomic.Int32
}

func (r *Renderer) residencyTier() gpu.ResidencyTier {
	return gpu.ResidencyTier(r.residency.Load())
}

func NewHostRenderer(host driver.RenderHost) (*Renderer, error) { return NewRenderer(nil, host) }

func NewOffscreenRenderer(w, h int, scale float32) (*Renderer, error) {
	dev, err := SharedDevice()
	if err != nil {
		return nil, err
	}
	if scale <= 0 {
		scale = 1
	}
	r, err := newRendererBase(dev, true, false, dxgiFormatR8G8B8A8Unorm, max(w, 1), max(h, 1), scale)
	if err != nil {
		dev.Release()
		return nil, err
	}
	r.ownsDevRef = true
	if err := r.Resize(max(w, 1), max(h, 1), scale); err != nil {
		r.Destroy()
		return nil, err
	}
	return r, nil
}

func NewRenderer(dev *Device, host driver.RenderHost) (*Renderer, error) {
	var err error
	ownsDev := false
	if dev == nil {
		if dev, err = SharedDevice(); err != nil {
			return nil, err
		}
		ownsDev = true
	}
	if host == nil || host.Native().HWND == 0 {
		if ownsDev {
			dev.Release()
		}
		return nil, fmt.Errorf("d3d12: RenderHost or HWND is nil")
	}
	w, h, scale := host.Size()
	scale = max(scale, 1)
	physW, physH := max(int(math.Round(w*scale)), 1), max(int(math.Round(h*scale)), 1)
	composed := host.Native().Composed
	r, err := newRendererBase(dev, false, composed, dxgiFormatB8G8R8A8Unorm, physW, physH, float32(scale))
	if err != nil {
		if ownsDev {
			dev.Release()
		}
		return nil, err
	}
	r.ownsDevRef = ownsDev
	r.host = host
	if err := r.ensureDepthBuffer(physW, physH); err != nil {
		r.Destroy()
		return nil, err
	}
	if err := r.initSwapChain(host.Native().HWND, physW, physH, composed); err != nil {
		r.Destroy()
		return nil, err
	}
	return r, nil
}

func newRendererBase(dev *Device, offscreen, composed bool, pf uint32, w, h int, scale float32) (*Renderer, error) {
	// Shader-visible CBV_SRV_UAV heap:
	//   [0..slotStaticEnd-1]   : maxInFlight frame slots (heapOffCountPerSlot descriptors each)
	//   [slotStaticEnd..16383] : per-slot dynamic pass-local SRV/UAV tables (+ overflow chunks on exhaustion)
	srvPool, err := newDescPool(dev.dev, d3d12DescHeapTypeCBVSRVUAV, shaderVisDescHeapCap, true, 0, slotStaticEnd, maxInFlight)
	if err != nil {
		return nil, err
	}
	// Non-shader-visible CBV_SRV_UAV staging heap holding persistent texture SRVs/UAVs
	// copied into the shader-visible heap via CopyDescriptorsSimple.
	cpuSRVPool, err := newDescPool(dev.dev, d3d12DescHeapTypeCBVSRVUAV, cpuSRVDescHeapCap, false, 1, cpuSRVDescHeapCap, 0)
	if err != nil {
		srvPool.destroy()
		return nil, err
	}
	rtvPool, err := newDescPool(dev.dev, d3d12DescHeapTypeRTV, rtvDescHeapCap, false, 1, rtvDescHeapCap, 0)
	if err != nil {
		cpuSRVPool.destroy()
		srvPool.destroy()
		return nil, err
	}
	dsvPool, err := newDescPool(dev.dev, d3d12DescHeapTypeDSV, 16, false, 1, 16, 0)
	if err != nil {
		rtvPool.destroy()
		cpuSRVPool.destroy()
		srvPool.destroy()
		return nil, err
	}
	r := &Renderer{
		dev: dev, cal: dev.cal, isOffscr: offscreen, composed: composed,
		pixelFmt: pf, width: w, height: h, scale: scale, needFullFrame: true,
		srvPool: srvPool, activeSRVPool: srvPool, cpuSRVPool: cpuSRVPool, rtvPool: rtvPool, dsvPool: dsvPool,
		store:             newStagedUploadStore(dev, dev.dev, cpuSRVPool, rtvPool),
		exportRTs:         make(map[uint16]*exportRT, 4),
		cacheRTs:          make(map[uint64]*cachedD3D12RT, 8),
		pendingBackBufIdx: -1,
	}
	r.residency.Store(int32(gpu.ResidencyActive))
	dev.psoRetirer.Register(r)
	for i := range r.slots {
		if err := r.slots[i].init(dev.dev, dev.isUMA); err != nil {
			r.Destroy()
			return nil, err
		}
		if !r.slots[i].ensureAllStatic(dev.dev) {
			r.Destroy()
			return nil, fmt.Errorf("d3d12: static slot buffer allocation failed")
		}
		r.slots[i].writeDescriptors(dev.dev, srvPool.cpuStart, srvPool.inc, i)
	}
	if hr := com7(dev.dev, slotDevCreateCommandList, 0, d3d12CmdListTypeDirect, r.slots[0].alloc, 0, uintptr(unsafe.Pointer(&iidID3D12GraphicsCommandList)), uintptr(unsafe.Pointer(&r.cl))); failed(hr) || r.cl == 0 {
		r.Destroy()
		return nil, hrErr("CreateCommandList", hr)
	}
	_ = com1(r.cl, slotCLClose)
	r.cl4 = queryCOM(r.cl, &iidID3D12GraphicsCommandList4)
	r.cl7 = queryCOM(r.cl, &iidID3D12GraphicsCommandList7)
	if hr := com5(dev.dev, slotDevCreateFence, 0, d3d12FenceFlagNone, uintptr(unsafe.Pointer(&iidID3D12Fence)), uintptr(unsafe.Pointer(&r.fence))); failed(hr) {
		r.Destroy()
		return nil, hrErr("CreateFence", hr)
	}
	if hr := com5(dev.dev, slotDevCreateFence, 0, d3d12FenceFlagShared, uintptr(unsafe.Pointer(&iidID3D12Fence)), uintptr(unsafe.Pointer(&r.sharedFence))); !failed(hr) && r.sharedFence != 0 {
		const genericAll = 0x10000000
		_ = com6(dev.dev, slotDevCreateSharedHandle, r.sharedFence, 0, genericAll, 0, uintptr(unsafe.Pointer(&r.sharedFenceHandle)))
	}
	return r, nil
}

func buildSwapChainDesc1(w, h int, pf, flags uint32, composed, shaderInput bool) dxgiSwapChainDesc1 {
	usage := uint32(dxgiUsageRenderTargetOutput)
	if shaderInput {
		usage |= dxgiUsageShaderInput
	}
	scaling := uint32(dxgiScalingNone)
	// MT-10: CreateSwapChainForHwnd rejects DXGI_ALPHA_MODE_IGNORE (3) with E_INVALIDARG
	// and requires DXGI_ALPHA_MODE_UNSPECIFIED (0); DirectComposition uses PREMULTIPLIED (1).
	alpha := uint32(dxgiAlphaModeUnspecified)
	if composed {
		// DirectComposition requires DXGI_SCALING_STRETCH and premultiplied alpha.
		scaling = dxgiScalingStretch
		alpha = dxgiAlphaModePremultiplied
	}
	return dxgiSwapChainDesc1{
		Width: uint32(w), Height: uint32(h), Format: pf,
		SampleCount: 1, BufferUsage: usage,
		BufferCount: swapBufferCount, Scaling: scaling,
		SwapEffect: dxgiSwapEffectFlipSequential, AlphaMode: alpha,
		Flags: flags,
	}
}

func (r *Renderer) initSwapChain(hwnd uintptr, w, h int, composed bool) error {
	flags := uint32(dxgiSwapChainFlagWaitableObj)
	if r.dev.allowTearing && !composed {
		flags |= dxgiSwapChainFlagAllowTearing
	}
	r.swapFlags = flags
	createSC := func(desc *dxgiSwapChainDesc1) (uintptr, uintptr) {
		var sc1 uintptr
		if composed {
			hr := com5(r.dev.factory, slotFactoryCreateSwapChainForComp, r.dev.queue, uintptr(unsafe.Pointer(desc)), 0, uintptr(unsafe.Pointer(&sc1)))
			return sc1, hr
		}
		hr := com7(r.dev.factory, slotFactoryCreateSwapChainForHwnd, r.dev.queue, hwnd, uintptr(unsafe.Pointer(desc)), 0, 0, uintptr(unsafe.Pointer(&sc1)))
		return sc1, hr
	}
	desc := buildSwapChainDesc1(w, h, r.pixelFmt, flags, composed, true)
	sc1, hr := createSC(&desc)
	if !failed(hr) && sc1 != 0 {
		r.swapShaderInput = true
	} else {
		r.swapShaderInput = false
		desc = buildSwapChainDesc1(w, h, r.pixelFmt, flags, composed, false)
		sc1, hr = createSC(&desc)
		if failed(hr) || sc1 == 0 {
			if composed {
				return hrErr("CreateSwapChainForComposition", hr)
			}
			return hrErr("CreateSwapChainForHwnd", hr)
		}
	}
	if composed {
		if err := r.attachCompositionSwapChain(hwnd, sc1); err != nil {
			releaseCOM(sc1)
			return err
		}
	} else {
		// Prevent DXGI from hijacking Alt+Enter into exclusive fullscreen.
		_ = com3(r.dev.factory, slotFactoryMakeWindowAssoc, hwnd, dxgiMWANoAltEnter)
	}
	sc3 := queryCOM(sc1, &iidIDXGISwapChain3)
	releaseCOM(sc1)
	if sc3 == 0 {
		return fmt.Errorf("d3d12: IDXGISwapChain3 unavailable")
	}
	r.swapChain = sc3
	_ = com2(r.swapChain, slotSwapSetMaxFrameLatency, 2)
	r.applySwapBackgroundColor()
	r.waitableObj = com1(r.swapChain, slotSwapGetFrameLatencyWaitableObj)
	if r.waitableObj != 0 && procCreateEventW != nil {
		r.waitStopEv, _, _ = procCreateEventW.Call(0, 1, 0, 0)
		r.waitCancelEv, _, _ = procCreateEventW.Call(0, 1, 0, 0)
		r.waitArmEv, _, _ = procCreateEventW.Call(0, 0, 0, 0)
		r.waitCond = sync.NewCond(&r.waitMu)
		r.waitWG.Add(1)
		go r.waiterLoop()
	}
	r.swapGen++
	r.swapPresentedAfterCreate = false
	if err := r.acquireSwapBuffers(w, h); err != nil {
		return err
	}
	return r.ensureDepthBuffer(w, h)
}

func (r *Renderer) inLiveResize() bool {
	if r != nil && r.host != nil {
		if lr, ok := r.host.(interface{ InLiveResize() bool }); ok {
			return lr.InLiveResize()
		}
	}
	return false
}

func (r *Renderer) applySwapBackgroundColor() {
	if r == nil || r.isOffscr || r.composed || r.swapChain == 0 || !r.hasSwapBgColor {
		return
	}
	bg := [4]float32{r.swapBgColor[0], r.swapBgColor[1], r.swapBgColor[2], 1.0}
	_ = com2(r.swapChain, slotSwapSetBackgroundColor, uintptr(unsafe.Pointer(&bg[0])))
}

func (r *Renderer) updateSwapBackgroundColor(c [4]float32) {
	if r == nil || r.isOffscr || r.composed || c[3] < 0.999 {
		return
	}
	if r.hasSwapBgColor && r.swapBgColor == c {
		return
	}
	r.swapBgColor = c
	r.hasSwapBgColor = true
	r.applySwapBackgroundColor()
}

func (r *Renderer) completedFenceVal() uint64 {
	if r == nil || r.fence == 0 {
		return 0
	}
	return uint64(com1(r.fence, slotFenceGetCompletedValue))
}

func (r *Renderer) retireTex(ts ...gpuTex) {
	if r != nil && r.store != nil {
		fv := r.fenceSeq.Load()
		if r.hasPendingSubmit {
			fv++
		}
		r.store.retireTexAt(fv, ts...)
	}
}

func (r *Renderer) retireTexPool(pool *[]*gpuTex) {
	for _, t := range *pool {
		if t != nil && t.res != 0 {
			r.retireTex(*t)
		}
	}
	*pool = (*pool)[:0]
}

func (r *Renderer) releaseTexPool(pool *[]*gpuTex) {
	for _, t := range *pool {
		if t != nil {
			releaseCOM(t.res)
		}
	}
	*pool = nil
}

func (r *Renderer) FrameFenceState() (uint64, uint64, uint64, bool) {
	return r.renderGen.Load(), r.lastSubmittedFence.Load(), r.completedFenceVal(), !r.destroyed.Load()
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
	r.completeLastTexReg()
	if r.lastTexReg != nil && r.texTimeline != 0 {
		r.lastTexReg.UnregisterTimeline(r.texTimeline)
	}
	r.lastTexReg, r.texTimeline = nil, 0
	if r.store != nil {
		r.store.texTimeline = 0
	}
}
func (r *Renderer) completeLastTexReg() {
	if r.lastTexReg != nil {
		if f := r.lastSubmittedFence.Load(); f > 0 {
			r.lastTexReg.CompleteTimeline(r.texTimeline, f)
		}
	}
}

func (r *Renderer) acquireSwapBuffers(w, h int) error {
	for i := range swapBufferCount {
		releaseCOM(r.swapBufs[i].res)
		r.swapBufs[i].res = 0
		var buf uintptr
		hr := com4(r.swapChain, slotSwapGetBuffer, uintptr(i), uintptr(unsafe.Pointer(&iidID3D12Resource)), uintptr(unsafe.Pointer(&buf)))
		if failed(hr) || buf == 0 {
			return r.dev.checkDeviceLost("IDXGISwapChain::GetBuffer", hr)
		}
		rtv := r.swapBufs[i].rtvIdx
		if rtv == 0 {
			rtv = r.rtvPool.allocStatic()
			if rtv == invalidDescIdx {
				releaseCOM(buf)
				return fmt.Errorf("d3d12: RTV descriptor pool exhausted for swapchain buffer %d", i)
			}
		}
		createTexRTV(r.dev.dev, buf, r.pixelFmt, r.rtvPool.cpuAt(rtv))
		srv := r.swapBufs[i].srvIdx
		if r.swapShaderInput {
			if srv == 0 {
				if idx := r.cpuSRVPool.allocStatic(); idx != invalidDescIdx {
					srv = idx
				}
			}
			if srv != 0 {
				createTexSRV(r.dev.dev, buf, r.pixelFmt, 0, d3d12DefaultCompMap4, r.cpuSRVPool.cpuAt(srv))
			}
		}
		r.swapBufs[i] = gpuTex{res: buf, srvIdx: srv, rtvIdx: rtv, w: w, h: h, fmt: r.pixelFmt, curState: d3d12ResStatePresent, curLayout: d3d12BarrierLayoutPresent}
	}
	return nil
}

func bucketDepthDim(n int) int {
	return (max(n, 1) + 255) &^ 255
}

func (r *Renderer) ensureDepthBuffer(w, h int) error {
	if r.depthTex.res != 0 && r.depthTex.w >= w && r.depthTex.h >= h {
		return nil
	}
	bw, bh := max(bucketDepthDim(w), r.depthTex.w), max(bucketDepthDim(h), r.depthTex.h)
	return r.reallocDepthBuffer(bw, bh)
}

func (r *Renderer) reallocDepthBuffer(bw, bh int) error {
	t := createTex2D(r.dev.dev, nil, nil, dxgiFormatD32Float, bw, bh, d3d12ResFlagAllowDepthStencil|d3d12ResFlagDenyShaderResource, d3d12ResStateDepthWrite, d3d12BarrierLayoutDepthWrite, false, 0)
	if t.res == 0 {
		return fmt.Errorf("d3d12: failed to create %dx%d depth buffer", bw, bh)
	}
	if r.depthDSV == 0 {
		dsv := r.dsvPool.allocStatic()
		if dsv == invalidDescIdx {
			releaseCOM(t.res)
			return fmt.Errorf("d3d12: DSV descriptor pool exhausted")
		}
		r.depthDSV = dsv
	}
	dsvDesc := d3d12DSVDesc{Format: dxgiFormatD32Float, ViewDimension: d3d12DSVDimTexture2D}
	com4(r.dev.dev, slotDevCreateDepthStencilView, t.res, uintptr(unsafe.Pointer(&dsvDesc)), r.dsvPool.cpuAt(r.depthDSV))
	r.retireTex(r.depthTex)
	r.depthTex = t
	r.depthOversizeSince = 0
	return nil
}

func (r *Renderer) Caps() gpu.Caps {
	return gpu.Caps{
		Backend: gpu.BackendD3D12, UnifiedMemory: r.dev != nil && r.dev.isUMA, PartialDamage: true,
		BackdropBlur: true, NativeCompositor: true, WideGamut: r.wideGam, ExternalTexture: true, ExternalYCbCr: true,
		SubtreeExport: true, CustomShaders: true, SupportsComputeROIBlur: true,
		IMRScratchBudgetBytes: r.cal.IMRScratchBudgetBytes, MaxTextureSize: 16384, MaxInFlight: maxInFlight, HardwareMSAA: 1,
	}
}

func (r *Renderer) LastGPUDurationUS() float64 { return r.lastGPUDurationUS }
func (r *Renderer) LastCPUEncodeUS() float64   { return r.lastCPUEncodeUS }
func (r *Renderer) SetMotionActive(a bool) {
	if r != nil {
		r.motionActive = a
	}
}

func (r *Renderer) drainRetiredDescHeaps(completedVal uint64, all bool) {
	if r == nil || len(r.retiredDescHeaps) == 0 {
		return
	}
	kept := r.retiredDescHeaps[:0]
	for _, rec := range r.retiredDescHeaps {
		if all || rec.fenceVal <= completedVal {
			if rec.pool != nil {
				rec.pool.destroy()
			}
		} else {
			kept = append(kept, rec)
		}
	}
	r.retiredDescHeaps = kept
}

func (r *Renderer) waiterLoop() {
	defer r.waitWG.Done()
	for {
		r.waitMu.Lock()
		for !r.waitClosed && (!r.waitArmed || r.waitCanceling || r.waitTokenHeld || r.waitableObj == 0) {
			r.waitArmed = false
			stopEv, armEv := r.waitStopEv, r.waitArmEv
			r.waitMu.Unlock()
			if stopEv == 0 || armEv == 0 || procWaitForMultipleObjects == nil {
				return
			}
			handles := [2]uintptr{stopEv, armEv}
			wres, _, _ := procWaitForMultipleObjects.Call(2, uintptr(unsafe.Pointer(&handles[0])), 0, infiniteWait)
			runtime.KeepAlive(handles)
			r.waitMu.Lock()
			if wres == 0 || r.waitClosed {
				r.waitMu.Unlock()
				return
			}
		}
		if r.waitClosed {
			r.waitMu.Unlock()
			return
		}
		obj, stopEv, cancelEv, gen := r.waitableObj, r.waitStopEv, r.waitCancelEv, r.waitGen
		r.waitActive = true
		r.waitMu.Unlock()

		gotToken := false
		if procWaitForMultipleObjects != nil {
			var handles [3]uintptr
			n := uintptr(0)
			if stopEv != 0 {
				handles[n] = stopEv
				n++
			}
			if cancelEv != 0 {
				handles[n] = cancelEv
				n++
			}
			objIdx := n
			handles[n] = obj
			n++
			wres, _, _ := procWaitForMultipleObjects.Call(n, uintptr(unsafe.Pointer(&handles[0])), 0, infiniteWait)
			runtime.KeepAlive(handles)
			gotToken = wres == objIdx
		} else {
			wres, _, _ := procWaitForSingleObject.Call(obj, infiniteWait)
			gotToken = wres == 0
		}

		var cb func()
		r.waitMu.Lock()
		r.waitActive = false
		r.waitArmed = false
		if r.waitCond != nil {
			r.waitCond.Broadcast()
		}
		if r.waitClosed {
			r.waitMu.Unlock()
			return
		}
		if gotToken {
			// Always record token ownership to maintain strict 1:1 DXGI waitable semaphore accounting.
			r.waitTokenHeld = true
			if r.waitGen == gen {
				cb = r.waitWake
				r.waitWake = nil
			}
		}
		r.waitMu.Unlock()
		if cb != nil {
			cb()
		}
	}
}

func (r *Renderer) armWaiterLocked(wake func()) {
	if wake != nil {
		r.waitWake = wake
	}
	if r.waitClosed || r.waitCanceling || r.waitTokenHeld || r.waitableObj == 0 || r.waitArmed {
		return
	}
	r.waitArmed = true
	if r.waitArmEv != 0 && procSetEvent != nil {
		procSetEvent.Call(r.waitArmEv)
	}
}

func (r *Renderer) cancelWaiter() {
	if r == nil {
		return
	}
	r.waitMu.Lock()
	r.waitGen++
	r.waitArmed = false
	r.waitWake = nil
	r.waitCanceling = true
	cancelEv := r.waitCancelEv
	if cancelEv != 0 && procSetEvent != nil {
		procSetEvent.Call(cancelEv)
	}
	for r.waitActive && r.waitCond != nil {
		r.waitCond.Wait()
	}
	if cancelEv != 0 && procResetEvent != nil {
		procResetEvent.Call(cancelEv)
	}
	r.waitCanceling = false
	var cb func()
	if !r.waitClosed && r.waitWake != nil {
		if r.waitTokenHeld {
			cb = r.waitWake
			r.waitWake = nil
		} else {
			r.armWaiterLocked(nil)
		}
	}
	r.waitMu.Unlock()
	if cb != nil {
		cb()
	}
}

func (r *Renderer) Ready(wake func()) bool {
	if r == nil || r.isOffscr || r.residencyTier() != gpu.ResidencyActive {
		return true
	}
	r.waitMu.Lock()
	if r.waitClosed || r.waitableObj == 0 || r.waitTokenHeld {
		r.waitMu.Unlock()
		return true
	}
	if !r.waitActive {
		if res, _, _ := procWaitForSingleObject.Call(r.waitableObj, 0); res == 0 {
			r.waitTokenHeld = true
			r.waitArmed = false
			r.waitWake = nil
			r.waitMu.Unlock()
			return true
		}
	}
	if wake != nil {
		r.armWaiterLocked(wake)
	}
	r.waitMu.Unlock()
	return false
}

func (r *Renderer) BufferAge() uint32 {
	if r.needFullFrame {
		return 0
	}
	if r.isOffscr {
		if r.offscreenRendered && r.offscreenTex.res != 0 {
			return 1
		}
		return 0
	}
	if r.swapChain == 0 {
		return 0
	}
	idx := uint32(com1(r.swapChain, slotSwapGetCurrentBackBufferIndex))
	if int(idx) >= len(r.seenSeq) {
		return 0
	}
	curSeq := r.presentSeq.Load()
	if r.seenGen[idx] == r.swapGen && r.seenSeq[idx] != 0 && r.seenSeq[idx] <= curSeq {
		age := uint32(curSeq-r.seenSeq[idx]) + 1
		if age <= maxTrackedSwapBufs {
			return age
		}
	}
	return 0
}

func (r *Renderer) targetsValid() bool {
	if r.width > 0 && r.height > 0 && r.depthTex.res == 0 {
		return false
	}
	if r.isOffscr {
		return r.offscreenTex.res != 0
	}
	if r.swapChain == 0 {
		return true
	}
	for i := range swapBufferCount {
		if r.swapBufs[i].res == 0 {
			return false
		}
	}
	return true
}

func (r *Renderer) Resize(width, height int, scale float32) error {
	if r == nil || r.dev == nil || r.dev.IsLost() {
		return gpu.ErrDeviceLost
	}
	if err := r.checkDCompState(); err != nil {
		return err
	}
	width, height = max(width, 1), max(height, 1)
	scaleChanged := scale > 0 && scale != r.scale
	if scale > 0 {
		r.scale = scale
	}
	sameSize := width == r.width && height == r.height && r.targetsValid()
	if sameSize && !scaleChanged {
		return nil
	}
	// DPI-only scale change with unchanged physical pixel dimensions: keep depth/swapchain intact.
	if sameSize && scaleChanged {
		r.abortFrame()
		r.needFullFrame = true
		r.offscreenRendered = false
		return nil
	}
	r.abortFrame()
	r.cancelWaiter()
	r.waitAllInFlight()
	r.drainRetiredDescHeaps(0, true)
	r.completeLastTexReg()
	r.store.drainRetired(0, true)
	r.dev.psoRetirer.Drain(false, releaseCOM)
	r.needFullFrame, r.offscreenRendered = true, false
	r.seenGen, r.seenSeq = [swapBufferCount]uint64{}, [swapBufferCount]uint64{}
	if err := r.ensureDepthBuffer(width, height); err != nil {
		if r.dev.IsLost() {
			r.dev.MarkLost()
			return gpu.ErrDeviceLost
		}
		return err
	}
	r.store.drainRetired(0, true)
	if r.isOffscr {
		r.retireTex(r.offscreenTex)
		r.offscreenTex = gpuTex{}
		r.offscreenSignalVal = 0
		r.store.drainRetired(0, true)
		r.offscreenTex = createTex2D(r.dev.dev, r.cpuSRVPool, r.rtvPool, r.pixelFmt, width, height, d3d12ResFlagAllowRenderTarget, d3d12ResStateCommon, d3d12BarrierLayoutCommon, true, d3d12DefaultCompMap4)
		if r.offscreenTex.res == 0 {
			if r.dev.IsLost() {
				r.dev.MarkLost()
				return gpu.ErrDeviceLost
			}
			return fmt.Errorf("d3d12: offscreen target %dx%d creation failed", width, height)
		}
		r.width, r.height = width, height
		return nil
	}
	if r.swapChain != 0 {
		for i := range swapBufferCount {
			releaseCOM(r.swapBufs[i].res)
			r.swapBufs[i].res = 0
		}
		if hr := com6(r.swapChain, slotSwapResizeBuffers, swapBufferCount, uintptr(width), uintptr(height), uintptr(r.pixelFmt), uintptr(r.swapFlags)); failed(hr) {
			return r.dev.checkDeviceLost("IDXGISwapChain::ResizeBuffers", hr)
		}
		if r.composed && r.dcompDev != 0 {
			if hr := com1(r.dcompDev, slotDCompDevCommit); failed(hr) {
				if r.dev != nil && r.dev.DeviceRemovedReason() != 0 {
					r.dev.MarkLost()
				}
				return gpu.ErrDeviceLost
			}
		}
		r.applySwapBackgroundColor()
		r.swapGen++
		r.swapPresentedAfterCreate = false
		if err := r.acquireSwapBuffers(width, height); err != nil {
			return err
		}
	}
	r.width, r.height = width, height
	return nil
}

func (r *Renderer) SetResidency(tier gpu.ResidencyTier) {
	if r == nil {
		return
	}
	r.residency.Store(int32(tier))
	if tier == gpu.ResidencyActive {
		return
	}
	r.abortFrame()
	if !r.isOffscr {
		r.cancelWaiter()
	}
	r.waitAllInFlight()
	r.drainRetiredDescHeaps(0, true)
	r.store.drainRetired(0, true)
	r.dev.psoRetirer.Drain(false, releaseCOM)
	if r.store != nil {
		limit := uint64(bool2Int(tier < gpu.ResidencyHidden)) * maxIdleStagingBytes
		for i := range r.store.stageBuf {
			if r.store.stageBuf[i].capBytes > limit {
				r.store.stageBuf[i].destroy()
			}
		}
		for i := range r.slots {
			if r.slots[i].stage.capBytes > limit {
				r.slots[i].stage.destroy()
			}
		}
	}
	if tier == gpu.ResidencyTier1A {
		return
	}
	if tier >= gpu.ResidencyTier1B {
		if tier >= gpu.ResidencyHidden {
			r.readbackBuf.destroy()
			if r.depthTex.res != 0 {
				r.retireTex(r.depthTex)
				r.depthTex = gpuTex{}
				r.depthOversizeSince = 0
			}
			for _, crt := range r.cacheRTs {
				if crt != nil && crt.tex.res != 0 {
					r.retireTex(crt.tex)
				}
			}
			clear(r.cacheRTs)
		} else if wantDW, wantDH := bucketDepthDim(r.width), bucketDepthDim(r.height); r.depthTex.res != 0 && (r.depthTex.w > wantDW || r.depthTex.h > wantDH) {
			_ = r.reallocDepthBuffer(wantDW, wantDH)
		}
		r.store.retireTex(r.scratchTex, r.dstCopyTex, r.swapCopyTex, r.blurPingTex)
		r.scratchTex, r.dstCopyTex, r.swapCopyTex, r.blurPingTex = gpuTex{}, gpuTex{}, gpuTex{}, gpuTex{}
		r.retireTexPool(&r.customBackPool)
		r.frameCustomBackIdx = 0
		r.retireTexPool(&r.blurPool)
		r.retireTexPool(&r.perGroupPool)
		if r.store != nil {
			curFrame := r.renderSeq.Load()
			ageLimit := [2]uint64{60, 15}[bool2Int(tier == gpu.ResidencyHidden)]
			for idKey, img := range r.store.images {
				if img.tex.res != 0 && (tier == gpu.ResidencyLowMemory || (curFrame >= img.lastUsed && curFrame-img.lastUsed >= ageLimit)) {
					r.store.retireTex(img.tex)
					delete(r.store.images, idKey)
				}
			}
			if tier == gpu.ResidencyLowMemory {
				for _, ext := range r.store.extImages {
					r.store.retireExtTex(ext)
				}
				clear(r.store.extImages)
				for k := range r.store.atlasPages {
					for p := range r.store.atlasPages[k] {
						if ap := &r.store.atlasPages[k][p]; ap.tex.res != 0 {
							r.store.retireTex(ap.tex)
							*ap = gpuAtlasPage{}
						}
					}
				}
				r.atlasSync.Reset()
				for i := range r.slots {
					clear(r.slots[i].lastTexTable[:])
				}
			}
			r.store.drainRetired(0, true)
		}
	}
}

func (r *Renderer) waitAllInFlight() {
	if r == nil {
		return
	}
	for i := range maxInFlight {
		waitFence(r.fence, r.slots[i].fenceVal)
		r.slots[i].fenceVal = 0
	}
	// Signal and wait on a fresh fence on r.dev.queue so post-Present DXGI work
	// referencing swapchain backbuffers completes before backbuffer release or ResizeBuffers.
	if r.dev != nil && r.dev.queue != 0 && r.fence != 0 && !r.dev.IsLost() {
		fv := r.fenceSeq.Add(1)
		if !failed(com3(r.dev.queue, slotQueueSignal, r.fence, uintptr(fv))) {
			waitFence(r.fence, fv)
		}
	}
}

// ResetSession implements gpu.SessionResetter for Process B reload transitions.
func (r *Renderer) ResetSession() {
	if r == nil {
		return
	}
	r.abortFrame()
	r.waitAllInFlight()
	r.drainRetiredDescHeaps(0, true)
	r.detachTexTimeline()
	r.needFullFrame, r.firstSent, r.offscreenRendered, r.offscreenSignalVal = true, false, false, 0
	r.lastMatRegID, r.lastMatEvictEpoch = 0, 0
	r.seenGen, r.seenSeq = [swapBufferCount]uint64{}, [swapBufferCount]uint64{}
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.sceneUpload.Reset()
	for i := range r.slots {
		r.slots[i].upload.Invalidate()
		r.slots[i].invalidateDescriptors()
		if len(r.slots[i].texSlotClear) > 0 {
			var sm []uint16
			if r.slots[i].texSlotMap.ptr != nil {
				sm = unsafe.Slice((*uint16)(r.slots[i].texSlotMap.ptr), 65536)
			}
			for _, k := range r.slots[i].texSlotClear {
				r.slots[i].texSlotShadow[k] = 0
				if sm != nil {
					sm[k] = 0
				}
			}
			r.slots[i].texSlotClear = r.slots[i].texSlotClear[:0]
		}
	}
	r.atlasSync.Reset()
	r.readbackBuf.destroy()
	if r.store != nil {
		if r.depthTex.res != 0 {
			r.store.retireTex(r.depthTex)
			r.depthTex = gpuTex{}
			r.depthOversizeSince = 0
		}
		for _, crt := range r.cacheRTs {
			if crt != nil && crt.tex.res != 0 {
				r.store.retireTex(crt.tex)
			}
		}
		clear(r.cacheRTs)
		for _, ert := range r.exportRTs {
			if ert != nil && ert.tex.res != 0 {
				r.store.retireTex(ert.tex)
			}
		}
		clear(r.exportRTs)
		r.store.retireTex(r.scratchTex, r.dstCopyTex, r.swapCopyTex, r.blurPingTex)
		r.scratchTex, r.dstCopyTex, r.swapCopyTex, r.blurPingTex = gpuTex{}, gpuTex{}, gpuTex{}, gpuTex{}
		r.retireTexPool(&r.customBackPool)
		r.frameCustomBackIdx = 0
		r.retireTexPool(&r.blurPool)
		r.retireTexPool(&r.perGroupPool)
		for k := range r.store.atlasPages {
			for p := range r.store.atlasPages[k] {
				r.store.retireTex(r.store.atlasPages[k][p].tex)
				r.store.atlasPages[k][p] = gpuAtlasPage{}
			}
		}
		for _, img := range r.store.images {
			r.store.retireTex(img.tex)
		}
		for _, ext := range r.store.extImages {
			r.store.retireExtTex(ext)
		}
		clear(r.store.images)
		clear(r.store.extImages)
		r.store.drainRetired(0, true)
		r.store.lastEvictEpoch, r.store.lastExtEvictEpoch = 0, 0
	}
}

func buildPresentDirtyRects(dst []d3d12Rect, rects []image.Rectangle, w, h int) []d3d12Rect {
	dst = dst[:0]
	for _, pr := range rects {
		x0 := max(pr.Min.X, 0)
		y0 := max(pr.Min.Y, 0)
		x1 := min(pr.Max.X, w)
		y1 := min(pr.Max.Y, h)
		if x1 > x0 && y1 > y0 {
			dst = append(dst, d3d12Rect{Left: int32(x0), Top: int32(y0), Right: int32(x1), Bottom: int32(y1)})
		}
	}
	return dst
}

func (r *Renderer) Present() error {
	if !r.hasPendingSubmit {
		return nil
	}
	r.hasPendingSubmit = false
	slot := &r.slots[r.curSlot]
	if hr := com1(r.cl, slotCLClose); failed(hr) {
		slot.upload.Invalidate()
		r.setRenderBusy(false)
		r.pendingExportIDs = r.pendingExportIDs[:0]
		r.pendingExportSigVal = 0
		r.retireOverflowPools(r.fenceSeq.Load())
		r.needFullFrame = true
		return r.dev.checkDeviceLost("CommandList::Close", hr)
	}
	for _, wf := range r.waitFences {
		if wf.fence != 0 && wf.val != 0 {
			_ = com3(r.dev.queue, slotQueueWait, wf.fence, uintptr(wf.val))
		}
	}
	r.waitFences = r.waitFences[:0]
	com3(r.dev.queue, slotQueueExecuteCommandLists, 1, uintptr(unsafe.Pointer(&r.cl)))
	slot.fenceVal = r.fenceSeq.Add(1)
	if hr := com3(r.dev.queue, slotQueueSignal, r.fence, uintptr(slot.fenceVal)); failed(hr) {
		slot.upload.Invalidate()
		r.setRenderBusy(false)
		r.pendingExportIDs = r.pendingExportIDs[:0]
		r.pendingExportSigVal = 0
		r.retireOverflowPools(slot.fenceVal)
		r.needFullFrame = true
		return r.dev.checkDeviceLost("CommandQueue::Signal", hr)
	}
	r.retireOverflowPools(slot.fenceVal)
	r.lastSubmittedFence.Store(slot.fenceVal)
	r.setRenderBusy(false)
	if (len(r.pendingExportIDs) > 0 || r.isOffscr) && r.sharedFence != 0 {
		sigVal := r.exportFenceSeq.Load() + 1
		if !failed(com3(r.dev.queue, slotQueueSignal, r.sharedFence, uintptr(sigVal))) {
			r.exportFenceSeq.Store(sigVal)
			if r.isOffscr {
				r.offscreenSignalVal = sigVal
			}
			for _, expID := range r.pendingExportIDs {
				if ert := r.exportRTs[expID]; ert != nil {
					ert.signalVal = sigVal
				}
			}
		}
	}
	r.pendingExportIDs = r.pendingExportIDs[:0]
	r.pendingExportSigVal = 0

	var presentErr error
	if r.isOffscr {
		// Offscreen targets synchronize GPU consumers via r.sharedFence on the shared
		// queue and synchronize CPU Readback/Resize/Destroy via waitAllInFlight().
		// Avoid stalling the UI thread on waitFence here (which would block behind
		// queued main-swapchain VSync presents on the shared CommandQueue).
		if r.dev.fastIsLost() {
			presentErr = gpu.ErrDeviceLost
		} else {
			r.offscreenRendered = true
			r.needFullFrame = false
		}
	} else if r.swapChain != 0 {
		haveToken := false
		r.waitMu.Lock()
		if r.waitTokenHeld {
			r.waitTokenHeld = false
			haveToken = true
		} else if r.waitableObj != 0 && !r.waitClosed && !r.waitActive {
			// Consume an available token on immediate/non-paced presents to keep semaphore 1:1.
			if res, _, _ := procWaitForSingleObject.Call(r.waitableObj, 0); res == 0 {
				r.waitArmed = false
				haveToken = true
			}
		}
		r.waitMu.Unlock()

		uncapped := os.Getenv("ETCH_UNCAPPED") == "1"
		allowTearing := !r.composed && (r.swapFlags&dxgiSwapChainFlagAllowTearing) != 0
		inLiveResize := r.inLiveResize()
		var syncInterval, flags uint32
		var params dxgiPresentParameters
		switch {
		case uncapped && allowTearing:
			syncInterval = 0
			flags = dxgiPresentAllowTearing
		case inLiveResize:
			syncInterval = 0
			if haveToken && allowTearing {
				flags = dxgiPresentAllowTearing
			} else {
				flags = dxgiPresentDoNotWait
			}
		case !haveToken && r.waitableObj != 0:
			// Flip queue is full on unpaced FrameImmediate: avoid blocking the Win32 UI thread for 16.6ms.
			syncInterval = 1
			flags = dxgiPresentDoNotWait
		default:
			syncInterval = 1
			flags = 0
			// DXGI requires 0 dirty rects on the first present after swapchain creation or ResizeBuffers.
			if r.pendingPartialDirty && r.swapPresentedAfterCreate && len(r.dirtyPxRects) > 0 {
				r.presentDirtyRects = buildPresentDirtyRects(r.presentDirtyRects, r.dirtyPxRects, r.width, r.height)
				if len(r.presentDirtyRects) > 0 {
					params.DirtyRectsCount = uint32(len(r.presentDirtyRects))
					params.PDirtyRects = unsafe.Pointer(&r.presentDirtyRects[0])
				}
			}
		}
		hr := com4(r.swapChain, slotSwapPresent1, uintptr(syncInterval), uintptr(flags), uintptr(unsafe.Pointer(&params)))
		runtime.KeepAlive(r.presentDirtyRects)
		if failed(hr) {
			presentErr = r.mapPresentErr(hr)
			if uint32(hr) == dxgiErrWasStillDrawing {
				// ExecuteCommandLists already mutated this backbuffer in VRAM; invalidate
				// only this slot's seenSeq without advancing presentSeq or clearing needFullFrame (D3D12-08).
				if r.pendingBackBufIdx >= 0 && r.pendingBackBufIdx < swapBufferCount {
					r.seenSeq[r.pendingBackBufIdx] = 0
				}
				r.waitMu.Lock()
				if haveToken {
					r.waitTokenHeld = true
				} else {
					r.armWaiterLocked(nil)
				}
				r.waitMu.Unlock()
			} else {
				r.needFullFrame = true
			}
		} else {
			pSeq := r.presentSeq.Add(1)
			r.swapPresentedAfterCreate = true
			if r.pendingBackBufIdx >= 0 && r.pendingBackBufIdx < swapBufferCount {
				r.seenGen[r.pendingBackBufIdx] = r.swapGen
				r.seenSeq[r.pendingBackBufIdx] = pSeq
			}
			r.needFullFrame = false
			// Pre-arm persistent waiter immediately after Present so the next Ready() hits waitTokenHeld without blocking.
			r.waitMu.Lock()
			r.armWaiterLocked(nil)
			r.waitMu.Unlock()
		}
	}
	r.pendingBackBufIdx = -1
	r.pendingPartialDirty = false
	r.curSlot = (r.curSlot + 1) % maxInFlight
	if presentErr == nil && r.host != nil && !r.firstSent {
		r.firstSent = true
		r.host.FirstFrame()
	}
	return presentErr
}

func (r *Renderer) retireOverflowPools(fenceVal uint64) {
	for _, p := range r.overflowSRVPools {
		if p != nil {
			r.retiredDescHeaps = append(r.retiredDescHeaps, retiredDescHeapRec{pool: p, fenceVal: fenceVal})
		}
	}
	r.overflowSRVPools = r.overflowSRVPools[:0]
	r.activeSRVPool = r.srvPool
}

func (r *Renderer) mapPresentErr(hr uintptr) error {
	if uint32(hr) == dxgiErrWasStillDrawing {
		return gpu.ErrFrameSkipped
	}
	return r.dev.checkDeviceLost("IDXGISwapChain1::Present1", hr)
}

func (r *Renderer) ExportOffscreenTexture() (gpu.ExternalTextureDesc, bool) {
	if r == nil || !r.isOffscr || r.offscreenTex.sharedHandle == 0 {
		return gpu.ExternalTextureDesc{}, false
	}
	f := gpu.TexFormatRGBA8Premul
	if r.pixelFmt == dxgiFormatB8G8R8A8Unorm {
		f = gpu.TexFormatBGRA8Premul
	}
	desc := gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDXGIShared, Width: r.width, Height: r.height,
		Format: f, BackendHint: gpu.BackendD3D12,
		Handle: r.offscreenTex.sharedHandle, AuxHandle: uintptr(r.offscreenTex.uid),
	}
	if r.sharedFenceHandle != 0 && r.offscreenSignalVal != 0 {
		desc.SyncFence = r.sharedFenceHandle
		desc.SyncValue = r.offscreenSignalVal
	}
	return desc, true
}

func (r *Renderer) ExportPassTexture(exportID uint16) (gpu.ExternalTextureDesc, bool) {
	if r == nil || exportID == 0 || r.exportRTs[exportID] == nil {
		return gpu.ExternalTextureDesc{}, false
	}
	ert := r.exportRTs[exportID]
	if ert.tex.sharedHandle == 0 {
		return gpu.ExternalTextureDesc{}, false
	}
	return gpu.ExternalTextureDesc{
		Kind: gpu.ExternalHandleDXGIShared, Width: ert.tex.w, Height: ert.tex.h,
		Format: gpu.TexFormatBGRA8Premul, BackendHint: gpu.BackendD3D12,
		Handle: ert.tex.sharedHandle, AuxHandle: uintptr(ert.tex.uid), SyncFence: r.sharedFenceHandle, SyncValue: ert.signalVal,
	}, true
}

func (r *Renderer) ReadbackExportPass(exportID uint16, dst []byte) (int, int, int, bool) {
	if r == nil || exportID == 0 || r.exportRTs[exportID] == nil {
		return 0, 0, 0, false
	}
	ert := r.exportRTs[exportID]
	return r.readbackTex(&ert.tex, true, dst)
}

func (r *Renderer) Readback(dst []byte) (int, int, int, bool) {
	if r == nil || !r.isOffscr {
		return 0, 0, 0, false
	}
	return r.readbackTex(&r.offscreenTex, r.pixelFmt == dxgiFormatB8G8R8A8Unorm, dst)
}

func (r *Renderer) readbackTex(t *gpuTex, swapRB bool, dst []byte) (int, int, int, bool) {
	if t == nil || t.res == 0 || t.w <= 0 || t.h <= 0 {
		return 0, 0, 0, false
	}
	stride, need := t.w*4, t.w*4*t.h
	if len(dst) < need || r.dev == nil || r.dev.IsLost() {
		return stride, t.w, t.h, false
	}
	if r.hasPendingSubmit {
		_ = r.Present()
	}
	r.waitAllInFlight()
	if r.dev.IsLost() {
		return stride, t.w, t.h, false
	}
	rowPitch := (stride + 255) &^ 255
	totBytes := uint64(rowPitch * t.h)
	if r.readbackBuf.res == 0 || r.readbackBuf.capBytes < totBytes {
		r.readbackBuf.destroy()
		res, ptr, err := createBufferResource(r.dev.dev, d3d12HeapTypeReadback, d3d12ResFlagNone, d3d12ResStateCopyDest, totBytes)
		if err != nil {
			return stride, t.w, t.h, false
		}
		r.readbackBuf = gpuBuf{res: res, ptr: ptr, capBytes: totBytes}
	}
	slot := &r.slots[r.curSlot]
	if hr := com1(slot.alloc, slotAllocReset); failed(hr) {
		_ = r.dev.checkDeviceLost("CommandAllocator::Reset", hr)
		return stride, t.w, t.h, false
	}
	if hr := com3(r.cl, slotCLReset, slot.alloc, 0); failed(hr) {
		_ = r.dev.checkDeviceLost("CommandList::Reset", hr)
		return stride, t.w, t.h, false
	}
	prevState, prevLayout := t.curState, t.curLayout
	r.transitionTex(t, d3d12ResStateCopySource, d3d12BarrierLayoutCopySource, d3d12BarrierSyncCopy, d3d12BarrierAccessCopySource)
	srcLoc := d3d12TextureCopyLocation{Resource: t.res, Type: 0}
	dstLoc := d3d12TextureCopyLocation{
		Resource: r.readbackBuf.res, Type: 1,
		Placed: d3d12PlacedSubresourceFootprint{Format: t.fmt, Width: uint32(t.w), Height: uint32(t.h), Depth: 1, RowPitch: uint32(rowPitch)},
	}
	com7(r.cl, slotCLCopyTextureRegion, uintptr(unsafe.Pointer(&dstLoc)), 0, 0, 0, uintptr(unsafe.Pointer(&srcLoc)), 0)
	r.transitionTex(t, prevState, prevLayout, d3d12BarrierSyncAll, d3d12BarrierAccessCommon)
	if hr := com1(r.cl, slotCLClose); failed(hr) {
		_ = r.dev.checkDeviceLost("CommandList::Close", hr)
		return stride, t.w, t.h, false
	}
	com3(r.dev.queue, slotQueueExecuteCommandLists, 1, uintptr(unsafe.Pointer(&r.cl)))
	fv := r.fenceSeq.Add(1)
	if hr := com3(r.dev.queue, slotQueueSignal, r.fence, uintptr(fv)); failed(hr) {
		_ = r.dev.checkDeviceLost("CommandQueue::Signal", hr)
		return stride, t.w, t.h, false
	}
	waitFence(r.fence, fv)
	if r.dev.IsLost() || uint64(com1(r.fence, slotFenceGetCompletedValue)) == ^uint64(0) {
		r.dev.MarkLost()
		return stride, t.w, t.h, false
	}
	src := unsafe.Slice((*byte)(r.readbackBuf.ptr), totBytes)
	for y := range t.h {
		copy(dst[y*stride:(y+1)*stride], src[y*rowPitch:y*rowPitch+stride])
	}
	if swapRB {
		for i := 0; i+3 < need; i += 4 {
			dst[i], dst[i+2] = dst[i+2], dst[i]
		}
	}
	return stride, t.w, t.h, true
}

func (r *Renderer) Destroy() {
	if r == nil {
		return
	}
	r.destroyOnce.Do(func() {
		r.waitMu.Lock()
		r.waitClosed = true
		stopEv, cancelEv, armEv := r.waitStopEv, r.waitCancelEv, r.waitArmEv
		r.waitMu.Unlock()
		if stopEv != 0 && procSetEvent != nil {
			procSetEvent.Call(stopEv)
		}
		r.waitWG.Wait()
		if stopEv != 0 {
			procCloseHandle.Call(stopEv)
			r.waitStopEv = 0
		}
		if cancelEv != 0 {
			procCloseHandle.Call(cancelEv)
			r.waitCancelEv = 0
		}
		if armEv != 0 {
			procCloseHandle.Call(armEv)
			r.waitArmEv = 0
		}
		r.abortFrame()
		r.waitAllInFlight()
		r.retireOverflowPools(0)
		r.drainRetiredDescHeaps(0, true)
		r.detachTexTimeline()
		r.destroyed.Store(true)
		if r.dev != nil {
			r.dev.psoRetirer.Unregister(r, releaseCOM)
		}
		for i := range swapBufferCount {
			releaseCOM(r.swapBufs[i].res)
			r.swapBufs[i] = gpuTex{}
		}
		for _, tp := range [6]*gpuTex{&r.offscreenTex, &r.depthTex, &r.scratchTex, &r.dstCopyTex, &r.swapCopyTex, &r.blurPingTex} {
			if tp.sharedHandle != 0 {
				procCloseHandle.Call(tp.sharedHandle)
			}
			releaseCOM(tp.res)
			*tp = gpuTex{}
		}
		r.releaseTexPool(&r.customBackPool)
		r.releaseTexPool(&r.blurPool)
		r.releaseTexPool(&r.perGroupPool)
		for _, ert := range r.exportRTs {
			if ert.tex.sharedHandle != 0 {
				procCloseHandle.Call(ert.tex.sharedHandle)
			}
			releaseCOM(ert.tex.res)
		}
		clear(r.exportRTs)
		for _, crt := range r.cacheRTs {
			releaseCOM(crt.tex.res)
		}
		clear(r.cacheRTs)
		r.readbackBuf.destroy()
		if r.store != nil {
			r.store.destroy()
		}
		for i := range r.slots {
			r.slots[i].destroy()
		}
		if r.sharedFenceHandle != 0 {
			procCloseHandle.Call(r.sharedFenceHandle)
			r.sharedFenceHandle = 0
		}
		if r.dcompVis != 0 {
			_ = com2(r.dcompVis, slotDCompVisSetContent, 0)
		}
		if r.dcompTgt != 0 {
			_ = com2(r.dcompTgt, slotDCompTgtSetRoot, 0)
		}
		if r.dcompDev != 0 {
			_ = com1(r.dcompDev, slotDCompDevCommit)
		}
		for _, p := range [10]*uintptr{&r.sharedFence, &r.fence, &r.cl7, &r.cl4, &r.cl, &r.waitableObj, &r.swapChain, &r.dcompVis, &r.dcompTgt, &r.dcompDev} {
			if *p == r.waitableObj && *p != 0 {
				procCloseHandle.Call(*p)
			} else {
				releaseCOM(*p)
			}
			*p = 0
		}
		if r.srvPool != nil {
			r.srvPool.destroy()
		}
		if r.cpuSRVPool != nil {
			r.cpuSRVPool.destroy()
		}
		if r.rtvPool != nil {
			r.rtvPool.destroy()
		}
		if r.dsvPool != nil {
			r.dsvPool.destroy()
		}
		if r.ownsDevRef && r.dev != nil {
			r.dev.Release()
			r.ownsDevRef = false
		}
	})
}
