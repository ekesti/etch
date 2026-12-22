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

```lineform inspector
@title "Enforced Semantic Tier Import DAG (imports_test.go)"

@style pub { color=cyan style=signal }
@style core { style=signal accent }

row gap=1.8 align=center {
  app: box "Application" sub="Composes any\npublic package" size=[9.4, 5.0] fill=solid ports=[
    { id="kit", side=e, along=0.3 },
    { id="ui", side=e, along=0.7 }
  ] detail="App code may import etch, ui, kit/*, motion, gfx/*, sys/*, i18n, and native/*"
  tiers: group "Semantic Tiers (Imports Point Down)" padding=0.8 {
    col gap=1.0 align=stretch {
      row gap=1.6 align=stretch {
        l3: box "L3 · kit/*" sub="Public only · no etch" color=accent fill=dots ports=[
          { id="in", side=w, along=0.5 },
          { id="out", side=s, along=0.5 }
        ] detail="7 headless packages; forbids internal/*, ui/uitest, and root etch"
        svc: box "Host-Bound Services" sub="sys/{dialog,menu,shell} · native/{macos,windows}" ports=[
          { id="out", side=s, along=0.5 }
        ] detail="Allowed root etch importers; native/linux omits etch"
      }
      row gap=1.6 align=stretch {
        l2: box "L2 · ui · ui/uitest" sub="Arena, scopes, ui/layout*.go" color=blue fill=grid ports=[
          { id="app", side=w, along=0.5 },
          { id="kit", side=n, along=0.5 },
          { id="host", side=e, along=0.35 },
          { id="sync", side=e, along=0.75 },
          { id="sys", side=s, along=0.5 }
        ] detail="ui imports etch + whitelisted internal/*; uitest forbids etch, kit/*, native/*"
        host: box "Root · etch" sub="App, Window, Flyout" color=cyan ports=[
          { id="svc", side=n, along=0.5 },
          { id="ui", side=w, along=0.5 },
          { id="l1", side=s, along=0.5 }
        ] detail="Sits above L1: imports internal/rt, internal/os/*, gfx/*, sys/*"
      }
      row gap=1.6 align=stretch {
        syslow: box "sys/* · i18n" sub="input, theme, locale..." detail="Cross-platform services below ui; sys/transfer is a 0-import leaf"
        l1: box "L1 · motion · internal/rt" sub="ChannelBank, HitIndex, DirtyGrid" accent ports=[
          { id="sync", side=w, along=0.28 },
          { id="host", side=n, along=0.5 },
          { id="l0", side=s, along=0.5 }
        ] detail="motion imports only gfx/geom & sys/input; internal/rt imports L0 & internal/os/{driver,host,input}"
      }
      row gap=1.6 align=stretch {
        os: box "OS Substrate · c0" sub="internal/os/* · purego · wlx" fill=solid ports=[
          { id="sys", side=n, along=0.5 },
          { id="drv", side=e, along=0.5 }
        ] detail="Zero-CGO ABI thunks, AppKit/Win32/Wayland drivers"
        l0: box "L0 · gfx/* · internal/gpu/*" sub="GPUScene, RDGCompiler, Backends" color=magenta fill=hatch ports=[
          { id="in", side=n, along=0.5 },
          { id="drv", side=w, along=0.5 }
        ] detail="Metal, D3D12, Vulkan 1.3, Software; gfx/geom is a 0-import leaf"
      }
    }
  }
}

app.kit -> tiers.l3.in use=core
app.ui -> tiers.l2.app
tiers.l3.out -> tiers.l2.kit "public only" use=core
tiers.svc.out -> tiers.host.svc "etch hooks"
tiers.l2.host -> tiers.host.ui "window/flyout"
tiers.l2.sync -> tiers.l1.sync "SyncL2" style=dashed
tiers.l2.sys -> tiers.syslow#n
tiers.host.l1 -> tiers.l1.host use=pub
tiers.syslow#s -> tiers.os.sys "OS hooks"
tiers.l1.l0 -> tiers.l0.in use=core
tiers.l0.drv -> tiers.os.drv "os/driver"

@step "1. L3 Public-Only & App Entry" focus=[app, tiers.l3, tiers.l2] wires=[app.kit->tiers.l3.in, app.ui->tiers.l2.app, tiers.l3.out->tiers.l2.kit] caption="kit/* sits strictly on public APIs (ui, motion, gfx/*, sys/*, i18n) — zero internal/*, zero ui/uitest, zero root etch."
@step "2. L2 ui & Root etch Above L1" focus=[tiers.svc, tiers.l2, tiers.host, tiers.syslow, tiers.l1] wires=[tiers.svc.out->tiers.host.svc, tiers.l2.host->tiers.host.ui, tiers.l2.sync->tiers.l1.sync, tiers.l2.sys->tiers.syslow, tiers.host.l1->tiers.l1.host] caption="Root etch sits above L1 internal/rt; only whitelisted packages (ui, sys/{dialog,menu,shell}, native/{macos,windows}, devhost/*, examples/*) may import it."
@step "3. L1, L0 & Zero-CGO c0 Substrate" focus=[tiers.syslow, tiers.l1, tiers.l0, tiers.os] wires=[tiers.syslow->tiers.os.sys, tiers.l1.l0->tiers.l0.in, tiers.l0.drv->tiers.os.drv] caption="L1 drives L0 GPUScene + RDGCompiler, and both sys/* and L0 bottom out on zero-CGO c0 / purego / wlx OS drivers."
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

  os -> l1 "SurfaceEvent" id=m_ev
  alt "L1-only" {
    l1 -> l1 "Router + Bank" accent id=m_l1
  } else "NeedsL2" {
    l1 -> l2 "onSurfaceEvent" id=m_l2ev
    l2 -> l2 "mark dirty scopes" id=m_mark
  }
  os -> l1 "VSync · Pacer" id=m_vsync
  l1 -> l2 "stepFrame" id=m_step
  opt "Dirty L2" {
    l2 -> l2 "build · layout · emit" id=m_build
    l2 -> l1 "CommitScene" id=m_commit
  }
  l1 -> l1 "StepFrame + Hover" accent id=m_l1step
  alt "Idle" {
    l1 --> os "IdleSkip + NextWake" id=m_idle
  } else "Damaged" {
    l1 -> l0 "DirtyGrid + Cull" id=m_cull
    l0 -> l0 "RDG + Render" id=m_rdg
    l0 --> os "Present" id=m_pres
  }
  l1 -> l2 "Post-frame + a11y" id=m_post
}

@step "1. Input: L1 Fast-Path vs NeedsL2" focus=[os, l1, l2] wires=[m_ev, m_l1, m_l2ev, m_mark] caption="Hover, press, cursor, and wheel scroll resolve purely in L1 Router + ChannelBank; only NeedsL2 events wake L2 scopes."
@step "2. VSync: Conditional L2 Rebuild" focus=[os, l1, l2] wires=[m_vsync, m_step, m_build, m_commit, m_l1step] caption="Clean frames skip L2 build/layout/emit completely; dirty scopes CommitScene before L1 steps channels and refreshes hover."
@step "3. IdleSkip vs L0 DirtyGrid + Present" focus=[l1, l0, os, l2] wires=[m_idle, m_cull, m_rdg, m_pres, m_post] caption="Zero damage returns IdleSkip + sparse NextWake; damaged frames resolve DirtyGrid, compile RDG, Present, and run post-frame sync."
```

