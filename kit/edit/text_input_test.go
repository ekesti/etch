package edit_test

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestTextInputUTF16IMEClipboardUndoWordNavAndZeroParentRebuild(t *testing.T) {
	t.Parallel()
	val := ui.NewState("")
	var submitted, clipBuf string
	var canceled int
	var changes []string
	var fieldKey ui.NodeKey
	builds := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		builds++
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			var h ui.Node
			ui.Key(c, "search", func() {
				h = edit.TextInput(c, val, edit.TextInputOpts{
					Purpose:        input.TextPurposeSearch,
					Placeholder:    "Search...",
					Style:          text.Style{Size: 14},
					Label:          "Search",
					Description:    "Filter items",
					TestID:         "search-input",
					OnChange:       func(s string) { changes = append(changes, s) },
					OnSubmit:       func(s string) { submitted = s },
					OnCancel:       func() { canceled++ },
					ReadClipboard:  func() string { return clipBuf },
					WriteClipboard: func(s string) { clipBuf = s },
				}).Size(ui.Px(260), ui.Px(36)).PadXY(10, 8)
			})
			fieldKey = h.Key()
		})
	}, uitest.TestRootOpts{Width: 320, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if fieldKey == 0 {
		t.Fatal("returned Handle key = 0, want non-zero")
	}

	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		found := false
		for _, n := range tree.Nodes {
			if n.Role == input.RoleTextField && n.Label == "Search" && n.TestID == "search-input" && n.States&input.AccessSearch != 0 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected RoleTextField AccessSearch node, got %+v", tree.Nodes)
		}
	}

	tv.Focus(fieldKey)
	st := tv.Harness().TextInputState()
	if !st.Active {
		t.Fatal("expected TextInput to become active on Focus")
	}

	// IME composition -> commit "😀hi"
	st.Client.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
	if mr, ok := st.Client.MarkedRange(); !ok || mr != (input.TextRange{Start: 0, End: 2}) {
		t.Fatalf("MarkedRange = %+v (ok=%v), want 0..2", mr, ok)
	}
	st.Client.ReplaceText(nil, "😀hi")
	if val.Peek() != "😀hi" {
		t.Fatalf("val after IME commit = %q, want 😀hi", val.Peek())
	}

	// Shift+Left selection & copy
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft, Mods: input.ModShift})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyC, Mods: primaryMod()})
	if clipBuf != "h" {
		t.Fatalf("clipboard copy = %q, want %q", clipBuf, "h")
	}

	// Home + Delete surrogate deletes whole '😀'.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDelete})
	if val.Peek() != "hi" {
		t.Fatalf("after Home+Delete surrogate rune val = %q, want %q", val.Peek(), "hi")
	}

	// Paste + Submit + Cancel
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyV, Mods: primaryMod()})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	if submitted != "hhi" {
		t.Fatalf("OnSubmit = %q, want %q", submitted, "hhi")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
	if canceled != 1 {
		t.Fatalf("OnCancel count = %d, want 1", canceled)
	}

	// Steady typing must not rebuild parent scope.
	buildsBeforeSteady := builds
	st.Client.ReplaceText(nil, "abc")
	tv.StepFrame(16 * time.Millisecond)
	if builds != buildsBeforeSteady {
		t.Fatalf("steady TextInput typing rebuilt root (%d -> %d)", buildsBeforeSteady, builds)
	}

	// Undo / Redo via Cmd+Z / Cmd+Shift+Z.
	// Caret after Paste("h") at Home was at index 1 ("h|hi"), so "abc" made "habchi".
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyZ, Mods: primaryMod()})
	if val.Peek() != "hhi" {
		t.Fatalf("after Cmd+Z, val = %q, want %q", val.Peek(), "hhi")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyZ, Mods: primaryMod() | input.ModShift})
	if val.Peek() != "habchi" {
		t.Fatalf("after Cmd+Shift+Z, val = %q, want %q", val.Peek(), "habchi")
	}

	// Word navigation & Alt+Backspace word delete.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: primaryMod()})
	st.Client.ReplaceText(nil, "one two three")
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft, Mods: wordMod()})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyBackspace, Mods: wordMod()})
	if val.Peek() != "one three" {
		t.Fatalf("after Alt+Left + Alt+Backspace, val = %q, want %q", val.Peek(), "one three")
	}

	// External clear via val.Set("") syncs cleanly back to empty buffer.
	val.Set("")
	tv.StepFrame(16 * time.Millisecond)
	if st.Client.Selection().Range != (input.TextRange{}) {
		t.Fatalf("expected reset selection after external clear, got %+v", st.Client.Selection())
	}
	_ = changes
}

