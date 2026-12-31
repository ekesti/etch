package ui

import (
	"slices"
	"testing"
	"time"

	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
)

func TestRawKeyPressedReleasedDelivery(t *testing.T) {
	type rec struct {
		source string
		phase  EventPhase
		kind   EventKind
		key    input.Key
		phys   input.Key
		code   input.KeyCode
		mods   input.Modifiers
		repeat bool
	}
	var got []rec
	var boxRef Ref
	consumeCode := input.CodeUnknown

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(200), Px(100)).Input(Input{
			OnCapture: func(ev *InputEvent) {
				if ev.Kind == EventKeyDown || ev.Kind == EventKeyUp {
					got = append(got, rec{"capture", ev.Phase, ev.Kind, ev.Key, ev.PhysicalKey, ev.Code, ev.Mods, ev.Repeat})
				}
			},
		}).Body(func() {
			Box(c).Ref(&boxRef).Size(Px(100), Px(50)).Focusable().
				OnKeyDown(func(ev *InputEvent) {
					got = append(got, rec{"short", ev.Phase, ev.Kind, ev.Key, ev.PhysicalKey, ev.Code, ev.Mods, ev.Repeat})
					if consumeCode != input.CodeUnknown && ev.Code == consumeCode {
						ev.StopPropagation()
					}
				}).
				Input(Input{
					OnKeyDown: func(ev *InputEvent) {
						got = append(got, rec{"down", ev.Phase, ev.Kind, ev.Key, ev.PhysicalKey, ev.Code, ev.Mods, ev.Repeat})
					},
					OnKeyUp: func(ev *InputEvent) {
						got = append(got, rec{"up", ev.Phase, ev.Kind, ev.Key, ev.PhysicalKey, ev.Code, ev.Mods, ev.Repeat})
						if consumeCode != input.CodeUnknown && ev.Code == consumeCode {
							ev.StopPropagation()
						}
					},
				})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	boxRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// 1. Bare non-Latin letter on Linux: RawKeyPressed -> KeyReleased with PhysicalKey+Code.
	got = nil
	out := v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.RawKeyPressed,
		PhysicalKey: input.KeyA,
		Code:        input.CodeKeyA,
		Repeat:      true,
	})
	if out != osinput.OutcomeIgnored {
		t.Fatalf("unhandled RawKeyPressed outcome = %v, want OutcomeIgnored", out)
	}
	v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyReleased,
		PhysicalKey: input.KeyA,
		Code:        input.CodeKeyA,
	})
	wantNonLatin := []rec{
		{"capture", PhaseCapture, EventKeyDown, input.KeyUnknown, input.KeyA, input.CodeKeyA, 0, true},
		{"short", PhaseTarget, EventKeyDown, input.KeyUnknown, input.KeyA, input.CodeKeyA, 0, true},
		{"down", PhaseTarget, EventKeyDown, input.KeyUnknown, input.KeyA, input.CodeKeyA, 0, true},
		{"capture", PhaseCapture, EventKeyUp, input.KeyUnknown, input.KeyA, input.CodeKeyA, 0, false},
		{"up", PhaseTarget, EventKeyUp, input.KeyUnknown, input.KeyA, input.CodeKeyA, 0, false},
	}
	if !slices.Equal(got, wantNonLatin) {
		t.Fatalf("non-Latin events:\n got %+v\nwant %+v", got, wantNonLatin)
	}

	// 2. Side-specific modifiers, CapsLock, F13, and numpad operators arrive as EventKeyDown/EventKeyUp.
	for _, tc := range []struct {
		name string
		code input.KeyCode
		mods input.Modifiers
	}{
		{"ShiftRight", input.CodeShiftRight, input.ModShift},
		{"ControlLeft", input.CodeControlLeft, input.ModCtrl},
		{"CapsLock", input.CodeCapsLock, 0},
		{"F13", input.CodeF13, 0},
		{"F24", input.CodeF24, 0},
		{"NumpadAdd", input.CodeNumpadAdd, 0},
		{"NumpadMultiply", input.CodeNumpadMultiply, 0},
	} {
		got = nil
		v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, Key: input.KeyA, Code: tc.code, Mods: tc.mods})
		v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyReleased, Key: input.KeyA, Code: tc.code, Mods: 0})
		want := []rec{
			{"capture", PhaseCapture, EventKeyDown, input.KeyUnknown, input.KeyUnknown, tc.code, tc.mods, false},
			{"short", PhaseTarget, EventKeyDown, input.KeyUnknown, input.KeyUnknown, tc.code, tc.mods, false},
			{"down", PhaseTarget, EventKeyDown, input.KeyUnknown, input.KeyUnknown, tc.code, tc.mods, false},
			{"capture", PhaseCapture, EventKeyUp, input.KeyUnknown, input.KeyUnknown, tc.code, 0, false},
			{"up", PhaseTarget, EventKeyUp, input.KeyUnknown, input.KeyUnknown, tc.code, 0, false},
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.name, got, want)
		}
	}

	// 3. Handled RawKeyPressed/RawKeyReleased return OutcomeHandled and respect StopPropagation.
	consumeCode = input.CodeF13
	got = nil
	if out := v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, Code: input.CodeF13}); out != osinput.OutcomeHandled {
		t.Fatalf("handled RawKeyPressed outcome = %v, want OutcomeHandled", out)
	}
	if out := v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyReleased, Code: input.CodeF13}); out != osinput.OutcomeHandled {
		t.Fatalf("handled RawKeyReleased outcome = %v, want OutcomeHandled", out)
	}
	for _, r := range got {
		if r.source == "down" {
			t.Fatalf("StopPropagation in shorthand OnKeyDown did not stop Input.OnKeyDown: %+v", got)
		}
	}
}

