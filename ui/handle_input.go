package ui

import (
	"slices"

	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/sys/input"
)

func (v *Root) ensureInteract(id NodeID) *interactNodeState {
	return allocPooled(&v.interactPool, &v.interactFree, &v.hdr(id).InteractIdx)
}

func addSparseNodeID(list *[]NodeID, id NodeID) {
	if id != 0 && !slices.Contains(*list, id) {
		*list = append(*list, id)
	}
}

func (v *Root) markSemanticEmitDirty(id NodeID) {
	if v.isExtDirtyDeferred(id) {
		return
	}
	v.markNodeDirty(id, nodeDirtySubtreeEmit)
	if !v.inScopeBuild {
		v.markEmitDirty()
	}
}

const hitFlagOutsidePress uint16 = 1 << 15

func chain1[A any](a, b func(A)) func(A) {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func(x A) { a(x); b(x) }
}
func chain2[A, B any](a, b func(A, B)) func(A, B) {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func(x A, y B) { a(x, y); b(x, y) }
}
func chainVoid(a, b func()) func() {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func() { a(); b() }
}
func chainInputEvent(a, b func(*InputEvent)) func(*InputEvent) {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func(ev *InputEvent) {
		a(ev)
		if ev == nil || !ev.stopProp {
			b(ev)
		}
	}
}
func chainHoverEvent(a, b func(bool, *InputEvent)) func(bool, *InputEvent) {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return func(entered bool, ev *InputEvent) {
		a(entered, ev)
		if ev == nil || !ev.stopProp {
			b(entered, ev)
		}
	}
}
func mergeInput(a, b Input) Input {
	out := Input{
		OnCapture: chainInputEvent(a.OnCapture, b.OnCapture), OnPointerDown: chainInputEvent(a.OnPointerDown, b.OnPointerDown),
		OnPointerMove: chainInputEvent(a.OnPointerMove, b.OnPointerMove), OnPointerUp: chainInputEvent(a.OnPointerUp, b.OnPointerUp),
		OnPointerCancel: chainInputEvent(a.OnPointerCancel, b.OnPointerCancel), OnClick: chainInputEvent(a.OnClick, b.OnClick),
		OnScroll: chainInputEvent(a.OnScroll, b.OnScroll), OnPointerZoom: chainInputEvent(a.OnPointerZoom, b.OnPointerZoom),
		OnPointerLookUp: chainInputEvent(a.OnPointerLookUp, b.OnPointerLookUp),
		OnKeyDown:       chainInputEvent(a.OnKeyDown, b.OnKeyDown), OnKeyUp: chainInputEvent(a.OnKeyUp, b.OnKeyUp),
		OnModifiersChanged: chainInputEvent(a.OnModifiersChanged, b.OnModifiersChanged),
		OnTextInput:        chainInputEvent(a.OnTextInput, b.OnTextInput), OnCommand: chainInputEvent(a.OnCommand, b.OnCommand),
		OnCommandEnabled: chainInputEvent(a.OnCommandEnabled, b.OnCommandEnabled),
		OnPointerHover:   chainHoverEvent(a.OnPointerHover, b.OnPointerHover), OnLayoutHover: chainHoverEvent(a.OnLayoutHover, b.OnLayoutHover),
		HitSlop: a.HitSlop, Opaque: a.Opaque || b.Opaque, PassThrough: a.PassThrough || b.PassThrough, PreserveFocus: a.PreserveFocus || b.PreserveFocus, CustomHit: a.CustomHit,
	}
	if b.HitSlop != (Edge{}) {
		out.HitSlop = b.HitSlop
	}
	if b.CustomHit != nil {
		if a.CustomHit != nil {
			f1, f2 := a.CustomHit, b.CustomHit
			out.CustomHit = func(x, y float32) bool { return f1(x, y) || f2(x, y) }
		} else {
			out.CustomHit = b.CustomHit
		}
	}
	return out
}

