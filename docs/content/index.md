+++
title = "Etch — Native Desktop UI in Pure Go"
nav_title = "Home"
description = "Agent-first native desktop UI framework in pure Go, on Metal, Direct3D 12, Vulkan 1.3, and Software with zero CGO."
layout = "landing"
+++

::::hero
+++
title = "Native desktop\nUI in pure Go"
lead = "Real windows and GPU rendering on macOS, Windows, and Linux — an agent-first framework with zero CGO, no Electron, and no webview."
install = "go get ekesti.dev/etch"
actions = [
  { label = "Read the docs", to = "/overview" },
  { label = "Agent guide", to = "/agent-guide" },
]
+++

```lineform inspector
@title "Etch Architecture Layers"

@style pub { color=cyan style=signal }
@style core { style=signal accent }

row gap=1.8 align=center {
  app: box "Your app" sub="Composes any public\npackage directly" size=[9.8, 5.2] fill=solid ports=[
    { id="kit", side=e, along=0.3 },
    { id="ui", side=e, along=0.7 }
  ] detail="Composes any public package directly — etch, ui, kit/*, motion, gfx/*, sys/*, i18n, native/*"
  stack: group "Imports Only Point Down (TestSemanticTierImportDAG)" padding=0.8 {
    col gap=1.1 align=stretch {
      row gap=1.4 align=stretch {
        l3: box "L3 · Headless kit" sub="Accessible widgets · public APIs only (no etch)" fill=dots ports=[
          { id="in", side=w, along=0.5 },
          { id="out", side=s, along=0.5 }
        ] detail="Accessible unstyled widgets over public APIs only — zero internal/* or etch"
        svc: box "Host services & native" sub="sys/{dialog,menu,shell} · native/{macos,windows}" ports=[
          { id="out", side=s, along=0.5 }
        ] detail="Whitelisted root etch importers; native/linux omits etch"
      }
      row gap=1.4 align=stretch {
        l2: box "L2 · Retained UI" sub="SoA arena · scopes · ui/layout*.go · segments" fill=grid color=blue ports=[
          { id="app", side=w, along=0.5 },
          { id="kit", side=n, along=0.5 },
          { id="host", side=e, along=0.5 },
          { id="sys", side=s, along=0.5 }
        ] detail="SoA arena, fine-grained scopes, ui/layout*.go, and retained segments"
        host: box "Root · etch" sub="Windows · flyouts · main-thread host" color=cyan ports=[
          { id="svc", side=n, along=0.5 },
          { id="ui", side=w, along=0.5 },
          { id="l1", side=s, along=0.5 }
        ] detail="Root etch windows and flyouts, sitting above L1 internal/rt"
      }
      row gap=1.4 align=stretch {
        sys: box "sys/* · i18n" sub="Clipboard · input · theme · locale · watch" detail="Cross-platform zero-CGO services; sys/transfer is a 0-import leaf"
        l1: box "L1 · Compositor" sub="ChannelBank · scroll · HitIndex · DirtyGrid" accent ports=[
          { id="in", side=n, along=0.5 },
          { id="l0", side=s, along=0.5 }
        ] detail="ChannelBank motion, inertial scroll, HitIndex, DirtyGrid, and Residency"
      }
      row gap=1.4 align=stretch {
        sub: box "OS substrate (c0)" sub="Zero-CGO AppKit, Win32, and Wayland" fill=solid ports=[
          { id="sys", side=n, along=0.5 },
          { id="drv", side=e, along=0.5 }
        ] detail="Zero-CGO drivers (c0, purego, wlx) for AppKit, Win32, and Wayland"
        l0: box "L0 · Graphics" sub="GPUScene · RDGCompiler · Metal / D3D12 / Vk / SW" fill=hatch ports=[
          { id="in", side=n, along=0.5 },
          { id="drv", side=w, along=0.5 }
        ] detail="GPUScene, RDGCompiler, and Metal / D3D12 / Vulkan / Software backends"
      }
    }
  }
}

app.kit -> stack.l3.in use=pub
app.ui -> stack.l2.app
stack.l3.out -> stack.l2.kit "public only" use=core
stack.svc.out -> stack.host.svc "etch hooks"
stack.l2.host -> stack.host.ui
stack.l2.sys -> stack.sys#n
stack.host.l1 -> stack.l1.in use=pub
stack.sys#s -> stack.sub.sys
stack.l1.l0 -> stack.l0.in use=core
stack.l0.drv -> stack.sub.drv "os/driver"
```

::::

::::chapter
+++
title = "Cross-compile with\nplain go build"
lead = "Build for macOS, Windows, and Linux from any machine, with no C compiler. At startup the app picks the native GPU backend, or falls back to software."
+++

