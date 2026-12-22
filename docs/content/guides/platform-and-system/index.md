+++
title = "Platform, System Services, and Localization"
nav_title = "Platform and System"
description = "Zero-CGO OS services (sys/*), compiled localization (i18n), capability-probing patterns, Wayland-only Linux rules, and native escape hatches (native/*)."
collapsed = true
+++

# Platform, System Services, and Localization

Etch splits OS integration into three :badge[CGO_ENABLED=0]{variant="accent"} layers—13 portable system service packages (`sys/*`), compiled localization (`i18n`), and 3 platform-scoped escape hatches (`native/*`). All three compile on every desktop target with zero build tags and automatically marshal OS callbacks onto the **main thread**.

```lineform
@title "Zero-CGO Platform Integration Architecture"

col gap=1.8 align=center {
  app: box "App & ui.Root" accent detail="Callable from any goroutine; OS callbacks marshal to main thread automatically"
  mid: group "Zero-CGO Platform Layer" badge="CGO_ENABLED=0" {
    row gap=1.8 align=stretch {
      sys: box "sys/* (13 pkgs)" sub="menu · dialog · shell · watch" detail="Portable menus, dialogs, clipboard, transfer, shell, paths, theme, spelling, watch, proxy, updater, locale, input"
      i18n: box "i18n & sys/locale" sub="catalogs · CLDR · RTL" detail="Compile-time ICU catalogs, plurals, formatters, and live RTL switching"
      native: box "native/* (3 pkgs)" sub="macos · windows · linux" fill=dots detail="OS-scoped escape hatches — compiles everywhere without //go:build tags"
    }
  }
  os: box "Zero-CGO OS Bindings (c0)" sub="AppKit/Metal · Win32/D3D12 · Wayland/Vulkan" fill=solid detail="Direct dynamic loading and ABI bindings without a C compiler"
}

app#s -> [mid.sys#n, mid.i18n#n] style=signal
app#s --> mid.native#n
[mid.sys#s, mid.i18n#s] -> os#n
mid.native#s --> os#n
```

1. **Universal compilation** — `sys/*`, `i18n`, and `native/{macos,windows,linux}` compile on macOS, Windows, and Linux without `//go:build` tags. Unsupported platform hooks degrade cleanly to no-ops, `false`, `0`, or `etch.ErrUnsupported`.
2. **Probe runtime capabilities** — Desktop features vary across Wayland compositors, unbundled macOS dev runs, and OS versions. Check `menu.AppMenuSupported()`, `shell.*Supported()`, `spelling.Available()`, `updater.Default().Availability()`, `macos.GlassSupported()`, `windows.JumpList.Supported()`, and `linux.SupportsDMABuf()` before exposing optional UI affordances.
3. **Respect the `WhenReady` lifecycle gate** — Pure and deferred helpers (`sys/paths`, `sys/watch`, `sys/proxy`, `sys/updater`, `i18n`, `menu.NewMenu`/`SetAppMenu`, `locale.SetLanguages`, `shell.RequestSingleInstanceLock`) are safe before `etch.App.Run()`. Most OS-backed calls enforce a `NeedsApp` gate that panics on the main thread before `Run()` initializes.
4. **Main-thread callbacks, goroutine-safe calls** — Native event callbacks (`MenuItem.Click`, `Tray.OnClick`, `Notification.OnClick`, `GlobalShortcut`, `Power.*`, `Network.OnChanged`, `locale.OnLocaleChanged`, `clipboard.Watch`, `DragOptions.Done`) always run on the **main thread**. Blocking dialogs (`sys/dialog`) and keychain I/O (`shell.Secrets`) are safe from any goroutine.

::callout
+++
type = "tip"
title = "Looking for exhaustive API signatures, capability matrices, and pre-Run tables?"
+++
These guides teach mental models, idioms, and runnable recipes. For complete symbol signatures, the Pre-`Run` Safety & Capability Probe Flow, and the full cross-OS parity matrix, see the [Platform & System Reference](/reference/platform).
::

::callout
+++
type = "important"
title = "Linux requires Wayland"
+++
Etch's Linux windowing backend is **Wayland-only** (`wlx` / `xdg-shell`, requiring `WAYLAND_DISPLAY`). Pure X11 sessions and `Xvfb` fail at `etch.App.Run()`. Use [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) (`BackendNoop` or `BackendSoftware`) for headless CI tests under `CGO_ENABLED=0 go test ./...`.
::

## Guides in This Section

:::cards{cols=2}
::card{title="Menus, Dialogs, and Clipboard" href="/guides/platform-and-system/menus-dialogs-and-clipboard" badge="sys/menu · dialog" description="Declarative app, window, and context menus, live item patching, native file and message dialogs with re-entrancy guidance, rich/lazy/concealed clipboard I/O, and cross-app drag-and-drop transfer."}
::
::card{title="Shell and Desktop Integration" href="/guides/platform-and-system/shell-and-desktop" badge="sys/shell · watch" description="Capability probing, system tray icons, notifications, single-instance locking, URL schemes, OS keychain secrets, global hotkeys, paths, theme, macOS spelling, file watching, HTTP proxy resolution, and self-updates."}
::
::card{title="Internationalization and Localization" href="/guides/platform-and-system/i18n-and-localization" badge="i18n · RTL" description="Compile-time go tool etch i18n catalogs, lazy i18n.Text and i18n.T, CLDR plurals, pure-Go number/date/relative formatters, pseudo-localization (en-XA, ar-XB), OS locale tracking, and live RTL mirroring."}
::
::card{title="Native Platform and Input Types" href="/guides/platform-and-system/native-platform" badge="native/* · input" description="Zero-build-tag OS escape hatches for macOS Vibrancy/Liquid Glass/Dock/Metal, Windows Mica/JumpList/ThumbBar/D3D12, Linux Vulkan/DMA-BUF, and sys/input layout vs. physical keys and UTF-16 IME."}
::
:::
