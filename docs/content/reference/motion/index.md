+++
title = "Motion and Scrolling Reference"
nav_title = "Motion"
description = "L1 vs L2 motion tier chooser, ChannelBank slot capacities, frame dt clamping, ReduceMotion contract, and verification probes."
collapsed = true
+++

# Motion and Scrolling Reference

`ekesti.dev/etch/motion` :badge[L1]{variant="tip"} · `ekesti.dev/etch/ui` :badge[L2]{variant="info"} · :badge[CGO_ENABLED=0]{variant="accent"} · :badge[Zero L2 Rebuilds]{variant="tip"}

Etch splits motion cleanly across two tiers: **L1 `ChannelBank`** steps springs, transitions, tweens, scroll physics, sticky clamping, implicit property animations, FLIP layout shifts, and interactive hover/press/focus leases at display refresh rate (60–144+ Hz) with **zero L2 UI rebuilds and zero GC scan work**, while **L2 `ui`** allocates persistent channel handles once during build and bridges back only when Go-side layout reflow, formatted text, or procedural `Canvas.Draw` requires a scalar value.

Conceptual walkthroughs: [Motion and L1 ChannelBank](/guides/motion/motion), [Presence and FLIP](/guides/motion/presence-and-flip), [Scroll, Sticky, and Pan](/guides/motion/scroll-and-pan).

## Reference Pages

:::cards{cols=2}
::card{title="Specs, Channels, Bindings & Interactive" href="/reference/motion/specs-and-channels" badge="motion · ui" description="Full ekesti.dev/etch/motion package (Spring/Transition/Tween/Scroll specs & steppers), ui.Channel, ChanExpr math, Node.Bind(), OnSettle, Interactive, Visual, ui.Mix, and Channel.Observe."}
::
::card{title="Presence & Implicit Animation (FLIP)" href="/reference/motion/presence-and-flip" badge="ui.Presence · ui.Anim" description="Mount/unmount lifecycles with ui.Presence (PresenceSpec, PresenceVisual, KeepMounted) and SwiftUI-style implicit property & 2D FLIP animation via Node.Animate and AnimProp bitmasks."}
::
::card{title="Scroll, Sticky & Pan" href="/reference/motion/scroll-and-pan" badge="Scroll · Sticky · Pan" description="GPU-bound Node.Scroll, ScrollOpts, goroutine-safe *ui.ScrollState, Ref.ScrollIntoView, Node.Sticky, Node.OnPan, the 1e6 scrollport invariant, and L1 trackpad dominant-axis routing."}
::
:::

## L1 vs L2 Motion Tier Chooser

```lineform
@title "L1 vs L2 Motion Tier Chooser"

col gap=1.8 align=center {
  q: diamond "Needs Go layout,\ntext, or Draw?" accent detail="Does each animation frame require Go-side Flexbox reflow, formatted text, or Canvas.Draw?"
  row gap=2.4 align=start {
    l1: group "L1 ChannelBank (Default)" badge="0 L2 REBUILDS" {
      col gap=1.2 align=stretch {
        inter: box "Interactive / Animate" accent sub="0 idle slots · FLIP" detail="Node.Interactive (Hover/Press/Focus) and Node.Animate (AnimProp bitmask + 2D FLIP)"
        chan: box "Channel + Bind / Mix" sub="Spring · Transition · Tween" detail="ui.Spring, ui.Transition, ui.Tween + ChanExpr -> Node.Bind(), ui.Mix, Shader UniformChannels"
        life: box "Presence · Scroll · Sticky" sub="Settle-only L2 wake" detail="ui.Presence unmounts on OnSettle; Node.Scroll & Node.Sticky patch L0 transforms directly"
      }
    }
    l2: group "L2 Leaf Bridge (Opt-In)" badge="TINY SCOPE ONLY" border=dashed {
      col gap=1.2 align=stretch {
        obs_txt: box "control.ObservedText" sub="1-node formatted text" detail="Wraps Channel.Observe(c) in a 1-node ui.Scope for live counters and percentages"
        obs_leaf: box "Channel.Observe(c)" sub="<= 20-node leaf Scope" detail="Use only for layout height folds or Canvas.Draw; isolate inner subtree with ui.Memo"
        guard: chip "l2_anim_heavy_scope" color=yellow detail="DevWarning if root > 20 nodes or child > 32 nodes / > 500us for >= 3 animated frames"
      }
    }
  }
  gpu: box "L0 GPU Scene Patch" fill=solid sub="In-place pool patch · DirtyGrid" detail="Updates Transform2D, LayerOp opacity, Item color/size/radius, and Shader uniforms in place"
}

q#w -> l1.inter#n "No · visuals" style=signal
q#e -> l2.obs_txt#n "Yes · leaf only"
l1.inter -> l1.chan -> l1.life
l1.life#s -> gpu#w "0 L2 cost" style=signal
l2.obs_txt -> l2.obs_leaf
l2.obs_leaf --> l2.guard "heavy scope"
l2.obs_leaf#s -> gpu#e "leaf rebuild"
```

