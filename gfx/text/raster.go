package text

import (
	"math"
	"sync/atomic"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/scene"
)

// A Shade is how light the color of text is, from 0 (dark) to Shades-1
// (light). Core Text's font smoothing, which AppKit draws text with,
// emboldens glyphs more the lighter their color is, in four steps of its
// relative luminance: the glyphs of its fonts are rasterized for each.
type glyphShade uint8

// Shades is the number of shades of text.
const shadesCount = 4

// Thick is a shade beyond the others, for text drawn thicker: with Core
// Text's font smoothing at its strongest, whatever the text's color and
// the user's setting, as Ghostty's font-thicken draws it. Engines that do
// not thicken glyphs draw them as for other text.
const shadeThick glyphShade = shadesCount

// Flat is a shade beyond the others, for text drawn without font
// smoothing, whatever its color: thinner, as browsers draw text styled
// -webkit-font-smoothing: antialiased on macOS. Engines that do not
// smooth fonts draw it as other text.
const shadeFlat glyphShade = shadesCount + 1

// shadeFor returns the shade that glyphs of f for text of shade are drawn
// for.
func (f *Font) shadeFor(shade glyphShade) glyphShade {
	switch {
	case shade == shadeThick && f.thickens:
		return shadeThick
	case !f.shaded:
		return 0
	case shade == shadeFlat:
		return shadeFlat
	}
	return min(shade, shadesCount-1)
}

// ShadeOf returns the shade of text of an sRGB color: its relative
// luminance rounded to a quarter, as Core Text rounds it, and at most 3/4.
func shadeOf(r, g, b uint8) glyphShade {
	y := 0.2126*linear[r] + 0.7152*linear[g] + 0.0722*linear[b]
	return glyphShade(min(y*shadesCount+0.5, shadesCount-1))
}

// linear maps sRGB values to linear light.
var linear = func() (t [256]float32) {
	for i := range t {
		v := float64(i) / 255
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		t[i] = float32(v)
	}
	return t
}()

type glyphKey struct {
	faceID    uint32
	id        uint32
	scale     uint32 // pixels per DIP, in 1/256
	stroke    uint16
	shadow    uint16
	subX      uint8 // the position within a pixel, of placement.n
	shade     glyphShade
	subpixel  bool
	faceFlags uint8 // bit 0: shaded, bit 1: thickens, bit 2: color
	font      *Font // non-nil only when faceID == 0 (!f.face.valid)
}

// placement is how the system's text stack places glyphs of a font at a
// scale horizontally: at n positions within a pixel, the nearest to their
// pen if round, else the one left of it.
type placement struct {
	n     int
	round bool
}

type placeKey struct {
	faceID    uint32
	scale     uint32
	faceFlags uint8
	subpixel  bool
	font      *Font
}

// GlyphImage is a rasterized glyph or shape mask stored in a paged atlas.
type glyphImg struct {
	// Gen is the page generation when this entry was placed, allowing retained
	// GPU buffers to detect reclaimed pages in O(1).
	Gen uint64
	// Left and Top place the bitmap relative to the glyph's origin on the
	// baseline, in pixels: Top is usually negative.
	Left, Top float32
	// Page, X, Y, W, and H locate the bitmap inside its PagedAtlas page.
	Page       uint16
	X, Y, W, H uint16
	// OK is false for glyphs without pixels, such as spaces.
	OK bool
	// Colored marks emoji/color glyphs in colorAtlas; Subpixel marks LCD
	// subpixel coverage masks in colorAtlas.
	Colored, Subpixel bool
	// Thin marks glyphs of fonts too thin for standard antialiasing.
	Thin bool
	// Shape is true for vector/icon masks placed in shapeAtlas.
	Shape bool
}

// AtlasKind returns the atlasPool sheet containing g.
func (g glyphImg) atlasKind() scene.AtlasKind {
	if g.Shape {
		return scene.AtlasShape
	}
	if g.inColor() {
		return scene.AtlasColor
	}
	return scene.AtlasMask
}

// inColor reports whether the glyph is in the color atlas.
func (g glyphImg) inColor() bool { return g.Colored || g.Subpixel }

// atlasEntry is a cached glyph or mask.
type atlasEntry struct {
	glyphImg
	used atomic.Uint64 // the last frame that drew it
}

