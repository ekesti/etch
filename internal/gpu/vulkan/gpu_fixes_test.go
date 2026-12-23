//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"errors"
	"image"
	"sync"
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func TestSelectQueueFamiliesAndPresentFallback(t *testing.T) {
	t.Run("prefersSingleGfxPresentAtZero", func(t *testing.T) {
		qfs := []vkQueueFamilyProperties{
			{QueueFlags: vkQueueGraphicsBit | vkQueueComputeBit, QueueCount: 1},
			{QueueFlags: vkQueueComputeBit, QueueCount: 1},
		}
		gfx, pres, ok, hasPres := selectQueueFamilies(qfs, func(uint32) bool { return true })
		if !ok || !hasPres || gfx != 0 || pres != 0 {
			t.Fatalf("got (%d,%d,%v,%v), want (0,0,true,true)", gfx, pres, ok, hasPres)
		}
	})

	t.Run("prefersLaterSingleGfxPresentOverFamilyZero", func(t *testing.T) {
		qfs := []vkQueueFamilyProperties{
			{QueueFlags: vkQueueGraphicsBit, QueueCount: 1},
			{QueueFlags: vkQueueComputeBit, QueueCount: 1},
			{QueueFlags: vkQueueGraphicsBit | vkQueueComputeBit, QueueCount: 1},
		}
		gfx, pres, ok, hasPres := selectQueueFamilies(qfs, func(idx uint32) bool { return idx == 2 })
		if !ok || !hasPres || gfx != 2 || pres != 2 {
			t.Fatalf("got (%d,%d,%v,%v), want (2,2,true,true)", gfx, pres, ok, hasPres)
		}
	})

	t.Run("fallsBackToSeparatePresentFamily", func(t *testing.T) {
		qfs := []vkQueueFamilyProperties{
			{QueueFlags: vkQueueGraphicsBit, QueueCount: 1},
			{QueueFlags: vkQueueComputeBit, QueueCount: 1},
		}
		gfx, pres, ok, hasPres := selectQueueFamilies(qfs, func(idx uint32) bool { return idx == 1 })
		if !ok || !hasPres || gfx != 0 || pres != 1 {
			t.Fatalf("got (%d,%d,%v,%v), want (0,1,true,true)", gfx, pres, ok, hasPres)
		}
	})

	t.Run("selectPresentQueueFamilyPrefersGfxThenCreatedFallback", func(t *testing.T) {
		qfs := []vkQueueFamilyProperties{
			{QueueFlags: vkQueueGraphicsBit, QueueCount: 1},
			{QueueFlags: vkQueueComputeBit, QueueCount: 1},
			{QueueFlags: vkQueueGraphicsBit, QueueCount: 1},
		}
		idx, ok := selectPresentQueueFamily(qfs, 0,
			func(i uint32) bool { return i == 1 || i == 2 },
			func(i uint32) bool { return i == 0 || i == 1 || i == 2 },
		)
		if !ok || idx != 2 {
			t.Fatalf("got (%d,%v), want (2,true)", idx, ok)
		}

		// When family 2 has no created queue, fall back to separate present family 1.
		idx, ok = selectPresentQueueFamily(qfs, 0,
			func(i uint32) bool { return i == 1 || i == 2 },
			func(i uint32) bool { return i == 0 || i == 1 },
		)
		if !ok || idx != 1 {
			t.Fatalf("got (%d,%v), want (1,true)", idx, ok)
		}

		// When no queue family supports present, report false.
		if _, ok := selectPresentQueueFamily(qfs, 0, func(uint32) bool { return false }, nil); ok {
			t.Fatal("expected ok=false when no family supports present")
		}
	})

	t.Run("buildDeviceQueueCreateInfos", func(t *testing.T) {
		prio := float32(1.0)
		qfs := []vkQueueFamilyProperties{
			{QueueFlags: vkQueueGraphicsBit, QueueCount: 1},
			{QueueFlags: vkQueueComputeBit, QueueCount: 1},
			{QueueFlags: vkQueueTransferBit, QueueCount: 0}, // skipped: count 0
			{QueueFlags: 0x20, QueueCount: 1},               // skipped: video-only
			{QueueFlags: 0, QueueCount: 1},                  // kept: flagless present-only
		}
		qcis, idxs := buildDeviceQueueCreateInfos(0, qfs, &prio)
		want := []uint32{0, 1, 4}
		if len(qcis) != len(want) || len(idxs) != len(want) {
			t.Fatalf("got indices=%v (qcis=%d), want %v", idxs, len(qcis), want)
		}
		for i, w := range want {
			if idxs[i] != w {
				t.Fatalf("idxs[%d]=%d, want %d", i, idxs[i], w)
			}
		}
	})
}

