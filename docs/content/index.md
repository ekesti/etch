+++
title = "Etch — Native Desktop UI in Pure Go"
nav_title = "Home"
description = "Native desktop UI in pure Go, on Metal, Direct3D 12, Vulkan, and a software renderer."
layout = "landing"
+++

::::hero
+++
title = "Native desktop\nUI in pure Go"
lead = "Real windows and GPU rendering on macOS, Windows and Linux. No Electron, no webview."
install = "go get ekesti.dev/etch"
actions = [
  { label = "Read the docs", to = "/overview" },
]
+++

```lineform
title "Etch Architecture Layers"
projection iso
origin [10, 17]

stack dz=3 {
  os: plate "Platform" size=[8, 8] fill=solid detail="Windows, input, menus, dialogs, and system services"
  l0: plate "Render graph" size=[8, 8] fill=hatch detail="Turns GPUScene into TBDR/IMR GPU passes"
  l1: plate "Compositor" size=[8, 8] accent detail="ChannelBank motion, inertial scroll, hit-testing, and dirty rects"
  l2: plate "Retained UI" size=[8, 8] fill=grid detail="Arena nodes, fine-grained scopes, and layout cache"
  l3: plate "Headless kit" size=[8, 8] fill=dots detail="Accessible unstyled widgets over public APIs only"
  app: plate "Your app" size=[8, 8] fill=none detail="Composes any public layer directly"
}

app -> l3 style=signal
l3 -> l2 style=signal
l2 -> l1 style=signal
l3 -> l0 style=signal
l3 -> os style=signal

note app "Builds on any public layer" side=e
note l3 "Accessible widgets, unstyled" side=e
note l2 "Rebuilds only what state touches" side=e
note l1 "Motion, scrolling and hit-testing" side=e
note l0 "Turns the scene into GPU passes" side=e
note os "Windows, input and system services" side=e

dim [-0.2, 5] .. [-0.2, 21] "imports only point down" offset=0
```

::::

::::chapter
+++
title = "Cross-compile with\nplain go build"
lead = "Build for macOS, Windows, and Linux from any machine, with no C compiler. At startup the app picks the native GPU backend, or falls back to software."
+++

```lineform
title "Zero-CGO Cross-Compilation & Backend Selection"

row gap=2.8 align=center {
  col gap=1.6 align=stretch {
    src: box "main.go" note="your app" detail="Pure Go application source with zero CGo"
    etch: box "Etch" note="ui · motion · gfx · kit" detail="Pure Go framework and OS bindings"
  }
  build: box "go build" note="any OS, any arch" fill=solid detail="Cross-compile macOS, Windows, and Linux from one machine"
  bin: box "app" note="one static binary" size=[9, 4.4] accent detail="Self-contained native executable with embedded AOT shaders"
  group gpu "picked at startup" {
    col gap=1 align=stretch {
      metal: box "Metal 3" note="macOS" detail="TBDR memoryless tile layers & UMA zero-copy"
      d3d: box "Direct3D 12" note="Windows" detail="DirectComposition & IMR L2 scratch atlas"
      vk: box "Vulkan 1.3" note="Linux" detail="Wayland wlx, sync2, and partial damage"
      sw: box "Software" note="anywhere else" fill=hatch detail="Deterministic pure-Go CPU fallback & uitest oracle"
    }
  }
}

src.e -> build.w
etch.e -> build.w
build.e -> bin.w "cross-compile" style=signal
bin.e -> gpu.metal.w style=signal
bin.e -> gpu.d3d.w style=signal
bin.e -> gpu.vk.w style=signal
bin.e -> gpu.sw.w style=dashed

mark orbit bin r=5.6 accent
dim bin.w .. bin.e "nothing else to ship" offset=2.2 accent
```

::::

::::chapter
+++
title = "Full refresh rate,\nzero idle draw"
lead = "Springs, scrolling, hover, press, focus, and layout moves run at your screen's refresh rate in the compositor. Your Go code only runs when state changes, and an idle window draws nothing."
+++

