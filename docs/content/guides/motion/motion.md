+++
title = "Motion and L1 ChannelBank"
nav_title = "Springs and Motion"
description = "Mental models and recipes for display-refresh implicit animations, unified interactive states, RK4 springs, transitions, ambient tweens, derived expressions, ReduceMotion, and clock testing."
+++

# Motion and L1 ChannelBank

Implicit property animations (`Node.Animate`), unified hover/press/focus states (`Node.Interactive`), springs, transitions, tweens, scroll offsets, and derived math expressions execute inside `ChannelBank` :badge[L1]{variant="tip"} at display refresh rate with **zero L2 rebuilds** and zero GC write barriers.

For the complete `ekesti.dev/etch/motion` API, all `SpringSpec`/`TransitionSpec`/`TweenSpec` fields, `NodeBindings` methods, and slot limits, see the [Motion Reference](/reference/motion) and [Specs and Channels Reference](/reference/motion/specs-and-channels).

## Compositor Stepping and Channel Flow

The core mental model is **declare once in L2, step every frame in L1**. During a build pass, L2 allocates persistent generation-checked channel IDs (or emits declarative `AnimNode` / `Interactive` metadata) and writes compact bind records into `SceneMeta`. On every VSync tick while motion is active, L1 steps only live slots, evaluates the topologically sorted `ChanExpr` graph, patches `Transform2D`, `LayerOps.Opacity`, `Item` colors/radii/sizes, and shader uniforms in place, and marks only projected bounding rects dirty in `DirtyGrid`. L2 sleeps until a channel fires `ui.OnSettle` or a user interaction triggers a real state change.

```lineform inspector
@title "Compositor Stepping & Channel Flow (Zero L2 Runs While Active)"
@port_labels

col gap=1.7 align=center {
  l2: box "L2 ui Scope (Build Once)" sub="Allocates ChannelIDs & writes SceneMeta binds" size=[25.0, 3.4] fill=solid ports=[
    { id="bind", side=s, label="bind ID", along=0.35 },
    { id="settle", side=w, label="OnSettle", along=0.5 }
  ] detail="Runs once on state change; sleeps while L1 channels animate at 60–144+ Hz"
  row gap=2.4 align=center {
    cb: group "L1 ChannelBank (60–144+ Hz VSync)" badge="POINTER-FREE" padding=0.8 {
      col gap=1.0 align=stretch {
        step: box "Active Steppers" sub="RK4 · Transition · Tween" accent detail="Steps only active slots with dual dt / wallDT clocks"
        expr: box "ChanExpr DAG" sub="Lerp · Clamp · Oklab Mix" color=cyan detail="Topologically sorted expression graph evaluated in place"
        lease: box "Transient Leases" sub="Interactive & Anim (0 idle)" fill=dots color=blue detail="Leased on state/property change and freed automatically on settle"
      }
    }
    l0g: group "L0 Render Pipeline" badge="DIRTY RECTS" padding=0.8 {
      col gap=1.2 align=stretch {
        patch: box "In-Place Scene Patch" sub="Transform · Color · Opacity" size=[14.2, 4.4] accent ports=[
          { id="expr", side=w, label="expr", along=0.32 },
          { id="lease", side=w, label="lease", along=0.68 }
        ] detail="Mutates GPU scene pools in place and marks DirtyGrid rects"
        l0: box "L0 GPU Submit" sub="Metal · Vulkan · D3D12 · SW" fill=solid color=green detail="Submits only dirty bounding rects to the active backend"
      }
    }
  }
}

l2.bind -> cb.step#n color=blue style=signal
cb.step#s -> cb.expr#n color=cyan
cb.expr#e -> l0g.patch.expr style=signal color=cyan
cb.lease#e --> l0g.patch.lease style=dashed color=blue
l0g.patch#s -> l0g.l0#n style=signal color=green
cb.step#w --> l2.settle "once" curve=smooth color=yellow

@step "1. Build Once in L2" focus=[l2, cb.step] wires=[l2.bind->cb.step] caption="L2 allocates generation-checked ChannelIDs and writes compact SceneMeta binds once per state change."
@step "2. 120 Hz L1 Patch & OnSettle" focus=[cb.step, cb.expr, cb.lease, l0g.patch, l0g.l0, l2] wires=[cb.step->cb.expr, cb.expr->l0g.patch.expr, cb.lease->l0g.patch.lease, l0g.patch->l0g.l0, cb.step->l2.settle] caption="L1 steps live tracks, patches GPU pools in place on DirtyGrid rects, and wakes L2 once via OnSettle."
```

