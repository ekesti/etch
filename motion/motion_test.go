package motion

import (
	"math"
	"reflect"
	"testing"
	"time"

	"ekesti.dev/etch/sys/input"
)

func assertZeroPointers(t *testing.T, v any, name string) {
	t.Helper()
	var check func(reflect.Type, string)
	check = func(typ reflect.Type, path string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.UnsafePointer, reflect.Func, reflect.Interface, reflect.Map, reflect.Chan, reflect.Slice, reflect.String:
			t.Fatalf("%s.%s contains Go pointer kind %s", name, path, typ.Kind())
		case reflect.Struct:
			for i := range typ.NumField() {
				f := typ.Field(i)
				check(f.Type, path+"."+f.Name)
			}
		case reflect.Array:
			check(typ.Elem(), path+"[]")
		}
	}
	check(reflect.TypeOf(v), name)
}

func TestMotionStatesZeroPointers(t *testing.T) {
	assertZeroPointers(t, SpringState{}, "SpringState")
	assertZeroPointers(t, TweenState{}, "TweenState")
	assertZeroPointers(t, TransitionState{}, "TransitionState")
}

func TestSpringRK4SettleAndRetarget(t *testing.T) {
	const dt120 = time.Second / 120
	s := NewSpringState(0, SpringSnappy())
	s.SetTarget(100, SpringSnappy().ForDIP())
	if !s.Active() {
		t.Fatal("expected active spring")
	}
	for range 120 {
		s.Step(dt120, false)
	}
	if s.Active() || math.Abs(s.Value()-100) > 1e-4 {
		t.Fatalf("expected settled at 100, got val=%v active=%v", s.Value(), s.Active())
	}

	// Late turn reverses velocity cleanly.
	s.Snap(0)
	s.SetTarget(100, SpringSnappy().ForDIP())
	for range 10 {
		s.Step(dt120, false)
	}
	if !(s.Velocity() > 0) {
		t.Fatalf("expected positive velocity mid-flight, got %v", s.Velocity())
	}
	s.SetTarget(-100, SpringSnappy().ForDIP())
	if s.Velocity() != 0 {
		t.Fatalf("expected RetargetLateTurn to reset opposing velocity, got %v", s.Velocity())
	}

	// ReducedMotion snaps immediately.
	s.Step(dt120, true)
	if s.Active() || s.Value() != -100 {
		t.Fatalf("expected reduced-motion snap to -100, got val=%v active=%v", s.Value(), s.Active())
	}
}

func TestTweenAndTransition(t *testing.T) {
	var tw TweenState
	tw.Start(10, 110, TweenSpec{Duration: 100 * time.Millisecond, Bezier: EaseStandard(), Repeat: 1, Reverse: true})
	tw.Step(50*time.Millisecond, false)
	if tw.Value() <= 10 || tw.Value() >= 110 {
		t.Fatalf("expected intermediate tween value, got %v", tw.Value())
	}
	tw.Step(200*time.Millisecond, false)
	if tw.Active() || tw.Value() != 10 {
		t.Fatalf("expected ping-pong repeat=1 to end at From=10, got val=%v active=%v", tw.Value(), tw.Active())
	}

	var tr TransitionState
	tr.SetTarget(0, DefaultTransitionSpec())
	tr.SetTarget(100, TransitionSpec{Duration: 200 * time.Millisecond, Bezier: EaseInOut()})
	tr.Step(50*time.Millisecond, false)
	mid := tr.Value()
	tr.SetTarget(0, TransitionSpec{Duration: 200 * time.Millisecond, Bezier: EaseInOut()})
	if tr.Spec().Duration >= 200*time.Millisecond {
		t.Fatalf("expected proportional reverse scaling < 200ms from mid=%v, got %v", mid, tr.Spec().Duration)
	}
	tr.Step(tr.Spec().Duration, false)
	if tr.Active() || tr.Value() != 0 {
		t.Fatalf("expected settled transition at 0, got val=%v active=%v", tr.Value(), tr.Active())
	}
}

func TestTweenCustomCurveRunsNonlinearly(t *testing.T) {
	var tw TweenState
	tw.Start(0, 100, TweenSpec{
		Duration: 200 * time.Millisecond,
		Curve:    func(u float32) float32 { return u * u * u },
	})
	if !tw.Active() {
		t.Fatal("expected active custom-curve tween")
	}
	// At u=0.5, u^3 = 0.125 -> Value == 12.5 (linear would be 50).
	tw.Step(100*time.Millisecond, false)
	if math.Abs(float64(tw.Value()-12.5)) > 0.05 {
		t.Fatalf("custom TweenSpec.Curve midpoint = %v, want 12.5", tw.Value())
	}
	tw.Step(100*time.Millisecond, false)
	if tw.Active() || math.Abs(float64(tw.Value()-100)) > 1e-4 {
		t.Fatalf("expected settled custom-curve tween at 100, got val=%v active=%v", tw.Value(), tw.Active())
	}
}

