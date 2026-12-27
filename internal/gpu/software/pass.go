package software

import (
	"image"
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func (r *Renderer) executePlan(sc *scene.GPUScene, plan *gpu.RDGPlan, res gpu.Resources, scale float32, stats *gpu.FrameStats) {
	if cap(r.targets) < len(plan.Targets) {
		old := r.targets[:cap(r.targets)]
		r.targets = make([]renderTarget, len(plan.Targets))
		copy(r.targets, old)
	}
	r.targets = r.targets[:len(plan.Targets)]
	for i := range r.targets {
		r.targets[i].active = false
	}
	if cap(r.cacheTargetHit) < len(plan.Targets) {
		r.cacheTargetHit = make([]bool, len(plan.Targets))
	} else {
		r.cacheTargetHit = r.cacheTargetHit[:len(plan.Targets)]
		clear(r.cacheTargetHit)
	}
	for i := range plan.Targets {
		td := &plan.Targets[i]
		if td.CacheKey == 0 || td.Width == 0 || td.Height == 0 {
			continue
		}
		if entry := r.cacheRTs[td.CacheKey]; entry != nil && entry.rt.active &&
			entry.gen == td.CacheGen && entry.scale == scale &&
			gpu.CacheDimsMatch(entry.logicalW, entry.logicalH, int(td.Width), int(td.Height), td.CacheFlags&scene.LayerCacheScaled != 0) {
			entry.lastUsed = r.frameSeq
			r.cacheTargetHit[i] = true
			stats.CachedLayerHits++
		} else {
			stats.CachedLayerMisses++
		}
	}
	r.layerStack, r.roiTargets = r.layerStack[:0], r.roiTargets[:0]

	items := sc.Items
	for i := range plan.Passes {
		pass := plan.Passes[i]
		if r.dirtyEmpty {
			if pass.Kind == gpu.RDGPassExport && pass.LayerOpIdx >= 0 && int(pass.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[pass.LayerOpIdx].ExportOnly {
				r.execExport(sc, items, plan, pass, res, scale, stats)
			}
			continue
		}
		if pass.DstTargetIdx >= 0 && gpu.IsDescendantOfHitCache(plan.Targets, r.cacheTargetHit, pass.DstTargetIdx) {
			continue
		}
		switch pass.Kind {
		case gpu.RDGPassLayerPush:
			r.resolvePassTarget(sc, plan, pass, scale)
		case gpu.RDGPassMainRender:
			if tgt := r.resolvePassTarget(sc, plan, pass, scale); tgt != nil && tgt.width > 0 && tgt.height > 0 {
				r.execMainRender(sc, items, pass, tgt, res, scale, stats)
			}
		case gpu.RDGPassLayerPop, gpu.RDGPassScratchGroup:
			r.execLayerPop(sc, plan, pass, scale)
		case gpu.RDGPassComputeROIBlur:
			r.execComputeROIBlur(sc, plan, pass, scale)
			stats.BlurPasses++
		case gpu.RDGPassExport:
			r.execExport(sc, items, plan, pass, res, scale, stats)
		}
	}
	for i := range r.targets {
		if r.targets[i].active {
			r.targets[i].lastUsed = r.frameSeq
		}
	}
	r.pruneIdleCacheRTs()
}

func (r *Renderer) pruneIdleCacheRTs() {
	if len(r.cacheRTs) == 0 {
		return
	}
	const maxIdleFrames = 120
	const maxEntries = 64
	if r.frameSeq&31 == 0 {
		for k, e := range r.cacheRTs {
			if r.frameSeq > e.lastUsed && r.frameSeq-e.lastUsed >= maxIdleFrames {
				delete(r.cacheRTs, k)
			}
		}
	}
	for len(r.cacheRTs) > maxEntries {
		var oldestKey uint64
		var oldestSeq uint64 = ^uint64(0)
		for k, e := range r.cacheRTs {
			if e.lastUsed < oldestSeq {
				oldestSeq, oldestKey = e.lastUsed, k
			}
		}
		delete(r.cacheRTs, oldestKey)
	}
}

func (r *Renderer) cachedTargetAt(plan *gpu.RDGPlan, tgtIdx int32) *renderTarget {
	if tgtIdx < 0 || int(tgtIdx) >= len(plan.Targets) {
		return nil
	}
	key := plan.Targets[tgtIdx].CacheKey
	if key == 0 {
		return nil
	}
	if entry := r.cacheRTs[key]; entry != nil && entry.rt.active && entry.lastUsed == r.frameSeq {
		return &entry.rt
	}
	return nil
}

func (r *Renderer) activeTarget() *renderTarget {
	for i := len(r.layerStack) - 1; i >= 0; i-- {
		if idx := int(r.layerStack[i]); idx >= 0 && idx < len(r.targets) && r.targets[idx].active {
			return &r.targets[idx]
		}
	}
	return &r.mainTarget
}

func (r *Renderer) passROI(sc *scene.GPUScene, plan *gpu.RDGPlan, pass gpu.RDGPass) geom.RectF {
	if pass.CopyROI.W > 0 && pass.CopyROI.H > 0 {
		return pass.CopyROI
	}
	if pass.LayerOpIdx >= 0 && int(pass.LayerOpIdx) < len(sc.LayerOps) {
		b, vp := sc.LayerOps[pass.LayerOpIdx].Bounds, r.mainTarget.roi
		if x0, y0, x1, y1 := max(b.X, vp.X), max(b.Y, vp.Y), min(b.X+b.W, vp.X+vp.W), min(b.Y+b.H, vp.Y+vp.H); x1 > x0 && y1 > y0 {
			return geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
		}
	}
	if pass.TargetIdx >= 0 && int(pass.TargetIdx) < len(plan.Targets) {
		return plan.Targets[pass.TargetIdx].TempSlotRect
	}
	return geom.RectF{}
}

func (r *Renderer) ensureTargetByIdx(plan *gpu.RDGPlan, tgtIdx int32, roi geom.RectF, scale float32) *renderTarget {
	if tgtIdx < 0 || int(tgtIdx) >= len(r.targets) || int(tgtIdx) >= len(plan.Targets) {
		return nil
	}
	desc := plan.Targets[tgtIdx]
	if roi.W <= 0 || roi.H <= 0 {
		if desc.ROI.W > 0 && desc.ROI.H > 0 {
			roi = desc.ROI
		} else {
			roi = desc.TempSlotRect
		}
	}
	if desc.CacheKey != 0 {
		if desc.Width == 0 || desc.Height == 0 {
			return nil
		}
		if r.cacheRTs == nil {
			r.cacheRTs = make(map[uint64]*cachedLayerRT, 8)
		}
		entry := r.cacheRTs[desc.CacheKey]
		if entry == nil {
			entry = &cachedLayerRT{}
			r.cacheRTs[desc.CacheKey] = entry
		}
		ox, oy := resolveROIPixelOrigin(roi, scale)
		if entry.lastUsed != r.frameSeq || !entry.rt.active {
			subX := float32(roi.X*float64(scale) - float64(ox))
			subY := float32(roi.Y*float64(scale) - float64(oy))
			allocW := int(desc.Width)
			if subX > 1e-4 {
				allocW++
			}
			allocH := int(desc.Height)
			if subY > 1e-4 {
				allocH++
			}
			entry.rt.ensure(allocW, allocH, ox, oy, roi, true)
			entry.rt.clear([4]float32{}, true)
			entry.logicalW, entry.logicalH = int(desc.Width), int(desc.Height)
			entry.subOffX, entry.subOffY = subX, subY
			entry.gen = desc.CacheGen
			entry.scale = scale
			entry.lastUsed = r.frameSeq
		}
		return &entry.rt
	}
	rt := &r.targets[tgtIdx]
	if !rt.active {
		ox, oy := resolveROIPixelOrigin(roi, scale)
		rt.ensure(int(desc.Width), int(desc.Height), ox, oy, roi, true)
		rt.clear([4]float32{}, true)
	}
	return rt
}

func (r *Renderer) resolvePassTarget(sc *scene.GPUScene, plan *gpu.RDGPlan, pass gpu.RDGPass, scale float32) *renderTarget {
	if pass.TargetIdx < 0 {
		return &r.mainTarget
	}
	rt := r.ensureTargetByIdx(plan, pass.TargetIdx, r.passROI(sc, plan, pass), scale)
	if rt != nil && (len(r.layerStack) == 0 || r.layerStack[len(r.layerStack)-1] != pass.TargetIdx) {
		r.layerStack = append(r.layerStack, pass.TargetIdx)
	}
	return rt
}

func (r *Renderer) execMainRender(sc *scene.GPUScene, items []scene.Item, pass gpu.RDGPass, tgt *renderTarget, res gpu.Resources, scale float32, stats *gpu.FrameStats) {
	total := uint32(len(items))
	if total == 0 {
		return
	}
	if len(sc.Spans) == 0 {
		if pass.SpanStart == 0 {
			r.execSpanPassA(sc, items, tgt, 0, total, total, scale)
			r.execSpanPassB(sc, items, tgt, res, 0, total, total, scale, stats)
		}
		return
	}
	endSpan := min(pass.SpanStart+pass.SpanCount, uint32(len(sc.Spans)))
	for sIdx := int(endSpan) - 1; sIdx >= int(pass.SpanStart); sIdx-- {
		sp := sc.Spans[sIdx]
		if !sp.DepthBiasPassA {
			continue
		}
		first := min(sp.FirstItem, total)
		if count := min(sp.ItemCount, total-first); count > 0 {
			r.execSpanPassA(sc, items, tgt, first, count, total, scale)
		}
	}
	for sIdx := pass.SpanStart; sIdx < endSpan; sIdx++ {
		sp := sc.Spans[sIdx]
		first := min(sp.FirstItem, total)
		if count := min(sp.ItemCount, total-first); count > 0 {
			r.execSpanPassB(sc, items, tgt, res, first, count, total, scale, stats)
		}
	}
}

func isCulledBounds(cb scene.CullBounds) bool {
	// Zero-rect CullBounds may be left unset by hand-built tests that only fill SpanID/PSOBucket.
	if cb.LX0 == 0 && cb.LY0 == 0 && cb.LX1 == 0 && cb.LY1 == 0 {
		return false
	}
	return cb.LX1 <= cb.LX0 || cb.LY1 <= cb.LY0
}

func (r *Renderer) execSpanPassA(sc *scene.GPUScene, items []scene.Item, tgt *renderTarget, first, count, total uint32, scale float32) {
	tRect, invScale, invScaleClamped := tgt.rect(), 1.0/scale, 1.5/max(scale, 1e-4)
	// Pass A: Early-Z opaque color+depth inset pre-pass with 0.25-step forward bias.
	for i := int(first+count) - 1; i >= int(first); i-- {
		seq := uint32(i)
		if int(seq) < len(sc.Bounds) && isCulledBounds(sc.Bounds[seq]) {
			continue
		}
		it := items[seq]
		kind, paramID, _ := scene.UnpackItemKind(it.Kind)
		xfIdx, flags := scene.UnpackXFFlags(it.XFFlags)
		if kind != scene.KindRect || flags&scene.FlagOpaqueRect == 0 || it.Param[0] != 0 {
			continue
		}
		xf, ok := resolveTransform(sc.Transforms, xfIdx)
		if !ok {
			continue
		}
		var clipRect image.Rectangle
		hasAxisClip := false
		if it.ClipIdx != scene.ClipNone {
			if int(it.ClipIdx) >= len(sc.Clips) || xf.IsAxisAligned == 0 || xf.IsPersp != 0 || sc.Clips[it.ClipIdx].ParentIdx >= 0 || sc.Clips[it.ClipIdx].Flags&uint32(scene.ClipFlagAxisRect) == 0 {
				continue
			}
			cn := sc.Clips[it.ClipIdx]
			// SW-04 / MT-12: shrink fractional axis-rect clips strictly inward so Pass A
			// never writes 100%-opaque color/depth into partially-covered edge pixels.
			// Guard min >= max before image.Rect so sub-1px clips never invert.
			minX := int(math.Ceil(float64(cn.Rect[0]*scale) - 1e-4))
			minY := int(math.Ceil(float64(cn.Rect[1]*scale) - 1e-4))
			maxX := int(math.Floor(float64((cn.Rect[0]+cn.Rect[2])*scale) + 1e-4))
			maxY := int(math.Floor(float64((cn.Rect[1]+cn.Rect[3])*scale) + 1e-4))
			if minX >= maxX || minY >= maxY {
				continue
			}
			hasAxisClip = true
			clipRect = image.Rect(minX, minY, maxX, maxY)
		}
		inset := float32(math.Ceil(float64(itemMaxRadius(it, flags)))) + invScaleClamped*xf.InvScaleMax
		ix0, iy0, ix1, iy1 := it.Geom[0]+inset, it.Geom[1]+inset, it.Geom[0]+it.Geom[2]-inset, it.Geom[1]+it.Geom[3]-inset
		if ix1 <= ix0 || iy1 <= iy0 {
			continue
		}
		fill := resolveItemColor(it, flags, paramID, sc.Params)
		if flags&scene.FlagParamColor != 0 && fill[3] < 0.999 {
			continue
		}
		cr, cg, cb, ca := toUint8(fill[0]), toUint8(fill[1]), toUint8(fill[2]), toUint8(fill[3])
		bounds := projectLocalToPixelRect(xf, geom.RectF{X: float64(ix0), Y: float64(iy0), W: float64(ix1 - ix0), H: float64(iy1 - iy0)}, scale, tRect)
		if hasAxisClip {
			bounds = bounds.Intersect(clipRect)
		}
		zA := scene.PassADepth(seq, total)
		r.forEachClippedRect(tgt, bounds, func(sub image.Rectangle) {
			for py := sub.Min.Y; py < sub.Max.Y; py++ {
				wy, row := (float32(py)+0.5)*invScale, tgt.rowAt(py)
				for px := sub.Min.X; px < sub.Max.X; px++ {
					if lx, ly, okU := unprojectDIP(xf, (float32(px)+0.5)*invScale, wy); okU && lx >= ix0 && lx <= ix1 && ly >= iy0 && ly <= iy1 {
						if idx := tgt.depthIndex(px, py); zA < tgt.depth[idx] {
							tgt.depth[idx] = zA
							off := (px - tgt.originX) * 4
							row[off], row[off+1], row[off+2], row[off+3] = cr, cg, cb, ca
						}
					}
				}
			}
		})
	}
}

func (r *Renderer) execSpanPassB(sc *scene.GPUScene, items []scene.Item, tgt *renderTarget, res gpu.Resources, first, count, total uint32, scale float32, stats *gpu.FrameStats) {
	// Pass B: painter's-order fragment evaluation testing z_B < depthBuf.
	for seq := first; seq < first+count; seq++ {
		if int(seq) < len(sc.Bounds) && isCulledBounds(sc.Bounds[seq]) {
			continue
		}
		it := items[seq]
		kind, paramID, aux := scene.UnpackItemKind(it.Kind)
		xfIdx, flags := scene.UnpackXFFlags(it.XFFlags)
		xf, ok := resolveTransform(sc.Transforms, xfIdx)
		if !ok {
			continue
		}
		zB := scene.PassBDepth(seq, total)
		stats.Draws++
		if kind != scene.KindGlyphRun {
			stats.Instances++
		}
		switch kind {
		case scene.KindRect:
			r.drawRect(sc, tgt, it, xf, flags, paramID, zB, scale)
		case scene.KindGradient:
			r.drawGradient(sc, tgt, it, xf, flags, paramID, zB, scale)
		case scene.KindShadow:
			r.drawShadow(sc, tgt, it, xf, flags, paramID, zB, scale)
		case scene.KindGlyph:
			r.drawGlyph(sc, tgt, it, xf, flags, paramID, aux, zB, res, scale)
		case scene.KindGlyphRun:
			r.drawGlyphRun(sc, tgt, it, xf, flags, paramID, zB, res, scale, stats)
		case scene.KindBezier:
			r.drawBezier(sc, tgt, it, xf, flags, paramID, zB, scale)
		case scene.KindCurve:
			r.drawCurve(sc, tgt, it, xf, flags, paramID, zB, scale)
		case scene.KindImage:
			r.drawImage(sc, tgt, it, xf, flags, paramID, aux, zB, res, scale)
		case scene.KindBackdrop:
			r.drawBackdrop(sc, tgt, it, xf, flags, paramID, aux, zB, scale)
		case scene.KindCustom:
			stats.CustomDraws++
			r.drawCustom(sc, tgt, seq, it, xf, flags, paramID, aux, zB, res, scale)
		}
	}
}

func (r *Renderer) execLayerPop(sc *scene.GPUScene, plan *gpu.RDGPlan, pass gpu.RDGPass, scale float32) {
	for i := len(r.layerStack) - 1; i >= 0; i-- {
		if r.layerStack[i] == pass.TargetIdx {
			r.layerStack = append(r.layerStack[:i], r.layerStack[i+1:]...)
			break
		}
	}
	if pass.TargetIdx < 0 || int(pass.TargetIdx) >= len(r.targets) {
		return
	}
	op := scene.LayerOp{Opacity: 1}
	if pass.LayerOpIdx >= 0 && int(pass.LayerOpIdx) < len(sc.LayerOps) {
		op = sc.LayerOps[pass.LayerOpIdx]
		if op.Kind == scene.LayerOpMaskBegin {
			return
		}
	}
	isCached := int(pass.TargetIdx) < len(plan.Targets) && plan.Targets[pass.TargetIdx].CacheKey != 0
	var cachedEntry *cachedLayerRT
	src := &r.targets[pass.TargetIdx]
	if isCached {
		cachedEntry = r.cacheRTs[plan.Targets[pass.TargetIdx].CacheKey]
		if cachedEntry != nil && cachedEntry.rt.active && cachedEntry.lastUsed == r.frameSeq {
			src = &cachedEntry.rt
		} else {
			src = nil
		}
	}
	dst := &r.mainTarget
	if pass.DstTargetIdx >= 0 && int(pass.DstTargetIdx) < len(r.targets) {
		if ct := r.cachedTargetAt(plan, pass.DstTargetIdx); ct != nil {
			dst = ct
		} else if r.targets[pass.DstTargetIdx].active {
			dst = &r.targets[pass.DstTargetIdx]
		} else if dt := r.ensureTargetByIdx(plan, pass.DstTargetIdx, geom.RectF{}, scale); dt != nil {
			dst = dt
		}
	}
	dstRectF := geom.RectF{X: pass.CopyROI.X * float64(scale), Y: pass.CopyROI.Y * float64(scale), W: pass.CopyROI.W * float64(scale), H: pass.CopyROI.H * float64(scale)}
	if src == nil || !src.active || src.width <= 0 || src.height <= 0 {
		// Preserve Porter-Duff empty-source semantics (SrcIn/DstIn/SrcOut clear dst to 0).
		if (pass.Blend == scene.BlendSrcIn || pass.Blend == scene.BlendDstIn || pass.Blend == scene.BlendSrcOut) && dstRectF.W > 0 && dstRectF.H > 0 {
			emptyArea := image.Rect(
				int(math.Floor(dstRectF.X)),
				int(math.Floor(dstRectF.Y)),
				int(math.Ceil(dstRectF.X+dstRectF.W)),
				int(math.Ceil(dstRectF.Y+dstRectF.H)),
			).Intersect(dst.rect())
			r.forEachClippedRect(dst, emptyArea, func(sub image.Rectangle) {
				x0, x1 := (sub.Min.X-dst.originX)*4, (sub.Max.X-dst.originX)*4
				for py := sub.Min.Y; py < sub.Max.Y; py++ {
					clear(dst.rowAt(py)[x0:x1])
				}
			})
		}
		return
	}
	var area image.Rectangle
	if isCached {
		if dstRectF.W <= 0 || dstRectF.H <= 0 {
			return
		}
		area = image.Rect(
			int(math.Floor(dstRectF.X)),
			int(math.Floor(dstRectF.Y)),
			int(math.Ceil(dstRectF.X+dstRectF.W)),
			int(math.Ceil(dstRectF.Y+dstRectF.H)),
		).Intersect(dst.rect())
	} else {
		area = src.rect().Intersect(dst.rect())
	}
	var maskTgt *renderTarget
	var mRect image.Rectangle
	if pass.Mask != scene.MaskNone && pass.SecondaryTargetIdx >= 0 && int(pass.SecondaryTargetIdx) < len(r.targets) && r.targets[pass.SecondaryTargetIdx].active {
		maskTgt = &r.targets[pass.SecondaryTargetIdx]
		mRect = maskTgt.rect()
	}
	alpha := clamp01(op.Opacity)
	srcSB := sampleBox{minX: 0, minY: 0, maxX: max(src.width-1, 0), maxY: max(src.height-1, 0)}
	srcLogW, srcLogH := float32(src.width), float32(src.height)
	srcSubX, srcSubY := float32(0), float32(0)
	if cachedEntry != nil && cachedEntry.logicalW > 0 && cachedEntry.logicalH > 0 {
		srcLogW, srcLogH = float32(cachedEntry.logicalW), float32(cachedEntry.logicalH)
		srcSubX, srcSubY = cachedEntry.subOffX, cachedEntry.subOffY
	}
	invDstW := srcLogW / max(float32(dstRectF.W), 1e-4)
	invDstH := srcLogH / max(float32(dstRectF.H), 1e-4)
	dstOX, dstOY := float32(dstRectF.X), float32(dstRectF.Y)
	r.forEachClippedRect(dst, area, func(sub image.Rectangle) {
		for py := sub.Min.Y; py < sub.Max.Y; py++ {
			dRow := dst.rowAt(py)
			var mRow []byte
			if maskTgt != nil && py >= mRect.Min.Y && py < mRect.Max.Y {
				mRow = maskTgt.rowAt(py)
			}
			var sy float32
			if isCached {
				sy = min(max(srcSubY+(float32(py)+0.5-dstOY)*invDstH, 0.5), max(float32(src.height)-0.5, 0.5))
			} else {
				sy = min(max(float32(py-src.originY)+0.5, 0.5), max(float32(src.height)-0.5, 0.5))
			}
			for px := sub.Min.X; px < sub.Max.X; px++ {
				var sr, sg, sb, sa float32
				if !isCached && pass.SampleNearest {
					so := (py-src.originY)*src.stride + (px-src.originX)*4
					sr, sg, sb, sa = float32(src.buf[so+0])*inv255*alpha, float32(src.buf[so+1])*inv255*alpha, float32(src.buf[so+2])*inv255*alpha, float32(src.buf[so+3])*inv255*alpha
				} else {
					var sx float32
					if isCached {
						sx = min(max(srcSubX+(float32(px)+0.5-dstOX)*invDstW, 0.5), max(float32(src.width)-0.5, 0.5))
					} else {
						sx = min(max(float32(px-src.originX)+0.5, 0.5), max(float32(src.width)-0.5, 0.5))
					}
					rC, gC, bC, aC := sampleRGBA8Box(src.buf, src.stride, srcSB, sx, sy)
					sr, sg, sb, sa = rC*alpha, gC*alpha, bC*alpha, aC*alpha
				}
				if pass.Mask != scene.MaskNone {
					mc := float32(0)
					if mRow != nil && px >= mRect.Min.X && px < mRect.Max.X {
						mo := (px - maskTgt.originX) * 4
						switch pass.Mask {
						case scene.MaskAlpha:
							mc = float32(mRow[mo+3]) * inv255
						case scene.MaskLuminance:
							mc = (0.2126*float32(mRow[mo+0]) + 0.7152*float32(mRow[mo+1]) + 0.0722*float32(mRow[mo+2])) * inv255
						case scene.MaskInvertedAlpha:
							mc = 1.0 - float32(mRow[mo+3])*inv255
						}
					} else if pass.Mask == scene.MaskInvertedAlpha {
						mc = 1.0
					}
					sr, sg, sb, sa = sr*mc, sg*mc, sb*mc, sa*mc
				}
				sr, sg, sb = applyColorFilterPremul(sr, sg, sb, sa, op.ColorFilter)
				if pass.Blend == scene.BlendNormal && sa <= 0 && sr <= 0 && sg <= 0 && sb <= 0 {
					continue
				}
				do := (px - dst.originX) * 4
				or, og, ob, oa := evalBlendMode(pass.Blend, sr, sg, sb, sa,
					float32(dRow[do+0])*inv255, float32(dRow[do+1])*inv255, float32(dRow[do+2])*inv255, float32(dRow[do+3])*inv255)
				dRow[do+0], dRow[do+1], dRow[do+2], dRow[do+3] = toUint8(or), toUint8(og), toUint8(ob), toUint8(oa)
			}
		}
	})
}

func (r *Renderer) execExport(sc *scene.GPUScene, items []scene.Item, plan *gpu.RDGPlan, pass gpu.RDGPass, res gpu.Resources, scale float32, stats *gpu.FrameStats) {
	if pass.TargetIdx < 0 || int(pass.TargetIdx) >= len(plan.Targets) {
		return
	}
	desc := plan.Targets[pass.TargetIdx]
	if desc.ExportID == 0 {
		return
	}
	expRT := r.exportRTs[desc.ExportID]
	if expRT == nil {
		expRT = &renderTarget{}
		r.exportRTs[desc.ExportID] = expRT
	}
	roi := r.passROI(sc, plan, pass)
	ox, oy := resolveROIPixelOrigin(roi, scale)
	exportOnly := pass.LayerOpIdx >= 0 && int(pass.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[pass.LayerOpIdx].ExportOnly
	expRT.ensure(int(desc.Width), int(desc.Height), ox, oy, roi, exportOnly && pass.SpanCount > 0)
	if exportOnly {
		expRT.clear([4]float32{}, true)
		if pass.SpanCount > 0 {
			r.execMainRender(sc, items, pass, expRT, res, scale, stats)
		}
		return
	}
	src := r.activeTarget()
	copyTargetRectClampedRGBA(expRT.buf, expRT.stride, src, ox, oy, expRT.width, expRT.height)
}

func evalClipChain(wx, wy float32, clipIdx int32, clips []scene.ClipNode, xforms []scene.TransformGPU, scale float32) float32 {
	if clipIdx < 0 {
		return 1.0
	}
	cov, idx := float32(1.0), clipIdx
	for depth := 0; depth < 32 && idx >= 0 && int(idx) < len(clips); depth++ {
		cn := clips[idx]
		xf, ok := resolveTransform(xforms, uint16(cn.XFIdx))
		if !ok {
			return 0
		}
		lx, ly, okU := unprojectDIP(xf, wx, wy)
		if !okU {
			return 0
		}
		pxScale, hsX, hsY := scale/max(xf.InvScaleMax, 1e-4), cn.Rect[2]*0.5, cn.Rect[3]*0.5
		px, py := (lx-cn.Rect[0])-hsX, (ly-cn.Rect[1])-hsY
		d := sdBoxExt(px, py, hsX, hsY, cn.Radii, cn.Flags&uint32(scene.ClipFlagSquircle) != 0, cn.Flags&uint32(scene.ClipFlagBevel) != 0)
		if cn.Flags&uint32(scene.ClipFlagSquircle|scene.ClipFlagBevel) == 0 && cn.Flags&uint32(scene.ClipFlagUniform) != 0 {
			d = sdRoundedBoxUniform(px, py, hsX, hsY, cn.Radii[0])
		}
		cov *= clamp01(0.5 - d*pxScale)
		if cov <= 0.001 {
			return 0
		}
		idx = cn.ParentIdx
	}
	return cov
}

func applyColorFilterPremul(r, g, b, a float32, cf [4]float32) (float32, float32, float32) {
	if cf[3] == 0 || a <= 1e-6 {
		return r, g, b
	}
	invA := 1.0 / a
	rr, gg, bb := r*invA, g*invA, b*invA
	lum := 0.2126*rr + 0.7152*gg + 0.0722*bb
	aF, beta, gamma := cf[0], cf[1], cf[2]
	return clamp01(rr*aF+lum*beta+gamma) * a, clamp01(gg*aF+lum*beta+gamma) * a, clamp01(bb*aF+lum*beta+gamma) * a
}

func evalBlendMode(mode scene.BlendMode, sr, sg, sb, sa, dr, dg, db, da float32) (or, og, ob, oa float32) {
	switch mode {
	case scene.BlendNormal:
		invSA := 1.0 - sa
		return sr + dr*invSA, sg + dg*invSA, sb + db*invSA, sa + da*invSA
	case scene.BlendPlus, scene.BlendPlusLighter:
		return min(1, sr+dr), min(1, sg+dg), min(1, sb+db), min(1, sa+da)
	case scene.BlendSrcIn:
		return sr * da, sg * da, sb * da, sa * da
	case scene.BlendDstIn:
		return dr * sa, dg * sa, db * sa, da * sa
	case scene.BlendSrcOut:
		invDA := 1.0 - da
		return sr * invDA, sg * invDA, sb * invDA, sa * invDA
	}
	var csr, csg, csb, cbr, cbg, cbb float32
	if sa > 1e-6 {
		invS := 1.0 / sa
		csr, csg, csb = clamp01(sr*invS), clamp01(sg*invS), clamp01(sb*invS)
	}
	if da > 1e-6 {
		invD := 1.0 / da
		cbr, cbg, cbb = clamp01(dr*invD), clamp01(dg*invD), clamp01(db*invD)
	}
	var br, bg, bb float32
	setSat := func(r, g, b, s float32) (float32, float32, float32) {
		c := [3]float32{r, g, b}
		i0, i1, i2 := 0, 1, 2
		if c[i0] > c[i1] {
			i0, i1 = i1, i0
		}
		if c[i1] > c[i2] {
			i1, i2 = i2, i1
		}
		if c[i0] > c[i1] {
			i0, i1 = i1, i0
		}
		if c[i2] > c[i0] {
			c[i1], c[i2] = ((c[i1]-c[i0])*s)/(c[i2]-c[i0]), s
		} else {
			c[i1], c[i2] = 0, 0
		}
		c[i0] = 0
		return c[0], c[1], c[2]
	}
	switch mode {
	case scene.BlendMultiply, scene.BlendScreen, scene.BlendOverlay, scene.BlendDarken, scene.BlendLighten,
		scene.BlendColorDodge, scene.BlendColorBurn, scene.BlendHardLight, scene.BlendSoftLight, scene.BlendDifference, scene.BlendExclusion:
		br, bg, bb = blendSepCh(mode, cbr, csr), blendSepCh(mode, cbg, csg), blendSepCh(mode, cbb, csb)
	case scene.BlendHue:
		sr0, sg0, sb0 := setSat(csr, csg, csb, sat(cbr, cbg, cbb))
		br, bg, bb = setLum(sr0, sg0, sb0, lum(cbr, cbg, cbb))
	case scene.BlendSaturation:
		sr0, sg0, sb0 := setSat(cbr, cbg, cbb, sat(csr, csg, csb))
		br, bg, bb = setLum(sr0, sg0, sb0, lum(cbr, cbg, cbb))
	case scene.BlendColor:
		br, bg, bb = setLum(csr, csg, csb, lum(cbr, cbg, cbb))
	case scene.BlendLuminosity:
		br, bg, bb = setLum(cbr, cbg, cbb, lum(csr, csg, csb))
	default:
		br, bg, bb = csr, csg, csb
	}
	sada, invSA, invDA := sa*da, 1.0-sa, 1.0-da
	return invSA*dr + invDA*sr + sada*br, invSA*dg + invDA*sg + sada*bg, invSA*db + invDA*sb + sada*bb, sa + da - sada
}

func blendSepCh(mode scene.BlendMode, cb, cs float32) float32 {
	switch mode {
	case scene.BlendMultiply:
		return cb * cs
	case scene.BlendScreen:
		return cb + cs - cb*cs
	case scene.BlendOverlay:
		return blendSepCh(scene.BlendHardLight, cs, cb)
	case scene.BlendDarken:
		return min(cb, cs)
	case scene.BlendLighten:
		return max(cb, cs)
	case scene.BlendColorDodge:
		if cb <= 0 {
			return 0
		}
		if cs >= 1 {
			return 1
		}
		return min(1, cb/(1-cs))
	case scene.BlendColorBurn:
		if cb >= 1 {
			return 1
		}
		if cs <= 0 {
			return 0
		}
		return 1 - min(1, (1-cb)/cs)
	case scene.BlendHardLight:
		if cs <= 0.5 {
			return 2 * cb * cs
		}
		return 1 - 2*(1-cb)*(1-cs)
	case scene.BlendSoftLight:
		if cs <= 0.5 {
			return cb - (1-2*cs)*cb*(1-cb)
		}
		d := float32(math.Sqrt(float64(cb)))
		if cb <= 0.25 {
			d = ((16*cb-12)*cb + 4) * cb
		}
		return cb + (2*cs-1)*(d-cb)
	case scene.BlendDifference:
		return abs32(cb - cs)
	case scene.BlendExclusion:
		return cb + cs - 2*cb*cs
	}
	return cs
}

func lum(r, g, b float32) float32 { return 0.3*r + 0.59*g + 0.11*b }
func sat(r, g, b float32) float32 { return max(r, max(g, b)) - min(r, min(g, b)) }

func setLum(r, g, b, l float32) (float32, float32, float32) {
	d := l - lum(r, g, b)
	r, g, b = r+d, g+d, b+d
	lc, n, x := lum(r, g, b), min(r, min(g, b)), max(r, max(g, b))
	if n < 0 {
		inv := 1.0 / max(lc-n, 1e-6)
		r, g, b = lc+(r-lc)*lc*inv, lc+(g-lc)*lc*inv, lc+(b-lc)*lc*inv
	}
	if x > 1 {
		inv := 1.0 / max(x-lc, 1e-6)
		r, g, b = lc+(r-lc)*(1-lc)*inv, lc+(g-lc)*(1-lc)*inv, lc+(b-lc)*(1-lc)*inv
	}
	return r, g, b
}