func TestTextInputBackspaceDoesNotSwallowNextTextInput(t *testing.T) {
	t.Parallel()
	val := ui.NewState("")
	var fieldKey ui.NodeKey
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{}).
			Size(ui.Px(200), ui.Px(30)).
			Key()
	}, uitest.TestRootOpts{Width: 240, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.Focus(fieldKey)

	steps := []struct {
		ev   uitest.Event
		want string
	}{
		{uitest.Event{Kind: uitest.TextInput, Text: "a"}, "a"},
		{uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyBackspace}, ""},
		{uitest.Event{Kind: uitest.TextInput, Text: "b"}, "b"},
		{uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyBackspace}, ""},
		{uitest.Event{Kind: uitest.TextInput, Text: "c"}, "c"},
	}
	for i, s := range steps {
		tv.SendEvent(s.ev)
		if got := val.Peek(); got != s.want {
			t.Fatalf("step %d (%+v): val = %q, want %q", i, s.ev, got, s.want)
		}
	}
}

func TestTextInputPointerClickDoubleTripleAndDragSelect(t *testing.T) {
	t.Parallel()
	val := ui.NewState("hello world")
	var fieldKey ui.NodeKey
	var lastRender edit.TextInputRenderState

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Style: text.Style{Size: 14},
			Render: func(c *ui.Ctx, st edit.TextInputRenderState) {
				lastRender = st
				ui.Text(c, st.DisplayText, text.Style{Size: 14})
			},
		}).Size(ui.Px(260), ui.Px(36)).PadXY(10, 8).Key()
	}, uitest.TestRootOpts{Width: 300, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Focus first to inspect shaped BoundsForRange in window coords.
	tv.Focus(fieldKey)
	st := tv.Harness().TextInputState()
	r1, _, ok1 := st.Client.BoundsForRange(input.TextRange{Start: 1, End: 1})
	r2, _, ok2 := st.Client.BoundsForRange(input.TextRange{Start: 9, End: 9})
	if !ok1 || !ok2 {
		t.Fatal("BoundsForRange failed")
	}

	// Single click inside already-focused field moves caret near offset 1.
	tv.Root().Blur()
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: r1.X, Y: r1.Y + r1.H*0.5})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0})
	if fk, ok := tv.Root().FocusedKey(); !ok || fk != fieldKey {
		t.Fatal("expected PointerDown to focus TextInput")
	}
	if sel := st.Client.Selection().Range; sel.Start != 1 || sel.End != 1 {
		t.Fatalf("single click sel = %+v, want 1..1", sel)
	}

	// Click inside already-focused field at offset 9 moves caret to 9.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: r2.X, Y: r2.Y + r2.H*0.5})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: r2.X, Y: r2.Y + r2.H*0.5, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: r2.X, Y: r2.Y + r2.H*0.5, Button: 0})
	if sel := st.Client.Selection().Range; sel.Start != 9 || sel.End != 9 {
		t.Fatalf("click inside already-focused sel = %+v, want 9..9", sel)
	}

	// Drag with SetCapture from offset 1 to offset 9 extends selection.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: r1.X, Y: r1.Y + r1.H*0.5})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: r2.X, Y: r2.Y + r2.H*0.5})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: r2.X, Y: r2.Y + r2.H*0.5, Button: 0})
	if got := lastRender.Buffer.SelectedText(); got != "ello wor" {
		t.Fatalf("drag SelectedText = %q, want %q", got, "ello wor")
	}

	// Double-click selects word "hello".
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0, Clicks: 2})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0})
	if got := lastRender.Buffer.SelectedText(); got != "hello" {
		t.Fatalf("double-click SelectedText = %q, want %q", got, "hello")
	}

	// Triple-click selects all.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0, Clicks: 3})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: r1.X, Y: r1.Y + r1.H*0.5, Button: 0})
	if got := lastRender.Buffer.SelectedText(); got != "hello world" {
		t.Fatalf("triple-click SelectedText = %q, want %q", got, "hello world")
	}
}

