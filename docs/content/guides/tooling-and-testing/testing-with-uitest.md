+++
title = "Testing with ui/uitest"
nav_title = "Testing with ui/uitest"
description = "Headless UI testing guide for ekesti.dev/etch/ui/uitest: virtual-clock TestRoot loops, synthetic input and IME, MockFlyoutHost, golden images, rebuild parity, and CI best practices."
+++

# Testing with `ui/uitest`

`ekesti.dev/etch/ui/uitest` :badge[L2]{variant="info"} :badge[Headless]{variant="tip"} executes real retained `ui.Root` trees and L2 layout, L1 `Surface` hit-testing and motion channels, accessibility trees, OS flyouts, and offscreen rendering inside standard `go test` — virtual-clock driven and `t.Parallel()`-safe, with **no OS windows, no display server, and no live GPU**.

For the complete symbol reference — `TestRootOpts`, `GoldenOptions`, all query/pointer/keyboard/IME/accessibility helpers, low-level `EventKind` values, and `Harness` — see the [Headless Testing Reference (`ui/uitest`)](/reference/tooling/uitest). For all 8 `DevWarning` codes, see the [Diagnostics and DevTools Reference](/reference/tooling/diagnostics#runtime-devwarning-codes-all-8).

## How `TestRoot` Executes

Every `TestRoot` owns an isolated virtual clock starting at `t = 0`. Stepping frames runs the exact same L2 build/layout, L1 motion, and offscreen render stages used by desktop windows:

```lineform inspector
@title "Headless ui/uitest Execution Loop (Zero OS Windows)"
@port_labels

@style fast { color=blue }
@style sw { color=green }

col gap=1.6 align=center {
  tv: chip "TestRoot (virtual clock t = 0)" sub="zero OS windows · t.Parallel() safe" fill=solid detail="Isolated L2 ui.Root + L1 Surface inside go test; no display server or Xvfb"
  row gap=1.8 align=center {
    ev: box "Synthetic Input" sub="Click · Key\nIME · A11y" detail="High-level ClickTestID/TypeInto advance virtual clock +16ms automatically"
    stp: box "StepFrame(dt)" sub="L2 build/layout\nL1 motion" size=[8.4, 4.8] accent ports=[
      { id="nop", side=e, label="noop", along=0.3 },
      { id="sw", side=e, label="rgba8", along=0.72 }
    ] detail="Runs exact desktop L2 layout, L1 ChannelBank motion, and hit-test stages"
    be: group "Offscreen Backend" padding=0.55 {
      col gap=1.0 align=stretch {
        nop: box "BackendNoop" sub="fast logic & a11y" fill=hatch use=fast detail="Skips rasterization on StepFrame; lazily renders if Screenshot() is called"
        rnd: box "BackendSoftware" sub="deterministic RGBA8" fill=solid use=sw detail="CPU software rasterizer for reproducible cross-machine goldens & parity"
      }
    }
    asr: box "Assertions" sub="Find · Golden\nParity · Warnings" size=[8.4, 4.8] accent detail="MustFindByTestID, AssertGolden, AssertAuditRebuildParity, AssertNoDevWarnings"
  }
}

tv#s -> ev#n style=signal
ev#e -> stp#w style=signal
stp.nop -> be.nop#w style=signal use=fast
stp.sw -> be.rnd#w style=signal use=sw
be.nop#e -> asr#w style=signal use=fast
be.rnd#e -> asr#w style=signal use=sw
asr#s --> ev#s "Settle() / next step"

@step "1. BackendNoop: fast logic & a11y" focus=[tv, ev, stp, be.nop, asr] wires=[tv->ev, ev->stp, stp.nop->be.nop, be.nop->asr, asr->ev] caption="Use BackendNoop for logic, layout, focus, and accessibility tests without per-frame rasterization."
@step "2. BackendSoftware: goldens & parity" focus=[tv, ev, stp, be.rnd, asr] wires=[tv->ev, ev->stp, stp.sw->be.rnd, be.rnd->asr, asr->ev] caption="Use BackendSoftware (default) for deterministic RGBA8 AssertGolden and AssertAuditRebuildParity checks."
```

::callout
+++
type = "warning"
title = "Headless Linux CI: never use Xvfb"
+++
Etch's Linux OS driver is **Wayland-only** (`WAYLAND_DISPLAY`), and there is no `ETCH_BACKEND` or `ETCH_SOFTWARE` environment variable for desktop windows. Run headless Linux CI tests with `ui/uitest` (`BackendNoop` or `BackendSoftware`) inside `go test ./...`. See [`examples/showcase/showcase_test.go`](https://github.com/ekesti/etch/blob/main/examples/showcase/showcase_test.go) for a complete runnable suite.
::

## Writing Your First Headless Test

Construct a `TestRoot` around any `func(*ui.Ctx)` builder, register `t.Cleanup(tv.Close)`, step the initial frame (`tv.StepFrame(0)`), interact via stable `TestID` or accessibility roles, and end with `tv.AssertNoDevWarnings(t)`:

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
	t.Parallel()
	count := ui.NewState(0)

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().PadAll(12).Gap(8).Body(func() {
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
		Backend: uitest.BackendNoop,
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

### Picking a Backend and Query Strategy

- **Use `BackendNoop` for logic, layout, focus, and accessibility tests:** It skips rasterization on every `StepFrame` (and lazily renders a single software frame if you later call `Screenshot()` or `Readback()`).
- **Use `BackendSoftware` (default) for visual goldens and parity checks:** Deterministic CPU RGBA8 readback across every CI machine. Hardware GPU backends (`BackendMetal`, `BackendVulkan`, `BackendD3D12`) are available when verifying GPU-specific shaders on real GPUs.
- **Query by `TestID` or semantic `Role`:** `FindByTestID` matches `.TestID(...)` / `ui.Access.TestID`; `FindByRole` automatically enables and syncs the accessibility tree; `FindByText` matches `Text`, `Label`, `Value`, and virtual a11y children. For raw retained attributes (`NodeID`, padding, clips, rebuild counts), inspect `tv.Root().Dev().TreeSnapshot()`.

## Synthetic Input, IME, and Environment Simulation

High-level input helpers (`ClickTestID`, `DoubleClick`, `Drag`, `Scroll`, `PressKey`, `TypeInto`, `Tab`, `DispatchAccessAction`) synthesize OS-ordered events, advance the virtual clock realistically (`+16ms` between down/up), and step a frame automatically. Drop down to `tv.SendEvent(ev)` for IME preedit composition, file/data drops, touch, zoom, or window focus/blur transitions:

```go [ime_and_env_test.go]
// Test IME composition preedit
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

// Simulate HiDPI, dark mode, RTL, and accessibility prefs
tv.Resize(480, 800, 2.0)
tv.SetDark(true)
tv.SetRTL(true)
reduce := true
tv.OverrideEnv(uitest.EnvOverride{ReduceMotion: &reduce})
defer tv.ResetEnvOverrides()
```

See [Synthetic Pointer, Keyboard, IME, and Environment Input](/reference/tooling/uitest#synthetic-pointer-keyboard-ime-and-environment-input) for every helper and `EventKind`.

## Virtual Clock, Async Tasks, and OS Flyouts

Because time only moves when your test advances it, springs, tweens, presence exits, `WakeAfter` timers, and `ui.Task` completions are deterministic without `time.Sleep`.

### Settling Animations and `ui.Task`s

Step individual `16ms` frames to assert mid-transition states, call `tv.Settle(120)` to advance until `IdleStatus().Idle` is true (zero active channels, `ActiveInteractiveLeases`, dirty scopes, tasks, or timers), or call `tv.WaitTasks(t, timeout)` / `tv.WaitFor(t, timeout, pred)` when awaiting background `ui.Task` goroutines:

```go [motion_settle_test.go]
tv.ClickTestID(t, "open-drawer")
tv.StepFrame(16 * time.Millisecond) // mid-animation sample

frames := tv.Settle(120)
if st := tv.IdleStatus(); !st.Idle {
	t.Fatalf("expected idle after %d frames, blockers: %+v", frames, st)
}
```

### Testing OS-Backed Flyouts (`MockFlyoutHost`)

In headless tests, `c.OpenFlyout` returns `nil` unless you attach a mock host with `tv.EnableFlyouts()`. Each intercepted `*MockFlyout` runs a real headless `Surface` so you can drive keyboard navigation and assert accessibility inside native context menus and popovers:

```go [flyout_test.go]
flyouts := tv.EnableFlyouts()
tv.StepFrame(0)
tv.ClickTestID(t, "more-menu-btn")

if len(flyouts.Opened) != 1 {
	t.Fatalf("opened flyouts = %d, want 1", len(flyouts.Opened))
}
f := flyouts.Opened[0]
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
```

## Golden Images, Rebuild Parity, and `DevWarning` Gates

`ui/uitest` provides two complementary pixel-level verifiers: **Golden PNG comparisons** catch visual regressions over time, while **`AssertAuditRebuildParity`** proves that incremental scope rebuilds and dirty-rect culling produce the exact same pixels as a fresh build from scratch.

### Golden PNG Assertions

Call `(*uitest.TestRoot).AssertGolden` for exact pixel equality or `AssertGoldenWithOpts` when cross-font AA tolerance is needed:

```go [golden_test.go]
tv.Settle()
tv.AssertGolden(t, "testdata/card.golden.png")
tv.AssertGoldenWithOpts(t, "testdata/card.golden.png", uitest.GoldenOptions{
	MaxDiff:          0.002,
	ChannelTolerance: 2,
})
```

```bash [goldens.sh]
ETCH_UPDATE_GOLDENS=1 go test ./...                 # write or refresh golden PNGs
ETCH_GOLDEN_DIFF_DIR=/tmp/golden-diffs go test ./... # emit .actual/.expected/.diff PNGs on fail
```

### Incremental vs Full-Rebuild Parity

After driving a complex state transition (scrolling, collapsing panels, toggling themes), verify that retained segments and partial dirty rects match a clean full rebuild:

```go [parity_test.go]
tv.ClickTestID(t, "toggle-sidebar")
tv.Settle()
tv.AssertAuditRebuildParity(t, 0)
```

### Runtime `DevWarning` Assertions

Diagnostics default to **enabled** in `uitest` (override via `TestRootOpts.DisableDiagnostics`). End every UI test with `tv.AssertNoDevWarnings(t)` so hook mismatches, layout cycles, duplicate keys, or heavy L2 animation rebuilds fail CI immediately. See [Runtime `DevWarning` Codes](/reference/tooling/diagnostics#runtime-devwarning-codes-all-8) for all 8 codes and fixes.

## CI Checklist

- **Run both race and zero-CGO builds:** `CGO_ENABLED=1 go test -race ./...` and `CGO_ENABLED=0 go build ./...`.
- **Regenerate AOT assets first:** Run `go tool etch shaders` (and `go tool etch i18n gen` if you use catalogs) before `go test` in CI.
- **Skip `Xvfb` on Linux:** `ui/uitest` runs natively without `WAYLAND_DISPLAY`.
- **Match backend to test scope:** `BackendNoop` for logic/layout/a11y; `BackendSoftware` for goldens and `AssertAuditRebuildParity`.
- **Always clean up and assert zero warnings:** Pair `t.Cleanup(tv.Close)` with `tv.AssertNoDevWarnings(t)`.
- **Parallelize freely:** `ui/uitest` holds no mutable package globals; mark independent tests `t.Parallel()` (avoid shared state and `t.Setenv`).
- **Pin text goldens per OS and archive diffs:** CoreText, DirectWrite, and Pango differ subtly; pin text goldens to one CI OS (or suffix per OS) and upload `ETCH_GOLDEN_DIFF_DIR` on failure.
