+++
title = "Diagnostics and DevTools Reference"
nav_title = "Diagnostics & DevTools"
description = "Single source of truth for ui.DevRoot, all 8 runtime DevWarning codes, audit layout/idle/parity issue codes, probe frame phases/masks/overlays, and DevTools Workbench tabs and shortcuts."
+++

# Diagnostics and DevTools Reference

`ekesti.dev/etch/ui` (`DevRoot`) · :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"} :badge[Zero Idle Overhead]{variant="tip"}

Single source of truth for Etch's programmatic diagnostics (`(*ui.Root).Dev()`), all **8** runtime `DevWarning` codes, all `audit` issue/blocker codes, the **8** `probe.Phase` frame stages, and the built-in `--live` DevTools Workbench.

## Frame Phases and `DevWarning` Provenance Map

```lineform inspector
@title "Frame Phases & DevWarning Provenance Map"
@port_labels

@style pipe { color=cyan style=signal }
@style prov { color=yellow style=dashed }

row gap=2.6 align=start {
  ph: group "Frame Pipeline (8 Phases)" badge="ORDER" gap=0.75 align=stretch {
    in: box "1. Input" sub="PhaseInput" detail="Pointer/key hit-test in L1 Router; wakes L2 only on NeedsL2"
    bld: box "2. Build (L2)" accent sub="PhaseBuild" ports=[
      { id="warn", side=e, label="5 warns", along=0.5 }
    ] detail="Runs dirty ui.Scope/Memo/For builders and reconciles arena nodes"
    lay: box "3. Layout (L2)" accent sub="PhaseLayout" ports=[
      { id="warn", side=e, label="audit", along=0.5 }
    ] detail="Measure/Arrange with scope-local relayout and up to 3 OnLayout passes"
    anim: box "4. Animate (L1)" color=cyan sub="PhaseAnimate" ports=[
      { id="warn", side=e, label="guard", along=0.5 }
    ] detail="Steps ChannelBank springs/transitions/tweens/scrolls and hover leases"
    cmp: box "5. Compile (L0)" color=blue sub="PhaseCompile" detail="DirtyGrid resolve, CPU/GPU cull mode, and RDGCompiler plan"
    gpu: box "6–7. GPU Render" color=blue sub="Encode + Present" ports=[
      { id="warn", side=e, label="parity", along=0.5 }
    ] detail="Exposed as phase.gpu_encode_ms, gpu_present_ms, and phase.render_ms"
    ax: box "8. Access" color=green sub="PhaseAccess" detail="Throttled 100ms accessibility tree flush during continuous motion"
  }
  diag: group "Diagnostics & Audit Provenance" badge="DEV / UITEST" gap=0.9 align=stretch {
    w_bld: record "Build DevWarnings (5)" color=yellow detail="Emitted during L2 builder execution and reconciliation" {
      duplicate_ref: "ui/ref.go"
      duplicate_use_key: "ui/scope.go"
      hook_type_mismatch: "ui/scope.go"
      duplicate_key: "ui/reconcile.go"
      frequent_root_rebuild: "ui/dev_diag.go"
    }
    w_lay: record "Layout Warnings & Audit" color=yellow detail="Emitted during layoutPass (>3 OnLayout passes) and ctl audit layout" {
      layout_cycle: "ui/build.go"
      constraint_conflict: "ui/layout.go"
      audit_layout: "4 issue kinds"
    }
    w_anim: record "Motion Guard & Idle Audit" color=cyan detail="Detects L2 Channel.Observe abuse and non-idle blockers" {
      l2_anim_heavy_scope: "ui/dev_diag.go"
      audit_idle: "5 blocker kinds"
    }
    w_gpu: record "GPU Parity & Live Probes" color=blue detail="Offscreen pixel parity and L0 frame telemetry" {
      audit_parity: "GPU vs Software"
      ctl_probes: "jank · xray · pixel"
    }
  }
}

ph.in -> ph.bld -> ph.lay -> ph.anim -> ph.cmp -> ph.gpu -> ph.ax use=pipe
ph.bld.warn --> diag.w_bld#w use=prov
ph.lay.warn --> diag.w_lay#w use=prov
ph.anim.warn --> diag.w_anim#w color=cyan style=dashed
ph.gpu.warn --> diag.w_gpu#w color=blue style=dashed

@step "1. Build DevWarnings (5)" focus=[ph.in, ph.bld, diag.w_bld] wires=[ph.in->ph.bld, ph.bld.warn->diag.w_bld] caption="L2 build & reconciliation emit duplicate_ref, duplicate_use_key, hook_type_mismatch, duplicate_key, and frequent_root_rebuild."
@step "2. Layout Warnings & Audit" focus=[ph.lay, diag.w_lay] wires=[ph.bld->ph.lay, ph.lay.warn->diag.w_lay] caption="Layout flags layout_cycle (>3 OnLayout passes), constraint_conflict (Min>Max or NaN), and 4 ctl audit layout issue kinds."
@step "3. Motion Guard & Idle Audit" focus=[ph.anim, diag.w_anim] wires=[ph.lay->ph.anim, ph.anim.warn->diag.w_anim] caption="L1 animation stepping catches l2_anim_heavy_scope from Channel.Observe abuse and tracks 5 audit idle blocker kinds."
@step "4. GPU Parity & Live Probes" focus=[ph.cmp, ph.gpu, ph.ax, diag.w_gpu] wires=[ph.cmp->ph.gpu, ph.gpu->ph.ax, ph.gpu.warn->diag.w_gpu] caption="L0 render & present feed audit parity (GPU vs Software) alongside live jank, xray, and pixel probes."
```

