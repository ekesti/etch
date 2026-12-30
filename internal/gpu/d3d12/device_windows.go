//go:build windows && (amd64 || arm64)

package d3d12

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"ekesti.dev/etch/internal/gfx/gpu"
)

var (
	sharedMu     sync.Mutex
	sharedDevice *Device
	prewarmOnce  sync.Once
)

type customPSOKey struct {
	regID     uint64
	matID     uint16
	matGen    uint32
	colorFmt  uint32
	blendMode gpu.MaterialBlendMode
	useDepth  bool
}

type corePSOSet struct {
	earlyZ, unified, unifiedNoDepth, backdrop, backdropNoDepth, clear, layerNormal, layerScratch, blitBGRA8, blitFmt, blitLinearFmt uintptr
}

// Device owns the shared ID3D12Device, direct ID3D12CommandQueue, IDXGIFactory4,
// SM 5.1 root signature, DXBC shaders, and PSO cache.
type Device struct {
	factory, adapter, dev, queue uintptr
	rootSig                      uintptr
	cmdSig                       uintptr

	psoCull, psoCullSpans, psoCullScatter, psoROIBlur uintptr
	dxil                                              map[string][]byte

	psoMu, customPSOMu sync.Mutex
	closeMu            sync.RWMutex
	psoSets            map[uint32]*corePSOSet
	customPSOs         map[customPSOKey]uintptr
	matRegs            map[uint64]weak.Pointer[gpu.MaterialRegistry]
	psoRetirer         gpu.PSORetirer[uintptr]

	uploadMu       sync.Mutex
	uploadAlloc    uintptr
	uploadCL       uintptr
	uploadFence    uintptr
	uploadVal      uint64
	uploadStageBuf gpuBuf

	idleMu    sync.Mutex
	idleFence uintptr
	idleVal   uint64

	cal                 CalConfig
	isUMA, isSoftware   bool
	enhancedBarriers    bool
	allowTearing        bool
	resourceBindingTier uint32
	srvDescInc          uint32
	rtvDescInc          uint32
	dsvDescInc          uint32
	refs                atomic.Int32
	lost                atomic.Bool
	closed              atomic.Bool
}

func PrewarmSharedDevice() {
	prewarmOnce.Do(func() {
		go func() {
			if dev, err := SharedDevice(); err == nil && dev != nil {
				dev.Release()
			}
		}()
	})
}

func SharedDevice() (*Device, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedDevice != nil && !sharedDevice.closed.Load() && !sharedDevice.lost.Load() {
		sharedDevice.refs.Add(1)
		return sharedDevice, nil
	}
	dev, err := NewDevice()
	if err != nil {
		return nil, err
	}
	// Hold 1 ref for the sharedDevice singleton and 1 ref for the caller (D3D12-05 / MT-08).
	dev.refs.Store(2)
	sharedDevice = dev
	return dev, nil
}

func NewDevice() (*Device, error) {
	if err := loadD3D12(); err != nil {
		return nil, err
	}
	debugOn := os.Getenv("ETCH_D3D12_DEBUG") == "1"
	if debugOn && procD3D12GetDebugInterface != nil && procD3D12GetDebugInterface.Find() == nil {
		var dbg uintptr
		iidDbg := parseGUID("344488b7-6846-474b-b989-f027448245e0")
		if hr, _, _ := procD3D12GetDebugInterface.Call(uintptr(unsafe.Pointer(&iidDbg)), uintptr(unsafe.Pointer(&dbg))); !failed(hr) && dbg != 0 {
			com1(dbg, 3) // EnableDebugLayer
			releaseCOM(dbg)
		}
	}
	var factory uintptr
	var hr uintptr
	if debugOn && procCreateDXGIFactory2 != nil && procCreateDXGIFactory2.Find() == nil {
		hr, _, _ = procCreateDXGIFactory2.Call(dxgiCreateFactoryDebug, uintptr(unsafe.Pointer(&iidIDXGIFactory4)), uintptr(unsafe.Pointer(&factory)))
	}
	if factory == 0 {
		hr, _, _ = procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory4)), uintptr(unsafe.Pointer(&factory)))
	}
	if failed(hr) || factory == 0 {
		return nil, hrErr("CreateDXGIFactory(IDXGIFactory4)", hr)
	}
	adapter, isSoft := pickAdapter(factory)
	var dev uintptr
	hr, _, _ = procD3D12CreateDevice.Call(adapter, d3dFeatureLevel12_0, uintptr(unsafe.Pointer(&iidID3D12Device)), uintptr(unsafe.Pointer(&dev)))
	if failed(hr) || dev == 0 {
		hr, _, _ = procD3D12CreateDevice.Call(adapter, d3dFeatureLevel11_0, uintptr(unsafe.Pointer(&iidID3D12Device)), uintptr(unsafe.Pointer(&dev)))
	}
	if failed(hr) || dev == 0 {
		releaseCOM(adapter)
		releaseCOM(factory)
		return nil, hrErr("D3D12CreateDevice", hr)
	}

	qDesc := d3d12CommandQueueDesc{Type: d3d12CmdListTypeDirect}
	var queue uintptr
	if hr := com4(dev, slotDevCreateCommandQueue, uintptr(unsafe.Pointer(&qDesc)), uintptr(unsafe.Pointer(&iidID3D12CommandQueue)), uintptr(unsafe.Pointer(&queue))); failed(hr) || queue == 0 {
		releaseCOM(dev)
		releaseCOM(adapter)
		releaseCOM(factory)
		return nil, hrErr("CreateCommandQueue", hr)
	}

	d := &Device{
		factory:    factory,
		adapter:    adapter,
		dev:        dev,
		queue:      queue,
		cal:        DefaultCalConfig(),
		isSoftware: isSoft,
		dxil:       make(map[string][]byte, 16),
		psoSets:    make(map[uint32]*corePSOSet, 2),
		customPSOs: make(map[customPSOKey]uintptr, 8),
		matRegs:    make(map[uint64]weak.Pointer[gpu.MaterialRegistry], 4),
	}
	d.refs.Store(1)
	d.queryCapabilities()
	if d.resourceBindingTier != 0 && d.resourceBindingTier < 2 {
		d.closeInternal(false)
		return nil, fmt.Errorf("d3d12: adapter ResourceBindingTier=%d < 2 (required for SM 5.1 dynamic indexing)", d.resourceBindingTier)
	}
	if err := d.initRootSigAndShaders(); err != nil {
		d.closeInternal(false)
		return nil, err
	}
	return d, nil
}

