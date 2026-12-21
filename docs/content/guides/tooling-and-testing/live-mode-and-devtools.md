+++
title = "Live Mode and DevTools Workbench"
nav_title = "Live Mode and DevTools"
description = "Two-process etch dev --live Scene Host architecture, Tier 0–3 hot reload, StateVault preservation, Reload Diff overlay, DevTools Workbench tabs, and DevWarning diagnostics."
+++

# Live Mode and DevTools Workbench

`go tool etch dev` :badge[cmd/etch]{variant="info"} :badge[DevTools]{variant="accent"} supports two modes: **Standard** (Build-Before-Swap with one-shot `ETCH_DEV_STATE` handover) and **Always-Live (`--live`)**, which splits OS window/GPU ownership (**Process A**) from your Go app (**Process B**) for **zero-flicker reloads**, instant **Tier 0** scalar literal hot-patching, in-memory **`StateVault`** preservation, and the built-in DevTools Workbench.

## Standard vs. Always-Live Mode

| Feature | `go tool etch dev` | `go tool etch dev --live` |
| :--- | :--- | :--- |
| **Window and GPU lifetime** | Recreated per rebuild (Build-Before-Swap) | Persistent in Process A — focus preserved |
| **Tier 0 literal hot-patch** | No | Yes (`int`, `float`, `string`, `bool` in ms) |
| **Token hot-patch (`--watch-tokens`)** | Yes | Yes |
| **State handover** | `ETCH_DEV_STATE` JSON file (3s TTL) | Process A `StateVault` (16 MiB/val, 64 MiB cap) |
| **DevTools Workbench (:kbd[F12])** | No (`etch ctl` only) | Yes (`Elem`, `L1`, `Perf`, `Ctrl`, `Vault`, Picker) |
| **Reload Diff (`--live-diff` / :kbd[f])** | No | Yes (flashes changed regions for 1.8s) |
| **`screenshot` and Frame Scrubber** | No | Yes |

::callout
+++
type = "tip"
title = "Open DevTools"
+++
Run `go tool etch dev --live`, then press :kbd[F12] (:kbd[Cmd+Opt+I] macOS, :kbd[Ctrl+Shift+I] Windows/Linux) or click the floating **Live Status Pill**.
::

## Two-Process Timeline (`etch dev --live`)

```lineform
title "Two-Process Live Mode: Tier 0 Instant Patch vs. Tier 1 Build-Before-Swap"

lanes ticks=[] {
  phase "Tier 0: Instant Patch (~ms)" from=0 to=4.2 accent
  phase "Tier 1: Build-Before-Swap" from=4.4 to=10.0

  lane save "File Save" {
    s1: bar "Literal edit" from=0 to=1.6 detail="Scalar literal change (padding, color, spring)"
    s2: bar "Struct / WGSL" from=4.4 to=6.2 detail="Structural *.go or *.etch.wgsl edit"
  }
  lane watch "Watcher / tier0" {
    w1: bar "tier0 diff" from=0.8 to=2.6 detail="AST scalar diff — no recompile"
    w2: bar "go build (staging)" from=5.0 to=7.4 detail="Background compile into staging binary"
  }
  lane app "Process B (App)" {
    b1: bar "devparam patch" from=1.8 to=3.6 accent detail="Patches live parameter slot in memory"
    b2: bar "StateVault" from=6.6 to=8.0 detail="Snapshots reactive state before swap"
    b3: bar "Swap & restore" from=8.0 to=9.4 accent detail="Clean Process B swap restoring StateVault"
  }
  lane host "Process A (Host)" {
    a1: bar "Redraw (~ms)" from=2.8 to=4.2 fill=solid detail="Immediate zero-flicker redraw"
    a2: region "Pin last frame" from=5.2 to=8.0 detail="OS window and GPU stay alive behind Building… pill"
    a3: bar "ETCHFRM2 + diff" from=8.2 to=10.0 fill=solid detail="Presents new frame with 1.8s Reload Diff flash"
  }
}

save.s1 -> watch.w1 style=signal
watch.w1 -> app.b1 style=signal
app.b1 -> host.a1 style=signal
save.s2 -> watch.w2 style=signal
watch.w2 -> app.b2 style=dashed
app.b2 -> app.b3 style=signal
app.b3 -> host.a3 style=signal

step "Tier 0: scalar literal hot-patch" focus=[save.s1, watch.w1, app.b1, host.a1]
step "Tier 1: background build & zero-flicker swap" focus=[save.s2, watch.w2, app.b2, app.b3, host.a2, host.a3]
```

