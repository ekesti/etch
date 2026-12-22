+++
title = "Graphics and Shaders Reference"
nav_title = "Graphics & Shaders"
description = "Decision matrices, c.Resources() GPU store, hard uint16 slot caps, and API map for Etch's zero-CGO L0 graphics, Canvas, Image, SVG, WGSL shader, and external texture pipelines."
collapsed = true
+++

# Graphics and Shaders Reference

Authoritative L0/L2 graphics contract for Etch :badge[L0]{variant="important"} :badge[L2]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"}. Declarative `ui.Node` chrome, retained `ui.Canvas` geometry, LRU-cached bitmaps, pure-Go `gfx/svg` curves, AOT-compiled `*.etch.wgsl` shaders, and zero-copy external GPU textures all lower into one retained `GPUScene` compiled by `RDGCompiler` across **Metal 3**, **Direct3D 12**, **Vulkan 1.3**, and **Software**.

::callout
+++
type = "note"
title = "Where gfx/text lives"
+++
Native OS text shaping (`ekesti.dev/etch/gfx/text`: `System`, `Style`, `Params`, `Span`, `Layout`, `Source`, `DocLayout`, `GlyphPath`, `Boundaries`) is documented alongside `ui.Text`, `ui.Textf`, `ui.TextSource`, and `ui.RichText` in [Text and Typography Reference](/reference/core/text).
::

## Packages in This Section

| Package | Import Path | Tier / Safety | Reference Page |
| :--- | :--- | :--- | :--- |
| `geom` | `ekesti.dev/etch/gfx/geom` | :badge[L0]{variant="important"} :badge[Leaf]{variant="tip"} | [Geometry, Canvas, and Images](/reference/graphics/geom-and-canvas) |
| `svg` | `ekesti.dev/etch/gfx/svg` | :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"} | [Pure-Go SVG](/reference/graphics/svg) |
| `gpu` | `ekesti.dev/etch/gfx/gpu` | :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"} | [WGSL Shaders](/reference/graphics/shaders-wgsl) · [External Textures and Backends](/reference/graphics/external-textures-and-backends) |
| `ui` (media & draw) | `ekesti.dev/etch/ui` | :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"} | `Canvas`, `Image`, `SVG`, `Shader`, `Texture`, `Material`, `Node.Cache`, `c.Resources()` |
| `text` | `ekesti.dev/etch/gfx/text` | :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"} | [Text and Typography Reference](/reference/core/text) |

:::cards{cols=2}
::card{title="Geometry, Canvas, and Images" href="/reference/graphics/geom-and-canvas" badge="gfx/geom · ui.Canvas · ui.Image" description="Complete gfx/geom primitives, retained ui.Canvas state stacks and draw ops, Ref.RequestDraw, ui.ImageOpts, UploadImage*/UpdateImage*, and 128 MiB LRU ImageCache."}
::
::card{title="Pure-Go SVG" href="/reference/graphics/svg" badge="gfx/svg · ui.SVG" description="Full gfx/svg parser, NewDoc builder, Path/Stroke/ExpandStroke cache, Align/Fit transforms, ui.SVGOpts, EnvFg/Interactive color cascade, and zero-opacity culling."}
::
::card{title="Custom Shaders (WGSL AOT)" href="/reference/graphics/shaders-wgsl" badge="*.etch.wgsl · gfx/gpu" description="Directives, EtchFrag prelude, sequential 12-float Params ABI, L1 UniformChannels, gpu.ShaderAsset/WithSoftware, MaterialDesc, ui.ShaderOpts, and go tool etch shaders."}
::
::card{title="External Textures and Backends" href="/reference/graphics/external-textures-and-backends" badge="GPU IO · RDG · Perf" description="ExternalTextureDesc, RGBA/BGRA/NV12/I420, per-backend handles and fences, ui.TextureOpts, FrameStats, backend Caps, culling thresholds, RDGCompiler, DirtyGrid, Node.Cache, and 9-phase triage."}
::
:::

## Choosing a Graphics Primitive

