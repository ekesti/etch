package text

import (
	"math"
	"strings"
	"unicode/utf8"
)

// simpleRunFont caches single-rune shaping and ASCII pairwise kerning on top of
// the system's text engine so ordinary UI labels (printable ASCII and CJK
// Unified Ideographs) avoid repeated CoreText/CFF/layout FFI calls after warmup.
// Like numberFont, it verifies the first simpleCheckedFirst runs and one in
// every simpleCheckedEvery runs thereafter against the system shaper and falls
// back permanently for a font if any discrepancy appears.

const (
	simpleASCIIStart   = 0x20
	simpleASCIIEnd     = 0x7E
	simpleASCIICount   = simpleASCIIEnd - simpleASCIIStart + 1 // 95
	maxSimpleRun       = 96
	simpleCheckedFirst = 32
	simpleCheckedEvery = 256
	simpleTolerance    = 1e-3
)

type simpleGlyph struct {
	font    *Font
	id      uint32
	advance float32
	known   bool
	usable  bool
}

type simplePair struct {
	advance float32
	known   bool
	usable  bool
}

type simpleRunFont struct {
	ascii     [simpleASCIICount]simpleGlyph
	pairs     [simpleASCIICount][simpleASCIICount]simplePair
	cjk       map[rune]simpleGlyph
	lines     uint64
	checked   uint64
	disagreed bool
}

func isSimpleASCIIRune(r rune) bool {
	return r >= simpleASCIIStart && r <= simpleASCIIEnd
}

func isSimpleCJKRune(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF
}

func mayBeSimpleRun(text []rune, style Style, spans []Span, rtl bool) bool {
	n := len(text)
	if n == 0 || n > maxSimpleRun || rtl || len(spans) > 0 ||
		style.LetterSpacing != 0 || style.Features != "" || style.tabStop > 0 {
		return false
	}
	for i, r := range text {
		if isSimpleASCIIRune(r) {
			// Guard common Latin ligature pairs ("ff", "fi", "fl") that collapse 2 runes -> 1 glyph.
			if r == 'f' && i+1 < n && (text[i+1] == 'f' || text[i+1] == 'i' || text[i+1] == 'l') {
				return false
			}
			continue
		}
		if isSimpleCJKRune(r) {
			continue
		}
		return false
	}
	return !languageShapes(text, style.Lang)
}

func (f *simpleRunFont) shape(s *shapeScratch, text []rune, style Style, width float32, shape shapePlain) []shapedLine {
	if !f.measure(text, style, width, shape) {
		return nil
	}
	n := len(text)
	glyphs := s.glyphRoom(n)
	runs := f.put(s, text, glyphs)
	line := shapedLine{end: n, runs: runs}
	lines := s.addLine(len(s.lines), line)
	if shaped := f.check(lines, text, style, width, shape); shaped != nil {
		return shaped
	}
	return lines
}

func (f *simpleRunFont) lookupGlyph(r rune, style Style, shape shapePlain) (simpleGlyph, bool) {
	if isSimpleASCIIRune(r) {
		idx := r - simpleASCIIStart
		g := &f.ascii[idx]
		if !g.known {
			*g = probeSingleGlyph(r, style, shape)
		}
		return *g, g.usable
	}
	if f.cjk == nil {
		f.cjk = make(map[rune]simpleGlyph, 64)
	}
	if g, ok := f.cjk[r]; ok {
		return g, g.usable
	}
	g := probeSingleGlyph(r, style, shape)
	f.cjk[r] = g
	return g, g.usable
}

func probeSingleGlyph(r rune, style Style, shape shapePlain) simpleGlyph {
	shaped := shape([]rune{r}, style, 0)
	if run := oneRun(shaped); run != nil && len(run.glyphs) == 1 {
		if g := run.glyphs[0]; g.X == 0 && g.Y == 0 && g.Cluster == 0 && g.Font != nil {
			return simpleGlyph{
				font:    g.Font,
				id:      g.ID,
				advance: g.Advance,
				known:   true,
				usable:  true,
			}
		}
	}
	return simpleGlyph{known: true, usable: false}
}

