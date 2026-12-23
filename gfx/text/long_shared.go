//go:build (windows && (amd64 || arm64)) || (linux && !android && (amd64 || arm64))

package text

import (
	"slices"
	"sort"
)

const (
	// longParagraphThreshold matches Darwin's typesetLong: paragraphs at or above
	// this rune count are shaped in bounded windows so shaping scales linearly
	// and preserves unchanged prefix/suffix lines on localized edits.
	longParagraphThreshold = 8192
	longWindowRunes        = 1024
	longKeptLimit          = 4
	longReuseReach         = 64
)

type longCacheKey struct {
	family     string
	size       float32
	weight     int
	italic     bool
	spacing    float32
	tabStop    float32
	width      float32
	lang       string
	features   string
	rtl        bool
	wholeWords bool
}

func makeLongCacheKey(style Style, width float32, rtl, wholeWords bool) longCacheKey {
	return longCacheKey{
		family:     style.Family,
		size:       style.Size,
		weight:     style.Weight,
		italic:     style.Italic,
		spacing:    style.LetterSpacing,
		tabStop:    style.tabStop,
		width:      width,
		lang:       style.Lang,
		features:   style.Features,
		rtl:        rtl,
		wholeWords: wholeWords,
	}
}

type longEntry struct {
	key   longCacheKey
	text  []rune
	spans []Span
	lines []shapedLine
	used  uint64
}

func findLongEntry(entries []*longEntry, key longCacheKey, frame uint64) *longEntry {
	for _, l := range entries {
		if l.key == key {
			l.used = frame
			return l
		}
	}
	return nil
}

func keepLongEntry(entries []*longEntry, entry *longEntry, frame uint64) []*longEntry {
	entry.used = frame
	for i, l := range entries {
		if l.key == entry.key {
			entries[i] = entry
			return entries
		}
	}
	if len(entries) < longKeptLimit {
		return append(entries, entry)
	}
	oldest := 0
	for i, l := range entries {
		if l.used < entries[oldest].used {
			oldest = i
		}
	}
	entries[oldest] = entry
	return entries
}

func pruneLongEntries(entries []*longEntry, frame, maxAge uint64) []*longEntry {
	out := entries[:0]
	for _, l := range entries {
		if frame-l.used <= maxAge {
			out = append(out, l)
		}
	}
	return out
}

func (l *longEntry) reuse(text []rune, spans []Span) (head []shapedLine, from int, rest func(at int) []shapedLine) {
	h, t := longChanged(l.text, text, l.spans, spans)
	k := 0
	for k < len(l.lines) && l.lines[k].end+longReuseReach <= h {
		k++
	}
	if k > 0 {
		from = l.lines[k-1].end
	}
	delta := len(text) - len(l.text)
	unchanged := len(text) - t
	rest = func(at int) []shapedLine {
		if at-longReuseReach < unchanged || at >= len(text) {
			return nil
		}
		was := at - delta
		i := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].start >= was })
		if i == len(l.lines) || l.lines[i].start != was {
			return nil
		}
		return l.lines[i:]
	}
	return l.lines[:k], from, rest
}

func longChanged(oldText, newText []rune, oldSpans, newSpans []Span) (head, tail int) {
	n := min(len(oldText), len(newText))
	for head < n && oldText[head] == newText[head] {
		head++
	}
	head = min(head, longSameSpansFrom(oldSpans, newSpans, len(oldText), len(newText), false))
	for tail < n-head && oldText[len(oldText)-1-tail] == newText[len(newText)-1-tail] {
		tail++
	}
	tail = min(tail, longSameSpansFrom(oldSpans, newSpans, len(oldText), len(newText), true), n-head)
	return head, tail
}

func longSameSpansFrom(a, b []Span, na, nb int, fromEnd bool) int {
	at := func(spans []Span, n, d int) (Span, int) {
		pos := d
		if fromEnd {
			pos = n - 1 - d
		}
		i := sort.Search(len(spans), func(i int) bool { return spans[i].End > pos })
		if i == len(spans) {
			if fromEnd {
				last := 0
				if len(spans) > 0 {
					last = spans[len(spans)-1].End
				}
				return Span{}, pos - last + 1
			}
			return Span{}, n - pos
		}
		sp := spans[i]
		left := sp.End - pos
		if fromEnd {
			start := 0
			if i > 0 {
				start = spans[i-1].End
			}
			left = pos - start + 1
		}
		sp.End = 0
		return sp, left
	}
	n := min(na, nb)
	for d := 0; d < n; {
		sa, la := at(a, na, d)
		sb, lb := at(b, nb, d)
		if sa != sb {
			return d
		}
		step := max(min(la, lb), 1)
		d += step
		if (sa.PaddingX > 0 || sa.PaddingStart > 0) && la != lb {
			return min(d, n)
		}
	}
	return n
}

func appendCloneShapedLines(dst *[]shapedLine, lines []shapedLine, delta int) {
	if len(lines) == 0 {
		return
	}
	glyphCount, runCount := 0, 0
	for _, sl := range lines {
		runCount += len(sl.runs)
		for _, r := range sl.runs {
			glyphCount += len(r.glyphs)
		}
	}
	gs := make([]Glyph, 0, glyphCount)
	rs := make([]shapedRun, 0, runCount)
	for _, sl := range lines {
		r0 := len(rs)
		for _, r := range sl.runs {
			g0 := len(gs)
			gs = append(gs, r.glyphs...)
			if delta != 0 {
				for j := g0; j < len(gs); j++ {
					if gs[j].Cluster >= 0 {
						gs[j].Cluster += delta
					}
				}
			}
			r.glyphs = gs[g0:len(gs):len(gs)]
			r.start += delta
			r.end += delta
			rs = append(rs, r)
		}
		sl.runs = rs[r0:len(rs):len(rs)]
		sl.start += delta
		sl.end += delta
		*dst = append(*dst, sl)
	}
}

func cloneLongResult(lines []shapedLine, text []rune, spans []Span, key longCacheKey) *longEntry {
	cloned := make([]shapedLine, 0, len(lines))
	appendCloneShapedLines(&cloned, lines, 0)
	return &longEntry{
		key:   key,
		text:  slices.Clone(text),
		spans: slices.Clone(spans),
		lines: cloned,
	}
}

func makeLongEntryOwned(lines []shapedLine, text []rune, spans []Span, key longCacheKey) *longEntry {
	return &longEntry{
		key:   key,
		text:  slices.Clone(text),
		spans: slices.Clone(spans),
		lines: lines,
	}
}

// cloneShapedLines copies cached long-paragraph lines into scratch so callers
// may mutate returned runs and glyphs without corrupting e.long.
func (s *shapeScratch) cloneShapedLines(lines []shapedLine) []shapedLine {
	if len(lines) == 0 {
		return nil
	}
	glyphCount, runCount := 0, 0
	for _, sl := range lines {
		runCount += len(sl.runs)
		for _, r := range sl.runs {
			glyphCount += len(r.glyphs)
		}
	}
	s.reserve(glyphCount, runCount, len(lines))
	mark := len(s.lines)
	var out []shapedLine
	for _, sl := range lines {
		r0 := len(s.runs)
		var runs []shapedRun
		for _, r := range sl.runs {
			g := s.glyphRoom(len(r.glyphs))
			copy(g, r.glyphs)
			r.glyphs = g
			runs = s.addRun(r0, r)
		}
		sl.runs = runs
		out = s.addLine(mark, sl)
	}
	return out
}
