+++
title = "Specs, Channels, Bindings and Interactive States"
nav_title = "Specs & Channels"
description = "Exhaustive API reference for ekesti.dev/etch/motion (Spring, Transition, Tween, Scroll) and ui.Channel, ChanExpr, Node.Bind, OnSettle, Node.Interactive, ui.Visual, ui.Mix, and Channel.Observe."
+++

# Specs, Channels, Bindings and Interactive States

`ekesti.dev/etch/motion` :badge[L1]{variant="tip"} · `ekesti.dev/etch/ui` :badge[L2]{variant="info"} · :badge[Pointer-free]{variant="tip"} · :badge[Zero L2 Rebuilds]{variant="tip"}

Package `motion` provides pure-Go, deterministic, pointer-free specs and value-type steppers for springs, transitions, tweens, and single-axis scroll physics (importing only `gfx/geom` and `sys/input`). Package `ui` wraps these tracks into scoped L1 `ui.Channel` handles, topologically sorted `ChanExpr` graphs, `Node.Bind()` property bindings, reactive `ui.Mix` colors, `ui.OnSettle` hooks, zero-idle-cost `Node.Interactive` leases, and the `Channel.Observe(c)` L1 → L2 leaf bridge.

Conceptual guide: [Motion and L1 ChannelBank](/guides/motion/motion). Tier rules and slot caps: [Motion Overview](/reference/motion).

## Choosing a Track or Binding Primitive

| Need | Choose | Cadence & Wakeups | Notes |
| :--- | :--- | :--- | :--- |
| Physical, velocity-preserving UI motion | `ui.Spring` / `motion.SpringSpec` | Native refresh → 0/sec at rest | Adaptive RK4; call `.ForDIP()` for pixel coordinates. |
| Exact duration & easing curve with mid-flight reversal | `ui.Transition` / `motion.TransitionSpec` | Sleeps through `Delay`, native refresh → 0/sec | Proportional reverse scaling enabled by default. |
| Looping pulse, shimmer, or discrete blink | `ui.Tween` / `motion.TweenSpec` | Sparse timer for `CadenceAmbient` (30 Hz), `MaxFPS`, or `CurveStep` | Infinite repeats (`Repeat: -1`) snap to `from` under `ReduceMotion`. |
| Hover, press, or keyboard focus ring styling | `Node.Interactive(ui.Interactive{...})` | Native refresh while transitioning → **0 idle slots** | Never allocates channels at rest; deterministic state priority. |
| Implicit property diffing or 2D FLIP | `Node.Animate(ui.Anim{...})` | Native refresh while transitioning → **0 idle slots** | See [Presence and FLIP](/reference/motion/presence-and-flip). |
| Custom single-axis scroll physics outside `Node.Scroll` | `motion.ScrollSpec` / `motion.ScrollState` | Driven by `ApplyWheelEvent` + `Step` | Used internally by `Node.Scroll` ([Scroll & Pan](/reference/motion/scroll-and-pan)). |
| Derived math or color blend on an existing `Channel` | `ui.Lerp`, `Clamp`, `Smoothstep`, `Add`/`Mul`/`Div`/`Recip`/`Remap`, `ui.Mix` | Evaluated topologically in L1 (`0` L2 rebuilds) | Bind via `Node.Bind().*`, `.Bg`/`.Fg`/`.Border`/`.Shadow`, or `ShaderOpts.UniformChannels`. |

---

## `ekesti.dev/etch/motion` Package

:badge[L1]{variant="tip"} · :badge[Goroutine-safe (value types)]{variant="tip"}

### Constants, Enums and Easing Presets

