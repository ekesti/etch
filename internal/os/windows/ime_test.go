//go:build windows && (amd64 || arm64)

package windows

import (
	"testing"
	"unicode/utf16"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
)

type stubWinTextClient struct {
	marked      bool
	mark        driver.TextRange
	replaced    []string
	markeds     []string
	unmarks     int
	onReplace   func(string)
	onSetMarked func(string)
}

func (c *stubWinTextClient) TextForRange(r driver.TextRange) (string, driver.TextRange) {
	return "", r
}
func (c *stubWinTextClient) Selection() driver.TextSelection {
	return driver.TextSelection{}
}
func (c *stubWinTextClient) MarkedRange() (driver.TextRange, bool) {
	return c.mark, c.marked
}
func (c *stubWinTextClient) ReplaceText(_ *driver.TextRange, s string) {
	c.replaced = append(c.replaced, s)
	c.marked = false
	if c.onReplace != nil {
		c.onReplace(s)
	}
}
func (c *stubWinTextClient) SetMarkedText(_ *driver.TextRange, s string, _ driver.TextRange) {
	c.markeds = append(c.markeds, s)
	c.marked = s != ""
	if c.onSetMarked != nil {
		c.onSetMarked(s)
	}
}
func (c *stubWinTextClient) UnmarkText() {
	c.marked = false
	c.unmarks++
}
func (c *stubWinTextClient) BoundsForRange(r driver.TextRange) (driver.RectF, driver.TextRange, bool) {
	return driver.RectF{}, r, false
}
func (c *stubWinTextClient) IndexForPoint(_, _ float64) (int, bool) {
	return 0, false
}

type stubWinHandler struct {
	driver.WindowHandler
	events []driver.SurfaceEvent
}

func (h *stubWinHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	h.events = append(h.events, ev)
	return driver.OutcomeHandled
}

func saveIMMHooks(t *testing.T) {
	t.Helper()
	origGet := immGetContext
	origRel := immReleaseContext
	origNotify := immNotifyIME
	origAssoc := immAssociateContextEx
	origStr := immGetCompositionStr
	origClearDead := clearDeadKeyStateFn
	t.Cleanup(func() {
		immGetContext = origGet
		immReleaseContext = origRel
		immNotifyIME = origNotify
		immAssociateContextEx = origAssoc
		immGetCompositionStr = origStr
		clearDeadKeyStateFn = origClearDead
	})
}

// TestWIN06SetTextInputCancelsBeforeUpdatingState verifies Gate G-13 OS parity:
// blurring or switching text inputs calls CPS_CANCEL (never CPS_COMPLETE) BEFORE
// mutating s.input, cancels prev.Client marked text, and serializes re-entrant calls.
func TestWIN06SetTextInputCancelsBeforeUpdatingState(t *testing.T) {
	saveIMMHooks(t)

	clientA := &stubWinTextClient{marked: true, mark: driver.TextRange{Start: 0, End: 3}}
	clientB := &stubWinTextClient{}
	h := &stubWinHandler{}
	w := &window{h: h}
	s := &surface{w: w, hwnd: 0x1234, ime: true, imePlaced: true, input: driver.TextInputState{Active: true, Client: clientA}}

	var (
		notifyActions []uintptr
		inputInNotify []driver.TextInputState
		assocFlags    []uintptr
		activeHIMC    bool
	)
	immGetContext = func(hwnd uintptr) uintptr {
		if activeHIMC {
			t.Error("re-entrant ImmGetContext while HIMC still acquired")
		}
		activeHIMC = true
		return 0xBEEF
	}
	immReleaseContext = func(hwnd, himc uintptr) {
		activeHIMC = false
	}
	immAssociateContextEx = func(hwnd, himc, flags uintptr) {
		assocFlags = append(assocFlags, flags)
	}
	reenterOnCancel := true
	immNotifyIME = func(himc, action, index, value uintptr) {
		notifyActions = append(notifyActions, index)
		inputInNotify = append(inputInNotify, s.input)
		// Simulate re-entrant SetTextInput triggered once by a synchronous
		// cancel callback in subcase 1 (not in later subcases after reset).
		if reenterOnCancel && s.input.Client == clientA {
			reenterOnCancel = false
			s.SetTextInput(driver.TextInputState{Active: false})
		}
	}
	clearDeadKeyStateFn = func() {}

	// 1. Blur while clientA has an active composition: must CPS_CANCEL before s.input = t.
	s.SetTextInput(driver.TextInputState{Active: false})
	if reenterOnCancel {
		t.Fatal("expected re-entrant SetTextInput to fire during subcase 1 CPS_CANCEL")
	}
	if len(notifyActions) != 1 || notifyActions[0] != cpsCancel {
		t.Fatalf("blur notify actions = %v, want [%d (cpsCancel)]", notifyActions, cpsCancel)
	}
	if !inputInNotify[0].Active || inputInNotify[0].Client != clientA {
		t.Fatalf("s.input inside CPS_CANCEL = %+v, want active clientA before overwrite", inputInNotify[0])
	}
	if clientA.marked || clientA.unmarks != 1 {
		t.Fatalf("clientA not canceled on blur: marked=%v unmarks=%d", clientA.marked, clientA.unmarks)
	}
	if s.ime || s.input.Active || len(assocFlags) != 1 || assocFlags[0] != 0 {
		t.Fatalf("post-blur state: ime=%v active=%v assocFlags=%v", s.ime, s.input.Active, assocFlags)
	}

	// 2. Activate clientA, then toggle NoInputMethod on same client: must CPS_CANCEL, never CPS_COMPLETE.
	notifyActions = nil
	inputInNotify = nil
	assocFlags = nil
	s.ime = true
	s.input = driver.TextInputState{Active: true, Client: clientA}
	clientA.marked = true
	s.SetTextInput(driver.TextInputState{Active: true, Client: clientA, NoInputMethod: true})
	if len(notifyActions) != 1 || notifyActions[0] != cpsCancel {
		t.Fatalf("NoInputMethod notify actions = %v, want [cpsCancel]", notifyActions)
	}
	if inputInNotify[0].NoInputMethod {
		t.Fatal("s.input.NoInputMethod was already mutated before CPS_CANCEL")
	}
	if s.ime || !s.input.NoInputMethod || clientA.marked {
		t.Fatalf("post-NoInputMethod state: ime=%v noIME=%v marked=%v", s.ime, s.input.NoInputMethod, clientA.marked)
	}

	// 3. Subsequent caret update while NoInputMethod stays true must NOT re-cancel.
	notifyActions = nil
	s.SetTextInput(driver.TextInputState{Active: true, Client: clientA, NoInputMethod: true, Caret: driver.RectF{X: 10}})
	if len(notifyActions) != 0 {
		t.Fatalf("caret move in NoInputMethod field triggered notify: %v", notifyActions)
	}

	// 4. Switching clientA -> clientB cancels clientA before updating to clientB.
	s.ime = true
	s.input = driver.TextInputState{Active: true, Client: clientA}
	clientA.marked = true
	s.SetTextInput(driver.TextInputState{Active: true, Client: clientB})
	if len(notifyActions) != 1 || notifyActions[0] != cpsCancel {
		t.Fatalf("client switch notify actions = %v, want [cpsCancel]", notifyActions)
	}
	if s.input.Client != clientB || clientA.marked {
		t.Fatalf("post-switch state: client=%v clientA.marked=%v", s.input.Client, clientA.marked)
	}
}

