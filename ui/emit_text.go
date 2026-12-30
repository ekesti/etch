package ui

import (
	"math"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gfx/svgbridge"
	"ekesti.dev/etch/internal/gfx/textbridge"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) unitAxisAlignedTranslation() (tx, ty float32, ok bool) {
	if v.enc == nil {
		return 0, 0, true
	}
	curXFIdx := v.enc.CurrentTransform()
	if curXFIdx == 0 {
		return 0, 0, true
	}
	xf, exists := v.enc.TransformAt(curXFIdx)
	if !exists || xf.IsAxisAligned == 0 || xf.IsPersp != 0 ||
		math.Abs(float64(xf.H[0][0]-1)) > 1e-3 || math.Abs(float64(xf.H[1][1]-1)) > 1e-3 {
		return 0, 0, false
	}
	return xf.H[0][3], xf.H[1][3], true
}

// snapTextOrigin aligns a local text origin to the nearest physical device pixel
// in screen space when under a unit-scale axis-aligned transform so 1:1 rasterized
// glyphs sample exact texel centers instead of blurring through bilinear filtering.
func (v *Root) snapTextOrigin(ox, oy float32) (float32, float32) {
	if v.enc == nil {
		return ox, oy
	}
	scale := v.enc.Scale()
	if scale <= 0 {
		return ox, oy
	}
	tx, ty, ok := v.unitAxisAlignedTranslation()
	if !ok {
		return ox, oy
	}
	sx := float32(math.Floor(float64((ox+tx)*scale)+0.5))/scale - tx
	sy := float32(math.Floor(float64((oy+ty)*scale)+0.5))/scale - ty
	return sx, sy
}

// canUseSubpixelText reports whether LCD RGB subpixel glyph masks (Windows ClearType /
// Linux Fontconfig RGB) can be blended directly onto the current opaque render target.
func (v *Root) canUseSubpixelText(vectorMode bool) bool {
	if vectorMode || !v.curFrameOpaque || v.enc == nil || v.enc.CurrentSpan() != 0 {
		return false
	}
	_, _, ok := v.unitAxisAlignedTranslation()
	return ok
}

func (v *Root) textContentOrigin(id NodeID, box *layoutBox, st *layoutStyle, vis *visualFacet, scale float32) (ox, oy float32, insets Edge) {
	if st.Pad != (Edge{}) || vis.HasBorder {
		insets = v.nodeContentInsets(id, v.effectiveDir(id) == DirRTL)
	}
	ox, oy = box.AbsX+insets.Left, box.AbsY+insets.Top
	if v.enc != nil {
		ox, oy = v.snapTextOrigin(ox, oy)
	} else if scale > 0 {
		ox = float32(math.Floor(float64(ox*scale)+0.5)) / scale
		oy = float32(math.Floor(float64(oy*scale)+0.5)) / scale
	}
	return ox, oy, insets
}

func (v *Root) emitTextNode(id NodeID, ws *emitWalkState, box *layoutBox, st *layoutStyle, vis *visualFacet, in *interactNodeState, noHit, hasClip bool, clip geom.RectF) (firstItem, endItem uint32, hasDefaultFgSlots, skipped bool) {
	tx := v.nodeText(id)
	if tx == nil {
		return 0, 0, false, false
	}
	col := resolveFgRGBA(vis)
	var scale float32
	if v.enc != nil {
		scale = v.enc.Scale()
	}
	ox, oy, insets := v.textContentOrigin(id, box, st, vis, scale)
	contentW := max(box.Rect[2]-insets.Left-insets.Right, 0)
	rtl := v.effectiveDir(id) == DirRTL
	wantW := contentW
	if tx.hasArrangedW {
		wantW = tx.arrangedW
	} else if textWidthInsensitive(tx, rtl) {
		wantW = 0
	}
	if tx.src != nil && v.textSys != nil && len(tx.spans) == 0 && effectiveMaxLines(tx.opts) == 0 {
		if tx.doc == nil || tx.dirty || tx.doc.Source() != tx.src ||
			tx.src.Version() != tx.doc.Version() ||
			math.Abs(float64(tx.doc.Params().Width-wantW)) > 1e-3 {
			v.ensureDocLayout(tx, wantW, rtl)
		}
	}
	if tx.doc != nil {
		itemStart, itemEnd, sk := v.emitDocTextLayout(id, ws, tx, tx.doc, vis, in, noHit, ox, oy, contentW, col, hasClip, clip)
		return itemStart, itemEnd, false, sk
	}
	if tx.str == "" {
		return 0, 0, false, false
	}
	if v.textSys != nil && (tx.layout == nil || tx.dirty || math.Abs(float64(tx.layout.Params.Width-wantW)) > 1e-3) {
		tx.layout = v.textSys.LayoutFrom(tx.layout, v.textParamsForRTL(tx, wantW, rtl))
		tx.dirty = false
	}
	if tx.layout == nil {
		return 0, 0, false, false
	}
	if tx.hasSel && tx.selEnd > tx.selStart {
		sc := tx.selColor
		if sc.IsZero() {
			sc = defaultSelectionColor
		}
		selCol := sc.Premul()
		rects := tx.layout.AppendSelection(v.selRectScratch[:0], tx.selStart, tx.selEnd, false)
		v.selRectScratch = rects
		for _, sr := range rects {
			v.enc.FillRect(geom.RectF{X: float64(ox + sr.X), Y: float64(oy + sr.Y), W: float64(sr.W), H: float64(sr.H)}, [4]float32{}, selCol, 0, scene.KindRect, scene.BucketUnified)
		}
	}
	if len(tx.spans) > 0 {
		s, e, sk := v.emitRichTextLayout(tx, ox, oy, col, hasClip, clip, ws.dynamicScaleDepth > 0)
		return s, e, true, sk
	}
	itemStart := uint32(v.enc.ItemCount())
	sk := v.emitShapedTextLayout(tx.layout, ox, oy, col, hasClip, clip, ws.dynamicScaleDepth > 0)
	return itemStart, uint32(v.enc.ItemCount()), false, sk
}

