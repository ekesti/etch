//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func TestVulkanABILayoutSizes(t *testing.T) {
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"VkApplicationInfo", unsafe.Sizeof(vkApplicationInfo{}), 48},
		{"VkInstanceCreateInfo", unsafe.Sizeof(vkInstanceCreateInfo{}), 64},
		{"VkExtensionProperties", unsafe.Sizeof(vkExtensionProperties{}), 260},
		{"VkLayerProperties", unsafe.Sizeof(vkLayerProperties{}), 520},
		{"VkPhysicalDeviceProperties", unsafe.Sizeof(vkPhysicalDeviceProperties{}), 824},
		{"VkPhysicalDeviceProperties2", unsafe.Sizeof(vkPhysicalDeviceProperties2{}), 840},
		{"VkPhysicalDeviceSubgroupProperties", unsafe.Sizeof(vkPhysicalDeviceSubgroupProperties{}), 32},
		{"VkPhysicalDeviceLimits", unsafe.Sizeof(vkPhysicalDeviceLimits{}), 504},
		{"VkMemoryFdPropertiesKHR", unsafe.Sizeof(vkMemoryFdPropertiesKHR{}), 24},
		{"VkMemoryDedicatedRequirements", unsafe.Sizeof(vkMemoryDedicatedRequirements{}), 24},
		{"VkMemoryDedicatedAllocateInfo", unsafe.Sizeof(vkMemoryDedicatedAllocateInfo{}), 32},
		{"VkImageMemoryRequirementsInfo2", unsafe.Sizeof(vkImageMemoryRequirementsInfo2{}), 24},
		{"VkMemoryRequirements2", unsafe.Sizeof(vkMemoryRequirements2{}), 40},
		{"VkPhysicalDeviceMemoryProperties", unsafe.Sizeof(vkPhysicalDeviceMemoryProperties{}), 520},
		{"VkQueueFamilyProperties", unsafe.Sizeof(vkQueueFamilyProperties{}), 24},
		{"VkDeviceQueueCreateInfo", unsafe.Sizeof(vkDeviceQueueCreateInfo{}), 40},
		{"VkDeviceCreateInfo", unsafe.Sizeof(vkDeviceCreateInfo{}), 72},
		{"VkPhysicalDeviceFeatures", unsafe.Sizeof(vkPhysicalDeviceFeatures{}), 220},
		{"VkBufferCreateInfo", unsafe.Sizeof(vkBufferCreateInfo{}), 56},
		{"VkMemoryRequirements", unsafe.Sizeof(vkMemoryRequirements{}), 24},
		{"VkMemoryAllocateInfo", unsafe.Sizeof(vkMemoryAllocateInfo{}), 32},
		{"VkImageCreateInfo", unsafe.Sizeof(vkImageCreateInfo{}), 88},
		{"VkImageViewCreateInfo", unsafe.Sizeof(vkImageViewCreateInfo{}), 80},
		{"VkSamplerCreateInfo", unsafe.Sizeof(vkSamplerCreateInfo{}), 80},
		{"VkShaderModuleCreateInfo", unsafe.Sizeof(vkShaderModuleCreateInfo{}), 40},
		{"VkPipelineCacheCreateInfo", unsafe.Sizeof(vkPipelineCacheCreateInfo{}), 40},
		{"VkFormatProperties", unsafe.Sizeof(vkFormatProperties{}), 12},
		{"VkDescriptorSetLayoutBinding", unsafe.Sizeof(vkDescriptorSetLayoutBinding{}), 24},
		{"VkDescriptorSetLayoutCreateInfo", unsafe.Sizeof(vkDescriptorSetLayoutCreateInfo{}), 32},
		{"VkDescriptorPoolSize", unsafe.Sizeof(vkDescriptorPoolSize{}), 8},
		{"VkDescriptorPoolCreateInfo", unsafe.Sizeof(vkDescriptorPoolCreateInfo{}), 40},
		{"VkDescriptorSetAllocateInfo", unsafe.Sizeof(vkDescriptorSetAllocateInfo{}), 40},
		{"VkDescriptorBufferInfo", unsafe.Sizeof(vkDescriptorBufferInfo{}), 24},
		{"VkDescriptorImageInfo", unsafe.Sizeof(vkDescriptorImageInfo{}), 24},
		{"VkWriteDescriptorSet", unsafe.Sizeof(vkWriteDescriptorSet{}), 64},
		{"VkPushConstantRange", unsafe.Sizeof(vkPushConstantRange{}), 12},
		{"VkPipelineLayoutCreateInfo", unsafe.Sizeof(vkPipelineLayoutCreateInfo{}), 48},
		{"VkPipelineShaderStageCreateInfo", unsafe.Sizeof(vkPipelineShaderStageCreateInfo{}), 48},
		{"VkPipelineVertexInputStateCreateInfo", unsafe.Sizeof(vkPipelineVertexInputStateCreateInfo{}), 48},
		{"VkPipelineInputAssemblyStateCreateInfo", unsafe.Sizeof(vkPipelineInputAssemblyStateCreateInfo{}), 32},
		{"VkPipelineViewportStateCreateInfo", unsafe.Sizeof(vkPipelineViewportStateCreateInfo{}), 48},
		{"VkPipelineRasterizationStateCreateInfo", unsafe.Sizeof(vkPipelineRasterizationStateCreateInfo{}), 64},
		{"VkPipelineMultisampleStateCreateInfo", unsafe.Sizeof(vkPipelineMultisampleStateCreateInfo{}), 48},
		{"VkPipelineDepthStencilStateCreateInfo", unsafe.Sizeof(vkPipelineDepthStencilStateCreateInfo{}), 104},
		{"VkPipelineColorBlendAttachmentState", unsafe.Sizeof(vkPipelineColorBlendAttachmentState{}), 32},
		{"VkPipelineColorBlendStateCreateInfo", unsafe.Sizeof(vkPipelineColorBlendStateCreateInfo{}), 56},
		{"VkPipelineDynamicStateCreateInfo", unsafe.Sizeof(vkPipelineDynamicStateCreateInfo{}), 32},
		{"VkPipelineRenderingCreateInfo", unsafe.Sizeof(vkPipelineRenderingCreateInfo{}), 40},
		{"VkGraphicsPipelineCreateInfo", unsafe.Sizeof(vkGraphicsPipelineCreateInfo{}), 144},
		{"VkComputePipelineCreateInfo", unsafe.Sizeof(vkComputePipelineCreateInfo{}), 96},
		{"VkCommandPoolCreateInfo", unsafe.Sizeof(vkCommandPoolCreateInfo{}), 24},
		{"VkCommandBufferAllocateInfo", unsafe.Sizeof(vkCommandBufferAllocateInfo{}), 32},
		{"VkCommandBufferBeginInfo", unsafe.Sizeof(vkCommandBufferBeginInfo{}), 32},
		{"VkRenderingAttachmentInfo", unsafe.Sizeof(vkRenderingAttachmentInfo{}), 72},
		{"VkRenderingInfo", unsafe.Sizeof(vkRenderingInfo{}), 72},
		{"VkClearAttachment", unsafe.Sizeof(vkClearAttachment{}), 24},
		{"VkClearRect", unsafe.Sizeof(vkClearRect{}), 24},
		{"VkPhysicalDeviceVulkan12Features", unsafe.Sizeof(vkPhysicalDeviceVulkan12Features{}), 208},
		{"VkPhysicalDeviceVulkan13Features", unsafe.Sizeof(vkPhysicalDeviceVulkan13Features{}), 80},
		{"VkSubmitInfo2", unsafe.Sizeof(vkSubmitInfo2{}), 64},
		{"VkSemaphoreSubmitInfo", unsafe.Sizeof(vkSemaphoreSubmitInfo{}), 48},
		{"VkCommandBufferSubmitInfo", unsafe.Sizeof(vkCommandBufferSubmitInfo{}), 32},
		{"VkDependencyInfo", unsafe.Sizeof(vkDependencyInfo{}), 64},
		{"VkMemoryBarrier2", unsafe.Sizeof(vkMemoryBarrier2{}), 48},
		{"VkImageMemoryBarrier2", unsafe.Sizeof(vkImageMemoryBarrier2{}), 96},
		{"VkSemaphoreTypeCreateInfo", unsafe.Sizeof(vkSemaphoreTypeCreateInfo{}), 32},
		{"VkSemaphoreWaitInfo", unsafe.Sizeof(vkSemaphoreWaitInfo{}), 40},
		{"VkBufferCopy", unsafe.Sizeof(vkBufferCopy{}), 24},
		{"VkBufferImageCopy", unsafe.Sizeof(vkBufferImageCopy{}), 56},
		{"VkImageCopy", unsafe.Sizeof(vkImageCopy{}), 68},
		{"VkImageBlit", unsafe.Sizeof(vkImageBlit{}), 80},
		{"VkPresentInfoKHR", unsafe.Sizeof(vkPresentInfoKHR{}), 64},
		{"VkSwapchainPresentFenceInfoEXT", unsafe.Sizeof(vkSwapchainPresentFenceInfoEXT{}), 32},
		{"VkSemaphoreCreateInfo", unsafe.Sizeof(vkSemaphoreCreateInfo{}), 24},
		{"VkFenceCreateInfo", unsafe.Sizeof(vkFenceCreateInfo{}), 24},
		{"VkXlibSurfaceCreateInfoKHR", unsafe.Sizeof(vkXlibSurfaceCreateInfoKHR{}), 40},
		{"VkWaylandSurfaceCreateInfoKHR", unsafe.Sizeof(vkWaylandSurfaceCreateInfoKHR{}), 40},
		{"VkMetalSurfaceCreateInfoEXT", unsafe.Sizeof(vkMetalSurfaceCreateInfoEXT{}), 32},
		{"texMetaGPU", unsafe.Sizeof(texMetaGPU{}), 32},
		{"blurParamsGPU", unsafe.Sizeof(blurParamsGPU{}), 80},
		{"VkSurfaceCapabilitiesKHR", unsafe.Sizeof(vkSurfaceCapabilitiesKHR{}), 52},
		{"VkSurfaceFormatKHR", unsafe.Sizeof(vkSurfaceFormatKHR{}), 8},
		{"VkSwapchainCreateInfoKHR", unsafe.Sizeof(vkSwapchainCreateInfoKHR{}), 104},
		{"VkDebugUtilsMessengerCreateInfoEXT", unsafe.Sizeof(vkDebugUtilsMessengerCreateInfoEXT{}), 48},
		{"VkDebugUtilsMessengerCallbackDataEXT", unsafe.Sizeof(vkDebugUtilsMessengerCallbackDataEXT{}), 96},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s sizeof = %d, want %d", c.name, c.got, c.want)
		}
	}

	var p vkPhysicalDeviceProperties
	if off := unsafe.Offsetof(p.Limits); off != 296 {
		t.Errorf("VkPhysicalDeviceProperties.limits offset = %d, want 296", off)
	}
	if off := unsafe.Offsetof(p.SparseProperties); off != 800 {
		t.Errorf("VkPhysicalDeviceProperties.sparseProperties offset = %d, want 800", off)
	}
	if off := unsafe.Offsetof(p.Limits.MaxPerStageDescriptorSampledImages); off != 80 {
		t.Errorf("VkPhysicalDeviceLimits.maxPerStageDescriptorSampledImages offset = %d, want 80", off)
	}
	if off := unsafe.Offsetof(p.Limits.MinStorageBufferOffsetAlignment); off != 328 {
		t.Errorf("VkPhysicalDeviceLimits.minStorageBufferOffsetAlignment offset = %d, want 328", off)
	}
	var m vkPhysicalDeviceMemoryProperties
	if off := unsafe.Offsetof(m.MemoryTypes); off != 4 {
		t.Errorf("VkPhysicalDeviceMemoryProperties.memoryTypes offset = %d, want 4", off)
	}
	if off := unsafe.Offsetof(m.MemoryHeaps); off != 264 {
		t.Errorf("VkPhysicalDeviceMemoryProperties.memoryHeaps offset = %d, want 264", off)
	}
	var feats vkPhysicalDeviceFeatures
	if off := unsafe.Offsetof(feats.DualSrcBlend); off != 28 {
		t.Errorf("VkPhysicalDeviceFeatures.dualSrcBlend offset = %d, want 28", off)
	}
	if off := unsafe.Offsetof(feats.B) + 2*4; off != 40 {
		t.Errorf("VkPhysicalDeviceFeatures.drawIndirectFirstInstance offset = %d, want 40", off)
	}
}

