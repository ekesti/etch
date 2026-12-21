+++
title = "Package Map and Import Rules"
nav_title = "Package Map"
description = "Directory of all 34 public packages in ekesti.dev/etch, architectural tiers, and TestSemanticTierImportDAG import boundary rules."
+++

# Package Map and Import Rules

Directory of all **34 public packages** in `ekesti.dev/etch` :badge[L3–L0]{variant="accent"} :badge[CGO_ENABLED=0]{variant="info"} — a strict acyclic DAG with zero `internal/*` leaks, enforced on every `go test` run by `TestSemanticTierImportDAG` and `TestNoExportedInternalTypeLeaks` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go).

## Semantic-Tier Import DAG

```lineform
title "Semantic-Tier Import DAG"

grid cols=3 colGap=2.8 rowGap=1.2 align=stretch {
  ex: box "examples/*" note="no native / uitest" col=1 row=1
  cmd: box "cmd/etch" note="CLI toolchain" col=1 row=2 fill=solid
  native: box "native/*" note="OS escape hatches" col=1 row=3 fill=hatch

  l3: box "L3 · kit/*" note="7 headless pkgs · no internal/*" col=2 row=1 fill=dots
  l2: box "L2 · ui · ui/uitest" note="retained UI & test harness" col=2 row=2 accent
  core: box "Core · etch · motion · sys/* · i18n" note="app runtime & OS services" col=2 row=3
  leaf: box "Leaf · gfx/geom · sys/transfer" note="zero module imports" col=2 row=4 fill=solid

  int: box "internal/*" note="rt · gpu · os · devhost (blocked external)" col=3 row=2 fill=hatch color=red
  gfx: box "gfx/{gpu,svg,text}" note="only gfx/* & internal/gfx/*" col=3 row=3
}

l3.s -> l2.n style=signal
l2.s -> core.n style=signal
core.s -> leaf.n
l2.e -> int.w "whitelisted" style=dashed color=red
l2.e -> gfx.w
gfx.s -> leaf.e
ex.e -> l3.w style=dashed
cmd.e -> core.w style=dashed
native.e -> core.w
```

## Complete Public Package Index

