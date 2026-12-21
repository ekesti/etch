// Unified retained-segment emit helpers shared by both root tree walks (emitSubtreeZ)
// and O(dirty) seed-rooted in-place updates (emitDirtyRetainedSeeds).
//
// Under direct-to-store SyncL2 emission, there is ONE segment encoder model:
//   - Every retained segment (scope leaf, pure text leaf, doc paragraph band, draw leaf)
//     encodes straight into a SceneStore-owned payload via rt.Encoder.CommitSegment.
//   - Both root walks and dirty-seed updates call the exact same leaf emitters
//     (emitScopeLeafSegment, emitTextLeafSegment, emitDocBandSegment, emitDrawLeafSegment)
//     using the real global transform/clip slots in SceneStore (no standalone remapping).
//   - If an in-place seed update breaks leaf invariants (e.g. pushes a new transform/clip
//     or triggers an atlas repack), emitSnapshot seamlessly retries as an ordered root walk.

package ui

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/textbridge"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) invalidateAllRetainedSegments() {
	for i := 2; i < len(v.scopes); i++ {
		if v.scopes[i].alive {
			v.scopes[i].seg.valid = false
		}
	}
	for i := 1; i < v.textPool.n; i++ {
		tx := v.textSlot(uint32(i))
		tx.seg.valid = false
		for j := range tx.docBands {
			tx.docBands[j].valid = false
		}
	}
	for _, ds := range v.draws {
		if ds != nil {
			ds.seg.valid = false
		}
	}
}

func (v *Root) invalidateRetainedSegmentsForAtlasRepack() {
	v.invalidateAllRetainedSegments()
	clear(v.glyphPathCache)
}

func (v *Root) reuseRetainedSeg(rs *retainedSeg, ws *emitWalkState, sc *segEmitCtx, hdr *nodeHeader) {
	rs.ctx.xfIdx, rs.ctx.clipIdx = sc.xfIdx, sc.clipIdx
	v.flushChrome(ws, false)
	rs.orderIdx = uint32(len(ws.txn.Order))
	ws.txn.Order = append(ws.txn.Order, rt.OrderEntry{ID: rs.segID, BaseXF: sc.xfIdx, BaseClip: sc.clipIdx})
	v.enc.ResetOpenSegmentBase()
	hdr.Flags |= nodeFlagEmitted
}

func (v *Root) prepareRetainedSegEmit(rs *retainedSeg, ws *emitWalkState) {
	v.flushChrome(ws, false)
	if rs.segID == 0 {
		rs.segID = v.allocSegID()
	}
	v.enc.ResetOpenSegmentBase()
}

func (v *Root) commitRetainedSegOrder(rs *retainedSeg, ws *emitWalkState, sc *segEmitCtx, hdr *nodeHeader) {
	rs.ctx = *sc
	rs.orderIdx = uint32(len(ws.txn.Order))
	ws.txn.Order = append(ws.txn.Order, rt.OrderEntry{ID: rs.segID, BaseXF: sc.xfIdx, BaseClip: sc.clipIdx})
	v.enc.ResetOpenSegmentBase()
	hdr.Flags |= nodeFlagEmitted
	hdr.Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf
}

func (v *Root) nodeHasNoChrome(id NodeID, st *layoutStyle, vis *visualFacet, hdr *nodeHeader) bool {
	return !st.HasScroll && !vis.HasTransform && !vis.HasAnim && !vis.HasBg && !vis.HasBorder &&
		!vis.HasShadow && !vis.HasBrush && !vis.HasOpacity && !vis.Isolate &&
		!vis.HasColorFilter && !vis.HasExport && hdr.ClipMode == ClipNone &&
		hdr.SparseMask&(sparseFilter|sparseMaterial) == 0 &&
		v.nodeInteractIf(id) == nil && hdr.HitFlags == 0
}

func (v *Root) isPureRetainedLeafBase(id NodeID, st *layoutStyle, vis *visualFacet, hdr *nodeHeader) bool {
	return hdr.FirstChild == 0 &&
		!st.HasScroll && !vis.HasTransform && !vis.HasAnim &&
		!vis.HasOpacity && !vis.Isolate &&
		!vis.HasColorFilter && !vis.HasExport && hdr.ClipMode == ClipNone &&
		hdr.SparseMask&(sparseFilter|sparseSticky|sparseMaterial) == 0 &&
		v.nodeInteractIf(id) == nil && hdr.HitFlags == 0 &&
		hdr.Flags&(nodeFlagPortal|nodeFlagAnchor|nodeFlagAccess) == 0 &&
		v.images[id] == nil && v.svgs[id] == nil
}

