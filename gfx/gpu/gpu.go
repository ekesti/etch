// Package gpu defines public, lightweight GPU resource handles and descriptors
// for images, external textures, and custom shader materials.
package gpu

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/gpubridge"
)

func init() {
	gpubridge.MakeImageHandle = func(id uint16, gen uint64) any { return ImageHandle{id: id, gen: gen} }
	gpubridge.ImageHandleParts = func(h any) (uint16, uint64) {
		v, _ := h.(ImageHandle)
		return v.id, v.gen
	}
	gpubridge.MakeTextureHandle = func(id uint16, gen uint32) any { return TextureHandle{id: id, gen: gen} }
	gpubridge.TextureHandleParts = func(h any) (uint16, uint32) {
		v, _ := h.(TextureHandle)
		return v.id, v.gen
	}
	gpubridge.MakeMaterialHandle = func(id uint16, gen uint32) any { return MaterialHandle{id: id, gen: gen} }
	gpubridge.MaterialHandleParts = func(h any) (uint16, uint32) {
		v, _ := h.(MaterialHandle)
		return v.id, v.gen
	}
	gpubridge.ShaderAssetMaterial = func(asset any) (any, uintptr, bool) {
		a, ok := asset.(ShaderAsset)
		if !ok || !a.Valid() {
			return MaterialDesc{}, 0, false
		}
		return a.toMaterialDesc(), a.softwareID, true
	}
}

// MaxCustomTextures is the maximum number of external textures bound to a single custom shader draw.
const MaxCustomTextures = 4

// FrameStats records compact, read-only per-frame GPU rendering telemetry.
type FrameStats struct {
	Draws             uint32
	Instances         uint32
	UploadedBytes     uint64
	DamageRects       uint32
	BlurPasses        uint32
	CustomDraws       uint32
	StagedCopies      uint32
	CachedLayerHits   uint32
	CachedLayerMisses uint32
	CacheLayerRejects uint32
	DroppedTextures   uint32
	PurgeableBytes    uint64
	CompileNS         int64
	EncodeNS          int64
	PresentNS         int64
	HostWaitNS        int64   // out-of-process display host IPC/ACK wait excluded from app frame budget
	CPUEncodeUS       float64 // CPU command encoding duration in microseconds
	GPUDurationUS     float64 // GPU execution duration in microseconds (0 when unavailable)
	FullDamage        bool
}

// BackendKind identifies a rendering backend implementation.
type BackendKind uint8

const (
	BackendSoftware BackendKind = iota
	BackendMetal
	BackendVulkan
	BackendD3D12
)

func (b BackendKind) String() string {
	switch b {
	case BackendSoftware:
		return "software"
	case BackendMetal:
		return "metal"
	case BackendVulkan:
		return "vulkan"
	case BackendD3D12:
		return "d3d12"
	default:
		return fmt.Sprintf("backend(%d)", b)
	}
}

// ImageHandle is a lightweight generational reference for a retained uploaded image.
type ImageHandle struct {
	id  uint16
	gen uint64
}

// Valid reports whether h references a non-zero image slot.
func (h ImageHandle) Valid() bool { return h.id != 0 }

// TextureHandle is a lightweight generational reference to a registered
// external GPU or cross-surface texture slot.
type TextureHandle struct {
	id  uint16
	gen uint32
}

// Valid reports whether h references a non-zero texture slot.
func (h TextureHandle) Valid() bool { return h.id != 0 }

// MaterialHandle is a lightweight generational reference to a registered
// custom shader material.
type MaterialHandle struct {
	id  uint16
	gen uint32
}

// Valid reports whether h references a non-zero material slot.
func (h MaterialHandle) Valid() bool { return h.id != 0 }

func (MaterialHandle) etchShaderSource() {}

// ShaderSource is a sealed interface implemented by both opaque AOT-compiled
// ShaderAsset values and manually registered MaterialHandle values.
type ShaderSource interface {
	Valid() bool
	etchShaderSource()
}

// CompiledPayload carries OS-specific AOT shader artifacts emitted into
// build-tagged shaders_<os>_gen.go files by the etch CLI. Application code
// should not construct or inspect this type directly.
type CompiledPayload struct {
	EntryPoint string // optional; defaults to "_etch_custom_fs"
	MTLLib     []byte // darwin: precompiled Metal library bytecode
	MSL        string // darwin: Metal Shading Language source (fallback if MTLLib is empty)
	SPIRV      []byte // linux/vulkan: SPIR-V fragment shader bytecode
	HLSL       string // windows/d3d12: HLSL SM 5.1 fragment shader source
	DXBC       []byte // windows/d3d12: precompiled DXBC bytecode (optional)
}

