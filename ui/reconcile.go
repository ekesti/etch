package ui

import (
	"fmt"
	"math"

	igpu "ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/sys/input"
)

const sparseVisualCheckMask = sparseBrush | sparseShadow | sparseFilter | sparseTransform | sparseAnim | sparseMaterial

func fnvMixF32(h uint64, v float32) uint64 {
	if v == 0 {
		return fnvMixU32(h, 0)
	}
	return fnvMixU32(h, math.Float32bits(v))
}

func fnvMixColor(h uint64, c Color) uint64 {
	h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(h, c.r), c.g), c.b), c.a)
	return fnvMixU32(h, c.meta)
}

func fnvMixFloat(h uint64, f Channel) uint64 {
	return fnvMixU32(fnvMixU32(fnvMixF32(h, f.val), f.handle), uint32(f.ch))
}

func hashBrush(h uint64, b Brush) uint64 {
	h = fnvMixByte(fnvMixByte(fnvMixByte(fnvMixByte(h, byte(b.Kind)), byte(b.Spread)), byte(b.Space)), b.stopCount)
	h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(h, b.P0[0]), b.P0[1]), b.P1[0]), b.P1[1])
	for i := range int(b.stopCount) {
		st := b.StopAt(i)
		h = fnvMixColor(fnvMixF32(h, st.Offset), st.Color)
	}
	return h
}

func hashBorder(b Border) uint64 {
	h := fnvMixF32(fnvOffset64, b.Width)
	for i := range 4 {
		h = fnvMixF32(h, b.Sides[i])
	}
	h = fnvMixColor(h, b.Color)
	h = hashBrush(h, b.Brush)
	h = fnvMixByte(fnvMixByte(h, byte(b.Style)), byte(b.Position))
	return fnvMixF32(fnvMixF32(fnvMixF32(h, b.DashPeriod), b.DashLen), b.DashPhase)
}

func (v *Root) hashSparseVisuals(id NodeID, mask uint32) uint64 {
	h := fnvOffset64
	if mask&sparseBrush != 0 {
		h = hashBrush(fnvMixByte(h, 1), v.brushes[id])
	}
	if mask&sparseShadow != 0 {
		sh := v.shadows[id]
		h = fnvMixU32(fnvMixByte(h, 2), uint32(len(sh)))
		for i := range sh {
			s := sh[i]
			h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixColor(h, s.Color), s.Blur), s.Spread), s.OffsetX), s.OffsetY)
			if s.Inset {
				h = fnvMixByte(h, 1)
			} else {
				h = fnvMixByte(h, 0)
			}
		}
	}
	if mask&sparseFilter != 0 {
		f := v.filters[id]
		h = fnvMixU32(fnvMixByte(h, 3), uint32(len(f.filters)))
		for _, fl := range f.filters {
			h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixByte(h, byte(fl.Kind)), fl.Value), fl.DirX), fl.DirY), fl.StartFrac)
		}
		h = fnvMixU32(fnvMixByte(h, 4), uint32(len(f.backdrop)))
		for _, fl := range f.backdrop {
			h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixByte(h, byte(fl.Kind)), fl.Value), fl.DirX), fl.DirY), fl.StartFrac)
		}
	}
	if mask&sparseTransform != 0 {
		if tr := v.transforms[id]; tr != nil {
			h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixByte(h, 5), tr.tx), tr.ty), tr.sx), tr.sy), tr.rot), tr.ox), tr.oy)
			var flags byte
			if tr.hasScale {
				flags |= 1
			}
			if tr.hasRot {
				flags |= 2
			}
			if tr.hasOrigin {
				flags |= 4
			}
			if tr.hasMat4 {
				flags |= 8
			}
			if tr.hasBorderW {
				flags |= 16
			}
			if tr.hasBorderOp {
				flags |= 32
			}
			if tr.hasShadowOp {
				flags |= 64
			}
			h = fnvMixByte(h, flags)
			if tr.hasMat4 {
				for i := range 16 {
					h = fnvMixF32(h, tr.mat4[i])
				}
			}
			h = fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(fnvMixFloat(h, tr.chX), tr.chY), tr.chSX), tr.chSY), tr.chRot), tr.chW), tr.chH), tr.chOpacity), tr.chRadius), tr.chBorderW), tr.chBorderOp), tr.chShadowOp)
		}
	}
	if mask&sparseAnim != 0 {
		an := v.anims[id]
		h = fnvMixU64(fnvMixU32(fnvMixByte(h, 6), uint32(an.flags)), an.key)
		if an.useTransition {
			h = fnvMixByte(h, 1)
			h = fnvMixU64(fnvMixU64(h, uint64(an.transition.Duration)), uint64(an.transition.Delay))
			for i := range 4 {
				h = fnvMixF32(h, an.transition.Bezier[i])
			}
			if an.transition.Instant {
				h = fnvMixByte(h, 1)
			}
		} else {
			h = fnvMixF32(fnvMixF32(fnvMixF32(h, float32(an.spring.Stiffness)), float32(an.spring.Damping)), float32(an.spring.Mass))
			if an.spring.Instant {
				h = fnvMixByte(h, 1)
			}
		}
	}
	if mask&sparseMaterial != 0 {
		m := v.materials[id]
		h = fnvMixU32(fnvMixByte(fnvMixByte(fnvMixByte(h, 7), byte(m.Kind)), m.flags), uint32(m.assetSlot))
		h = fnvMixF32(fnvMixF32(fnvMixColor(h, m.Tint), m.BlurRadius), m.Saturation)
		h = fnvMixU32(h, uint32(igpu.MaterialID(m.Shader)))
		for i := range 3 {
			for j := range 4 {
				h = fnvMixF32(h, m.Uniforms[i][j])
			}
		}
	}
	return h
}

