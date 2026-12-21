+++
title = "Automation, Control Plane, and Probing (etch ctl)"
nav_title = "Probing"
description = "etch ctl live control-plane reference: sessions, UI tree inspection, pixel X-Ray, synthetic input, audits, perf probing, screenshots, chain pipelines, rule triggers, and debugging recipes."
+++

# Automation, Control Plane, and Probing (`etch ctl`)

`go tool etch ctl` :badge[cmd/etch]{variant="info"} :badge[JSON IPC]{variant="tip"} drives any Etch app exposing a local control server over line-delimited JSON IPC — the exact same local-only protocol used by the DevTools Workbench, with zero idle overhead.

## Architecture

```lineform
title "etch ctl & DevTools Local JSON IPC Architecture"

row gap=2.6 align=center {
  col gap=1.8 align=stretch {
    cli: box "etch ctl" detail="CLI, CI pipelines, and autonomous coding agents"
    dt: box "DevTools" detail="Interactive Workbench UI over the same local IPC protocol"
  }
  ipc: bus "Local JSON IPC" accent detail="Unix domain socket or loopback 127.0.0.1 TCP (non-loopback refused)"
  srv: box "ctl Server" fill=solid detail="Zero goroutines and zero allocations when ETCH_PROBE_ADDR is unset"
  group app "Running App" badge="LOCAL ONLY" {
    col gap=1 align=stretch {
      tree: box "UI Tree & Hit" detail="tree, pick, pixel inspection and synthetic input"
      probe: box "Probe & Motion" detail="jank telemetry, audit rules, and motion clock"
      shot: box "Offscreen PNG" detail="Deterministic software screenshot capture"
      vault: box "State & Env" fill=hatch detail="StateVault, design tokens, and live i18n overrides"
    }
  }
}

cli -> ipc style=signal
dt -> ipc style=dashed
ipc -> srv style=signal
srv -> app.tree style=signal
srv -> app.probe style=signal
srv -> app.shot style=signal
srv -> app.vault style=signal
```

## Connecting and Persistent Flags

```text
go tool etch ctl [--addr <addr>] [--json] [--timeout <dur>] [--no-color] <command> [args...]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--addr` | auto-discovered | Unix socket path or loopback TCP (`127.0.0.1:PORT`, `localhost:PORT`). Non-loopback hosts are refused. |
| `--json` | `false` | Emit raw single-line JSON envelopes (`{"ok":true,"data":...}`). |
| `--timeout` | command default | Override dial/command timeout (e.g. `5s`, `30000ms`). |
| `--no-color` | `false` | Disable ANSI formatting in human output. |

Auto-discovery order when `--addr` is omitted: `ETCH_DEV_CTL` / `ETCH_PROBE_ADDR` → `.etch-dev.addr` in CWD → active session registry (`go tool etch ctl sessions`).

Standalone (non-`etch dev`) opt-in:

```bash [probe-standalone.sh]
ETCH_PROBE_ADDR=127.0.0.1:9229 ETCH_PROBE=default go run ./cmd/myapp
```

When neither `ETCH_DEV_CTL` nor `ETCH_PROBE_ADDR` is set, the server does not start (`0` goroutines, `0` bytes).

### Agent / CI Verification Gate

:::steps
::step{title="Launch a probe-enabled session"}
Use `go tool etch dev --live ./cmd/myapp` (required for `screenshot` and `capture`) or an ephemeral loopback port:

```bash [launch-probe.sh]
ETCH_PROBE_ADDR=127.0.0.1:0 ETCH_PROBE=default go run ./cmd/myapp &
```

Discover the bound address via `go tool etch ctl --json --no-color sessions`.
::

::step{title="Run a single-round-trip verification chain"}
`chain` exits `1` if any step fails:

```bash [verify-gate.sh]
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id open-settings' \
  'wait_idle_ms 3000' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out ci-artifacts/settings.png'
```
::
:::

## Command Reference

