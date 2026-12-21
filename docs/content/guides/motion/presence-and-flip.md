+++
title = "Presence and Layout Transitions (FLIP)"
nav_title = "Presence and FLIP"
description = "Animate mount/unmount lifecycles with ui.Presence (including declarative From styles) and choreograph zero-rebuild implicit visual and 2D FLIP animations with Node.Animate."
+++

# Presence and Layout Transitions (FLIP)

Two declarative primitives :badge[L1]{variant="tip"} animate lifecycle and layout changes with **zero L2 rebuilds during flight**:

- **`ui.Presence`**: Keeps exiting subtrees mounted until their L1 exit animation settles, then unmounts and releases the channel; supports declarative `From` visual overrides alongside `PresenceState.Progress`.
- **`Node.Animate`**: SwiftUI-style implicit L1 animation in [`ChannelBank`](./motion.md) that diffs visual properties (`Bg`, `Fg`, `Border`, `Opacity`, `Radius`, `Translate`, `Scale`, `Rotate`) and optional parent-relative 2D FLIP `Layout`/`Size` shifts across commits.

## Enter and Exit with `ui.Presence`

```go
func Presence(c *Ctx, visible bool, spec PresenceSpec, fn func(*Ctx, PresenceState)) Node
```

When `visible` becomes `false`, L1 animates `Progress` from `1 -> 0` while keeping `fn` mounted. On settle, `Presence` marks its scope dirty once, unmounts `fn`, and releases the channel — idle hidden blocks hold **zero active channels and zero child nodes**.

```lineform
title "ui.Presence Lifecycle Timeline"

lanes ticks=[] {
  phase "Enter" from=0 to=2.2 accent
  phase "Visible" from=2.2 to=4.2
  phase "Exit (L1)" from=4.2 to=7.2
  phase "Settled" from=7.2 to=10.0

  lane vis "visible" {
    v_on: bar "true" from=0 to=4.2 accent detail="visible == true keeps subtree active"
    v_off: region "false" from=4.2 to=7.2 detail="visible flips false; re-entry cancels unmount"
  }
  lane cb "ChannelBank" {
    c_en: bar "enter 0→1" from=0 to=2.2 accent detail="Spring or transition drives Progress 0 → 1"
    c_st: bar "present (1)" from=2.2 to=4.2 detail="Settled at Progress = 1"
    c_ex: bar "exit 1→0" from=4.2 to=7.2 fill=dots detail="Zero L2 runs while exiting on L1"
  }
  lane sub "Subtree" {
    m_on: bar "mounted" from=0 to=4.2 detail="Interactive mounted subtree"
    m_ex: bar "exiting guard" from=4.2 to=7.2 fill=hatch detail="exitingDepth > 0 prevents focus/click races"
  }
  settled: region "idle · 0 slots · unmounted" from=7.2 to=10.0 detail="Hidden and settled: channel released and subtree unmounted (or .Collapsed with KeepMounted)"
}

cb.c_ex -> settled "OnSettle" style=signal
```

### `ui.PresenceSpec`

::param-field
+++
name = "Enter"
type = 'ui.SpringSpec'
default = "SpringSpec{Stiffness: 380, Damping: 32, Mass: 1}"
+++
Enter spring when `EnterTransition == nil`.
::

::param-field
+++
name = "Exit"
type = 'ui.SpringSpec'
default = "SpringSpec{Stiffness: 380, Damping: 32, Mass: 1}"
+++
Exit spring when `ExitTransition == nil`.
::

::param-field
+++
name = "EnterTransition"
type = '*ui.TransitionSpec'
+++
Timed enter transition overriding `Enter`.
::

::param-field
+++
name = "ExitTransition"
type = '*ui.TransitionSpec'
+++
Timed exit transition overriding `Exit`.
::

::param-field
+++
name = "From"
type = 'ui.Visual'
+++
Declarative enter-from / exit-to overrides (`Opacity`, `Scale`/`ScaleXY`, `Translate`/`TranslateX`/`TranslateY`) automatically bound on direct child nodes of `fn`, interpolating from `From` toward each node's committed values across `Progress` `[0..1]`.
::