const nearUnitRasterScaleThreshold float32 = 1.2

func resolveGlyphRenderModeFor(fontSize, surfScale float32, hasXF bool, curXF scene.TransformGPU, inDynScale bool) (rasterScale float32, vectorMode bool) {
	if surfScale <= 0 {
		surfScale = 1
	}
	xfScale := float32(1)
	if hasXF && curXF.InvScaleMax > 1e-4 {
		xfScale = 1.0 / curXF.InvScaleMax
	}
	rasterScale = surfScale
	// Keep atlas rasterScale fixed at surfScale during downscale and subtle near-unit
	// scale pops (e.g. 0.85..1.0 reveals, 1.08..1.0 depth settles, or bouncy overshoot)
	// so Frame 0 and settled 1.0x share identical glyph atlas entries without
	// mid-animation bitmap-swap jitter or CacheScaled invalidation.
	if xfScale > nearUnitRasterScaleThreshold {
		rasterScale = min(max(float32(math.Round(float64(surfScale*xfScale)*4))/4, 0.5), 8.0)
	}
	if fontSize <= 0 {
		fontSize = 14
	}
	effDIPSize := fontSize * xfScale
	vectorMode = inDynScale || (hasXF && (curXF.IsAxisAligned == 0 || curXF.IsPersp != 0)) || effDIPSize >= 64
	return rasterScale, vectorMode
}

func (v *Root) resolveGlyphRenderMode(fontSize float32, inDynScale bool) (surfScale, rasterScale float32, vectorMode bool) {
	surfScale = float32(1)
	var curXF scene.TransformGPU
	hasXF := false
	if v.enc != nil {
		if s := v.enc.Scale(); s > 0 {
			surfScale = s
		}
		if curXFIdx := v.enc.CurrentTransform(); curXFIdx != 0 {
			if xf, ok := v.enc.TransformAt(curXFIdx); ok {
				curXF = xf
				hasXF = true
			}
		}
	}
	rasterScale, vectorMode = resolveGlyphRenderModeFor(fontSize, surfScale, hasXF, curXF, inDynScale)
	return surfScale, rasterScale, vectorMode
}

func (v *Root) nodeHasDynamicFg(id NodeID, vis *visualFacet, in *interactNodeState, noHit bool) bool {
	if cb, ok := v.colorBinds[id]; ok && cb.fg.exprHandle() != 0 {
		return true
	}
	if !noHit && in != nil && in.hasInteractive &&
		(in.interactive.Hover.mask&styleFg != 0 || in.interactive.Press.mask&styleFg != 0 || in.interactive.Focus.mask&styleFg != 0) {
		return true
	}
	if vis.HasAnim {
		if an, ok := v.anims[id]; ok && an.flags&rt.AnimFlagFg != 0 {
			return true
		}
	}
	return false
}

