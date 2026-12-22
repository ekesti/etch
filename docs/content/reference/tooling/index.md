+++
title = "Tooling and Testing Reference"
nav_title = "Tooling & Testing"
description = "Decision matrices, tool chooser, and autonomous agent/CI verification workflows across cmd/etch, etch ctl, ui/uitest, and ui.DevRoot diagnostics."
collapsed = true
+++

# Tooling and Testing Reference

Etch ships a pure-Go CLI toolchain (`ekesti.dev/etch/cmd/etch`), a local-only live control plane (`etch ctl`), a deterministic virtual-clock headless test harness (`ekesti.dev/etch/ui/uitest`), and zero-overhead runtime diagnostics (`ui.DevRoot`) :badge[CGO_ENABLED=0]{variant="accent"} :badge[Headless]{variant="tip"}.

## Reference Pages

:::cards{cols=2}
::card{title="CLI Reference (etch)" href="/reference/tooling/cli" badge="13 Commands" description="All 13 cmd/etch subcommands, etch.json manifest schema, OS bundle layouts, signed auto-updates, CI runner matrix, and every ETCH_* environment variable."}
::
::card{title="Control Plane (etch ctl)" href="/reference/tooling/ctl" badge="JSON IPC" description="All etch ctl subcommands, persistent flags, screenshot options, chain step DSL, zero-alloc rule/when predicates, and ETCHFRM2 SHM summary."}
::
::card{title="Headless Testing (ui/uitest)" href="/reference/tooling/uitest" badge="L2 · Headless" description="TestRoot, TestRootOpts, BackendNoop/BackendSoftware, queries, synthetic pointer/keyboard/IME input, virtual clock, MockFlyoutHost, goldens, and parity."}
::
::card{title="Diagnostics and DevTools" href="/reference/tooling/diagnostics" badge="8 Warnings" description="Single source of truth for ui.DevRoot, all 8 runtime DevWarning codes, audit layout/idle/parity issue codes, probe phases, and DevTools Workbench tabs/shortcuts."}
::
:::

## Tool Chooser Matrix

Use the cheapest tool that verifies the contract under test:

| Verification Need | Primary Tool | Backend / Transport | Speed & CI Suitability |
| :--- | :--- | :--- | :--- |
| State transitions, focus/Tab, a11y tree, IME, layout bounds, `DevWarning` gates | [`ui/uitest`](/reference/tooling/uitest) (`BackendNoop`) | Headless in-process (`go test`) | Fastest (~ms/test); `t.Parallel()` safe; runs on any OS without a display server. |
| Visual regression goldens, custom shaders (`WithSoftware`), incremental-vs-full parity | [`ui/uitest`](/reference/tooling/uitest) (`BackendSoftware`) | Headless CPU rasterizer (`go test`) | Deterministic RGBA8 pixel readback; no GPU or display server required. |
| OS-backed [`ui.Flyout`](/reference/core/overlays) menus and popovers in unit tests | [`tv.EnableFlyouts()`](/reference/tooling/uitest#testing-os-backed-flyouts-mockflyouthost) | In-memory `MockFlyoutHost` | Headless; exercises the real `rt.Surface` flyout bridge without OS windows. |
| Live iteration, Tier 0 literal hot-patching, Reload Diff, interactive GPU DevTools | [`go tool etch dev --live`](/reference/tooling/cli#etch-dev) | Process A Host + `ETCHFRM2` SHM | Requires a desktop session (macOS, Windows, or Linux Wayland). |
| Scripted live UI probing, pixel X-Ray, jank capture, software screenshots, automated smoke gates | [`go tool etch ctl`](/reference/tooling/ctl) | Local Unix socket or `127.0.0.1` JSON IPC | Zero idle overhead; single-round-trip `chain` pipelines and zero-alloc `rule`/`when` triggers. |
| Performance timeline export or converting live user flows into `uitest` Go code | [`go tool etch trace`](/reference/tooling/cli#etch-trace) | `export` (Perfetto) / `gen-test` (`uitest`) | Offline conversion of `etch ctl trace stop -o flow.json` recordings. |
| Shader & i18n AOT codegen before raw `go build`/`go test` | [`go tool etch shaders`](/reference/tooling/cli#etch-shaders) & [`etch i18n gen`](/reference/tooling/cli#etch-i18n) | Pure-Go `gogpu/naga` & ICU compiler | Runs on any OS; skipped only when no `*.etch.wgsl` or `locales/*.json` exist. |
| Production binaries, OS bundles, signing, notarization, installers, signed delta updates | [`go tool etch build`](/reference/tooling/cli#etch-build) / `sign` / `notarize` / `package` | Pure-Go cross-compile + OS native signers | Cross-compile `.app`/`.exe`/`.AppDir`/`.deb`/`.tar.gz`/`.zip` from any OS; sign/notarize/DMG on target OS. |

## Autonomous Agent and CI Verification Workflow

Run verification gates in order from fastest/deterministic to live visual inspection:

:::steps
::step{title="1. Run AOT codegen before raw Go commands"}
Whenever `*.etch.wgsl` shaders or `locales/*.json` catalogs change, regenerate Go files first (`go tool etch dev` and `go tool etch build` run these automatically, but raw `go build` / `go test` do not):

```bash [codegen.sh]
go tool etch shaders
go tool etch i18n gen
```
::

::step{title="2. Run pure-Go build, headless uitest, and race detector"}
`ui/uitest` tests require zero OS windows, zero GPU drivers, and zero `Xvfb`. Always gate unit tests on `tv.AssertNoDevWarnings(t)` and `CGO_ENABLED=0` compile cleanliness:

```bash [ci-test.sh]
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go test ./...
CGO_ENABLED=1 go test -race ./...
```
::

::step{title="3. Optional: run golden and rebuild-parity tests"}
Use `BackendSoftware` for deterministic CPU rasterization, and capture diff PNGs on mismatch:

```bash [ci-goldens.sh]
ETCH_GOLDEN_DIFF_DIR=/tmp/etch-golden-diffs go test ./...
# Refresh approved reference PNGs locally:
ETCH_UPDATE_GOLDENS=1 go test ./...
```
::

::step{title="4. Optional: live smoke and visual gate via etch ctl"}
When a desktop session is available (macOS, Windows, or Linux Wayland), launch `go tool etch dev --live` (required for `screenshot` and `capture`) or standalone `ETCH_PROBE_ADDR=127.0.0.1:0`, discover the socket via `sessions`, and execute a single-round-trip `chain` pipeline:

```bash [live-gate.sh]
ADDR=$(go tool etch ctl --json --no-color sessions | jq -r '.data[0].addr')
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id open-settings' \
  'wait-idle:3000ms' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out /tmp/settings-check.png'
```
::
:::

## Platform and Headless CI Constraints

| Environment | Desktop Windows (`etch.App.Run`) | `ui/uitest` (`Noop` / `Software`) | `etch build --bundle` | Native `sign` / `notarize` / `dmg` |
| :--- | :---: | :---: | :---: | :---: |
| **macOS** | Yes (Metal) | Yes | All OS targets | macOS `codesign`, `notarytool`, `hdiutil`, `actool` |
| **Windows** | Yes (D3D12) | Yes | All OS targets | Windows `signtool`, `makensis` (NSIS) |
| **Linux (Wayland)** | Yes (`WAYLAND_DISPLAY`, Vulkan) | Yes | All OS targets | Pure-Go `.deb`, `.rpm`, `.tar.gz`, `.zip` |
| **Linux (Headless CI / X11)** | **No** (Wayland-only; never use `Xvfb`) | **Yes** | All OS targets | Pure-Go `.deb`, `.rpm`, `.tar.gz`, `.zip` |

## Hard Invariants and Anti-Patterns

- **Never use `Xvfb` on Linux CI:** Etch's Linux OS driver is strictly Wayland (`xdg-shell`) and refuses X11. Run `go test ./...` with [`ui/uitest`](/reference/tooling/uitest) instead of spawning a display server.
- **No `ETCH_BACKEND` or `ETCH_SOFTWARE` env var exists:** Desktop windows select hardware GPU automatically (with automatic software fallback on first-frame init error or repeated `ErrDeviceLost`). Select `BackendSoftware` or `BackendNoop` explicitly in `uitest.TestRootOpts.Backend`, or `--backend software` on `etch ctl screenshot`.
- **Always use `wait-idle:<dur>` in CLI `chain` steps:** The CLI step DSL uses hyphenated `wait-idle:3000ms` (whereas the JSON `ChainStep` field name is `"wait_idle_ms": 3000`). Passing `'wait_idle_ms 3000'` as a CLI step string sends an unknown command to the server.
- **Pin `cmd/etch` in `go.mod`:** Prefer `go get -tool ekesti.dev/etch/cmd/etch` and invoke `go tool etch ...` in scripts, `//go:generate`, and CI so CLI codegen stays version-locked to the Go module.
- **Keep `t.Cleanup(tv.Close)` and `tv.AssertNoDevWarnings(t)` in every `uitest`:** Leaking a `TestRoot` leaks offscreen renderers and `ui.Task` goroutines; skipping `AssertNoDevWarnings` masks `l2_anim_heavy_scope`, `frequent_root_rebuild`, and layout/hook faults.

## Conceptual Guides

- [Tooling, DevTools, and Testing Overview](/guides/tooling-and-testing)
- [Live Mode and DevTools Workbench](/guides/tooling-and-testing/live-mode-and-devtools)
- [Automation, Control Plane, and Probing (`etch ctl`)](/guides/tooling-and-testing/ctl-automation-and-probing)
- [Testing with `ui/uitest`](/guides/tooling-and-testing/testing-with-uitest)
- [Troubleshooting and FAQ](/guides/tooling-and-testing/troubleshooting)
