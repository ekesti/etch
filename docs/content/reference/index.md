+++
title = "API Reference"
nav_title = "Conventions"
description = "Agent-first, symbol-level API reference for Etch (ekesti.dev/etch) across all 34 public packages plus ownership, thread-safety, panic, coordinate, color, and stability contracts."
+++

# API Reference

Exhaustive, decision-oriented API reference for **Etch** (`ekesti.dev/etch`) across all 34 public packages :badge[CGO_ENABLED=0]{variant="accent"} :badge[Stable 1.x]{variant="tip"}.

For human-first mental models, walkthroughs, and visual architecture guides, start at [Getting Started](/guides/getting-started) or browse the [Conceptual Guides](#conceptual-guides).

## Reference Domains

:::cards{cols=2}
::card{title="Package Map and Import Rules" href="/reference/packages" badge="34 Pkgs" description="Complete 34-package index, semantic tiers, and TestSemanticTierImportDAG import boundary rules."}
::
::card{title="Core App and UI" href="/reference/core" badge="etch · ui" description="etch.App, windows, screens, retained Root/Ctx/Scope/Memo/State/Ref/Task, layout, styling, ui/gfx text, input/IME/a11y, and flyouts/portals."}
::
::card{title="Motion and Scrolling" href="/reference/motion" badge="L1 · motion" description="Pure-Go springs, transitions, tweens, scroll physics, L1 ChannelBank expressions, Node.Bind, Interactive leases, Presence, FLIP, Sticky, and OnPan."}
::
::card{title="Headless Kit" href="/reference/kit" badge="7 kit/* Pkgs" description="Public-API-only L3 accessible widgets: control, edit, collection, nav, overlay, pane, and focus."}
::
::card{title="Graphics and Shaders" href="/reference/graphics" badge="L0 · gfx/*" description="gfx/geom, retained ui.Canvas, 128 MiB ImageCache, pure-Go gfx/svg, AOT *.etch.wgsl shaders, external textures, and backend performance thresholds."}
::
::card{title="Platform and System" href="/reference/platform" badge="sys/* · native/*" description="All 13 portable sys/* OS service packages, compiled i18n localization, input/a11y vocabulary, and zero-build-tag native/{macos,windows,linux} escape hatches."}
::
::card{title="Tooling and Testing" href="/reference/tooling" badge="CLI · ctl · uitest" description="All 13 cmd/etch CLI commands, etch.json, etch ctl control plane and rules, headless ui/uitest, DevRoot, all 8 DevWarning codes, and ETCH_* env vars."}
::
:::

## API Conventions

### Ownership, Lifetimes, and Thread Boundary

```lineform
@title "Value Lifetimes & Thread-Safety Boundary"

row gap=2.8 align=center {
  safe: group "Cross-Frame & Goroutine-Safe" padding=0.8 detail="Safe to hold across frames or call from any goroutine" {
    col gap=1.2 align=stretch {
      plain: box "Plain Values" badge="VALUE" color=green sub="Size · Color\nRectF · Spec"
      retained: box "Retained Controllers" badge="SYNC" color=cyan sub="State[T] · Ref cmds\nScrollState"
      handles: box "OS & GPU Handles" badge="HANDLE" color=blue sub="Window · Flyout\nRoot · ImageHandle"
    }
  }
  ui_g: group "UI Thread Only (Build & Draw)" accent padding=0.8 detail="Scratch-arena backed values valid only during synchronous build or Draw" {
    col gap=1.2 align=stretch {
      frame: box "Per-Frame Scratch" badge="SCRATCH" color=yellow sub="*Ctx · Node\nChannel · *Canvas"
      queries: box "Reactive & Geometry" color=yellow sub="State.Get(c)\nRef.Bounds / ContentBounds"
      loop: box "Main Event Loop" badge="MAIN" sub="etch.App.Run()\non main()"
    }
  }
}

safe.plain#e -> ui_g.frame#w "copy value" style=dashed
safe.retained#e -> ui_g.queries#w "Set / Update / Post" style=signal accent
safe.handles#e -> ui_g.loop#w "marshal to main" style=dashed
```

| Category | Representative Types | Lifetime and Thread Rule |
| :--- | :--- | :--- |
| Per-frame build values | `*ui.Ctx`, `ui.Node`, reactive `ui.Channel` / `ui.Color`, `*ui.Canvas` | Backed by frame scratch arenas; valid **only during active build or `Draw`**. Never store across frames or goroutines. |
| Plain immutable values | `ui.Size`, literal `ui.Color`, `ui.Edge`, `ui.TextStyle`, `ui.Material` (268 B), `geom.RectF`, `motion.SpringSpec`, `gpu.ShaderAsset` | No frame-arena pointers; safe to copy and share across frames and goroutines. |
| Retained controllers | `*ui.State[T]`, `*ui.Ref`, `*ui.ScrollState`, `kit/*` controllers | Persist across frames; `State[T]`, `Ref`, and `ScrollState` are zero-value embeddable (retain structs via `ui.Use[T](c)` with LIFO `Dispose()` / `Close()`). |
| OS and runtime objects | `*etch.Window`, `*ui.Flyout`, `*ui.Root`, `*shell.Tray` | Live until explicit close/destroy (`Close`, `Detach`, `Destroy`) or process exit. |
| GPU resource handles | `gpu.ImageHandle`, `gpu.MaterialHandle`, `gpu.TextureHandle` | Generational `uint32` handles (`uint16` slot cap `65,535`) scoped to a `*ui.Root`; auto-freed on `Root.Detach()` or early via `Delete*`. |

### Thread Safety Rules

| Scope | Rule | Notes |
| :--- | :--- | :--- |
| `etch` and `sys/*` | :badge[Goroutine-safe]{variant="tip"} | `etch`'s `init()` calls `runtime.LockOSThread()`. **`etch.App.Run()` must be called from `main()`.** All other calls marshal automatically (or explicitly via `etch.RunOnMain` / `etch.PostOnMain`). Linux OS driver is **Wayland-only** (`WAYLAND_DISPLAY`); use [`ui/uitest`](/reference/tooling/uitest) for headless CI. |
| `ui` builders and `Draw` | :badge[UI thread only]{variant="warning"} | `func(*ui.Ctx)`, `*ui.Ctx`, `ui.Node`, `*ui.Canvas`, any method taking `c *ui.Ctx` (`State.Get(c)`, `Ref.IsFocused(c)`/`IsFocusVisible(c)`/`FocusWithin(c)`), `Ref.{Bounds,ContentBounds,Key}`, and `Root.{Blur,FocusedKey,FocusTakesText,SyncTextInput}`. |
| `*ui.Ref` commands | :badge[Goroutine-safe]{variant="tip"} | `Focus`, `Blur`, `ScrollIntoView`, and `RequestDraw` run inline on the UI thread and marshal via `Root.Post` from background goroutines. |
| Goroutine-safe `ui` and `gfx/text` | :badge[Goroutine-safe]{variant="tip"} | `*ui.State[T]` (`Peek`/`Set`/`Update`/`Touch` — never re-enter `s` inside `s.Update(fn)`), `*ui.Ref` commands, `*ui.ScrollState` (non-`Ctx` methods), `gfx/text.System`, `*ui.Root` / `ui.Resources` (`Post`, `RequestFrame`, `UploadImage*`/`UpdateImage*`/`DeleteImage`, `Register/Update/DeleteTexture`, `Register/Update/DeleteMaterial`, `UseShader`, `ActiveTasks`, `WaitTasks`). Prefer `ui.Task` / `ui.UseAsync` for scope-bound async work. |

::callout
+++
type = "warning"
title = "Deferred GPU release and event handlers"
+++
- **`OnRelease` callbacks:** Deleting or updating external textures/materials defers `OnRelease` until the GPU fence clears (**3-frame retire ring**). Do not assume synchronous execution or a specific thread.
- **Event handlers:** Window, menu, tray, and input callbacks run on the main/UI thread. Never block inside them; offload I/O to goroutines (`ui.Task`) and push updates via `State.Set`/`Update`, `root.Post`, or `etch.RunOnMain`.
::

### Panic Recovery and Teardown

::callout
+++
type = "caution"
title = "No global panic recovery"
+++
Etch does **not** install `recover()` around UI builders, event handlers, `ui.Task` goroutines, `Window.Update`, `Root.Post`, or `OnRelease` hooks — an unrecovered panic terminates the process. The only internal recovery boundaries are `sys/transfer.Lazy` providers (`transfer.ErrProviderPanic`) and `Node.Selectable`'s default clipboard write hook.
::

- `Window.Destroy()` and `App.Exit(code)` synchronously run `Root.Detach()` (running LIFO `ui.Use` disposers + canceling `ui.Task` contexts).
- **`App.Exit(code)` skips `OnBeforeQuit`, `OnWillQuit`, and `OnQuit`** and calls `os.Exit` without waiting for `ui.Task` goroutines. Use `App.Quit()` and call `root.WaitTasks(ctx)` in `OnWillQuit`/`OnQuit` to flush background work.

### Node and Handle Validity, Sentinel Errors, and Zero Values

| Item | Contract |
| :--- | :--- |
| `ui.Node{}` | Invalid no-op (`Valid() == false`). All methods on an invalid `Node` safely return an invalid `Node`. |
| GPU handles and `gpu.ShaderAsset` | Zero value is invalid; all expose `.Valid() bool`. |
| `etch.ErrLoopStopped` | Main event loop has stopped (match with `errors.Is`). |
| `etch.ErrUnsupported` | Operation unsupported on the current OS, display server, or GPU backend. |
| `etch.ErrWindowClosed` | Target `*etch.Window` has been closed or destroyed. |
| `ui.Color{}` vs `ui.Transparent()` | Zero `ui.Color{}` is **unset/inherit** (`IsZero() == true`); `ui.Transparent()` is explicit zero-alpha clear (`IsZero() == false`). |
| `ui.Size(0)` | Equivalent to `ui.Auto` (intrinsic/content sizing). |
| `ui.Visual` and `ui.PresenceVisual` | Immutable value types (unlike `ui.Node`) — always assign returned values (`v = v.Bg(...)`). |
| Option structs | `WindowOptions{}`, `FlyoutOptions{}`, `RootOpts{}`, and `kit/*` option structs apply idiomatic defaults when omitted. |
| Style decorators | Compose plain Go functions `func(ui.Node) ui.Node` left-to-right via `Node.Apply` (use package-level/non-capturing functions in hot loops for 0 allocs/op). |

### Coordinates and Colors

- **DIP (default):** Window geometry (`WindowOptions`, `Window.Size`, `Display.Bounds`/`WorkArea`), layout lengths (`ui.Px`), `ui.Canvas`, `gfx/geom`, `sys/input` pointer coords, and `kit/*` metrics use top-left `(0, 0)` DIPs (`+X` right, `+Y` down). Layout edges snap to physical pixels during L1/L2 lowering.
- **Physical pixels / texels (explicit):** `Display.ScaleFactor`, `Ctx.Scale()`, and `Env.Scale` give DIP-to-physical scale. `Root.UploadImageBytes`, `Root.UpdateImageBytes`, `gpu.ExternalTextureDesc.{Width,Height}`, `WindowState.Pixel{X,Y,Width,Height}`, and `gpu.CustomFragInput.{LocalPx,SizePx}` operate in physical units.
- **Premultiplied alpha:** `ui.Color` is a pointer-free 20-byte **premultiplied extended-sRGB** value with a `ColorSpace` tag (`SRGB`, `DisplayP3`, `Oklab`) and reactive expression handle bits. Straight-alpha constructors (`RGBA`, `Hex`, `HexA`, `ParseHex`, `DisplayP3`, `Oklch`) premultiply automatically; use `PremulRGBA` only for already-premultiplied channels. `gpu.TexFormatRGBA8Premul`/`BGRA8Premul` and default `blend=premul` `.etch.wgsl` shaders expect premultiplied output (`vec4f(r*a, g*a, b*a, a)`).

### 1.0 Stability and Caveated Surface

`TestSemanticTierImportDAG` and `TestNoExportedInternalTypeLeaks` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go) enforce strict package boundaries and zero `internal/*` type leaks on every `go test` run.

