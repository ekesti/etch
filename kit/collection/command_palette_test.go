package collection_test

import (
	"runtime"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func primaryModCP() input.Modifiers {
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return input.ModSuper
	}
	return input.ModCtrl
}

func isFocusedCP(tv *uitest.TestRoot, key ui.NodeKey) bool {
	k, ok := tv.Root().FocusedKey()
	return ok && k == key
}

func TestCommandPaletteFilterGroupsEmptyAndARIA(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	query := ui.NewState("")
	var renderedGroups []string
	var emptyShown bool
	var emptyQuery string

	items := []collection.CommandItem{
		{ID: "save", Label: "Save File", Group: "File", Keywords: []string{"write", "disk"}, Shortcut: "Cmd+S"},
		{ID: "copy", Label: "Copy", Group: "Edit", Keywords: []string{"clipboard"}},
		{ID: "open", Label: "Open File", Group: "File", Keywords: []string{"load"}},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			renderedGroups = nil
			emptyShown = false
			collection.CommandPalette(c, open, query, items, collection.CommandPaletteOpts{
				Label:       "Commands",
				Placeholder: "Type a command...",
				RenderInput: func(c *ui.Ctx, p collection.CommandPaletteInputParts) {
					p.Handle.Size(ui.Px(240), ui.Px(28)).TestID("cp-input").Body(func() {
						ui.Text(c, p.Query, text.Style{Size: 13})
					})
				},
				RenderGroup: func(c *ui.Ctx, h ui.Node, group string) {
					renderedGroups = append(renderedGroups, group)
					h.Size(ui.Px(240), ui.Px(20)).Body(func() {
						ui.Text(c, group, text.Style{Size: 11})
					})
				},
				RenderItem: func(c *ui.Ctx, h ui.Node, item collection.CommandItem, _ collection.CommandItemState) {
					h.Size(ui.Px(240), ui.Px(24)).TestID("cmd-" + item.ID).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
				RenderEmpty: func(c *ui.Ctx, h ui.Node, q string) {
					emptyShown = true
					emptyQuery = q
					h.Size(ui.Px(240), ui.Px(24)).TestID("cp-empty").Body(func() {
						ui.Text(c, "No results", text.Style{Size: 12})
					})
				},
			})
		})
	}, uitest.TestRootOpts{Width: 360, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Open palette and verify ARIA roles + first-seen group deduplication (File, Edit).
	open.Set(true)
	tv.Settle(10)

	tree := tv.AccessTree()
	var hasDlg, hasCombo, hasList bool
	listItems := 0
	for _, n := range tree.Nodes {
		switch n.Role {
		case input.RoleDialog:
			if n.Label == "Commands" {
				hasDlg = true
			}
		case input.RoleComboBox:
			if n.States&input.AccessExpanded != 0 && n.HasPopup == input.PopupListBox {
				hasCombo = true
			}
		case input.RoleList:
			hasList = true
		case input.RoleListItem:
			listItems++
		}
	}
	if !hasDlg || !hasCombo || !hasList || listItems != 3 {
		t.Fatalf("ARIA mismatch: dialog=%v combo=%v list=%v items=%d", hasDlg, hasCombo, hasList, listItems)
	}
	if !slices.Equal(renderedGroups, []string{"File", "Edit"}) {
		t.Fatalf("renderedGroups = %v, want [File Edit]", renderedGroups)
	}

	// Filter by keyword ("clipboard") via typing TextInput.
	for _, r := range "CLIP" {
		tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: string(r)})
	}
	tv.Settle(10)
	if _, ok := tv.FindByTestID("cmd-copy"); !ok {
		t.Fatal("expected keyword filter 'CLIP' to match Copy (keyword: clipboard)")
	}
	if _, ok := tv.FindByTestID("cmd-save"); ok {
		t.Fatal("expected Save File to be filtered out by 'CLIP'")
	}

	// Empty state when nothing matches.
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "zzzz"})
	tv.Settle(10)
	if !emptyShown || emptyQuery != "CLIPzzzz" {
		t.Fatalf("emptyShown=%v emptyQuery=%q, want true, CLIPzzzz", emptyShown, emptyQuery)
	}
	tv.MustFindByTestID(t, "cp-empty")

	// Close resets query by default.
	open.Set(false)
	tv.Settle(10)
	if query.Peek() != "" {
		t.Fatalf("query after close = %q, want empty", query.Peek())
	}
	tv.AssertNoDevWarnings(t)
}

