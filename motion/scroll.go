package motion

import (
	"math"
	"time"

	"ekesti.dev/etch/sys/input"
)

// ScrollSpec configures 1:1 tracking, rubber-band bounce, discrete wheel smoothing,
// and optional snap points for one axis of a scrollable container.
type ScrollSpec struct {
	MinOffset, MaxOffset, ViewportSize float32
	Friction                           float64 // discrete wheel slow decay rate (1/s, default 10.0 = 1/100ms)
	BounceStiffness, BounceDamping     float64 // overscroll/snap return spring (default 280/34)
	BounceMass                         float64 // return spring mass (default 1)
	BounceSettleEps, BounceVelEps      float64 // DIP settle tolerances (default 0.05/0.5)
	OverscrollResist, OverscrollLimit  float64 // rubber-band coeff (default 0.55) & max DIPs (0 = auto)
	WheelOverscroll                    bool    // opt-in non-sticky rubber-band overscroll for discrete mouse wheels
	SnapInterval                       float32
	SnapPoints                         []float32
}

const (
	defaultWheelFriction = 10.0 // 1 / 100ms, matching Evil MyGo's wheelSlow
	minWheelFriction     = 0.01
	maxWheelFriction     = 1e4
	minOverscrollResist  = 1e-4
	maxOverscrollResist  = 100.0
	maxOverscrollLimit   = 1e6
	maxBounceStiffness   = 1e7
	maxBounceDamping     = 1e6
	maxBounceMass        = 1e6
	maxScrollStepDT      = 10 * time.Second
	wheelTakeRatio       = 0.25 // wheelTake / wheelSlow (25ms / 100ms)
	wheelSettleEps       = float32(0.05)
	wheelStillVel        = float32(2.0)
	rubberBandCoeff      = 0.55
	maxReleaseSpeed      = float32(1200)
	gestureRunGap        = 100 * time.Millisecond
	wheelEdgeExtent      = 0.35
	wheelEdgeGain        = 0.60
	wheelEdgeResponse    = 0.62
	wheelEdgeRelease     = 60 * time.Millisecond
)

func isFiniteF32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func isFiniteF64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func posOr(v, fb float64) float64 {
	if v = sanitizeFloat64(v); v > 0 {
		return v
	}
	return fb
}

func resolveScrollSpec(s ScrollSpec) ScrollSpec {
	s.MinOffset, s.MaxOffset = sanitizeFloat32(s.MinOffset), sanitizeFloat32(s.MaxOffset)
	s.MaxOffset = max(s.MaxOffset, s.MinOffset)
	if s.ViewportSize = sanitizeFloat32(s.ViewportSize); !(s.ViewportSize > 0) {
		s.ViewportSize = 400
	}
	s.Friction = min(max(posOr(s.Friction, defaultWheelFriction), minWheelFriction), maxWheelFriction)
	s.BounceStiffness = min(posOr(s.BounceStiffness, 280), maxBounceStiffness)
	s.BounceDamping = min(posOr(s.BounceDamping, 34), maxBounceDamping)
	if s.BounceMass = sanitizeFloat64(s.BounceMass); !(s.BounceMass > 0.001) {
		s.BounceMass = 1
	} else if s.BounceMass > maxBounceMass {
		s.BounceMass = maxBounceMass
	}
	s.BounceSettleEps = posOr(s.BounceSettleEps, 0.05)
	s.BounceVelEps = posOr(s.BounceVelEps, 0.5)
	s.OverscrollResist = min(max(posOr(s.OverscrollResist, rubberBandCoeff), minOverscrollResist), maxOverscrollResist)
	s.OverscrollLimit = min(posOr(s.OverscrollLimit, 0), maxOverscrollLimit)
	if s.SnapInterval = sanitizeFloat32(s.SnapInterval); !(s.SnapInterval > 0) {
		s.SnapInterval = 0
	}
	return s
}

func resolveScrollSpring(spec SpringSpec) SpringSpec {
	spec.SettleEps = posOr(spec.SettleEps, 0.05)
	spec.VelocityEps = posOr(spec.VelocityEps, 0.5)
	return resolveSpringSpec(spec)
}

func overscrollLimit(dim float64) float64 {
	if !(dim > 0) {
		return 32
	}
	return max(min(dim*0.30, 180.0), 32.0)
}

