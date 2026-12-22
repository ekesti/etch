package collection_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestListboxSingleMultiShiftCtrlTypeaheadAndAccess(t *testing.T) {
	t.Parallel()
	items := []string{"Apple", "Banana", "Cherry", "Date", "Elderberry"}
	active := ui.NewState("Apple")
	multiSel := focus.NewSelectionModel[string](focus.SelectionMultiple)
	var singleChanges [][]string
	var multiChanges [][]string
	var activated []string
	var itemKeys [5]ui.NodeKey
	rootBuilds := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		ui.Row(c).Size(ui.Fill, ui.Fill).Gap(12).Body(func() {
			collection.Listbox(c, active, items,
				func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
					itemKeys[st.Index] = h.Key()
					h.Size(ui.Px(140), ui.Px(28)).Body(func() {
						ui.Text(c, item, text.Style{Size: 13})
					})
				},
				collection.ListboxOpts[string]{
					Label:        "Single Fruit",
					ItemDisabled: func(s string) bool { return s == "Banana" },
					OnChange:     func(sel []string) { singleChanges = append(singleChanges, sel) },
					OnActivate:   func(s string) { activated = append(activated, s) },
				},
			).Size(ui.Px(150), ui.Hug)

			collection.Listbox(c, nil, items,
				func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
					h.Size(ui.Px(140), ui.Px(28)).Body(func() {
						ui.Text(c, item, text.Style{Size: 13})
					})
				},
				collection.ListboxOpts[string]{
					SelectionMode: focus.SelectionMultiple,
					Selection:     multiSel,
					Label:         "Multi Fruit",
					ItemDisabled:  func(s string) bool { return s == "Banana" },
					OnChange:      func(sel []string) { multiChanges = append(multiChanges, sel) },
				},
			).Size(ui.Px(150), ui.Hug)
		})
	}, uitest.TestRootOpts{Width: 360, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if rootBuilds != 1 {
		t.Fatalf("initial rootBuilds = %d, want 1", rootBuilds)
	}

	// Verify ARIA: RoleList, AccessMultiselectable, RoleListItem, AccessSelectable/Selected/Checked, PosInSet/SetSize.
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	var singleList, multiList *uitest.AccessNode
	var appleNode, bananaNode *uitest.AccessNode
	for i := range tree.Nodes {
		n := &tree.Nodes[i]
		if n.Role == input.RoleList && n.Label == "Single Fruit" {
			singleList = n
		}
		if n.Role == input.RoleList && n.Label == "Multi Fruit" {
			multiList = n
		}
		if n.Role == input.RoleListItem && n.Label == "Apple" && appleNode == nil {
			appleNode = n
		}
		if n.Role == input.RoleListItem && n.Label == "Banana" && bananaNode == nil {
			bananaNode = n
		}
	}
	if singleList == nil || multiList == nil || appleNode == nil || bananaNode == nil {
		t.Fatalf("missing expected list/item access nodes: single=%v multi=%v apple=%v banana=%v",
			singleList, multiList, appleNode, bananaNode)
	}
	if multiList.States&input.AccessMultiselectable == 0 {
		t.Fatal("expected AccessMultiselectable on multi Listbox")
	}
	if appleNode.PosInSet != 1 || appleNode.SetSize != 5 ||
		appleNode.States&(input.AccessSelectable|input.AccessSelected|input.AccessChecked) != (input.AccessSelectable|input.AccessSelected|input.AccessChecked) {
		t.Fatalf("unexpected Apple AccessNode: %+v", appleNode)
	}
	if bananaNode.States&input.AccessDisabled == 0 {
		t.Fatal("expected Banana AccessDisabled")
	}

	// Single Listbox keyboard: ArrowDown skips disabled "Banana" -> lands on "Cherry", Enter selects & activates.
	tv.Focus(itemKeys[0])
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Cherry" {
		t.Fatalf("active = %q, want Cherry (after skipping disabled Banana)", active.Peek())
	}
	if len(activated) != 1 || activated[0] != "Cherry" {
		t.Fatalf("activated = %v, want [Cherry]", activated)
	}
	if rootBuilds != 1 {
		t.Fatalf("Listbox mutation rebuilt parent scope: rootBuilds=%d", rootBuilds)
	}

	// Typeahead jump from "Cherry" to "Elderberry" via "e".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyE, Text: "e", Timestamp: 100 * time.Millisecond})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Elderberry" {
		t.Fatalf("after typeahead 'e' + Space active = %q, want Elderberry", active.Peek())
	}

	// Multi Listbox pointer Shift-range & Ctrl-toggle.
	// Multi listbox starts at x = 162, items at y = 0..28, 28..56, 56..84, 84..112.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 200, Y: 14})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 200, Y: 14, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 200, Y: 14}) // selects Apple
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 200, Y: 98})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 200, Y: 98, Mods: input.ModShift, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 200, Y: 98}) // Shift-range Apple..Date skipping Banana -> [Apple, Cherry, Date]
	tv.StepFrame(16 * time.Millisecond)

	gotMulti := multiSel.Items()
	if len(gotMulti) != 3 || gotMulti[0] != "Apple" || gotMulti[1] != "Cherry" || gotMulti[2] != "Date" {
		t.Fatalf("after Shift-range multiSel = %v, want [Apple Cherry Date]", gotMulti)
	}

	// Ctrl+Click toggles Cherry off -> [Apple, Date].
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 200, Y: 70})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 200, Y: 70, Mods: input.ModCtrl, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 200, Y: 70})
	tv.StepFrame(16 * time.Millisecond)
	gotMulti = multiSel.Items()
	if len(gotMulti) != 2 || gotMulti[0] != "Apple" || gotMulti[1] != "Date" {
		t.Fatalf("after Ctrl+Click toggle multiSel = %v, want [Apple Date]", gotMulti)
	}
	if len(singleChanges) == 0 || len(multiChanges) == 0 {
		t.Fatalf("expected OnChange callbacks on both listboxes")
	}
}

