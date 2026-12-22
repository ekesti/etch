+++
title = "Custom Shaders (WGSL AOT) Reference"
nav_title = "Shaders (WGSL)"
description = "Exhaustive API and ABI reference for *.etch.wgsl syntax, directives, EtchFrag prelude, sequential 12-float struct Params packing, L1 UniformChannels, gfx/gpu ShaderAsset/MaterialDesc, ui.Shader/MaterialShader, and go tool etch shaders."
+++

# Custom Shaders (WGSL AOT) Reference

`ekesti.dev/etch/gfx/gpu` :badge[L0]{variant="important"} :badge[CGO_ENABLED=0]{variant="accent"} · `ekesti.dev/etch/ui` :badge[L2]{variant="info"} · `ekesti.dev/etch/cmd/etch` · [Custom Shaders Guide](/guides/graphics-and-shaders/shaders-wgsl-aot)

Etch compiles standard W3C WGSL fragment shaders (`*.etch.wgsl`) ahead of time via pure-Go `gogpu/naga` (linked only into `cmd/etch`, never into app binaries) into OS-build-tagged Go files exporting immutable `gpu.ShaderAsset` values and typed `*Params` structs.

## Decision Matrix

### Shader Authoring & Rendering Path

| Need | API | Lifetime / L1 Support |
| :--- | :--- | :--- |
| Portable custom fragment effect authored in WGSL | `*.etch.wgsl` + `go tool etch shaders` → `gpu.ShaderAsset` | Auto-cached per `*ui.Root` (`shaderAssets`), auto-deleted on `Root.Detach()`; zero runtime compiler bloat. |
| Standalone shader box (no children) | `ui.Shader(c, asset, ui.ShaderOpts{...})` | Zero-alloc sugar over `ui.Box(c).Material(ui.MaterialShader(...))`; chains `.Radius`, `.Corners`, `.CornerStyle`. |
| Shader surface **with children**, borders, shadows, or `CornerStyle` | `ui.Box(c).Material(ui.MaterialShader(asset, opts))` | Full L1 `UniformChannels`, `Tex0..Tex3`, `BackdropBlur`, `FilterNearest`, squircle/bevel SDF. |
| Procedural shader draw inside a retained 2D canvas | `cv.DrawShader(dst, shader, opts...)` | Emits into the node's `Canvas` segment; supports `UniformChannels` and `ShaderSource` (`ShaderAsset` or `MaterialHandle`). |
| Pre-resolving an AOT `ShaderAsset` to a `gpu.MaterialHandle` | `c.Resources().UseShader(asset)` | Lazily registers and caches the handle on `*ui.Root` in O(1); safe across frames. |
| Runtime-generated shaders or precompiled native bytecode plugins | `c.Resources().RegisterMaterial(gpu.MaterialDesc{...})` | Manual lifecycle (`RegisterMaterial` / `UpdateMaterial` / `DeleteMaterial`); `OnRelease` runs after 3-frame retire ring. |

---

## `*.etch.wgsl` Specification

### File Discovery and Generated Artifacts

`go tool etch shaders [dir]` recursively walks `dir` (default: current working directory), skipping hidden directories (`.*`), `vendor`, `node_modules`, `dist`, `tmp`, and `testdata`. Package names come from existing non-test `.go` files in the directory (or sanitized directory basename if none exist). When all `*.etch.wgsl` files are removed from a package, stale generated files are deleted automatically.

For each package containing one or more `*.etch.wgsl` files, the compiler emits 5 files (rewritten only when formatted bytes change):

| Generated File | Build Constraint | Contents |
| :--- | :--- | :--- |
| `shaders_gen.go` | *(unconditional)* | Exported `var <Name> = gpu.NewCompiledShader(...)` and optional `type <Name>Params struct` + `Uniforms() [3][4]float32`. |
| `shaders_darwin_gen.go` | `//go:build darwin` | Precompiled `.metallib` (`xcrun -sdk macosx metal -std=metal3.0 -mmacosx-version-min=13.0` + `metallib`) or MSL 3.0 fallback. |
| `shaders_linux_gen.go` | `//go:build linux` | SPIR-V 1.6 fragment bytecode (`[]byte`). |
| `shaders_windows_gen.go` | `//go:build windows` | HLSL SM 5.1 source (`string`, lowered static samplers for `d3dcompiler_47.dll`). |
| `shaders_other_gen.go` | `//go:build !darwin && !linux && !windows` | Empty `gpu.CompiledPayload{}` cross-compile stub. |

