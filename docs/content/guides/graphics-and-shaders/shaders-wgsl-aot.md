+++
title = "Custom Shaders and AOT WGSL"
nav_title = "Shaders (WGSL)"
description = "Etch's pure-Go gogpu/naga AOT WGSL shader pipeline: *.etch.wgsl authoring, directives, EtchFrag prelude, typed struct Params reflection, OS-build-tagged codegen, WithSoftware, and gpu.MaterialDesc."
+++

# Custom Shaders and AOT WGSL

Author fragment shaders once in standard W3C WGSL (`*.etch.wgsl`). `go tool etch shaders` compiles them ahead of time via pure-Go `gogpu/naga` :badge[CGO_ENABLED=0]{variant="accent"} into OS-build-tagged Go files with **zero runtime compiler bloat**.

```lineform
title "AOT WGSL Shader Compilation Pipeline (Only CLI Links naga)"

row gap=2.5 align=center {
  wgsl: box "*.etch.wgsl" detail="Standard W3C WGSL authored once with // etch:shader directives"
  col gap=1.8 align=stretch {
    naga: box "etch shaders" accent detail="Pure-Go gogpu/naga compiler; zero runtime shader compiler bloat"
    cache: store ".etch/cache" fill=dots detail="SHA-256 content-addressed cache with sub-ms hits"
  }
  group gen "OS-Tagged Go Payloads" badge="1 PER BIN" {
    col gap=1 align=stretch {
      msl: box "MSL 3.0 / MTLLib" detail="shaders_darwin_gen.go"
      hlsl: box "HLSL SM 5.1" detail="shaders_windows_gen.go"
      spv: box "SPIR-V 1.6" detail="shaders_linux_gen.go"
      cpu: box "WithSoftware" fill=hatch detail="Optional Go fallback function"
    }
  }
  group run "Target Backends" badge="RUNTIME" {
    col gap=1 align=stretch {
      metal: box "Metal 3" fill=solid detail="macOS"
      d3d: box "Direct3D 12" fill=solid detail="Windows · d3dcompiler_47.dll"
      vk: box "Vulkan 1.3" fill=solid detail="Linux"
      sw: box "Software" fill=hatch detail="uitest and CPU fallback"
    }
  }
}

wgsl -> naga style=signal
cache -> naga style=dashed
naga -> gen.msl style=signal
naga -> gen.hlsl style=signal
naga -> gen.spv style=signal
gen.msl -> run.metal style=signal
gen.hlsl -> run.d3d style=signal
gen.spv -> run.vk style=signal
gen.cpu -> run.sw style=dashed
```

## Quick Start

::::steps
:::step{title="Author a *.etch.wgsl file"}
```wgsl [fx/brand_glow.etch.wgsl]
// etch:shader name=brand_glow blend=premul textures=0 backdrop=false

struct Params {
    time: f32,
    intensity: f32,
    accent: vec4f,
}

fn etch_main(frag: EtchFrag, p: Params) -> vec4<f32> {
    let centered = frag.uv - vec2<f32>(0.5, 0.5);
    let dist = length(centered);
    let pulse = 0.5 + 0.5 * sin(p.time * 3.0 - dist * 8.0);
    let glow = smoothstep(0.65, 0.0, dist) * mix(0.65, 1.0, pulse) * p.intensity;

    // Premultiplied linear-sRGB RGBA output.
    let alpha = clamp(glow * p.accent.a, 0.0, 1.0) * frag.color.a;
    return vec4<f32>(p.accent.rgb * alpha, alpha);
}
```
:::
:::step{title="Compile shaders"}
```sh [terminal]
go tool etch shaders
```

