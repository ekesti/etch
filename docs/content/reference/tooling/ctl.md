+++
title = "Control Plane Reference (etch ctl)"
nav_title = "Control Plane (ctl)"
description = "Exhaustive reference for go tool etch ctl: persistent flags, session discovery, all 36 commands and shortcuts, screenshot options, chain DSL, zero-alloc rule/when predicates, and ETCHFRM2 SHM summary."
+++

# Control Plane Reference (`etch ctl`)

`ekesti.dev/etch/cmd/etch` · :badge[JSON IPC]{variant="tip"} :badge[Local Only]{variant="accent"} :badge[Internal Wire]{variant="danger"}

`go tool etch ctl` drives any Etch process exposing a local control server over line-delimited JSON IPC — the exact same protocol used by the DevTools Workbench. When `ETCH_DEV_CTL` and `ETCH_PROBE_ADDR` are unset, the control server does not start (`0` goroutines, `0 B`).

## When to Use `etch ctl` vs. `ui/uitest`

| Need | Use `etch ctl` | Use [`ui/uitest`](/reference/tooling/uitest) |
| :--- | :--- | :--- |
| Inspect live GPU pools, RDG passes, pixel X-Ray, jank spikes | **Yes** (`xray`, `pixel`, `jank bundle`, `capture`) | No (CPU/headless test harness only) |
| Script real running app windows, hot-patch tokens/DevParams, capture screenshots | **Yes** (`chain`, `rule`/`when`, `screenshot`, `token`, `devparam`) | No |
| Deterministic unit/CI tests without a display server (especially Linux CI) | No (requires running app + display) | **Yes** (`BackendNoop` / `BackendSoftware`) |
| Record user session to convert into repeatable Go tests | **Yes** (`ctl trace start/stop` → `etch trace gen-test`) | Executes the generated replay helper |

## Invocation, Persistent Flags, and Session Discovery

```text
go tool etch ctl [persistent-flags] <command> [args...]
```

### Persistent and Output Flags

| Flag | Scope | Default | Behavior |
| :--- | :--- | :--- | :--- |
| `--addr <addr>` | `ctl` persistent | auto-discovered | Control endpoint: Unix socket path (`/path.sock`, `unix:///path.sock`) or loopback TCP (`127.0.0.1:PORT`, `localhost:PORT`, `tcp://127.0.0.1:PORT`). **Non-loopback hosts are refused.** |
| `--json` | `ctl` persistent | `false` | Emit raw single-line deterministic JSON envelopes (`{"ok":true,"data":...}` or `{"ok":false,"error":"..."}`). |
| `--timeout <dur\|ms>` | `ctl` persistent | command default | Override dial/command timeout (Go duration like `20s`, or bare integer milliseconds like `5000`). |
| `--no-color` | root persistent | `false` | Disable ANSI formatting in human output (also honors `NO_COLOR`). |
| `--limit <n>` | list commands | `20` (`0` = all) | Max rows for `frames`, `jank`, `scopes`, `spans`, `buckets`, `tasks`, `warnings`, `input log`. |
| `--depth <n>` | `tree` | Automatic | Max tree depth. Omit for automatic trimming on trees with more than 40 nodes; `0` means unlimited. |
| `--max-children <n>` | `tree` | Automatic | Max children per node. Omit for automatic trimming; `0` means unlimited. |
| `--filter <substr>` | `tree` | `""` | Filter nodes by kind, text, label, role, `test_id`, callsite, or id. |
| `-i`, `--interactive` | `tree` | `false` | Open interactive TTY tree navigator (highlights live node). |
| `--flat`, `--no-interactive` | `tree` | `false` | Force static trimmed tree output without indentation. |
| `-o`, `--out <file>` | `screenshot`, `trace stop` | — | Output file path. |

::callout
+++
type = "important"
title = "Session targeting uses --addr (no --target flag)"
+++
`etch ctl` does **not** have a `--target` flag. Target a specific running app session with `--addr <socket-or-127.0.0.1:PORT>` (discovered via `go tool etch ctl sessions`), and target a specific window ID in `windows resize <w> <h> [id]`.
::

### Auto-Discovery Precedence (When `--addr` Is Omitted)