func hashGrid(g gridTracksState) uint64 {
	h := fnvMixU32(fnvMixU32(fnvOffset64, uint32(len(g.cols))), uint32(len(g.rows)))
	for _, t := range g.cols {
		h = fnvMixF32(fnvMixF32(fnvMixByte(h, byte(t.Kind)), t.Min), t.Max)
	}
	for _, t := range g.rows {
		h = fnvMixF32(fnvMixF32(fnvMixByte(h, byte(t.Kind)), t.Min), t.Max)
	}
	h = fnvMixF32(fnvMixF32(fnvMixByte(h, byte(g.autoCol.Kind)), g.autoCol.Min), g.autoCol.Max)
	return fnvMixF32(fnvMixF32(fnvMixByte(h, byte(g.autoRow.Kind)), g.autoRow.Min), g.autoRow.Max)
}

func hashTextMeta(tx *textNodeState) uint64 {
	h := fnvOffset64
	o := tx.opts
	h = fnvMixStr(fnvMixU32(h, uint32(o.MaxLines)), o.Ellipsis)
	var b byte
	if o.NoWrap {
		b |= 1
	}
	if o.NoBreakWords {
		b |= 2
	}
	if o.Justify {
		b |= 4
	}
	if o.Balance {
		b |= 8
	}
	if o.Pretty {
		b |= 16
	}
	if tx.selectable {
		b |= 32
	}
	if o.KeepSpaces {
		b |= 64
	}
	h = fnvMixF32(fnvMixByte(fnvMixByte(fnvMixByte(h, byte(o.Truncate)), b), byte(o.Align)), o.Indent)
	h = fnvMixU32(h, uint32(len(o.Spans)))
	for i := range o.Spans {
		sp := &o.Spans[i]
		h = fnvMixStr(fnvMixU32(h, uint32(sp.End)), sp.Family)
		h = fnvMixF32(fnvMixByte(fnvMixU32(fnvMixF32(h, sp.Size), uint32(sp.Weight)), byte(sp.FontStyle)), sp.LetterSpacing)
		if sp.SpacingSet {
			h = fnvMixByte(h, 1)
		} else {
			h = fnvMixByte(h, 0)
		}
		h = fnvMixStr(fnvMixStr(h, sp.Features), sp.Lang)
		h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(h, sp.ObjectWidth), sp.ObjectHeight), sp.ObjectDescent), sp.BaselineShift), sp.PaddingX), sp.PaddingStart)
	}
	h = fnvMixU32(h, uint32(len(tx.spans)))
	for i := range tx.spans {
		sp := &tx.spans[i]
		h = fnvMixStr(fnvMixColor(fnvMixColor(fnvMixStr(h, sp.Text), sp.Color), sp.Bg), sp.Font)
		h = fnvMixU32(fnvMixF32(fnvMixF32(h, sp.FontSize), sp.LetterSpacing), uint32(sp.Weight))
		var sb byte
		if sp.Italic {
			sb |= 1
		}
		if sp.Underline {
			sb |= 2
		}
		if sp.Strikethrough {
			sb |= 4
		}
		h = fnvMixByte(h, sb)
	}
	return h
}

type reusedVisCheck struct {
	id               NodeID
	vis              visualFacet
	sty              layoutStyle
	colorBind        colorBindNode
	hitSlop          [4]float32
	clip             ClipMode
	corner           CornerStyle
	cursor           input.Cursor
	dir              Dir
	zorder           int32
	visFlags         uint32
	layoutFlags      uint32
	prevSparse       uint32
	hitFlags         uint16
	hadInteract      bool
	hadImage         bool
	hadSVG           bool
	hadDraw          bool
	hadText          bool
	textStyle        TextStyle
	sparseVisHash    uint64
	sparseBorderHash uint64
	sparseGridHash   uint64
	textMetaHash     uint64
}

