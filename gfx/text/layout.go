package text

import (
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// Style selects the font of a text.
type Style struct {
	// Family is a comma-separated list of font families, where "system-ui"
	// and "monospace" are the system's own; "" is the system UI font.
	Family string
	// Size in DIPs; 0 is 14.
	Size float32
	// Weight from 100 (thin) to 900 (black); 0 is 400.
	Weight int
	Italic bool
	// LineHeight is the height of a line as a multiple of Size; 0 takes
	// the font's own line spacing.
	LineHeight float32
	// LetterSpacing adds DIPs after every character; negative tightens.
	LetterSpacing float32
	// Features are OpenType features, comma separated: a tag turns one
	// on, and tag=value sets it, as "tnum, liga=0, salt=2".
	Features string
	// Lang is the language of the text, a BCP 47 tag as "ja" or
	// "zh-Hant": the system's text stack picks the glyphs of that
	// language, as the Han characters Chinese and Japanese write apart,
	// and falls back to fonts for it. Korean text breaks its lines
	// between words (keepWordsWhole). "" is the language of the System
	// (SetLanguage).
	Lang string
	// TabSize puts tab stops every TabSize spaces of the style's font,
	// letter spacing included, from the start of each line, as CSS's
	// tab-size; 0 leaves them where the system's text stack puts them.
	TabSize float32

	// tabStop is the distance between tab stops in DIPs that TabSize
	// makes, which the System sets for engines as it shapes.
	tabStop float32
}

func (s Style) weight() int {
	if s.Weight <= 0 {
		return 400
	}
	return min(s.Weight, 999)
}

// FontSize returns the size in DIPs.
func (s Style) FontSize() float32 {
	if !(s.Size > 0) || math.IsInf(float64(s.Size), 0) {
		return 14
	}
	return s.Size
}

func cleanFloat32(v float32) float32 {
	if v == 0 || math.IsNaN(float64(v)) {
		return 0
	}
	return v
}

func posFloat32(v float32) float32 {
	if !(v > 0) {
		return 0
	}
	return v
}

func spanNeedsSanitize(sp Span) bool {
	bad := func(v float32) bool {
		return math.IsNaN(float64(v)) || (v == 0 && math.Signbit(float64(v)))
	}
	return bad(sp.Size) || bad(sp.LetterSpacing) ||
		bad(sp.ObjectWidth) || bad(sp.ObjectHeight) || bad(sp.ObjectDescent) ||
		bad(sp.BaselineShift) || bad(sp.PaddingX) || bad(sp.PaddingStart)
}

// sanitizeParams canonicalizes NaN and -0.0 float fields to +0.0 so layoutKey
// map lookups and deletes never strand undeletable NaN entries in s.layouts
// (TXTCORE-12) and hashParams stays strictly consistent with Params.Equal.
func sanitizeParams(p Params) Params {
	p.Width = cleanFloat32(p.Width)
	p.Indent = cleanFloat32(p.Indent)
	p.Style.Size = cleanFloat32(p.Style.Size)
	p.Style.LineHeight = cleanFloat32(p.Style.LineHeight)
	p.Style.LetterSpacing = cleanFloat32(p.Style.LetterSpacing)
	p.Style.TabSize = cleanFloat32(p.Style.TabSize)
	p.Style.tabStop = cleanFloat32(p.Style.tabStop)
	for i := range p.Spans {
		if spanNeedsSanitize(p.Spans[i]) {
			spans := slices.Clone(p.Spans)
			for j := i; j < len(spans); j++ {
				sp := &spans[j]
				sp.Size = cleanFloat32(sp.Size)
				sp.LetterSpacing = cleanFloat32(sp.LetterSpacing)
				sp.ObjectWidth = cleanFloat32(sp.ObjectWidth)
				sp.ObjectHeight = cleanFloat32(sp.ObjectHeight)
				sp.ObjectDescent = cleanFloat32(sp.ObjectDescent)
				sp.BaselineShift = cleanFloat32(sp.BaselineShift)
				sp.PaddingX = cleanFloat32(sp.PaddingX)
				sp.PaddingStart = cleanFloat32(sp.PaddingStart)
			}
			p.Spans = spans
			break
		}
	}
	return p
}

// Align is the horizontal alignment of the lines of a layout.
type Align uint8

const (
	// Start aligns lines to the left, or to the right in right-to-left
	// paragraphs.
	Start Align = iota
	Center
	End
	// Left and Right align lines so whatever their direction, as the
	// start and the end of an interface laid out right to left do.
	Left
	Right
)

// Params describe a text to lay out.
type Params struct {
	Text  string
	Style Style
	// Width wraps lines to this many DIPs; 0 or less only breaks lines at
	// newlines.
	Width float32
	// MaxLines truncates the text to that many lines, ending it with
	// Ellipsis ("…" when empty); 0 is unlimited.
	MaxLines int
	Ellipsis string
	// TruncateMiddle puts the Ellipsis of a text that MaxLines cuts in
	// the middle of its last line rather than at its end: the line keeps
	// as many of the graphemes it starts with and of those ending its
	// paragraph as fit Width beside the ellipsis, about as wide on each
	// side, as a path keeps its first folders and its file's name. Where
	// the paragraph fits, and only the text after it is cut, or without a
	// width, the ellipsis ends the line all the same. TruncateStart, with
	// it, cuts the start instead.
	TruncateMiddle bool
	// TruncateStart puts the Ellipsis of a text that MaxLines cuts at the
	// start of its last line rather than at its end: the line keeps as
	// many of the graphemes ending its paragraph as fit Width beside the
	// ellipsis, as a path keeps its file's name and the folders nearest
	// it. Where the paragraph fits, and only the text after it is cut, or
	// without a width, the ellipsis ends the line all the same. With
	// TruncateMiddle too, the start is cut.
	TruncateStart bool
	// NoWrap breaks lines only at newlines, aligning them within Width
	// all the same.
	NoWrap bool
	Align  Align
	// RTL makes paragraphs without a strongly directional character, as
	// numbers or an empty line, right to left, as in an interface laid out
	// right to left; the others read in the direction of their first
	// strongly directional character, as Unicode's bidirectional
	// algorithm finds it by default (rules P2 and P3), whichever this is.
	RTL bool
	// KeepSpaces keeps the advance of whitespace at the end of wrapped
	// lines, as text editors do.
	KeepSpaces bool
	// NoBreakWords only breaks lines between words, letting a long word
	// overflow the width instead of breaking it.
	NoBreakWords bool
	// Indent moves the first line of the text this many DIPs from the
	// start of its paragraph's direction, the left or the right, and
	// wraps it that much narrower, as CSS's text-indent; 0 or less is
	// none. The lines after a newline are not indented.
	Indent float32
	// Justify stretches every line that Width wraps to Width, the
	// whitespace ending it left out, by widening the spaces between its
	// words and the room after Han characters and kana, as browsers
	// justify text. Align places the last line of each paragraph, and a
	// line with nothing to widen.
	Justify bool
	// Balance wraps each paragraph that Width wraps in lines of about the
	// same length, as CSS's text-wrap: balance does: in as many lines as
	// it takes, wrapped at the narrowest width that keeps them as many,
	// rather than full lines and a short last one. The lines are aligned
	// within Width all the same. A paragraph that MaxLines cuts wraps as
	// it would without it.
	Balance bool
	// Pretty keeps the last line of each paragraph that Width wraps from
	// holding a single word, as CSS's text-wrap: pretty does at least: the
	// line before gives it a word, wrapped as wide as that leaves them,
	// the lines before as they are. A paragraph that Balance balances or
	// MaxLines cuts wraps as it would without it.
	Pretty bool
	// Spans styles runs of the text apart from Style.
	Spans []Span
}

// Equal reports whether p and other describe identical layout parameters.
func (p Params) Equal(other Params) bool {
	return p.Text == other.Text &&
		p.Style == other.Style &&
		p.Width == other.Width &&
		p.MaxLines == other.MaxLines &&
		p.Ellipsis == other.Ellipsis &&
		p.TruncateMiddle == other.TruncateMiddle &&
		p.TruncateStart == other.TruncateStart &&
		p.NoWrap == other.NoWrap &&
		p.Align == other.Align &&
		p.RTL == other.RTL &&
		p.KeepSpaces == other.KeepSpaces &&
		p.NoBreakWords == other.NoBreakWords &&
		p.Indent == other.Indent &&
		p.Justify == other.Justify &&
		p.Balance == other.Balance &&
		p.Pretty == other.Pretty &&
		slices.Equal(p.Spans, other.Spans)
}

// layoutKey is the comparable map key for System.layouts. When len(p.Spans) == 0,
// spansKey is "" and paramsKey performs zero heap allocations.
type layoutKey struct {
	text     string
	style    Style
	ellipsis string
	spansKey string
	width    float32
	indent   float32
	maxLines int
	flags    uint16
}

func paramsKey(p *Params) layoutKey {
	var sk string
	if len(p.Spans) > 0 {
		sk = encodeSpansKey(p.Spans)
	}
	var fl uint16
	fl = uint16(p.Align)
	if p.TruncateMiddle {
		fl |= 1 << 4
	}
	if p.TruncateStart {
		fl |= 1 << 5
	}
	if p.NoWrap {
		fl |= 1 << 6
	}
	if p.RTL {
		fl |= 1 << 7
	}
	if p.KeepSpaces {
		fl |= 1 << 8
	}
	if p.NoBreakWords {
		fl |= 1 << 9
	}
	if p.Justify {
		fl |= 1 << 10
	}
	if p.Balance {
		fl |= 1 << 11
	}
	if p.Pretty {
		fl |= 1 << 12
	}
	return layoutKey{
		text:     p.Text,
		style:    p.Style,
		ellipsis: p.Ellipsis,
		spansKey: sk,
		width:    p.Width,
		indent:   p.Indent,
		maxLines: p.MaxLines,
		flags:    fl,
	}
}

func unwrappedKey(k layoutKey) layoutKey {
	k.width = 0
	k.flags &^= (1 << 10) | (1 << 11) | (1 << 12)
	return k
}

// Layout is shaped and wrapped text. Positions are in DIPs relative to the
// top-left corner of the text.
type Layout struct {
	Params Params
	Runes  []rune
	Lines  []Line
	// Width is the width of the longest line, the first line's indent
	// included, Height the sum of the line heights.
	Width, Height float32
	// Params.Layout caches (boundaries) and Line.{carets, stops, upstream} are
	// populated lazily under lazyMu to permit concurrent hit testing/caret calls.
	lazyMu     unsafe.Pointer // *sync.Mutex
	boundaries []int          // retained whole-grapheme offsets for visual navigation
	decoCache  map[decoCacheKey][]Stroke
	// Truncated reports that MaxLines cut the text.
	Truncated bool
	gen       uint64
	validUTF8 bool
	inCache   bool
	fonts     []*Font
}

type decoCacheKey struct {
	li, i, j int
	scale    uint32
	d        Decoration
	thick    uint32
	offset   uint32
	hasOff   bool
}

func (l *Layout) lazyLocker() *sync.Mutex {
	p := atomic.LoadPointer(&l.lazyMu)
	if p != nil {
		return (*sync.Mutex)(p)
	}
	mu := new(sync.Mutex)
	if atomic.CompareAndSwapPointer(&l.lazyMu, nil, unsafe.Pointer(mu)) {
		return mu
	}
	return (*sync.Mutex)(atomic.LoadPointer(&l.lazyMu))
}

// Line is a line of a Layout.
type Line struct {
	// X, Y, Width and Height are the line's box; X includes the alignment.
	X, Y, Width, Height float32
	// Baseline is the y of the baseline; Ascent and Descent the extent of
	// the fonts above and below it.
	Baseline, Ascent, Descent float32
	// GlyphYOffset and GlyphClusterOffset are added when reading each entry of
	// Glyphs (via Line.GlyphY and Line.GlyphCluster) so incremental updates can
	// reuse untouched suffix lines in O(1) without cloning their Glyph slices.
	GlyphYOffset float32
	// padding is the room the padding of spans' pieces takes in the line
	// (Span.PaddingX).
	padding float32
	// RTL reports a right-to-left paragraph.
	RTL bool
	// Start and End are the line's runes; a newline ending it is not
	// included.
	Start, End         int
	GlyphClusterOffset int
	// Glyphs are in visual order, from the left, on every engine: X
	// ascends but for shaping offsets, and Cluster descends through a
	// right-to-left run (Glyph.RTL). The glyphs of a cluster are next to
	// each other.
	Glyphs []Glyph
	edit   *lineEdit
}

type lineEdit struct {
	carets   []float32
	stops    []caretStop
	upstream []float32
}

func (l *Line) ensureEdit() *lineEdit {
	if l.edit == nil {
		l.edit = new(lineEdit)
	}
	return l.edit
}

// GlyphY returns g's baseline Y position in layout coordinates.
func (l *Line) GlyphY(g Glyph) float32 { return g.Y + l.GlyphYOffset }

// GlyphCluster returns g's rune cluster index in the owning Layout, preserving
// negative sentinel values unchanged.
func (l *Line) GlyphCluster(g Glyph) int {
	if g.Cluster < 0 {
		return g.Cluster
	}
	return g.Cluster + l.GlyphClusterOffset
}

// Glyph is a positioned glyph.
type Glyph struct {
	Font *Font
	ID   uint32
	// Size is the font size in DIPs.
	Size float32
	// X is the glyph's drawing origin, including shaping offsets, Y its
	// baseline. Advance moves the pen independently of those offsets.
	X, Y    float32
	Advance float32
	// RTL marks a glyph of a right-to-left run, whose cluster's first
	// rune is on its right.
	RTL bool
	// Object marks the box of an inline object (Span.ObjectWidth), which
	// draws no glyph: what shows there is the caller's.
	Object bool
	// Cluster is the first rune of the glyph's cluster, Runes how many
	// runes the cluster holds; glyphs of the ellipsis have Runes 0.
	Cluster, Runes int
}

// Layout shapes and wraps p.Text. The result is shared and must not be
// modified.
func (s *System) Layout(p Params) *Layout { return s.LayoutFrom(nil, p) }

type fastMeasurer interface {
	measureFast(p Params, style Style, m lineMetrics) (width, height, baseline float32, singleLine, ok bool)
}

type fastSimpleShaper interface {
	simpleRunCache(style Style) (*simpleRunFont, bool)
}

// Measure returns p's outer width, height, first-line baseline, and whether it
// fits on at most one line, using a zero-alloc fast path when possible and
// falling back to Layout when full shaping is required.
func (s *System) Measure(p Params) (width, height, baseline float32, singleLine bool) {
	if s == nil || s.closed.Load() {
		return 0, 0, 0, true
	}
	p = sanitizeParams(p)
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		return 0, 0, 0, true
	}
	s.takeAppFonts()
	if c, ok := s.layouts[paramsKey(&p)]; ok {
		s.useLayout(c)
		l := &c.layout
		var base float32
		if len(l.Lines) > 0 {
			base = l.Lines[0].Baseline
		}
		single := len(l.Lines) <= 1
		w, h := l.Width, l.Height
		s.mu.Unlock()
		return w, h, base, single
	}
	eng := s.engine()
	if eng == nil {
		s.mu.Unlock()
		return 0, 0, 0, true
	}
	if fm, ok := eng.(fastMeasurer); ok {
		style := p.Style
		if style.Lang == "" {
			style.Lang = s.lang
		}
		m := metricsOf(s.font(p.Style), p.Style)
		eng.resetScratch()
		if w, h, base, single, fastOK := fm.measureFast(p, style, m); fastOK {
			s.mu.Unlock()
			return w, h, base, single
		}
	}
	s.mu.Unlock()

	l := s.Layout(p)
	if l == nil {
		return 0, 0, 0, true
	}
	if len(l.Lines) > 0 {
		baseline = l.Lines[0].Baseline
	}
	return l.Width, l.Height, baseline, len(l.Lines) <= 1
}

