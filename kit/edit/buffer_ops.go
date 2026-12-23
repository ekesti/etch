package edit

import (
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/sys/input"
)

// SetSelection sets the active UTF-16 anchor and caret offsets.
func (b *TextBuffer) SetSelection(anchor, caret int) {
	b.SetSelectionWithAffinity(anchor, caret, text.Downstream)
}

// SetSelectionWithAffinity sets the UTF-16 anchor, caret, and caret affinity.
func (b *TextBuffer) SetSelectionWithAffinity(anchor, caret int, aff text.Affinity) {
	a := snapUTF16Down(b.units, b.clamp(anchor))
	c := snapUTF16Down(b.units, b.clamp(caret))
	if a != b.anchor || c != b.caret {
		b.breakCoalescing()
		b.caretRev++
		b.bumpRev()
	}
	b.anchor = a
	b.caret = c
	b.affinity = aff
	b.hasPreferredX = false
	b.preferredCol = -1
}

// SetSelectionRunes sets the selection using rune indices.
func (b *TextBuffer) SetSelectionRunes(anchor, caret int) {
	b.SetSelection(b.RuneToUTF16(anchor), b.RuneToUTF16(caret))
}

func (b *TextBuffer) extendSelectionTo(caret int, aff text.Affinity) {
	c := snapUTF16Down(b.units, b.clamp(caret))
	if c != b.caret {
		b.breakCoalescing()
		b.caretRev++
		b.bumpRev()
	}
	b.caret = c
	b.affinity = aff
	b.hasPreferredX = false
	b.preferredCol = -1
}

// SelectAll selects the entire buffer.
func (b *TextBuffer) SelectAll() {
	b.SetSelectionWithAffinity(0, len(b.units), text.Downstream)
}

// SelectWordAt selects the word surrounding utf16Idx.
func (b *TextBuffer) SelectWordAt(utf16Idx int) {
	if len(b.runes) == 0 {
		b.SetSelection(0, 0)
		return
	}
	if b.MaskChar != 0 {
		b.SelectAll()
		return
	}
	rIdx := b.UTF16ToRune(utf16Idx)
	if rIdx >= len(b.runes) {
		rIdx = len(b.runes) - 1
	}
	s, e := b.wordAtRune(rIdx)
	b.SetSelection(b.RuneToUTF16(s), b.RuneToUTF16(e))
}

// SelectLineAt selects the logical line surrounding utf16Idx.
func (b *TextBuffer) SelectLineAt(utf16Idx int) {
	if !b.Multiline {
		b.SelectAll()
		return
	}
	if len(b.runes) == 0 {
		b.SetSelection(0, 0)
		return
	}
	rIdx := min(max(0, b.UTF16ToRune(utf16Idx)), len(b.runes))
	if rIdx > 0 && rIdx == len(b.runes) && b.runes[rIdx-1] == '\n' {
		// At end after trailing newline: empty final line.
		u := len(b.units)
		b.SetSelection(u, u)
		return
	}
	start := rIdx
	for start > 0 && b.runes[start-1] != '\n' {
		start--
	}
	end := start
	for end < len(b.runes) && b.runes[end] != '\n' {
		end++
	}
	b.SetSelection(b.RuneToUTF16(start), b.RuneToUTF16(end))
}

// Insert inserts txt at the caret or replaces the active selection.
func (b *TextBuffer) Insert(txt string) {
	if b.ReadOnly {
		return
	}
	b.ReplaceText(nil, txt)
}

// Backspace deletes the active selection or the rune preceding the caret.
func (b *TextBuffer) Backspace() {
	if b.ReadOnly || len(b.units) == 0 {
		return
	}
	if !b.HasSelection() && b.caret == 0 {
		return
	}
	if b.hasMarked {
		b.UnmarkText()
	}
	b.clearLastUnmark()
	if len(b.units) == 0 {
		return
	}
	if b.HasSelection() {
		a, e := b.selBounds()
		b.recordEditDelta(a, e, nil, a, a, text.Downstream, editOther)
		b.applySplice(a, e, nil, nil, "")
		b.anchor, b.caret = a, a
		b.affinity = text.Downstream
		b.hasPreferredX = false
		b.preferredCol = -1
		b.caretRev++
		b.publish(true)
		return
	}
	if b.caret > 0 {
		prev := b.RuneToUTF16(b.prevGraphemeRune(b.UTF16ToRune(b.caret)))
		b.recordEditDelta(prev, b.caret, nil, prev, prev, text.Downstream, editBackspace)
		b.applySplice(prev, b.caret, nil, nil, "")
		b.anchor, b.caret = prev, prev
		b.lastEditCaret = prev
		b.affinity = text.Downstream
		b.hasPreferredX = false
		b.preferredCol = -1
		b.caretRev++
		b.publish(true)
	}
}

// DeleteForward deletes the active selection or the rune following the caret.
func (b *TextBuffer) DeleteForward() {
	if b.ReadOnly || len(b.units) == 0 {
		return
	}
	if !b.HasSelection() && b.caret >= len(b.units) {
		return
	}
	if b.hasMarked {
		b.UnmarkText()
	}
	b.clearLastUnmark()
	if len(b.units) == 0 {
		return
	}
	if b.HasSelection() {
		a, e := b.selBounds()
		b.recordEditDelta(a, e, nil, a, a, text.Downstream, editOther)
		b.applySplice(a, e, nil, nil, "")
		b.anchor, b.caret = a, a
		b.affinity = text.Downstream
		b.hasPreferredX = false
		b.preferredCol = -1
		b.caretRev++
		b.publish(true)
		return
	}
	if b.caret < len(b.units) {
		nxt := b.RuneToUTF16(b.nextGraphemeRune(b.UTF16ToRune(b.caret)))
		b.recordEditDelta(b.caret, nxt, nil, b.caret, b.caret, text.Downstream, editDelete)
		b.applySplice(b.caret, nxt, nil, nil, "")
		b.anchor = b.caret
		b.lastEditCaret = b.caret
		b.affinity = text.Downstream
		b.hasPreferredX = false
		b.preferredCol = -1
		b.caretRev++
		b.publish(true)
	}
}

