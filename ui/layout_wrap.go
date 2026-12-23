package ui

import "math"

type wrapLineItem struct {
	start, end                 int
	mainUsed, crossSize, maxBase float32
}

func (v *Root) layoutWrap(parent NodeID, rtl bool, insets Edge, innerW, innerH float32, hugW, hugH bool) (usedW, usedH, outBaseline float32, hasFloat bool) {
	hdr, st := v.hdr(parent), v.sty(parent)
	colGap, rowGap := st.GapCol, st.GapRow
	alignContent, mainAl, crossAl := resolveAlign(st.AlignContent, AlignStart), resolveAlign(st.MainAlign, AlignStart), resolveAlign(st.CrossAlign, AlignStart)

	childBase := len(v.layoutChildScratch)
	lineBase := len(v.layoutLineScratch)

	for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
			continue
		}
		if v.isEffectiveFloat(ch) {
			hasFloat = true
			continue
		}
		var cMinW, cMinH, flexW, mainSz, crossSz float32
		cMaxW, cMaxH := float32(math.MaxFloat32), float32(math.MaxFloat32)
		cst := v.sty(ch)
		if hasSizeLimits(cst) {
			cMinW, cMaxW, cMinH, cMaxH, _ = v.sizeLimits(ch, innerW, innerH)
		}
		effW := v.effectiveAxis(ch, 0)
		if !hugW && effW.Kind() == SizeFill {
			flexW, mainSz = max(effW.Value(), 1), min(max(0, cMinW), cMaxW)
		} else {
			mw, mh, _ := v.measureNode(ch, innerW, innerH, false, false, rtl)
			mainSz, crossSz = min(max(mw, cMinW), cMaxW), min(max(mh, cMinH), cMaxH)
		}
		v.layoutChildScratch = append(v.layoutChildScratch, layoutChildItem{
			id: ch, mainSize: mainSz, crossSz: crossSz, mainMin: cMinW, mainMax: cMaxW, flexW: flexW,
		})
	}
	items := v.layoutChildScratch[childBase:]
	if len(items) == 0 {
		v.layoutChildScratch, v.layoutLineScratch = v.layoutChildScratch[:childBase], v.layoutLineScratch[:lineBase]
		return 0, 0, 0, hasFloat
	}

	wrapLimit := innerW

	for start := 0; start < len(items); {
		lineW, end := items[start].mainSize, start+1
		for end < len(items) && lineW+colGap+items[end].mainSize <= wrapLimit+1e-4 {
			lineW, end = lineW+colGap+items[end].mainSize, end+1
		}
		v.layoutLineScratch = append(v.layoutLineScratch, wrapLineItem{start: start, end: end, mainUsed: lineW})
		start = end
	}
	lines := v.layoutLineScratch[lineBase:]

	var maxLineW, totalLinesH float32
	for li := range lines {
		ln := &lines[li]
		if !hugW && wrapLimit > ln.mainUsed {
			var totalFlex float32
			for i := ln.start; i < ln.end; i++ {
				totalFlex += items[i].flexW
			}
			for i, rem := ln.start, wrapLimit-ln.mainUsed; totalFlex > 0 && i < ln.end; i++ {
				if it := &items[i]; it.flexW > 0 {
					next := min(it.mainSize+rem*(it.flexW/totalFlex), it.mainMax)
					ln.mainUsed, it.mainSize = ln.mainUsed+(next-it.mainSize), next
				}
			}
		}
		var maxBase, maxDesc, actualMain float32
		hasBase := false
		for i := ln.start; i < ln.end; i++ {
			it := &items[i]
			prevRect := v.box(it.id).Rect
			it.x, it.y = prevRect[0], prevRect[1]
			pass1H := innerH
			if v.effectiveAxis(it.id, 1).Kind() == SizeFill {
				pass1H = 0
			}
			prevDef := v.saveDeferWindow()
			v.deferClipActive = false
			v.layoutNodeAt(it.id, 0, 0, it.mainSize, pass1H, true, false, false, rtl)
			v.restoreDeferWindow(prevDef)
			cr := v.box(it.id).Rect
			it.mainSize, it.crossSz, it.baseline = cr[2], cr[3], v.nodeBaseline(it.id)
			if it.baseline <= 0 {
				it.baseline = cr[3]
			}
			it.frozen = prevRect[2] != cr[2] || prevRect[3] != cr[3]
			if i > ln.start {
				actualMain += colGap
			}
			actualMain += it.mainSize
			ca := crossAl
			if v.sty(it.id).HasAlignSelf {
				ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
			}
			if ca == AlignBaseline {
				hasBase, maxBase, maxDesc = true, max(maxBase, it.baseline), max(maxDesc, it.crossSz-it.baseline)
			} else {
				ln.crossSize = max(ln.crossSize, it.crossSz)
			}
		}
		ln.mainUsed = actualMain
		maxLineW = max(maxLineW, ln.mainUsed)
		if hasBase {
			ln.maxBase, ln.crossSize = maxBase, max(ln.crossSize, maxBase+maxDesc)
		}
		if li > 0 {
			totalLinesH += rowGap
		}
		totalLinesH += ln.crossSize
	}

	usedW, usedH = maxLineW, totalLinesH
	targetW, targetH := innerW, innerH
	if hugW {
		targetW = maxLineW
	}
	if hugH {
		targetH = totalLinesH
	}

	lineLeadY, lineGapExtra := justifyDistribution(alignContent, max(targetH-totalLinesH, 0), len(lines))
	curY := insets.Top + lineLeadY
	for li := range lines {
		ln := &lines[li]
		if li > 0 {
			curY += rowGap + lineGapExtra
		}
		leadX, stepX := justifyDistribution(mainAl, max(targetW-ln.mainUsed, 0), ln.end-ln.start)
		curX := insets.Left + leadX
		for i := ln.start; i < ln.end; i++ {
			it := &items[i]
			if i > ln.start {
				curX += colGap + stepX
			}
			ca := crossAl
			if v.sty(it.id).HasAlignSelf {
				ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
			}
			szH := v.effectiveAxis(it.id, 1)
			wantStretch := szH.Kind() == SizeFill || (ca == AlignStretch && szH.Kind() == SizeAuto)
			px := curX
			if rtl {
				px = insets.Left + (targetW - (curX - insets.Left + it.mainSize))
			}
			if wantStretch && ln.crossSize > 0 && it.crossSz != ln.crossSize {
				prevDef := v.saveDeferWindow()
				v.deferClipActive = false
				v.layoutNodeAt(it.id, px, curY, it.mainSize, ln.crossSize, true, true, false, rtl)
				v.restoreDeferWindow(prevDef)
				cr := v.box(it.id).Rect
				it.crossSz = cr[3]
				it.baseline = v.nodeBaseline(it.id)
				if it.baseline <= 0 {
					it.baseline = cr[3]
				}
			}
			offY := crossAlignOffset(ca, it.crossSz, ln.crossSize)
			if ca == AlignBaseline && ln.maxBase > 0 {
				offY = ln.maxBase - it.baseline
			}
			v.box(it.id).Rect[0], v.box(it.id).Rect[1] = px, curY+offY
			curX += it.mainSize
		}
		curY += ln.crossSize
	}

	if lines[0].maxBase > 0 {
		outBaseline = insets.Top + lineLeadY + lines[0].maxBase
	} else if base0 := v.nodeBaseline(items[0].id); base0 > 0 {
		outBaseline = v.box(items[0].id).Rect[1] + base0
	}
	v.layoutChildScratch, v.layoutLineScratch = v.layoutChildScratch[:childBase], v.layoutLineScratch[:lineBase]
	return usedW, usedH, outBaseline, hasFloat
}
