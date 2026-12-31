package ui

import (
	"cmp"
	"slices"
	"time"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
)

func (v *Root) dispatchInputPath(target NodeID, ev input.SurfaceEvent, isClick bool) (handled, prevented bool) {
	handled, prevented, _, _ = v.dispatchInputPathStopped(target, 0, ev, isClick, false)
	return handled, prevented
}

func (v *Root) dispatchInputPathUntil(target, stopBefore NodeID, ev input.SurfaceEvent, isClick, skipCapture bool) (handled, prevented bool) {
	handled, prevented, _, _ = v.dispatchInputPathStopped(target, stopBefore, ev, isClick, skipCapture)
	return handled, prevented
}

func (v *Root) dispatchInputPathStopped(target, stopBefore NodeID, ev input.SurfaceEvent, isClick, skipCapture bool) (handled, prevented bool, stoppedAt NodeID, stoppedCapture bool) {
	if target == 0 {
		return false, false, 0, false
	}
	var pathBuf [32]NodeID
	path := pathBuf[:0]
	for cur := target; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if stopBefore != 0 && v.isDescendantOrEqual(stopBefore, cur) {
			break
		}
		path = append(path, cur)
		if v.isModalPortalNode(cur) {
			break
		}
	}
	if len(path) == 0 {
		return false, false, 0, false
	}
	ie, slot := v.borrowInputEvent()
	defer v.releaseInputEvent(slot)
	v.fillInputEventBase(ie, ev, target)
	needLocal := (ev.Kind >= input.PointerMove && ev.Kind <= input.PointerZoom) || ev.Kind == input.PointerLookUp
	setCur := func(nid NodeID) {
		ie.currentID, ie.Current = nid, nodeKeySafe(v, nid)
		if v.nodeAlive(nid) {
			v.dispatchScope = v.hdr(nid).Scope
		}
		if needLocal {
			ie.LocalX, ie.LocalY = v.nodeLocalCoords(nid, ie.WindowX, ie.WindowY)
		}
	}
	defer func() { v.dispatchScope = 0 }()
	if !skipCapture {
		ie.Phase = PhaseCapture
		for i := len(path) - 1; i >= 0; i-- {
			if in := v.nodeInteractIf(path[i]); in != nil && in.hasInput && in.input.OnCapture != nil {
				setCur(path[i])
				in.input.OnCapture(ie)
				if ie.stopProp {
					return ie.handled, ie.prevent, path[i], true
				}
			}
		}
	}
	for i := range path {
		ie.Phase = PhaseBubble
		if i == 0 {
			ie.Phase = PhaseTarget
		}
		setCur(path[i])
		if v.invokeBubbleHandler(path[i], ev.Kind, isClick, ie) && ie.stopProp {
			return ie.handled, ie.prevent, path[i], false
		}
		if v.isModalPortalNode(path[i]) {
			break
		}
	}
	return ie.handled, ie.prevent, 0, false
}

func (v *Root) invokeBubbleHandler(nid NodeID, kind input.SurfaceEventKind, isClick bool, ie *InputEvent) bool {
	in := v.nodeInteractIf(nid)
	var f1, f2 func(*InputEvent)
	switch {
	case isClick:
		hasSpan := v.hdr(nid).Kind == nodeText && v.nodeText(nid) != nil && len(v.nodeText(nid).spans) > 0
		if v.isNodeDisabled(nid) || (!hasSpan && (in == nil || (in.onClick == nil && (!in.hasInput || in.input.OnClick == nil)))) {
			return false
		}
		if hasSpan {
			v.dispatchRichTextSpanClick(nid, ie)
		}
		if in != nil {
			f1 = in.onClick
			if in.hasInput {
				f2 = in.input.OnClick
			}
		}
	case in == nil:
		return false
	case kind == input.PointerDown:
		if v.isNodeDisabled(nid) {
			return false
		}
		f1 = in.onPointerDown
		if in.hasInput {
			f2 = in.input.OnPointerDown
		}
	case kind == input.KeyPressed:
		f1 = in.onKeyDown
		if in.hasInput {
			f2 = in.input.OnKeyDown
		}
	case !in.hasInput:
		return false
	case kind == input.PointerMove:
		f1 = in.input.OnPointerMove
	case kind == input.PointerUp:
		f1 = in.input.OnPointerUp
	case kind == input.PointerCancel:
		f1 = in.input.OnPointerCancel
	case kind == input.PointerScroll:
		f1 = in.input.OnScroll
	case kind == input.PointerZoom:
		f1 = in.input.OnPointerZoom
	case kind == input.PointerLookUp:
		f1 = in.input.OnPointerLookUp
	case kind == input.KeyReleased:
		f1 = in.input.OnKeyUp
	case kind == input.ModifiersChanged:
		f1 = in.input.OnModifiersChanged
	case kind == input.TextInput:
		f1 = in.input.OnTextInput
	case kind == input.SurfaceCommand:
		f1 = in.input.OnCommand
	case kind == input.SurfaceCommandEnabled:
		f1 = in.input.OnCommandEnabled
	}
	if f1 == nil && f2 == nil {
		return isClick
	}
	if f1 != nil && !ie.stopProp {
		f1(ie)
	}
	if f2 != nil && !ie.stopProp {
		f2(ie)
	}
	return true
}

