package collection

import (
	"fmt"
	"strings"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// CommandItem describes a single command entry inside CommandPalette.
type CommandItem struct {
	ID       string
	Label    string
	Group    string
	Keywords []string
	Shortcut string
	Disabled bool
	OnSelect func()
}

// CommandItemState passes live active/disabled/position state to RenderItem.
type CommandItemState struct {
	Active   bool
	Disabled bool
	Index    int
	Count    int
}

// CommandPaletteInputParts passes the live edit.TextInput render state (with
// RoleComboBox accessibility already attached to Handle) and query helpers to
// CommandPaletteOpts.RenderInput.
type CommandPaletteInputParts struct {
	edit.TextInputRenderState
	Query    string
	SetQuery func(string)
}

// CommandPaletteParts passes the modal dialog backdrop/panel handles and slot
// builders to CommandPaletteOpts.RenderPanel.
type CommandPaletteParts struct {
	Backdrop    ui.Node
	Panel       ui.Node
	State       overlay.OverlayState
	Query       string
	Close       func()
	RenderInput func()
	RenderList  func()
}

// CommandPaletteOpts configures a headless modal CommandPalette overlay.
type CommandPaletteOpts struct {
	Label               string
	Description         string
	Placeholder         string
	Style               text.Style
	TextColor           ui.Color
	PlaceholderColor    ui.Color
	CaretColor          ui.Color
	SelectionColor      ui.Color
	ReadClipboard       func() string
	WriteClipboard      func(string)
	TestID              string
	ZOrder              int32
	NoDismissOnOutside  bool
	NoDismissOnEscape   bool
	NoFocusTrap         bool
	KeepOpenOnSelect    bool
	NoResetQueryOnClose bool
	Transition          ui.TransitionSpec
	ReturnFocus         *ui.Ref
	Filter              func(query string, item CommandItem) bool
	RenderPanel         func(c *ui.Ctx, p CommandPaletteParts)
	RenderInput         func(c *ui.Ctx, p CommandPaletteInputParts)
	RenderList          func(c *ui.Ctx, h ui.Node, body func())
	RenderGroup         func(c *ui.Ctx, h ui.Node, group string)
	RenderItem          func(c *ui.Ctx, h ui.Node, item CommandItem, st CommandItemState)
	RenderEmpty         func(c *ui.Ctx, h ui.Node, query string)
	OnSelect            func(CommandItem)
	OnQueryChange       func(string)
	OnBeforeDismiss     func(ui.DismissReason) bool
	OnDismiss           func(ui.DismissReason)
}

type commandPaletteSlot struct {
	active          ui.State[int]
	fallbackQuery   ui.State[string]
	inputRef        ui.Ref
	listRef         ui.Ref
	itemRefs        map[int]*ui.Ref
	wasOpen         bool
	activeValid     bool
	activeQuery     string
	resolvedActive  int
	ordered         []CommandItem
	pendingReset    bool
	pendingResetGen uint64
}

func defaultCommandFilter(query string, item CommandItem) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(item.Label), q) {
		return true
	}
	for _, kw := range item.Keywords {
		if strings.Contains(strings.ToLower(kw), q) {
			return true
		}
	}
	return false
}

// groupCommandItems filters items and orders matches by first-seen Group while
// preserving relative order within each group.
func groupCommandItems(items []CommandItem, query string, filter func(string, CommandItem) bool) []CommandItem {
	if filter == nil {
		filter = defaultCommandFilter
	}
	var out []CommandItem
	var groupOrder []string
	groups := make(map[string][]CommandItem)
	for _, it := range items {
		if !filter(query, it) {
			continue
		}
		if _, seen := groups[it.Group]; !seen {
			groupOrder = append(groupOrder, it.Group)
		}
		groups[it.Group] = append(groups[it.Group], it)
	}
	for _, g := range groupOrder {
		out = append(out, groups[g]...)
	}
	return out
}

func firstEnabledCommand(items []CommandItem) int {
	for i := range items {
		if !items[i].Disabled {
			return i
		}
	}
	return -1
}

func lastEnabledCommand(items []CommandItem) int {
	for i := len(items) - 1; i >= 0; i-- {
		if !items[i].Disabled {
			return i
		}
	}
	return -1
}