| Surface | Status | Notes |
| :--- | :--- | :--- |
| All 34 public packages | :badge[Stable 1.x]{variant="tip"} | Covers `etch`, `ui`, `ui/uitest`, `motion`, `kit` + 7 `kit/*`, `gfx/*`, `sys/*`, `native/*`, `i18n`, `cmd/etch`. Backwards-compatible within 1.x. |
| `native/macos.SetWindowActiveAppearance` | :badge[Caveated]{variant="warning"} | Private AppKit SPI (`_setForceMainAppearance:`) — not permitted in Mac App Store submissions. |
| `gpu.ExternalTextureDesc.HasKeyedMutex` / `KeyedMutexKey` | :badge[Caveated]{variant="warning"} | Forward-compatibility fields; **unwired in 1.0** (D3D12 keyed-mutex sync not executed). |
| `sys/spelling` | :badge[Caveated]{variant="warning"} | Implemented on macOS (`NSSpellChecker`); safe no-ops (`Available() == false`) on Windows and Linux. |
| `ETCH_D3D12_ROV=1` | :badge[Experimental]{variant="note"} | Opt-in D3D12 Rasterizer Ordered Views path on Windows. |
| `internal/*` and private wire formats | :badge[Internal]{variant="danger"} | `internal/*`, outbound export hooks (`OffscreenTargetExporter`/`ExportPassReader`), `ETCHFRM2` SHM, and `etch ctl` JSON schema may change without notice. |

## Conceptual Guides

- [Getting Started](/guides/getting-started) — installation, quickstart, and multi-pane Notes app tutorial
- [Core App and UI](/guides/core) — windows, flyouts, scopes/state, layout, styling, input/focus/DnD, and text
- [Motion and Scrolling](/guides/motion) — springs/tweens, presence and FLIP, inertial scroll, and pan
- [Headless Kit](/guides/kit) — unstyled L3 widgets (`control`, `edit`, `collection`, `nav`, `overlay`, `focus`, `pane`)
- [Graphics and Shaders](/guides/graphics-and-shaders) — canvas, images/SVG, AOT WGSL shaders, external textures, and GPU backends
- [Platform and System](/guides/platform-and-system) — menus, dialogs, clipboard, desktop shell, i18n, and native escape hatches
- [Tooling and Testing](/guides/tooling-and-testing) — live reload and DevTools, `go tool etch ctl`, `ui/uitest`, and troubleshooting
