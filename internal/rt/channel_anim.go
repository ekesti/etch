// Generalized pointer-free L1 implicit property animation engine for ChannelBank.
//
// Tracks committed visual and layout properties (Rect FLIP, Bg, Fg, Border, Opacity,
// Radius, TX, TY, SX, SY, Rot) ONLY for nodes explicitly emitting an AnimNode with
// Flags != 0. Static nodes incur zero snapshot, diff, or step overhead, and settled
// property leases compact to zero idle slots.
package rt

import (
	"math"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/motion"
)

type animProp uint8

const (
	animPropPosX animProp = iota
	animPropPosY
	animPropSizeW
	animPropSizeH
	animPropBg
	animPropFg
	animPropBorder
	animPropOpacity
	animPropRadius
	animPropTX
	animPropTY
	animPropSX
	animPropSY
	animPropRot
)

func (p animProp) isFLIP() bool {
	return p <= animPropSizeH
}

func (p animProp) isTransform() bool {
	return p == animPropPosX || p == animPropPosY || (p >= animPropTX && p <= animPropRot)
}

// animSnapshot is 100% pointer-free so animPrev/animCurr incur zero GC scan work.
type animSnapshot struct {
	parentKey uint64
	nodeIdx   int
	rect      geom.RectF
	bg        [4]float32
	fg        [4]float32
	border    [4]float32
	opacity   float32
	radius    float32
	tx, ty    float32
	sx, sy    float32
	rot       float32
}

// animLayerBaseEntry caches the committed world-space LayerOp bounds for an active
// AnimFlagSize node that has no LayerGeo entry (TransformSlot == 0 / ParentXF == 0).
type animLayerBaseEntry struct {
	rect   geom.RectF
	bounds geom.RectF
}

// animAncestorLayerBase tracks an enclosing ancestor LayerOp temporarily expanded
// by shrinking AnimFlagSize descendants so its committed base Bounds can be
// recomputed each frame and restored cleanly upon settle without permanent bloat.
type animAncestorLayerBase struct {
	opIdx          uint32
	spanIdx        uint32
	kind           scene.LayerOpKind
	baseBounds     geom.RectF
	baseSpanBounds geom.RectF
	hasSpan        bool
	appliedBounds  geom.RectF
	wantBounds     geom.RectF
	wantSpanBounds geom.RectF
	touched        bool
	restored       bool
	reprojected    bool
}

// propLease is a pointer-free transient SpringState/TransitionState for one actively
// animating property of one AnimNode. Freed immediately on settle (0 idle leases).
type propLease struct {
	key           uint64
	nodeIdx       int
	prop          animProp
	useTransition bool
	hasApplied    bool
	everApplied   bool
	freshWall     bool
	target        float32
	fromColor     [4]float32
	toColor       [4]float32
	spring        motion.SpringState
	trans         motion.TransitionState
}

type bindTransformDelta struct {
	hasBind              bool
	dx, dy               float32
	hasSX, hasSY, hasRot bool
	sx, sy, rot          float32
	hasOrigin            bool
	originX, originY     float32
}

func (pl *propLease) active() bool {
	if pl.useTransition {
		return pl.trans.Active()
	}
	return pl.spring.Active()
}

func (pl *propLease) value() float32 {
	if pl.useTransition {
		return pl.trans.Value()
	}
	return float32(pl.spring.Value())
}

func (pl *propLease) step(dt, wallDT time.Duration, reducedMotion bool) bool {
	slotWallDT := wallDT
	if pl.freshWall {
		pl.freshWall = false
		slotWallDT = dt
	}
	if pl.useTransition {
		if pl.trans.Active() {
			pl.trans.StepWithWall(dt, slotWallDT, reducedMotion)
		}
		return pl.trans.Active()
	}
	if pl.spring.Active() {
		pl.spring.Step(dt, reducedMotion)
	}
	return pl.spring.Active()
}

func animResolvedRelRect(an *AnimNode) geom.RectF {
	if an.RelRect.W > 0 || an.RelRect.H > 0 || an.RelRect.X != 0 || an.RelRect.Y != 0 {
		return an.RelRect
	}
	return an.Rect
}

func animResolvedScale(an *AnimNode) (sx, sy float32) {
	sx, sy = an.SX, an.SY
	if an.Flags&AnimFlagSX == 0 && sx == 0 {
		sx = 1
	}
	if an.Flags&AnimFlagSY == 0 && sy == 0 {
		sy = 1
	}
	return sx, sy
}

func animSpringSpec(an *AnimNode, dipSpace bool) motion.SpringSpec {
	spec := an.Spring
	if spec.Instant {
		return spec
	}
	if spec.Stiffness <= 0 {
		spec = motion.SpringSpec{Stiffness: 320, Damping: 32, Mass: 1}
	}
	if dipSpace && spec.SettleEps <= 0 {
		spec = spec.ForDIP()
	}
	return spec
}

func animTransitionSpec(an *AnimNode) motion.TransitionSpec {
	spec := an.Transition.MotionSpec()
	if !spec.Instant && spec.Duration <= 0 {
		spec = motion.DefaultTransitionSpec()
	}
	return spec
}

func (b *ChannelBank) findPropLeaseLocked(key uint64, prop animProp) *propLease {
	for i := range b.animLeases {
		if b.animLeases[i].key == key && b.animLeases[i].prop == prop {
			return &b.animLeases[i]
		}
	}
	return nil
}

func removeAnimKeyLeases(leases []propLease, key uint64) []propLease {
	kept := leases[:0]
	for _, pl := range leases {
		if pl.key != key {
			kept = append(kept, pl)
		}
	}
	return kept
}

func (b *ChannelBank) beginAnimInstallLocked(resized bool) {
	if resized && len(b.animLeases) > 0 {
		kept := b.animLeases[:0]
		for _, pl := range b.animLeases {
			if !pl.prop.isFLIP() {
				kept = append(kept, pl)
			}
		}
		b.animLeases = kept
	}
	clear(b.animCurr)
}