```lineform
@title "Graphics Primitive Selector (Stateless Scene vs c.Resources() Handles)"

col gap=1.4 align=center {
  need: box "Render Need" accent sub="L2 builder or Draw" detail="Select the narrowest primitive that satisfies your visual requirement"
  row gap=1.6 align=center {
    direct: group "Stateless Scene" badge="NO HANDLE" padding=0.7 {
      col gap=1.0 align=stretch {
        n_node: box "ui.Node" sub="Chrome · Blur · Clips" detail="Bg, BgBrush, Border, Shadow, Material, BackdropFilters; zero-rebuild L1 motion"
        n_canvas: box "ui.Canvas" sub="Retained 2D · Draw" detail="Node.Draw / DrawOver segments; Ref.RequestDraw() skips builder and layout"
        n_svg: box "ui.SVG" sub="Pure-Go · Curves" detail="Immutable *svg.Doc via Parse / ParseBasic / NewDoc; cached stroke expansion"
      }
    }
    col gap=2.0 align=stretch {
      scene: store "GPUScene -> RDG" accent fill=solid sub="4 L0 backends" detail="Metal 3, Direct3D 12, Vulkan 1.3, and Software Reference Oracle"
      res: store "c.Resources()" fill=dots sub="65,535 slots / reg" detail="Goroutine-safe ImageCache, MaterialRegistry, TextureRegistry, UseShader"
    }
    managed: group "Handle-Backed" badge="RESOURCES" padding=0.7 {
      col gap=1.0 align=stretch {
        n_img: box "ui.Image" sub="128 MiB LRU Bitmaps" detail="UploadImage* / UpdateImage* backed by per-surface ImageCache"
        n_shader: box "ui.Shader" sub="AOT WGSL · Params" detail="*.etch.wgsl via etch shaders; 12-float Params, L1 UniformChannels, Tex0..Tex3"
        n_tex: box "ui.Texture" sub="Zero-Copy GPU IO" detail="RegisterTexture / UpdateTexture; IOSurface, DXGI, VkImage, DMABuf, CPU buffer"
      }
    }
  }
}

need#w -> direct#n:0.55 "stateless"
need#e -> managed#n:0.55 "handles"
[direct.n_node#e, direct.n_canvas#e, direct.n_svg#e] -> scene#w style=signal
[managed.n_img#w, managed.n_shader#w, managed.n_tex#w] -> res#e
res#n -> scene#s "handles" style=signal
```

| Use Case | Primitive | Handle Lifecycle | L1 Zero-Rebuild Path | Sharp Corner / Boundary |
| :--- | :--- | :--- | :--- | :--- |
| Backgrounds, gradients, borders, squircles, shadows, glass, backdrop blur | `ui.Node` (`Bg`, `BgBrush`, `Border`, `Shadow`, `Material`, `BackdropFilters`) | None (arena-owned) | `Bind()`, `Interactive`, `Animate`, `Mix` | Always prefer over `Canvas` for UI chrome; see [Styling and Chrome](/reference/core/styling-and-chrome). |
| Charts, waveforms, vector overlays, custom compositing | `Node.Draw` / `Node.DrawOver` (`*ui.Canvas`) | None (per-node retained segment) | `Ref.RequestDraw()` skips L2 builder & layout | Circular SDF only on `FillRoundedRect`/`PushRoundedClip`; balance every `Push*`/`Pop*`. |
| Decoded PNG/JPEG/WebP rasters, thumbnails, dynamic CPU bitmaps | `ui.Image` + `c.Resources().UploadImage*` / `UpdateImage*` | `gpu.ImageHandle` (delete in `ui.Use[T].Dispose()`) | `UpdateImage*` swaps pixels in place (0 L2 rebuilds) | Managed by **128 MiB** LRU `ImageCache`; never call `UploadImage` inside a builder. |
| Icons, illustrations, dark-aware themed vectors | `ui.SVG` + `gfx/svg` (`Parse` / `ParseBasic` / `NewDoc`) | Immutable `*svg.Doc` (parse once at init) | `EnvFg()` / `.Fg()` / `Mix` / `Interactive.Fg` / `Animate` `AnimFg` | Zero-opacity ops cull unless dynamic L1 color binding sets `PreserveDynamicPaint`. |
| Custom fragment effects, glass tinting, YUV grading, procedural fills | `ui.Shader` / `ui.MaterialShader` / `Canvas.DrawShader` + `*.etch.wgsl` | Auto-cached `gpu.ShaderAsset` (or manual `MaterialHandle`) | `ShaderOpts.UniformChannels` patches slots `0..11` in L1 | Must return **premultiplied linear-sRGB**; never pass inline closures to `WithSoftware`. |
| Hardware video decode, camera feeds, embedded 3D viewports, live framebuffers | `ui.Texture` / `ShaderOpts.Tex0..Tex3` + `c.Resources().RegisterTexture` | `gpu.TextureHandle` (`UpdateTexture` / `DeleteTexture`) | `UpdateTexture` swaps frame + bumps generation | `OnRelease` runs after GPU fence or 3-frame retire ring; `HasKeyedMutex` is unwired in 1.0. |

