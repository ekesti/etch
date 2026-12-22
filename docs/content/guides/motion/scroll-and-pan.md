+++
title = "Scroll, Sticky, and Pan"
nav_title = "Scroll and Pan"
description = "Mental models and recipes for GPU-bound inertial Node.Scroll, the 1e6 scrollport rules, trackpad dominant-axis routing, sticky headers, and Node.OnPan drag gestures."
+++

# Scroll, Sticky, and Pan

Scrolling, rubber-band overscroll, momentum edge capture, discrete mouse-wheel smoothing, dominant-axis gesture locking, and sticky header clamping execute directly inside [`ChannelBank`](./motion.md) and `hit.Router` :badge[L1]{variant="tip"} with **zero L2 rebuilds**. Package `ui` also provides pointer-captured 2D drag gestures via `Node.OnPan`.

For exhaustive `ScrollOpts`, `*ui.ScrollState`, `ScrollIntoOpts`, `StickyOpts`, `PanOpts`, and `PanEvent` definitions, see the [Scroll and Pan Reference](/reference/motion/scroll-and-pan). For styled scrollbars and resizable split panes, see [`kit/pane`](/guides/kit/pane) and [`/reference/kit/pane`](/reference/kit/pane).

## GPU-Bound Scrolling and the `1e6` Scrollport Rules

Calling `.Scroll()` defaults to vertical scrolling (`ui.ScrollVertical`) and automatically clips children with `ui.ClipRect` (add `.Clip(ui.ClipRounded)` only when pairing `.Scroll()` with `.Radius(...)`).

```lineform inspector
@title "Scroll Geometry, Sticky Clamping & Rubber-Band Bounds"

row gap=2.0 align=center {
  col gap=0.6 align=stretch {
    over_top: region "Overscroll Rubber-Band (32..180 DIP)" sub="Hyperbolic resist 0.55 above MinOffset = 0" border=dashed fill=hatch color=yellow size=[19.6, 2.4] detail="Auto limit clamp(vp * 0.30, 32, 180) DIP; bounce spring 280 / 34"
    vp: group "Clipped Viewport (ClipRect / ClipRounded)" badge="BOUNDED" border=solid color=blue padding=0.65 {
      sec: group "Section Col (Sticky Clamp Bounds)" border=dashed color=cyan padding=0.55 {
        col gap=0.45 align=stretch {
          sticky: box "StickyTop(0) · ZOrder(10)" sub="Clamped in L1 inside section · 0 L2" fill=solid accent size=[17.0, 2.5] detail="Pins against nearest ancestor .Scroll() viewport edge purely in L1"
          r1: region "Row 1 · H(Auto / Px) · W(Fill)" fill=dots color=green size=[17.0, 2.0] detail="Size scroll-axis children with Auto, Hug, or Px"
          r2: region "Row 2 · H(Auto / Px) · W(Fill)" fill=dots color=green size=[17.0, 2.0]
        }
      }
    }
    below: region "Scrolled Content Below Fold (MaxOffset)" sub="Clipped outside viewport bounds" border=dashed fill=hatch size=[19.6, 2.1]
  }
  side: group "L1 Scroll State & 1e6 Layout Rules" border=dashed padding=0.7 {
    col gap=0.9 align=stretch {
      phys: box "motion.ScrollState (L1)" sub="10.0/s glide · 280/34 bounce" color=cyan size=[15.4, 3.0] detail="Stepped in L1 ChannelBank with zero L2 rebuilds; ReduceMotion snaps immediately"
      chan: box "OffsetY(c) · ProgressY(c)" sub="Live L1 ui.Channel → Node.Bind()" fill=dots color=green size=[15.4, 3.0] detail="Drives scrollbars, reading bars, and sticky header shadows without L2 rebuilds"
      trap: box "1e6 Scrollport Rule" sub="No Fill / Pct / Spacer on scroll axis" fill=hatch color=red size=[15.4, 3.0] detail="Scroll axis exposes scrollUnbounded = 1e6 DIP; container itself must be bounded"
    }
  }
}

dim vp#n:0 .. vp#s:0 "OffsetY / ProgressY [0..1]" offset=-1.5 color=blue
mark target vp.sec.sticky#w:0.5 r=0.42 color=magenta
note over_top "Momentum edge impact → bounce spring (280/34)" side=n n=1

@step "1. Bounded Viewport & Sticky Clamp" focus=[vp.sec.sticky, vp.sec.r1, vp.sec.r2, below] caption="ClipRect bounds the viewport; StickyTop(0) pins in L1 clamped inside its parent Section Col."
@step "2. Overscroll Rubber-Band Physics" focus=[over_top, side.phys] caption="Trackpad pulls beyond [0, maxScroll] stretch with 0.55 hyperbolic resistance (32..180 DIP) and bounce back."
@step "3. Live L1 Channels & 1e6 Guard" focus=[side.chan, side.trap] caption="Bind OffsetY/ProgressY in L1 for bars/shadows; never place Fill/Pct/Spacer on the 1e6 scroll axis."
```

