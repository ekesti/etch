+++
title = "AI Agent Guide"
nav_title = "Agent Guide"
description = "Operational reference for AI coding agents building and verifying Etch apps: canonical import map, anti-hallucination lookup, hard invariants, thread-safety matrix, and autonomous verification loop."
+++

# AI Agent Guide

Operational contract for coding agents writing and verifying **Etch** (`ekesti.dev/etch`) apps. Load this page, [`llms.txt`](https://github.com/ekesti/etch/blob/main/llms.txt), and [Package Map](./reference/packages.md) before reading task-specific guides.

## 1. Canonical Import Map

Never import `internal/*` (blocked by Go and `TestSemanticTierImportDAG`). Prefer `ekesti.dev/*` vanity paths.

```go [imports.go]
import (
	// Core app, retained UI, motion & headless testing
	"ekesti.dev/etch"           // App, Window, WindowOptions, NewFlyout, Screen, RunOnMain
	"ekesti.dev/etch/ui"        // Root, Ctx, Node, Scope, Memo, State[T], Layout, Visual, Channel, Canvas
	"ekesti.dev/etch/motion"    // SpringSpec/State, TweenSpec/State, TransitionSpec/State, ScrollSpec/State
	"ekesti.dev/etch/ui/uitest" // TestRoot, queries, input, virtual clock, MockFlyoutHost, goldens

	// L3 headless accessible widgets (public APIs only)
	"ekesti.dev/etch/kit/control"    // Button, Link, Checkbox, Switch, RadioGroup, Slider, Disclosure, Accordion, ObservedText, FormField, ColorPicker
	"ekesti.dev/etch/kit/edit"       // TextBuffer, TextInput, TextArea, NumberInput
	"ekesti.dev/etch/kit/collection" // Listbox, Select, Combobox, CommandPalette, Table, TreeView, TagInput, Sortable
	"ekesti.dev/etch/kit/nav"        // Tabs, Toolbar, Breadcrumb, Segmented
	"ekesti.dev/etch/kit/overlay"    // Dialog, AlertDialog, Sheet, Popover, Tooltip, Menu, AttachMenu, ContextMenu, Toaster
	"ekesti.dev/etch/kit/pane"       // SplitPane, Sidebar, PanelGroup, ScrollArea
	"ekesti.dev/etch/kit/focus"      // roving focus, selection models, typeahead, dismiss reasons

	// Graphics, geometry, SVG & native text shaping
	"ekesti.dev/etch/gfx/geom" // Point, Size, Insets, RectF, Transform2D
	"ekesti.dev/etch/gfx/gpu"  // ImageHandle, MaterialHandle, TextureHandle, ShaderAsset, MaterialDesc
	"ekesti.dev/etch/gfx/svg"  // Doc, Parse, Path, PathBuilder, StrokeStyle
	"ekesti.dev/etch/gfx/text" // System, Layout, DocLayout, Style (ui.TextStyle aliases text.Style)

	// Zero-CGO cross-platform system services & localization
	"ekesti.dev/etch/sys/clipboard" // text/HTML/image/file/MIME read, write, watch
	"ekesti.dev/etch/sys/dialog"    // Open, Save, SaveCopy, Message, Error
	"ekesti.dev/etch/sys/input"     // Key*, ModPrimary, Cursor*, AccessRole/States, TextInputState
	"ekesti.dev/etch/sys/locale"    // OS locale, preferred languages, change listeners
	"ekesti.dev/etch/sys/menu"      // SetAppMenu, NewMenu, MenuItem, Role*, accelerators
	"ekesti.dev/etch/sys/paths"     // Get(paths.AppData/UserData/Cache/Logs/Resources/Temp/Home)
	"ekesti.dev/etch/sys/proxy"     // OS & env HTTP/HTTPS/SOCKS5 proxy resolver (Resolve, FromRequest, Transport)
	"ekesti.dev/etch/sys/shell"     // Tray, notifications, deeplinks, single-instance, keychain, hotkeys
	"ekesti.dev/etch/sys/spelling"  // OS spell-check (macOS; no-op elsewhere)
	"ekesti.dev/etch/sys/theme"     // OS light/dark, accent, SetSource(System|Light|Dark)
	"ekesti.dev/etch/sys/transfer"  // Data, Item, TextData, URLData, FileData, Lazy
	"ekesti.dev/etch/sys/updater"   // Signed, resumable, delta-capable self-updates
	"ekesti.dev/etch/sys/watch"     // Recursive native OS file watcher (FSEvents, ReadDirectoryChangesW, inotify)
	"ekesti.dev/etch/i18n"          // compiled message catalogs, plurals, formatting, pseudo-l10n

	// OS escape hatches (compile safely as stubs on other OSes)
	"ekesti.dev/etch/native/macos"   // Dock, Vibrancy/Liquid Glass (SetWindowGlass), Metal/IOSurface
	"ekesti.dev/etch/native/windows" // DWM Mica/Acrylic, JumpList, ThumbBar, D3D12/DXGI shared textures
	"ekesti.dev/etch/native/linux"   // VulkanHandles, SupportsDMABuf, WithVulkanQueue
)
```

::callout
+++
type = "tip"
title = "Skip redundant gfx/text imports"
+++
Use `ui.TextStyle` instead of `text.Style` in UI code.
::

## 2. Anti-Hallucination Lookup

Do not invent React, Flutter, CSS, or Web API names.

| Avoid | Exact Etch 1.0 API | Notes |
| :--- | :--- | :--- |
| `ui.Row(c, child1, child2)` | `ui.Row(c).Body(func() { ... })` | Constructors mount immediately; children go in `.Body` (also chained directly after `.Bind().*` via `NodeBindings.Body`). |
| `ui.Textf(c, "%d", state)` | `ui.Textf(c, "%d", state.Get(c))` | Delegates to `ui.Text` (`fmt.Sprintf`), inherits `EnvTextStyle`/`EnvFg`, and never auto-unwraps `*State[T]`; use `control.ObservedText` for live L1 `Channel` text. |
| `ui.StyleSheet` / nested `Card(Elevated(ui.Col(c)))` | `ui.Col(c).Apply(cardStyle, elevated)` | Applies `func(ui.Node) ui.Node` modifiers left-to-right (skipping `nil`); pass package-level or non-capturing funcs in hot loops. |
| `h.Padding(...)` | `h.PadAll(dp)`, `h.PadXY(x, y)`, `h.PadTRBL(t, r, b, l)`, `h.Pad(ui.Edge{...})` | Also `h.PadStart` / `h.PadEnd` for RTL-aware padding. |
| `ui.OnUnmount(c, fn)` | `ui.Use[T](c, init...)` with `Dispose()` / `Close() error` | Runs deterministically in LIFO order on unmount or `Root.Detach()`. |
| `ui.RGB(r, g, b)` | `ui.RGBA(r, g, b, 1)`, `ui.Hex(0xRRGGBB)`, `ui.HexA(0xRRGGBBAA)` | Floats are `0..1`. Also `ui.ParseHex`, `ui.DisplayP3`, `ui.Oklch`. |
| `ui.Overlay(...)` | `h.Portal(ui.PortalOpts{...})`, `c.OpenFlyout(...)` | Prefer `kit/overlay` for accessible dialogs/menus/popovers. |
| `ui.Motion(...)` | `h.Animate(ui.Anim{...})`, `h.Interactive(ui.Interactive{...})`, `ui.Presence`, `ui.Spring`/`Transition`/`Tween` + `h.Bind()` / `ui.Mix` / `ShaderOpts.UniformChannels` | Implicit L1 visual/FLIP animation (optional selective `Props` mask), transient Hover/Press/Focus leases, L1 border/shadow `ui.Mix` & `Bind().ShadowOpacity`, L1 shader uniforms, and `h.Cache()` L0 static layer caching; use `control.ObservedText` or confine `Channel.Observe(c)` to a tiny `ui.Scope` only for layout/text/Draw. |
| `ui.TextSelect(...)` | `h.Selectable(opts ...ui.SelectableOpts)` | Method on `ui.Node`. |
| `etch.Flyout` type | `etch.NewFlyout(etch.FlyoutOptions{...}) (*etch.Window, error)` | L2 in-root equivalent: `c.OpenFlyout(...) *ui.Flyout`. |
| `WindowProps.StateKey` | `etch.WindowOptions.StateKey` | Persists bounds/maximized state via `SetWindowStateStore`. |
| `transfer.NewData(...)` | `transfer.New(items...)` | Helpers: `TextData`, `URLData`, `FileData`. |
| `input.KeyArrowDown`/`Up`/`Left`/`Right` | `input.KeyDown`, `input.KeyUp`, `input.KeyLeft`, `input.KeyRight` | Also `input.KeyEnter`, `input.KeyEscape`. |
| `*.etch.mat` | `*.etch.wgsl` | Compiled ahead-of-time via `go tool etch shaders`. |
| `etch init` | `go mod init` + `go get ekesti.dev/etch` + `go get -tool ekesti.dev/etch/cmd/etch` | 13 CLI commands: `dev`, `ctl`, `trace`, `build`, `keygen`, `shaders`, `icon`, `sign`, `notarize`, `package`, `i18n`, `version`, `completion`. |
| `ui.Dispatch(fn)` / `ui.Post(fn)` | `(*ui.State[T]).Set`/`Update`/`Touch`, `(*ui.Ref).Focus`/`Blur`/`ScrollIntoView`/`RequestDraw`, `(*ui.Root).Post(fn)`, `etch.RunOnMain(fn)` | Or scoped async work via `ui.Task(c, key, fn)` / `ui.UseAsync(c, key, fn, opts...)` and deadlines via `c.WakeAfter(delay)`. |
| `tv.DumpTree()` | `tv.Root().Dev().TreeSnapshot()` (`[]ui.DevNodeInfo`) | Also `tv.AccessTree()` for accessibility assertions. |
| Linux X11 / `Xvfb` | Wayland (`WAYLAND_DISPLAY`) | Headless Linux CI must use `ui/uitest`. |
| `ETCH_BACKEND` / `ETCH_SOFTWARE` | `uitest.BackendSoftware` | Or `go tool etch ctl screenshot --backend software`. |

## 3. Hard Invariants and Silent-Bug Traps

These compile cleanly yet silently misbehave or deadlock if violated:

| Invariant | Trap | Required Pattern |
| :--- | :--- | :--- |
| `ui.Pct` | Fraction in `[0, 1]` (`Pct(50)` = 5000%) | Pass `ui.Pct(0.5)` for 50%. |
| `Shrink` default | Flex `Shrink` defaults to `0` (unlike CSS `1`) | Add `.Shrink(1)` on children that must compress. |
| Flex 0px collapse | `Fill`/`Flex` start at `mMin = 0` and inherit `shrink = flex` | Add `.MinW(...)` / `.MinH(...)` under contention. |
| Grid indices & alignment | `GridPlacement(colStart, rowStart, colSpan, rowSpan)` is **1-based**; `AlignAuto` (zero) stretches in `Grid` | `0` means auto; use `1` for first track; pass `ui.AlignStart` explicitly when you want start alignment in `Grid`. |
| `ui.Visual` value | `ui.Node` mutates in place; `ui.Visual` & `ui.PresenceVisual` are immutable values | Always assign returns (`s = s.Bg(...)`, `p = p.Opacity(0)`). |
| Zero vs clear | `ui.Color{}` means unset/inherit (`IsZero() == true`) | Use `ui.Transparent()` for explicit clear. |
| Clip vs radius | `.Radius(...)` does **not** clip children (`.Scroll()` clips rect only) | Add `.Clip(ui.ClipRounded)`. |
| Scrollport `1e6` | Inside `.Scroll()`, scroll-axis size is **`scrollUnbounded = 1e6` DIP** | Bound the scroll container; give children intrinsic/fixed scroll-axis sizes. |
| `Get` vs `Peek` | `Get(c)` subscribes scope; conditional hooks shift slots | `Get(c)` in narrow `ui.Scope`; `Peek()` in handlers; embed widget fields in one `ui.Use[state](c)` or wrap conditional hooks in `ui.Key`. (`c.WakeAfter` is non-positional.) |
| `State.Update` lock | Re-entering `s` (`Get`/`Peek`/`Set`/`Update`/`Touch`) inside `s.Update(fn)` deadlocks | Prefer `s.Update(fn)` over non-atomic `s.Set(s.Peek()+1)` for atomic read-modify-write; keep `fn` fast and never touch `s` inside `fn`. |
| `Node.Apply` closures | Capturing closures inside tight 1000-row `For`/`ForN` loops allocate per row | Pass package-level or non-capturing `func(ui.Node) ui.Node` modifiers in hot loops (`0 allocs/op`); use capturing helpers only outside hot loops. |
| `Scope` vs `Memo` | `Memo[P](c, props, fn)` skips `fn` when `props == prevProps` and reactive reads are clean | Pass a named function (`ui.Memo(c, props, Sidebar)`) for 0 closure allocs, or use `ui.Scope(c, fn)` for inline closures. `c.Env()`/`TextScale()`/`HighContrast()`/`Viewport()`/`Scale()` auto-subscribe. |
| `*ui.Ref` queries | `Ref.IsFocused(c)` / `IsFocusVisible(c)` / `FocusWithin(c)` take `c *ui.Ctx` | Pass `c` during build for O(1) targeted focus subscription, or `nil` in handlers. Commands (`Focus`/`Blur`/`ScrollIntoView`/`RequestDraw`) are goroutine-safe. Never store `*ui.Ctx`/`ui.Node`. |
| `ui.For` and `ui.ForN` | Comparable `T` in `ui.For` auto-diffs `item != prevItem` in O(1); non-comparable `T` and `ui.ForN` rebuild on parent rebuild | Use value structs, `*ui.State[T]`, or `Provide` for mutable row data; use `ui.ForN` with `ForOpts{UniformExtent, Overscan}` for index-addressed 100k+ lists. |
| `WithSoftware` cap | Inline closures leak `shaderAssetSlots` (hard cap `65,535`) | Pass a package-level function. Debug GPU drops with `etch ctl xray`/`pixel`, `ETCH_VK_VALIDATION=1`, `ETCH_D3D12_DEBUG=1`. |
| UTF-16 vs runes | `gfx/text`/`ui.RichText` use runes; IME uses **UTF-16** code units | Convert explicitly at `sys/input.TextInputClient` boundaries. |
| Lifecycle and panics | No `NewWindow` before `WhenReady`; `OpenFlyout` returns `nil` in `uitest` without `EnableFlyouts()` | Call `tv.EnableFlyouts()` in flyout tests; call `root.WaitTasks(ctx)` in `OnWillQuit`/`OnQuit`. `App.Exit` skips quit hooks. |
| CGO and codegen | Raw `go build`/`go test` skip shader/i18n codegen; `-race` needs `CGO_ENABLED=1` | Run `go tool etch shaders` / `i18n gen` after edits; default builds use `CGO_ENABLED=0`. |

### Thread-Safety Matrix

| Context | Safe Directly | Marshal / Forbidden |
| :--- | :--- | :--- |
| Background goroutine | `(*ui.State[T]).Peek`/`Set`/`Update`/`Touch`, `(*ui.Ref).Focus`/`Blur`/`ScrollIntoView`/`RequestDraw`, `(*ui.ScrollState).Offset`/`ScrollTo`/`AnimateTo`/`ScrollBy`/`ApplyScroll`/`ContentSize`/`ViewportSize`, `(*ui.Root).Post`/`RequestFrame`/`UploadImage*`/`DeleteImage`/`Register*`/`Update*`/`Delete*`/`UseShader`/`ActiveTasks`/`WaitTasks`, `(*text.System).*`, `etch.RunOnMain`, `sys/*` | `*ui.Ctx`, `ui.Node`, `ui.Channel`, reactive `ui.Color`, `*ui.Canvas`, any method taking `c *ui.Ctx` (`State.Get(c)`, `Ref.IsFocused(c)`/`IsFocusVisible(c)`/`FocusWithin(c)`), re-entering `s` inside `(*ui.State[T]).Update(fn)`, `(*ui.Ref).Bounds`/`Key`, `(*ui.Root).Blur`/`FocusedKey`/`SyncTextInput` |
| Before `etch.App.Run()` | `etch.App.SetName`, `etch.App.WhenReady`, `ui.New`, `ui.NewState`, `menu.SetAppMenu`, `log.SetOutput` | `etch.NewWindow` (use `WhenReady`), `root.UploadImage` before attaching `root.Content()` (`errViewNotAttached`) |

## 4. Autonomous Verification Loop

```lineform
@title "Autonomous Verification Loop"

row gap=2.4 align=center {
  edit: box "Edit" sub="go · wgsl · json" detail="Edit Go UI code, WGSL shaders, or i18n catalogs"
  s1: box "Codegen & Build" sub="CGO_ENABLED=0" fill=hatch detail="go tool etch shaders, i18n gen, and pure-Go build"
  s2: box "ui/uitest" sub="Noop · SW · -race" accent detail="Headless logic, layout, golden, and race tests"
  s3: box "etch ctl" sub="audit · warnings" fill=grid detail="Live inspection, pixel probes, and DevWarning audit"
  done: chip "Ship" accent detail="Verified build, tests, and live probes pass"
}

edit::e -> s1::w style=signal
s1::e -> s2::w style=signal
s2::e -> s3::w style=signal
s3::e -> done::w style=signal

s1::s --> edit::s "compile / codegen" curve=smooth
s2::s --> edit::s "assert / race" color=red curve=smooth
s3::s --> edit::s "layout / pixel / jank" curve=smooth
```

::::steps
:::step{title="Stage 1: Codegen and Compile"}
```sh [stage1-build.sh]
# Once per module: go get -tool ekesti.dev/etch/cmd/etch
go tool etch shaders                             # after editing *.etch.wgsl
go tool etch i18n check && go tool etch i18n gen # after editing locales/*.json
CGO_ENABLED=0 go build ./...
```
:::

:::step{title="Stage 2: Headless ui/uitest"}
Use `uitest.BackendNoop` for logic/layout/a11y and `uitest.BackendSoftware` for visual parity and goldens (no display server required). Key helpers: `ClickTestID`, `TypeInto`, `PressKey`, `SetDark`, `SetRTL`, `EnableFlyouts`, `WaitTasks`.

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
```sh [stage3-probe.sh]
go tool etch dev --live ./cmd/myapp &
# Or standalone: ETCH_PROBE_ADDR=127.0.0.1:0 ETCH_PROBE=default go run ./cmd/myapp &

go tool etch ctl --json --no-color sessions
go tool etch ctl --json --no-color --timeout 20s --addr "$ADDR" chain \
  'input click --test-id open-settings' \
  'wait_idle_ms 3000' \
  'audit layout' \
  'audit idle' \
  'warnings' \
  'screenshot --out /tmp/check.png'

go tool etch ctl --json --no-color --addr "$ADDR" status   # includes warnings_count, warning_codes, top_warning
go tool etch ctl --json --no-color --addr "$ADDR" perf     # P50/P95/max + warnings_count
go tool etch ctl --json --no-color --addr "$ADDR" tree --depth 4
go tool etch ctl --json --no-color --addr "$ADDR" warnings
go tool etch ctl --json --no-color --addr "$ADDR" pixel 180 120
go tool etch ctl --json --no-color --addr "$ADDR" jank bundle 3
```
:::
::::
