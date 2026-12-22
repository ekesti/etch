+++
title = "GPU Backends and Performance"
nav_title = "Backends and Performance"
description = "Performance handbook for Etch's Metal, Direct3D 12, Vulkan 1.3, and Software backends: RDGCompiler lowering, 120 Hz budget, DirtyGrid partial damage, Node.Cache, visibility culling, profiling loops, and device-loss recovery."
+++

# GPU Backends and Performance

Etch's rendering pipeline :badge[L0]{variant="important"} :badge[L1]{variant="tip"} targets **sustained 120 Hz (8.33 ms)** responsiveness with **zero steady-state heap allocations per frame**.

::callout
+++
type = "note"
title = "Internal scope and reference tables"
+++
`RDGCompiler`, `Caps`, `FrameStats`, `DirtyGrid`, `SceneUploadTracker`, and `PagedAtlas` live in `internal/gfx/*` and `internal/rt` (never import them directly). This guide explains *why* they behave as they do and how to profile them; for exact capability matrices, culling thresholds, 8 `probe.Phase` stages (+ composite `render_ms`), and `DevWarning` contracts, see [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends) and [Diagnostics Reference](/reference/tooling/diagnostics).
::

## Backend Architectures

Etch adapts the same `GPUScene` to each GPU's memory hierarchy without forcing platform branches in your UI code:

:::tabs{group="gpu-backend" label="GPU and CPU Backend Architectures"}
::tab{label="Metal 3.0+" value="metal" badge="TBDR / UMA"}
- **Memoryless tile-SRAM layers:** Isolated layers (`Opacity`, `Isolate(blend)`, masks) without blur or caching up to depth **4** (`DefaultMaxMemorylessDepth`) lower to `MTLStorageModeMemoryless` inside the main render pass — zero DRAM traffic.
- **UMA uploads:** Default to `MTLStorageModeShared` (`texReplaceRegion`), auto-promoting in-flight sampled atlas pages to FIFO blit staging copies (force unconditionally with `ETCH_METAL_STAGED_BLIT=1`).
- **Live resize & residency:** Steady state acquires drawables asynchronously off the UI thread; live resize enables `presentsWithTransaction` to eliminate rubber-banding. macOS 15+ tracks resources via `MTLResidencySet`.
::
::tab{label="Direct3D 12" value="d3d12" badge="IMR + DComp"}
- **2 MiB L2 scratch atlas:** Top-level transient layers pack into a reusable `2048 × 2048` atlas capped at `DefaultIMRScratchBudgetBytes = 2 MiB` so scratch writes stay hot in GPU L2 cache.
- **Per-group overflow:** Layers exceeding 2 MiB / `2048²` or nested inside another offscreen layer spill to scissored per-group RTs (`UseScissoredPerGroup`) to avoid read/write feedback loops.
- **DirectComposition & `Present1`:** Transparent/frameless windows composite via `dcomp.dll`, and partial damage submits physical dirty rects to `IDXGISwapChain1#Present1`. Diagnostic flags: `ETCH_D3D12_DEBUG=1`, `ETCH_D3D12_SCISSORED_PER_GROUP=1`, and experimental `ETCH_D3D12_ROV=1`.
::
::tab{label="Vulkan 1.3" value="vulkan" badge="IMR / TBDR"}
- **Dynamic rendering & `synchronization2`:** Uses Vulkan 1.3 dynamic rendering, `vkCmdPipelineBarrier2`, and `vkQueueSubmit2` on Wayland (`wlx` / `xdg-shell`).
- **Adaptive TBDR vs IMR:** Automatically switches to `RDGLowerTBDRMemoryless` (`UseLocalRead: true`) when `LAZILY_ALLOCATED` + `VK_KHR_dynamic_rendering_local_read` are supported; desktop IMRs use the 2 MiB L2 scratch atlas.
- **Sub-allocation & validation:** Small textures share pooled `VkDeviceMemory` blocks (`vkImagePool`). Enable validation layers with `ETCH_VK_VALIDATION=1`.
::
::tab{label="Software" value="software" badge="CPU Oracle"}
- Full pure-Go parity: circular/squircle/bevel SDFs, quadratic/cubic curves, Oklab/sRGB gradients, all 21 `BlendMode`s, Gaussian and progressive blur, NV12/I420 conversion, `CacheLayer`/`CacheScaled`, and `WithSoftware` custom shaders.
- Serves as the deterministic pixel oracle for [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) and the automatic fallback when no GPU is available.
::
:::