## 3. L2: Retained Arena UI

L2 (`ekesti.dev/etch/ui`, :badge[UI thread only]{variant="warning"} for build passes, :badge[Goroutine-safe]{variant="tip"} for `State`, `Ref`, `ScrollState`, `Root.Post`) reconciles declarative Go builder calls into a persistent Structure-of-Arrays (SoA) arena. Instead of allocating widget trees or virtual-DOM diff nodes every frame, builders write directly into preallocated slabs and attach fine-grained reactive boundaries.

### Value Nodes and Fine-Grained Scopes

- **Transient scratch vs. retained ownership:** `*ui.Ctx` and `ui.Node` exist strictly for the active build pass — never store either across builds. Persistent widget state lives in retained `scopeSlot` records via `ui.Use[T](c, init...) *T`, which allocates one struct on mount and runs `Dispose()` / `Close() error` in LIFO order on unmount. Zero-value controllers (`ui.State[T]`, `ui.Ref`, `ui.ScrollState`) embed directly inside plain Go structs.
- **Fine-grained dirty propagation:** `State[T].Get(c)` records the active `scopeID`. Calling `State.Set`, `Update`, or `Touch` from any goroutine enqueues only subscribed `scopeID`s into `asyncDirtyScopes` → `dirtyScopes`.
- **Zero-closure `ui.Memo[P comparable]`:** `ui.Memo(c, props, fn)` skips rebuilding its subtree in O(1) whenever `props == prevProps` and inner reactive reads (`State`, `EnvKey`, `Env`, per-node `Ref` focus) are clean. Passing a package-level named function incurs zero heap closure allocations.
- **Keyed and auto-virtualized `ui.For` / `ui.ForN`:** Each item receives a keyed retained `Scope` so reorders, insertions, and filters preserve unchanged items (comparable item types auto-diff `item != prevItem`). Inside scrollable `Col` or `Row` containers, both `For` and `ForN` share a Fenwick/uniform prefix tree (`forList`) to resolve visible windows in O(log N) time and defer offscreen realization.
- **Quiet pointer focus (`4db69827`) and adaptive glyph scaling (`84bbdf01`):** Pointer clicks and hover-switches move focus quietly (`FocusVisible == false`; imperative calls use `FocusOpts{Quiet: true}`), whereas keyboard Tab/Arrow navigation and accessibility `AccessPress` set `FocusVisible == true`. During rendering, text at bounded axis-aligned scales `0 <= scale <= 1.5x` (`dynamicScaleVectorThreshold = 1.5`) stays on crisp native OS font-smoothed bitmaps (`KindGlyphRun`), switching to Slug vector curves (`KindCurve`) only for rotation, negative scale, unbounded scale expressions, or magnification `> 1.5x`.

For full `Scope`, `Memo`, `For`/`ForN`, `State`, and `Use` APIs, see [Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state) and the [Roots, Scopes, and State Guide](/guides/core/roots-scopes-and-state).

### Structure-of-Arrays Arena Memory Layout

`ui.Root` stores the live tree in flat, **256-slot paged parallel slabs** indexed directly by `NodeID`:

- **Stack handle vs. pointer-free data:** `ui.Node` is a 16-byte stack-allocated builder handle (`*Ctx` pointer + 32-bit `NodeID` + 32-bit `gen`). By contrast, all **5 core dense paged slabs** (`headers`, `styles`, `boxes`, `visuals`, `caches`) and value types — `ui.Size` (8 B), `ui.Channel` (12 B), `ui.Color` (20 B), and `ui.Material` (**268 B**, holding `Uniforms [3][4]float32` and `UniformChannels [3][4]Channel`) — are **100% Go-pointer-free**, incurring zero GC pointer-scan work.
- **2 pooled free-list tables:** `textPool` (`textNodeState`) and `interactPool` (`interactNodeState`) allocate slots only for nodes that shape text or handle pointer/keyboard input.
- **26 sparse feature maps (27 `SparseMask` bits):** `borders`, `shadows`, `brushes`, `transforms`, `colorBinds`, `hoverChannels`, `filters`, `grids`, `customs`, `draws`, `images`, `svgs`, `scrolls`, `stickies`, `accesses`, `accessProviders`, `testIDs`, `accessRels`, `portals`, `anchors`, `textInputs`, `dragSources`, `dropTargets`, `onLayouts`, `anims`, and `materials` (plus `zOrderParents` tracked by `sparseZOrderParent`). Unmount cleanup does **not** use a sparse `unmounts` map; disposers live on `scopeSlot.uses[].dispose`.
- **Root-wide reactive expression pools:** `ui.Mix` color expressions live in a root-wide deduplicated generational pool (`colorExprSlotBits = 20`, up to **1,048,575 slots** + 8-bit generation in `Color.meta[27:0]`, auto-swept when channels release). `Channel` expressions (`floatChanExprs`) grow dynamically indexed directly by `rt.ChannelID.Slot()`.

