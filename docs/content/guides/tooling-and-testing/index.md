+++
title = "Tooling, DevTools, and Testing"
nav_title = "Tooling and Testing"
description = "Pure-Go etch CLI toolchain, two-process live hot reload and GPU DevTools Workbench, scriptable etch ctl control plane, and deterministic headless ui/uitest testing."
collapsed = true
+++

# Tooling, DevTools, and Testing

Etch ships a pure-Go CLI (`cmd/etch`), a two-process `--live` host with a GPU-rendered DevTools Workbench, a scriptable control plane (`go tool etch ctl`), and a deterministic headless test harness (`ui/uitest`) :badge[CGO_ENABLED=0]{variant="accent"}.

## Section Guide

:::cards{cols=2}
::card{title="Live Mode and DevTools Workbench" href="/guides/tooling-and-testing/live-mode-and-devtools" badge="F12" description="Two-process --live host over ETCHFRM2 SHM, Tier 0–3 hot reload including *.etch.wgsl shaders, StateVault preservation, Reload Diff, and 5 DevTools tabs."}
::
::card{title="Automation and Probing (etch ctl)" href="/guides/tooling-and-testing/ctl-automation-and-probing" badge="JSON IPC" description="Command reference, single-round-trip chain pipelines, zero-overhead rule triggers, software PNG screenshots, trace recording, and debugging recipes."}
::
::card{title="Testing with ui/uitest" href="/guides/tooling-and-testing/testing-with-uitest" badge="Headless" description="TestRoot, TestID/Role/Text queries, synthetic pointer/keyboard/IME/a11y input, virtual clock settling, MockFlyoutHost, and golden-image assertions."}
::
::card{title="Troubleshooting and FAQ" href="/guides/tooling-and-testing/troubleshooting" badge="FAQ" description="Fixes for .Scroll() traps, 0px/overflow boxes, stale UI, state resets, blank windows, and all 8 runtime DevWarning codes."}
::
:::

## Toolchain Flow

```lineform
title "Etch CLI Toolchain Flow (Dev, Probe, Test & Release)"

row gap=2.6 align=center {
  src: box "Source" detail="*.go, *.etch.wgsl, locales/*.json"
  col gap=1.6 align=stretch {
    dev: box "etch dev --live" accent detail="File watcher, tier0 literal patching, and persistent host"
    ctl: box "etch ctl" detail="Local JSON IPC inspection, probing, and rule audits"
    bld: box "shaders · i18n · build" fill=solid detail="AOT WGSL & i18n codegen + cross-compilation"
  }
  col gap=1.6 align=stretch {
    app: box "App (Process A + B)" detail="Double-buffered SHM frame ring + IPC proxy"
    trc: box "etch trace" detail="Perfetto timelines and gen-test recording"
    shp: box "sign · notarize" detail="Code signing, notarization, and delta packaging"
  }
  col gap=1.6 align=stretch {
    tst: box "ui/uitest" fill=hatch detail="Headless virtual-clock go test assertions"
    rel: box "Release" accent detail=".app, .exe, .deb, .AppImage artifacts"
  }
}

src -> dev style=signal
src -> ctl
src -> bld
dev -> app "SHM + IPC" style=signal
app -> ctl style=dashed
ctl -> trc "trace"
trc -> tst
bld -> shp style=signal
shp -> rel style=signal
```

## Common Workflows

| Task | Command | Guide |
| :--- | :--- | :--- |
| Pin CLI in `go.mod` | `go get -tool ekesti.dev/etch/cmd/etch` | [Installing the CLI](../../reference/cli.md#installing-the-cli) |
| Zero-flicker live reload | `go tool etch dev --live` | [Live Mode and DevTools](./live-mode-and-devtools.md) |
| Compile `*.etch.wgsl` AOT | `go tool etch shaders` | [`etch shaders`](../../reference/cli.md#etch-shaders) |
| Inspect or probe a live app | `go tool etch ctl status \| tree \| pixel <x> <y> \| audit all` | [Automation and Probing](./ctl-automation-and-probing.md) |
| Record flow to `ui/uitest` | `go tool etch trace gen-test flow.json -o flow_test.go` | [Testing with `ui/uitest`](./testing-with-uitest.md) |
| Build, sign and ship bundles | `go tool etch build --bundle && sign && notarize && package` | [Shipping Checklist](../../reference/cli.md#end-to-end-shipping-checklist) |

::callout
+++
type = "tip"
title = "Agent / CI Verification Gate"
+++
Pass `--json --no-color --timeout 20s` (and `--addr` for a specific session). On headless Linux CI without Wayland, run `go test ./...` with [`ui/uitest`](./testing-with-uitest.md) instead of launching a live window.

```bash [verify.sh]
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id save-btn' \
  'wait_idle_ms 3000' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out verify.png'
```
::
