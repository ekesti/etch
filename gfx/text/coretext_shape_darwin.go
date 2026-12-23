//go:build darwin

package text

import (
	"runtime"
	"slices"
	"unsafe"
)

// styleSpans returns a copy of the attributed string of text, of style,
// with the font and tracking of each span over its runes, owned.
func (e *coreText) styleSpans(attributed uintptr, style Style, spans []Span, text []rune) uintptr {
	styled := cfAttributedMutable(0, 0, attributed)
	// The UTF-16 code unit of each rune.
	e.at = slices.Grow(e.at[:0], len(text)+1)[:len(text)+1]
	at := e.at
	at[0] = 0
	for i, r := range text {
		at[i+1] = at[i] + 1
		if r >= 0x10000 {
			at[i+1]++
		}
	}
	objects := 0
	for i, sp := range spans {
		if sp.ObjectWidth > 0 {
			start := 0
			if i > 0 {
				start = spans[i-1].End
			}
			objects += max(min(sp.End, len(text))-start, 0)
		}
	}
	e.delegates.reset(objects)
	objects = 0
	from := 0
	for _, sp := range spans {
		to := max(from, min(sp.End, len(text)))
		r := cfRange{at[from], at[to] - at[from]}
		start := from
		from = to
		if r.length == 0 {
			continue
		}
		if sp.ObjectWidth > 0 {
			// Each rune is an object of its own: a run Core Text sizes by
			// its delegate.
			for k := start; k < to; k++ {
				if d := e.delegates.delegate(objects, sp.ObjectWidth, sp.ObjectHeight, sp.ObjectDescent); d != 0 {
					cfAttributedSet(styled, cfRange{at[k], at[k+1] - at[k]}, runDelegate.attribute, d)
					cfRelease(d)
				}
				objects++
			}
		}
		s := sp.style(style)
		if font := e.ctFont(s); font != 0 {
			cfAttributedSet(styled, r, ct.fontAttributeName, font)
		}
		if s.Italic && !style.Italic {
			cfAttributedSet(styled, r, e.italic, e.italic)
		} else if !s.Italic && style.Italic {
			cfAttributedSet(styled, r, e.italic, e.upright)
		}
		if s.LetterSpacing != style.LetterSpacing && ct.trackingName != 0 {
			tracking := cfFloat(float64(s.LetterSpacing))
			cfAttributedSet(styled, r, ct.trackingName, tracking)
			cfRelease(tracking)
		}
		if sp.Features != "" && ct.kernName != 0 {
			if noKerning(sp.Features) {
				zero := cfFloat(0)
				cfAttributedSet(styled, r, ct.kernName, zero)
				cfRelease(zero)
			} else if noKerning(style.Features) && ctSym.attributedRemove != 0 {
				cfAttributedRemove(styled, r, ct.kernName)
			}
		}
		if s.Lang != style.Lang && s.Lang != "" && ct.languageName != 0 {
			tag := cfString(s.Lang)
			cfAttributedSet(styled, r, ct.languageName, tag)
			cfRelease(tag)
		}
	}
	return styled
}

func (e *coreText) runItalic(attrs uintptr, base bool) bool {
	switch cfDictionaryGetValue(attrs, e.italic) {
	case e.italic:
		return true
	case e.upright:
		return false
	default:
		return base
	}
}

func (e *coreText) shape(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	if lines := e.shapeNumber(text, style, spans, width, rtl); lines != nil {
		return lines
	}
	if lines := e.shapeSimpleRun(text, style, spans, width, rtl); lines != nil {
		return lines
	}
	if lines := e.shapeCachedSegments(text, style, spans, width, rtl, wholeWords); lines != nil {
		return lines
	}
	return e.shapeText(text, style, spans, width, rtl, wholeWords)
}