func (v *Root) isPureRetainedTextLeaf(id NodeID, st *layoutStyle, vis *visualFacet, hdr *nodeHeader, tx *textNodeState) bool {
	return false
}

func (v *Root) isPureRetainedDrawLeaf(id NodeID, st *layoutStyle, vis *visualFacet, hdr *nodeHeader, ds *drawNodeState) bool {
	if ds == nil || (ds.fn == nil && ds.overFn == nil) || hdr.Kind != nodeBox {
		return false
	}
	if _, hasCB := v.colorBinds[id]; hasCB {
		return false
	}
	return v.isPureRetainedLeafBase(id, st, vis, hdr)
}

func (v *Root) invalidateNodeRetainedSeg(id NodeID, ws *emitWalkState) {
	hdr := v.hdr(id)
	switch hdr.Kind {
	case nodeScope:
		if hdr.OwnedScope >= 2 && int(hdr.OwnedScope) < len(v.scopes) {
			ss := &v.scopes[hdr.OwnedScope]
			if ws != nil && ss.segHasBounds {
				if !ws.txn.FullDamage {
					ws.txn.DamageRects = append(ws.txn.DamageRects, ss.segBounds)
				}
				ss.segHasBounds = false
			}
			ss.seg.valid = false
		}
	case nodeText:
		if tx := v.nodeText(id); tx != nil {
			tx.seg.valid = false
			for j := range tx.docBands {
				tx.docBands[j].valid = false
			}
		}
	case nodeBox:
		if ds := v.draws[id]; ds != nil {
			ds.seg.valid = false
		}
	}
}

func (v *Root) commitLeafRetainedSeg(seg *retainedSeg, absX, absY float32, emitLocalDmg, devOn, markValid bool) {
	lb, hasLB := v.enc.OpenSegmentLocalBounds()
	var dmgBuf [2]geom.RectF
	var localDmg []geom.RectF
	if emitLocalDmg {
		localDmg = seg.appendLocalDamage(dmgBuf[:0], lb, hasLB)
	}
	v.enc.CommitLeafSegment(seg.segID, absX, absY, devOn, true, localDmg)
	seg.absX, seg.absY = absX, absY
	seg.localBnds, seg.hasLocal = lb, hasLB
	if markValid {
		seg.valid, seg.devOn = true, devOn
	}
}

func (v *Root) emitDrawLeafSegment(txn *rt.SceneTxn, id NodeID, hdr *nodeHeader, box *layoutBox, vis *visualFacet, ds *drawNodeState, emitDamage, devOn bool) bool {
	v.enc.BeginLeafSegment()
	rect := geom.RectF{X: float64(box.AbsX), Y: float64(box.AbsY), W: float64(box.Rect[2]), H: float64(box.Rect[3])}
	v.emitBoxShadows(id, hdr, vis, rect, false)
	_, _ = v.emitBoxSurface(id, hdr, vis, rect, false, 1, nil, devOn)
	v.emitBoxShadows(id, hdr, vis, rect, true)
	if ds.fn != nil {
		ds.fn(v.prepareCanvas(), rect)
	}
	if ds.overFn != nil {
		ds.overFn(v.prepareCanvas(), rect)
	}
	if devOn {
		v.enc.TagDevItemRange(0, uint64(id))
	}
	if !v.enc.LeafStacksBalanced() || v.enc.SegmentLayerOpCount() > 0 || v.enc.SegmentSpanCount() > 0 {
		v.enc.EndLeafSegmentFallback(!txn.HasSharedXFs)
		return false
	}
	v.commitLeafRetainedSeg(&ds.seg, box.AbsX, box.AbsY, emitDamage, devOn, true)
	ds.segRect = box.Rect
	return true
}