func newAtlasEntry(g glyphImg, frame uint64) *atlasEntry {
	e := &atlasEntry{glyphImg: g}
	e.used.Store(frame)
	return e
}

func touchEntry(p *atlasPool, e *atlasEntry, frame uint64) {
	for {
		prev := e.used.Load()
		if prev == frame {
			return
		}
		if e.used.CompareAndSwap(prev, frame) {
			if e.OK {
				p.atlasForImage(e.glyphImg).Touch(atlas.PageID(e.Page), frame)
			}
			return
		}
	}
}

// beginFrame starts painting a frame: the masks drawn for the previous
// frame alone are forgotten. When s shares an atlasPool, the pool owner steps
// pool-wide BeginFrame once per frame.
func (s *System) beginFrame() {
	if s == nil || s.pool == nil {
		return
	}
	if !s.sharedPool {
		s.pool.BeginFrame()
	}
}

// repackEpoch returns the cumulative repack/eviction epoch across all pool atlases.
func (s *System) repackEpoch() uint64 {
	if s == nil || s.pool == nil {
		return 0
	}
	return s.pool.RepackEpoch()
}

// transientUses returns how many times Mask returned a mask drawn for the
// frame being painted alone, since the pool started.
func (s *System) transientUses() uint64 {
	if s == nil || s.pool == nil {
		return 0
	}
	s.pool.mu.RLock()
	defer s.pool.mu.RUnlock()
	return s.pool.transientUses
}

// full reports whether an atlas filled up during the frame being painted
// and left out glyphs or masks it draws. makeRoom then makes room for them.
func (s *System) full() bool {
	if s == nil || s.pool == nil {
		return false
	}
	return s.pool.Full()
}

// MaskFull reports whether the glyph or shape coverage atlas left out a
// glyph or mask, as distinct from the color atlas.
func (s *System) maskFull() bool {
	if s == nil || s.pool == nil {
		return false
	}
	return s.pool.MaskFull()
}

// ShapeFull reports whether the shape atlas left out a mask during the
// frame being painted.
func (s *System) shapeFull() bool {
	if s == nil || s.pool == nil {
		return false
	}
	return s.pool.ShapeFull()
}

// makeRoom reclaims cold unpinned pages or expands oversized shape pages in
// any atlas that filled up during the frame without disturbing pinned pages.
func (s *System) makeRoom() {
	if s == nil || s.pool == nil {
		return
	}
	s.pool.MakeRoom()
}

// Glyph rasterizes glyph id of a font at scale pixels per DIP whose pen
// is x device pixels from the left, for text of a shade, placed as the
// system's text stack places glyphs: at one of the positions within a
// pixel it draws them at. Left is relative to the pixel x is in. Glyphs on
// opaque backgrounds may be subpixel ones, when the system's settings
// (TextParams) ask for subpixel antialiasing.
func (s *System) rasterGlyph(f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool) glyphImg {
	return s.glyph(f, id, scale, x, shade, opaque, 0, 0, nil)
}

// StrokeGlyph returns the coverage mask of a stroke width device pixels
// wide along the outline of the glyph Glyph returns for the same
// arguments, centered on it and round at its corners, placed as that
// glyph is: a mask glyph, for color glyphs too, which strokes the edge of
// their pixels. Text stroked under its fill (CSS's paint-order: stroke
// fill) shows the half outside the glyph.
func (s *System) strokeGlyph(f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool, width float32) glyphImg {
	w := min(max(width*16+0.5, 1), 128*16) // at most 128 pixels
	return s.glyph(f, id, scale, x, shade, opaque, uint16(w), 0, (*System).rasterizeStroke)
}

// ShadowGlyph returns the coverage mask of the glyph Glyph returns for the
// same arguments blurred by a Gaussian of standard deviation sigma device
// pixels, placed as that glyph is, wider by the blur: a mask glyph, for
// color glyphs too, of their pixels' alpha, which a text's shadow (CSS's
// text-shadow) paints in its color.
func (s *System) shadowGlyph(f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool, sigma float32) glyphImg {
	b := min(max(sigma*16+0.5, 0), 64*16) // at most 64 pixels
	return s.glyph(f, id, scale, x, shade, opaque, 0, 1+uint16(b), (*System).rasterizeShadow)
}

