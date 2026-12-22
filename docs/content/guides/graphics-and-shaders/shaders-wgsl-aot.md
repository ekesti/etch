+++
title = "Custom Shaders and AOT WGSL"
nav_title = "Shaders (WGSL)"
description = "Authoring portable *.etch.wgsl fragment shaders once with Etch's pure-Go gogpu/naga AOT compiler, sequential 12-float Params, L1 UniformChannels, backdrop glass, and WithSoftware CPU fallbacks."
+++

# Custom Shaders and AOT WGSL

Write custom fragment shaders once in standard W3C WGSL (`*.etch.wgsl`). `go tool etch shaders` compiles them ahead of time via pure-Go `gogpu/naga` :badge[CGO_ENABLED=0]{variant="accent"} into OS-build-tagged Go files — shipping only your target OS's bytecode with **zero runtime shader compiler bloat**.

For exhaustive directive tables, prelude signatures, `Params` type rules, `gpu.ShaderAsset`/`MaterialDesc` structs, `ui.ShaderOpts` fields, and CLI flags, see the [Custom Shaders (WGSL AOT) Reference](/reference/graphics/shaders-wgsl) and [CLI Reference](/reference/tooling/cli#etch-shaders).

```lineform inspector
@title "AOT WGSL Shader Compilation Pipeline (Only CLI Links naga)"
@port_labels

@style gpu_backend { fill=solid }
@style aot_w { style=signal color=cyan }

row gap=2.2 align=center {
  cli: group "1 · Offline CLI" badge="cmd/etch" padding=0.5 {
    col gap=1.1 align=stretch {
      wgsl: box "*.etch.wgsl" sub="W3C WGSL" detail="Authored once with optional // etch:shader header directives"
      naga: box "etch shaders" accent sub="gogpu/naga" size=[7.6, 5.2] ports=[
        { id="msl", side=e, label="MSL", along=0.2 },
        { id="hlsl", side=e, label="HLSL", along=0.5 },
        { id="spv", side=e, label="SPV", along=0.8 }
      ] detail="Linked only into cmd/etch; emits OS-build-tagged Go files with zero runtime shader compiler bloat"
      cache: store ".etch/cache" fill=dots sub="SHA-256" detail="Sub-ms cache hits keyed by compiler version, prelude, and WGSL hash"
      wgsl#s -> naga#n id=w_wgsl use=aot_w
      cache#n --> naga#s id=w_cache style=dashed color=cyan
    }
  }
  gen: group "OS-Tagged Go Payloads" badge="1 PER BIN" padding=0.5 {
    col gap=0.8 align=stretch {
      msl: box "MSL 3.0 / MTLLib" sub="shaders_darwin_gen.go" detail="//go:build darwin — precompiled MTLLib or MSL 3.0"
      hlsl: box "HLSL SM 5.1" sub="shaders_windows_gen.go" detail="//go:build windows — lowered HLSL for d3dcompiler_47"
      spv: box "SPIR-V 1.6" sub="shaders_linux_gen.go" detail="//go:build linux — SPIR-V 1.6 fragment bytecode"
      cpu: box "WithSoftware" fill=hatch sub="Package-level Go fn" detail="Deterministic CPU callback keyed by function pointer (never inline closure)"
    }
  }
  run: group "2 · Runtime" badge="0 COMPILER" padding=0.5 {
    col gap=0.8 align=stretch {
      metal: box "Metal 3" use=gpu_backend sub="macOS"
      d3d: box "Direct3D 12" use=gpu_backend sub="Win · ps_5_1"
      vk: box "Vulkan 1.3" use=gpu_backend sub="Linux"
      sw: box "Software" fill=hatch sub="uitest / CPU"
    }
  }
}

cli.naga.msl -> gen.msl#w id=w_msl use=aot_w
cli.naga.hlsl -> gen.hlsl#w id=w_hlsl use=aot_w
cli.naga.spv -> gen.spv#w id=w_spv use=aot_w
gen.msl#e -> run.metal#w id=w_r_mtl style=signal
gen.hlsl#e -> run.d3d#w id=w_r_d3d style=signal
gen.spv#e -> run.vk#w id=w_r_vk style=signal
gen.cpu#e --> run.sw#w id=w_r_sw style=dashed

@step "1. Offline AOT Codegen (cmd/etch)" focus=[cli.wgsl, cli.naga, cli.cache, gen.msl, gen.hlsl, gen.spv] wires=[w_wgsl, w_cache, w_msl, w_hlsl, w_spv] caption="go tool etch shaders compiles *.etch.wgsl via pure-Go gogpu/naga (cached by SHA-256) into OS-build-tagged Go payloads."
@step "2. Runtime OS Binary (Zero Compiler Bloat)" focus=[gen.msl, gen.hlsl, gen.spv, gen.cpu, run.metal, run.d3d, run.vk, run.sw] wires=[w_r_mtl, w_r_d3d, w_r_vk, w_r_sw] caption="Each OS build compiles only its matching tagged shader payload — plus optional package-level WithSoftware CPU fallback for uitest."
```

## Quick Start

::::steps
:::step{title="Author a *.etch.wgsl file"}
Declare optional metadata with `// etch:shader`, pack typed uniforms into `struct Params` (up to 12 floats), and return **premultiplied linear-sRGB RGBA** from `etch_main`:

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
:::step{title="Compile shaders ahead of time"}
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
:::step{title="Render and animate uniforms on L1"}
Bind static parameters through `params.Uniforms()` and override animated slots in `UniformChannels` so L1 `ChannelBank` patches the GPU uniform bank at display refresh rate with **zero L2 rebuilds**:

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
		UniformChannels: [3][4]ui.Channel{0: {0: phase}}, // drives Params.time in L1
		Alt:             "Animated brand glow",
	})
}
```
:::
::::

::callout
+++
type = "warning"
title = "Raw go build and go test skip shader compilation"
+++
[`go tool etch build`](/reference/tooling/cli#etch-shaders) runs shader compilation automatically (unless `--no-shaders` is set), and [`go tool etch dev`](/guides/tooling-and-testing/live-mode-and-devtools) recompiles on save. After editing any `*.etch.wgsl`, run `go tool etch shaders` (or wire `//go:generate go tool etch shaders .`) before running raw `go build`, `go run`, or `go test`.
::