func TestRawKeyTextInputAndIMESuppression(t *testing.T) {
	var fieldRef Ref
	var receivedText []string
	consumeCode := input.CodeUnknown

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Ref(&fieldRef).Size(Px(150), Px(32)).Focusable().
			TextInput(TextInputOpts{Client: &testSyncIMEClient{}}).
			Input(Input{
				OnKeyDown: func(ev *InputEvent) {
					if consumeCode != input.CodeUnknown && ev.Code == consumeCode {
						ev.StopPropagation()
					}
				},
				OnTextInput: func(ev *InputEvent) {
					receivedText = append(receivedText, ev.Text)
				},
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	fieldRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// 1. Unhandled printable RawKeyPressed (bare Cyrillic letter on Linux) returns
	//    OutcomeTextInput and allows the following TextInput commit through.
	out := v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.RawKeyPressed,
		PhysicalKey: input.KeyA,
		Code:        input.CodeKeyA,
		Timestamp:   10 * time.Millisecond,
	})
	if out != osinput.OutcomeTextInput {
		t.Fatalf("unhandled printable RawKeyPressed in TextInput = %v, want OutcomeTextInput", out)
	}
	v.dispatchEvent(osinput.SurfaceEvent{
		Kind:      osinput.TextInput,
		Text:      "ф",
		Timestamp: 11 * time.Millisecond,
	})
	if !slices.Equal(receivedText, []string{"ф"}) {
		t.Fatalf("receivedText = %v, want [ф]", receivedText)
	}

	// 2. Handled printable RawKeyPressed returns OutcomeHandled and suppresses TextInput.
	consumeCode = input.CodeKeyA
	receivedText = nil
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.RawKeyPressed,
		PhysicalKey: input.KeyA,
		Code:        input.CodeKeyA,
		Timestamp:   20 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled {
		t.Fatalf("handled printable RawKeyPressed = %v, want OutcomeHandled", out)
	}
	v.dispatchEvent(osinput.SurfaceEvent{
		Kind:      osinput.TextInput,
		Text:      "ф",
		Timestamp: 21 * time.Millisecond,
	})
	if len(receivedText) != 0 {
		t.Fatalf("handled RawKeyPressed failed to suppress TextInput: got %v", receivedText)
	}

	// 3. Unhandled non-character RawKeyPressed (Alt/Shift/CapsLock/F13) returns OutcomeIgnored
	//    even while TextInput is focused so OS shortcuts like Windows Alt menu bar keep working.
	consumeCode = input.CodeUnknown
	for _, tc := range []struct {
		code input.KeyCode
		mods input.Modifiers
	}{
		{input.CodeAltLeft, input.ModAlt},
		{input.CodeShiftLeft, input.ModShift},
		{input.CodeCapsLock, 0},
		{input.CodeF13, 0},
	} {
		out = v.dispatchEvent(osinput.SurfaceEvent{
			Kind:      osinput.RawKeyPressed,
			Code:      tc.code,
			Mods:      tc.mods,
			Timestamp: 30 * time.Millisecond,
		})
		if out != osinput.OutcomeIgnored {
			t.Errorf("unhandled non-text RawKeyPressed(%v) in TextInput = %v, want OutcomeIgnored", tc.code, out)
		}
	}

	// 4. Handled non-character RawKeyPressed (e.g. ShiftLeft listener) must NOT suppress
	//    a subsequent TextInput event.
	consumeCode = input.CodeShiftLeft
	receivedText = nil
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:      osinput.RawKeyPressed,
		Code:      input.CodeShiftLeft,
		Mods:      input.ModShift,
		Timestamp: 40 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled {
		t.Fatalf("handled ShiftLeft RawKeyPressed = %v, want OutcomeHandled", out)
	}
	v.dispatchEvent(osinput.SurfaceEvent{
		Kind:      osinput.TextInput,
		Text:      "A",
		Timestamp: 45 * time.Millisecond,
	})
	if !slices.Equal(receivedText, []string{"A"}) {
		t.Fatalf("handled ShiftLeft wrongly suppressed subsequent TextInput: got %v, want [A]", receivedText)
	}
}