```go [motion_enums.go]
const AmbientFPS float32 = 30

func EaseStandard() [4]float32 // [0.2, 0.0, 0.0, 1.0] — fast-out, slow-in desktop standard
func EaseInOut() [4]float32    // [0.42, 0.0, 0.58, 1.0] — symmetric ease-in-out
func EaseOutCubic() [4]float32 // [0.33, 1.0, 0.68, 1.0] — crisp ease-out

type Cadence uint8
const (
	CadenceDefault Cadence = iota // native display refresh
	CadenceAmbient                // paces ambient tracks at AmbientFPS (30 Hz)
)

type CurveKind uint8
const (
	CurveBezier CurveKind = iota // cubic-bezier via TweenSpec.Bezier (zero = linear)
	CurveCosine                  // 0.5 - 0.5*cos(2*pi*u)
	CurveStep                    // discrete 2-state hold: 0 for u < 0.5, 1 for u >= 0.5 (sparse L1 wake)
)

type RetargetMode uint8
const (
	RetargetPreserveVelocity RetargetMode = iota // keep live velocity on retarget
	RetargetLateTurn                             // reset velocity to InitialVelocity on deep reversal >= LateTurnRatio
	RetargetResetVelocity                        // always zero velocity on retarget
)
```

### Springs (`SpringSpec` and `SpringState`)

Adaptive-substepped 4th-order Runge-Kutta (RK4) damped harmonic oscillator: substeps automatically shrink to `min(1/240s, 1.8/sqrt(k/m), 1.8/(c/m))`, capped at 256 substeps per `Step`, with NaN/Inf sanitization. Package `ui` re-exports `ui.SpringSpec = motion.SpringSpec` and `ui.SpringSnappy()` / `SpringGentle()` / `SpringBouncy()` / `SpringCritical()`.

#### `motion.SpringSpec` Fields

::param-field
+++
name = "Stiffness"
type = "float64"
lang = "go"
default = "300"
+++
Spring stiffness `k`. Values `<= 0` resolve to `300` (and set `Damping = 34` if `Damping <= 0`).
::

::param-field
+++
name = "Damping"
type = "float64"
lang = "go"
default = "34 (when Stiffness <= 0)"
+++
Damping coefficient `c`. Clamped to `>= 0` when `Stiffness > 0`.
::

::param-field
+++
name = "Mass"
type = "float64"
lang = "go"
default = "1"
+++
Oscillator mass `m`. Values `<= 0.001` resolve to `1`.
::

::param-field
+++
name = "InitialVelocity"
type = "float64"
lang = "go"
default = "0"
+++
Velocity (units/s) injected when starting from rest (`!active`) or on a `RetargetLateTurn` reversal.
::

::param-field
+++
name = "RetargetMode"
type = "motion.RetargetMode"
lang = "go"
default = "RetargetPreserveVelocity"
+++
Mid-flight retarget policy: `RetargetPreserveVelocity`, `RetargetLateTurn`, or `RetargetResetVelocity`.
::

::param-field
+++
name = "LateTurnRatio"
type = "float64"
lang = "go"
default = "0.65"
+++
Threshold in `(0, 1)` used when `RetargetMode == RetargetLateTurn`: resets velocity to `InitialVelocity` if a reversing target span satisfies `|newSpan| / |prevSpan| >= LateTurnRatio`.
::

::param-field
+++
name = "SettleEps"
type = "float64"
lang = "go"
default = "0.0005"
+++
Position settle tolerance (`<= 0` resolves to `0.0005`). Call `spec.ForDIP()` (`SettleEps = 0.25`, `VelocityEps = 1.0`) for pixel/DIP moves.
::

::param-field
+++
name = "VelocityEps"
type = "float64"
lang = "go"
default = "max(0.001, SettleEps*sqrt(Stiffness/Mass))"
+++
Velocity settle tolerance in units/s (`<= 0` computes automatically from `SettleEps`, `Stiffness`, and `Mass`).
::

::param-field
+++
name = "Instant"
type = "bool"
lang = "go"
default = "false"
+++
Jumps immediately to target with zero velocity (`active = false`).
::

#### Spring Presets

| Preset (`motion.*` / `ui.*`) | Stiffness / Damping / Mass | Retarget Mode | Tolerances | Feel |
| :--- | :--- | :--- | :--- | :--- |
| `SpringSnappy()` | `420 / 36 / 1` | `RetargetLateTurn` (`0.65`) | `0.001 / 0.001` | Crisp desktop micro-interactions, hovers, toggles |
| `SpringGentle()` | `220 / 28 / 1` | `RetargetPreserveVelocity` | `0.001 / 0.001` | Soft panels, drawers, return glides |
| `SpringBouncy()` | `340 / 18 / 1` | `RetargetPreserveVelocity` | `0.001 / 0.001` | Underdamped spring with playful overshoot |
| `SpringCritical()` | `400 / 40 / 1` | `RetargetPreserveVelocity` | `0.001 / 0.001` | Critically damped (`c = 2*sqrt(k*m)`); fastest approach with zero overshoot |

