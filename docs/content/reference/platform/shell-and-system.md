+++
title = "Shell, Paths, Theme, Watch, Proxy & Updater"
nav_title = "Shell & System"
description = "Exhaustive API reference for sys/shell, sys/paths, sys/theme, sys/spelling, sys/watch, sys/proxy, and sys/updater."
+++

# Shell, Paths, Theme, Watch, Proxy & Updater

Seven portable :badge[CGO_ENABLED=0]{variant="accent"} :badge[System]{variant="info"} packages expose desktop OS integration without CGO: `sys/shell`, `sys/paths`, `sys/theme`, `sys/spelling`, `sys/watch`, `sys/proxy`, and `sys/updater`.

For conceptual walkthroughs, see [Shell and Desktop Guide](/guides/platform-and-system/shell-and-desktop).

## Package Chooser

| Need | Package | Pre-`Run` Safe? | Notes |
| :--- | :--- | :---: | :--- |
| Tray icon, notifications, URL schemes, single-instance lock, keychain secrets, global hotkeys, power/network, launchers/Trash/Quick Look | `sys/shell` | Partial (`RequestSingleInstanceLock`, `WasOpenedAtLogin`, `RecentDocuments`, `On*` listeners) | Probe `*Supported()` inside `WhenReady`. |
| Standard OS directories (`UserData`, `Cache`, `Logs`, `Resources`, `Desktop`, etc.) | `sys/paths` | **Yes** | Override with `paths.Set(name, dir)` in portable mode or tests. |
| App dark mode, system accessibility prefs, window control button layout | `sys/theme` | Partial (`SystemIsDark`, `Source`, `SetSource`, `OnUpdated`) | Inside `ui.Root`, read `c.Env()` instead for automatic reactive invalidation. |
| Native spell/grammar check, user dictionary, inline predictions | `sys/spelling` | `Available()` only | **macOS only** (`NSSpellChecker`); safe no-ops elsewhere. |
| Recursive zero-idle-wakeup directory watching | `sys/watch` | **Yes** | FSEvents (macOS), `ReadDirectoryChangesW` (Win), `inotify`+`epoll` (Linux). |
| Environment + OS HTTP/HTTPS/SOCKS5 proxy resolution | `sys/proxy` | **Yes** | Drop-in `http.Client{Transport: proxy.Transport()}`. |
| Ed25519-signed, delta-capable self-updates | `sys/updater` | **Yes** | Auto-configured from `etch.json` `"updates"` via `go tool etch build`. |

---

## `sys/shell`

`ekesti.dev/etch/sys/shell` · :badge[System]{variant="info"} · Imports `etch`

### Capability Probes

All eight probes are `NeedsApp`-gated (call inside `etch.App.WhenReady` or later):

| Probe | macOS | Windows | Linux (Wayland) |
| :--- | :--- | :--- | :--- |
| `TraySupported() bool` | `true` | `true` | Conditional (D-Bus StatusNotifierItem / AppIndicator) |
| `NotificationsSupported() bool` | `true` | `true` | Conditional (notification daemon) |
| `GlobalShortcutsSupported() bool` | `true` | `true` | Conditional (`org.freedesktop.portal.GlobalShortcuts`) |
| `SecretsSupported() bool` | `true` (Keychain) | `true` (Credential Manager) | Conditional (D-Bus Secret Service) |
| `LoginItemSupported() bool` | Conditional (`.app` bundle + macOS 13+ `SMAppService`) | `true` | `true` (XDG autostart `.desktop`) |
| `PreviewItemSupported() bool` | `true` (`QLPreviewPanel`) | `false` | `false` |
| `TrashSupported() bool` | `true` | `true` | `true` |
| `RecentDocumentsSupported() bool` | `true` (`NSDocumentController` + JSON) | `true` (`SHAddToRecentDocs` + JSON) | `false` (local JSON + `RoleOpenRecent` only) |

