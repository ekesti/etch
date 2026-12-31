package ui

import "ekesti.dev/etch/internal/rt"

// PresenceVisual is a compact, pointer-free value bundle of L1 enter-from / exit-to
// visual properties driven by ui.Presence (Opacity, Scale, ScaleX, ScaleY,
// Translate, TranslateX, TranslateY, Rotate). Build fluently from ui.PresenceVisual{}.
type PresenceVisual struct {
	mask           uint16
	opacity        float32
	scaleX, scaleY float32
	tx, ty         float32
	rot            float32
}

const (
	presenceOpacity uint16 = 1 << iota
	presenceScaleX
	presenceScaleY
	presenceTranslateX
	presenceTranslateY
	presenceRotate
)

func (p PresenceVisual) Opacity(a float32) PresenceVisual {
	p.mask |= presenceOpacity
	p.opacity = a
	return p
}
func (p PresenceVisual) Scale(s float32) PresenceVisual {
	p.mask |= presenceScaleX | presenceScaleY
	p.scaleX, p.scaleY = s, s
	return p
}
func (p PresenceVisual) ScaleX(sx float32) PresenceVisual {
	p.mask |= presenceScaleX
	p.scaleX = sx
	return p
}
func (p PresenceVisual) ScaleY(sy float32) PresenceVisual {
	p.mask |= presenceScaleY
	p.scaleY = sy
	return p
}
func (p PresenceVisual) Translate(dx, dy float32) PresenceVisual {
	p.mask |= presenceTranslateX | presenceTranslateY
	p.tx, p.ty = dx, dy
	return p
}
func (p PresenceVisual) TranslateX(dx float32) PresenceVisual {
	p.mask |= presenceTranslateX
	p.tx = dx
	return p
}
func (p PresenceVisual) TranslateY(dy float32) PresenceVisual {
	p.mask |= presenceTranslateY
	p.ty = dy
	return p
}
func (p PresenceVisual) Rotate(rad float32) PresenceVisual {
	p.mask |= presenceRotate
	p.rot = rad
	return p
}

// PresenceSpec configures enter and exit springs (or tween transitions when
// EnterTransition/ExitTransition are non-nil) and optional declarative From styles
// for ui.Presence.
type PresenceSpec struct {
	Enter            SpringSpec
	Exit             SpringSpec
	EnterTransition  *TransitionSpec
	ExitTransition   *TransitionSpec
	From             PresenceVisual // declarative enter-from / exit-to (Opacity, Scale, Translate, Rotate)
	KeepMounted      bool
	SkipInitialEnter bool
}

// PresenceTransition adapts a TransitionSpec into a PresenceSpec so kit
// overlays and disclosures share ui.Presence without duplicating transition logic.
func PresenceTransition(spec TransitionSpec) PresenceSpec {
	if spec.Instant || (spec.Duration <= 0 && spec.Delay <= 0) {
		inst := SpringSpec{Instant: true}
		return PresenceSpec{Enter: inst, Exit: inst}
	}
	cp := spec
	return PresenceSpec{EnterTransition: &cp, ExitTransition: &cp}
}

// PresenceState is passed to ui.Presence's body builder with an L1 Progress
// channel [0..1], and whether the subtree is currently Entering, Exiting, or Closed
// (KeepMounted only).
type PresenceState struct {
	Progress Channel
	Entering bool
	Exiting  bool
	Closed   bool
}

type presenceBaseState struct {
	presenceScope scopeID
	presenceGen   uint32
	hasOpacity    bool
	opacity       float32
	hasTr         bool
	tx, ty        float32
	sx, sy        float32
	rot           float32
	hasScale      bool
	hasRot        bool
	chOpacity     Channel
	chX, chY      Channel
	chSX, chSY    Channel
	chRot         Channel
}

type presenceMem struct {
	v                   *Root
	ch                  rt.ChannelID
	gen                 uint64
	curVal              float32
	hasRendered         bool
	mounted             bool
	exiting             bool
	settled             bool
	keepMountedRendered bool
	hadFrom             bool
}

func (m *presenceMem) bindView(v *Root) {
	if m != nil && m.v == nil {
		m.v = v
	}
}

