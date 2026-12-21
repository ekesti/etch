package collection_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestTagInputEnterDelimiterBackspaceRemovePasteDupAndMax(t *testing.T) {
	t.Parallel()
	tags := ui.NewState([]string{"go"})
	draft := ui.NewState("")
	var added, removed, rejected []string
	var removeFirstKey ui.NodeKey
	var inputKey ui.NodeKey
	clipText := "rust, zig; extra"

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.TagInput(c, collection.TagInputOpts{
				Tags:          tags,
				Draft:         draft,
				Delimiters:    []string{",", ";"},
				MaxTags:       4,
				Label:         "Skills",
				Style:         text.Style{Size: 13},
				ReadClipboard: func() string { return clipText },
				OnAdd:         func(tag string) { added = append(added, tag) },
				OnRemove:      func(tag string, _ int) { removed = append(removed, tag) },
				OnReject:      func(tag, reason string) { rejected = append(rejected, tag+":"+reason) },
				RenderTag: func(c *ui.Ctx, p collection.TagChipParts) {
					p.Handle.Size(ui.Px(70), ui.Px(24)).Body(func() {
						ui.Text(c, p.Tag, text.Style{Size: 12})
						bh := p.Remove(ui.Box(c).Size(ui.Px(16), ui.Px(16)))
						if p.Index == 0 {
							removeFirstKey = bh.Key()
						}
					})
				},
				RenderInput: func(c *ui.Ctx, st edit.TextInputRenderState) {
					inputKey = st.Handle.Key()
					st.Handle.Size(ui.Px(120), ui.Px(24)).Body(func() {
						ui.Text(c, st.DisplayText, text.Style{Size: 13})
					})
				},
			}).Pos(10, 10)
		})
	}, uitest.TestRootOpts{Width: 420, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify accessible group & remove button label.
	tree, _ := tv.Harness().AccessTree()
	var foundGroup, foundRemove bool
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleGroup && tree.Nodes[i].Label == "Skills" {
			foundGroup = true
		}
		if tree.Nodes[i].Role == input.RoleButton && tree.Nodes[i].Label == "Remove go" {
			foundRemove = true
		}
	}
	if !foundGroup || !foundRemove {
		t.Fatalf("expected RoleGroup('Skills') and RoleButton('Remove go'), got group=%v remove=%v", foundGroup, foundRemove)
	}

	tv.Focus(inputKey)
	tv.StepFrame(16 * time.Millisecond)

	// 1. Add on Enter.
	ti := tv.Harness().TextInputState()
	if !ti.Active {
		t.Fatal("expected TagInput text input active on focus")
	}
	ti.Client.ReplaceText(nil, "python")
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"go", "python"}) {
		t.Fatalf("after Enter tags = %v, want [go python]", tags.Peek())
	}
	if draft.Peek() != "" {
		t.Fatalf("draft should clear after Enter commit, got %q", draft.Peek())
	}

	// 2. Duplicate rejection (case-insensitive by default).
	ti.Client.ReplaceText(nil, "GO")
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"go", "python"}) {
		t.Fatalf("duplicate tag should be rejected: %v", tags.Peek())
	}
	if !slices.Contains(rejected, "GO:duplicate") {
		t.Fatalf("expected GO:duplicate rejection, got %v", rejected)
	}

	// 3. Delimiter commit (typing comma after text).
	draft.Set("")
	tv.StepFrame(16 * time.Millisecond)
	ti.Client.ReplaceText(nil, "lua,")
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"go", "python", "lua"}) {
		t.Fatalf("after delimiter tags = %v, want [go python lua]", tags.Peek())
	}
	if draft.Peek() != "" {
		t.Fatalf("draft should clear after delimiter commit, got %q", draft.Peek())
	}

	// 4. Backspace on empty draft pops last tag ("lua").
	tv.PressKey(input.KeyBackspace)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"go", "python"}) {
		t.Fatalf("after Backspace tags = %v, want [go python]", tags.Peek())
	}

	// 5. Paste-to-split on delimiter with MaxTags=4 enforcement.
	// Current: [go, python] (2 tags). Clipboard: "rust, zig; extra" -> adds rust & zig, rejects extra:max.
	tv.PressKey(input.KeyV, input.ModPrimary)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"go", "python", "rust", "zig"}) {
		t.Fatalf("after paste tags = %v, want [go python rust zig]", tags.Peek())
	}
	if !slices.Contains(rejected, "extra:max") {
		t.Fatalf("expected extra:max rejection, got %v", rejected)
	}
	if draft.Peek() != "" {
		t.Fatalf("draft should clear after paste, got %q", draft.Peek())
	}

	// 6. Remove chip via its remove button (keyboard Enter on remove button).
	tv.Focus(removeFirstKey)
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"python", "rust", "zig"}) {
		t.Fatalf("after chip remove tags = %v, want [python rust zig]", tags.Peek())
	}
	if !slices.Equal(removed, []string{"lua", "go"}) {
		t.Fatalf("removed = %v, want [lua go]", removed)
	}
	tv.AssertNoDevWarnings(t)
}

