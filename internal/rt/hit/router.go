package hit

import (
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
)

type RouterResult struct {
	Hit                                                Region
	HasHit                                             bool
	ClickedNode, ScrollTarget, DismissedModal          uint64
	ClickedGen, ScrollGen, ScrollChX, ScrollChY        uint32
	ScrollHandled, HoverChanged, PressChanged          bool
	FocusChanged, CursorChanged, DragExceeded, NeedsL2 bool
	Cursor                                             input.Cursor
}

const (
	maxHoverChain = 8
	maxModalStack = 8
)

type ModalScope struct {
	ID           uint64
	MinZOrder    int32
	DismissOnOut bool
}
type RouterPolicy struct {
	NoAutoFocusClear, NoAutoFocusSet, NoAutoModalDismiss, NoPressCapture bool
	DragSlop                                                             float64
}
type nodeGen struct {
	node uint64
	gen  uint32
}

// Router is owned by the Surface main goroutine (SyncL2: L2 build, input dispatch,
// and L1 StepFrame all run there); it is not safe for concurrent use.
type Router struct {
	hoverChain                                   [maxHoverChain]nodeGen
	hoverHandlers                                uint8
	hoverLen, modalLen                           int
	modals                                       [maxModalStack]ModalScope
	pressed, captured, scroll, momentum, focused nodeGen
	downX, downY                                 float64
	dragSlop                                     bool
	cursor                                       input.Cursor
	policy                                       RouterPolicy
	scrollCanConsume                             func(ch uint32, delta float32) bool
	modalExempt                                  func(nodeID uint64) bool
	hitsBuf                                      []Region
}

func NewRouter() *Router { return &Router{} }
func (r *Router) SetScrollCanConsume(fn func(ch uint32, delta float32) bool) {
	if r != nil {
		r.scrollCanConsume = fn
	}
}

// SetModalExempt registers an optional predicate reporting whether nodeID
// belongs to a ModalExempt overlay that should remain interactive (and never
// trigger outside-modal dismissal) while a modal scope is active.
func (r *Router) SetModalExempt(fn func(nodeID uint64) bool) {
	if r != nil {
		r.modalExempt = fn
	}
}
func (r *Router) SetPolicy(p RouterPolicy)       { r.policy = p }
func (r *Router) Policy() RouterPolicy           { return r.policy }
func (r *Router) Hovered() uint64                { return r.hoverChain[0].node }
func (r *Router) Pressed() uint64                { return r.pressed.node }
func (r *Router) PressedGen() uint32             { return r.pressed.gen }
func (r *Router) Captured() uint64               { return r.captured.node }
func (r *Router) CapturedGen() uint32            { return r.captured.gen }
func (r *Router) Focused() uint64                { return r.focused.node }
func (r *Router) ClearModals()                   { r.modalLen = 0 }
func (r *Router) SetFocused(id uint64, g uint32) { r.focused = pickNG(id != 0, nodeGen{id, g}) }

// SetCaptured synchronizes explicit pointer capture (e.g. L2 InputEvent.SetCapture)
// into L1 Router without mutating pressed state. Passing id == 0 clears capture.
func (r *Router) SetCaptured(id uint64, g uint32) {
	if r == nil {
		return
	}
	r.captured = pickNG(id != 0, nodeGen{id, g})
	if id == 0 {
		r.dragSlop = false
	}
}