func (b *ChannelBank) diffFLIPPropLocked(key uint64, nodeIdx int, prop animProp, delta float32, an *AnimNode) {
	if pl := b.findPropLeaseLocked(key, prop); pl != nil {
		pl.nodeIdx = nodeIdx
		pl.hasApplied = false
		if an.UseTransition {
			spec := animTransitionSpec(an)
			if spec.Instant || spec.Duration <= 0 {
				pl.useTransition = true
				pl.trans.Snap(0)
				pl.target = 0
				return
			}
			if delta != 0 || !pl.useTransition {
				cur := pl.value() + delta
				tr := motion.NewTransitionState(cur)
				tr.SetTarget(0, spec)
				pl.useTransition, pl.trans, pl.target, pl.freshWall = true, tr, 0, true
			}
			return
		}
		spec := animSpringSpec(an, true)
		if spec.Instant {
			pl.useTransition = false
			pl.spring.Snap(0)
			pl.target = 0
			return
		}
		if pl.useTransition {
			cur := float64(pl.value() + delta)
			sp := motion.NewSpringState(cur, spec)
			sp.SetTarget(0, spec)
			pl.useTransition, pl.spring, pl.target = false, sp, 0
			return
		}
		if delta != 0 {
			pl.spring.OffsetValue(float64(delta))
		}
		pl.spring.SetTarget(0, spec)
		pl.target = 0
		return
	}
	if math.Abs(float64(delta)) <= 0.5 {
		return
	}
	if an.UseTransition {
		spec := animTransitionSpec(an)
		if spec.Instant || spec.Duration <= 0 {
			return
		}
		tr := motion.NewTransitionState(delta)
		tr.SetTarget(0, spec)
		if tr.Active() {
			b.animLeases = append(b.animLeases, propLease{
				key: key, nodeIdx: nodeIdx, prop: prop, useTransition: true, freshWall: true, target: 0, trans: tr,
			})
		}
		return
	}
	spec := animSpringSpec(an, true)
	if spec.Instant {
		return
	}
	sp := motion.NewSpringState(float64(delta), spec)
	sp.SetTarget(0, spec)
	if sp.Active() {
		b.animLeases = append(b.animLeases, propLease{
			key: key, nodeIdx: nodeIdx, prop: prop, freshWall: true, target: 0, spring: sp,
		})
	}
}

func (b *ChannelBank) diffValuePropLocked(key uint64, nodeIdx int, prop animProp, prevVal, currVal, eps float32, dipSpace bool, an *AnimNode) {
	if pl := b.findPropLeaseLocked(key, prop); pl != nil {
		pl.nodeIdx = nodeIdx
		pl.hasApplied = false
		if math.Abs(float64(currVal-pl.target)) <= float64(eps) {
			return
		}
		if an.UseTransition {
			spec := animTransitionSpec(an)
			wasActive := pl.active()
			if !pl.useTransition {
				pl.trans = motion.NewTransitionState(pl.value())
				pl.useTransition = true
			}
			pl.trans.SetTarget(currVal, spec)
			pl.target = currVal
			if !wasActive || spec.Delay > 0 {
				pl.freshWall = true
			}
			return
		}
		spec := animSpringSpec(an, dipSpace)
		if pl.useTransition {
			pl.spring = motion.NewSpringState(float64(pl.value()), spec)
			pl.useTransition = false
		}
		pl.spring.SetTarget(float64(currVal), spec)
		pl.target = currVal
		return
	}
	if math.Abs(float64(currVal-prevVal)) <= float64(eps) {
		return
	}
	if an.UseTransition {
		spec := animTransitionSpec(an)
		if spec.Instant || spec.Duration <= 0 {
			return
		}
		tr := motion.NewTransitionState(prevVal)
		tr.SetTarget(currVal, spec)
		if tr.Active() {
			b.animLeases = append(b.animLeases, propLease{
				key: key, nodeIdx: nodeIdx, prop: prop, useTransition: true, freshWall: true, target: currVal, trans: tr,
			})
		}
		return
	}
	spec := animSpringSpec(an, dipSpace)
	if spec.Instant {
		return
	}
	sp := motion.NewSpringState(float64(prevVal), spec)
	sp.SetTarget(float64(currVal), spec)
	if sp.Active() {
		b.animLeases = append(b.animLeases, propLease{
			key: key, nodeIdx: nodeIdx, prop: prop, freshWall: true, target: currVal, spring: sp,
		})
	}
}

func animColorsClose(a, b [4]float32, eps float32) bool {
	return math.Abs(float64(a[0]-b[0])) <= float64(eps) &&
		math.Abs(float64(a[1]-b[1])) <= float64(eps) &&
		math.Abs(float64(a[2]-b[2])) <= float64(eps) &&
		math.Abs(float64(a[3]-b[3])) <= float64(eps)
}

func (b *ChannelBank) diffColorPropLocked(key uint64, nodeIdx int, prop animProp, prevCol, currCol [4]float32, an *AnimNode) {
	if pl := b.findPropLeaseLocked(key, prop); pl != nil {
		pl.nodeIdx = nodeIdx
		pl.hasApplied = false
		targetCol, otherCol := pl.toColor, pl.fromColor
		if pl.target == 0 {
			targetCol, otherCol = pl.fromColor, pl.toColor
		}
		if animColorsClose(currCol, targetCol, 1e-4) {
			return
		}
		// Reversing toward the opposite endpoint preserves spring velocity and proportional reverse timing.
		if animColorsClose(currCol, otherCol, 1e-4) {
			newTarget := float32(1)
			if pl.target != 0 {
				newTarget = 0
			}
			if an.UseTransition {
				spec := animTransitionSpec(an)
				wasActive := pl.active()
				if !pl.useTransition {
					pl.trans = motion.NewTransitionState(pl.value())
					pl.useTransition = true
				}
				pl.trans.SetTarget(newTarget, spec)
				pl.target = newTarget
				if !wasActive || spec.Delay > 0 {
					pl.freshWall = true
				}
				return
			}
			spec := animSpringSpec(an, false)
			if pl.useTransition {
				pl.spring = motion.NewSpringState(float64(pl.value()), spec)
				pl.useTransition = false
			}
			pl.spring.SetTarget(float64(newTarget), spec)
			pl.target = newTarget
			return
		}
		// Retargeting to a third color starts seamlessly from the current perceptual Oklab color.
		curCol := scene.OklabPremulLerp(pl.fromColor, pl.toColor, min(max(pl.value(), 0), 1))
		pl.fromColor, pl.toColor, pl.target = curCol, currCol, 1
		if an.UseTransition {
			spec := animTransitionSpec(an)
			pl.trans = motion.NewTransitionState(0)
			pl.trans.SetTarget(1, spec)
			pl.useTransition = true
			pl.freshWall = true
			return
		}
		spec := animSpringSpec(an, false)
		pl.spring = motion.NewSpringState(0, spec)
		pl.spring.SetTarget(1, spec)
		pl.useTransition = false
		return
	}
	if animColorsClose(prevCol, currCol, 1e-4) {
		return
	}
	if an.UseTransition {
		spec := animTransitionSpec(an)
		if spec.Instant || spec.Duration <= 0 {
			return
		}
		tr := motion.NewTransitionState(0)
		tr.SetTarget(1, spec)
		if tr.Active() {
			b.animLeases = append(b.animLeases, propLease{
				key: key, nodeIdx: nodeIdx, prop: prop, useTransition: true, freshWall: true,
				target: 1, fromColor: prevCol, toColor: currCol, trans: tr,
			})
		}
		return
	}
	spec := animSpringSpec(an, false)
	if spec.Instant {
		return
	}
	sp := motion.NewSpringState(0, spec)
	sp.SetTarget(1, spec)
	if sp.Active() {
		b.animLeases = append(b.animLeases, propLease{
			key: key, nodeIdx: nodeIdx, prop: prop, freshWall: true,
			target: 1, fromColor: prevCol, toColor: currCol, spring: sp,
		})
	}
}

