//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

type (
	vkBool32                 = uint32
	vkFlags                  = uint32
	vkResult                 = int32
	vkFlags64                = uint64
	vkDeviceSize             = uint64
	vkInstance               = uintptr
	vkPhysicalDevice         = uintptr
	vkDevice                 = uintptr
	vkQueue                  = uintptr
	vkCommandBuffer          = uintptr
	vkBuffer                 = uint64
	vkImage                  = uint64
	vkDeviceMemory           = uint64
	vkSemaphore              = uint64
	vkFence                  = uint64
	vkImageView              = uint64
	vkSampler                = uint64
	vkShaderModule           = uint64
	vkPipelineCache          = uint64
	vkPipelineLayout         = uint64
	vkPipeline               = uint64
	vkDescriptorSetLayout    = uint64
	vkDescriptorPool         = uint64
	vkDescriptorSet          = uint64
	vkCommandPool            = uint64
	vkSurfaceKHR             = uint64
	vkSwapchainKHR           = uint64
	vkDebugUtilsMessengerEXT = uint64
)

var vkAPIVersion1_2, vkAPIVersion1_3 = (uint32(1) << 22) | (uint32(2) << 12), (uint32(1) << 22) | (uint32(3) << 12)

func vkMakeAPIVersion(v, maj, min, pat uint32) uint32 {
	return (v << 29) | (maj << 22) | (min << 12) | pat
}
func u64(lo, hi uint32) uint64 { return uint64(lo) | uint64(hi)<<32 }

