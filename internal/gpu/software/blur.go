package software

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func evalProgressiveFrac(uvx, uvy, dx, dy, startFrac float32) float32 {
	denom := max(abs32(dx)+abs32(dy), 1e-4)
	t := clamp01(((uvx-0.5)*dx+(uvy-0.5)*dy)/denom + 0.5)
	sf := clamp01(startFrac)
	return clamp01((t - sf) / max(1.0-sf, 1e-4))
}

func smoothstep01(x float32) float32 {
	x = clamp01(x)
	return x * x * (3.0 - 2.0*x)
}

func (r *Renderer) fillGaussianKernel(sigma float32) int {
	rad := max(int(math.Ceil(float64(3.0*sigma))), 1)
	kLen := rad*2 + 1
	if cap(r.blurKernel) < kLen {
		r.blurKernel = make([]float32, kLen)
	} else {
		r.blurKernel = r.blurKernel[:kLen]
	}
	r.blurKernelLastUsed = r.frameSeq
	r.blurKernel[rad] = 1.0
	sum := float32(1.0)
	invTwoSig2 := 1.0 / (2.0 * sigma * sigma)
	for k := 1; k <= rad; k++ {
		wgt := float32(math.Exp(-float64(float32(k*k) * invTwoSig2)))
		r.blurKernel[rad-k] = wgt
		r.blurKernel[rad+k] = wgt
		sum += 2.0 * wgt
	}
	invSum := 1.0 / sum
	for i := range r.blurKernel {
		r.blurKernel[i] *= invSum
	}
	return rad
}

func (r *Renderer) gaussianBlurRGBA8(buf []byte, w, h, stride int, blurPx float32) {
	sigma := blurPx * 0.5
	if w <= 0 || h <= 0 || sigma < 0.25 {
		return
	}
	rad := r.fillGaussianKernel(sigma)
	tmpLen := w * h * 4
	if cap(r.blurTmp) < tmpLen {
		r.blurTmp = make([]float32, tmpLen)
	} else {
		r.blurTmp = r.blurTmp[:tmpLen]
	}
	r.blurTmpLastUsed = r.frameSeq
	tmp := r.blurTmp
	for y := range h {
		sRow, tRow := buf[y*stride:y*stride+w*4], tmp[y*w*4:(y+1)*w*4]
		for x := range w {
			var ar, ag, ab, aa float32
			for k := -rad; k <= rad; k++ {
				sx, wk := min(max(x+k, 0), w-1)*4, r.blurKernel[k+rad]
				ar += float32(sRow[sx+0]) * inv255 * wk
				ag += float32(sRow[sx+1]) * inv255 * wk
				ab += float32(sRow[sx+2]) * inv255 * wk
				aa += float32(sRow[sx+3]) * inv255 * wk
			}
			tRow[x*4+0], tRow[x*4+1], tRow[x*4+2], tRow[x*4+3] = ar, ag, ab, aa
		}
	}
	for y := range h {
		dRow := buf[y*stride : y*stride+w*4]
		for x := range w {
			var ar, ag, ab, aa float32
			for k := -rad; k <= rad; k++ {
				to, wk := (min(max(y+k, 0), h-1)*w+x)*4, r.blurKernel[k+rad]
				ar += tmp[to+0] * wk
				ag += tmp[to+1] * wk
				ab += tmp[to+2] * wk
				aa += tmp[to+3] * wk
			}
			dRow[x*4+0], dRow[x*4+1], dRow[x*4+2], dRow[x*4+3] = toUint8(ar), toUint8(ag), toUint8(ab), toUint8(aa)
		}
	}
}

