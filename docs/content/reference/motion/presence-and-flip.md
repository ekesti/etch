+++
title = "Presence and Implicit Animation (FLIP)"
nav_title = "Presence & FLIP"
description = "Exhaustive API reference for ui.Presence (PresenceSpec, PresenceVisual, PresenceState, KeepMounted) and Node.Animate (ui.Anim, AnimProp bitmask, 2D FLIP layout transitions)."
+++

# Presence and Implicit Animation (FLIP)

`ekesti.dev/etch/ui` :badge[L1]{variant="tip"} :badge[L2]{variant="info"} · :badge[0 idle slots]{variant="tip"} · :badge[Zero L2 Rebuilds in Flight]{variant="tip"}

Two declarative primitives handle lifecycle transitions and implicit property/layout choreography in L1 `ChannelBank` without manual channel plumbing:

- **`ui.Presence`** mounts a subtree while `visible == true`, keeps it alive through its L1 exit animation when `visible` flips `false`, and unmounts (or switches to `Closed: true` with `KeepMounted`) on L1 settle.
- **`Node.Animate`** diffs committed visual properties and optional parent-relative 2D FLIP bounds selected by an explicit `ui.AnimProp` bitmask, leasing pointer-free L1 springs or transitions only while values are in flight.

Conceptual guide: [Presence and Layout Transitions (FLIP)](/guides/motion/presence-and-flip). Motion tier rules: [Motion Overview](/reference/motion).

## Decision Matrix

| Scenario | Use | L2 Rebuilds in Flight | Idle Channels | Key Requirement |
| :--- | :--- | :---: | :---: | :--- |
| Dialog, sheet, popover, toast, or conditional banner mount/unmount | `ui.Presence(c, visible, spec, fn)` | **0** (1 settle rebuild on exit end) | **0** (when unmounted / closed) | Use `PresenceSpec.From` or `ps.Progress`; add `.PassThrough()` when `ps.Exiting` if pointer should fall through. |
| Collapsible panel whose internal state (inputs, scroll) must survive closing | `ui.Presence` with `KeepMounted: true` + `if ps.Closed { h = h.Collapsed() }` | **0** | **0** (when closed) | Channel is released on exit settle (`Progress == ConstChannel(0)`). |
| Smooth bg/fg/border/opacity/radius/transform change on state flip | `Node.Animate(ui.Anim{Props: ...})` | **0** | **0** | Keyed node (`ui.Key` or `Anim.Key`); zero `Props` defaults to `ui.AnimVisual`. |
| Reordering list/grid items or expanding/collapsing cards (2D FLIP) | `Node.Animate(ui.Anim{Props: ui.AnimVisual | ui.AnimPos | ui.AnimSize})` | **0** | **0** | Stable `ui.Key(c, item.ID, ...)` under the **same parent**; pair `AnimSize` with `.Clip(...)`. |
| Hover, press, or keyboard focus ring | `Node.Interactive` ([Specs & Channels](/reference/motion/specs-and-channels)) | **0** | **0** | Prefer over `Node.Animate` + `OnHover` so hover triggers zero L2 commits. |

---

## Mount / Unmount Choreography (`ui.Presence`)

```go [presence_sig.go]
func Presence(c *Ctx, visible bool, spec PresenceSpec, fn func(*Ctx, PresenceState)) Node
func PresenceTransition(spec TransitionSpec) PresenceSpec
```

`PresenceTransition(spec)` adapts one `ui.TransitionSpec` into a symmetric `PresenceSpec` (returning `Enter: SpringSpec{Instant: true}, Exit: SpringSpec{Instant: true}` when `spec.Instant || (spec.Duration <= 0 && spec.Delay <= 0)`).

### `ui.Presence` State Machine

```lineform inspector
@title "ui.Presence Lifecycle & KeepMounted State Machine"

@style flow { color=cyan style=signal }
@style reenter { color=magenta style=dashed }

col gap=1.8 align=center {
  unm: box "Unmounted / Closed" sub="0 channels · 0 idle slots · KeepMounted -> Closed=true" ports=[
    { id="mount", side=w, along=0.5 },
    { id="settle", side=e, along=0.5 }
  ] detail="Initial hidden state, or KeepMounted settled state (Closed=true, Progress=ConstChannel(0))"
  active: group "Active L1 Channel" badge="L1 IN FLIGHT" dir=lr gap=2.2 padding=0.8 {
    ent: box "Entering" accent sub="Progress: 0 -> 1" ports=[
      { id="in", side=n, along=0.5 },
      { id="out", side=e, along=0.5 },
      { id="re", side=s, along=0.5 }
    ] detail="visible=true; L1 animates Enter spring or EnterTransition (SkipInitialEnter snaps to 1)"
    pres: box "Visible (Present)" fill=solid sub="Progress == 1" ports=[
      { id="in", side=w, along=0.5 },
      { id="out", side=e, along=0.5 }
    ] detail="Mounted and interactive; zero L2 rebuilds once settled"
    ex: box "Exiting (L1)" fill=dots color=yellow sub="Progress: 1 -> 0\nnodeFlagExiting" ports=[
      { id="in", side=w, along=0.5 },
      { id="done", side=n, along=0.5 },
      { id="re", side=s, along=0.5 }
    ] detail="visible=false; blocks focus/click races; visible=true mid-exit cancels unmount cleanly"
  }
}

unm.mount -> active.ent.in "visible=true" use=flow
active.ent.out -> active.pres.in "settle (1)" use=flow
active.pres.out -> active.ex.in "visible=false" use=flow
active.ex.re -> active.ent.re "re-enter (cancel unmount)" curve=smooth use=reenter
active.ex.done -> unm.settle "OnSettle(0) -> unmount / Closed" use=flow
```