func (f *simpleRunFont) asciiPairAdvance(a, b rune, first, second simpleGlyph, style Style, shape shapePlain) (float32, bool) {
	ia := a - simpleASCIIStart
	ib := b - simpleASCIIStart
	p := &f.pairs[ia][ib]
	if p.known {
		return p.advance, p.usable
	}
	p.known = true
	run := oneRun(shape([]rune{a, b}, style, 0))
	if run == nil || len(run.glyphs) != 2 {
		return 0, false
	}
	x, y := run.glyphs[0], run.glyphs[1]
	if x.ID == first.id && y.ID == second.id && x.Font == first.font && y.Font == second.font &&
		x.X == 0 && x.Y == 0 && y.Y == 0 && x.Cluster == 0 && y.Cluster == 1 &&
		math.Abs(float64(y.X-x.Advance)) <= simpleTolerance {
		*p = simplePair{advance: x.Advance, known: true, usable: true}
		return p.advance, true
	}
	return 0, false
}

func (f *simpleRunFont) measure(text []rune, style Style, width float32, shape shapePlain) bool {
	if f.disagreed {
		return false
	}
	n := len(text)
	first, ok := f.lookupGlyph(text[0], style, shape)
	if !ok {
		return false
	}
	pen := 0.0
	prevR := text[0]
	prevG := first
	for i := 1; i < n; i++ {
		curR := text[i]
		curG, ok := f.lookupGlyph(curR, style, shape)
		if !ok {
			return false
		}
		advance := prevG.advance
		if isSimpleASCIIRune(prevR) && isSimpleASCIIRune(curR) {
			if prevG.font == curG.font {
				var pok bool
				advance, pok = f.asciiPairAdvance(prevR, curR, prevG, curG, style, shape)
				if !pok {
					return false
				}
			}
		}
		pen += float64(advance)
		prevR = curR
		prevG = curG
	}
	pen += float64(prevG.advance)
	if width > 0 && pen > float64(width)+1.0/1024 {
		return false
	}
	return true
}

func (f *simpleRunFont) put(s *shapeScratch, text []rune, glyphs []Glyph) []shapedRun {
	n := len(text)
	x := 0.0
	var prevR rune
	var prevG simpleGlyph
	for i, r := range text {
		var curG simpleGlyph
		if isSimpleASCIIRune(r) {
			curG = f.ascii[r-simpleASCIIStart]
		} else {
			curG = f.cjk[r]
		}
		if i > 0 {
			advance := prevG.advance
			if isSimpleASCIIRune(prevR) && isSimpleASCIIRune(r) && prevG.font == curG.font {
				advance = f.pairs[prevR-simpleASCIIStart][r-simpleASCIIStart].advance
			}
			x += float64(advance)
		}
		glyphs[i] = Glyph{Font: curG.font, ID: curG.id, X: float32(x), Cluster: i}
		prevR = r
		prevG = curG
	}
	// Back-fill exact Advance on each glyph.
	for i := 0; i < n-1; i++ {
		glyphs[i].Advance = glyphs[i+1].X - glyphs[i].X
	}
	if n > 0 {
		glyphs[n-1].Advance = prevG.advance
	}

	runMark := len(s.runs)
	runStart := 0
	curFont := glyphs[0].Font
	for i := 1; i < n; i++ {
		if glyphs[i].Font != curFont {
			s.addRun(runMark, shapedRun{font: curFont, start: runStart, end: i, glyphs: glyphs[runStart:i]})
			runStart = i
			curFont = glyphs[i].Font
		}
	}
	return s.addRun(runMark, shapedRun{font: curFont, start: runStart, end: n, glyphs: glyphs[runStart:n]})
}

func (f *simpleRunFont) check(lines []shapedLine, text []rune, style Style, width float32, shape shapePlain) []shapedLine {
	f.lines++
	if f.checked >= simpleCheckedFirst && f.lines%simpleCheckedEvery != 0 {
		return nil
	}
	shaped := shape(text, style, width)
	if !sameSimpleLines(lines, shaped) {
		f.disagreed = true
		return shaped
	}
	f.checked++
	return nil
}

func sameSimpleLines(a, b []shapedLine) bool {
	if len(a) != 1 || len(b) != 1 {
		return false
	}
	la, lb := &a[0], &b[0]
	if la.start != lb.start || la.end != lb.end || len(la.runs) != len(lb.runs) {
		return false
	}
	for ri := range la.runs {
		ra, rb := &la.runs[ri], &lb.runs[ri]
		if ra.font != rb.font || ra.start != rb.start || ra.end != rb.end || len(ra.glyphs) != len(rb.glyphs) {
			return false
		}
		for i := range ra.glyphs {
			g, h := &ra.glyphs[i], &rb.glyphs[i]
			if g.ID != h.ID || g.Font != h.Font || g.Cluster != h.Cluster || g.RTL != h.RTL || g.Y != h.Y ||
				math.Abs(float64(g.X-h.X)) > simpleTolerance || math.Abs(float64(g.Advance-h.Advance)) > simpleTolerance {
				return false
			}
		}
	}
	return true
}

