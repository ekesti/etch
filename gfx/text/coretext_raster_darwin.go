//go:build darwin

package text

import (
	"math"
	"runtime"
	"slices"
	"sync"
	"unicode"
	"unsafe"

	"github.com/ebitengine/purego"
)

// positions follows Core Graphics' subpixel quantization, which AppKit
// leaves on: glyphs go to the position left of their pen, among fewer the
// larger they are, at most five a pixel and one from 34 pixels an em.
func (e *coreText) positions(f *Font, scale float32, _ bool) (int, bool) {
	if f == nil || !validRasterScale(scale) {
		return 1, false
	}
	px := float64(f.Size * scale)
	if px <= 0 {
		return 1, false
	}
	return min(5, max(1, int(math.Ceil(100/(3*px)-1e-9)))), false
}

// baseline is the whole pixel at or below y: Core Graphics draws a glyph
// from the pixel below its pen in its y-up space, as AppKit does on
// flipped views.
func (e *coreText) baseline(y float32) float32 { return float32(math.Ceil(float64(y) - 1e-3)) }

// textParams leaves coverage as it is: Core Graphics blends text in sRGB
// space, as renderers do, without subpixels since macOS 10.14.
func (e *coreText) textParams() (textParams, bool) { return textParams{}, false }

const scratchGlyphSize = 128

func (e *coreText) glyph(f *Font, id uint32, scale, dx float32, shade glyphShade, _ bool) bitmap {
	if f == nil || f.native == 0 || !validRasterScale(scale) || math.IsNaN(float64(dx)) || math.IsInf(float64(dx), 0) {
		return bitmap{}
	}
	defer runtime.KeepAlive(f)
	font := f.native
	e.glyphID = uint16(id)
	e.glyphRect = cgRect{}
	ctFontGetBoundingRects(font, ctFontOrientationDefault, &e.glyphID, &e.glyphRect, 1)
	r := e.glyphRect
	if r.w <= 0 || r.h <= 0 {
		return bitmap{}
	}
	s, x := float64(scale), float64(dx)
	// Smoothing spreads a glyph up to a pixel further.
	smooth := f.shaded && shade != shadeFlat || shade == shadeThick
	pad := 1
	if smooth {
		pad = 2
	}
	// Core Graphics' y goes up: the box from r.y to r.y+r.h above the
	// baseline is from -(r.y+r.h) to -r.y below it.
	leftF := math.Floor(r.x*s+x) - float64(pad)
	rightF := math.Ceil((r.x+r.w)*s+x) + float64(pad)
	topF := math.Floor(-(r.y+r.h)*s) - float64(pad)
	bottomF := math.Ceil(-r.y*s) + float64(pad)
	wF, hF := rightF-leftF, bottomF-topF
	if !(wF > 0 && hF > 0 && wF <= 2048 && hF <= 2048) ||
		math.Abs(leftF) > 1<<30 || math.Abs(topF) > 1<<30 {
		return bitmap{}
	}
	left, top := int(leftF), int(topF)
	bottom := int(bottomF)
	w, h := int(wF), int(hF)
	color := f.isColor()
	bpp := 1
	if color {
		bpp = 4
	}
	fill := 0.0
	if shade == shadeThick {
		fill = 1
	} else if smooth {
		fill = shadeGray(shade)
	}
	if w <= scratchGlyphSize && h <= scratchGlyphSize {
		stride := scratchGlyphSize * bpp
		var buf []byte
		var ctx uintptr
		if color {
			if e.colorCtx == 0 {
				e.colorBuf = make([]byte, scratchGlyphSize*stride)
				e.colorCtx = cgBitmapContextCreate(unsafe.Pointer(&e.colorBuf[0]), scratchGlyphSize, scratchGlyphSize, 8, stride, e.srgb, cgImageAlphaPremultipliedLst|cgBitmapByteOrder32Big)
				if e.colorCtx != 0 {
					initGlyphContext(e.colorCtx)
				}
			}
			buf, ctx = e.colorBuf, e.colorCtx
		} else {
			if e.maskCtx == 0 {
				e.maskBuf = make([]byte, scratchGlyphSize*stride)
				e.maskCtx = cgBitmapContextCreate(unsafe.Pointer(&e.maskBuf[0]), scratchGlyphSize, scratchGlyphSize, 8, stride, 0, cgImageAlphaOnly)
				if e.maskCtx != 0 {
					initGlyphContext(e.maskCtx)
				}
			}
			buf, ctx = e.maskBuf, e.maskCtx
		}
		if ctx == 0 {
			return bitmap{}
		}
		clearRows := min(h+1, scratchGlyphSize)
		clear(buf[:clearRows*stride])
		cgContextSaveGState(ctx)
		cgContextSmoothFonts(ctx, smooth)
		cgContextSetFill(ctx, fill, fill, fill, 1)
		cgContextScaleCTM(ctx, s, s)
		e.glyphPos = cgPoint{(x - float64(left)) / s, float64(scratchGlyphSize-h+bottom) / s}
		ctFontDrawGlyphs(font, &e.glyphID, &e.glyphPos, 1, ctx)
		cgContextRestoreGState(ctx)
		runtime.KeepAlive(buf)
		rowBytes := w * bpp
		need := rowBytes * h
		if cap(e.glyphOut) < need {
			e.glyphOut = make([]byte, need)
		} else {
			e.glyphOut = e.glyphOut[:need]
		}
		for y := range h {
			copy(e.glyphOut[y*rowBytes:(y+1)*rowBytes], buf[y*stride:y*stride+rowBytes])
		}
		return bitmap{left: left, top: top, w: w, h: h, pix: e.glyphOut, color: color}
	}
	var pix []byte
	var ctx uintptr
	if color {
		pix = make([]byte, 4*w*h)
		ctx = cgBitmapContextCreate(unsafe.Pointer(&pix[0]), w, h, 8, 4*w, e.srgb, cgImageAlphaPremultipliedLst|cgBitmapByteOrder32Big)
	} else {
		pix = make([]byte, w*h)
		ctx = cgBitmapContextCreate(unsafe.Pointer(&pix[0]), w, h, 8, w, 0, cgImageAlphaOnly)
	}
	if ctx == 0 {
		return bitmap{}
	}
	initGlyphContext(ctx)
	cgContextSmoothFonts(ctx, smooth)
	cgContextSetFill(ctx, fill, fill, fill, 1)
	cgContextScaleCTM(ctx, s, s)
	e.glyphPos = cgPoint{(x - float64(left)) / s, float64(bottom) / s}
	ctFontDrawGlyphs(font, &e.glyphID, &e.glyphPos, 1, ctx)
	cgContextRelease(ctx)
	runtime.KeepAlive(pix)
	return bitmap{left: left, top: top, w: w, h: h, pix: pix, color: color}
}

