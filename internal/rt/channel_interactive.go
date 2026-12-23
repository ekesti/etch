// Unified zero-idle-cost transient interactive leasing engine for ChannelBank.
//
// Supports Hover + Press + FocusVisible independently and simultaneously across
// Bg/Fg (TargetParamColor), Border (TargetBorderColor), Opacity (TargetLayerOpacity),
// and Scale / TranslateX / TranslateY (TargetTransform2D), with deterministic
// compositing priority, minimal DirtyGrid damage, and zero idle leases when inactive.
package rt

import (
	"slices"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/motion"
)

type interactiveLease struct {
	nodeID      uint64
	nodeGen     uint32
	bindIdx     int
	subIdx      uint16
	eventMask   EventMask
	targetKind  TargetKind
	spring      motion.SpringState
	target      float32
	lastColor   [4]float32
	hasApplied  bool
	everApplied bool
}

type storedInteractiveState struct {
	hoveredChain [8]uint64
	hoveredLen   int
	hoveredGen   uint32
	pressedNode  uint64
	pressedGen   uint32
	focusedNode  uint64
	focusedGen   uint32
	focusVisible bool
}

func (st *storedInteractiveState) setFrom(in InteractiveState) {
	n := min(len(in.HoveredChain), len(st.hoveredChain))
	copy(st.hoveredChain[:n], in.HoveredChain[:n])
	st.hoveredLen = n
	st.hoveredGen = in.HoveredGen
	st.pressedNode = in.PressedNode
	st.pressedGen = in.PressedGen
	st.focusedNode = in.FocusedNode
	st.focusedGen = in.FocusedGen
	st.focusVisible = in.FocusVisible
}

func (st *storedInteractiveState) view() InteractiveState {
	return InteractiveState{
		HoveredChain: st.hoveredChain[:st.hoveredLen],
		HoveredGen:   st.hoveredGen,
		PressedNode:  st.pressedNode,
		PressedGen:   st.pressedGen,
		FocusedNode:  st.focusedNode,
		FocusedGen:   st.focusedGen,
		FocusVisible: st.focusVisible,
	}
}

type interactiveTargetKey struct {
	kind    TargetKind
	slot    uint32
	isParam bool
}

func interactiveBindPriority(kind TargetKind, mask EventMask) uint8 {
	if kind == TargetBorderColor {
		// Focus rings remain visible above hover/press border tweaks.
		if mask&EventFocusVisible != 0 {
			return 3
		}
		if mask&EventPress != 0 {
			return 2
		}
		return 1
	}
	// For fills, text fg, opacity, and scale/translate: Focus < Hover < Press.
	if mask&EventPress != 0 {
		return 3
	}
	if mask&EventHover != 0 {
		return 2
	}
	return 1
}

func interactiveXFStableKey(slot uint32) uint64 {
	return uint64(slot) | (uint64(0xB4) << 56)
}

func (b *ChannelBank) reconcileInteractiveLeasesLocked(meta *SceneMeta) {
	kept := b.interactiveLeases[:0]
	for _, il := range b.interactiveLeases {
		head, ok := b.interactiveBindByNode[il.nodeID]
		if !ok {
			continue
		}
		matchedIdx := -1
		var sub uint16
		for bi := head; bi >= 0 && bi < len(meta.ChannelBinds); bi = b.interactiveBindNext[bi] {
			cb := &meta.ChannelBinds[bi]
			if cb.NodeGen == il.nodeGen && cb.EventMask == il.eventMask {
				if sub == il.subIdx && cb.TargetKind == il.targetKind {
					matchedIdx = bi
					break
				}
				sub++
			}
		}
		if matchedIdx >= 0 {
			il.bindIdx = matchedIdx
			kept = append(kept, il)
		}
	}
	b.interactiveLeases = kept
	b.syncInteractiveLeaseCountsLocked()

	if len(b.hoverChanBindByNode) == 0 {
		b.activeHoverChans = b.activeHoverChans[:0]
	} else if len(b.activeHoverChans) > 0 {
		keptActive := b.activeHoverChans[:0]
		for _, nid := range b.activeHoverChans {
			if _, alive := b.hoverChanBindByNode[nid]; alive {
				keptActive = append(keptActive, nid)
			}
		}
		b.activeHoverChans = keptActive
	}
}

