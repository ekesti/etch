package control

import (
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// RadioItemState describes the live per-item state passed to RadioGroup / Segmented renderers.
type RadioItemState struct {
	Selected bool
	Focused  bool
	Disabled bool
	Index    int
	Count    int
}

// RadioGroupOpts configures a headless RadioGroup control.
type RadioGroupOpts[T any] struct {
	Orientation  focus.Orientation
	NoLoop       bool
	Dir          ui.Dir
	Disabled     bool
	ReadOnly     bool
	Invalid      bool
	Segment      bool
	Label        string
	Description  string
	TestID       string
	DescribedBy  []*ui.Ref
	ErrorMessage []*ui.Ref
	// ItemKey identifies items by a stable string. It is required when T is
	// not comparable; comparable T uses == when ItemKey is nil.
	ItemKey      func(T) string
	ItemLabel    func(T) string
	ItemDisabled func(T) bool
	ItemTestID   func(T) string
	Container    func(c *ui.Ctx) ui.Node
	OnChange     func(T)
}

type radioGroupState[T any] struct {
	roving     *focus.RovingController
	focusedIdx ui.State[int]
	lastActive T
	hasLast    bool
	comparable bool
}

// RadioGroup binds a slice of mutually exclusive options to active inside an
// isolated ui.Scope using focus.RovingController for Arrow/Home/End navigation
// and WAI-ARIA RoleRadioGroup / RoleRadio semantics. Items of a non-comparable
// T must supply RadioGroupOpts.ItemKey.
func RadioGroup[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, h ui.Node, item T, st RadioItemState),
	opts ...RadioGroupOpts[T],
) ui.Node {
	var o RadioGroupOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}
	loop := !o.NoLoop

	var container ui.Node
	if o.Container != nil {
		container = o.Container(c)
	} else if o.Orientation == focus.Vertical {
		container = ui.Col(c)
	} else {
		container = ui.Row(c)
	}

	var groupStates input.AccessStates
	if o.Orientation == focus.Vertical {
		groupStates |= input.AccessVertical
	} else {
		groupStates |= input.AccessHorizontal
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

	if o.Dir != ui.DirAuto {
		container = container.Dir(o.Dir)
	}
	if o.Disabled {
		container = container.Disabled(true)
	}
	return container.
		Access(ui.Access{
			Role:         input.RoleRadioGroup,
			Label:        o.Label,
			Description:  o.Description,
			TestID:       o.TestID,
			States:       groupStates,
			DescribedBy:  o.DescribedBy,
			ErrorMessage: errMsg,
		}).
		Body(func() {
			isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && c != nil && c.EffectiveDir() == ui.DirRTL)
			rovingOpts := focus.RovingOpts{
				Orientation: o.Orientation,
				Loop:        loop,
				RTL:         isRTL,
			}
			st := ui.Use(c, func(st *radioGroupState[T]) {
				st.roving = focus.NewRovingController(rovingOpts)
				st.focusedIdx.Set(-1)
				st.comparable = itemComparable[T]("RadioGroup", o.ItemKey != nil)
			})
			match := itemMatcher[T]{key: o.ItemKey, comparable: st.comparable}
			st.roving.SetOpts(rovingOpts)
			st.roving.Begin(len(items))
			for i, itemVal := range items {
				itemDis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(itemVal))
				st.roving.Register(i, nil, itemDis)
			}

			if render == nil {
				return
			}

			selectIndex := func(idx int) {
				if o.Disabled || o.ReadOnly || idx < 0 || idx >= len(items) {
					return
				}
				v := items[idx]
				if o.ItemDisabled != nil && o.ItemDisabled(v) {
					return
				}
				changed := active == nil || !match.equal(active.Peek(), v)
				if active != nil {
					active.Set(v)
				}
				st.lastActive = v
				st.hasLast = true
				st.roving.SetActive(idx)
				if changed && o.OnChange != nil {
					o.OnChange(v)
				}
			}

			// Each item gets a keyed single-child ui.Scope so flex/Gap layout on
			// container treats every item as a direct flex child while isolating
			// state updates from container's parent scope.
			var seenStr map[string]int
			var seenAny map[any]int
			if match.key != nil {
				seenStr = make(map[string]int, len(items))
			} else {
				seenAny = make(map[any]int, len(items))
			}
			for i, itemVal := range items {
				idx := i
				v := itemVal
				ui.Key(c, match.keyFor(v, seenStr, seenAny), func() {
					ui.Scope(c, func(c *ui.Ctx) {
						var curVal T
						if active != nil {
							curVal = active.Get(c)
						}
						selectedIdx := -1
						if active != nil {
							selectedIdx = match.index(items, curVal)
						}
						if !st.hasLast || !match.equal(curVal, st.lastActive) {
							st.lastActive = curVal
							st.hasLast = true
							if selectedIdx >= 0 {
								selDis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(items[selectedIdx]))
								if !selDis {
									st.roving.SetActive(selectedIdx)
								}
							}
						}

						itemRef := ui.Use[ui.Ref](c)
						curFocused := st.focusedIdx.Get(c)
						itemDis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(v))
						isSel := idx == selectedIdx

						var itemStates input.AccessStates
						if itemDis {
							itemStates |= input.AccessDisabled
						} else {
							itemStates |= input.AccessFocusable
						}
						if isSel {
							itemStates |= input.AccessChecked
						}
						if o.Segment {
							itemStates |= input.AccessSegment
						}
						if o.ReadOnly {
							itemStates |= input.AccessReadOnly
						}
						var itemLabel, itemTestID string
						if o.ItemLabel != nil {
							itemLabel = o.ItemLabel(v)
						}
						if o.ItemTestID != nil {
							itemTestID = o.ItemTestID(v)
						}

						ih := ui.Row(c).
							Ref(itemRef).
							Focusable().
							Disabled(itemDis).
							TabIndex(st.roving.TabIndex(c, idx)).
							OnFocus(func(visible bool) {
								if visible {
									st.focusedIdx.Set(idx)
								} else if st.focusedIdx.Peek() != -1 {
									st.focusedIdx.Set(-1)
								}
							}).
							OnBlur(func() {
								if st.focusedIdx.Peek() == idx {
									st.focusedIdx.Set(-1)
								}
							}).
							Access(ui.Access{
								Role:     input.RoleRadio,
								Label:    itemLabel,
								TestID:   itemTestID,
								States:   itemStates,
								Actions:  input.ActionPress,
								PosInSet: idx + 1,
								SetSize:  len(items),
								OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
									if !itemDis && !o.ReadOnly && kind == input.AccessPress {
										st.roving.SetActive(idx)
										selectIndex(idx)
										return true
									}
									return false
								},
							}).
							OnClick(func(*ui.InputEvent) {
								if itemDis {
									return
								}
								st.roving.SetActive(idx)
								if !o.ReadOnly {
									selectIndex(idx)
								}
							}).
							OnKeyDown(func(ev *ui.InputEvent) {
								if itemDis {
									return
								}
								if nxt, moved := st.roving.HandleKey(c, idx, ev); moved {
									if !o.ReadOnly {
										selectIndex(nxt)
									}
									return
								}
								if isPlainActivateKey(ev) {
									if !o.ReadOnly {
										selectIndex(idx)
									}
									ev.StopPropagation()
								}
							})
						if !itemDis {
							ih = ih.Cursor(input.CursorPointer)
						}
						st.roving.Register(idx, itemRef, itemDis)
						render(c, ih, v, RadioItemState{
							Selected: isSel,
							Focused:  curFocused == idx,
							Disabled: itemDis,
							Index:    idx,
							Count:    len(items),
						})
					})
				})
			}
		})
}
