//go:build linux && !android && (amd64 || arm64)

package text

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

func (e *pangoEngine) shape(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	if len(text) == 0 {
		return nil
	}
	if lines := e.shapeNumber(text, style, spans, width, rtl); lines != nil {
		return lines
	}
	if wrapsFromWhole(text, style, spans, width, rtl, wholeWords) {
		if lines := e.wrapWhole(text, style, width); lines != nil {
			return lines
		}
	}
	kept := e.keptWords(text, style, spans, width)
	if kept == nil {
		if width > 0 && len(text) >= longParagraphThreshold {
			return e.shapeWindows(text, style, spans, width, rtl, wholeWords)
		}
		return e.layoutLines(text, style, spans, width, rtl, wholeWords, nil)
	}
	// Pango does not break a kept word even when it is longer than a line,
	// which breaks where Pango would unless the text keeps words whole
	// anyway: the lines are laid out again from the one it overflows,
	// without the words of that line kept.
	var out []shapedLine
	for pos := 0; pos < len(text); {
		lines := e.layoutLines(text[pos:], style, spansIn(spans, pos, len(text)), width, rtl, wholeWords, keptFrom(kept, pos))
		if len(lines) == 0 {
			break
		}
		offsetLines(lines, pos)
		over := -1
		for i := 0; i < len(lines) && !wholeWords; i++ {
			l := lines[i]
			if w, _ := paddedWidth(l, text, nil); w > width+max(style.LetterSpacing, 0)+1e-2 && dropKept(kept, l.start, l.end) {
				over = i
				break
			}
		}
		if over < 0 {
			out = append(out, lines...)
			break
		}
		out = append(out, lines[:over]...)
		pos = lines[over].start
	}
	return out
}

// keptWords returns the runs of text, from start to end, within which
// lines may not break as Pango breaks them, and as text in a language that
// keeps words whole does not (keepWordsWhole), or nil when there are none
// or Pango cannot keep them.
func (e *pangoEngine) keptWords(text []rune, style Style, spans []Span, width float32) [][2]int {
	if width <= 0 || pangoLib.attrAllowBreaksNew == nil || !keepsAnyWords(style.Lang, spans) {
		return nil
	}
	e.breaks = lineBreaks(&e.seg, e.breaks, text)
	e.kept = append(e.kept[:0], e.breaks...)
	if !keepWordsWhole(e.kept, text, style.Lang, spans) {
		return nil
	}
	// Pango keeps the breaks at the ends of a run of its attribute.
	var out [][2]int
	for i := 1; i < len(text); i++ {
		if !e.breaks[i] || e.kept[i] {
			continue
		}
		if n := len(out); n > 0 && out[n-1][1] == i {
			out[n-1][1] = i + 1
		} else {
			out = append(out, [2]int{i - 1, i + 1})
		}
	}
	return out
}

// keptFrom returns the runs of kept from rune pos on, from it, but those
// left out (dropKept).
func keptFrom(kept [][2]int, pos int) [][2]int {
	var out [][2]int
	for _, k := range kept {
		if k[1] > pos+1 && k[1] > k[0] {
			out = append(out, [2]int{max(k[0], pos) - pos, k[1] - pos})
		}
	}
	return out
}

// dropKept leaves out the runs of kept that meet the runes from start to
// end, and reports whether there were any.
func dropKept(kept [][2]int, start, end int) bool {
	dropped := false
	for i, k := range kept {
		if k[1] > k[0] && k[0] < end && k[1] > start {
			kept[i] = [2]int{}
			dropped = true
		}
	}
	return dropped
}

// layoutLines has Pango shape text and break it into lines, not within the
// runs of kept.
func (e *pangoEngine) utf8TextScratch(runes []rune) ([]byte, []int) {
	need := len(runes) + 1
	if cap(e.utf8Buf) < need {
		e.utf8Buf = make([]byte, 0, need)
	} else {
		e.utf8Buf = e.utf8Buf[:0]
	}
	if cap(e.utf8Index) < need {
		e.utf8Index = make([]int, 0, need)
	} else {
		e.utf8Index = e.utf8Index[:0]
	}
	buf := e.utf8Buf
	idx := e.utf8Index
	for i, r := range runes {
		if r < utf8.RuneSelf {
			buf = append(buf, byte(r))
			idx = append(idx, i)
			continue
		}
		n := len(buf)
		buf = utf8.AppendRune(buf, r)
		for range len(buf) - n {
			idx = append(idx, i)
		}
	}
	idx = append(idx, len(runes))
	e.utf8Buf = buf
	e.utf8Index = idx
	return buf, idx
}

