package ui

import (
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gfx/textbridge"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) allocSegID() rt.SegmentID {
	v.nextSegID++
	if v.nextSegID == 0 {
		v.nextSegID = 1
	}
	return v.nextSegID
}

func (v *Root) recordEmitDamage(r geom.RectF) {
	if v != nil && v.hasEmittedOnce && r.W > 0 && r.H > 0 {
		v.pendingEmitDamage = append(v.pendingEmitDamage, r)
	}
}

func (v *Root) propagateEmitDirtyUp(id NodeID) {
	for p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		if pn := v.hdr(p); !pn.isAlive() || pn.Dirty&nodeDirtySubtreeEmit != 0 {
			break
		} else {
			pn.Dirty |= nodeDirtySubtreeEmit
		}
	}
}

func (v *Root) clearEmitDirtyUpIfClean(id NodeID) {
	for p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		pn := v.hdr(p)
		if pn.Dirty&nodeDirtySubtreeEmit == 0 {
			break
		}
		if pn.Dirty&nodeDirtyEmitSelf != 0 {
			break
		}
		anyDirty := false
		for ch := pn.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			if v.hdr(ch).Dirty&(nodeDirtySubtreeEmit|nodeDirtyEmitSelf) != 0 {
				anyDirty = true
				break
			}
		}
		if anyDirty {
			break
		}
		pn.Dirty &^= nodeDirtySubtreeEmit
	}
}

func (v *Root) clearSubtreeEmitDirty(id NodeID) {
	if id == 0 || int(id) >= v.nodeLen() {
		return
	}
	h := v.hdr(id)
	h.Flags |= nodeFlagEmitted
	h.Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf
	for ch := h.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		v.clearSubtreeEmitDirty(ch)
	}
}

func (v *Root) resolvedTextResources() gpu.Resources {
	var res gpu.Resources
	if v.surf != nil {
		res = v.surf.ResolvedResources()
	}
	if v.textSys != nil {
		res.MaskAtlas, res.ShapeAtlas, res.ColorAtlas, res.AtlasLocker = textbridge.Atlases(v.textSys)
	}
	return res
}

type emitWalkState struct {
	txn               *rt.SceneTxn
	scale             float32
	repackEpoch       uint64
	accessOn          bool
	devOn             bool
	inExiting         bool
	inPassThrough     bool
	inPlaceOnly       bool
	chromeIdx         int
	dynamicXFDepth    int
	dynamicScaleDepth int
	animSegDepth      int
	curScrollID       NodeID
	curScrollBaseClip geom.RectF
}

func (v *Root) ensureCurveTable() *scene.CurveTable {
	if v.svgCurveTbl == nil {
		v.svgCurveTbl = scene.NewCurveTable()
	}
	return v.svgCurveTbl
}

func (v *Root) ensureChromeSegID(idx int) rt.SegmentID {
	for len(v.chromeSegIDs) <= idx {
		v.chromeSegIDs = append(v.chromeSegIDs, v.allocSegID())
	}
	return v.chromeSegIDs[idx]
}

func (v *Root) flushChrome(w *emitWalkState, force bool) {
	if w.inPlaceOnly {
		return
	}
	if !force && !v.enc.SegmentHasContent() {
		return
	}
	segID := v.ensureChromeSegID(w.chromeIdx)
	w.chromeIdx++
	baseXF, baseClip := v.enc.OpenSegmentBase()
	v.enc.CommitSegment(segID, 0, 0, w.devOn, false, nil)
	w.txn.Order = append(w.txn.Order, rt.OrderEntry{
		ID:       segID,
		BaseXF:   baseXF,
		BaseClip: baseClip,
	})
}

func (v *Root) resetDirtyTrackingLists() {
	for _, id := range v.dirtySegNodes {
		if id != 0 && int(id) < v.nodeLen() {
			v.hdr(id).Flags &^= nodeFlagDirtySeg
		}
	}
	v.dirtySegNodes = v.dirtySegNodes[:0]
	v.deletedSegIDs = v.deletedSegIDs[:0]
	v.orderEmitDirty = false
	v.nonLeafEmitDirty = false
}