### `ui.PresenceSpec` Fields

::param-field
+++
name = "Enter"
type = "ui.SpringSpec"
lang = "go"
default = "SpringSpec{Stiffness: 380, Damping: 32, Mass: 1}"
+++
Enter spring used when `EnterTransition == nil`. Zero `Stiffness` (when `!Instant`) resolves to `380 / 32 / 1`.
::

::param-field
+++
name = "Exit"
type = "ui.SpringSpec"
lang = "go"
default = "SpringSpec{Stiffness: 380, Damping: 32, Mass: 1}"
+++
Exit spring used when `ExitTransition == nil`. Zero `Stiffness` (when `!Instant`) resolves to `380 / 32 / 1`.
::

::param-field
+++
name = "EnterTransition"
type = "*ui.TransitionSpec"
lang = "go"
+++
Optional timed enter transition overriding `Enter`. Non-nil `Instant` or `Duration <= 0 && Delay <= 0` snaps immediately.
::

::param-field
+++
name = "ExitTransition"
type = "*ui.TransitionSpec"
lang = "go"
+++
Optional timed exit transition overriding `Exit`. Non-nil `Instant` or `Duration <= 0 && Delay <= 0` unmounts immediately without allocating an exit channel.
::

::param-field
+++
name = "From"
type = "ui.PresenceVisual"
lang = "go"
+++
Declarative enter-from / exit-to overrides (`Opacity`, `Scale`, `ScaleX`, `ScaleY`, `Translate`, `TranslateX`, `TranslateY`, `Rotate`) automatically bound on every direct child node of `fn` (recursing transparently through `ui.Scope` wrappers). Interpolates from `From` toward each child's committed value across `Progress [0..1]`, and composes with existing child `Node.Bind()` channels (multiplying opacity/scale, adding translate/rotate).
::

::param-field
+++
name = "KeepMounted"
type = "bool"
lang = "go"
default = "false"
+++
Keeps `fn` mounted after exit settles (`Progress: ui.ConstChannel(0)`, `Closed: true`) and releases the L1 channel. Apply `.Collapsed()` when `ps.Closed` to remove layout participation while preserving child state.
::

::param-field
+++
name = "SkipInitialEnter"
type = "bool"
lang = "go"
default = "false"
+++
When already `visible == true` on the very first mount, snaps `Progress` directly to `1` instead of playing the enter animation.
::

### `ui.PresenceVisual` Methods (Immutable Value Type)

`ui.PresenceVisual` is a compact pointer-free value type — **always assign the returned `PresenceVisual`**.

| Method | Signature | Composition with Child `.Bind()` |
| :--- | :--- | :--- |
| `Opacity` | `func(a float32) PresenceVisual` | Multiplies child bound `Opacity` by `Lerp(fromOp, 1, Progress)` (or `Progress` if `fromOp == 0`). |
| `Scale` | `func(s float32) PresenceVisual` | Sets both `ScaleX` and `ScaleY`; multiplies child bound scales by `Lerp(fromS, 1, Progress)`. |
| `ScaleX` / `ScaleY` | `func(sx float32)` / `func(sy float32)` | Independent axis scale; multiplies child bound scale on that axis. |
| `Translate` | `func(dx, dy float32) PresenceVisual` | Sets both `TranslateX` and `TranslateY`; adds `Lerp(fromT, 0, Progress)` to child bound translation. |
| `TranslateX` / `TranslateY` | `func(dx float32)` / `func(dy float32)` | Single-axis translation in DIPs; adds to child bound translation. |
| `Rotate` | `func(rad float32) PresenceVisual` | Rotation in radians; adds `Lerp(fromRot, 0, Progress)` to child bound rotation. |

### `ui.PresenceState` Fields

