package ui

import (
	"fmt"
	"math"
)

type layoutChildItem struct {
	id       NodeID
	mainSize float32
	crossSz  float32
	mainMin  float32
	mainMax  float32
	crossMin float32
	crossMax float32
	flexW    float32
	shrinkW  float32
	baseline float32
	x, y     float32
	frozen   bool
	keepMain bool
}

const (
	// nodeDirtyCacheCleared marks dirty nodes whose stale measureCacheSlot was
	// cleared in the current layoutAll pass so repeated measures stay O(N).
	nodeDirtyCacheCleared uint8 = 1 << 7
	nodeDirtyAnyLayout    uint8 = nodeDirtyBuild | nodeDirtyLayout | nodeDirtySubtreeLayout
)

func (v *Root) layoutNode(id NodeID, x, y, availW, availH float32, forceW, forceH bool) {
	v.layoutNodeAt(id, x, y, availW, availH, forceW, forceH, true, v.parentRTL(id))
}

func (v *Root) resolveRTL(id NodeID, parentRTL bool) bool {
	if d := v.hdr(id).Dir; d == DirLTR {
		return false
	} else if d == DirRTL {
		return true
	}
	return parentRTL
}

func (v *Root) parentRTL(id NodeID) bool {
	if p := v.hdr(id).Parent; p != 0 && int(p) < v.nodeLen() {
		return v.effectiveDir(p) == DirRTL
	}
	return v.surf != nil && v.surf.Env().RightToLeft
}

func (v *Root) effectiveDir(id NodeID) Dir {
	for cur := id; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		if d := v.hdr(cur).Dir; d != DirAuto {
			return d
		}
	}
	if v.surf != nil && v.surf.Env().RightToLeft {
		return DirRTL
	}
	return DirLTR
}

func borderInwardFactor(pos BorderPosition) float32 {
	if pos == BorderCenter {
		return 0.5
	}
	if pos == BorderOutside || pos == BorderOverlay {
		return 0
	}
	return 1
}

func (v *Root) nodeContentInsets(id NodeID, rtl bool) Edge {
	st := v.sty(id)
	e := st.Pad
	if rtl && st.PadLogicalMask != 0 {
		e.Left, e.Right = e.Right, e.Left
	}
	if v.vis(id).HasBorder {
		if b, ok := v.borders[id]; ok && b.active() {
			if f := borderInwardFactor(b.Position); f > 0 {
				if b.Sides != [4]float32{} {
					e.Top, e.Right, e.Bottom, e.Left = e.Top+max(b.Sides[0], 0)*f, e.Right+max(b.Sides[1], 0)*f, e.Bottom+max(b.Sides[2], 0)*f, e.Left+max(b.Sides[3], 0)*f
				} else if b.Width > 0 {
					w := b.Width * f
					e.Top, e.Right, e.Bottom, e.Left = e.Top+w, e.Right+w, e.Bottom+w, e.Left+w
				}
			}
		}
	}
	return e
}

func hasSizeLimits(st *layoutStyle) bool {
	return st.MinW.Kind() != SizeAuto || st.MaxW.Kind() != SizeAuto ||
		st.MinH.Kind() != SizeAuto || st.MaxH.Kind() != SizeAuto || st.Aspect > 0
}

const (
	layoutUnbounded = float32(1e18)
	scrollUnbounded = float32(1e6)
)

func resolveLimitBound(sz Size, avail, defVal float32) float32 {
	if sz.Kind() == SizeFixed {
		return max(sz.Value(), 0)
	}
	if sz.Kind() == SizePercent {
		if avail >= layoutUnbounded {
			return defVal
		}
		return max(avail*sz.Value(), 0)
	}
	return defVal
}

func (v *Root) sizeLimits(id NodeID, availW, availH float32) (minW, maxW, minH, maxH, aspect float32) {
	st := v.sty(id)
	minW = resolveLimitBound(st.MinW, availW, 0)
	minH = resolveLimitBound(st.MinH, availH, 0)
	maxW = resolveLimitBound(st.MaxW, availW, math.MaxFloat32)
	maxH = resolveLimitBound(st.MaxH, availH, math.MaxFloat32)
	if v.dev != nil {
		badMinMax := (st.MaxW.Kind() != SizeAuto && maxW < minW) || (st.MaxH.Kind() != SizeAuto && maxH < minH)
		badFloat := math.IsNaN(float64(minW)) || math.IsNaN(float64(maxW)) ||
			math.IsNaN(float64(minH)) || math.IsNaN(float64(maxH)) ||
			math.IsInf(float64(minW), 0) || math.IsInf(float64(minH), 0)
		if badMinMax || badFloat {
			v.emitDevWarning("constraint_conflict", "warning",
				fmt.Sprintf("lim=%d", id),
				fmt.Sprintf("conflicting or non-finite size limits on node #%d (min=%.1fx%.1f max=%.1fx%.1f)", id, minW, minH, maxW, maxH),
				"ensure MinW <= MaxW, MinH <= MaxH, and finite constraint values",
				id, 0, "")
		}
	}
	return minW, max(maxW, minW), minH, max(maxH, minH), st.Aspect
}