Incremental cache: `<WorkDir>/.etch/cache/shaders/<sha256>.json`, keyed by compiler version (`etch-wgsl-aot-v1-naga-0.22.8`), `MTLLib` mode & macOS min version, metadata + WGSL hash, and prelude hash.

### Header Directives (`// etch:shader`)

Optional `// etch:shader` comment lines configure shader metadata in either `key=value` or JSON form. Directive lines are replaced with `//` during compilation so WGSL diagnostics report 1:1 source line numbers.

| Key (`key=value`) | JSON Alias | Default | Valid Values / Rules |
| :--- | :--- | :--- | :--- |
| `name` | `name` | File stem | Exported CamelCase Go identifier (`brand_glow` → `BrandGlow`); must be unique per package. |
| `blend` | `blend_mode` | `premul` | `premul` (`src + dst*(1-src.a)`), `opaque` (`src`), or `add` (`src + dst`). |
| `textures` | `expects_textures` | `0` | Integer in `[0..4]` (`gpu.MaxCustomTextures`); advisory count reported in DevTools. |
| `backdrop` | `reads_backdrop` | `false` | `true` / `false`; declares backdrop sampling on slot `0` (`etch_sample(0, uv)`). |
| `entry` | `entry_point` | `etch_main` | Valid WGSL identifier; must **not** be the reserved wrapper name `_etch_custom_fs`. |

### Built-In WGSL Prelude and Entry Wrapper

Etch prepends the prelude below and wraps your entry function (`fn etch_main(frag: EtchFrag) -> vec4<f32>` or `fn etch_main(frag: EtchFrag, p: Params) -> vec4<f32>`) inside `@fragment fn _etch_custom_fs(...) -> @location(0) vec4<f32>`:

```wgsl [etch_prelude.wgsl]
struct EtchFrag {
    uv: vec2<f32>,       // Normalized [0, 1] primitive coordinates
    local_px: vec2<f32>, // Physical pixel offset from primitive top-left
    size_px: vec2<f32>,  // Primitive size in physical pixels
    color: vec4<f32>,    // Premultiplied Tint * layer opacity
    u0: vec4<f32>,       // Uniform bank vec4 #0 (slots 0..3)
    u1: vec4<f32>,       // Uniform bank vec4 #1 (slots 4..7)
    u2: vec4<f32>,       // Uniform bank vec4 #2 (slots 8..11)
}
```

| Helper | WGSL Signature | Behavior |
| :--- | :--- | :--- |
| `etch_sample` | `(idx: i32, uv: vec2<f32>) -> vec4<f32>` | Samples `Tex0..Tex3` (`idx` `0..3`) at LOD `0.0`, selecting `_etch_samp_nearest` vs `_etch_samp_linear` from `ShaderOpts.FilterNearest`; returns `vec4(0.0)` out of range. |
| `etch_yuv_to_rgb` | `(yVal, cbVal, crVal: f32, colorSpace: i32, fullRange: bool) -> vec3<f32>` | Converts YCbCr to clamped RGB (`0` = BT.709, `1` = BT.601, `2` = BT.2020; `fullRange=false` applies studio `16..235` / `16..240` scaling). |
| `etch_sample_nv12` | `(uv: vec2<f32>, colorSpace: i32, fullRange: bool) -> vec4<f32>` | Samples Y from `Tex0.r` and interleaved CbCr from `Tex1.rg`; returns `vec4(rgb, 1.0)`. |
| `etch_sample_i420` | `(uv: vec2<f32>, colorSpace: i32, fullRange: bool) -> vec4<f32>` | Samples Y (`Tex0.r`), U (`Tex1.r`), V (`Tex2.r`); returns `vec4(rgb, 1.0)`. |

Automatic `_etch_custom_fs` wrapper responsibilities:
1. Reads `FilterNearest` (`pflags & (1u << 14u)`).
2. Evaluates analytic corner coverage (`Radius`/`Radii`, circular SDF, G2 `CornerContinuous` squircle, or `CornerBevel`) with 1 px AA.
3. Walks up to **16 nested ancestor clips** (`_etch_eval_clip_chain`), including transformed, perspective, rounded, squircle, and bevel clips.
4. Executes early `discard` when coverage `<= 0.0`, then multiplies your premultiplied RGBA return value by `cov`.

