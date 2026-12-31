package ui

import (
	"math"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/scene"
)

const (
	arenaPageShift = 8
	arenaPageSize  = 1 << arenaPageShift // 256
	arenaPageMask  = arenaPageSize - 1
)

// pagedTable stores fixed 256-slot slabs so growing UI trees never copy
// contiguous backing arrays or over-allocate exponential capacity tails.
type pagedTable[T any] struct {
	pages []*[arenaPageSize]T
	n     int
}

func (p *pagedTable[T]) len() int { return p.n }

func (p *pagedTable[T]) at(idx int) *T {
	return &p.pages[idx>>arenaPageShift][idx&arenaPageMask]
}

func (p *pagedTable[T]) ensure(n int) {
	need := (n + arenaPageMask) >> arenaPageShift
	for len(p.pages) < need {
		p.pages = append(p.pages, new([arenaPageSize]T))
	}
	if n > p.n {
		p.n = n
	}
}

func (p *pagedTable[T]) reserve(capN int) {
	need := (capN + arenaPageMask) >> arenaPageShift
	if cap(p.pages) < need {
		grown := make([]*[arenaPageSize]T, len(p.pages), need)
		copy(grown, p.pages)
		p.pages = grown
	}
}

func (p *pagedTable[T]) appendZeroed() int {
	idx := p.n
	if idx>>arenaPageShift >= len(p.pages) {
		p.pages = append(p.pages, new([arenaPageSize]T))
	}
	p.n = idx + 1
	return idx
}

func (p *pagedTable[T]) capBytes() int {
	var page [arenaPageSize]T
	return len(p.pages) * int(unsafe.Sizeof(page))
}

func (v *Root) nodeLen() int { return v.headers.n }
func (v *Root) hdr(id NodeID) *nodeHeader {
	return &v.headers.pages[uint32(id)>>arenaPageShift][uint32(id)&arenaPageMask]
}
func (v *Root) sty(id NodeID) *layoutStyle {
	return &v.styles.pages[uint32(id)>>arenaPageShift][uint32(id)&arenaPageMask]
}
func (v *Root) box(id NodeID) *layoutBox {
	return &v.boxes.pages[uint32(id)>>arenaPageShift][uint32(id)&arenaPageMask]
}
func (v *Root) vis(id NodeID) *visualFacet {
	return &v.visuals.pages[uint32(id)>>arenaPageShift][uint32(id)&arenaPageMask]
}
func (v *Root) cache(id NodeID) *measureCacheSlot {
	return &v.caches.pages[uint32(id)>>arenaPageShift][uint32(id)&arenaPageMask]
}
func (v *Root) textSlot(idx uint32) *textNodeState {
	return &v.textPool.pages[idx>>arenaPageShift][idx&arenaPageMask]
}
func (v *Root) interactSlot(idx uint32) *interactNodeState {
	return &v.interactPool.pages[idx>>arenaPageShift][idx&arenaPageMask]
}

func (v *Root) nodeAlive(id NodeID) bool {
	return v != nil && id != 0 && int(id) < v.headers.n && v.hdr(id).isAlive()
}

func (v *Root) liveHandle(id NodeID) liveNode {
	if !v.nodeAlive(id) {
		return liveNode{}
	}
	return liveNode{id: id, gen: v.hdr(id).Gen}
}

func (v *Root) isLive(n liveNode) bool {
	return v != nil && n.id != 0 && int(n.id) < v.headers.n && v.hdr(n.id).isAlive() && v.hdr(n.id).Gen == n.gen
}

func (v *Root) liveID(n liveNode) NodeID {
	if !v.isLive(n) {
		return 0
	}
	return n.id
}

func (v *Root) focusedID() NodeID {
	if v == nil || !v.isLive(v.focused) {
		return 0
	}
	return v.focused.id
}