func TestTextInputPasswordAndAccessActions(t *testing.T) {
	t.Parallel()
	val := ui.NewState("secret")
	var clipBuf string
	var fieldKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Password:       true,
			Label:          "Password",
			Invalid:        true,
			WriteClipboard: func(s string) { clipBuf = s },
		}).Size(ui.Px(200), ui.Px(32)).Key()
	}, uitest.TestRootOpts{Width: 240, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	var pwNode uitest.AccessNode
	found := false
	for _, n := range tree.Nodes {
		if n.Role == input.RoleTextField && n.Label == "Password" {
			pwNode = n
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected Password RoleTextField, got %+v", tree.Nodes)
	}
	if pwNode.States&(input.AccessPassword|input.AccessInvalid) != (input.AccessPassword | input.AccessInvalid) {
		t.Fatalf("unexpected States = %v", pwNode.States)
	}
	if pwNode.Value != "••••••" {
		t.Fatalf("password AccessNode.Value = %q, want masked bullets", pwNode.Value)
	}

	// Copy on password field must not leak plaintext to clipboard.
	tv.Focus(fieldKey)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: primaryMod()})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyC, Mods: primaryMod()})
	if clipBuf != "" {
		t.Fatalf("password copy leaked %q", clipBuf)
	}

	// AccessSetValue, AccessSelectText, AccessInsertText actions.
	tv.SendEvent(uitest.Event{Kind: uitest.AccessAction, ID: pwNode.ID, Action: input.AccessSetValue, Text: "hunter2"})
	if val.Peek() != "hunter2" {
		t.Fatalf("AccessSetValue -> %q, want hunter2", val.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.AccessAction, ID: pwNode.ID, Action: input.AccessSelectText, From: 0, To: 6})
	tv.SendEvent(uitest.Event{Kind: uitest.AccessAction, ID: pwNode.ID, Action: input.AccessInsertText, Text: "pw"})
	if val.Peek() != "pw2" {
		t.Fatalf("AccessSelectText+AccessInsertText -> %q, want pw2", val.Peek())
	}
}

func TestTextInputOnKeyDownInterceptAndCustomTextLayout(t *testing.T) {
	t.Parallel()
	val := ui.NewState("hello")
	buf := edit.NewTextBuffer("hello")
	var intercepted []input.Key
	var fieldKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Buffer: buf,
			Style:  text.Style{Size: 14},
			OnKeyDown: func(ev *ui.InputEvent) {
				intercepted = append(intercepted, ev.Key)
				if ev.Key == input.KeyUp || ev.Key == input.KeyTab {
					ev.StopPropagation()
				}
			},
			Render: func(c *ui.Ctx, st edit.TextInputRenderState) {
				ui.RichText(c, ui.TextSpan{Text: st.DisplayText}).
					TextStyle(ui.TextStyle{Size: 14}).
					OnLayout(func(bounds, _ geom.RectF) {
						if st.OnTextLayout != nil {
							st.OnTextLayout(bounds)
						}
					})
			},
		}).Size(ui.Px(200), ui.Px(32)).PadXY(8, 6).Key()
	}, uitest.TestRootOpts{Width: 240, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tv.Focus(fieldKey)
	st := tv.Harness().TextInputState()
	// KeyUp handled in OnKeyDown must not be swallowed into Home by TextInput.
	buf.SetSelectionRunes(3, 3)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUp})
	if st.Client.Selection().Caret() != 3 {
		t.Fatalf("expected KeyUp intercepted by OnKeyDown to leave caret at 3, got %d", st.Client.Selection().Caret())
	}
	// KeyTab handled in OnKeyDown must not move focus away from field.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	if fk, ok := tv.Root().FocusedKey(); !ok || fk != fieldKey {
		t.Fatal("expected KeyTab intercepted by OnKeyDown to keep focus on TextInput")
	}
	// Click inside custom OnTextLayout bounds positions caret accurately near end of "hello".
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 90, Y: 16})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 90, Y: 16, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 90, Y: 16, Button: 0})
	if got := st.Client.Selection().Caret(); got != 5 {
		t.Fatalf("expected click at end of custom RichText to set caret=5, got %d (intercepted=%v)", got, intercepted)
	}
}

