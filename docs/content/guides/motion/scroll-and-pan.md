+++
title = "Scroll, Sticky, and Pan"
nav_title = "Scroll and Pan"
description = "GPU-bound inertial scrolling, scroll-linked channels, sticky headers, and pointer pan gestures."
+++

# Scroll, Sticky, and Pan

Scrolling, rubber-band overscroll, momentum edge capture, discrete wheel smoothing, and sticky clamping run directly inside [`ChannelBank`](./motion.md) :badge[L1]{variant="tip"} with zero L2 rebuilds. Package `ui` also provides `Node.OnPan` drag gestures. For headless scrollbars and resizable split views, see [`kit/pane`](../kit/pane.md).

## Scroll Geometry, Sticky Clamping and Rubber-Band Physics

```lineform
title "Scroll Geometry, Sticky Clamping & Rubber-Band Physics"

row gap=3.5 align=center {
  col gap=1.2 align=stretch {
    over_top: box "Overscroll (32..180 DIP)" border=dashed detail="Rubber-band limit above MinOffset"
    group vp "Viewport (ClipRect / ClipRounded)" badge="BOUNDED" {
      col gap=1 align=stretch {
        sticky: box "StickyTop(0) · ZOrder(10)" accent detail="Clamped within parent section bounds"
        group sec "Section Bounds" {
          col gap=0.8 align=stretch {
            r1: box "Row (Hug / Px)" fill=dots
            r2: box "Row (Hug / Px)" fill=dots
          }
        }
      }
    }
    over_bot: box "ContentSize Below Fold" fill=hatch detail="Clamped to [MinOffset, MaxOffset]"
  }
  col gap=1.8 align=stretch {
    phys: box "motion.ScrollState" accent detail="Wheel decay 10.0/s, edge bounce spring 280/34"
    chan: box "OffsetY / ProgressY" detail="Live ui.Channel patched on GPU with zero L2 rebuilds"
    trap: box "scrollUnbounded = 1e6" fill=hatch color=red detail="Never place Fill, Pct, or Spacer along the scroll axis"
  }
}

phys -> over_top "bounce" style=dashed
phys -> vp.sticky "clamp" style=signal
vp.sticky -> vp.sec.r1 style=dashed
vp.sec.r1 -> vp.sec.r2 style=dashed
vp.sec.r2 -> chan style=signal
trap -> over_bot "unbounded axis" style=dashed
```

## GPU-Bound Scrolling (`Node.Scroll` and `ui.ScrollState`)

`.Scroll()` automatically clips children with `ui.ClipRect` unless an explicit clip mode is set (add `.Clip(ui.ClipRounded)` only when pairing with `.Radius(...)`).

```go [scroll_list.go]
scroll := ui.Use[ui.ScrollState](c)

ui.Col(c).
	Size(ui.Fill, ui.Px(320)). // Bounded height required for vertical scrolling
	Radius(8).
	Clip(ui.ClipRounded).
	Scroll(ui.ScrollOpts{
		State: scroll,
		Axes:  ui.ScrollVertical,
	}).
	Body(func() {
		for i := range 100 {
			ui.Text(c, fmt.Sprintf("Row %d", i), ui.TextStyle{Size: 14}).PadAll(8)
		}
	})
```

::callout
+++
type = "warning"
title = "Two scrollport layout rules (ui/layout.go)"
+++
1. **Bound the scroll axis.** A vertical `.Scroll()` with `H(ui.Auto)` / `H(ui.Hug)` expands to hug all children (`maxScroll == 0`), never scrolls, and disables `ui.For` virtualization. Use `Px`, `Flex(1)`/`Fill` inside a bounded parent, or `MaxH`.
2. **Never place `Fill`, `Pct`, or `ui.Spacer` along the scroll axis (**`1e6` DIP trap**).** `.Scroll()` passes `scrollUnbounded = 1e6` DIPs on its scroll axis, inflating those children to 1,000,000 DIPs. Size scroll-axis children with `Hug`, `Auto`, or `Px`.
::

