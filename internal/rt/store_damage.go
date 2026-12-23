package rt

import (
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

type localDamageRec struct {
	xfIdx uint16
	segID SegmentID
	rawXF uint16
	rect  geom.RectF
}

// flushPendingLocalDamageBeforeMaterialize projects prior-commit pending local damage
// whose xfIdx will be overwritten by materializeFrom into pendingWorldDmg using current transforms.
func (st *SceneStore) flushPendingLocalDamageBeforeMaterialize(work *scene.GPUScene, cutoffXF uint32) {
	if len(st.pendingLocalDmg) == 0 {
		return
	}
	kept := st.pendingLocalDmg[:0]
	for _, rec := range st.pendingLocalDmg {
		if rec.segID == 0 && uint32(rec.xfIdx) >= cutoffXF {
			st.appendWorldDamage(work, rec.xfIdx, rec.rect)
			continue
		}
		kept = append(kept, rec)
	}
	st.pendingLocalDmg = kept
}

// resolvePendingLocalDamage finalizes segment-deferred transform indices after txn.Order
// and materializeFrom have assigned final seg.globalBaseXF and seg.xfOff values.
func (st *SceneStore) resolvePendingLocalDamage() {
	for i := range st.pendingLocalDmg {
		rec := &st.pendingLocalDmg[i]
		if rec.segID == 0 {
			continue
		}
		if seg := st.byID[rec.segID]; seg != nil && seg.inOrder {
			rec.xfIdx = remapSegXF(rec.rawXF, seg, seg.globalBaseXF)
		} else {
			rec.rect = geom.RectF{}
		}
		rec.segID = 0
		rec.rawXF = 0
	}
}

func (st *SceneStore) applyTxnDirty(dirty *DirtyGrid, txn *SceneTxn, trackFirst bool) {
	if dirty == nil || txn == nil {
		return
	}
	if !txn.HasExplicitDamage || txn.FullDamage || (trackFirst && !st.dirtyApplied) {
		dirty.MarkFull()
	} else {
		for _, dr := range txn.DamageRects {
			dirty.MarkRect(dr)
		}
	}
	if trackFirst {
		st.dirtyApplied = true
	}
}

func (st *SceneStore) recordStagedLocalDamage(txn *SceneTxn) {
	if txn == nil || !txn.HasExplicitDamage || txn.FullDamage {
		return
	}
	for i := range txn.staged {
		ss := &txn.staged[i]
		if ss.id == 0 || len(ss.localDamage) == 0 {
			continue
		}
		var xfIdx uint16
		if seg := st.byID[ss.id]; seg != nil {
			xfIdx = seg.globalBaseXF
		}
		for _, lr := range ss.localDamage {
			st.pendingLocalDmg = append(st.pendingLocalDmg, localDamageRec{xfIdx: xfIdx, rect: lr})
		}
	}
}

func (st *SceneStore) appendWorldDamage(work *scene.GPUScene, xf uint16, r geom.RectF) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	if work != nil && int(xf) < len(work.Transforms) {
		if sr, ok := scene.ProjectRectH(work.Transforms[xf], r); ok {
			if sr.W > 0 && sr.H > 0 {
				st.pendingWorldDmg = append(st.pendingWorldDmg, sr)
			}
			return
		}
	}
	st.pendingWorldDmg = append(st.pendingWorldDmg, r)
}

// recordRangeDamage records bounds of work.Items[start:end] as either pre-mutation world
// damage (world == true) or deferred local damage projected on FlushLocalDamage (world == false).
func (st *SceneStore) recordRangeDamage(work *scene.GPUScene, start, end uint32, world bool) {
	if work == nil || end <= start {
		return
	}
	lim := min(int(end), min(len(work.Items), len(work.Bounds)))
	for i := int(start); i < lim; i++ {
		b := &work.Bounds[i]
		if b.LX1 <= b.LX0 || b.LY1 <= b.LY0 {
			continue
		}
		xf, _ := scene.UnpackXFFlags(work.Items[i].XFFlags)
		if world {
			st.appendWorldDamage(work, xf, cullBoundsRect(b))
		} else {
			st.pendingLocalDmg = append(st.pendingLocalDmg, localDamageRec{xfIdx: xf, rect: cullBoundsRect(b)})
		}
	}
}

