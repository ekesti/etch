package ui

import (
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
)

func (v *Root) hitTargetNode(reg hit.Region) NodeID { return v.resolveLiveNode(reg.NodeID, reg.Gen) }

func (v *Root) liveScrollOffset(id NodeID, bank *rt.ChannelBank) (sx, sy float32) {
	sx, sy = v.scrollOffsetForLayout(id)
	if sn := v.scrolls[id]; sn != nil && bank != nil {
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
	return sx, sy
}

func (v *Root) nodeLocalCoords(id NodeID, wx, wy float32) (float32, float32) {
	if v.surf != nil && id != 0 && v.nodeAlive(id) {
		if lx, ly, ok := v.surf.WorldToLocalNode(uint64(id), float64(wx), float64(wy)); ok {
			return float32(lx), float32(ly)
		}
		bank := v.surf.ChannelBank()
		var dx, dy float32
		for cur := id; cur != 0 && v.nodeAlive(cur); {
			if cur != id {
				if alx, aly, ok := v.surf.WorldToLocalNode(uint64(cur), float64(wx), float64(wy)); ok {
					return float32(alx) - dx, float32(aly) - dy
				}
			}
			hdr := v.hdr(cur)
			if v.vis(cur).HasTransform || hdr.Flags&nodeFlagPortal != 0 {
				break
			}
			dx += v.box(cur).Rect[0]
			dy += v.box(cur).Rect[1]
			if hdr.SparseMask&sparseSticky != 0 {
				sdx, sdy := v.stickyLiveOffset(cur, bank)
				dx += sdx
				dy += sdy
			}
			p := hdr.Parent
			if p != 0 && v.nodeAlive(p) && v.sty(p).HasScroll {
				sx, sy := v.liveScrollOffset(p, bank)
				dx -= sx
				dy -= sy
			}
			cur = p
		}
	}
	ox, oy := v.nodeWorldOrigin(id)
	return wx - ox, wy - oy
}

func (v *Root) fireHoverDiff(prev, next []NodeID, src HoverSource, ev input.SurfaceEvent, hitID NodeID) bool {
	ie, slot := v.borrowInputEvent()
	defer v.releaseInputEvent(slot)
	v.fillInputEventBase(ie, ev, hitID)
	ie.Phase, ie.HoverSource = PhaseTarget, src
	fire := func(id NodeID, entered bool) {
		in := v.nodeInteractIf(id)
		if in == nil {
			return
		}
		if src == HoverPointer && in.onHover != nil {
			in.onHover(entered)
		}
		var fn func(bool, *InputEvent)
		if in.hasInput {
			fn = in.input.OnPointerHover
			if src == HoverLayout {
				fn = in.input.OnLayoutHover
			}
		}
		if fn != nil {
			ie.currentID, ie.Current = id, nodeKeySafe(v, id)
			ie.LocalX, ie.LocalY = v.nodeLocalCoords(id, ie.WindowX, ie.WindowY)
			fn(entered, ie)
		}
	}
	for _, oldID := range prev {
		if !containsNodeID(next, oldID) {
			fire(oldID, false)
		}
	}
	for i := len(next) - 1; i >= 0; i-- {
		if !containsNodeID(prev, next[i]) {
			fire(next[i], true)
		}
	}
	return ie.handled
}

func (v *Root) removeFromHoverChains(id NodeID, fireExit bool) {
	aux := v.inputAux(false)
	if fireExit {
		ev := input.SurfaceEvent{Kind: input.PointerLeave, X: float64(v.lastPointerX), Y: float64(v.lastPointerY)}
		if containsNodeID(v.hoverChain, id) {
			v.fireHoverDiff([]NodeID{id}, nil, HoverPointer, ev, id)
		}
		if aux != nil && containsNodeID(aux.layoutHoverChain, id) {
			v.fireHoverDiff([]NodeID{id}, nil, HoverLayout, ev, id)
		}
	}
	removeNodeIDFromSlice(&v.hoverChain, id)
	if aux != nil {
		removeNodeIDFromSlice(&aux.layoutHoverChain, id)
	}
	v.hoverChainDirty = true
}

func (v *Root) updatePointerHover(hitID NodeID, ev input.SurfaceEvent) bool {
	if (hitID == 0 && len(v.hoverChain) == 0) || (!v.hoverChainDirty && len(v.hoverChain) > 0 && v.hoverChain[0] == hitID) {
		v.hoverChainDirty = false
		return false
	}
	v.hoverChainDirty = false
	var nextBuf, prevBuf [32]NodeID
	next := nextBuf[:0]
	for cur := hitID; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		next = append(next, cur)
		if v.isModalPortalNode(cur) {
			break
		}
	}
	prev := append(prevBuf[:0], v.hoverChain...)
	v.hoverChain = append(v.hoverChain[:0], next...)
	return v.fireHoverDiff(prev, next, HoverPointer, ev, hitID)
}