## Track Cadence and Sparse Wake Scheduling

Not every animation needs 120–144 Hz VSync ticks. `ChannelBank` inspects `NextWake()` across active tracks so idle or ambient motion never wastes battery:

- **Springs** step at native display refresh until position and velocity drop inside `SettleEps` / `VelocityEps`, then drop to **0 CPU and 0 GPU wakeups**.
- **Transitions** sleep through `Delay` using a one-shot wake timer, interpolate at display refresh, and apply **proportional reverse scaling** when interrupted mid-flight (reversing from 45% takes 45% of `Duration`).
- **Ambient tweens** (`Cadence: motion.CadenceAmbient`, i.e., `motion.AmbientFPS = 30` Hz, or explicit `MaxFPS`) and discrete **step tweens** (`CurveKind: motion.CurveStep`) park VSync and wake on a single sparse timer so pulsing indicators and blinking carets stay power-efficient.
- **Interactive leases** (`Node.Interactive`) allocate **0 slots** at rest, spin up only while hovering/pressing/focusing or settling back, and free immediately upon reaching `0`.

```lineform inspector
@title "Track Cadence & Sparse Wake Timeline (0–400 ms)"

@style ambient {
  fill=dots
  color=cyan
}

lanes gap=1.5 size=[36, 0] ticks=["0 ms", "100 ms", "200 ms", "300 ms", "400 ms"] {
  phase "Active Motion" from=0 to=230 color=blue
  phase "Settled / Sparse Wake" from=230 to=400 color=green

  spr: lane "Spring (120 Hz)" {
    sp: bar "RK4 step → settle" from=0 to=180 accent detail="Adaptive RK4 spring settles cleanly at SettleEps / VelocityEps"
    sp_idle: region "idle (0 wakeups)" from=180 to=400 color=green detail="Zero CPU and zero GPU wakeups once settled"
  }
  tr: lane "Transition" {
    tr1: bar "0 → 0.45" from=0 to=90 color=blue detail="Interrupted mid-flight at 90 ms"
    tr2: bar "0.45 → 0 (rev)" from=90 to=180 fill=hatch color=yellow detail="Proportional reverse duration (45% of Duration)"
  }
  tw: lane "Tween (30 Hz)" {
    tw1: bar "30 Hz" from=0 to=95 use=ambient detail="motion.CadenceAmbient (AmbientFPS = 30 Hz) sparse wake"
    tw2: bar "30 Hz" from=100 to=195 use=ambient
    tw3: bar "30 Hz" from=200 to=295 use=ambient
    tw4: bar "30 Hz" from=300 to=400 use=ambient
  }
  hv: lane "Interactive" {
    hv_off: region "0 slots" from=0 to=80 detail="No channel allocated at rest"
    hv_on: bar "leased (enter → leave)" from=80 to=230 accent detail="Transient Hover/Press/Focus lease active"
    hv_free: region "freed (0 slots)" from=230 to=400 color=green detail="Automatically compacted to 0 slots on settle"
  }
}

@step "1. RK4 Settle & Proportional Reverse" focus=[spr.sp, spr.sp_idle, tr.tr1, tr.tr2] caption="Springs settle to 0 wakeups at SettleEps/VelocityEps; interrupted transitions scale reverse duration proportionally."
@step "2. 30 Hz Ambient Sparse Wake" focus=[tw.tw1, tw.tw2, tw.tw3, tw.tw4] caption="motion.CadenceAmbient (AmbientFPS = 30 Hz) and CurveStep park VSync between ticks to save battery."
@step "3. Zero-Idle Interactive Lease" focus=[hv.hv_off, hv.hv_on, hv.hv_free] caption="Node.Interactive allocates 0 slots at rest, leases a spring during hover/press/focus, and frees on settle."
```

## Choosing Springs, Transitions, and Tweens

### Springs and RK4 Retarget Feel

Use **`ui.Spring`** (backed by `motion.SpringSpec`) whenever motion responds to user gestures or frequent state flips. Etch integrates springs with adaptive-substepped 4th-order Runge-Kutta (RK4, capped at `1/240s` substeps) and exposes four tuned presets across both `motion.*` and `ui.*`:

- **`ui.SpringSnappy()`** (`420 / 36 / 1`, `RetargetLateTurn` at `0.65`) — crisp micro-interactions, switches, hovers, and indicators.
- **`ui.SpringGentle()`** (`220 / 28 / 1`, `RetargetPreserveVelocity`) — drawers, panels, and soft return glides.
- **`ui.SpringBouncy()`** (`340 / 18 / 1`, `RetargetPreserveVelocity`) — playful underdamped overshoot.
- **`ui.SpringCritical()`** (`400 / 40 / 1`, `RetargetPreserveVelocity`) — fastest critically damped approach with zero overshoot.

::callout{type="tip" title="Always call .ForDIP() on pixel/DIP springs"}
Default spring tolerances (`SettleEps: 0.0005` / `0.001`) assume normalized `[0..1]` channels. For translations, offsets, or pixel sizes, chain **`.ForDIP()`** (`SettleEps: 0.25` DIP, `VelocityEps: 1.0` DIP/s) so springs settle cleanly without burning imperceptible sub-pixel tail frames.
::

When a user interrupts a spring mid-flight, `RetargetMode` decides how live momentum behaves:

| `RetargetMode` | Behavior on Mid-Flight Reversal | Preset Default / Best For |
| :--- | :--- | :--- |
| **`RetargetPreserveVelocity`** | Keeps live velocity `v` so the spring carves a smooth, organic arc toward the new target. | Default for `SpringGentle`, `SpringBouncy`, and `SpringCritical` — drawers, panels, and gesture releases. |
| **`RetargetLateTurn`** | Resets `v = InitialVelocity` when `|newSpan / prevSpan| >= LateTurnRatio` (default `0.65`), canceling laggy overshoot on deep reversals. | Used by `SpringSnappy` — crisp switches, hovers, and micro-interactions. |
| **`RetargetResetVelocity`** | Always zeroes incoming momentum on every target change for an immediate mechanical turn. | Tight mechanical controls where momentum carry-over is undesirable. |

### Transitions and Ambient Tweens

- **Timed transitions (`ui.Transition` / `motion.TransitionSpec`):** Best when choreography needs an exact `Duration` and `Delay` (`ui.TransitionDefault()` = `180ms` + `motion.EaseStandard()`, plus `EaseInOut()` and `EaseOutCubic()`). Mid-flight reversals automatically scale duration proportionally so rapid hover/disclosure toggles never feel sluggish.
- **Looped and ambient tweens (`ui.Tween` / `motion.TweenSpec`):** Best for repeating pulses (`CurveKind: motion.CurveCosine`, `Repeat: -1`, `Cadence: motion.CadenceAmbient` at 30 Hz), ping-pong shimmers (`Reverse: true`), or discrete blinking cursors (`CurveKind: motion.CurveStep`, 0 VSync wakeups between flips). Changing `resetKey` restarts from `from`.

See [Specs and Channels Reference](/reference/motion/specs-and-channels) for all fields and standalone `motion.*State` stepper methods.

## Implicit Animation and Unified Interactive States

Before reaching for manual channels, check whether one of Etch's two **zero-idle-slot** declarative modifiers already covers your use case:

1. **`Node.Interactive(ui.Interactive{...})`** — handles `Hover`, `Press`, and keyboard/a11y `Focus` (`FocusVisible`) across `Bg`, `Fg`, `Border`, `Opacity`, `Scale`, and `Translate` with **0 idle channels** and **0 L2 rebuilds** (applying deterministic precedence: `Focus > Press > Hover` for borders so keyboard focus rings remain visible over hover/press tweaks, and `Press > Hover > Focus` for fills and transforms; chain `.HoverOut(...)` for asymmetric return springs).
2. **`Node.Animate(ui.Anim{...})`** — diffs committed properties selected by `Anim.Props` (default `ui.AnimVisual`; opt into 2D FLIP with `ui.AnimPos` / `ui.AnimSize`) across commits with **0 idle channels**. See [Presence and FLIP](./presence-and-flip.md).

```go [interactive_button.go]
ui.Row(c).
	PadXY(12, 8).
	Radius(6).
	Bg(ui.Hex(0x1E293B)).
	Border(ui.Stroke(1, ui.Hex(0x334155))).
	TransformOrigin(0.5, 0.5).
	Interactive(ui.Interactive{
		Hover: ui.Visual{}.
			Bg(ui.Hex(0x334155)).
			Border(ui.Stroke(1, ui.Hex(0x60A5FA))).
			HoverOut(ui.SpringGentle()),
		Press: ui.Visual{}.
			Bg(ui.Hex(0x1D4ED8)).
			Scale(0.97),
		Focus: ui.Visual{}.
			Border(ui.Stroke(2, ui.Hex(0x93C5FD))),
		Spring: ui.SpringSnappy(),
	}).
	Body(func() {
		ui.Text(c, "Save", ui.TextStyle{Size: 13}).Fg(ui.Hex(0xF8FAFC))
	})
```