## Runtime logging

Etch writes runtime diagnostics to stderr. Each line starts with the local time and a subsystem label, for example:

```text
  15:04:15  GPU warning: repeated device loss; using software rendering
```

Set `ETCH_LOG` to `debug`, `info`, `warn`, `error` or `off`. The default is `info`. For example, `ETCH_LOG=warn go tool etch dev --live` shows runtime warnings and errors without hiding build results or changing your app's logs.

To send Etch diagnostics to your own `log/slog` handler, call `etch.SetLogger` before starting the app:

```go
logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
    Level: slog.LevelWarn,
}))
etch.SetLogger(logger)
```

The handler controls filtering and formatting instead of `ETCH_LOG`. Each record has a `subsystem` attribute such as `gpu`, `text` or `updater`. Set `AddSource: true` in `slog.HandlerOptions` to include the file and line where Etch logged the event.

You can replace the logger while the app is running. `etch.SetLogger(nil)` restores the default stderr output. Etch leaves `slog.Default()` and the standard `log` package unchanged.

## Choosing a Diagnostic Surface

| Need | Surface | When Active |
| :--- | :--- | :--- |
| Fail CI on runtime invariant or performance faults | `tv.AssertNoDevWarnings(t)` / `tv.DevWarnings()` | Automatically on in [`ui/uitest`](/reference/tooling/uitest). |
| Inspect live warnings, layout/idle/parity audits, or callsites from scripts/agents | `go tool etch ctl warnings` · `audit all` · `perf` · `status` | Active under `etch dev`, `ETCH_DEV_CTL`, or `ETCH_PROBE_ADDR`. |
| Programmatic tree snapshot, hit pick, or parity check inside Go code | `root.Dev()` (`ui.DevRoot`) | Zero overhead until `SetDiagnostics(true)` / `SetCallsites(true)` or `ctl` attached. |
| Visual timeline, RDG X-Ray, frame scrubber, pixel inspector, live style overrides | DevTools Workbench (:kbd[F12]) | Built into `go tool etch dev --live`. |

## Programmatic API (`ui.DevRoot`)

`(*ui.Root).Dev()` returns a zero-allocation `ui.DevRoot` value wrapper. When `ETCH_DEV`, `ETCH_DEV_CTL`, and `ETCH_PROBE_ADDR` are unset and `SetDiagnostics(true)` has not been called, callsite capture, warning collection, and `DevItemToNode` emission are skipped with **zero overhead**.

```go [ui_dev_root.go]
type DevRoot struct { /* unexported */ }
func (v *Root) Dev() DevRoot

// All 12 exported methods on ui.DevRoot:
func (dv DevRoot) Diagnostics() DevDiagnostics
func (dv DevRoot) SetDiagnostics(on bool)
func (dv DevRoot) ClearDiagnostics()
func (dv DevRoot) SetCallsites(on bool)
func (dv DevRoot) CallsitesEnabled() bool
func (dv DevRoot) TreeSnapshot() []DevNodeInfo
func (dv DevRoot) Pick(x, y float32) (NodeID, bool)
func (dv DevRoot) FocusKey(key NodeKey, opts ...FocusOpts)
func (dv DevRoot) AuditParity(maxDelta float64) error
func (dv DevRoot) ClearNodeOverride(id NodeID)
func (dv DevRoot) ClearAllOverrides()
func (dv DevRoot) ClearTaskHistory()
```