// shapeText has Core Text shape text.
func (e *coreText) shapeText(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	font := e.ctFont(style)
	if font == 0 || len(text) == 0 {
		return nil
	}
	// Retain font across shapeText so a mid-call e.forgetPrimary() triggered
	// while resolving span fonts cannot release font while it is still in use.
	cfRetain(font)
	defer cfRelease(font)
	if len(spans) > 0 {
		// After the typesetter and its lines are released, deferred
		// below.
		defer e.delegates.done()
	}
	lang := style.Lang
	if ct.languageName == 0 || !languageShapes(text, lang) {
		lang = ""
	}
	if width <= 0 {
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
		attributed := e.newAttributed(font, e.u16, text, style, spans, rtl, lang)
		if attributed == 0 {
			return nil
		}
		line := ctLineCreate(attributed)
		cfRelease(attributed)
		if line == 0 {
			return nil
		}
		mark := len(e.lines)
		lines := e.addLine(mark, e.line(line, e.index, len(e.u16), style.Italic))
		cfRelease(line)
		return lines
	}
	// A typesetter holds the shaping of its text, whatever the width, so a
	// text wrapped again at another width needs only new line breaks.
	// Keeping it is for text wrapping: a line that does not wrap has one
	// layout, and the text of a list or a dashboard comes and goes.
	//
	// A long text is typeset a window at a time (typesetWindows), and not
	// kept.
	long := width > 0 && len(text) > typesetLong
	keep := width > 0 && len(spans) == 0 && style.tabStop <= 0 && !long
	var key typesetterKey
	var kept *keptTypesetter
	var typesetter uintptr
	if keep {
		key = typesetterKey{font, rtl, lang, style.LetterSpacing, noKerning(style.Features), textHash(e.textSeed, text)}
		// Texts of one hash are rare: one takes the other's place.
		if t, ok := e.typesetters[key]; ok {
			if slices.Equal(t.text, text) {
				t.used = e.frame
				kept, typesetter = t, t.typesetter
			} else {
				e.dropTypesetter(key, t)
			}
		}
	}
	var attributed uintptr
	if long {
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
		if attributed = e.newAttributed(font, e.u16, text, style, spans, rtl, lang); attributed == 0 {
			return nil
		}
		defer cfRelease(attributed)
	} else if kept == nil {
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
		typesetter = e.newTypesetter(font, e.u16, text, style, spans, rtl, lang)
		if typesetter == 0 {
			return nil
		}
		if keep {
			if len(e.typesetters) >= 512 {
				for k, old := range e.typesetters {
					e.dropTypesetter(k, old)
					if len(e.typesetters) < 512 {
						break
					}
				}
			}
			// The font's address is in the key: held, no other font takes it.
			kept = &keptTypesetter{typesetter: typesetter, font: cfRetain(font), used: e.frame, text: slices.Clone(text), latin: plainLatin(text)}
			e.typesetters[key] = kept
		} else {
			defer cfRelease(typesetter)
		}
	}
	if kept != nil {
		if kept.latin && !wholeWords && !rtl && lang == "" && style.LetterSpacing == 0 && style.Features == "" {
			if lines := e.wrapKept(kept, text, style, width); lines != nil {
				return lines
			}
		}
		e.u16, e.index = appendUTF16(e.u16[:0], e.index[:0], text)
	}
	u16, index := e.u16, e.index
	n := len(u16)
	var breaks []bool
	keepWords := false
	if width > 0 && (wholeWords || keepsAnyWords(style.Lang, spans)) {
		e.breaks = lineBreaks(&e.seg, e.breaks, text)
		keepWords = keepWordsWhole(e.breaks, text, style.Lang, spans)
		if wholeWords || keepWords {
			breaks = e.breaks
		}
	}
	if long {
		key := longKey{
			family: style.Family, size: style.FontSize(), weight: style.weight(),
			rtl: rtl, italic: style.Italic, noKern: noKerning(style.Features), lang: lang, features: style.Features,
			spacing: style.LetterSpacing, tabStop: style.tabStop, width: width, wholeWords: wholeWords, keepWords: keepWords,
		}
		return e.typesetWindows(key, text, spans, attributed, n, width, breaks, wholeWords, keepWords, index, style.Italic)
	}
	return e.typesetLines(typesetter, n, width, breaks, wholeWords, keepWords, index, style.Italic)
}