var surfaceEventKindMap = [...]EventKind{
	input.PointerMove: EventPointerMove, input.PointerDown: EventPointerDown, input.PointerUp: EventPointerUp,
	input.PointerCancel: EventPointerCancel, input.PointerLeave: EventPointerLeave, input.PointerScroll: EventPointerScroll,
	input.PointerZoom: EventPointerZoom,
	input.KeyPressed:  EventKeyDown, input.KeyReleased: EventKeyUp, input.ModifiersChanged: EventModifiersChanged,
	input.TextInput:      EventTextInput,
	input.SurfaceCommand: EventCommand, input.SurfaceCommandEnabled: EventCommandEnabled, input.PointerLookUp: EventPointerLookUp,
}

func eventKindFromSurface(k input.SurfaceEventKind) EventKind {
	if int(k) < len(surfaceEventKindMap) {
		return surfaceEventKindMap[k]
	}
	return 0
}

func (v *Root) fillInputEventBase(ie *InputEvent, ev input.SurfaceEvent, target NodeID) {
	ts := ev.Timestamp
	if ts == 0 && v != nil {
		ts = v.Now()
	}
	*ie = InputEvent{
		Target: nodeKeySafe(v, target), Kind: eventKindFromSurface(ev.Kind), WindowX: float32(ev.X), WindowY: float32(ev.Y),
		DX: float32(ev.DX), DY: float32(ev.DY), Scale: float32(ev.Scale), Button: ev.Button, Buttons: ev.Buttons, Clicks: ev.Clicks,
		Pointer: ev.Pointer, Key: ev.Key, PhysicalKey: ev.PhysicalKey, Code: ev.Code, Mods: ev.Mods, Repeat: ev.Repeat,
		Text: ev.Text, ScrollPhase: ev.ScrollPhase, Precise: ev.Precise, Momentum: ev.Momentum,
		Timestamp: ts, HoverSource: HoverPointer, v: v, targetID: target,
	}
}

func (v *Root) resolveEventTarget(raw uint64, gen uint32, lh hit.RouterResult) NodeID {
	if id := v.resolveLiveNode(raw, gen); id != 0 {
		return id
	}
	if lh.HasHit {
		return v.hitTargetNode(lh.Hit)
	}
	return 0
}

func (v *Root) resolveZoomTarget(ev input.SurfaceEvent, raw uint64, gen uint32, lh hit.RouterResult) NodeID {
	if id := v.resolveEventTarget(raw, gen, lh); id != 0 {
		return id
	}
	if v.surf == nil || v.surf.Router() == nil || v.surf.HitIndex() == nil {
		return 0
	}
	ws := v.surf.WorkScene()
	hits := v.surf.Router().QueryHits(v.surf.HitIndex(), ws.Transforms, ws.Clips, v.surf.DIPViewport(), ev.X, ev.Y, true, v.inputAuxState.zoomHitsBuf[:0])
	v.inputAuxState.zoomHitsBuf = hits
	if len(hits) == 0 {
		return 0
	}
	id := v.hitTargetNode(hits[0])
	clear(hits)
	v.inputAuxState.zoomHitsBuf = hits[:0]
	return id
}