// DeleteWordBackward deletes the active selection or from the caret back to the
// preceding word boundary.
func (b *TextBuffer) DeleteWordBackward() {
	if b.ReadOnly || len(b.units) == 0 {
		return
	}
	if !b.HasSelection() && b.caret == 0 {
		return
	}
	if b.hasMarked {
		b.UnmarkText()
	}
	b.clearLastUnmark()
	if len(b.units) == 0 {
		return
	}
	if b.HasSelection() {
		b.Backspace()
		return
	}
	if b.caret == 0 {
		return
	}
	var prev16 int
	if b.MaskChar != 0 {
		prev16 = 0
	} else {
		rCaret := b.UTF16ToRune(b.caret)
		prevR := b.prevWordRune(rCaret)
		prev16 = b.RuneToUTF16(prevR)
	}
	if prev16 < b.caret {
		b.recordEditDelta(prev16, b.caret, nil, prev16, prev16, text.Downstream, editOther)
		b.applySplice(prev16, b.caret, nil, nil, "")
		b.anchor, b.caret = prev16, prev16
		b.affinity = text.Downstream
		b.hasPreferredX = false
		b.preferredCol = -1
		b.caretRev++
		b.publish(true)
	}
}

// DeleteWordForward deletes the active selection or from the caret forward to
// the next word boundary.
func (b *TextBuffer) DeleteWordForward() {
	if b.ReadOnly || len(b.units) == 0 {
		return
	}
	if !b.HasSelection() && b.caret >= len(b.units) {
		return
	}
	if b.hasMarked {
		b.UnmarkText()
	}
	b.clearLastUnmark()
	if len(b.units) == 0 {
		return
	}
	if b.HasSelection() {
		b.DeleteForward()
		return
	}
	if b.caret >= len(b.units) {
		return
	}
	var nxt16 int
	if b.MaskChar != 0 {
		nxt16 = len(b.units)
	} else {
		rCaret := b.UTF16ToRune(b.caret)
		nxtR := b.nextWordRune(rCaret)
		nxt16 = b.RuneToUTF16(nxtR)
	}
	if nxt16 > b.caret {
		b.recordEditDelta(b.caret, nxt16, nil, b.caret, b.caret, text.Downstream, editOther)
		b.applySplice(b.caret, nxt16, nil, nil, "")
		b.anchor = b.caret
		b.affinity = text.Downstream
		b.hasPreferredX = false
		b.preferredCol = -1
		b.caretRev++
		b.publish(true)
	}
}

func (b *TextBuffer) moveCaretTo(target int, extend bool, aff text.Affinity) {
	target = snapUTF16Down(b.units, b.clamp(target))
	changed := target != b.caret || (!extend && b.anchor != target)
	if extend {
		b.caret = target
	} else {
		b.anchor = target
		b.caret = target
	}
	b.affinity = aff
	b.hasPreferredX = false
	b.preferredCol = -1
	if changed {
		b.breakCoalescing()
		b.caretRev++
		b.bumpRev()
	}
}

// docCaretLine resolves (paraIdx, lineIdx) for (rCaret, aff) on a DocLayout,
// respecting text.Upstream affinity at soft line wraps (matching Layout.CaretLine).
func (b *TextBuffer) docCaretLine(doc *text.DocLayout, rCaret int, aff text.Affinity) (pi, li int, lines []text.Line, rStart int, ok bool) {
	pi, li = doc.LineAt(rCaret)
	if pi < 0 || li < 0 {
		return -1, -1, nil, 0, false
	}
	lines = doc.ParagraphLines(pi)
	if len(lines) == 0 {
		return -1, -1, nil, 0, false
	}
	if li >= len(lines) {
		li = len(lines) - 1
	}
	rStart, _ = doc.Source().ParagraphRuneRange(pi)
	localIdx := rCaret - rStart
	if aff == text.Upstream && li > 0 && lines[li].Start == localIdx && lines[li-1].End == localIdx {
		li--
	}
	return pi, li, lines, rStart, true
}

func (b *TextBuffer) docParaLayout(doc *text.DocLayout, pi int) (*text.Layout, int) {
	lines := doc.ParagraphLines(pi)
	if len(lines) == 0 {
		return nil, 0
	}
	rStart, rEnd := doc.Source().ParagraphRuneRange(pi)
	rEnd = min(rEnd, len(b.runes))
	rStart = min(rStart, rEnd)
	p := doc.Params()
	p.Text = doc.Source().Paragraph(pi)
	return &text.Layout{
		Params: p,
		Runes:  b.runes[rStart:rEnd],
		Lines:  lines,
	}, rStart
}

func (b *TextBuffer) docMoveHorizontal(doc *text.DocLayout, dir int, extend bool) bool {
	if !extend && b.HasSelection() {
		a, e := b.selBounds()
		ra, re := b.UTF16ToRune(a), b.UTF16ToRune(e)
		xa, ya, _ := doc.CaretAt(text.CaretPosition{Index: ra, Affinity: text.Downstream})
		xe, ye, _ := doc.CaretAt(text.CaretPosition{Index: re, Affinity: text.Upstream})
		if dir < 0 {
			target16, aff := a, text.Downstream
			if ye < ya-0.5 || (ya-ye <= 0.5 && ye-ya <= 0.5 && xe < xa) {
				target16, aff = e, text.Upstream
			}
			b.moveCaretTo(target16, false, aff)
		} else {
			target16, aff := e, text.Upstream
			if ya > ye+0.5 || (ya-ye <= 0.5 && ye-ya <= 0.5 && xa > xe) {
				target16, aff = a, text.Downstream
			}
			b.moveCaretTo(target16, false, aff)
		}
		return true
	}
	rCaret := b.UTF16ToRune(b.caret)
	src := doc.Source()
	pi := src.ParagraphAtRune(rCaret)
	shim, rStart := b.docParaLayout(doc, pi)
	if shim == nil {
		return false
	}
	localPos := text.CaretPosition{Index: rCaret - rStart, Affinity: b.affinity}
	nxt := shim.MoveCaret(localPos, dir)
	if nxt != localPos {
		b.moveCaretTo(b.RuneToUTF16(rStart+nxt.Index), extend, nxt.Affinity)
		return true
	}
	li := shim.CaretLine(localPos)
	step := dir
	if li >= 0 && li < len(shim.Lines) && shim.Lines[li].RTL {
		step = -dir
	}
	nextPi := pi + step
	if nextPi < 0 || nextPi >= doc.ParagraphCount() {
		return true
	}
	nextShim, nextStart := b.docParaLayout(doc, nextPi)
	if nextShim == nil {
		return false
	}
	targetLine := 0
	if step < 0 {
		targetLine = len(nextShim.Lines) - 1
	}
	tl := nextShim.Lines[targetLine]
	var edgeX float32
	if dir > 0 {
		edgeX = tl.X - 1e6
	} else {
		edgeX = tl.X + tl.Width + 1e6
	}
	landed := nextShim.PositionAt(edgeX, tl.Y+tl.Height*0.5)
	b.moveCaretTo(b.RuneToUTF16(nextStart+landed.Index), extend, landed.Affinity)
	return true
}

