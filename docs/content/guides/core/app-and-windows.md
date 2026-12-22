+++
title = "Application Lifecycle and Windows"
nav_title = "App and Windows"
description = "Manage the OS main thread event loop, etch.App lifecycle, native windows, runtime properties and events, WindowState persistence, multi-DPI Screen metrics, dispatch rules, and graceful shutdown."
+++

# Application Lifecycle and Windows

Root `etch` (`ekesti.dev/etch`) :badge[Main-Thread Marshaled]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"} owns the native event loop, process lifecycle, `*etch.Window`, child flyouts, display metrics, and main-thread marshaling.

## Main Thread and Event Loop

AppKit, Win32, and Wayland require event loops and native calls on the **OS main thread**.

::callout{type="important" title="Linux display server requirement"}
Linux is **Wayland-only** (`xdg-shell`, requires `WAYLAND_DISPLAY`). Pure X11 or `Xvfb` fails immediately in `App.Run()` (`wayland: connect failed (is WAYLAND_DISPLAY set?)`). Use [`ui/uitest`](../tooling-and-testing/testing-with-uitest.md) for headless CI.
::

`etch.init()` locks the main goroutine via `runtime.LockOSThread()`. `App.Run()` **must** run on `main()` once; **every other `etch` call is goroutine-safe** and marshals transparently over the FIFO `mainLoop` queue:

```lineform
@title "Main-Thread Marshaling"

row gap=2.4 align=center {
  bg: box "Goroutine" sub="worker / ui.Task"
  q: bus "mainLoop FIFO" sub="lock-safe queue" fill=dots
  main: box "App.Run()" sub="OS main thread" fill=solid
  col gap=1.4 align=stretch {
    os: box "Native Toolkit" sub="AppKit · Win32 · WL"
    ui: box "ui.Root" sub="scopes · layout · emit" accent
  }
}

bg::e -> q::w "Post / RunOnMain" style=signal
q::e -> main::w style=signal
main::e -> os::w style=signal
main::e -> ui::w style=signal accent

note q "State.Set wakes scopes directly" side=s
```

### Startup Ordering (`App.WhenReady`)

You cannot create windows or query displays on the main goroutine before `App.Run()` initializes the platform backend:

- Calling `etch.NewWindow` on the main goroutine before the app is ready returns an error (`"called before the application is ready; create windows in App.WhenReady"`).
- Calling methods guarded by `needsApp` (such as `etch.Screen.Displays()` or `etch.App.Focus()`) on the main goroutine before `App.Run()` panics.
- Calling `etch.NewWindow` from a **non-main** goroutine automatically blocks until `App` becomes ready (or returns `etch.ErrLoopStopped` if the loop shuts down first).

Register window creation in `etch.App.WhenReady` (or `etch.App.OnReady`) **before** calling `etch.App.Run()`:

```go [main.go]
package main

import (
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	etch.App.SetName("My App")

	etch.App.WhenReady(func() {
		root := ui.New(func(c *ui.Ctx) {
			ui.Col(c).Size(ui.Fill, ui.Fill).PadAll(24).Body(func() {
				ui.Text(c, "Hello from Etch 1.0").FontSize(20)
			})
		})

		_, err := etch.NewWindow(etch.WindowOptions{
			Title:           "My App",
			Width:           960,
			Height:          640,
			BackgroundColor: "light-dark(#f5f5f7, #1e1e1e)",
			Content:         root.Content(),
		})
		if err != nil {
			log.Printf("create window: %v", err)
			etch.App.Quit()
		}
	})

	if err := etch.App.Run(); err != nil {
		log.Fatal(err)
	}
}
```

### Sentinel Errors

Callers can inspect errors returned by `etch` APIs with `errors.Is`:

::param-field
+++
name = "etch.ErrLoopStopped"
type = 'error'
+++
The main event loop has already stopped.
::

::param-field
+++
name = "etch.ErrUnsupported"
type = 'error'
+++
The requested operation is not supported on the current OS or display server (e.g., `Window.SetIcon` on Wayland).
::

::param-field
+++
name = "etch.ErrWindowClosed"
type = 'error'
+++
The target `*etch.Window` (or its `Parent`) has been closed or destroyed.
::

## `etch.App` (`*etch.Application`)

`etch.App` is the process-wide `*etch.Application`{.ts-type} singleton.

