+++
title = "Troubleshooting and FAQ"
nav_title = "Troubleshooting"
description = "Symptom-driven diagnoses and fixes for Etch scroll containers, 0px or overflowing boxes, stale UI updates, state resets, blank windows, and DevWarning triage."
+++

# Troubleshooting and FAQ

Fast root-cause diagnoses and fixes for layout traps, stale updates, state resets, blank windows, and runtime `DevWarning` triage :badge[FAQ]{variant="info"}.

For the exhaustive programmatic `ui.DevRoot` API, all 8 `DevWarning` triggers, audit issue schemas, and DevTools tabs, see the [Diagnostics and DevTools Reference](/reference/tooling/diagnostics).

## Diagnostic Decision Tree

Start from the visible symptom and jump straight to the matching `etch ctl` probe:

```lineform
@title "Visual Diagnostic Decision Tree (Symptom → Root Cause & ctl Probe)"

grid cols=3 col_gap=1.8 row_gap=1.0 align=center {
  s1: chip "Blank window" accent
  c1: box "Hidden · Shaders · Wayland" sub="or Transparent + !ShowsMaterial"
  p1: box "ctl diag · ctl xray" sub="check stderr log" fill=dots

  s2: chip "0px / overflow" accent
  c2: box "Auto · Pct(0.5) · Shrink(0)" sub="or Fill with MinW=0"
  p2: box "ctl audit layout" sub="4 issue kinds" fill=dots

  s3: chip "Won't scroll" accent
  c3: box "Unbounded or 1e6 Fill" sub="Fill/Spacer on scroll axis"
  p3: box "ctl tree · ctl node" sub="verify viewport bounds" fill=dots

  s4: chip "Stale / reset" accent
  c4: box "Peek · Memo · NewState" sub="or conditional Use / index key"
  p4: box "ctl scopes · warnings" sub="enable callsites on" fill=dots
}

s1#e -> c1#w -> p1#w style=signal
s2#e -> c2#w -> p2#w style=signal
s3#e -> c3#w -> p3#w style=signal
s4#e -> c4#w -> p4#w style=signal
```

## 1. Why did my `.Scroll()` container not scroll?

Both common causes stem from how Etch's layout pass solves scroll containers (`ui/layout.go` — see the [Layout Reference](/reference/core/layout)):

### Cause A: Unbounded (`Auto` or `Hug`) scroll container or ancestor

If a vertical `.Scroll()` container (or an enclosing `ui.Col`) has height `ui.Auto` or `ui.Hug`, Etch sizes the container to hug its children (`h = contentH`). Because viewport height equals content height, `maxScroll == 0` — so it never scrolls and `ui.For` deferred virtualization is disabled.

**Fix:** Give the scroll container a bounded extent on the scroll axis — fixed pixels (`H(ui.Px(320))`), a cap (`MaxH(ui.Px(400))`), or `H(ui.Flex(1))` inside a bounded `.Fill()` parent:

```go [scroll_viewport.go]
// Bounded root -> bounded scroll viewport -> scrolls and virtualizes ui.For cleanly.
ui.Col(c).Fill().Body(func() {
	ui.Text(c, "Header").H(ui.Px(40))
	ui.Col(c).W(ui.Fill).H(ui.Flex(1)).Scroll(ui.ScrollOpts{State: scrollState}).Body(func() {
		// Size children with Auto/Hug/Px along the vertical scroll axis
	})
})
```

### Cause B: `Fill`, `Pct(...)`, or `ui.Spacer` on the scroll axis (`scrollUnbounded = 1e6`)

Along a container's scroll axis, Etch passes `scrollUnbounded = 1e6` DIP as available extent so content can grow past the viewport. Putting `H(ui.Fill)`, `H(ui.Pct(...))`, or `ui.Spacer` inside a vertical `.Scroll()` (or `W(ui.Fill)` / `W(ui.Pct(...))` / `ui.Spacer` inside a horizontal `.Scroll()`) expands that child to `1,000,000 DIP`, inflating the scroll range or pushing sibling content offscreen.

**Fix:** Size direct children of a scroll container with `ui.Auto`, `ui.Hug`, or explicit `ui.Px(...)` on the scroll axis. Use `ui.Fill` only on the **cross** axis (for example, `W(ui.Fill)` inside a vertical scroll container).

::callout
+++
type = "note"
title = "Implicit scroll clipping"
+++
`.Scroll(...)` automatically clips content to its bounding rectangle (`ui.ClipRect`). Add `.Clip(ui.ClipRounded)` only when the scroll viewport also has rounded corners (`Radius(...)`).
::

## 2. Why is my box 0px, invisible, or overflowing?

