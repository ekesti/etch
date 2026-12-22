+++
title = "Layout"
nav_title = "Layout"
description = "Mental models and visual walkthroughs for Etch's single-pass retained layout engine: border-box and RTL logical insets, ui.Size modes, Flex (Row/Col/Spacer), Wrap, Grid, ZStack/Absolute/Inset, scrollports, Sticky, layout caching, CustomLayout, responsive queries, and virtualized ui.For/ForN."
+++

# Layout

Single-pass retained layout inside `ui.Root` :badge[L2]{variant="info"}: `Box`, Flex (`Row`/`Col`/`Spacer`), `Wrap`, 2D `Grid`, `ZStack`/absolute positioning, `Sticky`, `CustomLayout`, responsive queries, and virtualized `ui.For`/`ui.ForN`. All coordinates and lengths are logical **DIPs** (`float32`).

For the exhaustive modifier tables, `ui.Size` / `ui.Track` / `ui.Align` signatures, and `LayoutCtx` API, see the [Layout Reference](/reference/core/layout).

## Box Model, Border Insets, and RTL Directionality

Etch uses a **border-box** model: a node's declared `W` and `H` include its padding and inward border thickness. Child content sits inside the remaining content box (`W - inwardBorder - pad`).

Two choices control how that inner box shifts:

- **`BorderPosition`:** `BorderInside` (default) insets children by `100%` of the border width, `BorderCenter` by `50%`, `BorderOutside` by `0%` (paints outside the edge), and **`BorderOverlay`** by `0%` while stroking inward *over* children and clips. Use `BorderOverlay` for animated selection or focus borders so changing border width never shifts layout.
- **Logical padding & `Dir`:** Use `.PadStart(dp)` / `.PadEnd(dp)` instead of physical left/right when your UI supports right-to-left locales. Under `DirRTL` (explicit `.Dir(ui.DirRTL)` or inherited from `c.Env().RightToLeft`), `Row` and `Wrap` flow right-to-left, `Grid` mirrors columns, `AlignStart`/`AlignEnd` flip horizontally, and logical padding swaps automatically.
- **`.Collapsed()`:** Pulls a node out of layout (`0×0`, skipped by flex gaps and focus order) while keeping its retained state intact.

```lineform inspector
@title "Box Model, BorderPosition & RTL Logical Insets"

col gap=1.8 align=stretch {
  row gap=1.8 align=stretch {
    ltr: group "Border-Box · DirLTR (Inline →)" border=solid color=cyan padding=0.7 {
      row gap=0.35 align=stretch {
        ps: region "PadStart\n(Left)" fill=dots color=blue size=[4.8, 3.4] detail="Logical start padding maps to physical Left under DirLTR"
        c: box "Content Box" sub="W − border − pad" accent size=[9.4, 3.4] detail="Declared W/H includes padding and inward border thickness"
        pe: region "PadEnd\n(Right)" fill=hatch color=yellow size=[4.0, 3.4] detail="Logical end padding maps to physical Right under DirLTR"
      }
    }
    rtl: group "Mirrored · DirRTL (← Inline)" border=solid color=cyan padding=0.7 {
      row gap=0.35 align=stretch {
        pe: region "PadEnd\n(Left)" fill=hatch color=yellow size=[4.0, 3.4] detail="PadEnd flips to physical Left under DirRTL"
        c: box "Content Box" sub="Row · Wrap · Grid flip" color=cyan size=[9.4, 3.4] detail="Row, Wrap, Grid columns, and AlignStart/End mirror automatically"
        ps: region "PadStart\n(Right)" fill=dots color=blue size=[4.8, 3.4] detail="PadStart flips to physical Right under DirRTL"
      }
    }
  }
  pos: group "BorderPosition — Stroke Placement & Content Inset" border=dashed padding=0.7 {
    row gap=1.0 align=stretch {
      bi: group "Inside (default)" border=solid color=blue padding=0.55 {
        c: box "100% Inset" sub="Shrinks content" fill=solid size=[8.4, 2.5] detail="Matches CSS border-box; stroke insets children by 100% of border width"
      }
      bc: group "Center" border=solid color=cyan padding=0.4 {
        c: box "50% In · 50% Out" sub="Straddles edge" fill=dots color=cyan size=[8.7, 2.5] detail="Half of border width insets content, half extends outward"
      }
      bo: group "Outside" border=dashed color=green padding=0.3 {
        c: box "0% Inset" sub="Outside box" color=green size=[8.9, 2.5] detail="Paints purely outside box edge with zero layout shift"
      }
      bv: group "Overlay" border=solid color=magenta padding=0.3 {
        c: box "0% Inset · Over" sub="Focus / select ring" accent fill=hatch size=[8.9, 2.5] detail="Strokes inward over children & clips without shifting layout"
      }
    }
  }
}

dim ltr#n:0 .. ltr#n:1 "Declared W (Border-Box)" offset=-1.3 color=cyan
dim rtl#n:0 .. rtl#n:1 "DirRTL swaps Start ↔ End" offset=-1.3 color=cyan
mark cross ltr#n:0 color=yellow

@step "1. Border-Box & Logical Insets" focus=[ltr.ps, ltr.c, ltr.pe] caption="Declared W/H is border-box: inward border + PadStart/PadEnd shrink the remaining content box."
@step "2. DirRTL Automatic Mirror" focus=[rtl.pe, rtl.c, rtl.ps] caption="Under DirRTL, PadStart/PadEnd swap sides and Row, Wrap, Grid, and AlignStart/End mirror automatically."
@step "3. BorderPosition Strokes" focus=[pos.bi.c, pos.bc.c, pos.bo.c, pos.bv.c] caption="Inside (100%) and Center (50%) inset content; Outside and Overlay (0%) never shift layout."
```

