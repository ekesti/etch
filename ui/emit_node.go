package ui

import (
	"cmp"
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
)

func (v *Root) animParentAndRelRect(id NodeID, rect geom.RectF) (uint64, geom.RectF) {
	p := v.hdr(id).Parent
	for p != 0 && int(p) < v.nodeLen() {
		ph := v.hdr(p)
		if !ph.isAlive() {
			break
		}
		if v.vis(p).HasAnim || v.sty(p).HasScroll || ph.Flags&nodeFlagPortal != 0 || ph.Kind == nodeScope || p == v.rootNode {
			pb := v.box(p)
			return uint64(p), geom.RectF{
				X: rect.X - float64(pb.AbsX),
				Y: rect.Y - float64(pb.AbsY),
				W: rect.W,
				H: rect.H,
			}
		}
		p = ph.Parent
	}
	return 0, rect
}

func rectIntersectClip(a, b geom.RectF) geom.RectF {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return geom.RectF{X: x0, Y: y0}
	}
	return geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (v *Root) emitChildrenZ(id NodeID, ws *emitWalkState, effZ int32, hasClip bool, clip geom.RectF) bool {
	first := v.hdr(id).FirstChild
	if first == 0 {
		return false
	}
	childSkipped := false
	if _, hasZ := v.zOrderParents[id]; hasZ {
		var kids []NodeID
		for ch := first; ch != 0; ch = v.hdr(ch).NextSibling {
			if v.hdr(ch).Flags&nodeFlagPortal == 0 {
				kids = append(kids, ch)
			}
		}
		slices.SortStableFunc(kids, func(a, b NodeID) int { return cmp.Compare(v.hdr(a).ZOrder, v.hdr(b).ZOrder) })
		for _, ch := range kids {
			if v.hdr(ch).Flags&nodeFlagDeferredLayout != 0 {
				childSkipped = true
			} else if v.emitSubtreeZ(ch, ws, effZ, hasClip, clip) {
				childSkipped = true
			}
		}
		return childSkipped
	}
	for ch := first; ch != 0; {
		hdr := v.hdr(ch)
		nxt := hdr.NextSibling
		if hdr.Flags&nodeFlagPortal == 0 {
			if hdr.Flags&nodeFlagDeferredLayout != 0 {
				childSkipped = true
			} else if v.emitSubtreeZ(ch, ws, effZ, hasClip, clip) {
				childSkipped = true
			}
		}
		ch = nxt
	}
	return childSkipped
}