### File, App, Recent Docs, Login, URL Scheme & Single-Instance API

```go [sys_shell_core.go]
// Launchers, Trash, Quick Look, Icons, Beep (NeedsApp-gated)
func OpenExternal(url string) error
func OpenPath(path string) error
func ShowItemInFolder(path string) error
func TrashItem(path string) error
func TrashItemResult(path string) (string, error) // returns destination path inside Trash
func PreviewItem(path string) error               // macOS Quick Look
func Beep()
func FileIcon(path string, size int) ([]byte, error) // size x size PNG
func TypeIcon(ext string, size int) ([]byte, error)  // leading "." optional; size x size PNG

type InstalledApp struct{ Name, ID, Path string }
func InstalledApps() ([]InstalledApp, error)      // sorted by Name
func DefaultApp(url string) (InstalledApp, error)
func LaunchApp(app InstalledApp) error

// Recent documents (max 10, newest first, persisted in <UserData>/recent-documents.json)
func AddRecentDocument(path string) error         // NeedsApp-gated; converts to abs path
func RecentDocuments() []string                   // Pre-Run safe; filters deleted paths
func ClearRecentDocuments() error                 // NeedsApp-gated; clears JSON + OS + RoleOpenRecent

// Launch at login (--etch-opened-at-login stripped from os.Args at init)
func OpenAtLogin() bool
func SetOpenAtLogin(open bool) error
func WasOpenedAtLogin() bool

// Custom URL schemes (lowercased & validated; macOS also requires etch.json urlSchemes -> Info.plist)
func RegisterURLScheme(scheme string) error
func UnregisterURLScheme(scheme string) error     // Windows & Linux
func IsURLSchemeRegistered(scheme string) bool

// Single-instance lock (Pre-Run safe; call early in main() after etch.App.SetName)
func RequestSingleInstanceLock() (bool, error)
func OnSecondInstance(fn func(args []string, workingDir string)) (off func())
```

**Single-instance lock contract:** Uses an exclusive non-blocking file lock (`flock` on Unix, `LockFileEx` on Windows) paired with a per-user/per-app Unix domain socket (`$XDG_RUNTIME_DIR` or user-private temp dir, mode `0o600`). If an existing instance is exiting, retries with exponential backoff (5 ms → 100 ms) up to **30 s** before returning a timeout error. Secondary launches forward `os.Args[1:]`, working directory, and `XDG_ACTIVATION_TOKEN`/`DESKTOP_STARTUP_ID` to the primary instance, invoking `OnSecondInstance` on the main thread inside the activation-token context (allowing `win.Focus()` to raise on Wayland/Windows).

### System Tray (`shell.NewTray`)

`NewTray` **panics on the main thread** if called before `App.IsReady()` (`WhenReady`); from a background goroutine, it blocks on `WaitReady()`.

::param-field
+++
name = "ID"
type = "string"
lang = "go"
default = '""'
+++
Stable identifier for the tray item.
::

::param-field
+++
name = "Icon / IconIsTemplate"
type = "[]byte / bool"
lang = "go"
default = "nil / false"
+++
PNG image bytes; `IconIsTemplate: true` enables automatic light/dark tinting in the macOS menu bar.
::

::param-field
+++
name = "Title / MonospacedTitle"
type = "string / bool"
lang = "go"
default = '"" / false'
+++
macOS text beside the icon; `MonospacedTitle: true` uses tabular numerals for live counters/timers.
::

::param-field
+++
name = "ToolTip"
type = "string"
lang = "go"
default = '""'
+++
Hover tooltip string.
::

::param-field
+++
name = "Menu"
type = "*menu.Menu"
lang = "go"
default = "nil"
+++
Attached context menu. When `nil`, left-clicking the tray icon fires `OnClick`.
::

