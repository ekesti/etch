+++
title = "Architecture"
nav_title = "Architecture"
description = "Etch's four strictly layered tiers (L3 Kit, L2 Retained Arena UI, L1 ChannelBank and Compositor, L0 GPUScene and RDG Compiler) and zero-CGO platform bindings."
+++

# Architecture

Vertically integrated pure-Go desktop UI and GPU runtime :badge[CGO_ENABLED=0]{variant="accent"}. Four strictly layered tiers — :badge[L3]{variant="accent"} → :badge[L2]{variant="info"} → :badge[L1]{variant="tip"} → :badge[L0]{variant="important"} — over a pure-Go platform substrate (`sys`, `native`, `internal/os`, `c0`).

::callout{type="important" title="The Guiding Runtime Invariant"}
Steady-state scrolling, hovering, springing, FLIP transitions, and partial repaints run at display refresh rate with **zero Go UI rebuilds**, **zero per-frame heap allocations**, and **zero GC pointer-scan pressure**.
::

## 1. Semantic Tier DAG

`TestSemanticTierImportDAG` ([`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go)) enforces strictly downward imports so higher layers never leak into lower ones:

```lineform
@title "Six-Tier Semantic Architecture Stack"
@projection iso
@origin [11, 17]

stack dz=3.2 {
  os: plate "OS · sys/* · native/*" size=[9, 7] fill=solid detail="etch, sys/*, native/*, i18n, c0/purego/wlx"
  l0: plate "L0 · gfx/* · gpu/*" size=[9, 7] fill=hatch detail="GPUScene, RDGCompiler, Metal/D3D12/VK/SW"
  l1: plate "L1 · motion · internal/rt" size=[9, 7] accent detail="ChannelBank, HitIndex, DirtyGrid, Pacer"
  l2: plate "L2 · ui · ui/uitest" size=[9, 7] fill=grid detail="Retained arena, scopes, layout, segments"
  l3: plate "L3 · kit/*" size=[9, 7] fill=dots detail="Public imports only — zero internal/*"
  app: plate "Application" size=[9, 7] detail="Composes any public layer"
}

app -> l3 at=[8.2, 1.2] style=signal
l3 -> l2 at=[8.2, 2.5] style=signal
l2 -> l1 at=[8.2, 3.8] style=signal
l3 -> l0 at=[8.2, 5.1] style=signal
l3 -> os at=[8.2, 6.3] style=signal

note app "Composes any public layer" side=e
note l3 "Public imports only — zero internal/*" side=e
note l2 "Retained arena, scopes, layout, segments" side=e
note l1 "ChannelBank, HitIndex, DirtyGrid, Pacer" side=e
note l0 "GPUScene, RDGCompiler, Metal/D3D12/VK/SW" side=e
note os "etch, sys/*, native/*, i18n, c0/purego/wlx" side=e

dim [0.2, 7] .. [0.2, 22] "imports only point down" offset=0
```

## 2. End-to-End Frame Lifecycle

When an input event, reactive `State.Set`, or VSync tick arrives, Etch runs only the exact stages needed for that change:

```lineform
@title "End-to-End Frame Lifecycle"

sequence gap=2.4 {
  os: box "OS / VSync"
  l1: box "L1 Surface" accent
  l2: box "L2 ui.Root"
  rdg: box "RDG Compiler"
  gpu: box "GPU Backend"

  os -> l1 "SurfaceEvent"
  alt "L1-only interaction" {
    l1 -> l1 "step channels & patch" accent
  } else "State or structure change" {
    l1 -> l2 "Deliver event"
    l2 -> l2 "rebuild & emit"
    l2 -> l1 "CommitScene"
  }
  alt "Idle" {
    l1 --> os "IdleSkip"
  } else "Dirty" {
    l1 -> rdg "damage & cull"
    rdg -> rdg "compile plan"
    rdg -> gpu "Render"
    gpu --> os "Present"
  }
}
```

## 3. L2: Retained Arena UI (`ui`)

Unlike immediate-mode frameworks that allocate a fresh widget tree every frame—or virtual-DOM frameworks that diff heap-allocated object graphs—`ui.Root` stores the live UI tree in **flat, 256-slot paged parallel slabs** (Structure-of-Arrays):

- **Core dense tables (`pagedTable`):** `headers` (`nodeHeader`), `styles` (`layoutStyle`), `boxes` (`layoutBox`), `visuals` (`visualFacet`), and `caches` (`measureCacheSlot`).
- **Pooled tables:** `textPool` and `interactPool` with free lists, allocated only for nodes that render text or handle input.
- **Sparse feature maps:** `borders`, `shadows`, `brushes`, `transforms`, `filters`, `grids`, `draws`, `images`, `svgs`, `scrolls`, `materials`, `portals`, `unmounts`, `accesses`—paid for only on nodes that opt into them.

```lineform
@title "ui.Root Structure-of-Arrays Arena & 16-Byte Value Handle"

row gap=2.8 align=center {
  handle: packet "ui.Node (16 B · pointer-free)" accent detail="Value handle passed through builders with zero heap allocation" {
    "*Ctx": 64 color=cyan
    NodeID: 32 color=blue
    gen: 32 color=yellow
  }
  dense: cards "Paged Dense Slabs (256/page)" sub="headers · styles · boxes · visuals · caches" fill=grid detail="Contiguous SoA slabs indexed directly by NodeID"
  col gap=1.4 align=stretch {
    pooled: record "Pooled Tables" detail="Allocated only for text or interactive nodes" {
      textPool: "free-list" badge="OPT"
      interactPool: "free-list" badge="OPT"
    }
    sparse: record "Sparse Facet Maps" fill=hatch detail="Paid for only on nodes that opt in; O(facets) unmount" {
      "borders / shadows": "SparseMask"
      "transforms / clips": "SparseMask"
      "scrolls / materials": "SparseMask"
    }
  }
}

handle::e -> dense::w "index" style=signal
dense::e --> pooled::w "opt-in"
dense::e --> sparse::w "SparseMask"
```

### Value Nodes and Fine-Grained Scopes

- **`ui.Node`** is a 16-byte pointer-free value (`*Ctx`, `NodeID`, generational `uint32`). `ui.Size` (8 bytes), `ui.Channel` (12 bytes), `ui.Color` (20 bytes), and [`ui.Material`](./guides/core/styling-and-chrome.md) (88 bytes) are all pointer-free value types, keeping build passes cache-friendly and GC-quiet.
- **Zero-value embeddable controllers:** `ui.State[T]`, `ui.Ref`, and `ui.ScrollState` are usable at their zero value inside plain Go structs. Combined with `ui.Use[T](c, init...) *T`, a stateful widget allocates a single struct on mount instead of separate per-hook allocations.
- **[`ui.Scope`](./guides/core/roots-scopes-and-state.md) and `ui.Memo[P comparable]`**: `State[T].Get(c)` records a subscription on the active `scopeID`. When `State.Set` fires (from any goroutine), only subscribed scopes are enqueued dirty. Clean `ui.Memo(c, props, fn)` subtrees skip in O(1) when `props == prevProps` and inner reactive reads (`State`, `EnvKey`, `Env`, per-node `Ref` focus) are clean—with zero closure allocations when `fn` is a named function.
- **Keyed and auto-virtualized `ui.For` / `ui.ForN`**: Each item gets its own keyed retained `Scope` so reorders, insertions, and filtering preserve unchanged items; for comparable item types, `ui.For` automatically diffs `item != prevItem` on parent rebuild. Both `ui.For` (slice-backed) and `ui.ForN` (count-indexed) share the same Fenwick/uniform prefix tree (`forList`) inside scrollable `Col` or `Row` containers to resolve visible item ranges in O(log N) time and defer offscreen scope realization and layout automatically.

### Layout Cache and Scope-Local Relayout

- `ui.Root.layoutAll` checks `nodeDirtyAnyLayout` and caches per-node measure/arrange results in `measureCacheSlot`.
- When only inner scopes rebuilt and did not alter their outer box constraints, **scope-local relayout (`tryScopeLocalRelayout`)** finishes layout without walking the full tree.
- Layout supports Flexbox (`Row`/`Col`), `Wrap`, CSS-style `Grid` (`TrackFixed`, `TrackFr`, `TrackMinMax`, `TrackAuto`, `TrackMinContent`, `TrackMaxContent`, `TrackFitContent`), `ZStack`, absolute/inset overlays (`Absolute()`), viewport-clamped anchored portals (`PortalOpts.AnchorRef`), and `CustomLayout`.

### Retained-Segment Emission

L2 emits into L1 `SceneStore` using a **unified retained-segment model** (`emit_retained.go`):
- Clean scope subtrees, pure text leaves, large document paragraph bands, and custom `Draw` leaves keep their encoded `rt.SegmentID` payloads across frames.
- On incremental updates, unchanged segments are reused by order reference (`OrderEntry{ID, BaseXF, BaseClip}`) without re-encoding primitives or re-shaping glyph runs.

## 4. L1: Motion and Compositor Runtime (`motion`, `internal/rt`)

`rt.Surface` is the L1 compositor sitting between L2 `ui.Root` and L0 `gpu.Renderer`. It owns six tightly integrated subsystems:

### 4.1 `ChannelBank`: Zero-L2-Rebuild Motion, Hover Leasing and FLIP

`ChannelBank` stores active channels in a flat slice of **100% Go-pointer-free `channelSlot` structs**, eliminating GC scan overhead even with hundreds of animated channels:

- **Channel kinds:** Springs (`motion.SpringState`), cubic-bezier / custom-curve transitions (`motion.TransitionState`), looping/ambient tweens (`motion.TweenState`), momentum/rubber-band scroll channels (`motion.ScrollState`), and reactive expression channels (`ChanExpr` topological DAG: `Lerp`, `Clamp`, `Smoothstep`, `Add`, `Mul`, `Remap`).
- **In-place scene patching:** Every `StepFrame(dt, now)`, `ChannelBank.StepAll` advances only `activeList` channels, evaluates topological expressions, updates hierarchical `TransformNode` matrices, and writes mutated colors (backgrounds, foregrounds, borders), shader uniform slots (`ShaderOpts.UniformChannels`), transforms, and clips directly into `GPUScene` CPU pools while recording exact damage bounds in `DirtyGrid`. L2 Go code never runs during an animation unless a leaf scope explicitly opts in with `Channel.Observe(c)`.
- **Transient Interactive Leasing (`channel_interactive.go`):** `.Interactive(ui.Interactive{Hover, Press, Focus, Spring, Source})` registers declarative Hover, Press, and FocusVisible specs (supporting `Bg`, `Fg`, `Border`, `Opacity`, `Scale`, and `TranslateX`/`TranslateY`) in `SceneMeta.ChannelBinds` with **zero idle channels allocated**. Only when a node is hovered, pressed, or keyboard-focused does `ChannelBank` lease lightweight transient springs; once inactive and settled back to `0`, the leases are reclaimed automatically.
- **Implicit L1 Property and FLIP Animation (`channel_anim.go`):** `.Animate(ui.Anim{Spring, Transition, Props})` snapshots each animated node's committed properties selected by `Props` (defaulting to `ui.AnimVisual`: `Bg`, `Fg`, `Border`, `Opacity`, `Radius`, `Translate`, `Scale`, `Rotate`; include `ui.AnimPos`/`ui.AnimSize` for 2D FLIP) across `CommitScene` boundaries. When any selected property or layout rect changes (for example, reordering a `ui.For` list or toggling a theme/selection state), `ChannelBank` leases zero-pointer GPU springs or transitions in L1 (interpolating colors in Oklab and composing transforms with `.Bind()`)—preserving velocity on mid-flight retargeting and releasing the lease on settle with zero idle channel cost.

### 4.2 `HitIndex` and `Router`

`hit.Index` maintains a flat sorted slice of `hitRegionCore` entries partitioned into per-transform spatial grids (`xfGrids`). `hit.Router` resolves pointer hit-testing (respecting rounded-rect clip chains, 2D/3D inverse homographies, `HitSlop`, `ZOrder`, `PassThrough`, and `Opaque`), manages pointer capture, updates hover chains directly on `ChannelBank`, and routes scroll-wheel deltas straight into L1 scroll channels (`canScrollChannel` + `ApplyWheelEvent`) without waking L2.

### 4.3 `DirtyGrid`, `Pacer` and `Residency`

- **`DirtyGrid` (`dirty.go`):** Maintains a 4-frame history ring (`dirtyRingLen = 4`), storing up to 4 disjoint 1px-inflated damage rectangles per frame (`maxDirtyRects = 4`, merging rectangles within `16` DIPs or by minimal union-area growth). Given a swapchain's `BufferAge`, `Resolve(bufferAge)` unions damage across the exact frames missed by that backbuffer. If damaged area reaches **55%** of the viewport, it promotes cleanly to a full-frame redraw.
- **`pacing.Pacer`:** Coordinates frame urgency (`FramePaced` vs. discrete wakeups) against the display's `RefreshPeriod` and active scroll gestures, while `ReadyForPacedFrame()` lets GPU backends pace against drawable availability (`gpu.FrameWaiter`).
- **`pacing.Residency`:** Automatically steps down GPU memory footprint when a window goes idle:
  1. `ResidencyActive` — full swapchain and warm scratch.
  2. `ResidencyTier1A` (~2–3 s visible idle) — drops transient blur/staging scratch while retaining warm glyph/image atlases.
  3. `ResidencyTier1B` (~15–30 s deep idle / unfocused) — marks cold GPU resources volatile and releases spare backbuffers.
  4. `ResidencyHidden` — stops display-link ticks and makes GPU resources purgeable.
  5. `ResidencyLowMemory` — immediate aggressive trim on OS memory warnings.

## 5. L0: Retained `GPUScene`, RDG Compiler and GPU Backends

### 5.1 Single-Authority `GPUScene` Pools and Epoch Uploads

`scene.GPUScene` is a flat, pointer-free collection of GPU-ready pools (`Items`, `Bounds`, `Transforms`, `Clips`, `Params`, `Glyphs`, `Spans`, `LayerOps`).

- **Single-authority contract:** CPU pools are the single source of truth. L1 writes channel/hover/FLIP mutations directly into `Items[slot]` and `Bounds[slot]`. L0 never dispatches a GPU scatter compute pass or barrier; it uploads only the changed slot ranges directly into each in-flight GPU ring buffer.
- **Tracked `PoolEpoch` dirty ranges:** `Transforms`, `Clips`, and `Params` track per-epoch dirty ranges (`DirtyTransformRanges`, `DirtyClipRanges`, `DirtyParamRanges`). Each in-flight GPU slot remembers its last observed `PoolEpoch` and uploads only the union of missed ranges, falling back to a full pool upload only on reallocation or buffer resize.

### 5.2 Render Dependency Graph Compiler (`RDGCompiler`)

Every frame, `gpu.RDGCompiler.Compile` lowers `GPUScene` into a zero-allocation `RDGPlan` tailored to `gpu.Caps`:

```lineform
@title "RDGCompiler Lowering Paths"

row gap=2.4 align=center {
  scene: store "GPUScene" sub="pointer-free pools" fill=solid detail="Single-authority CPU pools uploaded by PoolEpoch dirty ranges"
  caps: diamond "gpu.Caps" sub="lower by arch" detail="Selects TBDR Memoryless or IMR L2 Scratch per GPU capabilities"
  col gap=1.6 align=stretch {
    tbdr: box "TBDR Memoryless" sub="Tile SRAM · depth ≤ 4" accent detail="Apple Silicon & TBDR Vulkan: zero offscreen DRAM traffic"
    imr: box "IMR L2 Scratch" sub="2 MiB atlas · hoist" fill=hatch detail="D3D12 & desktop Vulkan: shelf-packed 2048² L2 scratch + pre-pass hoist"
  }
  blur: chip "ROI Blur" sub="compute pass" detail="Pixel-snapped CopyROI compute blur (zero subpixel shimmer)"
  main: box "RDGPlan" sub="zero steady allocs" accent detail="Linear pass plan executed into backend command buffers"
}

scene::e -> caps::w style=signal
caps::n -> tbdr::w "TBDR / UMA" style=signal accent
caps::s -> imr::w "Desktop IMR"
tbdr::e -> blur::w style=signal accent
imr::e -> blur::w
blur::e -> main::w style=signal

@step "TBDR Memoryless (Apple Silicon)" focus=[scene, caps, tbdr, blur, main] caption="On UMA/TBDR GPUs, isolated layers up to depth 4 stay in on-chip Tile SRAM with zero DRAM Store/Load."
@step "IMR L2 Scratch (D3D12 / Vulkan)" focus=[scene, caps, imr, blur, main] caption="On desktop IMRs, scratch passes coalesce and hoist ahead of MainRender inside a 2 MiB L2 atlas."
```

- **TBDR Memoryless path (`RDGLowerTBDRMemoryless`):** On Apple Silicon (Metal UMA) and TBDR Vulkan GPUs supporting lazily allocated attachments + dynamic rendering local read, up to `4` nested opacity/blend layers stay entirely inside on-chip Tile-SRAM with zero offscreen texture allocations or DRAM store/load round-trips. No-op opacity-`1.0` `LayerOpPush` wrappers (with no blend/filter/clip needing an offscreen target) are elided by `RDGCompiler` so settled `Presence`/`Interactive`/`Animate` nodes keep partial-damage rendering active.
- **IMR L2 Scratch path (`RDGLowerIMRL2Scratch`):** On discrete desktop GPUs (Direct3D 12 and IMR Vulkan), top-level layer groups are shelf-packed into a 2048×2048 scratch atlas capped at `2 MiB` (`DefaultIMRScratchBudgetBytes`) so working sets stay resident in GPU L2 cache. Nested offscreen layers automatically isolate into scissored per-group render targets to prevent scratch read/write hazards. Finally, `coalesceScratchPasses` batches non-overlapping offscreen renders together and `hoistScratchPrePasses` moves independent scratch pre-renders ahead of the main framebuffer pass so the main render target never flushes mid-frame.
- **Compute ROI Blur (`RDGPassComputeROIBlur`):** Backdrop blur and layer blur effects snap their Region of Interest (`CopyROI`) outward onto exact physical pixel centers (`clampAndPixels`) so offscreen results composite 1:1 with zero subpixel shimmer when animations settle.

### 5.3 Adaptive CPU vs. GPU Culling and Partial Dirty Rects

- **Adaptive culling (`SelectSceneCullMode`):**
  - On **TBDR** GPUs (`DefaultTBDRThresholds`), scenes with ≤ `1000` visible items (partial or full frame) cull on the CPU via zero-alloc `CPUDrawListBuilder`, avoiding GPU compute dispatch overhead.
  - On **IMR** GPUs (`DefaultIMRThresholds`), partial frames stay on CPU culling up to `5000` visible items (`1000` full-frame).
  - Above those thresholds—or during active pan gestures with ≥ `256` items (`PanGPUMinItems`)—RDG prepends `RDGPassGPUCull`, letting GPU compute shaders cull items into indirect draw buffers.
- **Partial dirty rect resolution (`ResolveActiveDirtyRects`):** Expands `DirtyGrid` rects against any intersecting `LayerOp` bounds (including `BlurRadius * 3` blur halos), quantizes to physical pixels, iteratively merges overlapping rects so scissored passes never double-blend translucent pixels, and falls back to full-frame rendering once merged area reaches `55%` of the framebuffer.

### 5.4 Rendering Backends and Pure-Go AOT Shaders

| Backend | Platform | Shader Format | Key Hardware Features |
| :--- | :--- | :--- | :--- |
| **Metal (`internal/gpu/metal`)** | macOS (`darwin`) | MSL 3.0 / precompiled `.metallib` | TBDR memoryless tile layers, framebuffer fetch, UMA zero-copy upload, residency sets, IOSurface zero-copy external textures |
| **Direct3D 12 (`internal/gpu/d3d12`)** | Windows (`windows`) | HLSL SM 5.1 / DXBC | DirectComposition swapchain, IMR L2 scratch hoisting, async device prewarming, DXGI shared textures |
| **Vulkan 1.3 (`internal/gpu/vulkan`)** | Linux (`linux`), macOS (`darwin` fallback) | SPIR-V 1.6 | Dynamic rendering, synchronization2, timeline semaphores, Wayland (`wlx` / `xdg-shell`, requires `WAYLAND_DISPLAY`) and Metal fallback WSI, DMA-BUF external textures, optional TBDR local read |
| **Software (`internal/gpu/software`)** | All OSes | Pure Go CPU rasterizer | Deterministic pixel oracle for [`ui/uitest`](./guides/tooling-and-testing/testing-with-uitest.md), `go tool etch ctl screenshot`, headless CI, and automatic GPU fallback |

Custom application shaders are authored once in standard W3C WGSL ([`*.etch.wgsl`](./guides/graphics-and-shaders/shaders-wgsl-aot.md)) and compiled ahead of time by [`go tool etch shaders`](./reference/cli.md) via pure-Go `gogpu/naga` into OS-build-tagged `shaders_<os>_gen.go` files exposing opaque `gpu.ShaderAsset` values and typed `Params` structs.

## 6. L3 Kit, `sys`/`native`, and Zero-CGO (`c0`) Platform Bindings

- **L3 Headless Kit (`kit/*`):** Seven focused packages (`control`, `edit`, `collection`, `nav`, `overlay`, `pane`, `focus`) implement complex interaction state machines—ARIA roles/states/actions, roving tabindex, keyboard navigation, IME composition, virtualized lists/tables/trees, anchored popovers/menus, and split/scroll panes—while leaving 100% of visual styling to the caller.
- **Cross-Platform System Services (`sys/*` and `i18n`):** Native OS menus ([`sys/menu`](./guides/platform-and-system/menus-dialogs-and-clipboard.md)), file/message dialogs (`sys/dialog`), clipboard and drag transfer (`sys/clipboard`, `sys/transfer`), input vocabulary ([`sys/input`](./guides/platform-and-system/native-platform.md)), locale and compiled catalogs ([`sys/locale`](./guides/platform-and-system/i18n-and-localization.md), `i18n`), system themes (`sys/theme`), standard directories (`sys/paths`), spellchecking (`sys/spelling`), and desktop shell integration ([`sys/shell`](./guides/platform-and-system/shell-and-desktop.md): tray icons, notifications, power/network state, global hotkeys, single-instance lock, keychain secrets, deep links).
- **OS Escape Hatches (`native/{macos,windows,linux}`):** Typed, build-tagged APIs for platform-exclusive features (such as macOS Dock/AppKit materials, Windows Mica/Acrylic and taskbar thumb bars, or Linux portal hooks) without breaking cross-platform code organization.
- **Zero-CGO Substrate (`c0`, `purego`, `wlx`):**
  - **Threading model:** `etch.init()` pins the main goroutine to the process's OS main thread (`runtime.LockOSThread()`), satisfying AppKit, Win32, and Wayland thread affinity. All public `etch` and `sys/*` APIs are safe to call from any goroutine and automatically forward work to the main loop (`OnMain` / `PostMain`).
  - **Zero-CGO FFI:** Instead of CGO, Etch uses `c0`-generated Go/assembly ABI thunks (`c0_gen_*.go`, `c0_gen_*.s`) and `purego` for macOS AppKit/Metal/CoreFoundation, Windows Win32/COM/D3D12/DirectComposition/UIA, and Vulkan loader entry points, plus `ekesti/wlx` and `godbus/dbus` for pure-Go Linux Wayland + XDG Desktop Portal communication.