const largeIncrementalBypassBytes = 16 << 10

func realignCached(l *Layout, p Params, forCache bool) *cached {
	c := &cached{
		layout: Layout{
			Params:    l.Params,
			Runes:     l.Runes,
			Lines:     l.Lines,
			Width:     l.Width,
			Height:    l.Height,
			Truncated: l.Truncated,
			gen:       l.gen,
			validUTF8: l.validUTF8,
			fonts:     l.fonts,
		},
		bytes: int(unsafe.Sizeof(cached{})),
	}
	c.layout.Params.Width, c.layout.Params.Justify, c.layout.Params.Balance, c.layout.Params.Pretty = p.Width, p.Justify, p.Balance, p.Pretty
	if forCache && !l.inCache {
		c.layout.Params = cloneParamsStrings(c.layout.Params, true)
	}
	realign(&c.layout, l)
	c.bytes = layoutBytes(c)
	return c
}

// LayoutFrom lays out p as Layout does, from l, if not nil, a layout of the
// same text at another width, as a box growing or shrinking lays its text
// out at each width: where l wraps none of its lines and fits p's width, p
// lays out alike, its lines aligned anew, rather than shaped again; at the
// left of their box, it shares them. So does the text's layout without a
// width, once made.
func (s *System) LayoutFrom(l *Layout, p Params) *Layout {
	if s == nil || s.closed.Load() {
		return nil
	}
	p = sanitizeParams(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return nil
	}
	s.takeAppFonts()
	if s.engine() == nil {
		return nil
	}
	if l != nil && l.gen == s.gen && len(p.Text) > largeIncrementalBypassBytes {
		if l.Params.Equal(p) {
			return l
		}
		if l.inCache {
			if prevC, ok := s.layouts[paramsKey(&l.Params)]; ok {
				s.removeLayout(prevC)
			}
		}
		clonedP := cloneParamsStrings(p, false)
		if cInc := s.layoutIncremental(l, clonedP); cInc != nil {
			return &cInc.layout
		}
		if alike(l, p) {
			return &realignCached(l, clonedP, false).layout
		}
		c := s.layout(clonedP)
		return &c.layout
	}
	pk := paramsKey(&p)
	if c, ok := s.layouts[pk]; ok {
		s.useLayout(c)
		return &c.layout
	}
	var c *cached
	var superseded *cached
	if l != nil && l.gen == s.gen && alike(l, p) {
		c = realignCached(l, p, true)
	} else {
		// Clone strings before caching so a cached excerpt never pins a larger backing string.
		clonedP := cloneParamsStrings(p, true)
		if l != nil {
			if cInc := s.layoutIncremental(l, clonedP); cInc != nil {
				c = cInc
				c.bytes = layoutBytes(c)
				if l.inCache {
					superseded = s.layouts[paramsKey(&l.Params)]
				}
			}
		}
		if c == nil {
			var u *cached
			if l == nil {
				if uc, ok := s.layouts[unwrappedKey(pk)]; ok && p.Width > 0 && alike(&uc.layout, p) {
					s.useLayout(uc)
					u = uc
				}
			}
			if u != nil {
				c = realignCached(&u.layout, p, true)
			} else {
				c = s.layout(clonedP)
				c.bytes = layoutBytes(c)
			}
		}
	}
	if superseded != nil && superseded.bytes > 128<<10 {
		s.removeLayout(superseded)
	}
	// A large paragraph is kept only where it fits next to the layouts
	// recent frames used: evicting those for it would have the ordinary
	// labels and lines of other windows laid out again. Otherwise it still
	// lays out correctly, every time.
	if c.bytes <= maxLayoutBytes || c.bytes <= maxLargeLayoutBytes && s.roomBesideLive(c.bytes) {
		for s.oldest != nil && (s.overLayoutBudget(c.bytes) || len(s.layouts) >= maxLayouts) {
			s.removeLayout(s.oldest)
		}
		c.layout.inCache = true
		s.layouts[paramsKey(&c.layout.Params)] = c
		s.layoutBytes += c.bytes
		s.useLayout(c)
	}
	return &c.layout
}