// glyph returns the glyph of Glyph, or with stroke the mask of a stroke
// stroke/16 pixels wide along it, or with shadow the mask of it blurred
// by (shadow-1)/16 pixels, which derive rasterizes (StrokeGlyph,
// ShadowGlyph): apps that stroke and shadow no text do not link it.
// Lock acquires the atlas lock (and layout lock when the engine does not
// support concurrent rasterization) for batched Locked calls.
func (s *System) lock() {
	box := s.ensureEngineBox()
	layoutLocked := box != nil && !box.concurrent
	if layoutLocked {
		s.mu.Lock()
	}
	s.pool.mu.Lock()
	s.lockedLayout = layoutLocked
}

// Unlock releases the locks acquired with Lock.
func (s *System) unlock() {
	layoutLocked := s.lockedLayout
	s.lockedLayout = false
	s.pool.mu.Unlock()
	if layoutLocked {
		s.mu.Unlock()
	}
}

// GlyphLocked is Glyph with lock already held by Lock.
func (s *System) glyphBatchLocked(f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool) glyphImg {
	eng := s.activeEngineLocked()
	if eng == nil {
		return glyphImg{}
	}
	return s.glyphLocked(eng, f, id, scale, x, shade, opaque, 0, 0, nil)
}

func recordGlyphEntryLocked(p *atlasPool, key glyphKey, g glyphImg, frame uint64, failedBefore int) glyphImg {
	e := newAtlasEntry(g, frame)
	if p.failed == failedBefore { // not left out of a full atlas
		if !g.OK && g.W == 0 {
			if p.blankGlyphs >= 2048 {
				for k, existing := range p.glyphs {
					if !existing.OK && existing.W == 0 {
						delete(p.glyphs, k)
					}
				}
				p.blankGlyphs = 0
			}
			p.blankGlyphs++
		}
		p.glyphs[key] = e
	} else {
		if p.outGlyphs == nil {
			p.outGlyphs = map[glyphKey]struct{}{}
		}
		p.outGlyphs[key] = struct{}{}
	}
	return e.glyphImg
}

// validRasterScale reports whether scale is a finite, strictly positive
// pixels-per-DIP factor safe for rasterization and placement calculations.
func validRasterScale(scale float32) bool {
	f := float64(scale)
	return f > 0 && !math.IsInf(f, 0) && !math.IsNaN(f)
}

// GlyphRetained returns a translation-invariant glyph entry for retained GPU
// text layers, keyed by font, glyph ID, scale, font-smoothing shade, and
// subpixel mode (dx = 0).
func (s *System) glyphRetained(f *Font, id uint32, scale float32, shade glyphShade, opaque bool) glyphImg {
	if s == nil || f == nil || s.pool == nil || s.closed.Load() || !validRasterScale(scale) {
		return glyphImg{}
	}
	atomic.StoreUint64(&f.lastUsed, s.fontUseSeq.Add(1))
	p := s.pool
	sh := f.shadeFor(shade)
	subpixel := opaque && p.subpixel.Load()
	faceID, faceFlags, fallbackFont := p.faceKey(f)
	key := glyphKey{faceID: faceID, id: id, scale: uint32(scale*256 + 0.5), shade: sh, subpixel: subpixel, faceFlags: faceFlags, font: fallbackFont}

	// Fast shared read path: zero write-lock contention on glyph cache hits.
	p.mu.RLock()
	if s.closed.Load() {
		p.mu.RUnlock()
		return glyphImg{}
	}
	if entry, ok := p.glyphs[key]; ok {
		touchEntry(p, entry, p.frame.Load())
		g := entry.glyphImg
		p.mu.RUnlock()
		return g
	}
	if _, out := p.outGlyphs[key]; out {
		p.mu.RUnlock()
		return glyphImg{}
	}
	p.mu.RUnlock()

	box := s.ensureEngineBox()
	if box == nil || box.e == nil {
		return glyphImg{}
	}
	if box.concurrent {
		p.mu.Lock()
		eng := s.activeEngineLocked()
		if eng == nil {
			p.mu.Unlock()
			return glyphImg{}
		}
		img := s.glyphRetainedLocked(eng, f, id, scale, shade, opaque)
		p.mu.Unlock()
		return img
	}

	s.mu.Lock()
	p.mu.Lock()
	eng := s.activeEngineLocked()
	if eng == nil {
		p.mu.Unlock()
		s.mu.Unlock()
		return glyphImg{}
	}
	img := s.glyphRetainedLocked(eng, f, id, scale, shade, opaque)
	p.mu.Unlock()
	s.mu.Unlock()
	return img
}

