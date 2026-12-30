//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/logging"
)

var log = logging.New("GPU").With("backend", "Vulkan")

type (
	DeviceOptions struct{ Validation bool }
	tbdrTierPSOs  struct {
		ready                                bool
		earlyZ, unified, backdrop, push, pop [5]vkPipeline
	}
	corePSOs struct {
		earlyZ, unified, unifiedNoDepth, backdrop, backdropNoDepth, layerNormal, layerNormalDepth, layerBlend vkPipeline
		tbdr                                                                                                  [3]tbdrTierPSOs
	}
	//c0:callback target=vkDebugMessengerCallback
	vkDebugMessengerCB func(severity, msgType vkFlags, cbData *vkDebugUtilsMessengerCallbackDataEXT, userData uintptr) uint32

	Device struct {
		inst                                                                 vkInstance
		ip                                                                   instanceProcs
		pd                                                                   vkPhysicalDevice
		pdProps                                                              vkPhysicalDeviceProperties
		memProps                                                             vkPhysicalDeviceMemoryProperties
		qFamily                                                              uint32
		queueFamilies                                                        []vkQueueFamilyProperties
		dev                                                                  vkDevice
		dp                                                                   deviceProcs
		queue                                                                vkQueue
		createdQueues                                                        map[uint32]vkQueue
		queueMu, psoMu, customPSOMu, shaderMu                                sync.Mutex
		hasWaylandWSI, hasXlibWSI, hasMetalWSI, hasSwapchain                 bool
		hasIncrementalPresent, hasSurfaceMaint1, hasSwapchainMaint1          bool
		cacheLoaded                                                          bool
		hasBindless, hasDescriptorIndexing, hasDynSampledIdx, hasStorageExtFmts          bool
		hasDrawIndirectFirstInstance, hasSubgroupComputeArith, hasDualSrcBlend           bool
		hasExtMemoryFD, hasDMABuf, hasDRMModifiers, hasExtSemFD, hasQueueFamilyForeign   bool
		hasSync2, hasTimeline, hasDemote, hasMaint4, hasReBAR, unifiedMemory bool
		hasLazilyAllocated, hasLocalRead                                     bool
		debugMessenger                                                       vkDebugUtilsMessengerEXT
		validationOn                                                         bool
		validationErrs                                                       atomic.Uint64
		samplerLinear, samplerNearest                                        vkSampler
		dslScene, dslSceneTex, dslCustomTex, dslLayer, dslLayerTBDR, dslTBDRInputs, dslBlur vkDescriptorSetLayout
		plScene, plSceneTBDR, plCustom, plLayer, plLayerTBDR, plBlur                        vkPipelineLayout
		pipelineCache                                                        vkPipelineCache
		psoCull, psoCullSpans, psoCullScatter, psoROIBlur                    vkPipeline
		psoSets                                                              map[uint32]*corePSOs
		shaders                                                              map[string]vkShaderModule
		imgPool                                                              vkImageMemPool
		customPSOs                                                           map[customPSOKey]vkPipeline
		matRegs                                                              map[uint64]weak.Pointer[gpu.MaterialRegistry]
		psoRetirer                                                           gpu.PSORetirer[vkPipeline]
		vsCustomMod                                                          vkShaderModule
		closed, lost                                                         atomic.Bool
	}
)

var (
	sharedMu            sync.Mutex
	sharedDevice        *Device
	prewarmOnce         sync.Once
	debugDeviceRegistry sync.Map
	_                   vkDebugMessengerCB = vkDebugMessengerCallback
)

// PrewarmSharedDevice starts initializing the process-wide Vulkan device in a
// background goroutine so Vulkan driver/device creation overlaps with Wayland
// window setup and initial UI layout/text shaping.
func PrewarmSharedDevice() {
	prewarmOnce.Do(func() {
		go func() {
			_, _ = SharedDevice()
		}()
	})
}

func defaultValidation() bool {
	return os.Getenv("ETCH_VK_VALIDATION") == "1" || strings.Contains(os.Getenv("VK_INSTANCE_LAYERS"), "VK_LAYER_KHRONOS_validation")
}

func SharedDevice() (*Device, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedDevice != nil && !sharedDevice.closed.Load() && !sharedDevice.lost.Load() {
		return sharedDevice, nil
	}
	dev, err := NewDevice()
	if err == nil {
		sharedDevice = dev
	}
	return dev, err
}

func NewDevice() (*Device, error) {
	return NewDeviceWithOptions(DeviceOptions{Validation: defaultValidation()})
}

func NewDeviceWithOptions(opts DeviceOptions) (*Device, error) {
	if err := loadVulkanLoader(); err != nil {
		return nil, err
	}
	d := &Device{validationOn: opts.Validation, shaders: make(map[string]vkShaderModule, 16), psoSets: make(map[uint32]*corePSOs, 2), customPSOs: make(map[customPSOKey]vkPipeline, 8), matRegs: make(map[uint64]weak.Pointer[gpu.MaterialRegistry], 4)}
	for _, fn := range []func() error{func() error { return d.initInstance(opts) }, d.pickPhysicalDevice, d.createLogicalDevice, d.initPipelineResources} {
		if err := fn(); err != nil {
			d.closeInternal(false)
			return nil, err
		}
	}
	return d, nil
}

func (d *Device) vkErr(op string, res vkResult) error {
	if res == vkErrorDeviceLost && d != nil {
		d.lost.Store(true)
		sharedMu.Lock()
		if sharedDevice == d {
			sharedDevice = nil
		}
		sharedMu.Unlock()
	}
	return vkErr(op, res)
}

func (d *Device) ValidationErrors() uint64 {
	if d == nil {
		return 0
	}
	return d.validationErrs.Load()
}

func vkEnum[T any](fn uintptr, nargs int, a0, a1 uintptr) ([]T, vkResult) {
	var n uint32
	call := func(p uintptr) vkResult {
		if nargs == 2 {
			return vkCall2(fn, uintptr(unsafe.Pointer(&n)), p)
		}
		if nargs == 3 {
			return vkCall3(fn, a0, uintptr(unsafe.Pointer(&n)), p)
		}
		return vkCall4(fn, a0, a1, uintptr(unsafe.Pointer(&n)), p)
	}
	if r := call(0); r < 0 || n == 0 {
		return nil, r
	}
	out := make([]T, n)
	return out, call(uintptr(unsafe.Pointer(&out[0])))
}

func addAvailCStr(avail map[string]bool, keep *[][]byte, ptrs *[]*byte, name string) bool {
	if !avail[strings.TrimSuffix(name, "\x00")] {
		return false
	}
	b := cstr(name)
	*keep, *ptrs = append(*keep, b), append(*ptrs, &b[0])
	return true
}

func enumExtSet(fn uintptr, nargs int, a0, a1 uintptr, op string) (map[string]bool, error) {
	exts, res := vkEnum[vkExtensionProperties](fn, nargs, a0, a1)
	if res < 0 {
		return nil, vkErr(op, res)
	}
	avail := make(map[string]bool, len(exts))
	for i := range exts {
		avail[goString(exts[i].ExtensionName[:])] = true
	}
	return avail, nil
}

