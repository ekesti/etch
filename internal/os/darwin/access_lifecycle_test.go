//go:build darwin && !ios

package darwin

import (
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var (
	accessClassTestOnce sync.Once
	accessNoteTestOnce  sync.Once
	accessNoteTestCall  uintptr
	accessNoteTestHook  func(id)
)

// A native accessibility notification can synchronously call back into Etch.
// Keep one callback for its ABI, rather than leaking one per test or element.
func observeAccessNotes(t *testing.T, hook func(id)) {
	t.Helper()
	loadAccess()
	accessNoteTestOnce.Do(func() {
		accessNoteTestCall = purego.NewCallback(func(obj, _ uintptr) {
			if accessNoteTestHook != nil {
				accessNoteTestHook(id(obj))
			}
		})
	})
	previous := postAccessNote
	postAccessNote, accessNoteTestHook = accessNoteTestCall, hook
	t.Cleanup(func() { postAccessNote, accessNoteTestHook = previous, nil })
}

func accessFixture(t testing.TB) *surface {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	load()
	accessClassTestOnce.Do(registerAccessClass)
	b := &Backend{byAccess: map[id]*accessElement{}}
	s := &surface{w: &window{b: b}}
	withPool(func() { s.view = send(send(class("NSView"), "alloc"), "init") })
	previous := theBackend
	theBackend = b
	t.Cleanup(func() {
		withPool(func() {
			s.w.closed = true
			s.destroyAccess()
			release(s.view)
		})
		theBackend = previous
	})
	return s
}

func accessPair(child uint64) *driver.AccessTree {
	return &driver.AccessTree{Nodes: []driver.AccessNode{
		{ID: 1, Parent: -1, Role: driver.RoleGroup},
		{ID: child, Parent: 0, Role: driver.RoleButton, Label: "Button"},
	}}
}

func TestAccessibilityNotificationQueuesLatestTree(t *testing.T) {
	s := accessFixture(t)
	s.UpdateAccessibility(accessPair(2))
	removed, root := s.elements[2].obj, s.elements[1].obj
	called := false
	latest := accessPair(5)
	latest.Nodes[0].Controls = []uint64{5}
	observeAccessNotes(t, func(obj id) {
		if obj == removed && !called {
			called = true
			s.UpdateAccessibility(accessPair(4))
			s.UpdateAccessibility(latest)
		}
	})
	// Removing node 2 posts AXUIElementDestroyed. A nested update used to
	// remove node 3 from the outer transaction and panic at el.linked.
	s.UpdateAccessibility(accessPair(3))
	if !called || len(s.elements) != 2 || s.elements[5] == nil || s.elements[3] != nil || s.elements[4] != nil {
		t.Fatal("nested updates did not settle on the latest complete tree")
	}
	if len(s.access.Nodes) != 2 || s.access.Nodes[1].ID != 5 || s.updating {
		t.Fatal("the published accessibility tree does not match its native elements")
	}
	if links := s.elements[1].linked; s.elements[1].obj != root || len(links) != 1 || links[0] != s.elements[5].obj || len(s.w.b.byAccess) != 2 {
		t.Fatal("the latest tree lost its control links or leaked retired native elements")
	}
}

func TestAccessibilityNotificationCanDestroySurface(t *testing.T) {
	s := accessFixture(t)
	s.UpdateAccessibility(accessPair(2))
	removed := s.elements[2].obj
	called := false
	observeAccessNotes(t, func(obj id) {
		if obj == removed && !called {
			called = true
			s.UpdateAccessibility(accessPair(4))
			s.w.closed = true
			s.destroyAccess()
		}
	})
	s.UpdateAccessibility(accessPair(3))
	if !called || len(s.elements) != 0 || len(s.w.b.byAccess) != 0 || s.topLevel != 0 || len(s.access.Nodes) != 0 || s.updating {
		t.Fatal("surface destruction left accessibility objects or resumed a stale update")
	}
	// A late frame cannot resurrect a destroyed surface's native elements.
	s.UpdateAccessibility(accessPair(4))
	if len(s.elements) != 0 {
		t.Fatal("late update resurrected destroyed accessibility elements")
	}
}

func TestAccessibilityDestroyNotificationIsReentrant(t *testing.T) {
	s := accessFixture(t)
	s.UpdateAccessibility(accessPair(2))
	calls := 0
	observeAccessNotes(t, func(obj id) {
		calls++
		s.destroyAccess()
		s.UpdateAccessibility(accessPair(3))
	})
	s.destroyAccess()
	if calls != 2 || len(s.elements) != 0 || len(s.w.b.byAccess) != 0 || s.topLevel != 0 || len(s.access.Nodes) != 0 {
		t.Fatal("recursive destruction released an element twice or allowed it to be recreated")
	}
}

type accessEventHandler struct {
	driver.WindowHandler
	events []driver.SurfaceEventKind
}

func (h *accessEventHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	h.events = append(h.events, ev.Kind)
	return driver.OutcomeIgnored
}

func TestAccessibilityLeaseRetiresAndReactivates(t *testing.T) {
	s := accessFixture(t)
	h := &accessEventHandler{}
	s.w.h = h
	now := time.Unix(1_700_000_000, 0)
	s.accessNow = func() time.Time { return now }
	s.accessVoiceOver = func() bool { return false }

	s.accessRequested()
	s.UpdateAccessibility(accessPair(2))
	if !s.accessOn || len(s.elements) != 2 || !slices.Equal(h.events, []driver.SurfaceEventKind{driver.AccessibilityOn}) {
		t.Fatalf("unexpected initial AX state: on=%v elems=%d events=%v", s.accessOn, len(s.elements), h.events)
	}

	// Reading an element refreshes the lease before accessLeaseTTL expires.
	now = now.Add(accessLeaseTTL - time.Second)
	if el := s.w.b.accessElementOf(s.elements[2].obj); el == nil {
		t.Fatal("expected element to resolve while lease is active")
	}
	now = now.Add(accessLeaseTTL - time.Second)
	if s.maybeRetireAccess() || !s.accessOn {
		t.Fatal("accessibility retired while within refreshed query lease")
	}

	// Once quiet past accessLeaseTTL, the bridge tears down and emits AccessibilityOff.
	now = now.Add(time.Second)
	if !s.maybeRetireAccess() || s.accessOn || s.accessDead {
		t.Fatalf("expected accessibility lease retirement without permanent death: on=%v dead=%v", s.accessOn, s.accessDead)
	}
	if len(s.elements) != 0 || len(s.w.b.byAccess) != 0 || s.topLevel != 0 {
		t.Fatalf("retired lease left native elements or topLevel alive: elems=%d byAccess=%d top=%v", len(s.elements), len(s.w.b.byAccess), s.topLevel)
	}

	// A subsequent AT query cleanly reactivates accessibility.
	s.accessRequested()
	s.UpdateAccessibility(accessPair(3))
	want := []driver.SurfaceEventKind{driver.AccessibilityOn, driver.AccessibilityOff, driver.AccessibilityOn}
	if !slices.Equal(h.events, want) || !s.accessOn || s.elements[3] == nil {
		t.Fatalf("reactivation mismatch: events=%v want=%v on=%v", h.events, want, s.accessOn)
	}
}

func TestAccessibilityVoiceOverKeepsBridgeActive(t *testing.T) {
	s := accessFixture(t)
	h := &accessEventHandler{}
	s.w.h = h
	now := time.Unix(1_700_000_000, 0)
	s.accessNow = func() time.Time { return now }
	s.accessVoiceOver = func() bool { return true }

	s.accessRequested()
	s.UpdateAccessibility(accessPair(2))
	now = now.Add(10 * accessLeaseTTL)
	if s.maybeRetireAccess() || !s.accessOn || len(s.elements) != 2 {
		t.Fatalf("VoiceOver active should prevent lease retirement: on=%v elems=%d events=%v", s.accessOn, len(s.elements), h.events)
	}
}

func TestAccessibilityTopLevelUnchangedReusesArray(t *testing.T) {
	s := accessFixture(t)
	s.UpdateAccessibility(accessPair(2))
	firstTop := s.topLevel
	if firstTop == 0 {
		t.Fatal("expected topLevel array after initial update")
	}
	tree2 := accessPair(2)
	tree2.Nodes[1].Label = "Updated"
	s.UpdateAccessibility(tree2)
	if s.topLevel != firstTop {
		t.Fatalf("topLevel array recreated when top-level IDs did not change: %v -> %v", firstTop, s.topLevel)
	}
}

func TestAccessibilityDeltaNativePatch(t *testing.T) {
	s := accessFixture(t)
	var d driver.DeltaAccessSurface = s
	d.ApplyAccessibilityDelta(&driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 1, ParentID: 0, Role: driver.RoleGroup, Label: "Root"},
			{ID: 2, ParentID: 1, Role: driver.RoleButton, Label: "Save", TestID: "btn-save"},
		},
	})
	if el := s.elements[2]; el == nil || el.node.TestID != "btn-save" {
		t.Fatalf("unexpected node 2 after initial delta: %+v", el)
	}
	obj2 := s.elements[2].obj
	d.ApplyAccessibilityDelta(&driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 2, ParentID: 1, Role: driver.RoleButton, Label: "Saved", TestID: "btn-save"},
		},
		SetFocus: true,
		Focus:    2,
	})
	if s.elements[2] == nil || s.elements[2].obj != obj2 || s.elements[2].node.Label != "Saved" || s.access.Focus != 2 {
		t.Fatalf("incremental delta did not reuse element or update label/focus")
	}
}