- **Persistent host:** Process A owns the OS window, swapchain, and GPU device; on compile errors the previous frame stays pinned behind an error overlay.
- **SHM ring (`ETCHFRM2`):** Process B writes frames into a double-buffered `mmap` ring (`8 MiB` per slot default, falling back to inline IPC if oversized).
- **1:1 VSync backpressure:** A 32-byte `FrameReady` triggers main-thread decode/present in Process A, which replies with a 56-byte `FrameAck` carrying decode/render/present timings and `BufferAge`.
- **RPC proxying:** Native menus, OS flyout windows, clipboard calls, and window ops are proxied from Process B to Process A over the same IPC channel.

## Hot Reload Tiers

The watcher polls every `120ms` (debounced `120ms`) and routes saves to the cheapest tier:

| Tier | Trigger | Action |
| :--- | :--- | :--- |
| :badge[Tier 0 No-op]{variant="tip"} | Comments or formatting-only Go edits (`--live`) | Logged and skipped; no compile or swap. |
| :badge[Tier 0 Patch]{variant="tip"} | Scalar literals (`int`, `uint`, `float`, `string`, `bool`) or `--watch-tokens` JSON | Dispatches `devparam patch` or `token apply` over `ctl`; immediate redraw, no compile. |
| :badge[Tier 1 Swap]{variant="info"} | Structural Go edits, `go.mod`/`go.sum`, `*.etch.wgsl`, `locales/*.json` | Regenerates shaders/locales if changed, builds staging binary, snapshots `StateVault`, swaps Process B. |
| :badge[Tier 2 Recreate]{variant="warning"} | Window-level structural change or explicit rebuild | Process A recreates the surface/window while retaining `StateVault`. |
| :badge[Tier 3 Reset]{variant="danger"} | Native/host files (`.m`, `.mm`, `.c`, `.h`, `.metal`, raw `.wgsl`, `.hlsl`) or `internal/devhost/`, `internal/gpu/`, `internal/os/`, `gfx/` | Invalidates Tier 0 overlay, clears `StateVault`, cold rebuilds. |

### Tier 0 Literal Hot-Patching

Enabled by default under `--live` (disable with `--no-tier0`), `cmd/etch/internal/tier0` requires zero manual annotations:

1. Typechecks your main module via `go list -export -deps -json` and `go/types`, then generates a `go build -overlay` replacing eligible scalar literals with indexed `DevParam` slots.
2. On save, `Engine.DiffFiles` compares AST tokens: identical structure + scalar-only delta dispatches `devparam patch`; structural changes promote automatically to Tier 1.

Reset patched slots manually with `go tool etch ctl devparam reset`.

### `*.etch.wgsl` Shader and Locale Loop Suppression

- Application **`*.etch.wgsl`** files run as **Tier 1** (`go tool etch shaders` using `.etch/cache/shaders`), unlike raw engine `.wgsl` files (**Tier 3**). On WGSL compile error, Process B stays alive and Process A shows a **Shader Compile Error** banner with the line number.
- After regenerating `shaders*_gen.go` or `catalog_gen.go`, the supervisor suppresses watcher events containing only those generated files for **2 seconds** to prevent double-build loops.

### Design Token Hot-Patching (`--watch-tokens`)

```bash
go tool etch dev --live --watch-tokens theme/tokens.json
```

Edits merge and push via `token apply <json>` in milliseconds with zero rebuilds.

## State Preservation (`StateVault`)

- Non-flyout [`etch.Window`](../core/app-and-windows.md) instances key by `WindowOptions.StateKey` (or auto `__dev_win_<id>`).
- **Standard mode:** one-shot `ETCH_DEV_STATE` JSON file (read and deleted on startup, `3s` restore TTL).
- **Live mode:** Process A in-memory **`StateVault`** (`etch.win.<key>`, `etch.state.<key>`), capped at **16 MiB per value / 64 MiB total**.
- **Cold reset:** press :kbd[R] in `etch dev`, run `go tool etch ctl vault clear`, click **Clear** in the **Vault** tab, or pass `--no-reload-state`.

## Live Status Pill and Reload Diff

Process A draws a draggable **Live Status Pill** in the host compositor overlay (never alters app layout): **Live** (emerald), **Building…** with timer (amber), **Synced** with duration (ice blue), plus live **`Jank N`** and amber **`Warn N`** badges whenever frame-budget outliers or runtime `DevWarning`s occur. Click the pill to toggle DevTools, or click the **`Warn N`** badge in the Workbench header / `Perf` subbar to jump straight to the Warnings section (`Ctrl` tab; also shown inline in the `Perf` timeline view when active).

