package edit_test

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestTextAreaMultilineEnterUpDownTabAndZeroParentRebuild(t *testing.T) {
	t.Parallel()
	val := ui.NewState("alpha beta\nhi\nalpha gamma")
	var submitted string
	var editorKey ui.NodeKey
	var lastRender edit.TextAreaRenderState
	builds := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		builds++
		h := edit.TextArea(c, val, edit.TextAreaOpts{
			Style:     text.Style{Size: 14},
			AcceptTab: true,
			Label:     "Notes",
			OnSubmit:  func(s string) { submitted = s },
			Render: func(c *ui.Ctx, st edit.TextAreaRenderState) {
				lastRender = st
				ui.Text(c, st.DisplayText, text.Style{Size: 14})
			},
		}).Size(ui.Px(260), ui.Px(140)).PadAll(8)
		editorKey = h.Key()
	}, uitest.TestRootOpts{Width: 300, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if editorKey == 0 {
		t.Fatal("returned Handle key = 0, want non-zero")
	}

	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		found := false
		for _, n := range tree.Nodes {
			if n.Role == input.RoleTextField && n.Label == "Notes" && n.States&input.AccessMultiline != 0 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected RoleTextField with AccessMultiline, got %+v", tree.Nodes)
		}
	}
	if len(lastRender.LineBoxes) != 3 {
		t.Fatalf("LineBoxes count = %d, want 3", len(lastRender.LineBoxes))
	}

	tv.Focus(editorKey)
	st := tv.Harness().TextInputState()
	if !st.Active {
		t.Fatal("expected TextArea TextInput active on Focus")
	}

	// Caret starts at end (line 2, col 11). Up -> end of "hi" (offset 13). Up -> col ~10 on line 0.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUp})
	if c := st.Client.Selection().Caret(); c != 13 {
		t.Fatalf("after Up to short line, caret = %d, want 13", c)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUp})
	if c := st.Client.Selection().Caret(); c < 8 || c > 10 {
		t.Fatalf("after Up to line 0, caret = %d, expected column preserved near 10", c)
	}

	// Home / End move within current line, not whole document.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	if c := st.Client.Selection().Caret(); c != 0 {
		t.Fatalf("Home on line 0 caret = %d, want 0", c)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	if c := st.Client.Selection().Caret(); c != 10 {
		t.Fatalf("End on line 0 caret = %d, want 10", c)
	}

	// Enter inserts newline; Tab inserts '\t'; Cmd+Enter calls OnSubmit.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	buildsBeforeSteady := builds
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "mid"})
	tv.StepFrame(16 * time.Millisecond)
	if builds != buildsBeforeSteady {
		t.Fatalf("steady TextArea typing rebuilt parent scope (%d -> %d)", buildsBeforeSteady, builds)
	}
	want := "alpha beta\n\tmid\nhi\nalpha gamma"
	if val.Peek() != want {
		t.Fatalf("after Enter+Tab+text, val = %q, want %q", val.Peek(), want)
	}

	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter, Mods: primaryMod()})
	if submitted != want {
		t.Fatalf("Cmd+Enter OnSubmit = %q, want %q", submitted, want)
	}
}