// ClearCapture releases any active L1 pointer capture without altering pressed or focused state.
func (r *Router) ClearCapture() {
	if r == nil {
		return
	}
	r.captured = nodeGen{}
	r.dragSlop = false
}
func (r *Router) HoveredChain(dst []uint64) []uint64 {
	out := dst[:0]
	for i := range r.hoverLen {
		out = append(out, r.hoverChain[i].node)
	}
	return out
}
func (r *Router) PushModal(scope ModalScope) bool {
	if r == nil || scope.ID == 0 {
		return false
	}
	for i := range r.modalLen {
		if r.modals[i].ID == scope.ID {
			r.modals[i] = scope
			return true
		}
	}
	if r.modalLen >= maxModalStack {
		return false
	}
	r.modals[r.modalLen], r.modalLen = scope, r.modalLen+1
	var dummy RouterResult
	r.clearLive(&dummy, !r.policy.NoAutoFocusClear)
	r.cursor = input.CursorDefault
	return true
}
func (r *Router) PopModal(id uint64) bool {
	for i := r.modalLen - 1; i >= 0 && id != 0; i-- {
		if r.modals[i].ID == id {
			copy(r.modals[i:r.modalLen-1], r.modals[i+1:r.modalLen])
			r.modalLen--
			return true
		}
	}
	return false
}
func (r *Router) Reset() {
	var dummy RouterResult
	r.modalLen, r.downX, r.downY, r.cursor, r.hitsBuf = 0, 0, 0, input.CursorDefault, r.hitsBuf[:0]
	r.clearLive(&dummy, true)
}

// RefreshHover re-evaluates hover targets and cursor at (x, y) after L1 transforms
// or snapshot updates without disturbing active pointer capture.
func (r *Router) RefreshHover(x, y float64, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF) RouterResult {
	var res RouterResult
	if r == nil || idx == nil {
		return res
	}
	if r.captured.node != 0 {
		return res
	}
	r.applyHover(r.queryHits(idx, xforms, clips, viewport, x, y, true), &res)
	return res
}

// HandleViewPress handles a pointer press directed to an embedded native view
// at (x, y): clears any stale Etch press/capture and refreshes the hover chain
// without pressing Etch elements.
func (r *Router) HandleViewPress(x, y float64, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF) RouterResult {
	var res RouterResult
	if r == nil {
		return res
	}
	r.momentum = nodeGen{}
	r.clearPress(&res)
	if idx != nil && x == x && y == y {
		r.applyHover(r.queryHits(idx, xforms, clips, viewport, x, y, true), &res)
	}
	res.NeedsL2 = true
	return res
}

// QueryHits returns hit regions at (x, y) filtered by the active modal scope.
func (r *Router) QueryHits(idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF, x, y float64, stopOpaque bool, dst []Region) []Region {
	if idx == nil {
		return dst[:0]
	}
	hits := idx.hitTest(x, y, xforms, clips, viewport, dst[:0], stopOpaque, false)
	if r.modalLen > 0 {
		n := 0
		for _, h := range hits {
			if r.allowedByModal(h) {
				hits[n], n = h, n+1
			}
		}
		hits = hits[:n]
	}
	return hits
}
func (r *Router) Handle(ev input.SurfaceEvent, idx *Index, xforms []scene.TransformGPU, clips []scene.ClipNode, viewport geom.RectF) RouterResult {
	var res RouterResult
	if r == nil {
		return res
	}
	switch ev.Kind {
	case input.PointerMove:
		r.handleMove(ev, idx, xforms, clips, viewport, &res)
	case input.PointerDown:
		r.handleDown(ev, idx, xforms, clips, viewport, &res)
	case input.PointerUp:
		r.handleUp(ev, idx, xforms, clips, viewport, &res)
	case input.PointerLeave:
		res.NeedsL2 = r.captured.node != 0
		r.setHoverChain(nil, &res)
		if r.captured.node == 0 {
			r.setCursor(&res, input.CursorDefault)
		}
	case input.PointerCancel:
		r.clearPress(&res)
		r.scroll, r.momentum, res.NeedsL2 = nodeGen{}, nodeGen{}, true
	case input.PointerScroll:
		r.handleScroll(ev, idx, xforms, clips, viewport, &res)
	case input.PointerLookUp, input.PointerZoom:
		if hits := r.queryHits(idx, xforms, clips, viewport, ev.X, ev.Y, true); len(hits) > 0 {
			res.Hit, res.HasHit, res.NeedsL2 = hits[0], true, slices.ContainsFunc(hits, func(h Region) bool { return h.HasHandler })
		}
	case input.SurfaceFocus:
		res.NeedsL2 = true
	case input.SurfaceBlur:
		r.clearLive(&res, !r.policy.NoAutoFocusClear)
		r.setCursor(&res, input.CursorDefault)
		res.NeedsL2 = true
	}
	return res
}