func (v *Root) emitSubtreeZ(id NodeID, ws *emitWalkState, minZ int32, hasClip bool, clip geom.RectF) (skipped bool) {
	if id == 0 || int(id) >= v.nodeLen() {
		return false
	}
	hdr := v.hdr(id)
	if !hdr.isAlive() || hdr.Flags&(nodeFlagHidden|nodeFlagCollapsed) != 0 {
		if hdr.isAlive() {
			v.invalidateNodeRetainedSeg(id, ws)
		}
		return false
	}
	if hdr.Flags&nodeFlagDeferredLayout != 0 {
		return true
	}
	effZ := hdr.ZOrder
	if effZ == 0 {
		effZ = minZ
	} else if minZ > 0 && effZ < minZ {
		effZ = minZ
	}
	prevExiting := ws.inExiting
	exiting := prevExiting || hdr.Flags&nodeFlagExiting != 0
	prevPassThrough := ws.inPassThrough
	passThrough := prevPassThrough || hdr.Flags&nodeFlagPassThroughSubtree != 0
	noHit := exiting || passThrough
	box, st, vis := v.box(id), v.sty(id), v.vis(id)
	rect := geom.RectF{X: float64(box.AbsX), Y: float64(box.AbsY), W: float64(box.Rect[2]), H: float64(box.Rect[3])}

	ws.inPassThrough = passThrough
	handledLeaf, skLeaf := v.tryEmitRetainedLeaf(id, ws, hdr, box, st, vis, effZ, exiting, hasClip, clip)
	ws.inPassThrough = prevPassThrough
	if handledLeaf {
		return skLeaf
	}
	hdr.Flags |= nodeFlagEmitted
	hdr.Dirty &^= nodeDirtySubtreeEmit | nodeDirtyEmitSelf

	// 1. Optional Sticky L1 Transform Clamp + Transform (static 2D/3D, animated Float channels, Anim, or Interactive).
	in := v.nodeInteractIf(id)
	var animSpec animNodeSpec
	hasAnim := false
	if !exiting && vis.HasAnim {
		animSpec, hasAnim = v.anims[id]
		if animSpec.key == 0 || animSpec.flags == 0 {
			hasAnim = false
		}
	}
	interactiveHasXF := !noHit && in != nil && in.hasInteractive &&
		(in.interactive.Hover.hasTransform() || in.interactive.Press.hasTransform() || in.interactive.Focus.hasTransform())
	pushedStickyXF := false
	if hdr.SparseMask&sparseSticky != 0 {
		if stickyOpts, okSticky := v.stickies[id]; okSticky {
			scrollID, hasX, offX, minDX, maxDX, hasY, offY, minDY, maxDY := v.resolveStickyClamp(id, stickyOpts)
			if scrollID != 0 && (hasX || hasY) {
				if sNode := v.scrolls[scrollID]; sNode != nil {
					sChX, sChY := ensureScrollChannels(v, scrollID, sNode)
					if (hasX && sChX.Valid()) || (hasY && sChY.Valid()) {
						pushedStickyXF = true
						parXFIdx := v.enc.CurrentTransform()
						sOX, sOY := v.scrollOffsetForLayout(scrollID)
						var initDX, initDY, fX, fY float32
						if hasX {
							initDX = min(max(sOX+offX, minDX), maxDX)
							fX = 1
						}
						if hasY {
							initDY = min(max(sOY+offY, minDY), maxDY)
							fY = 1
						}
						stickyT2 := scene.Transform2D{1, 0, 0, 1, initDX, initDY}
						sxfIdx := v.enc.PushLocalTransform2D(stickyT2, false)
						v.enc.PushDynamicScope(true, false)
						ws.dynamicXFDepth++
						v.enc.BindChannel(rt.ChannelBind{
							TargetKind:    rt.TargetTransform2D,
							HasSticky:     true,
							Channel:       sChX,
							ChannelY:      sChY,
							TargetSlot:    uint32(sxfIdx),
							ParentXF:      parXFIdx,
							BaseTransform: scene.Transform2D{1, 0, 0, 1, 0, 0},
							FromScalar:    [4]float32{offX, minDX, maxDX, fX},
							ToScalar:      [4]float32{offY, minDY, maxDY, fY},
							Bounds:        rect,
							NodeID:        uint64(id),
						})
					}
				}
			}
		}
	}
	pushedXF := false
	pushedXF2 := false
	pushedDynamicXF := false
	pushedDynamicScale := false
	boundVectorScale := false
	boundRot := false
	var xfIdx, animXFSlot, animParXF uint16
	var tr *transformNodeState
	if vis.HasTransform {
		tr = v.transforms[id]
	}
	var opCh rt.ChannelID
	opVal, hasOpCh := float32(1), false
	if tr != nil && tr.chOpacity.handle != 0 {
		if ch, val, ok := v.resolveFloatChannel(tr.chOpacity, &v.ctx); ok {
			opCh, opVal, hasOpCh = ch, val, true
		}
	}
	const animTransformFlags = rt.AnimFlagPos | rt.AnimFlagTX | rt.AnimFlagTY | rt.AnimFlagSX | rt.AnimFlagSY | rt.AnimFlagRot
	animNeedsXF := hasAnim && animSpec.flags&animTransformFlags != 0
	hasXF := tr != nil && (tr.hasMat4 || tr.tx != 0 || tr.ty != 0 || tr.hasScale || tr.hasRot || tr.chX.handle != 0 || tr.chY.handle != 0 || tr.chSX.handle != 0 || tr.chSY.handle != 0 || tr.chRot.handle != 0)
	childHasClip, childClip := hasClip, clip
	if hasXF || animNeedsXF || interactiveHasXF || pushedStickyXF {
		childHasClip = false
	} else if hasClip && !vis.HasExport && !st.HasScroll && hdr.Flags&(nodeFlagFloat|nodeFlagPortal|nodeFlagAnchor) == 0 && !v.hasStickyInSubtree(id) &&
		(!ws.accessOn || (ws.curScrollID != 0 && !v.isAccessEmitNode(id, hdr))) &&
		(hdr.ClipMode != ClipNone || !v.hasCullExemptDescendant(id)) && box.Rect[2] > 0 && box.Rect[3] > 0 {
		cullRect := geom.RectF{
			X: rect.X,
			Y: rect.Y,
			W: float64(max(box.Rect[2], box.ContentW)),
			H: float64(max(box.Rect[3], box.ContentH)),
		}
		if vis.HasShadow || vis.HasBorder {
			cullRect = v.expandVisualDamageBounds(id, vis, cullRect)
		}
		const aaPad = 2.0
		if cullRect.X+cullRect.W+aaPad <= clip.X || cullRect.X-aaPad >= clip.X+clip.W || cullRect.Y+cullRect.H+aaPad <= clip.Y || cullRect.Y-aaPad >= clip.Y+clip.H {
			return true
		}
	}
	dmgRect := rect
	if hasXF || animNeedsXF || interactiveHasXF {
		pushedXF = true
		dmgRect = v.expandVisualDamageBounds(id, vis, rect)
		parXFIdx := v.enc.CurrentTransform()
		if tr != nil && tr.hasMat4 {
			m4 := tr.mat4
			if tr.hasOrigin {
				ox, oy := box.AbsX+box.Rect[2]*tr.ox, box.AbsY+box.Rect[3]*tr.oy
				m4 = conjugateMat4Origin(m4, ox, oy)
			}
			xfIdx = v.enc.PushLocalTransformMat4(m4, false)
			ws.dynamicScaleDepth++
			pushedDynamicScale = true
			has2DOps := animNeedsXF || interactiveHasXF || tr.tx != 0 || tr.ty != 0 || tr.hasScale || tr.hasRot ||
				tr.chX.handle != 0 || tr.chY.handle != 0 || tr.chSX.handle != 0 || tr.chSY.handle != 0 || tr.chRot.handle != 0
			if has2DOps {
				if ws.dynamicXFDepth > 0 && parXFIdx != 0 {
					v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetTransform3D, TargetSlot: uint32(xfIdx), ParentXF: parXFIdx, Bounds: dmgRect, NodeID: uint64(id)})
				}
				parXFIdx = xfIdx
				pushedXF2 = true
				t2, baseT2 := buildLocalTransform2D(tr, box)
				xf2 := v.enc.PushLocalTransform2D(t2, false)
				animXFSlot, animParXF = xf2, parXFIdx
				boundCh, _, _ := v.bindTransformChannels(id, xf2, parXFIdx, baseT2, box, dmgRect, tr)
				if interactiveHasXF {
					v.bindInteractiveTransforms(id, hdr.Gen, xf2, box, tr, dmgRect, in.interactive)
				}
				if !boundCh && parXFIdx != 0 && ws.dynamicXFDepth > 0 {
					v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetTransform2D, TargetSlot: uint32(xf2), ParentXF: parXFIdx, BaseTransform: t2, Bounds: dmgRect})
				}
				if boundCh || animNeedsXF || interactiveHasXF {
					pushedDynamicXF = true
					ws.dynamicXFDepth++
					v.enc.PushDynamicScope(true, false)
				}
			} else if ws.dynamicXFDepth > 0 && parXFIdx != 0 {
				v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetTransform3D, TargetSlot: uint32(xfIdx), ParentXF: parXFIdx, Bounds: dmgRect, NodeID: uint64(id)})
			}
		} else {
			t2, baseT2 := buildLocalTransform2D(tr, box)
			xfIdx = v.enc.PushLocalTransform2D(t2, false)
			animXFSlot, animParXF = xfIdx, parXFIdx
			boundCh := false
			if tr != nil {
				boundCh, boundVectorScale, boundRot = v.bindTransformChannels(id, xfIdx, parXFIdx, baseT2, box, dmgRect, tr)
			}
			if interactiveHasXF {
				v.bindInteractiveTransforms(id, hdr.Gen, xfIdx, box, tr, dmgRect, in.interactive)
			}
			if !boundCh && parXFIdx != 0 && ws.dynamicXFDepth > 0 {
				v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetTransform2D, TargetSlot: uint32(xfIdx), ParentXF: parXFIdx, BaseTransform: t2, Bounds: dmgRect})
			}
			if boundCh || animNeedsXF || interactiveHasXF {
				pushedDynamicXF = true
				ws.dynamicXFDepth++
				v.enc.PushDynamicScope(true, false)
			}
		}
	} else if hasAnim {
		dmgRect = v.expandVisualDamageBounds(id, vis, rect)
		animParXF = v.enc.CurrentTransform()
	}

	// 2. Optional Layer Isolation / Blend / Mask / Effect / Filters / Backdrop / Export.
	var fBlur, bdExtraBlur, bdProgStart float32
	var bdProgDir [2]float32
	var fCF, bdCF [4]float32
	var fHasCF, bdHasCF bool
	if hdr.SparseMask&sparseFilter != 0 {
		if flt, ok := v.filters[id]; ok {
			if len(flt.filters) > 0 {
				fBlur, _, _, fCF, fHasCF = resolveFilterChain(flt.filters)
			}
			if len(flt.backdrop) > 0 {
				bdExtraBlur, bdProgDir, bdProgStart, bdCF, bdHasCF = resolveFilterChain(flt.backdrop)
			}
		}
	}
	effBlur := fBlur
	effCF, hasEffCF := composeColorFilters(vis.ColorFilter, fCF, vis.HasColorFilter, fHasCF)
	mat, hasMat, matBlur, matCF, matHasCF, matTint, matHasTint := v.resolveMaterialEffects(id, hdr)
	effBackdropBlur := combineBlur(bdExtraBlur, matBlur)
	if matHasCF {
		bdCF, bdHasCF = composeColorFilters(bdCF, matCF, bdHasCF, true)
	}
	backdropActive := (effBackdropBlur > 0 || bdHasCF) && rect.W > 0 && rect.H > 0
	interactiveOpacity := !noHit && in != nil && in.hasInteractive &&
		(in.interactive.Hover.mask&styleOpacity != 0 || in.interactive.Press.mask&styleOpacity != 0 || in.interactive.Focus.mask&styleOpacity != 0)
	animOpacity := hasAnim && animSpec.flags&rt.AnimFlagOpacity != 0 && !hasOpCh && vis.HasOpacity
	leafSolidBorder := false
	hasBorderColorMix := false
	borderIsBrush := false
	if vis.HasBorder {
		if b, ok := v.borders[id]; ok && b != nil && b.active() {
			borderIsBrush = b.Brush.Active()
			if !borderIsBrush {
				hasBorderColorMix = b.Color.exprHandle() != 0
				if hasOpCh && !hasBorderColorMix && (b.Position == BorderInside || b.Position == BorderOverlay) {
					sides := borderSidesOrUniform(*b)
					leafSolidBorder = sides[0] == sides[1] && sides[1] == sides[2] && sides[2] == sides[3]
				}
			}
		}
	}
	hasBgColorMix := false
	if cb, ok := v.colorBinds[id]; ok && cb.bg.exprHandle() != 0 {
		hasBgColorMix = true
	}
	hasInterBg := !noHit && in != nil && in.hasInteractive &&
		(in.interactive.Hover.mask&styleBg != 0 || in.interactive.Press.mask&styleBg != 0 || in.interactive.Focus.mask&styleBg != 0)
	interactiveBorder := primaryInteractiveBorder(in, noHit)
	hasBorderOpTr := tr != nil && (tr.hasBorderOp || tr.chBorderOp.ch.Valid() || tr.chBorderOp.handle != 0)
	leafOp := hasOpCh && !hasBgColorMix && !hasInterBg && interactiveBorder == nil && !hasBorderColorMix && !hasBorderOpTr && !vis.Isolate && vis.CacheMode == CacheNone && vis.Blend == BlendNormal && hdr.FirstChild == 0 && (!vis.HasBorder || leafSolidBorder) && !vis.HasShadow && !vis.HasBrush && !hasMat &&
		hdr.Kind != nodeText && hdr.SparseMask&sparseNativeView == 0 && v.draws[id] == nil && v.images[id] == nil && v.svgs[id] == nil &&
		(vis.HasBg || leafSolidBorder) && effBlur <= 0 && !hasEffCF && !vis.HasExport && !backdropActive && !interactiveOpacity && !animOpacity
	pushedExport := vis.HasExport
	pushedEffectLayer := vis.Isolate || vis.CacheMode != CacheNone || (!leafOp && ((vis.HasOpacity && vis.Opacity < 0.999) || hasOpCh || interactiveOpacity || animOpacity)) || effBlur > 0 || hasEffCF
	anyOuterLayer := pushedExport || pushedEffectLayer
	var animLayerOpSlot uint32
	animHasLayerOp := false
	initOpacity := float32(1)
	if vis.HasOpacity {
		initOpacity = vis.Opacity
	}
	if hasOpCh {
		initOpacity = clamp01(opVal)
	}

	var nvResolved input.EmbeddedView
	var nvBox geom.RectF
	var nvRadii [4]float32
	hasLiveNV := false
	if hdr.SparseMask&sparseNativeView != 0 {
		nvStaticZero := vis.HasOpacity && vis.Opacity <= 0.001 && !hasOpCh && !interactiveOpacity && !animOpacity
		if !nvStaticZero {
			if _, ev := v.nativeViewForNode(id); ev != nil {
				nvBox, nvRadii = v.nativeViewContentBoxAndRadii(id, rect, vis)
				if nvBox.W > 0 && nvBox.H > 0 {
					nvResolved = ev
					hasLiveNV = true
				}
			}
		}
	}
	if hasLiveNV && pushedEffectLayer {
		// Punch through the parent compositing target before opening this node's
		// own isolated opacity/effect layer so the under-surface native view shows
		// through while this node's chrome/children fade at the layer's opacity.
		v.prepareCanvas().PunchHole(nvBox, nvRadii)
	}

	if backdropActive {
		backdropBounds := rect
		curXF := v.enc.CurrentTransform()
		if curXF != 0 {
			if xf, okXF := v.enc.TransformAt(curXF); okXF {
				if pr, okP := scene.ProjectRectH(xf, rect); okP {
					backdropBounds = pr
				}
			}
		}
		v.enc.PushLayer(scene.LayerOp{
			Kind:          scene.LayerOpBackdrop,
			BlurRadius:    effBackdropBlur,
			EffectPad:     uint16(math.Ceil(float64(effBackdropBlur * 2))),
			ProgDir:       bdProgDir,
			ProgStartFrac: bdProgStart,
			Bounds:        backdropBounds,
		})
		if opIdx := v.enc.LastLayerOpIdx(); opIdx >= 0 && curXF != 0 {
			v.enc.AddLayerGeo(uint32(opIdx), curXF, rect)
		}
		if anyOuterLayer {
			v.enc.PopLayer()
		}
	}
	projectLayerBounds := func() (geom.RectF, uint16) {
		lb := rect
		curXF := v.enc.CurrentTransform()
		if curXF != 0 && rect.W > 0 && rect.H > 0 {
			if xf, okXF := v.enc.TransformAt(curXF); okXF {
				if pr, okP := scene.ProjectRectH(xf, rect); okP {
					lb = pr
				}
			}
		}
		return lb, curXF
	}
	if pushedExport {
		layerBounds, _ := projectLayerBounds()
		v.enc.PushLayer(scene.LayerOp{
			Kind: scene.LayerOpExport, ExportOnly: vis.ExportOnly, ExportID: vis.ExportID, Opacity: 1, Bounds: layerBounds,
		})
	}
	pushedInterOpLayer := false
	cachesBitmap := false
	if pushedEffectLayer {
		layerLocalRect := rect
		if vis.CacheMode != CacheNone {
			layerLocalRect = v.expandVisualDamageBounds(id, vis, rect)
		}
		layerBounds, curXF := projectLayerBounds()
		if vis.CacheMode != CacheNone && layerLocalRect != rect {
			layerBounds = layerLocalRect
			if curXF != 0 && layerLocalRect.W > 0 && layerLocalRect.H > 0 {
				if xf, okXF := v.enc.TransformAt(curXF); okXF {
					if pr, okP := scene.ProjectRectH(xf, layerLocalRect); okP {
						layerBounds = pr
					}
				}
			}
		}
		var cacheKey uint64
		var cacheFlags uint8
		if vis.CacheMode != CacheNone && !backdropActive {
			cacheKey = (uint64(hdr.Gen) << 32) | uint64(id)
			if vis.CacheMode == CacheScaled {
				cacheFlags |= scene.LayerCacheScaled
			}
		}
		cachesBitmap = cacheKey != 0 && layerLocalRect.W > 0 && layerLocalRect.H > 0 && !boundRot && (tr == nil || !tr.hasRot || tr.rot == 0)
		op := scene.LayerOp{
			Kind: scene.LayerOpPush, Blend: scene.BlendMode(vis.Blend), CacheFlags: cacheFlags,
			EffectPad: uint16(math.Ceil(float64(effBlur * 2))), Opacity: initOpacity, BlurRadius: effBlur, ColorFilter: effCF, Bounds: layerBounds,
			CacheKey: cacheKey,
		}
		v.enc.PushLayer(op)
		if opIdx := v.enc.LastLayerOpIdx(); opIdx >= 0 {
			animLayerOpSlot, animHasLayerOp = uint32(opIdx), true
			if curXF != 0 && layerLocalRect.W > 0 && layerLocalRect.H > 0 {
				v.enc.AddLayerGeo(uint32(opIdx), curXF, layerLocalRect)
			}
			if hasOpCh && !leafOp {
				v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetLayerOpacity, Channel: opCh, TargetSlot: uint32(opIdx), Bounds: layerBounds, NodeID: uint64(id)})
				if interactiveOpacity {
					v.enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, Bounds: layerBounds})
					if interOpIdx := v.enc.LastLayerOpIdx(); interOpIdx >= 0 {
						pushedInterOpLayer = true
						if curXF != 0 && rect.W > 0 && rect.H > 0 {
							v.enc.AddLayerGeo(uint32(interOpIdx), curXF, rect)
						}
						v.bindInteractiveOpacity(id, hdr.Gen, uint32(interOpIdx), 1, layerBounds, in.interactive)
					} else {
						v.enc.PopLayer()
					}
				}
			} else if interactiveOpacity {
				v.bindInteractiveOpacity(id, hdr.Gen, uint32(opIdx), initOpacity, layerBounds, in.interactive)
			}
		}
	}
	// Cached axis-aligned bitmap layers rasterize once into a persistent offscreen
	// texture and GPU-scale it, so do not force unsmoothed vector glyph outlines
	// for this node's own bound scale (rotation bypasses cache and still uses vector).
	if !pushedDynamicScale && (boundRot || (boundVectorScale && !cachesBitmap)) {
		pushedDynamicScale = true
		ws.dynamicScaleDepth++
	}
	if backdropActive {
		extra0, rFl := rt.PackRadii4(vis.Radii)
		fl := rFl | v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, false)
		rx, ry, rw, rh := float32(rect.X), float32(rect.Y), float32(rect.W), float32(rect.H)
		if bdHasCF {
			bdBounds, curXF := projectLayerBounds()
			v.enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, ColorFilter: bdCF, Bounds: bdBounds})
			if opIdx := v.enc.LastLayerOpIdx(); opIdx >= 0 && curXF != 0 {
				v.enc.AddLayerGeo(uint32(opIdx), curXF, rect)
			}
		}
		v.enc.EmitItem(scene.KindBackdrop, 0, 0, scene.PackXFFlags(v.enc.CurrentTransform(), fl),
			[4]float32{rx, ry, rw, rh}, [4]float32{}, [4]float32{effBackdropBlur, bdProgDir[0], bdProgDir[1], bdProgStart}, extra0,
			[4]float32{rx, ry, rx + rw, ry + rh}, scene.BucketUnified)
		if bdHasCF {
			v.enc.PopLayer()
		}
		if !anyOuterLayer {
			v.enc.PopLayer()
		}
	}

	itemStartNode := v.enc.ItemCount()
	// 3. Node own outer chrome (outer drop shadows, Material, Fill, Brush, Border, Hover).
	v.emitBoxShadows(id, hdr, vis, rect, false)
	var glassCompLayerID uint32
	if hasMat {
		if mat.Kind == MaterialKindShader {
			v.emitMaterialShader(id, hdr, vis, rect, mat, ws.devOn)
		} else {
			if mat.Kind == MaterialKindNativeGlass && v.surf != nil && v.surf.Env().ShowsMaterial && rect.W > 0 && rect.H > 0 {
				if compIdx, emitted := v.emitMaterialGlassLayer(id, vis, rect, mat, effZ, initOpacity, childHasClip, childClip); emitted {
					glassCompLayerID = uint32(id)
					parXF := v.enc.CurrentTransform()
					if hasOpCh {
						v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetCompositorOpacity, Channel: opCh, TargetSlot: compIdx, ParentXF: parXF, NodeID: uint64(id), NodeGen: hdr.Gen, Bounds: rect})
						if interactiveOpacity {
							v.bindInteractiveCompositorOpacity(id, hdr.Gen, compIdx, parXF, 1, rect, in.interactive)
						}
					} else if interactiveOpacity {
						v.bindInteractiveCompositorOpacity(id, hdr.Gen, compIdx, parXF, initOpacity, rect, in.interactive)
					}
				}
			}
			hasDynMatTint := mat.Tint.exprHandle() != 0
			if ((matHasTint && matTint[3] > 0) || hasDynMatTint) && rect.W > 0 && rect.H > 0 {
				mtItem := v.enc.FillRectBorderFlags(rect, vis.Radii, matTint, 0, [4]float32{}, 0, scene.KindRect, v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, false), scene.BucketUnified)
				if mtItem.Gen != 0 {
					if hasDynMatTint {
						if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(mat.Tint, &v.ctx); okCh {
							v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: mtItem.Slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: rect})
						}
					}
					if ws.devOn {
						v.enc.TagDevItem(mtItem.Slot, uint64(id))
					}
				}
			}
		}
	}
	bgItem, borderItem := v.emitBoxSurface(id, hdr, vis, rect, leafOp, opVal, interactiveBorder, ws.devOn)
	borderEndSlot := uint32(v.enc.ItemCount())
	if bgItem.Gen != 0 && !vis.HasBrush && (vis.HasBg || vis.HasBorder) {
		col := vis.BgRGBA
		if !vis.HasBg {
			col = [4]float32{}
		}
		if leafOp {
			if vis.HasBg {
				v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: opCh, ItemSlot: bgItem.Slot, ToColor: col, Bounds: rect})
			}
			if leafSolidBorder && borderItem.Gen != 0 {
				if b, ok := v.borders[id]; ok && b.active() {
					v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetBorderColor, Channel: opCh, ItemSlot: borderItem.Slot, ToColor: b.Color.Premul(), Bounds: rect})
				}
			}
		} else if cb, ok := v.colorBinds[id]; ok && cb.bg.exprHandle() != 0 {
			if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(cb.bg, &v.ctx); okCh {
				v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: bgItem.Slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: rect})
			}
		}
	}

	if in != nil && !in.hasInteractive {
		in.lastInteractiveGen = 0
	}
	if !noHit && in != nil && in.hasInteractive {
		if hasInterBg && !vis.HasBrush && rect.W > 0 && rect.H > 0 {
			if bgItem.Gen == 0 {
				bgItem = v.enc.FillRectBorderFlags(rect, vis.Radii, [4]float32{}, 0, [4]float32{}, 0, scene.KindRect, v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, false), scene.BucketUnified)
				if ws.devOn && bgItem.Gen != 0 {
					v.enc.TagDevItem(bgItem.Slot, uint64(id))
				}
			}
			if bgItem.Gen != 0 {
				baseBg := [4]float32{}
				if vis.HasBg {
					baseBg = vis.BgRGBA
				}
				v.bindInteractiveBg(id, hdr.Gen, bgItem.Slot, baseBg, rect, in.interactive)
			}
		}
		if interactiveBorder != nil && borderItem.Gen != 0 && !borderIsBrush {
			baseBorderCol := [4]float32{}
			if vis.HasBorder {
				if b, ok := v.borders[id]; ok && b.active() {
					baseBorderCol = b.Color.Premul()
				}
			}
			v.bindInteractiveBorder(id, hdr.Gen, borderItem.Slot, borderEndSlot, baseBorderCol, rect, in.interactive)
		}
	}
	bindBorderDynChannels := func(bItem rt.ItemHandle, endSlot uint32) {
		if exiting || bItem.Gen == 0 {
			return
		}
		if endSlot <= bItem.Slot {
			endSlot = bItem.Slot + 1
		}
		if bgItem.Gen != 0 && bItem.Slot == bgItem.Slot {
			endSlot = bItem.Slot + 1
		}
		hasBorderOp := tr != nil && (tr.hasBorderOp || tr.chBorderOp.ch.Valid() || tr.chBorderOp.handle != 0)
		if tr != nil {
			if tr.chRadius.handle != 0 {
				if rCh, _, okR := v.resolveFloatChannel(tr.chRadius, &v.ctx); okR {
					dmg := v.expandVisualDamageBounds(id, vis, rect)
					for slot := bItem.Slot; slot < endSlot; slot++ {
						if bgItem.Gen != 0 && slot == bgItem.Slot {
							continue
						}
						v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetItemRadius, Channel: rCh, ItemSlot: slot, NodeID: uint64(id), NodeGen: hdr.Gen, Bounds: dmg})
					}
				}
			}
			if tr.chBorderW.handle != 0 {
				if bwCh, _, okBW := v.resolveFloatChannel(tr.chBorderW, &v.ctx); okBW {
					dmg := v.expandVisualDamageBounds(id, vis, rect)
					for slot := bItem.Slot; slot < endSlot; slot++ {
						si := v.enc.ItemAt(slot)
						if si == nil || scene.ItemKind(si.Kind) != scene.KindRect || si.Param[0] == 0 {
							continue
						}
						v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetBorderWidth, Channel: bwCh, ItemSlot: slot, NodeID: uint64(id), NodeGen: hdr.Gen, Bounds: dmg})
					}
				}
			}
			if hasBorderOp && vis.HasBorder && !borderIsBrush {
				if bopCh, _, okBO := v.resolveLiveChannel(tr.chBorderOp, &v.ctx); okBO {
					if b, ok := v.borders[id]; ok && b.active() {
						dmg := v.expandVisualDamageBounds(id, vis, rect)
						toCol := b.Color.Premul()
						for slot := bItem.Slot; slot < endSlot; slot++ {
							tk := v.borderSlotColorTarget(slot)
							v.enc.BindChannel(rt.ChannelBind{TargetKind: tk, Channel: bopCh, ItemSlot: slot, NodeID: uint64(id), NodeGen: hdr.Gen, ToColor: toCol, Bounds: dmg})
						}
					}
				}
			}
		}
		if !leafOp && !hasBorderOp && hasBorderColorMix && !borderIsBrush {
			if b, ok := v.borders[id]; ok && b.active() && !b.Brush.Active() && b.Color.exprHandle() != 0 {
				if bCh, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(b.Color, &v.ctx); okCh {
					dmg := v.expandVisualDamageBounds(id, vis, rect)
					for slot := bItem.Slot; slot < endSlot; slot++ {
						tk := v.borderSlotColorTarget(slot)
						v.enc.BindChannel(rt.ChannelBind{TargetKind: tk, Channel: bCh, ItemSlot: slot, NodeID: uint64(id), NodeGen: hdr.Gen, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: dmg})
					}
				}
			}
		}
	}
	if !exiting && tr != nil && tr.chRadius.handle != 0 && bgItem.Gen != 0 {
		if rCh, _, okR := v.resolveFloatChannel(tr.chRadius, &v.ctx); okR {
			dmg := v.expandVisualDamageBounds(id, vis, rect)
			v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetItemRadius, Channel: rCh, ItemSlot: bgItem.Slot, NodeID: uint64(id), NodeGen: hdr.Gen, Bounds: dmg})
		}
	}
	bindBorderDynChannels(borderItem, borderEndSlot)
	animSize := hasAnim && animSpec.flags&rt.AnimFlagSize != 0
	animRadius := hasAnim && animSpec.flags&rt.AnimFlagRadius != 0
	var chW, chH rt.ChannelID
	var okW, okH bool
	if !exiting && tr != nil && (tr.chW.handle != 0 || tr.chH.handle != 0) {
		chW, _, okW = v.resolveFloatChannel(tr.chW, &v.ctx)
		chH, _, okH = v.resolveFloatChannel(tr.chH, &v.ctx)
	}
	bindSizeSlot := func(slot uint32) {
		si := v.enc.ItemAt(slot)
		if si == nil {
			return
		}
		cb := rt.ChannelBind{
			TargetKind: rt.TargetRectSize, NodeID: uint64(id), NodeGen: hdr.Gen, ItemSlot: slot,
			Channel: chW, ChannelY: chH,
			FromScalar: [4]float32{si.Geom[2] - float32(rect.W), si.Geom[3] - float32(rect.H)},
			Bounds:     v.expandVisualDamageBounds(id, vis, rect),
		}
		v.enc.BindChannel(cb)
	}
	bindSizeRange := func(bItem rt.ItemHandle, endSlot uint32) {
		if bItem.Gen == 0 {
			return
		}
		if endSlot <= bItem.Slot {
			endSlot = bItem.Slot + 1
		}
		for slot := bItem.Slot; slot < endSlot; slot++ {
			if bgItem.Gen != 0 && slot == bgItem.Slot {
				continue
			}
			bindSizeSlot(slot)
		}
	}
	if !exiting && (okW || okH) {
		if bgItem.Gen != 0 {
			bindSizeSlot(bgItem.Slot)
		}
		bindSizeRange(borderItem, borderEndSlot)
	}

	// Register spatial Hit / Scroll regions BEFORE pushing this node's own border-inset
	// clip or scroll content transform so border pixels and HitSlop work cleanly.
	hitFlags := hit.NodeFlags(hdr.HitFlags)
	if in != nil && in.hasInput && in.input.OnScroll != nil {
		hitFlags |= hit.FlagScrollHandler
	}
	if hdr.Flags&nodeFlagPortal != 0 && hitFlags&hit.FlagOpaque != 0 && hitFlags&hit.FlagPassThrough == 0 {
		hitFlags |= hit.FlagPortalBarrier
	}
	wantsHit := hitFlags&^hit.FlagPassThrough != 0 || in != nil
	if effZ != 0 {
		hitFlags |= hit.FlagExplicitZ
	}
	var customHit func(localX, localY float32) bool
	if in != nil && in.hasInput {
		customHit = in.input.CustomHit
	}
	var scrollChX, scrollChY rt.ChannelID
	var scrollNode *scrollNodeState
	if st.HasScroll {
		if scrollNode = v.scrolls[id]; scrollNode != nil {
			scrollChX, scrollChY = ensureScrollChannels(v, id, scrollNode)
			if !noHit {
				v.enc.AddHit(hit.Region{
					NodeID: uint64(id), Gen: hdr.Gen, Bounds: rect, Radii: vis.Radii, HitSlop: box.HitSlop,
					Cursor: hdr.Cursor, Flags: hitFlags | hit.FlagScrollable, ZOrder: effZ,
					ScrollChX: uint32(scrollChX), ScrollChY: uint32(scrollChY), HasHandler: in != nil,
					CustomHit: customHit,
				})
			}
		}
	} else if !noHit && wantsHit {
		hasHandler := hdr.HitFlags&uint16(hit.FlagFocusable) != 0 || (in != nil && (in.hasInput || in.onClick != nil || in.onPointerDown != nil || in.onHover != nil || in.onKeyDown != nil || in.onFocus != nil || in.onBlur != nil))
		v.enc.AddHit(hit.Region{
			NodeID: uint64(id), Gen: hdr.Gen, Bounds: rect, Radii: vis.Radii, HitSlop: box.HitSlop,
			Cursor: hdr.Cursor, Flags: hitFlags, ZOrder: effZ, HasHandler: hasHandler,
			CustomHit: customHit,
		})
	}

	// 4. Optional Clip (explicit ClipMode or Scroll container viewport clip), inset shadows, Custom Draw, SVG/Image, Text.
	pushedClip := false
	pushedDynamicClip := false
	animHasClip := false
	var animClipSlot int32
	var animClipBaseW, animClipBaseH, animClipRadInset float32
	if hdr.ClipMode != ClipNone || st.HasScroll {
		pushedClip = true
		var clipFlags uint32
		radii := vis.Radii
		cx, cy, cw, ch := box.AbsX, box.AbsY, box.Rect[2], box.Rect[3]
		var bt, br, bb, bl float32
		if vis.HasBorder {
			if b, ok := v.borders[id]; ok && b.active() {
				if inward := borderInwardFactor(b.Position); inward > 0 {
					if b.Sides != ([4]float32{}) {
						bt, br, bb, bl = max(b.Sides[0], 0)*inward, max(b.Sides[1], 0)*inward, max(b.Sides[2], 0)*inward, max(b.Sides[3], 0)*inward
					} else if b.Width > 0 {
						wIn := b.Width * inward
						bt, br, bb, bl = wIn, wIn, wIn, wIn
					}
					cx, cy, cw, ch = cx+bl, cy+bt, max(cw-bl-br, 0), max(ch-bt-bb, 0)
				}
			}
		}
		var clipRadCh rt.ChannelID
		hasClipRadCh := false
		if hdr.ClipMode == ClipRect || (hdr.ClipMode == ClipNone && st.HasScroll) {
			radii = [4]float32{}
		} else {
			if !exiting && tr != nil && tr.chRadius.handle != 0 {
				clipRadCh, _, hasClipRadCh = v.resolveFloatChannel(tr.chRadius, &v.ctx)
			}
			if bl > 0 || bt > 0 || br > 0 || bb > 0 {
				radii = [4]float32{max(radii[0]-max(bl, bt), 0), max(radii[1]-max(br, bt), 0), max(radii[2]-max(br, bb), 0), max(radii[3]-max(bl, bb), 0)}
			}
			if radii != ([4]float32{}) || hasClipRadCh || animRadius {
				effCS := v.resolveCornerStyle(hdr.CornerStyle)
				if effCS == CornerContinuous {
					clipFlags |= uint32(scene.ClipFlagSquircle)
				} else if effCS == CornerBevel {
					clipFlags |= uint32(scene.ClipFlagBevel)
				}
			}
			if radii[0] == radii[1] && radii[1] == radii[2] && radii[2] == radii[3] {
				clipFlags |= uint32(scene.ClipFlagUniform)
			}
		}
		if animSize || animRadius || hasClipRadCh || okW || okH {
			pushedDynamicClip = true
			v.enc.PushDynamicScope(false, true)
		}
		clipIdx := v.enc.PushClipRect([4]float32{cx, cy, cw, ch}, radii, clipFlags)
		inset := max(max(bl, bt), max(br, bb))
		if hasAnim && clipIdx >= 0 {
			animHasClip, animClipSlot, animClipBaseW, animClipBaseH, animClipRadInset = true, clipIdx, cw, ch, inset
		}
		if hasClipRadCh && clipIdx >= 0 {
			v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetClipRadius, Channel: clipRadCh, TargetSlot: uint32(clipIdx), ParentXF: v.enc.CurrentTransform(), FromScalar: [4]float32{inset}, Bounds: rect})
		}
		if (okW || okH) && clipIdx >= 0 {
			v.enc.BindChannel(rt.ChannelBind{
				TargetKind: rt.TargetClipSize, Channel: chW, ChannelY: chH,
				TargetSlot: uint32(clipIdx), ParentXF: v.enc.CurrentTransform(),
				FromScalar: [4]float32{cw - float32(rect.W), ch - float32(rect.H)},
				Bounds:     rect,
			})
		}
	}

	v.emitBoxShadows(id, hdr, vis, rect, true)

	textItemStart, textItemEnd := uint32(0), uint32(0)
	if hdr.Kind == nodeText {
		if ws.devOn {
			v.enc.TagDevItemRange(itemStartNode, uint64(id))
			itemStartNode = v.enc.ItemCount()
		}
		var hasDefaultFgSlots, txtSkipped bool
		textItemStart, textItemEnd, hasDefaultFgSlots, txtSkipped = v.emitTextNode(id, ws, box, st, vis, in, noHit, childHasClip, childClip)
		if ws.devOn && v.enc.ItemCount() < itemStartNode {
			itemStartNode = 0
		}
		if txtSkipped {
			skipped = true
		}
		if hasDefaultFgSlots {
			slots := v.textDefaultFgSlots
			if len(slots) > 0 {
				if cb, ok := v.colorBinds[id]; ok && cb.fg.exprHandle() != 0 {
					if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(cb.fg, &v.ctx); okCh {
						for _, slot := range slots {
							v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: rect})
						}
					}
				}
				if !noHit && in != nil && in.hasInteractive {
					hasInterFg := in.interactive.Hover.mask&styleFg != 0 || in.interactive.Press.mask&styleFg != 0 || in.interactive.Focus.mask&styleFg != 0
					if hasInterFg {
						baseFg := resolveFgRGBA(vis)
						v.bindInteractiveFgSlots(id, hdr.Gen, slots, baseFg, rect, in.interactive)
					}
				}
				// Narrow AnimFlagFg range to default-colored slots only when contiguous,
				// preventing AnimFlagFg from overwriting explicit RichText span colors.
				first, last := slots[0], slots[len(slots)-1]
				if int(last-first+1) == len(slots) {
					textItemStart, textItemEnd = first, last+1
				} else {
					textItemStart, textItemEnd = 0, 0
				}
			} else {
				textItemStart, textItemEnd = 0, 0
			}
		} else if textItemEnd > textItemStart {
			if cb, ok := v.colorBinds[id]; ok && cb.fg.exprHandle() != 0 {
				if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(cb.fg, &v.ctx); okCh {
					for slot := textItemStart; slot < textItemEnd; slot++ {
						v.enc.BindChannel(rt.ChannelBind{TargetKind: rt.TargetParamColor, Channel: ch, ItemSlot: slot, FromColor: fromC, ToColor: toC, MixOklab: mixOklab, Bounds: rect})
					}
				}
			}
			if !noHit && in != nil && in.hasInteractive {
				hasInterFg := in.interactive.Hover.mask&styleFg != 0 || in.interactive.Press.mask&styleFg != 0 || in.interactive.Focus.mask&styleFg != 0
				if hasInterFg {
					baseFg := resolveFgRGBA(vis)
					v.bindInteractiveFg(id, hdr.Gen, textItemStart, textItemEnd, baseFg, rect, in.interactive)
				}
			}
		}
	}
	ds := v.draws[id]
	if ds != nil && ds.fn != nil {
		ds.fn(v.prepareCanvas(), rect)
	}
	if im := v.images[id]; im != nil {
		v.emitImageNode(id, rect, im)
	}
	var svgParamStart scene.ParamID
	var svgParamCount uint16
	if sv := v.svgs[id]; sv != nil {
		hasTint := !sv.opts.Tint.IsZero()
		var dynCh rt.ChannelID
		var dynFrom, dynTo [4]float32
		hasDynExpr := false
		dynMixOklab := false
		boundExplicitColor := false
		if hasTint {
			if sv.opts.Tint.exprHandle() != 0 {
				if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(sv.opts.Tint, &v.ctx); okCh {
					dynCh, dynFrom, dynTo, dynMixOklab, hasDynExpr, boundExplicitColor = ch, fromC, toC, mixOklab, true, true
				}
			}
		} else if !sv.opts.CurrentColor.IsZero() {
			if sv.opts.CurrentColor.exprHandle() != 0 {
				if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(sv.opts.CurrentColor, &v.ctx); okCh {
					dynCh, dynFrom, dynTo, dynMixOklab, hasDynExpr, boundExplicitColor = ch, fromC, toC, mixOklab, true, true
				}
			}
		} else if cb, ok := v.colorBinds[id]; ok && cb.fg.exprHandle() != 0 {
			if ch, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(cb.fg, &v.ctx); okCh {
				dynCh, dynFrom, dynTo, dynMixOklab, hasDynExpr = ch, fromC, toC, mixOklab, true
			}
		}
		hasInterFg := !boundExplicitColor && !noHit && in != nil && in.hasInteractive &&
			(in.interactive.Hover.mask&styleFg != 0 || in.interactive.Press.mask&styleFg != 0 || in.interactive.Focus.mask&styleFg != 0)
		hasAnimFg := hasAnim && animSpec.flags&rt.AnimFlagFg != 0 && !hasDynExpr

		svgParamStart, svgParamCount = v.emitSVGNode(rect, sv, vis, hasDynExpr || hasInterFg || hasAnimFg)
		if svgParamCount > 0 {
			parXF := v.enc.CurrentTransform()
			if hasDynExpr {
				v.bindParamColorRange(dynCh, svgParamStart, svgParamCount, dynFrom, dynTo, dynMixOklab, parXF, rect)
			}
			if hasInterFg {
				baseFg := resolveSVGBaseColor(sv, vis)
				v.bindInteractiveParamFg(id, hdr.Gen, svgParamStart, svgParamCount, baseFg, parXF, rect, in.interactive)
			}
			if !hasAnimFg {
				svgParamStart, svgParamCount = 0, 0
			}
		}
	}
	if ws.devOn {
		v.enc.TagDevItemRange(itemStartNode, uint64(id))
	}
	if hasLiveNV {
		v.prepareCanvas().PunchHole(nvBox, nvRadii)
		v.enc.AddNativeView(rt.NativeViewDesc{
			NodeID:        uint64(id),
			NodeGen:       hdr.Gen,
			View:          nvResolved,
			ContentBox:    nvBox,
			InnerRadii:    nvRadii,
			StaticOpacity: 1,
			ZOrder:        effZ,
			Inert:         noHit || hitFlags&hit.FlagPassThrough != 0,
		})
	}

	// 5. Scroll content transform, DropTarget, HoverChannel, Anchor, Viewport & Lazy Accessibility.
	prevScrollID, prevScrollBaseClip := ws.curScrollID, ws.curScrollBaseClip
	var scrollOX, scrollOY, scrollOverscan float32
	pushedScrollXF := false
	if st.HasScroll && scrollNode != nil {
		sn := scrollNode
		if scrollChX.Valid() || scrollChY.Valid() {
			pushedScrollXF = true
			parXFIdx := v.enc.CurrentTransform()
			baseScroll := scene.Transform2D{1, 0, 0, 1, 0, 0}
			sxf := v.enc.PushLocalTransform2D(baseScroll, true)
			v.enc.PushDynamicScope(true, false)
			var axX, axY float32
			if scrollChX.Valid() {
				axX = -1
			}
			if scrollChY.Valid() {
				axY = -1
			}
			v.enc.BindChannel(rt.ChannelBind{
				TargetKind:    rt.TargetTransform2D,
				Channel:       scrollChX,
				ChannelY:      scrollChY,
				TargetSlot:    uint32(sxf),
				ParentXF:      parXFIdx,
				BaseTransform: baseScroll,
				AxisX:         axX,
				AxisY:         axY,
				Bounds:        rect,
			})
			ws.dynamicXFDepth++
		}
		scrollOX, scrollOY = v.scrollOffsetForLayout(id)
		// When scroll is driven by an L1 transform channel, L1 ChannelBank already records
		// exact scroll-container damage when the channel mutates; only mark explicit damage
		// here when no L1 scroll transform was bound.
		if !pushedScrollXF && !ws.txn.FullDamage && v.hasEmittedOnce && (scrollOX != sn.lastEmitScrollX || scrollOY != sn.lastEmitScrollY) {
			ws.txn.DamageRects = append(ws.txn.DamageRects, rect)
		}
		sn.lastEmitScrollX, sn.lastEmitScrollY = scrollOX, scrollOY
		scrollBase := rect
		if childHasClip && rect.W > 0 && rect.H > 0 {
			scrollBase = rectIntersectClip(childClip, rect)
		}
		ws.curScrollID = id
		ws.curScrollBaseClip = scrollBase
		if childHasClip && rect.W > 0 && rect.H > 0 {
			axes := sn.opts.Axes
			if axes == ScrollNone {
				axes = ScrollVertical
			}
			var ovX, ovY float64
			if axes&ScrollHorizontal != 0 {
				ovX = max(rect.W*2, 1024)
			}
			if axes&ScrollVertical != 0 {
				ovY = max(rect.H*2, 1024)
			}
			scrollOverscan = float32(max(ovX, ovY))
			if len(sn.forWindows) > 0 {
				for _, win := range sn.forWindows {
					if win != nil && win.effOverscan > 0 {
						if win.horizontal && float64(win.effOverscan) > ovX {
							ovX = float64(win.effOverscan)
						} else if !win.horizontal && float64(win.effOverscan) > ovY {
							ovY = float64(win.effOverscan)
						}
					}
				}
			}
			childClip = geom.RectF{X: scrollBase.X + float64(scrollOX) - ovX, Y: scrollBase.Y + float64(scrollOY) - ovY, W: scrollBase.W + 2*ovX, H: scrollBase.H + 2*ovY}
		}
	} else if hdr.ClipMode != ClipNone && childHasClip && rect.W > 0 && rect.H > 0 {
		childClip = rectIntersectClip(childClip, rect)
	}
	if !noHit && hdr.SparseMask&sparseDropTarget != 0 && !v.isNodeDisabled(id) {
		if dt, ok := v.dropTargets[id]; ok {
			v.enc.AddDropTarget(uint64(id), hdr.Gen, dt.AcceptFormats)
		}
	}

	if hdr.Flags&nodeFlagAnchor != 0 {
		v.enc.AddAnchor(uint64(id), rect, effZ, true)
	}
	if ws.accessOn && v.isAccessEmitNode(id, hdr) {
		var curXFMat scene.TransformGPU
		hasXFMat := false
		bounds := rect
		if curXF := v.enc.CurrentTransform(); curXF != 0 {
			if xf, okXF := v.enc.TransformAt(curXF); okXF {
				curXFMat, hasXFMat = xf, true
				if pr, okP := scene.ProjectRectH(xf, rect); okP {
					bounds = pr
				}
			}
		}
		if an, ok := v.buildAccessNode(id, bounds); ok {
			if v.accessEmittedGen == nil {
				v.accessEmittedGen = make(map[NodeID]uint32, 32)
			}
			v.accessEmittedGen[id] = hdr.Gen
			hdr.Flags |= nodeFlagHasAux
			v.enc.AddAccessNodeAt(an, rect)
			v.emitVirtualAccessChildren(id, rect, bounds, curXFMat, hasXFMat)
		}
	}

	// 6. Emit children (preserving ZOrder / negZ ordering cleanly).
	ws.inExiting = exiting
	ws.inPassThrough = passThrough
	if hasAnim {
		ws.animSegDepth++
	}
	childSkipped := v.emitChildrenZ(id, ws, effZ, childHasClip, childClip)
	if hasAnim {
		ws.animSegDepth--
	}
	ws.inExiting = prevExiting
	ws.inPassThrough = prevPassThrough
	ws.curScrollID, ws.curScrollBaseClip = prevScrollID, prevScrollBaseClip
	if st.HasScroll {
		hasForWin := scrollNode != nil && len(scrollNode.forWindows) > 0
		if scrollNode != nil {
			scrollNode.hasClipSkipped = childSkipped
		}
		if (childSkipped || hasForWin) && (scrollChX.Valid() || scrollChY.Valid()) {
			ov := scrollOverscan
			trig := scrollPrefetchTrigger(ov)
			if hasForWin {
				winOv := float32(0)
				winTrig := float32(0)
				for _, win := range scrollNode.forWindows {
					if win == nil {
						continue
					}
					wOv, wTrig := win.effOverscan, win.triggerPx
					if wOv <= 0 {
						vpM := v.scrollViewportContentSize(id, win.horizontal)
						if vpM <= 0 {
							vpM, _ = axisSplit(win.horizontal, box.Rect[2], box.Rect[3])
						}
						wOv, wTrig, _ = forWindowPrefetchPolicy(win.overscan, vpM)
					}
					if winOv == 0 || wOv < winOv {
						winOv, winTrig = wOv, wTrig
					}
				}
				if winOv > 0 {
					ov, trig = winOv, winTrig
				}
			}
			if ov > 0 {
				v.enc.AddViewport(rt.ViewportWindow{
					ViewportID: scrollViewportID(id), ScrollChannelX: scrollChX, ScrollChannelY: scrollChY,
					ViewportW: box.Rect[2], ViewportH: box.Rect[3], OverscanPx: ov,
					TriggerThresholdPx: trig,
					OriginX:            scrollOX, OriginY: scrollOY, ContentW: box.ContentW, ContentH: box.ContentH,
				})
			}
		}
	} else if childSkipped {
		skipped = true
	}

	if pushedScrollXF {
		ws.dynamicXFDepth--
		v.enc.PopDynamicScope(true, false)
		v.enc.PopTransform()
	}
	if ds != nil && ds.overFn != nil {
		overStart := v.enc.ItemCount()
		ds.overFn(v.prepareCanvas(), rect)
		if ws.devOn {
			v.enc.TagDevItemRange(overStart, uint64(id))
		}
	}
	if pushedClip {
		if pushedDynamicClip {
			v.enc.PopDynamicScope(false, true)
		}
		v.enc.PopClip()
	}
	var ovBorder rt.ItemHandle
	if ovBorder = v.emitBoxOverlayBorder(id, hdr, vis, rect, interactiveBorder, ws.devOn); ovBorder.Gen != 0 {
		ovBorderEnd := uint32(v.enc.ItemCount())
		if !noHit && in != nil && in.hasInteractive && interactiveBorder != nil && !borderIsBrush {
			baseBorderCol := [4]float32{}
			if vis.HasBorder {
				if b, ok := v.borders[id]; ok && b.active() {
					baseBorderCol = b.Color.Premul()
				}
			}
			v.bindInteractiveBorder(id, hdr.Gen, ovBorder.Slot, ovBorderEnd, baseBorderCol, rect, in.interactive)
		}
		bindBorderDynChannels(ovBorder, ovBorderEnd)
		if !exiting && (okW || okH) {
			bindSizeRange(ovBorder, ovBorderEnd)
		}
	}
	if hasAnim {
		finalBorder := borderItem
		if finalBorder.Gen == 0 {
			finalBorder = ovBorder
		}
		v.emitAnimNode(
			id, animSpec, vis, box, tr, rect, dmgRect,
			animXFSlot, animParXF, initOpacity, animHasLayerOp, animLayerOpSlot, glassCompLayerID,
			bgItem, finalBorder, textItemStart, textItemEnd, svgParamStart, svgParamCount,
			animHasClip, animClipSlot, animClipBaseW, animClipBaseH, animClipRadInset,
		)
	}
	if pushedInterOpLayer {
		v.enc.PopLayer()
	}
	if pushedEffectLayer {
		v.enc.PopLayer()
	}
	if pushedExport {
		v.enc.PopLayer()
	}
	if pushedXF {
		if pushedDynamicXF {
			ws.dynamicXFDepth--
			v.enc.PopDynamicScope(true, false)
		}
		if pushedDynamicScale && ws.dynamicScaleDepth > 0 {
			ws.dynamicScaleDepth--
		}
		if pushedXF2 {
			v.enc.PopTransform()
		}
		v.enc.PopTransform()
	}
	if pushedStickyXF {
		ws.dynamicXFDepth--
		v.enc.PopDynamicScope(true, false)
		v.enc.PopTransform()
	}
	return skipped
}