func TestOnWindowShortcutCodePhysicalMatching(t *testing.T) {
	var wireHits, undoHits, logicalWHits, logicalCommaHits, f13Hits, numpadAddHits, capsHits int
	var textEvents []string
	var canvasRef Ref

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		OnWindowShortcut(c, input.KeyW, 0, func() { logicalWHits++ })
		OnWindowShortcut(c, input.KeyComma, 0, func() { logicalCommaHits++ })
		OnWindowShortcutCode(c, input.CodeKeyW, 0, func() { wireHits++ })
		OnWindowShortcutCode(c, input.CodeKeyZ, input.ModPrimary, func() { undoHits++ })
		OnWindowShortcutCode(c, input.CodeF13, 0, func() { f13Hits++ })
		OnWindowShortcutCode(c, input.CodeNumpadAdd, 0, func() { numpadAddHits++ })
		OnWindowShortcutCode(c, input.CodeCapsLock, 0, func() { capsHits++ })

		Box(c).Ref(&canvasRef).Size(Px(300), Px(200)).Focusable().Input(Input{
			OnTextInput: func(ev *InputEvent) {
				textEvents = append(textEvents, ev.Text)
			},
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	canvasRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// 1. Linux bare Cyrillic press on physical W (ц): RawKeyPressed with KeyUnknown + CodeKeyW.
	out := v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.RawKeyPressed,
		PhysicalKey: input.KeyW,
		Code:        input.CodeKeyW,
		Timestamp:   10 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled || wireHits != 1 || logicalWHits != 0 {
		t.Fatalf("Linux Cyrillic RawKeyPressed: out=%v wire=%d logicalW=%d, want Handled/1/0", out, wireHits, logicalWHits)
	}
	// Follow-up TextInput from the same physical key press must be suppressed.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.TextInput, Text: "ц", Timestamp: 11 * time.Millisecond})
	if len(textEvents) != 0 {
		t.Fatalf("physical shortcut did not suppress follow-up TextInput: %v", textEvents)
	}

	// 2. macOS bare Cyrillic press on physical W: KeyPressed with KeyUnknown + CodeKeyW.
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyPressed,
		Key:         input.KeyUnknown,
		PhysicalKey: input.KeyW,
		Code:        input.CodeKeyW,
		Timestamp:   20 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled || wireHits != 2 || logicalWHits != 0 {
		t.Fatalf("macOS Cyrillic KeyPressed: out=%v wire=%d logicalW=%d, want Handled/2/0", out, wireHits, logicalWHits)
	}

	// 3. Dvorak layout: physical W key produces logical Comma (',').
	//    Physical CodeKeyW shortcut matches (LIFO registered after logical KeyComma), logical KeyW does not.
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyPressed,
		Key:         input.KeyComma,
		PhysicalKey: input.KeyW,
		Code:        input.CodeKeyW,
		Timestamp:   30 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled || wireHits != 3 || logicalWHits != 0 || logicalCommaHits != 0 {
		t.Fatalf("Dvorak physical W: out=%v wire=%d logicalW=%d logicalComma=%d, want Handled/3/0/0",
			out, wireHits, logicalWHits, logicalCommaHits)
	}

	// 4. AZERTY layout: physical W key produces logical Z.
	//    Physical CodeKeyW matches; logical KeyW does not.
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyPressed,
		Key:         input.KeyZ,
		PhysicalKey: input.KeyW,
		Code:        input.CodeKeyW,
		Timestamp:   40 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled || wireHits != 4 || logicalWHits != 0 {
		t.Fatalf("AZERTY physical W: out=%v wire=%d logicalW=%d, want Handled/4/0", out, wireHits, logicalWHits)
	}

	// 5. Pressing physical Comma key on Dvorak/QWERTY still fires logical KeyComma.
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyPressed,
		Key:         input.KeyComma,
		PhysicalKey: input.KeyComma,
		Code:        input.CodeComma,
		Timestamp:   50 * time.Millisecond,
	})
	if out != osinput.OutcomeHandled || logicalCommaHits != 1 {
		t.Fatalf("logical KeyComma: out=%v hits=%d, want Handled/1", out, logicalCommaHits)
	}

	// 6. Modified physical shortcut (ModPrimary + CodeKeyZ) on Cyrillic layout (KeyUnknown)
	//    and strict modifier matching.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyUnknown, PhysicalKey: input.KeyZ, Code: input.CodeKeyZ})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyUnknown, PhysicalKey: input.KeyZ, Code: input.CodeKeyZ, Mods: input.ModPrimary | input.ModShift})
	if undoHits != 0 {
		t.Fatalf("wrong modifier combinations triggered ModPrimary+CodeKeyZ: hits=%d", undoHits)
	}
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyPressed,
		Key:         input.KeyUnknown,
		PhysicalKey: input.KeyZ,
		Code:        input.CodeKeyZ,
		Mods:        input.ModPrimary,
	})
	if out != osinput.OutcomeHandled || undoHits != 1 {
		t.Fatalf("ModPrimary+CodeKeyZ Cyrillic: out=%v hits=%d, want Handled/1", out, undoHits)
	}

	// 7. Extended physical keys (F13, NumpadAdd, CapsLock) work via RawKeyPressed and KeyPressed.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, Code: input.CodeF13})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyUnknown, Code: input.CodeF13})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, Code: input.CodeNumpadAdd})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, Code: input.CodeCapsLock})
	if f13Hits != 2 || numpadAddHits != 1 || capsHits != 1 {
		t.Fatalf("extended keys: f13=%d numpadAdd=%d caps=%d, want 2/1/1", f13Hits, numpadAddHits, capsHits)
	}
}

