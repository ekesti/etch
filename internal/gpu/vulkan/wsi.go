//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"
)

var errSwapchainMinimized = errors.New("vulkan: swapchain minimized")

type (
	retiredSwapchain struct {
		swapchain      vkSwapchainKHR
		views          []vkImageView
		sems           []vkSemaphore
		presentFences  []vkFence
		retireVal      uint64
		needsQueueIdle bool
	}
	vkSwapchainState struct {
		surface, swapchain                                           vkSurfaceKHR
		presentQueue                                                 vkQueue
		presentQFamily                                               uint32
		gen                                                          uint64
		format, colorSpace, presentMode                              uint32
		width, height, fallbackMode                                  uint32
		canSample, canTransferSrc, canInputAttachment, surfaceProbed bool
		deferredAlloc, surfaceLost, presentFailed                    bool
		chosenFormat                                                 vkSurfaceFormatKHR
		supportedModes                                               uint8
		images                                                       []vkImage
		views                                                        []vkImageView
		layouts                                                      []uint32
		lastFrames                                                   []uint64
		renderDoneSems                                               []vkSemaphore
		presentFences                                                []vkFence
		fencePool                                                    []vkFence
		retired                                                      []retiredSwapchain
	}
)

const (
	// Wait at least maxInFlight+1 completed timeline submissions on the new swapchain
	// before destroying retired swapchain handles without calling vkDeviceWaitIdle.
	retiredSwapchainDrainLag = maxInFlight + 1
	maxRetiredSwapchains     = 16
	maxPresentFencePool      = 8
)

func (s *vkSwapchainState) recyclePresentFence(d *Device, f vkFence) {
	if f == 0 || d == nil || d.dev == 0 {
		return
	}
	if len(s.fencePool) < maxPresentFencePool {
		s.fencePool = append(s.fencePool, f)
		return
	}
	d.destroyHandles(d.dp.destroyFence, f)
}

func (s *vkSwapchainState) acquirePresentFence(d *Device) vkFence {
	if d == nil || d.dev == 0 {
		return 0
	}
	s.reapPresentFences(d)
	for len(s.fencePool) > 0 {
		n := len(s.fencePool) - 1
		f := s.fencePool[n]
		s.fencePool = s.fencePool[:n]
		if f == 0 {
			continue
		}
		if d.dp.resetFences != 0 {
			res := vkCall3(d.dp.resetFences, d.dev, 1, uintptr(unsafe.Pointer(&f)))
			runtime.KeepAlive(&f)
			if res == vkSuccess {
				return f
			}
		}
		d.destroyHandles(d.dp.destroyFence, f)
	}
	f, _ := d.createFence()
	return f
}

func (s *vkSwapchainState) reapPresentFences(d *Device) {
	if d == nil || d.dev == 0 || d.dp.getFenceStatus == 0 || len(s.presentFences) == 0 {
		return
	}
	kept := s.presentFences[:0]
	for _, f := range s.presentFences {
		if f == 0 {
			continue
		}
		res := vkCall2NoPtr(d.dp.getFenceStatus, d.dev, uintptr(f))
		if res == vkSuccess {
			s.recyclePresentFence(d, f)
		} else if res < 0 {
			d.destroyHandles(d.dp.destroyFence, f)
		} else {
			kept = append(kept, f)
		}
	}
	s.presentFences = kept
}