func mulMat4(a, b [16]float32) [16]float32 {
	var out [16]float32
	for col := range 4 {
		for row := range 4 {
			out[col*4+row] = a[0*4+row]*b[col*4+0] +
				a[1*4+row]*b[col*4+1] +
				a[2*4+row]*b[col*4+2] +
				a[3*4+row]*b[col*4+3]
		}
	}
	return out
}

func conjugateMat4Origin(m [16]float32, ox, oy float32) [16]float32 {
	tPos := [16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, ox, oy, 0, 1}
	tNeg := [16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, -ox, -oy, 0, 1}
	return mulMat4(tPos, mulMat4(m, tNeg))
}

func transformOriginXY(tr *transformNodeState, box *layoutBox) (float32, float32) {
	if tr != nil && tr.hasOrigin {
		return box.AbsX + box.Rect[2]*tr.ox, box.AbsY + box.Rect[3]*tr.oy
	}
	return box.AbsX + box.Rect[2]*0.5, box.AbsY + box.Rect[3]*0.5
}

func buildLocalTransform2D(tr *transformNodeState, box *layoutBox) (t2, baseT2 scene.Transform2D) {
	t2, baseT2 = scene.Transform2D{1, 0, 0, 1, 0, 0}, scene.Transform2D{1, 0, 0, 1, 0, 0}
	if tr == nil {
		return t2, baseT2
	}
	sx, sy := tr.sx, tr.sy
	if !tr.hasScale {
		sx, sy = 1, 1
	}
	c, s := float32(1), float32(0)
	if tr.hasRot && tr.rot != 0 {
		c, s = float32(math.Cos(float64(tr.rot))), float32(math.Sin(float64(tr.rot)))
	}
	t2 = scene.Transform2D{c * sx, s * sx, -s * sy, c * sy, tr.tx, tr.ty}
	baseT2 = t2
	if tr.chX.handle != 0 {
		baseT2[4] = 0
	}
	if tr.chY.handle != 0 {
		baseT2[5] = 0
	}
	if tr.hasScale || tr.hasRot {
		ox, oy := transformOriginXY(tr, box)
		t2[4] += ox - (t2[0]*ox + t2[2]*oy)
		t2[5] += oy - (t2[1]*ox + t2[3]*oy)
	}
	return t2, baseT2
}