func (e *pangoEngine) layoutLines(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool, kept [][2]int) []shapedLine {
	l := &pangoLib
	utf8Bytes, index := e.utf8TextScratch(text)
	dir := int32(pangoDirLTR)
	if rtl {
		dir = pangoDirRTL
	}
	if e.pangoLayout == 0 {
		e.layoutDir = -1
		pangoCall2(l.symContextSetBaseDir, e.context, uintptr(dir))
		e.layoutDir = dir
		e.pangoLayout = l.layoutNew(e.context)
		if e.pangoLayout == 0 {
			return nil
		}
		pangoCall2(l.symLayoutSetAutoDir, e.pangoLayout, uintptr(gFalse))
		e.layoutDesc = 0
		e.layoutWidth = -1
		e.layoutWrap = -1
		e.layoutHasAttrs = false
		e.layoutHasTabs = false
	} else if dir != e.layoutDir {
		pangoCall2(l.symContextSetBaseDir, e.context, uintptr(dir))
		e.layoutDir = dir
	}
	layout := e.pangoLayout
	desc := e.desc(style)
	if desc != e.layoutDesc {
		pangoCall2(l.symLayoutSetFontDescription, layout, desc)
		e.layoutDesc = desc
	}
	pangoCall3(l.symLayoutSetText, layout, uintptr(unsafe.Pointer(&utf8Bytes[0])), uintptr(int32(len(utf8Bytes))))
	if attrs := e.attributes(style, spans, text, kept); attrs != 0 {
		pangoCall2(l.symLayoutSetAttributes, layout, attrs)
		pangoCall1(l.symAttrListUnref, attrs)
		e.layoutHasAttrs = true
	} else if e.layoutHasAttrs {
		pangoCall2(l.symLayoutSetAttributes, layout, 0)
		e.layoutHasAttrs = false
	}
	if style.tabStop > 0 {
		// One stop, which Pango repeats at multiples of its position.
		tabs := l.tabArrayNew(1, int32(gFalse))
		l.tabArraySetTab(tabs, 0, pangoTabLeft, int32(min(math.Round(float64(style.tabStop)*pangoScale), math.MaxInt32)))
		pangoCall2(l.symLayoutSetTabs, layout, tabs)
		l.tabArrayFree(tabs)
		e.layoutHasTabs = true
	} else if e.layoutHasTabs {
		pangoCall2(l.symLayoutSetTabs, layout, 0)
		e.layoutHasTabs = false
	}
	wantW := int32(-1)
	if width > 0 {
		// Round up to whole Pango units: truncating can make the box a
		// thousandth of a dip narrower than the text measured within it.
		// Pango also applies the letter spacing after the text's last
		// glyph when wrapping but trims it from the measured line, so
		// the box needs the spacing back to hold that line; the other
		// engines keep the trailing spacing in their measurements.
		w := math.Ceil(float64(width) * pangoScale)
		if style.LetterSpacing > 0 {
			w += math.Round(float64(style.LetterSpacing) * pangoScale)
		}
		wantW = int32(min(w, math.MaxInt32))
		wantWrap := int32(pangoWrapWordChar)
		if wholeWords {
			wantWrap = pangoWrapWord
		}
		if wantWrap != e.layoutWrap {
			pangoCall2(l.symLayoutSetWrap, layout, uintptr(wantWrap))
			e.layoutWrap = wantWrap
		}
	}
	if wantW != e.layoutWidth {
		pangoCall2(l.symLayoutSetWidth, layout, uintptr(wantW))
		e.layoutWidth = wantW
	}
	at := func(b int32) int { return index[max(0, min(int(b), len(utf8Bytes)))] }
	n := int32(pangoCall1(l.symLayoutGetLineCount, layout))
	var lines []shapedLine
	mark := len(e.lines)
	for i := range n {
		linePtr := pangoCall2(l.symLayoutGetLineReadonly, layout, uintptr(i))
		if linePtr == 0 {
			continue
		}
		line := (*pangoLayoutLine)(*(*unsafe.Pointer)(unsafe.Pointer(&linePtr)))
		sl := shapedLine{start: at(line.startIndex), end: at(line.startIndex + line.length)}
		r0 := len(e.runs)
		x := int32(0)
		// The runs are in visual order, each with its glyphs.
		for r := line.runs; r != nil; r = r.next {
			run := (*pangoGlyphItem)(r.data)
			item, gs := run.item, run.glyphs
			f := e.fontOf(item.font)
			sr := shapedRun{font: f, start: at(item.offset), end: at(item.offset + item.length)}
			if gs.numGlyphs > 0 {
				infos := unsafe.Slice(gs.glyphs, gs.numGlyphs)
				clusters := unsafe.Slice(gs.logClusters, gs.numGlyphs)
				sr.glyphs = e.glyphRoom(len(infos))
				for j, g := range infos {
					cluster := at(item.offset + clusters[j])
					// Pango empties the space ending a wrapped line; the
					// other engines keep it, as editors need. A tab, which
					// fonts have no glyph of, keeps the advance to its
					// stop.
					if g.glyph == pangoGlyphEmpty && cluster < len(text) && unicode.IsSpace(text[cluster]) && text[cluster] != '\t' {
						if id, w := e.space(item.font, text[cluster]); id != pangoGlyphEmpty {
							g.glyph, g.width = id, w
						}
					}
					sr.glyphs[j] = Glyph{
						Font: f, ID: g.glyph,
						X: float32(x+g.xOffset) / pangoScale, Y: float32(g.yOffset) / pangoScale,
						Advance: float32(g.width) / pangoScale,
						Cluster: cluster, RTL: item.level&1 != 0,
					}
					x += g.width
				}
			}
			sl.runs = e.addRun(r0, sr)
		}
		lines = e.addLine(mark, sl)
	}
	return lines
}