## GPU Resource Facade (`c.Resources()` / `*ui.Root`)

`ui.Resources` :badge[Goroutine-safe]{variant="tip"} is returned by `c.Resources()` during any build pass and is implemented directly by `*ui.Root`. Unlike `*ui.Ctx`, a captured `ui.Resources` value is safe to retain across frames, invoke from `ui.Task` background goroutines, and call from `ui.Use[T]` `Dispose()` / `Close()` hooks until the owning `*ui.Root` detaches.

```go [ui_resources.go]
type Resources interface {
	// Images (128 MiB LRU ImageCache, 65,535 uint16 slots)
	UploadImage(img image.Image) (gpu.ImageHandle, error)
	UploadImageBytes(w, h int, data []byte, format gpu.TextureFormat) (gpu.ImageHandle, error)
	UpdateImage(h gpu.ImageHandle, img image.Image) error
	UpdateImageBytes(h gpu.ImageHandle, w, hgt int, data []byte, format gpu.TextureFormat) error
	DeleteImage(h gpu.ImageHandle) bool

	// Custom Shaders & Materials (MaterialRegistry, 65,535 uint16 slots, 3-frame retire ring)
	UseShader(asset gpu.ShaderAsset) gpu.MaterialHandle
	RegisterMaterial(desc gpu.MaterialDesc) (gpu.MaterialHandle, error)
	UpdateMaterial(h gpu.MaterialHandle, desc gpu.MaterialDesc) (gpu.MaterialHandle, error)
	DeleteMaterial(h gpu.MaterialHandle) bool

	// External Textures (TextureRegistry, 65,535 uint16 slots, fence / 3-frame retire ring)
	RegisterTexture(desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)
	UpdateTexture(h gpu.TextureHandle, desc gpu.ExternalTextureDesc) (gpu.TextureHandle, error)
	DeleteTexture(h gpu.TextureHandle) bool
}

func (c *Ctx) Resources() Resources // returns nil when c is nil or owning Root is detached
```

## Hard GPU Slot Caps and Engine Budgets

All public handle IDs (`ImageHandle`, `TextureHandle`, `MaterialHandle`) and `shaderAssetSlots` use non-zero `uint16` indices (`1..65535`). Every limit below is verified against `ui/`, `gfx/gpu/`, `internal/gfx/`, and `internal/gpu/`.

| Resource / Subsystem | Scope | Cap / Default | Overflow / Eviction Behavior |
| :--- | :--- | :--- | :--- |
| `ImageCache` slots & budget | Per surface | **65,535** slots · **128 MiB** (`DefaultImageCacheBudget`) | Evicts unpinned LRU entries (volatile first); fails if all `uint16` IDs are live. |
| `TextureRegistry` slots | Per surface | **65,535** slots · **3-frame** / fence retire ring | Returns `"registry closed or full"` and calls `desc.OnRelease()` immediately. |
| `MaterialRegistry` slots | Per surface | **65,535** slots · **3-frame** retire ring | Returns `"registry closed or full"` and calls `desc.OnRelease()` immediately. |
| `shaderAssetSlots` | **Process-global** | **65,535** distinct `(hash, swID, meta)` keys | Returns invalid slot `0` — never pass inline closures to `WithSoftware`. |
| Custom shader textures (`gpu.MaxCustomTextures`) | Per draw item | **4** (`Tex0..Tex3`) | `etch_sample(idx, uv)` returns `vec4(0.0)` outside `0..3`. |
| Custom shader uniforms (`struct Params`) | Per draw item | **12 floats (48 B)** (`u0`, `u1`, `u2`) | Compile error in `etch shaders` when total slots `> 12`. |
| Custom shader clip chain (`_etch_eval_clip_chain`) | Per draw item | **16** nested ancestor clips | Clips beyond depth 16 are not evaluated in custom WGSL wrapper. |
| `svg.Op.ExpandStroke()` cache | Per `*svg.Doc` op | **8** distinct widths per op (`maxStrokeCacheWidthsPerOp`) | Lock-free atomic snapshot read; round-robin eviction on the 9th width. |
| Static cached layers (`Node.Cache` `cacheRTs`) | Per renderer | **64** entries · **120** idle frames · **4096×4096 px** max | LRU eviction `> 64`; idle trim at `>= 120` frames; `> 4096²` px auto-bypasses cache. |
| TBDR memoryless layer depth | Per frame (Metal UMA / Vulkan local-read) | **4** (`DefaultMaxMemorylessDepth`) | Deeper layers or children inside non-memoryless RTs lower to offscreen RTs. |
| IMR L2 scratch atlas | Per frame (D3D12 / IMR Vulkan) | **2 MiB** (`DefaultIMRScratchBudgetBytes`) · **2048×2048 px** | Overflow or nested offscreen layers spill to scissored per-group RTs. |
| `PagedAtlas` (Mask / Shape / Color) | Per surface | `256` px init → `1024` px max · **16** default / **64** hard max pages | Uploads only dirty `Page.Changes` sub-rects. |
| `DirtyGrid` partial damage | Per surface | **4** disjoint rects · **4**-frame `BufferAge` ring · **55%** cutoff | `>= 55%` viewport damage, resize, or `BufferAge` `0` / `> 4` switches to full frame. |