```lineform inspector
@title "ui.Root Structure-of-Arrays Arena and 16-Byte Handle"

col gap=1.5 align=stretch {
  row gap=2.0 align=center {
    handle: packet "ui.Node (16 B · stack handle)" accent detail="Passed by value through builders; *Ctx is transient build-pass only" {
      "*Ctx": 64 color=cyan detail="Transient build-pass context pointer (never store across frames)"
      NodeID: 32 color=blue detail="Direct index into 256-slot SoA dense slabs"
      gen: 32 color=yellow detail="Generation guard detecting stale handles"
    }
    dense: cards "5 Dense Paged Slabs" sub="256/page · 0 Go ptrs\nheaders · styles · boxes · visuals · caches" fill=grid ports=[
      { id="in", side=w, along=0.5 },
      { id="pool", side=s, along=0.28 },
      { id="sparse", side=s, along=0.72 }
    ] detail="Contiguous pointer-free SoA slabs indexed directly by NodeID"
  }
  row gap=2.4 align=stretch {
    col gap=1.3 align=stretch {
      pooled: record "2 Free-List Pools" color=blue detail="Allocated only for text or interactive nodes" {
        textPool: "textNodeState" badge="OPT"
        interactPool: "interactNodeState" badge="OPT"
      }
      expr: record "Root Expression Pools" color=cyan detail="Deduplicated root-wide pools replacing per-scope limits" {
        colorExprs: "20-bit · 1,048,575" color=cyan
        floatChanExprs: "by ChannelID.Slot()" color=blue
      }
    }
    sparse: record "26 Sparse Maps (SparseMask)" fill=hatch detail="Paid for only on opt-in; no unmounts map (uses scopeSlot.uses[].dispose)" {
      visual: "borders · shadows · brushes" badge="VIS"
      behavior: "scrolls · portals · textInputs" badge="UI"
      reactive: "colorBinds · hoverChannels" badge="L1" color=cyan
      motion: "transforms · anims · materials" badge="MOT" color=blue
      platform: "accesses · drags · onLayouts" badge="OS"
    }
  }
}

handle#e -> dense.in "NodeID index" style=signal
dense.pool -> pooled#n "Text / InteractIdx"
dense.sparse -> sparse#n "SparseMask"
sparse.reactive#w -> expr.colorExprs#e "ui.Mix" style=dashed color=cyan
sparse.motion#w -> expr.floatChanExprs#e "ChanExpr" style=dashed color=blue
```

### Layout Cache and Scope-Local Relayout

Layout lives directly in `ui/layout*.go` (`layout.go`, `layout_abs.go`, `layout_cache.go`, `layout_custom.go`, `layout_flex.go`, `layout_grid.go`, `layout_intrinsic.go`, `layout_overlay.go`, `layout_wrap.go`) and supports Flexbox (`Row`/`Col`), `Wrap`, CSS-style `Grid`, `ZStack`, absolute/inset overlays, viewport-clamped anchored portals, and `CustomLayout`.

On every dirty frame, `ui.Root.layoutAll()` minimizes tree work in four tiers:

1. **Scroll overscan check:** Each live scroll container checks `scrollOverscanDirty` (overscan window `max(extent*2, 1024)` DIPs; triggers relayout once scroll shifts past `25%` of overscan).
2. **Zero-work fast skip:** If viewport size, text scale, `nodeDirtyAnyLayout`, and `rebuiltScopes` are all clean, layout skips directly to portal/anchor/callback finalization.
3. **Scope-local relayout (`tryScopeLocalRelayout`):** When only inner scopes rebuilt (`!nonScopeLayoutDirty` and the root node itself is layout-clean), Etch sorts `rebuiltScopes` by tree depth and lays out each scope against its cached `arrAvailW`/`arrAvailH` in `measureCacheSlot`. If the resulting outer `(w, h)` matches `oldRect`, only that subtree updates `Abs`/`Visible` bounds and clears `nodeDirtySubtreeLayout` upward.
4. **Cached full-tree fallback and 3-pass `OnLayout` guard:** Any outer size change, resize, or text-scale change clears dirty caches and runs a full-tree walk — still hitting `measureCacheSlot` on clean sibling subtrees. Finally, `resolvePortalFloats` → `resolveAnchors` → `refreshOnLayoutNodes` execute; `layoutPass` caps cascading `OnLayout` relayouts at **3 passes per frame**, emitting a `layout_cycle` `DevWarning` if exceeded.

See [Layout Reference](/reference/core/layout) and the [Layout Guide](/guides/core/layout) for sizing modes, `BorderPosition`, and the `1e6` scrollport contract.

### Retained-Segment Emission

L2 emits into L1 `SceneStore` through a single direct-to-store segment model (`ui/emit_retained.go`). Every eligible boundary — clean scope leaves, pure text leaves, large `DocLayout` paragraph bands, and pure `Canvas`/`Draw` leaves — owns a persistent `rt.SegmentID` payload inside `SceneStore`.

On an incremental commit (`emitDirtyRetainedSeeds` or ordered walk), only dirty scopes and dirty leaves re-encode their segment slice via `rt.Encoder.CommitSegment`. Clean sibling segments stay verbatim in `SceneStore` and are spliced into the frame by order reference (`rt.OrderEntry{ID, BaseXF, BaseClip}`) without re-encoding primitives or re-shaping glyph runs. If an in-place seed update breaks leaf invariants (such as pushing a new transform/clip or triggering a glyph atlas repack), `emitSnapshot` automatically retries as an ordered root walk.

