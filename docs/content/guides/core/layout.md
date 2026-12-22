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

```lineform
@title "Box Model, BorderPosition & RTL Logical Insets"

col gap=1.8 align=stretch {
  row gap=2.0 align=stretch {
    ltr: group "Border-Box · DirLTR" badge="INLINE →" {
      ltr_pad: group "PadStart (L) · PadEnd (R)" border=dashed {
        ltr_c: box "Content Box" accent sub="W − inwardBorder − pad" detail="Declared W/H includes padding and inward border thickness"
      }
    }
    rtl: group "Mirrored · DirRTL" badge="← INLINE" {
      rtl_pad: group "PadEnd (L) · PadStart (R)" border=dashed {
        rtl_c: box "Content Box" color=cyan sub="Row · Wrap · Grid flip" detail="AlignStart/AlignEnd and PadStart/PadEnd mirror automatically under DirRTL"
      }
    }
  }
  grid cols=2 col_gap=1.6 row_gap=1.2 align=stretch {
    bi: box "BorderInside (default)" fill=solid sub="100% content inset · relayouts" detail="Matches CSS border-box; stroke shrinks child content box"
    bc: box "BorderCenter" fill=dots sub="50% inside · 50% outside" detail="Half of border width insets content, half extends outward"
    bo: box "BorderOutside" sub="0% inset · outside edge" detail="Paints purely outside box edge with zero layout impact"
    bv: box "BorderOverlay" accent fill=hatch sub="0% inset · paints over kids" detail="Strokes inward over children and clips; ideal for animated focus rings"
  }
}

dim ltr#w .. ltr#e "Declared W (border-box)" offset=-1.3
```

## Sizing Intuition (`ui.Size`, Limits, and Aspect Ratio)

`ui.Size` is a pointer-free 8-byte value encoding how a node negotiates space along each axis (`W` and `H`). The two distinctions that trip up newcomers coming from CSS are **`Auto` vs `Hug`** and **`Fill`/`Flex` vs `Pct`**:

- **`ui.Auto` vs `ui.Hug`:** Both hug content when unconstrained, but `Auto` (the zero value) obeys a parent's cross-axis `AlignStretch`, whereas `Hug` explicitly refuses stretching. Put `ui.Hug` on badges, chips, and inline pills inside stretched columns.
- **`ui.Fill` & `ui.Flex(w)`:** Split remaining main-axis space proportionally in `Row`, `Col`, and `Wrap` (`Fill` is `Flex(1)`), clamping iteratively when any sibling hits `MinW`/`MaxW`.
- **`ui.Pct(frac)`:** Computes a fraction of the parent's *inner* extent in **`[0, 1]`** (`ui.Pct(0.5)` = 50%, **not** `50`).
- **`ui.Px(dp)`:** Exact logical DIP length.

```lineform
@title "ui.Size Modes: Auto, Hug, Fill, Flex, Pct & Px"

col gap=1.6 align=stretch {
  row gap=1.8 align=stretch {
    stretch: group "Inside AlignStretch Parent" dir=lr gap=1.0 align=stretch {
      s_auto: box "ui.Auto (zero)" accent sub="Stretches on cross axis" detail="Hugs content normally, stretches when parent cross-axis is AlignStretch"
      s_hug: box "ui.Hug" color=green sub="Resists AlignStretch" detail="Always shrinks to intrinsic content bounds (chips, badges, pills)"
    }
    fixed: group "Fixed & Fractional" dir=lr gap=1.0 align=stretch {
      s_px: box "ui.Px(240)" fill=solid sub="Exact DIP length" detail="Ignores free-space distribution; safe on scroll axes"
      s_pct: box "ui.Pct(0.5)" color=yellow sub="Fraction in [0, 1]" detail="50% of parent inner extent (never pass 50!)"
    }
  }
  split: group "Proportional Flex Row · W(ui.Fill)" badge="FREE SPACE" {
    row gap=1.4 align=center {
      f_px: box "Sidebar · Px(180)" sub="Fixed sibling first" fill=solid detail="Fixed sibling claims space first"
      f_1: box "List · Flex(1)" sub="1/4 of free space" accent fill=dots detail="Gets 1/4 of remaining free space"
      f_3: box "Editor · Flex(3)" sub="3/4 of free space (Fill == Flex(1))" accent fill=hatch detail="Gets 3/4 of remaining free space; Fill == Flex(1)"
    }
  }
}

dim split#w .. split#e "Parent inner width distributes leftover space to Fill / Flex(w)" offset=-1.3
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

```lineform
@title "Flex Row, Col, Ancestor-Aware Spacer & Shrink Rules"