#### `SpringSpec` and `SpringState` API Surface

```go [motion_spring.go]
type SpringSpec struct {
	Stiffness, Damping, Mass       float64
	InitialVelocity, LateTurnRatio float64
	SettleEps, VelocityEps         float64
	RetargetMode                   RetargetMode
	Instant                        bool
}

func (s SpringSpec) ForDIP() SpringSpec // sets SettleEps = 0.25, VelocityEps = 1.0
func SpringSnappy() SpringSpec
func SpringGentle() SpringSpec
func SpringBouncy() SpringSpec
func SpringCritical() SpringSpec

type SpringState struct { /* unexported, pointer-free */ }
func NewSpringState(initial float64, spec SpringSpec) SpringState
func (s *SpringState) Value() float64
func (s *SpringState) Target() float64
func (s *SpringState) Velocity() float64
func (s *SpringState) Active() bool
func (s *SpringState) Spec() SpringSpec
func (s *SpringState) OffsetValue(delta float64)                       // shifts Value by delta without altering Velocity (used by FLIP)
func (s *SpringState) SetTarget(target float64, spec SpringSpec)       // keeps existing spec when spec.Stiffness == 0 && !spec.Instant
func (s *SpringState) Snap(val float64)
func (s *SpringState) Step(dt time.Duration, reducedMotion bool) bool
```

### Transitions (`TransitionSpec` and `TransitionState`)

Duration-based retargetable choreography tracks. Reversing direction mid-flight applies **proportional reverse scaling** (`dur = max(Duration * |newDelta / prevSpan|, 1ms)`) unless `NoProportionalReverse: true`. Custom `Curve` callbacks are sampled once into a 65-entry pointer-free LUT. Package `ui` re-exports `ui.TransitionSpec = motion.TransitionSpec`, `ui.TransitionDefault()` (`180ms` + `EaseStandard()`), and `ui.TransitionInstant()`.

#### `motion.TransitionSpec` Fields

::param-field
+++
name = "Duration"
type = "time.Duration"
lang = "go"
+++
Active interpolation duration (`<= 0` snaps immediately to `target`).
::

::param-field
+++
name = "Delay"
type = "time.Duration"
lang = "go"
default = "0"
+++
Hold delay before interpolation begins. Consumed using unclamped `wallDT` in `StepWithWall` and reported by `NextWake()` so L1 sleeps between sparse wakes.
::

::param-field
+++
name = "Bezier"
type = "[4]float32"
lang = "go"
default = "[0, 0, 0, 0] (linear)"
+++
Cubic-bezier control points `[x1, y1, x2, y2]` solved via Newton-Raphson + bisection. Ignored if `Curve != nil`.
::

::param-field
+++
name = "Curve"
type = "func(float32) float32"
lang = "go"
+++
Optional custom normalized easing `f(u)` for `u` in `[0..1]`; sampled into a 65-sample pointer-free LUT on `SetTarget` (not returned by `Spec()`).
::

::param-field
+++
name = "Instant"
type = "bool"
lang = "go"
default = "false"
+++
Snaps immediately to `target` with zero elapsed time.
::

::param-field
+++
name = "NoProportionalReverse"
type = "bool"
lang = "go"
default = "false"
+++
Disables proportional duration scaling on mid-flight reversals (always runs the full `Duration`).
::

#### `TransitionSpec` and `TransitionState` API Surface

```go [motion_transition.go]
type TransitionSpec struct {
	Duration, Delay       time.Duration
	Bezier                [4]float32
	Curve                 func(float32) float32
	Instant               bool
	NoProportionalReverse bool
}

func DefaultTransitionSpec() TransitionSpec // Duration: 180ms, Bezier: EaseStandard()

type TransitionState struct { /* unexported, pointer-free */ }
func NewTransitionState(initial float32) TransitionState
func (tr *TransitionState) Value() float32
func (tr *TransitionState) Target() float32
func (tr *TransitionState) Active() bool
func (tr *TransitionState) Spec() TransitionSpec // non-closure fields only
func (tr *TransitionState) Initialized() bool
func (tr *TransitionState) Snap(val float32)
func (tr *TransitionState) SetTarget(target float32, spec TransitionSpec)
func (tr *TransitionState) NextWake() (time.Duration, bool) // (0, true) active; (remDelay, true) waiting; (0, false) settled
func (tr *TransitionState) Step(dt time.Duration, reducedMotion bool) bool
func (tr *TransitionState) StepWithWall(dt, wallDT time.Duration, reducedMotion bool) bool
```