func (v *Root) scopeAliveGen(sc scopeID, gen uint32) bool {
	return v != nil && sc != 0 && int(sc) < len(v.scopes) && v.scopes[sc].alive && v.scopes[sc].gen == gen
}

func (v *Root) markScopeDirtyFlag(scID scopeID) {
	if int(scID) >= len(v.scopes) || !v.scopes[scID].alive {
		return
	}
	ss := &v.scopes[scID]
	if !ss.dirty {
		ss.dirty = true
		v.dirtyScopes = append(v.dirtyScopes, scID)
	}
}

func (v *Root) enqueueDirtySegNode(id NodeID) {
	if h := v.hdr(id); h.Flags&nodeFlagDirtySeg == 0 {
		h.Flags |= nodeFlagDirtySeg
		v.dirtySegNodes = append(v.dirtySegNodes, id)
	}
}

func (v *Root) trackNodeEmitDirty(id NodeID, structural bool) {
	if v == nil || !v.hasEmittedOnce || v.orderEmitDirty {
		return
	}
	if structural {
		v.orderEmitDirty = true
		return
	}
	if v.nonLeafEmitDirty {
		return
	}
	if id == 0 || int(id) >= v.nodeLen() {
		v.nonLeafEmitDirty = true
		return
	}
	if idx := v.hdr(id).TextIdx; idx != 0 {
		tx := v.textSlot(idx)
		if tx.doc != nil && len(tx.docBands) > 0 {
			v.enqueueDirtySegNode(id)
			return
		}
	}
	if ds := v.draws[id]; ds != nil && ds.seg.active() {
		v.enqueueDirtySegNode(id)
		return
	}
	for cur := id; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		h := v.hdr(cur)
		if h.Kind == nodeScope && h.OwnedScope >= 2 && int(h.OwnedScope) < len(v.scopes) {
			ss := &v.scopes[h.OwnedScope]
			if ss.seg.active() {
				v.enqueueDirtySegNode(cur)
				return
			}
			if ch := h.FirstChild; ch != 0 && int(ch) < v.nodeLen() && v.hdr(ch).NextSibling == 0 && v.hdr(ch).TextIdx != 0 {
				if tx := v.textSlot(v.hdr(ch).TextIdx); tx.doc != nil && len(tx.docBands) > 0 {
					v.enqueueDirtySegNode(ch)
					return
				}
			}
			break
		}
	}
	v.nonLeafEmitDirty = true
}

func (v *Root) markNodeDirty(id NodeID, bits uint8) {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return
	}
	v.hdr(id).Dirty |= bits
	if bits&(nodeDirtyBuild|nodeDirtyLayout|nodeDirtySubtreeEmit) != 0 {
		v.hdr(id).Dirty |= nodeDirtyEmitSelf
	}
	var prop uint8
	if bits&nodeDirtyLayout != 0 {
		prop |= nodeDirtySubtreeLayout
	}
	if bits&(nodeDirtyBuild|nodeDirtyLayout|nodeDirtySubtreeEmit|nodeDirtyEmitSelf) != 0 {
		prop |= nodeDirtySubtreeEmit
		v.trackNodeEmitDirty(id, false)
	}
	if prop == 0 {
		return
	}
	for p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		pn := v.hdr(p)
		if !pn.isAlive() || pn.Dirty&prop == prop {
			break
		}
		pn.Dirty |= prop
	}
	if !v.inScopeBuild && bits&nodeDirtyLayout != 0 && (id == v.rootNode || prop&nodeDirtySubtreeLayout != 0) {
		v.nonScopeLayoutDirty = true
	}
}

