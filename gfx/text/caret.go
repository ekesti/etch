package text

import (
	"cmp"
	"slices"
	"sort"
)

// Affinity chooses the preceding or following logical text at a boundary.
// The two edges can occupy different positions in bidi text or at a wrap.
type Affinity uint8

const (
	Downstream Affinity = iota
	Upstream
)

type CaretPosition struct {
	Index    int
	Affinity Affinity
}

type Range struct{ Start, End int }

type caretStop struct {
	position CaretPosition
	x        float32
	// arrival is the visual direction from which this edge is reached.
	arrival int
}

func (l *Layout) graphemeBoundariesLocked() []int {
	if l.boundaries == nil {
		var b Boundaries
		b.Reset(l.Runes)
		l.boundaries = b.GraphemeOffsets()
	}
	return l.boundaries
}

// NextGrapheme returns the end of the grapheme starting at or containing rune
// index i, reusing cached grapheme boundaries on the layout.
func (l *Layout) NextGrapheme(i int) int {
	mu := l.lazyLocker()
	mu.Lock()
	b := l.graphemeBoundariesLocked()
	mu.Unlock()
	return nextGraphemeOffset(b, i, len(l.Runes))
}

func (l *Layout) visualStops(li int) []caretStop {
	mu := l.lazyLocker()
	mu.Lock()
	stops := l.visualStopsLocked(li)
	mu.Unlock()
	return stops
}

func (l *Layout) visualStopsLocked(li int) []caretStop {
	line := &l.Lines[li]
	if line.edit != nil && line.edit.stops != nil {
		return line.edit.stops
	}
	l.graphemeBoundariesLocked()
	lineLen := line.End - line.Start + 1
	// Pack grapheme-boundary presence and visited bits into one byte per offset
	// so the glyph scan checks boundaries in O(1) without per-glyph binary searches.
	const (
		markBound uint8 = 1 << 0
		markSeen  uint8 = 1 << 1
	)
	marks := make([]uint8, lineLen)
	firstBound, _ := slices.BinarySearch(l.boundaries, line.Start)
	for k := firstBound; k < len(l.boundaries) && l.boundaries[k] <= line.End; k++ {
		marks[l.boundaries[k]-line.Start] |= markBound
	}
	stops := make([]caretStop, 0, min(len(line.Glyphs)*2+2, lineLen*2+2))
	ed := line.ensureEdit()
	ed.upstream = slices.Clone(line.lineCarets())
	for i := 0; i < len(line.Glyphs); {
		g := line.Glyphs[i]
		x0, x1 := g.X, g.X+g.Advance
		i++
		for i < len(line.Glyphs) && line.Glyphs[i].Cluster == g.Cluster && line.Glyphs[i].Runes == g.Runes {
			x0 = min(x0, line.Glyphs[i].X)
			x1 = max(x1, line.Glyphs[i].X+line.Glyphs[i].Advance)
			i++
		}
		if g.Runes <= 0 {
			continue
		}
		for k := 0; k <= g.Runes; k++ {
			at := line.GlyphCluster(g) + k
			inRange := at >= line.Start && at <= line.End
			var isBound bool
			if inRange {
				isBound = marks[at-line.Start]&markBound != 0
			} else {
				_, isBound = slices.BinarySearch(l.boundaries, at)
			}
			if !isBound {
				continue
			}
			x := x0 + (x1-x0)*float32(k)/float32(g.Runes)
			if g.RTL {
				x = x1 - (x1-x0)*float32(k)/float32(g.Runes)
			}
			affinity, arrival := Downstream, 0
			if k == 0 {
				arrival = -1
			}
			if k == g.Runes {
				affinity, arrival = Upstream, 1
			}
			if g.RTL {
				arrival = -arrival
			}
			if affinity == Upstream && inRange {
				ed.upstream[at-line.Start] = x
			}
			stops = append(stops, caretStop{CaretPosition{at, affinity}, x, arrival})
			if inRange {
				marks[at-line.Start] |= markSeen
			}
		}
	}
	// Keep trimmed spaces and empty lines navigable too.
	carets := line.lineCarets()
	for k := firstBound; k < len(l.boundaries) && l.boundaries[k] <= line.End; k++ {
		at := l.boundaries[k]
		if marks[at-line.Start]&markSeen == 0 {
			aff := Downstream
			if at == line.End && line.End > line.Start {
				aff = Upstream
			}
			stops = append(stops, caretStop{CaretPosition{at, aff}, carets[at-line.Start], 0})
		}
	}
	if len(stops) == 0 {
		stops = append(stops, caretStop{CaretPosition{line.Start, Downstream}, line.X, 0})
	}
	slices.SortStableFunc(stops, func(a, b caretStop) int {
		return cmp.Compare(a.x, b.x)
	})
	ed.stops = stops
	return stops
}