func TestAccessibilityDeltaInPlaceFastPath(t *testing.T) {
	s := accessFixture(t)
	var d driver.DeltaAccessSurface = s

	const count = 2000
	initNodes := make([]driver.AccessNode, count)
	initNodes[0] = driver.AccessNode{ID: 1, Parent: -1, Role: driver.RoleGroup, Label: "Root"}
	for i := 1; i < count; i++ {
		initNodes[i] = driver.AccessNode{
			ID:       uint64(i + 1),
			ParentID: 1,
			Role:     driver.RoleTextField,
			Label:    "Item",
			Value:    "v0",
			Bounds:   driver.RectF{X: 8, Y: float64(i * 24), W: 200, H: 20},
		}
	}
	d.ApplyAccessibilityDelta(&driver.AccessDelta{Upserts: initNodes})
	if len(s.access.Nodes) != count || s.elements[1000] == nil {
		t.Fatalf("unexpected initial tree size=%d el1000=%v", len(s.access.Nodes), s.elements[1000])
	}

	slicePtr := &s.access.Nodes[0]
	el1000 := s.elements[1000]
	obj1000 := el1000.obj
	idx1000 := el1000.treeIdx

	var noteCount int
	var reentered bool
	observeAccessNotes(t, func(obj id) {
		if obj == obj1000 {
			noteCount++
		}
	})

	// Single-leaf non-structural update must patch in place without cloning s.access.Nodes.
	d.ApplyAccessibilityDelta(&driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{
				ID:       1000,
				ParentID: 1,
				Role:     driver.RoleTextField,
				Label:    "ItemUpdated",
				Value:    "v1",
				Bounds:   driver.RectF{X: 8, Y: 999 * 24, W: 240, H: 22},
			},
		},
		SetFocus: true,
		Focus:    1000,
	})
	if &s.access.Nodes[0] != slicePtr {
		t.Fatal("in-place fast path reallocated s.access.Nodes slice")
	}
	if s.elements[1000] != el1000 || el1000.obj != obj1000 {
		t.Fatal("in-place fast path did not reuse native element")
	}
	if el1000.node.Value != "v1" || s.access.Nodes[idx1000].Value != "v1" || s.access.Nodes[idx1000].Label != "ItemUpdated" || s.access.Focus != 1000 {
		t.Fatalf("in-place fast path left stale state: node=%+v treeNode=%+v focus=%d", el1000.node, s.access.Nodes[idx1000], s.access.Focus)
	}
	if noteCount < 2 {
		t.Fatalf("expected AXValueChanged + AXFocusedUIElementChanged notifications, got %d", noteCount)
	}

	// Reentrant delta inside a notification must queue to accessPending and settle cleanly.
	observeAccessNotes(t, func(obj id) {
		if obj == obj1000 && !reentered {
			reentered = true
			d.ApplyAccessibilityDelta(&driver.AccessDelta{
				Upserts: []driver.AccessNode{
					{ID: 2001, ParentID: 1, Role: driver.RoleButton, Label: "Nested"},
				},
			})
		}
	})
	d.ApplyAccessibilityDelta(&driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 1000, ParentID: 1, Role: driver.RoleTextField, Label: "ItemUpdated", Value: "v2"},
		},
	})
	if !reentered || s.updating || len(s.access.Nodes) != count+1 || s.elements[2001] == nil || s.elements[2001].node.Label != "Nested" {
		t.Fatalf("reentrant delta during in-place patch did not settle: reentered=%v updating=%v len=%d el2001=%v",
			reentered, s.updating, len(s.access.Nodes), s.elements[2001])
	}

	// Structural removal/role change must fall back cleanly to UpdateAccessibility.
	d.ApplyAccessibilityDelta(&driver.AccessDelta{
		Removes: []uint64{2001},
		Upserts: []driver.AccessNode{
			{ID: 1000, ParentID: 1, Role: driver.RoleButton, Label: "ChangedRole"},
		},
	})
	if len(s.access.Nodes) != count || s.elements[2001] != nil || s.elements[1000].node.Role != driver.RoleButton {
		t.Fatalf("structural fallback failed: len=%d el2001=%v role=%v", len(s.access.Nodes), s.elements[2001], s.elements[1000].node.Role)
	}

	// Verify O(1) allocations on a 2,000-node tree for repeated single-node patch.
	observeAccessNotes(t, nil)
	patchDelta := driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 500, ParentID: 1, Role: driver.RoleTextField, Label: "Item", Value: "steady", Bounds: driver.RectF{X: 8, Y: 499 * 24, W: 200, H: 20}},
		},
	}
	d.ApplyAccessibilityDelta(&patchDelta)
	allocs := testing.AllocsPerRun(50, func() {
		patchDelta.Upserts[0].Bounds.W = 201
		d.ApplyAccessibilityDelta(&patchDelta)
		patchDelta.Upserts[0].Bounds.W = 200
		d.ApplyAccessibilityDelta(&patchDelta)
	})
	if allocs >= 20 {
		t.Fatalf("expected O(1) allocs (<20) for single-node delta patch on %d nodes, got %.1f", count, allocs)
	}
}