```go [sys_shell_tray.go]
func NewTray(opts TrayOptions) (*Tray, error)
func (t *Tray) Destroy()
func (t *Tray) Anchor() *etch.TrayAnchor // pass to etch.FlyoutOptions{Tray: tray.Anchor()}
func (t *Tray) Bounds() etch.Rectangle
func (t *Tray) Dark() bool
func (t *Tray) Menu() *menu.Menu
func (t *Tray) SetMenu(m *menu.Menu)
func (t *Tray) PopUpMenu()
func (t *Tray) SetIcon(png []byte, template bool) error
func (t *Tray) SetTitle(title string)    // macOS
func (t *Tray) SetToolTip(tip string)
func (t *Tray) OnClick(fn func()) func()
func (t *Tray) OnRightClick(fn func()) (off func())
func (t *Tray) OnAppearanceChange(fn func()) (off func())
```

### Desktop Notifications (`shell.NewNotification`)

::param-field
+++
name = "ID"
type = "string"
lang = "go"
default = 'auto ("etch-<random>")'
+++
Identifier for replacing, dismissing, or matching clicks via `etch.App.OnNotificationClick(func(id string))`.
::

::param-field
+++
name = "Title / Subtitle / Body"
type = "string"
lang = "go"
default = '""'
+++
Notification text lines.
::

::param-field
+++
name = "Silent / Group"
type = "bool / string"
lang = "go"
default = 'false / ""'
+++
`Silent: true` suppresses OS alert sound; `Group` threads related notifications.
::

::param-field
+++
name = "Image / Sender"
type = "[]byte / *NotificationSender"
lang = "go"
default = "nil"
+++
Optional PNG attachment or direct-message sender (`NotificationSender{ID, Name, Avatar}`).
::

```go [sys_shell_notif.go]
var ErrNotificationsDenied error
func NewNotification(opts NotificationOptions) *Notification
func ClearNotifications()
func (n *Notification) ID() string
func (n *Notification) Show() error
func (n *Notification) ShowContext(ctx context.Context) error // cancels authorization wait
func (n *Notification) Close()
func (n *Notification) OnClick(fn func()) (off func()) // main thread
```

### Global Shortcuts, Power, Network & Keychain Secrets

```go [sys_shell_singletons.go]
// Global shortcuts (uses Accelerator Syntax; Register* is NeedsApp-gated)
type GlobalShortcutOptions struct {
	Description string            // Wayland XDG Desktop Portal dialog label
	OnKeys      func(keys string) // reports user-rebound combo from Wayland portal
}
var GlobalShortcut *GlobalShortcutModule
// Methods: Register(acc string, fn func()) error
//          RegisterWith(acc string, opts GlobalShortcutOptions, fn func()) error
//          IsRegistered(acc string) bool
//          Unregister(acc string)
//          UnregisterAll()

// Power & session monitoring (On* listeners queue pre-Run; Keep*/IdleTime are NeedsApp-gated)
var Power *PowerModule
// Methods: IsOnBattery() bool
//          IdleTime() time.Duration
//          KeepAwake(reason string, display bool) (release func()) // idempotent release
//          KeepRunning(reason string) (release func())             // prevents macOS App Nap
//          OnSuspend(fn func()) (off func())                       // main thread
//          OnResume(fn func()) (off func())                        // main thread
//          OnLockScreen(fn func()) (off func())                    // main thread
//          OnUnlockScreen(fn func()) (off func())                  // main thread

// Network reachability (OnChanged fires on main thread only when Online or Metered changes)
type NetworkStatus struct { Online, Metered bool }
var Network *NetworkModule
// Methods: Status() NetworkStatus // NeedsApp-gated
//          OnChanged(fn func(status NetworkStatus)) (off func())

// OS Keychain / Credential Manager / Secret Service
const MaxSecretSize = 2560 // maximum value length in bytes
var ErrSecretNotFound error
var Secrets SecretsModule  // default service = bundle ID or app name
// Methods: Service(service string) SecretsModule
//          Get(key string) ([]byte, error)
//          Set(key string, value []byte) error
//          Delete(key string) error
```

