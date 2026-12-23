//go:build linux && !android && (amd64 || arm64)

package text

import (
	"math"
	"runtime"
	"unsafe"
)

// scaledFont returns the cairo font of f at scale pixels per DIP, with the
// context's options, but grayscale antialiasing instead of subpixel unless
// subpixel.
func (e *pangoEngine) scaledFont(f *Font, scale float32, subpixel bool) uintptr {
	if f == nil || f.native == 0 || !validRasterScale(scale) {
		return 0
	}
	defer runtime.KeepAlive(f)
	key := scaledKey{f, scale, subpixel}
	if sf, ok := e.scaled[key]; ok {
		return sf
	}
	l := &pangoLib
	if len(e.scaled) >= 256 {
		for _, sf := range e.scaled {
			l.cairoScaledFontDestroy(sf)
		}
		clear(e.scaled)
	}
	src := l.fontGetScaledFont(f.native)
	if src == 0 {
		return 0
	}
	var m cairoMatrix
	l.cairoScaledFontMatrix(src, &m)
	s := float64(scale)
	m.xx, m.yx, m.xy, m.yy = m.xx*s, m.yx*s, m.xy*s, m.yy*s
	identity := cairoMatrix{xx: 1, yy: 1}
	opts := l.cairoFontOptionsCreate()
	l.cairoScaledFontOptions(src, opts)
	srcAA := int32(cairoAntialiasDefault)
	if l.cairoFontOptionsGetAntialias != nil {
		srcAA = l.cairoFontOptionsGetAntialias(opts)
	}
	var original uintptr
	if l.gObjectGetPointer != nil {
		l.gObjectGetPointer(f.native, "pattern", &original, 0)
	}
	fcChecked := original != 0 && l.fcPatternGetBool != nil
	fcNoAA := false
	if fcChecked {
		var aaVal int32
		if l.fcPatternGetBool(original, "antialias", 0, &aaVal) == fcResultMatch && aaVal == 0 {
			fcNoAA = true
		}
	}
	// Apply current engine rendering options onto opts so caller-retained
	// Fonts immediately reflect SetFontRendering changes, while preserving
	// fontconfig antialias=false and never allowing subpixel AA on !subpixel
	// draws (#1426, TXTPLAT-11). Only fall back to srcAA when Fontconfig
	// could not be queried so switching AntialiasNone -> AntialiasDefault
	// on a retained Font does not stay stuck aliased.
	l.cairoFontOptionsHintStyle(opts, e.hintStyle)
	l.cairoFontOptionsSubpixel(opts, e.subpixels)
	l.cairoFontOptionsHintMets(opts, cairoHintMetricsOff)
	aa := e.antialias
	switch {
	case aa == cairoAntialiasNone || fcNoAA:
		aa = cairoAntialiasNone
	case !subpixel:
		if !fcChecked && aa == cairoAntialiasDefault && srcAA == cairoAntialiasNone {
			aa = cairoAntialiasNone
		} else {
			aa = cairoAntialiasGray
		}
	default:
		aa = cairoAntialiasSubpixel
	}
	l.cairoFontOptionsAntialias(opts, aa)
	face := l.cairoScaledFontFace(src)
	// The grayscale face has no fontconfig subpixel order.
	if !subpixel && l.fcPatternAddInteger != nil {
		if original == 0 {
			l.cairoFontOptionsDestroy(opts)
			return 0
		}
		pattern := l.fcPatternDuplicate(original)
		if pattern == 0 {
			l.cairoFontOptionsDestroy(opts)
			return 0
		}
		l.fcPatternDel(pattern, "rgba")
		l.fcPatternAddInteger(pattern, "rgba", fcRGBANone)
		face = l.cairoFontFaceFromPattern(pattern)
		l.fcPatternDestroy(pattern)
		if face == 0 {
			l.cairoFontOptionsDestroy(opts)
			return 0
		}
		defer l.cairoFontFaceDestroy(face)
	}
	sf := l.cairoScaledFontCreate(face, &m, &identity, opts)
	l.cairoFontOptionsDestroy(opts)
	if sf == 0 || l.cairoScaledFontStatus(sf) != cairoStatusSuccess {
		if sf != 0 {
			l.cairoScaledFontDestroy(sf)
		}
		return 0
	}
	e.scaled[key] = sf
	return sf
}

// textParams leaves coverage as it is: cairo blends glyphs in sRGB space,
// as renderers do, with subpixel antialiasing where the desktop's settings
// ask for it.
func (e *pangoEngine) textParams() (textParams, bool) {
	return textParams{}, e.antialias == cairoAntialiasSubpixel
}