## `struct Params` Sequential Packing and L1 `UniformChannels`

Fields inside `struct Params` pack **sequentially into 12 float slots (48 bytes)** with **zero std140 padding** — vectors may cross `u0`→`u1`→`u2` boundaries, while `u32`/`i32` round-trip bit-exact via `Float32frombits` and WGSL `bitcast`. At runtime, `u0` lives inline on `DrawItem` while `u1` and `u2` live in `ParamEntry.{Color,Scalars}`, letting `UniformChannels[row][col]` patch individual slots directly in L1 `ChannelBank`:

```lineform inspector
@title "Sequential 12-Float struct Params ABI (48 B) & L1 UniformChannels"

@style pack { color=cyan style=signal }
@style l1patch { color=green style=dashed }

col gap=1.5 align=center {
  pkt: packet "48-Byte GPU Uniform Bank (384 bits · Zero std140 Padding)" color=cyan badge="12 x f32" {
    time: 32 color=green detail="slot [0] (u0.x): f32 — overridden by UniformChannels[0][0] in L1"
    intensity: 32 color=cyan detail="slot [1] (u0.y): f32 — static value from params.Uniforms()"
    accent: 128 color=blue badge="u0->u1" detail="slots [2..5] (u0.zw + u1.xy): vec4f straddling u0->u1 with zero padding"
    flags: 32 color=yellow detail="slot [6] (u1.z): u32 round-tripped via Float32frombits & WGSL bitcast"
    free: 160 detail="slots [7..11] (u1.w + u2.xyzw): 5 remaining float slots (20 B)"
  }
  row gap=3.0 align=start {
    col gap=1.2 align=stretch {
      params: record "WGSL struct Params" accent detail="AOT reflected into <Name>Params.Uniforms() [3][4]float32" {
        p0: "time: f32 · [0] u0.x" color=green badge="L1 CH"
        p1: "intensity: f32 · [1] u0.y" color=cyan
        p2: "accent: vec4f · [2..5]" color=blue badge="SPLIT"
        p3: "flags: u32 · [6] u1.z" color=yellow badge="CAST"
      }
      ch: box "UniformChannels[r][k]" color=green fill=dots sub="L1 ChannelBank patch (0 L2 rebuilds)" detail="Non-zero ui.Channel entries overwrite GPU slot r*4+k at display refresh rate"
    }
    gpu: record "GPU Uniform Bank (48 B)" color=blue badge="in.u0..u2" detail="Read in WGSL as frag.u0..u2 or unpacked into struct Params" {
      u0: "u0 [0..3] · DrawItem inline" color=cyan badge="16B"
      u1: "u1 [4..7] · ParamEntry.Color" color=blue badge="16B"
      u2: "u2 [8..11] · ParamEntry.Scalars" color=magenta badge="16B"
    }
  }
}

pkt#s -> params#n "AOT reflect" id=w_gen use=pack
params.p0#e -> gpu.u0#w "Uniforms()" id=w_p0 use=pack
params.p2#e -> gpu.u1#w "u0->u1" id=w_p2 color=blue style=signal
params.p3#e -> gpu.u1#w id=w_p3 color=yellow style=dashed
ch#e -> gpu#s "L1 slot r*4+k" id=w_l1 use=l1patch

note pkt "Vectors cross u0->u1->u2 (0 pad); u32/i32 use bitcast" side=n n=1

@step "1. Sequential AOT Packing (0 std140 Pad)" focus=[pkt, params, gpu] wires=[w_gen, w_p0] caption="go tool etch shaders packs struct Params sequentially into 12 float slots (48 B): u0 lives inline on DrawItem; u1/u2 live in ParamEntry."
@step "2. Cross-Lane vec4f & u32 Bitcast" focus=[pkt, params, gpu] wires=[w_p2, w_p3] caption="accent: vec4f straddles u0.zw -> u1.xy with zero padding; flags: u32 round-trips bit-exact via Float32frombits and WGSL bitcast."
@step "3. L1 UniformChannels In-Place Patch" focus=[ch, gpu] wires=[w_l1] caption="Binding phase to UniformChannels[0][0] patches slot 0 directly in L1 ChannelBank at 120 Hz with zero L2 rebuilds."
```