func (h Node) Input(inp Input) Node {
	if !h.ok() {
		return h
	}
	v := h.c.v
	isExt := v.isExtTarget(h.id)
	if isExt {
		v.recordExtOp(h.id, extOp{kind: extOpInput, fn: inp})
	}
	in := v.ensureInteract(h.id)
	hadLH := in.hasInput && in.input.OnLayoutHover != nil
	hadZoomCap := in.hasInput && (in.input.OnPointerZoom != nil || in.input.OnCapture != nil)
	if in.hasInput {
		inp = mergeInput(in.input, inp)
	}
	hasLH := inp.OnLayoutHover != nil
	if hadLH != hasLH {
		if hasLH {
			v.layoutHoverCount++
			addSparseNodeID(&v.layoutHoverNodes, h.id)
		} else {
			v.layoutHoverCount = max(v.layoutHoverCount-1, 0)
		}
	}
	hasZoomCap := inp.OnPointerZoom != nil || inp.OnCapture != nil
	if hadZoomCap != hasZoomCap {
		if hasZoomCap {
			v.pointerZoomCount++
		} else {
			v.pointerZoomCount = max(v.pointerZoomCount-1, 0)
		}
	}
	in.input, in.hasInput = inp, true
	hf := uint16(hit.FlagHoverable | hit.FlagPressable)
	if inp.PassThrough {
		hf |= uint16(hit.FlagPassThrough)
	}
	if inp.Opaque {
		hf |= uint16(hit.FlagOpaque)
	}
	if inp.PreserveFocus {
		hf |= uint16(hit.FlagPreserveFocus)
	}
	v.hdr(h.id).HitFlags |= hf
	if inp.HitSlop != (Edge{}) {
		if isExt {
			v.withExtSuppress(func() { h.HitSlop(inp.HitSlop) })
		} else {
			h.HitSlop(inp.HitSlop)
		}
	}
	v.markSemanticEmitDirty(h.id)
	return h
}

func (h Node) Cursor(cur input.Cursor) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpCursor, u: uint32(cur)})
		}
		hdr := v.hdr(h.id)
		hdr.Cursor = cur
		if cur != 0 {
			hdr.HitFlags |= uint16(hit.FlagHoverable)
		}
		if !v.inScopeBuild || hdr.Flags&nodeFlagReusedBuild == 0 {
			v.markSemanticEmitDirty(h.id)
		}
	}
	return h
}

func (h Node) OnClick(fn func(*InputEvent)) Node {
	if h.ok() && h.c.v.isExtTarget(h.id) {
		h.c.v.recordExtOp(h.id, extOp{kind: extOpOnClick, fn: fn})
	}
	return h.setInteract(hit.FlagPressable, func(in *interactNodeState) { in.onClick = chainInputEvent(in.onClick, fn) })
}

func (h Node) setHitFlag(f hit.NodeFlags) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpHitFlag, u: uint32(f)})
		}
		h.c.v.hdr(h.id).HitFlags |= uint16(f)
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) setInteract(f hit.NodeFlags, fn func(*interactNodeState)) Node {
	if h.ok() {
		fn(h.c.v.ensureInteract(h.id))
		h.c.v.hdr(h.id).HitFlags |= uint16(f)
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (v *Root) syncShortcutDelta(id NodeID, in *interactNodeState, wasCap bool) {
	nowCap := in.hasFocusNode && in.focusNode.CaptureShortcuts
	if wasCap != nowCap {
		if nowCap {
			v.shortcutCapCount++
			addSparseNodeID(&v.shortcutCaptureNodes, id)
		} else {
			v.shortcutCapCount = max(v.shortcutCapCount-1, 0)
		}
	}
}
func (h Node) OnPointerDown(fn func(*InputEvent)) Node {
	if h.ok() && h.c.v.isExtTarget(h.id) {
		h.c.v.recordExtOp(h.id, extOp{kind: extOpOnPointerDown, fn: fn})
	}
	return h.setInteract(hit.FlagPressable, func(in *interactNodeState) { in.onPointerDown = chainInputEvent(in.onPointerDown, fn) })
}
func (h Node) OnPointerZoom(fn func(*InputEvent)) Node {
	if !h.ok() || fn == nil {
		return h
	}
	if h.c.v.isExtTarget(h.id) {
		h.c.v.recordExtOp(h.id, extOp{kind: extOpOnPointerZoom, fn: fn})
	}
	return h.setInteract(0, func(in *interactNodeState) {
		hadZoomCap := in.hasInput && (in.input.OnPointerZoom != nil || in.input.OnCapture != nil)
		in.input.OnPointerZoom = chainInputEvent(in.input.OnPointerZoom, fn)
		in.hasInput = true
		if !hadZoomCap {
			h.c.v.pointerZoomCount++
		}
	})
}
func (h Node) OnHover(fn func(entered bool)) Node {
	if h.ok() && h.c.v.isExtTarget(h.id) {
		h.c.v.recordExtOp(h.id, extOp{kind: extOpOnHover, fn: fn})
	}
	return h.setInteract(hit.FlagHoverable, func(in *interactNodeState) { in.onHover = chain1(in.onHover, fn) })
}
func (h Node) OnKeyDown(fn func(*InputEvent)) Node {
	if h.ok() && h.c.v.isExtTarget(h.id) {
		h.c.v.recordExtOp(h.id, extOp{kind: extOpOnKeyDown, fn: fn})
	}
	return h.setInteract(0, func(in *interactNodeState) { in.onKeyDown = chainInputEvent(in.onKeyDown, fn) })
}

func (h Node) OnOutsidePress(fn func(*InputEvent)) Node {
	if h.ok() && fn != nil {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpOnOutsidePress, fn: fn})
		}
		if v.hdr(h.id).HitFlags&hitFlagOutsidePress != 0 {
			fn = chainInputEvent(v.outsidePress[h.id], fn)
		}
		setSparse(&v.outsidePress, h.id, fn)
		v.hdr(h.id).Flags |= nodeFlagHasAux
		v.hdr(h.id).HitFlags |= hitFlagOutsidePress
		v.markSemanticEmitDirty(h.id)
	}
	return h
}

