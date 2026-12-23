package ui

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
)

func (v *Root) layoutAll() {
	if v == nil || v.rootNode == 0 || int(v.rootNode) >= v.nodeLen() || !v.hdr(v.rootNode).isAlive() {
		return
	}
	var w, h float32 = 800, 600
	if v.surf != nil {
		vp := v.surf.DIPViewport()
		w, h = float32(vp.W), float32(vp.H)
	} else if v.lastResizeVP.W > 0 && v.lastResizeVP.H > 0 {
		w, h = float32(v.lastResizeVP.W), float32(v.lastResizeVP.H)
	}
	w, h = max(w, 1), max(h, 1)
	rootRTL := v.surf != nil && v.surf.Env().RightToLeft

	v.layoutGen++
	if v.layoutGen == 0 {
		v.layoutGen = 1
	}
	v.refreshStickyAncestors()

	vpChanged := v.viewportResized || v.lastResizeVP.W != float64(w) || v.lastResizeVP.H != float64(h)
	ts := v.textScale()
	tsChanged := ts != v.lastTextScale

	for sid, sn := range v.scrolls {
		if !v.nodeAlive(sid) {
			continue
		}
		if v.scrollOverscanDirty(sid, sn) {
			v.markNodeDirty(sid, nodeDirtyLayout)
		} else if sn != nil && sn.state != nil && sn.state.hasPend.Load() {
			v.markNodeDirty(sid, nodeDirtyLayout)
			v.nonScopeLayoutDirty = true
		}
	}

	if !vpChanged && !tsChanged && v.hdr(v.rootNode).Dirty&nodeDirtyAnyLayout == 0 &&
		len(v.rebuiltScopes) == 0 {
		v.finishLayoutPass(w, h)
		return
	}

	if !vpChanged && !tsChanged && !v.nonScopeLayoutDirty && v.hdr(v.rootNode).Dirty&(nodeDirtyBuild|nodeDirtyLayout) == 0 {
		if len(v.rebuiltScopes) > 0 && v.tryScopeLocalRelayout(w, h) {
			v.finishLayoutPass(w, h)
			return
		}
	}

	if tsChanged {
		v.lastTextScale = ts
		v.invalidateTextCaches()
	}
	if vpChanged {
		v.lastResizeVP = geom.RectF{W: float64(w), H: float64(h)}
		v.viewportResized = true
	}

	v.clearDirtyCaches(v.rootNode)
	if v.layoutScratchHint > cap(v.layoutChildScratch) {
		v.layoutChildScratch = make([]layoutChildItem, 0, v.layoutScratchHint)
	}
	ovX, ovY := max(w, 512), max(h, 512)
	v.deferClipActive = true
	v.deferWinLeft = -ovX
	v.deferWinRight = w + ovX
	v.deferWinTop = -ovY
	v.deferWinBot = h + ovY
	v.deferScrollNode = 0
	v.layoutNodeAt(v.rootNode, 0, 0, w, h, true, true, true, rootRTL)
	v.deferClipActive = false
	v.walkAbsAndVisible(v.rootNode, 0, 0, 0, 0, 0, 0, w, h, w, h)
	v.resolvePortalsAndAnchors(w, h)
	v.refreshOnLayoutNodes()
	v.needsLayout.Store(false)
	v.nonScopeLayoutDirty = false
	v.rebuiltScopes = v.rebuiltScopes[:0]
}

func (v *Root) finishLayoutPass(w, h float32) {
	v.resolvePortalsAndAnchors(w, h)
	v.refreshOnLayoutNodes()
	v.needsLayout.Store(false)
	v.nonScopeLayoutDirty = false
	v.rebuiltScopes = v.rebuiltScopes[:0]
}

func (v *Root) clearDirtyCaches(id NodeID) {
	if id == 0 || int(id) >= v.nodeLen() || v.hdr(id).Dirty&nodeDirtyAnyLayout == 0 {
		return
	}
	c := v.cache(id)
	c.flags = 0
	c.arrFlags = 0
	v.hdr(id).Dirty |= nodeDirtyCacheCleared
	for ch := v.hdr(id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		v.clearDirtyCaches(ch)
	}
}

