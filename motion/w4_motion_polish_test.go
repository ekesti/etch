package motion

import (
	"math"
	"testing"
	"time"
)

func TestRT21TweenExtremeMaxFPSNoPanicAndNegativeDelaySanitized(t *testing.T) {
	for _, maxFPS := range []float32{1e12, float32(math.Inf(1)), float32(math.NaN())} {
		var tw TweenState
		tw.Start(0, 100, TweenSpec{
			Duration: 200 * time.Millisecond,
			Delay:    -50 * time.Millisecond,
			MaxFPS:   maxFPS,
		})
		if tw.delay != 0 {
			t.Fatalf("negative delay not clamped to 0: got %v", tw.delay)
		}
		// Step multiple times — must never divide-by-zero panic.
		for i := range 20 {
			tw.StepWithWall(16*time.Millisecond, 16*time.Millisecond, false)
			if i == 0 && tw.Value() < 0 {
				t.Fatalf("unexpected negative tween value %v", tw.Value())
			}
		}
		if tw.Active() {
			t.Fatalf("expected tween with MaxFPS=%v to finish after 320ms", maxFPS)
		}
		if tw.Value() != 100 {
			t.Fatalf("final tween value = %v, want 100", tw.Value())
		}
	}
}

func TestRT21SpringZeroDampingSettles(t *testing.T) {
	sp := NewSpringState(0, SpringSpec{Stiffness: 400}) // Damping omitted (0)
	sp.SetTarget(100, SpringSpec{Stiffness: 400})
	for range 240 {
		sp.Step(16*time.Millisecond, false)
		if !sp.Active() {
			break
		}
	}
	if sp.Active() {
		t.Fatalf("undamped SpringSpec{Stiffness: 400} never settled: value=%v", sp.Value())
	}
	if sp.Value() != 100 {
		t.Fatalf("settled spring value = %v, want 100", sp.Value())
	}
}
