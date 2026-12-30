package software

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

func sdQuadBezierSoft(qx, qy, ax, ay, bx, by, cx, cy float32) float32 {
	aX, aY := bx-ax, by-ay
	bX, bY := (cx-bx)-aX, (cy-by)-aY
	cX, cY, dX, dY := aX*2, aY*2, ax-qx, ay-qy
	bb, ex, ey := bX*bX+bY*bY, cx-ax, cy-ay
	ee, coord2 := ex*ex+ey*ey, max(ax*ax+ay*ay, cx*cx+cy*cy)
	if bb <= max(ee*1e-6, coord2*1e-11) || bb < 1e-12 {
		t := float32(0)
		if ee > 1e-12 {
			t = clamp01(((qx-ax)*ex + (qy-ay)*ey) / ee)
		}
		dpX, dpY := (ax+ex*t)-qx, (ay+ey*t)-qy
		return float32(math.Sqrt(float64(dpX*dpX + dpY*dpY)))
	}
	kk := float64(1.0 / bb)
	kx, ky, kz := kk*float64(aX*bX+aY*bY), kk*float64(2*(aX*aX+aY*aY)+(dX*bX+dY*bY))/3.0, kk*float64(dX*aX+dY*aY)
	p, q := ky-kx*kx, kx*(2*kx*kx-3*ky)+kz
	h := q*q + 4*p*p*p
	var res float64
	if h >= 0 {
		h = math.Sqrt(h)
		t := min(max(math.Cbrt((h-q)*0.5)+math.Cbrt((-h-q)*0.5)-kx, 0), 1)
		dpX, dpY := float64(dX)+(float64(cX)+float64(bX)*t)*t, float64(dY)+(float64(cY)+float64(bY)*t)*t
		res = dpX*dpX + dpY*dpY
	} else {
		z := math.Sqrt(-p)
		v := math.Acos(min(max(q/(p*z*2.0), -1), 1)) / 3.0
		m, n := math.Cos(v), math.Sin(v)*1.732050808
		t0, t1 := min(max((m+m)*z-kx, 0), 1), min(max((-n-m)*z-kx, 0), 1)
		dx0, dy0 := float64(dX)+(float64(cX)+float64(bX)*t0)*t0, float64(dY)+(float64(cY)+float64(bY)*t0)*t0
		dx1, dy1 := float64(dX)+(float64(cX)+float64(bX)*t1)*t1, float64(dY)+(float64(cY)+float64(bY)*t1)*t1
		res = min(dx0*dx0+dy0*dy0, dx1*dx1+dy1*dy1)
	}
	return float32(math.Sqrt(res))
}

func solveQuadRootsSoft(y0, y1, y2 float32, mask uint32) (t1, t2 float32, ok bool) {
	disc2 := y1*y1 - y0*y2
	if mask == 3 && disc2 <= 0 {
		return 0, 0, false
	}
	a, b, c := y0-2*y1+y2, y0-y1, y0
	disc := float32(math.Sqrt(float64(max(disc2, 0))))
	if b >= 0 {
		denom := b + disc
		if denom > 1e-20 {
			t1 = clamp01(c / denom)
		}
		t2 = t1
		if abs32(a) > 1e-20 {
			t2 = clamp01(denom / a)
		}
	} else {
		denom := b - disc
		if denom < -1e-20 {
			t2 = clamp01(c / denom)
		}
		t1 = t2
		if abs32(a) > 1e-20 {
			t1 = clamp01(denom / a)
		}
	}
	return t1, t2, true
}