func languageShapesUTF8(s, lang string) bool {
	if lang == "" {
		return false
	}
	base, _, _ := strings.Cut(strings.ToLower(lang), "-")
	base, _, _ = strings.Cut(base, "_")
	switch base {
	case "tr", "az", "crh", "tt", "kk", "ba", "nl", "pl", "ca":
		return true
	}
	limit := rune(0xFF)
	if writesHan(lang) {
		limit = 0x7F
	}
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 {
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && sz == 1 {
			return true
		}
		if r > limit {
			return true
		}
		i += sz
	}
	return false
}

func isASCIIWordBoundChar(b byte) bool {
	return b == '(' || b == '[' || b == '{' || b == '"' || b == '\''
}

func isASCIIWordCloseChar(b byte) bool {
	return b == '.' || b == ',' || b == ';' || b == ':' || b == '!' || b == '?' ||
		b == ')' || b == ']' || b == '}' || b == '"' || b == '\''
}

func isPlainASCIIWord(word string) bool {
	i, n := 0, len(word)
	for i < n && isASCIIWordBoundChar(word[i]) {
		i++
	}
	for n > i && isASCIIWordCloseChar(word[n-1]) {
		n--
	}
	if i == n {
		return false
	}
	for k := i; k < n; k++ {
		c := word[k]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '\'') {
			return false
		}
	}
	return true
}

func canFastMeasureParams(p Params, style Style) bool {
	if len(p.Spans) > 0 || p.RTL || p.Justify || style.LetterSpacing != 0 || style.Features != "" ||
		p.KeepSpaces || p.Balance || p.Pretty || p.Indent > 0 || p.TruncateStart || p.TruncateMiddle {
		return false
	}
	if style.TabSize > 0 && strings.IndexByte(p.Text, '\t') >= 0 {
		return false
	}
	if p.Text != "" && (strings.ContainsRune(p.Text, '\u2028') || languageShapesUTF8(p.Text, style.Lang)) {
		return false
	}
	return true
}

