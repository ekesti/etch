package ui

import (
	"bytes"
	"math"
	"reflect"
	"slices"
	"sync"
	"unsafe"
)

type forEqKind uint8

const (
	forEqBytes forEqKind = iota
	forEqString
	forEqFloat32
	forEqFloat64
	forEqComplex64
	forEqComplex128
	forEqAny
)

type forEqField struct {
	off  uintptr
	size uintptr
	kind forEqKind
}

type forEqEntry struct {
	fn func(a, b unsafe.Pointer) bool
}

var forEqCache sync.Map // map[reflect.Type]forEqEntry

func forItemEqFunc[T any]() func(a, b unsafe.Pointer) bool {
	t := reflect.TypeFor[T]()
	if t == nil {
		return nil
	}
	if cached, ok := forEqCache.Load(t); ok {
		return cached.(forEqEntry).fn
	}
	fn := buildForEqFunc(t)
	forEqCache.Store(t, forEqEntry{fn: fn})
	return fn
}

func appendForEqFields(t reflect.Type, baseOff uintptr, dst *[]forEqField) bool {
	if t == nil || !t.Comparable() {
		return false
	}
	switch t.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Pointer, reflect.UnsafePointer, reflect.Chan:
		sz := t.Size()
		if sz == 0 {
			return true
		}
		if n := len(*dst); n > 0 && (*dst)[n-1].kind == forEqBytes && (*dst)[n-1].off+(*dst)[n-1].size == baseOff {
			(*dst)[n-1].size += sz
		} else {
			*dst = append(*dst, forEqField{off: baseOff, size: sz, kind: forEqBytes})
		}
		return true
	case reflect.String:
		*dst = append(*dst, forEqField{off: baseOff, size: t.Size(), kind: forEqString})
		return true
	case reflect.Float32:
		*dst = append(*dst, forEqField{off: baseOff, size: 4, kind: forEqFloat32})
		return true
	case reflect.Float64:
		*dst = append(*dst, forEqField{off: baseOff, size: 8, kind: forEqFloat64})
		return true
	case reflect.Complex64:
		*dst = append(*dst, forEqField{off: baseOff, size: 8, kind: forEqComplex64})
		return true
	case reflect.Complex128:
		*dst = append(*dst, forEqField{off: baseOff, size: 16, kind: forEqComplex128})
		return true
	case reflect.Interface:
		if t.NumMethod() == 0 {
			*dst = append(*dst, forEqField{off: baseOff, size: t.Size(), kind: forEqAny})
			return true
		}
		return false
	case reflect.Array:
		elem := t.Elem()
		stride := elem.Size()
		for i := range t.Len() {
			if !appendForEqFields(elem, baseOff+uintptr(i)*stride, dst) {
				return false
			}
		}
		return true
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Name == "_" {
				continue
			}
			if !appendForEqFields(f.Type, baseOff+f.Offset, dst) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func float32Eq(a, b float32) bool {
	return a == b || (math.IsNaN(float64(a)) && math.IsNaN(float64(b)))
}

func float64Eq(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

func buildForEqFunc(t reflect.Type) func(a, b unsafe.Pointer) bool {
	if !t.Comparable() {
		return nil
	}
	var fields []forEqField
	if !appendForEqFields(t, 0, &fields) {
		return nil
	}
	if len(fields) == 0 {
		return func(_, _ unsafe.Pointer) bool { return true }
	}
	if len(fields) == 1 && fields[0].off == 0 {
		f := fields[0]
		switch f.kind {
		case forEqBytes:
			switch f.size {
			case 1:
				return func(a, b unsafe.Pointer) bool { return *(*uint8)(a) == *(*uint8)(b) }
			case 2:
				return func(a, b unsafe.Pointer) bool { return *(*uint16)(a) == *(*uint16)(b) }
			case 4:
				return func(a, b unsafe.Pointer) bool { return *(*uint32)(a) == *(*uint32)(b) }
			case 8:
				return func(a, b unsafe.Pointer) bool { return *(*uint64)(a) == *(*uint64)(b) }
			default:
				sz := f.size
				return func(a, b unsafe.Pointer) bool {
					return bytes.Equal(unsafe.Slice((*byte)(a), sz), unsafe.Slice((*byte)(b), sz))
				}
			}
		case forEqString:
			return func(a, b unsafe.Pointer) bool { return *(*string)(a) == *(*string)(b) }
		case forEqFloat32:
			return func(a, b unsafe.Pointer) bool { return float32Eq(*(*float32)(a), *(*float32)(b)) }
		case forEqFloat64:
			return func(a, b unsafe.Pointer) bool { return float64Eq(*(*float64)(a), *(*float64)(b)) }
		case forEqAny:
			return func(a, b unsafe.Pointer) bool { return safeDynamicContextEqual(*(*any)(a), *(*any)(b)) }
		}
	}
	return func(a, b unsafe.Pointer) bool {
		for _, f := range fields {
			pa, pb := unsafe.Add(a, f.off), unsafe.Add(b, f.off)
			switch f.kind {
			case forEqBytes:
				switch f.size {
				case 1:
					if *(*uint8)(pa) != *(*uint8)(pb) {
						return false
					}
				case 2:
					if *(*uint16)(pa) != *(*uint16)(pb) {
						return false
					}
				case 4:
					if *(*uint32)(pa) != *(*uint32)(pb) {
						return false
					}
				case 8:
					if *(*uint64)(pa) != *(*uint64)(pb) {
						return false
					}
				default:
					if !bytes.Equal(unsafe.Slice((*byte)(pa), f.size), unsafe.Slice((*byte)(pb), f.size)) {
						return false
					}
				}
			case forEqString:
				if *(*string)(pa) != *(*string)(pb) {
					return false
				}
			case forEqFloat32:
				if !float32Eq(*(*float32)(pa), *(*float32)(pb)) {
					return false
				}
			case forEqFloat64:
				if !float64Eq(*(*float64)(pa), *(*float64)(pb)) {
					return false
				}
			case forEqComplex64:
				ca, cb := *(*complex64)(pa), *(*complex64)(pb)
				if !float32Eq(real(ca), real(cb)) || !float32Eq(imag(ca), imag(cb)) {
					return false
				}
			case forEqComplex128:
				ca, cb := *(*complex128)(pa), *(*complex128)(pb)
				if !float64Eq(real(ca), real(cb)) || !float64Eq(imag(ca), imag(cb)) {
					return false
				}
			case forEqAny:
				if !safeDynamicContextEqual(*(*any)(pa), *(*any)(pb)) {
					return false
				}
			}
		}
		return true
	}
}

type forRunner interface {
	runFor(*Ctx)
	clearItem()
}

type forItemBox[T any] struct {
	item   T
	render func(*Ctx, T)
}

func (b *forItemBox[T]) runFor(c *Ctx) {
	if b.render != nil {
		b.render(c, b.item)
	}
}

func (b *forItemBox[T]) clearItem() {
	var zero T
	b.item = zero
	b.render = nil
}

// ForVirtualizeMode controls when For defers offscreen item realization and layout.
type ForVirtualizeMode uint8

const (
	// ForVirtualizeAuto virtualizes when inside a scrollable main-axis container
	// and estimated content extent exceeds the viewport overscan window.
	ForVirtualizeAuto ForVirtualizeMode = iota
	// ForVirtualizeAlways forces virtualization whenever the container supports main-axis windowing.
	ForVirtualizeAlways
	// ForVirtualizeNever disables virtualization and builds all items eagerly.
	ForVirtualizeNever
)

// ForOpts configures optional extent estimation, overscan, and virtualization behavior for For and ForN.
type ForOpts struct {
	// EstimatedExtent provides an initial main-axis extent estimate (in DIPs) for
	// never-measured items when UniformExtent is not known. Zero probes initial items.
	EstimatedExtent float32
	// UniformExtent, when > 0, specifies that every item has this fixed main-axis extent.
	UniformExtent float32
	// Overscan specifies extra main-axis prefetch padding (in DIPs) beyond the visible
	// scroll viewport. Zero uses the automatic overscan heuristic.
	Overscan float32
	// Virtualize overrides the automatic virtualization threshold heuristic.
	Virtualize ForVirtualizeMode
}

const (
	forItemUnmeasured uint8 = iota
	forItemMeasured         // visible item with measured extent in extents[i]
	forItemSkipped          // collapsed or transparent-empty item: 0 extent, 0 gaps
	forItemFloat            // effective float item: 0 extent, 0 gaps, sets hasFloat
)

type forFenwickNode struct {
	sum    float64
	unmeas int32
	vis    int32
}

type forList struct {
	parentNode    NodeID
	scrollNode    NodeID
	horizontal    bool
	active        bool
	inLayout      bool
	estCalibrated bool
	deferCross    Size
	estExtent     float32
	uniformExtent float32
	measuredSum   float64
	measuredCount int32
	visibleCount  int32
	floatCount    int32
	lastGap       float32
	baseMain      float32
	startCross    float32
	availCross    float32
	maxCross      float32
	realizedLo    int32
	realizedHi    int32
	extraRealized []int32
	nodes         []NodeID
	extents       []float32
	itemState     []uint8
	bit           []forFenwickNode
}

func (fl *forList) reset() {
	fl.parentNode = 0
	fl.scrollNode = 0
	fl.active = false
	fl.inLayout = false
	fl.estCalibrated = false
	fl.maxCross = 0
	fl.realizedLo = 0
	fl.realizedHi = -1
	fl.extraRealized = fl.extraRealized[:0]
	fl.nodes = fl.nodes[:0]
	fl.extents = fl.extents[:0]
	fl.itemState = fl.itemState[:0]
	fl.bit = fl.bit[:0]
	fl.measuredSum = 0
	fl.measuredCount = 0
	fl.visibleCount = 0
	fl.floatCount = 0
}

func (fl *forList) ensureLen(n int) {
	if cap(fl.nodes) < n {
		fl.nodes = make([]NodeID, n)
	} else {
		fl.nodes = fl.nodes[:n]
	}
	if cap(fl.extents) < n {
		fl.extents = make([]float32, n)
	} else {
		fl.extents = fl.extents[:n]
	}
	if cap(fl.itemState) < n {
		fl.itemState = make([]uint8, n)
	} else {
		fl.itemState = fl.itemState[:n]
	}
}

func (fl *forList) isSkipped(idx int) bool {
	if idx < 0 || idx >= len(fl.itemState) {
		return false
	}
	st := fl.itemState[idx]
	return st == forItemSkipped || st == forItemFloat
}

func (fl *forList) appendExtraRealized(idx int32) {
	if !slices.Contains(fl.extraRealized, idx) {
		fl.extraRealized = append(fl.extraRealized, idx)
	}
}

func (fl *forList) rebuildTree() {
	n := len(fl.nodes)
	need := n + 1
	if cap(fl.bit) < need {
		fl.bit = make([]forFenwickNode, need)
	} else {
		fl.bit = fl.bit[:need]
	}
	fl.bit[0] = forFenwickNode{}
	var mSum float64
	var mCnt, visCnt, fCnt int32
	for i := range n {
		switch fl.itemState[i] {
		case forItemMeasured:
			ext := float64(fl.extents[i])
			fl.bit[i+1] = forFenwickNode{sum: ext, unmeas: 0, vis: 1}
			mSum += ext
			mCnt++
			visCnt++
		case forItemSkipped:
			fl.bit[i+1] = forFenwickNode{}
		case forItemFloat:
			fl.bit[i+1] = forFenwickNode{}
			fCnt++
		default:
			fl.bit[i+1] = forFenwickNode{sum: 0, unmeas: 1, vis: 1}
			visCnt++
		}
	}
	for i := 1; i <= n; i++ {
		if j := i + (i & -i); j <= n {
			fl.bit[j].sum += fl.bit[i].sum
			fl.bit[j].unmeas += fl.bit[i].unmeas
			fl.bit[j].vis += fl.bit[i].vis
		}
	}
	fl.measuredSum = mSum
	fl.measuredCount = mCnt
	fl.visibleCount = visCnt
	fl.floatCount = fCnt
}

func (fl *forList) setItemState(idx int, nextState uint8, ext float32) bool {
	if idx < 0 || idx >= len(fl.nodes) {
		return false
	}
	if nextState == forItemMeasured {
		if ext < 0 {
			ext = 0
		}
	} else {
		ext = 0
	}
	oldState := fl.itemState[idx]
	oldExt := fl.extents[idx]
	if oldState == nextState && oldExt == ext {
		return false
	}
	var oldSum, newSum float64
	var oldUnmeas, newUnmeas, oldVis, newVis int32
	switch oldState {
	case forItemUnmeasured:
		oldUnmeas, oldVis = 1, 1
	case forItemMeasured:
		oldSum, oldVis = float64(oldExt), 1
		fl.measuredSum -= oldSum
		fl.measuredCount--
	case forItemFloat:
		fl.floatCount--
	}
	switch nextState {
	case forItemUnmeasured:
		newUnmeas, newVis = 1, 1
	case forItemMeasured:
		newSum, newVis = float64(ext), 1
		fl.measuredSum += newSum
		fl.measuredCount++
	case forItemFloat:
		fl.floatCount++
	}
	dSum := newSum - oldSum
	dUnmeas := newUnmeas - oldUnmeas
	dVis := newVis - oldVis
	fl.visibleCount += dVis
	fl.extents[idx] = ext
	fl.itemState[idx] = nextState
	n := len(fl.nodes)
	for i := idx + 1; i <= n; i += i & -i {
		fl.bit[i].sum += dSum
		fl.bit[i].unmeas += dUnmeas
		fl.bit[i].vis += dVis
	}
	return true
}

func (fl *forList) setMeasured(idx int, ext float32) bool {
	return fl.setItemState(idx, forItemMeasured, ext)
}

func (fl *forList) setSkipped(idx int, isFloat bool) bool {
	if isFloat {
		return fl.setItemState(idx, forItemFloat, 0)
	}
	return fl.setItemState(idx, forItemSkipped, 0)
}

func (fl *forList) clearMeasured(idx int) bool {
	return fl.setItemState(idx, forItemUnmeasured, 0)
}

func (fl *forList) prefixRaw(count int) (sum float64, unmeas, vis int32) {
	if count <= 0 {
		return 0, 0, 0
	}
	if count > len(fl.nodes) {
		count = len(fl.nodes)
	}
	for i := count; i > 0; i -= i & -i {
		sum += fl.bit[i].sum
		unmeas += fl.bit[i].unmeas
		vis += fl.bit[i].vis
	}
	return sum, unmeas, vis
}

func (fl *forList) itemExtent(idx int) float32 {
	if idx < 0 || idx >= len(fl.nodes) {
		return 0
	}
	switch fl.itemState[idx] {
	case forItemMeasured:
		return fl.extents[idx]
	case forItemSkipped, forItemFloat:
		return 0
	default:
		return fl.estExtent
	}
}

func (fl *forList) prefixOffset(idx int, gap float32) float32 {
	if idx <= 0 {
		return 0
	}
	sum, unmeas, vis := fl.prefixRaw(idx)
	off := sum + float64(unmeas)*float64(fl.estExtent)
	if gap > 0 && vis > 0 {
		off += float64(vis) * float64(gap)
	}
	return float32(off)
}

func (fl *forList) totalExtent(gap float32) float32 {
	n := len(fl.nodes)
	if n == 0 {
		return 0
	}
	sum, unmeas, vis := fl.prefixRaw(n)
	if vis <= 0 {
		return 0
	}
	tot := sum + float64(unmeas)*float64(fl.estExtent)
	if gap > 0 && vis > 1 {
		tot += float64(vis-1) * float64(gap)
	}
	return float32(tot)
}

func (fl *forList) lowerBound(maxPow int, target, est, g float64) int {
	n := len(fl.nodes)
	pos := 0
	var accSum float64
	var accUnmeas, accVis int32
	for bit := maxPow; bit > 0; bit >>= 1 {
		nxt := pos + bit
		if nxt <= n {
			candSum := accSum + fl.bit[nxt].sum
			candUnmeas := accUnmeas + fl.bit[nxt].unmeas
			candVis := accVis + fl.bit[nxt].vis
			candOff := candSum + float64(candUnmeas)*est + float64(candVis)*g
			if candOff <= target {
				pos = nxt
				accSum = candSum
				accUnmeas = candUnmeas
				accVis = candVis
			}
		}
	}
	return pos
}

// windowRange binary-searches the Fenwick prefix tree in O(log N) for the inclusive
// range [first, last] of items intersecting [winStart, winEnd] in list-local coordinates.
func (fl *forList) windowRange(winStart, winEnd, gap float32) (first, last int) {
	n := len(fl.nodes)
	if n == 0 || winEnd < 0 {
		return 0, -1
	}
	est := float64(fl.estExtent)
	g := float64(max(gap, 0))
	maxPow := 1
	for (maxPow << 1) <= n {
		maxPow <<= 1
	}

	if winStart > 0 {
		first = fl.lowerBound(maxPow, float64(winStart), est, g)
		if first >= n {
			return n, n - 1
		}
	}
	last = min(fl.lowerBound(maxPow, float64(winEnd), est, g), n-1)
	if last < first {
		return first, first - 1
	}
	return first, last
}

func (v *Root) canLazyForParent(parentNode NodeID) (scrollNode NodeID, horizontal bool, ok bool) {
	return v.canWindowForParent(parentNode, false)
}

func (v *Root) canWindowForParent(parentNode NodeID, allowInDev bool) (scrollNode NodeID, horizontal bool, ok bool) {
	if v == nil || parentNode == 0 || int(parentNode) >= v.nodeLen() {
		return 0, false, false
	}
	if !allowInDev && v.dev != nil && v.dev.enabled.Load() {
		return 0, false, false
	}
	ph, pst := v.hdr(parentNode), v.sty(parentNode)
	pk := ph.layoutKind()
	if pk != nodeCol && pk != nodeRow {
		return 0, false, false
	}
	horizontal = pk == nodeRow
	if ph.Flags&(nodeFlagPortal|nodeFlagFloat) != 0 || v.vis(parentNode).HasTransform || resolveAlign(pst.MainAlign, AlignStart) != AlignStart {
		return 0, false, false
	}
	if horizontal && v.effectiveDir(parentNode) == DirRTL {
		return 0, false, false
	}
	_, crossIdx := axisIndices(horizontal)
	crossSz := axisSizeStyle(pst, crossIdx)
	hugCross := crossSz.Kind() == SizeAuto || crossSz.Kind() == SizeHug
	switch resolveAlign(pst.CrossAlign, AlignStart) {
	case AlignStart:
	case AlignStretch, AlignCenter, AlignEnd:
		if hugCross {
			return 0, false, false
		}
	default:
		return 0, false, false
	}
	for p := parentNode; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		ah, ast := v.hdr(p), v.sty(p)
		if ah.Flags&(nodeFlagPortal|nodeFlagFloat) != 0 || v.vis(p).HasTransform {
			return 0, false, false
		}
		if ast.HasScroll {
			sn := v.scrolls[p]
			if sn == nil {
				return 0, false, false
			}
			axes := sn.opts.Axes
			if axes == ScrollNone {
				axes = ScrollVertical
			}
			if (horizontal && axes&ScrollHorizontal != 0) || (!horizontal && axes&ScrollVertical != 0) {
				return p, horizontal, true
			}
			return 0, false, false
		}
	}
	return 0, false, false
}

func (v *Root) forScrollMetrics(parentNode, scrollNode NodeID, horizontal bool) (vpMain, crossAvail, gap float32) {
	mainIdx, crossIdx := axisIndices(horizontal)
	pst := v.sty(parentNode)
	gap = axisGap(pst, horizontal)
	var pad [2]float32
	if scrollNode != 0 {
		ins := v.nodeContentInsets(scrollNode, false)
		pad = [2]float32{ins.Left + ins.Right, ins.Top + ins.Bottom}
		vpMain = v.scrollViewportContentSize(scrollNode, horizontal)
		if vpMain <= 0 {
			if stMain := axisSizeStyle(v.sty(scrollNode), mainIdx); stMain.Kind() == SizeFixed && stMain.Value() > 0 {
				vpMain = max(stMain.Value()-pad[mainIdx], 1)
			}
		}
	}
	var vp [2]float32
	if v.surf != nil {
		dv := v.surf.DIPViewport()
		vp = [2]float32{float32(dv.W), float32(dv.H)}
	}
	if vpMain <= 0 && vp[mainIdx] > 0 {
		vpMain = max(vp[mainIdx]-pad[mainIdx], 1)
	}
	defaults := [2]float32{800, 600}
	if vpMain <= 0 {
		vpMain = defaults[mainIdx]
	}

	if pr := v.box(parentNode).Rect; pr[2+crossIdx] > 0 {
		pins := v.nodeContentInsets(parentNode, false)
		ppad := [2]float32{pins.Left + pins.Right, pins.Top + pins.Bottom}
		crossAvail = max(pr[2+crossIdx]-ppad[crossIdx], 0)
	} else if stCross := axisSizeStyle(pst, crossIdx); stCross.Kind() == SizeFixed && stCross.Value() > 0 {
		crossAvail = stCross.Value()
	} else if scrollNode != 0 {
		if sr := v.box(scrollNode).Rect; sr[2+crossIdx] > 0 {
			crossAvail = max(sr[2+crossIdx]-pad[crossIdx], 0)
		} else if scCross := axisSizeStyle(v.sty(scrollNode), crossIdx); scCross.Kind() == SizeFixed && scCross.Value() > 0 {
			crossAvail = max(scCross.Value()-pad[crossIdx], 0)
		}
	}
	if crossAvail <= 0 && vp[crossIdx] > 0 {
		crossAvail = max(vp[crossIdx]-pad[crossIdx], 0)
	}
	if crossAvail <= 0 {
		crossAvail = defaults[crossIdx]
	}
	return vpMain, crossAvail, gap
}

func (v *Root) probeForItemExtent(scopeNode NodeID, horizontal bool, crossAvail float32, rtl bool) (ext float32, cross Size) {
	mainIdx, crossIdx := axisIndices(horizontal)
	mainAxis, crossAxis := v.effectiveAxis(scopeNode, mainIdx), v.effectiveAxis(scopeNode, crossIdx)
	if mainAxis.Kind() == SizeFixed && mainAxis.Value() > 0 {
		return mainAxis.Value(), crossAxis
	}
	if crossAxis.Kind() == SizeFixed && crossAxis.Value() > 0 {
		crossAvail = crossAxis.Value()
	}
	fillCross := crossAxis.Kind() == SizeFill
	availW, availH := axisSplit(horizontal, 1e6, crossAvail)
	mw, mh, _ := v.measureNode(scopeNode, availW, availH, !horizontal && fillCross, horizontal && fillCross, rtl)
	ext, _ = axisSplit(horizontal, mw, mh)
	return ext, crossAxis
}

func (v *Root) activeForListAt(parentNode, ch NodeID) *forList {
	chHdr := v.hdr(ch)
	if chHdr.Kind != nodeScope || chHdr.OwnedScope == 0 || int(chHdr.OwnedScope) >= len(v.scopes) {
		return nil
	}
	ss := &v.scopes[chHdr.OwnedScope]
	if ss.forList == nil || !ss.forList.active || ss.forList.parentNode != parentNode || ss.forIdx != 0 {
		return nil
	}
	return ss.forList
}

func (v *Root) realizeDeferredForScope(scID scopeID) {
	if v == nil || scID == 0 || int(scID) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[scID]
	if !ss.alive || !ss.forDeferred || !ss.hasBuilder() || ss.node == 0 {
		return
	}
	fl := ss.forList
	idx := int(ss.forIdx)
	ss.forDeferred = false
	id := ss.node
	baseDepth := len(v.ctx.ctxStack)
	v.ctx.ctxStack = v.assembleScopeContext(scID, v.ctx.ctxStack)
	hasCtx := len(v.ctx.ctxStack) > baseDepth
	if hasCtx {
		v.ctx.syncEnvCache()
	}
	v.runScopeBuild(&v.ctx, scID, false)
	if hasCtx {
		clear(v.ctx.ctxStack[baseDepth:])
		v.ctx.ctxStack = v.ctx.ctxStack[:baseDepth]
		v.ctx.syncEnvCache()
	}
	hdr := v.hdr(id)
	hdr.Flags &^= nodeFlagDeferredLayout
	hdr.Dirty |= nodeDirtyLayout | nodeDirtySubtreeLayout | nodeDirtyEmitSelf | nodeDirtySubtreeEmit
	v.propagateEmitDirtyUp(id)
	v.orderEmitDirty = true

	if fl != nil && fl.active && !fl.inLayout && idx >= 0 && idx < len(fl.nodes) && fl.nodes[idx] == id {
		ext := fl.extents[idx]
		if fl.itemState[idx] == forItemUnmeasured {
			if v.hdr(id).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(id) {
				fl.setSkipped(idx, false)
				ss = &v.scopes[scID]
				ss.forExt = 0
				ss.forState = forItemSkipped
				ext = 0
			} else if v.isEffectiveFloat(id) {
				fl.setSkipped(idx, true)
				ss = &v.scopes[scID]
				ss.forExt = 0
				ss.forState = forItemFloat
				ext = 0
			} else {
				rtl := v.parentRTL(id)
				pe, _ := v.probeForItemExtent(id, fl.horizontal, fl.availCross, rtl)
				if pe > 0 {
					ext = pe
					fl.setMeasured(idx, ext)
					ss = &v.scopes[scID]
					ss.forExt = ext
					ss.forState = forItemMeasured
				} else {
					ext = fl.estExtent
				}
			}
		}
		if !fl.isSkipped(idx) {
			crossSz := fl.availCross
			if crossSz <= 0 && fl.parentNode != 0 && int(fl.parentNode) < v.nodeLen() {
				_, crossIdx := axisIndices(fl.horizontal)
				crossSz = v.box(fl.parentNode).Rect[2+crossIdx]
			}
			itemPos := fl.baseMain + fl.prefixOffset(idx, fl.lastGap)
			x, y := axisSplit(fl.horizontal, itemPos, fl.startCross)
			w, h := axisSplit(fl.horizontal, ext, crossSz)
			v.setNodeRectLayout(id, x, y, w, h)
		}
		fl.appendExtraRealized(int32(idx))
	}
}

func (v *Root) onStandaloneForScopeRebuilt(scID scopeID, wasDeferredLayout bool) {
	if v == nil || scID == 0 || int(scID) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[scID]
	fl := ss.forList
	id := ss.node
	k := int(ss.forIdx)
	if !ss.alive || fl == nil || !fl.active || fl.inLayout || id == 0 || k < 0 || k >= len(fl.nodes) || fl.nodes[k] != id {
		return
	}
	offscreen := wasDeferredLayout || fl.realizedLo > fl.realizedHi || int32(k) < fl.realizedLo || int32(k) > fl.realizedHi
	if !offscreen {
		return
	}
	v.clearDirtyCaches(id)
	if v.hdr(id).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(id) {
		fl.setSkipped(k, false)
		ss.forExt = 0
		ss.forState = forItemSkipped
	} else if v.isEffectiveFloat(id) {
		fl.setSkipped(k, true)
		ss.forExt = 0
		ss.forState = forItemFloat
	} else if fl.availCross > 0 {
		if pe, _ := v.probeForItemExtent(id, fl.horizontal, fl.availCross, v.parentRTL(id)); pe > 0 {
			fl.setMeasured(k, pe)
			ss = &v.scopes[scID]
			ss.forExt = pe
			ss.forState = forItemMeasured
		} else {
			fl.clearMeasured(k)
			ss = &v.scopes[scID]
			ss.forExt = 0
			ss.forState = forItemUnmeasured
		}
	} else {
		fl.clearMeasured(k)
		ss = &v.scopes[scID]
		ss.forExt = 0
		ss.forState = forItemUnmeasured
	}
	fl.appendExtraRealized(int32(k))
	if fl.parentNode != 0 && v.nodeAlive(fl.parentNode) {
		v.markNodeDirty(fl.parentNode, nodeDirtyLayout)
		v.nonScopeLayoutDirty = true
	}
}

func (v *Root) deferCrossExtent(ch NodeID, horizontal bool, availCross float32, hugCross bool, deferCross Size) float32 {
	if !hugCross && availCross > 0 {
		return availCross
	}
	if deferCross.Kind() == SizeFixed && deferCross.Value() > 0 {
		return deferCross.Value()
	}
	if r := v.box(ch).Rect; r[2] > 0 || r[3] > 0 {
		_, crossIdx := axisIndices(horizontal)
		return r[2+crossIdx]
	}
	return availCross
}

func (v *Root) deferForItem(fl *forList, k int, horizontal bool, kPos, startCross, availCross float32, hugCross bool, crossAl Align) (float32, bool) {
	ch := fl.nodes[k]
	if v.hdr(ch).Dirty&nodeDirtyAnyLayout != 0 {
		if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, v.parentRTL(ch))
			fl.setSkipped(k, false)
			if scID := v.hdr(ch).OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
				v.scopes[scID].forExt = 0
				v.scopes[scID].forState = forItemSkipped
			}
			return 0, true
		}
		if v.isEffectiveFloat(ch) {
			fl.setSkipped(k, true)
			if scID := v.hdr(ch).OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
				v.scopes[scID].forExt = 0
				v.scopes[scID].forState = forItemFloat
			}
			return 0, true
		}
		if fl.availCross > 0 {
			if pe, _ := v.probeForItemExtent(ch, horizontal, fl.availCross, v.parentRTL(ch)); pe > 0 {
				fl.setMeasured(k, pe)
				if scID := v.hdr(ch).OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
					v.scopes[scID].forExt = pe
					v.scopes[scID].forState = forItemMeasured
				}
			} else {
				fl.clearMeasured(k)
			}
		} else {
			fl.clearMeasured(k)
		}
	}
	if fl.isSkipped(k) {
		return 0, true
	}
	if v.hasStickyInSubtree(ch) {
		v.clearDeferredLayoutFlag(ch)
		kExt := fl.itemExtent(k)
		mainIdx, crossIdx := axisIndices(horizontal)
		if v.hdr(ch).Dirty&nodeDirtyAnyLayout != 0 {
			chSt := v.sty(ch)
			ca := crossAl
			if chSt.HasAlignSelf {
				ca = resolveAlign(chSt.AlignSelf, crossAl)
			}
			mainAxis, crossAxis := v.linearChildAxes(ch, horizontal)
			mMin, mMax, cMin, cMax, cAspect, _ := v.axisSizeLimits(ch, horizontal, kExt, availCross)
			_, crossFill, pass1CrossAvail := linearCrossParams(crossAxis, ca, hugCross, availCross)
			mainSz, fillMain := resolveLinearMainSize(mainAxis, crossAxis, horizontal, crossFill, hugCross, kExt, availCross, mMin, mMax, cMin, cMax, cAspect)
			v.layoutAxisChild(ch, horizontal, kPos, startCross, mainSz, pass1CrossAvail, fillMain, crossFill, true, v.parentRTL(ch))
			cr := v.box(ch).Rect
			cMain, cCross := axisSplit(horizontal, cr[2], cr[3])
			if !hugCross && ca != AlignStart && ca != AlignStretch {
				v.box(ch).Rect[crossIdx] = startCross + crossAlignOffset(ca, cCross, availCross)
			}
			fl.setMeasured(k, cMain)
			if scID := v.hdr(ch).OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
				v.scopes[scID].forExt = cMain
				v.scopes[scID].forState = forItemMeasured
			}
			kExt = cMain
		} else {
			v.box(ch).Rect[mainIdx] = kPos
		}
		return kExt, false
	}
	kExt := fl.itemExtent(k)
	kCross := v.deferCrossExtent(ch, horizontal, availCross, hugCross, fl.deferCross)
	v.deferLinearItem(ch, horizontal, kPos, startCross, kExt, kCross)
	return kExt, false
}