## Sizing Intuition (`ui.Size`, Limits, and Aspect Ratio)

`ui.Size` is a pointer-free 8-byte value encoding how a node negotiates space along each axis (`W` and `H`). The two distinctions that trip up newcomers coming from CSS are **`Auto` vs `Hug`** and **`Fill`/`Flex` vs `Pct`**:

- **`ui.Auto` vs `ui.Hug`:** Both hug content when unconstrained, but `Auto` (the zero value) obeys a parent's cross-axis `AlignStretch`, whereas `Hug` explicitly refuses stretching. Put `ui.Hug` on badges, chips, and inline pills inside stretched columns.
- **`ui.Fill` & `ui.Flex(w)`:** Split remaining main-axis space proportionally in `Row`, `Col`, and `Wrap` (`Fill` is `Flex(1)`), clamping iteratively when any sibling hits `MinW`/`MaxW`.
- **`ui.Pct(frac)`:** Computes a fraction of the parent's *inner* extent in **`[0, 1]`** (`ui.Pct(0.5)` = 50%, **not** `50`).
- **`ui.Px(dp)`:** Exact logical DIP length.

```lineform inspector
@title "ui.Size Modes: Proportional Spatial Allocation"

col gap=1.5 align=stretch {
  st: group "Cross-Axis Stretch Parent (AlignStretch)" border=solid color=blue padding=0.7 {
    col gap=0.65 align=stretch {
      s_auto: box "ui.Auto (zero value) — obeys parent AlignStretch across full width" accent size=[36.0, 2.3] detail="Hugs content when unconstrained, stretches when parent cross-axis is AlignStretch"
      row gap=0.5 align=stretch {
        s_hug: box "ui.Hug (intrinsic)" fill=solid color=green size=[11.0, 2.3] detail="Refuses AlignStretch — stays shrunk to intrinsic bounds (chips, badges, pills)"
        s_slack: region "Unused cross-axis space (Hug refuses stretch)" border=dashed size=[24.5, 2.3]
      }
    }
  }
  bd: group "Bounded Main-Axis Parent · W(ui.Fill)" border=solid color=cyan padding=0.7 {
    col gap=0.75 align=stretch {
      row gap=0.4 align=stretch {
        p50: box "ui.Pct(0.5) · 50% of inner W" fill=dots color=yellow size=[17.8, 2.3] detail="ui.Pct takes a [0, 1] fraction (0.5 = 50%; never pass 50!)"
        p_rest: region "Remaining 50% of inner W" border=dashed size=[17.8, 2.3]
      }
      row gap=0.4 align=stretch {
        f_px: box "Px(180)" sub="Fixed first" fill=solid size=[8.4, 2.8] detail="Fixed Px claims space first; safe on scroll axes"
        f_1: box "Flex(1)" sub="1/4 free" fill=dots color=cyan size=[6.7, 2.8] detail="Receives 1/(1+3) = 1/4 of leftover free space"
        f_3: box "Flex(3) · 3/4 of leftover free space" sub="ui.Fill == ui.Flex(1)" accent fill=hatch size=[20.1, 2.8] detail="Receives 3/(1+3) = 3/4 of leftover free space; clamps iteratively at MinW/MaxW"
      }
    }
  }
}

dim st#n:0 .. st#n:1 "Parent Inner Width (100%)" offset=-1.3 color=blue
dim bd.f_1#s:0 .. bd.f_3#s:1 "Remaining Free Space split 1 : 3" offset=1.7 color=cyan
mark target bd.p50#e:0.5 r=0.4 color=yellow
```

Chain `.Size(w, h)`, `.W(...)`, `.H(...)`, `.Fill()`, `.MinW`/`.MinH`, `.MaxW`/`.MaxH` (accepting `Px` or `Pct`), and `.Aspect(ratio)` on any `ui.Node`:

```go [sizing.go]
ui.Box(c).
	Size(ui.Px(320), ui.Auto).
	MinW(ui.Px(200)).MaxW(ui.Pct(0.8)).
	MinH(ui.Px(80)).MaxH(ui.Px(480)).
	Aspect(16.0 / 9.0) // Derives the unconstrained axis from width/height
```

::callout{type="warning" title="Pct takes [0, 1] fractions and constraints must be consistent"}
`ui.Pct` takes a **`0..1` fraction** (`ui.Pct(0.5)` = 50%), not `0..100`. Setting `MaxW < MinW` or non-finite bounds emits a `constraint_conflict` dev warning and clamps `max = max(max, min)`.
::

## Flex Layout (`Row`, `Col`, and Ancestor-Aware `Spacer`)

