+++
title = "Presence and Layout Transitions (FLIP)"
nav_title = "Presence and FLIP"
description = "Choreograph enter/exit mount lifecycles with ui.Presence (From overrides and KeepMounted) and zero-rebuild implicit visual and 2D FLIP animations with Node.Animate."
+++

# Presence and Layout Transitions (FLIP)

Two declarative primitives :badge[L1]{variant="tip"} animate lifecycle changes and layout shifts with **zero L2 rebuilds during flight** and **zero idle channels at rest**:

- **`ui.Presence`** keeps exiting subtrees mounted while L1 animates `Progress` from `1 -> 0`, blocks focus/click races during exit, and unmounts cleanly on L1 settle (or switches to `Closed: true` with `KeepMounted`).
- **`Node.Animate`** diffs committed visual properties and optional parent-relative 2D FLIP bounds selected by an explicit `ui.AnimProp` bitmask, leasing pointer-free L1 springs or transitions only while values are moving.

For exhaustive option fields, `PresenceVisual` methods, and the complete 14-flag `ui.AnimProp` bitmask table, see the [Presence and FLIP Reference](/reference/motion/presence-and-flip).

## Enter and Exit Lifecycles with `ui.Presence`

Ordinarily, hiding an `if open { ... }` block destroys its nodes on the same frame — leaving nothing on screen to fade or slide out. `ui.Presence` bridges that gap: it owns a single scoped L1 channel, mounts your builder when `visible` turns `true`, and keeps the subtree alive across its exit animation when `visible` turns `false`. Once L1 settles at `0`, `Presence` wakes its scope once to unmount the subtree and release the channel.

```lineform inspector
@title "ui.Presence Lifecycle Timeline"

lanes gap=1.6 size=[35, 0] ticks=["Enter", "Visible", "Exit (L1)", "End"] {
  phase "Mounted (Interactive)" from=0 to=1.8 color=blue
  phase "Exiting (L1 Only)" from=1.8 to=2.7 color=yellow

  vis: lane "visible" {
    v_on: bar "true" from=0 to=1.8 accent detail="visible == true mounts and runs Enter spring/transition"
    v_off: region "false (re-entry cancels unmount)" from=1.8 to=3.0 detail="Flipping visible true mid-exit cancels OnSettle and reverses back to 1"
  }
  cb: lane "ChannelBank" {
    c_en: bar "0 → 1" from=0 to=0.9 accent detail="Enter spring or EnterTransition drives Progress 0 -> 1"
    c_st: bar "1 (idle)" from=0.9 to=1.8 color=green detail="Settled at Progress = 1 (0 wakeups)"
    c_ex: bar "exit 1 → 0" from=1.8 to=2.7 fill=dots color=yellow detail="Zero L2 runs while exiting on L1"
  }
  sub: lane "Subtree" {
    m_on: bar "mounted" from=0 to=1.8 color=blue detail="Interactive mounted subtree"
    m_ex: bar "nodeFlagExiting" from=1.8 to=2.7 fill=hatch color=yellow detail="nodeFlagExiting blocks focus/click races; add PassThrough() on backdrops"
    m_idle: region "0 slots" from=2.7 to=3.0 color=green detail="Unmounted and channel released (or Closed + .Collapsed with KeepMounted)"
  }
}

cb.c_ex -> sub.m_idle "OnSettle" style=signal

@step "1. Enter & Settled (0 → 1)" focus=[vis.v_on, cb.c_en, cb.c_st, sub.m_on] caption="visible == true mounts the subtree and drives Progress 0 → 1 on L1, then drops to 0 wakeups."
@step "2. Exiting Guard (L1 Only)" focus=[vis.v_off, cb.c_ex, sub.m_ex] caption="visible == false keeps the subtree mounted with nodeFlagExiting while L1 animates 1 → 0; flipping true reverses smoothly."
@step "3. OnSettle Unmount & 0 Slots" focus=[cb.c_ex, sub.m_idle] wires=[cb.c_ex->sub.m_idle] caption="When L1 settles at 0, OnSettle wakes the scope once to unmount (or Collapse with KeepMounted) and free the slot."
```