func TestTextAreaPointerTripleClickLineSelectAndScroll(t *testing.T) {
	t.Parallel()
	val := ui.NewState("line zero\nline one\nline two\nline three\nline four\nline five\nline six")
	sc := &ui.ScrollState{}
	var editorKey ui.NodeKey
	var lastRender edit.TextAreaRenderState

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		editorKey = edit.TextArea(c, val, edit.TextAreaOpts{
			Style:  text.Style{Size: 14},
			Scroll: sc,
			Render: func(c *ui.Ctx, st edit.TextAreaRenderState) {
				lastRender = st
				ui.Text(c, st.DisplayText, text.Style{Size: 14})
			},
		}).Size(ui.Px(220), ui.Px(60)).PadAll(4).Key()
	}, uitest.TestRootOpts{Width: 260, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tv.Focus(editorKey)
	st := tv.Harness().TextInputState()

	// Triple-click on line 1 ("line one", starting at rune/UTF-16 offset 10) selects only line 1.
	r, _, ok := st.Client.BoundsForRange(input.TextRange{Start: 12, End: 12})
	if !ok {
		t.Fatal("BoundsForRange failed")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: r.X, Y: r.Y + r.H*0.5})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: r.X, Y: r.Y + r.H*0.5, Button: 0, Clicks: 3})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: r.X, Y: r.Y + r.H*0.5, Button: 0})
	if got := lastRender.Buffer.SelectedText(); got != "line one" {
		t.Fatalf("triple-click SelectedText = %q, want %q", got, "line one")
	}

	// PageDown from start scrolls viewport to keep bottom lines visible.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome, Mods: primaryMod()})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyPageDown})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyPageDown})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd, Mods: primaryMod()})
	tv.StepFrame(16 * time.Millisecond)
	_, sy := sc.Offset()
	if sy <= 0 {
		t.Fatalf("expected vertical scroll offset > 0 after moving to bottom, got %.2f", sy)
	}

	// Accessibility LineBoxes are populated on TextArea when AT is active.
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(16 * time.Millisecond)
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	var taNode *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleTextField {
			taNode = &tree.Nodes[i]
			break
		}
	}
	if taNode == nil || len(taNode.LineBoxes) < 2 {
		t.Fatalf("expected TextArea LineBoxes >= 2, got %+v", taNode)
	}
}

func TestTextAreaTextScaleAndAccessToggleSync(t *testing.T) {
	t.Parallel()
	val := ui.NewState("alpha beta\ngamma delta")
	var lastRender edit.TextAreaRenderState

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		edit.TextArea(c, val, edit.TextAreaOpts{
			Style: text.Style{Size: 14},
			Label: "ScaledNotes",
			Render: func(c *ui.Ctx, st edit.TextAreaRenderState) {
				lastRender = st
				ui.Text(c, st.DisplayText, text.Style{Size: 14})
			},
		}).Size(ui.Px(220), ui.Px(120)).PadAll(6)
	}, uitest.TestRootOpts{Width: 260, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	baseCaretH := lastRender.CaretRect.H
	if baseCaretH <= 0 {
		t.Fatalf("expected positive base CaretRect.H, got %v", baseCaretH)
	}

	// Typing while AT is OFF leaves AccessTree nil and keeps CaretRect unscaled.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 20, Y: 20, Button: 0})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 20, Y: 20, Button: 0})
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "x"})
	tv.StepFrame(16 * time.Millisecond)
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		t.Fatalf("expected nil AccessTree while AT is off, got %+v", tree)
	}

	// Changing TextScale to 1.5x updates CaretRect height and triggers LineBoxes when AT turns ON.
	tv.SetTextScale(1.5)
	tv.SetAccessibility(true)
	if lastRender.CaretRect.H <= baseCaretH*1.3 {
		t.Fatalf("expected CaretRect.H to scale with TextScale=1.5: base=%.2f scaled=%.2f", baseCaretH, lastRender.CaretRect.H)
	}
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected non-nil AccessTree after SetAccessibility(true)")
	}
	var taNode *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleTextField && tree.Nodes[i].Label == "ScaledNotes" {
			taNode = &tree.Nodes[i]
			break
		}
	}
	if taNode == nil || len(taNode.LineBoxes) < 2 {
		t.Fatalf("expected scaled TextArea LineBoxes >= 2, got %+v", taNode)
	}
	if taNode.LineBoxes[0].Bounds.H <= baseCaretH*1.3 {
		t.Fatalf("expected AX LineBox[0].Bounds.H scaled >= %.2f, got %.2f", baseCaretH*1.3, taNode.LineBoxes[0].Bounds.H)
	}
}