func (b *ChannelBank) syncInteractiveLeaseCountsLocked() {
	b.ActiveInteractiveLeases = len(b.interactiveLeases)
}

// SetInteractiveStateMeta updates unified Hover + Press + FocusVisible transient leases
// against live SceneMeta binds. Returns true if any lease or hover channel woke up.
func (b *ChannelBank) SetInteractiveStateMeta(meta *SceneMeta, state InteractiveState) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastInteractive.setFrom(state)
	return b.setInteractiveStateLocked(meta, state)
}

func interactiveSpringSpec(cb *ChannelBind, entering bool) motion.SpringSpec {
	if !entering && cb.HasOutSpring {
		if cb.OutSpringInstant || cb.OutSpringStiffness <= 0 {
			return motion.SpringSpec{Instant: true}
		}
		return motion.SpringSpec{
			Stiffness: float64(cb.OutSpringStiffness), Damping: float64(cb.OutSpringDamping),
			Mass: float64(cb.OutSpringMass), SettleEps: float64(cb.OutSpringSettleEps), VelocityEps: float64(cb.OutSpringVelEps),
		}
	}
	if cb.SpringStiffness <= 0 {
		return motion.SpringSpec{Instant: true}
	}
	return motion.SpringSpec{
		Stiffness: float64(cb.SpringStiffness), Damping: float64(cb.SpringDamping),
		Mass: float64(cb.SpringMass), SettleEps: float64(cb.SpringSettleEps), VelocityEps: float64(cb.SpringVelocityEps),
	}
}

func stateMatchesMask(nodeID uint64, mask EventMask, state InteractiveState) bool {
	if nodeID == 0 || mask == EventDirect {
		return false
	}
	if mask&EventHover != 0 {
		for _, nid := range state.HoveredChain {
			if nid != 0 && nid == nodeID {
				return true
			}
		}
	}
	if mask&EventPress != 0 && state.PressedNode == nodeID {
		return true
	}
	if mask&EventFocusVisible != 0 && state.FocusVisible && state.FocusedNode == nodeID {
		return true
	}
	return false
}

