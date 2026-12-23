package edit_test

import (
	"strings"
	"testing"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestTextBufferUTF16AndEmojiEditing(t *testing.T) {
	t.Parallel()
	b := edit.NewTextBuffer("a😀b")
	if b.RuneCount() != 3 || b.Len() != 4 {
		t.Fatalf("RuneCount=%d Len=%d, want 3 / 4", b.RuneCount(), b.Len())
	}
	if b.UTF16ToRune(3) != 2 || b.RuneToUTF16(2) != 3 {
		t.Fatalf("UTF16<->Rune mismatch: %d / %d", b.UTF16ToRune(3), b.RuneToUTF16(2))
	}

	// Caret starts at 4 (after 'b'). MoveLeft twice lands before '😀' at UTF-16 offset 1.
	b.MoveLeft(false)
	b.MoveLeft(false)
	if sel := b.Selection(); sel.Range != (input.TextRange{Start: 1, End: 1}) {
		t.Fatalf("after 2 MoveLeft, sel=%+v, want 1..1", sel)
	}

	// Shift+Right selects whole '😀' (1..3).
	b.MoveRight(true)
	if sel := b.Selection(); sel.Range != (input.TextRange{Start: 1, End: 3}) || b.SelectedText() != "😀" {
		t.Fatalf("after Shift+Right, sel=%+v text=%q, want 1..3 / 😀", sel, b.SelectedText())
	}

	// Insert '🧪' replaces '😀'.
	b.Insert("🧪")
	if b.Text() != "a🧪b" {
		t.Fatalf("after Insert emoji, text=%q, want a🧪b", b.Text())
	}

	// Backspace deletes whole '🧪' surrogate pair.
	b.Backspace()
	if b.Text() != "ab" || b.Selection().Range != (input.TextRange{Start: 1, End: 1}) {
		t.Fatalf("after Backspace, text=%q sel=%+v, want ab / 1..1", b.Text(), b.Selection())
	}

	// TextForRange across surrogate boundary snaps safely without invalid runes.
	b.SetText("a😀b")
	sub, actual := b.TextForRange(input.TextRange{Start: 2, End: 4})
	if sub != "😀b" || actual != (input.TextRange{Start: 1, End: 4}) {
		t.Fatalf("TextForRange(2..4) = (%q, %+v), want (\"😀b\", 1..4)", sub, actual)
	}
}

func TestTextBufferConfigMaskFilterMaxLengthAndSync(t *testing.T) {
	t.Parallel()
	var changes []string
	b := edit.NewTextBuffer("")
	b.MaxLength = 4
	b.MaskChar = '*'
	b.Filter = func(s string) string {
		var out []rune
		for _, r := range s {
			if r != '!' {
				out = append(out, r)
			}
		}
		return string(out)
	}
	b.OnChange = func(s string) { changes = append(changes, s) }

	b.Insert("a!b😀cd")
	if b.Text() != "ab😀c" || b.DisplayText() != "****" {
		t.Fatalf("Text=%q DisplayText=%q, want ab😀c / ****", b.Text(), b.DisplayText())
	}

	// ReadOnly blocks mutations.
	b.ReadOnly = true
	b.Backspace()
	b.Insert("z")
	if b.Text() != "ab😀c" {
		t.Fatalf("ReadOnly buffer mutated to %q", b.Text())
	}
	b.ReadOnly = false

	// State binding preserves cursor on unchanged value and resets on external change.
	st := ui.NewState("ab😀c")
	b.BindState(st)
	b.SyncFromState("pass")
	b.SetSelection(1, 2)
	b.SyncFromState("pass")
	if b.Selection().Range != (input.TextRange{Start: 1, End: 2}) {
		t.Fatalf("SyncFromState clobbered selection on unchanged state: %+v", b.Selection())
	}
	st.Set("")
	b.SyncFromState("pass")
	if b.Text() != "" || b.Selection().Range != (input.TextRange{}) {
		t.Fatalf("external state clear did not reset buffer: text=%q sel=%+v", b.Text(), b.Selection())
	}
	if len(changes) == 0 {
		t.Fatal("expected OnChange callbacks")
	}
}

func TestTextBufferUndoRedoCoalescingAndTransactions(t *testing.T) {
	t.Parallel()
	b := edit.NewTextBuffer("")
	b.MaxUndo = 50

	// Adjacent single-rune inserts coalesce into a single undo step.
	b.Insert("a")
	b.Insert("b")
	b.Insert("c")
	b.Insert("d")
	if b.Text() != "abcd" {
		t.Fatalf("text = %q, want abcd", b.Text())
	}

	// Edit-kind change: backspace coalesces separately from insert.
	b.Backspace()
	b.Backspace()
	if b.Text() != "ab" {
		t.Fatalf("after 2 backspaces, text = %q, want ab", b.Text())
	}

	// Backspace-then-type creates a new undo entry.
	b.Insert("x")
	b.Insert("y")
	if b.Text() != "abxy" {
		t.Fatalf("after type, text = %q, want abxy", b.Text())
	}

	if !b.Undo() || b.Text() != "ab" {
		t.Fatalf("1st Undo -> %q, want ab", b.Text())
	}
	if !b.Undo() || b.Text() != "abcd" {
		t.Fatalf("2nd Undo -> %q, want abcd", b.Text())
	}
	if !b.Undo() || b.Text() != "" {
		t.Fatalf("3rd Undo -> %q, want \"\"", b.Text())
	}
	if b.CanUndo() {
		t.Fatal("expected CanUndo == false at start")
	}

	// Redo restores step-by-step.
	if !b.Redo() || b.Text() != "abcd" {
		t.Fatalf("1st Redo -> %q, want abcd", b.Text())
	}
	if !b.Redo() || b.Text() != "ab" {
		t.Fatalf("2nd Redo -> %q, want ab", b.Text())
	}

	// Moving cursor breaks coalescing.
	b.MoveLeft(false)
	b.MoveRight(false)
	b.Insert("!")
	if b.CanRedo() {
		t.Fatal("expected new edit to clear Redo stack")
	}
	if !b.Undo() || b.Text() != "ab" {
		t.Fatalf("Undo after cursor move -> %q, want ab", b.Text())
	}

	// Transaction groups multiple edits + cursor moves into one undo step.
	b.BeginTransaction()
	b.Insert("1")
	b.MoveLeft(false)
	b.Insert("0")
	b.CommitHistory()
	if b.Text() != "ab01" {
		t.Fatalf("after tx, text = %q, want ab01", b.Text())
	}
	if !b.Undo() || b.Text() != "ab" {
		t.Fatalf("Undo transaction -> %q, want ab", b.Text())
	}
}

func TestTextBufferWordNavigationAndSelection(t *testing.T) {
	t.Parallel()
	b := edit.NewTextBuffer("hello_world  foo-bar")
	b.MoveDocStart(false)
	b.MoveWordRight(false)
	if b.UTF16ToRune(b.Selection().Caret()) != 11 {
		t.Fatalf("MoveWordRight caret = %d, want 11 (end of hello_world)", b.UTF16ToRune(b.Selection().Caret()))
	}
	b.MoveWordRight(true)
	if b.SelectedText() != "  foo" {
		t.Fatalf("MoveWordRight(extend) selected %q, want %q", b.SelectedText(), "  foo")
	}
	b.MoveWordLeft(false)
	if b.UTF16ToRune(b.Selection().Caret()) != 13 {
		t.Fatalf("MoveWordLeft caret = %d, want 13 (start of foo)", b.UTF16ToRune(b.Selection().Caret()))
	}

	b.SelectWordAt(2)
	if b.SelectedText() != "hello_world" {
		t.Fatalf("SelectWordAt(2) = %q, want hello_world", b.SelectedText())
	}

	b.MoveDocEnd(false)
	b.DeleteWordBackward()
	if b.Text() != "hello_world  foo-" {
		t.Fatalf("DeleteWordBackward -> %q, want %q", b.Text(), "hello_world  foo-")
	}
	b.MoveDocStart(false)
	b.DeleteWordForward()
	if b.Text() != "  foo-" {
		t.Fatalf("DeleteWordForward -> %q, want %q", b.Text(), "  foo-")
	}
}

func TestTextBufferMultilineShapedLayoutAndLineBoxes(t *testing.T) {
	t.Parallel()
	ts := text.New()
	defer ts.Close()

	txt := "first long line\nhi\nthird long line"
	b := edit.NewTextBuffer(txt)
	b.Multiline = true

	lay := ts.Layout(text.Params{
		Text:       txt,
		Style:      text.Style{Size: 14},
		Width:      220,
		KeepSpaces: true,
	})
	b.SetLayout(lay, 0, 0, 18)

	// Start on line 0 at column 8 -> Down lands at end of "hi" -> Down restores column ~8 on line 2.
	b.SetSelectionRunes(8, 8)
	b.MoveDown(false)
	if r := b.UTF16ToRune(b.Selection().Caret()); r != 18 {
		t.Fatalf("Down to short line caret rune = %d, want 18 (end of \"hi\")", r)
	}
	b.MoveDown(false)
	if r := b.UTF16ToRune(b.Selection().Caret()); r < 24 || r > 29 {
		t.Fatalf("Down from short line caret rune = %d, expected restored column around 27", r)
	}

	// LineBoxes on soft-wrapped text collapses wrapped rows per logical paragraph.
	wrappedText := "alpha beta gamma delta\nomega"
	bw := edit.NewTextBuffer(wrappedText)
	bw.Multiline = true
	wlay := ts.Layout(text.Params{
		Text:       wrappedText,
		Style:      text.Style{Size: 14},
		Width:      70,
		KeepSpaces: true,
	})
	if len(wlay.Lines) < 3 {
		t.Fatalf("expected wrapped layout to have >= 3 visual lines, got %d", len(wlay.Lines))
	}
	bw.SetLayout(wlay, 0, 0, 18)
	boxes := bw.LineBoxes(10, 20)
	if len(boxes) != 2 {
		t.Fatalf("LineBoxes count = %d, want 2 logical paragraphs", len(boxes))
	}
	if boxes[0].Line != 0 || boxes[1].Line != 1 {
		t.Fatalf("unexpected Line indices: %+v", boxes)
	}
	if boxes[0].Bounds.Y < 20 || boxes[1].Bounds.Y <= boxes[0].Bounds.Y {
		t.Fatalf("unexpected LineBoxes Y ordering: %+v", boxes)
	}

	// Hit testing and CaretRect round-trip cleanly.
	cr := bw.CaretRect()
	hitIdx := bw.IndexForLocalPoint(float32(cr.X), float32(cr.Y+cr.H*0.5))
	if hitIdx != bw.Selection().Caret() {
		t.Fatalf("hit-test round-trip = %d, want %d", hitIdx, bw.Selection().Caret())
	}

	bw.SelectAll()
	rects := bw.SelectionRects()
	if len(rects) == 0 {
		t.Fatal("expected non-empty SelectionRects when all text is selected")
	}

	// DirectedRuneSelection preserves forward vs reversed anchor/caret order.
	bd := edit.NewTextBuffer("hello😀world")
	bd.SetSelectionRunes(2, 7)
	if a, k := bd.DirectedRuneSelection(); a != 2 || k != 7 {
		t.Fatalf("forward DirectedRuneSelection = (%d,%d), want (2,7)", a, k)
	}
	bd.SetSelectionRunes(7, 2)
	if a, k := bd.DirectedRuneSelection(); a != 7 || k != 2 {
		t.Fatalf("reversed DirectedRuneSelection = (%d,%d), want (7,2)", a, k)
	}
}

func TestTextBufferDeltaUndoCoalesceIMEAndLowAlloc64K(t *testing.T) {
	// Delta undo/redo across coalesced inserts, backspaces, deletes, and IME.
	b := edit.NewTextBuffer("hello world")
	b.SetSelection(5, 5)
	b.Insert("!")
	b.Insert("?")
	if b.Text() != "hello!? world" {
		t.Fatalf("coalesced insert = %q", b.Text())
	}
	b.CommitHistory()
	b.SetSelection(13, 13)
	b.Backspace()
	b.Backspace()
	if b.Text() != "hello!? wor" {
		t.Fatalf("coalesced backspace = %q", b.Text())
	}
	b.CommitHistory()
	b.SetSelection(0, 0)
	b.DeleteForward()
	b.DeleteForward()
	if b.Text() != "llo!? wor" {
		t.Fatalf("coalesced delete = %q", b.Text())
	}
	if !b.Undo() || b.Text() != "hello!? wor" {
		t.Fatalf("undo delete = %q", b.Text())
	}
	if !b.Undo() || b.Text() != "hello!? world" {
		t.Fatalf("undo backspace = %q", b.Text())
	}
	if !b.Undo() || b.Text() != "hello world" {
		t.Fatalf("undo insert = %q", b.Text())
	}
	if !b.Redo() || b.Text() != "hello!? world" {
		t.Fatalf("redo insert = %q", b.Text())
	}

	// IME pre-mark composition over an existing selection.
	b.SetSelection(8, 13) // "world"
	b.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
	b.SetMarkedText(nil, "nih", input.TextRange{Start: 3, End: 3})
	b.ReplaceText(nil, "你")
	if b.Text() != "hello!? 你" {
		t.Fatalf("after IME commit = %q", b.Text())
	}
	if !b.Undo() || b.Text() != "hello!? world" {
		t.Fatalf("after IME undo = %q", b.Text())
	}
	if !b.Redo() || b.Text() != "hello!? 你" {
		t.Fatalf("after IME redo = %q", b.Text())
	}

	// 64 KiB buffer edit must allocate O(1) rather than cloning the whole buffer.
	big := edit.NewTextBuffer(strings.Repeat("日本語テストabcd\n", 4096))
	big.Multiline = true
	mid := big.Len() / 2
	big.SetSelection(mid, mid)
	allocs := testing.AllocsPerRun(20, func() {
		big.Insert("x")
		big.Backspace()
	})
	if allocs > 6 {
		t.Fatalf("64KiB edit+backspace allocs = %.1f, want <= 6 (O(1) delta undo)", allocs)
	}
}

func TestTextSourceUIAndTextAreaLargeDoc(t *testing.T) {
	t.Parallel()
	src := text.NewSource("hello\nworld")
	rev := ui.NewState[uint64](0)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		_ = rev.Get(c)
		ui.TextSource(c, src)
	}, uitest.TestRootOpts{Width: 300, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView(TextSource): %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	src.Edit(5, 0, " wide")
	rev.Set(1)
	tv.StepFrame(1)

	large := strings.Repeat("alpha beta gamma delta\n", 300) // > 4096 bytes
	buf := edit.NewTextBuffer(large)
	buf.Multiline = true
	tvArea, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		edit.TextArea(c, nil, edit.TextAreaOpts{
			Buffer: buf,
		}).Size(ui.Px(280), ui.Px(160))
	}, uitest.TestRootOpts{Width: 320, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView(TextArea large): %v", err)
	}
	defer tvArea.Close()
	tvArea.StepFrame(0)
	buf.Insert("X")
	tvArea.StepFrame(1)
	if !strings.HasSuffix(buf.Text(), "X") {
		t.Fatalf("TextArea large doc suffix mismatch after edit")
	}
	buf.SetText("small")
	tvArea.StepFrame(2)
	if buf.Text() != "small" {
		t.Fatalf("TextArea shrink fallback = %q, want small", buf.Text())
	}
}