### Identity, Focus, and OS Integration

| Method | Behavior |
| :--- | :--- |
| `SetName(name string)` / `Name() string` | Overrides or returns the app name. Call `SetName` before `Run`. Defaults to bundle metadata name, then executable basename. |
| `SetVersion(v string)` / `Version() string` | Overrides or returns the app version (defaults to packaged bundle version). |
| `IsPackaged() bool` | Reports whether running inside a packaged bundle ([`go tool etch dev`](../tooling-and-testing/live-mode-and-devtools.md) / [`go tool etch build`](../../reference/cli.md)) vs. a standalone executable. |
| `Run() error` | Initializes the backend, watches `SIGINT`/`SIGTERM`, and blocks on the native event loop until quit. |
| `WhenReady(fn func())` | Runs `fn` on the main thread once launch finishes; if already ready, schedules immediately. |
| `IsReady() bool` | Reports whether launch has finished. |
| `Focus()` | Activates the application and brings it to the foreground. |
| `IsActive() bool` | Reports whether this application is currently active/frontmost. |
| `Hide()` / `Show()` / `IsHidden() bool` | Hides or unhides all application windows (macOS). |
| `SetBadge(text string)` / `Badge() string` / `SetBadgeCount(n int)` | Displays a badge string or integer count (`0` clears) on the macOS Dock icon, Windows taskbar buttons (`99+` over 99), or supporting Linux docks. |
| `ShowAboutPanel(opts AboutPanelOptions)` | Shows the standard macOS About panel (`ApplicationName`, `ApplicationVersion`, `Version`, `Copyright`, `Credits`). |
| `Relaunch(args ...string)` | Runs the graceful quit sequence and spawns a fresh process (via `open -n <.app>` on macOS bundles, or `os/exec` elsewhere). Pass `args` to override `os.Args[1:]`. |
| `Quit()` | Initiates the cancelable graceful quit sequence. |
| `Exit(code int)` | Destroys open windows, flushes window state, and calls `os.Exit(code)` immediately without emitting quit or close events. |

### Application Lifecycle Events

All `On*` listeners return `off func()`:

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `OnReady` | `func()` | Fires once when backend launch finishes (before queued `WhenReady` callbacks). |
| `OnWindowCreated` | `func(w *Window)` | Fires for every newly created window and flyout. |
| `OnWindowAllClosed` | `func()` | Fires when the last open window closes. **Without a listener, `App.Quit()` runs automatically.** |
| `OnActivate` | `func(hasVisibleWindows bool)` | App re-activated (e.g. Dock click). Open a window when `!hasVisibleWindows`. |
| `OnDidBecomeActive` / `OnDidResignActive` | `func()` | App gains or loses active/frontmost status. |
| `OnBeforeQuit` | `func(e *QuitEvent)` | Runs before windows close. Call `e.PreventDefault()` to abort (ignored when `e.SessionEnding`). |
| `OnWillQuit` | `func(e *QuitEvent)` | Runs after all windows close, before loop stop. Cancelable unless `e.SessionEnding`. |
| `OnQuitCanceled` | `func()` | Fires when quit is aborted by `OnBeforeQuit`, `Window.OnClose`, or `OnWillQuit`. |
| `OnQuit` | `func()` | Final synchronous hook after loop stops and window states flush. |
| `OnOpenURL` | `func(url string)` | Custom URL-scheme invocations. Register **before `Run()`**. |
| `OnOpenFile` | `func(path string)` | Associated files, Dock drops, or CLI paths. Register **before `Run()`**. |
| `OnNotificationClick` | `func(id string)` | Clicked notification IDs (incl. cold-launch on macOS). Register **before `Run()`**. |
| `OnMemoryWarning` | `func()` | Main-thread low-memory pressure notification to release regenerable caches. |

## Creating and Managing Windows

### `etch.WindowOptions`

`etch.NewWindow(opts WindowOptions) (*Window, error)` creates a native window (zero value: visible, resizable `800×600` centered window titled `App.Name()`).

