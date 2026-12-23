package text

import (
	"image"
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/scene"
)

// JoinsGlyphs reports whether glyphs of a run whose edges share pixels
// look as the system's text stack draws them only joined (GlyphRun), with
// their coverage added before blending (cairo, GTK), rather than blended
// each in turn as renderers do (Core Graphics, Direct2D).
func (s *System) joinsGlyphs() bool {
	if s == nil || s.closed.Load() {
		return false
	}
	box := s.ensureEngineBox()
	if box == nil || box.e == nil {
		return false
	}
	return box.e.join()
}

// Shares reports whether glyphs a and b, their bitmaps' top-left corners
// at (ax, ay) and (bx, by) device pixels, both cover a pixel.
func (s *System) shares(a glyphImg, ax, ay float32, b glyphImg, bx, by float32) bool {
	if s == nil || s.pool == nil || s.closed.Load() || !a.OK || !b.OK || a.Colored || b.Colored || a.Subpixel != b.Subpixel {
		return false
	}
	ax0, ay0 := int(math.Floor(float64(ax))), int(math.Floor(float64(ay)))
	bx0, by0 := int(math.Floor(float64(bx))), int(math.Floor(float64(by)))
	ra := image.Rect(ax0, ay0, ax0+int(a.W), ay0+int(a.H))
	rb := image.Rect(bx0, by0, bx0+int(b.W), by0+int(b.H))
	r := ra.Intersect(rb)
	if r.Empty() {
		return false
	}
	s.pool.mu.Lock()
	defer s.pool.mu.Unlock()
	pa := s.pool.Mask
	if a.Subpixel {
		pa = s.pool.Color
	}
	pageA := pa.Page(atlas.PageID(a.Page))
	pageB := pa.Page(atlas.PageID(b.Page))
	if pageA == nil || pageB == nil || pageA.Generation() != a.Gen || pageB.Generation() != b.Gen {
		return false
	}
	pixA := pageA.Pixels()
	pixB := pageB.Pixels()
	if pixA == nil || pixB == nil {
		return false
	}
	covers := func(pix []byte, strideW int, g glyphImg, x, y int) bool {
		i := (int(g.Y)+y)*strideW + int(g.X) + x
		if pa.Options().BPP == 1 {
			return pix[i] != 0
		}
		p := pix[4*i:]
		return p[0]|p[1]|p[2] != 0
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if covers(pixA, pageA.W, a, x-ra.Min.X, y-ra.Min.Y) && covers(pixB, pageB.W, b, x-rb.Min.X, y-rb.Min.Y) {
				return true
			}
		}
	}
	return false
}

// GlyphRun returns glyphs ids of a font, their pens at xs device pixels
// from the left, joined as the system's text stack draws a run whose
// antialiased edges share pixels (JoinsGlyphs): their coverage added and
// clamped. The glyphs are for text of a shade, on an opaque background or
// not, as for Glyph. Left is relative to the pixel the first pen is in.
func (s *System) glyphRun(f *Font, ids []uint32, xs []float32, scale float32, shade glyphShade, opaque bool) glyphImg {
	if s == nil || s.pool == nil || f == nil || f.isColor() || len(ids) == 0 || len(ids) != len(xs) || s.closed.Load() || !validRasterScale(scale) {
		return glyphImg{}
	}
	var gsBuf [64]glyphImg
	gs := gsBuf[:0]
	if len(ids) > len(gsBuf) {
		gs = make([]glyphImg, 0, len(ids))
	}
	for i, id := range ids {
		gs = append(gs, s.rasterGlyph(f, id, scale, xs[i], shade, opaque))
	}
	s.lock()
	defer s.unlock()
	eng := s.activeEngineLocked()
	if eng == nil {
		return glyphImg{}
	}
	shade = f.shadeFor(shade)
	subpixel := opaque && s.subpixel.Load()
	origin := math.Floor(float64(xs[0]))
	var key strings.Builder
	key.WriteString(strconv.FormatUint(uint64(uint32(scale*256+0.5)), 10))
	key.WriteByte(byte('0' + shade))
	if subpixel {
		key.WriteByte('s')
	}
	for i, id := range ids {
		q, _, carry := s.placeWith(eng, f, scale, subpixel, xs[i])
		key.WriteByte(' ')
		key.WriteString(strconv.FormatUint(uint64(id), 10))
		key.WriteByte('@')
		key.WriteString(strconv.Itoa(int(math.Floor(float64(xs[i])) - origin + float64(carry))))
		key.WriteByte('+')
		key.WriteString(strconv.Itoa(q))
	}
	g, _ := s.compositeGlyphRunLocked(key.String(), f, ids, gs, xs, origin, scale, shade, opaque, false)
	return g
}

type runFaceKey struct {
	faceID    uint32
	faceFlags uint8
	font      *Font
}

