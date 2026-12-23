package ui

import "math"

type gridTrackState struct {
	kind       TrackKind
	minVal     float32
	maxVal     float32
	fr         float32
	fitLimit   float32
	size       float32
	pos        float32
	maxAscent  float32
	maxDescent float32
	hasBase    bool
	frozen     bool
}

type gridItemState struct {
	id          NodeID
	col         uint16
	row         uint16
	colSpan     uint16
	rowSpan     uint16
	hasCol      bool
	hasRow      bool
	prevX       float32
	prevY       float32
	prevW       float32
	prevH       float32
	measH       float32
	baseline    float32
	sizeChanged bool
}

func (v *Root) gridCellPlacement(ch NodeID) (colStart, rowStart, colSpan, rowSpan uint16) {
	st := v.sty(ch)
	colSpan, rowSpan = max(st.GridColSpan, 1), max(st.GridRowSpan, 1)
	if st.GridColStart > 0 {
		colStart = uint16(st.GridColStart)
	}
	if st.GridRowStart > 0 {
		rowStart = uint16(st.GridRowStart)
	}
	return colStart, rowStart, colSpan, rowSpan
}

func gridOccBitIdx(col, row, fixedDim int, colMajor bool) int {
	if colMajor {
		return col*fixedDim + row
	}
	return row*fixedDim + col
}

func (v *Root) ensureGridOccBits(occBase, maxBit int) {
	needWords := (maxBit + 64) / 64
	for len(v.gridOccScratch)-occBase < needWords {
		v.gridOccScratch = append(v.gridOccScratch, 0)
	}
}

func (v *Root) gridOccFree(occBase, col, row, colSpan, rowSpan, fixedDim int, colMajor bool) bool {
	for dr := range rowSpan {
		for dc := range colSpan {
			bit := gridOccBitIdx(col+dc, row+dr, fixedDim, colMajor)
			wIdx := occBase + bit/64
			if wIdx < len(v.gridOccScratch) && v.gridOccScratch[wIdx]&(uint64(1)<<(uint(bit)&63)) != 0 {
				return false
			}
		}
	}
	return true
}

func (v *Root) gridOccMark(occBase, col, row, colSpan, rowSpan, fixedDim int, colMajor bool) {
	maxBit := (row+rowSpan-1)*fixedDim + (col + colSpan - 1)
	if colMajor {
		maxBit = (col+colSpan-1)*fixedDim + (row + rowSpan - 1)
	}
	v.ensureGridOccBits(occBase, maxBit)
	for dr := range rowSpan {
		for dc := range colSpan {
			bit := gridOccBitIdx(col+dc, row+dr, fixedDim, colMajor)
			v.gridOccScratch[occBase+bit/64] |= uint64(1) << (uint(bit) & 63)
		}
	}
}

func makeGridTrackState(t Track) gridTrackState {
	switch t.Kind {
	case TrackKindFixed:
		fv := max(t.Min, 0)
		return gridTrackState{kind: TrackKindFixed, minVal: fv, maxVal: fv, size: fv}
	case TrackKindFr:
		return gridTrackState{kind: TrackKindFr, maxVal: math.MaxFloat32, fr: max(t.Min, 0)}
	case TrackKindFitContent:
		return gridTrackState{kind: TrackKindFitContent, fitLimit: max(t.Max, 0)}
	case TrackKindMinMax:
		mn := max(t.Min, 0)
		return gridTrackState{kind: TrackKindMinMax, minVal: mn, maxVal: max(t.Max, mn)}
	default:
		return gridTrackState{kind: t.Kind}
	}
}

func distributeSpanDeficit(tracks []gridTrackState, start, span int, gap, want float32, preferFr bool) {
	if span <= 1 {
		return
	}
	var cur float32
	flexCount := 0
	for i := start; i < start+span; i++ {
		if i > start {
			cur += gap
		}
		cur += tracks[i].minVal
		if tracks[i].kind != TrackKindFixed && (!preferFr || tracks[i].kind == TrackKindFr || tracks[i].kind == TrackKindAuto || tracks[i].kind == TrackKindMinMax) {
			flexCount++
		}
	}
	rem := want - cur
	if rem <= 1e-4 {
		return
	}
	if flexCount == 0 {
		for i := start; i < start+span; i++ {
			if tracks[i].kind != TrackKindFixed {
				flexCount++
			}
		}
	}
	if flexCount == 0 {
		return
	}
	share := rem / float32(flexCount)
	for i := start; i < start+span; i++ {
		tr := &tracks[i]
		switch tr.kind {
		case TrackKindFixed:
			continue
		case TrackKindMinMax:
			tr.minVal += min(share, max(tr.maxVal-tr.minVal, 0))
		case TrackKindFitContent:
			tr.minVal += min(share, max(tr.fitLimit-tr.minVal, 0))
			tr.maxVal = max(tr.maxVal, tr.minVal)
		default:
			tr.minVal += share
			if tr.kind != TrackKindFr {
				tr.maxVal = max(tr.maxVal, tr.minVal)
			}
		}
	}
}

