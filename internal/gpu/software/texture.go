package software

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

type sampleBox struct{ minX, minY, maxX, maxY int }

type texSampler struct {
	ready              bool
	desc               gpu.ExternalTextureDesc
	img                gpu.ImageEntry
	sb, uvSB           sampleBox
	u0, v0, uw, vh     float32
	yStride, uvStride  int
	uvScaleX, uvScaleY float32
	isYCbCr, nearest   bool
}

func makeSampleBox(w, h int, u0, v0, uw, vh float32) (sampleBox, bool) {
	minX, minY := max(int(math.Floor(float64(u0))), 0), max(int(math.Floor(float64(v0))), 0)
	maxX, maxY := min(int(math.Ceil(float64(u0+uw)))-1, w-1), min(int(math.Ceil(float64(v0+vh)))-1, h-1)
	if w <= 0 || h <= 0 || minX > maxX || minY > maxY {
		return sampleBox{}, false
	}
	return sampleBox{minX: minX, minY: minY, maxX: maxX, maxY: maxY}, true
}

func normalizeUVRect(u0, v0, du, dv float32, w, h int, forceNorm bool) (float32, float32, float32, float32) {
	if du <= 0 || dv <= 0 {
		return 0, 0, float32(w), float32(h)
	}
	if forceNorm || (u0 >= 0 && v0 >= 0 && u0+du <= 1.0001 && v0+dv <= 1.0001 && (w > 1 || h > 1)) {
		return u0 * float32(w), v0 * float32(h), du * float32(w), dv * float32(h)
	}
	return u0, v0, du, dv
}

func makeImageSampler(img gpu.ImageEntry, uv [4]float32, forceNorm, nearest bool) texSampler {
	u0, v0, uw, vh := normalizeUVRect(uv[0], uv[1], uv[2], uv[3], img.Width, img.Height, forceNorm)
	sb, ok := makeSampleBox(img.Width, img.Height, u0, v0, uw, vh)
	if !ok {
		return texSampler{}
	}
	return texSampler{ready: true, img: img, sb: sb, u0: u0, v0: v0, uw: uw, vh: vh, nearest: nearest}
}

func makeExternalTexSampler(reg *gpu.TextureRegistry, texID uint16, uv [4]float32, nearest bool) texSampler {
	if reg == nil || texID == 0 {
		return texSampler{}
	}
	// Software reads CPU pixels synchronously within Render(), so use Peek to avoid
	// latching pending GPU fence/timeline binds on shared TextureRegistries (GFX-01).
	entry, ok := reg.Peek(texID)
	d := entry.Desc
	if !ok || !entry.HasCur {
		return texSampler{}
	}
	planes, ok := gpu.CPUPlanes(&d)
	if !ok {
		return texSampler{}
	}
	u0, v0, uw, vh := normalizeUVRect(uv[0], uv[1], uv[2], uv[3], d.Width, d.Height, false)
	sb, sbOK := makeSampleBox(d.Width, d.Height, u0, v0, uw, vh)
	if !sbOK {
		return texSampler{}
	}
	s := texSampler{ready: true, desc: d, sb: sb, u0: u0, v0: v0, uw: uw, vh: vh, nearest: nearest}
	if d.Format.IsYCbCr() {
		s.isYCbCr, s.yStride, s.uvStride = true, planes.YStride, planes.ChromaStride
		s.uvSB = sampleBox{minX: 0, minY: 0, maxX: planes.ChromaW - 1, maxY: planes.ChromaH - 1}
		s.uvScaleX, s.uvScaleY = float32(planes.ChromaW)/float32(d.Width), float32(planes.ChromaH)/float32(d.Height)
		return s
	}
	fmt := gpu.FormatRGBA8Premul
	if d.Format == gpu.TexFormatBGRA8Premul {
		fmt = gpu.FormatBGRA8Premul
	}
	s.img = gpu.ImageEntry{Pix: d.CPUPixels, Width: d.Width, Height: d.Height, Stride: planes.YStride, Format: fmt}
	return s
}

