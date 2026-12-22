+++
title = "External Textures, GPU Backends, and Performance Reference"
nav_title = "External Textures & Backends"
description = "Exhaustive API and architecture reference for gfx/gpu ExternalTextureDesc, formats and cross-queue sync, ui.Texture/TextureOpts, internal/gfx/gpu FrameStats and Caps, backend matrix, SelectSceneCullMode, RDGCompiler, DirtyGrid, Node.Cache, and 9-phase frame triage."
+++

# External Textures, GPU Backends, and Performance Reference

`ekesti.dev/etch/gfx/gpu` :badge[L0]{variant="important"} :badge[CGO_ENABLED=0]{variant="accent"} · `ekesti.dev/etch/ui` :badge[L2]{variant="info"} · [External Textures Guide](/guides/graphics-and-shaders/external-textures-gpu-io) · [Backends and Performance Guide](/guides/graphics-and-shaders/backends-and-performance)

Zero-copy inbound GPU texture interop (`gfx/gpu` + `ui.Texture`), plus verified backend capabilities, culling thresholds, `RDGCompiler` lowering invariants, `DirtyGrid` partial damage, opt-in `Node.Cache` layer caching, and 9-phase frame triage.

::callout
+++
type = "note"
title = "Public vs internal/gfx/gpu boundary"
+++
`ExternalTextureDesc`, `ExternalHandleKind`, `TextureFormat`, `YCbCrColorSpace`, `YCbCrRange`, `BackendKind`, and `TextureHandle` are public stable 1.x API in **`ekesti.dev/etch/gfx/gpu`**.
`Caps`, `FrameStats`, `RDGCompiler`, `RDGPlan`, `Renderer`, `FrameWaiter`, `SceneUploadTracker`, `DirtyGrid`, `SelectSceneCullMode`, and `PagedAtlas` live in **`internal/gfx/*`** and **`internal/rt`** :badge[Internal]{variant="danger"} — documented here for predictable performance tuning and `etch ctl` telemetry triage, not direct import.
::

## Decision Matrices

### Texture Display Path

| Requirement | API | Notes |
| :--- | :--- | :--- |
| Declarative video/camera/3D viewport widget | `ui.Texture(c, handle, ui.TextureOpts{...})` | Supports `ImageFit`, `Radius` (`ClipRounded`), `Tint`, `FilterNearest`, `Alt`. |
| Drawing an external texture inside `Node.Draw` / `DrawOver` | `cv.DrawTexture(dst, handle, uv, tint, radius, filterNearest)` | Emits into the node's retained `Canvas` segment. |
| Sampling up to 4 external textures in WGSL (LUTs, YUV grading, masks) | `ui.ShaderOpts{Tex0..Tex3}` + `etch_sample` / `etch_sample_nv12` / `etch_sample_i420` | Up to `gpu.MaxCustomTextures` (**4**) slots per draw; see [WGSL Shaders](/reference/graphics/shaders-wgsl). |

### Opt-In L0 Layer Caching (`Node.Cache`)

| Mode | Best For | Reuse / Invalidation | Auto-Bypass Conditions |
| :--- | :--- | :--- | :--- |
| Uncached (default, `ui.CacheNone`) | Simple 1–5 node elements, text inputs, subtrees whose interior animates every frame | Retained segments + `DirtyGrid` partial damage | N/A |
| `h.Cache()` (`ui.CacheLayer`) | Complex static cards/panels translating, fading, or scrolling in bulk | Reused on pure outer translation, outer opacity/blend/color-filter, and enclosing non-clipping axis-aligned clips; requires exact physical pixel size match; **keeps bitmap glyphs** | Zero bounds, rotation/shear/perspective, nested `BackdropFilters`/backdrop shader (`CustomBindBackdrop`), physical size `> 4096×4096` px |
| `h.Cache(ui.CacheScaled)` | Complex static subtrees that also smoothly scale (zoom, spring reveal) | Reuses cached bitmap with bilinear resampling while dimensions stay within **`[0.5x, 2.0x]`** (`CacheDimsMatch`); **keeps bitmap glyphs** (no vector outline snap) | Same bypasses as `CacheLayer`; capped at **64 entries** LRU / **120 idle frames** per renderer |

---

## `gfx/gpu` — External Textures and Pixel Formats

`ekesti.dev/etch/gfx/gpu` :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"}

### Full Public Surface