col gap=1.8 align=stretch {
  rowbox: group "ui.Row · W(ui.Fill) · Cross(AlignCenter)" badge="MAIN →" {
    row gap=1.2 align=center {
      icon: box "Icon\nPx(32)" fill=solid sub="Shrink = 0" detail="Fixed sibling never shrinks unless .Shrink(w) is set"
      title: box "Truncated Title\nTruncateEnd" color=cyan sub="Auto Shrink(1)" detail="Truncated horizontal ui.Text auto-enables Shrink(1)"
      sp: box "ui.Spacer" accent fill=dots sub="W=Fill · H=Px(0)" detail="Ancestor-aware: 0px cross axis never inflates Row height"
      pane: box "Fill + MinW(80)" color=yellow sub="Guards 0px collapse" detail="Fill/Flex inherits shrink=weight; set MinW to prevent 0px collapse"
    }
  }
  row gap=1.8 align=stretch {
    colbox: group "ui.Col · Fill()" badge="MAIN ↓" gap=1.0 {
      hdr: box "Header · Px(40)" fill=solid detail="Fixed top band"
      vsp: box "ui.Spacer" accent fill=dots sub="W=Px(0) · H=Fill" detail="0px cross width inside Col"
      ftr: box "Footer · Auto" detail="Hugs bottom actions"
    }
    rules: group "Key Flex Differences vs CSS" border=dashed gap=1.0 {
      r1: box "Default Shrink = 0" color=green sub="Opt in via .Shrink(1)" detail="Fixed/Auto children keep natural size unless opted in"
      r2: box "Fill/Flex Min = 0" color=red sub="Set .MinW / .MinH" detail="Otherwise fixed siblings squeeze Fill/Flex down to 0px"
    }
  }
}

dim rowbox#w .. rowbox#e "Justify distributes extra main-axis space when parent is bounded" offset=-1.3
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

```lineform
@title "ui.Wrap Multi-Line Flow & Vertical AlignContent"

row gap=2.0 align=stretch {
  flow: group "ui.Wrap · RowColGap(row, col)" badge="WRAPS →" gap=1.2 {
    l1: group "Line 1 · Justify + Cross" border=dashed {
      row gap=1.0 align=center {
        t1: chip "Go" fill=solid
        t2: chip "Metal" fill=solid
        t3: chip "W(Fill) remainder" accent fill=dots detail="Fill/Flex children absorb leftover width on their wrapped line"
      }
    }
    l2: group "Line 2 · Wrapped on overflow" border=dashed {
      row gap=1.0 align=center {
        t4: chip "Vulkan" fill=solid
        t5: chip "Wayland" fill=solid
      }
    }
  }
  ac: group "AlignContent (Extra H)" badge="LINES ↓" gap=1.0 {
    ac1: box "AlignStart / End" sub="Pack lines top or bottom" detail="Default AlignStart packs wrapped lines at the top"
    ac2: box "AlignCenter" sub="Center line group" detail="Centers all wrapped lines vertically inside container"
    ac3: box "SpaceBetween / Evenly" accent sub="Distribute vertical slack" detail="Spreads extra height between wrapped lines"
  }
}

dim flow#w .. flow#e "Container inner width triggers line break" offset=-1.3
```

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

```lineform
@title "ui.Grid 2D Tracks, 1-Based Placement & Dense Packing"

col gap=1.4 align=stretch {
  g: group "ui.Grid · GridAutoFlow(GridFlowRowDense)" badge="AlignAuto = AlignStretch" {
    grid cols=3 col_gap=1.4 row_gap=1.2 align=stretch {
      hdr: box "Header · Span(3, 1)" row=1 col=1 col_span=3 accent fill=solid sub="Cols 1..3 · Row 1 (1-based)" detail="Spans all 3 explicit column tracks"
      nav: box "Nav\n(1, 2, 1, 2)" row=2 col=1 row_span=2 fill=dots sub="TrackFixed(220)" detail="GridPlacement(colStart=1, rowStart=2, colSpan=1, rowSpan=2)"
      feat: box "Feature · Span(2, 1)" row=2 col=2 col_span=2 color=cyan sub="TrackFr(1) + MinMax(180, 320)" detail="Spans columns 2 and 3 on row 2"
      hole: box "Dense Backfill" row=3 col=2 color=green sub="Fills open cell" detail="GridFlowRowDense pulls smaller items into earlier gaps"
      card: box "Detail Card" row=3 col=3 sub="Auto-placed" detail="Stretched to cell by default unless AlignStart or Hug"
    }
  }
}

dim g#w .. g#e "Tracks: [1] Fixed(220) · [2] Fr(1) · [3] MinMax(180, 320)" offset=-1.3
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

```lineform
@title "ZStack (In-Flow) vs Absolute, Pos & Opposite-Edge Inset"