func (m *presenceMem) Dispose() {
	if m == nil || m.v == nil {
		return
	}
	if m.ch.Valid() {
		m.v.releaseChannelFull(m.ch)
		m.ch = 0
	}
	m.mounted, m.exiting, m.settled = false, false, false
}

type settleScopeEntry struct {
	scope scopeID
	mem   *presenceMem
	gen   uint64
}

func defaultPresenceSpring() SpringSpec {
	return SpringSpec{Stiffness: 380, Damping: 32, Mass: 1}
}

func (v *Root) setSettleScope(ch rt.ChannelID, sc scopeID, mem *presenceMem, gen uint64) {
	if v == nil || v.surf == nil || !ch.Valid() || sc == 0 {
		return
	}
	if v.settleScopes == nil {
		v.settleScopes = make(map[rt.ChannelID]settleScopeEntry)
	}
	v.settleScopes[ch] = settleScopeEntry{scope: sc, mem: mem, gen: gen}
	v.surf.SetChannelNotifySettle(ch, true)
}

func (v *Root) clearSettleScope(ch rt.ChannelID) {
	if v == nil || !ch.Valid() {
		return
	}
	if v.settleScopes != nil {
		delete(v.settleScopes, ch)
	}
	if v.surf != nil {
		if _, hasCB := v.settleCallbacks[ch]; !hasCB {
			v.surf.SetChannelNotifySettle(ch, false)
		}
	}
}

func (v *Root) setNodeExiting(id NodeID, exiting bool) {
	if v == nil || id == 0 {
		return
	}
	hdr := v.hdr(id)
	if (hdr.Flags&nodeFlagExiting != 0) == exiting {
		return
	}
	if exiting {
		hdr.Flags |= nodeFlagExiting
	} else {
		hdr.Flags &^= nodeFlagExiting
	}
	if len(v.portals) > 0 {
		v.portalStackDirty = true
	}
	v.orderEmitDirty = true
	v.markSemanticEmitDirty(id)
	v.markFocusNode(id)
}

func (v *Root) onChannelSettled(ch rt.ChannelID) {
	if v == nil || !ch.Valid() {
		return
	}
	if v.settleScopes != nil {
		if entry, ok := v.settleScopes[ch]; ok {
			delete(v.settleScopes, ch)
			if entry.mem == nil || entry.mem.gen == entry.gen {
				if entry.mem != nil {
					entry.mem.settled = true
				}
				v.markScopeDirtyFlag(entry.scope)
				v.markBuildDirty()
			}
		}
	}
	v.triggerSettleCallback(ch)
}

