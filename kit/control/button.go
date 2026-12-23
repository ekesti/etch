// Package control provides headless, accessible, composable interactive
// primitives (buttons, links, toggles, checkboxes, radios, sliders, color
// pickers, progress/meter, form fields, disclosures, and accordions) built on
// ui and kit/focus. Controls attach behavior and accessibility only; callers
// own all visual styling and, through lazy *Parts slot builders, the exact
// child hierarchy.
package control

import (
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ButtonOpts configures a headless interactive Button.
type ButtonOpts struct {
	Label           string
	Description     string
	TestID          string
	KeyShortcuts    string
	Role            input.AccessRole
	States          input.AccessStates
	Disabled        bool
	Busy            bool
	PreserveFocus   bool
	StopPropagation bool
	DescribedBy     []*ui.Ref
	OnAction        func(input.AccessActionKind)
	// OnPress receives the activating event (primary click, middle click,
	// Enter/Space, or a zero InputEvent for assistive-technology presses) so
	// callers can read modifiers and the pointer button. It runs before onClick.
	OnPress func(*ui.InputEvent)
}

// Button creates a focusable, keyboard-activated (Enter/Space), ARIA-labeled
// button handle. Visual styling can be chained directly on the returned Handle.
// onClick may be nil when ButtonOpts.OnPress handles activation.
func Button(c *ui.Ctx, onClick func(), opts ...ButtonOpts) ui.Node {
	h := ui.Row(c)
	var o ButtonOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	role := o.Role
	if role == 0 {
		role = input.RoleButton
	}
	states := o.States
	if o.Disabled {
		states |= input.AccessDisabled
	} else if !o.PreserveFocus {
		states |= input.AccessFocusable
	}
	if o.Busy {
		states |= input.AccessBusy
	}

	if o.PreserveFocus {
		h = h.PreserveFocus()
		if o.Disabled {
			h = h.Disabled(true)
		}
	} else {
		h = h.Focusable().Disabled(o.Disabled)
	}
	press := o.OnPress
	h = h.
		Access(ui.Access{
			Role:         role,
			Label:        o.Label,
			Description:  o.Description,
			TestID:       o.TestID,
			KeyShortcuts: o.KeyShortcuts,
			States:       states,
			Actions:      input.ActionPress,
			DescribedBy:  o.DescribedBy,
			OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
				if o.Disabled {
					return false
				}
				switch kind {
				case input.AccessFocus, input.AccessScrollIntoView:
					return false
				case input.AccessPress:
					if o.OnAction != nil {
						o.OnAction(kind)
					}
					if press != nil {
						press(&ui.InputEvent{})
					}
					if onClick != nil {
						onClick()
					}
					return onClick != nil || press != nil || o.OnAction != nil
				default:
					if o.OnAction != nil {
						o.OnAction(kind)
						return true
					}
					return false
				}
			},
		})

	if !o.Disabled {
		h = h.Cursor(input.CursorPointer)
	}
	if onClick != nil || press != nil {
		h = h.
			OnClick(func(ev *ui.InputEvent) {
				if o.StopPropagation && ev != nil {
					ev.StopPropagation()
				}
				if !o.Disabled {
					firePress(press, onClick, ev)
				}
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if isPlainActivateKey(ev) {
					if !o.Disabled {
						firePress(press, onClick, ev)
						ev.StopPropagation()
					} else if o.StopPropagation {
						ev.StopPropagation()
					}
				}
			})
		if press != nil {
			h = h.Input(middlePressInput(press, o.Disabled))
		}
	} else if o.StopPropagation {
		h = h.
			OnClick(func(ev *ui.InputEvent) {
				if ev != nil {
					ev.StopPropagation()
				}
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if isPlainActivateKey(ev) {
					ev.StopPropagation()
				}
			})
	}
	if o.StopPropagation {
		h = h.Opaque().OnPointerDown(func(ev *ui.InputEvent) {
			if ev != nil {
				ev.StopPropagation()
			}
		})
	}
	return h
}

// ToggleButtonOpts configures a headless ToggleButton.
type ToggleButtonOpts struct {
	Label           string
	Description     string
	TestID          string
	KeyShortcuts    string
	Disabled        bool
	PreserveFocus   bool
	StopPropagation bool
	DescribedBy     []*ui.Ref
	OnChange        func(bool)
}