1. `ETCH_DEV_CTL` environment variable
2. `ETCH_PROBE_ADDR` environment variable
3. `.etch-dev.addr` in current working directory
4. Active session registry matching current working directory (`go tool etch ctl sessions`, overridable via `ETCH_DEV_SESSIONS_FILE`)
5. `<os.TempDir()>/etch-dev.addr`

For standalone (non-`etch dev`) probing, launch with an ephemeral loopback port:

```bash [standalone-probe.sh]
ETCH_PROBE_ADDR=127.0.0.1:0 ETCH_PROBE=default go run ./cmd/myapp &
go tool etch ctl --json --no-color sessions
```

## Full Subcommand Reference

### 1. Session and Server

| Command | Usage | Behavior |
| :--- | :--- | :--- |
| `sessions` | `sessions` | List discovered live dev/probe sessions across CWDs (`PID`, `mode`, `addr`, `cwd`, `app`). |
| `ping` | `ping` | Check control server connectivity. |
| `status` | `status` | Returns `mask`, `mask_names`, `overlay`, `has_storage`, `epoch`, `frames`, `wakeups`, `root_rebuilds`, `jank_count`, `warnings_count`, `warning_codes`, `top_warning`, `trigger`, `capture`, `runtime`, and `telemetry`. |
| `diag` | `diag` | One-shot client bundle aggregating `status`, `env get`, `audit all`, and `jank bundle --limit 5` (plus any per-section errors). |
| `windows` | `windows` · `windows resize <w> <h> [id]` | List open windows & DIP geometry, or resize target window. |
| `capabilities` | `capabilities` | Reports host features (`live_host`, `attached_panel`, `frame_capture`, `explain_pixel`, `state_vault`, `screenshot`, `chain`, `rules`) and supported `commands`. |
| `commands` | `commands` | List all registered server commands. |
| `session` | `session reload-prepare [noquit] \| reload-clear \| quit [reloading]` | Snapshot/clear dev reload handover state or exit cleanly. Shorthands: `reload [stateFile]` and `quit`. |
| `raw` | `raw <command> [args...]` | Send a protocol line verbatim without CLI flag rewriting (persistent `--addr`/`--json`/`--timeout` apply before `<command>`). |

### 2. UI Inspection

