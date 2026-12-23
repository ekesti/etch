package input

// InputComposition preserves the native end-preedit/commit ordering without
// owning text. Some input methods unmark before delivering their result.
type InputComposition struct{ pending *TextRange }

func (c *InputComposition) Reset() { c.pending = nil }
func (c *InputComposition) End(client TextInputClient) {
	if client == nil {
		c.pending = nil
		return
	}
	if r, ok := client.MarkedRange(); ok {
		c.pending = &r
	}
	client.UnmarkText()
}

// Cancel discards the marked text, for an input method that gives its
// composition up without emptying it first. The rest of the document,
// the selection included, stays as it is.
func (c *InputComposition) Cancel(client TextInputClient) {
	c.pending = nil
	if client == nil {
		return
	}
	if _, ok := client.MarkedRange(); ok {
		client.SetMarkedText(nil, "", TextRange{})
		client.UnmarkText()
	}
}
func (c *InputComposition) Replace(client TextInputClient, r *TextRange, text string) {
	if r == nil && c.pending != nil {
		r = c.pending
	}
	c.pending = nil
	if client == nil {
		return
	}
	client.ReplaceText(r, text)
}

// TextContext is a bounded window of a client document, with preedit removed
// as GTK and IMM32 surrounding-text protocols expect. Positions in Text are
// UTF-16 units; Range maps them back to the client's document.
type TextContext struct {
	Text       string
	Start, End int
	Caret      int
	Base       int
	mark       TextRange
	hasMark    bool
}

func ClientTextContext(client TextInputClient) TextContext {
	return ClientTextContextWindow(client, 1024, 1024)
}

// ClientTextContextWindow queries a bounded window around the active selection or composition.
func ClientTextContextWindow(client TextInputClient, before, after int) TextContext {
	sel := client.Selection()
	r := NormalizeTextRange(sel.Range)
	mark, marked := client.MarkedRange()
	if marked {
		mark = NormalizeTextRange(mark)
		r.Start, r.End = min(r.Start, mark.Start), max(r.End, mark.End)
	}
	// A selection may cover a huge document. Query a bounded window around
	// its active end; full text remains available through TextForRange.
	caret := max(0, sel.Caret())
	endAnchor := caret
	if marked {
		caret = mark.Start
		endAnchor = mark.End
	}
	wanted := TextRange{Start: max(0, caret-max(0, before)), End: endAnchor + max(0, after)}
	if marked {
		wanted.Start, wanted.End = min(wanted.Start, mark.Start), max(wanted.End, mark.End)
	}
	text, actual := client.TextForRange(wanted)
	actual = NormalizeTextRange(actual)
	c := TextContext{Text: text, Base: actual.Start, mark: mark, hasMark: marked && mark.Start >= actual.Start && mark.End <= actual.End}
	if c.hasMark {
		a, z := UTF16ByteOffset(text, mark.Start-actual.Start), UTF16ByteOffset(text, mark.End-actual.Start)
		c.Text = text[:a] + text[z:]
	}
	local := func(i int) int {
		if c.hasMark {
			if i >= mark.End {
				i -= mark.End - mark.Start
			} else if i > mark.Start {
				i = mark.Start
			}
		}
		return max(0, min(i-c.Base, UTF16Len(c.Text)))
	}
	c.Start, c.End = local(r.Start), local(r.End)
	c.Caret = local(sel.Caret())
	if marked {
		c.Start, c.End = local(mark.Start), local(mark.Start)
		c.Caret = c.Start
	}
	return c
}

// Range maps a range of the surrounding text to the actual document. A
// collapsed position at preedit stays collapsed; an explicit range crossing
// it includes preedit, so replacement remains one client operation.
func (c TextContext) Range(r TextRange) TextRange {
	r = NormalizeTextRange(r)
	n := UTF16Len(c.Text)
	r.Start, r.End = min(r.Start, n)+c.Base, min(r.End, n)+c.Base
	if c.hasMark {
		if r.Start > c.mark.Start {
			r.Start += c.mark.End - c.mark.Start
		}
		if r.End > c.mark.Start {
			r.End += c.mark.End - c.mark.Start
		}
	}
	return r
}

// DeleteRange maps GTK character offsets around the selection's end, rather
// than confusing Unicode characters with UTF-16 or UTF-8 offsets.
func (c TextContext) DeleteRange(offset, count int) TextRange {
	caretByte := UTF16ByteOffset(c.Text, c.Caret)
	caretRune := len([]rune(c.Text[:caretByte]))
	runes := []rune(c.Text)
	a := max(0, min(caretRune+offset, len(runes)))
	z := max(a, min(a+max(count, 0), len(runes)))
	return c.Range(TextRange{Start: UTF16Len(string(runes[:a])), End: UTF16Len(string(runes[:z]))})
}

// ClientDeleteRange can query beyond the usual surrounding window when an
// input method asks to replace more text. GTK offsets count Unicode runes.
func ClientDeleteRange(client TextInputClient, offset, count int) TextRange {
	before, after := max(0, -offset)*2, max(0, offset+max(count, 0))*2
	return ClientTextContextWindow(client, before, after).DeleteRange(offset, count)
}