func (b *ChannelBank) setInteractiveStateLocked(meta *SceneMeta, state InteractiveState) bool {
	if meta == nil {
		return false
	}
	woke := false

	// 1. Retarget existing interactive leases according to current (hover, press, focusVisible).
	for i := range b.interactiveLeases {
		il := &b.interactiveLeases[i]
		target := float32(0)
		if stateMatchesMask(il.nodeID, il.eventMask, state) {
			target = 1
		}
		if il.target != target {
			il.target = target
			sp := il.spring.Spec()
			if il.bindIdx >= 0 && il.bindIdx < len(meta.ChannelBinds) {
				sp = interactiveSpringSpec(&meta.ChannelBinds[il.bindIdx], target > 0)
			}
			il.spring.SetTarget(float64(target), sp)
			woke = true
		}
	}

	// 2. Spawn missing leases for any active node & matching EventMask bind.
	spawnForNode := func(nid uint64, genCheck uint32, activeBit EventMask) {
		if nid == 0 {
			return
		}
		head, ok := b.interactiveBindByNode[nid]
		if !ok || head < 0 || head >= len(meta.ChannelBinds) {
			return
		}
		for bi := head; bi >= 0 && bi < len(meta.ChannelBinds); bi = b.interactiveBindNext[bi] {
			cb := meta.ChannelBinds[bi]
			if cb.EventMask&activeBit == 0 {
				continue
			}
			if genCheck != 0 && cb.NodeGen != genCheck {
				b.DroppedStaleBinds++
				continue
			}
			if slices.ContainsFunc(b.interactiveLeases, func(il interactiveLease) bool { return il.bindIdx == bi }) {
				continue
			}
			var sub uint16
			for prevBI := head; prevBI >= 0 && prevBI < len(meta.ChannelBinds) && prevBI != bi; prevBI = b.interactiveBindNext[prevBI] {
				prevCB := &meta.ChannelBinds[prevBI]
				if prevCB.NodeGen == cb.NodeGen && prevCB.EventMask == cb.EventMask {
					sub++
				}
			}
			spec := interactiveSpringSpec(&cb, true)
			sp := motion.NewSpringState(0, spec)
			sp.SetTarget(1, spec)
			b.interactiveLeases = append(b.interactiveLeases, interactiveLease{
				nodeID: nid, nodeGen: cb.NodeGen, bindIdx: bi, subIdx: sub,
				eventMask: cb.EventMask, targetKind: cb.TargetKind,
				spring: sp, target: 1, lastColor: cb.FromColor,
			})
			woke = true
		}
	}

	for i, nid := range state.HoveredChain {
		var gen uint32
		if i == 0 {
			gen = state.HoveredGen
		}
		spawnForNode(nid, gen, EventHover)
	}
	if state.PressedNode != 0 {
		spawnForNode(state.PressedNode, state.PressedGen, EventPress)
	}
	if state.FocusVisible && state.FocusedNode != 0 {
		spawnForNode(state.FocusedNode, state.FocusedGen, EventFocusVisible)
	}
	b.syncInteractiveLeaseCountsLocked()

	// 3. Drive legacy TargetHoverChannel binds for hoveredChain.
	if len(b.hoverChanBindByNode) > 0 {
		keptActive := b.activeHoverChans[:0]
		for _, nid := range b.activeHoverChans {
			if slices.Contains(state.HoveredChain, nid) {
				keptActive = append(keptActive, nid)
				continue
			}
			if bindIdx, ok := b.hoverChanBindByNode[nid]; ok && bindIdx < len(meta.ChannelBinds) {
				b.driveHoverChannel(&meta.ChannelBinds[bindIdx], false)
				woke = true
			}
		}
		b.activeHoverChans = keptActive
		for _, nid := range state.HoveredChain {
			if nid == 0 {
				continue
			}
			if bindIdx, ok := b.hoverChanBindByNode[nid]; ok && bindIdx < len(meta.ChannelBinds) && !slices.Contains(b.activeHoverChans, nid) {
				b.activeHoverChans = append(b.activeHoverChans, nid)
				b.driveHoverChannel(&meta.ChannelBinds[bindIdx], true)
				woke = true
			}
		}
	}
	return woke
}

func (b *ChannelBank) driveHoverChannel(cb *ChannelBind, hovered bool) {
	target := float32(0)
	if hovered {
		target = 1
	}
	if spec := interactiveSpringSpec(cb, hovered); spec.Instant {
		b.setLocked(cb.Channel, target)
	} else {
		b.animateLocked(cb.Channel, target, AnimSpec{Kind: ChanSpring, Spring: spec}, false)
	}
}

func (b *ChannelBank) stepInteractiveLeasesLocked(dt time.Duration, reducedMotion bool) bool {
	if len(b.interactiveLeases) == 0 {
		return false
	}
	stillActive := false
	kept := b.interactiveLeases[:0]
	for i := range b.interactiveLeases {
		il := b.interactiveLeases[i]
		if il.spring.Active() {
			il.spring.Step(dt, reducedMotion)
		}
		if il.target == 0 && !il.spring.Active() && il.spring.Value() <= 1e-4 && !il.everApplied {
			continue
		}
		stillActive = stillActive || il.spring.Active()
		kept = append(kept, il)
	}
	b.interactiveLeases = kept
	b.syncInteractiveLeaseCountsLocked()
	return stillActive
}