// CaretLine returns the index of the line the caret at p is drawn on: with
// Upstream affinity at a soft line break, the line that ends there.
func (l *Layout) CaretLine(p CaretPosition) int { return l.caretLine(p) }

func (l *Layout) caretLine(p CaretPosition) int {
	li := l.LineAt(p.Index)
	if p.Affinity == Upstream && li > 0 && l.Lines[li].Start == p.Index && l.Lines[li-1].End == p.Index {
		li--
	}
	return li
}

// CaretAt preserves affinity at bidi boundaries and soft line breaks.
func (l *Layout) CaretAt(p CaretPosition) (x, y, h float32) {
	if len(l.Lines) == 0 {
		return 0, 0, 0
	}
	p.Index = max(0, min(p.Index, len(l.Runes)))
	li := l.caretLine(p)
	mu := l.lazyLocker()
	mu.Lock()
	l.visualStopsLocked(li)
	line := &l.Lines[li]
	ed := line.edit
	i := max(0, min(p.Index-line.Start, len(ed.carets)-1))
	x = ed.carets[i]
	if p.Affinity == Upstream {
		x = ed.upstream[i]
	}
	mu.Unlock()
	return x, line.Y, line.Height
}

// PositionAt hit-tests whole graphemes, retaining the visual edge chosen.
func (l *Layout) PositionAt(x, y float32) CaretPosition {
	if len(l.Lines) == 0 {
		return CaretPosition{}
	}
	li := sort.Search(len(l.Lines)-1, func(i int) bool {
		return y < l.Lines[i].Y+l.Lines[i].Height
	})
	stops := l.visualStops(li)
	lo, hi := 0, len(stops)
	if len(stops) > 8 {
		idx := sort.Search(len(stops), func(i int) bool {
			return stops[i].x >= x
		})
		if idx > 0 {
			lx := stops[idx-1].x
			lo = sort.Search(idx, func(i int) bool {
				return stops[i].x >= lx
			})
		}
		if idx < len(stops) {
			rx := stops[idx].x
			hi = idx + sort.Search(len(stops)-idx, func(i int) bool {
				return stops[idx+i].x > rx
			})
		}
	}
	best, distance := stops[lo], float32(-1)
	for _, s := range stops[lo:hi] {
		d := abs(s.x - x)
		// Affinity breaks ties at one offset, not across offsets sharing
		// an edge, such as the positions before and after a trimmed space.
		if distance < 0 || d < distance || d == distance && s.position.Index == best.position.Index && s.position.Affinity == Downstream {
			best, distance = s, d
		}
	}
	return best.position
}