// TestAccessibilityCommitsBeforeNotifications verifies DARWIN-06:
// s.access (focus, bounds, and delta base) is committed before posting
// AXUIElementDestroyed and all subsequent AX notifications so VoiceOver
// re-entrancy sees committed state and re-entrant deltas never roll back.
func TestAccessibilityCommitsBeforeNotifications(t *testing.T) {
	s := accessFixture(t)
	var d driver.DeltaAccessSurface = s

	initial := &driver.AccessTree{
		Focus: 2,
		Nodes: []driver.AccessNode{
			{ID: 1, Parent: -1, Role: driver.RoleGroup, Bounds: driver.RectF{X: 0, Y: 0, W: 300, H: 200}},
			{ID: 2, Parent: 0, Role: driver.RoleButton, Label: "Old", Bounds: driver.RectF{X: 10, Y: 10, W: 50, H: 20}},
			{ID: 3, Parent: 0, Role: driver.RoleButton, Label: "New", Bounds: driver.RectF{X: 10, Y: 40, W: 50, H: 20}},
		},
	}
	s.UpdateAccessibility(initial)
	removedObj := s.elements[2].obj
	focusObj := s.elements[3].obj

	var sawDestroy, sawFocus bool
	var destroyFocusFocused, focusNoteFocused bool
	var destroyHitObj id
	observeAccessNotes(t, func(obj id) {
		if obj == removedObj && !sawDestroy {
			sawDestroy = true
			destroyFocusFocused = sendBool(focusObj, "isAccessibilityFocused")
			destroyHitObj = s.accessAt(115, 65)
			// Re-entrant delta during AXUIElementDestroyed must apply against
			// the newly committed tree (keeping node 3's updated bounds and
			// omitting removed node 2), never rolling back to the old tree.
			d.ApplyAccessibilityDelta(&driver.AccessDelta{
				Upserts: []driver.AccessNode{
					{ID: 4, ParentID: 1, Role: driver.RoleButton, Label: "Reentered", Bounds: driver.RectF{X: 10, Y: 120, W: 80, H: 24}},
				},
			})
		} else if obj == focusObj && !sawFocus {
			sawFocus = true
			focusNoteFocused = sendBool(focusObj, "isAccessibilityFocused")
		}
	})

	updated := &driver.AccessTree{
		Focus: 3,
		Nodes: []driver.AccessNode{
			{ID: 1, Parent: -1, Role: driver.RoleGroup, Bounds: driver.RectF{X: 0, Y: 0, W: 300, H: 200}},
			{ID: 3, Parent: 0, Role: driver.RoleButton, Label: "NewMoved", Bounds: driver.RectF{X: 100, Y: 50, W: 80, H: 30}},
		},
	}
	s.UpdateAccessibility(updated)

	if !sawDestroy || !destroyFocusFocused || destroyHitObj != focusObj {
		t.Fatalf("AXUIElementDestroyed re-entrancy saw stale state: saw=%v focused=%v hit=%v want=%v",
			sawDestroy, destroyFocusFocused, destroyHitObj, focusObj)
	}
	if !sawFocus || !focusNoteFocused {
		t.Fatalf("AXFocusedUIElementChanged re-entrancy saw unfocused target: saw=%v focused=%v", sawFocus, focusNoteFocused)
	}
	if s.updating || s.access.Focus != 3 || s.elements[2] != nil || s.elements[3] == nil || s.elements[4] == nil {
		t.Fatalf("re-entrant delta rolled back or lost state: updating=%v focus=%d el2=%v el3=%v el4=%v",
			s.updating, s.access.Focus, s.elements[2], s.elements[3], s.elements[4])
	}
	if s.elements[3].node.Label != "NewMoved" || s.elements[3].node.Bounds.X != 100 {
		t.Fatalf("re-entrant delta rolled back node 3 update: %+v", s.elements[3].node)
	}
}