func TestOnWindowShortcutCodeScopingSuppressionAndLifecycle(t *testing.T) {
	modalOpen := NewState(false)
	mountScoped := NewState(true)
	scopeDisabled := NewState(false)
	var textRef, otherRef, capRef Ref
	var wireHits, allowTextHits, modalExemptHits, scopedHits int
	var textReceived []string
	var capKeyCodes []input.KeyCode

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		OnWindowShortcutCode(c, input.CodeKeyW, 0, func() { wireHits++ })
		OnWindowShortcutCode(c, input.CodeKeyS, input.ModPrimary, func() { allowTextHits++ }, ShortcutOpts{AllowInTextInput: true})
		OnWindowShortcutCode(c, input.CodeKeyE, input.ModPrimary, func() { modalExemptHits++ }, ShortcutOpts{ModalExempt: true})

		Col(c).Fill().Body(func() {
			Box(c).Ref(&textRef).Size(Px(120), Px(30)).Focusable().
				TextInput(TextInputOpts{Client: &testSyncIMEClient{}}).
				Input(Input{
					OnTextInput: func(ev *InputEvent) {
						textReceived = append(textReceived, ev.Text)
					},
				})
			Box(c).Ref(&otherRef).Size(Px(120), Px(30)).Focusable()
			Box(c).Ref(&capRef).Size(Px(120), Px(30)).
				Focus(FocusNode{CaptureShortcuts: true}).
				OnKeyDown(func(ev *InputEvent) {
					capKeyCodes = append(capKeyCodes, ev.Code)
				})
			if mountScoped.Get(c) {
				Scope(c, func(c *Ctx) {
					Box(c).Size(Px(80), Px(20)).Disabled(scopeDisabled.Get(c)).Body(func() {
						OnWindowShortcutCode(c, input.CodeKeyR, 0, func() { scopedHits++ })
					})
				})
			}
		})

		if modalOpen.Get(c) {
			Box(c).Absolute().Size(Px(120), Px(100)).Portal(PortalOpts{Modal: true})
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. Focus TextInput: default physical shortcut suppressed and Cyrillic typing works intact;
	//    AllowInTextInput physical shortcut still fires.
	textRef.Focus(FocusOpts{Quiet: true})
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	out := v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.RawKeyPressed,
		PhysicalKey: input.KeyW,
		Code:        input.CodeKeyW,
		Timestamp:   10 * time.Millisecond,
	})
	if out != osinput.OutcomeTextInput || wireHits != 0 {
		t.Fatalf("TextInput suppression: out=%v wireHits=%d, want OutcomeTextInput/0", out, wireHits)
	}
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.TextInput, Text: "ц", Timestamp: 11 * time.Millisecond})
	if !slices.Equal(textReceived, []string{"ц"}) {
		t.Fatalf("suppressed physical shortcut blocked TextInput: got %v, want [ц]", textReceived)
	}
	out = v.dispatchEvent(osinput.SurfaceEvent{
		Kind:        osinput.KeyPressed,
		Key:         input.KeyUnknown,
		PhysicalKey: input.KeyS,
		Code:        input.CodeKeyS,
		Mods:        input.ModPrimary,
	})
	if out != osinput.OutcomeHandled || allowTextHits != 1 {
		t.Fatalf("AllowInTextInput physical shortcut: out=%v hits=%d, want Handled/1", out, allowTextHits)
	}

	// 2. Focus CaptureShortcuts node: physical shortcuts suppressed and OnKeyDown receives raw code.
	capRef.Focus(FocusOpts{Quiet: true})
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, PhysicalKey: input.KeyW, Code: input.CodeKeyW})
	if wireHits != 0 || !slices.Equal(capKeyCodes, []input.KeyCode{input.CodeKeyW}) {
		t.Fatalf("CaptureShortcuts: wireHits=%d capKeyCodes=%v, want 0/[CodeKeyW]", wireHits, capKeyCodes)
	}

	// 3. Open modal portal above root: non-exempt physical shortcut suppressed, ModalExempt fires.
	otherRef.Focus(FocusOpts{Quiet: true})
	modalOpen.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, PhysicalKey: input.KeyW, Code: input.CodeKeyW})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyUnknown, PhysicalKey: input.KeyE, Code: input.CodeKeyE, Mods: input.ModPrimary})
	if wireHits != 0 || modalExemptHits != 1 {
		t.Fatalf("modal suppression: wireHits=%d modalExemptHits=%d, want 0/1", wireHits, modalExemptHits)
	}
	modalOpen.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 80*time.Millisecond)

	// 4. Scoped physical shortcut: fires when enabled, suppressed when disabled, removed on unmount.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, PhysicalKey: input.KeyR, Code: input.CodeKeyR})
	if scopedHits != 1 {
		t.Fatalf("scoped physical shortcut hits = %d, want 1", scopedHits)
	}
	scopeDisabled.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 96*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, PhysicalKey: input.KeyR, Code: input.CodeKeyR})
	if scopedHits != 1 {
		t.Fatalf("disabled scoped physical shortcut fired: hits = %d, want 1", scopedHits)
	}
	scopeDisabled.Set(false)
	mountScoped.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 112*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, PhysicalKey: input.KeyR, Code: input.CodeKeyR})
	if scopedHits != 1 {
		t.Fatalf("unmounted scoped physical shortcut fired: hits = %d, want 1", scopedHits)
	}
}