func rubberBandOverscroll(over, limit, resist float64) float64 {
	if !(over > 0) || !(limit > 0) || !(resist > 0) {
		return 0
	}
	x := over * resist
	if !isFiniteF64(x) {
		return limit
	}
	return (x * limit) / (limit + x)
}

func unRubberBandOverscroll(compressed, limit, resist float64) float64 {
	if !(compressed > 0) || !(limit > 0) {
		return 0
	}
	if rem := limit - compressed; rem > 1e-6 {
		return (compressed * limit) / (resist * rem)
	}
	return limit * 1e6
}

// ScrollState is a 1-axis scroll tracker with rubber-band overscroll, momentum edge capture,
// discrete wheel smoothing, and snap-point/programmatic spring animations.
type ScrollState struct {
	offset, target, velocity float32
	spec                     ScrollSpec
	wheelSmoothing, bouncing bool
	wheelBounce, holding     bool
	coasting, hasAnimSpring  bool
	animSpring               SpringSpec
	wheelRem, wheelVel       float32
	wheelQuiet               time.Duration
	gestVel                  float32
	lastEventTime            time.Duration
	hasEventTime             bool
}

// Value returns the current scroll offset in DIPs.
func (s *ScrollState) Value() float32 { return s.offset }

// Offset returns the current scroll offset in DIPs (alias of Value).
func (s *ScrollState) Offset() float32 { return s.offset }

// Target returns the current target scroll offset in DIPs.
func (s *ScrollState) Target() float32 { return s.target }

// Velocity returns the current scroll spring velocity in DIPs per second.
func (s *ScrollState) Velocity() float32 { return s.velocity }

// Spec returns the resolved ScrollSpec currently configured on s.
func (s *ScrollState) Spec() ScrollSpec { return s.spec }

// Bouncing reports whether s is currently running a bounce-back or programmatic spring.
func (s *ScrollState) Bouncing() bool { return s.bouncing }

// WheelSmoothing reports whether s is currently smoothing a discrete wheel step.
func (s *ScrollState) WheelSmoothing() bool { return s.wheelSmoothing }

// Snap immediately settles s at offset with zero velocity and stops active smoothing/bouncing.
func (s *ScrollState) Snap(offset float32) {
	v := sanitizeFloat32(offset)
	s.offset, s.target, s.velocity = v, v, 0
	s.clearWheelState()
	s.bouncing, s.wheelBounce, s.holding, s.coasting, s.hasAnimSpring = false, false, false, false, false
}

func (s *ScrollState) clearWheelState() {
	s.wheelSmoothing = false
	s.wheelRem, s.wheelVel, s.wheelQuiet = 0, 0, 0
}

func (s *ScrollState) wheelOverscrollParams() (wheelLim, wheelResist float64) {
	return s.overscrollLim() * wheelEdgeExtent, s.spec.OverscrollResist * wheelEdgeGain
}

func (s *ScrollState) overscrollLim() float64 {
	if s.spec.OverscrollLimit > 0 {
		return s.spec.OverscrollLimit
	}
	return overscrollLimit(float64(s.spec.ViewportSize))
}

func (s *ScrollState) bounceSpringSpec() SpringSpec {
	return resolveSpringSpec(SpringSpec{
		Stiffness: s.spec.BounceStiffness, Damping: s.spec.BounceDamping, Mass: s.spec.BounceMass,
		SettleEps: s.spec.BounceSettleEps, VelocityEps: s.spec.BounceVelEps,
	})
}

func (s *ScrollState) wheelBounceSpringSpec() SpringSpec {
	inv := 1.0 / wheelEdgeResponse
	return resolveSpringSpec(SpringSpec{
		Stiffness:   s.spec.BounceStiffness * inv * inv,
		Damping:     s.spec.BounceDamping * inv,
		Mass:        s.spec.BounceMass,
		SettleEps:   s.spec.BounceSettleEps,
		VelocityEps: s.spec.BounceVelEps,
	})
}

func (s *ScrollState) activeSpringSpec() SpringSpec {
	if s.hasAnimSpring {
		return s.animSpring
	}
	if s.wheelBounce {
		return s.wheelBounceSpringSpec()
	}
	return s.bounceSpringSpec()
}

