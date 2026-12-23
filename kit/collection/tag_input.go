package collection

import (
	"slices"
	"strings"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// TagChipParts supplies a tag chip renderer with its pre-wired container
// handle, remove-button wiring helper, index, and tag value.
type TagChipParts struct {
	Handle   ui.Node
	Tag      string
	Index    int
	Disabled bool
	// Remove wires a child handle as the chip's accessible remove button
	// (RoleButton, "Remove <tag>", click and plain Enter/Space activation).
	Remove func(ui.Node) ui.Node
	// OnRemove removes this tag directly when invoked by custom controls.
	OnRemove func()
}

// TagSuggestionState describes a suggestion row passed to RenderSuggestion.
type TagSuggestionState struct {
	Highlighted bool
	Index       int
	Count       int
}

// TagInputOpts configures a headless TagInput / token field.
//
// Duplicates are rejected by default unless AllowDuplicates is true. When
// Delimiters is empty, "," is used.
type TagInputOpts struct {
	Tags             *ui.State[[]string]
	Draft            *ui.State[string]
	Placeholder      string
	Style            text.Style
	Delimiters       []string
	AllowDuplicates  bool
	CaseSensitive    bool
	MaxTags          int
	Disabled         bool
	ReadOnly         bool
	Invalid          bool
	Trim             func(string) string
	Label            string
	Description      string
	TestID           string
	DescribedBy      []*ui.Ref
	ErrorMessage     []*ui.Ref
	ReadClipboard    func() string
	WriteClipboard   func(string)
	Suggestions      []string
	FilterSuggestion func(query, candidate string) bool
	MaxHeight        float32
	ZOrder           int32
	Anchor           ui.AnchorOpts
	RenderTag        func(c *ui.Ctx, p TagChipParts)
	RenderInput      func(c *ui.Ctx, st edit.TextInputRenderState)
	RenderSuggestion func(c *ui.Ctx, h ui.Node, item string, st TagSuggestionState)
	RenderPopup      func(c *ui.Ctx, list ui.Node, renderItems func())
	OnAdd            func(tag string)
	OnRemove         func(tag string, index int)
	OnChange         func(tags []string)
	OnReject         func(tag, reason string)
}

type tagInputController struct {
	open        *ui.State[bool]
	hilite      *ui.State[int]
	popupScroll ui.ScrollState
	prevDraft   string
	syncing     bool
}

func tagSplitByDelimiters(s string, delims []string) ([]string, bool) {
	if s == "" || len(delims) == 0 {
		return nil, false
	}
	var parts []string
	found := false
	start := 0
	for i := 0; i < len(s); {
		matchLen := 0
		for _, d := range delims {
			if d != "" && strings.HasPrefix(s[i:], d) && len(d) > matchLen {
				matchLen = len(d)
			}
		}
		if matchLen > 0 {
			found = true
			parts = append(parts, s[start:i])
			i += matchLen
			start = i
			continue
		}
		i++
	}
	if !found {
		return nil, false
	}
	parts = append(parts, s[start:])
	return parts, true
}

func tagEqual(a, b string, caseSensitive bool) bool {
	if caseSensitive {
		return a == b
	}
	return strings.EqualFold(a, b)
}

func tagContains(tags []string, target string, caseSensitive bool) bool {
	for _, t := range tags {
		if tagEqual(t, target, caseSensitive) {
			return true
		}
	}
	return false
}

// TagInput renders a headless, accessible tag/token field with inline removable
// chips, Enter and configurable delimiter commits, Backspace-on-empty pop,
// paste-to-split on delimiters, duplicate prevention, MaxTags enforcement, and
// an optional anchored suggestions popup with Arrow/Enter/Esc navigation.
func TagInput(c *ui.Ctx, opts ...TagInputOpts) ui.Node {
	var o TagInputOpts
	if len(opts) > 0 {
		o = opts[0]
	}

	delims := o.Delimiters
	if len(delims) == 0 {
		delims = []string{","}
	}
	trimFn := o.Trim
	if trimFn == nil {
		trimFn = strings.TrimSpace
	}
	filterFn := o.FilterSuggestion
	if filterFn == nil {
		filterFn = func(query, candidate string) bool {
			if query == "" {
				return true
			}
			return strings.Contains(strings.ToLower(candidate), strings.ToLower(query))
		}
	}

	var rootStates input.AccessStates
	if o.Disabled {
		rootStates |= input.AccessDisabled
	}
	if o.Invalid {
		rootStates |= input.AccessInvalid
	}

	root := ui.Row(c).Access(ui.Access{
		Role:        input.RoleGroup,
		Label:       o.Label,
		Description: o.Description,
		TestID:      o.TestID,
		States:      rootStates,
		DescribedBy: o.DescribedBy,
	})

	root.Body(func() {
		ui.Scope(c, func(sc *ui.Ctx) {
		ctrl := ui.Use(sc, func(tc *tagInputController) {
			tc.open = ui.NewState(false)
			tc.hilite = ui.NewState(-1)
		})
		localTags := ui.UseState[[]string](sc, nil)
		localDraft := ui.UseState(sc, "")

		tagsState := o.Tags
		if tagsState == nil {
			tagsState = localTags
		}
		draftState := o.Draft
		if draftState == nil {
			draftState = localDraft
		}

		buf := edit.UseTextBuffer(sc, draftState.Peek())
		if !ctrl.syncing && ctrl.prevDraft == "" && draftState.Peek() != "" && buf.Text() == draftState.Peek() {
			ctrl.prevDraft = draftState.Peek()
		}

		inputRef := ui.Use[ui.Ref](sc)
		listRef := ui.Use[ui.Ref](sc)

		tags := tagsState.Get(sc)
		draft := draftState.Get(sc)
		isOpen := ctrl.open.Get(sc)

		// Keep buffer in sync if caller mutated draft state externally without
		// mutating reactive state or pushing undo history during build.
		if !ctrl.syncing && buf.Text() != draft {
			ctrl.syncing = true
			buf.SetTextSilent(draft)
			ctrl.prevDraft = draft
			ctrl.syncing = false
		}

		setDraft := func(next string) {
			ctrl.syncing = true
			buf.SetText(next)
			draftState.Set(next)
			ctrl.prevDraft = next
			ctrl.syncing = false
		}

		reject := func(raw, reason string) {
			if o.OnReject != nil {
				o.OnReject(raw, reason)
			}
		}

		addMany := func(raws []string) int {
			if o.Disabled || o.ReadOnly || len(raws) == 0 {
				return 0
			}
			cur := slices.Clone(tagsState.Peek())
			added := 0
			var addedTags []string
			for _, raw := range raws {
				tag := trimFn(raw)
				if tag == "" {
					reject(raw, "empty")
					continue
				}
				if o.MaxTags > 0 && len(cur) >= o.MaxTags {
					reject(tag, "max")
					continue
				}
				if !o.AllowDuplicates && tagContains(cur, tag, o.CaseSensitive) {
					reject(tag, "duplicate")
					continue
				}
				cur = append(cur, tag)
				addedTags = append(addedTags, tag)
				added++
			}
			if added > 0 {
				tagsState.Set(cur)
				if o.OnAdd != nil {
					for _, t := range addedTags {
						o.OnAdd(t)
					}
				}
				if o.OnChange != nil {
					o.OnChange(slices.Clone(cur))
				}
			}
			return added
		}

		addTag := func(raw string) bool {
			return addMany([]string{raw}) > 0
		}

		removeAt := func(idx int) bool {
			if o.Disabled || o.ReadOnly {
				return false
			}
			cur := tagsState.Peek()
			if idx < 0 || idx >= len(cur) {
				return false
			}
			removed := cur[idx]
			next := slices.Delete(slices.Clone(cur), idx, idx+1)
			tagsState.Set(next)
			if o.OnRemove != nil {
				o.OnRemove(removed, idx)
			}
			if o.OnChange != nil {
				o.OnChange(slices.Clone(next))
			}
			return true
		}

		hasSuggestions := len(o.Suggestions) > 0
		var filtered []string
		if hasSuggestions {
			q := trimFn(draft)
			for _, cand := range o.Suggestions {
				if !o.AllowDuplicates && tagContains(tags, cand, o.CaseSensitive) {
					continue
				}
				if filterFn(q, cand) {
					filtered = append(filtered, cand)
				}
			}
		}

		commitSuggestion := func(item string) {
			if addTag(item) {
				setDraft("")
				ctrl.open.Set(false)
				ctrl.hilite.Set(-1)
			}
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

		var errMsg []*ui.Ref
		if o.Invalid {
			errMsg = o.ErrorMessage
		}

		seenTags := make(map[string]int, len(tags))
		for i, tag := range tags {
				idx := i
				tagVal := tag
				occ := seenTags[tagVal]
				seenTags[tagVal] = occ + 1
				ui.Key(sc, strOccKey{key: tagVal, occ: occ}, func() {
					var chipStates input.AccessStates
					if o.Disabled {
						chipStates |= input.AccessDisabled
					}
					chipH := ui.Row(sc).Access(ui.Access{
						Role:     input.RoleListItem,
						Label:    tagVal,
						PosInSet: idx + 1,
						SetSize:  len(tags),
						States:   chipStates,
					})
					onRemove := func() {
						removeAt(idx)
					}
					attachRemove := func(bh ui.Node) ui.Node {
						var btnStates input.AccessStates
						if o.Disabled || o.ReadOnly {
							btnStates |= input.AccessDisabled
						} else {
							btnStates |= input.AccessFocusable
						}
						bh = bh.
							Focusable().
							Disabled(o.Disabled || o.ReadOnly).
							Access(ui.Access{
								Role:    input.RoleButton,
								Label:   "Remove " + tagVal,
								States:  btnStates,
								Actions: input.ActionPress,
								OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
									if !o.Disabled && !o.ReadOnly && kind == input.AccessPress {
										onRemove()
										return true
									}
									return false
								},
							}).
							OnClick(func(ev *ui.InputEvent) {
								if !o.Disabled && !o.ReadOnly {
									onRemove()
								}
								if ev != nil {
									ev.StopPropagation()
								}
							}).
							OnKeyDown(func(ev *ui.InputEvent) {
								if !o.Disabled && !o.ReadOnly && isPlainActivateKey(ev) {
									onRemove()
									ev.StopPropagation()
								}
							})
						if !o.Disabled && !o.ReadOnly {
							bh = bh.Cursor(input.CursorPointer)
						}
						return bh
					}
					if o.RenderTag != nil {
						o.RenderTag(sc, TagChipParts{
							Handle:   chipH,
							Tag:      tagVal,
							Index:    idx,
							Disabled: o.Disabled,
							Remove:   attachRemove,
							OnRemove: onRemove,
						})
						return
					}
					chipH.Body(func() {
						ui.Text(sc, tagVal, o.Style)
						attachRemove(ui.Row(sc)).Body(func() {
							ui.Text(sc, "×", o.Style)
						})
					})
				})
			}

			inputLabel := o.Label
			if inputLabel == "" {
				inputLabel = "Add tag"
			}

			applyTagInputAccess := func(rc *ui.Ctx, st edit.TextInputRenderState) {
				if hasSuggestions {
					states := input.AccessFocusable
					if o.Disabled {
						states = input.AccessDisabled
					}
					if o.ReadOnly {
						states |= input.AccessReadOnly
					}
					if o.Invalid {
						states |= input.AccessInvalid
					}
					openNow := ctrl.open.Get(rc) && len(filtered) > 0 && !o.Disabled && !o.ReadOnly
					if openNow {
						states |= input.AccessExpanded
					}
					var actions input.AccessActions
					if !o.Disabled && !o.ReadOnly {
						actions = input.ActionSetValue | input.ActionExpand | input.ActionCollapse
					}
					var controls []*ui.Ref
					if openNow {
						controls = []*ui.Ref{listRef}
					}
					st.Handle.Access(ui.Access{
						Role:         input.RoleComboBox,
						Label:        inputLabel,
						Description:  o.Description,
						Value:        st.Text,
						Placeholder:  o.Placeholder,
						HasPopup:     input.PopupListBox,
						AutoComplete: input.AutoCompleteList,
						States:       states,
						Actions:      actions,
						Controls:     controls,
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
								if !o.ReadOnly && len(filtered) > 0 {
									ctrl.open.Set(true)
									if ctrl.hilite.Peek() < 0 {
										ctrl.hilite.Set(0)
									}
									return true
								}
							case input.AccessCollapse:
								ctrl.open.Set(false)
								ctrl.hilite.Set(-1)
								return true
							case input.AccessSetValue:
								if o.ReadOnly {
									return false
								}
								st.Buffer.SetText(ev.Text)
								sc.SyncTextInput()
								return true
							case input.AccessInsertText:
								if o.ReadOnly {
									return false
								}
								st.Buffer.ReplaceText(nil, ev.Text)
								sc.SyncTextInput()
								return true
							case input.AccessSelectText:
								st.Buffer.SetSelectionRunes(ev.From, ev.To)
								sc.SyncTextInput()
								return true
							}
							return false
						},
					})
				}
			}
			tiOpts := edit.TextInputOpts{
				Buffer:         buf,
				Placeholder:    o.Placeholder,
				Style:          o.Style,
				Disabled:       o.Disabled,
				ReadOnly:       o.ReadOnly,
				Invalid:        o.Invalid,
				Label:          inputLabel,
				Description:    o.Description,
				DescribedBy:    o.DescribedBy,
				ErrorMessage:   errMsg,
				ReadClipboard:  o.ReadClipboard,
				WriteClipboard: o.WriteClipboard,
				OnFocus: func(bool) {
					if hasSuggestions && !o.Disabled && !o.ReadOnly && len(filtered) > 0 {
						ctrl.open.Set(true)
						if ctrl.hilite.Peek() < 0 {
							ctrl.hilite.Set(0)
						}
					}
				},
				OnChange: func(next string) {
					if ctrl.syncing || o.Disabled || o.ReadOnly {
						return
					}
					if _, marked := buf.MarkedRange(); marked {
						return
					}
					parts, hasDelim := tagSplitByDelimiters(next, delims)
					if !hasDelim {
						ctrl.prevDraft = next
						if hasSuggestions {
							ctrl.open.Set(true)
							ctrl.hilite.Set(0)
						}
						return
					}
					var toCommit []string
					remainder := ""
					last := parts[len(parts)-1]
					// Ends with delimiter or multi-rune paste: commit all segments.
					// Single-rune delimiter typed inside existing text: keep trailing segment.
					if last == "" || utf8.RuneCountInString(next)-utf8.RuneCountInString(ctrl.prevDraft) > 1 {
						toCommit = parts
					} else {
						toCommit = parts[:len(parts)-1]
						remainder = last
					}
					addMany(toCommit)
					setDraft(remainder)
					if remainder == "" && hasSuggestions {
						ctrl.hilite.Set(-1)
					}
				},
				OnKeyDown: func(ev *ui.InputEvent) {
					if o.Disabled || ev == nil {
						return
					}
					switch ev.Key {
					case input.KeyDown:
						if o.ReadOnly || !hasSuggestions || len(filtered) == 0 || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
							return
						}
						if !ctrl.open.Peek() {
							ctrl.open.Set(true)
							ctrl.hilite.Set(0)
						} else {
							hi := ctrl.hilite.Peek() + 1
							if hi >= len(filtered) {
								hi = 0
							}
							ctrl.hilite.Set(hi)
						}
						ev.StopPropagation()
					case input.KeyUp:
						if o.ReadOnly || !hasSuggestions || len(filtered) == 0 || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
							return
						}
						if !ctrl.open.Peek() {
							ctrl.open.Set(true)
							ctrl.hilite.Set(len(filtered) - 1)
						} else {
							hi := ctrl.hilite.Peek() - 1
							if hi < 0 {
								hi = len(filtered) - 1
							}
							ctrl.hilite.Set(hi)
						}
						ev.StopPropagation()
					case input.KeyEscape:
						if ctrl.open.Peek() {
							ctrl.open.Set(false)
							ctrl.hilite.Set(-1)
							ev.StopPropagation()
						}
					case input.KeyEnter:
						if !isPlainKey(ev, input.KeyEnter) || o.ReadOnly {
							return
						}
						if ctrl.open.Peek() && len(filtered) > 0 {
							hi := ctrl.hilite.Peek()
							if hi >= 0 && hi < len(filtered) {
								commitSuggestion(filtered[hi])
								ev.StopPropagation()
								return
							}
						}
						raw := draftState.Peek()
						if trimFn(raw) == "" {
							return
						}
						if addTag(raw) {
							setDraft("")
						}
						ev.StopPropagation()
					case input.KeyBackspace:
						if o.ReadOnly || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
							return
						}
						if draftState.Peek() == "" {
							cur := tagsState.Peek()
							if len(cur) > 0 {
								removeAt(len(cur) - 1)
								ev.StopPropagation()
							}
						}
					}
				},
			}
			if o.RenderInput != nil {
				tiOpts.Render = func(rc *ui.Ctx, st edit.TextInputRenderState) {
					applyTagInputAccess(rc, st)
					o.RenderInput(rc, st)
				}
			} else {
				tiOpts.RenderText = func(rc *ui.Ctx, st edit.TextInputRenderState) ui.Node {
					applyTagInputAccess(rc, st)
					return ui.Node{}
				}
			}
			inputH := edit.TextInput(sc, draftState, tiOpts).Ref(inputRef)

			if hasSuggestions && isOpen && len(filtered) > 0 && !o.Disabled && !o.ReadOnly {
				inputH.AddControls(listRef)
				ui.Box(sc).Portal(ui.PortalOpts{
					ZOrder:           o.ZOrder,
					AnchorRef:        inputRef,
					Anchor:           anchor,
					DismissOnOutside: true,
					DismissOnEscape:  true,
					OnDismiss: func(ui.DismissReason) {
						ctrl.open.Set(false)
						ctrl.hilite.Set(-1)
					},
				}).Body(func() {
					listLabel := o.Label
					if listLabel == "" {
						listLabel = "Tag suggestions"
					}
					listH := ui.Col(sc).Ref(listRef).Access(ui.Access{
						Role:   input.RoleList,
						Label:  listLabel,
						States: input.AccessVertical,
					})
					if o.MaxHeight > 0 {
						listH = listH.MaxH(ui.Px(o.MaxHeight)).Clip(ui.ClipRect).Scroll(ui.ScrollOpts{
							State: &ctrl.popupScroll,
							Axes:  ui.ScrollVertical,
						})
					}
					buildItems := func() {
						seenSugg := make(map[string]int, len(filtered))
						for fi, cand := range filtered {
							fIdx := fi
							item := cand
							occ := seenSugg[item]
							seenSugg[item] = occ + 1
							ui.Key(sc, strOccKey{key: item, occ: occ}, func() {
								ui.Scope(sc, func(oc *ui.Ctx) {
									highlighted := fIdx == ctrl.hilite.Get(oc)
									var itemStates input.AccessStates
									if highlighted {
										itemStates |= input.AccessSelected
									}
									optH := ui.Row(oc).
										PreserveFocus().
										Cursor(input.CursorPointer).
										Access(ui.Access{
											Role:     input.RoleListItem,
											Label:    item,
											PosInSet: fIdx + 1,
											SetSize:  len(filtered),
											States:   itemStates,
											Actions:  input.ActionPress,
											OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
												if kind == input.AccessPress {
													commitSuggestion(item)
													return true
												}
												return false
											},
										}).
										OnClick(func(*ui.InputEvent) {
											commitSuggestion(item)
										}).
										OnHover(func(entered bool) {
											if entered {
												ctrl.hilite.Set(fIdx)
											}
										})
									if o.RenderSuggestion != nil {
										o.RenderSuggestion(oc, optH, item, TagSuggestionState{
											Highlighted: highlighted,
											Index:       fIdx,
											Count:       len(filtered),
										})
										return
									}
									optH.Body(func() {
										ui.Text(oc, item, o.Style)
									})
								})
							})
						}
					}
					if o.RenderPopup != nil {
						o.RenderPopup(sc, listH, buildItems)
					} else {
						listH.Body(buildItems)
					}
				})
			}
		})
	})

	return root
}
