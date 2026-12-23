package nav

import (
	"fmt"
	"reflect"

	"ekesti.dev/etch/kit/focus"
)

// itemEq resolves item identity for generic nav widgets whose item type T may
// be non-comparable. comparable is computed once per widget instance (in the
// ui.Use controller) so no reflection runs per item or per frame.
type itemEq[T any] struct {
	key        func(T) string
	comparable bool
}

// itemComparable reports whether T can be safely compared with == at runtime
// (rejecting interfaces and structs containing interface fields); call once per controller.
func itemComparable[T any]() bool {
	return focus.IsStrictlyComparable[T]()
}

// itemStableKey is a comparable ui.Key value built from ItemKey (or the item
// itself when comparable) plus a duplicate occurrence counter so identical keys
// never trigger duplicate_key reconciliation warnings.
type itemStableKey struct {
	str  string
	val  any
	hasS bool
	dup  int
}

func (e itemEq[T]) keyFor(item T, seenStr map[string]int, seenAny map[any]int) itemStableKey {
	if e.key != nil {
		s := e.key(item)
		occ := seenStr[s]
		seenStr[s] = occ + 1
		return itemStableKey{str: s, hasS: true, dup: occ}
	}
	v := any(item)
	occ := seenAny[v]
	seenAny[v] = occ + 1
	return itemStableKey{val: v, dup: occ}
}

func (e itemEq[T]) keyAt(items []T, idx int) itemStableKey {
	item := items[idx]
	if e.key != nil {
		s := e.key(item)
		occ := 0
		for i := 0; i < idx; i++ {
			if e.key(items[i]) == s {
				occ++
			}
		}
		return itemStableKey{str: s, hasS: true, dup: occ}
	}
	v := any(item)
	occ := 0
	for i := 0; i < idx; i++ {
		if any(items[i]) == v {
			occ++
		}
	}
	return itemStableKey{val: v, dup: occ}
}

// check panics with a descriptive message when T is not comparable and no
// ItemKey was supplied.
func (e itemEq[T]) check(widget, optsField string) {
	if e.key == nil && !e.comparable {
		panic(fmt.Sprintf("nav.%s: T=%v is not comparable; set %s.ItemKey", widget, reflect.TypeFor[T](), optsField))
	}
}

func (e itemEq[T]) equal(a, b T) bool {
	if e.key != nil {
		return e.key(a) == e.key(b)
	}
	return any(a) == any(b)
}

func (e itemEq[T]) indexOf(items []T, target T) int {
	if e.key != nil {
		k := e.key(target)
		for i := range items {
			if e.key(items[i]) == k {
				return i
			}
		}
		return -1
	}
	for i := range items {
		if any(items[i]) == any(target) {
			return i
		}
	}
	return -1
}