func (v *Root) syncCurveTableToTxn(txn *rt.SceneTxn) {
	if v.svgCurveTbl == nil {
		return
	}
	shapes := v.svgCurveTbl.Shapes()
	curveVer := v.svgCurveTbl.Version()
	compactEpoch := v.svgCurveTbl.CompactEpoch() + 1
	if len(shapes) <= 1 && v.lastSentCurveVer == 0 {
		return
	}
	txn.CurveTableEpoch = curveVer
	txn.CurveCompactEpoch = compactEpoch
	if txn.FullReplace || curveVer != v.lastSentCurveVer || compactEpoch != v.lastSentCurveCompact {
		txn.HasCurveTable = true
		if len(shapes) > 1 {
			segs := v.svgCurveTbl.Segs()
			bands := v.svgCurveTbl.Bands()
			indices := v.svgCurveTbl.Indices()
			p0, p1, p2, p3 := v.lastSentCurveLens[0], v.lastSentCurveLens[1], v.lastSentCurveLens[2], v.lastSentCurveLens[3]
			if !txn.FullReplace && v.lastSentCurveVer != 0 && compactEpoch == v.lastSentCurveCompact &&
				p0 > 0 && len(shapes) >= p0 && len(segs) >= p1 && len(bands) >= p2 && len(indices) >= p3 {
				txn.CurveAppendOnly = true
				txn.CurveShapes = append(txn.CurveShapes, shapes[p0:]...)
				txn.CurveSegs = append(txn.CurveSegs, segs[p1:]...)
				txn.CurveBands = append(txn.CurveBands, bands[p2:]...)
				txn.CurveIndices = append(txn.CurveIndices, indices[p3:]...)
			} else {
				txn.CurveAppendOnly = false
				txn.CurveShapes = append(txn.CurveShapes, shapes...)
				txn.CurveSegs = append(txn.CurveSegs, segs...)
				txn.CurveBands = append(txn.CurveBands, bands...)
				txn.CurveIndices = append(txn.CurveIndices, indices...)
			}
			v.lastSentCurveLens = [4]int{len(shapes), len(segs), len(bands), len(indices)}
		} else {
			txn.CurveAppendOnly = false
			v.lastSentCurveLens = [4]int{}
		}
		v.lastSentCurveVer = curveVer
		v.lastSentCurveCompact = compactEpoch
	}
}

func (v *Root) compactCurveTableAfterCommit() {
	if v.svgCurveTbl == nil || !v.svgCurveTbl.NeedsCompactCheck() {
		return
	}
	ws := v.surf.WorkScene()
	remap, compacted := v.svgCurveTbl.CompactMarked(func(mark []bool) {
		for i := range ws.Items {
			it := ws.Items[i]
			if k, _, _ := scene.UnpackItemKind(it.Kind); k == scene.KindCurve {
				if id := int(math.Float32bits(it.Param[0])); id > 0 && id < len(mark) {
					mark[id] = true
				}
			}
		}
	})
	_ = v.svgCurveTbl.DrainDirty()
	if !compacted {
		return
	}
	shapes := v.svgCurveTbl.Shapes()
	bands := v.svgCurveTbl.Bands()
	indices := v.svgCurveTbl.Indices()
	segs := v.svgCurveTbl.Segs()
	curveVer := v.svgCurveTbl.Version()
	compactEpoch := v.svgCurveTbl.CompactEpoch() + 1
	evicted := v.surf.ApplyCompactedCurves(remap, shapes, bands, indices, segs, curveVer, compactEpoch)
	v.lastSentCurveVer = curveVer
	v.lastSentCurveCompact = compactEpoch
	if len(shapes) > 1 {
		v.lastSentCurveLens = [4]int{len(shapes), len(segs), len(bands), len(indices)}
	} else {
		v.lastSentCurveLens = [4]int{}
	}
	if len(evicted) > 0 {
		v.invalidateEvictedRetainedSegments(evicted)
	}
}

func (v *Root) invalidateEvictedRetainedSegments(evicted []rt.SegmentID) {
	hasEvicted := func(id rt.SegmentID) bool {
		return id != 0 && slices.Contains(evicted, id)
	}
	for i := 2; i < len(v.scopes); i++ {
		if v.scopes[i].alive && hasEvicted(v.scopes[i].seg.segID) {
			v.scopes[i].seg.valid = false
		}
	}
	for i := 1; i < v.textPool.n; i++ {
		tx := v.textSlot(uint32(i))
		if hasEvicted(tx.seg.segID) {
			tx.seg.valid = false
		}
		for j := range tx.docBands {
			if hasEvicted(tx.docBands[j].segID) {
				tx.docBands[j].valid = false
			}
		}
	}
	for _, ds := range v.draws {
		if ds != nil && hasEvicted(ds.seg.segID) {
			ds.seg.valid = false
		}
	}
}

