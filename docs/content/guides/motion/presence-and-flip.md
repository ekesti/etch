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

```lineform
@title "ui.Presence Lifecycle Timeline"

lanes size=[34, 0] ticks=["Enter", "Visible", "Exit (L1)", "Settled"] {
  vis: lane "visible" {
    v_on: bar "true" from=0 to=1.8 accent detail="visible == true mounts and runs Enter spring/transition"
    v_off: region "false" from=1.8 to=3.0 detail="visible flips false; re-entry cancels unmount"
  }
  cb: lane "ChannelBank" {
    c_en: bar "0 → 1" from=0 to=0.9 accent detail="Enter spring or EnterTransition drives Progress 0 -> 1"
    c_st: bar "1 (idle)" from=0.9 to=1.8 detail="Settled at Progress = 1 (0 wakeups)"
    c_ex: bar "exit 1 → 0" from=1.8 to=2.7 fill=dots detail="Zero L2 runs while exiting on L1"
  }
  sub: lane "Subtree" {
    m_on: bar "mounted" from=0 to=1.8 detail="Interactive mounted subtree"
    m_ex: bar "exiting guard" from=1.8 to=2.7 fill=hatch detail="nodeFlagExiting blocks focus/click races during exit"
    m_idle: region "0 slots" from=2.7 to=3.0 detail="Unmounted and channel released (or Closed + .Collapsed with KeepMounted)"
  }
}

cb.c_ex -> sub.m_idle "OnSettle" style=signal
```

::callout{type="info" title="Interruptible re-entry and exiting input guard"}
- **Re-entry cancels unmount:** Flipping `visible` back to `true` mid-exit clears the pending L1 settle callback, bumps the generation counter, and smoothly reverses the live channel back toward `1` with zero jump.
- **No click/focus races:** While `ps.Exiting` is true, `Presence` marks its scope node with `nodeFlagExiting` so exiting widgets cannot steal focus. On modal backdrops or floating banners, also attach `h.PassThrough()` while `ps.Exiting` so clicks pass underneath immediately.
::

## Declarative `From` Overrides, `.Bind()` Composition, and `KeepMounted`

You can animate with `ps.Progress` directly (`panel.Bind().Opacity(ps.Progress)`), or declare **`PresenceSpec.From`** with a `ui.PresenceVisual` bundle (`Opacity`, `Scale`/`ScaleX`/`ScaleY`, `Translate`/`TranslateX`/`TranslateY`, `Rotate`).

`From` walks the direct children emitted by `fn` (recursing transparently through `ui.Scope` wrappers) and interpolates each child from `From` toward its committed value across `Progress [0..1]`. Even better, **`From` composes automatically with existing child `.Bind()` channels** — multiplying opacity/scale and adding translation/rotation — so a toast or popover can combine presence fade/slide with its own interactive or scroll bindings without clobbering either.

When closing a heavy panel or tab whose internal state (scroll position, text drafts, undo history) must survive, set **`KeepMounted: true`** and apply `.Collapsed()` once `ps.Closed` turns true. `Presence` still releases its L1 channel on settle (`Progress` becomes `ui.ConstChannel(0)`), keeping idle channel cost at zero.

```lineform
@title "PresenceSpec.From Composition & KeepMounted Settle Branch"

col gap=1.6 align=center {
  comp: group "1 · PresenceSpec.From Composition" badge="AUTO-COMPOSE" {
    row gap=2.8 align=center {
      from: box "PresenceVisual (From)" accent sub="Progress [0..1] → committed" detail="Walks direct children of fn (through ui.Scope) and binds L1 Lerp channels"
      child: box "Child .Bind() Channels" fill=dots sub="Opacity/Scale: multiply · Translate/Rotate: add" detail="Composes cleanly without overwriting child transforms or opacity bindings"
    }
  }
  exit: group "2 · On Exit Settle (Progress == 0)" badge="0 IDLE SLOTS" {
    row gap=2.8 align=stretch {
      unm: box "KeepMounted: false" sub="Unmount · 0 nodes & 0 slots" detail="Default: drops child nodes and releases ChannelID back to ChannelBank"
      keep: box "KeepMounted: true" color=cyan sub="Closed=true · .Collapsed()" detail="Preserves internal input/scroll state with 0 layout space; L1 channel still released"
    }
  }
}

comp.from#e -> comp.child#w "compose" style=signal
comp.child#s --> exit.unm#n "default"
comp.child#s --> exit.keep#n "preserve state"
```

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

```lineform
@title "FLIP Measure, Invert, and Play Pipeline (L1 ChannelBank)"

grid cols=2 col_gap=1.8 row_gap=1.6 align=stretch {
  s1: group "1 · First (Prev)" badge="PREV" row=1 col=1 {
    prev: box "card (key=42)" fill=dots sub="RelRect (x0, y0, w0, h0)" detail="Snapshot stored per stable key + ParentKey on previous commit"
  }
  s2: group "2 · Last & Invert" badge="DELTA" row=1 col=2 {
    curr: box "New RelRect (x1, y1)" accent sub="Δ = prev − curr (> 0.5 DIP)" detail="Only fires under the same ParentKey; scrolling transforms never trigger false FLIPs"
  }
  s3: group "3 · Play (L1 VSync)" badge="<= 4 SPRINGS" row=2 col=2 {
    play: box "Transform & Clip += Δ" accent sub="Decay Δ → 0 (ForDIP)" detail="AnimPos patches Transform2D; AnimSize interpolates bg, border, and clip bounds"
  }
  s4: group "Interruptions" badge="ROBUST" row=2 col=1 {
    mid: box "Retarget / Resize" fill=hatch sub="OffsetValue(Δ) · Snap" detail="Mid-flight reorders add Δ without dropping velocity; window resize cancels FLIP cleanly"
  }
}

s1.prev#e -> s2.curr#w "commit"
s2.curr#s -> s3.play#n "spawn leases" style=signal
s4.mid#e --> s3.play#w "retarget / cancel"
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