// ShortcutOpts configures suppression rules for OnWindowShortcut and OnWindowShortcutCode.
type ShortcutOpts struct {
	AllowInTextInput bool
	ModalExempt      bool
}

type shortcutEntry struct {
	v      *Root
	key    input.Key
	code   input.KeyCode
	mods   input.Modifiers
	fn     func()
	node   liveNode
	opts   ShortcutOpts
	active bool
}

func (s *shortcutEntry) Dispose() {
	if s != nil && s.v != nil && s.active {
		s.active = false
		s.v.shortcuts = slices.DeleteFunc(s.v.shortcuts, func(e *shortcutEntry) bool { return e == s })
	}
}

// OnWindowShortcut registers a modal- and text-input-aware window-level keyboard
// shortcut matching the layout-dependent logical key, tied to the enclosing scope's
// lifetime. It is automatically suppressed when a modal portal is active above the
// registering scope (unless opts.ModalExempt) or when a text input is focused
// (unless opts.AllowInTextInput).
func OnWindowShortcut(c *Ctx, key input.Key, mods input.Modifiers, fn func(), opts ...ShortcutOpts) {
	if c == nil || c.v == nil || key == input.KeyUnknown {
		return
	}
	var o ShortcutOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	ent := Use(c, func(e *shortcutEntry) {
		e.v = c.v
		e.active = true
		c.v.shortcuts = append(c.v.shortcuts, e)
	})
	ent.key, ent.code, ent.mods, ent.fn, ent.node, ent.opts = key, input.CodeUnknown, mods, fn, c.v.liveHandle(c.curParent), o
}

// OnWindowShortcutCode registers a modal- and text-input-aware window-level keyboard
// shortcut matching the physical key position (sys/input.KeyCode) regardless of the
// active keyboard layout, tied to the enclosing scope's lifetime. It works across
// non-Latin and non-QWERTY layouts (including when InputEvent.Key is KeyUnknown) and
// supports extended physical keys such as F13-F24, numpad operators, and CapsLock.
// Suppression rules (modal portals, text inputs, FocusNode.CaptureShortcuts) match
// OnWindowShortcut identically.
func OnWindowShortcutCode(c *Ctx, code input.KeyCode, mods input.Modifiers, fn func(), opts ...ShortcutOpts) {
	if c == nil || c.v == nil || code == input.CodeUnknown {
		return
	}
	var o ShortcutOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	ent := Use(c, func(e *shortcutEntry) {
		e.v = c.v
		e.active = true
		c.v.shortcuts = append(c.v.shortcuts, e)
	})
	ent.key, ent.code, ent.mods, ent.fn, ent.node, ent.opts = input.KeyUnknown, code, mods, fn, c.v.liveHandle(c.curParent), o
}
func (h Node) HitSlop(e Edge) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpHitSlop, edge: e})
		}
		h.c.v.box(h.id).HitSlop = [4]float32{e.Top, e.Right, e.Bottom, e.Left}
		h.c.v.box(h.id).HasHitSlop = true
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) Opaque() Node        { return h.setHitFlag(hit.FlagOpaque) }
func (h Node) PassThrough() Node   { return h.setHitFlag(hit.FlagPassThrough) }
func (h Node) PreserveFocus() Node { return h.setHitFlag(hit.FlagPreserveFocus) }

