package edit

import (
	"testing"
	"time"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func pressEditKey(buf *TextBuffer, mac bool, key input.Key, mods input.Modifiers, multiline bool) bool {
	ev := &ui.InputEvent{Key: key, Mods: mods}
	return handleCommonEditKeyDown(ev, buf, false, false, multiline, mac, func() string { return "" }, func(string) {}, nil)
}

func TestEditShortcutsFollowPlatformConventions(t *testing.T) {
	t.Parallel()
	const s = "hello world"
	caret := func(b *TextBuffer) int { return b.Selection().Range.End }

	// Mac: Ctrl+A/E are Emacs line ends, not select-all.
	b := NewTextBuffer(s)
	b.SetSelection(5, 5)
	pressEditKey(b, true, input.KeyA, input.ModCtrl, false)
	if b.HasSelection() || caret(b) != 0 {
		t.Fatalf("mac Ctrl+A: sel=%v, want caret 0 without selection", b.Selection().Range)
	}
	pressEditKey(b, true, input.KeyE, input.ModCtrl, false)
	if caret(b) != b.Len() {
		t.Fatalf("mac Ctrl+E: caret=%d, want %d", caret(b), b.Len())
	}
	pressEditKey(b, true, input.KeyB, input.ModCtrl, false)
	pressEditKey(b, true, input.KeyH, input.ModCtrl, false)
	if b.Text() != "hello word" {
		t.Fatalf("mac Ctrl+B, Ctrl+H: text=%q", b.Text())
	}
	b.SetSelection(5, 5)
	pressEditKey(b, true, input.KeyK, input.ModCtrl, false)
	if b.Text() != "hello" {
		t.Fatalf("mac Ctrl+K: text=%q, want hello", b.Text())
	}
	// Mac: Cmd+A selects all; Option+Left moves by word.
	b = NewTextBuffer(s)
	pressEditKey(b, true, input.KeyA, input.ModSuper, false)
	if r := b.Selection().Range; r.Start != 0 || r.End != b.Len() {
		t.Fatalf("mac Cmd+A: sel=%v", r)
	}
	b.SetSelection(b.Len(), b.Len())
	pressEditKey(b, true, input.KeyLeft, input.ModAlt, false)
	if caret(b) != 6 {
		t.Fatalf("mac Option+Left: caret=%d, want 6", caret(b))
	}
	// Mac: Ctrl+Left is not a word move (it falls through to a plain move).
	b.SetSelection(b.Len(), b.Len())
	pressEditKey(b, true, input.KeyLeft, input.ModCtrl, false)
	if caret(b) != b.Len()-1 {
		t.Fatalf("mac Ctrl+Left: caret=%d, want %d", caret(b), b.Len()-1)
	}

	// Elsewhere: Ctrl+A selects all, Ctrl+Left moves by word, Super does nothing.
	b = NewTextBuffer(s)
	pressEditKey(b, false, input.KeyA, input.ModCtrl, false)
	if r := b.Selection().Range; r.Start != 0 || r.End != b.Len() {
		t.Fatalf("Ctrl+A: sel=%v", r)
	}
	b.SetSelection(b.Len(), b.Len())
	pressEditKey(b, false, input.KeyLeft, input.ModCtrl, false)
	if caret(b) != 6 {
		t.Fatalf("Ctrl+Left: caret=%d, want 6", caret(b))
	}
	b.SetSelection(3, 3)
	if pressEditKey(b, false, input.KeyA, input.ModSuper, false) || b.HasSelection() {
		t.Fatalf("Super+A off-Mac should not be handled: sel=%v", b.Selection().Range)
	}
	b.SetSelection(b.Len(), b.Len())
	pressEditKey(b, false, input.KeyLeft, input.ModSuper, false)
	if caret(b) != b.Len()-1 {
		t.Fatalf("Super+Left off-Mac: caret=%d, want plain move to %d", caret(b), b.Len()-1)
	}
}

func TestEditModsRejectMultiModifierGlobalChords(t *testing.T) {
	t.Parallel()
	const s = "hello world"
	cases := []struct {
		name string
		mac  bool
		key  input.Key
		mods input.Modifiers
	}{
		{"mac Cmd+Opt+A", true, input.KeyA, input.ModSuper | input.ModAlt},
		{"mac Cmd+Opt+C", true, input.KeyC, input.ModSuper | input.ModAlt},
		{"mac Cmd+Opt+V", true, input.KeyV, input.ModSuper | input.ModAlt},
		{"mac Cmd+Opt+X", true, input.KeyX, input.ModSuper | input.ModAlt},
		{"mac Cmd+Opt+Z", true, input.KeyZ, input.ModSuper | input.ModAlt},
		{"mac Cmd+Ctrl+Z", true, input.KeyZ, input.ModSuper | input.ModCtrl},
		{"mac Cmd+Opt+Left", true, input.KeyLeft, input.ModSuper | input.ModAlt},
		{"mac Cmd+Ctrl+Right", true, input.KeyRight, input.ModSuper | input.ModCtrl},
		{"mac Ctrl+Opt+Backspace", true, input.KeyBackspace, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+A", false, input.KeyA, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+C", false, input.KeyC, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+V", false, input.KeyV, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+X", false, input.KeyX, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+Z", false, input.KeyZ, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+Y", false, input.KeyY, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+Left", false, input.KeyLeft, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Alt+Home", false, input.KeyHome, input.ModCtrl | input.ModAlt},
		{"off-mac Ctrl+Super+Left", false, input.KeyLeft, input.ModCtrl | input.ModSuper},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := NewTextBuffer(s)
			b.SetSelection(5, 5)
			ev := &ui.InputEvent{Key: tc.key, Mods: tc.mods}
			handled := handleCommonEditKeyDown(ev, b, false, false, false, tc.mac, func() string { return "clip" }, func(string) {}, func() {})
			if handled || ev.Handled() {
				t.Fatalf("%s was swallowed (handled=%v ev.Handled=%v)", tc.name, handled, ev.Handled())
			}
			if b.Text() != s || b.Selection().Range != (input.TextRange{Start: 5, End: 5}) {
				t.Fatalf("%s mutated buffer: text=%q sel=%+v", tc.name, b.Text(), b.Selection().Range)
			}
		})
	}
}