::file-tree
+++
title = "fx/"
highlight = ["fx/shaders_gen.go"]
entries = [
  { name = "brand_glow.etch.wgsl", comment = "WGSL source" },
  { name = "shaders_gen.go", comment = "exports fx.BrandGlow and fx.BrandGlowParams" },
  { name = "shaders_darwin_gen.go", comment = "//go:build darwin — MTLLib or MSL 3.0" },
  { name = "shaders_linux_gen.go", comment = "//go:build linux — SPIR-V 1.6" },
  { name = "shaders_windows_gen.go", comment = "//go:build windows — HLSL SM 5.1" },
  { name = "shaders_other_gen.go", comment = "//go:build !darwin && !linux && !windows — empty stub" },
]
+++
::
:::
:::step{title="Render the generated gpu.ShaderAsset"}
```go [main.go]
package main

import (
	"time"

	"myapp/fx"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/ui"
)

func HeroBadge(c *ui.Ctx, active bool) ui.Node {
	phase := ui.Tween(c, active, 0, 1, motion.TweenSpec{
		Duration: 2400 * time.Millisecond,
		Repeat:   -1,
		Cadence:  motion.CadenceAmbient,
	}, 0)
	params := fx.BrandGlowParams{
		Intensity: 1.0,
		Accent:    [4]float32{0.35, 0.55, 1.0, 0.9},
	}

	return ui.Shader(c, fx.BrandGlow, ui.ShaderOpts{
		Width:           240,
		Height:          96,
		Radius:          16,
		Uniforms:        params.Uniforms(),
		UniformChannels: [3][4]ui.Channel{0: {0: phase}}, // drives Params.time in L1 (0 rebuilds)
		Alt:             "Animated brand glow",
	})
}
```
:::
::::