// MoveLeft moves the caret left visually (or collapses selection when !extend).
func (b *TextBuffer) MoveLeft(extend bool) {
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		if b.docMoveHorizontal(doc, -1, extend) {
			return
		}
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		if !extend && b.HasSelection() {
			a, e := b.selBounds()
			ra, re := b.UTF16ToRune(a), b.UTF16ToRune(e)
			xa, ya, _ := lay.CaretAt(text.CaretPosition{Index: ra, Affinity: text.Downstream})
			xe, ye, _ := lay.CaretAt(text.CaretPosition{Index: re, Affinity: text.Upstream})
			target16, aff := a, text.Downstream
			if ye < ya-0.5 || (ya-ye <= 0.5 && ye-ya <= 0.5 && xe < xa) {
				target16, aff = e, text.Upstream
			}
			b.moveCaretTo(target16, false, aff)
			return
		}
		rCaret := b.UTF16ToRune(b.caret)
		nxt := lay.MoveCaret(text.CaretPosition{Index: rCaret, Affinity: b.affinity}, -1)
		b.moveCaretTo(b.RuneToUTF16(nxt.Index), extend, nxt.Affinity)
		return
	}
	if !extend && b.HasSelection() {
		a, _ := b.selBounds()
		b.moveCaretTo(a, false, text.Downstream)
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	prevR := b.prevGraphemeRune(rCaret)
	b.moveCaretTo(b.RuneToUTF16(prevR), extend, text.Downstream)
}

// MoveRight moves the caret right visually (or collapses selection when !extend).
func (b *TextBuffer) MoveRight(extend bool) {
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		if b.docMoveHorizontal(doc, +1, extend) {
			return
		}
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		if !extend && b.HasSelection() {
			a, e := b.selBounds()
			ra, re := b.UTF16ToRune(a), b.UTF16ToRune(e)
			xa, ya, _ := lay.CaretAt(text.CaretPosition{Index: ra, Affinity: text.Downstream})
			xe, ye, _ := lay.CaretAt(text.CaretPosition{Index: re, Affinity: text.Upstream})
			target16, aff := e, text.Upstream
			if ya > ye+0.5 || (ya-ye <= 0.5 && ye-ya <= 0.5 && xa > xe) {
				target16, aff = a, text.Downstream
			}
			b.moveCaretTo(target16, false, aff)
			return
		}
		rCaret := b.UTF16ToRune(b.caret)
		nxt := lay.MoveCaret(text.CaretPosition{Index: rCaret, Affinity: b.affinity}, +1)
		b.moveCaretTo(b.RuneToUTF16(nxt.Index), extend, nxt.Affinity)
		return
	}
	if !extend && b.HasSelection() {
		_, e := b.selBounds()
		b.moveCaretTo(e, false, text.Downstream)
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	nxtR := b.nextGraphemeRune(rCaret)
	b.moveCaretTo(b.RuneToUTF16(nxtR), extend, text.Downstream)
}

