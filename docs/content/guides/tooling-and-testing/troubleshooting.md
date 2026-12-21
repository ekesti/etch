+++
title = "Troubleshooting and FAQ"
nav_title = "Troubleshooting"
description = "Fast root-cause diagnoses and fixes for Etch scroll containers, 0px or overflowing boxes, stale UI updates, state resets, blank windows, and all 8 runtime DevWarning codes."
+++

# Troubleshooting and FAQ

Root causes and fixes for layout, reactivity, lifecycle, blank windows, and runtime `DevWarning` codes :badge[FAQ]{variant="info"}.

## 1. Why didn't my `.Scroll()` container scroll?

There are two common layout causes—both come from how Etch's layout pass solves scroll containers (`ui/layout.go`).

### Cause A: Unbounded (`Auto` / `Hug`) scroll container or ancestor

If a vertical `.Scroll()` container (or an enclosing `ui.Col`) has height `ui.Auto` or `ui.Hug`, Etch sizes the container to hug its children (`h = contentH`). Because the viewport height equals the content height, `maxScroll == 0`—so it never scrolls (and `ui.For` deferred virtualization is also disabled).

**Fix:** Give the scroll container a bounded extent on the scroll axis—either a fixed pixel size (`H(ui.Px(320))`), a max limit (`MaxH(ui.Px(400))`), or `H(ui.Flex(1))` inside a bounded `.Fill()` parent:

```go [scroll_viewport.go]
// Bounded root -> bounded scroll viewport -> scrolls and virtualizes ui.For cleanly.
ui.Col(c).Fill().Body(func() {
	ui.Text(c, "Header").H(ui.Px(40))
	ui.Col(c).W(ui.Fill).H(ui.Flex(1)).Scroll(ui.ScrollOpts{State: scrollState}).Body(func() {
		// Children sized by Auto/Hug/Px on the vertical axis
	})
})
```

### Cause B: `Fill`, `Pct(...)`, or `ui.Spacer` inside a scroll container (`scrollUnbounded = 1e6`)

Along a container's scroll axis, Etch passes `scrollUnbounded = 1e6` DIP as the available child extent so content can grow past the viewport. Placing `H(ui.Fill)`, `H(ui.Pct(...))`, or `ui.Spacer` inside a vertical `.Scroll()` (or `W(ui.Fill)` / `W(ui.Pct(...))` / `ui.Spacer` inside a horizontal `.Scroll()`) expands that child to `1,000,000 DIP`, making the scroll range gigantic or pushing subsequent content offscreen.

**Fix:** Size direct children of a scroll container with `ui.Auto` / `ui.Hug` or explicit `ui.Px(...)` along the scroll axis. Use `ui.Fill` only on the **cross** axis (e.g., `W(ui.Fill)` inside a vertical scroll container).

::callout
+++
type = "note"
title = "Implicit scroll clipping"
+++
`.Scroll(...)` automatically clips content to its bounding rectangle (`ui.ClipRect`). You only need `.Clip(ui.ClipRounded)` if the scroll viewport has rounded corners (`Radius(...)`).
::

## 2. Why is my box 0px, invisible, or overflowing?

Check these four sizing rules first:

| Symptom | Cause | Fix |
| :--- | :--- | :--- |
| Empty `ui.Box(c).Bg(...)` does not appear | `ui.Box` defaults to `Auto` (`0×0` with no children) | Set an explicit size: `.Size(ui.Px(48), ui.Px(48))` or `.Fill()`. |
| Element is 100× wider/taller than expected | `ui.Pct(50)` means **5000%**, not 50%—`Pct` takes a `[0, 1]` fraction | Pass `ui.Pct(0.5)` for 50%. |
| Fixed/text child overflows its `Row`/`Col` instead of shrinking | Etch defaults to **`Shrink(0)`** (unlike CSS Flexbox's `flex-shrink: 1`) | Add `.Shrink(1)` (and `.Truncate(ui.TruncateEnd)` on `ui.Text` if truncating). |
| `ui.Fill` or `ui.Flex(1)` child collapses to `0px` | Unlike CSS `min-width: auto`, `Fill`/`Flex` children start at `MinW`/`MinH` (`0`) and auto-inherit `shrink = flex`; inside an `Auto`-sized parent, `Fill`/`Spacer` also resolves to `0` | Set `.MinW(ui.Px(...))` / `.MinH(ui.Px(...))` on flexible children, and ensure the parent has a bounded size. |

### Run the Built-In Layout Auditor

While running `go tool etch dev`, run `go tool etch ctl audit layout` from a second terminal to catch invisible and overflowing nodes automatically (with exact file:line callsites):

```sh [terminal]
go tool etch ctl audit layout
```

It flags four layout issue kinds:
- `invalid_bounds` — `NaN` or negative width/height.
- `zero_size` — interactive node collapsed to `0px` width or height.
- `parent_overflow` — child exceeds an unclipped, non-scrolling parent by `> 1.5 DIP`.
- `clipped_empty` — visible interactive node completely clipped outside the viewport.

## 3. Why didn't my UI update?

When state changes but the screen stays stale, one of these five causes is almost always responsible:

1. **Read `st.Peek()` instead of `st.Get(c)` inside a builder:** `Peek()` reads the current value *without* subscribing the enclosing `ui.Scope`. Use `st.Get(c)` inside builders, and reserve `st.Peek()` for event handlers, goroutines, or non-UI code.
2. **Mutated a plain Go struct behind a pointer read inside `ui.Memo` or `ui.For`:** Clean `ui.Memo[P comparable](c, props, fn)` subtrees are skipped when `props == prevProps` and subscribed `ui.State` / `ui.EnvKey` / `Env` / `Ref` focus reads haven't changed. `ui.For` automatically diffs comparable value items on parent rebuild, but pointer items (`*Item`) compare equal by pointer identity. Store mutable fields in `ui.State[T]`{.ts-type}, pass changed value props into `ui.Memo`, or use `ui.Scope(c, fn)` when you want parent rebuilds to pass fresh Go props.
3. **Mutated a slice or map in place:** Mutating elements of a slice or map backing store and passing the same header to `st.Set(...)` can miss updates or race with readers. Always clone slices/maps before mutating (e.g., `next := slices.Clone(st.Peek())`) and write back with `st.Set(next)`, or call `st.Touch()` after an external in-place mutation.
4. **`st.Set(v)` equality no-op:** For comparable types `T`, calling `st.Set(v)` with a value equal to the current value is an intentional no-op and does not wake scopes. Call `st.Touch()` if you explicitly need to force a rebuild.
5. **Captured changing parent variables inside `ui.Memo(c, props, fn)` instead of passing them in `props`:** Unlike `ui.Scope(c, fn)` (which always re-runs when its parent rebuilds), `ui.Memo` skips `fn` whenever `props == prevProps` and inner subscriptions are clean.
   - **Fix:** Pass all plain Go parent values read by `fn` through the comparable `props` argument (prefer a named function `ui.Memo(c, props, renderPanel)` for 0 closure allocations), or switch to `ui.Scope(c, fn)`. *(Note: `c.Env()`, `c.TextScale()`, `c.HighContrast()`, `c.Viewport()`, and `c.Scale()` automatically subscribe active `Scope`/`Memo`/`For` scopes.)*

## 4. Why did my state, focus, or scroll reset on re-render?

1. **Allocated state inside a builder with `ui.NewState`, `&ui.ScrollState{}`, or `&ui.Ref{}`:**
   Allocating a fresh state, scroll controller, or ref inside a builder creates a brand-new instance every time the builder runs, wiping out the previous value, scroll offset, or ref binding.
   - **Fix:** For component-local state inside a builder, use `ui.UseState(c, init)`, `ui.Use[ui.Ref](c)`, `ui.Use[ui.ScrollState](c)`, or bundle multiple zero-value `ui.State[T]`, `ui.Ref`, and `ui.ScrollState` fields into a single struct retained via `ui.Use[myState](c)`. Reserve `ui.NewState` and embedded struct fields for long-lived model structs allocated outside the builder.
2. **Conditional retained slots (`ui.Use`, `ui.UseState`, `ui.Task`) without `ui.Key`:**
   Retained slots inside a scope are matched by positional call order unless wrapped in an explicit key. Putting `ui.UseState` inside an `if` branch shifts later slots when the condition flips, resetting state and emitting a `hook_type_mismatch` dev warning.
   - **Fix:** Hoist `ui.Use` / `ui.UseState` unconditionally above the `if` (ideally into a single `ui.Use[widgetState](c)` struct), or wrap each conditional branch in a distinct `ui.Key(c, "branch-a", func() { ... })`.
3. **Using slice indices as keys in `ui.For`:**
   Keying items by loop index (`0, 1, 2, ...`) ties retained focus, cursor state, and FLIP animation identity to the slot rather than the item. Inserting or reordering shifts every subsequent item's state.
   - **Fix:** Always key `ui.For` by a stable domain identifier (e.g., `func(n *Note) int { return n.ID }`).

## 5. Why is my window completely blank?

Work through these six checks in order:

:::accordion
::accordion-item{title="1. Hidden: true without calling win.Show()" open=true name="blank-window"}
If you created the window with `etch.WindowOptions{Hidden: true}` (for instance, to wait for initial data), make sure `win.Show()` is actually called (e.g., inside `OnReadyToShow`).
::
::accordion-item{title="2. Transparent: true with an unpainted root" name="blank-window"}
If `WindowOptions.Transparent` is `true`, `ui.Transparent()` is on your root container, and vibrancy/material is unavailable (`c.Env().ShowsMaterial == false`), nothing opaque is drawn. Paint a fallback background when `!c.Env().ShowsMaterial`.
::
::accordion-item{title="3. Root container is 0×0 or a Fill child collapsed" name="blank-window"}
Ensure your root container calls `.Fill()` (`W(ui.Fill).H(ui.Fill)`), and run `go tool etch ctl tree` and `go tool etch ctl audit layout` to verify node bounds are non-zero.
::
::accordion-item{title="4. Custom .etch.wgsl shader failed pipeline creation" name="blank-window"}
On all three GPU backends (Metal, D3D12, Vulkan), if a custom shader fails pipeline creation at runtime (stale/missing generated OS payload, bad entry point, or driver compile error), the draw call is **silently skipped**.

**Fix:** Re-run `go tool etch shaders` before `go build`/`go test`, inspect draws with `go tool etch ctl xray`, and run with `ETCH_VK_VALIDATION=1` (Vulkan) or `ETCH_D3D12_DEBUG=1` (D3D12) to surface driver errors.
::
::accordion-item{title="5. Linux without WAYLAND_DISPLAY" name="blank-window"}
Etch 1.0's Linux OS driver is **Wayland-only** (`xdg-shell`). Running under a pure X11 session or `Xvfb` fails at `etch.App.Run()` with `wayland: connect failed (is WAYLAND_DISPLAY set?)`. Run inside a Wayland session for desktop windows, or use [`ui/uitest`](./testing-with-uitest.md) for headless Linux CI.
::
::accordion-item{title="6. GPU / DirectComposition / swapchain initialization error" name="blank-window"}
Etch logs internal backend errors (`"etch: ..."`, `"d3d12: ..."`, `"vulkan: ..."`) through Go's standard `log` package. Check stderr (or call `log.SetOutput(...)` before `etch.App.Run()`), and inspect `go tool etch ctl diag` to see which backend initialized (or if Etch fell back to `software`).
::
:::

## 6. Dev Warning Reference (`emitDevWarning` Codes)

In dev mode (`go tool etch dev`) and headless tests (`ui/uitest`), Etch records structured `DevWarning`s. Inspect live with `go tool etch ctl warnings` and fail CI with `tv.AssertNoDevWarnings(t)`.

::param-field{name="layout_cycle" type="ui/build.go"}
`State.Set` inside `OnLayout` triggered > 3 relayout passes in one frame. Guard writes so they fire only when bounds actually change.
::

::param-field{name="constraint_conflict" type="ui/layout.go"}
`MinW > MaxW`, `MinH > MaxH`, or `NaN` / `Inf` size constraint. Keep `Min <= Max` and all inputs finite.
::

::param-field{name="duplicate_ref" type="ui/ref.go"}
Same `*ui.Ref` bound via `.Ref(r)` to two nodes in one build pass. Allocate one `ui.Use[ui.Ref](c)` or embedded `ui.Ref` field per target node.
::

::param-field{name="duplicate_use_key" type="ui/scope.go"}
Two `ui.Use` / `ui.UseState` calls in the same parent and scope collided on the same key. Add distinct `ui.Key(...)` keys or wrap in `ui.For` / `ui.Scope`.
::

::param-field{name="hook_type_mismatch" type="ui/scope.go"}
Positional `Use` / `UseState` / `Task` slot received a different Go type than the previous build (old slot disposed). Wrap conditional branches in `ui.Key(c, ...)`.
::

::param-field{name="duplicate_key" type="ui/reconcile.go"}
Two siblings under the same parent shared the same `ui.Key` / `ui.For` key. Return unique sibling keys.
::

::param-field{name="l2_anim_heavy_scope" type="ui/dev_diag.go"}
An observed `Channel.Observe(c)` rebuilt the root scope (`> 20` nodes) or a heavy child scope (`> 32` nodes, or `> 20` nodes taking `> 500 µs`) for `≥ 3` consecutive animated frames. Drive visuals in L1 (`Node.Bind()`, `ui.Mix`, `ShaderOpts.UniformChannels`, `Node.Animate`), and confine any unavoidable `Channel.Observe(c)` (layout reflow, formatted text, or procedural `Canvas.Draw`) to a tiny leaf `ui.Scope` (`≤ 20` nodes).
::

::param-field{name="frequent_root_rebuild" type="ui/dev_diag.go"}
The root scope (`> 32` nodes) rebuilt `≥ 10` times within `250 ms` without input or resize (commonly caused by `State.Set` inside `WakeAfter` or tick loops). Move animations to L1 channels and isolate live state reads inside narrow `ui.Scope` / `ui.Memo` boundaries.
::