func (v *Root) emitAnimNode(
	id NodeID, spec animNodeSpec, vis *visualFacet, box *layoutBox, tr *transformNodeState,
	rect, dmgRect geom.RectF, xfSlot, parXF uint16,
	initOpacity float32, hasLayerOp bool, layerOpSlot, compLayerID uint32,
	bgItem, borderItem rt.ItemHandle, textStart, textEnd uint32, fgParamStart scene.ParamID, fgParamCount uint16,
	hasClip bool, clipSlot int32, clipBaseW, clipBaseH, clipRadInset float32,
) {
	flags := spec.flags
	if cb, ok := v.colorBinds[id]; ok {
		if cb.bg.exprHandle() != 0 {
			flags &^= rt.AnimFlagBg
		}
	}
	if sv := v.svgs[id]; sv != nil {
		if sv.opts.Tint.exprHandle() != 0 || (sv.opts.Tint.IsZero() && sv.opts.CurrentColor.exprHandle() != 0) {
			flags &^= rt.AnimFlagFg
		} else if sv.opts.Tint.IsZero() && sv.opts.CurrentColor.IsZero() {
			if cb, ok := v.colorBinds[id]; ok && cb.fg.exprHandle() != 0 {
				flags &^= rt.AnimFlagFg
			}
		}
	} else if cb, ok := v.colorBinds[id]; ok && cb.fg.exprHandle() != 0 {
		flags &^= rt.AnimFlagFg
	}
	if vis.HasBorder {
		if b, ok := v.borders[id]; ok && b.active() && !b.Brush.Active() && b.Color.exprHandle() != 0 {
			flags &^= rt.AnimFlagBorder
		}
	}
	if tr != nil {
		if tr.chOpacity.handle != 0 {
			flags &^= rt.AnimFlagOpacity
		}
		if tr.chRadius.handle != 0 {
			flags &^= rt.AnimFlagRadius
		}
		if tr.hasBorderOp || tr.chBorderOp.ch.Valid() || tr.chBorderOp.handle != 0 {
			flags &^= rt.AnimFlagBorder
		}
		if tr.chX.handle != 0 {
			flags &^= rt.AnimFlagTX
		}
		if tr.chY.handle != 0 {
			flags &^= rt.AnimFlagTY
		}
		if tr.chSX.handle != 0 {
			flags &^= rt.AnimFlagSX
		}
		if tr.chSY.handle != 0 {
			flags &^= rt.AnimFlagSY
		}
		if tr.chRot.handle != 0 {
			flags &^= rt.AnimFlagRot
		}
		if tr.chW.handle != 0 || tr.chH.handle != 0 {
			flags &^= rt.AnimFlagSize
		}
	}
	if flags == 0 {
		return
	}
	parentKey, relRect := v.animParentAndRelRect(id, rect)
	var bgCol, fgCol, borderCol [4]float32
	if vis.HasBg {
		bgCol = vis.BgRGBA
	}
	if v.hdr(id).Kind == nodeText {
		fgCol = resolveFgRGBA(vis)
	} else if sv := v.svgs[id]; sv != nil {
		fgCol = resolveSVGBaseColor(sv, vis)
	}
	if vis.HasBorder {
		if b, ok := v.borders[id]; ok && b.active() {
			borderCol = b.Color.Premul()
			if a, okOp := v.resolveLiveBorderOpacity(id); okOp {
				borderCol = [4]float32{borderCol[0] * a, borderCol[1] * a, borderCol[2] * a, borderCol[3] * a}
			}
		}
	}
	tx, ty, sx, sy, rot := float32(0), float32(0), float32(1), float32(1), float32(0)
	if tr != nil {
		tx, ty = tr.tx, tr.ty
		if tr.hasScale {
			sx, sy = tr.sx, tr.sy
		}
		if tr.hasRot {
			rot = tr.rot
		}
	}
	ox, oy := transformOriginXY(tr, box)
	an := rt.AnimNode{
		Key:             spec.key,
		ParentKey:       parentKey,
		Flags:           flags,
		UseTransition:   spec.useTransition,
		Spring:          spec.spring,
		Transition:      spec.transition,
		Rect:            dmgRect,
		RelRect:         relRect,
		Bg:              bgCol,
		Fg:              fgCol,
		Border:          borderCol,
		Opacity:         initOpacity,
		Radius:          vis.Radii[0],
		TX:              tx,
		TY:              ty,
		SX:              sx,
		SY:              sy,
		Rot:             rot,
		TransformSlot:   xfSlot,
		ParentXF:        parXF,
		HasOrigin:       xfSlot != 0,
		OriginX:         ox,
		OriginY:         oy,
		HasLayerOp:      hasLayerOp,
		LayerOpSlot:     layerOpSlot,
		CompLayerID:     compLayerID,
		HasClip:         hasClip,
		ClipSlot:        clipSlot,
		ClipBaseW:       clipBaseW,
		ClipBaseH:       clipBaseH,
		ClipRadiusInset: clipRadInset,
	}
	if bgItem.Gen != 0 {
		an.HasBgItem = true
		an.BgItemSlot = bgItem.Slot
		if si := v.enc.ItemAt(bgItem.Slot); si != nil {
			an.BgBaseW, an.BgBaseH = si.Geom[2], si.Geom[3]
		}
	}
	if flags&rt.AnimFlagFg != 0 {
		if fgParamCount > 0 {
			an.FgParamStart = uint32(fgParamStart)
			an.FgParamCount = uint32(fgParamCount)
		} else if textEnd > textStart {
			an.FgItemStart = textStart
			an.FgItemCount = textEnd - textStart
		}
	}
	if borderItem.Gen != 0 {
		an.HasBorderItem = true
		an.BorderItemSlot = borderItem.Slot
		if si := v.enc.ItemAt(borderItem.Slot); si != nil {
			an.BorderBaseW, an.BorderBaseH = si.Geom[2], si.Geom[3]
		}
	}
	v.enc.AddAnimNode(an)
}