func TestScrollRubberBandAndBounce(t *testing.T) {
	const dt120 = time.Second / 120
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})
	if !sc.ApplyWheel(-100, true, input.ScrollPhaseChanged) {
		t.Fatal("expected overscroll change")
	}
	if sc.Offset() >= 0 || sc.Offset() <= -100 {
		t.Fatalf("expected rubber-band compression in (-100, 0), got %v", sc.Offset())
	}
	if !sc.ApplyWheel(0, true, input.ScrollPhaseEnded) || !sc.Bouncing() {
		t.Fatal("expected bounceback on finger release")
	}
	for range 120 {
		sc.Step(dt120, false)
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected settled scroll bounce at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// Discrete wheel smoothing + SnapInterval.
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400, SnapInterval: 100})
	sc.ApplyWheel(140, false, input.ScrollPhaseNone)
	if sc.Target() != 100 {
		t.Fatalf("expected SnapInterval target=100, got %v", sc.Target())
	}
	allocs := testing.AllocsPerRun(50, func() {
		sc.Step(dt120, false)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs in ScrollState.Step, got %.1f", allocs)
	}
}

func TestTweenCadenceAmbientPacing(t *testing.T) {
	var tw TweenState
	const dt = 8333 * time.Microsecond // 120 Hz tick
	tw.Start(0, 1, TweenSpec{Duration: 1200 * time.Millisecond, Repeat: -1, Cadence: CadenceAmbient, CurveKind: CurveCosine})
	changed := 0
	for range 120 {
		if tw.Step(dt, false) {
			changed++
		}
	}
	// At 30 Hz under 120 Hz ticks over 1s, expect ~30 updates (+/-2), well below 120.
	if changed < 25 || changed > 35 {
		t.Fatalf("CadenceAmbient 120Hz step changed=%d times in 1s, want ~30", changed)
	}
	// Elapsed time still tracks full duration cleanly without drift (~5/6 of 1200ms cycle).
	if tw.elapsed < 995*time.Millisecond || tw.elapsed > 1005*time.Millisecond {
		t.Fatalf("Elapsed drifted under ambient cadence: got %v", tw.elapsed)
	}
}

func TestTransitionSpecPreservesBezierAndCustomCurve(t *testing.T) {
	// CubicBezier (EaseOutCubic) must evaluate non-linearly at midpoint u=0.5.
	var tr TransitionState
	tr.SetTarget(0, DefaultTransitionSpec())
	eoc := EaseOutCubic()
	tr.SetTarget(100, TransitionSpec{Duration: 200 * time.Millisecond, Bezier: eoc})
	tr.Step(100*time.Millisecond, false)
	wantBezier := float32(solveCubicBezier(float64(eoc[0]), float64(eoc[1]), float64(eoc[2]), float64(eoc[3]), 0.5)) * 100
	if math.Abs(float64(tr.Value()-wantBezier)) > 0.05 || math.Abs(float64(tr.Value()-50)) < 10 {
		t.Fatalf("Bezier EaseOutCubic midpoint = %v, want ~%v (non-linear != 50)", tr.Value(), wantBezier)
	}

	// Custom Curve func(u)=u^3 must be preserved without degrading to linear (0.5^3 = 0.125 -> 12.5).
	var trCurve TransitionState
	trCurve.SetTarget(0, TransitionSpec{})
	trCurve.SetTarget(100, TransitionSpec{
		Duration: 200 * time.Millisecond,
		Curve:    func(u float32) float32 { return u * u * u },
	})
	trCurve.Step(100*time.Millisecond, false)
	if math.Abs(float64(trCurve.Value()-12.5)) > 0.05 {
		t.Fatalf("custom Curve midpoint = %v, want 12.5", trCurve.Value())
	}
	trCurve.Step(100*time.Millisecond, false)
	if trCurve.Active() || trCurve.Value() != 100 {
		t.Fatalf("expected settled custom curve at 100, got val=%v active=%v", trCurve.Value(), trCurve.Active())
	}
}

