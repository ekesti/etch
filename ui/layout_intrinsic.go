package ui

import (
	"math"
	"unicode/utf8"

	"ekesti.dev/etch/gfx/text"
)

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
		wFixed := forceW || szW.Kind() == SizeFixed || szW.Kind() == SizePercent
		hFixed := forceH || szH.Kind() == SizeFixed || szH.Kind() == SizePercent
		textAvailW := max(availW, 0)
		if wFixed {
			textAvailW = min(max(resolveFixedSize(szW, availW, forceW), minW), maxW)
		} else if maxW < textAvailW {
			textAvailW = maxW
		}
		mw, mh, tBase := v.measureTextNodeProbe(id, max(textAvailW-insets.Left-insets.Right, 0), rtl)
		w, h = mw+insets.Left+insets.Right, mh+insets.Top+insets.Bottom
		if wFixed {
			w = resolveFixedSize(szW, availW, forceW)
		}
		if hFixed {
			h = resolveFixedSize(szH, availH, forceH)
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

	wKnown := forceW || szW.Kind() == SizeFixed || szW.Kind() == SizePercent
	hKnown := forceH || szH.Kind() == SizeFixed || szH.Kind() == SizePercent
	w, h = -1, -1
	if wKnown {
		w = min(max(resolveFixedSize(szW, availW, forceW), minW), maxW)
	}
	if hKnown {
		h = min(max(resolveFixedSize(szH, availH, forceH), minH), maxH)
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
				cw, ch, cb, _ := v.layoutCustom(id, custom, rtl, insets, innerAvailW, innerAvailH, w < 0, h < 0, true)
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
				return false, h >= 0 && (eh == SizeFill || (ca == AlignStretch && eh == SizeAuto))
			case nodeCol:
				return w >= 0 && (ew == SizeFill || (ca == AlignStretch && ew == SizeAuto)), false
			default:
				return !st.HasScroll && w >= 0 && ew == SizeFill, !st.HasScroll && h >= 0 && eh == SizeFill
			}
		}
		horizontal := lk == nodeRow
		mainKnown := (horizontal && w >= 0) || (lk == nodeCol && h >= 0)
		gap, availMain, axis := gapRow, innerAvailH, 1
		if horizontal {
			gap, availMain, axis = gapCol, innerAvailW, 0
		}
		var nonFlexMain, flexWeightSum float32
		hasFlexMain := false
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
								fcw, fch, fcb, _, _ := v.measureNodeIndep(fid, innerAvailW, innerAvailH, cfw, cfh, rtl)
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
						if horizontal {
							cwSum += flMain
							nonFlexMain += flMain
							chMax = max(chMax, flCross)
						} else {
							chSum += flMain
							nonFlexMain += flMain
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
			if mainKnown {
				if ma := v.effectiveAxis(ch, axis); ma.Kind() == SizeFill {
					flexWeightSum += max(ma.Value(), 0)
					hasFlexMain = true
					continue
				}
			}
			cfw, cfh := childForce(ch)
			cw, chSz, cb, ciW, ciH := v.measureNodeIndep(ch, innerAvailW, innerAvailH, cfw, cfh, rtl)
			recordChild(cw, chSz, cb, ciW, ciH)
			if horizontal {
				nonFlexMain += cw
			} else {
				nonFlexMain += chSz
			}
		}
		if hasFlexMain {
			remMain := max(availMain-nonFlexMain-max(float32(cnt-1), 0)*max(gap, 0), 0)
			for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
				if lk == nodeRow || lk == nodeCol {
					if fl := v.activeForListAt(id, ch); fl != nil && fl.horizontal == horizontal {
						ch = fl.nodes[len(fl.nodes)-1]
						continue
					}
				}
				if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isEffectiveFloat(ch) || v.isTransparentEmptyScope(ch) {
					continue
				}
				ma := v.effectiveAxis(ch, axis)
				if ma.Kind() != SizeFill {
					continue
				}
				share := float32(0)
				if flexWeightSum > 0 && availMain < 1e8 {
					share = remMain * (max(ma.Value(), 0) / flexWeightSum)
				}
				if hasSizeLimits(v.sty(ch)) {
					cMinW, cMaxW, cMinH, cMaxH, _ := v.sizeLimits(ch, innerAvailW, innerAvailH)
					if horizontal {
						share = min(max(share, cMinW), cMaxW)
					} else {
						share = min(max(share, cMinH), cMaxH)
					}
				}
				cfw, cfh := childForce(ch)
				if horizontal {
					cw, chSz, cb, ciW, ciH := v.measureNodeIndep(ch, share, innerAvailH, availMain < 1e8, cfh, rtl)
					allIndepW = false
					recordChild(cw, chSz, cb, ciW, ciH)
				} else {
					cw, chSz, cb, ciW, ciH := v.measureNodeIndep(ch, innerAvailW, share, cfw, availMain < 1e8, rtl)
					allIndepH = false
					recordChild(cw, chSz, cb, ciW, ciH)
				}
			}
		}
		if !wFixedOwn {
			indepW = indepW && allIndepW && (aspect <= 0 || allIndepH)
		}
		if !hFixedOwn {
			indepH = indepH && allIndepH && allIndepW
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
			return fw, fw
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
					return maxW, maxW
				}
				return min(max(insets.Left+insets.Right, cMinW), cMaxW), maxW
			}
			params := v.textParamsForRTL(tx, 0, rtl)
			if tx.src != nil && tx.src.Version() != tx.srcVer {
				params.Text = tx.src.String()
			}
			minTW, maxTW := v.textSys.IntrinsicWidths(params)
			minW = min(max(minTW+insets.Left+insets.Right, cMinW), cMaxW)
			maxW = min(max(maxTW+insets.Left+insets.Right, cMinW), cMaxW)
			return minW, maxW
		}
	}

	mw, _, _ := v.measureNode(id, math.MaxFloat32, availH, false, false, parentRTL)
	return mw, mw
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