### Tweens (`TweenSpec` and `TweenState`)

Explicit `from -> to` waveforms supporting repeat counts, ping-pong reversal, discrete step holds (`CurveStep`), and battery-friendly ambient FPS pacing (`CadenceAmbient` / `MaxFPS`).

#### `motion.TweenSpec` Fields

::param-field
+++
name = "Duration"
type = "time.Duration"
lang = "go"
+++
Duration of one cycle (`<= 0` snaps immediately to `to`).
::

::param-field
+++
name = "Delay"
type = "time.Duration"
lang = "go"
default = "0"
+++
Initial delay before cycle `0` starts (holds `from` while `elapsed < Delay`).
::

::param-field
+++
name = "Bezier"
type = "[4]float32"
lang = "go"
default = "[0, 0, 0, 0] (linear)"
+++
Cubic-bezier points `[x1, y1, x2, y2]` used when `Curve == nil` and `CurveKind == CurveBezier`.
::

::param-field
+++
name = "Curve"
type = "func(float32) float32"
lang = "go"
+++
Custom normalized easing baked into a 65-sample pointer-free LUT on `Start` (takes precedence over `CurveKind` and `Bezier`).
::

::param-field
+++
name = "CurveKind"
type = "motion.CurveKind"
lang = "go"
default = "CurveBezier"
+++
Analytic waveform when `Curve == nil`: `CurveBezier`, `CurveCosine` (`0.5 - 0.5*cos(2*pi*u)`), or `CurveStep` (`0` for `u < 0.5`, `1` for `u >= 0.5`, using sparse wakeups).
::

::param-field
+++
name = "Repeat"
type = "int"
lang = "go"
default = "0"
+++
Additional cycles after cycle `0` (`0` = play once, `N > 0` = `1 + N` total cycles, `-1` = repeat forever).
::

::param-field
+++
name = "Reverse"
type = "bool"
lang = "go"
default = "false"
+++
Reverses odd cycles (`u = 1 - u`, ping-pong). Finite even total cycles settle at `evalCurve(0)` (`from`).
::

::param-field
+++
name = "Instant"
type = "bool"
lang = "go"
default = "false"
+++
Jumps immediately to `to` (`active = false`).
::

::param-field
+++
name = "Cadence"
type = "motion.Cadence"
lang = "go"
default = "CadenceDefault"
+++
`CadenceDefault` (native display refresh) or `CadenceAmbient` (caps frame wakeups to `AmbientFPS = 30` Hz).
::

::param-field
+++
name = "MaxFPS"
type = "float32"
lang = "go"
default = "0"
+++
Explicit FPS cap; overrides `Cadence` when `> 0`. Resolved via `spec.EffectiveFPS()`.
::

#### `TweenSpec` and `TweenState` API Surface

```go [motion_tween.go]
type TweenSpec struct {
	Duration, Delay  time.Duration
	Bezier           [4]float32
	Curve            func(float32) float32
	Repeat           int
	Reverse, Instant bool
	Cadence          Cadence
	MaxFPS           float32
	CurveKind        CurveKind
}

func (s TweenSpec) EffectiveFPS() float32 // MaxFPS if > 0, else AmbientFPS if CadenceAmbient, else 0

type TweenState struct { /* unexported, pointer-free */ }
func (t *TweenState) Value() float32
func (t *TweenState) Target() float32
func (t *TweenState) Active() bool
func (t *TweenState) Spec() TweenSpec // non-closure fields only
func (t *TweenState) Snap(val float32)
func (t *TweenState) Start(from, to float32, spec TweenSpec)
func (t *TweenState) IsAmbientPaced() bool // true when active && EffectiveFPS() > 0
func (t *TweenState) NextWake() (time.Duration, bool)
func (t *TweenState) Step(dt time.Duration, reducedMotion bool) bool
func (t *TweenState) StepWithWall(dt, wallDT time.Duration, reducedMotion bool) bool
```