type bodyStashEntry struct {
	id                   NodeID
	stashStart           int
	stashEnd             int
	newLast              NodeID
	ordinal              uint32
	keyOrd               uint32
	useOrd               uint32
	motionOrd            uint32
	hasPendingChildPrune bool
	seenKeys             map[NodeKey]NodeID
}

type buildFrame struct {
	parent               NodeID
	oldStart             int
	oldCursor            int
	oldEnd               int
	stashBase            int
	reusedCheckStart     int
	newLast              NodeID
	ordinal              uint32
	pathHash             uint64
	keyDepth             int
	keyOrd               uint32
	useOrd               uint32
	motionOrd            uint32
	listChanged          bool
	reordered            bool
	hasPendingChildPrune bool
	bodyStashLen         uint8
	bodyStash            [4]bodyStashEntry
	bodyStashOverflow    map[NodeID]*bodyStashEntry
	oldKeyCache          map[NodeKey]int
	seenKeys             map[NodeKey]NodeID
}

func (fr *buildFrame) findBodyStash(id NodeID) *bodyStashEntry {
	for i := range int(fr.bodyStashLen) {
		if fr.bodyStash[i].id == id {
			return &fr.bodyStash[i]
		}
	}
	if fr.bodyStashOverflow != nil {
		return fr.bodyStashOverflow[id]
	}
	return nil
}

func (fr *buildFrame) upsertBodyStash(ent bodyStashEntry) {
	for i := range int(fr.bodyStashLen) {
		if fr.bodyStash[i].id == ent.id {
			fr.bodyStash[i] = ent
			return
		}
	}
	if fr.bodyStashOverflow != nil {
		if prev := fr.bodyStashOverflow[ent.id]; prev != nil {
			*prev = ent
			return
		}
	}
	if int(fr.bodyStashLen) < len(fr.bodyStash) {
		fr.bodyStash[fr.bodyStashLen] = ent
		fr.bodyStashLen++
		return
	}
	if fr.bodyStashOverflow == nil {
		fr.bodyStashOverflow = make(map[NodeID]*bodyStashEntry, 4)
	}
	cp := ent
	fr.bodyStashOverflow[ent.id] = &cp
}

func (v *Root) pushParent(c *Ctx, parent NodeID) {
	v.hdr(parent).Dirty &^= nodeDirtyPendingChildren
	oldStart := len(c.oldSibScratch)
	for cur := v.hdr(parent).FirstChild; cur != 0; {
		nxt := v.hdr(cur).NextSibling
		v.hdr(cur).NextSibling = 0
		c.oldSibScratch = append(c.oldSibScratch, cur)
		cur = nxt
	}
	v.hdr(parent).FirstChild = 0
	ph := uint64(v.hdr(parent).Key)
	if ph == 0 {
		ph = fnvMixU32(fnvOffset64, uint32(c.curScope))
	}
	c.buildFrames = append(c.buildFrames, buildFrame{
		parent:           parent,
		oldStart:         oldStart,
		oldCursor:        oldStart,
		oldEnd:           len(c.oldSibScratch),
		stashBase:        len(c.stashSibScratch),
		reusedCheckStart: len(c.reusedChecks),
		pathHash:         ph,
	})
	v.buildDepth.Store(int32(len(c.buildFrames)))
	c.curParent = parent
}

// pushParentResume re-opens a child-declaration frame on parent during a
// sequential h.Body(fn2) call, restoring unconsumed old siblings and positional
// hook/child counters stashed when h.Body(fn1) finished so fn2 reconciles in place.
func (v *Root) pushParentResume(c *Ctx, parent NodeID, st *bodyStashEntry) {
	v.hdr(parent).Dirty &^= nodeDirtyPendingChildren
	oldStart := len(c.oldSibScratch)
	for i := st.stashStart; i < st.stashEnd; i++ {
		if id := c.stashSibScratch[i]; id != 0 {
			c.oldSibScratch = append(c.oldSibScratch, id)
			c.stashSibScratch[i] = 0
		}
	}
	st.stashStart, st.stashEnd = 0, 0
	ph := uint64(v.hdr(parent).Key)
	if ph == 0 {
		ph = fnvMixU32(fnvOffset64, uint32(c.curScope))
	}
	seen := st.seenKeys
	st.seenKeys = nil
	c.buildFrames = append(c.buildFrames, buildFrame{
		parent:               parent,
		oldStart:             oldStart,
		oldCursor:            oldStart,
		oldEnd:               len(c.oldSibScratch),
		stashBase:            len(c.stashSibScratch),
		reusedCheckStart:     len(c.reusedChecks),
		newLast:              st.newLast,
		ordinal:              st.ordinal,
		keyOrd:               st.keyOrd,
		useOrd:               st.useOrd,
		motionOrd:            st.motionOrd,
		hasPendingChildPrune: st.hasPendingChildPrune,
		seenKeys:             seen,
		pathHash:             ph,
	})
	v.buildDepth.Store(int32(len(c.buildFrames)))
	c.curParent = parent
}

