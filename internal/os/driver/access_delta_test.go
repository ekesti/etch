package driver

import (
	"reflect"
	"slices"
	"testing"
)

func TestAccessDeltaApply(t *testing.T) {
	initial := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 1, ParentID: 0, Role: RoleGroup, Label: "Root"},
			{ID: 2, ParentID: 1, Role: RoleButton, Label: "Save"},
			{ID: 3, ParentID: 1, Role: RoleButton, Label: "Cancel"},
		},
		SetFocus: true,
		Focus:    2,
	}).Apply(nil)

	if len(initial.Nodes) != 3 || initial.Nodes[0].Parent != -1 || initial.Nodes[1].Parent != 0 || initial.Nodes[2].Parent != 0 || initial.Focus != 2 {
		t.Fatalf("unexpected initial tree: %+v", initial)
	}

	// Update label on node 2 and insert node 4 under node 2.
	updated := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 4, ParentID: 2, Role: RoleText, Label: "Badge"},
			{ID: 2, ParentID: 1, Role: RoleButton, Label: "Saved"},
		},
		Announcements: []string{"Saved"},
	}).Apply(initial)

	if len(updated.Nodes) != 4 || updated.Nodes[1].Label != "Saved" || updated.Nodes[3].Parent != 1 || updated.Focus != 2 {
		t.Fatalf("unexpected updated tree: %+v", updated)
	}
	if !slices.Equal(updated.Announcements, []string{"Saved"}) {
		t.Fatalf("unexpected announcements: %v", updated.Announcements)
	}

	// Removing node 2 cascades to descendant node 4 and clears stale focus.
	pruned := (&AccessDelta{
		Removes: []uint64{2},
	}).Apply(updated)

	if len(pruned.Nodes) != 2 || pruned.Nodes[0].ID != 1 || pruned.Nodes[1].ID != 3 || pruned.Focus != 0 {
		t.Fatalf("unexpected pruned tree: %+v", pruned)
	}
}

func assertValidAccessTree(t *testing.T, tree *AccessTree) {
	t.Helper()
	if tree == nil {
		t.Fatal("nil AccessTree")
	}
	for i, n := range tree.Nodes {
		if n.Parent >= i || n.Parent < -1 {
			t.Fatalf("node[%d] (ID=%d ParentID=%d) has invalid Parent=%d (must be -1 or < %d)", i, n.ID, n.ParentID, n.Parent, i)
		}
		// Walk parent chain to prove acyclicity.
		seen := make(map[int]bool)
		for p := n.Parent; p >= 0; p = tree.Nodes[p].Parent {
			if seen[p] {
				t.Fatalf("live Parent cycle detected starting at node[%d] ID=%d", i, n.ID)
			}
			seen[p] = true
		}
	}
}

func TestAccessDeltaApplyBreaksCycles(t *testing.T) {
	cyclic := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 1, ParentID: 2, Role: RoleGroup, Label: "A"},
			{ID: 2, ParentID: 1, Role: RoleGroup, Label: "B"},
			{ID: 3, ParentID: 0, Role: RoleButton, Label: "OK"},
		},
	}).Apply(nil)
	if len(cyclic.Nodes) != 3 {
		t.Fatalf("cyclic Apply returned %d nodes, want 3", len(cyclic.Nodes))
	}
	assertValidAccessTree(t, cyclic)

	// Self-cycle must also be broken cleanly into a top-level node.
	selfCyclic := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 10, ParentID: 10, Role: RoleGroup, Label: "Self"},
		},
	}).Apply(nil)
	if len(selfCyclic.Nodes) != 1 || selfCyclic.Nodes[0].Parent != -1 || selfCyclic.Nodes[0].ParentID != 0 {
		t.Fatalf("self-cyclic Apply = %+v, want single top-level node with Parent=-1 ParentID=0", selfCyclic.Nodes)
	}
	assertValidAccessTree(t, selfCyclic)

	// Dangling ParentID referencing an absent node must resolve Parent=-1 while preserving ParentID.
	dangling := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 21, ParentID: 20, Role: RoleButton, Label: "Child"},
			{ID: 20, ParentID: 999, Role: RoleGroup, Label: "OrphanParent"},
		},
	}).Apply(nil)
	assertValidAccessTree(t, dangling)
	if dangling.Nodes[0].ID != 20 || dangling.Nodes[0].Parent != -1 || dangling.Nodes[0].ParentID != 999 {
		t.Fatalf("dangling orphan parent = %+v, want ID=20 Parent=-1 ParentID=999", dangling.Nodes[0])
	}
	if dangling.Nodes[1].ID != 21 || dangling.Nodes[1].Parent != 0 {
		t.Fatalf("child of dangling orphan = %+v, want ID=21 Parent=0", dangling.Nodes[1])
	}
}

