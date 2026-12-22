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

```lineform
@title "RDGCompiler Lowering Pipeline (with Nested Offscreen RT Invariant)"

col gap=1.5 align=center {
  row gap=2.2 align=center {
    scene: box "GPUScene" fill=grid sub="Elides no-op LayerOpPush\n(TBDR & IMR)" detail="Retained items, spans, layer ops, and dirty ranges"
    paths: group "Lowering Path (Nested Offscreen RT Invariant)" badge="TBDR vs IMR" {
      col gap=1.1 align=stretch {
        tbdr: box "TBDR Memoryless" accent sub="parentMemless && depth <= 4 && !blur && !cache" detail="Metal UMA / Vulkan local_read tile-SRAM pass inside mainFB only"
        imr: box "Offscreen Scratch / Per-Group" sub="2 MiB / 2048² atlas or scissored per-group RT" detail="Used by IMR, blurred/cached layers, depth > 4, AND any child inside a non-memoryless offscreen RT"
      }
    }
  }
  row gap=2.2 align=stretch {
    opt: box "Snap, Coalesce, Hoist & ComputeROIBlur" fill=dots sub="clampAndPixels · hoist skips scissored/cached" detail="Snaps ROIs to physical pixels, merges non-overlapping scratch passes, hoists top-level ScratchRT pre-passes, and schedules tight ROI blur"
    exec: box "Backend Executor" fill=solid sub="Metal · D3D12 · Vulkan · Software" detail="Encodes linear RDGPlan into native GPU command buffers"
  }
}

scene#e -> [paths.tbdr#w, paths.imr#w] style=signal
[paths.tbdr#s, paths.imr#s] -> opt#n style=signal
opt#e -> exec#w style=signal
```

Four lowering details explain almost every offscreen-cost surprise:
- **Nested offscreen RT non-memoryless invariant:** TBDR memoryless attachments exist *only* inside the main framebuffer render pass (`parentMemless == true`). Any child layer nested inside a non-memoryless offscreen RT (a cached layer, a blurred layer, or an overflowed depth layer) **never** lowers as TBDR memoryless — it renders offscreen and composites into its parent RT.
- **Pixel-grid snapping (`clampAndPixels`):** Rounds offscreen ROIs outward to integer physical pixels so opacity/filter layers composite 1:1 with zero subpixel shimmer as transitions settle.
- **Pre-pass hoisting (`hoistScratchPrePasses`):** Moves independent top-level IMR ScratchRT passes ahead of `MainRender(mainFB)` to eliminate mid-frame mainFB Store→Load flushes (explicitly skipping memoryless and scissored/cached targets).
- **Tight ROI blur (`RDGPassComputeROIBlur`):** Pads blur bounds by `ceil(BlurRadius * 3)` DIPs and clamps to the viewport so blurred cards touch only their visible footprint.

## 120 Hz Frame Budget and `DirtyGrid` Partial Damage

To hold 120 Hz (**8.33 ms** total), keep CPU work under **4 ms** and GPU encode + present under **3 ms**, leaving headroom for thermal and VSync variance:

```lineform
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

```lineform
@title "DirtyGrid Partial-Damage Decision Flow"

row gap=2.2 align=center {
  col gap=1.8 align=center {
    mark: box "MarkRect & BufferAge Union" sub="1 DIP inflate · 16 DIP merge\n<= 4 disjoint rects" detail="Unions current damage with last BufferAge - 1 frames from 4-frame ring and expands intersecting blur LayerOps"
    gate: diamond "< 55% &\nage 1..4?" accent detail="Also checks no viewport resize and no non-ExportOnly export pass"
  }
  out: group "Scissor Decision" badge="4-FRAME RING" {
    col gap=1.8 align=stretch {
      part: box "Partial Scissor" accent fill=dots sub="<= 4 disjoint rects\n+ Present1" detail="Clips RDG passes to dirty rects and submits partial damage"
      full: box "Full-Frame Render" fill=hatch sub="Unclipped MainFB pass\n>= 55% or resize / age" detail="Triggered on >= 55% damage, resize, or BufferAge 0 / > 4"
    }
  }
}

