package ui

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) configureScrollChannel(ch rt.ChannelID, maxOff, vp, snapInt float32, snapPts []float32, opts ScrollOpts) {
	if ch.Valid() {
		v.surf.ConfigureScroll(ch, scrollSpecForAxis(maxOff, vp, snapInt, snapPts, opts))
	}
}

func (v *Root) syncScrollLayoutExtents(id NodeID, contentW, contentH, vpW, vpH float32) {
	sn := v.scrolls[id]
	if sn == nil {
		return
	}
	axes := sn.opts.Axes
	if axes == ScrollNone {
		axes = ScrollVertical
	}
	maxX, maxY := max(contentW-vpW, 0), max(contentH-vpH, 0)
	if sn.state != nil {
		st := sn.state
		missingAxisCh := (axes&ScrollHorizontal != 0 && !sn.chX.Valid()) || (axes&ScrollVertical != 0 && !sn.chY.Valid())
		needInitCh := false
		if v.surf != nil && len(v.ctx.buildFrames) == 0 && missingAxisCh {
			st.mu.Lock()
			needInitCh = st.pendPos || st.pendDelta || st.ch[0].Valid() || st.ch[1].Valid() || st.offset[0] != 0 || st.offset[1] != 0
			st.mu.Unlock()
		}
		if needInitCh {
			ensureScrollNodeChannelsOnly(v, sn, axes)
		}
		st.mu.Lock()
		st.v, st.axes = v, axes
		maxChanged := st.max[0] != maxX || st.max[1] != maxY
		st.max[0], st.max[1] = maxX, maxY
		st.contentW, st.contentH = contentW, contentH
		st.viewportW, st.viewportH = vpW, vpH
		hasProg := st.progCh[0].Valid() || st.progCh[1].Valid()
		needNorm := hasProg && (maxChanged || !st.normCh[0].Valid() || !st.normCh[1].Valid())
		hasPos, hasAnim, p, pSpec, hasDlt, d := st.pendPos, st.pendAnim, st.pendP, st.pendSpec, st.pendDelta, st.pendD
		if len(v.ctx.buildFrames) == 0 && (sn.chX.Valid() || sn.chY.Valid() || v.surf == nil) {
			st.pendPos, st.pendAnim, st.pendDelta, st.pendD, st.pendSpec = false, false, false, [2]float32{}, SpringSpec{}
			st.hasPend.Store(false)
		} else {
			hasPos, hasDlt = false, false
		}
		st.mu.Unlock()
		if needNorm {
			st.ensureChannels(v, true)
		}
		if v.surf != nil {
			if axes&ScrollHorizontal != 0 {
				v.configureScrollChannel(sn.chX, maxX, vpW, sn.opts.SnapIntervalX, sn.opts.SnapPointsX, sn.opts)
			}
			if axes&ScrollVertical != 0 {
				v.configureScrollChannel(sn.chY, maxY, vpH, sn.opts.SnapIntervalY, sn.opts.SnapPointsY, sn.opts)
			}
			bank := v.surf.ChannelBank()
			chs := [2]rt.ChannelID{sn.chX, sn.chY}
			st.mu.Lock()
			for a := range 2 {
				if chs[a].Valid() {
					if val, ok := bank.Value(chs[a]); ok {
						st.offset[a] = val
					}
				}
			}
			st.mu.Unlock()
		} else {
			st.mu.Lock()
			st.offset[0] = min(max(st.offset[0], 0), maxX)
			st.offset[1] = min(max(st.offset[1], 0), maxY)
			st.mu.Unlock()
		}
		if hasPos {
			st.move(p[0], p[1], false, hasAnim, pSpec, false)
		}
		if hasDlt {
			st.move(d[0], d[1], true, false, SpringSpec{}, false)
		}
		return
	}
	if v.surf != nil {
		if axes&ScrollHorizontal != 0 {
			v.configureScrollChannel(sn.chX, maxX, vpW, sn.opts.SnapIntervalX, sn.opts.SnapPointsX, sn.opts)
		}
		if axes&ScrollVertical != 0 {
			v.configureScrollChannel(sn.chY, maxY, vpH, sn.opts.SnapIntervalY, sn.opts.SnapPointsY, sn.opts)
		}
	}
}

func (v *Root) scrollOffsetForLayout(id NodeID) (sx, sy float32) {
	sn := v.scrolls[id]
	if id == 0 || sn == nil {
		return 0, 0
	}
	if sn.state != nil {
		return sn.state.Offset()
	}
	if v.surf != nil && v.surf.ChannelBank() != nil && (sn.chX.Valid() || sn.chY.Valid()) {
		bank := v.surf.ChannelBank()
		if sn.chX.Valid() {
			sx, _ = bank.Value(sn.chX)
		}
		if sn.chY.Valid() {
			sy, _ = bank.Value(sn.chY)
		}
		return sx, sy
	}
	return sx, sy
}