func TestAccessDeltaApplySmallPreservesTopLevelNodes(t *testing.T) {
	prev := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 1, ParentID: 0, Role: RoleGroup, Label: "FirstTop"},
			{ID: 2, ParentID: 0, Role: RoleGroup, Label: "SecondTop"},
			{ID: 3, ParentID: 1, Role: RoleButton, Label: "ChildOfFirst"},
		},
	}).Apply(nil)
	assertValidAccessTree(t, prev)

	// Updating the second top-level node with zero-valued Parent (0) and ParentID: 0
	// must NOT reparent it under prev.Nodes[0], and updating root must keep it top-level.
	next := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 1, ParentID: 0, Role: RoleGroup, Label: "FirstTopUpdated"},
			{ID: 2, ParentID: 0, Role: RoleGroup, Label: "SecondTopUpdated"},
		},
	}).Apply(prev)
	assertValidAccessTree(t, next)
	if len(next.Nodes) != 3 {
		t.Fatalf("got %d nodes, want 3", len(next.Nodes))
	}
	if next.Nodes[0].ID != 1 || next.Nodes[0].Parent != -1 || next.Nodes[0].ParentID != 0 || next.Nodes[0].Label != "FirstTopUpdated" {
		t.Fatalf("node[0] = %+v, want top-level FirstTopUpdated", next.Nodes[0])
	}
	if next.Nodes[1].ID != 2 || next.Nodes[1].Parent != -1 || next.Nodes[1].ParentID != 0 || next.Nodes[1].Label != "SecondTopUpdated" {
		t.Fatalf("node[1] = %+v, want top-level SecondTopUpdated (not reparented under Nodes[0])", next.Nodes[1])
	}
	if next.Nodes[2].ID != 3 || next.Nodes[2].Parent != 0 || next.Nodes[2].ParentID != 1 {
		t.Fatalf("node[2] = %+v, want ChildOfFirst under node[0]", next.Nodes[2])
	}

	// Promoting an existing child node to top-level via small upsert (ParentID: 0, default Parent: 0)
	// must also leave it top-level rather than reparenting it under prev.Nodes[0].
	promoted := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 3, ParentID: 0, Role: RoleButton, Label: "PromotedTop"},
		},
	}).Apply(next)
	assertValidAccessTree(t, promoted)
	if promoted.Nodes[2].ID != 3 || promoted.Nodes[2].Parent != -1 || promoted.Nodes[2].ParentID != 0 {
		t.Fatalf("promoted node[2] = %+v, want top-level Parent=-1 ParentID=0", promoted.Nodes[2])
	}
}

func TestAccessDeltaOrdersAndTestIDActions(t *testing.T) {
	base := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 1, ParentID: 0, Role: RoleList, Label: "List"},
			{ID: 2, ParentID: 1, Role: RoleListItem, Label: "First", TestID: "item-1", Actions: ActionPress | ActionShowMenu},
			{ID: 3, ParentID: 1, Role: RoleListItem, Label: "Second", TestID: "item-2"},
			{ID: 4, ParentID: 1, Role: RoleListItem, Label: "Third", TestID: "item-3"},
		},
	}).Apply(nil)

	reordered := (&AccessDelta{
		Orders: []AccessChildOrder{
			{ParentID: 1, Children: []uint64{4, 2}},
		},
	}).Apply(base)

	var ids []uint64
	for _, n := range reordered.Nodes {
		ids = append(ids, n.ID)
	}
	want := []uint64{1, 4, 2, 3}
	if !slices.Equal(ids, want) {
		t.Fatalf("reordered node IDs = %v, want %v", ids, want)
	}
	if reordered.Nodes[2].TestID != "item-1" || reordered.Nodes[2].Actions&(ActionPress|ActionShowMenu) != (ActionPress|ActionShowMenu) {
		t.Fatalf("expected TestID and widened AccessActions preserved, got %+v", reordered.Nodes[2])
	}
}

type testEmbeddedView struct{ tag int }

func (*testEmbeddedView) Focus()       {}
func (*testEmbeddedView) Blur()        {}
func (*testEmbeddedView) TabInto(bool) {}
func (*testEmbeddedView) Close()       {}

