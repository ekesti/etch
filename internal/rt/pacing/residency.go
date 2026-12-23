package pacing

import (
	"ekesti.dev/etch/internal/gfx/gpu"
	"time"
)

const (
	defaultTier1ADelay = 2500 * time.Millisecond
	defaultTier1BDelay = 20 * time.Second
	defaultHiddenDelay = 500 * time.Millisecond
)

// ResidencyConfig controls the idle and hidden transition thresholds for the
// 3-tier surface residency state machine. Zero fields use defaults.
type ResidencyConfig struct {
	Tier1ADelay          time.Duration
	UnfocusedTier1ADelay time.Duration
	Tier1BDelay          time.Duration
	HiddenDelay          time.Duration
}

func resolveResidencyConfig(cfg ResidencyConfig) ResidencyConfig {
	if cfg.Tier1ADelay <= 0 {
		cfg.Tier1ADelay = defaultTier1ADelay
	}
	if cfg.UnfocusedTier1ADelay <= 0 {
		cfg.UnfocusedTier1ADelay = cfg.Tier1ADelay / 2
	}
	if cfg.Tier1BDelay <= 0 {
		cfg.Tier1BDelay = defaultTier1BDelay
	}
	if cfg.Tier1BDelay < cfg.Tier1ADelay {
		cfg.Tier1BDelay = cfg.Tier1ADelay
	}
	if cfg.UnfocusedTier1ADelay > cfg.Tier1BDelay {
		cfg.UnfocusedTier1ADelay = cfg.Tier1BDelay
	}
	if cfg.HiddenDelay <= 0 {
		cfg.HiddenDelay = defaultHiddenDelay
	}
	return cfg
}

// Residency is a pure monotonic state machine tracking surface residency tiers:
//   - Active -> Tier1A (short visible idle, ~2.5s) -> Tier1B (deep visible idle, ~20s)
//   - Hidden/occluded -> ResidencyHidden (after ~500ms grace)
//   - OS memory pressure -> ResidencyLowMemory (immediate)
//
// It owns zero timers or goroutines; callers arm a single one-shot wake only
// when nextCheck > 0, keeping settled idle surfaces at 0 wakeups/sec.
type Residency struct {
	cfg         ResidencyConfig
	tier        gpu.ResidencyTier
	started     bool
	lastActive  time.Duration
	hidden      bool
	hiddenSince time.Duration
	focused     bool
	lowMemory   bool
}

// NewResidency constructs a Residency state machine starting in ResidencyActive.
func NewResidency(cfg ResidencyConfig) Residency {
	return Residency{
		cfg:     resolveResidencyConfig(cfg),
		tier:    gpu.ResidencyActive,
		focused: true,
	}
}

// Tier returns the current residency tier.
func (r *Residency) Tier() gpu.ResidencyTier { return r.tier }

// Hidden reports whether the surface is currently marked hidden/occluded.
func (r *Residency) Hidden() bool { return r.hidden }

// LowMemory reports whether OS low-memory pressure is currently active.
func (r *Residency) LowMemory() bool { return r.lowMemory }

// MarkActive records frame or input activity at monotonic time now.
// Low-memory pressure remains active until SetLowMemory(false, now) is called.
func (r *Residency) MarkActive(now time.Duration) (tier gpu.ResidencyTier, nextCheck time.Duration, changed bool) {
	r.started = true
	r.lastActive = now
	return r.Eval(now)
}

// SetHidden records visibility/occlusion changes at monotonic time now.
func (r *Residency) SetHidden(hidden bool, now time.Duration) (tier gpu.ResidencyTier, nextCheck time.Duration, changed bool) {
	if !r.started {
		r.started = true
		r.lastActive = now
	}
	if hidden && !r.hidden {
		r.hiddenSince = now
	} else if !hidden && r.hidden {
		r.lastActive = now
	}
	r.hidden = hidden
	return r.Eval(now)
}

// SetFocused records window focus state at monotonic time now.
func (r *Residency) SetFocused(focused bool, now time.Duration) (tier gpu.ResidencyTier, nextCheck time.Duration, changed bool) {
	if !r.started {
		r.started = true
		r.lastActive = now
	}
	r.focused = focused
	if focused && !r.hidden {
		r.lastActive = now
	}
	return r.Eval(now)
}

// SetLowMemory signals OS memory pressure at monotonic time now.
func (r *Residency) SetLowMemory(low bool, now time.Duration) (tier gpu.ResidencyTier, nextCheck time.Duration, changed bool) {
	if !r.started {
		r.started = true
		r.lastActive = now
	}
	r.lowMemory = low
	return r.Eval(now)
}

// Eval computes the current residency tier at monotonic time now and returns
// nextCheck > 0 when a future idle/hidden transition is scheduled, or 0 once
// settled (no timer needed).
func (r *Residency) Eval(now time.Duration) (tier gpu.ResidencyTier, nextCheck time.Duration, changed bool) {
	if !r.started {
		r.started = true
		r.lastActive = now
	}
	cfg := resolveResidencyConfig(r.cfg)
	var next gpu.ResidencyTier
	switch {
	case r.lowMemory:
		next = gpu.ResidencyLowMemory
		nextCheck = 0
	case r.hidden:
		elapsed := max(now-r.hiddenSince, 0)
		if elapsed >= cfg.HiddenDelay {
			next = gpu.ResidencyHidden
			nextCheck = 0
		} else {
			next = r.visibleTier(now, cfg)
			nextCheck = cfg.HiddenDelay - elapsed
		}
	default:
		tier1ADelay := r.tier1ADelay(cfg)
		elapsed := max(now-r.lastActive, 0)
		switch {
		case elapsed >= cfg.Tier1BDelay:
			next = gpu.ResidencyTier1B
			nextCheck = 0
		case elapsed >= tier1ADelay:
			next = gpu.ResidencyTier1A
			nextCheck = cfg.Tier1BDelay - elapsed
		default:
			next = gpu.ResidencyActive
			nextCheck = tier1ADelay - elapsed
		}
	}
	changed = next != r.tier
	r.tier = next
	return next, nextCheck, changed
}

// NextDeadline evaluates residency at now and returns the absolute monotonic
// deadline for the next transition (0 when settled).
func (r *Residency) NextDeadline(now time.Duration) (tier gpu.ResidencyTier, deadline time.Duration, changed bool) {
	tier, nextCheck, changed := r.Eval(now)
	if nextCheck > 0 {
		deadline = now + nextCheck
	}
	return tier, deadline, changed
}

func (r *Residency) tier1ADelay(cfg ResidencyConfig) time.Duration {
	if !r.focused {
		return cfg.UnfocusedTier1ADelay
	}
	return cfg.Tier1ADelay
}

func (r *Residency) visibleTier(now time.Duration, cfg ResidencyConfig) gpu.ResidencyTier {
	elapsed := max(now-r.lastActive, 0)
	switch {
	case elapsed >= cfg.Tier1BDelay:
		return gpu.ResidencyTier1B
	case elapsed >= r.tier1ADelay(cfg):
		return gpu.ResidencyTier1A
	default:
		return gpu.ResidencyActive
	}
}