func (s *texSampler) sampleNormalized(u, v float32) [4]float32 {
	if !s.ready {
		return [4]float32{}
	}
	if s.isYCbCr {
		su, sv := s.u0+clamp01(u)*s.uw, s.v0+clamp01(v)*s.vh
		r, g, b, a := sampleYCbCr(&s.desc, s.yStride, s.uvStride, s.sb, s.uvSB, su, sv, s.uvScaleX, s.uvScaleY, s.nearest)
		return [4]float32{r, g, b, a}
	}
	ru := (s.u0 - float32(s.sb.minX)) + clamp01(u)*s.uw
	rv := (s.v0 - float32(s.sb.minY)) + clamp01(v)*s.vh
	r, g, b, a := sampleImageRel(s.img, s.sb, ru, rv, s.nearest)
	return [4]float32{r, g, b, a}
}

func bilinearTapCoords(sb sampleBox, su, sv float32) (x0, y0, x1, y1 int, fx, fy float32) {
	su = min(max(su, float32(sb.minX)+0.5), float32(sb.maxX)+0.5)
	sv = min(max(sv, float32(sb.minY)+0.5), float32(sb.maxY)+0.5)
	x, y := su-0.5, sv-0.5
	fxInt, fyInt := fastFloor32(x), fastFloor32(y)
	x0, y0 = min(max(fxInt, sb.minX), sb.maxX), min(max(fyInt, sb.minY), sb.maxY)
	return x0, y0, min(x0+1, sb.maxX), min(y0+1, sb.maxY), clamp01(x - float32(fxInt)), clamp01(y - float32(fyInt))
}

func bilinearTapCoordsRel(sb sampleBox, ru, rv float32) (x0, y0, x1, y1 int, fx, fy float32) {
	maxU, maxV := float32(sb.maxX-sb.minX)+0.5, float32(sb.maxY-sb.minY)+0.5
	ru = min(max(ru, 0.5), maxU)
	rv = min(max(rv, 0.5), maxV)
	x, y := ru-0.5, rv-0.5
	fxInt, fyInt := fastFloor32(x), fastFloor32(y)
	x0, y0 = min(max(sb.minX+fxInt, sb.minX), sb.maxX), min(max(sb.minY+fyInt, sb.minY), sb.maxY)
	return x0, y0, min(x0+1, sb.maxX), min(y0+1, sb.maxY), clamp01(x - float32(fxInt)), clamp01(y - float32(fyInt))
}

func bilerpU8(c00, c10, c01, c11 uint8, fx, fy float32) float32 {
	top := float32(c00) + (float32(c10)-float32(c00))*fx
	bot := float32(c01) + (float32(c11)-float32(c01))*fx
	return (top + (bot-top)*fy) * inv255
}

func sampleChannelBox(pix []byte, stride, bpp, ch int, sb sampleBox, su, sv float32, nearest bool) float32 {
	if nearest {
		return float32(pix[min(max(fastFloor32(sv), sb.minY), sb.maxY)*stride+min(max(fastFloor32(su), sb.minX), sb.maxX)*bpp+ch]) * inv255
	}
	x0, y0, x1, y1, fx, fy := bilinearTapCoords(sb, su, sv)
	y0Off, y1Off := y0*stride+ch, y1*stride+ch
	return bilerpU8(pix[y0Off+x0*bpp], pix[y0Off+x1*bpp], pix[y1Off+x0*bpp], pix[y1Off+x1*bpp], fx, fy)
}

func sampleChannelBoxRel(pix []byte, stride, bpp, ch int, sb sampleBox, ru, rv float32, nearest bool) float32 {
	if nearest {
		x := min(max(sb.minX+fastFloor32(ru), sb.minX), sb.maxX)
		y := min(max(sb.minY+fastFloor32(rv), sb.minY), sb.maxY)
		return float32(pix[y*stride+x*bpp+ch]) * inv255
	}
	x0, y0, x1, y1, fx, fy := bilinearTapCoordsRel(sb, ru, rv)
	y0Off, y1Off := y0*stride+ch, y1*stride+ch
	return bilerpU8(pix[y0Off+x0*bpp], pix[y0Off+x1*bpp], pix[y1Off+x0*bpp], pix[y1Off+x1*bpp], fx, fy)
}