With `--live-diff` (or :kbd[f]), Process A FNV-64 hashes `GPUScene` primitives across reloads, classifies **`added`** / **`modified`** / **`removed`**, merges boxes within 10 DIP (capped at 16), and flashes them for **1.8s**.

## Built-In DevTools Workbench

### Shortcuts and Mount Modes

| macOS | Windows / Linux | Action |
| :--- | :--- | :--- |
| :kbd[F12] / :kbd[Cmd+Opt+I] | :kbd[F12] / :kbd[Ctrl+Shift+I] | Toggle DevTools Workbench |
| :kbd[Cmd+Shift+C] | :kbd[Ctrl+Shift+C] | Toggle Element Picker crosshair |
| :kbd[Cmd+R] / :kbd[F5] | :kbd[Ctrl+R] / :kbd[F5] | Refresh active tab telemetry |
| :kbd[Cmd+W] | :kbd[Ctrl+W] | Close DevTools Workbench |
| :kbd[Esc] | :kbd[Esc] | Exit Scrubber, dismiss toast, or clear jump banner |

Cycle placement via the toolbar button or `go tool etch ctl mount`: **`in_window` (`In`)**, **`attached_panel` (`Wing`, macOS default)**, or **`detached_window` (`Win`)**.

### Primary Tabs

| Tab | What It Shows |
| :--- | :--- |
| **Elements (`Elem`)** | L2 `ui.Root` / L1 surface / L0 GPU scene tree, search filter, layout badges, callsites toggle; right pane shows box model, clipped rects, a11y, flex/grid, rebuild counts, and live overrides (`Pad`, `Gap`, `W`, `H`, `Radius`, `Opacity`, `Bg`, `Hidden`) with Go export. |
| **L1 Runtime (`L1`)** | Cards for **Pacer** (Hz, P95, cold wakes), **Wakeups** (residency, wake reason, dirty bits, timers), **Hit Router** (regions, hover/press/focus, cursor), **Motion** ([`ChannelBank`](../motion/motion.md) tracks, hover leases), and **SceneStore** (segments, dirty ranges/area). |
| **Perf (`Perf`)** | 7 sub-tabs listed below. |
| **Controls (`Ctrl`)** | External `etch ctl` feed, env simulator (dark, RTL, high contrast, reduce motion, DPI, locale including `en-XA`/`ar-XB`), motion clock (`pause`/`0.1x`/`0.25x`/`1x`/step), overlay masks, Layout/Idle audits + explicit on-demand GPU-vs-Software Parity audit, and `DevWarning` list. |
| **Vault (`Vault`)** | Vault key count, retained bytes, namespace chips (`etch.win.*`, `etch.state.*`) with two-step Clear, plus live color/float design tokens. |

### `Perf` Sub-Tabs

| Sub-Tab | Signal | Behavior |
| :--- | :--- | :--- |
| **Timeline** | Frame phases | Zoomable bar chart of Input, Animate, Build, Layout, Compile, GPU Encode/Present, Access + Process A host timings. |
| **Scrubber** | `capture snap` | Freezes a captured L0 `GPUScene` + `RDGPlan` to scrub draw items (`0..N`) and RDG spans (`0..M`) live. |
| **Jank** | Budget outliers | Correlates frames over `16.67ms` with wake reason, root rebuilds, dirty scopes, damage, blur passes, GC pauses, and host timings. |
| **X-Ray** | RDG and pools | Compiled RDG passes (blend, mask, TBDR memoryless), 12 scene/channel counters (`CullMode`, `ScratchRTBytes`, `BufferAgeHits`, etc.), and scope attributions. |
| **Pixel** | `(x, y)` X-Ray | Final RGBA/hex, covering `GPUScene` primitives in paint order, and L2 hit stack (`TestID` and label). |
| **Tasks** | [`ui.Task`](../core/roots-scopes-and-state.md) | Active/historical goroutines: scope ID, key, status, cancel reason, age, restarts, leak suspects, callsite. |
| **Atlas** | Memory and heaps | UMA pools, glyph/color/shape atlas pages, image residency, hit regions, UI arena bytes, and Go heap. |

## Programmatic Diagnostics (`ui.Root.Dev()`)

`(*ui.Root).Dev()` returns a zero-allocation `ui.DevRoot` wrapper. When `ETCH_DEV` and `ETCH_PROBE_ADDR` are unset, callsite capture, warning tracking, and `DevItemToNode` emission are skipped with zero overhead.