::callout{type="warning" title="Two mandatory scrollport layout rules"}
1. **Bound the scroll axis.** A vertical `.Scroll()` with `H(ui.Auto)` or `H(ui.Hug)` expands to hug all children (`maxScroll == 0`), never scrolls, and disables `ui.For` / `ui.ForN` virtualization. Always constrain with `Px`, `Fill`/`Flex` inside a bounded ancestor, or `MaxH`/`MaxW`.
2. **Never place `ui.Fill`, `ui.Pct(...)`, or `ui.Spacer` along the scroll axis (`1e6` DIP trap).** `.Scroll()` passes `scrollUnbounded = 1e6` DIPs along each enabled scroll axis, inflating those children to **1,000,000 DIPs**. Size scroll-axis children with `Hug`, `Auto`, or `Px`.
::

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
			ui.Textf(c, "Row %d", i).FontSize(14).PadAll(8)
		}
	})
```

## Trackpad Dominant-Axis Routing, Wheel Smoothing, and Edge Bounce

Etch's L1 `hit.Router` and `motion.ScrollState` handle trackpads and discrete mouse wheels through separate, hardware-accurate paths:

- **Dominant-axis routing and target lock (`hit.Router`):** Holding `Shift` with a vertical mouse wheel swaps `DY -> DX` in L1. On any scroll event, L1 picks the innermost scroll container matching the dominant axis (`|dx| > |dy|` vs `|dy| > |dx|`) that can still consume in that direction — chaining upward if the inner container is already at its edge. Once a trackpad gesture starts (`ScrollPhaseBegan`/`Changed`), L1 **locks the target node** across the entire gesture and hands that lock off to OS momentum (`r.momentum`) on release so diagonal drift never hijacks another pane. On macOS, unconsumed horizontal two-finger swipes pass through cleanly for back/forward navigation.
- **Trackpad / touch (`Precise: true`):** 1:1 tracking inside `[0, maxScroll]`, hyperbolic rubber-band resistance (`OverscrollResist: 0.55`, auto limit `clamp(vp*0.30, 32, 180)` DIPs), and momentum edge capture directly into the bounce spring (`280 / 34`).
- **Discrete mouse wheel (`Precise: false`):** Exact overdamped 2-time-constant glide (`100ms` slow / `25ms` quick), accumulating same-direction clicks and resetting velocity on reversal. Clamps cleanly at edges by default; set `WheelOverscroll: true` for opt-in non-sticky edge rubber-banding (`0.35 * limit`, rebounding after `60ms` of notch quiet).
- **ReduceMotion:** Wheel smoothing, edge bounce, and programmatic springs snap straight to the clamped target.

```lineform inspector
@title "Trackpad Dominant-Axis Lock vs. Discrete Wheel Glide (0–500 ms)"

