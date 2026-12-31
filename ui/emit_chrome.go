package ui

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
)

func (v *Root) resolveCornerStyle(cs CornerStyle) CornerStyle {
	if cs != CornerAuto {
		return cs
	}
	if v != nil && v.opts.CornerStyle != CornerAuto {
		return v.opts.CornerStyle
	}
	return CornerContinuous
}

func (v *Root) cornerStyleFlagsFor(cs CornerStyle, radii [4]float32, dynamicRadius bool) scene.ItemFlags {
	if !dynamicRadius && radii == ([4]float32{}) {
		return 0
	}
	return cornerStyleFlags(v.resolveCornerStyle(cs))
}

func cornerStyleFlags(cs CornerStyle) scene.ItemFlags {
	switch cs {
	case CornerContinuous:
		return scene.FlagSquircle
	case CornerBevel:
		return scene.FlagBevel
	default:
		return 0
	}
}

func combineBlur(a, b float32) float32 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	return float32(math.Hypot(float64(a), float64(b)))
}

func resolveFilterChain(filters []Filter) (blurR float32, progDir [2]float32, progStart float32, cf [4]float32, hasCF bool) {
	a, b, g := float32(1), float32(0), float32(0)
	for _, f := range filters {
		switch f.Kind {
		case FilterKindBlur:
			if f.Value > 0 {
				blurR = float32(math.Hypot(float64(blurR), float64(f.Value)))
			}
		case FilterKindProgressiveBlur:
			if f.Value > 0 {
				blurR = float32(math.Hypot(float64(blurR), float64(f.Value)))
			}
			dx, dy := f.DirX, f.DirY
			if dx == 0 && dy == 0 {
				dy = -1
			} else {
				n := math.Hypot(float64(dx), float64(dy))
				if n > 0 && !math.IsInf(n, 0) && !math.IsNaN(n) {
					dx, dy = float32(float64(dx)/n), float32(float64(dy)/n)
				} else {
					dx, dy = 0, -1
				}
			}
			progDir = [2]float32{dx, dy}
			progStart = clamp01(f.StartFrac)
		case FilterKindSaturate:
			k := max(f.Value, 0)
			a, b = a*k, a*(1-k)+b
			hasCF = true
		case FilterKindGrayscale:
			k := 1 - clamp01(f.Value)
			a, b = a*k, a*(1-k)+b
			hasCF = true
		case FilterKindBrightness:
			k := max(f.Value, 0)
			a, b, g = a*k, b*k, g*k
			hasCF = true
		case FilterKindContrast:
			k := max(f.Value, 0)
			a, b, g = a*k, b*k, g*k+0.5*(1-k)
			hasCF = true
		}
	}
	if hasCF {
		cf = [4]float32{a, b, g, 1}
	}
	return blurR, progDir, progStart, cf, hasCF
}

func composeColorFilters(first, second [4]float32, hasFirst, hasSecond bool) ([4]float32, bool) {
	if !hasFirst && !hasSecond {
		return [4]float32{}, false
	}
	if !hasFirst {
		return second, true
	}
	if !hasSecond {
		return first, true
	}
	// second(first(rgb)): first = (a1, b1, g1), second = (a2, b2, g2)
	a := first[0] * second[0]
	b := first[1]*second[0] + (first[0]+first[1])*second[1]
	g := first[2]*(second[0]+second[1]) + second[2]
	return [4]float32{a, b, g, 1}, true
}

func borderMaxWidth(b Border) float32 {
	return max(b.Width, max(b.Sides[0], max(b.Sides[1], max(b.Sides[2], b.Sides[3]))))
}

func borderSidesOrUniform(b Border) [4]float32 {
	if b.Sides != ([4]float32{}) {
		return [4]float32{max(b.Sides[0], 0), max(b.Sides[1], 0), max(b.Sides[2], 0), max(b.Sides[3], 0)}
	}
	w := max(b.Width, 0)
	return [4]float32{w, w, w, w}
}

func borderExpandedRectAndRadii(rect geom.RectF, radii [4]float32, w float32, pos BorderPosition) (geom.RectF, [4]float32) {
	if w <= 0 || pos == BorderInside || pos == BorderOverlay {
		return rect, radii
	}
	expand := w
	if pos == BorderCenter {
		expand = w * 0.5
	}
	sr := geom.RectF{X: rect.X - float64(expand), Y: rect.Y - float64(expand), W: rect.W + float64(expand*2), H: rect.H + float64(expand*2)}
	var r [4]float32
	for i := range 4 {
		if radii[i] > 0 {
			r[i] = radii[i] + expand
		}
	}
	return sr, r
}

