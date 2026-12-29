package ui

import "math"

func axisIndices(horizontal bool) (mainIdx, crossIdx int) {
	if horizontal {
		return 0, 1
	}
	return 1, 0
}

func axisSplit(horizontal bool, a, b float32) (float32, float32) {
	if horizontal {
		return a, b
	}
	return b, a
}

func axisGap(st *layoutStyle, horizontal bool) float32 {
	if horizontal {
		return st.GapCol
	}
	return st.GapRow
}

func axisSizeStyle(st *layoutStyle, axisIdx int) Size {
	if axisIdx == 0 {
		return st.W
	}
	return st.H
}

func (v *Root) deferAxisWindow(horizontal bool) (float32, float32) {
	if horizontal {
		return v.deferWinLeft, v.deferWinRight
	}
	return v.deferWinTop, v.deferWinBot
}

func (v *Root) clearDeferredLayoutFlag(ch NodeID) {
	chHdr := v.hdr(ch)
	if chHdr.Flags&nodeFlagDeferredLayout != 0 {
		chHdr.Flags &^= nodeFlagDeferredLayout
		chHdr.Dirty |= nodeDirtyLayout | nodeDirtyEmitSelf
		v.propagateEmitDirtyUp(ch)
		v.orderEmitDirty = true
	}
}

func (v *Root) axisSizeLimits(ch NodeID, horizontal bool, availMain, availCross float32) (mMin, mMax, cMin, cMax, aspect float32, hasExtra bool) {
	mMax, cMax = math.MaxFloat32, math.MaxFloat32
	if !hasSizeLimits(v.sty(ch)) {
		return 0, mMax, 0, cMax, 0, false
	}
	limW, limH := axisSplit(horizontal, availMain, availCross)
	minW, maxW, minH, maxH, aspect := v.sizeLimits(ch, limW, limH)
	mMin, cMin = axisSplit(horizontal, minW, minH)
	mMax, cMax = axisSplit(horizontal, maxW, maxH)
	return mMin, mMax, cMin, cMax, aspect, true
}

func aspectMainSize(crossAxis Size, horizontal, crossFill, hugCross bool, availCross, mMin, mMax, cMin, cMax, aspect float32) (float32, bool) {
	if aspect <= 0 {
		return 0, false
	}
	var cv float32
	switch {
	case crossAxis.Kind() == SizeFixed || (crossAxis.Kind() == SizePercent && availCross < layoutUnbounded):
		cv = resolveAxis(crossAxis, availCross, false)
	case crossFill && !hugCross && availCross < layoutUnbounded:
		cv = max(availCross, 0)
	default:
		return 0, false
	}
	cv = min(max(cv, cMin), cMax)
	if horizontal {
		return min(max(cv*aspect, mMin), mMax), true
	}
	return min(max(cv/aspect, mMin), mMax), true
}

func resolveLinearMainSize(mainAxis, crossAxis Size, horizontal, crossFill, hugCross bool, availMain, availCross, mMin, mMax, cMin, cMax, aspect float32) (mainSz float32, fillMain bool) {
	if mainAxis.Kind() == SizeFixed || (mainAxis.Kind() == SizePercent && availMain < layoutUnbounded) {
		return min(max(resolveAxis(mainAxis, availMain, false), mMin), mMax), true
	}
	if mainAxis.Kind() == SizeFill {
		return 0, false
	}
	if ams, ok := aspectMainSize(crossAxis, horizontal, crossFill, hugCross, availCross, mMin, mMax, cMin, cMax, aspect); ok {
		return ams, true
	}
	return availMain, false
}

func linearCrossParams(crossAxis Size, ca Align, hugCross bool, availCross float32) (wantStretch, crossFill bool, pass1CrossAvail float32) {
	wantStretch = crossAxis.Kind() == SizeFill || (ca == AlignStretch && crossAxis.Kind() == SizeAuto)
	crossFill = !hugCross && wantStretch
	pass1CrossAvail = availCross
	if hugCross && crossAxis.Kind() == SizeFill {
		pass1CrossAvail = 0
	}
	return wantStretch, crossFill, pass1CrossAvail
}

func (v *Root) layoutAxisChild(ch NodeID, horizontal bool, mainPos, crossPos, mainAvail, crossAvail float32, fillMain, fillCross, markPos, rtl bool) {
	x, y := axisSplit(horizontal, mainPos, crossPos)
	aw, ah := axisSplit(horizontal, mainAvail, crossAvail)
	fw, fh := fillCross, fillMain
	if horizontal {
		fw, fh = fillMain, fillCross
	}
	if v.deferClipActive {
		prev := v.saveDeferWindow()
		v.shiftDeferWindow(x, y)
		v.layoutNodeAt(ch, x, y, aw, ah, fw, fh, markPos, rtl)
		v.restoreDeferWindow(prev)
		return
	}
	v.layoutNodeAt(ch, x, y, aw, ah, fw, fh, markPos, rtl)
}

