package motion

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/sys/input"
)

func TestScrollDirectOverscrollLiftVelocity(t *testing.T) {
	const dt120 = time.Second / 120
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})

	sc.ApplyWheelEvent(0, true, input.ScrollPhaseBegan, input.ScrollPhaseNone, 10*time.Millisecond)
	sc.ApplyWheelEvent(-25, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 26*time.Millisecond)
	sc.ApplyWheelEvent(-25, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 42*time.Millisecond)
	sc.ApplyWheelEvent(-25, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 58*time.Millisecond)
	pulled := sc.Offset()
	if pulled >= 0 {
		t.Fatalf("expected negative overscroll offset, got %v", pulled)
	}

	if !sc.ApplyWheelEvent(0, true, input.ScrollPhaseEnded, input.ScrollPhaseNone, 66*time.Millisecond) {
		t.Fatal("expected bounceback to activate on finger lift")
	}
	if !sc.Bouncing() || sc.Velocity() >= -50 {
		t.Fatalf("expected bounce with negative release velocity, got bouncing=%v vel=%v", sc.Bouncing(), sc.Velocity())
	}
	for range 120 {
		sc.Step(dt120, false)
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected settled at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}
}

func TestScrollMomentumBoundaryCaptureNoInfiniteStretch(t *testing.T) {
	const dt120 = time.Second / 120
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})
	sc.Snap(30)

	// Momentum approaches boundary and crosses 0.
	sc.ApplyWheelEvent(-15, true, input.ScrollPhaseNone, input.ScrollPhaseChanged, 16*time.Millisecond)
	sc.ApplyWheelEvent(-40, true, input.ScrollPhaseNone, input.ScrollPhaseChanged, 32*time.Millisecond)
	if !sc.Bouncing() {
		t.Fatal("expected boundary hit during momentum to launch bounce-back")
	}
	if sc.Velocity() >= 0 {
		t.Fatalf("expected negative arrival velocity on MinOffset impact, got %v", sc.Velocity())
	}

	// Step and continue feeding outward OS momentum ticks: rubber band must NOT keep stretching indefinitely.
	var minOff float32
	for i := range 60 {
		sc.Step(dt120, false)
		if sc.Offset() < minOff {
			minOff = sc.Offset()
		}
		sc.ApplyWheelEvent(-35, true, input.ScrollPhaseNone, input.ScrollPhaseChanged, time.Duration(48+i*8)*time.Millisecond)
	}
	if minOff >= 0 {
		t.Fatalf("expected visible elastic overshoot past 0 on momentum hit, got minOff=%v", minOff)
	}
	lim := float32(sc.overscrollLim())
	if -minOff > lim {
		t.Fatalf("overshoot %v exceeded limit %v", -minOff, lim)
	}
	// Bounce should already be recovering/settled despite continued momentum events.
	for range 120 {
		sc.Step(dt120, false)
	}
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseNone, input.ScrollPhaseEnded, 2*time.Second)
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected bounce-back settled at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}
}

func TestScrollMomentumAlreadyOverscrolledDoesNotStretch(t *testing.T) {
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})
	sc.ApplyWheelEvent(-40, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 16*time.Millisecond)
	pulled := sc.Offset()
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseEnded, input.ScrollPhaseNone, 24*time.Millisecond)

	// Outward momentum right after finger lift must not stretch further past pulled.
	for i := range 20 {
		sc.ApplyWheelEvent(-50, true, input.ScrollPhaseNone, input.ScrollPhaseChanged, time.Duration(32+i*8)*time.Millisecond)
	}
	if sc.Offset() < pulled-0.01 {
		t.Fatalf("outward momentum stretched overscroll from %v to %v", pulled, sc.Offset())
	}
}

func TestScrollRapidRegrabCancelsBounceAndClearsVelocity(t *testing.T) {
	const dt60 = time.Second / 60
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})
	sc.ApplyWheelEvent(-60, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 16*time.Millisecond)
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseEnded, input.ScrollPhaseNone, 24*time.Millisecond)
	sc.Step(dt60, false)
	if !sc.Bouncing() || sc.Velocity() == 0 {
		t.Fatalf("expected active bounce with non-zero velocity, got bouncing=%v vel=%v", sc.Bouncing(), sc.Velocity())
	}
	// Rapid re-grab begins new direct gesture.
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseBegan, input.ScrollPhaseNone, 40*time.Millisecond)
	if sc.Bouncing() || sc.Velocity() != 0 {
		t.Fatalf("expected re-grab to cancel bounce & zero velocity, got bouncing=%v vel=%v", sc.Bouncing(), sc.Velocity())
	}
	// Even without Began, direct delta during bounce cancels bounce & zeroes stale velocity.
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseEnded, input.ScrollPhaseNone, 48*time.Millisecond)
	sc.Step(dt60, false)
	sc.ApplyWheelEvent(5, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 64*time.Millisecond)
	if sc.Bouncing() || sc.Velocity() != 0 {
		t.Fatalf("expected direct delta re-grab to cancel bounce & zero velocity, got bouncing=%v vel=%v", sc.Bouncing(), sc.Velocity())
	}
}

