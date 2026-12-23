package input

import (
	"ekesti.dev/etch/gfx/geom"
	"unicode/utf16"
)

// TextRange is a half-open range in UTF-16 code units of a text client's
// document. Native input protocols use these units, independently of UTF-8
// storage or the client's choice of buffer.
type TextRange struct{ Start, End int }

// TextSelection is the primary selection exposed to input methods. A client
// may own additional selections. Reversed puts the caret at Range.Start.
type TextSelection struct {
	Range    TextRange
	Reversed bool
}

func (s TextSelection) Caret() int {
	if s.Reversed {
		return s.Range.Start
	}
	return s.Range.End
}

// TextInputClient supplies a focused custom element's text to native input
// methods. All calls are synchronous on the main thread. Ranges are absolute
// UTF-16 document offsets, including marked text. Nil replacement ranges mean
// the marked range, if present, otherwise the selection.
//
// Compatibility: this core method set is frozen for 1.x; any future platform
// IME capabilities (such as reconversion or clause attributes) will be queried
// via optional side-interfaces rather than added to TextInputClient.
type TextInputClient interface {
	TextForRange(TextRange) (string, TextRange)
	Selection() TextSelection
	MarkedRange() (TextRange, bool)
	ReplaceText(*TextRange, string)
	SetMarkedText(*TextRange, string, TextRange)
	UnmarkText()
	BoundsForRange(TextRange) (geom.RectF, TextRange, bool)
	IndexForPoint(x, y float64) (int, bool)
}


// UTF16Len counts native text offsets without allocating an encoded string.
func UTF16Len(s string) (n int) {
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return
}

// RunesInUTF16 returns how many runes of s the first units UTF-16 units hold,
// rounding down when units falls inside a surrogate pair.
func RunesInUTF16(s string, units int) int {
	n := 0
	for _, r := range s {
		u := max(utf16.RuneLen(r), 1)
		if units < u {
			break
		}
		units -= u
		n++
	}
	return n
}

// UTF16ByteOffset rounds an offset inside a surrogate pair down to its rune.
// Offsets <= 0 return 0; offsets >= UTF16Len(s) return len(s).
func UTF16ByteOffset(s string, offset int) int {
	if offset <= 0 {
		return 0
	}
	for i, r := range s {
		if offset < utf16.RuneLen(r) {
			return i
		}
		offset -= utf16.RuneLen(r)
	}
	return len(s)
}

func NormalizeTextRange(r TextRange) TextRange {
	r.Start, r.End = max(0, min(r.Start, r.End)), max(0, max(r.Start, r.End))
	return r
}