func TestTagInputSuggestionsAndModifiedKeyPassthrough(t *testing.T) {
	t.Parallel()
	tags := ui.NewState([]string(nil))
	draft := ui.NewState("")
	var inputKey ui.NodeKey
	shortcutHits := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.OnWindowShortcut(c, input.KeyEnter, input.ModPrimary, func() {
			shortcutHits++
		}, ui.ShortcutOpts{AllowInTextInput: true})
		ui.OnWindowShortcut(c, input.KeyEnter, input.ModAlt, func() {
			shortcutHits++
		}, ui.ShortcutOpts{AllowInTextInput: true})

		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.TagInput(c, collection.TagInputOpts{
				Tags:        tags,
				Draft:       draft,
				Label:       "Labels",
				Suggestions: []string{"Alpha", "Beta", "Gamma", "Alabaster"},
				Style:       text.Style{Size: 13},
				RenderSuggestion: func(c *ui.Ctx, h ui.Node, item string, _ collection.TagSuggestionState) {
					h.Size(ui.Px(140), ui.Px(24)).Body(func() {
						ui.Text(c, item, text.Style{Size: 13})
					})
				},
				RenderInput: func(c *ui.Ctx, st edit.TextInputRenderState) {
					inputKey = st.Handle.Key()
					st.Handle.Size(ui.Px(140), ui.Px(26)).Body(func() {
						ui.Text(c, st.DisplayText, text.Style{Size: 13})
					})
				},
			}).Pos(20, 20)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// ComboBox role when suggestions are provided.
	tree, _ := tv.Harness().AccessTree()
	var foundCombo bool
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleComboBox && tree.Nodes[i].Label == "Labels" {
			foundCombo = true
		}
	}
	if !foundCombo {
		t.Fatal("expected RoleComboBox when Suggestions are configured")
	}

	tv.Focus(inputKey)
	tv.StepFrame(16 * time.Millisecond)

	// Filter to "al" -> ["Alpha", "Alabaster"], ArrowDown to "Alabaster", Enter commits.
	ti := tv.Harness().TextInputState()
	ti.Client.ReplaceText(nil, "al")
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyDown)
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"Alabaster"}) {
		t.Fatalf("after suggestion Enter tags = %v, want [Alabaster]", tags.Peek())
	}

	// Open suggestions via ArrowDown, then dismiss with Escape.
	tv.PressKey(input.KeyDown)
	tv.StepFrame(16 * time.Millisecond)
	tree, _ = tv.Harness().AccessTree()
	var listOpen bool
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleList {
			listOpen = true
		}
	}
	if !listOpen {
		t.Fatal("expected suggestions popup RoleList to open on ArrowDown")
	}
	tv.PressKey(input.KeyEscape)
	tv.StepFrame(16 * time.Millisecond)
	tree, _ = tv.Harness().AccessTree()
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleList {
			t.Fatal("expected suggestions popup closed on Escape")
		}
	}

	// Modified Enter (ModPrimary+Enter and Alt+Enter) must NOT add tag and MUST fire window shortcut.
	ti.Client.ReplaceText(nil, "beta")
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter, input.ModPrimary)
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter, input.ModAlt)
	tv.StepFrame(16 * time.Millisecond)
	if shortcutHits != 2 {
		t.Fatalf("shortcutHits = %d, want 2", shortcutHits)
	}
	if !slices.Equal(tags.Peek(), []string{"Alabaster"}) {
		t.Fatalf("modified Enter should not commit draft, got tags=%v", tags.Peek())
	}
	tv.AssertNoDevWarnings(t)
}

func TestTagInputDisabled(t *testing.T) {
	t.Parallel()
	tags := ui.NewState([]string{"locked"})
	draft := ui.NewState("new")
	var removeKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		collection.TagInput(c, collection.TagInputOpts{
			Tags:     tags,
			Draft:    draft,
			Disabled: true,
			Label:    "DisabledTags",
			RenderTag: func(c *ui.Ctx, p collection.TagChipParts) {
				p.Handle.Size(ui.Px(60), ui.Px(24)).Body(func() {
					removeKey = p.Remove(ui.Box(c).Size(ui.Px(16), ui.Px(16))).Key()
				})
			},
		})
	}, uitest.TestRootOpts{Width: 240, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tv.Focus(removeKey)
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyEnter)
	tv.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"locked"}) {
		t.Fatalf("disabled TagInput mutated tags: %v", tags.Peek())
	}
	tv.AssertNoDevWarnings(t)
}

func TestTagInputSingleRootInGrid(t *testing.T) {
	t.Parallel()
	tags := ui.NewState([]string{"a"})
	draft := ui.NewState("")

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Grid(c).GridCols(ui.TrackFixed(120), ui.TrackFixed(120)).Size(ui.Px(240), ui.Px(100)).Body(func() {
			collection.TagInput(c, collection.TagInputOpts{
				Tags:   tags,
				Draft:  draft,
				TestID: "grid-tags",
			}).Size(ui.Px(120), ui.Px(30))
			ui.Box(c).Size(ui.Px(120), ui.Px(30)).TestID("grid-sibling")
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