func (v *Root) flushBodyStashEntry(c *Ctx, ent *bodyStashEntry) {
	hasPrune := false
	for i := ent.stashStart; i < ent.stashEnd; i++ {
		if id := c.stashSibScratch[i]; id != 0 {
			c.stashSibScratch[i] = 0
			v.freeSubtreeRec(id)
			hasPrune = true
		}
	}
	if ent.hasPendingChildPrune && v.nodeAlive(ent.id) {
		for ch := v.hdr(ent.id).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			if v.hdr(ch).Dirty&nodeDirtyPendingChildren == 0 {
				continue
			}
			v.hdr(ch).Dirty &^= nodeDirtyPendingChildren
			prunedChild := false
			for g := v.hdr(ch).FirstChild; g != 0; {
				nxt := v.hdr(g).NextSibling
				v.hdr(g).NextSibling = 0
				v.freeSubtreeRec(g)
				g = nxt
				prunedChild = true
			}
			v.hdr(ch).FirstChild = 0
			if prunedChild {
				v.hitOrderDirty = true
				v.markFocusParent(ch, false)
				v.orderEmitDirty = true
				v.markNodeDirty(ch, nodeDirtyLayout)
			}
		}
	}
	if hasPrune && v.nodeAlive(ent.id) {
		v.hitOrderDirty = true
		v.markFocusParent(ent.id, false)
		v.orderEmitDirty = true
		v.markNodeDirty(ent.id, nodeDirtyLayout)
	}
	if ent.seenKeys != nil {
		clear(ent.seenKeys)
		if len(v.seenKeyPool) < 8 {
			v.seenKeyPool = append(v.seenKeyPool, ent.seenKeys)
		}
		ent.seenKeys = nil
	}
}

func (v *Root) popParent(c *Ctx) {
	v.popParentMode(c, false)
}

func (v *Root) popParentBody(c *Ctx) {
	v.popParentMode(c, len(c.buildFrames) >= 2)
}