func (p CompiledPayload) hasAny() bool {
	return len(p.MTLLib) > 0 || p.MSL != "" || len(p.SPIRV) > 0 || p.HLSL != "" || len(p.DXBC) > 0
}

type shaderPayload struct {
	entryPoint string
	mtlLib     []byte
	msl        string
	spirv      []byte
	hlsl       string
	dxbc       []byte
}

// ShaderAsset is an opaque, immutable, backend-agnostic reference to an
// AOT-compiled custom shader. Application code passes ShaderAsset values
// directly to ui.Shader, ui.MaterialShader, Canvas.DrawShader, or Ctx.UseShader
// without managing GPU material lifecycles or backend shader formats.
type ShaderAsset struct {
	name            string
	hash            uint64
	blend           MaterialBlendMode
	expectsTextures int
	readsBackdrop   bool
	valid           bool
	payload         *shaderPayload
	softwareFrag    func(CustomFragInput) [4]float32
	softwareID      uintptr
}

func (ShaderAsset) etchShaderSource() {}

// NewCompiledShader constructs an opaque ShaderAsset from AOT-compiled shader
// artifacts emitted by the etch CLI.
func NewCompiledShader(
	name string,
	hash uint64,
	blend MaterialBlendMode,
	expectsTextures int,
	readsBackdrop bool,
	payload CompiledPayload,
) ShaderAsset {
	if name == "" && hash == 0 && !payload.hasAny() {
		return ShaderAsset{}
	}
	if expectsTextures < 0 {
		expectsTextures = 0
	} else if expectsTextures > MaxCustomTextures {
		expectsTextures = MaxCustomTextures
	}
	p := &shaderPayload{
		entryPoint: payload.EntryPoint,
		mtlLib:     bytes.Clone(payload.MTLLib),
		msl:        payload.MSL,
		spirv:      bytes.Clone(payload.SPIRV),
		hlsl:       payload.HLSL,
		dxbc:       bytes.Clone(payload.DXBC),
	}
	if hash == 0 {
		hash = hashCompiledShader(name, blend, expectsTextures, readsBackdrop, p)
	}
	return ShaderAsset{
		name:            name,
		hash:            hash,
		blend:           blend,
		expectsTextures: expectsTextures,
		readsBackdrop:   readsBackdrop,
		valid:           true,
		payload:         p,
	}
}

func hashCompiledShader(name string, blend MaterialBlendMode, expectsTextures int, readsBackdrop bool, p *shaderPayload) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	_, _ = h.Write([]byte(name))
	buf[0] = byte(blend)
	buf[1] = byte(expectsTextures)
	if readsBackdrop {
		buf[2] = 1
	}
	_, _ = h.Write(buf[:3])
	if p != nil {
		writeLenBytes := func(b []byte) {
			binary.LittleEndian.PutUint64(buf[:], uint64(len(b)))
			_, _ = h.Write(buf[:])
			_, _ = h.Write(b)
		}
		writeLenBytes([]byte(p.entryPoint))
		writeLenBytes(p.mtlLib)
		writeLenBytes([]byte(p.msl))
		writeLenBytes(p.spirv)
		writeLenBytes([]byte(p.hlsl))
		writeLenBytes(p.dxbc)
	}
	return h.Sum64()
}

func fragFuncIdentity(fn func(CustomFragInput) [4]float32) uintptr {
	if fn == nil {
		return 0
	}
	return *(*uintptr)(unsafe.Pointer(&fn))
}

// Name returns the shader's logical name.
func (a ShaderAsset) Name() string { return a.name }

// Valid reports whether a references a valid compiled shader asset.
func (a ShaderAsset) Valid() bool { return a.valid }

// Hash returns the shader's content hash.
func (a ShaderAsset) Hash() uint64 { return a.hash }

// BlendMode returns the shader's compositing blend mode.
func (a ShaderAsset) BlendMode() MaterialBlendMode { return a.blend }

// ExpectsTextures returns the advisory external texture count (0..4).
func (a ShaderAsset) ExpectsTextures() int { return a.expectsTextures }

// ReadsBackdrop reports whether the shader reads the rendered backdrop as tex0.
func (a ShaderAsset) ReadsBackdrop() bool { return a.readsBackdrop }

// WithSoftware returns a copy of a with a deterministic CPU software renderer
// fallback attached (or cleared when fn is nil).
func (a ShaderAsset) WithSoftware(fn func(CustomFragInput) [4]float32) ShaderAsset {
	if !a.valid {
		return ShaderAsset{}
	}
	a.softwareFrag = fn
	a.softwareID = fragFuncIdentity(fn)
	return a
}