func TestTextInputClipsVerticallyCentersAndExposesScrollX(t *testing.T) {
	t.Parallel()
	val := ui.NewState("")
	var fieldKey ui.NodeKey
	var lastScrollX float32
	var textBounds geom.RectF

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Style: text.Style{Size: 14},
			Render: func(c *ui.Ctx, st edit.TextInputRenderState) {
				lastScrollX = st.ScrollX
				ui.Text(c, st.DisplayText, text.Style{Size: 14}).
					NoWrap().
					TranslateX(-st.ScrollX).
					OnLayout(func(bounds, _ geom.RectF) {
						textBounds = bounds
						if st.OnTextLayout != nil {
							st.OnTextLayout(bounds)
						}
					})
			},
		}).Size(ui.Px(100), ui.Px(40)).Key()
	}, uitest.TestRootOpts{Width: 160, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Centered vertically inside 40px height: Y > 4 (not top-aligned at Y=0).
	if textBounds.Y <= 4 || textBounds.Y+textBounds.H >= 36 {
		t.Fatalf("expected vertically centered text inside 40px field, got %+v", textBounds)
	}
	tv.Focus(fieldKey)
	for _, r := range "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: string(r)})
	}
	tv.StepFrame(0)
	if lastScrollX <= 0 {
		t.Fatalf("expected overflowing single-line input to expose ScrollX > 0, got %v", lastScrollX)
	}
}

func TestDefaultTextInputPaintsCaretSelectionAndMovesCaretOnArrows(t *testing.T) {
	t.Parallel()
	val := ui.NewState("hello")
	caretCol := ui.RGBA(1, 0, 0.6, 1)
	selCol := ui.RGBA(0.1, 0.9, 0.2, 0.5)
	var fieldKey ui.NodeKey
	parentBuilds := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		parentBuilds++
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Style:          text.Style{Size: 14},
			CaretColor:     caretCol,
			SelectionColor: selCol,
		}).Size(ui.Px(180), ui.Px(32)).PadXY(8, 4).Key()
	}, uitest.TestRootOpts{Width: 220, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	findItemWithColor := func(target ui.Color) (scene.Item, bool) {
		want := target.Premul()
		ws := uibridge.Surface(tv.Root()).WorkScene()
		for _, it := range ws.Items {
			k, _, _ := scene.UnpackItemKind(it.Kind)
			if k != scene.KindRect {
				continue
			}
			d := func(a, b float32) float32 {
				if a > b {
					return a - b
				}
				return b - a
			}
			if d(it.Color0[0], want[0]) < 0.01 && d(it.Color0[1], want[1]) < 0.01 &&
				d(it.Color0[2], want[2]) < 0.01 && d(it.Color0[3], want[3]) < 0.01 {
				return it, true
			}
		}
		return scene.Item{}, false
	}

	if _, ok := findItemWithColor(caretCol); ok {
		t.Fatal("unfocused default TextInput must not paint caret")
	}

	tv.Focus(fieldKey)
	tv.StepFrame(0)
	caretEnd, ok := findItemWithColor(caretCol)
	if !ok || caretEnd.Geom[2] < 1.5 || caretEnd.Geom[3] < 12 {
		t.Fatalf("expected visible caret rect when focused, got ok=%v item=%+v", ok, caretEnd)
	}

	buildsBeforeArrows := parentBuilds
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(0)
	caretPrev, ok := findItemWithColor(caretCol)
	if !ok || caretPrev.Geom[0] >= caretEnd.Geom[0] {
		t.Fatalf("expected KeyLeft to move caret left (%v -> %v)", caretEnd.Geom[0], caretPrev.Geom[0])
	}
	if parentBuilds != buildsBeforeArrows {
		t.Fatalf("caret arrow movement rebuilt parent (%d -> %d)", buildsBeforeArrows, parentBuilds)
	}

	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft, Mods: input.ModShift})
	tv.StepFrame(0)
	selItem, ok := findItemWithColor(selCol)
	if !ok || selItem.Geom[2] <= 0 || selItem.Geom[3] <= 0 {
		t.Fatalf("expected selection highlight rect on Shift+Left, got ok=%v item=%+v", ok, selItem)
	}
}

func findSceneRectByColor(tv *uitest.TestRoot, target ui.Color) (scene.Item, bool) {
	want := target.Premul()
	ws := uibridge.Surface(tv.Root()).WorkScene()
	abs := func(v float32) float32 {
		if v < 0 {
			return -v
		}
		return v
	}
	for _, it := range ws.Items {
		k, _, _ := scene.UnpackItemKind(it.Kind)
		if k != scene.KindRect {
			continue
		}
		if abs(it.Color0[0]-want[0]) < 0.01 && abs(it.Color0[1]-want[1]) < 0.01 &&
			abs(it.Color0[2]-want[2]) < 0.01 && abs(it.Color0[3]-want[3]) < 0.01 {
			return it, true
		}
	}
	return scene.Item{}, false
}