func (v *Root) invalidateTextCaches() {
	for i := 1; i < v.nodeLen(); i++ {
		if id := NodeID(i); v.hdr(id).isAlive() && v.hdr(id).TextIdx != 0 {
			tx := v.textSlot(v.hdr(id).TextIdx)
			tx.dirty = true
			tx.layout = nil
			tx.doc = nil
			tx.hasArrangedW = false
			for j := range tx.docBands {
				tx.docBands[j].valid = false
				tx.docBands[j].bandHash = 0
			}
			v.markNodeDirty(id, nodeDirtyLayout|nodeDirtySubtreeEmit)
		}
	}
}

func (v *Root) nodeDepth(id NodeID) int {
	d := 0
	for p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		d++
	}
	return d
}

func sortByViewDepth[T any](v *Root, items []T, depthOf func(*Root, T) int) {
	if len(items) < 2 {
		return
	}
	var stack [32]int
	depths := stack[:0]
	if len(items) > len(stack) {
		depths = make([]int, 0, len(items))
	}
	for _, it := range items {
		depths = append(depths, depthOf(v, it))
	}
	for i := 1; i < len(items); i++ {
		cur, curD := items[i], depths[i]
		j := i - 1
		for j >= 0 && depths[j] > curD {
			items[j+1] = items[j]
			depths[j+1] = depths[j]
			j--
		}
		items[j+1] = cur
		depths[j+1] = curD
	}
}

func (v *Root) sortNodesByDepth(ids []NodeID) {
	sortByViewDepth(v, ids, (*Root).nodeDepth)
}

type deferWindowState struct {
	active     bool
	left, top  float32
	right, bot float32
	scrollNode NodeID
}

func (v *Root) saveDeferWindow() deferWindowState {
	return deferWindowState{
		active:     v.deferClipActive,
		left:       v.deferWinLeft,
		top:        v.deferWinTop,
		right:      v.deferWinRight,
		bot:        v.deferWinBot,
		scrollNode: v.deferScrollNode,
	}
}

func (v *Root) restoreDeferWindow(s deferWindowState) {
	v.deferClipActive = s.active
	v.deferWinLeft, v.deferWinTop, v.deferWinRight, v.deferWinBot = s.left, s.top, s.right, s.bot
	v.deferScrollNode = s.scrollNode
}

func (v *Root) shiftDeferWindow(dx, dy float32) {
	v.deferWinLeft -= dx
	v.deferWinRight -= dx
	v.deferWinTop -= dy
	v.deferWinBot -= dy
}

func overscanAxisWindow(s, ext float32) (lo, hi, ov float32) {
	ov = max(ext*2, 1024)
	return s - ov, s + ext + ov, ov
}

func axisOverscanDirty(s, lastS, ov float32) bool {
	return ov > 0 && math.Abs(float64(s-lastS)) > float64(ov*0.25)
}

func (v *Root) scrollOverscanDirty(sid NodeID, sn *scrollNodeState) bool {
	if sn == nil || !sn.hasDeferred {
		return false
	}
	sx, sy := v.scrollOffsetForLayout(sid)
	return axisOverscanDirty(sx, sn.lastLayoutScrollX, sn.lastOverscanX) ||
		axisOverscanDirty(sy, sn.lastLayoutScrollY, sn.lastOverscan)
}

func (v *Root) setScrollDeferAxis(id NodeID, sn *scrollNodeState, horizontal bool, s, ext float32) {
	if ext <= 0 {
		return
	}
	lo, hi, ov := overscanAxisWindow(s, ext)
	v.deferClipActive = true
	v.deferScrollNode = id
	if horizontal {
		v.deferWinLeft, v.deferWinRight = lo, hi
		if sn != nil {
			sn.lastLayoutScrollX, sn.lastOverscanX = s, ov
		}
	} else {
		v.deferWinTop, v.deferWinBot = lo, hi
		if sn != nil {
			sn.lastLayoutScrollY, sn.lastOverscan = s, ov
		}
	}
}