func (a ShaderAsset) toMaterialDesc() MaterialDesc {
	ep := "_etch_custom_fs"
	var mtlLib, spirv, dxbc []byte
	var msl, hlsl string
	if a.payload != nil {
		if a.payload.entryPoint != "" {
			ep = a.payload.entryPoint
		}
		mtlLib = a.payload.mtlLib
		msl = a.payload.msl
		spirv = a.payload.spirv
		hlsl = a.payload.hlsl
		dxbc = a.payload.dxbc
	}
	return MaterialDesc{
		Name:            a.name,
		EntryPoint:      ep,
		BlendMode:       a.blend,
		ExpectsTextures: a.expectsTextures,
		ReadsBackdrop:   a.readsBackdrop,
		MSLSource:       msl,
		MTLLib:          mtlLib,
		SPIRV:           spirv,
		HLSLSource:      hlsl,
		DXIL:            dxbc,
		SoftwareFrag:    a.softwareFrag,
	}
}

// MaterialBlendMode selects how a custom material's premultiplied RGBA output is composited.
type MaterialBlendMode uint8

const (
	// MaterialBlendPremul composites src + dst*(1 - src.a) (standard premultiplied alpha).
	MaterialBlendPremul MaterialBlendMode = iota
	// MaterialBlendOpaque writes src directly over dst without blending.
	MaterialBlendOpaque
	// MaterialBlendAdd adds src + dst (additive lighting/glow).
	MaterialBlendAdd
)

func (m MaterialBlendMode) String() string {
	switch m {
	case MaterialBlendPremul:
		return "premul"
	case MaterialBlendOpaque:
		return "opaque"
	case MaterialBlendAdd:
		return "add"
	default:
		return fmt.Sprintf("blend(%d)", m)
	}
}

// CustomFragInput carries per-pixel inputs passed to MaterialDesc.SoftwareFrag
// and mirrors the portable GPU shader ABI across Metal, Vulkan, and D3D12.
// Callers constructing CustomFragInput or MaterialDesc should use keyed struct
// literals so future additive fields remain backwards-compatible.
type CustomFragInput struct {
	UV         [2]float32                    // normalized [0,1] across primitive bounds
	LocalPx    [2]float32                    // pixel offset from primitive top-left
	SizePx     [2]float32                    // primitive size in physical pixels
	Color      [4]float32                    // premultiplied tint * layer opacity
	U0         [4]float32                    // inline uniform vec4
	U1         [4]float32                    // secondary uniform vec4
	U2         [4]float32                    // tertiary uniform vec4
	SampleTex0 func(u, v float32) [4]float32 // samples bound Tex0 in premultiplied linear-sRGB RGBA (or zero)
	SampleTex1 func(u, v float32) [4]float32 // samples bound Tex1 in premultiplied linear-sRGB RGBA (or zero)
	SampleTex2 func(u, v float32) [4]float32 // samples bound Tex2 in premultiplied linear-sRGB RGBA (or zero)
	SampleTex3 func(u, v float32) [4]float32 // samples bound Tex3 in premultiplied linear-sRGB RGBA (or zero)
}

// MaterialDesc defines a low-level cross-backend custom shader material.
type MaterialDesc struct {
	Name            string
	EntryPoint      string // defaults to "etch_main"
	BlendMode       MaterialBlendMode
	ExpectsTextures int  // advisory count (0..4) for DevTools telemetry
	ReadsBackdrop   bool // samples the rendered backdrop as tex0

	// Metal (darwin): MSL source or precompiled .metallib bytecode.
	MSLSource string
	MTLLib    []byte

	// Vulkan (linux/darwin): precompiled SPIR-V fragment shader bytecode.
	SPIRV []byte

	// D3D12 (windows): HLSL SM 5.1+ source or precompiled DXBC/DXIL bytecode.
	HLSLSource string
	DXIL       []byte

	// Software: deterministic Go per-pixel reference implementation.
	SoftwareFrag func(in CustomFragInput) [4]float32

	// OnRelease is invoked strictly after in-flight GPU frames referencing this
	// generation have retired (or on Delete/Close).
	OnRelease func()
}

// TextureFormat identifies the pixel and plane organization of an external texture.
type TextureFormat uint8

const (
	TexFormatRGBA8Premul TextureFormat = iota
	TexFormatBGRA8Premul
	// TexFormatNV12 is bi-planar 4:2:0 YCbCr: plane 0 = Y (W x H, 1 byte/px),
	// plane 1 = interleaved CbCr ((W+1)/2 x (H+1)/2, 2 bytes/px).
	TexFormatNV12
	// TexFormatI420 is tri-planar 4:2:0 YCbCr: plane 0 = Y (W x H), plane 1 = Cb (U),
	// plane 2 = Cr (V); both chroma planes are (W+1)/2 x (H+1)/2 at 1 byte/px.
	TexFormatI420
)