// Presence mounts fn while visible is true and keeps it mounted across its exit
// animation, unmounting on L1 settle without intermediate L2 rebuilds or idle channel allocations.
func Presence(c *Ctx, visible bool, spec PresenceSpec, fn func(*Ctx, PresenceState)) Node {
	if fn == nil {
		return Node{}
	}
	if c == nil || c.v == nil || c.v.surf == nil {
		if visible {
			fn(c, PresenceState{Progress: ConstChannel(1)})
		} else if spec.KeepMounted {
			fn(c, PresenceState{Progress: ConstChannel(0), Closed: true})
		}
		return Node{}
	}
	enterSpec := spec.Enter
	enterInstant := enterSpec.Instant
	enterKind := rt.ChanSpring
	enterAnim := rt.AnimSpec{Kind: rt.ChanSpring, Spring: enterSpec}
	if spec.EnterTransition != nil {
		tr := *spec.EnterTransition
		enterInstant = tr.Instant || (tr.Duration <= 0 && tr.Delay <= 0)
		enterKind = rt.ChanTransition
		enterAnim = rt.AnimSpec{Kind: rt.ChanTransition, Transition: tr}
	} else if !enterSpec.Instant && enterSpec.Stiffness <= 0 {
		enterSpec = defaultPresenceSpring()
		enterAnim.Spring = enterSpec
	}

	exitSpec := spec.Exit
	exitInstant := exitSpec.Instant
	exitAnim := rt.AnimSpec{Kind: rt.ChanSpring, Spring: exitSpec}
	if spec.ExitTransition != nil {
		tr := *spec.ExitTransition
		exitInstant = tr.Instant || (tr.Duration <= 0 && tr.Delay <= 0)
		exitAnim = rt.AnimSpec{Kind: rt.ChanTransition, Transition: tr}
	} else if !exitSpec.Instant && exitSpec.Stiffness <= 0 {
		exitSpec = defaultPresenceSpring()
		exitAnim.Spring = exitSpec
	}

	mem := Use[presenceMem](c)
	dirty := visible || mem.mounted || mem.settled || (spec.KeepMounted != mem.keepMountedRendered)
	return scopeWithNodeKey(c, 0, dirty, func(c *Ctx) {
		v := c.v
		scopeNode := c.curParent
		hasFrom := spec.From.mask != 0

		snapInitialEnter := !mem.hasRendered && visible && spec.SkipInitialEnter
		initVal := float32(0)
		if visible && (enterInstant || snapInitialEnter) {
			initVal = 1
		}
		mem.hasRendered = true

		ensureCh := func() bool {
			if !mem.ch.Valid() {
				mem.ch = v.surf.CreateChannel(enterKind, initVal)
				mem.curVal = initVal
			} else if val, ok := v.surf.ChannelBank().Value(mem.ch); ok {
				mem.curVal = val
			}
			return mem.ch.Valid()
		}
		unmount := func() {
			mem.mounted = false
			mem.exiting = false
			mem.settled = false
			mem.gen++
			if mem.ch.Valid() {
				v.releaseChannelFull(mem.ch)
				mem.ch = 0
				mem.curVal = 0
			}
		}

		// 1. State transition.
		if visible {
			mem.keepMountedRendered = false
			if !mem.mounted {
				mem.mounted = true
				mem.exiting = false
				mem.settled = false
				mem.gen++
				if ensureCh() {
					if enterInstant || snapInitialEnter {
						v.surf.SetChannel(mem.ch, 1)
						mem.curVal = 1
					} else {
						v.surf.SetChannel(mem.ch, 0)
						v.surf.AnimateChannel(mem.ch, 1, enterAnim)
						mem.curVal = 0
					}
				}
			} else if mem.exiting {
				mem.exiting = false
				mem.settled = false
				mem.gen++
				v.clearSettleScope(mem.ch)
				if ensureCh() {
					if enterInstant || snapInitialEnter {
						v.surf.SetChannel(mem.ch, 1)
						mem.curVal = 1
					} else {
						v.surf.AnimateChannel(mem.ch, 1, enterAnim)
					}
				}
			} else {
				_ = ensureCh()
			}
		} else if mem.mounted {
			if !mem.exiting {
				if exitInstant {
					unmount()
				} else {
					mem.keepMountedRendered = false
					mem.exiting = true
					mem.settled = false
					mem.gen++
					if ensureCh() {
						v.surf.AnimateChannel(mem.ch, 0, exitAnim)
						v.setSettleScope(mem.ch, c.curScope, mem, mem.gen)
					} else {
						unmount()
					}
				}
			} else if mem.settled || !ensureCh() {
				unmount()
			}
		}

		// 2. Sync exiting flag once on Presence's own scope node.
		v.setNodeExiting(scopeNode, mem.exiting)
		v.scopes[c.curScope].hasPresenceFrom = hasFrom

		// 3. Render current state.
		if !mem.mounted {
			if spec.KeepMounted {
				mem.keepMountedRendered = true
				closedProg := ConstChannel(0)
				fn(c, PresenceState{Progress: closedProg, Closed: true})
				if hasFrom {
					applyPresenceFrom(c, scopeNode, spec.From, closedProg)
				} else if mem.hadFrom {
					restorePresenceFrom(v, scopeNode, c.curScope)
				}
				mem.hadFrom = hasFrom
			} else {
				mem.keepMountedRendered = false
				mem.hadFrom = false
			}
			return
		}
		if !mem.ch.Valid() {
			fn(c, PresenceState{Progress: ConstChannel(1)})
			if mem.hadFrom {
				restorePresenceFrom(v, scopeNode, c.curScope)
				mem.hadFrom = false
			}
			return
		}
		presTarget := float32(1)
		activeAnim := enterAnim
		oneSidedUp, oneSidedDown := true, false
		if mem.exiting {
			presTarget = 0
			activeAnim = exitAnim
			oneSidedUp, oneSidedDown = false, true
		}
		lo, hi, bounded := animChannelBounds(activeAnim, 0, 1, oneSidedUp, oneSidedDown)
		prog := Channel{
			val:    mem.curVal,
			handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, bounded: bounded, hasTarget: true, ch: mem.ch, val: mem.curVal, target: presTarget, lo: lo, hi: hi}),
			ch:     mem.ch,
		}
		entering := visible && !enterInstant && mem.curVal < 1
		fn(c, PresenceState{Progress: prog, Entering: entering, Exiting: mem.exiting})
		if hasFrom {
			applyPresenceFrom(c, scopeNode, spec.From, prog)
		} else if mem.hadFrom {
			restorePresenceFrom(v, scopeNode, c.curScope)
		}
		mem.hadFrom = hasFrom
	})
}

