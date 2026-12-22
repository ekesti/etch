+++
title = "Layout Reference"
nav_title = "Layout"
description = "Complete API reference for Etch L2 layout: ui.Size, box model, BorderPosition, Dir/RTL, Flex (Row/Col/Spacer), Wrap, Grid/Track/GridPlacement, ZStack/Absolute/Inset, OnLayout, CustomLayout, scrollport 1e6 rules, and layout queries."
+++

# Layout Reference

`import "ekesti.dev/etch/ui"` · :badge[L2]{variant="info"} :badge[UI thread only]{variant="warning"}

Single-pass retained border-box layout inside `ui.Root`: `Box`, Flex (`Row`/`Col`/`Spacer`), `Wrap`, 2D `Grid`, `ZStack`/absolute positioning, `Sticky`, `CustomLayout`, responsive queries, and virtualized `For`/`ForN`. All lengths and coordinates are logical **DIPs** (`float32`). For mental models and visual examples, see the [Layout Guide](/guides/core/layout).

## When to Choose Sizing & Container Primitives

### `ui.Size` Mode Chooser

| Mode | `SizeKind` | Follows Parent `AlignStretch`? | Splits Flex Free Space? | Inside `.Scroll()` Main Axis (`1e6` DIP) | Use When |
| :--- | :--- | :---: | :---: | :--- | :--- |
| **`ui.Auto`** (zero value) | `SizeAuto` | **Yes** | No | Hugs content (`0` if empty leaf) | Default for containers, cards, buttons, and scrollable content columns. |
| **`ui.Hug`** | `SizeHug` | **No** (resists stretch) | No | Hugs content | Badges, chips, pills that must stay content-sized inside `AlignStretch` parents. |
| **`ui.Fill`** | `SizeFill` (weight `1`) | — | **Yes** (weight `1`) | **Trap:** resolves to `1,000,000 DIP`! | Full-viewport root (`Fill()`), main pane in `Row`/`Col`, cross-axis width in vertical scroll. |
| **`ui.Flex(w)`** | `SizeFill` | — | **Yes** (weight `w`, `<= 0` → `1`) | **Trap:** resolves to `1,000,000 DIP`! | Proportional split tracks (e.g., `Flex(1)` sidebar + `Flex(3)` content). |
| **`ui.Pct(f)`** | `SizePercent` | No | No (`f ∈ [0, 1]`) | **Trap:** fraction of `1,000,000 DIP`! | Fractional parent extents (`ui.Pct(0.5)` = 50%, **not** `50`). |
| **`ui.Px(dp)`** | `SizeFixed` | No | No | Exact `dp` DIPs | Fixed sidebars, toolbars, icons, avatars, fixed row heights. |

### Container Chooser

| Container | Flow Axis | `AlignAuto` Default | Best For |
| :--- | :--- | :--- | :--- |
| **`ui.Box(c)`** | Single box / stacked children | `AlignStart` | Cards, surfaces, buttons, single-child wrappers, positioned hosts. |
| **`ui.Row(c)`** / **`ui.Col(c)`** | Horizontal / Vertical flex | `AlignStart` | Toolbars, sidebars, stacked panes, form rows, scrollable lists. |
| **`ui.Wrap(c)`** | Horizontal multi-line wrap | `AlignStart` | Tag clouds, chip groups, responsive button bars. |
| **`ui.Grid(c)`** | 2D explicit & auto tracks | **`AlignStretch`** | Dashboards, forms, galleries, calendars, multi-column panes. |
| **`ui.ZStack(c)`** | Stacked overlay box (hugs max child) | `AlignStart` | Badges over avatars, media captions, stacked layers. |
| **`ui.Custom(c, l)`** | User `Measure` + `Arrange` | Custom | Masonry, radial menus, timelines, node graphs. |

### `BorderPosition` Layout Impact Chooser