func primaryInteractiveBorder(in *interactNodeState, noHit bool) *Border {
	if noHit || in == nil || !in.hasInteractive {
		return nil
	}
	if in.interactive.Focus.mask&styleBorder != 0 {
		return &in.interactive.Focus.border
	}
	if in.interactive.Press.mask&styleBorder != 0 {
		return &in.interactive.Press.border
	}
	if in.interactive.Hover.mask&styleBorder != 0 {
		return &in.interactive.Hover.border
	}
	return nil
}

func packHoverSpring(sp SpringSpec) (stiff, damp, mass, sEps, vEps float32) {
	if sp.Instant || sp.Stiffness <= 0 {
		return 0, 0, 0, 0, 0
	}
	stiff, damp, mass = float32(sp.Stiffness), float32(sp.Damping), float32(sp.Mass)
	if damp <= 0 {
		damp = 34
	}
	if mass <= 0 {
		mass = 1
	}
	return stiff, damp, mass, float32(sp.SettleEps), float32(sp.VelocityEps)
}

func makeInteractiveBind(cb rt.ChannelBind, mask rt.EventMask, st Visual, sp SpringSpec) rt.ChannelBind {
	cb.EventMask = mask
	cb.SuppressHover = mask == rt.EventHover && st.mask&styleSuppressHover != 0
	cb.SpringStiffness, cb.SpringDamping, cb.SpringMass, cb.SpringSettleEps, cb.SpringVelocityEps = packHoverSpring(sp)
	if st.hasOutSpring {
		cb.HasOutSpring = true
		cb.OutSpringStiffness, cb.OutSpringDamping, cb.OutSpringMass, cb.OutSpringSettleEps, cb.OutSpringVelEps = packHoverSpring(st.outSpring)
		cb.OutSpringInstant = cb.OutSpringStiffness <= 0
	}
	return cb
}