func (v *Root) emitBoxShadows(id NodeID, hdr *nodeHeader, vis *visualFacet, rect geom.RectF, inset bool) {
	if !vis.HasShadow {
		return
	}
	extra0, rFl := rt.PackRadii4(vis.Radii)
	flBase := rFl | v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, false)
	if inset {
		flBase |= scene.FlagInsetShadow
	}
	var tr *transformNodeState
	if hdr.SparseMask&sparseTransform != 0 {
		tr = v.transforms[id]
	}
	hasShadowOp := tr != nil && (tr.hasShadowOp || tr.chShadowOp.ch != 0 || tr.chShadowOp.handle != 0)
	shadowOp := float32(1)
	var shOpCh rt.ChannelID
	hasShOpCh := false
	if hasShadowOp {
		shadowOp = clamp01(tr.chShadowOp.val)
		if ch, liveVal, ok := v.resolveLiveChannel(tr.chShadowOp, &v.ctx); ok {
			shOpCh, hasShOpCh = ch, true
			shadowOp = clamp01(liveVal)
		}
	}
	exiting := hdr.Flags&nodeFlagExiting != 0
	for _, sh := range v.shadows[id] {
		if !sh.active() || sh.Inset != inset {
			continue
		}
		baseCol := sh.Color.Premul()
		initCol := baseCol
		if hasShadowOp {
			initCol = [4]float32{baseCol[0] * shadowOp, baseCol[1] * shadowOp, baseCol[2] * shadowOp, baseCol[3] * shadowOp}
		}
		pad := float32(math.Ceil(float64(max(sh.Spread, 0) + max(sh.Blur, 0)*2.5)))
		sx, sy := float32(rect.X)+sh.OffsetX, float32(rect.Y)+sh.OffsetY
		shItem := v.enc.EmitItem(scene.KindShadow, 0, 0, scene.PackXFFlags(v.enc.CurrentTransform(), flBase),
			[4]float32{sx, sy, float32(rect.W), float32(rect.H)},
			initCol, [4]float32{sh.Blur, sh.Spread, extra0, 0}, extra0,
			[4]float32{sx - pad, sy - pad, sx + float32(rect.W) + pad, sy + float32(rect.H) + pad},
			scene.BucketUnified)
		if exiting || shItem.Gen == 0 {
			continue
		}
		dmg := geom.RectF{X: float64(sx - pad), Y: float64(sy - pad), W: float64(float32(rect.W) + 2*pad), H: float64(float32(rect.H) + 2*pad)}
		if hasShOpCh {
			v.enc.BindChannel(rt.ChannelBind{
				TargetKind: rt.TargetParamColor,
				Channel:    shOpCh,
				ItemSlot:   shItem.Slot,
				NodeID:     uint64(id),
				NodeGen:    hdr.Gen,
				ToColor:    baseCol,
				Bounds:     dmg,
			})
		} else if !hasShadowOp && sh.Color.exprHandle() != 0 {
			if mixCh, fromC, toC, mixOklab, okCh := v.resolveColorChannelSpace(sh.Color, &v.ctx); okCh {
				v.enc.BindChannel(rt.ChannelBind{
					TargetKind: rt.TargetParamColor,
					Channel:    mixCh,
					ItemSlot:   shItem.Slot,
					NodeID:     uint64(id),
					NodeGen:    hdr.Gen,
					FromColor:  fromC,
					ToColor:    toC,
					MixOklab:   mixOklab,
					Bounds:     dmg,
				})
			}
		}
	}
}

func (v *Root) resolveLiveBorderOpacity(id NodeID) (float32, bool) {
	if v.hdr(id).SparseMask&sparseTransform == 0 {
		return 1, false
	}
	tr := v.transforms[id]
	if tr == nil || (!tr.hasBorderOp && !tr.chBorderOp.ch.Valid() && tr.chBorderOp.handle == 0) {
		return 1, false
	}
	op := clamp01(tr.chBorderOp.val)
	if _, liveVal, ok := v.resolveLiveChannel(tr.chBorderOp, &v.ctx); ok {
		op = clamp01(liveVal)
	}
	return op, true
}