func (d *Device) initInstance(opts DeviceOptions) error {
	availExts, err := enumExtSet(fnEnumerateInstanceExtensionProps, 3, 0, 0, "vkEnumerateInstanceExtensionProperties")
	if err != nil {
		return err
	}
	availLayers := make(map[string]bool)
	if opts.Validation {
		ls, _ := vkEnum[vkLayerProperties](fnEnumerateInstanceLayerProps, 2, 0, 0)
		for i := range ls {
			availLayers[goString(ls[i].LayerName[:])] = true
		}
	}
	var keepC [][]byte
	var extPtrs, layPtrs []*byte
	addExt := func(n string) bool { return addAvailCStr(availExts, &keepC, &extPtrs, n) }
	hasPort := addExt(vkKHRPortabilityEnumerationExt)
	addExt("VK_KHR_get_physical_device_properties2\x00")
	if addExt("VK_KHR_surface\x00") {
		d.hasWaylandWSI, d.hasXlibWSI, d.hasMetalWSI = addExt("VK_KHR_wayland_surface\x00"), addExt("VK_KHR_xlib_surface\x00"), addExt("VK_EXT_metal_surface\x00")
		hasSurfCaps2 := addExt("VK_KHR_get_surface_capabilities2\x00")
		if hasSurfCaps2 {
			d.hasSurfaceMaint1 = addExt("VK_EXT_surface_maintenance1\x00")
		}
	}
	wantDebug := opts.Validation && addAvailCStr(availLayers, &keepC, &layPtrs, vkValidationLayerName) && addExt(vkEXTDebugUtilsExt)
	apiVer := vkAPIVersion1_3
	if fnEnumerateInstanceVersion != 0 {
		var iv uint32
		if vkCall1(fnEnumerateInstanceVersion, uintptr(unsafe.Pointer(&iv))) == vkSuccess && iv < vkAPIVersion1_3 {
			apiVer = iv
		}
	}
	app, eng := cstr("etch"), cstr("etch")
	appInfo := vkApplicationInfo{vkStructureTypeApplicationInfo, 0, uint64(uintptr(unsafe.Pointer(&app[0]))), 0, uint64(uintptr(unsafe.Pointer(&eng[0]))), u64(0, apiVer)}
	ci := vkInstanceCreateInfo{vkStructureTypeInstanceCreateInfo, 0, uint64(bool2Int(hasPort)) * vkInstanceCreateEnumeratePortabilityBitKHR, uint64(uintptr(unsafe.Pointer(&appInfo))), uint64(len(layPtrs)), 0, uint64(len(extPtrs))}
	if len(layPtrs) > 0 {
		ci[5] = uint64(uintptr(unsafe.Pointer(&layPtrs[0])))
	}
	if len(extPtrs) > 0 {
		ci[7] = uint64(uintptr(unsafe.Pointer(&extPtrs[0])))
	}
	var inst vkInstance
	res := vkCall3(fnCreateInstance, uintptr(unsafe.Pointer(&ci)), 0, uintptr(unsafe.Pointer(&inst)))
	runtime.KeepAlive(keepC)
	runtime.KeepAlive(extPtrs)
	runtime.KeepAlive(layPtrs)
	runtime.KeepAlive(app)
	runtime.KeepAlive(eng)
	runtime.KeepAlive(&appInfo)
	runtime.KeepAlive(&ci)
	if res != vkSuccess || inst == 0 {
		return vkErr("vkCreateInstance", res)
	}
	d.inst, d.ip = inst, resolveInstanceProcs(inst)
	if wantDebug && d.ip.createDebugUtilsMessengerEXT != 0 {
		debugDeviceRegistry.Store(uintptr(unsafe.Pointer(d)), d)
		dci := vkDebugUtilsMessengerCreateInfoEXT{vkStructureTypeDebugUtilsMessengerCreateInfoEXT, 0, u64(0, vkDebugUtilsMessageSeverityWarningBitEXT|vkDebugUtilsMessageSeverityErrorBitEXT), vkDebugUtilsMessageTypeGeneralBitEXT | vkDebugUtilsMessageTypeValidationBitEXT | vkDebugUtilsMessageTypePerformanceBitEXT, uint64(vkDebugMessengerCBAddr()), uint64(uintptr(unsafe.Pointer(d)))}
		_ = vkCall4(d.ip.createDebugUtilsMessengerEXT, inst, uintptr(unsafe.Pointer(&dci)), 0, uintptr(unsafe.Pointer(&d.debugMessenger)))
		runtime.KeepAlive(&dci)
	}
	return nil
}

func vkDebugMessengerCallback(sev, _ vkFlags, cbData *vkDebugUtilsMessengerCallbackDataEXT, userData uintptr) uint32 {
	if sev&(vkDebugUtilsMessageSeverityErrorBitEXT|vkDebugUtilsMessageSeverityWarningBitEXT) != 0 {
		if devAny, ok := debugDeviceRegistry.Load(userData); ok {
			devAny.(*Device).validationErrs.Add(1)
		}
		if cbData != nil {
			report := log.Warn
			if sev&vkDebugUtilsMessageSeverityErrorBitEXT != 0 {
				report = log.Error
			}
			report("validation", "error", goStringPtr(cbData.PMessage))
		}
	}
	return vkFalse
}

func selectQueueFamilies(qfs []vkQueueFamilyProperties, canPresent func(idx uint32) bool) (gfx, present uint32, found, hasPresent bool) {
	firstGfx, firstPresent := -1, -1
	for i, qf := range qfs {
		if qf.QueueCount == 0 {
			continue
		}
		isGfx := qf.QueueFlags&vkQueueGraphicsBit != 0
		if isGfx && firstGfx < 0 {
			firstGfx = i
		}
		if canPresent != nil && canPresent(uint32(i)) {
			if isGfx {
				return uint32(i), uint32(i), true, true
			}
			if firstPresent < 0 {
				firstPresent = i
			}
		}
	}
	if firstGfx < 0 {
		return 0, 0, false, false
	}
	if firstPresent >= 0 {
		return uint32(firstGfx), uint32(firstPresent), true, true
	}
	return uint32(firstGfx), uint32(firstGfx), true, canPresent == nil
}

func selectPresentQueueFamily(qfs []vkQueueFamilyProperties, gfxFamily uint32, canPresent, hasQueue func(idx uint32) bool) (uint32, bool) {
	if canPresent == nil {
		return gfxFamily, false
	}
	if canPresent(gfxFamily) && (hasQueue == nil || hasQueue(gfxFamily)) {
		return gfxFamily, true
	}
	if len(qfs) == 0 {
		return 0, false
	}
	fallback := -1
	for i, qf := range qfs {
		idx := uint32(i)
		if qf.QueueCount == 0 || idx == gfxFamily || (hasQueue != nil && !hasQueue(idx)) {
			continue
		}
		if !canPresent(idx) {
			continue
		}
		if qf.QueueFlags&vkQueueGraphicsBit != 0 {
			return idx, true
		}
		if fallback < 0 {
			fallback = i
		}
	}
	if fallback >= 0 {
		return uint32(fallback), true
	}
	return 0, false
}

func buildDeviceQueueCreateInfos(gfxFamily uint32, qfs []vkQueueFamilyProperties, prio *float32) ([]vkDeviceQueueCreateInfo, []uint32) {
	qcis := make([]vkDeviceQueueCreateInfo, 0, max(len(qfs), 1))
	indices := make([]uint32, 0, max(len(qfs), 1))
	seen := make(map[uint32]bool, len(qfs)+1)
	add := func(idx uint32) {
		if seen[idx] {
			return
		}
		seen[idx] = true
		indices = append(indices, idx)
		qcis = append(qcis, vkDeviceQueueCreateInfo{vkStructureTypeDeviceQueueCreateInfo, 0, u64(0, idx), 1, uint64(uintptr(unsafe.Pointer(prio)))})
	}
	add(gfxFamily)
	for i, qf := range qfs {
		if qf.QueueCount == 0 {
			continue
		}
		if qf.QueueFlags&(vkQueueGraphicsBit|vkQueueComputeBit|vkQueueTransferBit) != 0 || qf.QueueFlags == 0 {
			add(uint32(i))
		}
	}
	return qcis, indices
}

func (d *Device) hasCreatedQueue(idx uint32) bool {
	if d == nil {
		return false
	}
	if len(d.createdQueues) == 0 {
		return idx == d.qFamily && d.queue != 0
	}
	return d.createdQueues[idx] != 0
}