func (v *Root) computeDeferWindowForNode(id NodeID, vpW, vpH float32) deferWindowState {
	if v == nil {
		return deferWindowState{}
	}
	var chainBuf [32]NodeID
	chain := chainBuf[:0]
	for cur := v.hdr(id).Parent; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		chain = append(chain, cur)
	}
	ovX, ovY := max(vpW*2, 1024), max(vpH*2, 1024)
	win := deferWindowState{active: true, left: -ovX, top: -ovY, right: vpW + ovX, bot: vpH + ovY}
	for i := len(chain) - 1; i >= 0; i-- {
		anc := chain[i]
		hdr, box := v.hdr(anc), v.box(anc)
		if hdr.Flags&(nodeFlagPortal|nodeFlagFloat) != 0 || hdr.SparseMask&sparseSticky != 0 || v.vis(anc).HasTransform {
			win.active = false
		}
		win.left -= box.Rect[0]
		win.right -= box.Rect[0]
		win.top -= box.Rect[1]
		win.bot -= box.Rect[1]
		if v.sty(anc).HasScroll && (box.Rect[2] > 0 || box.Rect[3] > 0) {
			sx, sy := v.scrollOffsetForLayout(anc)
			var axes ScrollAxes
			if sn := v.scrolls[anc]; sn != nil {
				axes = sn.opts.Axes
			}
			if axes == ScrollNone {
				axes = ScrollVertical
			}
			if !win.active {
				win.left, win.right = -1e6, 1e6
				win.top, win.bot = -1e6, 1e6
			}
			win.active, win.scrollNode = true, anc
			if axes&ScrollHorizontal != 0 && box.Rect[2] > 0 {
				win.left, win.right, _ = overscanAxisWindow(sx, box.Rect[2])
			}
			if axes&ScrollVertical != 0 && box.Rect[3] > 0 {
				win.top, win.bot, _ = overscanAxisWindow(sy, box.Rect[3])
			}
		}
	}
	r := v.box(id).Rect
	win.left -= r[0]
	win.top -= r[1]
	win.right -= r[0]
	win.bot -= r[1]
	return win
}

func (v *Root) relayoutLocalSubtree(bid NodeID, vpW, vpH float32, allowFixed bool) bool {
	if v.hdr(bid).Dirty&(nodeDirtyBuild|nodeDirtyLayout) != 0 && v.hdr(bid).Kind != nodeScope {
		return false
	}
	oldRect := v.box(bid).Rect
	oldBaseline := v.box(bid).Baseline
	c, st := v.cache(bid), v.sty(bid)
	var availW, availH float32
	var fw, fh, rtl bool
	if c.arrFlags&memoValid != 0 {
		availW, availH, fw, fh, rtl = c.arrAvailW, c.arrAvailH, c.arrFlags&memoForceW != 0, c.arrFlags&memoForceH != 0, c.arrFlags&memoRTL != 0
		if v.hdr(bid).Kind == nodeScope {
			scID := v.hdr(bid).OwnedScope
			if scID == 0 || int(scID) >= len(v.scopes) || !v.scopes[scID].relayoutSigValid {
				return false
			}
			ss := &v.scopes[scID]
			if v.isTransparentEmptyScope(bid) != ss.relayoutEmpty || v.isEffectiveFloat(bid) != ss.relayoutFloat {
				return false
			}
			effW, effH := v.effectiveAxis(bid, 0), v.effectiveAxis(bid, 1)
			if effW != ss.relayoutEffW || effH != ss.relayoutEffH {
				return false
			}
			if fw && effW.Kind() != SizeFill && !(effW.Kind() == SizeFixed && effW.Value() == availW) {
				return false
			}
			if fh && effH.Kind() != SizeFill && !(effH.Kind() == SizeFixed && effH.Value() == availH) {
				return false
			}
		}
	} else if allowFixed && st.W.Kind() == SizeFixed && st.H.Kind() == SizeFixed && st.Aspect == 0 &&
		(st.W.Value() == 0 || oldRect[2] > 0) && (st.H.Value() == 0 || oldRect[3] > 0) {
		availW, availH, fw, fh, rtl = oldRect[2], oldRect[3], true, true, v.parentRTL(bid)
	} else {
		return false
	}
	v.clearDirtyCaches(bid)
	prev := v.saveDeferWindow()
	v.restoreDeferWindow(v.computeDeferWindowForNode(bid, vpW, vpH))
	v.layoutNodeAt(bid, oldRect[0], oldRect[1], availW, availH, fw, fh, false, rtl)
	v.restoreDeferWindow(prev)
	newRect := v.box(bid).Rect
	v.box(bid).Rect[0], v.box(bid).Rect[1] = oldRect[0], oldRect[1]
	if newRect[2] != oldRect[2] || newRect[3] != oldRect[3] || v.box(bid).Baseline != oldBaseline {
		v.hdr(bid).Dirty |= nodeDirtyLayout
		c = v.cache(bid)
		c.flags, c.arrFlags = 0, 0
		for p := v.hdr(bid).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
			v.hdr(p).Dirty |= nodeDirtySubtreeLayout
		}
		return false
	}
	v.updateNodeSubtreeAbsAndVisible(bid, vpW, vpH)
	return true
}