func (v *Root) allocNode(scope scopeID, key NodeKey, kind nodeKind) NodeID {
	var id NodeID
	if n := len(v.freeNodes); n > 0 {
		id = v.freeNodes[n-1]
		v.freeNodes = v.freeNodes[:n-1]
	} else {
		id = NodeID(v.headers.appendZeroed())
		v.styles.ensure(int(id) + 1)
		v.boxes.ensure(int(id) + 1)
		v.visuals.ensure(int(id) + 1)
		v.caches.ensure(int(id) + 1)
	}
	gen := v.hdr(id).Gen + 1
	if gen == 0 {
		gen = 1
	}
	var dirtyInit uint8
	if v.hasEmittedOnce {
		dirtyInit = nodeDirtyEmitSelf
	}
	*v.hdr(id) = nodeHeader{
		Key:   key,
		Scope: scope,
		Gen:   gen,
		Kind:  kind,
		Dirty: dirtyInit,
		Flags: nodeFlagAlive,
	}
	*v.sty(id) = layoutStyle{}
	*v.box(id) = layoutBox{}
	*v.vis(id) = visualFacet{Opacity: 1}
	*v.cache(id) = measureCacheSlot{}
	v.liveNodes++
	v.markFocusNode(id)
	if v.dev != nil && v.dev.callsitesEnabled.Load() {
		v.captureNodeCallsite(id)
	}
	return id
}

func (v *Root) reserveNodesAndScopes(newItems, estNodesPerItem int) {
	if v == nil || newItems <= 0 {
		return
	}
	if estNodesPerItem < 1 {
		estNodesPerItem = 1
	}
	estNodes := v.headers.n + max(newItems*estNodesPerItem-len(v.freeNodes), 0)
	v.headers.reserve(estNodes)
	v.styles.reserve(estNodes)
	v.boxes.reserve(estNodes)
	v.visuals.reserve(estNodes)
	v.caches.reserve(estNodes)
	needScopes := len(v.scopes) + max(newItems-len(v.freeScopes), 0)
	if cap(v.scopes) < needScopes {
		grown := make([]scopeSlot, len(v.scopes), needScopes)
		copy(grown, v.scopes)
		v.scopes = grown
	}
}

func (v *Root) allocScope() scopeID {
	var id scopeID
	if n := len(v.freeScopes); n > 0 {
		id = v.freeScopes[n-1]
		v.freeScopes = v.freeScopes[:n-1]
	} else {
		id = scopeID(len(v.scopes))
		v.scopes = append(v.scopes, scopeSlot{})
	}
	gen := v.scopes[id].gen + 1
	if gen == 0 {
		gen = 1
	}
	prev := &v.scopes[id]
	localCtx := prev.localCtxDelta[:0]
	ctxReads := prev.ctxReads[:0]
	ctxSub := prev.ctxSubtreeReads[:0]
	unsubs := prev.unsubs[:0]
	focusSubs := prev.focusSubs[:0]
	uses := prev.uses[:0]
	motions := prev.motions[:0]
	*prev = scopeSlot{
		alive:           true,
		dirty:           true,
		gen:             gen,
		localCtxDelta:   localCtx,
		ctxReads:        ctxReads,
		ctxSubtreeReads: ctxSub,
		unsubs:          unsubs,
		focusSubs:       focusSubs,
		uses:            uses,
		motions:         motions,
	}
	if v.focus.initialized && int(id) < len(v.focus.scopes) {
		v.focus.clearScopeSlot(id)
	}
	v.liveScopes++
	return id
}

