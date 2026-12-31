![Etch — Native desktop UI in pure Go](.github/assets/banner.svg)

## Etch

Native cross-platform desktop UI framework for pure Go (`CGO_ENABLED=0`) on macOS, Windows, and Linux Wayland. Etch renders directly via **Metal**, **Direct3D 12**, **Vulkan 1.3**, and a deterministic **Software** backend — with native OS windows, text shaping, 120+ Hz GPU animations, AOT WGSL shaders, and headless `go test` support. No Electron, webviews, or C compiler.

[Docs](docs/content/index.md) · [Examples](examples/README.md) · [llms.txt](llms.txt) · [AGENTS.md](AGENTS.md) · [License](LICENSE)

### Quick Start

Requires Go 1.27.3+ (`CGO_ENABLED=0`). Prefer `ekesti.dev/*` vanity import paths unless a proxy or tool cannot resolve them. On Linux, desktop windows require Wayland (`WAYLAND_DISPLAY`); use `ui/uitest` for headless CI.

```sh
go get ekesti.dev/etch
go get -tool ekesti.dev/etch/cmd/etch
go tool etch dev --live
```

See the [Quickstart guide](docs/content/guides/getting-started/quickstart.md) and [examples/](examples/README.md) for runnable apps.

### Tooling

- **`go tool etch dev [--live]`** — Build-before-swap hot reload, persistent GPU/state window, and DevTools Workbench.
- **`go tool etch shaders`** — Ahead-of-time `*.etch.wgsl` compilation to SPIR-V, MSL/metallib, and HLSL.
- **`go tool etch ctl` / `trace`** — Scriptable UI tree inspection, pixel probing, audits, input synthesis, and screenshots.
- **`go tool etch build` / `package`** — Cross-compiled binaries, `.app` bundles, signing, notarization, and release archives.
- **`ui/uitest`** — Deterministic headless testing in `go test` with virtual clocks and golden assertions.

### Architecture

- **Platform & Text** (`etch`, `sys/*`, `native/*`, `gfx/text`, `i18n`) — Pure-Go windowing, menus, dialogs, clipboard, accessibility, CoreText/DirectWrite/Pango shaping, and localization.
- **L0 GPU Scene** (`gfx/gpu`, `gfx/geom`, `gfx/svg`) — Retained scene graph with Metal, D3D12, Vulkan 1.3, and Software renderers plus AOT WGSL shaders.
- **L1 Motion** (`motion`) — Display-rate springs, tweens, scroll physics, hover leases, and FLIP transitions without UI tree rebuilds.
- **L2 UI & L3 Kit** (`ui`, `kit/*`) — Retained-arena UI tree with Flex/Wrap/Grid layout, reactive `State[T]`, and 7 headless accessible primitive packages.

### Contributing

```sh
direnv allow           # Nix dev shell from flake.nix
CGO_ENABLED=0 go test ./...
```

### License

Copyright © 2026 Yu (Ekesti Labs)

Etch is licensed under the [Apache License 2.0](LICENSE).

Portions of the underlying platform, text, and shell substrate descend from MyGo 0.x (Copyright © 2026 MyGo contributors, MIT License), though most of that code has since been heavily rewritten and extended.
