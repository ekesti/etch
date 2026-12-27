package ui

import (
	"math"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/text"
)

type intrCacheKey struct {
	id     NodeID
	availH uint32
	rtl    bool
}

func (v *Root) measureNode(id NodeID, availW, availH float32, forceW, forceH, parentRTL bool) (w, h, baseline float32) {
	w, h, baseline, _, _ = v.measureNodeIndep(id, availW, availH, forceW, forceH, parentRTL)
	return w, h, baseline
}

func (v *Root) measureNodeIndep(id NodeID, availW, availH float32, forceW, forceH, parentRTL bool) (w, h, baseline float32, indepW, indepH bool) {
	hdr, st := v.hdr(id), v.sty(id)
	if hdr.Flags&nodeFlagCollapsed != 0 {
		return 0, 0, 0, true, true
	}
	if hdr.Kind == nodeScope && hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(v.scopes) && v.scopes[hdr.OwnedScope].forDeferred {
		v.realizeDeferredForScope(hdr.OwnedScope)
		hdr, st = v.hdr(id), v.sty(id)
	}

	hasInsets := st.Pad != (Edge{}) || v.vis(id).HasBorder
	hasLimits := hasSizeLimits(st)
	if hdr.FirstChild == 0 && !hasInsets && !hasLimits && !st.HasCustom && hdr.Kind != nodeText && hdr.Kind != nodeScope {
		if forceW || st.W.Kind() != SizeFill {
			w = resolveFixedSize(st.W, availW, forceW)
		}
		if forceH || st.H.Kind() != SizeFill {
			h = resolveFixedSize(st.H, availH, forceH)
		}
		return w, h, 0, !forceW && st.W.Kind() != SizePercent && st.W.Kind() != SizeFill, !forceH && st.H.Kind() != SizePercent && st.H.Kind() != SizeFill
	}

	rtl := v.resolveRTL(id, parentRTL)
	var cacheFlags uint8 = memoValid
	if forceW {
		cacheFlags |= memoForceW
	}
	if forceH {
		cacheFlags |= memoForceH
	}
	if rtl {
		cacheFlags |= memoRTL
	}

	if hdr.Dirty&nodeDirtyAnyLayout == 0 || hdr.Dirty&nodeDirtyCacheCleared != 0 {
		sl := v.cache(id)
		modeMask := cacheFlags & (memoForceW | memoForceH | memoRTL)
		if sl.flags&memoValid != 0 && (sl.flags&(memoForceW|memoForceH|memoRTL)) == modeMask {
			wOK := sl.availW == availW || (!forceW && (sl.flags&memoIndepW != 0 || (sl.flags&memoFitW != 0 && availW >= sl.outW-1e-4 && availW <= sl.availW+1e-4)))
			hOK := sl.availH == availH || (!forceH && sl.flags&memoIndepH != 0)
			if wOK && hOK {
				return sl.outW, sl.outH, sl.baseline, sl.flags&memoIndepW != 0, sl.flags&memoIndepH != 0
			}
		}
	}

	var insets Edge
	if hasInsets {
		insets = v.nodeContentInsets(id, rtl)
	}
	var minW, minH, aspect float32
	maxW, maxH := float32(math.MaxFloat32), float32(math.MaxFloat32)
	var hasPctLimitW, hasPctLimitH bool
	if hasLimits {
		hasPctLimitW = st.MinW.Kind() == SizePercent || st.MaxW.Kind() == SizePercent
		hasPctLimitH = st.MinH.Kind() == SizePercent || st.MaxH.Kind() == SizePercent
		minW, maxW, minH, maxH, aspect = v.sizeLimits(id, availW, availH)
	}

	szW, szH := st.W, st.H
	indepW = !forceW && szW.Kind() != SizePercent && szW.Kind() != SizeFill && !hasPctLimitW
	indepH = !forceH && szH.Kind() != SizePercent && szH.Kind() != SizeFill && !hasPctLimitH
	fitW := false

	if hdr.Kind == nodeText {
		wFixed := forceW || szW.Kind() == SizeFixed || (szW.Kind() == SizePercent && availW < layoutUnbounded)
		hFixed := forceH || szH.Kind() == SizeFixed || (szH.Kind() == SizePercent && availH < layoutUnbounded)
		textAvailW := max(availW, 0)
		if wFixed {
			textAvailW = min(max(resolveFixedSize(szW, availW, forceW), minW), maxW)
		} else if maxW < textAvailW {
			textAvailW = maxW
		}
		mw, mh, tBase := v.measureTextNodeProbe(id, max(textAvailW-insets.Left-insets.Right, 0), rtl)
		w, h = mw+insets.Left+insets.Right, mh+insets.Top+insets.Bottom
		if wFixed {
			w = min(max(resolveFixedSize(szW, availW, forceW), minW), maxW)
		}
		if hFixed {
			h = min(max(resolveFixedSize(szH, availH, forceH), minH), maxH)
		}
		w, h = clampConstraintSize(w, h, minW, maxW, minH, maxH, aspect, wFixed, hFixed)
		if tBase > 0 {
			baseline = insets.Top + tBase
		}
		tx := v.nodeText(id)
		widthInsensitive := textWidthInsensitive(tx, rtl)
		if !widthInsensitive {
			if !wFixed {
				indepW = false
				if aspect == 0 && tx != nil && !tx.opts.NoWrap &&
					tx.opts.Truncate == TruncateNone && effectiveMaxLines(tx.opts) == 0 &&
					!tx.opts.Pretty && !tx.opts.Justify && !tx.opts.Balance {
					fitW = w < availW-0.5 && w < maxW-0.5
				}
				if !hFixed && !fitW {
					indepH = false
				}
			} else if aspect > 0 && !hFixed {
				indepH = indepH && indepW
			}
		} else if aspect > 0 {
			if wFixed && !hFixed {
				indepH = indepH && indepW
			} else if hFixed && !wFixed {
				indepW = indepW && indepH
			}
		}
		cacheFlags |= memoFlagBits(indepW, indepH, fitW)
		v.storeMeasureCache(id, availW, availH, w, h, baseline, cacheFlags)
		return w, h, baseline, indepW, indepH
	}

	wKnown := forceW || szW.Kind() == SizeFixed || (szW.Kind() == SizePercent && availW < layoutUnbounded)
	hKnown := forceH || szH.Kind() == SizeFixed || (szH.Kind() == SizePercent && availH < layoutUnbounded)
	w, h = -1, -1
	if wKnown {
		w = min(max(resolveFixedSize(szW, availW, forceW), minW), maxW)
	}
	if hKnown {
		h = min(max(resolveFixedSize(szH, availH, forceH), minH), maxH)
	}
	if aspect > 0 {
		if wKnown && !hKnown {
			h, hKnown = min(max(w/aspect, minH), maxH), true
		} else if hKnown && !wKnown {
			w, wKnown = min(max(h*aspect, minW), maxW), true
		}
	}
	if w >= 0 && h >= 0 {
		w, h = clampConstraintSize(w, h, minW, maxW, minH, maxH, aspect, true, true)
		cacheFlags |= memoFlagBits(indepW, indepH, false)
		v.storeMeasureCache(id, availW, availH, w, h, 0, cacheFlags)
		return w, h, 0, indepW, indepH
	}

	innerAvailW := max(min(availW, maxW)-insets.Left-insets.Right, 0)
	innerAvailH := max(min(availH, maxH)-insets.Top-insets.Bottom, 0)
	if w >= 0 {
		innerAvailW = max(w-insets.Left-insets.Right, 0)
	}
	if h >= 0 {
		innerAvailH = max(h-insets.Top-insets.Bottom, 0)
	}
	var scrollAxes ScrollAxes
	if st.HasScroll {
		if sn := v.scrolls[id]; sn != nil {
			scrollAxes = sn.opts.Axes
			if scrollAxes == ScrollNone {
				scrollAxes = ScrollVertical
			}
		} else {
			scrollAxes = ScrollVertical
		}
	}
	scrollH, scrollV := scrollAxes&ScrollHorizontal != 0, scrollAxes&ScrollVertical != 0
	const scrollUnbounded = float32(1e6)
	childAvailW, childAvailH := innerAvailW, innerAvailH
	if scrollH {
		childAvailW = scrollUnbounded
	}
	if scrollV {
		childAvailH = scrollUnbounded
	}

	var cwSum, chSum, cwMax, chMax float32
	firstBase := float32(-1)
	cnt := 0
	wFixedOwn := szW.Kind() == SizeFixed && !forceW && !hasPctLimitW
	hFixedOwn := szH.Kind() == SizeFixed && !forceH && !hasPctLimitH

	lk, gapCol, gapRow, crossAl := v.effectiveScopeLayout(id, hdr, st)
	switch lk {
	case nodeWrap:
		type wrapMItem struct {
			id                      NodeID
			w, h, base, flexW, maxW float32
		}
		var itemBuf [8]wrapMItem
		items := itemBuf[:0]
		allIndepW, allIndepH := true, true
		for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isEffectiveFloat(ch) || v.isTransparentEmptyScope(ch) {
				continue
			}
			if effW := v.effectiveAxis(ch, 0); w >= 0 && effW.Kind() == SizeFill && innerAvailW < 1e8 {
				cMinW, cMaxW := float32(0), float32(math.MaxFloat32)
				if hasSizeLimits(v.sty(ch)) {
					cMinW, cMaxW, _, _, _ = v.sizeLimits(ch, innerAvailW, innerAvailH)
				}
				items = append(items, wrapMItem{id: ch, w: min(max(0, cMinW), cMaxW), flexW: max(effW.Value(), 1), maxW: cMaxW})
				allIndepW, allIndepH = false, false
			} else {
				cw, chSz, cb, ciW, ciH := v.measureNodeIndep(ch, innerAvailW, innerAvailH, false, false, rtl)
				allIndepW, allIndepH = allIndepW && ciW, allIndepH && ciH
				items = append(items, wrapMItem{id: ch, w: cw, h: chSz, base: cb})
			}
		}
		var wrapMaxW, wrapTotH float32
		lineCount := 0
		for start := 0; start < len(items); {
			lineW, end, totalFlex := items[start].w, start+1, items[start].flexW
			for end < len(items) && lineW+gapCol+items[end].w <= innerAvailW+1e-4 {
				lineW, totalFlex, end = lineW+gapCol+items[end].w, totalFlex+items[end].flexW, end+1
			}
			rem := max(innerAvailW-lineW, 0)
			var lineH float32
			for i := start; i < end; i++ {
				if it := &items[i]; it.flexW > 0 {
					if totalFlex > 0 && rem > 0 {
						next := min(it.w+rem*(it.flexW/totalFlex), it.maxW)
						lineW, it.w = lineW+(next-it.w), next
					}
					_, it.h, it.base, _, _ = v.measureNodeIndep(it.id, it.w, innerAvailH, true, false, rtl)
				}
				if firstBase < 0 && items[i].base > 0 {
					firstBase = insets.Top + items[i].base
				}
				lineH = max(lineH, items[i].h)
			}
			wrapMaxW = max(wrapMaxW, lineW)
			if lineCount > 0 {
				wrapTotH += gapRow
			}
			wrapTotH, lineCount, start = wrapTotH+lineH, lineCount+1, end
		}
		if w < 0 {
			w = wrapMaxW + insets.Left + insets.Right
		}
		if h < 0 {
			h = wrapTotH + insets.Top + insets.Bottom
		}
		if !wFixedOwn {
			fitW, indepW = lineCount <= 1 && allIndepW && wrapMaxW < innerAvailW-0.5 && w < maxW-0.5, false
		}
		if !hFixedOwn {
			indepH = indepH && allIndepH && lineCount <= 1 && allIndepW
		}

	case nodeGrid:
		gw, gh, gb := v.measureGrid(id, rtl, insets, innerAvailW, innerAvailH, w < 0, h < 0)
		if w < 0 {
			w = gw + insets.Left + insets.Right
		}
		if h < 0 {
			h = gh + insets.Top + insets.Bottom
		}
		if gb > 0 {
			firstBase = gb
		}
		indepW, indepH = indepW && wFixedOwn, indepH && hFixedOwn

	default:
		if st.HasCustom {
			if custom := v.customs[id]; custom != nil {
				cw, ch, cb, _ := v.layoutCustomMeasure(id, custom, rtl, insets, childAvailW, childAvailH, w < 0 || scrollH, h < 0 || scrollV)
				if w < 0 {
					w = cw + insets.Left + insets.Right
				}
				if h < 0 {
					h = ch + insets.Top + insets.Bottom
				}
				if cb > 0 {
					firstBase = cb
				}
				indepW, indepH = indepW && wFixedOwn, indepH && hFixedOwn
				break
			}
		}
		allIndepW, allIndepH := true, true
		recordChild := func(cw, chSz, cb float32, ciW, ciH bool) {
			allIndepW, allIndepH = allIndepW && ciW, allIndepH && ciH
			if firstBase < 0 && cb > 0 {
				firstBase = insets.Top + cb
			}
			cwSum, chSum = cwSum+cw, chSum+chSz
			cwMax, chMax = max(cwMax, cw), max(chMax, chSz)
		}
		childForce := func(ch NodeID) (fw, fh bool) {
			ew, eh := v.effectiveAxis(ch, 0).Kind(), v.effectiveAxis(ch, 1).Kind()
			if lk == nodeScope {
				return forceW && (ew == SizeAuto || ew == SizeFill), forceH && (eh == SizeAuto || eh == SizeFill)
			}
			ca := resolveAlign(crossAl, AlignStart)
			if cst := v.sty(ch); cst.HasAlignSelf {
				ca = resolveAlign(cst.AlignSelf, ca)
			}
			switch lk {
			case nodeRow:
				return false, !scrollV && h >= 0 && (eh == SizeFill || (ca == AlignStretch && eh == SizeAuto))
			case nodeCol:
				return !scrollH && w >= 0 && (ew == SizeFill || (ca == AlignStretch && ew == SizeAuto)), false
			default:
				return !scrollH && w >= 0 && ew == SizeFill, !scrollV && h >= 0 && eh == SizeFill
			}
		}
		horizontal := lk == nodeRow
		mainKnown := (horizontal && w >= 0 && !scrollH) || (lk == nodeCol && h >= 0 && !scrollV)
		gap, availMain, availCross, axis := gapRow, childAvailH, childAvailW, 1
		if horizontal {
			gap, availMain, availCross, axis = gapCol, childAvailW, childAvailH, 0
		}
		var mBuf [8]layoutChildItem
		mItems := mBuf[:0]
		useLinearSolve := (lk == nodeRow || lk == nodeCol) && mainKnown && availMain < layoutUnbounded
		var fixedSum, nonFlexMain, flexWeightSum float32
		hasShrink := false
		for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			if lk == nodeRow || lk == nodeCol {
				if fl := v.activeForListAt(id, ch); fl != nil && fl.horizontal == horizontal {
					if fl.visibleCount > 0 {
						flMain := fl.totalExtent(gap)
						flCross := fl.maxCross
						if flCross <= 0 {
							probeCross := func(fid NodeID, probed *int) {
								if *probed >= 8 {
									return
								}
								fHdr := v.hdr(fid)
								if fHdr.Kind == nodeScope && fHdr.OwnedScope != 0 && int(fHdr.OwnedScope) < len(v.scopes) && v.scopes[fHdr.OwnedScope].forDeferred {
									return
								}
								if fHdr.Flags&nodeFlagCollapsed != 0 || v.isEffectiveFloat(fid) || v.isTransparentEmptyScope(fid) {
									return
								}
								cfw, cfh := childForce(fid)
								fcw, fch, fcb, _, _ := v.measureNodeIndep(fid, childAvailW, childAvailH, cfw, cfh, rtl)
								_, fc := axisSplit(horizontal, fcw, fch)
								flCross = max(flCross, fc)
								if firstBase < 0 && fcb > 0 {
									firstBase = insets.Top + fcb
								}
								*probed++
							}
							probed := 0
							if fl.realizedLo <= fl.realizedHi {
								hi := min(int(fl.realizedHi), len(fl.nodes)-1)
								for k := max(int(fl.realizedLo), 0); k <= hi && probed < 8; k++ {
									probeCross(fl.nodes[k], &probed)
								}
							}
							for _, ek := range fl.extraRealized {
								if probed >= 8 {
									break
								}
								if k := int(ek); k >= 0 && k < len(fl.nodes) {
									probeCross(fl.nodes[k], &probed)
								}
							}
							for k := 0; k < len(fl.nodes) && k < 4 && probed < 8; k++ {
								probeCross(fl.nodes[k], &probed)
							}
						} else if firstBase < 0 && fl.realizedLo <= fl.realizedHi && int(fl.realizedLo) < len(fl.nodes) {
							if rb := v.nodeBaseline(fl.nodes[fl.realizedLo]); rb > 0 {
								firstBase = insets.Top + rb
							}
						}
						cnt++
						fixedSum += flMain
						nonFlexMain += flMain
						if horizontal {
							cwSum += flMain
							chMax = max(chMax, flCross)
						} else {
							chSum += flMain
							cwMax = max(cwMax, flCross)
						}
						allIndepW, allIndepH = false, false
					}
					ch = fl.nodes[len(fl.nodes)-1]
					continue
				}
			}
			if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isEffectiveFloat(ch) || v.isTransparentEmptyScope(ch) {
				continue
			}
			cnt++
			if useLinearSolve {
				ma := v.effectiveAxis(ch, axis)
				mMin, mMax, _, _, _, _ := v.axisSizeLimits(ch, horizontal, availMain, availCross)
				sw := v.effectiveShrinkWeight(ch, horizontal)
				if ma.Kind() == SizeFill {
					fw := max(ma.Value(), 0)
					if sw == 0 {
						sw = fw
					}
					flexWeightSum += fw
					fixedSum += mMin
					if sw > 0 {
						hasShrink = true
					}
					mItems = append(mItems, layoutChildItem{
						id: ch, mainSize: mMin, mainMin: mMin, mainMax: mMax, flexW: fw, shrinkW: sw, keepMain: true,
					})
					continue
				}
				cfw, cfh := childForce(ch)
				cw, chSz, cb, ciW, ciH := v.measureNodeIndep(ch, childAvailW, childAvailH, cfw, cfh, rtl)
				allIndepW, allIndepH = allIndepW && ciW, allIndepH && ciH
				ms, cs := axisSplit(horizontal, cw, chSz)
				fixedSum += ms
				nonFlexMain += ms
				if sw > 0 {
					hasShrink = true
				}
				mItems = append(mItems, layoutChildItem{
					id: ch, mainSize: ms, crossSz: cs, baseline: cb, mainMin: mMin, mainMax: mMax, shrinkW: sw, x: ms,
				})
				continue
			}
			cfw, cfh := childForce(ch)
			cw, chSz, cb, ciW, ciH := v.measureNodeIndep(ch, childAvailW, childAvailH, cfw, cfh, rtl)
			recordChild(cw, chSz, cb, ciW, ciH)
		}
		if useLinearSolve && len(mItems) > 0 {
			totalGaps := max(float32(cnt-1), 0) * max(gap, 0)
			rem := availMain - fixedSum - totalGaps
			if flexWeightSum > 0 && rem > 1e-4 {
				distributeFlexProportional(mItems, availMain-nonFlexMain-totalGaps)
			} else if hasShrink && rem < -1e-4 {
				distributeFlexClamp(mItems, -rem, false)
			}
			for i := range mItems {
				it := &mItems[i]
				if it.keepMain || math.Abs(float64(it.mainSize-it.x)) > 1e-4 {
					cfw, cfh := childForce(it.id)
					if horizontal {
						cw, chSz, cb, ciW, ciH := v.measureNodeIndep(it.id, it.mainSize, childAvailH, true, cfh, rtl)
						allIndepW = false
						recordChild(cw, chSz, cb, ciW, ciH)
					} else {
						cw, chSz, cb, ciW, ciH := v.measureNodeIndep(it.id, childAvailW, it.mainSize, cfw, true, rtl)
						allIndepH = false
						recordChild(cw, chSz, cb, ciW, ciH)
					}
				} else {
					cw, chSz := axisSplit(horizontal, it.mainSize, it.crossSz)
					if firstBase < 0 && it.baseline > 0 {
						firstBase = insets.Top + it.baseline
					}
					cwSum, chSum = cwSum+cw, chSum+chSz
					cwMax, chMax = max(cwMax, cw), max(chMax, chSz)
				}
			}
		}
		if !wFixedOwn {
			indepW = indepW && allIndepW && (aspect <= 0 || allIndepH)
		}
		if !hFixedOwn {
			indepH = indepH && allIndepH
		}
		outW, outH := cwMax, chMax
		if lk == nodeRow {
			outW = cwSum + max(float32(cnt-1), 0)*max(gapCol, 0)
		} else if lk == nodeCol {
			outH = chSum + max(float32(cnt-1), 0)*max(gapRow, 0)
		}
		if w < 0 {
			w = outW + insets.Left + insets.Right
		}
		if h < 0 {
			h = outH + insets.Top + insets.Bottom
		}
	}

	w, h = clampConstraintSize(w, h, minW, maxW, minH, maxH, aspect, wKnown, hKnown)
	if aspect > 0 {
		if wKnown && !hKnown {
			indepH = indepW
		} else if hKnown && !wKnown {
			indepW = indepH
		}
	}
	if firstBase > 0 {
		baseline = firstBase
	}
	cacheFlags |= memoFlagBits(indepW, indepH, fitW)
	v.storeMeasureCache(id, availW, availH, w, h, baseline, cacheFlags)
	return w, h, baseline, indepW, indepH
}