func (v *Root) popParentMode(c *Ctx, stashInOuter bool) {
	nFrames := len(c.buildFrames)
	if nFrames == 0 {
		return
	}
	fr := &c.buildFrames[nFrames-1]
	if hint := int(fr.ordinal) + nFrames*4; hint > v.layoutScratchHint {
		v.layoutScratchHint = hint
	}
	// First flush any stashed sequential-Body containers declared inside fr.
	for i := range int(fr.bodyStashLen) {
		v.flushBodyStashEntry(c, &fr.bodyStash[i])
	}
	for _, ent := range fr.bodyStashOverflow {
		v.flushBodyStashEntry(c, ent)
	}
	if len(c.stashSibScratch) > fr.stashBase {
		clear(c.stashSibScratch[fr.stashBase:])
		c.stashSibScratch = c.stashSibScratch[:fr.stashBase]
	}

	hasOldPrune := false
	for i := fr.oldStart; i < fr.oldEnd; i++ {
		if c.oldSibScratch[i] != 0 {
			hasOldPrune = true
			break
		}
	}
	if stashInOuter {
		stashStart := len(c.stashSibScratch)
		if hasOldPrune {
			for i := fr.oldStart; i < fr.oldEnd; i++ {
				if id := c.oldSibScratch[i]; id != 0 {
					c.stashSibScratch = append(c.stashSibScratch, id)
				}
			}
		}
		stashEnd := len(c.stashSibScratch)
		outer := &c.buildFrames[nFrames-2]
		outer.upsertBodyStash(bodyStashEntry{
			id:                   fr.parent,
			stashStart:           stashStart,
			stashEnd:             stashEnd,
			newLast:              fr.newLast,
			ordinal:              fr.ordinal,
			keyOrd:               fr.keyOrd,
			useOrd:               fr.useOrd,
			motionOrd:            fr.motionOrd,
			hasPendingChildPrune: fr.hasPendingChildPrune,
			seenKeys:             fr.seenKeys,
		})
		fr.seenKeys = nil
		if fr.reordered || fr.listChanged {
			v.hitOrderDirty = true
			v.markFocusParent(fr.parent, fr.reordered)
			v.orderEmitDirty = true
			v.markNodeDirty(fr.parent, nodeDirtyLayout)
		}
	} else {
		if hasOldPrune || fr.hasPendingChildPrune {
			for i := fr.oldStart; i < fr.oldEnd; i++ {
				if id := c.oldSibScratch[i]; id != 0 {
					v.freeSubtreeRec(id)
				}
			}
			if fr.hasPendingChildPrune {
				for ch := v.hdr(fr.parent).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
					if v.hdr(ch).Dirty&nodeDirtyPendingChildren == 0 {
						continue
					}
					v.hdr(ch).Dirty &^= nodeDirtyPendingChildren
					for g := v.hdr(ch).FirstChild; g != 0; {
						nxt := v.hdr(g).NextSibling
						v.hdr(g).NextSibling = 0
						v.freeSubtreeRec(g)
						g = nxt
					}
					v.hdr(ch).FirstChild = 0
				}
			}
		}
		if fr.reordered || fr.listChanged || hasOldPrune {
			v.hitOrderDirty = true
			v.markFocusParent(fr.parent, fr.reordered)
			v.orderEmitDirty = true
			v.markNodeDirty(fr.parent, nodeDirtyLayout)
		}
	}
	if len(v.extAttaches) > 0 {
		for i := fr.reusedCheckStart; i < len(c.reusedChecks); i++ {
			id := c.reusedChecks[i].id
			if ea := v.extAttaches[id]; ea != nil && v.hdr(id).Scope == c.curScope {
				ea.ownerBase = v.captureExtOwnerBase(id)
				ea.hasBase = true
				v.replayExtLanes(id, ea)
			}
		}
	}
	for i := fr.reusedCheckStart; i < len(c.reusedChecks); i++ {
		rc := c.reusedChecks[i]
		rn := v.hdr(rc.id)
		rn.Flags &^= nodeFlagReusedBuild
		if rn.InteractIdx != 0 && v.interactSlot(rn.InteractIdx).isEmpty() {
			v.freeInteract(rc.id)
		}
		if rc.hitFlags&hitFlagOutsidePress != 0 && rn.HitFlags&hitFlagOutsidePress == 0 {
			delSparse(v.outsidePress, rc.id)
		}
		if rc.hadInteract && rn.InteractIdx != 0 && !v.interactSlot(rn.InteractIdx).hasInteractive {
			slot := v.interactSlot(rn.InteractIdx)
			slot.lastInteractiveGen = 0
			slot.interactive = Interactive{}
		}
		if rn.SparseMask&sparseDraw != 0 {
			if ds := v.draws[rc.id]; ds != nil && ds.fn == nil && ds.overFn == nil {
				if ds.seg.segID != 0 && v.hasEmittedOnce {
					v.deletedSegIDs = append(v.deletedSegIDs, ds.seg.segID)
					v.orderEmitDirty = true
				}
				delSparse(v.draws, rc.id)
				rn.SparseMask &^= sparseDraw
			}
		}
		curVis := v.vis(rc.id)
		if rc.vis.HasOpacity && !curVis.HasOpacity && curVis.HasAnim &&
			(rc.vis.Opacity < 0.999 || (v.surf != nil && v.surf.ChannelBank().ActiveAnimLeaseCount() > 0)) {
			curVis.HasOpacity = true
		}
		curSty := v.sty(rc.id)
		curSparse := rn.SparseMask &^ sparseZOrderParent
		if staleMask := rc.prevSparse &^ curSparse; staleMask != 0 {
			v.clearSparseBits(rc.id, staleMask)
			if v.hasEmittedOnce {
				if staleMask&(sparseBorder|sparseGrid|sparseCustom|sparseScroll|sparsePortal|sparseAnchor) != 0 {
					v.markNodeDirty(rc.id, nodeDirtyLayout)
				}
				v.markNodeDirty(rc.id, nodeDirtySubtreeEmit)
			}
		}
		if rc.hadText {
			if tx := v.nodeText(rc.id); tx != nil {
				tx.reusedPending = false
				if tx.style != rc.textStyle || hashTextMeta(tx) != rc.textMetaHash {
					tx.layout = nil
					tx.dirty = true
					v.markNodeDirty(rc.id, nodeDirtyLayout|nodeDirtySubtreeEmit)
				}
			}
		}
		if !v.hasEmittedOnce {
			continue
		}
		var curCB colorBindNode
		if curSparse&sparseColorBind != 0 {
			curCB = v.colorBinds[rc.id]
		}
		curFlags := rn.Flags & (nodeFlagCollapsed | nodeFlagHidden | nodeFlagDisabled | nodeFlagFloat | nodeFlagPortal | nodeFlagAnchor | nodeFlagPassThroughSubtree)
		curLayoutFlags := rn.Flags & (nodeFlagCollapsed | nodeFlagFloat | nodeFlagExplicitPos | nodeFlagPortal | nodeFlagAnchor)
		curInteract := rn.InteractIdx != 0
		borderChanged := curVis.HasBorder != rc.vis.HasBorder ||
			(curSparse&sparseBorder != 0 && rc.prevSparse&sparseBorder != 0 && hashBorder(v.borderOf(rc.id)) != rc.sparseBorderHash)
		gridChanged := (curSparse&sparseGrid != 0) != (rc.prevSparse&sparseGrid != 0) ||
			(curSparse&sparseGrid != 0 && hashGrid(v.grids[rc.id]) != rc.sparseGridHash)
		if *curSty != rc.sty || rn.Dir != rc.dir || curLayoutFlags != rc.layoutFlags || borderChanged || gridChanged {
			v.markNodeDirty(rc.id, nodeDirtyLayout)
			if rn.FirstChild != 0 && (curSty.GapRow != rc.sty.GapRow || curSty.GapCol != rc.sty.GapCol ||
				curSty.CrossAlign != rc.sty.CrossAlign || curSty.HasCustom != rc.sty.HasCustom || rn.Dir != rc.dir) {
				v.invalidateChildScopeCaches(rc.id)
			}
		}
		sparseVisChanged := (curSparse^rc.prevSparse)&sparseVisualCheckMask != 0 ||
			(curSparse&sparseVisualCheckMask != 0 && v.hashSparseVisuals(rc.id, curSparse) != rc.sparseVisHash)
		hitSlopChanged := v.box(rc.id).HitSlop != rc.hitSlop
		cursorChanged := rn.Cursor != rc.cursor
		if *curVis != rc.vis || curCB != rc.colorBind || borderChanged || sparseVisChanged || hitSlopChanged || cursorChanged ||
			rn.ClipMode != rc.clip || rn.CornerStyle != rc.corner || rn.ZOrder != rc.zorder || curFlags != rc.visFlags ||
			curInteract != rc.hadInteract || rn.HitFlags != rc.hitFlags ||
			rc.hadImage != (rn.SparseMask&sparseImage != 0) || rc.hadSVG != (rn.SparseMask&sparseSVG != 0) || rc.hadDraw != (rn.SparseMask&sparseDraw != 0) {
			v.markNodeDirty(rc.id, nodeDirtySubtreeEmit)
		}
		if curInteract != rc.hadInteract || rn.HitFlags != rc.hitFlags || rn.ZOrder != rc.zorder || curFlags != rc.visFlags || hitSlopChanged || cursorChanged {
			v.hitOrderDirty = true
			if !cursorChanged || curInteract != rc.hadInteract || rn.HitFlags != rc.hitFlags || rn.ZOrder != rc.zorder || curFlags != rc.visFlags || hitSlopChanged {
				v.markFocusNode(rc.id)
			}
		}
		if curFlags != rc.visFlags || rn.ZOrder != rc.zorder {
			v.orderEmitDirty = true
			if curFlags != rc.visFlags && len(v.portals) > 0 {
				v.portalStackDirty = true
			}
		}
	}
	c.reusedChecks = c.reusedChecks[:fr.reusedCheckStart]
	if fr.oldKeyCache != nil {
		clear(fr.oldKeyCache)
		if len(c.keyCachePool) < 8 {
			c.keyCachePool = append(c.keyCachePool, fr.oldKeyCache)
		}
	}
	if fr.seenKeys != nil {
		clear(fr.seenKeys)
		if len(v.seenKeyPool) < 8 {
			v.seenKeyPool = append(v.seenKeyPool, fr.seenKeys)
		}
	}
	if fr.oldEnd > fr.oldStart {
		clear(c.oldSibScratch[fr.oldStart:fr.oldEnd])
	}
	c.oldSibScratch = c.oldSibScratch[:fr.oldStart]
	clear(c.buildFrames[nFrames-1 : nFrames])
	c.buildFrames = c.buildFrames[:nFrames-1]
	v.buildDepth.Store(int32(len(c.buildFrames)))
	if nFrames >= 2 {
		c.curParent = c.buildFrames[nFrames-2].parent
	} else {
		c.curParent = 0
	}
}