::param-field{name="Title" type="string" default="App.Name()"}
Window title string.
::
::param-field{name="Width, Height" type="int" default="800, 600"}
Initial size in DIPs.
::
::param-field{name="UseContentSize" type="bool" default="false"}
Interpret `Width`/`Height` as client content area rather than outer frame.
::
::param-field{name="Position" type="*Point" default="nil"}
Top-left screen DIPs (`nil` centers; `&Point{0, 0}` places at origin).
::
::param-field{name="MinWidth, MinHeight" type="int" default="0"}
Minimum resize bounds in DIPs (`0` = unconstrained).
::
::param-field{name="MaxWidth, MaxHeight" type="int" default="0"}
Maximum resize bounds in DIPs (`0` = unconstrained).
::
::param-field{name="Hidden" type="bool" default="false"}
Creates hidden; pair with `OnReadyToShow` + `Show()` to avoid first-frame flash.
::
::param-field{name="Content" type="Content" default="nil"}
Retained UI attachment from `root.Content()`.
::
::param-field{name="Frameless" type="bool" default="false"}
Removes OS title bar and window frame.
::
::param-field{name="TitleBarStyle" type="TitleBarStyle" default="TitleBarDefault"}
`"default"`, `"hidden"`, or `"hiddenInset"` (macOS inset traffic lights).
::
::param-field{name="TrafficLightPosition" type="*Point" default="nil"}
Close-button offset from top-left for hidden title bars (macOS).
::
::param-field{name="TitleBarHeight" type="int" default="0"}
Hidden title bar strip height (`0` = 32 DIP on Windows, desktop header height on Linux).
::
::param-field{name="HideWindowButtons" type="bool" default="false"}
Hides OS buttons on a hidden title bar while keeping shadow, corners, and resize edges.
::
::param-field{name="BackgroundColor" type="string"}
Pre-first-frame fill: hex (`"#1e1e1e"`), `rgb(...)`, or `"light-dark(#light, #dark)"` (ignored if `Transparent`).
::
::param-field{name="Transparent" type="bool" default="false"}
Transparent surface revealing desktop or vibrancy behind alpha pixels.
::
::param-field{name="Vibrancy" type="Vibrancy" default="VibrancyNone"}
OS backdrop material (macOS, Win 11 22H2+): `Window`, `Content`, `Sidebar`, `Header`, `Titlebar`, `Menu`, `Popover`, `HUD`, `Sheet`, `Glass`, `GlassClear`.
::
::param-field{name="VibrancyTint" type="string"}
CSS color or `light-dark(...)` tint for macOS 26 Liquid Glass (ignored elsewhere).
::
::param-field{name="CornerRadius" type="int" default="0"}
Corner radius in DIPs (macOS frameless/titled; Win 11 system corners; Win 10 transparent frameless clip).
::
::param-field{name="Opacity" type="*float64" default="1.0"}
Window alpha clamped to `[0, 1]`.
::
::param-field{name="DisableResize / Move / Minimize / Maximize / Close / FullScreen / Shadow" type="bool" default="false"}
Opt-out flags for default window capabilities.
::
::param-field{name="AlwaysOnTop / FullScreen / Maximized / SkipTaskbar" type="bool" default="false"}
Initial window z-band, screen mode, and taskbar visibility flags.
::
::param-field{name="AutoHideMenuBar" type="bool" default="false"}
Hides menu bar until :kbd[Alt] / :kbd[F10] (Windows, Linux); accelerators stay active.
::
::param-field{name="ConsumeActivationClick" type="bool" default="false"}
Eats the click that focuses an inactive window (macOS, Windows).
::
::param-field{name="IgnoreMouseEvents" type="bool" default="false"}
Click-through overlay mode from creation (no race window).
::
::param-field{name="Parent" type="*Window" default="nil"}
Child window ordered above `Parent` (closes with it). May be a flyout.
::
::param-field{name="Modal" type="bool" default="false"}
Modal to `Parent` (native sheet on macOS; keeps parent flyout open).
::
::param-field{name="Panel" type="bool" default="false"}
Launcher/Spotlight panel: floats over all Spaces, skips Dock/taskbar, takes keyboard without app activation on macOS.
::
::param-field{name="StateKey" type="string"}
Persists and restores normal bounds, `Maximized`, and `FullScreen` under this key.
::

::callout
+++
type = "note"
title = "Hidden-window first frame and settleShow"
+++
When `NewWindow` is called with `Content` and `Hidden: false`, Etch defers showing the window until the next turn of the main loop (`settleShow`). This guarantees that the caller receives the `*etch.Window` pointer before the first UI frame runs, avoiding nil-pointer races when your root builder closure captures `win`. If you instead set `Hidden: true`, the window still renders its first frame off-screen and fires `OnReadyToShow` so you can call `win.Show()` with zero blank flash.
::

