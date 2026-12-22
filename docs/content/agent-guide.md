+++
title = "AI Agent Guide"
nav_title = "Agent Guide"
description = "Operational contract for AI coding agents building and verifying Etch apps: canonical import map, execution-tier chooser, anti-hallucination lookup, lifetime boundary, hard invariants, and autonomous verification loop."
+++

# AI Agent Guide

Operational contract for AI coding agents writing, debugging, and verifying **Etch** (`ekesti.dev/etch`) apps :badge[CGO_ENABLED=0]{variant="accent"} :badge[Wayland-only Linux]{variant="warning"}.

Etch is an **agent-first framework**: human-oriented **Guides** (`/guides/*`) teach architecture, visual mental models, and walkthroughs, while the **nested API Reference** (`/reference/*`) provides exhaustive types, option fields, defaults, decision matrices, and verification hooks split into six domains (`core`, `motion`, `kit`, `graphics`, `platform`, `tooling`). Load this page, [`llms.txt`](https://github.com/ekesti/etch/blob/main/llms.txt), and the [Package Map](/reference/packages), then read only the exact `/reference/<domain>/<topic>` page for your task.

## 1. Canonical Import Map

Never import `internal/*` (blocked by Go and `TestSemanticTierImportDAG`). Never import root `ekesti.dev/etch` from `kit/*` or `ui/uitest`. Always use `ekesti.dev/*` vanity paths.

```go [imports.go]
import (
	// Core app, retained UI, motion & headless testing
	"ekesti.dev/etch"           // App, Window, WindowOptions, NewFlyout, Screen, RunOnMain
	"ekesti.dev/etch/ui"        // Root, Ctx, Node, Scope, Memo, State[T], Layout, Visual, Channel, Canvas
	"ekesti.dev/etch/motion"    // SpringSpec/State, TweenSpec/State, TransitionSpec/State, ScrollSpec/State
	"ekesti.dev/etch/ui/uitest" // TestRoot, queries, input, virtual clock, MockFlyoutHost, goldens

	// L3 headless accessible widgets (public APIs only — zero internal/* or root etch)
	"ekesti.dev/etch/kit/control"    // Button, Link, Checkbox, Switch, RadioGroup, Slider, Disclosure, Accordion, ObservedText, FormField, ColorPicker, Calendar, DatePicker
	"ekesti.dev/etch/kit/edit"       // TextBuffer, TextInput, TextArea, NumberInput
	"ekesti.dev/etch/kit/collection" // Listbox, Select, Combobox, CommandPalette, Table, TreeView, TagInput, Sortable
	"ekesti.dev/etch/kit/nav"        // Tabs, Toolbar, Breadcrumb, Segmented
	"ekesti.dev/etch/kit/overlay"    // Dialog, AlertDialog, Sheet, Popover, HoverCard, Tooltip, Menu, AttachMenu, ContextMenu, MenuBar, Toaster
	"ekesti.dev/etch/kit/pane"       // SplitPane, Sidebar, PanelGroup, ScrollArea
	"ekesti.dev/etch/kit/focus"      // RovingController, SelectionModel, Typeahead, HoverDelayGroup, DismissReason

	// Graphics, geometry, SVG & native text shaping
	"ekesti.dev/etch/gfx/geom" // Point, Size, Insets, RectF, Transform2D
	"ekesti.dev/etch/gfx/gpu"  // ImageHandle, MaterialHandle, TextureHandle, ShaderAsset, MaterialDesc, ExternalTextureDesc
	"ekesti.dev/etch/gfx/svg"  // Doc, Parse, Path, PathBuilder, StrokeStyle
	"ekesti.dev/etch/gfx/text" // System, Layout, DocLayout, Style (ui.TextStyle aliases text.Style)

	// Zero-CGO cross-platform system services & localization (13 sys/* + i18n)
	"ekesti.dev/etch/sys/clipboard" // text/HTML/image/file/MIME read, write, watch
	"ekesti.dev/etch/sys/dialog"    // Open, Save, SaveCopy, Message, Error
	"ekesti.dev/etch/sys/input"     // Key*, KeyCode*, ModPrimary, Cursor*, AccessRole/States, TextInputState
	"ekesti.dev/etch/sys/locale"    // OS locale, preferred languages, change listeners
	"ekesti.dev/etch/sys/menu"      // SetAppMenu, NewMenu, MenuItem, Role*, accelerators
	"ekesti.dev/etch/sys/paths"     // Get(paths.AppData/UserData/Cache/Logs/Resources/Temp/Home)
	"ekesti.dev/etch/sys/proxy"     // OS & env HTTP/HTTPS/SOCKS5 proxy resolver (Resolve, FromRequest, Transport)
	"ekesti.dev/etch/sys/shell"     // Tray, notifications, deeplinks, single-instance, keychain, hotkeys
	"ekesti.dev/etch/sys/spelling"  // OS spell-check (macOS; no-op elsewhere)
	"ekesti.dev/etch/sys/theme"     // OS light/dark, accent, SetSource(System|Light|Dark)
	"ekesti.dev/etch/sys/transfer"  // Data, Item, TextData, URLData, FileData, Lazy (0 module imports)
	"ekesti.dev/etch/sys/updater"   // Signed, resumable, delta-capable self-updates
	"ekesti.dev/etch/sys/watch"     // Recursive native OS file watcher (FSEvents, ReadDirectoryChangesW, inotify)
	"ekesti.dev/etch/i18n"          // compiled message catalogs, plurals, formatting, pseudo-l10n

	// OS escape hatches (compile safely as stubs on other OSes)
	"ekesti.dev/etch/native/macos"   // Dock, Vibrancy/Liquid Glass (SetWindowGlass), Metal/IOSurface
	"ekesti.dev/etch/native/windows" // DWM Mica/Acrylic, JumpList, ThumbBar, D3D12/DXGI shared textures
	"ekesti.dev/etch/native/linux"   // VulkanHandles, SupportsDMABuf, WithVulkanQueue
)
```

::callout{type="tip" title="Skip redundant gfx/text imports"}
Use `ui.TextStyle` instead of importing `gfx/text` in ordinary UI code. Remember that `Caps`, `RDGCompiler`, `Renderer`, and `FrameStats` live in `internal/gfx/gpu` (not public `gfx/gpu`).
::

## 2. Execution Tier Chooser

Before writing UI or motion code, pick the lowest execution tier that solves the problem so animations never wake L2 unnecessarily and static surfaces reuse cached GPU work:

```lineform
@title "L1 vs. L2 vs. L0 Execution Tier Decision Flow"

col gap=1.3 align=center {
  q1: diamond "Hover, press, focus ring,\nFLIP, scroll, or GPU prop?"
  row gap=2.0 align=stretch {
    l1: box "L1 · ChannelBank (0 L2 rebuilds)" sub="Interactive · Animate · Bind · Scroll" color=green accent detail="Runs at display refresh rate in internal/rt; zero idle channels for Interactive/Animate"
    q2: diamond "Static complex subtree,\nshader, or video surface?"
  }
  row gap=2.0 align=stretch {
    l2: box "L2 · ui.Scope / Memo / State" sub="State.Get · ObservedText · <=20-node leaf" color=blue detail="Rebuilds only subscribed scopes; never call Channel.Observe in root or >20-node scopes"
    l0: box "L0 · Cache / WGSL / Texture" sub="CacheLayer · CacheScaled · *.etch.wgsl" color=magenta fill=hatch detail="64-entry LRU cache ([0.5x, 2.0x] CacheScaled); AOT WGSL; zero-copy GPU textures"
  }
}

q1#w -> l1#n "yes" style=signal color=green
q1#e -> q2#n "no"
q2#w -> l2#n "no (data / layout)" style=signal color=blue
q2#e -> l0#n "yes (pixels / GPU)" style=signal color=magenta
```

See [Motion Reference](/reference/motion), [Roots and State Reference](/reference/core/roots-scopes-and-state), and [External Textures and Backends Reference](/reference/graphics/external-textures-and-backends) for exact thresholds.

## 3. Anti-Hallucination Lookup

Do not invent React, Flutter, CSS, or Web API names.

| Avoid | Exact Etch 1.0 API | Notes |
| :--- | :--- | :--- |
| `ui.Row(c, child1, child2)` | `ui.Row(c).Body(func() { ... })` | Constructors mount immediately; children go in `.Body` (also chained directly after `.Bind().*` via `NodeBindings.Body`). |
| `ui.Textf(c, "%d", state)` | `ui.Textf(c, "%d", state.Get(c))` | Delegates to `ui.Text` (`fmt.Sprintf`), inherits `EnvTextStyle`/`EnvFg`, and never auto-unwraps `*State[T]`; use `control.ObservedText` for live L1 `Channel` text. |
| `ui.StyleSheet` / nested wrappers | `ui.Col(c).Apply(cardStyle, elevated)` | Applies `func(ui.Node) ui.Node` modifiers left-to-right (skipping `nil`); pass package-level or non-capturing funcs in hot loops. |
| `h.Padding(...)` | `h.PadAll(dp)`, `h.PadXY(x, y)`, `h.PadTRBL(t, r, b, l)`, `h.Pad(ui.Edge{...})` | Also `h.PadStart` / `h.PadEnd` for RTL-aware padding. |
| `ui.OnUnmount(c, fn)` | `ui.Use[T](c, init...)` with `Dispose()` / `Close() error` | Runs deterministically in LIFO order on unmount or `Root.Detach()`. |
| `ui.RGB(r, g, b)` | `ui.RGBA(r, g, b, 1)`, `ui.Hex(0xRRGGBB)`, `ui.HexA(0xRRGGBBAA)` | Floats are `0..1`. Also `ui.ParseHex`, `ui.DisplayP3`, `ui.Oklch`. |
| `ui.Overlay(...)` | `h.Portal(ui.PortalOpts{...})`, `c.OpenFlyout(...)` | Prefer [`kit/overlay`](/reference/kit/overlay) for accessible dialogs/menus/popovers. |
| `ui.Motion(...)` | `h.Animate(ui.Anim{...})`, `h.Interactive(ui.Interactive{...})`, `ui.Presence`, `ui.Spring`/`Transition`/`Tween` + `h.Bind()` / `ui.Mix` / `ShaderOpts.UniformChannels` | `Anim.Props` defaults to `AnimVisual` (opt into `AnimPos`/`AnimSize` for 2D FLIP). `Bind().Width`/`Height` are visual-only. Use `control.ObservedText` or a `<= 20`-node `ui.Scope` for `Channel.Observe(c)`. |
| `ui.TextSelect(...)` | `h.Selectable(opts ...ui.SelectableOpts)` | Method on `ui.Node`. |
| `etch.Flyout` type | `etch.NewFlyout(etch.FlyoutOptions{...}) (*etch.Window, error)` | L2 in-root equivalent: `c.OpenFlyout(...) *ui.Flyout`. |
| `WindowProps.StateKey` | `etch.WindowOptions.StateKey` | Persists bounds/maximized state via `SetWindowStateStore`. |
| `transfer.NewData(...)` | `transfer.New(items...)` | Helpers: `TextData`, `URLData`, `FileData`. |
| `input.KeyArrowDown`/`Up`/`Left`/`Right` | `input.KeyDown`, `input.KeyUp`, `input.KeyLeft`, `input.KeyRight` | Also `input.KeyEnter`, `input.KeyEscape`. |
| `*.etch.mat` | `*.etch.wgsl` | Compiled ahead-of-time via [`go tool etch shaders`](/reference/tooling/cli#etch-shaders). |
| `etch init` | `go mod init` + `go get ekesti.dev/etch` + `go get -tool ekesti.dev/etch/cmd/etch` | 13 CLI commands: `dev`, `ctl`, `trace`, `build`, `keygen`, `shaders`, `icon`, `sign`, `notarize`, `package`, `i18n`, `version`, `completion`. |
| `ui.Dispatch(fn)` / `ui.Post(fn)` | `(*ui.State[T]).Set`/`Update`/`Touch`, `(*ui.Ref).Focus`/`Blur`/`ScrollIntoView`/`RequestDraw`, `(*ui.Root).Post(fn)`, `etch.RunOnMain(fn)` | Or scoped async work via `ui.Task(c, key, fn)` / `ui.UseAsync(c, key, fn, opts...)` and deadlines via `c.WakeAfter(delay)`. |
| `tv.DumpTree()` | `tv.Root().Dev().TreeSnapshot()` (`[]ui.DevNodeInfo`) | Also `tv.AccessTree()` for accessibility assertions. |
| Linux X11 / `Xvfb` | Wayland (`WAYLAND_DISPLAY`) | Headless Linux CI must use [`ui/uitest`](/reference/tooling/uitest) (`BackendNoop` or `BackendSoftware`). |
| `ETCH_BACKEND` / `ETCH_SOFTWARE` | `uitest.BackendSoftware` | Or `go tool etch ctl screenshot --backend software`. |

## 4. Hard Invariants and Silent-Bug Traps

These compile cleanly yet silently misbehave, warn, or deadlock if violated:

| Invariant | Trap | Required Pattern |
| :--- | :--- | :--- |
| `ui.Pct` | Fraction in `[0, 1]` (`Pct(50)` = 5000%) | Pass `ui.Pct(0.5)` for 50%. |
| `Shrink` default | Flex `Shrink` defaults to `0` (unlike CSS `1`) | Add `.Shrink(1)` on children that must compress (truncated horizontal `ui.Text` auto-shrinks `1`). |
| Flex 0px collapse | `Fill`/`Flex` start at `MinW`/`MinH = 0` and inherit `shrink = flex` | Add `.MinW(...)` / `.MinH(...)` under contention. |
| Grid indices and alignment | `GridPlacement(colStart, rowStart, colSpan, rowSpan)` is **1-based**; `AlignAuto` stretches in `Grid` | `0` means auto; use `1` for first track; pass `ui.AlignStart` explicitly when you want start alignment in `Grid`. |
| `ui.Visual` value | `ui.Node` mutates in place; `ui.Visual` and `ui.PresenceVisual` are immutable values | Always assign returns (`s = s.Bg(...)`, `p = p.Opacity(0)`). |
| Zero vs clear | `ui.Color{}` means unset/inherit (`IsZero() == true`) | Use `ui.Transparent()` for explicit clear. |
| Clip vs radius | `.Radius(...)` does **not** clip children (`.Scroll()` clips rect only) | Add `.Clip(ui.ClipRounded)` (honors `CornerStyle`, default `CornerContinuous` G2 squircle). |
| Scrollport `1e6` | Inside `.Scroll()`, scroll-axis size is **`scrollUnbounded = 1e6` DIP** | Bound the scroll container; give children intrinsic/fixed scroll-axis sizes (never `Fill`/`Pct`/`Spacer` on scroll axis). |
| Quiet pointer focus | Pointer clicks/hover-switches must not flash keyboard focus rings | Pointer focus sets `FocusVisible == false`; pass `ref.Focus(ui.FocusOpts{Quiet: true})` for pointer-driven transfers and `roving.SetActive(idx)` when `PreserveFocus` is set. |
| `State.Update` lock | Re-entering `s` (`Get`/`Peek`/`Set`/`Update`/`Touch`) inside `s.Update(fn)` deadlocks | Prefer `s.Update(fn)` over non-atomic `s.Set(s.Peek()+1)`; keep `fn` fast and never touch `s` inside `fn`. |
| `Get` vs `Peek` and hooks | `Get(c)` subscribes scope; conditional `ui.Use` hooks shift slots | Call `Get(c)` in narrow `ui.Scope`, `Peek()` in handlers; embed fields in one `ui.Use[state](c)` or wrap conditional hooks in `ui.Key`. |
| `Scope`, `Memo`, `For`, `ForN` | Capturing changing parent locals in `ui.Memo` causes stale UI; pointer `*Item` in `ui.For` compares equal by pointer identity | Pass named functions to `ui.Memo`; never key `ui.For` by slice index; use value structs or `*State[T]` for mutable rows; use `ui.ForN` for 100k+ index-addressed lists. |
| `Node.Apply` and `WithSoftware` | Capturing closures allocate per row; inline `WithSoftware` closures leak `shaderAssetSlots` (cap `65,535`) | Pass package-level or non-capturing functions in hot loops and `WithSoftware`. |
| Glyph scaling and layer cache | Scaling text `> 1.5x` or rotating switches to Slug vectors; `CacheScaled` reuses bitmaps within `[0.5x, 2.0x]` (64-entry LRU) | Keep axis-aligned text `<= 1.5x` for native OS font-smoothed bitmaps; nested children of non-memoryless offscreen RTs never lower as TBDR memoryless. |
| UTF-16 vs runes | `gfx/text` and `ui.RichText` use runes; IME uses **UTF-16** code units | Convert explicitly at `sys/input.TextInputClient` boundaries (`UTF16Len`, `UTF16ByteOffset`). |
| Lifecycle and codegen | No `NewWindow` before `WhenReady`; `OpenFlyout` returns `nil` in `uitest` without `EnableFlyouts()`; raw `go build` skips codegen | Call `tv.EnableFlyouts()` in flyout tests; call `root.WaitTasks(ctx)` in `OnWillQuit`/`OnQuit`; run `go tool etch shaders` / `i18n gen` after edits. |

### Build-Pass Scratch vs. Goroutine-Safe Boundary

Every `ui.Node` is a 16-byte stack handle holding a transient `*ui.Ctx` pointer — never capture `*ui.Ctx`, `ui.Node`, `ui.Channel`, reactive `ui.Color`, or `*ui.Canvas` outside the synchronous build pass. Cross-thread interaction flows exclusively through thread-safe retained controllers or explicit main-thread marshaling (see [API Reference Conventions](/reference)):

```lineform
@title "Build-Pass Scratch vs. Goroutine-Safe Boundary"

col gap=2.8 align=center {
  row gap=1.6 align=stretch {
    bg: record "Any Goroutine (Thread-Safe)" color=green detail="Retained controllers safe to call from background workers" {
      "*ui.State[T]": "Peek, Set, Update, Touch" badge="SYNC"
      "*ui.Ref": "Focus, Blur, Scroll, Draw" badge="POST"
      "*ui.ScrollState": "Offset, ScrollTo, AnimateTo" badge="SYNC"
      "*ui.Root / etch": "Post, RunOnMain" badge="POST"
      "sys/*": "Thread-safe OS APIs" badge="SAFE"
    }
    ephem: record "UI Build Pass Only (Scratch)" color=yellow fill=hatch detail="Stack/build-pass values — invalid as soon as the build callback returns" {
      "*ui.Ctx, ui.Node": "16 B handle (no store)" badge="TEMP"
      "ui.Channel": "Active build only" badge="TEMP"
      "Reactive Color": "20-bit colorExprs" badge="TEMP"
      "Get(c), IsFocused(c)": "Subscribes Scope" badge="UI"
      "*ui.Canvas": "Draw / DrawOver only" badge="UI"
    }
  }
  bridge: box "Main-Thread Event Loop (runtime.LockOSThread)" sub="Drains asyncDirtyScopes, Root.Post, and RunOnMain\nbefore running synchronous buildDirty()" size=[34, 4.4] accent
}

bg#s -> bridge#w "enqueue / post\n(goroutine-safe)" style=signal color=green
bridge#e -> ephem#s "synchronous\nbuildDirty()" style=signal accent
```

## 5. Autonomous Verification Loop

Never claim a UI change works without running headless tests and live inspection. The loop below verifies pure-Go compilation, layout/parity/warnings under `ui/uitest`, and live GPU/idle probes via `go tool etch ctl --json`:

```lineform
@title "Autonomous Verification Loop"

row gap=1.6 align=center {
  loop: group "Autonomous Edit-Verify Loop" border=dashed padding=1.0 {
    grid cols=2 col_gap=1.6 row_gap=3.2 align=stretch {
      edit: box "1. Edit" row=1 col=1 sub="Go · WGSL · i18n\nsource edits" size=[9.2, 3.8] detail="Modify Go UI code, *.etch.wgsl shaders, or locales/*.json"
      s3: box "4. etch ctl --json" row=1 col=2 sub="wait-idle · audit\nwarnings · probes" size=[9.2, 3.8] fill=grid detail="Live inspection, interactive_leases check, pixel probes, and screenshots"
      s1: box "2. Codegen & Build" row=2 col=1 sub="CGO_ENABLED=0\nshaders · i18n gen" size=[9.2, 3.8] fill=hatch detail="go tool etch shaders, i18n gen, and pure-Go build"
      s2: box "3. ui/uitest" row=2 col=2 sub="BackendNoop · SW\ngo test -race" size=[9.2, 3.8] accent detail="Headless logic, layout, DevWarnings, golden, and race tests"
    }
  }
  done: chip "5. Ship" sub="0 warnings · parity\nclean live probes" size=[8.8, 4.0] color=green accent detail="Verified build, tests, zero warnings, and clean live probes"
}

loop.edit#s -> loop.s1#n style=signal
loop.s1#e -> loop.s2#w style=signal
loop.s2#n -> loop.s3#s style=signal accent
loop.s3#w -> loop.edit#e "fail / jank" color=red style=dashed
loop.s3#e -> done#w "0 warnings" style=signal color=green
```

::::steps
:::step{title="Stage 1: Codegen and Pure-Go Compile"}
```sh [stage1-build.sh]
# Once per module: go get -tool ekesti.dev/etch/cmd/etch
go tool etch shaders                             # after editing *.etch.wgsl
go tool etch i18n check && go tool etch i18n gen # after editing locales/*.json
CGO_ENABLED=0 go build ./...
```
:::

:::step{title="Stage 2: Headless ui/uitest"}
Use `uitest.BackendNoop` for logic/layout/a11y and `uitest.BackendSoftware` for visual parity and goldens (no display server or `Xvfb` required). See [`ui/uitest` Reference](/reference/tooling/uitest) and [Diagnostics Reference](/reference/tooling/diagnostics) for all 8 `DevWarning` codes.

::code-group
```go [feature_flow_test.go]
package myapp_test

import (
	"testing"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestFeatureFlow(t *testing.T) {
	count := ui.NewState(0)

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().PadAll(12).Gap(8).Body(func() {
			ui.Textf(c, "Count: %d", count.Get(c)).FontSize(14).TestID("count")
			ui.Box(c).Size(ui.Px(120), ui.Px(36)).Bg(ui.Hex(0x2563EB)).Focusable().
				TestID("inc").
				Access(ui.Access{Role: input.RoleButton, Label: "Increment", TestID: "inc"}).
				OnClick(func(*ui.InputEvent) { count.Update(func(n int) int { return n + 1 }) }).
				Body(func() { ui.Text(c, "Increment", ui.TextStyle{Size: 14}) })
		})
	}, uitest.TestRootOpts{
		Width:   360,
		Height:  200,
		Scale:   1,
		Backend: uitest.BackendSoftware,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	t.Cleanup(tv.Close)

	tv.StepFrame(0)
	tv.ClickTestID(t, "inc")
	tv.Settle()

	if got := tv.MustFindByTestID(t, "count").Text; got != "Count: 1" {
		for _, n := range tv.Root().Dev().TreeSnapshot() {
			t.Logf("id=%d kind=%s testid=%q bounds=%v text=%q", n.ID, n.Kind, n.TestID, n.Bounds, n.Text)
		}
		t.Fatalf("got %q, want %q", got, "Count: 1")
	}

	tv.AssertNoDevWarnings(t)
	tv.AssertAuditRebuildParity(t, 0)
	// ETCH_UPDATE_GOLDENS=1 to update; ETCH_GOLDEN_DIFF_DIR=/tmp/diffs for diffs:
	// tv.AssertGolden(t, "testdata/feature_flow.png", 0.0)
}
```

```sh [stage2-test.sh]
CGO_ENABLED=0 go test ./...
CGO_ENABLED=1 go test -race ./...
```
::
:::

:::step{title="Stage 3: Live Probing via go tool etch ctl --json"}
Use `wait-idle:<dur>` inside `chain` to block until active channels, `interactive_leases`, dirty scopes, tasks, and timers settle, then audit layout, idle blockers, and `DevWarning` codes (see [`etch ctl` Reference](/reference/tooling/ctl)):

```sh [stage3-probe.sh]
go tool etch dev --live ./cmd/myapp &
# Or standalone: ETCH_PROBE_ADDR=127.0.0.1:0 ETCH_PROBE=default go run ./cmd/myapp &

go tool etch ctl --json --no-color sessions
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id open-settings' \
  'wait-idle:3s' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out /tmp/check.png'

go tool etch ctl --json --no-color --addr "$ADDR" status   # includes warnings_count, warning_codes, top_warning
go tool etch ctl --json --no-color --addr "$ADDR" perf     # P50/P95/max + warnings_count
go tool etch ctl --json --no-color --addr "$ADDR" xray     # item_count, cull_mode, active_channels, active_interactive_leases, memoryless_depth
go tool etch ctl --json --no-color --addr "$ADDR" tree --depth 4
go tool etch ctl --json --no-color --addr "$ADDR" pixel 180 120
go tool etch ctl --json --no-color --addr "$ADDR" jank bundle 3
```
:::
::::
