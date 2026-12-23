package nav

import (
	"fmt"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// TabActivationMode controls whether arrow/typeahead focus movement in a tab
// list activates tabs immediately or requires explicit Enter/Space/Click.
type TabActivationMode uint8

const (
	TabAutomatic TabActivationMode = iota
	TabManual
)

// TabsOpts configures a headless Tabs widget.
type TabsOpts[T any] struct {
	Orientation  focus.Orientation
	Activation   TabActivationMode
	NoLoop       bool
	Dir          ui.Dir
	Disabled     bool
	ItemDisabled func(T) bool
	ItemLabel    func(T) string
	ItemTestID   func(T) string
	// ItemKey returns a stable identity for item. Required when T is not
	// comparable; when set it is used instead of == for all item matching.
	ItemKey     func(T) string
	KeepMounted bool
	Transition  ui.TransitionSpec
	Label       string
	Description string
	TestID      string
	OnChange    func(T)
}

// TabPanelState describes the visibility and ChannelBank-driven transition
// state of a tab panel.
type TabPanelState struct {
	Shown    bool
	Entering bool
	Exiting  bool
	Progress ui.Channel
}

// TabState describes the current state of an individual tab passed to the
// caller's tab item render callback.
type TabState struct {
	Selected bool
	Focused  bool
	Disabled bool
	Index    int
	Count    int
}

type tabsController[T any] struct {
	comparable    bool
	roving        *focus.RovingController
	ta            focus.Typeahead
	focusedIdx    ui.State[int]
	fallbackState ui.State[T]
	tabHandles    []ui.Node
	panelRefs     []*ui.Ref
	prevActive    T
	hasPrevActive bool
}

type tabPanelStableKey struct {
	k itemStableKey
}

// TabsAPI provides composable TabList and Panel builders inside a Tabs scope.
type TabsAPI[T any] struct {
	ctrl       *tabsController[T]
	eq         itemEq[T]
	active     *ui.State[T]
	activeVal  T
	activeIdx  int
	focusedIdx int
	items      []T
	opts       TabsOpts[T]
}

// Active returns the currently selected tab value.
func (a TabsAPI[T]) Active() T {
	return a.activeVal
}

// Tabs binds a slice of tab items to active inside an isolated ui.Scope so
// switching tabs rebuilds only the Tabs subtree without rebuilding its parent.
func Tabs[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, api TabsAPI[T]),
	opts ...TabsOpts[T],
) {
	if render == nil {
		return
	}
	var o TabsOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}

	ui.Scope(c, func(c *ui.Ctx) {
		loop := !o.NoLoop
		isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && c != nil && c.EffectiveDir() == ui.DirRTL)
		rovingOpts := focus.RovingOpts{
			Orientation: o.Orientation,
			Loop:        loop,
			RTL:         isRTL,
		}

		ctrl := ui.Use(c, func(ctrl *tabsController[T]) {
			eq := itemEq[T]{key: o.ItemKey, comparable: itemComparable[T]()}
			eq.check("Tabs", "TabsOpts")
			if len(items) > 0 {
				ctrl.fallbackState.Set(items[0])
			}
			initIdx := 0
			if active != nil {
				cur := active.Peek()
				if idx := eq.indexOf(items, cur); idx >= 0 {
					initIdx = idx
				}
			}
			ctrl.comparable = eq.comparable
			ctrl.roving = focus.NewRovingController(rovingOpts, initIdx)
			ctrl.focusedIdx.Set(-1)
		})
		ctrl.roving.SetOpts(rovingOpts)
		eq := itemEq[T]{key: o.ItemKey, comparable: ctrl.comparable}
		eq.check("Tabs", "TabsOpts")

		activeState := active
		if activeState == nil {
			activeState = &ctrl.fallbackState
		}
		activeVal := activeState.Get(c)
		activeIdx := eq.indexOf(items, activeVal)

		if !ctrl.hasPrevActive || !eq.equal(ctrl.prevActive, activeVal) {
			ctrl.prevActive = activeVal
			ctrl.hasPrevActive = true
			if activeIdx >= 0 {
				ctrl.roving.SetActive(activeIdx)
			}
		}

		focusedIdx := ctrl.focusedIdx.Get(c)

		if cap(ctrl.tabHandles) < len(items) {
			ctrl.tabHandles = make([]ui.Node, len(items))
		} else {
			ctrl.tabHandles = ctrl.tabHandles[:len(items)]
			clear(ctrl.tabHandles)
		}
		if cap(ctrl.panelRefs) < len(items) {
			ctrl.panelRefs = make([]*ui.Ref, len(items))
		} else {
			ctrl.panelRefs = ctrl.panelRefs[:len(items)]
			clear(ctrl.panelRefs)
		}

		api := TabsAPI[T]{
			ctrl:       ctrl,
			eq:         eq,
			active:     activeState,
			activeVal:  activeVal,
			activeIdx:  activeIdx,
			focusedIdx: focusedIdx,
			items:      items,
			opts:       o,
		}
		render(c, api)
	})
}