| Command | Usage | Behavior |
| :--- | :--- | :--- |
| `tree` | `tree [--filter <s>] [--depth <N>] [--max-children <N>] [-i] [--flat]` | Dump retained `ui.Root` [`DevNodeInfo`](/reference/tooling/diagnostics#uidevnodeinfo) tree. |
| `node` | `node get <id> \| focus <id> \| override [get [id]\|set <json>\|clear [id]] \| reset <id> \| clear` | Inspect node, focus (`0` blurs), or apply transient overrides (`bg`, `opacity`, `pad`, `gap`, `w`, `h`, `radius`, `hidden`) with exportable Go snippet. |
| `pick` | `pick <x> <y>` | Hit-test DIP `(x, y)` and return topmost alive `node_id` + `DevNodeInfo`. |
| `highlight` | `highlight <node-id\|clear\|off>` | Highlight node bounds in the live host overlay. |
| `focus` | `focus` | Return `focused_node_id`, `router_focused`, `test_id`, `label`, `kind`, `role`, `text_editing`, `ime_active`, `modal_stack`, `bounds`, `screen_bounds`. |
| `pixel` | `pixel <x> <y>` | **Explain Pixel:** final `[R, G, B, A]` / hex, covering `GPUScene` primitives in top-down paint order (up to 24), and L2 hit stack (`l2_hit_ids`, `l2_top_testid`, `l2_top_label`). |
| `l1` | `l1` | Inspect L1 `Surface`, `Pacer`, `ChannelBank` tracks, `Hit` router, `Probe`, `SceneStore`, `dirty_area_frac`, and 12-counter `RenderTelemetry`. |
| `xray` | `xray [now\|last\|list\|dump [id]\|clear\|arm]` | Bare `xray` returns live `XrayBundle` (backend, cull/RDG mode, passes, `SceneStore`, telemetry, channels, recent inputs/scopes). Under `--live`, subcommands manage L0 frame captures. |
| `tasks` | `tasks [--limit <N>\|clear]` | Inspect active and recent (cap 256) scope-bound [`ui.Task`](/reference/core/roots-scopes-and-state) goroutines, cancel reasons, restarts, and leak suspects. |
| `warnings` | `warnings [--limit <N>\|clear]` | Inspect or clear deduplicated runtime [`DevWarning`](/reference/tooling/diagnostics#runtime-devwarning-codes-all-8) diagnostics. |
| `callsites` | `callsites [on\|off\|status]` | Toggle Go `file:line` callsite capture (turning `on` forces a full rebuild to tag live nodes). |

### 3. Interactive Input and Trace

| Command | Usage | Behavior |
| :--- | :--- | :--- |
| `input click` | `input click <x y \| --node ID \| --test-id ID \| --text SUBSTR>` | Move pointer to target center, press primary button, release. |
| `input rclick` | `input rclick <x y \| selector>` | Secondary (right) click. |
| `input dblclick` | `input dblclick <x y \| selector>` | Two rapid primary clicks (`Clicks: 1`, `+20ms`, `Clicks: 2`). |
| `input hover` | `input hover <x y \| selector>` | Move pointer to DIP coordinates or resolved node center. |
| `input type` | `input type <text>` | Realistic OS-order `KeyPressed → TextInput → KeyReleased` for printable ASCII, `Enter`/`Tab` for `\n`/`\t`, and batched `TextInput` for non-ASCII/CJK/emoji. |
| `input key` | `input key <spec>` | Key or chord press (`Enter`, `Escape`, `primary+s`, `CmdOrCtrl+N`, `cmd+shift+k`, `ctrl++`). Modifiers: `cmd`/`super`/`meta`/`command`/`win`, `ctrl`/`control`, `shift`, `alt`/`opt`/`option`, `primary`/`mod`/`cmdorctrl`/`commandorcontrol`. |
| `input scroll` | `input scroll <x> <y> <dx> <dy>` · `scroll <dx> <dy> [--at x,y\|selector]` | Wheel scroll delta; negative numbers pass verbatim without `--`. |
| `input drag` | `input drag <x1> <y1> <x2> <y2> [--steps N]` | Primary press, interpolated moves (`8ms` step spacing), release. |
| `input log` | `input [log [--limit N\|clear]]` | Show or clear recent input dispatch log (`kind`, `outcome`, `target_node_id`, `hit_stack`, `captured_by`, `blocked_by`). |
| `trace` | `trace start \| stop [-o <file.json>] \| status \| replay <file.json\|json> \| clear` | Record/replay input events + frame records (`{"events":[...],"frames":[...]}`). Pipe into [`etch trace export` / `gen-test`](/reference/tooling/cli#etch-trace). |

**Top-level shortcuts:** `click`, `rclick`, `dblclick`, `hover`, `type`, `key`, `scroll`, `drag`, and `when` work directly under `go tool etch ctl` (e.g. `go tool etch ctl click --test-id save-btn`).

### 4. Audits

| Command | Usage | Checks & Exact Codes |
| :--- | :--- | :--- |
| `audit` | `audit [all]` | Runs `layout` + `idle` (and `parity` when connected to a `--live` host). |
| `audit layout` | `audit layout` | Reports `invalid_bounds`, `zero_size`, `parent_overflow` (`> 1.5 DIP`), `clipped_empty`. |
| `audit idle` | `audit idle` | Reports `idle` bool + blockers (`channels`, `interactive_leases`, `dirty_scopes`, `tasks`, `timers`). |
| `audit parity` | `audit parity` | Diffs incremental render against a fresh offscreen software rebuild (`maxDelta = 2`). |

See [Diagnostics and DevTools](/reference/tooling/diagnostics#audit-issue-codes-and-blockers) for exact schemas and fixes.

### 5. Performance and Telemetry

| Command | Usage | Behavior |
| :--- | :--- | :--- |
| `perf` / `summary` | `perf [reset]` · `summary [reset]` | P50/P95/max frame totals, per-phase P95/max breakdown, wake/dirty histograms, effective FPS, plus `warnings_count`, `warning_codes`, and `top_warning`. |
| `frames` | `frames [sinceSeq] [--limit N]` | Recent `FrameRecord` ring (cap 256; enriched with Process A `host` timings under `--live`). |
| `jank` | `jank [sinceSeq] [--limit N]` · `jank bundle [limit]` | Sticky jank outlier ring (cap 32) or correlated `JankBundleResult` (phases, wake, dirty scopes, blurs, GC cycles/pauses, host timings, capture ID). |
| `buckets` | `buckets [sinceSec] [--limit N]` | Per-second aggregated telemetry buckets. |
| `scopes` | `scopes [sinceSeq] [--limit N]` | Scope rebuild attributions enriched with `label`, `callsite`, and `trigger`. |
| `spans` | `spans [sinceSeq] [--limit N]` | Custom probe span aggregate stats and recent records (ring cap 256). |
| `memory` | `memory [--gc\|gc]` | Atlas, image, hit-region, residency tier, UI arena (`ArenaNodeCap`/`Live`/`Bytes`), and Go heap (`--gc` runs `runtime.GC()` first). |
| `probe` | `probe status \| mask [get\|set\|add\|clear <spec>] \| overlay [get\|set <mode>] \| trigger <status\|arm\|disarm\|now\|dump\|clear> \| capture <status\|start\|stop\|release\|dump> \| inputs [sinceSeq] \| reset \| release` | Live telemetry bitmask, GPU overlay, T2 dashcam incident trigger, T3 deep RAM capture (default 4096 frames), and ring reset/release. Top-level shorthands: `mask ...` and `overlay ...`. |
| `stream` | `stream [interval-ms] [since-seq]` | Continuous NDJSON telemetry ticks (default `250ms`, clamped `[50ms, 5000ms]`). |

### 6. Capture and Automation

#### `screenshot` (alias `shot`)

Available under `go tool etch dev --live`. If neither `-o`/`--out` nor `--inline` is specified (and `--json` is off), writes `/tmp/etch-shot-<unix-ms>.png`.

```text
go tool etch ctl screenshot [out.png] [-o|--out <path>] [--inline]
  [--backend <auto|metal|vulkan|d3d12|software>]
  [--crop <x,y,w,h>] [--crop-px <x,y,w,h>]
  [--node <id>] [--pad <dip>] [--scale <f>]
```

::param-field
+++
name = "--backend"
type = "string"
lang = "go"
default = '"" (software)'
+++
When omitted, clones the latest `ETCHFRM2` scene off the main thread and renders via `rt.NewOffscreenRenderer("software", ...)` for deterministic readback without disturbing the live swapchain. Passing `auto`, `metal`, `vulkan`, or `d3d12` tries offscreen GPU readback first and falls back to `software`.
::

::param-field
+++
name = "--crop / --crop-px / --node / --pad"
type = "Rect / [4]int / uint64 / float32"
lang = "go"
+++
Crop by logical DIPs (`--crop x,y,w,h`), physical pixels (`--crop-px x,y,w,h`), or a live node's bounds (`--node <id>` plus optional extra DIP `--pad <dip>`).
::

::param-field
+++
name = "--inline"
type = "bool"
lang = "go"
default = "false"
+++
Embeds `png_base64` inside the JSON `ScreenshotResult` alongside `path`, `width`, `height`, `full_width`, `full_height`, `scale`, `backend`, `bytes`, `sha256`, `frame_seq`, `node_id`, `crop`, and `encode_ms`.
::

#### `capture` (Live Host L0 Scrubber & Snapshots)

| Subcommand | Usage | Behavior |
| :--- | :--- | :--- |
| `list` | `capture [list]` | List captured L0 `GPUScene` + `RDGPlan` summaries. |
| `snap` | `capture snap` | Capture the current frame immediately into the X-Ray ring. |
| `scrub` | `capture scrub <id> [maxItems [maxSpans]]` | Freeze the live viewport on capture `<id>` drawn up to `maxItems` / `maxSpans`. |
| `exit` | `capture exit` · `capture scrub exit \| off` | Resume live rendering. |
| `export` | `capture export <path.etch-snap>` | Export the recorded `.etch-snap` frame history bundle to disk. |

### 7. Live Environment and Overrides

| Command | Usage | Behavior |
| :--- | :--- | :--- |
| `env` | `env [get] \| set <k=v...> \| <key> <val\|reset> \| reset` | Override `dark`, `rtl` (`right-to-left`), `scale`, `text-scale` (`text_scale`), `reduce-motion` (`motion`), `high-contrast` (`contrast`), `locale`, `access` (`accessibility`). |
| `motion` | `motion [get\|status] \| pause \| resume\|play \| scale <f> \| step [dur] \| reduced <on\|off> \| reset` | Control L1 `ChannelBank` clock (`step` defaults to `16.67ms`). |
| `i18n` | `i18n [status] \| locale <tag\|reset>` | Inspect active locale & catalogs or switch live locale (`zh-Hans`, `en-XA`, `ar-XB`, `reset`). |
| `token` | `token [list\|get] \| set <name> <hex\|float> \| apply '<json>'` | Live color/float design token overrides (`uidev.Color` / `uidev.Float`) without rebuild. |
| `devparam` | `devparam patch '<json-array>' \| reset` | Apply or clear Tier 0 scalar literal slot overrides. |
| `mount` | `mount [get] \| set '<MountConfig json>'` | Inspect or set DevTools mount (`mode`: `in_window`/`attached_panel`/`detached_window`, `edge`: `left`/`right`/`top`/`bottom`, `open`, `width`, `height`). |
| `vault` | `vault [list\|clear]` | List (`keys`, `entries`, `key_count`, `total_bytes`) or clear Process A `StateVault` entries. |

## `chain` Pipeline DSL

Executes a sequential, conditional pipeline **server-side in one round-trip**. Default timeout **`15s`**, max **`120s`**, max nesting depth **`4`**. Exits `1` whenever `ChainResult.OK == false`.

```bash [chain-usage.sh]
go tool etch ctl chain [--file spec.json] [--spec '<json>'] [--continue-on-error] [--var k=v] [--timeout 30s] <step>...
```

### CLI Step Grammar (`parseCLIChainStep`)

```text
[id=<name>] [if:<pred> => | unless:<pred> =>] (<cmd> | wait:<dur> | wait-frames:<n> | wait-idle[:<dur>] | wait-until:<cmd>?<pred>[@<dur>])
```

| CLI Step Form | JSON `ChainStep` Field | Behavior & Defaults |
| :--- | :--- | :--- |
| `<ctl command ...>` | `"cmd": "..."` | Executes any `ctl` command (supports `{...}` template expansion; relative `screenshot -o` paths resolve to absolute paths on the client). |
| `wait:<dur>` | `"wait_ms": <int>` | Cancellable sleep (`wait:250ms` or `wait:250`). |
| `wait-frames:<n>` | `"wait_frames": <int>` | Blocks until `n` frames complete (uses probe observer or host frame counter). |
| `wait-idle` / `wait-idle:<dur>` | `"wait_idle_ms": <int>` | Polls `audit idle` every `40ms` until `idle == true` (default timeout `5000ms`). |
| `wait-until:<cmd>?<pred>[@<dur>]` | `"wait_until": {"cmd", "predicate", "timeout_ms", "interval_ms"}` | Polls `<cmd>` (default `50ms`, min `10ms`) until JSON predicate `<pred>` is true (default timeout `5000ms`). |
| `[id=<name>] ...` | `"id": "<name>"` | Names step output for later `{step.<name>.<path>}` templates and `steps.<name>` guards. |
| `if:<pred> => ...` / `unless:<pred> => ...` | `"if"` / `"unless"` | Conditional execution evaluated against `{prev, steps, step, trigger, vars, frame, seq, rule, hit}`. Skipped steps record `"status": "skipped", "ok": true`. |
| JSON step object `'{...}'` | raw `ChainStep` | Passes full JSON step directly (including `"on_error": "continue"`). |

### Template Expansion (`ExpandTemplate`)

Command strings in `cmd` and `wait_until.cmd` expand **single-brace** `{...}` placeholders (not double braces):

| Placeholder | Value |
| :--- | :--- |
| `{frame}`, `{seq}`, `{ts}`, `{ts_ms}` | Trigger frame number, sequence number, timestamp in ns / ms. |
| `{rule}`, `{hit}` | Firing rule ID and 1-based hit counter. |
| `{vars.<key>}` | Value passed via `--var k=v` or `ChainSpec.Vars`. |
| `{prev.<path>}` | JSON field from immediately preceding step (`ok`, `error`, or top-level response fields). |
| `{step.<id-or-idx>.<path>}` | JSON field from named step (`[id=...]`) or 0-based index (`{step.0.node_id}`). |
| `{trigger.<path>}` | Field from `RuleEventSummary` when triggered by a `rule`. |

## `rule` and `when` Trigger Engine

Installs **zero-allocation compiled predicates** watching `frame`, `input`, `scope`, or `poll` telemetry (or `manual` test-only rules) and dispatching an async `ChainStep` pipeline (job queue cap `32`, fire history ring cap `64`).

| Subcommand | Usage | Behavior |
| :--- | :--- | :--- |
| `add` | `rule add [--file f \| <json> \| --on <expr> --do <step>...]` | Flags: `--event <frame\|input\|scope\|poll\|manual>`, `--poll-cmd`, `--poll <dur>` (default `250ms`, min `50ms`), `--id`, `--name`, `--post-frames <n>`, `--debounce <n>`, `--cooldown <dur>`, `--cooldown-frames <n>`, `--once`, `--max <n>`, `--include-cold`, `--disabled`, `--continue-on-error`, `--wait [dur]`. |
| `when` | `when <expr> [flags] --do <step>...` | Top-level shorthand for `rule add --on <expr> --do ...`. |
| `list` / `get` | `rule list \| get <id>` | List rules or inspect full `RuleStatus` (including `fires`, `dropped`, `pending_post`, `spec`). |
| `enable` / `disable` | `rule enable <id> \| disable <id>` | Toggle active state without deleting (resets debounce/pending counters). |
| `remove` / `clear` | `rule remove <id> (rm, del, delete) \| clear` | Delete one or all rules (closes active `wait` listeners). |
| `history` | `rule history [id] [limit]` | Recent `RuleFireRecord` entries (ring cap `64`, default limit `20`). |
| `test` / `wait` | `rule test <id> (fire) \| wait <id> [timeout]` | Trigger manually or block for next fire (default `10s`, max `120s`). |

### Predicate Syntax and Operators

- **Boolean & grouping:** `&&` / `and`, `||` / `or`, `!` / `not`, `(...)`, bare truthy field (`jank`, `!full_damage`).
- **Comparisons:** `==`, `!=`, `>`, `>=`, `<`, `<=`, `~=` (case-insensitive substring match in JSON predicates), modulo (`frame % 60 == 0`), and `every N` / `frame.every N` (frame rules only).
- **Duration suffixes:** `ns`, `us`, `ms`, `s` (normalized to milliseconds against timing fields, e.g. `total_ms > 16.67ms`).
- **JSON path helpers (for `poll` rules, `wait-until`, and `chain` `if`/`unless`):** `.exists` and `.len` (e.g. `issues.len > 0`), plus array indexing (`steps.0.ok == true`).

### Compiled Telemetry Predicate Fields (Zero-Alloc)

All frame fields optionally accept a `frame.` prefix (e.g. `frame.total_ms` == `total_ms`).

| Event Kind | Supported Fields | Enum Literals / Notes |
| :--- | :--- | :--- |
| **`frame`** (auto-inferred) | `frame` / `frame.frame` / `frame.num`, `seq`, `total_ms`, `budget_ms`, `jank`, `root_rebuild`, `full_damage`, `skipped`, `cold_resume`, `overlay_active`, `draws`, `instances`, `rebuilt_scopes`, `upload_bytes` (`uploaded_bytes`), `damage_rects`, `blur_passes`, `dirty_mask`, `residency_tier`, `wake`, `every N` | `wake` literals: `none`, `input`, `motion`, `dirty`, `env`, `resize`, `explicit`. Cold-resume frames are ignored unless `--include-cold`. |
| **`frame` (GPU / L0)** | `item_count`, `param_count`, `transform_count`, `clip_count`, `glyph_run_count`, `active_channels`, `active_interactive_leases`, `buffer_age_hits`, `cull_mode`, `memoryless_depth`, `scratch_rt_bytes`, `snapshot_build_ns` | Automatically requests `probe.MaskGPU`. |
| **`frame` (Phases)** | `phase.input_ms`, `phase.animate_ms`, `phase.build_ms`, `phase.layout_ms`, `phase.compile_ms`, `phase.gpu_encode_ms`, `phase.gpu_present_ms`, `phase.render_ms`, `phase.access_ms` | `phase.render_ms` equals `gpu_encode_ms + gpu_present_ms`. Automatically requests `probe.MaskPhases`. |
| **`input`** | `input.seq`, `input.duration_ms`, `input.kind`, `input.outcome`, `input.x`, `input.y`, `input.hit_node`, `input.layer_id`, `input.z_order`, `input.has_hit`, `input.needs_l2`, `input.hover_changed`, `input.press_changed`, `input.focus_changed` | Automatically requests `probe.MaskInput`. |
| **`scope`** | `scope.seq`, `scope.frame`, `scope.id`, `scope.reason` | `scope.reason` literals: `dirty_scope` (`dirty`), `env_change` (`env`), `state_mutation` (`state`), `structural_watch` (`structural`), `root_fallback` (`root`). Automatically requests `probe.MaskAttribution`. |

```bash [rule-example.sh]
go tool etch ctl when 'total_ms > 20ms && !cold_resume' --once \
  --do 'capture snap' \
  --do 'jank bundle 1' \
  --do 'screenshot -o /tmp/jank-{frame}.png' \
  --wait 30s
```

## `ETCHFRM2` Live SHM Protocol Summary

:badge[Internal]{variant="danger"} `internal/devhost/proto` — **unstable internal wire format** used between Process B (app) and Process A (Scene Host) under `go tool etch dev --live`.

- **Transport:** Double-buffered `mmap` shared-memory ring (`8 MiB` per slot default; oversized packets fall back to inline `MsgFrame` with `FrameReady.Slot < 0`).
- **1:1 VSync backpressure:** Process B sends a 32-byte `FrameReady` (`WinID`, `Slot`, `ByteLen`, `Flags`, `FrameSeq`, `SubmitNS`); Process A decodes/renders/presents on the main thread and replies with a 56-byte `FrameAck` (`WinID`, `CullMode`, `RDGMode`, `MemorylessDepth`, `Contended`, `FrameSeq`, `HostQueueNS`, `HostDecodeNS`, `HostRenderNS`, `HostPresentNS`, `BufferAge`, `ScratchRTBytes`).
- **Header flags (`FrameFlags2`):** `FrameFlagOpaque`, `FrameFlagRelease`, `FrameFlagHasDevNodes`, `FrameFlagHasRes`, `FrameFlagFullReset`.

| Section | Constant | Layout Summary |
| :--- | :--- | :--- |
| **0** | `SecHeader` (`168 B`) | Magic `"ETCHFRM2"`, version `2`, flags, `FrameSeq`, `SnapGen`, `TimestampNS`, layout dims, scale, clear color, 6×16 B section directory. |
| **1** | `SecScenePools` | 112 B subheader (18 counts + flags + 4 versions) followed by flat `Items`, `Bounds`, `Params`, `Transforms`, `Clips`, `Glyphs`, `GlyphMetrics`, `Curve*`, `Brushes`, `GradStops`, `CustomBindings`, `Patches`, and dirty item/glyph/param ranges. |
| **2** | `SecLayersSpans` | `LayerOps` (`84 B`), `Spans` (`48 B`), `DirtyRects` (`32 B`), `CompositorLayers` (`104 B`), `OverlayLayers` (`96 B`), `Anchors` (`56 B`). |
| **3** | `SecTelemetry` | `96 B` fixed counters (`ItemCount`..`BufferAge`, `ScratchRTBytes`, `SnapshotBuildNS`, surface dims) + `12 B` per `ChannelSample`. |
| **4** | `SecDevItemToNode` | `uint64` array mapping GPU item index → L2 `ui.NodeID` (omitted when `FrameFlagRelease` is set). |
| **5** | `SecResources` | Incremental atlas page deltas, image uploads, and external texture deltas (stripped via `StripResourcesETCHFRM2` in `.etch-snap` history rings). |

## Hard Invariants and Anti-Patterns

- **Local-only security boundary:** `ctl.Listen` refuses any non-loopback TCP host; Unix sockets are created `0600` and stale sockets are checked with `os.Lstat` so regular files are never deleted.
- **Cannot mix event kinds in one `rule` predicate:** A rule compiles for exactly one event stream (`frame`, `input`, `scope`, `poll`, or `manual`); combining e.g. `total_ms` and `input.x` returns a compile error.
- **Use `{...}` (single braces) in `chain`/`rule` templates:** Double braces `{{frame}}` are not stripped and produce literal outer braces.
- **`screenshot` and `capture` require `--live`:** Standalone `ETCH_PROBE_ADDR` apps support inspection, audits, input, perf, and `chain`/`rule`, but offscreen software `screenshot` and L0 `capture` live in Process A (`go tool etch dev --live`).