See [Accelerator Syntax](/reference/platform/menus-dialogs-clipboard#accelerator-syntax) for valid `GlobalShortcut` strings. For `Secrets`, both `service` and `key` must be non-empty, `<= 256` bytes, and contain no NUL (`\x00`); `value` must be `<= MaxSecretSize` (2,560 bytes). Called on the main thread, `Secrets.{Get,Set,Delete}` automatically offload blocking keyring I/O and pump native events so OS unlock prompts never deadlock the UI.

---

## `sys/paths`

`ekesti.dev/etch/sys/paths` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} :badge[Pre-Run Safe]{variant="tip"}

Resolves and overrides 14 well-known application and user directories.

```go [sys_paths.go]
type Name string
func Get(name Name) (string, error)
func Set(name Name, path string) // "" clears override
```

| Constant (`paths.Name`) | Value | Auto-Created (`0o755`) | macOS | Windows | Linux |
| :--- | :--- | :---: | :--- | :--- | :--- |
| `paths.Home` | `"home"` | No | `os.UserHomeDir()` | `os.UserHomeDir()` | `os.UserHomeDir()` |
| `paths.AppData` | `"appData"` | No | `~/Library/Application Support` | `%AppData%` | `$XDG_CONFIG_HOME` (`~/.config`) |
| `paths.UserData` | `"userData"` | **Yes** | `~/Library/Application Support/<App>` | `%AppData%\<App>` | `$XDG_CONFIG_HOME/<App>` |
| `paths.Cache` | `"cache"` | **Yes** | `~/Library/Caches/<App>` | `%LocalAppData%\<App>` | `$XDG_CACHE_HOME/<App>` |
| `paths.Logs` | `"logs"` | **Yes** | `~/Library/Logs/<App>` | `%AppData%\<App>\logs` | `$XDG_CONFIG_HOME/<App>/logs` |
| `paths.Resources` | `"resources"` | No | `<Bundle>.app/Contents/Resources` (or `./resources` under `go run`/`go test`) | Exe dir (or `./resources` under `go run`/`go test`) | Exe dir (or `./resources` under `go run`/`go test`) |
| `paths.Temp` | `"temp"` | No | `os.TempDir()` | `os.TempDir()` | `os.TempDir()` |
| `paths.Exe` | `"exe"` | No | `os.Executable()` | `os.Executable()` | `os.Executable()` |
| `paths.Desktop` | `"desktop"` | No | `~/Desktop` | Known Folder (follows OneDrive) | `$XDG_DESKTOP_DIR` / `user-dirs.dirs` / `~/Desktop` |
| `paths.Documents` | `"documents"` | No | `~/Documents` | Known Folder (follows OneDrive) | `$XDG_DOCUMENTS_DIR` / `user-dirs.dirs` / `~/Documents` |
| `paths.Downloads` | `"downloads"` | No | `~/Downloads` | Known Folder (follows OneDrive) | `$XDG_DOWNLOAD_DIR` / `user-dirs.dirs` / `~/Downloads` |
| `paths.Music` | `"music"` | No | `~/Music` | Known Folder (follows OneDrive) | `$XDG_MUSIC_DIR` / `user-dirs.dirs` / `~/Music` |
| `paths.Pictures` | `"pictures"` | No | `~/Pictures` | Known Folder (follows OneDrive) | `$XDG_PICTURES_DIR` / `user-dirs.dirs` / `~/Pictures` |
| `paths.Videos` | `"videos"` | No | `~/Movies` | Known Folder (follows OneDrive) | `$XDG_VIDEOS_DIR` / `user-dirs.dirs` / `~/Videos` |