::callout{type="info" title="Interruptible re-entry and exiting input guard"}
- **Re-entry cancels unmount:** Flipping `visible` back to `true` mid-exit clears the pending L1 settle callback, bumps the generation counter, and smoothly reverses the live channel back toward `1` with zero jump.
- **No click/focus races:** While `ps.Exiting` is true, `Presence` marks its scope node with `nodeFlagExiting` so exiting widgets cannot steal focus. On modal backdrops or floating banners, also attach `h.PassThrough()` while `ps.Exiting` so clicks pass underneath immediately.
::

## Declarative `From` Overrides, `.Bind()` Composition, and `KeepMounted`

You can animate with `ps.Progress` directly (`panel.Bind().Opacity(ps.Progress)`), or declare **`PresenceSpec.From`** with a `ui.PresenceVisual` bundle (`Opacity`, `Scale`/`ScaleX`/`ScaleY`, `Translate`/`TranslateX`/`TranslateY`, `Rotate`).

`From` walks the direct children emitted by `fn` (recursing transparently through `ui.Scope` wrappers) and interpolates each child from `From` toward its committed value across `Progress [0..1]`. Even better, **`From` composes automatically with existing child `.Bind()` channels** — multiplying opacity/scale and adding translation/rotation — so a toast or popover can combine presence fade/slide with its own interactive or scroll bindings without clobbering either.

When closing a heavy panel or tab whose internal state (scroll position, text drafts, undo history) must survive, set **`KeepMounted: true`** and apply `.Collapsed()` once `ps.Closed` turns true. `Presence` still releases its L1 channel on settle (`Progress` becomes `ui.ConstChannel(0)`), keeping idle channel cost at zero.

::code-group

```go [banner.go]
func Banner(c *ui.Ctx, show *ui.State[bool]) {
	ui.Presence(c, show.Get(c), ui.PresenceSpec{
		Enter: ui.SpringSnappy(),
		Exit:  ui.SpringGentle(),
		From:  ui.PresenceVisual{}.Opacity(0).TranslateY(-12).Scale(0.96),
	}, func(c *ui.Ctx, ps ui.PresenceState) {
		h := ui.Row(c).
			PadXY(16, 12).
			Radius(8).
			Bg(ui.Hex(0x1E293B))
		if ps.Exiting {
			h = h.PassThrough()
		}
		h.Body(func() {
			ui.Text(c, "Changes saved", ui.TextStyle{Size: 13}).Fg(ui.Hex(0xF8FAFC))
		})
	})
}
```

```go [keep_mounted.go]
ui.Presence(c, isOpen, ui.PresenceSpec{
	EnterTransition: &ui.TransitionSpec{Duration: 180 * time.Millisecond, Bezier: motion.EaseStandard()},
	ExitTransition:  &ui.TransitionSpec{Duration: 140 * time.Millisecond, Bezier: motion.EaseStandard()},
	KeepMounted:     true,
}, func(c *ui.Ctx, ps ui.PresenceState) {
	panel := ui.Col(c)
	panel.Bind().Opacity(ps.Progress)
	if ps.Closed {
		panel = panel.Collapsed()
	}
	panel.Body(func() {
		// Internal input and scroll state survives collapse/expand cycles.
	})
})
```

::

Use `ui.PresenceTransition(spec)` when enter and exit share one `ui.TransitionSpec`, and set `SkipInitialEnter: true` when a view starts `visible == true` on initial mount and should appear settled immediately.

## Implicit Property Animation and 2D FLIP (`Node.Animate`)

Attach `Node.Animate(ui.Anim{...})` to any keyed node to animate property changes implicitly on commit without manually creating channels:

- **Selective `Props` bitmask:** Zero `Props` defaults to **`ui.AnimVisual`** (`Bg`, `Fg`, `Border`, `Opacity`, `Radius`, `Translate`, `Scale`, `Rotate`), interpolating colors in perceptual Oklab and automatically applying `.ForDIP()` to DIP-space properties. Add **`ui.AnimPos`** and/or **`ui.AnimSize`** (or use `ui.AnimAll`) to opt into 2D FLIP layout transitions. Pass narrow masks like `ui.AnimBg | ui.AnimBorder` (`ui.AnimColors`) when you only want color smoothing.
- **Explicit `.Bind()` always wins:** Any property already bound via `Node.Bind().*` or `ui.Mix` is automatically stripped from `Node.Animate`'s diff flags, so scroll-linked transforms and implicit color transitions compose without fighting.
- **Zero idle overhead:** Static nodes without `.Animate(...)` incur zero snapshotting; active leases compact to `0` slots on settle.

### How 2D FLIP Works in L1

When `Props` includes `ui.AnimPos` or `ui.AnimSize`, `ChannelBank` records each keyed node's parent-relative layout rect `(X, Y, W, H)` on commit. When a sibling moves or resizes by `> 0.5` DIP under the **same parent**, L1 computes `Δ = prev - curr`, applies the inverse offset immediately so the node visually starts at its old geometry, and decays up to four pointer-free springs (`PosX`, `PosY`, `SizeW`, `SizeH`) back to `0`. Mid-flight layout shifts add the new delta via `SpringState.OffsetValue` to preserve live momentum, and window resizes cancel active FLIPs so nodes snap cleanly to resized edges.

```lineform inspector
@title "2D FLIP Geometry: First, Last, Invert (Δ) & Play"

row gap=0.9 align=stretch {
  f: group "1. First (Prev)" border=solid color=blue padding=0.6 {
    col gap=0.55 align=stretch {
      a0: box "Card A (key=42)" sub="y0 (prev)" fill=solid accent size=[8.0, 2.6] detail="RelRect (x0, y0, w0, h0) snapshotted under ParentKey on previous commit"
      b0: region "Card B" size=[8.0, 2.3]
      c0: region "Card C" size=[8.0, 2.3]
    }
  }
  l: group "2. Last (Commit)" border=solid color=cyan padding=0.6 {
    col gap=0.55 align=stretch {
      b1: region "Card B" size=[8.0, 2.3]
      c1: region "Card C" size=[8.0, 2.3]
      a1: box "Card A (key=42)" sub="y1 (new)" color=cyan accent size=[8.0, 2.6] detail="New committed layout moves Card A to y1 (> 0.5 DIP delta)"
    }
  }
  inv: group "3. Invert (+Δ)" border=dashed color=yellow padding=0.6 {
    col gap=0.55 align=stretch {
      ai: box "Visual at y0" sub="Transform += Δ" fill=dots color=yellow size=[8.0, 2.6] detail="L1 applies inverse offset Δ = y0 − y1 immediately so Card A starts visually at y0"
      sp: region "Δ = y0 − y1" sub="Inverted offset" border=dashed size=[8.0, 2.3]
      ag: region "Committed y1" border=dashed color=cyan size=[8.0, 2.3]
    }
  }
  pl: group "4. Play (L1 VSync)" border=solid color=green padding=0.6 {
    col gap=0.55 align=stretch {
      bp: region "Card B" size=[8.0, 2.3]
      mid: region "Decay Δ → 0" sub="ForDIP RK4 spring" fill=hatch color=green size=[8.0, 2.3] detail="Up to 4 springs (PosX/Y, SizeW/H) decay Δ → 0 with 0 L2 rebuilds; OffsetValue preserves velocity"
      ap: box "Card A Settled" sub="0 idle slots" fill=solid color=green size=[8.0, 2.6] detail="Window resize cancels active FLIPs cleanly; active leases compact to 0 on settle"
    }
  }
}

dim f#n:0 .. pl#n:1 "Same ParentKey · 0 L2 Rebuilds During Flight" offset=-1.3 color=blue
dim pl.bp#n:1 .. pl.ap#s:1 "Δ = y0 − y1" offset=1.4 color=yellow
mark target f.a0#w:0.5 r=0.38 color=magenta
mark target l.a1#w:0.5 r=0.38 color=cyan
note f "Window resize cancels FLIP; mid-flight retarget adds OffsetValue(Δ)" side=s n=1

@step "1. First (Previous Commit)" focus=[f.a0] caption="ChannelBank snapshots each keyed node's parent-relative RelRect (x0, y0, w0, h0) on commit."
@step "2. Last (New Committed Layout)" focus=[l.a1] caption="After reorder under the same ParentKey, Card A lays out at y1 (diff > 0.5 DIP triggers FLIP)."
@step "3. Invert (Apply Δ = y0 − y1)" focus=[inv.ai, inv.sp, inv.ag] caption="L1 adds inverse offset Δ = y0 − y1 to Transform2D (and clip/bg for AnimSize) so Card A starts at y0."
@step "4. Play (Decay Δ → 0 on L1)" focus=[pl.mid, pl.ap] caption="ForDIP springs decay Δ → 0 at 120 Hz with 0 L2 rebuilds, compacting to 0 idle slots on settle."
```