func (v *Root) canUseDocBands(
	id NodeID, tx *textNodeState, vis *visualFacet, in *interactNodeState,
	inLayerSpan, accessOn, noHit bool,
	surfScale float32, hasXF bool, curXF scene.TransformGPU, inDynScale bool,
) bool {
	if tx == nil || tx.doc == nil || v.textSys == nil || inLayerSpan || accessOn {
		return false
	}
	if tx.doc.ParagraphCount() == 0 {
		return false
	}
	if tx.hasSel && tx.selEnd > tx.selStart {
		return false
	}
	if v.nodeHasDynamicFg(id, vis, in, noHit) {
		return false
	}
	_, vectorMode := resolveGlyphRenderModeFor(tx.doc.Params().Style.Size, surfScale, hasXF, curXF, inDynScale)
	return !vectorMode
}

func (v *Root) retireDocBands(tx *textNodeState, ws *emitWalkState) {
	if tx == nil || len(tx.docBands) == 0 {
		return
	}
	retiredAny := false
	for i := range tx.docBands {
		if sid := tx.docBands[i].segID; sid != 0 {
			ws.txn.Deletes = append(ws.txn.Deletes, sid)
			retiredAny = true
		}
	}
	tx.docBands = tx.docBands[:0]
	tx.docActiveFirst, tx.docActiveLast = 0, 0
	if retiredAny && !ws.txn.FullDamage {
		ws.txn.FullDamage = true
	}
}

func (v *Root) cachedGlyphPath(f *text.Font, gid uint32) []text.PathSeg {
	if f == nil {
		return nil
	}
	if v.glyphPathCache == nil {
		v.glyphPathCache = make(map[glyphPathKey][]text.PathSeg, 128)
	}
	k := glyphPathKey{font: f, id: gid}
	if segs, ok := v.glyphPathCache[k]; ok {
		return segs
	}
	if len(v.glyphPathCache) >= 4096 {
		clear(v.glyphPathCache)
	}
	segs := text.GlyphPath(f, gid)
	v.glyphPathCache[k] = segs
	return segs
}

func (v *Root) appendGlyphOutlineCmds(segs []text.PathSeg, gx, gy float32) {
	for _, s := range segs {
		switch s.Op {
		case text.PathMove:
			v.glyphCurveCmds = append(v.glyphCurveCmds, svg.PathCmd{Op: svg.PathMove, X0: gx + s.Pts[0][0], Y0: gy - s.Pts[0][1]})
		case text.PathLine:
			v.glyphCurveCmds = append(v.glyphCurveCmds, svg.PathCmd{Op: svg.PathLine, X0: gx + s.Pts[0][0], Y0: gy - s.Pts[0][1]})
		case text.PathQuad:
			v.glyphCurveCmds = append(v.glyphCurveCmds, svg.PathCmd{Op: svg.PathQuad, X0: gx + s.Pts[0][0], Y0: gy - s.Pts[0][1], X1: gx + s.Pts[1][0], Y1: gy - s.Pts[1][1]})
		case text.PathCubic:
			v.glyphCurveCmds = append(v.glyphCurveCmds, svg.PathCmd{Op: svg.PathCubic, X0: gx + s.Pts[0][0], Y0: gy - s.Pts[0][1], X1: gx + s.Pts[1][0], Y1: gy - s.Pts[1][1], X2: gx + s.Pts[2][0], Y2: gy - s.Pts[2][1]})
		case text.PathClose:
			v.glyphCurveCmds = append(v.glyphCurveCmds, svg.PathCmd{Op: svg.PathClose})
		}
	}
}

func (v *Root) flushGlyphCurveCmds(col [4]float32) {
	v.flushGlyphCurveCmdsAt(0, 0, col)
}

func (v *Root) flushGlyphCurveCmdsAt(ox, oy float32, col [4]float32) {
	if len(v.glyphCurveCmds) == 0 {
		return
	}
	p := svg.WrapPath(v.glyphCurveCmds)
	v.glyphCurveCmds = v.glyphCurveCmds[:0]
	if p.Empty() {
		return
	}
	shapeID, bbox, ok := v.ensureCurveTable().Intern(p.Hash(), true, func(b *scene.CurveBuilder) { svgbridge.PathBuildCurve(p, b) })
	if !ok || shapeID == 0 {
		return
	}
	pushedXF := false
	if ox != 0 || oy != 0 {
		v.enc.PushLocalTransform2D(scene.Transform2D{1, 0, 0, 1, ox, oy}, false)
		pushedXF = true
	}
	xfFl := scene.PackXFFlags(v.enc.CurrentTransform(), 0)
	g4 := [4]float32{bbox[0], bbox[1], bbox[2] - bbox[0], bbox[3] - bbox[1]}
	v.enc.EmitItem(scene.KindCurve, 0, 1, xfFl, g4, col, [4]float32{math.Float32frombits(uint32(shapeID))}, 0, bbox, scene.BucketUnified)
	if pushedXF {
		v.enc.PopTransform()
	}
}

