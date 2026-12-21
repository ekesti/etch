package collection_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestComboboxFilterArrowEnterEscapeAndAccess(t *testing.T) {
	t.Parallel()
	items := []string{"Berlin", "Boston", "Chicago", "Seattle", "Sydney"}
	val := ui.NewState("")
	query := ui.NewState("")
	var changes []string
	var inputChanges []string
	var highlightedSeen []string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.Combobox(c, val, query, items,
				func(c *ui.Ctx, h ui.Node, item string, st collection.ComboboxItemState) {
					if st.Highlighted {
						highlightedSeen = append(highlightedSeen, item)
					}
					h.Size(ui.Px(180), ui.Px(26)).Body(func() {
						ui.Text(c, item, text.Style{Size: 13})
					})
				},
				collection.ComboboxOpts[string]{
					Placeholder:   "City...",
					Label:         "City",
					Style:         text.Style{Size: 13},
					ItemDisabled:  func(s string) bool { return s == "Berlin" },
					OnChange:      func(v string, matched bool) { changes = append(changes, v) },
					OnInputChange: func(q string) { inputChanges = append(inputChanges, q) },
				},
			).Pos(20, 20).Size(ui.Px(180), ui.Px(32))
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	tree, _ := tv.Harness().AccessTree()
	var comboNode *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleComboBox {
			comboNode = &tree.Nodes[i]
			break
		}
	}
	if comboNode == nil {
		t.Fatal("expected RoleComboBox AccessNode")
	}
	if comboNode.AutoComplete != input.AutoCompleteList || comboNode.HasPopup != input.PopupListBox {
		t.Fatalf("unexpected Combobox AX attributes: %+v", comboNode)
	}
	if comboNode.States&input.AccessExpanded != 0 {
		t.Fatal("expected Combobox initially collapsed")
	}

	// Click input to focus, then type "s" -> filters to Boston, Chicago? No: Boston, Seattle, Sydney (case-insensitive substring).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 60, Y: 36})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 60, Y: 36, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 60, Y: 36})
	tv.StepFrame(16 * time.Millisecond)

	st := tv.Harness().TextInputState()
	if !st.Active {
		t.Fatal("expected Combobox TextInput active on click")
	}
	st.Client.ReplaceText(nil, "se")
	tv.StepFrame(16 * time.Millisecond)
	if query.Peek() != "se" {
		t.Fatalf("query = %q, want se", query.Peek())
	}

	// Popup should now be open and expanded in AX tree, Controls pointing to RoleList.
	tree, _ = tv.Harness().AccessTree()
	comboNode = nil
	var popupList *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleComboBox {
			comboNode = &tree.Nodes[i]
		}
		if tree.Nodes[i].Role == input.RoleList {
			popupList = &tree.Nodes[i]
		}
	}
	if comboNode == nil || popupList == nil || comboNode.States&input.AccessExpanded == 0 {
		t.Fatalf("expected expanded Combobox + RoleList popup: combo=%+v list=%+v", comboNode, popupList)
	}
	if len(comboNode.Controls) != 1 || comboNode.Controls[0] != popupList.ID {
		t.Fatalf("Controls = %v, want [%d]", comboNode.Controls, popupList.ID)
	}

	// Commit highlighted "Seattle" via Enter while input still has focus.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != "Seattle" || query.Peek() != "Seattle" {
		t.Fatalf("after Enter val=%q query=%q, want Seattle/Seattle", val.Peek(), query.Peek())
	}
	if !tv.Harness().TextInputState().Active {
		t.Fatal("expected TextInput to retain focus after selection")
	}

	// Clear query and test ArrowDown skipping disabled "Berlin" -> highlighting "Boston", then Escape closes.
	st.Client.SetMarkedText(nil, "", input.TextRange{})
	query.Set("")
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if len(highlightedSeen) == 0 || highlightedSeen[len(highlightedSeen)-1] != "Boston" {
		t.Fatalf("expected ArrowDown to skip disabled Berlin and highlight Boston, seen=%v", highlightedSeen)
	}

	// Escape closes popup cleanly.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.StepFrame(16 * time.Millisecond)
	tree, _ = tv.Harness().AccessTree()
	for _, n := range tree.Nodes {
		if n.Role == input.RoleComboBox && n.States&input.AccessExpanded != 0 {
			t.Fatal("expected Combobox collapsed after Escape")
		}
	}
	if len(changes) == 0 || len(inputChanges) == 0 {
		t.Fatalf("expected OnChange & OnInputChange calls, got changes=%v input=%v", changes, inputChanges)
	}
}

func TestComboboxPreservesCallerRootPropsAcrossInternalRebuild(t *testing.T) {
	t.Parallel()
	val := ui.NewState("")
	query := ui.NewState("")
	var rootBounds geom.RectF

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.Combobox(c, val, query, []string{"Alpha", "Beta"},
				func(c *ui.Ctx, h ui.Node, item string, _ collection.ComboboxItemState) {
					h.Size(ui.Px(160), ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 13}) })
				},
				collection.ComboboxOpts[string]{Placeholder: "Pick...", Style: text.Style{Size: 13}},
			).Pos(16, 20).Size(ui.Px(210), ui.Px(34)).OnLayout(func(b, _ geom.RectF) {
				rootBounds = b
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	if rootBounds.W != 210 || rootBounds.H != 34 {
		t.Fatalf("initial rootBounds = %+v, want 210x34", rootBounds)
	}

	// Internal query change triggers Combobox's inner Scope rebuild without rebuilding caller.
	query.Set("a")
	tv.StepFrame(16 * time.Millisecond)
	if rootBounds.W != 210 || rootBounds.H != 34 {
		t.Fatalf("after internal rebuild rootBounds = %+v, want 210x34", rootBounds)
	}
}

func TestComboboxDefaultRenderUsesRenderTextAndKeepsComboAccess(t *testing.T) {
	t.Parallel()
	val := ui.NewState("")
	query := ui.NewState("Alp")

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.Combobox(c, val, query, []string{"Alpha", "Beta"},
				func(c *ui.Ctx, h ui.Node, item string, _ collection.ComboboxItemState) {
					h.Size(ui.Px(160), ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 13}) })
				},
				collection.ComboboxOpts[string]{
					Label:       "Picker",
					Placeholder: "Pick...",
					Style:       text.Style{Size: 13},
				},
			).Size(ui.Px(200), ui.Px(34)).PadXY(10, 4)
		})
	}, uitest.TestRootOpts{Width: 260, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	tree := tv.AccessTree()
	found := false
	for _, n := range tree.Nodes {
		if n.Role == input.RoleComboBox && n.Label == "Picker" && n.Value == "Alp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected default Combobox RoleComboBox access with Value=Alp, got %+v", tree.Nodes)
	}
	tv.AssertNoDevWarnings(t)
}
