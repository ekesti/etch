package collection

import "ekesti.dev/etch/ui"

// refMountSlot tracks one realized item/cell Ref in a collection map and evicts it
// strictly on scope unmount so mounted-ref maps stay bounded to the viewport window
// and never retain dead refs that poison keyboard focus restoration.
type refMountSlot[K comparable] struct {
	m   map[K]*ui.Ref
	key K
	ref *ui.Ref
}

func (s *refMountSlot[K]) Dispose() {
	if s.m != nil && s.m[s.key] == s.ref {
		delete(s.m, s.key)
	}
}

func trackMountedRef[K comparable](c *ui.Ctx, m map[K]*ui.Ref, key K, ref *ui.Ref) {
	if m == nil || ref == nil {
		return
	}
	m[key] = ref
	slot := ui.Use[refMountSlot[K]](c)
	if slot.m != nil && (slot.key != key || slot.ref != ref) {
		if slot.m[slot.key] == slot.ref {
			delete(slot.m, slot.key)
		}
	}
	slot.m = m
	slot.key = key
	slot.ref = ref
}

// mapCleanupSlot removes a key from a map strictly on scope unmount (or key change)
// so auxiliary per-item caches like Sortable.itemRects do not leak removed entries.
type mapCleanupSlot[K comparable, V any] struct {
	m   map[K]V
	key K
}

func (s *mapCleanupSlot[K, V]) Dispose() {
	if s.m != nil {
		delete(s.m, s.key)
	}
}

func trackMapCleanup[K comparable, V any](c *ui.Ctx, m map[K]V, key K) {
	if m == nil {
		return
	}
	slot := ui.Use[mapCleanupSlot[K, V]](c)
	if slot.m != nil && slot.key != key {
		delete(slot.m, slot.key)
	}
	slot.m = m
	slot.key = key
}