// GlyphRetainedLocked is GlyphRetained with lock already held by Lock.
func (s *System) glyphRetainedBatchLocked(f *Font, id uint32, scale float32, shade glyphShade, opaque bool) glyphImg {
	eng := s.activeEngineLocked()
	if eng == nil {
		return glyphImg{}
	}
	return s.glyphRetainedLocked(eng, f, id, scale, shade, opaque)
}

// glyphAtBatchLocked rasterizes a glyph quantized to pen position x (in device pixels)
// using the platform engine's subpixel phase placement, with Lock already held.
func (s *System) glyphAtBatchLocked(f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool) glyphImg {
	eng := s.activeEngineLocked()
	if eng == nil {
		return glyphImg{}
	}
	return s.glyphLocked(eng, f, id, scale, x, shade, opaque, 0, 0, nil)
}

func (s *System) glyphRetainedLocked(eng engine, f *Font, id uint32, scale float32, shade glyphShade, opaque bool) glyphImg {
	if f == nil || eng == nil || s.closed.Load() || !validRasterScale(scale) {
		return glyphImg{}
	}
	p := s.pool
	frame := p.frame.Load()
	sh := f.shadeFor(shade)
	subpixel := opaque && p.subpixel.Load()
	faceID, faceFlags, fallbackFont := p.faceKey(f)
	key := glyphKey{faceID: faceID, id: id, scale: uint32(scale*256 + 0.5), shade: sh, subpixel: subpixel, faceFlags: faceFlags, font: fallbackFont}
	if e, ok := p.glyphs[key]; ok {
		touchEntry(p, e, frame)
		return e.glyphImg
	}
	if _, out := p.outGlyphs[key]; out {
		return glyphImg{}
	}
	failed := p.failed
	g := s.rasterizeWith(eng, f, id, scale, 0, key.shade, key.subpixel)
	return recordGlyphEntryLocked(p, key, g, frame, failed)
}

func (s *System) glyph(f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool, stroke, shadow uint16, derive func(s *System, eng engine, f *Font, id uint32, scale, dx float32, shade glyphShade, amount float32) glyphImg) glyphImg {
	if s == nil || f == nil || s.pool == nil || s.closed.Load() || !validRasterScale(scale) {
		return glyphImg{}
	}
	atomic.StoreUint64(&f.lastUsed, s.fontUseSeq.Add(1))
	// Fast shared read path on glyph cache hits (zero write-lock contention).
	if stroke == 0 && shadow == 0 {
		s.pool.mu.RLock()
		if s.closed.Load() {
			s.pool.mu.RUnlock()
			return glyphImg{}
		}
		p := s.pool
		frame := p.frame.Load()
		sh := f.shadeFor(shade)
		subpixel := opaque && p.subpixel.Load()
		if q, _, carry, known := s.placeCached(f, scale, subpixel, x); known {
			faceID, faceFlags, fallbackFont := p.faceKey(f)
			key := glyphKey{faceID: faceID, id: id, scale: uint32(scale*256 + 0.5), subX: uint8(q), shade: sh, subpixel: subpixel, faceFlags: faceFlags, font: fallbackFont}
			if e, ok := p.glyphs[key]; ok {
				touchEntry(p, e, frame)
				g := e.glyphImg
				g.Left += carry
				p.mu.RUnlock()
				return g
			}
			if _, out := p.outGlyphs[key]; out {
				p.mu.RUnlock()
				return glyphImg{}
			}
		}
		p.mu.RUnlock()
	}

	box := s.ensureEngineBox()
	if box == nil || box.e == nil {
		return glyphImg{}
	}
	if box.concurrent {
		s.pool.mu.Lock()
		eng := s.activeEngineLocked()
		if eng == nil {
			s.pool.mu.Unlock()
			return glyphImg{}
		}
		img := s.glyphLocked(eng, f, id, scale, x, shade, opaque, stroke, shadow, derive)
		s.pool.mu.Unlock()
		return img
	}

	s.mu.Lock()
	s.pool.mu.Lock()
	eng := s.activeEngineLocked()
	if eng == nil {
		s.pool.mu.Unlock()
		s.mu.Unlock()
		return glyphImg{}
	}
	img := s.glyphLocked(eng, f, id, scale, x, shade, opaque, stroke, shadow, derive)
	s.pool.mu.Unlock()
	s.mu.Unlock()
	return img
}