func TestSelectTriggerTypeaheadPopupAndFocusRestore(t *testing.T) {
	t.Parallel()
	items := []string{"Alpha", "Beta", "Gamma", "Delta"}
	val := ui.NewState("")
	var changes []string
	var trigKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			h := collection.Select(c, val, items,
				func(c *ui.Ctx, p collection.SelectTriggerParts[string]) {
					h, cur, hasVal := p.Handle, p.Value, p.HasValue
					h.Pos(20, 20).Size(ui.Px(140), ui.Px(32)).Body(func() {
						lbl := "Pick..."
						if hasVal {
							lbl = cur
						}
						ui.Text(c, lbl, text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
					h.Size(ui.Px(140), ui.Px(26)).Body(func() {
						ui.Text(c, item, text.Style{Size: 13})
					})
				},
				collection.SelectOpts[string]{
					Label:       "Greek",
					Placeholder: "Pick...",
					OnChange:    func(v string) { changes = append(changes, v) },
				},
			)
			trigKey = h.Key()
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify RolePopUpButton & PopupListBox.
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	var trigNode *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RolePopUpButton && tree.Nodes[i].Label == "Greek" {
			trigNode = &tree.Nodes[i]
			break
		}
	}
	if trigNode == nil || trigNode.HasPopup != input.PopupListBox || trigNode.States&input.AccessExpanded != 0 {
		t.Fatalf("unexpected closed Select trigger AccessNode: %+v", trigNode)
	}

	// Closed-trigger typeahead 'g' -> jumps straight to "Gamma".
	tv.Focus(trigKey)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyG, Text: "g", Timestamp: 50 * time.Millisecond})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != "Gamma" {
		t.Fatalf("after closed-trigger typeahead 'g' val = %q, want Gamma", val.Peek())
	}

	// ArrowDown opens popup and focuses active option ("Gamma"), then ArrowDown -> "Delta", Enter commits & restores focus to trigger.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.Settle(30)

	tree, _ = tv.Harness().AccessTree()
	trigNode = nil
	var listNode *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RolePopUpButton {
			trigNode = &tree.Nodes[i]
		}
		if tree.Nodes[i].Role == input.RoleList {
			listNode = &tree.Nodes[i]
		}
	}
	if trigNode == nil || listNode == nil || trigNode.States&input.AccessExpanded == 0 {
		t.Fatalf("expected expanded Select trigger and RoleList popup: trig=%+v list=%+v", trigNode, listNode)
	}
	if len(trigNode.Controls) != 1 || trigNode.Controls[0] != listNode.ID {
		t.Fatalf("Controls = %v, want [%d]", trigNode.Controls, listNode.ID)
	}

	// Move to Delta and press Enter.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.Settle(30)

	if val.Peek() != "Delta" {
		t.Fatalf("after ArrowDown+Enter val = %q, want Delta", val.Peek())
	}
	if fk, ok := tv.Root().FocusedKey(); !ok || fk != trigKey {
		t.Fatalf("expected focus restored to trigger %d, got %d (ok=%v)", trigKey, fk, ok)
	}

	// Open with Space and dismiss with Escape without changing value.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv.Settle(30)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.Settle(30)
	if val.Peek() != "Delta" {
		t.Fatalf("Escape changed value unexpectedly to %q", val.Peek())
	}
	if fk, ok := tv.Root().FocusedKey(); !ok || fk != trigKey {
		t.Fatalf("expected focus restored to trigger after Escape, got %d (ok=%v)", fk, ok)
	}
	if len(changes) < 2 {
		t.Fatalf("expected OnChange calls, got %v", changes)
	}
}