// positions returns quarter-pixel horizontal phases for antialiased glyphs
// below 48px (matching Pango's unrounded fractional shaping) while snapping
// aliased, full-hinted, color, and large glyphs to whole pixels (TXTPLAT-14).
func (e *pangoEngine) positions(f *Font, scale float32, _ bool) (int, bool) {
	if e.antialias == cairoAntialiasNone || e.hintStyle == cairoHintStyleFull {
		return 1, true
	}
	if f == nil || !validRasterScale(scale) || f.Size <= 0 || f.isColor() || f.Size*scale >= 48 {
		return 1, true
	}
	return 4, true
}

// decorate places underlines and strikethroughs as GTK draws a label's
// (PangoRenderer): at the positions and thicknesses of the run's font,
// whole pixels, from the label's baseline, an underline along the ink and
// advances of the run, a strikethrough along its ink.
func (e *pangoEngine) decorate(r decoRange) []Stroke {
	s := r.scale
	base := e.baseline(r.baseline() * s)
	var out []Stroke
	r.runs(func(f *Font, i, j int) {
		ink0, ink1 := float32(math.MaxFloat32), float32(-math.MaxFloat32)
		for _, g := range r.line.Glyphs[i:j] {
			if a, b, ok := e.ink(f, g.ID); ok {
				ink0, ink1 = min(ink0, g.X+a), max(ink1, g.X+b)
			}
		}
		x0, x1 := r.span(i, j)
		top, thick := f.strikeTop, f.strikeThick
		if r.d == Underline {
			top, thick = f.underlineTop, f.underlineThick
			x0, x1 = min(x0, ink0), max(x1, ink1)
		} else {
			if ink0 > ink1 {
				return
			}
			x0, x1 = ink0, ink1
		}
		st := Stroke{X0: (r.x + x0) * s, X1: (r.x + x1) * s, Top: base - top*s, Bottom: base - top*s + thick*s}
		// Runs whose lines meet make one, as PangoRenderer draws them.
		if n := len(out); n > 0 && out[n-1].Top == st.Top && out[n-1].Bottom == st.Bottom {
			out[n-1].X1 = max(out[n-1].X1, st.X1)
			return
		}
		out = append(out, st)
	})
	return out
}

// join: cairo adds the coverage of a run's glyphs before compositing it.
func (e *pangoEngine) join() bool { return true }

// ink returns how far left and right of its origin a glyph's ink reaches,
// in DIPs.
func (e *pangoEngine) ink(f *Font, id uint32) (a, b float32, ok bool) {
	if f == nil || f.native == 0 || id == pangoGlyphEmpty || id&pangoGlyphUnknow != 0 {
		return 0, 0, false
	}
	defer runtime.KeepAlive(f)
	idx := ((f.native >> 4) ^ uintptr(id)*2654435761) & 255
	ce := &e.inkCache[idx]
	if ce.font == f.native && ce.id == id {
		return ce.a, ce.b, ce.ok
	}
	pangoCall4(pangoLib.symFontGetGlyphExtents, f.native, uintptr(id), uintptr(unsafe.Pointer(&e.inkScratch)), 0)
	if e.inkScratch.width <= 0 {
		*ce = pangoInkCacheEntry{font: f.native, id: id}
		return 0, 0, false
	}
	a = float32(e.inkScratch.x) / pangoScale
	b = float32(e.inkScratch.x+e.inkScratch.width) / pangoScale
	*ce = pangoInkCacheEntry{font: f.native, id: id, ok: true, a: a, b: b}
	return a, b, true
}

// baseline is the whole pixel at or above y, as a GTK label's.
func (e *pangoEngine) baseline(y float32) float32 { return float32(math.Floor(float64(y) + 1e-3)) }

func (e *pangoEngine) glyph(f *Font, id uint32, scale, dx float32, _ glyphShade, subpixel bool) bitmap {
	if f == nil || f.native == 0 || !validRasterScale(scale) || math.IsNaN(float64(dx)) || math.IsInf(float64(dx), 0) {
		return bitmap{}
	}
	defer runtime.KeepAlive(f)
	if id == pangoGlyphEmpty {
		return bitmap{}
	}
	if id&pangoGlyphUnknow != 0 {
		return missingGlyphTofu(f, scale)
	}
	known, color := f.colorInfo()
	if subpixel && e.antialias == cairoAntialiasSubpixel && known && !color {
		return e.draw(f, id, scale, dx, true)
	}
	b := e.draw(f, id, scale, dx, false)
	// Preserve eager color classification for hybrid color fonts: never
	// overwrite f.colorState back to monochrome on a monochrome/white glyph,
	// and when Fontconfig returned FcResultNoMatch (known == false), only
	// promote on observed color so a monochrome glyph cannot permanently
	// disable color emoji on subsequent glyphs of the same font.
	if b.pix != nil && b.color && !color {
		f.setColor(true)
		color = true
	}
	if color || b.color || b.pix == nil || !subpixel || e.antialias != cairoAntialiasSubpixel {
		return b
	}
	return e.draw(f, id, scale, dx, true)
}

