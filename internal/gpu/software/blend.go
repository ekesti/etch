package software

import (
	"image"
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

const inv255 = float32(1.0 / 255.0)

var identityXF = scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)

func clamp01(v float32) float32 { return min(max(v, 0), 1) }

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func toUint8(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint8(v*255.0 + 0.5)
}

func fastFloor32(x float32) int {
	i := int(x)
	if x < float32(i) {
		i--
	}
	return i
}

func blendOverPremul(dst []byte, sr, sg, sb, sa float32) {
	if sa <= 0 && sr <= 0 && sg <= 0 && sb <= 0 {
		return
	}
	if sa >= 1 {
		dst[0], dst[1], dst[2], dst[3] = toUint8(sr), toUint8(sg), toUint8(sb), 255
		return
	}
	invSA := 1.0 - sa
	dst[0] = toUint8(sr + float32(dst[0])*inv255*invSA)
	dst[1] = toUint8(sg + float32(dst[1])*inv255*invSA)
	dst[2] = toUint8(sb + float32(dst[2])*inv255*invSA)
	dst[3] = toUint8(sa + float32(dst[3])*inv255*invSA)
}

func blendOverSubpixel(dst []byte, sr, sg, sb, cr, cg, cb, ca float32) {
	if cr <= 0 && cg <= 0 && cb <= 0 && ca <= 0 {
		return
	}
	dst[0] = toUint8(sr + float32(dst[0])*inv255*(1.0-cr))
	dst[1] = toUint8(sg + float32(dst[1])*inv255*(1.0-cg))
	dst[2] = toUint8(sb + float32(dst[2])*inv255*(1.0-cb))
	dst[3] = toUint8(ca + float32(dst[3])*inv255*(1.0-ca))
}

func blendLerpPremul(dst []byte, sr, sg, sb, sa, cov float32) {
	if cov <= 0 {
		return
	}
	if cov >= 1 {
		dst[0], dst[1], dst[2], dst[3] = toUint8(sr), toUint8(sg), toUint8(sb), toUint8(sa)
		return
	}
	dr, dg, db, da := float32(dst[0])*inv255, float32(dst[1])*inv255, float32(dst[2])*inv255, float32(dst[3])*inv255
	dst[0], dst[1], dst[2], dst[3] = toUint8(dr+(sr-dr)*cov), toUint8(dg+(sg-dg)*cov), toUint8(db+(sb-db)*cov), toUint8(da+(sa-da)*cov)
}

func resolveTransform(xforms []scene.TransformGPU, xfIdx uint16) (scene.TransformGPU, bool) {
	if len(xforms) == 0 && xfIdx == 0 {
		return identityXF, true
	}
	if int(xfIdx) >= len(xforms) || xforms[xfIdx].FrontFacing == 0 {
		return scene.TransformGPU{}, false
	}
	return xforms[xfIdx], true
}

func unprojectDIP(xf scene.TransformGPU, wx, wy float32) (lx, ly float32, ok bool) {
	if xf.IsAxisAligned != 0 && xf.IsPersp == 0 {
		if xf.InvH[0][0] == 0 && xf.InvH[1][1] == 0 {
			return 0, 0, false
		}
		return xf.InvH[0][0]*wx + xf.InvH[0][3], xf.InvH[1][1]*wy + xf.InvH[1][3], true
	}
	return scene.UnprojectPoint(xf, wx, wy)
}

func projectLocalToPixelRect(xf scene.TransformGPU, localRect geom.RectF, scale float32, clipRect image.Rectangle) image.Rectangle {
	sr, ok := scene.ProjectRectH(xf, localRect)
	if !ok {
		return image.Rectangle{}
	}
	return image.Rect(
		int(math.Floor(sr.X*float64(scale))), int(math.Floor(sr.Y*float64(scale))),
		int(math.Ceil((sr.X+sr.W)*float64(scale))), int(math.Ceil((sr.Y+sr.H)*float64(scale))),
	).Intersect(clipRect)
}

func resolveItemColor(it scene.Item, flags scene.ItemFlags, paramID scene.ParamID, params []scene.ParamEntry) [4]float32 {
	if flags&scene.FlagParamColor != 0 && int(paramID) < len(params) {
		return params[paramID].Color
	}
	return it.Color0
}

func copyTargetRectClampedRGBA(dst []byte, dstStride int, src *renderTarget, ox, oy, w, h int) {
	if w <= 0 || h <= 0 || src == nil {
		clear(dst)
		return
	}
	tr := src.rect()
	if tr.Empty() {
		clear(dst)
		return
	}
	if dstStride < w*4 || len(dst) < (h-1)*dstStride+w*4 {
		return
	}
	inX0 := min(max(ox, tr.Min.X), ox+w)
	inX1 := max(min(ox+w, tr.Max.X), ox)
	for y := oy; y < oy+h; y++ {
		sy := min(max(y, tr.Min.Y), tr.Max.Y-1)
		srcRow := src.rowAt(sy)
		dstRow := dst[(y-oy)*dstStride : (y-oy)*dstStride+w*4]
		if inX0 < inX1 {
			copy(dstRow[(inX0-ox)*4:(inX1-ox)*4], srcRow[(inX0-tr.Min.X)*4:(inX1-tr.Min.X)*4])
		}
		for x := ox; x < inX0; x++ {
			copy(dstRow[(x-ox)*4:(x-ox)*4+4], srcRow[0:4])
		}
		for x := inX1; x < ox+w; x++ {
			copy(dstRow[(x-ox)*4:(x-ox)*4+4], srcRow[(tr.Dx()-1)*4:tr.Dx()*4])
		}
	}
}