`ui.Row(c)` arranges children along the horizontal main axis and `ui.Col(c)` along the vertical main axis, using `.Gap(dp)`, `.Justify(main)`, `.Cross(cross)`, `.Center()`, and child `.AlignSelf(a)` (full alignment constants in [Layout Reference](/reference/core/layout)).

Three mechanics differ sharply from CSS Flexbox and explain almost every flex surprise:

1. **Ancestor-aware `ui.Spacer(c)`:** `Spacer` inspects its enclosing layout ancestor (skipping transparent `ui.Scope` boundaries): inside `ui.Row`, it sets `W = Fill, H = Px(0)`; inside `ui.Col`, it sets `W = Px(0), H = Fill`; only outside `Row`/`Col` does it use `Size(Fill, Fill)`. A `Spacer` therefore pushes siblings apart without ever inflating a `Row`'s height or a `Col`'s width. (The enclosing `Row`/`Col` still needs a bounded main-axis extent such as `W(ui.Fill)` or `Px(...)` so there is free space to absorb.)
2. **Opt-in `.Shrink(weight)` (defaults to `0`):** Unlike CSS's default `flex-shrink: 1`, fixed and auto children keep their natural size unless you opt in with `.Shrink(1)`. The one ergonomic exception is horizontal [`ui.Text`](./text-and-rich-text.md) with truncation (`.Truncate(...)`), which automatically defaults to shrink weight **`1`** so titles ellipsize cleanly inside toolbars.
3. **`Fill`/`Flex` `0px` collapse trap:** Unlike CSS `min-width: auto`, a `Fill` or `Flex(w)` child starts with `MinW`/`MinH = 0` and inherits `shrink = flexWeight`. When fixed siblings fill the parent, a `Fill`/`Flex` child **collapses to `0px`** unless you give it `.MinW(...)` / `.MinH(...)`.

```lineform inspector
@title "Flex Row / Col Axes, Ancestor-Aware Spacer & Shrink"

col gap=1.6 align=stretch {
  rb: group "ui.Row · W(ui.Fill) · Cross(AlignCenter)" badge="MAIN →" border=solid color=blue padding=0.75 {
    row gap=0.6 align=center {
      icon: box "Px(32)" sub="Shrink=0" fill=solid size=[5.6, 2.8] detail="Fixed and Auto children default to Shrink(0) — never compress unless opted in"
      title: box "Truncated Title…" sub="Auto Shrink(1)" color=cyan size=[9.4, 2.8] detail="Truncated horizontal ui.Text automatically enables Shrink(1) for clean ellipsizing"
      sp: region "ui.Spacer (W=Fill, H=0)" accent fill=dots border=dashed size=[10.2, 1.4] detail="Ancestor-aware: inside Row sets W=Fill, H=Px(0) so it never inflates Row height"
      pane: box "Fill + MinW(80)" sub="Guards 0px" color=yellow fill=hatch size=[8.8, 2.8] detail="Fill/Flex starts at MinW=0 and inherits shrink=weight; set MinW to prevent 0px collapse"
    }
  }
  row gap=1.6 align=stretch {
    cb: group "ui.Col · Fill()" badge="MAIN ↓" border=solid color=cyan padding=0.7 {
      col gap=0.5 align=center {
        hdr: box "Header · Px(40)" fill=solid size=[11.4, 2.0] detail="Fixed top header band"
        vsp: region "Spacer\nW=0 · H=Fill" accent fill=dots border=dashed size=[6.2, 2.8] detail="Inside Col sets W=Px(0), H=Fill — never widens Col"
        ftr: box "Footer · Auto" size=[11.4, 2.0] detail="Hugs bottom actions"
      }
    }
    tr: group "Contention: Fill / Flex MinW = 0 Collapse vs Guard" border=dashed color=red padding=0.7 {
      col gap=0.9 align=stretch {
        row gap=0.35 align=stretch {
          t_fix: box "Fixed Siblings (Shrink=0) Fill Parent" fill=solid size=[17.8, 2.4] detail="Fixed children refuse to shrink unless .Shrink(1) is added"
          t_0: region "0px!" color=red fill=hatch border=dashed size=[4.0, 2.4] detail="Unconstrained Fill/Flex shrinks all the way down to 0px"
        }
        row gap=0.35 align=stretch {
          g_fix: box "Fixed Siblings" fill=dots size=[13.4, 2.4]
          g_min: box "Fill + MinW(80)" color=green accent size=[8.4, 2.4] detail="Explicit MinW/MinH floor prevents 0px collapse under contention"
        }
      }
    }
  }
}

dim rb#n:0 .. rb#n:1 "Main Axis → (Bounded W gives Spacer slack)" offset=-1.3 color=blue
dim cb#n:0 .. cb#s:0 "Main ↓" offset=-1.3 color=cyan
mark cross rb#n:0 color=blue

@step "1. Ancestor-Aware Spacer" focus=[rb.sp, cb.vsp] caption="ui.Spacer sets H=Px(0) inside Row and W=Px(0) inside Col — absorbing slack without inflating the cross axis."
@step "2. Shrink(0) vs Truncate" focus=[rb.icon, rb.title] caption="Unlike CSS, Shrink defaults to 0; truncated horizontal ui.Text auto-enables Shrink(1) so titles ellipsize."
@step "3. Fill MinW=0 Collapse Guard" focus=[rb.pane, tr.t_0, tr.g_min] caption="Fill/Flex children start at Min=0 and inherit shrink=weight — always set MinW/MinH under contention."
```