### Session and Server

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `sessions` | `sessions` | List discovered dev/probe sessions (PID, mode, app, CWD, socket). |
| `ping` | `ping` | Check control server connectivity. |
| `status` | `status` | Probe mask, overlay, epoch, frames, wakeups, root rebuilds, jank, `warnings_count` / `warning_codes` / `top_warning`, trigger/capture state, GPU/runtime stats. |
| `diag` | `diag` | One-shot bundle combining `status`, `env`, `l1`, `audit`, and `jank bundle`. |
| `windows` | `windows` · `windows resize <w> <h> [id]` | List open windows or resize target window in DIPs. |
| `capabilities` | `capabilities` | Report endpoint features (`live_host`, `attached_panel`, `frame_capture`, `explain_pixel`, `state_vault`, `screenshot`, `chain`, `rules`) and commands. |
| `commands` | `commands` | List registered protocol commands. |
| `session` | `session reload-prepare [noquit] \| reload-clear \| quit [reloading]` | Snapshot/clear dev reload state or exit cleanly. |
| `raw` | `raw <command> [args...]` | Send a protocol line verbatim without flag rewriting. |

### UI Inspection

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `tree` | `tree [--filter <s>] [--depth <N>] [--max-children <N>] [-i] [--flat]` | Dump retained `ui.Root` tree. `-i` opens interactive TTY navigator (highlights live node). |
| `node` | `node get <id> \| focus <id> \| override [get\|set <json>\|clear] \| reset <id> \| clear` | Inspect `DevNodeInfo`, focus (`0` blurs), or apply transient overrides (`bg`, `opacity`, `pad`, `gap`, `w`, `h`, `radius`, `hidden`). |
| `pick` | `pick <x> <y>` | Hit-test DIP coordinates and return topmost alive `ui.NodeID` + `DevNodeInfo`. |
| `highlight` | `highlight <node-id\|off>` | Highlight node bounds in the live overlay. |
| `focus` | `focus` | Inspect focused node, router state, text editing, IME, modal stack, bounds. |
| `pixel` | `pixel <x> <y>` | **Explain Pixel:** final RGBA/hex, covering `GPUScene` primitives in paint order, and L2 hit stack. |
| `l1` | `l1` | L1 `Surface`, `Pacer`, [`ChannelBank`](../motion/motion.md), `Hit` router, `Probe`, and `SceneStore`. |
| `xray` | `xray [now\|last\|list\|dump [id]\|clear\|arm]` | Live GPU pools, `ChannelBank`, compiled `RDG` passes; `--live` captures/dumps L0 snapshots. |
| `tasks` | `tasks [--limit <N>\|clear]` | Inspect/clear active and historical [`ui.Task`](../core/roots-scopes-and-state.md) goroutines and leak suspects. |
| `warnings` | `warnings [--limit <N>\|clear]` | Inspect/clear deduplicated runtime `DevWarning` diagnostics. |
| `callsites` | `callsites [on\|off\|status]` | Toggle Go `file:line` callsite tracking (enabling triggers full rebuild). |

```bash [node-override.sh]
go tool etch ctl node override set '{"node_id":42,"bg":"#1E293B","pad":[12,16,12,16],"radius":10}'
go tool etch ctl node override clear 42
```

### Interactive Input (`input`)

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `click` | `input click <x y \| --node ID \| --test-id ID \| --text SUBSTR>` | Move, primary press, and release. |
| `rclick` | `input rclick <x y \| selector>` | Secondary (right) click. |
| `dblclick` | `input dblclick <x y \| selector>` | Rapid double-click (`Clicks: 1`, then `2`). |
| `hover` | `input hover <x y \| selector>` | Move pointer to coordinates or node center. |
| `type` | `input type <text>` | OS-order key + text events (ASCII, `\n` → Enter, `\t` → Tab, batched Unicode/CJK/emoji). |
| `key` | `input key <spec>` | Key press/chord (`Enter`, `Escape`, `primary+s`, `cmd+shift+k`, `CmdOrCtrl+N`, `ctrl++`). |
| `scroll` | `input scroll <x> <y> <dx> <dy>` · `scroll <dx> <dy> [--at x,y\|selector]` | Wheel delta; negative deltas pass verbatim without `--`. |
| `drag` | `input drag <x1> <y1> <x2> <y2> [--steps N]` | Press, interpolate moves, release. |
| `log` | `input [log [--limit N\|clear]]` | Show/clear recent input dispatch log with hit stack and outcome. |