func (e *pangoEngine) getScratchSurface(w, h int) (surface, cr uintptr, data *byte, stride int, owned bool) {
	l := &pangoLib
	if w > 1024 || h > 1024 {
		s := l.cairoImageSurfaceCreate(cairoFormatARGB32, int32(w), int32(h))
		if s == 0 {
			return 0, 0, nil, 0, true
		}
		c := l.cairoCreate(s)
		if c == 0 {
			l.cairoSurfaceDestroy(s)
			return 0, 0, nil, 0, true
		}
		l.cairoSetSourceRGBA(c, 1, 1, 1, 1)
		return s, c, l.cairoImageSurfaceData(s), int(l.cairoImageSurfaceStride(s)), true
	}
	if e.scratchSurf == 0 || int32(w) > e.scratchW || int32(h) > e.scratchH {
		e.resetScratchCr()
		if e.scratchSurf != 0 {
			l.cairoSurfaceDestroy(e.scratchSurf)
			e.scratchSurf = 0
		}
		sw := max(e.scratchW, int32(w))
		sh := max(e.scratchH, int32(h))
		e.scratchSurf = l.cairoImageSurfaceCreate(cairoFormatARGB32, sw, sh)
		if e.scratchSurf == 0 {
			e.scratchW, e.scratchH = 0, 0
			e.scratchData, e.scratchStride = nil, 0
			return 0, 0, nil, 0, false
		}
		e.scratchW, e.scratchH = sw, sh
		e.scratchData = l.cairoImageSurfaceData(e.scratchSurf)
		e.scratchStride = int(l.cairoImageSurfaceStride(e.scratchSurf))
	} else {
		pangoCall1(l.symCairoSurfaceFlush, e.scratchSurf)
		if e.scratchData != nil && e.scratchStride > 0 {
			rowBytes := w * 4
			if rowBytes*2 < e.scratchStride {
				buf := unsafe.Slice(e.scratchData, e.scratchStride*h)
				for y := range h {
					off := y * e.scratchStride
					clear(buf[off : off+rowBytes])
				}
			} else {
				clear(unsafe.Slice(e.scratchData, e.scratchStride*h))
			}
		}
	}
	if e.scratchCr == 0 {
		e.scratchCr = l.cairoCreate(e.scratchSurf)
		if e.scratchCr == 0 {
			return 0, 0, nil, 0, false
		}
		l.cairoSetSourceRGBA(e.scratchCr, 1, 1, 1, 1)
		e.scratchSF = 0
	}
	return e.scratchSurf, e.scratchCr, e.scratchData, e.scratchStride, false
}

// pangoGrayLUT applies single-pass stem darkening to Cairo's linear grayscale
// coverage masks (matching the perceptual weight CoreText font smoothing and
// DirectWrite enhanced contrast apply natively on macOS and Windows) so GPU
// shaders can blend all platform masks linearly without double-thickening.
var pangoGrayLUT = func() (t [256]byte) {
	t[255] = 255
	for i := 1; i < 255; i++ {
		v := math.Pow(float64(i)/255.0, 0.84)
		t[i] = uint8(min(max(v*255.0+0.5, 0), 255))
	}
	return t
}()

