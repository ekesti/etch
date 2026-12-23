//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	c0rt "ekesti.dev/c0/rt"
	"ekesti.dev/etch/internal/gfx/gpu"
	"github.com/ebitengine/purego"
)

var (
	loaderOnce                                                                                                     sync.Once
	loaderErr                                                                                                      error
	vulkanLib, symVkGetInstanceProcAddr, symVkGetDeviceProcAddr                                                    uintptr
	fnEnumerateInstanceVersion, fnEnumerateInstanceExtensionProps, fnEnumerateInstanceLayerProps, fnCreateInstance uintptr
)

func loadVulkanLoader() error {
	loaderOnce.Do(func() {
		cands := []string{"libvulkan.so.1", "libvulkan.so"}
		if runtime.GOOS == "darwin" {
			cands = []string{"libvulkan.1.dylib", "libvulkan.dylib", "libMoltenVK.dylib", "/opt/homebrew/lib/libvulkan.1.dylib", "/usr/local/lib/libvulkan.1.dylib"}
		}
		if sdk := os.Getenv("VULKAN_SDK"); sdk != "" {
			cands = append([]string{filepath.Join(sdk, "lib", map[bool]string{true: "libvulkan.1.dylib", false: "libvulkan.so.1"}[runtime.GOOS == "darwin"])}, cands...)
		}
		if envLib := os.Getenv("VULKAN_LIB"); envLib != "" {
			cands = append([]string{envLib}, cands...)
		}
		var lastErr error
		for _, p := range cands {
			if lib, err := purego.Dlopen(p, purego.RTLD_NOW|purego.RTLD_LOCAL); err == nil {
				vulkanLib = lib
				break
			} else {
				lastErr = err
			}
		}
		if vulkanLib == 0 {
			loaderErr = fmt.Errorf("vulkan: dlopen failed: %v", lastErr)
			return
		}
		var err error
		if symVkGetInstanceProcAddr, err = purego.Dlsym(vulkanLib, "vkGetInstanceProcAddr"); err != nil || symVkGetInstanceProcAddr == 0 {
			loaderErr = fmt.Errorf("vulkan: missing vkGetInstanceProcAddr: %v", err)
			return
		}
		symVkGetDeviceProcAddr, _ = purego.Dlsym(vulkanLib, "vkGetDeviceProcAddr")
		fnEnumerateInstanceVersion, fnEnumerateInstanceExtensionProps, fnEnumerateInstanceLayerProps, fnCreateInstance = instanceProc(0, "vkEnumerateInstanceVersion\x00"), instanceProc(0, "vkEnumerateInstanceExtensionProperties\x00"), instanceProc(0, "vkEnumerateInstanceLayerProperties\x00"), instanceProc(0, "vkCreateInstance\x00")
		if fnCreateInstance == 0 {
			loaderErr = fmt.Errorf("vulkan: vkCreateInstance unavailable")
		}
	})
	return loaderErr
}

func getProc(fn, handle uintptr, name string) uintptr {
	if fn == 0 {
		return 0
	}
	b := cstr(name)
	r := c0rt.GP2(fn, handle, uintptr(unsafe.Pointer(&b[0])))
	runtime.KeepAlive(b)
	return r
}
func instanceProc(inst vkInstance, name string) uintptr {
	return getProc(symVkGetInstanceProcAddr, uintptr(inst), name)
}
func deviceProc(dev vkDevice, inst vkInstance, name string) uintptr {
	if dev != 0 {
		if r := getProc(symVkGetDeviceProcAddr, uintptr(dev), name); r != 0 {
			return r
		}
	}
	return instanceProc(inst, name)
}

func cstr(s string) []byte {
	n := len(s)
	if !strings.HasSuffix(s, "\x00") {
		n++
	}
	b := make([]byte, n)
	copy(b, s)
	return b
}
func goString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
func goStringPtr(p *byte) string {
	if p == nil {
		return ""
	}
	return goString(unsafe.Slice(p, 1024))
}