```go [gfx_gpu_external.go]
type BackendKind uint8

const (
	BackendSoftware BackendKind = iota // "software"
	BackendMetal                       // "metal"
	BackendVulkan                      // "vulkan"
	BackendD3D12                       // "d3d12"
)
func (b BackendKind) String() string

type TextureHandle struct { /* unexported; id uint16, gen uint32 */ }
func (h TextureHandle) Valid() bool

type ExternalHandleKind uint8

const (
	ExternalHandleNone ExternalHandleKind = iota // "none"
	ExternalHandleIOSurface                      // "iosurface"
	ExternalHandleMTLTexture                     // "mtl_texture"
	ExternalHandleDMABuf                         // "dma_buf"
	ExternalHandleVkImage                        // "vk_image"
	ExternalHandleDXGIShared                     // "dxgi_shared"
	ExternalHandleSoftwareBuffer                 // "software_buffer"
)
func (k ExternalHandleKind) String() string

type TextureFormat uint8

const (
	TexFormatRGBA8Premul TextureFormat = iota // "rgba8", 1 plane, 4 B/px
	TexFormatBGRA8Premul                      // "bgra8", 1 plane, 4 B/px
	TexFormatNV12                             // "nv12",  2 planes: Y (WxH) + interleaved CbCr ((W+1)/2 x (H+1)/2, 2 B/px)
	TexFormatI420                             // "i420",  3 planes: Y (WxH) + Cb/U + Cr/V ((W+1)/2 x (H+1)/2, 1 B/px each)
)
func (f TextureFormat) IsYCbCr() bool // true for NV12, I420
func (f TextureFormat) Planes() int   // 1 RGBA/BGRA, 2 NV12, 3 I420
func (f TextureFormat) String() string

type YCbCrColorSpace uint8 // YCbCrBT709 ("bt709"), YCbCrBT601 ("bt601"), YCbCrBT2020 ("bt2020") (+ String)
type YCbCrRange uint8      // YCbCrRangeLimited ("limited"), YCbCrRangeFull ("full") (+ String)

type ExternalTextureDesc struct {
	Kind          ExternalHandleKind
	Width, Height int
	Format        TextureFormat
	ColorSpace    YCbCrColorSpace
	Range         YCbCrRange
	BackendHint   BackendKind

	// Native GPU / OS handles (zero-copy interop)
	Handle      uintptr
	AuxHandle   uintptr
	FD          int32
	PlaneCount  int
	Strides     [4]uint32
	Offsets     [4]uint32
	DRMModifier uint64

	// Cross-queue / cross-device synchronization
	KeyedMutexKey uint64 // forward-compat; UNWIRED in 1.0
	HasKeyedMutex bool   // forward-compat; UNWIRED in 1.0
	SyncFence     uintptr
	SyncValue     uint64

	// Software / CPU buffer fallback planes
	CPUPixels       []byte
	CPUStride       int
	CPUChroma       []byte
	CPUChromaStride int
	CPUChromaV      []byte

	OnRelease func()
}
```

### `gpu.ExternalTextureDesc` Fields

::param-field
+++
name = "Kind"
type = "gpu.ExternalHandleKind"
lang = "go"
required = true
+++
Native GPU handle kind (`IOSurface`, `MTLTexture`, `DXGIShared`, `VkImage`, `DMABuf`) or portable `ExternalHandleSoftwareBuffer`.
::

::param-field
+++
name = "Width / Height"
type = "int"
lang = "go"
required = true
+++
Physical texel dimensions; both must be `> 0`.
::

::param-field
+++
name = "Format"
type = "gpu.TextureFormat"
lang = "go"
default = "gpu.TexFormatRGBA8Premul"
+++
`TexFormatRGBA8Premul`, `TexFormatBGRA8Premul`, `TexFormatNV12` (2-plane 4:2:0), or `TexFormatI420` (3-plane 4:2:0).
::

::param-field
+++
name = "ColorSpace / Range"
type = "gpu.YCbCrColorSpace / gpu.YCbCrRange"
lang = "go"
default = "gpu.YCbCrBT709 / gpu.YCbCrRangeLimited"
+++
YCbCr matrix (`BT709`, `BT601`, `BT2020`) and scaling (`Limited` `16..235`/`16..240` vs `Full` `0..255`). Identical math across all 4 backends.
::

::param-field
+++
name = "BackendHint"
type = "gpu.BackendKind"
lang = "go"
default = "gpu.BackendSoftware"
+++
Required for native D3D12/Vulkan fence interpretation (`BackendMetal`, `BackendD3D12`, `BackendVulkan`, `BackendSoftware`).
::

