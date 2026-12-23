//go:build linux && !android && (amd64 || arm64)

package text

func (e *pangoEngine) shapeWindows(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	e.frame++
	key := makeLongCacheKey(style, width, rtl, wholeWords)
	var out []shapedLine
	base := 0
	var rest func(int) []shapedLine
	delta := 0
	if last := findLongEntry(e.long, key, e.frame); last != nil {
		delta = len(text) - len(last.text)
		var head []shapedLine
		head, base, rest = last.reuse(text, spans)
		out = make([]shapedLine, 0, len(last.lines)+8)
		out = append(out, head...)
	}

	size := longWindowRunes
windows:
	for base < len(text) {
		end := min(len(text), base+size)
		win := e.layoutLines(text[base:end], style, spansIn(spans, base, end), width, rtl, wholeWords, nil)
		if len(win) == 0 {
			break
		}
		offsetLines(win, base)
		if end < len(text) && len(win) == 1 {
			size *= 2
			continue
		}
		keepCount := len(win)
		if end < len(text) && keepCount > 1 {
			// Drop the trailing line in this slice in case the window cut a wrap point.
			keepCount--
		}
		kept := win[:keepCount]
		if kept[len(kept)-1].end <= base {
			if end < len(text) {
				size *= 2
				continue
			}
			break
		}
		appendCloneShapedLines(&out, kept, 0)
		base = kept[len(kept)-1].end
		size = longWindowRunes

		if rest != nil {
			for i := range kept {
				if was := rest(kept[i].end); was != nil {
					out = out[:len(out)-(len(kept)-1-i)]
					if delta == 0 {
						out = append(out, was...)
					} else {
						appendCloneShapedLines(&out, was, delta)
					}
					base = len(text)
					break windows
				}
			}
		}
	}

	if len(out) == 0 || base < len(text) {
		out = e.layoutLines(text, style, spans, width, rtl, wholeWords, nil)
		e.long = keepLongEntry(e.long, cloneLongResult(out, text, spans, key), e.frame)
		return out
	}
	e.long = keepLongEntry(e.long, makeLongEntryOwned(out, text, spans, key), e.frame)
	return e.cloneShapedLines(out)
}

func (e *pangoEngine) endFrame() {
	e.frame++
	for k, t := range e.wholes {
		if e.frame-t.used > keptWholeFrames {
			delete(e.wholes, k)
		}
	}
	e.long = pruneLongEntries(e.long, e.frame, keptWholeFrames)
}

func (e *pangoEngine) releaseShaping() {
	clear(e.wholes)
	e.long = nil
	e.utf8Buf = nil
	e.utf8Index = nil
	e.resetLayout()
}