func evalCurveBand(qx, qy, pxPerUnit float32, horiz bool, bandStart, bandCount uint32, segs []scene.CurveSegGPU, indices []uint32) (w, minD float32) {
	invPx := 1.0 / pxPerUnit
	breakPad := scene.SlugEarlyBreakPad * invPx
	minD = 1e6
	for i := uint32(0); i < bandCount; i++ {
		s := segs[indices[bandStart+i]]
		p0x, p0y, p1x, p1y, p2x, p2y := s.P0[0]-qx, s.P0[1]-qy, s.P1[0]-qx, s.P1[1]-qy, s.P2[0]-qx, s.P2[1]-qy
		if !horiz {
			p0x, p0y, p1x, p1y, p2x, p2y = p0y, p0x, p1y, p1x, p2y, p2x
		}
		if max(p0x, max(p1x, p2x)) < -breakPad {
			break
		}
		var code uint32
		if p0y > 0 {
			code |= 1
		}
		if p1y > 0 {
			code |= 2
		}
		if p2y > 0 {
			code |= 4
		}
		mask := (uint32(0x2E74) >> (code * 2)) & 3
		if mask == 0 {
			continue
		}
		if min(p0x, min(p1x, p2x)) >= breakPad {
			if mask == 1 {
				w -= 1.0
			} else if mask == 2 {
				w += 1.0
			}
			continue
		}
		t1, t2, ok := solveQuadRootsSoft(p0y, p1y, p2y, mask)
		if !ok {
			continue
		}
		if mask&1 != 0 {
			x1 := (p0x-2*p1x+p2x)*t1*t1 - 2*(p0x-p1x)*t1 + p0x
			w -= clamp01(0.5 + x1*pxPerUnit)
			minD = min(minD, abs32(x1)*pxPerUnit)
		}
		if mask&2 != 0 {
			x2 := (p0x-2*p1x+p2x)*t2*t2 - 2*(p0x-p1x)*t2 + p0x
			w += clamp01(0.5 + x2*pxPerUnit)
			minD = min(minD, abs32(x2)*pxPerUnit)
		}
	}
	return w, minD
}

func evalCurveSampleSoft(qx, qy, pxPerUnit float32, evenOdd bool, shape scene.CurveShapeGPU, segs []scene.CurveSegGPU, bands []scene.CurveBandGPU, indices []uint32) float32 {
	hCount, vCount, bbox, eps := shape.HBandCount(), shape.VBandCount(), shape.BBox, scene.SlugBandBBoxEps
	wH, minDH := float32(0), float32(1e6)
	if hCount > 0 && qy >= bbox[1]-eps && qy <= bbox[3]+eps {
		hb := min(max(int(math.Floor(float64((qy-bbox[1])/max(bbox[3]-bbox[1], 1e-6)*float32(hCount)))), 0), int(hCount)-1)
		band := bands[shape.HBandStart+uint32(hb)]
		wH, minDH = evalCurveBand(qx, qy, pxPerUnit, true, band.Start, band.Count, segs, indices)
	}
	wV, minDV := float32(0), float32(1e6)
	if vCount > 0 && qx >= bbox[0]-eps && qx <= bbox[2]+eps {
		vb := min(max(int(math.Floor(float64((qx-bbox[0])/max(bbox[2]-bbox[0], 1e-6)*float32(vCount)))), 0), int(vCount)-1)
		band := bands[shape.VBandStart+uint32(vb)]
		wV, minDV = evalCurveBand(qx, qy, pxPerUnit, false, band.Start, band.Count, segs, indices)
	}
	covH, covV := clamp01(abs32(wH)), clamp01(abs32(wV))
	if evenOdd {
		covH = 1 - abs32(float32(math.Mod(float64(abs32(wH)), 2.0))-1)
		covV = 1 - abs32(float32(math.Mod(float64(abs32(wV)), 2.0))-1)
	}
	wh, wv := clamp01(1-max(minDH-0.5, 0))+1e-4, clamp01(1-max(minDV-0.5, 0))+1e-4
	return (covH*wh + covV*wv) / (wh + wv)
}

func evalCurveFillSoft(qx, qy, pxPerUnit float32, evenOdd bool, shape scene.CurveShapeGPU, segs []scene.CurveSegGPU, bands []scene.CurveBandGPU, indices []uint32) float32 {
	if pxPerUnit >= 1.9 {
		return evalCurveSampleSoft(qx, qy, pxPerUnit, evenOdd, shape, segs, bands, indices)
	}
	inv := 1.0 / max(pxPerUnit, 1e-4)
	sPx := pxPerUnit * 2.0
	c0 := evalCurveSampleSoft(qx-0.125*inv, qy-0.375*inv, sPx, evenOdd, shape, segs, bands, indices)
	c1 := evalCurveSampleSoft(qx+0.375*inv, qy-0.125*inv, sPx, evenOdd, shape, segs, bands, indices)
	c2 := evalCurveSampleSoft(qx-0.375*inv, qy+0.125*inv, sPx, evenOdd, shape, segs, bands, indices)
	c3 := evalCurveSampleSoft(qx+0.125*inv, qy+0.375*inv, sPx, evenOdd, shape, segs, bands, indices)
	cov := 0.25 * (c0 + c1 + c2 + c3)
	minExtPx := min(shape.BBox[2]-shape.BBox[0], shape.BBox[3]-shape.BBox[1]) * pxPerUnit
	if minExtPx < 36.0 && cov > 0 && cov < 1 {
		k := 0.45 * clamp01(1.0-max(minExtPx-20.0, 0)/16.0)
		cov = (cov * (k + 1.0)) / (cov*k + 1.0)
	}
	return cov
}