func (v *Root) unwrapDeferTarget(ch NodeID) bool {
	cur := ch
	for {
		hdr, st := v.hdr(cur), v.sty(cur)
		if hdr.Flags&(nodeFlagAnchor|nodeFlagPortal|nodeFlagFloat|nodeFlagCollapsed) != 0 || hdr.SparseMask&sparseSticky != 0 || v.hasStickyInSubtree(cur) || hasSizeLimits(st) || st.HasOnLayout || v.vis(cur).HasTransform {
			return false
		}
		if hdr.Kind != nodeScope {
			return true
		}
		if hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) && v.scopes[hdr.OwnedScope].forDeferred {
			return true
		}
		if hdr.FirstChild == 0 || v.hdr(hdr.FirstChild).NextSibling != 0 {
			return false
		}
		cur = hdr.FirstChild
	}
}

func (v *Root) markSubtreeDeferredUp(ch NodeID) {
	for p := v.hdr(ch).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
		ph := v.hdr(p)
		if ph.Flags&nodeFlagSubtreeDeferred != 0 {
			break
		}
		ph.Flags |= nodeFlagSubtreeDeferred
		if p == v.deferScrollNode {
			break
		}
	}
}

func (v *Root) deferLinearItem(ch NodeID, horizontal bool, mainPos, crossPos, cMain, cCross float32) {
	chHdr := v.hdr(ch)
	wasDeferred := chHdr.Flags&nodeFlagDeferredLayout != 0
	x, y := axisSplit(horizontal, mainPos, crossPos)
	w, h := axisSplit(horizontal, cMain, cCross)
	v.setNodeRectLayout(ch, x, y, w, h)
	box := v.box(ch)
	box.ContentW, box.ContentH, box.Baseline = w, h, 0
	chHdr.Flags |= nodeFlagDeferredLayout
	chHdr.Dirty &^= nodeDirtyLayout | nodeDirtySubtreeLayout | nodeDirtyCacheCleared
	v.markSubtreeDeferredUp(ch)
	if !wasDeferred && chHdr.Flags&nodeFlagEmitted != 0 {
		v.propagateEmitDirtyUp(ch)
		v.orderEmitDirty = true
	}
	if v.deferScrollNode != 0 {
		if sn := v.scrolls[v.deferScrollNode]; sn != nil {
			sn.hasDeferred = true
			v.hasDeferredScroll.Store(true)
		}
	}
}

func (v *Root) tryDeferLinearChild(ch NodeID, horizontal, hugCross, crossFill bool, mainAxis, crossAxis Size, pos, startCross, availCross, cMain, cMin, cMax float32, markPos bool) (bool, float32) {
	if !v.deferClipActive || hugCross || (mainAxis.Kind() != SizeFixed && mainAxis.Kind() != SizePercent) {
		return false, 0
	}
	var cCross float32
	if crossAxis.Kind() == SizeFixed || crossAxis.Kind() == SizePercent {
		cCross = resolveAxis(crossAxis, availCross, false)
	} else if crossFill {
		cCross = availCross
	} else {
		return false, 0
	}
	if cCross = min(max(cCross, cMin), cMax); !v.unwrapDeferTarget(ch) {
		return false, 0
	}
	winStart, winEnd := v.deferAxisWindow(horizontal)
	if pos+cMain < winStart || pos > winEnd {
		v.deferLinearItem(ch, horizontal, pos, startCross, cMain, cCross)
		return true, cCross
	}
	v.clearDeferredLayoutFlag(ch)
	return false, 0
}

func (v *Root) linearChildAxes(ch NodeID, horizontal bool) (mainAxis, crossAxis Size) {
	mainIdx, crossIdx := axisIndices(horizontal)
	return v.effectiveAxis(ch, mainIdx), v.effectiveAxis(ch, crossIdx)
}