func (v *Root) clearLayoutHover(ev input.SurfaceEvent) {
	aux := v.inputAux(false)
	if aux == nil || len(aux.layoutHoverChain) == 0 {
		return
	}
	var prevBuf [16]NodeID
	prev := append(prevBuf[:0], aux.layoutHoverChain...)
	aux.layoutHoverChain = aux.layoutHoverChain[:0]
	v.fireHoverDiff(prev, nil, HoverLayout, ev, 0)
}

func (v *Root) hasPassThroughSubtreeAncestor(id NodeID) bool {
	for cur := id; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if v.hdr(cur).Flags&nodeFlagPassThroughSubtree != 0 {
			return true
		}
	}
	return false
}

func (v *Root) isDescendantOrEqualWithinModal(id, anc NodeID) bool {
	for cur := id; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if cur == anc {
			return true
		}
		if v.isModalPortalNode(cur) {
			return false
		}
	}
	return false
}

func (v *Root) pointHitsLayoutHoverNode(id NodeID, in *interactNodeState, wx, wy float32, hitIDs []NodeID, useHitIdx bool) bool {
	if useHitIdx {
		matched := false
		for _, hid := range hitIDs {
			if v.isDescendantOrEqualWithinModal(hid, id) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
		if in.input.CustomHit != nil {
			lx, ly := v.nodeLocalCoords(id, wx, wy)
			if !in.input.CustomHit(lx, ly) {
				return false
			}
		}
		return true
	}
	sb := v.nodeSurfaceBounds(id)
	vis := v.resolveDevNodeVisibleRect(id, sb)
	if vis.W <= 0 || vis.H <= 0 {
		return false
	}
	if box := v.box(id); box.HasHitSlop {
		lx, ly := v.nodeLocalCoords(id, wx, wy)
		slop := box.HitSlop
		if !(lx >= -slop[3] && lx < box.Rect[2]+slop[1] && ly >= -slop[0] && ly < box.Rect[3]+slop[2]) {
			return false
		}
	} else if !(float64(wx) >= vis.X && float64(wx) < vis.X+vis.W && float64(wy) >= vis.Y && float64(wy) < vis.Y+vis.H) {
		return false
	}
	if in.input.CustomHit != nil {
		lx, ly := v.nodeLocalCoords(id, wx, wy)
		if !in.input.CustomHit(lx, ly) {
			return false
		}
	}
	return true
}

func (v *Root) refreshLayoutHover(wx, wy float32) {
	if !v.hasPointerPos {
		v.clearLayoutHover(input.SurfaceEvent{Kind: input.PointerLeave})
		return
	}
	if len(v.layoutHoverNodes) == 0 && v.layoutHoverCount == 0 {
		return
	}
	var nextBuf, prevBuf, hitIDBuf [16]NodeID
	next, topModal := nextBuf[:0], v.topModalPortal()
	useHitIdx := false
	hitIDs := hitIDBuf[:0]
	if v.surf != nil && v.surf.HitIndex() != nil && v.surf.Router() != nil {
		ws := v.surf.WorkScene()
		var hitBuf [16]hit.Region
		hits := v.surf.Router().QueryHits(v.surf.HitIndex(), ws.Transforms, ws.Clips, v.surf.DIPViewport(), float64(wx), float64(wy), true, hitBuf[:0])
		useHitIdx = true
		for _, h := range hits {
			if hid := v.hitTargetNode(h); hid != 0 {
				hitIDs = append(hitIDs, hid)
			}
		}
	}
	outLH := v.layoutHoverNodes[:0]
	for _, id := range v.layoutHoverNodes {
		if !v.nodeAlive(id) || v.hdr(id).InteractIdx == 0 {
			continue
		}
		in := v.interactSlot(v.hdr(id).InteractIdx)
		if !in.hasInput || in.input.OnLayoutHover == nil {
			continue
		}
		outLH = append(outLH, id)
		if !v.hasPassThroughSubtreeAncestor(id) && !v.hasExitingAncestor(id) &&
			(topModal == nil || v.isDescendantOrEqual(id, topModal.node) || v.isInModalExemptPortal(id)) {
			if v.pointHitsLayoutHoverNode(id, in, wx, wy, hitIDs, useHitIdx) {
				next = append(next, id)
			}
		}
	}
	v.layoutHoverNodes = outLH
	v.layoutHoverCount = len(outLH)
	aux := v.inputAux(len(next) > 0)
	if aux == nil || (len(next) == 0 && len(aux.layoutHoverChain) == 0) {
		return
	}
	prev := append(prevBuf[:0], aux.layoutHoverChain...)
	aux.layoutHoverChain = append(aux.layoutHoverChain[:0], next...)
	var topID NodeID
	if len(next) > 0 {
		topID = next[len(next)-1]
	}
	v.fireHoverDiff(prev, next, HoverLayout, input.SurfaceEvent{Kind: input.PointerMove, X: float64(wx), Y: float64(wy)}, topID)
}