func (d *Device) pickPhysicalDevice() error {
	pds, res := vkEnum[vkPhysicalDevice](d.ip.enumeratePhysicalDevices, 3, d.inst, 0)
	if res < 0 || len(pds) == 0 {
		return fmt.Errorf("vulkan: no physical devices found (res=%d)", res)
	}
	if d.ip.getPhysicalDeviceFeatures2 == 0 {
		return fmt.Errorf("vulkan: vkGetPhysicalDeviceFeatures2 unavailable")
	}
	bestScore := -1
	for _, pd := range pds {
		var props vkPhysicalDeviceProperties
		vkCall2(d.ip.getPhysicalDeviceProperties, pd, uintptr(unsafe.Pointer(&props)))
		if props.APIVersion < vkAPIVersion1_3 {
			continue
		}
		if props.Limits.MaxPerStageDescriptorSampledImages > 0 && props.Limits.MaxPerStageDescriptorSampledImages < maxTexSlots {
			continue
		}
		qfs, _ := vkEnum[vkQueueFamilyProperties](d.ip.getPhysicalDeviceQueueFamilies, 3, pd, 0)
		gfxIdx, _, ok, _ := selectQueueFamilies(qfs, nil)
		if !ok {
			continue
		}
		sm1Feat := vkPhysicalDeviceSwapchainMaintenance1FeaturesEXT{SType: vkStructureTypePhysicalDeviceSwapchainMaintenance1FeaturesEXT}
		lrFeat := vkPhysicalDeviceDynamicRenderingLocalReadFeatures{SType: vkStructureTypePhysicalDeviceDynamicRenderingLocalReadFeatures}
		if d.hasSurfaceMaint1 {
			lrFeat.PNext = uintptr(unsafe.Pointer(&sm1Feat))
		}
		vk13 := vkPhysicalDeviceVulkan13Features{SType: vkStructureTypePhysicalDeviceVulkan13Features, PNext: uintptr(unsafe.Pointer(&lrFeat))}
		vk12 := vkPhysicalDeviceVulkan12Features{SType: vkStructureTypePhysicalDeviceVulkan12Features, PNext: uintptr(unsafe.Pointer(&vk13))}
		f2 := vkPhysicalDeviceFeatures2{SType: vkStructureTypePhysicalDeviceFeatures2, PNext: uintptr(unsafe.Pointer(&vk12))}
		vkCall2(d.ip.getPhysicalDeviceFeatures2, pd, uintptr(unsafe.Pointer(&f2)))
		runtime.KeepAlive(&sm1Feat)
		runtime.KeepAlive(&lrFeat)
		runtime.KeepAlive(&vk13)
		runtime.KeepAlive(&vk12)
		runtime.KeepAlive(&f2)
		// Require mandatory Vulkan 1.3 + SPIR-V shader capabilities before accepting this candidate.
		if vk12.B[14] == 0 || vk12.B[37] == 0 || vk13.B[5] == 0 || vk13.B[9] == 0 || vk13.B[12] == 0 {
			continue
		}
		if score := [5]int{10, 80, 100, 40, 10}[min(int(props.DeviceType), 4)]; score > bestScore {
			bestScore, d.pd, d.pdProps, d.qFamily, d.queueFamilies = score, pd, props, gfxIdx, qfs
			d.hasDrawIndirectFirstInstance = f2.Features.B[2] != 0
			d.hasDualSrcBlend = f2.Features.DualSrcBlend != 0
			d.hasDynSampledIdx, d.hasStorageExtFmts = f2.Features.B[26] != 0, f2.Features.B[21] != 0
			d.hasDescriptorIndexing = vk12.B[9] != 0
			d.hasSync2, d.hasDemote, d.hasMaint4, d.hasTimeline = vk13.B[9] != 0, vk13.B[5] != 0, vk13.B[14] != 0, vk12.B[37] != 0
			d.hasBindless = vk12.B[21] != 0 && vk12.B[27] != 0
			d.hasLocalRead = lrFeat.DynamicRenderingLocalRead != 0
			d.hasSwapchainMaint1 = d.hasSurfaceMaint1 && sm1Feat.SwapchainMaintenance1 != 0
		}
	}
	if d.pd == 0 {
		return fmt.Errorf("vulkan: no compliant Vulkan 1.3 graphics device found")
	}
	if d.ip.getPhysicalDeviceProperties2 != 0 {
		sg := vkPhysicalDeviceSubgroupProperties{SType: vkStructureTypePhysicalDeviceSubgroupProperties}
		p2 := vkPhysicalDeviceProperties2{SType: vkStructureTypePhysicalDeviceProperties2, PNext: uintptr(unsafe.Pointer(&sg))}
		vkCall2(d.ip.getPhysicalDeviceProperties2, d.pd, uintptr(unsafe.Pointer(&p2)))
		runtime.KeepAlive(&sg)
		runtime.KeepAlive(&p2)
		d.hasSubgroupComputeArith = sg.SupportedStages&vkShaderStageComputeBit != 0 && sg.SupportedOperations&vkSubgroupFeatureArithmeticBit != 0
	}
	vkCall2(d.ip.getPhysicalDeviceMemProperties, d.pd, uintptr(unsafe.Pointer(&d.memProps)))
	for i := uint32(0); i < d.memProps.MemoryTypeCount; i++ {
		f := d.memProps.MemoryTypes[i].PropertyFlags
		if f&(vkMemoryPropertyDeviceLocalBit|vkMemoryPropertyHostVisibleBit|vkMemoryPropertyHostCoherentBit) == (vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit) {
			d.hasReBAR = true
		}
		if f&(vkMemoryPropertyDeviceLocalBit|vkMemoryPropertyLazilyAllocatedBit) == (vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyLazilyAllocatedBit) {
			d.hasLazilyAllocated = true
		}
	}
	d.unifiedMemory = d.hasReBAR && d.pdProps.DeviceType != 2
	return nil
}

func (d *Device) createLogicalDevice() error {
	avail, err := enumExtSet(d.ip.enumerateDeviceExtensionProps, 4, d.pd, 0, "vkEnumerateDeviceExtensionProperties")
	if err != nil {
		return err
	}
	var keepC [][]byte
	var extPtrs []*byte
	addExt := func(n string) bool { return addAvailCStr(avail, &keepC, &extPtrs, n) }
	d.hasSwapchain = addExt("VK_KHR_swapchain\x00")
	d.hasIncrementalPresent = addExt("VK_KHR_incremental_present\x00")
	addExt("VK_KHR_portability_subset\x00")
	d.hasExtMemoryFD, d.hasDMABuf, d.hasDRMModifiers, d.hasExtSemFD, d.hasQueueFamilyForeign = addExt("VK_KHR_external_memory_fd\x00"), addExt("VK_EXT_external_memory_dma_buf\x00"), addExt("VK_EXT_image_drm_format_modifier\x00"), addExt("VK_KHR_external_semaphore_fd\x00"), addExt("VK_EXT_queue_family_foreign\x00")
	if d.hasLocalRead {
		d.hasLocalRead = addExt("VK_KHR_dynamic_rendering_local_read\x00")
	}
	if d.hasSwapchainMaint1 {
		d.hasSwapchainMaint1 = addExt("VK_EXT_swapchain_maintenance1\x00")
	}
	prio := float32(1.0)
	qcis, qIndices := buildDeviceQueueCreateInfos(d.qFamily, d.queueFamilies, &prio)
	sm1Feat := vkPhysicalDeviceSwapchainMaintenance1FeaturesEXT{SType: vkStructureTypePhysicalDeviceSwapchainMaintenance1FeaturesEXT, SwapchainMaintenance1: boolU32(d.hasSwapchainMaint1)}
	lrFeat := vkPhysicalDeviceDynamicRenderingLocalReadFeatures{SType: vkStructureTypePhysicalDeviceDynamicRenderingLocalReadFeatures, DynamicRenderingLocalRead: boolU32(d.hasLocalRead)}
	vk13 := vkPhysicalDeviceVulkan13Features{SType: vkStructureTypePhysicalDeviceVulkan13Features}
	var tailNext uintptr
	if d.hasSwapchainMaint1 {
		tailNext = uintptr(unsafe.Pointer(&sm1Feat))
	}
	if d.hasLocalRead {
		lrFeat.PNext = tailNext
		tailNext = uintptr(unsafe.Pointer(&lrFeat))
	}
	vk13.PNext = tailNext
	vk13.B[5], vk13.B[9], vk13.B[12], vk13.B[14] = boolU32(d.hasDemote), boolU32(d.hasSync2), vkTrue, boolU32(d.hasMaint4)
	vk12 := vkPhysicalDeviceVulkan12Features{SType: vkStructureTypePhysicalDeviceVulkan12Features, PNext: uintptr(unsafe.Pointer(&vk13))}
	bl := boolU32(d.hasBindless)
	// B[14] (shaderSampledImageArrayNonUniformIndexing) is always enabled for unified.frag.spv;
	// B[29] (runtimeDescriptorArray) is unused (u_tex[96] is fixed-size) and never enabled.
	vk12.B[9], vk12.B[14], vk12.B[21], vk12.B[27], vk12.B[37] = boolU32(d.hasDescriptorIndexing), vkTrue, bl, bl, boolU32(d.hasTimeline)
	var coreFeats vkPhysicalDeviceFeatures
	coreFeats.DualSrcBlend = boolU32(d.hasDualSrcBlend)
	coreFeats.B[2], coreFeats.B[21], coreFeats.B[26] = boolU32(d.hasDrawIndirectFirstInstance), boolU32(d.hasStorageExtFmts), boolU32(d.hasDynSampledIdx)
	dci := vkDeviceCreateInfo{vkStructureTypeDeviceCreateInfo, uint64(uintptr(unsafe.Pointer(&vk12))), u64(0, uint32(len(qcis))), uint64(uintptr(unsafe.Pointer(&qcis[0]))), 0, 0, uint64(len(extPtrs)), 0, uint64(uintptr(unsafe.Pointer(&coreFeats)))}
	if len(extPtrs) > 0 {
		dci[7] = uint64(uintptr(unsafe.Pointer(&extPtrs[0])))
	}
	var dev vkDevice
	res := vkCall4(d.ip.createDevice, d.pd, uintptr(unsafe.Pointer(&dci)), 0, uintptr(unsafe.Pointer(&dev)))
	runtime.KeepAlive(qcis)
	runtime.KeepAlive(&prio)
	runtime.KeepAlive(keepC)
	runtime.KeepAlive(extPtrs)
	runtime.KeepAlive(&sm1Feat)
	runtime.KeepAlive(&lrFeat)
	runtime.KeepAlive(&vk13)
	runtime.KeepAlive(&vk12)
	runtime.KeepAlive(&coreFeats)
	runtime.KeepAlive(&dci)
	if res != vkSuccess || dev == 0 {
		return vkErr("vkCreateDevice", res)
	}
	d.dev, d.dp = dev, resolveDeviceProcs(dev, d.inst)
	if d.dp.cmdBeginRendering == 0 || d.dp.cmdEndRendering == 0 || d.dp.cmdPipelineBarrier2 == 0 || d.dp.queueSubmit2 == 0 {
		return fmt.Errorf("vulkan: device lacks Vulkan 1.3 dynamic_rendering/sync2 procs")
	}
	if d.dp.cmdSetRenderingAttachmentLocations == 0 {
		d.hasLocalRead = false
	}
	d.createdQueues = make(map[uint32]vkQueue, len(qIndices))
	for _, idx := range qIndices {
		var q vkQueue
		vkCall4(d.dp.getDeviceQueue, dev, uintptr(idx), 0, uintptr(unsafe.Pointer(&q)))
		if q != 0 {
			d.createdQueues[idx] = q
		}
	}
	d.queue = d.createdQueues[d.qFamily]
	return nil
}