## How `RDGCompiler` Lowers Your Scene

Every rendered frame, `RDGCompiler.Compile` lowers `GPUScene` into a linear `RDGPlan` with zero steady-state heap allocations. First it elides paired no-op `LayerOpPush`/`Pop` ops on **both** TBDR and IMR (opacity `1`, `BlendNormal`, no mask/blur/color-filter/cache). Then each real layer takes one of two paths:

```lineform inspector
@title "RDGCompiler Memory Hierarchy: TBDR Tile SRAM vs IMR L2 Scratch & Nested RTs"
@projection iso

stack dz=2.7 {
  dram: plate "Offscreen Scissored Per-Group RT (DRAM)" sub="Nested RTs · non-memless child (d870e852) · 64-LRU Cache" size=[24.8, 3.2] color=magenta fill=hatch detail="Isolates nested offscreen layers, any child of a non-memoryless RT (d870e852), and persistent Node.Cache targets (not hoisted)"
  roi: plate "ComputeROIBlur Scratch (Viewport-Clamped)" sub="ceil(Blur × 3) pad · clampAndPixels snapped" size=[24.8, 3.2] color=yellow fill=dots detail="Inserted only when blur or backdrop effects exist; snaps ROIs outward to integer physical pixels"
  l2: plate "IMR 2 MiB L2 Scratch Atlas (2048²)" sub="Top-level transient layers · hoisted pre-pass" size=[24.8, 3.2] color=blue fill=grid detail="D3D12 & desktop Vulkan shelf-pack top-level layers into 2 MiB L2 atlas; hoistScratchPrePasses runs ahead of MainFB"
  sram: plate "TBDR On-Chip Tile SRAM (Memoryless)" sub="0 DRAM · parentMemless && depth <= 4 · !blur !cache" size=[24.8, 3.2] accent fill=solid detail="Apple Silicon Metal UMA & Vulkan local_read keep transient layers in on-chip Tile SRAM inside MainFB"
  mainfb: plate "MainFB Render Pass (No-Op Elided)" sub="GPUScene -> linear RDGPlan (0 steady allocs)" size=[24.8, 3.2] color=green detail="Elides opacity-1 normal-blend wrappers on both TBDR & IMR, then composites surviving layers"
}

note mainfb "1 · No-op elision & composite" side=e
note sram "2 · TBDR Tile SRAM (0 DRAM)" side=e
note l2 "3 · IMR L2 atlas (hoisted)" side=e
note roi "4 · Tight ROI blur (snapped)" side=e
note dram "5 · Non-memless RT & Cache" side=e

@step "1. TBDR On-Chip Tile SRAM (0 DRAM)" focus=[mainfb, sram] caption="Metal UMA & TBDR Vulkan lower unblurred, uncached layers (depth <= 4, parentMemless == true) into Tile SRAM inside MainFB."
@step "2. IMR 2 MiB L2 Scratch & Hoisting" focus=[mainfb, l2, roi] caption="D3D12 & desktop IMR pack top-level layers into a 2 MiB 2048² L2 atlas and hoist pre-passes ahead of MainFB to avoid Store->Load flushes."
@step "3. Nested / Cached Isolation (d870e852)" focus=[mainfb, dram, roi] caption="Children inside any non-memoryless offscreen RT never lower memoryless; nested/overflowed/64-LRU Cache layers isolate in scissored RTs."
```

