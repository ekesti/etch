package motion

import (
	"math"
	"time"
)

func sanitizeFloat32(v float32) float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0
	}
	return v
}

func sanitizeFloat64(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// SpringState is a pointer-free value-type RK4 spring stepper.
type SpringState struct {
	value, target, velocity, prevSpan float64
	spec                              SpringSpec
	active                            bool
}

// NewSpringState initializes a settled SpringState at initial with spec.
func NewSpringState(initial float64, spec SpringSpec) SpringState {
	v := sanitizeFloat64(initial)
	return SpringState{value: v, target: v, spec: resolveSpringSpec(spec)}
}

// Value returns the current spring position.
func (s *SpringState) Value() float64 { return s.value }

// Target returns the current spring target position.
func (s *SpringState) Target() float64 { return s.target }

// Velocity returns the current spring velocity in units per second.
func (s *SpringState) Velocity() float64 { return s.velocity }

// Active reports whether the spring is still animating toward Target.
func (s *SpringState) Active() bool { return s.active }

// Spec returns the resolved SpringSpec currently driving s.
func (s *SpringState) Spec() SpringSpec { return s.spec }

// OffsetValue shifts the current spring position by delta without changing velocity.
func (s *SpringState) OffsetValue(delta float64) {
	s.value = sanitizeFloat64(s.value + sanitizeFloat64(delta))
}

// SetTarget retargets s to target using spec (or s.Spec() if spec.Stiffness == 0 && !spec.Instant).
func (s *SpringState) SetTarget(target float64, spec SpringSpec) {
	target = sanitizeFloat64(target)
	if spec.Instant {
		if spec.Stiffness > 0 || s.spec.Stiffness <= 0 {
			s.spec = resolveSpringSpec(spec)
		} else {
			s.spec.Instant = true
		}
		s.value, s.target, s.velocity, s.active = target, target, 0, false
		return
	}
	if spec.Stiffness > 0 || s.spec.Stiffness <= 0 {
		s.spec = resolveSpringSpec(spec)
	} else {
		s.spec.Instant = false
	}
	if s.spec.InitialVelocity != 0 && !s.active {
		s.velocity = s.spec.InitialVelocity
	}
	newSpan := target - s.value
	switch s.spec.RetargetMode {
	case RetargetResetVelocity:
		s.velocity = 0
	case RetargetLateTurn:
		if s.active && s.prevSpan != 0 && newSpan*s.prevSpan < 0 && math.Abs(newSpan)/math.Abs(s.prevSpan) >= s.spec.LateTurnRatio {
			s.velocity = s.spec.InitialVelocity
		}
	}
	if newSpan != 0 {
		s.prevSpan = newSpan
	}
	s.target = target
	if math.Abs(s.value-target) <= s.spec.SettleEps && math.Abs(s.velocity) <= s.spec.VelocityEps {
		s.value, s.velocity, s.active = target, 0, false
		return
	}
	s.active = true
}

// Snap immediately settles s at val with zero velocity.
func (s *SpringState) Snap(val float64) {
	v := sanitizeFloat64(val)
	s.value, s.target, s.velocity, s.active = v, v, 0, false
}

// Step advances s by dt using the RK4 solver and reports whether Value changed.
func (s *SpringState) Step(dt time.Duration, reducedMotion bool) bool {
	if !s.active {
		return false
	}
	slot := springSlot{value: s.value, target: s.target, velocity: s.velocity, spec: resolveSpringSpec(s.spec), active: true}
	changed := slot.step(dt.Seconds(), reducedMotion)
	s.value, s.velocity, s.active = slot.value, slot.velocity, slot.active
	return changed
}

const curveLUTSize = 65

func sampleCurveLUT(fn func(float32) float32) [curveLUTSize]float32 {
	var lut [curveLUTSize]float32
	inv := float32(1) / float32(curveLUTSize-1)
	for i := range lut {
		lut[i] = sanitizeFloat32(fn(float32(i) * inv))
	}
	return lut
}

func evalCurveLUT(lut *[curveLUTSize]float32, u float64) float32 {
	if u <= 0 {
		return lut[0]
	}
	if u >= 1 {
		return lut[curveLUTSize-1]
	}
	pos := u * float64(curveLUTSize-1)
	if idx := int(pos); idx < curveLUTSize-1 {
		return lerpF32(lut[idx], lut[idx+1], float32(pos-float64(idx)))
	}
	return lut[curveLUTSize-1]
}

// TweenState is a pointer-free value-type normalized easing/pulsing stepper.
type TweenState struct {
	from, to, value, maxFPS  float32
	elapsed, duration, delay time.Duration
	accum                    time.Duration
	bezier                   [4]float32
	curveLUT                 [curveLUTSize]float32
	repeat                   int
	curveKind                CurveKind
	cadence                  Cadence
	hasCurve                 bool
	reverse, instant, active bool
	stepped                  bool
}

// Value returns the current tween value.
func (t *TweenState) Value() float32 { return t.value }

// Target returns the end value of the tween.
func (t *TweenState) Target() float32 { return t.to }

// Active reports whether the tween is currently running.
func (t *TweenState) Active() bool { return t.active }

// Spec returns the non-closure TweenSpec parameters currently configured on t.
func (t *TweenState) Spec() TweenSpec {
	return TweenSpec{
		Duration:  t.duration,
		Delay:     t.delay,
		Bezier:    t.bezier,
		Repeat:    t.repeat,
		MaxFPS:    t.maxFPS,
		CurveKind: t.curveKind,
		Cadence:   t.cadence,
		Reverse:   t.reverse,
		Instant:   t.instant,
	}
}

// Snap immediately settles t at val and stops it.
func (t *TweenState) Snap(val float32) {
	v := sanitizeFloat32(val)
	t.from, t.to, t.value, t.elapsed, t.accum, t.active, t.stepped = v, v, v, 0, 0, false, false
}

func (t *TweenState) evalCurve(u float64) float32 {
	if t.hasCurve {
		return evalCurveLUT(&t.curveLUT, u)
	}
	return evalTweenCurve(t.Spec(), u)
}

// Start begins a tween from->to with spec (pointer-free; custom spec.Curve is baked into a LUT).
func (t *TweenState) Start(from, to float32, spec TweenSpec) {
	t.from, t.to = sanitizeFloat32(from), sanitizeFloat32(to)
	t.duration, t.delay, t.bezier = spec.Duration, max(spec.Delay, 0), spec.Bezier
	t.repeat, t.maxFPS, t.curveKind, t.cadence = spec.Repeat, max(sanitizeFloat32(spec.MaxFPS), 0), spec.CurveKind, spec.Cadence
	t.reverse, t.instant, t.elapsed, t.accum, t.stepped = spec.Reverse, spec.Instant, 0, 0, false
	t.hasCurve = spec.Curve != nil
	if t.hasCurve {
		t.curveLUT = sampleCurveLUT(spec.Curve)
	}
	if spec.Instant || spec.Duration <= 0 {
		t.value, t.active = t.to, false
		return
	}
	if t.delay > 0 {
		t.value = t.from
	} else {
		t.value = lerpF32(t.from, t.to, t.evalCurve(0))
	}
	t.active = true
}

// IsAmbientPaced reports whether t is actively running under an explicit ambient FPS cap.
func (t *TweenState) IsAmbientPaced() bool { return t.active && t.Spec().EffectiveFPS() > 0 }

// NextWake returns the delay until t's next value change: (0, true) when
// continuously animating at native display refresh, (delay, true) while waiting
// out Delay, holding a discrete CurveStep plateau, or pacing an EffectiveFPS()
// capped tween, and (0, false) when settled.
func (t *TweenState) NextWake() (time.Duration, bool) {
	if !t.active {
		return 0, false
	}
	if t.elapsed < t.delay {
		return t.delay - t.elapsed, true
	}
	if !t.hasCurve && t.curveKind == CurveStep && t.duration > 0 {
		half := t.duration / 2
		if half <= 0 {
			return 0, true
		}
		remInCycle := (t.elapsed - t.delay) % t.duration
		if remInCycle < half {
			return half - remInCycle, true
		}
		return t.duration - remInCycle, true
	}
	if fps := t.Spec().EffectiveFPS(); fps > 0 {
		period := time.Duration(float64(time.Second) / float64(fps))
		if period > 0 {
			rem := period
			if t.stepped {
				rem = period - t.accum
				if rem <= 0 {
					return 0, true
				}
			}
			if t.repeat >= 0 && t.duration > 0 {
				totalDur := time.Duration(1+t.repeat) * t.duration
				run := t.elapsed - t.delay
				if left := totalDur - run; left > 0 && left < rem {
					rem = left
				}
			}
			return rem, true
		}
	}
	return 0, true
}

// Step advances t by dt and reports whether Value changed.
func (t *TweenState) Step(dt time.Duration, reducedMotion bool) bool {
	return t.StepWithWall(dt, dt, reducedMotion)
}

// StepWithWall advances t using wallDT for sparse-scheduled holds (Delay and
// CurveStep plateaus) and clamped dt for continuous curve interpolation.
func (t *TweenState) StepWithWall(dt, wallDT time.Duration, reducedMotion bool) bool {
	if !t.active {
		return false
	}
	prev := t.value
	if reducedMotion || t.instant || t.duration <= 0 {
		if reducedMotion && t.repeat < 0 {
			t.value = t.from
		} else {
			t.value = t.to
		}
		t.active = false
		return t.value != prev
	}
	stepDT := dt
	if wallDT < dt {
		wallDT = dt
	}
	sp := t.Spec()
	if !t.hasCurve && t.curveKind == CurveStep {
		stepDT = wallDT
	} else if t.elapsed < t.delay && wallDT > 0 {
		remDelay := t.delay - t.elapsed
		if wallDT <= remDelay {
			stepDT = wallDT
		} else {
			stepDT = remDelay + min(wallDT-remDelay, max(dt, 0))
		}
	} else if sp.EffectiveFPS() > 0 {
		stepDT = wallDT
	}
	if stepDT > 0 {
		t.elapsed += stepDT
	}
	if t.elapsed < t.delay {
		return false
	}
	run, dur := t.elapsed-t.delay, t.duration
	cycle, totalCycles := int(run/dur), 1+max(t.repeat, 0)
	if t.repeat >= 0 && cycle >= totalCycles {
		u := 1.0
		if t.reverse && totalCycles%2 == 0 {
			u = 0.0
		}
		t.value, t.active = lerpF32(t.from, t.to, t.evalCurve(u)), false
		return t.value != prev
	}
	if fps := sp.EffectiveFPS(); fps > 0 {
		period := time.Duration(float64(time.Second) / float64(fps))
		if period > 0 {
			if t.stepped {
				t.accum += stepDT
				if t.accum < period-500*time.Microsecond {
					return false
				}
				t.accum = max(t.accum-period, 0)
				if t.accum >= period {
					t.accum %= period
				}
			}
			t.stepped = true
		}
	}
	u := float64(run%dur) / float64(dur)
	if t.reverse && cycle%2 == 1 {
		u = 1.0 - u
	}
	t.value = lerpF32(t.from, t.to, t.evalCurve(u))
	return t.value != prev
}

// TransitionState is a pointer-free value-type retargetable choreography stepper.
type TransitionState struct {
	from, target, value, prevSpan            float32
	elapsed, dur, delay                      time.Duration
	bezier                                   [4]float32
	curveLUT                                 [curveLUTSize]float32
	hasCurve, instant, noProportionalReverse bool
	active, initialized                      bool
}

// NewTransitionState initializes a settled TransitionState at initial.
func NewTransitionState(initial float32) TransitionState {
	v := sanitizeFloat32(initial)
	return TransitionState{from: v, target: v, value: v, initialized: true}
}

// Value returns the current transition value.
func (tr *TransitionState) Value() float32 { return tr.value }

// Target returns the current transition target value.
func (tr *TransitionState) Target() float32 { return tr.target }

// Active reports whether tr is currently transitioning toward Target.
func (tr *TransitionState) Active() bool { return tr.active }

// Spec returns the non-closure TransitionSpec parameters currently configured on tr.
func (tr *TransitionState) Spec() TransitionSpec {
	return TransitionSpec{
		Duration:              tr.dur,
		Delay:                 tr.delay,
		Bezier:                tr.bezier,
		Instant:               tr.instant,
		NoProportionalReverse: tr.noProportionalReverse,
	}
}

// Initialized reports whether tr has been initialized via NewTransitionState, Snap, or SetTarget.
func (tr *TransitionState) Initialized() bool { return tr.initialized }

// Snap immediately settles tr at val and marks it initialized.
func (tr *TransitionState) Snap(val float32) {
	v := sanitizeFloat32(val)
	tr.from, tr.target, tr.value, tr.prevSpan, tr.elapsed, tr.active, tr.initialized = v, v, v, 0, 0, false, true
}

func (tr *TransitionState) setCurve(spec TransitionSpec) {
	tr.bezier, tr.hasCurve = spec.Bezier, spec.Curve != nil
	if tr.hasCurve {
		tr.curveLUT = sampleCurveLUT(spec.Curve)
	}
}

// SetTarget retargets tr to target with proportional reverse scaling when interrupted.
func (tr *TransitionState) SetTarget(target float32, spec TransitionSpec) {
	target, spec = sanitizeFloat32(target), sanitizeTransitionSpec(spec)
	if !tr.initialized {
		tr.from, tr.target, tr.value, tr.prevSpan, tr.elapsed, tr.dur, tr.delay, tr.instant, tr.noProportionalReverse, tr.active, tr.initialized = target, target, target, 0, 0, 0, spec.Delay, spec.Instant, spec.NoProportionalReverse, false, true
		tr.setCurve(spec)
		return
	}
	if spec.Instant || spec.Duration <= 0 {
		tr.from, tr.target, tr.value, tr.prevSpan, tr.elapsed, tr.dur, tr.delay, tr.instant, tr.noProportionalReverse, tr.active = target, target, target, 0, 0, 0, 0, spec.Instant, spec.NoProportionalReverse, false
		tr.setCurve(spec)
		return
	}
	if tr.target == target && tr.active {
		return
	}
	dur := reverseDuration(spec, tr.active, tr.prevSpan, tr.value, target)
	tr.prevSpan = target - tr.value
	tr.from, tr.target, tr.elapsed, tr.dur, tr.delay, tr.instant, tr.noProportionalReverse = tr.value, target, 0, dur, spec.Delay, spec.Instant, spec.NoProportionalReverse
	tr.setCurve(spec)
	tr.active = math.Abs(float64(tr.prevSpan)) > 1e-6
	if !tr.active {
		tr.value = target
	}
}

// NextWake returns the delay until tr's next value change: (0, true) when
// actively interpolating at display rate, (delay, true) while waiting out
// Delay, and (0, false) when settled.
func (tr *TransitionState) NextWake() (time.Duration, bool) {
	if !tr.active {
		return 0, false
	}
	if tr.elapsed < tr.delay {
		return tr.delay - tr.elapsed, true
	}
	return 0, true
}

// Step advances tr by dt and reports whether Value changed.
func (tr *TransitionState) Step(dt time.Duration, reducedMotion bool) bool {
	return tr.StepWithWall(dt, dt, reducedMotion)
}

// StepWithWall advances tr using wallDT to consume Delay and clamped dt for
// active curve interpolation.
func (tr *TransitionState) StepWithWall(dt, wallDT time.Duration, reducedMotion bool) bool {
	if !tr.active {
		return false
	}
	prev := tr.value
	if reducedMotion || tr.instant || tr.dur <= 0 {
		tr.value, tr.active = tr.target, false
		return tr.value != prev
	}
	if wallDT < dt {
		wallDT = dt
	}
	stepDT := dt
	if tr.elapsed < tr.delay && wallDT > 0 {
		remDelay := tr.delay - tr.elapsed
		if wallDT <= remDelay {
			stepDT = wallDT
		} else {
			stepDT = remDelay + min(wallDT-remDelay, max(dt, 0))
		}
	}
	if stepDT > 0 {
		tr.elapsed += stepDT
	}
	if tr.elapsed < tr.delay {
		return false
	}
	if run := tr.elapsed - tr.delay; run >= tr.dur {
		tr.value, tr.active = tr.target, false
	} else if u := float64(run) / float64(tr.dur); tr.hasCurve {
		tr.value = lerpF32(tr.from, tr.target, evalCurveLUT(&tr.curveLUT, u))
	} else {
		tr.value = lerpF32(tr.from, tr.target, evalTransitionCurve(tr.Spec(), u))
	}
	return tr.value != prev
}

func lerpF32(a, b, t float32) float32 { return a + (b-a)*t }