func pickAdapter(factory uintptr) (uintptr, bool) {
	var best uintptr
	for i := uint32(0); ; i++ {
		var adp uintptr
		if failed(com3(factory, slotFactoryEnumAdapters1, uintptr(i), uintptr(unsafe.Pointer(&adp)))) || adp == 0 {
			break
		}
		var desc dxgiAdapterDesc1
		if !failed(com2(adp, slotAdapterGetDesc1, uintptr(unsafe.Pointer(&desc)))) && (desc.Flags&2) == 0 {
			if hr, _, _ := procD3D12CreateDevice.Call(adp, d3dFeatureLevel11_0, uintptr(unsafe.Pointer(&iidID3D12Device)), 0); !failed(hr) {
				releaseCOM(best)
				return adp, false
			}
			if best == 0 {
				best = adp
				continue
			}
		}
		releaseCOM(adp)
	}
	if best != 0 {
		return best, false
	}
	var warp uintptr
	if !failed(com3(factory, slotFactoryEnumWarpAdapter, uintptr(unsafe.Pointer(&iidIDXGIAdapter1)), uintptr(unsafe.Pointer(&warp)))) && warp != 0 {
		return warp, true
	}
	return 0, false
}

func (d *Device) queryCapabilities() {
	d.srvDescInc = uint32(com2(d.dev, slotDevGetDescHandleIncrementSize, d3d12DescHeapTypeCBVSRVUAV))
	d.rtvDescInc = uint32(com2(d.dev, slotDevGetDescHandleIncrementSize, d3d12DescHeapTypeRTV))
	d.dsvDescInc = uint32(com2(d.dev, slotDevGetDescHandleIncrementSize, d3d12DescHeapTypeDSV))

	var arch [12]uint32 // D3D12_FEATURE_DATA_ARCHITECTURE1: NodeIndex, TileBasedRenderer, UMA, CacheCoherentUMA, IsolatedMMU
	if !failed(com4(d.dev, slotDevCheckFeatureSupport, d3d12FeatureArchitecture1, uintptr(unsafe.Pointer(&arch[0])), 20)) {
		d.isUMA = arch[2] != 0
	}
	var opts [15]uint32 // D3D12_FEATURE_DATA_D3D12_OPTIONS (60B): ResourceBindingTier is field [4]
	if !failed(com4(d.dev, slotDevCheckFeatureSupport, d3d12FeatureD3D12Options, uintptr(unsafe.Pointer(&opts[0])), uintptr(unsafe.Sizeof(opts)))) {
		d.resourceBindingTier = opts[4]
	}
	// All textures are created via legacy CreateCommittedResource, so keep
	// legacy ResourceBarrier unified across Windows 10 and Windows 11 rather
	// than mixing ID3D12GraphicsCommandList7::Barrier with legacy transitions.
	d.enhancedBarriers = false
	if f5 := queryCOM(d.factory, &iidIDXGIFactory5); f5 != 0 {
		var allow int32
		if !failed(com4(f5, slotFactoryCheckFeatureSupport, dxgiFeaturePresentAllowTearing, uintptr(unsafe.Pointer(&allow)), 4)) {
			d.allowTearing = allow != 0
		}
		releaseCOM(f5)
	}
}

