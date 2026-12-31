package ui

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
)

// Size2D holds resolved 2D dimensions in DIPs for CustomLayout.
type Size2D struct {
	W float32
	H float32
}

// Constraints specifies inclusive min/max bounds in DIPs for CustomLayout measurement.
type Constraints struct {
	MinW, MaxW float32
	MinH, MaxH float32
}

// CustomLayout allows custom 2-pass Measure + Arrange containers inside ui without heap churn.
type CustomLayout interface {
	Measure(lc *LayoutCtx, avail Constraints) Size2D
	Arrange(lc *LayoutCtx, final Size2D)
}

// LayoutCtx is passed synchronously to CustomLayout.Measure and Arrange during layout.
type LayoutCtx struct {
	v          *Root
	parent     NodeID
	insets     Edge
	childBase  int
	childCount int
	rtl        bool
}

// ChildCount returns the number of flow (non-collapsed, non-float) children in the container.
func (lc *LayoutCtx) ChildCount() int {
	if lc == nil {
		return 0
	}
	return lc.childCount
}

// MeasureChild measures child i within Constraints c and returns its clamped Size2D.
func (lc *LayoutCtx) MeasureChild(i int, c Constraints) Size2D {
	if lc == nil || i < 0 || i >= lc.childCount {
		return Size2D{}
	}
	ch := lc.v.customChildScratch[lc.childBase+i]
	maxW, maxH := c.MaxW, c.MaxH
	if maxW <= 0 && c.MinW <= 0 && c.MaxW == 0 {
		maxW = math.MaxFloat32
	}
	if maxH <= 0 && c.MinH <= 0 && c.MaxH == 0 {
		maxH = math.MaxFloat32
	}
	maxW, maxH = max(maxW, c.MinW), max(maxH, c.MinH)
	fw, fh := c.MinW == maxW && maxW < math.MaxFloat32*0.5, c.MinH == maxH && maxH < math.MaxFloat32*0.5
	availW, availH := maxW, maxH
	if fw {
		availW = c.MinW
	}
	if fh {
		availH = c.MinH
	}
	mw, mh, _ := lc.v.measureNode(ch, availW, availH, fw, fh, lc.rtl)
	return Size2D{W: min(max(mw, c.MinW), maxW), H: min(max(mh, c.MinH), maxH)}
}

// PlaceChild positions and sizes flow child i in content-relative DIPs.
func (lc *LayoutCtx) PlaceChild(i int, x, y, w, h float32) {
	if lc == nil || i < 0 || i >= lc.childCount {
		return
	}
	ch := lc.v.customChildScratch[lc.childBase+i]
	px, py := lc.insets.Left+x, lc.insets.Top+y
	if lc.v.deferClipActive {
		prevDef := lc.v.saveDeferWindow()
		lc.v.shiftDeferWindow(px, py)
		lc.v.layoutNodeAt(ch, px, py, max(w, 0), max(h, 0), true, true, true, lc.rtl)
		lc.v.restoreDeferWindow(prevDef)
		return
	}
	lc.v.layoutNodeAt(ch, px, py, max(w, 0), max(h, 0), true, true, true, lc.rtl)
}

// VisibleRect returns this container's local clipped visible rectangle against the
// viewport and all enclosing clip/scroll containers.
func (lc *LayoutCtx) VisibleRect() geom.RectF {
	if lc == nil || lc.v == nil || lc.parent == 0 {
		return geom.RectF{}
	}
	return lc.v.computeNodeVisibleRect(lc.parent)
}

func (v *Root) layoutCustomArrange(
	id NodeID, custom CustomLayout, x, y float32, w, h *float32,
	minW, maxW, minH, maxH, aspect float32,
	wFixed, hFixed, scrollH, scrollV, rtl bool,
	insets Edge, innerW, innerH float32,
) (contentW, contentH, outBaseline float32, hasFloat bool) {
	base := len(v.customChildScratch)
	for ch := v.hdr(id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		collapsed := v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch)
		if collapsed {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			continue
		}
		if v.isEffectiveFloat(ch) {
			hasFloat = true
			continue
		}
		v.customChildScratch = append(v.customChildScratch, ch)
	}
	cnt := len(v.customChildScratch) - base
	lc := LayoutCtx{v: v, parent: id, insets: insets, childBase: base, childCount: cnt, rtl: rtl}
	cMinW, cMinH := innerW, innerH
	if !wFixed || scrollH {
		cMinW = 0
	}
	if !hFixed || scrollV {
		cMinH = 0
	}
	measured := custom.Measure(&lc, Constraints{MinW: cMinW, MaxW: innerW, MinH: cMinH, MaxH: innerH})
	usedW, usedH := max(measured.W, 0), max(measured.H, 0)
	contentW, contentH = usedW+insets.Left+insets.Right, usedH+insets.Top+insets.Bottom
	if !wFixed {
		*w = contentW
	}
	if !hFixed {
		*h = contentH
	}
	*w, *h = clampConstraintSize(*w, *h, minW, maxW, minH, maxH, aspect, wFixed, hFixed)
	contentW = max(contentW, *w)
	contentH = max(contentH, *h)
	// Update node rect via setNodeRectLayout BEFORE Arrange so emit-dirty tracking
	// detects size changes and lc.VisibleRect() observes final clamped coordinates.
	v.setNodeRectLayout(id, x, y, *w, *h)

	finW := max(*w-insets.Left-insets.Right, 0)
	if scrollH {
		finW = max(usedW, finW)
	}
	finH := max(*h-insets.Top-insets.Bottom, 0)
	if scrollV {
		finH = max(usedH, finH)
	}
	custom.Arrange(&lc, Size2D{W: finW, H: finH})
	if cnt > 0 {
		ch0 := v.customChildScratch[base]
		if b := v.nodeBaseline(ch0); b > 0 {
			outBaseline = v.box(ch0).Rect[1] + b
		}
	}
	v.customChildScratch = v.customChildScratch[:base]
	return contentW, contentH, outBaseline, hasFloat
}

