package ui

import "ekesti.dev/etch/internal/rt"

func (v *Root) clearAuxNodeState(id NodeID, hasAux bool) {
	if hasAux {
		delSparse(v.outsidePress, id)
		delSparse(v.onLayoutMemos, id)
		delSparse(v.extAttaches, id)
		delSparse(v.presenceBases, id)
		delSparse(v.floatParents, id)
		delSparse(v.accessEmittedGen, id)
	}
	if v.dev != nil {
		v.deleteNodeOverride(id)
		v.deleteNodeCallsite(id)
	}
}

func (v *Root) releaseChannelFull(ch rt.ChannelID) {
	if v == nil || !ch.Valid() {
		return
	}
	v.clearSettleScope(ch)
	v.clearSettleCallback(ch)
	v.unregisterDrivenChan(ch)
	if v.surf != nil {
		v.surf.ReleaseChannel(ch)
	}
}

func (v *Root) freeSubtree(id NodeID) {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return
	}
	v.freeSubtreeRec(id)
}

func (v *Root) freeSubtreeRec(id NodeID) {
	if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
		return
	}
	v.focusUnmountNode(id)
	h := v.hdr(id)
	if sc := h.OwnedScope; sc != 0 && int(sc) < len(v.scopes) {
		v.scopes[sc].unmounting = true
	}
	for ch := h.FirstChild; ch != 0; {
		nxt := v.hdr(ch).NextSibling
		v.freeSubtreeRec(ch)
		ch = nxt
	}

	h = v.hdr(id)
	mask := h.SparseMask
	if h.OwnedScope != 0 {
		v.freeScope(h.OwnedScope)
		h.OwnedScope = 0
	}
	if h.ZOrder != 0 && h.Parent != 0 {
		v.adjustZOrderParent(h.Parent, false)
	}
	if mask&sparseZOrderParent != 0 {
		delete(v.zOrderParents, id)
	}
	if v.focused == v.liveHandle(id) {
		if _, ev := v.nativeViewForNode(id); ev != nil {
			ev.Blur()
		}
	}
	v.cleanupNodeFocusReaders(id)
	if containsNodeID(v.hoverChain, id) || containsNodeID(v.inputAuxState.layoutHoverChain, id) {
		v.removeFromHoverChains(id, true)
	}
	if v.inputAuxState.captured.id == id {
		v.inputAuxState.captured = liveNode{}
		if v.surf != nil && v.surf.Router() != nil && v.surf.Router().Captured() == uint64(id) {
			v.surf.Router().ClearCapture()
		}
	}
	if h.TextIdx != 0 || h.InteractIdx != 0 || mask != 0 {
		v.clearSparseNodeState(id, mask)
	}

	hasAux := h.Flags&nodeFlagHasAux != 0
	gen := h.Gen + 1
	if gen == 0 {
		gen = 1
	}
	*h = nodeHeader{Gen: gen}
	*v.sty(id) = layoutStyle{}
	*v.box(id) = layoutBox{}
	*v.vis(id) = visualFacet{}
	*v.cache(id) = measureCacheSlot{}
	if hasAux || v.dev != nil {
		v.clearAuxNodeState(id, hasAux)
	}
	v.freeNodes = append(v.freeNodes, id)
	v.liveNodes--
	v.hoverChainDirty = true
}

func delSparse[V any](m map[NodeID]V, id NodeID) {
	if len(m) > 0 {
		delete(m, id)
	}
}

func (v *Root) clearSparseNodeState(id NodeID, mask uint32) {
	if v.hdr(id).TextIdx != 0 {
		v.freeText(id)
	}
	if v.hdr(id).InteractIdx != 0 {
		v.freeInteract(id)
	}
	v.clearSparseBits(id, mask)
}