func TestEmbeddedSPIRVIntegrity(t *testing.T) {
	raw, err := embeddedShaders.ReadFile("shaders.sha256")
	if err != nil {
		t.Fatalf("read shaders.sha256: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			t.Fatalf("malformed sha256 line: %q", line)
		}
		wantHex, file := parts[0], parts[1]
		if seen[file] {
			t.Fatalf("duplicate sha256 entry for %s", file)
		}
		seen[file] = true
		spv, err := embeddedShaders.ReadFile("shaders/" + file)
		if err != nil {
			t.Fatalf("read embedded %s: %v", file, err)
		}
		if len(spv) < 20 || len(spv)%4 != 0 {
			t.Fatalf("%s invalid SPIR-V length %d", file, len(spv))
		}
		magic := *(*uint32)(unsafe.Pointer(&spv[0]))
		if magic != 0x07230203 {
			t.Fatalf("%s invalid SPIR-V magic %#x", file, magic)
		}
		sum := sha256.Sum256(spv)
		if gotHex := hex.EncodeToString(sum[:]); gotHex != wantHex {
			t.Fatalf("%s sha256 mismatch: got %s want %s", file, gotHex, wantHex)
		}
	}
	entries, err := fs.ReadDir(embeddedShaders, "shaders")
	if err != nil {
		t.Fatalf("read embedded shaders dir: %v", err)
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".spv") && !seen[ent.Name()] {
			t.Fatalf("embedded %s missing from shaders.sha256", ent.Name())
		}
	}
}

