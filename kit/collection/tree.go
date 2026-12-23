package collection

import (
	"fmt"
	"reflect"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// TreeNodeState describes the live hierarchy and interaction state of a visible
// node passed to TreeView's renderNode callback.
type TreeNodeState struct {
	Level       int // 1-based ARIA level
	PosInSet    int // 1-based position within sibling set
	SetSize     int // number of siblings at this level
	Expandable  bool
	Expanded    bool
	Selected    bool
	Focused     bool
	Disabled    bool
	HasChildren bool
}

// TreeState holds reactive expansion, selection, roving focus, and typeahead
// state for a TreeView. Expansion is only reachable through its methods.
//
// Comparable T is keyed by value. Non-comparable T must install a key with
// SetItemKey (or TreeOpts.ItemKey, which TreeView installs on first build)
// before expanding or selecting items.
type TreeState[T any] struct {
	keyFn      func(T) string
	comparable bool
	expanded   map[any]T
	selection  *focus.SelectionModel[T]
	roving     *focus.RovingController
	typeahead  focus.Typeahead
	ver        *ui.State[uint64]

	reveal    T
	hasReveal bool
}

// NewTreeState constructs a reactive TreeState with the given selection mode
// and optional initially expanded items. T is keyed by value; for
// non-comparable T use NewKeyedTreeState or call SetItemKey before the first
// expansion or selection.
func NewTreeState[T any](mode focus.SelectionMode, initialExpanded ...T) *TreeState[T] {
	return NewKeyedTreeState(mode, nil, initialExpanded...)
}

func initKeyedTreeState[T any](s *TreeState[T], mode focus.SelectionMode, key func(T) string, initialExpanded ...T) {
	s.keyFn = key
	s.init(mode)
	for _, item := range initialExpanded {
		s.expanded[s.mapKey(item)] = item
	}
}

// NewKeyedTreeState constructs a reactive TreeState whose items are identified
// by key(item) instead of by value, seeded with optional initially expanded
// items. A nil key keys comparable T by value.
func NewKeyedTreeState[T any](mode focus.SelectionMode, key func(T) string, initialExpanded ...T) *TreeState[T] {
	s := &TreeState[T]{}
	initKeyedTreeState(s, mode, key, initialExpanded...)
	return s
}

// UseTreeState pins a TreeState created with NewTreeState to the active ui.Scope.
func UseTreeState[T any](c *ui.Ctx, mode focus.SelectionMode, initialExpanded ...T) *TreeState[T] {
	return ui.Use(c, func(s *TreeState[T]) { initKeyedTreeState(s, mode, nil, initialExpanded...) })
}

// UseKeyedTreeState pins a TreeState created with NewKeyedTreeState to the active ui.Scope.
func UseKeyedTreeState[T any](c *ui.Ctx, mode focus.SelectionMode, key func(T) string, initialExpanded ...T) *TreeState[T] {
	return ui.Use(c, func(s *TreeState[T]) { initKeyedTreeState(s, mode, key, initialExpanded...) })
}

// init lazily completes a zero-value TreeState; comparability of T is decided
// here exactly once.
func (s *TreeState[T]) init(mode focus.SelectionMode) {
	if s.ver == nil {
		s.ver = ui.NewState(uint64(0))
		s.comparable = isComparable[T]()
	}
	if s.expanded == nil {
		s.expanded = make(map[any]T)
	}
	if s.selection == nil {
		s.selection = focus.NewKeyedSelectionModel(mode, s.keyFn)
	}
	if s.roving == nil {
		s.roving = focus.NewRovingController(focus.RovingOpts{Orientation: focus.Vertical})
	}
}

// SetItemKey installs the stable key function identifying items of T for both
// expansion and selection. Calling it again with an equivalent function is cheap.
func (s *TreeState[T]) SetItemKey(key func(T) string) {
	if s == nil {
		return
	}
	s.init(focus.SelectionSingle)
	rekey := (s.keyFn == nil) != (key == nil)
	s.keyFn = key
	s.selection.SetKey(key)
	if rekey && len(s.expanded) > 0 {
		old := s.expanded
		s.expanded = make(map[any]T, len(old))
		for _, item := range old {
			s.expanded[s.mapKey(item)] = item
		}
	}
}

// Selection returns the tree's selection model.
func (s *TreeState[T]) Selection() *focus.SelectionModel[T] {
	if s == nil {
		return nil
	}
	return s.selection
}

func (s *TreeState[T]) checkKeyable() {
	if s.keyFn == nil && !s.comparable {
		panic(fmt.Sprintf("collection.TreeState[%v]: item type is not comparable; use NewKeyedTreeState, set TreeOpts.ItemKey, or call SetItemKey", reflect.TypeFor[T]()))
	}
}

func (s *TreeState[T]) mapKey(item T) any {
	if s.keyFn != nil {
		return s.keyFn(item)
	}
	s.checkKeyable()
	return item
}

func (s *TreeState[T]) bump() {
	if s != nil && s.ver != nil {
		s.ver.Set(s.ver.Peek() + 1)
	}
}

// Reveal asks the next TreeView build to scroll item into view (virtualized trees
// adjust the ScrollState offset; plain trees reveal the row through its scroll
// ancestors). Ancestors of item must already be expanded. The request stays pending
// until item is part of the visible projection and, for virtualized trees without a
// fixed ViewportHeight, until the viewport has been measured. It schedules a rebuild.
func (s *TreeState[T]) Reveal(item T) {
	if s == nil {
		return
	}
	s.reveal, s.hasReveal = item, true
	s.bump()
}

// Version subscribes the current ui.Scope to tree expansion changes.
func (s *TreeState[T]) Version(c *ui.Ctx) uint64 {
	if s == nil || s.ver == nil {
		return 0
	}
	if c == nil {
		return s.ver.Peek()
	}
	return s.ver.Get(c)
}

// IsExpanded reports whether item is currently expanded. It never allocates.
func (s *TreeState[T]) IsExpanded(item T) bool {
	if s == nil || len(s.expanded) == 0 {
		return false
	}
	if s.keyFn != nil {
		_, ok := s.expanded[s.keyFn(item)]
		return ok
	}
	s.checkKeyable()
	_, ok := s.expanded[any(item)]
	return ok
}

// ExpandedItems returns a snapshot of the expanded items in unspecified order.
func (s *TreeState[T]) ExpandedItems() []T {
	if s == nil || len(s.expanded) == 0 {
		return nil
	}
	out := make([]T, 0, len(s.expanded))
	for _, item := range s.expanded {
		out = append(out, item)
	}
	return out
}

// Expand marks item expanded if not already expanded.
func (s *TreeState[T]) Expand(item T) bool {
	if s == nil || s.IsExpanded(item) {
		return false
	}
	s.init(focus.SelectionSingle)
	s.expanded[s.mapKey(item)] = item
	s.bump()
	return true
}

// Collapse marks item collapsed if currently expanded.
func (s *TreeState[T]) Collapse(item T) bool {
	if s == nil || !s.IsExpanded(item) {
		return false
	}
	delete(s.expanded, s.mapKey(item))
	s.bump()
	return true
}

// Toggle flips the expanded state of item and returns the new state.
func (s *TreeState[T]) Toggle(item T) bool {
	if s == nil {
		return false
	}
	if s.IsExpanded(item) {
		s.Collapse(item)
		return false
	}
	s.Expand(item)
	return true
}

// ExpandAll recursively expands all nodes reachable from roots via getChildren.
func (s *TreeState[T]) ExpandAll(roots []T, getChildren func(T) []T) {
	if s == nil || getChildren == nil {
		return
	}
	s.init(focus.SelectionSingle)
	seen := make(map[any]struct{})
	changed := false
	var walk func(items []T)
	walk = func(items []T) {
		for _, it := range items {
			k := s.mapKey(it)
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			kids := getChildren(it)
			if len(kids) > 0 {
				if _, ok := s.expanded[k]; !ok {
					s.expanded[k] = it
					changed = true
				}
				walk(kids)
			}
		}
	}
	walk(roots)
	if changed {
		s.bump()
	}
}

// CollapseAll collapses all expanded nodes.
func (s *TreeState[T]) CollapseAll() {
	if s == nil || len(s.expanded) == 0 {
		return
	}
	clear(s.expanded)
	s.bump()
}

// TreeOpts configures a headless WAI-ARIA TreeView with optional pull-based
// ui.ForN virtualization when Scroll and RowHeight are provided.
//
// ItemKey identifies items of non-comparable T and is installed on the
// TreeState (expansion + selection); comparable T is keyed by value when nil.
// ViewportHeight fixes the virtualized viewport height in DIPs.
type TreeOpts[T any] struct {
	ItemKey            func(T) string
	GetChildren        func(T) []T
	IsExpandable       func(T) bool
	ItemLabel          func(T) string
	ItemDisabled       func(T) bool
	ItemTestID         func(T) string
	Scroll             *ui.ScrollState
	RowHeight          float32
	EstimatedRowHeight float32
	ViewportHeight     float32
	Overscan           int
	Disabled           bool
	SelectionMode      focus.SelectionMode
	Loop               bool
	TypeaheadReset     time.Duration
	Label              string
	Description        string
	TestID             string
	OnActivate         func(T)
	OnChange           func([]T)
	OnExpandChange     func(T, bool)
}

type treeVarVirtItem struct {
	idx int
	id  uint64
	gen uint64
}

func treeVarVirtKey(v treeVarVirtItem) uint64 {
	return v.id
}

type flatTreeNode[T any] struct {
	item       T
	id         uint64
	parentFlat int
	level      int
	posInSet   int
	setSize    int
	expandable bool
	expanded   bool
	disabled   bool
	hasKids    bool
}

var treeSyncKey = ui.NewEnvKey[uint64](0)

type treeController[T any] struct {
	comparable       bool
	fallbackState    *TreeState[T]
	focusedRef       *ui.State[*ui.Ref]
	focusedID        uint64
	focusedFlatIdx   int
	flatBuf          []flatTreeNode[T]
	orderedBuf       []T
	varVirtBuf       []treeVarVirtItem
	mountedRefs      map[int]*ui.Ref
	pendingFocusIdx  int
	pendingFocusID   uint64
	pendingRevealIdx int
	revealGen        uint64
	rowGen           uint64

	// ids interns item identities to stable uint64 row keys so ui.Key takes its
	// integer fast path for any T; seen dedupes items within one projection.
	ids    map[any]uint64
	nextID uint64
	seen   map[uint64]struct{}
}

// visit returns item's stable row id and whether it is the first visit in the
// current projection. Lookups of known items never allocate.
func (t *treeController[T]) visit(keys itemKeys[T], item T) (uint64, bool) {
	var id uint64
	var ok bool
	if keys.key != nil {
		k := keys.key(item)
		if id, ok = t.ids[k]; !ok {
			t.nextID++
			id = t.nextID
			t.ids[k] = id
		}
	} else {
		if id, ok = t.ids[any(item)]; !ok {
			t.nextID++
			id = t.nextID
			t.ids[any(item)] = id
		}
	}
	if _, dup := t.seen[id]; dup {
		return id, false
	}
	t.seen[id] = struct{}{}
	return id, true
}

// pruneIDs drops interned ids of items absent from the current projection once
// they dominate the table, keeping memory bounded by the visible tree.
func (t *treeController[T]) pruneIDs() {
	if len(t.ids) <= 2*len(t.seen)+256 {
		return
	}
	for k, id := range t.ids {
		if _, live := t.seen[id]; !live {
			delete(t.ids, k)
		}
	}
}

func flattenVisibleTree[T any](
	roots []T,
	st *TreeState[T],
	o TreeOpts[T],
	keys itemKeys[T],
	ctrl *treeController[T],
) []flatTreeNode[T] {
	dst := ctrl.flatBuf[:0]
	clear(ctrl.seen)
	var walk func(nodes []T, parentFlat int, level int)
	walk = func(nodes []T, parentFlat int, level int) {
		if level > 256 || len(nodes) == 0 {
			return
		}
		setSize := len(nodes)
		for i, item := range nodes {
			id, fresh := ctrl.visit(keys, item)
			if !fresh {
				continue
			}
			var kids []T
			if o.GetChildren != nil {
				kids = o.GetChildren(item)
			}
			hasKids := len(kids) > 0
			expandable := hasKids || (o.IsExpandable != nil && o.IsExpandable(item))
			expanded := expandable && st.IsExpanded(item)
			dis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(item))
			myIdx := len(dst)
			dst = append(dst, flatTreeNode[T]{
				item:       item,
				id:         id,
				parentFlat: parentFlat,
				level:      level,
				posInSet:   i + 1,
				setSize:    setSize,
				expandable: expandable,
				expanded:   expanded,
				disabled:   dis,
				hasKids:    hasKids,
			})
			if expanded && hasKids {
				walk(kids, myIdx, level+1)
			}
		}
	}
	walk(roots, -1, 1)
	ctrl.pruneIDs()
	return dst
}