func (v *Root) layoutLinear(parent NodeID, horizontal, rtl bool, insets Edge, innerW, innerH, minInnerW, minInnerH, shrinkMain float32, hugW, hugH bool, gap float32, crossAl Align) (usedMain, maxCross, outBaseline float32, hasFloat bool) {
	hdr, st := v.hdr(parent), v.sty(parent)
	availMain, availCross := axisSplit(horizontal, innerW, innerH)
	minMain, minCross := axisSplit(horizontal, minInnerW, minInnerH)
	hugMain, hugCross := hugH, hugW
	if horizontal {
		hugMain, hugCross = hugW, hugH
	}
	startMain, startCross := axisSplit(horizontal, insets.Left, insets.Top)
	mainAl := resolveAlign(st.MainAlign, AlignStart)
	crossAl = resolveAlign(crossAl, AlignStart)

	if hugMain {
		return v.layoutLinearHugMain(parent, horizontal, rtl, insets, innerW, innerH, availMain, availCross, minMain, minCross, shrinkMain, hugCross, gap, mainAl, crossAl)
	}

	startCh := hdr.FirstChild
	var prefixVis int
	prefixPos := startMain
	tailStartMain, tailAvailMain := startMain, availMain

	// Single-pass fast path: LTR, AlignStart main, AlignStart (or fixed-cross AlignStretch), no flex/limits/shrink/non-leaf-hug.
	if !rtl && mainAl == AlignStart && (crossAl == AlignStart || (!hugCross && crossAl == AlignStretch)) {
		for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			chHdr, chSt := v.hdr(ch), v.sty(ch)
			if fl := v.activeForListAt(parent, ch); fl != nil && fl.horizontal == horizontal && !hugCross {
				var lastCh NodeID
				var addedVis int
				var flHasFloat bool
				prefixPos, maxCross, outBaseline, lastCh, addedVis, flHasFloat = v.layoutForListLinear(fl, parent, horizontal, rtl, prefixPos, startCross, availMain, availCross, hugCross, gap, crossAl, prefixVis, maxCross, outBaseline)
				prefixVis += addedVis
				if flHasFloat {
					hasFloat = true
				}
				startCh = v.hdr(lastCh).NextSibling
				ch = lastCh
				continue
			}
			if chHdr.Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
				v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, false)
				continue
			}
			if v.isEffectiveFloat(ch) {
				hasFloat = true
				continue
			}
			ca := crossAl
			if chSt.HasAlignSelf {
				selfAl := resolveAlign(chSt.AlignSelf, crossAl)
				if selfAl != AlignStart && (hugCross || selfAl != AlignStretch) {
					break
				}
				ca = selfAl
			}
			if hasSizeLimits(chSt) || v.effectiveShrinkWeight(ch, horizontal) > 0 {
				break
			}
			mainAxis, crossAxis := v.linearChildAxes(ch, horizontal)
			if mainAxis.Kind() == SizeFill || (hugCross && crossAxis.Kind() == SizeFill) {
				break
			}
			fixedMain := mainAxis.Kind() == SizeFixed || mainAxis.Kind() == SizePercent
			if !fixedMain && (chHdr.FirstChild != 0 || chHdr.Kind == nodeScope) {
				break
			}
			if prefixVis > 0 {
				prefixPos += gap
			}
			crossFill := crossAxis.Kind() == SizeFill || (ca == AlignStretch && crossAxis.Kind() == SizeAuto)
			mainArg := availMain
			if fixedMain {
				mainArg = resolveAxis(mainAxis, availMain, false)
			}
			cMain, cCross := mainArg, float32(0)
			if deferred, dc := v.tryDeferLinearChild(ch, horizontal, hugCross, crossFill, mainAxis, crossAxis, prefixPos, startCross, availCross, mainArg, 0, math.MaxFloat32, true); deferred {
				cCross = dc
			} else {
				v.layoutAxisChild(ch, horizontal, prefixPos, startCross, mainArg, availCross, fixedMain, crossFill, true, false)
				cr := v.box(ch).Rect
				cMain, cCross = axisSplit(horizontal, cr[2], cr[3])
				if prefixVis == 0 {
					if rawBase := v.nodeBaseline(ch); rawBase > 0 {
						outBaseline = cr[1] + rawBase
					}
				}
			}
			maxCross = max(maxCross, cCross)
			prefixPos += cMain
			prefixVis++
			startCh = v.hdr(ch).NextSibling
		}
		if startCh == 0 {
			return prefixPos - startMain, maxCross, outBaseline, hasFloat
		}
		startCh = hdr.FirstChild
		prefixVis = 0
		tailStartMain = startMain
		tailAvailMain = availMain
		maxCross = 0
		outBaseline = 0
		hasFloat = false
	} else if !rtl && hdr.FirstChild == 0 {
		return 0, 0, 0, false
	}

	baseIdx := len(v.layoutChildScratch)
	var fixedSum, nonFlexSum, totalFlex float32
	hasShrink := false

	for ch := startCh; ch != 0; ch = v.hdr(ch).NextSibling {
		chHdr, chSt := v.hdr(ch), v.sty(ch)
		if chHdr.Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			continue
		}
		if v.isEffectiveFloat(ch) {
			hasFloat = true
			continue
		}
		mainAxis, crossAxis := v.linearChildAxes(ch, horizontal)
		mMin, mMax, cMin, cMax, cAspect, _ := v.axisSizeLimits(ch, horizontal, availMain, availCross)

		it := layoutChildItem{
			id: ch, mainMin: mMin, mainMax: mMax, crossMin: cMin, crossMax: cMax,
			shrinkW: v.effectiveShrinkWeight(ch, horizontal),
		}
		switch mainAxis.Kind() {
		case SizeFill:
			it.flexW = mainAxis.Value()
			if it.shrinkW == 0 {
				it.shrinkW = mainAxis.Value()
			}
			it.mainSize = mMin
			totalFlex += it.flexW
		case SizeFixed, SizePercent:
			it.mainSize = min(max(resolveAxis(mainAxis, availMain, false), mMin), mMax)
			nonFlexSum += it.mainSize
		default:
			ca := crossAl
			if chSt.HasAlignSelf {
				ca = resolveAlign(chSt.AlignSelf, crossAl)
			}
			_, crossFill, _ := linearCrossParams(crossAxis, ca, hugCross, availCross)
			if chHdr.FirstChild == 0 && !chSt.HasCustom && chHdr.Kind != nodeText && chHdr.Kind != nodeScope &&
				chSt.Pad == (Edge{}) && !v.vis(ch).HasBorder && cAspect <= 0 {
				it.mainSize = mMin
			} else {
				mw, mh, _ := v.measureNode(ch, innerW, innerH, !horizontal && crossFill, horizontal && crossFill, rtl)
				ms, _ := axisSplit(horizontal, mw, mh)
				it.mainSize = min(max(ms, mMin), mMax)
			}
			if ams, ok := aspectMainSize(crossAxis, horizontal, crossFill, hugCross, availCross, mMin, mMax, cMin, cMax, cAspect); ok {
				it.mainSize = ams
			}
			nonFlexSum += it.mainSize
		}
		fixedSum += it.mainSize
		if it.shrinkW > 0 {
			hasShrink = true
		}
		v.layoutChildScratch = append(v.layoutChildScratch, it)
	}

	items := v.layoutChildScratch[baseIdx:]
	if len(items) == 0 {
		v.layoutChildScratch = v.layoutChildScratch[:baseIdx]
		return 0, 0, 0, hasFloat
	}

	totalGaps := float32(0)
	if len(items) > 1 && gap > 0 {
		totalGaps = gap * float32(len(items)-1)
	}

	// Freeze-and-redistribute flex loop for surplus (Fill) and deficit (Shrink) clamping.
	rem := tailAvailMain - fixedSum - totalGaps
	if totalFlex > 0 && rem > 1e-4 {
		distributeFlexProportional(items, tailAvailMain-nonFlexSum-totalGaps)
	} else if hasShrink && rem < -1e-4 {
		distributeFlexClamp(items, -rem, false)
	}

	var maxAscentBase, maxDescentBase float32
	hasBaselineChild := false
	needPass3 := rtl || mainAl != AlignStart || (crossAl != AlignStart && (hugCross || crossAl != AlignStretch))
	pos := tailStartMain
	for i := range items {
		it := &items[i]
		if i > 0 {
			pos += gap
		}
		chSt := v.sty(it.id)
		ca := crossAl
		if chSt.HasAlignSelf {
			ca = resolveAlign(chSt.AlignSelf, crossAl)
			if ca != AlignStart && (hugCross || ca != AlignStretch) {
				needPass3 = true
			}
		}
		mainAxis, crossAxis := v.linearChildAxes(it.id, horizontal)
		wantCrossStretch, crossFill, pass1CrossAvail := linearCrossParams(crossAxis, ca, hugCross, availCross)
		if hugCross && wantCrossStretch {
			needPass3 = true
		}
		prevRect := v.box(it.id).Rect
		provisionalPos := rtl || mainAl != AlignStart
		deferred := false
		if chSt.Aspect == 0 && !provisionalPos {
			deferred, _ = v.tryDeferLinearChild(it.id, horizontal, hugCross, crossFill, mainAxis, crossAxis, pos, startCross, availCross, it.mainSize, it.crossMin, it.crossMax, !needPass3)
		}
		if !deferred {
			if provisionalPos && v.deferClipActive {
				prevDef := v.saveDeferWindow()
				v.deferClipActive = false
				v.layoutAxisChild(it.id, horizontal, pos, startCross, it.mainSize, pass1CrossAvail, true, crossFill, !needPass3, rtl)
				v.restoreDeferWindow(prevDef)
			} else {
				v.layoutAxisChild(it.id, horizontal, pos, startCross, it.mainSize, pass1CrossAvail, true, crossFill, !needPass3, rtl)
			}
		}

		cr := v.box(it.id).Rect
		var rawBase float32
		if (horizontal && ca == AlignBaseline) || (prefixVis == 0 && i == 0) {
			rawBase = v.nodeBaseline(it.id)
		}
		if horizontal {
			it.mainSize, it.crossSz, it.baseline = cr[2], cr[3], rawBase
			if it.baseline <= 0 {
				it.baseline = cr[3]
			}
		} else {
			it.mainSize, it.crossSz, it.baseline = cr[3], cr[2], rawBase
		}
		if horizontal && ca == AlignBaseline {
			hasBaselineChild, needPass3 = true, true
			maxAscentBase = max(maxAscentBase, it.baseline)
			maxDescentBase = max(maxDescentBase, it.crossSz-it.baseline)
		} else {
			maxCross = max(maxCross, it.crossSz)
		}
		if prefixVis == 0 && i == 0 && !hasBaselineChild && rawBase > 0 {
			outBaseline = cr[1] + rawBase
		}
		it.x, it.y = prevRect[0], prevRect[1]
		it.frozen = prevRect[2] != cr[2] || prevRect[3] != cr[3]
		pos += it.mainSize
	}

	if hasBaselineChild {
		maxCross = max(maxCross, maxAscentBase+maxDescentBase)
		outBaseline = insets.Top + maxAscentBase
	}
	usedMain = pos - startMain
	if !needPass3 {
		v.layoutChildScratch = v.layoutChildScratch[:baseIdx]
		return usedMain, maxCross, outBaseline, hasFloat
	}
	finalCross := maxCross
	if hugCross {
		finalCross = max(maxCross, minCross)
	}
	leadExtra, stepExtra := justifyDistribution(mainAl, max(availMain-usedMain, 0), prefixVis+len(items))
	outBaseline = v.finalizeLinearFixup(items, insets, horizontal, rtl, hugCross, availCross, finalCross, gap, tailStartMain, leadExtra, stepExtra, availMain, startCross, crossAl, maxAscentBase, hasBaselineChild, prefixVis == 0, outBaseline)
	v.layoutChildScratch = v.layoutChildScratch[:baseIdx]
	return usedMain, maxCross, outBaseline, hasFloat
}

