package input

import (
	"reflect"
	"testing"

	"ekesti.dev/etch/gfx/geom"
)

func TestAccessDeltaApplyInPlaceIndexedParity(t *testing.T) {
	deltas := []struct {
		name          string
		delta         AccessDelta
		wantStructChg bool
	}{
		{
			name: "initial_reset",
			delta: AccessDelta{
				Reset: true,
				Upserts: []AccessNode{
					{ID: 1, Role: RoleGroup, Label: "Root"},
					{ID: 2, ParentID: 1, Role: RoleButton, Label: "Save", Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 30}},
					{ID: 3, ParentID: 1, Role: RoleButton, Label: "Cancel", Bounds: geom.RectF{X: 100, Y: 10, W: 80, H: 30}},
				},
				SetFocus:      true,
				Focus:         2,
				Announcements: []string{"loaded"},
			},
			wantStructChg: true,
		},
		{
			name: "inplace_label_and_bounds_update",
			delta: AccessDelta{
				Upserts: []AccessNode{
					{ID: 2, ParentID: 1, Role: RoleButton, Label: "Saved!", Bounds: geom.RectF{X: 12, Y: 10, W: 90, H: 30}},
				},
				SetFocus: true,
				Focus:    3,
			},
			wantStructChg: false,
		},
		{
			name: "insert_child_and_reorder",
			delta: AccessDelta{
				Upserts: []AccessNode{
					{ID: 4, ParentID: 1, Role: RoleButton, Label: "Apply"},
					{ID: 5, ParentID: 4, Role: RoleText, Label: "Sub"},
				},
				Orders: []AccessChildOrder{
					{ParentID: 1, Children: []uint64{4, 3, 2}},
				},
				Alerts: []string{"reordered"},
			},
			wantStructChg: true,
		},
		{
			name: "cascade_remove_parent",
			delta: AccessDelta{
				Removes: []uint64{4},
			},
			wantStructChg: true,
		},
		{
			name: "reparent_node_changes_structure",
			delta: AccessDelta{
				Upserts: []AccessNode{
					{ID: 3, ParentID: 2, Role: RoleButton, Label: "NestedCancel"},
				},
			},
			wantStructChg: true,
		},
	}

	var refTree *AccessTree
	var ipTree *AccessTree
	byID := make(map[uint64]int)
	rebuildIdx := func(tr *AccessTree) {
		clear(byID)
		if tr == nil {
			return
		}
		for i := range tr.Nodes {
			byID[tr.Nodes[i].ID] = i
		}
	}

	for _, step := range deltas {
		refTree = step.delta.Apply(refTree)
		var structChg bool
		ipTree, structChg = step.delta.ApplyInPlaceIndexed(ipTree, byID)
		if structChg != step.wantStructChg {
			t.Fatalf("%s: structureChanged=%v, want %v", step.name, structChg, step.wantStructChg)
		}
		if structChg {
			rebuildIdx(ipTree)
		}
		// Normalize empty vs nil slices for announcements/alerts parity check.
		gotA := ipTree.Announcements
		if len(gotA) == 0 {
			gotA = nil
		}
		gotAl := ipTree.Alerts
		if len(gotAl) == 0 {
			gotAl = nil
		}
		if !reflect.DeepEqual(ipTree.Nodes, refTree.Nodes) ||
			ipTree.Focus != refTree.Focus ||
			!reflect.DeepEqual(gotA, refTree.Announcements) ||
			!reflect.DeepEqual(gotAl, refTree.Alerts) {
			t.Fatalf("%s: mismatch\ngot:  %+v\nwant: %+v", step.name, ipTree, refTree)
		}
	}

	// Verify steady-state in-place upsert allocates 0 objects.
	steady := &AccessDelta{
		Upserts: []AccessNode{
			{ID: 2, ParentID: 1, Role: RoleButton, Label: "Steady", Bounds: geom.RectF{X: 14, Y: 10, W: 92, H: 30}},
		},
	}
	allocs := testing.AllocsPerRun(100, func() {
		var chg bool
		ipTree, chg = steady.ApplyInPlaceIndexed(ipTree, byID)
		if chg {
			t.Fatal("steady upsert unexpectedly reported structure change")
		}
	})
	if allocs != 0 {
		t.Fatalf("steady ApplyInPlaceIndexed allocs = %.1f, want 0", allocs)
	}
}