### Backend Resource Binding ABI

| Backend | Format | Transforms & Clips | Textures (`Tex0..Tex3`) | Samplers (Linear / Nearest) |
| :--- | :--- | :--- | :--- | :--- |
| **Vulkan 1.3** (Linux) | SPIR-V 1.6 (`[]byte`) | `@group(0) @binding(2..3)` storage | `@group(1) @binding(0..3)` | `@group(1) @binding(4..5)` |
| **Metal 3.0** (macOS) | `MTLLib` or MSL 3.0 | `buffer(1..2)` (`BoundsCheckUnchecked`) | `texture(0..3)` | `sampler(0..1)` |
| **Direct3D 12** (Windows) | HLSL SM 5.1 (`ps_5_1`) | `t22..t23, space0` `ByteAddressBuffer` | `t0..t3, space1` `Texture2D` | `s0..s1, space1` static samplers |

---

## `struct Params` Sequential 12-Float ABI

When your entry function accepts a second parameter of a named WGSL struct (conventionally `struct Params`), `etch shaders` reflects every member sequentially into the **12-float (48-byte)** uniform bank (`[3][4]float32`) with **zero std140 alignment padding** — vectors may straddle `u0`→`u1` or `u1`→`u2` boundaries cleanly.

```lineform inspector
@title "12-Float struct Params ABI (48B) & L1 UniformChannels"

@style pack { color=cyan style=signal }
@style l1patch { color=green style=dashed }

col gap=1.6 align=center {
  pkt: packet "48-Byte Sequential Packing (384 bits · Zero std140 Padding)" color=cyan badge="12 x f32" {
    gain: 32 color=green detail="slot [0] (u0.x): f32 — patchable via UniformChannels[0][0]"
    tint: 128 color=cyan badge="u0->u1" detail="slots [1..4] (u0.yzw + u1.x): vec4f straddling u0->u1"
    uv_off: 64 color=blue detail="slots [5..6] (u1.yz): vec2f"
    bias: 96 color=magenta badge="u1->u2" detail="slots [7..9] (u1.w + u2.xy): vec3f straddling u1->u2"
    seed: 32 color=yellow detail="slot [10] (u2.z): u32 via math.Float32frombits / bitcast<u32>"
    mode: 32 color=yellow detail="slot [11] (u2.w): i32 via math.Float32frombits / bitcast<i32>"
  }
  row gap=2.2 align=start {
    col gap=1.2 align=stretch {
      wgsl: record "WGSL struct Params (<= 12)" accent detail="Reflected by go tool etch shaders into <Name>Params.Uniforms()" {
        f0: "gain: f32 [0]" color=green badge="L1 CH"
        f1: "tint: vec4f [1..4]" color=cyan badge="u0->u1"
        f2: "uv_off: vec2f [5..6]" color=blue
        f3: "bias: vec3f [7..9]" color=magenta badge="u1->u2"
        f4: "seed/mode: u32,i32 [10..11]" color=yellow badge="BITCAST"
      }
      l1: box "UniformChannels [3][4]ui.Channel" color=green sub="Patches L1 ChannelBank · 0 L2 rebuilds" detail="Non-zero Channel at [r][k] patches slot r*4+k in L1 with zero allocations"
    }
    bank: record "GPUScene 48B Uniform Bank" color=blue badge="in.u0..u2" detail="Exact backing storage read by _etch_custom_fs wrapper" {
      u0: "in.u0 [0..3] · DrawItem inline" color=cyan badge="16B"
      u1: "in.u1 [4..7] · ParamEntry.Color" color=blue badge="16B"
      u2: "in.u2 [8..11] · ParamEntry.Scalars" color=magenta badge="16B"
    }
  }
}

pkt#s -> wgsl#n "etch shaders" id=w_gen use=pack
wgsl.f0#e -> bank.u0#w "Uniforms()" id=w_u0 use=pack
wgsl.f1#e -> bank.u1#w "u0->u1" id=w_u1 color=cyan style=dashed
wgsl.f3#e -> bank.u2#w "u1->u2" id=w_u2 color=magenta style=dashed
l1#e -> bank#s "L1 slot r*4+k" id=w_l1 use=l1patch

note pkt "Vectors straddle 128b rows cleanly; u32/i32 use IEEE-754 bitcast" side=n n=1

@step "1. Sequential 48B Packing" focus=[pkt, wgsl] wires=[w_gen] caption="go tool etch shaders reflects struct Params into 12 contiguous float32 slots with zero std140 alignment padding."
@step "2. Cross-Row Straddle & Bitcast" focus=[wgsl, bank] wires=[w_u0, w_u1, w_u2] caption="tint (u0->u1) and bias (u1->u2) straddle 128-bit vector boundaries; u32/i32 pass via IEEE-754 bitcast."
@step "3. L1 UniformChannels Override" focus=[l1, bank] wires=[w_l1] caption="Non-zero UniformChannels[r][k] entries patch slot r*4+k directly in L1 ChannelBank with zero L2 rebuilds."
```