// Configure updates scroll bounds and physics spec without clearing offset (clamps if idle).
func (s *ScrollState) Configure(spec ScrollSpec) {
	wasWheelOverscroll := s.spec.WheelOverscroll
	s.spec = resolveScrollSpec(spec)
	if !isFiniteF32(s.offset) {
		s.offset = s.spec.MinOffset
	}
	if !isFiniteF32(s.target) {
		s.target = clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)
	}
	if !isFiniteF32(s.velocity) {
		s.velocity = 0
	}
	if !s.bouncing && !s.wheelSmoothing && !s.holding {
		s.offset = clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)
		s.target = s.offset
	} else if s.holding {
		s.target = clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)
	} else if s.bouncing {
		s.target = clampF32(s.target, s.spec.MinOffset, s.spec.MaxOffset)
		sp := s.activeSpringSpec()
		if math.Abs(float64(s.target-s.offset)) <= sp.SettleEps && math.Abs(float64(s.velocity)) <= sp.VelocityEps {
			s.offset, s.velocity, s.bouncing, s.wheelBounce, s.hasAnimSpring = s.target, 0, false, false, false
		}
	} else if s.wheelSmoothing {
		s.target = clampF32(s.target, s.spec.MinOffset, s.spec.MaxOffset)
		if !s.spec.WheelOverscroll {
			if (s.offset-s.target)*s.velocity > 0 {
				s.velocity = 0
			} else {
				_, takeSec := s.wheelConstants()
				bound := float32(math.Abs(float64(s.target-s.offset))) / takeSec
				s.velocity = clampF32(s.velocity, -bound, bound)
			}
			if math.Abs(float64(s.target-s.offset)) <= float64(wheelSettleEps) && math.Abs(float64(s.velocity)) <= float64(wheelStillVel) {
				s.offset, s.velocity = s.target, 0
				s.clearWheelState()
			}
		} else {
			if !wasWheelOverscroll {
				s.wheelRem = s.target - s.offset
				s.wheelVel = s.velocity
			}
			wheelLim, _ := s.wheelOverscrollParams()
			if (s.offset < s.spec.MinOffset && float64(s.spec.MinOffset-s.offset) > wheelLim) ||
				(s.offset > s.spec.MaxOffset && float64(s.offset-s.spec.MaxOffset) > wheelLim) {
				if (s.offset-s.target)*s.velocity > 0 {
					s.velocity = 0
				}
				s.clearWheelState()
				s.startBounce()
			}
		}
	}
}

// AnimateTo smoothly springs offset toward clamped target using the container's default spring.
func (s *ScrollState) AnimateTo(target float32) bool { return s.AnimateToSpec(target, SpringSpec{}) }

// AnimateToSpec smoothly springs offset toward clamped target honoring spec when Stiffness > 0 or Instant.
func (s *ScrollState) AnimateToSpec(target float32, spec SpringSpec) bool {
	s.spec = resolveScrollSpec(s.spec)
	prev := s.offset
	s.target = clampF32(sanitizeFloat32(target), s.spec.MinOffset, s.spec.MaxOffset)
	s.clearWheelState()
	s.coasting, s.wheelBounce, s.holding = false, false, false
	if spec.Instant {
		s.offset, s.velocity, s.bouncing, s.hasAnimSpring = s.target, 0, false, false
		return s.offset != prev
	}
	sp := s.bounceSpringSpec()
	if spec.Stiffness > 0 {
		sp = resolveScrollSpring(spec)
		s.animSpring, s.hasAnimSpring = sp, true
	} else {
		s.hasAnimSpring = false
	}
	if sp.InitialVelocity != 0 && !s.bouncing {
		s.velocity = float32(sp.InitialVelocity)
	}
	if math.Abs(float64(s.target-s.offset)) > sp.SettleEps || math.Abs(float64(s.velocity)) > sp.VelocityEps {
		s.bouncing = true
		return true
	}
	s.offset, s.velocity, s.bouncing, s.hasAnimSpring = s.target, 0, false, false
	return s.offset != prev
}

// ApplyWheel applies a scroll wheel/trackpad delta (in DIPs) at input phase, returning true if changed.
func (s *ScrollState) ApplyWheel(delta float32, precise bool, phase input.ScrollPhase) bool {
	return s.ApplyWheelEvent(delta, precise, phase, input.ScrollPhaseNone, 0)
}