// TabList creates the root tablist container (ui.Row or ui.Col depending on
// Orientation) with RoleTabList, orientation ARIA state, and roving keyboard
// navigation, and returns its ui.Handle for caller styling.
func (a TabsAPI[T]) TabList(
	c *ui.Ctx,
	body func(renderTabItems func(func(c *ui.Ctx, h ui.Node, item T, st TabState))),
) ui.Node {
	var listHandle ui.Node
	if a.opts.Orientation == focus.Vertical {
		listHandle = ui.Col(c)
	} else {
		listHandle = ui.Row(c)
	}

	var listStates input.AccessStates
	switch a.opts.Orientation {
	case focus.Vertical:
		listStates |= input.AccessVertical
	case focus.Horizontal:
		listStates |= input.AccessHorizontal
	default:
		listStates |= input.AccessHorizontal | input.AccessVertical
	}
	if a.opts.Disabled {
		listStates |= input.AccessDisabled
	}

	if a.opts.Dir != ui.DirAuto {
		listHandle = listHandle.Dir(a.opts.Dir)
	}
	if a.opts.Disabled {
		listHandle = listHandle.Disabled(true)
	}
	listHandle = listHandle.
		Access(ui.Access{
			Role:        input.RoleTabList,
			Label:       a.opts.Label,
			Description: a.opts.Description,
			TestID:      a.opts.TestID,
			States:      listStates,
		})

	if body == nil {
		return listHandle
	}

	return listHandle.Body(func() {
		renderTabItems := func(itemRender func(c *ui.Ctx, h ui.Node, item T, st TabState)) {
			if itemRender == nil {
				return
			}
			ctrl := a.ctrl
			roving := ctrl.roving
			count := len(a.items)
			roving.Begin(count)

			isItemDisabled := func(i int) bool {
				if i < 0 || i >= count {
					return true
				}
				return a.opts.Disabled || (a.opts.ItemDisabled != nil && a.opts.ItemDisabled(a.items[i]))
			}
			itemLabelAt := func(i int) string {
				if i < 0 || i >= count {
					return ""
				}
				return resolveTabLabel(a.items[i], a.opts.ItemLabel)
			}

			// Pre-populate disabled flags so TabIndex sees the full set on iteration 0.
			for i := 0; i < count; i++ {
				roving.Register(i, nil, isItemDisabled(i))
			}

			selectIndex := func(idx int) {
				if isItemDisabled(idx) {
					return
				}
				next := a.items[idx]
				changed := !a.eq.equal(next, a.active.Peek())
				a.active.Set(next)
				if changed && a.opts.OnChange != nil {
					a.opts.OnChange(next)
				}
			}

			var seenStr map[string]int
			var seenAny map[any]int
			if a.eq.key != nil {
				seenStr = make(map[string]int, count)
			} else {
				seenAny = make(map[any]int, count)
			}
			for i, itemVal := range a.items {
				idx := i
				item := itemVal
				dis := isItemDisabled(idx)
				sel := idx == a.activeIdx
				foc := idx == a.focusedIdx
				lbl := itemLabelAt(idx)
				var itemTestID string
				if a.opts.ItemTestID != nil {
					itemTestID = a.opts.ItemTestID(item)
				}

				var states input.AccessStates
				if dis {
					states |= input.AccessDisabled
				} else {
					states |= input.AccessFocusable
				}
				if sel {
					states |= input.AccessSelected | input.AccessChecked
				}

				ui.Key(c, a.eq.keyFor(item, seenStr, seenAny), func() {
					tabRef := ui.Use[ui.Ref](c)
					h := ui.Row(c).Ref(tabRef)
					roving.Register(idx, tabRef, dis)
					if idx < len(ctrl.tabHandles) {
						ctrl.tabHandles[idx] = h
					}
					if idx < len(ctrl.panelRefs) && ctrl.panelRefs[idx] != nil {
						h.AddControls(ctrl.panelRefs[idx])
					}

					h = h.
						Focusable().
						Disabled(dis).
						TabIndex(roving.TabIndex(c, idx)).
						OnFocus(func(bool) {
							roving.SetActive(idx)
							ctrl.focusedIdx.Set(idx)
						}).
						OnBlur(func() {
							if ctrl.focusedIdx.Peek() == idx {
								ctrl.focusedIdx.Set(-1)
							}
						}).
						Access(ui.Access{
							Role:     input.RoleTab,
							Label:    lbl,
							TestID:   itemTestID,
							States:   states,
							Actions:  input.ActionPress,
							PosInSet: idx + 1,
							SetSize:  count,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if !dis && kind == input.AccessPress {
									roving.FocusItem(idx)
									selectIndex(idx)
									return true
								}
								return false
							},
						}).
						OnClick(func(*ui.InputEvent) {
							if !dis {
								ctrl.ta.Clear()
								roving.SetActive(idx)
								selectIndex(idx)
							}
						}).
						OnKeyDown(func(ev *ui.InputEvent) {
							if a.opts.Disabled {
								return
							}
							if nxt, moved := roving.HandleKey(c, idx, ev); moved {
								ctrl.ta.Clear()
								if a.opts.Activation == TabAutomatic {
									selectIndex(nxt)
								}
								return
							}
							if a.opts.Activation == TabManual && !dis && isPlainActivateKey(ev) {
								ctrl.ta.Clear()
								selectIndex(idx)
								ev.StopPropagation()
								return
							}
							if nxt, ok := ctrl.ta.MatchKey(ev, count, idx, itemLabelAt, isItemDisabled); ok {
								roving.FocusItem(nxt)
								if a.opts.Activation == TabAutomatic {
									selectIndex(nxt)
								}
								ev.StopPropagation()
							}
						})
					if !dis {
						h = h.Cursor(input.CursorPointer)
					}

					itemRender(c, h, item, TabState{
						Selected: sel,
						Focused:  foc,
						Disabled: dis,
						Index:    idx,
						Count:    count,
					})
				})
			}
		}
		body(renderTabItems)
	})
}

