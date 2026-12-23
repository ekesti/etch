package ui

import (
	"unicode"

	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/sys/clipboard"
	"ekesti.dev/etch/sys/input"
)

var defaultSelectionColor = RGBA(0.24, 0.52, 0.96, 0.35)

type SelectableOpts struct {
	SelectionColor Color
	OnCopy         func(selected string)
	WriteClipboard func(string)
}

func chainInputCB(slot *func(*InputEvent), fn func(*InputEvent)) {
	*slot = chainInputEvent(*slot, fn)
}

type selectableState struct {
	anchor   int
	dragging bool
}

func (h Node) Selectable(opts ...SelectableOpts) Node {
	if !h.ok() {
		return h
	}
	v := h.c.v
	var o SelectableOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	selCol := defaultSelectionColor
	if o.SelectionColor != (Color{}) {
		selCol = o.SelectionColor
	}
	applySelectableMeta := func(tid NodeID) {
		if tid == 0 {
			return
		}
		if tx := v.nodeText(tid); tx != nil {
			tx.selectable = true
			tx.selColor = selCol
		}
	}
	if textID := v.findSelectableTextNode(h.id); textID != 0 {
		applySelectableMeta(textID)
	}
	h = h.Cursor(input.CursorText).Focusable()
	in := v.ensureInteract(h.id)
	var selState *selectableState
	Key(h.c, h.Key(), func() { selState = Use[selectableState](h.c) })
	in.input.Opaque, in.hasInput = true, true
	v.hdr(h.id).HitFlags |= uint16(hit.FlagOpaque | hit.FlagPressable)

	resolveTextID := func() NodeID {
		tid := v.findSelectableTextNode(h.id)
		applySelectableMeta(tid)
		return tid
	}

	endDrag := func(ev *InputEvent) {
		if selState.dragging {
			selState.dragging = false
			ev.ReleaseCapture()
		}
	}
	chainInputCB(&in.input.OnPointerDown, func(ev *InputEvent) {
		if ev.Button != 0 {
			return
		}
		textID := resolveTextID()
		if textID == 0 {
			return
		}
		pos, ok := textRuneAtEventPoint(v, textID, h.id, ev)
		if !ok {
			return
		}
		v.setFocusedNode(h.id, FocusOpts{PreventScroll: true}, false)
		runes := []rune(textStringOf(v, textID))
		if selState.dragging = ev.Clicks < 2; ev.Clicks >= 3 {
			setNodeSelectionRange(v, textID, 0, len(runes))
		} else if ev.Clicks == 2 {
			s, e := wordRangeAt(runes, pos)
			setNodeSelectionRange(v, textID, s, e)
		} else {
			selState.anchor = pos
			setNodeSelectionRange(v, textID, pos, pos)
			ev.SetCapture()
		}
		ev.PreventDefault()
	})
	chainInputCB(&in.input.OnPointerMove, func(ev *InputEvent) {
		if !selState.dragging {
			return
		}
		textID := resolveTextID()
		if textID == 0 {
			return
		}
		if pos, ok := textRuneAtEventPoint(v, textID, h.id, ev); ok {
			setNodeSelectionRange(v, textID, selState.anchor, pos)
		}
	})
	chainInputCB(&in.input.OnPointerUp, endDrag)
	chainInputCB(&in.input.OnPointerCancel, endDrag)
	chainInputCB(&in.input.OnKeyDown, func(ev *InputEvent) {
		if ev == nil || ev.Handled() || ev.Mods&input.ModPrimary == 0 {
			return
		}
		textID := resolveTextID()
		if textID == 0 {
			return
		}
		if ev.Key == input.KeyA {
			setNodeSelectionRange(v, textID, 0, len([]rune(textStringOf(v, textID))))
			ev.PreventDefault()
		} else if ev.Key == input.KeyC {
			if sel := selectedTextString(v, textID); sel != "" {
				if o.WriteClipboard != nil {
					o.WriteClipboard(sel)
				} else {
					func() { defer func() { _ = recover() }(); clipboard.WriteText(sel) }()
				}
				if o.OnCopy != nil {
					o.OnCopy(sel)
				}
				ev.PreventDefault()
			}
		}
	})
	return h
}

func (v *Root) findSelectableTextNode(root NodeID) NodeID {
	if !v.nodeAlive(root) {
		return 0
	}
	if v.hdr(root).Kind == nodeText {
		return root
	}
	for c := v.hdr(root).FirstChild; c != 0; c = v.hdr(c).NextSibling {
		if found := v.findSelectableTextNode(c); found != 0 {
			return found
		}
	}
	return 0
}

func setNodeSelectionRange(v *Root, textID NodeID, start, end int) {
	tx := v.nodeText(textID)
	if tx == nil {
		return
	}
	if start > end {
		start, end = end, start
	}
	if hasSel := end > start; tx.selStart != start || tx.selEnd != end || tx.hasSel != hasSel {
		if tx.doc != nil && tx.hasSel != hasSel {
			v.nonLeafEmitDirty = true
		}
		tx.selStart, tx.selEnd, tx.hasSel = start, end, hasSel
		v.markNodeDirty(textID, nodeDirtySubtreeEmit)
		v.markEmitDirty()
	}
}

func textStringOf(v *Root, textID NodeID) string {
	tx := v.nodeText(textID)
	if tx == nil {
		return ""
	}
	if tx.src != nil {
		return tx.src.String()
	}
	return tx.str
}

func selectedTextString(v *Root, textID NodeID) string {
	tx := v.nodeText(textID)
	if tx == nil || !tx.hasSel || tx.selEnd <= tx.selStart {
		return ""
	}
	runes := []rune(textStringOf(v, textID))
	if s, e := max(0, tx.selStart), min(len(runes), tx.selEnd); e > s {
		return string(runes[s:e])
	}
	return ""
}

func textRuneAtEventPoint(v *Root, textID, eventNodeID NodeID, ev *InputEvent) (int, bool) {
	tx := v.nodeText(textID)
	if !v.nodeAlive(textID) || tx == nil || (tx.doc == nil && tx.layout == nil) {
		return 0, false
	}
	lx, ly := ev.LocalX, ev.LocalY
	if eventNodeID != textID {
		lx, ly = v.nodeLocalCoords(textID, ev.WindowX, ev.WindowY)
	}
	insets := v.nodeContentInsets(textID, v.effectiveDir(textID) == DirRTL)
	if tx.doc != nil {
		return tx.doc.PositionAt(lx-insets.Left, ly-insets.Top).Index, true
	}
	return tx.layout.PositionAt(lx-insets.Left, ly-insets.Top).Index, true
}

func wordRangeAt(runes []rune, idx int) (int, int) {
	if len(runes) == 0 {
		return 0, 0
	}
	idx = max(0, min(len(runes)-1, idx))
	isWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	pred := isWord
	if !isWord(runes[idx]) {
		if idx > 0 && isWord(runes[idx-1]) {
			idx--
		} else if unicode.IsSpace(runes[idx]) {
			pred = unicode.IsSpace
		} else {
			return idx, idx + 1
		}
	}
	s, e := idx, idx+1
	for s > 0 && pred(runes[s-1]) {
		s--
	}
	for e < len(runes) && pred(runes[e]) {
		e++
	}
	return s, e
}