func TestScrollDiscreteWheelReversalAndImmediateOnset(t *testing.T) {
	const dt60 = time.Second / 60
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})

	if !sc.ApplyWheelEvent(100, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 16*time.Millisecond) {
		t.Fatal("expected discrete wheel to activate smoothing")
	}
	// Immediate onset matching Evil MyGo wheelSlow=100ms: first 16.67ms frame moves ~15.35 DIP of a 100 DIP notch.
	sc.Step(dt60, false)
	afterFirst := sc.Offset()
	wantFirst := float32(100 * (1 - math.Exp(-dt60.Seconds()/0.1)))
	if math.Abs(float64(afterFirst-wantFirst)) > 0.05 {
		t.Fatalf("first frame offset = %v, want ~%v (wheelSlow=100ms)", afterFirst, wantFirst)
	}

	// Reverse wheel mid-flight: must cancel remaining positive travel instead of adding to stale Target=100.
	sc.ApplyWheelEvent(-40, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 32*time.Millisecond)
	if sc.Target() >= afterFirst {
		t.Fatalf("expected reversal target < current offset %v, got target=%v", afterFirst, sc.Target())
	}
	wantTarget := max(afterFirst-40, 0)
	if math.Abs(float64(sc.Target()-wantTarget)) > 0.01 {
		t.Fatalf("reversal target = %v, want %v", sc.Target(), wantTarget)
	}
}

func TestScrollWheelSpringMatchesEvilMyGoCurveAndSettles(t *testing.T) {
	// Reference formula from evil-mygo/ui/wheel_spring.go (wheelSlow=100ms, wheelTake=25ms).
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
	if !sc.ApplyWheelEvent(100, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0) {
		t.Fatal("expected discrete wheel to activate smoothing")
	}

	checkpoints := []struct {
		at   time.Duration
		want float64
	}{
		{16 * time.Millisecond, 100 * (1 - math.Exp(-0.016/0.1))},
		{50 * time.Millisecond, 100 * (1 - math.Exp(-0.050/0.1))},
		{100 * time.Millisecond, 100 * (1 - math.Exp(-0.100/0.1))},
		{200 * time.Millisecond, 100 * (1 - math.Exp(-0.200/0.1))},
	}
	var elapsed time.Duration
	for _, cp := range checkpoints {
		sc.Step(cp.at-elapsed, false)
		elapsed = cp.at
		if diff := math.Abs(float64(sc.Offset()) - cp.want); diff > 0.05 {
			t.Fatalf("at %v: offset=%.4f, want=%.4f (diff=%.4f)", cp.at, sc.Offset(), cp.want, diff)
		}
		if !sc.WheelSmoothing() {
			t.Fatalf("at %v: expected still smoothing", cp.at)
		}
	}

	// Step to settle (<= 0.25 DIP & <= 8 DIP/s).
	for range 120 {
		if !sc.Step(time.Second/120, false) {
			break
		}
	}
	if sc.WheelSmoothing() || sc.Active() || sc.Offset() != 100 || sc.Velocity() != 0 {
		t.Fatalf("expected settled at 100 with vel=0, got off=%v vel=%v active=%v", sc.Offset(), sc.Velocity(), sc.Active())
	}
}

