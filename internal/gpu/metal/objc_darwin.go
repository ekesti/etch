//go:build darwin

package metal

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	c0rt "ekesti.dev/c0/rt"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type (
	id  = objc.ID
	sel = objc.SEL
)

var (
	libSystem, libObjc, libMetal, libQuartz, libFound, libCF, libIOSurface, libCG                                                                uintptr
	msgSendAddr, poolPushAddr, poolPopAddr, symMTLCreateSystemDefaultDev, symDispatchDataCreate, symDispatchRelease, symPthreadSetQoS            uintptr
	symCFRetain, symCFRelease, symCFNumberCreate, symCFDictionaryCreate, symCFStringCreateWithCString, symCFTypeDictKeyCB, symCFTypeDictValCB    uintptr
	symCGColorSpaceCreateWithName, symCGColorSpaceRelease, symKCGColorSpaceSRGB                                                                  uintptr
	cgSRGBOnce                                                                                                                                   sync.Once
	cachedCGSRGB                                                                                                                                 uintptr
	symIOSurfaceCreate, symIOSurfaceGetID, symIOSurfaceGetWidth, symIOSurfaceGetHeight, symIOSurfaceGetPixelFormat, symIOSurfaceGetPlaneCount                                      uintptr
	symIOSurfaceIncrementUseCount, symIOSurfaceDecrementUseCount, symIOSurfaceIsInUse, symIOSurfaceGetWidthOfPlane, symIOSurfaceGetHeightOfPlane                                   uintptr
	symIOSurfaceGetBytesPerRow, symIOSurfaceGetBytesPerRowOfPlane                                                                                                                  uintptr
	cachedLinearAlignBGRA, cachedLinearAlignRGBA                                                                                                                                   atomic.Int64
	objcSetDrawableSize, objcSetClearColor                                                                                                       = func(id, cgSize) {}, func(id, mtlClearColor) {}
	setClearDepth                                                                                                                                func(id, float64)
	setViewport                                                                                                                                  func(id, mtlViewport)
	setScissor                                                                                                                                   func(id, mtlScissorRect)
	dispatchThreadgroups                                                                                                                         func(id, mtlSize, mtlSize)
	texReplaceRegion                                                                                                                             func(id, mtlRegion, uint64, unsafe.Pointer, uint64)
	texGetBytes                                                                                                                                  func(id, unsafe.Pointer, uint64, mtlRegion, uint64)
	blitCopyBufferToTexture                                                                                                                      func(id, id, uint64, uint64, uint64, mtlSize, id, uint64, uint64, mtlOrigin)
	blitCopyTextureToBuffer                                                                                                                      func(id, id, uint64, uint64, mtlOrigin, mtlSize, id, uint64, uint64, uint64)
	objcSetVertexBuffers, objcSetFragmentBuffers                                                                                                 func(id, *uintptr, *uintptr, uint64, uint64)
)
var (
	clsNSString, clsMTLTextureDescriptor, clsMTLRenderPipelineDescriptor, clsMTLRenderPassDescriptor, clsMTLDepthStencilDescriptor, clsMTLSamplerDescriptor, clsMTLResidencySetDescriptor, clsCATransaction                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   objc.Class
	selAlloc, selInit, selRelease, selRetain, selRespondsToSelector, selLocalizedDescription, selUTF8String, selStringWithUTF8String, selNewCommandQueue, selHasUnifiedMemory, selSupportsFamily, selMinimumLinearTextureAlignmentForPixelFormat, selNewLibraryWithDataError, selNewLibraryWithSourceOptionsError, selNewFunctionWithName, selNewRenderPipelineStateWithDescError, selNewComputePipelineStateWithFunctionErr, selNewDepthStencilStateWithDesc, selNewSamplerStateWithDesc, selNewBufferWithLengthOptions, selNewTextureWithDescriptor, selNewTextureWithDescIOSurfacePlane, selNewFence, selNewSharedEvent, selIOSurface, selContents, selSetPurgeableState, selSetInitialCapacity, selNewResidencySetWithDescError, selAddAllocation, selRemoveAllocation, selRemoveAllAllocations, selRequestResidency, selEndResidency, selAddResidencySet, selRemoveResidencySet, selTexture2DDescriptorWithPixelFormat, selSetUsage, selSetStorageMode, selSetSwizzle, selSetVertexFunction, selSetFragmentFunction, selSetDepthAttachmentPixelFormat, selColorAttachments, selObjectAtIndexedSubscript, selSetPixelFormat, selSetBlendingEnabled, selSetRgbBlendOperation, selSetAlphaBlendOperation, selSetSourceRGBBlendFactor, selSetDestinationRGBBlendFactor, selSetSourceAlphaBlendFactor, selSetDestinationAlphaBlendFactor, selSetWriteMask, selSetDepthCompareFunction, selSetDepthWriteEnabled, selSetMinFilter, selSetMagFilter, selSetSAddressMode, selSetTAddressMode, selSetTexture, selSetLoadAction, selSetStoreAction, selDepthAttachment, selCommandBuffer, selCommandBufferWithUnretainedRefs, selBlitCommandEncoder, selComputeCommandEncoder, selRenderCommandEncoderWithDesc, selEndEncoding, selPresentDrawable, selWaitUntilScheduled, selPresent, selCommit, selWaitUntilCompleted, selGPUStartTime, selGPUEndTime, selEncodeSignalEventValue, selEncodeWaitForEventValue, selSetRenderPipelineState, selSetDepthStencilState, selSetVertexBufferOffsetAtIndex, selSetVertexBytesLengthAtIndex, selSetFragmentBufferOffsetAtIndex, selSetFragmentBytesLengthAtIndex, selSetFragmentTextureAtIndex, selSetFragmentSamplerStateAtIndex, selDrawPrimitivesInstanced, selDrawPrimitivesIndirect, selUseResourceUsage, selUseResourceUsageStages, selUpdateFence, selWaitForFence, selUpdateFenceAfterStages, selWaitForFenceBeforeStages, selSetComputePipelineState, selSetComputeBufferOffsetAtIndex, selSetComputeBytesLengthAtIndex, selSetComputeTextureAtIndex, selSetDevice, selSetMaximumDrawableCount, selSetDisplaySyncEnabled, selSetFramebufferOnly, selSetAllowsNextDrawableTimeout, selSetPresentsWithTransaction, selSetColorspace, selNextDrawable, selTexture, selBegin, selSetDisableActions, selGpuResourceID, selStatus, selError sel
)

