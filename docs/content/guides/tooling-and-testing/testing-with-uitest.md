+++
title = "Testing with ui/uitest"
nav_title = "Testing with ui/uitest"
description = "Deterministic headless UI testing with ekesti.dev/etch/ui/uitest: TestRoot, node queries, synthetic input and IME, virtual clock settling, MockFlyoutHost, DevWarning checks, and golden-image testing."
+++

# Testing with `ui/uitest`

`ekesti.dev/etch/ui/uitest` :badge[L2]{variant="info"} :badge[Headless]{variant="tip"} drives real retained `ui.Root` trees, L1 `Surface` layout/hit-testing/motion channels, accessibility trees, OS flyouts, and offscreen rendering inside standard `go test` — virtual-clock driven and race-clean, with **no OS windows, no display server, and no live GPU**.

## How `TestRoot` Executes

```lineform
title "Headless ui/uitest Execution Loop (Zero OS Windows)"

row gap=2.2 align=center {
  tv: box "TestRoot" detail="Isolated virtual clock starting at t = 0"
  ev: box "Pump Input" detail="Click, Key, Pointer, and IME events"
  stp: box "StepFrame(dt)" accent detail="Runs L2 rebuilds, L1 layout, hit-testing, and motion steppers"
  col gap=1.5 align=stretch {
    rnd: box "Software" fill=solid detail="Deterministic RGBA8 pixel readback for golden assertions"
    nop: box "Noop" fill=hatch detail="Fast layout and accessibility checks without rasterization"
  }
  asr: box "Assert" accent detail="Find, golden-image, parity, and DevWarning assertions"
}

tv -> ev style=signal
ev -> stp style=signal
stp -> rnd style=signal
stp -> nop style=dashed
rnd -> asr
nop -> asr style=dashed
stp -> ev "Settle()" style=dashed

dim tv.w .. asr.e "zero OS windows · zero display server · t.Parallel() safe" offset=-1.6 accent
```

::callout
+++
type = "warning"
title = "Headless Linux CI: do not use Xvfb"
+++
Etch's Linux OS driver is **Wayland-only** (`WAYLAND_DISPLAY`). Run headless CI tests with `ui/uitest` (`BackendNoop` or `BackendSoftware`) instead of `Xvfb`. Complete runnable example: [`examples/showcase/showcase_test.go`](https://github.com/ekesti/etch/blob/main/examples/showcase/showcase_test.go) (`go test ./examples/showcase`).
::

## Creating a `TestRoot`

```go [counter_test.go]
package myapp_test

import (
	"fmt"
	"testing"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestCounter(t *testing.T) {
	count := ui.NewState(0)

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Fill, ui.Fill).Pad(ui.EdgeAll(12)).Gap(8).Body(func() {
			ui.Box(c).
				Size(ui.Px(140), ui.Px(36)).
				Bg(ui.Hex(0x2563EB)).
				Focusable().
				Cursor(input.CursorPointer).
				TestID("inc-btn").
				Access(ui.Access{
					Role:   input.RoleButton,
					Label:  "Increment",
					TestID: "inc-btn",
				}).
				OnClick(func(*ui.InputEvent) {
					count.Set(count.Peek() + 1)
				}).
				Body(func() {
					ui.Text(c, "Increment", ui.TextStyle{Size: 14})
				})

			ui.Text(c, fmt.Sprintf("Count: %d", count.Get(c)), ui.TextStyle{Size: 14}).
				TestID("count-label")
		})
	}, uitest.TestRootOpts{
		Width:   320,
		Height:  160,
		Scale:   1,
		Backend: uitest.BackendSoftware,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	t.Cleanup(tv.Close)

	tv.StepFrame(0)
	tv.ClickTestID(t, "inc-btn")

	lbl := tv.MustFindByTestID(t, "count-label")
	if lbl.Text != "Count: 1" {
		t.Fatalf("got %q, want %q", lbl.Text, "Count: 1")
	}
	tv.AssertNoDevWarnings(t)
}
```

