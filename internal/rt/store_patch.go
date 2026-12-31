// Isolated in-place segment patch fast-path boundary for SceneStore.
//
// Invariants:
//   - Zero-allocation hot path: when canPatchInPlace holds, segment mutations overwrite
//     pre-allocated GPUScene/SceneMeta pool slots in-place without re-materializing or
//     re-indexing unchanged segments.
//   - Capacity headroom: segments that fail in-place patching (or are flagged Dynamic)
//     set needsHeadroom so the next materialization allocates slack via segPoolSlack
//     (2x or +minPad), letting subsequent edits stay in-place.
//   - Dirty ranges only: item, glyph, and param edits emit minimal scene.PoolRange entries
//     rather than marking FullPoolDirty (except custom bindings changes), and shared
//     transforms/clips/layerOps are immutable along this path.
package rt

import (
	"math"
	"slices"

	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt/hit"
)

func (st *SceneStore) canPatchInPlace(seg *storeSeg, p *segPayload) bool {
	if !seg.inOrder ||
		seg.DevOn != p.DevOn ||
		len(p.Items) > int(seg.itemCap) ||
		len(p.Glyphs) > int(seg.glyphCap) ||
		len(p.Params) > int(seg.paramCap) ||
		len(p.Brushes) > int(seg.brushCap) ||
		len(p.GradStops) > int(seg.stopCap) ||
		len(p.Transforms) != len(seg.Transforms) ||
		len(p.Clips) != len(seg.Clips) ||
		len(p.CustomBindings) != len(seg.CustomBindings) ||
		len(p.LayerOps) != len(seg.LayerOps) ||
		len(p.Spans) != len(seg.Spans) ||
		len(p.ChannelBinds) != int(seg.bindCount) ||
		len(p.AnimNodes) != int(seg.animCount) ||
		len(p.Hits) != int(seg.hitCount) ||
		len(p.DropTargets) != int(seg.dropCount) ||
		len(p.AccessNodes) != int(seg.accessCount) ||
		!slices.Equal(p.Anchors, seg.Anchors) ||
		len(p.Viewports) != int(seg.vpCount) ||
		len(p.NativeViews) > 0 || seg.nativeViewCount > 0 ||
		seg.HasLayerOp || p.HasLayerOp {
		return false
	}
	return (p.BaseXF == seg.BaseXF || p.BaseXF == seg.globalBaseXF) &&
		(p.BaseClip == seg.BaseClip || p.BaseClip == seg.globalBaseClip)
}

func segPoolSlack(n int, headroom bool, minPad int) int {
	if headroom && n > 0 {
		return max(n*2, n+minPad)
	}
	return n
}

func appendZeroPad[T any](s []T, extra int) []T {
	if extra <= 0 {
		return s
	}
	oldLen := len(s)
	need := oldLen + extra
	if cap(s) >= need {
		s = s[:need]
		clear(s[oldLen:])
		return s
	}
	return append(s, make([]T, extra)...)
}

func rebaseSegBrushes(dst []scene.BrushGPU, seg *storeSeg) {
	if len(seg.GradStops) == 0 {
		return
	}
	for i := range dst {
		if dst[i].Flags&scene.BrushFlagMultiStop != 0 {
			oldStop := uint32((dst[i].Flags >> 8) & 0xFFFF)
			raw := uint64(seg.stopStartPool) + uint64(oldStop-seg.StopStart)
			if raw > math.MaxUint16 {
				capwarn.Hit(capwarn.GradStops)
				raw = math.MaxUint16
			}
			dst[i].Flags = scene.PackMultiStopBrushFlags(dst[i].Flags, uint16(raw), uint8(dst[i].Flags>>24))
		}
	}
}

func (st *SceneStore) remapSegGlyphs(dst []scene.GlyphInst, seg *storeSeg, work *scene.GPUScene) {
	if len(seg.GlyphMetrics) > 0 {
		if cap(st.metricRemap) < len(seg.GlyphMetrics) {
			st.metricRemap = make([]uint16, len(seg.GlyphMetrics))
		} else {
			st.metricRemap = st.metricRemap[:len(seg.GlyphMetrics)]
		}
		for i, m := range seg.GlyphMetrics {
			st.metricRemap[i] = st.internMetric(work, m)
		}
	}
	for i := range dst {
		if int(dst[i].MetricIdx) < len(st.metricRemap) {
			dst[i].MetricIdx = st.metricRemap[dst[i].MetricIdx]
		}
	}
}

func rebaseSegHit(h *hit.Region, seg *storeSeg, effBaseXF uint16) {
	h.XFIdx = remapSegXF(h.XFIdx, seg, effBaseXF)
	h.ClipIdx = remapSegClip(h.ClipIdx, seg, seg.globalBaseClip)
}