const (
	// typesetLong is how many runes a text holds before it is typeset a
	// window at a time: Core Text finds a line break in time that grows with
	// where the line starts, so a whole long text takes time growing with
	// its square, and past about 10k UTF-16 units it shapes the text apart
	// from how it shapes a shorter one.
	typesetLong = 8192
	// typesetWindow is how many UTF-16 units a window of a long text holds.
	typesetWindow = 1024
)

// typesetWindows typesets a long text's lines as typesetLines does, in
// windows of typesetWindow from where a line starts: each window's lines but
// the one it cuts are kept, and the next window starts where they end. A
// line longer than a window takes a window twice as long. What of the
// lines last typeset under key the change leaves is taken (long_darwin.go).
func (e *coreText) typesetWindows(key longKey, text []rune, spans []Span, attributed uintptr, n int, width float32, breaks []bool, wholeWords, keepWords bool, index []int, italic bool) []shapedLine {
	var lines, head, laid, was []shapedLine
	mark := len(e.lines)
	base := 0
	var rest func(int) []shapedLine
	delta := 0
	last := e.lastLong(key)
	estGlyphs := max(len(text), 256)
	estRuns := max(len(text)/32, 32)
	estLines := estRuns
	if last != nil {
		estLines = len(last.lines) + 8
		estRuns = 8
		for _, sl := range last.lines {
			estRuns += len(sl.runs)
		}
		var from int
		delta = len(text) - len(last.text)
		head, from, rest = last.reuse(text, spans)
		e.reserve(estGlyphs, estRuns, estLines)
		lines = e.scratchLines(mark, head, 0)
		base = from
		for _, r := range text[:from] {
			if r >= 0x10000 {
				base++
			}
		}
	} else {
		e.reserve(estGlyphs, estRuns, estLines)
	}
	size := typesetWindow
windows:
	for base < n {
		end := min(n, base+size)
		sub := cfAttributedSubstring(0, attributed, cfRange{base, end - base})
		typesetter := ctTypesetterCreate(sub)
		cfRelease(sub)
		if typesetter == 0 {
			return lines
		}
		start := base
		for start < end {
			count := lineCount(typesetter, base, start, end, width, breaks, wholeWords, keepWords, index)
			if end < n && start+count >= end {
				// The window may cut the line: the next one lays it.
				break
			}
			line := ctTypesetterCreateLine(typesetter, cfRange{start - base, count})
			if line == 0 {
				cfRelease(typesetter)
				return lines
			}
			sl := e.line(line, index[base:], n-base, italic)
			cfRelease(line)
			lines = e.addLine(mark, sl)
			laid = append(laid, sl)
			start += count
			if rest != nil {
				if was = rest(sl.end); was != nil {
					lines = e.scratchLines(mark, was, delta)
					cfRelease(typesetter)
					break windows
				}
			}
		}
		cfRelease(typesetter)
		if start == base {
			size *= 2
			continue
		}
		base, size = start, typesetWindow
	}
	e.keepLong(&longText{key: key, text: slices.Clone(text), spans: slices.Clone(spans), lines: ownLongLines(
		shiftedLines{head, 0},
		shiftedLines{laid, 0},
		shiftedLines{was, delta},
	)})
	return lines
}