func vkCall1NoPtr(fn, a0 uintptr) vkResult     { return vkResult(int32(c0rt.ReenterGP1(fn, a0))) }
func vkCall2NoPtr(fn, a0, a1 uintptr) vkResult { return vkResult(int32(c0rt.ReenterGP2(fn, a0, a1))) }
func vkCall3NoPtr(fn, a0, a1, a2 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP3(fn, a0, a1, a2)))
}
func vkCall5NoPtr(fn, a0, a1, a2, a3, a4 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP5(fn, a0, a1, a2, a3, a4)))
}

//go:uintptrescapes
func vkCall1(fn, a0 uintptr) vkResult { return vkResult(int32(c0rt.ReenterGP1(fn, a0))) }

//go:uintptrescapes
func vkCall2(fn, a0, a1 uintptr) vkResult { return vkResult(int32(c0rt.ReenterGP2(fn, a0, a1))) }

//go:uintptrescapes
func vkCall3(fn, a0, a1, a2 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP3(fn, a0, a1, a2)))
}

//go:uintptrescapes
func vkCall4(fn, a0, a1, a2, a3 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP4(fn, a0, a1, a2, a3)))
}

//go:uintptrescapes
func vkCall5(fn, a0, a1, a2, a3, a4 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP5(fn, a0, a1, a2, a3, a4)))
}

//go:uintptrescapes
func vkCall6(fn, a0, a1, a2, a3, a4, a5 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP6(fn, a0, a1, a2, a3, a4, a5)))
}

//go:uintptrescapes
func vkCall7(fn, a0, a1, a2, a3, a4, a5, a6 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP7(fn, a0, a1, a2, a3, a4, a5, a6)))
}

//go:uintptrescapes
func vkCall8(fn, a0, a1, a2, a3, a4, a5, a6, a7 uintptr) vkResult {
	return vkResult(int32(c0rt.ReenterGP8(fn, a0, a1, a2, a3, a4, a5, a6, a7)))
}

func vkErr(op string, res vkResult) error {
	if res >= 0 {
		return nil
	}
	if res == vkErrorDeviceLost {
		return fmt.Errorf("vulkan: %s failed (VkResult=%d): %w", op, res, gpu.ErrDeviceLost)
	}
	return fmt.Errorf("vulkan: %s failed (VkResult=%d)", op, res)
}

type instanceProcs struct {
	destroyInstance, enumeratePhysicalDevices, getPhysicalDeviceProperties, getPhysicalDeviceProperties2, getPhysicalDeviceFeatures, getPhysicalDeviceFeatures2 uintptr
	getPhysicalDeviceMemProperties, getPhysicalDeviceQueueFamilies, enumerateDeviceExtensionProps, createDevice                                                 uintptr
	createDebugUtilsMessengerEXT, destroyDebugUtilsMessengerEXT, destroySurfaceKHR                                                                              uintptr
	getPhysicalDeviceSurfaceSupport, getPhysicalDeviceSurfaceCaps, getPhysicalDeviceSurfaceFormats, getPhysicalDeviceSurfaceModes                               uintptr
	createXlibSurfaceKHR, createWaylandSurfaceKHR, createMetalSurfaceEXT                                                                                        uintptr
}

