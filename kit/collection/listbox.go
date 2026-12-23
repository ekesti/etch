package collection

import (
	"fmt"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ListboxItemState describes the live per-item state passed to Listbox and
// Select option render callbacks.
type ListboxItemState struct {
	Selected bool
	Focused  bool
	Disabled bool
	Index    int
	Count    int
}

// ListboxOpts configures a headless Listbox with roving focus, typeahead,
// single or multi-item selection, and optional pull-based ui.ForN virtualization.
//
// ItemKey identifies items of non-comparable T (e.g. structs holding slices);
// comparable T is identified by value when ItemKey is nil. When set, ItemKey is
// also installed on Selection so selection follows keys, not values.
// ViewportHeight fixes the virtualized viewport height in DIPs.
type ListboxOpts[T any] struct {
	Orientation         focus.Orientation
	HasOrientation      bool // set true to explicitly select focus.Horizontal (zero value) without ItemWidth/ViewportWidth
	SelectionMode       focus.SelectionMode
	Selection           *focus.SelectionModel[T]
	ItemKey             func(T) string
	Scroll              *ui.ScrollState
	ItemHeight          float32
	EstimatedItemHeight float32
	ItemWidth           float32
	ViewportHeight      float32
	ViewportWidth       float32
	Overscan            int
	Loop                bool
	Disabled            bool
	Invalid             bool
	ItemDisabled        func(T) bool
	ItemLabel           func(T) string
	ItemTestID          func(T) string
	Label               string
	Description         string
	TestID              string
	DescribedBy         []*ui.Ref
	ErrorMessage        []*ui.Ref
	TypeaheadReset      time.Duration
	OnChange            func([]T)
	OnActivate          func(T)
}

type listboxController[T any] struct {
	comparable         bool
	roving             *focus.RovingController
	ta                 focus.Typeahead
	focusedIdx         *ui.State[int]
	focusedRef         *ui.Ref
	focusedKey         any
	hasFocusedKey      bool
	ownSel             *focus.SelectionModel[T]
	mountedRefs        map[int]*ui.Ref
	pendingFocusIdx    int
	pendingFocusKey    any
	hasPendingFocusKey bool
	prevActive         T
	hasActive          bool
	occKeyBuf          []itemOccKey
	varVirtBuf         []varVirtItem
	varVirtGen         uint64
}

func resolveItemLabel[T any](item T, fn func(T) string) string {
	if fn != nil {
		return fn(item)
	}
	if s, ok := any(item).(string); ok {
		return s
	}
	return fmt.Sprint(item)
}

// Listbox renders a headless, WAI-ARIA compliant single- or multi-select list
// inside an isolated ui.Scope with roving focus, typeahead search, Shift-range,
// Ctrl/Cmd-toggle, Arrow/Home/End/PageUp/PageDown/Enter/Space keyboarding, and
// pull-based ui.ForN virtualization when Scroll and ItemHeight are provided.
func Listbox[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, h ui.Node, item T, st ListboxItemState),
	opts ...ListboxOpts[T],
) ui.Node {
	var o ListboxOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}
	orient := o.Orientation
	if !o.HasOrientation && orient == 0 && o.ItemWidth <= 0 && o.ViewportWidth <= 0 {
		orient = focus.Vertical
	}

	horizontal := orient == focus.Horizontal
	itemExtent := o.ItemHeight
	vpExtent := o.ViewportHeight
	if horizontal {
		if o.ItemWidth > 0 {
			itemExtent = o.ItemWidth
		}
		if o.ViewportWidth > 0 {
			vpExtent = o.ViewportWidth
		}
	}
	uniformVirt := o.Scroll != nil && itemExtent > 0
	varVirt := o.Scroll != nil && itemExtent <= 0 && o.EstimatedItemHeight > 0
	virtualized := uniformVirt || varVirt
	selMode := o.SelectionMode
	if o.Selection != nil {
		selMode = o.Selection.Mode()
	}

	var listStates input.AccessStates
	switch orient {
	case focus.Horizontal:
		listStates |= input.AccessHorizontal
	case focus.Both:
		listStates |= input.AccessHorizontal | input.AccessVertical
	default:
		listStates |= input.AccessVertical
	}
	if o.Disabled {
		listStates |= input.AccessDisabled
	}
	if o.Invalid {
		listStates |= input.AccessInvalid
	}
	if selMode == focus.SelectionMultiple {
		listStates |= input.AccessMultiselectable
	}

	var errMsg []*ui.Ref
	if o.Invalid {
		errMsg = o.ErrorMessage
	}

	var root ui.Node
	if orient == focus.Horizontal {
		root = ui.Row(c)
	} else {
		root = ui.Col(c)
	}
	root = root.
		Disabled(o.Disabled).
		Access(ui.Access{
			Role:         input.RoleList,
			Label:        o.Label,
			Description:  o.Description,
			TestID:       o.TestID,
			States:       listStates,
			DescribedBy:  o.DescribedBy,
			ErrorMessage: errMsg,
		})

	if !virtualized && o.Scroll != nil {
		axes := ui.ScrollVertical
		if orient == focus.Horizontal {
			axes = ui.ScrollHorizontal
		} else if orient == focus.Both {
			axes = ui.ScrollBoth
		}
		root = root.Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: axes})
	}

	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			rovingOpts := focus.RovingOpts{
				Orientation: orient,
				Loop:        o.Loop,
			}

			ctrl := ui.Use(c, func(lc *listboxController[T]) {
				cmp := isComparable[T]()
				keys := newItemKeys("Listbox", "ListboxOpts.ItemKey", cmp, o.ItemKey)
				initIdx := -1
				if active != nil {
					initIdx = keys.indexOf(items, active.Peek())
				}
				var own *focus.SelectionModel[T]
				if o.Selection == nil {
					if initIdx >= 0 {
						own = focus.NewKeyedSelectionModel(o.SelectionMode, o.ItemKey, items[initIdx])
					} else {
						own = focus.NewKeyedSelectionModel[T](o.SelectionMode, o.ItemKey)
					}
				}
				lc.comparable = cmp
				lc.roving = focus.NewRovingController(rovingOpts, max(initIdx, 0))
				lc.focusedIdx = ui.NewState(-1)
				lc.ownSel = own
				lc.mountedRefs = make(map[int]*ui.Ref, 32)
				lc.pendingFocusIdx = -1
			})
			ctrl.roving.SetOpts(rovingOpts)
			if o.TypeaheadReset > 0 {
				ctrl.ta.ResetDelay = o.TypeaheadReset
			}

			keys := newItemKeys("Listbox", "ListboxOpts.ItemKey", ctrl.comparable, o.ItemKey)
			sel := o.Selection
			if sel == nil {
				sel = ctrl.ownSel
				sel.SetMode(o.SelectionMode)
				sel.SetOnChange(o.OnChange)
			}
			if o.ItemKey != nil {
				sel.SetKey(o.ItemKey)
			}
			selMode = sel.Mode()

			if active != nil {
				curActive := active.Get(c)
				if !ctrl.hasActive || !keys.eq(ctrl.prevActive, curActive) {
					ctrl.prevActive = curActive
					ctrl.hasActive = true
					if idx := keys.indexOf(items, curActive); idx >= 0 {
						if selMode == focus.SelectionSingle && !sel.IsSelected(curActive) {
							sel.Select(curActive)
						}
						ctrl.roving.SetActive(idx)
					}
				}
			}

			count := len(items)
			if ctrl.pendingFocusIdx >= count {
				ctrl.pendingFocusIdx = -1
			}
			isItemDisabled := func(i int) bool {
				if i < 0 || i >= count {
					return true
				}
				return o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(items[i]))
			}
			itemLabelAt := func(i int) string {
				if i < 0 || i >= count {
					return ""
				}
				return resolveItemLabel(items[i], o.ItemLabel)
			}

			if virtualized {
				ctrl.roving.BeginVirtual(count, isItemDisabled)
			} else {
				ctrl.roving.Begin(count)
				for i := range count {
					ctrl.roving.Register(i, nil, isItemDisabled(i))
				}
			}

			if uniformVirt && ctrl.hasFocusedKey && ctrl.focusedRef != nil && ctrl.focusedRef.IsFocused(nil) {
				oldIdx := ctrl.focusedIdx.Peek()
				if oldIdx >= 0 && (oldIdx >= count || keys.mapKey(items[oldIdx]) != ctrl.focusedKey) {
					found := -1
					for i := range count {
						if keys.mapKey(items[i]) == ctrl.focusedKey {
							found = i
							break
						}
					}
					if found >= 0 {
						ctrl.roving.SetActive(found)
						ctrl.pendingFocusKey = ctrl.focusedKey
						ctrl.hasPendingFocusKey = true
					} else {
						ctrl.hasPendingFocusKey = false
						ctrl.pendingFocusKey = nil
					}
				}
			}

			syncActiveFromSel := func() {
				if active != nil {
					if first, ok := sel.First(); ok {
						ctrl.prevActive = first
						ctrl.hasActive = true
						active.Set(first)
					}
				}
				if o.Selection != nil && o.OnChange != nil {
					o.OnChange(sel.Items())
				}
			}

			focusAndScrollItem := func(targetIdx int) {
				if !virtualized {
					ctrl.roving.FocusItem(targetIdx)
					ctrl.roving.RefAt(targetIdx).ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
					return
				}
				if uniformVirt {
					scrollAxisIntoView(o.Scroll, targetIdx, itemExtent, vpExtent, horizontal)
					ctrl.roving.SetActive(targetIdx)
					if ref := ctrl.mountedRefs[targetIdx]; ref != nil && ref.Key() != 0 {
						ref.Focus()
					} else {
						ctrl.pendingFocusIdx = targetIdx
					}
					return
				}
				ctrl.roving.SetActive(targetIdx)
				if ref := ctrl.mountedRefs[targetIdx]; ref != nil && ref.Key() != 0 {
					ref.Focus()
					ref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
				} else {
					scrollAxisIntoView(o.Scroll, targetIdx, o.EstimatedItemHeight, vpExtent, horizontal)
					ctrl.pendingFocusIdx = targetIdx
				}
			}

			buildItem := func(ic *ui.Ctx, idx int) {
				if render == nil {
					return
				}
				item := items[idx]
				mk := keys.mapKey(item)
				buildItemInner := func(ic *ui.Ctx) {
					dis := isItemDisabled(idx)
					var selected bool
					if selMode != focus.SelectionNone {
						_ = sel.Version(ic)
						selected = sel.IsSelected(item)
					}
					focused := ctrl.focusedIdx.Get(ic) == idx
					lbl := itemLabelAt(idx)

					var itemStates input.AccessStates
					if dis {
						itemStates |= input.AccessDisabled
					} else {
						itemStates |= input.AccessFocusable
					}
					if selMode != focus.SelectionNone {
						itemStates |= input.AccessSelectable
					}
					if selected {
						itemStates |= input.AccessSelected | input.AccessChecked
					}

					var actions input.AccessActions
					if !dis {
						actions = input.ActionPress
					}

					commitPress := func() {
						if dis {
							return
						}
						if selMode == focus.SelectionMultiple {
							sel.Toggle(item)
						} else if selMode == focus.SelectionSingle {
							sel.Select(item)
						}
						syncActiveFromSel()
						if o.OnActivate != nil {
							o.OnActivate(item)
						}
					}

					var itemTestID string
					if o.ItemTestID != nil {
						itemTestID = o.ItemTestID(item)
					}

					itemRef := ui.Use[ui.Ref](ic)
					h := ui.Row(ic).Ref(itemRef)
					if uniformVirt {
						if horizontal {
							h = h.MinW(ui.Px(itemExtent)).MaxW(ui.Px(itemExtent)).Clip(ui.ClipRect)
						} else {
							h = h.MinH(ui.Px(itemExtent)).MaxH(ui.Px(itemExtent)).Clip(ui.ClipRect)
						}
					}
					if virtualized {
						trackMountedRef(ic, ctrl.mountedRefs, idx, itemRef)
						if ctrl.pendingFocusIdx == idx {
							ctrl.pendingFocusIdx = -1
							itemRef.Focus()
							if varVirt {
								itemRef.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
							}
						} else if ctrl.hasPendingFocusKey && ctrl.pendingFocusKey == mk {
							ctrl.hasPendingFocusKey = false
							ctrl.pendingFocusKey = nil
							ctrl.focusedRef = itemRef
							itemRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
						}
					} else {
						ctrl.roving.Register(idx, itemRef, dis)
					}

					h = h.
						Focusable().
						TabIndex(ctrl.roving.TabIndex(ic, idx)).
						Disabled(dis).
						Access(ui.Access{
							Role:     input.RoleListItem,
							Label:    lbl,
							TestID:   itemTestID,
							PosInSet: idx + 1,
							SetSize:  count,
							States:   itemStates,
							Actions:  actions,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if dis || kind != input.AccessPress {
									return false
								}
								focusAndScrollItem(idx)
								commitPress()
								return true
							},
						}).
						OnFocus(func(bool) {
							ctrl.pendingFocusIdx = -1
							ctrl.hasPendingFocusKey = false
							ctrl.pendingFocusKey = nil
							ctrl.focusedRef = itemRef
							ctrl.focusedKey = mk
							ctrl.hasFocusedKey = true
							ctrl.roving.SetActive(idx)
							ctrl.focusedIdx.Set(idx)
						}).
						OnBlur(func() {
							if ctrl.focusedRef == itemRef {
								ctrl.focusedRef = nil
								ctrl.hasFocusedKey = false
								ctrl.focusedKey = nil
							}
							if ctrl.focusedIdx.Peek() == idx {
								ctrl.focusedIdx.Set(-1)
							}
						}).
						Input(func() ui.Input {
							var downMods input.Modifiers
							return ui.Input{
								OnPointerDown: func(ev *ui.InputEvent) {
									downMods = ev.Mods
								},
								OnClick: func(ev *ui.InputEvent) {
									mods := ev.Mods | downMods
									downMods = 0
									ctrl.pendingFocusIdx = -1
									if dis {
										return
									}
									ctrl.roving.SetActive(idx)
									if selMode != focus.SelectionNone {
										if sel.HandleClick(items, item, mods, o.ItemDisabled) {
											syncActiveFromSel()
										}
									}
									if o.OnActivate != nil && (selMode == focus.SelectionNone || ev.Clicks >= 2) {
										o.OnActivate(item)
									}
								},
							}
						}()).
						OnKeyDown(func(ev *ui.InputEvent) {
							if o.Disabled {
								return
							}
							shift := ev.Mods&input.ModShift != 0
							cmd := ev.Mods&(input.ModCtrl|input.ModSuper) != 0

							if nxt, moved := ctrl.roving.HandleKey(ic, idx, ev); moved {
								focusAndScrollItem(nxt)
								if shift && selMode == focus.SelectionMultiple {
									sel.SelectFromAnchor(items, items[nxt], o.ItemDisabled)
									syncActiveFromSel()
								}
								return
							}

							switch ev.Key {
							case input.KeyA:
								if cmd && selMode == focus.SelectionMultiple {
									sel.SelectAll(items, o.ItemDisabled)
									syncActiveFromSel()
									ev.StopPropagation()
								}
							case input.KeySpace:
								if !dis && isPlainKey(ev, input.KeySpace) {
									if selMode == focus.SelectionMultiple {
										if shift {
											sel.SelectFromAnchor(items, item, o.ItemDisabled)
										} else {
											sel.Toggle(item)
										}
										syncActiveFromSel()
									} else if selMode == focus.SelectionSingle {
										sel.Select(item)
										syncActiveFromSel()
									}
									if o.OnActivate != nil && selMode != focus.SelectionMultiple {
										o.OnActivate(item)
									}
									ev.StopPropagation()
								}
							case input.KeyEnter:
								if !dis && ev.Mods&input.ModAlt == 0 && (selMode == focus.SelectionMultiple || !cmd) {
									if selMode == focus.SelectionMultiple {
										if shift {
											sel.SelectFromAnchor(items, item, o.ItemDisabled)
										} else if cmd {
											sel.Toggle(item)
										} else {
											sel.Select(item)
										}
										syncActiveFromSel()
									} else if selMode == focus.SelectionSingle {
										sel.Select(item)
										syncActiveFromSel()
									}
									if o.OnActivate != nil {
										o.OnActivate(item)
									}
									ev.StopPropagation()
								}
							default:
								if match, ok := ctrl.ta.MatchKey(ev, count, idx, itemLabelAt, isItemDisabled); ok {
									focusAndScrollItem(match)
									ev.StopPropagation()
								}
							}
						})

					if !dis {
						h = h.Cursor(input.CursorPointer)
					}

					render(ic, h, item, ListboxItemState{
						Selected: selected,
						Focused:  focused,
						Disabled: dis,
						Index:    idx,
						Count:    count,
					})
				}
				if uniformVirt {
					ui.Key(ic, mk, func() { buildItemInner(ic) })
				} else {
					buildItemInner(ic)
				}
			}

			if render == nil {
				return
			}
			if virtualized {
				var vpH ui.Node
				if horizontal {
					vpH = ui.Row(c).Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollHorizontal})
					if vpExtent > 0 {
						vpH = vpH.W(ui.Px(vpExtent))
					}
				} else {
					vpH = ui.Col(c).Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollVertical})
					if vpExtent > 0 {
						vpH = vpH.H(ui.Px(vpExtent))
					}
				}
				if uniformVirt {
					forOpts := ui.ForOpts{
						UniformExtent: itemExtent,
					}
					if o.Overscan > 0 {
						forOpts.Overscan = float32(o.Overscan) * itemExtent
					}
					vpH.Body(func() {
						ui.ForN(c, count, buildItem, forOpts)
					})
					// Clear any unconsumed focus-preservation token so an offscreen shift
					// cannot steal focus from an unrelated external control on later scroll.
					ctrl.hasPendingFocusKey = false
					ctrl.pendingFocusKey = nil
				} else {
					ctrl.varVirtGen++
					ctrl.varVirtBuf = appendVarVirtItems(ctrl.varVirtBuf, keys, items, ctrl.varVirtGen)
					forOpts := ui.ForOpts{
						EstimatedExtent: o.EstimatedItemHeight,
						Virtualize:      ui.ForVirtualizeAlways,
					}
					if o.Overscan > 0 {
						forOpts.Overscan = float32(o.Overscan) * o.EstimatedItemHeight
					}
					vpH.Body(func() {
						ui.For(c, ctrl.varVirtBuf, varVirtItemKey, func(ic *ui.Ctx, v varVirtItem) {
							buildItem(ic, v.idx)
						}, forOpts)
					})
				}
				return
			}
			ctrl.occKeyBuf = appendOccKeys(ctrl.occKeyBuf, keys, items)
			inner := ui.Col(c).Size(ui.Fill, ui.Hug)
			if orient == focus.Horizontal {
				inner = ui.Row(c).Size(ui.Hug, ui.Hug)
			}
			inner.Body(func() {
				for i := range count {
					idx := i
					ui.Key(c, ctrl.occKeyBuf[idx], func() {
						ui.Scope(c, func(ic *ui.Ctx) {
							buildItem(ic, idx)
						})
					})
				}
			})
		})
	})

	return root
}