```go [flex_row.go]
ui.Row(c).W(ui.Fill).PadXY(16, 10).Gap(12).Cross(ui.AlignCenter).Body(func() {
	ui.Box(c).Size(ui.Px(32), ui.Px(32)).Radius(16).Bg(ui.Hex(0x6366F1))
	ui.Text(c, "A very long document title that truncates gracefully").
		MaxLines(1).Truncate(ui.TruncateEnd) // Auto-shrinks horizontally inside Row
	ui.Spacer(c)
	ui.Box(c).PadXY(10, 6).Radius(6).Bg(ui.Hex(0x334155)).Body(func() {
		ui.Text(c, "Share").NoWrap()
	})
})
```

## Wrap Layout (`ui.Wrap`)

`ui.Wrap(c)` flows children horizontally (reversing under `DirRTL`) and opens a new line whenever the next child would exceed the container's inner width (or `MaxW` when hugging):

- Use `.RowColGap(rowGap, colGap)` to space wrapped lines vertically and items horizontally independently.
- `.Justify(main)` distributes items *within* each line, `.Cross(cross)` (and child `.AlignSelf`) aligns items vertically on a line (including `AlignBaseline`), and **`.AlignContent(a)`** distributes the *lines themselves* vertically when the container has extra height.
- Children with `W(ui.Fill)` or `W(ui.Flex(w))` expand to consume remaining space on their wrapped line when width is bounded.

```go [wrap_tags.go]
ui.Wrap(c).W(ui.Fill).RowColGap(8, 6).Cross(ui.AlignCenter).Body(func() {
	for _, tag := range tags {
		ui.Box(c).PadXY(10, 4).Radius(999).Bg(ui.Hex(0x1E293B)).Body(func() {
			ui.Text(c, tag).FontSize(12).NoWrap()
		})
	}
})
```

## Grid Layout (`ui.Grid`)

`ui.Grid(c)` is a 2D CSS-Grid-style track solver with explicit tracks (`GridCols`, `GridRows`), implicit tracks (`GridAutoCols`, `GridAutoRows`), spanning cells, dense hole-backfilling, and baseline alignment (see all `ui.Track*` constructors in [Layout Reference](/reference/core/layout)).

Keep three rules in mind when building grids:

- **`AlignAuto` defaults to `AlignStretch`:** Unlike `Row`/`Col`/`Wrap` (where `AlignAuto` means `AlignStart`), `ui.Grid` stretches children to fill their cell tracks on both axes unless you pass `.Justify(ui.AlignStart)` / `.Cross(ui.AlignStart)` (or child `.AlignSelf` / `ui.Hug`).
- **1-based `GridPlacement`:** `.GridPlacement(colStart, rowStart, colSpan, rowSpan)` uses **1-based** track numbers (`1` = first track, `0` = auto-placed). Use `.Span(cols, rows)` when you only want to span from an auto-placed slot.
- **Dense packing:** `.GridAutoFlow(ui.GridFlowRowDense)` (or `GridFlowColumnDense`) backfills smaller auto-placed items into empty holes left by multi-cell spans.

```lineform inspector
@title "ui.Grid 2D Tracks, 1-Based Placement & Dense Packing"

col gap=1.2 align=stretch {
  g: group "ui.Grid · GridAutoFlow(GridFlowRowDense)" badge="AlignAuto = Stretch" border=solid color=blue padding=0.8 {
    grid cols=3 col_gap=0.9 row_gap=0.8 align=stretch {
      hdr: box "Header · Span(3, 1)" sub="Cols 1..3 · Row 1 (1-based)" row=1 col=1 col_span=3 fill=solid accent detail="Spans all 3 explicit column tracks on Row 1"
      nav: box "Nav · (1, 2, 1, 2)" sub="TrackFixed(220)\nRows 2..3" row=2 col=1 row_span=2 fill=dots color=blue detail="GridPlacement(colStart=1, rowStart=2, colSpan=1, rowSpan=2) — 1-based; 0 = auto"
      feat: box "Feature · Span(2, 1)" sub="Cols 2..3 · Row 2" row=2 col=2 col_span=2 color=cyan detail="Spans TrackFr(1) + TrackMinMax(180, 320)"
      hole: box "Dense Backfill" sub="Cell (2, 3) · hole filled" row=3 col=2 color=green fill=hatch detail="GridFlowRowDense backfills smaller auto-placed items into earlier open holes"
      card: box "Detail Card" sub="Cell (3, 3) · Stretched" row=3 col=3 detail="AlignAuto stretches cells on both axes unless AlignStart or ui.Hug is set"
    }
  }
}

dim g.nav#s:0 .. g.nav#s:1 "[1] Fixed(220)" offset=1.8 color=blue
dim g.hole#s:0 .. g.hole#s:1 "[2] TrackFr(1)" offset=1.8 color=cyan
dim g.card#s:0 .. g.card#s:1 "[3] MinMax(180,320)" offset=1.8 color=green
dim g.hdr#n:0 .. g.hdr#s:0 "R1" offset=-1.4 color=blue
note g.hdr "1-based tracks (0 = auto-placed)" side=n n=1

@step "1. 1-Based Explicit Placement" focus=[g.hdr, g.nav] caption="GridPlacement(col, row, colSpan, rowSpan) is 1-based (1 = first track, 0 = auto)."
@step "2. Multi-Track Span" focus=[g.feat] caption="Span(2, 1) spans across TrackFr(1) and TrackMinMax(180, 320) on Row 2."
@step "3. GridFlowRowDense Backfill" focus=[g.hole, g.card] caption="GridFlowRowDense pulls smaller auto-placed items into earlier empty holes; cells stretch by default."
```