mark#s -> gate#n style=signal
gate#e -> out.part#w "yes" style=signal accent
gate#e --> out.full#w "no"
```

## Opt-In Static Layer Caching (`Node.Cache`)

For visually heavy static subtrees (cards with shadows, gradients, badges, and many child primitives) that translate, fade, or zoom on L1, call **`h.Cache()`** (`ui.CacheLayer`) or **`h.Cache(ui.CacheScaled)`**:

```lineform
@title "Node.Cache() (CacheLayer / CacheScaled) Hash, Hit, Miss & 64-Entry LRU"

row gap=2.4 align=center {
  col gap=1.8 align=center {
    hash: box "syncCachedLayers (L1)" sub="Local-space FNV-1a hash\nauto-bypass > 4096² / rot" detail="Ignores outer translate, outer opacity/blend/color-filter, and non-clipping rect clips; auto-bypasses on rot/shear/persp, backdrop, or > 4096² px"
    gate: diamond "Cache Hit &\nCacheDimsMatch?" accent detail="CacheLayer requires exact px; CacheScaled allows [0.5x, 2.0x] with bilinear resampling"
  }
  res: group "Lookup Outcome" badge="64-ENTRY LRU" {
    col gap=1.8 align=stretch {
      hit: box "Cache Hit" color=green fill=dots sub="1 quad blit · keeps bitmap glyphs\nCachedLayerHits++" detail="IsDescendantOfHitCache skips child passes; CachedLayerHits++"
      miss: box "Cache Miss" color=yellow fill=hatch sub="Persistent scissored RT (not hoisted)\n120 idle frames · Misses++" detail="Rasterizes subtree once; 64-entry LRU / 120 idle frames per renderer; CachedLayerMisses++"
    }
  }
}

hash#s -> gate#n style=signal
gate#e -> res.hit#w "hit" style=signal color=green
gate#e --> res.miss#w "miss" color=yellow
```

- **Exact reuse & scale tolerance:** `CacheLayer` reuses the bitmap across outer translations, opacity/blend/color-filter changes, and non-clipping scroll clips while physical pixel dimensions match. `CacheScaled` extends reuse across smooth scaling within **`[0.5x, 2.0x]`** (`CacheDimsMatch`) with bilinear resampling — and both modes **keep crisp native bitmap glyphs** instead of snapping text to vector outlines.
- **Bounded LRU eviction:** Across all 4 backends (**Metal**, **D3D12**, **Vulkan**, **Software**), `cacheRTs` evicts entries idle for **120 frames**, LRU-evicts past **64 entries**, and clears on residency drop or `App.OnMemoryWarning`.
- **When to skip it:** Avoid caching tiny 1–5 node widgets or subtrees whose interior animates every frame (which would miss every frame and evict genuinely expensive cards). Check efficiency via `CachedLayerHits` and `CachedLayerMisses` in `internal/gfx/gpu.FrameStats` / `etch ctl xray`.

## Visibility Culling and L2 Motion Performance Guards

Per rendered frame, `SelectSceneCullMode` picks between `CullCPU` (zero-alloc CPU draw list) and `CullGPU` (compute culling) using `s.motionActive.Load()` (true for *any* active continuous motion — scroll, spring, pan, or L2 follow-up), dirty area fraction, and TBDR vs IMR thresholds. In dev mode and `uitest`, Etch also enforces zero-production-overhead **L2 motion guards** (`l2_anim_heavy_scope` and `frequent_root_rebuild`) to catch accidental 60–144 Hz Go rebuild loops early:

```lineform
@title "SelectSceneCullMode (CPU vs GPU) & L2 Motion Performance Guards"