func (v *Root) handleL1Event(e rt.Event) input.EventOutcome {
	if v == nil || v.detached.Load() {
		return input.OutcomeIgnored
	}
	v.syncPortalStack()
	ev, lh := e.Input, e.RouterRes
	switch e.Kind {
	case rt.EventKindModalDismiss:
		v.dismissModalByID(NodeID(e.NodeID))
		return input.OutcomeHandled
	case rt.EventKindClick:
		v.handlePointerUpEvent(ev, lh, v.resolveLiveNode(e.NodeID, e.NodeGen), e.DropHits[:e.DropHitCount])
		return input.OutcomeHandled
	case rt.EventKindScroll:
		if v.handleScrollEvent(ev, lh, v.resolveLiveNode(e.NodeID, e.NodeGen)) {
			return input.OutcomeHandled
		}
		return input.OutcomeIgnored
	case rt.EventKindChannelSettled:
		v.onChannelSettled(e.Channel)
		return input.OutcomeHandled
	case rt.EventKindHoverRefresh:
		v.updatePointerHover(v.resolveEventTarget(e.NodeID, e.NodeGen, lh), ev)
		return input.OutcomeHandled
	}
	switch ev.Kind {
	case input.PointerMove:
		v.lastPointerX, v.lastPointerY, v.hasPointerPos = float32(ev.X), float32(ev.Y), true
		if v.maybeStartDragOnMove(ev, e.DropHits[:e.DropHitCount]) {
			return input.OutcomeHandled
		}
		if v.activeDrag.state.Active {
			v.stepInternalDrag(ev, false, e.DropHits[:e.DropHitCount])
			return input.OutcomeHandled
		}
		var routerCap NodeID
		if v.surf != nil && v.surf.Router() != nil {
			routerCap = v.resolveLiveNode(v.surf.Router().Captured(), v.surf.Router().CapturedGen())
		}
		target := cmp.Or(v.capturedNodeID(), routerCap)
		if target == 0 {
			target = v.resolveEventTarget(e.NodeID, e.NodeGen, lh)
			v.updatePointerHover(target, ev)
		}
		if handled, prevented := v.dispatchInputPath(target, ev, false); handled || prevented {
			return input.OutcomeHandled
		}
	case input.PointerLeave:
		v.hasPointerPos = false
		v.updatePointerHover(0, ev)
		v.clearLayoutHover(ev)
	case input.PointerDown:
		v.lastPointerX, v.lastPointerY, v.hasPointerPos = float32(ev.X), float32(ev.Y), true
		if ev.Button == 0 {
			v.downPointerX, v.downPointerY = float32(ev.X), float32(ev.Y)
		}
		target := v.resolveEventTarget(e.NodeID, e.NodeGen, lh)
		if ev.Button == 0 && v.maybeDismissTopPortalOutside(ev, lh, target) {
			return input.OutcomeHandled
		}
		v.dispatchOutsidePress(target, ev)
		v.pressedChain = v.pressedChain[:0]
		for cur := target; ev.Button == 0 && cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
			v.pressedChain = append(v.pressedChain, v.liveHandle(cur))
			if v.isModalPortalNode(cur) {
				break
			}
		}
		handled, prevented := v.dispatchInputPath(target, ev, false)
		if ev.Button == 0 && !prevented {
			v.handlePointerDownFocus(target)
			if !handled && v.tryWindowDragOnPointerDown(target, ev.Clicks) {
				return input.OutcomeHandled
			}
			if !handled && v.capturedNodeID() == 0 {
				v.armPendingDrag(target, ev)
			}
		} else if ev.Button == 0 && (prevented || lh.FocusChanged) && v.surf != nil {
			// Ensure L1 focus state never drifts from authoritative L2 focus when
			// OnPointerDown calls PreventDefault() (e.g. toolbar buttons keeping editor focus).
			fid := v.focusedID()
			var fgen uint32
			fvis := false
			if fid != 0 {
				fgen = v.focused.gen
				fvis = v.focusVisible
			}
			sfID, sfGen, sfVis := v.surf.FocusState()
			if sfID != uint64(fid) || sfGen != fgen || sfVis != fvis {
				v.surf.SetFocusState(uint64(fid), fgen, fvis)
			}
		}
		if ev.Button == 0 && !v.windowFocused && v.FocusTakesText() && v.isDescendantOrEqual(target, v.focusedID()) && v.surf != nil {
			v.surf.FocusWindowOnDemand()
		}
		v.syncTextInputIfFocused()
		if handled || prevented {
			return input.OutcomeHandled
		}
	case input.PointerUp:
		v.handlePointerUpEvent(ev, lh, 0, e.DropHits[:e.DropHitCount])
		return input.OutcomeHandled
	case input.PointerCancel, input.SurfaceBlur:
		var downTarget NodeID
		if len(v.pressedChain) > 0 {
			downTarget = v.liveID(v.pressedChain[0])
		}
		v.pressedChain = v.pressedChain[:0]
		capTarget := v.capturedNodeID()
		v.setCapturedNode(0)
		if ev.Kind == input.PointerCancel || !v.activeDrag.state.Payload.Native {
			v.cancelActiveDrag(false)
		}
		if ev.Kind == input.PointerCancel {
			v.dispatchInputPath(cmp.Or(capTarget, downTarget, v.resolveEventTarget(0, 0, lh)), ev, false)
			return input.OutcomeHandled
		}
		if cancelTarget := cmp.Or(capTarget, downTarget); cancelTarget != 0 {
			v.dispatchInputPath(cancelTarget, input.SurfaceEvent{Kind: input.PointerCancel, X: float64(v.lastPointerX), Y: float64(v.lastPointerY), Timestamp: ev.Timestamp}, false)
		}
		v.windowFocused = false
		v.hasPointerPos = false
		v.suppressNextTextInput = false
		v.hasSuppressTextInputAt = false
		v.clearPendingDrag()
		leaveEv := input.SurfaceEvent{Kind: input.PointerLeave, Timestamp: ev.Timestamp}
		v.updatePointerHover(0, leaveEv)
		v.clearLayoutHover(leaveEv)
		v.clearTextInputState()
		v.syncTextInput()
		return input.OutcomeHandled
	case input.SurfaceFocus:
		v.windowFocused = true
		if fid := v.focusedID(); fid != 0 && v.isNodeFocusable(fid) {
			if v.surf != nil {
				v.surf.SetFocusState(uint64(fid), v.focused.gen, v.focusVisible)
				v.syncAccessFocusToSurface()
			}
			v.syncTextInput()
		} else if v.surf != nil {
			v.surf.SetFocusState(0, 0, false)
			v.syncAccessFocusToSurface()
		}
		return input.OutcomeHandled
	case input.PointerScroll:
		if v.handleScrollEvent(ev, lh, v.resolveLiveNode(e.NodeID, e.NodeGen)) {
			return input.OutcomeHandled
		}
	case input.PointerZoom:
		if v.pointerZoomCount == 0 {
			return input.OutcomeIgnored
		}
		if handled, prevented := v.dispatchInputPath(v.resolveZoomTarget(ev, e.NodeID, e.NodeGen, lh), ev, false); handled || prevented {
			return input.OutcomeHandled
		}
	case input.ViewPress:
		v.lastPointerX, v.lastPointerY, v.hasPointerPos = float32(ev.X), float32(ev.Y), true
		v.pressedChain = v.pressedChain[:0]
		v.setCapturedNode(0)
		v.clearPendingDrag()
		target := v.findNativeViewNode(ev.View)
		if target == 0 {
			target = v.resolveEventTarget(0, 0, lh)
		}
		v.updatePointerHover(target, ev)
		if ev.Button == 0 {
			v.maybeDismissTopPortalOutside(ev, lh, target)
		}
		v.dispatchOutsidePress(target, ev)
		if ev.Button == 0 && target != 0 && v.isNodeFocusable(target) {
			v.setFocusedNodeWithMode(target, FocusOpts{Quiet: true, PreventScroll: true}, false, focusTransferPassive)
		}
		v.syncTextInputIfFocused()
		return input.OutcomeHandled
	case input.ViewKey:
		if ev.Key == input.KeyTab || (ev.Key == input.KeyUnknown && ev.PhysicalKey == input.KeyUnknown) {
			return input.OutcomeIgnored
		}
		target := v.findNativeViewNode(ev.View)
		if target == 0 {
			return input.OutcomeIgnored
		}
		if v.focusedID() != target && v.isNodeFocusable(target) {
			v.setFocusedNodeWithMode(target, FocusOpts{Quiet: true, PreventScroll: true}, false, focusTransferPassive)
		}
		keyEv := ev
		keyEv.Kind = input.KeyPressed
		if keyEv.Key == input.KeyEscape {
			if v.activeDrag.state.Active {
				v.cancelActiveDrag(true)
				return input.OutcomeHandled
			}
			if v.dismissTopPortalAboveTargetOnEscape(target) {
				return input.OutcomeHandled
			}
		}
		if handled, _ := v.dispatchInputPath(target, keyEv, false); handled {
			v.syncTextInputIfFocused()
			return input.OutcomeHandled
		}
		if v.dispatchWindowShortcut(keyEv) {
			v.syncTextInputIfFocused()
			return input.OutcomeHandled
		}
		if keyEv.Key == input.KeyEscape && v.dismissTopPortalOnEscape() {
			return input.OutcomeHandled
		}
		if keyEv.Key == input.KeyEscape && v.surf != nil && v.surf.Escape() {
			return input.OutcomeHandled
		}
		return input.OutcomeIgnored
	case input.ViewTabOut:
		back := ev.Mods&input.ModShift != 0
		if target := v.findNativeViewNode(ev.View); target != 0 && v.focusedID() != target && v.isNodeFocusable(target) {
			v.setFocusedNodeWithMode(target, FocusOpts{Quiet: true, PreventScroll: true}, false, focusTransferPassive)
		}
		if v.handleTabNavigation(back) {
			return input.OutcomeHandled
		}
		return input.OutcomeIgnored
	case input.PointerLookUp:
		if handled, prevented := v.dispatchInputPath(v.resolveEventTarget(e.NodeID, e.NodeGen, lh), ev, false); handled || prevented {
			return input.OutcomeHandled
		}
	case input.KeyPressed:
		v.suppressNextTextInput = false
		v.hasSuppressTextInputAt = false
		target := v.defaultKeyTarget()
		if ev.Key == input.KeyEscape {
			if v.activeDrag.state.Active {
				v.cancelActiveDrag(true)
				return input.OutcomeHandled
			}
			if v.dismissTopPortalAboveTargetOnEscape(target) {
				return input.OutcomeHandled
			}
		}
		if handled, _ := v.dispatchInputPath(target, ev, false); handled {
			v.suppressNextTextInput = keyMayProduceTextInput(ev)
			v.suppressNextTextInputAt = ev.Timestamp
			v.hasSuppressTextInputAt = v.suppressNextTextInput && ev.Timestamp > 0
			v.syncTextInputIfFocused()
			return input.OutcomeHandled
		}
		if v.dispatchWindowShortcut(ev) {
			v.suppressNextTextInput = keyMayProduceTextInput(ev)
			v.suppressNextTextInputAt = ev.Timestamp
			v.hasSuppressTextInputAt = v.suppressNextTextInput && ev.Timestamp > 0
			v.syncTextInputIfFocused()
			return input.OutcomeHandled
		}
		if ev.Key == input.KeyTab && v.handleTabNavigation(ev.Mods&input.ModShift != 0) {
			return input.OutcomeHandled
		}
		if ev.Key == input.KeyEscape && v.dismissTopPortalOnEscape() {
			return input.OutcomeHandled
		}
		if ev.Key == input.KeyEscape && v.surf != nil && v.surf.Escape() {
			return input.OutcomeHandled
		}
		if v.imeActive && keyMayProduceTextInput(ev) {
			return input.OutcomeTextInput
		}
		return input.OutcomeIgnored
	case input.SurfaceCommand, input.SurfaceCommandEnabled:
		if handled, _ := v.dispatchInputPath(v.defaultKeyTarget(), ev, false); handled {
			return input.OutcomeHandled
		}
		return input.OutcomeIgnored
	case input.KeyReleased:
		if handled, _ := v.dispatchInputPath(v.defaultKeyTarget(), ev, false); handled {
			return input.OutcomeHandled
		}
	case input.ModifiersChanged:
		if handled, _ := v.dispatchInputPath(v.defaultKeyTarget(), ev, false); handled {
			return input.OutcomeHandled
		}
	case input.TextInput:
		suppress := v.suppressNextTextInput
		v.suppressNextTextInput = false
		if suppress && v.hasSuppressTextInputAt && ev.Timestamp > 0 && ev.Timestamp-v.suppressNextTextInputAt > 50*time.Millisecond {
			suppress = false
		}
		v.hasSuppressTextInputAt = false
		if !(suppress && !ev.Replace) {
			handled, prevented := v.dispatchInputPath(v.defaultKeyTarget(), ev, false)
			if !prevented && v.handleTextInputIME(ev) {
				return input.OutcomeHandled
			}
			if handled || prevented {
				return input.OutcomeHandled
			}
		}
	case input.TextComposition:
		v.suppressNextTextInput = false
		v.hasSuppressTextInputAt = false
		if v.handleTextCompositionIME(ev) {
			return input.OutcomeHandled
		}
	case input.AccessAction:
		v.handleAccessAction(ev)
		return input.OutcomeHandled
	case input.DataDragOver, input.DataDragLeave, input.DataDrop, input.FileDragOver, input.FileDragLeave, input.FileDrop:
		return v.handleExternalDragEvent(ev, e.DropHits[:e.DropHitCount])
	}
	return input.OutcomeIgnored
}