```go [grid.go]
ui.Grid(c).W(ui.Fill).
	GridCols(ui.TrackFixed(220), ui.TrackFr(1), ui.TrackMinMax(180, 320)).
	GridAutoRows(ui.TrackAuto()).
	RowColGap(12, 16).
	Body(func() {
		ui.Box(c).Span(3, 1).H(ui.Px(48)).Bg(ui.Hex(0x1E293B)) // Full-width header
		ui.Box(c).Bg(ui.Hex(0x0F172A))                         // Col 1: 220px
		ui.Box(c).Bg(ui.Hex(0x111827))                         // Col 2: 1fr
		ui.Box(c).Bg(ui.Hex(0x0F172A))                         // Col 3: 180..320px
	})
```

## Stacking and Absolute Positioning (`ZStack`, `Absolute`, `Pos`, `Inset`)

Two tools layer UI elements over one another:

- **`ui.ZStack(c)` (in-flow stacking):** Places all flow children in the same box, sizing itself to the maximum child width and height when hugging, and aligning children via `.Align(...)` / `.Center()` / `.AlignSelf(...)` and `.ZOrder(z)`.
- **Out-of-flow positioning (`.Absolute()`, `.Pos(x, y)`, `.Inset*`):** Works inside *any* container (`Box`, `Row`, `Col`, `Grid`, `ZStack`) without affecting sibling flow or parent hugging size. `.Pos(x, y)` pins top-left to `(x, y)`. `.InsetTop`/`.InsetRight`/`.InsetBottom`/`.InsetLeft` pin specific edges to the parent—or to the **full window viewport** when combined with `.Portal(...)`—and setting **both opposite edges** (e.g. `InsetLeft(12).InsetRight(12)`) stretches the node across the span between them.

```lineform inspector
@title "ZStack (In-Flow) vs. Absolute, Pos & Opposite-Edge Inset"

manual {
  zs: group "ui.ZStack · In-Flow (Hugs Max)" border=solid color=blue at=[0, 0] padding=0.75 {
    base: group "Base Media (Z=0 · sets hug size)" fill=dots color=blue padding=0.5 {
      pad: region "" size=[12.0, 8.2] border=none
    }
  }
  zcap: box "Caption (Z=1)" sub="AlignCenter · ZOrder" at=[2.0, 6.2] size=[10.6, 3.0] fill=solid accent detail="Painted over Base Media; ZOrder reorders in-flow siblings"

  abs: group "Any Parent · Out-of-Flow (0 Flow Impact)" border=solid color=cyan at=[16.8, 0] padding=0.75 {
    canvas: region "" size=[19.6, 10.6] border=none
  }
  p1: box "Pos(16, 12)" sub="Pinned to (x, y)" at=[18.4, 3.0] size=[8.4, 2.8] color=cyan detail="Implicit Absolute(); top-left pinned to (16, 12) DIPs from parent origin"
  p2: box "LIVE" sub="InsetTop+Right" at=[29.2, 2.4] size=[7.0, 2.6] fill=solid color=green detail="InsetTop(8).InsetRight(8) pins corner badge without shifting siblings"
  p3: box "InsetLeft(12) + InsetRight(12) — Stretched Span" sub="Spans parent inner width minus 24 DIP" at=[18.0, 8.8] size=[18.6, 2.8] accent fill=hatch detail="Setting opposite edges stretches across the span (anchors to viewport with Portal)"
}

mark cross abs#n:0 color=yellow
mark target p1#n:0 r=0.4 color=cyan
dim zs#n:0 .. zs#n:1 "Hugs max child W" offset=-1.3 color=blue
dim p3#s:0 .. p3#s:1 "Stretched opposite-edge span" offset=1.8 color=magenta
note abs "(0, 0) parent origin" side=n n=1
```

```go [overlay_badge.go]
ui.Box(c).Size(ui.Px(240), ui.Px(140)).Radius(12).Bg(ui.Hex(0x1E293B)).Body(func() {
	ui.Text(c, "Primary Content").PadAll(16)
	ui.Box(c).InsetTop(8).InsetRight(8).PadXY(8, 3).Radius(999).Bg(ui.Hex(0x22C55E)).Body(func() {
		ui.Text(c, "LIVE").FontSize(11)
	})
})
```

## Scroll Containers and Sticky Positioning

`.Scroll(opts...)` introduces a bounded viewport on the container and an unbounded scroll axis inside it. Getting both sides right prevents the two most common scroll bugs:

- **Bound the scroll container itself:** Give the `.Scroll()` node a constrained scroll-axis size (`H(ui.Px(...))`, `H(ui.Flex(1))` inside a `Fill()` parent, or `MaxH(...)`). Leaving it `H(ui.Auto)` makes it hug all content (`maxScroll == 0`), never scroll, and disable `ui.For`/`ui.ForN` virtualization.
- **Avoid the `1e6` DIP scrollport trap:** Children along an active scroll axis receive `scrollUnbounded = 1,000,000 DIP` of available space. Putting `H(ui.Fill)`, `H(ui.Pct(...))`, or `ui.Spacer` inside a vertical `.Scroll()` blows content height up to **`1,000,000 DIP`**. Use `H(ui.Auto)`, `H(ui.Hug)`, or `H(ui.Px(...))` on the scroll axis (`W(ui.Fill)` is completely fine on the *cross* axis of a vertical scroll).
- **Implicit clip:** `.Scroll()` automatically clips descendants to its rectangular bounds (`ClipRect`); only add `.Clip(ui.ClipRounded)` when the scrollport has rounded corners.
- **L1 `.Sticky(opts)`:** Pins a header/column against its nearest ancestor `.Scroll()` viewport edge while clamping it inside its immediate parent section—computed purely on L1 scroll channels with **0 L2 rebuilds**. Wrap each section in its own `Col` and set positive `.ZOrder(...)` on sticky headers. See [Scroll and Pan](../motion/scroll-and-pan.md) and [Scroll and Pan Reference](/reference/motion/scroll-and-pan).

```lineform inspector
@title "Bounded Scrollport & Sticky Clamp vs. 1e6 Trap"

row gap=1.8 align=stretch {
  good: group "CORRECT: Bounded Scrollport (ClipRect)" border=solid color=green padding=0.7 {
    col gap=0.6 align=stretch {
      vp: group "Viewport · H(Flex(1)) / Px" border=solid color=green padding=0.55 {
        sec: group "Section Col" border=dashed color=cyan padding=0.5 {
          col gap=0.5 align=stretch {
            shdr: box "Sticky Header (ZOrder > 0)" sub="Clamp [0..secH−hdrH] · 0 L2" fill=solid accent size=[15.4, 2.6] detail="Clamped to [0 .. secH − hdrH] on L1 scroll channel with 0 L2 rebuilds"
            rows: region "Kids: H(Auto) / Px · W(Fill)" sub="Cross axis may Fill" fill=dots color=green size=[15.4, 3.0] detail="Scroll-axis children use Auto, Hug, or Px; cross-axis W(Fill) is safe"
          }
        }
      }
      clip: region "Clipped Below Viewport (Implicit ClipRect)" sub="Add ClipRounded for radii" border=dashed fill=hatch size=[17.6, 2.2] detail=".Scroll() clips to rect automatically; add Clip(ClipRounded) when rounded"
    }
  }
  trap: group "TRAP: Unbounded Scroll Constraints" border=dashed color=red padding=0.7 {
    col gap=0.9 align=stretch {
      t_auto: group "TRAP 1 · H(Auto) Scrollport" border=dashed color=red padding=0.55 {
        ta_b: region "Hugs All Content" sub="maxScroll = 0 · never scrolls" fill=dots color=red size=[14.6, 3.0] detail="Unbounded Scroll container hugs all children and disables For/ForN virtualization"
      }
      t_fill: group "TRAP 2 · Child H(Fill) / Pct / Spacer" border=solid color=red padding=0.55 {
        tf_b: box "Blows Up to 1,000,000 DIP!" sub="scrollUnbounded = 1e6 DIP" color=red fill=hatch size=[14.6, 4.4] detail="Scroll axis exposes scrollUnbounded = 1e6 DIP to children"
      }
    }
  }
}

dim good.vp#n:0 .. good.vp#s:0 "Viewport H" offset=-1.4 color=green
dim trap.t_fill.tf_b#n:1 .. trap.t_fill.tf_b#s:1 "1e6 DIP!" offset=1.4 color=red
mark target good.vp.sec.shdr#w:0.5 r=0.4 color=magenta
note good "Sticky pins on L1 scroll channel — 0 L2 rebuilds" side=s n=1

@step "1. Bounded Viewport & ClipRect" focus=[good.vp.sec.rows, good.clip] caption="Constrain the Scroll container with Flex(1)/Px/MaxH; size scroll-axis children with Auto/Hug/Px."
@step "2. L1 Sticky Header Clamp" focus=[good.vp.sec.shdr] caption="Node.Sticky pins a ZOrder > 0 header to the viewport edge clamped inside its section Col — 0 L2 rebuilds."
@step "3. Scrollport 1e6 Traps" focus=[trap.t_auto.ta_b, trap.t_fill.tf_b] caption="H(Auto) on the Scrollport gives maxScroll = 0; H(Fill)/Pct/Spacer on a child blows up to 1,000,000 DIP."
```

## Layout Caching, `CustomLayout`, and `OnLayout`

Etch keeps full-tree layout fast in a single pass via a per-node **`measureCacheSlot`** inside the arena (`ui/layout_cache.go`, `ui/layout_intrinsic.go`):