func (d *Device) initRootSigAndShaders() error {
	// SM 5.1 Root Signature (Resource Binding Tier 1/2/3 universal, 124 SRVs <= 128, 6 UAVs <= 8):
	// [0] Root CBV b0, space0 (FrameUniforms / GroupOpUniforms / ClearUniforms / BlurParams)
	// [1] 8x 32-bit Root Constants b1, space0 (baseInstance, aux...)
	// [2] DescriptorTable t0..t23, space0 (22 structured + 2 raw ByteAddressBuffer SRVs for custom PS)
	// [3] DescriptorTable u0..u4,  space0 (5 frame buffer UAVs)
	// [4] DescriptorTable t0..t3,  space1 (4 pass-local Texture2D SRVs: custom/layer/blit/blur)
	// [5] DescriptorTable u0,      space1 (1 pass-local RWTexture2D UAV: ROI blur dst)
	// [6] DescriptorTable t0..t95, space2 (96 unified Texture2D SRVs: 48 atlas + 48 images/backdrops)
	// Static samplers: s0..s1, space0 + s0..s1, space1.
	rngs := [5]d3d12DescriptorRange1{
		{
			RangeType: d3d12DescRangeTypeSRV, NumDescriptors: heapFrameSRVCount,
			BaseShaderRegister: 0, RegisterSpace: 0, Flags: d3d12DescRangeFlagDataVolatile,
		},
		{
			RangeType: d3d12DescRangeTypeUAV, NumDescriptors: heapFrameUAVCount,
			BaseShaderRegister: 0, RegisterSpace: 0, Flags: d3d12DescRangeFlagDataVolatile,
		},
		{
			RangeType: d3d12DescRangeTypeSRV, NumDescriptors: 4,
			BaseShaderRegister: 0, RegisterSpace: 1, Flags: d3d12DescRangeFlagDataVolatile,
		},
		{
			RangeType: d3d12DescRangeTypeUAV, NumDescriptors: 1,
			BaseShaderRegister: 0, RegisterSpace: 1, Flags: d3d12DescRangeFlagDataVolatile,
		},
		{
			RangeType: d3d12DescRangeTypeSRV, NumDescriptors: maxTexTableSlots,
			BaseShaderRegister: 0, RegisterSpace: 2, Flags: d3d12DescRangeFlagDescVolatile | d3d12DescRangeFlagDataVolatile,
		},
	}
	var pinner runtime.Pinner
	pinner.Pin(&rngs[0])
	var params [7]d3d12RootParam1
	params[0] = d3d12RootParam1{ParameterType: d3d12RootParamTypeCBV, ShaderVisibility: d3d12ShaderVisAll}
	*(*d3d12RootDescriptor1)(unsafe.Pointer(&params[0].Data[0])) = d3d12RootDescriptor1{ShaderRegister: 0, RegisterSpace: 0}

	params[1] = d3d12RootParam1{ParameterType: d3d12RootParamType32BitConstants, ShaderVisibility: d3d12ShaderVisAll}
	*(*d3d12RootConstants)(unsafe.Pointer(&params[1].Data[0])) = d3d12RootConstants{ShaderRegister: 1, RegisterSpace: 0, Num32BitValues: 8}

	params[2] = d3d12RootParam1{ParameterType: d3d12RootParamTypeDescTable, ShaderVisibility: d3d12ShaderVisAll}
	*(*d3d12RootDescriptorTable1)(unsafe.Pointer(&params[2].Data[0])) = d3d12RootDescriptorTable1{NumRanges: 1, PRanges: uintptr(unsafe.Pointer(&rngs[0]))}

	params[3] = d3d12RootParam1{ParameterType: d3d12RootParamTypeDescTable, ShaderVisibility: d3d12ShaderVisAll}
	*(*d3d12RootDescriptorTable1)(unsafe.Pointer(&params[3].Data[0])) = d3d12RootDescriptorTable1{NumRanges: 1, PRanges: uintptr(unsafe.Pointer(&rngs[1]))}

	params[4] = d3d12RootParam1{ParameterType: d3d12RootParamTypeDescTable, ShaderVisibility: d3d12ShaderVisAll}
	*(*d3d12RootDescriptorTable1)(unsafe.Pointer(&params[4].Data[0])) = d3d12RootDescriptorTable1{NumRanges: 1, PRanges: uintptr(unsafe.Pointer(&rngs[2]))}

	params[5] = d3d12RootParam1{ParameterType: d3d12RootParamTypeDescTable, ShaderVisibility: d3d12ShaderVisAll}
	*(*d3d12RootDescriptorTable1)(unsafe.Pointer(&params[5].Data[0])) = d3d12RootDescriptorTable1{NumRanges: 1, PRanges: uintptr(unsafe.Pointer(&rngs[3]))}

	params[6] = d3d12RootParam1{ParameterType: d3d12RootParamTypeDescTable, ShaderVisibility: d3d12ShaderVisPixel}
	*(*d3d12RootDescriptorTable1)(unsafe.Pointer(&params[6].Data[0])) = d3d12RootDescriptorTable1{NumRanges: 1, PRanges: uintptr(unsafe.Pointer(&rngs[4]))}

	mkSamp := func(filter, reg, space uint32) d3d12StaticSamplerDesc {
		return d3d12StaticSamplerDesc{
			Filter: filter, AddrU: d3d12TexAddrClamp, AddrV: d3d12TexAddrClamp, AddrW: d3d12TexAddrClamp,
			MaxAnisotropy: 1, ComparisonFunc: d3d12ComparisonAlways, BorderColor: d3d12StaticBorderTransparent,
			MaxLOD: 3.4e38, ShaderRegister: reg, RegisterSpace: space, ShaderVisibility: d3d12ShaderVisAll,
		}
	}
	samps := [4]d3d12StaticSamplerDesc{
		mkSamp(d3d12FilterMinMagMipLinear, 0, 0),
		mkSamp(d3d12FilterMinMagMipPoint, 1, 0),
		mkSamp(d3d12FilterMinMagMipLinear, 0, 1),
		mkSamp(d3d12FilterMinMagMipPoint, 1, 1),
	}
	rsDesc := d3d12VersionedRootSigDesc{
		Version: d3d12RootSigVersion1_1,
		Desc1_1: d3d12RootSigDesc1{
			NumParameters:     uint32(len(params)),
			PParameters:       unsafe.Pointer(&params[0]),
			NumStaticSamplers: uint32(len(samps)),
			PStaticSamplers:   unsafe.Pointer(&samps[0]),
		},
	}
	var blob, errBlob uintptr
	hr, _, _ := procD3D12SerializeVersionedRootSig.Call(
		uintptr(unsafe.Pointer(&rsDesc)),
		uintptr(unsafe.Pointer(&blob)),
		uintptr(unsafe.Pointer(&errBlob)),
	)
	pinner.Unpin()
	var rsErrMsg string
	if errBlob != 0 {
		ptr := com1Ptr(errBlob, slotBlobGetPtr)
		sz := int(com1(errBlob, slotBlobGetSize))
		if ptr != nil && sz > 0 {
			rsErrMsg = string(unsafe.Slice((*byte)(ptr), sz))
		}
		releaseCOM(errBlob)
	}
	if failed(hr) || blob == 0 {
		if rsErrMsg != "" {
			return fmt.Errorf("d3d12: D3D12SerializeVersionedRootSignature failed (%#08x): %s", uint32(hr), rsErrMsg)
		}
		return hrErr("D3D12SerializeVersionedRootSignature", hr)
	}
	defer releaseCOM(blob)
	bPtr := com1(blob, slotBlobGetPtr)
	bSz := com1(blob, slotBlobGetSize)
	if hr := com6(d.dev, slotDevCreateRootSignature, 0, bPtr, bSz, uintptr(unsafe.Pointer(&iidID3D12RootSignature)), uintptr(unsafe.Pointer(&d.rootSig))); failed(hr) || d.rootSig == 0 {
		return hrErr("CreateRootSignature", hr)
	}

	// Command signature for ExecuteIndirect: 1x RootConstant (b1.x = baseInstance) + Draw(4, instanceCount, 0, 0).
	argDescs := [2]d3d12IndirectArgDesc{
		{Type: d3d12IndirectArgTypeConstant, Data: [3]uint32{1, 0, 1}},
		{Type: d3d12IndirectArgTypeDraw},
	}
	csDesc := d3d12CommandSignatureDesc{
		ByteStride: uint32(unsafe.Sizeof(indirectCmdArgsGPU{})),
		NumArgs:    2,
		PArgDescs:  unsafe.Pointer(&argDescs[0]),
	}
	if hr := com5(d.dev, slotDevCreateCommandSignature, uintptr(unsafe.Pointer(&csDesc)), d.rootSig, uintptr(unsafe.Pointer(&iidID3D12CommandSignature)), uintptr(unsafe.Pointer(&d.cmdSig))); failed(hr) || d.cmdSig == 0 {
		return hrErr("CreateCommandSignature", hr)
	}

	specs := [16]struct{ name, prof string }{
		{"cs_cull", "cs_5_1"}, {"cs_cull_spans", "cs_5_1"},
		{"cs_cull_scatter", "cs_5_1"}, {"cs_roi_blur", "cs_5_1"},
		{"vs_earlyz", "vs_5_1"}, {"ps_earlyz", "ps_5_1"},
		{"vs_unified", "vs_5_1"}, {"ps_unified", "ps_5_1"}, {"ps_backdrop", "ps_5_1"},
		{"vs_layer", "vs_5_1"}, {"ps_layer_scratch", "ps_5_1"}, {"ps_blit", "ps_5_1"}, {"ps_blit_linear", "ps_5_1"},
		{"vs_clear", "vs_5_1"}, {"ps_clear", "ps_5_1"},
		{"vs_custom", "vs_5_1"},
	}
	blobs := make([][]byte, len(specs))
	errs := make([]error, len(specs))
	workers := min(len(specs), max(runtime.GOMAXPROCS(0), 4))
	var nextIdx atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(specs) {
					return
				}
				sp := specs[idx]
				blobs[idx], errs[idx] = compileHLSLCached(embeddedHLSL, sp.name, sp.prof)
			}
		}()
	}
	wg.Wait()
	for i, sp := range specs {
		if errs[i] != nil {
			return errs[i]
		}
		d.dxil[sp.name] = blobs[i]
	}
	for i, name := range [4]string{"cs_cull", "cs_cull_spans", "cs_cull_scatter", "cs_roi_blur"} {
		pso, perr := d.createComputePSO(d.dxil[name])
		if perr != nil {
			return perr
		}
		*[4]*uintptr{&d.psoCull, &d.psoCullSpans, &d.psoCullScatter, &d.psoROIBlur}[i] = pso
	}
	return nil
}