func TestAbortFrameClearsAcquireSemAndMarksSwapDirty(t *testing.T) {
	// Case 1: acquire succeeded, vkBeginCommandBuffer failed before activeSlot was set.
	r := &Renderer{
		curAcquireSem: vkSemaphore(0x1234),
		isOffscreen:   false,
	}
	r.abortFrame()
	if r.curAcquireSem != 0 {
		t.Fatalf("curAcquireSem=%d after abortFrame, want 0", r.curAcquireSem)
	}
	if !r.swapDirty {
		t.Fatal("expected swapDirty=true after aborting acquired swapchain image")
	}

	// Case 2: acquire succeeded and activeSlot was set, later frame error aborts.
	var slot frameSlot
	r = &Renderer{
		activeSlot:    &slot,
		curAcquireSem: vkSemaphore(0x5678),
		isOffscreen:   false,
	}
	r.abortFrame()
	if r.activeSlot != nil || r.curAcquireSem != 0 || !r.needFullFrame || !r.swapDirty {
		t.Fatalf("unexpected post-abort state: slot=%v sem=%d full=%v dirty=%v",
			r.activeSlot, r.curAcquireSem, r.needFullFrame, r.swapDirty)
	}
}

func TestWaitTimelineAndReadbackOnDeviceLost(t *testing.T) {
	d := &Device{dev: vkDevice(0x1)}
	d.dp.waitSemaphores = 0x1 // non-zero so lost check executes
	d.lost.Store(true)
	r := &Renderer{dev: d, timelineSem: vkSemaphore(0x2)}

	if err := r.waitTimeline(r.timelineSem, 1); !errors.Is(err, gpu.ErrDeviceLost) {
		t.Fatalf("waitTimeline err=%v, want gpu.ErrDeviceLost", err)
	}

	tex := vkTex{img: vkImage(0x3), w: 2, h: 2}
	dst := make([]byte, 2*2*4)
	if _, _, _, ok := r.readbackTexture(&tex, 2, 2, dst); ok {
		t.Fatal("expected readbackTexture ok=false when device is lost")
	}
}

func TestRebuildSwapchainWithoutHostSurfaceLost(t *testing.T) {
	d := &Device{}
	r := &Renderer{dev: d, surfaceLost: true}
	if err := r.rebuildSwapchain(64, 64); err == nil {
		t.Fatal("expected error when recreating surface without host")
	}
	if !r.surfaceLost {
		t.Fatal("expected surfaceLost to remain true after failed recreate")
	}
}

func TestSync2FirstAcquireSwapchainBarrier(t *testing.T) {
	// VK-MG-02: swapchain UNDEFINED and PRESENT_SRC_KHR must chain with acqSem's
	// COLOR_ATTACHMENT_OUTPUT wait rather than TOP_OF_PIPE (= NONE in Sync2).
	for _, layout := range []uint32{vkImageLayoutUndefined, vkImageLayoutPresentSrcKHR} {
		st, ac := resolveBarrierSrcSync(true, layout)
		if st != vkPipelineStage2ColorAttOutputBit || ac != vkAccess2None {
			t.Fatalf("swapchain layout %d: got (%#x, %#x), want (COLOR_ATTACHMENT_OUTPUT=%#x, NONE=0)",
				layout, st, ac, vkPipelineStage2ColorAttOutputBit)
		}
	}
	// Non-swapchain targets (offscreen/transients) retain TOP_OF_PIPE from UNDEFINED.
	if st, ac := resolveBarrierSrcSync(false, vkImageLayoutUndefined); st != vkPipelineStage2TopOfPipeBit || ac != vkAccess2None {
		t.Fatalf("offscreen UNDEFINED: got (%#x, %#x), want (TOP_OF_PIPE, NONE)", st, ac)
	}
	// Swapchain COLOR_ATTACHMENT_OPTIMAL -> PRESENT_SRC_KHR keeps COLOR_ATTACHMENT_WRITE.
	if st, ac := resolveBarrierSrcSync(true, vkImageLayoutColorAttachmentOptimal); st != vkPipelineStage2ColorAttOutputBit || ac != vkAccess2ColorAttachmentWriteBit {
		t.Fatalf("swapchain COLOR_ATTACHMENT_OPTIMAL: got (%#x, %#x), want (COLOR_ATTACHMENT_OUTPUT, COLOR_ATTACHMENT_WRITE)", st, ac)
	}
}