func TestTextBufferDocLayoutMoveBoundsAndLineBoxes(t *testing.T) {
	t.Parallel()
	// Build a >=16KB multiline document so TextBuffer activates DocLayout.
	// Include a narrow-glyph paragraph ("iiiiii") and wide-glyph paragraph ("WWWWWW")
	// to verify shaped metrics (not monospace charAdvance fallback).
	var sb strings.Builder
	sb.WriteString("iiiiii\n")
	sb.WriteString("WWWWWW\n")
	sb.WriteString("abc שלום def\n")
	for sb.Len() < 18*1024 {
		sb.WriteString("paragraph line with several words for doc layout\n")
	}
	buf := edit.NewTextBuffer(sb.String())
	buf.Multiline = true

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		edit.TextArea(c, nil, edit.TextAreaOpts{
			Buffer: buf,
			Style:  text.Style{Size: 14},
		}).Size(ui.Px(300), ui.Px(160))
	}, uitest.TestRootOpts{Width: 340, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// BoundsForRange on DocLayout must return real shaped widths (WWWWWW wider than iiiiii).
	rNarrow, _, ok := buf.BoundsForRange(input.TextRange{Start: 0, End: 6})
	if !ok {
		t.Fatal("BoundsForRange(narrow) failed")
	}
	rWide, _, ok := buf.BoundsForRange(input.TextRange{Start: 7, End: 13})
	if !ok {
		t.Fatal("BoundsForRange(wide) failed")
	}
	if rWide.W <= rNarrow.W {
		t.Fatalf("DocLayout BoundsForRange fell back to monospace: narrow.W=%.2f wide.W=%.2f", rNarrow.W, rWide.W)
	}

	// LineBoxes on DocLayout must return real shaped per-paragraph boxes (line 1 wider than line 0).
	boxes := buf.LineBoxes(0, 0)
	if len(boxes) < 3 {
		t.Fatalf("expected >= 3 line boxes, got %d", len(boxes))
	}
	if boxes[1].Bounds.W <= boxes[0].Bounds.W {
		t.Fatalf("DocLayout LineBoxes fell back to monospace: line0.W=%.2f line1.W=%.2f", boxes[0].Bounds.W, boxes[1].Bounds.W)
	}
	if boxes[1].Bounds.Y <= boxes[0].Bounds.Y {
		t.Fatalf("expected monotonic Y in DocLayout LineBoxes: line0.Y=%.2f line1.Y=%.2f", boxes[0].Bounds.Y, boxes[1].Bounds.Y)
	}

	// MoveRight / MoveLeft across paragraph boundaries and selection collapse on DocLayout.
	buf.SetSelection(6, 6) // end of "iiiiii"
	buf.MoveRight(false)
	if buf.Selection().Range.End != 7 {
		t.Fatalf("MoveRight across newline = %d, want 7", buf.Selection().Range.End)
	}
	buf.MoveLeft(false)
	if buf.Selection().Range.End != 6 {
		t.Fatalf("MoveLeft across newline = %d, want 6", buf.Selection().Range.End)
	}
	// Selection collapse via MoveRight / MoveLeft.
	buf.SetSelection(7, 13)
	buf.MoveLeft(false)
	if buf.HasSelection() || buf.Selection().Range.End != 7 {
		t.Fatalf("MoveLeft collapse = %+v, want caret at 7", buf.Selection().Range)
	}
	buf.SetSelection(7, 13)
	buf.MoveRight(false)
	if buf.HasSelection() || buf.Selection().Range.End != 13 {
		t.Fatalf("MoveRight collapse = %+v, want caret at 13", buf.Selection().Range)
	}
}

