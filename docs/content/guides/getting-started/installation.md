+++
title = "Installation and Environment Setup"
nav_title = "Installation"
description = "Install Go 1.27.3+, configure your zero-CGO environment, verify macOS/Windows/Linux runtime requirements, add the project-scoped etch CLI via go tool etch, and cross-compile OS bundles."
+++

# Installation and Environment Setup

Etch builds and cross-compiles as pure Go :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"} — no Xcode C compiler, MinGW, MSVC, or GTK headers required.

## 1. Go Toolchain and Zero-CGO

- **Go:** **1.27.3+** (`go.mod` specifies `go 1.27.3`).
- **CGO:** `CGO_ENABLED=0` for builds, tests, and cross-compiles (hermetic builds, no platform SDKs at compile time).

::callout{type="note" title="Race detector requires CGO"}
Run `CGO_ENABLED=1 go test -race ./...` only when a host C toolchain is installed.
::

```sh [terminal]
go version
go env CGO_ENABLED GOOS GOARCH
```

## 2. Platform Runtime Requirements

While building requires only Go, **running** an Etch app dynamically loads the host OS's native windowing and GPU libraries at startup. Every platform also includes a deterministic **CPU Software renderer** fallback (`software`) if a hardware GPU is unavailable or if repeated GPU device loss occurs.

:::tabs{group="os" label="Platform"}
::tab{label="macOS" value="macos" badge="Metal 3.0+"}
- **Targets:** `darwin/arm64`, `darwin/amd64` (plus `darwin/universal` fat bundles)
- **OS:** macOS 13.0+ (default bundle `LSMinimumSystemVersion` is `13.0`, configurable in `etch.json`).
- **Windowing:** Native AppKit / CoreAnimation.
- **GPU backend order (`auto`):**
  1. **Metal 3.0+** (`metal`) — primary backend.
  2. **Vulkan 1.3** (`vulkan`, e.g. via MoltenVK) — secondary fallback if Metal cannot initialize.
  3. **Software** (`software`) — automatic fallback if no GPU initializes.
- **Optional Xcode Command Line Tools:** Only needed if you want:
  - Precompiled `.metallib` bytecode embedded by `go tool etch shaders` (otherwise `go tool etch shaders` embeds MSL 3.0 source, which Metal compiles cleanly at runtime—or pass `--no-metallib` to skip `xcrun` explicitly).
  - macOS `.icon` asset catalog compilation (`actool`), code signing (`codesign` via `go tool etch sign`), or Apple notarization (`xcrun notarytool` / `stapler` via `go tool etch notarize`).
::
::tab{label="Windows" value="windows" badge="Direct3D 12"}
- **Targets:** `windows/amd64`, `windows/arm64`
- **OS:** Windows 10 (1903+) or Windows 11 (22H2+ for native Mica/Acrylic backdrop vibrancy).
- **Windowing:** Native Win32 + DirectComposition + UI Automation (UIA).
- **GPU backend order (`auto`):**
  1. **Direct3D 12** (`d3d12`, Shader Model 5.1) — primary backend.
  2. **Software** (`software`) — automatic fallback.
- **No MSVC / Windows SDK required to build:** `go tool etch build --bundle` synthesizes Windows PE resource `.syso` files (application icon and version metadata) in pure Go.
::
::tab{label="Linux" value="linux" badge="Wayland + Vulkan 1.3"}
- **Targets:** `linux/amd64`, `linux/arm64`
- **Display server:** **Wayland-only** (`xdg-shell`, requires `WAYLAND_DISPLAY`) with D-Bus / XDG Desktop Portal integration. Pure X11 and `Xvfb` fail in `App.Run()` (`wayland: connect failed (is WAYLAND_DISPLAY set?)`); use [`ui/uitest`](../tooling-and-testing/testing-with-uitest.md) for headless Linux CI.
- **Runtime shared libraries:** Standard desktop libraries loaded dynamically at runtime:
  - `libvulkan.so.1` (Vulkan 1.3 driver, e.g. Mesa RADV/ANV or NVIDIA) for hardware rendering.
  - `libxkbcommon.so.0` (keyboard layout/keymap handling), Fontconfig / system fonts.
  - A Wayland compositor implementing `xdg-shell` (GNOME, KDE Plasma, Sway, Hyprland, etc.).
- **GPU backend order (`auto`):**
  1. **Vulkan 1.3** (`vulkan`) — requires a physical graphics device exposing Vulkan 1.3 (`VK_KHR_surface`, `VK_KHR_wayland_surface`, synchronization2, dynamic rendering).
  2. **Software** (`software`) — automatic fallback when Vulkan 1.3 or a compatible GPU is absent.
::
:::

::callout
+++
type = "tip"
title = "GPU Prewarming and Diagnostics"
+++
- On **Windows (Direct3D 12)** and **Linux (Vulkan)**, Etch warms up the shared GPU device asynchronously at startup; set `ETCH_NO_GPU_PREWARM=1` to disable startup prewarming on either platform.
- You can inspect the active GPU backend and device diagnostics of a running dev app with `go tool etch ctl diag` or `go tool etch ctl status`, or enable Vulkan validation layers with `ETCH_VK_VALIDATION=1`. See [Backends and Performance](../graphics-and-shaders/backends-and-performance.md) and [CLI Reference](../../reference/cli.md) for all runtime flags and environment variables.
::

## 3. Installing the `etch` CLI