func abs(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

func arriving(stops []caretStop, x float32, direction int) CaretPosition {
	var p CaretPosition
	for _, s := range stops {
		// Native runs can disagree by a few float32 rounding bits at their
		// shared edge, especially when fallback fonts precede a bidi run.
		if abs(s.x-x) > 0.01 {
			continue
		}
		p = s.position
		if s.arrival == direction {
			return p
		}
	}
	return p
}

// MoveCaret advances one visual grapheme, preserving the edge arrived at.
func (l *Layout) MoveCaret(p CaretPosition, direction int) CaretPosition {
	if len(l.Lines) == 0 || direction == 0 {
		return p
	}
	if direction < 0 {
		direction = -1
	} else {
		direction = 1
	}
	li := l.caretLine(p)
	x, _, _ := l.CaretAt(p)
	stops := l.visualStops(li)
	if direction > 0 {
		for _, s := range stops {
			if s.x > x+0.001 {
				return arriving(stops, s.x, direction)
			}
		}
	} else {
		for i := len(stops) - 1; i >= 0; i-- {
			if stops[i].x < x-0.001 {
				return arriving(stops, stops[i].x, direction)
			}
		}
	}
	next := li + direction
	if l.Lines[li].RTL {
		next = li - direction
	}
	if next < 0 || next >= len(l.Lines) {
		return p
	}
	stops = l.visualStops(next)
	x = stops[0].x
	if direction < 0 {
		x = stops[len(stops)-1].x
	}
	return arriving(stops, x, direction)
}

// SelectionRanges returns logical ranges covered by a visual gesture.
// A gesture through mixed-direction text can cover discontiguous ranges.
func (l *Layout) SelectionRanges(a, b CaretPosition) []Range {
	if len(l.Lines) == 0 {
		return nil
	}
	ai, bi := l.caretLine(a), l.caretLine(b)
	ax, _, _ := l.CaretAt(a)
	bx, _, _ := l.CaretAt(b)
	if ai > bi {
		ai, bi, ax, bx = bi, ai, bx, ax
	}
	var ranges []Range
	for li := ai; li <= bi; li++ {
		line := &l.Lines[li]
		lo, hi := line.X, line.X+line.Width
		if ai == bi {
			lo, hi = min(ax, bx), max(ax, bx)
		} else {
			if li == ai {
				if line.RTL {
					hi = ax
				} else {
					lo = ax
				}
			}
			if li == bi {
				if line.RTL {
					lo = bx
				} else {
					hi = bx
				}
			}
		}
		mu := l.lazyLocker()
		mu.Lock()
		l.visualStopsLocked(li)
		ed := line.edit
		bounds := l.boundaries
		carets := ed.carets
		upstream := ed.upstream
		mu.Unlock()
		if len(carets) > 0 && len(upstream) > 0 {
			first, _ := slices.BinarySearch(bounds, line.Start)
			last := first
			for last+1 < len(bounds) && bounds[last] < line.End {
				last++
			}
			// Include trailing zero-width graphemes (e.g. trimmed wrap spaces)
			// only when the selection spans past line.End onto a following line.
			trailStart := line.End
			if li < bi {
				for k := last - 1; k >= first; k-- {
					start, end := bounds[k], bounds[k+1]
					if start < line.Start || end > line.End {
						break
					}
					x0 := carets[max(0, min(start-line.Start, len(carets)-1))]
					x1 := upstream[max(0, min(end-line.Start, len(upstream)-1))]
					if x0 != x1 || x0 < lo-0.01 || x0 > hi+0.01 {
						break
					}
					trailStart = start
				}
			}
			for k := first; k < last; k++ {
				start, end := bounds[k], bounds[k+1]
				if start < line.Start || end > line.End {
					continue
				}
				x0 := carets[max(0, min(start-line.Start, len(carets)-1))]
				x1 := upstream[max(0, min(end-line.Start, len(upstream)-1))]
				left, right := min(x0, x1), max(x0, x1)
				if right > left {
					if left >= lo-0.01 && right <= hi+0.01 {
						ranges = append(ranges, Range{start, end})
					}
				} else if (left > lo+0.01 && left < hi-0.01) || start >= trailStart {
					ranges = append(ranges, Range{start, end})
				}
			}
		}
		if li < bi && li+1 < len(l.Lines) && l.Lines[li+1].Start > line.End {
			ranges = append(ranges, Range{line.End, l.Lines[li+1].Start})
		}
	}
	slices.SortFunc(ranges, func(a, b Range) int { return cmp.Compare(a.Start, b.Start) })
	out := ranges[:0]
	for _, r := range ranges {
		if n := len(out); n > 0 && out[n-1].End >= r.Start {
			out[n-1].End = max(out[n-1].End, r.End)
		} else {
			out = append(out, r)
		}
	}
	return out
}