// TestAccessibilityDeltaTopLevelParentIDResolution verifies Gate G-08d
// (darwin/access.go:758 / SHELL-MISS-01): delta upserts resolve strictly by
// ParentID so top-level upserts with zero-initialized Parent=0 do not match
// prev.Nodes[0].
func TestAccessibilityDeltaTopLevelParentIDResolution(t *testing.T) {
	s := accessFixture(t)
	var d driver.DeltaAccessSurface = s

	s.UpdateAccessibility(&driver.AccessTree{
		Nodes: []driver.AccessNode{
			{ID: 1, Parent: -1, Role: driver.RoleGroup, Label: "Root1"},
			{ID: 2, Parent: -1, Role: driver.RoleGroup, Label: "Root2"},
			{ID: 3, Parent: 0, Role: driver.RoleButton, Label: "ChildOf1"},
		},
	})
	slicePtr := &s.access.Nodes[0]

	// Patching a non-first top-level node with ParentID=0 (Parent zero-valued)
	// must stay top-level and hit the in-place fast path.
	d.ApplyAccessibilityDelta(&driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 2, ParentID: 0, Role: driver.RoleGroup, Label: "Root2Updated"},
		},
	})
	if &s.access.Nodes[0] != slicePtr {
		t.Fatal("patching top-level node 2 missed the in-place fast path")
	}
	if s.access.Nodes[1].Parent != -1 || s.access.Nodes[1].ParentID != 0 || s.elements[2].parent != s.view {
		t.Fatalf("top-level node 2 was reparented: node=%+v parent=%v view=%v",
			s.access.Nodes[1], s.elements[2].parent, s.view)
	}

	// Promoting node 3 from parent 1 to top-level (ParentID=0, zero Parent)
	// must not falsely match old parent 1 in tryPatchAccessibilityDelta.
	promoteDelta := &driver.AccessDelta{
		Upserts: []driver.AccessNode{
			{ID: 3, ParentID: 0, Role: driver.RoleButton, Label: "Promoted"},
		},
	}
	if s.tryPatchAccessibilityDelta(promoteDelta) {
		t.Fatal("tryPatchAccessibilityDelta falsely matched zero-valued Parent=0 to prev.Nodes[0]")
	}
	// With explicit Parent=-1 (compatible with pre-G-08s access_wire.go),
	// full ApplyAccessibilityDelta promotes node 3 to top-level.
	promoteDelta.Upserts[0].Parent = -1
	d.ApplyAccessibilityDelta(promoteDelta)
	if s.elements[3].parent != s.view {
		t.Fatalf("promoted node 3 stayed attached to old parent: parent=%v want view=%v",
			s.elements[3].parent, s.view)
	}
}

