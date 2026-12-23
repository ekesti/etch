package text

import (
	"math"
	"strings"
	"sync/atomic"
	"unicode"
)

// IntrinsicWidths computes p's min-content and max-content widths (in DIPs) in a
// single shaping pass cached in s for subsequent Layout / LayoutFrom calls.
func (s *System) IntrinsicWidths(p Params) (minW, maxW float32) {
	if s == nil || s.closed.Load() || p.Text == "" {
		return 0, 0
	}
	up := unwrappedParams(p)
	up.MaxLines = 0
	l := s.Layout(up)
	if l == nil {
		return 0, 0
	}
	if l.Width > 0 && !math.IsNaN(float64(l.Width)) {
		maxW = l.Width
	}
	if p.NoWrap {
		return maxW, maxW
	}

	indent := posFloat32(l.Params.Indent)
	spans := l.Params.Spans
	pads := padded(spans)
	firstSegLine0 := true
	for li := range l.Lines {
		line := &l.Lines[li]
		var wordW float32
		wordSpan := -1
		flushWord := func() {
			if pads && wordSpan >= 0 {
				wordW += padEnd(spans, wordSpan)
				wordSpan = -1
			}
			if li == 0 && firstSegLine0 && indent > 0 {
				wordW += indent
				firstSegLine0 = false
			}
			if wordW > minW {
				minW = wordW
			}
			wordW = 0
		}
		ng := len(line.Glyphs)
		for step := range ng {
			gi := step
			if line.RTL {
				// Traverse from the logical start (visual right) on RTL lines so
				// line-0 Indent attaches to the logical first word (TXTCORE-14).
				gi = ng - 1 - step
			}
			g := &line.Glyphs[gi]
			adv := g.Advance
			if math.IsNaN(float64(adv)) || adv < 0 {
				adv = 0
			}
			c := line.GlyphCluster(*g)
			if g.Object {
				flushWord()
				wordW = adv
				if pads && c >= 0 {
					j := spanIndex(spans, c)
					wordW += padBegin(spans, j) + padEnd(spans, j)
				}
				flushWord()
				continue
			}
			var r rune
			if c >= 0 && c < len(l.Runes) {
				r = l.Runes[c]
			}
			if hangs(r) && r != '\u202f' && r != '\u2007' {
				flushWord()
				if li == 0 && firstSegLine0 {
					firstSegLine0 = false
				}
				continue
			}
			if StandsAlone(r) && g.Runes <= 1 {
				flushWord()
				wordW = adv
				if pads && c >= 0 {
					j := spanIndex(spans, c)
					wordW += padBegin(spans, j) + padEnd(spans, j)
				}
				flushWord()
				continue
			}
			if pads && c >= 0 {
				if j := spanIndex(spans, c); j != wordSpan {
					if wordSpan >= 0 {
						wordW += padEnd(spans, wordSpan)
					}
					wordW += padBegin(spans, j)
					wordSpan = j
				}
			}
			wordW += adv
		}
		flushWord()
	}
	if minW > maxW {
		minW = maxW
	}
	if minW < 0 || math.IsNaN(float64(minW)) {
		minW = 0
	}
	return minW, maxW
}

// Metrics returns the ascent, descent and default line height of a style.
func (s *System) Metrics(style Style) (ascent, descent, lineHeight float32) {
	if s == nil || s.closed.Load() {
		return 0, 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return 0, 0, 0
	}
	s.takeAppFonts()
	if s.engine() == nil {
		return 0, 0, 0
	}
	m := metricsOf(s.font(style), style)
	return m.ascent, m.descent, m.lineHeight
}

// CapHeight returns the cap height of a style's font, 0 where its engine
// gives none.
func (s *System) CapHeight(style Style) float32 {
	if s == nil || s.closed.Load() {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return 0
	}
	s.takeAppFonts()
	f := s.font(style)
	if f == nil {
		return 0
	}
	return f.CapHeight
}

// font returns the font of a style.
func (s *System) font(style Style) *Font {
	key := Style{Family: style.Family, Size: style.FontSize(), Weight: style.weight(), Italic: style.Italic}
	if f, ok := s.fonts[key]; ok {
		if f != nil {
			atomic.StoreUint64(&f.lastUsed, s.fontUseSeq.Add(1))
		}
		return f
	}
	eng := s.engine()
	if eng == nil {
		return nil
	}
	key.Family = strings.Clone(style.Family)
	f := eng.font(key)
	if f != nil {
		atomic.StoreUint64(&f.lastUsed, s.fontUseSeq.Add(1))
	}
	if len(s.fonts) >= 1024 {
		clear(s.fonts)
	}
	s.fonts[key] = f
	return f
}

// lineMetrics are the vertical metrics of a style's lines.
type lineMetrics struct {
	ascent, descent, lineHeight float32
}

func metricsOf(f *Font, style Style) lineMetrics {
	size := style.FontSize()
	m := lineMetrics{ascent: size * 0.8, descent: size * 0.2}
	gap := float32(0)
	if f != nil && f.Ascent > 0 {
		m.ascent, m.descent, gap = f.Ascent, f.Descent, max(f.LineGap, 0)
	}
	m.lineHeight = m.ascent + m.descent + gap
	if style.LineHeight > 0 {
		m.lineHeight = style.LineHeight * size
	}
	return m
}

// isRTL reports whether a paragraph is right-to-left: whether its first
// strongly directional rune is, else neutral.
func isRTL(para []rune, neutral bool) bool {
	for _, r := range para {
		switch {
		case r == '\u200f', r == '\u061c': // RLM, ALM
			return true
		case r == '\u200e': // LRM
			return false
		case unicode.IsLetter(r) && unicode.In(r, unicode.Hebrew, unicode.Arabic, unicode.Syriac, unicode.Thaana, unicode.Nko, unicode.Samaritan, unicode.Mandaic, unicode.Adlam):
			return true
		case unicode.IsLetter(r):
			return false
		}
	}
	return neutral
}