func (st *SceneStore) patchSegmentInPlace(seg *storeSeg, work *scene.GPUScene, meta *SceneMeta) (bindsChanged, hitsChanged, dropsChanged, accessChanged bool) {
	applySegTransforms(seg, work, meta, seg.globalBaseXF, false, false)
	if applySegClips(seg, work, seg.globalBaseXF, false) {
		syncAxisRectClipFlag(work)
	}
	if n := len(seg.Params); n > 0 && int(seg.paramStartPool)+n <= len(work.Params) {
		copy(work.Params[seg.paramStartPool:seg.paramStartPool+uint32(n)], seg.Params)
		work.MarkPoolDirty(scene.DirtyTrackParams, seg.paramStartPool, uint32(n))
	} else if seg.paramsChanged && seg.paramCap > 0 && int(seg.paramStartPool+seg.paramCap) <= len(work.Params) {
		clear(work.Params[seg.paramStartPool : seg.paramStartPool+seg.paramCap])
		work.MarkPoolDirty(scene.DirtyTrackParams, seg.paramStartPool, seg.paramCap)
	}
	if n := len(seg.GradStops); n > 0 && int(seg.stopStartPool)+n <= len(work.GradStops) {
		copy(work.GradStops[seg.stopStartPool:seg.stopStartPool+uint32(n)], seg.GradStops)
		st.brushVersion++
	}
	if n := len(seg.CustomBindings); n > 0 && seg.customBindOff != 0 && int(seg.customBindOff)+n <= len(work.CustomBindings) {
		dstCB := work.CustomBindings[int(seg.customBindOff) : int(seg.customBindOff)+n]
		if !slices.Equal(dstCB, seg.CustomBindings) {
			copy(dstCB, seg.CustomBindings)
			work.FullPoolDirty = true
		}
	}
	if n := len(seg.Brushes); n > 0 && int(seg.brushStartPool)+n <= len(work.Brushes) {
		dst := work.Brushes[seg.brushStartPool : seg.brushStartPool+uint32(n)]
		copy(dst, seg.Brushes)
		rebaseSegBrushes(dst, seg)
		st.brushVersion++
	}

	if seg.glyphsChanged && len(seg.Glyphs) > 0 && int(seg.glyphStartPool)+len(seg.Glyphs) <= len(work.Glyphs) {
		dst := work.Glyphs[seg.glyphStartPool : seg.glyphStartPool+uint32(len(seg.Glyphs))]
		copy(dst, seg.Glyphs)
		st.remapSegGlyphs(dst, seg, work)
		work.DirtyGlyphRanges = append(work.DirtyGlyphRanges, scene.PoolRange{Start: seg.glyphStartPool, Count: uint32(len(seg.Glyphs))})
	}

	if seg.itemCap > 0 && seg.itemsChanged && int(seg.itemStart+seg.itemCap) <= len(work.Items) {
		n := len(seg.Items)
		dstItems := work.Items[seg.itemStart : seg.itemStart+seg.itemCap]
		dstBounds := work.Bounds[seg.itemStart : seg.itemStart+seg.itemCap]
		if n > 0 {
			copy(dstItems[:n], seg.Items)
			copy(dstBounds[:n], seg.Bounds)
			st.rebaseItemsRange(dstItems[:n], dstBounds[:n], seg, seg.globalBaseXF, seg.globalBaseClip, seg.activeSpan, 0, false)
		}
		if n < int(seg.itemCap) {
			clear(dstItems[n:])
			clear(dstBounds[n:])
		}
		if seg.HasImages {
			work.SceneFlags |= scene.SceneFlagHasImages
		}
		if seg.HasCustom {
			work.SceneFlags |= scene.SceneFlagHasCustom
		}
		work.DirtyItemRanges = append(work.DirtyItemRanges, scene.PoolRange{Start: seg.itemStart, Count: seg.itemCap})
	}
	if seg.itemCap > 0 && seg.DevOn && len(seg.DevItemToNode) == len(seg.Items) && int(seg.itemStart+seg.itemCap) <= len(meta.DevItemToNode) {
		n := len(seg.Items)
		dstDev := meta.DevItemToNode[seg.itemStart : seg.itemStart+seg.itemCap]
		if n > 0 && (seg.itemsChanged || !slices.Equal(dstDev[:n], seg.DevItemToNode)) {
			copy(dstDev[:n], seg.DevItemToNode)
		}
		if n < int(seg.itemCap) && seg.itemsChanged {
			clear(dstDev[n:])
		}
	}

	if seg.hitCount > 0 && int(seg.hitStart+seg.hitCount) <= len(meta.Hits) {
		dstH := meta.Hits[seg.hitStart : seg.hitStart+seg.hitCount]
		for i := range seg.Hits {
			h := seg.Hits[i]
			rebaseSegHit(&h, seg, seg.globalBaseXF)
			if hitRegionDiff(&dstH[i], &h) {
				hitsChanged = true
			}
			dstH[i] = h
		}
	}
	if seg.dropCount > 0 && int(seg.dropStart+seg.dropCount) <= len(meta.DropTargets) {
		dstD := meta.DropTargets[seg.dropStart : seg.dropStart+seg.dropCount]
		for i := range seg.DropTargets {
			dt := seg.DropTargets[i]
			if !dropTargetDescEqual(&dstD[i], &dt) {
				dropsChanged = true
			}
			dstD[i] = dt
		}
	}

	if seg.bindCount > 0 && int(seg.bindStart+seg.bindCount) <= len(meta.ChannelBinds) {
		dstB := meta.ChannelBinds[seg.bindStart : seg.bindStart+seg.bindCount]
		for i := range seg.ChannelBinds {
			cb := seg.ChannelBinds[i]
			rebaseSegBind(&cb, seg)
			if dstB[i] != cb {
				dstB[i] = cb
				bindsChanged = true
			}
		}
	}
	if seg.animCount > 0 && int(seg.animStart+seg.animCount) <= len(meta.AnimNodes) {
		dstAn := meta.AnimNodes[seg.animStart : seg.animStart+seg.animCount]
		for i := range seg.AnimNodes {
			an := seg.AnimNodes[i]
			rebaseSegAnimNode(&an, seg)
			if dstAn[i] != an {
				dstAn[i] = an
				bindsChanged = true
			}
		}
	}
	if seg.accessCount > 0 && int(seg.accessStart+seg.accessCount) <= len(meta.AccessNodes) {
		dstA := meta.AccessNodes[seg.accessStart : seg.accessStart+seg.accessCount]
		for i := range seg.AccessNodes {
			if !dstA[i].Equal(seg.AccessNodes[i]) {
				dstA[i] = seg.AccessNodes[i]
				accessChanged = true
			}
		}
		if len(seg.AccessGeos) == len(seg.AccessNodes) && int(seg.accessStart+seg.accessCount) <= len(meta.AccessGeos) {
			dstG := meta.AccessGeos[seg.accessStart : seg.accessStart+seg.accessCount]
			for i := range seg.AccessGeos {
				g := seg.AccessGeos[i]
				g.XFIdx = remapSegXF(g.XFIdx, seg, seg.globalBaseXF)
				if dstG[i] != g {
					dstG[i] = g
					accessChanged = true
				}
			}
		}
	}
	if seg.vpCount > 0 && int(seg.vpStart+seg.vpCount) <= len(meta.Viewports) {
		copy(meta.Viewports[seg.vpStart:seg.vpStart+seg.vpCount], seg.Viewports)
	}
	return bindsChanged, hitsChanged, dropsChanged, accessChanged
}