func (r *Renderer) progressiveGaussianBlurRGBA8(buf []byte, w, h, stride int, blurPx float32, copyROI, layerBounds geom.RectF, progDir [2]float32, progStart float32) {
	maxSigma := blurPx * 0.5
	if w <= 0 || h <= 0 || maxSigma < 0.25 {
		return
	}
	if layerBounds.W <= 0 || layerBounds.H <= 0 {
		layerBounds = copyROI
	}
	tmpLen := w * h * 4
	if cap(r.blurTmp) < tmpLen {
		r.blurTmp = make([]float32, tmpLen)
	} else {
		r.blurTmp = r.blurTmp[:tmpLen]
	}
	r.blurTmpLastUsed = r.frameSeq
	tmp := r.blurTmp

	// SW-06: quantized Gaussian kernel LUT (<= 128 buckets, Δσ <= 0.05px for small blurs)
	// eliminates per-pixel math.Exp thrashing while preserving < 1/255 oracle accuracy.
	const minSigma = float32(0.25)
	const maxBuckets = 128
	spanSigma := max(maxSigma-minSigma, 0)
	numBuckets := 1
	if spanSigma > 1e-4 {
		numBuckets = min(max(int(math.Ceil(float64(spanSigma)/0.05))+1, 2), maxBuckets)
	}
	stepSigma := float32(0)
	invStep := float32(0)
	if numBuckets > 1 {
		stepSigma = spanSigma / float32(numBuckets-1)
		invStep = 1.0 / stepSigma
	}
	lut := &r.blurLUT
	lut.lastUsed = r.frameSeq
	if cap(lut.offsets) < numBuckets {
		lut.offsets = make([]int, numBuckets)
		lut.rads = make([]int, numBuckets)
	} else {
		lut.offsets = lut.offsets[:numBuckets]
		lut.rads = lut.rads[:numBuckets]
		clear(lut.rads)
	}
	lut.weights = lut.weights[:0]

	kernelFor := func(sigma float32) ([]float32, int) {
		bi := 0
		if numBuckets > 1 {
			bi = min(max(int(math.Round(float64((sigma-minSigma)*invStep))), 0), numBuckets-1)
		}
		if rad := lut.rads[bi]; rad > 0 {
			off := lut.offsets[bi]
			return lut.weights[off : off+rad*2+1], rad
		}
		qSigma := minSigma + float32(bi)*stepSigma
		rad := max(int(math.Ceil(float64(3.0*qSigma))), 1)
		kLen := rad*2 + 1
		off := len(lut.weights)
		if cap(lut.weights) < off+kLen {
			nw := make([]float32, off+kLen, max(cap(lut.weights)*2, off+kLen+64))
			copy(nw, lut.weights)
			lut.weights = nw
		} else {
			lut.weights = lut.weights[:off+kLen]
		}
		kw := lut.weights[off : off+kLen]
		kw[rad] = 1.0
		sum := float32(1.0)
		invTwoSig2 := 1.0 / (2.0 * qSigma * qSigma)
		for k := 1; k <= rad; k++ {
			wgt := float32(math.Exp(-float64(float32(k*k) * invTwoSig2)))
			kw[rad-k], kw[rad+k] = wgt, wgt
			sum += 2.0 * wgt
		}
		invSum := 1.0 / sum
		for i := range kw {
			kw[i] *= invSum
		}
		lut.offsets[bi] = off
		lut.rads[bi] = rad
		return kw, rad
	}

	roiX, roiY := float32(copyROI.X), float32(copyROI.Y)
	stepX, stepY := float32(copyROI.W)/float32(w), float32(copyROI.H)/float32(h)
	lbX, lbY := float32(layerBounds.X), float32(layerBounds.Y)
	invLBW, invLBH := 1.0/max(float32(layerBounds.W), 1e-4), 1.0/max(float32(layerBounds.H), 1e-4)
	dx, dy := progDir[0], progDir[1]

	for y := range h {
		sRow, tRow := buf[y*stride:y*stride+w*4], tmp[y*w*4:(y+1)*w*4]
		uvy := clamp01((roiY + (float32(y)+0.5)*stepY - lbY) * invLBH)
		for x := range w {
			uvx := clamp01((roiX + (float32(x)+0.5)*stepX - lbX) * invLBW)
			sigma := maxSigma * evalProgressiveFrac(uvx, uvy, dx, dy, progStart)
			if sigma < minSigma {
				so := x * 4
				tRow[so+0] = float32(sRow[so+0]) * inv255
				tRow[so+1] = float32(sRow[so+1]) * inv255
				tRow[so+2] = float32(sRow[so+2]) * inv255
				tRow[so+3] = float32(sRow[so+3]) * inv255
				continue
			}
			kw, rad := kernelFor(sigma)
			var ar, ag, ab, aa float32
			for k := -rad; k <= rad; k++ {
				sx, wk := min(max(x+k, 0), w-1)*4, kw[k+rad]
				ar += float32(sRow[sx+0]) * inv255 * wk
				ag += float32(sRow[sx+1]) * inv255 * wk
				ab += float32(sRow[sx+2]) * inv255 * wk
				aa += float32(sRow[sx+3]) * inv255 * wk
			}
			tRow[x*4+0], tRow[x*4+1], tRow[x*4+2], tRow[x*4+3] = ar, ag, ab, aa
		}
	}
	// Column-major pass 2 when gradient is purely horizontal (dx != 0, dy == 0) so
	// sigma and kernel lookup execute once per column instead of per pixel.
	if dx != 0 && dy == 0 {
		for x := range w {
			uvx := clamp01((roiX + (float32(x)+0.5)*stepX - lbX) * invLBW)
			sigma := maxSigma * evalProgressiveFrac(uvx, 0.5, dx, 0, progStart)
			if sigma < minSigma {
				for y := range h {
					to, do := (y*w+x)*4, y*stride+x*4
					buf[do+0], buf[do+1], buf[do+2], buf[do+3] = toUint8(tmp[to+0]), toUint8(tmp[to+1]), toUint8(tmp[to+2]), toUint8(tmp[to+3])
				}
				continue
			}
			kw, rad := kernelFor(sigma)
			for y := range h {
				var ar, ag, ab, aa float32
				for k := -rad; k <= rad; k++ {
					to, wk := (min(max(y+k, 0), h-1)*w+x)*4, kw[k+rad]
					ar += tmp[to+0] * wk
					ag += tmp[to+1] * wk
					ab += tmp[to+2] * wk
					aa += tmp[to+3] * wk
				}
				do := y*stride + x*4
				buf[do+0], buf[do+1], buf[do+2], buf[do+3] = toUint8(ar), toUint8(ag), toUint8(ab), toUint8(aa)
			}
		}
		return
	}
	for y := range h {
		dRow := buf[y*stride : y*stride+w*4]
		uvy := clamp01((roiY + (float32(y)+0.5)*stepY - lbY) * invLBH)
		for x := range w {
			uvx := clamp01((roiX + (float32(x)+0.5)*stepX - lbX) * invLBW)
			sigma := maxSigma * evalProgressiveFrac(uvx, uvy, dx, dy, progStart)
			if sigma < minSigma {
				to := (y*w + x) * 4
				dRow[x*4+0], dRow[x*4+1], dRow[x*4+2], dRow[x*4+3] = toUint8(tmp[to+0]), toUint8(tmp[to+1]), toUint8(tmp[to+2]), toUint8(tmp[to+3])
				continue
			}
			kw, rad := kernelFor(sigma)
			var ar, ag, ab, aa float32
			for k := -rad; k <= rad; k++ {
				to, wk := (min(max(y+k, 0), h-1)*w+x)*4, kw[k+rad]
				ar += tmp[to+0] * wk
				ag += tmp[to+1] * wk
				ab += tmp[to+2] * wk
				aa += tmp[to+3] * wk
			}
			dRow[x*4+0], dRow[x*4+1], dRow[x*4+2], dRow[x*4+3] = toUint8(ar), toUint8(ag), toUint8(ab), toUint8(aa)
		}
	}
}