func (v *Root) isDragRegionAt(x, y float64) bool {
	if v == nil || v.surf == nil || v.surf.Router() == nil || v.surf.HitIndex() == nil {
		return false
	}
	v.syncPortalStack()
	ws := v.surf.WorkScene()
	var buf [16]hit.Region
	hits := v.surf.Router().QueryHits(v.surf.HitIndex(), ws.Transforms, ws.Clips, v.surf.DIPViewport(), x, y, true, buf[:0])
	if len(hits) == 0 {
		return false
	}
	target := v.hitTargetNode(hits[0])
	for cur := target; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		in := v.nodeInteractIf(cur)
		if v.hdr(cur).HitFlags&uint16(hit.FlagDragWindow) != 0 {
			return true
		}
		if _, ok := v.dragSources[cur]; ok || v.isNodeFocusable(cur) || (in != nil && (in.onClick != nil || in.onPointerDown != nil ||
			(in.hasInput && (in.input.OnClick != nil || in.input.OnPointerDown != nil || in.input.OnPointerUp != nil)))) {
			return false
		}
		if v.isPortalNode(cur) {
			break
		}
	}
	return false
}

func (v *Root) tryWindowDragOnPointerDown(target NodeID, clicks int) bool {
	if v == nil || v.surf == nil || target == 0 {
		return false
	}
	for cur := target; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		in := v.nodeInteractIf(cur)
		if v.hdr(cur).HitFlags&uint16(hit.FlagDragWindow) != 0 {
			if clicks >= 2 {
				v.surf.TitleBarDoubleClick()
			} else {
				v.surf.StartWindowDrag()
			}
			return true
		}
		if _, ok := v.dragSources[cur]; ok || v.isNodeFocusable(cur) || (in != nil && (in.onClick != nil || in.onPointerDown != nil ||
			(in.hasInput && (in.input.OnClick != nil || in.input.OnPointerDown != nil || in.input.OnPointerUp != nil)))) {
			return false
		}
		if v.isPortalNode(cur) {
			break
		}
	}
	return false
}