func cloneParamsStrings(p Params, cloneText bool) Params {
	if cloneText && len(p.Text) <= 64<<10 {
		p.Text = strings.Clone(p.Text)
	}
	p.Spans = cloneSpans(p.Spans)
	p.Ellipsis = strings.Clone(p.Ellipsis)
	p.Style.Family = strings.Clone(p.Style.Family)
	p.Style.Features = strings.Clone(p.Style.Features)
	p.Style.Lang = strings.Clone(p.Style.Lang)
	return p
}

// alike reports whether p lays out as l, of the same text, but for where
// its alignment puts its lines (realign): l wraps none of them, MaxLines
// cuts none, and they fit p's width, or p does not wrap them.
func alike(l *Layout, p Params) bool {
	q := l.Params
	if q.MaxLines > 0 || !unwrappedParams(q).Equal(unwrappedParams(p)) || !p.NoWrap && p.Width > 0 && l.Width > p.Width {
		return false
	}
	for _, line := range l.Lines {
		if line.End < len(l.Runes) && l.Runes[line.End] != '\n' {
			return false // wrapped
		}
	}
	return true
}

// realign moves the lines of n, a copy of l laid out at another width, as
// their alignment puts them in their box at that width, copying those it
// moves, and returns how many bytes it copied.
func realign(n, l *Layout) int {
	if len(l.Lines) == 0 {
		return 0
	}
	// Copy Line headers so lazy carets/stops/upstream caches never mutate l.
	n.Lines = slices.Clone(l.Lines)
	for i := range n.Lines {
		n.Lines[i].edit = nil
	}
	bytes := len(n.Lines) * int(unsafe.Sizeof(Line{}))
	box := func(p Params) float32 {
		if p.Width > 0 {
			return p.Width
		}
		return l.Width
	}
	from, to := box(l.Params), box(n.Params)
	if from == to {
		return bytes
	}
	for i := range l.Lines {
		d := alignedAt(l, i, n.Params, to) - alignedAt(l, i, l.Params, from)
		if d == 0 {
			continue
		}
		line := &n.Lines[i]
		line.X += d
		line.Glyphs = slices.Clone(line.Glyphs)
		for j := range line.Glyphs {
			line.Glyphs[j].X += d
		}
		bytes += len(line.Glyphs) * int(unsafe.Sizeof(Glyph{}))
	}
	return bytes
}