// TestAccessibilityDetachBreaksCyclicRetains verifies DARWIN-15 Part 1:
// strong ObjC properties (linked UI elements, children, parent) are cleared
// after AXUIElementDestroyed in both pruning and releaseAccessTree.
func TestAccessibilityDetachBreaksCyclicRetains(t *testing.T) {
	s := accessFixture(t)
	cyclicTree := func() *driver.AccessTree {
		return &driver.AccessTree{
			Nodes: []driver.AccessNode{
				{ID: 1, Parent: -1, Role: driver.RoleGroup},
				{ID: 2, Parent: 0, Role: driver.RoleButton, Label: "A", Controls: []uint64{3}},
				{ID: 3, Parent: 0, Role: driver.RoleButton, Label: "B", Controls: []uint64{2}},
			},
		}
	}

	// Case 1: pruning loop in updateAccessibility.
	withPool(func() {
		s.UpdateAccessibility(cyclicTree())
		obj2 := retain(s.elements[2].obj)
		obj3 := retain(s.elements[3].obj)
		defer release(obj2)
		defer release(obj3)

		parentAliveAtDestroy := false
		observeAccessNotes(t, func(obj id) {
			if obj == obj2 {
				parentAliveAtDestroy = send(obj2, "accessibilityParent") != 0
			}
		})

		s.UpdateAccessibility(&driver.AccessTree{
			Nodes: []driver.AccessNode{
				{ID: 1, Parent: -1, Role: driver.RoleGroup},
			},
		})
		if !parentAliveAtDestroy {
			t.Fatal("accessibilityParent was cleared before AXUIElementDestroyed fired")
		}
		for name, obj := range map[string]id{"obj2": obj2, "obj3": obj3} {
			if len(arrayItems(send(obj, "accessibilityLinkedUIElements"))) != 0 {
				t.Fatalf("%s retained accessibilityLinkedUIElements after pruning", name)
			}
			if send(obj, "accessibilityParent") != 0 {
				t.Fatalf("%s retained accessibilityParent after pruning", name)
			}
		}
	})

	// Case 2: releaseAccessTree via destroyAccess.
	withPool(func() {
		s.UpdateAccessibility(cyclicTree())
		obj2 := retain(s.elements[2].obj)
		obj3 := retain(s.elements[3].obj)
		defer release(obj2)
		defer release(obj3)

		observeAccessNotes(t, nil)
		s.destroyAccess()
		for name, obj := range map[string]id{"obj2": obj2, "obj3": obj3} {
			if len(arrayItems(send(obj, "accessibilityLinkedUIElements"))) != 0 {
				t.Fatalf("%s retained accessibilityLinkedUIElements after destroyAccess", name)
			}
			if send(obj, "accessibilityParent") != 0 {
				t.Fatalf("%s retained accessibilityParent after destroyAccess", name)
			}
		}
	})
}

