package hit

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

func (x *Index) WorldToLocal(nodeID uint64, wx, wy float64, xforms []scene.TransformGPU) (lx, ly float64, ok bool) {
	if x != nil && nodeID != 0 && wx == wx && wy == wy {
		if i, ok := x.nodeToIdx[nodeID]; ok && i < len(x.regions) && x.regions[i].NodeID == nodeID {
			r := &x.regions[i]
			px, py, okU := unprojectXF(xforms, int(r.XFIdx), float32(wx), float32(wy))
			return float64(px) - r.Bounds.X, float64(py) - r.Bounds.Y, okU
		}
	}
	return 0, 0, false
}
func (x *Index) emitHit(i, xi int, wx, wy float32, xforms []scene.TransformGPU, clips []scene.ClipNode, out *[]Region, stopOpaque, limitOne bool) bool {
	p := &x.prepared[i]
	if p.culled || xi >= len(x.xfPts) || !x.xfPts[xi].ok {
		return false
	}
	lx, ly := x.xfPts[xi].lx, x.xfPts[xi].ly
	if !(lx >= p.minX && lx < p.maxX && ly >= p.minY && ly < p.maxY) {
		return false
	}
	c := &x.regions[i]
	if c.Radii != ([4]float32{}) {
		effR := c.Radii
		if c.HitSlop != ([4]float32{}) {
			if effR[0] > 0 {
				effR[0] = max(effR[0]+min(c.HitSlop[0], c.HitSlop[3]), 0)
			}
			if effR[1] > 0 {
				effR[1] = max(effR[1]+min(c.HitSlop[0], c.HitSlop[1]), 0)
			}
			if effR[2] > 0 {
				effR[2] = max(effR[2]+min(c.HitSlop[2], c.HitSlop[1]), 0)
			}
			if effR[3] > 0 {
				effR[3] = max(effR[3]+min(c.HitSlop[2], c.HitSlop[3]), 0)
			}
		}
		if !pointInShape(lx, ly, p.minX, p.minY, p.maxX-p.minX, p.maxY-p.minY, effR, false, false) {
			return false
		}
	}
	if (c.CustomHitID != 0 && !x.customHits[c.CustomHitID-1](lx-float32(c.Bounds.X), ly-float32(c.Bounds.Y))) ||
		(c.ClipIdx >= 0 && len(clips) > 0 && !pointInClipChain(wx, wy, c.ClipIdx, clips, xforms)) {
		return false
	}
	*out = append(*out, x.regionAt(i))
	return limitOne || (stopOpaque && c.Flags&FlagOpaque != 0)
}
func (x *Index) HitTest(px, py float64, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, dst []Region) []Region {
	return x.hitTest(px, py, xforms, clips, viewport, dst, true, false)
}
func (x *Index) TopHit(px, py float64, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF) (Region, bool) {
	if x != nil {
		if hits := x.hitTest(px, py, xforms, clips, viewport, x.topBuf[:0], true, true); len(hits) > 0 {
			return hits[0], true
		}
	}
	return Region{}, false
}
func (x *Index) hitTest(px, py float64, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, dst []Region, stopOpaque, limitOne bool) []Region {
	out := dst[:0]
	if x == nil || len(x.regions) == 0 || px != px || py != py || (viewport.W > 0 && viewport.H > 0 && !viewport.Contains(px, py)) {
		return out
	}
	wx, wy := float32(px), float32(py)
	x.prepareXFPoints(xforms, wx, wy)
	if streams, ok := x.gatherQueryStreams(); ok {
		for len(streams) > 0 {
			best, bestIdx := 0, streams[0].nodes[streams[0].cur-1].idx
			for s := 1; s < len(streams); s++ {
				if v := streams[s].nodes[streams[s].cur-1].idx; v > bestIdx {
					best, bestIdx = s, v
				}
			}
			st := &streams[best]
			xi := int(st.xf)
			if st.cur = st.nodes[st.cur-1].prev; st.cur == 0 {
				streams[best], streams = streams[len(streams)-1], streams[:len(streams)-1]
			}
			if x.emitHit(int(bestIdx), xi, wx, wy, xforms, clips, &out, stopOpaque, limitOne) {
				break
			}
		}
		x.mergeStreams = streams
		return out
	}
	for i := len(x.prepared) - 1; i >= 0; i-- {
		if x.emitHit(i, int(x.prepared[i].xfIdx), wx, wy, xforms, clips, &out, stopOpaque, limitOne) {
			break
		}
	}
	return out
}