::callout
+++
type = "tip"
title = "Top-level shortcuts"
+++
`click`, `rclick`, `dblclick`, `hover`, `type`, `key`, `scroll`, `drag`, and `when` also work directly under `go tool etch ctl` (e.g., `go tool etch ctl click --test-id save-btn`).
::

### Trace Recording (`trace`)

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `start` | `trace start` | Record input events and frames. |
| `stop` | `trace stop [-o <file.json>]` | Stop and emit trace JSON (`{"events":[...],"frames":[...]}`). |
| `status` | `trace status` | Active flag and recorded event count. |
| `replay` | `trace replay <file.json\|json>` | Replay a recorded trace into the running app. |
| `clear` | `trace clear` | Clear the in-memory trace buffer. |

Feed recorded JSON into `go tool etch trace export` (Perfetto), `go tool etch trace gen-test` ([`ui/uitest`](./testing-with-uitest.md)), or `go tool etch dev --replay`.

### Audits

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `audit` | `audit [all]` | Run combined `layout`, `idle` (and `parity` when supported). |
| `layout` | `audit layout` | Flag `invalid_bounds`, `zero_size`, `parent_overflow` (> 1.5 DIP), and `clipped_empty`. |
| `idle` | `audit idle` | Verify idle or list blockers (`channels`, `hover_leases`, `dirty_scopes`, `tasks`, `timers`). |
| `parity` | `audit parity` | Diff incremental render against fresh software rebuild (`maxDelta=2`). |

### Performance and Probing

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `perf` | `perf [reset]` | Performance summary (P50/P95/max totals, per-phase breakdown) plus `warnings_count`, `warning_codes`, and `top_warning` (alias of `summary`). |
| `summary` | `summary [reset]` | P50/P95/max totals, per-phase breakdown, and `warnings_count` / `warning_codes` / `top_warning`; `reset` clears accumulators. |
| `frames` | `frames [sinceSeq] [--limit N]` | Recent `FrameRecord` entries (default ring: 256). |
| `jank` | `jank [sinceSeq] [--limit N]` · `jank bundle [limit]` | Sticky jank outliers (cap 32) or correlated `JankBundleResult` with phases, wake, scopes, blurs, GC, and host timings. |
| `buckets` | `buckets [sinceSec] [--limit N]` | Per-second aggregated telemetry buckets. |
| `scopes` | `scopes [sinceSeq] [--limit N]` | Scope rebuild attributions with label, trigger, and callsite. |
| `spans` | `spans [sinceSeq] [--limit N]` | Custom probe span stats and recent records. |
| `memory` | `memory [--gc\|gc]` | Atlas, image, hit-region, residency tier, UI arena, and Go heap (`--gc` runs `runtime.GC()` first). |
| `probe` | `probe status \| mask \| overlay \| trigger \| capture \| inputs \| reset \| release` | Live telemetry bitmask (`off`/`default`/`all`/CSV), overlays (`damage`/`clips`/`rebuilds`/`layout`/`hits`/`all`), incident triggers, capture rings. (`mask` and `overlay` work top-level.) |
| `stream` | `stream [interval-ms] [since-seq]` | NDJSON telemetry stream (default `250ms`, clamped `[50ms, 5000ms]`). |

### Capture and Automation

#### `screenshot` (alias `shot`)

Available under `go tool etch dev --live`. Writes `/tmp/etch-shot-<ms>.png` if neither `-o` nor `--inline` is passed; returns dimensions, scale, backend, bytes, SHA-256, `frame_seq`, and encode duration.