```lineform
title "120 Hz Frame Budget & Zero Idle Draw"

lanes {
  phase "8.3 ms at 120 Hz" from=0 to=4 accent
  phase "the next frame" from=4 to=8
  phase "and after" from=8 to=12

  lane input "Input" {
    click: bar "click" from=0.15 to=1.15
    scroll: bar "scroll" from=4.15 to=5.2
  }
  lane go "Your Go code" {
    rebuild: bar "rebuild" note="one scope" from=0.95 to=2.65
    asleep: region "asleep" from=5.3 to=7.85
  }
  lane comp "Compositor" {
    springs: bar "springs" note="patch scene" from=2.15 to=3.55 accent
    scrollStep: bar "scroll, hover" note="hit-test, step" from=5.15 to=6.95 accent
  }
  lane gpu "GPU" {
    draw1: bar "draw" from=3.05 to=3.9 fill=solid
    draw2: bar "draw" note="damage only" from=6.55 to=7.9 fill=solid
    trim: bar "frees spare memory" note="after a few idle seconds" from=9.0 to=11.8 fill=hatch
  }

  idle: region "settled: nothing runs, nothing is drawn" from=8.2 to=11.95
}

input.click -> go.rebuild style=signal
go.rebuild -> comp.springs style=signal
comp.springs -> gpu.draw1 style=signal
input.scroll -> comp.scrollStep style=signal
comp.scrollStep -> gpu.draw2 style=signal
```

::::

::::chapter
+++
title = "Only affected\nscopes rebuild"
lead = "When state or the environment changes, like toggling dark mode, only the scopes that read it re-run. Everything else keeps its nodes, layout, and GPU segments."
+++

```lineform
title "Fine-Grained Scope Invalidation"

grid cols=4 colGap=3 rowGap=1.2 align=stretch {
  root: box "Window" note="root scope" col=1 row=1 rowSpan=5 align=center

  side: box "Sidebar" note="memo, skipped" col=2 row=1
  tool: box "Toolbar" note="reads the theme" col=2 row=2 accent
  edit: box "Editor" note="left as it is" col=2 row=3 rowSpan=2 align=center
  stat: box "Status bar" note="left as it is" col=2 row=5

  count: box "Counter" note="reads count" col=3 row=3 accent
  rows: box "10,000 rows" note="keyed list, kept" col=3 row=4 fill=hatch
  hover: box "Action button" note="L1 Interactive" col=3 row=5 fill=dots

  env: box "Dark mode on" note="an environment change" col=4 row=2
  set: box "count.Set(3)" note="a state change" col=4 row=3
  leaf: box "Pointer hover" note="L1 GPU lease" col=4 row=5
}

root.e -> side.w arrow=none
root.e -> tool.w arrow=none
root.e -> edit.w arrow=none
root.e -> stat.w arrow=none
edit.e -> count.w arrow=none
edit.e -> rows.w arrow=none
stat.e -> hover.w arrow=none

env.w -> tool.e "re-runs the scopes that read it" style=signal
set.w -> count.e "re-runs this scope" style=signal
leaf.w -> hover.e "GPU spring, no rebuild" style=dashed

step "Dark mode toggled" focus=[env, tool] caption="An environment change re-runs only Toolbar; Sidebar, Editor, 10,000 rows, and Status bar stay cached."
step "count.Set(3)" focus=[set, count] caption="A state mutation re-runs only Counter; the 10,000-row keyed list beside it keeps its layout and GPU segments."
step "Pointer hover" focus=[leaf, hover] caption="L1 Interactive leases a transient GPU spring on Action button — zero L2 Go rebuilds."
```

::::

::::chapter
+++
title = "Live reload\nthat keeps state"
lead = "Live mode keeps the window, GPU, and DevTools in a host process while your app runs beside it. Value tweaks patch in place; code changes build in the background and swap in with your state intact."
+++