func (v *Root) bindInteractiveTransforms(id NodeID, gen uint32, xfSlot uint16, box *layoutBox, tr *transformNodeState, bounds geom.RectF, spec Interactive) {
	ox, oy := transformOriginXY(tr, box)
	emit := func(mask rt.EventMask, st Visual) {
		if !st.hasTransform() {
			return
		}
		hasScale := st.mask&styleScale != 0
		sx, sy := float32(1), float32(1)
		if hasScale {
			sx, sy = st.scaleX, st.scaleY
		}
		var tx, ty float32
		if st.mask&styleTranslateX != 0 {
			tx = st.tx
		}
		if st.mask&styleTranslateY != 0 {
			ty = st.ty
		}
		v.enc.BindInteractiveTransform(xfSlot, uint64(id), gen, mask, tx, ty, sx, sy, hasScale, true, ox, oy, bounds, spec.Spring, rt.InteractiveTransformOpts{
			SuppressHover: mask == rt.EventHover && st.mask&styleSuppressHover != 0,
			HasOutSpring:  st.hasOutSpring,
			OutSpring:     st.outSpring,
		})
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) bindInteractiveOpacity(id NodeID, gen uint32, opSlot uint32, initOpacity float32, bounds geom.RectF, spec Interactive) {
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleOpacity == 0 {
			return
		}
		v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
			TargetKind: rt.TargetLayerOpacity, TargetSlot: opSlot,
			NodeID: uint64(id), NodeGen: gen,
			FromScalar: [4]float32{initOpacity}, ToScalar: [4]float32{clamp01(st.opacity)},
			Bounds: bounds,
		}, mask, st, spec.Spring))
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) bindInteractiveCompositorOpacity(id NodeID, gen uint32, compIdx uint32, parXF uint16, initOpacity float32, bounds geom.RectF, spec Interactive) {
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleOpacity == 0 {
			return
		}
		v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
			TargetKind: rt.TargetCompositorOpacity, TargetSlot: compIdx,
			ParentXF: parXF, NodeID: uint64(id), NodeGen: gen,
			FromScalar: [4]float32{initOpacity}, ToScalar: [4]float32{clamp01(st.opacity)},
			Bounds: bounds,
		}, mask, st, spec.Spring))
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) bindInteractiveBg(id NodeID, gen uint32, itemSlot uint32, baseBg [4]float32, bounds geom.RectF, spec Interactive) {
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleBg == 0 {
			return
		}
		v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
			TargetKind: rt.TargetParamColor, ItemSlot: itemSlot,
			NodeID: uint64(id), NodeGen: gen,
			FromColor: baseBg, ToColor: st.bg.Premul(), Bounds: bounds,
		}, mask, st, spec.Spring))
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) borderSlotColorTarget(slot uint32) rt.TargetKind {
	if si := v.enc.ItemAt(slot); si != nil && si.Param[0] == 0 {
		return rt.TargetParamColor
	}
	return rt.TargetBorderColor
}