func clampConstraintSize(w, h, minW, maxW, minH, maxH, aspect float32, wFixed, hFixed bool) (float32, float32) {
	if aspect > 0 {
		switch {
		case wFixed && !hFixed:
			w = min(max(w, minW), maxW)
			h = min(max(w/aspect, minH), maxH)
			return w, h
		case hFixed && !wFixed:
			h = min(max(h, minH), maxH)
			w = min(max(h*aspect, minW), maxW)
			return w, h
		case !wFixed && !hFixed:
			tMinW := max(minW, minH*aspect)
			tMaxW := min(maxW, maxH*aspect)
			if tMaxW < minW {
				tMaxW = minW
			}
			if tMinW > maxW {
				tMinW = maxW
			}
			if w > 0 && h <= 0 {
				w = min(max(w, tMinW), tMaxW)
				h = w / aspect
			} else if h > 0 {
				w = min(max(h*aspect, tMinW), tMaxW)
				h = w / aspect
			} else if minW > 0 || minH > 0 {
				w = min(max(tMinW, minW), maxW)
				h = w / aspect
			}
		}
	}
	return min(max(w, minW), maxW), min(max(h, minH), maxH)
}

func resolveAlign(a, def Align) Align {
	if a == AlignAuto {
		return def
	}
	return a
}

func flipRTLAlign(a Align, flip bool) Align {
	if flip {
		if a == AlignAuto || a == AlignStart {
			return AlignEnd
		}
		if a == AlignEnd {
			return AlignStart
		}
	}
	return a
}

func justifyDistribution(align Align, extra float32, count int) (lead, step float32) {
	switch align {
	case AlignCenter:
		lead = extra * 0.5
	case AlignEnd:
		lead = extra
	case AlignSpaceBetween:
		if count > 1 {
			step = extra / float32(count-1)
		}
	case AlignSpaceAround:
		if count > 0 {
			s := extra / float32(count)
			lead, step = s*0.5, s
		}
	case AlignSpaceEvenly:
		if count > 0 {
			s := extra / float32(count+1)
			lead, step = s, s
		}
	}
	return lead, step
}

func crossAlignOffset(align Align, childSize, availSize float32) float32 {
	if childSize >= availSize {
		return 0
	}
	if align == AlignCenter {
		return (availSize - childSize) * 0.5
	}
	if align == AlignEnd {
		return availSize - childSize
	}
	return 0
}

func resolveFixedSize(sz Size, avail float32, force bool) float32 {
	if force {
		return max(avail, 0)
	}
	return resolveAxis(sz, avail, false)
}