```lineform inspector
@title "Unified Retained-Segment Emission (ui/emit_retained.go)"

@style dirty { color=cyan style=signal }
@style cached { color=green style=dashed }

col gap=1.6 align=center {
  row gap=2.4 align=center {
    tree: record "L2 Retained UI Boundaries" detail="Scope, pure text, DocLayout band, and Canvas leaves own persistent SegmentIDs" {
      a: "Clean Scope A (#14)" color=green badge="VALID"
      b: "Dirty Scope B (#15)" color=cyan badge="DIRTY"
      c: "Doc / Draw Leaf C (#16)" color=green badge="VALID"
    }
    enc: box "rt.Encoder.CommitSegment" sub="Direct-to-store (#15') · SyncL2" accent detail="Re-encodes only dirty slice #15 using global transform and clip slots"
  }
  row gap=2.4 align=center {
    segs: record "L1 SceneStore Segment Table" color=blue badge="PERSISTENT" detail="Unchanged sibling payloads remain untouched in memory across frames" {
      s14: "seg #14 · 0 encode" color=green badge="KEPT"
      s15: "seg #15' · replaced" color=cyan badge="NEW"
      s16: "seg #16 · 0 shape" color=green badge="KEPT"
    }
    order: record "Frame OrderEntry[]" accent badge="SPLICE" detail="Splices clean and updated segments by order reference with BaseXF and BaseClip" {
      o0: "[0] #14 · BaseXF, BaseClip" color=green
      o1: "[1] #15' · BaseXF, BaseClip" color=cyan
      o2: "[2] #16 · BaseXF, BaseClip" color=green
    }
  }
}

tree.b#e -> enc#w "dirty only" id=w_dirty use=dirty
enc#s -> segs#n "CommitSegment (#15')" id=w_commit use=dirty
segs.s14#e -> order.o0#w id=w_o0 use=cached
segs.s15#e -> order.o1#w id=w_o1 use=dirty
segs.s16#e -> order.o2#w id=w_o2 use=cached

@step "1. Dirty CommitSegment (#15')" focus=[tree, enc, segs] wires=[w_dirty, w_commit] caption="Only Dirty Scope B re-encodes into seg #15' via CommitSegment; #14 and #16 stay verbatim in SceneStore."
@step "2. Zero-Encode OrderEntry Splice" focus=[segs, order] wires=[w_o0, w_o1, w_o2] caption="OrderEntry[] splices [#14, #15', #16] by reference with BaseXF/BaseClip — zero re-encoding or glyph re-shaping on clean siblings."
```

## 4. L1: Motion and Compositor Runtime

`rt.Surface` (`internal/rt/surface.go`) is the L1 compositor bridging L2 `ui.Root` and L0 `internal/gfx/gpu.Renderer`. It coordinates nine internal subsystems: `ChannelBank`, `hit.Index`, `hit.Router`, `DirtyGrid`, `pacing.Pacer`, `pacing.Residency`, `SceneStore` (with `workScene`), `RDGCompiler` (with reusable `RDGPlan`), and `AccessSync`.

Once L2 commits structure and declarative bindings via `CommitScene`, `rt.Surface` runs 120 Hz+ animations, hover/press state transitions, momentum scrolling, FLIP retargeting, hit-testing, and partial damage entirely on its own — without invoking a single line of L2 Go builder code.

```lineform inspector
@title "L1 rt.Surface Subsystems and Zero-L2-Rebuild Loop"

@style l1hot { style=signal accent }
@style submit { color=cyan style=signal }

col gap=1.5 align=stretch {
  row gap=2.4 align=center {
    l2: box "L2 ui.Root" sub="CommitScene (dirty only)" color=blue detail="Commits dirty segment slices and declarative ChannelBinds"
    os: box "OS Input and VSync" sub="Pointer, wheel, display tick" detail="Native events and display refresh ticks entering rt.Surface"
  }
  surf: group "L1 rt.Surface (120 Hz Compositor · 9 Internal Subsystems)" accent padding=1.0 {
    grid cols=3 col_gap=1.6 row_gap=1.3 {
      store: store "SceneStore" row=1 col=1 sub="Segments + SceneMeta" detail="Committed structural snapshot and ChannelBinds"
      bank: box "ChannelBank" row=1 col=2 sub="Springs, FLIP, Leases" accent ports=[
        { id="binds", side=w, along=0.5 },
        { id="ev", side=e, along=0.5 },
        { id="dmg", side=s, along=0.5 }
      ] detail="Advances active channels and patches workScene in place"
      hit: box "HitIndex + Router" row=1 col=3 sub="Spatial grids, capture" ports=[
        { id="in", side=n, along=0.5 },
        { id="bank", side=w, along=0.5 },
        { id="rdg", side=s, along=0.5 }
      ] detail="Resolves hover, press, cursor, and wheel scroll in L1"
      pace: box "Pacer + Residency" row=2 col=1 sub="IdleSkip · 5-tier step" detail="Paces drawables, arms sparse timers, trims idle GPU memory"
      dirty: box "DirtyGrid" row=2 col=2 sub="4-frame age ring" detail="Tracks up to 4 disjoint 1px-inflated rects per frame"
      rdg: box "RDGCompiler + Access" row=2 col=3 sub="RDGPlan · 100ms a11y" detail="Lowers workScene into RDGPlan and throttles a11y sync"
    }
  }
  l0: box "L0 GPUScene + internal/gfx/gpu.Renderer" sub="Metal · Direct3D 12 · Vulkan 1.3 · Software" color=magenta fill=hatch ports=[
    { id="pace", side=n, along=0.18 },
    { id="dirty", side=n, along=0.5 },
    { id="rdg", side=n, along=0.82 }
  ] detail="Native GPU backends executing compiled RDGPlan and partial-damage presents"
}

l2#s -> surf.store#n "CommitScene" id=w_l2
os#s -> surf.hit.in "SurfaceEvent" id=w_os
surf.store#e -> surf.bank.binds "bindings" id=w_binds
surf.hit.bank -> surf.bank.ev "hover/scroll" id=w_hover use=l1hot
surf.bank.dmg -> surf.dirty#n "damage" id=w_dmg use=submit
surf.store#s -> surf.pace#n "wake" id=w_wake
surf.hit.rdg -> surf.rdg#n "bounds" id=w_bounds style=dashed
surf.pace#s -> l0.pace "paced?" id=w_pace
surf.dirty#s -> l0.dirty "dirty rects" id=w_dirty use=submit
surf.rdg#s -> l0.rdg "RDGPlan" id=w_rdg use=l1hot

@step "1. L2 Dirty Commit" focus=[l2, surf.store, surf.bank, surf.pace] wires=[w_l2, w_binds, w_wake] caption="Dirty L2 scopes commit segments and bindings into SceneStore and wake Pacer."
@step "2. 120 Hz L1-Only Loop" focus=[os, surf.hit, surf.bank, surf.dirty, surf.rdg] wires=[w_os, w_hover, w_dmg, w_bounds] caption="Hover, springs, FLIP, and momentum scroll loop at 120 Hz inside HitIndex, ChannelBank, and DirtyGrid with 0 L2 rebuilds."
@step "3. Paced L0 Submit or IdleSkip" focus=[surf.pace, surf.dirty, surf.rdg, l0] wires=[w_pace, w_dirty, w_rdg] caption="Pacer gates FrameWaiter (or returns IdleSkip); damaged frames submit DirtyGrid rects and RDGPlan to L0."
```