func (v *Root) emitBoxSurface(id NodeID, hdr *nodeHeader, vis *visualFacet, rect geom.RectF, leafOp bool, opVal float32, hoverBorder *Border, devOn bool) (bgItem, borderItem rt.ItemHandle) {
	var tr *transformNodeState
	if hdr.SparseMask&sparseTransform != 0 {
		tr = v.transforms[id]
	}
	dynRad := (tr != nil && tr.chRadius.handle != 0) ||
		(vis.HasAnim && v.anims[id].flags&rt.AnimFlagRadius != 0)
	hasDynBorderW := tr != nil && tr.chBorderW.handle != 0
	hasAnimBorder := vis.HasAnim && v.anims[id].flags&rt.AnimFlagBorder != 0
	hasDynSize := (tr != nil && (tr.chW.handle != 0 || tr.chH.handle != 0)) ||
		(vis.HasAnim && v.anims[id].flags&rt.AnimFlagSize != 0)
	cornerFlags := v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, dynRad)
	var border Border
	hasBaseBorder := false
	if vis.HasBorder {
		if b, ok := v.borders[id]; ok && b != nil && b.active() {
			border = *b
			hasBaseBorder = true
		}
	}
	needHoverBorder := hoverBorder != nil && borderMaxWidth(*hoverBorder) > 0
	if !hasBaseBorder && needHoverBorder {
		border = *hoverBorder
		border.Color = Color{}
	}
	hasBorder := hasBaseBorder || needHoverBorder

	var sides [4]float32
	uniformW := float32(0)
	uniform := true
	var borderFlags scene.ItemFlags
	if hasBorder {
		sides = borderSidesOrUniform(border)
		uniformW = sides[0]
		uniform = sides[0] == sides[1] && sides[1] == sides[2] && sides[2] == sides[3]
		if !uniform {
			uniformW = max(sides[0], max(sides[1], max(sides[2], sides[3])))
		}
		if border.Style == BorderDashed || border.Style == BorderDotted {
			borderFlags |= scene.FlagBorderDashed
		}
	}
	borderCol := border.Color.Premul()
	if a, ok := v.resolveLiveBorderOpacity(id); ok {
		borderCol = [4]float32{borderCol[0] * a, borderCol[1] * a, borderCol[2] * a, borderCol[3] * a}
	}
	if hasBorder && border.Position == BorderOverlay && hdr.FirstChild != 0 {
		hasBorder = false
	}

	// Fast path: solid/empty bg with optional uniform BorderInside/BorderOverlay solid stroke and no hover border override needing separate item.
	canFuseBorder := !vis.HasBrush && (!hasBorder || (uniform && !border.Brush.Active() && (border.Position == BorderInside || border.Position == BorderOverlay)))
	if canFuseBorder {
		if (vis.HasBg || hasBorder) && rect.W > 0 && rect.H > 0 {
			col := vis.BgRGBA
			if !vis.HasBg {
				col = [4]float32{}
			}
			initCol := col
			initBorderCol := borderCol
			if leafOp {
				a := clamp01(opVal)
				initCol = [4]float32{col[0] * a, col[1] * a, col[2] * a, col[3] * a}
				initBorderCol = [4]float32{borderCol[0] * a, borderCol[1] * a, borderCol[2] * a, borderCol[3] * a}
			}
			var bw float32
			if hasBorder {
				bw = uniformW
			}
			bgItem = v.enc.FillRectBorderFlags(rect, vis.Radii, initCol, bw, initBorderCol, 0, scene.KindRect, cornerFlags|borderFlags, scene.BucketUnified)
			if devOn && bgItem.Gen != 0 {
				v.enc.TagDevItem(bgItem.Slot, uint64(id))
			}
			if hasBorder {
				borderItem = bgItem
			}
		}
		return bgItem, borderItem
	}

	// Non-fused path: emit fill first, then positioned / per-side / brush border.
	if vis.HasBrush {
		if br, ok := v.brushes[id]; ok && br.Active() && rect.W > 0 && rect.H > 0 {
			bgItem = v.emitBrushRectOpacity(rect, vis.Radii, br, 1, cornerFlags)
		}
	} else if vis.HasBg && rect.W > 0 && rect.H > 0 {
		initCol := vis.BgRGBA
		if leafOp {
			a := clamp01(opVal)
			initCol = [4]float32{initCol[0] * a, initCol[1] * a, initCol[2] * a, initCol[3] * a}
		}
		bgItem = v.enc.FillRectBorderFlags(rect, vis.Radii, initCol, 0, [4]float32{}, 0, scene.KindRect, cornerFlags, scene.BucketUnified)
		if devOn && bgItem.Gen != 0 {
			v.enc.TagDevItem(bgItem.Slot, uint64(id))
		}
	}

	if hasBorder && rect.W > 0 && rect.H > 0 {
		allowStrip := !needHoverBorder && !hasDynBorderW && !hasAnimBorder && !dynRad && !hasDynSize
		borderItem = v.emitBorderStroke(id, rect, vis.Radii, border, borderCol, cornerFlags, borderFlags, sides, uniform, allowStrip, devOn)
	}
	return bgItem, borderItem
}