func (s *ScrollState) observeVelocity(dVal float32, now time.Duration) {
	if dVal == 0 || now <= 0 {
		return
	}
	const frameSpan = float32(1.0 / 60.0)
	if !s.hasEventTime {
		s.gestVel, s.lastEventTime, s.hasEventTime = dVal/frameSpan, now, true
		return
	}
	gap := now - s.lastEventTime
	if gap <= 0 || gap > gestureRunGap || dVal*s.gestVel < 0 {
		s.gestVel = dVal / frameSpan
	} else {
		s.gestVel += (float32(float64(dVal)/max(gap.Seconds(), 1.0/120.0)) - s.gestVel) * 0.5
	}
	s.lastEventTime = now
}

func (s *ScrollState) applyMomentum(delta float32, momentum input.ScrollPhase, now time.Duration, prev float32, resist float64) bool {
	s.clearWheelState()
	s.holding = false
	if momentum == input.ScrollPhaseEnded || momentum == input.ScrollPhaseCancelled {
		s.coasting = false
		if s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset {
			if !s.bouncing {
				s.startBounce()
			}
		} else if !s.bouncing && (len(s.spec.SnapPoints) > 0 || s.spec.SnapInterval > 0) {
			s.snapToNearest()
		}
		return s.bouncing || s.offset != prev
	}
	if delta == 0 {
		return s.bouncing
	}
	if s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset {
		if (s.offset < s.spec.MinOffset && delta < 0) || (s.offset > s.spec.MaxOffset && delta > 0) {
			if !s.coasting {
				s.coasting = true
				if !s.bouncing {
					s.startBounce()
				}
			}
			return s.bouncing
		}
		if s.velocity*(s.offset-clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)) > 0 {
			s.velocity = 0
		}
		if !s.bouncing {
			s.startBounce()
		}
		return s.bouncing
	}
	s.observeVelocity(delta, now)
	next := s.offset + delta
	if next < s.spec.MinOffset || next > s.spec.MaxOffset {
		if !s.coasting {
			edge := clampF32(next, s.spec.MinOffset, s.spec.MaxOffset)
			s.coasting, s.offset, s.target = true, edge, edge
			vel := s.gestVel
			if vel == 0 || vel*delta <= 0 {
				vel = delta * 60
			}
			s.velocity = clampF32(vel*float32(resist), -maxReleaseSpeed, maxReleaseSpeed)
			s.startBounce()
		}
		return s.bouncing || s.offset != prev
	}
	s.coasting, s.bouncing, s.hasAnimSpring = false, false, false
	s.offset, s.target = next, next
	return s.offset != prev
}