func sampleRGBA8Box(pix []byte, stride int, sb sampleBox, su, sv float32) (r, g, b, a float32) {
	x0, y0, x1, y1, fx, fy := bilinearTapCoords(sb, su, sv)
	row0, row1, x0Off, x1Off := y0*stride, y1*stride, x0*4, x1*4
	p00, p10, p01, p11 := pix[row0+x0Off:], pix[row0+x1Off:], pix[row1+x0Off:], pix[row1+x1Off:]
	return bilerpU8(p00[0], p10[0], p01[0], p11[0], fx, fy), bilerpU8(p00[1], p10[1], p01[1], p11[1], fx, fy),
		bilerpU8(p00[2], p10[2], p01[2], p11[2], fx, fy), bilerpU8(p00[3], p10[3], p01[3], p11[3], fx, fy)
}

func sampleRGBA8BoxRel(pix []byte, stride int, sb sampleBox, ru, rv float32) (r, g, b, a float32) {
	x0, y0, x1, y1, fx, fy := bilinearTapCoordsRel(sb, ru, rv)
	row0, row1, x0Off, x1Off := y0*stride, y1*stride, x0*4, x1*4
	p00, p10, p01, p11 := pix[row0+x0Off:], pix[row0+x1Off:], pix[row1+x0Off:], pix[row1+x1Off:]
	return bilerpU8(p00[0], p10[0], p01[0], p11[0], fx, fy), bilerpU8(p00[1], p10[1], p01[1], p11[1], fx, fy),
		bilerpU8(p00[2], p10[2], p01[2], p11[2], fx, fy), bilerpU8(p00[3], p10[3], p01[3], p11[3], fx, fy)
}

func sampleRGBA8Nearest(pix []byte, stride int, sb sampleBox, su, sv float32) (r, g, b, a float32) {
	off := min(max(fastFloor32(sv), sb.minY), sb.maxY)*stride + min(max(fastFloor32(su), sb.minX), sb.maxX)*4
	return float32(pix[off+0]) * inv255, float32(pix[off+1]) * inv255, float32(pix[off+2]) * inv255, float32(pix[off+3]) * inv255
}

func sampleRGBA8NearestRel(pix []byte, stride int, sb sampleBox, ru, rv float32) (r, g, b, a float32) {
	off := min(max(sb.minY+fastFloor32(rv), sb.minY), sb.maxY)*stride + min(max(sb.minX+fastFloor32(ru), sb.minX), sb.maxX)*4
	return float32(pix[off+0]) * inv255, float32(pix[off+1]) * inv255, float32(pix[off+2]) * inv255, float32(pix[off+3]) * inv255
}

func sampleImageRel(img gpu.ImageEntry, sb sampleBox, ru, rv float32, nearest bool) (r, g, b, a float32) {
	if img.Format == gpu.FormatA8 {
		cov := sampleChannelBoxRel(img.Pix, img.Stride, 1, 0, sb, ru, rv, nearest)
		return cov, cov, cov, cov
	}
	if nearest {
		r, g, b, a = sampleRGBA8NearestRel(img.Pix, img.Stride, sb, ru, rv)
	} else {
		r, g, b, a = sampleRGBA8BoxRel(img.Pix, img.Stride, sb, ru, rv)
	}
	if img.Format == gpu.FormatBGRA8Premul {
		r, b = b, r
	}
	return r, g, b, a
}

func ycbcrToRGB(yVal, cbVal, crVal float32, cs gpu.YCbCrColorSpace, rng gpu.YCbCrRange) (r, g, b, a float32) {
	y, cb, cr := yVal, cbVal-0.5, crVal-0.5
	if rng != gpu.YCbCrRangeFull {
		y = clamp01((yVal - 16.0/255.0) * (255.0 / 219.0))
		cb, cr = (cbVal-128.0/255.0)*(255.0/224.0), (crVal-128.0/255.0)*(255.0/224.0)
	}
	switch cs {
	case gpu.YCbCrBT601:
		r, g, b = y+1.402*cr, y-0.34413629*cb-0.71413629*cr, y+1.772*cb
	case gpu.YCbCrBT2020:
		r, g, b = y+1.4746*cr, y-0.16455313*cb-0.57135313*cr, y+1.8814*cb
	default:
		r, g, b = y+1.5748*cr, y-0.18732427*cb-0.46812427*cr, y+1.8556*cb
	}
	return clamp01(r), clamp01(g), clamp01(b), 1
}

