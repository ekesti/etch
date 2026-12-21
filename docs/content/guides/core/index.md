+++
title = "Core App and UI"
nav_title = "Core App and UI"
description = "Foundational guides for root etch process/window lifecycle and declarative ui retained-arena roots, scopes, layout, styling, text, input, and portals."
collapsed = true
+++

# Core App and UI

Foundational packages every Etch app imports: **`etch`** (`ekesti.dev/etch` — process, windows, flyouts, screens) and **`ui`** (`ekesti.dev/etch/ui` — retained-arena roots, scopes, layout, styling, input, text) :badge[L2]{variant="info"}.

```lineform
title "Core App & UI Architecture Map"

row gap=2.2 align=center {
  app: box "etch.App" note="main thread" fill=solid
  win: box "Window · Flyout" note="Screen metrics"
  root: box "ui.Root" note="retained arena" accent
  col gap=1 align=stretch {
    core: box "Scopes · State · Layout" note="L2 reactivity"
    look: box "Styling · Chrome · Portals" note="materials · z-order"
    io: box "Input · Focus · DnD · Text" note="IME · a11y · shaping"
  }
}

app.e -> win.w style=signal
win.e -> root.w style=signal
root.e -> core.w
root.e -> look.w
root.e -> io.w
```

1. **One main thread, thread-safe everywhere else** — `etch` locks `main()` to the OS main thread and marshals cross-goroutine calls and `ui.State.Set` automatically.
2. **Retained L2, zero-rebuild L1 motion** — Isolate rebuilds with `ui.Scope`/`Memo`/`For`/`ForN`; run 60–120 Hz transitions directly on GPU via `Node.Animate`, `Node.Interactive`, `ui.Presence`, and `Node.Bind`.
3. **Plain Go composition** — Decorators are `func(ui.Node) ui.Node`; zero-value embeddable `State`/`Ref`/`ScrollState` group into `ui.Use[T](c)` with deterministic LIFO `Dispose()` / `Close() error`.

## Guides

:::cards{cols=2}
::card{title="App and Windows" href="/guides/core/app-and-windows" badge="etch" description="etch.App, WhenReady/Run, WindowOptions, runtime props and events, StateKey persistence, Screen DPI, main-thread dispatch, shutdown, and Dock reopen."}
::
::card{title="Roots, Scopes, and State" href="/guides/core/roots-scopes-and-state" badge="L2" description="Retained slabs, ui.New, Scope/Memo, c.Env(), zero-value embeddable State/Ref/ScrollState, ui.Use[T], Key and virtualized For/ForN, Provide, targeted focus, Task, WakeAfter, and thread safety."}
::
::card{title="Layout" href="/guides/core/layout" badge="Layout" description="Border-box and RTL padding, Size modes, Flex (Row/Col), Wrap, Grid, ZStack/Absolute/Inset, scrollports, caching, CustomLayout, responsive breakpoints, and virtualized For/ForN."}
::
::card{title="Styling and Chrome" href="/guides/core/styling-and-chrome" badge="Visuals" description="Extended-sRGB/P3/Oklch Color, Brush, Border, CornerStyle, Shadow, BlendMode, Clip, backdrop/progressive blur, Material, c.Env(), theming, and cascades."}
::
::card{title="Text and Rich Text" href="/guides/core/text-and-rich-text" badge="Typography" description="ui.Text, TextSource, clickable RichText, Selectable, and gfx/text (CoreText/DirectWrite/Pango) shaping, wrap/balance, DocLayout, and glyph outlines."}
::
::card{title="Input, Focus, and DnD" href="/guides/core/input-focus-and-dnd" badge="Interaction" description="Pointer/wheel/key routing, capture and hit-testing, shortcuts, focus traps, Node.TextInput IME, internal and native sys/transfer DnD, and ui.Access."}
::
::card{title="Flyouts and Portals" href="/guides/core/flyouts-and-portals" badge="Overlays" description="OS-backed etch.NewFlyout / c.OpenFlyout (FitContent, flipping, NSPopover, live proxy) vs. in-window Node.Portal (z-order, modal/focus-trap, AnchorRef), and Node.OnLayout."}
::
:::