func (b *ChannelBank) recordAnimNodeLocked(an *AnimNode, nodeIdx int, resized bool) {
	if an.Key == 0 || an.Flags == 0 {
		return
	}
	relRect := animResolvedRelRect(an)
	sx, sy := animResolvedScale(an)
	snap := animSnapshot{
		parentKey: an.ParentKey,
		nodeIdx:   nodeIdx,
		rect:      relRect,
		bg:        an.Bg,
		fg:        an.Fg,
		border:    an.Border,
		opacity:   an.Opacity,
		radius:    an.Radius,
		tx:        an.TX,
		ty:        an.TY,
		sx:        sx,
		sy:        sy,
		rot:       an.Rot,
	}
	b.animCurr[an.Key] = snap
	if an.TransformSlot != 0 {
		b.activeXFKeys[animXFStableKey(an.Key)] = struct{}{}
	}
	if an.Flags&AnimFlagInstant != 0 {
		b.animLeases = removeAnimKeyLeases(b.animLeases, an.Key)
		return
	}
	prev, ok := b.animPrev[an.Key]
	if !ok {
		return
	}
	if !resized && prev.parentKey == an.ParentKey {
		if an.Flags&AnimFlagPos != 0 && an.TransformSlot != 0 {
			dx := float32(prev.rect.X - relRect.X)
			dy := float32(prev.rect.Y - relRect.Y)
			b.diffFLIPPropLocked(an.Key, nodeIdx, animPropPosX, dx, an)
			b.diffFLIPPropLocked(an.Key, nodeIdx, animPropPosY, dy, an)
		}
		if an.Flags&AnimFlagSize != 0 && (an.HasBgItem || an.HasBorderItem || an.HasClip) {
			dw := float32(prev.rect.W - relRect.W)
			dh := float32(prev.rect.H - relRect.H)
			b.diffFLIPPropLocked(an.Key, nodeIdx, animPropSizeW, dw, an)
			b.diffFLIPPropLocked(an.Key, nodeIdx, animPropSizeH, dh, an)
		}
	}
	if an.Flags&AnimFlagBg != 0 && an.HasBgItem {
		b.diffColorPropLocked(an.Key, nodeIdx, animPropBg, prev.bg, an.Bg, an)
	}
	if an.Flags&AnimFlagFg != 0 && (an.FgItemCount > 0 || an.FgParamCount > 0) {
		b.diffColorPropLocked(an.Key, nodeIdx, animPropFg, prev.fg, an.Fg, an)
	}
	if an.Flags&AnimFlagBorder != 0 && an.HasBorderItem {
		b.diffColorPropLocked(an.Key, nodeIdx, animPropBorder, prev.border, an.Border, an)
	}
	if an.Flags&AnimFlagOpacity != 0 && an.HasLayerOp {
		b.diffValuePropLocked(an.Key, nodeIdx, animPropOpacity, prev.opacity, an.Opacity, 1e-4, false, an)
	}
	if an.Flags&AnimFlagRadius != 0 && (an.HasBgItem || an.HasBorderItem || an.HasClip) {
		b.diffValuePropLocked(an.Key, nodeIdx, animPropRadius, prev.radius, an.Radius, 0.05, true, an)
	}
	if an.TransformSlot != 0 {
		if an.Flags&AnimFlagTX != 0 {
			b.diffValuePropLocked(an.Key, nodeIdx, animPropTX, prev.tx, an.TX, 0.05, true, an)
		}
		if an.Flags&AnimFlagTY != 0 {
			b.diffValuePropLocked(an.Key, nodeIdx, animPropTY, prev.ty, an.TY, 0.05, true, an)
		}
		if an.Flags&AnimFlagSX != 0 {
			b.diffValuePropLocked(an.Key, nodeIdx, animPropSX, prev.sx, sx, 1e-4, false, an)
		}
		if an.Flags&AnimFlagSY != 0 {
			b.diffValuePropLocked(an.Key, nodeIdx, animPropSY, prev.sy, sy, 1e-4, false, an)
		}
		if an.Flags&AnimFlagRot != 0 {
			b.diffValuePropLocked(an.Key, nodeIdx, animPropRot, prev.rot, an.Rot, 1e-4, false, an)
		}
	}
}

func (b *ChannelBank) finishAnimInstallLocked(meta *SceneMeta) {
	kept := b.animLeases[:0]
	for _, pl := range b.animLeases {
		snap, ok := b.animCurr[pl.key]
		if !ok || snap.nodeIdx < 0 || snap.nodeIdx >= len(meta.AnimNodes) {
			continue
		}
		an := &meta.AnimNodes[snap.nodeIdx]
		if an.Key != pl.key || an.Flags == 0 {
			continue
		}
		if pl.prop.isTransform() && an.TransformSlot == 0 {
			continue
		}
		pl.nodeIdx = snap.nodeIdx
		kept = append(kept, pl)
	}
	b.animLeases = kept
	b.ActiveAnimLeases = len(b.animLeases)
	b.animPrev, b.animCurr = b.animCurr, b.animPrev
	if len(b.animLayerBase) > 0 {
		for k := range b.animLayerBase {
			if _, ok := b.animPrev[k]; !ok {
				delete(b.animLayerBase, k)
			}
		}
	}
}