func resolveInstanceProcs(inst vkInstance) instanceProcs {
	p := func(n string) uintptr { return instanceProc(inst, n) }
	gp2 := p("vkGetPhysicalDeviceProperties2\x00")
	if gp2 == 0 {
		gp2 = p("vkGetPhysicalDeviceProperties2KHR\x00")
	}
	gf2 := p("vkGetPhysicalDeviceFeatures2\x00")
	if gf2 == 0 {
		gf2 = p("vkGetPhysicalDeviceFeatures2KHR\x00")
	}
	return instanceProcs{
		p("vkDestroyInstance\x00"), p("vkEnumeratePhysicalDevices\x00"), p("vkGetPhysicalDeviceProperties\x00"), gp2, p("vkGetPhysicalDeviceFeatures\x00"), gf2,
		p("vkGetPhysicalDeviceMemoryProperties\x00"), p("vkGetPhysicalDeviceQueueFamilyProperties\x00"), p("vkEnumerateDeviceExtensionProperties\x00"), p("vkCreateDevice\x00"),
		p("vkCreateDebugUtilsMessengerEXT\x00"), p("vkDestroyDebugUtilsMessengerEXT\x00"), p("vkDestroySurfaceKHR\x00"),
		p("vkGetPhysicalDeviceSurfaceSupportKHR\x00"), p("vkGetPhysicalDeviceSurfaceCapabilitiesKHR\x00"), p("vkGetPhysicalDeviceSurfaceFormatsKHR\x00"), p("vkGetPhysicalDeviceSurfacePresentModesKHR\x00"),
		p("vkCreateXlibSurfaceKHR\x00"), p("vkCreateWaylandSurfaceKHR\x00"), p("vkCreateMetalSurfaceEXT\x00"),
	}
}

type deviceProcs struct {
	destroyDevice, deviceWaitIdle, queueWaitIdle, getDeviceQueue, queueSubmit2                                              uintptr
	createCommandPool, destroyCommandPool, resetCommandPool, allocateCommandBuffers                                         uintptr
	beginCommandBuffer, endCommandBuffer                                                                                    uintptr
	createBuffer, destroyBuffer, getBufferMemoryReqs, bindBufferMemory                                                      uintptr
	createImage, destroyImage, getImageMemoryReqs, getImageMemoryReqs2, bindImageMemory                                     uintptr
	allocateMemory, freeMemory, mapMemory, unmapMemory, getMemoryFdPropertiesKHR                                            uintptr
	createImageView, destroyImageView, createSampler, destroySampler                                                        uintptr
	createShaderModule, destroyShaderModule, createPipelineCache, destroyPipelineCache, getPipelineCacheData                uintptr
	createDescriptorSetLayout, destroyDescriptorSetLayout, createDescriptorPool, destroyDescriptorPool                      uintptr
	allocateDescriptorSets, updateDescriptorSets, createPipelineLayout, destroyPipelineLayout                               uintptr
	createGraphicsPipelines, createComputePipelines, destroyPipeline                                                        uintptr
	createSemaphore, destroySemaphore, waitSemaphores, getSemaphoreCounterValue                                             uintptr
	createFence, destroyFence, getFenceStatus, waitForFences, resetFences                                                   uintptr
	cmdBeginRendering, cmdEndRendering, cmdBindPipeline, cmdSetViewport, cmdSetScissor                                      uintptr
	cmdSetRenderingAttachmentLocations, cmdSetRenderingInputAttachmentIndices                                               uintptr
	cmdBindDescriptorSets, cmdPushConstants, cmdDraw, cmdDrawIndirect, cmdDispatch, cmdClearAttachments, cmdClearColorImage uintptr
	cmdPipelineBarrier2, cmdCopyBuffer, cmdCopyBufferToImage, cmdCopyImageToBuffer, cmdCopyImage                            uintptr
	createSwapchainKHR, destroySwapchainKHR, getSwapchainImagesKHR, acquireNextImageKHR, queuePresentKHR                    uintptr
}

