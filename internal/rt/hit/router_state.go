package hit

import (
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
)

func pickNG(ok bool, ng nodeGen) nodeGen {
	if ok {
		return ng
	}
	return nodeGen{}
}
func (r *Router) clearPress(res *RouterResult) {
	if r.pressed.node != 0 {
		r.pressed, res.PressChanged = nodeGen{}, true
	}
	r.captured, r.dragSlop = nodeGen{}, false
}
func (r *Router) clearLive(res *RouterResult, clearFocus bool) {
	r.setHoverChain(nil, res)
	r.clearPress(res)
	r.scroll, r.momentum = nodeGen{}, nodeGen{}
	if clearFocus && r.focused.node != 0 {
		r.focused, res.FocusChanged = nodeGen{}, true
	}
}
func (r *Router) allowedByModal(reg Region) bool {
	if r.modalLen == 0 || reg.ZOrder >= r.modals[r.modalLen-1].MinZOrder || reg.Flags&FlagModalExempt != 0 {
		return true
	}
	return r.modalExempt != nil && r.modalExempt(reg.NodeID)
}
func (r *Router) lookupAllowed(idx *Index, ng nodeGen) (Region, bool) {
	reg, ok := idx.Lookup(ng.node, ng.gen)
	return reg, ok && r.allowedByModal(reg)
}
func (r *Router) queryHits(idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, x, y float64, stopOpaque bool) []Region {
	hits := idx.hitTest(x, y, xforms, clips, viewport, r.hitsBuf[:0], stopOpaque, false)
	if r.modalLen > 0 {
		n := 0
		for _, h := range hits {
			if r.allowedByModal(h) {
				hits[n], n = h, n+1
			}
		}
		hits = hits[:n]
	}
	r.hitsBuf = hits
	return hits
}
func resolveHitCursor(hits []Region) input.Cursor {
	for _, h := range hits {
		if h.Cursor != 0 {
			return h.Cursor
		}
	}
	return input.CursorDefault
}
func (r *Router) applyHover(hits []Region, res *RouterResult) {
	if r.setHoverChain(hits, res); len(hits) == 0 {
		r.setCursor(res, input.CursorDefault)
		return
	}
	res.Hit, res.HasHit = hits[0], true
	r.setCursor(res, resolveHitCursor(hits))
	res.NeedsL2 = res.NeedsL2 || slices.ContainsFunc(hits, func(h Region) bool { return h.HasHandler })
}
func (r *Router) handleMove(ev input.SurfaceEvent, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, res *RouterResult) {
	r.momentum = nodeGen{}
	if r.captured.node != 0 {
		slop := r.policy.DragSlop
		if slop <= 0 {
			slop = input.TouchSlop
		}
		r.dragSlop = r.dragSlop || math.Hypot(ev.X-r.downX, ev.Y-r.downY) >= slop
		if capReg, ok := r.lookupAllowed(idx, r.captured); ok {
			res.Hit, res.HasHit, res.DragExceeded = capReg, true, r.dragSlop
			res.NeedsL2 = capReg.HasHandler || (r.dragSlop && capReg.Flags&FlagDraggable != 0)
			r.setCursor(res, capReg.Cursor)
			return
		}
		r.clearPress(res)
		res.NeedsL2 = true
	}
	r.applyHover(r.queryHits(idx, xforms, clips, viewport, ev.X, ev.Y, true), res)
}
func (r *Router) nonPrimaryHit(ev input.SurfaceEvent, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, res *RouterResult) bool {
	if ev.Button == 0 {
		return false
	}
	if capReg, ok := r.lookupAllowed(idx, r.captured); ok {
		res.Hit, res.HasHit, res.NeedsL2 = capReg, true, capReg.HasHandler
	} else if hits := r.queryHits(idx, xforms, clips, viewport, ev.X, ev.Y, true); len(hits) > 0 {
		res.Hit, res.HasHit = hits[0], true
		res.NeedsL2 = slices.ContainsFunc(hits, func(h Region) bool { return h.HasHandler })
	}
	return true
}
func (r *Router) handleDown(ev input.SurfaceEvent, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, res *RouterResult) {
	if r.momentum = (nodeGen{}); idx == nil || r.nonPrimaryHit(ev, idx, xforms, clips, viewport, res) {
		return
	}
	hits := r.queryHits(idx, xforms, clips, viewport, ev.X, ev.Y, true)
	if r.applyHover(hits, res); len(hits) == 0 {
		r.clearPress(res)
		if r.modalLen > 0 && r.modals[r.modalLen-1].DismissOnOut && !r.policy.NoAutoModalDismiss {
			res.DismissedModal, res.NeedsL2 = r.modals[r.modalLen-1].ID, true
		}
		if !r.policy.NoAutoFocusClear && r.focused.node != 0 {
			r.focused, res.FocusChanged, res.NeedsL2 = nodeGen{}, true, true
		}
		return
	}
	r.downX, r.downY, r.dragSlop = ev.X, ev.Y, false
	var pressReg, focusReg Region
	preserveFocus := false
	hasPreserveOrFocus := false
	for _, h := range hits {
		if pressReg.NodeID == 0 && (h.Flags&(FlagPressable|FlagCapturable|FlagDraggable) != 0 || h.HasHandler) {
			pressReg = h
		}
		if !hasPreserveOrFocus {
			if h.Flags&FlagPreserveFocus != 0 {
				preserveFocus = true
				hasPreserveOrFocus = true
			} else if h.Flags&FlagFocusable != 0 {
				focusReg = h
				hasPreserveOrFocus = true
			}
		}
	}
	pNG := pickNG(pressReg.NodeID != 0, nodeGen{pressReg.NodeID, pressReg.Gen})
	cNG := pickNG(pressReg.Flags&(FlagCapturable|FlagDraggable) != 0 || (!r.policy.NoPressCapture && pressReg.Flags&FlagPressable != 0), pNG)
	fNG := pickNG(focusReg.NodeID != 0, nodeGen{focusReg.NodeID, focusReg.Gen})
	if r.pressed != pNG {
		r.pressed, res.PressChanged = pNG, true
	}
	r.captured = cNG
	if !preserveFocus {
		allowFocus := (fNG.node != 0 && !r.policy.NoAutoFocusSet) || (fNG.node == 0 && !r.policy.NoAutoFocusClear)
		if allowFocus && r.focused != fNG {
			r.focused, res.FocusChanged, res.NeedsL2 = fNG, true, true
		} else if fNG.node != 0 && r.policy.NoAutoFocusSet && r.focused != fNG {
			res.NeedsL2 = true
		}
	}
}
func (r *Router) handleUp(ev input.SurfaceEvent, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, res *RouterResult) {
	if r.nonPrimaryHit(ev, idx, xforms, clips, viewport, res) {
		return
	}
	prev := r.pressed
	prevCap := r.captured
	pr, prevAlive := idx.Lookup(prev.node, prev.gen)
	var capHasHandler bool
	if prevCap.node != 0 && prevCap != prev {
		if cr, ok := idx.Lookup(prevCap.node, prevCap.gen); ok {
			capHasHandler = cr.HasHandler
		}
	}
	res.DragExceeded = r.dragSlop
	dragCanceled := r.dragSlop && (pr.Flags&FlagDraggable != 0 || ev.Pointer == input.PointerTouch)
	r.clearPress(res)
	hits := r.queryHits(idx, xforms, clips, viewport, ev.X, ev.Y, true)
	r.applyHover(hits, res)
	if !ev.Canceled && prevAlive && !dragCanceled && slices.ContainsFunc(hits, func(h Region) bool { return h.NodeID == prev.node && h.Gen == prev.gen }) {
		res.ClickedNode, res.ClickedGen = prev.node, prev.gen
	}
	res.NeedsL2 = res.NeedsL2 || pr.HasHandler || capHasHandler || res.ClickedNode != 0
}
func (r *Router) findScrollTarget(hits []Region, dx, dy float64, swipe bool) (Region, bool) {
	domX, domY := math.Abs(dx) > math.Abs(dy), math.Abs(dy) > math.Abs(dx)
	var fallback Region
	hasFallback := false
	for _, h := range hits {
		hasCh := h.ScrollChX != 0 || h.ScrollChY != 0
		if h.Flags&FlagScrollHandler != 0 || (h.HasHandler && !hasCh && h.Flags&FlagScrollable != 0) {
			return h, true
		}
		matchDom := (domX && h.ScrollChX != 0) || (domY && h.ScrollChY != 0) ||
			(!domX && !domY && ((dx != 0 && h.ScrollChX != 0) || (dy != 0 && h.ScrollChY != 0) || (dx == 0 && dy == 0 && hasCh)))
		if matchDom {
			if r.scrollCanConsume == nil || (dx == 0 && dy == 0) {
				return h, true
			}
			canX := dx != 0 && h.ScrollChX != 0 && r.scrollCanConsume(h.ScrollChX, float32(dx))
			canY := dy != 0 && h.ScrollChY != 0 && r.scrollCanConsume(h.ScrollChY, float32(dy))
			if (domX && canX) || (domY && canY) || (!domX && !domY && (canX || canY)) {
				return h, true
			}
			if !hasFallback && !(swipe && domX) {
				fallback, hasFallback = h, true
			}
		}
		if h.Flags&FlagPortalBarrier != 0 {
			break
		}
	}
	return fallback, hasFallback
}
func (r *Router) handleScroll(ev input.SurfaceEvent, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, res *RouterResult) {
	if idx == nil {
		return
	}
	dx, dy := ev.DX, ev.DY
	if ev.Mods&input.ModShift != 0 && dx == 0 && dy != 0 {
		dx, dy = dy, 0
	}
	var target Region
	ph, found, slot := ev.ScrollPhase, false, &r.scroll
	if ev.Momentum {
		r.scroll, slot = nodeGen{}, &r.momentum
	}
	if ph == input.ScrollPhaseChanged || ph == input.ScrollPhaseEnded || ph == input.ScrollPhaseCancelled || (ev.Momentum && ph == input.ScrollPhaseBegan) {
		if target, found = r.lookupAllowed(idx, *slot); !found {
			*slot = nodeGen{}
		}
	}
	if !found {
		target, found = r.findScrollTarget(r.queryHits(idx, xforms, clips, viewport, ev.X, ev.Y, false), dx, dy, ev.Swipe)
	}
	hasCh := found && (target.ScrollChX != 0 || target.ScrollChY != 0)
	needsL2 := found && (target.Flags&FlagScrollHandler != 0 || (target.HasHandler && !hasCh))
	ng, active := nodeGen{target.NodeID, target.Gen}, found && (dx != 0 || dy != 0 || needsL2)
	if ph == input.ScrollPhaseCancelled {
		r.scroll, r.momentum = nodeGen{}, nodeGen{}
	} else if ev.Momentum {
		if ph == input.ScrollPhaseEnded {
			r.momentum = nodeGen{}
		} else if found && r.momentum.node == 0 {
			r.momentum = ng
		}
	} else if ph == input.ScrollPhaseEnded {
		r.momentum, r.scroll = pickNG(r.scroll.node != 0 || active, ng), nodeGen{}
	} else if ph == input.ScrollPhaseMayBegin || ph == input.ScrollPhaseBegan {
		r.momentum, r.scroll = nodeGen{}, pickNG(active, ng)
	} else if ph == input.ScrollPhaseChanged && active && r.scroll.node == 0 {
		r.scroll = ng
	}
	if found {
		res.Hit, res.HasHit = target, true
		res.ScrollTarget, res.ScrollGen, res.ScrollChX, res.ScrollChY = target.NodeID, target.Gen, target.ScrollChX, target.ScrollChY
		res.ScrollHandled = !needsL2 && ((dx != 0 && target.ScrollChX != 0) || (dy != 0 && target.ScrollChY != 0) || (ph != input.ScrollPhaseNone && hasCh))
		res.NeedsL2 = !res.ScrollHandled
	}
}
func (r *Router) setHoverChain(hits []Region, res *RouterResult) {
	var next [maxHoverChain]nodeGen
	n, nextH := 0, uint8(0)
	for i, h := range hits {
		if ng := (nodeGen{h.NodeID, h.Gen}); h.NodeID != 0 && (i == 0 || h.Flags&FlagHoverable != 0) && !slices.Contains(next[:n], ng) && n < maxHoverChain {
			if h.HasHandler {
				nextH |= 1 << n
			}
			next[n], n = ng, n+1
		}
	}
	if n == r.hoverLen && r.hoverChain == next && r.hoverHandlers == nextH {
		return
	}
	for i := range max(r.hoverLen, n) {
		if (i < r.hoverLen && r.hoverHandlers&(1<<i) != 0 && !slices.Contains(next[:n], r.hoverChain[i])) ||
			(i < n && nextH&(1<<i) != 0 && !slices.Contains(r.hoverChain[:r.hoverLen], next[i])) {
			res.NeedsL2 = true
			break
		}
	}
	r.hoverChain, r.hoverHandlers, r.hoverLen, res.HoverChanged = next, nextH, n, true
}
func (r *Router) setCursor(res *RouterResult, c input.Cursor) {
	if res.Cursor = c; r.cursor != c {
		r.cursor, res.CursorChanged = c, true
	}
}
