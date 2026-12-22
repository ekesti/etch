+++
title = "External Textures and GPU IO"
nav_title = "External Textures"
description = "Zero-copy inbound GPU textures (IOSurface, MTLTexture, DXGIShared, VkImage, DMABuf, SoftwareBuffer), fence-gated buffer recycling, per-backend handle topology, and display recipes."
+++

# External Textures and GPU IO

Composite externally produced frames :badge[L0]{variant="important"} :badge[GPU IO]{variant="info"} — hardware video decode, camera capture, embedded 3D viewports, or live CPU framebuffers — inside Etch widgets or custom WGSL shaders with **zero pixel copies** on native GPU handles and **fence-gated buffer recycling**.

For the complete `gpu.ExternalTextureDesc` field reference, `TextureFormat` plane math (`RGBA8Premul`, `BGRA8Premul`, `NV12`, `I420`), `ui.TextureOpts`, and `RegisterTexture` / `UpdateTexture` / `DeleteTexture` signatures, see [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends).

## Zero-Copy Import and Fence-Gated Retirement

External video and 3D producers recycle a small ring of surfaces (typically 2–4 buffers). Reusing a surface while the GPU is still sampling it causes tearing or corruption. Etch solves this with two guarantees on `c.Resources()` / `*ui.Root`:

1. **Generational handles (`gpu.TextureHandle`):** `RegisterTexture` allocates one of up to **65,535** `uint16` slots; each `UpdateTexture` atomically swaps the backing descriptor and increments its `uint32` generation so stale handles fail safely.
2. **Fence-gated retirement (`OnRelease`):** When a frame is replaced or deleted, Etch holds the previous generation's `OnRelease` hook in a retire ring until the GPU signals completion on that submission's fence (or after `inFlightRetireFrames = 3` frames for fence-less CPU buffers). On registration or validation error, `desc.OnRelease()` runs immediately so producer buffers never leak.

```lineform
@title "Zero-Copy Import & Fence-Gated Retirement Timeline"

lanes size=[30, 0] {
  phase "Frame N (Import & Sample)" from=0 to=4.6 accent
  phase "Frame N+1 (Swap & Retire)" from=4.6 to=10.0

  prod: lane "Producer" {
    p1: bar "Update N" from=0 to=2.2 detail="Publishes native handle + sync fence"
    p2: bar "Update N+1" from=4.6 to=6.8 detail="Swaps descriptor without stalling GPU"
    p3: bar "OnRelease N" from=7.8 to=10.0 accent detail="Recycles buffer N strictly after CompleteFence"
  }
  reg: lane "Registry" {
    r1: bar "gen + 1" from=1.6 to=3.5 detail="Slot bound with generation counter"
    r2: bar "gen + 2" from=5.2 to=7.0 detail="Slot updated; stale handles fail safely"
  }
  gpu: lane "GPU Queue" {
    g1: bar "Wait & sample N" from=2.6 to=6.2 fill=solid detail="RetireOnFence(id, f) tracks in-flight use"
    g2: bar "CompleteFence" from=6.8 to=8.6 fill=solid detail="GPU finishes reading frame N"
  }
  ring: lane "Retire Ring" {
    ret: region "Hold N (fence / 3f)" from=4.8 to=8.2 detail="Buffer N stays live until GPU retires fence"
  }
}

prod.p1 -> reg.r1 -> gpu.g1 style=signal
prod.p2 -> reg.r2
gpu.g1 --> ring.ret
gpu.g2 -> prod.p3 style=signal
```

## Per-Backend Zero-Copy Handle and Sync Topology

Each OS backend imports its native handle directly into the rendering pipeline and waits on the producer's cross-queue fence before sampling. Pass a stable non-zero `AuxHandle` UID on D3D12 and Vulkan `VkImage` so advancing `SyncValue` reuses cached SRVs / `VkImageView`s without descriptor churn:

```lineform
@title "Per-Backend Zero-Copy Handle & Cross-Queue Sync Topology"

row gap=1.8 align=center {
  prods: group "OS & CPU Producers" badge="4 PATHS" {
    col gap=0.9 align=stretch {
      mtl: box "Metal 3 (macOS)" sub="IOSurface / MTLTexture\n+ MTLSharedEvent" detail="Supports RGBA8, BGRA8, NV12 (420v/420f), and I420 (y420/f420)"
      d3d: box "Direct3D 12 (Win)" sub="DXGIShared + AuxHandle\n+ ID3D12Fence" detail="RGBA8, BGRA8, NV12; HasKeyedMutex is unwired in 1.0"
      vk: box "Vulkan 1.3 (Linux)" sub="VkImage / DMABuf (dup FD)\n+ timeline VkSemaphore" detail="VkImage: RGBA8/BGRA8; DMABuf single-plane RGBA8/BGRA8"
      cpu: box "All / CPU Fallback" fill=hatch sub="SoftwareBuffer planes\nRGBA · BGRA · NV12 · I420" detail="Validated against (rows-1)*stride + rowBytes"
    }
  }
  reg: store "TextureRegistry" accent fill=dots sub="65,535 slots\nGen++ · Retire" detail="Fence / 3-frame retire ring + watcher notifications outside locks"
  disp: group "Display Sinks" badge="L2 / L0" {
    col gap=1.0 align=stretch {
      w: box "ui.Texture" fill=solid sub="Widget · ImageFit"
      cv: box "Canvas.DrawTexture" sub="Retained 2D draw"
      sh: box "WGSL Tex0..Tex3" sub="etch_sample / YUV"
    }
  }
}

[prods.mtl#e, prods.d3d#e, prods.vk#e] -> reg#w style=signal
prods.cpu#e --> reg#w
reg#e -> [disp.w#w, disp.cv#w, disp.sh#w] style=signal
```