// measureText measures p without building a full Layout or allocating rune/glyph
// slices once f is warmed up.
func (f *simpleRunFont) measureText(p Params, style Style, m lineMetrics, shape shapePlain) (width, height, baseline float32, singleLine, ok bool) {
	if f.disagreed {
		return 0, 0, 0, false, false
	}
	if p.Text == "" {
		lineH := max(m.lineHeight, m.ascent+m.descent)
		base := (lineH-m.ascent-m.descent)/2 + m.ascent
		return 0, lineH, base, true, true
	}

	wrap := !p.NoWrap && p.Width > 0
	limit := float64(p.Width) + 1.0/1024
	var maxW float64
	var totalH float32
	var firstBase float32
	lineCount := 0

	emitLine := func(lineW float64, lineAsc, lineDesc float32) bool {
		if p.MaxLines > 0 && lineCount >= p.MaxLines {
			return false
		}
		if p.MaxLines > 0 && lineCount+1 == p.MaxLines && p.Width > 0 && float32(lineW) > p.Width+1e-3 {
			return false
		}
		lh := max(m.lineHeight, lineAsc+lineDesc)
		if lineCount == 0 {
			firstBase = totalH + (lh-lineAsc-lineDesc)/2 + lineAsc
		}
		totalH += lh
		if lineW > maxW {
			maxW = lineW
		}
		lineCount++
		return true
	}

	s := p.Text
	for start := 0; start <= len(s); {
		relEnd := strings.IndexByte(s[start:], '\n')
		var end int
		if relEnd < 0 {
			end = len(s)
		} else {
			end = start + relEnd
		}
		para := s[start:end]
		if len(para) > 0 && para[len(para)-1] == '\r' {
			para = para[:len(para)-1]
		}
		if para == "" {
			if !emitLine(0, m.ascent, m.descent) {
				return 0, 0, 0, false, false
			}
			start = end + 1
			continue
		}

		// Single-line / unwrapped paragraph walk.
		if !wrap {
			pen := 0.0
			trimmedW := 0.0
			lineAsc := m.ascent
			lineDesc := m.descent
			prevR := rune(-1)
			var prevG simpleGlyph
			var prevNonSpaceR rune = -1
			var prevNonSpacePenBefore float64
			for i := 0; i < len(para); {
				r, sz, rOk := nextSimpleRune(para[i:])
				if !rOk {
					return 0, 0, 0, false, false
				}
				if r == 'f' && i+1 < len(para) && (para[i+1] == 'f' || para[i+1] == 'i' || para[i+1] == 'l') {
					return 0, 0, 0, false, false
				}
				curG, gOk := f.lookupGlyph(r, style, shape)
				if !gOk || curG.font == nil {
					return 0, 0, 0, false, false
				}
				if curG.font.Ascent > lineAsc {
					lineAsc = curG.font.Ascent
				}
				if curG.font.Descent > lineDesc {
					lineDesc = curG.font.Descent
				}
				if prevR >= 0 {
					adv := prevG.advance
					if isSimpleASCIIRune(prevR) && isSimpleASCIIRune(r) && prevG.font == curG.font {
						var pOk bool
						adv, pOk = f.asciiPairAdvance(prevR, r, prevG, curG, style, shape)
						if !pOk {
							return 0, 0, 0, false, false
						}
					}
					pen += float64(adv)
				}
				if r != ' ' {
					prevNonSpaceR = r
					prevNonSpacePenBefore = pen
					trimmedW = pen + float64(curG.advance)
				} else if prevNonSpaceR >= 0 && prevR == prevNonSpaceR {
					// Keep trailing-glyph pair advance toward the hanging space, matching line()/put().
					trimmedW = prevNonSpacePenBefore + float64(prevG.advance)
					if isSimpleASCIIRune(prevNonSpaceR) && prevG.font == curG.font {
						if pairAdv, pOk := f.asciiPairAdvance(prevNonSpaceR, ' ', prevG, curG, style, shape); pOk {
							trimmedW = prevNonSpacePenBefore + float64(pairAdv)
						}
					}
				}
				prevR = r
				prevG = curG
				i += sz
			}
			if !emitLine(trimmedW, lineAsc, lineDesc) {
				return 0, 0, 0, false, false
			}
			start = end + 1
			continue
		}

		// Wrapped paragraph walk: break at ' ' boundaries for plain words matching CoreText.
		spG, spOk := f.lookupGlyph(' ', style, shape)
		if !spOk || spG.font == nil {
			return 0, 0, 0, false, false
		}

		hasWord := false
		pen := 0.0
		trimmedW := 0.0
		lineAsc := m.ascent
		lineDesc := m.descent
		prevR := rune(-1)
		var prevG simpleGlyph
		pendingSpaces := 0

		resetLine := func() {
			hasWord = false
			pen = 0
			trimmedW = 0
			lineAsc = m.ascent
			lineDesc = m.descent
			prevR = -1
			prevG = simpleGlyph{}
			pendingSpaces = 0
		}

		for i := 0; i < len(para); {
			if para[i] == ' ' {
				pendingSpaces++
				i++
				continue
			}
			wStart := i
			for i < len(para) && para[i] != ' ' {
				i++
			}
			word := para[wStart:i]

			// Measure word both appended after pendingSpaces (on current line) and fresh at line start.
			var joinPen float64
			joinPrevR, joinPrevG := prevR, prevG
			if hasWord {
				joinPen = pen
				for sIdx := 0; sIdx < pendingSpaces; sIdx++ {
					adv := joinPrevG.advance
					if isSimpleASCIIRune(joinPrevR) && joinPrevG.font == spG.font {
						var pOk bool
						adv, pOk = f.asciiPairAdvance(joinPrevR, ' ', joinPrevG, spG, style, shape)
						if !pOk {
							return 0, 0, 0, false, false
						}
					}
					joinPen += float64(adv)
					joinPrevR = ' '
					joinPrevG = spG
				}
			} else if pendingSpaces > 0 {
				// Leading spaces on a line contribute to pen if line starts with space.
				for sIdx := 0; sIdx < pendingSpaces; sIdx++ {
					if joinPrevR >= 0 {
						adv := joinPrevG.advance
						if isSimpleASCIIRune(joinPrevR) && joinPrevG.font == spG.font {
							var pOk bool
							adv, pOk = f.asciiPairAdvance(joinPrevR, ' ', joinPrevG, spG, style, shape)
							if !pOk {
								return 0, 0, 0, false, false
							}
						}
						joinPen += float64(adv)
					}
					joinPrevR = ' '
					joinPrevG = spG
				}
			}

			wAsc := lineAsc
			wDesc := lineDesc
			wordAlonePen := 0.0
			wordAloneTrimW := 0.0
			var waPrevR rune = -1
			var waPrevG simpleGlyph
			waAsc := m.ascent
			waDesc := m.descent

			for wi := 0; wi < len(word); {
				r, sz, rOk := nextSimpleRune(word[wi:])
				if !rOk {
					return 0, 0, 0, false, false
				}
				if r == 'f' && wi+1 < len(word) && (word[wi+1] == 'f' || word[wi+1] == 'i' || word[wi+1] == 'l') {
					return 0, 0, 0, false, false
				}
				curG, gOk := f.lookupGlyph(r, style, shape)
				if !gOk || curG.font == nil {
					return 0, 0, 0, false, false
				}
				if curG.font.Ascent > wAsc {
					wAsc = curG.font.Ascent
				}
				if curG.font.Descent > wDesc {
					wDesc = curG.font.Descent
				}
				if curG.font.Ascent > waAsc {
					waAsc = curG.font.Ascent
				}
				if curG.font.Descent > waDesc {
					waDesc = curG.font.Descent
				}
				if joinPrevR >= 0 {
					adv := joinPrevG.advance
					if isSimpleASCIIRune(joinPrevR) && isSimpleASCIIRune(r) && joinPrevG.font == curG.font {
						var pOk bool
						adv, pOk = f.asciiPairAdvance(joinPrevR, r, joinPrevG, curG, style, shape)
						if !pOk {
							return 0, 0, 0, false, false
						}
					}
					joinPen += float64(adv)
				}
				joinPrevR = r
				joinPrevG = curG

				if waPrevR >= 0 {
					adv := waPrevG.advance
					if isSimpleASCIIRune(waPrevR) && isSimpleASCIIRune(r) && waPrevG.font == curG.font {
						var pOk bool
						adv, pOk = f.asciiPairAdvance(waPrevR, r, waPrevG, curG, style, shape)
						if !pOk {
							return 0, 0, 0, false, false
						}
					}
					wordAlonePen += float64(adv)
				}
				waPrevR = r
				waPrevG = curG
				wordAloneTrimW = wordAlonePen + float64(curG.advance)
				wi += sz
			}
			joinTrimW := joinPen + float64(joinPrevG.advance)

			if joinTrimW <= limit {
				pen = joinPen
				trimmedW = joinTrimW
				lineAsc = wAsc
				lineDesc = wDesc
				prevR = joinPrevR
				prevG = joinPrevG
				pendingSpaces = 0
				hasWord = true
				continue
			}

			// Word overflows current line. If not a plain ASCII word or nothing placed yet, fall back.
			if !hasWord || pendingSpaces == 0 || !isPlainASCIIWord(word) || wordAloneTrimW > limit {
				return 0, 0, 0, false, false
			}
			// Finalize previous line. Pairwise trailing-char -> space advance matches CoreText trim.
			endW := trimmedW
			if prevR >= 0 && isSimpleASCIIRune(prevR) && prevG.font == spG.font {
				if pairAdv, pOk := f.asciiPairAdvance(prevR, ' ', prevG, spG, style, shape); pOk {
					endW = pen + float64(pairAdv)
				}
			}
			if !emitLine(endW, lineAsc, lineDesc) {
				return 0, 0, 0, false, false
			}
			resetLine()
			pen = wordAlonePen
			trimmedW = wordAloneTrimW
			lineAsc = waAsc
			lineDesc = waDesc
			prevR = waPrevR
			prevG = waPrevG
			hasWord = true
		}

		// Trailing spaces at end of paragraph hang cleanly.
		if !hasWord && pendingSpaces > 0 {
			// Paragraph of only spaces: line is trimmed to 0 width, keeps font metrics.
			trimmedW = 0
			if spG.font.Ascent > lineAsc {
				lineAsc = spG.font.Ascent
			}
			if spG.font.Descent > lineDesc {
				lineDesc = spG.font.Descent
			}
		} else if hasWord && pendingSpaces > 0 && prevR >= 0 && isSimpleASCIIRune(prevR) && prevG.font == spG.font {
			if pairAdv, pOk := f.asciiPairAdvance(prevR, ' ', prevG, spG, style, shape); pOk {
				trimmedW = pen + float64(pairAdv)
			}
		}
		if !emitLine(trimmedW, lineAsc, lineDesc) {
			return 0, 0, 0, false, false
		}
		start = end + 1
	}

	w := float32(maxW)
	single := lineCount <= 1
	f.lines++
	if f.checked < simpleCheckedFirst {
		if !f.verifyMeasure(p, style, m, w, totalH, firstBase, single, lineCount, shape) {
			f.disagreed = true
			return 0, 0, 0, false, false
		}
		f.checked++
		if f.checked < simpleCheckedFirst {
			return 0, 0, 0, false, false
		}
	} else if f.lines%simpleCheckedEvery == 0 {
		if !f.verifyMeasure(p, style, m, w, totalH, firstBase, single, lineCount, shape) {
			f.disagreed = true
			return 0, 0, 0, false, false
		}
	}
	return w, totalH, firstBase, single, true
}