func TestTextInputCaretBlink530msResetDragAndReducedMotion(t *testing.T) {
	t.Parallel()
	val := ui.NewState("hello")
	caretCol := ui.RGBA(0.95, 0.2, 0.3, 1)
	var fieldKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Style:      text.Style{Size: 14},
			CaretColor: caretCol,
		}).Size(ui.Px(180), ui.Px(32)).PadXY(8, 4).Key()
	}, uitest.TestRootOpts{Width: 220, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tv.Focus(fieldKey)
	tv.StepFrame(0)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("expected caret visible immediately on Focus")
	}

	surf := uibridge.Surface(tv.Root())
	ws0 := surf.WorkScene()
	if len(ws0.LayerOps) != 0 {
		t.Fatalf("expected caret leafOp fast path (0 LayerOps), got %d", len(ws0.LayerOps))
	}
	itemsBeforeBlink := len(ws0.Items)
	snap0 := tv.Root().Dev().TreeSnapshot()
	if d, ok := surf.ChannelBank().NextWake(); !ok || d <= 0 {
		t.Fatalf("expected sparse L1 NextWake > 0 for blinking caret, got (%v, %v)", d, ok)
	}
	if surf.ChannelBank().HasImmediateMotion() {
		t.Fatal("expected HasImmediateMotion=false during caret blink hold")
	}

	// Still visible before 530ms, blinks off after 530ms with 0 Elem/item churn.
	tv.StepFrame(300 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("caret blinked off before 530ms")
	}
	tv.StepFrame(250 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); ok {
		t.Fatal("expected caret to blink off after 530ms")
	}
	if got := len(surf.WorkScene().Items); got != itemsBeforeBlink {
		t.Fatalf("caret blink unmounted/remounted scene items: %d -> %d", itemsBeforeBlink, got)
	}
	snapOff := tv.Root().Dev().TreeSnapshot()
	if len(snapOff) != len(snap0) {
		t.Fatalf("caret blink churned DevTools Elem tree: %d -> %d nodes", len(snap0), len(snapOff))
	}
	for i := range snap0 {
		if snapOff[i].ID != snap0[i].ID {
			t.Fatalf("caret blink replaced Elem node[%d]: id %d -> %d", i, snap0[i].ID, snapOff[i].ID)
		}
	}

	// Blinks back on after another 530ms with 0 Elem/item churn and 0 LayerOps.
	tv.StepFrame(540 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("expected caret to blink back on after second 530ms")
	}
	if got := len(surf.WorkScene().Items); got != itemsBeforeBlink {
		t.Fatalf("caret blink on changed item count: %d -> %d", itemsBeforeBlink, got)
	}
	if got := len(surf.WorkScene().LayerOps); got != 0 {
		t.Fatalf("caret blink on created offscreen layers: %d", got)
	}
	snapOn := tv.Root().Dev().TreeSnapshot()
	if len(snapOn) != len(snap0) {
		t.Fatalf("caret blink-on churned DevTools Elem tree: %d -> %d nodes", len(snap0), len(snapOn))
	}

	// Blink off, then typing resets immediately to solid visible for a full 530ms.
	tv.StepFrame(540 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); ok {
		t.Fatal("expected caret off before typing reset")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "!"})
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("expected typing to reset caret immediately to solid visible")
	}
	tv.StepFrame(300 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("expected caret to stay solid for full 530ms after typing")
	}

	// Active selection pauses blink solid.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft, Mods: input.ModShift})
	tv.StepFrame(600 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); !ok {
		t.Fatal("expected caret to stay solid when selection is non-empty")
	}

	// Blur hides caret and releases the L1 blink channel.
	tv.Root().Blur()
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := findSceneRectByColor(tv, caretCol); ok {
		t.Fatal("expected caret hidden when unfocused")
	}
	if ac, _ := surf.ChannelBank().ActiveCounts(); ac != 0 {
		t.Fatalf("expected 0 active L1 channels after blur, got %d", ac)
	}

	// ReducedMotion keeps caret solid past 530ms.
	rm := true
	valRM := ui.NewState("abc")
	var keyRM ui.NodeKey
	tvRM, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		keyRM = edit.TextInput(c, valRM, edit.TextInputOpts{
			Style:      text.Style{Size: 14},
			CaretColor: caretCol,
		}).Size(ui.Px(180), ui.Px(32)).Key()
	}, uitest.TestRootOpts{Width: 200, Height: 60, Scale: 1, Backend: "software", ReducedMotion: &rm})
	if err != nil {
		t.Fatalf("NewTestView RM: %v", err)
	}
	defer tvRM.Close()
	tvRM.StepFrame(0)
	tvRM.Focus(keyRM)
	tvRM.StepFrame(700 * time.Millisecond)
	if _, ok := findSceneRectByColor(tvRM, caretCol); !ok {
		t.Fatal("expected ReducedMotion caret to stay solid past 530ms")
	}
}