// pushProjectedLayer projects localBounds through enc's active transform (when non-identity),
// pushes op with the projected screen-space Bounds, and registers AddLayerGeo so L1 scroll
// and transform ticks reproject the LayerOp cleanly.
func pushProjectedLayer(enc *rt.Encoder, op scene.LayerOp, localBounds geom.RectF) {
	if enc == nil {
		return
	}
	curXF := enc.CurrentTransform()
	if localBounds.W > 0 && localBounds.H > 0 {
		op.Bounds = localBounds
		if curXF != 0 {
			if xf, ok := enc.TransformAt(curXF); ok {
				if pr, okP := scene.ProjectRectH(xf, localBounds); okP {
					op.Bounds = pr
				}
			}
		}
	}
	enc.PushLayer(op)
	if opIdx := enc.LastLayerOpIdx(); opIdx >= 0 && curXF != 0 && localBounds.W > 0 && localBounds.H > 0 {
		enc.AddLayerGeo(uint32(opIdx), curXF, localBounds)
	}
}

// pushProjectedClippedLayer is like pushProjectedLayer, additionally intersecting
// op.Bounds with enc's active clip chain (both on initial emit and on L1 scroll
// reprojection) so destructive blend ops like Canvas.PunchHole never erase pixels
// outside enclosing scroll or clip viewports.
func pushProjectedClippedLayer(enc *rt.Encoder, op scene.LayerOp, localBounds geom.RectF) {
	if enc == nil {
		return
	}
	curXF := enc.CurrentTransform()
	curClip := enc.CurrentClip()
	if localBounds.W > 0 && localBounds.H > 0 {
		op.Bounds = localBounds
		if curXF != 0 {
			if xf, ok := enc.TransformAt(curXF); ok {
				if pr, okP := scene.ProjectRectH(xf, localBounds); okP {
					op.Bounds = pr
				}
			}
		}
		if curClip >= 0 {
			if wc, okC := enc.ProjectClipChain(curClip); okC {
				op.Bounds = rectIntersectClip(op.Bounds, wc)
			}
		}
	}
	enc.PushLayer(op)
	if opIdx := enc.LastLayerOpIdx(); opIdx >= 0 && (curXF != 0 || curClip >= 0) && localBounds.W > 0 && localBounds.H > 0 {
		enc.AddClippedLayerGeo(uint32(opIdx), curXF, curClip, localBounds)
	}
}