```lineform inspector
@title "Zero-CGO Cross-Compilation and Backend Selection"

row gap=4.2 align=center {
  col gap=1.5 align=stretch {
    src: box "main.go" sub="your app" size=[9.5, 3.0] detail="Pure Go application source with zero CGO"
    etch: box "Etch" sub="ui · motion · gfx · kit" size=[9.5, 3.0] detail="Pure Go framework and OS bindings"
  }
  build: box "go build" sub="any OS / arch" size=[9.0, 3.2] fill=solid detail="Cross-compile macOS, Windows, and Linux from one machine"
  bin: box "app" sub="one binary" size=[7.6, 4.6] accent detail="Self-contained native executable with embedded AOT shaders"
  gpu: group "picked at startup" padding=0.9 {
    col gap=1.1 align=stretch {
      metal: box "Metal 3" sub="macOS" detail="TBDR memoryless tile layers and UMA zero-copy"
      d3d: box "Direct3D 12" sub="Windows" detail="DirectComposition and IMR L2 scratch atlas"
      vk: box "Vulkan 1.3" sub="Linux (Wayland)" detail="Wayland wlx, sync2, and partial damage"
      sw: box "Software" sub="fallback / CI" fill=hatch detail="Deterministic pure-Go CPU fallback and uitest oracle"
    }
  }
}

[src#e, etch#e] -> build#w
build#e -> bin#w "CGO=0" style=signal
bin#e -> [gpu.metal#w, gpu.d3d#w, gpu.vk#w] style=signal
bin#e --> gpu.sw#w

mark orbit bin r=5.0 accent
dim bin#w .. bin#e "nothing else to ship" offset=2.2 accent
```

::::

::::chapter
+++
title = "Full refresh rate,\nzero idle draw"
lead = "Springs, scrolling, hover, press, focus, and layout moves run at your screen's refresh rate in the compositor. Your Go code only runs when state changes, and an idle window draws nothing."
+++

```lineform inspector
@title "120 Hz Frame Budget and Zero Idle Draw"

lanes size=[51, 0] {
  phase "8.3 ms at 120 Hz" from=0 to=4 accent
  phase "next frame" from=4 to=8
  phase "idle" from=8 to=12

  input: lane "Input" {
    click: bar "click" from=0.15 to=1.15 detail="User click escalates to L2 only when a state handler runs"
    scroll: bar "scroll" from=4.15 to=5.2 detail="Wheel and trackpad scroll stay 100% inside L1"
  }
  go: lane "Go UI" {
    rebuild: bar "rebuild" sub="1 dirty scope" from=0.95 to=2.65 detail="Only the single scope reading mutated State rebuilds"
    asleep: region "Go UI asleep" from=5.3 to=7.85 detail="Zero Go UI code runs during scrolling and L1 springs"
  }
  comp: lane "L1 Comp" {
    springs: bar "springs" sub="patch scene" from=2.15 to=3.55 accent detail="Steps ChannelBank springs and patches GPUScene pools in place"
    scrollStep: bar "scroll" sub="hit + step" from=5.15 to=6.95 accent detail="HitIndex + ChannelBank advance momentum scroll at 120 Hz"
  }
  gpu: lane "L0 GPU" {
    draw1: bar "draw" from=3.05 to=3.9 fill=solid detail="RDGCompiler renders damaged region and presents on VSync"
    draw2: bar "draw" sub="dirty rect" from=6.55 to=7.9 fill=solid detail="DirtyGrid clips GPU work to scissored damage rects"
    trim: bar "residency trim" sub="after idle" from=9.0 to=11.8 fill=hatch detail="Residency steps down transient scratch at 2.5s / 20s with 0 goroutines"
  }

  idle: region "settled: 0 frames/sec" from=8.2 to=11.95 lanes=[input, go, comp]
}

input.click -> go.rebuild -> comp.springs -> gpu.draw1 style=signal
input.scroll -> comp.scrollStep -> gpu.draw2 style=signal

@step "1. Click rebuilds 1 dirty scope" focus=[input.click, go.rebuild, comp.springs, gpu.draw1] wires=[input.click->go.rebuild, go.rebuild->comp.springs, comp.springs->gpu.draw1] caption="A state-changing click wakes only the single dirty Go scope, then L1 steps springs and L0 presents."
@step "2. Scroll runs 100% in L1" focus=[input.scroll, go.asleep, comp.scrollStep, gpu.draw2] wires=[input.scroll->comp.scrollStep, comp.scrollStep->gpu.draw2] caption="Scrolling steps momentum and hit-testing entirely in L1 + L0 dirty rects while Go UI sleeps."
@step "3. Idle: 0 fps + residency trim" focus=[idle, gpu.trim] caption="Once channels settle, Etch draws 0 frames/sec and trims transient GPU scratch after idle."
```

