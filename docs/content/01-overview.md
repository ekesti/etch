+++
title = "Etch Documentation"
nav_title = "Overview"
description = "Native cross-platform desktop UI framework for pure Go (CGO_ENABLED=0) on Metal, Direct3D 12, Vulkan 1.3, and Software."
+++

# Etch Documentation

Pure-Go native desktop UI framework (`ekesti.dev/etch`) rendering on **Metal**, **Direct3D 12**, **Vulkan 1.3**, and deterministic **Software** :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"} :badge[Wayland-only Linux]{variant="warning"}.

- **Native OS integration without CGO:** Windows, menus, dialogs, clipboard, accessibility, and text shaping with no Electron, webview, or C compiler.
- **Scoped UI and display-rate motion:** Retained `ui.Scope`/`ui.Memo`, reactive `ui.State[T]`, Flex/Wrap/Grid layout, headless `kit/*` widgets, AOT `*.etch.wgsl` shaders, and compositor-stepped GPU motion with zero UI rebuilds.
- **Integrated tooling:** `go tool etch dev --live` hot reload, DevTools (`F12`), `go tool etch ctl` inspection, headless `ui/uitest` in `go test`, and pure-Go `.app`/`.exe`/`.deb`/`.tar.gz` packaging.

New to Etch? Start with [Installation](./guides/getting-started/installation.md) and the 25-line [Quickstart](./guides/getting-started/quickstart.md).

::callout
+++
type = "tip"
title = "AI coding agents"
+++
Start with [llms.txt](https://github.com/ekesti/etch/blob/main/llms.txt) and the [AI Agent Guide](./agent-guide.md) (canonical import map, anti-hallucination lookup, hard invariants, and autonomous verification loop). Press :kbd[/] or :kbd[⌘] :kbd[K] to search.
::

## Documentation tracks

:::cards{cols=2}
::card{title="Getting Started" href="/guides/getting-started" description="Install Go 1.27.3+, build your first 25-line window, and complete the multi-pane Notes app tutorial."}
::
::card{title="Core App and UI" href="/guides/core" badge="L2" description="etch.App, windows, flyouts, ui.Scope/Memo, reactive state, layout, styling, rich text, input, IME, and a11y."}
::
::card{title="Motion and Scrolling" href="/guides/motion" badge="L1" description="ChannelBank springs and tweens, Presence enter/exit, FLIP layout transitions, inertial scroll, sticky headers, and pan gestures."}
::
::card{title="Headless Kit" href="/guides/kit" badge="L3" description="Unstyled, accessible widgets across 7 kit/* packages: control, edit, collection, nav, overlay, focus, and pane."}
::
::card{title="Graphics and Shaders" href="/guides/graphics-and-shaders" badge="L0" description="Retained ui.Canvas, PNG/JPEG/SVG assets, AOT *.etch.wgsl shaders, external textures, and backend performance."}
::
::card{title="Platform and System" href="/guides/platform-and-system" description="Native menus, dialogs, clipboard, DnD, tray, notifications, keychain, updater, i18n/RTL, and OS escape hatches."}
::
::card{title="Tooling and Testing" href="/guides/tooling-and-testing" description="Live reload, DevTools (F12), etch ctl probing, headless ui/uitest, and troubleshooting."}
::
::card{title="API Reference" href="/reference" description="Package map, exported Go signatures across all 34 public packages, and CLI reference."}
::
:::

## Package and layer map

Imports flow strictly downward and are enforced on every `go test` by `TestSemanticTierImportDAG` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go). See [Architecture](/architecture) for the frame lifecycle and [Package Map](./reference/packages.md) for every package rule.

```lineform
title "Package Layers & Strict Import DAG"

layer tooling "Tooling & Testing" visible=true

row gap=2.8 align=center {
  cli: box "cmd/etch" note="dev · ctl · build" layer=tooling detail="CLI runner, hot-reload host, shader compiler, and packager"
  group core "Imports Point Down (TestSemanticTierImportDAG)" {
    col gap=1.4 align=stretch {
      kit: box "L3 · kit/*" note="control · edit · collection · nav · overlay · pane · focus" fill=dots
      row gap=1.4 align=stretch {
        etch: box "etch" note="App · Window · Flyout"
        ui: box "L2 · ui" note="Scope · State · Layout · Canvas" accent
      }
      row gap=1.4 align=stretch {
        sys: box "sys/* · i18n" note="menu · dialog · shell"
        motion: box "L1 · motion" note="specs · scroll" fill=grid
        native: box "native/*" note="OS escape hatches"
      }
      row gap=1.4 align=stretch {
        gfx: box "L0 · gfx/*" note="geom · gpu · svg · text" fill=hatch
        gpu: store "GPU / OS" note="Metal · D3D12 · VK · SW" fill=solid
      }
    }
  }
  uitest: box "ui/uitest" note="headless test" accent layer=tooling detail="Deterministic virtual-clock test harness over public APIs"
}

cli.e -> core.etch.w "runs" style=dashed layer=tooling
uitest.w -> core.ui.e "drives" style=signal accent layer=tooling
core.kit.s -> core.etch.n
core.kit.s -> core.ui.n
core.etch.s -> core.sys.n
core.ui.s -> core.motion.n
core.sys.s -> core.gfx.n
core.motion.s -> core.gfx.n
core.native.s -> core.gpu.n style=dashed

dim core.w .. core.e "no internal/* imports from app or kit/*" offset=1.6 accent
```