func (v *Root) dispatchPointerCancelChain(downTarget, upTarget NodeID, ev input.SurfaceEvent) {
	if downTarget != 0 && v.nodeAlive(downTarget) {
		cancelEv := ev
		cancelEv.Kind, cancelEv.Canceled = input.PointerCancel, true
		v.dispatchInputPathUntil(downTarget, upTarget, cancelEv, false, true)
	}
}

func (v *Root) handlePointerUpEvent(ev input.SurfaceEvent, lh hit.RouterResult, explicitClick NodeID, dropHits []rt.DropHit) {
	var downTarget NodeID
	if ev.Button == 0 {
		if len(v.pressedChain) > 0 {
			downTarget = v.liveID(v.pressedChain[0])
		}
		v.pressedChain = v.pressedChain[:0]
		if v.activeDrag.state.Active {
			if !v.activeDrag.state.Payload.Native {
				v.stepInternalDrag(ev, true, dropHits)
			}
			return
		}
	}
	capID := v.capturedNodeID()
	target := cmp.Or(capID, v.resolveEventTarget(0, 0, lh), explicitClick)
	dx, dy := float32(ev.X)-v.downPointerX, float32(ev.Y)-v.downPointerY
	topModal := v.topModalPortal()
	stationaryOnGlidedDown := ev.Button == 0 && capID == 0 && downTarget != 0 && !lh.DragExceeded && dx*dx+dy*dy <= 16 &&
		!v.isDescendantOrEqual(target, downTarget) && v.nodeAlive(downTarget) &&
		v.isNodeVisibleInTree(downTarget) && !v.isNodeDisabled(downTarget) &&
		(topModal == nil || v.isDescendantOrEqual(downTarget, topModal.node))
	if stationaryOnGlidedDown {
		target = downTarget
	}
	if ev.Button == 0 {
		v.setCapturedNode(0)
		v.clearPendingDrag()
		if capID == 0 && downTarget != 0 && !v.isDescendantOrEqual(target, downTarget) {
			v.dispatchPointerCancelChain(downTarget, target, ev)
		}
	} else if ev.Buttons == 0 {
		v.setCapturedNode(0)
	}
	if _, upPrevented := v.dispatchInputPath(target, ev, false); !upPrevented && ev.Button == 0 && !ev.Canceled {
		clickTarget := cmp.Or(explicitClick, v.resolveLiveNode(lh.ClickedNode, lh.ClickedGen))
		if clickTarget == 0 && downTarget != 0 {
			if lh.HasHit {
				if upHit := v.hitTargetNode(lh.Hit); upHit != 0 && upHit != downTarget {
					clickTarget = v.resolveClickAncestor(downTarget, upHit, ev, lh)
				}
			}
			if clickTarget == 0 && stationaryOnGlidedDown {
				clickTarget = downTarget
			}
		}
		v.dispatchInputPath(clickTarget, ev, true)
	}
	if ev.Button == 0 {
		v.updatePointerHover(v.resolveEventTarget(0, 0, lh), ev)
	}
	v.syncTextInputIfFocused()
}