// arenaStats computes live memory footprint across the 5 core arena tables.
func (dv DevRoot) arenaStats() devArenaStats {
	v := dv.v
	if v == nil {
		return devArenaStats{}
	}
	hotPer := int(unsafe.Sizeof(nodeHeader{}) + unsafe.Sizeof(layoutStyle{}) + unsafe.Sizeof(layoutBox{}) + unsafe.Sizeof(visualFacet{}) + unsafe.Sizeof(measureCacheSlot{}))
	hot := len(v.headers.pages) * arenaPageSize * hotPer
	liveText := max(v.textPool.n-1-len(v.textFree), 0)
	liveInteract := max(v.interactPool.n-1-len(v.interactFree), 0)
	cold := len(v.scopes)*int(unsafe.Sizeof(scopeSlot{})) +
		liveText*int(unsafe.Sizeof(textNodeState{})) +
		liveInteract*int(unsafe.Sizeof(interactNodeState{})) +
		len(v.borders)*int(unsafe.Sizeof(Border{})) +
		len(v.transforms)*int(unsafe.Sizeof(transformNodeState{}))
	var bpn float64
	if v.liveNodes > 0 {
		bpn = float64(hot+cold) / float64(v.liveNodes)
	}
	return devArenaStats{
		LiveNodes:     v.liveNodes,
		LiveScopes:    v.liveScopes,
		HotBytes:      hot,
		ColdBytes:     cold,
		TotalBytes:    hot + cold,
		BytesPerNode:  bpn,
		HotNodeSizeOf: int(unsafe.Sizeof(nodeHeader{})),
	}
}

func almostEqual32(a, b float32) bool { return math.Abs(float64(a-b)) <= 1e-6 }

func (v *Root) nodeText(id NodeID) *textNodeState {
	if v == nil || id == 0 || int(id) >= v.headers.n {
		return nil
	}
	idx := v.hdr(id).TextIdx
	if idx == 0 || int(idx) >= v.textPool.n {
		return nil
	}
	return v.textSlot(idx)
}

func allocPooled[T any](pool *pagedTable[T], free *[]uint32, slotIdx *uint32) *T {
	if *slotIdx != 0 {
		return pool.at(int(*slotIdx))
	}
	if pool.n == 0 {
		pool.appendZeroed()
	}
	var idx uint32
	if n := len(*free); n > 0 {
		idx, *free = (*free)[n-1], (*free)[:n-1]
	} else {
		idx = uint32(pool.appendZeroed())
	}
	*slotIdx = idx
	return pool.at(int(idx))
}

func setSparse[V any](m *map[NodeID]V, id NodeID, val V) {
	if *m == nil {
		*m = make(map[NodeID]V, 8)
	}
	(*m)[id] = val
}

func setNodeSparse[V any](v *Root, id NodeID, bit uint32, m *map[NodeID]V, val V) {
	v.hdr(id).SparseMask |= bit
	setSparse(m, id, val)
}

func ensureSparsePtr[V any](m *map[NodeID]*V, id NodeID) *V {
	if *m == nil {
		*m = make(map[NodeID]*V, 8)
	}
	p := (*m)[id]
	if p == nil {
		p = new(V)
		(*m)[id] = p
	}
	return p
}

func ensureNodeSparsePtr[V any](v *Root, id NodeID, bit uint32, m *map[NodeID]*V) *V {
	v.hdr(id).SparseMask |= bit
	return ensureSparsePtr(m, id)
}

func (v *Root) ensureText(id NodeID) *textNodeState {
	return allocPooled(&v.textPool, &v.textFree, &v.hdr(id).TextIdx)
}

func (v *Root) freeText(id NodeID) {
	idx := v.hdr(id).TextIdx
	if idx == 0 || int(idx) >= v.textPool.n {
		return
	}
	tx := v.textSlot(idx)
	if tx.seg.segID != 0 {
		v.deletedSegIDs = append(v.deletedSegIDs, tx.seg.segID)
		if v.hasEmittedOnce && tx.seg.hasLocal && tx.seg.localBnds.W > 0 {
			if sr, ok := scene.ProjectRectH(tx.seg.ctx.parentXF, tx.seg.localBnds); ok {
				v.recordEmitDamage(sr)
			} else {
				v.recordEmitDamage(tx.seg.localBnds)
			}
		}
		tx.seg.segID, tx.seg.valid = 0, false
		v.orderEmitDirty = true
	}
	for i := range tx.docBands {
		if bc := &tx.docBands[i]; bc.segID != 0 {
			v.deletedSegIDs = append(v.deletedSegIDs, bc.segID)
			if v.hasEmittedOnce && bc.valid && bc.localBounds.W > 0 {
				if sr, ok := scene.ProjectRectH(tx.seg.ctx.parentXF, bc.localBounds); ok {
					v.recordEmitDamage(sr)
				} else {
					v.recordEmitDamage(bc.localBounds)
				}
			}
			v.orderEmitDirty = true
		}
	}
	v.hdr(id).TextIdx = 0
	*tx = textNodeState{}
	v.textFree = append(v.textFree, idx)
}