### 4.1 ChannelBank: Motion, Hover Leasing, and FLIP

`ChannelBank` (`internal/rt/channel.go`) stores active channels in a flat slice of **100% Go-pointer-free `channelSlot` structs**, keeping GC scan overhead at zero even with hundreds of concurrent animations. Because `motion.ScrollState` holds a `SnapPoints []float32` slice, scroll states live in a separate pooled `scrolls []motion.ScrollState` slice referenced by `scrollIdx int32`.

- **Channel kinds and `ChanExpr` DAG:** Springs (`motion.SpringState` RK4), cubic-bezier/step transitions (`motion.TransitionState`), looping/ambient tweens (`motion.TweenState`), momentum/rubber-band scrolls (`motion.ScrollState`), and topologically sorted `ChanExpr` expressions (`Lerp`, `Clamp`, `Smoothstep`, `Add`, `Mul`, `Remap`).
- **Sparse `NextWake()` scheduling:** Step-curve tweens (such as a `530ms` `CurveStep` text caret blink), low-cadence ambient tweens (`30 Hz`, `motion.AmbientFPS`), and delayed transitions expose `NextWake() (time.Duration, bool)`. Between discrete value changes, `rt.Surface` arms a single sparse timer and executes **zero frames per second** instead of spinning on VSync.
- **Transient interactive leasing (`channel_interactive.go`):** `.Interactive(ui.Interactive{Hover, Press, Focus, ...})` records declarative specs in `SceneMeta.ChannelBinds` with **zero idle channels allocated**. `ChannelBank` leases transient springs only while a node is hovered, pressed, or keyboard-focus-visible (`FocusVisible == true`), reclaiming them automatically on settle.
- **Implicit L1 property and FLIP animation (`channel_anim.go`):** `.Animate(ui.Anim{Spring, Transition, Props})` diffs `animPrev` against `animCurr` across `CommitScene` boundaries (defaulting to `AnimVisual`; opt into `AnimPos`/`AnimSize` for 2D FLIP). Mutated colors interpolate in Oklab and transforms compose cleanly with `.Bind()`, preserving velocity on mid-flight retargets and releasing leases when settled.
- **In-place scene patching:** Every `StepFrame(dt, now)`, `ChannelBank.StepAllWithClock` steps only `activeList`, evaluates topological `ChanExpr` nodes, updates hierarchical `TransformNode` matrices, and writes mutated colors, shader uniform slots (`ShaderOpts.UniformChannels`), transforms, and clips straight into `GPUScene` CPU pools while marking exact damage in `DirtyGrid`.

```lineform inspector
@title "ChannelBank: Pointer-Free Slots, Leasing, FLIP, and Sparse Wake"

col gap=1.5 align=center {
  row gap=1.3 align=center {
    slots: record "Pointer-Free channelSlot[]" accent badge="0 GC" detail="100% Go-pointer-free slots[]; ScrollState lives in scrolls[] via scrollIdx" {
      spring: "SpringState · RK4" color=cyan
      trans: "TransitionState · Bezier" color=blue
      tween: "TweenState · Step/30Hz" color=yellow
      scrollIdx: "scrollIdx int32" color=green badge="IDX"
    }
    scrolls: store "scrolls[] Pool" sub="ScrollState\nSnapPoints[]" color=green detail="Separate pooled slice holding motion.ScrollState so channelSlot[] stays 100% pointer-free"
    leases: record "Zero-Idle Leases" fill=hatch detail="Allocated only while active; reclaimed automatically on settle" {
      inter: "Interactive · Hover/Press"
      anim: "Anim / FLIP · prev vs curr"
      expr: "ChanExpr · Topo Lerp/Clamp"
    }
  }
  row gap=2.0 align=center {
    step: box "StepAllWithClock" sub="activeList only · 0 GC scan" accent detail="Steps active channels, updates hierarchical transforms, and patches GPUScene pools"
    wake: chip "Sparse NextWake()" sub="530ms caret · 0 fps idle" color=yellow detail="Arms a single sparse timer between discrete step ticks or delayed transitions"
  }
  row gap=2.0 align=center {
    patch: box "In-Place GPUScene Patch" sub="Items, Bounds, XF, Params" color=cyan detail="Writes mutated colors, transforms, clips, and UniformChannels directly into CPU pools"
    dmg: box "DirtyGrid.MarkRect" sub="Exact mutated bounds" color=green detail="Records minimal 1px-inflated damage rectangles for scissored present"
  }
}

slots.scrollIdx#e -> scrolls#w "idx" style=dashed color=green
slots#s -> step#n:0.25
scrolls#s -> step#n:0.5
leases#s -> step#n:0.75
step#e -> wake#w "next delta" style=dashed color=yellow
step#s -> patch#n style=signal accent
step#s -> dmg#n "damage" style=signal color=green

note slots "0 Go pointers in slots[] -> 0 GC scan" side=n n=1
```

See [Motion Specs and Channels Reference](/reference/motion/specs-and-channels) and [Presence and FLIP Reference](/reference/motion/presence-and-flip) for full API details.

### 4.2 HitIndex and Router

