package collection

import (
	"strings"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ComboboxItemState describes the live per-item state passed to Combobox's
// renderOption callback.
type ComboboxItemState struct {
	Highlighted bool
	Selected    bool
	Disabled    bool
	Index       int
	Count       int
}

// ComboboxOpts configures a headless filterable Combobox composing
// edit.TextInput and an anchored option popup with RoleComboBox semantics and
// optional pull-based ui.ForN virtualization.
//
// ItemKey identifies items of non-comparable T; comparable T is compared by
// value when ItemKey is nil. Style feeds the text input's metrics. RenderInput
// draws the input contents (default: the plain text or placeholder) and
// RenderPopup styles the popup panel (default: the bare RoleList container).
// MaxHeight caps the virtualized option viewport height.
type ComboboxOpts[T any] struct {
	Placeholder         string
	AutoComplete        input.AccessAutoComplete
	Anchor              ui.AnchorOpts
	ZOrder              int32
	Scroll              *ui.ScrollState
	ItemHeight          float32
	EstimatedItemHeight float32
	MaxHeight           float32
	Overscan            int
	Style               text.Style
	Disabled            bool
	ReadOnly            bool
	Invalid             bool
	Inline              bool
	OpenOnFocus         bool
	AllowCustomValue    bool
	ClearOnEscape       bool
	ItemKey             func(T) string
	ItemLabel           func(T) string
	ItemDisabled        func(T) bool
	ItemTestID          func(T) string
	Filter              func(query string, item T) bool
	Label               string
	Description         string
	TestID              string
	DescribedBy         []*ui.Ref
	ErrorMessage        []*ui.Ref
	OnChange            func(T, bool)
	OnInputChange       func(string)
	OnDismiss           func(focus.DismissReason)
	RenderInput         func(c *ui.Ctx, p ComboboxInputParts)
	RenderPopup         func(c *ui.Ctx, p ComboboxPopupParts)
}

// ComboboxInputParts passes the live edit.TextInput render state (with the
// RoleComboBox accessibility already attached to Handle) to
// ComboboxOpts.RenderInput.
type ComboboxInputParts struct {
	edit.TextInputRenderState
	Open bool
}

// ComboboxPopupParts passes the pre-wired option list to
// ComboboxOpts.RenderPopup. List is the RoleList container (ref +
// accessibility attached): style it and call List.Body(Options).
type ComboboxPopupParts struct {
	List    ui.Node
	Options func()
	Count   int
	Inline  bool
}

type comboboxController[T any] struct {
	comparable     bool
	open           *ui.State[bool]
	hilite         *ui.State[int]
	fallbackVal    *ui.State[T]
	fallbackQuery  *ui.State[string]
	committing     bool
	filteredIdxBuf []int
	mountedRefs    map[int]*ui.Ref
	occKeyBuf      []itemOccKey
	varVirtBuf     []varVirtItem
	varVirtGen     uint64
}

func defaultComboboxFilter[T any](query string, item T, itemLabel func(T) string) bool {
	if query == "" {
		return true
	}
	lbl := resolveItemLabel(item, itemLabel)
	return strings.Contains(strings.ToLower(lbl), strings.ToLower(query))
}

// Combobox renders a headless filterable combobox composing edit.TextInput and
// an anchored listbox popup portal (optionally virtualized via ui.ForN when
// Scroll and ItemHeight are provided). The input keeps keyboard focus while
// typing filters options, ArrowUp/ArrowDown navigate highlighted options,
// Enter commits, and Escape dismisses.
func Combobox[T any](
	c *ui.Ctx,
	value *ui.State[T],
	query *ui.State[string],
	items []T,
	renderOption func(c *ui.Ctx, h ui.Node, item T, st ComboboxItemState),
	opts ...ComboboxOpts[T],
) ui.Node {
	var o ComboboxOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}
	autoComplete := o.AutoComplete
	if autoComplete == 0 {
		autoComplete = input.AutoCompleteList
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

	var root ui.Node
	if o.Inline {
		root = ui.Col(c).Disabled(o.Disabled)
	} else {
		root = ui.Row(c).Disabled(o.Disabled)
	}
	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			ctrl := ui.Use(c, func(cc *comboboxController[T]) {
				var zero T
				cc.comparable = isComparable[T]()
				cc.open = ui.NewState(false)
				cc.hilite = ui.NewState(-1)
				cc.fallbackVal = ui.NewState(zero)
				cc.fallbackQuery = ui.NewState("")
				cc.mountedRefs = make(map[int]*ui.Ref, 32)
			})
			inputRef := ui.Use[ui.Ref](c)
			listRef := ui.Use[ui.Ref](c)

			valState := value
			if valState == nil {
				valState = ctrl.fallbackVal
			}
			qState := query
			if qState == nil {
				qState = ctrl.fallbackQuery
			}

			curVal := valState.Get(c)
			curQuery := qState.Get(c)
			isOpen := o.Inline || ctrl.open.Get(c)
			keys := newItemKeys("Combobox", "ComboboxOpts.ItemKey", ctrl.comparable, o.ItemKey)
			hasVal := keys.indexOf(items, curVal) >= 0

			matchesQuery := func(q string, item T) bool {
				if o.Filter != nil {
					return o.Filter(q, item)
				}
				return defaultComboboxFilter(q, item, o.ItemLabel)
			}

			filtered := ctrl.filteredIdxBuf[:0]
			for i, it := range items {
				if matchesQuery(curQuery, it) {
					filtered = append(filtered, i)
				}
			}
			ctrl.filteredIdxBuf = filtered

			isItemDisabled := func(origIdx int) bool {
				if origIdx < 0 || origIdx >= len(items) {
					return true
				}
				return o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(items[origIdx]))
			}

			firstEnabledFiltered := func() int {
				for fi, origIdx := range filtered {
					if !isItemDisabled(origIdx) {
						return fi
					}
				}
				return -1
			}
			resolveHilite := func(raw int) int {
				if raw >= 0 && raw < len(filtered) && !isItemDisabled(filtered[raw]) {
					return raw
				}
				return firstEnabledFiltered()
			}
			lastEnabledFiltered := func() int {
				for fi := len(filtered) - 1; fi >= 0; fi-- {
					if !isItemDisabled(filtered[fi]) {
						return fi
					}
				}
				return -1
			}
			stepFiltered := func(cur, dir int) int {
				if len(filtered) == 0 {
					return -1
				}
				if cur < 0 || cur >= len(filtered) {
					if dir < 0 {
						return lastEnabledFiltered()
					}
					return firstEnabledFiltered()
				}
				for off := 1; off <= len(filtered); off++ {
					cand := (cur + off*dir) % len(filtered)
					if cand < 0 {
						cand += len(filtered)
					}
					if !isItemDisabled(filtered[cand]) {
						return cand
					}
				}
				return cur
			}

			commitFiltered := func(fi int) {
				if fi < 0 || fi >= len(filtered) || o.Disabled || o.ReadOnly {
					return
				}
				origIdx := filtered[fi]
				if isItemDisabled(origIdx) {
					return
				}
				chosen := items[origIdx]
				lbl := resolveItemLabel(chosen, o.ItemLabel)
				valState.Set(chosen)
				ctrl.committing = true
				qState.Set(lbl)
				ctrl.committing = false
				ctrl.hilite.Set(fi)
				ctrl.open.Set(false)
				if o.OnChange != nil {
					o.OnChange(chosen, true)
				}
			}

			buildComboAccess := func(st edit.TextInputRenderState, openNow bool) ui.Access {
				var states input.AccessStates
				if o.Disabled {
					states |= input.AccessDisabled
				} else {
					states |= input.AccessFocusable
				}
				if o.ReadOnly {
					states |= input.AccessReadOnly
				}
				if o.Invalid {
					states |= input.AccessInvalid
				}
				if openNow {
					states |= input.AccessExpanded
				}
				var actions input.AccessActions
				if !o.Disabled && !o.ReadOnly {
					actions = input.ActionSetValue | input.ActionExpand | input.ActionCollapse
				}
				var errMsg []*ui.Ref
				if o.Invalid {
					errMsg = o.ErrorMessage
				}
				return ui.Access{
					Role:         input.RoleComboBox,
					Label:        o.Label,
					Value:        st.Text,
					Placeholder:  o.Placeholder,
					Description:  o.Description,
					TestID:       o.TestID,
					States:       states,
					Actions:      actions,
					AutoComplete: autoComplete,
					HasPopup:     input.PopupListBox,
					DescribedBy:  o.DescribedBy,
					ErrorMessage: errMsg,
					SelStart:     st.RuneSelection[0],
					SelEnd:       st.RuneSelection[1],
					OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
						if o.Disabled {
							return false
						}
						switch kind {
						case input.AccessExpand:
							if !o.ReadOnly {
								ctrl.open.Set(true)
								if ctrl.hilite.Peek() < 0 {
									ctrl.hilite.Set(firstEnabledFiltered())
								}
								return true
							}
						case input.AccessCollapse:
							ctrl.open.Set(false)
							return true
						case input.AccessSetValue:
							if o.ReadOnly {
								return false
							}
							st.Buffer.SetText(ev.Text)
							c.SyncTextInput()
							return true
						case input.AccessInsertText:
							if o.ReadOnly {
								return false
							}
							st.Buffer.ReplaceText(nil, ev.Text)
							c.SyncTextInput()
							return true
						case input.AccessSelectText:
							st.Buffer.SetSelectionRunes(ev.From, ev.To)
							c.SyncTextInput()
							return true
						}
						return false
					},
				}
			}

			uniformVirt := o.Scroll != nil && o.ItemHeight > 0
			varVirt := o.Scroll != nil && o.ItemHeight <= 0 && o.EstimatedItemHeight > 0
			virtualized := uniformVirt || varVirt
			setHighlight := func(fi int) {
				ctrl.hilite.Set(fi)
				if fi < 0 {
					return
				}
				if uniformVirt {
					scrollRowIntoView(o.Scroll, fi, o.ItemHeight, o.MaxHeight)
				} else if varVirt {
					if ref := ctrl.mountedRefs[fi]; ref != nil && ref.Key() != 0 {
						ref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
					} else {
						scrollRowIntoView(o.Scroll, fi, o.EstimatedItemHeight, o.MaxHeight)
					}
				}
			}

			{
				var inpErrMsg []*ui.Ref
				if o.Invalid {
					inpErrMsg = o.ErrorMessage
				}
				tiOpts := edit.TextInputOpts{
					Placeholder:  o.Placeholder,
					Style:        o.Style,
					Disabled:     o.Disabled,
					ReadOnly:     o.ReadOnly,
					Invalid:      o.Invalid,
					Label:        o.Label,
					Description:  o.Description,
					TestID:       o.TestID,
					DescribedBy:  o.DescribedBy,
					ErrorMessage: inpErrMsg,
					OnChange: func(s string) {
						if !ctrl.committing && !o.Disabled && !o.ReadOnly {
							ctrl.open.Set(true)
							best := -1
							idxMatch := 0
							for i, it := range items {
								if matchesQuery(s, it) {
									if !isItemDisabled(i) {
										best = idxMatch
										break
									}
									idxMatch++
								}
							}
							setHighlight(best)
						}
						if o.OnInputChange != nil {
							o.OnInputChange(s)
						}
					},
					OnFocus: func(bool) {
						if o.OpenOnFocus && !o.Disabled && !o.ReadOnly {
							ctrl.open.Set(true)
							if ctrl.hilite.Peek() < 0 {
								setHighlight(firstEnabledFiltered())
							}
						}
					},
				}
				applyComboHandle := func(c *ui.Ctx, st edit.TextInputRenderState) bool {
					openNow := ctrl.open.Get(c)
					if o.Inline {
						openNow = true
					}
					st.Handle.Access(buildComboAccess(st, openNow))
					if o.Inline {
						st.Handle.W(ui.Fill)
					} else {
						st.Handle.Fill()
					}
					return openNow
				}
				if o.RenderInput != nil {
					tiOpts.Render = func(c *ui.Ctx, st edit.TextInputRenderState) {
						openNow := applyComboHandle(c, st)
						o.RenderInput(c, ComboboxInputParts{TextInputRenderState: st, Open: openNow})
					}
				} else {
					tiOpts.RenderText = func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
						applyComboHandle(c, st)
						return ui.Node{}
					}
				}
				inputH := edit.TextInput(c, qState, tiOpts).
					OnKeyDown(func(ev *ui.InputEvent) {
						if o.Disabled {
							return
						}
						switch ev.Key {
						case input.KeyDown:
							if o.ReadOnly || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
								return
							}
							if !(o.Inline || ctrl.open.Peek()) {
								ctrl.open.Set(true)
								setHighlight(firstEnabledFiltered())
							} else {
								cur := resolveHilite(ctrl.hilite.Peek())
								setHighlight(stepFiltered(cur, 1))
							}
							ev.StopPropagation()
						case input.KeyUp:
							if o.ReadOnly || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
								return
							}
							if !(o.Inline || ctrl.open.Peek()) {
								ctrl.open.Set(true)
								setHighlight(lastEnabledFiltered())
							} else {
								cur := resolveHilite(ctrl.hilite.Peek())
								setHighlight(stepFiltered(cur, -1))
							}
							ev.StopPropagation()
						case input.KeyEnter:
							if !isPlainKey(ev, input.KeyEnter) {
								return
							}
							if o.Inline || ctrl.open.Peek() {
								hi := resolveHilite(ctrl.hilite.Peek())
								if hi >= 0 && hi < len(filtered) && !isItemDisabled(filtered[hi]) {
									commitFiltered(hi)
									ev.StopPropagation()
									return
								}
								if o.AllowCustomValue {
									ctrl.open.Set(false)
									if o.OnChange != nil {
										var zero T
										o.OnChange(zero, false)
									}
									ev.StopPropagation()
									return
								}
							} else if o.AllowCustomValue {
								if o.OnChange != nil {
									var zero T
									o.OnChange(zero, false)
								}
								ev.StopPropagation()
							}
						case input.KeyEscape:
							if !o.Inline && ctrl.open.Peek() {
								ctrl.open.Set(false)
								if o.OnDismiss != nil {
									o.OnDismiss(focus.DismissEscape)
								}
								ev.StopPropagation()
							} else if o.ClearOnEscape && qState.Peek() != "" && !o.ReadOnly {
								qState.Set("")
								ev.StopPropagation()
							}
						}
					}).Ref(inputRef)

				renderOptionsList := func(lc *ui.Ctx) {
					optCol := ui.Col(lc).
						Ref(listRef).
						Access(ui.Access{
							Role:   input.RoleList,
							Label:  o.Label,
							States: input.AccessVertical,
						})

					buildOptionInner := func(rc *ui.Ctx, fIdx int) {
						if renderOption == nil || fIdx < 0 || fIdx >= len(filtered) {
							return
						}
						origIdx := filtered[fIdx]
						item := items[origIdx]
						dis := isItemDisabled(origIdx)
						selected := hasVal && keys.eq(item, curVal)
						effHilite := resolveHilite(ctrl.hilite.Get(rc))
						highlighted := !dis && fIdx == effHilite
						lbl := resolveItemLabel(item, o.ItemLabel)
						var itemTestID string
						if o.ItemTestID != nil {
							itemTestID = o.ItemTestID(item)
						}

						var states input.AccessStates
						if dis {
							states |= input.AccessDisabled
						}
						states |= input.AccessSelectable
						if selected {
							states |= input.AccessSelected | input.AccessChecked
						}
						var actions input.AccessActions
						if !dis {
							actions = input.ActionPress
						}

						optH := ui.Row(rc).
							PreserveFocus().
							Disabled(dis).
							Access(ui.Access{
								Role:     input.RoleListItem,
								Label:    lbl,
								TestID:   itemTestID,
								PosInSet: fIdx + 1,
								SetSize:  len(filtered),
								States:   states,
								Actions:  actions,
								OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
									if dis || kind != input.AccessPress {
										return false
									}
									commitFiltered(fIdx)
									return true
								},
							}).
							OnClick(func(*ui.InputEvent) {
								if !dis {
									commitFiltered(fIdx)
								}
							}).
							OnHover(func(entered bool) {
								if entered && !dis {
									ctrl.hilite.Set(fIdx)
								}
							})

						if uniformVirt {
							optH = optH.MinH(ui.Px(o.ItemHeight)).MaxH(ui.Px(o.ItemHeight)).Clip(ui.ClipRect)
						}
						if varVirt {
							optRef := ui.Use[ui.Ref](rc)
							optH = optH.Ref(optRef)
							trackMountedRef(rc, ctrl.mountedRefs, fIdx, optRef)
						}
						if !dis {
							optH = optH.Cursor(input.CursorPointer)
						}
						renderOption(rc, optH, item, ComboboxItemState{
							Highlighted: highlighted,
							Selected:    selected,
							Disabled:    dis,
							Index:       fIdx,
							Count:       len(filtered),
						})
					}

					buildOptions := func() {
						if renderOption == nil {
							return
						}
						if virtualized {
							vpH := ui.Col(lc).Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollVertical})
							if o.MaxHeight > 0 {
								if uniformVirt {
									vpH = vpH.H(ui.Px(min(o.MaxHeight, float32(len(filtered))*o.ItemHeight)))
								} else {
									vpH = vpH.MaxH(ui.Px(o.MaxHeight))
								}
							}
							if uniformVirt {
								forOpts := ui.ForOpts{
									UniformExtent: o.ItemHeight,
								}
								if o.Overscan > 0 {
									forOpts.Overscan = float32(o.Overscan) * o.ItemHeight
								}
								vpH.Body(func() {
									ui.ForN(lc, len(filtered), func(oc *ui.Ctx, fIdx int) {
										if fIdx < 0 || fIdx >= len(filtered) {
											return
										}
										mk := keys.mapKey(items[filtered[fIdx]])
										ui.Key(oc, mk, func() {
											buildOptionInner(oc, fIdx)
										})
									}, forOpts)
								})
							} else {
								ctrl.varVirtGen++
								oldVarLen := len(ctrl.varVirtBuf)
								ctrl.varVirtBuf = ctrl.varVirtBuf[:0]
								seen := make(map[any]int, len(filtered))
								for fi, origIdx := range filtered {
									mk := keys.mapKey(items[origIdx])
									occ := seen[mk]
									seen[mk] = occ + 1
									ctrl.varVirtBuf = append(ctrl.varVirtBuf, varVirtItem{
										idx: fi,
										key: itemOccKey{key: mk, occ: occ},
										gen: ctrl.varVirtGen,
									})
								}
								if len(ctrl.varVirtBuf) < oldVarLen {
									clear(ctrl.varVirtBuf[len(ctrl.varVirtBuf):oldVarLen])
								}
								forOpts := ui.ForOpts{
									EstimatedExtent: o.EstimatedItemHeight,
									Virtualize:      ui.ForVirtualizeAlways,
								}
								if o.Overscan > 0 {
									forOpts.Overscan = float32(o.Overscan) * o.EstimatedItemHeight
								}
								vpH.Body(func() {
									ui.For(lc, ctrl.varVirtBuf, varVirtItemKey, func(oc *ui.Ctx, v varVirtItem) {
										buildOptionInner(oc, v.idx)
									}, forOpts)
								})
							}
							return
						}
						oldKeyLen := len(ctrl.occKeyBuf)
						ctrl.occKeyBuf = ctrl.occKeyBuf[:0]
						seen := make(map[any]int, len(filtered))
						for _, origIdx := range filtered {
							mk := keys.mapKey(items[origIdx])
							occ := seen[mk]
							seen[mk] = occ + 1
							ctrl.occKeyBuf = append(ctrl.occKeyBuf, itemOccKey{key: mk, occ: occ})
						}
						if len(ctrl.occKeyBuf) < oldKeyLen {
							clear(ctrl.occKeyBuf[len(ctrl.occKeyBuf):oldKeyLen])
						}
						for fi := range filtered {
							fIdx := fi
							ui.Key(lc, ctrl.occKeyBuf[fIdx], func() {
								ui.Scope(lc, func(rc *ui.Ctx) {
									buildOptionInner(rc, fIdx)
								})
							})
						}
					}
					if o.RenderPopup != nil {
						o.RenderPopup(lc, ComboboxPopupParts{List: optCol, Options: buildOptions, Count: len(filtered), Inline: o.Inline})
					} else {
						optCol.Body(buildOptions)
					}
				}

				if o.Inline {
					inputH.AddControls(listRef)
					renderOptionsList(c)
					return
				}

				if isOpen {
					inputH.AddControls(listRef)
					ui.Box(c).Portal(ui.PortalOpts{
						ZOrder:           o.ZOrder,
						AnchorRef:        inputRef,
						Anchor:           anchor,
						DismissOnOutside: true,
						DismissOnEscape:  true,
						OnDismiss: func(r ui.DismissReason) {
							if ctrl.open.Peek() {
								ctrl.open.Set(false)
								if o.OnDismiss != nil {
									if r == ui.DismissEscape {
										o.OnDismiss(focus.DismissEscape)
									} else {
										o.OnDismiss(focus.DismissOutside)
									}
								}
							}
						},
					}).Body(func() {
						renderOptionsList(c)
					})
				}
			}
		})
	})

	return root
}