lanes gap=1.5 size=[36, 0] ticks=["0 ms", "100 ms", "200 ms", "300 ms", "400 ms", "500 ms"] {
  phase "Active Input / Gesture" from=0 to=220 color=blue
  phase "Coast / Bounce / Settle" from=220 to=500 color=green

  tp_in: lane "Trackpad In" {
    gest: bar "1:1 Gesture (r.scroll lock)" from=0 to=180 accent detail="Dominant-axis lock (|dx| vs |dy|); locks target across gesture"
    mom: bar "OS Momentum" from=180 to=300 color=cyan detail="Hand-off preserves r.momentum target lock during coasting; never hijacks sibling panes"
  }
  tp_out: lane "Trackpad L1" {
    trk: bar "1:1 Track" from=0 to=180 color=blue detail="Exact 1:1 tracking inside [0, maxScroll]"
    rub: bar "Rubber-Band" from=180 to=290 fill=dots color=yellow detail="0.55 hyperbolic resistance (32..180 DIP) + impact capture"
    bnc: bar "Bounce 280/34" from=290 to=430 accent detail="Return / Snap spring (280 / 34) back to edge or snap point"
    tp_z: region "0 CPU" from=430 to=500 color=green
  }
  wh_in: lane "Mouse Wheel" {
    n1: bar "Notch" from=0 to=45 color=blue detail="Shift+Wheel swaps DY -> DX; accumulates same-direction clicks"
    n2: bar "Notch" from=85 to=130 color=blue
    n3: bar "Notch" from=170 to=215 color=blue
  }
  wh_out: lane "Wheel Glide" {
    gld: bar "2-Const Glide (100ms / 25ms)" from=0 to=320 color=cyan detail="Exact overdamped 2-time-constant glide; resets velocity on reversal"
    clm: bar "Clamp / 60ms Reb." from=320 to=420 fill=hatch color=yellow detail="Clamps at edge by default; opt-in WheelOverscroll (0.35x) rebounds after 60ms quiet"
    wh_z: region "0 CPU" from=420 to=500 color=green
  }
}

tp_in.gest -> tp_out.trk style=signal
tp_in.mom -> tp_out.rub style=signal
wh_in.n1 -> wh_out.gld

@step "1. Trackpad 1:1 Lock & Momentum" focus=[tp_in.gest, tp_in.mom, tp_out.trk] wires=[tp_in.gest->tp_out.trk] caption="hit.Router locks r.scroll → r.momentum on dominant axis so diagonal drift never hijacks another pane."
@step "2. Edge Rubber-Band & Bounce Spring" focus=[tp_in.mom, tp_out.rub, tp_out.bnc, tp_out.tp_z] wires=[tp_in.mom->tp_out.rub] caption="Momentum edge impact stretches 0.55 hyperbolic rubber-band (32..180 DIP) and springs back (280/34) to 0 CPU."
@step "3. Discrete Wheel 2-Constant Glide" focus=[wh_in.n1, wh_in.n2, wh_in.n3, wh_out.gld, wh_out.clm, wh_out.wh_z] wires=[wh_in.n1->wh_out.gld] caption="Discrete wheel notches feed a 100ms/25ms overdamped glide, clamping at edges (or 60ms opt-in WheelOverscroll)."
```

## Scroll-Linked Channels and `ScrollIntoView`

`*ui.ScrollState` commands (`ScrollTo`, `AnimateTo`, `ScrollBy`, `ApplyScroll`, `Offset`, `ContentSize`, `ViewportSize`) and `(*ui.Ref).ScrollIntoView` are **goroutine-safe** (calls before first layout queue automatically). During build passes on the UI thread, read live L1 channels via `OffsetX/Y(c)` and `ProgressX/Y(c)` to drive reading bars, parallax headers, or header shadows with **zero L2 rebuilds** (never call `State.Set` inside `ScrollOpts.OnOffset`).

::code-group

```go [scroll_progress.go]
scroll := ui.Use[ui.ScrollState](c)
prog := scroll.ProgressY(c)
shadowOp := scroll.OffsetY(c).Smoothstep(c, 0, 24)

// Thin top reading bar scaled purely in L1:
ui.Box(c).H(ui.Px(3)).W(ui.Fill).Bg(ui.Hex(0x3B82F6)).
	TransformOrigin(0, 0.5).
	Bind().ScaleX(prog)

// Sticky header shadow fading in over the first 24 DIPs of scroll:
ui.Row(c).W(ui.Fill).Shadow(ui.Shadow{Color: ui.HexA(0x00000040), Blur: 12, OffsetY: 4}).
	Bind().ShadowOpacity(shadowOp)