- **Trackpad / touch**: 1:1 tracking inside `[MinOffset, MaxOffset]`, hyperbolic rubber-band resistance (`OverscrollResist: 0.55`, auto `OverscrollLimit = clamp(viewport * 0.30, 32, 180)` DIPs), and momentum edge capture into the bounce spring.
- **Discrete wheel**: Exponential smoothing (`defaultWheelFriction = 10.0` `1/s`, i.e. `1/100ms`), accumulating same-direction clicks and resetting on reversal. Clamps at edges by default; set `WheelOverscroll: true` for opt-in non-sticky edge rubber-banding (bounded to `0.35 * OverscrollLimit`, releasing into a crisp critically-damped return spring after `60ms` of notch quiet).
- **Reduce motion**: Wheel smoothing, bounce, and programmatic springs snap straight to the clamped target.

### `ui.ScrollOpts`

::param-field
+++
name = "State"
type = '*ui.ScrollState'
+++
External zero-value embeddable controller (e.g. `ui.Use[ui.ScrollState](c)`, `&ui.ScrollState{}`, or an embedded struct field). Omit for uncontrolled scrolling.
::

::param-field
+++
name = "Axes"
type = 'ui.ScrollAxes'
default = "ScrollVertical"
+++
`ScrollVertical`, `ScrollHorizontal`, `ScrollBoth`, or `ScrollNone`.
::

::param-field
+++
name = "Friction"
type = 'float64'
default = "10.0"
+++
Discrete wheel decay rate in `1/s` (`1 / 100ms`, `motion/scroll.go`).
::

::param-field
+++
name = "BounceStiffness / BounceDamping"
type = 'float64'
default = "280 / 34"
+++
Overscroll and snap return spring parameters.
::

::param-field
+++
name = "Spring"
type = 'ui.SpringSpec'
+++
Overrides `BounceStiffness`/`BounceDamping` when `Stiffness > 0` and sets default spring for animated `ScrollIntoView`.
::

::param-field
+++
name = "OverscrollResist"
type = 'float64'
default = "0.55"
+++
Rubber-band compression coefficient.
::

::param-field
+++
name = "OverscrollLimit"
type = 'float64'
default = "0 (auto)"
+++
Max overscroll DIPs (`0` = `clamp(viewport * 0.30, 32, 180)`).
::

::param-field
+++
name = "WheelOverscroll"
type = 'bool'
default = "false"
+++
Enables non-sticky L1 rubber-band overscroll for discrete mouse-wheel notches (`!precise`). When `false`, discrete wheel notches clamp at `[0, maxScroll]`.
::

::param-field
+++
name = "SnapIntervalX / SnapIntervalY"
type = 'float32'
+++
Uniform snap grid interval in DIPs per axis.
::

::param-field
+++
name = "SnapPointsX / SnapPointsY"
type = '[]float32'
+++
Explicit sorted snap target offsets (takes precedence over interval).
::

::param-field
+++
name = "OnOffset"
type = 'func(x, y float32)'
+++
Invoked when scroll offset changes. Avoid mutating root `ui.State` inside; prefer L1 `OffsetY(c)` / `ProgressY(c)`.
::

### `*ui.ScrollState` and Scroll-Linked Channels

`*ui.ScrollState` mutation and query methods are mutex-protected and **goroutine-safe** (commands before first layout are queued). `OffsetX/Y(c)` and `ProgressX/Y(c)` require an active UI-thread `*ui.Ctx`.

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `ui.Use[ui.ScrollState](c)` / `&ui.ScrollState{}` | zero-value embeddable | Embed directly in a struct, allocate with `&ui.ScrollState{}`, or retain inline via `ui.Use[ui.ScrollState](c)` (auto-releases L1 channels on unmount) |
| `s.ScrollTo` | `func(x, y float32)` | Jumps to clamped `(x, y)` DIPs |
| `s.AnimateTo` | `func(x, y float32, opts ...SpringSpec)` | Springs to clamped `(x, y)` DIPs |
| `s.ScrollBy` | `func(dx, dy float32)` | Relative jump by `(dx, dy)` DIPs |
| `s.ApplyScroll` | `func(dx, dy float32, phase input.ScrollPhase, precise bool)` | Feeds synthetic delta into physics pipeline |
| `s.Offset` | `func() (x, y float32)` | Latest live L1 offset in DIPs |
| `s.ContentSize` / `s.ViewportSize` | `func() (w, h float32)` | Last measured extent in DIPs |
| `s.OffsetX` / `s.OffsetY` | `func(c *Ctx) Channel` | Live L1 scroll offset channel (zero L2 rebuilds) |
| `s.ProgressX` / `s.ProgressY` | `func(c *Ctx) Channel` | Live L1 `[0..1]` progress channel (`offset / maxOffset`) |