| Field | Type | Semantics |
| :--- | :--- | :--- |
| `Progress` | `ui.Channel` | Live L1 channel in `[0..1]` (`0` = exited/from, `1` = present/committed). Bind manually via `Node.Bind()`, `ui.Lerp`, or `ui.Mix`, or omit when `PresenceSpec.From` covers all needed properties. |
| `Entering` | `bool` | `true` while `visible == true`, enter is non-instant, and `Progress < 1`. |
| `Exiting` | `bool` | `true` while `visible == false` and the exit animation is still running. |
| `Closed` | `bool` | `true` **only** when `KeepMounted == true` and the exit animation has settled (`Progress == ConstChannel(0)`). |

### Lifecycle & Input Guard Guarantees (`ui/presence.go`)

- **Interruptible re-entry:** Flipping `visible` back to `true` mid-exit clears the pending L1 settle scope, increments the generation counter, and reverses the live channel smoothly toward `1` with zero unmount/remount flicker.
- **Focus & click race guard (`nodeFlagExiting`):** `Presence` sets `nodeFlagExiting` once on its own scope node while `Exiting == true`, blocking focus and click races until unmount; add `h.PassThrough()` while `ps.Exiting` on modal backdrops or overlays so pointer clicks pass immediately to content underneath.
- **Zero idle channels:** Once unmounted (or `Closed: true` with `KeepMounted: true`), `Presence` releases its `rt.ChannelID` back to `ChannelBank`.

---

## Implicit Property Animation and 2D FLIP (`Node.Animate`)

```go [animate_sig.go]
func (h Node) Animate(a Anim) Node
```

`Node.Animate` enables SwiftUI-style implicit L1 animation on `h`. On commit, `ChannelBank` compares the previous and current committed snapshots for every node emitting an `AnimNode` keyed by `Anim.Key` (or `h.Key()`). Any changed property selected in `Anim.Props` spawns or retargets a pointer-free `propLease` (preserving live velocity) and frees it immediately on settle (`0` idle channels).

### `ui.Anim` Fields

::param-field
+++
name = "Spring"
type = "ui.SpringSpec"
lang = "go"
default = "SpringSpec{Stiffness: 320, Damping: 32, Mass: 1}"
+++
Spring used when `Transition == nil`. Automatically applies `.ForDIP()` on DIP-space properties (`AnimPos`, `AnimSize`, `AnimTranslate`, `AnimRadius`) when `SettleEps <= 0`. Set `Instant: true` to snap while still updating committed snapshots.
::

::param-field
+++
name = "Transition"
type = "*ui.TransitionSpec"
lang = "go"
+++
Optional timed transition overriding `Spring`. A non-nil transition with `Duration <= 0` (when `!Instant`) defaults to `motion.DefaultTransitionSpec()` (`180ms`, `EaseStandard()`). Note: L1 `AnimNode` stores a pointer-free `AnimTransitionSpec` (`Duration`, `Delay`, `Bezier`, `Instant`, `NoProportionalReverse`; custom `Curve` closures are not carried on `Anim.Transition`).
::

::param-field
+++
name = "Key"
type = "uint64"
lang = "go"
default = "uint64(h.Key())"
+++
Stable animation/FLIP identity. When `0`, inherits `h`'s enclosing `ui.Key`; if both are `0`, `Node.Animate` is a no-op.
::

::param-field
+++
name = "Props"
type = "ui.AnimProp"
lang = "go"
default = "0 (ui.AnimVisual)"
+++
Explicit `uint16` bitmask selecting which properties animate implicitly. Zero defaults to `ui.AnimVisual` (visual and transform properties — **does NOT include FLIP `AnimPos` or `AnimSize`**). Pass an explicit mask such as `ui.AnimBg | ui.AnimBorder` to avoid hijacking scroll-linked transforms, or add `ui.AnimPos` / `ui.AnimSize` to opt into 2D FLIP.
::

### `ui.AnimProp` Bitmask Constants

`ui.Anim` uses the `Props` bitmask exclusively (there are no `Layout` or `Size` boolean fields).