// GlyphRunRetained returns a translation-invariant joined glyph run for retained
// GPU text layers, quantizing glyph offsets relative to xs[0] while preserving
// font-smoothing shade and subpixel parity.
func (s *System) glyphRunRetained(f *Font, ids []uint32, xs []float32, scale float32, shade glyphShade, opaque bool) glyphImg {
	if s == nil || s.pool == nil || f == nil || f.isColor() || len(ids) == 0 || len(ids) != len(xs) || s.closed.Load() || !validRasterScale(scale) {
		return glyphImg{}
	}
	atomic.StoreUint64(&f.lastUsed, s.fontUseSeq.Add(1))
	p := s.pool
	shade = f.shadeFor(shade)
	subpixel := opaque && s.subpixel.Load()
	var relBuf [64]float32
	rel := relBuf[:0]
	if len(xs) > len(relBuf) {
		rel = make([]float32, 0, len(xs))
	}
	var keyScratch [256]byte
	keyBuf := keyScratch[:0]
	keyBuf = append(keyBuf, 'R')
	keyBuf = strconv.AppendUint(keyBuf, uint64(uint32(scale*256+0.5)), 10)
	keyBuf = append(keyBuf, byte('0'+shade))
	if subpixel {
		keyBuf = append(keyBuf, 's')
	}
	x0 := xs[0]
	for i, x := range xs {
		r := float32(math.Round(float64(x - x0)))
		rel = append(rel, r)
		keyBuf = append(keyBuf, ' ')
		keyBuf = strconv.AppendUint(keyBuf, uint64(ids[i]), 10)
		keyBuf = append(keyBuf, '@')
		keyBuf = strconv.AppendInt(keyBuf, int64(int(r)), 10)
	}

	p.mu.RLock()
	if s.closed.Load() {
		p.mu.RUnlock()
		return glyphImg{}
	}
	faceID, faceFlags, fallbackFont := s.faceKey(f)
	fk := runFaceKey{faceID: faceID, faceFlags: faceFlags, font: fallbackFont}
	if e, ok := p.runs[fk][string(keyBuf)]; ok {
		touchEntry(p, e, p.frame.Load())
		g := e.glyphImg
		p.mu.RUnlock()
		return g
	}
	if _, out := p.outRuns[fk][string(keyBuf)]; out {
		p.mu.RUnlock()
		return glyphImg{}
	}
	p.mu.RUnlock()

	var gsBuf [64]glyphImg
	gs := gsBuf[:0]
	if len(ids) > len(gsBuf) {
		gs = make([]glyphImg, 0, len(ids))
	}
	for _, id := range ids {
		gs = append(gs, s.glyphRetained(f, id, scale, shade, opaque))
	}

	keyStr := string(keyBuf)
	s.pool.mu.Lock()
	g, retryWithSysLock := s.compositeGlyphRunLocked(keyStr, f, ids, gs, rel, 0, scale, shade, opaque, true)
	s.pool.mu.Unlock()
	if retryWithSysLock {
		s.lock()
		g, _ = s.compositeGlyphRunLocked(keyStr, f, ids, gs, rel, 0, scale, shade, opaque, true)
		s.unlock()
	}
	return g
}