func (b *ChannelBank) stepAnimLeasesLocked(dt, wallDT time.Duration, reducedMotion bool) bool {
	if len(b.animLeases) == 0 {
		return false
	}
	stillActive := false
	kept := b.animLeases[:0]
	for i := range b.animLeases {
		pl := b.animLeases[i]
		act := pl.step(dt, wallDT, reducedMotion)
		if !act && !pl.everApplied {
			continue
		}
		stillActive = stillActive || act
		kept = append(kept, pl)
	}
	b.animLeases = kept
	b.ActiveAnimLeases = len(b.animLeases)
	return stillActive
}

func (b *ChannelBank) prepareXFAnimIdxLocked(meta *SceneMeta, nXFs int) {
	if cap(b.xfAnimIdx) < nXFs {
		b.xfAnimIdx = make([]int, nXFs)
	} else {
		b.xfAnimIdx = b.xfAnimIdx[:nXFs]
	}
	for i := range b.xfAnimIdx {
		b.xfAnimIdx[i] = -1
	}
	if len(b.animLeases) == 0 || meta == nil {
		return
	}
	for i := range b.animLeases {
		pl := &b.animLeases[i]
		if !pl.prop.isTransform() || pl.nodeIdx < 0 || pl.nodeIdx >= len(meta.AnimNodes) {
			continue
		}
		if slot := int(meta.AnimNodes[pl.nodeIdx].TransformSlot); slot > 0 && slot < len(b.xfAnimIdx) {
			b.xfAnimIdx[slot] = pl.nodeIdx
		}
	}
}

func animXFStableKey(key uint64) uint64 {
	return key ^ (uint64(0xA5) << 56)
}

func (b *ChannelBank) evalAnimTransformLocked(an *AnimNode, nodeIdx int, evalNode TransformNode, bindDelta bindTransformDelta, markApplied bool) (TransformNode, bool) {
	if evalNode.Is3D {
		return evalNode, false
	}
	tx, ty := an.TX, an.TY
	targetSX, targetSY := animResolvedScale(an)
	sx, sy := targetSX, targetSY
	rot := an.Rot
	var flipDX, flipDY float32
	hasLocalXF := false
	hasFlipPos := false
	hasAnimSX, hasAnimSY, hasAnimRot := false, false, false
	animating := false

	for i := range b.animLeases {
		pl := &b.animLeases[i]
		if pl.nodeIdx != nodeIdx || !pl.prop.isTransform() {
			continue
		}
		if markApplied {
			pl.hasApplied = true
			pl.everApplied = true
		}
		if pl.active() {
			animating = true
		}
		v := pl.value()
		switch pl.prop {
		case animPropPosX:
			flipDX = v
			hasFlipPos = true
		case animPropPosY:
			flipDY = v
			hasFlipPos = true
		case animPropTX:
			tx = v
			hasLocalXF = true
		case animPropTY:
			ty = v
			hasLocalXF = true
		case animPropSX:
			sx = v
			hasAnimSX = true
			hasLocalXF = true
		case animPropSY:
			sy = v
			hasAnimSY = true
			hasLocalXF = true
		case animPropRot:
			rot = v
			hasAnimRot = true
			hasLocalXF = true
		}
	}
	if hasLocalXF {
		if bindDelta.hasBind {
			tx += bindDelta.dx
			ty += bindDelta.dy
			if bindDelta.hasSX {
				if hasAnimSX && targetSX != 0 {
					sx = bindDelta.sx * (sx / targetSX)
				} else {
					sx = bindDelta.sx
				}
			}
			if bindDelta.hasSY {
				if hasAnimSY && targetSY != 0 {
					sy = bindDelta.sy * (sy / targetSY)
				} else {
					sy = bindDelta.sy
				}
			}
			if bindDelta.hasRot {
				if hasAnimRot {
					rot = bindDelta.rot + (rot - an.Rot)
				} else {
					rot = bindDelta.rot
				}
			}
		}
		c, sn := float32(1), float32(0)
		if rot != 0 {
			c = float32(math.Cos(float64(rot)))
			sn = float32(math.Sin(float64(rot)))
		}
		xf2d := scene.Transform2D{c * sx, sn * sx, -sn * sy, c * sy, tx, ty}
		hasOrigin, ox, oy := an.HasOrigin, an.OriginX, an.OriginY
		if !hasOrigin && bindDelta.hasOrigin {
			hasOrigin, ox, oy = true, bindDelta.originX, bindDelta.originY
		}
		if hasOrigin && (sx != 1 || sy != 1 || rot != 0) {
			xf2d[4] += ox - (xf2d[0]*ox + xf2d[2]*oy)
			xf2d[5] += oy - (xf2d[1]*ox + xf2d[3]*oy)
		}
		if sx != 1 || sy != 1 || rot != 0 {
			evalNode.SnapPixels = false
		}
		xf2d[4] += flipDX
		xf2d[5] += flipDY
		evalNode.Local2D = xf2d
	} else if hasFlipPos {
		evalNode.Local2D[4] += flipDX
		evalNode.Local2D[5] += flipDY
	}
	return evalNode, animating
}