// lineCount is how many of the n UTF-16 units of a text from start Core Text
// puts on a line of width, with typesetter holding the text from base: as
// typesetLines tells, moved to one of breaks when given.
func lineCount(typesetter uintptr, base, start, n int, width float32, breaks []bool, wholeWords, keepWords bool, index []int) int {
	count := n - start
	if width > 0 {
		// A width measured by Layout sums advances in float32, which
		// may round below Core Text's own line width and wrap the
		// last word; allow a 1/1024 point, as Pango's units do.
		count = max(ctSuggestLineBreak(typesetter, start-base, float64(width)+1.0/1024), 1)
		// Core Text breaks a Korean word, and a word that does not
		// fit a line: the line ends at the last break before it, or
		// a whole word carries on to the next break instead.
		if end := min(start+count, n); breaks != nil && end < n && !breakAt(breaks, index, end) {
			back := end
			for keepWords && back > start && !breakAt(breaks, index, back) {
				back--
			}
			switch {
			case keepWords && back > start:
				end = back
			case wholeWords:
				for end < n && !breakAt(breaks, index, end) {
					end++
				}
			}
			count = end - start
		}
	}
	return count
}

// typesetLines has Core Text break a typesetter's text of n UTF-16 units into
// lines, and shape them. Where Core Text breaks a line elsewhere than at one
// of breaks, when given, the line goes back to the last of them in it when
// keepWords (keepWordsWhole), or carries on to the next of them when
// wholeWords and there is none to go back to.
func (e *coreText) typesetLines(typesetter uintptr, n int, width float32, breaks []bool, wholeWords, keepWords bool, index []int, italic bool) []shapedLine {
	var lines []shapedLine
	mark := len(e.lines)
	for start := 0; start < n; {
		count := lineCount(typesetter, 0, start, n, width, breaks, wholeWords, keepWords, index)
		line := ctTypesetterCreateLine(typesetter, cfRange{start, count})
		if line == 0 {
			break
		}
		lines = e.addLine(mark, e.line(line, index, n, italic))
		cfRelease(line)
		start += count
	}
	return lines
}

// newTypesetter shapes a text, without its line breaks, into a typesetter the
// caller owns, or 0.
func (e *coreText) newTypesetter(font uintptr, u16 []uint16, text []rune, style Style, spans []Span, rtl bool, lang string) uintptr {
	attributed := e.newAttributed(font, u16, text, style, spans, rtl, lang)
	defer cfRelease(attributed)
	return ctTypesetterCreate(attributed)
}

// newAttributed is a text with its font, paragraph style and spans, as a
// typesetter is made of, which the caller owns.
func (e *coreText) newAttributed(font uintptr, u16 []uint16, text []rune, style Style, spans []Span, rtl bool, lang string) uintptr {
	str := cfStringWithChars(0, &u16[0], len(u16))
	defer cfRelease(str)
	paragraph := e.styles[0]
	if rtl {
		paragraph = e.styles[1]
	}
	tabbed := style.tabStop > 0
	if tabbed {
		paragraph = e.tabStyle(rtl, style.tabStop)
	}
	key := attrsKey{font, rtl, lang}
	attrs, cached := e.attrs[key]
	keys, values := append(e.keys[:0], ct.fontAttributeName, ct.paragraphStyleName), append(e.values[:0], font, paragraph)
	base := 2
	if lang != "" {
		// The language picks the glyphs of a font that has several, as
		// Han characters in Chinese and Japanese, and the fonts Core Text
		// falls back to.
		tag := cfString(lang)
		defer cfRelease(tag)
		keys, values = append(keys, ct.languageName), append(values, tag)
		base++
	}
	if style.LetterSpacing != 0 && ct.trackingName != 0 {
		// Tracking, in points as DIPs, keeps the font's kerning.
		tracking := cfFloat(float64(style.LetterSpacing))
		defer cfRelease(tracking)
		keys, values = append(keys, ct.trackingName), append(values, tracking)
	}
	if noKerning(style.Features) && ct.kernName != 0 {
		zero := cfFloat(0)
		defer cfRelease(zero)
		keys, values = append(keys, ct.kernName), append(values, zero)
	}
	e.keys, e.values = keys, values
	switch {
	case len(keys) > base || tabbed:
		attrs = cfDictionary(keys, values)
		defer cfRelease(attrs)
	case !cached:
		if len(e.attrs) >= 512 {
			for _, a := range e.attrs {
				cfRelease(a)
			}
			clear(e.attrs)
		}
		// The font of a style lives in primary, with its attributes.
		attrs = cfDictionary(keys, values)
		e.attrs[key] = attrs
	}
	attributed := cfAttributedString(0, str, attrs)
	if len(spans) > 0 {
		styled := e.styleSpans(attributed, style, spans, text)
		cfRelease(attributed)
		attributed = styled
	}
	return attributed
}

