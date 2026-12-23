package edit_test

import (
	"math"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"ekesti.dev/etch/gfx/text"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

// KITEDIT-02: Linux Wayland / ui/ime.go InputComposition.End() -> Replace()
// must coalesce into a single atomic undo step, UnmarkText must enforce
// normalizeInput/Filter/MaxLength, empty SetMarkedText must record accurate
// caret in undo, and non-IME deletes during composition must not strand or
// corrupt marked/pre-mark state.
func TestKITEDIT02IMELifecycleDoubleUndoUnmarkFilterAndKeyInterleaving(t *testing.T) {
	t.Parallel()

	t.Run("InputComposition End+Replace produces single atomic undo", func(t *testing.T) {
		b := edit.NewTextBuffer("hello world")
		b.SetSelection(6, 11) // select "world"
		var comp osinput.InputComposition

		b.SetMarkedText(nil, "n", input.TextRange{Start: 1, End: 1})
		b.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
		if b.CanUndo() {
			t.Fatal("preedit must not push undo entries")
		}
		// Linux Wayland / fallback sequence: End() -> UnmarkText(), then Replace(nil, commit).
		comp.End(b)
		comp.Replace(b, nil, "你好")
		if b.Text() != "hello 你好" {
			t.Fatalf("after End+Replace Text=%q, want %q", b.Text(), "hello 你好")
		}
		if _, has := b.MarkedRange(); has {
			t.Fatal("marked range must be cleared after commit")
		}
		if !b.Undo() {
			t.Fatal("expected single Undo after End+Replace commit")
		}
		if b.Text() != "hello world" || b.Selection().Range != (input.TextRange{Start: 6, End: 11}) {
			t.Fatalf("after single Undo: Text=%q Sel=%+v, want hello world / 6..11", b.Text(), b.Selection().Range)
		}
		if b.CanUndo() {
			t.Fatal("expected NO extra preedit undo entry after End+Replace")
		}
		if !b.Redo() || b.Text() != "hello 你好" {
			t.Fatalf("after Redo: Text=%q, want %q", b.Text(), "hello 你好")
		}
	})

	t.Run("InputComposition End+Replace with Filter rejecting ASCII preedit preserves trailing text", func(t *testing.T) {
		b := edit.NewTextBuffer("hello world!")
		b.Filter = func(s string) string {
			var out []rune
			for _, r := range s {
				if r > 0x7F {
					out = append(out, r)
				}
			}
			return string(out)
		}
		b.SetSelection(6, 11) // select "world" (preserving trailing '!')
		var comp osinput.InputComposition

		b.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
		comp.End(b)
		comp.Replace(b, nil, "你好")
		if b.Text() != "hello 你好!" {
			t.Fatalf("after filtered End+Replace Text=%q, want %q", b.Text(), "hello 你好!")
		}
		if !b.Undo() || b.Text() != "hello world!" || b.Selection().Range != (input.TextRange{Start: 6, End: 11}) {
			t.Fatalf("after Undo: Text=%q Sel=%+v, want hello world! / 6..11", b.Text(), b.Selection().Range)
		}
		if b.CanUndo() {
			t.Fatal("expected single undo entry after filtered End+Replace")
		}
	})

	t.Run("standalone UnmarkText enforces single-line normalize, Filter, and MaxLength", func(t *testing.T) {
		var lastChanged string
		b := edit.NewTextBuffer("12")
		b.MaxLength = 5
		b.Filter = func(s string) string {
			var out []rune
			for _, r := range s {
				if r >= '0' && r <= '9' {
					out = append(out, r)
				}
			}
			return string(out)
		}
		b.OnChange = func(s string) { lastChanged = s }

		b.SetMarkedText(nil, "3a\n4567", input.TextRange{Start: 7, End: 7})
		b.UnmarkText()
		if b.Text() != "12345" {
			t.Fatalf("after UnmarkText Text=%q, want %q", b.Text(), "12345")
		}
		if lastChanged != "12345" {
			t.Fatalf("OnChange after filtered UnmarkText = %q, want %q", lastChanged, "12345")
		}
		if b.Selection().Caret() != 5 {
			t.Fatalf("caret after clamped UnmarkText = %d, want 5", b.Selection().Caret())
		}
		if !b.Undo() || b.Text() != "12" || b.CanUndo() {
			t.Fatalf("after Undo: Text=%q CanUndo=%v, want 12 / false", b.Text(), b.CanUndo())
		}
	})

	t.Run("empty SetMarkedText records updated caret in undo delta", func(t *testing.T) {
		b := edit.NewTextBuffer("hello world")
		b.SetSelection(6, 11) // "world"
		b.SetMarkedText(nil, "nihao", input.TextRange{Start: 5, End: 5})
		// Cancel preedit -> replaces "nihao" with "" at pos 6, caret moves to 6.
		b.SetMarkedText(nil, "", input.TextRange{Start: 0, End: 0})
		if b.Text() != "hello " || b.Selection().Caret() != 6 {
			t.Fatalf("after empty SetMarkedText: Text=%q caret=%d, want \"hello \" / 6", b.Text(), b.Selection().Caret())
		}
		if !b.Undo() || b.Text() != "hello world" {
			t.Fatalf("after Undo: Text=%q", b.Text())
		}
		if !b.Redo() || b.Text() != "hello " || b.Selection().Caret() != 6 {
			t.Fatalf("after Redo: Text=%q caret=%d, want \"hello \" / 6", b.Text(), b.Selection().Caret())
		}
	})

	t.Run("non-IME deletes during active composition finalize marked state cleanly", func(t *testing.T) {
		for _, op := range []string{"backspace", "delete", "delWordBack", "delWordFwd"} {
			t.Run(op, func(t *testing.T) {
				b := edit.NewTextBuffer("hello world")
				b.SetSelection(6, 11)
				b.SetMarkedText(nil, "ni", input.TextRange{Start: 1, End: 1})
				switch op {
				case "backspace":
					b.Backspace()
				case "delete":
					b.DeleteForward()
				case "delWordBack":
					b.DeleteWordBackward()
				case "delWordFwd":
					b.DeleteWordForward()
				}
				if _, has := b.MarkedRange(); has {
					t.Fatalf("%s left hasMarked=true", op)
				}
				// Must undo back cleanly to original "hello world" without panic.
				steps := 0
				for b.Undo() {
					steps++
					if steps > 10 {
						t.Fatal("unexpected undo loop")
					}
				}
				if b.Text() != "hello world" {
					t.Fatalf("%s full undo restored %q, want %q", op, b.Text(), "hello world")
				}
			})
		}
	})

	t.Run("unfocused TextInput and TextArea do not paint marked underlines", func(t *testing.T) {
		caretCol := ui.RGBA(0.9, 0.2, 0.1, 1)
		markCol := caretCol.WithAlpha(0.85)
		valIn := ui.NewState("")
		valArea := ui.NewState("")
		var inKey, areaKey, otherKey ui.NodeKey

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Col(c).Body(func() {
				inKey = edit.TextInput(c, valIn, edit.TextInputOpts{
					Style:      text.Style{Size: 14},
					CaretColor: caretCol,
				}).Size(ui.Px(200), ui.Px(32)).Key()
				areaKey = edit.TextArea(c, valArea, edit.TextAreaOpts{
					Style:      text.Style{Size: 14},
					CaretColor: caretCol,
				}).Size(ui.Px(200), ui.Px(60)).Key()
				otherKey = ui.Box(c).Focusable().Size(ui.Px(40), ui.Px(20)).Key()
			})
		}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)

		tv.Focus(inKey)
		tv.StepFrame(0)
		inClient := tv.Harness().TextInputState().Client
		inClient.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
		tv.StepFrame(0)
		if _, ok := findSceneRectByColor(tv, markCol); !ok {
			t.Fatal("expected focused TextInput to paint marked underline")
		}
		tv.Focus(otherKey)
		tv.StepFrame(0)
		if _, ok := findSceneRectByColor(tv, markCol); ok {
			t.Fatal("unfocused TextInput must not paint marked underline")
		}

		tv.Focus(areaKey)
		tv.StepFrame(0)
		areaClient := tv.Harness().TextInputState().Client
		areaClient.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
		tv.StepFrame(0)
		if _, ok := findSceneRectByColor(tv, markCol); !ok {
			t.Fatal("expected focused TextArea to paint marked underline")
		}
		tv.Focus(otherKey)
		tv.StepFrame(0)
		if _, ok := findSceneRectByColor(tv, markCol); ok {
			t.Fatal("unfocused TextArea must not paint marked underline")
		}
	})
}