| WGSL Type | Generated Go Type | Float Slots (Bytes) | Encoding / Unpack Mechanism |
| :--- | :--- | :---: | :--- |
| `f32` | `float32` | `1` (4 B) | Direct `in.u<r>.<c>` |
| `vec2f` / `vec2<f32>` | `[2]float32` | `2` (8 B) | Sequential; may span `u0.w` → `u1.x` |
| `vec3f` / `vec3<f32>` | `[3]float32` | `3` (12 B) | Sequential; may span vector rows |
| `vec4f` / `vec4<f32>` | `[4]float32` | `4` (16 B) | Direct `in.u<r>` when `offset%4 == 0`, else component-assembled |
| `u32` | `uint32` | `1` (4 B) | `math.Float32frombits(v)` in Go → `bitcast<u32>(...)` in WGSL |
| `i32` | `int32` | `1` (4 B) | `math.Float32frombits(uint32(v))` in Go → `bitcast<i32>(...)` in WGSL |

**Reflection rules (`cmd/etch/internal/buildcmd/shaders.go`):**
- Total slot sum must be `<= 12` (48 bytes); exceeding 12 fails compilation.
- Member names map `snake_case` → exported `CamelCase`; two WGSL fields mapping to the same Go field fail compilation.
- Unsupported types — `bool`, `f16`, integer vectors (`vec2u`/`vec2i`), arrays, matrices, and nested structs — are rejected at compile time (pack boolean flags into a `u32` bitmask).
- **L1 `UniformChannels` slot mapping (`ui/material.go`):** Slot `r*4 + k` (`r ∈ [0..2], k ∈ [0..3]`) patches `in.u0` inline on `DrawItem` (slots `0..3`), `ParamEntry.Color` (slots `4..7`), or `ParamEntry.Scalars` (slots `8..11`) directly in L1 `ChannelBank` with **zero L2 rebuilds and zero allocations**.

---

## `gfx/gpu` — Shader and Material Types

`ekesti.dev/etch/gfx/gpu` :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"}