## Displaying External Textures

:::tabs{group="display-texture" label="Displaying external textures"}
::tab{label="ui.Texture" value="widget" badge="Declarative"}
```go [texture_widget.go]
ui.Texture(c, videoTex, ui.TextureOpts{
	Width:         640,
	Height:        360,
	Fit:           ui.ImageFitContain,
	Radius:        12,
	FilterNearest: false,
	Alt:           "Live camera feed",
})
```
::
::tab{label="Canvas.DrawTexture" value="canvas" badge="Custom 2D"}
```go [canvas_texture.go]
ui.Box(c).Size(ui.Px(640), ui.Px(360)).Draw(func(cv *ui.Canvas, r geom.RectF) {
	cv.DrawTexture(r, videoTex, geom.RectF{W: 1, H: 1}, ui.Color{}, 8, false)
})
```
::
::tab{label="WGSL Tex0..Tex3" value="shader" badge="Max 4 Slots"}
Bind up to `gpu.MaxCustomTextures` (**4**) external textures via `ui.ShaderOpts` and sample with `etch_sample`, `etch_sample_nv12`, or `etch_sample_i420` (see [Custom Shaders and AOT WGSL](/guides/graphics-and-shaders/shaders-wgsl-aot)):

```go [shader_textures.go]
ui.Shader(c, fx.VideoGrade, ui.ShaderOpts{
	Width:    640,
	Height:   360,
	Radius:   12,
	Tex0:     lumaOrRGBATex,
	Tex1:     lutTex,
	Tex2:     overlayMaskTex,
	Tex3:     noiseTex,
	Uniforms: gradeParams.Uniforms(),
})
```
::
:::

## Producer Examples

:::tabs{group="texture-producer" label="External texture producer examples"}
::tab{label="macOS IOSurface" value="iosurface" badge="Metal"}
```go [video_iosurface_darwin.go]
cvPixelBufferRetain(pb)

nextHandle, err := root.UpdateTexture(texHandle, gpu.ExternalTextureDesc{
	Kind:        gpu.ExternalHandleIOSurface,
	Width:       width,
	Height:      height,
	Format:      gpu.TexFormatNV12,
	ColorSpace:  gpu.YCbCrBT709,
	Range:       gpu.YCbCrRangeLimited,
	BackendHint: gpu.BackendMetal,
	Handle:      ioSurfaceRef,
	SyncFence:   mtlSharedEventPtr,
	SyncValue:   frameFenceValue,
	OnRelease:   func() { cvPixelBufferRelease(pb) },
})
```
::
::tab{label="Windows D3D12 / DXGI" value="d3d12" badge="D3D12"}
```go [video_dxgi_windows.go]
import (
	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/native/windows"
)

shared := windows.CreateSharedTextureBGRA(width, height)
defer windows.ReleaseSharedTexture(shared)

desc := shared.ExternalTextureDesc() // ExternalHandleDXGIShared + BackendD3D12 + stable AuxHandle
desc.SyncFence = sharedFenceHandle
desc.SyncValue = frameFenceValue
tex, err := root.RegisterTexture(desc)
```
::
::tab{label="Portable CPU Buffer" value="software" badge="Cross-Platform"}
```go [video_cpu_buffer.go]
tex, err := c.Resources().RegisterTexture(gpu.ExternalTextureDesc{
	Kind:            gpu.ExternalHandleSoftwareBuffer,
	Width:           w,
	Height:          h,
	Format:          gpu.TexFormatNV12,
	ColorSpace:      gpu.YCbCrBT709,
	Range:           gpu.YCbCrRangeLimited,
	CPUPixels:       yPlane,
	CPUStride:       yStride,
	CPUChroma:       uvPlane,
	CPUChromaStride: uvStride,
	OnRelease:       func() { framePool.Put(frame) },
})
```
::
:::

## Practical Limitations and Outbound Status

::callout
+++
type = "note"
title = "Outbound texture export is internal-only in Etch 1.0"
+++
Inbound APIs (`RegisterTexture`, `UpdateTexture`, `DeleteTexture`, `ui.Texture`, `Canvas.DrawTexture`, `Tex0..Tex3`) are stable public 1.0 API. Outbound texture export (`OffscreenTargetExporter`, `ExportPassReader`, `RDGPassExport`) is internal-only in 1.0, powering offscreen compositing and [`go tool etch dev`](/guides/tooling-and-testing/live-mode-and-devtools).
::

Keep three platform rules in mind when wiring native producers (see the full matrix in [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends)):
- **Direct3D 12 `HasKeyedMutex` / `KeyedMutexKey` are unwired in 1.0:** Synchronize via a shared NT `ID3D12Fence` (`SyncFence` + `SyncValue` + `BackendHint: gpu.BackendD3D12`), and convert `I420` to `NV12` / `BGRA8Premul` or use `ExternalHandleSoftwareBuffer`.
- **Vulkan DMA-BUF takes ownership of `FD` on success:** `vkImportMemoryFdInfoKHR` consumes the descriptor; pass a `dup()`'d FD if your producer retains its handle, and close your copy only on error. DMA-BUF currently imports single-plane `RGBA8`/`BGRA8` only.
- **Never block or touch UI-thread state inside `OnRelease`:** `OnRelease` may fire from a GPU completion callback or render pass on any thread.