// MoveWordLeft moves the caret to the start of the previous word.
func (b *TextBuffer) MoveWordLeft(extend bool) {
	if b.MaskChar != 0 {
		b.MoveDocStart(extend)
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	prevR := b.prevWordRune(rCaret)
	b.moveCaretTo(b.RuneToUTF16(prevR), extend, text.Downstream)
}

// MoveWordRight moves the caret to the end of the next word.
func (b *TextBuffer) MoveWordRight(extend bool) {
	if b.MaskChar != 0 {
		b.MoveDocEnd(extend)
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	nxtR := b.nextWordRune(rCaret)
	b.moveCaretTo(b.RuneToUTF16(nxtR), extend, text.Downstream)
}

// MoveDocStart moves the caret (or extends selection) to offset 0.
func (b *TextBuffer) MoveDocStart(extend bool) {
	b.moveCaretTo(0, extend, text.Downstream)
}

// MoveDocEnd moves the caret (or extends selection) to the end of the document.
func (b *TextBuffer) MoveDocEnd(extend bool) {
	b.moveCaretTo(len(b.units), extend, text.Downstream)
}

// MoveHome moves to the start of the current line (or document start in single-line mode).
func (b *TextBuffer) MoveHome(extend bool) {
	if !b.Multiline {
		b.MoveDocStart(extend)
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		if _, li, lines, rStart, ok := b.docCaretLine(doc, rCaret, b.affinity); ok {
			targetR := rStart + lines[li].Start
			b.moveCaretTo(b.RuneToUTF16(targetR), extend, text.Downstream)
			return
		}
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		li := lay.CaretLine(text.CaretPosition{Index: rCaret, Affinity: b.affinity})
		targetR := lay.Lines[li].Start
		b.moveCaretTo(b.RuneToUTF16(targetR), extend, text.Downstream)
		return
	}
	start := rCaret
	for start > 0 && b.runes[start-1] != '\n' {
		start--
	}
	b.moveCaretTo(b.RuneToUTF16(start), extend, text.Downstream)
}

// MoveEnd moves to the end of the current line (or document end in single-line mode).
func (b *TextBuffer) MoveEnd(extend bool) {
	if !b.Multiline {
		b.MoveDocEnd(extend)
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		if _, li, lines, rStart, ok := b.docCaretLine(doc, rCaret, b.affinity); ok {
			targetR := rStart + lines[li].End
			aff := text.Downstream
			if li+1 < len(lines) && lines[li+1].Start == lines[li].End {
				aff = text.Upstream
			}
			b.moveCaretTo(b.RuneToUTF16(targetR), extend, aff)
			return
		}
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		li := lay.CaretLine(text.CaretPosition{Index: rCaret, Affinity: b.affinity})
		targetR := lay.Lines[li].End
		aff := text.Downstream
		if li+1 < len(lay.Lines) && lay.Lines[li+1].Start == targetR {
			aff = text.Upstream
		}
		b.moveCaretTo(b.RuneToUTF16(targetR), extend, aff)
		return
	}
	end := rCaret
	for end < len(b.runes) && b.runes[end] != '\n' {
		end++
	}
	b.moveCaretTo(b.RuneToUTF16(end), extend, text.Downstream)
}

// MoveUp moves the caret up one line, preserving preferred horizontal column.
func (b *TextBuffer) MoveUp(extend bool) {
	b.MoveLines(-1, extend)
}

// MoveDown moves the caret down one line, preserving preferred horizontal column.
func (b *TextBuffer) MoveDown(extend bool) {
	b.MoveLines(1, extend)
}

// MoveLines moves the caret vertically by delta lines while preserving preferred X column.
func (b *TextBuffer) MoveLines(delta int, extend bool) {
	if delta == 0 {
		return
	}
	if !b.Multiline {
		if delta < 0 {
			b.MoveDocStart(extend)
		} else {
			b.MoveDocEnd(extend)
		}
		return
	}
	rCaret := b.UTF16ToRune(b.caret)
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		pos := text.CaretPosition{Index: rCaret, Affinity: b.affinity}
		pi, li, pLines, _, ok := b.docCaretLine(doc, rCaret, b.affinity)
		if !ok {
			pi, li = 0, 0
			pLines = doc.ParagraphLines(pi)
		}
		if !b.hasPreferredX {
			x, _, _ := doc.CaretAt(pos)
			b.preferredX = x
			b.hasPreferredX = true
		}
		targetPi, targetLi := pi, li+delta
		for targetLi < 0 && targetPi > 0 {
			targetPi--
			pLines = doc.ParagraphLines(targetPi)
			targetLi += len(pLines)
		}
		for targetLi >= len(pLines) && targetPi+1 < doc.ParagraphCount() {
			targetLi -= len(pLines)
			targetPi++
			pLines = doc.ParagraphLines(targetPi)
		}
		var target16 int
		var aff text.Affinity
		if targetLi < 0 {
			target16 = 0
			aff = text.Downstream
		} else if targetLi >= len(pLines) {
			target16 = len(b.units)
			aff = text.Downstream
		} else {
			paraY := doc.ParagraphY(targetPi)
			tl := pLines[targetLi]
			newPos := doc.PositionAt(b.preferredX, paraY+tl.Y+tl.Height*0.5)
			target16 = b.RuneToUTF16(newPos.Index)
			aff = newPos.Affinity
		}
		changed := target16 != b.caret || (!extend && b.anchor != target16)
		if extend {
			b.caret = target16
		} else {
			b.anchor = target16
			b.caret = target16
		}
		b.affinity = aff
		if changed {
			b.breakCoalescing()
			b.caretRev++
			b.bumpRev()
		}
		return
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		pos := text.CaretPosition{Index: rCaret, Affinity: b.affinity}
		li := lay.CaretLine(pos)
		if !b.hasPreferredX {
			x, _, _ := lay.CaretAt(pos)
			b.preferredX = x
			b.hasPreferredX = true
		}
		targetLi := li + delta
		var target16 int
		var aff text.Affinity
		if targetLi < 0 {
			target16 = 0
			aff = text.Downstream
		} else if targetLi >= len(lay.Lines) {
			target16 = len(b.units)
			aff = text.Downstream
		} else {
			tl := lay.Lines[targetLi]
			newPos := lay.PositionAt(b.preferredX, tl.Y+tl.Height*0.5)
			target16 = b.RuneToUTF16(newPos.Index)
			aff = newPos.Affinity
		}
		changed := target16 != b.caret || (!extend && b.anchor != target16)
		if extend {
			b.caret = target16
		} else {
			b.anchor = target16
			b.caret = target16
		}
		b.affinity = aff
		if changed {
			b.breakCoalescing()
			b.caretRev++
			b.bumpRev()
		}
		return
	}

	// Fallback logical-line navigation when no shaped layout is bound.
	lineStarts := b.logicalLineStarts()
	lineIdx := 0
	for i := 1; i < len(lineStarts); i++ {
		if lineStarts[i] <= rCaret {
			lineIdx = i
		} else {
			break
		}
	}
	col := rCaret - lineStarts[lineIdx]
	if b.preferredCol < 0 {
		b.preferredCol = col
	}
	targetLine := lineIdx + delta
	var targetR int
	if targetLine < 0 {
		targetR = 0
	} else if targetLine >= len(lineStarts) {
		targetR = len(b.runes)
	} else {
		ls := lineStarts[targetLine]
		le := len(b.runes)
		if targetLine+1 < len(lineStarts) {
			le = lineStarts[targetLine+1] - 1 // exclude '\n'
		}
		targetR = min(ls+b.preferredCol, le)
	}
	target16 := b.RuneToUTF16(targetR)
	changed := target16 != b.caret || (!extend && b.anchor != target16)
	if extend {
		b.caret = target16
	} else {
		b.anchor = target16
		b.caret = target16
	}
	b.affinity = text.Downstream
	if changed {
		b.breakCoalescing()
		b.caretRev++
		b.bumpRev()
	}
}

func (b *TextBuffer) logicalLineStarts() []int {
	starts := []int{0}
	for i, r := range b.runes {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// LineCount returns the number of lines in the shaped layout (or logical lines).
func (b *TextBuffer) LineCount() int {
	if doc := b.usableDocLayout(); doc != nil {
		return max(doc.LineCountEstimate(), 1)
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		return len(lay.Lines)
	}
	return len(b.logicalLineStarts())
}

// TextForRange implements input.TextInputClient.
func (b *TextBuffer) TextForRange(r input.TextRange) (string, input.TextRange) {
	a := snapUTF16Down(b.units, b.clamp(min(r.Start, r.End)))
	e := snapUTF16Up(b.units, b.clamp(max(r.Start, r.End)))
	if b.MaskChar != 0 {
		if e <= a {
			return "", input.TextRange{Start: a, End: a}
		}
		mask := b.MaskChar
		if mask > 0xFFFF || (mask >= 0xD800 && mask <= 0xDFFF) {
			mask = '•'
		}
		return strings.Repeat(string(mask), e-a), input.TextRange{Start: a, End: e}
	}
	return string(utf16.Decode(b.units[a:e])), input.TextRange{Start: a, End: e}
}

// Selection implements input.TextInputClient.
func (b *TextBuffer) Selection() input.TextSelection {
	a, e := b.selBounds()
	return input.TextSelection{
		Range:    input.TextRange{Start: a, End: e},
		Reversed: b.caret < b.anchor,
	}
}

// MarkedRange implements input.TextInputClient.
func (b *TextBuffer) MarkedRange() (input.TextRange, bool) {
	return b.marked, b.hasMarked
}

func (b *TextBuffer) widenPreMarkRange(a, e int) {
	if !b.hasPreMark {
		return
	}
	curEnd := b.preMarkPos + b.preMarkCurLen
	if a < b.preMarkPos {
		prefixLen := b.preMarkPos - a
		grown := make([]uint16, prefixLen+len(b.preMarkOld))
		copy(grown, b.units[a:b.preMarkPos])
		copy(grown[prefixLen:], b.preMarkOld)
		b.preMarkOld = grown
		b.preMarkCurLen += prefixLen
		b.preMarkPos = a
	}
	if e > curEnd {
		b.preMarkOld = append(b.preMarkOld, b.units[curEnd:e]...)
		b.preMarkCurLen += e - curEnd
	}
}

// ReplaceText implements input.TextInputClient.
func (b *TextBuffer) ReplaceText(r *input.TextRange, txt string) {
	if b.ReadOnly {
		return
	}
	// Coalesce InputComposition.End() -> Replace() (Linux Wayland & ui/ime.go):
	// End() captured the pre-unmark range and called UnmarkText(), pushing the
	// preedit as a tentative undo entry. When ReplaceText immediately replaces
	// that range, pop the tentative undo entry and restore pre-mark state so the
	// commit records a single atomic undo step from preMarkOld -> committed.
	if b.hasLastUnmark {
		lu := b.takeLastUnmark()
		if !b.hasMarked && r != nil {
			rs, re := min(r.Start, r.End), max(r.Start, r.End)
			if rs == lu.start && (re == lu.origEnd || re == lu.end) {
				adj := input.TextRange{Start: lu.start, End: lu.end}
				r = &adj
				if lu.pushed {
					b.popLastUnmarkUndo(lu.inTx, lu.prePos, lu.preLen)
				}
				b.hasMarked = true
				b.marked = adj
				b.hasPreMark = true
				b.preMarkPos = lu.prePos
				b.preMarkCurLen = lu.preLen
				b.preMarkOld = lu.preOld
				b.preMarkAnchor = lu.anchor
				b.preMarkCaret = lu.caret
				b.preMarkAff = lu.aff
			}
		}
	}

	rep := b.Selection().Range
	if r != nil {
		rep = *r
	} else if b.hasMarked {
		rep = b.marked
	}
	a := snapUTF16Down(b.units, b.clamp(min(rep.Start, rep.End)))
	e := snapUTF16Up(b.units, b.clamp(max(rep.Start, rep.End)))

	fullMarkedCommit := b.hasMarked && (r == nil || (a <= b.marked.Start && e >= b.marked.End))
	partialMarked := b.hasMarked && !fullMarkedCommit &&
		((a < b.marked.End && e > b.marked.Start) || (a == e && a >= b.marked.Start && a <= b.marked.End))
	disjointMarked := b.hasMarked && !fullMarkedCommit && !partialMarked
	if disjointMarked {
		b.hasMarked = false
		b.marked = input.TextRange{}
		b.commitPreMarkUndo()
	}

	txt = b.normalizeInput(txt)
	if b.MaxLength > 0 {
		var removedRunes int
		if len(b.units) == len(b.runes) {
			removedRunes = e - a
		} else {
			removedRunes = countRunesUTF16(b.units[a:e])
		}
		avail := b.MaxLength - (len(b.runes) - removedRunes)
		if avail <= 0 {
			txt = ""
		} else {
			txt = truncateRunes(txt, avail)
		}
	}

	if a == e && txt == "" {
		if fullMarkedCommit {
			b.hasMarked = false
			b.marked = input.TextRange{}
			b.commitPreMarkUndo()
			b.caretRev++
			b.bumpRev()
			if b.onIMEEdit != nil {
				b.onIMEEdit()
			}
		} else if disjointMarked {
			b.caretRev++
			b.bumpRev()
			if b.onIMEEdit != nil {
				b.onIMEEdit()
			}
		}
		return
	}

	kind := editOther
	if a == e && !b.hasMarked && utf8.RuneCountInString(txt) == 1 {
		kind = editInsert
	}
	var rScratch [4]rune
	var uScratch [4]uint16
	insRunes, ins := encodeStringParts(txt, &rScratch, &uScratch)
	caret := a + len(ins)
	delta := len(ins) - (e - a)
	usePreMark := (fullMarkedCommit || partialMarked) && b.hasPreMark
	if !usePreMark {
		b.recordEditDelta(a, e, ins, caret, caret, text.Downstream, kind)
	} else {
		b.widenPreMarkRange(a, e)
		b.preMarkCurLen += delta
	}

	oldMarked := b.marked
	b.applySplice(a, e, ins, insRunes, txt)
	b.anchor, b.caret = caret, caret
	b.lastEditCaret = caret
	b.affinity = text.Downstream
	if partialMarked {
		var newStart, newEnd int
		switch {
		case a <= oldMarked.Start:
			newStart = a + len(ins)
			newEnd = oldMarked.End + delta
		case e >= oldMarked.End:
			newStart = oldMarked.Start
			newEnd = a
		default:
			newStart = oldMarked.Start
			newEnd = oldMarked.End + delta
		}
		newStart = b.clamp(newStart)
		newEnd = b.clamp(newEnd)
		if newEnd > newStart {
			b.hasMarked = true
			b.marked = input.TextRange{Start: newStart, End: newEnd}
		} else {
			b.hasMarked = false
			b.marked = input.TextRange{}
			if usePreMark {
				b.commitPreMarkUndo()
			}
		}
	} else {
		b.hasMarked = false
		b.marked = input.TextRange{}
		if fullMarkedCommit && usePreMark {
			b.commitPreMarkUndo()
		}
	}
	b.hasPreferredX = false
	b.preferredCol = -1
	b.caretRev++
	b.publish(true)
	if b.onIMEEdit != nil {
		b.onIMEEdit()
	}
}

func (b *TextBuffer) commitPreMarkUndo() bool {
	if !b.hasPreMark {
		return false
	}
	pos := b.preMarkPos
	curLen := b.preMarkCurLen
	oldU := b.preMarkOld
	pa, pc, paff := b.preMarkAnchor, b.preMarkCaret, b.preMarkAff
	b.clearPreMark()
	if b.effectiveMaxUndo() <= 0 || pos < 0 || pos+curLen > len(b.units) {
		return false
	}
	newU := b.units[pos : pos+curLen]
	if slices.Equal(oldU, newU) {
		return false
	}
	var clonedNew []uint16
	if len(newU) > 0 {
		clonedNew = slices.Clone(newU)
	}
	b.pushUndo(undoDelta{
		pos:          pos,
		oldUnits:     oldU,
		newUnits:     clonedNew,
		prevAnchor:   pa,
		prevCaret:    pc,
		prevAffinity: paff,
		nextAnchor:   b.anchor,
		nextCaret:    b.caret,
		nextAffinity: b.affinity,
		txGroup:      b.activeTxGroup,
	})
	b.lastEditKind = editNone
	return true
}

// SetMarkedText implements input.TextInputClient.
func (b *TextBuffer) SetMarkedText(r *input.TextRange, txt string, sel input.TextRange) {
	if b.ReadOnly {
		return
	}
	b.clearLastUnmark()
	rep := b.Selection().Range
	if r != nil {
		rep = *r
	} else if b.hasMarked {
		rep = b.marked
	}
	a := snapUTF16Down(b.units, b.clamp(min(rep.Start, rep.End)))
	e := snapUTF16Up(b.units, b.clamp(max(rep.Start, rep.End)))

	var rScratch [4]rune
	var uScratch [4]uint16
	hadMarked := b.hasMarked
	insRunes, ins := encodeStringParts(txt, &rScratch, &uScratch)
	if !hadMarked {
		b.hasPreMark = true
		b.preMarkPos = a
		if e > a {
			b.preMarkOld = slices.Clone(b.units[a:e])
		} else {
			b.preMarkOld = nil
		}
		b.preMarkCurLen = len(ins)
		b.preMarkAnchor = b.anchor
		b.preMarkCaret = b.caret
		b.preMarkAff = b.affinity
	} else {
		b.widenPreMarkRange(a, e)
		b.preMarkCurLen += len(ins) - (e - a)
	}

	b.applySplice(a, e, ins, insRunes, txt)

	s16 := snapUTF16Down(b.units, b.clamp(a+sel.Start))
	e16 := snapUTF16Down(b.units, b.clamp(a+sel.End))
	b.anchor = s16
	b.caret = e16
	b.affinity = text.Downstream
	b.hasPreferredX = false
	b.preferredCol = -1
	if len(ins) > 0 {
		b.hasMarked = true
		b.marked = input.TextRange{Start: a, End: a + len(ins)}
	} else {
		b.hasMarked = false
		b.marked = input.TextRange{}
		b.commitPreMarkUndo()
	}
	b.caretRev++
	b.publish(hadMarked || a != e || len(ins) > 0)
	if b.onIMEEdit != nil {
		b.onIMEEdit()
	}
}

// UnmarkText implements input.TextInputClient.
func (b *TextBuffer) UnmarkText() {
	if !b.hasMarked {
		return
	}
	b.clearLastUnmark()
	origStart := snapUTF16Down(b.units, b.clamp(b.marked.Start))
	origEnd := snapUTF16Up(b.units, b.clamp(b.marked.End))
	if origEnd < origStart {
		origStart, origEnd = origEnd, origStart
	}

	curEnd := origEnd
	changed := false
	if origEnd > origStart {
		raw := string(utf16.Decode(b.units[origStart:origEnd]))
		norm := b.normalizeInput(raw)
		if b.MaxLength > 0 {
			var removedRunes int
			if len(b.units) == len(b.runes) {
				removedRunes = origEnd - origStart
			} else {
				removedRunes = countRunesUTF16(b.units[origStart:origEnd])
			}
			avail := b.MaxLength - (len(b.runes) - removedRunes)
			if avail <= 0 {
				norm = ""
			} else {
				norm = truncateRunes(norm, avail)
			}
		}
		if norm != raw {
			var rScratch [4]rune
			var uScratch [4]uint16
			insRunes, ins := encodeStringParts(norm, &rScratch, &uScratch)
			delta := len(ins) - (origEnd - origStart)
			if b.hasPreMark {
				b.widenPreMarkRange(origStart, origEnd)
				b.preMarkCurLen += delta
			}
			b.applySplice(origStart, origEnd, ins, insRunes, norm)
			curEnd = origStart + len(ins)
			adjustIdx := func(idx int) int {
				if idx > origEnd {
					idx += delta
				} else if idx > curEnd {
					idx = curEnd
				}
				return snapUTF16Down(b.units, b.clamp(idx))
			}
			b.anchor = adjustIdx(b.anchor)
			b.caret = adjustIdx(b.caret)
			b.affinity = text.Downstream
			changed = true
		}
	}

	hadPre := b.hasPreMark
	prePos, preLen := b.preMarkPos, b.preMarkCurLen
	preOld := b.preMarkOld
	preAnc, preCar, preAff := b.preMarkAnchor, b.preMarkCaret, b.preMarkAff
	inTx := b.txDepth > 0

	b.hasMarked = false
	b.marked = input.TextRange{}
	pushed := b.commitPreMarkUndo()

	if hadPre {
		b.hasLastUnmark = true
		b.lastUnmark = lastUnmarkState{
			start:   origStart,
			end:     curEnd,
			origEnd: origEnd,
			prePos:  prePos,
			preLen:  preLen,
			preOld:  slices.Clone(preOld),
			anchor:  preAnc,
			caret:   preCar,
			aff:     preAff,
			inTx:    inTx,
			pushed:  pushed,
		}
	}
	b.caretRev++
	if changed {
		b.publish(true)
	} else {
		b.bumpRev()
	}
	if b.onIMEEdit != nil {
		b.onIMEEdit()
	}
}

func (b *TextBuffer) caretRectAt(rIdx int, aff text.Affinity) geom.RectF {
	lh := b.effectiveLineHeight()
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		x, y, h := doc.CaretAt(text.CaretPosition{Index: rIdx, Affinity: aff})
		if h <= 0 {
			h = lh
		}
		return geom.RectF{
			X: float64(x - b.scrollX),
			Y: float64(y - b.scrollY),
			W: 2,
			H: float64(h),
		}
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		x, y, h := lay.CaretAt(text.CaretPosition{Index: rIdx, Affinity: aff})
		if h <= 0 {
			h = lh
		}
		return geom.RectF{
			X: float64(x - b.scrollX),
			Y: float64(y - b.scrollY),
			W: 2,
			H: float64(h),
		}
	}
	adv := b.effectiveCharAdvance()
	if !b.Multiline {
		return geom.RectF{
			X: float64(rIdx)*float64(adv) - float64(b.scrollX),
			Y: -float64(b.scrollY),
			W: 2,
			H: float64(lh),
		}
	}
	starts := b.logicalLineStarts()
	lineIdx := 0
	for i := 1; i < len(starts); i++ {
		if starts[i] <= rIdx {
			lineIdx = i
		} else {
			break
		}
	}
	col := rIdx - starts[lineIdx]
	return geom.RectF{
		X: float64(col)*float64(adv) - float64(b.scrollX),
		Y: float64(lineIdx)*float64(lh) - float64(b.scrollY),
		W: 2,
		H: float64(lh),
	}
}

// CaretRect returns the caret rectangle in text-content coordinates (with scroll subtracted).
func (b *TextBuffer) CaretRect() geom.RectF {
	return b.caretRectAt(b.UTF16ToRune(b.caret), b.affinity)
}

// SelectionRects returns the selection highlight rectangles in text-content coordinates.
// MarkedRects returns the visual rectangles covering the active IME marked
// composition range in scrolled content-local DIPs, or nil if no marked range is active.
func (b *TextBuffer) MarkedRects() []geom.RectF {
	if !b.hasMarked || b.marked.End <= b.marked.Start {
		return nil
	}
	a := snapUTF16Down(b.units, b.clamp(b.marked.Start))
	e := snapUTF16Up(b.units, b.clamp(b.marked.End))
	return b.rangeRects(b.UTF16ToRune(a), b.UTF16ToRune(e))
}

func (b *TextBuffer) SelectionRects() []geom.RectF {
	if !b.HasSelection() {
		return nil
	}
	rs := b.RuneSelection()
	return b.rangeRects(rs[0], rs[1])
}

func (b *TextBuffer) rangeRects(rStart, rEnd int) []geom.RectF {
	if rEnd <= rStart {
		return nil
	}
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		var y0, y1 float32
		if b.viewportH > 0 {
			y0 = max(b.scrollY, 0)
			y1 = y0 + b.viewportH
		}
		rects := doc.AppendSelection(nil, rStart, rEnd, y0, y1)
		out := make([]geom.RectF, len(rects))
		for i, r := range rects {
			out[i] = geom.RectF{
				X: float64(r.X - b.scrollX),
				Y: float64(r.Y - b.scrollY),
				W: float64(r.W),
				H: float64(r.H),
			}
		}
		return out
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		rects := lay.SelectionVisual(rStart, rEnd, false)
		out := make([]geom.RectF, len(rects))
		for i, r := range rects {
			out[i] = geom.RectF{
				X: float64(r.X - b.scrollX),
				Y: float64(r.Y - b.scrollY),
				W: float64(r.W),
				H: float64(r.H),
			}
		}
		return out
	}
	lh := b.effectiveLineHeight()
	adv := b.effectiveCharAdvance()
	if !b.Multiline {
		return []geom.RectF{{
			X: float64(rStart)*float64(adv) - float64(b.scrollX),
			Y: -float64(b.scrollY),
			W: float64(rEnd-rStart) * float64(adv),
			H: float64(lh),
		}}
	}
	starts := b.logicalLineStarts()
	var out []geom.RectF
	for li, ls := range starts {
		le := len(b.runes)
		if li+1 < len(starts) {
			le = starts[li+1] - 1
		}
		if le < rStart || ls >= rEnd {
			continue
		}
		a := max(ls, rStart)
		z := min(le, rEnd)
		w := float64(z-a) * float64(adv)
		if z == le && li+1 < len(starts) && rEnd > le {
			w += float64(adv) * 0.5
		}
		if w <= 0 {
			continue
		}
		out = append(out, geom.RectF{
			X: float64(a-ls)*float64(adv) - float64(b.scrollX),
			Y: float64(li)*float64(lh) - float64(b.scrollY),
			W: w,
			H: float64(lh),
		})
	}
	return out
}

func (b *TextBuffer) positionForLocalPoint(x, y float32) (int, text.Affinity) {
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		pos := doc.PositionAt(x+b.scrollX, y+b.scrollY)
		return b.RuneToUTF16(pos.Index), pos.Affinity
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		pos := lay.PositionAt(x+b.scrollX, y+b.scrollY)
		return b.RuneToUTF16(pos.Index), pos.Affinity
	}
	adv := b.effectiveCharAdvance()
	lh := b.effectiveLineHeight()
	lx := x + b.scrollX
	ly := y + b.scrollY
	if !b.Multiline {
		if lx <= 0 {
			return 0, text.Downstream
		}
		rIdx := min(int((lx+adv*0.5)/adv), len(b.runes))
		return b.RuneToUTF16(rIdx), text.Downstream
	}
	starts := b.logicalLineStarts()
	li := 0
	if ly > 0 && lh > 0 {
		li = min(int(ly/lh), len(starts)-1)
	}
	ls := starts[li]
	le := len(b.runes)
	if li+1 < len(starts) {
		le = starts[li+1] - 1
	}
	col := 0
	if lx > 0 {
		col = min(int((lx+adv*0.5)/adv), le-ls)
	}
	return b.RuneToUTF16(ls + col), text.Downstream
}