`hit.Index` (`internal/rt/hit/`) maintains a flat sorted slice of `hitRegionCore` entries partitioned into per-transform spatial grids (`xfGrids`). `hit.Router` resolves pointer hit-testing across rounded-rect clip chains, 2D/3D inverse homographies, `HitSlop`, `ZOrder`, `PassThrough`, `Opaque`, and up to 8 active `ModalScope` layers (respecting `modalExempt` overlays).

On pointer and wheel events, `hit.Router` manages pointer capture (`pressed`/`captured`), drag-slop detection, hover chains (`maxHoverChain = 8`, directly driving `ChannelBank` interactive leases), and scroll target locking (`scrollCanConsume` + `ApplyWheelEvent` straight into L1 scroll channels). Only events requiring Go UI logic set `NeedsL2`.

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

```lineform inspector
@title "pacing.Residency: 5-Tier GPU Memory Step-Down (0 Goroutines)"

lanes gap=1.5 ticks=["0s", "500ms", "2.5s", "20s", "Settled"] {
  phase "Active" from=0 to=1.2 accent
  phase "Grace & Idle Step-Down" from=1.2 to=3.8 color=cyan
  phase "0 Wakeups / Sec" from=3.8 to=4.8 color=green

  vis: lane "Visible Idle" {
    act: bar "Active" sub="full swapchain" from=0 to=1.2 accent detail="ResidencyActive: full swapchain and warm scratch buffers"
    t1a: bar "Tier1A" sub="2.5s (1.25s unfocus)" from=1.2 to=2.6 color=cyan detail="Drops transient blur/staging scratch; keeps warm glyph and image atlases"
    t1b: bar "Tier1B" sub="20s deep idle" from=2.6 to=4.2 color=blue detail="Marks cold GPU resources volatile and releases spare backbuffers"
  }
  hid: lane "Hidden" {
    grace: bar "500ms grace" from=0.4 to=1.3 color=yellow detail="Short grace window after window hides or occludes"
    hidden: bar "ResidencyHidden" sub="stop ticks · purgeable" from=1.3 to=3.8 color=yellow fill=dots detail="Stops display-link ticks and marks GPU resources purgeable"
  }
  mem: lane "OS Pressure" {
    low: bar "ResidencyLowMemory" sub="immediate aggressive trim" from=0.8 to=3.4 color=red fill=hatch detail="Immediate aggressive trim from any tier on OS memory pressure until cleared"
  }
  tmr: lane "Scheduler" {
    oneshot: bar "1-shot nextCheck" sub="0 goroutines" from=0.2 to=3.6 color=cyan detail="Pure monotonic state machine; Surface arms one timer only while nextCheck > 0"
    quiet: region "0 wakeups/sec" from=3.6 to=4.8 color=green detail="Zero timers, zero VSync ticks, zero background goroutines once settled"
  }
}

vis.act -> vis.t1a -> vis.t1b style=signal
hid.grace -> hid.hidden style=signal
mem.low --> tmr.oneshot "override" style=dashed color=red

@step "1. Visible Idle (Tier1A -> Tier1B)" focus=[vis.act, vis.t1a, vis.t1b, tmr.oneshot] wires=[vis.act->vis.t1a, vis.t1a->vis.t1b] caption="After 2.5s focused (1.25s unfocused), Tier1A drops transient blur/staging scratch; at 20s, Tier1B marks cold resources volatile and frees spare backbuffers."
@step "2. Hidden / Occluded Fast Trim" focus=[hid.grace, hid.hidden] wires=[hid.grace->hid.hidden] caption="After a 500ms hidden/occluded grace window, ResidencyHidden stops display-link ticks and marks GPU resources purgeable."
@step "3. OS Pressure & 0-Goroutine Settled" focus=[mem.low, tmr.oneshot, tmr.quiet] wires=[mem.low->tmr.oneshot] caption="OS memory pressure triggers immediate ResidencyLowMemory from any tier; once settled, 1-shot timer disarms for 0 wakeups/sec."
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

```lineform inspector
@title "Single-Authority GPUScene Pools and PoolEpoch Incremental Uploads"

@style hot { style=signal accent }
@style track { color=cyan style=signal }

row gap=1.2 align=center {
  col gap=2.6 align=stretch {
    l1: box "L1 ChannelBank" sub="In-place writes" accent detail="Writes mutated transforms, bounds, colors, and UniformChannels directly into CPU pools"
    epoch: box "BeginPoolEpoch" sub="PoolEpoch++" color=cyan detail="Advances monotonic PoolEpoch and opens coalesced range tracking"
  }
  pools: group "Single-Authority GPUScene" fill=grid padding=0.6 {
    col gap=1.1 align=stretch {
      items: record "Items & Bounds" {
        slots: "Items/Bounds · L1" color=cyan
        glyphs: "Glyphs · Atlas/Slug"
      }
      tracked: record "PoolEpoch Ranges" {
        xf: "Transforms · dirty" color=cyan
        clips: "Clips · dirty" color=blue
        params: "Params · dirty" color=magenta
      }
    }
  }
  col gap=2.6 align=stretch {
    ring: store "GPU Ring N" sub="lastSeenEpoch" fill=solid detail="Each in-flight GPU ring slot tracks the last PoolEpoch it uploaded"
    up: box "Upload Missed" sub="0 scatter · 0 barrier" color=green detail="Full pool upload only on resize, FullPoolDirty, or epoch history gap"
  }
}

l1#e -> pools.items.slots#w "slots" id=w_patch use=hot
epoch#e -> pools.tracked.xf#w "ranges" id=w_epoch use=track
pools.items.slots#e -> ring#w "patched" id=w_ring
pools.tracked.xf#e -> up#w "missed" id=w_spans use=track
ring#s -> up#n "delta" id=w_delta color=green style=signal

dim pools#w .. pools#e "CPU single truth · 0 GPU scatter" offset=-1.4 color=cyan

