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

```lineform
@title "Scroll Geometry, Sticky Clamping & Rubber-Band Physics"

row gap=3.0 align=center {
  col gap=1.2 align=stretch {
    over_top: box "Overscroll (32..180 DIP)" border=dashed detail="Hyperbolic rubber-band limit above MinOffset"
    vp: group "Viewport (ClipRect / ClipRounded)" badge="BOUNDED" {
      col gap=1.0 align=stretch {
        sticky: box "StickyTop(0) · ZOrder(10)" accent detail="Clamped in L1 within parent section bounds"
        sec: group "Section Bounds" {
          col gap=0.8 align=stretch {
            r1: box "Row (Hug / Px)" fill=dots detail="Size scroll-axis children with Hug, Auto, or Px"
            r2: box "Row (Hug / Px)" fill=dots
          }
        }
      }
    }
    over_bot: box "Content Below Fold" fill=hatch detail="Clamped to [MinOffset, MaxOffset]"
  }
  col gap=1.6 align=stretch {
    phys: box "motion.ScrollState" accent sub="10.0/s glide · 280/34 bounce" detail="Runs in L1 ChannelBank with zero L2 rebuilds"
    chan: box "OffsetY / ProgressY" sub="Live L1 ui.Channel" detail="Bind to scrollbars, parallax, or shadows via Node.Bind()"
    trap: box "scrollUnbounded = 1e6" fill=hatch color=red sub="No Fill / Pct / Spacer on axis" detail="Scroll axis passes 1e6 DIP constraint to children"
  }
}

phys --> over_top "bounce"
phys -> vp.sticky "L1 clamp" style=signal
vp.sticky --> vp.sec.r1 --> vp.sec.r2
vp.sec.r2 -> chan style=signal
trap --> over_bot "1e6 trap"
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

```lineform
@title "Trackpad Dominant-Axis Lock vs Discrete Wheel & Edge Bounce"

col gap=1.6 align=center {
  route: box "L1 hit.Router (PointerScroll)" accent sub="Shift+Wheel swap · domX vs domY · Chaining" detail="Selects innermost consumable scroller on dominant axis; skips fallback for macOS swipe-back"
  row gap=2.0 align=stretch {
    tp: group "Trackpad / Touch (Precise)" badge="TARGET LOCK" {
      col gap=1.0 align=stretch {
        lock: box "1:1 Track + Gesture Lock" accent sub="Locks r.scroll → r.momentum" detail="Never jumps to sibling scrollers mid-swipe or during OS coasting"
        rub: box "Hyperbolic Rubber-Band" fill=dots sub="Resist 0.55 · 32..180 DIP" detail="Captures momentum impact velocity at edges into bounce spring"
      }
    }
    wh: group "Discrete Wheel (!Precise)" badge="SMOOTH GLIDE" {
      col gap=1.0 align=stretch {
        glide: box "2-Constant Glide" sub="100ms slow · 25ms quick" detail="Accumulates same-direction notches; resets velocity on reversal"
        edge: box "Edge Clamp / WheelOverscroll" fill=hatch sub="Optional 0.35x bounce (60ms)" detail="Clamps by default; WheelOverscroll: true rebounds after 60ms quiet"
      }
    }
  }
  bounce: box "Return / Snap Spring (280 / 34) → Settled (0 CPU)" fill=solid sub="SnapPoints > SnapInterval · ReduceMotion snaps" detail="Bounces past-edge offsets back to [0, maxScroll] or nearest snap point"
}

route#w -> tp.lock#n "Precise" style=signal
route#e -> wh.glide#n "Notch"
tp.lock -> tp.rub
wh.glide -> wh.edge
tp.rub#s -> bounce#w "release / impact" style=signal
wh.edge#s -> bounce#e "settle / rebound"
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

```lineform
@title "Node.OnPan Slop Disambiguation, Capture, EMA Velocity & Click Fallback"

col gap=2.0 align=center {
  row gap=1.6 align=center {
    down: box "OnPointerDown" accent sub="Button Match · SetCapture\nrecord StartX/Y" detail="Marks node Opaque + FlagCapturable and suppresses propagation"
    slop: diamond "hypot(DX, DY)\n>= Slop (4 DIP)?" detail="Checks circular distance on OnPointerMove; Slop < 0 starts immediately"
    clk: box "OnPointerUp\nBefore Slop" sub="ReleaseCapture\n→ OnClick fallback" detail="Fires PanOpts.OnClick fallback without emitting PanStart"
  }
  drag: group "Active Pan Gesture" badge="CAPTURED" {
    row gap=1.4 align=stretch {
      start: box "PanStart + DragCursor" accent sub="Step = (DX, DY)" detail="Switches cursor to DragCursor and fires PanStart once"
      move: box "PanMove + EMA Velocity" fill=dots sub="v = 0.55·prev + 0.45·inst" detail="Streams StepX/StepY and smoothed VelX/VelY for 0.5ms < dt < 250ms"
      end: box "PanEnd / PanCancel" fill=solid sub="ReleaseCapture\n+ IdleCursor" detail="Restores idle Cursor; Disabled mid-drag fires PanCancel"
    }
  }
}

down#e -> slop#w
slop#e -> clk#w "No + Up"
slop#s -> drag.start#n "Yes" style=signal
drag.start#e -> drag.move#w style=signal
drag.move#e -> drag.end#w style=signal
```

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