func resolveFgRGBA(vis *visualFacet) [4]float32 {
	if vis.HasFg {
		return vis.FgRGBA
	}
	return [4]float32{1, 1, 1, 1}
}

func (v *Root) markCullExemptAncestors(start NodeID) {
	if v.cullExemptAncestors == nil {
		v.cullExemptAncestors = make(map[NodeID]struct{}, 16)
	}
	for cur := start; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		h := v.hdr(cur)
		if !h.isAlive() {
			break
		}
		if h.ClipMode != ClipNone || v.sty(cur).HasScroll || h.Flags&nodeFlagPortal != 0 {
			break
		}
		if _, seen := v.cullExemptAncestors[cur]; seen {
			break
		}
		v.cullExemptAncestors[cur] = struct{}{}
	}
}

func (v *Root) refreshCullExemptAncestors() {
	if len(v.cullExemptAncestors) > 0 {
		clear(v.cullExemptAncestors)
	}
	if len(v.transforms) == 0 && len(v.shadows) == 0 && len(v.anims) == 0 && len(v.floatParents) == 0 && len(v.outsetBorders) == 0 {
		return
	}
	for id := range v.floatParents {
		if id != 0 && int(id) < v.nodeLen() && v.hdr(id).isAlive() {
			v.markCullExemptAncestors(id)
		}
	}
	for id, tr := range v.transforms {
		if tr == nil || id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
			continue
		}
		if tr.hasMat4 || tr.tx != 0 || tr.ty != 0 || tr.hasScale || tr.hasRot ||
			tr.chX.handle != 0 || tr.chY.handle != 0 || tr.chSX.handle != 0 || tr.chSY.handle != 0 || tr.chRot.handle != 0 {
			v.markCullExemptAncestors(v.hdr(id).Parent)
		}
	}
	for id, shs := range v.shadows {
		if len(shs) == 0 || id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
			continue
		}
		v.markCullExemptAncestors(v.hdr(id).Parent)
	}
	for id, an := range v.anims {
		if an.key == 0 || an.flags == 0 || id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
			continue
		}
		v.markCullExemptAncestors(v.hdr(id).Parent)
	}
	for id := range v.outsetBorders {
		if id == 0 || int(id) >= v.nodeLen() || !v.hdr(id).isAlive() {
			continue
		}
		if b := v.borders[id]; b != nil && b.active() && b.Position != BorderInside && b.Position != BorderOverlay {
			v.markCullExemptAncestors(v.hdr(id).Parent)
		}
	}
}

func (v *Root) hasCullExemptDescendant(id NodeID) bool {
	if v == nil || len(v.cullExemptAncestors) == 0 {
		return false
	}
	_, ok := v.cullExemptAncestors[id]
	return ok
}