::code-group

```go [task_list.go]
func TaskList(c *ui.Ctx, tasks []Task, expandedID *ui.State[uint64]) {
	exp := expandedID.Get(c)
	ui.Col(c).Gap(8).Body(func() {
		for _, task := range tasks {
			t := task
			ui.Key(c, t.ID, func() {
				isExp := exp == t.ID
				bg := ui.Hex(0x1E293B)
				if isExp {
					bg = ui.Hex(0x273549)
				}
				ui.Col(c).
					W(ui.Fill).
					PadAll(12).
					Radius(8).
					Clip(ui.ClipRounded).
					Bg(bg).
					Animate(ui.Anim{
						Props:  ui.AnimVisual | ui.AnimPos | ui.AnimSize,
						Spring: ui.SpringSnappy(),
					}).
					OnClick(func(*ui.InputEvent) {
						expandedID.Update(func(cur uint64) uint64 {
							if cur == t.ID {
								return 0
							}
							return t.ID
						})
					}).
					Body(func() {
						ui.Text(c, t.Title, ui.TextStyle{Size: 14})
						if isExp {
							ui.Text(c, t.Details, ui.TextStyle{Size: 12}).Fg(ui.Hex(0x94A3B8))
						}
					})
			})
		}
	})
}
```

```go [selective_anim.go]
// Animate only background and border colors; leave scroll-bound TranslateY untouched.
card.Animate(ui.Anim{
	Props:  ui.AnimBg | ui.AnimBorder,
	Spring: ui.SpringSnappy(),
})
```

::

## Pitfalls

| Scenario | Behavior | Fix |
| :--- | :--- | :--- |
| **Missing or index keys** | `Node.Animate` without a key is a no-op; slice-index keys FLIP the wrong items on reorder. | Wrap items in `ui.Key(c, item.StableID, ...)` or set `Anim.Key`. |
| **`AnimSize` without `.Clip(...)`** | `ui.AnimSize` interpolates bg, border, and clip rects in L1 without re-wrapping text each frame; unclipped children overflow during resize. | Always pair `ui.AnimSize` with `.Clip(ui.ClipRect)` or `.Clip(ui.ClipRounded)`. |
| **Cross-parent reparenting** | FLIP requires matching `ParentKey`; moving a node to another container snaps. | Keep FLIP siblings under one parent (`Row`, `Col`, `Wrap`, `Grid`, or shared `ZStack`). |
| **Window resize** | `ChannelBank` cancels active FLIPs on resize so elements snap cleanly to new edges. | Intentional — no workaround needed. |
| **`Presence` exiting siblings in flow** | Exiting items continue occupying flex space until their exit settles. | Position exiting items `.Absolute()` or trigger sibling FLIP once removed from flow. |
| **Ignoring `PresenceVisual` return values** | `ui.PresenceVisual` is an immutable value type. | Always chain or assign returns (`ui.PresenceVisual{}.Opacity(0).Scale(0.96)`). |

For all fields, constants, and `ctl`/`uitest` probe hooks, see the [Presence and FLIP Reference](/reference/motion/presence-and-flip).