```lineform
title "Live Mode Hot Reload Timeline"

lanes ticks=[] {
  lane host "Host" {
    proc: bar "Host process" note="window, GPU, DevTools and saved state stay up all session" from=0 to=12 fill=solid
  }
  lane app "Your app" {
    v1: bar "Your app" note="keeps running while it builds" from=0 to=5.5
    v2: bar "New build" note="same window, same state" from=6.5 to=12 accent
  }
  lane build "Build" {
    go: bar "go build" note="in the background" from=3.1 to=5.9 fill=hatch
  }
  lane edit "You edit" {
    val: bar "Change a value" note="padding 8 to 12" from=0.2 to=2.6
    code: bar "Change the code" note="add a widget" from=3.1 to=5.3
    theme: bar "Change theme tokens" note="colors, spacing" from=8.2 to=11.0
  }
}

app.v1 -> host.proc "frames" style=signal
app.v2 -> host.proc "frames" style=signal
edit.val -> app.v1 "patched in place" style=signal
edit.code -> build.go style=signal
build.go.e -> app.v2.s "swap" style=signal
app.v1.e -> app.v2.w "state" style=dashed
edit.theme -> app.v2 "no rebuild" style=signal

step "Value tweak (Tier 0)" focus=[edit.val, app.v1, host.proc] caption="Constant/padding tweaks patch directly into the running app with zero rebuild."
step "Code edit & background build" focus=[edit.code, build.go, app.v1] caption="Structural edits trigger go build in the background while the old app keeps serving frames."
step "Hot swap keeping state" focus=[build.go, app.v1, app.v2, host.proc] caption="The new binary swaps in against the same host window, GPU context, and saved state."
step "Theme tokens hot-apply" focus=[edit.theme, app.v2, host.proc] caption="Design token changes re-skin the live UI immediately with no rebuild."
```

::::

::::chapter
+++
title = "Batteries included"
+++

::directory
+++
items = [
  { icon = "app-window", title = "Windows and flyouts", text = "Several windows, popovers and portals, each keeping its size and place.", to = "/guides/core/app-and-windows" },
  { icon = "layout", title = "Layout", text = "Rows, columns, grids and stacks, with boundaries that keep a change local.", to = "/guides/core/layout" },
  { icon = "type", title = "Text and rich text", text = "Shaped text, mixed styles in one paragraph, and input methods for every script.", to = "/guides/core/text-and-rich-text" },
  { icon = "accessibility", title = "Accessibility", text = "Roles, states and actions, read by each platform's screen reader.", to = "/guides/core/input-focus-and-dnd" },
  { icon = "sparkles", title = "Motion", text = "Springs, transitions, tweens and layout moves, stepped by the compositor.", to = "/guides/motion/motion" },
  { icon = "panels", title = "Headless kit", text = "Menus, lists, tables, trees, editors and panes that you style yourself.", to = "/guides/kit" },
  { icon = "image", title = "Canvas and images", text = "A retained 2D canvas, SVG, PNG and JPEG, all drawn on the GPU.", to = "/guides/graphics-and-shaders/canvas-images-and-svg" },
  { icon = "cpu", title = "Custom shaders", text = "Write WGSL once; it compiles ahead of time for every GPU backend.", to = "/guides/graphics-and-shaders/shaders-wgsl-aot" },
  { icon = "menu", title = "Menus and dialogs", text = "Native menu bars, context menus, file dialogs and the clipboard.", to = "/guides/platform-and-system/menus-dialogs-and-clipboard" },
  { icon = "monitor", title = "Desktop integration", text = "Tray icons, notifications, global hotkeys, the keychain and deep links.", to = "/guides/platform-and-system/shell-and-desktop" },
  { icon = "languages", title = "Localization", text = "Compiled catalogs, plural rules and right-to-left layouts.", to = "/guides/platform-and-system/i18n-and-localization" },
  { icon = "bug", title = "DevTools", text = "Elements, frame timeline, jank and the scope tree, one key away.", to = "/guides/tooling-and-testing/live-mode-and-devtools" },
  { icon = "flask", title = "UI tests", text = "Headless tests that click, type and check the tree, with no window.", to = "/guides/tooling-and-testing/testing-with-uitest" },
  { icon = "terminal", title = "Automation", text = "Drive and probe a running app from the shell with etch ctl.", to = "/guides/tooling-and-testing/ctl-automation-and-probing" },
  { icon = "bot", title = "Agent guide", text = "The import map and hard rules, written for coding agents.", to = "/agent-guide" },
]
+++
::

::::