func (d *Device) createComputePSO(cs []byte) (uintptr, error) {
	desc := d3d12ComputePipelineStateDesc{
		RootSignature: d.rootSig,
		CS:            d3d12ShaderBytecode{Ptr: unsafe.Pointer(&cs[0]), ByteLen: uintptr(len(cs))},
	}
	var pso uintptr
	hr := com4(d.dev, slotDevCreateComputePipelineState, uintptr(unsafe.Pointer(&desc)), uintptr(unsafe.Pointer(&iidID3D12PipelineState)), uintptr(unsafe.Pointer(&pso)))
	if failed(hr) || pso == 0 {
		return 0, hrErr("CreateComputePipelineState", hr)
	}
	return pso, nil
}

const (
	d3d12DualSrcNone  uint8 = 0
	d3d12DualSrcAlpha uint8 = 1
	d3d12DualSrcColor uint8 = 2
)

func (d *Device) buildGraphicsPSO(vs, ps []byte, colorFmt uint32, blendMode gpu.MaterialBlendMode, blendEnable bool, dualSrc uint8, depthEnable, depthWrite bool) (uintptr, error) {
	if len(vs) == 0 || len(ps) == 0 {
		return 0, fmt.Errorf("d3d12: empty shader bytecode")
	}
	rtBlend := d3d12RenderTargetBlendDesc{
		LogicOp:               d3d12LogicOpNoop,
		RenderTargetWriteMask: d3d12ColorWriteAll,
	}
	if blendEnable {
		rtBlend.BlendEnable = 1
		rtBlend.SrcBlend, rtBlend.SrcBlendAlpha = d3d12BlendOne, d3d12BlendOne
		rtBlend.BlendOp, rtBlend.BlendOpAlpha = d3d12BlendOpAdd, d3d12BlendOpAdd
		if dualSrc == d3d12DualSrcColor {
			rtBlend.DestBlend, rtBlend.DestBlendAlpha = d3d12BlendInvSrc1Color, d3d12BlendInvSrc1Alpha
		} else if dualSrc == d3d12DualSrcAlpha {
			rtBlend.DestBlend, rtBlend.DestBlendAlpha = d3d12BlendInvSrc1Alpha, d3d12BlendInvSrc1Alpha
		} else if blendMode == gpu.MaterialBlendAdd {
			rtBlend.DestBlend, rtBlend.DestBlendAlpha = d3d12BlendOne, d3d12BlendOne
		} else {
			rtBlend.DestBlend, rtBlend.DestBlendAlpha = d3d12BlendInvSrcAlpha, d3d12BlendInvSrcAlpha
		}
	}
	var desc d3d12GraphicsPipelineStateDesc
	desc.RootSignature = d.rootSig
	desc.VS = d3d12ShaderBytecode{Ptr: unsafe.Pointer(&vs[0]), ByteLen: uintptr(len(vs))}
	desc.PS = d3d12ShaderBytecode{Ptr: unsafe.Pointer(&ps[0]), ByteLen: uintptr(len(ps))}
	desc.BlendState.RenderTarget[0] = rtBlend
	desc.SampleMask = 0xFFFFFFFF
	desc.RasterizerState = d3d12RasterizerDesc{FillMode: d3d12FillModeSolid, CullMode: d3d12CullModeNone, DepthClipEnable: 1}
	if depthEnable {
		desc.DepthStencilState.DepthEnable = 1
		desc.DepthStencilState.DepthFunc = d3d12ComparisonLess
		if depthWrite {
			desc.DepthStencilState.DepthWriteMask = d3d12DepthWriteMaskAll
		}
		desc.DSVFormat = dxgiFormatD32Float
	} else {
		desc.DepthStencilState.DepthFunc = d3d12ComparisonAlways
	}
	desc.PrimitiveTopologyType = d3d12PrimTopoTypeTriangle
	desc.NumRenderTargets = 1
	desc.RTVFormats[0] = colorFmt
	desc.SampleCount = 1
	var pso uintptr
	hr := com4(d.dev, slotDevCreateGraphicsPipelineState, uintptr(unsafe.Pointer(&desc)), uintptr(unsafe.Pointer(&iidID3D12PipelineState)), uintptr(unsafe.Pointer(&pso)))
	if failed(hr) || pso == 0 {
		return 0, hrErr("CreateGraphicsPipelineState", hr)
	}
	return pso, nil
}

