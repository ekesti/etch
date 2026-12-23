//go:build darwin && !ios

package darwin

import (
	"strings"
	"unicode/utf16"

	"ekesti.dev/etch/internal/os/driver"
)

// Input methods see the text around the caret of the focused text input
// as their document: the content's TextInputState.Text, with the marked
// text, the composition, in place of the selection while there is one.
// NSTextInputClient counts in UTF-16 units of that document; the content
// gets rune offsets in TextInputState.Text.

const maxNSRangeOffset = uint(1 << 31)

// clampNSRange converts an AppKit NSRange into clamped non-negative [start, end)
// offsets without uint addition overflow. Returns ok=false for nsNotFound.
func clampNSRange(r nsRange) (start, end int, ok bool) {
	if r.Location == nsNotFound {
		return 0, 0, false
	}
	lo := min(r.Location, maxNSRangeOffset)
	rem := maxNSRangeOffset - lo
	hi := lo + min(r.Length, rem)
	return int(lo), int(hi), true
}

// clampMarkedSelection converts an AppKit selectedRange relative to marked text
// into UTF-16 offsets within [0, UTF16Len(text)]. When Location == nsNotFound,
// it collapses to the end of text.
func clampMarkedSelection(text string, selected nsRange) (uStart, uEnd int) {
	n := driver.UTF16Len(text)
	lo, hi, ok := clampNSRange(selected)
	if !ok {
		return n, n
	}
	lo = min(lo, n)
	hi = min(max(hi, lo), n)
	return lo, hi
}

// document returns the text input methods see, and where the selection,
// or the marked text, starts and ends in it, in runes.
func (s *surface) document() (doc []rune, start, end int) {
	in := s.textInput()
	text := []rune(in.Text)
	start = max(0, min(in.Start, len(text)))
	end = max(start, min(in.End, len(text)))
	if s.marked == "" {
		return text, start, end
	}
	m := []rune(s.marked)
	doc = make([]rune, 0, len(text)-(end-start)+len(m))
	doc = append(append(append(doc, text[:start]...), m...), text[end:]...)
	return doc, start, start + len(m)
}

// units returns how many UTF-16 units runes take.
func units(runes []rune) int {
	n := 0
	for _, r := range runes {
		n += utf16.RuneLen(r)
	}
	return n
}

// runeAt returns the rune of runes that UTF-16 unit u starts, or the end.
func runeAt(runes []rune, u int) int {
	for i, r := range runes {
		if u <= 0 {
			return i
		}
		u -= utf16.RuneLen(r)
	}
	return len(runes)
}

func (s *surface) markedRange() nsRange {
	if c := s.textInput().Client; c != nil {
		if r, ok := c.MarkedRange(); ok {
			return nsRange{Location: uint(r.Start), Length: uint(max(0, r.End-r.Start))}
		}
		return nsRange{Location: nsNotFound}
	}
	if s.marked == "" {
		return nsRange{Location: nsNotFound}
	}
	doc, start, end := s.document()
	return nsRange{Location: uint(units(doc[:start])), Length: uint(units(doc[start:end]))}
}

// textInput returns the active text input state, falling back to the last
// active state kept across windowDidResignKey: while this view remains first
// responder (e.g. while the macOS Character Viewer panel is open).
func (s *surface) textInput() driver.TextInputState {
	if s.input.Active {
		return s.input
	}
	return s.blurred
}

func (s *surface) selectedRange() nsRange {
	in := s.textInput()
	if !in.Active {
		return nsRange{Location: nsNotFound}
	}
	if c := in.Client; c != nil {
		r := c.Selection().Range
		return nsRange{Location: uint(r.Start), Length: uint(max(0, r.End-r.Start))}
	}
	doc, start, end := s.document()
	if s.marked != "" {
		return nsRange{Location: uint(units(doc[:start])) + s.markedSel.Location, Length: s.markedSel.Length}
	}
	return nsRange{Location: uint(units(doc[:start])), Length: uint(units(doc[start:end]))}
}

// textRange converts a range of the document, in UTF-16 units, into runes
// of TextInputState.Text: a range in the marked text stands for the
// selection it replaces.
func (s *surface) textRange(r nsRange) (from, to int) {
	in := s.textInput()
	doc, start, end := s.document()
	rStart, rEnd, ok := clampNSRange(r)
	if !ok {
		return start, end
	}
	lo := runeAt(doc, rStart)
	hi := runeAt(doc, rEnd)
	if s.marked == "" {
		return lo, hi
	}
	n := len([]rune(in.Text))
	sel := max(0, min(in.End, n)) - max(0, min(in.Start, n))
	conv := func(i int, after bool) int {
		switch {
		case i <= start:
			return i
		case i < end: // in the marked text
			if after {
				return start + max(sel, 0)
			}
			return start
		}
		return i - (end - start) + max(sel, 0)
	}
	return conv(lo, false), conv(hi, true)
}