For implicit transitions driven by Go state (such as selection cards or reordered rows), attach `.Animate(...)` on a keyed node with an explicit `Props` bitmask:

```go [implicit_animate.go]
bg := ui.Hex(0x1E293B)
scale := float32(1.0)
if selected {
	bg = ui.Hex(0x2563EB)
	scale = 1.03
}
ui.Key(c, item.ID, func() {
	ui.Row(c).
		PadXY(14, 8).
		Radius(8).
		Bg(bg).
		TransformOrigin(0.5, 0.5).
		Scale(scale).
		Animate(ui.Anim{Spring: ui.SpringSnappy(), Props: ui.AnimVisual | ui.AnimPos}).
		Body(func() {
			ui.Text(c, item.Label, ui.TextStyle{Size: 13})
		})
})
```

## Derived Expressions, `Node.Bind()`, and the Leaf `Observe` Boundary

When multiple nodes share one driver — or when scroll progress drives a header shadow, color blend, and custom shader uniform simultaneously — create a `ui.Channel` (`ui.Spring`, `ui.Transition`, `ui.Tween`, `ScrollState.OffsetY(c)`, `PresenceState.Progress`), derive pure L1 expressions (`ui.Lerp`, `Clamp`, `Smoothstep`, `Add`, `Mul`, `Div`, `Recip`, `Remap`, and Oklab `ui.Mix`), and bind them directly via `Node.Bind()`:

- **Bind everything visual in L1:** `h.Bind()` chains `Opacity`, `Radius`, `BorderWidth`, `BorderOpacity`, `ShadowOpacity`, `TranslateX`/`Y`, `Scale`/`ScaleX`/`ScaleY`, `Rotate`, and visual-only `Width`/`Height`, then mounts children directly with `.Body(...)` (or resumes `Node` modifiers via `.Node()`). Use `ui.Mix` inside `.Bg(...)`, `.Fg(...)`, `.Border(...)`, and `.Shadow(...)`, and `ShaderOpts.UniformChannels` for custom WGSL shaders.
- **Observe settlement cleanly:** `ui.OnSettle(c, ch, fn)` fires once post-build when `ch` settles on its current target, without waking L2 on intermediate frames.
- **Confine `Channel.Observe(c)` to tiny leaf scopes:** Only call `ch.Observe(c)` when Go-side code genuinely needs a per-frame scalar — animated formatted text (prefer [`control.ObservedText`](/reference/kit/control), which wraps a 1-node `ui.Scope`), collapsible layout height folds (use `kit/control` `Disclosure` `Fold: true` or a 2-node clip scope + `ui.Memo` on inner content), or procedural `Canvas.Draw`.