func initialVPClipBounds(vpW, vpH float32) (clipX0, clipY0, clipX1, clipY1 float32) {
	if vpW > 0 {
		clipX1 = vpW
	} else {
		clipX0, clipX1 = -1e30, 1e30
	}
	if vpH > 0 {
		clipY1 = vpH
	} else {
		clipY0, clipY1 = -1e30, 1e30
	}
	return clipX0, clipY0, clipX1, clipY1
}

func (v *Root) resolveAncestorFrame(p NodeID, vpW, vpH float32) (pAbsX, pAbsY, pWorldX, pWorldY, clipX0, clipY0, clipX1, clipY1 float32) {
	clipX0, clipY0, clipX1, clipY1 = initialVPClipBounds(vpW, vpH)
	var chainBuf [32]NodeID
	chain := chainBuf[:0]
	for cur := p; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		chain = append(chain, cur)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		anc := chain[i]
		hdr, r := v.hdr(anc), v.box(anc).Rect
		if hdr.Flags&nodeFlagPortal != 0 {
			pAbsX, pAbsY = pWorldX+r[0], pWorldY+r[1]
			pWorldX, pWorldY = pAbsX, pAbsY
			clipX0, clipY0, clipX1, clipY1 = initialVPClipBounds(vpW, vpH)
		} else {
			pAbsX, pAbsY = pAbsX+r[0], pAbsY+r[1]
			pWorldX, pWorldY = pWorldX+r[0], pWorldY+r[1]
		}
		if hdr.SparseMask&sparseSticky != 0 {
			sdx, sdy := v.stickyLiveOffset(anc, nil)
			pWorldX, pWorldY = pWorldX+sdx, pWorldY+sdy
		}
		if hdr.ClipMode != ClipNone || v.sty(anc).HasScroll {
			clipX0, clipY0 = max(clipX0, pWorldX), max(clipY0, pWorldY)
			clipX1, clipY1 = min(clipX1, pWorldX+r[2]), min(clipY1, pWorldY+r[3])
		}
		if v.sty(anc).HasScroll {
			sx, sy := v.scrollOffsetForLayout(anc)
			pWorldX, pWorldY = pWorldX-sx, pWorldY-sy
		}
	}
	return pAbsX, pAbsY, pWorldX, pWorldY, clipX0, clipY0, clipX1, clipY1
}

func (v *Root) updateNodeSubtreeAbsAndVisible(id NodeID, vpW, vpH float32) {
	p := v.hdr(id).Parent
	if p == 0 {
		v.walkAbsAndVisible(id, 0, 0, 0, 0, 0, 0, vpW, vpH, vpW, vpH)
		return
	}
	pAbsX, pAbsY, pWorldX, pWorldY, clipX0, clipY0, clipX1, clipY1 := v.resolveAncestorFrame(p, vpW, vpH)
	v.walkAbsAndVisible(id, pAbsX, pAbsY, pWorldX, pWorldY, clipX0, clipY0, clipX1, clipY1, vpW, vpH)
}

func (v *Root) walkAbsAndVisible(id NodeID, pAbsX, pAbsY, pWorldX, pWorldY, clipX0, clipY0, clipX1, clipY1, vpW, vpH float32) {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return
	}
	hdr, box := v.hdr(id), v.box(id)
	r := box.Rect
	if hdr.Flags&(nodeFlagCollapsed|nodeFlagDeferredLayout) != 0 {
		box.AbsX, box.AbsY, box.Visible = pAbsX+r[0], pAbsY+r[1], geom.RectF{}
		return
	}
	absX, absY, worldX, worldY := pAbsX+r[0], pAbsY+r[1], pWorldX+r[0], pWorldY+r[1]
	if hdr.Flags&nodeFlagPortal != 0 {
		absX, absY = worldX, worldY
		clipX0, clipY0, clipX1, clipY1 = 0, 0, vpW, vpH
	}
	if v.hasEmittedOnce && (box.AbsX != absX || box.AbsY != absY) && !v.isEmitNoopSpacer(id) {
		hdr.Dirty |= nodeDirtyEmitSelf
		v.propagateEmitDirtyUp(id)
		if !v.orderEmitDirty && (!v.nonLeafEmitDirty || hdr.Parent == 0) {
			v.trackNodeEmitDirty(id, hdr.Parent == 0)
		}
	}
	box.AbsX, box.AbsY = absX, absY
	if hdr.SparseMask&sparseSticky != 0 {
		sdx, sdy := v.stickyLiveOffset(id, nil)
		worldX, worldY = worldX+sdx, worldY+sdy
	}

	vx0, vy0 := max(worldX, clipX0), max(worldY, clipY0)
	vx1, vy1 := min(worldX+r[2], clipX1), min(worldY+r[3], clipY1)
	if vx1 <= vx0 || vy1 <= vy0 {
		box.Visible = geom.RectF{}
	} else {
		box.Visible = geom.RectF{X: float64(vx0 - worldX), Y: float64(vy0 - worldY), W: float64(vx1 - vx0), H: float64(vy1 - vy0)}
	}
	if hdr.FirstChild == 0 {
		return
	}
	if hdr.ClipMode != ClipNone || v.sty(id).HasScroll {
		clipX0, clipY0, clipX1, clipY1 = vx0, vy0, vx1, vy1
	}
	if v.sty(id).HasScroll {
		sx, sy := v.scrollOffsetForLayout(id)
		worldX, worldY = worldX-sx, worldY-sy
	}
	for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		v.walkAbsAndVisible(ch, absX, absY, worldX, worldY, clipX0, clipY0, clipX1, clipY1, vpW, vpH)
	}
}