func (d *Device) ensurePSOSet(colorFmt uint32) (*corePSOSet, error) {
	d.psoMu.Lock()
	defer d.psoMu.Unlock()
	if s := d.psoSets[colorFmt]; s != nil {
		return s, nil
	}
	s := &corePSOSet{}
	specs := [11]struct {
		dst                            *uintptr
		vs, ps                         string
		fmt                            uint32
		blend                          bool
		dualSrc                        uint8
		depthEnable, depthWrite        bool
	}{
		{&s.earlyZ, "vs_earlyz", "ps_earlyz", colorFmt, false, d3d12DualSrcNone, true, true},
		{&s.unified, "vs_unified", "ps_unified", colorFmt, true, d3d12DualSrcColor, true, false},
		{&s.unifiedNoDepth, "vs_unified", "ps_unified", colorFmt, true, d3d12DualSrcColor, false, false},
		{&s.backdrop, "vs_unified", "ps_backdrop", colorFmt, true, d3d12DualSrcAlpha, true, false},
		{&s.backdropNoDepth, "vs_unified", "ps_backdrop", colorFmt, true, d3d12DualSrcAlpha, false, false},
		{&s.clear, "vs_clear", "ps_clear", colorFmt, false, d3d12DualSrcNone, false, false},
		{&s.layerNormal, "vs_layer", "ps_layer_scratch", colorFmt, true, d3d12DualSrcNone, false, false},
		{&s.layerScratch, "vs_layer", "ps_layer_scratch", colorFmt, false, d3d12DualSrcNone, false, false},
		{&s.blitBGRA8, "vs_layer", "ps_blit", dxgiFormatB8G8R8A8Unorm, false, d3d12DualSrcNone, false, false},
		{&s.blitFmt, "vs_layer", "ps_blit", colorFmt, false, d3d12DualSrcNone, false, false},
		{&s.blitLinearFmt, "vs_layer", "ps_blit_linear", colorFmt, false, d3d12DualSrcNone, false, false},
	}
	var err error
	for _, sp := range specs {
		if *sp.dst, err = d.buildGraphicsPSO(d.dxil[sp.vs], d.dxil[sp.ps], sp.fmt, gpu.MaterialBlendPremul, sp.blend, sp.dualSrc, sp.depthEnable, sp.depthWrite); err != nil {
			releasePSOSet(s)
			return nil, err
		}
	}
	d.psoSets[colorFmt] = s
	return s, nil
}

func releasePSOSet(s *corePSOSet) {
	if s == nil {
		return
	}
	for _, p := range [11]uintptr{s.earlyZ, s.unified, s.unifiedNoDepth, s.backdrop, s.backdropNoDepth, s.clear, s.layerNormal, s.layerScratch, s.blitBGRA8, s.blitFmt, s.blitLinearFmt} {
		releaseCOM(p)
	}
}

// isDXBCBytecode reports whether b is a valid FXC SM 4.x/5.x DXBC container
// (magic "DXBC" with an SHDR/SHEX chunk and no SM 6.x DXIL chunk), so it can
// be safely paired with FXC vs_5_1 bytecode without triggering D3D12 DXBC+DXIL mixing errors.
func isDXBCBytecode(b []byte) bool {
	if len(b) < 32 || b[0] != 'D' || b[1] != 'X' || b[2] != 'B' || b[3] != 'C' {
		return false
	}
	chunkCount := binary.LittleEndian.Uint32(b[28:32])
	if chunkCount == 0 || uint64(32)+uint64(chunkCount)*4 > uint64(len(b)) {
		return false
	}
	hasFXC := false
	for i := range chunkCount {
		off := binary.LittleEndian.Uint32(b[32+i*4 : 36+i*4])
		if uint64(off)+8 > uint64(len(b)) {
			return false
		}
		tag := string(b[off : off+4])
		if tag == "DXIL" || tag == "ILDB" {
			return false
		}
		if tag == "SHEX" || tag == "SHDR" {
			hasFXC = true
		}
	}
	return hasFXC
}

func (d *Device) trackMaterialRegistry(reg *gpu.MaterialRegistry) {
	if d == nil || reg == nil {
		return
	}
	regID := reg.RegistryID()
	d.customPSOMu.Lock()
	if d.closed.Load() {
		d.customPSOMu.Unlock()
		return
	}
	if wp, ok := d.matRegs[regID]; ok && wp.Value() == reg {
		d.customPSOMu.Unlock()
		return
	}
	d.matRegs[regID] = weak.Make(reg)
	d.customPSOMu.Unlock()
	reg.RegisterCloseHook(uintptr(unsafe.Pointer(d)), d.evictRegistryCustomPSOs)
	if d.closed.Load() {
		reg.UnregisterCloseHook(uintptr(unsafe.Pointer(d)))
	}
}

func (d *Device) evictRegistryCustomPSOs(regID uint64) {
	if d == nil || regID == 0 {
		return
	}
	d.customPSOMu.Lock()
	defer d.customPSOMu.Unlock()
	if d.closed.Load() {
		return
	}
	delete(d.matRegs, regID)
	for k, old := range d.customPSOs {
		if k.regID == regID {
			delete(d.customPSOs, k)
			d.psoRetirer.Retire(old, releaseCOM)
		}
	}
}