const measureVerifyTolerance = 5e-3

func (f *simpleRunFont) verifyMeasure(p Params, style Style, m lineMetrics, gotW, gotH, gotBase float32, gotSingle bool, gotLines int, shape shapePlain) bool {
	wrapWidth := float32(0)
	if !p.NoWrap && p.Width > 0 {
		wrapWidth = p.Width
	}
	var wantW, wantH, wantBase float32
	wantLines := 0
	s := p.Text
	for start := 0; start <= len(s); {
		relEnd := strings.IndexByte(s[start:], '\n')
		var end int
		if relEnd < 0 {
			end = len(s)
		} else {
			end = start + relEnd
		}
		para := s[start:end]
		if len(para) > 0 && para[len(para)-1] == '\r' {
			para = para[:len(para)-1]
		}
		if para == "" {
			lh := max(m.lineHeight, m.ascent+m.descent)
			if wantLines == 0 {
				wantBase = wantH + (lh-m.ascent-m.descent)/2 + m.ascent
			}
			wantH += lh
			wantLines++
			start = end + 1
			continue
		}
		paraRunes := []rune(para)
		shaped := shape(paraRunes, style, wrapWidth)
		if len(shaped) == 0 {
			return false
		}
		for _, sl := range shaped {
			trim := min(sl.end, len(paraRunes))
			for trim > sl.start && hangs(paraRunes[trim-1]) {
				trim--
			}
			lineAsc, lineDesc := m.ascent, m.descent
			var lineW float32
			for _, run := range sl.runs {
				if run.font != nil {
					lineAsc = max(lineAsc, run.font.Ascent)
					lineDesc = max(lineDesc, run.font.Descent)
				}
				for _, g := range run.glyphs {
					if g.Cluster >= 0 && g.Cluster >= trim && g.Cluster < sl.end {
						continue
					}
					lineW += g.Advance
				}
			}
			lineW = max(lineW, 0)
			lh := max(m.lineHeight, lineAsc+lineDesc)
			if wantLines == 0 {
				wantBase = wantH + (lh-lineAsc-lineDesc)/2 + lineAsc
			}
			wantH += lh
			if lineW > wantW {
				wantW = lineW
			}
			wantLines++
		}
		start = end + 1
	}
	if p.MaxLines > 0 && wantLines > p.MaxLines {
		return false
	}
	if wantLines != gotLines || (wantLines <= 1) != gotSingle {
		return false
	}
	return math.Abs(float64(gotW-wantW)) <= measureVerifyTolerance &&
		math.Abs(float64(gotH-wantH)) <= measureVerifyTolerance &&
		math.Abs(float64(gotBase-wantBase)) <= measureVerifyTolerance
}

