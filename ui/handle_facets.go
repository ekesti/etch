package ui

import (
	"ekesti.dev/etch/internal/rt/hit"
)

func (h Node) ok() bool {
	return h.id != 0 && h.c != nil && h.c.v != nil && h.c.v.nodeAlive(h.id) && h.c.v.hdr(h.id).Gen == h.gen
}

func (v *Root) ensureTransform(id NodeID) *transformNodeState {
	if v.transforms == nil {
		v.transforms = make(map[NodeID]*transformNodeState, 8)
	}
	v.hdr(id).SparseMask |= sparseTransform
	tr := v.transforms[id]
	if tr == nil {
		tr = &transformNodeState{sx: 1, sy: 1}
		setNodeSparse(v, id, sparseTransform, &v.transforms, tr)
	}
	v.vis(id).HasTransform = true
	return tr
}

func (h Node) Portal(opts PortalOpts) Node {
	if h.ok() {
		v := h.c.v
		setNodeSparse(v, h.id, sparsePortal, &v.portals, opts)
		hdr := v.hdr(h.id)
		hdr.Flags |= nodeFlagPortal | nodeFlagFloat
		hdr.HitFlags |= uint16(hit.FlagOpaque)
		if opts.ModalExempt {
			hdr.HitFlags |= uint16(hit.FlagModalExempt)
		} else {
			hdr.HitFlags &^= uint16(hit.FlagModalExempt)
		}
		if opts.ZOrder != 0 {
			v.setNodeZOrder(h.id, opts.ZOrder)
		}
		v.markLayoutFacetDirty(h.id)
		if opts.FocusTrap {
			h = h.focusTrap()
		}
		if opts.AnchorRef != nil {
			h = h.anchorTo(opts.AnchorRef, opts.Anchor)
		}
		v.upsertPortalStack(h.id, opts)
	}
	return h
}

func (h Node) BgBrush(b Brush) Node {
	if h.ok() {
		v := h.c.v
		det := b.detached()
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpBgBrush, fn: det})
		}
		setNodeSparse(v, h.id, sparseBrush, &v.brushes, det)
		v.vis(h.id).HasBrush = det.Active()
		v.markVisualFacetDirty(h.id)
	}
	return h
}

func (v *Root) markFacetDirty(id NodeID, bits uint8) {
	if v.isExtDirtyDeferred(id) {
		return
	}
	if !v.inScopeBuild || v.hdr(id).Flags&nodeFlagReusedBuild == 0 {
		v.markNodeDirty(id, bits)
	}
}

func (v *Root) markVisualFacetDirty(id NodeID) {
	v.markFacetDirty(id, nodeDirtySubtreeEmit)
}

func (v *Root) markLayoutFacetDirty(id NodeID) {
	v.markFacetDirty(id, nodeDirtyLayout)
}

func (h Node) setColorFacet(col Color, isBg bool) Node {
	if !h.ok() {
		return h
	}
	v := h.c.v
	if v.isExtTarget(h.id) {
		v.recordExtOp(h.id, extOp{kind: extOpColor, b: isBg, col: col})
	}
	if isBg {
		v.vis(h.id).BgRGBA, v.vis(h.id).HasBg = col.Premul(), true
	} else {
		v.vis(h.id).FgRGBA, v.vis(h.id).HasFg = col.Premul(), true
	}
	if col.exprHandle() != 0 {
		cb := v.colorBinds[h.id]
		if isBg {
			cb.bg = col
		} else {
			cb.fg = col
		}
		setNodeSparse(v, h.id, sparseColorBind, &v.colorBinds, cb)
	} else if v.hdr(h.id).SparseMask&sparseColorBind != 0 {
		cb := v.colorBinds[h.id]
		if isBg {
			cb.bg = Color{}
		} else {
			cb.fg = Color{}
		}
		hasBorderBind := v.hdr(h.id).SparseMask&sparseBorder != 0 && v.borders[h.id].Color.exprHandle() != 0
		if cb.bg.exprHandle() == 0 && cb.fg.exprHandle() == 0 && !hasBorderBind {
			delSparse(v.colorBinds, h.id)
			v.hdr(h.id).SparseMask &^= sparseColorBind
		} else {
			v.colorBinds[h.id] = cb
		}
	}
	v.markVisualFacetDirty(h.id)
	return h
}
func (h Node) Bg(col Color) Node { return h.setColorFacet(col, true) }
func (h Node) Fg(col Color) Node { return h.setColorFacet(col, false) }