### `TestRootOpts`

::param-field{name="Width" type="int" default="800"}
Logical viewport width in DIPs.
::

::param-field{name="Height" type="int" default="600"}
Logical viewport height in DIPs.
::

::param-field{name="Scale" type="float64" default="1"}
Display scale factor (e.g. `2` for Retina / HiDPI).
::

::param-field{name="Backend" type="uitest.Backend" default="BackendSoftware"}
Offscreen rendering backend.
::

::param-field{name="ReducedMotion" type="*bool" default="nil"}
Initial `ReduceMotion` accessibility preference.
::

::param-field{name="RespectTextScale" type="*bool" default="nil"}
Whether text respects `Env.Preferences.TextScale`.
::

::param-field{name="Context" type="context.Context" default="nil"}
Parent context for [`ui.Task`](../core/roots-scopes-and-state.md) goroutines bound to scopes.
::

::param-field{name="DisableTasks" type="bool" default="false"}
Suppress `ui.Task` background goroutine launches.
::

::param-field{name="DisableDiagnostics" type="bool" default="false"}
Disable `ui.DevRoot` warning and callsite diagnostics (enabled by default in `uitest`).
::

### Rendering Backends

| Symbol | Value | Behavior |
| :--- | :--- | :--- |
| `BackendSoftware` | `"software"` | Default. Deterministic CPU rasterizer for golden-image and parity tests. |
| `BackendNoop` | `"noop"` | Fastest. Skips rasterization; `Readback()` / `Screenshot()` lazily renders one software frame. |
| `BackendMetal` / `BackendVulkan` / `BackendD3D12` | `"metal"` / `"vulkan"` / `"d3d12"` | Hardware offscreen GPU rendering where supported (`BackendFromGPU(kind)` converts from `gfx/gpu.BackendKind`). |

## Querying Nodes

Queries return `uitest.Node` snapshots (`Center()`, `IsFocused()`, `IsDisabled()`, `IsSelected()`, `IsChecked()`, `IsExpanded()`):

```go [node.go]
type Node struct {
	ID      uint64
	Key     ui.NodeKey
	Role    input.AccessRole
	Label   string
	TestID  string
	Value   string
	Bounds  geom.RectF
	States  input.AccessStates
	Actions input.AccessActions
	Text    string
	Focused bool
}
```

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `FindByTestID` | `FindByTestID(id)` · `FindAllByTestID(id)` · `MustFindByTestID(t, id)` | Exact match on `.TestID(...)` or `ui.Access.TestID` in DFS order; `Must*` calls `t.Fatalf`. |
| `FindByRole` | `FindByRole(role, label)` · `MustFindByRole(t, role, label)` · `FindAllByRole(role)` | Matches `input.AccessRole` (and exact `label` if non-empty); auto-enables and syncs accessibility. |
| `FindByText` | `FindByText(substr)` · `FindAllByText(substr)` · `MustFindByText(t, substr)` | Substring match across `Text`, `Label`, `Value`, including virtual a11y children. |
| `FocusedNode` | `FocusedNode() (Node, bool)` | Currently focused node, if any. |
| `AccessTree` | `AccessTree() *uitest.AccessTree` | Full snapshot: `Nodes`, `Focus`, `Announcements`, `Alerts`. |
| `Announcements` | `Announcements()` · `Alerts()` · `ClearAnnouncements()` | Inspect or clear recorded live-region notices. |
| `TextInputState` | `TextInputState() input.TextInputState` | Active IME state, committed text, selection, and caret. |
| `Cursor` | `Cursor() input.Cursor` | Active hover cursor shape (e.g. `CursorPointer`, `CursorText`). |
| `Definitions` | `Definitions() []DefinitionRecord` | Dictionary lookups recorded by `LookUp(x, y)`. |

For low-level retained attributes (`NodeID`, padding, clip, rebuild counts), call `tv.Root().Dev().TreeSnapshot()`.