*(Note: `paths.Resources` resolves `os.Getenv("ETCH_RESOURCES")` on Android and falls back to `<wd>/resources` whenever the binary lives under a temporary `go-build*` directory from `go run`/`go test`. Use `paths.Set(paths.Resources, dir)` to override in desktop tests.)*

---

## `sys/theme`

`ekesti.dev/etch/sys/theme` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"}

Reads and overrides effective appearance, system accessibility preferences, and desktop titlebar button placement. Inside `ui.Root`, prefer [`c.Env()`](/reference/core/styling-and-chrome) so scopes automatically re-render on changes.

```go [sys_theme.go]
type Mode string
const (
	System Mode = "system"
	Light  Mode = "light"
	Dark   Mode = "dark"
)

type Prefs struct {
	Accent             color.NRGBA
	ReduceMotion       bool
	ReduceTransparency bool
	HighContrast       bool
	TextScale          float64 // defaults to 1.0 when OS reports <= 0
}

type WindowButton string
const (
	WindowButtonClose    WindowButton = "close"
	WindowButtonMinimize WindowButton = "minimize"
	WindowButtonMaximize WindowButton = "maximize"
)

type ButtonLayout struct { Start, End []WindowButton }
func (b ButtonLayout) Empty() bool
func (b ButtonLayout) Has(button WindowButton) bool

func IsDark() bool                  // NeedsApp-gated; effective app appearance
func SystemIsDark() bool            // Pre-Run safe (returns false before backend ready); ignores SetSource
func Source() Mode                  // Pre-Run safe; returns System unless overridden
func SetSource(m Mode)              // Pre-Run safe (applies when initialized); "" resets to System
func Preferences() Prefs            // NeedsApp-gated; atomic cached snapshot
func WindowButtons() ButtonLayout   // NeedsApp-gated; macOS Start=[Close,Min,Max], Win/Linux End=[Min,Max,Close], tiling WM empty
func OnUpdated(fn func()) (off func()) // Pre-Run safe; fires on main thread
```

---

## `sys/spelling`

`ekesti.dev/etch/sys/spelling` · :badge[macOS · No-Op Elsewhere]{variant="warning"}

Native `NSSpellChecker` bindings on macOS. On Windows and Linux, `Available()` returns `false` and every other call is a safe no-op (`Check`/`Guesses` → `nil`, `Correction` → `""`, boolean probes → `false`, `LearnWord`/`UnlearnWord` → no-op, `Predict` → invokes `cb("")`).

```go [sys_spelling.go]
type Issue struct {
	From, To    int    // UTF-8 byte offsets into checked text
	Grammar     bool   // true for grammar issue, false for spelling
	Description string
}

func Available() bool                           // Pre-Run safe, goroutine-safe
func Check(text string, grammar bool) []Issue   // NeedsApp-gated; marshals to main thread
func Guesses(text string, from, to int) []string
func Correction(text string, from, to int) string
func CorrectsAutomatically() bool
func LearnWord(word string)
func UnlearnWord(word string)
func HasLearnedWord(word string) bool
func PredictsInline() bool
func Predict(text string, at int, cb func(string)) // cb runs on main thread with predicted suffix or ""
```

---

## `sys/watch`

`ekesti.dev/etch/sys/watch` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} :badge[Pre-Run Safe]{variant="tip"}

Zero-CGO recursive filesystem watcher with zero idle wakeups:
- **macOS:** CoreServices `FSEvents` via `purego` on a dedicated serial `libdispatch` queue (one stream per watcher; no per-directory FDs).
- **Windows:** Overlapped `ReadDirectoryChangesW` (`watchSubTree=true`) with `CancelIoEx` immediate cancellation.
- **Linux:** Recursive `inotify` multiplexed with `epoll` + `eventfd` wakeup, automatically watching newly created subdirectories (`ErrWatchLimit` on `ENOSPC`/`EMFILE`).

