+++
title = "Core API Reference"
nav_title = "Core"
description = "Decision matrices and symbol-level API references for ekesti.dev/etch, ekesti.dev/etch/ui, and ekesti.dev/etch/gfx/text — windows, roots, scopes, state, layout, styling, text, input, focus, accessibility, flyouts, and portals."
collapsed = true
+++

# Core API Reference

Symbol-level reference for Etch's core packages: **`ekesti.dev/etch`** :badge[Main-Thread Marshaled]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"}, **`ekesti.dev/etch/ui`** :badge[L2]{variant="info"}, and **`ekesti.dev/etch/gfx/text`** :badge[L0]{variant="important"} :badge[Goroutine-safe]{variant="tip"}.

For framework-wide ownership, coordinate, panic, and stability contracts, see [API Conventions](/reference). For the full 34-package import DAG, see [Package Map](/reference/packages).

## Core Reference Pages

:::cards{cols=2}
::card{title="App and Windows" href="/reference/core/app-and-windows" badge="etch" description="etch.App, sentinel errors, all 41 WindowOptions fields, all 98 *Window methods & events, WindowState persistence, Screen metrics, and RunOnMain dispatch."}
::
::card{title="Roots, Scopes, and State" href="/reference/core/roots-scopes-and-state" badge="L2" description="ui.Root/RootOpts, *Ctx, Scope/Memo/Key/For/ForN, State[T] (incl. Update), Use[T]/disposers, EnvKey/Provide, *Ref, Task/UseAsync, WakeAfter, and Textf."}
::
::card{title="Layout" href="/reference/core/layout" badge="Layout" description="ui.Size, border-box & BorderPosition, Dir/RTL, Flex/Wrap, Grid/Track/GridPlacement, ZStack/Absolute/Inset, OnLayout, CustomLayout, scrollport 1e6 contract, and layout queries."}
::
::card{title="Styling and Chrome" href="/reference/core/styling-and-chrome" badge="Visuals" description="Extended-sRGB/P3/Oklch Color, Brush, Border, CornerStyle, Shadow, transforms, Isolate/BlendMode, Node.Cache, Clip, Filters, Material, all 19 ui.Env properties, env_cascade, and Node.Apply."}
::
::card{title="Text and Typography" href="/reference/core/text" badge="ui · gfx/text" description="ui.Text/Textf/TextSource/RichText/Selectable and the complete ekesti.dev/etch/gfx/text API: System, Style, Params, Span, Layout, Source, DocLayout, GlyphPath, and platform engines."}
::
::card{title="Input, Focus, and Accessibility" href="/reference/core/input-focus-and-access" badge="Interaction" description="ui.Input, InputEvent, shorthand handlers, hit modifiers, OnWindowShortcut, FocusNode/FocusOpts (Quiet/FocusVisible), TextInputOpts IME, DragSource/DropTarget, and ui.Access/AccessVirtual."}
::
::card{title="Overlays: Flyouts and Portals" href="/reference/core/overlays" badge="Overlays" description="etch.NewFlyout/FlyoutOptions, ui.FlyoutSpec/*Flyout, Node.Portal/PortalOpts/DismissReason/AnchorOpts, 4-step WorkArea placement, and z-order bands."}
::
:::

## Core Decision Matrices

### Surface & Overlay Chooser (`App` / `Window` / `Flyout` / `Portal`)

| Need | API | Host Surface | Escapes Window Bounds? | Shares `ui.Root` / `Provide`? |
| :--- | :--- | :--- | :---: | :---: |
| Top-level document or tool window | `etch.NewWindow(WindowOptions{...})` | Native OS window | Yes (own window) | Separate `ui.Root` (share `*ui.State[T]`) |
| Child palette or native sheet | `etch.NewWindow(WindowOptions{Parent, Modal})` | Child OS window / macOS sheet | Yes | Separate `ui.Root` |
| Spotlight / launcher overlay | `etch.NewWindow(WindowOptions{Panel: true})` | Non-activating floating OS panel | Yes (all Spaces / fullscreen) | Separate `ui.Root` |
| Popover, dropdown, or tray menu escaping window edge | `c.OpenFlyout(FlyoutSpec{...}, root)` / `etch.NewFlyout` | Frameless OS flyout window | **Yes** (`WorkArea`-clamped) | Child `ui.Root` sharing text, GPU & `Provide` (`OpenFlyout`) |
| In-window modal dialog, drawer, toast, or tooltip | `h.Portal(PortalOpts{...})` | Retained layer in current `ui.Root` | No (viewport-clamped) | **Yes** (same `ui.Root`, `Use`, `Provide`, single pass) |

See [App and Windows](/reference/core/app-and-windows) and [Overlays: Flyouts and Portals](/reference/core/overlays) (or [Kit Overlay](/reference/kit/overlay) for ready-made headless `Dialog`, `Popover`, `Menu`, `Tooltip`, and `Toaster`).

### State, Retention, Injection & Targeting (`State` / `Use` / `Provide` / `Ref`)

