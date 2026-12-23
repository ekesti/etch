package text

import (
	"slices"
	"strings"
	"unicode/utf8"
)

func sameIncrementalShapeParams(a, b Params) bool {
	a.Text, b.Text = "", ""
	a.Spans, b.Spans = nil, nil
	return a.Equal(b)
}

func commonSpanPrefixSuffix(a, b []Span, na, nb int) (head, tail int) {
	if len(a) == 0 && len(b) == 0 {
		return na, na
	}
	at := func(spans []Span, n, pos int) (Span, int) {
		i := spanIndex(spans, pos)
		if i == len(spans) {
			return Span{}, n - pos
		}
		sp := spans[i]
		left := sp.End - pos
		sp.End = 0
		return sp, left
	}
	atRev := func(spans []Span, pos int) (Span, int) {
		i := spanIndex(spans, pos)
		if i == len(spans) {
			last := 0
			if len(spans) > 0 {
				last = spans[len(spans)-1].End
			}
			return Span{}, pos - last + 1
		}
		sp := spans[i]
		start := 0
		if i > 0 {
			start = spans[i-1].End
		}
		sp.End = 0
		return sp, pos - start + 1
	}
	n := min(na, nb)
	for head < n {
		sa, la := at(a, na, head)
		sb, lb := at(b, nb, head)
		if sa != sb {
			break
		}
		step := max(min(la, lb), 1)
		head += step
		// Splitting or merging adjacent identical padded spans changes pad edges.
		if (sa.PaddingX > 0 || sa.PaddingStart > 0) && la != lb {
			break
		}
	}
	head = min(head, n)
	rem := n - head
	for tail < rem {
		sa, la := atRev(a, na-1-tail)
		sb, lb := atRev(b, nb-1-tail)
		if sa != sb {
			break
		}
		step := max(min(la, lb), 1)
		tail += step
		if (sa.PaddingX > 0 || sa.PaddingStart > 0) && la != lb {
			break
		}
	}
	tail = min(tail, rem)
	return head, tail
}

func findLineByStart(lines []Line, target int) int {
	idx, _ := slices.BinarySearchFunc(lines, target, func(l Line, target int) int {
		if l.Start < target {
			return -1
		}
		return 1
	})
	return idx
}