```go [sys_watch.go]
var (
	ErrWatchLimit  error // OS watch/FD limit reached (e.g. Linux fs.inotify.max_user_watches / EMFILE)
	ErrUnsupported error // platform has no native file-watch backend
)

type Op uint32
const (
	OpCreate   Op = 1 << iota // entry created
	OpWrite                   // content modified
	OpRemove                  // entry removed
	OpRename                  // entry renamed or moved
	OpChmod                   // metadata/permissions changed
	OpOverflow                // notifications dropped; rescan Event.Path
)
func (o Op) Has(other Op) bool
func (o Op) String() string // pipe-separated names

type Event struct {
	Path     string // cleaned absolute path (or affected root/dir on Overflow)
	Op       Op
	IsDir    bool
	Overflow bool   // true when OpOverflow set; consumer must rescan Path
}

type Option func(*config)
func WithLatency(d time.Duration) Option               // default 50ms (FSEvents latency / Win+Linux coalesce window)
func WithBufferSize(n int) Option                      // default 256; overflow folds into OpOverflow rather than blocking OS thread
func WithIgnore(fn func(path string, isDir bool) bool) Option // skips dir+descendants (avoids Linux inotify watches); runs on background/OS thread

func Open(ctx context.Context, roots []string, opts ...Option) (*Watcher, error)
func (w *Watcher) Events() <-chan Event
func (w *Watcher) Err() error   // non-nil only on fatal backend error
func (w *Watcher) Close() error // idempotent; waits for goroutines and closes Events()
```

---

## `sys/proxy`

`ekesti.dev/etch/sys/proxy` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} :badge[Pre-Run Safe]{variant="tip"}

Zero-CGO HTTP, HTTPS, and SOCKS5 proxy resolver.

**Precedence order:**
1. **`NO_PROXY` / `no_proxy`** is always honored as a bypass list (`(nil, nil)`).
2. If any of **`HTTP_PROXY`**, **`HTTPS_PROXY`**, or **`ALL_PROXY`** (case-insensitive; uppercase wins over lowercase) is set, the environment is used exclusively and OS settings are not queried.
3. Otherwise falls back to OS proxy settings:
   - **macOS:** `CFNetworkCopySystemProxySettings` via `purego` (HTTP/HTTPS/SOCKS5, `ExcludeSimpleHostnames`, `ExceptionsList`).
   - **Windows:** WinHTTP `WinHttpGetIEProxyConfigForCurrentUser` + `WinHttpGetProxyForUrl` (WPAD/PAC) and static per-scheme rules/bypasses.
   - **Linux:** GNOME `gsettings` and KDE `kioslaverc`.

```go [sys_proxy.go]
func Resolve(ctx context.Context, target *url.URL) (*url.URL, error) // (nil, nil) for direct
func FromRequest(req *http.Request) (*url.URL, error)                // matches http.Transport.Proxy
func Transport() *http.Transport                                     // http.DefaultTransport clone with Proxy: FromRequest
```

---

## `sys/updater`

`ekesti.dev/etch/sys/updater` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} :badge[Pre-Run Safe]{variant="tip"}

