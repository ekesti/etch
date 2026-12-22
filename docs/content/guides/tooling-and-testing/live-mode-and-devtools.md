+++
title = "Live Mode and DevTools Workbench"
nav_title = "Live Mode and DevTools"
description = "Two-process etch dev --live Scene Host architecture over ETCHFRM2 SHM, Tier 0–3 hot reload with 2s codegen suppression, StateVault preservation, Reload Diff, and DevTools Workbench workflows."
+++

# Live Mode and DevTools Workbench

`go tool etch dev` :badge[cmd/etch]{variant="info"} :badge[DevTools]{variant="accent"} runs in two modes: **Standard** (Build-Before-Swap with a short-lived `ETCH_DEV_STATE` file handover) and **Always-Live (`--live`)**, which separates OS window and GPU ownership (**Process A**) from your Go application (**Process B**) for zero-flicker reloads, instant Tier 0 scalar hot-patching, persistent `StateVault` memory, and the GPU-rendered DevTools Workbench.

For complete CLI flags, DevTools shortcuts, tab/sub-tab inventories, `ui.DevRoot` methods, all 8 `DevWarning` codes, and the 6-section `ETCHFRM2` wire spec, see the [CLI Reference](/reference/tooling/cli), [Diagnostics and DevTools Reference](/reference/tooling/diagnostics), and [`etch ctl` Reference](/reference/tooling/ctl#etchfrm2-live-shm-protocol-summary).

## Standard vs Always-Live Mode

| Capability | `go tool etch dev` | `go tool etch dev --live` |
| :--- | :--- | :--- |
| **Window and GPU lifetime** | Recreated on every rebuild | Persistent in Process A — focus stays intact |
| **Tier 0 scalar hot-patch** | No | Yes (`int`, `uint`, `float`, `string`, `bool` in ms) |
| **State handover** | One-shot `ETCH_DEV_STATE` JSON (`3s` TTL) | Process A `StateVault` (`16 MiB/val`, `64 MiB` total) |
| **DevTools Workbench (:kbd[F12])** | No (`etch ctl` only) | Yes (`Elem`, `L1`, `Perf`, `Ctrl`, `Vault`, Picker) |
| **Reload Diff, `screenshot`, Scrubber** | No | Yes (`--live-diff` / :kbd[f], offscreen PNG, L0 scrub) |

::callout
+++
type = "tip"
title = "Open DevTools"
+++
Launch `go tool etch dev --live`, then press :kbd[F12] (:kbd[Cmd+Opt+I] on macOS, :kbd[Ctrl+Shift+I] on Windows and Linux) or click the floating **Live Status Pill**.
::

## Two-Process Reload Timeline

In `--live` mode, saving a scalar literal skips compilation completely, while structural edits compile into a staging binary in the background while Process A keeps the previous frame pinned on screen:

```lineform inspector
@title "Two-Process Live Mode: Tier 0 Instant Patch vs Tier 1 Build-Before-Swap"

lanes {
  phase "Tier 0: Instant (~ms)" from=0 to=2.5 accent
  phase "Tier 1: Build-Before-Swap" from=2.7 to=6.0

  save: lane "File Save" {
    s1: bar "Literal" from=0 to=0.9 detail="Scalar literal change (padding, color, spring)"
    s2: bar "Go / WGSL" from=2.7 to=3.7 detail="Structural *.go or *.etch.wgsl edit"
  }
  watch: lane "Watcher" {
    w1: bar "tier0 diff" from=0.5 to=1.5 detail="AST scalar diff — no recompile"
    w2: bar "go build" from=3.2 to=4.5 detail="Background compile into staging binary"
  }
  app: lane "Process B" {
    b1: bar "devparam" from=1.1 to=2.0 accent detail="Patches live DevParam slot in memory"
    b2: bar "Vault" from=4.1 to=4.9 detail="Snapshots reactive state before swap"
    b3: bar "Swap" from=4.9 to=5.6 accent detail="Clean Process B swap restoring StateVault"
  }
  host: lane "Process A" {
    a1: bar "Redraw" from=1.7 to=2.5 fill=solid detail="Immediate zero-flicker redraw"
    a2: region "Pin frame" from=3.3 to=4.9 detail="Window and GPU stay alive behind Building… pill"
    a3: bar "SHM+diff" from=5.1 to=6.0 fill=solid detail="Presents new frame with 1.8s Reload Diff flash"
  }
}

save.s1 -> watch.w1 -> app.b1 -> host.a1 style=signal
save.s2 -> watch.w2 style=signal
watch.w2 --> app.b2
app.b2 -> app.b3 -> host.a3 style=signal

@step "Tier 0: scalar literal hot-patch" focus=[save.s1, watch.w1, app.b1, host.a1]
@step "Tier 1: background build & zero-flicker swap" focus=[save.s2, watch.w2, app.b2, app.b3, host.a2, host.a3]
```

## Process A and Process B Transport

Process B never touches the native OS window or swapchain directly. Instead, it writes serialized L0 scenes into a double-buffered `ETCHFRM2` shared-memory ring (`8 MiB` per slot by default, falling back to inline IPC if a frame exceeds slot capacity) and synchronizes 1:1 with VSync via tiny control frames:

```lineform inspector
@title "Process A / B: ETCHFRM2 SHM Ring, VSync Ack & RPC Proxy"
@port_labels

@style shm_path { color=cyan }
@style rpc_path { color=magenta }

col gap=1.6 align=center {
  frm: group "ETCHFRM2 Frame (6 Binary Sections in SHM Slot)" padding=0.45 {
    pkt: packet {
      Hdr: 4 color=blue badge="168B" detail="SecHeader: magic ETCHFRM2, frame seq, flags (FullReset), viewport DIP & scale"
      Pools: 5 color=cyan badge="L0" detail="SecScenePools: GPUScene rects, paths, text runs, clips, transforms, shaders"
      Layers: 5 color=cyan badge="RDG" detail="SecLayersSpans: layer headers and compiled RDG render-pass spans"
      Telem: 4 color=green badge="96B" detail="SecTelemetry: 8 probe.Phase durations, scope rebuilds, dirty-grid stats"
      DevID: 4 color=yellow badge="Pick" detail="SecDevItemToNode: L0 draw item to L2 NodeID table for Scrubber & Element Picker"
      Res: 4 color=magenta badge="Img" detail="SecResources: delta-encoded image, font, and custom WGSL resource uploads"
    }
  }
  row gap=1.3 align=center {
    b: group "Process B (App)" padding=0.45 {
      col gap=1.4 align=stretch {
        enc: box "ETCHFRM2 Writer" sub="L2 + L1 Scene" color=blue detail="Serializes retained GPUScene pools, RDG layers, telemetry, and resources into 6 binary sections"
        rpc_b: box "Host RPC Client" sub="menus · clip · win" use=rpc_path detail="Forwards native menu, flyout, clipboard, and window mutations to Process A"
      }
    }
    col gap=1.6 align=stretch {
      shm: store "SHM Ring (mmap)" sub="2 × 8 MiB slots" size=[8.4, 3.4] accent detail="Double-buffered shared memory ring; falls back to inline MsgFrame if payload > slot size"
      ipc: bus "Local IPC" sub="Ready · Ack · RPC" size=[8.8, 3.6] fill=solid ports=[
        { id="rdy", side=w, label="32B", along=0.25 },
        { id="rpc_in", side=w, label="RPC", along=0.75 },
        { id="ack", side=e, label="56B", along=0.25 },
        { id="rpc_out", side=e, label="RPC", along=0.75 }
      ] detail="Unix socket / loopback control plane carrying 32B FrameReady, 56B FrameAck, and OS RPCs"
    }
    a: group "Process A (Scene Host)" padding=0.45 {
      col gap=1.0 align=stretch {
        gpu: box "Window & GPU" sub="decode · diff" accent detail="Owns OS window & GPU swapchain; decodes SHM slot and renders 1.8s Reload Diff"
        vlt: store "StateVault" sub="16 / 64 MiB" fill=hatch detail="Preserves etch.win.* and etch.state.* across Tier 1 & Tier 2 Process B swaps"
        dt: box "DevTools Proxy" sub="F12 · OS APIs" use=rpc_path detail="Runs GPU DevTools Workbench and executes proxied native OS calls"
      }
    }
  }
}

frm.pkt#s --> shm#n "slot layout" style=dashed color=cyan
b.enc#e -> shm#w "write" style=signal accent
shm#e -> a.gpu#w "decode" style=signal accent
b.enc#s -> ipc.rdy "Ready" style=signal use=shm_path
a.gpu#s -> ipc.ack "Ack" style=dashed use=shm_path
b.rpc_b#e <-> ipc.rpc_in style=signal use=rpc_path
ipc.rpc_out -> [a.vlt#w, a.dt#w] style=signal use=rpc_path

@step "1. Scene encode to SHM" focus=[b.enc, shm, frm.pkt] wires=[b.enc->shm, frm.pkt->shm] caption="Process B encodes the 6-section ETCHFRM2 frame into the next 8 MiB SHM slot (inline fallback if larger)."
@step "2. 1:1 VSync Ack backpressure" focus=[b.enc, shm, ipc, a.gpu] wires=[b.enc->ipc.rdy, shm->a.gpu, a.gpu->ipc.ack] caption="A 32B FrameReady wakes Process A to decode and present; Process A replies with a 56B FrameAck (timings + BufferAge)."
@step "3. OS & StateVault RPC proxy" focus=[b.rpc_b, ipc, a.vlt, a.dt] wires=[b.rpc_b->ipc.rpc_in, ipc.rpc_out->a.vlt, ipc.rpc_out->a.dt] caption="Native menus, flyouts, clipboard, window ops, and StateVault snapshots proxy over the same IPC channel."
```

- **1:1 VSync backpressure:** A 32-byte `FrameReady` wakes Process A's main thread to decode and present; Process A returns a 56-byte `FrameAck` reporting host queue/decode/render/present timings and `BufferAge`.
- **Transparent OS proxying:** Native menus, OS flyout windows, clipboard reads/writes, and window mutations forward from Process B to Process A over the same IPC channel.
- **Persistent error safety:** If a Tier 1 build fails, Process A keeps the previous frame alive behind a compile-error overlay until the next clean save.

## Hot-Reload Tiers and Codegen Loop Suppression

The file watcher polls and debounces on a `120ms` window, filters out self-generated codegen writes for **2 seconds**, and routes every remaining edit to the cheapest reload tier:

- **Tier 0 No-op and Literal Patch (`--live`, disable via `--no-tier0`):** Formatting or comment-only edits do nothing. When only scalar literals (`int`, `uint`, `float`, `string`, `bool`) change, `cmd/etch/internal/tier0` diffs the Go AST against its `go build -overlay` slots and sends `devparam patch` over `ctl` — zero compilation, zero annotations. Reset live literal overrides anytime with `go tool etch ctl devparam reset`.
- **Design token hot-patching (`--watch-tokens`):** Editing a watched JSON token file merges and pushes `token apply` in milliseconds without triggering a Go rebuild.
- **Tier 1 Process Swap + 2-second suppression:** Structural `.go` changes, `go.mod`/`go.sum`, `*.etch.wgsl` shaders, and `locales/*.json` catalogs run `etch shaders` / `etch i18n gen` if needed, compile a staging binary, snapshot `StateVault`, and swap Process B. After writing `shaders*_gen.go` or `catalog_gen.go`, the supervisor ignores watcher events containing only those generated files for **2 seconds** so codegen never triggers a second build. If a `.etch.wgsl` shader fails to compile, Process B stays running and Process A displays a **Shader Compile Error** banner with the line number.
- **Tier 2 Window Recreate:** Window-level surface changes recreate the native surface (`FrameFlagFullReset`) in Process A while keeping `StateVault` intact.
- **Tier 3 Cold Reset:** Editing native or engine host code (`.m`, `.mm`, `.c`, `.h`, `.metal`, raw `.wgsl`, `.hlsl`, or `internal/devhost/`, `internal/gpu/`, `internal/os/`, `gfx/`) invalidates the Tier 0 overlay, clears `StateVault`, and performs a cold rebuild.

## State Preservation, Status Pill, and Reload Diff

- **`StateVault` persistence:** Non-flyout [`etch.Window`](/guides/core/app-and-windows) instances key state by `WindowOptions.StateKey` (or auto `__dev_win_<id>`). Under `--live`, Process A holds `etch.win.*` and `etch.state.*` in memory (`16 MiB` per value, `64 MiB` cap) across Tier 1 and Tier 2 reloads. Trigger a cold reset anytime with :kbd[R] in the `etch dev` terminal, `go tool etch ctl vault clear`, **Clear** in the **Vault** tab, or `--no-reload-state`.
- **Live Status Pill:** Process A draws a draggable compositor pill (never affects app layout) showing **Live**, **Building…**, or **Synced**, alongside live **`Jank N`** and amber **`Warn N`** badges. Clicking the pill toggles DevTools; clicking **`Warn N`** jumps directly to active `DevWarning` diagnostics.
- **Reload Diff (`--live-diff` or :kbd[f]):** Process A FNV-64 hashes `GPUScene` primitives across swaps, classifies **added**, **modified**, and **removed** regions, merges boxes within `10 DIP` (capped at 16), and highlights them for `1.8s` so visual regressions jump out immediately.

## Working in the DevTools Workbench

The Workbench mounts either docked beside your window (`attached_panel` / `Wing`, macOS default), embedded (`in_window` / `In`), or detached (`detached_window` / `Win`) — cycle via the toolbar button or `go tool etch ctl mount`:

1. **Inspect and tweak live layout (`Elem` + Element Picker):** Press :kbd[Cmd+Shift+C] (:kbd[Ctrl+Shift+C]) to pick any node under the cursor, inspect its box model, flex/grid metadata, clip rect, accessibility properties, and rebuild counts, then dial transient overrides (`Pad`, `Gap`, `W`, `H`, `Radius`, `Opacity`, `Bg`, `Hidden`) and copy the generated Go snippet back into code.
2. **Profile frames, GPU passes, and pixels (`Perf`):** Use **Timeline** to break frame cost across all 8 `probe.Phase` stages (`Input`, `Animate`, `Build`, `Layout`, `Compile`, `GPUEncode`, `GPUPresent`, `Access`) plus Process A host timings; freeze a frame in **Scrubber** to step L0 draw items (`0..N`) and RDG spans (`0..M`); correlate outliers in **Jank**; inspect RDG passes and pools in **X-Ray**; explain any coordinate's final RGBA and hit stack in **Pixel**; and audit goroutines/memory in **Tasks** and **Atlas**.
3. **Simulate environments and run audits (`Ctrl`, `L1`, `Vault`):** Flip dark mode, RTL, DPI scale, reduce-motion, high-contrast, or pseudo-locales (`en-XA`, `ar-XB`) live; pause or step the `ChannelBank` motion clock; trigger Layout, Idle, and on-demand GPU-vs-Software Parity audits; inspect L1 `Pacer`/`Wakeups`/`Hit`/`SceneStore` telemetry; and inspect or clear `StateVault` keys and live design tokens.

See the [Diagnostics and DevTools Reference](/reference/tooling/diagnostics#keyboard-shortcuts) for every keyboard shortcut, mount mode, tab, and sub-tab.

## Programmatic Inspection (`root.Dev()`)

When writing custom dev panels or test assertions in Go, `(*ui.Root).Dev()` returns a zero-allocation `ui.DevRoot` facade (no-op with zero overhead in production builds where `ETCH_DEV` and `ETCH_PROBE_ADDR` are unset):

```go [dev_diagnostics.go]
dv := root.Dev()
dv.SetDiagnostics(true)
dv.SetCallsites(true)

if id, ok := dv.Pick(120, 48); ok {
	fmt.Println("hit node:", id)
}

diag := dv.Diagnostics()
fmt.Printf("warnings=%d scope_rebuilds=%d\n", len(diag.Warnings), diag.ScopeRebuilds)

if err := dv.AuditParity(2); err != nil {
	log.Printf("incremental parity mismatch: %v", err)
}
```

Runtime `DevWarning` diagnostics (all 8 codes) are enabled automatically under `etch dev --live` and `ui/uitest`. See the single-source-of-truth [Runtime `DevWarning` Codes](/reference/tooling/diagnostics#runtime-devwarning-codes-all-8) for every trigger condition and fix, or jump to [Troubleshooting](/guides/tooling-and-testing/troubleshooting) for symptom-first triage.