func (v *Root) syncTextInputIfFocused() {
	fid := v.focusedID()
	if v.imeActive || (fid != 0 && v.hdr(fid).Flags&nodeFlagTextInput != 0) {
		v.syncTextInput()
	}
}

func (v *Root) dispatchOutsidePress(target NodeID, ev input.SurfaceEvent) {
	if len(v.outsidePress) == 0 {
		return
	}
	topModal := v.topModalPortal()
	type item struct {
		id NodeID
		fn func(*InputEvent)
	}
	var buf [8]item
	list := buf[:0]
	for id, fn := range v.outsidePress {
		if !v.nodeAlive(id) || v.hdr(id).HitFlags&hitFlagOutsidePress == 0 {
			delete(v.outsidePress, id)
			continue
		}
		if !v.isNodeVisibleInTree(id) || (topModal != nil && !v.isDescendantOrEqual(id, topModal.node) && !v.isInModalExemptPortal(id)) {
			continue
		}
		if target == 0 || !v.isDescendantOrEqual(target, id) {
			list = append(list, item{id, fn})
		}
	}
	if len(list) == 0 {
		return
	}
	slices.SortFunc(list, func(a, b item) int { return cmp.Compare(a.id, b.id) })
	ie, slot := v.borrowInputEvent()
	defer v.releaseInputEvent(slot)
	v.fillInputEventBase(ie, ev, target)
	ie.Phase = PhaseTarget
	for _, it := range list {
		if v.nodeAlive(it.id) {
			ie.currentID, ie.Current = it.id, nodeKeySafe(v, it.id)
			ie.LocalX, ie.LocalY = v.nodeLocalCoords(it.id, ie.WindowX, ie.WindowY)
			it.fn(ie)
			if ie.stopProp {
				break
			}
		}
	}
}