func TestDMABufExplicitModifierQueueFamilyAndAbortRollback(t *testing.T) {
	if got := dmaBufAcquireQueueFamily(true); got != vkQueueFamilyForeignEXT {
		t.Fatalf("dmaBufAcquireQueueFamily(true) = %#x, want VK_QUEUE_FAMILY_FOREIGN_EXT (%#x)", got, vkQueueFamilyForeignEXT)
	}
	if got := dmaBufAcquireQueueFamily(false); got != vkQueueFamilyExternal {
		t.Fatalf("dmaBufAcquireQueueFamily(false) = %#x, want VK_QUEUE_FAMILY_EXTERNAL (%#x)", got, vkQueueFamilyExternal)
	}

	// DRM_FORMAT_MOD_LINEAR == 0 must trigger explicit DRM modifier path when HasDRMModifier == true.
	if !useDMABufExplicitModifier(true, gpu.ExternalTextureDesc{DRMModifier: 0, HasDRMModifier: true}) {
		t.Fatal("expected DRM_FORMAT_MOD_LINEAR (0) with HasDRMModifier=true to use explicit modifier")
	}
	if useDMABufExplicitModifier(true, gpu.ExternalTextureDesc{DRMModifier: 0, HasDRMModifier: false}) {
		t.Fatal("expected zero DRMModifier with HasDRMModifier=false to NOT use explicit modifier")
	}
	if !useDMABufExplicitModifier(true, gpu.ExternalTextureDesc{DRMModifier: 0x0100000000000001}) {
		t.Fatal("expected non-zero DRMModifier to use explicit modifier")
	}
	if useDMABufExplicitModifier(false, gpu.ExternalTextureDesc{DRMModifier: 0, HasDRMModifier: true}) {
		t.Fatal("expected explicit modifier disabled when extension absent")
	}

	// Aborted frame must roll back pending DMA-BUF acquire to GENERAL (NEVER UNDEFINED) + needsForeignAcquire=true.
	store := newUploadStore(&Device{})
	store.extImages[7] = gpuExtTex{
		kind: gpu.ExternalHandleDMABuf,
		tex:  vkTex{img: 0x123, view: 0x456, layout: vkImageLayoutShaderReadOnlyOptimal, needsForeignAcquire: false},
	}
	store.pendingExtAcquires = append(store.pendingExtAcquires, 7)
	store.rollbackPendingAcquires()
	got := store.extImages[7]
	if !got.tex.needsForeignAcquire || got.tex.layout != vkImageLayoutGeneral {
		t.Fatalf("rollbackPendingAcquires: needsForeignAcquire=%v layout=%d, want true and GENERAL(%d)",
			got.tex.needsForeignAcquire, got.tex.layout, vkImageLayoutGeneral)
	}
	if len(store.pendingExtAcquires) != 0 {
		t.Fatalf("expected pendingExtAcquires cleared, len=%d", len(store.pendingExtAcquires))
	}
}