func (v *Root) reconcileChild(parent NodeID, key NodeKey, kind nodeKind) (NodeID, bool) {
	if parent == 0 || len(v.ctx.buildFrames) == 0 {
		return 0, false
	}
	c := &v.ctx
	fr := &c.buildFrames[len(c.buildFrames)-1]
	var explicit bool
	if key != 0 {
		explicit = true
		key = maskNodeKey(fnvMixU64(fr.pathHash, uint64(key)), true)
	} else if fr.keyDepth > 0 {
		explicit = true
		fr.keyOrd++
		key = derivePathKey(fr.pathHash, 0x01, fr.keyOrd, true)
	} else {
		explicit = false
		fr.ordinal++
		key = derivePathKey(fr.pathHash, 0x00, fr.ordinal, false)
	}

	for fr.oldCursor < fr.oldEnd && c.oldSibScratch[fr.oldCursor] == 0 {
		fr.oldCursor++
	}

	var reused NodeID
	if fr.oldCursor < fr.oldEnd {
		cur := c.oldSibScratch[fr.oldCursor]
		curExplicit := v.hdr(cur).Flags&nodeFlagExplicitKey != 0
		if v.hdr(cur).Key == key && v.hdr(cur).Kind == kind && curExplicit == explicit {
			reused = cur
			c.oldSibScratch[fr.oldCursor] = 0
			fr.oldCursor++
		} else if explicit || curExplicit {
			reused = v.findAndRemoveOldChild(c, fr, key, kind, explicit)
			fr.listChanged = true
			if reused != 0 {
				fr.reordered = true
			}
		} else if !explicit && !curExplicit && ((fr.newLast == 0 && fr.oldEnd-fr.oldStart == 1) || v.hdr(cur).Key == key) {
			c.oldSibScratch[fr.oldCursor] = 0
			fr.oldCursor++
			v.freeSubtree(cur)
			fr.listChanged = true
		}
	}

	var id NodeID
	wasReused := reused != 0
	if wasReused {
		id = reused
		n := v.hdr(id)
		if kind != nodeScope {
			prevFlags := n.Flags
			if n.ZOrder != 0 && n.Parent != 0 {
				v.adjustZOrderParent(n.Parent, false)
			}
			prevSparse := n.SparseMask &^ sparseZOrderParent
			var prevCB colorBindNode
			if prevSparse&sparseColorBind != 0 {
				prevCB = v.colorBinds[id]
			}
			hadImage := prevSparse&sparseImage != 0
			hadSVG := prevSparse&sparseSVG != 0
			hadDraw := prevSparse&sparseDraw != 0
			var tx *textNodeState
			if kind == nodeText {
				tx = v.nodeText(id)
			}
			hadText := tx != nil
			hasExt := len(v.extAttaches) > 0 && v.extAttaches[id] != nil
			if v.hasEmittedOnce || prevSparse != 0 || n.InteractIdx != 0 || prevFlags&nodeFlagAnchor != 0 || hadText || hasExt {
				var visHash, brdHash, gridHash, txHash uint64
				var txStyle TextStyle
				if v.hasEmittedOnce {
					if prevSparse&sparseVisualCheckMask != 0 {
						visHash = v.hashSparseVisuals(id, prevSparse)
					}
					if prevSparse&sparseBorder != 0 {
						brdHash = hashBorder(v.borderOf(id))
					}
					if prevSparse&sparseGrid != 0 {
						gridHash = hashGrid(v.grids[id])
					}
				}
				if hadText {
					txHash = hashTextMeta(tx)
					txStyle = tx.style
				}
				c.reusedChecks = append(c.reusedChecks, reusedVisCheck{
					id:               id,
					vis:              *v.vis(id),
					sty:              *v.sty(id),
					colorBind:        prevCB,
					hitSlop:          v.box(id).HitSlop,
					clip:             n.ClipMode,
					corner:           n.CornerStyle,
					cursor:           n.Cursor,
					dir:              n.Dir,
					zorder:           n.ZOrder,
					visFlags:         prevFlags & (nodeFlagCollapsed | nodeFlagHidden | nodeFlagDisabled | nodeFlagFloat | nodeFlagPortal | nodeFlagAnchor | nodeFlagPassThroughSubtree),
					layoutFlags:      prevFlags & (nodeFlagCollapsed | nodeFlagFloat | nodeFlagExplicitPos | nodeFlagPortal | nodeFlagAnchor),
					prevSparse:       prevSparse,
					hitFlags:         n.HitFlags,
					hadInteract:      n.InteractIdx != 0,
					hadImage:         hadImage,
					hadSVG:           hadSVG,
					hadDraw:          hadDraw,
					hadText:          hadText,
					textStyle:        txStyle,
					sparseVisHash:    visHash,
					sparseBorderHash: brdHash,
					sparseGridHash:   gridHash,
					textMetaHash:     txHash,
				})
			}
			if v.hasEmittedOnce {
				n.Flags |= nodeFlagReusedBuild
			}
			if prevFlags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagDisabled|nodeFlagTextInput|nodeFlagFocusTrap) != 0 ||
				n.HitFlags&uint16(hit.FlagFocusable) != 0 || n.InteractIdx != 0 || prevSparse&sparseTextInput != 0 {
				v.markFocusNode(id)
			}
			n.Flags &= nodeFlagsPersistent
			n.HitFlags, n.ZOrder, n.ClipMode, n.CornerStyle, n.Cursor, n.Dir = 0, 0, ClipNone, CornerAuto, 0, DirAuto
			*v.vis(id) = visualFacet{Opacity: 1}
			*v.sty(id) = layoutStyle{}
			b := v.box(id)
			b.HitSlop = [4]float32{}
			b.HasHitSlop = false
			if hadText {
				tx.opts = TextOpts{}
				tx.spans = tx.spans[:0]
				tx.selectable = false
				tx.reusedPending = true
			}
			if n.InteractIdx != 0 {
				v.resetInteractForReuse(id)
			}
			v.resetSparseForReuse(id, prevSparse)
			if len(v.presenceBases) > 0 {
				if pb, ok := v.presenceBases[id]; ok {
					delete(v.presenceBases, id)
					if pb.presenceScope != c.curScope && v.scopeAliveGen(pb.presenceScope, pb.presenceGen) && !v.scopes[pb.presenceScope].building {
						v.markScopeDirtyFlag(pb.presenceScope)
					}
				}
			}
			v.markNodeOverrideRebuilt(id)
			if v.dev != nil && v.dev.callsitesEnabled.Load() && !v.hasNodeCallsite(id) {
				v.captureNodeCallsite(id)
			}
		}
		n.NextSibling = 0
		n.Scope = c.curScope
		if kind != nodeScope && n.FirstChild != 0 {
			n.Dirty |= nodeDirtyPendingChildren
			fr.hasPendingChildPrune = true
		}
	} else {
		id = v.allocNode(c.curScope, key, kind)
		v.hdr(id).Parent = parent
		v.hoverChainDirty = true
		if explicit {
			v.hdr(id).Flags |= nodeFlagExplicitKey
		}
		if kind != nodeScope && v.hdr(parent).Kind == nodeScope {
			for anc := parent; anc != 0 && v.nodeAlive(anc) && v.hdr(anc).Kind == nodeScope; anc = v.hdr(anc).Parent {
				if psc := v.hdr(anc).OwnedScope; psc != 0 && int(psc) < len(v.scopes) && v.scopes[psc].hasPresenceFrom && !v.scopes[psc].building {
					v.markScopeDirtyFlag(psc)
					break
				}
			}
		}
		fr.listChanged = true
	}

	if fr.newLast == 0 {
		v.hdr(parent).FirstChild = id
	} else {
		v.hdr(fr.newLast).NextSibling = id
	}
	fr.newLast = id
	if v.devActive() && explicit {
		if fr.seenKeys == nil {
			if np := len(v.seenKeyPool); np > 0 {
				fr.seenKeys = v.seenKeyPool[np-1]
				v.seenKeyPool = v.seenKeyPool[:np-1]
			} else {
				fr.seenKeys = make(map[NodeKey]NodeID, 8)
			}
		}
		if prevID, dup := fr.seenKeys[key]; dup {
			v.emitDevWarning("duplicate_key", "warning",
				fmt.Sprintf("p=%d:k=%d", parent, key),
				fmt.Sprintf("duplicate sibling key %d under parent #%d (collides with #%d)", key, parent, prevID),
				"use distinct keys in ui.For / ui.Key",
				id, c.curScope, captureCallerLoc(3))
		} else {
			fr.seenKeys[key] = id
		}
	}
	return id, wasReused
}

