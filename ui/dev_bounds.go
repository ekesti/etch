package ui

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) buildLiveLocalTransform2D(tr *transformNodeState, box *layoutBox, bank *rt.ChannelBank) scene.Transform2D {
	if tr == nil {
		return scene.Transform2D{1, 0, 0, 1, 0, 0}
	}
	tx, ty := tr.tx, tr.ty
	sx, sy := tr.sx, tr.sy
	hasScale := tr.hasScale
	if sx == 0 && !hasScale {
		sx = 1
	}
	if sy == 0 && !hasScale {
		sy = 1
	}
	rot := tr.rot
	hasRot := tr.hasRot

	readLive := func(f Channel) (float32, bool) {
		if f.ch.Valid() {
			if bank != nil {
				if live, okB := bank.Value(f.ch); okB {
					return live, true
				}
			}
			return f.val, true
		}
		if f.handle == 0 {
			return 0, false
		}
		ch, val, ok := v.resolveFloatChannel(f, &v.ctx)
		if !ok {
			return 0, false
		}
		if bank != nil && ch.Valid() {
			if live, okB := bank.Value(ch); okB {
				return live, true
			}
		}
		return val, true
	}
	if val, ok := readLive(tr.chX); ok {
		tx = val
	}
	if val, ok := readLive(tr.chY); ok {
		ty = val
	}
	if val, ok := readLive(tr.chSX); ok {
		sx = val
		hasScale = true
	}
	if val, ok := readLive(tr.chSY); ok {
		sy = val
		hasScale = true
	}
	if val, ok := readLive(tr.chRot); ok {
		rot = val
		hasRot = true
	}

	c, s := float32(1), float32(0)
	if hasRot && rot != 0 {
		c, s = float32(math.Cos(float64(rot))), float32(math.Sin(float64(rot)))
	}
	t2 := scene.Transform2D{c * sx, s * sx, -s * sy, c * sy, tx, ty}
	if hasScale || hasRot {
		ox, oy := transformOriginXY(tr, box)
		t2[4] += ox - (t2[0]*ox + t2[2]*oy)
		t2[5] += oy - (t2[1]*ox + t2[3]*oy)
	}
	return t2
}

func (v *Root) applyDevNodeLocalTransform(id NodeID, r geom.RectF, bank *rt.ChannelBank) geom.RectF {
	vis := v.vis(id)
	if !vis.HasTransform {
		return r
	}
	tr := v.transforms[id]
	if tr == nil {
		return r
	}
	box := v.box(id)
	t2 := v.buildLiveLocalTransform2D(tr, box, bank)
	if t2 != (scene.Transform2D{1, 0, 0, 1, 0, 0}) {
		xf2 := scene.TransformGPUFrom2D(t2, 1, false)
		if pr, ok := scene.ProjectRectH(xf2, r); ok {
			r = pr
		}
	}
	if tr.hasMat4 {
		m4 := tr.mat4
		if tr.hasOrigin {
			ox, oy := box.AbsX+box.Rect[2]*tr.ox, box.AbsY+box.Rect[3]*tr.oy
			m4 = conjugateMat4Origin(m4, ox, oy)
		}
		xf4 := scene.TransformGPUFromMat4(m4, 1, false)
		if pr, ok := scene.ProjectRectH(xf4, r); ok {
			r = pr
		}
	}
	return r
}

func (v *Root) resolveDevNodeBounds(id NodeID, local geom.RectF) geom.RectF {
	if id == 0 || int(id) >= v.nodeLen() || !v.nodeAlive(id) {
		return local
	}
	if v.surf == nil {
		cur := v.applyDevNodeLocalTransform(id, local, nil)
		sdx, sdy := v.stickyLiveOffset(id, nil)
		cur.X += float64(sdx)
		cur.Y += float64(sdy)
		if v.hdr(id).Flags&nodeFlagPortal == 0 {
			for anc := v.hdr(id).Parent; anc != 0 && v.nodeAlive(anc); anc = v.hdr(anc).Parent {
				if v.sty(anc).HasScroll {
					sx, sy := v.scrollOffsetForLayout(anc)
					cur.X -= float64(sx)
					cur.Y -= float64(sy)
				}
				cur = v.applyDevNodeLocalTransform(anc, cur, nil)
				adx, ady := v.stickyLiveOffset(anc, nil)
				cur.X += float64(adx)
				cur.Y += float64(ady)
				if v.hdr(anc).Flags&nodeFlagPortal != 0 {
					break
				}
			}
		}
		return cur
	}
	h := v.hdr(id)
	if r, ok := v.surf.ResolveAnchor(uint64(id)); ok {
		return r
	}
	if r, ok := v.surf.ResolveNodeBoundsSync(uint64(id), h.Gen); ok {
		return r
	}
	bank := v.surf.ChannelBank()
	cur := v.applyDevNodeLocalTransform(id, local, bank)
	sdx, sdy := v.stickyLiveOffset(id, bank)
	cur.X += float64(sdx)
	cur.Y += float64(sdy)
	if h.Flags&nodeFlagPortal == 0 {
		for anc := h.Parent; anc != 0 && v.nodeAlive(anc); anc = v.hdr(anc).Parent {
			if v.sty(anc).HasScroll {
				sx, sy := v.scrollOffsetForLayout(anc)
				if sn := v.scrolls[anc]; sn != nil && bank != nil {
					if sn.chX.Valid() {
						if val, ok := bank.Value(sn.chX); ok {
							sx = val
						}
					}
					if sn.chY.Valid() {
						if val, ok := bank.Value(sn.chY); ok {
							sy = val
						}
					}
				}
				cur.X -= float64(sx)
				cur.Y -= float64(sy)
			}
			ah := v.hdr(anc)
			ancBox := v.box(anc)
			rel := geom.RectF{X: cur.X - float64(ancBox.AbsX), Y: cur.Y - float64(ancBox.AbsY), W: cur.W, H: cur.H}
			if r, ok := v.surf.ProjectNodeRect(uint64(anc), ah.Gen, rel); ok {
				return r
			}
			cur = v.applyDevNodeLocalTransform(anc, cur, bank)
			adx, ady := v.stickyLiveOffset(anc, bank)
			cur.X += float64(adx)
			cur.Y += float64(ady)
			if ah.Flags&nodeFlagPortal != 0 {
				break
			}
		}
	}
	return cur
}

