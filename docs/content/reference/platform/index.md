+++
title = "Platform & System Reference"
nav_title = "Platform & System"
description = "Cross-OS parity matrix, capability probes, pre-Run safety rules, threading contracts, and the Wayland-only Linux invariant across sys/*, i18n, and native/*."
collapsed = true
+++

# Platform & System Reference

Symbol-level contract for Etch's zero-CGO OS integration stack :badge[CGO_ENABLED=0]{variant="accent"} :badge[13 sys/* · i18n · 3 native/*]{variant="info"}: portable system services (`sys/*`), compiled localization (`i18n`), and OS-scoped escape hatches (`native/*`).

For conceptual walkthroughs and runnable recipes, see the [Platform and System Guide](/guides/platform-and-system).

## Reference Pages

:::cards{cols=2}
::card{title="Menus, Dialogs & Clipboard" href="/reference/platform/menus-dialogs-clipboard" badge="4 Packages" description="Full sys/menu (incl. accelerator syntax and 29 roles), sys/dialog, sys/clipboard, and leaf sys/transfer."}
::
::card{title="Shell & System Services" href="/reference/platform/shell-and-system" badge="7 Packages" description="Full sys/shell (tray, notifications, hotkeys, secrets, power, network, single-instance), sys/paths, sys/theme, sys/spelling, sys/watch, sys/proxy, and sys/updater."}
::
::card{title="Input & Accessibility" href="/reference/platform/input-and-a11y" badge="Frozen 1.x" description="Full sys/input: layout Key vs. physical KeyCode, ModPrimary, 31 cursors, UTF-16 TextInputClient IME protocol, and 63-role ARIA taxonomy."}
::
::card{title="i18n & Locale" href="/reference/platform/i18n-and-locale" badge="i18n · RTL" description="Full i18n (catalogs, Text, CLDR plurals, formatters, pseudo-l10n), sys/locale, etch.json schema, and ETCH_LOCALE / ETCH_DIRECTION."}
::
::card{title="Native Platform (native/*)" href="/reference/platform/native" badge="3 Packages" description="Zero-build-tag OS escape hatches for native/macos (Vibrancy, Liquid Glass, Dock, Metal), native/windows (Mica, JumpList, ThumbBar, D3D12), and native/linux (Vulkan/DMA-BUF)."}
::
:::

## Choosing the Right Platform Layer

