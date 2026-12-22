+++
title = "Graphics, Shaders, and GPU IO"
nav_title = "Graphics and Shaders"
description = "Unified zero-CGO GPU pipeline for retained 2D Canvas, LRU-cached images, pure-Go SVG, AOT WGSL fragment shaders, zero-copy external textures, and multi-backend performance."
collapsed = true
+++

# Graphics, Shaders, and GPU IO

Declarative UI nodes, retained 2D vector canvases, decoded bitmaps, pure-Go SVGs, AOT-compiled WGSL fragment shaders, and zero-copy external textures all lower into one retained GPU scene pipeline :badge[L0]{variant="important"} :badge[CGO_ENABLED=0]{variant="accent"}. Application code stays backend-agnostic across **Metal 3**, **Direct3D 12**, **Vulkan 1.3**, and the deterministic **Software** renderer.

```lineform inspector
@title "Unified L0 Graphics Pipeline (CGO_ENABLED=0)"
@port_labels

@style gpu_backend { fill=solid }
@style hot { style=signal color=cyan }

row gap=2.3 align=center {
  col gap=1.3 align=stretch {
    ui: box "ui" sub="Canvas · Media" detail="Declarative chrome, Canvas segments, Image, SVG, Shader, and Texture"
    gfx: box "gfx/*" sub="geom · svg · text" detail="Pure-Go DIP geometry, handles, SVG IR, and native text shaping"
    wgsl: box "*.etch.wgsl" sub="AOT WGSL" detail="Compiled offline by go tool etch shaders (zero runtime compiler)"
  }
  scene: box "GPUScene" fill=grid sub="Retained pools\n& dirty spans" size=[8.0, 8.2] ports=[
    { id="ui", side=w, label="UI", along=0.2 },
    { id="gfx", side=w, label="IR", along=0.5 },
    { id="wgsl", side=w, label="PSO", along=0.8 },
    { id="out", side=e, label="plan", along=0.5 }
  ] detail="Single-authority CPU pools with incremental PoolEpoch dirty-range uploads"
  rdg: box "RDG Compiler" accent sub="Pass lowering\nTBDR / IMR" size=[8.8, 8.2] ports=[
    { id="mtl", side=e, label="MTL", along=0.16 },
    { id="d3d", side=e, label="D3D", along=0.39 },
    { id="vk", side=e, label="VK", along=0.62 },
    { id="sw", side=e, label="CPU", along=0.85 }
  ] detail="TBDR memoryless tile-SRAM vs IMR 2 MiB L2 scratch, ROI blur, and cached layers"
  backends: group "Backends" badge="4 TARGETS" {
    col gap=0.9 align=stretch {
      mtl: box "Metal 3" use=gpu_backend sub="macOS · TBDR" detail="Apple Silicon UMA memoryless tile-SRAM layers"
      d3d: box "Direct3D 12" use=gpu_backend sub="Windows · IMR" detail="2 MiB L2 scratch atlas + DirectComposition + Present1"
      vk: box "Vulkan 1.3" use=gpu_backend sub="Linux · IMR/TBDR" detail="Dynamic rendering + synchronization2 on Wayland"
      sw: box "Software" fill=hatch sub="Pure-Go CPU oracle" detail="Deterministic pixel oracle for ui/uitest & GPU fallback"
    }
  }
}

ui#e -> scene.ui id=w_ui
gfx#e -> scene.gfx id=w_gfx
wgsl#e -> scene.wgsl id=w_wgsl style=signal
scene.out -> rdg#w id=w_rdg use=hot
rdg.mtl -> backends.mtl#w id=w_mtl style=signal
rdg.d3d -> backends.d3d#w id=w_d3d style=signal
rdg.vk -> backends.vk#w id=w_vk style=signal
rdg.sw --> backends.sw#w id=w_sw
```

::callout
+++
type = "tip"
title = "Looking for exhaustive symbols, option fields, and engine thresholds?"
+++
These guides teach mental models, runnable recipes, and performance intuition. For complete API surfaces, `c.Resources()` slot caps, `ExternalTextureDesc` fields, backend capability matrices, and `RDGCompiler` / `DirtyGrid` / `Node.Cache` thresholds, see the [Graphics and Shaders Reference](/reference/graphics). For `gfx/text`, see the [Text and Typography Reference](/reference/core/text).
::

## Guides in This Section

:::cards{cols=2}
::card{title="Canvas, Images, and SVG" href="/guides/graphics-and-shaders/canvas-images-and-svg" badge="2D and Vector" description="Retained ui.Canvas drawing with Ref.RequestDraw, 128 MiB LRU ImageCache with async ui.Task decoding, and pure-Go gfx/svg icons."}
::
::card{title="Custom Shaders and AOT WGSL" href="/guides/graphics-and-shaders/shaders-wgsl-aot" badge="WGSL" description="Authoring *.etch.wgsl once, AOT gogpu/naga codegen, sequential 12-float Params, L1 UniformChannels, backdrop glass, and WithSoftware."}
::
::card{title="External Textures and GPU IO" href="/guides/graphics-and-shaders/external-textures-gpu-io" badge="Zero-Copy" description="Inbound RGBA/BGRA/NV12/I420 textures, native GPU handles and sync fences, shader slots Tex0..Tex3, and fence-gated retirement."}
::
::card{title="GPU Backends and Performance" href="/guides/graphics-and-shaders/backends-and-performance" badge="120 Hz" description="Metal, D3D12, Vulkan, and Software architectures, RDG lowering, DirtyGrid, Node.Cache, culling, profiling loops, and device-loss recovery."}
::
:::

## Picking the Right Primitive

Start with the highest-level primitive that fits your visual problem — lower-level escape hatches compose seamlessly inside the same tree:

- **UI chrome, gradients, squircles, shadows, glass, and blur:** Stay on declarative `ui.Node` modifiers (`Bg`, `BgBrush`, `Border`, `Shadow`, `Material`, `BackdropFilters`). You get L1 zero-rebuild hover/motion and automatic dirty rects for free; see [Styling and Chrome](/guides/core/styling-and-chrome).
- **Charts, waveforms, and custom 2D vectors:** Attach `Node.Draw` or `Node.DrawOver` (`*ui.Canvas`) and drive live updates with `ref.RequestDraw()` without running builders or layout.
- **Decoded raster images:** Upload via goroutine-safe `c.Resources().UploadImage` / `UploadImageBytes` inside `ui.Task`, update fixed-size dynamic bitmaps in place via `UpdateImage*`, and display with `ui.Image`.
- **Icons and scalable illustrations:** Parse `//go:embed` SVGs once at init (`svg.MustParseBasic` / `svg.MustParse`) or construct vectors directly with `svg.NewDoc`, then render via `ui.SVG` with automatic `EnvFg()` / `Interactive` color cascade.
- **Custom pixel effects and color grading:** Author `*.etch.wgsl`, run `go tool etch shaders`, and render with `ui.Shader`, `ui.MaterialShader`, or `Canvas.DrawShader`.
- **Live video, camera, or external 3D frames:** Register native handles or CPU buffers via `c.Resources().RegisterTexture` / `UpdateTexture` and display via `ui.Texture` or shader slots `Tex0..Tex3`.

See the full primitive decision matrix and `uint16` resource slot caps in [Graphics and Shaders Reference](/reference/graphics).