// TestAccessibilityCellAttributeResponse verifies DARWIN-15 Part 2:
// table cells return their column header only for AXColumnHeaderUIElements,
// never for AXSelectedCells or AXSelectedRows.
func TestAccessibilityCellAttributeResponse(t *testing.T) {
	s := accessFixture(t)
	withPool(func() {
		s.UpdateAccessibility(&driver.AccessTree{
			Nodes: []driver.AccessNode{
				{ID: 1, Parent: -1, Role: driver.RoleTable, Label: "Grid"},
				{ID: 2, Parent: 0, Role: driver.RoleRow},
				{ID: 3, Parent: 1, Role: driver.RoleColumnHeader, Label: "Name"},
				{ID: 4, Parent: 0, Role: driver.RoleRow, RowIndex: 1},
				{ID: 5, Parent: 3, Role: driver.RoleCell, Label: "Alice"},
			},
		})
		cellObj := s.elements[5].obj
		hdrObj := s.elements[3].obj

		headers := arrayItems(send(cellObj, "accessibilityAttributeValue:", uintptr(nsString("AXColumnHeaderUIElements"))))
		if len(headers) != 1 || headers[0] != hdrObj {
			t.Fatalf("AXColumnHeaderUIElements on cell = %v, want [%v]", headers, hdrObj)
		}
		for _, attr := range []string{"AXSelectedCells", "AXSelectedRows"} {
			if got := send(cellObj, "accessibilityAttributeValue:", uintptr(nsString(attr))); got != 0 {
				t.Fatalf("%s on cell returned %v, want nil (0)", attr, got)
			}
		}
	})
}