// alignedAt returns how far right of its box's left line i of l is, laid
// out with p in a box as wide as box, as layout aligns it.
func alignedAt(l *Layout, i int, p Params, box float32) float32 {
	line := &l.Lines[i]
	lo, hi := float32(0), box
	if indent := max(p.Indent, 0); i == 0 {
		if line.RTL {
			hi -= indent
		} else {
			lo += indent
		}
	}
	align := p.Align
	if line.RTL {
		switch align {
		case Start:
			align = End
		case End:
			align = Start
		}
	}
	switch align {
	case Center:
		return lo + (hi-lo-line.Width)/2
	case End, Right:
		return hi - line.Width
	}
	return lo
}

// unwrappedParams returns p without a width.
func unwrappedParams(p Params) Params {
	p.Width, p.Justify, p.Balance, p.Pretty = 0, false, false, false
	return p
}

// The memory estimate includes text, shaped glyphs and room for lazy caret
// geometry. A count limit also bounds the map for many very short labels.
// A layout above maxLayoutBytes is kept, up to maxLargeLayoutBytes, only
// within the live budget beside the layouts recent frames used.
const (
	liveLayoutFrames    = 3
	maxLiveLayoutBytes  = 32 << 20
	maxLayoutBytes      = 4 << 20
	maxLargeLayoutBytes = maxLiveLayoutBytes / 2
	maxLayouts          = 4096
)