- **Fast-path flex:** LTR `Row`/`Col` with `AlignStart` and fixed/leaf children skip intermediate scratch buffers.
- **Constraint-independent memoization:** When a subtree's measured size does not depend on available space (fixed boxes, `NoWrap` text), repeated probes hit `measureCacheSlot` in O(1).
- **Width-fit text caching:** Wrapping text caches both its natural width and probed width so re-probes in `[outW, cachedAvailW]` avoid re-shaping.

When built-in containers are not enough (radial menus, masonry grids, Gantt tracks, node canvases), implement `ui.CustomLayout` (`Measure` + `Arrange`) and mount it via `ui.Custom(c, myLayout)`. `*ui.LayoutCtx` gives allocation-free access to in-flow children (`ChildCount`, `MeasureChild`, `PlaceChild`, `VisibleRect`).

To observe resolved geometry after layout, chain `.OnLayout(func(bounds, visible geom.RectF))`. Etch deduplicates callbacks per frame via `onLayoutMemo` and guards against feedback loops with a **3-pass per-frame limit** (`layout_cycle` warning if `OnLayout` mutates `ui.State` unconditionally).

```go [diagonal_layout.go]
type DiagonalLayout struct{ Step float32 }

func (d DiagonalLayout) Measure(lc *ui.LayoutCtx, avail ui.Constraints) ui.Size2D {
	var maxW, maxH float32
	for i := range lc.ChildCount() {
		sz := lc.MeasureChild(i, ui.Constraints{MaxW: avail.MaxW, MaxH: avail.MaxH})
		off := float32(i) * d.Step
		maxW, maxH = max(maxW, off+sz.W), max(maxH, off+sz.H)
	}
	return ui.Size2D{W: maxW, H: maxH}
}

func (d DiagonalLayout) Arrange(lc *ui.LayoutCtx, final ui.Size2D) {
	for i := range lc.ChildCount() {
		sz := lc.MeasureChild(i, ui.Constraints{MaxW: final.W, MaxH: final.H})
		off := float32(i) * d.Step
		lc.PlaceChild(i, off, off, sz.W, sz.H)
	}
}
```

## Responsive Breakpoints (`c.Viewport` vs Pane `OnLayout`)

Choose between **window-level** queries and **pane-level** `OnLayout` based on what bounds drive the breakpoint:

- **Window-level (`c.Viewport()`, `c.Scale()`, `c.TextScale()`, `c.HighContrast()`, `c.Env()`):** Known *before* the build pass runs and automatically subscribes the calling scope (including clean child `ui.Memo` and `ui.For` scopes). Switching `Col` vs `Row` on `c.Viewport().W < 640` renders in **one pass with zero flicker**.
- **Pane-level (`Node.OnLayout`):** Inside a resizable split pane, attach `.OnLayout(func(bounds, _ geom.RectF) { compact.Set(bounds.W < 420) })` on the pane host and read `compact.Get(c)` inside a narrow child `ui.Scope`. Because `State.Set` is a no-op when the boolean is unchanged, the pane rebuilds *only* on the exact frame it crosses the threshold.

```go [responsive.go]
// Window-level breakpoint with zero layout flicker (known before build):
if c.Viewport().W < 640 {
	ui.Col(c).Fill().Gap(12).Body(func() {
		NavDrawer(c)
		MainContent(c)
	})
} else {
	ui.Row(c).Fill().Gap(16).Body(func() {
		NavSidebar(c).W(ui.Px(240))
		MainContent(c).W(ui.Fill)
	})
}
```

## Unified Virtualized Lists (`ui.For` and `ui.ForN`)

Etch backs both slice-driven lists (`ui.For`) and massive count-indexed datasets (`ui.ForN` — 100,000–1,000,000+ rows) with **one unified virtualization engine** inside any bounded scrollable `Col` or `Row`:

- **O(visible) live nodes:** Only rows intersecting the visible viewport plus `Overscan` (`max(ext*2, 1024)` DIPs by default) are materialized; off-screen ranges collapse to lightweight prefix and suffix spacers.
- **Zero-rebuild scrolling within overscan:** While the L1 scroll offset moves `<= 25%` of the overscan buffer, scrolling runs purely on L1 GPU transforms with **0 L2 rebuilds and 0 allocations**. Once scroll crosses the trigger threshold, L2 shifts the realized window seamlessly.
- **O(1) uniform or O(log N) variable heights:** Set `ui.ForOpts{UniformExtent: h}` for instant O(1) indexing and exact scrollbars on uniform rows; omit it to use a **Fenwick prefix tree** with O(log N) indexing over incrementally measured variable row heights.
- **Choosing `ui.For` vs `ui.ForN`:** Use `ui.For(c, items, keyFn, render, opts...)` for in-memory slices with inserts, deletions, drag-reorders, and automatic O(1) diffing on comparable `T` (never key by slice index!). Use `ui.ForN(c, count, render, opts...)` for index-backed stores, virtual tables, and 1M-row log streams where materializing a Go slice is unnecessary. (See [Roots, Scopes, and State](./roots-scopes-and-state.md) and [Roots Reference](/reference/core/roots-scopes-and-state).)

