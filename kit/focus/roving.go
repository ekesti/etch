package focus

import (
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// Orientation configures which arrow keys advance focus in a roving group.
type Orientation uint8

const (
	Horizontal Orientation = iota
	Vertical
	Both
)

// RovingOpts configures RovingController navigation semantics.
type RovingOpts struct {
	Orientation Orientation
	Loop        bool
	RTL         bool
	PageStep    int
}

type rovingItem struct {
	ref      *ui.Ref
	disabled bool
}

// RovingController implements WAI-ARIA roving tabindex across a sequence of
// focusable items inside a ui.Scope. Create and retain it via ui.Use.
type RovingController struct {
	opts         RovingOpts
	items        []rovingItem
	virtual      bool
	virtualCount int
	isDisabledFn func(int) bool
	active       ui.State[int]
}

func initRovingController(r *RovingController, opts RovingOpts, activeIndex ...int) {
	r.opts = opts
	if len(activeIndex) > 0 && activeIndex[0] >= 0 {
		r.active.Set(activeIndex[0])
	}
}

// NewRovingController returns a RovingController initialized at activeIndex.
func NewRovingController(opts RovingOpts, activeIndex ...int) *RovingController {
	r := &RovingController{}
	initRovingController(r, opts, activeIndex...)
	return r
}

// UseRovingController pins a RovingController created with NewRovingController to the active ui.Scope.
func UseRovingController(c *ui.Ctx, opts RovingOpts, activeIndex ...int) *RovingController {
	return ui.Use(c, func(r *RovingController) { initRovingController(r, opts, activeIndex...) })
}

// SetOpts updates roving configuration while preserving item registrations and state.
func (r *RovingController) SetOpts(opts RovingOpts) {
	if r != nil {
		r.opts = opts
	}
}

// Begin resets item registrations for the current build pass with capacity for count items.
func (r *RovingController) Begin(count int) {
	if r == nil {
		return
	}
	r.virtual = false
	r.virtualCount = 0
	r.isDisabledFn = nil
	if count < 0 {
		count = 0
	}
	if cap(r.items) < count {
		r.items = make([]rovingItem, count)
	} else {
		r.items = r.items[:count]
		clear(r.items)
	}
}

// BeginVirtual configures virtualized roving navigation over count logical items
// without allocating an O(N) item slice.
func (r *RovingController) BeginVirtual(count int, isDisabled func(int) bool) {
	if r == nil {
		return
	}
	if count < 0 {
		count = 0
	}
	r.virtual = true
	r.virtualCount = count
	r.isDisabledFn = isDisabled
	r.items = r.items[:0]
}

func (r *RovingController) count() int {
	if r == nil {
		return 0
	}
	if r.virtual {
		return r.virtualCount
	}
	return len(r.items)
}

func (r *RovingController) isDisabled(i int) bool {
	if r == nil || i < 0 || i >= r.count() {
		return true
	}
	if r.virtual {
		return r.isDisabledFn != nil && r.isDisabledFn(i)
	}
	return r.items[i].disabled
}

// Register records ref and disabled state at index i for the current build pass.
func (r *RovingController) Register(i int, ref *ui.Ref, disabled bool) {
	if r == nil || i < 0 || r.virtual {
		return
	}
	if i >= len(r.items) {
		grow := make([]rovingItem, i+1)
		copy(grow, r.items)
		r.items = grow
	}
	r.items[i] = rovingItem{ref: ref, disabled: disabled}
}

// Count returns the number of registered items.
func (r *RovingController) Count() int {
	return r.count()
}

// RefAt returns the registered Ref at index i, or nil if out of range or virtualized.
func (r *RovingController) RefAt(i int) *ui.Ref {
	if r == nil || r.virtual || i < 0 || i >= len(r.items) {
		return nil
	}
	return r.items[i].ref
}

// ActiveIndex returns the currently active item index without subscribing to rebuilds.
func (r *RovingController) ActiveIndex() int {
	if r == nil {
		return 0
	}
	return r.normalizeIndex(r.active.Peek())
}

// TrackActive subscribes the current ui.Scope to active index changes and returns it.
func (r *RovingController) TrackActive(c *ui.Ctx) int {
	if r == nil {
		return 0
	}
	return r.normalizeIndex(r.active.Get(c))
}

// SetActive updates the active item index without moving focus.
func (r *RovingController) SetActive(i int) {
	if r == nil || i < 0 {
		return
	}
	r.active.Set(i)
}

// TabIndex returns 0 for the active focusable item (or first enabled fallback)
// and -1 for all others. Pass c to subscribe to active-index transitions.
func (r *RovingController) TabIndex(c *ui.Ctx, i int) int {
	if r == nil || i < 0 || i >= r.count() || r.isDisabled(i) {
		return -1
	}
	var cur int
	if c != nil {
		cur = r.TrackActive(c)
	} else {
		cur = r.ActiveIndex()
	}
	if i == cur {
		return 0
	}
	return -1
}

// FocusItem moves focus to item i (if enabled) and updates ActiveIndex.
// Optional ui.FocusOpts are forwarded to Ref.Focus (e.g. ui.FocusOpts{Quiet: true,
// PreventScroll: true} for pointer-driven focus transfers).
func (r *RovingController) FocusItem(i int, opts ...ui.FocusOpts) bool {
	if r == nil || i < 0 || i >= r.count() || r.isDisabled(i) {
		return false
	}
	r.active.Set(i)
	if !r.virtual && r.items[i].ref != nil {
		r.items[i].ref.Focus(opts...)
	}
	return true
}

// FirstEnabled returns the first non-disabled item index.
func (r *RovingController) FirstEnabled() (int, bool) {
	if r == nil {
		return -1, false
	}
	n := r.count()
	for i := range n {
		if !r.isDisabled(i) {
			return i, true
		}
	}
	return -1, false
}

// LastEnabled returns the last non-disabled item index.
func (r *RovingController) LastEnabled() (int, bool) {
	if r == nil {
		return -1, false
	}
	for i := r.count() - 1; i >= 0; i-- {
		if !r.isDisabled(i) {
			return i, true
		}
	}
	return -1, false
}

// Move advances from index cur by step (+1 or -1) skipping disabled items.
func (r *RovingController) Move(cur, step int) (int, bool) {
	n := r.count()
	if r == nil || n == 0 || step == 0 {
		return -1, false
	}
	dir := 1
	if step < 0 {
		dir = -1
	}
	if !r.opts.Loop {
		i := cur + dir
		for i >= 0 && i < n {
			if !r.isDisabled(i) {
				return i, i != cur
			}
			i += dir
		}
		return -1, false
	}
	if cur < 0 || cur >= n {
		if dir > 0 {
			return r.FirstEnabled()
		}
		return r.LastEnabled()
	}
	for off := 1; off <= n; off++ {
		idx := (cur + off*dir) % n
		if idx < 0 {
			idx += n
		}
		if !r.isDisabled(idx) {
			return idx, true
		}
	}
	return -1, false
}

// HandleKey processes Arrow/Home/End/PageUp/PageDown from currentIndex and, when
// handled, stops propagation and moves focus to the next enabled item.
// Shortcut modifiers (Ctrl, Super, Alt) are ignored so OS/app chords bubble.
func (r *RovingController) HandleKey(c *ui.Ctx, cur int, ev *ui.InputEvent) (int, bool) {
	if r == nil || ev == nil || r.count() == 0 {
		return cur, false
	}
	if ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
		return cur, false
	}
	dir := r.arrowDelta(ev.Key)
	if dir != 0 {
		nxt, ok := r.Move(cur, dir)
		if ok {
			r.FocusItem(nxt)
			ev.StopPropagation()
			return nxt, true
		}
		// Keep focus contained rather than letting arrow keys leak unnecessarily
		// if there are enabled items in a looping group.
		return cur, false
	}
	switch ev.Key {
	case input.KeyHome:
		if nxt, ok := r.FirstEnabled(); ok {
			r.FocusItem(nxt)
			ev.StopPropagation()
			return nxt, true
		}
	case input.KeyEnd:
		if nxt, ok := r.LastEnabled(); ok {
			r.FocusItem(nxt)
			ev.StopPropagation()
			return nxt, true
		}
	case input.KeyPageUp, input.KeyPageDown:
		step := r.opts.PageStep
		if step <= 0 {
			step = 5
		}
		d := -1
		if ev.Key == input.KeyPageDown {
			d = 1
		}
		n := r.count()
		nxt := cur
		for rem := step; rem > 0; {
			cand := nxt + d
			for cand >= 0 && cand < n && r.isDisabled(cand) {
				cand += d
			}
			if cand < 0 || cand >= n {
				break
			}
			nxt = cand
			rem--
		}
		if nxt != cur {
			r.FocusItem(nxt)
			ev.StopPropagation()
			return nxt, true
		}
	}
	return cur, false
}

func (r *RovingController) arrowDelta(k input.Key) int {
	allowH := r.opts.Orientation == Horizontal || r.opts.Orientation == Both
	allowV := r.opts.Orientation == Vertical || r.opts.Orientation == Both
	switch k {
	case input.KeyLeft:
		if !allowH {
			return 0
		}
		if r.opts.RTL {
			return 1
		}
		return -1
	case input.KeyRight:
		if !allowH {
			return 0
		}
		if r.opts.RTL {
			return -1
		}
		return 1
	case input.KeyUp:
		if allowV {
			return -1
		}
	case input.KeyDown:
		if allowV {
			return 1
		}
	}
	return 0
}

func (r *RovingController) normalizeIndex(i int) int {
	n := r.count()
	if n == 0 {
		return 0
	}
	if i >= 0 && i < n && !r.isDisabled(i) {
		return i
	}
	if first, ok := r.FirstEnabled(); ok {
		return first
	}
	if i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}