func (h Node) Opacity(alpha float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpOpacity, f0: alpha})
		}
		v.vis(h.id).Opacity = clamp01(alpha)
		v.vis(h.id).HasOpacity = true
		if v.hdr(h.id).SparseMask&sparseTransform != 0 {
			if tr := v.transforms[h.id]; tr != nil {
				tr.chOpacity = Channel{}
			}
		}
		v.markVisualFacetDirty(h.id)
	}
	return h
}

func (h Node) Radius(r float32) Node { return h.Corners(r, r, r, r) }

func (h Node) Corners(tl, tr, br, bl float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpCorners, f0: tl, f1: tr, f2: br, f3: bl})
		}
		v.vis(h.id).Radii = [4]float32{max(tl, 0), max(tr, 0), max(br, 0), max(bl, 0)}
		if v.hdr(h.id).SparseMask&sparseTransform != 0 {
			if xf := v.transforms[h.id]; xf != nil {
				xf.chRadius = Channel{}
			}
		}
		v.markVisualFacetDirty(h.id)
	}
	return h
}

func (h Node) CornerStyle(cs CornerStyle) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpCornerStyle, u: uint32(cs)})
		}
		h.c.v.hdr(h.id).CornerStyle = cs
		h.c.v.markVisualFacetDirty(h.id)
	}
	return h
}

func borderAffectsLayout(b Border) bool {
	return b.active() && borderInwardFactor(b.Position) > 0
}

func applyBoundBorderWidth(b *Border, tr *transformNodeState) {
	if tr != nil && tr.hasBorderW {
		bw := max(tr.chBorderW.val, 0)
		if tr.chBorderW.handle != 0 && bw <= 0 {
			bw = 1e-4
		}
		b.Width = bw
	}
}

func (h Node) Border(b Border) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpBorder, fn: b})
		}
		prev := v.borders[h.id]
		if v.hdr(h.id).SparseMask&sparseTransform != 0 {
			applyBoundBorderWidth(&b, v.transforms[h.id])
		}
		setNodeSparse(v, h.id, sparseBorder, &v.borders, b)
		if b.Color.exprHandle() != 0 {
			setNodeSparse(v, h.id, sparseColorBind, &v.colorBinds, v.colorBinds[h.id])
		} else if v.hdr(h.id).SparseMask&sparseColorBind != 0 {
			cb := v.colorBinds[h.id]
			if cb.bg.exprHandle() == 0 && cb.fg.exprHandle() == 0 {
				delSparse(v.colorBinds, h.id)
				v.hdr(h.id).SparseMask &^= sparseColorBind
			}
		}
		v.vis(h.id).HasBorder = b.active()
		dirty := nodeDirtySubtreeEmit
		if borderAffectsLayout(prev) || borderAffectsLayout(b) {
			dirty |= nodeDirtyLayout
		}
		v.markFacetDirty(h.id, dirty)
	}
	return h
}

func (h Node) Shadow(shadows ...Shadow) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			cp := append([]Shadow(nil), shadows...)
			v.recordExtOp(h.id, extOp{kind: extOpShadow, fn: cp})
		}
		if len(shadows) == 0 {
			delSparse(v.shadows, h.id)
			v.hdr(h.id).SparseMask &^= sparseShadow
			v.vis(h.id).HasShadow = false
		} else {
			setNodeSparse(v, h.id, sparseShadow, &v.shadows, append(v.shadows[h.id][:0], shadows...))
			v.vis(h.id).HasShadow = true
		}
		v.markVisualFacetDirty(h.id)
	}
	return h
}

func (h Node) Filters(filters ...Filter) Node {
	if h.ok() {
		f := h.c.v.filters[h.id]
		f.filters = append(f.filters[:0], filters...)
		setNodeSparse(h.c.v, h.id, sparseFilter, &h.c.v.filters, f)
		h.c.v.vis(h.id).Isolate = true
		h.c.v.markVisualFacetDirty(h.id)
	}
	return h
}

func (h Node) BackdropFilters(filters ...Filter) Node {
	if h.ok() {
		f := h.c.v.filters[h.id]
		f.backdrop = append(f.backdrop[:0], filters...)
		setNodeSparse(h.c.v, h.id, sparseFilter, &h.c.v.filters, f)
		h.c.v.markVisualFacetDirty(h.id)
	}
	return h
}

func (h Node) Clip(mode ClipMode) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpClip, u: uint32(mode)})
		}
		h.c.v.hdr(h.id).ClipMode = mode
		h.c.v.markVisualFacetDirty(h.id)
	}
	return h
}

