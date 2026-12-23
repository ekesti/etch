package overlay

import (
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// PopoverOpts configures a headless Popover anchored to its trigger.
//
// Disabled marks the trigger disabled, ignores activation, and closes an open
// popover. OnBeforeDismiss is consulted before every dismissal (Escape,
// outside click, trigger toggle, PopoverContent.Close); returning false vetoes
// it. OnOpenChange reports synchronous open-state transitions (opening via
// trigger click/keyboard/AT, closing via dismiss or becoming Disabled).
// OnDismiss reports the exact ui.DismissReason after the popover closed.
type PopoverOpts struct {
	Anchor             ui.AnchorOpts
	ZOrder             int32
	Modal              bool
	Disabled           bool
	NoDismissOnOutside bool
	NoDismissOnEscape  bool
	FocusTrap          bool
	HasPopup           input.AccessPopup
	Label              string
	Description        string
	TestID             string
	Transition         ui.TransitionSpec
	OnOpenChange       func(bool)
	OnBeforeDismiss    func(ui.DismissReason) bool
	OnDismiss          func(ui.DismissReason)
}

// PopoverContent exposes the live overlay portal handle, transition lifecycle,
// trigger key, and programmatic Close callback to renderContent.
type PopoverContent struct {
	Handle     ui.Node
	State      OverlayState
	TriggerKey ui.NodeKey
	Close      func()
}

// popoverSlot is the retained per-popover controller. Trigger handlers are
// methods reading the latest open state/options at event time, so they can be
// registered from whichever scope owns the trigger node.
type popoverSlot struct {
	open                 *ui.State[bool]
	o                    PopoverOpts
	trigRef, portalRef   *ui.Ref
	baseAccess           ui.Access
	hasBaseAccess        bool
	justDismissedOutside bool
	suppressNextClick    bool
	wasDisabled          bool
}

// applyDisabled sets the disabled flag only when it is (or was) set, keeping the
// common enabled path free of per-build focus/semantic invalidation.
func applyDisabled(h ui.Node, disabled bool, was *bool) ui.Node {
	if disabled || *was {
		h = h.Disabled(disabled)
		*was = disabled
	}
	return h
}

func (s *popoverSlot) isOpen() bool { return s.open != nil && s.open.Peek() }

// dismiss closes the popover for reason r unless vetoed; it reports whether the
// popover was closed.
func (s *popoverSlot) dismiss(r ui.DismissReason) bool {
	if s.open != nil && !s.open.Peek() {
		return false
	}
	if s.o.OnBeforeDismiss != nil && !s.o.OnBeforeDismiss(r) {
		return false
	}
	if s.open != nil {
		s.open.Set(false)
	}
	if r == ui.DismissEscape || (r == ui.DismissProgrammatic && s.portalRef.FocusWithin(nil)) {
		s.trigRef.Focus()
	}
	if s.o.OnOpenChange != nil {
		s.o.OnOpenChange(false)
	}
	if s.o.OnDismiss != nil {
		s.o.OnDismiss(r)
	}
	return true
}

func (s *popoverSlot) close() { s.dismiss(ui.DismissProgrammatic) }

func (s *popoverSlot) toggle() {
	if s.open == nil || s.o.Disabled {
		return
	}
	if s.open.Peek() {
		s.dismiss(ui.DismissProgrammatic)
	} else {
		s.open.Set(true)
		if s.o.OnOpenChange != nil {
			s.o.OnOpenChange(true)
		}
	}
}

func (s *popoverSlot) onPointerDown(ev *ui.InputEvent) {
	if ev.Button != 0 {
		return
	}
	s.suppressNextClick = s.justDismissedOutside
	s.justDismissedOutside = false
}

func (s *popoverSlot) onPointerCancel(*ui.InputEvent) { s.suppressNextClick = false }

func (s *popoverSlot) onClick(*ui.InputEvent) {
	if s.suppressNextClick {
		s.suppressNextClick = false
		return
	}
	s.toggle()
}

// isPlainKey reports whether ev matches key without shortcut modifiers (Ctrl,
// Super, or Alt) so modified presses reach window shortcuts.
func isPlainKey(ev *ui.InputEvent, key input.Key) bool {
	return ev != nil && ev.Key == key && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0
}

// isPlainActivateKey reports whether ev is Enter or Space without shortcut
// modifiers (Ctrl, Super, or Alt) so modified presses reach window shortcuts.
func isPlainActivateKey(ev *ui.InputEvent) bool {
	return isPlainKey(ev, input.KeyEnter) || isPlainKey(ev, input.KeySpace)
}

func (s *popoverSlot) onTriggerKey(ev *ui.InputEvent) {
	if s.o.Disabled {
		return
	}
	switch ev.Key {
	case input.KeyEnter, input.KeySpace:
		if !isPlainActivateKey(ev) {
			return
		}
		s.suppressNextClick = false
		s.toggle()
		ev.StopPropagation()
	case input.KeyEscape:
		s.onContentKey(ev)
	}
}

func (s *popoverSlot) onContentKey(ev *ui.InputEvent) {
	if ev.Key == input.KeyEscape && !s.o.NoDismissOnEscape && s.isOpen() {
		s.suppressNextClick = false
		s.dismiss(ui.DismissEscape)
		ev.StopPropagation()
	}
}

func (s *popoverSlot) onAction(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
	if kind == input.AccessPress && !s.o.Disabled {
		s.suppressNextClick = false
		s.toggle()
		return true
	}
	return false
}

func (s *popoverSlot) onPortalDismiss(r ui.DismissReason) {
	if s.dismiss(r) && r == ui.DismissOutside {
		s.justDismissedOutside = true
	}
}

// wire registers the trigger's event handlers on h. Handlers chain in ui, so
// wire must run in the scope that owns h's node (once per build of that node).
func (s *popoverSlot) wire(h ui.Node) ui.Node {
	return h.
		Ref(s.trigRef).
		Focusable().
		Input(ui.Input{OnPointerDown: s.onPointerDown, OnPointerCancel: s.onPointerCancel}).
		OnClick(s.onClick).
		OnKeyDown(s.onTriggerKey)
}

func popoverContentRole(popup input.AccessPopup) input.AccessRole {
	switch popup {
	case input.PopupMenu:
		return input.RoleMenu
	case input.PopupListBox:
		return input.RoleList
	case input.PopupTree:
		return input.RoleTree
	case input.PopupGrid:
		return input.RoleGrid
	case input.PopupDialog:
		return input.RoleDialog
	default:
		return input.RolePopup
	}
}

func usePopoverSlot(c *ui.Ctx, open *ui.State[bool], o PopoverOpts) *popoverSlot {
	slot := ui.Use[popoverSlot](c)
	slot.trigRef = ui.Use[ui.Ref](c)
	slot.portalRef = ui.Use[ui.Ref](c)
	slot.open, slot.o = open, o
	return slot
}

// Popover renders an accessible trigger button and an anchored portal overlay
// whose visibility is controlled by open. The trigger toggles on click,
// Enter/Space, and AT press; Escape and outside clicks dismiss. It returns the
// trigger handle (style it inside renderTrigger; the returned handle is for
// keys and composition such as AttachTooltip).
func Popover(
	c *ui.Ctx,
	open *ui.State[bool],
	renderTrigger func(c *ui.Ctx, h ui.Node, open bool),
	renderContent func(c *ui.Ctx, p PopoverContent),
	opts ...PopoverOpts,
) ui.Node {
	var o PopoverOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var out ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		slot := usePopoverSlot(c, open, o)
		trigH := slot.wire(ui.Box(c))
		out = renderPopover(c, slot, trigH, false, renderTrigger, renderContent)
	})
	return out
}