func memoFlagBits(indepW, indepH, fitW bool) uint8 {
	var f uint8
	if indepW {
		f |= memoIndepW
	}
	if indepH {
		f |= memoIndepH
	}
	if fitW {
		f |= memoFitW
	}
	return f
}

func (v *Root) intrinsicWidths(id NodeID, availH float32, parentRTL bool) (minW, maxW float32) {
	hdr := v.hdr(id)
	if hdr.Flags&nodeFlagCollapsed != 0 {
		return 0, 0
	}
	rtl := v.resolveRTL(id, parentRTL)
	canCache := hdr.Dirty&nodeDirtyAnyLayout == 0 || hdr.Dirty&nodeDirtyCacheCleared != 0
	var key intrCacheKey
	if canCache && v.layoutGen != 0 {
		if v.intrCacheGen != v.layoutGen {
			if len(v.intrCache) > 0 {
				clear(v.intrCache)
			}
			v.intrCacheGen = v.layoutGen
		}
		key = intrCacheKey{id: id, availH: math.Float32bits(availH), rtl: rtl}
		if hit, ok := v.intrCache[key]; ok {
			return hit[0], hit[1]
		}
	}
	store := func(mn, mx float32) (float32, float32) {
		if canCache && v.layoutGen != 0 {
			if v.intrCache == nil {
				v.intrCache = make(map[intrCacheKey][2]float32, 16)
			}
			v.intrCache[key] = [2]float32{mn, mx}
		}
		return mn, mx
	}
	var insets Edge
	if v.sty(id).Pad != (Edge{}) || v.vis(id).HasBorder {
		insets = v.nodeContentInsets(id, rtl)
	}
	var cMinW float32
	cMaxW := float32(math.MaxFloat32)
	if hasSizeLimits(v.sty(id)) {
		cMinW, cMaxW, _, _, _ = v.sizeLimits(id, math.MaxFloat32, availH)
	}

	if hdr.Kind == nodeText {
		if szW := v.sty(id).W; szW.Kind() == SizeFixed {
			fw := min(max(szW.Value(), cMinW), cMaxW)
			return store(fw, fw)
		}
		if tx := v.nodeText(id); tx != nil && v.textSys != nil {
			if tx.src != nil && len(tx.spans) == 0 && effectiveMaxLines(tx.opts) == 0 {
				params := v.textParamsForRTL(tx, 0, rtl)
				var dl *text.DocLayout
				if tx.doc != nil && !tx.dirty && tx.doc.Source() == tx.src && tx.src.Version() == tx.doc.Version() {
					cmpP := params
					cmpP.Text = ""
					if tx.doc.Params().Equal(cmpP) {
						dl = tx.doc
					}
				}
				if dl == nil {
					dl = text.NewDocLayout(v.textSys, params, tx.src)
				}
				if dl.Width() == 0 && dl.ParagraphCount() > 0 {
					dl.EnsureWindow(0, min(dl.TotalHeight(), 900))
				}
				maxW = min(max(dl.Width()+insets.Left+insets.Right, cMinW), cMaxW)
				if tx.opts.NoWrap {
					return store(maxW, maxW)
				}
				return store(min(max(insets.Left+insets.Right, cMinW), cMaxW), maxW)
			}
			params := v.textParamsForRTL(tx, 0, rtl)
			if tx.src != nil && tx.src.Version() != tx.srcVer {
				params.Text = tx.src.String()
			}
			minTW, maxTW := v.textSys.IntrinsicWidths(params)
			minW = min(max(minTW+insets.Left+insets.Right, cMinW), cMaxW)
			maxW = min(max(maxTW+insets.Left+insets.Right, cMinW), cMaxW)
			return store(minW, maxW)
		}
	}

	mw, _, _ := v.measureNode(id, math.MaxFloat32, availH, false, false, parentRTL)
	return store(mw, mw)
}