func (s *vkSwapchainState) reclaimRetired(d *Device, completedVal uint64, all bool) {
	if d == nil || d.dev == 0 || len(s.retired) == 0 {
		return
	}
	if all {
		d.waitIdle()
		for _, r := range s.retired {
			d.destroyHandles(d.dp.destroyFence, r.presentFences...)
			d.destroyHandles(d.dp.destroyImageView, r.views...)
			d.destroyHandles(d.dp.destroySemaphore, r.sems...)
			d.destroyHandles(d.dp.destroySwapchainKHR, r.swapchain)
		}
		s.retired = s.retired[:0]
		return
	}
	kept := s.retired[:0]
	didQueueIdle := false
	for i := range s.retired {
		r := &s.retired[i]
		if len(r.presentFences) > 0 && d.dp.getFenceStatus != 0 {
			keptF := r.presentFences[:0]
			for _, f := range r.presentFences {
				if f == 0 {
					continue
				}
				res := vkCall2NoPtr(d.dp.getFenceStatus, d.dev, uintptr(f))
				if res == vkSuccess {
					s.recyclePresentFence(d, f)
				} else if res < 0 {
					d.destroyHandles(d.dp.destroyFence, f)
				} else {
					keptF = append(keptF, f)
				}
			}
			r.presentFences = keptF
		}
		ready := false
		if len(r.presentFences) == 0 && completedVal >= r.retireVal+retiredSwapchainDrainLag {
			if r.needsQueueIdle && !didQueueIdle {
				presentQ := s.presentQueue
				if presentQ == 0 {
					presentQ = d.queue
				}
				if d.dp.queueWaitIdle != 0 && presentQ != 0 {
					d.queueMu.Lock()
					vkCall1(d.dp.queueWaitIdle, presentQ)
					d.queueMu.Unlock()
				} else {
					d.waitIdle()
				}
				didQueueIdle = true
			}
			ready = true
		}
		if ready {
			d.destroyHandles(d.dp.destroyFence, r.presentFences...)
			d.destroyHandles(d.dp.destroyImageView, r.views...)
			d.destroyHandles(d.dp.destroySemaphore, r.sems...)
			d.destroyHandles(d.dp.destroySwapchainKHR, r.swapchain)
		} else {
			kept = append(kept, *r)
		}
	}
	s.retired = kept
}

func (s *vkSwapchainState) destroySwapchain(d *Device) {
	if d == nil {
		return
	}
	if s.swapchain != 0 || len(s.renderDoneSems) > 0 || len(s.presentFences) > 0 || len(s.fencePool) > 0 || len(s.retired) > 0 {
		d.waitIdle()
	}
	s.reclaimRetired(d, 0, true)
	d.destroyHandles(d.dp.destroyFence, s.presentFences...)
	d.destroyHandles(d.dp.destroyFence, s.fencePool...)
	d.destroyHandles(d.dp.destroyImageView, s.views...)
	d.destroyHandles(d.dp.destroySemaphore, s.renderDoneSems...)
	d.destroyHandles(d.dp.destroySwapchainKHR, s.swapchain)
	s.swapchain, s.presentFailed = 0, false
	s.views, s.images, s.layouts, s.lastFrames, s.renderDoneSems, s.presentFences, s.fencePool = s.views[:0], s.images[:0], s.layouts[:0], s.lastFrames[:0], s.renderDoneSems[:0], s.presentFences[:0], s.fencePool[:0]
}

func (s *vkSwapchainState) destroyAll(d *Device) {
	s.destroySwapchain(d)
	s.surfaceProbed, s.surfaceLost, s.chosenFormat, s.supportedModes, s.fallbackMode, s.presentMode = false, false, vkSurfaceFormatKHR{}, 0, 0, 0
	s.presentQFamily, s.presentQueue = 0, 0
	if s.surface != 0 && d != nil && d.ip.destroySurfaceKHR != 0 {
		vkCall3(d.ip.destroySurfaceKHR, d.inst, uintptr(s.surface), 0)
		s.surface = 0
	}
}

func selectPresentMode(mask uint8, fallback uint32, uncapped, paced bool) uint32 {
	if uncapped && mask&(1<<vkPresentModeImmediateKHR) != 0 {
		return vkPresentModeImmediateKHR
	}
	if (uncapped || paced) && mask&(1<<vkPresentModeMailboxKHR) != 0 {
		return vkPresentModeMailboxKHR
	}
	if mask&(1<<vkPresentModeFIFOKHR) != 0 {
		return vkPresentModeFIFOKHR
	}
	return fallback
}