// Panel renders the tab panel for item inside an isolated ui.Scope with
// optional ChannelBank-driven enter/exit transitions or KeepMounted collapsing.
func (a TabsAPI[T]) Panel(c *ui.Ctx, item T, body func(c *ui.Ctx, h ui.Node, st TabPanelState)) {
	idx := a.eq.indexOf(a.items, item)
	if idx < 0 {
		return
	}
	isSelected := idx == a.activeIdx
	label := resolveTabLabel(item, a.opts.ItemLabel)
	ctrl := a.ctrl

	ui.Key(c, tabPanelStableKey{k: a.eq.keyAt(a.items, idx)}, func() {
		psSpec := ui.PresenceTransition(a.opts.Transition)
		psSpec.KeepMounted = a.opts.KeepMounted
		psSpec.SkipInitialEnter = true
		ui.Presence(c, isSelected, psSpec, func(c *ui.Ctx, ps ui.PresenceState) {
			panelRef := ui.Use[ui.Ref](c)
			p := ui.Col(c).
				Access(ui.Access{
					Role:  input.RoleTabPanel,
					Label: label,
				})
			if isSelected {
				p = p.Ref(panelRef)
				if idx < len(ctrl.panelRefs) {
					ctrl.panelRefs[idx] = panelRef
				}
				if idx < len(ctrl.tabHandles) && ctrl.tabHandles[idx].Key() != 0 {
					ctrl.tabHandles[idx].AddControls(panelRef)
				}
			} else if ps.Closed {
				p = p.Collapsed()
			}
			p.Body(func() {
				if body != nil {
					body(c, p, TabPanelState{
						Shown:    isSelected,
						Entering: ps.Entering,
						Exiting:  ps.Exiting,
						Progress: ps.Progress,
					})
				}
			})
		})
	})
}

func resolveTabLabel[T any](item T, fn func(T) string) string {
	if fn != nil {
		return fn(item)
	}
	if s, ok := any(item).(string); ok {
		return s
	}
	if s, ok := any(item).(fmt.Stringer); ok {
		return s.String()
	}
	return ""
}

func isPlainKey(ev *ui.InputEvent, key input.Key) bool {
	return ev != nil && ev.Key == key && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0
}

// isPlainActivateKey reports whether ev is Enter or Space without shortcut
// modifiers (Ctrl, Super, or Alt) so modified presses reach window shortcuts.
func isPlainActivateKey(ev *ui.InputEvent) bool {
	return isPlainKey(ev, input.KeyEnter) || isPlainKey(ev, input.KeySpace)
}