func (d *Device) initPipelineResources() error {
	for _, s := range [2]struct {
		dst   *vkSampler
		f, mm uint32
	}{{&d.samplerLinear, vkFilterLinear, vkSamplerMipmapModeLinear}, {&d.samplerNearest, vkFilterNearest, vkSamplerMipmapModeNearest}} {
		sci := vkSamplerCreateInfo{vkStructureTypeSamplerCreateInfo, 0, u64(0, s.f), u64(s.f, s.mm), u64(vkSamplerAddressClampEdge, vkSamplerAddressClampEdge), vkSamplerAddressClampEdge, 0, 0, u64(0, math.Float32bits(1))}
		if err := d.vkErr("vkCreateSampler", vkCall4(d.dp.createSampler, d.dev, uintptr(unsafe.Pointer(&sci)), 0, uintptr(unsafe.Pointer(s.dst)))); err != nil {
			return err
		}
	}
	var initData []byte
	if path := d.pipelineCachePath(); path != "" {
		if raw, err := os.ReadFile(path); err == nil && d.validPipelineCacheHeader(raw) {
			initData = raw
			d.cacheLoaded = true
		}
	}
	var pcci vkPipelineCacheCreateInfo
	pcci[0] = uint64(vkStructureTypePipelineCacheCreateInfo)
	if len(initData) > 0 {
		pcci[3], pcci[4] = uint64(len(initData)), uint64(uintptr(unsafe.Pointer(&initData[0])))
	}
	err := d.vkErr("vkCreatePipelineCache", vkCall4(d.dp.createPipelineCache, d.dev, uintptr(unsafe.Pointer(&pcci)), 0, uintptr(unsafe.Pointer(&d.pipelineCache))))
	runtime.KeepAlive(initData)
	if err != nil {
		return err
	}
	allVF := vkFlags(vkShaderStageVertexBit | vkShaderStageFragmentBit)
	allSt := vkFlags(allVF | vkShaderStageComputeBit)
	csSt := vkFlags(vkShaderStageComputeBit)
	fsSt := vkFlags(vkShaderStageFragmentBit)
	csVS := vkFlags(vkShaderStageComputeBit | vkShaderStageVertexBit)
	stMasks := [sceneBufCount]vkFlags{allSt, csSt, allSt, allSt, allSt, allVF, allVF, allVF, fsSt, fsSt, fsSt, fsSt, fsSt, csSt, csSt, csSt, fsSt, fsSt, csSt, csSt, csVS, csVS, csSt}
	var sceneB [sceneBufCount]vkDescriptorSetLayoutBinding
	for i := range sceneB {
		sceneB[i] = vkDescriptorSetLayoutBinding{sceneBindings[i], vkDescriptorTypeStorageBuffer, 1, stMasks[i], 0}
	}
	var texDSLFlags vkFlags
	var texFlags [3]vkFlags
	if d.hasBindless {
		texFlags[0], texDSLFlags = vkDescriptorBindingPartiallyBoundBit|vkDescriptorBindingUpdateAfterBindBit, vkDescriptorSetLayoutCreateUpdateAfterBindPoolBit
	}
	for _, s := range [7]struct {
		dst *vkDescriptorSetLayout
		b   []vkDescriptorSetLayoutBinding
		fl  vkFlags
		bfl []vkFlags
	}{
		{&d.dslScene, sceneB[:], 0, nil},
		{&d.dslSceneTex, []vkDescriptorSetLayoutBinding{{0, vkDescriptorTypeSampledImage, maxTexSlots, fsSt, 0}, {1, vkDescriptorTypeSampler, 1, fsSt, uintptr(unsafe.Pointer(&d.samplerLinear))}, {2, vkDescriptorTypeSampler, 1, fsSt, uintptr(unsafe.Pointer(&d.samplerNearest))}}, texDSLFlags, texFlags[:]},
		{&d.dslCustomTex, []vkDescriptorSetLayoutBinding{
			{0, vkDescriptorTypeSampledImage, 1, fsSt, 0},
			{1, vkDescriptorTypeSampledImage, 1, fsSt, 0},
			{2, vkDescriptorTypeSampledImage, 1, fsSt, 0},
			{3, vkDescriptorTypeSampledImage, 1, fsSt, 0},
			{4, vkDescriptorTypeSampler, 1, fsSt, uintptr(unsafe.Pointer(&d.samplerLinear))},
			{5, vkDescriptorTypeSampler, 1, fsSt, uintptr(unsafe.Pointer(&d.samplerNearest))},
		}, 0, nil},
		{&d.dslLayer, []vkDescriptorSetLayoutBinding{{0, vkDescriptorTypeSampledImage, 1, fsSt, 0}, {1, vkDescriptorTypeSampledImage, 1, fsSt, 0}, {2, vkDescriptorTypeSampledImage, 1, fsSt, 0}, {3, vkDescriptorTypeSampler, 1, fsSt, uintptr(unsafe.Pointer(&d.samplerLinear))}}, 0, nil},
		{&d.dslLayerTBDR, []vkDescriptorSetLayoutBinding{
			{0, vkDescriptorTypeInputAttachment, 1, fsSt, 0}, {1, vkDescriptorTypeInputAttachment, 1, fsSt, 0},
			{2, vkDescriptorTypeInputAttachment, 1, fsSt, 0}, {3, vkDescriptorTypeInputAttachment, 1, fsSt, 0},
			{4, vkDescriptorTypeInputAttachment, 1, fsSt, 0},
			{5, vkDescriptorTypeSampledImage, 1, fsSt, 0}, {6, vkDescriptorTypeSampledImage, 1, fsSt, 0},
			{7, vkDescriptorTypeSampler, 1, fsSt, uintptr(unsafe.Pointer(&d.samplerLinear))},
		}, 0, nil},
		{&d.dslTBDRInputs, []vkDescriptorSetLayoutBinding{
			{0, vkDescriptorTypeInputAttachment, 1, fsSt, 0}, {1, vkDescriptorTypeInputAttachment, 1, fsSt, 0},
			{2, vkDescriptorTypeInputAttachment, 1, fsSt, 0}, {3, vkDescriptorTypeInputAttachment, 1, fsSt, 0},
			{4, vkDescriptorTypeInputAttachment, 1, fsSt, 0},
		}, 0, nil},
		{&d.dslBlur, []vkDescriptorSetLayoutBinding{{0, vkDescriptorTypeSampledImage, 1, csSt, 0}, {1, vkDescriptorTypeStorageImage, 1, csSt, 0}, {2, vkDescriptorTypeSampler, 1, csSt, uintptr(unsafe.Pointer(&d.samplerLinear))}}, 0, nil},
	} {
		ci := vkDescriptorSetLayoutCreateInfo{vkStructureTypeDescriptorSetLayoutCreateInfo, 0, u64(s.fl, uint32(len(s.b))), uint64(uintptr(unsafe.Pointer(&s.b[0])))}
		var bf vkDescriptorSetLayoutBindingFlagsCreateInfo
		if len(s.bfl) > 0 {
			bf = vkDescriptorSetLayoutBindingFlagsCreateInfo{vkStructureTypeDescriptorSetLayoutBindingFlagsCreateInfo, 0, uint64(len(s.bfl)), uint64(uintptr(unsafe.Pointer(&s.bfl[0])))}
			ci[1] = uint64(uintptr(unsafe.Pointer(&bf)))
		}
		err := d.vkErr("vkCreateDescriptorSetLayout", vkCall4(d.dp.createDescriptorSetLayout, d.dev, uintptr(unsafe.Pointer(&ci)), 0, uintptr(unsafe.Pointer(s.dst))))
		runtime.KeepAlive(s.b)
		runtime.KeepAlive(s.bfl)
		runtime.KeepAlive(&bf)
		runtime.KeepAlive(&ci)
		if err != nil {
			return err
		}
	}
	for _, p := range [6]struct {
		dst  *vkPipelineLayout
		dsls []vkDescriptorSetLayout
		st   vkFlags
		sz   uint32
	}{{&d.plScene, []vkDescriptorSetLayout{d.dslScene, d.dslSceneTex}, allSt, 64}, {&d.plSceneTBDR, []vkDescriptorSetLayout{d.dslScene, d.dslSceneTex, d.dslTBDRInputs}, allSt, 64}, {&d.plCustom, []vkDescriptorSetLayout{d.dslScene, d.dslCustomTex}, allSt, 64}, {&d.plLayer, []vkDescriptorSetLayout{d.dslLayer}, allVF, 112}, {&d.plLayerTBDR, []vkDescriptorSetLayout{d.dslLayerTBDR}, allVF, 112}, {&d.plBlur, []vkDescriptorSetLayout{d.dslBlur}, csSt, uint32(unsafe.Sizeof(blurParamsGPU{}))}} {
		pc := vkPushConstantRange{StageFlags: p.st, Size: p.sz}
		ci := vkPipelineLayoutCreateInfo{vkStructureTypePipelineLayoutCreateInfo, 0, u64(0, uint32(len(p.dsls))), uint64(uintptr(unsafe.Pointer(&p.dsls[0]))), 1, uint64(uintptr(unsafe.Pointer(&pc)))}
		err := d.vkErr("vkCreatePipelineLayout", vkCall4(d.dp.createPipelineLayout, d.dev, uintptr(unsafe.Pointer(&ci)), 0, uintptr(unsafe.Pointer(p.dst))))
		runtime.KeepAlive(p.dsls)
		runtime.KeepAlive(&pc)
		runtime.KeepAlive(&ci)
		if err != nil {
			return err
		}
	}
	if !d.hasSubgroupComputeArith {
		return nil
	}
	ep := cstr("main")
	cullSpecs := [3]struct {
		dst *vkPipeline
		spv string
		pl  vkPipelineLayout
	}{{&d.psoCull, "cs_cull.spv", d.plScene}, {&d.psoCullSpans, "cs_cull_spans.spv", d.plScene}, {&d.psoCullScatter, "cs_cull_scatter.spv", d.plScene}}
	var compCIs [3]vkComputePipelineCreateInfo
	var compOut [3]vkPipeline
	for i, c := range cullSpecs {
		mod, err := d.loadShaderModule(c.spv)
		if err != nil {
			return err
		}
		compCIs[i] = vkComputePipelineCreateInfo{SType: vkStructureTypeComputePipelineCreateInfo, Layout: c.pl, Stage: vkPipelineShaderStageCreateInfo{SType: vkStructureTypePipelineShaderStageCreateInfo, Stage: vkShaderStageComputeBit, Module: mod, PName: &ep[0]}}
	}
	err = d.vkErr("vkCreateComputePipelines(cull)", vkCall6(d.dp.createComputePipelines, d.dev, uintptr(d.pipelineCache), uintptr(len(compCIs)), uintptr(unsafe.Pointer(&compCIs[0])), 0, uintptr(unsafe.Pointer(&compOut[0]))))
	runtime.KeepAlive(ep)
	runtime.KeepAlive(&compCIs)
	if err != nil {
		return err
	}
	for i, c := range cullSpecs {
		*c.dst = compOut[i]
	}
	return nil
}

