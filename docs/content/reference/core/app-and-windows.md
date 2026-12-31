+++
title = "App and Windows Reference"
nav_title = "App and Windows"
description = "Complete API reference for ekesti.dev/etch: etch.App, sentinel errors, all WindowOptions fields, *Window methods and events, WindowState persistence, Screen metrics, and RunOnMain dispatch."
+++

# App and Windows Reference

`import "ekesti.dev/etch"` · :badge[Main-Thread Marshaled]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"} :badge[Stable 1.x]{variant="tip"}

Process lifecycle singleton (`etch.App`), native OS windows (`*etch.Window`), child/modal/panel windows, geometry persistence (`WindowState`), display metrics (`etch.Screen`), and main-thread marshaling (`RunOnMain` / `PostOnMain`). For walkthroughs and shutdown recipes, see the [App and Windows Guide](/guides/core/app-and-windows). For OS flyouts (`NewFlyout` / `FlyoutOptions`), see [Overlays Reference](/reference/core/overlays).

## When to Choose Window Modes & Dispatch Primitives

### Window Type Chooser

| Mode | Configuration | OS Behavior | Use When |
| :--- | :--- | :--- | :--- |
| Standard top-level window | `etch.NewWindow(WindowOptions{...})` | Framed or `TitleBarHidden`/`HiddenInset` desktop window | Primary document, workspace, or settings windows. |
| Child floating window | `WindowOptions{Parent: mainWin}` | Ordered above `Parent`; closes automatically when `Parent` closes | Inspectors, tool palettes, detached preview windows. |
| Child modal window / sheet | `WindowOptions{Parent: mainWin, Modal: true}` | Blocks input to `Parent` (native macOS sheet unless `Parent` is a flyout; keeps parent flyout open) | Save/delete confirmation sheets, modal login/auth dialogs wider than a flyout. |
| Launcher / quick-entry panel | `WindowOptions{Panel: true}` | Floats over all Spaces/virtual desktops and fullscreen apps; skips Dock/taskbar; takes keyboard without activating app on macOS | Spotlight/Raycast-style command launchers, quick-capture bars. |
| OS-backed flyout | `c.OpenFlyout(...)` or `etch.NewFlyout(...)` | Frameless `WorkArea`-clamped popover/menu window with `FitContent` | Context menus, tray popovers, dropdowns escaping parent window bounds. |

### Main-Thread Dispatch Chooser

| Primitive | Blocking? | Triggers L2 Rebuild? | Post-Quit Behavior | Notes |
| :--- | :---: | :--- | :--- | :--- |
| `(*ui.State[T]).Set` / `Update` / `Touch` | Lock only | **Subscribed `Scope`s only** | Safe no-op wake | Preferred for all reactive UI updates. |
| `(*ui.Ref).Focus` / `Blur` / `ScrollIntoView` / `RequestDraw` | Inline on UI; async off-thread | No (targeted wake / draw-only) | Safe no-op | Auto-marshals via `Root.Post` off-thread. |
| `(*ui.Root).Post(fn)` | No (async) | **No** (unless `fn` mutates `State`) | Dropped after `Detach` | Use for UI-thread-only queries (`Ref.Bounds()`, `Root.SyncTextInput()`). |
| `(*etch.Window).Update(fn)` | No (async) | **Yes — full root rebuild** (`DirtyTree`) | Dropped after close/quit | Runs `fn` on main thread, then coalesces `Invalidate()`. |
| `(*etch.Window).Invalidate()` | No (atomic) | **Yes — full root rebuild** (`DirtyTree`) | No-op after close | Multiple calls before next frame coalesce into one frame. |
| `etch.PostOnMain(fn) bool` | No (async) | **No** | Returns `false` (`fn == nil` or stopped) | Non-blocking scheduling on OS main thread. |
| `etch.RunOnMain(fn)` | **Yes** (inline if on main) | **No** | Drops `fn` and returns | For `Window.NativeHandle()` or synchronous main-thread reads. |

## Top-Level Symbols & Sentinel Errors