func TestTextAreaDefaultPaintBlinkCommandsAndContextMenu(t *testing.T) {
	t.Parallel()
	val := ui.NewState("alpha\nbeta")
	caretCol := ui.RGBA(0.9, 0.1, 0.5, 1)
	selCol := ui.RGBA(0.2, 0.6, 0.9, 0.4)
	clipBuf := "gamma"
	var areaKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		areaKey = edit.TextArea(c, val, edit.TextAreaOpts{
			Style:          text.Style{Size: 14},
			CaretColor:     caretCol,
			SelectionColor: selCol,
			ReadClipboard:  func() string { return clipBuf },
			WriteClipboard: func(s string) { clipBuf = s },
		}).Size(ui.Px(200), ui.Px(100)).PadAll(6).Key()
	}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if _, ok := findSceneRectByColor(tv, caretCol); ok {
		t.Fatal("unfocused default TextArea must not paint caret")
	}

	tv.Focus(areaKey)
	tv.StepFrame(0)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("focused default TextArea should paint caret")
	}
	surf := uibridge.Surface(tv.Root())
	if len(surf.WorkScene().LayerOps) != 0 {
		t.Fatalf("expected TextArea caret leafOp fast path (0 LayerOps), got %d", len(surf.WorkScene().LayerOps))
	}
	itemsBeforeBlink := len(surf.WorkScene().Items)

	// Caret blinks off after 530ms via L1 with 0 Elem/item churn and resets on command.
	tv.StepFrame(540 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); ok {
		t.Fatal("expected TextArea caret to blink off after 530ms")
	}
	if got := len(surf.WorkScene().Items); got != itemsBeforeBlink {
		t.Fatalf("TextArea caret blink churned scene items: %d -> %d", itemsBeforeBlink, got)
	}

	tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommand, Text: "selectAll"})
	tv.StepFrame(0)
	if _, ok := findSceneRectByColor(tv, selCol); !ok {
		t.Fatal("expected TextArea selection highlight after selectAll command")
	}
	if out := tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommandEnabled, Text: "copy"}); out != uitest.OutcomeHandled {
		t.Fatalf("SurfaceCommandEnabled(copy) = %v, want OutcomeHandled", out)
	}

	// Right-click context menu Copy works on TextArea.
	clipBuf = ""
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 30, Y: 30, Button: input.ButtonSecondary})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 30, Y: 30, Button: input.ButtonSecondary})
	tv.StepFrame(16 * time.Millisecond)
	copyItem, ok := tv.FindByRole(input.RoleMenuItem, "Copy")
	if !ok {
		t.Fatal("expected TextArea right-click context menu with Copy item")
	}
	tv.Click(copyItem)
	tv.StepFrame(16 * time.Millisecond)
	if clipBuf != "alpha\nbeta" {
		t.Fatalf("after context menu Copy, clipBuf=%q, want %q", clipBuf, "alpha\nbeta")
	}
}