func TestTextBufferUndoRedoAfterExternalSyncAndOpenTx(t *testing.T) {
	t.Parallel()

	// KITEDIT-01: SyncFromState shortening buffer must clear history (no slices.Replace panic).
	st := ui.NewState("hello world")
	b := edit.NewTextBuffer("hello world")
	b.BindState(st)
	b.SyncFromState("")
	b.Insert(" extra")
	if !b.CanUndo() {
		t.Fatal("expected undo history after Insert")
	}
	// No-op SyncFromState must keep undo history intact.
	b.SyncFromState("")
	if !b.CanUndo() {
		t.Fatal("no-op SyncFromState unexpectedly cleared undo history")
	}
	// External shrink clears history so Undo/Redo never panic.
	st.Set("hi")
	b.SyncFromState("")
	if b.Text() != "hi" || b.CanUndo() || b.CanRedo() {
		t.Fatalf("after external shrink: text=%q undo=%v redo=%v", b.Text(), b.CanUndo(), b.CanRedo())
	}
	if b.Undo() || b.Redo() {
		t.Fatal("Undo/Redo must return false after external SyncFromState")
	}

	// SetTextSilent shortening buffer must clear history; no-op preserves history.
	b.Insert(" there")
	b.SetTextSilent("hi there")
	if !b.CanUndo() {
		t.Fatal("no-op SetTextSilent unexpectedly cleared undo history")
	}
	b.SetTextSilent("x")
	if b.CanUndo() || b.Undo() || b.Redo() || b.Text() != "x" {
		t.Fatalf("after SetTextSilent shrink: text=%q undo=%v", b.Text(), b.CanUndo())
	}

	// Open transaction edit must invalidate stale redoStack (preventing Redo panic/corruption).
	b2 := edit.NewTextBuffer("abcdef")
	b2.Insert("12345")
	if !b2.Undo() || !b2.CanRedo() {
		t.Fatal("expected redo available before open transaction")
	}
	b2.BeginTransaction()
	b2.SetSelection(0, b2.Len())
	b2.Backspace() // empties buffer inside open tx
	if b2.CanRedo() {
		t.Fatal("edit inside open transaction must clear redoStack")
	}
	if b2.Redo() {
		t.Fatal("Redo must return false after edit inside open transaction")
	}
	b2.CommitHistory()
	if !b2.Undo() || b2.Text() != "abcdef" {
		t.Fatalf("Undo after tx: text=%q, want abcdef", b2.Text())
	}

	// Fresh buffer with open transaction: CanUndo remains false (ime_bidi_test contract),
	// yet Undo() flushes pending transaction and reverts cleanly.
	b3 := edit.NewTextBuffer("start")
	b3.BeginTransaction()
	b3.Insert("!")
	if b3.CanUndo() {
		t.Fatal("expected CanUndo==false while transaction is still open")
	}
	if !b3.Undo() || b3.Text() != "start" {
		t.Fatalf("Undo inside open tx on fresh buffer -> %q, want start", b3.Text())
	}
}