| Constant | Content Inset | Paints Where | Relayout on Width Change? |
| :--- | :---: | :--- | :---: |
| **`ui.BorderInside`** (default) | `100%` of border width | Inside box edge (CSS `border-box`) | Yes |
| **`ui.BorderCenter`** | `50%` of border width | Half inside, half outside edge | Yes |
| **`ui.BorderOutside`** | `0%` | Purely outside box edge | No |
| **`ui.BorderOverlay`** | `0%` | Inward **over** children and clips | **No** (ideal for animated focus/selection borders) |

## Sizing & Box Model API

```go [ui_layout_size.go]
type SizeKind uint8
const (
	SizeAuto SizeKind = iota
	SizeFixed
	SizePercent
	SizeHug
	SizeFill
)

// Size is a pointer-free 8 B packed value (high 32 bits = SizeKind, low 32 = float32 bits).
type Size uint64
const (
	Auto Size = ... // zero value
	Hug  Size = ...
	Fill Size = ... // SizeFill with weight 1.0
)
func Px(dp float32) Size
func Pct(frac float32) Size    // fraction in [0, 1], NOT 0..100
func Flex(weight float32) Size // weight <= 0 defaults to 1
func (s Size) Kind() SizeKind
func (s Size) Value() float32

type Edge struct{ Top, Right, Bottom, Left float32 }
func EdgeAll(dp float32) Edge
func EdgeXY(x, y float32) Edge
func EdgeTRBL(t, r, b, l float32) Edge

type Dir uint8
const (
	DirAuto Dir = iota // Inherits parent Node.Dir, then c.Env().RightToLeft
	DirLTR
	DirRTL
)
```

### `Node` Sizing, Padding & Direction Modifiers

| Modifier | Signature | Behavior |
| :--- | :--- | :--- |
| `Size` / `W` / `H` / `Fill` | `Size(w, h Size)`, `W(Size)`, `H(Size)`, `Fill()` | Declares border-box width/height (`Fill()` is shorthand for `Size(ui.Fill, ui.Fill)`). |
| `MinW` / `MinH` / `MaxW` / `MaxH` | `func(Size) Node` | Min/max bounds accepting `Px` or `Pct`. Conflicting `Max < Min` or NaN/Inf clamps `max = max(max, min)` and emits `constraint_conflict`. |
| `Aspect` | `func(ratio float32) Node` | Enforces `width / height` ratio by deriving the unconstrained axis. |
| `Shrink` | `func(weight float32) Node` | Flex shrink weight. **Defaults to `0`** (unlike CSS `1`), except truncated horizontal `ui.Text` which auto-shrinks `1`, and `Fill`/`Flex` children which inherit `shrink = flexWeight`. |
| `Collapsed` | `func() Node` | Removes node from layout flow (`0×0`), flex gaps, and focus order while preserving retained state. |
| `Pad` / `PadAll` / `PadXY` / `PadTRBL` | `Pad(Edge)`, `PadAll(dp)`, `PadXY(x, y)`, `PadTRBL(t, r, b, l)` | Physical border-box padding in DIPs. |
| `PadStart` / `PadEnd` | `func(dp float32) Node` | Logical inline-start / inline-end padding; flips automatically under `DirRTL`. |
| `Dir` | `func(d Dir) Node` | Sets inline direction (`DirAuto`, `DirLTR`, `DirRTL`). In RTL, `Row`/`Wrap` flow right-to-left, `Grid` mirrors columns, `AlignStart`/`AlignEnd` flip horizontally, and `PadStart`/`PadEnd` swap. |

## Flex (`Row`, `Col`, `Spacer`) & `Wrap`

```go [ui_flex_wrap.go]
func Box(c *Ctx) Node
func Row(c *Ctx) Node
func Col(c *Ctx) Node
func Spacer(c *Ctx) Node // Ancestor-aware: W=Fill,H=Px(0) in Row; W=Px(0),H=Fill in Col; Fill×Fill otherwise
func Wrap(c *Ctx) Node

type Align uint8
const (
	AlignAuto         Align = iota // Resolves to AlignStart in Box/Row/Col/Wrap; AlignStretch in Grid
	AlignStart
	AlignCenter
	AlignEnd
	AlignStretch
	AlignBaseline
	AlignSpaceBetween
	AlignSpaceAround
	AlignSpaceEvenly
)
```