### Multi-Window Registry and Child Windows

```go [windows.go]
all := etch.Windows()           // All open windows & flyouts in creation order
focused := etch.FocusedWindow() // Currently keyboard-focused *Window, or nil
win := etch.WindowByID(id)      // Lookup by w.ID()
```

Child windows created with `Parent: mainWin` automatically close when `mainWin` closes. Etch defers checking `App.OnWindowAllClosed` until the parent and all of its children have finished destroying, preventing spurious premature shutdowns.

## Runtime Window Properties (`window_props.go`)

Once created, every `*etch.Window`{.ts-type} exposes thread-safe getters and setters (all forwarded to the main thread as needed):

| Category | Methods |
| :--- | :--- |
| **Lifecycle and Visibility** | `ID() int`, `Parent() *Window`, `IsDestroyed() bool`, `IsPanel() bool`, `IsFlyout() bool`, `Show()`, `ShowInactive()`, `Hide()`, `IsVisible() bool`, `Close()`, `Destroy()`, `NativeHandle() uintptr` |
| **Focus and State** | `Focus()`, `Blur()`, `IsFocused() bool`, `Minimize()`, `Restore()`, `IsMinimized() bool`, `Maximize()`, `Unmaximize()`, `ToggleMaximize()`, `IsMaximized() bool`, `SetFullScreen(bool)`, `ToggleFullScreen()`, `IsFullScreen() bool` |
| **Geometry** | `Bounds() Rectangle`, `SetBounds(Rectangle)`, `ContentBounds() Rectangle`, `SetContentBounds(Rectangle)`, `Size() (w, h int)`, `SetSize(w, h int)`, `ContentSize() (w, h int)`, `SetContentSize(w, h int)`, `Position() (x, y int)`, `SetPosition(x, y int)`, `Center()`, `SetMinimumSize(w, h int)`, `SetMaximumSize(w, h int)`, `CornerRadius() float64` |
| **Capabilities** | `SetResizable(bool)` / `IsResizable() bool`, `SetMovable(bool)` / `IsMovable() bool`, `SetMinimizable(bool)` / `IsMinimizable() bool`, `SetMaximizable(bool)` / `IsMaximizable() bool`, `SetClosable(bool)` / `IsClosable() bool`, `SetAlwaysOnTop(bool)` / `IsAlwaysOnTop() bool`, `SetSkipTaskbar(bool)`, `SetVisibleOnAllWorkspaces(bool)`, `SetAutoHideMenuBar(bool)` |
| **Title and Document** | `SetTitle(string)` / `Title() string`, `SetRepresentedFile(path string)` / `RepresentedFile() string` (macOS titlebar proxy icon and Command-click path menu), `SetDocumentEdited(bool)` / `IsDocumentEdited() bool` (macOS close-button dot; `"*"` title prefix on Windows/Linux), `SetIcon(png []byte) error` (Windows only; `ErrUnsupported` on Linux/Wayland; no-op on macOS) |
| **Appearance and Chrome** | `SetBackgroundColor(string) error`, `SetOpacity(float64)` / `Opacity() float64`, `SetHasShadow(bool)` / `HasShadow() bool`, `SetVibrancy(Vibrancy)`, `SetVibrancyTint(string) error`, `SetWindowButtonsTheme(WindowButtonsTheme)` (`ButtonsThemeSystem`, `ButtonsThemeLight`, `ButtonsThemeDark` for Windows/Linux hidden title bars), `SetContentProtection(bool)` (excludes window from screen capture) |
| **Input Pass-Through** | `SetIgnoreMouseEvents(bool)` / `IgnoresMouseEvents() bool`, `SetInputRegion(rects []Rectangle)` (limits interactive hit-testing to specific content-relative DIP rects; `nil` restores full window, empty slice passes all clicks through) |
| **Attention and Progress** | `SetProgressBar(ProgressBar{State, Value})` (`ProgressNone`, `ProgressNormal`, `ProgressIndeterminate`, `ProgressPaused`, `ProgressError`), `FlashFrame(bool)` (taskbar flash on Windows, urgent hint on Linux, Dock bounce on macOS) |
| **Content and Screenshots** | `Invalidate()`, `Update(fn func())`, `Capture() ([]byte, error)` (renders UI content to PNG bytes) |