func TestTextBufferUndoAtomicTxTrimAndByteBudget(t *testing.T) {
	t.Parallel()

	// KITEDIT-03: MaxUndo counts logical txGroups and never splits a transaction.
	b := edit.NewTextBuffer("")
	b.MaxUndo = 2

	commitGroup := func(prefix string) {
		b.BeginTransaction()
		for i := range 5 {
			b.Insert(prefix)
			if i%2 == 0 {
				b.MoveLeft(false)
				b.MoveRight(false)
			}
		}
		b.CommitHistory()
	}
	commitGroup("a") // step 1: "aaaaa"
	commitGroup("b") // step 2: "aaaaabbbbb"
	commitGroup("c") // step 3: "aaaaabbbbbccccc" -> evicts ALL of step 1!

	if !b.Undo() || b.Text() != "aaaaabbbbb" {
		t.Fatalf("Undo step 3 -> %q, want aaaaabbbbb", b.Text())
	}
	if !b.Undo() || b.Text() != "aaaaa" {
		t.Fatalf("Undo step 2 -> %q, want aaaaa", b.Text())
	}
	if b.CanUndo() || b.Undo() {
		t.Fatalf("expected evicted step 1 to leave no partial txGroup; text=%q", b.Text())
	}

	// Transaction with more individual deltas than MaxUndo counts as 1 logical step
	// and survives both CommitHistory and Redo without mid-loop truncation.
	b2 := edit.NewTextBuffer("base")
	b2.MaxUndo = 3
	b2.BeginTransaction()
	for range 10 {
		b2.Insert("x")
		b2.MoveLeft(false)
		b2.MoveRight(false)
	}
	b2.CommitHistory()
	if !b2.Undo() || b2.Text() != "base" {
		t.Fatalf("Undo >MaxUndo-delta tx -> %q, want base", b2.Text())
	}
	if !b2.Redo() || b2.Text() != "basexxxxxxxxxx" {
		t.Fatalf("Redo >MaxUndo-delta tx -> %q, want basexxxxxxxxxx", b2.Text())
	}
	if !b2.Undo() || b2.Text() != "base" {
		t.Fatalf("2nd Undo after Redo of >MaxUndo-delta tx -> %q, want base", b2.Text())
	}

	// MaxUndoBytes bounds coalesced typing and multi-step history.
	b3 := edit.NewTextBuffer("")
	b3.MaxUndo = 100
	b3.MaxUndoBytes = 64 // 32 UTF-16 units
	for range 80 {
		b3.Insert("z")
	}
	undoneSteps := 0
	for b3.Undo() {
		undoneSteps++
		if undoneSteps > 100 {
			t.Fatal("unexpected infinite undo loop")
		}
	}
	if undoneSteps == 0 {
		t.Fatal("expected recent edits within byte budget to remain undoable")
	}
	if b3.Text() == "" {
		t.Fatal("expected oldest typing chunks to be evicted by MaxUndoBytes budget")
	}
}