```go [dev_diagnostics.go]
dv := root.Dev()
dv.SetDiagnostics(true)
dv.SetCallsites(true)

nodes := dv.TreeSnapshot()
if id, ok := dv.Pick(120, 48); ok {
	fmt.Println("hit node:", id)
}

diag := dv.Diagnostics()
fmt.Printf("warnings=%d scope_rebuilds=%d\n", len(diag.Warnings), diag.ScopeRebuilds)

dv.ClearAllOverrides()
dv.ClearTaskHistory()

if err := dv.AuditParity(2); err != nil {
	log.Printf("parity mismatch: %v", err)
}
```

### Runtime `DevWarning` Codes

Enabled automatically in `etch dev --live` and `ui/uitest` (or via `dv.SetDiagnostics(true)`):

| Code | Trigger | Fix |
| :--- | :--- | :--- |
| `layout_cycle` | `OnLayout` state write exceeded 3 relayout passes in one frame | Guard `State.Set` so unchanged bounds do not re-trigger. |
| `constraint_conflict` | `MinW > MaxW`, `MinH > MaxH`, or `NaN`/`Inf` bounds | Keep bounds ordered and finite. |
| `duplicate_ref` | Same `*ui.Ref` attached to multiple nodes in one build | Use one `ui.Use[ui.Ref](c)` or embedded `ui.Ref` field per node. |
| `duplicate_use_key` | Duplicate `ui.Use` key under one parent in a scope | Pass distinct `ui.Key(...)` or wrap in `ui.For` / `ui.Scope`. |
| `hook_type_mismatch` | Conditional `ui.Use` / `ui.UseState` / `ui.Task` shifted a positional slot onto another type | Keep retained slots unconditional (or bundle into one `ui.Use[T](c)` struct) or guard branches with `ui.Key(...)`. |
| `duplicate_key` | Duplicate sibling `ui.NodeKey` under one parent | Use unique stable keys in `ui.For` / `ui.Key`. |
| `l2_anim_heavy_scope` | Observed `Channel.Observe(c)` rebuilt root scope (`> 20` nodes) or heavy child scope (`> 32` nodes, or `> 20` nodes & `> 500 µs`) for `≥ 3` consecutive animated frames | Bind visuals in L1 (`Bind()`, `ui.Mix`, `ShaderOpts.UniformChannels`, `Animate`); confine unavoidable `Channel.Observe(c)` to a tiny leaf `ui.Scope` (`≤ 20` nodes). |
| `frequent_root_rebuild` | Root scope (`> 32` nodes) rebuilt `≥ 10` times in `250 ms` without input or resize (e.g. `State.Set` / `WakeAfter` frame loop) | Move animations to L1 channels and isolate dynamic updates in narrow `ui.Scope` / `ui.Memo` boundaries. |

## Appendix: `ETCHFRM2` Wire Format

:::accordion
::accordion-item{title="Internal 6-section SHM frame layout (unstable internal format)"}
Process B writes frames to the `8 MiB`/slot `mmap` ring in 6 sections:

- **Sec 0 (`SecHeader`, 168 B):** Magic `"ETCHFRM2"`, version `2`, flags (`Opaque`, `Release`, `HasDevNodes`, `HasRes`, `FullReset`), `FrameSeq`, `SnapGen`, `TimestampNS`, layout dims, scale, clear color, directory.
- **Sec 1 (`SecScenePools`):** Flat pools (`Items`, `Bounds`, `Params`, `Transforms`, `Clips`, `Glyphs`, `GlyphMetrics`, `Curve*`, `Brushes`, `GradStops`, `CustomBindings`, `Patches`, dirty ranges).
- **Sec 2 (`SecLayersSpans`):** `LayerOps`, `Spans`, `DirtyRects`, `CompositorLayers`, `OverlayLayers`, `Anchors`.
- **Sec 3 (`SecTelemetry`):** `ItemCount`, `ActiveChannels`, `ActiveInteractiveLeases`, `BufferAgeHits`, `CullMode`, `RDGMode`, `ScratchRTBytes`, channel samples.
- **Sec 4 (`SecDevItemToNode`):** GPU item index → L2 `ui.NodeID` map (omitted in release frames).
- **Sec 5 (`SecResources`):** Incremental atlas/image/external-texture deltas (stripped in Process A's 64-frame / 8 MiB `.etch-snap` history ring).
::
:::