func (v *Root) layoutNodeAt(id NodeID, x, y, availW, availH float32, forceW, forceH, markPosDirty, parentRTL bool) {
	hdr := v.hdr(id)
	st := v.sty(id)

	if hdr.Flags&nodeFlagCollapsed != 0 {
		hdr.Flags &^= nodeFlagDeferredLayout
		v.setNodeRectLayout(id, x, y, 0, 0)
		v.box(id).ContentW, v.box(id).ContentH, v.box(id).Baseline = 0, 0, 0
		hdr.Dirty &^= nodeDirtyLayout | nodeDirtySubtreeLayout | nodeDirtyCacheCleared
		return
	}
	if hdr.Kind == nodeScope && hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) && v.scopes[hdr.OwnedScope].forDeferred {
		v.realizeDeferredForScope(hdr.OwnedScope)
		hdr, st = v.hdr(id), v.sty(id)
	}
	hdr.Flags &^= nodeFlagDeferredLayout
	if hdr.Flags&nodeFlagExplicitPos != 0 {
		x, y = st.PosX, st.PosY
	}

	rtl := v.resolveRTL(id, parentRTL)
	hasInsets := st.Pad != (Edge{}) || v.vis(id).HasBorder
	hasLimits := hasSizeLimits(st)

	if hdr.Kind != nodeText && hdr.Kind != nodeScope && hdr.FirstChild == 0 &&
		!hasInsets && !hasLimits && !st.HasScroll && !st.HasCustom {
		w := resolveFixedSize(st.W, availW, forceW)
		h := resolveFixedSize(st.H, availH, forceH)
		v.setNodeRectLayout(id, x, y, w, h)
		v.box(id).ContentW, v.box(id).ContentH, v.box(id).Baseline = w, h, 0
		hdr.Dirty &^= nodeDirtyLayout | nodeDirtySubtreeLayout | nodeDirtyCacheCleared
		return
	}

	if hdr.Dirty&nodeDirtyAnyLayout == 0 && hdr.Flags&nodeFlagSubtreeDeferred == 0 {
		c := v.cache(id)
		if c.arrFlags&memoValid != 0 && c.arrAvailW == availW && c.arrAvailH == availH &&
			(c.arrFlags&memoForceW != 0) == forceW && (c.arrFlags&memoForceH != 0) == forceH &&
			(c.arrFlags&memoRTL != 0) == rtl {
			textSynced := true
			if hdr.Kind == nodeText {
				if tx := v.nodeText(id); tx != nil {
					var ins Edge
					if hasInsets {
						ins = v.nodeContentInsets(id, rtl)
					}
					wantW := max(v.box(id).Rect[2]-ins.Left-ins.Right, 0)
					if tx.hasArrangedW {
						wantW = tx.arrangedW
					} else if textWidthInsensitive(tx, rtl) {
						wantW = 0
					}
					if tx.doc != nil {
						if tx.dirty || tx.doc.Source() != tx.src ||
							(tx.src != nil && tx.src.Version() != tx.doc.Version()) ||
							math.Abs(float64(tx.doc.Params().Width-wantW)) > 1e-3 {
							textSynced = false
						}
					} else if tx.layout != nil {
						if tx.dirty || math.Abs(float64(tx.layout.Params.Width-wantW)) > 1e-3 {
							textSynced = false
						}
					}
				}
			}
			if textSynced {
				v.setNodeRectLayout(id, x, y, v.box(id).Rect[2], v.box(id).Rect[3])
				return
			}
		}
	}
	hdr.Flags &^= nodeFlagSubtreeDeferred

	prevDef := v.saveDeferWindow()
	if hdr.Flags&(nodeFlagPortal|nodeFlagFloat) != 0 || hdr.SparseMask&sparseSticky != 0 || v.vis(id).HasTransform {
		v.deferClipActive = false
	}
	var insets Edge
	if hasInsets {
		insets = v.nodeContentInsets(id, rtl)
	}
	var minW, minH, aspect float32
	maxW, maxH := float32(math.MaxFloat32), float32(math.MaxFloat32)
	if hasLimits {
		minW, maxW, minH, maxH, aspect = v.sizeLimits(id, availW, availH)
	}

	szW, szH := st.W, st.H
	wFixed := forceW || szW.Kind() == SizeFixed || (szW.Kind() == SizePercent && availW < layoutUnbounded) || (szW.Kind() == SizeFill && availW > 0 && availW < layoutUnbounded)
	hFixed := forceH || szH.Kind() == SizeFixed || (szH.Kind() == SizePercent && availH < layoutUnbounded) || (szH.Kind() == SizeFill && availH > 0 && availH < layoutUnbounded)
	w, h := resolveFixedSize(szW, availW, forceW), resolveFixedSize(szH, availH, forceH)
	if wFixed {
		w = min(max(w, minW), maxW)
	}
	if hFixed {
		h = min(max(h, minH), maxH)
	}
	if aspect > 0 {
		if wFixed && !hFixed {
			h, hFixed = min(max(w/aspect, minH), maxH), true
		} else if hFixed && !wFixed {
			w, wFixed = min(max(h*aspect, minW), maxW), true
		}
	}

	var baseline, contentW, contentH float32
	var hasFloat bool
	var scrollAxes ScrollAxes
	if st.HasScroll {
		if sn := v.scrolls[id]; sn != nil {
			scrollAxes = sn.opts.Axes
			if scrollAxes == ScrollNone {
				scrollAxes = ScrollVertical
			}
		}
	}
	scrollH, scrollV := scrollAxes&ScrollHorizontal != 0, scrollAxes&ScrollVertical != 0

	if hdr.Kind == nodeText {
		textAvailW := max(availW, 0)
		if wFixed {
			textAvailW = w
		} else {
			textAvailW = min(textAvailW, maxW)
		}
		availInnerW := max(textAvailW-insets.Left-insets.Right, 0)
		mw, mh, tBase := v.measureTextNodeBase(id, availInnerW, rtl)
		if !wFixed {
			w = mw + insets.Left + insets.Right
		}
		if !hFixed {
			h = mh + insets.Top + insets.Bottom
		}
		w, h = clampConstraintSize(w, h, minW, maxW, minH, maxH, aspect, wFixed, hFixed)
		if !wFixed {
			finalInnerW := max(w-insets.Left-insets.Right, 0)
			if tx := v.nodeText(id); textAlignUsesBoxWidth(tx, rtl) && math.Abs(float64(finalInnerW-availInnerW)) > 1e-3 {
				arrangeW := finalInnerW
				if arrangeW > 0 && math.Abs(float64(arrangeW-mw)) <= 1e-3 {
					// Avoid float/shaper rounding re-wrapping a line measured at exact mw.
					arrangeW = min(availInnerW, mw+0.01)
				}
				_, _, reBase := v.measureTextNodeBase(id, arrangeW, rtl)
				if reBase > 0 {
					tBase = reBase
				}
			}
		}
		if tBase > 0 {
			baseline = insets.Top + tBase
		}
		contentW, contentH = w, h
		v.setNodeRectLayout(id, x, y, w, h)
	} else {
		hugW, hugH := !wFixed, !hFixed
		innerW, innerH := max(w-insets.Left-insets.Right, 0), max(h-insets.Top-insets.Bottom, 0)
		if hugW {
			innerW = max(min(availW, maxW)-insets.Left-insets.Right, 0)
		}
		if hugH {
			innerH = max(min(availH, maxH)-insets.Top-insets.Bottom, 0)
		}
		childInnerW, childInnerH := innerW, innerH
		if scrollH {
			childInnerW = scrollUnbounded
		}
		if scrollV {
			childInnerH = scrollUnbounded
		}
		origW, origH := w, h
		lk, gapCol, gapRow, crossAl := v.effectiveScopeLayout(id, hdr, st)
		for scrollPass := range 2 {
			if scrollPass > 0 {
				w, h = origW, origH
				hasFloat = false
				v.restoreDeferWindow(prevDef)
				v.hdr(id).Flags &^= nodeFlagSubtreeDeferred
			}
			if (!hugW && scrollH && innerW > 0) || (!hugH && scrollV && innerH > 0) {
				sx, sy := v.scrollOffsetForLayout(id)
				if !prevDef.active {
					v.deferWinLeft, v.deferWinRight = -1e6, 1e6
					v.deferWinTop, v.deferWinBot = -1e6, 1e6
				}
				sn := v.scrolls[id]
				if sn != nil {
					sn.hasDeferred = false
				}
				if scrollH && !hugW {
					v.setScrollDeferAxis(id, sn, true, sx, innerW)
				}
				if scrollV && !hugH {
					v.setScrollDeferAxis(id, sn, false, sy, innerH)
				}
			}

			var usedW, usedH, childBase float32
			solved := true
			switch lk {
			case nodeRow, nodeCol:
				horizontal := lk == nodeRow
				gap := gapRow
				if horizontal {
					gap = gapCol
				}
				minInnerW, minInnerH := float32(0), float32(0)
				if !scrollH && minW > 0 {
					minInnerW = max(minW-insets.Left-insets.Right, 0)
				}
				if !scrollV && minH > 0 {
					minInnerH = max(minH-insets.Top-insets.Bottom, 0)
				}
				var shrinkMain float32
				if horizontal {
					if !scrollH && childInnerW > 0 && childInnerW < scrollUnbounded*0.5 {
						shrinkMain = childInnerW
					}
				} else if !scrollV && maxH < scrollUnbounded*0.5 {
					shrinkMain = max(maxH-insets.Top-insets.Bottom, 0)
				}
				usedMain, maxCross, cb, hf := v.layoutLinear(id, horizontal, rtl, insets, childInnerW, childInnerH, minInnerW, minInnerH, shrinkMain, hugW || scrollH, hugH || scrollV, gap, crossAl)
				hasFloat, childBase = hf, cb
				usedW, usedH = axisSplit(horizontal, usedMain, maxCross)
			case nodeWrap:
				usedW, usedH, childBase, hasFloat = v.layoutWrap(id, rtl, insets, childInnerW, childInnerH, hugW || scrollH, hugH || scrollV)
			case nodeGrid:
				usedW, usedH, childBase, hasFloat = v.layoutGrid(id, rtl, insets, childInnerW, childInnerH, hugW || scrollH, hugH || scrollV)
			default:
				if custom := v.customs[id]; st.HasCustom && custom != nil {
					solved = false
					contentW, contentH, baseline, hasFloat = v.layoutCustomArrange(id, custom, x, y, &w, &h, minW, maxW, minH, maxH, aspect, wFixed, hFixed, scrollH, scrollV, rtl, insets, childInnerW, childInnerH)
				} else {
					solved = false
					contentW, contentH, baseline, hasFloat = v.layoutBoxOrStack(id, x, y, &w, &h, minW, maxW, minH, maxH, aspect, wFixed, hFixed, forceW, forceH, scrollH, scrollV, rtl, insets, childInnerW, childInnerH, markPosDirty)
				}
			}
			if solved {
				contentW, contentH = usedW+insets.Left+insets.Right, usedH+insets.Top+insets.Bottom
				if hugW {
					w = contentW
				}
				if hugH {
					h = contentH
				}
				w, h = clampConstraintSize(w, h, minW, maxW, minH, maxH, aspect, wFixed, hFixed)
				baseline = childBase
				v.setNodeRectLayout(id, x, y, w, h)
			}
			if scrollAxes == 0 {
				break
			}
			box := v.box(id)
			box.ContentW, box.ContentH, box.Baseline = max(contentW, box.Rect[2]), max(contentH, box.Rect[3]), baseline
			v.syncScrollLayoutExtents(id, box.ContentW, box.ContentH, box.Rect[2], box.Rect[3])
			if scrollPass == 0 && v.scrollOverscanDirty(id, v.scrolls[id]) {
				continue
			}
			break
		}
	}
	v.restoreDeferWindow(prevDef)

	if hasFloat {
		if v.floatParents == nil {
			v.floatParents = make(map[NodeID]struct{}, 8)
		}
		v.floatParents[id] = struct{}{}
		hdr.Flags |= nodeFlagHasAux
		v.layoutFloats(id, v.box(id).Rect[2], v.box(id).Rect[3], rtl)
	} else if len(v.floatParents) > 0 {
		delete(v.floatParents, id)
	}
	box := v.box(id)
	box.ContentW, box.ContentH, box.Baseline = max(contentW, box.Rect[2]), max(contentH, box.Rect[3]), baseline
	if scrollAxes != 0 && hdr.Kind == nodeText {
		v.syncScrollLayoutExtents(id, box.ContentW, box.ContentH, box.Rect[2], box.Rect[3])
	}

	v.hdr(id).Dirty &^= nodeDirtyLayout | nodeDirtySubtreeLayout | nodeDirtyCacheCleared
	var mf uint8 = memoValid
	if forceW {
		mf |= memoForceW
	}
	if forceH {
		mf |= memoForceH
	}
	if rtl {
		mf |= memoRTL
	}
	c := v.cache(id)
	c.arrAvailW, c.arrAvailH, c.arrFlags = availW, availH, mf
	if hdr := v.hdr(id); hdr.Kind == nodeScope && hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) {
		ss := &v.scopes[hdr.OwnedScope]
		ss.relayoutSigValid = true
		ss.relayoutEmpty = v.isTransparentEmptyScope(id)
		ss.relayoutFloat = v.isEffectiveFloat(id)
		ss.relayoutEffW = v.effectiveAxis(id, 0)
		ss.relayoutEffH = v.effectiveAxis(id, 1)
		ss.relayoutBaseline = box.Baseline
	}
}

