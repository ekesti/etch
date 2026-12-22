+++
title = "Scroll, Sticky and Pan Reference"
nav_title = "Scroll & Pan"
description = "Exhaustive API reference for GPU-bound Node.Scroll, ScrollOpts, *ui.ScrollState, Ref.ScrollIntoView, Node.Sticky, Node.OnPan, the 1e6 scrollport invariant, and L1 trackpad axis-dominance routing."
+++

# Scroll, Sticky and Pan Reference

`ekesti.dev/etch/ui` :badge[L1]{variant="tip"} :badge[L2]{variant="info"} · :badge[Goroutine-safe Commands]{variant="tip"} · :badge[Zero L2 Rebuilds on Scroll]{variant="tip"}

Scroll offsets, rubber-band overscroll, momentum edge capture, discrete mouse-wheel smoothing, snap alignment, and sticky header clamping execute directly in L1 `ChannelBank` and `hit.Router` with **zero L2 rebuilds**. Package `ui` also provides pointer-captured 2D drag gestures via `Node.OnPan`.

Conceptual guide: [Scroll, Sticky, and Pan](/guides/motion/scroll-and-pan). Styled scrollbars and split panes: [`/reference/kit/pane`](/reference/kit/pane). Pure `motion.ScrollSpec` / `motion.ScrollState` math: [Specs & Channels](/reference/motion/specs-and-channels).

## Decision Matrix

| Need | Choose | Tier | Notes |
| :--- | :--- | :---: | :--- |
| Unstyled inertial scroll container | `Node.Scroll(ui.ScrollOpts{...})` | :badge[L1]{variant="tip"} | Auto-clips with `ClipRect`; defaults to `ScrollVertical`. |
| Scroll container with styled scrollbars & RTL flip | `pane.ScrollArea` ([`/reference/kit/pane`](/reference/kit/pane)) | :badge[L3]{variant="accent"} | Wraps `Node.Scroll` and binds thumb position via L1 `ProgressY(c)`. |
| Pinned section header or frozen table corner | `Node.Sticky(ui.StickyTop(0))` | :badge[L1]{variant="tip"} | Clamps purely in L1 within direct parent section bounds. |
| Large virtualized list (1k–1M+ rows) | `Node.Scroll()` + `ui.For` / `ui.ForN` ([`/reference/core/roots-scopes-and-state`](/reference/core/roots-scopes-and-state)) | :badge[L1]{variant="tip"} + :badge[L2]{variant="info"} | Requires bounded scrollport; refills when scroll moves `> 25%` of overscan. |
| 2D canvas pan/zoom, custom drag handle, scrubber | `Node.OnPan(ui.PanOpts{...})` | :badge[L2]{variant="info"} | Pointer capture, circular `Slop`, EMA velocity, click fallback. |

---

## GPU-Bound Scrolling (`Node.Scroll` and `ui.ScrollOpts`)

```go [scroll_sig.go]
func (h Node) Scroll(opts ...ScrollOpts) Node

type ScrollAxes uint8
const (
	ScrollNone       ScrollAxes = 0
	ScrollVertical   ScrollAxes = 1 << 0
	ScrollHorizontal ScrollAxes = 1 << 1
	ScrollBoth       ScrollAxes = ScrollVertical | ScrollHorizontal
)
```

`Node.Scroll` defaults zero `Axes` to `ScrollVertical`, sets `hit.FlagScrollable`, and automatically applies `ui.ClipRect` unless an explicit `.Clip(...)` was set on `h` (add `.Clip(ui.ClipRounded)` when pairing `.Scroll()` with `.Radius(...)`).

### `ui.ScrollOpts` Fields

::param-field
+++
name = "State"
type = "*ui.ScrollState"
lang = "go"
+++
Optional external zero-value embeddable controller (`ui.Use[ui.ScrollState](c)`, `&ui.ScrollState{}`, or a struct field). Omit for uncontrolled scrolling.
::