func (v *Root) dispatchWindowShortcut(ev input.SurfaceEvent) bool {
	if len(v.shortcuts) == 0 || ev.Key == input.KeyUnknown || v.isShortcutCaptureActive() {
		return false
	}
	takesText := v.FocusTakesText()
	topModal := v.topModalPortal()
	for i := len(v.shortcuts) - 1; i >= 0; i-- {
		s := v.shortcuts[i]
		if s == nil || !s.active || s.fn == nil || s.key != ev.Key || s.mods != ev.Mods {
			continue
		}
		if takesText && !s.opts.AllowInTextInput {
			continue
		}
		if s.node.valid() {
			nid := v.liveID(s.node)
			if nid == 0 || !v.isNodeVisibleInTree(nid) || v.isNodeDisabled(nid) {
				continue
			}
			if topModal != nil && !s.opts.ModalExempt && !v.isDescendantOrEqual(nid, topModal.node) && !v.isInModalExemptPortal(nid) {
				continue
			}
		} else if topModal != nil && !s.opts.ModalExempt {
			continue
		}
		s.fn()
		return true
	}
	return false
}

func (v *Root) handleScrollEvent(ev input.SurfaceEvent, lh hit.RouterResult, target NodeID) bool {
	if ev.Mods&input.ModShift != 0 && ev.DX == 0 && ev.DY != 0 {
		ev.DX, ev.DY = ev.DY, 0
	}
	if lh.ScrollHandled {
		return true
	}
	if target = cmp.Or(target, v.resolveEventTarget(0, 0, lh)); target != 0 {
		handled, prevented, stoppedAt, stoppedCapture := v.dispatchInputPathStopped(target, 0, ev, false, false)
		if !prevented && !stoppedCapture {
			start := cmp.Or(v.resolveLiveNode(lh.ScrollTarget, lh.ScrollGen), target)
			if stoppedAt == 0 || v.isDescendantOrEqual(start, stoppedAt) {
				if v.applyScrollFallback(start, stoppedAt, ev) {
					return true
				}
			}
		}
		return handled || prevented
	}
	return false
}