```

```go [scroll_into_view.go]
targetRef.ScrollIntoView(ui.ScrollIntoOpts{
	Margin:  ui.EdgeAll(12),
	Animate: true,
	Spring:  ui.SpringSnappy().ForDIP(),
})
```

::

## Sticky Headers (`Node.Sticky`)

`Node.Sticky` pins a descendant inside `.Scroll(...)` purely in L1, clamped within its **direct parent section's bounds** just like CSS `position: sticky` (direct children of the scroll container stay pinned across the entire scroll range). Use `ui.StickyTop(dp)`, `StickyBottom(dp)`, `StickyLeft(dp)`, `StickyRight(dp)`, or combine axes in `ui.StickyOpts` for frozen table corners (`PinTop` beats `PinBottom`; `PinLeft` beats `PinRight`).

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

## Drag-to-Pan Gestures (`Node.OnPan`)

`Node.OnPan(ui.PanOpts{...})` implements a pointer-captured 2D drag recognizer with circular slop disambiguation (default `4` DIPs; set `< 0` for immediate drag start), automatic `CursorGrab` / `CursorGrabbing` swapping, EMA-smoothed velocity (`0.55*prev + 0.45*inst`), and an `OnClick` fallback when the pointer releases before crossing `Slop`.

Pair `Node.OnPan` with an L1 `ui.Spring` (setting `Instant: true` during drag for 1:1 tracking and releasing into a `.ForDIP()` glide spring on `PanEnd`):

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
					st.PanX.Update(func(v float32) float32 { return v + ev.StepX })
					st.PanY.Update(func(v float32) float32 { return v + ev.StepY })
				case ui.PanEnd, ui.PanCancel:
					st.Drag.Set(false)
					if ev.Phase == ui.PanEnd {
						st.PanX.Update(func(v float32) float32 { return v + ev.VelX*0.12 })
						st.PanY.Update(func(v float32) float32 { return v + ev.VelY*0.12 })
					}
				}
			},
		}).
		Input(ui.Input{
			OnScroll: func(ev *ui.InputEvent) {
				if ev.Mods&(input.ModCtrl|input.ModSuper) != 0 {
					st.Zoom.Update(func(z float32) float32 {
						return min(max(z*(1-ev.DY*0.002), 0.25), 4.0)
					})
					ev.StopPropagation()
				}
			},
		}).
		Body(func() {
			ui.Scope(c, func(c *ui.Ctx) {
				panSpec := ui.SpringSnappy().ForDIP()
				if st.Drag.Get(c) {
					panSpec.Instant = true
				}
				x := ui.Spring(c, st.PanX.Get(c), panSpec)
				y := ui.Spring(c, st.PanY.Get(c), panSpec)
				z := ui.Spring(c, st.Zoom.Get(c), ui.SpringSnappy())

				ui.Box(c).
					TransformOrigin(0, 0).
					Bind().
					TranslateX(x).TranslateY(y).Scale(z).
					Body(content)
			})
		})
}
```

## Pitfalls

| Pitfall | Detail | Fix |
| :--- | :--- | :--- |
| **Goroutine vs UI-thread split** | `*ui.ScrollState` commands and `Ref.ScrollIntoView` are goroutine-safe; `OffsetX/Y(c)` and `ProgressX/Y(c)` require an active UI-thread `*ui.Ctx`. | Only call `OffsetX/Y(c)` and `ProgressX/Y(c)` during build passes. |
| **Sticky clipping and z-order** | `.Clip(ui.ClipRounded)` on an inner section scrolls away with the section; missing `ZOrder` lets rows paint over headers; lookup stops at `Node.Portal`. | Put `.Clip(ui.ClipRounded)` on `.Scroll()`, and set opaque `.Bg(...)` + positive `.ZOrder(10)` on sticky headers. |
| **`OnPan` is 2D (no built-in axis lock)** | `Node.OnPan` reports full 2D `(DX, DY, StepX, StepY)` and installs its own `Node.Input` hook. | Project single-axis drags inside `OnPan` (or use [`kit/pane.SplitPane`](/reference/kit/pane)), and pass `PanOpts.OnClick` / `OnHover` instead of chaining separate handlers. |
| **Virtualized lists (`ui.For` vs `ui.ForN`)** | Both virtualize inside a bounded `.Scroll()` container (`O(log N)` Fenwick tree for variable heights, `O(1)` when `UniformExtent > 0`, refilling after `> 25%` overscan travel). | Use `ui.For` for keyed slices; use `ui.ForN` with `ForOpts{UniformExtent: rowH}` for 100k+ uniform rows. |
| **Silent `1e6` scrollport bugs** | Unbounded containers or `Fill`/`Spacer` scroll children silently inflate layout. | Run `go tool etch ctl audit layout` to detect `parent_overflow`, `clipped_empty`, and `1e6` children. |

For full signatures, defaults, and testing recipes, see the [Scroll and Pan Reference](/reference/motion/scroll-and-pan).