```go [etch_top_level.go]
const Version = version.Version

var (
	ErrLoopStopped  error // Main event loop has stopped
	ErrUnsupported  error // Operation unsupported on this OS or display server
	ErrWindowClosed error // Target *Window (or Parent) has been closed/destroyed
)

var App *Application     // Process-wide application singleton
var Screen *ScreenModule // Connected display topology singleton

func RunOnMain(fn func())
func PostOnMain(fn func()) bool
func NewWindow(opts WindowOptions) (*Window, error)
func NewFlyout(opts FlyoutOptions) (*Window, error)
func Windows() []*Window         // All open windows & flyouts in creation order
func WindowByID(id int) *Window  // Lookup by Window.ID(), or nil
func FocusedWindow() *Window     // Focused window of this app, or nil
```

::param-field
+++
name = "etch.ErrLoopStopped"
type = "error"
lang = "go"
+++
Returned when an operation requires the main event loop after shutdown. Match with `errors.Is`.
::

::param-field
+++
name = "etch.ErrUnsupported"
type = "error"
lang = "go"
+++
Returned when a platform or display server does not support the call (for example, `Window.SetIcon` on Linux/Wayland). Match with `errors.Is`.
::

::param-field
+++
name = "etch.ErrWindowClosed"
type = "error"
lang = "go"
+++
Returned when operating on a closed or destroyed `*etch.Window` (or passing a destroyed `Parent`). Match with `errors.Is`.
::

## `etch.App` (`*etch.Application`)

Concrete singleton `*Application` accessed through `etch.App`. All methods except `Run()` are :badge[Goroutine-safe]{variant="tip"} (transparently marshaled to the main thread). `Run()` is :badge[UI thread only]{variant="warning"} (`main()`).

### Supporting Types

```go [etch_app_types.go]
type AboutPanelOptions struct {
	ApplicationName    string
	ApplicationVersion string
	Version            string // Build version shown next to ApplicationVersion
	Copyright          string
	Credits            string
}

type Preventable struct { /* unexported */ }
func (p *Preventable) PreventDefault()
func (p *Preventable) DefaultPrevented() bool

type QuitEvent struct {
	Preventable
	SessionEnding bool // OS logout/restart/shutdown; PreventDefault is ignored
	Reloading     bool // True during `go tool etch dev` hot-reload swap
}

type Content struct { /* unexported */ } // Produced by (*ui.Root).Content()
func (c Content) Valid() bool
```

### Lifecycle, Identity & OS Integration Methods

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `Run` | `func() error` | Starts native event loop on `main()` and blocks until quit. Hooks `SIGINT`/`SIGTERM` (1st signal runs graceful `Quit()`; 2nd exits immediately). |
| `Quit` | `func()` | Initiates cancelable graceful quit (`OnBeforeQuit` → `Window.OnClose` → save `WindowState` → `OnWillQuit` → stop loop with 3s grace → `OnQuit`). |
| `Exit` | `func(code int)` | Synchronously destroys windows (`Root.Detach`), saves `WindowStateStore`, and calls `os.Exit(code)`. **Skips all quit/close events and does not wait for `ui.Task`s.** |
| `Relaunch` | `func(args ...string)` | Runs graceful `Quit()` then spawns a fresh instance (`open -n <.app>` on macOS bundles, `os/exec` elsewhere); overrides `os.Args[1:]` when `args` given. |
| `WhenReady` | `func(fn func())` | Runs `fn` on main thread once backend launch completes (schedules immediately if already ready). |
| `IsReady` | `func() bool` | Reports whether backend launch has finished. |
| `IsPackaged` | `func() bool` | Reports whether running from an app bundle (`etch dev` / `etch build`) vs. plain binary. |
| `IsDev` | `func() bool` | Reports whether running inside an `etch dev` session. |
| `Name` / `SetName` | `func() string` / `func(name string)` | Gets or overrides app name. Call `SetName` **before `Run()`**. Defaults to bundle name, then executable name. |
| `Version` / `SetVersion` | `func() string` / `func(v string)` | Gets or overrides app version (defaults to packaged bundle version). |
| `Identifier` | `func() string` | Returns bundle/package identifier if packaged, else `""`. |
| `Focus` / `IsActive` | `func()` / `func() bool` | Activates app to foreground / reports whether this app is currently frontmost/active. |
| `Hide` / `Show` / `IsHidden` | `func()` / `func()` / `func() bool` | Hides or unhides all app windows (macOS). |
| `Badge` / `SetBadge` / `SetBadgeCount` | `func() string` / `func(text string)` / `func(n int)` | App icon badge (`""` or `0` clears). macOS Dock, Windows taskbar (`>99` renders `99+`), supporting Linux docks. |
| `ShowAboutPanel` | `func(opts AboutPanelOptions)` | Displays standard macOS About panel. |
| `SetWindowStateStore` | `func(s WindowStateStore)` | Replaces default `window-state.json` store (`nil` restores default). Call before first keyed window. |
| `ClearWindowStates` | `func() error` | Persists empty map to store and suppresses further state saves for this run. Safe from any goroutine and inside quit listeners. |