// ApplyWheelEvent applies a scroll event with full macOS gesture phase, momentum phase, and monotonic timestamp.
func (s *ScrollState) ApplyWheelEvent(delta float32, precise bool, phase, momentum input.ScrollPhase, now time.Duration) bool {
	delta = sanitizeFloat32(delta)
	s.spec = resolveScrollSpec(s.spec)
	prev, lim, resist := s.offset, s.overscrollLim(), s.spec.OverscrollResist
	if momentum != input.ScrollPhaseNone {
		return s.applyMomentum(delta, momentum, now, prev, resist)
	}
	if precise {
		s.coasting = false
		if phase == input.ScrollPhaseBegan {
			s.clearWheelState()
			s.bouncing, s.wheelBounce, s.hasAnimSpring = false, false, false
			s.holding = s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset
			s.velocity, s.gestVel, s.hasEventTime, s.lastEventTime = 0, 0, now > 0, now
		}
		if phase == input.ScrollPhaseEnded || phase == input.ScrollPhaseCancelled {
			s.holding = false
			if s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset {
				vel := s.gestVel
				if now > 0 && s.hasEventTime && now-s.lastEventTime > gestureRunGap {
					vel = 0
				}
				s.velocity = clampF32(vel, -maxReleaseSpeed, maxReleaseSpeed)
				s.startBounce()
			} else if len(s.spec.SnapPoints) > 0 || s.spec.SnapInterval > 0 {
				s.velocity = 0
				s.snapToNearest()
			}
			s.gestVel, s.hasEventTime = 0, false
			return s.bouncing || s.offset != prev
		}
		if delta == 0 {
			if phase == input.ScrollPhaseNone && !s.holding && !s.bouncing && (s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset) {
				s.startBounce()
				return s.bouncing
			}
			return false
		}
		wasMoving := s.bouncing || s.wheelSmoothing
		priorVel := s.velocity
		s.clearWheelState()
		s.bouncing, s.wheelBounce, s.hasAnimSpring = false, false, false
		s.velocity = 0
		raw := s.unrubberOffset(lim, resist) + float64(delta)
		if !isFiniteF64(raw) {
			if delta < 0 {
				raw = float64(s.spec.MinOffset)
			} else {
				raw = float64(s.spec.MaxOffset)
			}
		}
		canRubberBand := phase == input.ScrollPhaseBegan || phase == input.ScrollPhaseChanged
		if !canRubberBand {
			s.offset = clampF32(float32(raw), s.spec.MinOffset, s.spec.MaxOffset)
		} else if raw < float64(s.spec.MinOffset) {
			s.offset = float32(float64(s.spec.MinOffset) - rubberBandOverscroll(float64(s.spec.MinOffset)-raw, lim, resist))
		} else if raw > float64(s.spec.MaxOffset) {
			s.offset = float32(float64(s.spec.MaxOffset) + rubberBandOverscroll(raw-float64(s.spec.MaxOffset), lim, resist))
		} else {
			s.offset = float32(raw)
		}
		s.holding = canRubberBand && (s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset)
		dOff := s.offset - prev
		if wasMoving && !s.hasEventTime && now > 0 && priorVel*dOff > 0 {
			const frameSpan = float32(1.0 / 60.0)
			s.gestVel = priorVel + (dOff/frameSpan-priorVel)*0.5
			s.lastEventTime = now
			s.hasEventTime = true
		} else {
			s.observeVelocity(dOff, now)
		}
		s.target = clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)
		return s.offset != prev
	}
	if delta == 0 {
		return s.Active()
	}
	s.holding = false
	if s.spec.WheelOverscroll {
		return s.applyDiscreteWheelOverscroll(delta, prev)
	}
	wasBouncing := s.bouncing
	carryVel := float32(0)
	if wasBouncing {
		carryVel = s.velocity
	}
	s.bouncing, s.wheelBounce, s.coasting, s.hasAnimSpring = false, false, false, false
	base := s.offset
	if s.wheelSmoothing {
		if (s.target-s.offset)*delta >= 0 {
			base = s.target
		} else {
			// Reversal: drop remaining travel and start fresh from current offset.
			s.velocity = 0
		}
	} else if wasBouncing && carryVel*delta > 0 {
		// Carry same-direction bounce velocity cleanly into the wheel glide.
		s.velocity = carryVel
	} else {
		s.velocity = 0
	}
	s.target = clampF32(base+delta, s.spec.MinOffset, s.spec.MaxOffset)
	if len(s.spec.SnapPoints) > 0 || s.spec.SnapInterval > 0 {
		s.target = s.nearestSnap(s.target)
	}
	remaining := s.target - s.offset
	if remaining == 0 {
		s.offset, s.velocity, s.wheelSmoothing = s.target, 0, false
		return s.offset != prev
	}
	slowSec, takeSec := s.wheelConstants()
	glide := remaining / slowSec
	if s.velocity*signF32(glide) < float32(math.Abs(float64(glide))) {
		s.velocity = glide
	}
	bound := float32(math.Abs(float64(remaining))) / takeSec
	s.velocity = clampF32(s.velocity, -bound, bound)
	s.wheelSmoothing = math.Abs(float64(remaining)) > float64(wheelSettleEps) || math.Abs(float64(s.velocity)) > float64(wheelStillVel)
	if !s.wheelSmoothing {
		s.offset, s.velocity = s.target, 0
	}
	return s.wheelSmoothing || s.offset != prev
}

// Active reports whether scroll wheel smoothing or bounce/programmatic spring is running.
func (s *ScrollState) Active() bool { return s.bouncing || s.wheelSmoothing }