func TestScrollWheelSpringVelocityContinuityAndBounceCarry(t *testing.T) {
	// Rapid same-direction notches preserve velocity continuity and accumulate target.
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
	sc.ApplyWheelEvent(100, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
	sc.Step(16*time.Millisecond, false)
	midOff, midVel := sc.Offset(), sc.Velocity()
	if midVel <= 0 {
		t.Fatalf("expected positive velocity mid-glide, got %v", midVel)
	}
	sc.ApplyWheelEvent(100, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 16*time.Millisecond)
	if sc.Target() != 200 {
		t.Fatalf("expected accumulated target=200, got %v", sc.Target())
	}
	wantGlide := (200 - midOff) / 0.1
	if math.Abs(float64(sc.Velocity()-wantGlide)) > 0.5 {
		t.Fatalf("expected glide velocity ~%v after second notch, got %v", wantGlide, sc.Velocity())
	}

	// Wheel notch in same direction as active bounce carries velocity and decays via wheelTake (25ms) without overshoot.
	var bsc ScrollState
	bsc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
	bsc.Snap(-20)
	bsc.startBounce()
	bsc.velocity = 1200 // rebounding downward toward 0
	bsc.ApplyWheelEvent(40, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
	if !bsc.WheelSmoothing() || bsc.Bouncing() {
		t.Fatalf("expected bounce to hand off into wheel smoothing, got wheel=%v bouncing=%v", bsc.WheelSmoothing(), bsc.Bouncing())
	}
	// Remaining is 40 (glide=400 < carried=1200, limit=40/0.025=1600), so carried velocity 1200 is kept!
	if math.Abs(float64(bsc.Velocity()-1200)) > 0.5 {
		t.Fatalf("expected carried bounce velocity 1200, got %v", bsc.Velocity())
	}
	// Compare first 16ms step against exact 2-time-constant formula.
	slow, quick := -1/0.1, -1/0.025
	x0, v0 := float64(-40), float64(1200)
	b := (v0 - slow*x0) / (quick - slow)
	a := x0 - b
	wantOff := float32(20 + a*math.Exp(slow*0.016) + b*math.Exp(quick*0.016))
	bsc.Step(16*time.Millisecond, false)
	if math.Abs(float64(bsc.Offset()-wantOff)) > 0.05 {
		t.Fatalf("bounce-carry 16ms offset = %v, want ~%v", bsc.Offset(), wantOff)
	}
	for range 120 {
		bsc.Step(time.Second/120, false)
		if bsc.Offset() > bsc.Target()+0.001 {
			t.Fatalf("wheel spring overshot target %v with offset %v", bsc.Target(), bsc.Offset())
		}
	}

	// Opposing wheel notch during bounce drops old bounce velocity and answers immediately.
	var rsc ScrollState
	rsc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
	rsc.Snap(100)
	rsc.AnimateTo(500)
	rsc.Step(16*time.Millisecond, false)
	posBefore := rsc.Offset()
	if rsc.Velocity() <= 0 {
		t.Fatalf("expected positive animation velocity before opposing notch, got %v", rsc.Velocity())
	}
	rsc.ApplyWheelEvent(-40, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 16*time.Millisecond)
	if rsc.Target() >= posBefore || rsc.Velocity() >= 0 {
		t.Fatalf("expected opposing notch to reverse immediately: pos=%v target=%v vel=%v", posBefore, rsc.Target(), rsc.Velocity())
	}

	// Zero-delta discrete event must not cancel an active bounce.
	var zsc ScrollState
	zsc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
	zsc.AnimateTo(300)
	if !zsc.ApplyWheelEvent(0, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0) || !zsc.Bouncing() {
		t.Fatalf("expected zero-delta discrete event to preserve active bounce, got bouncing=%v", zsc.Bouncing())
	}
}

func TestScrollPreciseCatchBouncePreservesGestureVelocityHandoff(t *testing.T) {
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})
	sc.ApplyWheelEvent(-60, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 16*time.Millisecond)
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseEnded, input.ScrollPhaseNone, 24*time.Millisecond)
	for range 30 {
		sc.Step(time.Second/60, false)
		if sc.Velocity() > 0 {
			break
		}
	}
	if !sc.Bouncing() || sc.Velocity() <= 0 {
		t.Fatalf("expected active positive bounce velocity, got bouncing=%v vel=%v", sc.Bouncing(), sc.Velocity())
	}
	priorVel := sc.Velocity()
	// Catch bounce mid-return moving in the same direction (without Began).
	offBefore := sc.Offset()
	sc.ApplyWheelEvent(2, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 50*time.Millisecond)
	if sc.Bouncing() || sc.Velocity() != 0 {
		t.Fatalf("expected direct touch catch to clear active bounce & spring velocity, got bouncing=%v vel=%v", sc.Bouncing(), sc.Velocity())
	}
	// gestVel should blend prior bounce velocity instead of cold-jumping to inst = dOff*60.
	inst := (sc.Offset() - offBefore) * 60
	wantGest := priorVel + (inst-priorVel)*0.5
	if math.Abs(float64(sc.gestVel-wantGest)) > 0.5 {
		t.Fatalf("gestVel = %v, want blended %v (prior=%v inst=%v)", sc.gestVel, wantGest, priorVel, inst)
	}
	if !sc.hasEventTime || sc.lastEventTime != 50*time.Millisecond {
		t.Fatalf("expected hasEventTime=true at 50ms, got %v %v", sc.hasEventTime, sc.lastEventTime)
	}
}

func TestScrollAnimateToSpecHonorsSpring(t *testing.T) {
	const dt120 = time.Second / 120
	var fast, slow ScrollState
	spec := ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400}
	fast.Configure(spec)
	slow.Configure(spec)

	fast.AnimateToSpec(400, SpringSpec{Stiffness: 600, Damping: 48, Mass: 1})
	slow.AnimateToSpec(400, SpringSpec{Stiffness: 80, Damping: 18, Mass: 1})
	for range 12 {
		fast.Step(dt120, false)
		slow.Step(dt120, false)
	}
	if !(fast.Offset() > slow.Offset()+80) {
		t.Fatalf("expected stiff spring to lead gentle spring significantly, got fast=%v slow=%v", fast.Offset(), slow.Offset())
	}

	// Instant spec snaps immediately.
	slow.AnimateToSpec(250, SpringSpec{Instant: true})
	if slow.Active() || slow.Offset() != 250 {
		t.Fatalf("expected Instant AnimateToSpec to snap to 250, got off=%v active=%v", slow.Offset(), slow.Active())
	}
}

