package ui

import (
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) layoutFloats(parent NodeID, parentW, parentH float32, rtl bool) {
	pSt := v.sty(parent)
	mainAl, crossAl := pSt.MainAlign, pSt.CrossAlign

	vpW, vpH := float32(v.lastResizeVP.W), float32(v.lastResizeVP.H)
	if vpW <= 0 && v.surf != nil {
		vp := v.surf.DIPViewport()
		vpW, vpH = float32(vp.W), float32(vp.H)
	}
	if vpW <= 0 {
		vpW = parentW
	}
	if vpH <= 0 {
		vpH = parentH
	}

	for ch := v.hdr(parent).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		chHdr := v.hdr(ch)
		if chHdr.Flags&nodeFlagFloat == 0 {
			if chHdr.Kind == nodeScope && chHdr.Flags&nodeFlagCollapsed == 0 && v.isEffectiveFloat(ch) {
				v.layoutNodeAt(ch, 0, 0, parentW, parentH, true, true, false, rtl)
			}
			continue
		}
		if chHdr.Flags&nodeFlagCollapsed != 0 {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			continue
		}
		if chHdr.Flags&nodeFlagAnchor != 0 {
			v.layoutNodeAt(ch, v.box(ch).Rect[0], v.box(ch).Rect[1], vpW, vpH, false, false, false, rtl)
			continue
		}

		chSt := v.sty(ch)
		m := chSt.InsetMask
		hasT, hasR, hasB, hasL := m&1 != 0, m&2 != 0, m&4 != 0, m&8 != 0
		inT, inR, inB, inL := chSt.Inset.Top, chSt.Inset.Right, chSt.Inset.Bottom, chSt.Inset.Left

		boxW, boxH := parentW, parentH
		if chHdr.Flags&nodeFlagPortal != 0 {
			boxW, boxH = vpW, vpH
		}
		availW, availH := boxW, boxH
		if hasL || hasR {
			availW = max(boxW-inL-inR, 0)
		}
		if hasT || hasB {
			availH = max(boxH-inT-inB, 0)
		}

		v.layoutNodeAt(ch, 0, 0, availW, availH, hasL && hasR, hasT && hasB, false, rtl)
		chSt = v.sty(ch)
		cw, chSz := v.box(ch).Rect[2], v.box(ch).Rect[3]

		var fx, fy float32
		if hasL {
			fx = inL
		} else if hasR {
			fx = boxW - inR - cw
		} else if v.hdr(ch).Flags&nodeFlagExplicitPos != 0 {
			fx = v.box(ch).Rect[0]
		} else {
			axH := mainAl
			if chSt.HasAlignSelf {
				axH = chSt.AlignSelf
			}
			fx = crossAlignOffset(flipRTLAlign(axH, rtl), cw, boxW)
		}

		if hasT {
			fy = inT
		} else if hasB {
			fy = boxH - inB - chSz
		} else if v.hdr(ch).Flags&nodeFlagExplicitPos != 0 {
			fy = v.box(ch).Rect[1]
		} else {
			axV := crossAl
			if chSt.HasAlignSelf {
				axV = chSt.AlignSelf
			}
			fy = crossAlignOffset(axV, chSz, boxH)
		}

		v.box(ch).Rect[0], v.box(ch).Rect[1] = fx, fy
	}
}

func (v *Root) resolvePortalsAndAnchors(vpW, vpH float32) {
	if len(v.portals) > 0 {
		v.resolvePortalFloats(vpW, vpH)
	}
	if len(v.anchors) > 0 && v.resolveAnchors(vpW, vpH) {
		if len(v.portals) > 0 && v.resolvePortalFloats(vpW, vpH) {
			v.resolveAnchors(vpW, vpH)
		}
	}
}