func (v *Root) deferForRange(fl *forList, lo, hi int, horizontal bool, basePos, gap, startCross, availCross float32, hugCross bool, crossAl Align, stickyOut *[]int32) {
	if lo > hi {
		return
	}
	kPos := basePos + fl.prefixOffset(lo, gap)
	for k := lo; k <= hi; k++ {
		if fl.isSkipped(k) && v.hdr(fl.nodes[k]).Dirty&nodeDirtyAnyLayout == 0 {
			continue
		}
		kExt, skipped := v.deferForItem(fl, k, horizontal, kPos, startCross, availCross, hugCross, crossAl)
		if !skipped {
			if stickyOut != nil && len(v.stickies) > 0 && v.hasStickyInSubtree(fl.nodes[k]) {
				*stickyOut = append(*stickyOut, int32(k))
			}
			kPos += kExt + gap
		}
	}
}

func (v *Root) layoutForListLinear(
	fl *forList, parent NodeID, horizontal, rtl bool,
	pos, startCross, availMain, availCross float32,
	hugCross bool, gap float32, crossAl Align,
	visCount int, maxCross, outBaseline float32,
) (nextPos, outMaxCross, outBase float32, lastChild NodeID, addedVis int, hasFloat bool) {
	n := len(fl.nodes)
	leadGap := float32(0)
	if visCount > 0 {
		leadGap = gap
	}
	listBase := pos + leadGap
	fl.inLayout = true
	fl.baseMain = listBase
	fl.startCross = startCross
	fl.availCross = availCross
	fl.lastGap = gap

	winStart, winEnd := float32(-1e9), float32(1e9)
	if v.deferClipActive {
		winStart, winEnd = v.deferAxisWindow(horizontal)
	}
	first, last := fl.windowRange(winStart-listBase, winEnd-listBase, gap)
	curPos := listBase + fl.prefixOffset(first, gap)
	actualLast := first - 1
	_, crossIdx := axisIndices(horizontal)
	seenVisInList := false

	for i := first; i < n; i++ {
		if (i > first || i > last) && curPos > winEnd {
			break
		}
		ch := fl.nodes[i]
		chHdr := v.hdr(ch)
		if chHdr.Flags&nodeFlagCollapsed != 0 {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			fl.setSkipped(i, false)
			if scID := chHdr.OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
				v.scopes[scID].forExt = 0
				v.scopes[scID].forState = forItemSkipped
			}
			actualLast = i
			continue
		}
		if chHdr.Kind == nodeScope && chHdr.OwnedScope != 0 && int(chHdr.OwnedScope) < len(v.scopes) {
			if v.scopes[chHdr.OwnedScope].forDeferred {
				v.realizeDeferredForScope(chHdr.OwnedScope)
				chHdr = v.hdr(ch)
			}
		}
		if v.isTransparentEmptyScope(ch) {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			fl.setSkipped(i, false)
			if scID := chHdr.OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
				v.scopes[scID].forExt = 0
				v.scopes[scID].forState = forItemSkipped
			}
			actualLast = i
			continue
		}
		if v.isEffectiveFloat(ch) {
			v.clearDeferredLayoutFlag(ch)
			fl.setSkipped(i, true)
			if scID := chHdr.OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
				v.scopes[scID].forExt = 0
				v.scopes[scID].forState = forItemFloat
			}
			actualLast = i
			continue
		}
		v.clearDeferredLayoutFlag(ch)

		chSt := v.sty(ch)
		ca := crossAl
		if chSt.HasAlignSelf {
			ca = resolveAlign(chSt.AlignSelf, crossAl)
		}
		mainAxis, crossAxis := v.linearChildAxes(ch, horizontal)
		mMin, mMax, cMin, cMax, cAspect, _ := v.axisSizeLimits(ch, horizontal, availMain, availCross)
		_, crossFill, pass1CrossAvail := linearCrossParams(crossAxis, ca, hugCross, availCross)
		mainSz, fillMain := resolveLinearMainSize(mainAxis, crossAxis, horizontal, crossFill, hugCross, availMain, availCross, mMin, mMax, cMin, cMax, cAspect)

		v.layoutAxisChild(ch, horizontal, curPos, startCross, mainSz, pass1CrossAvail, fillMain, crossFill, true, rtl)

		cr := v.box(ch).Rect
		cMain, cCross := axisSplit(horizontal, cr[2], cr[3])
		if !hugCross && ca != AlignStart && ca != AlignStretch {
			v.box(ch).Rect[crossIdx] = startCross + crossAlignOffset(ca, cCross, availCross)
		}
		fl.setMeasured(i, cMain)
		if scID := chHdr.OwnedScope; scID != 0 && int(scID) < len(v.scopes) {
			v.scopes[scID].forExt = cMain
			v.scopes[scID].forState = forItemMeasured
		}
		fl.maxCross = max(fl.maxCross, cCross)
		maxCross = max(maxCross, cCross)
		if !seenVisInList && visCount == 0 {
			seenVisInList = true
			if rawBase := v.nodeBaseline(ch); rawBase > 0 {
				outBaseline = cr[1] + rawBase
			}
		}
		actualLast = i
		curPos += cMain + gap
	}

	if !fl.estCalibrated && fl.uniformExtent <= 0 && first == 0 && fl.measuredCount > 0 {
		if avg := float32(fl.measuredSum / float64(fl.measuredCount)); avg > 0 {
			fl.estExtent = avg
			fl.estCalibrated = true
		}
	}

	var keepSticky []int32
	if fl.realizedLo <= fl.realizedHi {
		v.deferForRange(fl, int(fl.realizedLo), min(int(fl.realizedHi), first-1), horizontal, listBase, gap, startCross, availCross, hugCross, crossAl, &keepSticky)
		v.deferForRange(fl, max(int(fl.realizedLo), actualLast+1), int(fl.realizedHi), horizontal, listBase, gap, startCross, availCross, hugCross, crossAl, &keepSticky)
	}
	for _, ek := range fl.extraRealized {
		k := int(ek)
		if k < 0 || k >= n || (k >= first && k <= actualLast) {
			continue
		}
		if fl.realizedLo <= fl.realizedHi && k >= int(fl.realizedLo) && k <= int(fl.realizedHi) {
			continue
		}
		_, skipped := v.deferForItem(fl, k, horizontal, listBase+fl.prefixOffset(k, gap), startCross, availCross, hugCross, crossAl)
		if !skipped && len(v.stickies) > 0 && v.hasStickyInSubtree(fl.nodes[k]) {
			keepSticky = append(keepSticky, int32(k))
		}
	}
	fl.extraRealized = append(fl.extraRealized[:0], keepSticky...)

	if actualLast >= first {
		fl.realizedLo, fl.realizedHi = int32(first), int32(actualLast)
	} else {
		fl.realizedLo, fl.realizedHi = 0, -1
	}

	if first > 0 || actualLast < n-1 {
		v.markSubtreeDeferredUp(fl.nodes[0])
		if v.deferScrollNode != 0 {
			if sn := v.scrolls[v.deferScrollNode]; sn != nil {
				sn.hasDeferred = true
				v.hasDeferredScroll.Store(true)
			}
		}
	}

	fl.inLayout = false
	maxCross = max(maxCross, fl.maxCross)
	hasFloat = fl.floatCount > 0
	addedVis = int(fl.visibleCount)
	if addedVis <= 0 {
		return pos, maxCross, outBaseline, fl.nodes[n-1], 0, hasFloat
	}
	return listBase + fl.totalExtent(gap), maxCross, outBaseline, fl.nodes[n-1], addedVis, hasFloat
}