## Synthetic Input and Environment Overrides

High-level helpers advance the virtual clock realistically, dispatch OS-ordered events, and step a `16ms` frame automatically.

### Pointer Actions

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `MoveTo` / `Hover` | `MoveTo(x, y)` · `Hover(n)` | Move pointer to DIP coordinates or `n.Center()`, updating `Cursor()`. |
| `Down` / `Up` | `Down(x, y, btn...)` · `Up(x, y, btn...)` | Dispatch `PointerDown` / `PointerUp` (default button `0`). |
| `Click` | `ClickAt(x, y)` · `Click(n)` · `ClickTestID(t, id)` | `PointerMove → PointerDown → +16ms → PointerUp → StepFrame`. |
| `RightClick` | `RightClickAt(x, y)` · `RightClick(n)` | Secondary (`input.ButtonSecondary`) click. |
| `DoubleClick` | `DoubleClickAt(x, y)` · `DoubleClick(n)` | Two rapid clicks (`Clicks: 1`, then `+32ms` `Clicks: 2`). |
| `Drag` | `Drag(x1, y1, x2, y2)` | Press, 4 interpolated moves (`+16ms` each), release. |
| `Scroll` | `Scroll(x, y, dx, dy)` | Move and dispatch `PointerScroll` delta. |
| `LookUp` | `LookUp(x, y)` | Dispatch `PointerLookUp` (dictionary lookup). |

### Keyboard, Focus, Text and Accessibility

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `KeyDown` / `KeyUp` | `KeyDown(key, mods...)` · `KeyUp(key, mods...)` | Dispatch `KeyPressed` / `KeyReleased` with optional `input.Modifiers`. |
| `PressKey` | `PressKey(key, mods...)` | Press, `+16ms`, release (auto-fills `Text` including shifted digits/punctuation and delivers matching `TextInput`). |
| `TypeText` / `TypeInto` | `TypeText(s)` · `TypeInto(t, id, s)` | Deliver committed `TextInput` string (with optional click-to-focus). |
| `Focus` | `Focus(key)` · `FocusTestID(t, id)` | Focus programmatically by `ui.NodeKey` or `TestID`. |
| `Tab` | `Tab(shift bool)` | Send `Tab` (or `Shift+Tab`). |
| `SetAccessibility` | `SetAccessibility(on bool)` | Toggle accessibility tree emission. |
| `DispatchAccessAction` | `DispatchAccessAction(id, action)` | Dispatch `input.AccessActionKind` to node `id`. |

### Low-Level `SendEvent`

Use `tv.SendEvent(ev)` for `TextComposition`, `FileDragOver`, `FileDrop`, `DataDrop`, `TouchDown`/`TouchMove`/`TouchUp`, `PointerZoom`, `SurfaceFocus`, `SurfaceBlur`, or `SurfaceLowMemory`. Returns `EventOutcome` (`OutcomeIgnored`, `OutcomeHandled`, `OutcomeTextInput`, `OutcomeDeferred`).

```go [ime_composition_test.go]
out := tv.SendEvent(uitest.Event{
	Kind:                uitest.TextComposition,
	Text:                "nihon",
	Caret:               5,
	CompositionSelStart: 0,
	CompositionSelEnd:   5,
})
if !out.Consumed() {
	t.Fatal("expected editor to consume IME composition")
}
```

### Environment and Viewport Overrides

```go [env_override_test.go]
tv.Resize(480, 800, 2.0) // DIPs + DPI scale
tv.SetDark(true)
tv.SetRTL(true)
tv.SetTextScale(1.5)
tv.SetHighContrast(true)

reduce := true
tv.OverrideEnv(uitest.EnvOverride{
	Dark:         &reduce,
	ReduceMotion: &reduce,
})
tv.ResetEnvOverrides()
```

## Virtual Clock, Motion and Async Tasks