::param-field
+++
name = "Axes"
type = "ui.ScrollAxes"
lang = "go"
default = "ScrollVertical"
+++
Scrollable axes bitmask: `ScrollVertical`, `ScrollHorizontal`, `ScrollBoth`, or `ScrollNone` (zero defaults to `ScrollVertical`).
::

::param-field
+++
name = "Friction"
type = "float64"
lang = "go"
default = "10.0"
+++
Discrete mouse-wheel glide decay rate in `1/s` (`1 / 100ms` slow time constant; `25ms` quick velocity-absorption constant).
::

::param-field
+++
name = "BounceStiffness / BounceDamping"
type = "float64"
lang = "go"
default = "280 / 34"
+++
Return spring parameters for rubber-band overscroll rebound and snap-point alignment. Overridden by `Spring` when `Spring.Stiffness > 0`.
::

::param-field
+++
name = "Spring"
type = "ui.SpringSpec"
lang = "go"
+++
Full return/programmatic spring spec. When `Stiffness > 0`, overrides `BounceStiffness`, `BounceDamping`, `BounceMass`, `BounceSettleEps`, and `BounceVelEps`, and becomes the default spring for animated `Ref.ScrollIntoView`.
::

::param-field
+++
name = "OverscrollResist"
type = "float64"
lang = "go"
default = "0.55"
+++
Hyperbolic rubber-band compression coefficient (`compressed = (over * resist * limit) / (limit + over * resist)`).
::

::param-field
+++
name = "OverscrollLimit"
type = "float64"
lang = "go"
default = "0 (auto)"
+++
Maximum rubber-band excursion in DIPs (`0` auto-computes `clamp(viewport * 0.30, 32, 180)`).
::

::param-field
+++
name = "WheelOverscroll"
type = "bool"
lang = "go"
default = "false"
+++
Opt-in non-sticky rubber-band overscroll for discrete mouse-wheel notches (`!precise`), bounded to `0.35 * OverscrollLimit` with `0.60 * OverscrollResist` and rebounding after `60ms` of notch quiet. When `false`, discrete notches clamp at `[0, maxScroll]`.
::

::param-field
+++
name = "SnapIntervalX / SnapIntervalY"
type = "float32"
lang = "go"
default = "0"
+++
Uniform snap-grid spacing in DIPs along X or Y (aligned on gesture/momentum end or discrete wheel target).
::

::param-field
+++
name = "SnapPointsX / SnapPointsY"
type = "[]float32"
lang = "go"
+++
Explicit snap target offsets per axis (takes precedence over `SnapInterval*`).
::

::param-field
+++
name = "OnOffset"
type = "func(x, y float32)"
lang = "go"
+++
Callback invoked on the UI thread when scroll offset changes. Do not mutate root `ui.State` inside; prefer L1 `OffsetX/Y(c)` or `ProgressX/Y(c)` channels for scroll-linked visuals.
::

---

## `*ui.ScrollState` and `Ref.ScrollIntoView`

`*ui.ScrollState` is zero-value embeddable (`&ui.ScrollState{}`, struct field, or inline via `ui.Use[ui.ScrollState](c)`, which auto-calls `Dispose()` to release L1 channels on scope unmount).

### `*ui.ScrollState` Methods (12)