col gap=1.6 align=stretch {
  cull: group "L0 Visibility Culling" badge="PER FRAME" {
    row gap=2.8 align=stretch {
      sel: box "SelectSceneCullMode" accent sub="motionActive >= 256 -> GPU · Partial <= 1,000 TBDR / 5,000 IMR" detail="Partial <= 1,000 TBDR / 5,000 IMR -> CPU; Full < 1,000 -> CPU; else GPU"
      pass: box "Pass A + Pass B" fill=solid sub="Opaque depth + PSO buckets · KindCustom -> CPU" detail="KindCustom always runs on CPU draw-list path for deterministic PSO/texture order"
    }
  }
  guards: group "L2 Motion Perf Guards (Dev / uitest)" badge="0 PROD COST" {
    row gap=2.8 align=stretch {
      heavy: box "l2_anim_heavy_scope" color=yellow sub="Root >20 or child >32 nodes / >500µs (>=3 frames)" detail="Fires on root (>20 nodes) or child (>32 nodes or >20 nodes & >500µs for >=3 frames)"
      rootw: box "frequent_root_rebuild" color=red sub="Root >32 nodes >=10x / 250ms (no input/resize)" detail="Catches State.Set / WakeAfter frame loops without input or resize"
    }
  }
}

cull.sel#e -> cull.pass#w style=signal
cull.sel#s --> guards.heavy#n "L2 rebuild?"
cull.pass#s --> guards.rootw#n "root churn?"
```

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

```lineform
@title "GPU Startup, Device-Lost Recovery & Software Fallback"

@style err {
  style=dashed
  color=red
}

grid cols=3 col_gap=2.2 row_gap=2.0 align=center {
  init: chip "Startup" row=1 col=1 fill=solid detail="Resolves backend preference (auto)"
  probe: diamond "GPU Init?" row=1 col=2 detail="macOS Metal->Vulkan->SW · Win D3D12->SW · Linux Vulkan->SW"
  active: box "Active GPU" row=1 col=3 accent sub="Presenting frames" detail="Healthy GPU swapchain presenting frames"

  retry: diamond "Single Retry?" row=2 col=3 detail="Destroys lost renderer, marks pools dirty, retries GPU once"
  sw: box "Software" row=3 col=2 fill=hatch sub="Permanent CPU fallback" detail="Deterministic pure-Go CPU fallback for this surface"
}

init#e -> probe#w style=signal
probe#e -> active#w "OK" style=signal accent
active#s --> retry#n "ErrDeviceLost" use=err
retry#e -> active#e "recreate OK" style=signal curve=smooth
probe#s --> sw#n "init failed" use=err
active#s --> sw#e "early error" use=err
retry#w --> sw#e "retry failed" use=err
```

- **First-frame safety net:** Any non-skipped GPU error before the first presented frame switches that surface permanently to `Software`.
- **Single retry:** `ErrDeviceLost` increments `DeviceLostCount`, marks full pool and damage state dirty, destroys the lost renderer, and retries GPU creation **once**. A second failure switches permanently to `Software`.

## Five Production Fast-Path Rules

1. **Keep live regions inside tight `ui.Scope`s** so `DirtyGrid` stays well below the 55% full-frame threshold.
2. **Drive continuous animation at L1** (`Animate`, `Interactive`, `Presence`, `Spring`/`Transition`/`Tween` + `Bind()` / `Mix` / `ShaderOpts.UniformChannels`), reserving `Channel.Observe(c)` for tiny `<= 20`-node leaf scopes (or `control.ObservedText`).
3. **Use `ref.RequestDraw()` for live canvases and `.Cache()` / `.Cache(ui.CacheScaled)` selectively** on complex static cards that move, fade, or zoom in bulk.
4. **Keep `Isolate` nesting `<= 4`** (TBDR tile SRAM) and top-level IMR scratch areas **`<= 2 MiB`**; prefer `Canvas.PushOpacity` over `PushLayer`.
5. **Bound backdrop blurs tightly, parse SVGs and upload images once, and bind `WithSoftware` to package-level functions** — then guard every PR with `tv.AssertNoDevWarnings(t)` in [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest).
