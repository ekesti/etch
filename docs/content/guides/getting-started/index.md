+++
title = "Getting Started"
nav_title = "Getting Started"
description = "Install Go 1.27.3+ with CGO_ENABLED=0, build your first GPU-rendered desktop window, and complete a multi-pane Notes app tutorial."
+++

# Getting Started

Pure-Go desktop UI :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"} on Metal, Direct3D 12, Vulkan 1.3, and Software. No Electron, no webview, no C compiler.

Etch is an **agent-first framework**: these Getting Started guides give humans a clear mental model and runnable apps, while coding agents can pair them with the [Agent Guide](/agent-guide) and the nested [API Reference](/reference) to build and verify desktop software autonomously.

```lineform
@title "Etch Onboarding Path"

col gap=1.4 align=center {
  row gap=1.8 align=center {
    inst: box "1. Installation" sub="Go 1.27.3 · CGO=0" fill=solid
    qs: box "2. Quickstart" sub="25-line Counter"
  }
  tut: box "3. Folio Notes Tutorial" sub="SplitPane · ui.For FLIP · Presence · uitest" accent
  row gap=1.5 align=stretch {
    guides: box "Conceptual Guides" sub="Core · Motion · Kit · Gfx" fill=dots
    ref: box "API Reference" sub="/reference/* (34 pkgs)" fill=dots accent
    agent: box "Agent Guide" sub="Invariants · ctl · uitest" fill=hatch
  }
}

inst#e -> qs#w style=signal
qs#s -> tut#n style=signal accent
tut#s -> [guides#n, ref#n, agent#n] style=signal
```

## Learning Path

:::cards{cols=2}
::card{title="1. Installation and Setup" href="/guides/getting-started/installation" badge="Setup" description="Go 1.27.3+, CGO_ENABLED=0, macOS/Windows/Linux runtime requirements (Wayland-only on Linux), go get -tool, etch.json, and cross-compilation."}
::
::card{title="2. Quickstart" href="/guides/getting-started/quickstart" badge="25 Lines" description="25-line minimal counter upgraded to dark mode, ui.Scope, ui.Textf, control.Button, GPU hover motion, native menus, live reload, and release bundles."}
::
::card{title="3. Tutorial: Multi-Pane Notes App" href="/guides/getting-started/tutorial-notes-app" badge="End to End" description="Build Folio end to end: fine-grained ui.State, keyed ui.For + FLIP, SplitPane, editors, Presence, native menus and dialogs, ui/uitest, plus optional i18n and WGSL shaders."}
::
::card{title="Agent Guide and API Reference" href="/agent-guide" badge="Agent-First" description="Canonical imports, hard invariants, headless uitest + live etch ctl verification loops, and exhaustive symbol references under /reference."}
::
:::

For runtime architecture details see [Architecture](/architecture); for common pitfalls and `DevWarning` triage see [Troubleshooting and FAQ](/guides/tooling-and-testing/troubleshooting) and [Diagnostics Reference](/reference/tooling/diagnostics).