// AttachPopover attaches Popover trigger behavior (toggle on click,
// Enter/Space, and AT press; Escape/outside dismissal; expanded/has-popup/
// controls semantics) to an already-created handle el, and renders the
// anchored overlay. Existing Access fields on el (such as Role, Label,
// Description, TestID, States, and OnAction from control.Button) are preserved
// and merged rather than overwritten. AttachPopover must be called in the same
// build that created el; it returns el.
func AttachPopover(
	c *ui.Ctx,
	el ui.Node,
	open *ui.State[bool],
	renderContent func(c *ui.Ctx, p PopoverContent),
	opts ...PopoverOpts,
) ui.Node {
	if c == nil || el.Key() == 0 {
		return el
	}
	var o PopoverOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	// Key slot allocation and the portal scope by el.Key() (plus a widget tag
	// so composing AttachPopover with AttachTooltip/AttachContextMenu on the same
	// handle never collides). Handlers stay in the caller's scope (which owns el)
	// so a popover-only rebuild never chains duplicate handlers onto el.
	ui.Key(c, el.Key(), func() {
		ui.Key(c, "popover", func() {
			slot := usePopoverSlot(c, open, o)
			el.UpdateAccess(func(a *ui.Access) {
				slot.baseAccess = *a
				slot.hasBaseAccess = true
			})
			el = slot.wire(el).AddControls(slot.portalRef)
			ui.Scope(c, func(c *ui.Ctx) {
				renderPopover(c, slot, el, true, nil, renderContent)
			})
		})
	})
	return el
}