func (d *Device) ensureBlurPSO() (vkPipeline, error) {
	d.psoMu.Lock()
	if d.psoROIBlur != 0 {
		p := d.psoROIBlur
		d.psoMu.Unlock()
		return p, nil
	}
	mod, err := d.loadShaderModule("blur.comp.spv")
	if err != nil {
		d.psoMu.Unlock()
		return 0, err
	}
	ep := cstr("main")
	ci := vkComputePipelineCreateInfo{SType: vkStructureTypeComputePipelineCreateInfo, Layout: d.plBlur, Stage: vkPipelineShaderStageCreateInfo{SType: vkStructureTypePipelineShaderStageCreateInfo, Stage: vkShaderStageComputeBit, Module: mod, PName: &ep[0]}}
	var out vkPipeline
	err = d.vkErr("vkCreateComputePipelines(blur.comp.spv)", vkCall6(d.dp.createComputePipelines, d.dev, uintptr(d.pipelineCache), 1, uintptr(unsafe.Pointer(&ci)), 0, uintptr(unsafe.Pointer(&out))))
	runtime.KeepAlive(ep)
	if err != nil {
		d.psoMu.Unlock()
		return 0, err
	}
	d.psoROIBlur = out
	path, data := d.snapshotPipelineCache()
	d.psoMu.Unlock()
	writePipelineCacheAsync(path, data)
	return out, nil
}

func (d *Device) loadShaderModule(name string) (vkShaderModule, error) {
	d.shaderMu.Lock()
	defer d.shaderMu.Unlock()
	if mod := d.shaders[name]; mod != 0 {
		return mod, nil
	}
	spv, err := embeddedShaders.ReadFile("shaders/" + name)
	if err != nil {
		return 0, err
	}
	ci := vkShaderModuleCreateInfo{vkStructureTypeShaderModuleCreateInfo, 0, 0, uint64(len(spv)), uint64(uintptr(unsafe.Pointer(&spv[0])))}
	var mod vkShaderModule
	err = d.vkErr("vkCreateShaderModule("+name+")", vkCall4(d.dp.createShaderModule, d.dev, uintptr(unsafe.Pointer(&ci)), 0, uintptr(unsafe.Pointer(&mod))))
	runtime.KeepAlive(spv)
	runtime.KeepAlive(&ci)
	if err != nil {
		return 0, err
	}
	d.shaders[name] = mod
	return mod, nil
}

var tbdrTierSpec = [3]struct {
	extraAtts, numAtts  int
	popSPV, backdropSPV string
}{
	{1, 2, "layer_tbdr2.frag.spv", "backdrop_tbdr2.frag.spv"},
	{2, 3, "layer_tbdr3.frag.spv", "backdrop_tbdr3.frag.spv"},
	{4, 5, "layer_tbdr5.frag.spv", "backdrop_tbdr5.frag.spv"},
}

func (d *Device) buildGraphicsPSOFromModules(vs, fs vkShaderModule, vsEpName, fsEpName string, pl vkPipelineLayout, colorFmt, depthFmt uint32, blend, addBlend, depthTest, depthWrite bool, label string) (vkPipeline, error) {
	return d.buildGraphicsPSOEx(vs, fs, vsEpName, fsEpName, pl, colorFmt, depthFmt, blend, addBlend, depthTest, depthWrite, 1, 0, label)
}

func (d *Device) buildGraphicsPSOEx(vs, fs vkShaderModule, vsEpName, fsEpName string, pl vkPipelineLayout, colorFmt, depthFmt uint32, blend, addBlend, depthTest, depthWrite bool, numAtts, activeSlot int, label string) (vkPipeline, error) {
	dstF := [2]uint32{vkBlendFactorOneMinusSrcAlpha, vkBlendFactorOne}[bool2Int(addBlend)]
	return d.buildGraphicsPSODstBlend(vs, fs, vsEpName, fsEpName, pl, colorFmt, depthFmt, blend, dstF, depthTest, depthWrite, numAtts, activeSlot, label)
}

