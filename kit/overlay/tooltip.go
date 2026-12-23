package overlay

import (
	"time"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// TooltipGroup provides a shared HoverDelayGroup through ui.Context so sibling
// tooltips coordinate warmup and instant handoff across triggers.
var TooltipGroup = ui.NewEnvKey[*focus.HoverDelayGroup](nil)

// ProvideTooltipGroup creates and retains a HoverDelayGroup for all Tooltip
// descendants within body.
func ProvideTooltipGroup(c *ui.Ctx, opts focus.HoverDelayOpts, body func()) {
	if body == nil {
		return
	}
	grp := focus.UseHoverDelayGroup(c, opts)
	ui.Provide(c, TooltipGroup, grp, body)
}

// TooltipOpts configures a headless Tooltip overlay.
type TooltipOpts struct {
	Group         *focus.HoverDelayGroup
	OpenDelay     time.Duration // defaults to group OpenDelay or 400ms unless > 0 or HasOpenDelay is true
	HasOpenDelay  bool          // set true to explicitly pass OpenDelay: 0 (instant open)
	CloseDelay    time.Duration // defaults to group CloseDelay or 0 unless > 0 or HasCloseDelay is true
	HasCloseDelay bool          // set true to explicitly pass CloseDelay: 0 overriding a group CloseDelay
	Interactive   bool
	BridgeGrace   time.Duration
	ZOrder        int32
	Anchor        ui.AnchorOpts
	Disabled      bool
	Label         string
	Description   string
	TestID        string
	Transition    ui.TransitionSpec
}

type tooltipSlot struct {
	open             ui.State[bool]
	wantOpen         ui.State[bool]
	pendingOpen      ui.State[bool]
	pendingClose     ui.State[bool]
	trigRef          ui.Ref
	tipRef           ui.Ref
	o                TooltipOpts
	grp              *focus.HoverDelayGroup
	openDelay        time.Duration
	closeDelay       time.Duration
	leaveDelay       time.Duration
	openDeadline     time.Duration
	hasOpenDeadline  bool
	closeDeadline    time.Duration
	hasCloseDeadline bool
	lastTS           time.Duration
	lastClock        time.Duration
	hasLastClock     bool
	nowFn            func() time.Duration
	groupID          uint64
	groupBound       *focus.HoverDelayGroup
	trigHover        bool
	tipHover         bool
	hoverWant        bool
	focusWant        bool
}

func (s *tooltipSlot) recordEventTS(ts time.Duration) {
	if ts > 0 {
		s.lastTS = ts
		if s.nowFn != nil {
			s.lastClock = s.nowFn()
			s.hasLastClock = true
		}
	}
}

func (s *tooltipSlot) resolveEventTS(ev *ui.InputEvent) time.Duration {
	var ts time.Duration
	if ev != nil {
		ts = ev.Timestamp
	}
	if ts <= 0 {
		if s.lastTS > 0 {
			return s.currentTS()
		}
		return 0
	}
	// If ui synthesized ev.Timestamp from v.Now() on a zero-timestamp event while
	// this slot tracks a higher monotonic event-timestamp domain, stay in the
	// event-timestamp domain instead of stepping lastTS backwards.
	if s.lastTS > 0 && ts < s.lastTS && s.nowFn != nil && ts == s.nowFn() {
		return s.currentTS()
	}
	s.recordEventTS(ts)
	return ts
}

func (s *tooltipSlot) currentTS() time.Duration {
	if s.lastTS > 0 {
		if s.hasLastClock && s.nowFn != nil {
			if delta := s.nowFn() - s.lastClock; delta > 0 {
				return s.lastTS + delta
			}
		}
		return s.lastTS
	}
	if s.nowFn != nil {
		return s.nowFn()
	}
	return 0
}

func (s *tooltipSlot) Dispose() {
	if s.groupBound != nil && s.groupID != 0 {
		if s.open.Peek() {
			s.groupBound.Deactivate(s.groupID, s.currentTS())
		}
		s.groupID = 0
		s.groupBound = nil
	}
}

func useTooltipSlot(c *ui.Ctx, o TooltipOpts) *tooltipSlot {
	grp := o.Group
	if grp == nil {
		grp = TooltipGroup.Get(c)
	}
	slot := ui.Use[tooltipSlot](c)
	if c != nil {
		slot.nowFn = c.Now
	}
	if slot.groupBound != grp {
		if slot.groupBound != nil && slot.groupID != 0 {
			if slot.open.Peek() {
				slot.groupBound.Deactivate(slot.groupID, slot.currentTS())
			}
		}
		slot.groupBound = grp
		if grp != nil {
			slot.groupID = grp.AllocID()
		} else {
			slot.groupID = 0
		}
	}
	openDelay := 400 * time.Millisecond
	if o.OpenDelay > 0 || o.HasOpenDelay {
		openDelay = max(o.OpenDelay, 0)
	} else if grp != nil {
		openDelay = grp.OpenDelay()
	}
	closeDelay := time.Duration(0)
	if o.CloseDelay > 0 || o.HasCloseDelay {
		closeDelay = max(o.CloseDelay, 0)
	} else if grp != nil {
		closeDelay = grp.CloseDelay()
	}
	bridgeGrace := o.BridgeGrace
	if o.Interactive && bridgeGrace <= 0 {
		bridgeGrace = 100 * time.Millisecond
	}
	leaveDelay := closeDelay
	if o.Interactive && leaveDelay < bridgeGrace {
		leaveDelay = bridgeGrace
	}
	slot.o = o
	slot.grp = grp
	slot.openDelay = openDelay
	slot.closeDelay = closeDelay
	slot.leaveDelay = leaveDelay
	return slot
}

func (s *tooltipSlot) closeImmediate(ts time.Duration) {
	s.trigHover = false
	s.tipHover = false
	s.hoverWant = false
	s.focusWant = false
	s.hasOpenDeadline = false
	s.hasCloseDeadline = false
	s.wantOpen.Set(false)
	s.pendingOpen.Set(false)
	s.pendingClose.Set(false)
	if s.open.Peek() {
		s.open.Set(false)
		if s.grp != nil {
			s.grp.Deactivate(s.groupID, ts)
		}
	}
}

func (s *tooltipSlot) showImmediate() {
	s.hasOpenDeadline = false
	s.hasCloseDeadline = false
	s.pendingOpen.Set(false)
	s.pendingClose.Set(false)
	if s.grp != nil {
		s.grp.Activate(s.groupID)
	}
	s.open.Set(true)
}

func (s *tooltipSlot) scheduleLeave(ts time.Duration) {
	s.hoverWant = s.trigHover || (s.o.Interactive && s.tipHover)
	if s.hoverWant || s.focusWant {
		return
	}
	s.hasOpenDeadline = false
	s.wantOpen.Set(false)
	s.pendingOpen.Set(false)
	if !s.open.Peek() {
		return
	}
	if s.leaveDelay <= 0 {
		s.closeImmediate(ts)
	} else {
		s.closeDelay = s.leaveDelay
		s.hasCloseDeadline = false
		s.pendingClose.Set(true)
	}
}

func (s *tooltipSlot) onHoverChange(entered bool, ev *ui.InputEvent) {
	ts := s.resolveEventTS(ev)
	if s.o.Disabled {
		return
	}
	if entered {
		s.trigHover = true
		s.hoverWant = true
		s.hasCloseDeadline = false
		s.pendingClose.Set(false)
		s.wantOpen.Set(true)
		if s.open.Peek() {
			return
		}
		delay := s.openDelay
		if s.grp != nil && s.grp.IsWarm(ts) {
			delay = 0
		}
		if delay <= 0 {
			s.showImmediate()
		} else {
			s.openDelay = delay
			s.hasOpenDeadline = false
			s.pendingOpen.Set(true)
		}
		return
	}
	s.trigHover = false
	s.scheduleLeave(ts)
}

func (s *tooltipSlot) onTipHover(entered bool, ev *ui.InputEvent) {
	ts := s.resolveEventTS(ev)
	if !s.o.Interactive || s.o.Disabled {
		return
	}
	if entered {
		s.tipHover = true
		s.hoverWant = true
		s.hasCloseDeadline = false
		s.pendingClose.Set(false)
		s.wantOpen.Set(true)
		return
	}
	s.tipHover = false
	s.scheduleLeave(ts)
}

func (s *tooltipSlot) wireTrigger(h ui.Node) ui.Node {
	return h.
		Ref(&s.trigRef).
		Input(ui.Input{
			OnPointerHover: s.onHoverChange,
			OnPointerDown: func(ev *ui.InputEvent) {
				ts := s.resolveEventTS(ev)
				s.closeImmediate(ts)
			},
			OnKeyDown: func(ev *ui.InputEvent) {
				if ev.Key == input.KeyEscape && (s.open.Peek() || s.pendingOpen.Peek()) {
					ts := s.resolveEventTS(ev)
					s.closeImmediate(ts)
					ev.StopPropagation()
				}
			},
		}).
		OnFocus(func(visible bool) {
			if s.o.Disabled || !visible {
				return
			}
			s.focusWant = true
			s.wantOpen.Set(true)
			s.showImmediate()
		}).
		OnBlur(func() {
			if !s.focusWant {
				return
			}
			if s.o.Interactive && s.tipRef.FocusWithin(nil) {
				return
			}
			s.focusWant = false
			if s.hoverWant {
				return
			}
			s.closeImmediate(s.currentTS())
		}).
		AddDescribedBy(&s.tipRef)
}

func defaultTooltipAnchor(anchor ui.AnchorOpts) ui.AnchorOpts {
	if anchor == (ui.AnchorOpts{}) {
		return ui.AnchorOpts{
			Side:   ui.AnchorBottom,
			Align:  ui.AnchorCenter,
			Offset: 6,
			Margin: 6,
		}
	}
	return anchor
}

// Tooltip attaches virtual-clock hover and keyboard-focus tooltip behavior to
// a trigger handle and renders content inside a pass-through, anchored portal
// with RoleTooltip and DescribedBy linkage. It returns the trigger handle
// (style it inside renderTrigger).
func Tooltip(
	c *ui.Ctx,
	renderTrigger func(c *ui.Ctx, h ui.Node),
	renderTip func(c *ui.Ctx, h ui.Node, st OverlayState),
	opts ...TooltipOpts,
) ui.Node {
	var o TooltipOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	anchor := defaultTooltipAnchor(o.Anchor)
	slot := useTooltipSlot(c, o)
	trigH := ui.Box(c).Focusable().Disabled(o.Disabled)
	if renderTrigger != nil {
		renderTrigger(c, trigH)
	}
	out := slot.wireTrigger(trigH)
	ui.Scope(c, func(c *ui.Ctx) {
		renderTooltipPortal(c, slot, anchor, renderTip)
	})
	return out
}

// AttachTooltip attaches virtual-clock hover and keyboard-focus tooltip behavior
// to an already-created trigger handle el and renders content inside a
// pass-through, anchored portal with RoleTooltip and DescribedBy linkage.
func AttachTooltip(
	c *ui.Ctx,
	el ui.Node,
	renderTip func(c *ui.Ctx, h ui.Node, st OverlayState),
	opts ...TooltipOpts,
) ui.Node {
	if c == nil || el.Key() == 0 {
		return el
	}
	var o TooltipOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	anchor := defaultTooltipAnchor(o.Anchor)
	// Key slot allocation and the portal scope by el.Key() (plus a widget tag
	// so composing AttachTooltip with AttachPopover/AttachContextMenu on the same
	// handle never collides). Handlers and DescribedBy stay in the caller's scope
	// (which owns el) so hover/open/close rebuilds never chain duplicate closures.
	ui.Key(c, el.Key(), func() {
		ui.Key(c, "tooltip", func() {
			slot := useTooltipSlot(c, o)
			el = slot.wireTrigger(el)
			ui.Scope(c, func(c *ui.Ctx) {
				renderTooltipPortal(c, slot, anchor, renderTip)
			})
		})
	})
	return el
}

func renderTooltipPortal(
	c *ui.Ctx,
	slot *tooltipSlot,
	anchor ui.AnchorOpts,
	renderTip func(c *ui.Ctx, h ui.Node, st OverlayState),
) {
	o := slot.o
	grp := slot.grp

	isOpen := slot.open.Get(c)
	wantOpen := slot.wantOpen.Get(c)
	pendingOpen := slot.pendingOpen.Get(c)
	pendingClose := slot.pendingClose.Get(c)

	if grp != nil && isOpen {
		activeID := grp.ActiveID(c)
		if activeID != 0 && activeID != slot.groupID {
			slot.trigHover = false
			slot.tipHover = false
			slot.hoverWant = false
			slot.focusWant = false
			slot.hasOpenDeadline = false
			slot.hasCloseDeadline = false
			slot.wantOpen.Set(false)
			slot.pendingOpen.Set(false)
			slot.pendingClose.Set(false)
			slot.open.Set(false)
			isOpen = false
		}
	}

	if o.Disabled {
		slot.trigHover = false
		slot.tipHover = false
		slot.hoverWant = false
		slot.focusWant = false
		slot.hasOpenDeadline = false
		slot.hasCloseDeadline = false
		if isOpen {
			slot.open.Set(false)
			isOpen = false
			if grp != nil {
				grp.Deactivate(slot.groupID, slot.currentTS())
			}
		}
		slot.wantOpen.Set(false)
		slot.pendingOpen.Set(false)
		slot.pendingClose.Set(false)
		wantOpen = false
		pendingOpen = false
		pendingClose = false
	}

	if slot.focusWant && o.Interactive && !o.Disabled {
		if !slot.trigRef.FocusWithin(c) && !slot.tipRef.FocusWithin(c) {
			slot.focusWant = false
			if !slot.hoverWant {
				slot.hasOpenDeadline = false
				slot.hasCloseDeadline = false
				slot.wantOpen.Set(false)
				slot.pendingOpen.Set(false)
				slot.pendingClose.Set(false)
				if isOpen {
					slot.open.Set(false)
					isOpen = false
					if grp != nil {
						grp.Deactivate(slot.groupID, slot.currentTS())
					}
				}
				wantOpen = false
				pendingOpen = false
				pendingClose = false
			}
		}
	}

	now := c.Now()
	if pendingOpen && !isOpen && wantOpen && !o.Disabled {
		if !slot.hasOpenDeadline {
			slot.openDeadline = now + slot.openDelay
			slot.hasOpenDeadline = true
		}
		if now >= slot.openDeadline {
			slot.hasOpenDeadline = false
			slot.pendingOpen.Set(false)
			if slot.wantOpen.Peek() && !slot.o.Disabled {
				if slot.grp != nil {
					slot.grp.Activate(slot.groupID)
				}
				slot.open.Set(true)
				isOpen = true
			}
		} else {
			c.WakeAfter(slot.openDeadline - now)
		}
	} else {
		slot.hasOpenDeadline = false
	}

	closeTimerDelay := slot.closeDelay
	if closeTimerDelay <= 0 {
		closeTimerDelay = slot.leaveDelay
	}
	if pendingClose && isOpen && !wantOpen {
		if !slot.hasCloseDeadline {
			slot.closeDeadline = now + closeTimerDelay
			slot.hasCloseDeadline = true
		}
		if now >= slot.closeDeadline {
			slot.hasCloseDeadline = false
			slot.pendingClose.Set(false)
			if !slot.wantOpen.Peek() && slot.open.Peek() {
				slot.open.Set(false)
				isOpen = false
				if slot.grp != nil {
					slot.grp.Deactivate(slot.groupID, slot.currentTS())
				}
			}
		} else {
			c.WakeAfter(slot.closeDeadline - now)
		}
	} else {
		slot.hasCloseDeadline = false
	}

	zOrder := o.ZOrder
	if zOrder == 0 {
		zOrder = 20000
	}
	shown := isOpen && !o.Disabled
	runOverlayTransition(c, shown, o.Transition, func(c *ui.Ctx, st OverlayState) {
		portal := ui.Box(c).Portal(ui.PortalOpts{
			ZOrder:          zOrder,
			ModalExempt:     true,
			DismissOnEscape: shown,
			AnchorRef:       &slot.trigRef,
			Anchor:          anchor,
			OnDismiss: func(ui.DismissReason) {
				slot.closeImmediate(slot.currentTS())
			},
		}).
			Ref(&slot.tipRef).
			Access(ui.Access{
				Role:        input.RoleTooltip,
				Label:       o.Label,
				Description: o.Description,
			})
		if o.Interactive {
			portal = portal.Input(ui.Input{
				OnPointerHover: slot.onTipHover,
			})
		} else {
			portal = portal.PassThrough()
		}
		if renderTip != nil {
			renderTip(c, portal, st)
		}
	})
}