const (
	mtlPixelFormatR8Unorm, mtlPixelFormatRG8Unorm, mtlPixelFormatRGBA8Unorm, mtlPixelFormatBGRA8Unorm uint64 = 10, 30, 70, 80
	mtlPixelFormatDepth32Float, mtlGPUFamilyApple1                                                    uint64 = 252, 1001
	mtlStorageModeShared, mtlStorageModePrivate, mtlStorageModeMemoryless                             uint64 = 0, 2, 3
	mtlResourceStorageModeShared, mtlResourceSharedWriteCombined                                      uint64 = 0, 1
	mtlResourceUsageRead, mtlResourceUsageReadWrite                                                   uint64 = 1, 3
	mtlRenderStageVertex, mtlRenderStageFragment                                                      uint64 = 1, 2
	mtlPurgeableStateNonVolatile, mtlPurgeableStateVolatile, mtlPurgeableStateEmpty                   uint64 = 2, 3, 4
	mtlTextureUsageShaderRead, mtlTextureUsageShaderWrite, mtlTextureUsageRenderTarget                uint64 = 1, 2, 4
	mtlLoadActionDontCare, mtlLoadActionLoad, mtlLoadActionClear                                      uint64 = 0, 1, 2
	mtlStoreActionDontCare, mtlStoreActionStore                                                       uint64 = 0, 1
	mtlPrimitiveTypeTriangleStrip                                                                     uint64 = 4
	mtlCompareFunctionLess, mtlCompareFunctionAlways                                                  uint64 = 1, 7
	mtlColorWriteMaskNone, mtlColorWriteMaskAll                                                       uint64 = 0, 0xf
	mtlBlendFactorOne, mtlBlendFactorOneMinusSourceAlpha, mtlBlendFactorOneMinusSource1Alpha, mtlBlendOperationAdd uint64 = 1, 5, 18, 0
	mtlSamplerMinMagFilterNearest, mtlSamplerMinMagFilterLinear, mtlSamplerAddressModeClampToEdge     uint64 = 0, 1, 0
	mtlTextureSwizzleRRRR                                                                             uint32 = 2 | 2<<8 | 2<<16 | 2<<24
	mtlCommandBufferStatusError                                                                       uint64 = 5
)