func (v *Root) emitBorderStroke(
	id NodeID,
	rect geom.RectF,
	radii [4]float32,
	border Border,
	borderCol [4]float32,
	cornerFlags, borderFlags scene.ItemFlags,
	sides [4]float32,
	uniform, allowStripFastPath, devOn bool,
) rt.ItemHandle {
	emitStrokeShape := func(sr geom.RectF, sRad [4]float32, w float32) rt.ItemHandle {
		if w <= 0 {
			return rt.ItemHandle{}
		}
		if border.Brush.Active() {
			pushProjectedLayer(v.enc, scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1}, sr)
			pushProjectedLayer(v.enc, scene.LayerOp{Kind: scene.LayerOpMaskBegin, Mask: scene.MaskAlpha, Opacity: 1}, sr)
			mItem := v.enc.FillRectBorderFlags(sr, sRad, [4]float32{}, w, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, cornerFlags|borderFlags, scene.BucketUnified)
			v.enc.PopLayer()
			v.emitBrushRectOpacity(sr, sRad, border.Brush, 1, cornerFlags)
			v.enc.PopLayer()
			return mItem
		}
		it := v.enc.FillRectBorderFlags(sr, sRad, [4]float32{}, w, borderCol, 0, scene.KindRect, cornerFlags|borderFlags, scene.BucketUnified)
		if devOn && it.Gen != 0 {
			v.enc.TagDevItem(it.Slot, uint64(id))
		}
		return it
	}
	if uniform {
		sr, sRad := borderExpandedRectAndRadii(rect, radii, sides[0], border.Position)
		return emitStrokeShape(sr, sRad, sides[0])
	}
	var exp [4]float32
	switch border.Position {
	case BorderOutside:
		exp = sides
	case BorderCenter:
		exp = [4]float32{sides[0] * 0.5, sides[1] * 0.5, sides[2] * 0.5, sides[3] * 0.5}
	}
	outer := geom.RectF{
		X: rect.X - float64(exp[3]),
		Y: rect.Y - float64(exp[0]),
		W: rect.W + float64(exp[3]+exp[1]),
		H: rect.H + float64(exp[0]+exp[2]),
	}
	var outerRad [4]float32
	if radii[0] > 0 {
		outerRad[0] = radii[0] + max(exp[0], exp[3])
	}
	if radii[1] > 0 {
		outerRad[1] = radii[1] + max(exp[0], exp[1])
	}
	if radii[2] > 0 {
		outerRad[2] = radii[2] + max(exp[2], exp[1])
	}
	if radii[3] > 0 {
		outerRad[3] = radii[3] + max(exp[2], exp[3])
	}
	topH := min(float64(sides[0]), outer.H)
	botH := min(float64(sides[2]), max(outer.H-topH, 0))
	leftW := min(float64(sides[3]), outer.W)
	rightW := min(float64(sides[1]), max(outer.W-leftW, 0))
	innerY := outer.Y + topH
	innerH := max(outer.H-topH-botH, 0)
	sharpCorners := radii == ([4]float32{})

	var borderItem rt.ItemHandle
	for sideIdx, w := range sides {
		if w <= 0 {
			continue
		}
		if allowStripFastPath && !border.Brush.Active() && sharpCorners && cornerFlags == 0 && borderFlags == 0 {
			var strip geom.RectF
			switch sideIdx {
			case 0:
				strip = geom.RectF{X: outer.X, Y: outer.Y, W: outer.W, H: topH}
			case 1:
				strip = geom.RectF{X: outer.X + outer.W - rightW, Y: innerY, W: rightW, H: innerH}
			case 2:
				strip = geom.RectF{X: outer.X, Y: outer.Y + outer.H - botH, W: outer.W, H: botH}
			case 3:
				strip = geom.RectF{X: outer.X, Y: innerY, W: leftW, H: innerH}
			}
			if strip.W <= 0 || strip.H <= 0 {
				continue
			}
			it := v.enc.FillRectBorderFlags(strip, [4]float32{}, borderCol, 0, [4]float32{}, 0, scene.KindRect, 0, scene.BucketUnified)
			if devOn && it.Gen != 0 {
				v.enc.TagDevItem(it.Slot, uint64(id))
			}
			if borderItem.Gen == 0 {
				borderItem = it
			}
			continue
		}
		var clipR geom.RectF
		switch sideIdx {
		case 0:
			clipR = geom.RectF{X: outer.X, Y: outer.Y, W: outer.W, H: topH}
		case 1:
			if sharpCorners {
				clipR = geom.RectF{X: outer.X + outer.W - rightW, Y: innerY, W: rightW, H: innerH}
			} else {
				clipR = geom.RectF{X: outer.X + outer.W - rightW, Y: outer.Y, W: rightW, H: outer.H}
			}
		case 2:
			clipR = geom.RectF{X: outer.X, Y: outer.Y + outer.H - botH, W: outer.W, H: botH}
		case 3:
			if sharpCorners {
				clipR = geom.RectF{X: outer.X, Y: innerY, W: leftW, H: innerH}
			} else {
				clipR = geom.RectF{X: outer.X, Y: outer.Y, W: leftW, H: outer.H}
			}
		}
		if clipR.W <= 0 || clipR.H <= 0 {
			continue
		}
		v.enc.PushClipRect([4]float32{float32(clipR.X), float32(clipR.Y), float32(clipR.W), float32(clipR.H)}, [4]float32{}, 0)
		it := emitStrokeShape(outer, outerRad, w)
		v.enc.PopClip()
		if borderItem.Gen == 0 {
			borderItem = it
		}
	}
	return borderItem
}