// typesetterKey is all that makes a typesetter of a text in a font, but for
// its spans and tab stops, which typesetters kept do not have.
type typesetterKey struct {
	font    uintptr
	rtl     bool
	lang    string
	spacing float32
	noKern  bool
	text    uint64
}

// keptTypesetter is a typesetter kept across frames, with the font it holds
// on to, owned, and the frame that last used it.
type keptTypesetter struct {
	typesetter, font uintptr
	used             uint64
	// text is its text, whose key holds a hash, and latin tells that it is
	// plain Latin text (plainLatin).
	text  []rune
	latin bool
	// whole is the text shaped into one line, once shaped tells that it was
	// tried (wrapKept).
	whole  *shapedWhole
	shaped bool
}

// keptTypesetterFrames is how many frames a typesetter stays unused:
// windows take turns, so a text wrapping again in each frame of its window
// may wait for the others'.
const keptTypesetterFrames = 8

// endFrame lets go of the typesetters of text that stopped wrapping again.
func (e *coreText) endFrame() {
	e.frame++
	e.long = slices.DeleteFunc(e.long, func(l *longText) bool { return e.frame-l.used > keptTypesetterFrames })
	for k, t := range e.typesetters {
		if e.frame-t.used > keptTypesetterFrames {
			e.dropTypesetter(k, t)
		}
	}
}

// releaseShaping lets go of all typesetters kept, as windows go idle.
func (e *coreText) releaseShaping() {
	e.long = nil
	for k, t := range e.typesetters {
		e.dropTypesetter(k, t)
	}
	e.segCache.release()
}

func (e *coreText) dropTypesetter(k typesetterKey, t *keptTypesetter) {
	cfRelease(t.typesetter)
	cfRelease(t.font)
	delete(e.typesetters, k)
}

type tabStyleKey struct {
	rtl      bool
	interval float32
}

// tabStyle returns the paragraph style of a direction with tab stops
// every interval points from the start of each line, and none before.
func (e *coreText) tabStyle(rtl bool, interval float32) uintptr {
	key := tabStyleKey{rtl, interval}
	if p, ok := e.tabStyles[key]; ok {
		return p
	}
	if len(e.tabStyles) >= 64 {
		for _, p := range e.tabStyles {
			cfRelease(p)
		}
		clear(e.tabStyles)
	}
	var dir int8 // kCTWritingDirectionLeftToRight
	if rtl {
		dir = 1
	}
	stops := cfArrayCreate(0, nil, 0, ct.arrayCallbacks)
	defer cfRelease(stops)
	every := float64(interval) // a CGFloat
	settings := [3]ctParagraphStyleSetting{
		{spec: ctBaseWritingDirectionSpec, size: 1, value: unsafe.Pointer(&dir)},
		{spec: ctTabStopsSpec, size: unsafe.Sizeof(stops), value: unsafe.Pointer(&stops)},
		{spec: ctDefaultTabIntervalSpec, size: unsafe.Sizeof(every), value: unsafe.Pointer(&every)},
	}
	p := ctParagraphStyleCreate(&settings[0], len(settings))
	runtime.KeepAlive(&dir)
	runtime.KeepAlive(&stops)
	runtime.KeepAlive(&every)
	e.tabStyles[key] = p
	return p
}