var testNullFontOnce sync.Once

// TestAccessFontDictGuardsNilFontNames verifies DARWIN-15 Part 3:
// nullable NSFont familyName/displayName properties returning nil must not
// throw NSInvalidArgumentException when building the AXFont dictionary.
func TestAccessFontDictGuardsNilFontNames(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	load()
	testNullFontOnce.Do(func() {
		classDef("EtchTestNullFont", "NSObject", nil, []objc.MethodDef{
			method("fontName", func(self id, _ objc.SEL) id { return nsString("TestFont-Regular") }),
			method("familyName", func(self id, _ objc.SEL) id { return 0 }),
			method("displayName", func(self id, _ objc.SEL) id { return 0 }),
		})
	})
	withPool(func() {
		font := autorelease(send(send(class("EtchTestNullFont"), "alloc"), "init"))
		d := accessFontDict(font, 15)
		if got := goString(send(d, "objectForKey:", uintptr(nsString("AXFontName")))); got != "TestFont-Regular" {
			t.Fatalf("AXFontName = %q, want TestFont-Regular", got)
		}
		if send(d, "objectForKey:", uintptr(nsString("AXFontFamily"))) != 0 {
			t.Fatal("AXFontFamily should be omitted when familyName is nil")
		}
		if send(d, "objectForKey:", uintptr(nsString("AXVisibleName"))) != 0 {
			t.Fatal("AXVisibleName should be omitted when displayName is nil")
		}
		if sz := msgFloat(send(d, "objectForKey:", uintptr(nsString("AXFontSize"))), sel("doubleValue")); sz != 15 {
			t.Fatalf("AXFontSize = %v, want 15", sz)
		}
	})
}