// SelectOpts configures a headless dropdown Select trigger + listbox popup.
//
// ItemKey identifies items of non-comparable T; comparable T is compared by
// value when ItemKey is nil. MaxHeight caps the virtualized popup viewport
// height (the viewport shrinks to fit shorter lists). RenderPopup styles the
// popup panel; when nil the options render inside the bare RoleList container.
type SelectOpts[T any] struct {
	Placeholder         string
	Anchor              ui.AnchorOpts
	ZOrder              int32
	Scroll              *ui.ScrollState
	ItemHeight          float32
	EstimatedItemHeight float32
	MaxHeight           float32
	Overscan            int
	Disabled            bool
	ReadOnly            bool
	Invalid             bool
	ItemKey             func(T) string
	ItemDisabled        func(T) bool
	ItemLabel           func(T) string
	ItemTestID          func(T) string
	Label               string
	Description         string
	TestID              string
	DescribedBy         []*ui.Ref
	ErrorMessage        []*ui.Ref
	TypeaheadReset      time.Duration
	OnChange            func(T)
	OnDismiss           func(focus.DismissReason)
	RenderPopup         func(c *ui.Ctx, p SelectPopupParts)
}

// SelectTriggerParts passes the pre-wired RolePopUpButton trigger handle and
// the current value state to Select's renderTrigger callback.
type SelectTriggerParts[T any] struct {
	Handle      ui.Node
	Value       T
	HasValue    bool
	Label       string // resolved label of Value; empty when !HasValue
	Placeholder string
	Open        bool
	Disabled    bool
	ReadOnly    bool
	Invalid     bool
}