// language returns the PangoLanguage of a tag, Pango's default one, of
// the user's locale, for "". Pango keeps them for good.
func (e *pangoEngine) language(tag string) uintptr {
	if tag == "" {
		return pangoLib.languageGetDefault()
	}
	if p, ok := e.languages[tag]; ok {
		return p
	}
	p := pangoLib.languageFromString(tag)
	if len(e.languages) >= 256 {
		clear(e.languages)
	}
	e.languages[tag] = p
	return p
}

// attributes returns Pango's attributes of a style's letter spacing,
// OpenType features and language, over the whole text, of its spans'
// styles, over their runes, and that lines do not break within the runs
// of kept; 0 without any.
func (e *pangoEngine) attributes(style Style, spans []Span, text []rune, kept [][2]int) uintptr {
	l := &pangoLib
	var list uintptr
	// add inserts an attribute over bytes from to to, or the whole text
	// when to is 0.
	add := func(attr uintptr, from, to int) {
		if attr == 0 {
			return
		}
		if list == 0 {
			list = l.attrListNew()
		}
		if to > 0 {
			// PangoAttribute: start_index 8, end_index 12.
			p := *(*unsafe.Pointer)(unsafe.Pointer(&attr))
			*(*uint32)(unsafe.Add(p, 8)) = uint32(from)
			*(*uint32)(unsafe.Add(p, 12)) = uint32(to)
		}
		l.attrListInsert(list, attr)
	}
	features := func(list string) uintptr {
		fs := features(list)
		if len(fs) == 0 || l.attrFontFeaturesNew == nil {
			return 0
		}
		// HarfBuzz's syntax, which Pango hands over.
		var b strings.Builder
		for i, f := range fs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(f.tag[:])
			b.WriteByte('=')
			b.WriteString(strconv.FormatUint(uint64(f.value), 10))
		}
		return l.attrFontFeaturesNew(b.String())
	}
	spacing := func(v float32, set bool) uintptr {
		if v == 0 && !set {
			return 0
		}
		return l.attrLetterSpacingNew(int32(math.Round(float64(v) * pangoScale)))
	}
	spanOverridesFeatures := false
	if style.Features != "" {
		for _, sp := range spans {
			if sp.Features != "" {
				spanOverridesFeatures = true
				break
			}
		}
	}
	add(spacing(style.LetterSpacing, false), 0, 0)
	if !spanOverridesFeatures {
		add(features(style.Features), 0, 0)
	}
	if style.Lang != "" {
		add(l.attrLanguageNew(e.language(style.Lang)), 0, 0)
	}
	runs := langRuns(text, style.Lang, spans)
	han := hanPunctRuns(text, style, spans)
	if len(spans) == 0 && len(runs) == 0 && len(han) == 0 && len(kept) == 0 {
		return list
	}
	// The byte each rune starts at.
	at := make([]int, len(text)+1)
	for i, r := range text {
		at[i+1] = at[i] + utf8.RuneLen(r)
	}
	from := 0
	for _, sp := range spans {
		to := max(from, min(sp.End, len(text)))
		b0, b1 := at[from], at[to]
		start := from
		from = to
		if b1 == b0 {
			continue
		}
		if sp.Family != "" {
			add(l.attrFamilyNew(pangoFamily(sp.Family, e.uiFamily, nil)), b0, b1)
		}
		if sp.Size > 0 {
			add(l.attrSizeAbsoluteNew(int32(math.Round(float64(sp.Size)*pangoScale))), b0, b1)
		}
		if sp.Weight > 0 {
			add(l.attrWeightNew(int32(min(sp.Weight, 999))), b0, b1)
		}
		switch sp.FontStyle {
		case StyleItalic:
			add(l.attrStyleNew(pangoStyleItalic), b0, b1)
		case StyleNormal:
			add(l.attrStyleNew(pangoStyleNormal), b0, b1)
		}
		add(spacing(sp.LetterSpacing, sp.SpacingSet), b0, b1)
		if sp.Features != "" {
			add(features(sp.Features), b0, b1)
		} else if spanOverridesFeatures {
			add(features(style.Features), b0, b1)
		}
		if sp.ObjectWidth > 0 {
			// Each rune an inline object: a shape of its size standing on
			// the baseline, its descent below it, in its own attribute.
			box := pangoRectangle{y: -int32(math.Round(float64(sp.ObjectHeight) * pangoScale)),
				width: int32(math.Round(float64(sp.ObjectWidth) * pangoScale)), height: int32(math.Round(float64(sp.ObjectHeight+sp.ObjectDescent) * pangoScale))}
			for k := start; k < to; k++ {
				add(l.attrShapeNew(&box, &box), at[k], at[k+1])
			}
		}
	}
	if spanOverridesFeatures && from < len(text) {
		add(features(style.Features), at[from], at[len(text)])
	}
	// The runs in other languages, over the whole text's: an attribute
	// added later over a range wins.
	for _, r := range runs {
		add(l.attrLanguageNew(e.language(r.lang)), at[r.start], at[r.end])
	}
	// Pango gives punctuation the script of its neighbours, and so the
	// first font for Latin that has it, as Noto Sans Mongolian's
	// ideographic comma between Latin words, whatever the language: the
	// font the language picks goes before the generic families.
	for _, r := range han {
		before := func(generic string) string { return e.hanFamily(r.lang, generic) }
		add(l.attrFamilyNew(pangoFamily(r.family, e.uiFamily, before)), at[r.start], at[r.end])
	}
	for _, k := range kept {
		add(l.attrAllowBreaksNew(int32(gFalse)), at[k[0]], at[k[1]])
	}
	return list
}