// TestWIN06ImeCompositionReleasesHIMCBeforeDispatch verifies that wmImeComposition
// snapshots strings and releases HIMC BEFORE dispatching ReplaceText/SetMarkedText,
// preventing use-after-detach when ReplaceText re-entrantly calls SetTextInput.
func TestWIN06ImeCompositionReleasesHIMCBeforeDispatch(t *testing.T) {
	saveIMMHooks(t)

	himcHeld := false
	himcDetached := false
	h := &stubWinHandler{}
	w := &window{h: h}
	var s *surface

	client := &stubWinTextClient{}
	client.onReplace = func(text string) {
		if himcHeld {
			t.Fatal("HIMC still held during ReplaceText dispatch")
		}
		// Re-entrantly blur/detach IME during commit.
		s.SetTextInput(driver.TextInputState{Active: false})
	}
	s = &surface{
		w:     w,
		hwnd:  0x5678,
		ime:   true,
		input: driver.TextInputState{Active: true, Client: client},
	}

	resultU16 := utf16.Encode([]rune("漢"))
	compU16 := utf16.Encode([]rune("字"))
	immGetContext = func(hwnd uintptr) uintptr {
		if himcDetached {
			return 0
		}
		himcHeld = true
		return 0xCAFE
	}
	immReleaseContext = func(hwnd, himc uintptr) {
		himcHeld = false
	}
	immNotifyIME = func(himc, action, index, value uintptr) {}
	immAssociateContextEx = func(hwnd, himc, flags uintptr) {
		if flags == 0 {
			himcDetached = true
		}
	}
	immGetCompositionStr = func(himc, which uintptr, buf unsafe.Pointer, size uintptr) uintptr {
		if !himcHeld || himcDetached {
			t.Fatal("ImmGetCompositionStringW called after HIMC release or detach")
		}
		var src []uint16
		switch which {
		case gcsResultStr:
			src = resultU16
		case gcsCompStr:
			src = compU16
		case gcsCursorPos:
			return 1
		default:
			return 0
		}
		if buf == nil {
			return uintptr(len(src) * 2)
		}
		dst := unsafe.Slice((*uint16)(buf), int(size)/2)
		n := copy(dst, src)
		return uintptr(n * 2)
	}

	s.handleImeComposition(s.hwnd, gcsResultStr|gcsCompStr)
	if himcHeld {
		t.Fatal("HIMC leaked after handleImeComposition")
	}
	if len(client.replaced) != 1 || client.replaced[0] != "漢" {
		t.Fatalf("replaced = %v, want [漢]", client.replaced)
	}
	// Because ReplaceText blurred the input, the trailing comp string must not
	// be dispatched into the deactivated input.
	if len(client.markeds) != 0 {
		t.Fatalf("stale composition dispatched after blur: %v", client.markeds)
	}
}

