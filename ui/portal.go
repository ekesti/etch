package ui

import (
	"cmp"
	"math"
	"slices"
	"sync"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
)

// DismissReason identifies why a Portal, overlay, or transient surface was closed.
type DismissReason uint8

const (
	DismissProgrammatic DismissReason = iota
	DismissEscape
	DismissOutside
	DismissSelection
	DismissBlur
)

type PortalOpts struct {
	ZOrder                                       int32
	Modal, ModalExempt                           bool
	DismissOnOutside, DismissOnEscape, FocusTrap bool
	AnchorRef                                    *Ref
	Anchor                                       AnchorOpts
	OnDismiss                                    func(DismissReason)
}

type portalEntry struct {
	node        NodeID
	seq         uint32
	zOrder      int32
	opts        PortalOpts
	modalActive bool
}

func (v *Root) upsertPortalStack(id NodeID, opts PortalOpts) {
	v.portalStackDirty = true
	for i := range v.portalStack {
		if v.portalStack[i].node == id {
			v.portalStack[i].opts = opts
			if opts.ZOrder != 0 {
				v.portalStack[i].zOrder = opts.ZOrder
			} else {
				v.portalStack[i].zOrder = 1000 + int32(v.portalStack[i].seq)
			}
			return
		}
	}
	v.portalSeq++
	z := opts.ZOrder
	if z == 0 {
		z = 1000 + int32(v.portalSeq)
	}
	v.portalStack = append(v.portalStack, portalEntry{node: id, seq: v.portalSeq, zOrder: z, opts: opts})
}

func (v *Root) syncPortalStack() {
	if v == nil {
		return
	}
	if v.portalStackSynced && !v.portalStackDirty && v.portalStackSyncSeq == v.frameSeq && len(v.portals) == v.portalStackLastMapLen {
		return
	}
	v.portalStackSyncs++
	var router *hit.Router
	if v.surf != nil {
		router = v.surf.Router()
	}
	var prevBuf, nextBuf [8]hit.ModalScope
	prevModals := prevBuf[:0]
	for _, pe := range v.portalStack {
		if pe.modalActive {
			prevModals = append(prevModals, hit.ModalScope{ID: uint64(pe.node), MinZOrder: pe.zOrder, DismissOnOut: pe.opts.DismissOnOutside})
		}
	}
	for id, opts := range v.portals {
		if v.isPortalNode(id) {
			v.upsertPortalStack(id, opts)
		}
	}
	kept := v.portalStack[:0]
	for _, pe := range v.portalStack {
		opts, ok := v.portals[pe.node]
		if !ok || !v.isPortalNode(pe.node) {
			continue
		}
		pe.opts = opts
		if opts.ZOrder != 0 {
			pe.zOrder = opts.ZOrder
			v.setNodeZOrder(pe.node, pe.zOrder)
		} else {
			pe.zOrder = 1000 + int32(pe.seq)
			if v.hdr(pe.node).ZOrder < pe.zOrder {
				v.setNodeZOrder(pe.node, pe.zOrder)
			}
		}
		kept = append(kept, pe)
	}
	v.portalStack = kept
	slices.SortFunc(v.portalStack, func(a, b portalEntry) int {
		if a.zOrder != b.zOrder {
			return cmp.Compare(a.zOrder, b.zOrder)
		}
		return cmp.Compare(a.seq, b.seq)
	})
	nextModals := nextBuf[:0]
	for i := range v.portalStack {
		pe := &v.portalStack[i]
		want := pe.opts.Modal && v.isNodeVisibleInTree(pe.node) && !v.hasExitingAncestor(pe.node)
		pe.modalActive = want
		if want {
			nextModals = append(nextModals, hit.ModalScope{ID: uint64(pe.node), MinZOrder: pe.zOrder, DismissOnOut: pe.opts.DismissOnOutside})
		}
	}
	if router != nil && !slices.Equal(prevModals, nextModals) {
		router.ClearModals()
		for _, ms := range nextModals {
			router.PushModal(ms)
		}
	}
	v.portalStackSynced = true
	v.portalStackDirty = false
	v.portalStackSyncSeq = v.frameSeq
	v.portalStackLastMapLen = len(v.portals)
}