func (b *ChannelBank) applyAnimPropsLocked(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid) (mutated int, damage geom.RectF) {
	b.animMutItems = b.animMutItems[:0]
	b.animMutParams = b.animMutParams[:0]
	b.animMutLayers = b.animMutLayers[:0]
	b.animMutComp = b.animMutComp[:0]
	if len(b.animAncestorBases) > 0 {
		b.prepareAnimAncestorLayersLocked(meta, work)
	}
	if len(b.animLeases) == 0 || meta == nil || len(meta.AnimNodes) == 0 {
		if len(b.animAncestorBases) > 0 {
			return b.finalizeAnimAncestorLayersLocked(meta, work, grid, 0, geom.RectF{})
		}
		return 0, geom.RectF{}
	}

	b.animNodeScratch = b.animNodeScratch[:0]
	for i := range b.animLeases {
		pl := &b.animLeases[i]
		if pl.prop.isTransform() || pl.nodeIdx < 0 || pl.nodeIdx >= len(meta.AnimNodes) {
			continue
		}
		found := false
		for _, idx := range b.animNodeScratch {
			if idx == pl.nodeIdx {
				found = true
				break
			}
		}
		if !found {
			b.animNodeScratch = append(b.animNodeScratch, pl.nodeIdx)
		}
	}

	for _, nodeIdx := range b.animNodeScratch {
		an := &meta.AnimNodes[nodeIdx]
		bg, fg, border := an.Bg, an.Fg, an.Border
		opacity, radius := an.Opacity, an.Radius
		var dw, dh float32
		hasBg, hasFg, hasBorder, hasOpacity, hasRadius, hasSize, sizeActive := false, false, false, false, false, false, false

		for i := range b.animLeases {
			pl := &b.animLeases[i]
			if pl.nodeIdx != nodeIdx || pl.prop.isTransform() {
				continue
			}
			pl.hasApplied = true
			pl.everApplied = true
			v := pl.value()
			switch pl.prop {
			case animPropSizeW:
				dw, hasSize = v, true
				if pl.active() {
					sizeActive = true
				}
			case animPropSizeH:
				dh, hasSize = v, true
				if pl.active() {
					sizeActive = true
				}
			case animPropBg:
				bg, hasBg = scene.OklabPremulLerp(pl.fromColor, pl.toColor, min(max(v, 0), 1)), true
			case animPropFg:
				fg, hasFg = scene.OklabPremulLerp(pl.fromColor, pl.toColor, min(max(v, 0), 1)), true
			case animPropBorder:
				border, hasBorder = scene.OklabPremulLerp(pl.fromColor, pl.toColor, min(max(v, 0), 1)), true
			case animPropOpacity:
				opacity, hasOpacity = min(max(v, 0), 1), true
			case animPropRadius:
				radius, hasRadius = max(v, 0), true
			}
		}

		// Track whether bg/border item slots mutated so we emit at most 1 PatchRec per item slot.
		bgMutated, borderMutated := false, false
		sameBgBorder := an.HasBgItem && an.HasBorderItem && an.BgItemSlot == an.BorderItemSlot

		if hasBg && an.HasBgItem {
			if pid := scene.ParamID(an.BgParamSlot); pid > 0 && int(pid) < len(work.Params) && work.Params[pid].Color != bg {
				work.Params[pid].Color = bg
				work.MarkPoolDirty(scene.DirtyTrackParams, uint32(pid), 1)
				b.animMutParams = append(b.animMutParams, uint32(pid))
				mutated++
				damage = projectSceneDamage(work, grid, damage, animItemXF(work, an.BgItemSlot, an.ParentXF), an.Rect)
			}
			if int(an.BgItemSlot) < len(work.Items) {
				it := &work.Items[an.BgItemSlot]
				if it.Color0 != bg {
					it.Color0 = bg
					syncRectOpaqueAndAlphaBounds(work, an.BgItemSlot)
					bgMutated = true
					damage = projectSceneDamage(work, grid, damage, animItemXF(work, an.BgItemSlot, an.ParentXF), an.Rect)
				}
			}
		}

		if hasBorder && an.HasBorderItem && int(an.BorderItemSlot) < len(work.Items) {
			it := &work.Items[an.BorderItemSlot]
			aux := scene.PackBorderAlpha(border[3])
			k, pid, oldAux := scene.UnpackItemKind(it.Kind)
			if it.Param[1] != border[0] || it.Param[2] != border[1] || it.Param[3] != border[2] || oldAux != aux {
				it.Param[1], it.Param[2], it.Param[3] = border[0], border[1], border[2]
				it.Kind = scene.PackItemKind(k, pid, aux)
				syncRectOpaqueAndAlphaBounds(work, an.BorderItemSlot)
				if sameBgBorder {
					bgMutated = true
				} else {
					borderMutated = true
				}
				damage = projectSceneDamage(work, grid, damage, animItemXF(work, an.BorderItemSlot, an.ParentXF), an.Rect)
			}
		}

		if hasRadius {
			patchItemRadius := func(slot uint32) bool {
				if int(slot) >= len(work.Items) || int(slot) >= len(work.Bounds) {
					return false
				}
				it, bd := &work.Items[slot], &work.Bounds[slot]
				xfIdx, flags := scene.UnpackXFFlags(it.XFFlags)
				clearedPacked := flags&scene.FlagRadii4Packed != 0
				if clearedPacked {
					it.XFFlags = scene.PackXFFlags(xfIdx, flags&^scene.FlagRadii4Packed)
					bd.XFFlags = it.XFFlags
				}
				if it.Extra0 != radius || clearedPacked {
					it.Extra0 = radius
					damage = projectSceneDamage(work, grid, damage, xfIdx, an.Rect)
					return true
				}
				return false
			}
			if an.HasBgItem && patchItemRadius(an.BgItemSlot) {
				bgMutated = true
			}
			if an.HasBorderItem && !sameBgBorder && patchItemRadius(an.BorderItemSlot) {
				borderMutated = true
			}
			if an.HasClip && an.ClipSlot >= 0 && int(an.ClipSlot) < len(work.Clips) {
				cl := &work.Clips[an.ClipSlot]
				cr := max(radius-an.ClipRadiusInset, 0)
				newRadii := [4]float32{cr, cr, cr, cr}
				newFlags := (cl.Flags &^ uint32(scene.ClipFlagAxisRect)) | uint32(scene.ClipFlagUniform)
				if cl.Radii != newRadii || cl.Flags != newFlags {
					cl.Radii = newRadii
					cl.Flags = newFlags
					work.MarkPoolDirty(scene.DirtyTrackClips, uint32(an.ClipSlot), 1)
					mutated++
					damage = projectSceneDamage(work, grid, damage, an.ParentXF, an.Rect)
				}
			}
		}

		if hasSize {
			rel := animResolvedRelRect(an)
			patchItemSize := func(slot uint32, baseW, baseH float32) bool {
				if int(slot) >= len(work.Items) || int(slot) >= len(work.Bounds) {
					return false
				}
				if baseW <= 0 && baseH <= 0 {
					baseW, baseH = float32(rel.W), float32(rel.H)
				}
				w, h := max(baseW+dw, 0), max(baseH+dh, 0)
				it, bd := &work.Items[slot], &work.Bounds[slot]
				if w != it.Geom[2] || h != it.Geom[3] {
					oldLocal := cullBoundsRect(bd)
					padR := max(bd.LX1-(it.Geom[0]+it.Geom[2]), 0)
					padB := max(bd.LY1-(it.Geom[1]+it.Geom[3]), 0)
					it.Geom[2], it.Geom[3] = w, h
					bd.LX1, bd.LY1 = it.Geom[0]+w+padR, it.Geom[1]+h+padB
					xfIdx := animItemXF(work, slot, an.ParentXF)
					damage = projectSceneDamage(work, grid, projectSceneDamage(work, grid, damage, xfIdx, oldLocal), xfIdx, cullBoundsRect(bd))
					return true
				}
				return false
			}
			if an.HasBgItem && patchItemSize(an.BgItemSlot, an.BgBaseW, an.BgBaseH) {
				bgMutated = true
			}
			if an.HasBorderItem && !sameBgBorder && patchItemSize(an.BorderItemSlot, an.BorderBaseW, an.BorderBaseH) {
				borderMutated = true
			}
			if an.HasClip && an.ClipSlot >= 0 && int(an.ClipSlot) < len(work.Clips) {
				cl := &work.Clips[an.ClipSlot]
				baseW, baseH := an.ClipBaseW, an.ClipBaseH
				if baseW <= 0 && baseH <= 0 {
					baseW, baseH = float32(rel.W), float32(rel.H)
				}
				w, h := max(baseW+dw, 0), max(baseH+dh, 0)
				if w != cl.Rect[2] || h != cl.Rect[3] {
					oldR := geom.RectF{X: float64(cl.Rect[0]), Y: float64(cl.Rect[1]), W: float64(cl.Rect[2]), H: float64(cl.Rect[3])}
					cl.Rect[2], cl.Rect[3] = w, h
					work.MarkPoolDirty(scene.DirtyTrackClips, uint32(an.ClipSlot), 1)
					mutated++
					damage = projectSceneDamage(work, grid, projectSceneDamage(work, grid, damage, an.ParentXF, oldR), an.ParentXF, geom.RectF{X: oldR.X, Y: oldR.Y, W: float64(w), H: float64(h)})
				}
			}
			if an.HasLayerOp && int(an.LayerOpSlot) < len(work.LayerOps) {
				op := &work.LayerOps[an.LayerOpSlot]
				var wantBounds geom.RectF
				hasWant := false
				for gi := range meta.LayerGeos {
					lg := &meta.LayerGeos[gi]
					if lg.OpIdx != an.LayerOpSlot || lg.Local.W <= 0 || lg.Local.H <= 0 || int(lg.XFIdx) >= len(work.Transforms) {
						continue
					}
					local := lg.Local
					if dw > 0 {
						local.W += float64(dw)
					}
					if dh > 0 {
						local.H += float64(dh)
					}
					if pr, ok := scene.ProjectRectH(work.Transforms[lg.XFIdx], local); ok {
						wantBounds, hasWant = pr, true
					}
					break
				}
				if !hasWant {
					if b.animLayerBase == nil {
						b.animLayerBase = make(map[uint64]animLayerBaseEntry, 4)
					}
					entry, ok := b.animLayerBase[an.Key]
					if !ok || entry.rect != an.Rect {
						entry = animLayerBaseEntry{rect: an.Rect, bounds: op.Bounds}
						b.animLayerBase[an.Key] = entry
					}
					wantBounds = entry.bounds
					if wantBounds.W <= 0 && wantBounds.H <= 0 {
						wantBounds = an.Rect
					}
					if dw > 0 {
						wantBounds.W += float64(dw)
					}
					if dh > 0 {
						wantBounds.H += float64(dh)
					}
					hasWant = wantBounds.W > 0 && wantBounds.H > 0
				}
				if hasWant && op.Bounds != wantBounds {
					damage = markSceneDamage(grid, markSceneDamage(grid, damage, op.Bounds), wantBounds)
					op.Bounds = wantBounds
					if int(op.SpanIdx) < len(work.Spans) {
						work.Spans[op.SpanIdx].Bounds = wantBounds
					}
					mutated++
				}
			}
			if len(work.LayerOps) > 0 && len(work.Spans) > 0 && (sizeActive || dw > 0 || dh > 0) {
				b.expandAnimAncestorLayersLocked(work, an, sameBgBorder, sizeActive)
			}
		}

		if bgMutated {
			b.emitItemPatch(work, an.BgItemSlot)
			b.animMutItems = append(b.animMutItems, an.BgItemSlot)
			mutated++
		}
		if borderMutated {
			b.emitItemPatch(work, an.BorderItemSlot)
			b.animMutItems = append(b.animMutItems, an.BorderItemSlot)
			mutated++
		}

		if hasFg && an.FgParamCount > 0 {
			dmgXF := an.TransformSlot
			if dmgXF == 0 {
				dmgXF = an.ParentXF
			}
			end := an.FgParamStart + an.FgParamCount
			for pid := an.FgParamStart; pid < end && int(pid) < len(work.Params); pid++ {
				col := fg
				if a := work.Params[pid].Scalars[0]; a > 0 && a < 0.9999 {
					col = [4]float32{fg[0] * a, fg[1] * a, fg[2] * a, fg[3] * a}
				}
				if work.Params[pid].Color != col {
					work.Params[pid].Color = col
					work.MarkPoolDirty(scene.DirtyTrackParams, pid, 1)
					b.animMutParams = append(b.animMutParams, pid)
					mutated++
					damage = projectSceneDamage(work, grid, damage, dmgXF, an.Rect)
				}
			}
		} else if hasFg && an.FgItemCount > 0 {
			end := an.FgItemStart + an.FgItemCount
			for slot := an.FgItemStart; slot < end && int(slot) < len(work.Items); slot++ {
				if work.Items[slot].Color0 != fg {
					work.Items[slot].Color0 = fg
					b.emitItemPatch(work, slot)
					b.animMutItems = append(b.animMutItems, slot)
					mutated++
					damage = projectItemDamage(work, grid, damage, slot, an.ParentXF, an.Rect)
				}
			}
		}

		if hasOpacity && an.HasLayerOp && int(an.LayerOpSlot) < len(work.LayerOps) {
			op := &work.LayerOps[an.LayerOpSlot]
			if op.Opacity != opacity {
				op.Opacity = opacity
				b.animMutLayers = append(b.animMutLayers, an.LayerOpSlot)
				mutated++
				if op.Bounds.W > 0 && op.Bounds.H > 0 {
					damage = markSceneDamage(grid, damage, op.Bounds)
				} else {
					damage = projectSceneDamage(work, grid, damage, an.ParentXF, an.Rect)
				}
			}
		}
		if hasOpacity && an.CompLayerID != 0 {
			if idx := findCompositorLayer(work.CompositorLayers, 0, an.CompLayerID); idx >= 0 {
				if work.CompositorLayers[idx].Opacity != opacity {
					work.CompositorLayers[idx].Opacity = opacity
					b.animMutComp = append(b.animMutComp, an.CompLayerID)
					mutated++
					dmgXF := an.ParentXF
					if dmgXF == 0 {
						dmgXF = work.CompositorLayers[idx].XFIdx
					}
					damage = projectSceneDamage(work, grid, damage, dmgXF, an.Rect)
				}
			}
		}
	}
	if len(b.animAncestorBases) > 0 {
		mutated, damage = b.finalizeAnimAncestorLayersLocked(meta, work, grid, mutated, damage)
	}
	return mutated, damage
}