func TestCommandPaletteKeyboardNavigationDisabledAndFocusRestore(t *testing.T) {
	t.Parallel()
	open := ui.NewState(false)
	query := ui.NewState("")
	var picked []string
	var trigKey ui.NodeKey
	var shortcutFired int
	var activeID string

	items := []collection.CommandItem{
		{ID: "first", Label: "First", Disabled: true, OnSelect: func() { picked = append(picked, "first") }},
		{ID: "second", Label: "Second", OnSelect: func() { picked = append(picked, "second") }},
		{ID: "third", Label: "Third", Disabled: true, OnSelect: func() { picked = append(picked, "third") }},
		{ID: "fourth", Label: "Fourth", OnSelect: func() { picked = append(picked, "fourth") }},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			ui.OnWindowShortcut(c, input.KeyEnter, input.ModCtrl, func() {
				shortcutFired++
			}, ui.ShortcutOpts{ModalExempt: true, AllowInTextInput: true})

			trigKey = ui.Box(c).Pos(10, 10).Size(ui.Px(80), ui.Px(28)).Focusable().
				TestID("cp-trigger").Key()

			collection.CommandPalette(c, open, query, items, collection.CommandPaletteOpts{
				Label: "Palette",
				RenderItem: func(c *ui.Ctx, h ui.Node, item collection.CommandItem, st collection.CommandItemState) {
					if st.Active {
						activeID = item.ID
					}
					h.Size(ui.Px(200), ui.Px(24)).TestID("nav-" + item.ID)
				},
			})
		})
	}, uitest.TestRootOpts{Width: 360, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Focus trigger, open palette -> initial active skips disabled "first" -> "second".
	tv.Focus(trigKey)
	open.Set(true)
	tv.Settle(10)
	if activeID != "second" {
		t.Fatalf("initial activeID = %q, want second (skipping disabled first)", activeID)
	}

	// ArrowDown skips disabled "third" -> "fourth".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if activeID != "fourth" {
		t.Fatalf("after Down: activeID = %q, want fourth", activeID)
	}

	// ArrowDown wraps skipping disabled "first" -> "second".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if activeID != "second" {
		t.Fatalf("after wrap Down: activeID = %q, want second", activeID)
	}

	// End -> "fourth", Home -> "second", Up wraps -> "fourth".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.StepFrame(16 * time.Millisecond)
	if activeID != "fourth" {
		t.Fatalf("after End: activeID = %q, want fourth", activeID)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.StepFrame(16 * time.Millisecond)
	if activeID != "second" {
		t.Fatalf("after Home: activeID = %q, want second", activeID)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUp})
	tv.StepFrame(16 * time.Millisecond)
	if activeID != "fourth" {
		t.Fatalf("after Up wrap: activeID = %q, want fourth", activeID)
	}

	// Modified Enter (Ctrl+Enter) must NOT select and MUST fire OnWindowShortcut.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter, Mods: input.ModCtrl})
	tv.StepFrame(16 * time.Millisecond)
	if len(picked) != 0 || !open.Peek() || shortcutFired != 1 {
		t.Fatalf("Ctrl+Enter: picked=%v open=%v shortcutFired=%d, want [] true 1", picked, open.Peek(), shortcutFired)
	}

	// Plain Enter selects "fourth", closes palette, and restores focus to trigger.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.Settle(10)
	if !slices.Equal(picked, []string{"fourth"}) || open.Peek() {
		t.Fatalf("plain Enter: picked=%v open=%v, want [fourth] false", picked, open.Peek())
	}
	if !isFocusedCP(tv, trigKey) {
		t.Fatal("expected focus restored to trigger after CommandPalette selection close")
	}

	// Re-open and dismiss with Escape -> restores focus to trigger.
	open.Set(true)
	tv.Settle(10)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	tv.Settle(10)
	if open.Peek() {
		t.Fatal("expected Escape to close CommandPalette")
	}
	if !isFocusedCP(tv, trigKey) {
		t.Fatal("expected focus restored to trigger after Escape close")
	}
	tv.AssertNoDevWarnings(t)
}