// layoutIncremental reuses unchanged '\n'-delimited prefix and suffix paragraphs
// from prev when p edits only a localized subset of paragraphs under matching
// style/width/alignment rules.
func (s *System) layoutIncremental(prev *Layout, p Params) *cached {
	if prev == nil || prev.gen != s.gen || len(prev.Lines) <= 1 || len(prev.Runes) == 0 ||
		p.MaxLines > 0 || prev.Truncated || !sameIncrementalShapeParams(prev.Params, p) {
		return nil
	}
	if p.Width <= 0 && p.Align != Left && p.Align != Start {
		return nil
	}
	if p.Width <= 0 && p.Align == Start {
		for i := range prev.Lines {
			if prev.Lines[i].RTL {
				return nil
			}
		}
	}
	oldStr := prev.Params.Text
	newStr := p.Text
	if oldStr == newStr && slices.Equal(prev.Params.Spans, p.Spans) {
		return nil
	}
	if !strings.ContainsRune(oldStr, '\n') || !strings.ContainsRune(newStr, '\n') {
		return nil
	}
	if !prev.validUTF8 && len(oldStr) != 0 && !utf8.ValidString(oldStr) {
		return nil
	}

	nb := min(len(oldStr), len(newStr))
	hb := 0
	for hb+8 <= nb && oldStr[hb:hb+8] == newStr[hb:hb+8] {
		hb += 8
	}
	for hb < nb && oldStr[hb] == newStr[hb] {
		hb++
	}
	midStartByte := hb
	for midStartByte > 0 && oldStr[midStartByte-1] != '\n' {
		midStartByte--
	}

	sb := 0
	rem := nb - midStartByte
	endO, endN := len(oldStr), len(newStr)
	for sb+8 <= rem && oldStr[endO-sb-8:endO-sb] == newStr[endN-sb-8:endN-sb] {
		sb += 8
	}
	for sb < rem && oldStr[endO-1-sb] == newStr[endN-1-sb] {
		sb++
	}
	oldUnchangedByte := len(oldStr) - sb
	oldTailByte := len(oldStr)
	for pos := oldUnchangedByte; pos < len(oldStr); pos++ {
		if oldStr[pos] == '\n' {
			if pos+1 < len(oldStr) {
				oldTailByte = pos + 1
			}
			break
		}
	}
	tailBytes := len(oldStr) - oldTailByte
	newTailByte := len(newStr) - tailBytes
	if newTailByte < midStartByte || oldTailByte < midStartByte {
		return nil
	}
	if prev.validUTF8 {
		if newTailByte > midStartByte && !utf8.ValidString(newStr[midStartByte:newTailByte]) {
			return nil
		}
	} else if !utf8.ValidString(newStr) {
		return nil
	}

	midStart := 0
	if midStartByte > 0 {
		midStart = utf8.RuneCountInString(oldStr[:midStartByte])
	}
	if midStart > len(prev.Runes) || (midStart > 0 && prev.Runes[midStart-1] != '\n') {
		return nil
	}
	tailRunes := 0
	if tailBytes > 0 {
		tailRunes = utf8.RuneCountInString(oldStr[oldTailByte:])
	}
	oldTailStart := len(prev.Runes) - tailRunes
	if tailRunes > 0 && (oldTailStart <= midStart || oldTailStart >= len(prev.Runes) || prev.Runes[oldTailStart-1] != '\n') {
		oldTailStart = len(prev.Runes)
		tailRunes = 0
		oldTailByte = len(oldStr)
		newTailByte = len(newStr)
		tailBytes = 0
	}

	midRunes := []rune(newStr[midStartByte:newTailByte])
	newRunes := make([]rune, midStart+len(midRunes)+tailRunes)
	copy(newRunes[:midStart], prev.Runes[:midStart])
	copy(newRunes[midStart:], midRunes)
	copy(newRunes[midStart+len(midRunes):], prev.Runes[oldTailStart:])
	newTailStart := midStart + len(midRunes)

	oldSpans, newSpans := prev.Params.Spans, p.Spans
	if len(oldSpans) > 0 || len(newSpans) > 0 {
		sHead, sTail := commonSpanPrefixSuffix(oldSpans, newSpans, len(prev.Runes), len(newRunes))
		for midStart > sHead {
			midStart--
			for midStart > 0 && prev.Runes[midStart-1] != '\n' {
				midStart--
			}
		}
		if tailRunes > 0 {
			minOldTail := len(prev.Runes) - sTail
			for oldTailStart < minOldTail || oldTailStart <= midStart {
				for oldTailStart < len(prev.Runes) && prev.Runes[oldTailStart-1] != '\n' {
					oldTailStart++
				}
				if oldTailStart >= minOldTail && oldTailStart > midStart {
					break
				}
				oldTailStart++
				if oldTailStart >= len(prev.Runes) {
					break
				}
			}
			if oldTailStart >= len(prev.Runes) || prev.Runes[oldTailStart-1] != '\n' {
				oldTailStart = len(prev.Runes)
				tailRunes = 0
			} else {
				tailRunes = len(prev.Runes) - oldTailStart
			}
			newTailStart = len(newRunes) - tailRunes
		}
	}

	prefixLineEnd := 0
	if midStart > 0 {
		prefixLineEnd = findLineByStart(prev.Lines, midStart)
		if prefixLineEnd == 0 || prev.Lines[prefixLineEnd-1].End != midStart-1 {
			return nil
		}
	}

	suffixLineStart := len(prev.Lines)
	hasSuffix := tailRunes > 0 && oldTailStart > midStart
	if hasSuffix {
		suffixLineStart = findLineByStart(prev.Lines, oldTailStart)
		if suffixLineStart <= prefixLineEnd || suffixLineStart >= len(prev.Lines) || prev.Lines[suffixLineStart].Start != oldTailStart {
			hasSuffix = false
			suffixLineStart = len(prev.Lines)
		}
	}
	if prefixLineEnd == 0 && !hasSuffix {
		return nil
	}

	eng := s.engine()
	if eng == nil {
		return nil
	}
	s.made++
	eng.resetScratch()
	m := metricsOf(s.font(p.Style), p.Style)

	workP := p
	if workP.Style.Lang == "" {
		workP.Style.Lang = s.lang
	}
	if workP.Style.TabSize > 0 && strings.ContainsRune(p.Text, '\t') {
		workP.Style.tabStop = s.tabStop(workP.Style)
	}

	c := &cached{layout: Layout{Params: p, Runes: newRunes, gen: s.gen, validUTF8: true}}
	l := &c.layout
	lines := make([]Line, 0, prefixLineEnd+max(len(prev.Lines)-suffixLineStart, 0)+8)

	var y float32
	if prefixLineEnd > 0 {
		lines = append(lines, prev.Lines[:prefixLineEnd]...)
		for i := range lines {
			lines[i].edit = nil
		}
		lastPre := &lines[prefixLineEnd-1]
		y = lastPre.Y + lastPre.Height
	}

	midFirstLine := len(lines)
	if hasSuffix {
		midEnd := newTailStart - 1
		for start := midStart; start <= midEnd; {
			end := start
			for end < midEnd && newRunes[end] != '\n' {
				end++
			}
			lines, _ = s.paragraph(lines, workP, newSpans, newRunes, start, end, 0, true, m, &y)
			start = end + 1
		}
	} else {
		for start := midStart; start <= len(newRunes); {
			end := start
			for end < len(newRunes) && newRunes[end] != '\n' {
				end++
			}
			lines, _ = s.paragraph(lines, workP, newSpans, newRunes, start, end, 0, end < len(newRunes), m, &y)
			start = end + 1
		}
	}
	midLastLine := len(lines)

	indent := max(workP.Indent, 0)
	if midFirstLine == 0 && len(lines) > 0 {
		l.Width = max(l.Width, lines[0].Width+indent)
	}
	for i := 0; i < prefixLineEnd; i++ {
		w := lines[i].Width
		if i == 0 {
			w += indent
		}
		l.Width = max(l.Width, w)
	}
	for i := midFirstLine; i < midLastLine; i++ {
		w := lines[i].Width
		if i == 0 {
			w += indent
		}
		l.Width = max(l.Width, w)
		if p.Width <= 0 && workP.Align == Start && lines[i].RTL {
			// Fallback if middle paragraphs introduced RTL under unconstrained Start alignment.
			return s.layout(p)
		}
	}

	box := l.Width
	if workP.Width > 0 {
		box = workP.Width
	}
	justify := workP.Justify && workP.Width > 0 && !workP.NoWrap
	for i := midFirstLine; i < midLastLine; i++ {
		line := &lines[i]
		last := line.End == len(newRunes) || newRunes[line.End] == '\n'
		if alignLine(line, newRunes, workP, i, box, indent, justify, last) {
			w := line.Width
			if i == 0 {
				w += indent
			}
			l.Width = max(l.Width, w)
		}
	}

	if hasSuffix {
		suffix := prev.Lines[suffixLineStart:]
		dRunes := newTailStart - oldTailStart
		dy := y - suffix[0].Y
		for i := range suffix {
			sl := suffix[i]
			sl.edit = nil
			sl.Start += dRunes
			sl.End += dRunes
			sl.Y += dy
			sl.Baseline += dy
			sl.GlyphYOffset += dy
			sl.GlyphClusterOffset += dRunes
			l.Width = max(l.Width, sl.Width)
			y = sl.Y + sl.Height
			lines = append(lines, sl)
		}
	}

	// Touch font residency timestamps once per distinct layout font instead of
	// rescanning every glyph across untouched prefix/suffix paragraphs.
	fonts := slices.Clone(prev.fonts)
	if len(fonts) == 0 && len(prev.Lines) > 0 {
		fonts = appendLineFonts(fonts, prev.Lines)
	}
	fonts = appendLineFonts(fonts, lines[midFirstLine:midLastLine])
	s.touchLayoutFonts(fonts)
	l.fonts = fonts

	l.Lines = lines
	l.Height = y
	return c
}