Register `ekesti.dev/etch/cmd/etch` as a project-scoped Go `tool` directive so the CLI stays pinned in lockstep with `ekesti.dev/etch` across teammates and CI (no `$GOPATH/bin` setup needed). It provides [`dev`](../tooling-and-testing/live-mode-and-devtools.md), [`ctl`](../tooling-and-testing/ctl-automation-and-probing.md), `shaders`, [`i18n`](../platform-and-system/i18n-and-localization.md), `icon`, `build --bundle`, `sign`, `notarize`, and `package`.

::code-group

```sh [Project-scoped (recommended)]
# Adds `tool ekesti.dev/etch/cmd/etch` to your project's go.mod
go get -tool ekesti.dev/etch/cmd/etch
go tool etch version
# Example output: etch v0.10.0 (darwin/arm64)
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
# Optional fallback: installs a single global binary into $GOPATH/bin
# (may drift from a project's go.mod version)
CGO_ENABLED=0 go install ekesti.dev/etch/cmd/etch@latest
etch version
```

::

## 4. Creating a New Project

Etch applications are standard Go modules. Prefer the `ekesti.dev/*` vanity import paths (for example, `ekesti.dev/etch`) unless your proxy, mirror, or tooling has issues resolving them. Create a directory, initialize `go.mod`, add `ekesti.dev/etch` along with the project-scoped `etch` CLI tool, and optionally add an `etch.json` manifest so `go tool etch build`, `go tool etch dev`, `go tool etch i18n`, `go tool etch icon`, `go tool etch sign`, and `go tool etch package` read project defaults automatically:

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
  "slug": "hello-etch",
  "id": "com.example.helloetch",
  "version": "0.1.0",
  "main": ".",
  "out": "dist",
  "icon": "resources/icon.png",
  "macos": {
    "minVersion": "13.0"
  },
  "linux": {
    "categories": ["Utility"]
  }
}
```

::

Every field in `etch.json` is optional—omitted fields fall back to sensible conventions (directory name, `0.1.0`, `main: "."`, `out: "dist"`, and `resources/icon.png` if present). Unknown JSON fields are rejected at load time so typos fail fast.

### Verifying Your Environment

Before running `go tool etch dev` or `go test ./...`, add a `main.go` (follow Step 2a of the [Quickstart](./quickstart.md)—it takes ~25 lines). Once `main.go` is in place, verify your setup end to end:

:::steps
::step{title="Launch in dev mode and query live diagnostics"}
Start your app with `go tool etch dev`, then run `go tool etch ctl` from a second terminal:

```sh [terminal]
go tool etch dev
# In another terminal:
go tool etch ctl status
go tool etch ctl diag
```

`go tool etch ctl diag` prints the active GPU backend, viewport scale, surface capabilities, and live frame telemetry.
::
::step{title="Run headless unit tests"}
Once you add [`ui/uitest`](../tooling-and-testing/testing-with-uitest.md) tests (no display server required on macOS, Windows, or Linux CI):

```sh [terminal]
CGO_ENABLED=0 go test ./...
# Optional: when a C toolchain is available, run Go's race detector with CGO_ENABLED=1:
# CGO_ENABLED=1 go test -race ./...
```
::
:::

## 5. Cross-Compilation Matrix

Because Etch uses `CGO_ENABLED=0` and AOT-compiled build-tagged shader files (`shaders_darwin_gen.go`, `shaders_linux_gen.go`, `shaders_windows_gen.go`), you can cross-compile binaries and OS bundles from **any** host OS using `go tool etch build --platform <GOOS>/<GOARCH>`.

| Target `--platform` | Bundle Output (`--bundle`) | Graphics Backend | Notes |
| :--- | :--- | :--- | :--- |
| `darwin/arm64` | `<Name>.app` | Metal 3.0 / Software | Ad-hoc signed automatically when built on macOS (`--skip-sign` to disable) |
| `darwin/amd64` | `<Name>.app` | Metal 3.0 / Software | Intel macOS bundle |
| `darwin/universal` | `<Name>.app` (fat Mach-O) | Metal 3.0 / Software | Builds both `arm64` and `amd64` and links a Universal Mach-O binary in pure Go—works from Linux and Windows hosts too! |
| `windows/amd64` | `<Name>.exe` (+ resources) | Direct3D 12 / Software | Embeds `-H=windowsgui` (disable with `--console`) and synthesizes `.syso` icon/version resources in pure Go |
| `windows/arm64` | `<Name>.exe` (+ resources) | Direct3D 12 / Software | ARM64 Windows executable + resources |
| `linux/amd64` | `<Name>.AppDir` | Vulkan 1.3 / Software | Generates `.desktop` entry, icon hierarchy, and `AppRun`; package to `.tar.gz`/`.deb` with `go tool etch package` |
| `linux/arm64` | `<Name>.AppDir` | Vulkan 1.3 / Software | ARM64 Linux AppDir |

Example cross-platform build commands from a single machine:

```sh [cross-compile.sh]
# Universal macOS .app bundle
go tool etch build --bundle --platform darwin/universal

# Windows GUI executable with embedded icon & version metadata
go tool etch build --bundle --platform windows/amd64

# Linux AppDir ready for `go tool etch package --format tar.gz,deb`
go tool etch build --bundle --platform linux/amd64
```

::callout
+++
type = "note"
title = "Automatic AOT shader compilation"
+++
When your project contains [`*.etch.wgsl`](../graphics-and-shaders/shaders-wgsl-aot.md) custom shaders, `go tool etch build` automatically runs the pure-Go Naga AOT compiler (`go tool etch shaders`) before compiling Go, generating SPIR-V 1.6 (Linux), HLSL SM 5.1 (Windows), and MSL 3.0 / optional `.metallib` (macOS). Pass `--no-shaders` only if you have already run `go tool etch shaders` separately.
::