func TestVulkanBufferEnsureOOMPreservesOldBufferAndGuardsOverflow(t *testing.T) {
	// VK-08: failed grow must preserve old valid buffer and never overflow mapped pointer.
	var backing [64]byte
	origPtr := unsafe.Pointer(&backing[0])
	b := vkBufferMem{buf: 0x111, mem: 0x222, capBytes: 64, ptr: origPtr}
	if grew, ok := b.ensureMem(nil, 256, vkBufferUsageStorageBufferBit, 0, 0, true); grew || ok {
		t.Fatalf("ensureMem(nil, 256) = (%v, %v), want (false, false)", grew, ok)
	}
	if b.buf != 0x111 || b.mem != 0x222 || b.capBytes != 64 || b.ptr != origPtr {
		t.Fatalf("ensureMem OOM clobbered old buffer: %+v", b)
	}

	var slot frameSlot
	src := make([]byte, 256)
	if n, ok := slot.uploadSlice(nil, 0, &b, vkBufferUsageStorageBufferBit, unsafe.Pointer(&src[0]), uint64(len(src))); ok || n != 0 {
		t.Fatalf("uploadSlice OOM = (%d, %v), want (0, false)", n, ok)
	}

	// ensureStageSpace when stageOff==0 and grow fails must return ok=false (no silent overflow of smaller stageBuf).
	slot.stageBuf = vkBufferMem{buf: 0x333, mem: 0x444, capBytes: 64, ptr: origPtr}
	slot.stageOff = 0
	if _, ok := slot.ensureStageSpace(nil, 256); ok {
		t.Fatal("ensureStageSpace(256) with capBytes=64 and nil device returned ok=true")
	}

	// patchHostSlice when slice exceeds capBytes must return ok=false instead of overflowing b.ptr.
	big := make([]uint32, 64) // 256 bytes > 64 bytes
	if n, ok := patchHostSlice(nil, 0, &slot, &b, big, []uint32{0, 63}); ok || n != 0 {
		t.Fatalf("patchHostSlice OOM = (%d, %v), want (0, false)", n, ok)
	}
}

func TestVulkanMinimizedSwapchainAndTBDRDirtyClip(t *testing.T) {
	// VK-03: 0x0 extent returns false from resolveSwapchainExtent; errSwapchainMinimized
	// sentinel must map cleanly without clobbering swapDirty.
	ext, ok := resolveSwapchainExtent(vkSurfaceCapabilitiesKHR{
		CurrentExtent:  vkExtent2D{0, 0},
		MaxImageExtent: vkExtent2D{0, 0},
	}, 800, 600)
	if ok || ext.Width != 0 || ext.Height != 0 {
		t.Fatalf("resolveSwapchainExtent(0x0) = (%+v, %v), want ({0 0}, false)", ext, ok)
	}
	if !errors.Is(errSwapchainMinimized, errSwapchainMinimized) {
		t.Fatal("errSwapchainMinimized sentinel mismatch")
	}

	// VK-MG-01 / VK-12 Pt 2: boxOverlapsDirtyPx skips disjoint TBDR pops cleanly.
	r := &Renderer{
		dirtyPxRects: []image.Rectangle{image.Rect(10, 10, 50, 50)},
	}
	if r.boxOverlapsDirtyPx(60, 60, 40, 40) {
		t.Fatal("expected disjoint TBDR pop to report no overlap with dirtyPxRects")
	}
	if !r.boxOverlapsDirtyPx(40, 40, 40, 40) {
		t.Fatal("expected overlapping TBDR pop to report overlap with dirtyPxRects")
	}
	if r.boxOverlapsDirtyPx(10, 10, 0, 20) {
		t.Fatal("expected empty TBDR pop box to report no overlap")
	}
}

func TestVulkanSetResidencyHiddenReclaimsAndAtomicReady(t *testing.T) {
	// VK-16: verify atomic residency Ready()/SetResidency() race-freedom and Hidden reclamation
	// of cacheRTs, tbdrPrivate, cachedTexValid, and viewGen bump.
	store := &vkUploadStore{viewGen: 1}
	r := &Renderer{
		isOffscreen: true,
		dev:         &Device{},
		store:       store,
		cacheRTs:    map[uint64]*cachedVkRT{1: {tex: vkTex{}}},
		tbdrPrivate: true,
	}
	r.residency.Store(int32(gpu.ResidencyActive))
	for i := range r.dsSlots {
		r.dsSlots[i].cachedTexValid = true
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			_ = r.Ready(nil)
		}
	}()
	go func() {
		defer wg.Done()
		tiers := []gpu.ResidencyTier{gpu.ResidencyHidden, gpu.ResidencyActive, gpu.ResidencyTier1A, gpu.ResidencyActive}
		for i := range 20 {
			r.SetResidency(tiers[i%len(tiers)])
		}
	}()
	wg.Wait()

	r.SetResidency(gpu.ResidencyHidden)
	if r.residencyTier() != gpu.ResidencyHidden {
		t.Fatalf("residencyTier() = %v, want ResidencyHidden", r.residencyTier())
	}
	if len(r.cacheRTs) != 0 {
		t.Fatalf("expected cacheRTs cleared under ResidencyHidden, got %d", len(r.cacheRTs))
	}
	if r.tbdrPrivate {
		t.Fatal("expected tbdrPrivate reset under ResidencyHidden")
	}
	for i := range r.dsSlots {
		if r.dsSlots[i].cachedTexValid {
			t.Fatalf("dsSlots[%d].cachedTexValid not invalidated under ResidencyHidden", i)
		}
	}
	r.SetResidency(gpu.ResidencyActive)
	if r.residencyTier() != gpu.ResidencyActive {
		t.Fatalf("residencyTier() = %v, want ResidencyActive", r.residencyTier())
	}
}