func (v *Root) finalizeLinearFixup(
	items []layoutChildItem, insets Edge, horizontal, rtl, hugCross bool,
	availCross, maxCross, gap, startMain, leadExtra, stepExtra, rtlExtent, startCross float32,
	crossAl Align, maxAscentBase float32, hasBaselineChild, checkFirstBaseline bool, outBaseline float32,
) float32 {
	finalCrossAvail := availCross
	if hugCross {
		finalCrossAvail = maxCross
	}
	curMain := startMain + leadExtra
	prevPlaced := false
	for i := range items {
		it := &items[i]
		if it.id == 0 {
			// O(1) virtualized forList span marker: advance curMain to end of list.
			curMain = it.mainSize
			prevPlaced = true
			continue
		}
		if it.keepMain {
			itemMain, _ := axisSplit(horizontal, it.x, it.y)
			ca := crossAl
			if v.sty(it.id).HasAlignSelf {
				ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
			}
			ca = flipRTLAlign(ca, rtl && !horizontal)
			_, crossAxis := v.linearChildAxes(it.id, horizontal)
			wantCrossStretch := hugCross && finalCrossAvail > 0 &&
				(crossAxis.Kind() == SizeFill || (ca == AlignStretch && crossAxis.Kind() == SizeAuto)) &&
				it.crossSz != finalCrossAvail
			effCross := it.crossSz
			if wantCrossStretch {
				effCross = finalCrossAvail
			}
			var crossOff float32
			if horizontal && ca == AlignBaseline {
				crossOff = maxAscentBase - it.baseline
			} else {
				crossOff = crossAlignOffset(ca, effCross, finalCrossAvail)
			}
			px, py := axisSplit(horizontal, itemMain, startCross+crossOff)
			if wantCrossStretch {
				v.layoutAxisChild(it.id, horizontal, itemMain, startCross+crossOff, it.mainSize, finalCrossAvail, true, true, true, rtl)
			}
			v.box(it.id).Rect[0], v.box(it.id).Rect[1] = px, py
			if checkFirstBaseline && i == 0 && !hasBaselineChild {
				if b0 := v.nodeBaseline(it.id); b0 > 0 {
					outBaseline = py + b0
				}
			}
			continue
		}
		if prevPlaced {
			curMain += gap + stepExtra
		}
		ca := crossAl
		if v.sty(it.id).HasAlignSelf {
			ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
		}
		ca = flipRTLAlign(ca, rtl && !horizontal)

		_, crossAxis := v.linearChildAxes(it.id, horizontal)
		wantCrossStretch := hugCross && finalCrossAvail > 0 &&
			(crossAxis.Kind() == SizeFill || (ca == AlignStretch && crossAxis.Kind() == SizeAuto)) &&
			it.crossSz != finalCrossAvail
		effCross := it.crossSz
		if wantCrossStretch {
			effCross = finalCrossAvail
		}
		var crossOff float32
		if horizontal && ca == AlignBaseline {
			crossOff = maxAscentBase - it.baseline
		} else {
			crossOff = crossAlignOffset(ca, effCross, finalCrossAvail)
		}

		px, py := axisSplit(horizontal, curMain, startCross+crossOff)
		if horizontal && rtl {
			px = insets.Left + (rtlExtent - (curMain - insets.Left + it.mainSize))
		}
		if wantCrossStretch {
			finalMainPos, finalCrossPos := axisSplit(horizontal, px, py)
			v.layoutAxisChild(it.id, horizontal, finalMainPos, finalCrossPos, it.mainSize, finalCrossAvail, true, true, true, rtl)
		}
		v.box(it.id).Rect[0], v.box(it.id).Rect[1] = px, py
		if checkFirstBaseline && i == 0 && !hasBaselineChild {
			if b0 := v.nodeBaseline(it.id); b0 > 0 {
				outBaseline = py + b0
			}
		}
		curMain += it.mainSize
		prevPlaced = true
	}
	return outBaseline
}