// KITEDIT-04: TextArea scrolls caret into view on typing, IME, drag-select, and
// NoWrap horizontal overflow without fighting manual scroll on unrelated
// rebuilds; TextInput updates IME caret scrollX synchronously on IME edits.
func TestKITEDIT04TextAreaCaretScrollIntoViewAndTextInputSyncIME(t *testing.T) {
	t.Parallel()

	t.Run("TextArea typing, IME, and drag-select scroll vertically into view", func(t *testing.T) {
		val := ui.NewState("line 0\nline 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7")
		sc := &ui.ScrollState{}
		var areaKey ui.NodeKey
		var otherKey ui.NodeKey

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Col(c).Body(func() {
				areaKey = edit.TextArea(c, val, edit.TextAreaOpts{
					Style:  text.Style{Size: 14},
					Scroll: sc,
				}).Size(ui.Px(200), ui.Px(50)).PadAll(4).Key()
				otherKey = ui.Box(c).Focusable().Size(ui.Px(40), ui.Px(20)).Key()
			})
		}, uitest.TestRootOpts{Width: 240, Height: 120, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(areaKey)
		tv.StepFrame(0)

		// Caret starts at end (line 7, off-screen below 50px viewport), scroll is 0.
		if _, sy := sc.Offset(); sy != 0 {
			t.Fatalf("initial sy = %.2f, want 0", sy)
		}

		// Typing via TextInput must scroll caret into view.
		tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "!"})
		tv.Settle(4)
		_, syAfterType := sc.Offset()
		if syAfterType <= 0 {
			t.Fatalf("expected vertical scroll > 0 after typing at bottom, got %.2f", syAfterType)
		}

		// Manual scroll back to top + focus/blur rebuild must NOT snap back to bottom.
		sc.ScrollTo(0, 0)
		tv.StepFrame(16 * time.Millisecond)
		tv.Focus(otherKey)
		tv.StepFrame(16 * time.Millisecond)
		tv.Focus(areaKey)
		tv.StepFrame(16 * time.Millisecond)
		if _, sy := sc.Offset(); sy != 0 {
			t.Fatalf("unrelated focus/blur snapped manual scroll from 0 to %.2f", sy)
		}

		// IME SetMarkedText at bottom must scroll caret into view.
		st := tv.Harness().TextInputState()
		st.Client.SetMarkedText(nil, "你好", input.TextRange{Start: 2, End: 2})
		tv.Settle(4)
		if _, sy := sc.Offset(); sy <= 0 {
			t.Fatalf("expected vertical scroll > 0 after IME SetMarkedText at bottom, got %.2f", sy)
		}
		st.Client.ReplaceText(nil, "你好")
		tv.Settle(4)

		// Drag-select past bottom from line 0 scrolls down into view.
		sc.ScrollTo(0, 0)
		tv.StepFrame(16 * time.Millisecond)
		tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 12, Y: 10, Button: 0})
		tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 12, Y: 95, Button: 0})
		tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 12, Y: 95, Button: 0})
		tv.Settle(4)
		if _, sy := sc.Offset(); sy <= 0 {
			t.Fatalf("expected vertical scroll > 0 after dragging past bottom edge, got %.2f", sy)
		}
		tv.AssertNoDevWarnings(t)
	})

	t.Run("TextArea NoWrap scrolls horizontally on typing and Home", func(t *testing.T) {
		val := ui.NewState("start")
		sc := &ui.ScrollState{}
		var areaKey ui.NodeKey

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			areaKey = edit.TextArea(c, val, edit.TextAreaOpts{
				Style:  text.Style{Size: 14},
				NoWrap: true,
				Scroll: sc,
			}).Size(ui.Px(100), ui.Px(60)).PadAll(4).Key()
		}, uitest.TestRootOpts{Width: 140, Height: 100, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(areaKey)
		tv.StepFrame(0)

		tv.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"})
		tv.Settle(4)
		sx, _ := sc.Offset()
		if sx <= 0 {
			t.Fatalf("expected horizontal scroll > 0 on NoWrap overflow typing, got %.2f", sx)
		}
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
		tv.Settle(4)
		sxHome, _ := sc.Offset()
		if sxHome != 0 {
			t.Fatalf("expected horizontal scroll == 0 after Home, got %.2f", sxHome)
		}
		tv.AssertNoDevWarnings(t)
	})

	t.Run("TextInput updates IME Caret scrollX synchronously on SetMarkedText and ReplaceText", func(t *testing.T) {
		val := ui.NewState("")
		var fieldKey ui.NodeKey

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
				Style: text.Style{Size: 14},
			}).Size(ui.Px(100), ui.Px(32)).PadXY(4, 4).Key()
		}, uitest.TestRootOpts{Width: 140, Height: 60, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(fieldKey)
		tv.StepFrame(0)

		longPreedit := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		st := tv.Harness().TextInputState()
		// Do NOT step frame before checking TextInputState().Caret — must already be scrolled!
		st.Client.SetMarkedText(nil, longPreedit, input.TextRange{Start: len(longPreedit), End: len(longPreedit)})
		imeAfterMark := tv.Harness().TextInputState()
		if imeAfterMark.Caret.X > 104 || imeAfterMark.Caret.X < 0 {
			t.Fatalf("synchronous IME Caret.X after overflowing SetMarkedText = %.2f, want inside [0, 104] without 1-frame lag", imeAfterMark.Caret.X)
		}
		st.Client.ReplaceText(nil, longPreedit+"!")
		imeAfterCommit := tv.Harness().TextInputState()
		if imeAfterCommit.Caret.X > 104 || imeAfterCommit.Caret.X < 0 {
			t.Fatalf("synchronous IME Caret.X after overflowing ReplaceText = %.2f, want inside [0, 104] without 1-frame lag", imeAfterCommit.Caret.X)
		}
	})
}

