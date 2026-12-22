+++
title = "Automation, Control Plane, and Probing (etch ctl)"
nav_title = "Probing"
description = "Practical guide to etch ctl local JSON IPC, agent and CI verification gates, server-side chain pipelines, zero-alloc rule/when telemetry triggers, and five live debugging recipes."
+++

# Automation, Control Plane, and Probing (`etch ctl`)

`go tool etch ctl` :badge[cmd/etch]{variant="info"} :badge[JSON IPC]{variant="tip"} drives and inspects any running Etch app over line-delimited JSON IPC — the exact same local-only protocol that powers the DevTools Workbench, with **zero goroutines and zero allocations** whenever probing is disabled.

For the exhaustive catalog of all `etch ctl` subcommands (`sessions` through `vault`), persistent flags, `screenshot` options, `chain` grammar, and all compiled `rule`/`when` predicate fields, see the [Control Plane Reference (`etch ctl`)](/reference/tooling/ctl).

## Local IPC Architecture

```lineform inspector
@title "etch ctl & DevTools Local JSON IPC Architecture"
@port_labels

row gap=1.7 align=center {
  col gap=1.3 align=stretch {
    cli: box "etch ctl" sub="CLI · CI · agents" color=blue detail="go tool etch ctl --json --no-color; auto-discovers ETCH_DEV_CTL, .etch-dev.addr, or sessions"
    dt: box "DevTools" sub="F12 Workbench" color=cyan detail="GPU-rendered Workbench speaking the exact same local JSON IPC protocol"
  }
  ipc: bus "Local JSON IPC" sub="0600 Unix / 127.0.0.1" size=[9.2, 4.4] accent ports=[
    { id="cli", side=w, label="cmd", along=0.3 },
    { id="dt", side=w, label="ui", along=0.72 },
    { id="srv", side=e, label="rpc", along=0.5 }
  ] detail="Line-delimited JSON; local-only security boundary refuses non-loopback hosts"
  srv: box "ctl Server" sub="0 allocs idle" size=[7.6, 10.6] fill=solid ports=[
    { id="p_tree", side=e, label="tree", along=0.12 },
    { id="p_probe", side=e, label="probe", along=0.37 },
    { id="p_shot", side=e, label="shot", along=0.63 },
    { id="p_env", side=e, label="env", along=0.88 }
  ] detail="Zero goroutines and zero allocations when probing is disabled"
  app: group "Running App" badge="LOCAL ONLY" padding=0.6 gap=0.85 {
    tree: box "UI Tree & Hit" sub="tree · pick · input" detail="Retained L2 bounds, hit stack, synthetic clicks & keys"
    probe: box "Probe & Motion" sub="jank · rules · clock" color=green detail="Phase timings, zero-alloc rule/when watchdogs, motion clock"
    shot: box "Offscreen PNG" sub="software screenshot" color=cyan detail="Clones ETCHFRM2 scene in Process A (--live) without disturbing swapchain"
    vault: box "State & Env" sub="Vault · tokens · i18n" fill=hatch detail="StateVault keys, live token apply, transient ctl i18n locale/RTL overrides"
  }
}

cli#e -> ipc.cli style=signal color=blue
dt#e --> ipc.dt color=cyan
ipc.srv -> srv#w style=signal accent
srv.p_tree -> app.tree#w style=signal
srv.p_probe -> app.probe#w style=signal color=green
srv.p_shot -> app.shot#w style=signal color=cyan
srv.p_env -> app.vault#w style=signal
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

```lineform inspector
@title "Server-Side chain & Zero-Alloc rule/when Telemetry Pipeline"
@port_labels

@style imp { color=blue }
@style rct { color=green }

