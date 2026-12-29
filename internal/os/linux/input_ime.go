//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"strings"
	"unicode/utf8"

	wlime "ekesti.dev/wlx/ime"
	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/zwp"

	"ekesti.dev/etch/internal/os/driver"
)

// imeSyncCache tracks the last zwp_text_input_v3 state committed to the
// compositor so repeated SetTextInput calls with unchanged text/caret/purpose
// skip rune scanning, clamping, and redundant Wayland wire commits/flushes.
type imeSyncCache struct {
	valid  bool
	win    *window
	gen    uint64
	state  wlime.State
	raw    driver.TextInputState
	hasRaw bool
}

func (c *imeSyncCache) invalidate() {
	c.valid = false
	c.win = nil
	c.gen = 0
	c.state = wlime.State{}
	c.raw = driver.TextInputState{}
	c.hasRaw = false
}

func (c *imeSyncCache) matchesRaw(w *window, t driver.TextInputState) bool {
	if !c.valid || !c.hasRaw || c.win != w || c.gen != w.textInputGen || !c.state.Enabled {
		return false
	}
	return t.Text == c.raw.Text &&
		t.Start == c.raw.Start &&
		t.End == c.raw.End &&
		t.Purpose == c.raw.Purpose &&
		t.Caret == c.raw.Caret
}

func (c *imeSyncCache) matchesState(w *window, st wlime.State) bool {
	if !c.valid || c.win != w || c.gen != w.textInputGen {
		return false
	}
	prev := c.state
	return prev.Enabled == st.Enabled &&
		prev.HasSurrounding == st.HasSurrounding &&
		prev.Surrounding == st.Surrounding &&
		prev.CursorByte == st.CursorByte &&
		prev.AnchorByte == st.AnchorByte &&
		prev.ContentHint == st.ContentHint &&
		prev.ContentPurpose == st.ContentPurpose &&
		prev.CursorX == st.CursorX &&
		prev.CursorY == st.CursorY &&
		prev.CursorW == st.CursorW &&
		prev.CursorH == st.CursorH
}

func (c *imeSyncCache) record(w *window, st wlime.State, t driver.TextInputState) {
	c.valid = true
	c.win = w
	c.gen = w.textInputGen
	c.state = st
	if st.Enabled && t.Client == nil {
		c.raw = t
		c.hasRaw = true
	} else {
		c.raw = driver.TextInputState{}
		c.hasRaw = false
	}
}

func clampByteOffset(s string, off int32) int {
	if off < 0 || int(off) >= len(s) {
		return len(s)
	}
	return int(off)
}

func runeOffsetToByte(s string, runes int) int {
	if runes <= 0 {
		return 0
	}
	i := 0
	for off := range s {
		if i == runes {
			return off
		}
		i++
	}
	return len(s)
}

func surroundingForTextInput(t driver.TextInputState) (text string, cursorByte, anchorByte int, ok bool) {
	if t.Client != nil {
		ctx := driver.ClientTextContext(t.Client)
		text = ctx.Text
		cursorByte = driver.UTF16ByteOffset(text, ctx.Caret)
		anchor := ctx.Start
		if ctx.Caret == ctx.Start {
			anchor = ctx.End
		}
		anchorByte = driver.UTF16ByteOffset(text, anchor)
	} else {
		text = t.Text
		anchorByte = runeOffsetToByte(text, t.Start)
		cursorByte = runeOffsetToByte(text, t.End)
	}
	return wlime.ClampSurroundingText(text, cursorByte, anchorByte)
}

func deleteRuneCounts(text string, cur int, beforeBytes, afterBytes uint32) (delBefore, delAfter int) {
	cur = min(max(cur, 0), len(text))
	start := max(cur-int(beforeBytes), 0)
	for start < cur && !utf8.RuneStart(text[start]) {
		start++
	}
	end := min(cur+int(afterBytes), len(text))
	for end > cur && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return utf8.RuneCountInString(text[start:cur]), utf8.RuneCountInString(text[cur:end])
}

func applyDeleteSurrounding(w *window, beforeBytes, afterBytes uint32) {
	if beforeBytes == 0 && afterBytes == 0 {
		return
	}
	t := w.textInputState
	if t.Client != nil {
		ctx := driver.ClientTextContext(t.Client)
		delBefore, delAfter := deleteRuneCounts(ctx.Text, driver.UTF16ByteOffset(ctx.Text, ctx.Caret), beforeBytes, afterBytes)
		if delBefore > 0 || delAfter > 0 {
			r := driver.ClientDeleteRange(t.Client, -delBefore, delBefore+delAfter)
			t.Client.ReplaceText(&r, "")
		}
		return
	}
	delBefore, delAfter := deleteRuneCounts(t.Text, runeOffsetToByte(t.Text, t.End), beforeBytes, afterBytes)
	if delBefore > 0 || delAfter > 0 {
		w.send(driver.SurfaceEvent{
			Kind:      driver.TextInput,
			Replace:   true,
			From:      max(t.End-delBefore, 0),
			To:        t.End + delAfter,
			Timestamp: driver.MonotonicNow(),
		})
	}
}