func (v *Root) isPortalNode(id NodeID) bool {
	return id != 0 && v.nodeAlive(id) && v.hdr(id).Flags&nodeFlagPortal != 0
}
func (v *Root) isModalPortalNode(id NodeID) bool { return v.isPortalNode(id) && v.portals[id].Modal }
func (v *Root) isVisiblePortal(p *portalEntry) bool {
	return v.isPortalNode(p.node) && v.isNodeVisibleInTree(p.node) && !v.hasExitingAncestor(p.node)
}

func (v *Root) topModalPortal() *portalEntry {
	v.syncPortalStack()
	for i := len(v.portalStack) - 1; i >= 0; i-- {
		if p := &v.portalStack[i]; p.opts.Modal && v.isVisiblePortal(p) {
			return p
		}
	}
	return nil
}

func (v *Root) isInModalExemptPortalNoSync(id NodeID) bool {
	if id == 0 {
		return false
	}
	return slices.ContainsFunc(v.portalStack, func(p portalEntry) bool {
		return p.opts.ModalExempt && v.isVisiblePortal(&p) && v.isDescendantOrEqual(id, p.node)
	})
}

func (v *Root) isInModalExemptPortal(id NodeID) bool {
	v.syncPortalStack()
	return v.isInModalExemptPortalNoSync(id)
}

func (v *Root) dismissModalByID(id NodeID) {
	v.syncPortalStack()
	for i := len(v.portalStack) - 1; i >= 0; i-- {
		if p := v.portalStack[i]; p.node == id && p.opts.DismissOnOutside && p.opts.OnDismiss != nil {
			p.opts.OnDismiss(DismissOutside)
			return
		}
	}
}

func (v *Root) maybeDismissTopPortalOutside(ev input.SurfaceEvent, _ hit.RouterResult, target NodeID) bool {
	v.syncPortalStack()
	if target != 0 && v.isInModalExemptPortalNoSync(target) {
		return false
	}
	for i := len(v.portalStack) - 1; ev.Button == 0 && i >= 0; i-- {
		if p := &v.portalStack[i]; v.isVisiblePortal(p) {
			if target != 0 && v.isLogicalDescendantOrEqual(target, p.node) {
				if p.opts.Modal || p.opts.ModalExempt {
					return false
				}
				continue
			}
			if p.opts.DismissOnOutside && p.opts.OnDismiss != nil {
				p.opts.OnDismiss(DismissOutside)
			}
			if p.opts.Modal {
				return true
			}
		}
	}
	return false
}

func (v *Root) dismissTopPortalOnEscape() bool { return v.dismissTopPortalAboveTargetOnEscape(0) }
func (v *Root) dismissTopPortalAboveTargetOnEscape(target NodeID) bool {
	v.syncPortalStack()
	for i := len(v.portalStack) - 1; i >= 0; i-- {
		if p := &v.portalStack[i]; v.isVisiblePortal(p) {
			if target != 0 && (v.isLogicalDescendantOrEqual(target, p.node) || (p.opts.AnchorRef != nil && p.opts.AnchorRef.nodeID() == target)) {
				return false
			}
			if p.opts.DismissOnEscape && p.opts.OnDismiss != nil {
				p.opts.OnDismiss(DismissEscape)
				return true
			}
			if p.opts.Modal {
				return false
			}
		}
	}
	return false
}

func (v *Root) measureFitContent(maxW, maxH float32) (w, h float32) {
	if v == nil || v.detached.Load() {
		return 0, 0
	}
	if !v.builtOnce.Load() && v.surf != nil {
		v.rebuildFrame()
	}
	if !v.nodeAlive(v.rootNode) {
		return 0, 0
	}
	v.layoutGen = max(v.layoutGen, 1)
	if maxW <= 0 {
		maxW = math.MaxFloat32 / 4
	}
	if maxH <= 0 {
		maxH = math.MaxFloat32 / 4
	}
	target := v.rootNode
	if fc := v.hdr(v.rootNode).FirstChild; fc != 0 && v.hdr(fc).NextSibling == 0 {
		target = fc
	}
	w, h, _ = v.measureNode(target, maxW, maxH, false, false, v.surf != nil && v.surf.Env().RightToLeft)
	return w, h
}