::param-field
+++
name = "Handle / AuxHandle"
type = "uintptr"
lang = "go"
+++
Primary native handle (`IOSurfaceRef`, `id<MTLTexture>`, DXGI NT `HANDLE`, or intra-process `VkImage`). On D3D12 and Vulkan `VkImage`, supply a stable non-zero `AuxHandle` UID so advancing `SyncValue` reuses the cached SRV / `VkImageView` without descriptor churn.
::

::param-field
+++
name = "FD / PlaneCount / Strides / Offsets / DRMModifier"
type = "int32 / int / [4]uint32 / uint64"
lang = "go"
+++
Linux DMA-BUF import fields (`FD >= 0`). `DRMModifier`, `Strides[0]`, and `Offsets[0]` apply when `VK_EXT_image_drm_format_modifier` is active.
::

::param-field
+++
name = "SyncFence / SyncValue"
type = "uintptr / uint64"
lang = "go"
+++
Cross-queue GPU wait primitive (`MTLSharedEvent`, shared NT `ID3D12Fence` handle, or timeline `VkSemaphore`) and wait value.
::

::param-field
+++
name = "HasKeyedMutex / KeyedMutexKey"
type = "bool / uint64"
lang = "go"
default = "false / 0"
+++
:badge[Caveated]{variant="warning"} Forward-compatibility fields for D3D12 keyed-mutex sync; **unwired in Etch 1.0**. Synchronize D3D12 producers with a shared `ID3D12Fence` via `SyncFence`/`SyncValue`.
::

::param-field
+++
name = "CPUPixels / CPUStride / CPUChroma / CPUChromaStride / CPUChromaV"
type = "[]byte / int"
lang = "go"
+++
CPU planes for `ExternalHandleSoftwareBuffer`. Zero strides default to tightly packed rows (`4*W` for RGBA/BGRA; `W` for Y; `2*ceil(W/2)` for NV12 CbCr; `ceil(W/2)` for I420 U/V). Validated strictly against `(rows-1)*stride + rowBytes`.
::

::param-field
+++
name = "OnRelease"
type = "func()"
lang = "go"
+++
Invoked outside registry locks once all in-flight GPU frames referencing this generation retire (fence completion or `inFlightRetireFrames = 3` frames), on surface `Close`, or **immediately on `RegisterTexture`/`UpdateTexture` validation/registry failure**.
::

### Per-Backend Native Handles, Formats, and Cross-Queue Sync

See [Native Platform Reference](/reference/platform/native) for `native/{macos,windows,linux}` device/queue/surface creation helpers.

| Backend | `Kind` | Native Handle & Reuse Key | Cross-Queue Sync Primitive | Supported Formats | Caveats |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Metal 3** | `ExternalHandleIOSurface` | `Handle`: `IOSurfaceRef` (ref-counted by backend) | `MTLSharedEvent` (`encodeWaitForEvent:value:`) | `RGBA8`, `BGRA8`, `NV12` (`420v`/`420f`), `I420` (`y420`/`f420`) | Use `native/macos.CreateIOSurface*` or `CVPixelBuffer`. |
| **Metal 3** | `ExternalHandleMTLTexture` | `Handle`: `id<MTLTexture>` (retained by backend) | `MTLSharedEvent` | `RGBA8`, `BGRA8` | Same `MTLDevice` (`native/macos.MetalDevice`). |
| **Direct3D 12** | `ExternalHandleDXGIShared` | `Handle`: NT shared `HANDLE` (`OpenSharedHandle`); `AuxHandle`: stable UID for SRV cache | Shared NT `ID3D12Fence` (`BackendHint: BackendD3D12`) | `RGBA8`, `BGRA8`, `NV12` | Rejects `I420`; `HasKeyedMutex` is **unwired in 1.0**. |
| **Vulkan 1.3** | `ExternalHandleVkImage` | `Handle`: intra-process `VkImage` (`SHADER_READ_ONLY_OPTIMAL`); `AuxHandle`: view cache key | Timeline `VkSemaphore` (`BackendHint: BackendVulkan`) | `RGBA8`, `BGRA8` | Share device via `native/linux.VulkanHandles`. |
| **Vulkan 1.3** | `ExternalHandleDMABuf` | `FD` (`>= 0`), `DRMModifier`, `Offsets[0]`, `Strides[0]` | Timeline `VkSemaphore` | `RGBA8`, `BGRA8` (single-plane only) | `vkImportMemoryFdInfoKHR` **takes ownership of `FD` on success** — pass a `dup()`'d FD if the producer retains it. |
| **All / CPU** | `ExternalHandleSoftwareBuffer` | `CPUPixels`, `CPUChroma`, `CPUChromaV` | Synchronous upload/sample | `RGBA8`, `BGRA8`, `NV12`, `I420` | Portable fallback across all 4 backends and `uitest`. |