func effectiveMaxLines(o TextOpts) int {
	if o.MaxLines > 0 {
		return o.MaxLines
	}
	if o.Truncate != TruncateNone {
		return 1
	}
	return 0
}

func (v *Root) ensureDocLayout(tx *textNodeState, maxW float32, rtl bool) *text.DocLayout {
	if tx == nil || tx.src == nil || v.textSys == nil || len(tx.spans) > 0 || effectiveMaxLines(tx.opts) > 0 {
		return nil
	}
	params := v.textParamsForRTL(tx, maxW, rtl)
	if tx.doc == nil {
		tx.doc = text.NewDocLayout(v.textSys, params, tx.src)
	} else {
		if tx.doc.Source() != tx.src {
			tx.doc.SetSource(tx.src)
		}
		tx.doc.SetParams(params)
		if tx.src.Version() != tx.doc.Version() {
			tx.doc.SyncSource()
		}
	}
	tx.srcVer = tx.src.Version()
	tx.arrangedW = params.Width
	tx.hasArrangedW = true
	tx.layout = nil
	tx.dirty = false
	return tx.doc
}

func textWidthInsensitive(tx *textNodeState, rtl bool) bool {
	if tx == nil {
		return false
	}
	return tx.opts.NoWrap && tx.opts.Truncate == TruncateNone && effectiveMaxLines(tx.opts) == 0 &&
		((!rtl && tx.opts.Align == text.Start) || tx.opts.Align == text.Left)
}