func (b *Backend) clearIMEComposition(w *window, canceled, discardClient bool) {
	if !b.imeComposing || w == nil {
		b.imeComposing = false
		b.imeComposingClient = nil
		b.imeComposingGen = 0
		return
	}
	prevClient := b.imeComposingClient
	b.imeComposing = false
	b.imeComposingClient = nil
	b.imeComposingGen = 0
	c := w.textInputState.Client
	if c == nil {
		c = prevClient
	}
	if c != nil {
		if canceled || discardClient {
			w.clientComposition.Cancel(c)
		} else {
			w.clientComposition.End(c)
		}
		return
	}
	w.send(driver.SurfaceEvent{
		Kind:      driver.TextComposition,
		Canceled:  canceled,
		Timestamp: driver.MonotonicNow(),
	})
}

func (b *Backend) retireStaleIMEClient(w *window) {
	if !b.imeComposing {
		return
	}
	if b.imeComposingClient != nil {
		w.clientComposition.Cancel(b.imeComposingClient)
	}
	b.imeComposing = false
	b.imeComposingClient = nil
	b.imeComposingGen = 0
}

func (b *Backend) onTextInputEnter(surf core.Surface) {
	w := b.windows[surf.ID()]
	if b.textInputFocus != w {
		b.clearIMEComposition(b.textInputFocus, true, true)
	}
	b.imeSync.invalidate()
	b.textInputFocus = w
	b.imeComposing = false
	b.imeComposingClient = nil
	b.imeComposingGen = 0
	if w != nil {
		w.hasLastIMESurr = false
		if w.textInputState.Active && !w.textInputState.NoInputMethod {
			b.syncTextInput(w, true)
		}
	}
}

func (b *Backend) onTextInputLeave(_ core.Surface) {
	b.clearIMEComposition(b.textInputFocus, true, true)
	b.imeSync.invalidate()
	b.textInputFocus = nil
}

func (b *Backend) onTextInputSyncError(_ error) {
	b.imeSync.invalidate()
	if b.textInputFocus != nil {
		b.textInputFocus.hasLastIMESurr = false
	}
}

func (b *Backend) onTextInputDone(ev wlime.Event) {
	w := b.textInputFocus
	if !b.canDeliverInput(w) || !w.textInputState.Active || w.textInputState.NoInputMethod {
		if b.imeComposing && w != nil {
			b.clearIMEComposition(w, true, true)
		}
		return
	}
	if b.imeComposing && (b.imeComposingClient != w.textInputState.Client || b.imeComposingGen != w.textInputGen) {
		b.retireStaleIMEClient(w)
	}
	b.xkb.ResetCompose()
	b.imeInDone = true
	defer func() { b.imeInDone = false }()

	// zwp_text_input_v3 order:
	//  1. Remove/end existing preedit (physically deleting marked text before
	//     delete_surrounding_text or empty commits so preedit characters are
	//     never deleted as surrounding text or left stranded in the document).
	//  2. Apply delete_surrounding_text against the clean document.
	//  3. Insert commit_string.
	//  4. Install the new preedit_string.
	hasNewPreedit := ev.HasPreedit && ev.Preedit != ""
	hasNewCommit := ev.HasCommit && ev.Commit != ""
	if b.imeComposing && hasNewCommit && !ev.HasDelete && w.textInputState.Client != nil {
		// Replace the active marked preedit atomically in a single ReplaceText
		// call (matching macOS NSTextInputClient.insertText:replacementRange:
		// and Windows WM_IME_COMPOSITION GCS_RESULTSTR) instead of calling
		// UnmarkText() to commit raw preedit as typed text before ReplaceText.
		c := w.textInputState.Client
		b.imeComposing = false
		b.imeComposingClient = nil
		b.imeComposingGen = 0
		w.clientComposition.Reset()
		c.ReplaceText(nil, ev.Commit)
		if _, stillMarked := c.MarkedRange(); stillMarked {
			w.clientComposition.Cancel(c)
		}
		hasNewCommit = false
	} else if b.imeComposing && (ev.HasDelete || hasNewCommit || !hasNewPreedit) {
		canceled := !hasNewCommit && !ev.HasDelete && !hasNewPreedit
		discardClient := ev.HasDelete || !hasNewCommit
		b.clearIMEComposition(w, canceled, discardClient)
	}
	if ev.HasDelete {
		w.clientComposition.Reset()
		if w.textInputState.Purpose != driver.TextPurposePassword {
			applyDeleteSurrounding(w, ev.DeleteBefore, ev.DeleteAfter)
		}
	}
	if hasNewCommit {
		w.commitText(ev.Commit)
	}
	if !hasNewPreedit {
		return
	}

	b.imeComposing = true
	b.imeComposingClient = w.textInputState.Client
	b.imeComposingGen = w.textInputGen
	begByte := clampByteOffset(ev.Preedit, ev.PreeditBeg)
	endByte := clampByteOffset(ev.Preedit, ev.PreeditEnd)
	if endByte < begByte {
		begByte, endByte = endByte, begByte
	}
	if c := w.textInputState.Client; c != nil {
		w.clientComposition.Reset()
		sel := driver.TextRange{
			Start: driver.UTF16Len(ev.Preedit[:begByte]),
			End:   driver.UTF16Len(ev.Preedit[:endByte]),
		}
		c.SetMarkedText(nil, ev.Preedit, sel)
		return
	}
	beg := utf8.RuneCountInString(ev.Preedit[:begByte])
	end := utf8.RuneCountInString(ev.Preedit[:endByte])
	w.send(driver.SurfaceEvent{
		Kind:                driver.TextComposition,
		Text:                ev.Preedit,
		Caret:               beg,
		CompositionSelStart: beg,
		CompositionSelEnd:   end,
		Timestamp:           driver.MonotonicNow(),
	})
}

