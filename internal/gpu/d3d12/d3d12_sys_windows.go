//go:build windows && (amd64 || arm64)

package d3d12

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"structs"
	"sync"
	"syscall"
	"unsafe"

	c0rt "ekesti.dev/c0/rt"
)

type guid struct {
	_  structs.HostLayout
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

func parseGUID(s string) guid {
	p := strings.Split(s, "-")
	u32 := func(x string) uint32 { v, _ := strconv.ParseUint(x, 16, 32); return uint32(v) }
	u16 := func(x string) uint16 { v, _ := strconv.ParseUint(x, 16, 16); return uint16(v) }
	u8 := func(x string) byte { v, _ := strconv.ParseUint(x, 16, 8); return byte(v) }
	var d4 [8]byte
	d4[0], d4[1] = u8(p[3][0:2]), u8(p[3][2:4])
	for i := range 6 {
		d4[2+i] = u8(p[4][i*2 : i*2+2])
	}
	return guid{D1: u32(p[0]), D2: u16(p[1]), D3: u16(p[2]), D4: d4}
}

var (
	iidID3D12Device               = parseGUID("189819f1-1db6-4b57-be54-1821339b85f7")
	iidID3D12CommandQueue         = parseGUID("0ec870a6-5d7e-4c22-8cfc-5baae07616ed")
	iidID3D12CommandAllocator     = parseGUID("6102dee4-af59-4b09-b999-b44d73f09b24")
	iidID3D12GraphicsCommandList  = parseGUID("5b160d0f-ac1b-4185-8ba8-b3ae42a5a455")
	iidID3D12GraphicsCommandList4 = parseGUID("8754318e-d3a9-4541-98cf-645b50dc4874")
	iidID3D12GraphicsCommandList7 = parseGUID("dd171223-8b61-4769-90e3-160ccde4e2c1")
	iidID3D12DescriptorHeap       = parseGUID("8efb471d-616c-4f49-90f7-127bb763fa51")
	iidID3D12RootSignature        = parseGUID("c54a6b66-72df-4ee8-8be5-a946a1429214")
	iidID3D12PipelineState        = parseGUID("765a30f3-f624-4c6f-a828-ace948622445")
	iidID3D12Resource             = parseGUID("696442be-a72e-4059-bc79-5b5c98040fad")
	iidID3D12Fence                = parseGUID("0a753dcf-c4d8-4b91-adf6-be5a60d95a76")
	iidID3D12CommandSignature     = parseGUID("c36a797c-ec80-4f0a-8985-a7b2475082d1")
	iidIDXGIFactory4              = parseGUID("1bc6ea02-ef36-464f-bf0c-21ca39e5168a")
	iidIDXGIFactory5              = parseGUID("7632e1f5-ee65-4dca-87fd-84cd75f8838d")
	iidIDXGIAdapter1              = parseGUID("29038f61-3839-4626-91fd-086879011a05")
	iidIDXGISwapChain1            = parseGUID("790a45f7-0d42-4876-983a-0a55cfe6f4aa")
	iidIDXGISwapChain3            = parseGUID("94d99bdb-f1f8-4ab0-b236-7da0170edab1")
	iidID3DBlob                   = parseGUID("8ba5fb08-5195-40e2-ac58-0d989c3a0102")
	clsidDxcUtils                 = parseGUID("6245d6af-66e0-48fd-80b4-4d271796748c")
	clsidDxcCompiler              = parseGUID("73e22d93-e6ce-47f3-b5bf-f0664f39c1b0")
	iidIDxcUtils                  = parseGUID("4605c4cb-2019-492a-ada4-65f20bb7d67f")
	iidIDxcCompiler3              = parseGUID("228b4687-5a6a-4730-900c-9702b2203f54")
	iidIDxcResult                 = parseGUID("58346cda-dde7-4497-9461-6f87af5e0659")
	iidIDxcBlobUtf8               = parseGUID("3da636c9-ba71-4024-a301-30cbf125305b")
)

var (
	loaderOnce sync.Once
	loaderErr  error

	kernel32DLL *syscall.LazyDLL
	d3d12DLL    *syscall.LazyDLL
	dxgiDLL     *syscall.LazyDLL
	dxcDLL      *syscall.LazyDLL
	d3dCompDLL  *syscall.LazyDLL

	procD3D12CreateDevice              *syscall.LazyProc
	procD3D12GetDebugInterface         *syscall.LazyProc
	procD3D12SerializeVersionedRootSig *syscall.LazyProc
	procCreateDXGIFactory1             *syscall.LazyProc
	procCreateDXGIFactory2             *syscall.LazyProc
	procDxcCreateInstance              *syscall.LazyProc
	procD3DCompile                     *syscall.LazyProc
	procCreateEventW                   *syscall.LazyProc
	procSetEvent                       *syscall.LazyProc
	procResetEvent                     *syscall.LazyProc
	procWaitForSingleObject            *syscall.LazyProc
	procWaitForMultipleObjects         *syscall.LazyProc
	procCloseHandle                    *syscall.LazyProc
)

func loadD3D12() error {
	loaderOnce.Do(func() {
		kernel32DLL = syscall.NewLazyDLL("kernel32.dll")
		procGetSysDir := kernel32DLL.NewProc("GetSystemDirectoryW")
		buf := make([]uint16, syscall.MAX_PATH)
		n, _, _ := procGetSysDir.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		sysDir := `C:\Windows\System32`
		if n > 0 && int(n) <= len(buf) {
			sysDir = syscall.UTF16ToString(buf[:n])
		}
		sysDLL := func(name string) *syscall.LazyDLL { return syscall.NewLazyDLL(sysDir + `\` + name) }
		d3d12DLL = sysDLL("d3d12.dll")
		dxgiDLL = sysDLL("dxgi.dll")
		dxcDLL = sysDLL("dxcompiler.dll")
		d3dCompDLL = sysDLL("d3dcompiler_47.dll")

		procD3D12CreateDevice = d3d12DLL.NewProc("D3D12CreateDevice")
		procD3D12GetDebugInterface = d3d12DLL.NewProc("D3D12GetDebugInterface")
		procD3D12SerializeVersionedRootSig = d3d12DLL.NewProc("D3D12SerializeVersionedRootSignature")
		procCreateDXGIFactory1 = dxgiDLL.NewProc("CreateDXGIFactory1")
		procCreateDXGIFactory2 = dxgiDLL.NewProc("CreateDXGIFactory2")
		procDxcCreateInstance = dxcDLL.NewProc("DxcCreateInstance")
		procD3DCompile = d3dCompDLL.NewProc("D3DCompile")
		procCreateEventW = kernel32DLL.NewProc("CreateEventW")
		procSetEvent = kernel32DLL.NewProc("SetEvent")
		procResetEvent = kernel32DLL.NewProc("ResetEvent")
		procWaitForSingleObject = kernel32DLL.NewProc("WaitForSingleObject")
		procWaitForMultipleObjects = kernel32DLL.NewProc("WaitForMultipleObjects")
		procCloseHandle = kernel32DLL.NewProc("CloseHandle")

		if err := procD3D12CreateDevice.Find(); err != nil {
			loaderErr = fmt.Errorf("d3d12: D3D12CreateDevice unavailable: %w", err)
			return
		}
		if err := procD3D12SerializeVersionedRootSig.Find(); err != nil {
			loaderErr = fmt.Errorf("d3d12: D3D12SerializeVersionedRootSignature unavailable: %w", err)
			return
		}
		if err := procCreateDXGIFactory1.Find(); err != nil {
			loaderErr = fmt.Errorf("d3d12: CreateDXGIFactory1 unavailable: %w", err)
			return
		}
		if err := procD3DCompile.Find(); err != nil {
			loaderErr = fmt.Errorf("d3d12: d3dcompiler_47.dll D3DCompile unavailable: %w", err)
		}
	})
	return loaderErr
}

// COM vtable call helpers via c0rt (zero purego/syscall overhead in hot render loops).
// Each helper carrying caller-supplied pointers must be annotated with //go:uintptrescapes
// so Go moves uintptr(unsafe.Pointer(&local)) arguments to the heap and keeps them alive
// across stack growth on entry to runtime.cgocall.
//
//go:uintptrescapes
func com1(obj uintptr, slot int) uintptr { return c0rt.COMGP1(uintptr(slot*8), obj) }

//go:uintptrescapes
func com2(obj uintptr, slot int, a1 uintptr) uintptr {
	return c0rt.COMGP2(uintptr(slot*8), obj, a1)
}

//go:uintptrescapes
func com3(obj uintptr, slot int, a1, a2 uintptr) uintptr {
	return c0rt.COMGP3(uintptr(slot*8), obj, a1, a2)
}

//go:uintptrescapes
func com4(obj uintptr, slot int, a1, a2, a3 uintptr) uintptr {
	return c0rt.COMGP4(uintptr(slot*8), obj, a1, a2, a3)
}

//go:uintptrescapes
func com5(obj uintptr, slot int, a1, a2, a3, a4 uintptr) uintptr {
	return c0rt.COMGP5(uintptr(slot*8), obj, a1, a2, a3, a4)
}

//go:uintptrescapes
func com6(obj uintptr, slot int, a1, a2, a3, a4, a5 uintptr) uintptr {
	return c0rt.COMGP6(uintptr(slot*8), obj, a1, a2, a3, a4, a5)
}

//go:uintptrescapes
func com7(obj uintptr, slot int, a1, a2, a3, a4, a5, a6 uintptr) uintptr {
	return c0rt.COMGP7(uintptr(slot*8), obj, a1, a2, a3, a4, a5, a6)
}

//go:uintptrescapes
func com8(obj uintptr, slot int, a1, a2, a3, a4, a5, a6, a7 uintptr) uintptr {
	return c0rt.COMGP8(uintptr(slot*8), obj, a1, a2, a3, a4, a5, a6, a7)
}

func comGetCPUOrGPUHandle(heap uintptr, slot int) uint64 {
	var out uint64
	_ = com2(heap, slot, uintptr(unsafe.Pointer(&out)))
	return out
}

func comGetResDesc(res uintptr) d3d12ResourceDesc {
	var out d3d12ResourceDesc
	_ = com2(res, slotResGetDesc, uintptr(unsafe.Pointer(&out)))
	return out
}

//go:uintptrescapes
func comClearDepthStencilView(cl uintptr, dsv uintptr, flags uint32, depth float32, stencil uint8, numRects uint32, rects uintptr) {
	if runtime.GOARCH == "arm64" {
		f := c0rt.Frame{
			Fn:    uintptr(slotCLClearDepthStencilView * 8),
			Flags: c0rt.FlagCOM,
			GP:    [8]uintptr{cl, dsv, uintptr(flags), uintptr(stencil), uintptr(numRects), rects},
			FP:    [8]uint64{uint64(math.Float32bits(depth))},
		}
		f.Exec()
		return
	}
	var st [24]byte
	bp := unsafe.Pointer(&st[0])
	c0rt.WriteU64(bp, 0, 8, uint64(stencil))
	c0rt.WriteU64(bp, 8, 8, uint64(numRects))
	c0rt.WriteU64(bp, 16, 8, uint64(rects))
	f := c0rt.Frame{
		Fn:      uintptr(slotCLClearDepthStencilView * 8),
		Flags:   c0rt.FlagCOM,
		GP:      [8]uintptr{cl, dsv, uintptr(flags)},
		FP:      [8]uint64{3: uint64(math.Float32bits(depth))},
		Stack:   bp,
		StackSz: 24,
	}
	f.Exec()
}

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func hrErr(op string, hr uintptr) error {
	return fmt.Errorf("d3d12: %s failed (HRESULT %#08x)", op, uint32(hr))
}

func releaseCOM(obj uintptr) {
	if obj != 0 {
		com1(obj, 2)
	}
}

func queryCOM(obj uintptr, iid *guid) uintptr {
	if obj == 0 {
		return 0
	}
	var out uintptr
	if failed(com3(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))) {
		return 0
	}
	return out
}

// COM vtable slot indices (0..2 = IUnknown).
const (
	// ID3D12Device (0..43)
	slotDevCreateCommandQueue          = 8
	slotDevCreateCommandAllocator      = 9
	slotDevCreateGraphicsPipelineState = 10
	slotDevCreateComputePipelineState  = 11
	slotDevCreateCommandList           = 12
	slotDevCheckFeatureSupport         = 13
	slotDevCreateDescriptorHeap        = 14
	slotDevGetDescHandleIncrementSize  = 15
	slotDevCreateRootSignature         = 16
	slotDevCreateConstantBufferView    = 17
	slotDevCreateShaderResourceView    = 18
	slotDevCreateUnorderedAccessView   = 19
	slotDevCreateRenderTargetView      = 20
	slotDevCreateDepthStencilView      = 21
	slotDevCreateSampler               = 22
	slotDevCopyDescriptorsSimple       = 24
	slotDevCreateCommittedResource     = 27
	slotDevCreateSharedHandle          = 31
	slotDevOpenSharedHandle            = 32
	slotDevCreateFence                 = 36
	slotDevGetDeviceRemovedReason      = 37
	slotDevGetCopyableFootprints       = 38
	slotDevCreateCommandSignature      = 41

	// ID3D12CommandQueue
	slotQueueExecuteCommandLists = 10
	slotQueueSignal              = 14
	slotQueueWait                = 15
	slotQueueGetTimestampFreq    = 16

	// ID3D12CommandAllocator
	slotAllocReset = 8

	// ID3D12DescriptorHeap
	slotHeapGetCPUStart = 9
	slotHeapGetGPUStart = 10

	// ID3D12Fence
	slotFenceGetCompletedValue  = 8
	slotFenceSetEventCompletion = 9
	slotFenceSignal             = 10

	// ID3D12Resource
	slotResMap               = 8
	slotResUnmap             = 9
	slotResGetDesc           = 10
	slotResGetGPUVirtualAddr = 11

	// ID3D12GraphicsCommandList (9..59) + List4 (68..69) + List7 (80)
	slotCLClose                      = 9
	slotCLReset                      = 10
	slotCLDrawInstanced              = 12
	slotCLDispatch                   = 14
	slotCLCopyBufferRegion           = 15
	slotCLCopyTextureRegion          = 16
	slotCLIASetPrimitiveTopology     = 20
	slotCLRSSetViewports             = 21
	slotCLRSSetScissorRects          = 22
	slotCLSetPipelineState           = 25
	slotCLResourceBarrier            = 26
	slotCLSetDescriptorHeaps         = 28
	slotCLSetComputeRootSignature    = 29
	slotCLSetGraphicsRootSignature   = 30
	slotCLSetComputeRootDescTable    = 31
	slotCLSetGraphicsRootDescTable   = 32
	slotCLSetComputeRoot32BitConst   = 33
	slotCLSetGraphicsRoot32BitConst  = 34
	slotCLSetComputeRoot32BitConsts  = 35
	slotCLSetGraphicsRoot32BitConsts = 36
	slotCLSetComputeRootCBV          = 37
	slotCLSetGraphicsRootCBV         = 38
	slotCLOMSetRenderTargets         = 46
	slotCLClearDepthStencilView      = 47
	slotCLClearRenderTargetView      = 48
	slotCLExecuteIndirect            = 59
	slotCLBeginRenderPass            = 68
	slotCLEndRenderPass              = 69
	slotCLBarrier                    = 80

	// ID3DBlob / IDxcBlob
	slotBlobGetPtr  = 3
	slotBlobGetSize = 4

	// IDXGIFactory*
	slotFactoryMakeWindowAssoc        = 8
	slotFactoryEnumAdapters1          = 12
	slotFactoryCreateSwapChainForHwnd = 15
	slotFactoryCreateSwapChainForComp = 24
	slotFactoryEnumWarpAdapter        = 27
	slotFactoryCheckFeatureSupport    = 28

	// IDXGIAdapter1
	slotAdapterGetDesc1 = 10

	// IDXGISwapChain* (IDXGISwapChain1 occupies 18..28, IDXGISwapChain2 starts at 29, IDXGISwapChain3 at 36)
	slotSwapPresent                    = 8
	slotSwapGetBuffer                  = 9
	slotSwapResizeBuffers              = 13
	slotSwapPresent1                   = 22
	slotSwapSetBackgroundColor         = 25
	slotSwapSetMaxFrameLatency         = 31
	slotSwapGetFrameLatencyWaitableObj = 33
	slotSwapGetCurrentBackBufferIndex  = 36

	// DXC
	slotDxcUtilsCreateBlob  = 6
	slotDxcCompiler3Compile = 3
	slotDxcResultGetStatus  = 3
	slotDxcResultGetOutput  = 7
)

// D3D12 / DXGI constants.
const (
	d3dFeatureLevel11_0 = 0xb000
	d3dFeatureLevel12_0 = 0xc000
	d3dShaderModel6_6   = 0x66

	d3d12FeatureD3D12Options   = 0
	d3d12FeatureArchitecture1  = 16
	d3d12FeatureShaderModel    = 7
	d3d12FeatureD3D12Options12 = 41

	d3d12CmdListTypeDirect = 0

	d3d12HeapTypeDefault  = 1
	d3d12HeapTypeUpload   = 2
	d3d12HeapTypeReadback = 3

	d3d12HeapFlagNone   = 0
	d3d12HeapFlagShared = 1

	d3d12ResDimBuffer    = 1
	d3d12ResDimTexture2D = 3

	d3d12TexLayoutUnknown  = 0
	d3d12TexLayoutRowMajor = 1

	d3d12ResFlagNone                 = 0
	d3d12ResFlagAllowRenderTarget    = 0x1
	d3d12ResFlagAllowDepthStencil    = 0x2
	d3d12ResFlagAllowUnorderedAccess = 0x4
	d3d12ResFlagDenyShaderResource   = 0x8

	d3d12ResStateCommon          = 0
	d3d12ResStateRenderTarget    = 0x4
	d3d12ResStateUnorderedAccess = 0x8
	d3d12ResStateDepthWrite      = 0x10
	d3d12ResStateDepthRead       = 0x20
	d3d12ResStateNonPixelSR      = 0x40
	d3d12ResStatePixelSR         = 0x80
	d3d12ResStateAllShaderRes    = 0x40 | 0x80
	d3d12ResStateIndirectArg     = 0x200
	d3d12ResStateCopyDest        = 0x400
	d3d12ResStateCopySource      = 0x800
	d3d12ResStateGenericRead     = 0x1 | 0x2 | 0x40 | 0x80 | 0x200 | 0x800
	d3d12ResStatePresent         = 0

	// Enhanced Barrier constants (ID3D12GraphicsCommandList7)
	d3d12BarrierTypeGlobal  = 0
	d3d12BarrierTypeTexture = 1
	d3d12BarrierTypeBuffer  = 2

	d3d12BarrierSyncNone           = 0x0
	d3d12BarrierSyncAll            = 0x1
	d3d12BarrierSyncDraw           = 0x2
	d3d12BarrierSyncVertexShading  = 0x8
	d3d12BarrierSyncPixelShading   = 0x10
	d3d12BarrierSyncDepthStencil   = 0x20
	d3d12BarrierSyncRenderTarget   = 0x40
	d3d12BarrierSyncComputeShading = 0x80
	d3d12BarrierSyncCopy           = 0x200
	d3d12BarrierSyncAllShading     = d3d12BarrierSyncVertexShading | d3d12BarrierSyncPixelShading | d3d12BarrierSyncComputeShading

	d3d12BarrierAccessCommon       = 0
	d3d12BarrierAccessVertexBuffer = 0x1
	d3d12BarrierAccessConstantBuf  = 0x2
	d3d12BarrierAccessRenderTarget = 0x8
	d3d12BarrierAccessUnorderedAcc = 0x10
	d3d12BarrierAccessDepthWrite   = 0x20
	d3d12BarrierAccessDepthRead    = 0x40
	d3d12BarrierAccessShaderRes    = 0x80
	d3d12BarrierAccessCopyDest     = 0x800
	d3d12BarrierAccessCopySource   = 0x1000
	d3d12BarrierAccessNoAccess     = 0x80000000

	d3d12BarrierLayoutUndefined       = ^uint32(0)
	d3d12BarrierLayoutCommon          = 0
	d3d12BarrierLayoutPresent         = 0
	d3d12BarrierLayoutGenericRead     = 1
	d3d12BarrierLayoutRenderTarget    = 2
	d3d12BarrierLayoutUnorderedAccess = 3
	d3d12BarrierLayoutDepthWrite      = 4
	d3d12BarrierLayoutDepthRead       = 5
	d3d12BarrierLayoutShaderResource  = 6
	d3d12BarrierLayoutCopySource      = 7
	d3d12BarrierLayoutCopyDest        = 8

	d3d12DescHeapTypeCBVSRVUAV = 0
	d3d12DescHeapTypeRTV       = 2
	d3d12DescHeapTypeDSV       = 3
	d3d12DescHeapFlagNone      = 0
	d3d12DescHeapFlagShaderVis = 1

	d3d12RootSigVersion1_1           = 0x2
	d3d12RootSigFlagDirectHeapIdx    = 0x400 // D3D12_ROOT_SIGNATURE_FLAG_CBV_SRV_UAV_HEAP_DIRECTLY_INDEXED
	d3d12RootSigFlagSamplerHeapIdx   = 0x800 // D3D12_ROOT_SIGNATURE_FLAG_SAMPLER_HEAP_DIRECTLY_INDEXED
	d3d12RootParamTypeDescTable      = 0
	d3d12RootParamType32BitConstants = 1
	d3d12RootParamTypeCBV            = 2
	d3d12DescRangeTypeSRV            = 0
	d3d12DescRangeTypeUAV            = 1
	d3d12DescRangeFlagDescVolatile   = 0x1
	d3d12DescRangeFlagDataVolatile   = 0x2
	d3d12ShaderVisAll                = 0
	d3d12ShaderVisVertex             = 1
	d3d12ShaderVisPixel              = 5

	d3d12FilterMinMagMipLinear   = 0x15
	d3d12FilterMinMagMipPoint    = 0x0
	d3d12TexAddrClamp            = 3
	d3d12StaticBorderTransparent = 0

	d3d12BlendZero         = 1
	d3d12BlendOne          = 2
	d3d12BlendInvSrcAlpha  = 6
	d3d12BlendInvSrc1Color = 17
	d3d12BlendInvSrc1Alpha = 19
	d3d12BlendOpAdd        = 1
	d3d12LogicOpNoop      = 4
	d3d12ColorWriteAll    = 0xf

	d3d12FillModeSolid      = 3
	d3d12CullModeNone       = 1
	d3d12DepthWriteMaskZero = 0
	d3d12DepthWriteMaskAll  = 1
	d3d12ComparisonLess     = 2
	d3d12ComparisonAlways   = 8

	d3d12PrimTopoTypeTriangle = 3
	d3dPrimTopoTriangleStrip  = 5

	d3d12SRVDimBuffer    = 1
	d3d12SRVDimTexture2D = 4
	d3d12UAVDimBuffer    = 1
	d3d12UAVDimTexture2D = 4
	d3d12RTVDimTexture2D = 4
	d3d12DSVDimTexture2D = 3
	d3d12DefaultCompMap4 = 0x1688 // D3D12_DEFAULT_SHADER_4_COMPONENT_MAPPING
	d3d12R8ToA4CompMap   = 0x1000 // R->R,R,R,R? Using R000? Standard 4-comp mapping: R,0,0,1 = (0)|(4<<3)|(4<<6)|(5<<9) = 0x1680? Wait: RRRR = 0|(0<<3)|(0<<6)|(0<<9) = 0x0000! Wait: D3D12_ENCODE_SHADER_4_COMPONENT_MAPPING(0,1,2,3) = 0x1688! For RRRR: (0)|(0<<3)|(0<<6)|(0<<9)|(1<<12) = 0x1000!

	d3d12IndirectArgTypeDraw     = 0
	d3d12IndirectArgTypeConstant = 5

	d3d12RenderPassBegDiscard  = 0
	d3d12RenderPassBegPreserve = 1
	d3d12RenderPassBegClear    = 2
	d3d12RenderPassBegNoAccess = 3
	d3d12RenderPassEndDiscard  = 0
	d3d12RenderPassEndPreserve = 1
	d3d12RenderPassEndNoAccess = 3

	d3d12FenceFlagNone   = 0
	d3d12FenceFlagShared = 0x1

	dxgiFormatUnknown       = 0
	dxgiFormatR32Typeless   = 39
	dxgiFormatD32Float      = 40
	dxgiFormatR32Float      = 41
	dxgiFormatR32Uint       = 42
	dxgiFormatR8G8B8A8Unorm = 28
	dxgiFormatR8G8Unorm     = 49
	dxgiFormatR8Unorm       = 61
	dxgiFormatB8G8R8A8Unorm = 87

	dxgiUsageShaderInput           = 1 << 4
	dxgiUsageRenderTargetOutput    = 1 << 5
	dxgiSwapEffectFlipSequential   = 3
	dxgiSwapEffectFlipDiscard      = 4
	dxgiScalingStretch             = 0
	dxgiScalingNone                = 1
	dxgiAlphaModeUnspecified       = 0
	dxgiAlphaModePremultiplied     = 1
	dxgiAlphaModeStraight          = 2
	dxgiAlphaModeIgnore            = 3
	dxgiSwapChainFlagAllowTearing  = 0x800
	dxgiSwapChainFlagWaitableObj   = 0x40
	dxgiPresentDoNotWait           = 0x8
	dxgiPresentAllowTearing        = 0x200
	dxgiFeaturePresentAllowTearing = 0
	dxgiMWANoAltEnter              = 1 << 1
	dxgiCreateFactoryDebug         = 0x1

	dxgiErrWasStillDrawing = 0x887A000A
	dxgiErrDeviceRemoved   = 0x887A0005
	dxgiErrDeviceReset     = 0x887A0007
	infiniteWait           = 0xFFFFFFFF

	dxcOutObject = 1
	dxcOutErrors = 2
	dxcCPUTF8    = 65001
)

// Win32 / D3D12 ABI structs.
type d3d12CommandQueueDesc struct {
	_        structs.HostLayout
	Type     uint32
	Priority int32
	Flags    uint32
	NodeMask uint32
}

type d3d12DescriptorHeapDesc struct {
	_              structs.HostLayout
	Type           uint32
	NumDescriptors uint32
	Flags          uint32
	NodeMask       uint32
}

type d3d12HeapProperties struct {
	_                structs.HostLayout
	Type             uint32
	CPUPageProperty  uint32
	MemoryPoolPref   uint32
	CreationNodeMask uint32
	VisibleNodeMask  uint32
}

type d3d12ResourceDesc struct {
	_                structs.HostLayout
	Dimension        uint32
	Alignment        uint64
	Width            uint64
	Height           uint32
	DepthOrArraySize uint16
	MipLevels        uint16
	Format           uint32
	SampleCount      uint32
	SampleQuality    uint32
	Layout           uint32
	Flags            uint32
}

type d3d12ClearValue struct {
	_      structs.HostLayout
	Format uint32
	Color  [4]float32
}

type d3d12ShaderBytecode struct {
	_       structs.HostLayout
	Ptr     unsafe.Pointer
	ByteLen uintptr
}

type d3d12RenderTargetBlendDesc struct {
	_                     structs.HostLayout
	BlendEnable           int32
	LogicOpEnable         int32
	SrcBlend              uint32
	DestBlend             uint32
	BlendOp               uint32
	SrcBlendAlpha         uint32
	DestBlendAlpha        uint32
	BlendOpAlpha          uint32
	LogicOp               uint32
	RenderTargetWriteMask uint8
	_                     [3]byte
}

type d3d12BlendDesc struct {
	_                      structs.HostLayout
	AlphaToCoverageEnable  int32
	IndependentBlendEnable int32
	RenderTarget           [8]d3d12RenderTargetBlendDesc
}

type d3d12RasterizerDesc struct {
	_                     structs.HostLayout
	FillMode              uint32
	CullMode              uint32
	FrontCounterClockwise int32
	DepthBias             int32
	DepthBiasClamp        float32
	SlopeScaledDepthBias  float32
	DepthClipEnable       int32
	MultisampleEnable     int32
	AntialiasedLineEnable int32
	ForcedSampleCount     uint32
	ConservativeRaster    uint32
}

type d3d12DepthStencilOpDesc struct {
	_                  structs.HostLayout
	StencilFailOp      uint32
	StencilDepthFailOp uint32
	StencilPassOp      uint32
	StencilFunc        uint32
}

type d3d12DepthStencilDesc struct {
	_                structs.HostLayout
	DepthEnable      int32
	DepthWriteMask   uint32
	DepthFunc        uint32
	StencilEnable    int32
	StencilReadMask  uint8
	StencilWriteMask uint8
	_                [2]byte
	FrontFace        d3d12DepthStencilOpDesc
	BackFace         d3d12DepthStencilOpDesc
}

type d3d12GraphicsPipelineStateDesc struct {
	_                     structs.HostLayout
	RootSignature         uintptr
	VS, PS, DS, HS, GS    d3d12ShaderBytecode
	SODecl                uintptr
	SONumEntries          uint32
	_                     uint32
	SOBufStrides          uintptr
	SONumStrides          uint32
	SORastStream          uint32
	BlendState            d3d12BlendDesc
	SampleMask            uint32
	RasterizerState       d3d12RasterizerDesc
	DepthStencilState     d3d12DepthStencilDesc
	InputElementDescs     uintptr
	InputNumElements      uint32
	_                     uint32 // C++ D3D12_INPUT_LAYOUT_DESC 4B tail pad (sizeof == 16, alignof == 8)
	IBStripCutValue       uint32
	PrimitiveTopologyType uint32
	NumRenderTargets      uint32
	RTVFormats            [8]uint32
	DSVFormat             uint32
	SampleCount           uint32
	SampleQuality         uint32
	NodeMask              uint32
	CachedPSO             d3d12ShaderBytecode
	Flags                 uint32
}

type d3d12ComputePipelineStateDesc struct {
	_             structs.HostLayout
	RootSignature uintptr
	CS            d3d12ShaderBytecode
	NodeMask      uint32
	CachedPSO     d3d12ShaderBytecode
	Flags         uint32
}

type d3d12Viewport struct {
	_                                             structs.HostLayout
	TopLeftX, TopLeftY, Width, Height, MinD, MaxD float32
}

type d3d12Rect struct {
	_                        structs.HostLayout
	Left, Top, Right, Bottom int32
}

type d3d12Box struct {
	_                                     structs.HostLayout
	Left, Top, Front, Right, Bottom, Back uint32
}

type d3d12PlacedSubresourceFootprint struct {
	_        structs.HostLayout
	Offset   uint64
	Format   uint32
	Width    uint32
	Height   uint32
	Depth    uint32
	RowPitch uint32
}

type d3d12TextureCopyLocation struct {
	_        structs.HostLayout
	Resource uintptr
	Type     uint32 // 0 = SubresourceIndex, 1 = PlacedFootprint
	_        uint32
	Placed   d3d12PlacedSubresourceFootprint
}

type d3d12ResourceTransitionBarrier struct {
	_           structs.HostLayout
	Resource    uintptr
	Subresource uint32
	StateBefore uint32
	StateAfter  uint32
}

type d3d12ResourceBarrier struct {
	_          structs.HostLayout
	Type       uint32
	Flags      uint32
	Transition d3d12ResourceTransitionBarrier
}

type d3d12BufferBarrier struct {
	_                         structs.HostLayout
	SyncBefore, SyncAfter     uint32
	AccessBefore, AccessAfter uint32
	Resource                  uintptr
	Offset, Size              uint64
}

type d3d12BarrierSubresourceRange struct {
	_                                                                                          structs.HostLayout
	IndexOrFirstMipLevel, NumMipLevels, FirstArraySlice, NumArraySlices, FirstPlane, NumPlanes uint32
}

type d3d12TextureBarrier struct {
	_                         structs.HostLayout
	SyncBefore, SyncAfter     uint32
	AccessBefore, AccessAfter uint32
	LayoutBefore, LayoutAfter uint32
	Resource                  uintptr
	Subresources              d3d12BarrierSubresourceRange
	Flags                     uint32
}

type d3d12BarrierGroup struct {
	_           structs.HostLayout
	Type        uint32
	NumBarriers uint32
	Barriers    unsafe.Pointer
}

type d3d12RenderPassBeginningAccess struct {
	_          structs.HostLayout
	Type       uint32
	ClearValue d3d12ClearValue
}

type d3d12RenderPassEndingAccess struct {
	_       structs.HostLayout
	Type    uint32
	_       uint32    // 8B alignment before D3D12_RENDER_PASS_ENDING_ACCESS_RESOLVE_PARAMETERS (48B, alignof == 8)
	Resolve [6]uint64 // unused when Type != RESOLVE; total struct sizeof == 56
}

type d3d12RenderPassRenderTargetDesc struct {
	_               structs.HostLayout
	CPUDesc         uint64
	BeginningAccess d3d12RenderPassBeginningAccess
	EndingAccess    d3d12RenderPassEndingAccess
}

type d3d12RenderPassDepthStencilDesc struct {
	_                      structs.HostLayout
	CPUDesc                uint64
	DepthBeginningAccess   d3d12RenderPassBeginningAccess
	StencilBeginningAccess d3d12RenderPassBeginningAccess
	DepthEndingAccess      d3d12RenderPassEndingAccess
	StencilEndingAccess    d3d12RenderPassEndingAccess
}

type d3d12SRVDesc struct {
	_                       structs.HostLayout
	Format                  uint32
	ViewDimension           uint32
	Shader4ComponentMapping uint32
	_                       uint32
	Data                    [3]uint64
}

type d3d12UAVDesc struct {
	_             structs.HostLayout
	Format        uint32
	ViewDimension uint32
	Data          [4]uint64
}

type d3d12RTVDesc struct {
	_             structs.HostLayout
	Format        uint32
	ViewDimension uint32
	Data          [3]uint32
}

type d3d12DSVDesc struct {
	_             structs.HostLayout
	Format        uint32
	ViewDimension uint32
	Flags         uint32
	Data          [3]uint32
}

type dxgiSwapChainDesc1 struct {
	_             structs.HostLayout
	Width, Height uint32
	Format        uint32
	Stereo        int32
	SampleCount   uint32
	SampleQuality uint32
	BufferUsage   uint32
	BufferCount   uint32
	Scaling       uint32
	SwapEffect    uint32
	AlphaMode     uint32
	Flags         uint32
}

type dxgiPresentParameters struct {
	_               structs.HostLayout
	DirtyRectsCount uint32
	_               uint32
	PDirtyRects     unsafe.Pointer
	PScrollRect     uintptr
	PScrollOffset   uintptr
}

type dxgiAdapterDesc1 struct {
	_                                          structs.HostLayout
	Description                                [128]uint16
	VendorId, DeviceId, SubSysId, Revision     uint32
	DedicatedVideoMem, DedicatedSysMem, Shared uintptr
	AdapterLuid                                [2]uint32
	Flags                                      uint32
}

type d3d12RootDescriptorTable1 struct {
	_         structs.HostLayout
	NumRanges uint32
	_         uint32
	PRanges   uintptr
}

type d3d12DescriptorRange1 struct {
	_                            structs.HostLayout
	RangeType                    uint32
	NumDescriptors               uint32
	BaseShaderRegister           uint32
	RegisterSpace                uint32
	Flags                        uint32
	OffsetInDescriptorsFromStart uint32
}

type d3d12RootConstants struct {
	_              structs.HostLayout
	ShaderRegister uint32
	RegisterSpace  uint32
	Num32BitValues uint32
}

type d3d12RootDescriptor1 struct {
	_              structs.HostLayout
	ShaderRegister uint32
	RegisterSpace  uint32
	Flags          uint32
}

type d3d12RootParam1 struct {
	_                structs.HostLayout
	ParameterType    uint32
	_                uint32
	Data             [2]uint64 // union: DescriptorTable1(16B) / Constants(12B) / Descriptor1(12B)
	ShaderVisibility uint32
	_                uint32
}

type d3d12StaticSamplerDesc struct {
	_                structs.HostLayout
	Filter           uint32
	AddrU            uint32
	AddrV            uint32
	AddrW            uint32
	MipLODBias       float32
	MaxAnisotropy    uint32
	ComparisonFunc   uint32
	BorderColor      uint32
	MinLOD           float32
	MaxLOD           float32
	ShaderRegister   uint32
	RegisterSpace    uint32
	ShaderVisibility uint32
}

type d3d12RootSigDesc1 struct {
	_                 structs.HostLayout
	NumParameters     uint32
	_                 uint32
	PParameters       unsafe.Pointer
	NumStaticSamplers uint32
	_                 uint32
	PStaticSamplers   unsafe.Pointer
	Flags             uint32
	_                 uint32
}

type d3d12VersionedRootSigDesc struct {
	_       structs.HostLayout
	Version uint32
	_       uint32
	Desc1_1 d3d12RootSigDesc1
}

type d3d12IndirectArgDesc struct {
	_    structs.HostLayout
	Type uint32
	Data [3]uint32 // Constant: RootParameterIndex, DestOffsetIn32BitValues, Num32BitValuesToSet
}

type d3d12CommandSignatureDesc struct {
	_          structs.HostLayout
	ByteStride uint32
	NumArgs    uint32
	PArgDescs  unsafe.Pointer
	NodeMask   uint32
	_          uint32
}

type dxcBuffer struct {
	_        structs.HostLayout
	Ptr      uintptr
	Size     uintptr
	Encoding uint32
	_        uint32
}
