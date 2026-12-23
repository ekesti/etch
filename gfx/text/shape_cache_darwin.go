//go:build darwin

package text

import (
	"math"
	"slices"
)

// shapeCachedSegments wraps plain LTR paragraphs across arbitrary scripts by
// caching individually shaped Unicode line-break segments and paragraph plans cleanly.
func (e *coreText) shapeCachedSegments(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	if !canSegmentShapeCacheHeader(text, style, spans, width, rtl, wholeWords) {
		return nil
	}
	font := e.ctFont(style)
	if font == 0 {
		return nil
	}
	if e.segCache.fonts == nil {
		e.segCache.fonts = make(map[shapeCacheFontKey]*shapeCacheFont, 16)
	}
	fk := shapeCacheFontKey{
		font:          font,
		italic:        style.Italic,
		letterSpacing: style.LetterSpacing,
		features:      style.Features,
		lang:          style.Lang,
	}
	f := e.segCache.fonts[fk]
	if f == nil {
		e.segCache.nextFontID++
		f = &shapeCacheFont{id: e.segCache.nextFontID}
		e.segCache.fonts[fk] = f
	} else if f.id == 0 {
		e.segCache.nextFontID++
		f.id = e.segCache.nextFontID
	}
	if f.disagreed {
		return nil
	}
	e.segCache.frame = e.frame

	var spansBuf []segSpan
	var segs []*shapeSegEntry
	pk := shapeSegKey{
		fontID: f.id,
		hash:   hashRunes(e.textSeed, text),
	}
	if pe := e.segCache.lookupPara(pk, text); pe != nil {
		spansBuf = pe.spans
		segs = pe.segs
	} else {
		if !canSegmentShapeCacheRunes(text) {
			return nil
		}
		// Collect breakable Unicode segments using UAX #14.
		spansBuf = appendBreakSegments(e.segCache.spansIdx[:0], text, func(yield func(start, end int)) {
			e.seg.Init(text)
			it := e.seg.LineIterator()
			for it.Next() {
				l := it.Line()
				yield(l.Offset, l.Offset+len(l.Text))
			}
		})
		e.segCache.spansIdx = spansBuf
		if len(spansBuf) <= 1 {
			return nil
		}

		// Phase 1: Look up or shape missing segments before emitting into shapeScratch.
		segs = e.segCache.spansScratch[:0]
		for _, sp := range spansBuf {
			segRunes := text[sp.start:sp.end]
			sk := shapeSegKey{
				fontID: f.id,
				hash:   hashRunes(e.textSeed, segRunes),
			}
			ent := e.segCache.lookup(sk, segRunes)
			if ent == nil {
				ent = e.buildCachedSegment(segRunes, style)
				if ent == nil {
					e.segCache.spansScratch = segs[:0]
					return nil
				}
				e.segCache.insert(sk, ent)
			}
			segs = append(segs, ent)
		}
		e.segCache.spansScratch = segs
		e.segCache.insertPara(pk, &shapeParaEntry{
			runes: slices.Clone(text),
			segs:  slices.Clone(segs),
			spans: slices.Clone(spansBuf),
		})
	}

	// Phase 2: Decide line wraps greedily without touching shapeScratch yet.
	limit := float64(width) + 1.0/1024
	plans := e.segCache.linePlans[:0]
	totalGlyphs := 0
	for startSeg := 0; startSeg < len(segs); {
		pen := 0.0
		lineGlyphs := 0
		hasContent := false
		endSeg := startSeg
		for endSeg < len(segs) {
			seg := segs[endSeg]
			if pen+seg.trimWidth > limit {
				if endSeg == startSeg || !hasContent || spansBuf[endSeg].coalesced {
					// Segment exceeds full line width, only whitespace preceded it, or
					// merged UAX #14 break points (e.g. hyphen, slash, CJK/Latin) that
					// CoreText may break inside; let CoreText handle wrapping.
					e.segCache.linePlans = plans[:0]
					return nil
				}
				break
			}
			pen += seg.fullWidth
			lineGlyphs += seg.glyphCount
			if seg.hasNonSpace {
				hasContent = true
			}
			endSeg++
		}
		plans = append(plans, segLinePlan{
			startSeg:   startSeg,
			endSeg:     endSeg,
			glyphCount: lineGlyphs,
		})
		totalGlyphs += lineGlyphs
		startSeg = endSeg
	}
	e.segCache.linePlans = plans
	if len(plans) == 0 {
		return nil
	}

	// Phase 3: Emit all lines into shapeScratch in a single contiguous batch.
	allGlyphs := e.glyphRoom(totalGlyphs)
	gOff := 0
	lMark := len(e.shapeScratch.lines)
	for _, lp := range plans {
		lineStart := spansBuf[lp.startSeg].start
		lineEnd := spansBuf[lp.endSeg-1].end
		pen := 0.0
		runMark := len(e.shapeScratch.runs)
		var curRun shapedRun
		hasRun := false
		curRunOff := 0
		curRunLen := 0

		for si := lp.startSeg; si < lp.endSeg; si++ {
			seg := segs[si]
			segStart := spansBuf[si].start
			for _, srun := range seg.runs {
				gCount := len(srun.glyphs)
				if gCount == 0 {
					continue
				}
				dst := allGlyphs[gOff : gOff+gCount]
				copy(dst, srun.glyphs)
				xOff := float32(pen)
				for gi := range dst {
					dst[gi].X += xOff
					dst[gi].Cluster += segStart
				}
				if hasRun && curRun.font == srun.font {
					curRun.end = segStart + srun.end
					curRunLen += gCount
					curRun.glyphs = allGlyphs[curRunOff : curRunOff+curRunLen]
				} else {
					if hasRun {
						e.addRun(runMark, curRun)
					}
					curRun = shapedRun{
						font:   srun.font,
						start:  segStart + srun.start,
						end:    segStart + srun.end,
						glyphs: allGlyphs[gOff : gOff+gCount],
					}
					hasRun = true
					curRunOff = gOff
					curRunLen = gCount
				}
				gOff += gCount
			}
			pen += seg.fullWidth
		}
		var runs []shapedRun
		if hasRun {
			runs = e.addRun(runMark, curRun)
		}
		e.addLine(lMark, shapedLine{
			start: lineStart,
			end:   lineEnd,
			runs:  runs,
		})
	}
	lines := e.shapeScratch.lines[lMark:len(e.shapeScratch.lines):len(e.shapeScratch.lines)]

	// Verify first wrapCheckedFirst paragraphs and 1 in wrapCheckedEvery thereafter against CoreText.
	f.lines++
	if f.checked < wrapCheckedFirst || f.lines%wrapCheckedEvery == 0 {
		shaped := e.shapeText(text, style, spans, width, rtl, wholeWords)
		if !sameLines(lines, shaped) {
			f.disagreed = true
			return shaped
		}
		f.checked++
	}
	return lines
}

