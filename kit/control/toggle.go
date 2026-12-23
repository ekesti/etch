package control

import (
	"slices"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// CheckState represents the three states of a checkbox (unchecked, checked, mixed).
type CheckState uint8

const (
	CheckUnchecked CheckState = iota
	CheckChecked
	CheckMixed
)

// CheckboxOpts configures a headless tri-state Checkbox.
type CheckboxOpts struct {
	Label           string
	Description     string
	TestID          string
	KeyShortcuts    string
	Disabled        bool
	ReadOnly        bool
	Invalid         bool
	DescribedBy     []*ui.Ref
	ErrorMessage    []*ui.Ref
	AllowMixedCycle bool
	OnChange        func(CheckState)
}

// Checkbox binds a tri-state checkbox to state inside an isolated ui.Scope.
// Activates on Space, pointer click, and AccessPress while respecting Disabled and ReadOnly.
func Checkbox(
	c *ui.Ctx,
	state *ui.State[CheckState],
	render func(c *ui.Ctx, h ui.Node, st CheckState),
	opts ...CheckboxOpts,
) ui.Node {
	var o CheckboxOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		localState := ui.UseState(c, CheckUnchecked)
		st := state
		if st == nil {
			st = localState
		}
		cur := st.Get(c)
		toggle := func() {
			if o.Disabled || o.ReadOnly {
				return
			}
			prev := st.Peek()
			var next CheckState
			if o.AllowMixedCycle {
				switch prev {
				case CheckUnchecked:
					next = CheckChecked
				case CheckChecked:
					next = CheckMixed
				default:
					next = CheckUnchecked
				}
			} else {
				if prev == CheckChecked {
					next = CheckUnchecked
				} else {
					next = CheckChecked
				}
			}
			st.Set(next)
			if o.OnChange != nil {
				o.OnChange(next)
			}
		}

		var states input.AccessStates
		if o.Disabled {
			states |= input.AccessDisabled
		} else {
			states |= input.AccessFocusable
		}
		switch cur {
		case CheckChecked:
			states |= input.AccessChecked
		case CheckMixed:
			states |= input.AccessMixed
		}
		if o.ReadOnly {
			states |= input.AccessReadOnly
		}
		if o.Invalid {
			states |= input.AccessInvalid
		}
		var errMsg []*ui.Ref
		if o.Invalid {
			errMsg = o.ErrorMessage
		}

		h := ui.Row(c).
			Focusable().
			Disabled(o.Disabled).
			Access(ui.Access{
				Role:         input.RoleCheckBox,
				Label:        o.Label,
				Description:  o.Description,
				TestID:       o.TestID,
				KeyShortcuts: o.KeyShortcuts,
				States:       states,
				Actions:      input.ActionPress,
				DescribedBy:  o.DescribedBy,
				ErrorMessage: errMsg,
				OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
					if !o.Disabled && !o.ReadOnly && kind == input.AccessPress {
						toggle()
						return true
					}
					return false
				},
			}).
			OnClick(func(*ui.InputEvent) {
				toggle()
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if !o.Disabled && isPlainKey(ev, input.KeySpace) {
					if !o.ReadOnly {
						toggle()
					}
					ev.StopPropagation()
				}
			})
		if !o.Disabled {
			h = h.Cursor(input.CursorPointer)
		}
		if render != nil {
			render(c, h, cur)
		}
		root = h
	})
	return root
}

// ToggleOpts configures a headless two-state boolean Toggle.
type ToggleOpts struct {
	Role         input.AccessRole
	Label        string
	Description  string
	TestID       string
	KeyShortcuts string
	Disabled     bool
	ReadOnly     bool
	Invalid      bool
	DescribedBy  []*ui.Ref
	ErrorMessage []*ui.Ref
	OnChange     func(bool)
}

