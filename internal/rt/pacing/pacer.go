package pacing

import (
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"time"
)

const (
	pacerWindow              = 32
	defaultRefresh           = time.Second / 60
	defaultMargin            = time.Millisecond
	minJITBudget             = 500 * time.Microsecond
	defaultColdScale         = 2
	defaultScrollGestureGrace = 80 * time.Millisecond
)

// Config configures a per-surface latency-first Pacer. Zero fields use
// defaults tuned for 60–120 Hz desktop displays.
type Config struct {
	RefreshPeriod      time.Duration
	SafetyMargin       time.Duration
	ColdIdleFactor     int
	ScrollGestureGrace time.Duration
	Uncapped           bool
}

func resolveConfig(cfg Config) Config {
	if cfg.RefreshPeriod <= 0 {
		cfg.RefreshPeriod = defaultRefresh
	}
	if cfg.SafetyMargin <= 0 {
		cfg.SafetyMargin = defaultMargin
	}
	if cfg.ColdIdleFactor <= 0 {
		cfg.ColdIdleFactor = defaultColdScale
	}
	if cfg.ScrollGestureGrace <= 0 {
		cfg.ScrollGestureGrace = defaultScrollGestureGrace
	}
	return cfg
}

// Pacer is a deterministic, zero-allocation, per-surface frame pacing state
// machine driven by monotonic timestamps. It delivers zero-wait cold wakes out
// of idle (FrameImmediate), engages display-aligned pacing on frame #2+ of
// continuous motion (FramePaced), and estimates rolling p95 frame cost for
// just-in-time frame starts before target presentation deadlines.
type Pacer struct {
	cfg Config

	hasFrame           bool
	motionActive       bool
	lastFrameAt        time.Duration
	frameStart         time.Duration
	lastSampleTime     time.Duration
	scrollGestureUntil time.Duration
	inFrame        bool
	frames         uint64
	coldWakes      uint64

	samples  [pacerWindow]time.Duration
	head     int
	count    int
	p95Cache time.Duration
	p95Dirty bool
}

// NewPacer constructs a Pacer with cfg.
func NewPacer(cfg Config) Pacer {
	return Pacer{cfg: resolveConfig(cfg)}
}

// SetRefreshPeriod updates the display refresh period when known (> 0).
func (p *Pacer) SetRefreshPeriod(period time.Duration) {
	if period > 0 {
		p.cfg.RefreshPeriod = period
	}
}

// RefreshPeriod returns the current display refresh period.
func (p *Pacer) RefreshPeriod() time.Duration {
	if p.cfg.RefreshPeriod <= 0 {
		return defaultRefresh
	}
	return p.cfg.RefreshPeriod
}

// SetMotionActive notifies the pacer whether an active spring/scroll/animation
// continues across frames (preventing hitch/30fps frames from tripping cold wakes).
func (p *Pacer) SetMotionActive(active bool) {
	p.motionActive = active
}

// MotionActive reports whether continuous animation/motion is active.
func (p *Pacer) MotionActive() bool {
	return p.motionActive
}

// NoteScrollGesture extends or clears the active precise-scroll grace window
// used to keep display-link pacing engaged across trackpad scroll events.
func (p *Pacer) NoteScrollGesture(now time.Duration, active bool) {
	if !active {
		p.scrollGestureUntil = 0
		return
	}
	grace := p.cfg.ScrollGestureGrace
	if grace <= 0 {
		grace = defaultScrollGestureGrace
	}
	p.scrollGestureUntil = now + grace
}

// ScrollGestureActive reports whether monotonic time now is within an active
// precise-scroll gesture window, clearing expired windows automatically.
func (p *Pacer) ScrollGestureActive(now time.Duration) bool {
	return p.ScrollGestureRemaining(now) > 0
}

// ScrollGestureRemaining reports the remaining wall-clock duration until the
// active scroll gesture grace window expires (0 if inactive or expired).
func (p *Pacer) ScrollGestureRemaining(now time.Duration) time.Duration {
	if p.scrollGestureUntil > 0 && now < p.scrollGestureUntil {
		return p.scrollGestureUntil - now
	}
	p.scrollGestureUntil = 0
	return 0
}

// SampleTime returns a monotonic animation/input evaluation timestamp for ev,
// preferring TargetPresent on paced SurfaceFrame events, then Timestamp,
// falling back to MonotonicNow, and clamping to preserve monotonicity.
func (p *Pacer) SampleTime(ev input.SurfaceEvent) time.Duration {
	return p.SampleTimeAt(ev, driver.MonotonicNow())
}

// EventTime returns the raw monotonic timestamp of ev (never clamped to a future
// frame presentation deadline), falling back lazily to nowFn or MonotonicNow
// only when ev.Timestamp <= 0.
func EventTime(ev input.SurfaceEvent, nowFn func() time.Duration) time.Duration {
	if ev.Timestamp > 0 {
		return ev.Timestamp
	}
	if nowFn != nil {
		return nowFn()
	}
	return driver.MonotonicNow()
}

// FrameSampleTime resolves a monotonic animation evaluation timestamp for a
// SurfaceFrame event, preferring TargetPresent, then Timestamp, then fallbackNow,
// clamping monotonically against prior animation samples.
func (p *Pacer) FrameSampleTime(ev input.SurfaceEvent, fallbackNow time.Duration) time.Duration {
	t := ev.TargetPresent
	if t <= 0 {
		t = ev.Timestamp
	}
	if t <= 0 {
		t = fallbackNow
	}
	if t <= 0 {
		t = p.lastSampleTime
	}
	if t < p.lastSampleTime {
		t = p.lastSampleTime
	}
	p.lastSampleTime = t
	return t
}