// For renders each item in items inside its own keyed retained scope, preserving
// clean item subtrees across reorders, insertions, and filtering without re-executing
// render. When T is comparable, For automatically diffs item != prevItem on parent
// rebuild (zero alloc in steady state) so value-struct slices never go silently stale.
// Pass optional ForOpts to configure UniformExtent, EstimatedExtent, Overscan, or Virtualize mode.
func For[T any, K comparable](c *Ctx, items []T, keyFn func(T) K, render func(*Ctx, T), opts ...ForOpts) {
	var o ForOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	forImpl(c, items, o, keyFn, render)
}

// ForN renders count items indexed [0, count) using the unified For virtualization
// engine. When UniformExtent > 0 inside a scrollable container, ForN realizes only
// the visible + overscan window in O(visible) memory (supporting 1M+ rows with
// zero L2 rebuilds during in-overscan scrolling). Otherwise it shares For's
// Fenwick-tree lazy measurement engine.
func ForN(c *Ctx, count int, render func(*Ctx, int), opts ...ForOpts) {
	if c == nil || c.v == nil {
		return
	}
	var o ForOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	v := c.v
	parentNode := c.curParent
	if o.UniformExtent > 0 && o.Virtualize != ForVirtualizeNever {
		if scrollNode, horizontal, canVirt := v.canWindowForParent(parentNode, true); canVirt {
			if render == nil || count <= 0 {
				forNUniformWindowEmpty(c, parentNode)
				return
			}
			forNUniformWindow(c, parentNode, scrollNode, horizontal, count, o, render)
			return
		}
	}
	if render == nil || count <= 0 {
		forNVariableImpl(c, 0, o, render)
		return
	}
	forNVariableImpl(c, count, o, render)
}