func TestSelectStationaryRepeatedToggleWithFrameBetweenDownAndUp(t *testing.T) {
	t.Parallel()
	items := []string{"Alpha", "Beta", "Gamma"}
	val := ui.NewState("Alpha")

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(300), ui.Px(220)).Body(func() {
			collection.Select(c, val, items,
				func(c *ui.Ctx, p collection.SelectTriggerParts[string]) {
					p.Handle.Pos(10, 10).Size(ui.Px(140), ui.Px(30)).Bg(ui.Hex(0xe2e8f0))
				},
				func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
					h.Size(ui.Px(140), ui.Px(24)).Bg(ui.Hex(0xffffff))
				},
				collection.SelectOpts[string]{Label: "Greek"},
			)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	isSelectOpen := func() bool {
		tree, _ := tv.Harness().AccessTree()
		if tree == nil {
			return false
		}
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RolePopUpButton && tree.Nodes[i].Label == "Greek" {
				return tree.Nodes[i].States&input.AccessExpanded != 0
			}
		}
		return false
	}

	clickHold := func(x, y float64, clicks int) {
		tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: x, Y: y, Button: 0, Buttons: 1, Clicks: clicks})
		tv.StepFrame(16 * time.Millisecond)
		tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: x, Y: y, Button: 0, Buttons: 0, Clicks: clicks})
		tv.StepFrame(16 * time.Millisecond)
	}

	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 50, Y: 22})
	tv.StepFrame(16 * time.Millisecond)
	for i := range 6 {
		want := (i % 2) == 0
		clickHold(50, 22, (i%2)+1)
		if got := isSelectOpen(); got != want {
			t.Fatalf("Select stationary click %d: open=%v, want %v", i+1, got, want)
		}
	}

	// Open -> press down on trigger, drag off, release outside -> next click on trigger opens immediately.
	clickHold(50, 22, 1)
	if !isSelectOpen() {
		t.Fatal("expected Select open before drag-off check")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 50, Y: 22, Button: 0, Buttons: 1, Clicks: 1})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 250, Y: 180, Button: 0, Buttons: 1})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 250, Y: 180, Button: 0, Buttons: 0, Clicks: 1})
	tv.StepFrame(16 * time.Millisecond)
	if isSelectOpen() {
		t.Fatal("expected Select closed after drag-off")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 50, Y: 22})
	tv.StepFrame(16 * time.Millisecond)
	clickHold(50, 22, 1)
	if !isSelectOpen() {
		t.Fatal("expected Select to open on next click after drag-off release")
	}
}