func (v *Root) resolvePortalFloats(vpW, vpH float32) bool {
	if len(v.portals) == 0 {
		return false
	}
	if vpW <= 0 && v.surf != nil {
		vp := v.surf.DIPViewport()
		vpW, vpH = float32(vp.W), float32(vp.H)
	}
	var idBuf [8]NodeID
	ids := idBuf[:0]
	for pid := range v.portals {
		if pid == 0 || int(pid) >= v.nodeLen() {
			continue
		}
		hdr := v.hdr(pid)
		if !hdr.isAlive() || hdr.Flags&(nodeFlagPortal|nodeFlagFloat) != nodeFlagPortal|nodeFlagFloat ||
			hdr.Flags&(nodeFlagCollapsed|nodeFlagAnchor) != 0 {
			continue
		}
		if v.sty(pid).InsetMask == 0 && hdr.Flags&nodeFlagExplicitPos != 0 {
			continue
		}
		ids = append(ids, pid)
	}
	if len(ids) == 0 {
		return false
	}
	if len(ids) > 1 {
		slices.Sort(ids)
		v.sortNodesByDepth(ids)
	}
	moved := false
	for _, pid := range ids {
		hdr := v.hdr(pid)
		st := v.sty(pid)
		m := st.InsetMask
		hasT, hasR, hasB, hasL := m&1 != 0, m&2 != 0, m&4 != 0, m&8 != 0
		var offX, offY float32
		var mainAl, crossAl Align
		if p := hdr.Parent; p != 0 && int(p) < v.nodeLen() {
			_, _, pwx, pwy, _, _, _, _ := v.resolveAncestorFrame(p, vpW, vpH)
			offX, offY = -pwx, -pwy
			pSt := v.sty(p)
			mainAl, crossAl = pSt.MainAlign, pSt.CrossAlign
		}
		b := v.box(pid)
		nx, ny := b.Rect[0], b.Rect[1]
		rtl := v.effectiveDir(pid) == DirRTL
		if hasL {
			nx = offX + st.Inset.Left
		} else if hasR {
			nx = offX + vpW - st.Inset.Right - b.Rect[2]
		} else if hdr.Flags&nodeFlagExplicitPos == 0 {
			axH := mainAl
			if st.HasAlignSelf {
				axH = st.AlignSelf
			}
			nx = offX + crossAlignOffset(flipRTLAlign(axH, rtl), b.Rect[2], vpW)
		}
		if hasT {
			ny = offY + st.Inset.Top
		} else if hasB {
			ny = offY + vpH - st.Inset.Bottom - b.Rect[3]
		} else if hdr.Flags&nodeFlagExplicitPos == 0 {
			axV := crossAl
			if st.HasAlignSelf {
				axV = st.AlignSelf
			}
			ny = offY + crossAlignOffset(axV, b.Rect[3], vpH)
		}
		oldAbsX, oldAbsY := b.AbsX, b.AbsY
		changedRect := b.Rect[0] != nx || b.Rect[1] != ny
		b.Rect[0], b.Rect[1] = nx, ny
		v.updateNodeSubtreeAbsAndVisible(pid, vpW, vpH)
		if changedRect || b.AbsX != oldAbsX || b.AbsY != oldAbsY {
			moved = true
		}
	}
	return moved
}

func computeAnchorWorldPos(side AnchorSide, align AnchorAlign, tx, ty, tw, th, aw, ah, off, crossOff float32, rtl bool) (wx, wy float32) {
	switch side {
	case AnchorTop:
		wy = ty - ah - off
	case AnchorLeft:
		wx = tx - aw - off
	case AnchorRight:
		wx = tx + tw + off
	default:
		wy = ty + th + off
	}
	if side == AnchorLeft || side == AnchorRight {
		switch align {
		case AnchorCenter:
			wy = ty + (th-ah)*0.5 + crossOff
		case AnchorEnd:
			wy = ty + th - ah + crossOff
		default:
			wy = ty + crossOff
		}
		return wx, wy
	}
	effAlign, effCross := align, crossOff
	if rtl {
		effCross = -crossOff
		if align == AnchorStart {
			effAlign = AnchorEnd
		} else if align == AnchorEnd {
			effAlign = AnchorStart
		}
	}
	switch effAlign {
	case AnchorCenter:
		wx = tx + (tw-aw)*0.5 + effCross
	case AnchorEnd:
		wx = tx + tw - aw + effCross
	default:
		wx = tx + effCross
	}
	return wx, wy
}

func anchorAxisOverflow(side AnchorSide, wx, wy, aw, ah, m, vpW, vpH float32) float32 {
	if side == AnchorLeft || side == AnchorRight {
		return max((wx+aw)-(vpW-m), 0) + max(m-wx, 0)
	}
	return max((wy+ah)-(vpH-m), 0) + max(m-wy, 0)
}