### External Texture Lifecycle (`c.Resources()` / `*ui.Root`)

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `RegisterTexture` | `(desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)` | Validates dimensions and CPU planes, allocates a `uint16` slot (cap `65,535`, initial `Gen = 1`). Calls `desc.OnRelease()` on error. |
| `UpdateTexture` | `(h gpu.TextureHandle, desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)` | Swaps backing descriptor, bumps `Gen` (stale handles fail safely), queues previous `OnRelease` into the fence/3-frame retire ring, notifies watchers outside locks. |
| `DeleteTexture` | `(h gpu.TextureHandle) bool` | Generation-checked deletion; queues active `OnRelease` in the retire ring. |

*Outbound status:* Outbound export hooks (`OffscreenTargetExporter`, `ExportPassReader`, `RDGPassExport`) are internal-only in Etch 1.0.

---

## `ui.Texture` and `ui.TextureOpts`

`ekesti.dev/etch/ui` :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"}

```go [ui_texture.go]
func Texture(c *Ctx, tex gpu.TextureHandle, opts ...TextureOpts) Node

type TextureOpts struct {
	Fit                   ImageFit
	Tint                  Color
	Radius, Width, Height float32
	FilterNearest         bool
	Alt                   string
}
```

::param-field
+++
name = "Width / Height"
type = "float32"
lang = "go"
default = "0"
+++
Explicit DIP box size (applied via `.W(Px(Width))` / `.H(Px(Height))` when `> 0`).
::

::param-field
+++
name = "Fit"
type = "ui.ImageFit"
lang = "go"
default = "ui.ImageFitContain"
+++
Aspect-ratio fit against the texture's `ExternalTextureDesc.{Width,Height}` (`Contain`, `Cover`, `Fill`, `None`, `ScaleDown`).
::

::param-field
+++
name = "Radius"
type = "float32"
lang = "go"
default = "0"
+++
Uniform corner radius in DIPs; sets `.Radius(Radius).Clip(ui.ClipRounded)` when `> 0`.
::

::param-field
+++
name = "Tint"
type = "ui.Color"
lang = "go"
default = "ui.Color{} (untinted)"
+++
Premultiplied tint multiplier (`[1, 1, 1, 1]` when zero).
::

::param-field
+++
name = "FilterNearest"
type = "bool"
lang = "go"
default = "false"
+++
When `true`, sets `FlagFilterNearest` for crisp nearest-neighbor sampling (pixel art, diagnostic grids).
::

::param-field
+++
name = "Alt"
type = "string"
lang = "go"
default = '""'
+++
When non-empty, attaches `ui.Access{Role: input.RoleImage, Label: Alt}`.
::

---

## `internal/gfx/gpu.FrameStats` and `Caps`

:badge[Internal]{variant="danger"} Surfaced through DevTools, `etch ctl perf` / `frames` / `xray`, and `FrameStats` in `internal/gfx/gpu/caps.go`:

```go [internal_gfx_gpu_caps.go]
// Package internal/gfx/gpu (internal; do not import from application code)
const (
	DefaultMaxMemorylessDepth    uint8  = 4
	DefaultIMRScratchBudgetBytes uint32 = 2 << 20 // 2 MiB
)

type FrameStats struct {
	Draws             uint32
	Instances         uint32
	UploadedBytes     uint64 // near 0 during L1-only motion
	DamageRects       uint32
	BlurPasses        uint32
	CustomDraws       uint32
	StagedCopies      uint32
	CachedLayerHits   uint32
	CachedLayerMisses uint32
	PurgeableBytes    uint64
	CompileNS         int64
	EncodeNS          int64
	PresentNS         int64
	HostWaitNS        int64  // out-of-process display host IPC/ACK wait (excluded from app frame budget)
	FullDamage        bool
}
```

---

## Backend Capability Matrix and Recovery

Every cell below is verified against `Caps()` in `internal/gpu/{metal,d3d12,vulkan,software}`:

| Capability | Metal 3.0+ (macOS) | Direct3D 12 (Windows) | Vulkan 1.3 (Linux) | Software (CPU) |
| :--- | :--- | :--- | :--- | :--- |
| **Architecture** | TBDR (Apple Silicon UMA) / IMR (Intel) | IMR | IMR or TBDR | Deterministic CPU oracle |
| **RDG Lowering** | `TBDRMemoryless` (when `UnifiedMemory`, depth `<= 4`) | `IMRL2Scratch` (2 MiB / 2048² + per-group overflow) | `TBDRMemoryless` (`UseLocalRead`) when `LAZILY_ALLOCATED` + `local_read` + input-attachment; else `IMRL2Scratch` | CPU target stack (`MaxMemorylessDepth: 4`) |
| **`UnifiedMemory`** | `dev.hasUnifiedMemory` | `dev.isUMA` | `dev.unifiedMemory` | `true` |
| **`PartialDamage`** | `true` (`BufferAge`) | `true` (`Present1` dirty rects) | `true` (swapchain image age) | `false` |
| **`MemorylessStencil`** | `true` | `false` | `false` (uses `HasLazilyAllocated` for TBDR) | `false` |
| **`BackdropBlur` / `ComputeROIBlur`** | `true` / `true` | `true` / `true` | `true` / `true` | `true` / `true` (CPU ROI) |
| **`WideGamut`** | `r.wideGamut` | `r.wideGam` | `false` | `false` |
| **`NativeCompositor`** | `CAMetalLayer` + AppKit | `DirectComposition` (`dcomp.dll`) | Wayland (`wlx` / `xdg-shell`) | `false` |
| **`HasResidencySet`** | `dev.hasResidencySet` (macOS 15+) | `false` (descriptor heaps) | `false` (`vkImagePool` sub-alloc) | `false` |
| **`MaxTextureSize`** | `16384` | `16384` | `MaxImageDimension2D` (fallback `8192`) | `8192` |
| **`MaxInFlight` / `HardwareMSAA`** | `3` / `1` | `3` / `1` | `3` / `1` | `1` / `0` |
| **Diagnostic Env Vars** | `ETCH_METAL_STAGED_BLIT=1` | `ETCH_D3D12_DEBUG=1`, `ETCH_D3D12_SCISSORED_PER_GROUP=1`, `ETCH_D3D12_ROV=1` *(experimental)* | `ETCH_VK_VALIDATION=1` | N/A |

### Startup Probe Order and Device-Lost Fallback

- **Automatic probe order (`pref = "auto"`):** macOS `Metal → Vulkan → Software`; Windows `Direct3D 12 → Software`; Linux `Vulkan → Software`.
- **No desktop backend env var:** There is **no** `ETCH_BACKEND` or `ETCH_SOFTWARE` env var for desktop windows. Explicit backend selection exists only in `uitest.TestRootOpts.Backend` and `etch ctl screenshot --backend`.
- **First-frame safety net:** Any non-skipped GPU error before `firstPresented` switches that surface permanently to `Software`.
- **Single device-lost retry:** `ErrDeviceLost` increments `DeviceLostCount`, marks `DirtyGrid.MarkFull()` and `workScene.FullPoolDirty = true`, destroys the lost renderer, and retries GPU creation **once**; repeated failure falls back permanently to `Software`.

---

## Culling, RDG Lowering, `DirtyGrid`, and `Node.Cache`

### `SelectSceneCullMode` Thresholds (`internal/rt/dirty.go`, `internal/gfx/scene/cull.go`)

`rt.Surface` invokes `SelectSceneCullMode(caps, &workScene, areaFrac, s.motionActive.Load())` every rendered frame. Note that **`s.motionActive.Load()` is true for ANY continuous motion** (scroll, spring, pan, L2 follow-up), not only pan gestures.

| Threshold (`scene.CullThresholds`) | TBDR (`caps.MemorylessStencil == true`) | IMR (`caps.MemorylessStencil == false`) |
| :--- | :---: | :---: |
| `PanGPUMinItems` (when `hasActivePan` / motion active) | `256` | `256` |
| `PartialCPUMax` (`dirtyAreaFrac < 0.99`) | `1,000` | `5,000` |
| `FullCPUMax` (`dirtyAreaFrac >= 0.99`) | `1,000` | `1,000` |

Exact decision logic (`estVisible = int(float32(totalItems) * max(areaFrac, 0.01))`):
1. If `hasActivePan && totalItems >= PanGPUMinItems` → **`CullGPU`**.
2. Else if `dirtyAreaFrac < 0.99 && estVisible <= PartialCPUMax` → **`CullCPU`**.
3. Else if `dirtyAreaFrac >= 0.99 && (estVisible < FullCPUMax || totalItems < FullCPUMax)` → **`CullCPU`** *(strict `<`!)*.
4. Otherwise → **`CullGPU`**.

Both modes emit **Pass A** (opaque depth pre-pass for axis-aligned/unclipped opaque `KindRect` items) and **Pass B** (PSO-bucketed instanced draws). Custom shaders (`KindCustom`) always execute on the CPU draw-list path for deterministic PSO and texture ordering.