func textShadeForColor(col [4]float32) uint8 {
	unpremul := max(col[3], 1e-3)
	return textbridge.ShadeOf(
		uint8(min(max(col[0]/unpremul*255+0.5, 0), 255)),
		uint8(min(max(col[1]/unpremul*255+0.5, 0), 255)),
		uint8(min(max(col[2]/unpremul*255+0.5, 0), 255)),
	)
}

func (v *Root) appendGlyphLocked(buf []scene.GlyphPosInput, line *text.Line, g text.Glyph, lineBaseY, rasterScale float32, shade uint8, subpixel bool, lineSeq uint32) []scene.GlyphPosInput {
	penPx := g.X * rasterScale
	ix := float32(math.Floor(float64(penPx)))
	var img textbridge.GlyphRaster
	if textbridge.GlyphAtLocked != nil {
		img = textbridge.GlyphAtLocked(v.textSys, g.Font, g.ID, rasterScale, penPx, shade, subpixel)
	} else {
		img = textbridge.GlyphRetainedLocked(v.textSys, g.Font, g.ID, rasterScale, shade, subpixel)
	}
	if !img.OK || img.W == 0 || img.H == 0 {
		return buf
	}
	metric := scene.GlyphMetric{
		U0: float32(img.X) / img.PageW, V0: float32(img.Y) / img.PageH, DU: float32(img.W) / img.PageW, DV: float32(img.H) / img.PageH,
		W: float32(img.W) / rasterScale, H: float32(img.H) / rasterScale, Page: uint32(img.Page), AtlasKind: uint32(img.AtlasKind),
	}
	mIdx := v.enc.ResolveGlyphMetric(metric)
	var flags uint16
	if img.Colored {
		flags |= uint16(scene.FlagColorEmoji)
	} else if img.Subpixel {
		flags |= uint16(scene.FlagSubpixel)
	}
	yPx := (lineBaseY + line.GlyphY(g)) * rasterScale
	basePx := yPx
	if textbridge.BaselineLocked != nil {
		basePx = textbridge.BaselineLocked(v.textSys, yPx)
	}
	localX := (ix + img.Left) / rasterScale
	localY := (basePx + img.Top) / rasterScale
	return append(buf, scene.GlyphPosInput{X: localX, Y: localY, MetricIdx: mIdx, Flags: flags, LineIdx: lineSeq})
}

func (v *Root) appendLineGlyphsLocked(buf []scene.GlyphPosInput, line *text.Line, lineBaseY, rasterScale float32, shade uint8, vectorMode, subpixel bool, lineSeq uint32) []scene.GlyphPosInput {
	for gi := range line.Glyphs {
		g := line.Glyphs[gi]
		if g.Object || g.Font == nil {
			continue
		}
		if vectorMode {
			if segs := v.cachedGlyphPath(g.Font, g.ID); len(segs) > 0 {
				v.appendGlyphOutlineCmds(segs, g.X, lineBaseY+line.GlyphY(g))
				continue
			}
		}
		buf = v.appendGlyphLocked(buf, line, g, lineBaseY, rasterScale, shade, subpixel, lineSeq)
	}
	return buf
}

type glyphRunSession struct {
	v                   *Root
	buf                 []scene.GlyphPosInput
	ox, oy, rasterScale float32
	col                 [4]float32
	shade               uint8
	vectorMode          bool
	subpixel            bool
}

func (v *Root) beginGlyphRun(fontSize, ox, oy float32, col [4]float32, inDynScale bool) glyphRunSession {
	_, rasterScale, vectorMode := v.resolveGlyphRenderMode(fontSize, inDynScale)
	subpixel := v.canUseSubpixelText(vectorMode)
	v.glyphCurveCmds = v.glyphCurveCmds[:0]
	textbridge.Lock(v.textSys)
	return glyphRunSession{v: v, buf: v.glyphInputScratch[:0], ox: ox, oy: oy, rasterScale: rasterScale, col: col, shade: textShadeForColor(col), vectorMode: vectorMode, subpixel: subpixel}
}

