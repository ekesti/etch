+++
title = "Application Lifecycle and Windows"
nav_title = "App and Windows"
description = "Understand the OS main-thread event loop, WhenReady and settleShow startup, multi-window ownership, WindowState persistence, Active vs Focused appearance, dispatch mental models, and graceful shutdown."
+++

# Application Lifecycle and Windows

Root `etch` (`ekesti.dev/etch`) :badge[Main-Thread Marshaled]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"} owns the native event loop, process lifecycle (`etch.App`), `*etch.Window`, child flyouts, display topology (`etch.Screen`), and main-thread marshaling.

For the exhaustive symbol surface—all 38 `etch.App` methods, sentinel errors, all 41 `WindowOptions` fields, all 98 `*etch.Window` methods and events, `WindowState`, and `etch.Screen`—see the [App and Windows API Reference](/reference/core/app-and-windows).

## Main Thread and Event Loop

AppKit, Win32, and Wayland require event loops and native window calls on the **OS main thread**.

::callout
+++
type = "important"
title = "Linux display server requirement"
+++
Linux is **Wayland-only** (`xdg-shell`, requires `WAYLAND_DISPLAY`). Pure X11 or `Xvfb` fails immediately in `App.Run()` (`wayland: connect failed (is WAYLAND_DISPLAY set?)`). Use headless [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) for CI tests.
::

`etch.init()` locks the main goroutine via `runtime.LockOSThread()`. Call `etch.App.Run()` once from `main()`; **every other `etch` call is goroutine-safe** and marshals transparently over the FIFO `mainLoop` queue:

```lineform
@title "Main-Thread Marshaling"

row gap=2.4 align=center {
  bg: box "Worker / ui.Task" sub="any goroutine" fill=solid
  col gap=1.6 align=stretch {
    os_g: group "OS Main-Thread Queue" badge="FIFO" dir=lr gap=1.5 align=center {
      q: bus "mainLoop FIFO" sub="lock-safe queue" fill=dots
      main: box "App.Run()" sub="OS main thread" fill=solid
      os: box "Native Toolkit" sub="AppKit · Win32 · WL"
    }
    ui_g: group "Reactive UI Path" badge="SCOPES" dir=lr gap=2.0 align=center {
      st: box "State.Set / Update" sub="wakes scopes directly" fill=dots
      ui: box "ui.Root" sub="scopes · layout · emit" accent
    }
  }
}

bg#e -> os_g.q#w "Post / RunOnMain" style=signal
bg#e -> ui_g.st#w "reactive" style=signal accent
os_g.q#e -> os_g.main#w style=signal
os_g.main#e -> os_g.os#w style=signal
os_g.main#s -> ui_g.ui#n "Root.Post / Update" style=signal
ui_g.st#e -> ui_g.ui#w "dirty scope" style=signal accent
```

### Startup Ordering (`WhenReady` and `settleShow`)

Native windows and display queries require an initialized platform driver:

- Calling `etch.NewWindow` on the main goroutine before `App.Run()` finishes launching returns an error (`"called before the application is ready"`).
- Calling `needsApp`-guarded queries (such as `etch.Screen.Displays()` or `etch.App.Focus()`) on the main goroutine before `App.Run()` panics.
- Calling `etch.NewWindow` from a **non-main** goroutine blocks until ready (or returns `etch.ErrLoopStopped` if the loop stops first).

Register initial window creation inside `etch.App.WhenReady` before calling `etch.App.Run()`. When `NewWindow` receives valid `Content` with `Hidden: false`, Etch defers showing the window until the next turn of the main loop (`settleShow`) so the caller receives `*etch.Window` before frame 1 executes—eliminating nil-pointer races if your root builder closure captures `win`. Setting `Hidden: true` still draws frame 1 off-screen and fires `OnReadyToShow` so you can call `win.Show()` with zero blank flash.

