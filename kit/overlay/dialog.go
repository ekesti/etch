package overlay

import (
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// OverlayState reports the visibility and ChannelBank-driven transition progress
// of a portal overlay (Dialog, Popover, Toast, Tooltip, Menu).
type OverlayState struct {
	Open        bool
	Entering    bool
	Exiting     bool
	Progress    ui.Channel
	InFlyout    bool
	HasMaterial bool
}

func runOverlayTransition(
	c *ui.Ctx,
	shown bool,
	spec ui.TransitionSpec,
	fn func(c *ui.Ctx, st OverlayState),
) (mounted bool) {
	if fn == nil {
		return false
	}
	ui.Presence(c, shown, ui.PresenceTransition(spec), func(c *ui.Ctx, ps ui.PresenceState) {
		mounted = true
		fn(c, OverlayState{
			Open:     shown,
			Entering: ps.Entering,
			Exiting:  ps.Exiting,
			Progress: ps.Progress,
		})
	})
	return mounted
}

func transitionIsInstant(spec ui.TransitionSpec) bool {
	return spec.Instant || (spec.Duration <= 0 && spec.Delay <= 0)
}

// DialogParts exposes the backdrop, content panel, transition state, and Close /
// SetInitialFocus callbacks for Dialog, AlertDialog, and Sheet builders.
type DialogParts struct {
	Backdrop        ui.Node
	Panel           ui.Node
	State           OverlayState
	Close           func()
	Dismiss         func(ui.DismissReason)
	SetInitialFocus func(*ui.Ref)
}

// DialogOpts configures a headless Dialog, AlertDialog, or Sheet overlay.
//
// Focus: on open the panel (or InitialFocus) is focused. On close, focus
// returns to ReturnFocus when set; otherwise the element that was focused
// before the dialog opened is restored by the focus trap (requires the default
// focus trap, i.e. NoFocusTrap == false). Focus is only moved on close when it
// is still inside the dialog, so a non-modal dialog dismissed by clicking
// another control does not steal focus back.
//
// OnBeforeDismiss is consulted before every dismissal (Escape, outside click,
// DialogParts.Close); returning false vetoes it and keeps the dialog open.
// OnDismiss reports the exact ui.DismissReason after the dialog closed.
type DialogOpts struct {
	Label              string
	Description        string
	TestID             string
	Alert              bool
	NonModal           bool
	NoDismissOnOutside bool
	NoDismissOnEscape  bool
	NoFocusTrap        bool
	InitialFocus       *ui.Ref
	ReturnFocus        *ui.Ref
	ZOrder             int32
	Transition         ui.TransitionSpec
	OnBeforeDismiss    func(ui.DismissReason) bool
	OnDismiss          func(ui.DismissReason)
}

// SheetSide selects which viewport edge a Sheet docks against.
type SheetSide uint8

const (
	SheetRight SheetSide = iota
	SheetLeft
	SheetTop
	SheetBottom
)

type dialogSlot struct {
	wasOpen  bool
	heldPrev bool
	// hold keeps an instant (untransitioned) dialog mounted, invisible and
	// untrapped, for exactly one frame after it closes so the focus trap can
	// restore the previously focused element before the subtree is freed.
	hold bool
}

// Dialog renders a centered modal (or NonModal) dialog overlay: a full-viewport
// backdrop portal plus a RoleDialog panel, with focus trapping, Escape/outside
// dismissal, and focus restore on close.
func Dialog(
	c *ui.Ctx,
	open *ui.State[bool],
	render func(c *ui.Ctx, d DialogParts),
	opts ...DialogOpts,
) {
	var o DialogOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	renderDialog(c, open, false, 0, render, o)
}

// AlertDialog renders an assertive RoleAlertDialog overlay where outside clicks
// do not dismiss by default.
func AlertDialog(
	c *ui.Ctx,
	open *ui.State[bool],
	render func(c *ui.Ctx, d DialogParts),
	opts ...DialogOpts,
) {
	var o DialogOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	o.Alert = true
	o.NoDismissOnOutside = true
	renderDialog(c, open, false, 0, render, o)
}

// Sheet renders an edge-docked dialog/drawer overlay on the chosen SheetSide.
func Sheet(
	c *ui.Ctx,
	open *ui.State[bool],
	side SheetSide,
	render func(c *ui.Ctx, d DialogParts),
	opts ...DialogOpts,
) {
	var o DialogOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	renderDialog(c, open, true, side, render, o)
}

func renderDialog(
	c *ui.Ctx,
	open *ui.State[bool],
	docked bool,
	side SheetSide,
	render func(c *ui.Ctx, d DialogParts),
	o DialogOpts,
) {
	if render == nil {
		renderDialogWith(c, open, docked, side, nil, o)
		return
	}
	renderDialogWith(c, open, docked, side, func(c *ui.Ctx, d DialogParts, _ func(ui.DismissReason)) {
		render(c, d)
	}, o)
}

func renderDialogWith(
	c *ui.Ctx,
	open *ui.State[bool],
	docked bool,
	side SheetSide,
	render func(c *ui.Ctx, d DialogParts, dismiss func(ui.DismissReason)),
	o DialogOpts,
) {
	modal := !o.NonModal
	dismissOutside := !o.NoDismissOnOutside && !o.Alert
	dismissEscape := !o.NoDismissOnEscape
	focusTrap := !o.NoFocusTrap
	instant := transitionIsInstant(o.Transition)
	role := input.RoleDialog
	if o.Alert {
		role = input.RoleAlertDialog
	}

	ui.Scope(c, func(c *ui.Ctx) {
		slot := ui.Use[dialogSlot](c)
		panelRef := ui.Use[ui.Ref](c)
		isOpen := false
		if open != nil {
			isOpen = open.Get(c)
		}
		if slot.hold {
			slot.hold = false
		}
		if !isOpen && slot.wasOpen {
			// Just closed: return focus only if it is still inside the dialog.
			slot.wasOpen = false
			if panelRef.FocusWithin(c) {
				switch {
				case o.ReturnFocus != nil:
					o.ReturnFocus.Focus()
				case focusTrap && instant:
					slot.hold = true
					c.WakeAfter(0)
				}
			}
		}
		hold := slot.hold

		dismissWith := func(reason ui.DismissReason) {
			if open != nil && !open.Peek() {
				return
			}
			if o.OnBeforeDismiss != nil && !o.OnBeforeDismiss(reason) {
				return
			}
			if open != nil {
				open.Set(false)
			}
			if o.OnDismiss != nil {
				o.OnDismiss(reason)
			}
		}

		runOverlayTransition(c, isOpen || hold, o.Transition, func(c *ui.Ctx, st OverlayState) {
			if hold {
				st.Open, st.Exiting = false, true
			}
			portalModal := modal && isOpen
			portal := ui.Box(c).Portal(ui.PortalOpts{
				ZOrder:           o.ZOrder,
				Modal:            portalModal,
				DismissOnOutside: !portalModal && dismissOutside && isOpen,
				DismissOnEscape:  dismissEscape && isOpen,
				FocusTrap:        focusTrap && isOpen,
				OnDismiss:        dismissWith,
			}).Inset(ui.Edge{})
			switch {
			case hold:
				portal = portal.Opacity(0)
				slot.heldPrev = true
			case slot.heldPrev:
				portal = portal.Opacity(1)
				slot.heldPrev = false
			}
			if !portalModal {
				portal = portal.PassThrough()
			} else {
				portal = portal.Opaque().PreserveFocus()
			}
			if !docked {
				portal = portal.Align(ui.AlignCenter, ui.AlignCenter)
			}

			backdropKey := portal.Key()
			if portalModal {
				portal = portal.OnClick(func(ev *ui.InputEvent) {
					if dismissOutside && ev.Target == backdropKey {
						dismissWith(ui.DismissOutside)
					}
				})
			}

			portal.Body(func() {
				panel := ui.Col(c).
					Ref(panelRef).
					Absolute().
					Focusable().
					TabIndex(-1).
					Access(ui.Access{
						Role:        role,
						Label:       o.Label,
						Description: o.Description,
						TestID:      o.TestID,
					})
				if isOpen {
					panel = panel.Opaque()
				} else {
					panel = panel.PassThrough()
				}
				if docked {
					switch side {
					case SheetLeft:
						panel = panel.InsetTop(0).InsetBottom(0).InsetLeft(0)
					case SheetTop:
						panel = panel.InsetLeft(0).InsetRight(0).InsetTop(0)
					case SheetBottom:
						panel = panel.InsetLeft(0).InsetRight(0).InsetBottom(0)
					default: // SheetRight
						panel = panel.InsetTop(0).InsetBottom(0).InsetRight(0)
					}
				}

				initFocus := o.InitialFocus
				d := DialogParts{
					Backdrop: portal,
					Panel:    panel,
					State:    st,
					Close:    func() { dismissWith(ui.DismissProgrammatic) },
					Dismiss:  dismissWith,
					SetInitialFocus: func(r *ui.Ref) {
						if r != nil {
							initFocus = r
						}
					},
				}
				if !hold && render != nil {
					render(c, d, dismissWith)
				}
				if isOpen && !slot.wasOpen {
					slot.wasOpen = true
					if initFocus != nil {
						initFocus.Focus()
					} else {
						panelRef.Focus()
					}
				}
			})
		})
	})
}