// sweepEvictedCustomPSOs retires cached custom PSOs belonging strictly to reg
// whose material slots were deleted or advanced to a new generation (D3D12-12).
func (d *Device) sweepEvictedCustomPSOs(reg *gpu.MaterialRegistry) {
	if d == nil || reg == nil {
		return
	}
	regID := reg.RegistryID()
	d.customPSOMu.Lock()
	defer d.customPSOMu.Unlock()
	if d.closed.Load() {
		return
	}
	for k, old := range d.customPSOs {
		if k.regID == regID && !reg.Has(k.matID, k.matGen) {
			delete(d.customPSOs, k)
			d.psoRetirer.Retire(old, releaseCOM)
		}
	}
}

func (d *Device) customPipeline(entry gpu.MaterialEntry, colorFmt uint32, useDepth bool) (uintptr, error) {
	if d == nil || d.closed.Load() || entry.ID == 0 {
		return 0, fmt.Errorf("d3d12: invalid custom pipeline device/material")
	}
	key := customPSOKey{entry.RegistryID, entry.ID, entry.Gen, colorFmt, entry.Desc.BlendMode, useDepth}
	d.customPSOMu.Lock()
	if d.closed.Load() {
		d.customPSOMu.Unlock()
		return 0, fmt.Errorf("d3d12: device closed")
	}
	if p := d.customPSOs[key]; p != 0 {
		d.customPSOMu.Unlock()
		return p, nil
	}
	for k, old := range d.customPSOs {
		if k.regID == entry.RegistryID && k.matID == entry.ID && k.matGen != entry.Gen && int32(entry.Gen-k.matGen) > 0 {
			delete(d.customPSOs, k)
			d.psoRetirer.Retire(old, releaseCOM)
		}
	}
	vsCustom := d.dxil["vs_custom"]
	d.customPSOMu.Unlock()

	// Compile HLSL and build the graphics PSO without holding customPSOMu so
	// other windows on SharedDevice never stall on disk I/O or D3DCompile (D3D12-17).
	// Hold closeMu.RLock across buildGraphicsPSO so Close() cannot release d.dev/d.rootSig.
	d.closeMu.RLock()
	defer d.closeMu.RUnlock()
	if d.closed.Load() {
		return 0, fmt.Errorf("d3d12: device closed")
	}
	var psBC []byte
	if isDXBCBytecode(entry.Desc.DXIL) {
		psBC = entry.Desc.DXIL
	}
	if len(psBC) == 0 {
		if entry.Desc.HLSLSource != "" {
			ep := entry.Desc.EntryPoint
			if ep == "" || ep == "etch_main" {
				ep = "_etch_custom_fs"
			}
			var err error
			if psBC, err = compileHLSLCached(entry.Desc.HLSLSource, ep, "ps_5_1"); err != nil {
				return 0, err
			}
		} else if len(entry.Desc.DXIL) > 0 {
			return 0, fmt.Errorf("d3d12: custom material %q provides non-DXBC bytecode (DXIL cannot mix with vs_5_1 DXBC) without HLSL source", entry.Desc.Name)
		} else {
			return 0, nil
		}
	}
	if d.closed.Load() {
		return 0, fmt.Errorf("d3d12: device closed")
	}
	// MaterialBlendOpaque emits premultiplied (rgb*cov, cov) from _etch_custom_fs
	// so enabling standard Premul blending preserves opaque replacement at cov==1
	// while smoothly anti-aliasing rounded/clipped edges (SW-05 #4).
	pso, err := d.buildGraphicsPSO(vsCustom, psBC, colorFmt, entry.Desc.BlendMode, true, d3d12DualSrcNone, useDepth, false)
	if err != nil {
		return 0, err
	}

	d.customPSOMu.Lock()
	defer d.customPSOMu.Unlock()
	if d.closed.Load() {
		releaseCOM(pso)
		return 0, fmt.Errorf("d3d12: device closed during custom pipeline build")
	}
	if existing := d.customPSOs[key]; existing != 0 {
		releaseCOM(pso)
		return existing, nil
	}
	for k, old := range d.customPSOs {
		if k.regID == entry.RegistryID && k.matID == entry.ID {
			if k.matGen != entry.Gen && int32(k.matGen-entry.Gen) > 0 && k.colorFmt == colorFmt && k.blendMode == entry.Desc.BlendMode && k.useDepth == useDepth {
				releaseCOM(pso)
				return old, nil
			}
			if k.matGen != entry.Gen && int32(entry.Gen-k.matGen) > 0 {
				delete(d.customPSOs, k)
				d.psoRetirer.Retire(old, releaseCOM)
			}
		}
	}
	d.customPSOs[key] = pso
	return pso, nil
}

func (d *Device) D3D12Device() uintptr {
	if d == nil {
		return 0
	}
	return d.dev
}
func (d *Device) CommandQueue() uintptr {
	if d == nil {
		return 0
	}
	return d.queue
}
func (d *Device) DXGIAdapter() uintptr {
	if d == nil {
		return 0
	}
	return d.adapter
}
func (d *Device) DXGIFactory() uintptr {
	if d == nil {
		return 0
	}
	return d.factory
}
func (d *Device) Software() bool { return d != nil && d.isSoftware }

// CreateSharedTextureBGRA allocates a shared BGRA8 D3D12 Texture2D on Etch's
// shared device along with its NT DXGI shared handle and stable monotonic UID.
// Caller releases both handles via ReleaseSharedTexture.
func CreateSharedTextureBGRA(width, height int) (res, sharedHandle, auxHandle uintptr) {
	return createSharedTexture(dxgiFormatB8G8R8A8Unorm, width, height)
}

// CreateSharedTextureRGBA allocates a shared RGBA8 D3D12 Texture2D on Etch's
// shared device along with its NT DXGI shared handle and stable monotonic UID.
// Caller releases both handles via ReleaseSharedTexture.
func CreateSharedTextureRGBA(width, height int) (res, sharedHandle, auxHandle uintptr) {
	return createSharedTexture(dxgiFormatR8G8B8A8Unorm, width, height)
}

