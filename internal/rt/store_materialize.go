package rt

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt/hit"
)

func remapSegXF(xf uint16, seg *storeSeg, effBaseXF uint16) uint16 {
	if len(seg.Transforms) > 0 && xf >= seg.XFStart && int(xf-seg.XFStart) < len(seg.Transforms) {
		return rebaseUint16(uint32(seg.xfOff), uint32(xf-seg.XFStart))
	}
	if xf == seg.BaseXF {
		return effBaseXF
	}
	return xf
}

func remapSegClip(clip int32, seg *storeSeg, globalBaseClip int32) int32 {
	if clip == scene.ClipNone {
		return scene.ClipNone
	}
	if len(seg.Clips) > 0 && clip >= seg.ClipStart && int(clip-seg.ClipStart) < len(seg.Clips) {
		return seg.clipOff + (clip - seg.ClipStart)
	}
	if clip == seg.BaseClip {
		return globalBaseClip
	}
	return clip
}

func applySegTransforms(seg *storeSeg, work *scene.GPUScene, meta *SceneMeta, effBaseXF uint16, appendNew, keepNodes bool) {
	n := len(seg.Transforms)
	if n == 0 {
		return
	}
	if appendNew && len(work.Transforms)+n > math.MaxUint16+1 {
		capwarn.Add(capwarn.Transforms, uint64(len(work.Transforms)+n-(math.MaxUint16+1)))
		return
	}
	if !appendNew && (int(seg.xfOff)+n > len(work.Transforms) || int(seg.xfOff)+n > len(meta.TransformNodes)) {
		return
	}
	for k := range n {
		gIdx := int(seg.xfOff) + k
		var nd TransformNode
		if keepNodes {
			nd = meta.TransformNodes[gIdx]
		} else {
			if k < len(seg.TransformNodes) {
				nd = seg.TransformNodes[k]
			} else {
				nd = TransformNodeFromGPU(seg.Transforms[k], false)
			}
			nd.Parent = remapSegXF(nd.Parent, seg, effBaseXF)
		}
		parGPU := scene.TransformGPUFrom2D(scene.IdentityTransform(), work.Scale, false)
		if int(nd.Parent) < len(work.Transforms) {
			parGPU = work.Transforms[nd.Parent]
		}
		xf := ComposeTransformGPU(parGPU, nd, work.Scale, nd.SnapPixels)
		if appendNew {
			work.Transforms = append(work.Transforms, xf)
			meta.TransformNodes = append(meta.TransformNodes, nd)
		} else if work.Transforms[gIdx] != xf || meta.TransformNodes[gIdx] != nd {
			work.Transforms[gIdx], meta.TransformNodes[gIdx] = xf, nd
			work.MarkPoolDirty(scene.DirtyTrackTransforms, uint32(gIdx), 1)
		}
	}
}

func applySegClips(seg *storeSeg, work *scene.GPUScene, effBaseXF uint16, appendNew bool) bool {
	n := len(seg.Clips)
	if n == 0 || (!appendNew && int(seg.clipOff)+n > len(work.Clips)) {
		return false
	}
	dirty := false
	for k := range n {
		cl := seg.Clips[k]
		cl.ParentIdx = remapSegClip(cl.ParentIdx, seg, seg.globalBaseClip)
		cl.XFIdx = uint32(remapSegXF(uint16(cl.XFIdx), seg, effBaseXF))
		if cl.Flags&uint32(scene.ClipFlagAxisRect) != 0 {
			if cl.XFIdx != 0 || cl.ParentIdx != scene.ClipNone {
				cl.Flags &^= uint32(scene.ClipFlagAxisRect)
			} else if appendNew {
				work.SceneFlags |= scene.SceneFlagHasAxisRectClips
			}
		}
		if appendNew {
			work.Clips = append(work.Clips, cl)
		} else if gIdx := int(seg.clipOff) + k; work.Clips[gIdx] != cl {
			work.Clips[gIdx], dirty = cl, true
			work.MarkPoolDirty(scene.DirtyTrackClips, uint32(gIdx), 1)
		}
	}
	return dirty
}

// targetSlotDomain classifies which materialized pool a ChannelBind's ItemSlot
// and TargetSlot address so rebaseSegBind rebases strictly by slot domain.
type targetSlotDomain uint8

const (
	domainNone targetSlotDomain = iota
	domainParam
	domainTransform
	domainLayerOp
	domainClip
)

type bindSlotSpec struct {
	hasItem bool
	target  targetSlotDomain
}

