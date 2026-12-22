+++
title = "Installation and Environment Setup"
nav_title = "Installation"
description = "Install Go 1.27.3+, configure your zero-CGO environment, verify macOS/Windows/Linux runtime requirements and GPU backend probing, add go tool etch, and cross-compile OS bundles."
+++

# Installation and Environment Setup

Etch builds and cross-compiles as pure Go :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"} — no Xcode C compiler, MinGW, MSVC, or GTK headers required.

For the complete `etch.json` schema, all 13 `etch` CLI subcommands, and every `ETCH_*` environment variable, see the [CLI Reference](/reference/tooling/cli).

## 1. Go Toolchain and Zero-CGO

- **Go:** **1.27.3+** (`go.mod` specifies `go 1.27.3`).
- **CGO:** `CGO_ENABLED=0` for builds, tests, and cross-compiles (hermetic builds with no platform SDKs at compile time).

::callout
+++
type = "note"
title = "Race detector requires CGO"
+++
Run `CGO_ENABLED=1 go test -race ./...` when a host C toolchain is available; standard tests and cross-compiles always run with `CGO_ENABLED=0`.
::

```sh [terminal]
go version
go env CGO_ENABLED GOOS GOARCH
```

## 2. Platform Runtime Requirements and GPU Probing

Building requires only Go, while **running** an Etch desktop app dynamically loads native windowing and GPU libraries at startup. On startup (`internal/rt/renderer.go`), Etch asynchronously prewarms the host's primary GPU device (macOS Metal, Windows D3D12, or Linux Vulkan — disable with `ETCH_NO_GPU_PREWARM=1`) and falls back automatically to the deterministic **CPU Software renderer** if no hardware GPU initializes or if repeated device loss occurs:

```lineform
@title "Per-OS Startup GPU Backend Probe Order"

row gap=2.2 align=center {
  col gap=1.1 align=stretch {
    mac: group "macOS (AppKit)" dir=lr gap=1.3 {
      m1: box "Metal 3.0+" sub="primary · TBDR" accent
      m2: box "Vulkan 1.3" sub="MoltenVK fallback"
    }
    win: group "Windows (Win32)" dir=lr gap=1.3 {
      w1: box "Direct3D 12" sub="SM 5.1 · primary" accent
    }
    lin: group "Linux (Wayland)" dir=lr gap=1.3 {
      l1: box "Vulkan 1.3" sub="sync2 + dyn render" accent
    }
  }
  sw: box "CPU Software" sub="automatic fallback\n& device-loss recovery" fill=hatch
}

mac.m1#e -> mac.m2#w "unavail" style=dashed
mac.m2#e -> sw#w style=dashed
win.w1#e -> sw#w style=dashed
lin.l1#e -> sw#w style=dashed
```

:::tabs{group="os" label="Platform"}
::tab{label="macOS" value="macos" badge="Metal 3.0+"}
- **Targets:** `darwin/arm64`, `darwin/amd64`, and `darwin/universal` fat Mach-O bundles.
- **OS:** macOS 13.0+ (default `LSMinimumSystemVersion`, configurable in `etch.json`).
- **Windowing:** Native AppKit / CoreAnimation.
- **GPU probe order:** Metal 3.0+ → Vulkan 1.3 (MoltenVK) → Software.
- **Optional Xcode Command Line Tools:** Only needed for precompiled `.metallib` bytecode (otherwise `go tool etch shaders` embeds MSL 3.0 source compiled at runtime; pass `--no-metallib` to skip `xcrun`), `.icon` asset catalog compilation (`actool`), `codesign` (`go tool etch sign`), or Apple notarization (`go tool etch notarize`).
::
::tab{label="Windows" value="windows" badge="Direct3D 12"}
- **Targets:** `windows/amd64`, `windows/arm64`.
- **OS:** Windows 10 (1903+) or Windows 11 (22H2+ for native Mica/Acrylic backdrop vibrancy).
- **Windowing:** Native Win32 + DirectComposition + UI Automation (UIA).
- **GPU probe order:** Direct3D 12 (SM 5.1) → Software.
- **No MSVC or Windows SDK required:** `go tool etch build --bundle` synthesizes Windows PE `.syso` icon and version resources in pure Go.
::
::tab{label="Linux" value="linux" badge="Wayland + Vulkan 1.3"}
- **Targets:** `linux/amd64`, `linux/arm64`.
- **Display server:** **Wayland-only** (`xdg-shell`, requires `WAYLAND_DISPLAY`) with D-Bus / XDG Desktop Portal integration. Pure X11 and `Xvfb` fail immediately in `App.Run()` (`wayland: connect failed (is WAYLAND_DISPLAY set?)`); use headless [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) for Linux CI.
- **Runtime shared libraries:** `libvulkan.so.1` (Vulkan 1.3 with `VK_KHR_wayland_surface`, synchronization2, and dynamic rendering), `libxkbcommon.so.0`, Fontconfig, and a Wayland `xdg-shell` compositor.
- **GPU probe order:** Vulkan 1.3 → Software.
::
:::