func nextSimpleRune(s string) (r rune, sz int, ok bool) {
	b := s[0]
	if b < 0x80 {
		if !isSimpleASCIIRune(rune(b)) {
			return 0, 0, false
		}
		return rune(b), 1, true
	}
	r, sz = utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && sz == 1 {
		return 0, 0, false
	}
	if !isSimpleCJKRune(r) {
		return 0, 0, false
	}
	return r, sz, true
}

func canFastSimpleLineParams(p Params, style Style) bool {
	if len(p.Spans) > 0 || p.RTL || p.Justify || p.KeepSpaces || p.Balance || p.Pretty ||
		p.Indent > 0 || p.TruncateStart || p.TruncateMiddle ||
		style.LetterSpacing != 0 || style.Features != "" || style.tabStop > 0 {
		return false
	}
	if style.TabSize > 0 && strings.IndexByte(p.Text, '\t') >= 0 {
		return false
	}
	if len(p.Text) > maxSimpleRun*3 {
		return false
	}
	if p.Text != "" {
		if p.Text[len(p.Text)-1] == ' ' {
			return false
		}
		if strings.IndexByte(p.Text, '\n') >= 0 || strings.IndexByte(p.Text, '\r') >= 0 ||
			strings.ContainsRune(p.Text, '\u2028') || languageShapesUTF8(p.Text, style.Lang) {
			return false
		}
	}
	return true
}