row gap=2.8 align=center {
  watch: group "Reactive Watchdog (rule / when)" padding=0.8 gap=1.0 {
    ev: box "Telemetry Events" sub="frame · input · scope · poll" fill=solid detail="Streams active probe events; cold-resume frames ignored unless --include-cold"
    pred: box "Compiled Predicate" sub="0 allocs · auto-mask" accent detail="Evaluates compiled expression and enables only needed probe.Mask* bits"
    q: store "Rule Job Queue" sub="cap 32 · history 64" fill=dots size=[11.0, 3.6] ports=[
      { id="job", side=e, label="async", along=0.5 }
    ] detail="Queues matched --do steps off the hot frame path with debounce/cooldown"
  }
  pipe: group "Imperative Pipeline (chain)" padding=0.8 gap=1.0 {
    cli: chip "ctl chain / when" sub="single IPC round-trip" fill=solid use=imp detail="Sends all steps in one JSON request; avoids per-step shell/IPC latency"
    exec: box "chain Executor" sub="wait-idle · if/unless · {tpl}" accent size=[12.4, 4.2] ports=[
      { id="rule", side=w, label="rule", along=0.5 }
    ] detail="Runs wait-idle:3000ms, audits, and single-brace {frame}/{prev.path} expansion server-side"
    res: box "JSON Envelope" sub="exit 1 on !OK" fill=hatch use=imp detail="Returns {ok, data} summary and exits 1 if any step fails"
  }
}

watch.ev#s -> watch.pred#n "debounce" style=signal use=rct
watch.pred#s -> watch.q#n "on match" style=signal accent
watch.q.job -> pipe.exec.rule style=signal use=rct
pipe.cli#s -> pipe.exec#n "steps" style=signal use=imp
pipe.exec#s -> pipe.res#n style=signal use=imp

@step "1. Imperative ctl chain" focus=[pipe.cli, pipe.exec, pipe.res] wires=[pipe.cli->pipe.exec, pipe.exec->pipe.res] caption="ctl chain runs clicks, wait-idle:3000ms, audits, and {frame} templates server-side in one round-trip."
@step "2. Zero-alloc rule / when watchdog" focus=[watch.ev, watch.pred, watch.q, pipe.exec] wires=[watch.ev->watch.pred, watch.pred->watch.q, watch.q.job->pipe.exec.rule] caption="Compiled predicates evaluate with 0 allocs, auto-mask probe bits, and queue async --do steps into chain."
```

- **Zero-allocation telemetry watchdogs:** `when` / `rule add` compiles predicates over a single event stream (`frame`, `input`, `scope`, or `poll`) and automatically activates only the required `probe.Mask*` bits (`MaskGPU`, `MaskPhases`, `MaskInput`, `MaskAttribution`). Cold-resume frames are ignored by default unless `--include-cold` is passed.
- **Single-brace templates (`{...}`):** Inside `chain` and `rule --do` steps, expand runtime fields with **single braces** — `{frame}`, `{seq}`, `{vars.k}`, `{prev.path}`, `{step.<id>.path}`, `{trigger.path}` (not double braces `{{...}}`).
- **CLI DSL vs JSON field names:** On the CLI, write `wait-idle:3000ms`, `wait:250ms`, `wait-frames:3`, and `wait-until:<cmd>?<pred>[@<dur>]`. In `--file`/`--spec` JSON pipelines, use the corresponding `ChainStep` fields (`wait_idle_ms`, `wait_ms`, `wait_frames`, `wait_until`).
- **Deterministic software screenshots:** Calling `screenshot` without `--backend` clones the latest `ETCHFRM2` scene off the main thread and renders via the deterministic software rasterizer so CI readback never disturbs the live swapchain.

See [`chain` Pipeline DSL](/reference/tooling/ctl#chain-pipeline-dsl) and [`rule` and `when` Trigger Engine](/reference/tooling/ctl#rule-and-when-trigger-engine) for the full grammar and predicate field tables.

## Five Debugging Recipes

Most live debugging workflows close the loop from an observed symptom back into a reproducible Perfetto trace or headless [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) regression test.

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