func TestTextAreaOverlayAlignmentClipAndAsymmetricWrap(t *testing.T) {
	t.Parallel()

	t.Run("padded caret selection marked and default clip", func(t *testing.T) {
		val := ui.NewState("")
		caretCol := ui.RGBA(0.95, 0.35, 0.15, 1)
		selCol := ui.RGBA(0.25, 0.55, 0.95, 0.4)
		var areaKey ui.NodeKey

		// Matches Ashley's padded composer at a non-zero surface origin.
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Fill, ui.Fill).PadTRBL(16, 0, 0, 24).Body(func() {
				areaKey = edit.TextArea(c, val, edit.TextAreaOpts{
					Placeholder:    "Leave a note on the table...",
					Style:          text.Style{Size: 14},
					CaretColor:     caretCol,
					SelectionColor: selCol,
				}).Size(ui.Px(260), ui.Px(38)).PadTRBL(6, 4, 6, 10).Key()
			})
		}, uitest.TestRootOpts{Width: 320, Height: 120, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(areaKey)
		tv.StepFrame(0)

		// Caret at offset 0 must sit at (24+10, 16+6) = (34, 22), NOT double-padded (44, 28).
		caretIt, ok := findSceneRectByColor(tv, caretCol)
		if !ok {
			t.Fatal("expected TextArea caret rect")
		}
		if math.Abs(float64(caretIt.Geom[0])-34) > 0.5 || math.Abs(float64(caretIt.Geom[1])-22) > 0.5 {
			t.Fatalf("TextArea caret = (%.2f, %.2f), want (34.00, 22.00)", caretIt.Geom[0], caretIt.Geom[1])
		}

		// Selection rect must align to (34, 22), not double-padded.
		tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "Leave a note"})
		tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommand, Text: "selectAll"})
		tv.StepFrame(0)
		selIt, ok := findSceneRectByColor(tv, selCol)
		if !ok {
			t.Fatal("expected TextArea selection rect")
		}
		if math.Abs(float64(selIt.Geom[0])-34) > 0.5 || math.Abs(float64(selIt.Geom[1])-22) > 0.5 {
			t.Fatalf("TextArea selection = (%.2f, %.2f), want (34.00, 22.00)", selIt.Geom[0], selIt.Geom[1])
		}

		// IME marked underline must align without double-padding.
		st := tv.Harness().TextInputState()
		st.Client.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
		tv.StepFrame(0)
		markIt, ok := findSceneRectByColor(tv, caretCol.WithAlpha(0.85))
		if !ok {
			t.Fatal("expected TextArea IME marked underline rect")
		}
		wantMark, _, ok := st.Client.BoundsForRange(input.TextRange{Start: 0, End: 2})
		if !ok {
			t.Fatal("BoundsForRange(marked) failed")
		}
		wantMarkY := wantMark.Y + max(wantMark.H-1.5, 0)
		if math.Abs(float64(markIt.Geom[0])-wantMark.X) > 0.5 || math.Abs(float64(markIt.Geom[1])-wantMarkY) > 0.5 {
			t.Fatalf("TextArea marked underline = (%.2f, %.2f), want (%.2f, %.2f)",
				markIt.Geom[0], markIt.Geom[1], wantMark.X, wantMarkY)
		}

		// Overflowing multiline text without Scroll must be clipped to root bounds (24, 16, 260, 38).
		st.Client.UnmarkText()
		val.Set("line 1\nline 2\nline 3\nline 4\nline 5")
		tv.StepFrame(0)
		ws := uibridge.Surface(tv.Root()).WorkScene()
		hasRootClip := false
		for _, cn := range ws.Clips {
			if math.Abs(float64(cn.Rect[0])-24) < 0.5 && math.Abs(float64(cn.Rect[1])-16) < 0.5 &&
				math.Abs(float64(cn.Rect[2])-260) < 0.5 && math.Abs(float64(cn.Rect[3])-38) < 0.5 {
				hasRootClip = true
				break
			}
		}
		if !hasRootClip {
			t.Fatalf("expected TextArea without Scroll to clip overflowing content to [24 16 260 38], got clips=%+v", ws.Clips)
		}
	})

	t.Run("asymmetric padding uses exact content width for wrapping", func(t *testing.T) {
		// With W=140 and PadTRBL(4, 2, 4, 34), exact content width is 104px,
		// whereas the old rootW - ox*2 formula yielded 140 - 68 = 72px.
		// Pick a string that fits in ~95px (1 line at 104px, 2 lines at 72px).
		val := ui.NewState("hello world ok")
		buf := edit.NewTextBuffer("hello world ok")
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			edit.TextArea(c, val, edit.TextAreaOpts{
				Buffer: buf,
				Style:  text.Style{Size: 13},
			}).Size(ui.Px(140), ui.Px(80)).PadTRBL(4, 2, 4, 34)
		}, uitest.TestRootOpts{Width: 180, Height: 120, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)

		// Caret is at the end of the string: if it stayed on 1 line, caret Y == 0.
		cr := buf.CaretRect()
		if cr.Y > 1 {
			t.Fatalf("asymmetric padding wrapped prematurely: CaretRect=%+v (expected single line)", cr)
		}
	})
}

func TestTextAreaOnTextInput(t *testing.T) {
	t.Parallel()
	val := ui.NewState("ab")
	var fieldKey ui.NodeKey
	var seen []string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextArea(c, val, edit.TextAreaOpts{
			Style: text.Style{Size: 13},
			OnTextInput: func(ev *ui.InputEvent) {
				seen = append(seen, ev.Text)
				if ev.Text == "X" {
					ev.StopPropagation()
				}
			},
		}).Size(ui.Px(200), ui.Px(80)).Key()
	}, uitest.TestRootOpts{Width: 240, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.Focus(fieldKey)
	tv.StepFrame(0)

	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "X"})
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "c"})
	tv.StepFrame(16 * time.Millisecond)

	if len(seen) != 2 || seen[0] != "X" || seen[1] != "c" {
		t.Fatalf("OnTextInput seen = %v, want [X c]", seen)
	}
	if val.Peek() != "abc" {
		t.Fatalf("val = %q, want %q (consumed X should not insert)", val.Peek(), "abc")
	}
}