func (v *Root) layoutBoxOrStack(
	id NodeID, x, y float32, w, h *float32,
	minW, maxW, minH, maxH, aspect float32,
	wFixed, hFixed, forceW, forceH, scrollH, scrollV, rtl bool,
	insets Edge, childInnerW, childInnerH float32, markPosDirty bool,
) (contentW, contentH, baseline float32, hasFloat bool) {
	hdr := v.hdr(id)
	st := v.sty(id)
	maxR, maxB := insets.Left, insets.Top
	isScope := hdr.Kind == nodeScope
	alignBox := hdr.Kind == nodeZStack || hdr.Kind == nodeBox
	crossAl, mainAl := resolveAlign(st.CrossAlign, AlignStart), resolveAlign(st.MainAlign, AlignStart)
	firstBase := float32(-1)
	scratchBase := len(v.layoutChildScratch)
	needFillPass2 := false

	for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		chHdr := v.hdr(ch)
		if chHdr.Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			v.layoutNodeAt(ch, insets.Left, insets.Top, 0, 0, true, true, true, rtl)
			continue
		}
		if v.isEffectiveFloat(ch) {
			hasFloat = true
			continue
		}
		effW, effH := v.effectiveAxis(ch, 0), v.effectiveAxis(ch, 1)
		fillW, fillH := !scrollH && effW.Kind() == SizeFill, !scrollV && effH.Kind() == SizeFill
		hugFillW, hugFillH := !wFixed && fillW, !hFixed && fillH
		cfw := (wFixed && fillW) || (isScope && forceW && (effW.Kind() == SizeAuto || effW.Kind() == SizeFill))
		cfh := (hFixed && fillH) || (isScope && forceH && (effH.Kind() == SizeAuto || effH.Kind() == SizeFill))
		aw, ah := childInnerW, childInnerH
		if hugFillW {
			aw, needFillPass2 = 0, true
		}
		if hugFillH {
			ah, needFillPass2 = 0, true
		}
		markPos := !alignBox || chHdr.Flags&nodeFlagExplicitPos != 0
		mayShiftAlign := false
		if alignBox && !markPos {
			axH, axV := mainAl, crossAl
			if cst := v.sty(ch); cst.HasAlignSelf {
				axH, axV = resolveAlign(cst.AlignSelf, mainAl), resolveAlign(cst.AlignSelf, crossAl)
			}
			axH = flipRTLAlign(axH, rtl)
			mayShiftAlign = (!fillW && axH != AlignStart) || (!fillH && axV != AlignStart)
		}
		if v.deferClipActive && (mayShiftAlign || insets.Top != 0 || insets.Left != 0) {
			prev := v.saveDeferWindow()
			if mayShiftAlign {
				v.deferClipActive = false
			} else {
				v.shiftDeferWindow(insets.Left, insets.Top)
			}
			v.layoutNodeAt(ch, insets.Left, insets.Top, aw, ah, cfw, cfh, markPos, rtl)
			v.restoreDeferWindow(prev)
		} else {
			v.layoutNodeAt(ch, insets.Left, insets.Top, aw, ah, cfw, cfh, markPos, rtl)
		}
		cr := v.box(ch).Rect
		if (alignBox && !markPos) || hugFillW || hugFillH {
			v.layoutChildScratch = append(v.layoutChildScratch, layoutChildItem{id: ch, x: cr[0], y: cr[1], frozen: !markPos})
		}
		maxR = max(maxR, cr[0]+cr[2])
		if !(hugFillW && !hugFillH) {
			maxB = max(maxB, cr[1]+cr[3])
			if firstBase < 0 {
				if cb := v.nodeBaseline(ch); cb > 0 {
					firstBase = cr[1] + cb
				}
			}
		}
	}

	contentW = maxR + insets.Right
	if !wFixed {
		*w = min(max(contentW, minW), maxW)
	}
	if needFillPass2 && !wFixed {
		finInnerW := max(*w-insets.Left-insets.Right, 0)
		boxItems := v.layoutChildScratch[scratchBase:]
		for i := range boxItems {
			ch := boxItems[i].id
			fillW := !scrollH && v.effectiveAxis(ch, 0).Kind() == SizeFill
			fillH := !scrollV && v.effectiveAxis(ch, 1).Kind() == SizeFill
			if !fillW || fillH {
				continue
			}
			mayShiftAlign := false
			if boxItems[i].frozen {
				axV := crossAl
				if cst := v.sty(ch); cst.HasAlignSelf {
					axV = resolveAlign(cst.AlignSelf, crossAl)
				}
				mayShiftAlign = axV != AlignStart
			}
			if v.deferClipActive && (mayShiftAlign || insets.Top != 0 || insets.Left != 0) {
				prev := v.saveDeferWindow()
				if mayShiftAlign {
					v.deferClipActive = false
				} else {
					v.shiftDeferWindow(insets.Left, insets.Top)
				}
				v.layoutNodeAt(ch, insets.Left, insets.Top, finInnerW, childInnerH, true, false, !boxItems[i].frozen, rtl)
				v.restoreDeferWindow(prev)
			} else {
				v.layoutNodeAt(ch, insets.Left, insets.Top, finInnerW, childInnerH, true, false, !boxItems[i].frozen, rtl)
			}
			cr := v.box(ch).Rect
			maxR = max(maxR, cr[0]+cr[2])
			maxB = max(maxB, cr[1]+cr[3])
			if firstBase < 0 {
				if cb := v.nodeBaseline(ch); cb > 0 {
					firstBase = cr[1] + cb
				}
			}
		}
	}

	contentW, contentH = maxR+insets.Right, maxB+insets.Bottom
	if !wFixed {
		*w = contentW
	}
	if !hFixed {
		*h = contentH
	}
	*w, *h = clampConstraintSize(*w, *h, minW, maxW, minH, maxH, aspect, wFixed, hFixed)

	if alignBox || needFillPass2 {
		finInnerW, finInnerH := max(*w-insets.Left-insets.Right, 0), max(*h-insets.Top-insets.Bottom, 0)
		boxItems := v.layoutChildScratch[scratchBase:]
		if alignBox {
			firstBase = -1
		}
		for i := range boxItems {
			ch := boxItems[i].id
			fillW, fillH := !scrollH && v.effectiveAxis(ch, 0).Kind() == SizeFill, !scrollV && v.effectiveAxis(ch, 1).Kind() == SizeFill
			needSecond := (!hFixed && fillH) || (!wFixed && fillW && v.box(ch).Rect[2] != finInnerW)
			if needSecond {
				mayShiftAlign := false
				if boxItems[i].frozen {
					axH, axV := mainAl, crossAl
					if cst := v.sty(ch); cst.HasAlignSelf {
						axH, axV = resolveAlign(cst.AlignSelf, mainAl), resolveAlign(cst.AlignSelf, crossAl)
					}
					axH = flipRTLAlign(axH, rtl)
					mayShiftAlign = (!fillW && axH != AlignStart) || (!fillH && axV != AlignStart)
				}
				if v.deferClipActive && (mayShiftAlign || insets.Top != 0 || insets.Left != 0) {
					prev := v.saveDeferWindow()
					if mayShiftAlign {
						v.deferClipActive = false
					} else {
						v.shiftDeferWindow(insets.Left, insets.Top)
					}
					v.layoutNodeAt(ch, insets.Left, insets.Top, finInnerW, finInnerH, fillW, fillH, !boxItems[i].frozen, rtl)
					v.restoreDeferWindow(prev)
				} else {
					v.layoutNodeAt(ch, insets.Left, insets.Top, finInnerW, finInnerH, fillW, fillH, !boxItems[i].frozen, rtl)
				}
			}
			if boxItems[i].frozen {
				axH, axV := mainAl, crossAl
				if cst := v.sty(ch); cst.HasAlignSelf {
					axH, axV = resolveAlign(cst.AlignSelf, mainAl), resolveAlign(cst.AlignSelf, crossAl)
				}
				cr := &v.box(ch).Rect
				cr[0] = insets.Left + crossAlignOffset(flipRTLAlign(axH, rtl), cr[2], finInnerW)
				cr[1] = insets.Top + crossAlignOffset(axV, cr[3], finInnerH)
			}
			if firstBase < 0 {
				if cb := v.nodeBaseline(ch); cb > 0 {
					firstBase = v.box(ch).Rect[1] + cb
				}
			}
		}
		v.layoutChildScratch = v.layoutChildScratch[:scratchBase]
	}
	if firstBase >= 0 {
		baseline = firstBase
	}
	v.setNodeRectLayout(id, x, y, *w, *h)
	return contentW, contentH, baseline, hasFloat
}