func resolveDeviceProcs(dev vkDevice, inst vkInstance) deviceProcs {
	p := func(n string) uintptr { return deviceProc(dev, inst, n) }
	first := func(a, b string) uintptr {
		if x := p(a); x != 0 {
			return x
		}
		return p(b)
	}
	return deviceProcs{
		p("vkDestroyDevice\x00"), p("vkDeviceWaitIdle\x00"), p("vkQueueWaitIdle\x00"), p("vkGetDeviceQueue\x00"), first("vkQueueSubmit2\x00", "vkQueueSubmit2KHR\x00"),
		p("vkCreateCommandPool\x00"), p("vkDestroyCommandPool\x00"), p("vkResetCommandPool\x00"), p("vkAllocateCommandBuffers\x00"),
		p("vkBeginCommandBuffer\x00"), p("vkEndCommandBuffer\x00"),
		p("vkCreateBuffer\x00"), p("vkDestroyBuffer\x00"), p("vkGetBufferMemoryRequirements\x00"), p("vkBindBufferMemory\x00"),
		p("vkCreateImage\x00"), p("vkDestroyImage\x00"), p("vkGetImageMemoryRequirements\x00"), first("vkGetImageMemoryRequirements2\x00", "vkGetImageMemoryRequirements2KHR\x00"), p("vkBindImageMemory\x00"),
		p("vkAllocateMemory\x00"), p("vkFreeMemory\x00"), p("vkMapMemory\x00"), p("vkUnmapMemory\x00"), p("vkGetMemoryFdPropertiesKHR\x00"),
		p("vkCreateImageView\x00"), p("vkDestroyImageView\x00"), p("vkCreateSampler\x00"), p("vkDestroySampler\x00"),
		p("vkCreateShaderModule\x00"), p("vkDestroyShaderModule\x00"), p("vkCreatePipelineCache\x00"), p("vkDestroyPipelineCache\x00"), p("vkGetPipelineCacheData\x00"),
		p("vkCreateDescriptorSetLayout\x00"), p("vkDestroyDescriptorSetLayout\x00"), p("vkCreateDescriptorPool\x00"), p("vkDestroyDescriptorPool\x00"),
		p("vkAllocateDescriptorSets\x00"), p("vkUpdateDescriptorSets\x00"), p("vkCreatePipelineLayout\x00"), p("vkDestroyPipelineLayout\x00"),
		p("vkCreateGraphicsPipelines\x00"), p("vkCreateComputePipelines\x00"), p("vkDestroyPipeline\x00"),
		p("vkCreateSemaphore\x00"), p("vkDestroySemaphore\x00"), first("vkWaitSemaphores\x00", "vkWaitSemaphoresKHR\x00"), first("vkGetSemaphoreCounterValue\x00", "vkGetSemaphoreCounterValueKHR\x00"),
		p("vkCreateFence\x00"), p("vkDestroyFence\x00"), p("vkGetFenceStatus\x00"), p("vkWaitForFences\x00"), p("vkResetFences\x00"),
		first("vkCmdBeginRendering\x00", "vkCmdBeginRenderingKHR\x00"), first("vkCmdEndRendering\x00", "vkCmdEndRenderingKHR\x00"), p("vkCmdBindPipeline\x00"), p("vkCmdSetViewport\x00"), p("vkCmdSetScissor\x00"),
		first("vkCmdSetRenderingAttachmentLocationsKHR\x00", "vkCmdSetRenderingAttachmentLocations\x00"), first("vkCmdSetRenderingInputAttachmentIndicesKHR\x00", "vkCmdSetRenderingInputAttachmentIndices\x00"),
		p("vkCmdBindDescriptorSets\x00"), p("vkCmdPushConstants\x00"), p("vkCmdDraw\x00"), p("vkCmdDrawIndirect\x00"), p("vkCmdDispatch\x00"), p("vkCmdClearAttachments\x00"), p("vkCmdClearColorImage\x00"),
		first("vkCmdPipelineBarrier2\x00", "vkCmdPipelineBarrier2KHR\x00"), p("vkCmdCopyBuffer\x00"), p("vkCmdCopyBufferToImage\x00"), p("vkCmdCopyImageToBuffer\x00"), p("vkCmdCopyImage\x00"),
		p("vkCreateSwapchainKHR\x00"), p("vkDestroySwapchainKHR\x00"), p("vkGetSwapchainImagesKHR\x00"), p("vkAcquireNextImageKHR\x00"), p("vkQueuePresentKHR\x00"),
	}
}