// IndexForLocalPoint hit-tests a text-content local point and returns a UTF-16 offset.
func (b *TextBuffer) IndexForLocalPoint(x, y float32) int {
	idx, _ := b.positionForLocalPoint(x, y)
	return idx
}

// BoundsForRange implements input.TextInputClient using node-local DIP coordinates.
func (b *TextBuffer) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	a := snapUTF16Down(b.units, b.clamp(min(r.Start, r.End)))
	e := snapUTF16Up(b.units, b.clamp(max(r.Start, r.End)))
	ra, re := b.UTF16ToRune(a), b.UTF16ToRune(e)
	if ra == re {
		aff := text.Downstream
		if a == b.caret {
			aff = b.affinity
		}
		rect := b.caretRectAt(ra, aff)
		rect.X += float64(b.originX)
		rect.Y += float64(b.originY)
		return rect, input.TextRange{Start: a, End: a}, true
	}
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		var rects []text.Rect
		if b.viewportH > 0 {
			y0 := max(b.scrollY, 0)
			rects = doc.AppendSelection(nil, ra, re, y0, y0+b.viewportH)
		} else if re-ra <= 4096 {
			rects = doc.AppendSelection(nil, ra, re, 0, 0)
		}
		if len(rects) > 0 {
			u := rects[0]
			for _, rc := range rects[1:] {
				x0 := min(u.X, rc.X)
				y0 := min(u.Y, rc.Y)
				x1 := max(u.X+u.W, rc.X+rc.W)
				y1 := max(u.Y+u.H, rc.Y+rc.H)
				u = text.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			}
			return geom.RectF{
				X: float64(u.X - b.scrollX + b.originX),
				Y: float64(u.Y - b.scrollY + b.originY),
				W: float64(u.W),
				H: float64(u.H),
			}, input.TextRange{Start: a, End: e}, true
		}
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		rects := lay.SelectionVisual(ra, re, false)
		if len(rects) > 0 {
			u := rects[0]
			for _, rc := range rects[1:] {
				x0 := min(u.X, rc.X)
				y0 := min(u.Y, rc.Y)
				x1 := max(u.X+u.W, rc.X+rc.W)
				y1 := max(u.Y+u.H, rc.Y+rc.H)
				u = text.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			}
			return geom.RectF{
				X: float64(u.X - b.scrollX + b.originX),
				Y: float64(u.Y - b.scrollY + b.originY),
				W: float64(u.W),
				H: float64(u.H),
			}, input.TextRange{Start: a, End: e}, true
		}
	}
	startRect := b.caretRectAt(ra, text.Downstream)
	endRect := b.caretRectAt(re, text.Downstream)
	x0 := min(startRect.X, endRect.X) + float64(b.originX)
	y0 := min(startRect.Y, endRect.Y) + float64(b.originY)
	x1 := max(startRect.X+startRect.W, endRect.X+endRect.W) + float64(b.originX)
	y1 := max(startRect.Y+startRect.H, endRect.Y+endRect.H) + float64(b.originY)
	return geom.RectF{X: x0, Y: y0, W: max(x1-x0, 2), H: y1 - y0}, input.TextRange{Start: a, End: e}, true
}

