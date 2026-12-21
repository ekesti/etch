package ui

import (
	"strings"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/rt/hit"
)

type TextSpan struct {
	Text                             string
	Color, Bg                        Color
	Font                             string
	FontSize, LetterSpacing          float32
	Weight                           int
	Italic, Underline, Strikethrough bool
	OnClick                          func(*InputEvent)
}

func RichText(c *Ctx, spans ...TextSpan) Node {
	var b strings.Builder
	for i := range spans {
		b.WriteString(spans[i].Text)
	}
	h := buildTextNode(c, b.String(), nil, TextStyle{})
	if h.id != 0 {
		if tx := h.c.v.nodeText(h.id); tx != nil {
			if tx.reusedPending {
				tx.spans = append(tx.spans[:0], spans...)
			} else if !textSpansVisualEqual(tx.spans, spans) {
				tx.spans, tx.layout, tx.dirty = append(tx.spans[:0], spans...), nil, true
				h.c.v.markNodeDirty(h.id, nodeDirtyLayout|nodeDirtySubtreeEmit)
			} else if len(spans) > 0 {
				tx.spans = append(tx.spans[:0], spans...)
			}
			for i := range spans {
				if spans[i].OnClick != nil {
					h.c.v.hdr(h.id).HitFlags |= uint16(hit.FlagPressable)
					break
				}
			}
		}
	}
	return h
}

func textSpansVisualEqual(a, b []TextSpan) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Text != y.Text || x.Color != y.Color || x.Bg != y.Bg || x.Font != y.Font || x.FontSize != y.FontSize ||
			x.Weight != y.Weight || x.Italic != y.Italic || x.LetterSpacing != y.LetterSpacing || x.Underline != y.Underline || x.Strikethrough != y.Strikethrough {
			return false
		}
	}
	return true
}

func (v *Root) dispatchRichTextSpanClick(id NodeID, ie *InputEvent) {
	if v == nil || ie == nil || !v.nodeAlive(id) || v.nodeText(id) == nil || v.nodeText(id).layout == nil {
		return
	}
	tx := v.nodeText(id)
	insets := v.nodeContentInsets(id, v.effectiveDir(id) == DirRTL)
	lx, ly := ie.LocalX-insets.Left, ie.LocalY-insets.Top
	var buf [16]text.Rect
	off := 0
	for i := range tx.spans {
		sp := &tx.spans[i]
		nRunes := utf8.RuneCountInString(sp.Text)
		start, end := off, off+nRunes
		off = end
		if sp.OnClick == nil || nRunes == 0 {
			continue
		}
		for _, r := range tx.layout.AppendSelection(buf[:0], start, end, false) {
			if lx >= r.X && lx <= r.X+r.W && ly >= r.Y && ly <= r.Y+r.H {
				sp.OnClick(ie)
				return
			}
		}
	}
}

func (h Node) TextStyle(s TextStyle) Node {
	return h.updateTextStyle(func(dst *TextStyle) {
		if envStyle := h.c.effectiveEnvTextStyle(true); envStyle != (TextStyle{}) {
			*dst = mergeTextStyleOver(envStyle, s)
		} else {
			*dst = s
		}
	})
}

func (h Node) updateTextStyle(fn func(*TextStyle)) Node {
	if h.id != 0 && h.c != nil && h.c.v != nil && fn != nil && h.c.v.hdr(h.id).Kind == nodeText {
		if tx := h.c.v.nodeText(h.id); tx != nil {
			s := tx.style
			fn(&s)
			if tx.style != s {
				tx.style = s
				if !tx.reusedPending {
					tx.layout, tx.dirty = nil, true
					h.c.v.markNodeDirty(h.id, nodeDirtyLayout)
				}
			}
		}
	}
	return h
}

func (h Node) FontSize(dp float32) Node {
	return h.updateTextStyle(func(s *TextStyle) { s.Size = dp })
}
func (h Node) Weight(weight int) Node {
	return h.updateTextStyle(func(s *TextStyle) { s.Weight = weight })
}