var targetKindSlotSpec = [...]bindSlotSpec{
	TargetParamColor:        {hasItem: true, target: domainParam},
	TargetBorderColor:       {hasItem: true, target: domainNone},
	TargetRectSize:          {hasItem: true, target: domainNone},
	TargetItemRadius:        {hasItem: true, target: domainNone},
	TargetClipRadius:        {target: domainClip},
	TargetClipSize:          {target: domainClip},
	TargetBorderWidth:       {hasItem: true, target: domainNone},
	TargetTransform2D:       {target: domainTransform},
	TargetTransform3D:       {target: domainTransform},
	TargetLayerOpacity:      {target: domainLayerOp},
	TargetHoverChannel:      {},
	TargetShaderUniform:     {hasItem: true, target: domainParam},
	TargetCompositorOpacity: {},
}

func rebaseUint16(base, off uint32) uint16 {
	if raw := uint64(base) + uint64(off); raw <= math.MaxUint16 {
		return uint16(raw)
	}
	return 0
}

func rebaseSegBind(cb *ChannelBind, seg *storeSeg) {
	if int(cb.TargetKind) < len(targetKindSlotSpec) {
		spec := targetKindSlotSpec[cb.TargetKind]
		skipItem := (cb.TargetKind == TargetParamColor && cb.TargetSlot != 0) ||
			(cb.TargetKind == TargetShaderUniform && cb.UniformSlot >= 4)
		if spec.hasItem && !skipItem && len(seg.Items) > 0 && cb.ItemSlot >= seg.ItemStart {
			cb.ItemSlot = seg.itemStart + (cb.ItemSlot - seg.ItemStart)
		}
		switch spec.target {
		case domainParam:
			if cb.TargetSlot != 0 && len(seg.Params) > 0 && cb.TargetSlot >= seg.ParamStart {
				cb.TargetSlot = uint32(rebaseUint16(seg.paramStartPool, cb.TargetSlot-seg.ParamStart))
			}
		case domainTransform:
			cb.TargetSlot = uint32(remapSegXF(uint16(cb.TargetSlot), seg, seg.globalBaseXF))
		case domainLayerOp:
			if len(seg.LayerOps) > 0 && int32(cb.TargetSlot) >= seg.LayerOpStart {
				cb.TargetSlot = uint32(int32(seg.layerOpOff) + (int32(cb.TargetSlot) - seg.LayerOpStart))
			}
		case domainClip:
			cb.TargetSlot = uint32(remapSegClip(int32(cb.TargetSlot), seg, seg.globalBaseClip))
		}
	}
	if cb.ParentXF != 0 {
		cb.ParentXF = remapSegXF(cb.ParentXF, seg, seg.globalBaseXF)
	}
}

func rebaseSegAnimNode(an *AnimNode, seg *storeSeg) {
	if an.TransformSlot != 0 {
		an.TransformSlot = remapSegXF(an.TransformSlot, seg, seg.globalBaseXF)
	}
	if an.ParentXF != 0 {
		an.ParentXF = remapSegXF(an.ParentXF, seg, seg.globalBaseXF)
	}
	if an.HasBgItem && len(seg.Items) > 0 && an.BgItemSlot >= seg.ItemStart {
		an.BgItemSlot = seg.itemStart + (an.BgItemSlot - seg.ItemStart)
	}
	if an.BgParamSlot != 0 && len(seg.Params) > 0 && an.BgParamSlot >= seg.ParamStart {
		an.BgParamSlot = uint32(rebaseUint16(seg.paramStartPool, an.BgParamSlot-seg.ParamStart))
	}
	if an.FgItemCount > 0 && len(seg.Items) > 0 && an.FgItemStart >= seg.ItemStart {
		an.FgItemStart = seg.itemStart + (an.FgItemStart - seg.ItemStart)
	}
	if an.FgParamCount > 0 && len(seg.Params) > 0 && an.FgParamStart >= seg.ParamStart {
		an.FgParamStart = uint32(rebaseUint16(seg.paramStartPool, an.FgParamStart-seg.ParamStart))
	}
	if an.HasBorderItem && len(seg.Items) > 0 && an.BorderItemSlot >= seg.ItemStart {
		an.BorderItemSlot = seg.itemStart + (an.BorderItemSlot - seg.ItemStart)
	}
	if an.HasLayerOp && len(seg.LayerOps) > 0 && int32(an.LayerOpSlot) >= seg.LayerOpStart {
		an.LayerOpSlot = uint32(int32(seg.layerOpOff) + (int32(an.LayerOpSlot) - seg.LayerOpStart))
	}
	if an.HasClip {
		an.ClipSlot = remapSegClip(an.ClipSlot, seg, seg.globalBaseClip)
	}
}