// IndexForPoint implements input.TextInputClient using node-local DIP coordinates.
func (b *TextBuffer) IndexForPoint(x, y float64) (int, bool) {
	return b.IndexForLocalPoint(float32(x)-b.originX, float32(y)-b.originY), true
}

// LineBoxes returns logical-line accessibility bounding boxes in surface coordinates.
func (b *TextBuffer) LineBoxes(originX, originY float64) []input.AccessLineBox {
	ox := originX + float64(b.originX) - float64(b.scrollX)
	oy := originY + float64(b.originY) - float64(b.scrollY)
	if doc := b.usableDocLayout(); doc != nil && doc.ParagraphCount() > 0 {
		// Ensure the visible window and the caret's paragraph are shaped before
		// querying ParagraphY so Fenwick heights are consistent across all lines.
		doc.EnsureWindow(b.scrollY, b.scrollY+2000)
		if src := doc.Source(); src != nil {
			caretPara := src.ParagraphAtRune(b.UTF16ToRune(b.caret))
			doc.ParagraphLines(caretPara)
		}
		n := doc.ParagraphCount()
		out := make([]input.AccessLineBox, 0, n)
		fallbackW := float64(doc.Width())
		for p := 0; p < n; p++ {
			py := float64(doc.ParagraphY(p))
			if doc.ParagraphShaped(p) {
				lines := doc.ParagraphLines(p)
				if len(lines) > 0 {
					minX := float64(lines[0].X)
					minY := py + float64(lines[0].Y)
					maxX := float64(lines[0].X + lines[0].Width)
					maxY := py + float64(lines[0].Y + lines[0].Height)
					for _, ln := range lines[1:] {
						minX = min(minX, float64(ln.X))
						minY = min(minY, py+float64(ln.Y))
						maxX = max(maxX, float64(ln.X+ln.Width))
						maxY = max(maxY, py+float64(ln.Y+ln.Height))
					}
					out = append(out, input.AccessLineBox{
						Line: p,
						Bounds: geom.RectF{
							X: ox + minX,
							Y: oy + minY,
							W: max(maxX-minX, 0),
							H: max(maxY-minY, 0),
						},
					})
					continue
				}
			}
			ph := float64(doc.ParagraphHeight(p))
			pw := fallbackW
			if pw <= 0 {
				rStart, rEnd := doc.Source().ParagraphRuneRange(p)
				pw = float64(rEnd-rStart) * float64(b.effectiveCharAdvance())
			}
			out = append(out, input.AccessLineBox{
				Line: p,
				Bounds: geom.RectF{
					X: ox,
					Y: oy + py,
					W: max(pw, 0),
					H: max(ph, 0),
				},
			})
		}
		return out
	}
	if lay := b.usableLayout(); lay != nil && len(lay.Lines) > 0 {
		var out []input.AccessLineBox
		logical := 0
		hasCur := false
		var curMinX, curMinY, curMaxX, curMaxY float64
		flush := func() {
			if !hasCur {
				return
			}
			out = append(out, input.AccessLineBox{
				Line:  logical,
				Count: 0,
				Bounds: geom.RectF{
					X: ox + curMinX,
					Y: oy + curMinY,
					W: max(curMaxX-curMinX, 0),
					H: max(curMaxY-curMinY, 0),
				},
			})
			hasCur = false
		}
		for _, ln := range lay.Lines {
			lx0 := float64(ln.X)
			ly0 := float64(ln.Y)
			lx1 := float64(ln.X + ln.Width)
			ly1 := float64(ln.Y + ln.Height)
			if !hasCur {
				curMinX, curMinY, curMaxX, curMaxY = lx0, ly0, lx1, ly1
				hasCur = true
			} else {
				curMinX = min(curMinX, lx0)
				curMinY = min(curMinY, ly0)
				curMaxX = max(curMaxX, lx1)
				curMaxY = max(curMaxY, ly1)
			}
			if ln.End < len(lay.Runes) && lay.Runes[ln.End] == '\n' {
				flush()
				logical++
			}
		}
		flush()
		return out
	}

	starts := b.logicalLineStarts()
	lh := float64(b.effectiveLineHeight())
	adv := float64(b.effectiveCharAdvance())
	out := make([]input.AccessLineBox, len(starts))
	for i, ls := range starts {
		le := len(b.runes)
		if i+1 < len(starts) {
			le = starts[i+1] - 1
		}
		out[i] = input.AccessLineBox{
			Line:  i,
			Count: 0,
			Bounds: geom.RectF{
				X: ox,
				Y: oy + float64(i)*lh,
				W: float64(le-ls) * adv,
				H: lh,
			},
		}
	}
	return out
}