func TestScrollWheelOverscrollDefaultFalseStillClamps(t *testing.T) {
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400})

	// At MinOffset, outward discrete notch must clamp to 0 and stay inactive.
	if sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0) {
		t.Fatal("expected WheelOverscroll:false at MinOffset to clamp without activating")
	}
	if sc.Offset() != 0 || sc.Active() {
		t.Fatalf("expected offset=0 active=false, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// At MaxOffset, outward discrete notch must clamp to 500 and stay inactive.
	sc.Snap(500)
	if sc.ApplyWheelEvent(99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0) {
		t.Fatal("expected WheelOverscroll:false at MaxOffset to clamp without activating")
	}
	if sc.Offset() != 500 || sc.Active() {
		t.Fatalf("expected offset=500 active=false, got off=%v active=%v", sc.Offset(), sc.Active())
	}
}

func TestScrollWheelOverscrollSingleNotchPeaksFastAndSettles(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	for _, tc := range []struct {
		name      string
		minOff    float32
		maxOff    float32
		startOff  float32
		delta     float32
		sign      float32
		edge      float32
		vp        float32
		wantPeak  float32
		maxPeakFr int
		maxSetFr  int
	}{
		{name: "top", minOff: 0, maxOff: 1000, startOff: 0, delta: -99, sign: -1, edge: 0, vp: 600, wantPeak: 10, maxPeakFr: 7, maxSetFr: 31},
		{name: "bottom", minOff: 0, maxOff: 1000, startOff: 1000, delta: 99, sign: 1, edge: 1000, vp: 600, wantPeak: 10, maxPeakFr: 7, maxSetFr: 31},
		{name: "bidirectional_neg_min", minOff: -500, maxOff: 500, startOff: -500, delta: -99, sign: -1, edge: -500, vp: 400, wantPeak: 10, maxPeakFr: 7, maxSetFr: 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sc ScrollState
			sc.Configure(ScrollSpec{MinOffset: tc.minOff, MaxOffset: tc.maxOff, ViewportSize: tc.vp, WheelOverscroll: true})
			sc.Snap(tc.startOff)
			if !sc.ApplyWheelEvent(tc.delta, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0) {
				t.Fatal("expected outward wheel notch to activate overscroll")
			}

			var peak float32
			peakFrame := 0
			settledFrame := -1
			wheelLim := float32(sc.overscrollLim() * wheelEdgeExtent)
			for f := 1; f <= 45; f++ {
				sc.Step(dt16, false)
				disp := (sc.Offset() - tc.edge) * tc.sign
				if disp < -0.01 {
					t.Fatalf("frame %d overshot back across edge: offset=%v edge=%v", f, sc.Offset(), tc.edge)
				}
				if disp > wheelLim+0.01 {
					t.Fatalf("frame %d exceeded wheelLim %v: disp=%v", f, wheelLim, disp)
				}
				if disp > peak {
					peak = disp
					peakFrame = f
				}
				if !sc.Active() && settledFrame < 0 {
					settledFrame = f
					break
				}
			}
			if peak < tc.wantPeak {
				t.Fatalf("single notch peak = %v DIPs, want >= %v", peak, tc.wantPeak)
			}
			if peakFrame > tc.maxPeakFr {
				t.Fatalf("single notch peaked late on frame %d (%dms), indicating sticky hang", peakFrame, peakFrame*16)
			}
			if settledFrame < 0 || settledFrame > tc.maxSetFr {
				t.Fatalf("single notch settled on frame %d (%dms), want <= %d frames", settledFrame, settledFrame*16, tc.maxSetFr)
			}
			if sc.Offset() != tc.edge || sc.Velocity() != 0 {
				t.Fatalf("expected settled at edge %v with vel=0, got off=%v vel=%v", tc.edge, sc.Offset(), sc.Velocity())
			}
		})
	}
}