func (h Node) Isolate(blend BlendMode) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpIsolate, u: uint32(blend)})
		}
		h.c.v.vis(h.id).Blend, h.c.v.vis(h.id).Isolate = blend, true
		h.c.v.markVisualFacetDirty(h.id)
	}
	return h
}

// Cache opts this node's subtree into L0 static offscreen bitmap caching.
// Calling h.Cache() with no arguments enables CacheLayer; pass CacheScaled to
// retain the cached texture across smooth scaling, or CacheNone to disable.
func (h Node) Cache(mode ...CacheMode) Node {
	m := CacheLayer
	if len(mode) > 0 {
		m = mode[0]
	}
	if h.ok() {
		vis := h.c.v.vis(h.id)
		if vis.CacheMode != m {
			vis.CacheMode = m
			h.c.v.markVisualFacetDirty(h.id)
		}
	}
	return h
}

func (h Node) Translate(x, y float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTranslate, f0: x, f1: y})
		}
		t := v.ensureTransform(h.id)
		t.tx, t.ty, t.chX, t.chY = x, y, Channel{}, Channel{}
		v.markVisualFacetDirty(h.id)
	}
	return h
}
func (h Node) TranslateX(x float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTranslateX, f0: x})
		}
		t := v.ensureTransform(h.id)
		t.tx, t.chX = x, Channel{}
		v.markVisualFacetDirty(h.id)
	}
	return h
}
func (h Node) TranslateY(y float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTranslateY, f0: y})
		}
		t := v.ensureTransform(h.id)
		t.ty, t.chY = y, Channel{}
		v.markVisualFacetDirty(h.id)
	}
	return h
}
func (h Node) Scale(s float32) Node { return h.ScaleXY(s, s) }
func (h Node) ScaleXY(sx, sy float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpScaleXY, f0: sx, f1: sy})
		}
		t := v.ensureTransform(h.id)
		t.sx, t.sy, t.hasScale, t.chSX, t.chSY = sx, sy, true, Channel{}, Channel{}
		v.markVisualFacetDirty(h.id)
	}
	return h
}
func (h Node) Rotate(rad float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpRotate, f0: rad})
		}
		t := v.ensureTransform(h.id)
		t.rot, t.hasRot, t.chRot = rad, true, Channel{}
		v.markVisualFacetDirty(h.id)
	}
	return h
}
func (h Node) TransformOrigin(ox, oy float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTransformOrigin, f0: ox, f1: oy})
		}
		t := v.ensureTransform(h.id)
		t.ox, t.oy, t.hasOrigin = ox, oy, true
		v.markVisualFacetDirty(h.id)
	}
	return h
}
func (h Node) Transform3D(m [16]float32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpTransform3D, fn: m})
		}
		t := v.ensureTransform(h.id)
		t.mat4, t.hasMat4 = m, true
		v.markVisualFacetDirty(h.id)
	}
	return h
}

// NodeBindings is a zero-allocation value wrapper returned by Node.Bind()
// for binding continuous L1 Channel values directly to GPU-animated node properties.
// Call Node() to return to fluent Node chaining, or Body(fn) to declare child nodes directly.
type NodeBindings struct {
	h Node
}

// Bind returns a zero-allocation channel-binding wrapper for h.
func (h Node) Bind() NodeBindings { return NodeBindings{h: h} }

// Node returns the underlying Node so fluent chaining can continue after Bind().
func (b NodeBindings) Node() Node { return b.h }

// Body declares child nodes for the bound container and returns the underlying Node.
// It is equivalent to b.Node().Body(fn).
func (b NodeBindings) Body(fn func()) Node { return b.h.Body(fn) }