Four lowering details explain almost every offscreen-cost surprise:
- **Nested offscreen RT non-memoryless invariant:** TBDR memoryless attachments exist *only* inside the main framebuffer render pass (`parentMemless == true`). Any child layer nested inside a non-memoryless offscreen RT (a cached layer, a blurred layer, or an overflowed depth layer) **never** lowers as TBDR memoryless — it renders offscreen and composites into its parent RT.
- **Pixel-grid snapping (`clampAndPixels`):** Rounds offscreen ROIs outward to integer physical pixels so opacity/filter layers composite 1:1 with zero subpixel shimmer as transitions settle.
- **Pre-pass hoisting (`hoistScratchPrePasses`):** Moves independent top-level IMR ScratchRT passes ahead of `MainRender(mainFB)` to eliminate mid-frame mainFB Store→Load flushes (explicitly skipping memoryless and scissored/cached targets).
- **Tight ROI blur (`RDGPassComputeROIBlur`):** Pads blur bounds by `ceil(BlurRadius * 3)` DIPs and clamps to the viewport so blurred cards touch only their visible footprint.

## 120 Hz Frame Budget and `DirtyGrid` Partial Damage

To hold 120 Hz (**8.33 ms** total), keep CPU work under **4 ms** and GPU encode + present under **3 ms**, leaving headroom for thermal and VSync variance:

```lineform inspector
@title "120 Hz (8.33 ms) Frame Budget Breakdown"

lanes size=[37, 0] ticks=["0ms", "2.1ms", "4.2ms", "6.2ms", "8.33ms"] {
  phase "CPU (< 4 ms)" from=0 to=4.0 accent
  phase "GPU (< 3 ms)" from=4.0 to=7.0
  phase "Slack" from=7.0 to=8.33

  cpu: lane "CPU Main" {
    inp: bar "Input & L1" from=0 to=1.1 accent detail="HitIndex dispatch + L1 ChannelBank step"
    bld: bar "Build & Layout" from=1.1 to=2.8 detail="Dirty L2 scope reconcile and flex/grid layout"
    cmp: bar "RDG Compile" from=2.8 to=3.9 detail="Zero-alloc pass lowering"
  }
  gpu: lane "GPU Queue" {
    enc: bar "gpu_encode" from=3.9 to=5.5 fill=solid detail="Command buffer encoding and delta uploads"
    prs: bar "gpu_present" from=5.5 to=7.0 fill=solid detail="Drawable acquire and swapchain present"
  }
  vsync: lane "VSync" {
    margin: bar "margin" from=7.0 to=8.33 detail="Thermal and vsync headroom before next 120 Hz deadline"
  }
}

cpu.cmp -> gpu.enc style=signal
```

### Partial Damage (`DirtyGrid`)

When only a cursor, counter, or small widget mutates, `DirtyGrid` inflates each dirty box by **1 DIP**, merges rectangles within **16 DIPs** into at most **4 disjoint rects**, and unions the last `BufferAge - 1` frames from its 4-frame history ring. As long as merged damage stays **under 55%** of the viewport (and `BufferAge` is `1..4` with no resize), Etch scissors rendering to those rectangles and submits partial damage to the OS compositor:

```lineform inspector
@title "DirtyGrid Spatial Damage Merging & 4-Frame BufferAge Ring"

row gap=2.2 align=center {
  vp: manual size=[23.5, 14.5] {
    frame: group "Viewport (MainFB · < 55% Scissor Gate)" at=[0, 0] size=[23.5, 14.5] padding=0.5 border=solid {
      r1: region "Merged #1 (<=16 DIP)" at=[1.0, 2.0] size=[10.5, 4.4] color=cyan fill=dots detail="Adjacent dirty boxes within 16 DIPs merge after +1 DIP inflate"
      r2: region "Rect #2 (+1 DIP)" at=[13.2, 2.4] size=[8.4, 3.6] accent detail="Isolated widget mutation inflated by +1 DIP and snapped to physical px"
      old: region "BufferAge Union (f-1)" at=[1.4, 8.2] size=[11.0, 4.2] color=yellow fill=hatch detail="Prior backbuffer damage unioned for BufferAge > 1 (up to 4 disjoint rects)"
      clean: box "Untouched (Skipped)" at=[14.2, 8.4] size=[7.8, 3.8] border=dashed detail="Not rasterized during scissored partial Present1 pass"
    }
  }
  col gap=1.3 align=stretch {
    ring: record "4-Frame History Ring" accent detail="Resolve(BufferAge) unions the last BufferAge - 1 frames; BufferAge 0 or > 4 triggers full frame" {
      s3: "f-3 · oldest slot" color=blue
      s2: "f-2 · age=3 union" color=yellow
      s1: "f-1 · age=2 union" color=yellow badge="UNION"
      s0: "f   · current (<=4)" color=cyan badge="ACTIVE"
    }
    rule: record "Partial vs Full Gate" detail="Promotes to unclipped MainFB on >= 55% area, resize, non-ExportOnly export, or invalid BufferAge" {
      part: "< 55% & age 1..4 -> Present1" color=green badge="SCISSOR"
      full: ">= 55% or resize -> Full FB" color=red badge="FULL"
    }
  }
}

dim vp.frame.r1#w .. vp.frame.r1#e "+1 DIP inflate · <=16 DIP merge" offset=-1.5 color=cyan
dim vp.frame#w .. vp.frame#e "Merged area < 55% -> <= 4 disjoint scissor rects" offset=1.2 color=green

@step "1. +1 DIP Inflate & 16 DIP Merge (Frame f)" focus=[vp.frame.r1, vp.frame.r2, ring] caption="Each dirty rect inflates by +1 DIP; rects within 16 DIPs coalesce into at most 4 disjoint rectangles in current ring slot f."
@step "2. BufferAge Union -> Scissored Present1" focus=[vp.frame.r1, vp.frame.r2, vp.frame.old, vp.frame.clean, ring, rule] caption="For BufferAge 1..4, DirtyGrid unions missed prior slots (f-1..f-3). Under 55% area, RDG scissors passes and skips untouched pixels."
@step "3. >= 55% Area, Resize, or Age 0/>4 -> Full FB" focus=[vp.frame, rule] caption="If unioned damage reaches 55% of viewport, window resizes, or BufferAge is 0 / > 4, Etch promotes cleanly to an unclipped full-frame pass."
```

## Opt-In Static Layer Caching (`Node.Cache`)

For visually heavy static subtrees (cards with shadows, gradients, badges, and many child primitives) that translate, fade, or zoom on L1, call **`h.Cache()`** (`ui.CacheLayer`) or **`h.Cache(ui.CacheScaled)`**.

- **Exact reuse & scale tolerance:** `CacheLayer` reuses the bitmap across outer translations, opacity/blend/color-filter changes, and non-clipping scroll clips while physical pixel dimensions match. `CacheScaled` extends reuse across smooth scaling within **`[0.5x, 2.0x]`** (`CacheDimsMatch`) with bilinear resampling — and both modes **keep crisp native bitmap glyphs** instead of snapping text to vector outlines.
- **Bounded LRU eviction:** Across all 4 backends (**Metal**, **D3D12**, **Vulkan**, **Software**), `cacheRTs` evicts entries idle for **120 frames**, LRU-evicts past **64 entries**, and clears on residency drop or `App.OnMemoryWarning`.
- **When to skip it:** Avoid caching tiny 1–5 node widgets or subtrees whose interior animates every frame (which would miss every frame and evict genuinely expensive cards). Check efficiency via `CachedLayerHits` and `CachedLayerMisses` in `internal/gfx/gpu.FrameStats` / `etch ctl xray`.

## Visibility Culling and L2 Motion Performance Guards