func (v *Root) layoutCustomMeasure(id NodeID, custom CustomLayout, rtl bool, insets Edge, innerW, innerH float32, hugW, hugH bool) (usedW, usedH, outBaseline float32, hasFloat bool) {
	base := len(v.customChildScratch)
	for ch := v.hdr(id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			continue
		}
		if v.isEffectiveFloat(ch) {
			hasFloat = true
			continue
		}
		v.customChildScratch = append(v.customChildScratch, ch)
	}
	cnt := len(v.customChildScratch) - base
	lc := LayoutCtx{v: v, parent: id, insets: insets, childBase: base, childCount: cnt, rtl: rtl}
	cMinW, cMinH := innerW, innerH
	if hugW {
		cMinW = 0
	}
	if hugH {
		cMinH = 0
	}
	measured := custom.Measure(&lc, Constraints{MinW: cMinW, MaxW: innerW, MinH: cMinH, MaxH: innerH})
	usedW, usedH = max(measured.W, 0), max(measured.H, 0)
	v.customChildScratch = v.customChildScratch[:base]
	return usedW, usedH, 0, hasFloat
}

type onLayoutMemo struct {
	lastGen     uint64
	nodeGen     uint32
	lastBounds  geom.RectF
	lastVisible geom.RectF
	firedOnce   bool
}

func (v *Root) refreshOnLayoutNodes() {
	v.onLayoutNodes = v.onLayoutNodes[:0]
	if len(v.onLayouts) == 0 {
		return
	}
	for id := range v.onLayouts {
		if id != 0 && int(id) < v.nodeLen() && v.hdr(id).isAlive() &&
			v.hdr(id).Flags&nodeFlagCollapsed == 0 && v.sty(id).HasOnLayout {
			v.onLayoutNodes = append(v.onLayoutNodes, id)
		}
	}
	for i := 1; i < len(v.onLayoutNodes); i++ {
		cur, j := v.onLayoutNodes[i], i-1
		for j >= 0 && v.onLayoutNodes[j] > cur {
			v.onLayoutNodes[j+1] = v.onLayoutNodes[j]
			j--
		}
		v.onLayoutNodes[j+1] = cur
	}
}

func (v *Root) dispatchOnLayoutHooks() bool {
	if len(v.onLayoutNodes) == 0 || len(v.onLayouts) == 0 {
		return false
	}
	v.onLayoutScratch = v.onLayoutScratch[:0]
	for _, id := range v.onLayoutNodes {
		if id != 0 && int(id) < v.nodeLen() && v.hdr(id).isAlive() &&
			v.hdr(id).Flags&nodeFlagCollapsed == 0 && v.sty(id).HasOnLayout && v.onLayouts[id] != nil {
			v.onLayoutScratch = append(v.onLayoutScratch, id)
		}
	}
	if len(v.onLayoutScratch) == 0 {
		return false
	}
	if v.onLayoutMemos == nil {
		v.onLayoutMemos = make(map[NodeID]onLayoutMemo, 4)
	}
	liveVis := len(v.scrolls) > 0 || len(v.stickies) > 0
	firedAny := false
	for _, id := range v.onLayoutScratch {
		if int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
			continue
		}
		fn := v.onLayouts[id]
		if fn == nil {
			continue
		}
		bounds, vis := v.nodeBoundsAndVisible(id)
		if liveVis {
			vis = v.computeNodeVisibleRect(id)
			v.box(id).Visible = vis
		}
		ng := v.hdr(id).Gen
		m, ok := v.onLayoutMemos[id]
		if !ok || m.nodeGen != ng {
			m = onLayoutMemo{nodeGen: ng}
		}
		shouldFire := m.lastGen != v.onLayoutGen && (!m.firedOnce || bounds != m.lastBounds || vis != m.lastVisible)
		if shouldFire {
			m = onLayoutMemo{lastGen: v.onLayoutGen, nodeGen: ng, lastBounds: bounds, lastVisible: vis, firedOnce: true}
			v.onLayoutMemos[id] = m
			v.hdr(id).Flags |= nodeFlagHasAux
		}
		if shouldFire {
			fn(bounds, vis)
			firedAny = true
		}
	}
	v.onLayoutScratch = v.onLayoutScratch[:0]
	v.recordScrollOnLayoutOffsets()
	return firedAny
}

func (v *Root) recordScrollOnLayoutOffsets() {
	for id, sn := range v.scrolls {
		if sn == nil || !v.nodeAlive(id) {
			continue
		}
		sx, sy := v.scrollOffsetForLayout(id)
		sn.lastOnLayoutX, sn.lastOnLayoutY, sn.onLayoutSynced = sx, sy, true
	}
}

func (v *Root) syncScrollOnLayoutHooks() {
	if len(v.onLayoutNodes) == 0 || len(v.onLayouts) == 0 || len(v.scrolls) == 0 {
		return
	}
	changed := false
	for id, sn := range v.scrolls {
		if sn == nil || !v.nodeAlive(id) {
			continue
		}
		sx, sy := v.scrollOffsetForLayout(id)
		if !sn.onLayoutSynced || sx != sn.lastOnLayoutX || sy != sn.lastOnLayoutY {
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	v.onLayoutGen++
	v.dispatchOnLayoutHooks()
}
