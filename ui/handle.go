package ui

import (
	"fmt"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
)

// Node is a 16 B pointer-free value identifying a reconciled node during build.
type Node struct {
	c   *Ctx
	id  NodeID
	gen uint32
}

var _ = [1]struct{}{}[unsafe.Sizeof(Node{})-16]

func (h Node) Valid() bool { return h.ok() }

func newHandle(c *Ctx, kind nodeKind) Node {
	h, _ := newHandleFlag(c, kind)
	return h
}

func newHandleFlag(c *Ctx, kind nodeKind) (Node, bool) {
	if c == nil || c.v == nil || c.curParent == 0 {
		return Node{}, false
	}
	id, reused := c.v.reconcileChild(c.curParent, 0, kind)
	h := Node{c: c, id: id, gen: c.v.hdr(id).Gen}
	if c.effectiveEnvDisabled(true) {
		c.v.hdr(id).Flags |= nodeFlagDisabled
		if !reused {
			c.v.markFocusNode(id)
		}
	}
	return h, reused
}

func Box(c *Ctx) Node                    { return newHandle(c, nodeBox) }
func Row(c *Ctx) Node                    { return newHandle(c, nodeRow) }
func Col(c *Ctx) Node                    { return newHandle(c, nodeCol) }
func Wrap(c *Ctx) Node                   { return newHandle(c, nodeWrap) }
func Grid(c *Ctx) Node                   { return newHandle(c, nodeGrid) }
func ZStack(c *Ctx) Node                 { return newHandle(c, nodeZStack) }
func Custom(c *Ctx, l CustomLayout) Node { return Box(c).customLayout(l) }

func Spacer(c *Ctx) Node {
	h := newHandle(c, nodeSpacer)
	if h.id != 0 {
		v := h.c.v
		st := v.sty(h.id)
		st.W = Fill
		st.H = Fill
		for p := v.hdr(h.id).Parent; p != 0 && v.nodeAlive(p); p = v.hdr(p).Parent {
			pk := v.hdr(p).Kind
			if pk == nodeScope {
				continue
			}
			if pk == nodeRow {
				st.H = Px(0)
			} else if pk == nodeCol {
				st.W = Px(0)
			}
			break
		}
	}
	return h
}

func Text(c *Ctx, s string, styles ...TextStyle) Node {
	var st TextStyle
	for _, x := range styles {
		st = mergeTextStyleOver(st, x)
	}
	return buildTextNode(c, s, nil, st)
}

// Textf creates a text node formatted with fmt.Sprintf(format, args...).
// It inherits ambient WithTextStyle and WithFg values identically to Text and
// supports fluent styling (.FontSize, .Weight, .Fg, .TextStyle, etc.).
// Reactive values are not implicitly unwrapped; read State explicitly via s.Get(c).
func Textf(c *Ctx, format string, args ...any) Node {
	return buildTextNode(c, fmt.Sprintf(format, args...), nil, TextStyle{})
}

func TextSource(c *Ctx, src *text.Source, styles ...TextStyle) Node {
	var st TextStyle
	for _, x := range styles {
		st = mergeTextStyleOver(st, x)
	}
	return buildTextNode(c, "", src, st)
}

func buildTextNode(c *Ctx, s string, src *text.Source, style TextStyle) Node {
	h, reused := newHandleFlag(c, nodeText)
	if h.id == 0 {
		return h
	}
	v := h.c.v
	if c != nil {
		if envStyle := c.effectiveEnvTextStyle(true); envStyle != (TextStyle{}) {
			style = mergeTextStyleOver(envStyle, style)
		}
	}
	tx := v.ensureText(h.id)
	srcVer := tx.srcVer
	if src != nil {
		srcVer = src.Version()
	}
	if tx.reusedPending {
		tx.style = style
		if tx.src != src || (src == nil && tx.str != s) || (src != nil && tx.srcVer != srcVer) {
			tx.src, tx.dirty = src, true
			if src == nil {
				tx.str, tx.doc, tx.srcVer = s, nil, 0
			} else {
				tx.str = ""
			}
			v.markNodeDirty(h.id, nodeDirtyLayout)
		}
	} else if !reused || tx.style != style || tx.src != src || (src == nil && tx.str != s) || (src != nil && tx.srcVer != srcVer) {
		tx.src, tx.style, tx.dirty = src, style, true
		if src == nil {
			tx.str, tx.doc, tx.srcVer = s, nil, 0
		} else {
			tx.str = ""
		}
		v.markNodeDirty(h.id, nodeDirtyLayout)
	}
	if c != nil {
		if fg, ok := c.effectiveEnvFg(true); ok {
			h = h.Fg(fg)
		}
	}
	return h
}

