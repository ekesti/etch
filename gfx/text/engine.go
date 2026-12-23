// Package text lays out text and rasterizes glyphs with the system's own
// text stack: DirectWrite on Windows, Core Text on macOS and Pango with
// cairo on Linux. They find the fonts, fall back to other fonts for what
// one lacks, shape and break lines; the package assembles their lines into
// layouts, with carets, selection and truncation of its own, and keeps the
// glyphs in the atlases scenes draw from. All methods of System are safe
// from any goroutine; the ui package uses them from the main thread.
package text

import (
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"
)

// An engine is the system's own text stack: DirectWrite on Windows, Core
// Text on macOS and Pango on Linux. It finds fonts, falling back to the
// system's choices for what a font lacks, shapes and breaks paragraphs
// into lines, and rasterizes glyphs. The System calls it with its lock
// held, so engines need no locking of their own.
type engine interface {
	// font returns the font a style asks for, at its size, which sets the
	// default line height: the first family of the style the system has,
	// or its user interface font.
	font(style Style) *Font
	// shape breaks text, a paragraph without newlines, into lines of at
	// most width DIPs, or into one line when width is 0, and shapes them.
	// rtl sets the paragraph's direction; wholeWords lets a word longer
	// than a line overflow it instead of breaking it. spans style runs of
	// the text apart from style, with their ends relative to it. The runs
	// of a line and the glyphs of a run are in visual order, from the
	// left, a right-to-left run's too.
	shape(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine
	// glyph rasterizes glyph id of f at scale pixels per DIP, its origin
	// dx pixels (0 ≤ dx < 1) right of the left edge of a pixel, for text
	// of a shade when f is shaded or the shade is Thick, with subpixel
	// antialiasing if subpixel.
	glyph(f *Font, id uint32, scale, dx float32, shade glyphShade, subpixel bool) bitmap
	// positions returns how many horizontal positions within a pixel
	// glyphs of f at scale pixels per DIP are drawn at, with subpixel
	// antialiasing if subpixel, and whether a pen goes to the nearest
	// (round) or to the one left of it.
	positions(f *Font, scale float32, subpixel bool) (n int, round bool)
	// baseline returns the whole pixel a baseline y device pixels from the
	// top is drawn at.
	baseline(y float32) float32
	// decorate returns the strokes of a decoration (see System.Decorate).
	decorate(r decoRange) []Stroke
	// join reports whether the engine's text stack adds the coverage of
	// the glyphs of a run whose edges share pixels before blending it.
	join() bool
	// textParams returns how renderers correct the coverage of glyphs,
	// and whether glyphs take subpixel antialiasing, as the system's
	// settings say.
	textParams() (p textParams, subpixel bool)
	// register adds the fonts of a font file under family, or under their
	// own family names when family is "".
	register(data []byte, family string) error
	// appFamilies lists the families of the app's fonts, in no order,
	// under the names it registered them with, or their own when it gave
	// none.
	appFamilies() []FontFamily
	// systemFamilies returns a function listing the system's families, in
	// no order and without the app's, which runs without the System's lock
	// on any goroutine, or nil when the engine knows none.
	systemFamilies() func() []FontFamily
	// resetScratch frees the room shape took from the engine's scratch,
	// as a layout starts.
	resetScratch()
}

// concurrentRasterEngine reports whether an engine's glyph/positions/textParams
// methods can safely run concurrently with its shape/font/decorate methods
// without sharing the layout mutex.
type concurrentRasterEngine interface {
	concurrentRaster() bool
}

func isConcurrentRaster(e engine) bool {
	cr, ok := e.(concurrentRasterEngine)
	return ok && cr.concurrentRaster()
}

// shapeScratch is room engines take the glyphs, runs and lines shape returns
// from, which live until the System lays out the next text: a layout
// copies them into its own lines. Engines embed it.
type shapeScratch struct {
	glyphs []Glyph
	runs   []shapedRun
	lines  []shapedLine
}

// maxScratch is how many glyphs shapeScratch keeps room for between layouts:
// a long text's room goes with it.
const maxScratch = 4096

func (s *shapeScratch) resetScratch() {
	if cap(s.glyphs) > maxScratch {
		s.glyphs, s.runs, s.lines = nil, nil, nil
	}
	s.glyphs, s.runs, s.lines = s.glyphs[:0], s.runs[:0], s.lines[:0]
}

// dropScratch lets go of the room, and of the Fonts its glyphs and runs
// still refer to past their lengths, so that those can be released.
func (s *shapeScratch) dropScratch() { *s = shapeScratch{} }

// reserve grows s when remaining capacity is below glyphs, runs, or lines,
// avoiding repeated doubling allocations on long paragraphs.
func (s *shapeScratch) reserve(glyphs, runs, lines int) {
	if cap(s.glyphs)-len(s.glyphs) < glyphs {
		s.glyphs = make([]Glyph, 0, max(2*cap(s.glyphs), glyphs, 256))
	}
	if cap(s.runs)-len(s.runs) < runs {
		s.runs = make([]shapedRun, 0, max(2*cap(s.runs), runs))
	}
	if cap(s.lines)-len(s.lines) < lines {
		s.lines = make([]shapedLine, 0, max(2*cap(s.lines), lines))
	}
}

// glyphRoom returns room for n glyphs until the next layout.
func (s *shapeScratch) glyphRoom(n int) []Glyph {
	if cap(s.glyphs)-len(s.glyphs) < n {
		// Slices taken before keep the old room.
		s.glyphs = make([]Glyph, 0, max(2*cap(s.glyphs), n, 256))
	}
	k := len(s.glyphs)
	s.glyphs = s.glyphs[:k+n]
	return s.glyphs[k : k+n : k+n]
}

// addRun adds a run after those taken since mark, the length of runs
// then, and returns them.
func (s *shapeScratch) addRun(mark int, r shapedRun) []shapedRun {
	s.runs = append(s.runs, r)
	return s.runs[mark:len(s.runs):len(s.runs)]
}

// addLine adds a line after those taken since mark, the length of lines
// then, and returns them.
func (s *shapeScratch) addLine(mark int, l shapedLine) []shapedLine {
	s.lines = append(s.lines, l)
	return s.lines[mark:len(s.lines):len(s.lines)]
}

// shapedLine is a line of a paragraph as an engine laid it out.
type shapedLine struct {
	// start and end are the runes of the paragraph the line holds,
	// whitespace ending it included.
	start, end int
	runs       []shapedRun
	// mark is the rune of the paragraph an ellipsis stands at, whose
	// glyphs have Cluster -1: the first it hides.
	mark int
}

// shapedRun is a run of glyphs of one font and direction.
type shapedRun struct {
	font *Font
	// start and end are the runes of the paragraph the run holds.
	start, end int
	// glyphs are positioned relative to the start of the line's pen, Y
	// down from the baseline, with Cluster the paragraph's rune that
	// starts the glyph's cluster; Runes is set later. They are in visual
	// order: a right-to-left run's clusters descend.
	glyphs []Glyph
}

// bitmap is a rasterized glyph.
type bitmap struct {
	// left, top, w and h are the image's box in pixels relative to the
	// glyph's origin, y down.
	left, top, w, h int
	// pix holds a byte of coverage per pixel, or for color glyphs four
	// bytes of premultiplied RGBA, or for subpixel ones the coverage of
	// the red, green and blue subpixels and a fourth byte.
	pix             []byte
	color, subpixel bool
}

// Font is a font of the system, or of the app, at a size. Layouts and
// glyphs refer to fonts by pointer: an engine returns the same Font for
// the same font and size. A Font draws for as long as anything refers to
// it, after the System let go of it too (nativeFonts).
type Font struct {
	// Size is the em size in DIPs.
	Size float32
	// Ascent, Descent and LineGap are the font's vertical metrics in
	// DIPs.
	Ascent, Descent, LineGap float32
	// CapHeight is how far a capital's flat top stands above the baseline,
	// in DIPs; 0 where the engine gives none.
	CapHeight float32

	native uintptr // the engine's font
	data   any     // engine-specific Go data retained with the Font
	// shaded fonts' glyphs differ by the shade of the text; thin ones are
	// too thin for antialiasing (GlyphImage.Thin). The engine draws the
	// glyphs of fonts that thicken thicker for Thick. colorState records
	// whether the font draws multi-channel color glyphs (emoji); it is
	// accessed atomically because Pango discovers color lazily on first
	// rasterization while concurrent readers inspect Font.Color/faceFlagsOf.
	shaded, thin, thickens bool
	colorState             uint32 // fontColorUnknown / fontColorMono / fontColorEmoji (atomic)
	decoCached             uint8  // decoUnderline / decoStrike cached on Font
	// The underline and strikethrough geometry of the font, in DIPs above
	// the baseline (top for DirectWrite and Pango; center for Core Text),
	// and their thickness. DirectWrite and Pango fill these in fontOf;
	// Core Text computes them lazily per font under decoCached.
	underlineTop, underlineThick, strikeTop, strikeThick float32
	// face is populated once at Font creation in engine.fontOf and must remain
	// immutable thereafter so concurrent pool.faceKey readers never race.
	face      glyphFaceKey
	faceCache uint64 // high 32 bits: atlasPool.epoch, low 32 bits: interned faceID (atomic)
	lastUsed  uint64
}

const (
	fontColorUnknown uint32 = iota
	fontColorMono
	fontColorEmoji
)

func fontColorState(color bool) uint32 {
	if color {
		return fontColorEmoji
	}
	return fontColorMono
}

func (f *Font) isColor() bool {
	return atomic.LoadUint32(&f.colorState) == fontColorEmoji
}

func (f *Font) colorInfo() (known, color bool) {
	st := atomic.LoadUint32(&f.colorState)
	return st != fontColorUnknown, st == fontColorEmoji
}

func (f *Font) setColor(color bool) {
	atomic.StoreUint32(&f.colorState, fontColorState(color))
}

// Color reports whether f draws multi-channel color glyphs (e.g. color emoji).
func (f *Font) Color() bool { return f != nil && f.isColor() }

type glyphFaceKey struct {
	faceName     string
	sizeBits     uint32
	privateGen   uint64
	appFontGen   uint32
	renderingKey uint32
	color        bool
	shaded       bool
	thickens     bool
	valid        bool
}

const (
	faceFlagShaded uint8 = 1 << iota
	faceFlagThickens
	faceFlagColor
)

func faceFlagsOf(f *Font) uint8 {
	var flags uint8
	if f.shaded {
		flags |= faceFlagShaded
	}
	if f.thickens {
		flags |= faceFlagThickens
	}
	if f.isColor() {
		flags |= faceFlagColor
	}
	return flags
}

// fontTrimmer is implemented by engines that support incremental LRU eviction
// of old Font descriptors above maxFonts instead of wiping the entire cache.
type fontTrimmer interface {
	trimFonts(keep int) []*Font
}

const (
	decoUnderline uint8 = 1 << iota
	decoStrike
)

// nativeFonts releases the native fonts of an engine's Fonts once nothing
// refers to them. The System lets go of an engine's Fonts when they are
// many (EndFrame), but layouts kept out of its caches, as the text a
// cross-fade fades out or the lines an editor keeps, may still draw with
// them: their native fonts go with the Fonts, not before. Engines embed
// it, own the native font of each Font they make, and release the native
// fonts of the Fonts found unreachable as the System asks
// (fontForgetter.releaseFonts), with its lock held.
type nativeFonts struct {
	// dead is apart from the engine, so that the cleanups, which refer
	// to it, keep neither the engine nor the Fonts its maps hold.
	dead *deadFonts
}

// deadFonts are the native fonts of Fonts found unreachable, to release.
type deadFonts struct {
	mu     sync.Mutex
	native []uintptr
	// release, once the engine closed (closeFonts), releases the native
	// font of each Font found unreachable since, as it is found.
	release func(native uintptr)
}

// own has the native font of f released once f is unreachable.
func (n *nativeFonts) own(f *Font) {
	if n.dead == nil {
		n.dead = &deadFonts{}
	}
	runtime.AddCleanup(f, n.dead.add, f.native)
}

// add runs on a cleanup goroutine of the runtime: the native font waits
// for releaseDead, as engines run with the System's lock held, until the
// engine closed (closeFonts), when nothing runs it anymore.
func (d *deadFonts) add(native uintptr) {
	d.mu.Lock()
	release := d.release
	if release == nil {
		d.native = append(d.native, native)
	}
	d.mu.Unlock()
	if release != nil {
		closing.Lock()
		defer closing.Unlock()
		release(native)
	}
}

// releaseDead releases the native fonts of the Fonts found unreachable
// since it last ran.
func (n *nativeFonts) releaseDead(release func(native uintptr)) {
	if n.dead == nil {
		return
	}
	n.dead.mu.Lock()
	dead := n.dead.native
	n.dead.native = nil
	n.dead.mu.Unlock()
	for _, native := range dead {
		release(native)
	}
}

// closeFonts releases the native fonts of the Fonts found unreachable as
// the engine closes (engineCloser), and has those of the Fonts found
// unreachable later released as they are found: layouts kept elsewhere
// may still hold Fonts of the engine, but no engine draws with them
// anymore. closing is held.
func (n *nativeFonts) closeFonts(release func(native uintptr)) {
	if n.dead == nil {
		return // no Font was made
	}
	n.dead.mu.Lock()
	dead := n.dead.native
	n.dead.native = nil
	n.dead.release = release
	n.dead.mu.Unlock()
	for _, native := range dead {
		release(native)
	}
}

// closing is held while closed engines release what they held, one at a
// time: cleanups run in parallel, and each running a native call would
// take a thread of its own, as many as the Systems found unreachable at
// once. It also keeps the native fonts of a closed engine's Fonts from
// being released while the engine closes.
var closing sync.Mutex

// generic names the families "system-ui", "sans-serif", "serif" and
// "monospace" stand for, and their aliases: "" when family is none.
func generic(family string) string {
	switch strings.ToLower(family) {
	case "", "system-ui", "ui-sans-serif", "-apple-system", "blinkmacsystemfont":
		return "system-ui"
	case "sans-serif":
		return "sans-serif"
	case "serif", "ui-serif":
		return "serif"
	case "monospace", "ui-monospace":
		return "monospace"
	}
	return ""
}

// feature is an OpenType feature of Style.Features: its tag and value, 0
// to turn it off, 1 on, or the alternate to pick.
type feature struct {
	tag   [4]byte
	value uint32
}

// features parses Style.Features, leaving out what is not a tag of four
// printable characters with an optional =value.
func features(list string) []feature {
	if list == "" {
		return nil
	}
	var out []feature
	for item := range strings.SplitSeq(list, ",") {
		tag, value, set := strings.Cut(strings.TrimSpace(item), "=")
		tag = strings.TrimSpace(tag)
		f := feature{value: 1}
		if set {
			v, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
			if err != nil {
				continue
			}
			f.value = uint32(v)
		}
		if len(tag) != 4 || strings.ContainsFunc(tag, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
			continue
		}
		copy(f.tag[:], tag)
		out = append(out, f)
	}
	return out
}

// familyList splits a comma-separated list of families, without quotes.
func familyList(family string) []string {
	var out []string
	for f := range strings.SplitSeq(family, ",") {
		if f = strings.Trim(strings.TrimSpace(f), `"'`); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// utf16Text encodes runes as UTF-16, with the rune index of every code
// unit and of the end.
func utf16Text(runes []rune) (text []uint16, index []int) {
	return appendUTF16(make([]uint16, 0, len(runes)+1), make([]int, 0, len(runes)+1), runes)
}

// appendUTF16 appends the UTF-16 encoding of runes to text, and the rune
// index of every code unit and of the end to index.
func appendUTF16(text []uint16, index []int, runes []rune) ([]uint16, []int) {
	for i, r := range runes {
		if r >= 0x10000 && r <= utf8.MaxRune {
			a, b := utf16.EncodeRune(r)
			text = append(text, uint16(a), uint16(b))
			index = append(index, i, i)
			continue
		}
		if r > 0xFFFF || (r >= 0xD800 && r < 0xE000) {
			r = utf8.RuneError
		}
		text = append(text, uint16(r))
		index = append(index, i)
	}
	index = append(index, len(runes))
	return text, index
}

// utf8Text encodes runes as UTF-8, with the rune index of every byte and
// of the end.
func utf8Text(runes []rune) (text []byte, index []int) {
	text = make([]byte, 0, len(runes)+1)
	index = make([]int, 0, len(runes)+1)
	for i, r := range runes {
		n := len(text)
		text = utf8.AppendRune(text, r)
		for range len(text) - n {
			index = append(index, i)
		}
	}
	index = append(index, len(runes))
	return text, index
}