func TestTextInputOriginYAlignmentEnterPropagationCommandsAndContextMenu(t *testing.T) {
	t.Parallel()
	val := ui.NewState("hello")
	caretCol := ui.RGBA(0.2, 0.8, 0.9, 1)
	selCol := ui.RGBA(0.9, 0.4, 0.1, 0.4)
	clipBuf := "world"
	parentEnters := 0
	var fieldKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).OnKeyDown(func(ev *ui.InputEvent) {
			if ev.Key == input.KeyEnter {
				parentEnters++
				ev.StopPropagation()
			}
		}).Body(func() {
			fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
				Style:          text.Style{Size: 14},
				CaretColor:     caretCol,
				SelectionColor: selCol,
				ReadClipboard:  func() string { return clipBuf },
				WriteClipboard: func(s string) { clipBuf = s },
			}).Size(ui.Px(200), ui.Px(44)).PadXY(12, 4).Key()
		})
	}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	tv.Focus(fieldKey)
	tv.StepFrame(0)

	// OriginX/Y alignment: PadX=12 and vertically centered inside 44px height.
	// Caret must align exactly with TextInputClient.BoundsForRange (not double-shifted).
	st := tv.Harness().TextInputState()
	caretWant, _, ok := st.Client.BoundsForRange(st.Client.Selection().Range)
	if !ok {
		t.Fatal("BoundsForRange failed")
	}
	caretIt, ok := findSceneRectByColor(tv, caretCol)
	if !ok {
		t.Fatal("expected caret rect")
	}
	if math.Abs(float64(caretIt.Geom[0])-caretWant.X) > 0.5 || math.Abs(float64(caretIt.Geom[1])-caretWant.Y) > 0.5 {
		t.Fatalf("caret rect = (%.2f, %.2f), want aligned to BoundsForRange (%.2f, %.2f)",
			caretIt.Geom[0], caretIt.Geom[1], caretWant.X, caretWant.Y)
	}

	// KeyEnter with OnSubmit==nil propagates to parent handler.
	if out := tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter}); out != uitest.OutcomeHandled || parentEnters != 1 {
		t.Fatalf("expected KeyEnter to propagate to parent when OnSubmit==nil: out=%v parentEnters=%d", out, parentEnters)
	}

	// Command validation & execution when selection is collapsed vs selected.
	checkEnabled := func(cmd string, want bool) {
		t.Helper()
		got := tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommandEnabled, Text: cmd}) == uitest.OutcomeHandled
		if got != want {
			t.Fatalf("SurfaceCommandEnabled(%q) = %v, want %v", cmd, got, want)
		}
	}
	checkEnabled("copy", false)
	checkEnabled("cut", false)
	checkEnabled("paste", true)
	checkEnabled("selectAll", true)
	checkEnabled("undo", false)
	checkEnabled("delete", false)

	tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommand, Text: "selectAll"})
	tv.StepFrame(0)
	selWant, _, ok := st.Client.BoundsForRange(st.Client.Selection().Range)
	if !ok {
		t.Fatal("selection BoundsForRange failed")
	}
	selIt, ok := findSceneRectByColor(tv, selCol)
	if !ok || math.Abs(float64(selIt.Geom[0])-selWant.X) > 0.5 || math.Abs(float64(selIt.Geom[1])-selWant.Y) > 0.5 {
		t.Fatalf("selection rect = (%.2f, %.2f) ok=%v, want aligned to (%.2f, %.2f)",
			selIt.Geom[0], selIt.Geom[1], ok, selWant.X, selWant.Y)
	}
	checkEnabled("copy", true)
	checkEnabled("cut", true)
	checkEnabled("delete", true)

	tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommand, Text: "cut"})
	if val.Peek() != "" || clipBuf != "hello" {
		t.Fatalf("after cut: val=%q clip=%q", val.Peek(), clipBuf)
	}
	checkEnabled("undo", true)
	tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommand, Text: "undo"})
	if val.Peek() != "hello" {
		t.Fatalf("after undo: val=%q, want hello", val.Peek())
	}
	checkEnabled("redo", true)
	tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommand, Text: "redo"})
	if val.Peek() != "" {
		t.Fatalf("after redo: val=%q, want empty", val.Peek())
	}

	// Right-click opens context menu with Cut/Copy/Paste/Select All.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 30, Y: 22, Button: input.ButtonSecondary})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 30, Y: 22, Button: input.ButtonSecondary})
	tv.StepFrame(16 * time.Millisecond)
	pasteItem, ok := tv.FindByRole(input.RoleMenuItem, "Paste")
	if !ok {
		t.Fatal("expected right-click context menu with Paste item")
	}
	tv.Click(pasteItem)
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != "hello" {
		t.Fatalf("after context menu Paste, val=%q, want hello", val.Peek())
	}
}