## Decision Matrix

| Motion Need | Canonical API | L2 Rebuilds | Idle Slot Cost | Sharp Corner / Rule |
| :--- | :--- | :---: | :---: | :--- |
| Hover, press, or keyboard focus ring | `Node.Interactive(ui.Interactive{...})` | **0** | **0** | Never emulate visual-only hover with `ui.State[bool]` + `OnHover`. |
| Implicit property diffing or 2D FLIP | `Node.Animate(ui.Anim{Props: ...})` | **0** | **0** | Zero `Props` defaults to `ui.AnimVisual` (excludes FLIP — add `ui.AnimPos` / `ui.AnimSize` explicitly). |
| Mount / unmount enter & exit | `ui.Presence(c, visible, spec, fn)` | **On settle only** | **0 (hidden)** | `PresenceVisual` is an immutable value; always assign returns. Set `KeepMounted: true` + `.Collapsed()` to preserve state. |
| Synchronized multi-node curves, color blends, shader uniforms | `ui.Spring` / `ui.Transition` / `ui.Tween` + `ChanExpr` + `Node.Bind()` / `ui.Mix` / `ShaderOpts.UniformChannels` | **0** | 1 slot / track | `Bind().Width` / `Height` are **visual-only** (bg/border/clip only — no layout or hit-test change). |
| Inertial scroll, rubber-band, snap points | `Node.Scroll(ui.ScrollOpts{...})` + `*ui.ScrollState` | **0** (virtualized `For` refills on >25% overscan) | 1–2 scroll slots | Always bound the scroll axis; never place `Fill`, `Pct`, or `Spacer` on the scroll axis (`1e6` DIP trap). |
| Pinned section header / frozen column | `Node.Sticky(ui.StickyTop(0))` | **0** | **0** | Set opaque `.Bg(...)` and positive `.ZOrder(10)`; stops at `Node.Portal`. |
| Drag-to-pan canvas, custom scrubber | `Node.OnPan(ui.PanOpts{...})` | On pointer move | **0** | Set `Slop: -1` for immediate start; pair with L1 `ui.Spring` for release glide. |
| Live formatted text driven by an L1 `Channel` | `control.ObservedText` ([`/reference/kit/control`](/reference/kit/control)) | **1-node leaf** | 0 extra | Prefer over `ui.Textf` + `ch.Observe(c)` in a larger scope. |
| Layout height fold or procedural `Canvas.Draw` | `ch.Observe(c)` in a `<= 20`-node `ui.Scope` + `ui.Memo` inner body | **Leaf scope** | 0 extra | For collapsible panels, use `kit/control` `Disclosure` / `Accordion` `Fold: true`. |
| Discrete application / widget state | `ui.State[T]` ([`/reference/core/roots-scopes-and-state`](/reference/core/roots-scopes-and-state)) | Subscribed scopes | **0** | Never drive 120 Hz animations with `State.Set` (`frequent_root_rebuild`). |

## Slot Capacities and Pool Limits

Every `ChannelBank` slot (`internal/rt/channel.go`) is 100% Go-pointer-free so active animations trigger zero GC scan work (`motion.ScrollState` lives in a separate pooled slice referenced by index because it holds `SnapPoints []float32`).