```text
go tool etch ctl screenshot [out.png] [-o|--out <path>] [--inline]
  [--backend <auto|metal|vulkan|software>] [--crop <x,y,w,h>] [--crop-px <x,y,w,h>]
  [--node <id>] [--pad <dip>] [--scale <f>]
```

::callout
+++
type = "note"
title = "Software backend by default"
+++
Omitting `--backend` clones the latest `ETCHFRM2` scene off the main thread and renders via `rt.NewOffscreenRenderer("software", ...)` for deterministic CI readback without disturbing the live swapchain. `--backend auto` (or `metal`/`vulkan`/`d3d12`) tries GPU readback first and falls back to software.
::

#### `capture` (Live Host L0 Scrubber)

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `list` | `capture list` | List recorded L0 `GPUScene` + `RDGPlan` captures. |
| `snap` | `capture snap` | Capture the current frame immediately. |
| `scrub` | `capture scrub <id> [maxItems [maxSpans]]` | Freeze viewport on capture drawn up to `maxItems`/`maxSpans`. |
| `scrub exit` | `capture scrub exit \| off` | Resume live rendering. |

#### `chain`

Runs a sequential/conditional pipeline server-side in one round-trip (default timeout `15s`, max `120s`, max nesting depth `4`). Exits `1` if `ChainResult.OK == false`.

```bash [chain-example.sh]
go tool etch ctl chain [--file spec.json] [--spec '<json>'] [--continue-on-error] [--var k=v] [--timeout 30s] <step>...
```

- **Action kinds:** `cmd`, `wait_ms`, `wait_frames`, `wait_idle_ms`, `wait_until` (`cmd`, `predicate`, `timeout_ms`, `interval_ms`).
- **Control flow:** `if` / `unless` predicates over `prev`, `steps.<id>`, `vars`, `trigger`, `frame`, `seq`; `{{...}}` templates; `on_error: "stop" | "continue"`.

#### `rule` (and `when` shortcut)

Installs zero-allocation compiled trigger rules watching `frame`, `input`, `scope`, or `poll` telemetry and running a `ChainStep` pipeline on match.

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `add` | `rule add [--file f \| <json> \| --on <expr> --do <step>...]` | Flags: `--event`, `--poll-cmd`, `--poll`, `--id`, `--name`, `--post-frames`, `--debounce`, `--cooldown`, `--cooldown-frames`, `--once`, `--max`, `--include-cold`, `--disabled`, `--wait [timeout]`. |
| `when` | `when <expr> --do <step>...` | Top-level shorthand for `rule add --on <expr> --do ...`. |
| `list` / `get` | `rule list \| get <id>` | Inspect rules, enabled state, fire/drop counts. |
| `enable` / `disable` | `rule enable <id> \| disable <id>` | Toggle without deleting. |
| `remove` / `clear` | `rule remove <id> (rm, del) \| clear` | Delete one or all rules. |
| `history` | `rule history [id] [limit]` | Recent fire records (ring capacity: 64). |
| `test` / `wait` | `rule test <id> (fire) \| wait <id> [timeout]` | Trigger manually or block up to `120s` (default `10s`). |

Predicates support `&&`/`and`, `||`/`or`, `!`/`not`, `==`, `!=`, `>`, `>=`, `<`, `<=`, `~=`, `%`, `every N`, and duration suffixes (`ns`, `us`, `ms`, `s`):

::param-field{name="Frame predicate fields" type="frame event"}
`total_ms`, `budget_ms`, `jank`, `root_rebuild`, `full_damage`, `draws`, `instances`, `rebuilt_scopes`, `upload_bytes`, `damage_rects`, `blur_passes`, `wake` (`input`/`motion`/`dirty`/`env`/`resize`/`explicit`), `item_count`, `active_channels`, `scratch_rt_bytes`, `phase.{input,animate,build,layout,compile,gpu_encode,gpu_present,render,access}_ms`.
::