// TestWIN06ImeStringAndTargetClauseBounds verifies odd-byte length safety and
// shrinking-buffer clamping in imeString and imeTargetClause.
func TestWIN06ImeStringAndTargetClauseBounds(t *testing.T) {
	saveIMMHooks(t)

	// Odd length 1 must return "" without panicking on &buf[0].
	immGetCompositionStr = func(himc, which uintptr, buf unsafe.Pointer, size uintptr) uintptr {
		if buf == nil {
			return 1
		}
		t.Fatal("second ImmGetCompositionStringW call must not run for nBytes < 2")
		return 0
	}
	if got := imeString(0x1, gcsCompStr); got != "" {
		t.Fatalf("imeString(n=1) = %q, want empty", got)
	}

	// Odd length 5 must allocate 2 uint16s, request 4 bytes, and clamp to gotBytes=2 ("A", no trailing NUL).
	var reqSize uintptr
	immGetCompositionStr = func(himc, which uintptr, buf unsafe.Pointer, size uintptr) uintptr {
		if buf == nil {
			return 5
		}
		reqSize = size
		dst := unsafe.Slice((*uint16)(buf), int(size)/2)
		dst[0] = 'A'
		dst[1] = 0 // must not leak into returned string when gotBytes == 2
		return 2
	}
	if got := imeString(0x1, gcsCompStr); got != "A" {
		t.Fatalf("imeString(n=5, got=2) = %q, want %q", got, "A")
	}
	if reqSize != 4 {
		t.Fatalf("second ImmGetCompositionStringW size = %d, want 4", reqSize)
	}

	// Negative error code (IMM_ERROR_GENERAL = -2) in low 32 bits must return "".
	immGetCompositionStr = func(himc, which uintptr, buf unsafe.Pointer, size uintptr) uintptr {
		return uintptr(^uint32(1)) // 0xFFFFFFFE == int32(-2)
	}
	if got := imeString(0x1, gcsCompStr); got != "" {
		t.Fatalf("imeString(IMM_ERROR) = %q, want empty", got)
	}

	// imeTargetClause must clamp got against len(attrs) and len(units).
	immGetCompositionStr = func(himc, which uintptr, buf unsafe.Pointer, size uintptr) uintptr {
		if buf == nil {
			return 2
		}
		dst := unsafe.Slice((*byte)(buf), int(size))
		dst[0] = attrTargetConverted
		dst[1] = attrTargetConverted
		return 100 // oversized return must clamp safely
	}
	start, end := imeTargetClause(0x1, utf16.Encode([]rune("ab")))
	if start != 0 || end != 2 {
		t.Fatalf("imeTargetClause = (%d, %d), want (0, 2)", start, end)
	}
}

// TestWIN06DeadKeyPreeditCancelAndModifierPreservation verifies that dead-key
// preedit survives modifier keys (Shift+A -> À) while canceling on navigation
// keys, handled WM_CHAR, and focus loss.
func TestWIN06DeadKeyPreeditCancelAndModifierPreservation(t *testing.T) {
	saveIMMHooks(t)

	clearCalls := 0
	clearDeadKeyStateFn = func() { clearCalls++ }

	// Modifiers and printable keys must NOT cancel dead-key preedit.
	for _, vk := range []uintptr{vkShift, vkControl, vkMenu, vkLWin, vkRWin, 0xA0, 0xA1, 0x14, 'A', '0', 0x20} {
		if isDeadKeyCancelVK(vk) {
			t.Fatalf("isDeadKeyCancelVK(%#x) = true, want false", vk)
		}
	}
	// Navigation / Escape / Delete / Tab / function keys MUST cancel dead-key preedit.
	for _, vk := range []uintptr{0x09, 0x1B, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E, 0x70, 0x87} {
		if !isDeadKeyCancelVK(vk) {
			t.Fatalf("isDeadKeyCancelVK(%#x) = false, want true", vk)
		}
	}

	// Handled WM_CHAR while s.deadKey == true must clear dead-key state and preedit.
	client := &stubWinTextClient{marked: true, mark: driver.TextRange{Start: 0, End: 1}}
	h := &stubWinHandler{}
	s := &surface{
		w:          &window{h: h},
		deadKey:    true,
		keyHandled: true,
		input:      driver.TextInputState{Active: true, Client: client},
	}
	s.message(0, wmChar, 0x08, 0)
	if s.deadKey || client.marked || clearCalls != 1 {
		t.Fatalf("after handled WM_CHAR: deadKey=%v marked=%v clearCalls=%d", s.deadKey, client.marked, clearCalls)
	}
}
