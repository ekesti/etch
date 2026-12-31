package gpu

import pubgpu "ekesti.dev/etch/gfx/gpu"

// MaxCustomTextures aliases the public gfx/gpu limit.
const MaxCustomTextures = pubgpu.MaxCustomTextures

// Zero-cost aliases to public gfx/gpu handle and descriptor types.
type (
	BackendKind         = pubgpu.BackendKind
	FrameStats          = pubgpu.FrameStats
	ImageHandle         = pubgpu.ImageHandle
	TextureHandle       = pubgpu.TextureHandle
	MaterialHandle      = pubgpu.MaterialHandle
	CompiledPayload     = pubgpu.CompiledPayload
	ShaderAsset         = pubgpu.ShaderAsset
	ShaderSource        = pubgpu.ShaderSource
	MaterialBlendMode   = pubgpu.MaterialBlendMode
	CustomFragInput     = pubgpu.CustomFragInput
	MaterialDesc        = pubgpu.MaterialDesc
	TextureFormat       = pubgpu.TextureFormat
	YCbCrColorSpace     = pubgpu.YCbCrColorSpace
	YCbCrRange          = pubgpu.YCbCrRange
	ExternalHandleKind  = pubgpu.ExternalHandleKind
	ExternalTextureDesc = pubgpu.ExternalTextureDesc
)

const (
	BackendSoftware = pubgpu.BackendSoftware
	BackendMetal    = pubgpu.BackendMetal
	BackendVulkan   = pubgpu.BackendVulkan
	BackendD3D12    = pubgpu.BackendD3D12

	MaterialBlendPremul = pubgpu.MaterialBlendPremul
	MaterialBlendOpaque = pubgpu.MaterialBlendOpaque
	MaterialBlendAdd    = pubgpu.MaterialBlendAdd

	TexFormatRGBA8Premul = pubgpu.TexFormatRGBA8Premul
	TexFormatBGRA8Premul = pubgpu.TexFormatBGRA8Premul
	TexFormatNV12        = pubgpu.TexFormatNV12
	TexFormatI420        = pubgpu.TexFormatI420

	YCbCrBT709  = pubgpu.YCbCrBT709
	YCbCrBT601  = pubgpu.YCbCrBT601
	YCbCrBT2020 = pubgpu.YCbCrBT2020

	YCbCrRangeLimited = pubgpu.YCbCrRangeLimited
	YCbCrRangeFull    = pubgpu.YCbCrRangeFull

	ExternalHandleNone           = pubgpu.ExternalHandleNone
	ExternalHandleIOSurface      = pubgpu.ExternalHandleIOSurface
	ExternalHandleMTLTexture     = pubgpu.ExternalHandleMTLTexture
	ExternalHandleDMABuf         = pubgpu.ExternalHandleDMABuf
	ExternalHandleVkImage        = pubgpu.ExternalHandleVkImage
	ExternalHandleDXGIShared     = pubgpu.ExternalHandleDXGIShared
	ExternalHandleSoftwareBuffer = pubgpu.ExternalHandleSoftwareBuffer
)