| Need | Use | Tier / Import DAG | Key Rule |
| :--- | :--- | :--- | :--- |
| Native app/window/popup menus, OS file dialogs, OS clipboard | `sys/menu`, `sys/dialog`, `sys/clipboard` | :badge[System]{variant="info"} (`menu`, `dialog` import `etch`) | Portable across OSes; probe `AppMenuSupported()` / `WindowMenuSupported()` / `WatchSupported()`. |
| Cross-app drag-and-drop & clipboard payload structs | `sys/transfer` | :badge[Leaf]{variant="tip"} (0 Etch imports) | Pure Go value model; never pass raw Go pointers across OS boundaries. |
| Tray, notifications, keychain, hotkeys, single-instance, power, network | `sys/shell` | :badge[System]{variant="info"} (imports `etch`) | Probe `*Supported()` after `WhenReady`; degrade gracefully on Linux portals/unbundled macOS. |
| Paths, theme prefs, file watching, HTTP proxy, signed updates, macOS spelling | `sys/paths`, `sys/theme`, `sys/watch`, `sys/proxy`, `sys/updater`, `sys/spelling` | :badge[System]{variant="info"} | Inside `ui.Root`, read `c.Env()` instead of `sys/theme` for automatic reactive invalidation. |
| Keycodes, modifiers, cursors, IME client, ARIA vocabulary | `sys/input` | :badge[System]{variant="info"} (`gfx/geom`, `sys/transfer`) | Shared across `etch`, `ui`, and `kit/*`; `TextInputClient` is frozen for 1.x. |
| Compiled translations, CLDR plurals, formatters, OS locale & RTL | `i18n`, `sys/locale` | :badge[i18n]{variant="tip"} | Compile `locales/*.json` via `go tool etch i18n gen`; store `i18n.Text` in static metadata. |
| macOS Glass/Dock/Metal, Windows Mica/JumpList/ThumbBar/D3D12, Linux Vulkan/DMA-BUF | `native/macos`, `native/windows`, `native/linux` | :badge[native/*]{variant="warning"} (`macos`/`windows` import `etch`; `linux` cannot) | Compiles on every OS with zero `//go:build` tags; off-target calls return no-ops / `0` / `false` / `ErrUnsupported`. |
| Styled in-window menus, dialogs, or popovers with identical Linux parity | [`kit/overlay`](/reference/kit/overlay) | :badge[L3]{variant="accent"} (forbids `etch` & `native/*`) | Set `Flyout: true` for OS-backed edge escape; fully testable in headless `ui/uitest`. |

## Pre-`Run` Safety & Capability Probe Flow

Most OS-backed functions call an internal `NeedsApp` gate (`app.go`). Before `etch.App.Run()` initializes the OS loop, calling a gated API **panics on the main thread** and blocks until `Run()` from a background goroutine. Always check lifecycle phase and runtime capability probes before invoking conditional desktop features.

```lineform
@title "Pre-Run Safety & Capability Probe Flow"

col gap=1.8 align=center {
  row gap=1.8 align=center {
    start: chip "Platform API Call" accent detail="Any sys/*, i18n, or native/* call from main() or goroutine"
    ready: diamond "App.Run()\ninitialized?" detail="Checks App.initialized (and IsReady for NewTray)"
  }
  row gap=2.2 align=stretch {
    pre: group "Before App.Run()" badge="PRE-RUN" border=dashed padding=0.7 {
      col gap=1.1 align=stretch {
        safe: box "Pre-Run Safe / Queued" color=green sub="paths · i18n\nwatch · proxy" detail="Immediate (paths, i18n, watch, proxy, spelling.Available, theme.SystemIsDark) or deferred (menu.SetAppMenu, Dock.SetMenu, Watch, SetSource)"
        gate: box "NeedsApp Gate" color=red sub="Main: PANIC\nGoroutine: WAIT" detail="Calling gated OS APIs on main() before Run panics; background goroutines block on OnMain/WaitReady"
      }
    }
    post: group "Inside WhenReady / Running" badge="ACTIVE LOOP" dir=lr gap=1.8 padding=0.7 align=center {
      probe: diamond "Runtime Probe\n*Supported()?" detail="shell.*Supported(), clipboard.WatchSupported(), windows.JumpList.Supported(), linux.SupportsDMABuf(), updater.Availability()"
      col gap=1.1 align=stretch {
        ok: box "Invoke OS Service" color=cyan sub="Callbacks ->\nMain Thread" detail="Native handlers marshal back to main thread automatically"
        fb: box "Graceful Fallback" color=yellow sub="No-op · kit/overlay\nErrUnsupported" detail="Hide UI affordance or fall back to in-window kit/overlay"
      }
    }
  }
}

start#e -> ready#w style=signal
ready#s:0.5 -> pre.safe#n "no (exempt)"
ready#s:0.5 -> pre.gate#e "no (gated)" style=dashed color=red
ready#e -> post.probe#n "yes" style=signal
post.probe#e:0.5 -> post.ok#w "true" color=cyan
post.probe#s:0.5 -> post.fb#w "false" style=dashed color=yellow
```

### Pre-`Run` Lifecycle Classification

| Lifecycle Class | Behavior Before `etch.App.Run()` | Exact Symbols |
| :--- | :--- | :--- |
| **Pure / Always Safe** :badge[Pre-Run Safe]{variant="tip"} | Executes immediately on any goroutine with zero `etch.App` dependency. | `sys/paths.{Get,Set}`, `sys/watch.Open`, `sys/proxy.{Resolve,FromRequest,Transport}`, `sys/transfer.*`, `sys/input.*`, `i18n.*` (except `Locale()` before `Run`), `sys/menu.{NewMenu,Separator,NewMenuIcon,AppMenu,AppMenuSupported,WindowMenuSupported}`, `sys/spelling.Available`, `sys/theme.{SystemIsDark,Source}`, `sys/shell.{RequestSingleInstanceLock,WasOpenedAtLogin,RecentDocuments}`, `sys/updater.{New,Default,Availability,Enabled}`, `native/macos.{GlassSupported,CurrentActivationPolicy,SetActivationPolicy,Dock.Menu,Dock.Hide,Dock.Show}`, `native/windows.JumpList.Tasks`, `native/linux.{VulkanHandles,SupportsDMABuf,WithVulkanQueue}` |
| **Queued / Deferred** :badge[Pre-Run Safe]{variant="tip"} | Stores state or registers listener immediately; applies/activates once `App.Run()` initializes. | `sys/menu.SetAppMenu`, `native/macos.Dock.SetMenu`, `sys/theme.{SetSource,OnUpdated}`, `sys/clipboard.Watch`, `sys/locale.{SetLanguages,SetLocale,OnLocaleChanged,OnRegionChanged}`, `sys/shell.{OnSecondInstance,Power.OnSuspend,Power.OnResume,Power.OnLockScreen,Power.OnUnlockScreen,Network.OnChanged}` |
| **Wait-Safe / `NeedsApp`-Gated** :badge[Panics Pre-Run]{variant="danger"} | **Panics on the main thread** (`"called before App.Run; call it once the application is ready (App.WhenReady)"`). From a **background goroutine**, blocks until `App.Run()` initializes (or returns `etch.ErrLoopStopped` if stopped). | `sys/dialog.{Open,Save,SaveCopy,Message,Error}`, `sys/clipboard.{Read*,Write*,Formats,Clear,Flush,WatchSupported}`, `sys/menu.{Popup,PopupAt}`, `sys/theme.{IsDark,Preferences,WindowButtons}`, `sys/spelling.*` (all 9 except `Available`), `sys/shell.{*Supported,OpenExternal,OpenPath,ShowItemInFolder,TrashItem,TrashItemResult,PreviewItem,FileIcon,TypeIcon,InstalledApps,DefaultApp,LaunchApp,Beep,AddRecentDocument,ClearRecentDocuments,Notification.Show,Notification.ShowContext,Notification.Close,ClearNotifications,Power.KeepAwake,Power.KeepRunning,Power.IdleTime,Network.Status}`, `native/macos.Dock.{Bounce,CancelBounce,SetIcon}`, `native/windows.JumpList.{Supported,SetTasks}` |
| **Strict Ready-Gated** | `shell.NewTray` panics on main thread before `IsReady()` (`WhenReady`), and waits via `WaitReady()` off-main. `shell.GlobalShortcut.Register*` calls `NeedsApp` and also returns an error if `!Initialized()`. `locale.Locale()` / `ChosenLocale()` off-main wait for `Run`. | `sys/shell.NewTray`, `sys/shell.GlobalShortcut.{Register,RegisterWith}`, `sys/locale.{Locale,ChosenLocale,PreferredLanguages,CurrentRegion}` |

## Capability Probe Index

Always probe optional OS capabilities at runtime — especially on Linux Wayland compositors (optional D-Bus/XDG portals) and unbundled macOS development runs.

| Capability | Probe Function | Pre-`Run` Safe? | macOS | Windows | Linux (Wayland) |
| :--- | :--- | :---: | :--- | :--- | :--- |
| App menu bar | `menu.AppMenuSupported()` | **Yes** | `true` | `true` | `false` (no-op) |
| Per-window menu bar | `menu.WindowMenuSupported()` | **Yes** | `false` | `true` | `false` (no-op) |
| Clipboard change watcher | `clipboard.WatchSupported()` | No (`WhenReady`) | `true` | `true` | Conditional (compositor data-control) |
| System tray icon | `shell.TraySupported()` | No (`WhenReady`) | `true` | `true` | Conditional (D-Bus StatusNotifierItem / AppIndicator) |
| Desktop notifications | `shell.NotificationsSupported()` | No (`WhenReady`) | `true` | `true` | Conditional (freedesktop notification daemon) |
| Global hotkeys | `shell.GlobalShortcutsSupported()` | No (`WhenReady`) | `true` | `true` | Conditional (`org.freedesktop.portal.GlobalShortcuts`) |
| OS keychain secrets | `shell.SecretsSupported()` | No (`WhenReady`) | `true` (Keychain) | `true` (Credential Manager) | Conditional (D-Bus Secret Service) |
| Launch at login | `shell.LoginItemSupported()` | No (`WhenReady`) | Conditional (`.app` bundle + macOS 13+ `SMAppService`) | `true` | `true` (XDG autostart `.desktop`) |
| Quick Look file preview | `shell.PreviewItemSupported()` | No (`WhenReady`) | `true` (`QLPreviewPanel`) | `false` | `false` |
| Move to Trash | `shell.TrashSupported()` | No (`WhenReady`) | `true` | `true` | `true` |
| Recent documents | `shell.RecentDocumentsSupported()` | No (`WhenReady`) | `true` (`NSDocumentController` + JSON) | `true` (`SHAddToRecentDocs` + JSON) | `false` (local JSON + `RoleOpenRecent` only) |
| Custom URL scheme | `shell.IsURLSchemeRegistered(s)` | No (`WhenReady`) | Bundle `Info.plist` + Launch Services | Registry check | XDG MIME / `.desktop` check |
| Native spell-check | `spelling.Available()` | **Yes** | `true` (`NSSpellChecker`) | `false` (safe no-ops) | `false` (safe no-ops) |
| Self-update eligibility | `updater.Default().Availability()` / `.Enabled()` | **Yes** | `Available` in writable non-translocated `.app` | `Available` with `.app-files` marker + writable dir | `Available` with `.app-files` (not AppImage) + writable dir |
| macOS Liquid Glass | `macos.GlassSupported()` | **Yes** | `true` on macOS 26+ (`NSGlassEffectView`) | `false` | `false` |
| Windows JumpList | `windows.JumpList.Supported()` | No (`WhenReady`) | `false` | `true` | `false` |
| Linux DMA-BUF import | `linux.SupportsDMABuf()` | **Yes** (after GPU init) | `false` | `false` | `true` when `VK_KHR_external_memory_fd` + `VK_EXT_external_memory_dma_buf` enabled |

## Cross-Platform Parity & Gotchas Matrix

| Capability | macOS (Metal) | Windows (Direct3D 12) | Linux (Wayland / Vulkan) | Software (CPU / `uitest`) |
| :--- | :--- | :--- | :--- | :--- |
| **Windowing** | AppKit (`NSWindow` + `CAMetalLayer`) | Win32 + `DirectComposition` (`dcomp.dll`) | **Wayland-only** (`wlx` / `xdg-shell`); X11/`Xvfb` fails at `App.Run` | Headless `ui/uitest` or GPU-fallback blit |
| **Vibrancy / Backdrop** | `NSVisualEffectView` (`macos.Vibrancy*`) + macOS 26+ Liquid Glass (`VibrancyGlass`, `VibrancyGlassClear`); honors `c.Env().ShowsMaterial` | Win11 22H2+ DWM (`windows.VibrancyMica`, `Acrylic`, `Tabbed`); honors `c.Env().ShowsMaterial` | No OS backdrop (`ShowsMaterial == false`); paint surface or `BackdropFilters(ui.FilterBlur(...))` | No OS material; CPU `BackdropFilters` supported |
| **Frameless Chrome** | `TitleBarHidden` / `TitleBarHiddenInset` keeps traffic lights on start edge; `SetWindowButtonsTheme` ignored | `TitleBarHidden` + `TitleBarHeight` + `SetWindowButtonsTheme` on end edge; `HideWindowButtons` keeps top resize edge | Client-side buttons via `theme.WindowButtons()` (empty on tiling WMs); `SetWindowButtonsTheme` supported | No OS chrome |
| **Menus (`sys/menu`)** | `SetAppMenu` supported (default bar auto-installed); `SetWindowMenu` is a no-op; supports `KeepOpen`, `Badge*`, `Palette` | `SetAppMenu` + `SetWindowMenu` (`AutoHideMenuBar`) supported | Bar calls are no-ops; popups/tray work; use [`kit/overlay`](/reference/kit/overlay) or in-window shortcuts | No OS menu bar |
| **Flyouts & Popups** | Native shadow + optional `NSPopover`; outside clicks pass through (except `Anchor`); `OnClose` cancelable | Win11 rounded shadow/outline; outside clicks consumed; `OnClose` cancelable | Outside clicks consumed; compositor dismisses directly (`OnClose` non-cancelable); draw own border/shadow | Requires `tv.EnableFlyouts()` (else `c.OpenFlyout` returns `nil`) |
| **Window Icon (`SetIcon`)** | No-op (uses bundle icon; override Dock via `macos.Dock.SetIcon`) | Supported (titlebar + taskbar) | Returns `etch.ErrUnsupported` (uses `.desktop` icon) | N/A |
| **Spell-Check (`sys/spelling`)** | Full `NSSpellChecker` (spelling, grammar, dictionary, inline predictions) | `Available() == false`; safe no-ops | `Available() == false`; safe no-ops | `Available() == false` |
| **File Watching (`sys/watch`)** | CoreServices FSEvents on serial `libdispatch` queue | Overlapped `ReadDirectoryChangesW` + `CancelIoEx` | Recursive `inotify` + `epoll` + `eventfd` (`ErrWatchLimit` on `ENOSPC`/`EMFILE`) | Native host OS backend |
| **HTTP Proxy (`sys/proxy`)** | Env vars → `CFNetworkCopySystemProxySettings` | Env vars → WinHTTP IE/WPAD/PAC & static | Env vars → GNOME `gsettings` / KDE `kioslaverc` | Native host OS backend |
| **Self-Updates (`sys/updater`)** | Extracts & stages next to `.app`; post-exit swapper runs on `Quit`/`Relaunch` | In-place swap + uninstall registry refresh (requires `.app-files`) | In-place swap + `.desktop` refresh (requires `.app-files`; disabled in AppImage) | Testable via `updater.New` + custom `Source` & `InstallTarget` |
| **External GPU Textures** | `IOSurface` (`RGBA8Premul`, `BGRA8Premul`, `NV12`, `I420`) & `MTLTexture` + `MTLSharedEvent` | `DXGIShared` (`RGBA8Premul`, `BGRA8Premul`, `NV12`) + `ID3D12Fence`; no `I420`; `HasKeyedMutex` unwired in 1.0 | `VkImage` & single-plane `DMABuf` (`RGBA8Premul`/`BGRA8Premul`; no `NV12`/`I420`, FD ownership transfers) + timeline `VkSemaphore` | `ExternalHandleSoftwareBuffer` (`RGBA8Premul`, `BGRA8Premul`, `NV12`, `I420`) |

## Wayland-Only Linux Invariant

::callout
+++
type = "important"
title = "Linux desktop backend is strictly Wayland-only"
+++
Etch's Linux windowing driver (`wlx` / `xdg-shell`) requires an active Wayland compositor (`WAYLAND_DISPLAY`). Pure X11 sessions and **`Xvfb` fail at `etch.App.Run()`**. Never launch `Xvfb` for CI or agent verification — run headless tests with [`ui/uitest`](/reference/tooling/uitest) (`uitest.BackendNoop` or `uitest.BackendSoftware`) under `CGO_ENABLED=0 go test ./...`.
::

## Threading & Callback Contracts

| Surface | Calling Thread | Callback Thread | Re-entrancy / Blocking Note |
| :--- | :--- | :--- | :--- |
| `sys/menu` setters & `Menu` mutations | :badge[Goroutine-Safe]{variant="tip"} | `MenuItem.Click` → **main thread** | Mutate items only via `Set*` methods after adding to a `Menu`. |
| `sys/dialog.*` | :badge[Goroutine-Safe]{variant="tip"} | Returns synchronously | Blocks caller. On **main thread**, pumps OS events while waiting (allows re-entrant UI handlers!). Call from a goroutine or [`ui.Task`](/reference/core/roots-scopes-and-state) to avoid re-entrancy. |
| `sys/clipboard.*` | :badge[Goroutine-Safe]{variant="tip"} | `Watch`, `Options.OnRelease`, `transfer.Lazy` → **main thread** | Never read/write the clipboard inside a `transfer.Lazy` provider (`clipboard.ErrReentrant`). |
| `sys/shell.Secrets.*` | :badge[Goroutine-Safe]{variant="tip"} | Returns synchronously | On **main thread**, offloads blocking keyring I/O and pumps events so OS unlock dialogs never deadlock the UI. |
| `sys/shell` events (`Tray`, `Notification`, `GlobalShortcut`, `Power`, `Network`, `OnSecondInstance`) | :badge[Goroutine-Safe]{variant="tip"} | All callbacks → **main thread** | Keep handlers non-blocking; offload I/O to goroutines or `ui.Task`. |
| `sys/watch` | :badge[Goroutine-Safe]{variant="tip"} | `WithIgnore` → **background / OS thread** | `WithIgnore` must be thread-safe and fast; consume `Watcher.Events()` on any goroutine. |
| `sys/locale`, `sys/theme` | :badge[Goroutine-Safe]{variant="tip"} | `OnLocaleChanged`, `OnRegionChanged`, `OnUpdated` → **main thread** | Inside `ui.Root`, read `c.Env()` rather than polling `sys/theme` or `sys/locale`. |
| `sys/input.TextInputClient` | :badge[UI Thread Only]{variant="warning"} | All 8 methods → **main thread** (synchronous) | Must never block or deadlock against a background goroutine. |
| `native/*` | :badge[Goroutine-Safe]{variant="tip"} | `ThumbButton.Click` → **main thread** | `linux.WithVulkanQueue(fn)` executes `fn` synchronously while holding Etch's shared `VkQueue` mutex. |

## Verification Hooks (`etch ctl` & `ui/uitest`)

- **Live platform environment probing:** Run `go tool etch ctl env` (`dark`, `rtl`, `scale`, `reduce-motion`, `locale`, `reset`), `go tool etch ctl i18n` (`locale <tag|en-XA|ar-XB|reset>`), `go tool etch ctl focus`, and `go tool etch ctl windows`. See [`etch ctl` Reference](/reference/tooling/ctl).
- **Headless CI testing:** Run `CGO_ENABLED=0 go test ./...` using [`ui/uitest`](/reference/tooling/uitest) (`SetDark`, `SetRTL`, `SetHighContrast`, `SetTextScale`, `OverrideEnv`, `EnableFlyouts`, `AccessTree`, `TextInputState`, `DispatchAccessAction`). Override `sys/paths` in tests with `paths.Set(paths.UserData, t.TempDir())`.