// FlushLocalDamage projects L1-derived item damage and queued L2 LocalDamage through live transforms into dirty.
func (st *SceneStore) FlushLocalDamage(work *scene.GPUScene, dirty *DirtyGrid) {
	if st == nil || work == nil || dirty == nil {
		return
	}
	for _, wr := range st.pendingWorldDmg {
		if wr.W > 0 && wr.H > 0 {
			dirty.MarkRect(wr)
		}
	}
	for _, rec := range st.pendingLocalDmg {
		lr := rec.rect
		if lr.W <= 0 || lr.H <= 0 {
			continue
		}
		if int(rec.xfIdx) < len(work.Transforms) {
			if sr, ok := scene.ProjectRectH(work.Transforms[rec.xfIdx], lr); ok {
				dirty.MarkRect(sr)
			}
			continue
		}
		dirty.MarkRect(lr)
	}
	st.pendingWorldDmg = st.pendingWorldDmg[:0]
	st.pendingLocalDmg = st.pendingLocalDmg[:0]
}

func maxItemRadius(it *scene.Item) float32 {
	if _, fl := scene.UnpackXFFlags(it.XFFlags); fl&scene.FlagRadii4Packed != 0 {
		bits := math.Float32bits(it.Extra0)
		return float32(max(max(bits&0xff, (bits>>8)&0xff), max((bits>>16)&0xff, (bits>>24)&0xff)))
	}
	return max(it.Extra0, 0)
}

func rectHeightDiffStrip(oldIt, newIt *scene.Item, oldB, newB *scene.CullBounds) (geom.RectF, bool) {
	kind, _, _ := scene.UnpackItemKind(oldIt.Kind)
	if kind != scene.KindRect || oldIt.Kind != newIt.Kind || oldIt.XFFlags != newIt.XFFlags ||
		oldIt.ClipIdx != newIt.ClipIdx || oldIt.Color0 != newIt.Color0 || oldIt.Param != newIt.Param || oldIt.Extra0 != newIt.Extra0 ||
		oldIt.Geom[0] != newIt.Geom[0] || oldIt.Geom[1] != newIt.Geom[1] || oldIt.Geom[2] != newIt.Geom[2] || oldIt.Geom[3] == newIt.Geom[3] ||
		oldIt.Geom[2] <= 0 || oldIt.Geom[3] <= 0 || newIt.Geom[3] <= 0 ||
		oldB.SpanID != newB.SpanID || oldB.PSOBucket != newB.PSOBucket {
		return geom.RectF{}, false
	}
	maxR := maxItemRadius(oldIt)
	minH := min(oldIt.Geom[3], newIt.Geom[3])
	if maxR*2 > minH {
		return geom.RectF{}, false
	}
	pad := float64(maxR + max(oldIt.Param[0], 0) + 2)
	y0 := float64(oldIt.Geom[1]+minH) - pad
	y1 := float64(oldIt.Geom[1]+max(oldIt.Geom[3], newIt.Geom[3])) + pad
	return geom.RectF{X: float64(oldIt.Geom[0]) - pad, Y: y0, W: float64(oldIt.Geom[2]) + 2*pad, H: max(y1-y0, 0)}, true
}

func cullBoundsRect(b *scene.CullBounds) geom.RectF {
	return geom.RectF{X: float64(b.LX0), Y: float64(b.LY0), W: float64(b.LX1 - b.LX0), H: float64(b.LY1 - b.LY0)}
}