func TestLogicalOnWindowShortcutRegressionAndTextSuppression(t *testing.T) {
	var logicalHits int
	var textRef, otherRef Ref
	var received []string

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		OnWindowShortcut(c, input.KeyK, 0, func() { logicalHits++ })
		Col(c).Fill().Body(func() {
			Box(c).Ref(&textRef).Size(Px(120), Px(30)).Focusable().
				TextInput(TextInputOpts{Client: &testSyncIMEClient{}}).
				Input(Input{
					OnTextInput: func(ev *InputEvent) {
						received = append(received, ev.Text)
					},
				})
			Box(c).Ref(&otherRef).Size(Px(120), Px(30)).Focusable()
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Non-text focus: logical shortcut matches logical KeyK regardless of Code,
	// and never matches KeyUnknown even when Code == CodeKeyK.
	otherRef.Focus(FocusOpts{Quiet: true})
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.RawKeyPressed, PhysicalKey: input.KeyK, Code: input.CodeKeyK})
	if logicalHits != 0 {
		t.Fatalf("logical OnWindowShortcut matched KeyUnknown: hits=%d", logicalHits)
	}
	// Dvorak: logical KeyK sits at physical CodeKeyV; logical shortcut still matches.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyK, PhysicalKey: input.KeyV, Code: input.CodeKeyV})
	if logicalHits != 1 {
		t.Fatalf("logical OnWindowShortcut failed on remapped layout: hits=%d, want 1", logicalHits)
	}

	// TextInput focused: logical shortcut is suppressed and typing "k" reaches OnTextInput.
	textRef.Focus(FocusOpts{Quiet: true})
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	out := v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyK, Code: input.CodeKeyK, Text: "k", Timestamp: 10 * time.Millisecond})
	if out != osinput.OutcomeTextInput || logicalHits != 1 {
		t.Fatalf("TextInput logical suppression: out=%v hits=%d, want OutcomeTextInput/1", out, logicalHits)
	}
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.TextInput, Text: "k", Timestamp: 11 * time.Millisecond})
	if !slices.Equal(received, []string{"k"}) {
		t.Fatalf("TextInput after suppressed logical shortcut = %v, want [k]", received)
	}
}

