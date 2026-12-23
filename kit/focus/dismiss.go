package focus

import (
	"time"

	"ekesti.dev/etch/ui"
)

// DismissReason aliases ui.DismissReason so all overlays share one dismiss-reason type.
type DismissReason = ui.DismissReason

const (
	DismissProgrammatic = ui.DismissProgrammatic
	DismissEscape       = ui.DismissEscape
	DismissOutside      = ui.DismissOutside
	DismissSelection    = ui.DismissSelection
	DismissBlur         = ui.DismissBlur
)

// HoverDelayOpts configures shared warmup/cooldown hover delays (e.g. TooltipGroup).
type HoverDelayOpts struct {
	OpenDelay  time.Duration // Default 400ms before first tooltip opens.
	CloseDelay time.Duration // Default 0ms on pointer leave.
	SkipDelay  time.Duration // Default 300ms cooldown window for instant handoff.
}

// HoverDelayGroup coordinates hover warmup/cooldown across related triggers
// using virtual-clock timestamps (zero goroutines or wall-clock timers).
type HoverDelayGroup struct {
	opts       HoverDelayOpts
	activeID   ui.State[uint64]
	lastClose  time.Duration
	hasClosed  bool
	warmUntil  time.Duration
	hasOpenNow bool
	nextID     uint64
}

func initHoverDelayGroup(g *HoverDelayGroup, opts ...HoverDelayOpts) {
	var o HoverDelayOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.OpenDelay == 0 {
		o.OpenDelay = 400 * time.Millisecond
	}
	if o.SkipDelay == 0 {
		o.SkipDelay = 300 * time.Millisecond
	}
	g.opts = o
}

// NewHoverDelayGroup returns a HoverDelayGroup ready to coordinate tooltip triggers.
func NewHoverDelayGroup(opts ...HoverDelayOpts) *HoverDelayGroup {
	g := &HoverDelayGroup{}
	initHoverDelayGroup(g, opts...)
	return g
}

// UseHoverDelayGroup pins a HoverDelayGroup created with NewHoverDelayGroup to the active ui.Scope.
func UseHoverDelayGroup(c *ui.Ctx, opts ...HoverDelayOpts) *HoverDelayGroup {
	return ui.Use(c, func(g *HoverDelayGroup) { initHoverDelayGroup(g, opts...) })
}

// AllocID allocates a unique non-zero member ID within this group.
func (g *HoverDelayGroup) AllocID() uint64 {
	if g == nil {
		return 1
	}
	g.nextID++
	return g.nextID
}

// OpenDelay returns the configured initial open delay.
func (g *HoverDelayGroup) OpenDelay() time.Duration {
	if g == nil {
		return 400 * time.Millisecond
	}
	return g.opts.OpenDelay
}

// CloseDelay returns the configured close delay.
func (g *HoverDelayGroup) CloseDelay() time.Duration {
	if g == nil {
		return 0
	}
	return g.opts.CloseDelay
}

// EffectiveOpenDelay returns 0 when another group member was recently open within
// SkipDelay, or OpenDelay otherwise.
func (g *HoverDelayGroup) EffectiveOpenDelay(now time.Duration) time.Duration {
	if g == nil {
		return 400 * time.Millisecond
	}
	if g.IsWarm(now) {
		return 0
	}
	return g.opts.OpenDelay
}

// IsWarm reports whether another tooltip in the group is open or closed within SkipDelay.
func (g *HoverDelayGroup) IsWarm(now time.Duration) bool {
	if g == nil {
		return false
	}
	if g.hasOpenNow && g.activeID.Peek() != 0 {
		return true
	}
	return g.hasClosed && now > 0 && now >= g.lastClose && now <= g.warmUntil
}

// ActiveID subscribes the caller's scope (when c != nil) to the currently open
// group member ID, returning 0 when none is active.
func (g *HoverDelayGroup) ActiveID(c *ui.Ctx) uint64 {
	if g == nil {
		return 0
	}
	if c == nil {
		return g.activeID.Peek()
	}
	return g.activeID.Get(c)
}

// Activate marks id as the sole active open member in the group.
func (g *HoverDelayGroup) Activate(id uint64) {
	if g == nil || id == 0 {
		return
	}
	g.hasOpenNow = true
	if g.activeID.Peek() != id {
		g.activeID.Set(id)
	}
}

// Deactivate clears active state if id is currently active and starts the
// SkipDelay warmup window. Calls for non-active members are ignored so
// unmounting or blurring an inactive tooltip cannot clobber or fabricate warmup.
func (g *HoverDelayGroup) Deactivate(id uint64, now time.Duration) {
	if g == nil || id == 0 || g.activeID.Peek() != id {
		return
	}
	g.activeID.Set(0)
	g.hasOpenNow = false
	g.hasClosed = true
	g.lastClose = now
	g.warmUntil = now + g.opts.SkipDelay
}