| Primitive | Ownership & Lifetime | Thread Safety | Scope Invalidation | Best For |
| :--- | :--- | :--- | :--- | :--- |
| **`ui.State[T]`** (embedded) / **`ui.NewState(v)`** | App model or shared store; lives until GC'd; shareable across windows & flyouts | `Peek`/`Set`/`Update`/`Touch` :badge[Goroutine-safe]{variant="tip"}; `Get(c)` :badge[UI thread only]{variant="warning"} | Only scopes calling `.Get(c)` | Shared app/document state, worker-to-UI bridges |
| **`ui.Use[T](c, init...)`** | Component-local `*T` slot; LIFO `Dispose()` / `Close()` on unmount or `Detach` | Build-pass slot lookup :badge[UI thread only]{variant="warning"} | Via embedded `State[T]` fields | Bundling a widget's `State`, `Ref`, `ScrollState`, and cleanup handles in 1 alloc |
| **`ui.UseState[T](c, v)`** | Component-local `*ui.State[T]` with non-zero initial value | Same as `*ui.State[T]` | Only scopes calling `.Get(c)` | Single local primitive flag or counter |
| **`ui.Provide(c, key, val, body)`** | Top-down typed value (or `*ui.State[T]`) pushed by ancestor | Build-pass only :badge[UI thread only]{variant="warning"} | Invalidates clean descendant `Memo`/`For` scopes reading `key` when `val` changes | Design tokens, `EnvFg`/`EnvDisabled`/`EnvTextStyle`, theme overrides |
| **`*ui.Ref`** (embedded / `ui.Use[ui.Ref]`) | Generation-checked handle to one live node (`h.Ref(&r)`) | Commands (`Focus`/`Blur`/`ScrollIntoView`/`RequestDraw`) :badge[Goroutine-safe]{variant="tip"}; `Bounds`/`ContentBounds`/`Key` :badge[UI thread only]{variant="warning"} | O(1) targeted wake for `IsFocused(c)` / `IsFocusVisible(c)` / `FocusWithin(c)` | Imperative focus, portal anchoring, bounds queries, `RequestDraw` |

See [Roots, Scopes, and State](/reference/core/roots-scopes-and-state).

### Main-Thread Dispatch Methods

Etch has **no `ui.Dispatch` function**. Choose the dispatch primitive by what you are mutating or querying:

| Primitive | Execution Mode | Triggers UI Rebuild? | When to Use |
| :--- | :--- | :--- | :--- |
| **`state.Set(v)` / `Update(fn)` / `Touch()`** | Synchronous lock + coalesced wake | **Subscribed `Scope`s only** | **Default** for reactive UI data updates from any goroutine. |
| **`ref.Focus` / `Blur` / `ScrollIntoView` / `RequestDraw`** | Inline on UI thread; auto-posts off-thread | **No** (targeted focus wake or draw-only commit) | Driving focus, scroll reveal, or custom `Canvas` redraw from any goroutine. |
| **`root.Post(fn)`** | Async FIFO on UI thread (wakes surface) | **No** (unless `fn` mutates `State`) | Running UI-thread-only queries (`ref.Bounds()`, `root.SyncTextInput()`) without forcing a root rebuild. |
| **`win.Update(fn)`** | Async on main thread + `win.Invalidate()` | **Yes — full root rebuild** (`DirtyTree`) | Mutating plain non-reactive Go structs read by the root builder. |
| **`win.Invalidate()`** | Atomic-coalesced dirty mark | **Yes — full root rebuild** (`DirtyTree`) | Signaling external non-reactive state changed. |
| **`etch.PostOnMain(fn)`** | Non-blocking async on main thread (`false` after quit) | **No** | Scheduling native OS calls from workers or shutdown paths without blocking. |
| **`etch.RunOnMain(fn)`** | Blocking sync on main thread (inline if already on main; dropped after quit) | **No** | Calling native OS APIs (`Window.NativeHandle()`) or synchronously reading main-thread state. |

See [App and Windows](/reference/core/app-and-windows).

### Execution Tier Chooser: L2 Reactive Scopes vs. L1 GPU Motion

| Task | Use | Tier | L2 Go Rebuilds? |
| :--- | :--- | :---: | :--- |
| Hover, press, or keyboard focus-visible styling | `h.Interactive(ui.Interactive{Hover, Press, Focus})` | :badge[L1]{variant="tip"} | **0** (zero idle channels) |
| Implicit property or 2D FLIP transitions | `h.Animate(ui.Anim{Props: ...})` | :badge[L1]{variant="tip"} | **0** after commit |
| Animated mount / unmount choreography | `ui.Presence(c, visible, spec, fn)` | :badge[L1]{variant="tip"} | On settle only |
| Continuous GPU transforms, opacity, radius, colors, shader uniforms | `ui.Spring`/`Transition`/`Tween` + `h.Bind().*` / `ui.Mix` / `UniformChannels` | :badge[L1]{variant="tip"} | **0** |
| Scroll inertia, rubber-band bounce, sticky headers | `h.Scroll(...)`, `h.Sticky(...)`, `ScrollState.ProgressY(c)` | :badge[L1]{variant="tip"} | **0** (in overscan) |
| Live formatted text driven by an L1 `Channel` | `control.ObservedText(c, ch, fmtFn)` | :badge[L3]{variant="accent"} → :badge[L2]{variant="info"} | 1-node leaf scope |
| Continuous layout reflow or procedural `Canvas` from an L1 `Channel` | `ch.Observe(c)` inside a `<= 20`-node `ui.Scope` | :badge[L2]{variant="info"} | Leaf scope only |
| Discrete data, text, conditional branches, lists | `ui.State[T]` + narrow `ui.Scope` / `ui.Memo` / `ui.For` / `ui.ForN` | :badge[L2]{variant="info"} | Subscribed scopes only |
| Custom `Canvas` redraw with unchanged layout | `ref.RequestDraw()` | :badge[L2]{variant="info"} → :badge[L0]{variant="important"} | **0** tree rebuild / **0** layout |

See [Motion Reference](/reference/motion) for L1 channels, springs, FLIP, and scroll physics, and [Diagnostics Reference](/reference/tooling/diagnostics) for `l2_anim_heavy_scope` and `frequent_root_rebuild` thresholds.