```go [gfx_gpu_shaders.go]
const MaxCustomTextures = 4

type MaterialHandle struct { /* unexported; id uint16, gen uint32 */ }
func (h MaterialHandle) Valid() bool

// Sealed interface implemented by gpu.ShaderAsset and gpu.MaterialHandle.
type ShaderSource interface {
	Valid() bool
	etchShaderSource()
}

type MaterialBlendMode uint8

const (
	MaterialBlendPremul MaterialBlendMode = iota // src + dst*(1 - src.a)
	MaterialBlendOpaque                          // src
	MaterialBlendAdd                             // src + dst
)
func (m MaterialBlendMode) String() string

type CompiledPayload struct {
	EntryPoint string // optional; defaults to "_etch_custom_fs"
	MTLLib     []byte // darwin: precompiled .metallib bytecode
	MSL        string // darwin: MSL 3.0 fallback when MTLLib is empty
	SPIRV      []byte // linux/vulkan: SPIR-V 1.6 bytecode
	HLSL       string // windows/d3d12: HLSL SM 5.1 source
	DXBC       []byte // windows/d3d12: optional FXC DXBC bytecode
}

type ShaderAsset struct { /* unexported; immutable value type */ }

func NewCompiledShader(
	name string,
	hash uint64,
	blend MaterialBlendMode,
	expectsTextures int, // clamped to [0, MaxCustomTextures]
	readsBackdrop bool,
	payload CompiledPayload,
) ShaderAsset

func (a ShaderAsset) Valid() bool
func (a ShaderAsset) Name() string
func (a ShaderAsset) Hash() uint64
func (a ShaderAsset) BlendMode() MaterialBlendMode
func (a ShaderAsset) ExpectsTextures() int
func (a ShaderAsset) ReadsBackdrop() bool
// Returns a copy with a deterministic CPU software fallback attached (or cleared when fn == nil).
// ALWAYS pass a package-level function — never an inline closure!
func (a ShaderAsset) WithSoftware(fn func(CustomFragInput) [4]float32) ShaderAsset

type CustomFragInput struct {
	UV         [2]float32                    // normalized [0, 1] across primitive bounds
	LocalPx    [2]float32                    // physical pixel offset from primitive top-left
	SizePx     [2]float32                    // primitive size in physical pixels
	Color      [4]float32                    // premultiplied tint * layer opacity
	U0, U1, U2 [4]float32                    // 12-float inline uniform bank
	SampleTex0 func(u, v float32) [4]float32 // premultiplied linear-sRGB RGBA (or zero)
	SampleTex1 func(u, v float32) [4]float32
	SampleTex2 func(u, v float32) [4]float32
	SampleTex3 func(u, v float32) [4]float32
}

type MaterialDesc struct {
	Name            string
	EntryPoint      string // empty defaults to "etch_main" in MaterialRegistry (AOT sets "_etch_custom_fs")
	BlendMode       MaterialBlendMode
	ExpectsTextures int  // advisory count (0..4) for DevTools
	ReadsBackdrop   bool // samples rendered backdrop on Tex0
	MSLSource       string
	MTLLib          []byte
	SPIRV           []byte
	HLSLSource      string
	DXIL            []byte // D3D12 accepts FXC DXBC (SHDR/SHEX) only; SM 6.x DXIL requires HLSLSource fallback
	SoftwareFrag    func(in CustomFragInput) [4]float32
	OnRelease       func() // runs after 3-frame GPU retire window (or immediately on Register/Update error)
}
```

### `MaterialDesc` Key Configuration Fields

::param-field
+++
name = "EntryPoint"
type = "string"
lang = "go"
default = '"etch_main" (manual) / "_etch_custom_fs" (AOT)'
+++
Entry function symbol name. `MaterialRegistry` defaults empty `EntryPoint` to `"etch_main"`, whereas AOT `ShaderAsset.toMaterialDesc` always sets `"_etch_custom_fs"` unless overridden in `CompiledPayload.EntryPoint`.
::

::param-field
+++
name = "BlendMode / ExpectsTextures / ReadsBackdrop"
type = "gpu.MaterialBlendMode / int / bool"
lang = "go"
default = "MaterialBlendPremul / 0 / false"
+++
Selects compositing blend (`Premul`, `Opaque`, `Add`), advisory bound texture count (`0..4`), and backdrop capture flag (`Tex0`).
::

::param-field
+++
name = "MSLSource / MTLLib / SPIRV / HLSLSource / DXIL / SoftwareFrag"
type = "string / []byte / func(gpu.CustomFragInput) [4]float32"
lang = "go"
+++
Per-backend shader payloads. Byte slices (`MTLLib`, `SPIRV`, `DXIL`) are defensively cloned on registration. Supply `SoftwareFrag` for deterministic `uitest.BackendSoftware` and CPU fallback.
::

::param-field
+++
name = "OnRelease"
type = "func()"
lang = "go"
+++
Invoked outside registry locks after `inFlightRetireFrames = 3` frames (on `UpdateMaterial`/`DeleteMaterial`), on surface `Close`, or immediately if `RegisterMaterial`/`UpdateMaterial` fails.
::

### Resource Lifecycle Methods (`c.Resources()` / `*ui.Root`)

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `UseShader` | `(asset gpu.ShaderAsset) gpu.MaterialHandle` | Lazily registers `asset` in `MaterialRegistry`, caches it by `(hash, swID, name, blend, expectsTextures, readsBackdrop)`, and deletes it automatically on `Root.Detach()`. |
| `RegisterMaterial` | `(desc gpu.MaterialDesc) (gpu.MaterialHandle, error)` | Allocates a generational slot (`uint16`, cap `65,535`). Calls `desc.OnRelease()` on error. |
| `UpdateMaterial` | `(h gpu.MaterialHandle, desc gpu.MaterialDesc) (gpu.MaterialHandle, error)` | Swaps descriptor, bumps `Gen` so backends recompile PSOs, retires previous `OnRelease` into the 3-frame retire ring. |
| `DeleteMaterial` | `(h gpu.MaterialHandle) bool` | Generation-checked removal; queues `OnRelease` in the 3-frame retire ring. |