func (st *SceneStore) collectSegItemDamage(work *scene.GPUScene, seg *storeSeg, p *segPayload, recordDamage bool) (itemsChanged, glyphsChanged, paramsChanged bool) {
	glyphsChanged = !slices.Equal(seg.Glyphs, p.Glyphs) || !slices.Equal(seg.GlyphMetrics, p.GlyphMetrics)
	paramsChanged = (len(seg.Params) > 0 || len(p.Params) > 0) && !slices.Equal(seg.Params, p.Params)
	brushesDiff := (len(seg.Brushes) > 0 || len(p.Brushes) > 0 || len(seg.GradStops) > 0 || len(p.GradStops) > 0) &&
		(!slices.Equal(seg.Brushes, p.Brushes) || !slices.Equal(seg.GradStops, p.GradStops))
	transformsDiff := (len(seg.Transforms) > 0 || len(p.Transforms) > 0) &&
		(!slices.Equal(seg.Transforms, p.Transforms) || !slices.Equal(seg.TransformNodes, p.TransformNodes))
	clipsDiff := (len(seg.Clips) > 0 || len(p.Clips) > 0) && !slices.Equal(seg.Clips, p.Clips)
	customBindsDiff := (len(seg.CustomBindings) > 0 || len(p.CustomBindings) > 0) && !slices.Equal(seg.CustomBindings, p.CustomBindings)

	itemPayloadDiff := func(it *scene.Item) bool {
		kind, pid, _ := scene.UnpackItemKind(it.Kind)
		return (glyphsChanged && (kind == scene.KindGlyphRun || kind == scene.KindGlyph)) ||
			(brushesDiff && kind == scene.KindGradient) ||
			(paramsChanged && pid != 0)
	}
	itemUsesLocalXF := func(xfFlags uint32, xfStart uint16, xfLen int) bool {
		if xfLen == 0 {
			return false
		}
		raw, _ := scene.UnpackXFFlags(xfFlags)
		return raw >= xfStart && int(raw-xfStart) < xfLen
	}
	itemUsesLocalClip := func(clipIdx int32, clipStart int32, clipLen int) bool {
		if clipLen == 0 || clipIdx == scene.ClipNone {
			return false
		}
		return clipIdx >= clipStart && int(clipIdx-clipStart) < clipLen
	}
	itemAuxDiff := func(oi, ni *scene.Item) bool {
		if transformsDiff && (itemUsesLocalXF(oi.XFFlags, seg.XFStart, len(seg.Transforms)) ||
			itemUsesLocalXF(ni.XFFlags, p.XFStart, len(p.Transforms)) ||
			itemUsesLocalClip(oi.ClipIdx, seg.ClipStart, len(seg.Clips)) ||
			itemUsesLocalClip(ni.ClipIdx, p.ClipStart, len(p.Clips))) {
			return true
		}
		if clipsDiff && (itemUsesLocalClip(oi.ClipIdx, seg.ClipStart, len(seg.Clips)) ||
			itemUsesLocalClip(ni.ClipIdx, p.ClipStart, len(p.Clips))) {
			return true
		}
		if customBindsDiff {
			ok, _, _ := scene.UnpackItemKind(oi.Kind)
			nk, _, _ := scene.UnpackItemKind(ni.Kind)
			if ok == scene.KindCustom || nk == scene.KindCustom {
				return true
			}
		}
		return false
	}
	resolveOldXF := func(xfFlags uint32) uint16 {
		raw, _ := scene.UnpackXFFlags(xfFlags)
		return remapSegXF(raw, seg, seg.globalBaseXF)
	}
	oldItemRect := func(i int) (geom.RectF, bool) {
		r := cullBoundsRect(&seg.Bounds[i])
		liveDiff := false
		if work != nil {
			if slot := int(seg.itemStart) + i; slot < len(work.Bounds) {
				wb := work.Bounds[slot]
				sb := seg.Bounds[i]
				if wb.LX0 != sb.LX0 || wb.LY0 != sb.LY0 || wb.LX1 != sb.LX1 || wb.LY1 != sb.LY1 {
					liveDiff = true
					wr := cullBoundsRect(&wb)
					if wr.W > 0 && wr.H > 0 {
						if r.W > 0 && r.H > 0 {
							r = unionRectF(r, wr)
						} else {
							r = wr
						}
					}
				}
			}
		}
		return r, liveDiff
	}
	addOldWorldDmg := func(xf uint16, r geom.RectF) {
		if recordDamage {
			st.appendWorldDamage(work, xf, r)
		}
	}
	addNewLocalDmg := func(xfFlags uint32, r geom.RectF) {
		if recordDamage && r.W > 0 && r.H > 0 {
			raw, _ := scene.UnpackXFFlags(xfFlags)
			st.pendingLocalDmg = append(st.pendingLocalDmg, localDamageRec{segID: seg.id, rawXF: raw, rect: r})
		}
	}

	oldN, newN := len(seg.Items), len(p.Items)
	if oldN == newN && oldN == len(seg.Bounds) && newN == len(p.Bounds) {
		for i := range oldN {
			oi, ni := &seg.Items[i], &p.Items[i]
			ob, nb := &seg.Bounds[i], &p.Bounds[i]
			pDiff := itemPayloadDiff(ni)
			auxDiff := itemAuxDiff(oi, ni)
			if *oi == *ni && *ob == *nb && !pDiff {
				if auxDiff {
					oldR, _ := oldItemRect(i)
					addOldWorldDmg(resolveOldXF(oi.XFFlags), oldR)
					addNewLocalDmg(ni.XFFlags, cullBoundsRect(nb))
				}
				continue
			}
			itemsChanged = true
			oldR, liveDiff := oldItemRect(i)
			if !pDiff && !auxDiff && !liveDiff {
				if strip, ok := rectHeightDiffStrip(oi, ni, ob, nb); ok {
					addNewLocalDmg(ni.XFFlags, strip)
					continue
				}
			}
			addOldWorldDmg(resolveOldXF(oi.XFFlags), oldR)
			addNewLocalDmg(ni.XFFlags, cullBoundsRect(nb))
		}
		return itemsChanged, glyphsChanged, paramsChanged
	}

	itemsChanged = true
	prefix := 0
	for prefix < oldN && prefix < newN && prefix < len(seg.Bounds) && prefix < len(p.Bounds) &&
		seg.Items[prefix] == p.Items[prefix] && seg.Bounds[prefix] == p.Bounds[prefix] &&
		!itemPayloadDiff(&p.Items[prefix]) && !itemAuxDiff(&seg.Items[prefix], &p.Items[prefix]) {
		prefix++
	}
	oldEnd, newEnd := oldN, newN
	for oldEnd > prefix && newEnd > prefix && oldEnd-1 < len(seg.Bounds) && newEnd-1 < len(p.Bounds) &&
		seg.Items[oldEnd-1] == p.Items[newEnd-1] && seg.Bounds[oldEnd-1] == p.Bounds[newEnd-1] &&
		!itemPayloadDiff(&p.Items[newEnd-1]) && !itemAuxDiff(&seg.Items[oldEnd-1], &p.Items[newEnd-1]) {
		oldEnd--
		newEnd--
	}
	for i := prefix; i < oldEnd && i < len(seg.Bounds); i++ {
		oldR, _ := oldItemRect(i)
		addOldWorldDmg(resolveOldXF(seg.Items[i].XFFlags), oldR)
	}
	for i := prefix; i < newEnd && i < len(p.Bounds); i++ {
		addNewLocalDmg(p.Items[i].XFFlags, cullBoundsRect(&p.Bounds[i]))
	}
	return itemsChanged, glyphsChanged, paramsChanged
}