// draw rasterizes a glyph with cairo: with subpixel antialiasing if
// subpixel, else in grayscale, or in color for color fonts.
func (e *pangoEngine) draw(f *Font, id uint32, scale, dx float32, subpixel bool) bitmap {
	if f == nil || f.native == 0 || !validRasterScale(scale) || math.IsNaN(float64(dx)) || math.IsInf(float64(dx), 0) {
		return bitmap{}
	}
	defer runtime.KeepAlive(f)
	sf := e.scaledFont(f, scale, subpixel)
	if sf == 0 {
		return bitmap{}
	}
	l := &pangoLib
	e.glyphScratch = cairoGlyph{index: uint64(id)}
	pangoCall4(l.symCairoScaledFontExtents, sf, uintptr(unsafe.Pointer(&e.glyphScratch)), 1, uintptr(unsafe.Pointer(&e.extScratch)))
	ext := e.extScratch
	if ext.width <= 0 || ext.height <= 0 {
		return bitmap{}
	}
	// The LCD filter spreads subpixel glyphs a pixel further.
	pad := 1
	if subpixel {
		pad = 2
	}
	leftF := math.Floor(ext.xBearing+float64(dx)) - float64(pad)
	topF := math.Floor(ext.yBearing) - float64(pad)
	rightF := math.Ceil(ext.xBearing+ext.width+float64(dx)) + float64(pad)
	bottomF := math.Ceil(ext.yBearing+ext.height) + float64(pad)
	wF, hF := rightF-leftF, bottomF-topF
	if !(wF > 0 && hF > 0 && wF <= 2048 && hF <= 2048) ||
		math.Abs(leftF) > 1<<30 || math.Abs(topF) > 1<<30 {
		return bitmap{}
	}
	left, top := int(leftF), int(topF)
	w, h := int(wF), int(hF)
	surface, cr, data, stride, scratchOwned := e.getScratchSurface(w, h)
	if surface == 0 || cr == 0 || data == nil {
		return bitmap{}
	}
	if scratchOwned {
		defer func() {
			l.cairoDestroy(cr)
			l.cairoSurfaceDestroy(surface)
		}()
		pangoCall2(l.symCairoSetScaledFont, cr, sf)
	} else if sf != e.scratchSF {
		pangoCall2(l.symCairoSetScaledFont, cr, sf)
		e.scratchSF = sf
	}
	e.glyphScratch.x, e.glyphScratch.y = float64(dx)-float64(left), -float64(top)
	pangoCall3(l.symCairoShowGlyphs, cr, uintptr(unsafe.Pointer(&e.glyphScratch)), 1)
	pangoCall1(l.symCairoSurfaceFlush, surface)
	src := unsafe.Slice(data, stride*h)
	if subpixel {
		// White glyphs with subpixel antialiasing: the coverage of each
		// subpixel in R, G and B (B, G, R in memory).
		b := bitmap{left: left, top: top, w: w, h: h, pix: make([]byte, 4*w*h), subpixel: true}
		for y := range h {
			row := src[y*stride:]
			for x := range w {
				p, q := b.pix[4*(y*w+x):], row[4*x:]
				p[0], p[1], p[2] = q[2], q[1], q[0]
				p[3] = uint8((uint16(q[0]) + uint16(q[1]) + uint16(q[2]) + 1) / 3)
			}
		}
		return b
	}
	// White glyphs of a plain font come out gray: B, G, R and A (in
	// memory order) are the same, and the alpha is the coverage. Others
	// are colored.
	color := false
	if known, knownColor := f.colorInfo(); !known || knownColor {
		for y := 0; y < h && !color; y++ {
			row := src[y*stride : y*stride+4*w]
			for x := 0; x < 4*w; x += 4 {
				if a := row[x+3]; row[x] != a || row[x+1] != a || row[x+2] != a {
					color = true
					break
				}
			}
		}
	}
	b := bitmap{left: left, top: top, w: w, h: h, color: color}
	if color {
		b.pix = make([]byte, 4*w*h)
		for y := range h {
			row := src[y*stride:]
			for x := range w {
				p, q := b.pix[4*(y*w+x):], row[4*x:]
				p[0], p[1], p[2], p[3] = q[2], q[1], q[0], q[3]
			}
		}
		return b
	}
	b.pix = make([]byte, w*h)
	for y := range h {
		row := src[y*stride : y*stride+4*w]
		dst := b.pix[y*w : (y+1)*w]
		for x := range w {
			dst[x] = pangoGrayLUT[row[4*x+3]]
		}
	}
	return b
}

// missingGlyphTofu draws a 1px rectangular outline so missing characters render
// visibly on minimal Linux systems instead of disappearing as blank whitespace.
func missingGlyphTofu(f *Font, scale float32) bitmap {
	if !validRasterScale(scale) {
		return bitmap{}
	}
	em := float32(12)
	capH := float32(9)
	if f != nil && f.Size > 0 {
		em = f.Size
		if f.CapHeight > 0 {
			capH = f.CapHeight
		} else if f.Ascent > 0 {
			capH = f.Ascent * 0.72
		} else {
			capH = em * 0.72
		}
	}
	wf := math.Round(float64(em) * 0.56 * float64(scale))
	hf := math.Round(float64(capH) * float64(scale))
	if math.IsNaN(wf) || math.IsInf(wf, 0) || math.IsNaN(hf) || math.IsInf(hf, 0) || wf > 2048 || hf > 2048 {
		return bitmap{}
	}
	w := max(int(wf), 4)
	h := max(int(hf), 6)
	pix := make([]byte, w*h)
	for x := range w {
		pix[x] = 220
		pix[(h-1)*w+x] = 220
	}
	for y := range h {
		pix[y*w] = 220
		pix[y*w+w-1] = 220
	}
	leftF := math.Round(0.06 * float64(em) * float64(scale))
	left := 1
	if !math.IsNaN(leftF) && !math.IsInf(leftF, 0) && leftF > 1 && leftF < 1<<30 {
		left = int(leftF)
	}
	return bitmap{left: left, top: -h, w: w, h: h, pix: pix}
}