func sampleYCbCr(
	d *gpu.ExternalTextureDesc, yStride, uvStride int,
	ySB, uvSB sampleBox, su, sv, uvScaleX, uvScaleY float32, nearest bool,
) (r, g, b, a float32) {
	yVal := sampleChannelBox(d.CPUPixels, yStride, 1, 0, ySB, su, sv, nearest)
	csu, csv := su*uvScaleX, sv*uvScaleY
	var cbVal, crVal float32
	if d.Format == gpu.TexFormatI420 {
		cbVal = sampleChannelBox(d.CPUChroma, uvStride, 1, 0, uvSB, csu, csv, nearest)
		crVal = sampleChannelBox(d.CPUChromaV, uvStride, 1, 0, uvSB, csu, csv, nearest)
	} else {
		cbVal = sampleChannelBox(d.CPUChroma, uvStride, 2, 0, uvSB, csu, csv, nearest)
		crVal = sampleChannelBox(d.CPUChroma, uvStride, 2, 1, uvSB, csu, csv, nearest)
	}
	return ycbcrToRGB(yVal, cbVal, crVal, d.ColorSpace, d.Range)
}

func resolveAtlasPage(pa *atlas.PagedAtlas, pageID uint16) (*atlas.Page, []byte, bool) {
	if pa == nil {
		return nil, nil, false
	}
	pg := pa.Page(atlas.PageID(pageID))
	if pg == nil || !pg.Active() || pg.W <= 0 || pg.H <= 0 || pg.Pixels() == nil {
		return nil, nil, false
	}
	return pg, pg.Pixels(), true
}

func (r *Renderer) rasterizeGlyphRect(
	sc *scene.GPUScene, tgt *renderTarget, res gpu.Resources,
	xf scene.TransformGPU, clipIdx int32, zB, scale float32,
	gx, gy, gw, gh float32, uvRect [4]float32,
	page uint16, atlasKind scene.AtlasKind, ink [4]float32, isEmoji, isSubpixel, nearest bool,
) {
	if gw <= 0 || gh <= 0 || uvRect[2] <= 0 || uvRect[3] <= 0 {
		return
	}
	bounds := projectLocalToPixelRect(xf, geom.RectF{X: float64(gx - xf.InvScaleMax), Y: float64(gy - xf.InvScaleMax), W: float64(gw + 2*xf.InvScaleMax), H: float64(gh + 2*xf.InvScaleMax)}, scale, tgt.rect())
	if !r.intersectsDirty(tgt, bounds) {
		return
	}
	if res.AtlasLocker != nil {
		res.AtlasLocker.Lock()
		defer res.AtlasLocker.Unlock()
	}
	pa := res.AtlasFor(atlasKind)
	if pa == nil && (isEmoji || isSubpixel) {
		pa = res.ColorAtlas
	}
	pg, pix, ok := resolveAtlasPage(pa, page)
	if !ok {
		return
	}
	u0, v0, uw, vh := normalizeUVRect(uvRect[0], uvRect[1], uvRect[2], uvRect[3], pg.W, pg.H, true)
	sb, sbOK := makeSampleBox(pg.W, pg.H, u0, v0, uw, vh)
	if !sbOK {
		return
	}
	pStride, ch := pg.W*pg.BPP, 0
	if pg.BPP == 4 {
		ch = 3
	}
	invGW, invGH := 1.0/gw, 1.0/gh
	ox, oy := u0-float32(sb.minX), v0-float32(sb.minY)
	r.rasterizeItemPixels(sc, tgt, xf, clipIdx, zB, scale, bounds, func(_, _ int, dst []byte, lx, ly, clipCov float32) bool {
		rx, ry := (lx-gx)*invGW, (ly-gy)*invGH
		if rx < 0 || rx > 1 || ry < 0 || ry > 1 {
			return false
		}
		ru, rv := ox+rx*uw, oy+ry*vh
		if isSubpixel && pg.BPP == 4 {
			var covR, covG, covB, covA float32
			if nearest {
				covR, covG, covB, covA = sampleRGBA8NearestRel(pix, pStride, sb, ru, rv)
			} else {
				covR, covG, covB, covA = sampleRGBA8BoxRel(pix, pStride, sb, ru, rv)
			}
			covR = max(covR, 0) * clipCov
			covG = max(covG, 0) * clipCov
			covB = max(covB, 0) * clipCov
			covA = max(covA, 0) * clipCov
			if covR <= 0 && covG <= 0 && covB <= 0 && covA <= 0 {
				return false
			}
			blendOverSubpixel(dst,
				ink[0]*covR, ink[1]*covG, ink[2]*covB,
				ink[3]*covR, ink[3]*covG, ink[3]*covB, ink[3]*covA)
			return true
		}
		var sr, sg, sbC, sa float32
		if isEmoji && pg.BPP == 4 {
			if nearest {
				sr, sg, sbC, sa = sampleRGBA8NearestRel(pix, pStride, sb, ru, rv)
			} else {
				sr, sg, sbC, sa = sampleRGBA8BoxRel(pix, pStride, sb, ru, rv)
			}
			a := ink[3] * clipCov
			sr, sg, sbC, sa = sr*a, sg*a, sbC*a, sa*a
		} else {
			cov := sampleChannelBoxRel(pix, pStride, pg.BPP, ch, sb, ru, rv, nearest)
			if cov <= 0 {
				return false
			}
			// Platform rasterizers apply stem darkening per OS; shader blends linear coverage.
			m := cov * clipCov
			sr, sg, sbC, sa = ink[0]*m, ink[1]*m, ink[2]*m, ink[3]*m
		}
		if sa > 0 || sr > 0 || sg > 0 || sbC > 0 {
			blendOverPremul(dst, sr, sg, sbC, sa)
			return true
		}
		return false
	})
}