| Modifier | Applies To | Behavior |
| :--- | :--- | :--- |
| `Gap(dp float32)` | `Row`, `Col`, `Wrap`, `Grid` | Uniform gap between visible in-flow children (`Collapsed` and `Absolute` children consume no gap). |
| `RowColGap(row, col float32)` | `Wrap`, `Grid` | Independent vertical row gap and horizontal column gap. |
| `Align(main, cross Align)` | `Row`, `Col`, `Wrap`, `Grid`, `Box`, `ZStack` | Sets main-axis and cross-axis alignment simultaneously. |
| `Justify(main Align)` | Containers | Main-axis distribution (`Start`, `Center`, `End`, `SpaceBetween`, `SpaceAround`, `SpaceEvenly`, or `Stretch` in `Grid`). |
| `Cross(cross Align)` | Containers | Cross-axis alignment (`Start`, `Center`, `End`, `Stretch`, `Baseline`). |
| `Center()` | Containers | Shorthand for `.Align(ui.AlignCenter, ui.AlignCenter)`. |
| `AlignSelf(a Align)` | Child | Overrides parent cross-axis alignment for this child. |
| `AlignContent(a Align)` | `Wrap` | Distributes wrapped lines vertically when extra height is available. |

::callout
+++
type = "note"
title = "ui.Spacer ancestor-aware sizing"
+++
`ui.Spacer(c)` walks ancestors (skipping `nodeScope`): inside `ui.Row`, it sets `W = Fill, H = Px(0)`; inside `ui.Col`, it sets `W = Px(0), H = Fill`; only outside `Row`/`Col` does it set `Size(Fill, Fill)`. Because it leaves the cross axis at `0`, a `Spacer` never inflates a `Row`'s height or a `Col`'s width.
::

## Grid Layout (`ui.Grid`, `Track`, `GridPlacement`)

```go [ui_grid.go]
func Grid(c *Ctx) Node

type TrackKind uint8
const (
	TrackKindAuto TrackKind = iota
	TrackKindFixed
	TrackKindFr
	TrackKindMinContent
	TrackKindMaxContent
	TrackKindFitContent
	TrackKindMinMax
)

type Track struct { Kind TrackKind; Min, Max float32 } // 12 B, 0 GC pointers
func TrackAuto() Track
func TrackFixed(dp float32) Track
func TrackFr(fr float32) Track
func TrackMinContent() Track
func TrackMaxContent() Track
func TrackFitContent(max float32) Track
func TrackMinMax(min, max float32) Track

type GridAutoFlow uint8
const (
	GridFlowRow GridAutoFlow = iota
	GridFlowColumn
	GridFlowRowDense
	GridFlowColumnDense
)
```

| Modifier | Target | Behavior |
| :--- | :--- | :--- |
| `GridCols(tracks ...Track)` / `GridRows(tracks ...Track)` | `Grid` | Defines explicit column / row tracks. |
| `GridAutoCols(t Track)` / `GridAutoRows(t Track)` | `Grid` | Sizing rule for implicitly generated columns / rows. |
| `GridAutoFlow(f GridAutoFlow)` | `Grid` | Row-major, column-major, or dense hole-backfilling auto-placement. |
| `GridPlacement(colStart, rowStart, colSpan, rowSpan int)` | Child | **1-based** start track indices (`0` = auto-placed, `1` = first track); spans default to `1`. |
| `Span(cols, rows int)` | Child | Shorthand to set column/row span without changing start indices. |

## Stacking, Absolute Positioning & `OnLayout`

```go [ui_stack_abs.go]
func ZStack(c *Ctx) Node
```