func resolveGridTracks(tracks []gridTrackState, avail, gap float32, hug, hasFr bool) float32 {
	n := len(tracks)
	if n == 0 {
		return 0
	}
	var totalGaps float32
	if n > 1 && gap > 0 {
		totalGaps = gap * float32(n-1)
	}

	var nonFrBase, totalDesiredAuto, totalFr float32
	for i := range tracks {
		tr := &tracks[i]
		switch tr.kind {
		case TrackKindFixed, TrackKindMinContent:
			tr.size = tr.minVal
			nonFrBase += tr.size
		case TrackKindMaxContent:
			tr.size = tr.maxVal
			nonFrBase += tr.size
		case TrackKindFitContent:
			tr.size = max(tr.minVal, min(tr.maxVal, tr.fitLimit))
			nonFrBase += tr.size
		case TrackKindMinMax:
			tr.size = tr.minVal
			nonFrBase += tr.size
			if !hasFr {
				totalDesiredAuto += max(tr.maxVal-tr.minVal, 0)
			}
		case TrackKindAuto:
			tr.size = tr.maxVal
			nonFrBase += tr.minVal
			totalDesiredAuto += max(tr.maxVal-tr.minVal, 0)
		case TrackKindFr:
			tr.size = tr.minVal
			totalFr += tr.fr
		}
	}

	remForAuto := max(avail-totalGaps-nonFrBase, 0)
	for i := range tracks {
		tr := &tracks[i]
		if !hug && (tr.kind == TrackKindAuto || (!hasFr && tr.kind == TrackKindMinMax)) {
			des := max(tr.maxVal-tr.minVal, 0)
			if totalDesiredAuto > remForAuto && totalDesiredAuto > 1e-4 {
				tr.size = tr.minVal + des*(remForAuto/totalDesiredAuto)
			} else {
				tr.size = tr.maxVal
			}
		} else if tr.kind == TrackKindMinMax {
			tr.size = min(max(tr.minVal, tr.fitLimit), tr.maxVal)
		}
	}

	var nonFrSum float32
	for i := range tracks {
		if tracks[i].kind != TrackKindFr {
			nonFrSum += tracks[i].size
		}
	}
	if totalFr > 0 {
		if hug {
			var frUnit float32
			for i := range tracks {
				if tr := &tracks[i]; tr.kind == TrackKindFr && tr.fr > 0 {
					frUnit = max(frUnit, max(tr.minVal, tr.fitLimit)/tr.fr)
				}
			}
			for i := range tracks {
				if tr := &tracks[i]; tr.kind == TrackKindFr {
					tr.size = max(tr.minVal, tr.fr*frUnit)
				}
			}
		} else {
			rem, remFr := max(avail-totalGaps-nonFrSum, 0), totalFr
			for iter := 0; iter < n && remFr > 1e-4; iter++ {
				froze, unit := false, rem/remFr
				for i := range tracks {
					if tr := &tracks[i]; tr.kind == TrackKindFr && !tr.frozen && tr.fr*unit < tr.minVal {
						tr.frozen, tr.size, froze = true, tr.minVal, true
						rem = max(rem-tr.minVal, 0)
						remFr -= tr.fr
					}
				}
				if !froze {
					unit = 0
					if remFr > 1e-4 {
						unit = rem / remFr
					}
					for i := range tracks {
						if tr := &tracks[i]; tr.kind == TrackKindFr && !tr.frozen {
							tr.size = tr.fr * unit
						}
					}
					break
				}
			}
		}
	}

	pos := float32(0)
	for i := range tracks {
		if i > 0 {
			pos += gap
		}
		tracks[i].pos = pos
		pos += tracks[i].size
	}
	return pos
}