func initGlyphContext(ctx uintptr) {
	cgContextAntialias(ctx, true)
	cgContextAllowSubpixelPos(ctx, true)
	cgContextSubpixelPos(ctx, true)
	cgContextAllowQuantize(ctx, false)
	cgContextQuantize(ctx, false)
}

// decorate places underlines and strikethroughs as Core Text draws them
// for AppKit, which snaps them in points, the DIPs of a screen, from the
// baseline: an underline as low and thick as those of the fonts of the
// glyphs under it want it, skipping their ink, a strikethrough through the
// middle of the x-height of the text's own font, and both from where the
// text starts to its width rounded up to a whole point, leaving out
// whitespace starting or ending a line. The baseline is the glyphs', a
// whole pixel, as AppKit's labels have on whole points.
func (e *coreText) decorate(r decoRange) []Stroke {
	gs := r.line.Glyphs
	i, j := r.i, r.j
	if i == 0 {
		for i < j && unicode.IsSpace(r.rune(i)) {
			i++
		}
	}
	if j == len(gs) {
		for j > i && unicode.IsSpace(r.rune(j-1)) {
			j--
		}
	}
	if i >= j {
		return nil
	}
	x0, _ := r.span(i, j)
	var width float32
	for _, g := range gs[i:j] {
		width += g.Advance
	}
	x1 := x0 + float32(math.Ceil(float64(width)-1e-4))
	var center, thick float32 // below the baseline
	if r.d == Strikethrough {
		p, t := ctStrikethrough(r.font)
		center, thick = -p, t
	} else {
		r.runs(func(f *Font, _, _ int) {
			p, t := ctUnderline(f)
			center, thick = max(center, p), max(thick, t)
		})
		if r.hasOffset {
			// Where the offset puts it, which the ink it skips is at.
			center = r.offset + thick/2
		}
	}
	var piecesBuf [16][2]float32
	pieces := piecesBuf[:1]
	pieces[0] = [2]float32{x0, x1}
	if r.d == Underline && !r.solid {
		var cutsBuf [16][2]float32
		cuts := cutsBuf[:0]
		for k := i; k < j; k++ {
			g := gs[k]
			if g.Font == nil || !skipsInk(r.rune(k)) {
				continue
			}
			if a, b, ok := e.inkInBand(g.Font, g.ID, -(center + thick/2), -(center - thick/2)); ok {
				cuts = append(cuts, [2]float32{g.X + a - thick, g.X + b + thick})
			}
		}
		if len(cuts) > 0 {
			pieces = cutInto(piecesBuf[:0], x0, x1, cuts, 0.75*thick)
		}
	}
	s := r.scale
	base := e.baseline(r.baseline() * s)
	out := make([]Stroke, len(pieces))
	for k, p := range pieces {
		out[k] = Stroke{X0: (r.x + p[0]) * s, X1: (r.x + p[1]) * s, Top: base + (center-thick/2)*s, Bottom: base + (center+thick/2)*s}
	}
	return out
}