func (v *Root) emitTextLeafSegment(txn *rt.SceneTxn, id NodeID, box *layoutBox, st *layoutStyle, vis *visualFacet, tx *textNodeState, col [4]float32, hasClip bool, clip geom.RectF, inDynScale, emitDamage, devOn bool) bool {
	v.enc.BeginLeafSegment()
	var insets Edge
	if st.Pad != (Edge{}) || vis.HasBorder {
		insets = v.nodeContentInsets(id, v.effectiveDir(id) == DirRTL)
	}
	ox, oy := box.AbsX+insets.Left, box.AbsY+insets.Top
	contentW := max(box.Rect[2]-insets.Left-insets.Right, 0)
	if tx.str != "" {
		if tx.layout == nil && v.textSys != nil {
			tx.layout = v.textSys.LayoutFrom(nil, v.textParamsForRTL(tx, contentW, v.effectiveDir(id) == DirRTL))
		}
		_ = v.emitShapedTextLayout(tx.layout, ox, oy, col, hasClip, clip, inDynScale)
	}
	if devOn {
		v.enc.TagDevItemRange(0, uint64(id))
	}
	if !v.enc.LeafStacksBalanced() {
		v.enc.EndLeafSegmentFallback(!txn.HasSharedXFs)
		return false
	}
	v.commitLeafRetainedSeg(&tx.seg, box.AbsX, box.AbsY, emitDamage, devOn, true)
	tx.segCol, tx.segLayout, tx.segW = col, tx.layout, box.Rect[2]
	return true
}

func (v *Root) emitDocBandSegment(txn *rt.SceneTxn, id NodeID, dl *text.DocLayout, bc *docBandCache, pStart, pEnd int, hash uint64, ox, oy, width, scale float32, col [4]float32, repackEpoch uint64, inDynScale, emitDamage, devOn bool) bool {
	startTxnXFs, startXFs, startClips := len(txn.Transforms), v.enc.TransformCount(), v.enc.ClipCount()
	v.encodeDocBandLocked(dl, pStart, pEnd, ox, oy, col, inDynScale)
	if devOn {
		v.enc.TagDevItemRange(0, uint64(id))
	}
	if len(txn.Transforms) != startTxnXFs || v.enc.TransformCount() != startXFs || v.enc.ClipCount() != startClips {
		return false
	}
	nb, hasNB := v.enc.OpenSegmentLocalBounds()
	var dmgBuf [docBandSize * 2]geom.RectF
	localDmg := dmgBuf[:0]
	if emitDamage {
		if bc.valid && bc.startPara == pStart && bc.endPara == pEnd {
			localDmg = appendDocParaLocalDamage(localDmg, ox, oy, width, bc, dl, pStart, pEnd)
			if len(localDmg) == 0 {
				if bc.localBounds.W > 0 {
					localDmg = append(localDmg, bc.localBounds)
				}
				if hasNB {
					localDmg = append(localDmg, nb)
				}
			}
		} else {
			if bc.valid && bc.localBounds.W > 0 {
				localDmg = append(localDmg, bc.localBounds)
			}
			if hasNB && v.hasEmittedOnce {
				localDmg = append(localDmg, nb)
			}
		}
	}
	v.enc.CommitSegment(bc.segID, ox, oy, devOn, true, localDmg)
	bc.startPara, bc.endPara = pStart, pEnd
	bc.bandHash = hash
	bc.repackEpoch = repackEpoch
	bc.ox, bc.oy, bc.scale, bc.col = ox, oy, scale, col
	bc.localBounds = nb
	fillDocBandParaMeta(bc, dl, pStart, pEnd)
	bc.valid, bc.devOn = true, devOn
	return true
}