func (v *Root) reportFitContentSize() {
	if v == nil || v.surf == nil || !v.surf.HasContentSize() {
		return
	}
	_, maxW := v.surf.FitWidth()
	w, h := v.measureFitContent(float32(maxW), 0)
	fw, fh := float64(w), float64(h)
	if !v.hasLastFit || math.Abs(fw-v.lastFitW) > 0.25 || math.Abs(fh-v.lastFitH) > 0.25 {
		v.hasLastFit, v.lastFitW, v.lastFitH = true, fw, fh
		v.surf.ReportContentSize(fw, fh)
	}
}

func (v *Root) fitContentFrame() bool {
	if v == nil || v.detached.Load() {
		return false
	}
	if !v.builtOnce.Load() || v.hasPendingFrameWork() || len(v.dirtyScopes) > 0 {
		v.rebuildFrame()
		return true
	}
	if v.surf != nil && v.surf.HasContentSize() {
		v.reportFitContentSize()
		return true
	}
	return false
}

// FlyoutSpec configures a child OS flyout window opened via Ctx.OpenFlyout.
type FlyoutSpec struct {
	Parent                    *Flyout
	Anchor                    geom.RectF
	Side                      AnchorSide
	Align                     AnchorAlign
	Gap                       int
	Material, FadeIn          bool
	Radius                    float32
	Focusable, Popover, Shadow bool
	MinWidth, MinHeight       int
	MaxWidth, MaxHeight       int
	// OnBeforeClose runs before the flyout closes; returning false cancels the close.
	OnBeforeClose func() bool
	// OnClosed runs once after the flyout has closed.
	OnClosed func()
}

type flyoutBeforeCloseListener struct {
	id uint64
	fn func() bool
}

type flyoutCloseListener struct {
	id uint64
	fn func()
}

// Flyout controls a child OS flyout window opened via Ctx.OpenFlyout.
type Flyout struct {
	f             rt.Flyout
	view          *Root
	once          sync.Once
	mu            sync.Mutex
	closed        bool
	nextSubID     uint64
	onBeforeClose []flyoutBeforeCloseListener
	onClosed      []flyoutCloseListener
}

func (h *Flyout) handleBeforeClose() bool {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return true
	}
	subs := append([]flyoutBeforeCloseListener(nil), h.onBeforeClose...)
	h.mu.Unlock()
	for _, s := range subs {
		if s.fn != nil && !s.fn() {
			return false
		}
	}
	return true
}

func (h *Flyout) handleClose() {
	h.once.Do(func() {
		h.mu.Lock()
		h.closed = true
		subs := append([]flyoutCloseListener(nil), h.onClosed...)
		h.onClosed = nil
		h.onBeforeClose = nil
		h.mu.Unlock()
		h.view.Detach()
		for _, s := range subs {
			if s.fn != nil {
				s.fn()
			}
		}
	})
}
func (h *Flyout) with(fn func(rt.Flyout)) {
	if h != nil && h.f != nil {
		fn(h.f)
	}
}
func (h *Flyout) Show(focus bool) { h.with(func(f rt.Flyout) { f.Show(focus) }) }
func (h *Flyout) Focus()          { h.with(func(f rt.Flyout) { f.Focus() }) }
func (h *Flyout) Invalidate()     { h.with(func(f rt.Flyout) { f.Invalidate() }) }

// OnBeforeClose registers a cancelable close listener; returning false vetoes closing.
// Returns an unsubscribe function that removes the listener if called before close.
func (h *Flyout) OnBeforeClose(fn func() bool) (off func()) {
	if h == nil || fn == nil {
		return func() {}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	h.nextSubID++
	id := h.nextSubID
	h.onBeforeClose = append(h.onBeforeClose, flyoutBeforeCloseListener{id: id, fn: fn})
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		for i, s := range h.onBeforeClose {
			if s.id == id {
				h.onBeforeClose = append(h.onBeforeClose[:i], h.onBeforeClose[i+1:]...)
				break
			}
		}
		h.mu.Unlock()
	}
}

// OnClosed registers fn to run once after the flyout closes and returns an unsubscribe
// function that removes the listener if called before close.
func (h *Flyout) OnClosed(fn func()) (off func()) {
	if h == nil || fn == nil {
		return func() {}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	h.nextSubID++
	id := h.nextSubID
	h.onClosed = append(h.onClosed, flyoutCloseListener{id: id, fn: fn})
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		for i, s := range h.onClosed {
			if s.id == id {
				h.onClosed = append(h.onClosed[:i], h.onClosed[i+1:]...)
				break
			}
		}
		h.mu.Unlock()
	}
}
// CanSetAnchor reports whether SetAnchor can reposition this flyout in place
// on the active platform (false when closed or on Wayland compositors lacking
// xdg_popup v3 reposition support).
func (h *Flyout) CanSetAnchor() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed || h.f == nil {
		return false
	}
	if cap, ok := h.f.(interface{ CanSetAnchor() bool }); ok {
		return cap.CanSetAnchor()
	}
	return true
}

