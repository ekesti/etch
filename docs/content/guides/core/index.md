+++
title = "Core App and UI"
nav_title = "Core App and UI"
description = "Foundational guides for root etch process/window lifecycle and declarative ui retained-arena roots, scopes, layout, styling, text, input, and portals."
collapsed = true
+++

# Core App and UI

Foundational packages every Etch app imports: **`etch`** (`ekesti.dev/etch` — process lifecycle, windows, flyouts, screens) and **`ui`** (`ekesti.dev/etch/ui` — retained-arena roots, scopes, layout, styling, text, input, and portals) :badge[L2]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"}.

```lineform
@title "Core App & UI Architecture Map"

col gap=1.6 align=center {
  row gap=2.0 align=center {
    host: group "ekesti.dev/etch" badge="MAIN THREAD" dir=lr gap=1.8 align=center {
      app: box "etch.App" sub="OS main thread" fill=solid
      win: box "Window · Flyout" sub="Screen · StateKey"
    }
    root: box "ui.Root" sub="Retained arena" accent
  }
  pkg: group "ekesti.dev/etch/ui Subsystems" badge="L2 RETAINED" dir=lr gap=1.8 align=stretch {
    core: box "Scopes & State" sub="Scope · Memo · For · Task"
    look: box "Layout & Chrome" sub="Flex · Grid · Materials"
    io: box "Text · Input · Portals" sub="IME · DnD · A11y · Z-Order"
  }
}

host.app#e -> host.win#w style=signal
host.win#e -> root#w style=signal
root#s -> [pkg.core#n, pkg.look#n, pkg.io#n] style=signal accent
```

1. **One main thread, thread-safe everywhere else** — `etch` locks `main()` to the OS main thread and marshals cross-goroutine calls and `ui.State.Set` automatically.
2. **Retained L2, zero-rebuild L1 motion** — Isolate rebuilds with `ui.Scope`/`Memo`/`For`/`ForN`; run 60–120 Hz transitions directly on GPU via `Node.Animate`, `Node.Interactive`, `ui.Presence`, and `Node.Bind`.
3. **Plain Go composition** — Decorators are `func(ui.Node) ui.Node` applied via `Node.Apply`; zero-value embeddable `State`/`Ref`/`ScrollState` group into `ui.Use[T](c)` with deterministic LIFO `Dispose()` / `Close() error`.

::callout
+++
type = "tip"
title = "Looking for exhaustive API signatures and option fields?"
+++
These guides focus on mental models, architecture, and runnable recipes. For complete symbol signatures, field-by-field defaults, and agent decision matrices, see the [Core API Reference](/reference/core).
::

## Guides

:::cards{cols=2}
::card{title="App and Windows" href="/guides/core/app-and-windows" badge="etch" description="etch.App, WhenReady and settleShow, multi-window ownership, StateKey persistence, Screen DPI, Active vs Focused, main-thread dispatch, shutdown, and macOS Dock reopen."}
::
::card{title="Roots, Scopes, and State" href="/guides/core/roots-scopes-and-state" badge="L2" description="Retained slabs, ui.New, Scope and Memo, c.Env(), zero-value embeddable State/Ref/ScrollState, ui.Use[T], Key and virtualized For/ForN, Provide, targeted focus, Task, WakeAfter, and thread safety."}
::
::card{title="Layout" href="/guides/core/layout" badge="Layout" description="Border-box and RTL padding, Size modes, Flex (Row/Col/Spacer), Wrap, Grid, ZStack/Absolute/Inset, scrollport 1e6 rules, caching, CustomLayout, responsive breakpoints, and virtualized lists."}
::
::card{title="Styling and Chrome" href="/guides/core/styling-and-chrome" badge="Visuals" description="Extended-sRGB/P3/Oklch Color, Brush, Border, CornerStyle squircles, Shadow, BlendMode, Cache, Clip, backdrop and progressive blur, Material, c.Env(), theming, and Node.Apply."}
::
::card{title="Text and Rich Text" href="/guides/core/text-and-rich-text" badge="Typography" description="ui.Text, ui.Textf, TextSource, clickable RichText, Selectable, and gfx/text (CoreText, DirectWrite, Pango) shaping, wrap/balance, DocLayout, and glyph outlines."}
::
::card{title="Input, Focus, and DnD" href="/guides/core/input-focus-and-dnd" badge="Interaction" description="Pointer/wheel/key routing, capture and hit-testing, shortcuts, quiet pointer focus, focus traps, Node.TextInput IME, internal and native sys/transfer DnD, and ui.Access."}
::
::card{title="Flyouts and Portals" href="/guides/core/flyouts-and-portals" badge="Overlays" description="OS-backed etch.NewFlyout / c.OpenFlyout (FitContent, 4-step WorkArea fallback, NSPopover, live proxy) vs. in-window Node.Portal (z-order, modal/focus-trap, AnchorRef), and Node.OnLayout."}
::
:::
