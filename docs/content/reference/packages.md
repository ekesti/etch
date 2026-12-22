+++
title = "Package Map and Import Rules"
nav_title = "Package Map"
description = "Directory of all 34 public packages in ekesti.dev/etch, architectural tiers, and TestSemanticTierImportDAG import boundary rules."
+++

# Package Map and Import Rules

Directory of all **34 public packages** in `ekesti.dev/etch` :badge[L3–L0]{variant="accent"} :badge[CGO_ENABLED=0]{variant="info"} — a strict acyclic DAG with zero `internal/*` leaks, enforced on every `go test` run by `TestSemanticTierImportDAG` and `TestNoExportedInternalTypeLeaks` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go).

## Semantic-Tier Import DAG

```lineform inspector
@title "Semantic-Tier Import DAG (TestSemanticTierImportDAG)"
@port_labels

@style pub { color=cyan style=signal }
@style host { color=blue style=signal }
@style priv { color=red style=dashed }

grid cols=3 col_gap=2.2 row_gap=1.6 align=stretch {
  ex: box "examples/*" sub="public APIs · no native" col=1 row=1 detail="Public cross-platform APIs only; forbids internal/*, native/*, and ui/uitest (tests forbid internal/* and native/*)"
  l3: box "L3 · kit/*" sub="7 pkgs · no etch / int*" col=2 row=1 fill=dots color=cyan detail="Public packages only (ui, motion, gfx/*, sys/*, i18n, kit/*); forbids internal/*, ui/uitest, and root etch"
  uitest: box "ui/uitest" sub="no etch · kit · native" col=3 row=1 color=blue detail="Headless test harness; allows whitelisted ui internal bridges, forbids root etch, kit/*, native/*, and cmd/*"

  nat: box "native/macos · win · linux" sub="mac/win +etch · linux no" col=1 row=2 fill=hatch color=yellow detail="OS escape hatches bridging internal/gpu/* and internal/os/{driver,host}; macos and windows may import root etch, linux may not"
  ui: box "L2 · ui" sub="etch · motion · gfx · sys" col=2 row=2 accent ports=[
    { id="kit", side=n, label="kit", along=0.5 },
    { id="test", side=e, label="test", along=0.35 }
  ] detail="Retained arena UI importing etch, motion, gfx/*, sys/*, i18n, and whitelisted internal/{gfx,rt,probe,uibridge,os/input,os/host}"
  cmd: box "cmd/etch" sub="13 CLI subcommands" col=3 row=2 fill=solid detail="Pure-Go developer CLI, live host, shader/i18n codegen, and packager"

  sys_e: box "sys/dialog · menu · shell" sub="whitelisted +etch" col=1 row=3 color=cyan detail="System packages permitted by isAllowedRootEtchImporter to import root etch"
  etch: box "etch (Root Host)" sub="rt · os/host · gfx · sys" col=2 row=3 accent fill=solid ports=[
    { id="ui", side=n, label="ui", along=0.5 },
    { id="nat", side=w, label="mac/win", along=0.25 },
    { id="sys_in", side=w, label="sys", along=0.75 },
    { id="sys_o", side=e, label="sys", along=0.5 },
    { id="os", side=s, label="host", along=0.18 },
    { id="l1", side=s, label="rt", along=0.5 },
    { id="l0", side=s, label="gfx", along=0.82 }
  ] detail="Root app/window host importing internal/rt, internal/os/{bootstrap,content,driver,host}, devhost/{client,devparam}, gfx/*, and sys/* (never internal/gpu or OS backends)"
  sys_o: box "sys/* (other) · i18n" sub="no etch · rt · gpu" col=3 row=3 color=blue detail="Other sys/* packages and i18n — forbidden from importing root etch, ui, kit, native, internal/rt, or internal/gpu"

  int: box "internal/gpu · os" sub="blocked external" col=1 row=4 color=red fill=hatch detail="internal/gpu/* (Metal/D3D12/Vulkan/Software) and internal/os/* — external imports blocked by Go and TestSemanticTierImportDAG"
  l1: box "L1 · motion · rt" sub="motion: geom + input" col=2 row=4 fill=grid color=cyan detail="motion imports only gfx/geom and sys/input; internal/rt imports motion, gfx/*, internal/{gfx,gpu,os/{driver,host,input}}"
  l0: box "L0 · gfx/gpu · svg · text" sub="gfx/* & internal/gfx/*" col=3 row=4 fill=hatch color=green detail="Graphics packages restricted to gfx/* and internal/gfx/* only"

  leaf: box "Leaf · gfx/geom · sys/transfer" sub="zero module imports (stdlib only)" col=1 row=5 col_span=3 fill=solid detail="Zero ekesti.dev/etch/* imports; safe dependency floor for every tier"
}

ex#e -> l3#w style=dashed
l3#s -> ui.kit use=pub
uitest#w -> ui.test use=pub
cmd#s -> sys_o#n style=dashed
nat#e -> etch.nat use=host
sys_e#e -> etch.sys_in use=host
ui#s -> etch.ui use=host
etch.sys_o -> sys_o#w use=host
etch.os -> int#n:0.75 use=priv
etch.l1 -> l1#n use=pub
etch.l0 -> l0#n:0.25 use=pub
l1#e -> l0#w use=pub
sys_o#s -> l0#n:0.75 color=blue
int#s -> leaf#n:0.16 "geom" use=priv
l1#s -> leaf#n:0.5 use=pub
l0#s -> leaf#n:0.84 use=pub

@step "1. Public App & L3 Tiers" focus=[ex, l3, uitest, ui] wires=[ex->l3, l3->ui.kit, uitest->ui.test] caption="examples/*, L3 kit/*, and ui/uitest build on public ui; neither kit/* nor ui/uitest may import root etch."
@step "2. Whitelisted Root etch Boundary" focus=[ui, nat, sys_e, etch, sys_o, cmd] wires=[ui->etch.ui, nat->etch.nat, sys_e->etch.sys_in, etch.sys_o->sys_o, cmd->sys_o] caption="Only ui, sys/{dialog,menu,shell}, native/{macos,windows} (never native/linux), devhost/*, and examples/* pass isAllowedRootEtchImporter."
@step "3. L1 / L0 & Zero-Dep Leaf Floor" focus=[etch, sys_o, int, l1, l0, leaf] wires=[etch.os->int, etch.l1->l1, etch.l0->l0, l1->l0, sys_o->l0, int->leaf, l1->leaf, l0->leaf] caption="Root etch bridges internal/os/host and internal/rt; internal, L1, and L0 tiers bottom out on stdlib-only Leaf packages."
```

