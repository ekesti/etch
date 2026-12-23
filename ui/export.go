package ui

import (
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
)

// exportLayer marks this subtree as a persistent zero-copy GPU export target
// readable by internal offscreen hosts via ExportPassReader.
func (h Node) exportLayer(id uint16, exportOnly bool) Node {
	if !h.ok() || id == 0 {
		return h
	}
	vis := h.c.v.vis(h.id)
	vis.ExportID, vis.ExportOnly, vis.HasExport = id, exportOnly, true
	h.c.v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
	return h
}

// AnimProp is a bitmask selecting which visual, transform, or FLIP properties
// participate in implicit L1 animation via Anim.Props. The zero value defaults
// to AnimVisual (all visual and transform properties).
type AnimProp uint16

const (
	AnimPos       AnimProp = AnimProp(rt.AnimFlagPos)
	AnimSize      AnimProp = AnimProp(rt.AnimFlagSize)
	AnimBg        AnimProp = AnimProp(rt.AnimFlagBg)
	AnimFg        AnimProp = AnimProp(rt.AnimFlagFg)
	AnimBorder    AnimProp = AnimProp(rt.AnimFlagBorder)
	AnimOpacity   AnimProp = AnimProp(rt.AnimFlagOpacity)
	AnimRadius    AnimProp = AnimProp(rt.AnimFlagRadius)
	AnimTranslate AnimProp = AnimProp(rt.AnimFlagTX | rt.AnimFlagTY)
	AnimScale     AnimProp = AnimProp(rt.AnimFlagSX | rt.AnimFlagSY)
	AnimRotate    AnimProp = AnimProp(rt.AnimFlagRot)

	AnimColors    AnimProp = AnimBg | AnimFg | AnimBorder
	AnimTransform AnimProp = AnimTranslate | AnimScale | AnimRotate
	AnimVisual    AnimProp = AnimProp(rt.AnimFlagsVisual)
	AnimAll       AnimProp = AnimProp(rt.AnimFlagsAll)
)

// Anim configures SwiftUI-style implicit L1 property animation on a Handle.
// On commit, L1 diffs previous vs current committed properties selected by Props
// (defaulting to AnimVisual: Bg, Fg, Border, Opacity, Radius, Translate, Scale,
// Rotate), leasing zero-pointer GPU springs or transitions with 0 idle channels.
// Include AnimPos and/or AnimSize in Props to enable 2D FLIP layout transitions.
type Anim struct {
	Spring     SpringSpec
	Transition *TransitionSpec
	Key        uint64   // optional explicit identity; defaults to node's NodeKey
	Props      AnimProp // properties to animate; zero defaults to AnimVisual
}

// Animate enables implicit L1 property animation on h for the properties selected
// by a.Props (defaulting to AnimVisual when zero). Include AnimPos and/or AnimSize
// in a.Props for 2D FLIP layout transitions.
func (h Node) Animate(a Anim) Node {
	if !h.ok() {
		return h
	}
	v := h.c.v
	if v.isExtTarget(h.id) {
		v.recordExtOp(h.id, extOp{kind: extOpCustom, fn: func(n Node) { n.Animate(a) }})
	}
	key := a.Key
	if key == 0 {
		key = uint64(v.hdr(h.id).Key)
	}
	if key == 0 {
		return h
	}
	flags := rt.AnimFlags(a.Props) & rt.AnimFlagsAll
	if flags == 0 {
		flags = rt.AnimFlagsVisual
	}
	spec := animNodeSpec{
		key:    key,
		flags:  flags,
		spring: a.Spring,
	}
	if a.Transition != nil {
		spec.useTransition = true
		spec.transition = rt.AnimTransitionFromMotion(*a.Transition)
		if a.Transition.Instant {
			spec.flags |= rt.AnimFlagInstant
		}
	} else if a.Spring.Instant {
		spec.flags |= rt.AnimFlagInstant
	}
	prev, had := v.anims[h.id]
	setNodeSparse(v, h.id, sparseAnim, &v.anims, spec)
	v.vis(h.id).HasAnim = true
	if !v.inScopeBuild || v.hdr(h.id).Flags&nodeFlagReusedBuild == 0 || !had || prev != spec {
		v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
	}
	return h
}

type lastInteractiveEntry struct {
	gen  uint32
	spec Interactive
}

func visualEqual(a, b Visual) bool {
	return a.mask == b.mask &&
		a.bg == b.bg &&
		a.fg == b.fg &&
		a.opacity == b.opacity &&
		a.scaleX == b.scaleX &&
		a.scaleY == b.scaleY &&
		a.tx == b.tx &&
		a.ty == b.ty &&
		a.border.Width == b.border.Width &&
		a.border.Color == b.border.Color &&
		a.border.Style == b.border.Style &&
		a.border.Position == b.border.Position &&
		a.border.Sides == b.border.Sides &&
		a.border.DashPeriod == b.border.DashPeriod &&
		a.border.DashLen == b.border.DashLen &&
		a.border.DashPhase == b.border.DashPhase &&
		a.outSpring == b.outSpring &&
		a.hasOutSpring == b.hasOutSpring
}

func interactiveEqual(a, b Interactive) bool {
	return a.Spring == b.Spring &&
		a.Source == b.Source &&
		visualEqual(a.Hover, b.Hover) &&
		visualEqual(a.Press, b.Press) &&
		visualEqual(a.Focus, b.Focus)
}

// Interactive configures zero-idle-cost L1 transient interactive leasing
// (Hover, Press, and FocusVisible states) on h.
func (h Node) Interactive(spec Interactive) Node {
	if !h.ok() {
		return h
	}
	v := h.c.v
	if v.isExtTarget(h.id) {
		v.recordExtOp(h.id, extOp{kind: extOpInteractive, fn: spec})
	}
	in := v.ensureInteract(h.id)
	in.interactive, in.hasInteractive = spec, true
	hdr := v.hdr(h.id)
	hdr.HitFlags |= uint16(hit.FlagHoverable)
	if spec.Press.mask != 0 {
		hdr.HitFlags |= uint16(hit.FlagPressable)
	}
	prev, had := v.lastInteractive[h.id]
	changed := !had || prev.gen != hdr.Gen || !interactiveEqual(prev.spec, spec)
	if changed {
		if v.lastInteractive == nil {
			v.lastInteractive = make(map[NodeID]lastInteractiveEntry, 8)
		}
		v.lastInteractive[h.id] = lastInteractiveEntry{gen: hdr.Gen, spec: spec}
	}
	if !v.isExtDirtyDeferred(h.id) && (!v.inScopeBuild || hdr.Flags&nodeFlagReusedBuild == 0 || changed) {
		v.markNodeDirty(h.id, nodeDirtySubtreeEmit)
	}
	return h
}