## Feature-to-docs quick finder

| Task / Goal | Guide | API Reference |
| :--- | :--- | :--- |
| Install Go 1.27.3+, `go tool etch`, and `etch.json` | [Installation](./guides/getting-started/installation.md) | [CLI Reference](./reference/cli.md) |
| First window and counter app | [Quickstart](./guides/getting-started/quickstart.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Complete multi-pane desktop app | [Notes App Tutorial](./guides/getting-started/tutorial-notes-app.md) | [Package Map](./reference/packages.md) |
| Scroll traps, 0px boxes, stale UI, and `DevWarning` codes | [Troubleshooting](./guides/tooling-and-testing/troubleshooting.md) | [Live Mode and DevTools](./guides/tooling-and-testing/live-mode-and-devtools.md) |
| Background work (`ui.Task`, `State.Set`, `root.Post`) | [Roots, Scopes, and State](./guides/core/roots-scopes-and-state.md) · [App and Windows](./guides/core/app-and-windows.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Windows, DPI screens, and `StateKey` persistence | [App and Windows](./guides/core/app-and-windows.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| OS flyouts, portals, dialogs, and focus traps | [Flyouts and Portals](./guides/core/flyouts-and-portals.md) · [Overlays and Focus](./guides/kit/overlays-and-focus.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) · [L3 Kit](./reference/kit-api.md) |
| Rebuilds, memoization, and unmount cleanup | [Roots, Scopes, and State](./guides/core/roots-scopes-and-state.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Flex, Wrap, Grid, Sticky, and virtualized lists | [Layout](./guides/core/layout.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Colors, gradients, squircles, blur, and Light/Dark themes | [Styling and Chrome](./guides/core/styling-and-chrome.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) · [Graphics API](./reference/gfx-api.md) |
| Shortcuts, focus, IME, DnD, and accessibility | [Input, Focus, and DnD](./guides/core/input-focus-and-dnd.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Rich text, selection, and native shaping | [Text and Rich Text](./guides/core/text-and-rich-text.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) · [Graphics API](./reference/gfx-api.md) |
| Springs, tweens, hover leases, and `ReduceMotion` | [Motion and ChannelBank](./guides/motion/motion.md) | [`motion` and `uitest`](./reference/motion-and-testing-api.md) |
| Enter/exit and FLIP layout transitions | [Presence and FLIP](./guides/motion/presence-and-flip.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Inertial scroll, sticky headers, pan, and split panes | [Scroll and Pan](./guides/motion/scroll-and-pan.md) · [Panes](./guides/kit/pane.md) | [L3 Kit](./reference/kit-api.md) |
| Buttons, forms, inputs, tables, trees, and nav | [Controls](./guides/kit/control.md) · [Text Editing](./guides/kit/edit.md) · [Collections](./guides/kit/collection.md) · [Navigation](./guides/kit/nav.md) | [L3 Kit](./reference/kit-api.md) |
| 2D vector canvas, `//go:embed` images, and SVG | [Canvas, Images, and SVG](./guides/graphics-and-shaders/canvas-images-and-svg.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) · [Graphics API](./reference/gfx-api.md) |
| Custom AOT `*.etch.wgsl` shaders | [Shaders and AOT WGSL](./guides/graphics-and-shaders/shaders-wgsl-aot.md) | [Graphics API](./reference/gfx-api.md) · [CLI Reference](./reference/cli.md) |
| Video and zero-copy external GPU textures | [External Textures](./guides/graphics-and-shaders/external-textures-gpu-io.md) | [Graphics API](./reference/gfx-api.md) |
| Frame jank, dirty rects, and GPU pass triage | [Live Mode and DevTools](./guides/tooling-and-testing/live-mode-and-devtools.md) · [Backends and Perf](./guides/graphics-and-shaders/backends-and-performance.md) | [`etch` and `ui`](./reference/etch-and-ui-api.md) |
| Native menus, dialogs, clipboard, and DnD | [Menus, Dialogs, and Clipboard](./guides/platform-and-system/menus-dialogs-and-clipboard.md) | [System and i18n API](./reference/sys-api.md) |
| Tray, notifications, hotkeys, keychain, and updater | [Shell and Desktop](./guides/platform-and-system/shell-and-desktop.md) | [System and i18n API](./reference/sys-api.md) |
| Compiled i18n, plurals, and live RTL | [i18n and Localization](./guides/platform-and-system/i18n-and-localization.md) | [System and i18n API](./reference/sys-api.md) |
| Liquid Glass, Mica, Vulkan, and DMA-BUF handles | [Native Escape Hatches](./guides/platform-and-system/native-platform.md) | [Native Platform API](./reference/native-api.md) |
| Headless tests, virtual clocks, and goldens | [Testing with `ui/uitest`](./guides/tooling-and-testing/testing-with-uitest.md) | [`motion` and `uitest`](./reference/motion-and-testing-api.md) |
| Scriptable live inspection (`etch ctl`) | [`etch ctl` Probing](./guides/tooling-and-testing/ctl-automation-and-probing.md) | [CLI Reference](./reference/cli.md) |
| Sign, notarize, and package `.app`/`.exe`/`.deb` | [CLI Reference](./reference/cli.md) | [CLI Reference](./reference/cli.md) |
| AI agent rules and anti-hallucination map | [AI Agent Guide](./agent-guide.md) | [Package Map](./reference/packages.md) |