### Application Events

Every `On*` method returns an unsubscribe function `off func()`.

| Method | Listener Signature | Semantics |
| :--- | :--- | :--- |
| `OnReady` | `func()` | Fires once when backend launch completes (before queued `WhenReady` callbacks). |
| `OnWindowCreated` | `func(w *Window)` | Fires for every newly created window and flyout. |
| `OnWindowAllClosed` | `func()` | Fires when last open window closes (unless quitting). **Without a listener, `App.Quit()` runs automatically.** |
| `OnActivate` | `func(hasVisibleWindows bool)` | App re-activated (e.g., macOS Dock click). Reopen a window when `!hasVisibleWindows`. |
| `OnDidBecomeActive` / `OnDidResignActive` | `func()` | App gains or loses active status. |
| `OnBeforeQuit` | `func(e *QuitEvent)` | Runs before closing windows. `e.PreventDefault()` aborts quit unless `e.SessionEnding`. |
| `OnWillQuit` | `func(e *QuitEvent)` | Runs after all windows close, before stopping loop. Cancelable unless `e.SessionEnding`. |
| `OnQuitCanceled` | `func()` | Fires when `OnBeforeQuit`, `Window.OnClose`, or `OnWillQuit` cancels a quit (reset app quitting flags here). |
| `OnQuit` | `func()` | Final synchronous hook after loop stops and window states flush. Process may exit immediately upon return on `SessionEnding`. |
| `OnOpenFile` | `func(path string)` | Associated files, macOS Dock drops, or CLI args. **Register before `Run()`.** |
| `OnOpenURL` | `func(url string)` | Custom URL scheme launches. **Register before `Run()`.** |
| `OnNotificationClick` | `func(id string)` | Clicked OS notification ID (including cold-launch on macOS). **Register before `Run()`.** |
| `OnMemoryWarning` | `func()` | Main-thread memory pressure callback; Etch trims native caches after listeners return. |

## `WindowOptions` & Window Chrome Enums

`etch.NewWindow(opts WindowOptions) (*Window, error)` creates a native window. Zero value `WindowOptions{}` creates a visible, resizable, centered `800×600` DIP window titled `App.Name()`.

### Supporting Enums & Types

