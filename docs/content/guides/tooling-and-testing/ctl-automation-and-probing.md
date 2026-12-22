+++
title = "Automation, Control Plane, and Probing (etch ctl)"
nav_title = "Probing"
description = "Practical guide to etch ctl local JSON IPC, agent and CI verification gates, server-side chain pipelines, zero-alloc rule/when telemetry triggers, and five live debugging recipes."
+++

# Automation, Control Plane, and Probing (`etch ctl`)

`go tool etch ctl` :badge[cmd/etch]{variant="info"} :badge[JSON IPC]{variant="tip"} drives and inspects any running Etch app over line-delimited JSON IPC — the exact same local-only protocol that powers the DevTools Workbench, with **zero goroutines and zero allocations** whenever probing is disabled.

For the exhaustive catalog of all `etch ctl` subcommands (`sessions` through `vault`), persistent flags, `screenshot` options, `chain` grammar, and all compiled `rule`/`when` predicate fields, see the [Control Plane Reference (`etch ctl`)](/reference/tooling/ctl).

## Local IPC Architecture

```lineform
@title "etch ctl & DevTools Local JSON IPC Architecture"

row gap=2.0 align=center {
  col gap=1.2 align=stretch {
    cli: box "etch ctl" sub="CLI · CI · agents"
    dt: box "DevTools" sub="F12 Workbench"
  }
  ipc: bus "Local JSON IPC" sub="Unix / 127.0.0.1" accent
  srv: box "ctl Server" sub="0 overhead idle" fill=solid
  app: group "Running App" badge="LOCAL ONLY" padding=0.7 gap=0.9 {
    tree: box "UI Tree & Hit" sub="tree · pick · input"
    probe: box "Probe & Motion" sub="jank · rules · clock"
    shot: box "Offscreen PNG" sub="software screenshot"
    vault: box "State & Env" sub="Vault · tokens · i18n" fill=hatch
  }
}

cli#e -> ipc#w -> srv#w style=signal
dt#e --> ipc#w
srv#e -> [app.tree#w, app.probe#w, app.shot#w, app.vault#w] style=signal
```

- **Local-only security boundary:** `ctl` listens exclusively on a `0600` Unix domain socket or loopback `127.0.0.1` TCP port; non-loopback hosts are refused.
- **Automatic session discovery:** Omitting `--addr` checks `ETCH_DEV_CTL` / `ETCH_PROBE_ADDR` → `.etch-dev.addr` in the working directory → active entries in `go tool etch ctl sessions`.
- **Standalone opt-in (without `etch dev`):** Start any binary with `ETCH_PROBE_ADDR=127.0.0.1:9229 ETCH_PROBE=default go run ./cmd/myapp`. Note that offscreen `screenshot` and L0 `capture` live in Process A and require `go tool etch dev --live`.

## Agent and CI Verification Gate

Use `--json --no-color --timeout 20s` for deterministic machine-readable envelopes (`{"ok":true,"data":...}`):

:::steps
::step{title="Launch a probe-enabled session"}
Start your app under `go tool etch dev --live ./cmd/myapp` (required for `screenshot` and L0 `capture`), or bind an ephemeral loopback port in standalone mode:

```bash [launch-probe.sh]
ETCH_PROBE_ADDR=127.0.0.1:0 ETCH_PROBE=default go run ./cmd/myapp &
go tool etch ctl --json --no-color sessions
```
::

::step{title="Run a single-round-trip verification chain"}
`chain` executes all steps server-side and exits `1` if any step fails:

```bash [verify-gate.sh]
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id open-settings' \
  'wait-idle:3000ms' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out ci-artifacts/settings.png'
```

On headless Linux CI without a Wayland compositor (`WAYLAND_DISPLAY`), run [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) inside `go test ./...` rather than launching a live window.
::
:::

## Server-Side `chain` Pipelines and `rule` Triggers

Instead of paying a shell-and-IPC round-trip for every click, poll, and assertion, Etch runs both imperative **`chain`** pipelines and reactive **`rule` / `when`** watchdogs inside the app's control server:

```lineform
@title "Server-Side chain & Zero-Alloc rule/when Telemetry Pipeline"

row gap=2.2 align=center {
  watch: group "Reactive Watchdog (rule / when)" padding=0.8 gap=1.1 {
    ev: box "Telemetry Events" sub="frame · input · scope · poll" fill=solid
    pred: box "Compiled Predicate" sub="0 allocs · auto-mask" accent
    q: store "Rule Job Queue" sub="cap 32 · history 64" fill=dots
  }
  pipe: group "Imperative Pipeline (chain)" padding=0.8 gap=1.1 {
    cli: chip "ctl chain / when" sub="single IPC round-trip" fill=solid
    exec: box "chain Executor" sub="wait-idle · if/unless · {tpl}" accent
    res: box "JSON Envelope" sub="exit 1 on !OK" fill=hatch
  }
}

watch.ev#s -> watch.pred#n "debounce/cooldown" style=signal
watch.pred#s -> watch.q#n "on match" style=signal accent
watch.q#e -> pipe.exec#w "async steps" style=signal
pipe.cli#s -> pipe.exec#n "steps" style=signal
pipe.exec#s -> pipe.res#n style=signal
```