func (v *Root) computeNodeVisibleRect(id NodeID) geom.RectF {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return geom.RectF{}
	}
	if v.hdr(id).Flags&(nodeFlagCollapsed|nodeFlagDeferredLayout) != 0 {
		return geom.RectF{}
	}
	for p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		if !v.hdr(p).isAlive() || v.hdr(p).Flags&(nodeFlagCollapsed|nodeFlagDeferredLayout) != 0 {
			return geom.RectF{}
		}
	}
	var vpW, vpH float32
	if v.surf != nil {
		vp := v.surf.DIPViewport()
		vpW, vpH = float32(vp.W), float32(vp.H)
	}
	if vpW <= 0 || vpH <= 0 {
		vpW, vpH = float32(v.lastResizeVP.W), float32(v.lastResizeVP.H)
	}
	r := v.box(id).Rect
	var pWorldX, pWorldY float32
	clipX0, clipY0, clipX1, clipY1 := initialVPClipBounds(vpW, vpH)
	if v.hdr(id).Parent != 0 {
		if v.hdr(id).Flags&nodeFlagPortal != 0 {
			_, _, pWorldX, pWorldY, _, _, _, _ = v.resolveAncestorFrame(v.hdr(id).Parent, vpW, vpH)
		} else {
			_, _, pWorldX, pWorldY, clipX0, clipY0, clipX1, clipY1 = v.resolveAncestorFrame(v.hdr(id).Parent, vpW, vpH)
		}
	}
	worldX, worldY := pWorldX+r[0], pWorldY+r[1]
	if v.hdr(id).SparseMask&sparseSticky != 0 {
		sdx, sdy := v.stickyLiveOffset(id, nil)
		worldX, worldY = worldX+sdx, worldY+sdy
	}
	vx0, vy0 := max(worldX, clipX0), max(worldY, clipY0)
	vx1, vy1 := min(worldX+r[2], clipX1), min(worldY+r[3], clipY1)
	if vx1 <= vx0 || vy1 <= vy0 {
		return geom.RectF{}
	}
	return geom.RectF{X: float64(vx0 - worldX), Y: float64(vy0 - worldY), W: float64(vx1 - vx0), H: float64(vy1 - vy0)}
}

func (v *Root) realizeDeferredAncestors(id NodeID) {
	if v == nil || id == 0 || int(id) >= v.nodeLen() {
		return
	}
	var topDef NodeID
	for cur := id; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		if v.hdr(cur).Flags&nodeFlagDeferredLayout != 0 {
			topDef = cur
		}
	}
	if topDef == 0 {
		return
	}
	vpW, vpH := float32(800), float32(600)
	if v.surf != nil {
		vp := v.surf.DIPViewport()
		vpW, vpH = max(float32(vp.W), 1), max(float32(vp.H), 1)
	}
	prev := v.saveDeferWindow()
	v.deferClipActive = false
	if hdr := v.hdr(topDef); hdr.Kind == nodeScope && hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) && v.scopes[hdr.OwnedScope].forDeferred {
		v.realizeDeferredForScope(hdr.OwnedScope)
	}
	r := v.box(topDef).Rect
	v.clearDeferredLayoutFlag(topDef)
	v.layoutNodeAt(topDef, r[0], r[1], r[2], r[3], true, true, false, v.parentRTL(topDef))
	v.updateNodeSubtreeAbsAndVisible(topDef, vpW, vpH)
	v.restoreDeferWindow(prev)
}