## Hard Invariants and Anti-Patterns

::callout
+++
type = "warning"
title = "Lifecycle and allocation traps across all graphics APIs"
+++
- **Attach before uploading on `*ui.Root`:** Calling `root.UploadImage*`, `root.RegisterTexture`, or `root.RegisterMaterial` before `etch.NewWindow` attaches `root.Content()` fails with `errViewNotAttached` (and immediately invokes `desc.OnRelease()`).
- **Never retain `*ui.Ctx` or `*ui.Canvas` across frames:** Capture `res := c.Resources()` during build for `ui.Task` workers and `ui.Use[T]` `Dispose()` hooks.
- **Zero-value handles are invalid:** Always guard with `h.Valid()` before passing handles to `ui.Image`, `ui.Texture`, `ui.Shader`, or `Canvas.Draw*`.
- **Premultiplied alpha everywhere:** `ui.Color` (20 B premultiplied extended-sRGB), `TexFormatRGBA8Premul`/`BGRA8Premul`, and default `blend=premul` `*.etch.wgsl` shaders all require premultiplied channels (`rgb <= a`).
- **Internal GPU packages are not public API:** `Caps`, `RDGCompiler`, `RDGPlan`, `Renderer`, `FrameStats`, `ImageCache`, `TextureRegistry`, and `MaterialRegistry` live in `internal/gfx/gpu`, **not** `ekesti.dev/etch/gfx/gpu`.
::

## Debugging and Verification Hooks

- **Live GPU inspection (`go tool etch ctl`):**
  - `go tool etch ctl xray` — live `GPUScene` pool sizes, `ChannelBank`, and RDG pass breakdown.
  - `go tool etch ctl pixel <x> <y>` — sampled RGBA plus the exact `GPUScene` primitive stack and hit node at `(x, y)`.
  - `go tool etch ctl memory` — atlas pages, `ImageCache` bytes, GPU targets, arena, and Go heap snapshot.
  - `go tool etch ctl perf` / `summary` — P50/P95/max 9-phase frame timings plus `warnings_count` and `warning_codes`.
  - `go tool etch ctl screenshot --out frame.png` — render PNG capture of the live surface or a specific node ID.
- **Headless verification (`ekesti.dev/etch/ui/uitest`):**
  - Use `uitest.BackendSoftware` for deterministic pure-Go pixel parity (`tv.Screenshot()`, `tv.Readback()`, `tv.AssertGolden(t, name)`).
  - Run `go tool etch shaders` before raw `go test` whenever any `*.etch.wgsl` file changes.

See [External Textures and Backends](/reference/graphics/external-textures-and-backends) for full `FrameStats`, backend capability matrices, and 9-phase frame triage, and [CLI Reference](/reference/tooling/cli) / [CTL Reference](/reference/tooling/ctl) / [UITest Reference](/reference/tooling/uitest) for tooling details.