func (h Node) Size(w, hSize Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpSize, sz: w, sz2: hSize})
		}
		st := h.c.v.sty(h.id)
		if st.W != w || st.H != hSize {
			st.W, st.H = w, hSize
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) Fill() Node { return h.Size(Fill, Fill) }
func (h Node) W(w Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpW, sz: w})
			h.c.v.withExtSuppress(func() { h.Size(w, h.c.v.sty(h.id).H) })
			return h
		}
		return h.Size(w, h.c.v.sty(h.id).H)
	}
	return h
}
func (h Node) H(s Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpH, sz: s})
			h.c.v.withExtSuppress(func() { h.Size(h.c.v.sty(h.id).W, s) })
			return h
		}
		return h.Size(h.c.v.sty(h.id).W, s)
	}
	return h
}
func (h Node) Pad(e Edge) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpPad, edge: e})
		}
		st := h.c.v.sty(h.id)
		next := e
		if st.PadLogicalMask&1 != 0 {
			next.Left = st.Pad.Left
		}
		if st.PadLogicalMask&2 != 0 {
			next.Right = st.Pad.Right
		}
		if st.Pad != next {
			st.Pad = next
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) PadAll(dp float32) Node          { return h.Pad(EdgeAll(dp)) }
func (h Node) PadXY(x, y float32) Node         { return h.Pad(EdgeXY(x, y)) }
func (h Node) PadTRBL(t, r, b, l float32) Node { return h.Pad(EdgeTRBL(t, r, b, l)) }
func (h Node) PadStart(dp float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpPadStart, f0: dp})
		}
		st := h.c.v.sty(h.id)
		if st.Pad.Left != dp || st.PadLogicalMask&1 == 0 {
			st.Pad.Left = dp
			st.PadLogicalMask |= 1
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) PadEnd(dp float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpPadEnd, f0: dp})
		}
		st := h.c.v.sty(h.id)
		if st.Pad.Right != dp || st.PadLogicalMask&2 == 0 {
			st.Pad.Right = dp
			st.PadLogicalMask |= 2
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) Gap(dp float32) Node { return h.RowColGap(dp, dp) }
func (h Node) RowColGap(row, col float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpRowColGap, f0: row, f1: col})
		}
		if st := h.c.v.sty(h.id); st.GapRow != row || st.GapCol != col {
			st.GapRow, st.GapCol = row, col
			if h.c.v.hdr(h.id).FirstChild != 0 && !h.c.v.isExtDirtyDeferred(h.id) && (!h.c.v.inScopeBuild || h.c.v.hdr(h.id).Flags&nodeFlagReusedBuild == 0) {
				h.c.v.invalidateChildScopeCaches(h.id)
			}
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) Align(main, cross Align) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAlign, u: uint32(main), u2: uint32(cross)})
		}
		if st := h.c.v.sty(h.id); st.MainAlign != main || st.CrossAlign != cross {
			crossChanged := st.CrossAlign != cross
			st.MainAlign, st.CrossAlign = main, cross
			if crossChanged && h.c.v.hdr(h.id).FirstChild != 0 && !h.c.v.isExtDirtyDeferred(h.id) && (!h.c.v.inScopeBuild || h.c.v.hdr(h.id).Flags&nodeFlagReusedBuild == 0) {
				h.c.v.invalidateChildScopeCaches(h.id)
			}
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) Center() Node { return h.Align(AlignCenter, AlignCenter) }
func (h Node) Cross(cross Align) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpCross, u: uint32(cross)})
			h.c.v.withExtSuppress(func() { h.Align(h.c.v.sty(h.id).MainAlign, cross) })
			return h
		}
		return h.Align(h.c.v.sty(h.id).MainAlign, cross)
	}
	return h
}
func (h Node) Justify(main Align) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpJustify, u: uint32(main)})
			h.c.v.withExtSuppress(func() { h.Align(main, h.c.v.sty(h.id).CrossAlign) })
			return h
		}
		return h.Align(main, h.c.v.sty(h.id).CrossAlign)
	}
	return h
}
func (h Node) AlignSelf(a Align) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAlignSelf, u: uint32(a)})
		}
		h.c.v.sty(h.id).AlignSelf, h.c.v.sty(h.id).HasAlignSelf = a, true
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) AlignContent(a Align) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAlignContent, u: uint32(a)})
		}
		h.c.v.sty(h.id).AlignContent = a
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) MinW(w Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpMinW, sz: w})
		}
		h.c.v.sty(h.id).MinW = w
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) MinH(s Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpMinH, sz: s})
		}
		h.c.v.sty(h.id).MinH = s
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) MaxW(w Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpMaxW, sz: w})
		}
		h.c.v.sty(h.id).MaxW = w
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) MaxH(s Size) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpMaxH, sz: s})
		}
		h.c.v.sty(h.id).MaxH = s
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Aspect(ratio float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAspect, f0: ratio})
		}
		h.c.v.sty(h.id).Aspect = max(ratio, 0)
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Shrink(weight float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpShrink, f0: weight})
		}
		h.c.v.sty(h.id).Shrink, h.c.v.sty(h.id).HasShrink = max(weight, 0), true
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) setGrid(fn func(*gridTracksState)) Node {
	if h.ok() {
		v := h.c.v
		g := v.grids[h.id]
		fn(&g)
		setNodeSparse(v, h.id, sparseGrid, &v.grids, g)
		v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) GridCols(tracks ...Track) Node {
	return h.setGrid(func(g *gridTracksState) { g.cols = append(g.cols[:0], tracks...) })
}
func (h Node) GridRows(tracks ...Track) Node {
	return h.setGrid(func(g *gridTracksState) { g.rows = append(g.rows[:0], tracks...) })
}
func (h Node) GridAutoRows(t Track) Node {
	return h.setGrid(func(g *gridTracksState) { g.autoRow = t })
}
func (h Node) GridAutoCols(t Track) Node {
	return h.setGrid(func(g *gridTracksState) { g.autoCol = t })
}
func (h Node) GridAutoFlow(f GridAutoFlow) Node {
	if h.ok() {
		h.c.v.sty(h.id).GridFlow = f
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) GridPlacement(colStart, rowStart, colSpan, rowSpan int) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpGridPlacement, i: colStart, i2: rowStart, i3: colSpan, i4: rowSpan})
		}
		st := h.c.v.sty(h.id)
		st.GridColStart, st.GridRowStart = int16(max(colStart, 0)), int16(max(rowStart, 0))
		st.GridColSpan, st.GridRowSpan = uint16(max(colSpan, 1)), uint16(max(rowSpan, 1))
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Span(cols, rows int) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpSpan, i: cols, i2: rows})
			h.c.v.withExtSuppress(func() {
				st := h.c.v.sty(h.id)
				h.GridPlacement(int(st.GridColStart), int(st.GridRowStart), cols, rows)
			})
			return h
		}
		st := h.c.v.sty(h.id)
		return h.GridPlacement(int(st.GridColStart), int(st.GridRowStart), cols, rows)
	}
	return h
}
func (h Node) Collapsed() Node {
	if h.ok() {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpCollapsed})
		}
		v.hdr(h.id).Flags |= nodeFlagCollapsed
		if !v.isExtDirtyDeferred(h.id) && len(v.portals) > 0 {
			v.portalStackDirty = true
		}
		v.markFocusNode(h.id)
		v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Dir(d Dir) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpDir, u: uint32(d)})
		}
		hdr := h.c.v.hdr(h.id)
		if hdr.Dir != d {
			hdr.Dir = d
			if hdr.FirstChild != 0 && !h.c.v.isExtDirtyDeferred(h.id) && (!h.c.v.inScopeBuild || hdr.Flags&nodeFlagReusedBuild == 0) {
				h.c.v.invalidateChildScopeCaches(h.id)
			}
			h.c.v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}