// roomBesideLive tells whether n more bytes fit within the live budget by
// evicting only layouts no frame used within liveLayoutFrames. The list
// is in order of use, so those are the oldest.
func (s *System) roomBesideLive(n int) bool {
	free, count := maxLiveLayoutBytes-s.layoutBytes, len(s.layouts)
	for c := s.oldest; free < n || count >= maxLayouts; c = c.next {
		if c == nil || s.frame-c.used < liveLayoutFrames {
			return false
		}
		free, count = free+c.bytes, count-1
	}
	return true
}

// Above the ordinary budget, keep layouts used within a few global frames:
// otherwise sequential reuse of a larger working set evicts each layout just
// before its next use. The hard cap and entry limit still apply to live text.
// EndFrame also trims excess once later frames stop using it; no timer runs
// while all windows are idle.
func (s *System) overLayoutBudget(n int) bool {
	return s.layoutBytes+n > maxLiveLayoutBytes ||
		s.layoutBytes+n > maxLayoutBytes && s.oldest != nil && s.frame-s.oldest.used >= liveLayoutFrames
}

func layoutBytes(c *cached) int {
	l, p := &c.layout, c.layout.Params
	n := int(unsafe.Sizeof(*c)+unsafe.Sizeof(p)) + len(p.Text) + len(p.Spans)*int(unsafe.Sizeof(Span{})) + len(p.Ellipsis) + len(p.Style.Family) + len(p.Style.Features) + len(p.Style.Lang)
	n += cap(l.Runes) * int(unsafe.Sizeof(rune(0)))
	if cap(l.Lines) > 1 {
		n += cap(l.Lines) * int(unsafe.Sizeof(Line{}))
	}
	// Selection can create boundaries, caret positions and visual stops
	// after insertion; reserve their room before caching the layout.
	n += (len(l.Runes) + 1) * int(unsafe.Sizeof(int(0)))
	for _, line := range l.Lines {
		n += cap(line.Glyphs) * int(unsafe.Sizeof(Glyph{}))
		n += (line.End - line.Start + 1) * 2 * int(unsafe.Sizeof(float32(0))+unsafe.Sizeof(caretStop{}))
	}
	return n
}