// KITEDIT-05: DocLayout (>= 16 KiB multiline) wrapped-line MoveHome/MoveEnd/
// MoveLines must respect caret affinity at soft wraps, and TextArea resize must
// update rendered caret position instead of freezing at pre-resize geometry.
func TestKITEDIT05DocLayoutWrappedAffinityAndTextAreaResizeCaret(t *testing.T) {
	t.Parallel()

	t.Run("DocLayout MoveHome/MoveEnd/MoveLines respect Upstream affinity at soft wraps", func(t *testing.T) {
		para0 := "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau"
		// Exceed docLayoutThresholdBytes (16 KiB) with newlines so TextBuffer uses DocLayout.
		full := para0 + "\n" + strings.Repeat("padline\n", 2400)
		buf := edit.NewTextBuffer(full)
		val := ui.NewState(full)

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			edit.TextArea(c, val, edit.TextAreaOpts{
				Buffer: buf,
				Style:  text.Style{Size: 14},
			}).Size(ui.Px(140), ui.Px(120)).PadAll(4)
		}, uitest.TestRootOpts{Width: 180, Height: 160, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)

		// Start on visual line 0 of paragraph 0, move to soft-wrap end (Upstream affinity).
		buf.SetSelection(2, 2)
		buf.MoveEnd(false)
		line0End := buf.Selection().Caret()
		if line0End <= 2 || line0End >= len(para0) {
			t.Fatalf("expected paragraph 0 to soft-wrap: line0End=%d len(para0)=%d", line0End, len(para0))
		}
		line0Y := buf.CaretRect().Y

		// Pressing End a second time at soft-wrap Upstream end must stay on line 0.
		buf.MoveEnd(false)
		if got := buf.Selection().Caret(); got != line0End {
			t.Fatalf("second MoveEnd jumped from %d to %d (ignored Upstream affinity)", line0End, got)
		}

		// Pressing Home from soft-wrap Upstream end must jump to 0 (start of line 0), not stay at line0End.
		buf.MoveHome(false)
		if got := buf.Selection().Caret(); got != 0 {
			t.Fatalf("MoveHome from Upstream wrap end landed at %d, want 0", got)
		}

		// Move back to line 0 end, then MoveDown (+1) must land on visual line 1 (NOT skip to line 2).
		buf.MoveEnd(false)
		buf.MoveDown(false)
		line1Y := buf.CaretRect().Y
		line1Caret := buf.Selection().Caret()
		if line1Y <= line0Y+1 {
			t.Fatalf("MoveDown from Upstream line0End stayed on line 0: line0Y=%.2f line1Y=%.2f", line0Y, line1Y)
		}
		// Compute visual line 1 end to verify MoveDown didn't skip past line 1 onto line 2.
		buf.SetSelection(line0End, line0End) // Downstream = start of visual line 1
		buf.MoveEnd(false)
		line1End := buf.Selection().Caret()
		if line1Caret < line0End || line1Caret > line1End {
			t.Fatalf("MoveDown from line0End (%d) skipped line 1 [%d..%d], landed at %d", line0End, line0End, line1End, line1Caret)
		}

		// From line1End (Upstream), MoveUp (-1) must land back on line 0 (not stay on line 1).
		buf.MoveUp(false)
		if got := buf.CaretRect().Y; math.Abs(got-line0Y) > 1.5 {
			t.Fatalf("MoveUp from Upstream line1End landed at Y=%.2f, want line0Y=%.2f", got, line0Y)
		}
	})

	t.Run("TextArea resize updates caret position and custom Render geometry", func(t *testing.T) {
		val := ui.NewState("alpha beta gamma delta epsilon")
		width := ui.NewState[float32](280)
		caretCol := ui.RGBA(0.95, 0.2, 0.3, 1)
		var areaKey ui.NodeKey

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			w := width.Get(c)
			areaKey = edit.TextArea(c, val, edit.TextAreaOpts{
				Style:      text.Style{Size: 14},
				CaretColor: caretCol,
			}).Size(ui.Px(w), ui.Px(120)).PadAll(4).Key()
		}, uitest.TestRootOpts{Width: 320, Height: 160, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(areaKey)
		tv.Settle(4)

		caretWide, ok := findSceneRectByColor(tv, caretCol)
		if !ok {
			t.Fatal("expected caret rect at wide width")
		}
		wideY := caretWide.Geom[1]

		// Narrow width forces wrapping; caret must move down onto a lower visual line.
		width.Set(90)
		tv.Settle(4)
		caretNarrow, ok := findSceneRectByColor(tv, caretCol)
		if !ok {
			t.Fatal("expected caret rect at narrow width")
		}
		if caretNarrow.Geom[1] <= wideY+8 {
			t.Fatalf("TextArea caret froze on resize: wideY=%.2f narrowY=%.2f", wideY, caretNarrow.Geom[1])
		}
		st := tv.Harness().TextInputState()
		wantCaret, _, ok := st.Client.BoundsForRange(st.Client.Selection().Range)
		if !ok {
			t.Fatal("BoundsForRange failed after resize")
		}
		if math.Abs(float64(caretNarrow.Geom[0])-wantCaret.X) > 1.0 || math.Abs(float64(caretNarrow.Geom[1])-wantCaret.Y) > 1.0 {
			t.Fatalf("resized caret = (%.2f, %.2f), want aligned to BoundsForRange (%.2f, %.2f)",
				caretNarrow.Geom[0], caretNarrow.Geom[1], wantCaret.X, wantCaret.Y)
		}
		tv.AssertNoDevWarnings(t)
	})

	t.Run("TextArea custom Render state updates CaretRect on resize", func(t *testing.T) {
		val := ui.NewState("alpha beta gamma delta epsilon")
		width := ui.NewState[float32](280)
		var lastRender edit.TextAreaRenderState

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			w := width.Get(c)
			edit.TextArea(c, val, edit.TextAreaOpts{
				Style: text.Style{Size: 14},
				Render: func(c *ui.Ctx, st edit.TextAreaRenderState) {
					lastRender = st
					ui.Text(c, st.DisplayText, text.Style{Size: 14})
				},
			}).Size(ui.Px(w), ui.Px(120)).PadAll(4)
		}, uitest.TestRootOpts{Width: 320, Height: 160, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.Settle(4)
		wideY := lastRender.CaretRect.Y

		width.Set(90)
		tv.Settle(4)
		if lastRender.CaretRect.Y <= wideY+8 {
			t.Fatalf("custom Render CaretRect froze on resize: wideY=%.2f narrowY=%.2f", wideY, lastRender.CaretRect.Y)
		}
		tv.AssertNoDevWarnings(t)
	})
}