func forNUniformWindowEmpty(c *Ctx, parentNode NodeID) {
	v := c.v
	win := Use[forWindowState](c)
	if win.scrollNode != 0 {
		if prevSN := v.scrolls[win.scrollNode]; prevSN != nil {
			prevSN.forWindows = slices.DeleteFunc(prevSN.forWindows, func(e *forWindowState) bool { return e == win })
		}
	}
	win.v = v
	win.scrollNode = 0
	win.parentNode = parentNode
	win.count = 0
	win.start, win.end = 0, 0
	win.render = nil
	win.fromParentBuild = false
	Scope(c, func(sc *Ctx) {
		win.scopeID = sc.curScope
	})
}

type forWindowState struct {
	v               *Root
	scrollNode      NodeID
	parentNode      NodeID
	scopeID         scopeID
	horizontal      bool
	count           int
	uniformExtent   float32
	overscan        float32
	gap             float32
	start, end      int
	vpMain          float32
	scrollMain      float32
	effOverscan     float32
	triggerPx       float32
	fromParentBuild bool
	render          func(*Ctx, int)
}

func (w *forWindowState) bindView(v *Root) {
	if w != nil && v != nil {
		w.v = v
	}
}

func (w *forWindowState) Dispose() {
	if w == nil || w.v == nil || w.scrollNode == 0 {
		return
	}
	if sn := w.v.scrolls[w.scrollNode]; sn != nil {
		sn.forWindows = slices.DeleteFunc(sn.forWindows, func(e *forWindowState) bool { return e == w })
	}
	w.scrollNode = 0
}