func (s *vkSwapchainState) probeSurface(d *Device) error {
	if s.surfaceProbed {
		return nil
	}
	var surfaceErr error
	canPresent := func(idx uint32) bool {
		var sup vkBool32
		res := vkCall4(d.ip.getPhysicalDeviceSurfaceSupport, d.pd, uintptr(idx), uintptr(s.surface), uintptr(unsafe.Pointer(&sup)))
		if res == vkErrorSurfaceLostKHR {
			s.surfaceLost = true
			surfaceErr = d.vkErr("vkGetPhysicalDeviceSurfaceSupportKHR", res)
			return false
		}
		return res == vkSuccess && sup != 0
	}
	presentIdx, ok := selectPresentQueueFamily(d.queueFamilies, d.qFamily, canPresent, d.hasCreatedQueue)
	if surfaceErr != nil {
		return surfaceErr
	}
	if !ok {
		return fmt.Errorf("vulkan: no queue family supports present on surface")
	}
	s.presentQFamily = presentIdx
	if q := d.createdQueues[presentIdx]; q != 0 {
		s.presentQueue = q
	} else {
		s.presentQueue = d.queue
	}
	fmts, res := vkEnum[vkSurfaceFormatKHR](d.ip.getPhysicalDeviceSurfaceFormats, 4, d.pd, uintptr(s.surface))
	if res == vkErrorSurfaceLostKHR {
		s.surfaceLost = true
		return d.vkErr("vkGetPhysicalDeviceSurfaceFormatsKHR", res)
	}
	if res < 0 || len(fmts) == 0 {
		return fmt.Errorf("vulkan: surface format probe failed (res=%d)", res)
	}
	chosen := fmts[0]
	for _, f := range fmts {
		if f.ColorSpace == vkColorSpaceSRGBNonlinearKHR && f.Format == vkFormatB8G8R8A8Unorm {
			chosen = f
			break
		}
		if f.ColorSpace == vkColorSpaceSRGBNonlinearKHR && f.Format == vkFormatR8G8B8A8Unorm {
			chosen = f
		}
	}
	modes, modeRes := vkEnum[uint32](d.ip.getPhysicalDeviceSurfaceModes, 4, d.pd, uintptr(s.surface))
	if modeRes == vkErrorSurfaceLostKHR {
		s.surfaceLost = true
		return d.vkErr("vkGetPhysicalDeviceSurfacePresentModesKHR", modeRes)
	}
	var mask uint8
	fb := uint32(vkPresentModeFIFOKHR)
	if len(modes) > 0 {
		fb = modes[0]
		for _, m := range modes {
			if m <= vkPresentModeFIFOKHR {
				mask |= 1 << m
			}
		}
	}
	var caps vkSurfaceCapabilitiesKHR
	capsRes := vkCall3(d.ip.getPhysicalDeviceSurfaceCaps, d.pd, uintptr(s.surface), uintptr(unsafe.Pointer(&caps)))
	if capsRes == vkErrorSurfaceLostKHR {
		s.surfaceLost = true
		return d.vkErr("vkGetPhysicalDeviceSurfaceCapabilitiesKHR", capsRes)
	}
	if capsRes != vkSuccess {
		return d.vkErr("vkGetPhysicalDeviceSurfaceCapabilitiesKHR", capsRes)
	}
	u := caps.SupportedUsageFlags
	s.canSample = u&vkImageUsageSampledBit != 0
	s.canTransferSrc = u&vkImageUsageTransferSrcBit != 0
	s.canInputAttachment = d.hasLazilyAllocated && d.hasLocalRead && u&vkImageUsageInputAttachmentBit != 0
	s.chosenFormat, s.supportedModes, s.fallbackMode, s.surfaceProbed = chosen, mask, fb, true
	return nil
}

func resolveSwapchainExtent(caps vkSurfaceCapabilitiesKHR, width, height uint32) (vkExtent2D, bool) {
	if caps.MaxImageExtent.Width == 0 || caps.MaxImageExtent.Height == 0 {
		return vkExtent2D{}, false
	}
	if caps.CurrentExtent.Width != ^uint32(0) {
		return caps.CurrentExtent, caps.CurrentExtent.Width > 0 && caps.CurrentExtent.Height > 0
	}
	ext := vkExtent2D{max(min(max(width, 1), caps.MaxImageExtent.Width), caps.MinImageExtent.Width), max(min(max(height, 1), caps.MaxImageExtent.Height), caps.MinImageExtent.Height)}
	return ext, ext.Width > 0 && ext.Height > 0
}