::callout
+++
type = "note"
title = "Window.Title() and SetDocumentEdited"
+++
On Windows and Linux, `SetDocumentEdited(true)` prepends `"*"` to the OS title bar string, while `Window.Title()` continues returning the clean underlying title without the asterisk.
::

## Window Events (`window_events.go`)

Every listener returns an `off func()`{.ts-type} unsubscribe function.

| Event | Callback | Details |
| :--- | :--- | :--- |
| `OnClose` | `func(e *CloseEvent)` | Fires before closing (user click, `Window.Close()`, or `App.Quit()`). Call `e.PreventDefault()` to veto closing—**except** during OS session shutdown (`QuitEvent.SessionEnding`), when the veto is ignored. |
| `OnClosed` | `func()` | Fires after native destruction and content detachment. |
| `OnReadyToShow` | `func()` | Fires once after `Content` presents its first frame. Pair with `Hidden: true` to show cleanly without flicker. |
| `OnShow` / `OnHide` | `func()` | Fires when visibility transitions via `Show`/`ShowInactive` or `Hide`. |
| `OnFocus` / `OnBlur` | `func()` | Fires when keyboard focus enters or leaves the window. |
| `OnResize` / `OnMove` | `func()` | Fires after bounds change. Automatically triggers debounced `StateKey` capture and re-places child flyouts. |
| `OnMaximize` / `OnUnmaximize` | `func()` | Fires on maximize transitions. |
| `OnMinimize` / `OnRestore` | `func()` | Fires when minimized or restored from minimized. |
| `OnEnterFullScreen` / `OnLeaveFullScreen` | `func()` | Fires on full-screen transitions. |
| `OnFileDrop` | `func(e *FileDropEvent)` | Fallback when OS files are dropped on the window and no `ui` drop target consumes them (`e.Paths`, `e.X`, `e.Y` in DIPs). |

## Persisting Window State (`WindowState` and `StateKey`)

Setting `WindowOptions.StateKey` (e.g., `StateKey: "main"`) makes Etch remember and restore a window's normal bounds, `Maximized`, and `FullScreen` flags across launches.

### How It Works

1. **Storage:** By default, states are stored in `window-state.json` inside the app's user-data directory (`sys/paths.UserData`). You can plug in your own database or settings backend with `etch.App.SetWindowStateStore(store)` before the first keyed window is created.
2. **Capture:** Bounds changes are debounced by **300 ms** so intermediate frames during drag-resizing or maximize/fullscreen transitions aren't saved. While maximized, fullscreen, or minimized, the window preserves its last **normal** bounds.
3. **Multi-DPI Fidelity:** `WindowState` stores both logical DIPs (`X`, `Y`, `Width`, `Height`) and Windows physical pixels (`PixelX`, `PixelY`, `PixelWidth`, `PixelHeight`). Keep all fields intact in custom `WindowStateStore` implementations—on mixed-DPI Windows setups, losing pixel fields causes Etch to fall back to centering the window.
4. **Disconnected Displays:** On restore, Etch validates that at least `100×50` DIPs of the saved rectangle overlap a connected display's `WorkArea` and clamps it inside that work area. If the old monitor is disconnected, Etch preserves the saved size (clamped to the primary display) and centers the window.
5. **Resetting State:** Call `etch.App.ClearWindowStates()` (safe from any goroutine, even inside `OnBeforeQuit` or `OnQuit`) to wipe saved states and suppress further captures for the rest of the run.

```go [state_store.go]
type MemoryStore struct {
	data map[string]etch.WindowState
}

func (s *MemoryStore) LoadWindowStates() (map[string]etch.WindowState, error) {
	return s.data, nil
}

func (s *MemoryStore) SaveWindowStates(states map[string]etch.WindowState) error {
	s.data = states
	return nil
}
```

::callout
+++
type = "note"
title = "Saved state priority"
+++
When a saved state exists for `StateKey`, it overrides `Position`, `Width`, `Height`, `UseContentSize`, `Maximized`, and `FullScreen` from `WindowOptions`.
::

## Screen Metrics and DPI (`etch.Screen`)