func TestTextInputSilentExternalSyncAndOnChangeParentReactivity(t *testing.T) {
	t.Parallel()
	val := ui.NewState("")
	buf := edit.NewTextBuffer("")
	var changes []string
	var fieldKey ui.NodeKey
	parentShownClear := false

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cur := val.Get(c)
		parentShownClear = cur != ""
		fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
			Buffer:   buf,
			Style:    text.Style{Size: 14},
			OnChange: func(s string) { changes = append(changes, s) },
		}).Size(ui.Px(180), ui.Px(32)).Key()
	}, uitest.TestRootOpts{Width: 220, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// SetTextSilent updates buffer & bound state without undo or OnChange.
	buf.SetTextSilent("synced")
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != "synced" || !parentShownClear || buf.CanUndo() || len(changes) != 0 {
		t.Fatalf("SetTextSilent: val=%q clear=%v canUndo=%v changes=%v", val.Peek(), parentShownClear, buf.CanUndo(), changes)
	}

	// External val.Set updates buffer silently without undo or OnChange.
	val.Set("ext2")
	tv.StepFrame(16 * time.Millisecond)
	if buf.Text() != "ext2" || buf.CanUndo() || len(changes) != 0 {
		t.Fatalf("external val.Set: buf=%q canUndo=%v changes=%v", buf.Text(), buf.CanUndo(), changes)
	}

	// User typing and clearing fires OnChange reliably and updates parent scope.
	tv.Focus(fieldKey)
	tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "!"})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != "ext2!" || len(changes) != 1 || changes[0] != "ext2!" {
		t.Fatalf("after typing: val=%q changes=%v", val.Peek(), changes)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: primaryMod()})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyBackspace})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != "" || parentShownClear || len(changes) != 2 || changes[1] != "" {
		t.Fatalf("after clearing: val=%q clear=%v changes=%v", val.Peek(), parentShownClear, changes)
	}
}

func TestTextInputOverlayAlignmentWithZeroPaddingAsymmetricPaddingAndMarked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		padT, padR, padB, padL float32
	}{
		{"zero padding centered", 0, 0, 0, 0},
		{"asymmetric padding centered", 4, 6, 4, 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			val := ui.NewState("")
			caretCol := ui.RGBA(0.95, 0.25, 0.15, 1)
			selCol := ui.RGBA(0.2, 0.5, 0.9, 0.4)
			var fieldKey ui.NodeKey

			tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
				ui.Box(c).Size(ui.Fill, ui.Fill).PadXY(20, 16).Body(func() {
					fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
						Placeholder:    "Leave a note...",
						Style:          text.Style{Size: 14},
						CaretColor:     caretCol,
						SelectionColor: selCol,
					}).Size(ui.Px(220), ui.Px(44)).PadTRBL(tc.padT, tc.padR, tc.padB, tc.padL).Key()
				})
			}, uitest.TestRootOpts{Width: 300, Height: 120, Scale: 1, Backend: "software"})
			if err != nil {
				t.Fatalf("NewTestRoot: %v", err)
			}
			defer tv.Close()
			tv.StepFrame(0)
			tv.Focus(fieldKey)
			tv.StepFrame(0)

			st := tv.Harness().TextInputState()
			wantCaret, _, ok := st.Client.BoundsForRange(input.TextRange{Start: 0, End: 0})
			if !ok {
				t.Fatal("BoundsForRange(0,0) failed")
			}
			// Harness TextInputState().Client.BoundsForRange already returns surface-space DIPs.
			caretIt, ok := findSceneRectByColor(tv, caretCol)
			if !ok {
				t.Fatal("expected caret rect")
			}
			if math.Abs(float64(caretIt.Geom[0])-wantCaret.X) > 0.5 || math.Abs(float64(caretIt.Geom[1])-wantCaret.Y) > 0.5 {
				t.Fatalf("empty caret = (%.2f, %.2f), want (%.2f, %.2f)", caretIt.Geom[0], caretIt.Geom[1], wantCaret.X, wantCaret.Y)
			}

			// IME marked composition underline must align without double-offsetting.
			st.Client.SetMarkedText(nil, "abc", input.TextRange{Start: 3, End: 3})
			tv.StepFrame(0)
			markCol := caretCol.WithAlpha(0.85)
			markIt, ok := findSceneRectByColor(tv, markCol)
			if !ok {
				t.Fatal("expected IME marked underline rect")
			}
			wantMark, _, ok := st.Client.BoundsForRange(input.TextRange{Start: 0, End: 3})
			if !ok {
				t.Fatal("BoundsForRange(marked) failed")
			}
			wantMarkY := wantMark.Y + max(wantMark.H-1.5, 0)
			if math.Abs(float64(markIt.Geom[0])-wantMark.X) > 0.5 || math.Abs(float64(markIt.Geom[1])-wantMarkY) > 0.5 {
				t.Fatalf("marked underline = (%.2f, %.2f), want (%.2f, %.2f)", markIt.Geom[0], markIt.Geom[1], wantMark.X, wantMarkY)
			}
		})
	}
}

