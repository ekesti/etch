package focus

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

const defaultTypeaheadReset = 500 * time.Millisecond

// Typeahead implements WAI-ARIA buffered prefix and repeated-character matching
// for menus, listboxes, tabs, select triggers, and trees.
type Typeahead struct {
	ResetDelay time.Duration
	buf        string
	lastAt     time.Duration
	hasLast    bool
	seq        uint64
}

// Clear resets any accumulated typeahead buffer.
func (t *Typeahead) Clear() {
	if t == nil {
		return
	}
	t.buf = ""
	t.hasLast = false
}

// MatchKey extracts a printable character from ev (ignoring Space if needed by
// callers that bind Space to activation, or Ctrl/Alt/Super shortcuts) and finds
// the next matching enabled index in [0, count).
func (t *Typeahead) MatchKey(
	ev *ui.InputEvent,
	count, start int,
	label func(i int) string,
	disabled func(i int) bool,
) (int, bool) {
	if t == nil || ev == nil {
		return -1, false
	}
	if ev.Mods&(input.ModCtrl|input.ModAlt|input.ModSuper) != 0 {
		return -1, false
	}
	ch := printableKeyText(ev)
	if ch == "" {
		return -1, false
	}
	return t.MatchText(ch, ev.Timestamp, count, start, label, disabled)
}

// MatchText appends s (resetting if ResetDelay has elapsed since lastAt) and
// returns the next matching enabled item index wrapping from start.
func (t *Typeahead) MatchText(
	s string,
	now time.Duration,
	count, start int,
	label func(i int) string,
	disabled func(i int) bool,
) (int, bool) {
	if t == nil || s == "" || count <= 0 || label == nil {
		return -1, false
	}
	delay := t.ResetDelay
	if delay <= 0 {
		delay = defaultTypeaheadReset
	}
	if !t.hasLast || now == 0 || now < t.lastAt || now-t.lastAt > delay {
		t.buf = ""
	}
	t.lastAt = now
	t.hasLast = true
	t.buf += strings.ToLower(s)
	t.seq++

	if idx, ok := findPrefixMatch(t.buf, count, start, false, label, disabled); ok {
		return idx, true
	}
	// If repeated-same-rune (e.g. "bbb"), cycle enabled items starting with 'b'
	// after the current index.
	if r, ok := singleRepeatedRune(t.buf); ok {
		return findPrefixMatch(string(r), count, start, true, label, disabled)
	}
	return -1, false
}

func findPrefixMatch(
	prefix string,
	count, start int,
	advanceOne bool,
	label func(i int) string,
	disabled func(i int) bool,
) (int, bool) {
	if prefix == "" || count <= 0 {
		return -1, false
	}
	base := start
	if base < 0 || base >= count {
		base = 0
	}
	if advanceOne {
		base = (base + 1) % count
	}
	for off := 0; off < count; off++ {
		idx := (base + off) % count
		if disabled != nil && disabled(idx) {
			continue
		}
		lbl := strings.ToLower(strings.TrimSpace(label(idx)))
		if strings.HasPrefix(lbl, prefix) {
			return idx, true
		}
	}
	return -1, false
}

func singleRepeatedRune(s string) (rune, bool) {
	first, size := utf8.DecodeRuneInString(s)
	if first == utf8.RuneError || size == len(s) {
		return 0, false
	}
	for _, r := range s[size:] {
		if r != first {
			return 0, false
		}
	}
	return first, true
}

func printableKeyText(ev *ui.InputEvent) string {
	if ev.Text != "" {
		r, _ := utf8.DecodeRuneInString(ev.Text)
		if r != utf8.RuneError && !unicode.IsControl(r) && !unicode.IsSpace(r) {
			return ev.Text
		}
		return ""
	}
	k := ev.Key
	if k >= input.KeyA && k <= input.KeyZ {
		return string(rune('a' + (k - input.KeyA)))
	}
	// Do not guess unshifted digits/punctuation when Shift is held and ev.Text
	// is empty (e.g. Shift+1 produces "!" via TextInput, not "1").
	if ev.Mods&input.ModShift != 0 {
		return ""
	}
	if k >= input.Key0 && k <= input.Key9 {
		return string(rune('0' + (k - input.Key0)))
	}
	switch k {
	case input.KeyMinus:
		return "-"
	case input.KeyEqual:
		return "="
	case input.KeyComma:
		return ","
	case input.KeyPeriod:
		return "."
	case input.KeySlash:
		return "/"
	case input.KeySemicolon:
		return ";"
	case input.KeyQuote:
		return "'"
	case input.KeyBracketLeft:
		return "["
	case input.KeyBracketRight:
		return "]"
	case input.KeyBackslash:
		return `\`
	case input.KeyBackquote:
		return "`"
	}
	return ""
}