func TestScrollWheelOverscrollRapidBurstsStayBoundedAndMonotonic(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	for _, notches := range []int{4, 10} {
		var sc ScrollState
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
		wheelLim := float32(sc.overscrollLim() * wheelEdgeExtent)

		var prevOver float32
		var peak float32
		// Fire notches every 32ms (< wheelEdgeRelease = 60ms): must build monotonically without bouncing mid-burst.
		for n := range notches {
			sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, time.Duration(n*32)*time.Millisecond)
			for range 2 {
				sc.Step(dt16, false)
				over := -sc.Offset()
				if over < prevOver-0.001 {
					t.Fatalf("%d-notch burst bounced backward mid-burst: prev=%v cur=%v", notches, prevOver, over)
				}
				if over > wheelLim+0.01 {
					t.Fatalf("%d-notch burst exceeded wheelLim %v: over=%v", notches, wheelLim, over)
				}
				prevOver = over
				if over > peak {
					peak = over
				}
			}
		}
		if peak <= 20 || peak > wheelLim+0.01 {
			t.Fatalf("%d-notch burst peak=%v, want in (20, %v]", notches, peak, wheelLim)
		}
		// After burst ends, must release and settle cleanly back to 0 within 500ms.
		settledFrame := -1
		for f := 1; f <= 45; f++ {
			sc.Step(dt16, false)
			over := -sc.Offset()
			if over > wheelLim+0.01 {
				t.Fatalf("post-burst frame %d exceeded wheelLim %v: over=%v", f, wheelLim, over)
			}
			if sc.Offset() > 0.01 {
				t.Fatalf("post-burst frame %d crossed past 0: offset=%v", f, sc.Offset())
			}
			if !sc.Active() {
				settledFrame = f
				break
			}
		}
		if settledFrame < 0 || settledFrame > 35 {
			t.Fatalf("%d-notch burst settled late on frame %d, off=%v", notches, settledFrame, sc.Offset())
		}
		if sc.Offset() != 0 {
			t.Fatalf("expected settled at 0, got %v", sc.Offset())
		}
	}
}

func TestScrollWheelOverscrollGlideIntoEdgeFromInBounds(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	for _, startOff := range []float32{25, 65} {
		var sc ScrollState
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
		sc.Snap(startOff)
		sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)

		var minOff float32 = startOff
		settled := false
		for range 60 {
			sc.Step(dt16, false)
			if sc.Offset() < minOff {
				minOff = sc.Offset()
			}
			if !sc.Active() {
				settled = true
				break
			}
		}
		if minOff >= -0.5 {
			t.Fatalf("startOff=%v expected smooth overscroll past 0, got minOff=%v", startOff, minOff)
		}
		if !settled || sc.Offset() != 0 {
			t.Fatalf("startOff=%v expected settled at 0, got settled=%v off=%v", startOff, settled, sc.Offset())
		}
	}
}

func TestScrollWheelOverscrollInwardReversalAndBounceCarry(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	// 1. Inward reversal while actively stretching outward retracts smoothly through 0 to full notch depth.
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
	sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
	sc.Step(dt16, false)
	sc.Step(dt16, false)
	if sc.Offset() >= -3 {
		t.Fatalf("expected active overscroll before reversal, got %v", sc.Offset())
	}
	sc.ApplyWheelEvent(80, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 32*time.Millisecond)
	if sc.Target() != 80 {
		t.Fatalf("expected inward reversal target=80 (full notch past edge), got %v", sc.Target())
	}
	prev := sc.Offset()
	for range 60 {
		sc.Step(dt16, false)
		if sc.Offset() < prev-0.001 {
			t.Fatalf("inward reversal moved backward: prev=%v cur=%v", prev, sc.Offset())
		}
		prev = sc.Offset()
		if !sc.Active() {
			break
		}
	}
	if sc.Active() || math.Abs(float64(sc.Offset()-80)) > 0.01 {
		t.Fatalf("expected inward reversal settled at 80, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// 2. Inward notch while returning on bounce spring preserves same-direction return velocity without braking.
	var rsc ScrollState
	rsc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
	rsc.Snap(-15)
	rsc.startWheelBounce()
	rsc.velocity = 900 // returning fast toward 0
	rsc.ApplyWheelEvent(40, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
	if !rsc.WheelSmoothing() || rsc.Bouncing() {
		t.Fatalf("expected wheel smoothing handoff, got wheel=%v bouncing=%v", rsc.WheelSmoothing(), rsc.Bouncing())
	}
	// Remaining is 15 + 40 = 55; glide = 550 < carried 900 <= bound 2200 -> carried 900 kept!
	if math.Abs(float64(rsc.Velocity()-900)) > 0.5 {
		t.Fatalf("expected carried return velocity ~900, got %v", rsc.Velocity())
	}
	for range 60 {
		rsc.Step(dt16, false)
		if !rsc.Active() {
			break
		}
	}
	if rsc.Active() || math.Abs(float64(rsc.Offset()-40)) > 0.01 {
		t.Fatalf("expected bounce-carry reversal settled at 40, got off=%v active=%v", rsc.Offset(), rsc.Active())
	}
}

func TestScrollWheelOverscrollRenewedOutwardCatchesReturn(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
	sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
	// Step until bouncing back with positive velocity.
	for range 12 {
		sc.Step(dt16, false)
		if sc.Bouncing() && sc.Velocity() > 10 && sc.Offset() < -2 {
			break
		}
	}
	if !sc.Bouncing() || sc.Velocity() <= 0 || sc.Offset() >= -2 {
		t.Fatalf("expected returning bounce before renewed notch, got bouncing=%v vel=%v off=%v", sc.Bouncing(), sc.Velocity(), sc.Offset())
	}
	beforeCatch := sc.Offset()
	sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 200*time.Millisecond)
	sc.Step(dt16, false)
	if sc.Offset() >= beforeCatch {
		t.Fatalf("expected renewed outward notch to catch returning edge and push outward: before=%v after=%v", beforeCatch, sc.Offset())
	}
	for range 45 {
		sc.Step(dt16, false)
		if !sc.Active() {
			break
		}
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected renewed catch to settle at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}
}

func TestScrollWheelOverscrollDoesNotSnapLargerTouchpadPull(t *testing.T) {
	const dt16 = 16 * time.Millisecond
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
	wheelLim := float32(sc.overscrollLim() * wheelEdgeExtent)

	// Pull far past wheelLim with touchpad (precise=true).
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseBegan, input.ScrollPhaseNone, 10*time.Millisecond)
	for i := range 6 {
		sc.ApplyWheelEvent(-60, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, time.Duration(20+i*10)*time.Millisecond)
	}
	pulled := sc.Offset()
	if -pulled <= wheelLim+10 {
		t.Fatalf("expected touchpad pull well beyond wheelLim %v, got offset=%v", wheelLim, pulled)
	}

	// Outward wheel notch must NOT snap offset down to -wheelLim.
	sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 90*time.Millisecond)
	if sc.Offset() != pulled {
		t.Fatalf("wheel notch snapped larger touchpad pull from %v to %v", pulled, sc.Offset())
	}
	sc.Step(dt16, false)
	if -sc.Offset() <= wheelLim {
		t.Fatalf("first step after wheel notch snapped touchpad pull from %v to %v (wheelLim=%v)", pulled, sc.Offset(), wheelLim)
	}
	for range 120 {
		sc.Step(dt16, false)
		if !sc.Active() {
			break
		}
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected smooth settle at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}
}