func (d *Device) buildGraphicsPSODstBlend(vs, fs vkShaderModule, vsEpName, fsEpName string, pl vkPipelineLayout, colorFmt, depthFmt uint32, blend bool, dstBlendFactor uint32, depthTest, depthWrite bool, numAtts, activeSlot int, label string) (vkPipeline, error) {
	vsEp, fsEp := cstr(vsEpName), cstr(fsEpName)
	stages := [2]vkPipelineShaderStageCreateInfo{{SType: vkStructureTypePipelineShaderStageCreateInfo, Stage: vkShaderStageVertexBit, Module: vs, PName: &vsEp[0]}, {SType: vkStructureTypePipelineShaderStageCreateInfo, Stage: vkShaderStageFragmentBit, Module: fs, PName: &fsEp[0]}}
	vi := vkPipelineVertexInputStateCreateInfo{vkStructureTypePipelineVertexInputStateCreateInfo}
	ia := vkPipelineInputAssemblyStateCreateInfo{vkStructureTypePipelineInputAssemblyStateCreateInfo, 0, u64(0, vkPrimitiveTopologyTriangleStrip)}
	vp := vkPipelineViewportStateCreateInfo{vkStructureTypePipelineViewportStateCreateInfo, 0, u64(0, 1), 0, 1}
	rs := vkPipelineRasterizationStateCreateInfo{vkStructureTypePipelineRasterizationStateCreateInfo, 0, 0, 0, 0, 0, 0, uint64(math.Float32bits(1))}
	ms := vkPipelineMultisampleStateCreateInfo{vkStructureTypePipelineMultisampleStateCreateInfo, 0, u64(0, vkSampleCount1Bit)}
	ds := vkPipelineDepthStencilStateCreateInfo{vkStructureTypePipelineDepthStencilStateCreateInfo, 0, u64(0, boolU32(depthTest)), u64(boolU32(depthWrite), [2]uint32{vkCompareOpAlways, vkCompareOpLess}[bool2Int(depthTest)])}
	numAtts = max(min(numAtts, 5), 1)
	activeSlot = max(min(activeSlot, numAtts-1), 0)
	var cbAtts [5]vkPipelineColorBlendAttachmentState
	var colorFmts [5]uint32
	baseAtt := vkPipelineColorBlendAttachmentState{ColorWriteMask: vkColorComponentAll}
	if blend {
		baseAtt = vkPipelineColorBlendAttachmentState{vkTrue, vkBlendFactorOne, dstBlendFactor, vkBlendOpAdd, vkBlendFactorOne, dstBlendFactor, vkBlendOpAdd, vkColorComponentAll}
	}
	for i := range numAtts {
		colorFmts[i] = colorFmt
		cbAtts[i] = baseAtt
	}
	cb := vkPipelineColorBlendStateCreateInfo{vkStructureTypePipelineColorBlendStateCreateInfo, 0, 0, u64(vkLogicOpCopy, uint32(numAtts)), uint64(uintptr(unsafe.Pointer(&cbAtts[0])))}
	dyn := [2]uint32{vkDynamicStateViewport, vkDynamicStateScissor}
	dynI := vkPipelineDynamicStateCreateInfo{vkStructureTypePipelineDynamicStateCreateInfo, 0, u64(0, 2), uint64(uintptr(unsafe.Pointer(&dyn[0])))}
	var attLocs [5]uint32
	var attLocInfo vkRenderingAttachmentLocationInfo
	var rendNext uint64
	if numAtts > 1 {
		for i := range numAtts {
			attLocs[i] = vkAttachmentUnused
		}
		attLocs[activeSlot] = 0
		attLocInfo = vkRenderingAttachmentLocationInfo{SType: vkStructureTypeRenderingAttachmentLocationInfo, ColorAttachmentCount: uint32(numAtts), PColorAttachmentLocations: &attLocs[0]}
		rendNext = uint64(uintptr(unsafe.Pointer(&attLocInfo)))
	}
	rend := vkPipelineRenderingCreateInfo{vkStructureTypePipelineRenderingCreateInfo, rendNext, u64(0, uint32(numAtts)), uint64(uintptr(unsafe.Pointer(&colorFmts[0]))), uint64(depthFmt)}
	gp := vkGraphicsPipelineCreateInfo{vkStructureTypeGraphicsPipelineCreateInfo, uint64(uintptr(unsafe.Pointer(&rend))), u64(0, 2),
		uint64(uintptr(unsafe.Pointer(&stages[0]))), uint64(uintptr(unsafe.Pointer(&vi))), uint64(uintptr(unsafe.Pointer(&ia))), 0,
		uint64(uintptr(unsafe.Pointer(&vp))), uint64(uintptr(unsafe.Pointer(&rs))), uint64(uintptr(unsafe.Pointer(&ms))),
		uint64(uintptr(unsafe.Pointer(&ds))), uint64(uintptr(unsafe.Pointer(&cb))), uint64(uintptr(unsafe.Pointer(&dynI))), pl}
	var out vkPipeline
	err := d.vkErr("vkCreateGraphicsPipelines("+label+")", vkCall6(d.dp.createGraphicsPipelines, d.dev, uintptr(d.pipelineCache), 1, uintptr(unsafe.Pointer(&gp)), 0, uintptr(unsafe.Pointer(&out))))
	runtime.KeepAlive(vsEp)
	runtime.KeepAlive(fsEp)
	runtime.KeepAlive(&stages)
	runtime.KeepAlive(&vi)
	runtime.KeepAlive(&ia)
	runtime.KeepAlive(&vp)
	runtime.KeepAlive(&rs)
	runtime.KeepAlive(&ms)
	runtime.KeepAlive(&ds)
	runtime.KeepAlive(&cbAtts)
	runtime.KeepAlive(&cb)
	runtime.KeepAlive(&colorFmts)
	runtime.KeepAlive(&dyn)
	runtime.KeepAlive(&dynI)
	runtime.KeepAlive(&attLocs)
	runtime.KeepAlive(&attLocInfo)
	runtime.KeepAlive(&rend)
	runtime.KeepAlive(&gp)
	return out, err
}

func (s *corePSOs) destroy(d *Device) {
	if s != nil {
		d.destroyHandles(d.dp.destroyPipeline, s.earlyZ, s.unified, s.unifiedNoDepth, s.backdrop, s.backdropNoDepth, s.layerNormal, s.layerNormalDepth, s.layerBlend)
		for t := range s.tbdr {
			for i := range 5 {
				d.destroyHandles(d.dp.destroyPipeline, s.tbdr[t].earlyZ[i], s.tbdr[t].unified[i], s.tbdr[t].backdrop[i], s.tbdr[t].push[i], s.tbdr[t].pop[i])
			}
		}
	}
}

func (d *Device) ensureTBDRTier(s *corePSOs, colorFmt uint32, tier int) (*tbdrTierPSOs, error) {
	if tier < 0 || tier >= len(tbdrTierSpec) {
		return nil, fmt.Errorf("vulkan: invalid TBDR tier %d", tier)
	}
	d.psoMu.Lock()
	defer d.psoMu.Unlock()
	t := &s.tbdr[tier]
	if t.ready {
		return t, nil
	}
	spec := tbdrTierSpec[tier]
	ezVS, err := d.loadShaderModule("earlyz.vert.spv")
	if err != nil {
		return nil, err
	}
	ezFS, err := d.loadShaderModule("earlyz.frag.spv")
	if err != nil {
		return nil, err
	}
	uniVS, err := d.loadShaderModule("unified.vert.spv")
	if err != nil {
		return nil, err
	}
	uniFS, err := d.loadShaderModule("unified.frag.spv")
	if err != nil {
		return nil, err
	}
	layVS, err := d.loadShaderModule("layer.vert.spv")
	if err != nil {
		return nil, err
	}
	pushFS, err := d.loadShaderModule("layer_push.frag.spv")
	if err != nil {
		return nil, err
	}
	popFS, err := d.loadShaderModule(spec.popSPV)
	if err != nil {
		return nil, err
	}
	bdpFS, err := d.loadShaderModule(spec.backdropSPV)
	if err != nil {
		return nil, err
	}
	var tmp tbdrTierPSOs
	cleanupTmp := func() {
		for i := range 5 {
			d.destroyHandles(d.dp.destroyPipeline, tmp.earlyZ[i], tmp.unified[i], tmp.backdrop[i], tmp.push[i], tmp.pop[i])
		}
	}
	for slot := range spec.numAtts {
		if tmp.earlyZ[slot], err = d.buildGraphicsPSOEx(ezVS, ezFS, "main", "main", d.plScene, colorFmt, vkFormatD32Sfloat, false, false, true, true, spec.numAtts, slot, "tbdr_earlyz"); err != nil {
			cleanupTmp()
			return nil, err
		}
		if tmp.unified[slot], err = d.buildGraphicsPSOEx(uniVS, uniFS, "main", "main", d.plScene, colorFmt, vkFormatD32Sfloat, true, false, true, false, spec.numAtts, slot, "tbdr_unified"); err != nil {
			cleanupTmp()
			return nil, err
		}
		if tmp.backdrop[slot], err = d.buildGraphicsPSOEx(uniVS, bdpFS, "main", "main", d.plSceneTBDR, colorFmt, vkFormatD32Sfloat, false, false, true, false, spec.numAtts, slot, "tbdr_backdrop"); err != nil {
			cleanupTmp()
			return nil, err
		}
		if slot > 0 {
			if tmp.push[slot], err = d.buildGraphicsPSOEx(layVS, pushFS, "main", "main", d.plLayerTBDR, colorFmt, vkFormatD32Sfloat, false, false, false, false, spec.numAtts, slot, "tbdr_push"); err != nil {
				cleanupTmp()
				return nil, err
			}
		}
		if tmp.pop[slot], err = d.buildGraphicsPSOEx(layVS, popFS, "main", "main", d.plLayerTBDR, colorFmt, vkFormatD32Sfloat, false, false, false, false, spec.numAtts, slot, "tbdr_pop"); err != nil {
			cleanupTmp()
			return nil, err
		}
	}
	tmp.ready = true
	*t = tmp
	path, data := d.snapshotPipelineCache()
	go writePipelineCacheFile(path, data)
	return t, nil
}

