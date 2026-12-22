+++
title = "Tooling, DevTools, and Testing"
nav_title = "Tooling and Testing"
description = "Pure-Go etch CLI toolchain, two-process live hot reload and GPU DevTools Workbench, scriptable etch ctl control plane, and deterministic headless ui/uitest testing."
collapsed = true
+++

# Tooling, DevTools, and Testing

Etch ships a pure-Go CLI (`cmd/etch`), a two-process `--live` host with a GPU-rendered DevTools Workbench, a scriptable control plane (`go tool etch ctl`), and a deterministic headless test harness (`ui/uitest`) :badge[CGO_ENABLED=0]{variant="accent"}.

::callout
+++
type = "tip"
title = "Looking for exhaustive CLI flags, ctl commands, or API signatures?"
+++
These guides focus on mental models, live workflows, and practical debugging recipes. For complete `cmd/etch` subcommands, `etch.json` schemas, `etch ctl` verb/predicate tables, `ui/uitest` option fields, and the single-source-of-truth `DevWarning` catalog, see the [Tooling and Testing Reference](/reference/tooling).
::

## Toolchain Flow

```lineform
@title "Etch CLI Toolchain Flow (Dev, Probe, Test & Release)"

col gap=1.3 align=center {
  src: chip "Source" sub="*.go · *.etch.wgsl · locales" fill=solid
  row gap=1.8 align=start {
    dev_col: group "Live Dev" border=dashed padding=0.7 gap=1.0 {
      dev: box "etch dev --live" sub="Tier 0–3 · watcher" accent
      app: box "Process A + B" sub="ETCHFRM2 SHM · Vault"
    }
    test_col: group "Probe & Test" border=dashed padding=0.7 gap=1.0 {
      ctl: box "etch ctl" sub="local JSON IPC"
      trc: box "etch trace" sub="Perfetto · gen-test"
      tst: box "ui/uitest" sub="headless go test" fill=hatch
    }
    ship_col: group "Release" border=dashed padding=0.7 gap=1.0 {
      bld: box "shaders · i18n · build" sub="AOT codegen + bundle" fill=solid
      shp: box "sign · notarize" sub="codesign · Authenticode"
      rel: box "package" sub=".dmg · .msi · .deb" accent
    }
  }
}

src#s -> [dev_col.dev#n, ship_col.bld#n] style=signal
dev_col.dev#s -> dev_col.app#n "SHM + IPC" style=signal
dev_col.app#e -> test_col.ctl#w "IPC" style=signal
test_col.ctl#s -> test_col.trc#n -> test_col.tst#n style=signal
ship_col.bld#s -> ship_col.shp#n -> ship_col.rel#n style=signal
```

## Section Guide

:::cards{cols=2}
::card{title="Live Mode and DevTools Workbench" href="/guides/tooling-and-testing/live-mode-and-devtools" badge="F12" description="Two-process --live Scene Host over ETCHFRM2 SHM, Tier 0–3 hot reload with 2s codegen suppression, StateVault preservation, Reload Diff, and DevTools workflows."}
::
::card{title="Automation and Probing (etch ctl)" href="/guides/tooling-and-testing/ctl-automation-and-probing" badge="JSON IPC" description="Local IPC architecture, single-round-trip chain pipelines, zero-alloc rule/when telemetry triggers, and five practical debugging recipes."}
::
::card{title="Testing with ui/uitest" href="/guides/tooling-and-testing/testing-with-uitest" badge="Headless" description="Virtual-clock TestRoot execution without OS windows or Xvfb, synthetic input and IME, MockFlyoutHost, golden images, and rebuild-parity checks."}
::
::card{title="Troubleshooting and FAQ" href="/guides/tooling-and-testing/troubleshooting" badge="FAQ" description="Symptom-driven fixes for .Scroll() traps, 0px or overflowing boxes, stale UI, state resets, blank windows, and DevWarning triage."}
::
:::

## Choosing the Right Workflow

| Task | Starting Command | Guide and Reference |
| :--- | :--- | :--- |
| Pin the CLI in `go.mod` | `go get -tool ekesti.dev/etch/cmd/etch` | [Installing the CLI](/reference/tooling/cli#installing-the-cli) |
| Zero-flicker UI iteration | `go tool etch dev --live` | [Live Mode and DevTools](/guides/tooling-and-testing/live-mode-and-devtools) |
| Compile `*.etch.wgsl` shaders AOT | `go tool etch shaders` | [`etch shaders` Reference](/reference/tooling/cli#etch-shaders) |
| Drive or inspect a running app | `go tool etch ctl status \| tree \| audit all` | [Probing Guide](/guides/tooling-and-testing/ctl-automation-and-probing) · [`etch ctl` Reference](/reference/tooling/ctl) |
| Run deterministic CI UI tests | `go test ./...` (`ui/uitest`) | [Testing with `ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) · [`ui/uitest` Reference](/reference/tooling/uitest) |
| Build, sign, notarize, and package | `go tool etch build --bundle && sign && notarize && package` | [End-to-End Shipping Checklist](/reference/tooling/cli#end-to-end-shipping-checklist) |

::callout
+++
type = "tip"
title = "Agent and CI Verification Gate"
+++
Always pass `--json --no-color --timeout 20s` (plus `--addr` when targeting a specific session). On headless Linux CI without a Wayland compositor (`WAYLAND_DISPLAY`), run `go test ./...` with [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) instead of `Xvfb` or launching a live window. See the [Tooling and Testing Reference](/reference/tooling) for the full agent verification loop.

```bash [verify.sh]
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id save-btn' \
  'wait-idle:3000ms' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out verify.png'
```
::
