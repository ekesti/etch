+++
title = "Architecture"
nav_title = "Architecture"
description = "Deep architectural reference for Etch: strictly layered import DAG, input and VSync lifecycle, L2 SoA retained arena and scopes, L1 ChannelBank compositor, L0 GPUScene and RDGCompiler, and zero-CGO platform bindings."
+++

# Architecture

Etch is a vertically integrated, pure-Go desktop UI and GPU runtime :badge[CGO_ENABLED=0]{variant="accent"}. Four strictly layered tiers — :badge[L3]{variant="accent"} → :badge[L2]{variant="info"} → :badge[L1]{variant="tip"} → :badge[L0]{variant="important"} — sit over a zero-CGO platform substrate (`internal/os/*`, `c0`, `purego`, `wlx`), designed for both human engineers and coding agents to reason about ownership, lifetimes, and performance without guesswork.

::callout{type="important" title="The Guiding Runtime Invariant"}
Steady-state scrolling, hovering, springing, FLIP transitions, and partial repaints run at display refresh rate with **zero Go UI rebuilds**, **zero per-frame heap allocations**, and **zero GC pointer-scan pressure**.
::

## 1. Semantic Tier Stack and Enforced Import DAG

Every `go test` executes `TestSemanticTierImportDAG` and `TestNoExportedInternalTypeLeaks` ([`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go)). Imports flow strictly downward, internal types can never leak into public signatures, and higher tiers never smuggle dependencies into lower ones.

Two architectural boundaries are especially important for agents and package authors:

- **Root `etch` sits above L1, not at the bottom.** Root `ekesti.dev/etch` imports `internal/rt` (L1), `internal/os/{bootstrap,content,driver,host}`, `internal/devhost/{client,devparam}`, `gfx/*`, and `sys/*`. Only a fixed whitelist (`ui`, `sys/{dialog,menu,shell}`, `native/{macos,windows}`, `internal/devhost/*`, and `examples/*`) may import root `etch`.
- **`kit/*` is strictly public-only and cannot import root `etch`.** L3 widgets import only `ui`, `motion`, `gfx/*`, `sys/*`, `i18n`, and sibling `kit/*` packages — never `internal/*`, never `ui/uitest`, and never root `etch`. Likewise, layout lives directly inside `ui/layout*.go` (there is no `internal/layout/*` package).

```lineform
@title "Enforced Semantic Tier Import DAG (imports_test.go)"

row gap=1.8 align=center {
  app: box "Application" sub="Composes any\npublic package" fill=solid detail="App code may import etch, ui, kit/*, motion, gfx/*, sys/*, i18n, and native/*"
  tiers: group "Semantic Tiers (Imports Point Down)" padding=0.8 {
    col gap=1.0 align=stretch {
      row gap=1.6 align=stretch {
        l3: box "L3 · kit/*" sub="Public only · no etch" color=accent fill=dots detail="7 headless packages; forbids internal/*, ui/uitest, and root etch"
        svc: box "Host-Bound Services" sub="sys/{dialog,menu,shell} · native/{macos,windows}" detail="Allowed root etch importers; native/linux omits etch"
      }
      row gap=1.6 align=stretch {
        l2: box "L2 · ui · ui/uitest" sub="Arena, scopes, ui/layout*.go" color=blue fill=grid detail="ui imports etch + whitelisted internal/*; uitest forbids etch, kit/*, native/*"
        host: box "Root · etch" sub="App, Window, Flyout" color=cyan detail="Sits above L1: imports internal/rt, internal/os/*, gfx/*, sys/*"
      }
      row gap=1.6 align=stretch {
        syslow: box "sys/* · i18n" sub="input, theme, locale..." detail="Cross-platform services below ui; sys/transfer is a 0-import leaf"
        l1: box "L1 · motion · internal/rt" sub="ChannelBank, HitIndex, DirtyGrid" accent detail="motion imports only gfx/geom & sys/input; internal/rt imports L0 & internal/os/{driver,host,input}"
      }
      row gap=1.6 align=stretch {
        os: box "OS Substrate · c0" sub="internal/os/* · purego · wlx" fill=solid detail="Zero-CGO ABI thunks, AppKit/Win32/Wayland drivers"
        l0: box "L0 · gfx/* · internal/gpu/*" sub="GPUScene, RDGCompiler, Backends" color=magenta fill=hatch detail="Metal, D3D12, Vulkan 1.3, Software; gfx/geom is a 0-import leaf"
      }
    }
  }
}

app#e -> tiers.l3#w style=signal accent
app#e -> tiers.l2#w
tiers.l3#s -> tiers.l2#n "public only" style=signal accent
tiers.svc#s -> tiers.host#n "etch hooks"
tiers.l2#e -> tiers.host#w "window/flyout"
tiers.l2#s -> tiers.syslow#n
tiers.host#s -> tiers.l1#n style=signal
tiers.l2#s -> tiers.l1#n "SyncL2" style=dashed
tiers.syslow#s -> tiers.os#n "OS hooks"
tiers.l1#s -> tiers.l0#n style=signal accent
tiers.l0#w -> tiers.os#e "os/driver"
```

See the [Package Map](/reference/packages) for the complete 34-package table and exact import rules.

## 2. End-to-End Input and VSync Frame Lifecycle

Every OS input event and VSync tick enters through `ui.Root` hooks attached to `rt.Surface` (`surf.SetContentHooks`), running only the exact stages required by the change:

1. **Input fast-path vs. escalation (`ui/view.go`, `internal/rt/surface.go`):** `ui.Root.dispatchEvent` forwards `SurfaceEvent` into `rt.Surface.HandleEvent(ev, now)` (L1 `hit.Router`). Pure-L1 hover, press, cursor changes, and wheel/momentum scrolling resolve entirely in L1 with zero L2 wakeups. Only clicks, key events, focus moves, outside-modal dismissals, drag starts, or explicit `NeedsL2` results invoke L2 (`onSurfaceEvent`).
2. **Pacing gate and clock:** On VSync (`SurfaceFrame`), `ReadyForPacedFrame()` polls `internal/gfx/gpu.FrameWaiter` and returns `OutcomeDeferred` if no swapchain drawable is ready. Step delta `dt` uses `RefreshPeriod` (or `clamp(now - prev, 1ms, 33ms)` while motion is active).
3. **L2 step and conditional rebuild (`ui.Root.stepFrame`):** Advances `WakeAfter` timers, promotes VSync scopes (`Channel.Observe`, `RequestFrame`), notifies viewport/scale subscribers, and drains `Root.Post` callbacks. If any scope or layout flag is dirty, L2 runs `rebuildFrame()` → `buildDirty()` → `layoutPass()` (up to 3 `OnLayout` passes before `layout_cycle`) → `emitSnapshot()` (retained segments) → `surf.CommitScene`. Clean frames skip L2 completely.
4. **L1 compositor step (`rt.Surface.StepFrame`):** Advances `ChannelBank.StepAllWithClock`, opens a tracked pool epoch (`BeginPoolEpoch(DirtyTrackAll)`), patches `GPUScene` CPU pools in place (`applyMetaToScene`) while marking exact damage in `DirtyGrid`, flushes local damage, and runs `RefreshHover` (re-testing a stationary pointer whenever commits or transforms moved, and immediately re-stepping interactive leases within the same frame).
5. **IdleSkip vs. L0 render:** If nothing was damaged or mutated, L1 returns **`IdleSkip`** (zero GPU work, arms a sparse wake timer for `NextWake` / ambient channels, and evaluates `Residency`). Otherwise, L1 resolves damage via `DirtyGrid.Resolve(BufferAge)`, selects CPU vs. GPU culling (`SelectSceneCullMode`), compiles the `RDGPlan`, renders and presents (auto-falling back to Software on first-frame GPU errors, and retrying once then falling back to Software on `ErrDeviceLost`), and commits the damage ring (`DirtyGrid.Commit()`).
6. **Post-frame sync:** Flushes `ViewportNeed` ranges for virtualized `For`/`ForN`, syncs native compositor/overlay layers, runs throttled (`100ms`) accessibility updates during motion, dispatches `OnSettle` / `Presence` unmount events, updates residency, and finishes L2 post-step hooks (`syncAnchoredPortals`, `refreshLayoutHover`, `notifyScrollOffsets`, `syncTextInput`).

```lineform
@title "End-to-End Input and VSync Frame Lifecycle"

sequence gap=1.3 {
  os: box "OS / VSync"
  l1: box "L1 rt.Surface" accent
  l2: box "L2 ui.Root"
  l0: box "L0 RDG + GPU"

  os -> l1 "SurfaceEvent"
  alt "L1-only" {
    l1 -> l1 "Router + Bank" accent
  } else "NeedsL2" {
    l1 -> l2 "onSurfaceEvent"
    l2 -> l2 "mark dirty scopes"
  }
  os -> l1 "VSync · Pacer"
  l1 -> l2 "stepFrame"
  opt "Dirty L2" {
    l2 -> l2 "build · layout · emit"
    l2 -> l1 "CommitScene"
  }
  l1 -> l1 "StepFrame + Hover" accent
  alt "Idle" {
    l1 --> os "IdleSkip + NextWake"
  } else "Damaged" {
    l1 -> l0 "DirtyGrid + Cull"
    l0 -> l0 "RDG + Render"
    l0 --> os "Present"
  }
  l1 -> l2 "Post-frame + a11y"
}
```

## 3. L2: Retained Arena UI

L2 (`ekesti.dev/etch/ui`, :badge[UI thread only]{variant="warning"} for build passes, :badge[Goroutine-safe]{variant="tip"} for `State`, `Ref`, `ScrollState`, `Root.Post`) reconciles declarative Go builder calls into a persistent Structure-of-Arrays (SoA) arena. Instead of allocating widget trees or virtual-DOM diff nodes every frame, builders write directly into preallocated slabs and attach fine-grained reactive boundaries.

### Value Nodes and Fine-Grained Scopes

- **Transient scratch vs. retained ownership:** `*ui.Ctx` and `ui.Node` exist strictly for the active build pass — never store either across builds. Persistent widget state lives in retained `scopeSlot` records via `ui.Use[T](c, init...) *T`, which allocates one struct on mount and runs `Dispose()` / `Close() error` in LIFO order on unmount. Zero-value controllers (`ui.State[T]`, `ui.Ref`, `ui.ScrollState`) embed directly inside plain Go structs.
- **Fine-grained dirty propagation:** `State[T].Get(c)` records the active `scopeID`. Calling `State.Set`, `Update`, or `Touch` from any goroutine enqueues only subscribed `scopeID`s into `asyncDirtyScopes` → `dirtyScopes`.
- **Zero-closure `ui.Memo[P comparable]`:** `ui.Memo(c, props, fn)` skips rebuilding its subtree in O(1) whenever `props == prevProps` and inner reactive reads (`State`, `EnvKey`, `Env`, per-node `Ref` focus) are clean. Passing a package-level named function incurs zero heap closure allocations.
- **Keyed and auto-virtualized `ui.For` / `ui.ForN`:** Each item receives a keyed retained `Scope` so reorders, insertions, and filters preserve unchanged items (comparable item types auto-diff `item != prevItem`). Inside scrollable `Col` or `Row` containers, both `For` and `ForN` share a Fenwick/uniform prefix tree (`forList`) to resolve visible windows in O(log N) time and defer offscreen realization.
- **Quiet pointer focus (`4db69827`) and adaptive glyph scaling (`84bbdf01`):** Pointer clicks and hover-switches move focus quietly (`FocusVisible == false`; imperative calls use `FocusOpts{Quiet: true}`), whereas keyboard Tab/Arrow navigation and accessibility `AccessPress` set `FocusVisible == true`. During rendering, text at bounded axis-aligned scales `0 <= scale <= 1.5x` (`dynamicScaleVectorThreshold = 1.5`) stays on crisp native OS font-smoothed bitmaps (`KindGlyphRun`), switching to Slug vector curves (`KindCurve`) only for rotation, negative scale, unbounded scale expressions, or magnification `> 1.5x`.

```lineform
@title "Build-Pass Scratch vs. Retained Scope and Memo Ownership"

col gap=1.4 align=center {
  scratch: group "Build-Pass Scratch (Transient)" border=dashed dir=lr gap=1.6 padding=0.8 {
    ctx: box "*ui.Ctx" sub="Active build pass" color=yellow detail="Never capture *ui.Ctx beyond the synchronous build callback"
    handle: box "ui.Node (16 B)" sub="*Ctx + NodeID + gen" accent detail="Stack-allocated builder handle writing into Root SoA slabs"
  }
  row gap=1.6 align=center {
    state: store "ui.State[T]" sub="Set / Update / Touch\n(any goroutine)" color=cyan detail="Mutex-guarded reactive cell enqueueing subscribed scopeIDs"
    scope: box "Retained scopeSlot" sub="Use[T] · LIFO Dispose" color=blue detail="Survives across frames; owns hooks and unmount cleanup"
    memo: diamond "ui.Memo[P]\nprops == prev?" detail="O(1) skip when props match and inner reactive reads are clean"
  }
  row gap=2.0 align=center {
    rebuild: box "Dirty Scope Rebuild" sub="asyncDirty -> dirtyScopes" accent detail="Rebuilds only dirty scopes; keyed For/ForN preserve siblings"
    skip: chip "O(1) Subtree Skip" sub="0 allocs (named fn)" color=green detail="Zero heap closure retention when fn is a named function"
  }
}

scratch.ctx#e -> scratch.handle#w "creates"
scratch.handle#s -> scope#n "commits arena"
state#e -> scope#w "Get(c)" style=signal
scope#e -> memo#w "parent build"
state#s -> rebuild#n "enqueue dirty" style=dashed
memo#s -> rebuild#e "changed" style=signal accent
memo#e -> skip#n "clean" color=green
```

For full `Scope`, `Memo`, `For`/`ForN`, `State`, and `Use` APIs, see [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state) and the [Roots, Scopes, and State Guide](/guides/core/roots-scopes-and-state).

### Structure-of-Arrays Arena Memory Layout

`ui.Root` stores the live tree in flat, **256-slot paged parallel slabs** indexed directly by `NodeID`:

- **Stack handle vs. pointer-free data:** `ui.Node` is a 16-byte stack-allocated builder handle (`*Ctx` pointer + 32-bit `NodeID` + 32-bit `gen`). By contrast, all **5 core dense paged slabs** (`headers`, `styles`, `boxes`, `visuals`, `caches`) and value types — `ui.Size` (8 B), `ui.Channel` (12 B), `ui.Color` (20 B), and `ui.Material` (**268 B**, holding `Uniforms [3][4]float32` and `UniformChannels [3][4]Channel`) — are **100% Go-pointer-free**, incurring zero GC pointer-scan work.
- **2 pooled free-list tables:** `textPool` (`textNodeState`) and `interactPool` (`interactNodeState`) allocate slots only for nodes that shape text or handle pointer/keyboard input.
- **26 sparse feature maps (27 `SparseMask` bits):** `borders`, `shadows`, `brushes`, `transforms`, `colorBinds`, `hoverChannels`, `filters`, `grids`, `customs`, `draws`, `images`, `svgs`, `scrolls`, `stickies`, `accesses`, `accessProviders`, `testIDs`, `accessRels`, `portals`, `anchors`, `textInputs`, `dragSources`, `dropTargets`, `onLayouts`, `anims`, and `materials` (plus `zOrderParents` tracked by `sparseZOrderParent`). Unmount cleanup does **not** use a sparse `unmounts` map; disposers live on `scopeSlot.uses[].dispose`.
- **Root-wide reactive expression pools:** `ui.Mix` color expressions live in a root-wide deduplicated generational pool (`colorExprSlotBits = 20`, up to **1,048,575 slots** + 8-bit generation in `Color.meta[27:0]`, auto-swept when channels release). `Channel` expressions (`floatChanExprs`) grow dynamically indexed directly by `rt.ChannelID.Slot()`.

```lineform
@title "ui.Root Structure-of-Arrays Arena and 16-Byte Handle"

col gap=1.5 align=stretch {
  row gap=2.0 align=center {
    handle: packet "ui.Node (16 B · stack handle)" accent detail="Passed by value through builders; *Ctx is transient build-pass only" {
      "*Ctx": 64 color=cyan
      NodeID: 32 color=blue
      gen: 32 color=yellow
    }
    dense: cards "5 Dense Paged Slabs" sub="256/page · 0 Go ptrs\nheaders · styles · boxes · visuals · caches" fill=grid detail="Contiguous pointer-free SoA slabs indexed directly by NodeID"
  }
  row gap=1.8 align=stretch {
    col gap=1.3 align=stretch {
      pooled: record "2 Free-List Pools" detail="Allocated only for text or interactive nodes" {
        textPool: "textNodeState" badge="OPT"
        interactPool: "interactNodeState" badge="OPT"
      }
      expr: record "Root Expression Pools" detail="Deduplicated root-wide pools replacing per-scope limits" {
        colorExprs: "20-bit · 1,048,575" color=cyan
        floatChanExprs: "by ChannelID.Slot()" color=blue
      }
    }
    sparse: record "26 Sparse Maps (SparseMask)" fill=hatch detail="Paid for only on opt-in; no unmounts map (uses scopeSlot.uses[].dispose)" {
      "borders · shadows · brushes": "Visual"
      "transforms · anims · materials": "Motion"
      "colorBinds · hoverChannels": "Reactive"
      "scrolls · portals · textInputs": "Behavior"
      "accesses · drags · onLayouts": "Platform"
    }
  }
}

handle#e -> dense#w "NodeID index" style=signal
dense#s -> pooled#n "Text / InteractIdx"
dense#s -> sparse#n "SparseMask"
sparse#w -> expr#e "Mix / ChanExpr" style=dashed
```

### Layout Cache and Scope-Local Relayout

Layout lives directly in `ui/layout*.go` (`layout.go`, `layout_abs.go`, `layout_cache.go`, `layout_custom.go`, `layout_flex.go`, `layout_grid.go`, `layout_intrinsic.go`, `layout_overlay.go`, `layout_wrap.go`) and supports Flexbox (`Row`/`Col`), `Wrap`, CSS-style `Grid`, `ZStack`, absolute/inset overlays, viewport-clamped anchored portals, and `CustomLayout`.

On every dirty frame, `ui.Root.layoutAll()` minimizes tree work in four tiers:

1. **Scroll overscan check:** Each live scroll container checks `scrollOverscanDirty` (overscan window `max(extent*2, 1024)` DIPs; triggers relayout once scroll shifts past `25%` of overscan).
2. **Zero-work fast skip:** If viewport size, text scale, `nodeDirtyAnyLayout`, and `rebuiltScopes` are all clean, layout skips directly to portal/anchor/callback finalization.
3. **Scope-local relayout (`tryScopeLocalRelayout`):** When only inner scopes rebuilt (`!nonScopeLayoutDirty` and the root node itself is layout-clean), Etch sorts `rebuiltScopes` by tree depth and lays out each scope against its cached `arrAvailW`/`arrAvailH` in `measureCacheSlot`. If the resulting outer `(w, h)` matches `oldRect`, only that subtree updates `Abs`/`Visible` bounds and clears `nodeDirtySubtreeLayout` upward.
4. **Cached full-tree fallback and 3-pass `OnLayout` guard:** Any outer size change, resize, or text-scale change clears dirty caches and runs a full-tree walk — still hitting `measureCacheSlot` on clean sibling subtrees. Finally, `resolvePortalFloats` → `resolveAnchors` → `refreshOnLayoutNodes` execute; `layoutPass` caps cascading `OnLayout` relayouts at **3 passes per frame**, emitting a `layout_cycle` `DevWarning` if exceeded.

```lineform
@title "Layout Cache and Scope-Local Relayout (ui/layout_cache.go)"

grid cols=3 col_gap=1.6 row_gap=1.4 align=center {
  entry: box "ui.Root.layoutAll()" row=1 col=1 col_span=3 sub="Check scrollOverscanDirty (>25% shift)"
  clean: diamond "Viewport, TextScale,\nor Layout Dirty?" row=2 col=1 col_span=3
  fast: chip "Fast Skip" row=3 col=1 sub="0 measure/arrange" color=green
  local: diamond "Only Inner\nScopes Rebuilt?" row=3 col=2 col_span=2
  try: box "tryScopeLocalRelayout" row=4 col=2 sub="Depth-sorted\ncached arrAvailW/H" accent detail="Re-measures rebuilt scopes only; commits immediately if outer (w, h) matches oldRect"
  full: box "Full-Tree Walk" row=4 col=3 sub="Clear dirty\nhit measureCacheSlot" fill=grid detail="Clean sibling subtrees still hit cached measure/arrange slots"
  post: box "Post-Layout Finalization" row=5 col=1 col_span=3 sub="Portals -> Anchors -> OnLayout (<= 3 passes before layout_cycle)" color=yellow detail="More than 3 OnLayout relayout passes in one frame emits layout_cycle DevWarning"
}

entry#s -> clean#n style=signal
clean#w -> fast#n "clean" color=green
clean#e -> local#n "dirty" style=signal
local#w -> try#n "yes" style=signal accent
local#e -> full#n "no"
try#e -> full#w "size\nchanged" style=dashed
fast#s -> post#n:0.15 "finalize" style=dashed
try#s -> post#n:0.5 "same rect" color=green
full#s -> post#n:0.85
```

See [Layout Reference](/reference/core/layout) and the [Layout Guide](/guides/core/layout) for sizing modes, `BorderPosition`, and the `1e6` scrollport contract.

### Retained-Segment Emission

L2 emits into L1 `SceneStore` through a single direct-to-store segment model (`ui/emit_retained.go`). Every eligible boundary — clean scope leaves, pure text leaves, large `DocLayout` paragraph bands, and pure `Canvas`/`Draw` leaves — owns a persistent `rt.SegmentID` payload inside `SceneStore`.

On an incremental commit (`emitDirtyRetainedSeeds` or ordered walk), only dirty scopes and dirty leaves re-encode their segment slice via `rt.Encoder.CommitSegment`. Clean sibling segments stay verbatim in `SceneStore` and are spliced into the frame by order reference (`rt.OrderEntry{ID, BaseXF, BaseClip}`) without re-encoding primitives or re-shaping glyph runs. If an in-place seed update breaks leaf invariants (such as pushing a new transform/clip or triggering a glyph atlas repack), `emitSnapshot` automatically retries as an ordered root walk.

```lineform
@title "Unified Retained-Segment Emission (ui/emit_retained.go)"

row gap=1.5 align=center {
  tree: group "L2 Retained UI Tree" border=dashed padding=0.9 {
    col gap=2.2 align=stretch {
      cleanA: box "Clean Scope A" sub="segID #14 · valid" color=green
      leafC: box "Doc / Draw Leaf C" sub="segID #16 · valid" color=green
      dirtyB: box "Dirty Scope B" sub="segID #15 · rebuilt" accent
    }
  }
  col gap=2.6 align=stretch {
    reuse: chip "Reuse OrderEntry" sub="0 encode · 0 shape" color=green
    emit: box "CommitSegment (#15)" sub="Direct-to-store\nSyncL2" accent detail="Re-encodes only the dirty slice using real global transform/clip slots"
  }
  store: store "L1 SceneStore" sub="Order: [#14, #15', #16]\nBaseXF & BaseClip" fill=solid detail="Unchanged sibling payloads remain untouched in memory across frames"
}

[tree.cleanA#e, tree.leafC#e] -> reuse#w
tree.dirtyB#e -> emit#w style=signal accent
reuse#e -> store#w "order" color=green
emit#e -> store#w "slice" style=signal accent
```

## 4. L1: Motion and Compositor Runtime

`rt.Surface` (`internal/rt/surface.go`) is the L1 compositor bridging L2 `ui.Root` and L0 `internal/gfx/gpu.Renderer`. It coordinates nine internal subsystems: `ChannelBank`, `hit.Index`, `hit.Router`, `DirtyGrid`, `pacing.Pacer`, `pacing.Residency`, `SceneStore` (with `workScene`), `RDGCompiler` (with reusable `RDGPlan`), and `AccessSync`.

Once L2 commits structure and declarative bindings via `CommitScene`, `rt.Surface` runs 120 Hz+ animations, hover/press state transitions, momentum scrolling, FLIP retargeting, hit-testing, and partial damage entirely on its own — without invoking a single line of L2 Go builder code.

```lineform
@title "L1 rt.Surface Subsystems and Zero-L2-Rebuild Loop"

col gap=1.5 align=stretch {
  row gap=2.4 align=center {
    l2: box "L2 ui.Root" sub="CommitScene (dirty only)" color=blue
    os: box "OS Input and VSync" sub="Pointer, wheel, display tick"
  }
  surf: group "L1 rt.Surface (120 Hz Compositor · 9 Internal Subsystems)" accent padding=1.0 {
    grid cols=3 col_gap=1.4 row_gap=1.3 {
      store: store "SceneStore" row=1 col=1 sub="Segments + SceneMeta" detail="Committed structural snapshot and ChannelBinds"
      bank: box "ChannelBank" row=1 col=2 sub="Springs, FLIP, Leases" accent detail="Advances active channels and patches workScene in place"
      hit: box "HitIndex + Router" row=1 col=3 sub="Spatial grids, capture" detail="Resolves hover, press, cursor, and wheel scroll in L1"
      pace: box "Pacer + Residency" row=2 col=1 sub="IdleSkip · 5-tier step" detail="Paces drawables, arms sparse timers, trims idle GPU memory"
      dirty: box "DirtyGrid" row=2 col=2 sub="4-frame age ring" detail="Tracks up to 4 disjoint 1px-inflated rects per frame"
      rdg: box "RDGCompiler + Access" row=2 col=3 sub="RDGPlan · 100ms a11y" detail="Lowers workScene into RDGPlan and throttles a11y sync"
    }
  }
  l0: box "L0 GPUScene + internal/gfx/gpu.Renderer" sub="Metal · Direct3D 12 · Vulkan 1.3 · Software" color=magenta fill=hatch
}

l2#s -> surf.store#n "CommitScene"
os#s -> surf.hit#n "SurfaceEvent"
surf.store#e -> surf.bank#w "bindings"
surf.hit#w -> surf.bank#e "hover/scroll" style=signal accent
surf.bank#s -> surf.dirty#n "damage" style=signal
surf.store#s -> surf.pace#n "wake"
surf.hit#s -> surf.rdg#n "bounds" style=dashed
surf.pace#s -> l0#n "paced?"
surf.dirty#s -> l0#n "dirty rects" style=signal
surf.rdg#s -> l0#n "RDGPlan" style=signal accent
```

### 4.1 ChannelBank: Motion, Hover Leasing, and FLIP

`ChannelBank` (`internal/rt/channel.go`) stores active channels in a flat slice of **100% Go-pointer-free `channelSlot` structs**, keeping GC scan overhead at zero even with hundreds of concurrent animations. Because `motion.ScrollState` holds a `SnapPoints []float32` slice, scroll states live in a separate pooled `scrolls []motion.ScrollState` slice referenced by `scrollIdx int32`.

- **Channel kinds and `ChanExpr` DAG:** Springs (`motion.SpringState` RK4), cubic-bezier/step transitions (`motion.TransitionState`), looping/ambient tweens (`motion.TweenState`), momentum/rubber-band scrolls (`motion.ScrollState`), and topologically sorted `ChanExpr` expressions (`Lerp`, `Clamp`, `Smoothstep`, `Add`, `Mul`, `Remap`).
- **Sparse `NextWake()` scheduling:** Step-curve tweens (such as a `530ms` `CurveStep` text caret blink), low-cadence ambient tweens (`30 Hz`, `motion.AmbientFPS`), and delayed transitions expose `NextWake() (time.Duration, bool)`. Between discrete value changes, `rt.Surface` arms a single sparse timer and executes **zero frames per second** instead of spinning on VSync.
- **Transient interactive leasing (`channel_interactive.go`):** `.Interactive(ui.Interactive{Hover, Press, Focus, ...})` records declarative specs in `SceneMeta.ChannelBinds` with **zero idle channels allocated**. `ChannelBank` leases transient springs only while a node is hovered, pressed, or keyboard-focus-visible (`FocusVisible == true`), reclaiming them automatically on settle.
- **Implicit L1 property and FLIP animation (`channel_anim.go`):** `.Animate(ui.Anim{Spring, Transition, Props})` diffs `animPrev` against `animCurr` across `CommitScene` boundaries (defaulting to `AnimVisual`; opt into `AnimPos`/`AnimSize` for 2D FLIP). Mutated colors interpolate in Oklab and transforms compose cleanly with `.Bind()`, preserving velocity on mid-flight retargets and releasing leases when settled.
- **In-place scene patching:** Every `StepFrame(dt, now)`, `ChannelBank.StepAllWithClock` steps only `activeList`, evaluates topological `ChanExpr` nodes, updates hierarchical `TransformNode` matrices, and writes mutated colors, shader uniform slots (`ShaderOpts.UniformChannels`), transforms, and clips straight into `GPUScene` CPU pools while marking exact damage in `DirtyGrid`.

```lineform
@title "ChannelBank: Pointer-Free Slots, Leasing, FLIP, and Sparse Wake"

col gap=1.5 align=center {
  row gap=1.8 align=stretch {
    slots: record "Pointer-Free channelSlot[]" accent detail="Zero Go pointers in slots[]; ScrollState pooled separately via scrollIdx" {
      SpringState: "RK4 spring"
      TransitionState: "Bezier / delay"
      TweenState: "Step / ambient"
      scrollIdx: "-> scrolls[]"
    }
    leases: record "Zero-Idle Leases and DAG" fill=hatch detail="Allocated only while active; reclaimed automatically on settle" {
      Interactive: "Hover / Press / Focus"
      "Anim / FLIP": "animPrev vs animCurr"
      "ChanExpr DAG": "Topo Lerp / Clamp"
    }
  }
  row gap=2.0 align=center {
    step: box "StepAllWithClock" sub="activeList only · 0 GC scan" accent
    wake: chip "Sparse NextWake()" sub="e.g. 530ms caret blink" color=yellow detail="0 frames/sec between step ticks or delayed transitions"
  }
  row gap=2.0 align=center {
    patch: box "In-Place GPUScene Patch" sub="Items, Bounds, XF, Params" color=cyan
    dmg: box "DirtyGrid.MarkRect" sub="Exact mutated bounds" color=green
  }
}

slots#s -> step#n
leases#s -> step#n
step#e -> wake#w "next delta" style=dashed
step#s -> patch#n style=signal accent
step#s -> dmg#n "damage"
```

See [Motion Specs and Channels Reference](/reference/motion/specs-and-channels) and [Presence and FLIP Reference](/reference/motion/presence-and-flip) for full API details.

### 4.2 HitIndex and Router

`hit.Index` (`internal/rt/hit/`) maintains a flat sorted slice of `hitRegionCore` entries partitioned into per-transform spatial grids (`xfGrids`). `hit.Router` resolves pointer hit-testing across rounded-rect clip chains, 2D/3D inverse homographies, `HitSlop`, `ZOrder`, `PassThrough`, `Opaque`, and up to 8 active `ModalScope` layers (respecting `modalExempt` overlays).

On pointer and wheel events, `hit.Router` manages pointer capture (`pressed`/`captured`), drag-slop detection, hover chains (`maxHoverChain = 8`, directly driving `ChannelBank` interactive leases), and scroll target locking (`scrollCanConsume` + `ApplyWheelEvent` straight into L1 scroll channels). Only events requiring Go UI logic set `NeedsL2`.

```lineform
@title "HitIndex Spatial Query and Router L1 vs. L2 Split"

col gap=1.3 align=center {
  row gap=1.6 align=stretch {
    ev: box "Pointer or Wheel Event" sub="Window DIP\ncoordinates"
    idx: box "hit.Index (xfGrids)" sub="Inverse 2D/3D XF\nclips · ZOrder" fill=grid detail="Per-transform spatial grids respecting HitSlop, PassThrough, and Opaque"
    rtr: box "hit.Router" sub="Capture · Hover[8]\nModal[8] · Scroll lock" accent
  }
  dec: diamond "Resolved\nEntirely in L1?"
  row gap=2.2 align=stretch {
    l1path: box "L1 Fast Path (0 L2 Wakeups)" sub="Interactive leases · cursor · ApplyWheelEvent" color=green
    l2path: box "Escalate NeedsL2 -> ui.Root" sub="Clicks, keys, focus, modal dismiss, drag" color=blue
  }
}

ev#e -> idx#w style=signal
idx#e -> rtr#w style=signal
rtr#s -> dec#n style=signal
dec#w -> l1path#n "yes" style=signal color=green
dec#e -> l2path#n "no" style=dashed color=blue
```

### 4.3 DirtyGrid, Pacer, and Residency

Three lightweight state machines keep frame bandwidth and idle memory footprint minimal:

- **`DirtyGrid` (`internal/rt/dirty.go`):** Maintains a 4-frame history ring (`dirtyRingLen = 4`), storing up to 4 disjoint 1px-inflated damage rectangles per frame (`maxDirtyRects = 4`, merging rectangles within `16` DIPs or by minimal union-area growth). Given a swapchain's `BufferAge`, `Resolve(bufferAge)` unions exact frames missed by that backbuffer. If damaged area reaches **55%** of the viewport, it promotes cleanly to a full-frame redraw.
- **`pacing.Pacer` (`internal/rt/pacing/`):** Coordinates `FramePaced` vs. discrete wakeups against `RefreshPeriod`, checks `ReadyForPacedFrame()` against `internal/gfx/gpu.FrameWaiter`, and drives `IdleSkip` when a frame has no pending damage or active motion.
- **`pacing.Residency` (`internal/rt/pacing/residency.go`):** A pure monotonic state machine with **zero background goroutines** (`Surface` arms a single one-shot timer only while `nextCheck > 0`, yielding 0 wakeups/sec once settled). It steps GPU memory down across five tiers:
  1. `ResidencyActive` — full swapchain and warm scratch.
  2. `ResidencyTier1A` — **`2.5 s`** focused visible idle (**`1.25 s`** unfocused) → drops transient blur/staging scratch while keeping warm glyph and image atlases.
  3. `ResidencyTier1B` — **`20 s`** deep visible idle → marks cold GPU resources volatile and releases spare backbuffers.
  4. `ResidencyHidden` — **`500 ms`** grace after hidden or occluded → stops display-link ticks and makes GPU resources purgeable.
  5. `ResidencyLowMemory` — immediate aggressive trim on OS memory pressure until cleared.

```lineform
@title "DirtyGrid Damage Ring, Pacer, and 5-Tier Residency Step-Down"

row gap=1.4 align=stretch {
  dg: group "DirtyGrid (4-Frame Ring) & Pacer" padding=0.7 {
    col gap=0.9 align=center {
      ring: store "DirtyGrid" sub="4-frame age ring\n<=4 rects · 16 DIP" fill=solid
      res: diamond "Resolve(Age)\nArea >= 55%?"
      row gap=0.9 align=stretch {
        part: chip "Scissored" sub="< 55% area" color=green
        full: chip "Full-Frame" sub=">= 55% area" color=yellow
      }
      pacer: box "pacing.Pacer" sub="FrameWaiter · IdleSkip" accent
    }
  }
  rs: group "pacing.Residency (0 Goroutines · 1 Timer)" padding=0.7 {
    grid cols=2 col_gap=1.2 row_gap=1.2 align=stretch {
      r0: box "Active" row=1 col=1 sub="Full swapchain" accent
      r1a: box "Tier1A" row=1 col=2 sub="2.5s (1.25s unfocus)" color=cyan
      rlow: box "LowMemory" row=2 col=1 row_span=2 sub="Immediate OS\npressure trim" color=red detail="Immediate aggressive trim on OS memory pressure until cleared"
      r1b: box "Tier1B" row=2 col=2 sub="20s · drop spares" color=blue
      rhid: box "Hidden" row=3 col=2 sub="500ms · purgeable" color=yellow
    }
  }
}

dg.ring#s -> dg.res#n style=signal
dg.res#w -> dg.part#n color=green
dg.res#e -> dg.full#n color=yellow
[dg.part#s, dg.full#s] -> dg.pacer#n
dg.pacer#e -> rs.r0#w "idle" style=dashed
rs.r0#e -> rs.r1a#w
rs.r1a#s -> rs.r1b#n
rs.r1b#s -> rs.rhid#n
rs.r0#s -> rs.rlow#n "OS warn" style=dashed color=red
rs.rhid#w -> rs.rlow#e style=dashed color=red
```

## 5. L0: Retained GPUScene, RDGCompiler, and GPU Backends

L0 separates low-level scene encoding (`internal/gfx/scene`), render-graph compilation (`internal/gfx/gpu`), and hardware execution (`internal/gpu/{metal,d3d12,vulkan,software}`).

::callout{type="note" title="Public gfx/gpu vs. Internal internal/gfx/gpu"}
Public `ekesti.dev/etch/gfx/gpu` exports application-facing handles and descriptors (`ShaderAsset`, `MaterialDesc`, `ExternalTextureDesc`, `TextureFormat`, `BackendKind`). Internal runtime types (`Caps`, `RDGCompiler`, `RDGPlan`, `Renderer`, `FrameWaiter`, `FrameStats`) live in `internal/gfx/gpu` and cannot be imported by applications.
::

### 5.1 Single-Authority GPUScene Pools and PoolEpoch Uploads

`scene.GPUScene` (`internal/gfx/scene/gpuscene.go`) is a flat, pointer-free collection of GPU-ready pools: `Items`, `Bounds`, `Transforms`, `Clips`, `Params`, `Glyphs`, `GlyphMetrics`, Slug vector curve pools (`CurveShapes`, `CurveBands`, `CurveIndices`, `CurveSegs`), `Brushes`, `GradStops`, `CustomBindings`, `Spans`, and `LayerOps`.

- **Single-authority contract:** CPU pools are the single source of truth. L1 writes channel, hover, and FLIP mutations directly into `Items[slot]` and `Bounds[slot]`. L0 never re-applies `Patches` to CPU buffers, never uploads a patch array, and never dispatches a GPU scatter compute pass or barrier; it copies only the mutated slots into each in-flight GPU ring buffer that has not yet seen them.
- **Tracked `PoolEpoch` dirty ranges:** At the start of each frame publish, L1 calls `BeginPoolEpoch(DirtyTrackAll)`, advancing monotonic `PoolEpoch` and recording coalesced spans in `DirtyTransformRanges`, `DirtyClipRanges`, and `DirtyParamRanges` (`DirtyItemRanges` and `DirtyGlyphRanges` track `StoreVersion` structural commits). Each in-flight GPU ring slot tracks its last observed `PoolEpoch` and uploads only the union of missed ranges, falling back to a full upload only on buffer resize, `FullPoolDirty`, an untracked bit, or an epoch history gap.

```lineform
@title "Single-Authority GPUScene Pools and PoolEpoch Incremental Uploads"

col gap=1.5 align=stretch {
  row gap=2.2 align=center {
    l1: box "L1 ChannelBank" sub="Writes final values in place" accent
    epoch: box "BeginPoolEpoch" sub="DirtyTrackAll · PoolEpoch++" color=cyan
  }
  pools: group "CPU Single-Authority GPUScene Pools (Pointer-Free)" fill=grid dir=lr gap=1.8 padding=0.9 {
    items: record "StoreVersion + Patches" {
      "Items / Bounds": "In-place L1 slots"
      "Glyphs / Curves": "Atlas + Slug vectors"
    }
    tracked: record "PoolEpoch-Tracked Spans" {
      Transforms: "DirtyTransformRanges"
      Clips: "DirtyClipRanges"
      Params: "DirtyParamRanges"
    }
  }
  row gap=2.2 align=center {
    ring: store "GPU In-Flight Slot N" sub="Remembers lastSeenEpoch" fill=solid
    up: box "Upload Union of Missed Spans" sub="0 scatter shader · 0 barrier" color=green detail="Full pool upload only on resize, FullPoolDirty, or epoch history gap"
  }
}

l1#s -> pools.items#n "Items[slot]" style=signal accent
epoch#s -> pools.tracked#n "Dirty*Ranges" style=signal
pools.items#s -> ring#n "patched slots"
pools.tracked#s -> up#n "missed epochs" style=signal
ring#e -> up#w "epoch delta"
```

### 5.2 RDGCompiler Lowering and TBDR Memoryless Rules

Every dirty frame, `internal/gfx/gpu.RDGCompiler.Compile` (`internal/gfx/gpu/rdg.go`) lowers `GPUScene` into a zero-allocation `RDGPlan` composed of seven pass kinds (`GPUCull`, `MainRender`, `LayerPush`, `LayerPop`, `ScratchGroup`, `ComputeROIBlur`, `Export`) adapted to `internal/gfx/gpu.Caps`:

- **Cross-backend no-op layer elision:** For **both** TBDR and IMR, `RDGCompiler` elides paired opacity-`1.0`, normal-blend, unblurred, uncached, unmasked `LayerOpPush`/`Pop` wrappers so settled `Presence`, `Interactive`, and `Animate` nodes preserve partial-damage rendering.
- **TBDR Memoryless path (`RDGLowerTBDRMemoryless`) and nesting invariant (`d870e852`):** On Apple Silicon Metal UMA and TBDR Vulkan GPUs (`HasLazilyAllocated` + local read), isolated layers up to `caps.MaxMemorylessDepth` (`4`) stay inside on-chip Tile SRAM with zero offscreen DRAM store/load round-trips. Crucially, **memoryless lowering applies only when `parentMemless == true`** (root framebuffer or a memoryless parent), `cacheKey == 0`, `EffectPad == 0`, `!hasBlur`, and `depth <= 4`. Any child layer nested inside a non-memoryless offscreen render target (a cached layer, a blurred layer, or an overflowed depth) **never lowers as TBDR memoryless** — it renders offscreen and composites into its parent target.
- **IMR L2 Scratch path (`RDGLowerIMRL2Scratch`):** On Direct3D 12 and desktop IMR Vulkan, top-level non-memoryless layers shelf-pack into a 2048×2048 scratch atlas capped at `2 MiB` (`DefaultIMRScratchBudgetBytes`) to remain resident in GPU L2 cache. Nested offscreen layers automatically isolate into scissored per-group render targets to prevent scratch read/write feedback loops. `coalesceScratchPasses` batches non-overlapping renders and `hoistScratchPrePasses` moves independent scratch pre-renders ahead of `MainRender` so the main framebuffer never flushes mid-frame.
- **Static layer caching (`Node.Cache()`):** `CacheLayer` and `CacheScaled` emit persistent scissored per-group targets (`Persistent: true`, skipped by `hoistScratchPrePasses`), managed by a **64-entry LRU cap** per renderer (`len(cacheRTs) > 64`, plus idle and residency eviction). `CacheScaled` reuses cached bitmaps with bilinear resampling across `[0.5x, 2.0x]` (`CacheDimsMatch`), and `IsDescendantOfHitCache` skips child passes on hit. Subtrees auto-bypass caching on zero bounds, rotation/shear/perspective, nested backdrop filter/shader, or size `> 4096×4096` px.
- **Conditional Compute ROI Blur (`RDGPassComputeROIBlur`):** Inserted only when blur, progressive directional blur (`ProgDir`, `ProgStartFrac`), or backdrop effects exist; `CopyROI` snaps outward onto exact physical pixel centers (`clampAndPixels`) for zero subpixel shimmer.

```lineform
@title "RDGCompiler Lowering Paths and TBDR Nesting Invariant"

grid cols=3 col_gap=1.5 row_gap=1.4 align=center {
  scene: store "GPUScene LayerOps" row=1 col=1 sub="Elide no-op opacity-1.0\nwrappers (TBDR + IMR)" fill=solid
  gate: diamond "CacheKey, Arch,\nparentMemless?" row=1 col=2 col_span=2
  tbdr: box "TBDR Memoryless" row=2 col=1 sub="parentMemless & depth<=4\n!blur & cacheKey==0" accent detail="Tile SRAM only inside mainFB pass; children of non-memoryless RTs NEVER lower memoryless (d870e852)"
  imr: box "IMR L2 Scratch" row=2 col=2 sub="2048² · 2 MiB atlas\ncoalesce + hoist" fill=hatch detail="Nested IMR layers isolate into scissored per-group RTs to avoid feedback hazards"
  cache: box "Persistent Cache RT" row=2 col=3 sub="Scissored · 64-entry LRU\n[0.5x, 2.0x] CacheScaled" color=cyan detail="Skipped by hoistScratchPrePasses; IsDescendantOfHitCache skips child passes on hit"
  blur: chip "Optional ComputeROIBlur" row=3 col=1 col_span=2 sub="Only if blur / backdrop (pixel-snapped CopyROI)" color=yellow
  plan: box "RDGPlan (0 steady allocs)" row=3 col=3 sub="7 pass kinds -> GPU encoder" accent
}

scene#e -> gate#w style=signal
gate#w -> tbdr#n "TBDR & memless" style=signal accent
gate#s -> imr#n "IMR / nested RT"
gate#e -> cache#n "Node.Cache()" color=cyan
tbdr#s -> blur#n:0.25 style=signal accent
imr#s -> blur#n:0.75
cache#s -> blur#e color=cyan
blur#e -> plan#w style=signal

@step "TBDR Memoryless (MainFB Tile SRAM)" focus=[scene, gate, tbdr, blur, plan] caption="Applies only when parentMemless is true, depth <= 4, uncached, and unblurred; nested children of non-memoryless RTs route to offscreen targets."
@step "IMR L2 Scratch and Hoisting" focus=[scene, gate, imr, blur, plan] caption="Shelf-packs top-level layers in a 2 MiB L2 atlas, isolates nested layers, and hoists independent pre-passes ahead of MainRender."
@step "Persistent Static Layer Cache" focus=[scene, gate, cache, blur, plan] caption="Scissored persistent targets with 64-entry LRU eviction; reuses bitmaps across [0.5x, 2.0x] in CacheScaled mode."
```

### 5.3 Adaptive CPU vs GPU Culling and Partial Dirty Rects

Before compiling `RDGPlan`, L1 resolves exact scissored damage and selects CPU vs. GPU visibility culling:

- **Partial dirty rect resolution (`ResolveActiveDirtyRects`):** Expands `DirtyGrid` rects against any intersecting `LayerOp` bounds (including `BlurRadius * 3` blur halos), quantizes to physical pixels, iteratively merges overlapping rects so scissored passes never double-blend translucent pixels, and falls back to full-frame rendering once merged area reaches `55%` of the framebuffer.
- **Adaptive culling (`SelectSceneCullMode`, `internal/rt/dirty.go`, `internal/gfx/scene/cull.go`):**
  - During **active continuous motion** (`s.motionActive.Load()`, covering scroll, spring, pan, and follow-up animations) with `>= 256` items (`PanGPUMinItems`), Etch immediately chooses **`CullGPU`**.
  - On **TBDR** GPUs (`caps.MemorylessStencil` → `DefaultTBDRThresholds`), scenes stay on zero-alloc **`CullCPU`** (`CPUDrawListBuilder`, emitting Pass A opaque indices, Pass B draw indices, and PSO buckets) for partial frames with `estVisible <= 1000` and full frames with `estVisible < 1000 || totalItems < 1000`.
  - On **IMR** GPUs (`DefaultIMRThresholds`), partial frames stay on **`CullCPU`** up to `5000` estimated visible items (`1000` strict full-frame).
  - Above those thresholds, RDG prepends `RDGPassGPUCull`, letting GPU compute shaders cull items into indirect draw buffers.

```lineform
@title "Adaptive CPU vs. GPU Culling and Partial Dirty Rects"

col gap=1.4 align=center {
  dirty: box "ResolveActiveDirtyRects" sub="Expand LayerOp + 3x blur halo · merge · 55% cap"
  mot: diamond "motionActive &\nitems >= 256?"
  row gap=2.2 align=center {
    thr: diamond "Within CPU Max?\nTBDR 1k | IMR 5k/1k"
    gpuc: box "CullGPU (Compute)" sub="RDGPassGPUCull -> indirect draw" color=magenta accent
  }
  cpuc: box "CullCPU (CPUDrawListBuilder)" sub="0 alloc · Pass A opaque + Pass B buckets" color=green
}

dirty#s -> mot#n style=signal
mot#e -> gpuc#n "yes" style=signal accent
mot#w -> thr#n "no"
thr#e -> gpuc#w "above max" style=dashed
thr#s -> cpuc#n "within max" style=signal color=green
```

### 5.4 Rendering Backends and Pure-Go AOT Shaders

| Backend | Platform | Shader Format | Key Hardware Features |
| :--- | :--- | :--- | :--- |
| **Metal (`internal/gpu/metal`)** | macOS (`darwin`) | MSL 3.0 / precompiled `.metallib` | TBDR memoryless tile layers, framebuffer fetch, UMA zero-copy upload, residency sets, IOSurface zero-copy external textures |
| **Direct3D 12 (`internal/gpu/d3d12`)** | Windows (`windows`) | HLSL SM 5.1 / DXBC | DirectComposition swapchain, IMR L2 scratch hoisting, async device prewarming, DXGI shared textures |
| **Vulkan 1.3 (`internal/gpu/vulkan`)** | Linux (`linux`), macOS (`darwin` fallback) | SPIR-V 1.6 | Dynamic rendering, synchronization2, timeline semaphores, Wayland (`wlx` / `xdg-shell`, requires `WAYLAND_DISPLAY`) and Metal fallback WSI, DMA-BUF external textures, optional TBDR local read |
| **Software (`internal/gpu/software`)** | All OSes | Pure Go CPU rasterizer | Deterministic pixel oracle for [`ui/uitest`](/reference/tooling/uitest), `go tool etch ctl screenshot`, headless CI, and automatic GPU fallback |

Custom application shaders are authored once in standard W3C WGSL ([`*.etch.wgsl`](/guides/graphics-and-shaders/shaders-wgsl-aot)) and compiled ahead of time by [`go tool etch shaders`](/reference/tooling/cli#etch-shaders) via pure-Go `gogpu/naga` into OS-build-tagged `shaders_<os>_gen.go` files exposing opaque `gpu.ShaderAsset` values and typed `Params` structs. See [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends), [WGSL Shaders Reference](/reference/graphics/shaders-wgsl), and [Backends and Performance Guide](/guides/graphics-and-shaders/backends-and-performance) for hardware thresholds and frame-budget triage.

## 6. L3 Kit, System Services, Native Hatches, and Zero-CGO Bindings

Above and alongside the rendering stack, Etch keeps UI behavior, OS services, and zero-CGO platform bindings cleanly decoupled:

- **L3 Headless Kit (`kit/*`, 7 runtime packages):** `control`, `edit`, `collection`, `nav`, `overlay`, `pane`, and `focus` implement complete interaction state machines — WAI-ARIA roles/states/actions, roving tabindex, keyboard navigation, UTF-16 IME composition, virtualized lists/tables/trees, anchored popovers/menus, and split/scroll panes — using strictly public imports (zero `internal/*`, zero root `etch`), leaving 100% of visual styling to the caller. See [Kit Reference](/reference/kit).
- **Cross-Platform System Services (`sys/*`, 13 packages, plus `i18n`):** Native OS menus ([`sys/menu`](/guides/platform-and-system/menus-dialogs-and-clipboard)), file/message dialogs (`sys/dialog`), clipboard and drag transfer (`sys/clipboard`, `sys/transfer`), input and a11y vocabulary ([`sys/input`](/guides/platform-and-system/native-platform)), locale and compiled catalogs ([`sys/locale`](/guides/platform-and-system/i18n-and-localization), `i18n`), themes (`sys/theme`), standard paths (`sys/paths`), spellchecking (`sys/spelling`), file watching (`sys/watch`), proxy resolution (`sys/proxy`), signed auto-updates (`sys/updater`), and desktop shell integration ([`sys/shell`](/guides/platform-and-system/shell-and-desktop): tray icons, notifications, power/network state, global hotkeys, single-instance lock, keychain secrets, deep links). See [Platform Reference](/reference/platform).
- **OS Escape Hatches (`native/{macos,windows,linux}`):** Typed, build-tagged APIs (compiling cleanly as stubs on other OSes) for platform-exclusive features such as macOS Dock/AppKit glass and IOSurfaces, Windows Mica/Acrylic and taskbar thumb bars, or Linux Vulkan/DMA-BUF hooks. See [Native Reference](/reference/platform/native).
- **Zero-CGO (`c0`) Substrate and Threading:** `etch.init()` pins the main goroutine to the OS main thread (`runtime.LockOSThread()`), satisfying AppKit, Win32, and Wayland thread affinity while keeping all public `etch` and `sys/*` APIs goroutine-safe via `RunOnMain` / `PostOnMain`. Instead of CGO, Etch calls OS and GPU APIs through `c0`-generated Go/assembly ABI thunks (`c0_gen_*.go`, `c0_gen_*.s` across `internal/os/{darwin,windows}`, `internal/gpu/{metal,vulkan}`, and `gfx/text`) plus `purego` on macOS/Windows/Vulkan, and pure-Go `ekesti/wlx` + `godbus/dbus` for Linux Wayland (`xdg-shell`) and XDG Desktop Portals.

```lineform
@title "L3 Kit, System Services, Native Hatches, and Zero-CGO (c0) Substrate"

col gap=1.4 align=stretch {
  row gap=1.6 align=stretch {
    kit: box "L3 kit/* (7 pkgs)" sub="Headless · public-only\nNo internal/* or etch" color=accent fill=dots
    sys: box "sys/* (13) + i18n" sub="Menus, dialogs, shell,\nclipboard, input, watch" color=blue
    nat: box "native/{macos,\nwindows,linux}" sub="Build-tagged hatches\nStubs on other OSes" color=cyan
  }
  row gap=1.8 align=stretch {
    l2ui: box "L2 ui (Retained UI)" sub="Scopes, layout, focus, a11y" color=blue
    main: box "etch Main-Thread Bridge" sub="LockOSThread · RunOnMain / PostOnMain" accent
  }
  c0: group "Zero-CGO (CGO_ENABLED=0) Platform Bindings" fill=hatch dir=lr gap=1.4 padding=0.9 {
    mac: box "macOS (darwin)" sub="c0 thunks + purego\nAppKit · Metal · CoreText"
    win: box "Windows" sub="c0 .s/.go + purego\nWin32 · D3D12 · DWrite · UIA"
    lin: box "Linux (Wayland)" sub="wlx + godbus + c0\nVulkan · xdg-shell · Portal"
  }
}

kit#s -> l2ui#n "public only" style=signal accent
l2ui#e -> main#w "window / host"
sys#s -> main#n "goroutine-safe" style=signal
nat#s -> main#n "typed handles"
main#s -> [c0.mac#n, c0.win#n, c0.lin#n] style=signal accent
```