// SampleTimeAt resolves the event timestamp using fallbackNow if both TargetPresent
// and Timestamp are unset, clamping monotonically against prior samples.
func (p *Pacer) SampleTimeAt(ev input.SurfaceEvent, fallbackNow time.Duration) time.Duration {
	return p.FrameSampleTime(ev, fallbackNow)
}

// Request returns the FrameUrgency for a frame requested at monotonic time now.
// The first frame out of idle (or when uncapped) returns FrameImmediate; frames
// following closely after a previous frame or while MotionActive is set return
// FramePaced.
func (p *Pacer) Request(now time.Duration) input.FrameUrgency {
	if p.cfg.Uncapped {
		return input.FrameImmediate
	}
	if !p.hasFrame {
		return input.FrameImmediate
	}
	if p.motionActive {
		return input.FramePaced
	}
	coldGap := p.RefreshPeriod() * time.Duration(max(p.cfg.ColdIdleFactor, 1))
	if now-p.lastFrameAt >= coldGap {
		return input.FrameImmediate
	}
	return input.FramePaced
}

// RequestDiscrete returns the FrameUrgency for a discrete input/commit wake.
// Unlike Request (which paces rapid continuous wakes), discrete wakes stay
// FrameImmediate unless an animation or scroll gesture is actively running.
func (p *Pacer) RequestDiscrete(now time.Duration) input.FrameUrgency {
	if p.cfg.Uncapped {
		return input.FrameImmediate
	}
	if p.motionActive || p.ScrollGestureActive(now) {
		return input.FramePaced
	}
	return input.FrameImmediate
}

// BeginFrame records the start of a frame at monotonic time now.
func (p *Pacer) BeginFrame(now, refreshPeriod time.Duration) {
	if refreshPeriod > 0 {
		p.cfg.RefreshPeriod = refreshPeriod
	}
	if !p.hasFrame || now-p.lastFrameAt >= p.RefreshPeriod()*time.Duration(max(p.cfg.ColdIdleFactor, 1)) {
		p.coldWakes++
	}
	p.hasFrame = true
	p.lastFrameAt = now
	p.frameStart = now
	p.inFrame = true
	p.frames++
}

// EndFrame records the elapsed CPU/encode cost of the frame started by BeginFrame.
func (p *Pacer) EndFrame(now time.Duration) time.Duration {
	if !p.inFrame {
		return 0
	}
	p.inFrame = false
	cost := max(now-p.frameStart, 0)
	p.RecordCost(cost)
	return cost
}

// RecordCost pushes a measured frame duration into the fixed 32-sample ring.
func (p *Pacer) RecordCost(cost time.Duration) {
	if cost < 0 {
		cost = 0
	}
	p.samples[p.head] = cost
	p.head = (p.head + 1) % pacerWindow
	if p.count < pacerWindow {
		p.count++
	}
	p.p95Dirty = true
}

// P95 returns the 95th-percentile frame cost across the recent sample ring
// without heap allocations.
func (p *Pacer) P95() time.Duration {
	if p.count == 0 {
		return 0
	}
	if !p.p95Dirty {
		return p.p95Cache
	}
	var sorted [pacerWindow]time.Duration
	n := p.count
	copy(sorted[:n], p.samples[:n])
	for i := 1; i < n; i++ {
		v := sorted[i]
		j := i - 1
		for j >= 0 && sorted[j] > v {
			sorted[j+1] = sorted[j]
			j--
		}
		sorted[j+1] = v
	}
	idx := (n*95+99)/100 - 1
	idx = min(max(idx, 0), n-1)
	p.p95Cache = sorted[idx]
	p.p95Dirty = false
	return p.p95Cache
}

// JITBudget returns the lead time before targetPresent needed to finish a frame
// safely based on rolling p95 cost plus safety margin, clamped to [500µs, 85% refresh].
func (p *Pacer) JITBudget() time.Duration {
	margin := p.cfg.SafetyMargin
	if margin <= 0 {
		margin = defaultMargin
	}
	budget := p.P95() + margin
	if budget < minJITBudget {
		budget = minJITBudget
	}
	if maxBudget := p.RefreshPeriod() * 85 / 100; maxBudget > 0 && budget > maxBudget {
		budget = maxBudget
	}
	return budget
}

// JITStart computes the optimal monotonic start time for a frame targeting
// targetPresent. When targetPresent is zero, uncapped, or already inside the
// lead budget, it returns now so work begins immediately.
func (p *Pacer) JITStart(now, targetPresent time.Duration) time.Duration {
	if p.cfg.Uncapped || targetPresent <= 0 {
		return now
	}
	start := targetPresent - p.JITBudget()
	if start <= now {
		return now
	}
	return start
}

// Frames returns the total frames started on this Pacer.
func (p *Pacer) Frames() uint64 { return p.frames }

// ColdWakes returns how many frames woke out of idle with zero VSync wait.
func (p *Pacer) ColdWakes() uint64 { return p.coldWakes }

// ResetMotion clears active motion tracking so the next Request wakes immediately.
func (p *Pacer) ResetMotion() {
	p.hasFrame = false
	p.motionActive = false
	p.inFrame = false
	p.lastSampleTime = 0
}