func (r *Renderer) execComputeROIBlur(sc *scene.GPUScene, plan *gpu.RDGPlan, pass gpu.RDGPass, scale float32) {
	if pass.TargetIdx < 0 || int(pass.TargetIdx) >= len(r.targets) || int(pass.TargetIdx) >= len(plan.Targets) {
		return
	}
	desc, roi := plan.Targets[pass.TargetIdx], pass.CopyROI
	if roi.W <= 0 || roi.H <= 0 {
		roi = desc.TempSlotRect
	}
	w, h := int(desc.Width), int(desc.Height)
	if w <= 0 || h <= 0 {
		return
	}
	ox, oy := resolveROIPixelOrigin(roi, scale)
	tgt := &r.targets[pass.TargetIdx]
	tgt.ensure(w, h, ox, oy, roi, false)
	srcTgt := r.activeTarget()
	isPopBlur := pass.SecondaryTargetIdx >= 0 && pass.LayerOpIdx >= 0 && int(pass.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[pass.LayerOpIdx].Kind != scene.LayerOpBackdrop
	if pass.SecondaryTargetIdx >= 0 && int(pass.SecondaryTargetIdx) < len(r.targets) && int(pass.SecondaryTargetIdx) < len(plan.Targets) {
		secDesc := plan.Targets[pass.SecondaryTargetIdx]
		if secDesc.Storage == gpu.RDGStorageCache {
			srcTgt = r.cachedTargetAt(plan, pass.SecondaryTargetIdx)
		} else if r.targets[pass.SecondaryTargetIdx].active {
			srcTgt = &r.targets[pass.SecondaryTargetIdx]
		} else {
			srcTgt = nil
		}
	}
	if srcTgt == nil || !srcTgt.active || srcTgt.width <= 0 || srcTgt.height <= 0 {
		tgt.clear([4]float32{}, false)
		if !isPopBlur {
			r.roiTargets = append(r.roiTargets, pass.TargetIdx)
		}
		return
	}
	copyTargetRectClampedRGBA(tgt.buf, tgt.stride, srcTgt, ox, oy, w, h)
	blurPx := max(pass.BlurRadius*scale, 0)
	if pass.ProgDir[0] != 0 || pass.ProgDir[1] != 0 {
		layerBounds := pass.LayerBounds
		if layerBounds.W <= 0 || layerBounds.H <= 0 {
			layerBounds = roi
		}
		r.progressiveGaussianBlurRGBA8(tgt.buf, w, h, tgt.stride, blurPx, roi, layerBounds, pass.ProgDir, pass.ProgStartFrac)
	} else {
		r.gaussianBlurRGBA8(tgt.buf, w, h, tgt.stride, blurPx)
	}
	if !isPopBlur {
		r.roiTargets = append(r.roiTargets, pass.TargetIdx)
	}
}

func (r *Renderer) findROITarget(xf scene.TransformGPU, it scene.Item, aux uint8) *renderTarget {
	if aux > 0 && int(aux)-1 < len(r.targets) && r.targets[int(aux)-1].active {
		return &r.targets[int(aux)-1]
	}
	if len(r.roiTargets) == 0 {
		return nil
	}
	if sr, ok := scene.ProjectRectH(xf, geom.RectF{X: float64(it.Geom[0]), Y: float64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])}); ok {
		for i := len(r.roiTargets) - 1; i >= 0; i-- {
			t := &r.targets[r.roiTargets[i]]
			if t.active && sr.W > 0 && sr.H > 0 && t.roi.W > 0 && t.roi.H > 0 &&
				t.roi.X < sr.X+sr.W && t.roi.X+t.roi.W > sr.X && t.roi.Y < sr.Y+sr.H && t.roi.Y+t.roi.H > sr.Y {
				return t
			}
		}
	}
	if last := r.roiTargets[len(r.roiTargets)-1]; int(last) < len(r.targets) && r.targets[last].active {
		return &r.targets[last]
	}
	return nil
}

