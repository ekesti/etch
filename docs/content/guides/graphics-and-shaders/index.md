+++
title = "Graphics, Shaders, and GPU IO"
nav_title = "Graphics and Shaders"
description = "Unified zero-CGO GPU pipeline for retained 2D Canvas, LRU-cached images, pure-Go SVG, AOT WGSL fragment shaders, zero-copy external textures, and multi-backend performance."
collapsed = true
+++

# Graphics, Shaders, and GPU IO

Declarative UI nodes, vector paths, decoded bitmaps, external video/GPU textures, and custom WGSL fragment shaders all flow through one retained GPU scene pipeline :badge[L0]{variant="important"} :badge[CGO_ENABLED=0]{variant="accent"}. Application code stays backend-agnostic.

```lineform
title "Unified L0 Graphics Pipeline (CGO_ENABLED=0)"

row gap=2.5 align=center {
  col gap=1.5 align=stretch {
    ui: box "ui" detail="Canvas, Image, SVG, and declarative visual nodes"
    gfx: box "gfx/*" detail="geom, gpu handles, svg IR, and native text"
    wgsl: box "*.etch.wgsl" detail="AOT-compiled custom WGSL fragment shaders"
  }
  scene: box "GPUScene" fill=grid detail="Retained GPU scene with incremental dirty-range deltas"
  rdg: box "RDG Compiler" accent detail="Render Dependency Graph pass lowering and transient aliasing"
  group backends "Backends" badge="4 TARGETS" {
    col gap=1 align=stretch {
      mtl: box "Metal 3" fill=solid detail="macOS · TBDR"
      d3d: box "Direct3D 12" fill=solid detail="Windows · IMR"
      vk: box "Vulkan 1.3" fill=solid detail="Linux · IMR / TBDR"
      sw: box "Software" fill=hatch detail="Deterministic pure-Go CPU rasterizer"
    }
  }
}

ui -> scene
gfx -> scene
wgsl -> scene style=signal
scene -> rdg style=signal
rdg -> backends.mtl style=signal
rdg -> backends.d3d style=signal
rdg -> backends.vk style=signal
rdg -> backends.sw style=dashed
```

## Guides in This Section

:::cards{cols=2}
::card{title="Canvas, Images, and SVG" href="/guides/graphics-and-shaders/canvas-images-and-svg" badge="2D and Vector" description="Retained ui.Canvas drawing, 128 MiB LRU ImageCache, pure-Go gfx/svg compilation, and gfx/geom primitives."}
::
::card{title="Custom Shaders and AOT WGSL" href="/guides/graphics-and-shaders/shaders-wgsl-aot" badge="WGSL" description="Pure-Go gogpu/naga AOT pipeline: *.etch.wgsl directives, EtchFrag prelude, Params reflection, and WithSoftware."}
::
::card{title="External Textures and GPU IO" href="/guides/graphics-and-shaders/external-textures-gpu-io" badge="Zero-Copy" description="Inbound RGBA/BGRA/NV12/I420 textures, native handles and sync fences, shader slots Tex0..Tex3, and 3-frame retire rings."}
::
::card{title="GPU Backends and Performance" href="/guides/graphics-and-shaders/backends-and-performance" badge="120 Hz" description="Metal/D3D12/Vulkan/Software architectures, RDG lowering, dirty rects, culling thresholds, frame-budget triage, and device-loss recovery."}
::
:::

## Choosing a Primitive

| Use Case | API | Why |
| :--- | :--- | :--- |
| Chrome, borders, gradients, shadows, backdrop blur | `ui.Node` (`Bg`, `BgBrush`, `Border`, `Shadow`, `Material`, `BackdropFilters`) | Zero-rebuild L1 interactive/motion leasing and automatic dirty-rect tracking. |
| Charts, waveforms, vector overlays | `Node.Draw` / `Node.DrawOver` (`*ui.Canvas`) | Retained per-node segments; `ref.RequestDraw()` redraws without layout. |
| PNG/JPEG/WebP bitmaps and thumbnails | `c.Resources().UploadImage` / `UploadImageBytes` + `ui.Image` (+ `ui.Task` for async decode) | Managed **128 MiB** LRU `ImageCache` with pinning and eviction. |
| Icons, illustrations, themed diagrams | `svg.Parse` / `svg.ParseBasic` / `svg.NewDoc` + `ui.SVG` | Pure-Go DOM/CSS or programmatic compilation, cached stroke expansion, `EnvFg()`/`Interactive` color cascade, and GPU curve rendering. |
| Procedural effects, glass, color grading | `*.etch.wgsl` + `go tool etch shaders` + `ui.Shader` / `ui.MaterialShader` | AOT-compiled SPIR-V 1.6, MSL 3.0/`MTLLib`, and HLSL SM 5.1; zero runtime compiler bloat. |
| Video frames, camera feeds, external 3D surfaces | `c.Resources().RegisterTexture` / `UpdateTexture` + `ui.Texture` or `Tex0..Tex3` | Zero-copy native handle import with fence-gated `OnRelease`. |

## Public Packages

| Symbol | Import Path | Behavior |
| :--- | :--- | :--- |
| `ui` | `ekesti.dev/etch/ui` | Widgets and draw hooks (`Image`, `Texture`, `SVG`, `Shader`, `Node.Draw`/`DrawOver`), `Canvas`, `Brush`, `Shadow`, `Material`, and `c.Resources()`. |
| `geom` | `ekesti.dev/etch/gfx/geom` | `Point`, `Size`, `Insets`, `RectF`, and `Transform2D`. |
| `gpu` | `ekesti.dev/etch/gfx/gpu` | Generational handles, opaque `ShaderAsset` / `ShaderSource`, `MaterialDesc`, and `ExternalTextureDesc`. |
| `svg` | `ekesti.dev/etch/gfx/svg` | Pure-Go SVG parser, CSS cascade, path builder, stroke expander, and immutable `*svg.Doc`. |

::callout{type="note" title="Internal Packages"}
`internal/gfx/gpu` and `internal/gpu/{metal,d3d12,vulkan,software}` are engine internals — documented here strictly for performance and interop mental models, not direct import.
::