### `RDGCompiler` Lowering (`internal/gfx/gpu/rdg.go`)

`RDGCompiler.Compile` lowers `GPUScene` into a linear `RDGPlan` across **7 `RDGPassKind`s** (`RDGPassGPUCull`, `RDGPassMainRender`, `RDGPassLayerPush`, `RDGPassLayerPop`, `RDGPassScratchGroup`, `RDGPassComputeROIBlur`, `RDGPassExport`) with zero steady-state heap allocations:

- **No-op `LayerOpPush` elision (both TBDR and IMR):** Elides paired `LayerOpPush`/`Pop` when `CacheKey == 0`, `Opacity >= 1 - 1e-4`, `BlendNormal`, `MaskNone`, `BlurRadius <= 0`, `EffectPad == 0`, `ColorFilter[3] == 0`, and no direct child `LayerOpMaskBegin`.
- **Nested offscreen RT non-memoryless invariant (`rdg.go:252-265`):** TBDR memoryless lowering applies **only** when:
  ```go
  memless := parentMemless && cacheKey == 0 && dst.Mode == RDGLowerTBDRMemoryless &&
      len(c.stack)+1 <= int(caps.MaxMemorylessDepth) && op.EffectPad == 0 && !hasBlur
  ```
  Memoryless attachments exist strictly inside the main framebuffer render pass (`parentMemless == true`). Any child layer nested inside a non-memoryless offscreen RT (cached layer, blurred layer, or overflow layer) **never** lowers as TBDR memoryless — it renders offscreen and composites into its parent RT.
- **IMR scratch atlas & feedback prevention:** Top-level non-memoryless layers pack into a reusable **`2048 × 2048`** scratch atlas capped at **`DefaultIMRScratchBudgetBytes = 2 MiB`**. Nested offscreen layers (`nestedIMR`) and atlas overflows spill to scissored per-group RTs (`UseScissoredPerGroup = true`) to prevent scratch read/write feedback loops.
- **Pixel-grid snapping (`clampAndPixels`):** Rounds offscreen ROIs outward to integer physical pixels so settling opacity/filter layers composite 1:1 with zero subpixel shimmer.
- **Pass optimizations:** `coalesceScratchPasses` batches consecutive non-overlapping top-level scratch renders before compositing; `hoistScratchPrePasses` moves independent top-level ScratchRT pre-passes before `MainRender(mainFB)` (explicitly skipping memoryless and scissored/cached passes) to avoid mid-frame mainFB Store+Load flushes.
- **`ComputeROIBlur`:** Pads blur bounds by `ceil(BlurRadius * 3)` DIPs, clamps to viewport/ancestor ROI, and supports progressive directional blur (`ProgDir`, `ProgStartFrac`).

### `DirtyGrid` Partial Damage (`internal/rt/dirty.go`)

- Inflates each marked rect by **1 DIP**, clamps to viewport, and merges rects within **`dirtyMergePadDIP = 16.0` DIPs** into at most **`maxDirtyRects = 4`** disjoint rectangles (on overflow, merges the pair minimizing wasted union area `u.Area - a.Area - b.Area`).
- Retains **`dirtyRingLen = 4`** historical frames and unions the prior `BufferAge - 1` frames with current pending damage in `Resolve(bufferAge, dst)`.
- **55% full-frame cutoff:** Promotes to full-frame render when merged damage reaches **`>= 55%`** (`sum / vpArea >= 0.55`), `BufferAge == 0`, `BufferAge > 4`, viewport resized, or a non-`ExportOnly` export pass is active.

### Incremental Pool and Atlas Uploads

- **`SceneUploadTracker` (`internal/gfx/gpu/scene_upload.go`):** Chooses `SceneUploadPatchOnly` (L1 animated slots only), `SceneUploadDelta` (`DirtyItemRanges` / `BoundRanges` / `GlyphRanges` + append-only curve/metric tails), or `SceneUploadFull` across up to 4 in-flight slots.
- **`PagedAtlas` (`internal/gfx/atlas/paged.go`):** Three shelf-packed atlases (`AtlasMask`, `AtlasShape`, `AtlasColor`), `InitialSize = 256` px, `MaxPageSize = 1024` px, default `MaxPages = 16`, hard cap **`MaxPages = 64`**. Uploads only dirty `Page.Changes` sub-rects.

### `Node.Cache` (`ui.CacheNone` / `ui.CacheLayer` / `ui.CacheScaled`)