func forWindowPrefetchPolicy(reqOverscan, vpMain float32) (effOverscan, triggerPx, guardOverscan float32) {
	minOv := min(max(vpMain*0.4, 200), 360)
	effOverscan = max(reqOverscan, minOv)
	triggerPx = effOverscan * viewportPrefetchTriggerRatio
	guardOverscan = effOverscan - triggerPx
	return effOverscan, triggerPx, guardOverscan
}

func computeUniformForWindow(count int, scrollMain, vpMain, overscan, uniformExtent, gap float32) (start, end int, prefixExt, suffixExt, totalExt float32) {
	if count <= 0 {
		return 0, 0, 0, 0, 0
	}
	h0 := max(uniformExtent, 1)
	g := max(gap, 0)
	step := h0 + g
	totalExt = float32(count)*h0 + float32(max(count-1, 0))*g
	minPos := max(scrollMain-overscan, 0)
	maxPos := min(scrollMain+vpMain+overscan, totalExt)
	start = min(max(int(math.Floor(float64(minPos/step))), 0), count)
	end = min(max(int(math.Ceil(float64(maxPos/step))), start), count)
	if start > 0 {
		prefixExt = float32(start)*h0 + float32(start-1)*g
	}
	if rem := count - end; rem > 0 {
		suffixExt = float32(rem)*h0 + float32(rem-1)*g
	}
	return start, end, prefixExt, suffixExt, totalExt
}