func (b *ChannelBank) prepareXFInteractiveLocked(meta *SceneMeta, nXFs int) {
	if cap(b.xfHasInteractive) < nXFs {
		b.xfHasInteractive = make([]bool, nXFs)
	} else {
		b.xfHasInteractive = b.xfHasInteractive[:nXFs]
	}
	clear(b.xfHasInteractive)
	if len(b.interactiveLeases) == 0 || meta == nil {
		return
	}
	for i := range b.interactiveLeases {
		il := &b.interactiveLeases[i]
		if il.targetKind != TargetTransform2D || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
			continue
		}
		if slot := int(meta.ChannelBinds[il.bindIdx].TargetSlot); slot > 0 && slot < len(b.xfHasInteractive) {
			b.xfHasInteractive[slot] = true
		}
	}
}

func (b *ChannelBank) evalInteractiveTransformLocked(meta *SceneMeta, xfSlot uint32, evalNode TransformNode, markApplied bool) (node TransformNode, animating bool, bounds geom.RectF) {
	if evalNode.Is3D || meta == nil {
		return evalNode, false, geom.RectF{}
	}
	var tx, ty float32
	sx, sy := float32(1), float32(1)
	var ox, oy float32
	hasOrigin := false
	anyContrib := false

	for prio := uint8(1); prio <= 3; prio++ {
		for i := range b.interactiveLeases {
			il := &b.interactiveLeases[i]
			if il.targetKind != TargetTransform2D || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
				continue
			}
			cb := &meta.ChannelBinds[il.bindIdx]
			if cb.TargetSlot != xfSlot {
				continue
			}
			if interactiveBindPriority(TargetTransform2D, il.eventMask) != prio {
				continue
			}
			if il.nodeGen != cb.NodeGen {
				b.DroppedStaleBinds++
				continue
			}
			if il.eventMask == EventHover && cb.SuppressHover {
				if markApplied {
					il.hasApplied = false
				}
				continue
			}
			if markApplied {
				il.hasApplied = true
				il.everApplied = true
			}
			anyContrib = true
			if il.spring.Active() {
				animating = true
			}
			w := float32(min(max(il.spring.Value(), 0), 1))
			if cb.ToScalar[0] != cb.FromScalar[0] || cb.ToScalar[1] != cb.FromScalar[1] {
				targetTX := cb.ToScalar[0] - cb.FromScalar[0]
				targetTY := cb.ToScalar[1] - cb.FromScalar[1]
				tx += (targetTX - tx) * w
				ty += (targetTY - ty) * w
			}
			if cb.HasScale {
				targetSX := cb.ToScalar[2]
				targetSY := cb.ToScalar[3]
				if !cb.IndependentScale && targetSY == 0 {
					targetSY = targetSX
				}
				sx += (targetSX - sx) * w
				sy += (targetSY - sy) * w
			}
			if cb.HasOrigin {
				hasOrigin, ox, oy = true, cb.OriginX, cb.OriginY
			}
			bounds = unionRectF(bounds, cb.Bounds)
		}
	}
	if anyContrib && (tx != 0 || ty != 0 || sx != 1 || sy != 1) {
		if sx != 1 || sy != 1 {
			scaleXF := scene.Transform2D{sx, 0, 0, sy, 0, 0}
			if hasOrigin {
				scaleXF[4] = ox - sx*ox
				scaleXF[5] = oy - sy*oy
			}
			evalNode.SnapPixels = false
			evalNode.Local2D = scene.MulTransform(evalNode.Local2D, scaleXF)
		}
		if tx != 0 || ty != 0 {
			evalNode.Local2D[4] += tx
			evalNode.Local2D[5] += ty
		}
	}
	return evalNode, animating, bounds
}

