package collection_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestMoveItem(t *testing.T) {
	t.Parallel()
	src := []string{"a", "b", "c", "d"}

	cases := []struct {
		name     string
		from, to int
		want     []string
	}{
		{"forward", 0, 2, []string{"b", "c", "a", "d"}},
		{"backward", 3, 1, []string{"a", "d", "b", "c"}},
		{"swap_next", 1, 2, []string{"a", "c", "b", "d"}},
		{"swap_prev", 2, 1, []string{"a", "c", "b", "d"}},
		{"noop_same", 2, 2, []string{"a", "b", "c", "d"}},
		{"oob_from", -1, 1, []string{"a", "b", "c", "d"}},
		{"oob_to", 1, 9, []string{"a", "b", "c", "d"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := collection.MoveItem(src, tc.from, tc.to)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("MoveItem(%v, %d, %d) = %v, want %v", src, tc.from, tc.to, got, tc.want)
			}
			// Original slice must not be mutated.
			if !slices.Equal(src, []string{"a", "b", "c", "d"}) {
				t.Fatalf("MoveItem mutated source slice: %v", src)
			}
		})
	}
}

func TestSortableKeyboardReorderAndRovingFocus(t *testing.T) {
	t.Parallel()
	items := ui.NewState([]string{"Alpha", "Beta", "Gamma"})
	var focused string
	var alphaKey ui.NodeKey
	var moves [][2]int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cur := items.Get(c)
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.Sortable(c, cur,
				func(c *ui.Ctx, h ui.Node, it string, st collection.SortableItemState) {
					if st.Focused {
						focused = it
					}
					if it == "Alpha" {
						alphaKey = h.Key()
					}
					h.Size(ui.Px(200), ui.Px(36)).Body(func() {
						ui.Text(c, it, text.Style{Size: 13})
					})
				},
				collection.SortableOpts[string]{
					Label: "Tasks",
					OnMove: func(from, to int) {
						moves = append(moves, [2]int{from, to})
						items.Set(collection.MoveItem(items.Peek(), from, to))
					},
				},
			).Pos(10, 10)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify list & item accessibility roles.
	tree, _ := tv.Harness().AccessTree()
	var listFound bool
	itemCount := 0
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleList && tree.Nodes[i].Label == "Tasks" {
			listFound = true
		}
		if tree.Nodes[i].Role == input.RoleListItem {
			itemCount++
		}
	}
	if !listFound || itemCount != 3 {
		t.Fatalf("expected RoleList('Tasks') and 3 RoleListItem nodes, got list=%v items=%d", listFound, itemCount)
	}

	// Focus Alpha, move down with ArrowDown -> roving focus moves to Beta.
	tv.Focus(alphaKey)
	tv.StepFrame(16 * time.Millisecond)
	if focused != "Alpha" {
		t.Fatalf("focused = %q, want Alpha", focused)
	}
	tv.PressKey(input.KeyDown)
	tv.StepFrame(16 * time.Millisecond)
	if focused != "Beta" {
		t.Fatalf("after ArrowDown focused = %q, want Beta", focused)
	}

	// Alt+ArrowDown reorders Beta down from 1 -> 2.
	tv.PressKey(input.KeyDown, input.ModAlt)
	tv.StepFrame(16 * time.Millisecond)
	want := []string{"Alpha", "Gamma", "Beta"}
	if !slices.Equal(items.Peek(), want) {
		t.Fatalf("items after Alt+Down = %v, want %v", items.Peek(), want)
	}
	if focused != "Beta" {
		t.Fatalf("focus should follow moved item Beta, got %q", focused)
	}

	// Alt+ArrowDown again at bottom is a no-op.
	tv.PressKey(input.KeyDown, input.ModAlt)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(items.Peek(), want) || len(moves) != 1 {
		t.Fatalf("unexpected move at bottom bound: items=%v moves=%v", items.Peek(), moves)
	}

	// Alt+ArrowUp moves Beta back to index 1, then index 0.
	tv.PressKey(input.KeyUp, input.ModAlt)
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyUp, input.ModAlt)
	tv.StepFrame(16 * time.Millisecond)
	wantTop := []string{"Beta", "Alpha", "Gamma"}
	if !slices.Equal(items.Peek(), wantTop) {
		t.Fatalf("items after 2x Alt+Up = %v, want %v", items.Peek(), wantTop)
	}
	tv.AssertNoDevWarnings(t)
}