### Key Method Contracts

| Method | Threading | Behavior |
| :--- | :--- | :--- |
| `SetDiagnostics(on bool)` | UI thread | Enables/disables both `DevWarning` recording and node callsite capture (`callsitesEnabled`). |
| `SetCallsites(on bool)` | UI thread | Toggles Go `file:line` callsite capture (skipping `ui` and `runtime` frames, preferring app code over `kit/*`). Setting `on = true` forces a full root rebuild so existing nodes gain callsites; `on = false` clears stored callsites. |
| `Diagnostics()` | Safe | Returns a copy of recorded `Warnings []DevWarning` and total `ScopeRebuilds uint64`. |
| `ClearDiagnostics()` | Safe | Clears recorded warnings, deduplication keys, driven-scope streaks, and frequent-root-rebuild ring timestamps. |
| `TreeSnapshot()` | UI thread | Returns depth-first `[]DevNodeInfo` for all live nodes (realizes deferred layout ancestors and includes virtual `AccessProvider` children with `Kind: "Virtual"`). |
| `Pick(x, y float32)` | UI thread | Hit-tests DIP `(x, y)` through L1 `HitIndex` and returns topmost alive `NodeID`. |
| `AuditParity(maxDelta float64)` | UI thread | Compares current renderer pixel readback against a fresh headless software rebuild (with `DisableTasks: true`). Returns `nil` if renderer does not implement `ReadbackRenderer`. |

### `ui.DevWarning` and `ui.DevDiagnostics`

```go [ui_dev_warnings.go]
type DevWarning struct {
	Kind       string `json:"kind"`
	Severity   string `json:"severity"`
	Key        string `json:"key"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
	NodeID     NodeID `json:"node_id,omitzero"`
	ScopeID    uint32 `json:"scope_id,omitzero"`
	Callsite   string `json:"callsite,omitempty"`
}