func (r *Renderer) drawGlyph(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, aux uint8, zB float32, res gpu.Resources, scale float32) {
	ink := resolveItemColor(it, flags, paramID, sc.Params)
	ak := scene.AtlasKind(aux)
	isSubpixel := flags&scene.FlagSubpixel != 0
	isEmoji := !isSubpixel && (flags&scene.FlagColorEmoji != 0 || ak == scene.AtlasColor)
	if (isEmoji || isSubpixel) && ak == scene.AtlasMask {
		ak = scene.AtlasColor
	}
	r.rasterizeGlyphRect(sc, tgt, res, xf, it.ClipIdx, zB, scale,
		it.Geom[0], it.Geom[1], it.Geom[2], it.Geom[3], it.Param,
		uint16(max(it.Extra0, 0)), ak, ink, isEmoji, isSubpixel, flags&scene.FlagFilterNearest != 0)
}

func (r *Renderer) drawGlyphRun(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, zB float32, res gpu.Resources, scale float32, stats *gpu.FrameStats) {
	glyphStart, chunkLen, gScale := int(math.Float32bits(it.Param[0])), int(it.Param[1]), it.Param[2]
	if chunkLen <= 0 {
		chunkLen = int(it.Geom[3])
	}
	if glyphStart < 0 || chunkLen <= 0 || glyphStart+chunkLen > len(sc.Glyphs) {
		return
	}
	if gScale <= 0 {
		gScale = 1
	}
	ink, nearest := resolveItemColor(it, flags, paramID, sc.Params), flags&scene.FlagFilterNearest != 0
	for sub := range chunkLen {
		gi := sc.Glyphs[glyphStart+sub]
		if int(gi.MetricIdx) >= len(sc.GlyphMetrics) {
			continue
		}
		stats.Instances++
		gm := sc.GlyphMetrics[gi.MetricIdx]
		page := uint16(gm.Page)
		if page == 0 && it.Extra0 > 0 {
			page = uint16(it.Extra0)
		}
		ak := scene.AtlasKind(gm.AtlasKind)
		isSubpixel := scene.ItemFlags(gi.Flags)&scene.FlagSubpixel != 0
		isEmoji := !isSubpixel && ((scene.ItemFlags(gi.Flags)&scene.FlagColorEmoji != 0) || ak == scene.AtlasColor)
		if (isEmoji || isSubpixel) && ak == scene.AtlasMask {
			ak = scene.AtlasColor
		}
		r.rasterizeGlyphRect(sc, tgt, res, xf, it.ClipIdx, zB, scale,
			it.Geom[0]+float32(gi.DXQ4)*0.0625*gScale, it.Geom[1]+float32(gi.DYQ4)*0.0625*gScale,
			gm.W*gScale, gm.H*gScale, [4]float32{gm.U0, gm.V0, gm.DU, gm.DV}, page, ak, ink, isEmoji, isSubpixel, nearest)
	}
}