// shapeSimpleLine shapes a single-line simple string strictly from warmed
// glyph/pair caches with zero allocations or shaper FFI calls.
func (f *simpleRunFont) shapeSimpleLine(p Params, m lineMetrics, dst []Glyph) (glyphs []Glyph, width, height, baseline float32, ok bool) {
	if f.disagreed || f.checked < simpleCheckedFirst || (f.lines+1)%simpleCheckedEvery == 0 {
		return nil, 0, 0, 0, false
	}
	s := p.Text
	if s == "" || len(dst) == 0 {
		return nil, 0, 0, 0, false
	}

	n := 0
	pen := 0.0
	var prevR rune
	var prevG simpleGlyph
	lineAsc := m.ascent
	lineDesc := m.descent

	for i := 0; i < len(s); {
		if n >= maxSimpleRun || n >= len(dst) {
			return nil, 0, 0, 0, false
		}
		r, sz, rOk := nextSimpleRune(s[i:])
		if !rOk {
			return nil, 0, 0, 0, false
		}
		if r == 'f' && i+1 < len(s) && (s[i+1] == 'f' || s[i+1] == 'i' || s[i+1] == 'l') {
			return nil, 0, 0, 0, false
		}
		var curG simpleGlyph
		if isSimpleASCIIRune(r) {
			curG = f.ascii[r-simpleASCIIStart]
		} else {
			curG = f.cjk[r]
		}
		if !curG.known || !curG.usable || curG.font == nil {
			return nil, 0, 0, 0, false
		}
		if curG.font.Ascent > lineAsc {
			lineAsc = curG.font.Ascent
		}
		if curG.font.Descent > lineDesc {
			lineDesc = curG.font.Descent
		}
		if n > 0 {
			adv := prevG.advance
			if isSimpleASCIIRune(prevR) && isSimpleASCIIRune(r) && prevG.font == curG.font {
				pair := f.pairs[prevR-simpleASCIIStart][r-simpleASCIIStart]
				if !pair.known || !pair.usable {
					return nil, 0, 0, 0, false
				}
				adv = pair.advance
			}
			pen += float64(adv)
		}
		dst[n] = Glyph{
			Font:    curG.font,
			ID:      curG.id,
			X:       float32(pen),
			Cluster: n,
		}
		prevR = r
		prevG = curG
		n++
		i += sz
	}

	totalPen := pen + float64(prevG.advance)
	if (!p.NoWrap || p.Ellipsis != "" || p.MaxLines > 0) && p.Width > 0 && totalPen > float64(p.Width)+1.0/1024 {
		return nil, 0, 0, 0, false
	}

	var lineW float32
	for i := 0; i < n-1; i++ {
		dst[i].Advance = dst[i+1].X - dst[i].X
		lineW += dst[i].Advance
	}
	dst[n-1].Advance = prevG.advance
	lineW += prevG.advance
	if lineW < 0 {
		lineW = 0
	}

	var alignX float32
	if p.Width > 0 {
		switch p.Align {
		case Center:
			if lineW > p.Width {
				return nil, 0, 0, 0, false
			}
			alignX = (p.Width - lineW) / 2
		case End, Right:
			if lineW > p.Width {
				return nil, 0, 0, 0, false
			}
			alignX = p.Width - lineW
		}
	}
	if alignX != 0 {
		for i := range n {
			dst[i].X += alignX
		}
	}

	lineH := max(m.lineHeight, lineAsc+lineDesc)
	base := (lineH-lineAsc-lineDesc)/2 + lineAsc
	f.lines++
	return dst[:n], lineW, lineH, base, true
}