## Complete Public Package Index

### Core Application, UI, Motion, and Testing

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch`](/reference/core/app-and-windows) | App / Windowing | `App`, native `Window`, `NewFlyout` ([Overlays](/reference/core/overlays)), `Screen`, `Content`, `RunOnMain`, OS drag-out, window state. ([App and Windows](/guides/core/app-and-windows)) |
| [`ekesti.dev/etch/ui`](/reference/core) | L2 UI | `Root`, `Ctx`, `Node`, `Scope`, `Memo`, `State[T]` ([Roots & State](/reference/core/roots-scopes-and-state)), [Layout](/reference/core/layout), [Styling](/reference/core/styling-and-chrome), [Text](/reference/core/text), [Input & Access](/reference/core/input-focus-and-access), [Overlays](/reference/core/overlays), [Motion](/reference/motion/specs-and-channels), [Canvas](/reference/graphics/geom-and-canvas), and [`DevRoot`](/reference/tooling/diagnostics). ([Core Guides](/guides/core)) |
| [`ekesti.dev/etch/motion`](/reference/motion/specs-and-channels) | L1 Motion | Pure-Go `SpringSpec`/`State`, `TweenSpec`/`State`, `TransitionSpec`/`State`, `ScrollSpec`/`State`. ([Motion](/guides/motion/motion)) |
| [`ekesti.dev/etch/ui/uitest`](/reference/tooling/uitest) | Testing | Headless `TestRoot`, node queries, synthetic events, virtual clock, `MockFlyoutHost`, goldens, parity checks. ([Testing](/guides/tooling-and-testing/testing-with-uitest)) |

### L3 Headless Component Kit (`kit/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/kit`](/reference/kit) | L3 Overview | Package documentation index for optional L3 headless primitives (no runtime symbols). ([Kit Overview](/guides/kit)) |
| [`ekesti.dev/etch/kit/control`](/reference/kit/control) | L3 Kit | `Button`, `Link`, `Checkbox`, `Switch`, `RadioGroup`, `Slider`, `Progress`, `Meter`, `ObservedText`, `Disclosure`, `Accordion`, `FormField`, `ColorPicker`, `Calendar`, `DatePicker`. ([Controls](/guides/kit/control)) |
| [`ekesti.dev/etch/kit/edit`](/reference/kit/edit) | L3 Kit | `gfx/text`-backed `TextBuffer` (UTF-16/IME, undo/redo), `TextInput`, `TextArea`, `NumberInput`. ([Text Editing](/guides/kit/edit)) |
| [`ekesti.dev/etch/kit/collection`](/reference/kit/collection) | L3 Kit | `Listbox`, `Select`, `Combobox`, `CommandPalette`, `Table`, `TreeView`, `Sortable`, `TagInput`. ([Collections](/guides/kit/collection)) |
| [`ekesti.dev/etch/kit/nav`](/reference/kit/nav) | L3 Kit | `Tabs`, `Toolbar` (`CurrentToolbar`/`RegisterToolbarItem`), `Breadcrumb`, `Segmented`. ([Navigation](/guides/kit/nav)) |
| [`ekesti.dev/etch/kit/overlay`](/reference/kit/overlay) | L3 Kit | `Popover`, `HoverCard`, `Tooltip`, `Menu`, `AttachMenu`, `ContextMenu`, `MenuBar`, `Dialog`, `AlertDialog`, `Sheet`, `Toaster`. ([Overlays and Focus](/guides/kit/overlays-and-focus)) |
| [`ekesti.dev/etch/kit/pane`](/reference/kit/pane) | L3 Kit | `SplitPane`, `PanelGroup`, `Sidebar`, `ScrollArea`. ([Panes](/guides/kit/pane)) |
| [`ekesti.dev/etch/kit/focus`](/reference/kit/focus) | L3 Kit | Roving focus controllers, WAI-ARIA typeahead, selection models, dismiss reasons, hover-delay groups. ([Overlays and Focus](/guides/kit/overlays-and-focus)) |

### Graphics and Text (`gfx/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/gfx/geom`](/reference/graphics/geom-and-canvas) | Leaf | Zero-dependency 2D geometry (`Point`, `Size`, `Insets`, `RectF`, `Transform2D`). ([Canvas and SVG](/guides/graphics-and-shaders/canvas-images-and-svg)) |
| [`ekesti.dev/etch/gfx/gpu`](/reference/graphics/external-textures-and-backends) | L0 GPU | `ImageHandle`, `MaterialHandle`, `TextureHandle`, `ShaderAsset`, `MaterialDesc` ([Shaders](/reference/graphics/shaders-wgsl)), `ExternalTextureDesc`. ([Shaders](/guides/graphics-and-shaders/shaders-wgsl-aot)) |
| [`ekesti.dev/etch/gfx/svg`](/reference/graphics/svg) | L0 Graphics | Pure-Go SVG parser, CSS cascade, path/stroke/paint compiler (`Doc`, `Parse`, `NewDoc`, `PathBuilder`). ([Canvas and SVG](/guides/graphics-and-shaders/canvas-images-and-svg)) |
| [`ekesti.dev/etch/gfx/text`](/reference/core/text) | L0 Graphics | Native shaping (CoreText/DirectWrite/Pango), wrapping, `DocLayout`, caret/selection, glyph outlines. ([Text](/guides/core/text-and-rich-text)) |

### System Services (`sys/*`) and Localization (`i18n`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/sys/clipboard`](/reference/platform/menus-dialogs-clipboard#sysclipboard) | System | Multi-format read/write (text, HTML, image, files, custom MIME/UTI) and change watching. ([Menus and Clipboard](/guides/platform-and-system/menus-dialogs-and-clipboard)) |
| [`ekesti.dev/etch/sys/dialog`](/reference/platform/menus-dialogs-clipboard#sysdialog) | System | Native file open/save, directory picker, and alert/confirmation dialogs. ([Menus and Clipboard](/guides/platform-and-system/menus-dialogs-and-clipboard)) |
| [`ekesti.dev/etch/sys/input`](/reference/platform/input-and-a11y) | System | Keycodes, `ModPrimary`, pointer/touch events, IME `TextInputClient`, UTF-16 helpers, a11y roles. ([Input and Focus](/guides/core/input-focus-and-dnd)) |
| [`ekesti.dev/etch/sys/locale`](/reference/platform/i18n-and-locale#syslocale) | System | OS locale, preferred languages, region settings, change listeners. ([i18n](/guides/platform-and-system/i18n-and-localization)) |
| [`ekesti.dev/etch/sys/menu`](/reference/platform/menus-dialogs-clipboard#sysmenu) | System | Declarative native menu bars and context menus, roles, accelerators, icons, live mutation. ([Menus and Clipboard](/guides/platform-and-system/menus-dialogs-and-clipboard)) |
| [`ekesti.dev/etch/sys/paths`](/reference/platform/shell-and-system#syspaths) | System | Standard OS dirs for config, cache, data, logs, resources, temp, user folders. ([Shell and Desktop](/guides/platform-and-system/shell-and-desktop)) |
| [`ekesti.dev/etch/sys/proxy`](/reference/platform/shell-and-system#sysproxy) | System | Zero-CGO OS and environment HTTP/HTTPS/SOCKS5 proxy resolver (CFNetwork, WinHTTP, GNOME/KDE). ([Shell and Desktop](/guides/platform-and-system/shell-and-desktop)) |
| [`ekesti.dev/etch/sys/shell`](/reference/platform/shell-and-system#sysshell) | System | Capability probes, tray, notifications, deeplinks, single-instance, login, power, network, secrets, hotkeys. ([Shell and Desktop](/guides/platform-and-system/shell-and-desktop)) |
| [`ekesti.dev/etch/sys/spelling`](/reference/platform/shell-and-system#sysspelling) | System | Native spell-checking, suggestions, learned words (macOS; no-op elsewhere). ([Shell and Desktop](/guides/platform-and-system/shell-and-desktop)) |
| [`ekesti.dev/etch/sys/theme`](/reference/platform/shell-and-system#systheme) | System | OS appearance (light/dark), accent color, high-contrast, reduced-motion, observers. ([Shell and Desktop](/guides/platform-and-system/shell-and-desktop)) |
| [`ekesti.dev/etch/sys/transfer`](/reference/platform/menus-dialogs-clipboard#systransfer) | Leaf | Zero-dep DnD and clipboard types (`Data`, `Item`, `Representation`, `Format`, `Operation`, `Offer`). ([Menus and Clipboard](/guides/platform-and-system/menus-dialogs-and-clipboard)) |
| [`ekesti.dev/etch/sys/updater`](/reference/platform/shell-and-system#sysupdater) | System | Ed25519-signed auto-updater with VCDIFF deltas, ETag cache, anti-rollback `Sequence`, lazy/atomic swap. ([`etch keygen`](/reference/tooling/cli#etch-keygen)) |
| [`ekesti.dev/etch/sys/watch`](/reference/platform/shell-and-system#syswatch) | System | Zero-CGO recursive OS filesystem watcher (FSEvents, `ReadDirectoryChangesW`, `inotify`/`epoll`). ([Shell and Desktop](/guides/platform-and-system/shell-and-desktop)) |
| [`ekesti.dev/etch/i18n`](/reference/platform/i18n-and-locale#i18n) | Localization | Catalogs, interpolation, CLDR plurals, number/date/relative-time formatting, pseudo-l10n. ([i18n](/guides/platform-and-system/i18n-and-localization)) |

### OS Escape Hatches (`native/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/native/macos`](/reference/platform/native#native-macos) | Native · macOS | `Dock`, `ActivationPolicy`, macOS `Vibrancy*` and Liquid Glass (`GlassSupported`, `SetWindowGlass`), Metal/IOSurface interop (stubs elsewhere). ([Native Platform](/guides/platform-and-system/native-platform)) |
| [`ekesti.dev/etch/native/windows`](/reference/platform/native#native-windows) | Native · Windows | DWM Mica/Acrylic/Tabbed `Vibrancy*`, `JumpList`, `SetThumbBar`, D3D12/DXGI shared texture interop (stubs elsewhere). ([Native Platform](/guides/platform-and-system/native-platform)) |
| [`ekesti.dev/etch/native/linux`](/reference/platform/native#native-linux) | Native · Linux | `VulkanHandles` (`VulkanContext`), `SupportsDMABuf`, `WithVulkanQueue` (stubs elsewhere). ([Native Platform](/guides/platform-and-system/native-platform)) |

### Developer CLI (`cmd/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/cmd/etch`](/reference/tooling/cli) | CLI | 13 subcommands: `dev`, [`ctl`](/reference/tooling/ctl), `trace`, `build` (`--bundle`/`--release`), `keygen`, `shaders`, `icon`, `sign`, `notarize`, `package`, `i18n`, `version`, `completion`. ([Tooling Guides](/guides/tooling-and-testing)) |

## Enforced Boundary Rules

| Package / Tier | Allowed Module Imports | Forbidden Imports |
| :--- | :--- | :--- |
| `gfx/geom`, `sys/transfer` | None (pure stdlib) | Any `ekesti.dev/etch/*` |
| `gfx/*` (`gpu`, `svg`, `text`) | `gfx/*`, `internal/gfx/*` | `etch`, `ui`, `kit`, `motion`, `sys`, `native`, `i18n`, `internal/rt`, `internal/gpu`, `internal/os` |
| `motion` | `gfx/geom`, `sys/input` | Everything else |
| `sys/input` | `gfx/geom`, `sys/transfer`, `internal/os/input` | Everything else |
| `sys/dialog`, `sys/menu`, `sys/shell` | Root `etch`, `gfx/*`, `sys/*`, non-OS internal helpers | `ui`, `kit`, `native`, `internal/rt`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `sys/*` (other) | `gfx/*`, `sys/*`, non-OS internal helpers | Root `etch`, `ui`, `kit`, `native`, `internal/rt`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `i18n` | `sys/*`, `internal/i18nicu`, `internal/localeutil` | Root `etch`, `ui`, `kit`, `native`, `internal/rt`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| Root `etch` | `gfx/*`, `sys/*`, `internal/rt`, `internal/os/{bootstrap,content,driver,host}`, `internal/devhost/{client,devparam}` | `ui`, `kit`, `native`, `examples`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}`, `cmd/*` |
| `ui` | Root `etch`, `gfx/*`, `motion`, `sys/*`, `i18n`, whitelisted bridges (`internal/{gfx,rt,probe,uibridge}/*`, `internal/os/{input,host}`) | `kit/*`, `native/*`, `internal/gpu/*`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `ui/uitest` | `ui`, `gfx/*`, `motion`, `sys/*`, `i18n`, whitelisted `ui` internal bridges | **Root `etch`**, `kit/*`, `native/*`, `internal/gpu/*`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `kit/*` | Public packages only (`ui`, `motion`, `gfx/*`, `sys/*`, `i18n`, `kit/*`) | Any `internal/*`, `ui/uitest`, **root `etch`** |
| `native/macos`, `native/windows` | Root `etch`, `gfx/*`, `sys/*`, `internal/gpu/*`, `internal/os/{driver,host}` | `ui`, `kit`, `internal/rt`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `native/linux` | `gfx/*`, `sys/*`, `internal/gpu/*`, `internal/os/{driver,host}` | **Root `etch`**, `ui`, `kit`, `internal/rt`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `examples/*` | Public cross-platform APIs only | Any `internal/*`, `native/*`, `ui/uitest` (`examples/*_test.go` forbids `internal/*` and `native/*`) |

::callout
+++
type = "tip"
title = "Why kit/* cannot import internal/* or root etch"
+++
Every `kit/*` widget runs strictly on the same public `ui`, `motion`, `gfx/*`, and `sys/*` APIs your app uses — custom components you build get identical performance, virtualization, and WAI-ARIA fidelity, and run cleanly inside headless `ui/uitest` without OS window dependencies.
::