// RelativeBounds returns the flyout's actual content rectangle in its parent
// window's content-DIP coordinates when supported by the active backend.
func (h *Flyout) RelativeBounds() (geom.RectF, bool) {
	if h == nil {
		return geom.RectF{}, false
	}
	h.mu.Lock()
	closed := h.closed
	f := h.f
	h.mu.Unlock()
	if closed || f == nil {
		return geom.RectF{}, false
	}
	if cap, ok := f.(interface{ RelativeBounds() ([4]float64, bool) }); ok {
		if r, ok := cap.RelativeBounds(); ok {
			return geom.RectF{X: r[0], Y: r[1], W: r[2], H: r[3]}, true
		}
	}
	return geom.RectF{}, false
}
func (h *Flyout) SetAnchor(a geom.RectF) {
	h.with(func(f rt.Flyout) { f.SetAnchor([4]float64{a.X, a.Y, a.W, a.H}) })
}
func (h *Flyout) Close() { h.with(func(f rt.Flyout) { f.Close() }) }

// OpenFlyout opens a child OS flyout anchored to this View's window (or spec.Parent),
// sharing text, GPU resources, and active Provide context. Returns nil when headless or unsupported.
func (v *Root) OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout {
	if v == nil || v.detached.Load() || root == nil || v.surf == nil {
		return nil
	}
	var inherited []contextEntry
	if len(v.ctx.ctxStack) > 0 {
		inherited = slices.Clone(v.ctx.ctxStack)
	} else if sc := v.dispatchScope; sc != 0 && int(sc) < len(v.scopes) && v.scopes[sc].alive {
		inherited = v.assembleScopeContext(sc, nil)
	}
	wrappedRoot := root
	if len(inherited) > 0 {
		wrappedRoot = func(cc *Ctx) {
			for _, ent := range inherited {
				cc.pushContextEntry(ent)
			}
			defer cc.popContextCount(len(inherited))
			root(cc)
		}
	}
	childSurf := rt.NewSurface(nil, 200, 200, v.surf.Scale())
	childSurf.SetResources(v.surf.ResolvedResources())
	childOpts := v.opts
	childOpts.DisableDevControl = true
	childView, _ := bindSurface(wrappedRoot, childOpts, func() (*rt.Surface, error) { return childSurf, nil }, v.textSys)
	rSpec := rt.FlyoutSpec{
		Anchor: [4]float64{spec.Anchor.X, spec.Anchor.Y, spec.Anchor.W, spec.Anchor.H},
		Side:   uint8(spec.Side), Align: uint8(spec.Align),
		Gap: spec.Gap, Material: spec.Material, Radius: float64(spec.Radius), FadeIn: spec.FadeIn,
		Focusable: spec.Focusable, Popover: spec.Popover, Shadow: spec.Shadow,
		MinWidth: spec.MinWidth, MinHeight: spec.MinHeight, MaxWidth: spec.MaxWidth, MaxHeight: spec.MaxHeight,
	}
	if spec.Parent != nil {
		rSpec.Parent = spec.Parent.f
	}
	f := v.surf.OpenFlyout(rSpec, childSurf)
	if f == nil {
		childView.Detach()
		childSurf.Destroy()
		return nil
	}
	h := &Flyout{f: f, view: childView}
	if spec.OnBeforeClose != nil {
		_ = h.OnBeforeClose(spec.OnBeforeClose)
	}
	if spec.OnClosed != nil {
		_ = h.OnClosed(spec.OnClosed)
	}
	f.OnBeforeClose(h.handleBeforeClose)
	f.OnClosed(h.handleClose)
	return h
}

// OpenFlyout opens a child OS flyout anchored to c's window (or spec.Parent).
func (c *Ctx) OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout {
	if c == nil || c.v == nil {
		return nil
	}
	return c.v.OpenFlyout(spec, root)
}