func (v *Root) emitBoxOverlayBorder(id NodeID, hdr *nodeHeader, vis *visualFacet, rect geom.RectF, hoverBorder *Border, devOn bool) rt.ItemHandle {
	if hdr.FirstChild == 0 || rect.W <= 0 || rect.H <= 0 {
		return rt.ItemHandle{}
	}
	var border Border
	hasBaseBorder := false
	if vis.HasBorder {
		if b, ok := v.borders[id]; ok && b != nil && b.active() {
			border = *b
			hasBaseBorder = true
		}
	}
	needHoverBorder := hoverBorder != nil && borderMaxWidth(*hoverBorder) > 0
	if !hasBaseBorder && needHoverBorder {
		border = *hoverBorder
		border.Color = Color{}
	}
	if (!hasBaseBorder && !needHoverBorder) || border.Position != BorderOverlay {
		return rt.ItemHandle{}
	}
	sides := borderSidesOrUniform(border)
	uniform := sides[0] == sides[1] && sides[1] == sides[2] && sides[2] == sides[3]
	var borderFlags scene.ItemFlags
	if border.Style == BorderDashed || border.Style == BorderDotted {
		borderFlags |= scene.FlagBorderDashed
	}
	borderCol := border.Color.Premul()
	if a, ok := v.resolveLiveBorderOpacity(id); ok {
		borderCol = [4]float32{borderCol[0] * a, borderCol[1] * a, borderCol[2] * a, borderCol[3] * a}
	}
	var tr *transformNodeState
	if hdr.SparseMask&sparseTransform != 0 {
		tr = v.transforms[id]
	}
	dynRad := (tr != nil && tr.chRadius.handle != 0) ||
		(vis.HasAnim && v.anims[id].flags&rt.AnimFlagRadius != 0)
	hasDynBorderW := tr != nil && tr.chBorderW.handle != 0
	hasAnimBorder := vis.HasAnim && v.anims[id].flags&rt.AnimFlagBorder != 0
	hasDynSize := (tr != nil && (tr.chW.handle != 0 || tr.chH.handle != 0)) ||
		(vis.HasAnim && v.anims[id].flags&rt.AnimFlagSize != 0)
	allowStrip := !needHoverBorder && !hasDynBorderW && !hasAnimBorder && !dynRad && !hasDynSize
	return v.emitBorderStroke(id, rect, vis.Radii, border, borderCol, v.cornerStyleFlagsFor(hdr.CornerStyle, vis.Radii, dynRad), borderFlags, sides, uniform, allowStrip, devOn)
}

func (v *Root) expandVisualDamageBounds(id NodeID, vis *visualFacet, rect geom.RectF) geom.RectF {
	out := rect
	if vis == nil || rect.W <= 0 || rect.H <= 0 {
		return out
	}
	if vis.HasBorder {
		if b, ok := v.borders[id]; ok && b.active() && b.Position != BorderInside && b.Position != BorderOverlay {
			bw := max(b.Width, max(b.Sides[0], max(b.Sides[1], max(b.Sides[2], b.Sides[3]))))
			if bw > 0 {
				exp := float64(bw)
				if b.Position == BorderCenter {
					exp *= 0.5
				}
				out.X -= exp
				out.Y -= exp
				out.W += exp * 2
				out.H += exp * 2
			}
		}
	}
	if vis.HasShadow {
		for _, sh := range v.shadows[id] {
			if !sh.active() || sh.Inset {
				continue
			}
			pad := float64(math.Ceil(float64(max(sh.Spread, 0) + max(sh.Blur, 0)*2.5)))
			sx0 := rect.X + float64(sh.OffsetX) - pad
			sy0 := rect.Y + float64(sh.OffsetY) - pad
			sx1 := sx0 + rect.W + pad*2
			sy1 := sy0 + rect.H + pad*2
			ox1 := max(out.X+out.W, sx1)
			oy1 := max(out.Y+out.H, sy1)
			out.X = min(out.X, sx0)
			out.Y = min(out.Y, sy0)
			out.W = ox1 - out.X
			out.H = oy1 - out.Y
		}
	}
	return out
}