func (v *Root) buildGridPlacement(parent NodeID, g gridTracksState, hasGrid bool) (itemBase, numCols, numRows int, colMajor bool) {
	itemBase, occBase := len(v.gridItemScratch), len(v.gridOccScratch)
	flow := v.sty(parent).GridFlow
	colMajor = flow == GridFlowColumn || flow == GridFlowColumnDense
	dense := flow == GridFlowRowDense || flow == GridFlowColumnDense
	expCols, expRows := 1, 1
	if hasGrid {
		expCols, expRows = max(len(g.cols), 1), max(len(g.rows), 1)
	}
	for ch := v.hdr(parent).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch) || v.isEffectiveFloat(ch) {
			continue
		}
		cs, rs, cw, rh := v.gridCellPlacement(ch)
		it := gridItemState{id: ch, colSpan: cw, rowSpan: rh, hasCol: cs > 0, hasRow: rs > 0}
		if cs > 0 {
			it.col = cs - 1
		}
		if rs > 0 {
			it.row = rs - 1
		}
		expCols, expRows = max(expCols, int(it.col+it.colSpan)), max(expRows, int(it.row+it.rowSpan))
		v.gridItemScratch = append(v.gridItemScratch, it)
	}
	items := v.gridItemScratch[itemBase:]
	if len(items) == 0 {
		v.gridOccScratch = v.gridOccScratch[:occBase]
		return itemBase, 0, 0, colMajor
	}
	numCols, numRows = expCols, expRows
	fixedDim := numCols
	if colMajor {
		fixedDim = numRows
	}
	for i := range items {
		if it := &items[i]; it.hasCol && it.hasRow {
			c, r, cw, rh := int(it.col), int(it.row), int(it.colSpan), int(it.rowSpan)
			v.gridOccMark(occBase, c, r, cw, rh, fixedDim, colMajor)
			numCols, numRows = max(numCols, c+cw), max(numRows, r+rh)
		}
	}
	curPrim, curSec := 0, 0
	for i := range items {
		it := &items[i]
		if it.hasCol && it.hasRow {
			continue
		}
		primSpan, secSpan, hasPrim, hasSec, expPrim, expSec := int(it.colSpan), int(it.rowSpan), it.hasCol, it.hasRow, int(it.col), int(it.row)
		if colMajor {
			primSpan, secSpan, hasPrim, hasSec, expPrim, expSec = secSpan, primSpan, hasSec, hasPrim, expSec, expPrim
		}
		p, s := curPrim, curSec
		if dense {
			p, s = 0, 0
		}
		if hasSec {
			s, p = expSec, 0
		}
		if hasPrim {
			p = expPrim
			if p < curPrim && !dense && !hasSec {
				s++
			}
		}
		for {
			col, row, cw, rh := p, s, primSpan, secSpan
			if colMajor {
				col, row, cw, rh = s, p, secSpan, primSpan
			}
			if !hasPrim && p+primSpan > fixedDim {
				p = 0
				s++
				continue
			}
			if v.gridOccFree(occBase, col, row, cw, rh, fixedDim, colMajor) {
				it.col, it.row = uint16(col), uint16(row)
				v.gridOccMark(occBase, col, row, cw, rh, fixedDim, colMajor)
				numCols, numRows = max(numCols, col+cw), max(numRows, row+rh)
				break
			}
			if hasPrim {
				s++
			} else {
				p++
			}
		}
		if !dense {
			curSec, curPrim = s, p+primSpan
			if curPrim >= fixedDim {
				curPrim = 0
				curSec++
			}
		}
	}
	v.gridOccScratch = v.gridOccScratch[:occBase]
	return itemBase, numCols, numRows, colMajor
}

func (v *Root) layoutGrid(parent NodeID, rtl bool, insets Edge, innerW, innerH float32, hugW, hugH bool) (usedW, usedH, outBaseline float32, hasFloat bool) {
	return v.solveGrid(parent, rtl, insets, innerW, innerH, hugW, hugH, false)
}

func (v *Root) measureGrid(parent NodeID, rtl bool, insets Edge, innerW, innerH float32, hugW, hugH bool) (usedW, usedH, outBaseline float32) {
	w, h, base, _ := v.solveGrid(parent, rtl, insets, innerW, innerH, hugW, hugH, true)
	return w, h, base
}