func (w *forWindowState) needsRefill(scrollMain, vpMain float32) bool {
	if w == nil || w.count <= 0 {
		return false
	}
	if vpMain <= 0 {
		vpMain = w.vpMain
	}
	_, _, guardOv := forWindowPrefetchPolicy(w.overscan, vpMain)
	gStart, gEnd, _, _, _ := computeUniformForWindow(w.count, scrollMain, vpMain, guardOv, w.uniformExtent, w.gap)
	return gStart < w.start || gEnd > w.end
}

func forNUniformWindow(c *Ctx, parentNode, scrollNode NodeID, horizontal bool, count int, opts ForOpts, render func(*Ctx, int)) {
	v := c.v
	win := Use[forWindowState](c)
	if win.scrollNode != 0 && win.scrollNode != scrollNode {
		if prevSN := v.scrolls[win.scrollNode]; prevSN != nil {
			prevSN.forWindows = slices.DeleteFunc(prevSN.forWindows, func(e *forWindowState) bool { return e == win })
		}
	}
	win.v = v
	win.scrollNode = scrollNode
	win.parentNode = parentNode
	win.horizontal = horizontal
	win.count = count
	win.uniformExtent = opts.UniformExtent
	win.overscan = opts.Overscan
	win.render = render
	win.fromParentBuild = true

	if sn := v.scrolls[scrollNode]; sn != nil {
		if !slices.Contains(sn.forWindows, win) {
			sn.forWindows = append(sn.forWindows, win)
		}
		v.hasDeferredScroll.Store(true)
	}

	Scope(c, func(sc *Ctx) {
		win.scopeID = sc.curScope
		fromParent := win.fromParentBuild
		win.fromParentBuild = false

		vpMain, _, gap := v.forScrollMetrics(win.parentNode, win.scrollNode, win.horizontal)
		sx, sy := v.scrollOffsetForLayout(win.scrollNode)
		scrollMain, _ := axisSplit(win.horizontal, sx, sy)
		effOv, trigPx, _ := forWindowPrefetchPolicy(win.overscan, vpMain)

		win.gap = gap
		win.vpMain = vpMain
		win.scrollMain = scrollMain
		win.effOverscan = effOv
		win.triggerPx = trigPx

		start, end, prefixExt, suffixExt, totalExt := computeUniformForWindow(win.count, scrollMain, vpMain, effOv, win.uniformExtent, gap)
		win.start, win.end = start, end

		if sn := v.scrolls[win.scrollNode]; sn != nil {
			v.hasDeferredScroll.Store(true)
		}

		emitSpacer := func(ext float32) {
			if ext <= 0 {
				return
			}
			if win.horizontal {
				Box(sc).Size(Px(ext), Fill)
			} else {
				Box(sc).Size(Fill, Px(ext))
			}
		}

		if start >= end {
			emitSpacer(totalExt)
			return
		}
		emitSpacer(prefixExt)
		for i := start; i < end; i++ {
			idx := i
			itemKey := derivePathComparableKey(fnvOffset64, idx)
			scopeWithNodeKey(sc, itemKey, fromParent, func(ic *Ctx) {
				win.render(ic, idx)
			})
		}
		emitSpacer(suffixExt)
	})
}