```go [scroll_progress.go]
scroll := ui.Use[ui.ScrollState](c)
prog := scroll.ProgressY(c)
_ = scroll.OffsetY(c).Smoothstep(c, 0, 24) // e.g. header shadow opacity

bar := ui.Box(c).H(ui.Px(3)).W(ui.Fill).Bg(ui.Hex(0x3B82F6)).
	TransformOrigin(0, 0.5)
bar.Bind().ScaleX(prog)
```

### `ScrollIntoView`

Goroutine-safe on `*ui.Ref` (runs inline on the UI thread and marshals automatically off-thread); walks nested scroll containers up to any portal boundary:

```go [scroll_into_view.go]
targetRef.ScrollIntoView(ui.ScrollIntoOpts{
	Margin:  ui.EdgeAll(12),
	Animate: true,
	Spring:  ui.SpringSnappy().ForDIP(),
})
```

## Sticky Headers (`Node.Sticky`)

Pins a descendant inside `.Scroll(...)` purely in L1, clamped within its direct parent section bounds (just like CSS `position: sticky`). Direct children of the scroll container stay pinned across the entire scroll range.

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `ui.StickyTop` | `func(dp float32) StickyOpts` | Pins top edge with `dp` inset |
| `ui.StickyBottom` | `func(dp float32) StickyOpts` | Pins bottom edge with `dp` inset |
| `ui.StickyLeft` | `func(dp float32) StickyOpts` | Pins left edge with `dp` inset |
| `ui.StickyRight` | `func(dp float32) StickyOpts` | Pins right edge with `dp` inset |
| `ui.StickyOpts` | `{Top, Bottom, Left, Right float32; PinTop, PinBottom, PinLeft, PinRight bool}` | Combine axes (e.g. frozen table corner). `PinTop` beats `PinBottom`; `PinLeft` beats `PinRight`. |

```go [sticky_sections.go]
ui.Col(c).Size(ui.Fill, ui.Px(400)).Scroll().Body(func() {
	for _, section := range sections {
		ui.Col(c).W(ui.Fill).Body(func() {
			ui.Row(c).W(ui.Fill).PadXY(12, 6).
				Bg(ui.Hex(0x0F172A)).
				Sticky(ui.StickyTop(0)).
				ZOrder(10).
				Body(func() {
					ui.Text(c, section.Title, ui.TextStyle{Size: 12, Weight: 600})
				})
			for _, row := range section.Rows {
				renderRow(c, row)
			}
		})
	}
})
```

## Drag-to-Pan (`Node.OnPan`)

Pointer-captured drag gestures with slop disambiguation, EMA-smoothed velocity (`0.55*prev + 0.45*inst`), automatic cursor switching, and click fallback when release happens before `Slop`.

### `ui.PanOpts`

::param-field
+++
name = "Button"
type = 'int'
default = "0"
+++
Mouse button index (`0` = primary).
::

::param-field
+++
name = "Slop"
type = 'float32'
default = "4"
+++
DIP threshold before `PanStart`. Set `< 0` (e.g. `-1`) for immediate drag start.
::

::param-field
+++
name = "Disabled"
type = 'bool'
default = "false"
+++
Disables panning (inherits `ui.EnvDisabled`).
::

::param-field
+++
name = "Cursor / DragCursor"
type = 'input.Cursor'
default = "CursorGrab / CursorGrabbing"
+++
Idle and active drag cursors.
::

::param-field
+++
name = "OnPan"
type = 'func(*ui.PanEvent)'
+++
Fires for `PanStart`, `PanMove`, `PanEnd`, `PanCancel`.
::

::param-field
+++
name = "OnClick"
type = 'func(*ui.InputEvent)'
+++
Fires on release if pointer never crossed `Slop`.
::