func oppositeAnchorSide(side AnchorSide) AnchorSide {
	if side == AnchorBottom {
		return AnchorTop
	}
	if side == AnchorTop {
		return AnchorBottom
	}
	if side == AnchorLeft {
		return AnchorRight
	}
	if side == AnchorRight {
		return AnchorLeft
	}
	return AnchorTop
}

func (v *Root) nodeWorldOrigin(id NodeID) (wx, wy float32) {
	var bank *rt.ChannelBank
	if v.surf != nil {
		bank = v.surf.ChannelBank()
	}
	for cur := id; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		hdr := v.hdr(cur)
		if hdr.SparseMask&sparseSticky != 0 {
			sdx, sdy := v.stickyLiveOffset(cur, bank)
			wx, wy = wx+sdx, wy+sdy
		}
		if hdr.Flags&nodeFlagPortal != 0 {
			wx += v.box(cur).AbsX
			wy += v.box(cur).AbsY
			return wx, wy
		}
		wx += v.box(cur).Rect[0]
		wy += v.box(cur).Rect[1]
		if p := hdr.Parent; p != 0 && int(p) < v.nodeLen() && v.sty(p).HasScroll {
			sx, sy := v.liveScrollOffset(p, bank)
			wx, wy = wx-sx, wy-sy
		}
	}
	return wx, wy
}

func (v *Root) nodeTransformedWorldRectFromAbs(id NodeID, cur geom.RectF) geom.RectF {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return geom.RectF{}
	}
	var bank *rt.ChannelBank
	if v.surf != nil {
		bank = v.surf.ChannelBank()
	}
	cur = v.applyDevNodeLocalTransform(id, cur, bank)
	sdx, sdy := v.stickyLiveOffset(id, bank)
	cur.X += float64(sdx)
	cur.Y += float64(sdy)
	if v.hdr(id).Flags&nodeFlagPortal == 0 {
		for anc := v.hdr(id).Parent; anc != 0 && int(anc) < v.nodeLen() && v.hdr(anc).isAlive(); anc = v.hdr(anc).Parent {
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
			cur = v.applyDevNodeLocalTransform(anc, cur, bank)
			adx, ady := v.stickyLiveOffset(anc, bank)
			cur.X += float64(adx)
			cur.Y += float64(ady)
			if v.hdr(anc).Flags&nodeFlagPortal != 0 {
				break
			}
		}
	}
	return cur
}

func (v *Root) nodeTransformedWorldRect(id NodeID) geom.RectF {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return geom.RectF{}
	}
	box := v.box(id)
	return v.nodeTransformedWorldRectFromAbs(id, geom.RectF{
		X: float64(box.AbsX),
		Y: float64(box.AbsY),
		W: float64(box.Rect[2]),
		H: float64(box.Rect[3]),
	})
}

func (v *Root) nodeSurfaceBounds(id NodeID) geom.RectF {
	return v.nodeTransformedWorldRect(id)
}

func (v *Root) nodeContentSurfaceBounds(id NodeID) geom.RectF {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return geom.RectF{}
	}
	b := v.box(id)
	insets := v.nodeContentInsets(id, v.effectiveDir(id) == DirRTL)
	return v.nodeTransformedWorldRectFromAbs(id, geom.RectF{
		X: float64(b.AbsX + insets.Left),
		Y: float64(b.AbsY + insets.Top),
		W: max(float64(b.Rect[2]-insets.Left-insets.Right), 0),
		H: max(float64(b.Rect[3]-insets.Top-insets.Bottom), 0),
	})
}