func TestScrollWheelOverscrollReducedMotionAndZeroAllocs(t *testing.T) {
	var sc ScrollState
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 500, WheelOverscroll: true})
	sc.Snap(20)
	sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
	sc.Step(16*time.Millisecond, true)
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected reducedMotion to clamp straight to 0 without overscroll, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// Verify 0 allocations on ApplyWheelEvent and Step.
	allocs := testing.AllocsPerRun(200, func() {
		sc.ApplyWheelEvent(-99, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
		for range 10 {
			sc.Step(16*time.Millisecond, false)
		}
		sc.Snap(0)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for ApplyWheelEvent + Step with WheelOverscroll, got %v", allocs)
	}
}

func TestScrollConfigurePreservesActivePreciseOverscrollHold(t *testing.T) {
	var sc ScrollState
	spec := ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400}
	sc.Configure(spec)

	// Pull past MinOffset during a direct touchpad gesture (holding before ScrollPhaseEnded).
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseBegan, input.ScrollPhaseNone, 10*time.Millisecond)
	sc.ApplyWheelEvent(-80, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 26*time.Millisecond)
	pulled := sc.Offset()
	if pulled >= -10 {
		t.Fatalf("expected active precise overscroll hold < -10, got %v", pulled)
	}

	// Re-configuring bounds/spec while fingers hold overscroll must NOT snap offset back to 0.
	sc.Configure(spec)
	if sc.Offset() != pulled {
		t.Fatalf("Configure snapped held overscroll from %v to %v", pulled, sc.Offset())
	}

	// Lifting fingers launches bounceback and settles cleanly at 0.
	if !sc.ApplyWheelEvent(0, true, input.ScrollPhaseEnded, input.ScrollPhaseNone, 42*time.Millisecond) || !sc.Bouncing() {
		t.Fatalf("expected ScrollPhaseEnded to start bounceback, got bouncing=%v", sc.Bouncing())
	}
	for range 120 {
		sc.Step(time.Second/120, false)
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected settled at 0 after lift, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// Pulling back in-bounds clears hold, so Configure clamps when content shrinks.
	sc.ApplyWheelEvent(200, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 50*time.Millisecond)
	sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 100, ViewportSize: 400})
	if sc.Offset() != 100 {
		t.Fatalf("expected in-bounds Configure shrink to clamp to 100, got %v", sc.Offset())
	}

	// Phaseless precise event (ScrollPhaseNone, e.g. uitest.Scroll) does NOT leave holding stuck.
	sc.Snap(0)
	sc.ApplyWheelEvent(-80, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 60*time.Millisecond)
	sc.Configure(spec)
	if sc.Offset() != 0 {
		t.Fatalf("expected Configure after phaseless precise scroll to clamp back to 0, got %v", sc.Offset())
	}
}