func (b NodeBindings) Opacity(alpha Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindOpacity, ch: alpha})
		}
		v.vis(b.h.id).Opacity = clamp01(alpha.val)
		v.vis(b.h.id).HasOpacity = true
		if alpha.handle != 0 {
			v.ensureTransform(b.h.id).chOpacity = alpha
		} else if v.hdr(b.h.id).SparseMask&sparseTransform != 0 {
			if tr := v.transforms[b.h.id]; tr != nil {
				tr.chOpacity = Channel{}
			}
		}
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) Radius(r Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindRadius, ch: r})
		}
		rv := max(r.val, 0)
		v.vis(b.h.id).Radii = [4]float32{rv, rv, rv, rv}
		if r.handle != 0 {
			v.ensureTransform(b.h.id).chRadius = r
		} else if v.hdr(b.h.id).SparseMask&sparseTransform != 0 {
			if xf := v.transforms[b.h.id]; xf != nil {
				xf.chRadius = Channel{}
			}
		}
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) BorderWidth(w Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindBorderWidth, ch: w})
		}
		tr := v.ensureTransform(b.h.id)
		tr.chBorderW, tr.hasBorderW = w, true
		dirty := nodeDirtySubtreeEmit
		if v.hdr(b.h.id).SparseMask&sparseBorder != 0 {
			brd := v.borders[b.h.id]
			prevLayout := borderAffectsLayout(brd)
			applyBoundBorderWidth(&brd, tr)
			v.borders[b.h.id] = brd
			v.vis(b.h.id).HasBorder = brd.active()
			if prevLayout || borderAffectsLayout(brd) {
				dirty |= nodeDirtyLayout
			}
		}
		v.markFacetDirty(b.h.id, dirty)
	}
	return b
}

func (b NodeBindings) BorderOpacity(alpha Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindBorderOpacity, ch: alpha})
		}
		tr := v.ensureTransform(b.h.id)
		tr.chBorderOp, tr.hasBorderOp = alpha, true
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

// ShadowOpacity binds an L1 Channel in [0, 1] that scales the opacity of all
// outer and inset box shadows on this node without triggering L2 rebuilds.
func (b NodeBindings) ShadowOpacity(alpha Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindShadowOpacity, ch: alpha})
		}
		tr := v.ensureTransform(b.h.id)
		tr.chShadowOp, tr.hasShadowOp = alpha, true
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) TranslateX(x Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindTranslateX, ch: x})
		}
		t := v.ensureTransform(b.h.id)
		t.tx, t.chX = x.val, x
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) TranslateY(y Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindTranslateY, ch: y})
		}
		t := v.ensureTransform(b.h.id)
		t.ty, t.chY = y.val, y
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) Scale(s Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindScale, ch: s})
		}
		t := v.ensureTransform(b.h.id)
		t.sx, t.sy, t.hasScale, t.chSX, t.chSY = s.val, s.val, true, s, s
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) ScaleX(sx Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindScaleX, ch: sx})
		}
		t := v.ensureTransform(b.h.id)
		t.sx, t.hasScale, t.chSX = sx.val, true, sx
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) ScaleY(sy Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindScaleY, ch: sy})
		}
		t := v.ensureTransform(b.h.id)
		t.sy, t.hasScale, t.chSY = sy.val, true, sy
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (b NodeBindings) Rotate(rad Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindRotate, ch: rad})
		}
		t := v.ensureTransform(b.h.id)
		t.rot, t.hasRot, t.chRot = rad.val, true, rad
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

// Width binds a visual-only L1 Channel to this node's background, border, and
// clip rect width. It does not alter layout, child sizing, shadows, images,
// SVGs, or hit-test bounds (which remain at the layout rect).
func (b NodeBindings) Width(w Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindWidth, ch: w})
		}
		v.ensureTransform(b.h.id).chW = w
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

// Height binds a visual-only L1 Channel to this node's background, border, and
// clip rect height. It does not alter layout, child sizing, shadows, images,
// SVGs, or hit-test bounds (which remain at the layout rect).
func (b NodeBindings) Height(hF Channel) NodeBindings {
	if b.h.ok() {
		v := b.h.c.v
		if v.isExtTarget(b.h.id) {
			v.recordExtOp(b.h.id, extOp{kind: extOpBindHeight, ch: hF})
		}
		v.ensureTransform(b.h.id).chH = hF
		v.markVisualFacetDirty(b.h.id)
	}
	return b
}

func (h Node) ZOrder(z int32) Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpZOrder, i: int(z)})
		}
		old := v.hdr(h.id).ZOrder
		v.setNodeZOrder(h.id, z)
		if !v.isExtDirtyDeferred(h.id) {
			if old != z {
				v.orderEmitDirty = true
			}
			v.hitOrderDirty = true
		}
		v.markVisualFacetDirty(h.id)
	}
	return h
}

// Apply invokes each non-nil modifier function in fns left-to-right on h and
// returns the resulting Node. Prefer package-level or non-capturing functions
// inside hot lists/loops to avoid per-frame closure allocations.
func (h Node) Apply(fns ...func(Node) Node) Node {
	for _, fn := range fns {
		if fn != nil {
			h = fn(h)
		}
	}
	return h
}