func channelBound(ch Channel) bool { return ch.ch != 0 || ch.handle != 0 }

func snapshotPresenceBase(v *Root, id NodeID, sc scopeID) presenceBaseState {
	vis := v.vis(id)
	base := presenceBaseState{
		presenceScope: sc,
		presenceGen:   v.scopes[sc].gen,
		hasOpacity:    vis.HasOpacity,
		opacity:       vis.Opacity,
		sx:            1,
		sy:            1,
	}
	if vis.HasTransform {
		if tr := v.transforms[id]; tr != nil {
			base.hasTr = true
			base.tx, base.ty = tr.tx, tr.ty
			base.sx, base.sy = tr.sx, tr.sy
			base.rot = tr.rot
			base.hasScale, base.hasRot = tr.hasScale, tr.hasRot
			base.chOpacity = tr.chOpacity
			base.chX, base.chY = tr.chX, tr.chY
			base.chSX, base.chSY = tr.chSX, tr.chSY
			base.chRot = tr.chRot
		}
	}
	return base
}

func restorePresenceBase(v *Root, id NodeID, base presenceBaseState) {
	vis := v.vis(id)
	vis.HasOpacity = base.hasOpacity
	vis.Opacity = base.opacity
	if tr := v.transforms[id]; tr != nil {
		if base.hasTr {
			tr.tx, tr.ty = base.tx, base.ty
			tr.sx, tr.sy = base.sx, base.sy
			tr.rot = base.rot
			tr.hasScale, tr.hasRot = base.hasScale, base.hasRot
			tr.chOpacity = base.chOpacity
			tr.chX, tr.chY = base.chX, base.chY
			tr.chSX, tr.chSY = base.chSX, base.chSY
			tr.chRot = base.chRot
		} else {
			tr.tx, tr.ty = 0, 0
			tr.sx, tr.sy = 1, 1
			tr.rot = 0
			tr.hasScale, tr.hasRot = false, false
			tr.chOpacity = Channel{}
			tr.chX, tr.chY = Channel{}, Channel{}
			tr.chSX, tr.chSY = Channel{}, Channel{}
			tr.chRot = Channel{}
		}
	}
}

func restorePresenceFrom(v *Root, parentID NodeID, sc scopeID) {
	if v == nil || parentID == 0 || len(v.presenceBases) == 0 {
		return
	}
	for ch := v.hdr(parentID).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		hdr := v.hdr(ch)
		if hdr.Kind == nodeScope {
			restorePresenceFrom(v, ch, sc)
			continue
		}
		if base, ok := v.presenceBases[ch]; ok && base.presenceScope == sc {
			restorePresenceBase(v, ch, base)
			delete(v.presenceBases, ch)
			v.markNodeDirty(ch, nodeDirtySubtreeEmit)
		}
	}
}