func (s *System) glyphLocked(eng engine, f *Font, id uint32, scale, x float32, shade glyphShade, opaque bool, stroke, shadow uint16, derive func(s *System, eng engine, f *Font, id uint32, scale, dx float32, shade glyphShade, amount float32) glyphImg) glyphImg {
	if f == nil || eng == nil || s.closed.Load() || !validRasterScale(scale) {
		return glyphImg{}
	}
	p := s.pool
	frame := p.frame.Load()
	shade = f.shadeFor(shade)
	subpixel := opaque && p.subpixel.Load()
	q, n, carry := s.placeWith(eng, f, scale, subpixel, x)
	faceID, faceFlags, fallbackFont := p.faceKey(f)
	key := glyphKey{faceID: faceID, id: id, scale: uint32(scale*256 + 0.5), subX: uint8(q), shade: shade, subpixel: subpixel, stroke: stroke, shadow: shadow, faceFlags: faceFlags, font: fallbackFont}
	var g glyphImg
	if e, ok := p.glyphs[key]; ok {
		touchEntry(p, e, frame)
		g = e.glyphImg
	} else {
		if _, out := p.outGlyphs[key]; out {
			return glyphImg{}
		}
		failed := p.failed
		switch {
		case stroke > 0:
			g = derive(s, eng, f, id, scale, float32(q)/float32(n), key.shade, float32(stroke)/16)
		case shadow > 0:
			g = derive(s, eng, f, id, scale, float32(q)/float32(n), key.shade, float32(shadow-1)/16)
		default:
			g = s.rasterizeWith(eng, f, id, scale, float32(q)/float32(n), key.shade, key.subpixel)
		}
		g = recordGlyphEntryLocked(p, key, g, frame, failed)
	}
	g.Left += carry
	return g
}

// Origin returns where Glyph puts the origin of a glyph of f whose pen is
// x device pixels from the left: at the position within a pixel the
// system's text stack draws it at.
func (s *System) Origin(f *Font, scale, x float32, opaque bool) float32 {
	if s == nil || f == nil || s.pool == nil || s.closed.Load() || !validRasterScale(scale) {
		return x
	}
	s.lock()
	defer s.unlock()
	eng := s.activeEngineLocked()
	if eng == nil {
		return x
	}
	q, n, carry := s.placeWith(eng, f, scale, opaque && s.pool.subpixel.Load(), x)
	return float32(math.Floor(float64(x))) + carry + float32(q)/float32(n)
}

func resolveSubpixelPos(pl placement, x float32) (q, n int, carry float32) {
	frac := float64(x) - math.Floor(float64(x))
	if pl.round {
		if q = int(math.Floor(frac*float64(pl.n) + 0.5)); q == pl.n {
			return 0, pl.n, 1
		}
		return q, pl.n, 0
	}
	return min(int(frac*float64(pl.n)), pl.n-1), pl.n, 0
}

func (s *System) placeCached(f *Font, scale float32, subpixel bool, x float32) (q, n int, carry float32, ok bool) {
	p := s.pool
	faceID, faceFlags, fallbackFont := p.faceKey(f)
	pk := placeKey{faceID: faceID, scale: uint32(scale*256 + 0.5), faceFlags: faceFlags, subpixel: subpixel, font: fallbackFont}
	pl, ok := p.places[pk]
	if !ok {
		return 0, 1, 0, false
	}
	q, n, carry = resolveSubpixelPos(pl, x)
	return q, n, carry, true
}

// place returns where the system's text stack draws a glyph of f whose pen
// is at x: at position q of the n within a pixel, carry pixels right of
// the pixel x is in. Caller holds s.lock().
func (s *System) place(f *Font, scale float32, subpixel bool, x float32) (q, n int, carry float32) {
	eng := s.activeEngineLocked()
	if eng == nil {
		return 0, 1, 0
	}
	return s.placeWith(eng, f, scale, subpixel, x)
}