// PassThroughSubtree suppresses pointer hit-testing, hover tracking, and drop targets
// on this node and all of its descendants (equivalent to CSS pointer-events: none),
// without marking controls disabled or disturbing keyboard focus.
func (h Node) PassThroughSubtree(enabled ...bool) Node {
	if h.ok() {
		on := len(enabled) == 0 || enabled[0]
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpPassThroughSubtree, b: on})
		}
		hdr := v.hdr(h.id)
		was := hdr.Flags&nodeFlagPassThroughSubtree != 0
		if on {
			hdr.Flags |= nodeFlagPassThroughSubtree
		} else {
			hdr.Flags &^= nodeFlagPassThroughSubtree
		}
		if was != on && !v.isExtDirtyDeferred(h.id) && (!v.inScopeBuild || hdr.Flags&nodeFlagReusedBuild == 0) {
			v.orderEmitDirty = true
			v.markSemanticEmitDirty(h.id)
		}
	}
	return h
}
func (h Node) Focusable() Node {
	if h.ok() {
		v := h.c.v
		isExt := v.isExtTarget(h.id)
		if isExt {
			v.recordExtOp(h.id, extOp{kind: extOpFocusable})
		}
		v.markFocusNode(h.id)
		if isExt {
			v.withExtSuppress(func() { h.setHitFlag(hit.FlagFocusable) })
			return h
		}
	}
	return h.setHitFlag(hit.FlagFocusable)
}
func (h Node) DragWindow() Node { return h.setHitFlag(hit.FlagDragWindow) }
func (h Node) TabIndex(idx int) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpTabIndex, i: idx})
		}
		h.c.v.markFocusNode(h.id)
	}
	return h.setInteract(0, func(in *interactNodeState) { in.tabIndex, in.hasTabIndex = idx, true })
}
func (h Node) OnFocus(fn func(visible bool)) Node {
	if h.ok() && fn != nil {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpOnFocus, fn: fn})
		}
		h.c.v.markFocusNode(h.id)
		return h.setInteract(0, func(in *interactNodeState) { in.onFocus = chain1(in.onFocus, fn) })
	}
	return h
}
func (h Node) OnBlur(fn func()) Node {
	if h.ok() && fn != nil {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpOnBlur, fn: fn})
		}
		h.c.v.markFocusNode(h.id)
		return h.setInteract(0, func(in *interactNodeState) { in.onBlur = chainVoid(in.onBlur, fn) })
	}
	return h
}
func (h Node) Focus(fn FocusNode) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpFocus, fn: fn})
		}
		in := v.ensureInteract(h.id)
		wasCap := in.hasFocusNode && in.focusNode.CaptureShortcuts
		in.focusNode, in.hasFocusNode = fn, true
		v.syncShortcutDelta(h.id, in, wasCap)
		if fn.Trap {
			v.hasFocusTraps = true
			addSparseNodeID(&v.focusTrapNodes, h.id)
		}
		v.hdr(h.id).HitFlags |= uint16(hit.FlagFocusable)
		v.markFocusNode(h.id)
		if v.surf != nil && v.surf.AccessibilityOn() {
			v.markSemanticEmitDirty(h.id)
		}
	}
	return h
}
func (h Node) Key() NodeKey {
	if h.ok() {
		return h.c.v.hdr(h.id).Key
	}
	return 0
}
func (h Node) Disabled(disabled bool) Node {
	if h.ok() {
		effDis := disabled || h.c.effectiveEnvDisabled(true)
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpDisabled, b: effDis})
		}
		if effDis {
			h.c.v.hdr(h.id).Flags |= nodeFlagDisabled
		} else {
			h.c.v.hdr(h.id).Flags &^= nodeFlagDisabled
		}
		h.c.v.markFocusNode(h.id)
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) focusTrap() Node {
	if h.ok() {
		h.c.v.hdr(h.id).Flags |= nodeFlagFocusTrap
		h.c.v.hasFocusTraps = true
		addSparseNodeID(&h.c.v.focusTrapNodes, h.id)
		h.c.v.markFocusNode(h.id)
	}
	return h
}