### Scroll Physics (`motion.ScrollSpec` and `motion.ScrollState`)

Pure single-axis scroll integrator backing `Node.Scroll`. For UI-layer scrolling, `ScrollOpts`, and `*ui.ScrollState`, see [Scroll, Sticky and Pan](/reference/motion/scroll-and-pan).

#### `motion.ScrollSpec` Fields

::param-field
+++
name = "MinOffset / MaxOffset / ViewportSize"
type = "float32"
lang = "go"
default = "0 / 0 / 400 (if <= 0)"
+++
Clamped scroll bounds and viewport extent in DIPs (`MaxOffset` clamped to `>= MinOffset`).
::

::param-field
+++
name = "Friction"
type = "float64"
lang = "go"
default = "10.0"
+++
Discrete wheel slow-decay rate in `1/s` (`1 / 100ms`; quick velocity-absorption time constant is `0.25 * slow = 25ms`).
::

::param-field
+++
name = "BounceStiffness / BounceDamping / BounceMass"
type = "float64"
lang = "go"
default = "280 / 34 / 1"
+++
Return spring parameters for rubber-band overscroll rebound, snap points, and default `AnimateTo`.
::

::param-field
+++
name = "BounceSettleEps / BounceVelEps"
type = "float64"
lang = "go"
default = "0.25 / 1.0"
+++
DIP position and velocity settle tolerances for bounce and programmatic scroll springs.
::

::param-field
+++
name = "OverscrollResist / OverscrollLimit"
type = "float64"
lang = "go"
default = "0.55 / 0 (auto)"
+++
Hyperbolic rubber-band coefficient and maximum overscroll excursion in DIPs (`0` auto-computes `clamp(ViewportSize * 0.30, 32, 180)`).
::

::param-field
+++
name = "WheelOverscroll"
type = "bool"
lang = "go"
default = "false"
+++
Enables opt-in non-sticky rubber-band overscroll on discrete mouse-wheel notches (`!precise`), bounded to `0.35 * OverscrollLimit` and releasing into a crisp return spring after `60ms` of notch quiet.
::

::param-field
+++
name = "SnapInterval / SnapPoints"
type = "float32 / []float32"
lang = "go"
+++
Optional uniform snap spacing or explicit snap offsets (`SnapPoints` takes precedence over `SnapInterval`).
::

#### `motion.ScrollState` API Surface

```go [motion_scroll.go]
type ScrollSpec struct {
	MinOffset, MaxOffset, ViewportSize float32
	Friction                           float64
	BounceStiffness, BounceDamping     float64
	BounceMass                         float64
	BounceSettleEps, BounceVelEps      float64
	OverscrollResist, OverscrollLimit  float64
	WheelOverscroll                    bool
	SnapInterval                       float32
	SnapPoints                         []float32
}

type ScrollState struct { /* unexported */ }
func (s *ScrollState) Value() float32
func (s *ScrollState) Offset() float32
func (s *ScrollState) Target() float32
func (s *ScrollState) Velocity() float32
func (s *ScrollState) Spec() ScrollSpec
func (s *ScrollState) Bouncing() bool
func (s *ScrollState) WheelSmoothing() bool
func (s *ScrollState) Snap(offset float32)
func (s *ScrollState) Configure(spec ScrollSpec) // clamps offset when idle without wiping active state
func (s *ScrollState) AnimateTo(target float32) bool
func (s *ScrollState) AnimateToSpec(target float32, spec SpringSpec) bool
func (s *ScrollState) ApplyWheel(delta float32, precise bool, phase input.ScrollPhase) bool
func (s *ScrollState) ApplyWheelEvent(delta float32, precise bool, phase, momentum input.ScrollPhase, now time.Duration) bool
func (s *ScrollState) Active() bool
func (s *ScrollState) Step(dt time.Duration, reducedMotion bool) bool
```

---

## `ui.Channel`, `ChanExpr`, `ui.Mix` and `Channel.Observe`

`ekesti.dev/etch/ui` :badge[UI thread only (build pass)]{variant="warning"}