const (
	vkSuccess, vkNotReady, vkTimeout, vkErrorDeviceLost, vkSuboptimalKHR, vkErrorOutOfDateKHR, vkErrorSurfaceLostKHR vkResult = 0, 1, 2, -4, 1000001003, -1000001004, -1000000000
	vkTrue, vkFalse, vkQueueFamilyIgnored, vkQueueFamilyExternal, vkQueueFamilyForeignEXT, vkAttachmentUnused uint32 = 1, 0, ^uint32(0), ^uint32(0) - 1, ^uint32(0) - 2, ^uint32(0)
	vkWholeSize                                                                                                      uint64   = ^uint64(0)

	vkStructureTypeApplicationInfo, vkStructureTypeInstanceCreateInfo, vkStructureTypeDeviceQueueCreateInfo, vkStructureTypeDeviceCreateInfo                                      = 0, 1, 2, 3
	vkStructureTypeMemoryAllocateInfo, vkStructureTypeFenceCreateInfo, vkStructureTypeSemaphoreCreateInfo, vkStructureTypeBufferCreateInfo, vkStructureTypeImageCreateInfo         = 5, 8, 9, 12, 14
	vkStructureTypeImageViewCreateInfo, vkStructureTypeShaderModuleCreateInfo, vkStructureTypePipelineCacheCreateInfo, vkStructureTypePipelineShaderStageCreateInfo               = 15, 16, 17, 18
	vkStructureTypePipelineVertexInputStateCreateInfo, vkStructureTypePipelineInputAssemblyStateCreateInfo, vkStructureTypePipelineViewportStateCreateInfo                        = 19, 20, 22
	vkStructureTypePipelineRasterizationStateCreateInfo, vkStructureTypePipelineMultisampleStateCreateInfo, vkStructureTypePipelineDepthStencilStateCreateInfo                    = 23, 24, 25
	vkStructureTypePipelineColorBlendStateCreateInfo, vkStructureTypePipelineDynamicStateCreateInfo, vkStructureTypeGraphicsPipelineCreateInfo                                    = 26, 27, 28
	vkStructureTypeComputePipelineCreateInfo, vkStructureTypePipelineLayoutCreateInfo, vkStructureTypeSamplerCreateInfo, vkStructureTypeDescriptorSetLayoutCreateInfo             = 29, 30, 31, 32
	vkStructureTypeDescriptorPoolCreateInfo, vkStructureTypeDescriptorSetAllocateInfo, vkStructureTypeWriteDescriptorSet, vkStructureTypeCommandPoolCreateInfo                    = 33, 34, 35, 39
	vkStructureTypeCommandBufferAllocateInfo, vkStructureTypeCommandBufferBeginInfo, vkStructureTypePhysicalDeviceVulkan12Features, vkStructureTypePhysicalDeviceVulkan13Features = 40, 42, 51, 53
	vkStructureTypeSwapchainCreateInfoKHR, vkStructureTypePresentInfoKHR, vkStructureTypeXlibSurfaceCreateInfoKHR, vkStructureTypeWaylandSurfaceCreateInfoKHR                     = 1000001000, 1000001001, 1000004000, 1000006000
	vkStructureTypeRenderingInfo, vkStructureTypeRenderingAttachmentInfo, vkStructureTypePipelineRenderingCreateInfo                                                              = 1000044000, 1000044001, 1000044002
	vkStructureTypePhysicalDeviceFeatures2, vkStructureTypePhysicalDeviceProperties2, vkStructureTypeExternalMemoryImageCreateInfo, vkStructureTypeImportMemoryFdInfoKHR, vkStructureTypeMemoryFdPropertiesKHR, vkStructureTypePresentRegionsKHR = 1000059000, 1000059001, 1000072001, 1000074000, 1000074001, 1000084000
	vkStructureTypePhysicalDeviceSubgroupProperties                                                                                                                                                                                                 = 1000094000
	vkStructureTypeMemoryDedicatedRequirements, vkStructureTypeMemoryDedicatedAllocateInfo                                                                                                                                                          = 1000127000, 1000127001
	vkStructureTypeDebugUtilsMessengerCreateInfoEXT, vkStructureTypeImageMemoryRequirementsInfo2, vkStructureTypeMemoryRequirements2, vkStructureTypeImageDrmFormatModifierExplicitCreateInfoEXT, vkStructureTypeDescriptorSetLayoutBindingFlagsCreateInfo = 1000128004, 1000146001, 1000146003, 1000158004, 1000161000
	vkStructureTypeSemaphoreTypeCreateInfo, vkStructureTypeSemaphoreWaitInfo, vkStructureTypeMetalSurfaceCreateInfoEXT                                                            = 1000207002, 1000207004, 1000217000
	vkStructureTypePhysicalDeviceSwapchainMaintenance1FeaturesEXT, vkStructureTypeSwapchainPresentFenceInfoEXT                                                                   = 1000275000, 1000275001
	vkStructureTypeMemoryBarrier2, vkStructureTypeImageMemoryBarrier2, vkStructureTypeDependencyInfo, vkStructureTypeSubmitInfo2                                                  = 1000314000, 1000314002, 1000314003, 1000314004
	vkStructureTypeSemaphoreSubmitInfo, vkStructureTypeCommandBufferSubmitInfo                                                                                                    = 1000314005, 1000314006
	vkStructureTypePhysicalDeviceDynamicRenderingLocalReadFeatures, vkStructureTypeRenderingAttachmentLocationInfo, vkStructureTypeRenderingInputAttachmentIndexInfo              = 1000232000, 1000232001, 1000232002

	vkInstanceCreateEnumeratePortabilityBitKHR, vkDescriptorSetLayoutCreateUpdateAfterBindPoolBit, vkDescriptorPoolCreateUpdateAfterBindBit, vkDescriptorBindingUpdateAfterBindBit, vkDescriptorBindingPartiallyBoundBit, vkQueueGraphicsBit, vkQueueComputeBit, vkQueueTransferBit = 1, 2, 2, 1, 4, 1, 2, 4
	vkDebugUtilsMessageSeverityWarningBitEXT, vkDebugUtilsMessageSeverityErrorBitEXT, vkDebugUtilsMessageTypeGeneralBitEXT, vkDebugUtilsMessageTypeValidationBitEXT, vkDebugUtilsMessageTypePerformanceBitEXT                                                                                        = 0x100, 0x1000, 1, 2, 4
	vkMemoryPropertyDeviceLocalBit, vkMemoryPropertyHostVisibleBit, vkMemoryPropertyHostCoherentBit, vkMemoryPropertyLazilyAllocatedBit                                                                                                                                                              = 1, 2, 4, 16
	vkCommandPoolCreateResetCommandBufferBit, vkCommandBufferLevelPrimary, vkCommandBufferUsageOneTimeSubmitBit, vkSemaphoreTypeTimeline, vkSharingModeExclusive, vkSharingModeConcurrent = 2, 0, 1, 1, 0, 1
	vkBufferUsageTransferSrcBit, vkBufferUsageTransferDstBit, vkBufferUsageStorageBufferBit, vkBufferUsageIndirectBufferBit                                                                                                                                                                          = 1, 2, 32, 256
	vkFormatR8Unorm, vkFormatR8G8Unorm, vkFormatR8G8B8A8Unorm, vkFormatB8G8R8A8Unorm, vkFormatD32Sfloat, vkFormatD24UnormS8Uint, vkFormatD32SfloatS8Uint, vkFormatFeatureDepthStencilAttachmentBit, vkColorSpaceSRGBNonlinearKHR                                                                     = 9, 16, 37, 44, 126, 129, 130, 0x200, 0
	vkImageType2D, vkImageViewType2D, vkImageTilingOptimal, vkImageTilingDrmFormatModifierEXT, vkExternalMemoryHandleTypeDmaBufBit, vkSampleCount1Bit, vkImageAspectColorBit, vkImageAspectDepthBit                                                                                                  = 1, 1, 0, 1000158000, 0x200, 1, 1, 2
	vkImageUsageTransferSrcBit, vkImageUsageTransferDstBit, vkImageUsageSampledBit, vkImageUsageStorageBit, vkImageUsageColorAttachmentBit, vkImageUsageDepthStencilAttachmentBit, vkImageUsageTransientAttachmentBit, vkImageUsageInputAttachmentBit                                                = 1, 2, 4, 8, 16, 32, 64, 128
	vkImageLayoutUndefined, vkImageLayoutGeneral, vkImageLayoutColorAttachmentOptimal, vkImageLayoutDepthStencilAttachmentOptimal, vkImageLayoutShaderReadOnlyOptimal, vkImageLayoutTransferSrcOptimal, vkImageLayoutTransferDstOptimal, vkImageLayoutPresentSrcKHR, vkImageLayoutRenderingLocalRead = 0, 1, 2, 3, 5, 6, 7, 1000001002, 1000232000
	vkAttachmentLoadOpLoad, vkAttachmentLoadOpClear, vkAttachmentLoadOpDontCare, vkAttachmentStoreOpStore, vkAttachmentStoreOpDontCare, vkShaderStageVertexBit, vkShaderStageFragmentBit, vkShaderStageComputeBit                                                                                    = 0, 1, 2, 0, 1, 1, 16, 32
	vkDescriptorTypeSampler, vkDescriptorTypeSampledImage, vkDescriptorTypeStorageImage, vkDescriptorTypeStorageBuffer, vkDescriptorTypeInputAttachment, vkPrimitiveTopologyTriangleStrip, vkPolygonModeFill, vkCullModeNone, vkFrontFaceCounterClockwise                                            = 0, 2, 3, 7, 10, 4, 0, 0, 0
	vkDependencyByRegionBit                                                                                                                                                                                                                                                                          = 1
	vkCompareOpLess, vkCompareOpAlways, vkLogicOpCopy, vkBlendFactorOne, vkBlendFactorOneMinusSrcAlpha, vkBlendOpAdd, vkColorComponentAll, vkDynamicStateViewport, vkDynamicStateScissor                                                                                                             = 1, 7, 3, 1, 7, 0, 0xF, 0, 1
	vkFilterNearest, vkFilterLinear, vkSamplerMipmapModeNearest, vkSamplerMipmapModeLinear, vkSamplerAddressClampEdge, vkPipelineBindPointGraphics, vkPipelineBindPointCompute                                                                                                                       = 0, 1, 0, 1, 2, 0, 1
	vkCompositeAlphaOpaqueBitKHR, vkCompositeAlphaPreMultipliedBitKHR, vkCompositeAlphaInheritBitKHR, vkPresentModeImmediateKHR, vkPresentModeMailboxKHR, vkPresentModeFIFOKHR = 1, 2, 8, 0, 1, 2
	vkSwapchainCreateDeferredMemoryAllocationBitEXT                                                                                                                            = 0x00000008
	vkSubgroupFeatureArithmeticBit                                                                                                                                             = 0x00000004

	vkPipelineStage2TopOfPipeBit, vkPipelineStage2DrawIndirectBit, vkPipelineStage2VertexShaderBit, vkPipelineStage2FragmentShaderBit, vkPipelineStage2EarlyFragmentTestsBit, vkPipelineStage2LateFragmentTestsBit, vkPipelineStage2ColorAttOutputBit, vkPipelineStage2ComputeShaderBit, vkPipelineStage2AllTransferBit, vkPipelineStage2BottomOfPipeBit, vkPipelineStage2AllCommandsBit              vkFlags64 = 1, 2, 8, 0x80, 0x100, 0x200, 0x400, 0x800, 0x1000, 0x2000, 0x10000
	vkAccess2None, vkAccess2IndirectCommandReadBit, vkAccess2InputAttachmentReadBit, vkAccess2ShaderWriteBit, vkAccess2ColorAttachmentReadBit, vkAccess2ColorAttachmentWriteBit, vkAccess2DepthStencilAttReadBit, vkAccess2DepthStencilAttWriteBit, vkAccess2TransferReadBit, vkAccess2TransferWriteBit, vkAccess2ShaderSampledReadBit, vkAccess2ShaderStorageReadBit, vkAccess2ShaderStorageWriteBit vkFlags64 = 0, 1, 0x10, 0x40, 0x80, 0x100, 0x200, 0x400, 0x800, 0x1000, 0x100000000, 0x200000000, 0x400000000

	vkKHRPortabilityEnumerationExt, vkEXTDebugUtilsExt, vkValidationLayerName = "VK_KHR_portability_enumeration\x00", "VK_EXT_debug_utils\x00", "VK_LAYER_KHRONOS_validation\x00"
)