func (s *System) unlinkLayout(c *cached) {
	if c.prev != nil {
		c.prev.next = c.next
	} else {
		s.oldest = c.next
	}
	if c.next != nil {
		c.next.prev = c.prev
	} else {
		s.newest = c.prev
	}
	// Returned layouts may outlive the cache. Do not let them retain it.
	c.prev, c.next = nil, nil
}

func (s *System) useLayout(c *cached) {
	c.used = s.frame
	if s.newest == c {
		return
	}
	if c.prev != nil || c.next != nil || s.oldest == c {
		s.unlinkLayout(c)
	}
	c.prev = s.newest
	if s.newest != nil {
		s.newest.next = c
	} else {
		s.oldest = c
	}
	s.newest = c
}

func (s *System) removeLayout(c *cached) {
	c.layout.inCache = false
	s.unlinkLayout(c)
	delete(s.layouts, paramsKey(&c.layout.Params))
	s.layoutBytes -= c.bytes
}

func (s *System) clearLayouts() {
	for s.oldest != nil {
		s.oldest.layout.inCache = false
		s.unlinkLayout(s.oldest)
	}
	clear(s.layouts)
	s.layoutBytes = 0
}

// LayoutsMade returns how many layouts the system has made, those Layout
// found in its cache left out.
func (s *System) LayoutsMade() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.made
}

// Generation returns a number that changes whenever the system forgets
// its layouts, as it lets go of its fonts (EndFrame) or takes other ones:
// the layouts it returned before are then to be made anew. Until then they
// still draw, with the fonts they were made with.
func (s *System) Generation() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}

// Shape lays out p.Text as Layout does, but caches nothing, for text that
// its caller keeps or rarely draws twice. The result belongs to the
// caller.
func (s *System) Shape(p Params) *Layout {
	if s == nil || s.closed.Load() {
		return nil
	}
	p = sanitizeParams(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed.Load() {
		return nil
	}
	s.takeAppFonts()
	if s.engine() == nil {
		return nil
	}
	return &s.layout(p).layout
}