func (v *Root) sortedAnchorIDs(buf []NodeID) []NodeID {
	ids := buf[:0]
	for aid := range v.anchors {
		if aid != 0 && int(aid) < v.nodeLen() && v.hdr(aid).isAlive() &&
			v.hdr(aid).Flags&nodeFlagCollapsed == 0 {
			ids = append(ids, aid)
		}
	}
	if len(ids) <= 1 {
		return ids
	}
	slices.Sort(ids)
	// Topologically order chained anchors (e.g. popover -> submenu) so a parent
	// anchored portal always resolves before any portal anchored to a node inside it.
	for pass := 0; pass < len(ids); pass++ {
		swapped := false
		for i := 0; i < len(ids); i++ {
			anc := v.anchors[ids[i]]
			if anc.target == nil {
				continue
			}
			tid := anc.target.nodeID()
			if tid == 0 {
				continue
			}
			for j := i + 1; j < len(ids); j++ {
				if v.isDescendantOrEqual(tid, ids[j]) {
					ids[i], ids[j] = ids[j], ids[i]
					swapped = true
					break
				}
			}
		}
		if !swapped {
			break
		}
	}
	return ids
}

func (v *Root) resolveAnchors(vpW, vpH float32) bool {
	if len(v.anchors) == 0 {
		return false
	}
	var idBuf [8]NodeID
	ids := v.sortedAnchorIDs(idBuf[:0])
	moved := false
	for _, aid := range ids {
		anc := v.anchors[aid]
		if anc.target == nil {
			continue
		}
		tid := anc.target.nodeID()
		if tid == 0 || int(tid) >= v.nodeLen() || !v.hdr(tid).isAlive() || v.hdr(tid).Flags&nodeFlagCollapsed != 0 {
			continue
		}
		v.realizeDeferredAncestors(tid)
		tr := v.nodeTransformedWorldRect(tid)
		tx, ty, tw, th := float32(tr.X), float32(tr.Y), float32(tr.W), float32(tr.H)
		aw, ah := v.box(aid).Rect[2], v.box(aid).Rect[3]
		rtl := v.effectiveDir(aid) == DirRTL
		if !rtl && v.hdr(aid).Dir == DirAuto && v.hdr(aid).Flags&nodeFlagPortal != 0 {
			rtl = v.effectiveDir(tid) == DirRTL
		}
		wx, wy := computeAnchorWorldPos(anc.opts.Side, anc.opts.Align, tx, ty, tw, th, aw, ah, anc.opts.Offset, anc.opts.CrossOffset, rtl)
		m := max(anc.opts.Margin, 0)
		if !anc.opts.NoFlip {
			if over := anchorAxisOverflow(anc.opts.Side, wx, wy, aw, ah, m, vpW, vpH); over > 0 {
				opp := oppositeAnchorSide(anc.opts.Side)
				ox, oy := computeAnchorWorldPos(opp, anc.opts.Align, tx, ty, tw, th, aw, ah, anc.opts.Offset, anc.opts.CrossOffset, rtl)
				if anchorAxisOverflow(opp, ox, oy, aw, ah, m, vpW, vpH) < over {
					wx, wy = ox, oy
				}
			}
		}
		if !anc.opts.NoClamp {
			wx = min(max(wx, m), max(vpW-m-aw, m))
			wy = min(max(wy, m), max(vpH-m-ah, m))
		}
		var px0, py0 float32
		if p := v.hdr(aid).Parent; p != 0 {
			_, _, px0, py0, _, _, _, _ = v.resolveAncestorFrame(p, vpW, vpH)
		}
		nx, ny := wx-px0, wy-py0
		ab := v.box(aid)
		if !v.hasEmittedOnce || ab.Rect[0] != nx || ab.Rect[1] != ny || ab.AbsX != wx || ab.AbsY != wy {
			ab.Rect[0], ab.Rect[1] = nx, ny
			v.updateNodeSubtreeAbsAndVisible(aid, vpW, vpH)
			moved = true
		}
	}
	return moved
}

func (v *Root) syncAnchoredPortals() bool {
	if v == nil || !v.hasEmittedOnce || len(v.anchors) == 0 {
		return false
	}
	vpW, vpH := float32(v.lastResizeVP.W), float32(v.lastResizeVP.H)
	if v.surf != nil {
		if vp := v.surf.DIPViewport(); vp.W > 0 && vp.H > 0 {
			vpW, vpH = float32(vp.W), float32(vp.H)
		}
	}
	moved := v.resolveAnchors(vpW, vpH)
	if moved && len(v.portals) > 0 {
		if v.resolvePortalFloats(vpW, vpH) {
			v.resolveAnchors(vpW, vpH)
		}
	}
	return moved
}
