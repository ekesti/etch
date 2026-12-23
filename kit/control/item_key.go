package control

import (
	"fmt"
	"reflect"

	"ekesti.dev/etch/kit/focus"
)

// itemMatcher compares items of a [T any] control. ItemKey wins when set;
// otherwise a strictly comparable T uses ==. The comparability decision is
// made once per controller (see itemComparable) and cached, never per item per frame.
type itemMatcher[T any] struct {
	key        func(T) string
	comparable bool
}

// itemComparable reports whether T can be safely compared with == at runtime
// (rejecting interfaces and structs containing interface fields). It panics
// when T is not strictly comparable and no ItemKey is supplied, naming the
// control and option to set.
func itemComparable[T any](control string, hasKey bool) bool {
	ok := focus.IsStrictlyComparable[T]()
	if !ok && !hasKey {
		panic(fmt.Sprintf("control.%s: item type %v is not comparable; set ItemKey", control, reflect.TypeFor[T]()))
	}
	return ok
}

// itemStableKey is a comparable ui.Key derived from ItemKey (or the item value
// when strictly comparable) plus a duplicate occurrence counter so identical
// keys never trigger duplicate_key warnings.
type itemStableKey struct {
	str  string
	val  any
	hasS bool
	dup  int
}

func (m itemMatcher[T]) keyFor(item T, seenStr map[string]int, seenAny map[any]int) itemStableKey {
	if m.key != nil {
		s := m.key(item)
		occ := seenStr[s]
		seenStr[s] = occ + 1
		return itemStableKey{str: s, hasS: true, dup: occ}
	}
	v := any(item)
	occ := seenAny[v]
	seenAny[v] = occ + 1
	return itemStableKey{val: v, dup: occ}
}

func (m itemMatcher[T]) equal(a, b T) bool {
	if m.key != nil {
		return m.key(a) == m.key(b)
	}
	if m.comparable {
		return any(a) == any(b)
	}
	return false
}

func (m itemMatcher[T]) index(items []T, v T) int {
	for i := range items {
		if m.equal(items[i], v) {
			return i
		}
	}
	return -1
}