func (v *Root) emitScopeLeafSegment(id NodeID, ws *emitWalkState, box *layoutBox, ss *scopeSlot, scCtx *segEmitCtx, effZ int32, emitDamage bool) (skipped, retained bool) {
	startScopes, startOrder, compStart := v.childScopeCounter, len(ws.txn.Order), len(ws.txn.CompositorLayers)
	v.enc.ResetOpenSegmentBase()
	v.enc.BeginLeafSegment()
	skipped = v.emitChildrenZ(id, ws, effZ, scCtx.hasClip, scCtx.clip)
	canRetainLeaf := v.childScopeCounter == startScopes && len(ws.txn.Order) == startOrder &&
		len(ws.txn.CompositorLayers) == compStart &&
		v.enc.CurrentSpan() == 0 &&
		v.enc.SegmentLayerOpCount() == 0 && v.enc.SegmentSpanCount() == 0 &&
		v.enc.LeafStacksBalanced()
	if !canRetainLeaf {
		v.enc.EndLeafSegmentFallback(!ws.txn.HasSharedXFs)
		return skipped, false
	}
	if ss.seg.segID == 0 {
		ss.seg.segID = v.allocSegID()
	}
	nb, hasNB := v.enc.OpenSegmentScreenBounds()
	if emitDamage && scCtx.xfIdx == 0 {
		if ss.segHasBounds {
			ws.txn.DamageRects = append(ws.txn.DamageRects, ss.segBounds)
		}
		if hasNB {
			ws.txn.DamageRects = append(ws.txn.DamageRects, nb)
		}
	}
	v.commitLeafRetainedSeg(&ss.seg, box.AbsX, box.AbsY, emitDamage && scCtx.xfIdx != 0, ws.devOn, !ws.inPlaceOnly)
	ss.segBounds, ss.segHasBounds, ss.segSkipped = nb, hasNB, skipped
	if !ws.inPlaceOnly {
		ss.segZ, ss.segAccessOn = effZ, ws.accessOn
	}
	return skipped, true
}

func (v *Root) captureSegEmitCtx(scale float32, hasClip bool, clip geom.RectF, inDynamicXF, inDynamicScale, inPassThrough bool) segEmitCtx {
	curXF, curClip := v.enc.CurrentTransform(), v.enc.CurrentClip()
	hasParClip, parClipNode := v.enc.CurrentClipSnap()
	axisClip, axisRect := v.enc.AxisClipSnap()
	parentXF, _ := v.enc.TransformAt(curXF)
	return segEmitCtx{
		xfIdx:          curXF,
		clipIdx:        curClip,
		hasParClip:     hasParClip,
		axisClip:       axisClip,
		hasClip:        hasClip,
		inDynamicXF:    inDynamicXF,
		inDynamicScale: inDynamicScale,
		inPassThrough:  inPassThrough,
		scale:          scale,
		parentXF:       parentXF,
		parClip:        parClipNode,
		axisRect:       axisRect,
		clip:           clip,
	}
}

func (v *Root) docVisibleBands(tx *textNodeState) (dl *text.DocLayout, totalP, firstBand, lastBand int, ok bool) {
	if tx == nil || tx.doc == nil || len(tx.docBands) == 0 || v.textSys == nil {
		return nil, 0, 0, 0, false
	}
	dl = tx.doc
	if tx.src != nil && tx.src.Version() != dl.Version() {
		dl.SyncSource()
		tx.srcVer = tx.src.Version()
	}
	totalP = dl.ParagraphCount()
	numBands := (totalP + docBandSize - 1) / docBandSize
	if numBands == 0 || numBands != len(tx.docBands) {
		return nil, 0, 0, 0, false
	}
	totalH := dl.TotalHeight()
	y0, y1 := float32(0), totalH
	if tx.docScrollID != 0 && tx.docBaseClip.H > 0 {
		_, sy := v.scrollOffsetForLayout(tx.docScrollID)
		y0 = max(float32(tx.docBaseClip.Y)+sy-tx.seg.absY-4, 0)
		y1 = min(float32(tx.docBaseClip.Y+tx.docBaseClip.H)+sy-tx.seg.absY+4, totalH)
		if y1 <= y0 {
			return nil, 0, 0, 0, false
		}
	} else if tx.seg.ctx.hasClip {
		y0 = max(float32(tx.seg.ctx.clip.Y)-tx.seg.absY-4, 0)
		y1 = min(float32(tx.seg.ctx.clip.Y+tx.seg.ctx.clip.H)-tx.seg.absY+4, totalH)
		if y1 <= y0 {
			return nil, 0, 0, 0, false
		}
	}
	dl.EnsureWindow(y0, y1)
	pFirst := dl.ParagraphAtY(y0)
	pLast := pFirst
	for pLast < totalP && dl.ParagraphY(pLast) <= y1 {
		pLast++
	}
	if pLast <= pFirst {
		return nil, 0, 0, 0, false
	}
	firstBand = pFirst / docBandSize
	lastBand = (pLast - 1) / docBandSize
	if firstBand < tx.docActiveFirst || lastBand > tx.docActiveLast {
		return nil, 0, 0, 0, false
	}
	for b := firstBand; b <= lastBand; b++ {
		bc := &tx.docBands[b]
		pStart, pEnd := b*docBandSize, min((b+1)*docBandSize, totalP)
		if !bc.valid || bc.segID == 0 || bc.startPara != pStart || bc.endPara != pEnd {
			return nil, 0, 0, 0, false
		}
	}
	return dl, totalP, firstBand, lastBand, true
}

