package motion

import "math"

// RetargetMode controls behavior when SetSpringTarget retargets an active spring.
type RetargetMode uint8

const (
	RetargetPreserveVelocity RetargetMode = iota
	RetargetLateTurn
	RetargetResetVelocity
)

// SpringSpec configures a parameterized spring track (no core-locked presets).
type SpringSpec struct {
	Stiffness, Damping, Mass       float64
	InitialVelocity, LateTurnRatio float64
	SettleEps, VelocityEps         float64
	RetargetMode                   RetargetMode
	Instant                        bool
}

// ForDIP returns a copy tuned for DIP coordinate/translation springs instead of unit [0..1] channels.
func (s SpringSpec) ForDIP() SpringSpec {
	s.SettleEps, s.VelocityEps = 0.25, 1.0
	return s
}

// SpringSnappy returns a crisp desktop UI spring preset with late-turn velocity reset.
func SpringSnappy() SpringSpec {
	return SpringSpec{Stiffness: 420, Damping: 36, Mass: 1, RetargetMode: RetargetLateTurn, LateTurnRatio: 0.65, SettleEps: 0.001, VelocityEps: 0.001}
}

// SpringGentle returns a soft spring preset preserving velocity on retarget.
func SpringGentle() SpringSpec {
	return SpringSpec{Stiffness: 220, Damping: 28, Mass: 1, RetargetMode: RetargetPreserveVelocity, SettleEps: 0.001, VelocityEps: 0.001}
}

// SpringBouncy returns an underdamped spring preset with playful overshoot.
func SpringBouncy() SpringSpec {
	return SpringSpec{Stiffness: 340, Damping: 18, Mass: 1, RetargetMode: RetargetPreserveVelocity, SettleEps: 0.001, VelocityEps: 0.001}
}

// SpringCritical returns a critically damped spring preset without overshoot.
func SpringCritical() SpringSpec {
	return SpringSpec{Stiffness: 400, Damping: 40, Mass: 1, RetargetMode: RetargetPreserveVelocity, SettleEps: 0.001, VelocityEps: 0.001}
}

func resolveSpringSpec(s SpringSpec) SpringSpec {
	s.Stiffness, s.Damping, s.Mass = sanitizeFloat64(s.Stiffness), sanitizeFloat64(s.Damping), sanitizeFloat64(s.Mass)
	s.InitialVelocity, s.LateTurnRatio = sanitizeFloat64(s.InitialVelocity), sanitizeFloat64(s.LateTurnRatio)
	s.SettleEps, s.VelocityEps = sanitizeFloat64(s.SettleEps), sanitizeFloat64(s.VelocityEps)
	if s.Mass <= 0.001 {
		s.Mass = 1
	}
	if s.Stiffness <= 0 {
		s.Stiffness = 300
		if s.Damping <= 0 {
			s.Damping = 34
		}
	} else if s.Damping <= 0 {
		s.Damping = 2 * math.Sqrt(s.Stiffness*s.Mass)
	}
	if s.LateTurnRatio <= 0 || s.LateTurnRatio >= 1 {
		s.LateTurnRatio = 0.65
	}
	if s.SettleEps <= 0 {
		s.SettleEps = 0.0005
	}
	if s.VelocityEps <= 0 {
		s.VelocityEps = max(0.001, s.SettleEps*math.Sqrt(s.Stiffness/s.Mass))
	}
	return s
}

type springSlot struct {
	value, target, velocity float64
	spec                    SpringSpec
	active                  bool
}

func (s *springSlot) step(dt float64, reducedMotion bool) bool {
	if reducedMotion {
		changed := s.value != s.target
		s.value, s.velocity, s.active = s.target, 0, false
		return changed
	}
	if dt <= 0 {
		return false
	}
	prev, invM, k, c, targ := s.value, 1.0/s.spec.Mass, s.spec.Stiffness, s.spec.Damping, s.target
	needStep := 1.0 / 240.0
	if omega := math.Sqrt(k * invM); omega > 0 {
		needStep = min(needStep, 1.8/omega)
	}
	if dampRate := c * invM; dampRate > 0 {
		needStep = min(needStep, 1.8/dampRate)
	}
	steps := min(max(int(math.Ceil(dt/needStep)), 1), 256)
	h, x, v := dt/float64(steps), s.value, s.velocity
	for range steps {
		k1x, k1v := v, (-k*(x-targ)-c*v)*invM
		x2, v2 := x+0.5*h*k1x, v+0.5*h*k1v
		k2x, k2v := v2, (-k*(x2-targ)-c*v2)*invM
		x3, v3 := x+0.5*h*k2x, v+0.5*h*k2v
		k3x, k3v := v3, (-k*(x3-targ)-c*v3)*invM
		x4, v4 := x+h*k3x, v+h*k3v
		k4x, k4v := v4, (-k*(x4-targ)-c*v4)*invM
		x += (h / 6.0) * (k1x + 2*k2x + 2*k3x + k4x)
		v += (h / 6.0) * (k1v + 2*k2v + 2*k3v + k4v)
	}
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(v) || math.IsInf(v, 0) ||
		(math.Abs(x-targ) <= s.spec.SettleEps && math.Abs(v) <= s.spec.VelocityEps) {
		s.value, s.velocity, s.active = targ, 0, false
	} else {
		s.value, s.velocity = x, v
	}
	return s.value != prev
}