func (s *System) compositeGlyphRunLocked(keyStr string, f *Font, ids []uint32, gs []glyphImg, xs []float32, origin float64, scale float32, shade glyphShade, opaque, retained bool) (glyphImg, bool) {
	if s.closed.Load() {
		return glyphImg{}, false
	}
	p := s.pool
	frame := p.frame.Load()
	shade = f.shadeFor(shade)
	faceID, faceFlags, fallbackFont := s.faceKey(f)
	fk := runFaceKey{faceID: faceID, faceFlags: faceFlags, font: fallbackFont}
	if e, ok := p.runs[fk][keyStr]; ok {
		touchEntry(p, e, frame)
		return e.glyphImg, false
	}
	if _, out := p.outRuns[fk][keyStr]; out {
		return glyphImg{}, false
	}
	markOutRun := func() {
		if p.outRuns == nil {
			p.outRuns = map[runFaceKey]map[string]struct{}{}
		}
		if p.outRuns[fk] == nil {
			p.outRuns[fk] = map[string]struct{}{}
		}
		p.outRuns[fk][keyStr] = struct{}{}
	}
	subpixel := opaque && s.subpixel.Load()
	scaleQ := uint32(scale*256 + 0.5)

	for i, g := range gs {
		if g.OK {
			pg := p.atlasForImage(g).Page(atlas.PageID(g.Page))
			if pg != nil && pg.Active() && pg.Generation() == g.Gen {
				continue
			}
		}
		// Either !g.OK or g's page was reclaimed before p.mu.Lock(): check the
		// live cache and p.outGlyphs before attempting re-rasterization so
		// overflowed constituents are never silently dropped into a partial run.
		var q int
		var carry float32
		if !retained {
			eng := s.activeEngineLocked()
			if eng == nil {
				return glyphImg{}, false
			}
			q, _, carry = s.placeWith(eng, f, scale, subpixel, xs[i])
		}
		gk := glyphKey{faceID: faceID, id: ids[i], scale: scaleQ, subX: uint8(q), shade: shade, subpixel: subpixel, faceFlags: faceFlags, font: fallbackFont}
		if e, ok := p.glyphs[gk]; ok {
			if !e.OK {
				touchEntry(p, e, frame)
				gs[i] = glyphImg{}
				continue
			}
			pg := p.atlasForImage(e.glyphImg).Page(atlas.PageID(e.Page))
			if pg != nil && pg.Active() && pg.Generation() == e.Gen {
				touchEntry(p, e, frame)
				img := e.glyphImg
				if !retained {
					img.Left += carry
				}
				gs[i] = img
				continue
			}
			delete(p.glyphs, gk)
		}
		if _, out := p.outGlyphs[gk]; out {
			markOutRun()
			return glyphImg{}, false
		}
		if s.closed.Load() {
			return glyphImg{}, false
		}
		box := s.engBox.Load()
		if box == nil || (retained && !box.concurrent && !s.lockedLayout) {
			if retained && !s.lockedLayout {
				return glyphImg{}, true
			}
			return glyphImg{}, false
		}
		eng := box.e
		if eng == nil {
			return glyphImg{}, false
		}
		failedBefore := p.failed
		if retained {
			gs[i] = s.glyphRetainedLocked(eng, f, ids[i], scale, shade, opaque)
		} else {
			gs[i] = s.glyphLocked(eng, f, ids[i], scale, xs[i], shade, opaque, 0, 0, nil)
		}
		if p.failed != failedBefore {
			markOutRun()
			return glyphImg{}, false
		}
		if !gs[i].OK {
			if _, out := p.outGlyphs[gk]; out {
				markOutRun()
				return glyphImg{}, false
			}
			if _, cached := p.glyphs[gk]; !cached {
				return glyphImg{}, false
			}
		}
	}
	b := s.addGlyphs(gs, xs, origin)
	if b.w <= 0 || b.h <= 0 || b.w >= atlas.MaxAtlasSize || b.h > 2048 {
		return glyphImg{}, false
	}
	kind := scene.AtlasMask
	if b.subpixel {
		kind = scene.AtlasColor
	}
	slot, ok := s.alloc(kind, b.w, b.h)
	if !ok {
		markOutRun()
		return glyphImg{}, false
	}
	a := p.atlasFor(kind)
	if kind == scene.AtlasColor {
		a.Put(slot, b.pix, 4*b.w)
	} else {
		a.Put(slot, b.pix, b.w)
	}
	p.glyphsRasterized.Add(1)
	p.atlasUploadBytes.Add(uint64(len(b.pix)))
	g := glyphImg{
		OK: true, Subpixel: b.subpixel, Thin: f != nil && f.thin,
		Page: uint16(slot.Page), X: slot.X, Y: slot.Y, W: slot.W, H: slot.H,
		Left: float32(b.left), Top: float32(b.top), Gen: slot.Gen,
	}
	if p.runs[fk] == nil {
		p.runs[fk] = map[string]*atlasEntry{}
	}
	p.runs[fk][keyStr] = newAtlasEntry(g, frame)
	return g, false
}

// addGlyphs adds the coverage of glyphs placed alone, their pens at xs,
// clamped, as cairo composites the glyphs of a run, into a bitmap placed
// from the pixel origin.
func (s *System) addGlyphs(gs []glyphImg, xs []float32, origin float64) bitmap {
	var box image.Rectangle
	rects := make([]image.Rectangle, len(gs))
	for i, g := range gs {
		if !g.OK {
			continue
		}
		x := int(math.Floor(float64(xs[i]))-origin) + int(g.Left)
		rects[i] = image.Rect(x, int(g.Top), x+int(g.W), int(g.Top)+int(g.H))
		box = box.Union(rects[i])
	}
	if box.Empty() {
		return bitmap{}
	}
	w, h := box.Dx(), box.Dy()
	if w <= 0 || h <= 0 || w >= atlas.MaxAtlasSize || h > 2048 {
		return bitmap{}
	}
	subpixel := false
	foundOK := false
	for _, g := range gs {
		if !g.OK {
			continue
		}
		if g.Colored {
			return bitmap{}
		}
		if !foundOK {
			subpixel = g.Subpixel
			foundOK = true
		} else if g.Subpixel != subpixel {
			return bitmap{}
		}
	}
	at, bpp := s.pool.Mask, 1
	if subpixel {
		at, bpp = s.pool.Color, 4
	}
	sum := make([]uint16, w*h*bpp)
	for i, g := range gs {
		if !g.OK {
			continue
		}
		page := at.Page(atlas.PageID(g.Page))
		if page == nil {
			return bitmap{}
		}
		srcPix := page.Pixels()
		if srcPix == nil || page.Generation() != g.Gen {
			return bitmap{}
		}
		r := rects[i]
		for y := range int(g.H) {
			src := srcPix[((int(g.Y)+y)*page.W+int(g.X))*bpp:]
			dst := sum[((r.Min.Y-box.Min.Y+y)*w+r.Min.X-box.Min.X)*bpp:]
			for k := range int(g.W) * bpp {
				dst[k] += uint16(src[k])
			}
		}
	}
	pix := make([]byte, len(sum))
	for i, v := range sum {
		pix[i] = uint8(min(v, 255))
	}
	return bitmap{left: box.Min.X, top: box.Min.Y, w: w, h: h, pix: pix, subpixel: subpixel}
}