func renderPopover(
	c *ui.Ctx,
	slot *popoverSlot,
	trigH ui.Node,
	attached bool,
	renderTrigger func(c *ui.Ctx, h ui.Node, open bool),
	renderContent func(c *ui.Ctx, p PopoverContent),
) ui.Node {
	o := slot.o
	open := slot.open
	dismissOutside := !o.NoDismissOnOutside
	dismissEscape := !o.NoDismissOnEscape
	hasPopup := o.HasPopup
	if hasPopup == 0 {
		hasPopup = input.PopupDialog
	}
	anchor := o.Anchor
	if anchor == (ui.AnchorOpts{}) {
		anchor = ui.AnchorOpts{
			Side:   ui.AnchorBottom,
			Align:  ui.AnchorStart,
			Offset: 4,
			Margin: 8,
		}
	}

	isOpen := false
	if open != nil {
		isOpen = open.Get(c)
	}
	if o.Disabled && isOpen {
		open.Set(false)
		isOpen = false
		if o.OnOpenChange != nil {
			o.OnOpenChange(false)
		}
	}
	if !isOpen {
		slot.justDismissedOutside = false
	}

	trigH = applyDisabled(trigH, o.Disabled, &slot.wasDisabled)
	if attached {
		trigH = trigH.UpdateAccess(func(a *ui.Access) {
			if slot.hasBaseAccess {
				*a = slot.baseAccess
			}
			if a.Role == 0 {
				a.Role = input.RoleButton
			}
			if a.Label == "" && o.Label != "" {
				a.Label = o.Label
			}
			if a.Description == "" && o.Description != "" {
				a.Description = o.Description
			}
			if a.TestID == "" && o.TestID != "" {
				a.TestID = o.TestID
			}
			if o.Disabled {
				a.States = (a.States &^ (input.AccessFocusable | input.AccessExpanded)) | input.AccessDisabled
			} else {
				a.States = (a.States &^ input.AccessDisabled) | input.AccessFocusable
				if isOpen {
					a.States |= input.AccessExpanded
				} else {
					a.States &^= input.AccessExpanded
				}
			}
			a.HasPopup = hasPopup
			a.Actions |= input.ActionPress
			baseOnAction := slot.baseAccess.OnAction
			a.OnAction = func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
				if slot.onAction(kind, ev) {
					return true
				}
				if baseOnAction != nil {
					return baseOnAction(kind, ev)
				}
				return false
			}
		})
	} else {
		trigStates := input.AccessFocusable
		if isOpen {
			trigStates |= input.AccessExpanded
		}
		if o.Disabled {
			trigStates = input.AccessDisabled
		}
		trigH = trigH.Access(ui.Access{
			Role:        input.RoleButton,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			States:      trigStates,
			HasPopup:    hasPopup,
			Actions:     input.ActionPress,
			OnAction:    slot.onAction,
		})
	}
	if !o.Disabled {
		trigH = trigH.Cursor(input.CursorPointer)
	}
	if renderTrigger != nil {
		renderTrigger(c, trigH, isOpen)
	}
	if isOpen && !attached {
		trigH.AddControls(slot.portalRef)
	}
	trigKey := trigH.Key()
	contentRole := popoverContentRole(hasPopup)

	runOverlayTransition(c, isOpen, o.Transition, func(c *ui.Ctx, st OverlayState) {
		portal := ui.Box(c).Portal(ui.PortalOpts{
			ZOrder:           o.ZOrder,
			Modal:            o.Modal && isOpen,
			DismissOnOutside: dismissOutside && isOpen,
			DismissOnEscape:  dismissEscape && isOpen,
			FocusTrap:        o.FocusTrap && isOpen,
			AnchorRef:        slot.trigRef,
			Anchor:           anchor,
			OnDismiss:        slot.onPortalDismiss,
		}).
			Ref(slot.portalRef).
			Access(ui.Access{
				Role:        contentRole,
				Label:       o.Label,
				Description: o.Description,
			}).
			OnKeyDown(slot.onContentKey)

		if renderContent != nil {
			renderContent(c, PopoverContent{
				Handle:     portal,
				State:      st,
				TriggerKey: trigKey,
				Close:      slot.close,
			})
		}
	})
	return trigH
}