`ui.Channel` is a **12-byte pointer-free comparable value** carrying a snapshot scalar plus a persistent generation-checked `rt.ChannelID` allocated in the enclosing `ui.Scope`. Scoped channels persist across rebuilds and `ui.Memo` boundaries, and release automatically when their owning scope unmounts.

### Channel Drivers and Queries

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `ui.ConstChannel` | `func(v float32) Channel` | Static constant channel (allocates 0 `ChannelBank` slots). |
| `ui.Spring` | `func(c *Ctx, target float32, spec SpringSpec, from ...float32) Channel` | Scoped L1 spring channel; starts at `from[0]` on mount if provided, else `target`. Re-targets automatically when `target` or `spec` changes. |
| `ui.Transition` | `func(c *Ctx, target float32, spec TransitionSpec, from ...float32) Channel` | Scoped L1 transition channel; supports proportional mid-flight reversal and `Delay` sparse waking. |
| `ui.Tween` | `func(c *Ctx, active bool, from, to float32, spec motion.TweenSpec, resetKey uint64) Channel` | Runs while `active == true`; holds `from` when `!active` (or `to` when `active && spec.Instant`). Changing `resetKey`, `to`, or spec restarts from `from`. |
| `f.Value` | `func() float32` | Non-subscribing build-time snapshot (mirrors `State.Peek`). |
| `f.Active` | `func(c *Ctx) bool` | Reports whether `f` (or any upstream `ChanExpr` dependency) is currently animating in `ChannelBank`. |
| `f.Observe` | `func(c *Ctx) float32` | :badge[L1 → L2 Bridge]{variant="warning"} Reads live scalar from `ChannelBank` and subscribes the calling `ui.Scope` to rebuild on value change or settle (mirrors `State.Get`). Safe across `Scope`/`Memo` boundaries; **0 wakeups** once settled (including `ScrollState` channels). Confine to a `<= 20`-node leaf scope. |

### L1 Expression Graph (`ChanExpr`) and `ui.Mix`

Every expression compiles into a `ChanExpr` slot evaluated in topological order inside `ChannelBank` with **zero L2 rebuilds** and automatic interval-bound tracking (used for safe dynamic scale glyph decisions).

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `ui.Lerp` | `func(c *Ctx, a, b float32, t Channel) Channel` | Linear interpolation `a + (b-a)*t`. |
| `f.Clamp` | `func(c *Ctx, lo, hi float32) Channel` | Clamps `f` to `[lo, hi]` (auto-swaps if `lo > hi`). |
| `f.Smoothstep` | `func(c *Ctx, edge0, edge1 float32) Channel` | Hermite smoothstep `u*u*(3 - 2*u)` for `u = clamp01((f-edge0)/(edge1-edge0))`. |
| `f.Add` / `f.Mul` / `f.Div` | `Add(c, d)` · `Mul(c, k)` · `Div(c, d)` | Scalar arithmetic (`Div` yields `0` if `d == 0`). |
| `ui.Div` / `ui.Recip` | `Div(c, a, b Channel)` · `Recip(c, f Channel)` | Channel-by-channel division and reciprocal `1/f` (safe `0` on zero denominator). |
| `f.Remap` | `func(c *Ctx, inMin, inMax, outMin, outMax float32) Channel` | Affine remap (`Add(-inMin).Mul(scale).Add(outMin)`); returns constant `outMin` if `inMax == inMin`. |
| `ui.Mix` | `func(c *Ctx, a, b Color, t Channel, spaceOpt ...MixSpace) Color` | Reactive L1 color blend (`ui.MixOklab` default, or `ui.MixSRGB`) bound on `.Bg(...)`, `.Fg(...)`, `.Border(ui.Border{Color: ...})` / `ui.Stroke(w, ...)`, and `.Shadow(ui.Shadow{Color: ...})`. Stored in the root-wide 20-bit deduplicated `colorExpr` pool. |

---

## `Node.Bind()`, `NodeBindings` and `ui.OnSettle`

Call `h.Bind()` to obtain a zero-allocation `ui.NodeBindings` wrapper that binds `ui.Channel` values directly to L0 GPU scene slots. Chain `.Body(fn)` to mount children directly or `.Node()` to resume fluent `ui.Node` modifiers.