// ctUnderline returns where Core Text centers the underline of a font
// below the baseline, and how thick it draws it, in points, caching the
// metrics on f.
func ctUnderline(f *Font) (center, thick float32) {
	if f == nil || f.native == 0 {
		return 0, 0
	}
	defer runtime.KeepAlive(f)
	if f.decoCached&decoUnderline != 0 {
		return -f.underlineTop, f.underlineThick
	}
	font := f.native
	pos, th := ctFontGetUnderlinePos(font), ctFontGetUnderlineThick(font)
	asc, desc := ctFontGetAscent(font), ctFontGetDescent(font)
	d := desc
	if desc < 2 {
		d = (asc + desc) / 4
	}
	reach := min(d*5.3636991028295373, asc+desc)
	if pos >= 0 { // no underline position
		pos = -0.08805546253922189 * reach
	}
	p, t := -pos, th
	if d >= 2 && th > 0.35 {
		t = math.Ceil(th)
		if t >= d || d <= 4 && t >= 3 || d <= 2.5 && t >= 2 {
			t--
		}
		p = snapLine(p, t)
		if p < 1.5 || p == 1.5 && d > 4 {
			p++
		}
	}
	if d > 0 {
		p = min(p, math.Floor(d)-t/2)
	}
	p = max(p, math.Ceil(th)+t/2)
	if t <= 0 { // no underline thickness
		t = reach * 0.044027731269610945
	}
	center, thick = float32(p), float32(t)
	f.underlineTop, f.underlineThick = -center, thick
	f.decoCached |= decoUnderline
	return center, thick
}

// ctStrikethrough returns where Core Text centers the strikethrough of a
// font above the baseline, and how thick it draws it, in points: through
// the middle of the x-height, as thick as the underline, caching the metrics
// on f.
func ctStrikethrough(f *Font) (center, thick float32) {
	if f == nil || f.native == 0 {
		return 0, 0
	}
	defer runtime.KeepAlive(f)
	if f.decoCached&decoStrike != 0 {
		return f.strikeTop, f.strikeThick
	}
	font := f.native
	p, th := ctFontGetXHeight(font)/2, ctFontGetUnderlineThick(font)
	if p <= 0 {
		// No x-height: the strikeout of the OS/2 table.
		if t := ctFontCopyTable(font, 0x4F532F32, 0); t != 0 {
			if cfDataGetLength(t) >= 30 {
				b := unsafe.Slice(cfDataGetBytePtr(t), 30)
				size, pos := int16(uint16(b[26])<<8|uint16(b[27])), int16(uint16(b[28])<<8|uint16(b[29]))
				em := ctFontGetSize(font) / float64(max(ctFontGetUnitsPerEm(font), 1))
				p, th = (float64(pos)-float64(size)/2)*em, float64(size)*em
			}
			cfRelease(t)
		}
	}
	t := th
	if p > 1 && th > 0.35 {
		t = math.Ceil(th)
		p = snapLine(p, t)
	}
	center, thick = float32(p), float32(t)
	f.strikeTop, f.strikeThick = center, thick
	f.decoCached |= decoStrike
	return center, thick
}

// join: Core Graphics blends each glyph of a run in turn.
func (e *coreText) join() bool { return false }