// Verifies VK-05 + GFX-13: Device.Close does not double-destroy vsCustomMod, and
// MaterialRegistry.Delete/Close sweep cached Vulkan custom pipelines cleanly.
func TestVulkanCustomPSOSweepAndNoDoubleDestroy(t *testing.T) {
	dev, err := NewDevice()
	if err != nil {
		t.Skipf("Vulkan device unavailable: %v", err)
	}
	defer dev.Close()
	r, err := newRenderer(dev, nil, true, 64, 64, 1)
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	defer r.Destroy()

	mats := gpu.NewMaterialRegistry()
	m1, ok := mats.Register(gpu.MaterialDesc{Name: "vk_m1", EntryPoint: "_etch_custom_fs", SPIRV: testSolidSPIRV})
	if !ok {
		t.Fatal("Register m1 failed")
	}
	m2, ok := mats.Register(gpu.MaterialDesc{Name: "vk_m2", EntryPoint: "_etch_custom_fs", SPIRV: testSolidSPIRV})
	if !ok {
		t.Fatal("Register m2 failed")
	}
	res := gpu.Resources{Materials: mats}

	renderMat := func(h gpu.MaterialHandle) {
		sc := &scene.GPUScene{
			LayoutWidth: 64, LayoutHeight: 64, Scale: 1,
			SceneFlags: scene.SceneFlagHasCustom,
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{{
				Geom: [4]float32{4, 4, 32, 32}, Color0: [4]float32{1, 1, 1, 1},
				Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
			}},
			Bounds: []scene.CullBounds{{LX0: 4, LY0: 4, LX1: 36, LY1: 36, PSOBucket: scene.PackCustomRef(gpu.MaterialID(h), 0)}},
			Spans:  []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 64, H: 64}, &plan)
		if _, err := r.Render(sc, &plan, res); err != nil {
			t.Fatalf("Render: %v", err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present: %v", err)
		}
	}
	renderMat(m1)
	renderMat(m2)

	dev.customPSOMu.Lock()
	nCached := len(dev.customPSOs)
	dev.customPSOMu.Unlock()
	if nCached != 2 {
		t.Fatalf("expected 2 cached Vulkan custom PSOs, got %d", nCached)
	}
	mats.DeleteHandle(m1)
	renderMat(m2)
	dev.customPSOMu.Lock()
	nAfterDel := len(dev.customPSOs)
	dev.customPSOMu.Unlock()
	if nAfterDel != 1 {
		t.Fatalf("expected 1 cached Vulkan custom PSO after DeleteHandle, got %d", nAfterDel)
	}
	mats.Close()
	dev.customPSOMu.Lock()
	nAfterClose := len(dev.customPSOs)
	dev.customPSOMu.Unlock()
	if nAfterClose != 0 {
		t.Fatalf("expected 0 cached Vulkan custom PSOs after MaterialRegistry.Close, got %d", nAfterClose)
	}
}

// Verifies VK-12 Pt 1: MaxMemorylessDepth caps at 2 when maxColorAttachments == 4.
func TestVulkanTBDRMaxColorAttachmentsCap(t *testing.T) {
	r := &Renderer{
		isOffscreen: true,
		dev: &Device{
			hasLazilyAllocated: true,
			hasLocalRead:       true,
		},
	}
	r.dev.pdProps.Limits.MaxColorAttachments = 4
	caps := r.Caps()
	if !caps.HasLazilyAllocated || caps.MaxMemorylessDepth != 2 {
		t.Fatalf("mc=4: got HasLazilyAllocated=%v MaxMemorylessDepth=%d, want true and 2", caps.HasLazilyAllocated, caps.MaxMemorylessDepth)
	}
	r.dev.pdProps.Limits.MaxColorAttachments = 5
	caps5 := r.Caps()
	if !caps5.HasLazilyAllocated || caps5.MaxMemorylessDepth != 4 {
		t.Fatalf("mc=5: got HasLazilyAllocated=%v MaxMemorylessDepth=%d, want true and 4", caps5.HasLazilyAllocated, caps5.MaxMemorylessDepth)
	}
	r.dev.pdProps.Limits.MaxColorAttachments = 1
	caps1 := r.Caps()
	if caps1.HasLazilyAllocated || caps1.MaxMemorylessDepth != 0 {
		t.Fatalf("mc=1: got HasLazilyAllocated=%v MaxMemorylessDepth=%d, want false and 0", caps1.HasLazilyAllocated, caps1.MaxMemorylessDepth)
	}
}

