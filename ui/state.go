package ui

import (
	"math"
	"sync"
	"unsafe"
)

type stateScopeSub struct {
	view  *Root
	scope scopeID
}

// State holds a single typed reactive value shared cleanly across UI scopes and
// worker goroutines. State[T] is zero-value usable (can be embedded directly as
// a struct field or created via NewState/UseState). Set, Update, and Touch are
// goroutine-safe and coalesce main-thread wakes; Get subscribes the active UI
// scope during main-thread build.
type State[T any] struct {
	mu        sync.RWMutex
	val       T
	gen       uint64
	scopeSubs []stateScopeSub
}

// NewState constructs a reactive State initialized to initial.
func NewState[T any](initial T) *State[T] {
	return &State[T]{val: initial}
}

// Get returns the current value and subscribes the active scope in c so future
// writes rebuild only dependent scopes. Main-thread build only.
func (s *State[T]) Get(c *Ctx) T {
	if s == nil {
		var zero T
		return zero
	}
	if c != nil && c.v != nil && c.curScope != 0 {
		v := c.v
		sc := c.curScope
		if int(sc) < len(v.scopes) && v.scopes[sc].alive {
			ptr := uintptr(unsafe.Pointer(s))
			if !v.touchScopeSub(sc, ptr) {
				return s.attachAndGet(v, sc, ptr)
			}
		}
	}
	s.mu.RLock()
	v := s.val
	s.mu.RUnlock()
	return v
}

// Peek returns the latest value without subscribing any UI scope. Safe from any goroutine.
func (s *State[T]) Peek() T {
	if s == nil {
		var zero T
		return zero
	}
	s.mu.RLock()
	v := s.val
	s.mu.RUnlock()
	return v
}

// Set replaces s's value and notifies subscribed scopes when the stored value
// changed. Safe from any goroutine.
func (s *State[T]) Set(v T) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if stateValueEqual(&s.val, &v) {
		s.mu.Unlock()
		return
	}
	s.val = v
	s.gen++
	s.notifyLocked()
}

// Update atomically reads s's current value, computes the next value with fn,
// stores it, and notifies subscribed scopes when the stored value changed.
// Safe from any goroutine.
//
// fn executes while s's write lock is held, so it must be fast and must not
// re-enter s (calling Get, Peek, Set, Update, or Touch on s inside fn will
// deadlock). If fn panics, s's lock is released and the previous value remains
// unchanged.
func (s *State[T]) Update(fn func(T) T) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	next := fn(s.val)
	if stateValueEqual(&s.val, &next) {
		return
	}
	s.val = next
	s.gen++
	locked = false
	s.notifyLocked()
}

func stateValueEqual[T any](a, b *T) bool {
	switch ap := any(a).(type) {
	case *bool:
		return *ap == *any(b).(*bool)
	case *int:
		return *ap == *any(b).(*int)
	case *int8:
		return *ap == *any(b).(*int8)
	case *int16:
		return *ap == *any(b).(*int16)
	case *int32:
		return *ap == *any(b).(*int32)
	case *int64:
		return *ap == *any(b).(*int64)
	case *uint:
		return *ap == *any(b).(*uint)
	case *uint8:
		return *ap == *any(b).(*uint8)
	case *uint16:
		return *ap == *any(b).(*uint16)
	case *uint32:
		return *ap == *any(b).(*uint32)
	case *uint64:
		return *ap == *any(b).(*uint64)
	case *uintptr:
		return *ap == *any(b).(*uintptr)
	case *float32:
		return math.Float32bits(*ap) == math.Float32bits(*any(b).(*float32))
	case *float64:
		return math.Float64bits(*ap) == math.Float64bits(*any(b).(*float64))
	case *string:
		return *ap == *any(b).(*string)
	case *Color:
		bp := any(b).(*Color)
		return ap.meta == bp.meta && math.Float32bits(ap.r) == math.Float32bits(bp.r) && math.Float32bits(ap.g) == math.Float32bits(bp.g) && math.Float32bits(ap.b) == math.Float32bits(bp.b) && math.Float32bits(ap.a) == math.Float32bits(bp.a)
	case *NodeKey:
		return *ap == *any(b).(*NodeKey)
	case *NodeID:
		return *ap == *any(b).(*NodeID)
	case *scopeID:
		return *ap == *any(b).(*scopeID)
	default:
		return stateValueEqualSlow(a, *b)
	}
}

//go:noinline
func stateValueEqualSlow[T any](a *T, b T) bool {
	if eq := forItemEqFunc[T](); eq != nil {
		return eq(unsafe.Pointer(a), unsafe.Pointer(&b))
	}
	return safeDynamicContextEqual(any(*a), any(b))
}

// Touch bumps s's generation and wakes subscribed scopes after external
// in-place domain-model mutations without requiring any UI lock wrapper around the model.
// Safe from any goroutine.
func (s *State[T]) Touch() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.gen++
	s.notifyLocked()
}

func copySubSlice[S any](stack, src []S) []S {
	if len(src) <= len(stack) {
		return stack[:copy(stack, src)]
	}
	return append([]S(nil), src...)
}

// notifyLocked releases s.mu and dispatches coalesced wakeups to all subscribers
// using stack-allocated scratch when fan-out is <= 8.
func (s *State[T]) notifyLocked() {
	var scopeStack [8]stateScopeSub
	scopes := copySubSlice(scopeStack[:], s.scopeSubs)
	s.mu.Unlock()

	for _, sub := range scopes {
		sub.view.enqueueDirtyScopeWithTrigger(sub.scope, "State.Set")
	}
}

func (s *State[T]) attachAndGet(v *Root, scope scopeID, ptr uintptr) T {
	s.mu.Lock()
	already := false
	for _, existing := range s.scopeSubs {
		if existing.view == v && existing.scope == scope {
			already = true
			break
		}
	}
	if !already {
		s.scopeSubs = append(s.scopeSubs, stateScopeSub{view: v, scope: scope})
	}
	val := s.val
	s.mu.Unlock()
	v.registerScopeUnsub(scope, ptr, func(view *Root, sc scopeID) {
		s.detachScope(view, sc)
	})
	return val
}

func (s *State[T]) detachScope(v *Root, scope scopeID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < len(s.scopeSubs); i++ {
		if s.scopeSubs[i].view == v && s.scopeSubs[i].scope == scope {
			last := len(s.scopeSubs) - 1
			s.scopeSubs[i] = s.scopeSubs[last]
			s.scopeSubs[last] = stateScopeSub{}
			s.scopeSubs = s.scopeSubs[:last]
			return
		}
	}
}