| Pool / Limit | Hard Cap | Storage & Reclamation | Source |
| :--- | :--- | :--- | :--- |
| `ChannelBank` slots (`rt.ChannelID`) | **1,048,575** live channels / surface (`20-bit` slot `1..0xFFFFF`, `12-bit` gen `0..4095`) | Flat pointer-free `slots []channelSlot` with LIFO free-list recycling on release (scope unmount, `ScrollState.Dispose`, `Presence` unmount). | `internal/rt/snapshot.go` |
| Reactive `ui.Color` expressions (`ui.Mix`) | **1,048,575** unique live expressions / `*ui.Root` (`20-bit` slot + `8-bit` gen in `Color.meta[27:0]`) | Root-wide **deduplicated** generational pool keyed by `(kind, space, ch, base, mix)`; automatically swept when backing channels release. | `ui/view.go` |
| Reactive `ui.Channel` expressions (`ChanExpr`) | Bounded by `ChannelBank` (**1,048,575** slots) | Dynamically grown `floatChanExprs` indexed directly by persistent `rt.ChannelID.Slot()`. | `ui/view.go` |
| `ChanExpr` upstream activity cycle guard | **64** upstream `ChanExpr` nodes | Fixed stack `[64]uint32` visited set in `isExprActiveLocked`. | `internal/rt/channel.go` |
| Simultaneous hovered ancestor chain | **8** ancestors (`maxHoverChain = 8`) | Fixed `[8]uint64` array fed into `InteractiveState.HoveredChain`. | `internal/rt/channel_interactive.go` |
| `Node.Interactive` & `Node.Animate` leases | Dynamic (**0 idle slots**) | Leased transiently on state/property change and compacted immediately to 0 slots on settle. | `internal/rt/channel_interactive.go`, `channel_anim.go` |

::callout
+++
type = "note"
title = "Legacy 511 / 1,023 per-scope expression caps were lifted"
+++
Pre-1.0 builds enforced per-scope scratch caps of **511 reactive color expressions** and **1,023 reactive channel expressions**, silently degrading excess expressions in a single flat `Scope` to static values. In Etch 1.0, both pools were promoted to root-wide 20-bit generational pools (`1,048,575` slots) with automatic deduplication and sweeping. Still use `Node.Interactive`, `Node.Animate`, and virtualized `ui.For` / `ui.ForN` for large lists so idle rows hold **0** persistent channels.
::

## Frame `dt` Clamping and Dual-Clock Stepping

1. **Live `dt` clamp (`[1ms, 33ms]`):** In `ui/view.go`, when `Surface.MotionActive()` is true, each live frame computes `dt = min(max(now - prev, 1ms), 33ms)`. When idle or on the first frame, `dt` uses `Surface.RefreshPeriod()` (fallback `8333µs`, ~120 Hz). Clamping prevents OS stalls or debugger pauses from destabilizing RK4 spring integrators.
2. **Dual-clock `StepAllWithClock(dt, wallDT, reducedMotion)`:** Continuous interpolation (RK4 springs, cubic-bezier transitions, scroll smoothing) steps by clamped `dt`, while **sparse-scheduled holds** (`TransitionSpec.Delay`, `TweenSpec.Delay`, `CurveStep` 2-state plateaus, and `EffectiveFPS()`-capped ambient tweens) advance by unclamped `wallDT` so waking from sleep preserves exact wall-clock cadence.
3. **Idle-to-active wakeup deferral:** Channels armed while the surface was idle defer their initial `dt` on the wakeup frame so cold-start latency does not eat the first frame of motion.
4. **Sparse wake timer (0 VSync wakeups when idle):** When only delayed transitions, `CurveStep` tweens, or `CadenceAmbient` / `MaxFPS` tweens are active, `Surface` stops display-rate VSync pacing and arms a single one-shot timer for `ChannelBank.NextWake()` (floored at `1ms`). When all channels settle, wakeups drop to **0/sec**.

## `ReduceMotion` Contract

| Layer / Surface | Exact Behavior When `ReduceMotion == true` |
| :--- | :--- |
| `motion.SpringState` | Snaps immediately: `value = target, velocity = 0, active = false`. |
| `motion.TransitionState` | Snaps immediately: `value = target, active = false`. |
| `motion.TweenState` | Snaps immediately and stops (`active = false`): sets `value = from` for **infinite repeats (`Repeat < 0`)** so ambient pulses freeze at rest, or `value = to` for finite tweens (`Repeat >= 0`). |
| `motion.ScrollState` | Snaps immediately to clamped `target` (`[MinOffset, MaxOffset]`), clearing wheel smoothing and bounce velocity. |
| `Node.Interactive` / `Node.Animate` / `ui.Presence` | Leases snap directly to target in 1 step and free immediately; `Presence` unmounts on the next settle flush without playing exit frames. |
| L2 reactive check | Read `c.Env().Preferences.ReduceMotion` during build (subscribes the enclosing `Scope`/`Memo`) to disable decorative loops or custom caret blinkers. |
| Root, test & live overrides | `ui.RootOpts.ReducedMotion`, `uitest.TestRootOpts.ReducedMotion`, `tv.OverrideEnv(uitest.EnvOverride{ReduceMotion: &b})`, and `go tool etch ctl motion reduced true|false`. |