// RestoreAnimAncestorLayers restores any ancestor LayerOps temporarily expanded
// by AnimFlagSize animations back to their committed base bounds before SceneStore
// retains or re-materializes work, preserving appliedBounds for next-frame damage.
func (b *ChannelBank) RestoreAnimAncestorLayers(work *scene.GPUScene) {
	if b == nil || work == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.animAncestorBases {
		e := &b.animAncestorBases[i]
		if e.restored {
			continue
		}
		if int(e.opIdx) < len(work.LayerOps) {
			op := &work.LayerOps[e.opIdx]
			if op.Kind == e.kind && op.SpanIdx == e.spanIdx {
				op.Bounds = e.baseBounds
				if e.hasSpan && int(op.SpanIdx) < len(work.Spans) {
					work.Spans[op.SpanIdx].Bounds = e.baseSpanBounds
				}
			}
		}
		e.restored = true
	}
}

func (b *ChannelBank) findAnimAncestorBaseLocked(opIdx uint32) *animAncestorLayerBase {
	for i := range b.animAncestorBases {
		if b.animAncestorBases[i].opIdx == opIdx {
			return &b.animAncestorBases[i]
		}
	}
	return nil
}

func (b *ChannelBank) prepareAnimAncestorLayersLocked(meta *SceneMeta, work *scene.GPUScene) {
	sameScene := meta != nil && meta.SnapGen == b.animAncestorSnap && work.StoreVersion == b.animAncestorStoreVer
	kept := b.animAncestorBases[:0]
	for i := range b.animAncestorBases {
		e := b.animAncestorBases[i]
		if int(e.opIdx) >= len(work.LayerOps) {
			continue
		}
		op := &work.LayerOps[e.opIdx]
		if op.Kind != e.kind || op.SpanIdx != e.spanIdx {
			continue
		}
		if e.reprojected {
			e.reprojected = false
			e.restored = false
		} else if e.restored {
			e.baseBounds = op.Bounds
			e.hasSpan = int(op.SpanIdx) < len(work.Spans)
			if e.hasSpan {
				e.baseSpanBounds = work.Spans[op.SpanIdx].Bounds
			} else {
				e.baseSpanBounds = geom.RectF{}
			}
			e.restored = false
		} else if !sameScene && op.Bounds != e.appliedBounds {
			continue
		}
		e.wantBounds = e.baseBounds
		e.wantSpanBounds = e.baseSpanBounds
		e.touched = false
		kept = append(kept, e)
	}
	b.animAncestorBases = kept
}