func (r *Renderer) drawImage(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, aux uint8, zB float32, res gpu.Resources, scale float32) {
	bounds := itemPixelBounds(it, xf, 1.5*xf.InvScaleMax, scale, tgt.rect())
	tint := resolveItemColor(it, flags, paramID, sc.Params)
	if !r.intersectsDirty(tgt, bounds) || (tint[3] <= 0 && tint[0] <= 0 && tint[1] <= 0 && tint[2] <= 0) {
		return
	}
	assetID := uint16(paramID)
	if flags&scene.FlagParamColor != 0 || assetID == 0 {
		assetID = uint16(aux)
	}
	nearest := flags&scene.FlagFilterNearest != 0
	var samp texSampler
	if flags&scene.FlagExternalTex != 0 {
		samp = makeExternalTexSampler(res.Textures, assetID, it.Param, nearest)
	} else if res.Images != nil {
		if entry, ok := res.Images.Get(assetID, res.Images.Frame()); ok {
			samp = makeImageSampler(entry, it.Param, false, nearest)
		}
	} else if res.ColorAtlas != nil {
		if res.AtlasLocker != nil {
			res.AtlasLocker.Lock()
			defer res.AtlasLocker.Unlock()
		}
		if pg, pix, ok := resolveAtlasPage(res.ColorAtlas, uint16(aux)); ok && pg.BPP == 4 {
			samp = makeImageSampler(gpu.ImageEntry{Pix: pix, Width: pg.W, Height: pg.H, Stride: pg.W * 4, Format: gpu.FormatRGBA8Premul}, it.Param, true, nearest)
		}
	}
	if !samp.ready {
		return
	}
	hasSDF := it.Extra0 != 0 || flags&(scene.FlagRadii4Packed|scene.FlagSquircle|scene.FlagBevel) != 0
	useSDF := hasSDF || !isIntPixelAligned(it.Geom, xf, scale)
	pxScale, invW, invH := scale/max(xf.InvScaleMax, 1e-4), 1.0/max(it.Geom[2], 1e-6), 1.0/max(it.Geom[3], 1e-6)
	r.rasterizeItemPixels(sc, tgt, xf, it.ClipIdx, zB, scale, bounds, func(_, _ int, dst []byte, lx, ly, clipCov float32) bool {
		edgeCov := float32(1)
		if useSDF {
			edgeCov = clamp01(0.5 - evalItemBoxSDF(it, flags, lx, ly)*pxScale)
		} else if lx < it.Geom[0] || lx >= it.Geom[0]+it.Geom[2] || ly < it.Geom[1] || ly >= it.Geom[1]+it.Geom[3] {
			edgeCov = 0
		}
		if edgeCov <= 0 {
			return false
		}
		c := samp.sampleNormalized((lx-it.Geom[0])*invW, (ly-it.Geom[1])*invH)
		m := edgeCov * clipCov
		if sr, sg, sbC, sa := c[0]*tint[0]*m, c[1]*tint[1]*m, c[2]*tint[2]*m, c[3]*tint[3]*m; sa > 0 || sr > 0 || sg > 0 || sbC > 0 {
			blendOverPremul(dst, sr, sg, sbC, sa)
			return true
		}
		return false
	})
}

func isIntPixelAligned(g [4]float32, xf scene.TransformGPU, scale float32) bool {
	if xf.IsAxisAligned == 0 || xf.IsPersp != 0 {
		return false
	}
	x0 := (xf.H[0][0]*g[0] + xf.H[0][3]) * scale
	y0 := (xf.H[1][1]*g[1] + xf.H[1][3]) * scale
	x1 := (xf.H[0][0]*(g[0]+g[2]) + xf.H[0][3]) * scale
	y1 := (xf.H[1][1]*(g[1]+g[3]) + xf.H[1][3]) * scale
	nearInt := func(v float32) bool {
		return abs32(v-float32(math.Round(float64(v)))) <= 1e-4
	}
	return nearInt(x0) && nearInt(y0) && nearInt(x1) && nearInt(y1)
}