```lineform inspector
@title "ChanExpr L1 Fan-Out DAG vs. Leaf ObservedText Boundary"
@port_labels

row gap=2.0 align=center {
  src: box "t := ui.Spring(c, target)" sub="1 persistent ChannelID" size=[11.2, 6.2] fill=solid accent ports=[
    { id="e1", side=e, label="lerp", along=0.22 },
    { id="e2", side=e, label="mix", along=0.45 },
    { id="e3", side=e, label="shader", along=0.68 },
    { id="obs", side=s, label="Observe(c)", along=0.5 }
  ] detail="One L1 spring channel drives multiple visual targets simultaneously with zero L2 rebuilds"
  col gap=1.4 align=stretch {
    l1: group "L1 ChanExpr Fan-Out (0 L2 Rebuilds · 0 Allocs)" badge="DEFAULT" color=green padding=0.7 {
      col gap=0.8 align=stretch {
        row gap=1.5 align=center {
          lerp: box "ui.Lerp / Smoothstep" sub="liftY · scale" color=cyan detail="Topological L1 math expression evaluated in ChannelBank"
          xf: box "Bind().TranslateY / Scale" sub="Transform2D patch" fill=dots color=green detail="Patches Transform2D, Opacity, Radius, and BorderWidth in place"
        }
        row gap=1.5 align=center {
          mix: box "ui.Mix(a, b, t)" sub="Perceptual Oklab" color=blue detail="Reactive color expression evaluated in L1 Oklab space"
          colb: box "Bg / Border / Shadow" sub="Item color patch" fill=dots color=green detail="Patches background, foreground, border, and shadow colors in place"
        }
        row gap=1.5 align=center {
          sh: box "UniformChannels[1][1]" sub="WGSL custom uniform" color=magenta detail="Binds channel directly into AOT *.etch.wgsl Params slot"
          gpu: box "GPUScene Uniforms" sub="0 L2 rebuilds" fill=solid color=green detail="Direct GPU buffer patch on every VSync frame"
        }
      }
    }
    l2: group "L2 Opt-In Leaf Bridge (Go Scalar Text / Fold)" badge="<= 20 NODES" border=dashed color=yellow padding=0.7 {
      row gap=1.6 align=center {
        leaf: box "control.ObservedText" sub="1-node leaf ui.Scope" color=yellow detail="Confines ch.Observe(c) to 1 node (or 2-node fold + ui.Memo)"
        warn: chip "l2_anim_heavy_scope" sub="> 32 nodes / > 500µs" color=red detail="DevWarning if root > 20 nodes or child > 32 nodes / > 500µs for >= 3 frames"
      }
    }
  }
}

src.e1 -> l1.lerp#w style=signal color=cyan
l1.lerp#e -> l1.xf#w style=signal color=green
src.e2 -> l1.mix#w style=signal color=blue
l1.mix#e -> l1.colb#w style=signal color=green
src.e3 -> l1.sh#w style=signal color=magenta
l1.sh#e -> l1.gpu#w style=signal color=green
src.obs -> l2.leaf#w style=dashed color=yellow
l2.leaf#e --> l2.warn#w "too wide" color=red

@step "1. L1 ChanExpr Fan-Out (0 L2 Rebuilds)" focus=[src, l1.lerp, l1.xf, l1.mix, l1.colb, l1.sh, l1.gpu] wires=[src.e1->l1.lerp, l1.lerp->l1.xf, src.e2->l1.mix, l1.mix->l1.colb, src.e3->l1.sh, l1.sh->l1.gpu] caption="One ui.Spring fans out through Lerp, Oklab Mix, and UniformChannels to patch GPU scene pools at 120 Hz."
@step "2. Isolated L2 Leaf Observe(c)" focus=[src, l2.leaf, l2.warn] wires=[src.obs->l2.leaf, l2.leaf->l2.warn] caption="Only call ch.Observe(c) in control.ObservedText or a <= 20-node leaf scope to avoid l2_anim_heavy_scope."
```

::code-group

```go [animated_badge.go]
func AnimatedBadge(c *ui.Ctx, active *ui.State[bool]) ui.Node {
	target := float32(0)
	if active.Get(c) {
		target = 1
	}

	// One L1 spring drives lift, scale, and Oklab background + border colors.
	t := ui.Spring(c, target, ui.SpringSnappy())
	liftY := ui.Lerp(c, 0, -4, t)
	scale := ui.Lerp(c, 0.96, 1.0, t)
	bg := ui.Mix(c, ui.Hex(0x1E293B), ui.Hex(0x2563EB), t)
	border := ui.Mix(c, ui.Hex(0x334155), ui.Hex(0x60A5FA), t)

	return ui.Row(c).
		PadXY(14, 8).
		Radius(8).
		Bg(bg).
		Border(ui.Stroke(1, border)).
		TransformOrigin(0.5, 0.5).
		OnClick(func(*ui.InputEvent) {
			active.Update(func(v bool) bool { return !v })
		}).
		Bind().
		TranslateY(liftY).
		Scale(scale).
		Body(func() {
			ui.Text(c, "Boost", ui.TextStyle{Size: 13}).Fg(ui.Hex(0xF8FAFC))
		})
}
```

```go [observe_leaf.go]
// Parent owns the L1 spring; parent never rebuilds while animating.
progress := ui.Spring(c, target, ui.SpringSnappy())

// Confine Observe(c) to a 1-node leaf scope (or use control.ObservedText directly):
ui.Scope(c, func(c *ui.Ctx) {
	ui.Textf(c, "%.0f%%", progress.Observe(c)*100).FontSize(13)
})
```

::

::callout{type="warning" title="Bind().Width and Bind().Height are visual-only"}
`Node.Bind().Width(ch)` and `.Height(ch)` patch only the node's GPU background, border, and clip rects — layout, child sizing, shadows, images, SVGs, and hit-test bounds remain at the committed layout rect. For true animated layout height (such as collapsible disclosures), wrap a 2-node clip scope around `ch.Observe(c)` and isolate the inner content with `ui.Memo` (see `kit/control` `Disclosure` `Fold: true` in [`/reference/kit/control`](/reference/kit/control)).
::