func TestSpringVelocityEpsScalesWithOmegaAndForDIP(t *testing.T) {
	dip := SpringSnappy().ForDIP()
	if dip.SettleEps != 0.25 || dip.VelocityEps != 1.0 {
		t.Fatalf("ForDIP = (%v, %v), want (0.25, 1.0)", dip.SettleEps, dip.VelocityEps)
	}
	resolved := resolveSpringSpec(SpringSpec{Stiffness: 400, Damping: 40, Mass: 1, SettleEps: 0.25})
	// omega = sqrt(400/1) = 20 -> VelocityEps = 0.25 * 20 = 5.0
	if math.Abs(resolved.VelocityEps-5.0) > 1e-6 {
		t.Fatalf("omega-scaled VelocityEps = %v, want 5.0", resolved.VelocityEps)
	}
}

func TestTweenCurveStepAndSparseNextWake(t *testing.T) {
	var tw TweenState
	tw.Start(1, 0, TweenSpec{Duration: 1060 * time.Millisecond, Repeat: -1, CurveKind: CurveStep})
	if tw.Value() != 1 || !tw.Active() {
		t.Fatalf("initial CurveStep: val=%v active=%v, want 1, true", tw.Value(), tw.Active())
	}
	if d, ok := tw.NextWake(); !ok || d != 530*time.Millisecond {
		t.Fatalf("initial NextWake = (%v, %v), want (530ms, true)", d, ok)
	}

	// Early wake (500ms < 530ms): stays 1, reports remaining 30ms.
	if changed := tw.StepWithWall(16*time.Millisecond, 500*time.Millisecond, false); changed || tw.Value() != 1 {
		t.Fatalf("at 500ms: changed=%v val=%v, want false, 1", changed, tw.Value())
	}
	if d, ok := tw.NextWake(); !ok || d != 30*time.Millisecond {
		t.Fatalf("at 500ms NextWake = (%v, %v), want (30ms, true)", d, ok)
	}

	// Flip at 530ms: jumps to 0 and schedules next flip in 530ms.
	if changed := tw.StepWithWall(16*time.Millisecond, 30*time.Millisecond, false); !changed || tw.Value() != 0 {
		t.Fatalf("at 530ms: changed=%v val=%v, want true, 0", changed, tw.Value())
	}
	if d, ok := tw.NextWake(); !ok || d != 530*time.Millisecond {
		t.Fatalf("at 530ms NextWake = (%v, %v), want (530ms, true)", d, ok)
	}

	// Flip back at 1060ms: returns to 1.
	if changed := tw.StepWithWall(33*time.Millisecond, 530*time.Millisecond, false); !changed || tw.Value() != 1 {
		t.Fatalf("at 1060ms: changed=%v val=%v, want true, 1", changed, tw.Value())
	}

	// Reduced motion settles repeating CurveStep back to resting from=1.
	tw.StepWithWall(16*time.Millisecond, 530*time.Millisecond, false) // now 0
	if changed := tw.Step(16*time.Millisecond, true); !changed || tw.Value() != 1 || tw.Active() {
		t.Fatalf("reducedMotion: changed=%v val=%v active=%v, want true, 1, false", changed, tw.Value(), tw.Active())
	}
	if d, ok := tw.NextWake(); ok || d != 0 {
		t.Fatalf("settled NextWake = (%v, %v), want (0, false)", d, ok)
	}
}

func TestTransitionDelayNextWakeAndWallClock(t *testing.T) {
	var tr TransitionState
	tr.SetTarget(0, DefaultTransitionSpec())
	tr.SetTarget(100, TransitionSpec{Duration: 200 * time.Millisecond, Delay: 400 * time.Millisecond})

	if d, ok := tr.NextWake(); !ok || d != 400*time.Millisecond {
		t.Fatalf("initial delay NextWake = (%v, %v), want (400ms, true)", d, ok)
	}
	// Sleep full 400ms delay (clamped dt=16ms, wallDT=400ms): consumes delay cleanly, then enters continuous phase.
	tr.StepWithWall(16*time.Millisecond, 400*time.Millisecond, false)
	if d, ok := tr.NextWake(); !ok || d != 0 {
		t.Fatalf("post-delay NextWake = (%v, %v), want (0, true)", d, ok)
	}
	if tr.Value() != 0 || !tr.Active() {
		t.Fatalf("at delay boundary: val=%v active=%v, want 0, true", tr.Value(), tr.Active())
	}
}