func TestTextBufferReplaceTextExplicitRangeWithMarkedText(t *testing.T) {
	t.Parallel()

	// KITEDIT-MISSED-01: macOS insertText:replacementRange: / Windows reconversion passes r != nil
	// covering b.marked; preMarkOld must be preserved so Undo restores original text, not raw preedit.
	b := edit.NewTextBuffer("hello world")
	b.SetSelection(6, 11) // select "world"
	b.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
	if b.Text() != "hello ni" {
		t.Fatalf("during preedit Text=%q, want hello ni", b.Text())
	}
	b.ReplaceText(&input.TextRange{Start: 6, End: 8}, "你")
	if b.Text() != "hello 你" {
		t.Fatalf("after explicit-range commit Text=%q, want hello 你", b.Text())
	}
	if _, has := b.MarkedRange(); has {
		t.Fatal("expected marked range cleared after full commit")
	}
	if !b.Undo() {
		t.Fatal("expected Undo to succeed after explicit-range marked commit")
	}
	if b.Text() != "hello world" || b.Selection().Range != (input.TextRange{Start: 6, End: 11}) {
		t.Fatalf("Undo resurrected preedit or lost selection: Text=%q Sel=%+v, want hello world / 6..11",
			b.Text(), b.Selection().Range)
	}
	if b.CanUndo() {
		t.Fatal("expected single undo step for marked composition")
	}

	// Partial clause commit inside marked range preserves remaining marked tail and preMarkOld.
	b2 := edit.NewTextBuffer("hello world")
	b2.SetSelection(6, 11)
	b2.SetMarkedText(nil, "niho", input.TextRange{Start: 4, End: 4})
	b2.ReplaceText(&input.TextRange{Start: 6, End: 8}, "你")
	if b2.Text() != "hello 你ho" {
		t.Fatalf("after partial clause commit Text=%q, want hello 你ho", b2.Text())
	}
	mr, has := b2.MarkedRange()
	if !has || mr != (input.TextRange{Start: 7, End: 9}) {
		t.Fatalf("after partial clause commit MarkedRange=(%+v, %v), want (7..9, true)", mr, has)
	}
	b2.ReplaceText(&input.TextRange{Start: 7, End: 9}, "好")
	if b2.Text() != "hello 你好" {
		t.Fatalf("after final clause commit Text=%q, want hello 你好", b2.Text())
	}
	if _, has := b2.MarkedRange(); has {
		t.Fatal("expected marked range cleared after final clause commit")
	}
	if !b2.Undo() || b2.Text() != "hello world" || b2.Selection().Range != (input.TextRange{Start: 6, End: 11}) {
		t.Fatalf("after two-clause Undo: Text=%q Sel=%+v, want hello world / 6..11", b2.Text(), b2.Selection().Range)
	}

	// Disjoint explicit ReplaceText during active composition preserves both edits in undo history.
	b3 := edit.NewTextBuffer("hello world")
	b3.SetSelection(6, 11)
	b3.SetMarkedText(nil, "ni", input.TextRange{Start: 2, End: 2})
	b3.ReplaceText(&input.TextRange{Start: 0, End: 5}, "hi")
	if b3.Text() != "hi ni" {
		t.Fatalf("after disjoint ReplaceText: Text=%q, want hi ni", b3.Text())
	}
	if !b3.Undo() || b3.Text() != "hello ni" {
		t.Fatalf("1st Undo after disjoint ReplaceText: Text=%q, want hello ni", b3.Text())
	}
	if !b3.Undo() || b3.Text() != "hello world" {
		t.Fatalf("2nd Undo after disjoint ReplaceText: Text=%q, want hello world", b3.Text())
	}
}