## Respecting `ReduceMotion` and Controlling Clocks

Etch handles `ReduceMotion` automatically across L1: springs, transitions, scroll smoothing, interactive leases, and implicit `Animate`/FLIP snap immediately to target with zero velocity, while infinite repeating tweens (`Repeat < 0`) freeze cleanly at `from`. In L2, read `c.Env().Preferences.ReduceMotion` (which subscribes the enclosing scope) to disable decorative loops or custom caret blinkers, or pass `ReducedMotion: &flag` in `ui.RootOpts` / `uitest.TestRootOpts`.

:::tabs{group="motion-clock" defaultValue="uitest" label="Motion clock control"}
::tab{label="Headless (ui/uitest)" value="uitest" badge="Go"}
```go [motion_test.go]
tv, err := uitest.NewTestRoot(myRoot, uitest.TestRootOpts{Width: 400, Height: 300})
if err != nil {
	t.Fatal(err)
}
t.Cleanup(tv.Close)

tv.StepFrame(0) // initial commit
tv.ClickTestID(t, "toggle-btn")
tv.StepFrame(16 * time.Millisecond) // mid-flight inspection

_ = tv.Settle(120)
status := tv.IdleStatus()
if !status.Idle || status.ActiveChannels != 0 || status.ActiveInteractiveLeases != 0 {
	t.Fatalf("expected settled idle root, got %+v", status)
}
tv.AssertNoDevWarnings(t)

rm := true
tv.OverrideEnv(uitest.EnvOverride{ReduceMotion: &rm})
```
::
::tab{label="Live CLI (go tool etch ctl)" value="ctl" badge="CLI"}
```sh [motion_ctl.sh]
go tool etch ctl --json motion status  # paused, time_scale, reduced_motion, active_tracks, hover_leases
go tool etch ctl motion pause
go tool etch ctl motion step 16ms
go tool etch ctl motion scale 0.25     # slow motion
go tool etch ctl motion reduced true
go tool etch ctl motion resume
go tool etch ctl motion reset
```
::
:::

Full probe references: [`/reference/tooling/uitest`](/reference/tooling/uitest), [`/reference/tooling/ctl`](/reference/tooling/ctl), and [`/reference/tooling/diagnostics`](/reference/tooling/diagnostics).

## Pitfalls

| Pitfall | Symptom | Fix |
| :--- | :--- | :--- |
| **`State.Set` or wide `Observe(c)` at 120 Hz** | Rebuilds L2 every frame and emits `l2_anim_heavy_scope` (root `> 20` nodes or child `> 32` nodes / `> 500µs` for `>= 3` frames) or `frequent_root_rebuild`. | Use `Node.Interactive`, `Node.Animate`, `Node.Bind()`, `ui.Mix`, or `ShaderOpts.UniformChannels`; isolate unavoidable Go-side scalars in `control.ObservedText` or a `<= 20`-node leaf `ui.Scope`. |
| **Missing `.ForDIP()` on pixel springs** | Unit `[0..1]` tolerances burn dozens of invisible sub-pixel tail frames on `0..400` DIP moves. | Call `spec.ForDIP()` (`SettleEps: 0.25`, `VelocityEps: 1.0`). |
| **Unpaced infinite tweens** | `CadenceDefault` pins the display loop at 120+ Hz when idle. | Set `Cadence: motion.CadenceAmbient` (30 Hz), explicit `MaxFPS`, or `CurveKind: motion.CurveStep`. |
| **Discarding `ui.Visual` return values** | `v.Bg(col)` mutates a copy and silently drops the override. | Always chain or assign returns (`ui.Visual{}.Bg(...).Scale(...)`). |
| **Summing frame counts as wall time** | Live `dt` is clamped to `[1ms, 33ms]` so stalls never explode RK4 integrators. | Read `c.Now()` for monotonic wall timestamps. |
| **Holding persistent channels on huge lists** | Even though expression pools are root-wide 20-bit generational pools (`1,048,575` slots, lifting pre-1.0 `511`/`1,023` caps), idle rows still waste memory if each allocates permanent channels. | Use `Node.Interactive`, `Node.Animate`, and virtualized `ui.For` / `ui.ForN` so idle rows hold `0` channels. |