func (v *Root) layoutLinearHugMain(parent NodeID, horizontal, rtl bool, insets Edge, innerW, innerH, availMain, availCross, minMain, minCross, shrinkMain float32, hugCross bool, gap float32, mainAl, crossAl Align) (usedMain, maxCross, outBaseline float32, hasFloat bool) {
	hdr := v.hdr(parent)
	startMain, startCross := axisSplit(horizontal, insets.Left, insets.Top)
	_, crossIdx := axisIndices(horizontal)
	needFixup := rtl || (mainAl != AlignStart && minMain > 0) || (crossAl != AlignStart && (hugCross || (horizontal && crossAl == AlignBaseline)))
	baseIdx := len(v.layoutChildScratch)
	var maxAscentBase, maxDescentBase float32
	hasBaselineChild := false
	hasMainFlex := false
	hasMainShrink := false
	// shrinkMain is > 0 only when the hugging main axis has a real finite upper
	// bound (horizontal availMain capped by MaxW, or vertical explicit MaxH),
	// excluding Pass-1 zero sentinels, unbounded scroll axes, and ancestor heights
	// on auto-height columns.
	canShrinkMain := shrinkMain > 0 && shrinkMain < scrollUnbounded*0.5
	pos := startMain
	visCount := 0

	for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		chHdr, chSt := v.hdr(ch), v.sty(ch)
		if fl := v.activeForListAt(parent, ch); fl != nil && fl.horizontal == horizontal && !rtl && (!hugCross || crossAl == AlignStart) && !needFixup {
			var lastCh NodeID
			var addedVis int
			var flHasFloat bool
			pos, maxCross, outBaseline, lastCh, addedVis, flHasFloat = v.layoutForListLinear(fl, parent, horizontal, rtl, pos, startCross, availMain, availCross, hugCross, gap, crossAl, visCount, maxCross, outBaseline)
			visCount += addedVis
			if flHasFloat {
				hasFloat = true
			}
			ch = lastCh
			continue
		}
		if chHdr.Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			continue
		}
		if v.isEffectiveFloat(ch) {
			hasFloat = true
			continue
		}
		if visCount > 0 {
			pos += gap
		}

		mainAxis, crossAxis := v.linearChildAxes(ch, horizontal)
		isMainFlex := mainAxis.Kind() == SizeFill && minMain > 0
		if isMainFlex {
			hasMainFlex = true
		}
		shrinkW := v.effectiveShrinkWeight(ch, horizontal)
		isMainShrink := canShrinkMain && shrinkW > 0
		if isMainShrink {
			hasMainShrink = true
		}
		ca := crossAl
		if chSt.HasAlignSelf {
			ca = resolveAlign(chSt.AlignSelf, crossAl)
		}
		wantCrossStretch, crossFill, pass1CrossAvail := linearCrossParams(crossAxis, ca, hugCross, availCross)
		if !needFixup && (isMainFlex || isMainShrink || (ca != AlignStart && (hugCross || (horizontal && ca == AlignBaseline))) || (hugCross && wantCrossStretch)) {
			needFixup = true
			for prev := v.hdr(parent).FirstChild; prev != ch; prev = v.hdr(prev).NextSibling {
				if fl := v.activeForListAt(parent, prev); fl != nil && fl.horizontal == horizontal {
					if fl.realizedLo <= fl.realizedHi {
						for k := int(fl.realizedLo); k <= int(fl.realizedHi); k++ {
							if fl.isSkipped(k) {
								continue
							}
							fid := fl.nodes[k]
							pr := v.box(fid).Rect
							pMain, pCross := axisSplit(horizontal, pr[2], pr[3])
							pb := v.nodeBaseline(fid)
							if horizontal && pb <= 0 {
								pb = pr[3]
							}
							v.layoutChildScratch = append(v.layoutChildScratch, layoutChildItem{
								id: fid, mainSize: pMain, crossSz: pCross, baseline: pb, x: pr[0], y: pr[1], keepMain: true,
							})
						}
					}
					if fl.visibleCount > 0 {
						v.layoutChildScratch = append(v.layoutChildScratch, layoutChildItem{
							id: 0, mainSize: fl.baseMain + fl.totalExtent(gap), crossSz: fl.maxCross, keepMain: true,
						})
					}
					prev = fl.nodes[len(fl.nodes)-1]
					continue
				}
				if v.hdr(prev).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(prev) || v.isEffectiveFloat(prev) {
					continue
				}
				pr := v.box(prev).Rect
				pMain, pCross := axisSplit(horizontal, pr[2], pr[3])
				pb := v.nodeBaseline(prev)
				if horizontal && pb <= 0 {
					pb = pr[3]
				}
				v.layoutChildScratch = append(v.layoutChildScratch, layoutChildItem{
					id: prev, mainSize: pMain, crossSz: pCross, baseline: pb, x: pr[0], y: pr[1],
				})
			}
		}

		mMin, mMax, cMin, cMax, cAspect, hasExtra := v.axisSizeLimits(ch, horizontal, availMain, availCross)
		prevRect := v.box(ch).Rect
		mainSz, fillMain := resolveLinearMainSize(mainAxis, crossAxis, horizontal, crossFill, hugCross, availMain, availCross, mMin, mMax, cMin, cMax, cAspect)
		provisionalPos := needFixup || hasMainFlex
		deferred := false
		if (!hasExtra || cAspect == 0) && !provisionalPos {
			deferred, _ = v.tryDeferLinearChild(ch, horizontal, hugCross, crossFill, mainAxis, crossAxis, pos, startCross, availCross, mainSz, cMin, cMax, !needFixup)
		}
		if !deferred {
			if provisionalPos && v.deferClipActive {
				prevDef := v.saveDeferWindow()
				v.deferClipActive = false
				v.layoutAxisChild(ch, horizontal, pos, startCross, mainSz, pass1CrossAvail, fillMain, crossFill, !needFixup, rtl)
				v.restoreDeferWindow(prevDef)
			} else {
				v.layoutAxisChild(ch, horizontal, pos, startCross, mainSz, pass1CrossAvail, fillMain, crossFill, !needFixup, rtl)
			}
		}

		cr := v.box(ch).Rect
		cMain, cCross := axisSplit(horizontal, cr[2], cr[3])
		if !needFixup && !hugCross && ca != AlignStart && ca != AlignStretch {
			v.box(ch).Rect[crossIdx] = startCross + crossAlignOffset(ca, cCross, availCross)
		}
		var rawBase float32
		if (horizontal && ca == AlignBaseline) || visCount == 0 {
			rawBase = v.nodeBaseline(ch)
		}
		itemBase := rawBase
		if horizontal && itemBase <= 0 {
			itemBase = cr[3]
		}
		if horizontal && ca == AlignBaseline {
			hasBaselineChild = true
			maxAscentBase = max(maxAscentBase, itemBase)
			maxDescentBase = max(maxDescentBase, cCross-itemBase)
		} else {
			maxCross = max(maxCross, cCross)
		}
		if visCount == 0 && !hasBaselineChild && rawBase > 0 {
			outBaseline = cr[1] + rawBase
		}
		if needFixup {
			it := layoutChildItem{
				id: ch, mainSize: cMain, crossSz: cCross, baseline: itemBase,
				mainMin: mMin, mainMax: max(mMax, cMain),
				shrinkW: shrinkW,
				x:       prevRect[0], y: prevRect[1],
			}
			if isMainFlex {
				it.flexW = max(mainAxis.Value(), 0)
			}
			v.layoutChildScratch = append(v.layoutChildScratch, it)
		}
		pos += cMain
		visCount++
	}

	if visCount == 0 {
		v.layoutChildScratch = v.layoutChildScratch[:baseIdx]
		return 0, 0, 0, hasFloat
	}
	if hasBaselineChild {
		maxCross = max(maxCross, maxAscentBase+maxDescentBase)
		outBaseline = insets.Top + maxAscentBase
	}
	usedMain = pos - startMain
	if !needFixup {
		return usedMain, maxCross, outBaseline, hasFloat
	}
	items := v.layoutChildScratch[baseIdx:]
	recomputeCross := func() {
		maxCross = 0
		maxAscentBase, maxDescentBase = 0, 0
		hasBaselineChild = false
		for i := range items {
			it := &items[i]
			if it.id == 0 {
				maxCross = max(maxCross, it.crossSz)
				continue
			}
			ca := crossAl
			if v.sty(it.id).HasAlignSelf {
				ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
			}
			if horizontal && ca == AlignBaseline {
				hasBaselineChild = true
				maxAscentBase = max(maxAscentBase, it.baseline)
				maxDescentBase = max(maxDescentBase, it.crossSz-it.baseline)
			} else {
				maxCross = max(maxCross, it.crossSz)
			}
		}
		if hasBaselineChild {
			maxCross = max(maxCross, maxAscentBase+maxDescentBase)
			outBaseline = insets.Top + maxAscentBase
		}
	}
	if hasMainShrink && canShrinkMain && usedMain > shrinkMain+1e-4 {
		distributeFlexClamp(items, usedMain-shrinkMain, false)
		var deltaMain float32
		anyShrunk := false
		for i := range items {
			it := &items[i]
			if it.id == 0 || it.shrinkW <= 0 {
				continue
			}
			prevCR := v.box(it.id).Rect
			prevMain, _ := axisSplit(horizontal, prevCR[2], prevCR[3])
			if it.mainSize < prevMain-1e-4 {
				anyShrunk = true
				ca := crossAl
				if v.sty(it.id).HasAlignSelf {
					ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
				}
				_, crossAxis := v.linearChildAxes(it.id, horizontal)
				_, crossFill, pass1CrossAvail := linearCrossParams(crossAxis, ca, hugCross, availCross)
				prevDef := v.saveDeferWindow()
				v.deferClipActive = false
				v.layoutAxisChild(it.id, horizontal, startMain, startCross, it.mainSize, pass1CrossAvail, true, crossFill, false, rtl)
				v.restoreDeferWindow(prevDef)
				cr := v.box(it.id).Rect
				cMain, cCross := axisSplit(horizontal, cr[2], cr[3])
				deltaMain += cMain - prevMain
				it.mainSize, it.crossSz = cMain, cCross
				if horizontal {
					rawBase := v.nodeBaseline(it.id)
					if rawBase <= 0 {
						rawBase = cr[3]
					}
					it.baseline = rawBase
				}
			}
		}
		if anyShrunk {
			usedMain += deltaMain
			recomputeCross()
		}
	}
	finalMain := max(usedMain, minMain)
	if hasMainFlex && finalMain > usedMain+1e-4 {
		for i := range items {
			it := &items[i]
			it.frozen = false
			if it.flexW > 0 {
				it.mainMin = it.mainSize
			}
		}
		distributeFlexClamp(items, finalMain-usedMain, true)
		var grown float32
		anyGrown := false
		for i := range items {
			it := &items[i]
			if it.flexW > 0 && it.mainSize > it.mainMin+1e-4 {
				anyGrown = true
				ca := crossAl
				if v.sty(it.id).HasAlignSelf {
					ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
				}
				_, crossAxis := v.linearChildAxes(it.id, horizontal)
				_, crossFill, pass1CrossAvail := linearCrossParams(crossAxis, ca, hugCross, availCross)
				prevDef := v.saveDeferWindow()
				v.deferClipActive = false
				v.layoutAxisChild(it.id, horizontal, startMain, startCross, it.mainSize, pass1CrossAvail, true, crossFill, false, rtl)
				v.restoreDeferWindow(prevDef)
				cr := v.box(it.id).Rect
				cMain, cCross := axisSplit(horizontal, cr[2], cr[3])
				grown += cMain - it.mainMin
				it.mainSize, it.crossSz = cMain, cCross
				if horizontal {
					rawBase := v.nodeBaseline(it.id)
					if rawBase <= 0 {
						rawBase = cr[3]
					}
					it.baseline = rawBase
				}
			}
		}
		if anyGrown {
			usedMain += grown
			recomputeCross()
		}
	}
	finalCross := maxCross
	if hugCross {
		finalCross = max(maxCross, minCross)
	}
	leadExtra, stepExtra := justifyDistribution(mainAl, max(finalMain-usedMain, 0), visCount)
	outBaseline = v.finalizeLinearFixup(items, insets, horizontal, rtl, hugCross, availCross, finalCross, gap, startMain, leadExtra, stepExtra, finalMain, startCross, crossAl, maxAscentBase, hasBaselineChild, true, outBaseline)
	v.layoutChildScratch = v.layoutChildScratch[:baseIdx]
	return usedMain, maxCross, outBaseline, hasFloat
}