func TestTextInputRenderTextHookAndInitialOverflowScroll(t *testing.T) {
	t.Parallel()
	t.Run("RenderText custom RichText keeps caret, selection, and OnTextLayout", func(t *testing.T) {
		val := ui.NewState("tag:hello")
		caretCol := ui.RGBA(0.9, 0.2, 0.1, 1)
		selCol := ui.RGBA(0.1, 0.6, 0.9, 0.45)
		var fieldKey ui.NodeKey
		var customRuns int

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Fill, ui.Fill).PadXY(12, 12).Body(func() {
				fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
					Style:          text.Style{Size: 14},
					CaretColor:     caretCol,
					SelectionColor: selCol,
					RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
						customRuns++
						st.Handle.Access(ui.Access{
							Role:   input.RoleComboBox,
							Label:  "Query",
							Value:  st.Text,
							States: input.AccessFocusable,
						})
						if st.Empty {
							return ui.Node{}
						}
						return ui.RichText(c,
							ui.TextSpan{Text: "tag:", Color: ui.Hex(0x60A5FA)},
							ui.TextSpan{Text: st.Text[min(4, len(st.Text)):], Color: ui.Hex(0xF8FAFC)},
						).TextStyle(ui.TextStyle{Size: 14}).NoWrap()
					},
				}).Size(ui.Px(200), ui.Px(36)).PadXY(10, 4).Key()
			})
		}, uitest.TestRootOpts{Width: 260, Height: 80, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.SetAccessibility(true)
		tv.StepFrame(0)
		tv.Focus(fieldKey)
		tv.StepFrame(0)

		if customRuns == 0 {
			t.Fatal("expected RenderText callback to run")
		}
		// Custom Access role must survive OnLayout without being overwritten.
		tree := tv.AccessTree()
		foundCombo := false
		for _, n := range tree.Nodes {
			if n.Role == input.RoleComboBox && n.Label == "Query" {
				foundCombo = true
			}
		}
		if !foundCombo {
			t.Fatalf("expected RoleComboBox Access set in RenderText to persist, got %+v", tree.Nodes)
		}
		// Built-in caret still renders.
		if _, ok := findSceneRectByColor(tv, caretCol); !ok {
			t.Fatal("expected built-in caret rect with RenderText")
		}
		// Built-in selection overlay still renders.
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: primaryMod()})
		tv.StepFrame(0)
		if _, ok := findSceneRectByColor(tv, selCol); !ok {
			t.Fatal("expected built-in selection rect with RenderText")
		}
	})

	t.Run("initial overflowing text bumps rev on OnLayout so scrollX renders", func(t *testing.T) {
		longText := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		val := ui.NewState(longText)
		buf := edit.NewTextBuffer(longText)
		var lastScrollX float32

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
				edit.TextInput(c, val, edit.TextInputOpts{
					Buffer: buf,
					Style:  text.Style{Size: 14},
					RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
						lastScrollX = st.ScrollX
						return ui.Node{}
					},
				}).Size(ui.Px(80), ui.Px(28)).PadXY(4, 2)
			})
		}, uitest.TestRootOpts{Width: 120, Height: 60, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.StepFrame(0)
		if lastScrollX <= 0 {
			t.Fatalf("expected initial overflow scrollX > 0 after layout rev bump without focus/input, got %.2f", lastScrollX)
		}
	})
}