func (g *glyphRunSession) addLine(line *text.Line, lineBaseY float32, lineSeq uint32) {
	g.buf = g.v.appendLineGlyphsLocked(g.buf, line, lineBaseY, g.rasterScale, g.shade, g.vectorMode, g.subpixel, lineSeq)
}

func (g *glyphRunSession) finish() {
	textbridge.Unlock(g.v.textSys)
	g.v.glyphInputScratch = g.buf
	if len(g.buf) > 0 {
		g.v.enc.EmitGlyphRun(g.buf, g.ox, g.oy, g.col, 0, scene.BucketUnified)
	}
	g.v.flushGlyphCurveCmdsAt(g.ox, g.oy, g.col)
}

func docBandHash(dl *text.DocLayout, pStart, pEnd int) uint64 {
	h := uint64(14695981039346656037)
	for p := pStart; p < pEnd; p++ {
		h = (h ^ dl.ParagraphGen(p)) * 1099511628211
		h = (h ^ uint64(math.Float32bits(dl.ParagraphY(p)))) * 1099511628211
		h = (h ^ uint64(math.Float32bits(dl.ParagraphHeight(p)))) * 1099511628211
	}
	return h
}

type docEmitLine struct {
	paraY float32
	line  *text.Line
}

func (v *Root) emitDocLines(lines []docEmitLine, fontSize, ox, oy float32, col [4]float32, inDynScale bool) {
	if len(lines) > 0 {
		run := v.beginGlyphRun(fontSize, ox, oy, col, inDynScale)
		for li, it := range lines {
			run.addLine(it.line, it.paraY, uint32(li))
		}
		run.finish()
		clear(lines)
	}
	v.docInlineScratch = lines[:0]
}

func (v *Root) encodeDocBandLocked(dl *text.DocLayout, pStart, pEnd int, ox, oy float32, col [4]float32, inDynScale bool) {
	for p := pStart; p < pEnd; p++ {
		dl.ParagraphLines(p)
	}
	lines := v.docInlineScratch[:0]
	for p := pStart; p < pEnd; p++ {
		paraY, pl := dl.ParagraphY(p), dl.ParagraphLines(p)
		for li := range pl {
			lines = append(lines, docEmitLine{paraY, &pl[li]})
		}
	}
	v.emitDocLines(lines, dl.Params().Style.Size, ox, oy, col, inDynScale)
}