// emitSnapshot encodes View's retained UI tree directly into L1's SceneStore via a single
// unified SceneTxn + Encoder model. When only retained leaf/scope segments are dirty and
// frame order/shared transforms are unchanged, emitSceneWalk seeds directly at the dirty
// retained nodes in O(dirty); otherwise it walks from the root reusing clean segments in O(1).
func (v *Root) emitSnapshot() {
	if v == nil || v.surf == nil || v.rootNode == 0 || int(v.rootNode) >= v.nodeLen() {
		return
	}
	v.armPendingSettles()
	vp := v.surf.DIPViewport()
	w, h, scale := float32(vp.W), float32(vp.H), v.surf.Scale()
	if scale <= 0 {
		scale = 1
	}
	var clearCol [4]float32
	opaque := false
	if !v.surf.Env().ShowsMaterial {
		checkOpaque := func(id NodeID, mustCover bool) ([4]float32, bool) {
			if id == 0 || !v.nodeAlive(id) {
				return [4]float32{}, false
			}
			hdr := v.hdr(id)
			if hdr.Flags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagPortal) != 0 {
				return [4]float32{}, false
			}
			rv := v.vis(id)
			if !rv.HasBg || rv.BgRGBA[3] < 0.999 {
				return [4]float32{}, false
			}
			if (rv.HasOpacity && rv.Opacity < 0.999) || rv.Radii != ([4]float32{}) || rv.HasTransform || rv.HasAnim || rv.Blend != BlendNormal {
				return [4]float32{}, false
			}
			if hdr.SparseMask&sparseColorBind != 0 && v.colorBinds[id].bg.exprHandle() != 0 {
				return [4]float32{}, false
			}
			if hdr.SparseMask&sparseNativeView != 0 {
				return [4]float32{}, false
			}
			if mustCover {
				b := v.box(id)
				if b.AbsX > 0.5 || b.AbsY > 0.5 || b.AbsX+b.Rect[2] < w-0.5 || b.AbsY+b.Rect[3] < h-0.5 {
					return [4]float32{}, false
				}
			}
			return rv.BgRGBA, true
		}
		if v.vis(v.rootNode).HasBg {
			clearCol, opaque = checkOpaque(v.rootNode, false)
		} else {
			for ch := v.hdr(v.rootNode).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
				if v.hdr(ch).Flags&nodeFlagPortal != 0 {
					continue
				}
				cur := ch
				for cur != 0 && v.nodeAlive(cur) && v.hdr(cur).Kind == nodeScope && !v.vis(cur).HasBg {
					fc := v.hdr(cur).FirstChild
					if fc != 0 && v.hdr(fc).NextSibling == 0 {
						cur = fc
						continue
					}
					break
				}
				if col, ok := checkOpaque(cur, true); ok {
					clearCol, opaque = col, true
				}
				break
			}
		}
	}
	accessOn := v.surf.AccessibilityOn()
	devOn := v.devEmitItemNodesActive()
	if v.dev != nil && v.dev.hasOverrides.Load() {
		v.applyDevOverridesBeforeLayout()
	}

	var repackEpoch uint64
	atlasRepacked := false
	if v.textSys != nil {
		textbridge.BeginFrame(v.textSys)
		repackEpoch = textbridge.RepackEpoch(v.textSys)
		if v.hasEmittedOnce && repackEpoch != v.lastAtlasRepackEpoch {
			v.invalidateRetainedSegmentsForAtlasRepack()
			v.lastAtlasRepackEpoch = repackEpoch
			v.nonLeafEmitDirty = true
			atlasRepacked = true
		}
	}

	v.refreshStickyAncestors()
	if len(v.anchors) > 0 {
		if v.resolveAnchors(w, h) && len(v.portals) > 0 {
			if v.resolvePortalFloats(w, h) {
				v.resolveAnchors(w, h)
			}
		}
	}

	v.curFrameOpaque = opaque
	fullDamage := !v.hasEmittedOnce || v.pendingFullDamage || atlasRepacked || vp != v.lastEmitVP || scale != v.lastEmitScale || clearCol != v.lastEmitClear || opaque != v.lastEmitOpaque || accessOn != v.lastEmitAccess
	inPlaceOnly := !fullDamage && !v.orderEmitDirty && !v.nonLeafEmitDirty &&
		len(v.deletedSegIDs) == 0 && len(v.dirtySegNodes) > 0 &&
		v.canEmitRetainedSeedsInPlace(scale, accessOn, devOn)

	// Unified bounded-retry emit loop handles both O(dirty) in-place updates and ordered tree
	// walks (plus automatic fallback if a dirty segment escapes retained leaf constraints or
	// triggers a mid-frame glyph/shape atlas repack).
	for attempt := 0; attempt < 3; attempt++ {
		txn := v.surf.BeginScene()
		v.snapGen++
		txn.Gen = v.snapGen
		txn.LayoutWidth = w
		txn.LayoutHeight = h
		txn.Scale = scale
		txn.ClearColor = clearCol
		txn.Opaque = opaque
		txn.HasClearState = true
		txn.HasExplicitDamage = true
		txn.FullDamage = fullDamage
		txn.FullReplace = !inPlaceOnly && (!v.hasEmittedOnce || atlasRepacked)
		txn.HasFocusState = true
		fid := v.focusedID()
		txn.FocusedNode = uint64(fid)
		if fid != 0 {
			txn.FocusedGen = v.focused.gen
		}
		txn.FocusVisible = v.focusVisible
		txn.HasAccessFocus = accessOn
		if accessOn {
			txn.AccessFocus = v.resolvedAccessFocusID()
		}
		if !inPlaceOnly {
			if len(v.deletedSegIDs) > 0 {
				txn.Deletes = append(txn.Deletes, v.deletedSegIDs...)
			}
		}
		if !fullDamage && len(v.pendingEmitDamage) > 0 {
			txn.DamageRects = append(txn.DamageRects, v.pendingEmitDamage...)
		}

		v.enc.BeginScene(txn, !inPlaceOnly)
		v.enc.SetCurveTable(v.ensureCurveTable())
		v.svgEmitCount = 0
		v.childScopeCounter = 0

		ws := emitWalkState{
			txn:         txn,
			scale:       scale,
			repackEpoch: repackEpoch,
			accessOn:    accessOn,
			devOn:       devOn,
			inPlaceOnly: inPlaceOnly,
		}

		var ok bool
		if inPlaceOnly {
			ok = v.emitDirtyRetainedSeeds(&ws)
		} else {
			v.refreshCullExemptAncestors()
			vpRect := geom.RectF{W: float64(w), H: float64(h)}
			v.emitSubtreeZ(v.rootNode, &ws, 0, true, vpRect)

			// Emit floating portal nodes after normal content flow.
			v.syncPortalStack()
			for _, pe := range v.portalStack {
				if pe.node != 0 && int(pe.node) < v.nodeLen() && v.hdr(pe.node).isAlive() {
					prevEx, prevPT := ws.inExiting, ws.inPassThrough
					ws.inExiting = v.hasExitingAncestor(pe.node)
					ws.inPassThrough = v.hasPassThroughSubtreeAncestor(pe.node)
					v.emitSubtreeZ(pe.node, &ws, pe.zOrder, true, vpRect)
					ws.inExiting, ws.inPassThrough = prevEx, prevPT
				}
			}

			v.flushChrome(&ws, len(txn.Order) == 0 && txn.StagedCount() == 0)
			if ws.chromeIdx < len(v.chromeSegIDs) {
				for _, id := range v.chromeSegIDs[ws.chromeIdx:] {
					txn.Deletes = append(txn.Deletes, id)
				}
				v.chromeSegIDs = v.chromeSegIDs[:ws.chromeIdx]
			}
			ok = true
		}

		atlasFull := v.textSys != nil && textbridge.Full(v.textSys)
		if !ok || (atlasFull && attempt < 2) {
			v.enc.EndScene()
			v.surf.AbortScene(txn)
			if atlasFull {
				textbridge.MakeRoom(v.textSys)
				v.invalidateRetainedSegmentsForAtlasRepack()
				repackEpoch = textbridge.RepackEpoch(v.textSys)
				v.lastAtlasRepackEpoch = repackEpoch
				fullDamage = true
				atlasRepacked = true
				v.nonLeafEmitDirty = true
			}
			if inPlaceOnly {
				inPlaceOnly = false
				if v.pendingFullDamage {
					fullDamage = true
				}
			}
			continue
		}

		v.enc.EndScene()
		v.syncCurveTableToTxn(txn)
		txn.Resources = v.resolvedTextResources()
		if accessOn && !txn.FullDamage && !inPlaceOnly && txn.StagedCount() == 0 && len(txn.Deletes) == 0 {
			if meta := v.surf.ActiveMeta(); meta != nil && meta.AccessFocus != txn.AccessFocus {
				txn.FullDamage = true
			}
		}

		if inPlaceOnly {
			for _, id := range v.dirtySegNodes {
				if v.hdr(id).Kind == nodeScope {
					v.clearSubtreeEmitDirty(id)
				} else {
					v.hdr(id).Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf
				}
			}
			for _, id := range v.dirtySegNodes {
				v.clearEmitDirtyUpIfClean(id)
			}
		} else {
			v.hasEmittedOnce = true
			v.lastEmitVP = vp
			v.lastEmitScale = scale
			v.lastEmitClear = clearCol
			v.lastEmitOpaque = opaque
			v.lastEmitAccess = accessOn
		}

		v.pendingEmitDamage = v.pendingEmitDamage[:0]
		v.pendingFullDamage = false
		v.resetDirtyTrackingLists()
		v.surf.CommitScene(txn)
		v.compactCurveTableAfterCommit()
		v.syncCapWarnings()
		if v.textSys != nil {
			textbridge.EndFrame(v.textSys)
			v.lastAtlasRepackEpoch = textbridge.RepackEpoch(v.textSys)
		}
		return
	}
}
