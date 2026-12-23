package software

import (
	"math"

	"ekesti.dev/etch/internal/gfx/scene"
)

func evalShadowGauss(dist, blur, pxScale float32) float32 {
	sigma := max(blur*0.5, 0.5/pxScale)
	return float32(0.5 * math.Erfc(float64(dist/(sigma*1.41421356237))))
}

func (r *Renderer) drawShadow(sc *scene.GPUScene, tgt *renderTarget, it scene.Item, xf scene.TransformGPU, flags scene.ItemFlags, paramID scene.ParamID, zB, scale float32) {
	col := resolveItemColor(it, flags, paramID, sc.Params)
	if col[3] <= 0 && col[0] <= 0 && col[1] <= 0 && col[2] <= 0 {
		return
	}
	isInset, blur, spread, rad := flags&scene.FlagInsetShadow != 0, max(it.Param[0], 0), it.Param[1], max(it.Param[2], 0)
	padLocal := 1.5 * xf.InvScaleMax
	if !isInset {
		padLocal = max(spread, 0) + 3.0*max(blur, 0.5) + 2.0*xf.InvScaleMax
	}
	bounds := itemPixelBounds(it, xf, padLocal, scale, tgt.rect())
	if !r.intersectsDirty(tgt, bounds) {
		return
	}
	pxScale := scale / max(xf.InvScaleMax, 1e-4)
	hsX, hsY := it.Geom[2]*0.5, it.Geom[3]*0.5
	cx, cy := it.Geom[0]+hsX, it.Geom[1]+hsY
	isSquircle, isBevel, hasR4 := flags&scene.FlagSquircle != 0, flags&scene.FlagBevel != 0, flags&scene.FlagRadii4Packed != 0

	bX, bY := max(hsX+spread, 0), max(hsY+spread, 0)
	if isInset {
		bX, bY = max(hsX-spread, 0), max(hsY-spread, 0)
	}
	baseR4 := [4]float32{rad, rad, rad, rad}
	if hasR4 {
		baseR4 = unpackItemRadii4(it, flags)
	}
	var sRadii [4]float32
	for i := range 4 {
		if isInset {
			sRadii[i] = max(baseR4[i]-spread, 0)
		} else {
			sRadii[i] = max(baseR4[i]+spread*0.5, 0)
		}
	}
	extR := hasR4 || isSquircle || isBevel

	r.rasterizeItemPixels(sc, tgt, xf, it.ClipIdx, zB, scale, bounds, func(_, _ int, dst []byte, lx, ly, clipCov float32) bool {
		var cov float32
		if isInset {
			dBox := sdRoundedBoxUniform(lx-cx, ly-cy, hsX, hsY, rad)
			if extR {
				dBox = sdBoxExt(lx-cx, ly-cy, hsX, hsY, baseR4, isSquircle, isBevel)
			}
			covOut := clamp01(0.5 - dBox*pxScale)
			if covOut <= 0 {
				return false
			}
			dIn := max(hsX, hsY)
			if bX > 0 && bY > 0 {
				if extR {
					dIn = sdBoxExt(lx-cx, ly-cy, bX, bY, sRadii, isSquircle, isBevel)
				} else {
					dIn = sdRoundedBoxUniform(lx-cx, ly-cy, bX, bY, sRadii[0])
				}
			}
			cov = covOut * (1.0 - evalShadowGauss(dIn, blur, pxScale))
		} else if bX > 0 && bY > 0 {
			d := sdRoundedBoxUniform(lx-cx, ly-cy, bX, bY, sRadii[0])
			if extR {
				d = sdBoxExt(lx-cx, ly-cy, bX, bY, sRadii, isSquircle, isBevel)
			}
			cov = evalShadowGauss(d, blur, pxScale)
		}
		if m := cov * clipCov; m > 0 {
			blendOverPremul(dst, col[0]*m, col[1]*m, col[2]*m, col[3]*m)
			return true
		}
		return false
	})
}