::param-field
+++
name = "OnHover"
type = 'func(bool)'
+++
Optional hover callback.
::

`ui.PanEvent` fields: `Phase` (`PanPhase`), `WindowX`/`WindowY`, `StartX`/`StartY`, `DX`/`DY` (cumulative), `StepX`/`StepY` (incremental), `VelX`/`VelY` (DIPs/s), `Button`, `Mods`, `Timestamp`.

```go [pan_zoom_canvas.go]
type panZoomState struct {
	PanX, PanY, Zoom ui.State[float32]
	Drag             ui.State[bool]
}

func PanZoomCanvas(c *ui.Ctx, content func()) ui.Node {
	st := ui.Use[panZoomState](c, func(s *panZoomState) {
		s.Zoom.Set(1)
	})

	return ui.Box(c).
		Fill().
		Clip(ui.ClipRect).
		OnPan(ui.PanOpts{
			Slop: 3,
			OnPan: func(ev *ui.PanEvent) {
				switch ev.Phase {
				case ui.PanStart:
					st.Drag.Set(true)
				case ui.PanMove:
					st.PanX.Set(st.PanX.Peek() + ev.StepX)
					st.PanY.Set(st.PanY.Peek() + ev.StepY)
				case ui.PanEnd, ui.PanCancel:
					st.Drag.Set(false)
					if ev.Phase == ui.PanEnd {
						st.PanX.Set(st.PanX.Peek() + ev.VelX*0.12)
						st.PanY.Set(st.PanY.Peek() + ev.VelY*0.12)
					}
				}
			},
		}).
		Input(ui.Input{
			OnScroll: func(ev *ui.InputEvent) {
				if ev.Mods&(input.ModCtrl|input.ModSuper) != 0 {
					next := min(max(st.Zoom.Peek()*(1-ev.DY*0.002), 0.25), 4.0)
					st.Zoom.Set(next)
					ev.StopPropagation()
				}
			},
		}).
		Body(func() {
			ui.Scope(c, func(c *ui.Ctx) {
				panSpec := ui.SpringSnappy().ForDIP()
				if st.Drag.Get(c) {
					panSpec.Instant = true // 1:1 tracking during drag, spring glide on release
				}
				x := ui.Spring(c, st.PanX.Get(c), panSpec)
				y := ui.Spring(c, st.PanY.Get(c), panSpec)
				z := ui.Spring(c, st.Zoom.Get(c), ui.SpringSnappy())

				canvas := ui.Box(c).TransformOrigin(0, 0)
				canvas.Bind().TranslateX(x).TranslateY(y).Scale(z)
				canvas.Body(content)
			})
		})
}
```

## Pitfalls

| Pitfall | Detail | Fix |
| --- | --- | --- |
| **Goroutine safety** | `*ui.ScrollState` commands and `*ui.Ref` commands (`ScrollIntoView`, `Focus`, `Blur`, `RequestDraw`) are goroutine-safe; channel bindings `OffsetX/Y(c)` and `ProgressX/Y(c)` require an active UI-thread `*ui.Ctx`. | Call `OffsetX/Y(c)` and `ProgressX/Y(c)` only during build passes. |
| **Sticky clipping and paint order** | `.Clip(ui.ClipRounded)` on an inner section moves with the section; missing `ZOrder` lets siblings paint over sticky headers; lookup stops at `Node.Portal`. | Put `.Clip(ui.ClipRounded)` on `.Scroll()`, and set opaque `.Bg(...)` + positive `.ZOrder(10)` on sticky headers. |
| **`ui.For` vs `ui.ForN`** | Both share the same virtualized scroll engine inside a bounded `.Scroll()` container (`O(log N)` Fenwick tree for variable heights, `O(1)` when `UniformExtent > 0`). | Use `ui.For` for keyed slices; use `ui.ForN(c, count, render, ui.ForOpts{UniformExtent: rowH, Overscan: ...})` for count-indexed data sets of 100k–1M+ fixed rows. |
| **Layout audits** | Catch `parent_overflow`, `clipped_empty`, and accidental `1e6` DIP children. | Run `go tool etch ctl audit layout`. |