// Step advances scroll smoothing and bounceback by dt, returning true if Offset changed.
func (s *ScrollState) Step(dt time.Duration, reducedMotion bool) bool {
	if !s.Active() || dt <= 0 {
		return false
	}
	if dt > maxScrollStepDT {
		dt = maxScrollStepDT
	}
	dtSec := dt.Seconds()
	prev := s.offset
	s.spec = resolveScrollSpec(s.spec)
	if reducedMotion {
		s.offset = clampF32(s.target, s.spec.MinOffset, s.spec.MaxOffset)
		s.clearWheelState()
		s.velocity, s.bouncing, s.wheelBounce, s.hasAnimSpring = 0, false, false, false
		return s.offset != prev
	}
	if s.wheelSmoothing {
		if s.spec.WheelOverscroll {
			s.stepWheelOverscroll(dt, dtSec)
		} else {
			// Exact overdamped 2-time-constant discrete wheel spring:
			// slow decay holds the glide (default 100ms), quick decay absorbs excess carried velocity (default 25ms).
			slowSec, takeSec := s.wheelConstants()
			slow, quick := -1/float64(slowSec), -1/float64(takeSec)
			x, v := float64(s.offset-s.target), float64(s.velocity)
			b := (v - slow*x) / (quick - slow)
			a := x - b
			es, eq := math.Exp(slow*dtSec), math.Exp(quick*dtSec)
			s.offset = s.target + float32(a*es+b*eq)
			s.velocity = float32(slow*a*es + quick*b*eq)
			if !isFiniteF32(s.offset) || !isFiniteF32(s.velocity) ||
				(math.Abs(float64(s.target-s.offset)) <= float64(wheelSettleEps) && math.Abs(float64(s.velocity)) <= float64(wheelStillVel)) {
				s.offset, s.velocity = s.target, 0
				s.clearWheelState()
			}
		}
	} else if s.bouncing {
		slot := springSlot{value: float64(s.offset), target: float64(s.target), velocity: float64(s.velocity), spec: s.activeSpringSpec(), active: true}
		slot.step(dtSec, false)
		s.offset, s.velocity, s.bouncing = float32(slot.value), float32(slot.velocity), slot.active
		if !s.bouncing {
			s.hasAnimSpring, s.wheelBounce = false, false
		} else {
			lim := float32(s.overscrollLim())
			if s.wheelBounce {
				lim *= wheelEdgeExtent
			}
			if s.offset < s.spec.MinOffset-lim {
				s.offset, s.velocity = s.spec.MinOffset-lim, max(s.velocity, 0)
			} else if s.offset > s.spec.MaxOffset+lim {
				s.offset, s.velocity = s.spec.MaxOffset+lim, min(s.velocity, 0)
			}
		}
	}
	if !isFiniteF32(s.offset) || !isFiniteF32(s.velocity) {
		s.offset = clampF32(sanitizeFloat32(s.target), s.spec.MinOffset, s.spec.MaxOffset)
		s.target, s.velocity = s.offset, 0
		s.clearWheelState()
		s.bouncing, s.wheelBounce, s.hasAnimSpring = false, false, false
	}
	return s.offset != prev
}