func (v *Root) findAndRemoveOldChild(c *Ctx, fr *buildFrame, key NodeKey, kind nodeKind, explicit bool) NodeID {
	if fr.oldCursor >= fr.oldEnd {
		return 0
	}
	matchIdx := -1
	if fr.oldKeyCache != nil {
		if idx, ok := fr.oldKeyCache[key]; ok && c.oldSibScratch[idx] != 0 {
			matchIdx = idx
		}
	} else {
		scanLimit := min(fr.oldCursor+4, fr.oldEnd)
		for i := fr.oldCursor; i < scanLimit; i++ {
			if id := c.oldSibScratch[i]; id != 0 && v.hdr(id).Key == key && (v.hdr(id).Flags&nodeFlagExplicitKey != 0) == explicit {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 && fr.oldEnd-fr.oldCursor > 4 {
			var m map[NodeKey]int
			if np := len(c.keyCachePool); np > 0 {
				m = c.keyCachePool[np-1]
				c.keyCachePool[np-1] = nil
				c.keyCachePool = c.keyCachePool[:np-1]
			} else {
				m = make(map[NodeKey]int, fr.oldEnd-fr.oldCursor)
			}
			for i := fr.oldCursor; i < fr.oldEnd; i++ {
				if id := c.oldSibScratch[i]; id != 0 {
					if _, exists := m[v.hdr(id).Key]; !exists {
						m[v.hdr(id).Key] = i
					}
				}
			}
			fr.oldKeyCache = m
			if idx, ok := m[key]; ok && c.oldSibScratch[idx] != 0 {
				matchIdx = idx
			}
		}
	}
	if matchIdx < 0 {
		return 0
	}
	cand := c.oldSibScratch[matchIdx]
	c.oldSibScratch[matchIdx] = 0
	if cand == 0 || !v.hdr(cand).isAlive() || v.hdr(cand).Kind != kind || (v.hdr(cand).Flags&nodeFlagExplicitKey != 0) != explicit {
		if cand != 0 {
			v.freeSubtree(cand)
		}
		return 0
	}
	return cand
}