func (v *Root) borderOf(id NodeID) Border {
	if b := v.borders[id]; b != nil {
		return *b
	}
	return Border{}
}

func (v *Root) setNodeBorder(id NodeID, b Border) {
	v.hdr(id).SparseMask |= sparseBorder
	if v.borders == nil {
		v.borders = make(map[NodeID]*Border, 8)
	}
	p := v.borders[id]
	if p == nil {
		if n := len(v.borderFree); n > 0 {
			p = v.borderFree[n-1]
			v.borderFree = v.borderFree[:n-1]
		} else {
			idx := v.borderPool.appendZeroed()
			p = v.borderPool.at(idx)
		}
		v.borders[id] = p
	}
	*p = b
	if b.active() && b.Position != BorderInside && b.Position != BorderOverlay {
		if v.outsetBorders == nil {
			v.outsetBorders = make(map[NodeID]struct{}, 4)
		}
		v.outsetBorders[id] = struct{}{}
	} else if len(v.outsetBorders) > 0 {
		delete(v.outsetBorders, id)
	}
}

func (v *Root) freeNodeBorder(id NodeID) {
	if len(v.outsetBorders) > 0 {
		delete(v.outsetBorders, id)
	}
	if len(v.borders) == 0 {
		return
	}
	if p, ok := v.borders[id]; ok {
		delete(v.borders, id)
		if p != nil {
			*p = Border{}
			v.borderFree = append(v.borderFree, p)
		}
	}
}

func (v *Root) resetInteractForReuse(id NodeID) {
	idx := v.hdr(id).InteractIdx
	if idx == 0 || int(idx) >= v.interactPool.n {
		return
	}
	slot := v.interactSlot(idx)
	if slot.hasFocusNode && slot.focusNode.CaptureShortcuts {
		v.shortcutCapCount = max(v.shortcutCapCount-1, 0)
	}
	if slot.hasInput && slot.input.OnLayoutHover != nil {
		v.layoutHoverCount = max(v.layoutHoverCount-1, 0)
	}
	if slot.hasInput && (slot.input.OnPointerZoom != nil || slot.input.OnCapture != nil) {
		v.pointerZoomCount = max(v.pointerZoomCount-1, 0)
	}
	lastSpec, lastGen := slot.interactive, slot.lastInteractiveGen
	if slot.hasInteractive {
		lastGen = v.hdr(id).Gen
	}
	*slot = interactNodeState{
		interactive:        lastSpec,
		lastInteractiveGen: lastGen,
	}
}

func (v *Root) freeInteract(id NodeID) {
	idx := v.hdr(id).InteractIdx
	if idx == 0 || int(idx) >= v.interactPool.n {
		return
	}
	v.hdr(id).InteractIdx = 0
	slot := v.interactSlot(idx)
	if slot.hasFocusNode && slot.focusNode.CaptureShortcuts {
		v.shortcutCapCount = max(v.shortcutCapCount-1, 0)
	}
	if slot.hasInput && slot.input.OnLayoutHover != nil {
		v.layoutHoverCount = max(v.layoutHoverCount-1, 0)
	}
	if slot.hasInput && (slot.input.OnPointerZoom != nil || slot.input.OnCapture != nil) {
		v.pointerZoomCount = max(v.pointerZoomCount-1, 0)
	}
	*slot = interactNodeState{}
	v.interactFree = append(v.interactFree, idx)
}