func (b *ChannelBank) hasActiveInteractiveOnDirectBindLocked(meta *SceneMeta, cb *ChannelBind) bool {
	if len(b.interactiveLeases) == 0 || meta == nil {
		return false
	}
	if cb.TargetKind != TargetBorderColor && cb.TargetKind != TargetParamColor && cb.TargetKind != TargetCompositorOpacity {
		return false
	}
	for i := range b.interactiveLeases {
		il := &b.interactiveLeases[i]
		if il.targetKind != cb.TargetKind || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
			continue
		}
		pendingRetire := il.target == 0 && !il.spring.Active() && il.spring.Value() <= 1e-4
		if !il.spring.Active() && il.hasApplied && !pendingRetire {
			continue
		}
		icb := &meta.ChannelBinds[il.bindIdx]
		if cb.TargetKind == TargetBorderColor {
			if icb.ItemSlot == cb.ItemSlot {
				return true
			}
		} else if cb.TargetKind == TargetCompositorOpacity {
			if icb.NodeID == cb.NodeID {
				return true
			}
		} else if cb.TargetSlot != 0 {
			if icb.TargetSlot == cb.TargetSlot {
				return true
			}
		} else if icb.TargetSlot == 0 && icb.ItemSlot == cb.ItemSlot {
			return true
		}
	}
	return false
}

func (b *ChannelBank) wasAnimMutItem(slot uint32) bool {
	return (len(b.animMutItems) > 0 && slices.Contains(b.animMutItems, slot)) ||
		(len(b.directMutItems) > 0 && slices.Contains(b.directMutItems, slot))
}

func (b *ChannelBank) wasAnimMutParam(slot uint32) bool {
	return (len(b.animMutParams) > 0 && slices.Contains(b.animMutParams, slot)) ||
		(len(b.directMutParams) > 0 && slices.Contains(b.directMutParams, slot))
}

func (b *ChannelBank) wasAnimMutLayer(slot uint32) bool {
	return len(b.animMutLayers) > 0 && slices.Contains(b.animMutLayers, slot)
}

func (b *ChannelBank) wasDirectMutComp(id uint32) bool {
	return len(b.directMutComp) > 0 && slices.Contains(b.directMutComp, id)
}

func (b *ChannelBank) wasAnimMutComp(id uint32) bool {
	return len(b.animMutComp) > 0 && slices.Contains(b.animMutComp, id)
}