type DevDiagnostics struct {
	Warnings      []DevWarning
	ScopeRebuilds uint64
}
```

### `ui.DevNodeInfo`

```go [ui_dev_node_info.go]
type DevNodeInfo struct {
	ID             NodeID              `json:"id"`
	Parent         NodeID              `json:"parent,omitzero"`
	Key            uint64              `json:"key,omitzero"`
	Kind           string              `json:"kind"`
	Bounds         geom.RectF          `json:"bounds"`
	ScreenBounds   geom.RectF          `json:"screen_bounds,omitzero"`
	VisibleRect    geom.RectF          `json:"visible_rect,omitzero"`
	Portal         bool                `json:"portal,omitzero"`
	ScopeID        uint32              `json:"scope_id,omitzero"`
	SegmentID      uint64              `json:"segment_id,omitzero"`
	TransformIdx   uint16              `json:"transform_idx,omitzero"`
	LayerID        uint32              `json:"layer_id,omitzero"`
	Focused        bool                `json:"focused,omitzero"`
	Hovered        bool                `json:"hovered,omitzero"`
	Pressed        bool                `json:"pressed,omitzero"`
	Disabled       bool                `json:"disabled,omitzero"`
	HitTarget      bool                `json:"hit_target,omitzero"`
	PassThrough    bool                `json:"pass_through,omitzero"`
	Visible        bool                `json:"visible"`
	Deferred       bool                `json:"deferred,omitzero"`
	OverrideActive bool                `json:"override_active,omitzero"`
	Text           string              `json:"text,omitempty"`
	TestID         string              `json:"test_id,omitempty"`
	Role           input.AccessRole    `json:"role,omitzero"`
	RoleName       string              `json:"role_name,omitempty"`
	Label          string              `json:"label,omitempty"`
	Value          string              `json:"value,omitempty"`
	States         input.AccessStates  `json:"states,omitzero"`
	Actions        input.AccessActions `json:"actions,omitzero"`
	Pad            [4]float32          `json:"pad,omitzero"`
	Border         [4]float32          `json:"border,omitzero"`
	Gap            float32             `json:"gap,omitzero"`
	FlexDir        string              `json:"flex_dir,omitempty"`
	MainAlign      string              `json:"main_align,omitempty"`
	CrossAlign     string              `json:"cross_align,omitempty"`
	Clip           string              `json:"clip,omitempty"`
	HasBg          bool                `json:"has_bg,omitzero"`
	BgHex          string              `json:"bg_hex,omitempty"`
	Radius         [4]float32          `json:"radius,omitzero"`
	Opacity        float32             `json:"opacity,omitzero"`
	Scrollable     bool                `json:"scrollable,omitzero"`
	ScrollX        float32             `json:"scroll_x,omitzero"`
	ScrollY        float32             `json:"scroll_y,omitzero"`
	ContentW       float32             `json:"content_w,omitzero"`
	ContentH       float32             `json:"content_h,omitzero"`
	ChildCount     int                 `json:"child_count,omitzero"`
	RebuildCount   uint64              `json:"rebuild_count,omitzero"`
	ActiveTasks    int                 `json:"active_tasks,omitzero"`
	Callsite       string              `json:"callsite,omitempty"`
}
```

## Runtime `DevWarning` Codes (All 8)

Warnings are deduplicated per `DevWarning.Key` until `ClearDiagnostics()` (or `go tool etch ctl warnings clear`). They are surfaced in `ui.DevRoot.Diagnostics()`, `(*uitest.TestRoot).DevWarnings()` / `AssertNoDevWarnings(t)`, `etch ctl warnings`, `etch ctl status` / `perf` / `summary` (`warnings_count`, `warning_codes`, `top_warning`), and the DevTools **Live Status Pill** / **Header** `Warn N` badge.

| Code (`Kind`) | Source File | Exact Trigger & Thresholds | Fix |
| :--- | :--- | :--- | :--- |
| `layout_cycle` | `ui/build.go` | `OnLayout` callback mutated reactive state and triggered **`> 3` relayout passes** in one frame. | Guard `State.Set` inside `OnLayout` so unchanged bounds do not write back. |
| `constraint_conflict` | `ui/layout.go` | `MinW > MaxW`, `MinH > MaxH`, or `NaN` / `Inf` layout constraint value. | Ensure `Min <= Max` and guard inputs against `NaN`/`Inf`. |
| `duplicate_ref` | `ui/ref.go` | Same `*ui.Ref` bound via `.Ref(r)` to two different nodes in one build pass. | Allocate one `ui.Use[ui.Ref](c)` or embedded `ui.Ref` struct field per target node. |
| `duplicate_use_key` | `ui/scope.go` | Two `ui.Use` / `ui.UseState` calls in the same parent and scope collided on the same key. | Assign distinct `ui.Key(c, ...)` keys or wrap items in `ui.For` / `ui.Scope`. |
| `hook_type_mismatch` | `ui/scope.go` | Conditional `ui.Use`, `ui.UseState`, or `ui.Task` shifted a positional retained slot onto a different Go type (old slot is disposed). | Hoist retained slots unconditionally (or bundle into one `ui.Use[T](c)` struct), or wrap conditional branches in `ui.Key(c, ...)`. |
| `duplicate_key` | `ui/reconcile.go` | Two siblings under the same parent shared the same `ui.Key` / `ui.For` key. | Return unique, stable domain identifiers in `ui.For` / `ui.Key` (never slice indices). |
| `l2_anim_heavy_scope` | `ui/dev_diag.go` | Observed [`Channel.Observe(c)`](/reference/motion/specs-and-channels) rebuilt: **(a)** root scope (`scopeID == 1`) with **`> 20` nodes** on the 1st animated frame; OR **(b)** a child scope with **`> 32` nodes** OR (`> 20` nodes AND build duration **`> 500 µs`**) for **`>= 3` consecutive animated frames** (max inter-frame gap `250 ms`). Leaf scopes with `<= 20` nodes never warn. | Drive visuals in L1 (`Node.Bind()`, `ui.Mix`, `ShaderOpts.UniformChannels`, `Node.Animate`, `Node.Interactive`). Confine unavoidable `Channel.Observe(c)` (layout reflow, formatted text via `control.ObservedText`, or procedural `Canvas.Draw`) to a tiny leaf `ui.Scope` (`<= 20` nodes). |
| `frequent_root_rebuild` | `ui/dev_diag.go` | Root scope with **`> 32` nodes** rebuilt **`>= 10` times within `250 ms`** without input or resize (e.g. `State.Set` inside a `c.WakeAfter` timer loop or high-frequency `win.Update`). | Move animations to L1 channels and isolate live `State.Get(c)` reads inside narrow `ui.Scope` / `ui.Memo` boundaries. |

## Audit Issue Codes and Blockers

### `audit layout` (4 Issue Kinds — `ui/dev_audit.go`)

Skips hidden, collapsed, and deferred-layout subtrees. Each `ctl.LayoutIssue` reports `kind`, `node_id`, `test_id`, `label`, `detail`, `bounds`, optional `parent_bounds`, and `callsite`.

| Issue `kind` | Exact Detection Rule | Common Root Cause & Fix |
| :--- | :--- | :--- |
| `invalid_bounds` | `NaN` in `X`/`Y`/`W`/`H`, or `W < 0` or `H < 0`. | Unchecked math or `NaN` layout input (`constraint_conflict`). |
| `zero_size` | Interactive node (`nodeInteractIf != nil`, excluding `Scope`/`Spacer`) has `W <= 0 || H <= 0`. | Empty `ui.Box` (`Auto` = `0×0`), or `ui.Fill`/`Flex` inside an `Auto` parent without `MinW`/`MinH`. |
| `parent_overflow` | Non-portal, non-float child exceeds an **unclipped, non-scrolling** parent by **`> 1.5 DIP`** on any edge. | Missing `.Shrink(1)` on flex child (Etch defaults to `Shrink(0)`), or `ui.Pct(50)` instead of `ui.Pct(0.5)`. |
| `clipped_empty` | Visible interactive node (not inside any `.Scroll()` ancestor) has `bounds > 0` but `visibleRect.W <= 0 || H <= 0`. | Node pushed outside an enclosing clipped container or viewport. |

### `audit idle` (5 Blocker Kinds — `ui/dev_audit.go`)

`AuditIdleResult.Idle` is `true` iff `len(Blockers) == 0 && !needsBuild && !needsLayout`.

| Blocker `kind` | Counter Field (`AuditIdleResult` & `uitest.IdleStatus`) | Meaning |
| :--- | :--- | :--- |
| `channels` | `active_channels` / `ActiveChannels` | Active L1 motion/scroll channels stepping in `ChannelBank`. |
| `interactive_leases` | `active_interactive_leases` / `ActiveInteractiveLeases` | Active GPU interactive hover/press/focus spring leases. |
| `dirty_scopes` | `pending_scopes` / `PendingScopes` | Alive `ui.Scope`s marked dirty awaiting rebuild. |
| `tasks` | `active_tasks` / `ActiveTasks` | Running scope-bound `ui.Task` goroutines. |
| `timers` | `active_timers` / `ActiveTimers` | Armed non-disposed `c.WakeAfter` timers in the root timer heap. |

### `audit parity` (`ctl.AuditParityResult`)

Verifies incremental rendering against a fresh offscreen software rebuild (`maxDelta = 2` via `etch ctl audit parity`, `0` default via `tv.AssertAuditRebuildParity(t)`). Reports `ok`, `backend`, `viewport`, `scale`, `pixel_checked`, `max_delta`, `mismatch_pixels`, `total_pixels`, `mismatch_pct`, `first_mismatch_xy`, `got_rgba`, `want_rgba`, plus host sync health counters (`unrendered_overwrites`, `drawable_deferrals`, `render_errors`, `integrity_issues`).

## Probe Phases, Telemetry Masks, and Overlays

:badge[Internal]{variant="danger"} `internal/rt/probe` — exposed via `ETCH_PROBE`, `ETCH_PROBE_OVERLAY`, `etch ctl probe`, `etch ctl frames/perf/jank`, and DevTools `Perf`.

### Frame Phases (`probe.Phase` — 8 Stages)

| Enum | Wire Name | `ctl` Rule Field | Pipeline Work |
| :--- | :--- | :--- | :--- |
| `PhaseInput` | `input` | `phase.input_ms` | L1 hit routing and L2 input event dispatch. |
| `PhaseAnimate` | `animate` | `phase.animate_ms` | L1 `ChannelBank` stepping, in-place CPU pool patch, hover refresh. |
| `PhaseBuild` | `build` | `phase.build_ms` | L2 dirty `Scope`/`Memo`/`For` execution and arena reconciliation. |
| `PhaseLayout` | `layout` | `phase.layout_ms` | L2 measure/arrange, scope-local relayout, portal/anchor resolution, `OnLayout`. |
| `PhaseCompile` | `compile` | `phase.compile_ms` | Retained-segment emission, `DirtyGrid` resolve, cull mode selection, `RDGCompiler`. |
| `PhaseGPUEncode` | `gpu-encode` | `phase.gpu_encode_ms` | Command-buffer encoding and UMA/staged uploads (`phase.render_ms` = encode + present). |
| `PhaseGPUPresent` | `gpu-present` | `phase.gpu_present_ms` | Swapchain present / drawable submission. |
| `PhaseAccess` | `access` | `phase.access_ms` | Accessibility tree synchronization (throttled `100ms` during active motion). |

Under `etch dev --live`, `FrameAck` also supplies Process A `HostFrameTiming` (`host_decode_ns`, `host_render_app_ns`, `host_render_overlay_ns`, `host_present_ns`, `host_devtools_ns`, `host_queue_wait_ns`, `devtools_contended`).

### Probe Masks (`ETCH_PROBE` / `ctl probe mask`)

| Bit / Preset | Included Subsystems |
| :--- | :--- |
| `off` | Disabled (`0` ring allocations, single atomic check). |
| `frame` | Frame totals, wake reason, dirty mask, draws, uploads (ring cap 256). |
| `phases` | 8-stage `Phases` timing breakdown (implies `frame`). |
| `jank` | Sticky slow/skipped outlier ring (cap 32, default budget `16.67ms` / `RefreshPeriod`; excludes cold-resume and overlay frames; implies `frame`). |
| `attribution` | Wake/dirty histograms + `ScopeAttribution` ring (cap 256; implies `frame`). |
| `gpu` | 12 L0/RDG/ChannelBank telemetry counters (implies `frame`). |
| `memory` | Atlas/image/arena/heap `MemSample` ring (cap 64). |
| `input` | Pointer/key/focus/hit-test `InputRecord` ring (cap 128). |
| `spans` | Custom `SpanRecord` ring (cap 256) and `SpanTagStats`. |
| `default` | `frame | phases | jank | attribution | gpu | memory`. |
| `all` | `default | input | spans`. |

### GPU Debug Overlays (`ETCH_PROBE_OVERLAY` / `ctl probe overlay`)

Active overlay modes in `probe.ParseOverlayMode`: **`off`**, **`damage`** (dirty rects), **`rebuilds`** (scope rebuild hotspots), **`layout`** (node boxes), **`hits`** (hit-test regions), and **`all`**. Active overlays set `FrameFlagOverlayActive` so overlay overhead never pollutes jank counts.

## DevTools Workbench Reference (`etch dev --live`)

### Keyboard Shortcuts

| macOS | Windows / Linux | Action |
| :--- | :--- | :--- |
| :kbd[F12] / :kbd[Cmd+Opt+I] | :kbd[F12] / :kbd[Ctrl+Shift+I] | Toggle DevTools Workbench (`AllowInTextInput: true`). |
| :kbd[Cmd+Shift+C] | :kbd[Ctrl+Shift+C] | Toggle Element Picker crosshair. |
| :kbd[Cmd+R] / :kbd[F5] | :kbd[Ctrl+R] / :kbd[F5] | Refresh active tab telemetry. |
| :kbd[Cmd+W] | :kbd[Ctrl+W] | Close DevTools Workbench. |
| :kbd[Esc] | :kbd[Esc] | Exit L0 Scrubber, dismiss toast, or clear jump banner. |

### Mount Modes (`ctl mount`)

Cycle via the header button or `go tool etch ctl mount set`: **`in_window`** (`In`), **`attached_panel`** (`Wing`, macOS default when supported), or **`detached_window`** (`Win`).

### Live Status Pill

Process A draws a draggable overlay pill (zero impact on app layout): **Live** (emerald), **Building…** with timer (amber), **Synced** with duration (ice blue), plus live **`Jank N`** and amber **`Warn N`** badges. Clicking **`Warn N`** (in the pill, Workbench header, or `Perf` subbar) jumps directly to the Warnings section in **Controls** with a one-click **Back** jump banner.

### Primary Tabs (5)

| Tab | Compact Label | What It Inspects |
| :--- | :--- | :--- |
| **Elements** | `Elem` / `L2` | Switchable `L2` (`ui.Root`) / `L1` (scopes & segments) / `L0` (`GPUScene` spans & items) tree lenses, search filter, layout badges, callsites toggle; right inspector shows box model, visible/clipped rects, a11y, flex/grid pinning, rebuild counts, and live overrides (`Pad`, `Gap`, `W`, `H`, `Radius`, `Opacity`, `Bg`, `Hidden`) with Go code export. |
| **L1** | `L1` | Cards for **Pacer** (Hz, P95, cold wakes), **Wakeups** (residency tier, wake reason, dirty bits, active timers), **Hit Router** (regions, hover/press/focus, cursor), **Motion** (`ChannelBank` tracks & interactive leases), and **SceneStore** (segments, dirty ranges/area). |
| **Perf** | `Perf` / `Prf` | 7 sub-tabs listed below. |
| **Controls** | `Ctrl` / `Ctl` | External `etch ctl` activity feed, env simulator (dark, RTL, high contrast, reduce motion, DPI, locale incl. `en-XA`/`ar-XB`), motion clock (`pause`/`0.1x`/`0.25x`/`1x`/step), overlay masks, Layout/Idle/on-demand Parity audits, and `DevWarning` list. |
| **Vault** | `Vault` / `Vlt` | Process A `StateVault` key count, retained bytes (`16 MiB`/value, `64 MiB` total cap), namespace chips (`etch.win.*`, `etch.state.*`) with two-step Clear, plus live color/float design tokens. |

### `Perf` Sub-Tabs (7)

| Sub-Tab | Backing Command | Signal & Capabilities |
| :--- | :--- | :--- |
| **Timeline** | `frames`, `warnings` | Zoomable/pannable per-frame stacked phase chart (`Input`..`Access` + Process A host timings) and inline warnings banner when active. |
| **Scrubber** | `capture snap/scrub` | Freezes a captured L0 `GPUScene` + `RDGPlan` to scrub draw items (`0..N`) and RDG spans (`0..M`) live in the viewport. |
| **Jank** | `jank bundle` | Correlates frames over budget (`16.67ms`) with wake reason, root rebuilds, dirty scopes, damage, blur passes, GC pauses, and host timings. |
| **X-Ray** | `xray` | Compiled RDG passes (blend, mask, TBDR memoryless), 12 scene/channel counters (`CullMode`, `ScratchRTBytes`, `BufferAgeHits`, etc.), and scope attributions. |
| **Pixel** | `pixel <x> <y>` | Final RGBA/hex, covering `GPUScene` primitives in paint order, and L2 hit stack (`TestID`, label). |
| **Tasks** | `tasks` | Active and historical `ui.Task` goroutines: scope ID, key, status, cancel reason, age/duration, restarts, leak suspects, callsite. |
| **Atlas** | `memory` | GPU atlas pages/occupancy (`Mask`, `Color`, `Shape`), image cache bytes, hit regions, UI arena bytes, and Go heap. |

## Hard Invariants and Anti-Patterns

- **Never silence `l2_anim_heavy_scope` by turning off diagnostics:** Fix the root cause — bind visual motion in L1 (`Node.Bind()`, `ui.Mix`, `Node.Animate`) or wrap `Channel.Observe(c)` in a `<= 20`-node leaf `ui.Scope` (or `control.ObservedText`).
- **`SetCallsites(true)` is opt-in and triggers a full rebuild:** Avoid toggling callsites on in hot loops or production builds; enable it transiently during debugging (`go tool etch ctl callsites on`) or in `ui/uitest`.
- **Don't rely on `ETCH_PROBE_OVERLAY=all` while measuring jank:** Any non-`off` overlay sets `FrameFlagOverlayActive`, which intentionally suppresses jank recording so debug draw overhead does not skew frame-budget metrics.
- **Check `status` / `perf` `warnings_count` before profiling:** `etch ctl status` and `etch ctl perf` surface `warnings_count`, `warning_codes`, and `top_warning` directly so L2 performance faults (`l2_anim_heavy_scope`, `frequent_root_rebuild`) are spotted before chasing GPU micro-optimizations.