::callout
+++
type = "important"
title = "Premultiplied linear-sRGB output"
+++
Entry functions must return **premultiplied linear-sRGB RGBA** (`rgb` already multiplied by `a`). Returning un-premultiplied RGB produces dark fringes under default `blend=premul`.
::

## Ways to Render a `gpu.ShaderAsset`

`ui.Root` lazily caches registered shader assets on first use and releases their GPU pipelines automatically on `Root.Detach()`. Pick the entry point that matches your layout needs:

:::tabs{group="shader-usage" label="Ways to render a ShaderAsset"}
::tab{label="ui.Shader" value="widget" badge="Standalone"}
Zero-allocation sugar over `ui.Box(c).Material(ui.MaterialShader(...))` for leaf shader boxes:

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
::tab{label="ui.MaterialShader" value="material" badge="With Children"}
Use `MaterialShader` when the shader backs a container with children, borders, shadows, or `CornerStyle` (`CornerContinuous` / `CornerBevel`):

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
:::

## Backdrop-Reading Shaders and the `_etch_custom_fs` Wrapper

Set `backdrop=true` in the shader directive, sample `etch_sample(0, frag.uv)`, and supply a positive `BackdropBlur` (or `Material.WithBackdropBlur`). Etch's RDG compiler automatically runs a coalesced ROI blur pass, binds the result to `Tex0`, and wraps your entry function inside `_etch_custom_fs` to evaluate corner SDFs (including squircles and bevels) and up to **16 nested ancestor clips**:

```lineform inspector
@title "Backdrop-Reading RDG ROI Blur -> Tex0 -> _etch_custom_fs Wrapper"

@style blur_w { style=signal color=cyan }
@style wrap_w { style=signal color=green }

col gap=1.5 align=center {
  rdg: group "1 · Coalesced RDG Backdrop Pass" badge="BackdropBlur > 0" {
    row gap=1.8 align=stretch {
      bg: box "Underlying Scene" sub="Pixels behind node" detail="Rendered pixels beneath the backdrop shader bounds"
      roi: box "ComputeROIBlur" color=cyan sub="ceil(Blur × 3) pad" detail="Coalesced compute ROI blur scheduled by RDGCompiler; pixel-snapped outward"
      t0: store "Tex0 Binding" fill=dots sub="etch_sample(0, uv)" detail="Blurred backdrop bound to slot 0 (CustomBindBackdrop bypasses Node.Cache)"
      bg#e -> roi#w id=w_bg use=blur_w
      roi#e -> t0#w id=w_roi use=blur_w
    }
  }
  wrap: group "2 · _etch_custom_fs (Generated Fragment Wrapper)" accent badge="AUTO-WRAPPED" {
    row gap=1.8 align=stretch {
      cov: box "Corner SDF + 16 Clips" sub="Squircle / Bevel · discard" detail="Evaluates radii_px SDF + up to 16 nested ancestor clips; early discard if cov <= 0"
      usr: box "etch_main(frag, p)" fill=solid sub="User WGSL · premul" detail="Samples Tex0..Tex3 at LOD 0 and returns premultiplied linear-sRGB vec4f"
      out: box "color * cov -> Blend" color=green sub="Premul / Opaque / Add" detail="Masks output by analytic coverage and composites into MainFB"
      cov#e -> usr#w id=w_cov use=wrap_w
      usr#e -> out#w id=w_out use=wrap_w
    }
  }
}

rdg.t0#s -> wrap.usr#n "Tex0 (backdrop=true)" id=w_t0 use=blur_w

@step "1. Coalesced RDG ROI Blur -> Tex0" focus=[rdg.bg, rdg.roi, rdg.t0, wrap.usr] wires=[w_bg, w_roi, w_t0] caption="When backdrop=true and BackdropBlur > 0, RDGCompiler schedules a tight ceil(Blur*3)-padded ROI blur and binds it to Tex0 (bypassing Node.Cache)."
@step "2. _etch_custom_fs SDF/Clip Wrapper & Blend" focus=[wrap.cov, wrap.usr, wrap.out] wires=[w_cov, w_out] caption="_etch_custom_fs evaluates corner SDFs and up to 16 ancestor clips (early discard if cov <= 0), runs etch_main, and masks output by cov."
```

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

## Deterministic Software Fallback (`WithSoftware`)

Attach a Go fragment callback for headless [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) goldens or CPU fallback. `gpu.CustomFragInput` mirrors `EtchFrag` (`UV`, `LocalPx`, `SizePx`, `Color`, `U0..U2`, `SampleTex0..SampleTex3`):

```go [software_fallback.go]
func brandGlowSoftware(in gpu.CustomFragInput) [4]float32 {
	a := in.Color[3] * in.U0[1]
	return [4]float32{in.U0[2] * a, in.U0[3] * a, in.U1[0] * a, a}
}

var BrandGlowWithCPU = fx.BrandGlow.WithSoftware(brandGlowSoftware)
```

::callout
+++
type = "caution"
title = "Never pass inline closures to WithSoftware"
+++
`WithSoftware` keys cache identity on function pointer (`swID`). An inline closure inside a builder allocates a new `swID` every rebuild — leaking **process-global `shaderAssetSlots` (cap 65,535)**, per-surface **`MaterialRegistry` (cap 65,535)**, and compiling a fresh GPU PSO every frame. Always bind a package-level function once.
::

## Runtime Escape Hatch (`gpu.MaterialDesc`) and Debugging

If you generate native shader bytecode at runtime (outside `*.etch.wgsl`), register it manually via `c.Resources().RegisterMaterial(gpu.MaterialDesc{...})` and clean up via `UpdateMaterial` / `DeleteMaterial` (`OnRelease` runs after the 3-frame retire ring). See the [Custom Shaders (WGSL AOT) Reference](/reference/graphics/shaders-wgsl) for every `MaterialDesc` field and D3D12 FXC DXBC rules.

::callout
+++
type = "warning"
title = "GPU PSO compile failures silently skip draws"
+++
If Metal, D3D12, or Vulkan fails to create a custom pipeline (missing `shaders_<os>_gen.go`, mismatched `EntryPoint`, or SM 6.x DXIL passed to D3D12 without `HLSLSource`), the draw call is silently skipped with no log output.
::

Quick debugging checklist:
1. Run `go tool etch ctl xray` to confirm the custom draw item exists and isn't `0×0` or clipped.
2. Probe with `go tool etch ctl pixel <x> <y>` to distinguish transparent output from a skipped PSO draw.
3. Recompile clean (`go tool etch shaders --no-cache`) and test with validation layers (`ETCH_VK_VALIDATION=1` on Linux, `ETCH_D3D12_DEBUG=1` on Windows) or a `WithSoftware` fallback in `ui/uitest`.
