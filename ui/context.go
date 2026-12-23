package ui

import (
	"reflect"
	"sync/atomic"
)

var nextContextID atomic.Uint32

// EnvKey identifies a typed top-down environment slot with a zero-allocation fallback.
type EnvKey[T any] struct {
	id       uint32
	fallback T
	eq       func(a, b any) bool
}

// NewEnvKey allocates a unique typed EnvKey with default fallback value.
func NewEnvKey[T any](fallback T) EnvKey[T] {
	var eq func(a, b any) bool
	t := reflect.TypeFor[T]()
	if isStrictlyComparable(t) {
		eq = comparableContextEqual
	} else if t != nil && t.Comparable() {
		eq = safeDynamicContextEqual
	}
	return EnvKey[T]{
		id:       nextContextID.Add(1),
		fallback: fallback,
		eq:       eq,
	}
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

func comparableContextEqual(a, b any) bool {
	return a == b
}

func safeDynamicContextEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ta := reflect.TypeOf(a)
	if ta != reflect.TypeOf(b) || !isStrictlyComparable(ta) {
		return false
	}
	return a == b
}

type contextEntry struct {
	keyID uint32
	val   any
	eq    func(a, b any) bool
}

type ctxReadSnap struct {
	keyID   uint32
	present bool
	val     any
	eq      func(a, b any) bool
}

func hasContextKey(entries []contextEntry, keyID uint32) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].keyID == keyID {
			return true
		}
	}
	return false
}

func hasCtxReadSnap(snaps []ctxReadSnap, keyID uint32) bool {
	for i := range snaps {
		if snaps[i].keyID == keyID {
			return true
		}
	}
	return false
}

func setScopeLocalCtxDelta(ss *scopeSlot, delta []contextEntry) {
	prevLen := len(ss.localCtxDelta)
	if len(delta) == 0 {
		if prevLen > 0 {
			clear(ss.localCtxDelta)
			ss.localCtxDelta = ss.localCtxDelta[:0]
		}
		return
	}
	if prevLen > len(delta) {
		clear(ss.localCtxDelta[len(delta):prevLen])
	}
	ss.localCtxDelta = append(ss.localCtxDelta[:0], delta...)
}

func (v *Root) assembleScopeContext(sc scopeID, dst []contextEntry) []contextEntry {
	if v == nil || sc == 0 || int(sc) >= len(v.scopes) || !v.scopes[sc].alive {
		return dst
	}
	var chainBuf [32]scopeID
	chain := chainBuf[:0]
	for cur := sc; cur != 0 && int(cur) < len(v.scopes) && v.scopes[cur].alive; cur = v.scopes[cur].parent {
		chain = append(chain, cur)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if delta := v.scopes[chain[i]].localCtxDelta; len(delta) > 0 {
			dst = append(dst, delta...)
		}
	}
	return dst
}

// Provide binds val for key during body execution and records the binding on the
// enclosing scope so partial child-scope rebuilds observe identical ancestor context.
func Provide[T any](c *Ctx, key EnvKey[T], val T, body func()) {
	if body == nil {
		return
	}
	if c == nil || c.v == nil {
		body()
		return
	}
	c.pushContextEntry(contextEntry{
		keyID: key.id,
		val:   val,
		eq:    key.eq,
	})
	defer c.popContextCount(1)
	body()
}

// Get returns the nearest ancestor Context value for k, or k's fallback.
func (k EnvKey[T]) Get(c *Ctx) T {
	if c == nil || c.v == nil {
		return k.fallback
	}
	c.recordContextRead(k.id)
	if entry, ok := c.lookupContextEntry(k.id); ok {
		if typed, ok := entry.val.(T); ok {
			return typed
		}
	}
	return k.fallback
}

func (c *Ctx) pushContextEntry(e contextEntry) {
	c.ctxStack = append(c.ctxStack, e)
	if c.isBuiltinEnvKey(e.keyID) {
		c.syncEnvCache()
	}
}

func (c *Ctx) popContextCount(n int) {
	if n <= 0 || len(c.ctxStack) == 0 {
		return
	}
	cut := max(len(c.ctxStack)-n, 0)
	hasEnv := false
	for i := cut; i < len(c.ctxStack); i++ {
		if c.isBuiltinEnvKey(c.ctxStack[i].keyID) {
			hasEnv = true
		}
		c.ctxStack[i] = contextEntry{}
	}
	c.ctxStack = c.ctxStack[:cut]
	if hasEnv {
		c.syncEnvCache()
	}
}

func (c *Ctx) lookupContextEntry(keyID uint32) (contextEntry, bool) {
	return lookupContextInSlice(c.ctxStack, keyID)
}

func (c *Ctx) recordContextRead(keyID uint32) {
	if c == nil || c.v == nil || c.curScope == 0 || int(c.curScope) >= len(c.v.scopes) {
		return
	}
	if c.curScopeCtxBase < len(c.ctxStack) && hasContextKey(c.ctxStack[c.curScopeCtxBase:], keyID) {
		return
	}
	ss := &c.v.scopes[c.curScope]
	if hasCtxReadSnap(ss.ctxReads, keyID) {
		return
	}
	inherited := c.ctxStack
	if c.curScopeCtxBase < len(inherited) {
		inherited = inherited[:c.curScopeCtxBase]
	}
	entry, present := lookupContextInSlice(inherited, keyID)
	snap := ctxReadSnap{
		keyID:   keyID,
		present: present,
		val:     entry.val,
		eq:      entry.eq,
	}
	ss.ctxReads = append(ss.ctxReads, snap)
	propagateContextSubtreeRead(c.v, c.curScope, snap)
}

func propagateContextSubtreeRead(v *Root, from scopeID, snap ctxReadSnap) {
	if v == nil || from == 0 || int(from) >= len(v.scopes) {
		return
	}
	cur := from
	for {
		cs := &v.scopes[cur]
		if hasContextKey(cs.localCtxDelta, snap.keyID) {
			return
		}
		p := cs.parent
		if p == 0 || int(p) >= len(v.scopes) {
			return
		}
		ps := &v.scopes[p]
		if hasCtxReadSnap(ps.ctxSubtreeReads, snap.keyID) {
			return
		}
		ps.ctxSubtreeReads = append(ps.ctxSubtreeReads, snap)
		cur = p
	}
}