```go [etch_window_enums.go]
type Point struct{ X, Y int }
type Size struct{ Width, Height int }
type Rectangle struct{ X, Y, Width, Height int } // Screen DIPs; primary top-left (0, 0)

type CloseEvent struct { Preventable; Window *Window }
type FileDropEvent struct { Paths []string; X, Y int } // DIPs

type TitleBarStyle string
const (
	TitleBarDefault     TitleBarStyle = "default"
	TitleBarHidden      TitleBarStyle = "hidden"      // Content fills window; OS controls overlay top corner
	TitleBarHiddenInset TitleBarStyle = "hiddenInset" // Inset traffic lights on macOS; TitleBarHidden elsewhere
)

type WindowButtonsTheme string
const (
	ButtonsThemeSystem WindowButtonsTheme = "system"
	ButtonsThemeLight  WindowButtonsTheme = "light" // Dark glyphs for light custom title bars (Win/Linux)
	ButtonsThemeDark   WindowButtonsTheme = "dark"  // Light glyphs for dark custom title bars (Win/Linux)
)

type Vibrancy string
const (
	VibrancyNone       Vibrancy = ""
	VibrancyWindow     Vibrancy = "window"
	VibrancyContent    Vibrancy = "content"
	VibrancySidebar    Vibrancy = "sidebar"
	VibrancyHeader     Vibrancy = "header"
	VibrancyTitlebar   Vibrancy = "titlebar"
	VibrancyMenu       Vibrancy = "menu"
	VibrancyPopover    Vibrancy = "popover"
	VibrancyHUD        Vibrancy = "hud"
	VibrancySheet      Vibrancy = "sheet"
	VibrancyGlass      Vibrancy = "glass"       // macOS 26+ Liquid Glass regular
	VibrancyGlassClear Vibrancy = "glass-clear" // macOS 26+ Liquid Glass clear
)

type ProgressState string
const (
	ProgressNone          ProgressState = ""
	ProgressNormal        ProgressState = "normal"
	ProgressIndeterminate ProgressState = "indeterminate"
	ProgressPaused        ProgressState = "paused" // Yellow on Windows; normal elsewhere
	ProgressError         ProgressState = "error"  // Red on Windows; normal elsewhere
)

type ProgressBar struct {
	State ProgressState // Defaults to ProgressNormal when Value > 0, else ProgressNone
	Value float64       // [0, 1]
}
```

### Complete `WindowOptions` Fields (41 Fields)

::param-field
+++
name = "Title / Content / StateKey"
type = "string / Content / string"
default = 'App.Name() / Content{} / ""'
lang = "go"
+++
Window title, retained UI attachment (`root.Content()`), and persistence key for `WindowStateStore`. When a saved state exists for `StateKey`, it overrides `Position`, `Width`, `Height`, `UseContentSize`, `Maximized`, and `FullScreen`.
::

::param-field
+++
name = "Width / Height / UseContentSize"
type = "int / int / bool"
default = "800 / 600 / false"
lang = "go"
+++
Initial window dimensions in DIPs. `UseContentSize: true` interprets `Width`/`Height` as the client content area rather than outer frame.
::

::param-field
+++
name = "Position / MinWidth / MinHeight / MaxWidth / MaxHeight"
type = "*Point / int / int / int / int"
default = "nil / 0 / 0 / 0 / 0"
lang = "go"
+++
Top-left screen DIPs (`nil` centers; `&Point{0, 0}` places at origin) and resize bounds (`0` = unconstrained).
::

::param-field
+++
name = "Hidden / Maximized / FullScreen / SkipTaskbar"
type = "bool"
default = "false"
lang = "go"
+++
Initial visibility, screen state, and taskbar suppression (`SkipTaskbar`: Windows/Linux). With `Hidden: true`, Etch still draws the first frame off-screen and fires `OnReadyToShow`. With `Hidden: false` and valid `Content`, `NewWindow` defers showing until the next main-loop turn (`settleShow`) so the caller receives `*Window` before frame 1 runs.
::

::param-field
+++
name = "Level / Focus"
type = "WindowLevel / WindowFocus"
default = "LevelNormal / FocusDefault"
lang = "go"
+++
`Level` selects the window's stacking tier: `LevelNormal`, `LevelFloating`, `LevelStatus` (macOS status/menu-bar level 25 with automatic menu-bar frame unconstraining; Wayland `LayerOverlay` with `SetExclusiveZone(-1)`), or `LevelPopUp` (macOS level 101; Wayland `LayerOverlay`). `Panel: true` defaults to `LevelFloating` when `Level == LevelNormal`. `Focus` selects keyboard focus policy: `FocusDefault`, `FocusOnDemand` (clicks dispatch to controls without stealing keyboard focus from the active app while explicit `Focus()` or clicking a text input still promotes the window to key), or `FocusNever` (strictly non-focusable HUD/overlay).
::