func (v *Root) emitRichTextLayout(tx *textNodeState, ox, oy float32, defaultCol [4]float32, hasClip bool, clip geom.RectF, inDynScale bool) (firstItem, endItem uint32, skipped bool) {
	layout := tx.layout
	if layout == nil || v.textSys == nil || len(layout.Lines) == 0 {
		return 0, 0, false
	}
	// Pass 1: emit span backgrounds before glyphs/highlights so foreground color binds only affect glyphs/decorations.
	spanRanges := make([][2]int, len(tx.spans))
	off := 0
	for i := range tx.spans {
		nR := utf8.RuneCountInString(tx.spans[i].Text)
		spanRanges[i] = [2]int{off, off + nR}
		off += nR
		if tx.spans[i].Bg.a > 0 && nR > 0 {
			bgCol := tx.spans[i].Bg.Premul()
			rects := layout.AppendSelection(v.selRectScratch[:0], spanRanges[i][0], spanRanges[i][1], false)
			v.selRectScratch = rects
			for _, sr := range rects {
				v.enc.FillRect(geom.RectF{X: float64(ox + sr.X), Y: float64(oy + sr.Y), W: float64(sr.W), H: float64(sr.H)}, [4]float32{}, bgCol, 0, scene.KindRect, scene.BucketUnified)
			}
		}
	}

	firstItem = uint32(v.enc.ItemCount())
	v.textDefaultFgSlots = v.textDefaultFgSlots[:0]
	surfScale, rasterScale, vectorMode := v.resolveGlyphRenderMode(layout.Params.Style.Size, inDynScale)
	subpixel := v.canUseSubpixelText(vectorMode)

	spanForCluster := func(cl int) int {
		for i, r := range spanRanges {
			if cl >= r[0] && cl < r[1] {
				return i
			}
		}
		return -1
	}
	spanColor := func(si int) ([4]float32, bool) {
		if si >= 0 && !tx.spans[si].Color.IsZero() {
			return tx.spans[si].Color.Premul(), false
		}
		return defaultCol, true
	}

	l0, l1 := 0, len(layout.Lines)
	if hasClip {
		topCut, botCut := float32(clip.Y)-oy, float32(clip.Y+clip.H)-oy
		for l0 < l1 && layout.Lines[l0].Y+layout.Lines[l0].Height+4 < topCut {
			l0++
		}
		for l1 > l0 && layout.Lines[l1-1].Y-4 > botCut {
			l1--
		}
		if l0 > 0 || l1 < len(layout.Lines) {
			skipped = true
		}
	}

	if l0 < l1 {
		buf := v.glyphInputScratch[:0]
		v.glyphCurveCmds = v.glyphCurveCmds[:0]
		hasRun := false
		var runCol [4]float32
		var runShade uint8
		var runIsDefault bool
		flushRichRun := func() {
			before := uint32(v.enc.ItemCount())
			if len(buf) > 0 {
				v.enc.EmitGlyphRun(buf, ox, oy, runCol, 0, scene.BucketUnified)
				buf = buf[:0]
			}
			v.flushGlyphCurveCmdsAt(ox, oy, runCol)
			if runIsDefault {
				after := uint32(v.enc.ItemCount())
				for s := before; s < after; s++ {
					v.textDefaultFgSlots = append(v.textDefaultFgSlots, s)
				}
			}
		}
		textbridge.Lock(v.textSys)
		for li := l0; li < l1; li++ {
			line := &layout.Lines[li]
			for gi := range line.Glyphs {
				g := line.Glyphs[gi]
				if g.Object || g.Font == nil {
					continue
				}
				sc, isDef := spanColor(spanForCluster(line.GlyphCluster(g)))
				if !hasRun {
					runCol, runShade, runIsDefault, hasRun = sc, textShadeForColor(sc), isDef, true
				} else if sc != runCol || isDef != runIsDefault {
					if len(buf) > 0 || len(v.glyphCurveCmds) > 0 {
						textbridge.Unlock(v.textSys)
						flushRichRun()
						textbridge.Lock(v.textSys)
					}
					runCol, runShade, runIsDefault = sc, textShadeForColor(sc), isDef
				}
				if vectorMode {
					if segs := v.cachedGlyphPath(g.Font, g.ID); len(segs) > 0 {
						v.appendGlyphOutlineCmds(segs, g.X, line.GlyphY(g))
						continue
					}
				}
				buf = v.appendGlyphLocked(buf, line, g, 0, rasterScale, runShade, subpixel, uint32(li))
			}
		}
		textbridge.Unlock(v.textSys)
		if len(buf) > 0 || len(v.glyphCurveCmds) > 0 {
			flushRichRun()
		}
		v.glyphInputScratch = buf

		// Pass 3: emit underline / strikethrough strokes per contiguous visual glyph run per span per line.
		for si, sp := range tx.spans {
			if (!sp.Underline && !sp.Strikethrough) || spanRanges[si][1] <= spanRanges[si][0] {
				continue
			}
			sc, isDef := spanColor(si)
			sStart, sEnd := spanRanges[si][0], spanRanges[si][1]
			for li := l0; li < l1; li++ {
				line := &layout.Lines[li]
				gi := 0
				for gi < len(line.Glyphs) {
					cl := line.GlyphCluster(line.Glyphs[gi])
					if cl < sStart || cl >= sEnd {
						gi++
						continue
					}
					runStart := gi
					for gi < len(line.Glyphs) {
						c2 := line.GlyphCluster(line.Glyphs[gi])
						if c2 < sStart || c2 >= sEnd {
							break
						}
						gi++
					}
					runEnd := gi
					beforeDec := uint32(v.enc.ItemCount())
					if sp.Underline {
						for _, st := range v.textSys.Decorate(layout, li, runStart, runEnd, ox, oy, surfScale, text.Underline, text.LineStyle{}) {
							v.enc.FillRect(geom.RectF{X: float64(st.X0 / surfScale), Y: float64(st.Top / surfScale), W: float64((st.X1 - st.X0) / surfScale), H: float64(max(st.Bottom-st.Top, 1) / surfScale)}, [4]float32{}, sc, 0, scene.KindRect, scene.BucketUnified)
						}
					}
					if sp.Strikethrough {
						for _, st := range v.textSys.Decorate(layout, li, runStart, runEnd, ox, oy, surfScale, text.Strikethrough, text.LineStyle{}) {
							v.enc.FillRect(geom.RectF{X: float64(st.X0 / surfScale), Y: float64(st.Top / surfScale), W: float64((st.X1 - st.X0) / surfScale), H: float64(max(st.Bottom-st.Top, 1) / surfScale)}, [4]float32{}, sc, 0, scene.KindRect, scene.BucketUnified)
						}
					}
					if isDef {
						afterDec := uint32(v.enc.ItemCount())
						for s := beforeDec; s < afterDec; s++ {
							v.textDefaultFgSlots = append(v.textDefaultFgSlots, s)
						}
					}
				}
			}
		}
	}
	return firstItem, uint32(v.enc.ItemCount()), skipped
}