// ToggleButton binds a pressable toggle button to pressed inside an isolated
// ui.Scope so toggling never rebuilds parent scopes, and returns the root handle.
func ToggleButton(
	c *ui.Ctx,
	pressed *ui.State[bool],
	render func(c *ui.Ctx, h ui.Node, pressed bool),
	opts ...ToggleButtonOpts,
) ui.Node {
	var o ToggleButtonOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		localPressed := ui.UseState(c, false)
		st := pressed
		if st == nil {
			st = localPressed
		}
		on := st.Get(c)
		flip := func() {
			if o.Disabled {
				return
			}
			next := !st.Peek()
			st.Set(next)
			if o.OnChange != nil {
				o.OnChange(next)
			}
		}

		var states input.AccessStates
		if o.Disabled {
			states |= input.AccessDisabled
		} else if !o.PreserveFocus {
			states |= input.AccessFocusable
		}
		if on {
			states |= input.AccessChecked
		}

		h := ui.Row(c)
		if o.PreserveFocus {
			h = h.PreserveFocus()
			if o.Disabled {
				h = h.Disabled(true)
			}
		} else {
			h = h.Focusable().Disabled(o.Disabled)
		}
		h = h.
			Access(ui.Access{
				Role:         input.RoleToggleButton,
				Label:        o.Label,
				Description:  o.Description,
				TestID:       o.TestID,
				KeyShortcuts: o.KeyShortcuts,
				States:       states,
				Actions:      input.ActionPress,
				DescribedBy:  o.DescribedBy,
				OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
					if !o.Disabled && kind == input.AccessPress {
						flip()
						return true
					}
					return false
				},
			}).
			OnClick(func(ev *ui.InputEvent) {
				if o.StopPropagation && ev != nil {
					ev.StopPropagation()
				}
				flip()
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if isPlainActivateKey(ev) {
					if !o.Disabled {
						flip()
						ev.StopPropagation()
					} else if o.StopPropagation {
						ev.StopPropagation()
					}
				}
			})
		if o.StopPropagation {
			h = h.Opaque().OnPointerDown(func(ev *ui.InputEvent) {
				if ev != nil {
					ev.StopPropagation()
				}
			})
		}
		if !o.Disabled {
			h = h.Cursor(input.CursorPointer)
		}
		if render != nil {
			render(c, h, on)
		}
		root = h
	})
	return root
}

// LinkOpts configures a headless navigation Link.
type LinkOpts struct {
	Label        string
	Description  string
	TestID       string
	KeyShortcuts string
	Disabled     bool
	Current      input.AccessCurrent
	DescribedBy  []*ui.Ref
	// OnPress receives the activating event (primary click, middle click,
	// Enter, or a zero InputEvent for assistive-technology presses), e.g. to
	// open in a new window on ModPrimary or middle click. It runs before
	// onNavigate.
	OnPress func(*ui.InputEvent)
}

// Link creates a focusable, WAI-ARIA compliant hyperlink handle (RoleLink)
// activated on pointer click and KeyEnter (not KeySpace).
func Link(c *ui.Ctx, onNavigate func(), opts ...LinkOpts) ui.Node {
	h := ui.Row(c)
	var o LinkOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	press := o.OnPress
	var states input.AccessStates
	if o.Disabled {
		states |= input.AccessDisabled
	} else {
		states |= input.AccessFocusable
	}

	h = h.
		Focusable().
		Disabled(o.Disabled).
		Access(ui.Access{
			Role:         input.RoleLink,
			Label:        o.Label,
			Description:  o.Description,
			TestID:       o.TestID,
			KeyShortcuts: o.KeyShortcuts,
			States:       states,
			Actions:      input.ActionPress,
			Current:      o.Current,
			DescribedBy:  o.DescribedBy,
			OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
				if !o.Disabled && kind == input.AccessPress && (onNavigate != nil || press != nil) {
					firePress(press, onNavigate, &ui.InputEvent{})
					return true
				}
				return false
			},
		})
	if !o.Disabled {
		h = h.Cursor(input.CursorPointer)
	}
	if onNavigate != nil || press != nil {
		h = h.
			OnClick(func(ev *ui.InputEvent) {
				if !o.Disabled {
					firePress(press, onNavigate, ev)
				}
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if !o.Disabled && isPlainKey(ev, input.KeyEnter) {
					firePress(press, onNavigate, ev)
					ev.StopPropagation()
				}
			})
		if press != nil {
			h = h.Input(middlePressInput(press, o.Disabled))
		}
	}
	return h
}

func isPlainKey(ev *ui.InputEvent, key input.Key) bool {
	return ev != nil && ev.Key == key && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0
}

// isPlainActivateKey reports whether ev is Enter or Space without shortcut
// modifiers (Ctrl, Super, or Alt) so modified presses reach window shortcuts.
func isPlainActivateKey(ev *ui.InputEvent) bool {
	return isPlainKey(ev, input.KeyEnter) || isPlainKey(ev, input.KeySpace)
}

func firePress(press func(*ui.InputEvent), fn func(), ev *ui.InputEvent) {
	if press != nil {
		press(ev)
	}
	if fn != nil {
		fn()
	}
}

// middlePressInput reports middle-button releases over the control to press;
// ui dispatches OnClick for the primary button only.
func middlePressInput(press func(*ui.InputEvent), disabled bool) ui.Input {
	return ui.Input{
		OnPointerUp: func(ev *ui.InputEvent) {
			if disabled || ev == nil || ev.Button != input.ButtonMiddle {
				return
			}
			press(ev)
			ev.StopPropagation()
		},
	}
}