func (s *System) placeWith(eng engine, f *Font, scale float32, subpixel bool, x float32) (q, n int, carry float32) {
	if eng == nil || f == nil || s.pool == nil || !validRasterScale(scale) {
		return 0, 1, 0
	}
	p := s.pool
	faceID, faceFlags, fallbackFont := p.faceKey(f)
	pk := placeKey{faceID: faceID, scale: uint32(scale*256 + 0.5), faceFlags: faceFlags, subpixel: subpixel, font: fallbackFont}
	pl, ok := p.places[pk]
	if !ok {
		pl.n, pl.round = eng.positions(f, scale, subpixel)
		pl.n = max(pl.n, 1)
		if len(p.places) >= 4096 {
			clear(p.places)
		}
		p.places[pk] = pl
	}
	return resolveSubpixelPos(pl, x)
}

// Baseline returns where the system's text stack draws a baseline that is
// y device pixels from the top: on a whole pixel.
func (s *System) Baseline(y float32) float32 {
	if s == nil || s.closed.Load() {
		return 0
	}
	box := s.ensureEngineBox()
	if box == nil || box.e == nil {
		return 0
	}
	return box.e.baseline(y)
}

// BaselineLocked is Baseline with lock already held by Lock.
func (s *System) baselineLocked(y float32) float32 {
	eng := s.activeEngineLocked()
	if eng == nil {
		return 0
	}
	return eng.baseline(y)
}

func (s *System) rasterizeWith(eng engine, f *Font, id uint32, scale, dx float32, shade glyphShade, subpixel bool) glyphImg {
	if !validRasterScale(scale) {
		return glyphImg{}
	}
	b := eng.glyph(f, id, scale, dx, shade, subpixel)
	if b.w <= 0 || b.h <= 0 || b.w > 2048 || b.h > 2048 {
		return glyphImg{}
	}
	kind := scene.AtlasMask
	if b.color || b.subpixel {
		kind = scene.AtlasColor
	}
	slot, ok := s.alloc(kind, b.w, b.h)
	if !ok {
		return glyphImg{}
	}
	a := s.pool.atlasFor(kind)
	if kind == scene.AtlasColor {
		a.Put(slot, b.pix, 4*b.w)
	} else {
		a.Put(slot, b.pix, b.w)
	}
	s.pool.glyphsRasterized.Add(1)
	s.pool.atlasUploadBytes.Add(uint64(len(b.pix)))
	return glyphImg{
		OK: true, Colored: b.color, Subpixel: b.subpixel, Thin: f.thin && !b.color,
		Page: uint16(slot.Page), X: slot.X, Y: slot.Y, W: slot.W, H: slot.H,
		Left: float32(b.left), Top: float32(b.top), Gen: slot.Gen,
	}
}

func (s *System) uploadMaskBitmap(b bitmap) glyphImg {
	if b.w <= 0 || b.h <= 0 || b.w > 2048 || b.h > 2048 {
		return glyphImg{}
	}
	slot, ok := s.alloc(scene.AtlasMask, b.w, b.h)
	if !ok {
		return glyphImg{}
	}
	s.pool.Mask.Put(slot, b.pix, b.w)
	s.pool.glyphsRasterized.Add(1)
	s.pool.atlasUploadBytes.Add(uint64(len(b.pix)))
	return glyphImg{
		OK:   true,
		Page: uint16(slot.Page), X: slot.X, Y: slot.Y, W: slot.W, H: slot.H,
		Left: float32(b.left), Top: float32(b.top), Gen: slot.Gen,
	}
}

// rasterizeStroke puts the mask of a stroke width pixels wide along the
// outline of a glyph into the mask atlas (StrokeGlyph).
func (s *System) rasterizeStroke(eng engine, f *Font, id uint32, scale, dx float32, shade glyphShade, width float32) glyphImg {
	if eng == nil || s.closed.Load() {
		return glyphImg{}
	}
	b := eng.glyph(f, id, scale, dx, shade, false)
	if b.w <= 0 || b.h <= 0 || b.w > 2048 || b.h > 2048 {
		return glyphImg{}
	}
	return s.uploadMaskBitmap(strokeBitmap(b, width/2))
}

// rasterizeShadow puts the mask of a glyph blurred by sigma pixels into
// the mask atlas (ShadowGlyph).
func (s *System) rasterizeShadow(eng engine, f *Font, id uint32, scale, dx float32, shade glyphShade, sigma float32) glyphImg {
	if eng == nil || s.closed.Load() {
		return glyphImg{}
	}
	b := eng.glyph(f, id, scale, dx, shade, false)
	if b.w <= 0 || b.h <= 0 || b.w > 2048 || b.h > 2048 {
		return glyphImg{}
	}
	return s.uploadMaskBitmap(blurBitmap(b, sigma))
}