// line reads the runs of a line of a text that italic says is italic, or
// whose runs styleSpans marked as such.
func (e *coreText) line(line uintptr, index []int, n int, italic bool) shapedLine {
	at := func(i int) int { return index[max(0, min(i, n))] }
	r := ctLineGetStringRange(line)
	sl := shapedLine{start: at(r.location), end: at(r.location + r.length)}
	runs := ctLineGetGlyphRuns(line)
	mark := len(e.runs)
	for i := range cfArrayGetCount(runs) {
		run := cfArrayGetValueAtIndex(runs, i)
		rr := ctRunGetStringRange(run)
		attrs := ctRunGetAttributes(run)
		f := e.runFont(cfDictionaryGetValue(attrs, ct.fontAttributeName), e.runItalic(attrs, italic))
		sr := shapedRun{font: f, start: at(rr.location), end: at(rr.location + rr.length)}
		if count := ctRunGetGlyphCount(run); count > 0 {
			e.runIDs = slices.Grow(e.runIDs[:0], count)[:count]
			e.runPoints = slices.Grow(e.runPoints[:0], count)[:count]
			e.runAdvances = slices.Grow(e.runAdvances[:0], count)[:count]
			e.runIndices = slices.Grow(e.runIndices[:0], count)[:count]
			glyphs, positions, advances, indices := e.runIDs, e.runPoints, e.runAdvances, e.runIndices
			all := cfRange{}
			ctRunGetGlyphs(run, all, &glyphs[0])
			ctRunGetPositions(run, all, &positions[0])
			ctRunGetAdvances(run, all, &advances[0])
			ctRunGetStringIndices(run, all, &indices[0])
			rtl := ctRunGetStatus(run)&ctRunStatusRightToLeft != 0
			sr.glyphs = e.glyphRoom(count)
			for j := range count {
				sr.glyphs[j] = Glyph{
					Font: f, ID: uint32(glyphs[j]),
					X: float32(positions[j].x), Y: -float32(positions[j].y),
					Advance: float32(advances[j].w),
					Cluster: at(indices[j]), RTL: rtl,
				}
			}
		}
		sl.runs = e.addRun(mark, sr)
	}
	penAdvances(sl.runs)
	return sl
}

// penAdvances gives the room Core Text leaves between letters by their
// positions alone, as between Han and Latin letters in Chinese or
// Japanese text, to the advance of the letter before it, so that the
// widths of lines and the carets follow the pen. Only room ahead of the
// pen counts: a mark placed back over its letter leaves the advances as
// they are.
//
// Right to left, Core Text places glyphs off the pen where a font
// attaches its letters cursively or places a mark ahead of its letter or
// behind it: in Amiri, مَّرَضٌ starts with its tanween at 57, whose
// advance takes the pen back to 0, and بِسْمِ ٱللَّهِ with a kasra at
// -7.5. Its line is as wide as its last glyph's pen, which the advances
// alone miss (128 of مَّرَضٌ's 203). So the room between a right-to-left
// glyph and the pen, ahead or behind and from the line's start on, goes
// to the advance of the glyph before it, or of the first glyph, and the
// line is as wide as Core Text's (CTLineGetTypographicBounds).
func penAdvances(runs []shapedRun) {
	var prev *Glyph
	var pen float32
	for i := range runs {
		for j := range runs[i].glyphs {
			g := &runs[i].glyphs[j]
			adv := g.Advance
			if prev != nil && !prev.RTL && !g.RTL {
				if gap := g.X - pen; gap > 1e-3 {
					prev.Advance += gap
					pen += gap
				}
			} else {
				if gap := g.X - pen; g.RTL && (gap > 1e-3 || gap < -1e-3) {
					if prev != nil {
						prev.Advance += gap
					} else {
						g.Advance += gap
					}
				}
				pen = g.X
			}
			pen += adv
			prev = g
		}
	}
}