func TestViewKeyPhysicalCodeShortcut(t *testing.T) {
	var f13Hits int
	var nvRef Ref
	handle := &stubNativeViewHandle{}
	evView := &stubEmbeddedView{}
	surf := rt.NewSurface(nil, 200, 120, 1)
	v := newView(surf, func(c *Ctx) {
		OnWindowShortcutCode(c, input.CodeF13, 0, func() { f13Hits++ })
		NativeView(c, handle).Ref(&nvRef).Size(Px(200), Px(120))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	v.nativeViews[nvRef.nodeID()].resolved = evView

	out := v.dispatchEvent(osinput.SurfaceEvent{
		Kind: osinput.ViewKey,
		View: evView,
		Code: input.CodeF13,
	})
	if out != osinput.OutcomeHandled || f13Hits != 1 {
		t.Fatalf("ViewKey with CodeF13: out=%v hits=%d, want Handled/1", out, f13Hits)
	}
}

type stubNativeViewHandle struct{}

func (*stubNativeViewHandle) IsDestroyed() bool { return false }
func (*stubNativeViewHandle) Focus()            {}
func (*stubNativeViewHandle) Blur()             {}
func (*stubNativeViewHandle) Close() error      { return nil }

type stubEmbeddedView struct{}

func (*stubEmbeddedView) Focus()       {}
func (*stubEmbeddedView) Blur()        {}
func (*stubEmbeddedView) TabInto(bool) {}
func (*stubEmbeddedView) Close()       {}