---

## `ui.Shader`, `ui.MaterialShader`, and `ui.ShaderOpts`

`ekesti.dev/etch/ui` :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"}

`ui.Material` is a **268-byte, 100% Go-pointer-free, interface-free value type** (zero heap allocations). `ui.Shader` is zero-allocation sugar over `ui.Box(c).Material(ui.MaterialShader(shader, opts...))`.

```go [ui_shader.go]
func Shader(c *Ctx, shader gpu.ShaderSource, opts ...ShaderOpts) Node
func MaterialShader(shader gpu.ShaderSource, opts ...ShaderOpts) Material

type ShaderOpts struct {
	Width, Height, Radius, BackdropBlur float32
	Radii                               [4]float32
	Tint                                Color
	Uniforms                            [3][4]float32
	UniformChannels                     [3][4]Channel
	Tex0, Tex1, Tex2, Tex3              gpu.TextureHandle
	FilterNearest                       bool
	Alt                                 string
}

// Relevant immutable Material builders (also work on MaterialNativeGlass / MaterialFrosted):
// func (m Material) WithTint(c Color) Material
// func (m Material) WithUniforms(u [3][4]float32) Material
// func (m Material) WithUniformChannels(ch [3][4]Channel) Material
// func (m Material) WithTextures(t0, t1, t2, t3 gpu.TextureHandle) Material
// func (m Material) WithBackdropBlur(radius float32) Material
// func (m Material) FilterNearest() bool
// func (m Material) WithFilterNearest(nearest bool) Material
```

### `ui.ShaderOpts` Fields