Per rendered frame, `SelectSceneCullMode` picks between `CullCPU` (zero-alloc CPU draw list) and `CullGPU` (compute culling) using `s.motionActive.Load()` (true for *any* active continuous motion — scroll, spring, pan, or L2 follow-up), dirty area fraction, and TBDR vs IMR thresholds. In dev mode and `uitest`, Etch also enforces zero-production-overhead **L2 motion guards** (`l2_anim_heavy_scope` and `frequent_root_rebuild`) to catch accidental 60–144 Hz Go rebuild loops early.

Reactive expression capacities are **root-wide** (`ui/view.go`): `ui.Mix` color expressions draw from a deduplicated 20-bit generational pool (**1,048,575 slots**, auto-swept on channel release), `Channel` expressions grow dynamically with `ChannelID.Slot()`, and frame `dt` clamps to **`[1 ms, 33 ms]`** so springs never explode after OS sleep or debugger pauses.

## Profiling Loop (`etch ctl` and `etch trace`)

When a frame breaches 8.33 ms, capture the exact outlier, inspect which of the **8 `probe.Phase` stages** (+ composite `render_ms`) spiked, and turn the reproduction into a regression test:

```bash [profile_loop.sh]
# 1. Start with live reload and local probe server
go tool etch dev --live

# 2. Capture diagnostics on the first 120 Hz budget breach
go tool etch ctl when 'total_ms > 8.33ms' --once \
  --do 'capture snap' --do 'jank bundle 3' --do 'screenshot --out jank.png' --wait 30s

# 3. Record an interactive trace with builder callsite attribution
go tool etch ctl callsites on
go tool etch ctl trace start
# ... reproduce jank ...
go tool etch ctl trace stop --out trace.json

# 4. Export Perfetto timeline (https://ui.perfetto.dev) and generate a uitest replay
go tool etch trace export trace.json -o trace.perfetto.json
go tool etch trace gen-test trace.json -o perf_replay_test.go --pkg myapp_test --name replayJankFlow
```

Inspect live warnings, pool uploads, and damage rectangles anytime with `etch ctl status`, `perf`, `summary`, `warnings`, `xray`, `memory`, and `probe overlay damage`. For the full 9-field phase triage table, see [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends).

## Device-Loss Recovery and Backend Fallback

Startup backend probe order (`pref = "auto"`): macOS `Metal → Vulkan → Software`; Windows `Direct3D 12 → Software`; Linux `Vulkan → Software`.

::callout
+++
type = "note"
title = "No desktop backend override env var"
+++
There is **no** `ETCH_BACKEND` or `ETCH_SOFTWARE` env var for desktop windows. Explicit backend selection exists only in headless tests (`uitest.BackendSoftware` / `uitest.BackendNoop`) and `etch ctl screenshot --backend`.
::

- **First-frame safety net:** Any non-skipped GPU error before the first presented frame switches that surface permanently to `Software`.
- **Single retry:** `ErrDeviceLost` increments `DeviceLostCount`, marks full pool and damage state dirty, destroys the lost renderer, and retries GPU creation **once**. A second failure switches permanently to `Software`.

## Five Production Fast-Path Rules

1. **Keep live regions inside tight `ui.Scope`s** so `DirtyGrid` stays well below the 55% full-frame threshold.
2. **Drive continuous animation at L1** (`Animate`, `Interactive`, `Presence`, `Spring`/`Transition`/`Tween` + `Bind()` / `Mix` / `ShaderOpts.UniformChannels`), reserving `Channel.Observe(c)` for tiny `<= 20`-node leaf scopes (or `control.ObservedText`).
3. **Use `ref.RequestDraw()` for live canvases and `.Cache()` / `.Cache(ui.CacheScaled)` selectively** on complex static cards that move, fade, or zoom in bulk.
4. **Keep `Isolate` nesting `<= 4`** (TBDR tile SRAM) and top-level IMR scratch areas **`<= 2 MiB`**; prefer `Canvas.PushOpacity` over `PushLayer`.
5. **Bound backdrop blurs tightly, parse SVGs and upload images once, and bind `WithSoftware` to package-level functions** — then guard every PR with `tv.AssertNoDevWarnings(t)` in [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest).