| Constant | Bit / Composition | Animated Target(s) |
| :--- | :--- | :--- |
| `ui.AnimPos` | `1 << 0` | 2D FLIP layout position (`RelRect.X`, `RelRect.Y`) → `TransformSlot` (triggers when `|Δ| > 0.5` DIP under the same `ParentKey`). |
| `ui.AnimSize` | `1 << 1` | 2D FLIP layout size (`RelRect.W`, `RelRect.H`) → `BgItemSlot`, `BorderItemSlot`, `ClipSlot` (visual bounds/clip interpolation; triggers when `|Δ| > 0.5` DIP). |
| `ui.AnimBg` | `1 << 2` | Background fill RGBA (Oklab interpolation). |
| `ui.AnimFg` | `1 << 3` | Text glyph or `ui.SVG` foreground RGBA (Oklab interpolation). |
| `ui.AnimBorder` | `1 << 4` | Border stroke RGBA (Oklab interpolation). |
| `ui.AnimOpacity` | `1 << 5` | Layer opacity (`LayerOpSlot`). |
| `ui.AnimRadius` | `1 << 6` | Uniform corner radius (`BgItemSlot`, `BorderItemSlot`, `ClipSlot`). |
| `ui.AnimTranslate` | `AnimFlagTX \| AnimFlagTY` | Local `TranslateX` and `TranslateY` in DIPs. |
| `ui.AnimScale` | `AnimFlagSX \| AnimFlagSY` | Local `ScaleX` and `ScaleY` around `TransformOrigin`. |
| `ui.AnimRotate` | `1 << 11` | Local 2D `Rotate` in radians around `TransformOrigin`. |
| `ui.AnimColors` | `AnimBg \| AnimFg \| AnimBorder` | Shorthand for all Oklab color properties. |
| `ui.AnimTransform` | `AnimTranslate \| AnimScale \| AnimRotate` | Shorthand for all explicit local transform properties. |
| `ui.AnimVisual` | `AnimColors \| AnimOpacity \| AnimRadius \| AnimTransform` | **Default when `Anim.Props == 0`**. All visual & transform properties, excluding FLIP. |
| `ui.AnimAll` | `AnimPos \| AnimSize \| AnimVisual` | All FLIP layout + visual + transform properties. |

### L1 Precedence, FLIP and Resize Mechanics (`ui/emit_node.go`, `internal/rt/channel_anim.go`)

1. **Explicit `.Bind()` / `ui.Mix` precedence:** If a node binds an explicit channel (e.g. `h.Bind().TranslateY(scrollCh)` or `.Bg(ui.Mix(...))`), `emit_node.go` strips that specific flag from `AnimNode.Flags` automatically. Explicit bindings always own their property while remaining `Props` flags still animate implicitly.
2. **Parent-relative FLIP (`AnimPos` / `AnimSize`):** FLIP diffs `RelRect` only when `curr.parentKey == prev.parentKey` and `|prev - curr| > 0.5` DIP, spawning up to 4 pointer-free leases (`PosX`, `PosY`, `SizeW`, `SizeH`) from `delta = prev - curr` toward `0`. Mid-flight layout shifts add the new delta via `SpringState.OffsetValue(delta)` so live velocity is preserved.
3. **Window resize cancels active FLIPs:** When the surface resizes (`beginAnimInstallLocked(resized == true)`), active FLIP leases (`AnimPos`/`AnimSize`) are discarded so nodes snap immediately to resized viewport edges, while non-FLIP visual leases continue uninterrupted.
4. **Scroll isolation:** Because FLIP tracks parent-relative layout rects and `Node.Scroll` translates via L1 transforms, scrolling never triggers false FLIPs.

---

## Hard Invariants and Anti-Patterns

- **Always provide a stable key for `Node.Animate`:** Without `ui.Key(c, item.ID, ...)` or `Anim.Key`, `Node.Animate` is a no-op. Never key lists by slice index — reorders will FLIP the wrong items.
- **Pair `ui.AnimSize` with `.Clip(ui.ClipRect)` or `.Clip(ui.ClipRounded)`:** `AnimSize` interpolates background, border, and clip bounds in L1 without re-wrapping text each frame; without `.Clip(...)`, children overflow during expansion/collapse.
- **Cross-parent reparenting does not FLIP:** Keep animated siblings under the same parent (`Row`, `Col`, `Wrap`, `Grid`, or a shared `ZStack`).
- **`Presence` exiting siblings still occupy flow:** While an item in a `Row`/`Col` is exiting (`ps.Exiting`), it occupies layout space until exit settles. If siblings should FLIP immediately, position exiting items `.Absolute()` or remove them from flow once hidden.
- **Always assign `ui.PresenceVisual` return values:** `ui.PresenceVisual{}.Opacity(0).Scale(0.96)` returns a new value on every call.
- **Filter `Anim.Props` intentionally:** When a node also uses explicit scroll transforms or only needs color transitions, set `Props: ui.AnimColors` or `Props: ui.AnimBg | ui.AnimBorder` rather than `ui.AnimAll`.

## Probes and Verification

- **Live inspection:** Use `go tool etch ctl motion pause` + `go tool etch ctl motion step 16ms` to freeze and step mid-flight `Presence` exits or FLIP moves, and `go tool etch ctl --json motion status` to verify `active_tracks == 0` after settle ([`/reference/tooling/ctl`](/reference/tooling/ctl)).
- **Headless tests:** In `ekesti.dev/etch/ui/uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)), verify that exiting `ui.Presence` subtrees stay mounted at `tv.StepFrame(16*time.Millisecond)` and unmount cleanly (`FindByTestID` returns `false`, `IdleStatus().ActiveChannels == 0`) after `tv.Settle(120)`.
