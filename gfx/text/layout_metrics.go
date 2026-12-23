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

	indent := max(p.Indent, 0)
	firstSegLine0 := true
	for li := range l.Lines {
		line := &l.Lines[li]
		var wordW float32
		flushWord := func() {
			if li == 0 && firstSegLine0 && indent > 0 {
				wordW += indent
				firstSegLine0 = false
			}
			if wordW > minW {
				minW = wordW
			}
			wordW = 0
		}
		for gi := range line.Glyphs {
			g := &line.Glyphs[gi]
			adv := g.Advance
			if math.IsNaN(float64(adv)) || adv < 0 {
				adv = 0
			}
			if g.Object {
				flushWord()
				wordW = adv
				flushWord()
				continue
			}
			var r rune
			if c := line.GlyphCluster(*g); c >= 0 && c < len(l.Runes) {
				r = l.Runes[c]
			}
			if unicode.IsSpace(r) {
				flushWord()
				if li == 0 && firstSegLine0 {
					firstSegLine0 = false
				}
				continue
			}
			if StandsAlone(r) && g.Runes <= 1 {
				flushWord()
				wordW = adv
				flushWord()
				continue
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
	rend := s.rendering
	var priv uint64
	if s.hasPrivateFonts {
		priv = s.id
	}
	if f != nil {
		atomic.StoreUint64(&f.lastUsed, s.fontUseSeq.Add(1))
		if !f.face.valid {
			f.face = glyphFaceKey{
				style:      key,
				uiFamily:   s.uiFamily,
				rendering:  rend,
				privateSys: priv,
				sizeBits:   math.Float32bits(f.Size),
				color:      f.isColor(),
				valid:      true,
			}
			atomic.StoreUint64(&f.faceCache, 0)
		} else {
			changed := false
			if priv != 0 && f.face.privateSys != priv {
				f.face.privateSys = priv
				changed = true
			}
			if s.hasRendering && f.face.rendering != rend {
				f.face.rendering = rend
				changed = true
			}
			if changed {
				atomic.StoreUint64(&f.faceCache, 0)
			}
		}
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
		case unicode.In(r, unicode.Hebrew, unicode.Arabic, unicode.Syriac, unicode.Thaana, unicode.Nko, unicode.Samaritan, unicode.Mandaic, unicode.Adlam):
			return true
		case unicode.IsLetter(r):
			return false
		}
	}
	return neutral
}