// SelectPopupParts passes the pre-wired popup list to SelectOpts.RenderPopup.
// List is the RoleList container (ref + accessibility already attached): style
// it and call List.Body(Options) to build the option rows inside it.
type SelectPopupParts struct {
	List    ui.Node
	Options func()
	Count   int
}

type selectController[T any] struct {
	comparable           bool
	open                 *ui.State[bool]
	fallbackVal          *ui.State[T]
	roving               *focus.RovingController
	ta                   focus.Typeahead
	focusedIdx           *ui.State[int]
	mountedRefs          map[int]*ui.Ref
	justDismissedOutside bool
	suppressNextClick    bool
	pendingFocus         int
	pendingFocusQuiet    bool
	pendingRevealIdx     int
	occKeyBuf            []itemOccKey
	varVirtBuf           []varVirtItem
	varVirtGen           uint64
}

// Select renders an accessible RolePopUpButton trigger paired with an anchored
// Listbox popup portal (optionally virtualized via ui.ForN when Scroll and
// ItemHeight are provided). Supports closed-trigger typeahead, Up/Down/Enter/Space
// opening, option selection, Escape dismissal, and trigger focus restoration.
func Select[T any](
	c *ui.Ctx,
	value *ui.State[T],
	items []T,
	renderTrigger func(c *ui.Ctx, p SelectTriggerParts[T]),
	renderOption func(c *ui.Ctx, h ui.Node, item T, st ListboxItemState),
	opts ...SelectOpts[T],
) ui.Node {
	var o SelectOpts[T]
	if len(opts) > 0 {
		o = opts[0]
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

	var trigH ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		ctrl := ui.Use(c, func(sc *selectController[T]) {
			var zero T
			sc.comparable = isComparable[T]()
			sc.open = ui.NewState(false)
			sc.fallbackVal = ui.NewState(zero)
			sc.roving = focus.NewRovingController(focus.RovingOpts{Orientation: focus.Vertical, Loop: true})
			sc.focusedIdx = ui.NewState(-1)
			sc.mountedRefs = make(map[int]*ui.Ref, 32)
			sc.pendingFocus = -1
			sc.pendingRevealIdx = -1
		})
		trigRef := ui.Use[ui.Ref](c)
		listRef := ui.Use[ui.Ref](c)
		if o.TypeaheadReset > 0 {
			ctrl.ta.ResetDelay = o.TypeaheadReset
		}

		valState := value
		if valState == nil {
			valState = ctrl.fallbackVal
		}
		curVal := valState.Get(c)
		isOpen := ctrl.open.Get(c)

		if !isOpen {
			ctrl.justDismissedOutside = false
		}

		count := len(items)
		keys := newItemKeys("Select", "SelectOpts.ItemKey", ctrl.comparable, o.ItemKey)
		curIdx := keys.indexOf(items, curVal)
		hasVal := curIdx >= 0
		curLabel := ""
		if hasVal {
			curLabel = resolveItemLabel(curVal, o.ItemLabel)
		}

		isItemDisabled := func(i int) bool {
			if i < 0 || i >= count {
				return true
			}
			return o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(items[i]))
		}
		itemLabelAt := func(i int) string {
			if i < 0 || i >= count {
				return ""
			}
			return resolveItemLabel(items[i], o.ItemLabel)
		}
		firstEnabled := func() int {
			for i := range count {
				if !isItemDisabled(i) {
					return i
				}
			}
			return -1
		}
		lastEnabled := func() int {
			for i := count - 1; i >= 0; i-- {
				if !isItemDisabled(i) {
					return i
				}
			}
			return -1
		}

		openPopup := func(preferLast, quiet bool) {
			if o.Disabled || o.ReadOnly || count == 0 {
				return
			}
			target := -1
			if curIdx >= 0 && !isItemDisabled(curIdx) {
				target = curIdx
			} else if preferLast {
				target = lastEnabled()
			} else {
				target = firstEnabled()
			}
			if target >= 0 {
				ctrl.pendingFocus = target
				ctrl.pendingFocusQuiet = quiet
				ctrl.roving.SetActive(target)
				if o.Scroll != nil && (o.ItemHeight > 0 || o.EstimatedItemHeight > 0) {
					ctrl.pendingRevealIdx = target
				}
			}
			ctrl.open.Set(true)
		}

		closePopup := func(restoreFocus, quiet bool, reason ...focus.DismissReason) {
			ctrl.pendingFocus = -1
			ctrl.pendingFocusQuiet = false
			ctrl.pendingRevealIdx = -1
			wasOpen := ctrl.open.Peek()
			if wasOpen {
				ctrl.open.Set(false)
			}
			if restoreFocus {
				if quiet {
					trigRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
				} else {
					trigRef.Focus()
				}
			}
			if wasOpen && len(reason) > 0 && o.OnDismiss != nil {
				o.OnDismiss(reason[0])
			}
		}

		commitIndex := func(idx int, quiet bool) {
			if o.Disabled || o.ReadOnly || isItemDisabled(idx) {
				return
			}
			next := items[idx]
			changed := !hasVal || !keys.eq(valState.Peek(), next)
			valState.Set(next)
			if changed && o.OnChange != nil {
				o.OnChange(next)
			}
			closePopup(true, quiet)
		}

		var trigStates input.AccessStates
		if o.Disabled {
			trigStates |= input.AccessDisabled
		} else {
			trigStates |= input.AccessFocusable
		}
		if o.ReadOnly {
			trigStates |= input.AccessReadOnly
		}
		if o.Invalid {
			trigStates |= input.AccessInvalid
		}
		if isOpen {
			trigStates |= input.AccessExpanded
		}

		var trigActions input.AccessActions
		if !o.Disabled && !o.ReadOnly {
			trigActions = input.ActionPress | input.ActionExpand | input.ActionCollapse
		}

		var trigErrMsg []*ui.Ref
		if o.Invalid {
			trigErrMsg = o.ErrorMessage
		}
		trigH = ui.Row(c).
			Ref(trigRef).
			Focusable().
			Disabled(o.Disabled).
			Access(ui.Access{
				Role:         input.RolePopUpButton,
				Label:        o.Label,
				Value:        curLabel,
				Placeholder:  o.Placeholder,
				Description:  o.Description,
				TestID:       o.TestID,
				States:       trigStates,
				Actions:      trigActions,
				HasPopup:     input.PopupListBox,
				DescribedBy:  o.DescribedBy,
				ErrorMessage: trigErrMsg,
				OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
					if o.Disabled || o.ReadOnly {
						return false
					}
					switch kind {
					case input.AccessPress:
						ctrl.suppressNextClick = false
						if ctrl.open.Peek() {
							closePopup(true, false)
						} else {
							openPopup(false, false)
						}
						return true
					case input.AccessExpand:
						ctrl.suppressNextClick = false
						openPopup(false, false)
						return true
					case input.AccessCollapse:
						ctrl.suppressNextClick = false
						closePopup(true, false)
						return true
					}
					return false
				},
			}).
			Input(ui.Input{
				OnPointerDown: func(ev *ui.InputEvent) {
					if ev.Button != 0 {
						return
					}
					if ctrl.justDismissedOutside {
						ctrl.suppressNextClick = true
						ctrl.justDismissedOutside = false
					} else {
						ctrl.suppressNextClick = false
					}
				},
				OnPointerCancel: func(*ui.InputEvent) {
					ctrl.suppressNextClick = false
				},
			}).
			OnClick(func(*ui.InputEvent) {
				if o.Disabled || o.ReadOnly {
					return
				}
				if ctrl.suppressNextClick {
					ctrl.suppressNextClick = false
					return
				}
				if ctrl.open.Peek() {
					closePopup(true, true)
				} else {
					openPopup(false, true)
				}
			}).
			OnKeyDown(func(ev *ui.InputEvent) {
				if o.Disabled || o.ReadOnly {
					return
				}
				switch ev.Key {
				case input.KeyDown:
					if !ctrl.open.Peek() {
						ctrl.suppressNextClick = false
						openPopup(false, false)
						ev.StopPropagation()
					}
				case input.KeyEnter, input.KeySpace:
					if !ctrl.open.Peek() && isPlainActivateKey(ev) {
						ctrl.suppressNextClick = false
						openPopup(false, false)
						ev.StopPropagation()
					}
				case input.KeyUp:
					if !ctrl.open.Peek() {
						ctrl.suppressNextClick = false
						openPopup(true, false)
						ev.StopPropagation()
					}
				case input.KeyEscape:
					if ctrl.open.Peek() {
						ctrl.suppressNextClick = false
						closePopup(true, false, focus.DismissEscape)
						ev.StopPropagation()
					}
				default:
					if !ctrl.open.Peek() {
						start := max(curIdx, 0)
						if match, ok := ctrl.ta.MatchKey(ev, count, start, itemLabelAt, isItemDisabled); ok {
							next := items[match]
							changed := !hasVal || !keys.eq(valState.Peek(), next)
							valState.Set(next)
							if changed && o.OnChange != nil {
								o.OnChange(next)
							}
							ev.StopPropagation()
						}
					}
				}
			})

		if !o.Disabled {
			trigH = trigH.Cursor(input.CursorPointer)
		}

		if renderTrigger != nil {
			renderTrigger(c, SelectTriggerParts[T]{
				Handle:      trigH,
				Value:       curVal,
				HasValue:    hasVal,
				Label:       curLabel,
				Placeholder: o.Placeholder,
				Open:        isOpen,
				Disabled:    o.Disabled,
				ReadOnly:    o.ReadOnly,
				Invalid:     o.Invalid,
			})
		}

		if !isOpen {
			return
		}

		trigH = trigH.AddControls(listRef)
		uniformVirt := o.Scroll != nil && o.ItemHeight > 0
		varVirt := o.Scroll != nil && o.ItemHeight <= 0 && o.EstimatedItemHeight > 0
		virtualized := uniformVirt || varVirt
		if ctrl.pendingFocus >= count {
			ctrl.pendingFocus = -1
			ctrl.pendingFocusQuiet = false
		}
		if ctrl.pendingRevealIdx >= count {
			ctrl.pendingRevealIdx = -1
		}
		if virtualized {
			ctrl.roving.BeginVirtual(count, isItemDisabled)
		} else {
			ctrl.roving.Begin(count)
			for i := range count {
				ctrl.roving.Register(i, nil, isItemDisabled(i))
			}
		}
		focusAndScrollOption := func(targetIdx int) {
			if !virtualized {
				ctrl.roving.FocusItem(targetIdx)
				ctrl.roving.RefAt(targetIdx).ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
				return
			}
			if uniformVirt {
				scrollRowIntoView(o.Scroll, targetIdx, o.ItemHeight, o.MaxHeight)
				ctrl.roving.SetActive(targetIdx)
				if ref := ctrl.mountedRefs[targetIdx]; ref != nil && ref.Key() != 0 {
					ref.Focus()
				} else {
					ctrl.pendingFocus = targetIdx
					ctrl.pendingFocusQuiet = false
				}
				return
			}
			ctrl.roving.SetActive(targetIdx)
			if ref := ctrl.mountedRefs[targetIdx]; ref != nil && ref.Key() != 0 {
				ref.Focus()
				ref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
			} else {
				scrollRowIntoView(o.Scroll, targetIdx, o.EstimatedItemHeight, o.MaxHeight)
				ctrl.pendingFocus = targetIdx
				ctrl.pendingFocusQuiet = false
			}
		}

		buildOption := func(oc *ui.Ctx, idx int) {
			if renderOption == nil {
				return
			}
			item := items[idx]
			mk := keys.mapKey(item)
			buildOptInner := func(oc *ui.Ctx) {
				dis := isItemDisabled(idx)
				selected := hasVal && keys.eq(item, curVal)
				focused := ctrl.focusedIdx.Get(oc) == idx
				lbl := itemLabelAt(idx)
				var itemTestID string
				if o.ItemTestID != nil {
					itemTestID = o.ItemTestID(item)
				}

				var optStates input.AccessStates
				if dis {
					optStates |= input.AccessDisabled
				} else {
					optStates |= input.AccessFocusable
				}
				optStates |= input.AccessSelectable
				if selected {
					optStates |= input.AccessSelected | input.AccessChecked
				}
				var optActions input.AccessActions
				if !dis {
					optActions = input.ActionPress
				}

				optRef := ui.Use[ui.Ref](oc)
				h := ui.Row(oc).Ref(optRef)
				if uniformVirt {
					h = h.MinH(ui.Px(o.ItemHeight)).MaxH(ui.Px(o.ItemHeight)).Clip(ui.ClipRect)
				}
				if virtualized {
					trackMountedRef(oc, ctrl.mountedRefs, idx, optRef)
				} else {
					ctrl.roving.Register(idx, optRef, dis)
				}
				if ctrl.pendingFocus == idx && !dis {
					ctrl.pendingFocus = -1
					quiet := ctrl.pendingFocusQuiet
					ctrl.pendingFocusQuiet = false
					if quiet {
						optRef.Focus(ui.FocusOpts{Quiet: true})
					} else {
						optRef.Focus()
					}
					if varVirt {
						optRef.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
					}
				}

				h = h.
					Focusable().
					TabIndex(ctrl.roving.TabIndex(oc, idx)).
					Disabled(dis).
					Access(ui.Access{
						Role:     input.RoleListItem,
						Label:    lbl,
						TestID:   itemTestID,
						PosInSet: idx + 1,
						SetSize:  count,
						States:   optStates,
						Actions:  optActions,
						OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
							if dis || kind != input.AccessPress {
								return false
							}
							commitIndex(idx, false)
							return true
						},
					}).
					OnFocus(func(bool) {
						ctrl.pendingFocus = -1
						ctrl.pendingFocusQuiet = false
						ctrl.roving.SetActive(idx)
						ctrl.focusedIdx.Set(idx)
					}).
					OnBlur(func() {
						if ctrl.focusedIdx.Peek() == idx {
							ctrl.focusedIdx.Set(-1)
						}
					}).
					OnClick(func(*ui.InputEvent) {
						ctrl.pendingFocus = -1
						ctrl.pendingFocusQuiet = false
						if !dis {
							commitIndex(idx, true)
						}
					}).
					OnKeyDown(func(ev *ui.InputEvent) {
						if o.Disabled || o.ReadOnly {
							return
						}
						if nxt, moved := ctrl.roving.HandleKey(oc, idx, ev); moved {
							focusAndScrollOption(nxt)
							return
						}
						switch ev.Key {
						case input.KeyEnter, input.KeySpace:
							if !dis && isPlainActivateKey(ev) {
								commitIndex(idx, false)
								ev.StopPropagation()
							}
						case input.KeyEscape:
							closePopup(true, false, focus.DismissEscape)
							ev.StopPropagation()
						default:
							if match, ok := ctrl.ta.MatchKey(ev, count, idx, itemLabelAt, isItemDisabled); ok {
								focusAndScrollOption(match)
								ev.StopPropagation()
							}
						}
					})

				if !dis {
					h = h.Cursor(input.CursorPointer)
				}

				renderOption(oc, h, item, ListboxItemState{
					Selected: selected,
					Focused:  focused,
					Disabled: dis,
					Index:    idx,
					Count:    count,
				})
			}
			if uniformVirt {
				ui.Key(oc, mk, func() { buildOptInner(oc) })
			} else {
				buildOptInner(oc)
			}
		}

		ui.Box(c).Portal(ui.PortalOpts{
			ZOrder:           o.ZOrder,
			AnchorRef:        trigRef,
			Anchor:           anchor,
			DismissOnOutside: true,
			DismissOnEscape:  true,
			OnDismiss: func(r ui.DismissReason) {
				if r == ui.DismissEscape {
					closePopup(false, false, focus.DismissEscape)
				} else {
					ctrl.justDismissedOutside = true
					closePopup(false, false, focus.DismissOutside)
				}
			},
		}).Body(func() {
			optCol := ui.Col(c).
				Ref(listRef).
				Access(ui.Access{
					Role:   input.RoleList,
					Label:  o.Label,
					States: input.AccessVertical,
				})
			buildOptions := func() {
				if renderOption == nil {
					return
				}
				if virtualized {
					vpH := ui.Col(c).Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollVertical})
					if o.MaxHeight > 0 {
						if uniformVirt {
							vpH = vpH.H(ui.Px(min(o.MaxHeight, float32(count)*o.ItemHeight)))
						} else {
							vpH = vpH.MaxH(ui.Px(o.MaxHeight))
						}
					}
					if ctrl.pendingRevealIdx >= 0 {
						target := ctrl.pendingRevealIdx
						vpH = vpH.OnLayout(func(bounds, _ geom.RectF) {
							if bounds.H > 0 && ctrl.pendingRevealIdx == target {
								ctrl.pendingRevealIdx = -1
								if uniformVirt {
									scrollRowIntoView(o.Scroll, target, o.ItemHeight, float32(bounds.H))
								} else if ref := ctrl.mountedRefs[target]; ref != nil && ref.Key() != 0 {
									ref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
								} else {
									scrollRowIntoView(o.Scroll, target, o.EstimatedItemHeight, float32(bounds.H))
								}
							}
						})
					}
					if uniformVirt {
						forOpts := ui.ForOpts{
							UniformExtent: o.ItemHeight,
						}
						if o.Overscan > 0 {
							forOpts.Overscan = float32(o.Overscan) * o.ItemHeight
						}
						vpH.Body(func() {
							ui.ForN(c, count, buildOption, forOpts)
						})
					} else {
						ctrl.varVirtGen++
						ctrl.varVirtBuf = appendVarVirtItems(ctrl.varVirtBuf, keys, items, ctrl.varVirtGen)
						forOpts := ui.ForOpts{
							EstimatedExtent: o.EstimatedItemHeight,
							Virtualize:      ui.ForVirtualizeAlways,
						}
						if o.Overscan > 0 {
							forOpts.Overscan = float32(o.Overscan) * o.EstimatedItemHeight
						}
						vpH.Body(func() {
							ui.For(c, ctrl.varVirtBuf, varVirtItemKey, func(oc *ui.Ctx, v varVirtItem) {
								buildOption(oc, v.idx)
							}, forOpts)
						})
					}
					return
				}
				ctrl.occKeyBuf = appendOccKeys(ctrl.occKeyBuf, keys, items)
				for i := range count {
					idx := i
					ui.Key(c, ctrl.occKeyBuf[idx], func() {
						ui.Scope(c, func(oc *ui.Ctx) {
							buildOption(oc, idx)
						})
					})
				}
			}
			if o.RenderPopup != nil {
				o.RenderPopup(c, SelectPopupParts{List: optCol, Options: buildOptions, Count: count})
			} else {
				optCol.Body(buildOptions)
			}
		})
	})

	return trigH
}