::param-field
+++
name = "Frameless / TitleBarStyle / TrafficLightPosition / TitleBarHeight / HideWindowButtons / AutoHideMenuBar"
type = "bool / TitleBarStyle / *Point / int / bool / bool"
default = 'false / TitleBarDefault / nil / 0 / false / false'
lang = "go"
+++
Chrome geometry. `TitleBarHidden`/`TitleBarHiddenInset` extend content under OS controls (read `c.Env().TitleBar` insets). `TrafficLightPosition` offsets the close button on macOS. `TitleBarHeight` sets the strip height on Windows (`0` = 32 DIP) and Linux (`0` = desktop header height). `HideWindowButtons` hides controls while retaining shadow, rounded corners, and resize edges (unlike `Frameless` on Windows). `AutoHideMenuBar` hides the Win/Linux menu bar until :kbd[Alt] / :kbd[F10].
::

::param-field
+++
name = "BackgroundColor / Transparent / Opacity / CornerRadius"
type = "string / bool / *float64 / int"
default = '"" / false / nil (1.0) / 0'
lang = "go"
+++
`BackgroundColor` paints pre-first-frame fill (`"#1e1e1e"`, `"#rgba"`, `"rgb(30 30 30)"`, or `"light-dark(#light, #dark)"`; ignored when `Transparent: true`). `Opacity` clamps non-nil values to `[0, 1]`. `CornerRadius` rounds corners in DIPs on macOS (frameless and titled) and enables system rounding on Windows 11 frameless windows (ignored on Linux).
::

::param-field
+++
name = "Vibrancy / VibrancyTint / VibrancyInteractive"
type = "Vibrancy / string / bool"
default = 'VibrancyNone / "" / false'
lang = "go"
+++
Translucent backdrop material behind transparent content (macOS and Windows 11 22H2+; OS-specific materials live in [Native Platform Reference](/reference/platform/native)). On Windows, only a window created with a vibrancy material can show one, and its menu bar opens via :kbd[Alt]/:kbd[F10]. `VibrancyTint` (CSS / `light-dark(...)`) and `VibrancyInteractive` (`NSGlassEffectView effectIsInteractive`) apply to macOS 26+ Liquid Glass and are ignored elsewhere.
::

::param-field
+++
name = "DisableResize / DisableMove / DisableMinimize / DisableMaximize / DisableClose / DisableFullScreen / DisableShadow"
type = "bool"
default = "false"
lang = "go"
+++
Opt-out capability flags (all default to enabled). Note: on Linux, a window retains its creation-time `DisableShadow` setting.
::

::param-field
+++
name = "ConsumeActivationClick / IgnoreMouseEvents"
type = "bool"
default = "false"
lang = "go"
+++
`ConsumeActivationClick` eats the click that activates an inactive window on macOS/Windows (by default, the click also reaches UI content). `IgnoreMouseEvents` creates a click-through window from creation with zero race window.
::

::param-field
+++
name = "Parent / Modal / Panel"
type = "*Window / bool / bool"
default = "nil / false / false"
lang = "go"
+++
`Parent` makes a child window ordered above `Parent` (which may be a flyout) and closed with it; `OnWindowAllClosed` defers until parent + all children destroy. `Modal` makes a child window modal to `Parent` (native macOS sheet unless `Parent` is a flyout, which stays open while the modal shows). `Panel` creates a non-activating Spotlight/launcher panel floating over all Spaces/fullscreen apps and excluded from taskbar/Dock/app switcher (cannot minimize, maximize, or fullscreen).
::

## `*etch.Window` Methods & Events

All 98 methods on `*Window` are :badge[Goroutine-safe]{variant="tip"}.

### Runtime Properties & Operations (82 Methods)

