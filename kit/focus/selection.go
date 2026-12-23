package focus

import (
	"fmt"
	"reflect"
	"slices"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// SelectionMode configures how SelectionModel responds to selection mutations.
type SelectionMode uint8

const (
	SelectionSingle SelectionMode = iota
	SelectionMultiple
	SelectionNone
)

// SelectionModel manages reactive single- or multi-item selection with range
// anchor tracking for listboxes, tables, virtual lists, checkbox groups, and trees.
//
// Items are identified by key. Comparable T is keyed by value with no extra
// setup. Non-comparable T (structs holding slices, maps, or funcs) must supply a
// stable string key via NewKeyedSelectionModel or SetKey; using such a model
// without a key panics with a descriptive message. Whether T is comparable is
// decided once at construction, never per item.
type SelectionModel[T any] struct {
	mode       SelectionMode
	keyFn      func(T) string
	comparable bool
	isInt      bool
	selected   map[any]struct{}
	order      []T
	anchor     T
	hasAnchor  bool
	ver        ui.State[uint64]
	onChange   func([]T)

	// Dense integer range fast path (SelectionModel[int] without a key only).
	hasIntRange   bool
	intRangeStart int
	intRangeEnd   int
	intRangeExcl  map[int]struct{}
}

// NewSelectionModel creates a reactive SelectionModel seeded with initial items.
// T is keyed by value; for non-comparable T use NewKeyedSelectionModel or call
// SetKey before the first mutation.
func NewSelectionModel[T any](mode SelectionMode, initial ...T) *SelectionModel[T] {
	return NewKeyedSelectionModel(mode, nil, initial...)
}

// UseSelectionModel pins a SelectionModel created with NewSelectionModel to the active ui.Scope.
func UseSelectionModel[T any](c *ui.Ctx, mode SelectionMode, initial ...T) *SelectionModel[T] {
	return ui.Use(c, func(m *SelectionModel[T]) { initKeyedSelectionModel(m, mode, nil, initial...) })
}

// IsStrictlyComparable reports whether T can be safely compared with == at
// runtime without panicking (rejecting interfaces and structs/arrays containing
// interface fields, which reflect.Type.Comparable accepts).
func IsStrictlyComparable[T any]() bool {
	return isStrictlyComparable(reflect.TypeFor[T]())
}

func isStrictlyComparable(t reflect.Type) bool {
	if t == nil || !t.Comparable() {
		return false
	}
	switch t.Kind() {
	case reflect.Interface:
		return false
	case reflect.Array:
		return isStrictlyComparable(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if !isStrictlyComparable(t.Field(i).Type) {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func initKeyedSelectionModel[T any](m *SelectionModel[T], mode SelectionMode, key func(T) string, initial ...T) {
	rt := reflect.TypeFor[T]()
	m.mode = mode
	m.keyFn = key
	m.comparable = isStrictlyComparable(rt)
	m.isInt = rt == reflect.TypeFor[int]()
	m.selected = make(map[any]struct{}, len(initial))
	if mode != SelectionNone && len(initial) > 0 {
		m.checkKeyable()
		if mode == SelectionSingle {
			initial = initial[:1]
		}
		for _, v := range initial {
			m.insert(v)
		}
		m.anchor = initial[0]
		m.hasAnchor = true
	}
}

// NewKeyedSelectionModel creates a reactive SelectionModel whose items are
// identified by key(item) instead of by value. A nil key keys comparable T by
// value.
func NewKeyedSelectionModel[T any](mode SelectionMode, key func(T) string, initial ...T) *SelectionModel[T] {
	m := &SelectionModel[T]{}
	initKeyedSelectionModel(m, mode, key, initial...)
	return m
}

// UseKeyedSelectionModel pins a keyed SelectionModel created with NewKeyedSelectionModel to the active ui.Scope.
func UseKeyedSelectionModel[T any](c *ui.Ctx, mode SelectionMode, key func(T) string, initial ...T) *SelectionModel[T] {
	return ui.Use(c, func(m *SelectionModel[T]) { initKeyedSelectionModel(m, mode, key, initial...) })
}

// SetKey installs (or replaces) the function that identifies items. The key
// must be stable: equal items must always produce equal keys. Selected items
// are re-keyed only when switching between value keys and function keys, so
// calling SetKey every frame with an equivalent closure is cheap.
func (m *SelectionModel[T]) SetKey(key func(T) string) {
	if m == nil {
		return
	}
	rekey := (m.keyFn == nil) != (key == nil)
	m.keyFn = key
	if !rekey {
		return
	}
	if m.hasIntRange {
		m.materializeIntRange()
	}
	clear(m.selected)
	for _, v := range m.order {
		m.selected[m.key(v)] = struct{}{}
	}
}

// HasKey reports whether the model identifies items through a key function.
func (m *SelectionModel[T]) HasKey() bool {
	return m != nil && m.keyFn != nil
}

// SetOnChange registers an optional callback invoked whenever selection mutates.
func (m *SelectionModel[T]) SetOnChange(fn func([]T)) {
	if m != nil {
		m.onChange = fn
	}
}

// Mode returns the configured SelectionMode.
func (m *SelectionModel[T]) Mode() SelectionMode {
	if m == nil {
		return SelectionNone
	}
	return m.mode
}

// SetMode changes the selection mode, truncating multi-selection down to the
// first item if switching to SelectionSingle or clearing on SelectionNone.
func (m *SelectionModel[T]) SetMode(mode SelectionMode) {
	if m == nil || m.mode == mode {
		return
	}
	m.mode = mode
	switch mode {
	case SelectionNone:
		if len(m.order) > 0 || m.hasIntRange {
			m.reset()
			m.bump()
		}
	case SelectionSingle:
		if m.Count() > 1 {
			first, ok := m.First()
			m.reset()
			if ok {
				m.insert(first)
				m.anchor = first
				m.hasAnchor = true
			}
			m.bump()
		}
	}
}

// Version subscribes the current ui.Scope to selection updates and returns the
// monotonic selection revision.
func (m *SelectionModel[T]) Version(c *ui.Ctx) uint64 {
	if m == nil {
		return 0
	}
	if c == nil {
		return m.ver.Peek()
	}
	return m.ver.Get(c)
}

// IsSelected reports whether item is currently selected. It never allocates.
func (m *SelectionModel[T]) IsSelected(item T) bool {
	if m == nil {
		return false
	}
	if m.hasIntRange {
		if idx, ok := any(item).(int); ok && idx >= m.intRangeStart && idx <= m.intRangeEnd {
			_, excl := m.intRangeExcl[idx]
			return !excl
		}
	}
	return m.has(item)
}

// Count returns the number of selected items.
func (m *SelectionModel[T]) Count() int {
	if m == nil {
		return 0
	}
	n := len(m.order)
	if m.hasIntRange && m.intRangeEnd >= m.intRangeStart {
		n += (m.intRangeEnd - m.intRangeStart + 1) - len(m.intRangeExcl)
	}
	return n
}

// First returns the first selected item, if any.
func (m *SelectionModel[T]) First() (T, bool) {
	var zero T
	if m == nil {
		return zero, false
	}
	if m.hasIntRange {
		for idx := m.intRangeStart; idx <= m.intRangeEnd; idx++ {
			if _, excl := m.intRangeExcl[idx]; !excl {
				return any(idx).(T), true
			}
		}
	}
	if len(m.order) == 0 {
		return zero, false
	}
	return m.order[0], true
}

// Items returns a defensive copy of selected items in selection order.
func (m *SelectionModel[T]) Items() []T {
	if m == nil {
		return nil
	}
	cnt := m.Count()
	if cnt == 0 {
		return nil
	}
	if !m.hasIntRange {
		return slices.Clone(m.order)
	}
	out := make([]T, 0, cnt)
	for idx := m.intRangeStart; idx <= m.intRangeEnd; idx++ {
		if _, excl := m.intRangeExcl[idx]; !excl {
			out = append(out, any(idx).(T))
		}
	}
	return append(out, m.order...)
}

// Select replaces the selection with item alone and moves the range anchor to item.
func (m *SelectionModel[T]) Select(item T) {
	if m == nil || m.mode == SelectionNone {
		return
	}
	if !m.hasIntRange && len(m.order) == 1 && m.eq(m.order[0], item) {
		m.order[0] = item
		m.anchor = item
		m.hasAnchor = true
		return
	}
	m.reset()
	m.insert(item)
	m.anchor = item
	m.hasAnchor = true
	m.bump()
}

// Deselect removes item from the selection if present.
func (m *SelectionModel[T]) Deselect(item T) {
	if m == nil || m.mode == SelectionNone {
		return
	}
	if m.inIntRange(item) {
		idx := any(item).(int)
		if _, excl := m.intRangeExcl[idx]; excl {
			return
		}
		if m.intRangeExcl == nil {
			m.intRangeExcl = make(map[int]struct{})
		}
		m.intRangeExcl[idx] = struct{}{}
		m.fixAnchorAfterRemove(item)
		m.bump()
		return
	}
	if !m.has(item) {
		return
	}
	delete(m.selected, m.key(item))
	for i, v := range m.order {
		if m.eq(v, item) {
			m.order = slices.Delete(m.order, i, i+1)
			break
		}
	}
	m.fixAnchorAfterRemove(item)
	m.bump()
}

// Toggle adds or removes item. In SelectionSingle, toggles between selected and empty.
func (m *SelectionModel[T]) Toggle(item T) {
	if m == nil || m.mode == SelectionNone {
		return
	}
	if m.inIntRange(item) {
		idx := any(item).(int)
		if _, excl := m.intRangeExcl[idx]; excl {
			delete(m.intRangeExcl, idx)
			m.anchor = item
			m.hasAnchor = true
			m.bump()
			return
		}
		m.Deselect(item)
		return
	}
	if m.has(item) {
		m.Deselect(item)
		return
	}
	if m.mode == SelectionSingle {
		m.Select(item)
		return
	}
	m.insert(item)
	m.anchor = item
	m.hasAnchor = true
	m.bump()
}

// SetSelected replaces the entire selection with items (respecting Mode).
func (m *SelectionModel[T]) SetSelected(items ...T) {
	if m == nil || m.mode == SelectionNone {
		return
	}
	if m.mode == SelectionSingle {
		if len(items) == 0 {
			m.Clear()
		} else {
			m.Select(items[0])
		}
		return
	}
	wasEmpty := len(m.order) == 0 && !m.hasIntRange
	m.reset()
	for _, it := range items {
		m.insert(it)
	}
	if len(m.order) > 0 {
		m.anchor = m.order[0]
		m.hasAnchor = true
	} else {
		var zero T
		m.anchor = zero
		m.hasAnchor = false
	}
	if !(wasEmpty && len(m.order) == 0) {
		m.bump()
	}
}

// SelectAll selects all non-disabled items in ordered when Mode is SelectionMultiple.
func (m *SelectionModel[T]) SelectAll(ordered []T, disabled func(T) bool) {
	if m == nil || m.mode != SelectionMultiple {
		return
	}
	wasEmpty := len(m.order) == 0 && !m.hasIntRange
	m.reset()
	for _, it := range ordered {
		if disabled != nil && disabled(it) {
			continue
		}
		m.insert(it)
	}
	if len(m.order) > 0 {
		m.anchor = m.order[0]
		m.hasAnchor = true
	} else {
		var zero T
		m.anchor = zero
		m.hasAnchor = false
	}
	if !(wasEmpty && len(m.order) == 0) {
		m.bump()
	}
}

// SelectRange replaces the selection with every item of ordered between from
// and to (inclusive, in either direction) and anchors the range at from. It
// reports false, leaving the selection untouched, when Mode is not
// SelectionMultiple or from/to are not present in ordered.
//
// On a SelectionModel[int] without a key, a nil ordered selects the dense
// integer range [from, to] in O(1) memory (e.g. row indices of a million-row
// virtual list).
func (m *SelectionModel[T]) SelectRange(ordered []T, from, to T) bool {
	if m == nil || m.mode != SelectionMultiple {
		return false
	}
	if ordered == nil {
		if !m.isInt || m.keyFn != nil {
			return false
		}
		m.selectIntRange(any(from).(int), any(to).(int))
		return true
	}
	aIdx, bIdx := m.indexOf(ordered, from), m.indexOf(ordered, to)
	if aIdx < 0 || bIdx < 0 {
		return false
	}
	lo, hi := min(aIdx, bIdx), max(aIdx, bIdx)
	m.reset()
	for _, it := range ordered[lo : hi+1] {
		m.insert(it)
	}
	m.anchor = from
	m.hasAnchor = true
	m.bump()
	return true
}

// SelectFromAnchor selects every non-disabled item in ordered between the
// current range anchor and target (Shift+Click / Shift+Arrow semantics) while
// keeping the anchor. Falls back to Select(target) when Mode is
// SelectionSingle, no anchor exists, or the anchor is not in ordered.
func (m *SelectionModel[T]) SelectFromAnchor(ordered []T, target T, disabled func(T) bool) {
	if m == nil || m.mode == SelectionNone {
		return
	}
	if m.mode != SelectionMultiple || !m.hasAnchor {
		m.Select(target)
		return
	}
	aIdx, bIdx := m.indexOf(ordered, m.anchor), m.indexOf(ordered, target)
	if aIdx < 0 || bIdx < 0 {
		m.Select(target)
		return
	}
	lo, hi := min(aIdx, bIdx), max(aIdx, bIdx)
	m.reset()
	for _, it := range ordered[lo : hi+1] {
		if disabled != nil && disabled(it) {
			continue
		}
		m.insert(it)
	}
	m.bump()
}

// Clear removes all selected items.
func (m *SelectionModel[T]) Clear() {
	if m == nil || (len(m.order) == 0 && !m.hasIntRange) {
		return
	}
	m.reset()
	m.hasAnchor = false
	m.bump()
}

// HandleClick applies standard OS pointer selection rules (Shift for range,
// Ctrl/Super for toggle, plain click for single select).
func (m *SelectionModel[T]) HandleClick(ordered []T, target T, mods input.Modifiers, disabled func(T) bool) bool {
	if m == nil || m.mode == SelectionNone {
		return false
	}
	if disabled != nil && disabled(target) {
		return false
	}
	switch {
	case mods&input.ModShift != 0 && m.mode == SelectionMultiple:
		m.SelectFromAnchor(ordered, target, disabled)
	case mods&(input.ModCtrl|input.ModSuper) != 0 && m.mode == SelectionMultiple:
		m.Toggle(target)
	default:
		m.Select(target)
	}
	return true
}

// checkKeyable panics when items of T cannot be identified.
func (m *SelectionModel[T]) checkKeyable() {
	if m.keyFn == nil && !m.comparable {
		panic(fmt.Sprintf("focus.SelectionModel[%v]: T is not comparable; supply a key via NewKeyedSelectionModel, SetKey, or the widget's ItemKey/RowKey option", reflect.TypeFor[T]()))
	}
}

// has reports membership without allocating: the value-key conversion stays on
// the stack because the interface never escapes the map lookup.
func (m *SelectionModel[T]) has(item T) bool {
	if m.keyFn != nil {
		_, ok := m.selected[m.keyFn(item)]
		return ok
	}
	if len(m.selected) == 0 {
		return false
	}
	m.checkKeyable()
	_, ok := m.selected[any(item)]
	return ok
}

func (m *SelectionModel[T]) key(item T) any {
	if m.keyFn != nil {
		return m.keyFn(item)
	}
	m.checkKeyable()
	return item
}

func (m *SelectionModel[T]) eq(a, b T) bool {
	if m.keyFn != nil {
		return m.keyFn(a) == m.keyFn(b)
	}
	m.checkKeyable()
	return any(a) == any(b)
}

func (m *SelectionModel[T]) indexOf(ordered []T, target T) int {
	for i := range ordered {
		if m.eq(ordered[i], target) {
			return i
		}
	}
	return -1
}

// insert adds item if not yet selected.
func (m *SelectionModel[T]) insert(item T) {
	k := m.key(item)
	if _, exists := m.selected[k]; exists {
		return
	}
	m.selected[k] = struct{}{}
	m.order = append(m.order, item)
}

// reset empties the selection storage (keeping capacity) without bumping.
func (m *SelectionModel[T]) reset() {
	m.clearIntRange()
	clear(m.selected)
	clear(m.order)
	m.order = m.order[:0]
}

func (m *SelectionModel[T]) fixAnchorAfterRemove(item T) {
	if !m.hasAnchor || !m.eq(m.anchor, item) {
		return
	}
	if len(m.order) > 0 {
		m.anchor = m.order[len(m.order)-1]
	} else if first, ok := m.First(); ok {
		m.anchor = first
	} else {
		m.hasAnchor = false
	}
}

func (m *SelectionModel[T]) clearIntRange() {
	m.hasIntRange = false
	m.intRangeStart = 0
	m.intRangeEnd = 0
	if len(m.intRangeExcl) > 0 {
		clear(m.intRangeExcl)
	}
}

func (m *SelectionModel[T]) inIntRange(item T) bool {
	if !m.hasIntRange {
		return false
	}
	idx, ok := any(item).(int)
	return ok && idx >= m.intRangeStart && idx <= m.intRangeEnd
}

func (m *SelectionModel[T]) materializeIntRange() {
	start, end := m.intRangeStart, m.intRangeEnd
	excl := m.intRangeExcl
	m.hasIntRange = false
	for idx := start; idx <= end; idx++ {
		if _, skip := excl[idx]; !skip {
			m.order = append(m.order, any(idx).(T))
		}
	}
	clear(m.intRangeExcl)
}

func (m *SelectionModel[T]) selectIntRange(from, to int) {
	anchor := max(from, 0)
	if from > to {
		from, to = to, from
	}
	from = max(from, 0)
	if to < from {
		m.Clear()
		return
	}
	m.reset()
	m.hasIntRange = true
	m.intRangeStart = from
	m.intRangeEnd = to
	m.anchor = any(min(max(anchor, from), to)).(T)
	m.hasAnchor = true
	m.bump()
}

func (m *SelectionModel[T]) bump() {
	m.ver.Set(m.ver.Peek() + 1)
	if m.onChange != nil {
		m.onChange(m.Items())
	}
}