func (v *Root) clearSparseBits(id NodeID, mask uint32) {
	if mask == 0 {
		return
	}
	if mask&sparseBorder != 0 {
		v.freeNodeBorder(id)
	}
	if mask&sparseShadow != 0 {
		delSparse(v.shadows, id)
	}
	if mask&sparseBrush != 0 {
		delSparse(v.brushes, id)
	}
	if mask&sparseTransform != 0 {
		delSparse(v.transforms, id)
	}
	if mask&sparseColorBind != 0 {
		delSparse(v.colorBinds, id)
	}
	if mask&sparseFilter != 0 {
		delSparse(v.filters, id)
	}
	if mask&sparseGrid != 0 {
		delSparse(v.grids, id)
	}
	if mask&sparseCustom != 0 {
		delSparse(v.customs, id)
	}
	if mask&sparseDraw != 0 {
		if ds := v.draws[id]; ds != nil && ds.seg.segID != 0 && v.hasEmittedOnce {
			v.deletedSegIDs = append(v.deletedSegIDs, ds.seg.segID)
			v.orderEmitDirty = true
		}
		delSparse(v.draws, id)
	}
	if mask&sparseImage != 0 {
		delSparse(v.images, id)
	}
	if mask&sparseSVG != 0 {
		delSparse(v.svgs, id)
	}
	if mask&sparseScroll != 0 {
		v.releaseScrollNodeChannels(id)
		delSparse(v.scrolls, id)
	}
	if mask&sparseSticky != 0 {
		delSparse(v.stickies, id)
	}
	if mask&sparseAccess != 0 {
		delSparse(v.accesses, id)
	}
	if mask&sparseAccessProvider != 0 {
		delSparse(v.accessProviders, id)
	}
	if mask&sparseTestID != 0 {
		delSparse(v.testIDs, id)
	}
	if mask&sparseAccessRel != 0 {
		delSparse(v.accessRels, id)
	}
	if mask&sparsePortal != 0 {
		delSparse(v.portals, id)
		v.portalStackDirty = true
	}
	if mask&sparseAnchor != 0 {
		delSparse(v.anchors, id)
	}
	if mask&sparseTextInput != 0 {
		delSparse(v.textInputs, id)
	}
	if mask&sparseDragSource != 0 {
		delSparse(v.dragSources, id)
	}
	if mask&sparseDropTarget != 0 {
		delSparse(v.dropTargets, id)
	}
	if mask&sparseOnLayout != 0 {
		delSparse(v.onLayouts, id)
		delSparse(v.onLayoutMemos, id)
	}
	if mask&sparseHoverChannel != 0 {
		delSparse(v.hoverChannels, id)
	}
	if mask&sparseAnim != 0 {
		delSparse(v.anims, id)
	}
	if mask&sparseMaterial != 0 {
		delSparse(v.materials, id)
	}
	if mask&sparseNativeView != 0 {
		delSparse(v.nativeViews, id)
	}
}

func (v *Root) resetSparseForReuse(id NodeID, prevSparse uint32) {
	if prevSparse == 0 {
		return
	}
	if prevSparse&sparseBorder != 0 && len(v.outsetBorders) > 0 {
		delete(v.outsetBorders, id)
	}
	if prevSparse&sparseTransform != 0 {
		if tr := v.transforms[id]; tr != nil {
			*tr = transformNodeState{sx: 1, sy: 1}
		}
	}
	if prevSparse&sparseDraw != 0 {
		if ds := v.draws[id]; ds != nil {
			ds.fn, ds.overFn = nil, nil
		}
	}
	if prevSparse&sparseFilter != 0 {
		if f, ok := v.filters[id]; ok {
			f.filters, f.backdrop = f.filters[:0], f.backdrop[:0]
			v.filters[id] = f
		}
	}
	if prevSparse&sparseColorBind != 0 {
		v.colorBinds[id] = colorBindNode{}
	}
	if prevSparse&sparseAccessRel != 0 {
		if r, ok := v.accessRels[id]; ok {
			r.controls = r.controls[:0]
			r.describedBy = r.describedBy[:0]
			r.errorMessage = r.errorMessage[:0]
			r.invalid = false
			v.accessRels[id] = r
		}
	}
	if prevSparse&sparseGrid != 0 {
		if g, ok := v.grids[id]; ok {
			g.cols, g.rows, g.autoCol, g.autoRow = g.cols[:0], g.rows[:0], Track{}, Track{}
			v.grids[id] = g
		}
	}
	if prevSparse&sparseNativeView != 0 {
		delSparse(v.nativeViews, id)
	}
	v.hdr(id).SparseMask &= sparseZOrderParent
}

