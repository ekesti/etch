+++
title = "Getting Started"
nav_title = "Getting Started"
description = "Install Go 1.27.3+ with CGO_ENABLED=0, build your first GPU-rendered desktop window, and complete a multi-pane Notes app tutorial."
+++

# Getting Started

Pure-Go desktop UI :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"} on Metal, Direct3D 12, Vulkan 1.3, and Software. No Electron, no webview, no C compiler.

## Learning Path

:::cards{cols=2}
::card{title="1. Installation and Setup" href="/guides/getting-started/installation" description="Go 1.27.3+, CGO_ENABLED=0, macOS/Windows/Linux runtime requirements (Wayland-only on Linux), go get -tool, etch.json, and cross-compilation."}
::
::card{title="2. Quickstart" href="/guides/getting-started/quickstart" description="25-line minimal counter upgraded to dark mode, control.Button, GPU hover motion, native menus, live reload, and release bundles."}
::
::card{title="3. Tutorial: Multi-Pane Notes App" href="/guides/getting-started/tutorial-notes-app" description="Build Folio end to end: reactive ui.State, keyed ui.For + FLIP, SplitPane, editors, Presence, native menus/dialogs, ui/uitest, plus optional i18n and WGSL shaders."}
::
:::

For runtime architecture details see [Architecture](/architecture); for common pitfalls and `DevWarning` codes see [Troubleshooting and FAQ](../tooling-and-testing/troubleshooting.md).