func textAlignUsesBoxWidth(tx *textNodeState, rtl bool) bool {
	if tx == nil {
		return false
	}
	if tx.opts.Justify {
		return true
	}
	switch tx.opts.Align {
	case text.Center, text.End, text.Right:
		return true
	case text.Start:
		return rtl
	}
	return false
}

func (v *Root) textParamsForRTL(tx *textNodeState, maxW float32, rtl bool) text.Params {
	maxLines := effectiveMaxLines(tx.opts)
	if textWidthInsensitive(tx, rtl) {
		maxW = 0
	}
	style, spans := tx.style, tx.opts.Spans
	if len(spans) == 0 && len(tx.spans) > 0 {
		spList := make([]text.Span, 0, len(tx.spans))
		off := 0
		for i := range tx.spans {
			sp := &tx.spans[i]
			off += utf8.RuneCountInString(sp.Text)
			fs := text.StyleInherit
			if sp.Italic {
				fs = text.StyleItalic
			}
			spList = append(spList, text.Span{
				End:           off,
				Family:        sp.Font,
				Size:          sp.FontSize,
				Weight:        sp.Weight,
				FontStyle:     fs,
				LetterSpacing: sp.LetterSpacing,
				SpacingSet:    sp.LetterSpacing != 0,
			})
		}
		spans = spList
	}
	if ts := v.textScale(); ts != 1 {
		base := style.Size
		if base <= 0 {
			base = 14
		}
		style.Size = base * ts
		if len(spans) > 0 {
			var scaled []text.Span
			for i := range spans {
				if spans[i].Size > 0 {
					if scaled == nil {
						scaled = make([]text.Span, len(spans))
						copy(scaled, spans)
					}
					scaled[i].Size *= ts
				}
			}
			if scaled != nil {
				spans = scaled
			}
		}
	}
	return text.Params{
		Text: tx.str, Style: style, Width: maxW, MaxLines: maxLines,
		Ellipsis: tx.opts.Ellipsis, TruncateMiddle: tx.opts.Truncate == TruncateMiddle,
		TruncateStart: tx.opts.Truncate == TruncateStart, NoWrap: tx.opts.NoWrap,
		NoBreakWords: tx.opts.NoBreakWords, KeepSpaces: tx.opts.KeepSpaces,
		Align: tx.opts.Align, Justify: tx.opts.Justify,
		Balance: tx.opts.Balance, Pretty: tx.opts.Pretty, Indent: tx.opts.Indent,
		RTL: rtl, Spans: spans,
	}
}