func (st *SceneStore) rebaseItemsRange(items []scene.Item, bounds []scene.CullBounds, seg *storeSeg, effBaseXF uint16, globalBaseClip int32, curSpan, spanOff uint32, hasMultiSpan bool) {
	for i := range items {
		it, bd := &items[i], &bounds[i]
		origSpan := bd.SpanID
		oldXF, fl := scene.UnpackXFFlags(it.XFFlags)
		newXF := remapSegXF(oldXF, seg, effBaseXF)
		newXFFlags := scene.PackXFFlags(newXF, fl)
		it.XFFlags = newXFFlags
		it.ClipIdx = remapSegClip(it.ClipIdx, seg, globalBaseClip)
		bd.XFFlags = newXFFlags
		if !hasMultiSpan || int32(origSpan) < seg.SpanStart {
			bd.SpanID = curSpan
		} else {
			bd.SpanID = spanOff + (origSpan - uint32(seg.SpanStart))
		}

		kind, pid, aux := scene.UnpackItemKind(it.Kind)
		if kind == scene.KindGlyphRun {
			oldG := math.Float32bits(it.Param[0])
			newG := seg.glyphStartPool + (oldG - seg.GlyphStart)
			it.Param[0] = math.Float32frombits(newG)
			it.Geom[2] = float32(newG)
		} else if kind == scene.KindGradient {
			if pid != 0 && fl&scene.FlagParamColor == 0 && len(seg.Brushes) > 0 && uint32(pid) >= seg.BrushStart {
				pid = scene.ParamID(rebaseUint16(seg.brushStartPool, uint32(pid)-seg.BrushStart))
			}
		} else if kind == scene.KindCustom && len(seg.CustomBindings) > 0 {
			matID, bindID := scene.UnpackCustomRef(bd.PSOBucket)
			if bindID != 0 && bindID >= seg.CustomBindStart {
				if seg.customBindOff == 0 {
					bindID = 0
				} else {
					bindID = rebaseUint16(uint32(seg.customBindOff), uint32(bindID-seg.CustomBindStart))
				}
				bd.PSOBucket = scene.PackCustomRef(matID, bindID)
			}
		}
		if kind != scene.KindImage && (kind != scene.KindGradient || fl&scene.FlagParamColor != 0) && pid != 0 && len(seg.Params) > 0 && uint32(pid) >= seg.ParamStart {
			pid = scene.ParamID(rebaseUint16(seg.paramStartPool, uint32(pid)-seg.ParamStart))
		}
		it.Kind = scene.PackItemKind(kind, pid, aux)
	}
}

