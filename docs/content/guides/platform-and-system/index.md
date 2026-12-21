+++
title = "Platform, System Services, and Localization"
nav_title = "Platform and System"
description = "Zero-CGO OS services (sys/*), compiled localization (i18n), cross-platform parity matrix, and native platform escape hatches (native/*)."
collapsed = true
+++

# Platform, System Services, and Localization

Etch splits OS integration into three :badge[CGO_ENABLED=0]{variant="accent"} layers—portable system services (`sys/*`), compiled localization (`i18n`), and platform-scoped escape hatches (`native/*`). All three compile on every desktop target and marshal OS callbacks onto the **main thread** automatically.

```lineform
title "Zero-CGO Platform Integration Architecture"

col gap=2.2 align=center {
  app: box "App & ui.Root" accent detail="Callable from any goroutine; OS callbacks marshal to main thread automatically"
  group mid "Zero-CGO Platform Layer" badge="CGO_ENABLED=0" {
    row gap=2 align=stretch {
      sys: box "sys/*" detail="Portable menus, dialogs, clipboard, shell, paths, and input"
      i18n: box "i18n & sys/locale" detail="Compiled catalogs, CLDR plurals, and live RTL switching"
      native: box "native/*" fill=dots detail="OS-scoped escape hatches — compiles everywhere without build tags"
    }
  }
  os: box "Zero-CGO OS Bindings (c0)" fill=solid detail="AppKit/Metal · Win32/D3D12 · Wayland/Vulkan · Software"
}

app -> mid.sys style=signal
app -> mid.i18n style=signal
app -> mid.native style=dashed
mid.sys -> os
mid.i18n -> os
mid.native -> os style=dashed
```

## Guides in This Section

:::cards{cols=2}
::card{title="Menus, Dialogs, and Clipboard" href="/guides/platform-and-system/menus-dialogs-and-clipboard" badge="sys/menu · dialog" description="Declarative app/window/context menus, roles, accelerators, badges and icons, native file/folder/message dialogs, rich/lazy/concealed clipboard I/O, live watching, and cross-app drag-and-drop transfer."}
::
::card{title="Shell and Desktop Integration" href="/guides/platform-and-system/shell-and-desktop" badge="sys/shell · theme" description="Capability probing, system tray icons, notifications, URL schemes and deep links, single-instance locking, recent documents, login items, power/network, OS keychain secrets, global hotkeys, paths, theme, and spell-checking."}
::
::card{title="Internationalization and Localization" href="/guides/platform-and-system/i18n-and-localization" badge="i18n · RTL" description="go tool etch i18n compiled catalogs, lazy i18n.Text and i18n.T, CLDR pluralization, locale-aware number/date/relative formatting, pseudo-localization (en-XA, ar-XB), OS locale detection, and live RTL switching."}
::
::card{title="Native Platform and Input Types" href="/guides/platform-and-system/native-platform" badge="native/*" description="macOS Vibrancy/Liquid Glass, Dock and Metal/IOSurface interop; Windows 11 Mica/Acrylic/Tabbed backdrops, JumpLists and ThumbBars; Linux Vulkan/DMA-BUF interop; and sys/input keycodes, IME, and accessibility vocabulary."}
::
:::

## Design Conventions

| Convention | Rule |
| :--- | :--- |
| **Universal compilation** | `native/macos`, `native/windows`, and `native/linux` compile on every OS with zero build tags; unsupported APIs degrade to no-ops, `false`, `0`, or `ErrUnsupported`. |
| **Capability probing** | Probe runtime availability—especially on Linux Wayland compositors and unbundled macOS runs—via `menu.AppMenuSupported()`, `menu.WindowMenuSupported()`, `clipboard.WatchSupported()`, `shell.*Supported()`, `spelling.Available()`, `windows.JumpList.Supported()`, and `linux.SupportsDMABuf()`. |
| **Lifecycle precondition** | Most OS-backed calls require an initialized `etch.App` (`WhenReady` / `Run`). Pre-`Run` safe exceptions (`paths.Get`, `locale.SetLanguages`, `menu.NewMenu`, `menu.SetAppMenu`, `menu.AppMenuSupported`, `spelling.Available`, `macos.Dock.SetMenu`) are noted per guide. |
| **Threading** | OS-delivered callbacks (`MenuItem.Click`, `Tray.OnClick`, `Notification.OnClick`, `GlobalShortcut`, `Power.*`, `Network.OnChanged`, `locale.OnLocaleChanged`, `clipboard.Watch`, `DragOptions.Done`) run on the **main thread**. Blocking dialogs and `shell.Secrets` are safe from any goroutine. |