func (s *ScrollState) applyDiscreteWheelOverscroll(delta, prev float32) bool {
	wheelLim, wheelResist := s.wheelOverscrollParams()
	outwardAtTop := s.offset < s.spec.MinOffset && delta < 0
	outwardAtBot := s.offset > s.spec.MaxOffset && delta > 0
	if outwardAtTop || outwardAtBot {
		edge := s.spec.MinOffset
		if outwardAtBot {
			edge = s.spec.MaxOffset
		}
		if math.Abs(float64(s.offset-edge)) > wheelLim {
			// A larger touchpad pull returns smoothly instead of snapping to the wheel limit.
			s.clearWheelState()
			s.coasting = false
			if !s.bouncing {
				s.startBounce()
			}
			return s.Active() || s.offset != prev
		}
	}

	wasBouncing := s.bouncing
	carryVel := float32(0)
	if wasBouncing {
		carryVel = s.velocity
	}
	s.bouncing, s.wheelBounce, s.coasting, s.hasAnimSpring = false, false, false, false

	inwardTop := s.offset < s.spec.MinOffset && delta > 0
	inwardBot := s.offset > s.spec.MaxOffset && delta < 0
	inward := inwardTop || inwardBot

	var rem float32
	if s.wheelSmoothing && s.wheelRem*delta > 0 {
		rem = s.wheelRem + delta
	} else {
		if s.wheelSmoothing {
			// Reversal: drop remaining travel and start fresh from current offset (or edge if inward).
			s.wheelVel = 0
		} else if wasBouncing && carryVel*delta > 0 {
			// Carry same-direction bounce velocity cleanly into the wheel glide.
			s.wheelVel = carryVel
		} else {
			s.wheelVel = 0
		}
		if inward {
			edge := s.spec.MinOffset
			if inwardBot {
				edge = s.spec.MaxOffset
			}
			rem = (edge - s.offset) + delta
		} else {
			rem = delta
		}
	}

	rawDest := s.offset + rem
	if (len(s.spec.SnapPoints) > 0 || s.spec.SnapInterval > 0) && rawDest >= s.spec.MinOffset && rawDest <= s.spec.MaxOffset {
		rawDest = s.nearestSnap(rawDest)
		rem = rawDest - s.offset
	}
	s.target = clampF32(rawDest, s.spec.MinOffset, s.spec.MaxOffset)
	s.wheelRem = rem
	s.wheelQuiet = 0

	if rem == 0 {
		s.clearWheelState()
		if s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset {
			s.startWheelBounce()
			return s.Active() || s.offset != prev
		}
		s.offset, s.velocity = s.target, 0
		return s.offset != prev
	}

	slowSec, takeSec := s.wheelConstants()
	glide := rem / slowSec
	if s.wheelVel*signF32(glide) < float32(math.Abs(float64(glide))) {
		s.wheelVel = glide
	}
	bound := float32(math.Abs(float64(rem))) / takeSec
	s.wheelVel = clampF32(s.wheelVel, -bound, bound)
	s.wheelSmoothing = math.Abs(float64(rem)) > float64(wheelSettleEps) || math.Abs(float64(s.wheelVel)) > float64(wheelStillVel)
	if !s.wheelSmoothing {
		s.clearWheelState()
		if s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset {
			s.startWheelBounce()
			return s.Active() || s.offset != prev
		}
		s.offset, s.velocity = s.target, 0
		return s.offset != prev
	}

	if wheelLim > 0 && ((s.offset <= s.spec.MinOffset && rem < 0) || (s.offset >= s.spec.MaxOffset && rem > 0)) {
		edge := s.spec.MinOffset
		if rem > 0 {
			edge = s.spec.MaxOffset
		}
		room := max(wheelLim-math.Abs(float64(s.offset-edge)), 0)
		s.velocity = float32(float64(s.wheelVel) * wheelResist * (room / wheelLim))
	} else {
		s.velocity = s.wheelVel
	}
	return true
}

func (s *ScrollState) stepWheelOverscroll(dt time.Duration, dtSec float64) {
	s.wheelQuiet += dt
	slowSec, takeSec := s.wheelConstants()
	slow, quick := -1/float64(slowSec), -1/float64(takeSec)
	x, v := -float64(s.wheelRem), float64(s.wheelVel)
	b := (v - slow*x) / (quick - slow)
	a := x - b
	es, eq := math.Exp(slow*dtSec), math.Exp(quick*dtSec)
	nextX := a*es + b*eq
	nextV := slow*a*es + quick*b*eq
	wDelta := float32(nextX - x)
	s.wheelRem = float32(-nextX)
	s.wheelVel = float32(nextV)
	if math.Abs(float64(s.wheelRem)) <= float64(wheelSettleEps) && math.Abs(float64(s.wheelVel)) <= float64(wheelStillVel) {
		wDelta += s.wheelRem
		s.wheelRem, s.wheelVel, s.wheelSmoothing = 0, 0, false
	}
	if wDelta == 0 {
		if !s.wheelSmoothing && (s.offset < s.spec.MinOffset || s.offset > s.spec.MaxOffset) {
			s.wheelQuiet = 0
			s.startWheelBounce()
		}
		return
	}

	// Retract through overscroll first when moving inward.
	if (s.offset < s.spec.MinOffset && wDelta > 0) || (s.offset > s.spec.MaxOffset && wDelta < 0) {
		edge := s.spec.MinOffset
		if s.offset > s.spec.MaxOffset {
			edge = s.spec.MaxOffset
		}
		next := s.offset + wDelta
		stillOver := (edge == s.spec.MinOffset && next < edge) || (edge == s.spec.MaxOffset && next > edge)
		if stillOver {
			s.offset = next
			s.velocity = s.wheelVel
			if !s.wheelSmoothing {
				s.wheelQuiet = 0
				s.startWheelBounce()
			}
			return
		}
		wDelta = next - edge
		s.offset = edge
	}

	next := s.offset + wDelta
	var pull, edge float32
	switch {
	case s.offset < s.spec.MinOffset && wDelta < 0:
		edge, pull = s.spec.MinOffset, wDelta
	case s.offset > s.spec.MaxOffset && wDelta > 0:
		edge, pull = s.spec.MaxOffset, wDelta
	case next < s.spec.MinOffset:
		edge, pull = s.spec.MinOffset, next-s.spec.MinOffset
		s.offset = edge
	case next > s.spec.MaxOffset:
		edge, pull = s.spec.MaxOffset, next-s.spec.MaxOffset
		s.offset = edge
	default:
		s.offset = next
		s.velocity = s.wheelVel
		if !s.wheelSmoothing {
			s.velocity = 0
			s.wheelQuiet = 0
		}
		return
	}

	wheelLim, wheelResist := s.wheelOverscrollParams()
	over := math.Abs(float64(s.offset - edge))
	if wheelLim <= 0 {
		s.offset, s.velocity = edge, 0
		s.clearWheelState()
		return
	}
	if over > wheelLim {
		s.clearWheelState()
		s.startBounce()
		return
	}
	room := wheelLim - over
	frac := -math.Expm1(-math.Abs(float64(pull)) * wheelResist / wheelLim)
	dir := float64(signF32(pull))
	s.offset = float32(float64(edge) + dir*(over+room*frac))
	s.velocity = float32(float64(s.wheelVel) * wheelResist * (room / wheelLim) * (1 - frac))

	// Release the wheel's exponential tail into the crisp return spring with live outward
	// velocity so the edge rounds its peak and rebounds immediately without sticking.
	if !s.wheelSmoothing || s.wheelQuiet >= wheelEdgeRelease {
		s.clearWheelState()
		s.startWheelBounce()
	}
}