func intersectDevRect(a, b geom.RectF) geom.RectF {
	x0 := max(a.X, b.X)
	y0 := max(a.Y, b.Y)
	x1 := min(a.X+a.W, b.X+b.W)
	y1 := min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return geom.RectF{}
	}
	return geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (v *Root) resolveDevNodeClipRect(p NodeID) geom.RectF {
	box := v.box(p)
	cx, cy, cw, ch := float64(box.AbsX), float64(box.AbsY), float64(box.Rect[2]), float64(box.Rect[3])
	var bt, br, bb, bl float64
	if v.vis(p).HasBorder {
		if brd, ok := v.borders[p]; ok && brd.active() {
			if brd.Sides != ([4]float32{}) {
				bt = float64(max(brd.Sides[0], 0))
				br = float64(max(brd.Sides[1], 0))
				bb = float64(max(brd.Sides[2], 0))
				bl = float64(max(brd.Sides[3], 0))
			} else if brd.Width > 0 {
				w := float64(brd.Width)
				bt, br, bb, bl = w, w, w, w
			}
		}
	}
	if bt > 0 || br > 0 || bb > 0 || bl > 0 {
		icw := max(cw-bl-br, 0)
		ich := max(ch-bt-bb, 0)
		if v.surf != nil {
			ph := v.hdr(p)
			if r, ok := v.surf.ProjectNodeRect(uint64(p), ph.Gen, geom.RectF{X: bl, Y: bt, W: icw, H: ich}); ok {
				return r
			}
		}
		sb := v.resolveDevNodeBounds(p, geom.RectF{X: cx, Y: cy, W: cw, H: ch})
		sx, sy := 1.0, 1.0
		if cw > 0 && sb.W > 0 {
			sx = sb.W / cw
		}
		if ch > 0 && sb.H > 0 {
			sy = sb.H / ch
		}
		return geom.RectF{
			X: sb.X + bl*sx,
			Y: sb.Y + bt*sy,
			W: max(sb.W-(bl+br)*sx, 0),
			H: max(sb.H-(bt+bb)*sy, 0),
		}
	}
	return v.resolveDevNodeBounds(p, geom.RectF{X: cx, Y: cy, W: cw, H: ch})
}

// resolveDevNodeVisibleRect computes a node's clipped visible rectangle in live surface-space DIPs.
func (v *Root) resolveDevNodeVisibleRect(id NodeID, screenBounds geom.RectF) geom.RectF {
	if id == 0 || int(id) >= v.nodeLen() || !v.nodeAlive(id) || screenBounds.W <= 0 || screenBounds.H <= 0 {
		return geom.RectF{}
	}
	vis := screenBounds
	var vpW, vpH float64
	if v.surf != nil {
		vp := v.surf.DIPViewport()
		vpW, vpH = vp.W, vp.H
	}
	if vpW <= 0 || vpH <= 0 {
		vpW, vpH = v.lastResizeVP.W, v.lastResizeVP.H
	}
	if vpW > 0 && vpH > 0 {
		vis = intersectDevRect(vis, geom.RectF{X: 0, Y: 0, W: vpW, H: vpH})
		if vis.W <= 0 || vis.H <= 0 {
			return geom.RectF{}
		}
	}
	for cur := id; cur != 0 && v.nodeAlive(cur); {
		ch := v.hdr(cur)
		if ch.Flags&nodeFlagPortal != 0 {
			break
		}
		p := ch.Parent
		if p == 0 || !v.nodeAlive(p) {
			break
		}
		if v.hdr(p).ClipMode != ClipNone || v.sty(p).HasScroll {
			clipRect := v.resolveDevNodeClipRect(p)
			vis = intersectDevRect(vis, clipRect)
			if vis.W <= 0 || vis.H <= 0 {
				return geom.RectF{}
			}
		}
		cur = p
	}
	return vis
}