// Toggle binds a two-state boolean control (RoleCheckBox by default) inside an
// isolated ui.Scope so toggling causes zero parent rebuilds, returning the root handle.
func Toggle(
	c *ui.Ctx,
	checked *ui.State[bool],
	render func(c *ui.Ctx, h ui.Node, on bool),
	opts ...ToggleOpts,
) ui.Node {
	var o ToggleOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	role := o.Role
	if role == 0 {
		role = input.RoleCheckBox
	}
	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		localChecked := ui.UseState(c, false)
		st := checked
		if st == nil {
			st = localChecked
		}
		on := st.Get(c)
		flip := func() {
			if o.Disabled || o.ReadOnly {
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
		} else {
			states |= input.AccessFocusable
		}
		if on {
			states |= input.AccessChecked
		}
		if o.ReadOnly {
			states |= input.AccessReadOnly
		}
		if o.Invalid {
			states |= input.AccessInvalid
		}
		var errMsg []*ui.Ref
		if o.Invalid {
			errMsg = o.ErrorMessage
		}

		h := ui.Row(c).
			Focusable().
			Disabled(o.Disabled).
			Access(ui.Access{
				Role:         role,
				Label:        o.Label,
				Description:  o.Description,
				TestID:       o.TestID,
				KeyShortcuts: o.KeyShortcuts,
				States:       states,
				Actions:      input.ActionPress,
				DescribedBy:  o.DescribedBy,
				ErrorMessage: errMsg,
				OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
					if !o.Disabled && !o.ReadOnly && kind == input.AccessPress {
						flip()
						return true
					}
					return false
				},
			}).
			OnClick(func(*ui.InputEvent) {
				flip()
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if !o.Disabled && isPlainActivateKey(ev) {
					if !o.ReadOnly {
						flip()
					}
					ev.StopPropagation()
				}
			})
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

// SwitchOpts configures a headless two-state Switch control.
type SwitchOpts struct {
	Label        string
	Description  string
	TestID       string
	KeyShortcuts string
	Disabled     bool
	ReadOnly     bool
	Invalid      bool
	DescribedBy  []*ui.Ref
	ErrorMessage []*ui.Ref
	OnChange     func(bool)
}

// Switch binds a RoleSwitch control to checked inside an isolated ui.Scope,
// activating on Enter, Space, pointer click, and AccessPress, and returning the root handle.
func Switch(
	c *ui.Ctx,
	checked *ui.State[bool],
	render func(c *ui.Ctx, h ui.Node, on bool),
	opts ...SwitchOpts,
) ui.Node {
	var o SwitchOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	return Toggle(c, checked, render, ToggleOpts{
		Role:         input.RoleSwitch,
		Label:        o.Label,
		Description:  o.Description,
		TestID:       o.TestID,
		KeyShortcuts: o.KeyShortcuts,
		Disabled:     o.Disabled,
		ReadOnly:     o.ReadOnly,
		Invalid:      o.Invalid,
		DescribedBy:  o.DescribedBy,
		ErrorMessage: o.ErrorMessage,
		OnChange:     o.OnChange,
	})
}

// CheckboxGroupOpts configures a headless CheckboxGroup bound to a SelectionModel.
type CheckboxGroupOpts[T any] struct {
	Orientation  focus.Orientation
	Disabled     bool
	ReadOnly     bool
	Invalid      bool
	Label        string
	Description  string
	TestID       string
	DescribedBy  []*ui.Ref
	ErrorMessage []*ui.Ref
	// ItemKey identifies items by a stable string and is installed on sel.
	// Required when T is not comparable unless sel was already configured with a key.
	ItemKey      func(T) string
	ItemLabel    func(T) string
	ItemDisabled func(T) bool
	ItemTestID   func(T) string
	Container    func(c *ui.Ctx) ui.Node
	OnChange     func([]T)
}

// GroupCheckState computes the aggregate CheckState of items against sel,
// skipping items for which disabled returns true.
func GroupCheckState[T any](sel *focus.SelectionModel[T], items []T, disabled func(T) bool) CheckState {
	if sel == nil || len(items) == 0 {
		return CheckUnchecked
	}
	enabledCount := 0
	checkedCount := 0
	for _, it := range items {
		if disabled != nil && disabled(it) {
			continue
		}
		enabledCount++
		if sel.IsSelected(it) {
			checkedCount++
		}
	}
	if enabledCount == 0 || checkedCount == 0 {
		return CheckUnchecked
	}
	if checkedCount == enabledCount {
		return CheckChecked
	}
	return CheckMixed
}

// CheckboxGroup binds a list of items to sel inside an isolated ui.Scope within
// a RoleGroup container, allowing independent multi-item toggling via click, Space,
// or AccessPress without rebuilding parent scopes. Items of a non-comparable T
// must supply CheckboxGroupOpts.ItemKey (or configure sel with a key).
func CheckboxGroup[T any](
	c *ui.Ctx,
	sel *focus.SelectionModel[T],
	items []T,
	render func(c *ui.Ctx, h ui.Node, item T, checked bool),
	opts ...CheckboxGroupOpts[T],
) ui.Node {
	var o CheckboxGroupOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}
	if sel != nil && o.ItemKey != nil {
		sel.SetKey(o.ItemKey)
	}

	var container ui.Node
	if o.Container != nil {
		container = o.Container(c)
	} else if o.Orientation == focus.Horizontal {
		container = ui.Row(c)
	} else {
		container = ui.Col(c)
	}

	var groupStates input.AccessStates
	if o.Orientation == focus.Horizontal {
		groupStates |= input.AccessHorizontal
	} else if o.Orientation == focus.Vertical {
		groupStates |= input.AccessVertical
	}
	if o.Disabled {
		groupStates |= input.AccessDisabled
	}
	if o.ReadOnly {
		groupStates |= input.AccessReadOnly
	}
	if o.Invalid {
		groupStates |= input.AccessInvalid
	}
	var errMsg []*ui.Ref
	if o.Invalid {
		errMsg = o.ErrorMessage
	}

	if o.Disabled {
		container = container.Disabled(true)
	}
	return container.
		Access(ui.Access{
			Role:         input.RoleGroup,
			Label:        o.Label,
			Description:  o.Description,
			TestID:       o.TestID,
			States:       groupStates,
			DescribedBy:  o.DescribedBy,
			ErrorMessage: errMsg,
		}).
		Body(func() {
			if render == nil {
				return
			}
			strictComp := ui.Use(c, func(b *bool) {
				*b = focus.IsStrictlyComparable[T]()
			})
			var seenStr map[string]int
			var seenAny map[any]int
			if o.ItemKey != nil {
				seenStr = make(map[string]int, len(items))
			} else if *strictComp {
				seenAny = make(map[any]int, len(items))
			}
			for i, itemVal := range items {
				idx := i
				v := itemVal
				var key itemStableKey
				switch {
				case o.ItemKey != nil:
					s := o.ItemKey(v)
					occ := seenStr[s]
					seenStr[s] = occ + 1
					key = itemStableKey{str: s, hasS: true, dup: occ}
				case *strictComp:
					av := any(v)
					occ := seenAny[av]
					seenAny[av] = occ + 1
					key = itemStableKey{val: av, dup: occ}
				default:
					key = itemStableKey{dup: idx}
				}
				ui.Key(c, key, func() {
					ui.Scope(c, func(c *ui.Ctx) {
						if sel != nil {
							_ = sel.Version(c)
						}
						itemDis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(v))
						checked := sel != nil && sel.IsSelected(v)

						toggle := func() {
							if itemDis || o.ReadOnly || sel == nil {
								return
							}
							sel.Toggle(v)
							if o.OnChange != nil {
								o.OnChange(slices.Clone(sel.Items()))
							}
						}

						var itemStates input.AccessStates
						if itemDis {
							itemStates |= input.AccessDisabled
						} else {
							itemStates |= input.AccessFocusable
						}
						if checked {
							itemStates |= input.AccessChecked
						}
						if o.ReadOnly {
							itemStates |= input.AccessReadOnly
						}
						if o.Invalid {
							itemStates |= input.AccessInvalid
						}
						var itemLabel, itemTestID string
						if o.ItemLabel != nil {
							itemLabel = o.ItemLabel(v)
						}
						if o.ItemTestID != nil {
							itemTestID = o.ItemTestID(v)
						}

						ih := ui.Row(c).
							Focusable().
							Disabled(itemDis).
							Access(ui.Access{
								Role:     input.RoleCheckBox,
								Label:    itemLabel,
								TestID:   itemTestID,
								States:   itemStates,
								Actions:  input.ActionPress,
								PosInSet: idx + 1,
								SetSize:  len(items),
								OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
									if !itemDis && !o.ReadOnly && kind == input.AccessPress {
										toggle()
										return true
									}
									return false
								},
							}).
							OnClick(func(*ui.InputEvent) {
								toggle()
							}).
							OnKeyDown(func(ev *ui.InputEvent) {
								if !itemDis && isPlainKey(ev, input.KeySpace) {
									if !o.ReadOnly {
										toggle()
									}
									ev.StopPropagation()
								}
							})
						if !itemDis {
							ih = ih.Cursor(input.CursorPointer)
						}
						render(c, ih, v, checked)
					})
				})
			}
		})
}