func (v *Root) nodeBaseline(id NodeID) float32 {
	if id == 0 || int(id) >= v.nodeLen() {
		return 0
	}
	return v.box(id).Baseline
}

func (v *Root) isEffectiveFloat(id NodeID) bool {
	if id == 0 || int(id) >= v.nodeLen() {
		return false
	}
	hdr := v.hdr(id)
	if hdr.Flags&nodeFlagFloat != 0 {
		return true
	}
	return hdr.Kind == nodeScope && hdr.FirstChild != 0 && v.isScopeAllFloat(id)
}

func (v *Root) isScopeAllFloat(id NodeID) bool {
	hasFloatChild := false
	for ch := v.hdr(id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			continue
		}
		if !v.isEffectiveFloat(ch) {
			return false
		}
		hasFloatChild = true
	}
	return hasFloatChild
}

func (v *Root) isTransparentEmptyScope(id NodeID) bool {
	if id == 0 || int(id) >= v.nodeLen() {
		return false
	}
	hdr, st := v.hdr(id), v.sty(id)
	if hdr.Kind != nodeScope || hdr.Flags&nodeFlagCollapsed != 0 ||
		(hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) && v.scopes[hdr.OwnedScope].forDeferred) ||
		st.W.Kind() != SizeAuto || st.H.Kind() != SizeAuto ||
		st.Pad != (Edge{}) || v.vis(id).HasBorder || hasSizeLimits(st) ||
		st.HasScroll || st.HasCustom || st.HasOnLayout ||
		hdr.Flags&(nodeFlagPortal|nodeFlagAnchor|nodeFlagFloat) != 0 {
		return false
	}
	for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if v.hdr(ch).Flags&nodeFlagCollapsed == 0 && !v.isTransparentEmptyScope(ch) {
			return false
		}
	}
	return true
}