func (v *Root) freeScope(scID scopeID) {
	if scID == 0 || int(scID) >= len(v.scopes) || !v.scopes[scID].alive {
		return
	}
	ss := &v.scopes[scID]
	if v.hasEmittedOnce && ss.segHasBounds {
		v.recordEmitDamage(ss.segBounds)
	}
	if ss.seg.segID != 0 {
		v.deletedSegIDs = append(v.deletedSegIDs, ss.seg.segID)
		v.orderEmitDirty = true
	}
	if ss.wakeSlot != nil {
		ss.wakeSlot.Dispose()
		ss.wakeSlot = nil
	}
	v.detachAllScopeFocusSubs(scID)
	for _, sub := range ss.unsubs {
		if sub.unsub != nil {
			sub.unsub(v, scID)
		}
	}
	for i := len(ss.uses) - 1; i >= 0; i-- {
		if ss.uses[i].dispose != nil {
			ss.uses[i].dispose()
		}
	}
	if ss.hasDrivenChans {
		v.unregisterDrivenScope(scID)
	}
	for i := range ss.motions {
		if ch := ss.motions[i].ch; ch.Valid() {
			v.releaseChannelFull(ch)
		}
	}
	if ss.forBox != nil && ss.parent != 0 && int(ss.parent) < len(v.scopes) {
		parent := &v.scopes[ss.parent]
		if parent.alive && !parent.unmounting && len(parent.forBoxFree) < 4096 {
			ss.forBox.clearItem()
			parent.forBoxFree = append(parent.forBoxFree, ss.forBox)
		}
	}
	if len(ss.forBoxFree) > 0 {
		clear(ss.forBoxFree)
	}
	removeScopeFromList(v.scopes, &v.envScopes, func(s *scopeSlot) *int32 { return &s.envScopeIdx }, scID)
	removeScopeFromList(v.scopes, &v.viewportScopes, func(s *scopeSlot) *int32 { return &s.vpScopeIdx }, scID)
	removeScopeFromList(v.scopes, &v.scaleScopes, func(s *scopeSlot) *int32 { return &s.scaleScopeIdx }, scID)
	v.cleanupScopeExtAttach(scID)
	v.devClearScope(scID)
	nextGen := ss.gen + 1
	if nextGen == 0 {
		nextGen = 1
	}
	localCtx := clearScopeReuseSlice(ss.localCtxDelta, 16)
	ctxReads := clearScopeReuseSlice(ss.ctxReads, 16)
	ctxSub := clearScopeReuseSlice(ss.ctxSubtreeReads, 16)
	unsubs := clearScopeReuseSlice(ss.unsubs, 16)
	focusSubs := clearScopeReuseSlice(ss.focusSubs, 16)
	uses := clearScopeReuseSlice(ss.uses, 16)
	motions := clearScopeReuseSlice(ss.motions, 16)
	*ss = scopeSlot{
		gen:             nextGen,
		localCtxDelta:   localCtx,
		ctxReads:        ctxReads,
		ctxSubtreeReads: ctxSub,
		unsubs:          unsubs,
		focusSubs:       focusSubs,
		uses:            uses,
		motions:         motions,
	}
	if scID != 1 {
		v.freeScopes = append(v.freeScopes, scID)
	}
	v.liveScopes--
}

func clearScopeReuseSlice[T any](s []T, maxCap int) []T {
	if cap(s) == 0 || cap(s) > maxCap {
		return nil
	}
	clear(s)
	return s[:0]
}

func removeScopeFromList(scopes []scopeSlot, list *[]scopeID, idxOf func(*scopeSlot) *int32, scID scopeID) {
	pIdx := idxOf(&scopes[scID])
	if *pIdx == 0 {
		return
	}
	idx := int(*pIdx - 1)
	*pIdx = 0
	s := *list
	if idx >= 0 && idx < len(s) && s[idx] == scID {
		last := len(s) - 1
		if idx != last {
			moved := s[last]
			s[idx] = moved
			if int(moved) < len(scopes) {
				*idxOf(&scopes[moved]) = int32(idx + 1)
			}
		}
		*list = s[:last]
	}
}