func (v *Root) emitDocTextInline(dl *text.DocLayout, y0, y1, ox, oy float32, col [4]float32, inDynScale bool) {
	lines := v.docInlineScratch[:0]
	dl.ForEachVisibleLine(y0, y1, func(_ int, _ int, paraY float32, line *text.Line) bool {
		lines = append(lines, docEmitLine{paraY, line})
		return true
	})
	v.emitDocLines(lines, dl.Params().Style.Size, ox, oy, col, inDynScale)
}

func (v *Root) emitDocTextLayout(id NodeID, ws *emitWalkState, tx *textNodeState, dl *text.DocLayout, vis *visualFacet, in *interactNodeState, noHit bool, ox, oy, width float32, col [4]float32, hasClip bool, clip geom.RectF) (firstItem, endItem uint32, skipped bool) {
	if dl == nil || v.textSys == nil {
		return 0, 0, false
	}
	totalH := dl.TotalHeight()
	y0, y1 := float32(0), totalH
	if hasClip {
		y0 = max(float32(clip.Y)-oy-4, 0)
		y1 = min(float32(clip.Y+clip.H)-oy+4, totalH)
		if y0 > 0 || y1 < totalH {
			skipped = true
		}
		if y1 <= y0 {
			return 0, 0, skipped
		}
	}
	dl.EnsureWindow(y0, y1)
	scale := max(ws.scale, 1)
	inDynScale := ws.dynamicScaleDepth > 0
	var curXF scene.TransformGPU
	hasXF := false
	surfScale := scale
	if v.enc != nil {
		if s := v.enc.Scale(); s > 0 {
			surfScale = s
		}
		if curXFIdx := v.enc.CurrentTransform(); curXFIdx != 0 {
			if xf, ok := v.enc.TransformAt(curXFIdx); ok {
				curXF = xf
				hasXF = true
			}
		}
	}

	if !v.canUseDocBands(id, tx, vis, in, v.enc.CurrentSpan() != 0, ws.accessOn, noHit, surfScale, hasXF, curXF, inDynScale) {
		v.retireDocBands(tx, ws)
		if tx != nil && tx.hasSel && tx.selEnd > tx.selStart {
			sc := tx.selColor
			if sc.IsZero() {
				sc = defaultSelectionColor
			}
			selCol := sc.Premul()
			rects := dl.AppendSelection(v.selRectScratch[:0], tx.selStart, tx.selEnd, y0, y1)
			v.selRectScratch = rects
			for _, sr := range rects {
				v.enc.FillRect(geom.RectF{X: float64(ox + sr.X), Y: float64(oy + sr.Y), W: float64(sr.W), H: float64(sr.H)}, [4]float32{}, selCol, 0, scene.KindRect, scene.BucketUnified)
			}
		}
		itemStart := uint32(v.enc.ItemCount())
		v.emitDocTextInline(dl, y0, y1, ox, oy, col, inDynScale)
		return itemStart, uint32(v.enc.ItemCount()), skipped
	}

	totalP := dl.ParagraphCount()
	pFirst := dl.ParagraphAtY(y0)
	pLast := pFirst
	for pLast < totalP && dl.ParagraphY(pLast) <= y1 {
		pLast++
	}
	if pLast <= pFirst {
		return 0, 0, skipped
	}
	firstBand := pFirst / docBandSize
	lastBand := (pLast - 1) / docBandSize
	numBands := (totalP + docBandSize - 1) / docBandSize

	v.childScopeCounter++
	if len(tx.docBands) > numBands {
		for i := numBands; i < len(tx.docBands); i++ {
			if sid := tx.docBands[i].segID; sid != 0 {
				ws.txn.Deletes = append(ws.txn.Deletes, sid)
			}
		}
		tx.docBands = tx.docBands[:numBands]
		ws.txn.FullDamage = true
	} else if len(tx.docBands) < numBands {
		for len(tx.docBands) < numBands {
			tx.docBands = append(tx.docBands, docBandCache{})
		}
	}

	// Evict cached segments outside bounded overscan window so SceneStore.byID stays O(viewport).
	keepFirst := max(0, firstBand-2)
	keepLast := min(numBands-1, lastBand+2)
	for b := 0; b < len(tx.docBands); b++ {
		if b >= keepFirst && b <= keepLast {
			continue
		}
		if bc := &tx.docBands[b]; bc.segID != 0 {
			ws.txn.Deletes = append(ws.txn.Deletes, bc.segID)
			bc.segID = 0
			bc.valid = false
			bc.bandHash = 0
		}
	}

	scCtx := v.captureSegEmitCtx(scale, hasClip, clip, ws.dynamicXFDepth > 0, inDynScale, ws.inPassThrough)
	ctxSame := tx.seg.ctx.scale == scCtx.scale && tx.seg.ctx.parentXF == scCtx.parentXF &&
		tx.seg.ctx.hasParClip == scCtx.hasParClip && (!scCtx.hasParClip || tx.seg.ctx.parClip == scCtx.parClip) &&
		tx.seg.ctx.inDynamicXF == scCtx.inDynamicXF && tx.seg.ctx.inDynamicScale == scCtx.inDynamicScale
	tx.seg.ctx = scCtx
	tx.segCol, tx.seg.absX, tx.seg.absY, tx.seg.devOn = col, ox, oy, ws.devOn
	tx.docScrollID = ws.curScrollID
	tx.docBaseClip = ws.curScrollBaseClip
	tx.docActiveFirst = firstBand
	tx.docActiveLast = lastBand

	v.flushChrome(ws, false)
	tx.seg.orderIdx = uint32(len(ws.txn.Order))
	for b := firstBand; b <= lastBand; b++ {
		pStart, pEnd := b*docBandSize, min((b+1)*docBandSize, totalP)
		hash := docBandHash(dl, pStart, pEnd)
		bc := &tx.docBands[b]
		if bc.valid && bc.segID != 0 && bc.startPara == pStart && bc.endPara == pEnd &&
			bc.bandHash == hash && bc.ox == ox && bc.oy == oy && bc.scale == scale &&
			bc.col == col && bc.repackEpoch == ws.repackEpoch && bc.devOn == ws.devOn && ctxSame {
			bc.baseXF, bc.baseClip = scCtx.xfIdx, scCtx.clipIdx
			ws.txn.Order = append(ws.txn.Order, rt.OrderEntry{ID: bc.segID, BaseXF: scCtx.xfIdx, BaseClip: scCtx.clipIdx})
			continue
		}
		if bc.segID == 0 {
			bc.segID = v.allocSegID()
		}
		if !v.emitDocBandSegment(ws.txn, id, dl, bc, pStart, pEnd, hash, ox, oy, width, scale, col, ws.repackEpoch, inDynScale, !ws.txn.FullDamage, ws.devOn) {
			if bc.segID != 0 {
				ws.txn.Deletes = append(ws.txn.Deletes, bc.segID)
				bc.segID = 0
			}
			bc.valid = false
			bc.bandHash = 0
			v.flushChrome(ws, false)
			continue
		}
		bc.baseXF, bc.baseClip = scCtx.xfIdx, scCtx.clipIdx
		ws.txn.Order = append(ws.txn.Order, rt.OrderEntry{ID: bc.segID, BaseXF: scCtx.xfIdx, BaseClip: scCtx.clipIdx})
	}
	v.enc.ResetOpenSegmentBase()
	return 0, 0, skipped
}

func (v *Root) emitShapedTextLayout(layout *text.Layout, ox, oy float32, col [4]float32, hasClip bool, clip geom.RectF, inDynScale bool) (skipped bool) {
	if layout == nil || v.textSys == nil || len(layout.Lines) == 0 {
		return false
	}
	l0, l1 := 0, len(layout.Lines)
	if hasClip {
		topCut, botCut := float32(clip.Y)-oy, float32(clip.Y+clip.H)-oy
		for l0 < l1 && layout.Lines[l0].Y+layout.Lines[l0].Height+4 < topCut {
			l0++
		}
		for l1 > l0 && layout.Lines[l1-1].Y-4 > botCut {
			l1--
		}
		if l0 > 0 || l1 < len(layout.Lines) {
			skipped = true
		}
		if l0 >= l1 {
			return skipped
		}
	}
	run := v.beginGlyphRun(layout.Params.Style.Size, ox, oy, col, inDynScale)
	for li := l0; li < l1; li++ {
		run.addLine(&layout.Lines[li], 0, uint32(li))
	}
	run.finish()
	return skipped
}