### `ui.NodeBindings` Methods (15)

| Method | Signature | GPU Target & Behavior |
| :--- | :--- | :--- |
| `Opacity` | `func(alpha Channel) NodeBindings` | Layer opacity in `[0..1]` (optimizes to direct item alpha on simple leaf rects without extra offscreen layer). |
| `Radius` | `func(r Channel) NodeBindings` | Uniform corner radius in DIPs (patches bg, border, and rounded clip). |
| `BorderWidth` | `func(w Channel) NodeBindings` | Animated border stroke width in DIPs. |
| `BorderOpacity` | `func(alpha Channel) NodeBindings` | Scales border alpha in `[0..1]`. |
| `ShadowOpacity` | `func(alpha Channel) NodeBindings` | Scales opacity in `[0..1]` across all outer and inset box shadows on `h`. |
| `TranslateX` / `TranslateY` | `func(x Channel)` / `func(y Channel)` | Single-axis translation in DIPs (composes with `Node.Animate` and `PresenceSpec.From`). |
| `Scale` / `ScaleX` / `ScaleY` | `func(s Channel)` / `ScaleX(sx)` / `ScaleY(sy)` | Uniform or per-axis scale around `TransformOrigin` (signed scales including zero-crossing flips supported). |
| `Rotate` | `func(rad Channel) NodeBindings` | 2D rotation in radians around `TransformOrigin`. |
| `Width` / `Height` | `func(w Channel)` / `func(hF Channel)` | **Visual-only** GPU patch to background, border, and clip rect width/height — **does not alter layout, children, shadows, images, SVGs, or hit-test bounds**. |
| `Node` | `func() Node` | Unwraps back to `ui.Node` for further modifiers (`.OnClick`, `.Apply`, etc.). |
| `Body` | `func(fn func()) Node` | Shorthand for `b.Node().Body(fn)`. |

For custom WGSL shaders, bind up to 12 channels via `ShaderOpts.UniformChannels` or `Material.WithUniformChannels([3][4]Channel)` ([`/reference/graphics/shaders-wgsl`](/reference/graphics/shaders-wgsl)).

### `ui.OnSettle`

```go [on_settle_sig.go]
func OnSettle(c *Ctx, f Channel, fn func())
```

- Works on `ui.Spring`, `ui.Transition`, `ui.Tween`, `ScrollState` offset/progress channels, and `ChanExpr` derived channels.
- Arms L1's `notifySettle` bit only while active and fires `fn` **once** after the frame settles on `f`'s current target (post-build, on the UI thread).
- If `f` is already settled at its target when `OnSettle` runs, defers `fn` until immediately after the build pass completes.
- Re-arms automatically when the target changes or the channel restarts; supports multiple independent observers on the same channel; unregisters cleanly via `ui.Use` `Dispose()` on scope unmount.

---

## Unified Interactive States (`Node.Interactive`, `ui.Visual`)

`Node.Interactive(spec ui.Interactive) Node` attaches **zero-idle-cost L1 transient leases** for `Hover`, `Press`, and `Focus` (`FocusVisible`, i.e., keyboard/a11y focus — never flashes on pointer clicks!). At rest, `ActiveInteractiveLeaseCount() == 0`; entering a state leases a temporary `motion.SpringState`, patches L0 pools in place, and frees the lease on settle. Automatically sets `hit.FlagHoverable` and re-evaluates stationary pointer hits via L1 `RefreshHover` whenever layout or transforms move.

### `ui.Interactive` Fields

::param-field
+++
name = "Hover"
type = "ui.Visual"
lang = "go"
+++
Visual overrides applied while the pointer hovers `h` (or any descendant within `HoveredChain`). Supports `HoverOut(sp)` and `SuppressHover(true)`.
::

::param-field
+++
name = "Press"
type = "ui.Visual"
lang = "go"
+++
Visual overrides applied while `h` is actively pressed.
::

::param-field
+++
name = "Focus"
type = "ui.Visual"
lang = "go"
+++
Visual overrides applied only when `h` has keyboard/a11y `FocusVisible == true` (quiet pointer focus keeps `Focus` inactive).
::