func (b *ChannelBank) expandAnimAncestorLayersLocked(work *scene.GPUScene, an *AnimNode, sameBgBorder, sizeActive bool) {
	projectLocal := func(xfIdx uint16, r geom.RectF) geom.RectF {
		if r.W <= 0 || r.H <= 0 {
			return geom.RectF{}
		}
		if int(xfIdx) < len(work.Transforms) {
			if pr, ok := scene.ProjectRectH(work.Transforms[xfIdx], r); ok {
				return pr
			}
		}
		return r
	}
	var worldRect geom.RectF
	if an.HasBgItem && int(an.BgItemSlot) < len(work.Bounds) {
		xf := animItemXF(work, an.BgItemSlot, an.ParentXF)
		worldRect = unionRectF(worldRect, projectLocal(xf, cullBoundsRect(&work.Bounds[an.BgItemSlot])))
	}
	if an.HasBorderItem && !sameBgBorder && int(an.BorderItemSlot) < len(work.Bounds) {
		xf := animItemXF(work, an.BorderItemSlot, an.ParentXF)
		worldRect = unionRectF(worldRect, projectLocal(xf, cullBoundsRect(&work.Bounds[an.BorderItemSlot])))
	}
	if an.HasClip && an.ClipSlot >= 0 && int(an.ClipSlot) < len(work.Clips) {
		cl := &work.Clips[an.ClipSlot]
		cr := geom.RectF{X: float64(cl.Rect[0]), Y: float64(cl.Rect[1]), W: float64(cl.Rect[2]), H: float64(cl.Rect[3])}
		worldRect = unionRectF(worldRect, projectLocal(uint16(cl.XFIdx), cr))
	}
	if an.HasLayerOp && int(an.LayerOpSlot) < len(work.LayerOps) {
		worldRect = unionRectF(worldRect, work.LayerOps[an.LayerOpSlot].Bounds)
	}
	if worldRect.W <= 0 || worldRect.H <= 0 {
		return
	}

	ownLayerOp := int32(-1)
	if an.HasLayerOp {
		ownLayerOp = int32(an.LayerOpSlot)
	}
	var itemSlot uint32
	hasItem := false
	switch {
	case an.HasBgItem:
		itemSlot, hasItem = an.BgItemSlot, true
	case an.HasBorderItem:
		itemSlot, hasItem = an.BorderItemSlot, true
	case an.FgItemCount > 0:
		itemSlot, hasItem = an.FgItemStart, true
	}
	if !hasItem && ownLayerOp < 0 {
		return
	}

	type openLayer struct {
		opIdx     int
		startItem uint32
	}
	var stack [32]openLayer
	depth := 0
	for opIdx := range work.LayerOps {
		op := &work.LayerOps[opIdx]
		switch op.Kind {
		case scene.LayerOpPush, scene.LayerOpEffect, scene.LayerOpMaskBegin:
			if int(op.SpanIdx) < len(work.Spans) && depth < len(stack) {
				stack[depth] = openLayer{opIdx: opIdx, startItem: work.Spans[op.SpanIdx].FirstItem}
				depth++
			}
		case scene.LayerOpPop, scene.LayerOpMaskEnd:
			if depth > 0 {
				depth--
				top := stack[depth]
				if int32(top.opIdx) == ownLayerOp {
					continue
				}
				endItem := uint32(len(work.Items))
				if int(op.SpanIdx) < len(work.Spans) {
					endItem = work.Spans[op.SpanIdx].FirstItem
				}
				contained := (hasItem && itemSlot >= top.startItem && itemSlot < endItem) ||
					(!hasItem && ownLayerOp >= 0 && top.opIdx < int(ownLayerOp) && opIdx > int(ownLayerOp))
				if contained {
					b.touchAnimAncestorLayerLocked(work, uint32(top.opIdx), worldRect, sizeActive)
				}
			}
		}
	}
	for i := 0; i < depth; i++ {
		top := stack[i]
		if int32(top.opIdx) == ownLayerOp {
			continue
		}
		contained := (hasItem && itemSlot >= top.startItem) ||
			(!hasItem && ownLayerOp >= 0 && top.opIdx < int(ownLayerOp))
		if contained {
			b.touchAnimAncestorLayerLocked(work, uint32(top.opIdx), worldRect, sizeActive)
		}
	}
}