| Category | Methods | Key Notes & Platform Caveats |
| :--- | :--- | :--- |
| **Identity & Lifecycle** | `ID() int`, `NativeHandle() uintptr`, `Parent() *Window`, `IsFlyout() bool`, `IsPanel() bool`, `IsDestroyed() bool`, `Close()`, `Destroy()` | `NativeHandle` returns `NSWindow*` (macOS), `HWND` (Windows), or Wayland `wl_surface*`/surface ID (Linux). `Close()` runs `OnClose` (vetoable); `Destroy()` bypasses `OnClose`, synchronously detaches `ui.Root`, and destroys any owned host GPU renderer. |
| **Visibility & Focus** | `Show()`, `ShowInactive()`, `Hide()`, `IsVisible() bool`, `Focus()`, `Blur()`, `IsFocused() bool`, `FlashFrame(flash bool)` | Calling `Hide()` immediately after `NewWindow` prevents initial show. `IsVisible()` remains `true` when minimized or occluded (check `IsMinimized()`). |
| **Window State** | `Minimize()`, `Restore()`, `IsMinimized() bool`, `Maximize()`, `Unmaximize()`, `ToggleMaximize()`, `IsMaximized() bool`, `SetFullScreen(bool)`, `ToggleFullScreen()`, `IsFullScreen() bool` | Triggers debounced `WindowState` capture while preserving last normal bounds. |
| **Geometry** | `Bounds() Rectangle`, `SetBounds(Rectangle)`, `ContentBounds() Rectangle`, `SetContentBounds(Rectangle)`, `Position() (x, y int)`, `SetPosition(x, y int)`, `Size() (w, h int)`, `SetSize(w, h int)`, `ContentSize() (w, h int)`, `SetContentSize(w, h int)`, `Center()`, `SetMinimumSize(w, h int)`, `SetMaximumSize(w, h int)`, `CornerRadius() float64`, `SetAnchor(Rectangle)` | Screen DIPs for `Bounds`/`Position`, content DIPs for `ContentSize`/`SetAnchor`. `SetAnchor` is a no-op on non-flyout windows; on `FitContent` flyouts with a pending invalidation it flushes, re-measures, and repositions atomically. `CornerRadius()` returns `0` when square (fullscreen, Win maximized, Linux). |
| **Capabilities** | `SetResizable(bool)` / `IsResizable() bool`, `SetMovable(bool)` / `IsMovable() bool`, `SetMinimizable(bool)` / `IsMinimizable() bool`, `SetMaximizable(bool)` / `IsMaximizable() bool`, `SetClosable(bool)` / `IsClosable() bool`, `SetLevel(WindowLevel)` / `Level() WindowLevel`, `SetSkipTaskbar(bool)`, `SetVisibleOnAllWorkspaces(bool)`, `SetContentProtection(bool)`, `SetAutoHideMenuBar(bool)` | `SetLevel(LevelStatus)` / `LevelPopUp` raises above the macOS menu bar (bypassing frame clamping) and maps to Wayland `LayerOverlay` with `SetExclusiveZone(-1)` (`HWND_TOPMOST` on Windows for `Level >= LevelFloating`). `SetContentProtection(true)` excludes window from screen capture/recording. On macOS, `SetVisibleOnAllWorkspaces(true)` shows over fullscreen apps only when accessory activation policy is set. |
| **Title, Document & Icon** | `Title() string`, `SetTitle(string)`, `SetDocumentEdited(bool)` / `IsDocumentEdited() bool`, `SetRepresentedFile(string)` / `RepresentedFile() string`, `SetIcon(png []byte) error` | `SetDocumentEdited(true)` prepends `"*"` on Win/Linux while `Title()` still returns the clean string; macOS shows a close-button dot. `SetRepresentedFile` enables macOS titlebar proxy icon. `SetIcon` works on Windows (`nil` restores app icon), returns `ErrUnsupported` on Wayland, and is a `nil` no-op on macOS. |
| **Appearance & Chrome** | `SetBackgroundColor(string) error`, `SetVibrancy(Vibrancy)`, `SetVibrancyTint(string) error`, `SetVibrancyInteractive(bool)`, `Opacity() float64`, `SetOpacity(float64)`, `HasShadow() bool`, `SetHasShadow(bool)`, `SetWindowButtonsTheme(WindowButtonsTheme)`, `SetProgressBar(ProgressBar)` | `SetVibrancy` on Windows only changes material on windows created with a vibrancy material. `SetHasShadow` is creation-time only on Linux. `SetProgressBar` is app-wide (last writer wins) on macOS/Linux. |
| **Input Pass-Through & DnD** | `IgnoresMouseEvents() bool`, `SetIgnoreMouseEvents(bool)`, `SetInputRegion(rects []Rectangle)`, `StartDataDrag(transfer.Data, transfer.DragOptions) error`, `CancelDataDrag()` | `SetIgnoreMouseEvents(true)` wins over `SetInputRegion`. `SetInputRegion(nil)` restores full window; empty slice passes all mouse events through. `rects` are content-relative DIPs. On Windows, input-region switching polls every `15.6 ms` while visible. |
| **Content & Capture** | `Invalidate()`, `Update(fn func())`, `Capture() ([]byte, error)` | `Capture()` renders UI content to PNG bytes. |