func (v *Root) dirtySegOrder(id NodeID) uint32 {
	if id == 0 || int(id) >= v.nodeLen() {
		return math.MaxUint32
	}
	hdr := v.hdr(id)
	switch hdr.Kind {
	case nodeScope:
		if hdr.OwnedScope >= 2 && int(hdr.OwnedScope) < len(v.scopes) {
			return v.scopes[hdr.OwnedScope].seg.orderIdx
		}
	case nodeText:
		if tx := v.nodeText(id); tx != nil {
			return tx.seg.orderIdx
		}
	case nodeBox:
		if ds := v.draws[id]; ds != nil {
			return ds.seg.orderIdx
		}
	}
	return math.MaxUint32
}

// canEmitRetainedSeedsInPlace checks whether every dirty node in dirtySegNodes is a valid
// retained segment whose inherited transform/clip/layout context is unchanged.
func (v *Root) canEmitRetainedSeedsInPlace(scale float32, accessOn, devOn bool) bool {
	for _, id := range v.dirtySegNodes {
		if id == 0 || int(id) >= v.nodeLen() {
			return false
		}
		hdr, box, st, vis := v.hdr(id), v.box(id), v.sty(id), v.vis(id)
		if !hdr.isAlive() || hdr.Flags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagDeferredLayout) != 0 || v.hasExitingAncestor(id) {
			return false
		}
		switch hdr.Kind {
		case nodeScope:
			if hdr.OwnedScope < 2 || int(hdr.OwnedScope) >= len(v.scopes) {
				return false
			}
			ss := &v.scopes[hdr.OwnedScope]
			if !ss.alive || !ss.seg.active() || hdr.ZOrder != ss.segZ ||
				ss.seg.ctx.scale != scale || ss.segAccessOn != accessOn || ss.seg.devOn != devOn ||
				box.AbsX != ss.seg.absX || box.AbsY != ss.seg.absY ||
				ss.seg.ctx.clipXFInvalid() ||
				hdr.Flags&(nodeFlagPortal|nodeFlagAnchor) != 0 || !v.nodeHasNoChrome(id, st, vis, hdr) {
				return false
			}
		case nodeText:
			tx := v.nodeText(id)
			if tx == nil || tx.seg.ctx.scale != scale || tx.seg.devOn != devOn || tx.seg.ctx.clipXFInvalid() {
				return false
			}
			col := resolveFgRGBA(vis)
			if tx.doc != nil && len(tx.docBands) > 0 {
				if box.AbsX != tx.seg.absX || box.AbsY != tx.seg.absY || col != tx.segCol {
					return false
				}
				_, _, firstBand, lastBand, ok := v.docVisibleBands(tx)
				if !ok {
					return false
				}
				for b := firstBand; b <= lastBand; b++ {
					if tx.docBands[b].devOn != devOn {
						return false
					}
				}
			} else if accessOn || !v.isPureRetainedTextLeaf(id, st, vis, hdr, tx) ||
				!tx.seg.active() || box.AbsX != tx.seg.absX || box.AbsY != tx.seg.absY || col != tx.segCol {
				return false
			}
		case nodeBox:
			ds := v.draws[id]
			if !v.isPureRetainedDrawLeaf(id, st, vis, hdr, ds) ||
				!ds.seg.active() || ds.seg.devOn != devOn || ds.seg.ctx.scale != scale || ds.seg.ctx.clipXFInvalid() ||
				box.AbsX != ds.seg.absX || box.AbsY != ds.seg.absY || box.Rect != ds.segRect {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// emitDirtyRetainedSeeds re-emits each dirty retained segment directly into the store-backed
// SceneTxn using the exact same leaf emitters as emitSubtreeZ (in orderIdx order).
// Returns false if any segment breaks leaf constraints so emitSnapshot retries a root walk.
func (v *Root) emitDirtyRetainedSeeds(ws *emitWalkState) bool {
	if len(v.dirtySegNodes) > 1 {
		for i := 1; i < len(v.dirtySegNodes); i++ {
			id := v.dirtySegNodes[i]
			ord := v.dirtySegOrder(id)
			j := i - 1
			for j >= 0 && v.dirtySegOrder(v.dirtySegNodes[j]) > ord {
				v.dirtySegNodes[j+1] = v.dirtySegNodes[j]
				j--
			}
			v.dirtySegNodes[j+1] = id
		}
	}

	invalidateProcessed := func(processed int) {
		if processed > 0 {
			v.pendingFullDamage = true
		}
		for k := 0; k < processed && k < len(v.dirtySegNodes); k++ {
			v.invalidateNodeRetainedSeg(v.dirtySegNodes[k], nil)
		}
	}

	applyCtx := func(sc *segEmitCtx) {
		v.enc.SetSegmentContext(sc.xfIdx, sc.clipIdx, sc.axisClip, sc.axisRect, sc.inDynamicXF)
		ws.inPassThrough = sc.inPassThrough
		if sc.inDynamicXF {
			ws.dynamicXFDepth = 1
		} else {
			ws.dynamicXFDepth = 0
		}
		if sc.inDynamicScale {
			ws.dynamicScaleDepth = 1
		} else {
			ws.dynamicScaleDepth = 0
		}
	}

	for idx, id := range v.dirtySegNodes {
		hdr, box, st, vis := v.hdr(id), v.box(id), v.sty(id), v.vis(id)
		switch hdr.Kind {
		case nodeScope:
			ss := &v.scopes[hdr.OwnedScope]
			applyCtx(&ss.seg.ctx)
			v.childScopeCounter = 0
			_, retained := v.emitScopeLeafSegment(id, ws, box, ss, &ss.seg.ctx, ss.segZ, true)
			if !retained {
				invalidateProcessed(idx)
				return false
			}

		case nodeText:
			tx := v.nodeText(id)
			col := resolveFgRGBA(vis)
			applyCtx(&tx.seg.ctx)
			if tx.doc != nil && len(tx.docBands) > 0 {
				dl, totalP, firstBand, lastBand, _ := v.docVisibleBands(tx)
				for b := firstBand; b <= lastBand; b++ {
					pStart, pEnd := b*docBandSize, min((b+1)*docBandSize, totalP)
					hash := docBandHash(dl, pStart, pEnd)
					bc := &tx.docBands[b]
					if hash == bc.bandHash {
						continue
					}
					if !v.emitDocBandSegment(ws.txn, id, dl, bc, pStart, pEnd, hash, tx.seg.absX, tx.seg.absY, box.Rect[2], ws.scale, col, ws.repackEpoch, tx.seg.ctx.inDynamicScale, true, ws.devOn) {
						invalidateProcessed(idx)
						return false
					}
				}
			} else {
				if !v.emitTextLeafSegment(ws.txn, id, box, st, vis, tx, col, tx.seg.ctx.hasClip, tx.seg.ctx.clip, tx.seg.ctx.inDynamicScale, true, ws.devOn) {
					invalidateProcessed(idx)
					return false
				}
			}

		case nodeBox:
			ds := v.draws[id]
			applyCtx(&ds.seg.ctx)
			if !v.emitDrawLeafSegment(ws.txn, id, hdr, box, vis, ds, true, ws.devOn) {
				invalidateProcessed(idx)
				return false
			}
		}
	}
	if v.textSys != nil && textbridge.Full(v.textSys) {
		invalidateProcessed(len(v.dirtySegNodes))
		return false
	}
	return true
}

func fillDocBandParaMeta(bc *docBandCache, dl *text.DocLayout, pStart, pEnd int) {
	for p := pStart; p < pEnd && p-pStart < docBandSize; p++ {
		k := p - pStart
		bc.paraGens[k] = dl.ParagraphGen(p)
		bc.paraY[k] = dl.ParagraphY(p)
		bc.paraH[k] = dl.ParagraphHeight(p)
	}
}

func appendDocParaLocalDamage(dst []geom.RectF, ox, oy, width float32, bc *docBandCache, dl *text.DocLayout, pStart, pEnd int) []geom.RectF {
	w := float64(max(width, 1)) + 4
	x := float64(ox) - 2
	for p := pStart; p < pEnd && p-pStart < docBandSize; p++ {
		k := p - pStart
		gen := dl.ParagraphGen(p)
		py := dl.ParagraphY(p)
		ph := dl.ParagraphHeight(p)
		if gen != bc.paraGens[k] || py != bc.paraY[k] || ph != bc.paraH[k] {
			if bc.paraH[k] > 0 {
				dst = append(dst, geom.RectF{X: x, Y: float64(oy+bc.paraY[k]) - 4, W: w, H: float64(max(bc.paraH[k], 16)) + 8})
			}
			if ph > 0 {
				dst = append(dst, geom.RectF{X: x, Y: float64(oy+py) - 4, W: w, H: float64(max(ph, 16)) + 8})
			}
		}
	}
	return dst
}

// tryEmitRetainedLeaf is called by emitSubtreeZ to reuse a clean retained segment in O(1)
// or re-encode a dirty retained segment directly into the store-backed SceneTxn.
func (v *Root) tryEmitRetainedLeaf(id NodeID, ws *emitWalkState, hdr *nodeHeader, box *layoutBox, st *layoutStyle, vis *visualFacet, effZ int32, exiting, hasClip bool, clip geom.RectF) (handled, skipped bool) {
	if ws.inPlaceOnly {
		// Inside a scope leaf re-emit during seed-only mode: nested scopes/retained leaves
		// cannot split order cleanly without a root walk; bump childScopeCounter to force fallback.
		if hdr.Kind == nodeScope && hdr.OwnedScope >= 2 {
			v.childScopeCounter++
		}
		return false, false
	}
	switch hdr.Kind {
	case nodeScope:
		if hdr.OwnedScope < 2 || int(hdr.OwnedScope) >= len(v.scopes) {
			break
		}
		ss := &v.scopes[hdr.OwnedScope]
		if !exiting && v.enc.CurrentSpan() == 0 && ws.animSegDepth == 0 && hdr.Flags&(nodeFlagPortal|nodeFlagAnchor) == 0 && v.nodeHasNoChrome(id, st, vis, hdr) {
			v.childScopeCounter++
			scCtx := v.captureSegEmitCtx(ws.scale, hasClip, clip, ws.dynamicXFDepth > 0, ws.dynamicScaleDepth > 0, ws.inPassThrough)
			clean := hdr.Dirty&(nodeDirtySubtreeEmit|nodeDirtyEmitSelf) == 0 &&
				ss.seg.ctxMatches(&scCtx, ws.devOn, false, geom.RectF{}) &&
				ss.segZ == effZ && ss.segAccessOn == ws.accessOn &&
				ss.seg.ctx.inDynamicXF == scCtx.inDynamicXF && ss.seg.ctx.inPassThrough == scCtx.inPassThrough &&
				ss.seg.absX == box.AbsX && ss.seg.absY == box.AbsY &&
				(!hasClip || (ss.seg.ctx.hasClip && ss.seg.ctx.clip == clip) || !ss.segSkipped)
			if clean {
				v.reuseRetainedSeg(&ss.seg, ws, &scCtx, hdr)
				return true, ss.segSkipped
			}
			v.flushChrome(ws, false)
			scopeDirty := hdr.Dirty&(nodeDirtySubtreeEmit|nodeDirtyEmitSelf) != 0 || !ss.segHasBounds || box.AbsX != ss.seg.absX || box.AbsY != ss.seg.absY
			emitDmg := !ws.txn.FullDamage && scopeDirty
			childSkipped, retained := v.emitScopeLeafSegment(id, ws, box, ss, &scCtx, effZ, emitDmg)
			if retained {
				v.commitRetainedSegOrder(&ss.seg, ws, &scCtx, hdr)
			} else {
				if ss.seg.ctx.xfIdx == 0 && ss.segHasBounds && emitDmg {
					ws.txn.DamageRects = append(ws.txn.DamageRects, ss.segBounds)
				}
				ss.seg.retire(&ws.txn.Deletes)
				ss.segHasBounds = false
				hdr.Flags |= nodeFlagEmitted
				hdr.Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf
			}
			return true, childSkipped
		}
		if ss.seg.valid || ss.seg.segID != 0 {
			ss.seg.retire(&ws.txn.Deletes)
			ss.segHasBounds = false
		}
		v.childScopeCounter++

	case nodeText:
		tx := v.nodeText(id)
		if !exiting && hdr.SparseMask&sparseSticky == 0 && v.enc.CurrentSpan() == 0 && ws.animSegDepth == 0 && !ws.accessOn && v.isPureRetainedTextLeaf(id, st, vis, hdr, tx) {
			v.childScopeCounter++
			scCtx := v.captureSegEmitCtx(ws.scale, hasClip, clip, ws.dynamicXFDepth > 0, ws.dynamicScaleDepth > 0, ws.inPassThrough)
			col := resolveFgRGBA(vis)
			clean := hdr.Dirty&(nodeDirtySubtreeEmit|nodeDirtyEmitSelf) == 0 && tx.segLayout == tx.layout && tx.segW == box.Rect[2]
			if clean && tx.seg.ctxMatches(&scCtx, ws.devOn, hasClip, clip) && tx.seg.absX == box.AbsX && tx.seg.absY == box.AbsY && tx.segCol == col {
				v.reuseRetainedSeg(&tx.seg, ws, &scCtx, hdr)
				return true, false
			}
			v.prepareRetainedSegEmit(&tx.seg, ws)
			emitDmg := !ws.txn.FullDamage && (!clean || tx.seg.absX != box.AbsX || tx.seg.absY != box.AbsY)
			if v.emitTextLeafSegment(ws.txn, id, box, st, vis, tx, col, hasClip, clip, ws.dynamicScaleDepth > 0, emitDmg, ws.devOn) {
				v.commitRetainedSegOrder(&tx.seg, ws, &scCtx, hdr)
			} else {
				tx.seg.retire(&ws.txn.Deletes)
				hdr.Flags |= nodeFlagEmitted
				hdr.Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf
			}
			return true, false
		}
		if tx != nil && tx.doc == nil && (tx.seg.valid || tx.seg.segID != 0) {
			tx.seg.retire(&ws.txn.Deletes)
		}

	case nodeBox:
		ds := v.draws[id]
		if !exiting && hdr.SparseMask&sparseSticky == 0 && v.enc.CurrentSpan() == 0 && ws.animSegDepth == 0 && v.isPureRetainedDrawLeaf(id, st, vis, hdr, ds) {
			v.childScopeCounter++
			scCtx := v.captureSegEmitCtx(ws.scale, hasClip, clip, ws.dynamicXFDepth > 0, ws.dynamicScaleDepth > 0, ws.inPassThrough)
			clean := hdr.Dirty&(nodeDirtySubtreeEmit|nodeDirtyEmitSelf) == 0 && ds.segRect == box.Rect
			if clean && ds.seg.ctxMatches(&scCtx, ws.devOn, hasClip, clip) && ds.seg.absX == box.AbsX && ds.seg.absY == box.AbsY {
				v.reuseRetainedSeg(&ds.seg, ws, &scCtx, hdr)
				return true, false
			}
			v.prepareRetainedSegEmit(&ds.seg, ws)
			emitDmg := !ws.txn.FullDamage && (!clean || ds.seg.absX != box.AbsX || ds.seg.absY != box.AbsY)
			if v.emitDrawLeafSegment(ws.txn, id, hdr, box, vis, ds, emitDmg, ws.devOn) {
				v.commitRetainedSegOrder(&ds.seg, ws, &scCtx, hdr)
			} else {
				ds.seg.retire(&ws.txn.Deletes)
				hdr.Flags |= nodeFlagEmitted
				hdr.Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf
			}
			return true, false
		}
		if ds != nil && (ds.seg.valid || ds.seg.segID != 0) {
			ds.seg.retire(&ws.txn.Deletes)
		}
	}
	if hdr.Kind != nodeBox {
		if ds := v.draws[id]; ds != nil && (ds.seg.valid || ds.seg.segID != 0) {
			ds.seg.retire(&ws.txn.Deletes)
		}
	}
	return false, false
}