func TestScrollConfigureClampsActiveWheelSmoothing(t *testing.T) {
	const dt120 = time.Second / 120

	// 1. Default mode (WheelOverscroll=false): MaxOffset shrinks below both offset and target during active wheelSmoothing.
	t.Run("shrink_past_offset_and_target", func(t *testing.T) {
		var sc ScrollState
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
		sc.Snap(700)
		if !sc.ApplyWheelEvent(160, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0) || !sc.WheelSmoothing() {
			t.Fatalf("expected active wheelSmoothing toward 860, got smoothing=%v target=%v", sc.WheelSmoothing(), sc.Target())
		}
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 200, ViewportSize: 400})
		if sc.Target() != 200 {
			t.Fatalf("expected clamped target 200, got %v", sc.Target())
		}
		if sc.Velocity() > 0 {
			t.Fatalf("expected outward velocity zeroed on Configure shrink, got %v", sc.Velocity())
		}
		prev := sc.Offset()
		for range 300 {
			sc.Step(dt120, false)
			if sc.Offset() > prev+1e-3 {
				t.Fatalf("offset lurched outward during shrink return: prev=%v cur=%v", prev, sc.Offset())
			}
			prev = sc.Offset()
			if !sc.Active() {
				break
			}
		}
		if sc.Active() || sc.Offset() != 200 {
			t.Fatalf("expected clean settle at 200, got off=%v active=%v", sc.Offset(), sc.Active())
		}
	})

	// 2. Default mode: MaxOffset shrinks between current offset (150) and old target (860) — must not overshoot 200.
	t.Run("shrink_between_offset_and_target_no_overshoot", func(t *testing.T) {
		var sc ScrollState
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
		sc.Snap(150)
		sc.ApplyWheelEvent(710, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 200, ViewportSize: 400})
		for range 300 {
			sc.Step(dt120, false)
			if sc.Offset() > 200.01 {
				t.Fatalf("wheel smoothing overshot clamped MaxOffset=200: got %v", sc.Offset())
			}
			if !sc.Active() {
				break
			}
		}
		if sc.Active() || sc.Offset() != 200 {
			t.Fatalf("expected settled at 200, got off=%v active=%v", sc.Offset(), sc.Active())
		}
	})

	// 3. Default mode: MaxOffset shrinks to exact current offset -> settles immediately.
	t.Run("shrink_to_exact_offset_settles_immediately", func(t *testing.T) {
		var sc ScrollState
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400})
		sc.Snap(200)
		sc.ApplyWheelEvent(400, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 200, ViewportSize: 400})
		if sc.Active() || sc.WheelSmoothing() || sc.Offset() != 200 {
			t.Fatalf("expected immediate settle at 200, got off=%v active=%v wheel=%v", sc.Offset(), sc.Active(), sc.WheelSmoothing())
		}
	})

	// 4. WheelOverscroll=true: shrinking MaxOffset far below offset transitions cleanly into bounceback.
	t.Run("wheel_overscroll_shrink_bounces_cleanly", func(t *testing.T) {
		var sc ScrollState
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 400, WheelOverscroll: true})
		sc.Snap(700)
		sc.ApplyWheelEvent(160, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 200, ViewportSize: 400, WheelOverscroll: true})
		if !sc.Bouncing() || sc.WheelSmoothing() {
			t.Fatalf("expected bounce transition when offset exceeds wheelLim, got bouncing=%v wheel=%v", sc.Bouncing(), sc.WheelSmoothing())
		}
		for range 300 {
			sc.Step(dt120, false)
			if !sc.Active() {
				break
			}
		}
		if sc.Active() || sc.Offset() != 200 {
			t.Fatalf("expected WheelOverscroll shrink to settle at 200, got off=%v active=%v", sc.Offset(), sc.Active())
		}
	})

	// 5. Extreme/NaN/Inf Configure parameters and extreme Step dt must never produce NaN/Inf or infinite spin.
	t.Run("nan_inf_extreme_params_and_dt", func(t *testing.T) {
		nan64 := math.NaN()
		inf64 := math.Inf(1)
		negInf64 := math.Inf(-1)
		nan32 := float32(nan64)
		inf32 := float32(inf64)

		specs := []ScrollSpec{
			{MinOffset: 0, MaxOffset: 500, Friction: 1e40, OverscrollResist: 1e300, OverscrollLimit: inf64, BounceStiffness: inf64, BounceDamping: nan64, BounceMass: negInf64},
			{MinOffset: 0, MaxOffset: 500, Friction: 1e-40, OverscrollResist: 1e-300, BounceStiffness: 1e30, BounceDamping: 1e30, BounceMass: 1e-30},
			{MinOffset: nan32, MaxOffset: inf32, ViewportSize: nan32, Friction: nan64, SnapInterval: inf32, SnapPoints: []float32{nan32, inf32, 100}},
		}
		for i, sp := range specs {
			var sc ScrollState
			sc.Configure(sp)
			sc.ApplyWheelEvent(120, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
			sc.Step(1000*time.Hour, false)
			sc.Step(time.Duration(math.MaxInt64), false)
			sc.Step(-time.Second, false)
			if !isFiniteF32(sc.Offset()) || !isFiniteF32(sc.Target()) || !isFiniteF32(sc.Velocity()) {
				t.Fatalf("case %d produced non-finite state: off=%v target=%v vel=%v", i, sc.Offset(), sc.Target(), sc.Velocity())
			}
			for range 600 {
				sc.Step(16*time.Millisecond, false)
				if !sc.Active() {
					break
				}
			}
			if !isFiniteF32(sc.Offset()) || !isFiniteF32(sc.Velocity()) {
				t.Fatalf("case %d non-finite after stepping: off=%v vel=%v", i, sc.Offset(), sc.Velocity())
			}
		}
	})
}