@step "1. L1 Patch & PoolEpoch++" focus=[l1, epoch, pools.items, pools.tracked] wires=[w_patch, w_epoch] caption="L1 writes final values into CPU Items/Bounds in place while BeginPoolEpoch records coalesced Dirty*Ranges."
@step "2. In-Flight Ring Slot Delta" focus=[pools.items, ring, up] wires=[w_ring, w_delta] caption="Each GPU in-flight ring slot compares its lastSeenEpoch against current PoolEpoch."
@step "3. Missed-Span Upload (0 Scatter)" focus=[pools.tracked, ring, up] wires=[w_spans, w_delta] caption="Uploads only the union of missed dirty spans — zero GPU scatter compute shader and zero extra barriers."
```

### 5.2 RDGCompiler Lowering and TBDR Memoryless Rules

Every dirty frame, `internal/gfx/gpu.RDGCompiler.Compile` (`internal/gfx/gpu/rdg.go`) lowers `GPUScene` into a zero-allocation `RDGPlan` composed of seven pass kinds (`GPUCull`, `MainRender`, `LayerPush`, `LayerPop`, `ScratchGroup`, `ComputeROIBlur`, `Export`) adapted to `internal/gfx/gpu.Caps`:

- **Cross-backend no-op layer elision:** For **both** TBDR and IMR, `RDGCompiler` elides paired opacity-`1.0`, normal-blend, unblurred, uncached, unmasked `LayerOpPush`/`Pop` wrappers so settled `Presence`, `Interactive`, and `Animate` nodes preserve partial-damage rendering.
- **TBDR Memoryless path (`RDGLowerTBDRMemoryless`) and nesting invariant (`d870e852`):** On Apple Silicon Metal UMA and TBDR Vulkan GPUs (`HasLazilyAllocated` + local read), isolated layers up to `caps.MaxMemorylessDepth` (`4`) stay inside on-chip Tile SRAM with zero offscreen DRAM store/load round-trips. Crucially, **memoryless lowering applies only when `parentMemless == true`** (root framebuffer or a memoryless parent), `cacheKey == 0`, `EffectPad == 0`, `!hasBlur`, and `depth <= 4`. Any child layer nested inside a non-memoryless offscreen render target (a cached layer, a blurred layer, or an overflowed depth) **never lowers as TBDR memoryless** — it renders offscreen and composites into its parent target.
- **IMR L2 Scratch path (`RDGLowerIMRL2Scratch`):** On Direct3D 12 and desktop IMR Vulkan, top-level non-memoryless layers shelf-pack into a 2048×2048 scratch atlas capped at `2 MiB` (`DefaultIMRScratchBudgetBytes`) to remain resident in GPU L2 cache. Nested offscreen layers automatically isolate into scissored per-group render targets to prevent scratch read/write feedback loops. `coalesceScratchPasses` batches non-overlapping renders and `hoistScratchPrePasses` moves independent scratch pre-renders ahead of `MainRender` so the main framebuffer never flushes mid-frame.
- **Static layer caching (`Node.Cache()`):** `CacheLayer` and `CacheScaled` emit persistent scissored per-group targets (`Persistent: true`, skipped by `hoistScratchPrePasses`), managed by a **64-entry LRU cap** per renderer (`len(cacheRTs) > 64`, plus idle and residency eviction). `CacheScaled` reuses cached bitmaps with bilinear resampling across `[0.5x, 2.0x]` (`CacheDimsMatch`), and `IsDescendantOfHitCache` skips child passes on hit. Subtrees auto-bypass caching on zero bounds, rotation/shear/perspective, nested backdrop filter/shader, or size `> 4096×4096` px.
- **Conditional Compute ROI Blur (`RDGPassComputeROIBlur`):** Inserted only when blur, progressive directional blur (`ProgDir`, `ProgStartFrac`), or backdrop effects exist; `CopyROI` snaps outward onto exact physical pixel centers (`clampAndPixels`) for zero subpixel shimmer.

```lineform inspector
@title "RDGCompiler Lowering Paths and TBDR Nesting Invariant"
@port_labels

@style tbdr_w { style=signal accent }
@style imr_w { color=yellow style=signal }
@style cache_w { color=cyan style=signal }

col gap=1.6 align=center {
  row gap=2.2 align=center {
    scene: store "GPUScene LayerOps" sub="Raw scene layers\n& backdrop blurs" fill=solid detail="Input LayerOps from GPUScene after L1 ChannelBank patching"
    comp: box "RDGCompiler.Compile" sub="Elide opacity-1.0 no-ops\ncheck Caps + parentMemless" size=[14.5, 4.4] accent ports=[
      { id="tbdr", side=s, label="TBDR", along=0.18 },
      { id="imr", side=s, label="IMR / nested", along=0.5 },
      { id="cache", side=s, label="Cache", along=0.82 }
    ] detail="Cross-backend no-op elision preserves partial damage; routes each remaining layer by Caps, CacheKey, blur, and parentMemless"
  }
  row gap=1.5 align=stretch {
    tbdr: box "TBDR Memoryless" sub="parentMemless && depth<=4\n!blur & cacheKey==0" accent detail="On-chip Tile SRAM inside mainFB pass; children of non-memoryless RTs NEVER lower memoryless (d870e852)"
    imr: box "IMR 2 MiB Scratch / Nested RT" sub="2048² atlas · hoist pre-pass\nnon-memless child RT (d870e852)" fill=hatch color=yellow detail="Top-level IMR layers shelf-pack in 2 MiB L2 atlas; nested offscreen layers & children of non-memoryless RTs isolate in scissored per-group RTs"
    cache: box "Persistent Cache RT" sub="64-LRU · [0.5x, 2.0x] Scaled\nIsDescendantOfHitCache" color=cyan detail="Persistent scissored target (skipped by hoistScratchPrePasses); auto-bypasses on >4096px, rotation, or backdrop"
  }
  row gap=2.0 align=center {
    blur: chip "Optional ComputeROIBlur" sub="Pixel-snapped CopyROI (blur / backdrop)" color=yellow detail="Inserted only when blur, progressive blur, or backdrop effects exist"
    plan: box "RDGPlan (0 steady allocs)" sub="7 pass kinds -> GPU encoder" accent fill=solid detail="GPUCull, MainRender, LayerPush, LayerPop, ScratchGroup, ComputeROIBlur, Export"
  }
}