func (v *Root) scopeHasMultipleFlowChildren(id NodeID) bool {
	seen := 0
	for ch := v.hdr(id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isEffectiveFloat(ch) || v.isTransparentEmptyScope(ch) {
			continue
		}
		seen++
		if seen >= 2 {
			return true
		}
	}
	return false
}

// effectiveScopeLayout returns the layout kind, gaps, and cross alignment for id.
// A multi-child nodeScope inside a Row/Col inherits the enclosing linear container's
// direction, matching gap, and cross alignment while keeping its own relayout boundary.
func (v *Root) effectiveScopeLayout(id NodeID, hdr *nodeHeader, st *layoutStyle) (lk nodeKind, gapCol, gapRow float32, crossAl Align) {
	lk = hdr.layoutKind()
	gapCol, gapRow, crossAl = st.GapCol, st.GapRow, st.CrossAlign
	if lk != nodeScope || st.HasCustom || id == v.rootNode || !v.scopeHasMultipleFlowChildren(id) {
		return lk, gapCol, gapRow, crossAl
	}
	for p := hdr.Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		ph, pst := v.hdr(p), v.sty(p)
		if pst.HasCustom {
			return lk, gapCol, gapRow, crossAl
		}
		pk := ph.layoutKind()
		if pk == nodeRow || pk == nodeCol {
			lk = pk
			if pk == nodeRow && gapCol == 0 {
				gapCol = pst.GapCol
			} else if pk == nodeCol && gapRow == 0 {
				gapRow = pst.GapRow
			}
			if crossAl == AlignAuto {
				crossAl = pst.CrossAlign
			}
			return lk, gapCol, gapRow, crossAl
		}
		if pk != nodeScope || p == v.rootNode {
			return lk, gapCol, gapRow, crossAl
		}
	}
	return lk, gapCol, gapRow, crossAl
}