### Window Events (16 Events)

Every listener returns `off func()`:

| Event | Callback | Notes |
| :--- | :--- | :--- |
| `OnReadyToShow` | `func()` | Fires once after `Content` presents its first frame (pair with `Hidden: true`). |
| `OnShow` / `OnHide` | `func()` | Visibility transitions via `Show`/`ShowInactive` or `Hide`. |
| `OnFocus` / `OnBlur` | `func()` | Keyboard focus gained or lost. |
| `OnMove` / `OnResize` | `func()` | Fires after bounds change; updates `StateKey` (300 ms debounce) and repositions child flyouts. |
| `OnMinimize` / `OnRestore` | `func()` | Minimized or restored from minimized. |
| `OnMaximize` / `OnUnmaximize` | `func()` | Maximized or restored from maximized. |
| `OnEnterFullScreen` / `OnLeaveFullScreen` | `func()` | Full-screen transitions. |
| `OnClose` | `func(e *CloseEvent)` | Vetoable via `e.PreventDefault()` **except** when `QuitEvent.SessionEnding == true`. |
| `OnClosed` | `func()` | Fires after native destruction and synchronous `Root.Detach()`. |
| `OnFileDrop` | `func(e *FileDropEvent)` | Fallback when OS files are dropped and no `ui.DropTarget` consumes them (`e.X`, `e.Y` in DIPs). |

## `WindowState` Persistence & `etch.Screen`

### `WindowState` & `WindowStateStore`

```go [etch_window_state.go]
type WindowState struct {
	X           int  `json:"x"`
	Y           int  `json:"y"`
	Width       int  `json:"width"`
	Height      int  `json:"height"`
	Maximized   bool `json:"maximized,omitzero"`
	FullScreen  bool `json:"fullScreen,omitzero"`
	PixelX      int  `json:"pixelX,omitzero"`      // Required for mixed-DPI Windows restore
	PixelY      int  `json:"pixelY,omitzero"`
	PixelWidth  int  `json:"pixelWidth,omitzero"`
	PixelHeight int  `json:"pixelHeight,omitzero"`
}

type WindowStateStore interface {
	LoadWindowStates() (map[string]WindowState, error) // Called once on first keyed window
	SaveWindowStates(states map[string]WindowState) error
}
```

- **Default store:** `window-state.json` under `sys/paths.UserData`.
- **Debounce & capture:** Bounds updates debounce by **300 ms**; while maximized, fullscreen, or minimized, last **normal** bounds are preserved. States flush on window close and again after the event loop stops (before `OnQuit`).
- **Off-screen validation:** Restore verifies at least **`100×50` DIPs** overlap a connected display's `WorkArea` and clamps inside it; otherwise Etch preserves the saved size (clamped to primary display) and centers.
- **Mixed-DPI Windows rule:** Custom `WindowStateStore` implementations must persist `PixelX`/`PixelY`/`PixelWidth`/`PixelHeight`; dropping them causes Etch to center the window on mixed-DPI setups.

### `Display` & `etch.Screen` (`*ScreenModule`)

```go [etch_screen.go]
type Display struct {
	ID          int64
	Label       string
	Bounds      Rectangle   // Full monitor bounds in screen DIPs
	WorkArea    Rectangle   // Excludes menu bar, Dock, and taskbars
	SafeArea    geom.Insets // Unobstructed edge insets in float64 DIPs (zero when none)
	Cutout      geom.RectF  // Hardware display cutout (e.g. MacBook notch) in global top-down DIPs (Empty when none)
	ScaleFactor float64     // Physical pixels per DIP
	Rotation    int         // 0, 90, 180, 270
	Internal    bool
	Primary     bool
}

// Methods on etch.Screen (*ScreenModule, lock-free cached snapshot):
//   Displays() []Display                                     // All monitors, primary first
//   PrimaryDisplay() Display                                 // Monitor with menu bar/taskbar
//   DisplayNearestPoint(p Point) Display                     // Closest monitor to screen DIP point
//   DisplayMatching(r Rectangle) Display                     // Monitor overlapping r by largest area
//   CursorScreenPoint() Point                                // Current pointer in screen DIPs
//   OnDisplaysChanged(fn func()) (off func())                // Monitor topology/resolution changes
//   OnCursorMoved(fn func(Point)) (off func(), err error)    // Opt-in global pointer monitor (macOS, Windows; ErrUnsupported on Wayland)
```