::::

::::chapter
+++
title = "Only affected\nscopes rebuild"
lead = "When state or the environment changes, like toggling dark mode, only the scopes that read it re-run. Everything else keeps its nodes, layout, and GPU segments."
+++

```lineform
@title "Fine-Grained Scope Invalidation"

grid cols=4 col_gap=7.2 row_gap=1.2 align=stretch {
  root: box "Window" sub="root scope" col=1 row=1 row_span=5 align=center

  side: box "Sidebar" sub="memo, skipped" col=2 row=1
  tool: box "Toolbar" sub="reads the theme" col=2 row=2 accent
  edit: box "Editor" sub="left as it is" col=2 row=3 row_span=2 align=center
  stat: box "Status bar" sub="left as it is" col=2 row=5

  count: box "Counter" sub="reads count" col=3 row=3 accent
  rows: box "10,000 rows" sub="keyed list, kept" col=3 row=4 fill=hatch
  hover: box "Action button" sub="L1 Interactive" col=3 row=5 fill=dots

  env: box "Dark mode on" sub="an environment change" col=4 row=2
  set: box "count.Set(3)" sub="a state change" col=4 row=3
  leaf: box "Pointer hover" sub="L1 GPU lease" col=4 row=5
}

root#e -- [side#w, tool#w, edit#w, stat#w]
edit#e -- [count#w, rows#w]
stat#e -- hover#w

env#w -> tool#e "re-runs the scopes that read it" style=signal
set#w -> count#e "re-runs this scope" style=signal
leaf#w --> hover#e "GPU spring, no rebuild"

@step "Dark mode toggled" focus=[env, tool] caption="An environment change re-runs only Toolbar; Sidebar, Editor, 10,000 rows, and Status bar stay cached."
@step "count.Set(3)" focus=[set, count] caption="A state mutation re-runs only Counter; the 10,000-row keyed list beside it keeps its layout and GPU segments."
@step "Pointer hover" focus=[leaf, hover] caption="L1 Interactive leases a transient GPU spring on Action button — zero L2 Go rebuilds."
```

::::

::::chapter
+++
title = "Live reload\nthat keeps state"
lead = "Live mode keeps the window, GPU, and DevTools in a host process while your app runs beside it. Value tweaks patch in place; code changes build in the background and swap in with your state intact."
+++

```lineform
@title "Live Mode Hot Reload Timeline"

lanes size=[53, 0] {
  host: lane "Host" {
    proc: bar "Host process" sub="window, GPU, DevTools and saved state stay up all session" from=0 to=12 fill=solid
  }
  app: lane "Your app" {
    v1: bar "Your app" sub="keeps running while it builds" from=0 to=5.5
    v2: bar "New build" sub="same window, same state" from=6.5 to=12 accent
  }
  build: lane "Build" {
    go: bar "go build" sub="in the background" from=3.1 to=5.9 fill=hatch
  }
  edit: lane "You edit" {
    val: bar "Change a value" sub="padding 8 to 12" from=0.2 to=2.6
    code: bar "Change the code" sub="add a widget" from=3.1 to=5.3
    theme: bar "Change theme tokens" sub="colors, spacing" from=8.2 to=11.0
  }
}

app.v1 -> host.proc "frames" style=signal
app.v2 -> host.proc "frames" style=signal
edit.val -> app.v1 "patched in place" style=signal
edit.code -> build.go style=signal
build.go#e -> app.v2#s "swap" style=signal
app.v1#e --> app.v2#w "state"
edit.theme -> app.v2 "no rebuild" style=signal

@step "Value tweak (Tier 0)" focus=[edit.val, app.v1, host.proc] caption="Constant and padding tweaks patch directly into the running app with zero rebuild."
@step "Code edit and background build" focus=[edit.code, build.go, app.v1] caption="Structural edits trigger go build in the background while the old app keeps serving frames."
@step "Hot swap keeping state" focus=[build.go, app.v1, app.v2, host.proc] caption="The new binary swaps in against the same host window, GPU context, and saved state."
@step "Theme tokens hot-apply" focus=[edit.theme, app.v2, host.proc] caption="Design token changes re-skin the live UI immediately with no rebuild."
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
  { icon = "bot", title = "Agent guide", text = "The import map, hard invariants, and autonomous verification loop for coding agents.", to = "/agent-guide" },
  { icon = "book-open", title = "API reference", text = "Nested domain reference across all 34 public packages with decision matrices and option specs.", to = "/reference" },
]
+++
::

::::