func (r *Renderer) drawBackdrop(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, aux uint8, zB, scale float32) {
	bounds := itemPixelBounds(it, xf, 1.5*xf.InvScaleMax, scale, tgt.rect())
	if !r.intersectsDirty(tgt, bounds) {
		return
	}
	roiTgt := r.findROITarget(xf, it, aux)
	progDX, progDY, progStart := it.Param[1], it.Param[2], it.Param[3]
	hasProg := progDX != 0 || progDY != 0
	var srcBuf []byte
	var srcW, srcH, srcStride int
	var roi geom.RectF
	if roiTgt != nil && roiTgt.width > 0 && roiTgt.height > 0 {
		srcBuf, srcW, srcH, srcStride, roi = roiTgt.buf, roiTgt.width, roiTgt.height, roiTgt.stride, roiTgt.roi
	} else {
		srcW, srcH = bounds.Dx(), bounds.Dy()
		srcStride = srcW * 4
		if need := srcStride * srcH; cap(r.customBack) < need {
			r.customBack = make([]byte, need)
		} else {
			r.customBack = r.customBack[:need]
		}
		r.customBackLastUsed = r.frameSeq
		copyTargetRectClampedRGBA(r.customBack, srcStride, tgt, bounds.Min.X, bounds.Min.Y, srcW, srcH)
		roi = geom.RectF{X: float64(bounds.Min.X) / float64(scale), Y: float64(bounds.Min.Y) / float64(scale), W: float64(srcW) / float64(scale), H: float64(srcH) / float64(scale)}
		if blurPx := max(it.Param[0]*scale, 0); blurPx > 0 {
			if hasProg {
				layerBounds := geom.RectF{X: float64(it.Geom[0]), Y: float64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])}
				if sr, ok := scene.ProjectRectH(xf, layerBounds); ok {
					layerBounds = sr
				}
				r.progressiveGaussianBlurRGBA8(r.customBack, srcW, srcH, srcStride, blurPx, roi, layerBounds, [2]float32{progDX, progDY}, progStart)
			} else {
				r.gaussianBlurRGBA8(r.customBack, srcW, srcH, srcStride, blurPx)
			}
		}
		srcBuf = r.customBack
	}
	sb := sampleBox{minX: 0, minY: 0, maxX: srcW - 1, maxY: srcH - 1}
	tint := resolveItemColor(it, flags, paramID, sc.Params)
	hasTint, nearest := tint[3] > 0 || tint[0] > 0 || tint[1] > 0 || tint[2] > 0, flags&scene.FlagFilterNearest != 0
	pxScale, invScale := scale/max(xf.InvScaleMax, 1e-4), 1.0/scale
	roiX, roiY, invROIW, invROIH := float32(roi.X), float32(roi.Y), 1.0/max(float32(roi.W), 1e-6), 1.0/max(float32(roi.H), 1e-6)
	geomX, geomY := it.Geom[0], it.Geom[1]
	invGeomW, invGeomH := 1.0/max(it.Geom[2], 1e-4), 1.0/max(it.Geom[3], 1e-4)

	r.rasterizeItemPixels(sc, tgt, xf, it.ClipIdx, zB, scale, bounds, func(px, py int, dst []byte, lx, ly, clipCov float32) bool {
		cov := clamp01(0.5-evalItemBoxSDF(it, flags, lx, ly)*pxScale) * clipCov
		if hasProg {
			uvx := clamp01((lx - geomX) * invGeomW)
			uvy := clamp01((ly - geomY) * invGeomH)
			cov *= smoothstep01(evalProgressiveFrac(uvx, uvy, progDX, progDY, progStart) / 0.25)
		}
		if cov <= 0 {
			return false
		}
		su := clamp01(((float32(px)+0.5)*invScale-roiX)*invROIW) * float32(srcW)
		sv := clamp01(((float32(py)+0.5)*invScale-roiY)*invROIH) * float32(srcH)
		var br, bg, bb, ba float32
		if nearest {
			br, bg, bb, ba = sampleRGBA8Nearest(srcBuf, srcStride, sb, su, sv)
		} else {
			br, bg, bb, ba = sampleRGBA8Box(srcBuf, srcStride, sb, su, sv)
		}
		if hasTint {
			invTA := 1.0 - tint[3]
			br, bg, bb, ba = tint[0]+br*invTA, tint[1]+bg*invTA, tint[2]+bb*invTA, tint[3]+ba*invTA
		}
		blendLerpPremul(dst, br, bg, bb, ba, cov)
		return true
	})
}