::param-field
+++
name = "Spring"
type = "ui.SpringSpec"
lang = "go"
default = "instant (Stiffness <= 0)"
+++
Spring spec for entering and leaving interactive states (default zero value snaps immediately; pass `ui.SpringSnappy()` for smooth desktop transitions).
::

::param-field
+++
name = "Source"
type = "ui.HoverSource"
lang = "go"
default = "HoverPointer"
+++
Hover origin tag (`ui.HoverPointer` or `ui.HoverLayout`).
::

### `ui.Visual` Methods (Immutable Value Type)

`ui.Visual` is a compact pointer-free value type — **always assign the returned `Visual`**.

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `Bg` / `Fg` | `func(c Color) Visual` | Target background or foreground/text/SVG color (captures build-time RGBA). |
| `Opacity` | `func(a float32) Visual` | Target layer opacity in `[0..1]`. |
| `Border` | `func(b Border) Visual` | Target solid border color (`Border.Brush` is cleared; gradient borders are not interpolated). |
| `Scale` / `ScaleXY` | `func(v float32)` / `func(sx, sy float32)` | Target uniform or per-axis scale around `TransformOrigin`. |
| `Translate` / `TranslateX` / `TranslateY` | `func(dx, dy float32)` / `func(d float32)` | Target 2D or single-axis translation in DIPs. |
| `HoverOut` | `func(sp SpringSpec) Visual` | Asymmetric return spring when leaving a state (applies across colors, opacity, scale, and translation). |
| `SuppressHover` | `func(on bool) Visual` | Suppresses `EventHover` visual output while keeping the lease alive (useful when disabled or selected). |
| `Merge` | `func(over Visual) Visual` | Overlays all fields set in `over` onto the receiver and returns the combined `Visual`. |

### Deterministic State Compositing Priority (`internal/rt/channel_interactive.go`)

- **Border color (`TargetBorderColor`):** `FocusVisible (3) > Press (2) > Hover (1)` — keyboard focus rings remain visible over hover/press border tweaks.
- **Fill, text `Fg`, `Opacity`, `Scale`, `Translate`:** `Press (3) > Hover (2) > FocusVisible (1)`.

---

## Hard Invariants and Anti-Patterns

- **Never discard `ui.Visual` return values:** `v.Bg(col)` mutates a value copy and does nothing unless assigned.
- **Never treat `Bind().Width` / `Height` as layout resizing:** They patch only background, border, and clip rects in L0; children, shadows, images, SVGs, and hit-test bounds stay at the committed layout rect. For real animated layout height (e.g. accordion folds), use `Channel.Observe(c)` in a tiny 2-node clip scope with `ui.Memo` on the inner content (matching `kit/control` `Disclosure` `Fold: true`).
- **Keep `Channel.Observe(c)` in tiny leaf scopes (`<= 20` nodes):** For animated numbers/percentages, prefer `control.ObservedText` ([`/reference/kit/control`](/reference/kit/control)). Observing in root (`> 20` nodes) or heavy child scopes (`> 32` nodes or `> 500µs` for `>= 3` frames) emits `l2_anim_heavy_scope` ([`/reference/tooling/diagnostics`](/reference/tooling/diagnostics)).
- **Call `.ForDIP()` on DIP-coordinate springs:** Default tolerances (`0.0005`) target `[0..1]` unit channels.
- **Never store reactive `ui.Channel` or `ui.Color` (from `ui.Mix`) in long-lived global structs:** Treat them as build-pass values tied to their owning `*ui.Root` and `ui.Scope`.

## Probes and Verification

- **Live inspection:** `go tool etch ctl --json motion status` returns `paused`, `time_scale`, `reduced_motion`, `motion_active`, `total_tracks`, `active_tracks`, `hover_leases`, and per-track `tracks` details. Use `ctl motion pause`, `ctl motion step 16ms`, and `ctl motion scale 0.25` to inspect mid-flight states ([`/reference/tooling/ctl`](/reference/tooling/ctl)).
- **Headless tests:** Use `tv.StepFrame(dt)`, `tv.Settle(maxFrames)`, `tv.IdleStatus()`, and `tv.AssertNoDevWarnings(t)` in `ekesti.dev/etch/ui/uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)) to verify every track and interactive lease settles to `ActiveChannels == 0` and `ActiveInteractiveLeases == 0`.