::param-field
+++
name = "KeepMounted"
type = 'bool'
default = "false"
+++
Keeps `fn` mounted after exit settles (`Progress: ConstChannel(0), Closed: true`) so callers can apply `.Collapsed()` while preserving internal state.
::

::param-field
+++
name = "SkipInitialEnter"
type = 'bool'
default = "false"
+++
Snaps `Progress` to `1` when already `visible == true` on initial mount.
::

Use `ui.PresenceTransition(spec)` to adapt a single `ui.TransitionSpec` into a symmetric `PresenceSpec`.

### `ui.PresenceState`

| Field | Type | Behavior |
| --- | --- | --- |
| `Progress` | `ui.Channel` | L1 channel in `[0..1]` for `h.Bind().Opacity`, `.Scale`, `.TranslateX`/`.TranslateY`, `ui.Lerp`, or `ui.Mix` (optional when using `PresenceSpec.From`) |
| `Entering` | `bool` | `true` while `visible` is true, enter is non-instant, and `Progress < 1` |
| `Exiting` | `bool` | `true` while `visible` is false and the exit animation is still running |
| `Closed` | `bool` | `true` only when `KeepMounted: true` and exit has settled (`Progress == 0`) |

::callout
+++
type = "info"
title = "Interruptible re-entry and input guard"
+++
- Flipping `visible` back to `true` mid-exit cancels the unmount callback, bumps the generation counter, and reverses the active L1 channel from its current progress toward `1`.
- While `ps.Exiting` is true, `c.exitingDepth` prevents exiting subtrees from stealing focus; add `h.PassThrough()` on exiting overlays so clicks pass underneath immediately.
::

### Examples

::code-group

```go [banner.go]
func Banner(c *ui.Ctx, show *ui.State[bool]) {
	visible := show.Get(c)
	ui.Presence(c, visible, ui.PresenceSpec{
		Enter: ui.SpringSnappy(),
		Exit:  ui.SpringGentle(),
		From:  ui.Visual{}.Opacity(0).TranslateY(-12).Scale(0.96),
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
		// Internal input/scroll state survives collapse/expand cycles
	})
})
```

::

## Implicit Property Animation and FLIP (`Node.Animate`)

```go
func (n Node) Animate(a Anim) Node
```

