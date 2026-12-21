package ui

import "ekesti.dev/etch/internal/rt"

// PresenceSpec configures enter and exit springs (or tween transitions when
// EnterTransition/ExitTransition are non-nil) and optional declarative From styles
// for ui.Presence.
type PresenceSpec struct {
	Enter            SpringSpec
	Exit             SpringSpec
	EnterTransition  *TransitionSpec
	ExitTransition   *TransitionSpec
	From             Visual // declarative enter-from / exit-to (Opacity, Scale, Translate)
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
		m.v.clearSettleScope(m.ch)
		m.v.unregisterDrivenChan(m.ch)
		if m.v.surf != nil {
			m.v.surf.ReleaseChannel(m.ch)
		}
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
	was := hdr.Flags&nodeFlagExiting != 0
	if was == exiting {
		return
	}
	if exiting {
		hdr.Flags |= nodeFlagExiting
	} else {
		hdr.Flags &^= nodeFlagExiting
	}
	v.markNodeDirty(id, nodeDirtySubtreeEmit)
	v.hitOrderDirty = true
	v.orderEmitDirty = true
	v.nonLeafEmitDirty = true
	v.hoverChainDirty = true
	v.markFocusNode(id)
	v.markEmitDirty()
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
	dirty := visible || mem.mounted || mem.settled || (spec.KeepMounted && !mem.keepMountedRendered)
	return scopeWithNodeKey(c, 0, dirty, func(c *Ctx) {
		v := c.v
		scopeNode := c.curParent
		renderClosedKeepMounted := func() {
			v.setNodeExiting(scopeNode, false)
			mem.hasRendered = true
			mem.keepMountedRendered = true
			closedProg := ConstChannel(0)
			fn(c, PresenceState{Progress: closedProg, Closed: true})
			if spec.From.mask&(styleOpacity|styleScale|styleTranslateX|styleTranslateY) != 0 {
				applyPresenceFrom(c, scopeNode, spec.From, closedProg)
			}
		}
		if !visible && !mem.mounted {
			v.setNodeExiting(scopeNode, false)
			mem.hasRendered = true
			if spec.KeepMounted {
				renderClosedKeepMounted()
			}
			return
		}
		initVal := float32(0)
		snapInitialEnter := !mem.hasRendered && visible && spec.SkipInitialEnter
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
		releaseCh := func() {
			if mem.ch.Valid() {
				v.clearSettleScope(mem.ch)
				v.unregisterDrivenChan(mem.ch)
				v.surf.ReleaseChannel(mem.ch)
				mem.ch = 0
				mem.curVal = 0
			}
		}

		if visible {
			mem.keepMountedRendered = false
			if !mem.mounted {
				mem.mounted = true
				mem.exiting = false
				mem.settled = false
				mem.gen++
				if !ensureCh() {
					v.setNodeExiting(scopeNode, false)
					fn(c, PresenceState{Progress: ConstChannel(1)})
					return
				}
				if enterInstant || snapInitialEnter {
					v.surf.SetChannel(mem.ch, 1)
					mem.curVal = 1
				} else {
					v.surf.SetChannel(mem.ch, 0)
					v.surf.AnimateChannel(mem.ch, 1, enterAnim)
					mem.curVal = 0
				}
			} else if mem.exiting {
				mem.exiting = false
				mem.settled = false
				mem.gen++
				v.clearSettleScope(mem.ch)
				if !ensureCh() {
					v.setNodeExiting(scopeNode, false)
					fn(c, PresenceState{Progress: ConstChannel(1)})
					return
				}
				if enterInstant || snapInitialEnter {
					v.surf.SetChannel(mem.ch, 1)
					mem.curVal = 1
				} else {
					v.surf.AnimateChannel(mem.ch, 1, enterAnim)
				}
			} else {
				_ = ensureCh()
			}
		} else if mem.mounted {
			if !mem.exiting {
				if exitInstant {
					mem.mounted = false
					mem.exiting = false
					mem.settled = false
					mem.gen++
					releaseCh()
					v.setNodeExiting(scopeNode, false)
					if spec.KeepMounted {
						renderClosedKeepMounted()
					}
					return
				}
				mem.keepMountedRendered = false
				mem.exiting = true
				mem.settled = false
				mem.gen++
				_ = ensureCh()
				v.surf.AnimateChannel(mem.ch, 0, exitAnim)
				v.setSettleScope(mem.ch, c.curScope, mem, mem.gen)
			} else if mem.settled {
				mem.mounted = false
				mem.exiting = false
				mem.settled = false
				mem.gen++
				releaseCh()
				v.setNodeExiting(scopeNode, false)
				if spec.KeepMounted {
					renderClosedKeepMounted()
				}
				return
			} else {
				_ = ensureCh()
			}
		}

		if !mem.mounted || !mem.ch.Valid() {
			v.setNodeExiting(scopeNode, false)
			if spec.KeepMounted {
				renderClosedKeepMounted()
			}
			return
		}
		v.setNodeExiting(scopeNode, mem.exiting)
		prog := Channel{
			val:    mem.curVal,
			handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, ch: mem.ch, val: mem.curVal}),
			ch:     mem.ch,
		}
		entering := visible && !enterInstant && mem.curVal < 1
		fn(c, PresenceState{Progress: prog, Entering: entering, Exiting: mem.exiting})
		if spec.From.mask&(styleOpacity|styleScale|styleTranslateX|styleTranslateY) != 0 {
			applyPresenceFrom(c, c.curParent, spec.From, prog)
		}
	})
}

func applyPresenceFrom(c *Ctx, parentID NodeID, from Visual, prog Channel) {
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
		h := Node{c: c, id: ch, gen: hdr.Gen}
		vis := v.vis(ch)
		var tr *transformNodeState
		if vis.HasTransform {
			tr = v.transforms[ch]
		}
		b := h.Bind()
		if from.mask&styleOpacity != 0 {
			fromOp := clamp01(from.opacity)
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
		if from.mask&styleScale != 0 {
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
		}
		if from.mask&styleTranslateX != 0 {
			targetTX := float32(0)
			if tr != nil {
				targetTX = tr.tx
			}
			b = b.TranslateX(Lerp(c, from.tx, targetTX, prog))
		}
		if from.mask&styleTranslateY != 0 {
			targetTY := float32(0)
			if tr != nil {
				targetTY = tr.ty
			}
			b = b.TranslateY(Lerp(c, from.ty, targetTY, prog))
		}
	}
}