scene#e -> comp#w id=w_in style=signal
comp.tbdr -> tbdr#n id=w_tbdr use=tbdr_w
comp.imr -> imr#n id=w_imr use=imr_w
comp.cache -> cache#n id=w_cache use=cache_w
tbdr#s -> blur#n:0.25 id=w_tb_b use=tbdr_w
imr#s -> blur#n:0.75 id=w_im_b use=imr_w
cache#s -> plan#n id=w_ca_p use=cache_w
blur#e -> plan#w id=w_plan style=signal

@step "1. TBDR Memoryless (MainFB Tile SRAM)" focus=[scene, comp, tbdr, blur, plan] wires=[w_in, w_tbdr, w_tb_b, w_plan] caption="Applies only when parentMemless is true, depth <= 4, uncached, and unblurred; children of non-memoryless RTs route to offscreen targets (d870e852)."
@step "2. IMR L2 Scratch & Nested Per-Group RT" focus=[scene, comp, imr, blur, plan] wires=[w_in, w_imr, w_im_b, w_plan] caption="Shelf-packs top-level layers in a 2 MiB L2 atlas, isolates nested or non-memoryless child layers into scissored RTs, and hoists pre-passes ahead of MainRender."
@step "3. Persistent Static Layer Cache (64-LRU)" focus=[scene, comp, cache, plan] wires=[w_in, w_cache, w_ca_p] caption="Scissored persistent targets with 64-entry LRU eviction; CacheScaled resamples across [0.5x, 2.0x] and skips descendant passes on hit."
```

### 5.3 Adaptive CPU vs GPU Culling and Partial Dirty Rects

Before compiling `RDGPlan`, L1 resolves exact scissored damage and selects CPU vs. GPU visibility culling:

- **Partial dirty rect resolution (`ResolveActiveDirtyRects`):** Expands `DirtyGrid` rects against any intersecting `LayerOp` bounds (including `BlurRadius * 3` blur halos), quantizes to physical pixels, iteratively merges overlapping rects so scissored passes never double-blend translucent pixels, and falls back to full-frame rendering once merged area reaches `55%` of the framebuffer.
- **Adaptive culling (`SelectSceneCullMode`, `internal/rt/dirty.go`, `internal/gfx/scene/cull.go`):**
  - During **active continuous motion** (`s.motionActive.Load()`, covering scroll, spring, pan, and follow-up animations) with `>= 256` items (`PanGPUMinItems`), Etch immediately chooses **`CullGPU`**.
  - On **TBDR** GPUs (`caps.MemorylessStencil` → `DefaultTBDRThresholds`), scenes stay on zero-alloc **`CullCPU`** (`CPUDrawListBuilder`, emitting Pass A opaque indices, Pass B draw indices, and PSO buckets) for partial frames with `estVisible <= 1000` and full frames with `estVisible < 1000 || totalItems < 1000`.
  - On **IMR** GPUs (`DefaultIMRThresholds`), partial frames stay on **`CullCPU`** up to `5000` estimated visible items (`1000` strict full-frame).
  - Above those thresholds, RDG prepends `RDGPassGPUCull`, letting GPU compute shaders cull items into indirect draw buffers.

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

```lineform inspector
@title "L3 Kit, System Services, Native Hatches, and Zero-CGO (c0) Substrate"
@port_labels

@style up { color=cyan style=signal }
@style down { style=signal accent }

col gap=1.5 align=center {
  row gap=1.6 align=stretch {
    kit: box "L3 kit/* (7 pkgs)" sub="Headless · public-only\nNo internal/* or etch" color=accent fill=dots detail="control, edit, collection, nav, overlay, pane, focus — strictly public APIs"
    sys: box "sys/* (13) + i18n" sub="Menus, dialogs, shell,\nclipboard, input, watch" color=blue detail="13 portable system service packages plus compiled ICU i18n catalogs"
    nat: box "native/{macos,win,linux}" sub="Build-tagged hatches\nStubs on other OSes" color=cyan detail="Zero-build-tag OS escape hatches (macOS Glass/Dock, Win Mica/JumpList, Linux Vulkan/DMA-BUF)"
  }
  row gap=2.0 align=center {
    l2ui: box "L2 ui (Retained UI)" sub="Scopes, layout, focus, a11y" color=blue detail="Retained SoA arena UI bridging into etch Window and Flyout host"
    main: bus "etch Main-Thread Bridge (LockOSThread · RunOnMain / PostOnMain)" size=[31, 2.2] accent ports=[
      { id="ui", side=w, label="host", along=0.5 },
      { id="sys", side=n, label="goroutine-safe", along=0.32 },
      { id="nat", side=n, label="handles", along=0.76 },
      { id="mac", side=s, label="darwin", along=0.18 },
      { id="win", side=s, label="win32", along=0.5 },
      { id="lin", side=s, label="wayland", along=0.82 }
    ] detail="Marshals all public etch and sys/* calls onto the OS-locked main thread"
  }
  c0: group "Zero-CGO (CGO_ENABLED=0) Platform Bindings" fill=hatch dir=lr gap=1.4 padding=0.9 {
    mac: box "macOS (darwin)" sub="c0 thunks + purego\nAppKit · Metal · CoreText" detail="Zero-CGO c0 ABI thunks and purego for AppKit, Metal, CoreText"
    win: box "Windows" sub="c0 .s/.go + purego\nWin32 · D3D12 · DWrite · UIA" detail="Zero-CGO assembly thunks and purego for Win32, Direct3D 12, DirectWrite, UIA"
    lin: box "Linux (Wayland)" sub="wlx + godbus + c0\nVulkan · xdg-shell · Portal" detail="Pure-Go Wayland wlx, godbus XDG portals, and c0 Vulkan bindings (Wayland-only)"
  }
}

kit#s -> l2ui#n "public only" use=down
l2ui#e -> main.ui
sys#s -> main.sys use=up
nat#s -> main.nat use=up
main.mac -> c0.mac#n use=down
main.win -> c0.win#n use=down
main.lin -> c0.lin#n use=down
```