func (r *Renderer) drawBezier(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, zB, scale float32) {
	col := resolveItemColor(it, flags, paramID, sc.Params)
	if col[3] <= 0 && col[0] <= 0 && col[1] <= 0 && col[2] <= 0 {
		return
	}
	p0x, p0y, p1x, p1y, p2x, p2y, halfW := it.Geom[0], it.Geom[1], it.Geom[2], it.Geom[3], it.Param[0], it.Param[1], max(it.Param[2], 0)
	pad := halfW + 1.5*xf.InvScaleMax
	lx0, ly0 := min(p0x, min(p1x, p2x))-pad, min(p0y, min(p1y, p2y))-pad
	lx1, ly1 := max(p0x, max(p1x, p2x))+pad, max(p0y, max(p1y, p2y))+pad
	bounds := projectLocalToPixelRect(xf, geom.RectF{X: float64(lx0), Y: float64(ly0), W: float64(lx1 - lx0), H: float64(ly1 - ly0)}, scale, tgt.rect())
	if !r.intersectsDirty(tgt, bounds) {
		return
	}
	pxScale := scale / max(xf.InvScaleMax, 1e-4)
	r.rasterizeItemPixels(sc, tgt, xf, it.ClipIdx, zB, scale, bounds, func(_, _ int, dst []byte, lx, ly, clipCov float32) bool {
		if m := clamp01(0.5-(sdQuadBezierSoft(lx, ly, p0x, p0y, p1x, p1y, p2x, p2y)-halfW)*pxScale) * clipCov; m > 0 {
			blendOverPremul(dst, col[0]*m, col[1]*m, col[2]*m, col[3]*m)
			return true
		}
		return false
	})
}

func (r *Renderer) drawCurve(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, zB, scale float32) {
	shapeIdx := int(math.Float32bits(it.Param[0]))
	if shapeIdx < 0 || shapeIdx >= len(sc.CurveShapes) {
		return
	}
	shape := sc.CurveShapes[shapeIdx]
	col := resolveItemColor(it, flags, paramID, sc.Params)
	if (shape.HBandCount() == 0 && shape.VBandCount() == 0) || (col[3] <= 0 && col[0] <= 0 && col[1] <= 0 && col[2] <= 0) {
		return
	}
	pad, bbox := 1.5*xf.InvScaleMax, shape.BBox
	bounds := projectLocalToPixelRect(xf, geom.RectF{X: float64(bbox[0] - pad), Y: float64(bbox[1] - pad), W: float64((bbox[2] - bbox[0]) + 2*pad), H: float64((bbox[3] - bbox[1]) + 2*pad)}, scale, tgt.rect())
	if !r.intersectsDirty(tgt, bounds) {
		return
	}
	pxScale, evenOdd := scale/max(xf.InvScaleMax, 1e-4), flags&scene.FlagCurveEvenOdd != 0
	r.rasterizeItemPixels(sc, tgt, xf, it.ClipIdx, zB, scale, bounds, func(_, _ int, dst []byte, lx, ly, clipCov float32) bool {
		if lx < bbox[0]-pad || lx > bbox[2]+pad || ly < bbox[1]-pad || ly > bbox[3]+pad {
			return false
		}
		if m := evalCurveFillSoft(lx, ly, pxScale, evenOdd, shape, sc.CurveSegs, sc.CurveBands, sc.CurveIndices) * clipCov; m > 0 {
			blendOverPremul(dst, col[0]*m, col[1]*m, col[2]*m, col[3]*m)
			return true
		}
		return false
	})
}