func (s *surface) substring(r nsRange, actual *nsRange) id {
	rStart, rEnd, ok := clampNSRange(r)
	if !ok {
		if actual != nil {
			*actual = nsRange{Location: nsNotFound}
		}
		return 0
	}
	if c := s.textInput().Client; c != nil {
		text, rangeUsed := c.TextForRange(driver.TextRange{Start: rStart, End: rEnd})
		if actual != nil {
			*actual = nsRange{Location: uint(max(0, rangeUsed.Start)), Length: uint(max(0, rangeUsed.End-rangeUsed.Start))}
		}
		return autorelease(send(send(class("NSAttributedString"), "alloc"), "initWithString:", uintptr(nsString(text))))
	}
	doc, _, _ := s.document()
	u := utf16.Encode(doc)
	lo := min(rStart, len(u))
	hi := min(rEnd, len(u))
	if actual != nil {
		*actual = nsRange{Location: uint(lo), Length: uint(hi - lo)}
	}
	str := send(send(class("NSAttributedString"), "alloc"), "initWithString:", uintptr(nsString(string(utf16.Decode(u[lo:hi])))))
	return autorelease(str)
}

func (s *surface) setMarkedText(text string, selected, replacement nsRange) {
	uStart, uEnd := clampMarkedSelection(text, selected)
	if c := s.textInput().Client; c != nil {
		c.SetMarkedText(clientRange(replacement), text, driver.TextRange{Start: uStart, End: uEnd})
		return
	}
	selStart := runesBefore(text, uStart)
	selEnd := runesBefore(text, uEnd)
	ev := driver.SurfaceEvent{
		Kind:                driver.TextComposition,
		Text:                text,
		Caret:               selStart,
		CompositionSelStart: selStart,
		CompositionSelEnd:   selEnd,
	}
	if replacement.Location != nsNotFound {
		ev.Replace = true
		ev.From, ev.To = s.textRange(replacement)
	}
	s.marked, s.markedSel = text, nsRange{Location: uint(uStart), Length: uint(uEnd - uStart)}
	if !s.send(ev).Consumed() && text != "" {
		// The content left it, as a terminal does the dead key of a key
		// it sent as Alt (Option as Alt): given up, rather than composed
		// with the next key.
		if s.keyDown {
			s.refused = true
		} else {
			s.discardComposition()
		}
	}
}

// discardComposition has the input method give up its composition.
func (s *surface) discardComposition() {
	s.marked = ""
	send(send(s.view, "inputContext"), "discardMarkedText")
}

func (s *surface) insertText(text string, replacement nsRange) {
	if c := s.textInput().Client; c != nil {
		c.ReplaceText(clientRange(replacement), text)
		return
	}
	ev := driver.SurfaceEvent{Kind: driver.TextInput, Text: text}
	if replacement.Location != nsNotFound {
		ev.Replace = true
		ev.From, ev.To = s.textRange(replacement)
	}
	if s.marked != "" {
		s.marked = ""
		s.send(driver.SurfaceEvent{Kind: driver.TextComposition})
	}
	if text != "" || ev.Replace {
		s.send(ev)
	}
}

func clientRange(r nsRange) *driver.TextRange {
	lo, hi, ok := clampNSRange(r)
	if !ok {
		return nil
	}
	v := driver.TextRange{Start: lo, End: hi}
	return &v
}

func (s *surface) hasMarkedText() bool {
	if c := s.textInput().Client; c != nil {
		_, ok := c.MarkedRange()
		return ok
	}
	return s.marked != ""
}

func (s *surface) unmarkText() {
	if c := s.textInput().Client; c != nil {
		c.UnmarkText()
		return
	}
	if s.marked != "" {
		s.marked = ""
		s.send(driver.SurfaceEvent{Kind: driver.TextComposition})
	}
}

// interpretKeys has the input method interpret a key the surface's view
// got; it answers with the view's NSTextInputClient methods. The GUI tests
// stand in for an input method here (TestKeyComposing).
var interpretKeys = func(view, ev id) {
	send(view, "interpretKeyEvents:", uintptr(nsArray(ev)))
}

// typedChars returns the text of a key's characters, without the control
// characters of Return, Tab, Escape and Delete, nor the private-use ones
// AppKit gives the arrows and function keys (NSUpArrowFunctionKey…),
// which come as keys.
func typedChars(chars string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7F || r >= 0xF700 && r <= 0xF8FF {
			return -1
		}
		return r
	}, chars)
}

// ShowDefinition shows what text means beside it, as Look Up does: text
// drawn in font over where the content drew it, its baseline's start at
// (x, y) in the view, which is flipped.
func (s *surface) ShowDefinition(text string, x, y float64, font driver.DefinitionFont) bool {
	if text == "" || s.w.closed {
		return false
	}
	withPool(func() {
		size := font.Size
		if size <= 0 {
			size = 14
		}
		attrs := send(class("NSMutableDictionary"), "dictionary")
		if f := nsFont(font.Family, size, font.Weight, font.Italic); f != 0 {
			send(attrs, "setObject:forKey:", uintptr(f), uintptr(nsString("NSFont")))
		}
		str := autorelease(send(send(class("NSAttributedString"), "alloc"), "initWithString:attributes:", uintptr(nsString(text)), uintptr(attrs)))
		msgInitIDPoint(s.view, sel("showDefinitionForAttributedString:atPoint:"), str, NSPoint{X: x, Y: y})
	})
	return true
}

// forceClickLooksUp reports whether a force click looks up what it is on,
// as the trackpad's settings have it: so unless the user turned it off.
func forceClickLooksUp() bool {
	on := true
	withPool(func() {
		defaults := send(class("NSUserDefaults"), "standardUserDefaults")
		key := nsString("com.apple.trackpad.forceClick")
		if send(defaults, "objectForKey:", uintptr(key)) != 0 {
			on = sendBool(defaults, "boolForKey:", uintptr(key))
		}
	})
	return on
}