// hanRun is a run of runes of a text, from start to end, of punctuation
// or full-width forms in a language that writes Han, in one family.
type hanRun struct {
	start, end   int
	lang, family string
}

// hanPunctRuns returns the runs of a text's punctuation and full-width
// forms in the languages writing Han, given the text's style and spans;
// nil when none of its languages writes Han.
func hanPunctRuns(text []rune, style Style, spans []Span) []hanRun {
	if !writesHan(style.Lang) && !spansWriteHan(spans) {
		return nil
	}
	var out []hanRun
	span, from := 0, 0
	for i, r := range text {
		if (r < 0x3000 || r > 0x303F) && (r < 0xFF00 || r > 0xFFEF) {
			continue
		}
		for span < len(spans) && max(spans[span].End, from) <= i {
			from = max(spans[span].End, from)
			span++
		}
		lang, family := style.Lang, style.Family
		if span < len(spans) {
			if spans[span].Lang != "" {
				lang = spans[span].Lang
			}
			if spans[span].Family != "" {
				family = spans[span].Family
			}
		}
		if !writesHan(lang) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].end == i && out[n-1].lang == lang && out[n-1].family == family {
			out[n-1].end = i + 1
			continue
		}
		out = append(out, hanRun{i, i + 1, lang, family})
	}
	return out
}

func spansWriteHan(spans []Span) bool {
	for _, sp := range spans {
		if writesHan(sp.Lang) {
			return true
		}
	}
	return false
}

// space returns the glyph and advance, in Pango units, of a whitespace
// rune in a font, from HarfBuzz as Pango shapes it.
func (e *pangoEngine) space(font uintptr, r rune) (uint32, int32) {
	l := &pangoLib
	if l.fontGetHBFont == nil || l.hbNominalGlyph == nil || l.hbGlyphHAdvance == nil {
		return pangoGlyphEmpty, 0
	}
	hb := l.fontGetHBFont(font)
	var glyph uint32
	if hb == 0 || l.hbNominalGlyph(hb, r, &glyph) == 0 {
		return pangoGlyphEmpty, 0
	}
	return glyph, l.hbGlyphHAdvance(hb, glyph)
}