::callout{type="warning" title="Raw go build / go test skips shader compilation"}
[`go tool etch build`](../../reference/cli.md#etch-shaders) compiles shaders automatically (unless `--no-shaders` is set), and [`go tool etch dev`](../tooling-and-testing/live-mode-and-devtools.md) hot-recompiles on save. After editing `*.etch.wgsl`, run `go tool etch shaders` (or wire `//go:generate go tool etch shaders .`) before raw `go build`, `go run`, or `go test`.
::

## Authoring `*.etch.wgsl`

`go tool etch shaders` recursively walks the target directory (default: cwd), skipping hidden directories, `vendor`, `node_modules`, `dist`, `tmp`, `references`, and `testdata`. Generated files inherit the directory's Go package name (or sanitized directory name if no `.go` files exist yet). Deleting all `.etch.wgsl` files in a package removes stale generated files on the next run.

### Header Directives (`// etch:shader`)

Directive lines are replaced with `//` during compilation so WGSL error line numbers stay 1:1 with source. Both key-value and JSON forms are accepted:

::code-group
```wgsl [key=value]
// etch:shader name=brand_stamp blend=add textures=2 backdrop=true entry=custom_entry
```

```wgsl [JSON]
// etch:shader {"name":"brand_stamp","blend":"add","textures":2,"backdrop":true,"entry":"custom_entry"}
```
::

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `name` (`name`) | File stem | Exported CamelCase Go identifier (`brand_stamp` → `BrandStamp`). Unique per package. |
| `blend` (`blend_mode`) | `premul` | `premul` (`src + dst*(1-src.a)`), `opaque` (`src`), or `add` (`src + dst`). |
| `textures` (`expects_textures`) | `0` | Advisory external texture count (`0..4`) reported to DevTools. |
| `backdrop` (`reads_backdrop`) | `false` | Declares backdrop sampling via `etch_sample(0, uv)`. |
| `entry` (`entry_point`) | `etch_main` | Fragment entry identifier (cannot be reserved `_etch_custom_fs`). |

`wgsl-analyzer` parses `.etch.wgsl` files natively; the only Etch-injected symbols are the prelude types and helpers below.

## Built-In WGSL Prelude

Etch prepends its prelude and wraps your entry function in `@fragment fn _etch_custom_fs(...)`.

```wgsl [prelude.wgsl]
struct EtchFrag {
    uv: vec2<f32>,       // Normalized [0, 1] primitive coordinates
    local_px: vec2<f32>, // Physical pixel offset from primitive top-left
    size_px: vec2<f32>,  // Primitive size in physical pixels
    color: vec4<f32>,    // Premultiplied Tint * layer opacity
    u0: vec4<f32>,       // Inline uniform vec4 #0
    u1: vec4<f32>,       // Inline uniform vec4 #1
    u2: vec4<f32>,       // Inline uniform vec4 #2
}
```

::callout{type="important" title="Premultiplied linear-sRGB output"}
Entry functions must return **premultiplied linear-sRGB RGBA** (`rgb` already multiplied by `a`). Un-premultiplied RGB produces dark fringes under `blend=premul`.
::

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `etch_sample` | `(idx: i32, uv: vec2<f32>) -> vec4<f32>` | Samples slot `0..3` via `textureSampleLevel(..., 0.0)` honoring `FilterNearest`; returns `vec4(0.0)` out of range. |
| `etch_yuv_to_rgb` | `(y, cb, cr: f32, colorSpace: i32, fullRange: bool) -> vec3<f32>` | YCbCr → clamped RGB (`0`=BT.709, `1`=BT.601, `2`=BT.2020; `fullRange=false` uses `16..235` / `16..240`). |
| `etch_sample_nv12` | `(uv: vec2<f32>, colorSpace: i32, fullRange: bool) -> vec4<f32>` | Samples Y from slot `0` (`.r`) and CbCr from slot `1` (`.rg`), returns `vec4(rgb, 1.0)`. |
| `etch_sample_i420` | `(uv: vec2<f32>, colorSpace: i32, fullRange: bool) -> vec4<f32>` | Samples Y (`0.r`), U (`1.r`), V (`2.r`), returns `vec4(rgb, 1.0)`. |

The generated `_etch_custom_fs` wrapper automatically handles:
- Nearest vs. linear sampler selection from `ShaderOpts.FilterNearest`
- Analytic corner SDF coverage (`Radius`/`Radii`, `CornerContinuous`, `CornerBevel`) with 1 px AA
- Up to **16 nested ancestor clips** (including transformed, perspective, rounded, squircle, and bevel clips)
- Early `discard` when coverage `<= 0.0`, and premultiplied coverage masking

## Typed `struct Params` Reflection

Declare your entry function with 1 parameter (raw `frag.u0..u2`) or 2 parameters where the second is a named WGSL struct (conventionally `Params`). Fields pack **sequentially without std140 padding** into the **12-float (48-byte)** uniform bank (`[3][4]float32`).

| WGSL Type | Go Type | Slots / Encoding |
| :--- | :--- | :--- |
| `f32` | `float32` | 1 slot (4 B), direct |
| `vec2f` / `vec2<f32>` | `[2]float32` | 2 slots (8 B), may span `u0` → `u1` |
| `vec3f` / `vec3<f32>` | `[3]float32` | 3 slots (12 B) |
| `vec4f` / `vec4<f32>` | `[4]float32` | 4 slots (16 B) |
| `u32` | `uint32` | 1 slot (4 B), `Float32frombits` → `bitcast<u32>` |
| `i32` | `int32` | 1 slot (4 B), `Float32frombits` → `bitcast<i32>` |

Rules: total ≤ 12 floats (48 B); `snake_case` maps to exported `CamelCase` (collisions fail compile); arrays, matrices, nested structs, `bool`, `f16`, and integer vectors are rejected (pack flags into `u32`).

::code-group
```wgsl [fx/video_fx.etch.wgsl]
// etch:shader name=video_fx blend=premul textures=3
struct Params {
    tint: vec4f,         // slots 0..3  (u0.xyzw)
    uv_offset: vec2f,    // slots 4..5  (u1.xy)
    gain: f32,           // slot  6     (u1.z)
    seed: u32,           // slot  7     (u1.w, bitcast<u32>)
    mode: i32,           // slot  8     (u2.x, bitcast<i32>)
    rgb_bias: vec3<f32>, // slots 9..11 (u2.yzw)
}
```

```go [fx/shaders_gen.go]
type VideoFxParams struct {
	Tint     [4]float32
	UvOffset [2]float32
	Gain     float32
	Seed     uint32
	Mode     int32
	RgbBias  [3]float32
}

func (p VideoFxParams) Uniforms() [3][4]float32 { /* ... */ }
```
::

## Backend Targets, Caching and CLI Flags

| OS / Build Tag | Format | Resource Binding ABI |
| :--- | :--- | :--- |
| `linux` (`shaders_linux_gen.go`) | SPIR-V 1.6 (`[]byte`) | `@group(0) @binding(2..3)` transforms/clips; `@group(1) @binding(0..3)` textures; `@binding(4..5)` samplers |
| `darwin` (`shaders_darwin_gen.go`) | `MTLLib` (`xcrun metal/metallib`) or MSL 3.0 | `buffer(1..2)` transforms/clips; `texture(0..3)`; `sampler(0..1)`; `BoundsCheckUnchecked` |
| `windows` (`shaders_windows_gen.go`) | HLSL SM 5.1 (`d3dcompiler_47.dll`) | `t22..t23, space0` `ByteAddressBuffer`; `t0..t3, space1` `Texture2D`; `s0..s1, space1` samplers |
| `!darwin && !linux && !windows` | Empty `CompiledPayload{}` | Cross-compile stub |

Each binary compiles only its own OS payload, and `gogpu/naga` is linked only into the `etch` CLI. Outputs are cached under `.etch/cache/shaders/<sha256>.json` (keyed by compiler version, `MTLLib` mode, metadata + WGSL hash, and prelude hash). Generated files are only rewritten when formatted bytes change.

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--no-cache` | `false` | Bypass `.etch/cache/shaders` incremental cache. |
| `--force-metallib` | `false` | Fail on macOS if `xcrun metal/metallib` is unavailable. |
| `--no-metallib` | `false` | Embed MSL 3.0 source on darwin instead of precompiling `.metallib`. |
| `--no-shaders` | `false` | (`etch build` only) Skip automatic shader compilation before building. |

```sh [terminal]
go tool etch shaders ./internal/fx
```

With `tool ekesti.dev/etch/cmd/etch` in `go.mod`, add `//go:generate go tool etch shaders .` in the package containing your `.etch.wgsl` files to run compilation via `go generate ./...`.

## Using `gpu.ShaderAsset` in Go

`gpu.ShaderAsset` is immutable, opaque, and implements the sealed `gpu.ShaderSource` interface (alongside `gpu.MaterialHandle`).

### `ui.ShaderOpts`

::param-field{name="Width / Height" type="float32" default="0"}
Explicit widget dimensions in DIPs.
::

::param-field{name="Radius / Radii" type="float32 / [4]float32" default="0"}
Uniform corner radius, or per-corner `[TL, TR, BR, BL]` radii when `Radius == 0`.
::

::param-field{name="Tint" type="ui.Color" default="zero"}
Passed as premultiplied `frag.color`.
::

::param-field{name="Uniforms" type="[3][4]float32" default="zero"}
Inline 48-byte uniform bank (`params.Uniforms()`).
::

::param-field{name="UniformChannels" type="[3][4]ui.Channel" default="zero"}
Optional L1 [`ui.Channel`](../motion/motion.md) overrides mirroring `Uniforms` (`row*4 + col`, slots `0..11`). Zero `ui.Channel{}` entries keep the static `Uniforms[row][col]` value; active channels patch the GPU uniform slot directly in L1 `ChannelBank` at display refresh rate with **zero L2 rebuilds and zero allocations** (supported across `ui.MaterialShader`, `ui.Shader`, and `Canvas.DrawShader`).
::

::param-field{name="Tex0..Tex3" type="gpu.TextureHandle" default="invalid"}
Up to 4 external textures sampled via `etch_sample(0..3, uv)`.
::

::param-field{name="BackdropBlur" type="float32" default="0"}
When `> 0`, runs coalesced RDG backdrop ROI blur and binds it to `Tex0`.
::

::param-field{name="FilterNearest" type="bool" default="false"}
Selects nearest-neighbor instead of linear sampling in `etch_sample`.
::

::param-field{name="Alt" type="string" default="\"\""}
Accessibility label (`RoleImage`).
::

### Rendering Modes

:::tabs{group="shader-usage" label="Ways to render a ShaderAsset"}
::tab{label="ui.Shader" value="widget" badge="Standalone"}
Zero-allocation sugar over `ui.Box(c).Material(ui.MaterialShader(...))` — chaining `.Radius(...)`, `.Corners(...)`, or `.CornerStyle(...)` works identically:

```go [shader_widget.go]
ui.Shader(c, fx.BrandGlow, ui.ShaderOpts{
	Width:    240,
	Height:   96,
	Radius:   16,
	Tint:     ui.RGBA(1, 1, 1, 0.95),
	Uniforms: params.Uniforms(),
	Tex0:     videoTex,
	Alt:      "Brand glow effect",
})
```
::
::tab{label="ui.MaterialShader" value="material" badge="Surface"}
Single zero-alloc L1 shader engine supporting child layout, borders, shadows, `UniformChannels`, `Tex0..Tex3`, `BackdropBlur`, `FilterNearest`, and `CornerStyle` (`CornerContinuous` / `CornerBevel`):

```go [material_shader.go]
ui.Box(c).
	Size(ui.Px(280), ui.Px(140)).
	Radius(20).
	CornerStyle(ui.CornerContinuous).
	Material(ui.MaterialShader(fx.BrandGlow, ui.ShaderOpts{
		Uniforms: params.Uniforms(),
	})).
	Body(func() {
		ui.Text(c, "Rendered cleanly over the custom shader")
	})
```
::
::tab{label="Canvas.DrawShader" value="canvas" badge="Custom 2D"}
```go [canvas_shader.go]
ui.Box(c).Size(ui.Px(240), ui.Px(96)).Draw(func(cv *ui.Canvas, rect geom.RectF) {
	cv.DrawShader(rect, fx.BrandGlow, ui.ShaderOpts{
		Radius:   12,
		Uniforms: params.Uniforms(),
	})
})
```
::
::tab{label="UseShader" value="handle" badge="Handle"}
```go [use_shader.go]
matHandle := c.Resources().UseShader(fx.BrandGlow)
```
::
:::

`ui.Root` lazily caches registered assets in `shaderAssets` keyed by `(asset.Hash(), swID, name, blend, expectsTextures, readsBackdrop)`. Subsequent frames hit in O(1); `Root.Detach()` automatically deletes auto-registered materials and frees GPU pipelines.

### Backdrop-Reading Shaders

Set `backdrop=true` in the directive, sample `etch_sample(0, frag.uv)`, and pass a positive `BackdropBlur` (or `Material.WithBackdropBlur(...)`):

::code-group
```wgsl [fx/tinted_glass.etch.wgsl]
// etch:shader name=tinted_glass blend=premul textures=1 backdrop=true

struct Params {
    tint: vec4f,
    grain: f32,
}

fn etch_main(frag: EtchFrag, p: Params) -> vec4<f32> {
    let bg = etch_sample(0, frag.uv);
    let n = fract(sin(dot(frag.local_px, vec2<f32>(12.9898, 78.233))) * 43758.5453);
    let rgb = mix(bg.rgb, p.tint.rgb, p.tint.a) + vec3<f32>((n - 0.5) * p.grain);
    return vec4<f32>(clamp(rgb, vec3<f32>(0.0), vec3<f32>(1.0)), 1.0);
}
```

```go [glass_card.go]
ui.Shader(c, fx.TintedGlass, ui.ShaderOpts{
	Width:        320,
	Height:       180,
	Radius:       18,
	BackdropBlur: 18,
	Uniforms: fx.TintedGlassParams{
		Tint:  [4]float32{0.12, 0.16, 0.24, 0.35},
		Grain: 0.02,
	}.Uniforms(),
})
```
::

### Deterministic Software Fallback (`WithSoftware`)

Attach a Go fragment callback for headless [`ui/uitest`](../tooling-and-testing/testing-with-uitest.md) or CPU fallback. `gpu.CustomFragInput` mirrors the GPU ABI (`UV`, `LocalPx`, `SizePx`, `Color`, `U0..U2`, `SampleTex0..SampleTex3`).

```go [software_fallback.go]
func brandGlowSoftware(in gpu.CustomFragInput) [4]float32 {
	a := in.Color[3] * in.U0[1]
	return [4]float32{in.U0[2] * a, in.U0[3] * a, in.U1[0] * a, a}
}

var BrandGlowWithCPU = fx.BrandGlow.WithSoftware(brandGlowSoftware)
```

::callout{type="caution" title="Never pass inline closures to WithSoftware"}
`WithSoftware` keys the cache on function identity (`swID`). An inline closure inside a builder allocates a new `swID` every rebuild — leaking process-global `shaderAssetSlots` (cap **65,535**), per-surface `MaterialRegistry` slots (cap **65,535**), and compiling a new GPU PSO every frame. Always use a package-level function or package-level `var`.
::

## Low-Level Escape Hatch: `gpu.MaterialDesc`

For runtime-generated shaders or plugins supplying native bytecode, register manually via `c.Resources()` or `*ui.Root`. `gpu.MaterialHandle` implements `gpu.ShaderSource` identically to `gpu.ShaderAsset`.

```go [manual_material.go]
mat, err := c.Resources().RegisterMaterial(gpu.MaterialDesc{
	Name:            "runtime-effect",
	EntryPoint:      "_etch_custom_fs", // empty defaults to "etch_main"
	BlendMode:       gpu.MaterialBlendPremul,
	ExpectsTextures: 1,
	ReadsBackdrop:   false,
	MSLSource:       mslSource,   // darwin
	MTLLib:          mtlLibBytes, // darwin optional precompiled bytecode
	SPIRV:           spirvBytes,  // linux
	HLSLSource:      hlslSource,  // windows
	DXIL:            dxbcBytes,   // windows FXC DXBC only (see below)
	SoftwareFrag:    cpuFn,       // optional CPU fallback
	OnRelease:       func() { /* runs after 3-frame GPU retire window */ },
})
```

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `RegisterMaterial` | `(desc gpu.MaterialDesc) (gpu.MaterialHandle, error)` | Allocates a generational handle in `MaterialRegistry`. |
| `UpdateMaterial` | `(handle gpu.MaterialHandle, desc gpu.MaterialDesc) (gpu.MaterialHandle, error)` | Hot-swaps descriptor, bumps generation to recompile PSOs, retires previous `OnRelease`. |
| `DeleteMaterial` | `(handle gpu.MaterialHandle) bool` | Removes slot if generation matches and queues `OnRelease` in the retire ring. |

## Failures, Limits and Debugging

::callout{type="warning" title="GPU pipeline failures silently skip custom shader draws"}
If `customPipeline` creation fails on Metal, D3D12, or Vulkan, the executor **silently skips that draw call with no log output**.
::

Common causes:
- Missing current-OS payload (`shaders_<os>_gen.go` stale or omitted in manual `MaterialDesc`)
- Mismatched `EntryPoint` (AOT shaders always wrap into `_etch_custom_fs`; manual empty `EntryPoint` defaults to `"etch_main"`)
- **D3D12 SM 6.x DXIL without `HLSLSource`:** D3D12 pairs custom pixel stages with an FXC `vs_5_1` vertex stage and accepts only FXC DXBC (`SHDR`/`SHEX` chunks, rejecting `DXIL`/`ILDB`), falling back to `HLSLSource` via `d3dcompiler_47.dll` (`ps_5_1`). Empty `HLSLSource` with SM 6.x DXIL fails silently.
- Driver compile error in hand-written native shader code

Debugging steps:
1. Run `go tool etch ctl xray` to confirm the draw item exists and isn't clipped or `0×0`.
2. Sample with `go tool etch ctl pixel <x> <y>` to distinguish transparent output from skipped draws.
3. Enable validation layers: `ETCH_VK_VALIDATION=1` (Linux) or `ETCH_D3D12_DEBUG=1` (Windows).
4. Re-run `go tool etch shaders --no-cache` and/or verify a `WithSoftware` fallback in `ui/uitest`.

### Hard `65,535` Slot Caps

Resource handles use `uint16` IDs (`1..65535`), capping process-global `shaderAssetSlots` and per-surface `MaterialRegistry`, `TextureRegistry`, and `ImageCache` at **65,535** active entries each. Exceeding the cap returns an invalid handle or `registry closed or full`.