| Method | Signature | Thread Rule | Behavior |
| :--- | :--- | :---: | :--- |
| `ScrollTo` | `func(x, y float32)` | :badge[Goroutine-safe]{variant="tip"} | Jumps immediately to clamped `(x, y)` DIPs (queues if called before first layout or during build). |
| `AnimateTo` | `func(x, y float32, opts ...SpringSpec)` | :badge[Goroutine-safe]{variant="tip"} | Springs to clamped `(x, y)` DIPs using optional `SpringSpec` (or container's default bounce spring). |
| `ScrollBy` | `func(dx, dy float32)` | :badge[Goroutine-safe]{variant="tip"} | Relative jump from live L1 offset by `(dx, dy)` DIPs. |
| `ApplyScroll` | `func(dx, dy float32, phase input.ScrollPhase, precise bool)` | :badge[Goroutine-safe]{variant="tip"} | Feeds a synthetic wheel/trackpad delta directly into L1 `ScrollState` physics and wakes the surface. |
| `Offset` | `func() (x, y float32)` | :badge[Goroutine-safe]{variant="tip"} | Reads the latest live L1 scroll offset in DIPs (or queued target if pending). |
| `ContentSize` | `func() (w, h float32)` | :badge[Goroutine-safe]{variant="tip"} | Last measured content extent `(contentW, contentH)` in DIPs. |
| `ViewportSize` | `func() (w, h float32)` | :badge[Goroutine-safe]{variant="tip"} | Last measured scroll viewport `(viewportW, viewportH)` in DIPs. |
| `Dispose` | `func()` | :badge[Goroutine-safe]{variant="tip"} | Releases all L1 scroll and progress channels (`ui.Use[ui.ScrollState](c)` invokes this automatically on unmount). |
| `OffsetX` / `OffsetY` | `func(c *Ctx) Channel` | :badge[UI thread only]{variant="warning"} | Live L1 scroll offset `Channel` in DIPs (zero L2 rebuilds). |
| `ProgressX` / `ProgressY` | `func(c *Ctx) Channel` | :badge[UI thread only]{variant="warning"} | Live L1 `[0..1]` progress `Channel` (`clamp01(offset / maxOffset)`, compiled as L1 `ExprMul` → `ExprClamp`). |

### `(*ui.Ref).ScrollIntoView`

```go [scroll_into_view_sig.go]
func (r *Ref) ScrollIntoView(opts ...ScrollIntoOpts) // Goroutine-safe (marshals via Root.Post off UI thread)

type ScrollIntoOpts struct {
	Margin  Edge       // extra breathing room around target rect (default 0)
	Animate bool       // false = snap immediately; true = spring animate
	Spring  SpringSpec // overrides container ScrollOpts.Spring when Stiffness > 0 or Instant
}
```

::param-field
+++
name = "Margin"
type = "ui.Edge"
lang = "go"
default = "Edge{}"
+++
Extra margin in DIPs expanded around the target node's bounds before clamping into each ancestor viewport.
::

::param-field
+++
name = "Animate"
type = "bool"
lang = "go"
default = "false"
+++
When `true`, animates each ancestor scroll channel with a spring; when `false`, snaps immediately.
::

::param-field
+++
name = "Spring"
type = "ui.SpringSpec"
lang = "go"
default = "container ScrollOpts.Spring"
+++
Custom spring for animated reveal. When `Stiffness <= 0 && !Instant`, inherits the scrolled container's `ScrollOpts.Spring`.
::

`ScrollIntoView` realizes deferred/virtualized ancestors first, then walks every enclosing `.Scroll()` ancestor up to any `Node.Portal` boundary, scrolling each axis by the minimal distance required to bring the target rect inside the viewport.

---

## The `1e6` Scrollport Invariant & Trackpad Axis-Dominance Routing

### The `1e6` Scrollport Layout Invariant (`ui/layout.go`)

::callout
+++
type = "caution"
title = "scrollUnbounded = 1e6 DIP — two mandatory scrollport rules"
+++
1. **Bound the scroll container along its scroll axis.** A vertical `.Scroll()` sized `H(ui.Auto)` or `H(ui.Hug)` expands to hug all children (`maxScroll == 0`), disabling both scrolling and `ui.For` / `ui.ForN` virtualization. Always constrain with `Px`, `Fill`/`Flex` inside a bounded ancestor, or `MaxH`/`MaxW`.
2. **Never place `ui.Fill`, `ui.Pct(...)`, or `ui.Spacer` along the scroll axis inside `.Scroll()`.** During layout, `.Scroll()` passes `scrollUnbounded = 1e6` DIPs on every enabled scroll axis — `Fill`, `Pct`, and `Spacer` children inflate to **1,000,000 DIPs**! Size scroll-axis children with `ui.Hug`, `ui.Auto`, or `ui.Px(...)`.
::

### Input Physics and Virtualization Prefetch

- **Trackpad / touch (`Precise == true`):** 1:1 offset tracking inside `[0, maxScroll]`; hyperbolic rubber-band compression beyond bounds (`OverscrollResist: 0.55`, auto limit `clamp(viewport*0.30, 32, 180)` DIPs); EMA gesture velocity (clamped to `±1200` DIP/s, zeroed if finger pauses `> 100ms`); momentum edge capture transfers impact velocity directly into the return spring (`280 / 34`).
- **Discrete wheel (`Precise == false`):** Exact overdamped 2-time-constant glide (`100ms` slow / `25ms` quick), accumulating same-direction notches and resetting velocity on direction reversal.
- **Virtualized overscan refill:** Inside bounded `.Scroll()` containers hosting `ui.For` or `ui.ForN`, L1 sends `ViewportNeed` when scroll moves `> 25%` (`viewportPrefetchTriggerRatio = 0.25`) of the overscan window (`max(viewportExtent*2, 1024)` DIPs).

### Trackpad Axis-Dominance, Target Locking & Swipe Passthrough (`internal/rt/hit/router_state.go`)

L1 `hit.Router.handleScroll` resolves scroll targets deterministically without waking L2:

1. **Shift+wheel horizontal swap:** When `input.ModShift` is held with vertical-only wheel (`DX == 0 && DY != 0`), L1 remaps `(DX, DY) -> (DY, 0)` before target lookup so horizontal scrollers work seamlessly with standard mice.
2. **Dominant-axis selection (`findScrollTarget`):** Computes `domX = |dx| > |dy|` and `domY = |dy| > |dx|`. Walks hit regions front-to-back and selects the innermost scroll container matching the dominant axis that still has scroll room (`canScrollChannel`: `offset < maxOffset - 0.5` for `delta > 0`, `offset > minOffset + 0.5` for `delta < 0`).
3. **Nested scroll chaining:** If the innermost container on the dominant axis is already at its edge, routing chains upward to the nearest ancestor that can consume that axis; if no ancestor can consume, falls back to the innermost matching container so edge rubber-banding still engages.
4. **Gesture and momentum target lock:** Once a trackpad gesture starts (`ScrollPhaseMayBegin`, `ScrollPhaseBegan`, or first `ScrollPhaseChanged`), `Router` locks `r.scroll` to that `(NodeID, Gen)` for the entire gesture — subsequent `Changed` / `Ended` / `Cancelled` events never jump to another scroller even if the target hits its edge or another pane moves under the cursor. On `ScrollPhaseEnded`, the lock hands off to `r.momentum` so OS momentum frames stay locked to the same container until `ScrollPhaseEnded` or a new gesture starts.
5. **macOS two-finger swipe passthrough (`internal/os/darwin/swipe.go`):** When `ev.Swipe && domX` and no horizontal scroller can consume the delta, `findScrollTarget` skips the fallback capture and returns unhandled so macOS `swipeTrack` (`>= 60` DIP horizontal travel with `|dy| < |dx| * 0.5`) can dispatch back/forward navigation.

---

## Sticky Positioning (`Node.Sticky` and `ui.StickyOpts`)

```go [sticky_sig.go]
func (h Node) Sticky(opts StickyOpts) Node

type StickyOpts struct {
	Top, Bottom, Left, Right             float32
	PinTop, PinBottom, PinLeft, PinRight bool
}

func StickyTop(dp float32) StickyOpts    // StickyOpts{Top: dp, PinTop: true}
func StickyBottom(dp float32) StickyOpts // StickyOpts{Bottom: dp, PinBottom: true}
func StickyLeft(dp float32) StickyOpts   // StickyOpts{Left: dp, PinLeft: true}
func StickyRight(dp float32) StickyOpts  // StickyOpts{Right: dp, PinRight: true}
```

### `ui.StickyOpts` Fields

::param-field
+++
name = "Top / Bottom / Left / Right"
type = "float32"
lang = "go"
default = "0"
+++
Pinned inset distance in DIPs from the corresponding edge of the enclosing `.Scroll()` viewport (active only when the matching `Pin*` flag is `true`).
::

::param-field
+++
name = "PinTop / PinBottom / PinLeft / PinRight"
type = "bool"
lang = "go"
default = "false"
+++
Enables L1 sticky clamping along each edge. Combine axes (e.g. `PinTop: true, PinLeft: true`) for frozen table corners. **Precedence:** `PinTop` overrides `PinBottom`; `PinLeft` overrides `PinRight`.
::

### L1 Clamping Contract (`ui/sticky.go`)

- Resolves the nearest enclosing `.Scroll()` ancestor and **stops at any `Node.Portal` boundary**.
- Clamps the sticky node's L1 transform strictly within its **direct parent section's rect** (mirroring CSS `position: sticky`). Direct children of the `.Scroll()` container stay pinned across the full scroll content range.
- Runs 100% in L1 (`0` L2 rebuilds during scroll) and does not mutate committed layout `Rect` values.

---

## Pointer Pan Gestures (`Node.OnPan`, `ui.PanOpts`, `ui.PanEvent`)

```go [pan_sig.go]
func (h Node) OnPan(opts PanOpts) Node

type PanPhase uint8
const (
	PanStart  PanPhase = iota + 1 // 1 — fired once when pointer crosses Slop
	PanMove                       // 2 — fired on each captured move (also immediately after PanStart)
	PanEnd                        // 3 — fired on matching button release after drag started
	PanCancel                     // 4 — fired on pointer cancel or if Disabled flips true mid-drag
)
```

`Node.OnPan` marks `h` `Opaque: true` with `hit.FlagCapturable`, retains gesture state keyed by `h.Key()`, acquires pointer capture on `OnPointerDown`, disambiguates click vs drag using circular distance `math.Hypot(dx, dy) < slop`, computes EMA-smoothed velocity (`0.55*prev + 0.45*inst` for `0.5ms < dt < 250ms`), and swaps the node/surface cursor live between `Cursor` and `DragCursor`.

### `ui.PanOpts` Fields

::param-field
+++
name = "Button"
type = "int"
lang = "go"
default = "0"
+++
Mouse button index that initiates panning (`0` = primary button).
::

::param-field
+++
name = "Slop"
type = "float32"
lang = "go"
default = "4"
+++
Circular pointer travel in DIPs required before `PanStart` fires. Set `< 0` (e.g. `-1`) for immediate drag start on the first move event.
::

::param-field
+++
name = "Disabled"
type = "bool"
lang = "go"
default = "false"
+++
Disables panning and cancels any active drag with `PanCancel`. Automatically inherits `ui.EnvDisabled()` when `false`.
::

::param-field
+++
name = "Cursor / DragCursor"
type = "input.Cursor"
lang = "go"
default = "CursorGrab / CursorGrabbing"
+++
Idle hover cursor and active drag cursor applied automatically on `PanStart` / `PanEnd` / `PanCancel`.
::

::param-field
+++
name = "OnPan"
type = "func(*ui.PanEvent)"
lang = "go"
+++
Gesture lifecycle callback invoked on `PanStart`, `PanMove`, `PanEnd`, and `PanCancel`.
::

::param-field
+++
name = "OnClick"
type = "func(*ui.InputEvent)"
lang = "go"
+++
Click fallback invoked on pointer release **only** when the pointer never crossed `Slop` (and `!Disabled`).
::

::param-field
+++
name = "OnHover"
type = "func(bool)"
lang = "go"
+++
Optional hover enter/leave callback forwarded while `!Disabled`.
::

### `ui.PanEvent` Fields

| Field | Type | Semantics |
| :--- | :--- | :--- |
| `Phase` | `ui.PanPhase` | `PanStart`, `PanMove`, `PanEnd`, or `PanCancel`. |
| `WindowX` / `WindowY` | `float32` | Current pointer coordinates in window DIPs. |
| `StartX` / `StartY` | `float32` | Pointer coordinates where `OnPointerDown` began. |
| `DX` / `DY` | `float32` | Cumulative displacement (`Window - Start`) in DIPs. |
| `StepX` / `StepY` | `float32` | Incremental delta since the previous event (`DX/DY` on `PanStart`, `0` on `PanCancel`). |
| `VelX` / `VelY` | `float32` | EMA-smoothed pointer velocity in DIPs/s (`0.55*prev + 0.45*inst`). |
| `Button` | `int` | Mouse button index. |
| `Mods` | `input.Modifiers` | Active keyboard modifiers (`ModShift`, `ModCtrl`, `ModAlt`, `ModSuper`, `ModPrimary`). |
| `Timestamp` | `time.Duration` | Monotonic event timestamp. |

---

## Hard Invariants and Anti-Patterns

- **Respect the `1e6` scrollport invariant:** Never nest `Fill`, `Pct`, or `Spacer` along the scroll axis of `.Scroll()`, and never leave `.Scroll()` unbounded (`Auto`/`Hug`) on its scroll axis.
- **Sticky paint order and clipping:** Give sticky headers an opaque `.Bg(...)` and positive `.ZOrder(10)` so scrolled rows paint behind them. Put `.Clip(ui.ClipRounded)` on the `.Scroll()` container — putting a clip on an inner section moves with the section.
- **`OnPan` is 2D (no built-in axis lock):** `Node.OnPan` delivers full 2D `(DX, DY, StepX, StepY)` after circular `Slop`. For single-axis splitters or scrubbers, lock or project the axis inside your `OnPan` callback (or use [`kit/pane.SplitPane`](/reference/kit/pane)).
- **Do not overwrite `OnPan`'s input hooks:** `Node.OnPan` attaches `Node.Input(...)` for pointer capture; pass `PanOpts.OnClick` and `PanOpts.OnHover` instead of chaining a second `.OnClick` / `.OnHover` that could conflict.
- **Keep channel bindings on the UI thread:** `*ui.ScrollState` commands (`ScrollTo`, `AnimateTo`, `ScrollBy`, `ApplyScroll`, `Offset`, `ContentSize`, `ViewportSize`, `Dispose`) and `(*ui.Ref).ScrollIntoView` are goroutine-safe; `OffsetX/Y(c)` and `ProgressX/Y(c)` require an active UI-thread `*ui.Ctx`.

## Probes and Verification

- **Layout audit for `1e6` traps:** Run `go tool etch ctl --json audit layout` to catch `parent_overflow`, `clipped_empty`, and accidental `1e6` DIP scroll children ([`/reference/tooling/ctl`](/reference/tooling/ctl)).
- **Live scroll/motion inspection:** Check `go tool etch ctl --json motion status` to verify bounce springs and wheel smoothing settle to `active_tracks == 0`, and `go tool etch ctl scroll <x> <y> <dx> <dy>` for live scroll automation.
- **Headless `uitest` verification:** Use `tv.Scroll(x, y, dx, dy)`, `tv.Drag(x0, y0, x1, y1)`, or `tv.SendEvent(uitest.Event{Kind: uitest.PointerScroll, Precise: true, ScrollPhase: input.ScrollPhaseBegan, ...})` followed by `tv.Settle(120)` and `tv.IdleStatus()` ([`/reference/tooling/uitest`](/reference/tooling/uitest)).