// IsYCbCr reports whether f is a YCbCr format sampled through ColorSpace/Range.
func (f TextureFormat) IsYCbCr() bool { return f == TexFormatNV12 || f == TexFormatI420 }

// Planes returns the number of image planes of f (1 RGBA, 2 NV12, 3 I420).
func (f TextureFormat) Planes() int {
	switch f {
	case TexFormatNV12:
		return 2
	case TexFormatI420:
		return 3
	default:
		return 1
	}
}

func (f TextureFormat) String() string {
	switch f {
	case TexFormatRGBA8Premul:
		return "rgba8"
	case TexFormatBGRA8Premul:
		return "bgra8"
	case TexFormatNV12:
		return "nv12"
	case TexFormatI420:
		return "i420"
	default:
		return fmt.Sprintf("format(%d)", f)
	}
}

// YCbCrColorSpace selects the color matrix for planar/bi-planar YCbCr textures.
type YCbCrColorSpace uint8

const (
	YCbCrBT709 YCbCrColorSpace = iota
	YCbCrBT601
	YCbCrBT2020
)

func (c YCbCrColorSpace) String() string {
	switch c {
	case YCbCrBT709:
		return "bt709"
	case YCbCrBT601:
		return "bt601"
	case YCbCrBT2020:
		return "bt2020"
	default:
		return fmt.Sprintf("ycbcr(%d)", c)
	}
}

// YCbCrRange selects limited (video) or full-range sample scaling.
type YCbCrRange uint8

const (
	YCbCrRangeLimited YCbCrRange = iota
	YCbCrRangeFull
)

func (r YCbCrRange) String() string {
	switch r {
	case YCbCrRangeLimited:
		return "limited"
	case YCbCrRangeFull:
		return "full"
	default:
		return fmt.Sprintf("range(%d)", r)
	}
}

// ExternalHandleKind identifies the backing native/OS or CPU handle kind.
type ExternalHandleKind uint8

const (
	ExternalHandleNone ExternalHandleKind = iota
	ExternalHandleIOSurface
	ExternalHandleMTLTexture
	ExternalHandleDMABuf
	ExternalHandleVkImage
	ExternalHandleDXGIShared
	ExternalHandleSoftwareBuffer
)

func (k ExternalHandleKind) String() string {
	switch k {
	case ExternalHandleNone:
		return "none"
	case ExternalHandleIOSurface:
		return "iosurface"
	case ExternalHandleMTLTexture:
		return "mtl_texture"
	case ExternalHandleDMABuf:
		return "dma_buf"
	case ExternalHandleVkImage:
		return "vk_image"
	case ExternalHandleDXGIShared:
		return "dxgi_shared"
	case ExternalHandleSoftwareBuffer:
		return "software_buffer"
	default:
		return fmt.Sprintf("handle(%d)", k)
	}
}

// ExternalTextureDesc describes an externally produced or exported texture
// (native GPU handle, DMA-BUF/DXGI/IOSurface handle, or CPU buffer fallback).
type ExternalTextureDesc struct {
	Kind        ExternalHandleKind
	Width       int
	Height      int
	Format      TextureFormat
	ColorSpace  YCbCrColorSpace
	Range       YCbCrRange
	BackendHint BackendKind

	// Native GPU / OS handles (zero-copy interop).
	Handle         uintptr
	AuxHandle      uintptr
	FD             int32
	PlaneFDs       [4]int32 // optional per-plane DMA-BUF FDs when HasPlaneFDs is true; otherwise all planes use FD
	HasPlaneFDs    bool     // selects PlaneFDs[i] per plane instead of shared FD (disambiguates FD 0)
	PlaneCount     int
	Strides        [4]uint32
	Offsets        [4]uint32
	DRMModifier    uint64
	HasDRMModifier bool // disambiguates explicit DRM_FORMAT_MOD_LINEAR (0) from "no modifier"

	// Cross-queue / cross-device synchronization hints.
	KeyedMutexKey uint64
	HasKeyedMutex bool
	SyncFence     uintptr
	SyncValue     uint64

	// Software / CPU buffer fallback planes.
	CPUPixels       []byte
	CPUStride       int
	CPUChroma       []byte
	CPUChromaStride int
	CPUChromaV      []byte

	// OnRelease is invoked strictly after in-flight GPU frames referencing this
	// generation have retired (or on Delete/Close).
	OnRelease func()
}