func TestMenuValidationNeverCallsSyncReadClipboardText(t *testing.T) {
	// Not parallel: temporarily swaps package-level clipboard hook vars.
	origRead := readClipboardTextFn
	origHas := hasClipboardTextFn
	defer func() {
		readClipboardTextFn = origRead
		hasClipboardTextFn = origHas
	}()

	var readCalls, hasCalls int
	readClipboardTextFn = func() string {
		readCalls++
		return "pasted-text"
	}
	hasClipboardTextFn = func() bool {
		hasCalls++
		return true
	}

	b := NewTextBuffer("abc")
	canPaste := func() bool { return hasClipboardTextFn() }
	if !canEditCommand("paste", b, false, false, false, canPaste) {
		t.Fatal("expected paste command enabled when clipboard advertises text")
	}
	if !canEditCommand("pasteAndMatchStyle", b, false, false, false, canPaste) {
		t.Fatal("expected pasteAndMatchStyle command enabled when clipboard advertises text")
	}
	if readCalls != 0 {
		t.Fatalf("canEditCommand(paste) invoked synchronous ReadText %d times, want 0", readCalls)
	}
	if hasCalls != 2 {
		t.Fatalf("expected 2 non-materializing format probes, got %d", hasCalls)
	}

	// Executing paste materializes clipboard text once.
	if !execEditCommand("paste", b, false, false, false, func() string { return readClipboardTextFn() }, func(string) {}) {
		t.Fatal("expected execEditCommand(paste) to succeed")
	}
	if readCalls != 1 || b.Text() != "abcpasted-text" {
		t.Fatalf("after paste: readCalls=%d text=%q, want 1 / abcpasted-text", readCalls, b.Text())
	}

	// End-to-end TextInput & TextArea SurfaceCommandEnabled + context menu open
	// with ReadClipboard == nil must also avoid synchronous ReadText().
	readCalls, hasCalls = 0, 0
	inVal := ui.NewState("hello")
	areaVal := ui.NewState("world")
	var inKey, areaKey ui.NodeKey
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Body(func() {
			inKey = TextInput(c, inVal).Size(ui.Px(180), ui.Px(32)).Key()
			areaKey = TextArea(c, areaVal).Size(ui.Px(180), ui.Px(60)).Key()
		})
	}, uitest.TestRootOpts{Width: 220, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	for _, k := range []ui.NodeKey{inKey, areaKey} {
		tv.Focus(k)
		tv.StepFrame(0)
		if out := tv.SendEvent(uitest.Event{Kind: uitest.SurfaceCommandEnabled, Text: "paste"}); out != uitest.OutcomeHandled {
			t.Fatalf("SurfaceCommandEnabled(paste) = %v, want OutcomeHandled", out)
		}
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyContextMenu})
		tv.StepFrame(16 * time.Millisecond)
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEscape})
		tv.StepFrame(16 * time.Millisecond)
	}
	if readCalls != 0 {
		t.Fatalf("widget menu/command validation invoked synchronous ReadText %d times, want 0", readCalls)
	}
	if hasCalls == 0 {
		t.Fatal("expected widget menu/command validation to query clipboard formats")
	}
}
