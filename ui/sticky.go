package ui

import "ekesti.dev/etch/internal/rt"

func (v *Root) nodeBorderInsets(id NodeID) Edge {
	var e Edge
	if v.vis(id).HasBorder {
		if b, ok := v.borders[id]; ok && b.active() {
			if f := borderInwardFactor(b.Position); f > 0 {
				if b.Sides != ([4]float32{}) {
					e.Top = max(b.Sides[0], 0) * f
					e.Right = max(b.Sides[1], 0) * f
					e.Bottom = max(b.Sides[2], 0) * f
					e.Left = max(b.Sides[3], 0) * f
				} else if b.Width > 0 {
					w := b.Width * f
					e.Top, e.Right, e.Bottom, e.Left = w, w, w, w
				}
			}
		}
	}
	return e
}

func (v *Root) refreshStickyAncestors() {
	if v == nil {
		return
	}
	if len(v.stickies) == 0 {
		if len(v.stickyAncestors) > 0 {
			clear(v.stickyAncestors)
		}
		return
	}
	if v.stickyAncestors == nil {
		v.stickyAncestors = make(map[NodeID]struct{}, len(v.stickies)*4)
	} else {
		clear(v.stickyAncestors)
	}
	for sid := range v.stickies {
		if sid == 0 || int(sid) >= v.nodeLen() {
			continue
		}
		sh := v.hdr(sid)
		if !sh.isAlive() || sh.Flags&nodeFlagCollapsed != 0 {
			continue
		}
		for cur := sid; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
			v.stickyAncestors[cur] = struct{}{}
			if cur != sid && v.sty(cur).HasScroll {
				break
			}
			if v.hdr(cur).Flags&nodeFlagPortal != 0 {
				break
			}
		}
	}
}

func (v *Root) hasStickyInSubtree(id NodeID) bool {
	if v == nil || len(v.stickyAncestors) == 0 {
		return false
	}
	_, ok := v.stickyAncestors[id]
	return ok
}

func (v *Root) resolveStickyClamp(id NodeID, st StickyOpts) (
	scrollID NodeID,
	hasX bool, offX, minDX, maxDX float32,
	hasY bool, offY, minDY, maxDY float32,
) {
	if (!st.PinTop && !st.PinBottom && !st.PinLeft && !st.PinRight) || id == 0 || int(id) >= v.nodeLen() {
		return 0, false, 0, 0, 0, false, 0, 0, 0
	}
	var relX, relY float32
	for cur := id; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		if cur != id && v.sty(cur).HasScroll {
			scrollID = cur
			break
		}
		relX += v.box(cur).Rect[0]
		relY += v.box(cur).Rect[1]
		if v.hdr(cur).Flags&nodeFlagPortal != 0 {
			break
		}
	}
	if scrollID == 0 {
		return 0, false, 0, 0, 0, false, 0, 0, 0
	}
	parent := v.hdr(id).Parent
	for parent != 0 && parent != scrollID && int(parent) < v.nodeLen() {
		ph := v.hdr(parent)
		ps := v.sty(parent)
		if ph.Kind == nodeScope && ps.W.Kind() == SizeAuto && ps.H.Kind() == SizeAuto &&
			ps.Pad == (Edge{}) && !v.vis(parent).HasBorder && !ps.HasScroll && !ps.HasCustom &&
			!hasSizeLimits(ps) && ph.Flags&(nodeFlagPortal|nodeFlagAnchor|nodeFlagFloat) == 0 {
			parent = ph.Parent
			continue
		}
		break
	}
	if parent == 0 {
		parent = scrollID
	}
	sBorder := v.nodeBorderInsets(scrollID)
	vpX0, vpY0 := sBorder.Left, sBorder.Top
	vpW := max(v.box(scrollID).Rect[2]-sBorder.Left-sBorder.Right, 0)
	vpH := max(v.box(scrollID).Rect[3]-sBorder.Top-sBorder.Bottom, 0)

	var secX, secY, secW, secH float32
	if parent == scrollID {
		sIns := v.nodeContentInsets(scrollID, v.effectiveDir(scrollID) == DirRTL)
		rawW := max(v.box(scrollID).ContentW, v.box(scrollID).Rect[2])
		rawH := max(v.box(scrollID).ContentH, v.box(scrollID).Rect[3])
		secX, secY = sIns.Left, sIns.Top
		secW = max(rawW-sIns.Left-sIns.Right, 0)
		secH = max(rawH-sIns.Top-sIns.Bottom, 0)
	} else {
		var secRelX, secRelY float32
		for cur := parent; cur != 0 && cur != scrollID && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
			secRelX += v.box(cur).Rect[0]
			secRelY += v.box(cur).Rect[1]
		}
		pIns := v.nodeContentInsets(parent, v.effectiveDir(parent) == DirRTL)
		secX, secY = secRelX+pIns.Left, secRelY+pIns.Top
		secW = max(v.box(parent).Rect[2]-pIns.Left-pIns.Right, 0)
		secH = max(v.box(parent).Rect[3]-pIns.Top-pIns.Bottom, 0)
	}
	nw, nh := v.box(id).Rect[2], v.box(id).Rect[3]
	if st.PinTop {
		hasY = true
		offY = vpY0 + st.Top - relY
		minDY = 0
		maxDY = max(secY+secH-nh-relY, 0)
	} else if st.PinBottom {
		hasY = true
		offY = vpY0 + vpH - st.Bottom - nh - relY
		minDY = min(secY-relY, 0)
		maxDY = 0
	}
	if st.PinLeft {
		hasX = true
		offX = vpX0 + st.Left - relX
		minDX = 0
		maxDX = max(secX+secW-nw-relX, 0)
	} else if st.PinRight {
		hasX = true
		offX = vpX0 + vpW - st.Right - nw - relX
		minDX = min(secX-relX, 0)
		maxDX = 0
	}
	return scrollID, hasX, offX, minDX, maxDX, hasY, offY, minDY, maxDY
}

func (v *Root) stickyLiveOffset(id NodeID, bank *rt.ChannelBank) (dx, dy float32) {
	if id == 0 || int(id) >= v.nodeLen() || v.hdr(id).SparseMask&sparseSticky == 0 {
		return 0, 0
	}
	st, ok := v.stickies[id]
	if !ok {
		return 0, 0
	}
	scrollID, hasX, offX, minDX, maxDX, hasY, offY, minDY, maxDY := v.resolveStickyClamp(id, st)
	if scrollID == 0 || (!hasX && !hasY) {
		return 0, 0
	}
	sx, sy := v.scrollOffsetForLayout(scrollID)
	if sn := v.scrolls[scrollID]; sn != nil && bank != nil {
		if sn.chX.Valid() {
			if val, okV := bank.Value(sn.chX); okV {
				sx = val
			}
		}
		if sn.chY.Valid() {
			if val, okV := bank.Value(sn.chY); okV {
				sy = val
			}
		}
	}
	if hasX {
		dx = min(max(sx+offX, minDX), maxDX)
	}
	if hasY {
		dy = min(max(sy+offY, minDY), maxDY)
	}
	return dx, dy
}