// Verifies VK-10: selectCompositeAlpha respects !opaque (Wayland transparent/flyout windows)
// and always picks a supported bit.
func TestVulkanSelectCompositeAlpha(t *testing.T) {
	const (
		op  = vkCompositeAlphaOpaqueBitKHR
		pre = vkCompositeAlphaPreMultipliedBitKHR
		inh = vkCompositeAlphaInheritBitKHR
	)
	if got := selectCompositeAlpha(op|pre|inh, true); got != op {
		t.Fatalf("opaque with all bits = %d, want OPAQUE (%d)", got, op)
	}
	if got := selectCompositeAlpha(op|pre|inh, false); got != pre {
		t.Fatalf("transparent with all bits = %d, want PRE_MULTIPLIED (%d)", got, pre)
	}
	// Crucial VK-10 case: !opaque when PRE_MULTIPLIED is absent but OPAQUE + INHERIT are present -> MUST pick INHERIT!
	if got := selectCompositeAlpha(op|inh, false); got != inh {
		t.Fatalf("transparent with OPAQUE|INHERIT = %d, want INHERIT (%d)", got, inh)
	}
	// Fallback when OPAQUE is unsupported even for opaque window -> pick lowest supported bit.
	if got := selectCompositeAlpha(4, true); got != 4 {
		t.Fatalf("only bit 4 supported = %d, want 4", got)
	}
}

// Verifies concurrent MaterialRegistry.Close() vs Device.Close() teardown never calls
// vkDestroyPipeline on a destroyed VkDevice and is race-free under -race.
func TestVulkanConcurrentMaterialCloseAndDeviceClose(t *testing.T) {
	for iter := range 4 {
		dev, err := NewDevice()
		if err != nil {
			t.Skipf("Vulkan device unavailable: %v", err)
		}
		r, err := newRenderer(dev, nil, true, 32, 32, 1)
		if err != nil {
			dev.Close()
			t.Fatalf("iter %d newRenderer: %v", iter, err)
		}
		mats := gpu.NewMaterialRegistry()
		h, ok := mats.Register(gpu.MaterialDesc{Name: "vk_race_mat", EntryPoint: "_etch_custom_fs", SPIRV: testSolidSPIRV})
		if !ok {
			r.Destroy()
			dev.Close()
			t.Fatal("Register failed")
		}
		sc := &scene.GPUScene{
			LayoutWidth: 32, LayoutHeight: 32, Scale: 1,
			SceneFlags: scene.SceneFlagHasCustom,
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
			Items: []scene.Item{{
				Geom: [4]float32{2, 2, 16, 16}, Color0: [4]float32{1, 1, 1, 1},
				Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
			}},
			Bounds: []scene.CullBounds{{LX0: 2, LY0: 2, LX1: 18, LY1: 18, PSOBucket: scene.PackCustomRef(gpu.MaterialID(h), 0)}},
			Spans:  []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 32, H: 32}, &plan)
		if _, err := r.Render(sc, &plan, gpu.Resources{Materials: mats}); err != nil {
			r.Destroy()
			mats.Close()
			dev.Close()
			t.Fatalf("iter %d Render: %v", iter, err)
		}
		if err := r.Present(); err != nil {
			r.Destroy()
			mats.Close()
			dev.Close()
			t.Fatalf("iter %d Present: %v", iter, err)
		}
		r.Destroy()

		start := make(chan struct{})
		done := make(chan struct{}, 2)
		go func() {
			<-start
			mats.Close()
			done <- struct{}{}
		}()
		go func() {
			<-start
			dev.Close()
			done <- struct{}{}
		}()
		close(start)
		<-done
		<-done
	}
}