func (v *Root) measureDocLayout(dl *text.DocLayout, tx *textNodeState, maxW float32) (w, h, baseline float32) {
	h = dl.TotalHeight()
	w = dl.Width()
	if w == 0 && dl.ParagraphCount() > 0 {
		dl.EnsureWindow(0, min(h, 900))
		w = dl.Width()
	}
	if w == 0 && maxW > 0 {
		w = maxW
	}
	if dl.ParagraphCount() > 0 && (dl.ParagraphShaped(0) || dl.ParagraphCount() <= 4) {
		if lines := dl.ParagraphLines(0); len(lines) > 0 {
			baseline = lines[0].Baseline
		}
	}
	if baseline <= 0 {
		sz := tx.style.Size
		if sz <= 0 {
			sz = 14
		}
		baseline = sz * v.textScale() * 0.85
	}
	return w, h, baseline
}

func (v *Root) measureTextNodeProbe(id NodeID, maxW float32, rtl bool) (w, h, baseline float32) {
	tx := v.nodeText(id)
	if tx == nil || v.textSys == nil {
		return 0, 0, 0
	}
	if tx.src != nil && len(tx.spans) == 0 && effectiveMaxLines(tx.opts) == 0 {
		params := v.textParamsForRTL(tx, maxW, rtl)
		if tx.doc != nil && !tx.dirty && tx.doc.Source() == tx.src && tx.src.Version() == tx.doc.Version() {
			cmpP := params
			cmpP.Text = ""
			if tx.doc.Params().Equal(cmpP) {
				return v.measureDocLayout(tx.doc, tx, maxW)
			}
		}
		probe := text.NewDocLayout(v.textSys, params, tx.src)
		return v.measureDocLayout(probe, tx, maxW)
	}
	params := v.textParamsForRTL(tx, maxW, rtl)
	if tx.src != nil && tx.src.Version() != tx.srcVer {
		params.Text = tx.src.String()
	}
	if tx.layout != nil && !tx.dirty && tx.layout.Params.Equal(params) {
		if len(tx.layout.Lines) > 0 {
			baseline = tx.layout.Lines[0].Baseline
		}
		return tx.layout.Width, tx.layout.Height, baseline
	}
	w, h, baseline, _ = v.textSys.Measure(params)
	return w, h, baseline
}