func (st *SceneStore) materializeFrom(prefixLen int, gen uint64, work *scene.GPUScene, meta *SceneMeta, hitIdx *hit.Index, access *AccessSync, explicitLocalDmg, hasAccessFocus, accumulate bool) (bindsChanged, hitsChanged, dropsChanged, accessChanged bool) {
	var prev *storeSeg
	if prefixLen > 0 && prefixLen <= len(st.order) {
		cand := st.byID[st.order[prefixLen-1]]
		if cand == nil || !cand.inOrder || !cand.endCursorsValid {
			prefixLen = 0
		} else {
			prev = cand
		}
	} else {
		prefixLen = 0
	}

	prevItemLen, prevGlyphLen, prevParamLen, prevCustomBindLen := len(work.Items), len(work.Glyphs), len(work.Params), len(work.CustomBindings)
	prevBrushLen, prevStopLen := len(work.Brushes), len(work.GradStops)
	if accumulate {
		var cutoffXF uint32
		if prefixLen > 0 && prev != nil {
			cutoffXF = prev.xfEnd
		}
		st.flushPendingLocalDamageBeforeMaterialize(work, cutoffXF)
	}
	if len(st.oldOrderScratch) > prefixLen {
		for _, id := range st.oldOrderScratch[prefixLen:] {
			if seg := st.byID[id]; seg != nil {
				seg.wasInOrderBefore = true
				if explicitLocalDmg && (!seg.inNewOrder || seg.tailMoved) {
					st.recordRangeDamage(work, seg.itemStart, seg.itemEnd, true)
				}
			}
		}
	}
	curSpan := uint32(0)
	if prefixLen == 0 {
		work.Reset()
		clear(st.metricMap)
		work.SnapGen, work.LayoutWidth, work.LayoutHeight = gen, st.layoutW, st.layoutH
		work.Scale, work.ClearColor, work.FullPoolDirty = max(st.scale, 1), st.clearColor, true
		work.BeginPoolEpoch(scene.DirtyTrackAll)

		// Reserved sentinel entries at slot 0, plus shared parent transforms/clips when provided.
		work.Params = append(work.Params, scene.ParamEntry{})
		meta.TransformNodes = meta.TransformNodes[:0]
		if len(st.sharedXFs) > 0 {
			work.Transforms = append(work.Transforms, st.sharedXFs...)
			for i := range st.sharedXFs {
				meta.TransformNodes = append(meta.TransformNodes, st.sharedXFNodeAt(i))
			}
		} else {
			work.Transforms = append(work.Transforms, scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, 0, 0}, work.Scale, false))
			meta.TransformNodes = append(meta.TransformNodes, TransformNode{Local2D: scene.IdentityTransform()})
		}
		if len(st.sharedClips) > 0 {
			work.Clips = append(work.Clips, st.sharedClips...)
		}
		syncAxisRectClipFlag(work)
		work.Spans = append(work.Spans, scene.SpanDesc{LayerOpIdx: -1, DepthBiasPassA: true, Bounds: geom.RectF{W: float64(st.layoutW), H: float64(st.layoutH)}})
		st.curveVersion++
		st.metricVersion++
		st.brushVersion++

		if st.hasCurveTable && len(st.curveShapes) > 1 {
			work.CurveShapes = append(work.CurveShapes, st.curveShapes...)
			work.CurveSegs = append(work.CurveSegs, st.curveSegs...)
			work.CurveBands = append(work.CurveBands, st.curveBands...)
			work.CurveIndices = append(work.CurveIndices, st.curveIndices...)
		}
		st.syncOSLayers(work, meta)

		meta.SnapGen, meta.Opaque, meta.AccessFocus = gen, st.opaque, st.accessFocus
		meta.FocusedNode, meta.FocusedGen, meta.FocusVisible = st.focusedNode, st.focusedGen, st.focusVisible
		meta.Hits, meta.DropTargets, meta.ChannelBinds, meta.AnimNodes = meta.Hits[:0], meta.DropTargets[:0], meta.ChannelBinds[:0], meta.AnimNodes[:0]
		meta.AccessNodes, meta.AccessGeos, meta.LayerGeos = meta.AccessNodes[:0], meta.AccessGeos[:0], meta.LayerGeos[:0]
		clear(meta.NativeViews)
		meta.NativeViews = meta.NativeViews[:0]
		meta.Viewports, meta.DevItemToNode = meta.Viewports[:0], meta.DevItemToNode[:0]

		for _, seg := range st.byID {
			if seg != nil {
				seg.inOrder = false
				seg.endCursorsValid = false
			}
		}
	} else {
		if !accumulate {
			work.DirtyItemRanges, work.DirtyGlyphRanges = work.DirtyItemRanges[:0], work.DirtyGlyphRanges[:0]
			work.FullPoolDirty, work.Patches = false, work.Patches[:0]
		} else if len(work.Patches) > 0 {
			kept := work.Patches[:0]
			for _, pr := range work.Patches {
				if pr.Slot < prev.itemEnd {
					kept = append(kept, pr)
				}
			}
			work.Patches = kept
		}
		work.SnapGen, meta.SnapGen, meta.Opaque = gen, gen, st.opaque
		meta.FocusedNode, meta.FocusedGen, meta.FocusVisible = st.focusedNode, st.focusedGen, st.focusVisible
		work.LayoutWidth, work.LayoutHeight, work.Scale = st.layoutW, st.layoutH, max(st.scale, 1)
		if hasAccessFocus && meta.AccessFocus != st.accessFocus {
			meta.AccessFocus = st.accessFocus
			accessChanged = true
		}
		prefixPatched := false
		for _, id := range st.order[:prefixLen] {
			if seg := st.byID[id]; seg != nil && seg.touchedInBatch {
				prefixPatched = true
				bDiff, hDiff, dDiff, aDiff := st.patchSegmentInPlace(seg, work, meta)
				bindsChanged = bindsChanged || bDiff
				hitsChanged = hitsChanged || hDiff
				dropsChanged = dropsChanged || dDiff
				accessChanged = accessChanged || aDiff
			}
		}
		if len(st.oldOrderScratch) > prefixLen {
			for _, id := range st.oldOrderScratch[prefixLen:] {
				if seg := st.byID[id]; seg != nil {
					seg.inOrder = false
					seg.endCursorsValid = false
				}
			}
			hitsChanged = hitsChanged || len(meta.Hits) != int(prev.hitEnd)
			dropsChanged = dropsChanged || len(meta.DropTargets) != int(prev.dropEnd)
			accessChanged = accessChanged || len(meta.AccessNodes) != int(prev.accessEnd)
			bindsChanged = bindsChanged || len(meta.ChannelBinds) != int(prev.bindEnd) || len(meta.AnimNodes) != int(prev.animEnd)
		}
		if len(work.Items) > int(prev.itemEnd) {
			clear(work.Items[prev.itemEnd:])
			clear(work.Bounds[prev.itemEnd:])
		}
		work.Params, work.Glyphs, work.Brushes = work.Params[:prev.paramEnd], work.Glyphs[:prev.glyphEnd], work.Brushes[:prev.brushEnd]
		work.Transforms, meta.TransformNodes = work.Transforms[:prev.xfEnd], meta.TransformNodes[:prev.xfEnd]
		work.Clips = work.Clips[:prev.clipEnd]
		work.GradStops, work.CustomBindings = work.GradStops[:prev.stopEnd], work.CustomBindings[:prev.customBindEnd]
		work.Items, work.Bounds = work.Items[:prev.itemEnd], work.Bounds[:prev.itemEnd]
		work.Spans, work.LayerOps, work.Anchors = work.Spans[:prev.spanEnd], work.LayerOps[:prev.layerOpEnd], work.Anchors[:prev.anchorEnd]
		st.syncOSLayers(work, meta)
		work.SceneFlags, curSpan = prev.endSceneFlags, prev.endCurSpan
		if prefixPatched {
			st.syncSceneFlags(work, prefixLen)
			syncAxisRectClipFlag(work)
			prev.endSceneFlags = work.SceneFlags
		}
		if int(curSpan) < len(work.Spans) {
			work.Spans[curSpan].ItemCount = uint32(len(work.Items)) - work.Spans[curSpan].FirstItem
		}
		meta.Hits, meta.DropTargets, meta.ChannelBinds, meta.AnimNodes, meta.AccessNodes = meta.Hits[:prev.hitEnd], meta.DropTargets[:prev.dropEnd], meta.ChannelBinds[:prev.bindEnd], meta.AnimNodes[:prev.animEnd], meta.AccessNodes[:prev.accessEnd]
		if int(prev.accessEnd) <= len(meta.AccessGeos) {
			meta.AccessGeos = meta.AccessGeos[:prev.accessEnd]
		}
		if int(prev.layerGeoEnd) <= len(meta.LayerGeos) {
			meta.LayerGeos = meta.LayerGeos[:prev.layerGeoEnd]
		}
		if int(prev.nativeViewEnd) < len(meta.NativeViews) {
			clear(meta.NativeViews[prev.nativeViewEnd:])
		}
		if int(prev.nativeViewEnd) <= len(meta.NativeViews) {
			meta.NativeViews = meta.NativeViews[:prev.nativeViewEnd]
		}
		meta.Viewports, meta.DevItemToNode = meta.Viewports[:prev.vpEnd], meta.DevItemToNode[:prev.devNodeEnd]
	}

	for _, id := range st.order[prefixLen:] {
		seg := st.byID[id]
		if seg == nil {
			continue
		}
		seg.inOrder = true
		seg.paramStartPool, seg.glyphStartPool, seg.stopStartPool = uint32(len(work.Params)), uint32(len(work.Glyphs)), uint32(len(work.GradStops))
		seg.itemStart, seg.layerOpOff = uint32(len(work.Items)), uint32(len(work.LayerOps))
		seg.hitStart, seg.dropStart, seg.bindStart, seg.animStart = uint32(len(meta.Hits)), uint32(len(meta.DropTargets)), uint32(len(meta.ChannelBinds)), uint32(len(meta.AnimNodes))

		if int(seg.globalBaseXF) >= len(work.Transforms) {
			seg.globalBaseXF = 0
		}
		if seg.globalBaseClip >= int32(len(work.Clips)) {
			seg.globalBaseClip = scene.ClipNone
		}
		effBaseXF := seg.globalBaseXF
		seg.xfOff = uint16(len(work.Transforms))
		applySegTransforms(seg, work, meta, effBaseXF, true, false)
		seg.clipOff = int32(len(work.Clips))
		applySegClips(seg, work, effBaseXF, true)

		pSlack := segPoolSlack(len(seg.Params), seg.needsHeadroom, 2)
		seg.paramCap = uint32(pSlack)
		work.Params = appendZeroPad(append(work.Params, seg.Params...), pSlack-len(seg.Params))

		sSlack := segPoolSlack(len(seg.GradStops), seg.needsHeadroom, 4)
		seg.stopCap = uint32(sSlack)
		work.GradStops = appendZeroPad(append(work.GradStops, seg.GradStops...), sSlack-len(seg.GradStops))

		seg.customBindOff = 0
		if len(seg.CustomBindings) > 0 {
			if len(work.CustomBindings) == 0 {
				work.CustomBindings = append(work.CustomBindings, scene.CustomTexBinding{})
			}
			if len(work.CustomBindings) <= math.MaxUint16 {
				seg.customBindOff = uint16(len(work.CustomBindings))
				avail := math.MaxUint16 - len(work.CustomBindings) + 1
				n := min(len(seg.CustomBindings), avail)
				if n < len(seg.CustomBindings) {
					capwarn.Add(capwarn.CustomBindings, uint64(len(seg.CustomBindings)-n))
				}
				work.CustomBindings = append(work.CustomBindings, seg.CustomBindings[:n]...)
			} else {
				capwarn.Add(capwarn.CustomBindings, uint64(len(seg.CustomBindings)))
			}
		}

		bSlack := segPoolSlack(len(seg.Brushes), seg.needsHeadroom, 2)
		seg.brushCap = uint32(bSlack)
		if len(seg.Brushes) > 0 && len(work.Brushes) == 0 {
			work.Brushes = append(work.Brushes, scene.BrushGPU{})
		}
		seg.brushStartPool = uint32(len(work.Brushes))
		if len(seg.Brushes) > 0 {
			bBase := len(work.Brushes)
			work.Brushes = append(work.Brushes, seg.Brushes...)
			rebaseSegBrushes(work.Brushes[bBase:], seg)
		}
		work.Brushes = appendZeroPad(work.Brushes, bSlack-len(seg.Brushes))

		gSlack := segPoolSlack(len(seg.Glyphs), seg.needsHeadroom, 32)
		seg.glyphCap = uint32(gSlack)
		if len(seg.Glyphs) > 0 {
			gBase := len(work.Glyphs)
			work.Glyphs = append(work.Glyphs, seg.Glyphs...)
			st.remapSegGlyphs(work.Glyphs[gBase:], seg, work)
		}
		work.Glyphs = appendZeroPad(work.Glyphs, gSlack-len(seg.Glyphs))

		iSlack := segPoolSlack(len(seg.Items), seg.needsHeadroom, 2)
		seg.activeSpan = curSpan

		hasMultiSpan := len(seg.Spans) > 0 || len(seg.LayerOps) > 0
		spanOff := uint32(len(work.Spans))
		seg.itemCap = uint32(iSlack)
		if len(seg.Items) > 0 {
			iBase := len(work.Items)
			work.Items = append(work.Items, seg.Items...)
			work.Bounds = append(work.Bounds, seg.Bounds...)
			st.rebaseItemsRange(work.Items[iBase:iBase+len(seg.Items)], work.Bounds[iBase:iBase+len(seg.Items)], seg, effBaseXF, seg.globalBaseClip, curSpan, spanOff, hasMultiSpan)
		}
		work.Items = appendZeroPad(work.Items, iSlack-len(seg.Items))
		work.Bounds = appendZeroPad(work.Bounds, iSlack-len(seg.Items))
		if seg.HasImages {
			work.SceneFlags |= scene.SceneFlagHasImages
		}
		if seg.HasCustom {
			work.SceneFlags |= scene.SceneFlagHasCustom
		}

		if hasMultiSpan {
			opOff := int32(len(work.LayerOps))
			work.Spans = append(work.Spans, seg.Spans...)
			for i := int(spanOff); i < len(work.Spans); i++ {
				sp := &work.Spans[i]
				sp.FirstItem = seg.itemStart + (sp.FirstItem - seg.ItemStart)
				if sp.LayerOpIdx >= 0 {
					sp.LayerOpIdx = opOff + (sp.LayerOpIdx - seg.LayerOpStart)
				}
			}
			if int(spanOff) < len(work.Spans) && int(curSpan) < int(spanOff) && work.Spans[spanOff].FirstItem >= work.Spans[curSpan].FirstItem {
				work.Spans[curSpan].ItemCount = work.Spans[spanOff].FirstItem - work.Spans[curSpan].FirstItem
			}
			work.LayerOps = append(work.LayerOps, seg.LayerOps...)
			for i := int(opOff); i < len(work.LayerOps); i++ {
				op := &work.LayerOps[i]
				op.SpanIdx = spanOff + (op.SpanIdx - uint32(seg.SpanStart))
			}
			if len(work.Spans) > 0 {
				curSpan = uint32(len(work.Spans) - 1)
				if uint32(len(work.Items)) >= work.Spans[curSpan].FirstItem {
					work.Spans[curSpan].ItemCount = uint32(len(work.Items)) - work.Spans[curSpan].FirstItem
				}
			}
		} else if int(curSpan) < len(work.Spans) {
			work.Spans[curSpan].ItemCount = uint32(len(work.Items)) - work.Spans[curSpan].FirstItem
		}

		if seg.DevOn && len(seg.DevItemToNode) == len(seg.Items) {
			for len(meta.DevItemToNode) < int(seg.itemStart) {
				meta.DevItemToNode = append(meta.DevItemToNode, 0)
			}
			meta.DevItemToNode = append(meta.DevItemToNode, seg.DevItemToNode...)
			for i := len(seg.Items); i < iSlack; i++ {
				meta.DevItemToNode = append(meta.DevItemToNode, 0)
			}
		}

		if len(seg.Anchors) > 0 {
			aBase := len(work.Anchors)
			work.Anchors = append(work.Anchors, seg.Anchors...)
			for i := aBase; i < len(work.Anchors); i++ {
				work.Anchors[i].XFIdx = remapSegXF(work.Anchors[i].XFIdx, seg, effBaseXF)
				work.Anchors[i].ClipIdx = remapSegClip(work.Anchors[i].ClipIdx, seg, seg.globalBaseClip)
			}
		}

		seg.hitCount = uint32(len(seg.Hits))
		if len(seg.Hits) > 0 {
			hBase := len(meta.Hits)
			meta.Hits = append(meta.Hits, seg.Hits...)
			for i := hBase; i < len(meta.Hits); i++ {
				rebaseSegHit(&meta.Hits[i], seg, effBaseXF)
			}
		}

		seg.dropCount = uint32(len(seg.DropTargets))
		if len(seg.DropTargets) > 0 {
			meta.DropTargets = append(meta.DropTargets, seg.DropTargets...)
		}

		seg.bindCount = uint32(len(seg.ChannelBinds))
		if len(seg.ChannelBinds) > 0 {
			bBase := len(meta.ChannelBinds)
			meta.ChannelBinds = append(meta.ChannelBinds, seg.ChannelBinds...)
			for i := bBase; i < len(meta.ChannelBinds); i++ {
				rebaseSegBind(&meta.ChannelBinds[i], seg)
			}
		}

		seg.animCount = uint32(len(seg.AnimNodes))
		if len(seg.AnimNodes) > 0 {
			aBase := len(meta.AnimNodes)
			meta.AnimNodes = append(meta.AnimNodes, seg.AnimNodes...)
			for i := aBase; i < len(meta.AnimNodes); i++ {
				rebaseSegAnimNode(&meta.AnimNodes[i], seg)
			}
		}

		seg.accessStart = uint32(len(meta.AccessNodes))
		seg.accessCount = uint32(len(seg.AccessNodes))
		meta.AccessNodes = append(meta.AccessNodes, seg.AccessNodes...)
		if len(seg.AccessGeos) == len(seg.AccessNodes) && len(seg.AccessNodes) > 0 {
			gBase := len(meta.AccessGeos)
			meta.AccessGeos = append(meta.AccessGeos, seg.AccessGeos...)
			for i := gBase; i < len(meta.AccessGeos); i++ {
				meta.AccessGeos[i].XFIdx = remapSegXF(meta.AccessGeos[i].XFIdx, seg, effBaseXF)
			}
		} else if len(seg.AccessNodes) > 0 {
			for _, an := range seg.AccessNodes {
				meta.AccessGeos = append(meta.AccessGeos, AccessGeo{NodeID: an.ID, XFIdx: effBaseXF, Local: an.Bounds})
			}
		}
		if len(seg.LayerGeos) > 0 {
			lgBase := len(meta.LayerGeos)
			meta.LayerGeos = append(meta.LayerGeos, seg.LayerGeos...)
			for i := lgBase; i < len(meta.LayerGeos); i++ {
				meta.LayerGeos[i].OpIdx = seg.layerOpOff + uint32(int32(meta.LayerGeos[i].OpIdx)-seg.LayerOpStart)
				meta.LayerGeos[i].XFIdx = remapSegXF(meta.LayerGeos[i].XFIdx, seg, effBaseXF)
				meta.LayerGeos[i].ClipIdx = remapSegClip(meta.LayerGeos[i].ClipIdx, seg, seg.globalBaseClip)
			}
		}
		seg.nativeViewStart = uint32(len(meta.NativeViews))
		seg.nativeViewCount = uint32(len(seg.NativeViews))
		if len(seg.NativeViews) > 0 {
			nvBase := len(meta.NativeViews)
			meta.NativeViews = append(meta.NativeViews, seg.NativeViews...)
			for i := nvBase; i < len(meta.NativeViews); i++ {
				nv := &meta.NativeViews[i]
				nv.XFIdx = remapSegXF(nv.XFIdx, seg, effBaseXF)
				nv.ClipIdx = remapSegClip(nv.ClipIdx, seg, seg.globalBaseClip)
				for k := 0; k < int(nv.LayerOpCount); k++ {
					nv.LayerOpIdx[k] = int32(seg.layerOpOff) + (nv.LayerOpIdx[k] - seg.LayerOpStart)
				}
				nv.HitEndIdx = int(seg.hitStart) + nv.HitEndIdx
			}
		}
		seg.vpStart = uint32(len(meta.Viewports))
		seg.vpCount = uint32(len(seg.Viewports))
		meta.Viewports = append(meta.Viewports, seg.Viewports...)

		seg.endSceneFlags, seg.endCurSpan, seg.endCursorsValid = work.SceneFlags, curSpan, true
		seg.xfEnd, seg.clipEnd = uint32(len(work.Transforms)), uint32(len(work.Clips))
		seg.paramEnd, seg.glyphEnd, seg.brushEnd = uint32(len(work.Params)), uint32(len(work.Glyphs)), uint32(len(work.Brushes))
		seg.stopEnd, seg.customBindEnd, seg.itemEnd = uint32(len(work.GradStops)), uint32(len(work.CustomBindings)), uint32(len(work.Items))
		seg.spanEnd, seg.layerOpEnd, seg.anchorEnd = uint32(len(work.Spans)), uint32(len(work.LayerOps)), uint32(len(work.Anchors))
		seg.hitEnd, seg.dropEnd, seg.bindEnd, seg.animEnd = uint32(len(meta.Hits)), uint32(len(meta.DropTargets)), uint32(len(meta.ChannelBinds)), uint32(len(meta.AnimNodes))
		seg.accessEnd, seg.layerGeoEnd, seg.nativeViewEnd, seg.vpEnd, seg.devNodeEnd = uint32(len(meta.AccessNodes)), uint32(len(meta.LayerGeos)), uint32(len(meta.NativeViews)), uint32(len(meta.Viewports)), uint32(len(meta.DevItemToNode))
		if explicitLocalDmg && (!seg.wasInOrderBefore || seg.tailMoved || seg.sharedMoved) {
			st.recordRangeDamage(work, seg.itemStart, seg.itemEnd, false)
		}
	}

	if len(work.Spans) > 0 && len(work.LayerOps) == 0 {
		work.Spans[0].ItemCount = uint32(len(work.Items))
	}
	if prefixLen > 0 && prev != nil {
		if prevBrushLen > int(prev.brushEnd) || prevStopLen > int(prev.stopEnd) ||
			len(work.Brushes) > int(prev.brushEnd) || len(work.GradStops) > int(prev.stopEnd) {
			st.brushVersion++
		}
		if len(work.Items) < prevItemLen || len(work.Glyphs) < prevGlyphLen || len(work.Params) < prevParamLen || len(work.CustomBindings) < prevCustomBindLen {
			work.FullPoolDirty = true
		}
		if n := len(work.Items) - int(prev.itemEnd); n > 0 {
			work.DirtyItemRanges = append(work.DirtyItemRanges, scene.PoolRange{Start: prev.itemEnd, Count: uint32(n)})
		}
		if n := len(work.Glyphs) - int(prev.glyphEnd); n > 0 {
			work.DirtyGlyphRanges = append(work.DirtyGlyphRanges, scene.PoolRange{Start: prev.glyphEnd, Count: uint32(n)})
		}
		if n := len(work.Params) - int(prev.paramEnd); n > 0 {
			work.MarkPoolDirty(scene.DirtyTrackParams, prev.paramEnd, uint32(n))
		}
		if n := len(work.Transforms) - int(prev.xfEnd); n > 0 {
			work.MarkPoolDirty(scene.DirtyTrackTransforms, prev.xfEnd, uint32(n))
		}
		if n := len(work.Clips) - int(prev.clipEnd); n > 0 {
			work.MarkPoolDirty(scene.DirtyTrackClips, prev.clipEnd, uint32(n))
		}
		hitsChanged = hitsChanged || len(meta.Hits) > int(prev.hitEnd)
		dropsChanged = dropsChanged || len(meta.DropTargets) > int(prev.dropEnd)
		accessChanged = accessChanged || len(meta.AccessNodes) > int(prev.accessEnd)
		bindsChanged = bindsChanged || len(meta.ChannelBinds) > int(prev.bindEnd) || len(meta.AnimNodes) > int(prev.animEnd)
	} else {
		hitsChanged, dropsChanged, accessChanged, bindsChanged = len(meta.Hits) > 0, len(meta.DropTargets) > 0, len(meta.AccessNodes) > 0, len(meta.ChannelBinds) > 0 || len(meta.AnimNodes) > 0
		if len(work.Transforms) > 0 {
			work.MarkPoolDirty(scene.DirtyTrackTransforms, 0, uint32(len(work.Transforms)))
		}
		if len(work.Clips) > 0 {
			work.MarkPoolDirty(scene.DirtyTrackClips, 0, uint32(len(work.Clips)))
		}
		if len(work.Params) > 0 {
			work.MarkPoolDirty(scene.DirtyTrackParams, 0, uint32(len(work.Params)))
		}
	}

	st.version++
	work.StoreVersion, work.CurveVersion, work.CurveCompactEpoch, work.MetricVersion, work.BrushVersion = st.version, st.curveVersion, st.curveCompactEpoch, st.metricVersion, st.brushVersion
	syncCachedLayers(meta, work)

	if hitIdx != nil && (prefixLen == 0 || hitsChanged) {
		hitIdx.Load(meta.Hits)
	}
	if access != nil && (prefixLen == 0 || accessChanged) {
		st.rebuildAccess(meta, access)
	}
	return bindsChanged, hitsChanged, dropsChanged, accessChanged
}