func forNVariableImpl(c *Ctx, count int, opts ForOpts, render func(*Ctx, int)) {
	forFenwickImpl[int](c, "ForN", nil, count, opts, render, nil,
		func(i int) NodeKey { return derivePathComparableKey(fnvOffset64, i) },
		func(i int) int { return i },
	)
}

func forImpl[T any, K comparable](c *Ctx, items []T, opts ForOpts, keyFn func(T) K, render func(*Ctx, T)) {
	if c == nil || c.v == nil || keyFn == nil || render == nil {
		return
	}
	forFenwickImpl(c, "For", items, len(items), opts, render, forItemEqFunc[T](),
		func(i int) NodeKey { return derivePathComparableKey(fnvOffset64, keyFn(items[i])) },
		nil,
	)
}

func forFenwickImpl[T any](
	c *Ctx,
	slotKind string,
	items []T,
	n int,
	opts ForOpts,
	render func(*Ctx, T),
	itemEq func(a, b unsafe.Pointer) bool,
	getKey func(i int) NodeKey,
	indexItem func(i int) T,
) {
	v := c.v
	parentNode := c.curParent
	parentScope := c.curScope
	ctxStack := c.ctxStack
	force := c.forceRebuild
	var boxSlab []forItemBox[T]
	allocBox := func(rem int, item T) *forItemBox[T] {
		if parentScope != 0 && int(parentScope) < len(v.scopes) {
			if pFree := v.scopes[parentScope].forBoxFree; len(pFree) > 0 {
				last := len(pFree) - 1
				raw := pFree[last]
				pFree[last] = nil
				v.scopes[parentScope].forBoxFree = pFree[:last]
				if b, ok := raw.(*forItemBox[T]); ok {
					b.item = item
					b.render = render
					return b
				}
			}
		}
		if len(boxSlab) == 0 {
			slabN := min(rem, 256)
			if slabN < 1 {
				slabN = 1
			}
			boxSlab = make([]forItemBox[T], slabN)
		}
		b := &boxSlab[0]
		boxSlab = boxSlab[1:]
		b.item = item
		b.render = render
		return b
	}

	var fl *forList
	if parentScope != 0 && int(parentScope) < len(v.scopes) {
		nk, idx, existing, ok := acquireTypedUseSlot[*forList](c, slotKind)
		if ok && existing != nil {
			fl = existing
		} else {
			fl = &forList{realizedLo: 0, realizedHi: -1}
			storeUseSlot(v, parentScope, nk, idx, fl, fl.reset)
		}
	} else {
		fl = &forList{realizedLo: 0, realizedHi: -1}
	}

	if n == 0 {
		fl.reset()
		return
	}

	scrollNode, horizontal, canVirt := v.canLazyForParent(parentNode)
	if opts.Virtualize == ForVirtualizeNever {
		canVirt = false
	}

	var vpMain, crossAvail, gap, ov, winStart, winEnd float32
	if canVirt {
		vpMain, crossAvail, gap = v.forScrollMetrics(parentNode, scrollNode, horizontal)
		if opts.Overscan > 0 {
			ov = opts.Overscan
		} else {
			ov = max(vpMain*2, 1024)
		}
		sx, sy := v.scrollOffsetForLayout(scrollNode)
		scrollMain, _ := axisSplit(horizontal, sx, sy)
		winStart = scrollMain - ov
		winEnd = scrollMain + vpMain + ov
	}

	if opts.UniformExtent > 0 {
		fl.uniformExtent = opts.UniformExtent
		fl.estExtent = opts.UniformExtent
		fl.deferCross = Fill
	} else {
		fl.uniformExtent = 0
		if opts.EstimatedExtent > 0 && fl.estExtent <= 0 {
			fl.estExtent = opts.EstimatedExtent
			fl.deferCross = Fill
		}
	}

	shouldVirtKnown := false
	shouldVirt := false
	probeNeed := 0
	if canVirt && n > 1 {
		if fl.estExtent > 0 {
			shouldVirtKnown = true
			estTotal := float32(n)*fl.estExtent + float32(max(n-1, 0))*gap
			shouldVirt = opts.Virtualize == ForVirtualizeAlways || estTotal > (vpMain+ov)*1.5
		} else {
			probeNeed = min(n, 4)
		}
	}

	if shouldVirtKnown {
		estPerItem := 4
		if shouldVirt {
			estPerItem = 1
		}
		if shouldVirt || n >= 32 {
			v.reserveNodesAndScopes(n, estPerItem)
		}
	}

	fl.ensureLen(n)
	fl.maxCross = 0
	fl.extraRealized = fl.extraRealized[:0]
	var probeSum float32
	var probeCount int
	var probeCross Size
	parentRTL := v.parentRTL(parentNode)

	for i := range n {
		var item T
		if items != nil {
			item = items[i]
		} else {
			item = indexItem(i)
		}
		nk := getKey(i)
		id, _ := v.reconcileChild(parentNode, nk, nodeScope)
		hdr := v.hdr(id)
		resolvedKey := hdr.Key

		scID := hdr.OwnedScope
		var ss *scopeSlot
		isNew := scID == 0 || int(scID) >= len(v.scopes) || !v.scopes[scID].alive
		if isNew {
			scID = v.allocScope()
			v.hdr(id).OwnedScope = scID
			ss = &v.scopes[scID]
			ss.alive = true
			ss.dirty = true
			ss.node = id
			ss.parent = parentScope
			if int(parentScope) < len(v.scopes) {
				ss.depth = v.scopes[parentScope].depth + 1
			}
			ss.forBox = allocBox(n-i, item)
		} else {
			ss = &v.scopes[scID]
			if box, ok := ss.forBox.(*forItemBox[T]); !ok {
				ss.forBox = allocBox(n-i, item)
				ss.dirty = true
			} else {
				box.render = render
				if items != nil && itemEq != nil {
					if !itemEq(unsafe.Pointer(&box.item), unsafe.Pointer(&items[i])) {
						box.item = item
						ss.dirty = true
					}
				} else {
					// Either ForN (index-backed, closure may read updated parent state,
					// matching forNUniformWindow) or non-comparable T: mark dirty so
					// existing rows never freeze with stale data.
					box.item = item
					ss.dirty = true
				}
			}
		}
		ss.key = resolvedKey
		ss.fn = nil
		ss.memoRun = nil
		ss.forList = fl
		ss.forIdx = int32(i)
		fl.nodes[i] = id

		// Check ancestor context and Dir changes BEFORE updating ss.localCtxDelta.
		localDelta := ctxStack
		if c.curScopeCtxBase <= len(localDelta) {
			localDelta = localDelta[c.curScopeCtxBase:]
		}
		if !isNew {
			if contextsChangedForScope(ss, ctxStack) || v.dirChangedForScope(ss) {
				ss.dirty = true
			}
		}
		setScopeLocalCtxDelta(ss, localDelta)
		if !isNew && !ss.dirty && v.takeScopeDirty(scID) {
			ss.dirty = true
		}

		canDeferHere := (isNew || ss.forDeferred) && canVirt && (!shouldVirtKnown || shouldVirt) && (shouldVirtKnown || i >= probeNeed)
		if canDeferHere {
			ss.forDeferred = true
			ss.dirty = true
			v.hdr(id).Flags |= nodeFlagDeferredLayout
			ss.forExt, ss.forState = 0, forItemUnmeasured
			fl.extents[i], fl.itemState[i] = 0, forItemUnmeasured
		} else {
			if !isNew && !ss.forDeferred && !ss.dirty && !force {
				for _, snap := range ss.ctxReads {
					propagateContextSubtreeRead(v, scID, snap)
				}
				for _, snap := range ss.ctxSubtreeReads {
					propagateContextSubtreeRead(v, scID, snap)
				}
				if ss.readsDir {
					v.recordDirRead(c.curScope)
				}
				fl.extents[i], fl.itemState[i] = ss.forExt, ss.forState
			} else {
				v.runScopeBuild(c, scID, false)
				ss = &v.scopes[scID]
				ss.forExt, ss.forState = 0, forItemUnmeasured
				fl.extents[i], fl.itemState[i] = 0, forItemUnmeasured
			}
			if !shouldVirtKnown && i < probeNeed {
				if v.hdr(id).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(id) {
					fl.extents[i], fl.itemState[i] = 0, forItemSkipped
					ss.forExt, ss.forState = 0, forItemSkipped
				} else if v.isEffectiveFloat(id) {
					fl.extents[i], fl.itemState[i] = 0, forItemFloat
					ss.forExt, ss.forState = 0, forItemFloat
				} else {
					pe, pc := ss.forExt, Auto
					if ss.forState != forItemMeasured || pe <= 0 {
						pe, pc = v.probeForItemExtent(id, horizontal, crossAvail, parentRTL)
					}
					if pe > 0 {
						probeSum += pe
						probeCount++
						probeCross = pc
						fl.extents[i], fl.itemState[i] = pe, forItemMeasured
						ss.forExt, ss.forState = pe, forItemMeasured
					}
				}
			}
			if v.hdr(id).Flags&nodeFlagDeferredLayout == 0 {
				fl.appendExtraRealized(int32(i))
			}
		}

		if !shouldVirtKnown && i == probeNeed-1 {
			if probeCount > 0 {
				fl.estExtent = probeSum / float32(probeCount)
				fl.deferCross = probeCross
			} else {
				fl.estExtent = 32
				fl.deferCross = Fill
			}
			estTotal := float32(n)*fl.estExtent + float32(max(n-1, 0))*gap
			shouldVirt = canVirt && n > 1 && (opts.Virtualize == ForVirtualizeAlways || estTotal > (vpMain+ov)*1.5)
			shouldVirtKnown = true
			if rem := n - 1 - i; rem > 0 {
				estPerItem := 4
				if shouldVirt {
					estPerItem = 1
				}
				if shouldVirt || n >= 32 {
					v.reserveNodesAndScopes(rem, estPerItem)
				}
			}
		}
	}

	if !shouldVirt {
		fl.active = false
		fl.realizedLo = 0
		fl.realizedHi = -1
		fl.extraRealized = fl.extraRealized[:0]
		// Ensure any items deferred when a list previously exceeded threshold are realized now.
		for i := range fl.nodes {
			id := fl.nodes[i]
			if scID := v.hdr(id).OwnedScope; scID != 0 && int(scID) < len(v.scopes) && v.scopes[scID].forDeferred {
				v.scopes[scID].forDeferred = false
				v.hdr(id).Flags &^= nodeFlagDeferredLayout
				v.runScopeBuild(c, scID, false)
			}
		}
		return
	}

	fl.active = true
	fl.parentNode = parentNode
	fl.scrollNode = scrollNode
	fl.horizontal = horizontal
	fl.lastGap = gap
	fl.rebuildTree()

	winFirst, winLast := fl.windowRange(winStart-fl.baseMain, winEnd-fl.baseMain, gap)
	for i := winFirst; i <= winLast; i++ {
		id := fl.nodes[i]
		scID := v.hdr(id).OwnedScope
		if scID == 0 || int(scID) >= len(v.scopes) {
			continue
		}
		ss := &v.scopes[scID]
		if ss.forDeferred {
			ss.forDeferred = false
			v.hdr(id).Flags &^= nodeFlagDeferredLayout
			v.runScopeBuild(c, scID, false)
			fl.appendExtraRealized(int32(i))
		}
	}
	fl.realizedLo = 0
	fl.realizedHi = -1
}