func (v *Root) measureTextNode(id NodeID, maxW float32) (w, h float32) {
	w, h, _ = v.measureTextNodeProbe(id, maxW, v.effectiveDir(id) == DirRTL)
	return w, h
}

func (v *Root) measureTextNodeBase(id NodeID, maxW float32, rtl bool) (w, h, baseline float32) {
	tx := v.nodeText(id)
	if tx == nil || v.textSys == nil {
		return 0, 0, 0
	}
	if dl := v.ensureDocLayout(tx, maxW, rtl); dl != nil {
		return v.measureDocLayout(dl, tx, maxW)
	}
	if tx.src != nil {
		if ver := tx.src.Version(); ver != tx.srcVer {
			tx.str, tx.srcVer, tx.dirty = tx.src.String(), ver, true
		}
	}
	params := v.textParamsForRTL(tx, maxW, rtl)
	if tx.layout == nil || tx.dirty || !tx.layout.Params.Equal(params) {
		tx.layout = v.textSys.LayoutFrom(tx.layout, params)
		tx.dirty = false
	}
	tx.arrangedW = params.Width
	tx.hasArrangedW = true
	if tx.layout == nil {
		return 0, 0, 0
	}
	if len(tx.layout.Lines) > 0 {
		baseline = tx.layout.Lines[0].Baseline
	}
	return tx.layout.Width, tx.layout.Height, baseline
}