func (s *ScrollState) unrubberOffset(lim, resist float64) float64 {
	if s.offset < s.spec.MinOffset {
		return float64(s.spec.MinOffset) - unRubberBandOverscroll(float64(s.spec.MinOffset-s.offset), lim, resist)
	}
	if s.offset > s.spec.MaxOffset {
		return float64(s.spec.MaxOffset) + unRubberBandOverscroll(float64(s.offset-s.spec.MaxOffset), lim, resist)
	}
	return float64(s.offset)
}

func (s *ScrollState) startBounce() {
	s.startBounceTo(clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset))
}

func (s *ScrollState) snapToNearest() {
	s.startBounceTo(s.nearestSnap(clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)))
}

func (s *ScrollState) startWheelBounce() {
	s.hasAnimSpring, s.wheelBounce = false, true
	s.target = clampF32(s.offset, s.spec.MinOffset, s.spec.MaxOffset)
	sp := s.wheelBounceSpringSpec()
	s.bouncing = math.Abs(float64(s.target-s.offset)) > sp.SettleEps || math.Abs(float64(s.velocity)) > sp.VelocityEps
	if !s.bouncing {
		s.offset, s.velocity, s.wheelBounce = s.target, 0, false
	}
}

func (s *ScrollState) startBounceTo(target float32) {
	s.hasAnimSpring, s.wheelBounce, s.target = false, false, target
	sp := s.bounceSpringSpec()
	s.bouncing = math.Abs(float64(s.target-s.offset)) > sp.SettleEps || math.Abs(float64(s.velocity)) > sp.VelocityEps
	if !s.bouncing {
		s.offset, s.velocity = s.target, 0
	}
}

func (s *ScrollState) nearestSnap(pos float32) float32 {
	best, bestDist := pos, float32(math.MaxFloat32)
	if len(s.spec.SnapPoints) > 0 {
		for _, pt := range s.spec.SnapPoints {
			if !isFiniteF32(pt) {
				continue
			}
			pt = clampF32(pt, s.spec.MinOffset, s.spec.MaxOffset)
			if d := float32(math.Abs(float64(pt - pos))); d < bestDist {
				best, bestDist = pt, d
			}
		}
		return best
	}
	if s.spec.SnapInterval > 0 {
		k := float32(math.Round(float64(pos-s.spec.MinOffset) / float64(s.spec.SnapInterval)))
		return clampF32(s.spec.MinOffset+k*s.spec.SnapInterval, s.spec.MinOffset, s.spec.MaxOffset)
	}
	return pos
}

func (s *ScrollState) wheelConstants() (slowSec, takeSec float32) {
	slowSec = float32(1.0 / s.spec.Friction)
	return slowSec, slowSec * wheelTakeRatio
}

func signF32(v float32) float32 {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

func clampF32(v, lo, hi float32) float32 { return min(max(v, lo), hi) }