func distributeFlexProportional(items []layoutChildItem, avail float32) {
	rem := max(avail, 0)
	for iter := 0; iter < len(items); iter++ {
		var wSum float32
		for i := range items {
			if it := &items[i]; !it.frozen && it.flexW > 0 {
				wSum += it.flexW
			}
		}
		if wSum <= 0 {
			return
		}
		unit := rem / wSum
		clamped := false
		for i := range items {
			it := &items[i]
			if it.frozen || it.flexW <= 0 {
				continue
			}
			want := unit * it.flexW
			if want < it.mainMin {
				it.mainSize, it.frozen, clamped = it.mainMin, true, true
				rem = max(rem-it.mainMin, 0)
			} else if want > it.mainMax {
				it.mainSize, it.frozen, clamped = it.mainMax, true, true
				rem = max(rem-it.mainMax, 0)
			}
		}
		if !clamped {
			for i := range items {
				if it := &items[i]; !it.frozen && it.flexW > 0 {
					it.mainSize = max(unit*it.flexW, 0)
				}
			}
			return
		}
	}
}

func distributeFlexClamp(items []layoutChildItem, amount float32, surplus bool) {
	for iter := 0; iter < len(items); iter++ {
		var wSum float32
		for i := range items {
			it := &items[i]
			if !it.frozen && ((surplus && it.flexW > 0) || (!surplus && it.shrinkW > 0 && it.mainSize > it.mainMin)) {
				if surplus {
					wSum += it.flexW
				} else {
					wSum += it.shrinkW
				}
			}
		}
		if wSum <= 0 || amount <= 1e-4 {
			return
		}
		clamped := false
		for i := range items {
			it := &items[i]
			if it.frozen {
				continue
			}
			if surplus && it.flexW > 0 && it.mainMin+amount*(it.flexW/wSum) > it.mainMax {
				amount -= it.mainMax - it.mainMin
				it.mainSize, it.frozen, clamped = it.mainMax, true, true
			} else if !surplus && it.shrinkW > 0 && it.mainSize > it.mainMin && it.mainSize-amount*(it.shrinkW/wSum) <= it.mainMin {
				amount -= it.mainSize - it.mainMin
				it.mainSize, it.frozen, clamped = it.mainMin, true, true
			}
		}
		if !clamped {
			for i := range items {
				it := &items[i]
				if it.frozen {
					continue
				}
				if surplus && it.flexW > 0 {
					it.mainSize = it.mainMin + amount*(it.flexW/wSum)
				} else if !surplus && it.shrinkW > 0 && it.mainSize > it.mainMin {
					it.mainSize -= amount * (it.shrinkW / wSum)
				}
			}
			return
		}
	}
}
