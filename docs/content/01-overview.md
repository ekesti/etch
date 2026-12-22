+++
title = "Etch Documentation"
nav_title = "Overview"
description = "Agent-first native cross-platform desktop UI framework for pure Go (CGO_ENABLED=0) on Metal, Direct3D 12, Vulkan 1.3, and Software."
+++

# Etch Documentation

Etch (`ekesti.dev/etch`) is an **agent-first**, pure-Go native desktop UI framework rendering on **Metal**, **Direct3D 12**, **Vulkan 1.3**, and deterministic **Software** :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"} :badge[Wayland-only Linux]{variant="warning"}.

- **Native OS integration without CGO:** Windows, menus, dialogs, clipboard, accessibility, and native text shaping with no Electron, webview, or C compiler.
- **Scoped UI and display-rate motion:** Retained `ui.Scope`/`ui.Memo`, reactive `ui.State[T]`, Flex/Wrap/Grid layout, headless `kit/*` widgets, AOT `*.etch.wgsl` shaders, and compositor-stepped GPU motion with zero UI rebuilds.
- **Built for humans and coding agents:** **Guides** (`/guides/*`) teach mental models, architecture, visual intuition, and pitfalls; the **nested API Reference** (`/reference/*`) delivers exhaustive types, defaults, decision matrices, hard invariants, and `uitest`/`etch ctl` verification hooks per domain.

New to Etch? Start with [Installation](/guides/getting-started/installation) and the 25-line [Quickstart](/guides/getting-started/quickstart).

::callout
+++
type = "tip"
title = "AI coding agents"
+++
Start with [`llms.txt`](https://github.com/ekesti/etch/blob/main/llms.txt), the [AI Agent Guide](/agent-guide), and the [Package Map](/reference/packages), then load only the nested `/reference/{core,motion,kit,graphics,platform,tooling}/*` leaf you need. Press :kbd[/] or :kbd[⌘] :kbd[K] to search.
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
::card{title="API Reference" href="/reference" description="Agent-first nested reference across 6 domains, 34 public packages, 13 CLI commands, and 8 DevWarning codes."}
::
:::

## Package and layer map

Imports flow strictly downward and are enforced on every `go test` by `TestSemanticTierImportDAG` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go). Note that `kit/*` imports public packages only and **never** imports root `etch` or `internal/*`, while root `etch` sits above L1 `internal/rt`. See [Architecture](/architecture) for the frame lifecycle and [Package Map](/reference/packages) for every package rule.

```lineform
@title "Package Layers and Enforced Import DAG"

@style tool {
  layer=tooling
}

@layer tooling "Tooling and Testing" visible=true

col gap=1.3 align=center {
  row gap=2.4 align=center {
    uitest: box "ui/uitest" sub="Headless harness" accent use=tool detail="Deterministic virtual-clock test harness; forbids root etch, kit/*, native/*"
    cli: box "cmd/etch" sub="13 CLI commands" use=tool detail="dev, ctl, trace, build, keygen, shaders, icon, sign, notarize, package, i18n, version, completion"
  }
  core: group "Imports Point Down (TestSemanticTierImportDAG)" padding=0.9 {
    col gap=1.2 align=stretch {
      row gap=1.6 align=stretch {
        kit: box "L3 · kit/* (7 pkgs)" sub="Public only · no etch" color=accent fill=dots detail="control, edit, collection, nav, overlay, pane, focus — never imports root etch or internal/*"
        nat: box "Host Services & Native" sub="sys/{dialog,menu,shell}\nnative/{macos,windows}" detail="Whitelisted root etch importers; native/linux omits etch"
      }
      row gap=1.6 align=stretch {
        ui: box "L2 · ui" sub="Scope · State · Layout" color=blue accent detail="Retained arena, scopes, ui/layout*.go, Canvas"
        etch: box "Root · etch" sub="App · Window · Flyout" color=cyan detail="Sits above L1: imports internal/rt, internal/os/*, gfx/*, sys/*"
      }
      row gap=1.6 align=stretch {
        sys: box "sys/* · i18n" sub="input · theme · locale" detail="Cross-platform zero-CGO services; sys/transfer is a 0-import leaf"
        motion: box "L1 · motion · rt" sub="ChannelBank · Hit · Dirty" fill=grid detail="motion imports only gfx/geom & sys/input; internal/rt owns compositor"
      }
      gfx: box "L0 · gfx/* · GPU Backends · OS Substrate (c0)" sub="geom · gpu · svg · text · Metal · D3D12 · Vulkan 1.3 · Software" fill=hatch detail="gfx/geom is a 0-import leaf; internal/gpu/* imports internal/os/driver"
    }
  }
}

uitest#s -> core.ui#n "drives" style=signal accent use=tool
cli#s -> core.etch#n "runs / builds" style=dashed use=tool
core.kit#s -> core.ui#n "public only" style=signal accent
core.nat#s -> core.etch#n "etch hooks"
core.ui#e -> core.etch#w
core.ui#s -> core.sys#n
core.etch#s -> core.motion#n style=signal
[core.sys#s, core.motion#s] -> core.gfx#n
```