### Core Application, UI, Motion and Testing

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch`](./etch-and-ui-api.md#etch) | App / Windowing | `App`, native `Window`, `NewFlyout`, `Screen`, `Content`, `RunOnMain`, OS drag-out, window state. ([App and Windows](../guides/core/app-and-windows.md)) |
| [`ekesti.dev/etch/ui`](./etch-and-ui-api.md#ui) | L2 UI | `Root`, `Ctx`, `Node`, `Scope`, `Memo`, `State[T]`, Flex/Grid, styling, input/IME/a11y, `Canvas`, motion, `DevRoot`. ([Core App and UI](../guides/core/index.md)) |
| [`ekesti.dev/etch/motion`](./motion-and-testing-api.md#motion) | Motion | Pure-Go `SpringSpec`/`State`, `TweenSpec`/`State`, `TransitionSpec`/`State`, `ScrollSpec`/`State`. ([Motion](../guides/motion/motion.md)) |
| [`ekesti.dev/etch/ui/uitest`](./motion-and-testing-api.md#uiuitest) | Testing | Headless `TestRoot`, node queries, synthetic events, virtual clock, `MockFlyoutHost`, goldens. ([Testing](../guides/tooling-and-testing/testing-with-uitest.md)) |

### L3 Headless Component Kit (`kit/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/kit`](./kit-api.md) | L3 Overview | Package documentation index for optional L3 headless primitives (no runtime symbols). ([Kit Overview](../guides/kit/index.md)) |
| [`ekesti.dev/etch/kit/control`](./kit-api.md#kitcontrol) | L3 Kit | `Button`, `Link`, `Checkbox`, `Switch`, `RadioGroup`, `Slider`, `Progress`, `Meter`, `Accordion`, `FormField`, `ColorPicker`, `Calendar`, `DatePicker`. ([Controls](../guides/kit/control.md)) |
| [`ekesti.dev/etch/kit/edit`](./kit-api.md#kitedit) | L3 Kit | `gfx/text`-backed `TextBuffer` (UTF-16/IME, undo/redo), `TextInput`, `TextArea`, `NumberInput`. ([Text Editing](../guides/kit/edit.md)) |
| [`ekesti.dev/etch/kit/collection`](./kit-api.md#kitcollection) | L3 Kit | `Listbox`, `Select`, `Combobox`, `CommandPalette`, `Table`, `TreeView`, `Sortable`, `TagInput`. ([Collections](../guides/kit/collection.md)) |
| [`ekesti.dev/etch/kit/nav`](./kit-api.md#kitnav) | L3 Kit | `Tabs`, `Toolbar` (`CurrentToolbar`/`RegisterToolbarItem`), `Breadcrumb`, `Segmented`. ([Navigation](../guides/kit/nav.md)) |
| [`ekesti.dev/etch/kit/overlay`](./kit-api.md#kitoverlay) | L3 Kit | `Popover`, `HoverCard`, `Tooltip`, `Menu`, `AttachMenu`, `ContextMenu`, `MenuBar`, `Dialog`, `AlertDialog`, `Sheet`, `Toaster`. ([Overlays and Focus](../guides/kit/overlays-and-focus.md)) |
| [`ekesti.dev/etch/kit/pane`](./kit-api.md#kitpane) | L3 Kit | `SplitPane`, `PanelGroup`, `Sidebar`, `ScrollArea`. ([Panes](../guides/kit/pane.md)) |
| [`ekesti.dev/etch/kit/focus`](./kit-api.md#kitfocus) | L3 Kit | Roving focus controllers, WAI-ARIA typeahead, selection models, dismiss reasons, hover-delay groups. ([Overlays and Focus](../guides/kit/overlays-and-focus.md)) |

### Graphics and Text (`gfx/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/gfx/geom`](./gfx-api.md#gfxgeom) | Leaf | Zero-dependency 2D geometry (`Point`, `Size`, `Insets`, `RectF`, `Transform2D`). ([Canvas and SVG](../guides/graphics-and-shaders/canvas-images-and-svg.md)) |
| [`ekesti.dev/etch/gfx/gpu`](./gfx-api.md#gfxgpu) | GPU | `ImageHandle`, `MaterialHandle`, `TextureHandle`, `ShaderAsset`, `MaterialDesc`, `ExternalTextureDesc`. ([Shaders](../guides/graphics-and-shaders/shaders-wgsl-aot.md)) |
| [`ekesti.dev/etch/gfx/svg`](./gfx-api.md#gfxsvg) | Graphics | Pure-Go SVG parser, CSS cascade, path/stroke/paint compiler (`Doc`, `Parse`, `PathBuilder`). ([Canvas and SVG](../guides/graphics-and-shaders/canvas-images-and-svg.md)) |
| [`ekesti.dev/etch/gfx/text`](./gfx-api.md#gfxtext) | Graphics | Native shaping (CoreText/DirectWrite/Pango), wrapping, `DocLayout`, caret/selection, glyph outlines. ([Text](../guides/core/text-and-rich-text.md)) |

### System Services (`sys/*`) and Localization (`i18n`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/sys/clipboard`](./sys-api.md#sysclipboard) | System | Multi-format read/write (text, HTML, image, files, custom MIME/UTI) and change watching. ([Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)) |
| [`ekesti.dev/etch/sys/dialog`](./sys-api.md#sysdialog) | System | Native file open/save, directory picker, and alert/confirmation dialogs. ([Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)) |
| [`ekesti.dev/etch/sys/input`](./sys-api.md#sysinput) | System | Keycodes, `ModPrimary`, pointer/touch events, IME `TextInputClient`, UTF-16 helpers, a11y roles. ([Input and Focus](../guides/core/input-focus-and-dnd.md)) |
| [`ekesti.dev/etch/sys/locale`](./sys-api.md#syslocale) | System | OS locale, preferred languages, region settings, change listeners. ([i18n](../guides/platform-and-system/i18n-and-localization.md)) |
| [`ekesti.dev/etch/sys/menu`](./sys-api.md#sysmenu) | System | Declarative native menu bars and context menus, roles, accelerators, icons, live mutation. ([Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)) |
| [`ekesti.dev/etch/sys/paths`](./sys-api.md#syspaths) | System | Standard OS dirs for config, cache, data, logs, resources, temp, user folders. ([Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)) |
| [`ekesti.dev/etch/sys/proxy`](./sys-api.md#sysproxy) | System | Zero-CGO OS & environment HTTP/HTTPS/SOCKS5 proxy resolver (CFNetwork, WinHTTP, GNOME/KDE). ([Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)) |
| [`ekesti.dev/etch/sys/shell`](./sys-api.md#sysshell) | System | Capability probes, tray, notifications, deeplinks, single-instance, login, power, network, secrets, hotkeys. ([Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)) |
| [`ekesti.dev/etch/sys/spelling`](./sys-api.md#sysspelling) | System | Native spell-checking, suggestions, learned words (macOS; no-op elsewhere). ([Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)) |
| [`ekesti.dev/etch/sys/theme`](./sys-api.md#systheme) | System | OS appearance (light/dark), accent color, high-contrast, reduced-motion, observers. ([Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)) |
| [`ekesti.dev/etch/sys/transfer`](./sys-api.md#systransfer) | Leaf | Zero-dep DnD and clipboard types (`Data`, `Item`, `Representation`, `Format`, `Operation`, `Offer`). ([Menus and Clipboard](../guides/platform-and-system/menus-dialogs-and-clipboard.md)) |
| [`ekesti.dev/etch/sys/updater`](./sys-api.md#sysupdater) | System | Ed25519-signed auto-updater with VCDIFF deltas, ETag cache, anti-rollback `Sequence`, lazy/atomic swap. ([CLI Reference](./cli.md#etch-keygen)) |
| [`ekesti.dev/etch/sys/watch`](./sys-api.md#syswatch) | System | Zero-CGO recursive OS filesystem watcher (FSEvents, `ReadDirectoryChangesW`, `inotify`/`epoll`). ([Shell and Desktop](../guides/platform-and-system/shell-and-desktop.md)) |
| [`ekesti.dev/etch/i18n`](./sys-api.md#i18n) | Localization | Catalogs, interpolation, CLDR plurals, number/date/relative-time formatting, pseudo-l10n. ([i18n](../guides/platform-and-system/i18n-and-localization.md)) |

### OS Escape Hatches (`native/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| [`ekesti.dev/etch/native/macos`](./native-api.md#nativemacos) | Native · macOS | `Dock`, `ActivationPolicy`, macOS `Vibrancy*` and Liquid Glass (`GlassSupported`, `SetWindowGlass`), Metal/IOSurface interop (stubs elsewhere). ([Native Platform](../guides/platform-and-system/native-platform.md)) |
| [`ekesti.dev/etch/native/windows`](./native-api.md#nativewindows) | Native · Windows | DWM Mica/Acrylic/Tabbed `Vibrancy*`, `JumpList`, `SetThumbBar`, D3D12/DXGI shared texture interop (stubs elsewhere). ([Native Platform](../guides/platform-and-system/native-platform.md)) |
| [`ekesti.dev/etch/native/linux`](./native-api.md#nativelinux) | Native · Linux | `VulkanHandles` (`VulkanContext`), `SupportsDMABuf`, `WithVulkanQueue` (stubs elsewhere). ([Native Platform](../guides/platform-and-system/native-platform.md)) |

### Developer CLI (`cmd/*`)

| Package | Tier | Summary |
| :--- | :--- | :--- |
| `ekesti.dev/etch/cmd/etch` | CLI | `etch` (`dev`, `ctl`, `trace`, `build`, `shaders`, `icon`, `sign`, `notarize`, `package`, `keygen`, `release`, `i18n`, `version`, `completion`). ([CLI Reference](./cli.md)) |

## Enforced Boundary Rules

| Package / Tier | Allowed Module Imports | Forbidden Imports |
| :--- | :--- | :--- |
| `gfx/geom`, `sys/transfer` | None (pure stdlib) | Any `ekesti.dev/etch/*` |
| `gfx/*` (`gpu`, `svg`, `text`) | `gfx/*`, `internal/gfx/*` | `etch`, `ui`, `kit`, `motion`, `sys`, `native`, `i18n`, `internal/rt`, `internal/gpu`, `internal/os` |
| `motion` | `gfx/geom`, `sys/input` | Everything else |
| `sys/input` | `gfx/geom`, `sys/transfer`, `internal/os/input` | Everything else |
| `sys/*` (other) | `gfx/*`, `sys/*`, `etch` (`dialog`/`menu`/`shell`), non-OS internal helpers | `ui`, `kit`, `native`, `internal/rt`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}` |
| `i18n` | `sys/*`, `internal/i18nicu`, `internal/localeutil` | `etch`, `ui`, `kit`, `native`, `internal/rt`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}` |
| Root `etch` | `gfx/*`, `sys/*`, `internal/rt`, `internal/os/{bootstrap,content,driver,host}`, `internal/devhost/{client,devparam}` | `ui`, `kit`, `native`, `examples`, `internal/gpu`, `internal/os/{darwin,windows,linux,mock}` |
| `ui` | `etch`, `gfx/*`, `motion`, `sys/*`, `i18n`, whitelisted bridges (`internal/{gfx,rt,probe,uibridge}/*`, `internal/os/{input,host}`) | `kit/*`, `native/*`, `internal/gpu/*`, `internal/os/{darwin,windows,linux,mock}`, `internal/devhost/*`, `cmd/*` |
| `ui/uitest` | Same as `ui` (excl. `cmd/*`) | `kit/*`, `native/*`, `cmd/*` |
| `kit/*` | Public packages only (`ui`, `motion`, `gfx/*`, `sys/*`, `i18n`, `kit/*`) | Any `internal/*`, `ui/uitest`, root `etch` |
| `native/*` | `etch` (`macos`/`windows`), `gfx/*`, `sys/*` | `ui`, `kit`, `internal/rt`, `internal/os/{darwin,windows,linux,mock}` |
| `examples/*` | Public cross-platform APIs only | Any `internal/*`, `native/*`, `ui/uitest` |

::callout
+++
type = "tip"
title = "Why kit/* cannot import internal/*"
+++
Every `kit/*` widget runs strictly on the same public `ui`, `motion`, `gfx/*`, and `sys/*` APIs your app uses — custom components you build get identical performance, virtualization, and WAI-ARIA fidelity.
::