func (v *Root) bindInteractiveBorder(id NodeID, gen uint32, startSlot, endSlot uint32, baseBorder [4]float32, bounds geom.RectF, spec Interactive) {
	if endSlot <= startSlot {
		endSlot = startSlot + 1
	}
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleBorder == 0 {
			return
		}
		toCol := st.border.Color.Premul()
		for slot := startSlot; slot < endSlot; slot++ {
			v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
				TargetKind: v.borderSlotColorTarget(slot), ItemSlot: slot,
				NodeID: uint64(id), NodeGen: gen,
				FromColor: baseBorder, ToColor: toCol, Bounds: bounds,
			}, mask, st, spec.Spring))
		}
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func scalePremulRGBA(c [4]float32, alpha float32) [4]float32 {
	if alpha <= 0 || alpha >= 0.9999 {
		return c
	}
	return [4]float32{c[0] * alpha, c[1] * alpha, c[2] * alpha, c[3] * alpha}
}

func (v *Root) resolveColorChannelSpace(col Color, ctx *Ctx) (rt.ChannelID, [4]float32, [4]float32, bool, bool) {
	ch, fromC, toC, ok := v.resolveColorChannel(col, ctx)
	if !ok {
		return 0, fromC, toC, false, false
	}
	mixOklab := false
	if ce, found := ctx.colorExprAt(col.exprHandle()); found && ce.kind == colorExprMix {
		mixOklab = ce.space == MixOklab
	}
	return ch, fromC, toC, mixOklab, true
}

