package ui

import (
	"fmt"

	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type viewBinder interface {
	bindView(*Root)
}

type memoRunner interface {
	runMemo(*Ctx)
}

type memoPropsBox[P comparable] struct {
	props P
	fn    func(*Ctx, P)
}

func (b *memoPropsBox[P]) runMemo(c *Ctx) {
	if b.fn != nil {
		b.fn(c, b.props)
	}
}

// Scope isolates reactive rebuilds at the current position in parent's child list:
// State.Get / Context / Env / Ref focus reads inside fn wake only this subtree, while
// parent rebuilds still re-run fn with fresh Go props so props never go silently stale.
func Scope(c *Ctx, fn func(*Ctx)) {
	if fn == nil {
		return
	}
	if c == nil || c.v == nil {
		fn(c)
		return
	}
	scopeWithNodeKey(c, 0, true, fn)
}

// Memo is a prop/model-keyed memoized component boundary. When props equals the
// previous build's props and inner State, Context, Viewport/Scale, Focus, and Env
// subscriptions are clean, fn is skipped completely in O(1) with zero steady-state
// allocations. Pass a named function (e.g. ui.Memo(c, m, Sidebar)) for zero closure
// allocations on every parent rebuild.
func Memo[P comparable](c *Ctx, props P, fn func(*Ctx, P)) {
	if fn == nil {
		return
	}
	if c == nil || c.v == nil {
		fn(c, props)
		return
	}
	v := c.v
	id, scID, isNew := v.acquireScopeNode(c, 0)
	ss := &v.scopes[scID]
	propsChanged := false
	if isNew {
		ss.memoRun = &memoPropsBox[P]{props: props, fn: fn}
	} else if box, ok := ss.memoRun.(*memoPropsBox[P]); ok {
		box.fn = fn
		if box.props != props {
			box.props = props
			propsChanged = true
		}
	} else {
		ss.memoRun = &memoPropsBox[P]{props: props, fn: fn}
		propsChanged = true
	}
	v.finishScopeNode(c, id, scID, isNew, propsChanged, nil)
}

func (v *Root) acquireScopeNode(c *Ctx, nk NodeKey) (NodeID, scopeID, bool) {
	parentNode := c.curParent
	id, _ := v.reconcileChild(parentNode, nk, nodeScope)
	n := v.hdr(id)

	scID := n.OwnedScope
	isNew := false
	if scID == 0 || int(scID) >= len(v.scopes) || !v.scopes[scID].alive {
		scID = v.allocScope()
		v.hdr(id).OwnedScope = scID
		ss := &v.scopes[scID]
		ss.alive = true
		ss.dirty = true
		ss.node = id
		ss.parent = c.curScope
		if int(c.curScope) < len(v.scopes) {
			ss.depth = v.scopes[c.curScope].depth + 1
		}
		ss.key = nk
		isNew = true
	}
	if v.dev != nil && v.dev.callsitesEnabled.Load() && !v.hasNodeCallsite(id) {
		v.captureNodeCallsite(id)
	}
	return id, scID, isNew
}

func (v *Root) finishScopeNode(c *Ctx, id NodeID, scID scopeID, isNew, dirty bool, fn func(*Ctx)) Node {
	ss := &v.scopes[scID]
	ss.fn = fn
	ss.forBox = nil

	// Check if any Context[T] or inherited Dir read by this scope (or its descendants) changed.
	localDelta := c.ctxStack
	if c.curScopeCtxBase <= len(localDelta) {
		localDelta = localDelta[c.curScopeCtxBase:]
	}
	if !isNew {
		if contextsChangedForScope(ss, c.ctxStack) || v.dirChangedForScope(ss) {
			ss.dirty = true
		}
	}
	setScopeLocalCtxDelta(ss, localDelta)

	if !isNew && !ss.dirty && !dirty && v.takeScopeDirty(scID) {
		ss.dirty = true
	}

	if !isNew && !ss.dirty && !dirty && !c.forceRebuild {
		// Clean child scope: preserve its entire retained subtree without executing fn,
		// while re-bubbling its recorded context and Dir dependencies to enclosing scopes.
		if len(ss.ctxReads) > 0 || len(ss.ctxSubtreeReads) > 0 {
			for _, snap := range ss.ctxReads {
				propagateContextSubtreeRead(c.v, scID, snap)
			}
			for _, snap := range ss.ctxSubtreeReads {
				propagateContextSubtreeRead(c.v, scID, snap)
			}
		}
		if ss.readsDir {
			v.recordDirRead(c.curScope)
		}
		return Node{c: c, id: id, gen: v.hdr(id).Gen}
	}

	v.runScopeBuild(c, scID, false)
	return Node{c: c, id: id, gen: v.hdr(id).Gen}
}

func scopeWithNodeKey(c *Ctx, nk NodeKey, dirty bool, fn func(*Ctx)) Node {
	if fn == nil {
		return Node{}
	}
	if c == nil || c.v == nil {
		fn(c)
		return Node{}
	}
	v := c.v
	id, scID, isNew := v.acquireScopeNode(c, nk)
	v.scopes[scID].memoRun = nil
	return v.finishScopeNode(c, id, scID, isNew, dirty, fn)
}

func findUseSlot(ss *scopeSlot, nk NodeKey) int {
	if cur := ss.useCursor; cur < len(ss.uses) && ss.uses[cur].key == nk {
		ss.useCursor = cur + 1
		return cur
	}
	if ss.useIndex != nil {
		if idx, ok := ss.useIndex[nk]; ok && idx < len(ss.uses) && ss.uses[idx].key == nk {
			ss.useCursor = idx + 1
			return idx
		}
		return -1
	}
	for i := range ss.uses {
		if ss.uses[i].key == nk {
			ss.useCursor = i + 1
			return i
		}
	}
	return -1
}

func appendUseSlot(ss *scopeSlot, nk NodeKey, val any, dispose func()) {
	newIdx := len(ss.uses)
	ss.uses = append(ss.uses, useSlot{
		key:     nk,
		val:     val,
		used:    true,
		dispose: dispose,
	})
	ss.useCursor = newIdx + 1
	if ss.useIndex != nil {
		ss.useIndex[nk] = newIdx
	} else if len(ss.uses) > 8 {
		ss.useIndex = make(map[NodeKey]int, len(ss.uses))
		for i := range ss.uses {
			ss.useIndex[ss.uses[i].key] = i
		}
	}
}

func (c *Ctx) consumeSlotKey(domain uint8) NodeKey {
	if c == nil || len(c.buildFrames) == 0 {
		return NodeKey(uint64(1) << 63)
	}
	fr := &c.buildFrames[len(c.buildFrames)-1]
	var ord uint32
	if domain == 2 {
		fr.motionOrd++
		ord = fr.motionOrd
	} else {
		fr.useOrd++
		ord = fr.useOrd
	}
	return derivePathSlotKey(fr.pathHash, domain, ord, fr.keyDepth > 0)
}

func acquireUseSlot(c *Ctx, callerSkip int) (NodeKey, int) {
	ss := &c.v.scopes[c.curScope]
	nk := c.consumeSlotKey(1)
	matchIdx := findUseSlot(ss, nk)
	if matchIdx >= 0 && ss.uses[matchIdx].used {
		if c.v.devActive() {
			c.v.emitDevWarning("duplicate_use_key", "warning",
				fmt.Sprintf("sc=%d:p=%d:k=%d", c.curScope, c.curParent, nk),
				fmt.Sprintf("duplicate ui.Use key under parent #%d in scope %d — disambiguated to prevent state aliasing", c.curParent, c.curScope),
				"use distinct ui.Key(...) keys or wrap repeated items in ui.For / ui.Scope",
				c.curParent, c.curScope, captureCallerLoc(callerSkip))
		}
		for occ := uint32(1); ; occ++ {
			cand := deriveDuplicateSlotKey(nk, occ)
			idx := findUseSlot(ss, cand)
			if idx < 0 || !ss.uses[idx].used {
				nk = cand
				matchIdx = idx
				break
			}
		}
	}
	return nk, matchIdx
}

func acquireTypedUseSlot[V any](c *Ctx, kindName string) (NodeKey, int, V, bool) {
	nk, matchIdx := acquireUseSlot(c, 4)
	if matchIdx >= 0 {
		u := &c.v.scopes[c.curScope].uses[matchIdx]
		u.used = true
		if typed, ok := u.val.(V); ok {
			return nk, matchIdx, typed, true
		}
		if c.v.devActive() {
			var zero V
			c.v.emitDevWarning("hook_type_mismatch", "warning",
				fmt.Sprintf("sc=%d:k=%d", c.curScope, nk),
				fmt.Sprintf("%s slot replaced %T with %T in scope %d", kindName, u.val, zero, c.curScope),
				"conditional Use/UseState/Task shifted positional slot — guard with ui.Key(...)",
				c.v.scopes[c.curScope].node, c.curScope, captureCallerLoc(3))
		}
		disp := u.dispose
		u.dispose = nil
		if disp != nil {
			disp()
		}
		var zero V
		return nk, matchIdx, zero, false
	}
	var zero V
	return nk, -1, zero, false
}

func storeUseSlot(v *Root, sc scopeID, nk NodeKey, idx int, val any, disp func()) {
	ss := &v.scopes[sc]
	if idx >= 0 && idx < len(ss.uses) && ss.uses[idx].key == nk {
		ss.uses[idx].val, ss.uses[idx].dispose, ss.uses[idx].used = val, disp, true
		return
	}
	appendUseSlot(ss, nk, val, disp)
}

// UseState pins a reactive *State[T] initialized with initial to the active build position.
// Steady-state rebuilds incur zero heap allocations.
func UseState[T any](c *Ctx, initial T) *State[T] {
	if c == nil || c.v == nil || c.curScope == 0 {
		return NewState(initial)
	}
	sc := c.curScope
	nk, idx, existing, ok := acquireTypedUseSlot[*State[T]](c, "UseState")
	if ok {
		return existing
	}
	val := NewState(initial)
	storeUseSlot(c.v, sc, nk, idx, val, nil)
	return val
}

// Use retains a single *T allocated once on mount (zero closure allocation when
// init is omitted), runs optional init(ptr) on mount, auto-binds *View for types
// implementing the internal viewBinder hook (e.g. ui.Ref), and deterministically
// invokes Dispose() or Close() error in LIFO order when the slot or scope unmounts.
func Use[T any](c *Ctx, init ...func(*T)) *T {
	var initFn func(*T)
	if len(init) > 0 {
		initFn = init[0]
	}
	if c == nil || c.v == nil || c.curScope == 0 {
		val := new(T)
		callUseInitPtr(nil, val, initFn)
		return val
	}
	sc := c.curScope
	nk, idx, existing, ok := acquireTypedUseSlot[*T](c, "Use")
	if ok {
		return existing
	}
	val := new(T)
	if vb, ok := any(val).(viewBinder); ok {
		vb.bindView(c.v)
	}
	callUseInitPtr(c.v, val, initFn)
	storeUseSlot(c.v, sc, nk, idx, val, extractDisposer(val))
	return val
}

func callUseInitPtr[T any](v *Root, val *T, init func(*T)) {
	if init == nil {
		return
	}
	if v != nil && v.dev != nil {
		prev := ctl.SuspendDevParamBuild()
		init(val)
		ctl.RestoreDevParamBuild(prev)
		return
	}
	init(val)
}

func extractDisposer(v any) func() {
	if d, ok := v.(interface{ Dispose() }); ok {
		return d.Dispose
	}
	if cl, ok := v.(interface{ Close() error }); ok {
		return func() { _ = cl.Close() }
	}
	return nil
}

func lookupContextInSlice(entries []contextEntry, keyID uint32) (contextEntry, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].keyID == keyID {
			return entries[i], true
		}
	}
	return contextEntry{}, false
}

func contextEntryEqual(a, b contextEntry) bool {
	if a.val == nil && b.val == nil {
		return true
	}
	if a.val == nil || b.val == nil {
		return false
	}
	if a.eq != nil {
		return a.eq(a.val, b.val)
	}
	return false
}

func ctxReadSnapChanged(snap ctxReadSnap, cur []contextEntry) bool {
	ce, cok := lookupContextInSlice(cur, snap.keyID)
	if snap.present != cok {
		return true
	}
	if !snap.present {
		return false
	}
	return !contextEntryEqual(contextEntry{keyID: snap.keyID, val: snap.val, eq: snap.eq}, ce)
}

func contextsChangedForScope(ss *scopeSlot, cur []contextEntry) bool {
	if len(ss.ctxReads) == 0 && len(ss.ctxSubtreeReads) == 0 {
		return false
	}
	for _, snap := range ss.ctxReads {
		if ctxReadSnapChanged(snap, cur) {
			return true
		}
	}
	for _, snap := range ss.ctxSubtreeReads {
		if ctxReadSnapChanged(snap, cur) {
			return true
		}
	}
	return false
}