- **Zero-allocation telemetry watchdogs:** `when` / `rule add` compiles predicates over a single event stream (`frame`, `input`, `scope`, or `poll`) and automatically activates only the required `probe.Mask*` bits (`MaskGPU`, `MaskPhases`, `MaskInput`, `MaskAttribution`). Cold-resume frames are ignored by default unless `--include-cold` is passed.
- **Single-brace templates (`{...}`):** Inside `chain` and `rule --do` steps, expand runtime fields with **single braces** — `{frame}`, `{seq}`, `{vars.k}`, `{prev.path}`, `{step.<id>.path}`, `{trigger.path}` (not double braces `{{...}}`).
- **CLI DSL vs JSON field names:** On the CLI, write `wait-idle:3000ms`, `wait:250ms`, `wait-frames:3`, and `wait-until:<cmd>?<pred>[@<dur>]`. In `--file`/`--spec` JSON pipelines, use the corresponding `ChainStep` fields (`wait_idle_ms`, `wait_ms`, `wait_frames`, `wait_until`).
- **Deterministic software screenshots:** Calling `screenshot` without `--backend` clones the latest `ETCHFRM2` scene off the main thread and renders via the deterministic software rasterizer so CI readback never disturbs the live swapchain.

See [`chain` Pipeline DSL](/reference/tooling/ctl#chain-pipeline-dsl) and [`rule` and `when` Trigger Engine](/reference/tooling/ctl#rule-and-when-trigger-engine) for the full grammar and predicate field tables.

## Five Debugging Recipes

Most live debugging workflows close the loop from an observed symptom back into a reproducible Perfetto trace or headless [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) regression test:

```lineform
@title "Jank, Pixel & Trace Debugging Loop (ctl → Perfetto / ui/uitest)"

col gap=1.5 align=center {
  live: box "Live Symptom" sub="etch dev --live + ctl" accent
  row gap=1.6 align=stretch {
    rec: box "Trace Capture" sub="ctl trace start / stop" fill=solid
    jank: box "Jank Triage" sub="callsites · jank · when"
    pix: box "Visual X-Ray" sub="pixel · pick · xray · shot"
  }
  row gap=2.4 align=center {
    perf: box "Perfetto UI" sub="etch trace export" fill=dots
    test: box "Regression Test" sub="gen-test → uitest" fill=hatch accent
  }
}

live#s -> [rec#n, jank#n, pix#n] style=signal
rec#s -> perf#n "export" style=signal
rec#s -> test#n "gen-test" style=signal accent
[jank#s, pix#s] --> test#n
```

### 1. Diagnose a Jank Spike

Turn on Go `file:line` callsites, enable phase/GPU attribution, inspect recent outliers, or arm a one-shot `when` trigger that freezes the next frame over `20ms` and saves a screenshot tagged with its single-brace `{frame}` number:

```bash [recipe-jank.sh]
go tool etch ctl callsites on
go tool etch ctl probe mask add phases,jank,attribution,gpu
go tool etch ctl jank bundle --limit 5
go tool etch ctl scopes --limit 20

# Auto-capture the next non-cold frame > 20ms
go tool etch ctl when 'total_ms > 20ms && !cold_resume' --once \
  --do 'capture snap' \
  --do 'jank bundle 1' \
  --do 'screenshot -o /tmp/jank-{frame}.png' \
  --wait 30s
```

### 2. Step Motion Clocks Frame-by-Frame

Pause the L1 [`ChannelBank`](/guides/motion/motion) clock, trigger a transition, advance by exact `16ms` frames, and snapshot each intermediate frame:

```bash [recipe-motion.sh]
go tool etch ctl motion pause
go tool etch ctl click --test-id toggle-drawer
go tool etch ctl motion step 16ms && go tool etch ctl screenshot -o frame-01.png
go tool etch ctl motion step 16ms && go tool etch ctl screenshot -o frame-02.png
go tool etch ctl motion status
go tool etch ctl motion reset
```

### 3. Pixel X-Ray and Cropped Node Screenshot

Inspect why a specific DIP coordinate painted a particular RGBA value, see every covering `GPUScene` primitive and L2 hit target, inspect compiled RDG passes, and crop a single node with padding:

```bash [recipe-pixel.sh]
go tool etch ctl pixel 340 128
go tool etch ctl pick 340 128
go tool etch ctl xray
go tool etch ctl screenshot --node 42 --pad 8 -o node-42.png
```

### 4. CI Smoke Gate in One Round-Trip

Drive a user flow, wait for animations, tasks, timers, dirty scopes, and `interactive_leases` to settle via `wait-idle:3000ms`, run layout/idle/warning audits, and assert clean JSON output:

```bash [recipe-ci-smoke.sh]
go tool etch ctl --json --no-color --timeout 20s chain \
  'input click --test-id new-note-btn' \
  'input type "Release Checklist"' \
  'input key Enter' \
  'wait-idle:3000ms' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out ci-artifacts/new-note.png' \
  | jq '{ok: .data.ok, executed: .data.executed, layout_issues: .data.steps[4].data.issues | length, idle: .data.steps[5].data.idle, warnings: .data.steps[6].data.warnings | length}'
```

### 5. Record a Live Flow to Perfetto or `ui/uitest`

Record input events and frame records interactively, then export a Chrome/Perfetto timeline or generate a headless `ui/uitest` Go replay helper:

```bash [recipe-trace.sh]
go tool etch ctl trace start
# interact with the running app
go tool etch ctl trace stop -o flows/edit-note.json
go tool etch trace export flows/edit-note.json -o flows/edit-note.perfetto.json
go tool etch trace gen-test flows/edit-note.json -o edit_note_replay_test.go \
  --pkg notes_test --name replayEditNote
```