func TestTweenAmbientNextWakeAndWallClock(t *testing.T) {
	var tw TweenState
	tw.Start(0, 100, TweenSpec{Duration: 1000 * time.Millisecond, Repeat: -1, MaxFPS: 5})
	const wantPeriod = 200 * time.Millisecond
	if d, ok := tw.NextWake(); !ok || d != wantPeriod {
		t.Fatalf("initial MaxFPS=5 NextWake = (%v, %v), want (%v, true)", d, ok, wantPeriod)
	}

	// Simulate sparse wake after 200ms with clamped 16ms dt: wallDT advances the 5Hz tween on schedule.
	if changed := tw.StepWithWall(16*time.Millisecond, wantPeriod, false); !changed {
		t.Fatalf("expected value change at 200ms wall wake, val=%v", tw.Value())
	}
	if math.Abs(float64(tw.Value()-20)) > 0.5 {
		t.Fatalf("at 200ms/1000ms val = %v, want ~20", tw.Value())
	}
	if d, ok := tw.NextWake(); !ok || d != wantPeriod {
		t.Fatalf("post-step NextWake = (%v, %v), want (%v, true)", d, ok, wantPeriod)
	}

	// Partial wake (50ms) does not emit a new sample and reports remaining 150ms.
	if changed := tw.StepWithWall(16*time.Millisecond, 50*time.Millisecond, false); changed {
		t.Fatalf("unexpected change at 50ms partial wake, val=%v", tw.Value())
	}
	if d, ok := tw.NextWake(); !ok || d != 150*time.Millisecond {
		t.Fatalf("partial wake NextWake = (%v, %v), want (150ms, true)", d, ok)
	}

	// Finite MaxFPS tween clamps its final wake to remaining total duration.
	var fin TweenState
	fin.Start(0, 100, TweenSpec{Duration: 300 * time.Millisecond, Repeat: 0, MaxFPS: 5})
	fin.StepWithWall(16*time.Millisecond, 200*time.Millisecond, false)
	if d, ok := fin.NextWake(); !ok || d != 100*time.Millisecond {
		t.Fatalf("finite tail NextWake = (%v, %v), want (100ms, true)", d, ok)
	}
	fin.StepWithWall(16*time.Millisecond, 100*time.Millisecond, false)
	if fin.Active() || fin.Value() != 100 {
		t.Fatalf("finite settled = (val=%v, active=%v), want (100, false)", fin.Value(), fin.Active())
	}
}

func TestSpringSetTargetClearsStickyInstant(t *testing.T) {
	s := NewSpringState(0, SpringSnappy())
	s.SetTarget(50, SpringSpec{Instant: true})
	if s.Active() || s.Value() != 50 {
		t.Fatalf("instant snap failed: val=%v active=%v", s.Value(), s.Active())
	}
	// Passing zero-value SpringSpec{} must clear sticky Instant and animate using preserved SpringSnappy params.
	s.SetTarget(100, SpringSpec{})
	if !s.Active() || s.Value() == 100 {
		t.Fatalf("expected non-instant animation after Instant:true, got val=%v active=%v", s.Value(), s.Active())
	}
	if s.Spec().Instant {
		t.Fatal("expected s.Spec().Instant == false after non-instant SetTarget")
	}
	if s.Spec().Stiffness != SpringSnappy().Stiffness {
		t.Fatalf("expected preserved stiffness %v, got %v", SpringSnappy().Stiffness, s.Spec().Stiffness)
	}
}

func TestTransitionReentryAndInstantSnap(t *testing.T) {
	tr := NewTransitionState(0)
	tr.SetTarget(100, TransitionSpec{Duration: 200 * time.Millisecond})
	tr.Step(50*time.Millisecond, false)
	if !tr.Active() || tr.Value() <= 0 || tr.Value() >= 100 {
		t.Fatalf("mid-flight transition unexpected: val=%v active=%v", tr.Value(), tr.Active())
	}
	// Calling SetTarget with the same active target + Instant:true must snap immediately.
	tr.SetTarget(100, TransitionSpec{Instant: true})
	if tr.Active() || tr.Value() != 100 {
		t.Fatalf("Instant snap on active target failed: val=%v active=%v", tr.Value(), tr.Active())
	}
	// Re-entering a new non-instant transition after instant snap must animate cleanly with full duration.
	tr.SetTarget(0, TransitionSpec{Duration: 200 * time.Millisecond})
	if !tr.Active() || tr.Spec().Duration != 200*time.Millisecond {
		t.Fatalf("re-entry after instant snap: active=%v dur=%v, want true, 200ms", tr.Active(), tr.Spec().Duration)
	}
}