The virtual clock starts at `0`, making springs, tweens, and presence lifecycles deterministic across machines.

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `StepFrame` | `StepFrame(dt time.Duration) bool` | Advance clock, run L2 rebuilds, L1 [`ChannelBank`](../motion/motion.md), and offscreen render; returns `true` if rendered. |
| `Advance` | `Advance(dt time.Duration) time.Duration` | Advance clock without stepping a frame. |
| `Settle` | `Settle(maxFrames ...int) int` | Step `16ms` frames until clean or `maxFrames` (default `60`). |
| `IdleStatus` | `IdleStatus() uitest.IdleStatus` | Counters: `Idle`, `ActiveChannels`, `ActiveInteractiveLeases`, `PendingScopes`, `ActiveTasks`, `ActiveTimers`. |
| `WaitTasks` | `WaitTasks(t, timeout)` · `WaitTasksCtx(ctx)` | Step `16ms` frames until `ui.Task` goroutines finish and animations settle. |
| `WaitFor` | `WaitFor(t, timeout, pred)` | Step `16ms` frames until `pred()` returns `true` (default timeout `2s`). |

```go [motion_settle_test.go]
tv.ClickTestID(t, "open-drawer")
tv.StepFrame(16 * time.Millisecond) // mid-animation
tv.StepFrame(16 * time.Millisecond)

frames := tv.Settle(120)
if st := tv.IdleStatus(); !st.Idle {
	t.Fatalf("expected idle after %d frames, blockers: %+v", frames, st)
}
```

## Testing OS-Backed `Flyout`s (`MockFlyoutHost`)

Call `tv.EnableFlyouts()` to intercept `ui.Flyout` / [`kit/overlay`](../kit/overlays-and-focus.md) windows headlessly through the real `Surface` bridge. Each `*MockFlyout` exposes `Spec`, `Parent`, `Width`, `Height`, `Shown`, `Closed`, and `Show`, `Focus`, `SetAnchor`, `Invalidate`, `Close`, `OnBeforeClose`, `OnClosed`, `StepFrame`, `DispatchEvent`, and `AccessTree`.

```go [flyout_test.go]
func TestContextMenuFlyout(t *testing.T) {
	tv, err := uitest.NewTestRoot(myAppRoot, uitest.TestRootOpts{
		Width:   640,
		Height:  400,
		Backend: uitest.BackendNoop,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tv.Close)

	flyouts := tv.EnableFlyouts()
	tv.StepFrame(0)
	tv.ClickTestID(t, "more-menu-btn")

	if len(flyouts.Opened) != 1 {
		t.Fatalf("opened flyouts = %d, want 1", len(flyouts.Opened))
	}
	f := flyouts.Opened[0]
	if !f.Shown || f.Closed {
		t.Fatalf("unexpected state: shown=%v closed=%v", f.Shown, f.Closed)
	}
	if ax := f.AccessTree(); ax == nil || len(ax.Nodes) == 0 {
		t.Fatal("expected accessible menu items inside flyout")
	}

	f.DispatchEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	f.DispatchEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	f.StepFrame()
	tv.StepFrame(16 * time.Millisecond)

	if !f.Closed {
		t.Fatal("expected flyout to close after selecting item")
	}
}
```

## Golden-Image and Parity Testing

`tv.Screenshot()` returns an unpremultiplied `*image.NRGBA`. For custom comparisons, use `uitest.CompareGolden(got, want, opts)` → `(diffCount, maxDelta, firstX, firstY)`.

### `GoldenOptions`

::param-field{name="MaxDiff" type="float64" default="0"}
Maximum tolerated fraction of differing pixels in `[0, 1]`.
::

::param-field{name="ChannelTolerance" type="uint8" default="0"}
Ignores per-channel RGBA deltas `<= ChannelTolerance`.
::

```go [golden_test.go]
tv.Settle()
tv.AssertGolden(t, "testdata/card.golden.png") // exact match
tv.AssertGoldenWithOpts(t, "testdata/card.golden.png", uitest.GoldenOptions{
	MaxDiff:          0.002,
	ChannelTolerance: 2,
})
```