func TestCommandPaletteRealTextInputIMESelectionClipboardAndStableKeys(t *testing.T) {
	t.Parallel()
	open := ui.NewState(true)
	query := ui.NewState("")
	clip := "open"
	rowMounts := make(map[string]int)

	items := []collection.CommandItem{
		{ID: "save", Label: "Save File", Group: "File"},
		{ID: "open", Label: "Open File", Group: "File"},
		{ID: "nihongo", Label: "日本語コマンド", Group: "Locale"},
	}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.CommandPalette(c, open, query, items, collection.CommandPaletteOpts{
				Label:          "Commands",
				Placeholder:    "Search...",
				Style:          text.Style{Size: 13},
				ReadClipboard:  func() string { return clip },
				WriteClipboard: func(s string) { clip = s },
				RenderItem: func(c *ui.Ctx, h ui.Node, item collection.CommandItem, _ collection.CommandItemState) {
					ui.Use(c, func(mounted *bool) {
						*mounted = true
						rowMounts[item.ID]++
					})
					h.Size(ui.Px(220), ui.Px(24)).TestID("stable-" + item.ID).Body(func() {
						ui.Text(c, item.Label, text.Style{Size: 13})
					})
				},
			})
		})
	}, uitest.TestRootOpts{Width: 360, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.Settle(10)

	// Real TextInput client must be active on focus (supporting IME/CJK, caret, selection, clipboard).
	ti := tv.Harness().TextInputState()
	if ti.Client == nil {
		t.Fatal("expected real TextInputClient to be active when CommandPalette opens")
	}

	// Paste from clipboard ("open") -> filters list so "open" moves from index 1 -> index 0
	// without unmounting/remounting the "open" row!
	if rowMounts["open"] != 1 {
		t.Fatalf("initial rowMounts[open] = %d, want 1", rowMounts["open"])
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyV, Mods: primaryModCP()})
	tv.Settle(10)
	if query.Peek() != "open" {
		t.Fatalf("after paste query = %q, want %q", query.Peek(), "open")
	}
	if rowMounts["open"] != 1 {
		t.Fatalf("filtering shifted index and remounted row 'open': mounts = %d, want 1", rowMounts["open"])
	}

	// Caret navigation + mid-string edit: Left twice ("op|en"), insert "X" -> "opXen".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "X"})
	tv.Settle(10)
	if query.Peek() != "opXen" {
		t.Fatalf("after mid-string edit query = %q, want %q", query.Peek(), "opXen")
	}

	// Select-all + copy updates clipboard; IME marked composition + commit filters CJK command.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: primaryModCP()})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyC, Mods: primaryModCP()})
	tv.StepFrame(16 * time.Millisecond)
	if clip != "opXen" {
		t.Fatalf("after copy clipboard = %q, want %q", clip, "opXen")
	}

	ti.Client.SetMarkedText(nil, "にほん", input.TextRange{Start: 3, End: 3})
	tv.StepFrame(16 * time.Millisecond)
	ti.Client.ReplaceText(nil, "日本")
	tv.Settle(10)
	if query.Peek() != "日本" {
		t.Fatalf("after IME commit query = %q, want %q", query.Peek(), "日本")
	}
	tv.MustFindByTestID(t, "stable-nihongo")
	tv.AssertNoDevWarnings(t)
}