func (d *Device) ensurePSOSet(colorFmt uint32) (*corePSOs, error) {
	d.psoMu.Lock()
	if s := d.psoSets[colorFmt]; s != nil {
		d.psoMu.Unlock()
		return s, nil
	}
	uniFS := "unified.frag.spv"
	if d.hasDualSrcBlend {
		uniFS = "unified_subpixel.frag.spv"
	}
	specs := [6]struct {
		vs, fs                                     string
		pl                                         vkPipelineLayout
		depthFmt                                   uint32
		blend, dualSrcColor, depthTest, depthWrite bool
	}{
		{"earlyz.vert.spv", "earlyz.frag.spv", d.plScene, vkFormatD32Sfloat, false, false, true, true},
		{"unified.vert.spv", uniFS, d.plScene, vkFormatD32Sfloat, true, d.hasDualSrcBlend, true, false},
		{"unified.vert.spv", uniFS, d.plScene, 0, true, d.hasDualSrcBlend, false, false},
		{"layer.vert.spv", "layer.frag.spv", d.plLayer, 0, true, false, false, false},
		{"layer.vert.spv", "layer.frag.spv", d.plLayer, vkFormatD32Sfloat, true, false, false, false},
		{"layer.vert.spv", "layer.frag.spv", d.plLayer, 0, false, false, false, false},
	}
	ep := cstr("main")
	vi := vkPipelineVertexInputStateCreateInfo{vkStructureTypePipelineVertexInputStateCreateInfo}
	ia := vkPipelineInputAssemblyStateCreateInfo{vkStructureTypePipelineInputAssemblyStateCreateInfo, 0, u64(0, vkPrimitiveTopologyTriangleStrip)}
	vp := vkPipelineViewportStateCreateInfo{vkStructureTypePipelineViewportStateCreateInfo, 0, u64(0, 1), 0, 1}
	rs := vkPipelineRasterizationStateCreateInfo{vkStructureTypePipelineRasterizationStateCreateInfo, 0, 0, 0, 0, 0, 0, uint64(math.Float32bits(1))}
	ms := vkPipelineMultisampleStateCreateInfo{vkStructureTypePipelineMultisampleStateCreateInfo, 0, u64(0, vkSampleCount1Bit)}
	dyn := [2]uint32{vkDynamicStateViewport, vkDynamicStateScissor}
	dynI := vkPipelineDynamicStateCreateInfo{vkStructureTypePipelineDynamicStateCreateInfo, 0, u64(0, 2), uint64(uintptr(unsafe.Pointer(&dyn[0])))}
	var (
		stages  [6][2]vkPipelineShaderStageCreateInfo
		ds      [6]vkPipelineDepthStencilStateCreateInfo
		cbAtts  [6]vkPipelineColorBlendAttachmentState
		cbs     [6]vkPipelineColorBlendStateCreateInfo
		fmts    [6]uint32
		rends   [6]vkPipelineRenderingCreateInfo
		gps     [6]vkGraphicsPipelineCreateInfo
		outs    [6]vkPipeline
	)
	for i, sp := range specs {
		vsMod, err := d.loadShaderModule(sp.vs)
		if err != nil {
			d.psoMu.Unlock()
			return nil, err
		}
		fsMod, err := d.loadShaderModule(sp.fs)
		if err != nil {
			d.psoMu.Unlock()
			return nil, err
		}
		stages[i] = [2]vkPipelineShaderStageCreateInfo{
			{SType: vkStructureTypePipelineShaderStageCreateInfo, Stage: vkShaderStageVertexBit, Module: vsMod, PName: &ep[0]},
			{SType: vkStructureTypePipelineShaderStageCreateInfo, Stage: vkShaderStageFragmentBit, Module: fsMod, PName: &ep[0]},
		}
		ds[i] = vkPipelineDepthStencilStateCreateInfo{vkStructureTypePipelineDepthStencilStateCreateInfo, 0, u64(0, boolU32(sp.depthTest)), u64(boolU32(sp.depthWrite), [2]uint32{vkCompareOpAlways, vkCompareOpLess}[bool2Int(sp.depthTest)])}
		cbAtts[i] = vkPipelineColorBlendAttachmentState{ColorWriteMask: vkColorComponentAll}
		if sp.blend {
			if sp.dualSrcColor {
				cbAtts[i] = vkPipelineColorBlendAttachmentState{vkTrue, vkBlendFactorOne, vkBlendFactorOneMinusSrc1Color, vkBlendOpAdd, vkBlendFactorOne, vkBlendFactorOneMinusSrc1Alpha, vkBlendOpAdd, vkColorComponentAll}
			} else {
				cbAtts[i] = vkPipelineColorBlendAttachmentState{vkTrue, vkBlendFactorOne, vkBlendFactorOneMinusSrcAlpha, vkBlendOpAdd, vkBlendFactorOne, vkBlendFactorOneMinusSrcAlpha, vkBlendOpAdd, vkColorComponentAll}
			}
		}
		cbs[i] = vkPipelineColorBlendStateCreateInfo{vkStructureTypePipelineColorBlendStateCreateInfo, 0, 0, u64(vkLogicOpCopy, 1), uint64(uintptr(unsafe.Pointer(&cbAtts[i])))}
		fmts[i] = colorFmt
		rends[i] = vkPipelineRenderingCreateInfo{vkStructureTypePipelineRenderingCreateInfo, 0, u64(0, 1), uint64(uintptr(unsafe.Pointer(&fmts[i]))), u64(sp.depthFmt, 0)}
		gps[i] = vkGraphicsPipelineCreateInfo{
			vkStructureTypeGraphicsPipelineCreateInfo, uint64(uintptr(unsafe.Pointer(&rends[i]))), u64(0, 2), uint64(uintptr(unsafe.Pointer(&stages[i][0]))),
			uint64(uintptr(unsafe.Pointer(&vi))), uint64(uintptr(unsafe.Pointer(&ia))), 0,
			uint64(uintptr(unsafe.Pointer(&vp))), uint64(uintptr(unsafe.Pointer(&rs))), uint64(uintptr(unsafe.Pointer(&ms))),
			uint64(uintptr(unsafe.Pointer(&ds[i]))), uint64(uintptr(unsafe.Pointer(&cbs[i]))), uint64(uintptr(unsafe.Pointer(&dynI))), sp.pl,
		}
	}
	err := d.vkErr("vkCreateGraphicsPipelines(core)", vkCall6(d.dp.createGraphicsPipelines, d.dev, uintptr(d.pipelineCache), uintptr(len(gps)), uintptr(unsafe.Pointer(&gps[0])), 0, uintptr(unsafe.Pointer(&outs[0]))))
	runtime.KeepAlive(ep)
	runtime.KeepAlive(&stages)
	runtime.KeepAlive(&vi)
	runtime.KeepAlive(&ia)
	runtime.KeepAlive(&vp)
	runtime.KeepAlive(&rs)
	runtime.KeepAlive(&ms)
	runtime.KeepAlive(&ds)
	runtime.KeepAlive(&cbAtts)
	runtime.KeepAlive(&cbs)
	runtime.KeepAlive(&fmts)
	runtime.KeepAlive(&dyn)
	runtime.KeepAlive(&dynI)
	runtime.KeepAlive(&rends)
	runtime.KeepAlive(&gps)
	if err != nil {
		for _, p := range outs {
			d.destroyHandles(d.dp.destroyPipeline, p)
		}
		d.psoMu.Unlock()
		return nil, err
	}
	var backdrop, backdropNoDepth vkPipeline
	if d.hasDualSrcBlend {
		vsUni, berr := d.loadShaderModule("unified.vert.spv")
		var fsBdp vkShaderModule
		if berr == nil {
			fsBdp, berr = d.loadShaderModule("backdrop.frag.spv")
		}
		if berr == nil {
			backdrop, berr = d.buildGraphicsPSODstBlend(vsUni, fsBdp, "main", "main", d.plScene, colorFmt, vkFormatD32Sfloat, true, vkBlendFactorOneMinusSrc1Alpha, true, false, 1, 0, "backdrop")
		}
		if berr == nil {
			backdropNoDepth, berr = d.buildGraphicsPSODstBlend(vsUni, fsBdp, "main", "main", d.plScene, colorFmt, 0, true, vkBlendFactorOneMinusSrc1Alpha, false, false, 1, 0, "backdropNoDepth")
		}
		if berr != nil {
			d.destroyHandles(d.dp.destroyPipeline, backdrop, backdropNoDepth)
			for _, p := range outs {
				d.destroyHandles(d.dp.destroyPipeline, p)
			}
			d.psoMu.Unlock()
			return nil, berr
		}
	}
	s := &corePSOs{
		earlyZ:           outs[0],
		unified:          outs[1],
		unifiedNoDepth:   outs[2],
		backdrop:         backdrop,
		backdropNoDepth:  backdropNoDepth,
		layerNormal:      outs[3],
		layerNormalDepth: outs[4],
		layerBlend:       outs[5],
	}
	d.psoSets[colorFmt] = s
	var cachePath string
	var cacheData []byte
	if !d.cacheLoaded {
		cachePath, cacheData = d.snapshotPipelineCache()
		if len(cacheData) > 0 {
			d.cacheLoaded = true
		}
	}
	d.psoMu.Unlock()
	writePipelineCacheAsync(cachePath, cacheData)
	return s, nil
}