```go [ui_cache.go]
type CacheMode uint8

const (
	CacheNone   CacheMode = iota // default: uncached
	CacheLayer                   // exact physical pixel dimensions; reused on translate/opacity/blend/color-filter
	CacheScaled                  // bilinear resample across [0.5x, 2.0x] physical dims
)

func (h Node) Cache(mode ...CacheMode) Node // no args => CacheLayer
```

- **Relative-space fingerprinting (`internal/rt/layer_cache.go`):** `syncCachedLayers` hashes local-space items, nested layers, relative transforms, glyph runs, images, custom shader bindings/uniforms, and active clips normalized to the cached layer's outer bounds and scale — ignoring outer translation, outer opacity/blend/color-filter, and enclosing non-clipping axis-aligned rect clips.
- **RDG execution & scale reuse:** Cached targets execute as persistent scissored per-group targets (`Persistent: true`, `UseScissoredPerGroup: true`, `SampleNearest: false` — **not** hoisted by `hoistScratchPrePasses`). `CacheDimsMatch` requires exact pixel dimensions for `CacheLayer` and permits **`[0.5x, 2.0x]`** (`want*2 >= cached && want <= cached*2`) with bilinear resampling for `CacheScaled`. `IsDescendantOfHitCache` skips child passes on cache hit.
- **Native bitmap glyphs preserved:** Axis-aligned `CacheLayer` and `CacheScaled` subtrees keep native OS font-smoothed `KindGlyphRun` bitmaps (no vector outline snap); rotated subtrees auto-bypass the cache and render vector outlines.
- **Auto-bypass (`LayerCacheBypass`):** Zero bounds, non-axis-aligned/sheared/perspective outer transform, any nested `LayerOpBackdrop`/`KindBackdrop`, any custom shader with `CustomBindBackdrop`, or rasterized dimensions **`> 4096 × 4096` physical px**.
- **Eviction:** Across all 4 backends (**Metal**, **D3D12**, **Vulkan**, **Software**), `cacheRTs` trims entries idle for **`>= 120` frames**, LRU-evicts when **`len(cacheRTs) > 64`**, and clears on residency drop / `App.OnMemoryWarning`. Verify hit ratio via `FrameStats.CachedLayerHits` / `CachedLayerMisses`.

---

## 9-Phase Frame Triage and Performance Guards

### Refresh-Rate Budgets

| Refresh | Total Budget | CPU Target | GPU Target |
| :---: | :---: | :---: | :---: |
| **60 Hz** | `16.67 ms` | `< 8 ms` | `< 6 ms` |
| **120 Hz** | `8.33 ms` | `< 4 ms` | `< 3 ms` |
| **240 Hz** | `4.17 ms` | `< 2 ms` | `< 1.5 ms` |

### 9-Phase Telemetry Triage Table

Every phase field below is queryable in `go tool etch ctl perf`, `summary`, `frames`, and `when` / `rule` predicates:

| Phase Field | Measures | Common Root Causes & Fixes |
| :--- | :--- | :--- |
| `phase.input_ms` | `HitIndex` hit-testing, `Router`, L2 event handlers | Blocking I/O or heavy compute in handlers. Move I/O to `ui.Task`; use O(1) `Ref.Focus()` instead of tree walks. |
| `phase.animate_ms` | `ChannelBank.StepAllWithClock`, `applyMetaToScene`, `RefreshHover` | Excess live channels or heavy `OnSettle` callbacks. Check `active_channels` in `etch ctl l1` / `xray`. |
| `phase.build_ms` | Dirty L2 scope builders & reconciliation | `root_rebuild: true` from root `State.Get`, `win.Update`, `Env()` churn, heavy-scope `Channel.Observe(c)`, or `WakeAfter` loops. Run `etch ctl warnings`, `callsites on`, `scopes`, `jank`. |
| `phase.layout_ms` | Flex/grid layout, text shaping, virtualization | `layout_cycle` (> 3 `OnLayout` passes), unvirtualized giant lists/docs, or oversized dirty scopes. Use `ui.For`/`ForN` (`ForOpts{UniformExtent}`), `TextSource`/`DocLayout`. |
| `phase.compile_ms` | Delta packing + `RDGCompiler.Compile` | Deep `Isolate` nesting (`> 4`), `full_damage` (`>= 55%`), high primitive count. Wrap live regions in tight `ui.Scope`s. |
| `phase.render_ms` | Resource/atlas/image sync + `gpu_encode_ms` | Compare against `gpu_encode_ms`, `UploadedBytes`, and `StagedCopies`. |
| `phase.gpu_encode_ms` | GPU command buffer encoding & uploads | `ImageCache` thrash (`> 128 MiB`), atlas churn, `scratch_rt_bytes > 2 MiB`, wide `BackdropFilters(FilterBlur(...))`, inline `WithSoftware` closures, or `Node.Cache` thrashing (> 64 entries / interior animating). |
| `phase.gpu_present_ms` | Drawable acquire & swapchain present wait | Overdraw, huge blur ROIs, live-resize `presentsWithTransaction`, VSync backpressure. Export Perfetto trace via `etch trace export`. |
| `phase.access_ms` | Accessibility tree diff & OS bridge | Unvirtualized huge lists (note: a11y flushes are throttled to 100 ms during motion). Virtualize via `ui.For`/`ForN` or `AccessVirtual`. |

