+++
title = "Shell and Desktop Integration"
nav_title = "Shell and Desktop"
description = "Desktop shell services (sys/shell), standard OS paths (sys/paths), system theme and accessibility preferences (sys/theme), and native spell-checking (sys/spelling)."
+++

# Shell and Desktop Integration

Desktop OS integration :badge[sys/*]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"} spans four packages (`sys/shell`, `sys/paths`, `sys/theme`, `sys/spelling`): tray/notifications/secrets/hotkeys/power/network, standard OS directories, theme and accessibility prefs, and macOS spell-checking.

## 1. Desktop Shell Services (`sys/shell`)

### Capability Probing and Parity Matrix

Probe runtime support—especially on Linux (**Wayland-only** with optional D-Bus/XDG portals) and unbundled macOS runs. All `shell.*Supported()` functions require an initialized [`etch.App`](../core/app-and-windows.md) (`WhenReady` or later).

| Capability | Probe | macOS | Windows | Linux |
| :--- | :--- | :--- | :--- | :--- |
| System Tray (`NewTray`) | `TraySupported()` | Yes | Yes | Conditional: D-Bus StatusNotifierItem / AppIndicator |
| Global Hotkeys (`GlobalShortcut`) | `GlobalShortcutsSupported()` | Yes | Yes | Conditional: `org.freedesktop.portal.GlobalShortcuts` |
| OS Keychain (`Secrets`) | `SecretsSupported()` | Yes (Keychain) | Yes (Credential Manager) | Conditional: D-Bus Secret Service |
| Launch at Login (`SetOpenAtLogin`) | `LoginItemSupported()` | Conditional: `.app` bundle + `SMAppService` (13+) | Yes | Yes (XDG autostart `.desktop`) |
| Quick Look (`PreviewItem`) | `PreviewItemSupported()` | Yes (`QLPreviewPanel`) | No | No |
| Move to Trash (`TrashItem`) | `TrashSupported()` | Yes | Yes | Yes |
| Recent Docs (`AddRecentDocument`) | `RecentDocumentsSupported()` | Yes (`NSDocumentController` + JSON) | Yes (`SHAddToRecentDocs` + JSON) | Local JSON + `RoleOpenRecent` only |
| Notifications (`NewNotification`) | `NotificationsSupported()` | Yes | Yes | Conditional: notification daemon |
| URL Schemes (`RegisterURLScheme`) | `IsURLSchemeRegistered(s)` | Bundle `Info.plist` + Launch Services | Dynamic `Register`/`Unregister` | Dynamic `Register`/`Unregister` |
| Single Instance / Power / Network / Open / Icons / Beep | *(always available)* | Yes | Yes | Yes |

### Shell Helpers

```go [shell_helpers.go]
_ = shell.OpenExternal("https://example.com/docs")
_ = shell.OpenPath("/Users/alex/report.pdf")
_ = shell.ShowItemInFolder("/Users/alex/report.pdf")
_ = shell.TrashItem(tempPath)
trashDest, err := shell.TrashItemResult(oldFile)

if shell.PreviewItemSupported() {
	_ = shell.PreviewItem("/Users/alex/diagram.png")
}

filePNG, err := shell.FileIcon("/Users/alex/report.pdf", 32)
typePNG, err := shell.TypeIcon(".md", 32) // leading dot trimmed

apps, err := shell.InstalledApps()
defaultBrowser, err := shell.DefaultApp("https://example.com")
_ = shell.LaunchApp(defaultBrowser)
shell.Beep()
```

### System Tray (`shell.NewTray`)

Call `NewTray` inside `WhenReady` or later (panics on main thread before ready; blocks from background goroutines).

::param-field{name="ID" type="string" default=""}
Stable identifier for the tray item.
::
::param-field{name="Icon / IconIsTemplate" type="[]byte / bool" default="nil / false"}
PNG icon bytes; `IconIsTemplate: true` tints for macOS light/dark menu bars.
::
::param-field{name="Title / MonospacedTitle" type="string / bool" default='"" / false'}
macOS text beside icon; `MonospacedTitle` uses tabular numerals for counters/timers.
::
::param-field{name="ToolTip" type="string" default=""}
Hover tooltip string.
::
::param-field{name="Menu" type="*menu.Menu" default="nil"}
When `nil`, left-click fires `OnClick` (and enables activation).
::

```go [tray.go]
if shell.TraySupported() {
	tray, err := shell.NewTray(shell.TrayOptions{
		ID: "com.example.notes.tray", Icon: trayIconPNG, IconIsTemplate: true,
		Title: "3", MonospacedTitle: true, ToolTip: "Notes — 3 reminders", Menu: trayMenu,
	})
	if err != nil {
		return err
	}
	defer tray.Destroy()

	offClick := tray.OnClick(func() { toggleQuickCaptureWindow() })
	defer offClick()
	_ = etch.FlyoutOptions{Tray: tray.Anchor()} // anchor OS flyout to tray icon
	_ = tray.OnAppearanceChange(func() { updateTrayIconForBar(tray.Dark()) })
}
```

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `Anchor` / `Bounds` | `Anchor() *etch.TrayAnchor`, `Bounds() etch.Rectangle` | Anchor handle for `etch.NewFlyout` and screen geometry. |
| `SetIcon` / `SetTitle` / `SetToolTip` | `SetIcon([]byte, bool) error`, `SetTitle(string)`, `SetToolTip(string)` | Live visual updates. |
| `SetMenu` / `Menu` / `PopUpMenu` | `SetMenu(*menu.Menu)`, `Menu() *menu.Menu`, `PopUpMenu()` | Manage or programmatically open attached menu. |
| `Dark` / `OnAppearanceChange` | `Dark() bool`, `OnAppearanceChange(func()) func()` | Menu-bar/taskbar theme state and live updates. |
| `OnClick` / `OnRightClick` / `Destroy` | `OnClick(func()) func()`, `OnRightClick(func()) func()`, `Destroy()` | Main-thread click hooks and teardown. |

### Desktop Notifications (`shell.NewNotification`)

::param-field{name="ID" type="string" default="auto"}
Auto-generated as `"etch-<random>"` when empty.
::
::param-field{name="Title / Subtitle / Body" type="string" default=""}
Primary notification text lines.
::
::param-field{name="Silent / Group" type="bool / string" default='false / ""'}
Suppresses sound; groups related notifications.
::
::param-field{name="Image / Sender" type="[]byte / *NotificationSender" default="nil"}
Optional attachment bytes or DM sender (`{ID, Name, Avatar}`).
::

```go [notifications.go]
if shell.NotificationsSupported() {
	n := shell.NewNotification(shell.NotificationOptions{
		ID: "sync-complete", Title: "Workspace Synced", Subtitle: "3 notes updated",
		Body: "All changes were merged cleanly.", Group: "sync", Image: previewPNG,
		Sender: &shell.NotificationSender{ID: "user-42", Name: "Sam", Avatar: avatarPNG},
	})
	n.OnClick(func() { focusMainWindow() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := n.ShowContext(ctx); errors.Is(err, shell.ErrNotificationsDenied) {
		// permission denied in OS settings
	}
}
```

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `Show` / `ShowContext` | `Show() error`, `ShowContext(context.Context) error` | Presents notification; canceling `ctx` during prompt removes it if delivered later. |
| `ID` / `Close` / `ClearNotifications` | `ID() string`, `Close()`, `shell.ClearNotifications()` | Inspect, dismiss one, or clear all app notifications. |
| `OnClick` / `App.OnNotificationClick` | `OnClick(func()) func()`, `etch.App.OnNotificationClick(func(string))` | Per-instance or global (survives object drop / restart) click handler. |

### URL Schemes and Single-Instance Locking

```go [deeplink.go]
_ = shell.RegisterURLScheme("myapp")
_ = shell.IsURLSchemeRegistered("myapp")
etch.App.OnOpenURL(func(rawURL string) { openNoteFromDeepLink(rawURL) })
_ = shell.UnregisterURLScheme("myapp") // Windows / Linux
```

On macOS, also declare `CFBundleURLTypes` in `Info.plist` via [`etch.json`](../../reference/cli.md) and `go tool etch build --bundle`.

```go [single_instance.go]
func main() {
	etch.App.SetName("MyNotes")
	primary, err := shell.RequestSingleInstanceLock()
	if err != nil {
		log.Fatal(err)
	}
	if !primary {
		return // args forwarded to primary instance
	}
	shell.OnSecondInstance(func(args []string, workingDir string) {
		mainWin.Focus() // runs in Wayland/Windows activation token context
		handleArgs(args, workingDir)
	})
	etch.App.Run()
}
```

Uses an exclusive non-blocking file lock (`flock` on Unix, `LockFileEx` on Windows) plus a per-user/per-app Unix socket (`$XDG_RUNTIME_DIR` or temp dir); retries up to 30s if a previous instance is exiting and forwards `XDG_ACTIVATION_TOKEN` / `DESKTOP_STARTUP_ID`.

### Recent Documents and Launch at Login

```go [recent_and_login.go]
_ = shell.AddRecentDocument("/Users/alex/notes/roadmap.md") // persists up to 10 in recent-documents.json
recent := shell.RecentDocuments()                           // filters missing paths; refreshes RoleOpenRecent
_ = shell.ClearRecentDocuments()

if shell.LoginItemSupported() {
	_ = shell.SetOpenAtLogin(true)
	_ = shell.OpenAtLogin()
}
if shell.WasOpenedAtLogin() { // --etch-opened-at-login stripped at init
	startMinimizedToTray()
}
```

Clicking a `menu.RoleOpenRecent` entry triggers `etch.App.OnOpenFile(func(path string) { ... })`.

### Power and Network Singletons

```go [power_network.go]
offSuspend := shell.Power.OnSuspend(func() { flushOpenFiles() })
releaseAwake := shell.Power.KeepAwake("Exporting video", true) // display=true keeps screen on
releaseRun := shell.Power.KeepRunning("Background indexing")   // prevents macOS App Nap
defer func() { offSuspend(); releaseAwake(); releaseRun() }()

status := shell.Network.Status() // NetworkStatus{Online, Metered}
offNet := shell.Network.OnChanged(func(s shell.NetworkStatus) { setOfflineBanner(!s.Online) })
defer offNet()
```

| Singleton | Methods | Behavior |
| :--- | :--- | :--- |
| `shell.Power` | `OnSuspend`, `OnResume`, `OnLockScreen`, `OnUnlockScreen` | Main-thread lifecycle hooks (each returns `off func()`). |
| `shell.Power` | `KeepAwake(reason string, display bool) func()`, `KeepRunning(reason string) func()` | Idempotent sleep / App Nap assertions. |
| `shell.Power` | `IsOnBattery() bool`, `IdleTime() time.Duration` | Power source and user idle duration. |
| `shell.Network` | `Status() NetworkStatus`, `OnChanged(func(NetworkStatus)) func()` | Fires on main thread only when `Online` or `Metered` changes. |

### OS Keychain Secrets (`shell.Secrets`)

```go [secrets.go]
if shell.SecretsSupported() {
	if err := shell.Secrets.Set("refresh-token", []byte(tok)); err != nil {
		return err
	}
	raw, err := shell.Secrets.Get("refresh-token")
	if errors.Is(err, shell.ErrSecretNotFound) { /* unset */ }
	_ = shell.Secrets.Delete("refresh-token")

	syncSecrets := shell.Secrets.Service("com.example.notes.sync")
	_ = syncSecrets.Set("api-key", []byte(key))
}
```

::callout
+++
type = "important"
title = "Limits and deadlock prevention"
+++
Values are capped at **`shell.MaxSecretSize` (2560 bytes)**; service and key names must be non-empty, `<= 256` bytes, with no NUL (`\x00`). On the main thread, `Get`/`Set`/`Delete` offload blocking keyring I/O while pumping events so unlock prompts never deadlock the UI.
::

### Global Hotkeys (`shell.GlobalShortcut`)

Call after `etch.App.Run` initializes. Uses [accelerator syntax](./menus-dialogs-and-clipboard.md#accelerator-syntax).

::param-field{name="Description" type="string" default=""}
Human-readable label shown by XDG Desktop Portal dialogs on Wayland.
::
::param-field{name="OnKeys" type="func(keys string)" default="nil"}
Reports the actual bound combo if the Wayland portal lets the user rebind it.
::

```go [global_shortcut.go]
if shell.GlobalShortcutsSupported() {
	_ = shell.GlobalShortcut.Register("CmdOrCtrl+Shift+Space", toggleQuickLauncher)
	_ = shell.GlobalShortcut.RegisterWith("CmdOrCtrl+Alt+N", shell.GlobalShortcutOptions{
		Description: "Capture a quick note",
		OnKeys:      updateShortcutHint,
	}, openQuickNote)
}
```

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `Register` / `RegisterWith` | `Register(acc string, fn func()) error`, `RegisterWith(acc, opts, fn) error` | Binds system-wide shortcut; `fn` runs on main thread. |
| `IsRegistered` | `IsRegistered(acc string) bool` | Checks active binding state. |
| `Unregister` / `UnregisterAll` | `Unregister(acc string)`, `UnregisterAll()` | Releases one or all shortcuts. |

## 2. Standard OS Paths (`sys/paths`)

Safe before `etch.App.Run`. Override with `paths.Set(name, dir)` (empty string clears).

```go [paths.go]
userDataDir, err := paths.Get(paths.UserData) // auto-created (0o755)
paths.Set(paths.UserData, tempTestDir)        // portable mode / tests
paths.Set(paths.UserData, "")                 // clear override
```

| Constant (`paths.Name`) | Auto-Created | macOS | Windows | Linux |
| :--- | :--- | :--- | :--- | :--- |
| `paths.Home` | No | `os.UserHomeDir()` | `os.UserHomeDir()` | `os.UserHomeDir()` |
| `paths.AppData` | No | `~/Library/Application Support` | `%AppData%` | `$XDG_CONFIG_HOME` (`~/.config`) |
| `paths.UserData` | **Yes** | `~/Library/Application Support/<App>` | `%AppData%\<App>` | `$XDG_CONFIG_HOME/<App>` |
| `paths.Cache` | **Yes** | `~/Library/Caches/<App>` | `%LocalAppData%\<App>` | `$XDG_CACHE_HOME/<App>` |
| `paths.Logs` | **Yes** | `~/Library/Logs/<App>` | `%AppData%\<App>\logs` | `$XDG_CONFIG_HOME/<App>/logs` |
| `paths.Resources` | No | `<Bundle>.app/Contents/Resources` (or `./resources`) | Exe dir (or `./resources`) | Exe dir (or `./resources`) |
| `paths.Temp` / `Exe` | No | `os.TempDir()` / `os.Executable()` | `os.TempDir()` / `os.Executable()` | `os.TempDir()` / `os.Executable()` |
| `Desktop`, `Documents`, `Downloads`, `Music`, `Pictures`, `Videos` | No | `~/<Folder>` (`Movies` for Videos) | Known Folders (follows OneDrive) | `$XDG_*_DIR` / `user-dirs.dirs`, else `~/<Folder>` |

## 3. Theme and Accessibility (`sys/theme`)

Atomic, thread-safe reads; inside `ui.Root`, prefer `c.Env()` (which auto-updates and rebuilds).

::param-field{name="Accent" type="color.NRGBA" default="system"}
Desktop accent color.
::
::param-field{name="ReduceMotion" type="bool" default="false"}
User prefers reduced animations.
::
::param-field{name="ReduceTransparency" type="bool" default="false"}
User prefers opaque surfaces over glass/blur.
::
::param-field{name="HighContrast" type="bool" default="false"}
Increased-contrast accessibility mode.
::
::param-field{name="TextScale" type="float64" default="1.0"}
System font scaling multiplier.
::

```go [theme.go]
isDark := theme.IsDark()
prefs := theme.Preferences()
theme.SetSource(theme.Dark) // theme.System | theme.Light | theme.Dark
off := theme.OnUpdated(func() { log.Printf("dark=%v", theme.IsDark()) })
defer off()