func (h Node) modText(fn func(*textNodeState) bool) Node {
	if tx := h.curText(); tx != nil && fn(tx) && !tx.reusedPending {
		tx.dirty = true
		h.c.v.markNodeDirty(h.id, nodeDirtyLayout)
	}
	return h
}
func (h Node) TextOpts(o TextOpts) Node {
	return h.modText(func(tx *textNodeState) bool {
		if tx.opts.equal(o) {
			return false
		}
		tx.opts = o
		return true
	})
}
func (h Node) MaxLines(n int) Node {
	return h.modText(func(tx *textNodeState) bool {
		if tx.opts.MaxLines == n {
			return false
		}
		tx.opts.MaxLines = n
		return true
	})
}
func (h Node) Truncate(m TruncateMode) Node {
	return h.modText(func(tx *textNodeState) bool {
		if tx.opts.Truncate == m {
			return false
		}
		tx.opts.Truncate = m
		return true
	})
}
func (h Node) NoWrap() Node {
	return h.modText(func(tx *textNodeState) bool {
		if tx.opts.NoWrap {
			return false
		}
		tx.opts.NoWrap = true
		return true
	})
}
func (h Node) TextAlign(a TextAlign) Node {
	return h.modText(func(tx *textNodeState) bool {
		if tx.opts.Align == a {
			return false
		}
		tx.opts.Align = a
		return true
	})
}
func (h Node) curText() *textNodeState {
	if h.ok() {
		return h.c.v.nodeText(h.id)
	}
	return nil
}
func (h Node) Pos(x, y float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpPos, f0: x, f1: y})
		}
		h.c.v.sty(h.id).PosX, h.c.v.sty(h.id).PosY = x, y
		h.c.v.hdr(h.id).Flags |= nodeFlagExplicitPos | nodeFlagFloat
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Absolute() Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpAbsolute})
		}
		h.c.v.hdr(h.id).Flags |= nodeFlagFloat
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Inset(e Edge) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpInset, edge: e})
		}
		st := h.c.v.sty(h.id)
		st.Inset, st.InsetMask = e, 0xF
		h.c.v.hdr(h.id).Flags |= nodeFlagFloat
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) InsetTop(dp float32) Node    { return h.setInsetBit(0, dp) }
func (h Node) InsetRight(dp float32) Node  { return h.setInsetBit(1, dp) }
func (h Node) InsetBottom(dp float32) Node { return h.setInsetBit(2, dp) }
func (h Node) InsetLeft(dp float32) Node   { return h.setInsetBit(3, dp) }
func (h Node) setInsetBit(axis uint8, dp float32) Node {
	if h.ok() {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpInsetBit, u: uint32(axis), f0: dp})
		}
		st := h.c.v.sty(h.id)
		ptrs := [4]*float32{&st.Inset.Top, &st.Inset.Right, &st.Inset.Bottom, &st.Inset.Left}
		*ptrs[axis] = dp
		st.InsetMask |= 1 << axis
		h.c.v.hdr(h.id).Flags |= nodeFlagFloat
		h.c.v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) anchorTo(target *Ref, opts ...AnchorOpts) Node {
	if h.ok() && target != nil {
		var o AnchorOpts
		if len(opts) > 0 {
			o = opts[0]
		}
		v := h.c.v
		next := anchorNodeState{target: target, opts: o}
		prev, hadPrev := v.anchors[h.id]
		setNodeSparse(v, h.id, sparseAnchor, &v.anchors, next)
		v.hdr(h.id).Flags |= nodeFlagAnchor | nodeFlagFloat
		if !hadPrev || prev != next {
			v.markNodeDirty(h.id, nodeDirtyLayout)
		} else {
			v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) customLayout(l CustomLayout) Node {
	if h.ok() && l != nil {
		v := h.c.v
		prev, hadPrev := v.customs[h.id]
		setNodeSparse(v, h.id, sparseCustom, &v.customs, l)
		v.sty(h.id).HasCustom = true
		if !hadPrev || !safeDynamicContextEqual(prev, l) {
			v.markNodeDirty(h.id, nodeDirtyLayout)
		} else {
			v.markLayoutFacetDirty(h.id)
		}
	}
	return h
}
func (h Node) OnLayout(fn func(bounds, visible geom.RectF)) Node {
	if h.ok() && fn != nil {
		v := h.c.v
		if v.isExtTarget(h.id) {
			v.recordExtOp(h.id, extOp{kind: extOpOnLayout, fn: fn})
		}
		if v.sty(h.id).HasOnLayout {
			fn = chain2(v.onLayouts[h.id], fn)
		}
		setNodeSparse(v, h.id, sparseOnLayout, &v.onLayouts, fn)
		v.sty(h.id).HasOnLayout = true
	}
	return h
}
func (h Node) Scroll(opts ...ScrollOpts) Node {
	if !h.ok() {
		return h
	}
	var o ScrollOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Axes == 0 {
		o.Axes = ScrollVertical
	}
	v := h.c.v
	hadScroll := v.scrolls[h.id] != nil
	sn := ensureNodeSparsePtr(v, h.id, sparseScroll, &v.scrolls)
	prevState, prevAxes := sn.state, sn.opts.Axes
	changed := false
	if hadScroll {
		if prevState != o.State {
			changed = true
			if prevState == nil {
				v.releaseScrollNodeChannels(h.id)
			} else {
				sn.chX, sn.chY = 0, 0
			}
		} else if prevAxes != 0 && prevAxes != o.Axes {
			changed = true
			if prevState == nil {
				if o.Axes&ScrollHorizontal == 0 && sn.chX.Valid() {
					v.releaseChannelFull(sn.chX)
					sn.chX = 0
				}
				if o.Axes&ScrollVertical == 0 && sn.chY.Valid() {
					v.releaseChannelFull(sn.chY)
					sn.chY = 0
				}
			}
		}
	}
	sn.opts, sn.state = o, o.State
	v.sty(h.id).HasScroll = true
	v.hdr(h.id).HitFlags |= 256 // hit.FlagScrollable
	if changed {
		v.markNodeDirty(h.id, nodeDirtyLayout|nodeDirtySubtreeEmit)
	} else {
		v.markLayoutFacetDirty(h.id)
	}
	return h
}
func (h Node) Sticky(opts StickyOpts) Node {
	if h.ok() {
		v := h.c.v
		prev, hadPrev := v.stickies[h.id]
		setNodeSparse(v, h.id, sparseSticky, &v.stickies, opts)
		if !hadPrev || prev != opts {
			v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
		} else {
			v.markVisualFacetDirty(h.id)
		}
	}
	return h
}

// UpdateAccess reads the node's existing Access metadata (or zero Access),
// invokes fn(&a), and stores the updated metadata via Access(a).
func (h Node) UpdateAccess(fn func(*Access)) Node {
	if h.ok() && fn != nil {
		v := h.c.v
		isExt := v.isExtTarget(h.id)
		if isExt {
			v.recordExtOp(h.id, extOp{kind: extOpUpdateAccess, fn: fn})
		}
		var a Access
		if v.hdr(h.id).SparseMask&sparseAccess != 0 {
			a = v.accesses[h.id]
		}
		fn(&a)
		if isExt {
			v.withExtSuppress(func() { h.Access(a) })
			return h
		}
		return h.Access(a)
	}
	return h
}

// IsDisabled reports whether h is currently disabled (explicitly or via EnvDisabled).
func (h Node) IsDisabled() bool {
	return h.ok() && h.c.v.isNodeDisabled(h.id)
}

func (h Node) Body(fn func()) Node {
	if h.ok() && fn != nil {
		// Re-entrant: when already declaring this node's children (e.g. a kit
		// control declared internal parts and then invokes a caller render
		// callback that calls parts.Root.Body), append into the open frame
		// instead of re-opening it, which would detach the earlier children.
		n := len(h.c.buildFrames)
		if n > 0 && h.c.buildFrames[n-1].parent == h.id {
			fn()
			return h
		}
		if n > 0 {
			if st := h.c.buildFrames[n-1].findBodyStash(h.id); st != nil {
				h.c.v.pushParentResume(h.c, h.id, st)
				fn()
				h.c.v.popParentBody(h.c)
				return h
			}
		}
		h.c.v.pushParent(h.c, h.id)
		fn()
		h.c.v.popParentBody(h.c)
	}
	return h
}