func (b *ChannelBank) applyInteractiveLeases(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid) (mutated int, damage geom.RectF) {
	if len(b.interactiveLeases) == 0 {
		return 0, geom.RectF{}
	}

	// Collect unique non-transform targets to composite priority layers cleanly per slot.
	b.interTargets = b.interTargets[:0]
	for i := range b.interactiveLeases {
		il := &b.interactiveLeases[i]
		if il.targetKind == TargetTransform2D || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
			continue
		}
		cb := &meta.ChannelBinds[il.bindIdx]
		slot := cb.ItemSlot
		isParam := false
		switch {
		case cb.TargetKind == TargetLayerOpacity:
			slot = cb.TargetSlot
		case cb.TargetKind == TargetCompositorOpacity:
			slot = uint32(cb.NodeID)
		case cb.TargetKind == TargetParamColor && cb.TargetSlot != 0:
			slot = cb.TargetSlot
			isParam = true
		}
		key := interactiveTargetKey{kind: cb.TargetKind, slot: slot, isParam: isParam}
		if !slices.Contains(b.interTargets, key) {
			b.interTargets = append(b.interTargets, key)
		}
	}

	for _, tk := range b.interTargets {
		switch tk.kind {
		case TargetLayerOpacity:
			animTouched := b.wasAnimMutLayer(tk.slot)
			var opVal float32
			var firstCB *ChannelBind
			var lastApplied [4]float32
			allApplied := true
			anyContrib := false

			for prio := uint8(1); prio <= 3; prio++ {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind != TargetLayerOpacity || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
						continue
					}
					cb := &meta.ChannelBinds[il.bindIdx]
					if cb.TargetSlot != tk.slot || interactiveBindPriority(TargetLayerOpacity, il.eventMask) != prio {
						continue
					}
					if il.nodeGen != cb.NodeGen {
						b.DroppedStaleBinds++
						continue
					}
					if il.eventMask == EventHover && cb.SuppressHover {
						il.hasApplied = false
						continue
					}
					if !anyContrib {
						firstCB = cb
						if animTouched && int(tk.slot) < len(work.LayerOps) {
							opVal = work.LayerOps[tk.slot].Opacity
						} else {
							opVal = cb.FromScalar[0]
						}
						lastApplied = il.lastColor
					}
					if !il.hasApplied {
						allApplied = false
					}
					w := float32(min(max(il.spring.Value(), 0), 1))
					opVal = opVal + (cb.ToScalar[0]-opVal)*w
					anyContrib = true
				}
			}
			if !anyContrib {
				continue
			}
			opVal = min(max(opVal, 0), 1)
			valVec := [4]float32{opVal}
			if !allApplied || valVec != lastApplied || animTouched {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind == TargetLayerOpacity && il.bindIdx >= 0 && il.bindIdx < len(meta.ChannelBinds) {
						cb := &meta.ChannelBinds[il.bindIdx]
						if cb.TargetSlot == tk.slot && il.nodeGen == cb.NodeGen && !(il.eventMask == EventHover && cb.SuppressHover) {
							il.lastColor, il.hasApplied, il.everApplied = valVec, true, true
						}
					}
				}
				if int(tk.slot) < len(work.LayerOps) && work.LayerOps[tk.slot].Opacity != opVal {
					work.LayerOps[tk.slot].Opacity = opVal
					mutated++
					if dmg := work.LayerOps[tk.slot].Bounds; dmg.W > 0 && dmg.H > 0 {
						damage = markSceneDamage(grid, damage, dmg)
					} else if firstCB != nil {
						damage = projectSceneDamage(work, grid, damage, firstCB.ParentXF, firstCB.Bounds)
					}
				}
			}

		case TargetCompositorOpacity:
			directTouched := b.wasDirectMutComp(tk.slot)
			animTouched := b.wasAnimMutComp(tk.slot)
			var opVal float32
			var firstCB *ChannelBind
			var lastApplied [4]float32
			allApplied := true
			anyContrib := false

			for prio := uint8(1); prio <= 3; prio++ {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind != TargetCompositorOpacity || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
						continue
					}
					cb := &meta.ChannelBinds[il.bindIdx]
					if uint32(cb.NodeID) != tk.slot || interactiveBindPriority(TargetCompositorOpacity, il.eventMask) != prio {
						continue
					}
					if il.nodeGen != cb.NodeGen {
						b.DroppedStaleBinds++
						continue
					}
					if il.eventMask == EventHover && cb.SuppressHover {
						il.hasApplied = false
						continue
					}
					if !anyContrib {
						firstCB = cb
						if directTouched {
							opVal = 1
						} else if animTouched {
							if idx := findCompositorLayer(work.CompositorLayers, cb.TargetSlot, tk.slot); idx >= 0 {
								opVal = work.CompositorLayers[idx].Opacity
							} else {
								opVal = cb.FromScalar[0]
							}
						} else {
							opVal = cb.FromScalar[0]
						}
						lastApplied = il.lastColor
					}
					if !il.hasApplied {
						allApplied = false
					}
					w := float32(min(max(il.spring.Value(), 0), 1))
					opVal = opVal + (cb.ToScalar[0]-opVal)*w
					anyContrib = true
				}
			}
			if !anyContrib || firstCB == nil {
				continue
			}
			idx := findCompositorLayer(work.CompositorLayers, firstCB.TargetSlot, tk.slot)
			if idx < 0 {
				continue
			}
			if directTouched {
				opVal = min(max(work.CompositorLayers[idx].Opacity*min(max(opVal, 0), 1), 0), 1)
			} else {
				opVal = min(max(opVal, 0), 1)
			}
			valVec := [4]float32{opVal}
			if !allApplied || valVec != lastApplied || directTouched || animTouched {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind == TargetCompositorOpacity && il.bindIdx >= 0 && il.bindIdx < len(meta.ChannelBinds) {
						cb := &meta.ChannelBinds[il.bindIdx]
						if uint32(cb.NodeID) == tk.slot && il.nodeGen == cb.NodeGen && !(il.eventMask == EventHover && cb.SuppressHover) {
							il.lastColor, il.hasApplied, il.everApplied = valVec, true, true
						}
					}
				}
				if work.CompositorLayers[idx].Opacity != opVal {
					work.CompositorLayers[idx].Opacity = opVal
					mutated++
					dmgXF := firstCB.ParentXF
					if dmgXF == 0 {
						dmgXF = work.CompositorLayers[idx].XFIdx
					}
					damage = projectSceneDamage(work, grid, damage, dmgXF, firstCB.Bounds)
				}
			}

		case TargetBorderColor:
			animTouched := b.wasAnimMutItem(tk.slot)
			var col [4]float32
			var firstCB *ChannelBind
			var lastApplied [4]float32
			allApplied := true
			anyContrib := false

			for prio := uint8(1); prio <= 3; prio++ {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind != TargetBorderColor || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
						continue
					}
					cb := &meta.ChannelBinds[il.bindIdx]
					if cb.ItemSlot != tk.slot || interactiveBindPriority(TargetBorderColor, il.eventMask) != prio {
						continue
					}
					if il.nodeGen != cb.NodeGen {
						b.DroppedStaleBinds++
						continue
					}
					if il.eventMask == EventHover && cb.SuppressHover {
						il.hasApplied = false
						continue
					}
					if !anyContrib {
						firstCB = cb
						if animTouched && int(tk.slot) < len(work.Items) {
							it := &work.Items[tk.slot]
							_, _, aux := scene.UnpackItemKind(it.Kind)
							col = [4]float32{it.Param[1], it.Param[2], it.Param[3], unpackBorderAlpha(aux)}
						} else {
							col = cb.FromColor
						}
						lastApplied = il.lastColor
					}
					if !il.hasApplied {
						allApplied = false
					}
					w := float32(min(max(il.spring.Value(), 0), 1))
					col = scene.OklabPremulLerp(col, cb.ToColor, w)
					anyContrib = true
				}
			}
			if !anyContrib {
				continue
			}
			if !allApplied || col != lastApplied || animTouched {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind == TargetBorderColor && il.bindIdx >= 0 && il.bindIdx < len(meta.ChannelBinds) {
						cb := &meta.ChannelBinds[il.bindIdx]
						if cb.ItemSlot == tk.slot && il.nodeGen == cb.NodeGen && !(il.eventMask == EventHover && cb.SuppressHover) {
							il.lastColor, il.hasApplied, il.everApplied = col, true, true
						}
					}
				}
				if int(tk.slot) < len(work.Items) {
					it := &work.Items[tk.slot]
					k, pid, oldAux := scene.UnpackItemKind(it.Kind)
					newAux := scene.PackBorderAlpha(col[3])
					if it.Param[1] != col[0] || it.Param[2] != col[1] || it.Param[3] != col[2] || oldAux != newAux {
						it.Param[1], it.Param[2], it.Param[3] = col[0], col[1], col[2]
						it.Kind = scene.PackItemKind(k, pid, newAux)
						syncRectOpaqueAndAlphaBounds(work, tk.slot)
						b.emitItemPatch(work, tk.slot)
						mutated++
						if firstCB != nil {
							damage = projectSceneDamage(work, grid, damage, bindItemXF(work, firstCB), firstCB.Bounds)
						}
					}
				}
			}

		default: // TargetParamColor (Bg / Fg)
			var animTouched bool
			if tk.isParam {
				animTouched = b.wasAnimMutParam(tk.slot)
			} else {
				animTouched = b.wasAnimMutItem(tk.slot)
			}
			var col [4]float32
			var firstCB *ChannelBind
			var lastApplied [4]float32
			allApplied := true
			anyContrib := false

			matchesParamOrItem := func(cb *ChannelBind) bool {
				if tk.isParam {
					return cb.TargetSlot == tk.slot
				}
				return cb.TargetSlot == 0 && cb.ItemSlot == tk.slot
			}

			for prio := uint8(1); prio <= 3; prio++ {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind != tk.kind || il.bindIdx < 0 || il.bindIdx >= len(meta.ChannelBinds) {
						continue
					}
					cb := &meta.ChannelBinds[il.bindIdx]
					if !matchesParamOrItem(cb) || interactiveBindPriority(tk.kind, il.eventMask) != prio {
						continue
					}
					if il.nodeGen != cb.NodeGen {
						b.DroppedStaleBinds++
						continue
					}
					if il.eventMask == EventHover && cb.SuppressHover {
						il.hasApplied = false
						continue
					}
					if !anyContrib {
						firstCB = cb
						if animTouched {
							if tk.isParam && int(tk.slot) < len(work.Params) {
								col = work.Params[tk.slot].Color
							} else if !tk.isParam && int(tk.slot) < len(work.Items) {
								col = work.Items[tk.slot].Color0
							} else {
								col = cb.FromColor
							}
						} else {
							col = cb.FromColor
						}
						lastApplied = il.lastColor
					}
					if !il.hasApplied {
						allApplied = false
					}
					w := float32(min(max(il.spring.Value(), 0), 1))
					col = scene.OklabPremulLerp(col, cb.ToColor, w)
					anyContrib = true
				}
			}
			if !anyContrib {
				continue
			}
			if !allApplied || col != lastApplied || animTouched {
				for i := range b.interactiveLeases {
					il := &b.interactiveLeases[i]
					if il.targetKind == tk.kind && il.bindIdx >= 0 && il.bindIdx < len(meta.ChannelBinds) {
						cb := &meta.ChannelBinds[il.bindIdx]
						if matchesParamOrItem(cb) && il.nodeGen == cb.NodeGen && !(il.eventMask == EventHover && cb.SuppressHover) {
							il.lastColor, il.hasApplied, il.everApplied = col, true, true
						}
					}
				}
				if tk.isParam {
					if int(tk.slot) < len(work.Params) && work.Params[tk.slot].Color != col {
						work.Params[tk.slot].Color = col
						work.MarkPoolDirty(scene.DirtyTrackParams, tk.slot, 1)
						mutated++
						if firstCB != nil {
							damage = projectSceneDamage(work, grid, damage, firstCB.ParentXF, firstCB.Bounds)
						}
					}
				} else if int(tk.slot) < len(work.Items) && work.Items[tk.slot].Color0 != col {
					work.Items[tk.slot].Color0 = col
					syncRectOpaqueAndAlphaBounds(work, tk.slot)
					b.emitItemPatch(work, tk.slot)
					mutated++
					if firstCB != nil {
						damage = projectItemDamage(work, grid, damage, tk.slot, firstCB.ParentXF, firstCB.Bounds)
					}
				}
			}
		}
	}

	// Retire settled leases targeting 0 (including settled TargetTransform2D leases).
	kept := b.interactiveLeases[:0]
	for _, il := range b.interactiveLeases {
		if il.target == 0 && !il.spring.Active() && il.spring.Value() <= 1e-4 {
			continue
		}
		kept = append(kept, il)
	}
	b.interactiveLeases = kept
	b.syncInteractiveLeaseCountsLocked()
	return mutated, damage
}

func unpackBorderAlpha(aux uint8) float32 {
	if aux == 0 {
		return 1
	}
	if aux == 1 {
		return 0
	}
	return float32(aux-1) / 254.0
}

// ReapplyActiveLeases marks active interactive, implicit-anim, and direct binds to re-apply
// over freshly patched scene items.
func (b *ChannelBank) ReapplyActiveLeases() {
	b.mu.Lock()
	for i := range b.interactiveLeases {
		b.interactiveLeases[i].hasApplied = false
	}
	for i := range b.animLeases {
		b.animLeases[i].hasApplied = false
	}
	b.boundApplied = false
	b.mu.Unlock()
}