layout := theme.WindowButtons() // macOS: Start=[Close,Min,Max]; Win/Linux: End=[Min,Max,Close]; tiling WM: empty
if layout.Has(theme.WindowButtonMaximize) { /* render control */ }
```

## 4. Native Spell-Checking (`sys/spelling`)

::callout
+++
type = "important"
title = "macOS only"
+++
Implemented on **macOS only** (`NSSpellChecker`). On Windows and Linux, `spelling.Available()` returns `false` and all calls are safe no-ops (`Check`/`Guesses` return `nil`, `Correction` returns `""`, booleans return `false`, `Predict` calls `cb("")`).
::

`spelling.Available()` is safe pre-`Run` from any goroutine; all other calls require an initialized app and marshal onto the main thread.

```go [spelling.go]
if spelling.Available() {
	text := "Ths is a simple exampel."
	for _, iss := range spelling.Check(text, true) { // From/To are UTF-8 byte offsets
		suggestions := spelling.Guesses(text, iss.From, iss.To)
		autoFix := spelling.Correction(text, iss.From, iss.To)
		log.Printf("%q (grammar=%v): %v (auto=%q)", text[iss.From:iss.To], iss.Grammar, suggestions, autoFix)
	}
	if !spelling.HasLearnedWord("Etch") {
		spelling.LearnWord("Etch")
	}
	if spelling.PredictsInline() {
		spelling.Predict("Thank you for your ", len("Thank you for your "), func(suffix string) {
			showGhostSuggestion(suffix) // main thread
		})
	}
	_ = spelling.CorrectsAutomatically()
}
```

## 5. Recursive File Watcher (`sys/watch`)

`ekesti.dev/etch/sys/watch` provides zero-CGO recursive directory watching with zero idle wakeups across desktop platforms:

- **macOS**: CoreServices `FSEvents` bound via `purego` on a dedicated serial `libdispatch` queue (one stream per watcher, no per-directory FDs).
- **Windows**: Overlapped `ReadDirectoryChangesW` (`watchSubTree=true`) with `CancelIoEx` immediate cancellation.
- **Linux**: Recursive `inotify` multiplexed with `epoll` and an `eventfd` wakeup descriptor, automatically watching newly created/moved-in subdirectories and returning `watch.ErrWatchLimit` on `ENOSPC`/`EMFILE`.

```go [watch.go]
import (
	"context"
	"path/filepath"
	"time"

	"ekesti.dev/etch/sys/watch"
)

w, err := watch.Open(ctx, []string{projectDir},
	watch.WithLatency(50*time.Millisecond),
	watch.WithIgnore(func(path string, isDir bool) bool {
		return isDir && filepath.Base(path) == ".git"
	}),
)
if err != nil {
	return err
}
defer w.Close()

for ev := range w.Events() {
	if ev.Overflow {
		rescan(ev.Path)
		continue
	}
	handleChange(ev.Path, ev.Op)
}
```

## 6. System HTTP Proxy Resolver (`sys/proxy`)

`ekesti.dev/etch/sys/proxy` resolves HTTP, HTTPS, and SOCKS5 proxies without CGO. Process environment variables (`NO_PROXY`, `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY`, case-insensitive) take precedence; when unset, it queries native OS settings (macOS `CFNetworkCopySystemProxySettings`, Windows WinHTTP IE/WPAD/PAC and static per-scheme proxy strings, Linux GNOME `gsettings` and KDE `kioslaverc`).

```go [proxy.go]
import (
	"net/http"

	"ekesti.dev/etch/sys/proxy"
)

client := &http.Client{
	Transport: proxy.Transport(), // clones http.DefaultTransport with Proxy: proxy.FromRequest
}
```