::param-field{name="Input predicate fields" type="input event"}
`input.duration_ms`, `input.kind`, `input.outcome`, `input.x`, `input.y`, `input.hit_node`, `input.has_hit`, `input.needs_l2`, `input.hover_changed`, `input.press_changed`, `input.focus_changed`.
::

::param-field{name="Scope predicate fields" type="scope event"}
`scope.id`, `scope.frame`, `scope.reason` (`dirty_scope`, `env_change`, `state_mutation`, `structural_watch`, `root_fallback`).
::

### Environment and Overrides

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `env` | `env [get] \| set <k=v...> \| <key> <val\|reset> \| reset` | Override `dark`, `rtl`, `scale`, `text-scale`, `reduce-motion`, `high-contrast`, `locale`, `access`. |
| `motion` | `motion [status] \| pause \| resume \| scale <f> \| step [dur] \| reduced <on\|off> \| reset` | Control `ChannelBank` clock (`step` defaults to `16.67ms`). |
| [`i18n`](../platform-and-system/i18n-and-localization.md) | `i18n [status] \| locale <tag\|reset>` | Inspect catalogs or switch live locale (`zh-Hans`, `en-XA`, `ar-XB`, `reset`). |
| `token` | `token [list] \| set <name> <hex\|float> \| apply '<json>'` | Live color/float token overrides without rebuild. |
| `devparam` | `devparam patch '<json>' \| reset` | Apply or clear Tier 0 scalar literal slots. |
| `mount` | `mount [get] \| set '<MountConfig json>'` | DevTools placement (`in_window`, `attached_panel`, `detached_window`, `edge`, `open`, `width`, `height`). |
| `vault` | `vault [list\|clear]` | List or clear persisted Process A `StateVault` entries. |

## Debugging Recipes

### 1. Diagnose a Jank Spike

```bash [recipe-jank.sh]
go tool etch ctl callsites on
go tool etch ctl probe mask add phases,jank,attribution,gpu
go tool etch ctl jank bundle --limit 5
go tool etch ctl scopes --limit 20

# Or auto-capture the next frame > 20ms
go tool etch ctl when 'total_ms > 20ms' --once \
  --do 'capture snap' \
  --do 'jank bundle 1' \
  --do 'screenshot -o jank-frame.png' \
  --wait 30s
```

### 2. Step Motion Clocks Frame-by-Frame

```bash [recipe-motion.sh]
go tool etch ctl motion pause
go tool etch ctl click --test-id toggle-drawer
go tool etch ctl motion step 16ms && go tool etch ctl screenshot -o frame-01.png
go tool etch ctl motion step 16ms && go tool etch ctl screenshot -o frame-02.png
go tool etch ctl motion status
go tool etch ctl motion reset
```

### 3. Pixel X-Ray and Node Crop

```bash [recipe-pixel.sh]
go tool etch ctl pixel 340 128
go tool etch ctl pick 340 128
go tool etch ctl xray
go tool etch ctl screenshot --node 42 --pad 8 -o node-42.png
```

### 4. CI Smoke Gate

```bash [recipe-ci-smoke.sh]
go tool etch ctl --json chain --timeout 20s \
  'input click --test-id new-note-btn' \
  'input type "Release Checklist"' \
  'input key Enter' \
  'wait_idle_ms 3000' \
  'audit layout' \
  'audit idle' \
  'screenshot --out ci-artifacts/new-note.png' \
  | jq '{ok: .data.ok, executed: .data.executed, layout_issues: .data.steps[4].data.issues | length, idle: .data.steps[5].data.idle}'
```

### 5. Record Trace to Perfetto or `ui/uitest`

```bash [recipe-trace.sh]
go tool etch ctl trace start
# interact with app
go tool etch ctl trace stop -o flows/edit-note.json
go tool etch trace export flows/edit-note.json -o flows/edit-note.perfetto.json
go tool etch trace gen-test flows/edit-note.json -o edit_note_replay_test.go --pkg notes_test --name replayEditNote
```