row gap=2.0 align=stretch {
  zs: group "ui.ZStack · In-Flow" badge="HUGS MAX" gap=1.0 {
    z0: box "Base Media (Z=0)" fill=solid sub="Sets ZStack hug size" detail="All flow children participate in max-child hug measurement"
    z1: box "Centered Caption (Z=1)" accent sub="AlignCenter / AlignSelf" detail="Painted above base; ZOrder reorders siblings"
  }
  abs: group "Out-of-Flow · Any Parent" badge="0 FLOW IMPACT" gap=1.0 {
    p1: box "Pos(16, 12)" sub="Implicit Absolute · top-left" detail="Pinned to (x, y) DIPs inside parent"
    p2: box "InsetTop(8) + InsetRight(8)" color=green sub="Corner badge pin" detail="Anchors top & right edges without shifting siblings"
    p3: box "InsetLeft(12) + InsetRight(12)" color=cyan fill=dots sub="Opposite edges stretch W" detail="Spans parent width minus 24 DIP; anchors to viewport with Portal()"
  }
}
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

```lineform
@title "Scrollport 1e6 Trap, Bounded Viewport & Sticky Clamping"

col gap=1.6 align=stretch {
  row gap=1.8 align=stretch {
    trap: group "TRAP: Wrong Constraints" color=red gap=1.0 {
      t_auto: box "H(Auto) Scrollport" color=red sub="maxScroll = 0 · never scrolls" detail="Hugs all children and disables For/ForN virtualization"
      t_fill: box "Child H(Fill) / Pct / Spacer" color=red fill=hatch sub="Resolves to 1,000,000 DIP!" detail="Scroll axis exposes scrollUnbounded = 1e6 DIP"
    }
    good: group "CORRECT: Bounded Scrollport" color=green gap=1.0 {
      g_vp: box "Scrollport: H(Flex(1)) / Px" color=green fill=solid sub="Implicit ClipRect" detail="Constrained scroll axis enables scrollbars and virtualization"
      g_kid: box "Kids: H(Auto)/Px · W(Fill)" color=green sub="Cross axis may Fill" detail="Main scroll axis hugs content or uses fixed Px"
    }
  }
  sticky: group "Node.Sticky (L1 Transform Clamp · 0 L2 Rebuilds)" {
    row gap=1.8 align=center {
      sc: box "Scroll Channel\n(scrollY)" accent detail="Nearest ancestor .Scroll() viewport and L1 scroll channel"
      clamp: box "Section Clamp\n[0 .. secH − hdrH]" fill=dots detail="Clamped strictly inside immediate parent section Col"
      hdr: box "Sticky Header\nZOrder > 0" color=cyan detail="Pins to viewport edge at 120 Hz without triggering L2 build"
    }
  }
}

t_auto -> t_fill "scrollUnbounded" style=dashed color=red
g_vp -> g_kid "bounded viewport" style=signal color=green
g_vp#s -> sc#n style=dashed
sc -> clamp -> hdr style=signal
```

## Layout Caching, `CustomLayout`, and `OnLayout`

Etch keeps full-tree layout fast in a single pass via a per-node **`measureCacheSlot`** inside the arena (`ui/layout_cache.go`, `ui/layout_intrinsic.go`):

- **Fast-path flex:** LTR `Row`/`Col` with `AlignStart` and fixed/leaf children skip intermediate scratch buffers.
- **Constraint-independent memoization:** When a subtree's measured size does not depend on available space (fixed boxes, `NoWrap` text), repeated probes hit `measureCacheSlot` in O(1).
- **Width-fit text caching:** Wrapping text caches both its natural width and probed width so re-probes in `[outW, cachedAvailW]` avoid re-shaping.

When built-in containers are not enough (radial menus, masonry grids, Gantt tracks, node canvases), implement `ui.CustomLayout` (`Measure` + `Arrange`) and mount it via `ui.Custom(c, myLayout)`. `*ui.LayoutCtx` gives allocation-free access to in-flow children (`ChildCount`, `MeasureChild`, `PlaceChild`, `VisibleRect`).

To observe resolved geometry after layout, chain `.OnLayout(func(bounds, visible geom.RectF))`. Etch deduplicates callbacks per frame via `onLayoutMemo` and guards against feedback loops with a **3-pass per-frame limit** (`layout_cycle` warning if `OnLayout` mutates `ui.State` unconditionally).