func applyPresenceFrom(c *Ctx, parentID NodeID, from PresenceVisual, prog Channel) {
	if c == nil || c.v == nil || parentID == 0 {
		return
	}
	v := c.v
	for ch := v.hdr(parentID).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		hdr := v.hdr(ch)
		if hdr.Kind == nodeScope {
			applyPresenceFrom(c, ch, from, prog)
			continue
		}
		base, hasBase := v.presenceBases[ch]
		if hasBase && base.presenceScope == c.curScope {
			restorePresenceBase(v, ch, base)
		} else {
			base = snapshotPresenceBase(v, ch, c.curScope)
			if v.presenceBases == nil {
				v.presenceBases = make(map[NodeID]presenceBaseState, 4)
			}
			v.presenceBases[ch] = base
			hdr.Flags |= nodeFlagHasAux
		}
		h := Node{c: c, id: ch, gen: hdr.Gen}
		vis := v.vis(ch)
		var tr *transformNodeState
		if vis.HasTransform {
			tr = v.transforms[ch]
		}
		v.withExtSuppress(func() {
			b := h.Bind()
			if from.mask&presenceOpacity != 0 {
				fromOp := clamp01(from.opacity)
				if tr != nil && channelBound(tr.chOpacity) {
					presFactor := prog
					if fromOp != 0 {
						presFactor = Lerp(c, fromOp, 1, prog)
					}
					b = b.Opacity(mulChannels(c, tr.chOpacity, presFactor))
				} else {
					targetOp := float32(1)
					if vis.HasOpacity {
						targetOp = vis.Opacity
					}
					if fromOp == 0 && targetOp == 1 {
						b = b.Opacity(prog)
					} else {
						b = b.Opacity(Lerp(c, fromOp, targetOp, prog))
					}
				}
			}
			wantSX := from.mask&presenceScaleX != 0
			wantSY := from.mask&presenceScaleY != 0
			hasChildSX := tr != nil && channelBound(tr.chSX)
			hasChildSY := tr != nil && channelBound(tr.chSY)
			if wantSX && wantSY && !hasChildSX && !hasChildSY {
				targetSX, targetSY := float32(1), float32(1)
				if tr != nil && tr.hasScale {
					targetSX, targetSY = tr.sx, tr.sy
				}
				if from.scaleX == from.scaleY && targetSX == targetSY {
					b = b.Scale(Lerp(c, from.scaleX, targetSX, prog))
				} else {
					b = b.ScaleX(Lerp(c, from.scaleX, targetSX, prog)).
						ScaleY(Lerp(c, from.scaleY, targetSY, prog))
				}
			} else {
				if wantSX {
					if hasChildSX {
						b = b.ScaleX(mulChannels(c, tr.chSX, Lerp(c, from.scaleX, 1, prog)))
					} else {
						targetSX := float32(1)
						if tr != nil && tr.hasScale {
							targetSX = tr.sx
						}
						b = b.ScaleX(Lerp(c, from.scaleX, targetSX, prog))
					}
				}
				if wantSY {
					if hasChildSY {
						b = b.ScaleY(mulChannels(c, tr.chSY, Lerp(c, from.scaleY, 1, prog)))
					} else {
						targetSY := float32(1)
						if tr != nil && tr.hasScale {
							targetSY = tr.sy
						}
						b = b.ScaleY(Lerp(c, from.scaleY, targetSY, prog))
					}
				}
			}
			if from.mask&presenceTranslateX != 0 {
				if tr != nil && channelBound(tr.chX) {
					b = b.TranslateX(addChannels(c, tr.chX, Lerp(c, from.tx, 0, prog)))
				} else {
					targetTX := float32(0)
					if tr != nil {
						targetTX = tr.tx
					}
					b = b.TranslateX(Lerp(c, from.tx, targetTX, prog))
				}
			}
			if from.mask&presenceTranslateY != 0 {
				if tr != nil && channelBound(tr.chY) {
					b = b.TranslateY(addChannels(c, tr.chY, Lerp(c, from.ty, 0, prog)))
				} else {
					targetTY := float32(0)
					if tr != nil {
						targetTY = tr.ty
					}
					b = b.TranslateY(Lerp(c, from.ty, targetTY, prog))
				}
			}
			if from.mask&presenceRotate != 0 {
				if tr != nil && channelBound(tr.chRot) {
					b = b.Rotate(addChannels(c, tr.chRot, Lerp(c, from.rot, 0, prog)))
				} else {
					targetRot := float32(0)
					if tr != nil && tr.hasRot {
						targetRot = tr.rot
					}
					b = b.Rotate(Lerp(c, from.rot, targetRot, prog))
				}
			}
		})
	}
}