Check these four sizing rules first:

| Symptom | Cause | Fix |
| :--- | :--- | :--- |
| Empty `ui.Box(c).Bg(...)` does not appear | `ui.Box` defaults to `Auto` (`0×0` with no children) | Set an explicit size: `.Size(ui.Px(48), ui.Px(48))` or `.Fill()`. |
| Element is 100× wider or taller than expected | `ui.Pct(50)` means **5000%** — `Pct` takes a `[0, 1]` fraction | Pass `ui.Pct(0.5)` for 50%. |
| Child overflows its `Row`/`Col` instead of shrinking | Etch defaults to **`Shrink(0)`** (unlike CSS Flexbox's `flex-shrink: 1`) | Add `.Shrink(1)` (and `.Truncate(ui.TruncateEnd)` on `ui.Text`). |
| `ui.Fill` or `ui.Flex(1)` child collapses to `0px` | `Fill`/`Flex` start at `MinW`/`MinH` (`0`) and inherit `shrink = flex`; inside an `Auto` parent they resolve to `0` | Set `.MinW(ui.Px(...))` / `.MinH(ui.Px(...))` and bound the parent. |

Run `go tool etch ctl audit layout` against a live dev session to catch all four layout issue kinds automatically (`invalid_bounds`, `zero_size`, `parent_overflow` `> 1.5 DIP`, and `clipped_empty` — see [Audit Issue Codes](/reference/tooling/diagnostics#audit-issue-codes-and-blockers)).

## 3. Why did my UI not update?

When state mutates but the screen stays stale, check these five rules:

1. **Read `st.Peek()` instead of `st.Get(c)` in a builder:** `Peek()` reads without subscribing the enclosing `ui.Scope`. Use `st.Get(c)` inside builders and reserve `st.Peek()` for event handlers and goroutines.
2. **Mutated a struct behind a pointer inside `ui.Memo` or `ui.For`:** Clean `ui.Memo[P comparable](c, props, fn)` subtrees skip whenever `props == prevProps` and subscribed reads are clean; pointer items (`*Item`) compare equal by address. Store mutable fields in `ui.State[T]`, pass value props, or use `ui.Scope(c, fn)`.
3. **Mutated a slice or map in place:** Mutating backing-array elements and re-setting the same header can skip updates or race with readers. Clone before mutating (`next := slices.Clone(st.Peek())`) and call `st.Set(next)`, or call `st.Touch()`.
4. **`st.Set(v)` equality no-op:** For comparable `T`, writing a value equal to the current value is an intentional no-op. Call `st.Touch()` when you explicitly want to force a rebuild.
5. **Captured changing parent variables inside `ui.Memo`:** Pass all plain Go inputs through `props` (prefer a named function `ui.Memo(c, props, renderPanel)` for 0 closure allocations), or switch to `ui.Scope(c, fn)`.

## 4. Why did my state, focus, or scroll reset on re-render?

1. **Allocated state inside a builder (`ui.NewState`, `&ui.ScrollState{}`, `&ui.Ref{}`):** Every rebuild creates a brand-new instance, wiping out values, scroll offsets, and refs. Retain component-local state with `ui.UseState(c, init)`, `ui.Use[ui.Ref](c)`, `ui.Use[ui.ScrollState](c)`, or bundle them into a single zero-value struct via `ui.Use[myState](c)`.
2. **Conditional `ui.Use` / `ui.UseState` / `ui.Task` without `ui.Key`:** Positional retained slots shift when an `if` branch flips, disposing the slot and emitting `hook_type_mismatch`. Hoist hooks unconditionally above the `if`, or wrap each branch in a distinct `ui.Key(c, "branch", ...)`.
3. **Using slice indices as `ui.For` keys:** Keying by `0, 1, 2, ...` binds focus, text cursors, and FLIP identity to the slot rather than the item. Always key by a stable domain ID (e.g. `func(n *Note) int { return n.ID }`).

## 5. Why is my window completely blank?

Work through these six checks in order:

:::accordion
::accordion-item{title="1. Hidden: true without calling win.Show()" open=true name="blank-window"}
If you created the window with `etch.WindowOptions{Hidden: true}`, ensure `win.Show()` is called (for example, inside `OnReadyToShow`).
::
::accordion-item{title="2. Transparent: true with an unpainted root" name="blank-window"}
If `WindowOptions.Transparent` is `true`, `ui.Transparent()` is on the root, and platform vibrancy is unavailable (`!c.Env().ShowsMaterial`), nothing opaque paints. Paint an opaque fallback background when `!c.Env().ShowsMaterial`.
::
::accordion-item{title="3. Root container is 0×0 or a Fill child collapsed" name="blank-window"}
Ensure your root container calls `.Fill()`, then inspect bounds with `go tool etch ctl tree` and `go tool etch ctl audit layout`.
::
::accordion-item{title="4. Custom .etch.wgsl shader failed pipeline creation" name="blank-window"}
On Metal, D3D12, and Vulkan, a custom shader whose pipeline fails to compile or bind is **silently skipped** at draw time. Re-run `go tool etch shaders` before building, inspect draws via `go tool etch ctl xray`, and enable `ETCH_VK_VALIDATION=1` (Vulkan) or `ETCH_D3D12_DEBUG=1` (D3D12) to surface driver diagnostics.
::
::accordion-item{title="5. Linux without WAYLAND_DISPLAY" name="blank-window"}
Etch's Linux OS driver is **Wayland-only** (`xdg-shell`). Pure X11 sessions and `Xvfb` fail in `etch.App.Run()` with `wayland: connect failed (is WAYLAND_DISPLAY set?)`. Run inside a Wayland session for desktop windows, or use [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) for headless Linux CI.
::
::accordion-item{title="6. GPU or swapchain initialization error" name="blank-window"}
Backend startup errors (`"etch: ..."`, `"d3d12: ..."`, `"vulkan: ..."`) write to Go's standard `log` package. Check stderr (or call `log.SetOutput(...)` before `etch.App.Run()`) and inspect `go tool etch ctl diag` to see which backend initialized.
::
:::

## 6. Runtime `DevWarning` Triage

Etch records 8 structured `DevWarning` codes automatically in `go tool etch dev --live` and `ui/uitest`:

```lineform
@title "DevWarning 8-Code Triage Map"

col gap=1.3 align=center {
  row gap=1.4 align=stretch {
    lay: group "Layout Bugs" padding=0.7 gap=0.9 {
      l1: box "layout_cycle" sub=">3 OnLayout passes"
      l2: box "constraint_conflict" sub="Min>Max or NaN/Inf"
    }
    idg: group "Identity & Hook Bugs" padding=0.7 gap=0.9 {
      i1: box "duplicate_ref · key" sub="Ref / NodeKey / UseKey"
      i2: box "hook_type_mismatch" sub="conditional Use/Task"
    }
    prf: group "60–120 Hz Perf Traps" padding=0.7 gap=0.9 {
      p1: box "l2_anim_heavy_scope" sub="Observe() heavy scope" accent
      p2: box "frequent_root_rebuild" sub=">=10 root builds/250ms" accent
    }
  }
  gate: bus "Detect & Gate" sub="ctl warnings · Live Warn Pill · tv.AssertNoDevWarnings(t)" fill=solid accent
}

[lay.l2#s, idg.i2#s, prf.p2#s] -> gate#n style=signal
lay.l1#s -> lay.l2#n
idg.i1#s -> idg.i2#n
prf.p1#s -> prf.p2#n
```

| Symptom You See | `DevWarning` Code | Immediate Action |
| :--- | :--- | :--- |
| Frame hangs or relayout oscillates | `layout_cycle` | Guard `State.Set` inside `OnLayout` so unchanged bounds are a no-op. |
| Clipped, negative, or NaN box bounds | `constraint_conflict` | Ensure `Min <= Max` and all dimensions are finite. |
| Ref points at the wrong node | `duplicate_ref` | Allocate one `ui.Use[ui.Ref](c)` or embedded `ui.Ref` field per node. |
| State collides between sibling hooks | `duplicate_use_key` | Pass distinct `ui.Key(...)` or wrap siblings in `ui.For` / `ui.Scope`. |
| Component state resets when an `if` flips | `hook_type_mismatch` | Keep `Use`/`UseState`/`Task` unconditional or guard branches with `ui.Key`. |
| Reordering a list scrambles item state | `duplicate_key` | Return unique stable keys in `ui.For` / `ui.Key`. |
| Animations stutter during `Channel.Observe` | `l2_anim_heavy_scope` | Bind visuals in L1 (`Bind()`, `Animate`, `UniformChannels`) or isolate `Observe` in a `<= 20`-node leaf `ui.Scope`. |
| High CPU / root rebuild storm while idle | `frequent_root_rebuild` | Move frame loops off `State.Set` / `WakeAfter` into L1 channels and narrow `ui.Scope`/`ui.Memo`. |

For exact threshold numbers, source file provenance, and programmatic inspection via `ui.DevRoot`, see the single-source-of-truth [Runtime `DevWarning` Codes Reference](/reference/tooling/diagnostics#runtime-devwarning-codes-all-8).