```lineform
@title "Startup Ordering & settleShow First-Frame Flow"

row gap=2.2 align=center {
  boot_col: group "Startup (Main Thread)" gap=1.2 {
    boot: chip "etch.init()" sub="LockOSThread" fill=solid
    reg: box "App.WhenReady" sub="register before Run"
    run: box "App.Run()" sub="boots OS driver" accent
  }
  col gap=1.4 align=stretch {
    vis_g: group "Hidden: false (Default)" badge="SETTLESHOW" dir=lr gap=1.4 align=center {
      vis: box "NewWindow" sub="returns *Window"
      settle: box "settleShow" sub="next main-loop turn" accent
      f1: box "Frame 1 + Show" sub="win ptr already valid" fill=dots
    }
    hid_g: group "Hidden: true (Off-Screen)" badge="EXPLICIT" dir=lr gap=1.4 align=center {
      hid: box "NewWindow" sub="renders off-screen"
      rdy: box "OnReadyToShow" sub="first frame presented"
      shw: box "win.Show()" sub="zero blank flash" fill=dots
    }
  }
}

boot_col.boot#s -> boot_col.reg#n style=signal
boot_col.reg#s -> boot_col.run#n style=signal
boot_col.run#e -> [vis_g.vis#w, hid_g.hid#w] style=signal
vis_g.vis#e -> vis_g.settle#w style=signal accent
vis_g.settle#e -> vis_g.f1#w style=signal accent
hid_g.hid#e -> hid_g.rdy#w style=signal
hid_g.rdy#e -> hid_g.shw#w style=signal
```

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
			ui.Col(c).Fill().PadAll(24).Body(func() {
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

Match runtime errors from `NewWindow`, `NewFlyout`, and window setters against `etch.ErrLoopStopped`, `etch.ErrUnsupported`, and `etch.ErrWindowClosed` with `errors.Is` (see [App and Windows API Reference](/reference/core/app-and-windows)).

## Multi-Window Ownership and Child Windows

Etch tracks every open window and flyout in creation order (`etch.Windows()`, `etch.WindowByID(id)`, `etch.FocusedWindow()`). Setting `WindowOptions.Parent` creates a child window that stays ordered above its parent (including across macOS Spaces and full-screen transitions) and closes automatically when the parent closes. Adding `Modal: true` blocks input to `Parent` (presenting as a native macOS sheet unless `Parent` is a flyout, which stays open until the modal closes).

During parent teardown, Etch destroys child windows first and defers checking `App.OnWindowAllClosed` until the entire hierarchy has finished closing, preventing spurious premature shutdowns:

```lineform
@title "Multi-Window Registry & Child Window Teardown"

col gap=1.5 align=center {
  reg: store "Window Registry" sub="Windows() · WindowByID · FocusedWindow" fill=dots
  row gap=2.0 align=start {
    tree: group "Parent Ownership" badge="CASCADE" {
      col gap=1.0 align=stretch {
        main: box "Parent Window" fill=solid
        child: box "Child / Modal Sheet" sub="Parent: main"
        fly: box "Child OS Flyout" sub="Parent: main"
      }
    }
    gate: group "Deferred Close Gate" badge="SHUTDOWN" {
      col gap=1.0 align=stretch {
        cls: box "parent.Close()" sub="destroys children first"
        chk: diamond "Open Count\n== 0?"
        all: box "OnWindowAllClosed" sub="no listener -> Quit" accent
      }
    }
  }
}

reg#s -> tree.main#n style=dashed
tree.main#s -> tree.child#n -> tree.fly#n style=signal
tree.main#e -> gate.cls#w "close" style=signal
gate.cls#s -> gate.chk#n -> gate.all#n "yes" style=signal accent
```

Regular windows (`NewWindow`) also support `Panel: true` for Spotlight/launcher overlays that float over all Spaces and full-screen apps without activating the app on macOS, `TitleBarStyle: TitleBarHidden` / `TitleBarHiddenInset` for custom title bars (inset your content using `c.Env().TitleBar`), and `Vibrancy` / `SetInputRegion`. See [App and Windows API Reference](/reference/core/app-and-windows) for every option, property, and event.

## Persisting Window State (`StateKey`)

Setting `WindowOptions.StateKey` (for example, `StateKey: "main"`) remembers and restores normal bounds, `Maximized`, and `FullScreen` across launches and `go tool etch dev` reloads:

```lineform
@title "Persisting Window State (StateKey)"

col gap=1.5 align=center {
  cap: group "Capture Path" badge="DEBOUNCED" dir=lr gap=1.1 {
    mv: box "OnMove / OnResize" sub="normal bounds only"
    deb: box "300ms Debounce" sub="coalesces drag frames" fill=dots
    st: store "WindowStateStore" sub="DIP + PixelX/Y/W/H" accent
  }
  rst: group "Restore Path" badge="NEXT LAUNCH" dir=lr gap=1.1 {
    nw: box "NewWindow\n(StateKey)" sub="overrides opts"
    chk: diamond "≥100×50 DIP\nin WorkArea?"
    col gap=0.9 align=stretch {
      clm: box "Clamp WorkArea" sub="restore bounds" fill=solid
      ctr: box "Keep Size & Center" sub="primary display" fill=hatch
    }
  }
}

cap.mv#e -> cap.deb#w -> cap.st#w style=signal
cap.st#s -> rst.nw#n "window-state.json" style=dashed
rst.nw#e -> rst.chk#w style=signal
rst.chk#e -> rst.clm#w "yes" style=signal accent
rst.chk#s -> rst.ctr#w "no (unplugged)" style=dashed
```

1. **Storage:** Defaults to `window-state.json` under `sys/paths.UserData`. Call `etch.App.SetWindowStateStore(store)` before creating the first keyed window to plug in your own database or settings file.
2. **Capture:** Bounds changes debounce by **300 ms** so intermediate drag-resize frames are not written. While maximized, fullscreen, or minimized, Etch preserves the window's last **normal** bounds.
3. **Multi-DPI Windows fidelity:** `etch.WindowState` stores both logical DIPs (`X`, `Y`, `Width`, `Height`) and Windows physical pixels (`PixelX`, `PixelY`, `PixelWidth`, `PixelHeight`). Custom `WindowStateStore` implementations **must** persist all fields—dropping the `Pixel*` fields causes Windows mixed-DPI restores to fall back to centering.
4. **Disconnected monitors:** Restore validates that at least `100×50` DIPs overlap a connected display's `WorkArea` and clamps inside it; otherwise Etch preserves the saved size (clamped to the primary display) and centers.
5. **Resetting settings:** Call `etch.App.ClearWindowStates()` from any goroutine (even inside quit listeners) to wipe saved states and suppress further saves for the rest of the run. When a saved state exists for `StateKey`, it overrides `Position`, `Width`, `Height`, `UseContentSize`, `Maximized`, and `FullScreen`.

When a window moves across monitors with different DPI scales or refresh rates, `etch.Screen` automatically pushes updated `Scale`, `WideGamut`, and `RefreshPeriod` values into `c.Env()`.

## Active Appearance vs. Keyboard Focus

Etch separates **active window appearance** (`c.Env().Active`) from **keyboard focus** (`c.Env().Focused` / `Window.IsFocused()`):

```lineform
@title "Active Appearance (Env.Active) vs Keyboard Focus (Env.Focused)"

col gap=1.5 align=center {
  row gap=2.0 align=stretch {
    par: group "Parent Window" badge="MAIN" {
      col gap=1.0 align=stretch {
        p_act: box "Env.Active = true" sub="keeps accent & vibrancy" accent
        p_foc: box "Env.Focused = false" sub="blurred by flyout"
      }
    }
    fly: group "Child OS Flyout" badge="FOCUSABLE" {
      col gap=1.0 align=stretch {
        f_act: box "Env.Active = true" sub="active surface chrome" accent
        f_foc: box "Env.Focused = true" sub="receives key input" fill=solid
      }
    }
  }
  coal: box "scheduleActive (Next Main-Loop Turn)" sub="coalesces transient blur — zero 1-frame dim flash" fill=dots
}

par.p_foc#e -> fly.f_foc#w "opens flyout" style=signal
par.p_act#s -> coal#n style=dashed
fly.f_act#s -> coal#n style=dashed
```

- **Why both exist:** Opening a focusable child flyout (menu or popover) moves keyboard focus to the flyout and blurs the parent, yet the parent should stay visually active instead of dimming to inactive gray.
- **Zero flicker:** Focus transitions coalesce on the next main-loop turn (`scheduleActive`), suppressing one-frame inactive flashes during focus handoffs.
- **Panels and frame 1:** `Panel: true` windows and tray-anchored flyouts always report `Active == true`, and newly shown windows start `Active == true` on frame 1 (unless shown via `ShowInactive()`).
- **Rule of thumb:** Style accent fills, selection highlights, and title-bar text with `c.Env().Active`; check `c.Env().Focused` only when reacting specifically to keyboard input targeting that surface.

## Main-Thread Dispatch Rules (`RunOnMain`, `Update`, `Invalidate`)

Etch has **no `ui.Dispatch` function**. Pick the dispatch path by what you need to touch (see the full decision diagram and table in [App and Windows API Reference](/reference/core/app-and-windows)):

- **Mutating reactive UI state (preferred):** Call `state.Set(v)`, `state.Update(fn)`, or `state.Touch()` directly from any goroutine—only subscribed [`ui.Scope`](/guides/core/roots-scopes-and-state)s rebuild. Likewise, `ref.Focus`, `Blur`, `ScrollIntoView`, and `RequestDraw` are directly goroutine-safe.
- **UI-thread-only queries without rebuilding root:** Call `root.Post(fn)` to run `ref.Bounds()`, `ref.ContentBounds()`, or `root.SyncTextInput()` on the UI thread with **zero root rebuild** (only scopes subscribed to any `ui.State` mutated inside `fn` rebuild).
- **Mutating plain non-reactive Go structs:** Call `win.Update(fn)` (or `win.Invalidate()` after external mutations). Both coalesce a **full root rebuild** (`DirtyTree`), so prefer `ui.State` or `root.Post` on hot paths.
- **Native OS handles (`Window.NativeHandle()`):** Call `etch.PostOnMain(fn)` (non-blocking async; returns `false` after quit) or `etch.RunOnMain(fn)` (blocking sync; inline if already on main thread; dropped after quit).

::callout
+++
type = "warning"
title = "Do not deadlock with RunOnMain"
+++
Never hold a mutex in a background goroutine while calling `etch.RunOnMain` if the main thread might acquire that same mutex. Never perform blocking I/O or network calls inside `RunOnMain`, `root.Post`, `win.Update`, or `WhenReady`—run blocking work in a goroutine or `ui.Task` and push results back via `ui.State.Set` or `root.Post`.
::

Regular windows are sized by the user or `WindowOptions`, whereas OS-backed flyout windows (`NewFlyout` / `c.OpenFlyout`) also support `FitContent: true` auto-sizing. See [Flyouts and Portals](/guides/core/flyouts-and-portals) for the full `FitContent` lifecycle.

## Graceful Shutdown and macOS Dock Reopen

### The Quit Sequence

A graceful quit starts from `etch.App.Quit()`, `SIGINT`/`SIGTERM` (a **second** signal exits immediately), the OS application Quit menu, or closing the last window when no `OnWindowAllClosed` listener is registered:

```lineform
@title "Graceful Quit Sequence"

@style veto {
  style=dashed
  color=red
}

grid cols=4 col_gap=1.6 row_gap=1.8 align=center {
  q: chip "Quit /\nSIGTERM" fill=solid row=1 col=1
  bq: diamond "OnBefore\nQuit?" row=1 col=2
  cl: diamond "Window.\nOnClose?" row=1 col=3
  sv: box "Save\nWindowState" sub="flushes store" row=1 col=4

  cancel: box "OnQuitCanceled" sub="resets isQuitting (unless SessionEnding)" fill=hatch color=red row=2 col=2 col_span=2
  wq: diamond "OnWill\nQuit?" row=2 col=4

  done: chip "Stop · OnQuit" sub="3s loop grace" accent row=3 col=4
}

q#e -> bq#w style=signal
bq#e -> cl#w style=signal
cl#e -> sv#w style=signal
sv#s -> wq#n style=signal
wq#s -> done#n style=signal accent
bq#s --> cancel#n "Prevent" use=veto
cl#s --> cancel#n "Prevent" use=veto
wq#w --> cancel#e "Prevent" use=veto
```

- **OS Session Shutdown (`e.SessionEnding == true`):** On Windows (`WM_ENDSESSION`) and macOS (`applicationWillTerminate:`), `e.PreventDefault()` is **ignored** and the OS may terminate the process as soon as `OnQuit` returns—complete cleanup synchronously without dialogs. On Linux, logout/shutdown sends `SIGTERM`, running the normal cancelable quit flow.
- **Dev Live Reload (`e.Reloading == true`):** Under [`go tool etch dev`](/guides/tooling-and-testing/live-mode-and-devtools), `QuitEvent.Reloading` is `true`. Skip "Unsaved changes?" prompts when `e.Reloading || e.SessionEnding` so hot reload swaps cleanly.
- **Teardown and `ui.Task` flushing:** Closing a window synchronously runs `Root.Detach()` (LIFO `ui.Use` disposers, stops timers, cancels `ui.Task` contexts without blocking). `App.Exit(code)` destroys windows and calls `os.Exit` immediately, **skipping all quit hooks and not waiting for tasks**. To flush background work cleanly on `App.Quit()`, wait with a bounded timeout in `OnWillQuit` or `OnQuit`:

```go [shutdown.go]
etch.App.OnQuit(func() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := root.WaitTasks(ctx); err != nil {
		log.Printf("shutdown flush timed out (%d active): %v", root.ActiveTasks(), err)
	}
})
```

### Panic Boundaries

Etch does **not** wrap UI builders, event handlers, `Window.Update`, `Root.Post`, `App.WhenReady`, `ui.Task` goroutines, or `OnRelease` hooks in `recover()`. An unrecovered panic terminates the process (the only framework recovery boundaries are `sys/transfer.Lazy` providers and `Node.Selectable`'s default clipboard write). Guard fallible worker callbacks explicitly with `defer recover()`.

### macOS Dock Reopen Pattern

On macOS, closing the last window should normally keep the process alive in the Dock and reopen a window on Dock click; on Windows and Linux, closing the last window should quit:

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

1. **Calling `NewWindow` before `App.Run()`:** Always create initial windows inside `App.WhenReady(...)`.
2. **Forgetting `OnWindowAllClosed` on macOS:** Without a listener, closing the last window quits the app on every platform, including macOS.
3. **Blocking hot reload in `OnBeforeQuit`:** Always check `e.Reloading || e.SessionEnding` before prompting to save unsaved changes.
4. **Mixing screen DIPs with content DIPs:** `Window.Bounds()` and `Screen` rectangles use screen DIPs (including OS chrome); `ui` layout and `Window.SetInputRegion` use content-area DIPs from `(0, 0)`.
5. **Dropping `Pixel*` fields in custom `WindowStateStore`:** Serialize every field of `etch.WindowState` so mixed-DPI Windows restores work accurately.
6. **Using `win.Update` where `State.Set` or `root.Post` fits:** `win.Update` forces a full root rebuild on every call; use `ui.State` for reactive updates or `root.Post` for UI-thread queries.

For packaging bundles (`IsPackaged()`) and dev sessions (`IsDev()`), see the [CLI Reference](/reference/tooling/cli).