type (
	mtlOrigin struct{ X, Y, Z uint64 }
	mtlSize   struct{ W, H, D uint64 }
	mtlRegion struct {
		Origin mtlOrigin
		Size   mtlSize
	}
	mtlViewport    struct{ OriginX, OriginY, Width, Height, ZNear, ZFar float64 }
	mtlScissorRect struct{ X, Y, Width, Height uint64 }
	cgSize         struct{ Width, Height float64 }
	mtlClearColor  struct{ R, G, B, A float64 }
	bindScratch    struct {
		vbufs, voffs, fbufs, foffs [8]uintptr
		ftexs                      [texTableTotalSlots]uintptr
		texTable                   [texTableTotalSlots]uint64
		uni                        frameUniformsGPU
		gop                        groupOpUniformsGPU
		cu                         clearUniformsGPU
		bp                         blurParamsGPU
	}
)

func cfRelease(ref uintptr) {
	if ref != 0 && symCFRelease != 0 {
		c0rt.GP1(symCFRelease, ref)
	}
}
func ioSurfaceRetainUse(surf uintptr) {
	if surf != 0 {
		c0rt.GP1(symCFRetain, surf)
		c0rt.GP1(symIOSurfaceIncrementUseCount, surf)
	}
}
func ioSurfaceReleaseUse(surf uintptr) {
	if surf != 0 {
		c0rt.GP1(symIOSurfaceDecrementUseCount, surf)
		cfRelease(surf)
	}
}
func textureIOSurfaceID(tex id) uint32 {
	if tex != 0 {
		if surf := msg0(tex, selIOSurface); surf != 0 {
			return uint32(c0rt.GP1(symIOSurfaceGetID, uintptr(surf)))
		}
	}
	return 0
}
func ioSurfaceDims(surf uintptr) (int, int, uint32, int) {
	if surf == 0 {
		return 0, 0, 0, 0
	}
	return int(c0rt.GP1(symIOSurfaceGetWidth, surf)), int(c0rt.GP1(symIOSurfaceGetHeight, surf)), uint32(c0rt.GP1(symIOSurfaceGetPixelFormat, surf)), int(c0rt.GP1(symIOSurfaceGetPlaneCount, surf))
}
func ioSurfacePlaneDims(surf uintptr, plane int) (int, int) {
	if surf == 0 {
		return 0, 0
	}
	return int(c0rt.GP2(symIOSurfaceGetWidthOfPlane, surf, uintptr(plane))), int(c0rt.GP2(symIOSurfaceGetHeightOfPlane, surf, uintptr(plane)))
}
func ioSurfaceBytesPerRowOfPlane(surf uintptr, plane uint64) int {
	if surf == 0 {
		return 0
	}
	if symIOSurfaceGetBytesPerRowOfPlane != 0 {
		if bpr := int(c0rt.GP2(symIOSurfaceGetBytesPerRowOfPlane, surf, uintptr(plane))); bpr > 0 {
			return bpr
		}
	}
	if plane == 0 && symIOSurfaceGetBytesPerRow != 0 {
		return int(c0rt.GP1(symIOSurfaceGetBytesPerRow, surf))
	}
	return 0
}
func rawLinearTextureAlignment(mtlDev id, pf uint64) int {
	if mtlDev != 0 && selMinimumLinearTextureAlignmentForPixelFormat != 0 &&
		msg1(mtlDev, selRespondsToSelector, uintptr(selMinimumLinearTextureAlignmentForPixelFormat))&0xFF != 0 {
		if a := int(msg1(mtlDev, selMinimumLinearTextureAlignmentForPixelFormat, uintptr(pf))); a > 0 {
			return a
		}
	}
	return 16
}
func updateCachedLinearAlign(mtlDev id) {
	if mtlDev == 0 {
		return
	}
	if a := rawLinearTextureAlignment(mtlDev, mtlPixelFormatBGRA8Unorm); a > 0 {
		cachedLinearAlignBGRA.Store(int64(max(64, a)))
	}
	if a := rawLinearTextureAlignment(mtlDev, mtlPixelFormatRGBA8Unorm); a > 0 {
		cachedLinearAlignRGBA.Store(int64(max(64, a)))
	}
}
func ioSurfaceRowAlignment(pf uint32) int {
	slot := &cachedLinearAlignBGRA
	if pf == 0x52474241 {
		slot = &cachedLinearAlignRGBA
	}
	if v := slot.Load(); v > 0 {
		return int(v)
	}
	if dev, err := SharedDevice(); err == nil && dev != nil {
		if v := slot.Load(); v > 0 {
			return int(v)
		}
	}
	return 64
}
func CreateBGRAIOSurface(w, h int) uintptr { return createIOSurface(w, h, 0x42475241) }
func CreateRGBAIOSurface(w, h int) uintptr { return createIOSurface(w, h, 0x52474241) }
func ReleaseIOSurface(surf uintptr)        { cfRelease(surf) }
func IOSurfaceInUse(surf uintptr) bool {
	return surf != 0 && symIOSurfaceIsInUse != 0 && c0rt.GP1(symIOSurfaceIsInUse, surf)&0xFF != 0
}

