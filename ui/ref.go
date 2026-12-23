package ui

import (
	"fmt"
	"sync/atomic"

	"ekesti.dev/etch/gfx/geom"
)

// Ref is a zero-value embeddable, scope-safe handle bound to a single retained
// UI node via Handle.Ref. Embed directly as a struct field (e.g. `Input ui.Ref`),
// allocate as `&ui.Ref{}`, or retain inline via `ui.Use[ui.Ref](c)`.
// All command methods (Focus, Blur, ScrollIntoView, RequestDraw) are goroutine-safe.
type Ref struct {
	v           atomic.Pointer[Root]
	bound       atomic.Uint64 // (uint64(gen) << 32) | uint64(id)
	lastBindSeq uint64
}

func packRefBound(id NodeID, gen uint32) uint64 {
	return (uint64(gen) << 32) | uint64(id)
}

func unpackRefBound(b uint64) (NodeID, uint32) {
	return NodeID(uint32(b)), uint32(b >> 32)
}

func (r *Ref) bindView(v *Root) {
	if r != nil && v != nil && r.v.Load() == nil {
		r.v.Store(v)
	}
}

func (r *Ref) nodeID() NodeID {
	if r == nil {
		return 0
	}
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return 0
	}
	id, gen := unpackRefBound(r.bound.Load())
	if id == 0 {
		return 0
	}
	if int(id) >= v.nodeLen() || !v.hdr(id).isAlive() || v.hdr(id).Gen != gen {
		return 0
	}
	return id
}

// Ref binds this node handle to r for imperative focus, portal anchoring, scrolling,
// draw requests, and layout bounds queries. Binding the same Ref to multiple live
// nodes in one build pass emits a duplicate_ref warning in dev/uitest builds.
func (h Node) Ref(r *Ref) Node {
	if !h.ok() || r == nil {
		return h
	}
	v := h.c.v
	if v.isExtTarget(h.id) {
		v.recordExtOp(h.id, extOp{kind: extOpRef, ref: r})
	}
	prevID, _ := unpackRefBound(r.bound.Load())
	if r.v.Load() == v && r.lastBindSeq == v.frameSeq && prevID != h.id && v.devActive() {
		v.emitDevWarning("duplicate_ref", "warning",
			fmt.Sprintf("ref=%p:p=%d:id=%d", r, h.c.curParent, h.id),
			fmt.Sprintf("ui.Ref bound to multiple nodes in the same build pass (#%d and #%d)", prevID, h.id),
			"use a distinct ui.Use[ui.Ref](c) or &ui.Ref{} per target node",
			h.id, h.c.curScope, captureCallerLoc(2))
	}
	r.v.Store(v)
	var gen uint32
	if int(h.id) < v.nodeLen() {
		gen = v.hdr(h.id).Gen
	}
	r.bound.Store(packRefBound(h.id, gen))
	r.lastBindSeq = v.frameSeq
	if len(h.c.pendingFocusRefs) > 0 {
		v.resolvePendingRefFocusSubs(h.c, r, h.id)
	}
	return h
}

// Key returns the hierarchical NodeKey of the currently bound node (0 if unmounted).
func (r *Ref) Key() NodeKey {
	id := r.nodeID()
	if id == 0 {
		return 0
	}
	v := r.v.Load()
	return v.hdr(id).Key
}

// Focus moves keyboard focus to the node bound to r. Safe from any goroutine:
// executes inline on the UI thread (queuing a same-frame post-layout transition
// when called during build) and marshals transparently via View.Post off-thread.
func (r *Ref) Focus(opts ...FocusOpts) {
	if r == nil {
		return
	}
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	var o FocusOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if !v.isUIThread() {
		v.Post(func() { r.focusInline(o) })
		return
	}
	r.focusInline(o)
}

func (r *Ref) focusInline(o FocusOpts) {
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	if len(v.ctx.buildFrames) > 0 {
		v.pendingFocus = pendingFocusReq{ref: r, opts: o, pending: true}
		v.markLayoutDirty()
		return
	}
	id := r.nodeID()
	if id == 0 || !v.isNodeFocusable(id) {
		return
	}
	v.setFocusedNode(id, o, !o.Quiet)
}

// Blur clears focus if the node bound to r currently holds keyboard focus.
// Safe from any goroutine.
func (r *Ref) Blur() {
	if r == nil {
		return
	}
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	if !v.isUIThread() {
		v.Post(func() { r.blurInline() })
		return
	}
	r.blurInline()
}