func textInputContentType(p driver.TextInputPurpose) (hint, purpose uint32) {
	switch p {
	case driver.TextPurposePassword:
		return zwp.TextInputV3ContentHintHiddenText | zwp.TextInputV3ContentHintSensitiveData, zwp.TextInputV3ContentPurposePassword
	case driver.TextPurposeEmail:
		return zwp.TextInputV3ContentHintNone, zwp.TextInputV3ContentPurposeEmail
	case driver.TextPurposeURL:
		return zwp.TextInputV3ContentHintNone, zwp.TextInputV3ContentPurposeUrl
	case driver.TextPurposeNumber:
		return zwp.TextInputV3ContentHintNone, zwp.TextInputV3ContentPurposeNumber
	case driver.TextPurposeMultiline:
		return zwp.TextInputV3ContentHintMultiline, zwp.TextInputV3ContentPurposeNormal
	default:
		return zwp.TextInputV3ContentHintNone, zwp.TextInputV3ContentPurposeNormal
	}
}

func (b *Backend) populateSurrounding(st *wlime.State, w *window, t driver.TextInputState) (nextSurr string, nextCur, nextAnc int, hasNext bool) {
	if t.Purpose == driver.TextPurposePassword {
		return "", 0, 0, false
	}
	text, cur, anc, ok := surroundingForTextInput(t)
	// Wayland wire strings are NUL-terminated; omit unrepresentable text so
	// wlx/ime clears stale surrounding context cleanly instead of failing marshalling.
	if !ok || strings.IndexByte(text, 0) >= 0 {
		return "", 0, 0, false
	}
	st.HasSurrounding = true
	st.Surrounding = text
	st.CursorByte = cur
	st.AnchorByte = anc
	changed := !w.hasLastIMESurr || text != w.lastIMESurr || cur != w.lastIMECur || anc != w.lastIMEAnc
	if changed && !b.imeInDone {
		st.ChangeCause = zwp.TextInputV3ChangeCauseOther
	}
	return text, cur, anc, true
}

func (b *Backend) syncTextInput(w *window, reset bool) {
	t := w.textInputState
	if b.imeComposing && (!t.Active || t.NoInputMethod || reset || b.imeComposingClient != t.Client || b.imeComposingGen != w.textInputGen) {
		b.retireStaleIMEClient(w)
	}
	if !t.Active || t.NoInputMethod {
		w.hasLastIMESurr = false
		st := wlime.State{Enabled: false}
		if !reset && b.imeSync.matchesState(w, st) {
			return
		}
		if b.ime == nil {
			return
		}
		if err := b.ime.SyncErr(st); err != nil {
			b.imeSync.invalidate()
			return
		}
		if b.imeInDone {
			// wlx/ime defers SyncErr while inside Done; avoid caching an uncommitted state.
			b.imeSync.invalidate()
			return
		}
		b.imeSync.record(w, st, t)
		return
	}
	if !reset && t.Client == nil && b.imeSync.matchesRaw(w, t) {
		return
	}
	hint, purpose := textInputContentType(t.Purpose)
	st := wlime.State{
		Enabled:        true,
		Reset:          reset,
		ContentHint:    hint,
		ContentPurpose: purpose,
		CursorX:        int32(t.Caret.X),
		CursorY:        int32(t.Caret.Y),
		CursorW:        int32(t.Caret.W),
		CursorH:        int32(t.Caret.H),
	}
	nextSurr, nextCur, nextAnc, hasNext := b.populateSurrounding(&st, w, t)
	if !reset && b.imeSync.matchesState(w, st) {
		return
	}
	if b.ime == nil {
		return
	}
	if err := b.ime.SyncErr(st); err != nil {
		b.imeSync.invalidate()
		w.hasLastIMESurr = false
		return
	}
	w.lastIMESurr, w.lastIMECur, w.lastIMEAnc, w.hasLastIMESurr = nextSurr, nextCur, nextAnc, hasNext
	if b.imeInDone {
		// wlx/ime defers SyncErr inside Done (and may hold it on serial mismatch
		// or fail on deferred flush); skip caching so subsequent updates are not suppressed.
		b.imeSync.invalidate()
		return
	}
	b.imeSync.record(w, st, t)
}