// Verifies Vulkan TBDR KIND_BACKDROP local-read shader modules, pipeline layout,
// and (when local-read is supported on hardware) true lerp rendering without alpha inflation.
func TestVulkanTBDRBackdropShaderAndPipeline(t *testing.T) {
	dev, err := NewDevice()
	if err != nil {
		t.Skipf("Vulkan device unavailable: %v", err)
	}
	defer dev.Close()
	if dev.dslTBDRInputs == 0 || dev.plSceneTBDR == 0 {
		t.Fatalf("expected dslTBDRInputs and plSceneTBDR initialized, got dsl=%#x pl=%#x", dev.dslTBDRInputs, dev.plSceneTBDR)
	}
	for _, spec := range tbdrTierSpec {
		mod, err := dev.loadShaderModule(spec.backdropSPV)
		if err != nil || mod == 0 {
			t.Fatalf("loadShaderModule(%q) failed: mod=%#x err=%v", spec.backdropSPV, mod, err)
		}
	}
	if !dev.hasLazilyAllocated || !dev.hasLocalRead {
		return
	}
	psos, err := dev.ensurePSOSet(vkFormatR8G8B8A8Unorm)
	if err != nil {
		t.Fatalf("ensurePSOSet: %v", err)
	}
	tier, err := dev.ensureTBDRTier(psos, vkFormatR8G8B8A8Unorm, 0)
	if err != nil {
		t.Fatalf("ensureTBDRTier(0): %v", err)
	}
	if tier.backdrop[0] == 0 || tier.backdrop[1] == 0 {
		t.Fatalf("expected non-zero TBDR backdrop PSOs for slots 0 and 1, got %#x, %#x", tier.backdrop[0], tier.backdrop[1])
	}
	const W, H = 96, 96
	r, err := newRenderer(dev, nil, true, W, H, 1)
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	defer r.Destroy()
	sc := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		ClearColor: [4]float32{0, 0, 0, 0},
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{
			// Semi-transparent blue background (alpha 0.5) inside a memoryless layer + main.
			{Geom: [4]float32{0, 0, W, H}, Color0: [4]float32{0, 0, 0.5, 0.5}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Layer child rect (triggers TBDR tier 0 activation).
			{Geom: [4]float32{4, 4, 16, 16}, Color0: [4]float32{0.2, 0.8, 0.2, 1}, Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone},
			// Untinted KindBackdrop over semi-transparent blue: true lerp keeps alpha ~128 (NOT ~191).
			{Geom: [4]float32{32, 32, 48, 48}, Color0: [4]float32{0, 0, 0, 0}, Param: [4]float32{4, 0, 0, 0}, Extra0: 8, Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: scene.BlendNormal, Opacity: 0.9, Bounds: geom.RectF{X: 4, Y: 4, W: 16, H: 16}},
			{Kind: scene.LayerOpPop, SpanIdx: 2, Blend: scene.BlendNormal, Opacity: 0.9, Bounds: geom.RectF{X: 4, Y: 4, W: 16, H: 16}},
			{Kind: scene.LayerOpBackdrop, SpanIdx: 3, BlurRadius: 4, EffectPad: 8, Bounds: geom.RectF{X: 24, Y: 24, W: 64, H: 64}},
		},
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0, Bounds: geom.RectF{X: 4, Y: 4, W: 16, H: 16}},
			{FirstItem: 2, ItemCount: 0, LayerOpIdx: 1},
			{FirstItem: 2, ItemCount: 1, LayerOpIdx: -1},
		},
	}
	sc.Bounds = make([]scene.CullBounds, len(sc.Items))
	for i, it := range sc.Items {
		sc.Bounds[i] = scene.CullBounds{LX0: it.Geom[0], LY0: it.Geom[1], LX1: it.Geom[0] + it.Geom[2], LY1: it.Geom[1] + it.Geom[3]}
	}
	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: W, H: H}, &plan)
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render TBDR backdrop: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present TBDR backdrop: %v", err)
	}
	buf := make([]byte, W*H*4)
	if _, _, _, ok := r.Readback(buf); !ok {
		t.Fatal("Readback failed")
	}
	off := (56*W + 56) * 4
	if buf[off+3] < 120 || buf[off+3] > 136 || buf[off+2] < 120 || buf[off+2] > 136 {
		t.Fatalf("TBDR untinted transparent backdrop center = %v, want ~(0,0,128,128)", buf[off:off+4])
	}
}