func (v *Root) bindParamColorRange(ch rt.ChannelID, start scene.ParamID, count uint16, fromC, toC [4]float32, mixOklab bool, parXF uint16, bounds geom.RectF) {
	for i := uint16(0); i < count; i++ {
		pid := start + scene.ParamID(i)
		var alpha float32
		if pe := v.enc.ParamAt(pid); pe != nil {
			alpha = pe.Scalars[0]
		}
		v.enc.BindChannel(rt.ChannelBind{
			TargetKind: rt.TargetParamColor,
			Channel:    ch,
			TargetSlot: uint32(pid),
			ParentXF:   parXF,
			FromColor:  scalePremulRGBA(fromC, alpha),
			ToColor:    scalePremulRGBA(toC, alpha),
			MixOklab:   mixOklab,
			Bounds:     bounds,
		})
	}
}

func (v *Root) bindInteractiveParamFg(id NodeID, gen uint32, start scene.ParamID, count uint16, baseFg [4]float32, parXF uint16, bounds geom.RectF, spec Interactive) {
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleFg == 0 {
			return
		}
		toFg := st.fg.Premul()
		for i := uint16(0); i < count; i++ {
			pid := start + scene.ParamID(i)
			var alpha float32
			if pe := v.enc.ParamAt(pid); pe != nil {
				alpha = pe.Scalars[0]
			}
			v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
				TargetKind: rt.TargetParamColor,
				TargetSlot: uint32(pid),
				ParentXF:   parXF,
				NodeID:     uint64(id),
				NodeGen:    gen,
				FromColor:  scalePremulRGBA(baseFg, alpha),
				ToColor:    scalePremulRGBA(toFg, alpha),
				Bounds:     bounds,
			}, mask, st, spec.Spring))
		}
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) bindInteractiveFg(id NodeID, gen uint32, startSlot, endSlot uint32, baseFg [4]float32, bounds geom.RectF, spec Interactive) {
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleFg == 0 {
			return
		}
		toFg := st.fg.Premul()
		for slot := startSlot; slot < endSlot; slot++ {
			v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
				TargetKind: rt.TargetParamColor, ItemSlot: slot,
				NodeID: uint64(id), NodeGen: gen,
				FromColor: baseFg, ToColor: toFg, Bounds: bounds,
			}, mask, st, spec.Spring))
		}
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) bindInteractiveFgSlots(id NodeID, gen uint32, slots []uint32, baseFg [4]float32, bounds geom.RectF, spec Interactive) {
	emit := func(mask rt.EventMask, st Visual) {
		if st.mask&styleFg == 0 {
			return
		}
		toFg := st.fg.Premul()
		for _, slot := range slots {
			v.enc.BindChannel(makeInteractiveBind(rt.ChannelBind{
				TargetKind: rt.TargetParamColor, ItemSlot: slot,
				NodeID: uint64(id), NodeGen: gen,
				FromColor: baseFg, ToColor: toFg, Bounds: bounds,
			}, mask, st, spec.Spring))
		}
	}
	emit(rt.EventHover, spec.Hover)
	emit(rt.EventPress, spec.Press)
	emit(rt.EventFocusVisible, spec.Focus)
}

func (v *Root) bindTransformChannels(id NodeID, xfIdx, parentXF uint16, base scene.Transform2D, box *layoutBox, rect geom.RectF, tr *transformNodeState) (bound, boundVectorScale, boundRot bool) {
	chX, _, okX := v.resolveFloatChannel(tr.chX, &v.ctx)
	chY, _, okY := v.resolveFloatChannel(tr.chY, &v.ctx)
	chSX, _, okSX := v.resolveFloatChannel(tr.chSX, &v.ctx)
	chSY, _, okSY := v.resolveFloatChannel(tr.chSY, &v.ctx)
	chRot, _, okRot := v.resolveFloatChannel(tr.chRot, &v.ctx)
	if !okX && !okY && !okSX && !okSY && !okRot {
		return false, false, false
	}
	var axX, axY float32
	if okX {
		axX = 1
	}
	if okY {
		axY = 1
	}
	hasScale, hasRot := okSX || okSY || tr.hasScale, okRot || tr.hasRot
	baseSX, baseSY := tr.sx, tr.sy
	if !tr.hasScale {
		baseSX, baseSY = 1, 1
	}
	baseRot := float32(0)
	if tr.hasRot {
		baseRot = tr.rot
	}
	cb := rt.ChannelBind{
		TargetKind: rt.TargetTransform2D, Channel: chX, ChannelY: chY, ChannelScale: chSX, ChannelScaleY: chSY, ChannelRot: chRot,
		TargetSlot: uint32(xfIdx), ParentXF: parentXF, BaseTransform: base, AxisX: axX, AxisY: axY,
		HasScale: hasScale, IndependentScale: okSX != okSY || tr.chSX != tr.chSY,
		HasRot: hasRot, HasOrigin: tr.hasOrigin || hasScale || hasRot,
		HasBaseSRT: true, BaseScaleX: baseSX, BaseScaleY: baseSY, BaseRot: baseRot,
		ScaleSpan: 1, Bounds: rect, NodeID: uint64(id),
	}
	if cb.HasOrigin {
		cb.OriginX, cb.OriginY = transformOriginXY(tr, box)
	}
	v.enc.BindChannel(cb)
	needsVectorScale := (okSX && v.scaleFloatExceedsUnit(tr.chSX)) || (okSY && v.scaleFloatExceedsUnit(tr.chSY))
	return true, needsVectorScale, okRot
}

const dynamicScaleVectorThreshold float32 = 1.5

// scaleFloatExceedsUnit reports whether a dynamically bound scale channel may
// exceed the bitmap-glyph magnification threshold (>1.5x), flip sign (<0), or
// vary unboundedly. Bounded downscales and subtle near-unit scale animations
// (e.g. 0.38..1.0 transitions, 0.85..1.0 reveals, or 1.08..1.0 depth settles)
// stay on native OS font-smoothed KindGlyphRun bitmaps without snapping to
// unsmoothed Slug KindCurve outlines during flight.
func (v *Root) scaleFloatExceedsUnit(f Channel) bool {
	if f.handle == 0 {
		return f.val < 0 || f.val > dynamicScaleVectorThreshold
	}
	fe, ok := v.ctx.floatExprAt(f.handle)
	return !ok || !fe.bounded || fe.lo < 0 || fe.hi > dynamicScaleVectorThreshold
}