// TreeView renders a headless WAI-ARIA TreeView with flattened visible-node
// projection, roving focus, typeahead search, full keyboard navigation
// (ArrowUp/Down/Left/Right, Home/End, PageUp/PageDown, *, Enter/Space), and
// pull-based ui.ForN virtualization when Scroll and RowHeight are provided.
func TreeView[T any](
	c *ui.Ctx,
	roots []T,
	state *TreeState[T],
	renderNode func(c *ui.Ctx, h ui.Node, item T, st TreeNodeState),
	opts ...TreeOpts[T],
) ui.Node {
	var o TreeOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}

	uniformVirt := o.Scroll != nil && o.RowHeight > 0
	varVirt := o.Scroll != nil && o.RowHeight <= 0 && o.EstimatedRowHeight > 0
	virtualized := uniformVirt || varVirt
	selMode := o.SelectionMode
	if state != nil && state.selection != nil {
		selMode = state.selection.Mode()
	}
	treeStates := input.AccessVertical
	if selMode == focus.SelectionMultiple {
		treeStates |= input.AccessMultiselectable
	}
	if o.Disabled {
		treeStates |= input.AccessDisabled
	}

	root := ui.Col(c).
		Disabled(o.Disabled).
		Access(ui.Access{
			Role:        input.RoleTree,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			States:      treeStates,
		})

	if !virtualized && o.Scroll != nil {
		root = root.Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollVertical})
	}

	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			ctrl := ui.Use(c, func(tc *treeController[T]) {
				tc.comparable = isComparable[T]()
				tc.focusedRef = ui.NewState[*ui.Ref](nil)
				tc.focusedFlatIdx = -1
				tc.mountedRefs = make(map[int]*ui.Ref, 32)
				tc.pendingFocusIdx = -1
				tc.pendingRevealIdx = -1
				tc.ids = make(map[any]uint64, 64)
				tc.seen = make(map[uint64]struct{}, 64)
			})

			st := state
			if st == nil {
				if ctrl.fallbackState == nil {
					ctrl.fallbackState = NewTreeState[T](o.SelectionMode)
				}
				st = ctrl.fallbackState
			}
			st.init(o.SelectionMode)
			if o.ItemKey != nil {
				st.SetItemKey(o.ItemKey)
			}
			keys := newItemKeys("TreeView", "TreeOpts.ItemKey", ctrl.comparable, st.keyFn)
			if o.TypeaheadReset > 0 {
				st.typeahead.ResetDelay = o.TypeaheadReset
			}

			rovingOpts := focus.RovingOpts{
				Orientation: focus.Vertical,
				Loop:        o.Loop,
			}
			st.roving.SetOpts(rovingOpts)

			_ = st.Version(c)

			sel := st.selection
			selMode = sel.Mode()

			oldFlatLen := len(ctrl.flatBuf)
			flat := flattenVisibleTree(roots, st, o, keys, ctrl)
			if len(flat) < oldFlatLen {
				clear(ctrl.flatBuf[len(flat):oldFlatLen])
			}
			ctrl.flatBuf = flat
			count := len(flat)

			oldOrdLen := len(ctrl.orderedBuf)
			ordered := ctrl.orderedBuf[:0]
			for i := range flat {
				ordered = append(ordered, flat[i].item)
			}
			if len(ordered) < oldOrdLen {
				clear(ctrl.orderedBuf[len(ordered):oldOrdLen])
			}
			ctrl.orderedBuf = ordered

			if ctrl.pendingFocusIdx >= count {
				ctrl.pendingFocusIdx = -1
			}
			if uniformVirt && ctrl.focusedID != 0 {
				if curFoc := ctrl.focusedRef.Peek(); curFoc != nil && curFoc.IsFocused(nil) {
					if ctrl.focusedFlatIdx < 0 || ctrl.focusedFlatIdx >= count || flat[ctrl.focusedFlatIdx].id != ctrl.focusedID {
						found := -1
						for i := range flat {
							if flat[i].id == ctrl.focusedID {
								found = i
								break
							}
						}
						if found >= 0 {
							st.roving.SetActive(found)
							ctrl.pendingFocusID = ctrl.focusedID
						} else {
							ctrl.pendingFocusID = 0
						}
					}
				}
			}

			revealIdx := -1
			if st.hasReveal {
				for i := range flat {
					if keys.eq(flat[i].item, st.reveal) {
						revealIdx = i
						break
					}
				}
				if revealIdx >= 0 {
					st.hasReveal = false
					if virtualized {
						_, vpH := o.Scroll.ViewportSize()
						_, contH := o.Scroll.ContentSize()
						if uniformVirt && (o.ViewportHeight > 0 || vpH > 0) && contH >= float32(count)*o.RowHeight {
							scrollRowIntoView(o.Scroll, revealIdx, o.RowHeight, o.ViewportHeight)
							ctrl.pendingRevealIdx = -1
						} else {
							ctrl.pendingRevealIdx = revealIdx
							ctrl.revealGen++
						}
						revealIdx = -1
					}
				}
			}

			labelAt := func(i int) string {
				if i < 0 || i >= count {
					return ""
				}
				return resolveItemLabel(flat[i].item, o.ItemLabel)
			}
			disabledAt := func(i int) bool {
				if i < 0 || i >= count {
					return true
				}
				return flat[i].disabled
			}
			if virtualized {
				st.roving.BeginVirtual(count, disabledAt)
			} else {
				st.roving.Begin(count)
				for i := range count {
					st.roving.Register(i, nil, flat[i].disabled)
				}
			}
			notifySelection := func() {
				if o.OnChange != nil {
					o.OnChange(sel.Items())
				}
			}

			focusAndScrollNode := func(targetIdx int) {
				if !virtualized {
					st.roving.FocusItem(targetIdx)
					st.roving.RefAt(targetIdx).ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
					return
				}
				if uniformVirt {
					scrollRowIntoView(o.Scroll, targetIdx, o.RowHeight, o.ViewportHeight)
					st.roving.SetActive(targetIdx)
					if ref := ctrl.mountedRefs[targetIdx]; ref != nil && ref.Key() != 0 {
						ref.Focus()
					} else {
						ctrl.pendingFocusIdx = targetIdx
					}
					return
				}
				st.roving.SetActive(targetIdx)
				if ref := ctrl.mountedRefs[targetIdx]; ref != nil && ref.Key() != 0 {
					ref.Focus()
					ref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
				} else {
					scrollRowIntoView(o.Scroll, targetIdx, o.EstimatedRowHeight, o.ViewportHeight)
					ctrl.pendingFocusIdx = targetIdx
				}
			}

			buildTreeRow := func(tc *ui.Ctx, idx int) {
				if renderNode == nil {
					return
				}
				if virtualized {
					_ = treeSyncKey.Get(tc)
				}
				nd := flat[idx]
				lbl := labelAt(idx)
				var itemTestID string
				if o.ItemTestID != nil {
					itemTestID = o.ItemTestID(nd.item)
				}

				baseStates := input.AccessStates(0)
				if nd.disabled {
					baseStates |= input.AccessDisabled
				} else {
					baseStates |= input.AccessFocusable
				}
				if selMode != focus.SelectionNone && !nd.disabled {
					baseStates |= input.AccessSelectable
				}
				if nd.expandable {
					baseStates |= input.AccessExpandable
					if nd.expanded {
						baseStates |= input.AccessExpanded
					}
				}

				var actions input.AccessActions
				if !nd.disabled {
					actions = input.ActionPress
					if nd.expandable {
						actions |= input.ActionExpand | input.ActionCollapse
					}
				}

				setExpanded := func(want bool) {
					if nd.disabled || !nd.expandable {
						return
					}
					var changed bool
					if want {
						changed = st.Expand(nd.item)
					} else {
						changed = st.Collapse(nd.item)
					}
					if changed && o.OnExpandChange != nil {
						o.OnExpandChange(nd.item, want)
					}
				}

				ui.Key(tc, nd.id, func() {
					buildRowScope := func(tc *ui.Ctx) {
						var selected bool
						if selMode != focus.SelectionNone {
							_ = sel.Version(tc)
							selected = sel.IsSelected(nd.item)
						}
						states := baseStates
						if selected {
							states |= input.AccessSelected | input.AccessChecked
						}
						itemRef := ui.Use[ui.Ref](tc)
						h := ui.Row(tc).Ref(itemRef)
						if uniformVirt {
							h = h.MinH(ui.Px(o.RowHeight)).MaxH(ui.Px(o.RowHeight)).Clip(ui.ClipRect)
						}
						if virtualized {
							trackMountedRef(tc, ctrl.mountedRefs, idx, itemRef)
							if ctrl.pendingFocusIdx == idx {
								ctrl.pendingFocusIdx = -1
								ctrl.pendingFocusID = 0
								itemRef.Focus()
								if varVirt {
									itemRef.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
								}
							} else if ctrl.pendingFocusID != 0 && ctrl.pendingFocusID == nd.id {
								ctrl.pendingFocusID = 0
								ctrl.focusedFlatIdx = idx
								itemRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
							}
						} else {
							st.roving.Register(idx, itemRef, nd.disabled)
						}
						focusedRef := ctrl.focusedRef.Get(tc)
						focused := focusedRef != nil && focusedRef == itemRef
						h = h.
							Focusable().
							TabIndex(st.roving.TabIndex(tc, idx)).
							Disabled(nd.disabled).
							Access(ui.Access{
								Role:     input.RoleTreeItem,
								Label:    lbl,
								TestID:   itemTestID,
								Level:    nd.level,
								PosInSet: nd.posInSet,
								SetSize:  nd.setSize,
								States:   states,
								Actions:  actions,
								OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
									if nd.disabled {
										return false
									}
									switch kind {
									case input.AccessPress:
										focusAndScrollNode(idx)
										if selMode != focus.SelectionNone {
											sel.Select(nd.item)
											notifySelection()
										}
										if o.OnActivate != nil {
											o.OnActivate(nd.item)
										}
										return true
									case input.AccessExpand:
										if nd.expandable {
											setExpanded(true)
											return true
										}
									case input.AccessCollapse:
										if nd.expandable {
											setExpanded(false)
											return true
										}
									}
									return false
								},
							}).
							OnFocus(func(bool) {
								ctrl.pendingFocusIdx = -1
								ctrl.pendingFocusID = 0
								ctrl.focusedID = nd.id
								ctrl.focusedFlatIdx = idx
								st.roving.SetActive(idx)
								ctrl.focusedRef.Set(itemRef)
							}).
							OnBlur(func() {
								if ctrl.focusedRef.Peek() == itemRef {
									ctrl.focusedRef.Set(nil)
									if ctrl.pendingFocusID != nd.id {
										ctrl.focusedID = 0
										ctrl.focusedFlatIdx = -1
									}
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
										ctrl.pendingFocusID = 0
										if nd.disabled {
											return
										}
										st.roving.SetActive(idx)
										if selMode != focus.SelectionNone {
											if sel.HandleClick(ordered, nd.item, mods, o.ItemDisabled) {
												notifySelection()
											}
										}
										if ev.Clicks >= 2 {
											if o.OnActivate != nil {
												o.OnActivate(nd.item)
											} else if nd.expandable {
												setExpanded(!nd.expanded)
											}
										}
									},
								}
							}()).
							OnKeyDown(func(ev *ui.InputEvent) {
								if nd.disabled {
									return
								}
								shift := ev.Mods&input.ModShift != 0
								cmd := ev.Mods&(input.ModCtrl|input.ModSuper) != 0

								// '*' expands all expandable siblings at the same level.
								if ev.Text == "*" || (ev.Key == input.Key8 && shift) {
									for si := range flat {
										sib := flat[si]
										if sib.parentFlat == nd.parentFlat && sib.expandable && !sib.disabled {
											if st.Expand(sib.item) && o.OnExpandChange != nil {
												o.OnExpandChange(sib.item, true)
											}
										}
									}
									ev.StopPropagation()
									return
								}

								switch ev.Key {
								case input.KeyRight:
									if nd.expandable && !nd.expanded {
										setExpanded(true)
									} else if nd.expandable && nd.expanded {
										// Move focus to first enabled direct child.
										for ci := idx + 1; ci < count; ci++ {
											if flat[ci].parentFlat == idx && !flat[ci].disabled {
												focusAndScrollNode(ci)
												break
											}
											if flat[ci].level <= nd.level {
												break
											}
										}
									}
									ev.StopPropagation()
									return

								case input.KeyLeft:
									if nd.expandable && nd.expanded {
										setExpanded(false)
									} else if nd.parentFlat >= 0 && !flat[nd.parentFlat].disabled {
										focusAndScrollNode(nd.parentFlat)
									}
									ev.StopPropagation()
									return
								}

								if nxt, moved := st.roving.HandleKey(tc, idx, ev); moved {
									focusAndScrollNode(nxt)
									if shift && selMode == focus.SelectionMultiple {
										sel.SelectFromAnchor(ordered, flat[nxt].item, o.ItemDisabled)
										notifySelection()
									}
									return
								}

								switch ev.Key {
								case input.KeyA:
									if cmd && selMode == focus.SelectionMultiple {
										sel.SelectAll(ordered, o.ItemDisabled)
										notifySelection()
										ev.StopPropagation()
									}
								case input.KeySpace:
									if !isPlainKey(ev, input.KeySpace) {
										return
									}
									if selMode == focus.SelectionMultiple {
										if shift {
											sel.SelectFromAnchor(ordered, nd.item, o.ItemDisabled)
										} else {
											sel.Toggle(nd.item)
										}
										notifySelection()
									} else if selMode == focus.SelectionSingle {
										sel.Select(nd.item)
										notifySelection()
									}
									if o.OnActivate != nil && selMode != focus.SelectionMultiple {
										o.OnActivate(nd.item)
									}
									ev.StopPropagation()
								case input.KeyEnter:
									if ev.Mods&input.ModAlt != 0 || (selMode != focus.SelectionMultiple && cmd) {
										return
									}
									if selMode == focus.SelectionMultiple {
										if shift {
											sel.SelectFromAnchor(ordered, nd.item, o.ItemDisabled)
										} else if cmd {
											sel.Toggle(nd.item)
										} else {
											sel.Select(nd.item)
										}
										notifySelection()
									} else if selMode == focus.SelectionSingle {
										sel.Select(nd.item)
										notifySelection()
									}
									if o.OnActivate != nil {
										o.OnActivate(nd.item)
									}
									ev.StopPropagation()
								default:
									if match, ok := st.typeahead.MatchKey(ev, count, idx, labelAt, disabledAt); ok {
										focusAndScrollNode(match)
										ev.StopPropagation()
									}
								}
							})

						if !nd.disabled {
							h = h.Cursor(input.CursorPointer)
						}

						renderNode(tc, h, nd.item, TreeNodeState{
							Level:       nd.level,
							PosInSet:    nd.posInSet,
							SetSize:     nd.setSize,
							Expandable:  nd.expandable,
							Expanded:    nd.expanded,
							Selected:    selected,
							Focused:     focused,
							Disabled:    nd.disabled,
							HasChildren: nd.hasKids,
						})
					}
					if virtualized {
						buildRowScope(tc)
					} else {
						ui.Scope(tc, buildRowScope)
					}
				})
			}

			if renderNode == nil {
				return
			}
			if virtualized {
				ctrl.rowGen++
				ui.Provide(c, treeSyncKey, ctrl.rowGen, func() {
					vpH := ui.Col(c).Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollVertical})
					if o.ViewportHeight > 0 {
						vpH = vpH.H(ui.Px(o.ViewportHeight))
					}
					if ctrl.pendingRevealIdx >= 0 {
						target := ctrl.pendingRevealIdx
						revGen := ctrl.revealGen
						ui.Key(c, revGen, func() {
							ui.Box(c).Absolute().Size(ui.Px(0), ui.Px(0)).OnLayout(func(geom.RectF, geom.RectF) {
								if ctrl.pendingRevealIdx != target || ctrl.revealGen != revGen {
									return
								}
								_, liveVPH := o.Scroll.ViewportSize()
								vpH := o.ViewportHeight
								if vpH <= 0 {
									vpH = liveVPH
								}
								if vpH <= 0 {
									return
								}
								ctrl.pendingRevealIdx = -1
								if uniformVirt {
									scrollRowIntoView(o.Scroll, target, o.RowHeight, vpH)
								} else if ref := ctrl.mountedRefs[target]; ref != nil && ref.Key() != 0 {
									ref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
								} else {
									scrollRowIntoView(o.Scroll, target, o.EstimatedRowHeight, vpH)
								}
							})
						})
					}
					if uniformVirt {
						forOpts := ui.ForOpts{
							UniformExtent: o.RowHeight,
						}
						if o.Overscan > 0 {
							forOpts.Overscan = float32(o.Overscan) * o.RowHeight
						}
						vpH.Body(func() {
							ui.ForN(c, count, buildTreeRow, forOpts)
						})
						// Clear any unconsumed focus-preservation token so an offscreen shift
						// cannot steal focus from an unrelated external control on later scroll.
						ctrl.pendingFocusID = 0
					} else {
						oldVarLen := len(ctrl.varVirtBuf)
						ctrl.varVirtBuf = ctrl.varVirtBuf[:0]
						for i := range flat {
							ctrl.varVirtBuf = append(ctrl.varVirtBuf, treeVarVirtItem{
								idx: i,
								id:  flat[i].id,
								gen: ctrl.rowGen,
							})
						}
						if len(ctrl.varVirtBuf) < oldVarLen {
							clear(ctrl.varVirtBuf[len(ctrl.varVirtBuf):oldVarLen])
						}
						forOpts := ui.ForOpts{
							EstimatedExtent: o.EstimatedRowHeight,
							Virtualize:      ui.ForVirtualizeAlways,
						}
						if o.Overscan > 0 {
							forOpts.Overscan = float32(o.Overscan) * o.EstimatedRowHeight
						}
						vpH.Body(func() {
							ui.For(c, ctrl.varVirtBuf, treeVarVirtKey, func(tc *ui.Ctx, v treeVarVirtItem) {
								buildTreeRow(tc, v.idx)
							}, forOpts)
						})
					}
				})
				return
			}
			ui.Col(c).Size(ui.Fill, ui.Hug).Body(func() {
				for i := range flat {
					buildTreeRow(c, i)
				}
			})
			if revealIdx >= 0 {
				st.roving.RefAt(revealIdx).ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
			}
		})
	})

	return root
}