func gridSpanExtent(tracks []gridTrackState, start, span int, gap float32) float32 {
	var total float32
	for i := start; i < start+span; i++ {
		if i > start {
			total += gap
		}
		total += tracks[i].size
	}
	return total
}

func (v *Root) solveGrid(parent NodeID, rtl bool, insets Edge, innerW, innerH float32, hugW, hugH, measureOnly bool) (usedW, usedH, outBaseline float32, hasFloat bool) {
	hdr, st := v.hdr(parent), v.sty(parent)
	g, hasGrid := v.grids[parent]
	colGap, rowGap := st.GapCol, st.GapRow

	mainAl := resolveAlign(st.MainAlign, AlignStretch)
	crossAl := resolveAlign(st.CrossAlign, AlignStretch)

	for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		if !measureOnly && (v.hdr(ch).Flags&nodeFlagCollapsed != 0 || v.isTransparentEmptyScope(ch)) {
			v.layoutNodeAt(ch, 0, 0, 0, 0, true, true, true, rtl)
		} else if v.isEffectiveFloat(ch) {
			hasFloat = true
		}
	}

	itemBase, numCols, numRows, _ := v.buildGridPlacement(parent, g, hasGrid)
	numItems := len(v.gridItemScratch) - itemBase
	if numItems == 0 {
		v.gridItemScratch = v.gridItemScratch[:itemBase]
		return 0, 0, 0, hasFloat
	}

	trackBase := len(v.gridTrackScratch)
	var colTmpls, rowTmpls []Track
	autoCol, autoRow := TrackAuto(), TrackAuto()
	if hasGrid {
		colTmpls, rowTmpls, autoCol, autoRow = g.cols, g.rows, g.autoCol, g.autoRow
	}

	appendTracks := func(count int, tmpls []Track, auto Track) bool {
		hasFr := false
		for i := range count {
			t := auto
			if i < len(tmpls) {
				t = tmpls[i]
			}
			if t.Kind == TrackKindFr {
				hasFr = true
			}
			v.gridTrackScratch = append(v.gridTrackScratch, makeGridTrackState(t))
		}
		return hasFr
	}
	hasColFr := appendTracks(numCols, colTmpls, autoCol)
	rowTrackOff := len(v.gridTrackScratch)
	hasRowFr := appendTracks(numRows, rowTmpls, autoRow)

	maxColSpan := 1
	for i := range numItems {
		it := v.gridItemScratch[itemBase+i]
		maxColSpan = max(maxColSpan, int(it.colSpan))
		if trCol := v.gridTrackScratch[trackBase+int(it.col)]; it.colSpan == 1 && trCol.kind != TrackKindFixed && (hugW || trCol.kind != TrackKindFr) {
			minW, maxW := v.intrinsicWidths(it.id, innerH, rtl)
			if szW := v.effectiveAxis(it.id, 0); szW.Kind() == SizePercent && !hugW && innerW < layoutUnbounded {
				pw := resolveAxis(szW, innerW, false)
				minW, maxW = pw, pw
			}
			tr := &v.gridTrackScratch[trackBase+int(it.col)]
			switch tr.kind {
			case TrackKindFr:
				tr.fitLimit = max(tr.fitLimit, minW)
				tr.maxVal = max(tr.maxVal, maxW)
			case TrackKindMinMax:
				tr.minVal = max(tr.minVal, min(minW, tr.maxVal))
				tr.fitLimit = max(tr.fitLimit, min(maxW, tr.maxVal))
			default:
				tr.minVal = max(tr.minVal, minW)
				tr.maxVal = max(tr.maxVal, maxW)
			}
		}
	}
	for span := 2; span <= maxColSpan; span++ {
		for i := range numItems {
			it := v.gridItemScratch[itemBase+i]
			if int(it.colSpan) != span {
				continue
			}
			minW, maxW := v.intrinsicWidths(it.id, innerH, rtl)
			cols := v.gridTrackScratch[trackBase : trackBase+numCols]
			distributeSpanDeficit(cols, int(it.col), span, colGap, minW, false)
			var curMax float32
			for c := int(it.col); c < int(it.col)+span; c++ {
				if c > int(it.col) {
					curMax += colGap
				}
				curMax += cols[c].maxVal
			}
			if maxW > curMax {
				autoCnt := 0
				for c := int(it.col); c < int(it.col)+span; c++ {
					if cols[c].kind == TrackKindAuto || cols[c].kind == TrackKindMaxContent {
						autoCnt++
					}
				}
				if autoCnt > 0 {
					add := (maxW - curMax) / float32(autoCnt)
					for c := int(it.col); c < int(it.col)+span; c++ {
						if cols[c].kind == TrackKindAuto || cols[c].kind == TrackKindMaxContent {
							cols[c].maxVal += add
						}
					}
				}
			}
		}
	}

	cols := v.gridTrackScratch[trackBase : trackBase+numCols]
	usedW = resolveGridTracks(cols, innerW, colGap, hugW, hasColFr)
	targetW := innerW
	if hugW {
		targetW = usedW
	}

	maxRowSpan := 1
	for i := range numItems {
		it := v.gridItemScratch[itemBase+i]
		maxRowSpan = max(maxRowSpan, int(it.rowSpan))
		spanW := gridSpanExtent(v.gridTrackScratch[trackBase:trackBase+numCols], int(it.col), int(it.colSpan), colGap)
		chSt := v.sty(it.id)
		prevRect := v.box(it.id).Rect
		szW, szH := v.effectiveAxis(it.id, 0), v.effectiveAxis(it.id, 1)
		caH := mainAl
		if chSt.HasAlignSelf {
			caH = resolveAlign(chSt.AlignSelf, mainAl)
		}
		fillW := szW.Kind() == SizeFill || (caH == AlignStretch && szW.Kind() == SizeAuto)

		var cw, chSz, cBase float32
		if measureOnly {
			cw, chSz, cBase = v.measureNode(it.id, spanW, innerH, fillW, false, rtl)
			if cBase <= 0 {
				cBase = chSz
			}
		} else {
			caV := crossAl
			if chSt.HasAlignSelf {
				caV = resolveAlign(chSt.AlignSelf, crossAl)
			}
			fillH := szH.Kind() == SizeFill || (caV == AlignStretch && szH.Kind() == SizeAuto)
			rowHAvail, forceRowH := innerH, false
			if it.rowSpan == 1 && v.gridTrackScratch[rowTrackOff+int(it.row)].kind == TrackKindFixed {
				rowHAvail = v.gridTrackScratch[rowTrackOff+int(it.row)].size
				forceRowH = fillH
			} else if szH.Kind() == SizeFill || szH.Kind() == SizePercent {
				rowHAvail = 0
			}
			prevDef := v.saveDeferWindow()
			v.deferClipActive = false
			v.layoutNodeAt(it.id, 0, 0, spanW, rowHAvail, fillW, forceRowH, false, rtl)
			v.restoreDeferWindow(prevDef)
			cr := v.box(it.id).Rect
			cw, chSz = cr[2], cr[3]
			cBase = v.nodeBaseline(it.id)
			if cBase <= 0 {
				cBase = cr[3]
			}
		}
		it.prevX, it.prevY, it.prevW, it.prevH = prevRect[0], prevRect[1], prevRect[2], prevRect[3]
		it.measH = chSz
		it.baseline, it.sizeChanged = cBase, prevRect[2] != cw || prevRect[3] != chSz
		v.gridItemScratch[itemBase+i] = it

		if it.rowSpan == 1 {
			if tr := &v.gridTrackScratch[rowTrackOff+int(it.row)]; tr.kind != TrackKindFixed {
				switch tr.kind {
				case TrackKindMinMax:
					if chSz > tr.minVal {
						tr.minVal = min(chSz, tr.maxVal)
						tr.fitLimit = max(tr.fitLimit, min(chSz, tr.maxVal))
					}
				case TrackKindFitContent:
					tr.maxVal = max(tr.maxVal, chSz)
					if capped := min(chSz, tr.fitLimit); capped > tr.minVal {
						tr.minVal = capped
					}
				default:
					if chSz > tr.minVal {
						tr.minVal, tr.fitLimit = chSz, chSz
					}
					if tr.kind != TrackKindFr {
						tr.maxVal = max(tr.maxVal, chSz)
					}
				}
			}
		}
	}

	rows := v.gridTrackScratch[rowTrackOff : rowTrackOff+numRows]
	for span := 2; span <= maxRowSpan; span++ {
		for i := range numItems {
			if it := v.gridItemScratch[itemBase+i]; int(it.rowSpan) == span {
				distributeSpanDeficit(rows, int(it.row), span, rowGap, it.measH, false)
			}
		}
	}
	usedH = resolveGridTracks(rows, innerH, rowGap, hugH, hasRowFr)

	for i := range numItems {
		it := v.gridItemScratch[itemBase+i]
		if it.rowSpan != 1 || int(it.row) >= numRows {
			continue
		}
		ca := crossAl
		if v.sty(it.id).HasAlignSelf {
			ca = resolveAlign(v.sty(it.id).AlignSelf, crossAl)
		}
		if ca == AlignBaseline {
			r := &rows[it.row]
			r.hasBase = true
			r.maxAscent = max(r.maxAscent, it.baseline)
			r.maxDescent = max(r.maxDescent, it.measH-it.baseline)
		}
	}
	if !hasRowFr {
		expandedAny := false
		for r := range rows {
			if rows[r].hasBase && rows[r].kind != TrackKindFixed {
				if need := rows[r].maxAscent + rows[r].maxDescent; need > rows[r].size {
					usedH += need - rows[r].size
					rows[r].size = need
					expandedAny = true
				}
			}
		}
		if expandedAny {
			curPos := float32(0)
			for r := range rows {
				rows[r].pos = curPos
				curPos += rows[r].size + rowGap
			}
		}
	}
	var firstRowBase float32
	if numRows > 0 && rows[0].hasBase {
		firstRowBase = insets.Top + rows[0].maxAscent
	} else {
		firstRowBase = insets.Top + v.gridItemScratch[itemBase].baseline
	}

	if measureOnly {
		v.gridTrackScratch = v.gridTrackScratch[:trackBase]
		v.gridItemScratch = v.gridItemScratch[:itemBase]
		return usedW, usedH, firstRowBase, hasFloat
	}

	for i := range numItems {
		it := v.gridItemScratch[itemBase+i]
		cols = v.gridTrackScratch[trackBase : trackBase+numCols]
		rows = v.gridTrackScratch[rowTrackOff : rowTrackOff+numRows]

		cellX := cols[it.col].pos
		spanW := gridSpanExtent(cols, int(it.col), int(it.colSpan), colGap)
		if rtl {
			cellX = targetW - (cellX + spanW)
		}
		cellX += insets.Left
		cellY := insets.Top + rows[it.row].pos
		spanH := gridSpanExtent(rows, int(it.row), int(it.rowSpan), rowGap)

		chSt := v.sty(it.id)
		axH, axV := mainAl, crossAl
		if chSt.HasAlignSelf {
			axH, axV = resolveAlign(chSt.AlignSelf, mainAl), resolveAlign(chSt.AlignSelf, crossAl)
		}
		axH = flipRTLAlign(axH, rtl)

		szW, szH := v.effectiveAxis(it.id, 0), v.effectiveAxis(it.id, 1)
		fillW := szW.Kind() == SizeFill || (axH == AlignStretch && szW.Kind() == SizeAuto)
		fillH := szH.Kind() == SizeFill || (axV == AlignStretch && szH.Kind() == SizeAuto)
		pctH := szH.Kind() == SizePercent && spanH > 0 && (it.rowSpan > 1 || rows[it.row].kind != TrackKindFixed)
		cr := v.box(it.id).Rect
		if (fillH && cr[3] != spanH) || (fillW && cr[2] != spanW) || pctH {
			if v.deferClipActive {
				prevDef := v.saveDeferWindow()
				if (fillW || axH == AlignStart) && (fillH || axV == AlignStart) {
					v.shiftDeferWindow(cellX, cellY)
				} else {
					v.deferClipActive = false
				}
				v.layoutNodeAt(it.id, cellX, cellY, spanW, spanH, fillW, fillH, false, rtl)
				v.restoreDeferWindow(prevDef)
			} else {
				v.layoutNodeAt(it.id, cellX, cellY, spanW, spanH, fillW, fillH, false, rtl)
			}
			cr = v.box(it.id).Rect
		}

		offX := crossAlignOffset(axH, cr[2], spanW)
		offY := crossAlignOffset(axV, cr[3], spanH)
		if axV == AlignBaseline && it.rowSpan == 1 && int(it.row) < numRows && rows[it.row].hasBase {
			offY = rows[it.row].maxAscent - it.baseline
		}
		v.box(it.id).Rect[0], v.box(it.id).Rect[1] = cellX+offX, cellY+offY
	}

	v.gridTrackScratch = v.gridTrackScratch[:trackBase]
	v.gridItemScratch = v.gridItemScratch[:itemBase]
	return usedW, usedH, firstRowBase, hasFloat
}