::callout
+++
type = "tip"
title = "Live GPU diagnostics"
+++
Inspect the active backend, residency tier, and frame timings of a running dev app with `go tool etch ctl status` or `go tool etch ctl diag` (enable Vulkan validation layers with `ETCH_VK_VALIDATION=1`). See [Backends and Performance](/guides/graphics-and-shaders/backends-and-performance) and [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends).
::

## 3. Installing the `etch` CLI

Register `ekesti.dev/etch/cmd/etch` as a project-scoped Go `tool` directive so the CLI stays pinned in lockstep with `ekesti.dev/etch` across teammates, coding agents, and CI:

::code-group

```sh [Project-scoped (recommended)]
go get -tool ekesti.dev/etch/cmd/etch
go tool etch version
```

```sh [Shell completion (Zsh)]
# Supports bash, zsh, fish, and powershell
go tool etch completion zsh > "${fpath[1]}/_etch"
```

```sh [Optional shell function]
# Add to ~/.zshrc or ~/.bashrc to type `etch ...` inside any project
etch() { go tool etch "$@"; }
```

```sh [Global install (optional)]
CGO_ENABLED=0 go install ekesti.dev/etch/cmd/etch@latest
etch version
```

::

## 4. Creating a New Project

Etch apps are standard Go modules using `ekesti.dev/etch` vanity imports. Add an optional `etch.json` manifest so `dev`, `build`, `shaders`, `i18n`, `icon`, `sign`, and `package` share project metadata (every field is optional and unknown keys fail fast — see the full schema in [CLI Reference](/reference/tooling/cli)):

::code-group

```sh [init.sh]
mkdir hello-etch && cd hello-etch
go mod init example.com/hello-etch
go get ekesti.dev/etch
go get -tool ekesti.dev/etch/cmd/etch
```

```json [etch.json]
{
  "name": "Hello Etch",
  "id": "com.example.helloetch",
  "version": "0.1.0",
  "out": "dist"
}
```

::

### Verifying Your Environment

After adding a minimal `main.go` (Step 2 of the [Quickstart](/guides/getting-started/quickstart)), verify both live probing and headless tests:

:::steps
::step{title="Launch in dev mode and query live diagnostics"}
```sh [terminal]
go tool etch dev
# In another terminal:
go tool etch ctl status
go tool etch ctl diag
```
::
::step{title="Run headless zero-CGO tests"}
[`ui/uitest`](/reference/tooling/uitest) runs deterministically without a display server on macOS, Windows, and Linux CI (never use `Xvfb`):

```sh [terminal]
CGO_ENABLED=0 go test ./...
# Optional when a host C toolchain is installed:
# CGO_ENABLED=1 go test -race ./...
```
::
:::

## 5. Pure-Go Cross-Compilation

Because Etch compiles with `CGO_ENABLED=0` and AOT-generates build-tagged shader files (`shaders_darwin_gen.go`, `shaders_linux_gen.go`, `shaders_windows_gen.go`), any host OS can cross-compile native bundles for macOS (including Universal fat Mach-O binaries), Windows, and Linux:

```lineform
@title "Pure-Go Cross-Compilation Matrix (CGO_ENABLED=0)"

row gap=2.2 align=center {
  host: box "Any Host OS" sub="macOS · Win · Linux" fill=solid
  cli: box "go tool etch build" sub="CGO_ENABLED=0\nNaga AOT · i18n" accent
  targets: group "Target Bundles" badge="PURE GO" gap=1.0 {
    mac: box "darwin/universal" sub=".app fat Mach-O · Metal / SW" fill=dots
    win: box "windows/{amd64,arm64}" sub=".exe + .syso · D3D12 / SW" fill=dots
    lin: box "linux/{amd64,arm64}" sub=".AppDir · Vulkan 1.3 / SW" fill=dots
  }
}

host#e -> cli#w style=signal
cli#e -> [targets.mac#w, targets.win#w, targets.lin#w] style=signal accent
```

```sh [cross-compile.sh]
# Universal macOS .app bundle (builds arm64 + amd64 and links fat Mach-O in pure Go)
go tool etch build --bundle --platform darwin/universal

# Windows GUI executable (-H=windowsgui) with embedded icon & version .syso
go tool etch build --bundle --platform windows/amd64

# Linux AppDir ready for `go tool etch package --format tar.gz,deb`
go tool etch build --bundle --platform linux/amd64
```

`go tool etch build` automatically runs `go tool etch shaders` (Naga pure-Go AOT compiler for [`*.etch.wgsl`](/guides/graphics-and-shaders/shaders-wgsl-aot)) and `go tool etch i18n gen` before compiling Go. For all target flags, code signing, notarization, and packaging formats, see the [CLI Reference](/reference/tooling/cli).