func (st *SceneStore) internMetric(work *scene.GPUScene, m scene.GlyphMetric) uint16 {
	if idx, ok := st.metricMap[m]; ok {
		return idx
	}
	if len(work.GlyphMetrics) >= 0xFFFF {
		return 0xFFFF
	}
	idx := uint16(len(work.GlyphMetrics))
	work.GlyphMetrics = append(work.GlyphMetrics, m)
	st.metricMap[m] = idx
	st.metricVersion++
	return idx
}

func dropTargetDescEqual(a, b *DropTargetDesc) bool {
	return a.NodeID == b.NodeID && a.Gen == b.Gen && slices.Equal(a.AcceptFormats, b.AcceptFormats)
}

func hitRegionDiff(a, b *hit.Region) bool {
	return a.NodeID != b.NodeID ||
		a.Gen != b.Gen ||
		a.XFIdx != b.XFIdx ||
		a.ClipIdx != b.ClipIdx ||
		a.Bounds != b.Bounds ||
		a.HitSlop != b.HitSlop ||
		a.Radii != b.Radii ||
		a.Cursor != b.Cursor ||
		a.Flags != b.Flags ||
		a.ZOrder != b.ZOrder ||
		a.Order != b.Order ||
		a.ScrollChX != b.ScrollChX ||
		a.ScrollChY != b.ScrollChY ||
		a.HasHandler != b.HasHandler ||
		(a.CustomHit != nil) != (b.CustomHit != nil) ||
		b.CustomHit != nil
}