func createSharedTexture(pf uint32, width, height int) (res, sharedHandle, auxHandle uintptr) {
	if width <= 0 || height <= 0 {
		return 0, 0, 0
	}
	dev, err := SharedDevice()
	if err != nil || dev == nil || dev.dev == 0 {
		if dev != nil {
			dev.Release()
		}
		return 0, 0, 0
	}
	defer dev.Release()
	t := createTex2D(dev.dev, nil, nil, pf, width, height, d3d12ResFlagAllowRenderTarget, d3d12ResStateCommon, d3d12BarrierLayoutCommon, true, d3d12DefaultCompMap4)
	if t.res == 0 || t.sharedHandle == 0 {
		ReleaseSharedTexture(t.res, t.sharedHandle)
		return 0, 0, 0
	}
	return t.res, t.sharedHandle, uintptr(t.uid)
}

// ReleaseSharedTexture closes the NT shared handle and releases the ID3D12Resource
// returned by CreateSharedTextureBGRA or CreateSharedTextureRGBA.
func ReleaseSharedTexture(res, sharedHandle uintptr) {
	if sharedHandle != 0 && procCloseHandle != nil {
		procCloseHandle.Call(sharedHandle)
	}
	releaseCOM(res)
}
func (d *Device) IsLost() bool {
	return d == nil || d.closed.Load() || d.lost.Load() || d.DeviceRemovedReason() != 0
}
func (d *Device) fastIsLost() bool {
	return d == nil || d.closed.Load() || d.lost.Load()
}
func (d *Device) MarkLost() {
	if d == nil {
		return
	}
	dropSingleton := false
	sharedMu.Lock()
	d.lost.Store(true)
	if sharedDevice == d {
		sharedDevice = nil
		dropSingleton = true
	}
	sharedMu.Unlock()
	if dropSingleton {
		d.Release()
	}
}
func (d *Device) DeviceRemovedReason() uintptr {
	if d == nil || d.dev == 0 {
		return 1
	}
	return com1(d.dev, slotDevGetDeviceRemovedReason)
}
func (d *Device) checkDeviceLost(op string, hr uintptr) error {
	code := uint32(hr)
	if code == dxgiErrDeviceRemoved || code == dxgiErrDeviceReset || (d != nil && d.DeviceRemovedReason() != 0) {
		if d != nil {
			d.MarkLost()
		}
		return gpu.ErrDeviceLost
	}
	return hrErr(op, hr)
}

// Release drops one caller reference acquired via SharedDevice() and closes the
// device once the final reference (including the detached singleton ref) drops.
func (d *Device) Release() {
	if d == nil {
		return
	}
	if d.refs.Add(-1) == 0 {
		d.Close()
	}
}

// drainQueueLockedWait signals a fresh fence on d.queue and waits until all
// submitted GPU work completes. Unlike WaitIdle, it does NOT bail out on
// d.closed so Close() can safely drain the GPU after setting d.closed = true
// (Gate G-04 / D3D12-06 / MT-09).
func (d *Device) drainQueueForClose() {
	if d == nil || d.dev == 0 || d.queue == 0 || d.lost.Load() || d.DeviceRemovedReason() != 0 {
		return
	}
	d.idleMu.Lock()
	defer d.idleMu.Unlock()
	if d.idleFence == 0 {
		if hr := com5(d.dev, slotDevCreateFence, 0, d3d12FenceFlagNone, uintptr(unsafe.Pointer(&iidID3D12Fence)), uintptr(unsafe.Pointer(&d.idleFence))); failed(hr) || d.idleFence == 0 {
			return
		}
	}
	d.idleVal++
	if hr := com3(d.queue, slotQueueSignal, d.idleFence, uintptr(d.idleVal)); failed(hr) {
		return
	}
	waitFence(d.idleFence, d.idleVal)
}

// WaitIdle signals a fresh fence on d.queue and waits until all previously
// submitted GPU and DXGI presentation work has completed.
func (d *Device) WaitIdle() {
	if d == nil || d.dev == 0 || d.queue == 0 || d.IsLost() {
		return
	}
	d.drainQueueForClose()
}

