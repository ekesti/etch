package nav

import (
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ToolbarOpts configures a headless Toolbar container.
type ToolbarOpts struct {
	Orientation focus.Orientation
	NoLoop      bool
	Dir         ui.Dir
	Label       string
	TestID      string
}

var toolbarScopeKey = ui.NewEnvKey[*ToolbarScope](nil)

// CurrentToolbar returns the enclosing ToolbarScope provided by nav.Toolbar,
// or nil when called outside a Toolbar.
func CurrentToolbar(c *ui.Ctx) *ToolbarScope {
	if c == nil {
		return nil
	}
	return toolbarScopeKey.Get(c)
}

// RegisterToolbarItem registers h in the enclosing nav.Toolbar when one is
// active, returning h unchanged outside a Toolbar. Reusable button widgets can
// call this to auto-register into toolbars without caller-side boilerplate.
func RegisterToolbarItem(c *ui.Ctx, h ui.Node, disabled ...bool) ui.Node {
	if tb := CurrentToolbar(c); tb != nil {
		return tb.Item(h, disabled...)
	}
	return h
}

type toolbarEntry struct {
	h        ui.Node
	ref      *ui.Ref
	key      ui.NodeKey
	disabled bool
}

type toolbarState struct {
	roving         *focus.RovingController
	refs           []*ui.Ref
	entries        []toolbarEntry
	inToolbarBuild bool
	tabSync        ui.State[uint64]
}

// ToolbarScope tracks dynamically registered heterogeneous controls and
// separators inside a Toolbar build pass.
type ToolbarScope struct {
	c           *ui.Ctx
	st          *toolbarState
	orientation focus.Orientation
}

// Item registers h as a roving-focusable toolbar item and attaches Focusable,
// Disabled (only when explicitly supplied), OnFocus active-index sync, and
// roving TabIndex semantics before returning h for further caller chaining.
// When disabled is omitted, an already-disabled node (h.IsDisabled()) stays
// disabled and is skipped by roving arrow navigation.
func (tb *ToolbarScope) Item(h ui.Node, disabled ...bool) ui.Node {
	if tb == nil || tb.st == nil {
		return h
	}
	var dis bool
	if len(disabled) > 0 {
		dis = disabled[0]
		if dis {
			h = h.Disabled(true)
		} else {
			h = h.Focusable().Disabled(false)
		}
	} else if h.IsDisabled() {
		dis = true
	} else {
		h = h.Focusable()
	}

	attachFocus := func(node ui.Node, ref *ui.Ref) ui.Node {
		return node.OnFocus(func(bool) {
			for i, e := range tb.st.entries {
				if e.ref == ref {
					if !e.disabled {
						tb.st.roving.SetActive(i)
					}
					return
				}
			}
		})
	}

	key := h.Key()
	if !tb.st.inToolbarBuild {
		// Child ui.Scope rebuild outside Toolbar's own build pass: update the
		// existing entry in place by NodeKey to avoid duplicating entries or
		// leaking Refs, and apply non-subscribing TabIndex(nil, idx) so child
		// scopes do not subscribe to roving.active (preventing L2 rebuild storms).
		existingIdx := -1
		if key != 0 {
			for i, e := range tb.st.entries {
				if e.key == key {
					existingIdx = i
					break
				}
			}
		}
		if existingIdx >= 0 {
			ref := tb.st.entries[existingIdx].ref
			disChanged := tb.st.entries[existingIdx].disabled != dis
			h = attachFocus(h.Ref(ref), ref)
			if dis {
				h = h.TabIndex(-1)
			} else {
				h = h.TabIndex(tb.st.roving.TabIndex(nil, existingIdx))
			}
			tb.st.entries[existingIdx] = toolbarEntry{h: h, ref: ref, key: key, disabled: dis}
			tb.st.roving.Register(existingIdx, ref, dis)
			if disChanged {
				tb.st.tabSync.Set(tb.st.tabSync.Peek() + 1)
			}
			return h
		}
		idx := len(tb.st.entries)
		var ref *ui.Ref
		if idx < len(tb.st.refs) {
			ref = tb.st.refs[idx]
		} else {
			ref = &ui.Ref{}
			tb.st.refs = append(tb.st.refs, ref)
		}
		h = attachFocus(h.Ref(ref), ref)
		tb.st.entries = append(tb.st.entries, toolbarEntry{h: h, ref: ref, key: key, disabled: dis})
		tb.st.roving.Register(idx, ref, dis)
		if dis {
			h = h.TabIndex(-1)
		} else {
			h = h.TabIndex(tb.st.roving.TabIndex(nil, idx))
		}
		tb.st.entries[idx].h = h
		tb.st.tabSync.Set(tb.st.tabSync.Peek() + 1)
		return h
	}

	idx := len(tb.st.entries)
	var ref *ui.Ref
	if idx < len(tb.st.refs) {
		ref = tb.st.refs[idx]
	} else {
		ref = &ui.Ref{}
		tb.st.refs = append(tb.st.refs, ref)
	}
	h = attachFocus(h.Ref(ref), ref)

	tb.st.entries = append(tb.st.entries, toolbarEntry{h: h, ref: ref, key: key, disabled: dis})
	tb.st.roving.Register(idx, ref, dis)
	return h
}

// Separator emits a headless ui.Box with RoleSeparator and the opposite
// orientation of the enclosing Toolbar (AccessVertical in horizontal toolbars,
// AccessHorizontal in vertical toolbars).
func (tb *ToolbarScope) Separator(c *ui.Ctx) ui.Node {
	h := ui.Box(c)
	sepOrient := input.AccessVertical
	if tb != nil && tb.orientation == focus.Vertical {
		sepOrient = input.AccessHorizontal
	}
	return h.Access(ui.Access{
		Role:   input.RoleSeparator,
		States: sepOrient,
	})
}

// Toolbar creates a horizontal (Row) or vertical (Col) toolbar container first
// (preserving caller key binding), attaches RoleToolbar + orientation ARIA
// metadata and roving keyboard navigation, isolates roving state via ui.Use,
// and returns the root ui.Handle for caller styling.
func Toolbar(c *ui.Ctx, body func(tb *ToolbarScope), opts ...ToolbarOpts) ui.Node {
	var o ToolbarOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	var root ui.Node
	if o.Orientation == focus.Vertical {
		root = ui.Col(c)
	} else {
		root = ui.Row(c)
	}

	var orientState input.AccessStates
	switch o.Orientation {
	case focus.Vertical:
		orientState = input.AccessVertical
	case focus.Horizontal:
		orientState = input.AccessHorizontal
	default:
		orientState = input.AccessHorizontal | input.AccessVertical
	}

	if o.Dir != ui.DirAuto {
		root = root.Dir(o.Dir)
	}
	root = root.Access(ui.Access{
		Role:   input.RoleToolbar,
		Label:  o.Label,
		TestID: o.TestID,
		States: orientState,
	})

	return root.Body(func() {
		loop := !o.NoLoop
		isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && c != nil && c.EffectiveDir() == ui.DirRTL)
		rovingOpts := focus.RovingOpts{
			Orientation: o.Orientation,
			Loop:        loop,
			RTL:         isRTL,
		}

		st := ui.Use(c, func(st *toolbarState) {
			st.roving = focus.NewRovingController(rovingOpts, 0)
		})
		st.roving.SetOpts(rovingOpts)
		st.roving.Begin(0)
		clear(st.entries)
		st.entries = st.entries[:0]

		tb := &ToolbarScope{
			c:           c,
			st:          st,
			orientation: o.Orientation,
		}
		if body != nil {
			st.inToolbarBuild = true
			ui.Provide(c, toolbarScopeKey, tb, func() {
				body(tb)
			})
			st.inToolbarBuild = false
		}

		// Apply TabIndex inside an isolated ui.Scope so roving arrow presses
		// update TabIndex in place without rebuilding the caller's parent scope.
		ui.Scope(c, func(sc *ui.Ctx) {
			_ = st.tabSync.Get(sc)
			for i, e := range st.entries {
				if e.disabled {
					e.h.TabIndex(-1)
				} else {
					e.h.TabIndex(st.roving.TabIndex(sc, i))
				}
			}
		})

		root.OnKeyDown(func(ev *ui.InputEvent) {
			if len(st.entries) == 0 {
				return
			}
			curIdx := -1
			for i := 0; i < len(st.entries); i++ {
				ref := st.roving.RefAt(i)
				if ref != nil && (ref.FocusWithin(nil) || (ev.Target != 0 && ref.Key() == ev.Target)) {
					curIdx = i
					break
				}
			}
			if curIdx < 0 {
				curIdx = st.roving.ActiveIndex()
			}
			st.roving.HandleKey(c, curIdx, ev)
		})
	})
}