### Active Window Appearance vs. Keyboard Focus

- **`c.Env().Active`** tracks native active appearance; **`c.Env().Focused`** (`Window.IsFocused()`) tracks keyboard focus.
- Focus changes coalesce on the next main-loop turn (`scheduleActive`), so opening a focusable child flyout keeps the parent `Active == true` with zero one-frame dimmed flash.
- `Panel: true` windows and tray-anchored flyouts always report `Active == true`. Newly created windows shown via `Show()` (not `ShowInactive()`) start with `Active == true` on frame 1.

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Hard main-thread, Linux, and shutdown invariants"
+++
1. **Call `etch.App.Run()` on `main()`:** `etch.init()` locks the main goroutine with `runtime.LockOSThread()`. Calling `Run()` from another goroutine violates AppKit/Win32/Wayland main-thread contracts.
2. **Never call `NewWindow` or `needsApp` APIs on `main()` before `App.Run()`:** Calling `NewWindow` on the main goroutine before ready returns an error; calling `etch.Screen.Displays()` or `etch.App.Focus()` on `main()` before `Run()` panics. Register creation in `App.WhenReady(...)`. (Off-main callers to `NewWindow` block until ready or return `ErrLoopStopped`.)
3. **Linux is Wayland-only (`WAYLAND_DISPLAY`):** Never run desktop `etch` tests under `Xvfb` (X11 fails immediately in `App.Run()`). Use headless [UI Testing (`ui/uitest`)](/reference/tooling/uitest).
4. **Never deadlock `RunOnMain`:** Never hold a mutex in a background goroutine while calling `etch.RunOnMain` if the main thread acquires that same mutex. Never block on I/O inside `RunOnMain`, `WhenReady`, `Window.Update`, or `Root.Post`.
5. **Check `e.Reloading` and `e.SessionEnding` in `OnBeforeQuit`:** Always skip unsaved-changes dialogs when `e.Reloading || e.SessionEnding` so `go tool etch dev` reloads and OS shutdowns never hang.
6. **Flush `ui.Task`s in `OnWillQuit` / `OnQuit`, not with `App.Exit`:** `App.Exit(code)` skips all quit hooks and does not wait for canceled `ui.Task` goroutines.
7. **Do not confuse screen DIPs with content DIPs:** `Window.Bounds()` and `Display.Bounds` are screen DIPs (including frame); `ui` layout, `Window.SetInputRegion`, and `FlyoutOptions.Anchor` are content-area DIPs from `(0, 0)`.
8. **No framework panic recovery:** Panics in `WhenReady`, `Window.Update`, `RunOnMain`, `PostOnMain`, and event handlers terminate the process.
::

## Debugging & Verification Hooks

- **Live inspection (`etch ctl`):** Inspect live window metrics, FPS, residency tier, and warnings with `go tool etch ctl status`, capture PNG frames with `go tool etch ctl screenshot --out /tmp/check.png`, and audit layout/idle state via `chain`. See [CTL Reference](/reference/tooling/ctl).
- **Headless verification (`ui/uitest`):** Test `ui.Root` content deterministically without creating OS windows or requiring a Wayland compositor (`uitest.BackendNoop` / `uitest.BackendSoftware`). See [UITest Reference](/reference/tooling/uitest).
- **Runtime diagnostics:** See [Diagnostics Reference](/reference/tooling/diagnostics) for `frequent_root_rebuild` (triggered by excessive `Window.Update`/`Invalidate` calls) and `DevRoot`.