Signed, resumable, delta-capable self-updater backed by Ed25519 Envelope v2 verification, persistent ETag + monotonic anti-rollback `Sequence` state in `<CacheDir>/updates/state.json`, VCDIFF `.delta` patches (with `.tar.zst` fallback and HTTP `Range` resume across candidate mirrors), and safe OS swaps. See [`etch keygen` & `etch.json` `"updates"`](/reference/tooling/cli#etch-keygen) for release signing setup.

### `updater.Options` Fields

::param-field
+++
name = "Feed / PublicKeys / Target"
type = "string"
lang = "go"
default = 'injected by etch build'
+++
HTTPS update feed base URL (loopback `http://` allowed for local testing; non-loopback `http://` requires `ETCH_UPDATER_ALLOW_HTTP=1` at build time), Ed25519 public keyring, and target triple (defaults to `GOOS-GOARCH`, e.g. `"darwin-universal"`). Automatically injected into `Default()` by `go tool etch build` when `etch.json` defines `"updates"`.
::

::param-field
+++
name = "DefaultChannel / CurrentVersion / Identifier"
type = "string"
lang = "go"
default = '"release" / app meta'
+++
Default release channel (`DefaultChannel = "release"` or `PrereleaseChannel = "prerelease"`), running version string, and bundle/app identifier.
::

::param-field
+++
name = "CacheDir / InstallTarget"
type = "string"
lang = "go"
default = "paths.Cache / running app"
+++
`CacheDir` stores `<CacheDir>/updates/state.json` and `last-install-error.txt`. `InstallTarget` overrides the detected bundle/app directory (useful for isolated tests).
::

::param-field
+++
name = "HTTPClient / Source"
type = "*http.Client / Source"
lang = "go"
default = "nil (default HTTPS)"
+++
Custom HTTP client or pluggable `Source` (all manifests and artifacts are still cryptographically verified against `PublicKeys`).
::

::param-field
+++
name = "IsDev"
type = "bool"
lang = "go"
default = "auto (ETCH_DEV*)"
+++
Forces `Availability()` to report `UnavailableDev` when `true`. `Default()` detects dev mode automatically via `ETCH_DEV=1`, `ETCH_DEV_CTL`, `ETCH_DEV_STATE`, or `ETCH_DEV_HOST`.
::

### `Availability` States

| Constant | `String()` | Cause |
| :--- | :--- | :--- |
| `Available` | `"available"` | Client is configured, writable, and eligible to self-update. |
| `UnavailableUnconfigured` | `"unconfigured"` | Missing `Feed`/`Source` or invalid/empty `PublicKeys`. |
| `UnavailableDev` | `"dev"` | Running under `etch dev` (`IsDev` / `ETCH_DEV*`). |
| `UnavailableTranslocated` | `"translocated"` | macOS App Translocation (`/AppTranslocation/` path). |
| `UnavailableNotBundle` | `"not-bundle"` | macOS executable is not inside a `.app` bundle. |
| `UnavailableAppImage` | `"appimage"` | Linux process running inside an AppImage (`$APPIMAGE`/`$APPDIR`). |
| `UnavailableNotInstalled` | `"not-installed"` | Windows/Linux directory lacks the `.app-files` install marker beside the binary. |
| `UnavailableReadOnly` | `"read-only"` | Parent of `.app` (macOS) or app directory (Windows/Linux) failed write probe. |

### Full API Surface (`sys/updater`)

```go [sys_updater.go]
const (
	DefaultChannel    = "release"
	PrereleaseChannel = "prerelease"
)

var (
	ErrDisabled             error // Check called when !Enabled()
	ErrManualUpdateRequired error // Update.Install when manifest MinVersion > CurrentVersion
	ErrRollback             error // Check rejected manifest with Sequence < persisted MaxSequence
)

type Availability uint8 // String() string
type ManifestQuery struct { Target, Channel, Current, Locale, ETag string }
type ManifestResult struct { Body io.ReadCloser; ETag string; NotModified bool }
type CheckOptions struct { Channel, Locale string }
type Source interface {
	Manifest(ctx context.Context, q ManifestQuery) (ManifestResult, error)
	Open(ctx context.Context, url string, offset int64) (body io.ReadCloser, partial bool, err error)
}

func Default() *Client // lazily initialized from build ldflags; auto-wired into etch.App Relaunch/Quit/Ready
func New(opts Options) *Client

func (c *Client) Availability() Availability
func (c *Client) Enabled() bool
func (c *Client) Target() string
func (c *Client) CurrentVersion() string
func (c *Client) Channel() string
func (c *Client) DefaultChannel() string
func (c *Client) SetChannel(ch string)  // "" restores DefaultChannel()
func (c *Client) SetSource(src Source)  // nil restores default HTTPS feed
func (c *Client) Check(ctx context.Context, opts CheckOptions) (*Update, error) // 30s default deadline; (nil, nil) if up to date or OS too old
func (c *Client) HasPending() bool      // staged macOS bundle awaiting Quit/Relaunch
func (c *Client) ApplyPendingOnRelaunch(args []string) bool
func (c *Client) ApplyPendingOnQuit()
func (c *Client) TakeLastInstallError() error // returns & clears macOS post-exit swapper error
func (c *Client) CleanLeftovers()       // auto-run asynchronously on App ready when configured

type Update struct {
	Version              string
	Channel              string
	Sequence             uint64
	Notes                string
	Date                 time.Time
	RequiresManualUpdate bool
	Sources              []string
}
func (up *Update) NotesFor(locale string) string
func (up *Update) Install(ctx context.Context, progress func(downloaded, total int64)) error
```

**Install & swap lifecycle:**
- **macOS:** `Install` stages the new `.app` beside the running bundle without spawning background helpers. `Default()` automatically hooks `etch.App.Relaunch` (`ApplyPendingOnRelaunch`) and `etch.App.Quit` (`ApplyPendingOnQuit`) to launch the post-exit swapper. Check `TakeLastInstallError()` on next startup.
- **Windows / Linux:** `Install` swaps files in place (`.old-<pid>` leftovers cleaned on next launch via `CleanLeftovers`) and refreshes the Windows uninstall registry entry or Linux `.desktop` entry when `InstallTarget == ""`.

---

## Invariants & Anti-Patterns

- **Never call `shell.NewTray` or `shell.*Supported()` before `WhenReady` on the main thread:** Triggers a pre-`Run` panic.
- **Do not store large blobs in `shell.Secrets`:** Hard cap is **`MaxSecretSize` (2,560 bytes)**; store an encryption key in `Secrets` and keep encrypted payloads in `paths.UserData`.
- **Always handle `Event.Overflow` in `sys/watch`:** When the kernel or channel buffer fills, `sys/watch` folds dropped notifications into a single `Event{Overflow: true, Op: OpOverflow}` rather than blocking OS notification threads; rescan `ev.Path` whenever `ev.Overflow` is true.
- **Keep `watch.WithIgnore` fast and concurrency-safe:** It runs on OS callback or background goroutines; returning `true` for directories (e.g. `.git`, `node_modules`) prevents Linux `inotify` watch exhaustion (`ErrWatchLimit`).
- **Prefer `c.Env()` over `sys/theme` inside `ui.Root`:** Direct `theme.IsDark()` / `theme.Preferences()` calls do not register scope subscriptions; `c.Env()` automatically triggers reactive rebuilds and honors `etch ctl env` / `uitest` overrides.
- **Always call `etch.App.SetName(...)` before `shell.RequestSingleInstanceLock()`:** Lock and socket paths hash the app identifier/name.

## Verification Hooks (`etch ctl` & `ui/uitest`)

- **Theme & accessibility overrides in live mode:** `go tool etch ctl env dark on|off|reset`, `ctl env reduce-motion on|off|reset`, `ctl env scale 1.5`, `ctl env reset`. See [`etch ctl` Reference](/reference/tooling/ctl).
- **Headless testing (`ui/uitest`):** Toggle theme/prefs via `tv.SetDark(true)`, `tv.SetHighContrast(true)`, `tv.SetTextScale(1.25)`, or `tv.OverrideEnv(...)` ([`ui/uitest` Reference](/reference/tooling/uitest)).
- **Deterministic isolation in unit tests:** Call `paths.Set(paths.UserData, t.TempDir())` / `paths.Set(paths.Cache, t.TempDir())` (with `t.Cleanup(func() { paths.Set(..., "") })`), and construct isolated updaters via `updater.New(updater.Options{Source: mockSrc, InstallTarget: dir, CacheDir: cache, PublicKeys: pub})`.
