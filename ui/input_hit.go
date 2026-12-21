package ui

import (
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
)

func (v *Root) hitTargetNode(reg hit.Region) NodeID { return v.resolveLiveNode(reg.NodeID, reg.Gen) }

func (v *Root) nodeLocalCoords(id NodeID, wx, wy float32) (float32, float32) {
	if v.surf != nil {
		if lx, ly, ok := v.surf.WorldToLocalNode(uint64(id), float64(wx), float64(wy)); ok {
			return float32(lx), float32(ly)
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
	}
	prev := append(prevBuf[:0], v.hoverChain...)
	v.hoverChain = append(v.hoverChain[:0], next...)
	if aux := v.inputAux(false); aux != nil && len(aux.layoutHoverChain) > 0 {
		aux.layoutHoverChain = append(aux.layoutHoverChain[:0], next...)
	}
	return v.fireHoverDiff(prev, next, HoverPointer, ev, hitID)
}

func (v *Root) hasPassThroughSubtreeAncestor(id NodeID) bool {
	for cur := id; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if v.hdr(cur).Flags&nodeFlagPassThroughSubtree != 0 {
			return true
		}
	}
	return false
}

func (v *Root) refreshLayoutHover(wx, wy float32) {
	if !v.hasPointerPos || (len(v.layoutHoverNodes) == 0 && v.layoutHoverCount == 0) {
		return
	}
	var nextBuf, prevBuf [16]NodeID
	next, topModal := nextBuf[:0], v.topModalPortal()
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
		if !v.hasPassThroughSubtreeAncestor(id) && !v.hasExitingAncestor(id) && (topModal == nil || v.isDescendantOrEqual(id, topModal.node)) {
			if b, vis := v.nodeBoundsAndVisible(id); vis.W > 0 && vis.H > 0 {
				if x0, y0 := float32(b.X+vis.X), float32(b.Y+vis.Y); wx >= x0 && wx < x0+float32(vis.W) && wy >= y0 && wy < y0+float32(vis.H) {
					next = append(next, id)
				}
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