func (b *ChannelBank) touchAnimAncestorLayerLocked(work *scene.GPUScene, opIdx uint32, worldRect geom.RectF, sizeActive bool) {
	if int(opIdx) >= len(work.LayerOps) || worldRect.W <= 0 || worldRect.H <= 0 {
		return
	}
	if anc := b.findAnimAncestorBaseLocked(opIdx); anc != nil {
		anc.wantBounds = unionRectF(anc.wantBounds, worldRect)
		if anc.hasSpan {
			anc.wantSpanBounds = unionRectF(anc.wantSpanBounds, worldRect)
		}
		if sizeActive || anc.wantBounds != anc.baseBounds {
			anc.touched = true
		}
		return
	}
	op := &work.LayerOps[opIdx]
	expanded := unionRectF(op.Bounds, worldRect)
	if expanded == op.Bounds {
		return
	}
	hasSpan := int(op.SpanIdx) < len(work.Spans)
	var baseSpan, wantSpan geom.RectF
	if hasSpan {
		baseSpan = work.Spans[op.SpanIdx].Bounds
		wantSpan = unionRectF(baseSpan, worldRect)
	}
	b.animAncestorBases = append(b.animAncestorBases, animAncestorLayerBase{
		opIdx:          opIdx,
		spanIdx:        op.SpanIdx,
		kind:           op.Kind,
		baseBounds:     op.Bounds,
		baseSpanBounds: baseSpan,
		hasSpan:        hasSpan,
		appliedBounds:  op.Bounds,
		wantBounds:     expanded,
		wantSpanBounds: wantSpan,
		touched:        sizeActive || expanded != op.Bounds,
	})
}

func (b *ChannelBank) finalizeAnimAncestorLayersLocked(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid, mutated int, damage geom.RectF) (int, geom.RectF) {
	kept := b.animAncestorBases[:0]
	for i := range b.animAncestorBases {
		e := b.animAncestorBases[i]
		if int(e.opIdx) >= len(work.LayerOps) {
			continue
		}
		op := &work.LayerOps[e.opIdx]
		if op.Kind != e.kind || op.SpanIdx != e.spanIdx {
			continue
		}
		targetBounds := e.baseBounds
		targetSpanBounds := e.baseSpanBounds
		if e.touched {
			targetBounds = e.wantBounds
			targetSpanBounds = e.wantSpanBounds
		}
		if op.Bounds != targetBounds || e.appliedBounds != targetBounds {
			damage = markSceneDamage(grid, markSceneDamage(grid, damage, e.appliedBounds), targetBounds)
			op.Bounds = targetBounds
			mutated++
		}
		if e.hasSpan && int(op.SpanIdx) < len(work.Spans) {
			if work.Spans[op.SpanIdx].Bounds != targetSpanBounds {
				work.Spans[op.SpanIdx].Bounds = targetSpanBounds
			}
		}
		e.appliedBounds = targetBounds
		if e.touched {
			kept = append(kept, e)
		}
	}
	b.animAncestorBases = kept
	if meta != nil {
		b.animAncestorSnap = meta.SnapGen
	}
	b.animAncestorStoreVer = work.StoreVersion
	return mutated, damage
}

func (b *ChannelBank) compactSettledAnimLeasesLocked() {
	if len(b.animLeases) == 0 {
		return
	}
	kept := b.animLeases[:0]
	for _, pl := range b.animLeases {
		if pl.active() {
			kept = append(kept, pl)
		}
	}
	b.animLeases = kept
	b.ActiveAnimLeases = len(b.animLeases)
	if len(b.animLayerBase) > 0 {
		for k := range b.animLayerBase {
			hasSizeLease := false
			for i := range b.animLeases {
				pl := &b.animLeases[i]
				if pl.key == k && (pl.prop == animPropSizeW || pl.prop == animPropSizeH) {
					hasSizeLease = true
					break
				}
			}
			if !hasSizeLease {
				delete(b.animLayerBase, k)
			}
		}
	}
}

func animItemXF(work *scene.GPUScene, slot uint32, fallback uint16) uint16 {
	if int(slot) < len(work.Items) {
		xf, _ := scene.UnpackXFFlags(work.Items[slot].XFFlags)
		return xf
	}
	return fallback
}