```lineform
@title "measureCacheSlot, CustomLayout (Measure→Arrange) & OnLayout 3-Pass Guard"

grid cols=3 col_gap=1.6 row_gap=1.6 align=center {
  pass: box "layoutAll()\nSingle Pass" row=1 col=1 accent detail="Clears dirty caches; attempts scope-local relayout first"
  cache: box "measureCacheSlot" row=1 col=2 fill=dots sub="O(1) indep / width-fit" detail="Reuses cached dimensions for unchanged or constraint-independent subtrees"
  cust: box "CustomLayout\nMeasure → Arrange" row=1 col=3 sub="MeasureChild / PlaceChild" detail="Computes Size2D then places in-flow children in content-relative DIPs"

  guard: diamond "Pass <= 3?" row=2 col=1 detail="Etch caps OnLayout-triggered relayouts at 3 passes per frame"
  mut: diamond "State\nchanged?" row=2 col=2 detail="Guard writes with threshold bools or >= 0.5 DIP hysteresis"
  onl: box "OnLayout(bounds, vis)" row=2 col=3 sub="onLayoutMemo dedup" detail="Fires only when resolved bounds or visible rect changed"

  warn: box "layout_cycle\nDevWarning" row=3 col=1 color=red sub="Aborts after 3 passes" detail="Prevents infinite layout oscillation within a frame"
  emit: box "Emit Snapshot\n→ L1 / L0" row=3 col=2 color=green fill=solid detail="Commits retained scene segments to rt.Surface"
}

pass#e -> cache#w style=signal
cache#e -> cust#w style=signal
cust#s -> onl#n style=signal
onl#w -> mut#e style=signal
mut#s -> emit#n "No" style=signal color=green
mut#w -> guard#e "Yes" style=dashed color=yellow
guard#n -> pass#s "Yes" style=dashed color=yellow
guard#s -> warn#n "No (> 3)" style=dashed color=red
```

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

```lineform
@title "Responsive Breakpoints: c.Viewport() vs Pane OnLayout"

col gap=1.5 align=center {
  ev: chip "Window Resize or Split-Pane Drag" accent
  row gap=2.2 align=stretch {
    win: group "Window-Level · c.Viewport()" badge="0 FLICKER" gap=1.0 {
      w1: box "Read c.Viewport().W" fill=solid sub="Known before build" detail="Auto-subscribes active Scope / Memo / For scope"
      w2: box "Single-Pass Branch" color=green sub="< 640 Col · >= 640 Row" detail="Zero extra layout pass and zero one-frame jump"
    }
    pane: group "Pane-Level · Node.OnLayout" badge="LOCAL PANE" gap=1.0 {
      p1: box "OnLayout(bounds, _)" fill=dots sub="compact.Set(W < 420)" detail="Discrete bool state avoids continuous relayouts"
      p2: box "Child ui.Scope" color=cyan sub="Rebuilds only on crossing" detail="Equality no-op on State.Set stays within 3-pass guard"
    }
  }
}

ev#s -> [win.w1#n, pane.p1#n] style=signal
win.w1 -> win.w2 style=signal
pane.p1 -> pane.p2 style=signal
```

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

```lineform
@title "Unified ui.For / ui.ForN Viewport & Overscan Window"

row gap=2.2 align=stretch {
  strip: group "Bounded Scroll Col (1M Logical Rows)" gap=0.8 {
    pre: box "Prefix Spacer" border=dashed sub="0 live nodes" detail="Collapses off-screen rows above window into one extent"
    ovt: box "Top Overscan" fill=dots sub="Buffer above viewport" detail="Realized nodes ready for instant upward L1 scroll"
    vis: box "Visible Viewport" accent fill=solid sub="O(visible) live nodes" detail="Only rows on screen + overscan occupy arena slots"
    ovb: box "Bottom Overscan" fill=dots sub="Buffer below viewport" detail="Default overscan = max(viewport*2, 1024) DIP"
    suf: box "Suffix Spacer" border=dashed sub="0 live nodes" detail="Collapses off-screen rows below window into one extent"
  }
  ctrl: col gap=1.4 align=stretch {
    idx: box "Offset Index" color=cyan sub="UniformExtent: O(1)\nVariable: Fenwick O(log N)" detail="Computes exact prefix/suffix heights and first visible row"
    l1: box "L1 Scroll Path" color=green sub="Delta <= 25% overscan\n0 L2 rebuilds · 120 Hz" detail="Pure GPU transform translation while inside overscan margin"
    l2: box "L2 Window Shift" color=yellow sub="Delta > 25% overscan\nMaterialize next slice" detail="ViewportNeed flushes post-frame to recycle leaving/entering rows"
  }
}

idx#w -> [strip.pre#e, strip.suf#e] style=dashed
strip.vis#e -> l1#w "within buffer" style=signal color=green
strip.ovb#e -> l2#w "crosses 25%" style=signal color=yellow
l2 -> idx "re-index" style=dashed
strip.ovt#e -> l1#w style=dashed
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