`etch.Screen` (`*etch.ScreenModule`{.ts-type}) provides a cached, lock-free snapshot of connected monitors that invalidates automatically on display topology or resolution changes. All coordinates and dimensions in `etch.Display` are in **DIPs** (device-independent pixels), with the primary display's top-left corner at `(0, 0)`.

```go [display.go]
type Display struct {
	ID          int64
	Label       string
	Bounds      Rectangle // Full monitor bounds in screen DIPs
	WorkArea    Rectangle // Excludes macOS menu bar/Dock and Windows/Linux taskbars
	ScaleFactor float64   // Physical pixels per DIP (e.g. 1.0, 1.5, 2.0)
	Rotation    int       // Degrees (0, 90, 180, 270)
	Internal    bool      // Built-in panel (laptop screen)
	Primary     bool
}
```

### Query Methods

- `etch.Screen.Displays() []Display` — All connected displays, primary first.
- `etch.Screen.PrimaryDisplay() Display` — The primary display.
- `etch.Screen.CursorScreenPoint() Point` — Current pointer position in screen DIPs.
- `etch.Screen.DisplayNearestPoint(p Point) Display` — Closest monitor to `p`.
- `etch.Screen.DisplayMatching(r Rectangle) Display` — Monitor overlapping `r` by the largest area.
- `etch.Screen.OnDisplaysChanged(fn func()) (off func())` — Fires when monitors are plugged/unplugged, rearranged, or scaled.

When a window moves between displays with different DPI scales or refresh rates, Etch automatically pushes updated `Scale`, `WideGamut`, and `RefreshPeriod` values into the window's `ui.Ctx.Env()`.

## Active Window Appearance (`active.go`)

Etch distinguishes between **keyboard focus** (`c.Env().Focused` / `Window.IsFocused()`) and **active window appearance** (`c.Env().Active`), matching native desktop conventions:

- **Focused vs. Active:** When a window opens an OS-backed child flyout (such as a popover or dropdown menu), the flyout takes keyboard focus and the parent blurs—yet the parent should **still draw as active** (keeping accent colors and vibrant materials instead of dimming to backdrop gray).
- **Transient Blur Suppression:** Focus transitions are coalesced on the next main-loop turn (`scheduleActive`), so moving focus from a window to its flyout never produces a one-frame inactive flash.
- **Panels and Unparented Flyouts:** Windows created with `Panel: true` or tray-anchored flyouts always report `Active == true`.
- **First Frame:** A newly created window that has not yet been focused (and was not shown via `ShowInactive`) defaults to `Active == true` so its very first frame paints in the active state.

Read `c.Env().Active` in your UI when styling accent fills, selection highlights, or title bar text; read `c.Env().Focused` when you specifically need to know whether keyboard input targets that surface.

## Main-Thread Dispatch Rules (`RunOnMain`, `Update`, `Invalidate`)

Etch has **no `ui.Dispatch` function**—choose the dispatch primitive below based on whether you are mutating reactive `ui.State`, running UI-thread-only `ui.Root`/`ui.Ref` calls, or touching native OS handles:

| API | Execution | Triggers UI Rebuild? | When to Use |
| :--- | :--- | :--- | :--- |
| `state.Set(v)` / `Touch()` (`*ui.State[T]`) | **Thread-safe** from any goroutine | Fine-grained (subscribed `Scope`s only) | **Preferred** for UI state: marks only dependent [`ui.Scope`](./roots-scopes-and-state.md)s dirty without rebuilding the whole window tree. |
| `root.Post(fn)` (`*ui.Root`) | Asynchronous on the UI thread (wakes surface) | **No** (zero root rebuild unless `fn` mutates reactive state) | Marshaling UI-thread-only queries (`ref.Bounds()`, `root.SyncTextInput()`) or batching UI-thread work without forcing a root rebuild. (`ref.Focus`, `Blur`, `ScrollIntoView`, and `RequestDraw` are directly goroutine-safe.) |
| `win.Update(fn)` (`*etch.Window`) | Asynchronous (`postMain`), runs `fn` then calls `win.Invalidate()` | **Yes — forces root scope rebuild** (`onHostChanged`, coalesced) | Mutating plain non-reactive Go structs shared with your UI root from a background goroutine. |
| `win.Invalidate()` (`*etch.Window`) | Thread-safe, atomic-coalesced dirty mark (`DirtyTree`) | **Yes — forces root scope rebuild** (`onHostChanged`, coalesced) | Requesting a root redraw after external non-reactive state changed. Multiple calls before the next frame coalesce into a single frame. |
| `etch.PostOnMain(fn)` | Asynchronous on main thread (non-blocking; returns `false` after quit) | **No** | Scheduling main-thread work from background goroutines or shutdown paths without blocking the caller. |
| `etch.RunOnMain(fn)` | Synchronous on main thread (immediate if already on main thread; dropped after quit) | **No** | Calling native OS handles (`Window.NativeHandle()`) or synchronously reading main-thread state. |