// UploadToTexture2D uploads top-down BGRA8 pixels to a D3D12 Texture2D resource synchronously.
func (d *Device) UploadToTexture2D(dstTex uintptr, pix []byte, stride, w, h int) error {
	if d == nil {
		return fmt.Errorf("d3d12: nil device for texture upload")
	}
	if dstTex == 0 || w <= 0 || h <= 0 || w > 16384 || h > 16384 || len(pix) == 0 {
		return fmt.Errorf("d3d12: invalid texture upload")
	}
	rowBytes := w * 4
	if stride < rowBytes || int64(h-1)*int64(stride)+int64(rowBytes) > int64(len(pix)) {
		return fmt.Errorf("d3d12: invalid texture upload stride/buffer size")
	}
	d.uploadMu.Lock()
	defer d.uploadMu.Unlock()
	if d.closed.Load() || d.lost.Load() || d.DeviceRemovedReason() != 0 {
		d.MarkLost()
		return gpu.ErrDeviceLost
	}
	if d.uploadAlloc == 0 {
		var alloc, cl, fence uintptr
		if hr := com4(d.dev, slotDevCreateCommandAllocator, d3d12CmdListTypeDirect, uintptr(unsafe.Pointer(&iidID3D12CommandAllocator)), uintptr(unsafe.Pointer(&alloc))); failed(hr) || alloc == 0 {
			return d.checkDeviceLost("CreateCommandAllocator(upload)", hr)
		}
		if hr := com7(d.dev, slotDevCreateCommandList, 0, d3d12CmdListTypeDirect, alloc, 0, uintptr(unsafe.Pointer(&iidID3D12GraphicsCommandList)), uintptr(unsafe.Pointer(&cl))); failed(hr) || cl == 0 {
			releaseCOM(alloc)
			return d.checkDeviceLost("CreateCommandList(upload)", hr)
		}
		_ = com1(cl, slotCLClose)
		if hr := com5(d.dev, slotDevCreateFence, 0, d3d12FenceFlagNone, uintptr(unsafe.Pointer(&iidID3D12Fence)), uintptr(unsafe.Pointer(&fence))); failed(hr) || fence == 0 {
			releaseCOM(cl)
			releaseCOM(alloc)
			return d.checkDeviceLost("CreateFence(upload)", hr)
		}
		d.uploadAlloc, d.uploadCL, d.uploadFence = alloc, cl, fence
	}
	rowPitch := (rowBytes + 255) &^ 255
	totBytes := uint64(rowPitch) * uint64(h)
	if _, ok := d.uploadStageBuf.ensure(d.dev, totBytes, 256); !ok || d.uploadStageBuf.res == 0 || d.uploadStageBuf.ptr == nil || d.uploadStageBuf.capBytes < totBytes {
		if d.DeviceRemovedReason() != 0 {
			d.MarkLost()
			return gpu.ErrDeviceLost
		}
		return fmt.Errorf("d3d12: failed to allocate %dB upload staging buffer", totBytes)
	}
	dstSlice := unsafe.Slice((*byte)(d.uploadStageBuf.ptr), totBytes)
	for y := range h {
		copy(dstSlice[y*rowPitch:y*rowPitch+rowBytes], pix[y*stride:y*stride+rowBytes])
	}
	if hr := com1(d.uploadAlloc, slotAllocReset); failed(hr) {
		return d.checkDeviceLost("CommandAllocator::Reset(upload)", hr)
	}
	if hr := com3(d.uploadCL, slotCLReset, d.uploadAlloc, 0); failed(hr) {
		return d.checkDeviceLost("CommandList::Reset(upload)", hr)
	}
	bar := d3d12ResourceBarrier{Transition: d3d12ResourceTransitionBarrier{Resource: dstTex, Subresource: 0xFFFFFFFF, StateBefore: d3d12ResStateCommon, StateAfter: d3d12ResStateCopyDest}}
	com3(d.uploadCL, slotCLResourceBarrier, 1, uintptr(unsafe.Pointer(&bar)))
	dstLoc := d3d12TextureCopyLocation{Resource: dstTex, Type: 0}
	srcLoc := d3d12TextureCopyLocation{Resource: d.uploadStageBuf.res, Type: 1, Placed: d3d12PlacedSubresourceFootprint{Format: dxgiFormatB8G8R8A8Unorm, Width: uint32(w), Height: uint32(h), Depth: 1, RowPitch: uint32(rowPitch)}}
	com7(d.uploadCL, slotCLCopyTextureRegion, uintptr(unsafe.Pointer(&dstLoc)), 0, 0, 0, uintptr(unsafe.Pointer(&srcLoc)), 0)
	bar.Transition.StateBefore, bar.Transition.StateAfter = d3d12ResStateCopyDest, d3d12ResStateCommon
	com3(d.uploadCL, slotCLResourceBarrier, 1, uintptr(unsafe.Pointer(&bar)))
	if hr := com1(d.uploadCL, slotCLClose); failed(hr) {
		return d.checkDeviceLost("CommandList::Close(upload)", hr)
	}
	com3(d.queue, slotQueueExecuteCommandLists, 1, uintptr(unsafe.Pointer(&d.uploadCL)))
	d.uploadVal++
	if hr := com3(d.queue, slotQueueSignal, d.uploadFence, uintptr(d.uploadVal)); failed(hr) {
		return d.checkDeviceLost("CommandQueue::Signal(upload)", hr)
	}
	waitFence(d.uploadFence, d.uploadVal)
	if d.DeviceRemovedReason() != 0 {
		d.MarkLost()
		return gpu.ErrDeviceLost
	}
	return nil
}

func (d *Device) Close() { d.closeInternal(true) }

func (d *Device) closeInternal(detach bool) {
	if d == nil || !d.closed.CompareAndSwap(false, true) {
		return
	}
	if detach {
		sharedMu.Lock()
		if sharedDevice == d {
			sharedDevice = nil
		}
		sharedMu.Unlock()
	}
	// Wait for any in-flight customPipeline builds and UploadToTexture2D to finish,
	// then drain the GPU queue BEFORE releasing COM objects (Gate G-04 / D3D12-06 / D3D12-17 / MT-09).
	d.closeMu.Lock()
	d.closeMu.Unlock()
	d.uploadMu.Lock()
	d.uploadMu.Unlock()
	d.drainQueueForClose()
	d.uploadMu.Lock()
	d.uploadStageBuf.destroy()
	releaseCOM(d.uploadFence)
	releaseCOM(d.uploadCL)
	releaseCOM(d.uploadAlloc)
	d.uploadFence, d.uploadCL, d.uploadAlloc = 0, 0, 0
	d.uploadMu.Unlock()
	d.idleMu.Lock()
	releaseCOM(d.idleFence)
	d.idleFence = 0
	d.idleMu.Unlock()
	d.customPSOMu.Lock()
	var regs []*gpu.MaterialRegistry
	for _, wp := range d.matRegs {
		if reg := wp.Value(); reg != nil {
			regs = append(regs, reg)
		}
	}
	clear(d.matRegs)
	d.psoRetirer.Drain(true, releaseCOM)
	for _, p := range d.customPSOs {
		releaseCOM(p)
	}
	clear(d.customPSOs)
	d.customPSOMu.Unlock()
	for _, reg := range regs {
		reg.UnregisterCloseHook(uintptr(unsafe.Pointer(d)))
	}
	d.psoMu.Lock()
	for _, s := range d.psoSets {
		releasePSOSet(s)
	}
	clear(d.psoSets)
	d.psoMu.Unlock()
	for _, p := range [8]*uintptr{&d.psoCull, &d.psoCullSpans, &d.psoCullScatter, &d.psoROIBlur, &d.cmdSig, &d.rootSig, &d.queue, &d.dev} {
		releaseCOM(*p)
		*p = 0
	}
	releaseCOM(d.adapter)
	releaseCOM(d.factory)
	d.adapter, d.factory = 0, 0
}