func TestVulkanLoaderAndInstanceEnumeration(t *testing.T) {
	if err := loadVulkanLoader(); err != nil {
		t.Skipf("Vulkan loader unavailable: %v", err)
	}

	var extCount uint32
	if res := vkCall3(fnEnumerateInstanceExtensionProps, 0, uintptr(unsafe.Pointer(&extCount)), 0); res != vkSuccess {
		t.Fatalf("vkEnumerateInstanceExtensionProperties count failed: %d", res)
	}
	exts := make([]vkExtensionProperties, extCount)
	if extCount > 0 {
		if res := vkCall3(fnEnumerateInstanceExtensionProps, 0, uintptr(unsafe.Pointer(&extCount)), uintptr(unsafe.Pointer(&exts[0]))); res != vkSuccess {
			t.Fatalf("vkEnumerateInstanceExtensionProperties failed: %d", res)
		}
	}

	hasPortability := false
	hasDebugUtils := false
	for i := range exts {
		name := goString(exts[i].ExtensionName[:])
		if name == "VK_KHR_portability_enumeration" {
			hasPortability = true
		}
		if name == "VK_EXT_debug_utils" {
			hasDebugUtils = true
		}
	}

	var layerCount uint32
	_ = vkCall2(fnEnumerateInstanceLayerProps, uintptr(unsafe.Pointer(&layerCount)), 0)
	layers := make([]vkLayerProperties, layerCount)
	if layerCount > 0 {
		_ = vkCall2(fnEnumerateInstanceLayerProps, uintptr(unsafe.Pointer(&layerCount)), uintptr(unsafe.Pointer(&layers[0])))
	}
	hasValidation := false
	for i := range layers {
		if goString(layers[i].LayerName[:]) == "VK_LAYER_KHRONOS_validation" {
			hasValidation = true
		}
	}

	var keepC [][]byte
	var extPtrs []*byte
	addExt := func(s string) {
		b := cstr(s)
		keepC = append(keepC, b)
		extPtrs = append(extPtrs, &b[0])
	}
	if hasPortability {
		addExt(vkKHRPortabilityEnumerationExt)
	}
	if hasDebugUtils {
		addExt(vkEXTDebugUtilsExt)
	}
	var layerPtrs []*byte
	if hasValidation {
		b := cstr(vkValidationLayerName)
		keepC = append(keepC, b)
		layerPtrs = append(layerPtrs, &b[0])
	}

	appName := cstr("etch-vulkan-test")
	engName := cstr("etch")
	appInfo := vkApplicationInfo{vkStructureTypeApplicationInfo, 0, uint64(uintptr(unsafe.Pointer(&appName[0]))), 0, uint64(uintptr(unsafe.Pointer(&engName[0]))), u64(0, vkAPIVersion1_2)}
	ci := vkInstanceCreateInfo{vkStructureTypeInstanceCreateInfo, 0, 0, uint64(uintptr(unsafe.Pointer(&appInfo))), uint64(len(layerPtrs)), 0, uint64(len(extPtrs))}
	if hasPortability {
		ci[2] |= vkInstanceCreateEnumeratePortabilityBitKHR
	}
	if len(layerPtrs) > 0 {
		ci[5] = uint64(uintptr(unsafe.Pointer(&layerPtrs[0])))
	}
	if len(extPtrs) > 0 {
		ci[7] = uint64(uintptr(unsafe.Pointer(&extPtrs[0])))
	}

	var inst vkInstance
	res := vkCall3(fnCreateInstance, uintptr(unsafe.Pointer(&ci)), 0, uintptr(unsafe.Pointer(&inst)))
	runtime.KeepAlive(ci)
	runtime.KeepAlive(appInfo)
	runtime.KeepAlive(appName)
	runtime.KeepAlive(engName)
	runtime.KeepAlive(layerPtrs)
	runtime.KeepAlive(extPtrs)
	runtime.KeepAlive(keepC)
	const vkErrorIncompatibleDriver vkResult = -9
	if res == vkErrorIncompatibleDriver {
		t.Skipf("vulkan unavailable: vkCreateInstance returned VK_ERROR_INCOMPATIBLE_DRIVER (%d)", res)
	}
	if res != vkSuccess || inst == 0 {
		t.Fatalf("vkCreateInstance failed: res=%d inst=%#x extCount=%d hasPortability=%v flags=%#x exts=%d", res, inst, extCount, hasPortability, ci[2], len(extPtrs))
	}
	ip := resolveInstanceProcs(inst)
	defer vkCall2(ip.destroyInstance, inst, 0)

	var pdCount uint32
	if res := vkCall3(ip.enumeratePhysicalDevices, inst, uintptr(unsafe.Pointer(&pdCount)), 0); res != vkSuccess || pdCount == 0 {
		t.Fatalf("vkEnumeratePhysicalDevices count failed: res=%d count=%d", res, pdCount)
	}
	pds := make([]vkPhysicalDevice, pdCount)
	if res := vkCall3(ip.enumeratePhysicalDevices, inst, uintptr(unsafe.Pointer(&pdCount)), uintptr(unsafe.Pointer(&pds[0]))); res != vkSuccess {
		t.Fatalf("vkEnumeratePhysicalDevices failed: %d", res)
	}
	var props vkPhysicalDeviceProperties
	vkCall2(ip.getPhysicalDeviceProperties, pds[0], uintptr(unsafe.Pointer(&props)))
	devName := goString(props.DeviceName[:])
	if devName == "" {
		t.Fatalf("empty physical device name")
	}
	t.Logf("Vulkan device=%q portability=%v validation=%v debugUtils=%v maxTex2D=%d",
		devName, hasPortability, hasValidation, hasDebugUtils, props.Limits.MaxImageDimension2D)
}
