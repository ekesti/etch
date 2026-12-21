package hit

import (
	"math"

	"ekesti.dev/etch/internal/gfx/scene"
)

type preparedRegion struct {
	minX, minY, maxX, maxY float32
	xfIdx                  uint16
	culled                 bool
}
type preparedXFPoint struct {
	lx, ly float32
	ok     bool
}

func (x *Index) prepareRegions() {
	x.prepared = x.prepared[:0]
	x.activeXFs = x.activeXFs[:0]
	x.gridsBuilt = false
	for i := range x.regions {
		r := &x.regions[i]
		if r.NodeID != 0 {
			x.nodeToIdx[r.NodeID] = i
		}
		x.maxXFIdx = max(x.maxXFIdx, r.XFIdx)
		inert := r.Flags&^(FlagExplicitZ|FlagModalExempt) == 0 && !r.HasHandler && r.Cursor == 0 && r.ScrollChX == 0 && r.ScrollChY == 0 && r.CustomHitID == 0
		lx0, ly0, lx1, ly1 := float32(r.Bounds.X)-r.HitSlop[3], float32(r.Bounds.Y)-r.HitSlop[0], float32(r.Bounds.X+r.Bounds.W)+r.HitSlop[1], float32(r.Bounds.Y+r.Bounds.H)+r.HitSlop[2]
		w, h := float64(lx1-lx0), float64(ly1-ly0)
		culled := r.Flags&FlagPassThrough != 0 || inert || !(w > 0 && h > 0) || math.IsInf(w+h, 0)
		x.prepared = append(x.prepared, preparedRegion{lx0, ly0, lx1, ly1, r.XFIdx, culled})
	}
	nXF := int(x.maxXFIdx) + 1
	if cap(x.xfActive) < nXF {
		x.xfActive = make([]bool, nXF)
	} else {
		x.xfActive = x.xfActive[:nXF]
		clear(x.xfActive)
	}
	for i := range x.prepared {
		p := &x.prepared[i]
		if p.culled {
			continue
		}
		if xi := int(p.xfIdx); !x.xfActive[xi] {
			x.xfActive[xi] = true
			x.activeXFs = append(x.activeXFs, p.xfIdx)
		}
	}
}
func unprojectXF(xforms []scene.TransformGPU, xfIdx int, wx, wy float32) (float32, float32, bool) {
	if len(xforms) == 0 {
		return wx, wy, xfIdx == 0
	}
	if xfIdx < 0 || xfIdx >= len(xforms) || xforms[xfIdx].FrontFacing == 0 {
		return 0, 0, false
	}
	return scene.UnprojectPoint(xforms[xfIdx], wx, wy)
}
func (x *Index) prepareXFPoints(xforms []scene.TransformGPU, px, py float32) {
	n := int(x.maxXFIdx) + 1
	if cap(x.xfPts) < n {
		x.xfPts = make([]preparedXFPoint, n)
	} else {
		x.xfPts = x.xfPts[:n]
	}
	for _, xf := range x.activeXFs {
		xi := int(xf)
		lx, ly, ok := unprojectXF(xforms, xi, px, py)
		x.xfPts[xi] = preparedXFPoint{lx, ly, ok && lx == lx && ly == ly}
	}
}
func pointInClipChain(px, py float32, clipIdx int32, clips []scene.ClipNode, xforms []scene.TransformGPU) bool {
	for depth, idx := 0, clipIdx; depth < 32 && idx >= 0 && int(idx) < len(clips); depth, idx = depth+1, clips[idx].ParentIdx {
		cn := &clips[idx]
		lx, ly, ok := unprojectXF(xforms, int(cn.XFIdx), px, py)
		r := cn.Radii
		if cn.Flags&uint32(scene.ClipFlagUniform) != 0 {
			r = [4]float32{r[0], r[0], r[0], r[0]}
		}
		if !ok || !pointInShape(lx, ly, cn.Rect[0], cn.Rect[1], cn.Rect[2], cn.Rect[3], r, cn.Flags&uint32(scene.ClipFlagSquircle) != 0, cn.Flags&uint32(scene.ClipFlagBevel) != 0) {
			return false
		}
	}
	return true
}
func pointInShape(px, py, x, y, w, h float32, radii [4]float32, squircle, bevel bool) bool {
	if !(w > 0 && h > 0 && px >= x && py >= y && px < x+w && py < y+h) {
		return false
	}
	hx, hy := w*0.5, h*0.5
	cx, cy, ci := (px-x)-hx, (py-y)-hy, 0
	if cx >= 0 {
		ci = 1
	}
	if cy >= 0 {
		ci = 3 - ci
	}
	rad := min(max(radii[ci], 0), min(hx, hy))
	qx, qy := max(cx, -cx)-hx+rad, max(cy, -cy)-hy+rad
	if rad <= 1e-3 || qx <= 0 || qy <= 0 {
		return true
	}
	if bevel {
		return qx+qy <= rad
	}
	if squircle {
		ux, uy := qx/rad, qy/rad
		return ux*ux*ux*ux+uy*uy*uy*uy <= 1
	}
	return qx*qx+qy*qy <= rad*rad
}