```lineform inspector
@title "Unified ui.For / ui.ForN Virtual Scroll Strip"

row gap=2.0 align=center {
  strip: group "Bounded Scroll Col (1,000,000 Logical Rows)" border=solid color=blue padding=0.75 {
    col gap=0.45 align=stretch {
      pre: region "Prefix Spacer (rows 0..9,989)" sub="0 live arena nodes" border=dashed size=[18.2, 2.2] detail="Collapses off-screen rows above the realized window into one spacer extent"
      ovt: region "Top Overscan Buffer" sub="Realized above viewport" fill=dots color=cyan size=[18.2, 2.2] detail="Pre-materialized rows ready for instant upward L1 scrolling"
      vis: box "Visible Viewport (10,000..10,024)" sub="O(visible) live arena nodes" fill=solid accent size=[18.2, 3.0] detail="Only rows intersecting viewport + overscan exist in the SoA arena"
      ovb: region "Bottom Overscan Buffer" sub="max(viewport*2, 1024) DIP" fill=dots color=cyan size=[18.2, 2.2] detail="Default overscan buffer below viewport"
      suf: region "Suffix Spacer (10,040..999,999)" sub="0 live arena nodes" border=dashed size=[18.2, 2.2] detail="Collapses off-screen rows below the realized window into one spacer extent"
    }
  }
  ctrl: group "Scroll Regimes & Index Engine" border=dashed padding=0.75 {
    col gap=0.9 align=stretch {
      l1: box "L1 Fast Scroll (Δ <= 25%)" sub="0 L2 rebuilds · 0 allocs · 120 Hz" fill=dots color=green size=[16.6, 3.2] detail="Pure L1 GPU transform translation while scroll stays within 25% of overscan"
      l2: box "L2 Window Shift (Δ > 25%)" sub="ViewportNeed recycles rows" fill=hatch color=yellow size=[16.6, 3.2] detail="Post-frame shift recycles leaving scopes and mounts entering rows seamlessly"
      idx: box "Offset Index Engine" sub="UniformExtent: O(1)\nVariable: Fenwick O(log N)" color=blue size=[16.6, 3.4] detail="Computes exact prefix/suffix spacer extents and first visible index"
    }
  }
}

dim strip.ovt#n:0 .. strip.ovb#s:0 "Materialized · O(visible)" offset=-1.5 color=cyan
mark target strip.vis#w:0.5 r=0.45 color=magenta
note strip.pre "0 arena slots off-screen" side=n n=1

@step "1. L1 Scroll (Δ <= 25% Overscan)" focus=[strip.ovt, strip.vis, strip.ovb, ctrl.l1] caption="Moving <= 25% inside the overscan buffer runs purely on L1 GPU transforms with 0 L2 rebuilds and 0 allocs."
@step "2. L2 Window Shift (Δ > 25%)" focus=[strip.pre, strip.suf, ctrl.l2, ctrl.idx] caption="Crossing 25% triggers ViewportNeed: UniformExtent O(1) or Fenwick O(log N) shifts spacers and recycles scopes."
```

```go [forn_example.go]
scroll := ui.Use[ui.ScrollState](c)

ui.Col(c).Fill().Scroll(ui.ScrollOpts{State: scroll}).Body(func() {
	ui.ForN(c, 1_000_000, func(c *ui.Ctx, idx int) {
		ui.Row(c).W(ui.Fill).H(ui.Px(28)).PadXY(12, 0).Cross(ui.AlignCenter).Body(func() {
			ui.Textf(c, "Log line #%d", idx).NoWrap()
		})
	}, ui.ForOpts{
		UniformExtent: 28,
		Overscan:      240,
	})
})
```

## Common Pitfalls

1. **Passing `Pct(50)` instead of `Pct(0.5)`:** `ui.Pct` expects a `[0, 1]` fraction; `ui.Pct(50)` requests 5000% of the parent.
2. **Expecting CSS flex shrink or `min-width: auto`:** Fixed/auto children default to `Shrink(0)` (opt in with `.Shrink(1)`), while `Fill`/`Flex` children start at `MinW = 0` and inherit `shrink = flexWeight`—add `.MinW`/`.MinH` so they cannot collapse to `0px`.
3. **Putting `Fill`, `Pct`, or `Spacer` on a scroll axis (or leaving `.Scroll()` `Auto`):** Inside `.Scroll()`, the scroll axis exposes `1,000,000 DIP` (`scrollUnbounded`). Bound the scroll container (`Flex(1)`/`Px`/`MaxH`) and size children along the scroll axis with `Auto`/`Hug`/`Px`.
4. **0-based `GridPlacement` or unexpected `Grid` stretching:** `GridPlacement` is **1-based** (`0` = auto-place, `1` = first track), and `Grid` treats `AlignAuto` as **`AlignStretch`**.
5. **Forgetting `W(ui.Fill)` on a `Row` containing `ui.Spacer`:** An `Auto`-width `Row` hugs its children, leaving zero slack for `Spacer` or `AlignSpaceBetween`.
6. **Debugging live layout bugs:** Run `go tool etch ctl audit layout` (flags `0px` collapsed boxes, `1e6` scrollport blowups, and overflows) — see [CTL Reference](/reference/tooling/ctl) and [Diagnostics Reference](/reference/tooling/diagnostics).