func stepEnabledCommand(items []CommandItem, cur, delta int) int {
	n := len(items)
	if n == 0 {
		return -1
	}
	if cur < 0 || cur >= n {
		if delta >= 0 {
			return firstEnabledCommand(items)
		}
		return lastEnabledCommand(items)
	}
	for step := 1; step <= n; step++ {
		idx := (cur + delta*step) % n
		if idx < 0 {
			idx += n
		}
		if !items[idx].Disabled {
			return idx
		}
	}
	return -1
}

// CommandPalette renders a headless modal command palette built on
// overlay.Dialog (modal backdrop, focus trap, Escape/outside dismissal, focus
// restoration) and edit.TextInput (full IME/CJK, caret, selection, and
// clipboard support). It exposes RoleDialog, RoleComboBox, RoleList, and
// RoleListItem accessibility semantics, built-in case-insensitive
// label/keyword filtering, grouping, stable command-ID row keying, and
// keyboard navigation (ArrowUp/ArrowDown/Home/End/plain Enter/Escape).
func CommandPalette(
	c *ui.Ctx,
	open *ui.State[bool],
	query *ui.State[string],
	items []CommandItem,
	opts ...CommandPaletteOpts,
) {
	var o CommandPaletteOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	ui.Scope(c, func(c *ui.Ctx) {
		slot := ui.Use(c, func(s *commandPaletteSlot) {
			s.active.Set(-1)
			s.resolvedActive = -1
			s.itemRefs = make(map[int]*ui.Ref, 32)
		})
		qState := query
		if qState == nil {
			qState = &slot.fallbackQuery
		}

		isOpen := open != nil && open.Get(c)
		if !isOpen && slot.wasOpen {
			slot.wasOpen = false
			slot.activeValid = false
			slot.activeQuery = ""
			slot.resolvedActive = -1
			clear(slot.ordered)
			slot.ordered = nil
			if !o.NoResetQueryOnClose && qState.Peek() != "" {
				slot.pendingReset = true
				slot.pendingResetGen++
			}
		}
		if isOpen {
			slot.pendingReset = false
		}
		if slot.pendingReset {
			gen := slot.pendingResetGen
			ui.Key(c, gen, func() {
				ui.Box(c).Absolute().Size(ui.Px(0), ui.Px(0)).OnLayout(func(geom.RectF, geom.RectF) {
					if slot.pendingReset && slot.pendingResetGen == gen && (open == nil || !open.Peek()) {
						slot.pendingReset = false
						if qState.Peek() != "" {
							qState.Set("")
							if o.OnQueryChange != nil {
								o.OnQueryChange("")
							}
						}
					}
				})
			})
		}

		dlgOpts := overlay.DialogOpts{
			Label:              o.Label,
			Description:        o.Description,
			TestID:             o.TestID,
			NoDismissOnOutside: o.NoDismissOnOutside,
			NoDismissOnEscape:  o.NoDismissOnEscape,
			NoFocusTrap:        o.NoFocusTrap,
			InitialFocus:       &slot.inputRef,
			ReturnFocus:        o.ReturnFocus,
			ZOrder:             o.ZOrder,
			Transition:         o.Transition,
			OnBeforeDismiss:    o.OnBeforeDismiss,
			OnDismiss: func(r ui.DismissReason) {
				slot.activeValid = false
				slot.activeQuery = ""
				if !o.NoResetQueryOnClose && qState.Peek() != "" {
					qState.Set("")
					if o.OnQueryChange != nil {
						o.OnQueryChange("")
					}
				}
				if o.OnDismiss != nil {
					o.OnDismiss(r)
				}
			},
		}

		overlay.Dialog(c, open, func(c *ui.Ctx, d overlay.DialogParts) {
			justOpened := isOpen && !slot.wasOpen
			if isOpen {
				slot.wasOpen = true
			}
			d.SetInitialFocus(&slot.inputRef)

			q := qState.Get(c)
			ordered := groupCommandItems(items, q, o.Filter)
			if justOpened {
				slot.activeValid = false
				slot.activeQuery = q
			}
			resolveActive := func(raw int) int {
				if !slot.activeValid || q != slot.activeQuery {
					return firstEnabledCommand(ordered)
				}
				if raw < 0 || raw >= len(ordered) || ordered[raw].Disabled {
					return firstEnabledCommand(ordered)
				}
				return raw
			}
			slot.ordered = ordered
			slot.resolvedActive = resolveActive(slot.active.Peek())

			setActive := func(idx int) {
				slot.activeValid = true
				slot.activeQuery = qState.Peek()
				slot.resolvedActive = idx
				slot.active.Set(idx)
				if r := slot.itemRefs[idx]; r != nil && r.Key() != 0 {
					r.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
				}
			}

			setQuery := func(next string) {
				if qState.Peek() == next {
					return
				}
				slot.activeValid = false
				slot.activeQuery = next
				qState.Set(next)
				if o.OnQueryChange != nil {
					o.OnQueryChange(next)
				}
			}

			selectIdx := func(idx int) {
				if idx < 0 || idx >= len(slot.ordered) {
					return
				}
				it := slot.ordered[idx]
				if it.Disabled {
					return
				}
				if it.OnSelect != nil {
					it.OnSelect()
				}
				if o.OnSelect != nil {
					o.OnSelect(it)
				}
				if !o.KeepOpenOnSelect {
					d.Dismiss(ui.DismissSelection)
				}
			}

			onInputKey := func(ev *ui.InputEvent) {
				switch ev.Key {
				case input.KeyDown:
					if ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					if nxt := stepEnabledCommand(slot.ordered, slot.resolvedActive, 1); nxt >= 0 {
						setActive(nxt)
					}
					ev.StopPropagation()
				case input.KeyUp:
					if ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					if nxt := stepEnabledCommand(slot.ordered, slot.resolvedActive, -1); nxt >= 0 {
						setActive(nxt)
					}
					ev.StopPropagation()
				case input.KeyHome:
					if ev.Mods != 0 || qState.Peek() != "" {
						return
					}
					if nxt := firstEnabledCommand(slot.ordered); nxt >= 0 {
						setActive(nxt)
					}
					ev.StopPropagation()
				case input.KeyEnd:
					if ev.Mods != 0 || qState.Peek() != "" {
						return
					}
					if nxt := lastEnabledCommand(slot.ordered); nxt >= 0 {
						setActive(nxt)
					}
					ev.StopPropagation()
				case input.KeyEnter:
					if !isPlainKey(ev, input.KeyEnter) {
						return
					}
					if slot.resolvedActive >= 0 {
						selectIdx(slot.resolvedActive)
						ev.StopPropagation()
					}
				}
			}

			buildInputAccess := func(st edit.TextInputRenderState) ui.Access {
				inputLabel := o.Label
				if inputLabel == "" {
					inputLabel = o.Placeholder
				}
				return ui.Access{
					Role:         input.RoleComboBox,
					Label:        inputLabel,
					Value:        st.Text,
					Placeholder:  o.Placeholder,
					States:       input.AccessFocusable | input.AccessExpanded,
					HasPopup:     input.PopupListBox,
					AutoComplete: input.AutoCompleteList,
					Controls:     []*ui.Ref{&slot.listRef},
					SelStart:     st.RuneSelection[0],
					SelEnd:       st.RuneSelection[1],
					Actions:      input.ActionSetValue,
					OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
						switch kind {
						case input.AccessSetValue:
							st.Buffer.SetText(ev.Text)
							c.SyncTextInput()
							return true
						case input.AccessInsertText:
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

			renderInput := func() {
				inputLabel := o.Label
				if inputLabel == "" {
					inputLabel = o.Placeholder
				}
				tiOpts := edit.TextInputOpts{
					Placeholder:      o.Placeholder,
					Style:            o.Style,
					TextColor:        o.TextColor,
					PlaceholderColor: o.PlaceholderColor,
					CaretColor:       o.CaretColor,
					SelectionColor:   o.SelectionColor,
					Label:            inputLabel,
					ReadClipboard:    o.ReadClipboard,
					WriteClipboard:   o.WriteClipboard,
					OnChange: func(next string) {
						slot.activeValid = false
						slot.activeQuery = next
						if o.OnQueryChange != nil {
							o.OnQueryChange(next)
						}
					},
					OnKeyDown: onInputKey,
				}
				if o.RenderInput != nil {
					tiOpts.Render = func(c *ui.Ctx, st edit.TextInputRenderState) {
						st.Handle.Access(buildInputAccess(st))
						o.RenderInput(c, CommandPaletteInputParts{
							TextInputRenderState: st,
							Query:                st.Text,
							SetQuery:             setQuery,
						})
					}
				} else {
					tiOpts.RenderText = func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
						st.Handle.Access(buildInputAccess(st))
						return ui.Node{}
					}
				}
				edit.TextInput(c, qState, tiOpts).Ref(&slot.inputRef)
			}

			renderListBody := func() {
				if len(ordered) == 0 {
					ui.Key(c, "empty", func() {
						emptyH := ui.Box(c)
						if o.RenderEmpty != nil {
							o.RenderEmpty(c, emptyH, q)
						}
					})
					return
				}
				lastGroup := ""
				hasGroup := false
				total := len(ordered)
				var seenIDs map[string]int
				for i, it := range ordered {
					if it.Group != "" && (!hasGroup || it.Group != lastGroup) {
						hasGroup = true
						lastGroup = it.Group
						gKey := "grp-" + it.Group
						gName := it.Group
						ui.Key(c, gKey, func() {
							gh := ui.Box(c).Access(ui.Access{
								Role:  input.RoleGroup,
								Label: gName,
							})
							if o.RenderGroup != nil {
								o.RenderGroup(c, gh, gName)
							}
						})
					}
					idx := i
					item := it
					baseKey := item.ID
					if baseKey == "" {
						baseKey = "label:" + item.Label
					}
					itemKey := "cmd-" + baseKey
					if seenIDs == nil {
						seenIDs = make(map[string]int, total)
					}
					if count := seenIDs[baseKey]; count > 0 {
						itemKey = fmt.Sprintf("cmd-%s#%d", baseKey, count)
					}
					seenIDs[baseKey]++
					ui.Key(c, itemKey, func() {
						ui.Scope(c, func(ic *ui.Ctx) {
							curActive := resolveActive(slot.active.Get(ic))
							isActive := idx == curActive && !item.Disabled
							states := input.AccessSelectable
							if item.Disabled {
								states = input.AccessDisabled
							} else if isActive {
								states |= input.AccessSelected
							}
							itemRef := ui.Use[ui.Ref](ic)
							trackMountedRef(ic, slot.itemRefs, idx, itemRef)
							ih := ui.Box(ic).
								Ref(itemRef).
								Access(ui.Access{
									Role:         input.RoleListItem,
									Label:        item.Label,
									KeyShortcuts: item.Shortcut,
									States:       states,
									PosInSet:     idx + 1,
									SetSize:      total,
									Actions:      input.ActionPress,
									OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
										if kind == input.AccessPress && !item.Disabled {
											setActive(idx)
											selectIdx(idx)
											return true
										}
										return false
									},
								}).
								OnClick(func(*ui.InputEvent) {
									if !item.Disabled {
										setActive(idx)
										selectIdx(idx)
									}
								})
							if o.RenderItem != nil {
								o.RenderItem(ic, ih, item, CommandItemState{
									Active:   isActive,
									Disabled: item.Disabled,
									Index:    idx,
									Count:    total,
								})
							}
						})
					})
				}
			}

			renderList := func() {
				listH := ui.Col(c).
					Ref(&slot.listRef).
					Access(ui.Access{
						Role:  input.RoleList,
						Label: o.Label,
					})
				if o.RenderList != nil {
					o.RenderList(c, listH, renderListBody)
					return
				}
				listH.Body(renderListBody)
			}

			if o.RenderPanel != nil {
				o.RenderPanel(c, CommandPaletteParts{
					Backdrop:    d.Backdrop,
					Panel:       d.Panel,
					State:       d.State,
					Query:       q,
					Close:       d.Close,
					RenderInput: renderInput,
					RenderList:  renderList,
				})
				return
			}
			d.Panel.Body(func() {
				renderInput()
				renderList()
			})
		}, dlgOpts)
	})
}