func (v *Root) clearCleanSubtreeLayoutUp(id NodeID) {
	for p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		ph := v.hdr(p)
		if !ph.isAlive() || ph.Dirty&nodeDirtySubtreeLayout == 0 {
			break
		}
		dirtyChild := false
		for ch := ph.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			if v.hdr(ch).isAlive() && v.hdr(ch).Dirty&nodeDirtyAnyLayout != 0 {
				dirtyChild = true
				break
			}
		}
		if dirtyChild {
			break
		}
		ph.Dirty &^= nodeDirtySubtreeLayout
	}
}

func (v *Root) tryLocalRelayoutNodes(nodes []NodeID, vpW, vpH float32, allowFixed, clearUp bool) bool {
	v.sortNodesByDepth(nodes)
	for _, id := range nodes {
		if id == 0 || int(id) >= v.nodeLen() {
			continue
		}
		h := v.hdr(id)
		if !h.isAlive() || h.Dirty&nodeDirtyAnyLayout == 0 {
			continue
		}
		if !v.relayoutLocalSubtree(id, vpW, vpH, allowFixed) {
			return false
		}
		if clearUp {
			v.clearCleanSubtreeLayoutUp(id)
		}
	}
	return true
}

func (v *Root) tryScopeLocalRelayout(vpW, vpH float32) bool {
	var buf [16]NodeID
	nodes := buf[:0]
	for _, scID := range v.rebuiltScopes {
		if int(scID) >= len(v.scopes) || !v.scopes[scID].alive {
			return false
		}
		sid := v.scopes[scID].node
		if sid == 0 || sid == v.rootNode || !v.nodeAlive(sid) {
			return false
		}
		if v.hdr(sid).Dirty&nodeDirtyAnyLayout == 0 {
			continue
		}
		if v.cache(sid).arrFlags&memoValid == 0 {
			return false
		}
		nodes = append(nodes, sid)
	}
	if len(nodes) == 0 {
		return true
	}
	return v.tryLocalRelayoutNodes(nodes, vpW, vpH, false, true)
}

func (v *Root) storeMeasureCache(id NodeID, availW, availH, outW, outH, baseline float32, flags uint8) {
	c := v.cache(id)
	c.availW, c.availH, c.outW, c.outH, c.baseline, c.flags = availW, availH, outW, outH, baseline, flags
}

func (v *Root) isEmitNoopSpacer(id NodeID) bool {
	hdr := v.hdr(id)
	return (hdr.Kind == nodeBox || hdr.Kind == nodeSpacer) && hdr.FirstChild == 0 &&
		hdr.Flags&(nodeFlagAnchor|nodeFlagAccess|nodeFlagPortal) == 0 &&
		hdr.TextIdx == 0 && v.draws[id] == nil && v.images[id] == nil && v.svgs[id] == nil &&
		v.nodeHasNoChrome(id, v.sty(id), v.vis(id), hdr)
}

func (v *Root) setNodeRectLayout(id NodeID, x, y, w, h float32) {
	old := v.box(id).Rect
	if v.hasEmittedOnce && (old[2] != w || old[3] != h) && !v.isEmitNoopSpacer(id) {
		v.propagateEmitDirtyUp(id)
		v.trackNodeEmitDirty(id, false)
	}
	v.box(id).Rect = [4]float32{x, y, w, h}
}