func (d *Device) destroyHandles(fn uintptr, handles ...uint64) {
	if d == nil || d.dev == 0 || fn == 0 {
		return
	}
	for _, h := range handles {
		if h != 0 {
			vkCall3NoPtr(fn, d.dev, uintptr(h), 0)
		}
	}
}

func (d *Device) createFence() (vkFence, bool) {
	if d == nil || d.dev == 0 || d.dp.createFence == 0 {
		return 0, false
	}
	fci := vkFenceCreateInfo{vkStructureTypeFenceCreateInfo, 0, 0}
	var f vkFence
	res := vkCall4(d.dp.createFence, d.dev, uintptr(unsafe.Pointer(&fci)), 0, uintptr(unsafe.Pointer(&f)))
	runtime.KeepAlive(&fci)
	return f, res == vkSuccess && f != 0
}

func (d *Device) Close() { d.closeInternal(true) }

func (d *Device) Closed() bool { return d == nil || d.closed.Load() }
func (d *Device) Lost() bool   { return d != nil && d.lost.Load() }

func (d *Device) waitIdle() {
	if d != nil && d.dev != 0 && d.dp.deviceWaitIdle != 0 {
		d.queueMu.Lock()
		vkCall1(d.dp.deviceWaitIdle, d.dev)
		d.queueMu.Unlock()
	}
}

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
	// Hold queueMu from raw vkDeviceWaitIdle through vkDestroyDevice so external
	// queue submissions (WithVulkanQueue) cannot race with vkDestroyDevice (VK-15).
	// Never call d.waitIdle() here because it also locks queueMu (MT-09).
	d.queueMu.Lock()
	if d.dev != 0 && d.dp.deviceWaitIdle != 0 {
		vkCall1(d.dp.deviceWaitIdle, d.dev)
	}
	d.releaseCustomPSOs()
	d.psoMu.Lock()
	for _, s := range d.psoSets {
		s.destroy(d)
	}
	clear(d.psoSets)
	d.psoMu.Unlock()
	d.destroyHandles(d.dp.destroyPipeline, d.psoCull, d.psoCullSpans, d.psoCullScatter, d.psoROIBlur)
	d.shaderMu.Lock()
	for _, m := range d.shaders {
		d.destroyHandles(d.dp.destroyShaderModule, m)
	}
	clear(d.shaders)
	d.shaderMu.Unlock()
	cachePath, cacheData := d.snapshotPipelineCache()
	d.destroyHandles(d.dp.destroyPipelineCache, d.pipelineCache)
	d.destroyHandles(d.dp.destroyPipelineLayout, d.plScene, d.plSceneTBDR, d.plCustom, d.plLayer, d.plLayerTBDR, d.plBlur)
	d.destroyHandles(d.dp.destroyDescriptorSetLayout, d.dslScene, d.dslSceneTex, d.dslCustomTex, d.dslLayer, d.dslLayerTBDR, d.dslTBDRInputs, d.dslBlur)
	d.destroyHandles(d.dp.destroySampler, d.samplerLinear, d.samplerNearest)
	d.imgPool.close(d)
	if d.dev != 0 && d.dp.destroyDevice != 0 {
		vkCall2(d.dp.destroyDevice, d.dev, 0)
		d.dev = 0
	}
	d.queueMu.Unlock()
	writePipelineCacheFile(cachePath, cacheData)
	if d.debugMessenger != 0 && d.ip.destroyDebugUtilsMessengerEXT != 0 {
		vkCall3(d.ip.destroyDebugUtilsMessengerEXT, d.inst, uintptr(d.debugMessenger), 0)
	}
	debugDeviceRegistry.Delete(uintptr(unsafe.Pointer(d)))
	if d.inst != 0 && d.ip.destroyInstance != 0 {
		vkCall2(d.ip.destroyInstance, d.inst, 0)
		d.inst = 0
	}
}

func (d *Device) pipelineCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		return ""
	}
	return fmt.Sprintf("%s%cetch%cvk-pso-%04x-%04x-%x.bin", dir, os.PathSeparator, os.PathSeparator, d.pdProps.VendorID, d.pdProps.DeviceID, d.pdProps.PipelineCacheUUID)
}

func (d *Device) validPipelineCacheHeader(data []byte) bool {
	return len(data) >= 32 &&
		binary.LittleEndian.Uint32(data[4:8]) == 1 &&
		binary.LittleEndian.Uint32(data[8:12]) == d.pdProps.VendorID &&
		binary.LittleEndian.Uint32(data[12:16]) == d.pdProps.DeviceID &&
		bytes.Equal(data[16:32], d.pdProps.PipelineCacheUUID[:])
}

func (d *Device) snapshotPipelineCache() (string, []byte) {
	if d.dev == 0 || d.pipelineCache == 0 || d.dp.getPipelineCacheData == 0 {
		return "", nil
	}
	path := d.pipelineCachePath()
	if path == "" {
		return "", nil
	}
	var sz uint64
	if vkResult(vkCall4(d.dp.getPipelineCacheData, d.dev, uintptr(d.pipelineCache), uintptr(unsafe.Pointer(&sz)), 0)) != vkSuccess || sz == 0 {
		return "", nil
	}
	buf := make([]byte, sz)
	if vkResult(vkCall4(d.dp.getPipelineCacheData, d.dev, uintptr(d.pipelineCache), uintptr(unsafe.Pointer(&sz)), uintptr(unsafe.Pointer(&buf[0])))) != vkSuccess || sz == 0 {
		return "", nil
	}
	return path, buf[:sz]
}

func writePipelineCacheFile(path string, data []byte) {
	if path == "" || len(data) == 0 {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	f, err := os.CreateTemp(dir, "vk-pso-*.tmp")
	if err != nil {
		return
	}
	tmp := f.Name()
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr == nil && cErr == nil {
		if os.Rename(tmp, path) == nil {
			return
		}
	}
	_ = os.Remove(tmp)
}

func writePipelineCacheAsync(path string, data []byte) {
	if path == "" || len(data) == 0 {
		return
	}
	go writePipelineCacheFile(path, data)
}

func (d *Device) savePipelineCache() {
	path, data := d.snapshotPipelineCache()
	writePipelineCacheFile(path, data)
}

func (d *Device) allocMem(size uint64, memIdx uint32, pNext uintptr) vkDeviceMemory {
	var mem vkDeviceMemory
	mai := vkMemoryAllocateInfo{vkStructureTypeMemoryAllocateInfo, uint64(pNext), size, uint64(memIdx)}
	if vkCall4(d.dp.allocateMemory, d.dev, uintptr(unsafe.Pointer(&mai)), 0, uintptr(unsafe.Pointer(&mem))) != vkSuccess {
		return 0
	}
	return mem
}

func (d *Device) findMemoryType(typeBits, req, pref uint32) (uint32, uint32, bool) {
	for _, pass := range [2]uint32{req | pref, req} {
		for i := uint32(0); !(pass == 0 && req != 0) && i < d.memProps.MemoryTypeCount; i++ {
			if f := d.memProps.MemoryTypes[i].PropertyFlags; (typeBits&(1<<i)) != 0 && (f&pass) == pass {
				return i, f, true
			}
		}
	}
	return 0, 0, false
}

func boolU32(b bool) uint32 { return uint32(bool2Int(b)) }
func (d *Device) VkInstance() uintptr {
	if d == nil {
		return 0
	}
	return uintptr(d.inst)
}
func (d *Device) VkPhysicalDevice() uintptr {
	if d == nil {
		return 0
	}
	return uintptr(d.pd)
}
func (d *Device) VkDevice() uintptr {
	if d == nil {
		return 0
	}
	return uintptr(d.dev)
}
func (d *Device) VkQueue() uintptr {
	if d == nil {
		return 0
	}
	return uintptr(d.queue)
}
func (d *Device) QueueFamilyIndex() uint32 {
	if d == nil {
		return 0
	}
	return d.qFamily
}
func (d *Device) LockQueue() {
	if d != nil {
		d.queueMu.Lock()
	}
}
func (d *Device) UnlockQueue() {
	if d != nil {
		d.queueMu.Unlock()
	}
}
func (d *Device) SupportsDMABuf() bool { return d != nil && d.hasExtMemoryFD && d.hasDMABuf }