// TextParams returns how renderers correct the coverage of glyphs, as
// the system's settings say, for the frame being painted, and has glyphs
// on opaque backgrounds take subpixel antialiasing if they ask for it.
func (s *System) textParams() textParams {
	if s == nil || s.pool == nil || s.closed.Load() {
		return textParams{}
	}
	s.lock()
	defer s.unlock()
	eng := s.activeEngineLocked()
	if eng == nil {
		return textParams{}
	}
	p, subpixel := eng.textParams()
	s.pool.subpixel.Store(subpixel)
	return p
}

// alloc finds lasting room in an atlas, or records that it is full. s.pool.mu is held.
func (s *System) alloc(kind scene.AtlasKind, w, h int) (atlas.Slot, bool) {
	p := s.pool
	a := p.atlasFor(kind)
	if slot, ok := a.Alloc(w, h, p.frame.Load()); ok {
		return slot, true
	}
	p.leftOut(kind, w, h)
	return atlas.Slot{}, false
}

// GlyphBitmap rasterizes a glyph of f for drawing on the CPU, as the text
// of SVG documents is drawn, and keeps it nowhere: at scale pixels per
// DIP, its origin dx pixels right of the left edge of a pixel (0 ≤ dx <
// 1), unshaded, or with stroke > 0 the stroke of its outline stroke
// pixels wide (StrokeGlyph). It returns w×h bytes of coverage, color
// glyphs' alpha, placed left and top pixels from the glyph's origin.
func (s *System) GlyphBitmap(f *Font, id uint32, scale, dx, stroke float32) (left, top, w, h int, pix []byte) {
	if s == nil || f == nil || s.pool == nil || s.closed.Load() || !validRasterScale(scale) || math.IsNaN(float64(dx)) || math.IsInf(float64(dx), 0) {
		return
	}
	s.lock()
	defer s.unlock()
	eng := s.activeEngineLocked()
	if eng == nil {
		return
	}
	b := eng.glyph(f, id, scale, dx, f.shadeFor(shadeFlat), false)
	if b.w <= 0 || b.h <= 0 || b.w > 2048 || b.h > 2048 {
		return
	}
	if stroke > 0 {
		b = strokeBitmap(b, min(stroke, 128)/2)
		return b.left, b.top, b.w, b.h, b.pix
	}
	// A copy: engines may draw the next glyph into the same memory.
	cov := make([]byte, b.w*b.h)
	for i := range cov {
		switch {
		case b.color:
			cov[i] = b.pix[4*i+3]
		case b.subpixel:
			cov[i] = max(b.pix[4*i], b.pix[4*i+1], b.pix[4*i+2])
		default:
			cov[i] = b.pix[i]
		}
	}
	return b.left, b.top, b.w, b.h, cov
}

// ColorGlyphBitmap rasterizes a color glyph (such as an emoji) at scale pixels
// per DIP without modifying the GPU atlas, returning premultiplied RGBA pixels
// (4 bytes per pixel) placed left and top pixels from the glyph's origin.
// Returns ok=false if the glyph is not colored or cannot be rasterized.
func (s *System) ColorGlyphBitmap(f *Font, id uint32, scale float32) (left, top, w, h int, pix []byte, ok bool) {
	if s == nil || f == nil || !f.isColor() || s.pool == nil || s.closed.Load() || !validRasterScale(scale) {
		return 0, 0, 0, 0, nil, false
	}
	s.lock()
	defer s.unlock()
	eng := s.activeEngineLocked()
	if eng == nil {
		return 0, 0, 0, 0, nil, false
	}
	b := eng.glyph(f, id, scale, 0, f.shadeFor(shadeFlat), false)
	if !b.color || b.w <= 0 || b.h <= 0 || b.w > 2048 || b.h > 2048 || len(b.pix) < b.w*b.h*4 {
		return 0, 0, 0, 0, nil, false
	}
	rgba := make([]byte, b.w*b.h*4)
	copy(rgba, b.pix[:len(rgba)])
	return b.left, b.top, b.w, b.h, rgba, true
}