// KITEDIT-07: Password/masked TextForRange must not leak plaintext while
// preserving exact UTF-16 length invariant even on non-BMP runes, word
// operations must not reveal internal password boundaries, NoInputMethod must
// preserve macOS dead keys while disabling Windows/Linux IMEs, and
// multi-modifier chords must propagate to window shortcuts.
func TestKITEDIT07PasswordMaskUTF16WordIsolationAndGlobalChords(t *testing.T) {
	t.Parallel()

	t.Run("masked TextForRange preserves UTF-16 length and hides plaintext", func(t *testing.T) {
		for _, mask := range []rune{'•', '*', '🔒'} {
			b := edit.NewTextBuffer("ab😀cd ef")
			b.MaskChar = mask
			full, actual := b.TextForRange(input.TextRange{Start: 0, End: b.Len()})
			if actual != (input.TextRange{Start: 0, End: b.Len()}) {
				t.Fatalf("mask=%q actual=%+v, want 0..%d", mask, actual, b.Len())
			}
			if gotU16 := len(utf16.Encode([]rune(full))); gotU16 != actual.End-actual.Start {
				t.Fatalf("mask=%q UTF-16 len mismatch: got %d, want %d (%q)", mask, gotU16, actual.End-actual.Start, full)
			}
			if strings.ContainsAny(full, "abcdef😀 ") {
				t.Fatalf("mask=%q TextForRange leaked plaintext: %q", mask, full)
			}

			// Surrogate pair slice [2..4] ('😀') must return 2 UTF-16 masked units.
			sub, subActual := b.TextForRange(input.TextRange{Start: 2, End: 4})
			if subActual != (input.TextRange{Start: 2, End: 4}) {
				t.Fatalf("mask=%q subActual=%+v, want 2..4", mask, subActual)
			}
			if gotU16 := len(utf16.Encode([]rune(sub))); gotU16 != 2 {
				t.Fatalf("mask=%q surrogate sub UTF-16 len = %d, want 2 (%q)", mask, gotU16, sub)
			}

			// ClientTextContext must remain consistent with Selection/MarkedRange.
			tc := osinput.ClientTextContext(b)
			if strings.ContainsAny(tc.Text, "abcdef😀 ") {
				t.Fatalf("mask=%q ClientTextContext leaked plaintext: %q", mask, tc.Text)
			}
		}
	})

	t.Run("masked word operations do not expose internal password boundaries", func(t *testing.T) {
		b := edit.NewTextBuffer("one two-three")
		b.MaskChar = '•'

		b.SelectWordAt(1)
		if r := b.Selection().Range; r.Start != 0 || r.End != b.Len() {
			t.Fatalf("masked SelectWordAt = %+v, want full 0..%d", r, b.Len())
		}

		b.SetSelection(5, 5)
		b.MoveWordLeft(false)
		if c := b.Selection().Caret(); c != 0 {
			t.Fatalf("masked MoveWordLeft = %d, want 0", c)
		}
		b.MoveWordRight(false)
		if c := b.Selection().Caret(); c != b.Len() {
			t.Fatalf("masked MoveWordRight = %d, want %d", c, b.Len())
		}

		b.SetSelection(5, 5)
		b.DeleteWordBackward()
		if b.Text() != "wo-three" {
			t.Fatalf("masked DeleteWordBackward = %q, want %q", b.Text(), "wo-three")
		}
		b.SetSelection(2, 2)
		b.DeleteWordForward()
		if b.Text() != "wo" {
			t.Fatalf("masked DeleteWordForward = %q, want %q", b.Text(), "wo")
		}
	})

	t.Run("MaskChar sets TextPurposePassword and NoInputMethod honors macOS dead-key caveat", func(t *testing.T) {
		val := ui.NewState("s3cr3t😀pw")
		var fieldKey ui.NodeKey

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			fieldKey = edit.TextInput(c, val, edit.TextInputOpts{
				MaskChar: '*',
				Style:    text.Style{Size: 14},
			}).Size(ui.Px(200), ui.Px(32)).Key()
		}, uitest.TestRootOpts{Width: 240, Height: 60, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		tv.Focus(fieldKey)
		tv.StepFrame(0)

		st := tv.Harness().TextInputState()
		if st.Purpose != input.TextPurposePassword {
			t.Fatalf("MaskChar-only TextInput Purpose = %v, want TextPurposePassword", st.Purpose)
		}
		if strings.ContainsAny(st.Text, "s3cr3t😀pw") {
			t.Fatalf("TextInputState.Text leaked masked password: %q", st.Text)
		}
		wantNoIME := runtime.GOOS != "darwin"
		if st.NoInputMethod != wantNoIME {
			t.Fatalf("NoInputMethod = %v, want %v on %s", st.NoInputMethod, wantNoIME, runtime.GOOS)
		}
	})

	t.Run("multi-modifier chords propagate to window shortcuts from TextInput and TextArea", func(t *testing.T) {
		inVal := ui.NewState("hello world")
		areaVal := ui.NewState("hello\nworld")
		var inKey, areaKey ui.NodeKey
		hits := 0

		chordMod := input.ModCtrl | input.ModAlt
		if runtime.GOOS == "darwin" {
			chordMod = input.ModSuper | input.ModAlt
		}

		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.OnWindowShortcut(c, input.KeyLeft, chordMod, func() { hits++ }, ui.ShortcutOpts{AllowInTextInput: true})
			ui.OnWindowShortcut(c, input.KeyUp, chordMod, func() { hits++ }, ui.ShortcutOpts{AllowInTextInput: true})
			ui.OnWindowShortcut(c, input.KeyA, chordMod, func() { hits++ }, ui.ShortcutOpts{AllowInTextInput: true})
			ui.Col(c).Body(func() {
				inKey = edit.TextInput(c, inVal, edit.TextInputOpts{Style: text.Style{Size: 14}}).Size(ui.Px(200), ui.Px(32)).Key()
				areaKey = edit.TextArea(c, areaVal, edit.TextAreaOpts{Style: text.Style{Size: 14}}).Size(ui.Px(200), ui.Px(60)).Key()
			})
		}, uitest.TestRootOpts{Width: 240, Height: 120, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)

		tv.Focus(inKey)
		tv.StepFrame(0)
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft, Mods: chordMod})
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUp, Mods: chordMod})
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: chordMod})
		if hits != 3 {
			t.Fatalf("TextInput swallowed multi-mod shortcuts: hits=%d, want 3", hits)
		}

		tv.Focus(areaKey)
		tv.StepFrame(0)
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft, Mods: chordMod})
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUp, Mods: chordMod})
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Mods: chordMod})
		if hits != 6 {
			t.Fatalf("TextArea swallowed multi-mod shortcuts: hits=%d, want 6", hits)
		}
	})
}