| Modifier | Signature | Behavior |
| :--- | :--- | :--- |
| `Absolute()` | `func() Node` | Removes node from normal flow (zero impact on siblings or parent hugging size); aligns via parent alignment or `AlignSelf`. |
| `Pos(x, y float32)` | `func(x, y float32) Node` | Implicitly sets `Absolute()` and pins top-left corner to `(x, y)` DIPs inside parent. |
| `Inset` / `InsetTop` / `InsetRight` / `InsetBottom` / `InsetLeft` | `Inset(Edge)` / `Inset*(dp float32)` | Implicitly sets `Absolute()` and pins specified edges to parent (or to the **full window viewport** when combined with `.Portal(...)`). Setting both opposite edges stretches the node between them. |
| `ZOrder(z int32)` | `func(z int32) Node` | Reorders paint and hit-test order among siblings (positive or negative). |
| `Sticky(opts StickyOpts)` | `func(StickyOpts) Node` | Pins node against nearest ancestor `.Scroll()` viewport edge on L1 (`StickyTop`/`Bottom`/`Left`/`Right`). See [Scroll and Pan Reference](/reference/motion/scroll-and-pan). |
| `OnLayout(fn)` | `func(func(bounds, visible geom.RectF)) Node` | Invoked when resolved layout `bounds` or clipped `visible` rect changes (deduplicated per frame; multiple calls chain). |

## Custom Layout (`ui.Custom`, `CustomLayout`, `*LayoutCtx`)

```go [ui_custom_layout.go]
func Custom(c *Ctx, l CustomLayout) Node

type Constraints struct { MinW, MaxW, MinH, MaxH float32 }
type Size2D struct { W, H float32 }

type CustomLayout interface {
	Measure(lc *LayoutCtx, avail Constraints) Size2D
	Arrange(lc *LayoutCtx, final Size2D)
}

// *LayoutCtx (synchronous during Measure/Arrange; zero heap churn):
func (lc *LayoutCtx) ChildCount() int                          // Non-collapsed, in-flow children only
func (lc *LayoutCtx) MeasureChild(i int, c Constraints) Size2D // Measures child i and returns clamped Size2D
func (lc *LayoutCtx) PlaceChild(i int, x, y, w, h float32)     // Content-relative DIPs (pad/border auto-added)
func (lc *LayoutCtx) VisibleRect() geom.RectF                  // Local clipped visible rect
```

## Scrollport `1e6` Contract & Layout Queries

### The `scrollUnbounded = 1e6` Scrollport Contract

When `.Scroll(opts...)` is active on a container (see [Scroll and Pan Reference](/reference/motion/scroll-and-pan) for `ScrollOpts` and `ScrollState`):

1. **Bounded viewport required:** The scroll container itself **must** have a constrained size on its scroll axis (`H(ui.Px(...))`, `H(ui.Flex(1))` inside a `Fill()` parent, or `MaxH(...)`). An `Auto`/`Hug` scroll container expands to fit all children (`maxScroll == 0`), never scrolls, and disables `For`/`ForN` virtualization.
2. **`1,000,000 DIP` available space along scroll axis:** Children along an active scroll axis receive `scrollUnbounded = 1e6` DIP as available extent. Never give scroll-axis children `Fill`, `Flex`, `Pct`, or `Spacer` — use `Auto`/`Hug` or `Px` along the scroll axis (`W(ui.Fill)` is valid on the *cross* axis of a vertical scroll).
3. **Implicit rectangular clip:** `.Scroll()` implicitly applies `ClipRect` when `ClipMode == ClipNone`. Add `.Clip(ui.ClipRounded)` only when clipping to rounded/squircle corners.
4. **Overscan relayout window:** Virtualized `For`/`ForN` inside `.Scroll()` use an overscan buffer (`max(ext*2, 1024)` DIPs when `Overscan == 0`), re-running L2 layout only when scroll moves `> 25%` of overscan.

### Layout & Responsive Queries