func (r *Ref) blurInline() {
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	if len(v.ctx.buildFrames) > 0 {
		v.pendingFocus = pendingFocusReq{ref: r, blur: true, pending: true}
		v.markLayoutDirty()
		return
	}
	id := r.nodeID()
	if id == 0 {
		return
	}
	if v.focusedID() == id {
		v.Blur()
	}
}

// IsFocused reports whether the node bound to r currently holds keyboard focus.
// Pass the active build *Ctx to subscribe only to this node's focus changes,
// or nil for a non-subscribing query (e.g. in event handlers).
func (r *Ref) IsFocused(c *Ctx) bool {
	if r == nil {
		return false
	}
	id := r.nodeID()
	if c != nil && c.v != nil {
		c.v.recordRefFocusRead(c, r, id, false)
	}
	if id == 0 {
		return false
	}
	v := r.v.Load()
	return v.focusedID() == id && v.isNodeFocusable(id)
}

// IsFocusVisible reports whether the node bound to r should display keyboard focus rings.
// Pass the active build *Ctx to subscribe only to this node's focus changes,
// or nil for a non-subscribing query.
func (r *Ref) IsFocusVisible(c *Ctx) bool {
	if !r.IsFocused(c) {
		return false
	}
	return r.v.Load().focusVisible
}

// FocusWithin reports whether the currently focused node is r's node, a descendant,
// or inside a Portal anchored to r's subtree. Pass the active build *Ctx to subscribe
// only to focus transitions entering or leaving this subtree, or nil in event handlers.
func (r *Ref) FocusWithin(c *Ctx) bool {
	if r == nil {
		return false
	}
	id := r.nodeID()
	if c != nil && c.v != nil {
		c.v.recordRefFocusRead(c, r, id, true)
	}
	if id == 0 {
		return false
	}
	v := r.v.Load()
	fid := v.focusedID()
	if fid == 0 || !v.isNodeFocusable(fid) {
		return false
	}
	return v.isLogicalDescendantOrEqual(fid, id)
}

// ScrollIntoView reveals the node bound to r through ancestor Scroll containers.
// When opts is omitted, defaults to ScrollIntoOpts{}. Safe from any goroutine.
func (r *Ref) ScrollIntoView(opts ...ScrollIntoOpts) {
	if r == nil {
		return
	}
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	var o ScrollIntoOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if !v.isUIThread() {
		v.Post(func() { r.scrollIntoViewInline(o) })
		return
	}
	r.scrollIntoViewInline(o)
}

func (r *Ref) scrollIntoViewInline(o ScrollIntoOpts) {
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	if len(v.ctx.buildFrames) > 0 {
		v.pendingScrolls = append(v.pendingScrolls, pendingScrollIntoReq{ref: r, opts: o})
		v.markLayoutDirty()
		return
	}
	if id := r.nodeID(); id != 0 {
		v.execScrollIntoViewID(id, o)
	}
}

// RequestDraw schedules a zero-rebuild commit of the node's Draw/DrawOver hook.
// Safe to call both during a frame pass and from background goroutines without
// touching the UI tree or key index.
func (r *Ref) RequestDraw() {
	if r == nil {
		return
	}
	v := r.v.Load()
	if v == nil || v.detached.Load() {
		return
	}
	id, gen := unpackRefBound(r.bound.Load())
	if id == 0 {
		return
	}
	v.requestDrawRef(id, gen)
}

// Bounds returns the resolved bounds of the bound node in live surface DIPs
// (incorporating ancestor scroll offsets and transforms), along with whether
// the ref is currently mounted.
//
// UI-thread only: Bounds reads live layout, scroll, and transform state and
// may realize deferred layout ancestors. Call from event handlers, OnLayout,
// or Root.Post callbacks rather than background goroutines.
func (r *Ref) Bounds() (geom.RectF, bool) {
	id := r.nodeID()
	if id == 0 {
		return geom.RectF{}, false
	}
	v := r.v.Load()
	v.realizeDeferredAncestors(id)
	return v.nodeSurfaceBounds(id), true
}

// ContentBounds returns the bound node's content box in live surface DIPs
// (Bounds inset by padding and inward borders, resolving logical RTL padding,
// and incorporating ancestor scroll offsets and transforms), along with
// whether the ref is currently mounted.
//
// UI-thread only: ContentBounds reads live layout, scroll, and transform state
// and may realize deferred layout ancestors.
func (r *Ref) ContentBounds() (geom.RectF, bool) {
	id := r.nodeID()
	if id == 0 {
		return geom.RectF{}, false
	}
	v := r.v.Load()
	v.realizeDeferredAncestors(id)
	return v.nodeContentSurfaceBounds(id), true
}