On each commit, `ChannelBank` snapshots previous vs. current committed properties for nodes carrying `.Animate(...)` keyed by `Anim.Key` (defaulting to the node's `ui.Key`). Any changed property included in `Anim.Props` (defaulting to `ui.AnimVisual`: `Bg`, `Fg`, `Border`, `Opacity`, `Radius`, `Translate`, `Scale`, `Rotate`) spawns or retargets a pointer-free L1 `propLease` (preserving velocity on interruption) with zero idle channels at rest.

When `Layout: true` and/or `Size: true`, L1 also tracks parent-relative bounds `(X, Y, W, H)`. When a sibling shifts by `> 0.5` DIP under the same parent, L1 computes the inverse delta `(dx, dy, dw, dh) = prev - curr` and plays up to four pointer-free FLIP springs (or transitions) decaying back to `0`.

```lineform
title "FLIP Measure, Invert, and Play Pipeline (L1 ChannelBank)"

row gap=2.5 align=stretch {
  group s1 "1 · First" badge="PREV" {
    prev: box "card (key=42)" fill=dots detail="Previous committed bounds (x0, y0, w0, h0)"
  }
  group s2 "2 · Last + Invert" badge="DELTA" {
    col gap=1.8 align=stretch {
      ghost: box "prev rect" border=dashed detail="Snapshot from previous commit"
      curr: box "new rect" accent detail="Current bounds (x1, y1, w1, h1); triggers when Δ > 0.5 DIP"
    }
  }
  group s3 "3 · Play" badge="L1 VSYNC" {
    col gap=1.8 align=stretch {
      play: box "Transform2D += Δ" accent detail="Decays up to 4 pointer-free springs back to 0"
      mid: box "retarget" fill=hatch detail="OffsetValue(new Δ) preserves velocity mid-flight"
    }
  }
}

s1.prev -> s2.ghost style=dashed
s2.ghost -> s2.curr "Δ = prev − curr" style=signal
s2.curr -> s3.play "spawn ≤ 4" style=signal
s3.mid -> s3.play "mid-flight" style=dashed
```

### `ui.Anim`

::param-field
+++
name = "Spring"
type = 'ui.SpringSpec'
default = "SpringSpec{Stiffness: 320, Damping: 32, Mass: 1}"
+++
Custom spring used when `Transition == nil`. Automatically applies `.ForDIP()` on DIP-space properties (position, size, translate, radius) if `SettleEps <= 0`. Pass `Instant: true` to snap while still recording snapshots.
::

::param-field
+++
name = "Transition"
type = '*ui.TransitionSpec'
+++
Optional timed transition overriding `Spring`. A non-nil zero `Duration` (when `!Instant`) defaults to `motion.DefaultTransitionSpec()`.
::

::param-field
+++
name = "Key"
type = 'uint64'
default = "NodeKey (ui.Key)"
+++
Stable animation/FLIP identity. When `0`, uses the enclosing `ui.Key`; if both are `0`, `Animate` is a no-op.
::

::param-field
+++
name = "Layout"
type = 'bool'
default = "false"
+++
Animates parent-relative X/Y position deltas (FLIP; ORs `ui.AnimPos` into `Props`).
::

::param-field
+++
name = "Size"
type = 'bool'
default = "false"
+++
Animates W/H size deltas (FLIP; ORs `ui.AnimSize` into `Props`), interpolating background, border, and clip rect. Set both `Layout: true, Size: true` for full 2D position + size FLIP.
::

::param-field
+++
name = "Props"
type = 'ui.AnimProp'
default = "0 (ui.AnimVisual)"
+++
Selective property bitmask (`uint16`) controlling which properties `.Animate(...)` tracks. Zero value defaults to `ui.AnimVisual` (`AnimBg | AnimFg | AnimBorder | AnimOpacity | AnimRadius | AnimTranslate | AnimScale | AnimRotate`). Combine individual flags (`AnimPos`, `AnimSize`, `AnimBg`, `AnimFg`, `AnimBorder`, `AnimOpacity`, `AnimRadius`, `AnimTranslate`, `AnimScale`, `AnimRotate`) or presets (`AnimColors`, `AnimTransform`, `AnimVisual`, `AnimAll`) so implicit color/border transitions never hijack scroll-linked transforms:

```go [selective_anim.go]
// Animate only background and border color; leave scroll-bound TranslateY untouched.
card.Animate(ui.Anim{
	Props:  ui.AnimBg | ui.AnimBorder,
	Spring: ui.SpringSnappy(),
})
```
::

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
				card := ui.Col(c).
					W(ui.Fill).
					PadAll(12).
					Radius(8).
					Clip(ui.ClipRounded).
					Bg(bg).
					Animate(ui.Anim{
						Layout: true,
						Size:   true,
						Spring: ui.SpringSnappy(),
					}).
					OnClick(func(*ui.InputEvent) {
						if exp == t.ID {
							expandedID.Set(0)
						} else {
							expandedID.Set(t.ID)
						}
					})
				card.Body(func() {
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

## Pitfalls

| Scenario | Behavior | Pattern |
| --- | --- | --- |
| **Window resize** | `ChannelBank` cancels active FLIPs when `resized == true` so nodes snap cleanly to edges. | Intentional — no workaround needed. |
| **Scrolling** | FLIP tracks parent-relative bounds; L1 scroll transforms do not trigger false FLIPs. | Let [`Node.Scroll`](./scroll-and-pan.md) scroll in L1; never mutate `.Pos()` from scroll offsets. |
| **Reparenting** | Cross-parent moves do not FLIP. | Keep siblings under the same parent (`Grid`, `Wrap`, `Row`, `Col`, or shared `ZStack`). |
| **Missing / index keys** | No `ui.Key` means no-op; slice index keys swap the wrong items on reorder. | Wrap items in `ui.Key(c, item.StableID, ...)` or set `Anim.Key`. |
| **Size FLIP + text** | `Size: true` interpolates bg/border/clip without re-wrapping text each frame. | Pair with `.Clip(ui.ClipRect)` or `.Clip(ui.ClipRounded)`. |
| **`Presence` + FLIP** | Exiting siblings keep occupying layout flow until exit settles. | Position exiting items with `.Absolute()` or trigger sibling FLIP once removed from flow. |