| Query | Scope Subscription | Coordinates / Unit | Notes |
| :--- | :---: | :--- | :--- |
| `c.Viewport() geom.RectF` | **Yes** | Surface DIPs | Window-level responsive breakpoints (known before build, zero flicker). |
| `c.Scale() float32` | **Yes** | Physical px / DIP | Display DPI scale factor. |
| `c.TextScale() float32` | **Yes** | Scale multiplier | OS accessibility text scale (`1.0` if `RespectTextScale == false`). |
| `c.HighContrast() bool` | **Yes** | Boolean | OS high-contrast preference. |
| `c.EffectiveDir() Dir` | **Yes** | `DirLTR` / `DirRTL` | Resolved inline direction from ancestor `Node.Dir` and `Env().RightToLeft`. |
| `ref.Bounds() (geom.RectF, bool)` | No (UI thread only) | Live surface DIPs | Border-box bounds incorporating ancestor scroll offsets and transforms. |
| `ref.ContentBounds() (geom.RectF, bool)` | No (UI thread only) | Live surface DIPs | Content box inset by padding (RTL-aware) and inward borders. |
| `h.OnLayout(fn)` | Event on change | `bounds`, `visible` DIPs | Pane-local breakpoints; write boolean state (`compact.Set(bounds.W < 420)`) to avoid relayout loops. |

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Layout sharp corners"
+++
1. **`ui.Pct` is `[0, 1]`, not `0..100`:** `ui.Pct(50)` requests 5000% of parent width; write `ui.Pct(0.5)` for 50%.
2. **`Shrink` defaults to `0`, while `Fill`/`Flex` can collapse to `0px`:** Fixed/auto siblings keep their natural size unless you add `.Shrink(1)` (except truncated horizontal `ui.Text`, which auto-shrinks `1`). Conversely, `Fill`/`Flex` children start at `MinW`/`MinH = 0` and inherit `shrink = flexWeight`, so add `.MinW(...)`/`.MinH(...)` if they must never collapse to `0px`.
3. **Scrollport `1e6` blowup & unbounded scrollports:** Never put `H(ui.Fill)`, `H(ui.Pct(...))`, or `ui.Spacer` inside a vertical `.Scroll()`, and never leave the scroll container itself `H(ui.Auto)`.
4. **`GridPlacement` is 1-based:** `0` means auto-place; `1` is the first column or row.
5. **`AlignAuto` differs between Flex and `Grid`:** `AlignAuto` resolves to `AlignStart` in `Box`/`Row`/`Col`/`Wrap`, and **`AlignStretch` in `Grid`**. Pass `.Justify(ui.AlignStart)` / `.Cross(ui.AlignStart)` explicitly in `Grid` to opt out of stretching.
6. **`OnLayout` 3-pass cycle limit (`layout_cycle`):** Unconditionally mutating `ui.State` inside `OnLayout` reruns layout up to 3 passes per frame and then aborts with a `layout_cycle` warning. Guard writes with hysteresis (`>= 0.5 DIP`) or discrete threshold booleans.
7. **`Row` with `Spacer` or `SpaceBetween` needs bounded width:** An `Auto`-width `Row` hugs its children, leaving zero free space for `Spacer` or `AlignSpaceBetween`. Set `.W(ui.Fill)` or fixed `.W(ui.Px(...))`.
::

## Debugging & Verification Hooks

- **Runtime `DevWarning` codes:** `layout_cycle` (`> 3` `OnLayout` passes/frame) and `constraint_conflict` (`Min > Max` or NaN/Inf). See [Diagnostics Reference](/reference/tooling/diagnostics).
- **Live `etch ctl` probes:** `go tool etch ctl audit layout` (detects 0px collapsed boxes, `1e6` scrollport blowups, clipping overflows), `go tool etch ctl tree`, `go tool etch ctl pick <x> <y>`, `go tool etch ctl xray`. See [CTL Reference](/reference/tooling/ctl).
- **Headless `uitest` verification:** Inspect node geometry via `tv.MustFindTestID(id).Bounds`, verify incremental vs clean-oracle layout equivalence via `tv.AssertAuditRebuildParity()`, and assert zero warnings via `tv.AssertNoDevWarnings()`. See [UITest Reference](/reference/tooling/uitest).