func (e *coreText) buildCachedSegment(segRunes []rune, style Style) *shapeSegEntry {
	lines := e.shapeText(segRunes, style, nil, 0, false, false)
	if len(lines) != 1 || lines[0].mark != 0 || len(lines[0].runs) == 0 {
		return nil
	}
	ln := &lines[0]
	n := len(segRunes)
	firstTrailSpace := n
	for firstTrailSpace > 0 && isLineSpace(segRunes[firstTrailSpace-1]) {
		firstTrailSpace--
	}
	hasNonSpace := firstTrailSpace > 0

	totalGlyphs := 0
	runs := make([]shapeSegRun, 0, len(ln.runs))
	fullWidth := 0.0
	trimWidth := 0.0
	haveTrim := false

	for _, sr := range ln.runs {
		for _, g := range sr.glyphs {
			if g.RTL || g.Y != 0 {
				return nil
			}
		}
		gCopy := make([]Glyph, len(sr.glyphs))
		copy(gCopy, sr.glyphs)
		runs = append(runs, shapeSegRun{
			font:   sr.font,
			start:  sr.start,
			end:    sr.end,
			glyphs: gCopy,
		})
		totalGlyphs += len(gCopy)
		for _, g := range gCopy {
			edge := float64(g.X) + float64(g.Advance)
			if !math.IsNaN(edge) && edge > fullWidth {
				fullWidth = edge
			}
			if !haveTrim && firstTrailSpace < n && g.Cluster >= firstTrailSpace {
				trimWidth = float64(g.X)
				haveTrim = true
			}
		}
	}
	if !haveTrim {
		if firstTrailSpace == 0 {
			trimWidth = 0
		} else {
			trimWidth = fullWidth
		}
	}
	cloned := make([]rune, n)
	copy(cloned, segRunes)
	return &shapeSegEntry{
		runes:       cloned,
		runs:        runs,
		fullWidth:   fullWidth,
		trimWidth:   trimWidth,
		hasNonSpace: hasNonSpace,
		glyphCount:  totalGlyphs,
	}
}