### L2 Motion Performance Guards and Expression Pools

- **`l2_anim_heavy_scope` (`ui/dev_diag.go`):** Fires in dev/test when `Channel.Observe(c)` drives the root scope (`> 20` nodes on frame 1) or a child scope (`> 32` nodes, or `> 20` nodes taking `> 500 µs`) for `>= 3` consecutive animated frames (within `250 ms` gap). Leaf scopes `<= 20` nodes never warn.
- **`frequent_root_rebuild` (`ui/dev_diag.go`):** Fires when the root scope (`> 32` nodes) rebuilds `>= 10` times in `250 ms` without input or resize.
- **Reactive expression capacity (`ui/view.go`):** `ui.Mix` color expressions use a **root-wide deduplicated generational pool** (`colorExprSlotBits = 20`, up to **1,048,575 slots**, auto-swept on channel release). `Channel` expressions (`floatChanExprs`) grow dynamically indexed by `rt.ChannelID.Slot()`.
- **Frame `dt` clamp:** Motion frame delta `dt` clamps to **`[1 ms, 33 ms]`** so springs never explode after OS sleep or debugger pauses.

---

## Hard Invariants and Anti-Patterns

::callout
+++
type = "warning"
title = "GPU IO and performance anti-patterns"
+++
1. **Never assume `OnRelease` is synchronous or main-thread:** Producer buffers stay alive until the GPU completes its submission fence (or `inFlightRetireFrames = 3` frames). Always treat `OnRelease` as asynchronous and thread-safe.
2. **Never pass a bare DMA-BUF `FD` you still intend to close on Vulkan:** `vkImportMemoryFdInfoKHR` takes ownership of `FD` on success; `dup()` the descriptor first and close your copy only on error.
3. **Never rely on `HasKeyedMutex` in Etch 1.0:** It is unwired; use a shared NT `ID3D12Fence` (`SyncFence`/`SyncValue` + `BackendHint: BackendD3D12`).
4. **Do not cache tiny or internally animating subtrees with `Node.Cache()`:** Cache misses every frame waste offscreen RT passes and evict genuinely expensive static cards from the 64-entry LRU.
5. **Keep `Isolate` depth `<= 4` and top-level IMR scratch `<= 2 MiB`:** Deep isolated layers spill out of TBDR tile SRAM; large IMR scratch areas spill into per-group RTs.
::

## Debugging and Verification Hooks

- **Live telemetry & jank capture (`go tool etch ctl`):**
  - `go tool etch ctl perf` / `summary` — 9-phase P50/P95/max timings, `warnings_count`, `warning_codes`, `top_warning`.
  - `go tool etch ctl l1` / `xray` — `ChannelBank`, `RDGPlan` mode/passes, `CachedLayerHits`/`Misses`, `DamageRects`, `FullDamage`.
  - `go tool etch ctl memory` — `ImageCache`, `PagedAtlas`, GPU targets, arena, and Go heap.
  - `go tool etch ctl probe overlay damage` — live visual damage-rect overlay.
  - `go tool etch ctl when 'total_ms > 8.33ms' --once --do 'jank' --do 'screenshot --out jank.png'` — zero-alloc rule trigger on 120 Hz breach.
  - `go tool etch trace export trace.json -o trace.perfetto.json` & `go tool etch trace gen-test ...` — Perfetto timeline and deterministic `uitest` replay generation.
- **Headless CI verification (`ui/uitest`):** Run `tv.AssertNoDevWarnings(t)`, `tv.AssertAuditRebuildParity(t, ...)`, and `uitest.BackendSoftware` goldens with `CGO_ENABLED=0 go test ./...` and `CGO_ENABLED=1 go test -race ./...`. See [Diagnostics Reference](/reference/tooling/diagnostics) and [CTL Reference](/reference/tooling/ctl).