func (v *Root) emitBrushRectOpacity(rect geom.RectF, radii [4]float32, br Brush, op float32, cornerFlags scene.ItemFlags) rt.ItemHandle {
	if br.Kind == BrushStripes {
		period := br.P1[0]
		if period <= 0 {
			return rt.ItemHandle{}
		}
		c0 := br.StopAt(0).Color.Premul()
		c1 := br.StopAt(1).Color.Premul()
		if op < 1 {
			c0 = scalePremulRGBA(c0, op)
			c1 = scalePremulRGBA(c1, op)
		}
		extra0, fl := rt.PackRadii4(radii)
		fl |= cornerFlags
		rx, ry, rw, rh := float32(rect.X), float32(rect.Y), float32(rect.W), float32(rect.H)
		p0 := [2]float32{rx, ry}
		p1 := [2]float32{rx + br.P0[0]*period, ry + br.P0[1]*period}
		bIdx := v.enc.AppendBrush(scene.BrushGPU{
			Kind:   scene.BrushStripes,
			Flags:  uint32(br.Spread) & scene.BrushFlagSpreadMask,
			P0:     p0,
			P1:     p1,
			Color0: c0,
			Color1: c1,
			Stops:  [2]float32{br.P1[1], 1},
		})
		return v.enc.EmitItem(scene.KindGradient, bIdx, 0, scene.PackXFFlags(v.enc.CurrentTransform(), fl),
			[4]float32{rx, ry, rw, rh},
			c0, [4]float32{}, extra0, [4]float32{rx, ry, rx + rw, ry + rh}, scene.BucketUnified)
	}
	stopStart := v.enc.GradStopCount()
	stopCount := uint32(br.StopCount())
	isOklab := br.Space == MixOklab
	var c0, c1 [4]float32
	var t0, t1 float32
	for i := range int(stopCount) {
		st := br.StopAt(i)
		var enc [4]float32
		if isOklab {
			ref := st.Color
			if ref.a <= 1e-6 {
				bestDist := math.MaxFloat64
				for j := range int(stopCount) {
					cand := br.StopAt(j)
					if cand.Color.a <= 1e-6 {
						continue
					}
					d := math.Abs(float64(cand.Offset - st.Offset))
					if d < bestDist {
						bestDist = d
						ref = cand.Color
					}
				}
			}
			if ref.a > 1e-6 {
				inv := 1.0 / ref.a
				enc = scene.SRGBToOklab(ref.r*inv, ref.g*inv, ref.b*inv, st.Color.a*op)
			}
		} else {
			enc = st.Color.Premul()
			if op < 1 {
				enc[0] *= op
				enc[1] *= op
				enc[2] *= op
				enc[3] *= op
			}
		}
		if i == 0 {
			c0, t0 = enc, st.Offset
		}
		if i == int(stopCount-1) {
			c1, t1 = enc, st.Offset
		}
		v.enc.AppendGradStop(scene.GradientStopGPU{Color: enc, Offset: st.Offset})
	}
	spreadAndInterp := uint32(br.Spread)
	var bKind scene.BrushKind = scene.BrushLinearGradient
	extra0, fl := rt.PackRadii4(radii)
	fl |= cornerFlags | scene.FlagGradMultiStop
	if br.Kind == BrushRadial {
		bKind = scene.BrushRadialGradient
		fl |= scene.FlagGradRadial
	} else if br.Kind == BrushConic {
		bKind = scene.BrushConicGradient
		fl |= scene.FlagGradConic
	}
	if isOklab {
		spreadAndInterp |= scene.BrushFlagInterpOKLab
		fl |= scene.FlagGradOklab
	}
	rx, ry, rw, rh := float32(rect.X), float32(rect.Y), float32(rect.W), float32(rect.H)
	p0 := [2]float32{rx + br.P0[0]*rw, ry + br.P0[1]*rh}
	p1 := br.P1
	switch br.Kind {
	case BrushLinear:
		p1 = [2]float32{rx + br.P1[0]*rw, ry + br.P1[1]*rh}
	case BrushRadial:
		dim := max(rw, rh)
		p1 = [2]float32{br.P1[0] * dim, br.P1[1] * dim}
	}
	bIdx := v.enc.AppendBrush(scene.BrushGPU{
		Kind: bKind, Flags: scene.PackMultiStopBrushFlags(spreadAndInterp, uint16(stopStart), uint8(stopCount)),
		P0: p0, P1: p1, Color0: c0, Color1: c1, Stops: [2]float32{t0, t1},
	})
	return v.enc.EmitItem(scene.KindGradient, bIdx, 0, scene.PackXFFlags(v.enc.CurrentTransform(), fl),
		[4]float32{rx, ry, rw, rh},
		c0, [4]float32{}, extra0, [4]float32{rx, ry, rx + rw, ry + rh}, scene.BucketUnified)
}