func (h Node) DragSource(ds DragSource) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpDragSource, fn: ds})
		}
		setNodeSparse(h.c.v, h.id, sparseDragSource, &h.c.v.dragSources, ds)
		h.c.v.hdr(h.id).HitFlags |= uint16(hit.FlagDraggable)
	}
	return h
}
func (h Node) DropTarget(dt DropTarget) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpDropTarget, fn: dt})
		}
		hdr := v.hdr(h.id)
		reused := v.inScopeBuild && hdr.Flags&nodeFlagReusedBuild != 0
		prev, had := v.dropTargets[h.id]
		setNodeSparse(v, h.id, sparseDropTarget, &v.dropTargets, dt)
		hdr.HitFlags |= uint16(hit.FlagDropTarget)
		if !reused || !had || !slices.Equal(prev.AcceptFormats, dt.AcceptFormats) {
			v.markSemanticEmitDirty(h.id)
		}
	}
	return h
}
func (h Node) TextInput(opts TextInputOpts) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTextInput, fn: opts})
		}
		setNodeSparse(v, h.id, sparseTextInput, &v.textInputs, opts)
		hdr := v.hdr(h.id)
		hdr.Flags |= nodeFlagTextInput
		if hdr.Cursor == 0 {
			hdr.Cursor = input.CursorText
		}
		hdr.HitFlags |= uint16(hit.FlagHoverable)
		v.markFocusNode(h.id)
		v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) Access(a Access) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpAccess, fn: a})
		}
		hdr := v.hdr(h.id)
		reused := v.inScopeBuild && hdr.Flags&nodeFlagReusedBuild != 0
		prev, had := v.accesses[h.id]
		setNodeSparse(v, h.id, sparseAccess, &v.accesses, a)
		hdr.Flags |= nodeFlagAccess
		if a.TestID != "" {
			setNodeSparse(v, h.id, sparseTestID, &v.testIDs, a.TestID)
		}
		if v.surf != nil && v.surf.AccessibilityOn() {
			if !reused || !had || !accessSemanticEqual(prev, a) {
				v.markSemanticEmitDirty(h.id)
			}
		}
	}
	return h
}
func (h Node) AccessVirtual(p AccessProvider) Node {
	if h.ok() && p != nil {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAccessVirtual, fn: p})
		}
		setNodeSparse(h.c.v, h.id, sparseAccessProvider, &h.c.v.accessProviders, p)
		h.c.v.hdr(h.id).Flags |= nodeFlagAccess
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) AddControls(refs ...*Ref) Node     { return h.addAccessRel(0, refs) }
func (h Node) AddDescribedBy(refs ...*Ref) Node  { return h.addAccessRel(1, refs) }
func (h Node) AddErrorMessage(refs ...*Ref) Node { return h.addAccessRel(2, refs) }
func (h Node) SetInvalid(inv bool) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpSetInvalid, b: inv})
		}
		r := h.c.v.accessRels[h.id]
		r.invalid = inv
		setNodeSparse(h.c.v, h.id, sparseAccessRel, &h.c.v.accessRels, r)
		h.c.v.hdr(h.id).Flags |= nodeFlagAccess
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) addAccessRel(kind int, refs []*Ref) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAddAccessRel, i: kind, refs: slices.Clone(refs)})
		}
		r := h.c.v.accessRels[h.id]
		ptrs := [3]*[]*Ref{&r.controls, &r.describedBy, &r.errorMessage}
		*ptrs[kind] = append(*ptrs[kind], refs...)
		setNodeSparse(h.c.v, h.id, sparseAccessRel, &h.c.v.accessRels, r)
		h.c.v.hdr(h.id).Flags |= nodeFlagAccess
		h.c.v.markSemanticEmitDirty(h.id)
	}
	return h
}
func (h Node) TestID(id string) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTestID, str: id})
		}
		hdr := v.hdr(h.id)
		reused := v.inScopeBuild && hdr.Flags&nodeFlagReusedBuild != 0
		prev, had := v.testIDs[h.id]
		if id == "" {
			delSparse(v.testIDs, h.id)
			hdr.SparseMask &^= sparseTestID
		} else {
			setNodeSparse(v, h.id, sparseTestID, &v.testIDs, id)
		}
		if v.surf != nil && v.surf.AccessibilityOn() && (!reused || !had || prev != id) {
			v.markSemanticEmitDirty(h.id)
		}
	}
	return h
}