// snapLine puts a line of thickness t (whole points) centered at p on
// whole points.
func snapLine(p, t float64) float64 {
	if int(t)%2 == 0 {
		return math.Floor(p + 0.5)
	}
	return math.Floor(p) + 0.5
}

type bandKey struct {
	font   *Font
	glyph  uint32
	lo, hi float32
}

// inkInBand returns how far left and right of its origin the outline of a
// glyph reaches between lo and hi points above the baseline.
func (e *coreText) inkInBand(f *Font, id uint32, lo, hi float32) (a, b float32, ok bool) {
	if f == nil || f.native == 0 {
		return 1, 0, false
	}
	defer runtime.KeepAlive(f)
	key := bandKey{f, id, lo, hi}
	if v, seen := e.bands[key]; seen {
		return v[0], v[1], v[0] <= v[1]
	}
	if len(e.bands) >= 4096 {
		clear(e.bands)
	}
	ax, bx, found := glyphBand(f.native, uint16(id), float64(lo), float64(hi))
	v := [2]float32{1, 0}
	if found {
		v = [2]float32{float32(ax), float32(bx)}
	}
	e.bands[key] = v
	return v[0], v[1], found
}

// The outline of a glyph, flattened into segments, as CGPathApply hands
// its elements to the one callback made for it. outlineMu serializes the
// engines that read outlines, each System's on a goroutine of its own.
var (
	outlineMu   sync.Mutex
	outlineOnce sync.Once
	outlineFn   uintptr
	outlineSegs [][4]float64
	outlineAt   [2]float64 // the current point
	outlineFrom [2]float64 // the start of the subpath
)

type cgPathElement struct {
	kind   int32
	points *cgPoint
}

// glyphBand returns the horizontal span of the outline of a glyph within
// lo <= y <= hi points, without cloning outlineSegs.
func glyphBand(font uintptr, glyph uint16, lo, hi float64) (a, b float64, ok bool) {
	outlineMu.Lock()
	defer outlineMu.Unlock()
	outlineOnce.Do(func() {
		outlineFn = purego.NewCallback(func(_ uintptr, el *cgPathElement) uintptr {
			pt := func(i int) [2]float64 {
				p := unsafe.Slice(el.points, i+1)[i]
				return [2]float64{p.x, p.y}
			}
			line := func(q [2]float64) {
				outlineSegs = append(outlineSegs, [4]float64{outlineAt[0], outlineAt[1], q[0], q[1]})
				outlineAt = q
			}
			switch el.kind {
			case 0: // move
				outlineAt = pt(0)
				outlineFrom = outlineAt
			case 1: // line
				line(pt(0))
			case 2, 3: // quadratic and cubic curves, in 16 lines
				var ctrl [4][2]float64
				ctrl[0], ctrl[1], ctrl[2] = outlineAt, pt(0), pt(1)
				c := ctrl[:3]
				if el.kind == 3 {
					ctrl[3] = pt(2)
					c = ctrl[:4]
				}
				for k := 1; k <= 16; k++ {
					t := float64(k) / 16
					line(bezier(c, t))
				}
			case 4: // close
				line(outlineFrom)
			}
			return 0
		})
	})
	outlineSegs = outlineSegs[:0]
	path := ctFontCreatePath(font, glyph, 0)
	if path == 0 {
		return 0, 0, false
	}
	cgPathApply(path, 0, outlineFn)
	cgPathRelease(path)
	return bandX(outlineSegs, lo, hi)
}

// bezier returns the point at t of a Bézier curve of control points c.
func bezier(c [][2]float64, t float64) [2]float64 {
	var stack [4][2]float64
	p := stack[:0]
	if len(c) <= len(stack) {
		p = stack[:copy(stack[:], c)]
	} else {
		p = slices.Clone(c)
	}
	for n := len(p) - 1; n > 0; n-- {
		for k := range n {
			p[k] = [2]float64{p[k][0] + (p[k+1][0]-p[k][0])*t, p[k][1] + (p[k+1][1]-p[k][1])*t}
		}
	}
	return p[0]
}

// shadeGray returns the sRGB gray of the relative luminance a shade
// stands for.
func shadeGray(shade glyphShade) float64 {
	y := float64(shade) / shadesCount
	if y <= 0.0031308 {
		return y * 12.92
	}
	return 1.055*math.Pow(y, 1/2.4) - 0.055
}