func selectCompositeAlpha(supported uint32, opaque bool) uint32 {
	if !opaque {
		if supported&vkCompositeAlphaPreMultipliedBitKHR != 0 {
			return vkCompositeAlphaPreMultipliedBitKHR
		}
		if supported&vkCompositeAlphaInheritBitKHR != 0 {
			return vkCompositeAlphaInheritBitKHR
		}
		if supported&vkCompositeAlphaOpaqueBitKHR != 0 {
			return vkCompositeAlphaOpaqueBitKHR
		}
	} else {
		if supported&vkCompositeAlphaOpaqueBitKHR != 0 {
			return vkCompositeAlphaOpaqueBitKHR
		}
		if supported&vkCompositeAlphaPreMultipliedBitKHR != 0 {
			return vkCompositeAlphaPreMultipliedBitKHR
		}
		if supported&vkCompositeAlphaInheritBitKHR != 0 {
			return vkCompositeAlphaInheritBitKHR
		}
	}
	if supported != 0 {
		return supported & -supported
	}
	return vkCompositeAlphaOpaqueBitKHR
}

func (s *vkSwapchainState) initOrRebuild(d *Device, width, height uint32, opaque, paced bool, retireVal uint64) error {
	if s.surface == 0 || !d.hasSwapchain || d.dp.createSwapchainKHR == 0 {
		return fmt.Errorf("vulkan: swapchain unavailable")
	}
	if err := s.probeSurface(d); err != nil {
		return err
	}
	var caps vkSurfaceCapabilitiesKHR
	if res := vkCall3(d.ip.getPhysicalDeviceSurfaceCaps, d.pd, uintptr(s.surface), uintptr(unsafe.Pointer(&caps))); res != vkSuccess {
		if res == vkErrorSurfaceLostKHR {
			s.surfaceLost = true
		}
		return d.vkErr("vkGetPhysicalDeviceSurfaceCapabilitiesKHR", res)
	}
	ext, ok := resolveSwapchainExtent(caps, width, height)
	if !ok {
		// Minimized / 0x0 surface: keep existing swapchain untouched and signal caller
		// to return gpu.ErrFrameSkipped without clearing swapDirty or clobbering size (VK-03).
		return errSwapchainMinimized
	}
	chosen, pm := s.chosenFormat, selectPresentMode(s.supportedModes, s.fallbackMode, os.Getenv("ETCH_UNCAPPED") == "1", paced)
	minImg := max(caps.MinImageCount, maxInFlight)
	if caps.MaxImageCount > 0 {
		minImg = min(minImg, caps.MaxImageCount)
	}
	// Only request INPUT_ATTACHMENT when TBDR local_read is actually enabled; on IMR GPUs
	// (e.g. AMD RADV) setting INPUT_ATTACHMENT on the main color target disables DCC compression.
	wantUsage := uint32(vkImageUsageSampledBit | vkImageUsageTransferSrcBit | vkImageUsageTransferDstBit)
	if d.hasLazilyAllocated && d.hasLocalRead {
		wantUsage |= vkImageUsageInputAttachmentBit
	}
	usage := uint32(vkImageUsageColorAttachmentBit) | (caps.SupportedUsageFlags & wantUsage)
	compAlpha := selectCompositeAlpha(caps.SupportedCompositeAlpha, opaque)
	s.reapPresentFences(d)
	oldSC := s.swapchain
	oldViews := append([]vkImageView(nil), s.views...)
	oldSems := append([]vkSemaphore(nil), s.renderDoneSems...)
	oldFences := append([]vkFence(nil), s.presentFences...)
	needsIdle := s.presentFailed || (!d.hasSwapchainMaint1 && len(oldSems) > 0)
	s.swapchain, s.presentFailed = 0, false
	s.images, s.views, s.layouts, s.lastFrames, s.renderDoneSems, s.presentFences = s.images[:0], s.views[:0], s.layouts[:0], s.lastFrames[:0], s.renderDoneSems[:0], s.presentFences[:0]
	var scFlags uint32
	deferred := d.hasSwapchainMaint1
	if deferred {
		scFlags = vkSwapchainCreateDeferredMemoryAllocationBitEXT
	}
	sharingMode := uint32(vkSharingModeExclusive)
	var qFams [2]uint32
	var qFamCount uint32
	var qFamPtr uint64
	if s.presentQFamily != d.qFamily {
		sharingMode = vkSharingModeConcurrent
		qFams = [2]uint32{d.qFamily, s.presentQFamily}
		qFamCount = 2
		qFamPtr = uint64(uintptr(unsafe.Pointer(&qFams[0])))
	}
	sci := vkSwapchainCreateInfoKHR{vkStructureTypeSwapchainCreateInfoKHR, 0, uint64(scFlags), s.surface, u64(minImg, chosen.Format), u64(chosen.ColorSpace, ext.Width), u64(ext.Height, 1), u64(usage, sharingMode), uint64(qFamCount), qFamPtr, u64(caps.CurrentTransform, compAlpha), u64(pm, vkTrue), oldSC}
	var newSC vkSwapchainKHR
	res := vkCall4(d.dp.createSwapchainKHR, d.dev, uintptr(unsafe.Pointer(&sci)), 0, uintptr(unsafe.Pointer(&newSC)))
	runtime.KeepAlive(&qFams)
	if oldSC != 0 {
		// Defer destruction of oldSwapchain + views + semaphores until both graphics
		// timeline completion and presentation-engine completion (fences or queue idle).
		s.retired = append(s.retired, retiredSwapchain{
			swapchain:      oldSC,
			views:          oldViews,
			sems:           oldSems,
			presentFences:  oldFences,
			retireVal:      retireVal,
			needsQueueIdle: needsIdle,
		})
		if len(s.retired) >= maxRetiredSwapchains || res != vkSuccess || newSC == 0 {
			s.reclaimRetired(d, 0, true)
		}
	}
	if res != vkSuccess || newSC == 0 {
		if res == vkErrorSurfaceLostKHR {
			s.surfaceLost = true
		}
		return d.vkErr("vkCreateSwapchainKHR", res)
	}
	imgs, res := vkEnum[vkImage](d.dp.getSwapchainImagesKHR, 4, d.dev, uintptr(newSC))
	if res < 0 || len(imgs) == 0 {
		d.destroyHandles(d.dp.destroySwapchainKHR, newSC)
		return d.vkErr("vkGetSwapchainImagesKHR", res)
	}
	views := make([]vkImageView, len(imgs))
	sems := make([]vkSemaphore, len(imgs))
	cleanupNew := func() {
		d.destroyHandles(d.dp.destroyImageView, views...)
		d.destroyHandles(d.dp.destroySemaphore, sems...)
		d.destroyHandles(d.dp.destroySwapchainKHR, newSC)
	}
	sCI := vkSemaphoreCreateInfo{vkStructureTypeSemaphoreCreateInfo}
	for i, img := range imgs {
		if !deferred {
			var ok bool
			if views[i], ok = d.newImageView(img, chosen.Format, vkImageAspectColorBit); !ok {
				cleanupNew()
				return fmt.Errorf("vulkan: vkCreateImageView(swapchain) failed")
			}
		}
		if err := d.vkErr("vkCreateSemaphore(renderDone)", vkCall4(d.dp.createSemaphore, d.dev, uintptr(unsafe.Pointer(&sCI)), 0, uintptr(unsafe.Pointer(&sems[i])))); err != nil {
			cleanupNew()
			return err
		}
	}
	s.surfaceLost = false
	s.swapchain, s.format, s.colorSpace, s.presentMode, s.width, s.height = newSC, chosen.Format, chosen.ColorSpace, pm, ext.Width, ext.Height
	s.canSample, s.canTransferSrc, s.canInputAttachment, s.deferredAlloc = usage&vkImageUsageSampledBit != 0, usage&vkImageUsageTransferSrcBit != 0, usage&vkImageUsageInputAttachmentBit != 0, deferred
	s.images, s.views, s.layouts, s.lastFrames, s.renderDoneSems = imgs, views, make([]uint32, len(imgs)), make([]uint64, len(imgs)), sems
	s.gen++
	return nil
}

// ensureImageView lazily creates the swapchain image view after vkAcquireNextImageKHR
// has bound memory for imgIdx (required by VK_SWAPCHAIN_CREATE_DEFERRED_MEMORY_ALLOCATION_BIT_EXT).
func (s *vkSwapchainState) ensureImageView(d *Device, imgIdx uint32) (vkImageView, error) {
	if int(imgIdx) >= len(s.views) || int(imgIdx) >= len(s.images) {
		return 0, fmt.Errorf("vulkan: swapchain image index %d out of range", imgIdx)
	}
	if s.views[imgIdx] != 0 {
		return s.views[imgIdx], nil
	}
	v, ok := d.newImageView(s.images[imgIdx], s.format, vkImageAspectColorBit)
	if !ok {
		return 0, fmt.Errorf("vulkan: vkCreateImageView(swapchain[%d]) failed", imgIdx)
	}
	s.views[imgIdx] = v
	return v, nil
}