func (st *SceneStore) recordSharedXFDamage(work *scene.GPUScene, meta *SceneMeta, txn *SceneTxn) {
	nWF := len(work.Transforms)
	if nWF == 0 {
		return
	}
	if cap(st.xfDirtyScratch) < nWF {
		st.xfDirtyScratch = make([]bool, nWF)
	} else {
		st.xfDirtyScratch = st.xfDirtyScratch[:nWF]
		clear(st.xfDirtyScratch)
	}
	anyXFDirty := false
	limitXF := min(len(st.sharedXFs), len(txn.Transforms))
	hasNodeCmp := len(st.sharedXFNodes) == len(st.sharedXFs) && len(txn.TransformNodes) == len(txn.Transforms)
	for i := 0; i < limitXF && i < nWF; i++ {
		if st.sharedXFs[i] != txn.Transforms[i] || (hasNodeCmp && st.sharedXFNodes[i] != txn.TransformNodes[i]) {
			st.xfDirtyScratch[i] = true
			anyXFDirty = true
		}
	}
	for i := limitXF; i < len(st.sharedXFs) && i < nWF; i++ {
		st.xfDirtyScratch[i] = true
		anyXFDirty = true
	}
	for i := 1; i < len(meta.TransformNodes) && i < nWF; i++ {
		if par := int(meta.TransformNodes[i].Parent); par < nWF && st.xfDirtyScratch[par] {
			st.xfDirtyScratch[i] = true
			anyXFDirty = true
		}
	}

	nClips := len(work.Clips)
	if cap(st.clipDirtyScratch) < nClips {
		st.clipDirtyScratch = make([]bool, nClips)
	} else {
		st.clipDirtyScratch = st.clipDirtyScratch[:nClips]
		clear(st.clipDirtyScratch)
	}
	anyClipDirty := false
	for i := 0; i < len(st.sharedClips) && i < nClips; i++ {
		if i >= len(txn.Clips) || st.sharedClips[i] != txn.Clips[i] {
			st.clipDirtyScratch[i] = true
			anyClipDirty = true
		}
	}
	for i := 0; i < nClips; i++ {
		c := work.Clips[i]
		if (c.ParentIdx >= 0 && int(c.ParentIdx) < nClips && st.clipDirtyScratch[c.ParentIdx]) ||
			(int(c.XFIdx) < nWF && st.xfDirtyScratch[c.XFIdx]) {
			st.clipDirtyScratch[i] = true
			anyClipDirty = true
		}
	}
	if !anyXFDirty && !anyClipDirty {
		return
	}

	for _, id := range st.order {
		if seg := st.byID[id]; seg != nil && seg.inOrder && st.recordSharedSegDamage(work, seg, true) {
			seg.sharedMoved = true
		}
	}
}

func (st *SceneStore) recordSharedSegDamage(work *scene.GPUScene, seg *storeSeg, world bool) bool {
	nWF, nClips := len(st.xfDirtyScratch), len(st.clipDirtyScratch)
	if (int(seg.globalBaseXF) < nWF && st.xfDirtyScratch[seg.globalBaseXF]) ||
		(seg.globalBaseClip >= 0 && int(seg.globalBaseClip) < nClips && st.clipDirtyScratch[seg.globalBaseClip]) {
		st.recordRangeDamage(work, seg.itemStart, seg.itemEnd, world)
		return true
	}
	moved := false
	lim := min(int(seg.itemEnd), len(work.Items))
	for i := int(seg.itemStart); i < lim; i++ {
		xf, _ := scene.UnpackXFFlags(work.Items[i].XFFlags)
		cl := work.Items[i].ClipIdx
		if (int(xf) < nWF && st.xfDirtyScratch[xf]) || (cl >= 0 && int(cl) < nClips && st.clipDirtyScratch[cl]) {
			st.recordRangeDamage(work, uint32(i), uint32(i+1), world)
			moved = true
		}
	}
	return moved
}