::callout
+++
type = "warning"
title = "Do not deadlock with RunOnMain"
+++
Never hold a mutex in a background goroutine while calling `etch.RunOnMain` if the main thread might try to lock that same mutex. Similarly, never perform blocking I/O or network calls inside `RunOnMain`, `root.Post`, `win.Update`, or `WhenReady` callbacks—run blocking work in a goroutine (or `ui.Task`) and push results back via `ui.State.Set` or `root.Post`.
::

::callout
+++
type = "tip"
title = "Contrast win.Update(fn) vs. root.Post(fn)"
+++
`win.Update(fn)` always follows `fn` with `win.Invalidate()`, marking the entire root scope dirty (`onHostChanged`). `root.Post(fn)` runs `fn` on the UI thread with **zero root rebuild**—only scopes subscribed to any `ui.State` mutated inside `fn` rebuild.
::

## Fit-to-Content Windows (`FitContent`)

Regular windows (`NewWindow`) are sized by the user or `WindowOptions`. OS-backed **flyout** windows (`NewFlyout`) additionally support `FlyoutOptions.FitContent: true`, where the retained `ui.Root` measures its own max-content width (bounded by `MinWidth`/`MaxWidth` and the display's `WorkArea`) and resizes the native flyout automatically—including laying out hidden flyouts right before `Show()` so they open at the exact right dimensions. See [Flyouts and Portals](./flyouts-and-portals.md) for the complete `FitContent` lifecycle.

## Graceful Shutdown and macOS Dock Reopen

### The Quit Sequence

A graceful quit is triggered by `etch.App.Quit()`, `SIGINT`/`SIGTERM` (a **second** signal exits immediately), the OS application menu Quit action, or closing the last window when no `OnWindowAllClosed` listener is registered:

```lineform
@title "Graceful Quit Sequence"

@style veto {
  style=dashed
  color=red
}

col gap=2.4 align=center {
  row gap=1.8 align=center {
    q: chip "Quit" fill=solid
    bq: diamond "OnBeforeQuit?" detail="Cancelable via e.PreventDefault() unless SessionEnding"
    cl: diamond "Window.OnClose?" detail="Each open window may veto unless SessionEnding"
    sv: box "Save State" sub="WindowState" detail="Flushes debounced WindowStateStore entries"
    wq: diamond "OnWillQuit?" detail="Final veto gate after all windows close"
    done: chip "Stop · OnQuit" accent detail="Flushes clipboard and exits native event loop"
  }
  cancel: box "OnQuitCanceled" sub="reset isQuitting flag" fill=hatch color=red
}

q -> bq style=signal
bq::e -> cl::w style=signal
cl::e -> sv::w style=signal
sv::e -> wq::w style=signal
wq::e -> done style=signal accent

bq::s --> cancel::w "Prevent" use=veto
cl::s --> cancel::n "Prevent" use=veto
wq::s --> cancel::e "Prevent" use=veto
```

- **OS Session Shutdown (`e.SessionEnding == true`):** On Windows (`WM_ENDSESSION`) and macOS (`applicationWillTerminate:`), the OS is logging out or shutting down. Etch fires `OnBeforeQuit`, each window's `OnClose`, `OnWillQuit`, and `OnQuit` with `e.SessionEnding = true`. Calling `e.PreventDefault()` is **ignored**, and all cleanup must complete **synchronously** without opening dialogs or waiting on goroutines. On Linux, logout/shutdown delivers `SIGTERM`, which runs the normal cancelable quit flow.
- **Dev Live Reload (`e.Reloading == true`):** When `go tool etch dev` reloads your app, `QuitEvent.Reloading` is `true`. Check `if !e.Reloading` before prompting the user with an "Unsaved changes?" dialog so hot reload swaps cleanly without blocking.
- **Event Loop Stop Grace:** Once the quit sequence succeeds, Etch stops the native event loop with a 3-second grace timer so a stuck native loop cannot leave a zombie background process behind.

### Teardown and Shutdown Contract

Understanding what runs synchronously versus asynchronously during teardown prevents data loss and leaked resources:

- **`Window.Destroy()` and `Root.Detach()`:** Closing or destroying a window synchronously invokes `Root.Detach()`, which unmounts the entire retained tree, runs [`ui.Use`](./roots-scopes-and-state.md#retaining-values-and-unmount-cleanup-uiuse) disposers (`Dispose()` / `Close() error`) in **LIFO (reverse creation) order**, stops all root timers, releases L1 channels and shader assets, and **cancels** all [`ui.Task`](./roots-scopes-and-state.md#scope-bound-background-work-uitask) contexts without blocking the UI thread.
- **`App.Exit(code)`:** Destroys open windows (running `Root.Detach()`), saves `WindowStateStore`, and calls `os.Exit(code)` immediately. It **skips** `OnBeforeQuit`, `Window.OnClose`, `OnWillQuit`, and `OnQuit`, and it does **not** wait for canceled `ui.Task` goroutines to finish exiting.
- **Flushing background `ui.Task` work cleanly:** If background tasks must finish writing to disk or closing network connections before process exit, wait for them with a bounded timeout inside `App.OnWillQuit` or `App.OnQuit`:

```go [shutdown.go]
etch.App.OnQuit(func() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := root.WaitTasks(ctx); err != nil {
		log.Printf("shutdown flush timed out (%d tasks still active): %v", root.ActiveTasks(), err)
	}
})
```

### Panic Boundaries

Etch does **not** wrap UI builders, event handlers, `Window.Update`, `Root.Post`, `App.WhenReady`, `ui.Task` goroutines, or `OnRelease` hooks in `recover()`. An unrecovered panic anywhere in application callbacks terminates the process with a standard Go stack trace. The only two framework-level panic recovery boundaries in Etch 1.0 are `sys/transfer.Lazy` data providers (converted into `transfer.ErrProviderPanic`) and `Node.Selectable`'s default clipboard write. If a background worker or plugin callback can panic, guard it explicitly with `defer recover()`.

### macOS Dock Reopen Pattern

On macOS, users expect closing the last document window to keep the application alive in the Dock, and clicking the Dock icon to reopen a window. On Windows and Linux, closing the last window normally quits the app:

```go [lifecycle.go]
package main

import (
	"runtime"

	"ekesti.dev/etch"
)

func setupLifecycle(openMainWindow func()) {
	etch.App.OnWindowAllClosed(func() {
		if runtime.GOOS != "darwin" {
			etch.App.Quit()
		}
	})

	etch.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			openMainWindow()
		}
	})

	etch.App.OnBeforeQuit(func(e *etch.QuitEvent) {
		if e.SessionEnding || e.Reloading {
			return // Never block OS shutdown or `go tool etch dev` hot reload
		}
		if hasUnsavedWork() && !confirmDiscard() {
			e.PreventDefault()
		}
	})
}
```

## Common Pitfalls

1. **Calling `NewWindow` before `App.Run()`:** Always create initial windows inside `App.WhenReady(...)` rather than before `App.Run()`.
2. **Forgetting `OnWindowAllClosed` on macOS:** Without an `OnWindowAllClosed` listener, closing the last window quits the app on all platforms, including macOS.
3. **Blocking hot reload in `OnBeforeQuit`:** If you show a confirmation dialog in `OnBeforeQuit`, check `e.Reloading` and `e.SessionEnding` first so neither `go tool etch dev` nor OS shutdown hangs.
4. **Assuming `Window.Bounds()` equals `ui.Ctx` coordinates:** `Window.Bounds()` and `Screen` rectangles are in screen DIPs (including window frame); `ui` layout and `Window.SetInputRegion` use **content-area DIPs** starting at `(0, 0)`.
5. **Dropping `Pixel*` fields in a custom `WindowStateStore`:** Always serialize all fields of `etch.WindowState` so multi-monitor mixed-DPI restore works on Windows.