type (
	vkExtent2D struct{ Width, Height uint32 }
	vkExtent3D struct{ Width, Height, Depth uint32 }
	vkOffset2D struct{ X, Y int32 }
	vkOffset3D struct{ X, Y, Z int32 }
	vkViewport struct{ X, Y, Width, Height, MinDepth, MaxDepth float32 }
	vkRect2D   struct {
		Offset vkOffset2D
		Extent vkExtent2D
	}
	vkMemoryType struct{ PropertyFlags, HeapIndex uint32 }
	vkMemoryHeap struct {
		Size     uint64
		Flags, _ uint32
	}
	vkFormatProperties       [3]uint32
	vkComponentMapping       struct{ R, G, B, A uint32 }
	vkImageSubresourceRange  struct{ AspectMask, BaseMipLevel, LevelCount, BaseArrayLayer, LayerCount uint32 }
	vkImageSubresourceLayers struct{ AspectMask, MipLevel, BaseArrayLayer, LayerCount uint32 }
	vkDescriptorPoolSize     struct{ Type, DescriptorCount uint32 }
	vkDescriptorBufferInfo   struct{ Buffer, Offset, Range uint64 }
	vkDescriptorImageInfo    struct {
		Sampler, ImageView uint64
		ImageLayout, _     uint32
	}
	vkPushConstantRange struct{ StageFlags, Offset, Size uint32 }
	vkClearAttachment   struct {
		AspectMask, ColorAttachment uint32
		ClearValue                  [16]byte
	}
	vkClearRect struct {
		Rect                       vkRect2D
		BaseArrayLayer, LayerCount uint32
	}
	vkClearDepthStencilValue struct {
		Depth float32
		_     [12]byte
	}
	vkBufferCopy      struct{ SrcOffset, DstOffset, Size uint64 }
	vkBufferImageCopy struct {
		BufferOffset                       uint64
		BufferRowLength, BufferImageHeight uint32
		ImageSubresource                   vkImageSubresourceLayers
		ImageOffset                        vkOffset3D
		ImageExtent                        vkExtent3D
	}
	vkImageCopy struct {
		SrcSubresource vkImageSubresourceLayers
		SrcOffset      vkOffset3D
		DstSubresource vkImageSubresourceLayers
		DstOffset      vkOffset3D
		Extent         vkExtent3D
	}
	vkImageBlit           [20]uint32
	vkSurfaceFormatKHR    struct{ Format, ColorSpace uint32 }
	vkSubresourceLayout   struct{ Offset, Size, RowPitch, ArrayPitch, DepthPitch uint64 }
	vkExtensionProperties struct {
		ExtensionName [256]byte
		SpecVersion   uint32
	}
	vkLayerProperties struct {
		LayerName                          [256]byte
		SpecVersion, ImplementationVersion uint32
		Description                        [256]byte
	}
	vkQueueFamilyProperties          struct{ QueueFlags, QueueCount, _a, _b, _c, _d uint32 }
	vkPhysicalDeviceMemoryProperties struct {
		MemoryTypeCount uint32
		MemoryTypes     [32]vkMemoryType
		MemoryHeapCount uint32
		MemoryHeaps     [16]vkMemoryHeap
	}
	vkPhysicalDeviceFeatures struct {
		_a           [7]vkBool32
		DualSrcBlend vkBool32
		B            [47]vkBool32
	}
	vkPhysicalDeviceFeatures2 struct {
		SType, _ uint32
		PNext    uintptr
		Features vkPhysicalDeviceFeatures
		_        uint32
	}
	vkPhysicalDeviceVulkan12Features struct {
		SType, _ uint32
		PNext    uintptr
		B        [48]vkBool32
	}
	vkPhysicalDeviceVulkan13Features struct {
		SType, _ uint32
		PNext    uintptr
		B        [16]vkBool32
	}
	vkPhysicalDeviceDynamicRenderingLocalReadFeatures struct {
		SType, _                  uint32
		PNext                     uintptr
		DynamicRenderingLocalRead vkBool32
		_                         uint32
	}
	vkRenderingAttachmentLocationInfo struct {
		SType, _                  uint32
		PNext                     uintptr
		ColorAttachmentCount, _   uint32
		PColorAttachmentLocations *uint32
	}
	vkApplicationInfo                           [6]uint64
	vkInstanceCreateInfo                        [8]uint64
	vkDeviceQueueCreateInfo                     [5]uint64
	vkDeviceCreateInfo                          [9]uint64
	vkDescriptorSetLayoutBindingFlagsCreateInfo [4]uint64
	vkBufferCreateInfo                          [7]uint64
	vkMemoryRequirements                        struct {
		Size, Alignment   uint64
		MemoryTypeBits, _ uint32
	}
	vkMemoryAllocateInfo         [4]uint64
	vkImageCreateInfo            [11]uint64
	vkImageViewCreateInfo        [10]uint64
	vkSamplerCreateInfo          [10]uint64
	vkShaderModuleCreateInfo     [5]uint64
	vkPipelineCacheCreateInfo    [5]uint64
	vkDescriptorSetLayoutBinding struct {
		Binding, DescriptorType, DescriptorCount, StageFlags uint32
		PImmutableSamplers                                   uintptr
	}
	vkDescriptorSetLayoutCreateInfo [4]uint64
	vkDescriptorPoolCreateInfo      [5]uint64
	vkDescriptorSetAllocateInfo     [5]uint64
	vkWriteDescriptorSet            [8]uint64
	vkPipelineLayoutCreateInfo      [6]uint64
	vkPipelineShaderStageCreateInfo struct {
		SType, _            uint32
		PNext               uintptr
		Flags, Stage        uint32
		Module              uint64
		PName               *byte
		PSpecializationInfo uintptr
	}
	vkPipelineVertexInputStateCreateInfo   [6]uint64
	vkPipelineInputAssemblyStateCreateInfo [4]uint64
	vkPipelineViewportStateCreateInfo      [6]uint64
	vkPipelineRasterizationStateCreateInfo [8]uint64
	vkPipelineMultisampleStateCreateInfo   [6]uint64
	vkPipelineDepthStencilStateCreateInfo  [13]uint64
	vkPipelineColorBlendAttachmentState    struct{ BlendEnable, SrcColorBlendFactor, DstColorBlendFactor, ColorBlendOp, SrcAlphaBlendFactor, DstAlphaBlendFactor, AlphaBlendOp, ColorWriteMask uint32 }
	vkPipelineColorBlendStateCreateInfo    [7]uint64
	vkPipelineDynamicStateCreateInfo       [4]uint64
	vkPipelineRenderingCreateInfo          [5]uint64
	vkGraphicsPipelineCreateInfo           [18]uint64
	vkComputePipelineCreateInfo            struct {
		SType, _ uint32
		PNext    uintptr
		Flags, _ uint32
		Stage    vkPipelineShaderStageCreateInfo
		Layout   uint64
		_tail    [2]uint64
	}
	vkCommandPoolCreateInfo     [3]uint64
	vkCommandBufferAllocateInfo [4]uint64
	vkCommandBufferBeginInfo    [4]uint64
	vkRenderingAttachmentInfo   [9]uint64
	vkRenderingInfo             struct {
		SType, _                                                uint32
		PNext                                                   uintptr
		Flags                                                   uint32
		RenderArea                                              vkRect2D
		LayerCount, ViewMask, ColorAttachmentCount              uint32
		PColorAttachments, PDepthAttachment, PStencilAttachment *vkRenderingAttachmentInfo
	}
	vkMemoryBarrier2              [6]uint64
	vkImageMemoryBarrier2         [12]uint64
	vkDependencyInfo              [8]uint64
	vkSemaphoreSubmitInfo         [6]uint64
	vkCommandBufferSubmitInfo     [4]uint64
	vkSubmitInfo2                 [8]uint64
	vkPresentInfoKHR    [8]uint64
	vkRectLayerKHR      struct {
		Offset vkOffset2D
		Extent vkExtent2D
		Layer  uint32
	}
	vkPresentRegionKHR struct {
		RectangleCount uint32
		_              uint32
		PRectangles    uintptr
	}
	vkPresentRegionsKHR struct {
		SType          uint32
		_              uint32
		PNext          uintptr
		SwapchainCount uint32
		_              uint32
		PRegions       uintptr
	}
	vkPhysicalDeviceSwapchainMaintenance1FeaturesEXT struct {
		SType, _              uint32
		PNext                 uintptr
		SwapchainMaintenance1 uint32
		_                     uint32
	}
	vkSwapchainPresentFenceInfoEXT struct {
		SType          uint32
		_              uint32
		PNext          uintptr
		SwapchainCount uint32
		_              uint32
		PFences        uintptr
	}
	vkSemaphoreTypeCreateInfo     [4]uint64
	vkSemaphoreWaitInfo           [5]uint64
	vkSemaphoreCreateInfo         [3]uint64
	vkFenceCreateInfo             = vkSemaphoreCreateInfo
	vkXlibSurfaceCreateInfoKHR    [5]uint64
	vkWaylandSurfaceCreateInfoKHR [5]uint64
	vkMetalSurfaceCreateInfoEXT   [4]uint64
	vkSurfaceCapabilitiesKHR      struct {
		MinImageCount, MaxImageCount                                                                             uint32
		CurrentExtent, MinImageExtent, MaxImageExtent                                                            vkExtent2D
		MaxImageArrayLayers, SupportedTransforms, CurrentTransform, SupportedCompositeAlpha, SupportedUsageFlags uint32
	}
	vkSwapchainCreateInfoKHR             [13]uint64
	vkDebugUtilsMessengerCreateInfoEXT   [6]uint64
	vkDebugUtilsMessengerCallbackDataEXT struct {
		SType, _           uint32
		PNext              uintptr
		Flags, _           uint32
		PMessageIdName     *byte
		MessageIdNumber, _ int32
		PMessage           *byte
		_a                 [6]uintptr
	}
	vkExternalMemoryImageCreateInfo               [3]uint64
	vkImportMemoryFdInfoKHR                       [4]uint64
	vkMemoryFdPropertiesKHR                       struct {
		SType, _       uint32
		PNext          uintptr
		MemoryTypeBits uint32
		_              uint32
	}
	vkMemoryDedicatedRequirements struct {
		SType, _                    uint32
		PNext                       uintptr
		PrefersDedicatedAllocation  vkBool32
		RequiresDedicatedAllocation vkBool32
	}
	vkMemoryDedicatedAllocateInfo struct {
		SType, _ uint32
		PNext    uintptr
		Image    vkImage
		Buffer   vkBuffer
	}
	vkImageMemoryRequirementsInfo2 struct {
		SType, _ uint32
		PNext    uintptr
		Image    vkImage
	}
	vkMemoryRequirements2 struct {
		SType, _           uint32
		PNext              uintptr
		MemoryRequirements vkMemoryRequirements
	}
	vkImageDrmFormatModifierExplicitCreateInfoEXT [5]uint64
	vkPhysicalDeviceSubgroupProperties            struct {
		SType, _                  uint32
		PNext                     uintptr
		SubgroupSize              uint32
		SupportedStages           vkFlags
		SupportedOperations       vkFlags
		QuadOperationsInAllStages vkBool32
	}
	vkPhysicalDeviceLimits struct {
		MaxImageDimension1D, MaxImageDimension2D uint32
		_a                                       [10]uint32
		BufferImageGranularity                   uint64
		_b0                                      uint64
		_b1                                      [4]uint32
		MaxPerStageDescriptorSampledImages       uint32
		_b2                                      uint32
		_b3                                      [30]uint64
		MinStorageBufferOffsetAlignment          uint64
		_e0                                      [7]uint64
		MaxColorAttachments, _e1                 uint32
		_e2                                      [10]uint64
		OptimalBufferCopyOffsetAlignment         uint64
		_f                                       [2]uint64
	}
	vkPhysicalDeviceProperties struct {
		APIVersion, DriverVersion, VendorID, DeviceID, DeviceType uint32
		DeviceName                                                [256]byte
		PipelineCacheUUID                                         [16]byte
		_                                                         uint32
		Limits                                                    vkPhysicalDeviceLimits
		SparseProperties                                          [5]vkBool32
		_                                                         uint32
	}
	vkPhysicalDeviceProperties2 struct {
		SType, _   uint32
		PNext      uintptr
		Properties vkPhysicalDeviceProperties
	}
)
