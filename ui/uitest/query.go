package uitest

import (
	"fmt"
	"strings"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// Node is a snapshot handle to an element in the retained UI / accessibility tree.
type Node struct {
	ID      uint64
	Key     ui.NodeKey
	Role    input.AccessRole
	Label   string
	TestID  string
	Value   string
	Bounds  geom.RectF
	States  input.AccessStates
	Actions input.AccessActions
	Text    string
	Focused bool
}

// Center returns the logical DIP center coordinates of the node's bounds.
func (n Node) Center() (x, y float64) {
	return n.Bounds.X + n.Bounds.W*0.5, n.Bounds.Y + n.Bounds.H*0.5
}

func (n Node) IsFocused() bool  { return n.Focused }
func (n Node) IsDisabled() bool { return n.States&input.AccessDisabled != 0 }
func (n Node) IsSelected() bool { return n.States&input.AccessSelected != 0 }
func (n Node) IsChecked() bool  { return n.States&input.AccessChecked != 0 }
func (n Node) IsExpanded() bool { return n.States&input.AccessExpanded != 0 }

// DefinitionFont describes font metadata passed to ShowDefinition.
type DefinitionFont struct {
	Family string
	Size   float64
	Weight int
	Italic bool
}

// DefinitionRecord records a ShowDefinition invocation on the test surface.
type DefinitionRecord struct {
	Text string
	X, Y float64
	Font DefinitionFont
}

func (tv *TestRoot) accessEnabled() bool {
	return tv != nil && tv.harness != nil && tv.harness.surface != nil && tv.harness.surface.AccessibilityOn()
}

func (tv *TestRoot) ensureAccessSynced() *AccessTree {
	if tv == nil || tv.harness == nil {
		return nil
	}
	if tv.harness.surface != nil && !tv.harness.surface.AccessibilityOn() {
		tv.harness.SetAccessibility(true)
		tv.StepFrame(0)
	} else if !tv.harness.steppedAny {
		tv.StepFrame(0)
	}
	tree, _ := tv.harness.AccessTree()
	return tree
}

func (tv *TestRoot) devSnapshotAndAccess() ([]ui.DevNodeInfo, map[uint64]AccessNode, *AccessTree) {
	if tv == nil || tv.view == nil {
		return nil, nil, nil
	}
	if tv.harness != nil && !tv.harness.steppedAny {
		tv.StepFrame(0)
	}
	snap := tv.view.Dev().TreeSnapshot()
	var axMap map[uint64]AccessNode
	var tree *AccessTree
	if tv.accessEnabled() && tv.harness != nil {
		tree, _ = tv.harness.AccessTree()
		if tree != nil {
			axMap = make(map[uint64]AccessNode, len(tree.Nodes))
			for i := range tree.Nodes {
				axMap[tree.Nodes[i].ID] = tree.Nodes[i]
			}
		}
	}
	return snap, axMap, tree
}

func nodeFromAccess(an AccessNode, devInfo *ui.DevNodeInfo) Node {
	bounds := an.Bounds
	if devInfo != nil && devInfo.Bounds.W > 0 && devInfo.Bounds.H > 0 {
		bounds = devInfo.Bounds
	}
	n := Node{ID: an.ID, Role: an.Role, Label: an.Label, TestID: an.TestID, Value: an.Value, Bounds: bounds, States: an.States, Actions: an.Actions}
	if devInfo != nil {
		n.Key, n.Text, n.Focused = ui.NodeKey(devInfo.Key), devInfo.Text, devInfo.Focused
		if n.TestID == "" {
			n.TestID = devInfo.TestID
		}
	}
	return n
}

func nodeFromDev(d ui.DevNodeInfo) Node {
	states := d.States
	if d.Disabled {
		states |= input.AccessDisabled
	}
	return Node{ID: uint64(d.ID), Key: ui.NodeKey(d.Key), Role: d.Role, Label: d.Label, TestID: d.TestID, Value: d.Value, Bounds: d.Bounds, States: states, Actions: d.Actions, Text: d.Text, Focused: d.Focused}
}

func firstNode(nodes []Node) (Node, bool) {
	if len(nodes) == 0 {
		return Node{}, false
	}
	return nodes[0], true
}

func (tv *TestRoot) FindByTestID(testID string) (Node, bool) {
	return firstNode(tv.FindAllByTestID(testID))
}

func (tv *TestRoot) filterNodes(matchDev func(ui.DevNodeInfo, *AccessNode) bool, matchAx func(AccessNode) bool) []Node {
	snap, axMap, tree := tv.devSnapshotAndAccess()
	var out []Node
	seen := make(map[uint64]struct{}, len(snap))
	for i := range snap {
		info := snap[i]
		id := uint64(info.ID)
		if an, ok := axMap[id]; ok {
			if matchDev(info, &an) {
				di := info
				out = append(out, nodeFromAccess(an, &di))
			}
		} else if matchDev(info, nil) {
			out = append(out, nodeFromDev(info))
		}
		seen[id] = struct{}{}
	}
	if tree != nil && matchAx != nil {
		for _, an := range tree.Nodes {
			if _, ok := seen[an.ID]; !ok && matchAx(an) {
				out = append(out, nodeFromAccess(an, nil))
			}
		}
	}
	return out
}

func mustNode(t testing.TB, n Node, ok bool, what string, arg any) Node {
	t.Helper()
	if !ok {
		t.Fatalf("uitest: node %s %q not found", what, arg)
	}
	return n
}

// FindAllByTestID returns all nodes matching testID in deterministic tree order.
func (tv *TestRoot) FindAllByTestID(testID string) []Node {
	if tv == nil || testID == "" {
		return nil
	}
	return tv.filterNodes(
		func(d ui.DevNodeInfo, ax *AccessNode) bool {
			return (ax != nil && ax.TestID == testID) || ((ax == nil || ax.TestID == "") && d.TestID == testID)
		},
		func(ax AccessNode) bool { return ax.TestID == testID },
	)
}

// MustFindByTestID finds the node with testID or fails t immediately.
func (tv *TestRoot) MustFindByTestID(t testing.TB, testID string) Node {
	t.Helper()
	n, ok := tv.FindByTestID(testID)
	return mustNode(t, n, ok, "with TestID", testID)
}

func (tv *TestRoot) findRoles(role input.AccessRole, label string, single bool) []Node {
	if tv == nil {
		return nil
	}
	tree := tv.ensureAccessSynced()
	if tree == nil {
		return nil
	}
	snap, _, _ := tv.devSnapshotAndAccess()
	var out []Node
	for _, an := range tree.Nodes {
		if an.Role != role || (label != "" && an.Label != label) {
			continue
		}
		var di *ui.DevNodeInfo
		for j := range snap {
			if uint64(snap[j].ID) == an.ID {
				di = &snap[j]
				break
			}
		}
		out = append(out, nodeFromAccess(an, di))
		if single {
			return out
		}
	}
	return out
}

func (tv *TestRoot) FindByRole(role input.AccessRole, label string) (Node, bool) {
	return firstNode(tv.findRoles(role, label, true))
}
func (tv *TestRoot) MustFindByRole(t testing.TB, role input.AccessRole, label string) Node {
	t.Helper()
	n, ok := tv.FindByRole(role, label)
	return mustNode(t, n, ok, fmt.Sprintf("with role %v label", role), label)
}
func (tv *TestRoot) FindAllByRole(role input.AccessRole) []Node { return tv.findRoles(role, "", false) }
func (tv *TestRoot) FindByText(substr string) (Node, bool) {
	return firstNode(tv.FindAllByText(substr))
}
func (tv *TestRoot) MustFindByText(t testing.TB, substr string) Node {
	t.Helper()
	n, ok := tv.FindByText(substr)
	return mustNode(t, n, ok, "containing text", substr)
}

// FindAllByText returns all nodes in deterministic tree order matching substr.
func (tv *TestRoot) FindAllByText(substr string) []Node {
	if tv == nil || substr == "" {
		return nil
	}
	return tv.filterNodes(
		func(d ui.DevNodeInfo, ax *AccessNode) bool {
			return strings.Contains(d.Text, substr) ||
				strings.Contains(d.Label, substr) ||
				strings.Contains(d.Value, substr) ||
				(ax != nil && (strings.Contains(ax.Label, substr) || strings.Contains(ax.Value, substr)))
		},
		func(ax AccessNode) bool {
			return strings.Contains(ax.Label, substr) || strings.Contains(ax.Value, substr)
		},
	)
}

// FocusedNode returns the currently focused UI node, if any.
func (tv *TestRoot) FocusedNode() (Node, bool) {
	if tv == nil || tv.view == nil {
		return Node{}, false
	}
	snap, axMap, _ := tv.devSnapshotAndAccess()
	for i := range snap {
		if snap[i].Focused {
			if an, ok := axMap[uint64(snap[i].ID)]; ok {
				di := snap[i]
				return nodeFromAccess(an, &di), true
			}
			return nodeFromDev(snap[i]), true
		}
	}
	return Node{}, false
}

func (tv *TestRoot) TextInputState() input.TextInputState {
	if tv != nil && tv.harness != nil {
		return tv.harness.TextInputState()
	}
	return input.TextInputState{}
}
func (tv *TestRoot) Cursor() input.Cursor {
	if tv != nil && tv.harness != nil {
		return tv.harness.Cursor()
	}
	return 0
}
func (tv *TestRoot) Definitions() []DefinitionRecord {
	if tv != nil && tv.harness != nil {
		return tv.harness.Definitions()
	}
	return nil
}
func (tv *TestRoot) FramePending() bool {
	return tv != nil && tv.harness != nil && tv.harness.FramePending()
}
func (tv *TestRoot) AssertAuditRebuildParity(t testing.TB, maxDelta ...float64) {
	t.Helper()
	var md float64
	if len(maxDelta) > 0 && maxDelta[0] > 0 {
		md = maxDelta[0]
	}
	if err := tv.AuditRebuildParity(md); err != nil {
		t.Fatalf("uitest.AssertAuditRebuildParity: %v", err)
	}
}
func (tv *TestRoot) DevWarnings() []ui.DevWarning {
	if tv != nil && tv.view != nil {
		return tv.view.Dev().Diagnostics().Warnings
	}
	return nil
}
func (tv *TestRoot) AssertNoDevWarnings(t testing.TB) {
	t.Helper()
	if warns := tv.DevWarnings(); len(warns) > 0 {
		t.Fatalf("uitest.AssertNoDevWarnings: unexpected %d dev warning(s): %+v", len(warns), warns)
	}
}