func (v *Root) resolveClickAncestor(down, up NodeID, ev input.SurfaceEvent, lh hit.RouterResult) NodeID {
	if !v.nodeAlive(down) || !v.nodeAlive(up) || (ev.Pointer == input.PointerTouch && lh.DragExceeded) {
		return 0
	}
	for a := down; a != 0 && v.nodeAlive(a); a = v.hdr(a).Parent {
		for b := up; b != 0 && v.nodeAlive(b); b = v.hdr(b).Parent {
			if b == a {
				if _, ok := v.dragSources[a]; ok && lh.DragExceeded {
					return 0
				}
				return a
			}
			if v.isModalPortalNode(b) {
				break
			}
		}
		if _, ok := v.dragSources[a]; ok || v.isModalPortalNode(a) {
			return 0
		}
		if in := v.nodeInteractIf(a); in != nil && (in.onClick != nil || in.onPointerDown != nil ||
			(in.hasInput && (in.input.OnClick != nil || in.input.OnPointerDown != nil || in.input.OnPointerUp != nil || in.input.OnPointerMove != nil))) {
			return 0
		}
	}
	return 0
}

func (v *Root) defaultKeyTarget() NodeID {
	topModal := v.topModalPortal()
	allowed := func(id NodeID) bool {
		return v.nodeAlive(id) && v.isNodeVisibleInTree(id) && (topModal == nil || v.isDescendantOrEqual(id, topModal.node) || v.isInModalExemptPortal(id))
	}
	if fid := v.focusedID(); allowed(fid) {
		return fid
	}
	if v.surf != nil && v.surf.Router() != nil {
		if fid := v.resolveLiveNode(v.surf.Router().Focused(), 0); allowed(fid) {
			return fid
		}
	}
	if topModal != nil {
		return topModal.node
	}
	if fc := v.hdr(v.rootNode).FirstChild; v.nodeAlive(v.rootNode) && fc != 0 && v.hdr(fc).NextSibling == 0 {
		return fc
	}
	return v.rootNode
}

func (v *Root) applyScrollFallback(start, stopAfter NodeID, ev input.SurfaceEvent) bool {
	if v.surf == nil {
		return false
	}
	ph, mom := ev.ScrollPhase, input.ScrollPhaseNone
	if ev.Momentum {
		ph, mom = input.ScrollPhaseNone, cmp.Or(ev.ScrollPhase, input.ScrollPhaseChanged)
	}
	now := cmp.Or(ev.Timestamp, v.Now())
	for cur := start; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if sn := v.scrolls[cur]; sn != nil {
			chX, chY := ensureScrollChannels(v, cur, sn)
			deltas := [2]float32{float32(ev.DX), float32(ev.DY)}
			applied := false
			for a, ch := range [2]rt.ChannelID{chX, chY} {
				if ch.Valid() && (deltas[a] != 0 || ph != input.ScrollPhaseNone || mom != input.ScrollPhaseNone) && v.surf.ApplyWheelEvent(ch, deltas[a], ev.Precise, ph, mom, now) {
					applied = true
				}
			}
			if applied {
				v.surf.RequestWake()
				return true
			}
		}
		if cur == stopAfter || v.isPortalNode(cur) {
			break
		}
	}
	return false
}

func keyMayProduceTextInput(ev input.SurfaceEvent) bool {
	if ev.Text != "" {
		return true
	}
	if ev.Mods&(input.ModCtrl|input.ModSuper) != 0 {
		return false
	}
	switch ev.Key {
	case input.KeyUnknown, input.KeySpace, input.KeyMinus, input.KeyEqual, input.KeyComma, input.KeyPeriod,
		input.KeySlash, input.KeySemicolon, input.KeyQuote, input.KeyBracketLeft, input.KeyBracketRight, input.KeyBackslash, input.KeyBackquote:
		return true
	}
	return (ev.Key >= input.Key0 && ev.Key <= input.Key9) || (ev.Key >= input.KeyA && ev.Key <= input.KeyZ)
}