## Hard Invariants and Anti-Patterns

- **`l2_anim_heavy_scope` DevWarning (`ui/dev_diag.go`):** Calling `Channel.Observe(c)` inside a large scope triggers a runtime warning in dev and `uitest` builds:
  - **Root scope (`scope#1`) with `> 20` nodes:** warns on the **1st** animated frame.
  - **Child scope with `> 32` nodes** OR **`> 20` nodes taking `> 500µs`:** warns after **`>= 3` consecutive animated frames** (within a `250ms` max inter-frame gap).
  - **Tiny leaf scopes (`<= 20` nodes):** explicitly supported and **never** warn.
- **`frequent_root_rebuild` DevWarning (`ui/dev_diag.go`):** Mutating `ui.State` or calling `win.Update` at animation rate triggers this warning if root scope (`> 32` nodes) rebuilds `>= 10` times within `250ms` without input or resize.
- **Dynamic scale glyph fidelity (`ui/emit_node.go`):** Bounded downscales and subtle scales (`0 <= scale <= 1.5`) stay on crisp native OS font-smoothed bitmaps (`KindGlyphRun`); only rotation, negative scale, unbounded scale expressions, or magnification `> 1.5x` promote descendants to Slug vector curves. Pair scaling complex static cards with `Node.Cache(ui.CacheScaled)` ([`/reference/graphics/external-textures-and-backends`](/reference/graphics/external-textures-and-backends)) to keep bitmap glyphs within `[0.5x, 2.0x]`.
- **Wall clocks vs frame counts:** Never derive elapsed wall time by summing animation frames; `dt` is clamped to `[1ms, 33ms]`. Read `c.Now()` for monotonic timestamps.
- **Pixel springs need `.ForDIP()`:** Always call `.ForDIP()` on DIP-coordinate `SpringSpec` values; unit `[0..1]` tolerances (`SettleEps: 0.0005`) waste tail frames on `0..400` DIP moves.
- **Pace infinite tweens:** Set `Cadence: motion.CadenceAmbient` (30 Hz) or explicit `MaxFPS` (or `CurveKind: motion.CurveStep` for discrete blinks) on infinite tweens so idle windows do not pin the GPU at 120+ Hz.

## Debugging, `etch ctl` and `uitest` Probes

### Live Motion Clock (`go tool etch ctl motion`)

Verified against `internal/rt/dev_ctl_handlers.go` (full CLI reference at [`/reference/tooling/ctl`](/reference/tooling/ctl)):

```sh [ctl_motion.sh]
go tool etch ctl --json motion status       # or `motion get`: paused, time_scale, reduced_motion, motion_active, active_tracks, hover_leases, tracks
go tool etch ctl motion pause               # freeze L1 motion clock (dt = 0)
go tool etch ctl motion step 16ms           # step paused clock by duration (default 16.67ms)
go tool etch ctl motion resume              # alias: `play`
go tool etch ctl motion scale 0.25          # slow-motion / fast-forward factor (> 0)
go tool etch ctl motion reduced true        # aliases: reduce_motion, reduce-motion, reduced-motion
go tool etch ctl motion reset               # restore paused=false, scale=1.0
```

### Headless Deterministic Clock (`ekesti.dev/etch/ui/uitest`)

Virtual clock starts at `0` with zero wall-clock nondeterminism (full reference at [`/reference/tooling/uitest`](/reference/tooling/uitest)):

```go [motion_probe_test.go]
tv.StepFrame(0)                     // initial commit
tv.ClickTestID(t, "toggle")
tv.StepFrame(16 * time.Millisecond) // inspect mid-flight L1 state

frames := tv.Settle(120)            // step until idle (capped at 120 frames)
st := tv.IdleStatus()
if !st.Idle || st.ActiveChannels != 0 || st.ActiveInteractiveLeases != 0 {
	t.Fatalf("not settled after %d frames: %+v", frames, st)
}
tv.AssertNoDevWarnings(t)           // fails on l2_anim_heavy_scope / frequent_root_rebuild
```