func (v *Root) invalidateChildScopeCaches(id NodeID) {
	for ch := v.hdr(id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		chHdr := v.hdr(ch)
		if chHdr.Kind != nodeScope {
			continue
		}
		if chHdr.Flags&nodeFlagDeferredLayout == 0 {
			c := v.cache(ch)
			c.flags, c.arrFlags = 0, 0
			chHdr.Dirty |= nodeDirtyCacheCleared
		}
		if chHdr.FirstChild != 0 {
			v.invalidateChildScopeCaches(ch)
		}
	}
}

func (v *Root) effectiveAxis(id NodeID, axis int) Size {
	st := v.sty(id)
	sz := st.W
	if axis == 1 {
		sz = st.H
	}
	if sz.Kind() != SizeAuto || v.hdr(id).Kind != nodeScope {
		return sz
	}
	return v.effectiveAxisSlow(id, axis)
}

func (v *Root) effectiveAxisSlow(cur NodeID, axis int) Size {
	for cur != 0 {
		st, hdr := v.sty(cur), v.hdr(cur)
		if hdr.Kind == nodeScope && hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) {
			if ss := &v.scopes[hdr.OwnedScope]; ss.forDeferred && ss.forList != nil {
				mainAxis := 1
				if ss.forList.horizontal {
					mainAxis = 0
				}
				if axis == mainAxis {
					return Px(ss.forList.itemExtent(int(ss.forIdx)))
				}
				return ss.forList.deferCross
			}
		}
		sz := st.W
		if axis == 1 {
			sz = st.H
		}
		if sz.Kind() != SizeAuto || hdr.Kind != nodeScope || hdr.FirstChild == 0 {
			return sz
		}
		var sole NodeID
		multi := false
		for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isEffectiveFloat(ch) || v.isTransparentEmptyScope(ch) {
				continue
			}
			if sole == 0 {
				sole = ch
				continue
			}
			if !multi && v.effectiveAxis(sole, axis).Kind() != SizeFill {
				return sz
			}
			if v.effectiveAxis(ch, axis).Kind() != SizeFill {
				return sz
			}
			multi = true
		}
		if sole == 0 {
			return sz
		}
		if multi {
			return Fill
		}
		cur = sole
	}
	return Auto
}

func (v *Root) effectiveShrinkWeight(id NodeID, horizontal bool) float32 {
	st := v.sty(id)
	if st.HasShrink {
		return max(st.Shrink, 0)
	}
	if horizontal && v.hdr(id).Kind == nodeText {
		if tx := v.nodeText(id); tx != nil && (tx.opts.Truncate != TruncateNone || (tx.opts.MaxLines > 0 && (tx.opts.Ellipsis != "" || tx.opts.NoWrap))) {
			return 1
		}
	}
	return 0
}

func resolveAxis(sz Size, avail float32, forceFill bool) float32 {
	switch sz.Kind() {
	case SizeFixed:
		return max(sz.Value(), 0)
	case SizePercent:
		if avail >= layoutUnbounded {
			return 0
		}
		return max(avail*sz.Value(), 0)
	case SizeFill:
		return max(avail, 0)
	case SizeHug, SizeAuto:
		if forceFill {
			return max(avail, 0)
		}
	}
	return 0
}