::param-field
+++
name = "Width / Height"
type = "float32"
lang = "go"
default = "0"
+++
Explicit DIP dimensions applied by `ui.Shader` (ignored by `ui.MaterialShader`, which uses the host `ui.Node`'s layout size).
::

::param-field
+++
name = "Radius / Radii"
type = "float32 / [4]float32"
lang = "go"
default = "0"
+++
Uniform corner radius (`Radius > 0` takes precedence), or per-corner `[TL, TR, BR, BL]` radii. On `ui.MaterialShader`, the host node's `.Radius(...)` / `.Corners(...)` / `.CornerStyle(...)` drive the corner SDF directly.
::

::param-field
+++
name = "Tint"
type = "ui.Color"
lang = "go"
default = "ui.Color{} (opaque white)"
+++
Passed as premultiplied `frag.color`. Zero defaults to `[1, 1, 1, 1]` on `MaterialShader` (or `{curOp, curOp, curOp, curOp}` on `Canvas.DrawShader`).
::

::param-field
+++
name = "Uniforms"
type = "[3][4]float32"
lang = "go"
default = "zero"
+++
Static 48-byte uniform bank (`params.Uniforms()`), exposed as `frag.u0`, `frag.u1`, `frag.u2` (and unpacked into `struct Params`).
::

::param-field
+++
name = "UniformChannels"
type = "[3][4]ui.Channel"
lang = "go"
default = "zero"
+++
Per-slot L1 `ui.Channel` overrides mirroring `Uniforms` (`slot = row*4 + col`). Zero `Channel{}` slots retain static `Uniforms[row][col]`; active channels patch the GPU uniform slot in L1 `ChannelBank` with **zero L2 rebuilds**. See [Motion Specs and Channels](/reference/motion/specs-and-channels).
::

::param-field
+++
name = "Tex0 / Tex1 / Tex2 / Tex3"
type = "gpu.TextureHandle"
lang = "go"
default = "invalid"
+++
Up to `gpu.MaxCustomTextures` (**4**) external textures sampled via `etch_sample(0..3, uv)`.
::

::param-field
+++
name = "BackdropBlur"
type = "float32"
lang = "go"
default = "0"
+++
When `> 0`, schedules a coalesced RDG backdrop ROI blur (`CustomBindBackdrop`) and binds the blurred backdrop to `Tex0`. Pair with `backdrop=true` in the WGSL directive.
::

::param-field
+++
name = "FilterNearest"
type = "bool"
lang = "go"
default = "false"
+++
Selects nearest-neighbor (`true`) vs bilinear (`false`) filtering inside `etch_sample`.
::

::param-field
+++
name = "Alt"
type = "string"
lang = "go"
default = '""'
+++
Used by `ui.Shader` to attach `ui.Access{Role: input.RoleImage, Label: Alt}`.
::

---

## `go tool etch shaders` CLI Flags

| Command / Flag | Default | Behavior |
| :--- | :--- | :--- |
| `go tool etch shaders [dir]` | `.` | Discovers and compiles all `*.etch.wgsl` files under `dir`, writing OS-tagged `shaders_*_gen.go` files. |
| `--no-cache` | `false` | Bypasses `.etch/cache/shaders/<sha256>.json` incremental cache. |
| `--force-metallib` | `false` | Fails if macOS `xcrun -sdk macosx metal` / `metallib` is unavailable. |
| `--no-metallib` | `false` | Always embeds MSL 3.0 source in `shaders_darwin_gen.go` instead of precompiling `.metallib`. |
| `go tool etch build --no-shaders` | `false` | Skips automatic shader pre-compilation during `etch build` (see [CLI Reference](/reference/tooling/cli)). |

Wire `//go:generate go tool etch shaders .` in packages containing `*.etch.wgsl` files if you run `go generate ./...`.

---

## Hard Invariants and Anti-Patterns

::callout
+++
type = "caution"
title = "Critical WGSL shader pitfalls"
+++
1. **Never pass inline closures to `ShaderAsset.WithSoftware(fn)`:** `WithSoftware` derives `swID` from the Go function value header. An inline closure inside a builder allocates a distinct `swID` on every rebuild — leaking **process-global `shaderAssetSlots` (cap 65,535)**, per-surface **`MaterialRegistry` (cap 65,535)**, and compiling a new GPU PSO every frame. Always bind a package-level function once (`var MyShaderCPU = fx.MyShader.WithSoftware(mySoftwareFn)`).
2. **Always return premultiplied linear-sRGB RGBA:** Under default `blend=premul`, returning straight-alpha RGB (`vec4f(rgb, a)` without multiplying `rgb * a`) causes dark halos and blown-out blends.
3. **GPU PSO creation failures silently skip draws:** If a Metal, D3D12, or Vulkan backend fails to compile/create a custom PSO, that draw call is skipped silently with no log output. Common causes: stale/missing `shaders_<os>_gen.go`, mismatched `EntryPoint`, or driver compile error in hand-written native bytecode.
4. **D3D12 rejects SM 6.x DXIL without `HLSLSource`:** D3D12 pairs custom pixel stages with an FXC `vs_5_1` vertex stage and accepts only FXC DXBC (`SHDR`/`SHEX` chunks, rejecting `DXIL`/`ILDB`), falling back to `HLSLSource` via `d3dcompiler_47.dll` (`ps_5_1`). Never pass SM 6.x DXIL with an empty `HLSLSource`.
5. **Raw `go build` / `go test` does not compile `*.etch.wgsl`:** Always run `go tool etch shaders` after editing WGSL files before running raw `go build`, `go run`, or `go test`. (`etch build` and `etch dev` run it automatically.)
6. **Backdrop shaders bypass `Node.Cache`:** Any subtree containing a shader with `BackdropBlur > 0` (`CustomBindBackdrop`) automatically sets `LayerCacheBypass`.
::

## Debugging and Verification Hooks

- **Confirm the draw item and pixels live (`go tool etch ctl`):**
  - `go tool etch ctl xray` — verify `CustomDraws` and confirm the custom item is present and non-zero.
  - `go tool etch ctl pixel <x> <y>` — distinguish transparent shader output (`a == 0`) from a silently skipped PSO draw or clipped rect.
- **Enable GPU validation layers when a shader silently skips:**
  - Linux / Vulkan: `ETCH_VK_VALIDATION=1`
  - Windows / D3D12: `ETCH_D3D12_DEBUG=1`
  - Rebuild clean without cache: `go tool etch shaders --no-cache`
- **Deterministic headless tests (`ui/uitest`):** Attach a package-level `WithSoftware` callback and run `uitest.NewTestRoot(..., uitest.TestRootOpts{Backend: uitest.BackendSoftware})` to verify uniform packing, `UniformChannels` L1 stepping (`tv.StepFrame`), and pixel output via `tv.AssertGolden(t, name)`.