func TestSortableDragDropReorderAndDisabledItems(t *testing.T) {
	t.Parallel()
	type card struct {
		id       string
		title    string
		disabled bool
		meta     []string // non-comparable struct forces ItemKey
	}
	items := ui.NewState([]card{
		{id: "1", title: "One"},
		{id: "2", title: "Two"},
		{id: "3", title: "Three", disabled: true},
	})
	var seenIndicator bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cur := items.Get(c)
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.Sortable(c, cur,
				func(c *ui.Ctx, h ui.Node, it card, st collection.SortableItemState) {
					if st.DropBefore || st.DropAfter {
						seenIndicator = true
					}
					h.Size(ui.Px(200), ui.Px(40)).Body(func() {
						ui.Text(c, it.title, text.Style{Size: 13})
					})
				},
				collection.SortableOpts[card]{
					Orientation:   collection.SortableVertical,
					DragThreshold: 4,
					ItemKey:       func(it card) string { return it.id },
					ItemLabel:     func(it card) string { return it.title },
					ItemDisabled:  func(it card) bool { return it.disabled },
					OnMove: func(from, to int) {
						items.Set(collection.MoveItem(items.Peek(), from, to))
					},
				},
			).Pos(0, 0)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Item 0 ("One"): Y=[0..40), Item 1 ("Two"): Y=[40..80), Item 2 ("Three", disabled): Y=[80..120).
	// Drag "One" from Y=20 down to lower half of "Two" (Y=70), stepping a frame mid-drag to verify indicator.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 100, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 100, Y: 20, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 100, Y: 70})
	tv.StepFrame(16 * time.Millisecond)
	if !seenIndicator {
		t.Fatal("expected DropBefore/DropAfter indicator during drag")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 100, Y: 70})
	tv.StepFrame(16 * time.Millisecond)

	gotIDs := func() []string {
		s := items.Peek()
		out := make([]string, len(s))
		for i := range s {
			out[i] = s[i].id
		}
		return out
	}
	if !slices.Equal(gotIDs(), []string{"2", "1", "3"}) {
		t.Fatalf("after drag reorder got %v, want [2 1 3]", gotIDs())
	}

	// Attempt to drag disabled item "Three" (Y=100) to Y=10 -> must NOT move.
	tv.Drag(100, 100, 100, 10)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(gotIDs(), []string{"2", "1", "3"}) {
		t.Fatalf("disabled item moved: got %v, want [2 1 3]", gotIDs())
	}
	tv.AssertNoDevWarnings(t)
}

func TestSortableHorizontalExplicitHandle(t *testing.T) {
	t.Parallel()
	items := ui.NewState([]string{"A", "B", "C"})
	var focused string
	var keyA ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cur := items.Get(c)
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.Sortable(c, cur,
				func(c *ui.Ctx, h ui.Node, it string, st collection.SortableItemState) {
					if st.Focused {
						focused = it
					}
					if it == "A" {
						keyA = h.Key()
					}
					h.Size(ui.Px(80), ui.Px(40)).Body(func() {
						ui.Row(c).Size(ui.Fill, ui.Fill).Body(func() {
							// Explicit drag handle occupies the left 20px.
							st.DragHandle(ui.Box(c).Size(ui.Px(20), ui.Px(40)))
							ui.Text(c, it, text.Style{Size: 13})
						})
					})
				},
				collection.SortableOpts[string]{
					Orientation:   collection.SortableHorizontal,
					UseDragHandle: true,
					DragThreshold: 4,
					OnMove: func(from, to int) {
						items.Set(collection.MoveItem(items.Peek(), from, to))
					},
				},
			).Pos(0, 0)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Dragging item body (X=50) must NOT start drag when UseDragHandle is true.
	tv.Drag(50, 20, 220, 20)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(items.Peek(), []string{"A", "B", "C"}) {
		t.Fatalf("body drag should be ignored with UseDragHandle, got %v", items.Peek())
	}

	// Dragging explicit handle (X=10) of A to right half of B (X=140) reorders A -> 1.
	tv.Drag(10, 20, 140, 20)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(items.Peek(), []string{"B", "A", "C"}) {
		t.Fatalf("handle drag failed: got %v, want [B A C]", items.Peek())
	}

	// Keyboard Alt+ArrowRight moves A from 1 -> 2.
	tv.Focus(keyA)
	tv.StepFrame(16 * time.Millisecond)
	if focused != "A" {
		t.Fatalf("focused = %q, want A", focused)
	}
	tv.PressKey(input.KeyRight, input.ModAlt)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(items.Peek(), []string{"B", "C", "A"}) {
		t.Fatalf("after Alt+Right got %v, want [B C A]", items.Peek())
	}
	tv.AssertNoDevWarnings(t)
}

func TestSortableSingleRootInGrid(t *testing.T) {
	t.Parallel()
	items := ui.NewState([]string{"A", "B"})

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Grid(c).GridCols(ui.TrackFixed(120), ui.TrackFixed(120)).Size(ui.Px(240), ui.Px(100)).Body(func() {
			collection.Sortable(c, items.Get(c), func(c *ui.Ctx, h ui.Node, item string, _ collection.SortableItemState) {
				h.Size(ui.Px(120), ui.Px(24))
			}, collection.SortableOpts[string]{TestID: "grid-sortable"}).Size(ui.Px(120), ui.Px(48))
			ui.Box(c).Size(ui.Px(120), ui.Px(48)).TestID("grid-sibling")
		})
	}, uitest.TestRootOpts{Width: 260, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	sib := tv.MustFindByTestID(t, "grid-sibling")
	if sib.Bounds.X < 119 || sib.Bounds.Y > 1 {
		t.Fatalf("expected sibling in column 2 row 1 (no stray sibling nodeScope), got bounds=%+v", sib.Bounds)
	}
	tv.AssertNoDevWarnings(t)
}