::callout
+++
type = "important"
title = "Linux requires Wayland"
+++
Etch's Linux windowing backend is **Wayland-only** (`wlx` / `xdg-shell`, requiring `WAYLAND_DISPLAY`). Pure X11 sessions and `Xvfb` fail at `etch.App.Run`. Use [`ui/uitest`](../tooling-and-testing/testing-with-uitest.md) with the Software backend for headless CI tests.
::

## Cross-Platform Parity and Gotchas Matrix

| Capability | macOS (Metal) | Windows (Direct3D 12) | Linux (Wayland / Vulkan) | Software (CPU / `uitest`) |
| :--- | :--- | :--- | :--- | :--- |
| **Windowing** | AppKit (`NSWindow` + `CAMetalLayer`) | Win32 + `DirectComposition` (`dcomp.dll`) | Wayland-only (`wlx` / `xdg-shell`; X11/`Xvfb` fails at `App.Run`) | Headless `ui/uitest` or GPU-fallback blit |
| **Vibrancy / Backdrop** | `NSVisualEffectView` (`macos.Vibrancy*`) + macOS 26+ Liquid Glass (`VibrancyGlass`, `VibrancyGlassClear`); honors `c.Env().ShowsMaterial` | Win11 22H2+ DWM (`windows.VibrancyMica`, `Acrylic`, `Tabbed`); honors `c.Env().ShowsMaterial` | No OS backdrop (`ShowsMaterial` false); draw surface or `BackdropFilters(ui.FilterBlur(...))` | No OS material; CPU `BackdropFilters(ui.FilterBlur(...))` supported |
| **Frameless Chrome** | `TitleBarHidden` / `TitleBarHiddenInset` keeps traffic lights on start edge; `SetWindowButtonsTheme` ignored | `TitleBarHidden` + `TitleBarHeight` + `SetWindowButtonsTheme` on end edge; `HideWindowButtons` keeps top resize edge | Client-side buttons via `theme.WindowButtons()` (may be empty on tiling WMs); `SetWindowButtonsTheme` supported | No OS chrome |
| **Menus (`sys/menu`)** | `SetAppMenu` supported (default bar auto-installed); `SetWindowMenu` is a no-op | `SetAppMenu` + `SetWindowMenu` (`AutoHideMenuBar`) supported | Both are no-ops; handle shortcuts in-window or use [`kit/overlay`](../kit/overlays-and-focus.md) | No OS menu bar |
| **Flyouts and Popups** | Native shadow and optional `NSPopover`; outside clicks **pass through** (except `Anchor`); `OnClose` cancelable | Win11 rounded shadow and outline; outside clicks consumed; `OnClose` cancelable | Outside clicks consumed; compositor dismisses directly (`OnClose` non-cancelable); draw own border/shadow | Requires `tv.EnableFlyouts()` (else `c.OpenFlyout` returns `nil`) |
| **Window Icon (`SetIcon`)** | No-op (uses bundle icon; override Dock via `macos.Dock.SetIcon`) | Supported (titlebar + taskbar) | Returns `ErrUnsupported` (uses `.desktop` icon) | N/A |
| **Spell-Check (`sys/spelling`)** | Supported (`NSSpellChecker`, grammar, dictionary, inline predictions) | `Available() == false`; safe no-ops | `Available() == false`; safe no-ops | `Available() == false` |
| **External GPU Textures** | `IOSurface` (`RGBA8Premul`, `BGRA8Premul`, `NV12`, `I420`) and `MTLTexture` + `MTLSharedEvent` | `DXGIShared` (`RGBA8Premul`, `BGRA8Premul`, `NV12`) + `ID3D12Fence`; no `I420`, `HasKeyedMutex` unwired in 1.0 | `VkImage` and single-plane `DMABuf` only (`RGBA8Premul`/`BGRA8Premul`; no `NV12`/`I420`, import transfers FD ownership) + timeline `VkSemaphore` | `ExternalHandleSoftwareBuffer` (`RGBA8Premul`, `BGRA8Premul`, `NV12`, `I420`) |