func TestScrollPrecisePhaseNoneNeverTrapsOverscroll(t *testing.T) {
	spec := ScrollSpec{MinOffset: 0, MaxOffset: 500, ViewportSize: 400}

	// 1. Phaseless precise scroll past MinOffset or MaxOffset stays strictly clamped (without needing Configure).
	var sc ScrollState
	sc.Configure(spec)
	sc.ApplyWheelEvent(-80, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 16*time.Millisecond)
	if sc.Offset() != 0 || sc.Active() {
		t.Fatalf("precise+ScrollPhaseNone trapped overscroll at min: off=%v active=%v", sc.Offset(), sc.Active())
	}

	// In-bounds 1:1 tracking remains exact.
	sc.ApplyWheelEvent(120, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 32*time.Millisecond)
	if sc.Offset() != 120 {
		t.Fatalf("expected 1:1 in-bounds tracking 120, got %v", sc.Offset())
	}

	// Past MaxOffset stays clamped at 500.
	sc.ApplyWheelEvent(600, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 48*time.Millisecond)
	if sc.Offset() != 500 || sc.Active() {
		t.Fatalf("precise+ScrollPhaseNone trapped overscroll at max: off=%v active=%v", sc.Offset(), sc.Active())
	}

	// 2. Arriving ScrollPhaseNone while already in overscroll recovers cleanly instead of trapping.
	sc.Snap(0)
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseBegan, input.ScrollPhaseNone, 60*time.Millisecond)
	sc.ApplyWheelEvent(-80, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 76*time.Millisecond)
	if sc.Offset() >= -10 {
		t.Fatalf("expected rubber-band overscroll during phased gesture, got %v", sc.Offset())
	}
	sc.ApplyWheelEvent(-10, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 92*time.Millisecond)
	if sc.Offset() != 0 {
		t.Fatalf("expected ScrollPhaseNone after overscroll to clamp cleanly to 0, got %v", sc.Offset())
	}

	// 3. Unheld overscroll receiving zero-delta ScrollPhaseNone launches bounceback and settles to 0.
	sc.Snap(-30)
	if !sc.ApplyWheelEvent(0, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 100*time.Millisecond) || !sc.Bouncing() {
		t.Fatalf("expected zero-delta ScrollPhaseNone on unheld overscroll to launch bounce, got bouncing=%v", sc.Bouncing())
	}
	for range 200 {
		sc.Step(time.Second/120, false)
		if !sc.Active() {
			break
		}
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected bounce settle at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// 4. Touch/trackpad Began -> Changed (overscroll) -> Cancelled launches smooth bounceback.
	sc.Snap(0)
	sc.ApplyWheelEvent(0, true, input.ScrollPhaseBegan, input.ScrollPhaseNone, 110*time.Millisecond)
	sc.ApplyWheelEvent(-90, true, input.ScrollPhaseChanged, input.ScrollPhaseNone, 126*time.Millisecond)
	if sc.Offset() >= -10 {
		t.Fatalf("expected phased touch/trackpad overscroll, got %v", sc.Offset())
	}
	if !sc.ApplyWheelEvent(0, true, input.ScrollPhaseCancelled, input.ScrollPhaseNone, 142*time.Millisecond) || !sc.Bouncing() {
		t.Fatalf("expected ScrollPhaseCancelled to launch smooth bounceback, got bouncing=%v", sc.Bouncing())
	}
	for range 200 {
		sc.Step(time.Second/120, false)
		if !sc.Active() {
			break
		}
	}
	if sc.Active() || sc.Offset() != 0 {
		t.Fatalf("expected cancelled gesture bounce settle at 0, got off=%v active=%v", sc.Offset(), sc.Active())
	}

	// 5. Verify 0 heap allocations on Configure + ApplyWheelEvent + Step.
	if allocs := testing.AllocsPerRun(200, func() {
		sc.Configure(spec)
		sc.ApplyWheelEvent(40, false, input.ScrollPhaseNone, input.ScrollPhaseNone, 0)
		sc.Configure(ScrollSpec{MinOffset: 0, MaxOffset: 10, ViewportSize: 400})
		sc.Step(16*time.Millisecond, false)
		sc.ApplyWheelEvent(-50, true, input.ScrollPhaseNone, input.ScrollPhaseNone, 16*time.Millisecond)
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs in ScrollState hot path, got %v", allocs)
	}
}