## Feature-to-docs quick finder

| Task or Goal | Human Guide | Agent API Reference |
| :--- | :--- | :--- |
| Install Go 1.27.3+, `go tool etch`, and `etch.json` | [Installation](/guides/getting-started/installation) | [CLI Reference](/reference/tooling/cli) |
| First window and counter app | [Quickstart](/guides/getting-started/quickstart) | [App and Windows](/reference/core/app-and-windows) · [Roots and State](/reference/core/roots-scopes-and-state) |
| Complete multi-pane desktop app | [Notes App Tutorial](/guides/getting-started/tutorial-notes-app) | [Package Map](/reference/packages) |
| Scroll traps, 0px boxes, stale UI, and `DevWarning` codes | [Troubleshooting](/guides/tooling-and-testing/troubleshooting) | [Diagnostics Reference](/reference/tooling/diagnostics) |
| Background work (`ui.Task`, `UseAsync`, `State.Update`, `Root.Post`) | [Roots, Scopes, and State](/guides/core/roots-scopes-and-state) · [App and Windows](/guides/core/app-and-windows) | [Roots and State](/reference/core/roots-scopes-and-state) · [Core Index](/reference/core) |
| Windows, DPI screens, and `StateKey` persistence | [App and Windows](/guides/core/app-and-windows) | [App and Windows](/reference/core/app-and-windows) |
| OS flyouts, portals, dialogs, and focus traps | [Flyouts and Portals](/guides/core/flyouts-and-portals) · [Overlays and Focus](/guides/kit/overlays-and-focus) | [Overlays](/reference/core/overlays) · [Kit Overlay](/reference/kit/overlay) · [Kit Focus](/reference/kit/focus) |
| Rebuilds, memoization, and unmount cleanup | [Roots, Scopes, and State](/guides/core/roots-scopes-and-state) | [Roots and State](/reference/core/roots-scopes-and-state) |
| Flex, Wrap, Grid, Sticky, and virtualized lists | [Layout](/guides/core/layout) | [Layout Reference](/reference/core/layout) |
| Colors, gradients, squircles, blur, `Cache`, and Light/Dark themes | [Styling and Chrome](/guides/core/styling-and-chrome) | [Styling and Chrome](/reference/core/styling-and-chrome) · [Backends and Cache](/reference/graphics/external-textures-and-backends) |
| Shortcuts, quiet pointer focus, IME, DnD, and accessibility | [Input, Focus, and DnD](/guides/core/input-focus-and-dnd) | [Input, Focus, and Access](/reference/core/input-focus-and-access) · [Input and A11y](/reference/platform/input-and-a11y) |
| Rich text, selection, and native shaping | [Text and Rich Text](/guides/core/text-and-rich-text) | [Text and `gfx/text`](/reference/core/text) |
| Springs, tweens, hover leases, and `ReduceMotion` | [Motion and ChannelBank](/guides/motion/motion) | [Specs and Channels](/reference/motion/specs-and-channels) · [Motion Index](/reference/motion) |
| Enter/exit and FLIP layout transitions | [Presence and FLIP](/guides/motion/presence-and-flip) | [Presence and FLIP](/reference/motion/presence-and-flip) |
| Inertial scroll, sticky headers, pan, and split panes | [Scroll and Pan](/guides/motion/scroll-and-pan) · [Panes](/guides/kit/pane) | [Scroll and Pan](/reference/motion/scroll-and-pan) · [Kit Pane](/reference/kit/pane) |
| Buttons, forms, inputs, tables, trees, and nav | [Controls](/guides/kit/control) · [Text Editing](/guides/kit/edit) · [Collections](/guides/kit/collection) · [Navigation](/guides/kit/nav) | [Kit Index](/reference/kit) · [Control](/reference/kit/control) · [Edit](/reference/kit/edit) · [Collection](/reference/kit/collection) · [Nav](/reference/kit/nav) |
| 2D vector canvas, `//go:embed` images, and SVG | [Canvas, Images, and SVG](/guides/graphics-and-shaders/canvas-images-and-svg) | [Geom and Canvas](/reference/graphics/geom-and-canvas) · [SVG Reference](/reference/graphics/svg) |
| Custom AOT `*.etch.wgsl` shaders | [Shaders and AOT WGSL](/guides/graphics-and-shaders/shaders-wgsl-aot) | [WGSL Shaders](/reference/graphics/shaders-wgsl) · [CLI Reference](/reference/tooling/cli#etch-shaders) |
| Video and zero-copy external GPU textures | [External Textures](/guides/graphics-and-shaders/external-textures-gpu-io) | [External Textures and Backends](/reference/graphics/external-textures-and-backends) |
| Frame jank, dirty rects, and GPU pass triage | [Live Mode and DevTools](/guides/tooling-and-testing/live-mode-and-devtools) · [Backends and Perf](/guides/graphics-and-shaders/backends-and-performance) | [Backends and Triage](/reference/graphics/external-textures-and-backends) · [Diagnostics](/reference/tooling/diagnostics) |
| Native menus, dialogs, clipboard, and DnD | [Menus, Dialogs, and Clipboard](/guides/platform-and-system/menus-dialogs-and-clipboard) | [Menus, Dialogs, and Clipboard](/reference/platform/menus-dialogs-clipboard) |
| Tray, notifications, hotkeys, keychain, watch, proxy, and updater | [Shell and Desktop](/guides/platform-and-system/shell-and-desktop) | [Shell and System](/reference/platform/shell-and-system) |
| Compiled i18n, plurals, and live RTL | [i18n and Localization](/guides/platform-and-system/i18n-and-localization) | [i18n and Locale](/reference/platform/i18n-and-locale) |
| Liquid Glass, Mica, Vulkan, and DMA-BUF handles | [Native Escape Hatches](/guides/platform-and-system/native-platform) | [Native Platform Reference](/reference/platform/native) |
| Headless tests, virtual clocks, and goldens | [Testing with `ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) | [`ui/uitest` Reference](/reference/tooling/uitest) |
| Scriptable live inspection (`etch ctl`) | [`etch ctl` Probing](/guides/tooling-and-testing/ctl-automation-and-probing) | [`etch ctl` Reference](/reference/tooling/ctl) |
| Sign, notarize, and package `.app`/`.exe`/`.deb` | [Installation](/guides/getting-started/installation) | [CLI Reference](/reference/tooling/cli) |
| AI agent rules and anti-hallucination map | [AI Agent Guide](/agent-guide) | [Package Map](/reference/packages) · [API Reference](/reference) |