func TestAccessNodeEqualExhaustive(t *testing.T) {
	evA := &testEmbeddedView{tag: 1}
	evB := &testEmbeddedView{tag: 2}
	base := AccessNode{
		Bounds:          RectF{X: 1, Y: 2, W: 30, H: 40},
		Min:             0,
		Max:             100,
		Now:             25,
		Step:            5,
		ID:              10,
		ParentID:        1,
		Parent:          0,
		Label:           "L",
		Value:           "V",
		Placeholder:     "P",
		Description:     "D",
		TestID:          "T",
		KeyShortcuts:    "K",
		RoleDescription: "RD",
		Controls:        []uint64{2},
		DescribedBy:     []uint64{3},
		ErrorMessage:    []uint64{4},
		View:            evA,
		TextRuns:        []AccessTextRun{{Family: "Mono", Start: 0, End: 1, Weight: 700}},
		LineBoxes:       []AccessLineBox{{Line: 0, Count: 1, Bounds: RectF{W: 10, H: 12}}},
		SelStart:        1,
		SelEnd:          2,
		Level:           1,
		PosInSet:        1,
		SetSize:         3,
		RowCount:        4,
		ColCount:        5,
		RowIndex:        2,
		ColIndex:        3,
		RowSpan:         1,
		ColSpan:         1,
		States:          AccessFocusable,
		Role:            RoleCell,
		Current:         CurrentPage,
		AutoComplete:    AutoCompleteList,
		Actions:         ActionPress,
		HasPopup:        PopupMenu,
	}
	clone := base
	clone.Controls = slices.Clone(base.Controls)
	clone.DescribedBy = slices.Clone(base.DescribedBy)
	clone.ErrorMessage = slices.Clone(base.ErrorMessage)
	clone.TextRuns = slices.Clone(base.TextRuns)
	clone.LineBoxes = slices.Clone(base.LineBoxes)
	if !base.Equal(clone) {
		t.Fatal("cloned identical AccessNode should be Equal")
	}

	// Mutate every exported field via reflect and assert Equal returns false for every single field.
	rt := reflect.TypeFor[AccessNode]()
	for i := range rt.NumField() {
		f := rt.Field(i)
		m := clone
		fv := reflect.ValueOf(&m).Elem().Field(i)
		switch f.Name {
		case "Bounds":
			m.Bounds.X = 999
		case "View":
			m.View = evB
		case "Controls":
			m.Controls = []uint64{99}
		case "DescribedBy":
			m.DescribedBy = []uint64{99}
		case "ErrorMessage":
			m.ErrorMessage = []uint64{99}
		case "TextRuns":
			m.TextRuns = []AccessTextRun{{Family: "Sans", Start: 0, End: 1}}
		case "LineBoxes":
			m.LineBoxes = []AccessLineBox{{Line: 9, Count: 2}}
		default:
			switch fv.Kind() {
			case reflect.Float64:
				fv.SetFloat(fv.Float() + 1)
			case reflect.Uint64:
				fv.SetUint(fv.Uint() + 1)
			case reflect.Uint8, reflect.Uint32:
				fv.SetUint(fv.Uint() ^ 1)
			case reflect.Int:
				fv.SetInt(fv.Int() + 1)
			case reflect.String:
				fv.SetString(fv.String() + "!")
			default:
				t.Fatalf("unhandled field kind in test for %s: %v", f.Name, fv.Kind())
			}
		}
		if base.Equal(m) {
			t.Fatalf("AccessNode.Equal failed to detect change in field %s", f.Name)
		}
	}
}

func TestAccessDeltaTopLevelReorder(t *testing.T) {
	base := (&AccessDelta{
		Upserts: []AccessNode{
			{ID: 1, ParentID: 0, Role: RoleGroup, Label: "First"},
			{ID: 2, ParentID: 0, Role: RoleGroup, Label: "Second"},
			{ID: 3, ParentID: 0, Role: RoleGroup, Label: "Third"},
			{ID: 4, ParentID: 2, Role: RoleButton, Label: "SecondChild"},
		},
	}).Apply(nil)

	reordered := (&AccessDelta{
		Orders: []AccessChildOrder{
			{ParentID: 0, Children: []uint64{3, 1}},
		},
	}).Apply(base)

	var ids []uint64
	for _, n := range reordered.Nodes {
		ids = append(ids, n.ID)
	}
	want := []uint64{3, 1, 2, 4}
	if !slices.Equal(ids, want) {
		t.Fatalf("top-level reordered node IDs = %v, want %v", ids, want)
	}
}