const maxIOSurfaceDim = 16384

func createIOSurface(w, h int, pf uint32) uintptr {
	if w <= 0 || h <= 0 || w > maxIOSurfaceDim || h > maxIOSurfaceDim || symIOSurfaceCreate == 0 {
		return 0
	}
	align := int64(ioSurfaceRowAlignment(pf))
	bpr := ((int64(w)*4 + align - 1) / align) * align
	if bpr <= 0 || bpr > math.MaxInt32 || bpr*int64(h) > math.MaxInt32 {
		return 0
	}
	var keys, vals [5]uintptr
	for i, kv := range [5]struct {
		k string
		v int32
	}{{"IOSurfaceWidth", int32(w)}, {"IOSurfaceHeight", int32(h)}, {"IOSurfaceBytesPerElement", 4}, {"IOSurfaceBytesPerRow", int32(bpr)}, {"IOSurfacePixelFormat", int32(pf)}} {
		b := append([]byte(kv.k), 0)
		x := kv.v
		keys[i] = c0rt.GP3(symCFStringCreateWithCString, 0, uintptr(unsafe.Pointer(&b[0])), 0x0600)
		vals[i] = c0rt.GP3(symCFNumberCreate, 0, 3, uintptr(unsafe.Pointer(&x)))
		runtime.KeepAlive(b)
		runtime.KeepAlive(&x)
	}
	dict := c0rt.GP6(symCFDictionaryCreate, 0, uintptr(unsafe.Pointer(&keys[0])), uintptr(unsafe.Pointer(&vals[0])), 5, symCFTypeDictKeyCB, symCFTypeDictValCB)
	runtime.KeepAlive(&keys)
	runtime.KeepAlive(&vals)
	for i := range keys {
		cfRelease(keys[i])
		cfRelease(vals[i])
	}
	if dict == 0 {
		return 0
	}
	defer cfRelease(dict)
	return c0rt.GP1(symIOSurfaceCreate, dict)
}
func fnMTLCreateSystemDefaultDevice() uintptr { return c0rt.GP0(symMTLCreateSystemDefaultDev) }
func fnDispatchDataCreate(buf unsafe.Pointer, size, q, d uintptr) uintptr {
	r := c0rt.GP4(symDispatchDataCreate, uintptr(buf), size, q, d)
	runtime.KeepAlive(buf)
	return r
}
func fnDispatchRelease(obj uintptr) { c0rt.GP1(symDispatchRelease, obj) }
func pthreadSetQoS(class uint32, relPrio int32) {
	if symPthreadSetQoS != 0 {
		c0rt.GP2(symPthreadSetQoS, uintptr(class), uintptr(relPrio))
	}
}
func poolPush() uintptr    { return c0rt.GP0(poolPushAddr) }
func poolPop(pool uintptr) { c0rt.GP1(poolPopAddr, pool) }
func msg0(o id, s sel) id  { return id(c0rt.GP2(msgSendAddr, uintptr(o), uintptr(s))) }