```bash [goldens.sh]
ETCH_UPDATE_GOLDENS=1 go test ./...                 # write/update reference PNGs
ETCH_GOLDEN_DIFF_DIR=/tmp/golden-diffs go test ./... # write .actual/.expected/.diff PNGs
```

### Incremental vs. Full-Rebuild Parity

`tv.AssertAuditRebuildParity(t, maxDelta...)` (or `tv.AuditRebuildParity(maxDelta)`) rebuilds a fresh `TestRoot` at the current state and compares every pixel against `tv`'s incremental state:

```go [parity_test.go]
tv.ClickTestID(t, "toggle-sidebar")
tv.Settle()
tv.AssertAuditRebuildParity(t, 0)
```

## Runtime `DevWarning` Assertions

Diagnostics default to **on** in `uitest` (disable via `TestRootOpts.DisableDiagnostics`). Call `tv.AssertNoDevWarnings(t)` or inspect `tv.DevWarnings()`:

| Code | Trigger | Fix |
| :--- | :--- | :--- |
| `layout_cycle` | `OnLayout` state write exceeded 3 relayout passes in one frame | Guard `State.Set` so unchanged bounds do not re-trigger. |
| `constraint_conflict` | `MinW > MaxW`, `MinH > MaxH`, or `NaN`/`Inf` bounds | Keep bounds ordered and finite. |
| `duplicate_ref` | Same `*ui.Ref` attached to multiple nodes in one build | Use one `ui.Use[ui.Ref](c)` or embedded `ui.Ref` field per node. |
| `duplicate_use_key` | Duplicate `ui.Use` key under one parent in a scope | Assign distinct `ui.Key(...)` or wrap in `ui.For` / `ui.Scope`. |
| `hook_type_mismatch` | Conditional `ui.Use` / `ui.UseState` / `ui.Task` shifted a positional slot onto another type | Keep retained slots unconditional (or bundle into one `ui.Use[T](c)` struct) or isolate with `ui.Key(...)`. |
| `duplicate_key` | Duplicate sibling `ui.NodeKey` under one parent | Use unique stable keys in `ui.For` / `ui.Key`. |
| `l2_anim_heavy_scope` | `Channel.Observe(c)` rebuilt root scope (`> 20` nodes) or heavy child scope (`> 32` nodes, or `> 20` nodes & `> 500 µs`) for `≥ 3` consecutive animated frames | Bind visuals in L1 (`Bind()`, `ui.Mix`, `ShaderOpts.UniformChannels`, `Animate`); isolate unavoidable `Channel.Observe(c)` in a tiny leaf `ui.Scope` (`≤ 20` nodes). |
| `frequent_root_rebuild` | Root scope (`> 32` nodes) rebuilt `≥ 10` times within `250 ms` without input or resize | Move animations to L1 channels and wrap reactive regions in `ui.Scope` / `ui.Memo`. |

## CI Checklist

- **Run with `-race`:** `CGO_ENABLED=1 go test -race ./...` (plus `CGO_ENABLED=0 go build ./...`).
- **Skip `Xvfb` on Linux:** `ui/uitest` runs natively without `WAYLAND_DISPLAY`.
- **Pick the cheapest backend:** `BackendNoop` for logic/layout/a11y; `BackendSoftware` for goldens and `AssertAuditRebuildParity`.
- **Always `t.Cleanup(tv.Close)`** and gate on `tv.AssertNoDevWarnings(t)`.
- **Run independent tests with `t.Parallel()`:** `ui/uitest` holds no mutable package globals; avoid shared state and `t.Setenv`.
- **Cross-OS font shaping:** CoreText, DirectWrite, and Pango differ slightly; pin text goldens to one CI OS, suffix per OS, or set `GoldenOptions`.
- **Upload `ETCH_GOLDEN_DIFF_DIR`** on failure so reviewers see `.diff.png` immediately.