func TestListboxAndSelectPointerClickQuietFocusAndPreserveFocus(t *testing.T) {
	t.Parallel()
	items := []string{"Apple", "Banana", "Cherry"}
	normActive := ui.NewState("Apple")
	presActive := ui.NewState("Apple")
	selVal := ui.NewState("Apple")
	var editorRef *ui.Ref
	var normRefs [3]*ui.Ref
	var presRefs [3]*ui.Ref
	var trigRef *ui.Ref
	var optRefs [3]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Fill, ui.Fill).Gap(8).Body(func() {
			collection.Listbox(c, normActive, items,
				func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
					normRefs[st.Index] = ui.Use[ui.Ref](c)
					h.Ref(normRefs[st.Index]).Size(ui.Px(100), ui.Px(26)).Body(func() {
						ui.Text(c, item, text.Style{Size: 12})
					})
				},
				collection.ListboxOpts[string]{
					Label:      "Normal List",
					ItemTestID: func(s string) string { return "nl-" + s },
				},
			).Size(ui.Px(104), ui.Hug)

			ui.Col(c).Gap(6).Body(func() {
				editorRef = ui.Use[ui.Ref](c)
				ui.Box(c).Ref(editorRef).Focusable().Size(ui.Px(100), ui.Px(24)).TestID("lb-editor")

				collection.Listbox(c, presActive, items,
					func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
						presRefs[st.Index] = ui.Use[ui.Ref](c)
						h.Ref(presRefs[st.Index]).PreserveFocus().Size(ui.Px(100), ui.Px(26)).Body(func() {
							ui.Text(c, item, text.Style{Size: 12})
						})
					},
					collection.ListboxOpts[string]{
						Label:      "Preserve List",
						ItemTestID: func(s string) string { return "pl-" + s },
					},
				).Size(ui.Px(104), ui.Hug)
			})

			collection.Select(c, selVal, items,
				func(c *ui.Ctx, p collection.SelectTriggerParts[string]) {
					trigRef = ui.Use[ui.Ref](c)
					p.Handle.Ref(trigRef).Size(ui.Px(110), ui.Px(28)).Body(func() {
						ui.Text(c, p.Label, text.Style{Size: 12})
					})
				},
				func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
					optRefs[st.Index] = ui.Use[ui.Ref](c)
					h.Ref(optRefs[st.Index]).Size(ui.Px(110), ui.Px(24)).Body(func() {
						ui.Text(c, item, text.Style{Size: 12})
					})
				},
				collection.SelectOpts[string]{
					Label:      "Fruit Select",
					TestID:     "sel-trig",
					ItemTestID: func(s string) string { return "sel-opt-" + s },
				},
			)
		})
	}, uitest.TestRootOpts{Width: 380, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// 1. Clicking a normal Listbox item focuses it quietly (IsFocusVisible == false).
	tv.ClickTestID(t, "nl-Banana")
	if normActive.Peek() != "Banana" || !normRefs[1].IsFocused(nil) || normRefs[1].IsFocusVisible(nil) {
		t.Fatalf("Listbox click: active=%q focused=%v visible=%v, want Banana/true/false",
			normActive.Peek(), normRefs[1].IsFocused(nil), normRefs[1].IsFocusVisible(nil))
	}

	// 2. ArrowDown from quietly focused Listbox item shows FocusVisible == true.
	tv.PressKey(input.KeyDown)
	if !normRefs[2].IsFocused(nil) || !normRefs[2].IsFocusVisible(nil) {
		t.Fatalf("Listbox ArrowDown: focused=%v visible=%v, want true/true",
			normRefs[2].IsFocused(nil), normRefs[2].IsFocusVisible(nil))
	}

	// 3. PreserveFocus Listbox item click selects without stealing focus.
	editorRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.ClickTestID(t, "pl-Cherry")
	if presActive.Peek() != "Cherry" {
		t.Fatalf("PreserveFocus Listbox click active = %q, want Cherry", presActive.Peek())
	}
	if !editorRef.IsFocused(nil) || presRefs[2].IsFocused(nil) || presRefs[2].IsFocusVisible(nil) {
		t.Fatalf("PreserveFocus Listbox click stole focus: editor=%v item=%v visible=%v",
			editorRef.IsFocused(nil), presRefs[2].IsFocused(nil), presRefs[2].IsFocusVisible(nil))
	}

	// 4. Clicking Select trigger opens popup with quiet focus; clicking option commits and restores quiet focus to trigger.
	tv.ClickTestID(t, "sel-trig")
	if optRefs[0] == nil || !optRefs[0].IsFocused(nil) || optRefs[0].IsFocusVisible(nil) {
		t.Fatalf("Select mouse open: opt0 focused=%v visible=%v, want true/false",
			optRefs[0] != nil && optRefs[0].IsFocused(nil), optRefs[0] != nil && optRefs[0].IsFocusVisible(nil))
	}
	tv.ClickTestID(t, "sel-opt-Cherry")
	if selVal.Peek() != "Cherry" || !trigRef.IsFocused(nil) || trigRef.IsFocusVisible(nil) {
		t.Fatalf("Select mouse commit: val=%q trigFocused=%v trigVisible=%v, want Cherry/true/false",
			selVal.Peek(), trigRef.IsFocused(nil), trigRef.IsFocusVisible(nil))
	}

	// 5. Opening Select via keyboard ArrowDown and committing via Enter keeps FocusVisible == true.
	tv.PressKey(input.KeyDown)
	if !optRefs[2].IsFocused(nil) || !optRefs[2].IsFocusVisible(nil) {
		t.Fatalf("Select keyboard open: opt2 focused=%v visible=%v, want true/true",
			optRefs[2].IsFocused(nil), optRefs[2].IsFocusVisible(nil))
	}
	tv.PressKey(input.KeyUp)
	tv.PressKey(input.KeyEnter)
	if selVal.Peek() != "Banana" || !trigRef.IsFocused(nil) || !trigRef.IsFocusVisible(nil) {
		t.Fatalf("Select keyboard commit: val=%q trigFocused=%v trigVisible=%v, want Banana/true/true",
			selVal.Peek(), trigRef.IsFocused(nil), trigRef.IsFocusVisible(nil))
	}
	tv.AssertNoDevWarnings(t)
}