//go:uintptrescapes
func msg1(o id, s sel, a1 uintptr) id { return id(c0rt.GP3(msgSendAddr, uintptr(o), uintptr(s), a1)) }

//go:uintptrescapes
func msg2(o id, s sel, a1, a2 uintptr) id {
	return id(c0rt.GP4(msgSendAddr, uintptr(o), uintptr(s), a1, a2))
}

//go:uintptrescapes
func msg3(o id, s sel, a1, a2, a3 uintptr) id {
	return id(c0rt.GP5(msgSendAddr, uintptr(o), uintptr(s), a1, a2, a3))
}

//go:uintptrescapes
func msg4(o id, s sel, a1, a2, a3, a4 uintptr) id {
	return id(c0rt.GP6(msgSendAddr, uintptr(o), uintptr(s), a1, a2, a3, a4))
}

//go:uintptrescapes
func msg5(o id, s sel, a1, a2, a3, a4, a5 uintptr) id {
	return id(c0rt.GP7(msgSendAddr, uintptr(o), uintptr(s), a1, a2, a3, a4, a5))
}
func msgPtr0(o id, s sel) unsafe.Pointer {
	r := c0rt.GP2(msgSendAddr, uintptr(o), uintptr(s))
	return *(*unsafe.Pointer)(unsafe.Pointer(&r))
}
func msgF64(o id, s sel) float64 {
	f := c0rt.Frame{Fn: msgSendAddr, GP: [8]uintptr{uintptr(o), uintptr(s)}}
	f.Exec()
	return math.Float64frombits(f.FR[0])
}
func mustSym(lib uintptr, sym string) uintptr {
	addr, err := purego.Dlsym(lib, sym)
	if err != nil || addr == 0 {
		panic(fmt.Sprintf("metal: dlsym %q failed: %v", sym, err))
	}
	return addr
}
func init() {
	dl := func(p string) uintptr {
		h, err := purego.Dlopen(p, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil || h == 0 {
			panic(fmt.Sprintf("metal: dlopen %q failed: %v", p, err))
		}
		return h
	}
	libSystem, libObjc = dl("/usr/lib/libSystem.B.dylib"), dl("/usr/lib/libobjc.A.dylib")
	libFound, libCF = dl("/System/Library/Frameworks/Foundation.framework/Foundation"), dl("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	libIOSurface, libQuartz, libMetal, libCG = dl("/System/Library/Frameworks/IOSurface.framework/IOSurface"), dl("/System/Library/Frameworks/QuartzCore.framework/QuartzCore"), dl("/System/Library/Frameworks/Metal.framework/Metal"), dl("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
	symCGColorSpaceCreateWithName, symCGColorSpaceRelease, symKCGColorSpaceSRGB = mustSym(libCG, "CGColorSpaceCreateWithName"), mustSym(libCG, "CGColorSpaceRelease"), mustSym(libCG, "kCGColorSpaceSRGB")
	symCFRetain, symCFRelease, symCFNumberCreate, symCFDictionaryCreate = mustSym(libCF, "CFRetain"), mustSym(libCF, "CFRelease"), mustSym(libCF, "CFNumberCreate"), mustSym(libCF, "CFDictionaryCreate")
	symCFStringCreateWithCString, symCFTypeDictKeyCB, symCFTypeDictValCB = mustSym(libCF, "CFStringCreateWithCString"), mustSym(libCF, "kCFTypeDictionaryKeyCallBacks"), mustSym(libCF, "kCFTypeDictionaryValueCallBacks")
	ioPtrs := [...]*uintptr{&symIOSurfaceCreate, &symIOSurfaceGetID, &symIOSurfaceGetWidth, &symIOSurfaceGetHeight, &symIOSurfaceGetPixelFormat, &symIOSurfaceGetPlaneCount, &symIOSurfaceIncrementUseCount, &symIOSurfaceDecrementUseCount, &symIOSurfaceIsInUse, &symIOSurfaceGetWidthOfPlane, &symIOSurfaceGetHeightOfPlane, &symIOSurfaceGetBytesPerRow, &symIOSurfaceGetBytesPerRowOfPlane}
	for i, n := range strings.Fields("IOSurfaceCreate IOSurfaceGetID IOSurfaceGetWidth IOSurfaceGetHeight IOSurfaceGetPixelFormat IOSurfaceGetPlaneCount IOSurfaceIncrementUseCount IOSurfaceDecrementUseCount IOSurfaceIsInUse IOSurfaceGetWidthOfPlane IOSurfaceGetHeightOfPlane IOSurfaceGetBytesPerRow IOSurfaceGetBytesPerRowOfPlane") {
		*ioPtrs[i] = mustSym(libIOSurface, n)
	}
	msgSendAddr, poolPushAddr, poolPopAddr = mustSym(libObjc, "objc_msgSend"), mustSym(libObjc, "objc_autoreleasePoolPush"), mustSym(libObjc, "objc_autoreleasePoolPop")
	symMTLCreateSystemDefaultDev, symDispatchDataCreate, symDispatchRelease = mustSym(libMetal, "MTLCreateSystemDefaultDevice"), mustSym(libSystem, "dispatch_data_create"), mustSym(libSystem, "dispatch_release")
	if q, e := purego.Dlsym(libSystem, "pthread_set_qos_class_self_np"); e == nil {
		symPthreadSetQoS = q
	}
	clsNSString, clsMTLTextureDescriptor, clsMTLRenderPipelineDescriptor, clsMTLRenderPassDescriptor = objc.GetClass("NSString"), objc.GetClass("MTLTextureDescriptor"), objc.GetClass("MTLRenderPipelineDescriptor"), objc.GetClass("MTLRenderPassDescriptor")
	clsMTLDepthStencilDescriptor, clsMTLSamplerDescriptor, clsMTLResidencySetDescriptor, clsCATransaction = objc.GetClass("MTLDepthStencilDescriptor"), objc.GetClass("MTLSamplerDescriptor"), objc.GetClass("MTLResidencySetDescriptor"), objc.GetClass("CATransaction")
	selPtrs := [...]*sel{&selAlloc, &selInit, &selRelease, &selRetain, &selRespondsToSelector, &selLocalizedDescription, &selUTF8String, &selStringWithUTF8String, &selNewCommandQueue, &selHasUnifiedMemory, &selSupportsFamily, &selMinimumLinearTextureAlignmentForPixelFormat, &selNewLibraryWithDataError, &selNewLibraryWithSourceOptionsError, &selNewFunctionWithName, &selNewRenderPipelineStateWithDescError, &selNewComputePipelineStateWithFunctionErr, &selNewDepthStencilStateWithDesc, &selNewSamplerStateWithDesc, &selNewBufferWithLengthOptions, &selNewTextureWithDescriptor, &selNewTextureWithDescIOSurfacePlane, &selNewFence, &selNewSharedEvent, &selIOSurface, &selContents, &selSetPurgeableState, &selSetInitialCapacity, &selNewResidencySetWithDescError, &selAddAllocation, &selRemoveAllocation, &selRemoveAllAllocations, &selRequestResidency, &selEndResidency, &selAddResidencySet, &selRemoveResidencySet, &selTexture2DDescriptorWithPixelFormat, &selSetUsage, &selSetStorageMode, &selSetSwizzle, &selSetVertexFunction, &selSetFragmentFunction, &selSetDepthAttachmentPixelFormat, &selColorAttachments, &selObjectAtIndexedSubscript, &selSetPixelFormat, &selSetBlendingEnabled, &selSetRgbBlendOperation, &selSetAlphaBlendOperation, &selSetSourceRGBBlendFactor, &selSetDestinationRGBBlendFactor, &selSetSourceAlphaBlendFactor, &selSetDestinationAlphaBlendFactor, &selSetWriteMask, &selSetDepthCompareFunction, &selSetDepthWriteEnabled, &selSetMinFilter, &selSetMagFilter, &selSetSAddressMode, &selSetTAddressMode, &selSetTexture, &selSetLoadAction, &selSetStoreAction, &selDepthAttachment, &selCommandBuffer, &selCommandBufferWithUnretainedRefs, &selBlitCommandEncoder, &selComputeCommandEncoder, &selRenderCommandEncoderWithDesc, &selEndEncoding, &selPresentDrawable, &selWaitUntilScheduled, &selPresent, &selCommit, &selWaitUntilCompleted, &selGPUStartTime, &selGPUEndTime, &selEncodeSignalEventValue, &selEncodeWaitForEventValue, &selSetRenderPipelineState, &selSetDepthStencilState, &selSetVertexBufferOffsetAtIndex, &selSetVertexBytesLengthAtIndex, &selSetFragmentBufferOffsetAtIndex, &selSetFragmentBytesLengthAtIndex, &selSetFragmentTextureAtIndex, &selSetFragmentSamplerStateAtIndex, &selDrawPrimitivesInstanced, &selDrawPrimitivesIndirect, &selUseResourceUsage, &selUseResourceUsageStages, &selUpdateFence, &selWaitForFence, &selUpdateFenceAfterStages, &selWaitForFenceBeforeStages, &selSetComputePipelineState, &selSetComputeBufferOffsetAtIndex, &selSetComputeBytesLengthAtIndex, &selSetComputeTextureAtIndex, &selSetDevice, &selSetMaximumDrawableCount, &selSetDisplaySyncEnabled, &selSetFramebufferOnly, &selSetAllowsNextDrawableTimeout, &selSetPresentsWithTransaction, &selSetColorspace, &selNextDrawable, &selTexture, &selBegin, &selSetDisableActions, &selGpuResourceID, &selStatus, &selError}
	for i, n := range strings.Fields("alloc init release retain respondsToSelector: localizedDescription UTF8String stringWithUTF8String: newCommandQueue hasUnifiedMemory supportsFamily: minimumLinearTextureAlignmentForPixelFormat: newLibraryWithData:error: newLibraryWithSource:options:error: newFunctionWithName: newRenderPipelineStateWithDescriptor:error: newComputePipelineStateWithFunction:error: newDepthStencilStateWithDescriptor: newSamplerStateWithDescriptor: newBufferWithLength:options: newTextureWithDescriptor: newTextureWithDescriptor:iosurface:plane: newFence newSharedEvent iosurface contents setPurgeableState: setInitialCapacity: newResidencySetWithDescriptor:error: addAllocation: removeAllocation: removeAllAllocations requestResidency endResidency addResidencySet: removeResidencySet: texture2DDescriptorWithPixelFormat:width:height:mipmapped: setUsage: setStorageMode: setSwizzle: setVertexFunction: setFragmentFunction: setDepthAttachmentPixelFormat: colorAttachments objectAtIndexedSubscript: setPixelFormat: setBlendingEnabled: setRgbBlendOperation: setAlphaBlendOperation: setSourceRGBBlendFactor: setDestinationRGBBlendFactor: setSourceAlphaBlendFactor: setDestinationAlphaBlendFactor: setWriteMask: setDepthCompareFunction: setDepthWriteEnabled: setMinFilter: setMagFilter: setSAddressMode: setTAddressMode: setTexture: setLoadAction: setStoreAction: depthAttachment commandBuffer commandBufferWithUnretainedReferences blitCommandEncoder computeCommandEncoder renderCommandEncoderWithDescriptor: endEncoding presentDrawable: waitUntilScheduled present commit waitUntilCompleted GPUStartTime GPUEndTime encodeSignalEvent:value: encodeWaitForEvent:value: setRenderPipelineState: setDepthStencilState: setVertexBuffer:offset:atIndex: setVertexBytes:length:atIndex: setFragmentBuffer:offset:atIndex: setFragmentBytes:length:atIndex: setFragmentTexture:atIndex: setFragmentSamplerState:atIndex: drawPrimitives:vertexStart:vertexCount:instanceCount:baseInstance: drawPrimitives:indirectBuffer:indirectBufferOffset: useResource:usage: useResource:usage:stages: updateFence: waitForFence: updateFence:afterStages: waitForFence:beforeStages: setComputePipelineState: setBuffer:offset:atIndex: setBytes:length:atIndex: setTexture:atIndex: setDevice: setMaximumDrawableCount: setDisplaySyncEnabled: setFramebufferOnly: setAllowsNextDrawableTimeout: setPresentsWithTransaction: setColorspace: nextDrawable texture begin setDisableActions: gpuResourceID status error") {
		*selPtrs[i] = objc.RegisterName(n)
	}
}
func cgSRGBColorSpace() uintptr {
	cgSRGBOnce.Do(func() {
		if symCGColorSpaceCreateWithName == 0 || symKCGColorSpaceSRGB == 0 {
			return
		}
		if symPtr := *(*unsafe.Pointer)(unsafe.Pointer(&symKCGColorSpaceSRGB)); symPtr != nil {
			if nameRef := *(*uintptr)(symPtr); nameRef != 0 {
				cachedCGSRGB = c0rt.GP1(symCGColorSpaceCreateWithName, nameRef)
			}
		}
	})
	return cachedCGSRGB
}
func setLayerColorSpaceSRGB(layer id) {
	if layer == 0 || selSetColorspace == 0 {
		return
	}
	cs := cgSRGBColorSpace()
	if cs == 0 {
		return
	}
	if clsCATransaction != 0 {
		msg0(id(clsCATransaction), selBegin)
		msg1(id(clsCATransaction), selSetDisableActions, 1)
		msg1(layer, selSetColorspace, cs)
		msg0(id(clsCATransaction), selCommit)
		return
	}
	msg1(layer, selSetColorspace, cs)
}
func setLayerDrawableSizeAtomic(layer id, w, h float64) {
	if clsCATransaction != 0 {
		msg0(id(clsCATransaction), selBegin)
		msg1(id(clsCATransaction), selSetDisableActions, 1)
		objcSetDrawableSize(layer, cgSize{w, h})
		msg0(id(clsCATransaction), selCommit)
		return
	}
	objcSetDrawableSize(layer, cgSize{w, h})
}
func releaseObj(obj id) {
	if obj != 0 {
		msg0(obj, selRelease)
	}
}
func nsString(s string) id {
	b := append([]byte(s), 0)
	r := msg1(id(clsNSString), selStringWithUTF8String, uintptr(unsafe.Pointer(&b[0])))
	runtime.KeepAlive(b)
	return r
}
func nsErrorMessage(errObj id) string {
	if desc := msg0(errObj, selLocalizedDescription); errObj != 0 && desc != 0 {
		if cstr := msgPtr0(desc, selUTF8String); cstr != nil {
			p, n := (*[1 << 20]byte)(cstr), 0
			for p[n] != 0 {
				n++
			}
			return string(p[:n])
		}
	}
	return "unknown Metal error"
}
func setClearColor(att id, r, g, b, a float64) { objcSetClearColor(att, mtlClearColor{r, g, b, a}) }
func (c *bindScratch) setVertexBuffers(enc id, start, count uint64) {
	objcSetVertexBuffers(enc, &c.vbufs[0], &c.voffs[0], start, count)
}
func (c *bindScratch) setFragmentBuffers(enc id, start, count uint64) {
	objcSetFragmentBuffers(enc, &c.fbufs[0], &c.foffs[0], start, count)
}
