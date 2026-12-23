package ui

import (
	"cmp"
	"image"
	"image/draw"
	"math"
	"slices"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/transfer"
)

var fileListFormats = []transfer.Format{transfer.FileList}

type DragPayload struct {
	Data       transfer.Data
	Local      any
	Operations transfer.Operation
	Preview    image.Image
	HotX, HotY int
	Native     bool
}

type DragEvent struct {
	LocalX, LocalY, WindowX, WindowY float32
	Data                             transfer.Data
	Local                            any
	Formats                          []transfer.Format
	Files                            []string
	Allowed, Effect                  transfer.Operation
}

func (e *DragEvent) HasFormat(fmt transfer.Format) bool {
	return e != nil && slices.Contains(e.Formats, fmt)
}
func (e *DragEvent) Preferred(formats ...transfer.Format) (transfer.Format, bool) {
	if e == nil {
		return "", false
	}
	return transfer.PreferredFormat(e.Formats, formats...)
}

type DragSource struct {
	Threshold   float32
	OnDragStart func(*InputEvent) (DragPayload, bool)
	OnDragEnd   func(transfer.Result)
	Preview     func(*Ctx)
}

type DropTarget struct {
	AcceptFormats []transfer.Format
	OnDragEnter   func(*DragEvent)
	OnDragOver    func(*DragEvent) transfer.Operation
	OnDragLeave   func()
	OnDrop        func(*DragEvent) bool
}

type DragState struct {
	Active           bool
	SourceKey        NodeKey
	WindowX, WindowY float32
	Payload          DragPayload
	Effect           transfer.Operation
}

type pendingDragReq struct {
	armed          bool
	source         liveNode
	startX, startY float64
	downEv         input.SurfaceEvent
}

type activeDragSession struct {
	seq           uint64
	state         DragState
	source, hover liveNode
	formats       []transfer.Format
	onEnd         func(transfer.Result)
	preview       func(*Ctx)
}

func (c *Ctx) ActiveDrag() (DragState, bool) {
	if c == nil {
		return DragState{}, false
	}
	return c.v.ActiveDrag()
}
func (v *Root) ActiveDrag() (DragState, bool) {
	if v == nil {
		return DragState{}, false
	}
	if v.inScopeBuild && v.ctx.curScope != 0 && int(v.ctx.curScope) < len(v.scopes) {
		v.scopes[v.ctx.curScope].readsActiveDrag = true
	}
	if !v.activeDrag.state.Active {
		return DragState{}, false
	}
	return v.activeDrag.state, true
}

func (v *Root) notifyActiveDragReaders(forceRoot bool) {
	if v == nil || v.detached.Load() {
		return
	}
	marked := false
	if forceRoot {
		v.markScopeDirtyFlag(1)
		marked = true
	}
	for i := 1; i < len(v.scopes); i++ {
		if v.scopes[i].alive && v.scopes[i].readsActiveDrag {
			v.markScopeDirtyFlag(scopeID(i))
			marked = true
		}
	}
	if marked {
		v.markBuildDirty()
	}
}
func (v *Root) clearPendingDrag() { v.pendingDrag = pendingDragReq{} }

func (v *Root) armPendingDrag(hitID NodeID, ev input.SurfaceEvent) {
	v.pendingDrag = pendingDragReq{}
	for cur := hitID; ev.Button == 0 && cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if ds, ok := v.dragSources[cur]; ok && ds.OnDragStart != nil {
			v.pendingDrag = pendingDragReq{true, v.liveHandle(cur), ev.X, ev.Y, ev}
			return
		}
		in := v.nodeInteractIf(cur)
		if v.hdr(cur).Flags&nodeFlagTextInput != 0 || (in != nil && (in.onClick != nil || in.onPointerDown != nil ||
			(in.hasInput && (in.input.OnClick != nil || in.input.OnPointerDown != nil || in.input.OnPointerUp != nil)))) {
			return
		}
		if v.isModalPortalNode(cur) {
			break
		}
	}
}

func (v *Root) maybeStartDragOnMove(ev input.SurfaceEvent, dropHits []rt.DropHit) bool {
	if !v.pendingDrag.armed || v.activeDrag.state.Active {
		return false
	}
	srcID := v.liveID(v.pendingDrag.source)
	ds, ok := v.dragSources[srcID]
	if srcID == 0 || !ok || ds.OnDragStart == nil {
		v.clearPendingDrag()
		return false
	}
	thresh := cmp.Or(max(float64(ds.Threshold), 0), input.TouchSlop)
	if math.Hypot(ev.X-v.pendingDrag.startX, ev.Y-v.pendingDrag.startY) < thresh {
		return false
	}
	ie, slot := v.borrowInputEvent()
	v.fillInputEventBase(ie, v.pendingDrag.downEv, srcID)
	ie.Phase, ie.currentID, ie.Current = PhaseTarget, srcID, nodeKeySafe(v, srcID)
	ie.LocalX, ie.LocalY = v.nodeLocalCoords(srcID, float32(v.pendingDrag.startX), float32(v.pendingDrag.startY))
	v.pendingDrag = pendingDragReq{}
	payload, started := ds.OnDragStart(ie)
	v.releaseInputEvent(slot)
	if !started {
		return false
	}
	payload.Operations = cmp.Or(payload.Operations, transfer.Copy)
	v.dragSeq++
	seq := v.dragSeq
	v.activeDrag = activeDragSession{seq: seq, source: v.liveHandle(srcID), formats: payload.Data.Formats(), onEnd: ds.OnDragEnd, preview: ds.Preview, state: DragState{true, nodeKeySafe(v, srcID), float32(ev.X), float32(ev.Y), payload, 0}}
	v.setCapturedNode(srcID)
	if payload.Native {
		previewPix, previewW, previewH := dragPreviewBGRA(payload.Preview)
		req := input.DragRequest{
			Data: payload.Data, Operations: payload.Operations, X: ev.X, Y: ev.Y,
			Preview: previewPix, Width: previewW, Height: previewH, HotX: payload.HotX, HotY: payload.HotY,
			Done: func(res transfer.Result) {
				v.Post(func() {
					if v.activeDrag.state.Active && v.activeDrag.seq == seq {
						v.endActiveDrag(res, false)
					}
				})
			},
		}
		v.eachSurface(func(s any) {
			if sd, ok := s.(interface{ StartDataDrag(input.DragRequest) }); ok {
				sd.StartDataDrag(req)
			}
		})
	} else {
		if v.surf != nil {
			v.surf.SetInternalDragActive(true)
			if ds.Preview != nil {
				tx, ty := float32(ev.X)-float32(payload.HotX), float32(ev.Y)-float32(payload.HotY)
				if !v.dragChX.Valid() {
					v.dragChX = v.surf.CreateChannel(rt.ChanConst, tx)
					v.dragChY = v.surf.CreateChannel(rt.ChanConst, ty)
				} else {
					v.surf.SetChannel(v.dragChX, tx)
					v.surf.SetChannel(v.dragChY, ty)
				}
				v.notifyActiveDragReaders(true)
			} else {
				v.notifyActiveDragReaders(false)
			}
		} else {
			v.notifyActiveDragReaders(false)
		}
		v.stepInternalDrag(ev, false, dropHits)
	}
	if payload.Native {
		v.notifyActiveDragReaders(false)
	}
	return true
}

func (v *Root) isDropTargetEligible(id NodeID) bool {
	return id != 0 && v.nodeAlive(id) &&
		v.isNodeVisibleInTree(id) &&
		!v.hasExitingAncestor(id) &&
		!v.isNodeDisabled(id) &&
		!v.hasPassThroughSubtreeAncestor(id)
}

func (v *Root) dropTargetAcceptsNode(id NodeID, formats []transfer.Format, isLocal bool, topModal *portalEntry) bool {
	if !v.isDropTargetEligible(id) {
		return false
	}
	if topModal != nil && !v.isDescendantOrEqual(id, topModal.node) && !v.isInModalExemptPortal(id) {
		return false
	}
	dt, ok := v.dropTargets[id]
	if !ok {
		return false
	}
	if len(dt.AcceptFormats) == 0 {
		return isLocal || len(formats) > 0
	}
	if len(formats) == 0 {
		return isLocal
	}
	_, okFmt := transfer.PreferredFormat(formats, dt.AcceptFormats...)
	return okFmt
}

func (v *Root) findMatchingDropTarget(wx, wy float32, formats []transfer.Format, isLocal bool, l1Hits []rt.DropHit) (NodeID, float32, float32) {
	topModal := v.topModalPortal()
	for _, dh := range l1Hits {
		if id := v.resolveLiveNode(dh.NodeID, dh.Gen); v.dropTargetAcceptsNode(id, formats, isLocal, topModal) {
			return id, dh.LocalX, dh.LocalY
		}
	}
	if v.surf != nil {
		var tmp [4]rt.DropHit
		for _, dh := range v.surf.QueryDropTargets(float64(wx), float64(wy), formats, isLocal, tmp[:0]) {
			if id := v.resolveLiveNode(dh.NodeID, dh.Gen); v.dropTargetAcceptsNode(id, formats, isLocal, topModal) {
				return id, dh.LocalX, dh.LocalY
			}
		}
	}
	return 0, 0, 0
}

func (v *Root) callDragLeave(target liveNode) {
	id := v.liveID(target)
	if id == 0 {
		return
	}
	if dt, ok := v.dropTargets[id]; ok && dt.OnDragLeave != nil {
		dt.OnDragLeave()
	}
}

func (v *Root) negotiateDrop(hoverNode *liveNode, next NodeID, de *DragEvent, isDrop bool) (transfer.Operation, bool) {
	prevHover := *hoverNode
	nextLive := v.liveHandle(next)
	if !nextLive.valid() {
		v.callDragLeave(prevHover)
		*hoverNode = liveNode{}
		return transfer.None, false
	}
	dt := v.dropTargets[next]
	if prevHover != nextLive {
		v.callDragLeave(prevHover)
		if !isDrop {
			*hoverNode = nextLive
			if dt.OnDragEnter != nil {
				dt.OnDragEnter(de)
			}
		}
	}
	eff := de.Allowed
	if dt.OnDragOver != nil {
		eff = dt.OnDragOver(de)
	}
	if !isDrop {
		return eff, eff != transfer.None
	}
	*hoverNode = liveNode{}
	if de.Effect = eff; (dt.OnDragOver != nil && eff == transfer.None) || (dt.OnDrop != nil && !dt.OnDrop(de)) {
		v.callDragLeave(nextLive)
		return transfer.None, false
	}
	if de.Effect == transfer.None {
		de.Effect = de.Allowed
	}
	return de.Effect, true
}

func (v *Root) stepInternalDrag(ev input.SurfaceEvent, isDrop bool, dropHits []rt.DropHit) {
	if !v.activeDrag.state.Active || v.activeDrag.state.Payload.Native {
		return
	}
	wx, wy, p := float32(ev.X), float32(ev.Y), &v.activeDrag.state.Payload
	next, lx, ly := v.findMatchingDropTarget(wx, wy, v.activeDrag.formats, p.Local != nil, dropHits)
	if next == 0 {
		lx, ly = 0, 0
	}
	nextLive := v.liveHandle(next)
	de := DragEvent{lx, ly, wx, wy, p.Data, p.Local, v.activeDrag.formats, nil, p.Operations.Allowed(), 0}
	if !isDrop || wx != v.activeDrag.state.WindowX || wy != v.activeDrag.state.WindowY || nextLive != v.activeDrag.hover {
		v.activeDrag.state.WindowX, v.activeDrag.state.WindowY = wx, wy
		if v.activeDrag.preview != nil && v.surf != nil && v.dragChX.Valid() {
			v.surf.SetChannel(v.dragChX, wx-float32(p.HotX))
			v.surf.SetChannel(v.dragChY, wy-float32(p.HotY))
		}
		v.activeDrag.state.Effect, _ = v.negotiateDrop(&v.activeDrag.hover, next, &de, false)
	}
	if isDrop {
		eff, _ := v.negotiateDrop(&v.activeDrag.hover, v.liveID(v.activeDrag.hover), &de, true)
		v.endActiveDrag(transfer.Result{Operation: eff}, false)
	} else if v.surf != nil && v.dragInAutoScrollZone() {
		v.surf.RequestPacedFrame()
	}
}

func (v *Root) dragGhostFloat(c *Ctx, ch rt.ChannelID, val float32) Channel {
	if c == nil || !ch.Valid() {
		return Channel{val: val}
	}
	return Channel{val: val, handle: c.allocFloatExpr(floatExpr{kind: floatExprChannel, ch: ch, val: val}), ch: ch}
}

func (v *Root) renderDragPreviewPortal(c *Ctx) {
	if v == nil || !v.activeDrag.state.Active || v.activeDrag.state.Payload.Native || v.activeDrag.preview == nil {
		return
	}
	p := v.activeDrag.state.Payload
	tx, ty := v.activeDrag.state.WindowX-float32(p.HotX), v.activeDrag.state.WindowY-float32(p.HotY)
	h := Box(c).Absolute().Portal(PortalOpts{ZOrder: 1000000}).Pos(0, 0).PassThroughSubtree()
	h.Bind().TranslateX(v.dragGhostFloat(c, v.dragChX, tx)).TranslateY(v.dragGhostFloat(c, v.dragChY, ty))
	h.Body(func() { v.activeDrag.preview(c) })
}

func dragEdgeDelta(pos, start, size, dtSec float32) float32 {
	if size <= 0 {
		return 0
	}
	zone := min(float32(40), size*0.25)
	if zone <= 0 {
		return 0
	}
	if d := pos - start; d < zone {
		t := 1 - max(d, 0)/zone
		return -600 * t * t * dtSec
	}
	if d := (start + size) - pos; d < zone {
		t := 1 - max(d, 0)/zone
		return 600 * t * t * dtSec
	}
	return 0
}

func (v *Root) stepDragAutoScroll(dt time.Duration, apply bool) bool {
	if v == nil || !v.activeDrag.state.Active || v.activeDrag.state.Payload.Native || v.surf == nil || len(v.scrolls) == 0 {
		return false
	}
	dtSec := float32(dt.Seconds())
	if dtSec <= 0 {
		dtSec = 1.0 / 60.0
	}
	wx, wy, topModal, bank := v.activeDrag.state.WindowX, v.activeDrag.state.WindowY, v.topModalPortal(), v.surf.ChannelBank()
	bestDepth, doX, doY := -1, false, false
	var bestChX, bestChY rt.ChannelID
	var bestNX, bestNY float32
	axisStep := func(ch rt.ChannelID, pos, start, size, content float32) (float32, bool) {
		if !ch.Valid() {
			return 0, false
		}
		if d := dragEdgeDelta(pos, start, size, dtSec); d != 0 {
			cur, _ := bank.Value(ch)
			if nx := min(max(cur+d, 0), max(content-size, 0)); nx != cur {
				return nx, true
			}
		}
		return 0, false
	}
	for id, sn := range v.scrolls {
		if sn == nil || !v.nodeAlive(id) || !v.isNodeVisibleInTree(id) ||
			(topModal != nil && !v.isDescendantOrEqual(id, topModal.node) && !v.isInModalExemptPortal(id)) {
			continue
		}
		b := v.box(id)
		r := geom.RectF{X: float64(b.AbsX), Y: float64(b.AbsY), W: float64(b.Rect[2]), H: float64(b.Rect[3])}
		if pr, ok := v.surf.ProjectNodeRect(uint64(id), v.hdr(id).Gen, geom.RectF{W: float64(b.Rect[2]), H: float64(b.Rect[3])}); ok {
			r = pr
		}
		if wx < float32(r.X) || wx > float32(r.X+r.W) || wy < float32(r.Y) || wy > float32(r.Y+r.H) {
			continue
		}
		nx, canX := axisStep(sn.chX, wx, float32(r.X), float32(r.W), b.ContentW)
		ny, canY := axisStep(sn.chY, wy, float32(r.Y), float32(r.H), b.ContentH)
		if !canX && !canY {
			continue
		}
		depth := 0
		for cur := v.hdr(id).Parent; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
			depth++
		}
		if depth > bestDepth {
			bestDepth, bestChX, bestChY, bestNX, bestNY, doX, doY = depth, sn.chX, sn.chY, nx, ny, canX, canY
		}
	}
	if bestDepth < 0 {
		return false
	}
	if apply {
		if doX {
			v.surf.SetChannel(bestChX, bestNX)
		}
		if doY {
			v.surf.SetChannel(bestChY, bestNY)
		}
	}
	return true
}

func (v *Root) dragInAutoScrollZone() bool { return v.stepDragAutoScroll(16*time.Millisecond, false) }

func (v *Root) cancelActiveDrag(escaped bool) {
	v.clearPendingDrag()
	v.endActiveDrag(transfer.Result{Operation: transfer.None, Canceled: true, Escaped: escaped}, true)
}

func (v *Root) endActiveDrag(res transfer.Result, cancelNative bool) {
	if !v.activeDrag.state.Active {
		return
	}
	if v.surf != nil {
		v.surf.SetInternalDragActive(false)
	}
	if cancelNative && v.activeDrag.state.Payload.Native {
		v.eachSurface(func(s any) {
			if cd, ok := s.(interface{ CancelDataDrag() }); ok {
				cd.CancelDataDrag()
			}
		})
	}
	if res.Canceled {
		v.callDragLeave(v.activeDrag.hover)
	}
	onEnd, hadPreview := v.activeDrag.onEnd, v.activeDrag.preview != nil
	v.activeDrag = activeDragSession{}
	v.setCapturedNode(0)
	v.notifyActiveDragReaders(hadPreview)
	if onEnd != nil {
		onEnd(res)
	}
}

func (v *Root) handleExternalDragEvent(ev input.SurfaceEvent, dropHits []rt.DropHit) input.EventOutcome {
	if ev.Kind == input.DataDragLeave || ev.Kind == input.FileDragLeave {
		if v.osDropTarget.valid() {
			_, _ = v.negotiateDrop(&v.osDropTarget, 0, nil, false)
			return input.OutcomeHandled
		}
		return input.OutcomeIgnored
	}
	isDrop, isData := ev.Kind == input.DataDrop || ev.Kind == input.FileDrop, ev.Kind == input.DataDragOver || ev.Kind == input.DataDrop
	formats, isLocal := fileListFormats, false
	if isData {
		if ev.Drag == nil {
			return input.OutcomeIgnored
		}
		formats, isLocal = ev.Drag.Offer.Formats, ev.Drag.Local != nil || ev.Drag.Session != ""
		if len(formats) == 0 {
			formats = ev.Drag.Formats
		}
		if ev.Drag.HasFiles && len(formats) == 0 {
			formats = fileListFormats
		}
	}
	wx, wy := float32(ev.X), float32(ev.Y)
	target, lx, ly := v.findMatchingDropTarget(wx, wy, formats, isLocal, dropHits)
	if target == 0 {
		lx, ly = 0, 0
	}
	de := DragEvent{lx, ly, wx, wy, transfer.Data{}, nil, formats, ev.Files, transfer.Copy, 0}
	if isData {
		de.Data, de.Local = ev.Drag.Data, ev.Drag.Local
		if op := ev.Drag.Offer.Operations.Allowed(); op != 0 {
			de.Allowed = op
		}
	}
	eff, ok := v.negotiateDrop(&v.osDropTarget, target, &de, isDrop)
	if isData {
		ev.Drag.Operation, ev.Drag.Resolved = eff, true
		if target == 0 || !ok {
			ev.Drag.Formats = nil
			return input.OutcomeIgnored
		}
		return input.OutcomeHandled
	}
	if ok {
		return input.OutcomeHandled
	}
	return input.OutcomeIgnored
}

func dragPreviewBGRA(img image.Image) ([]byte, int, int) {
	if img == nil {
		return nil, 0, 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return nil, 0, 0
	}
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	for i := 0; i < len(rgba.Pix); i += 4 {
		rgba.Pix[i], rgba.Pix[i+2] = rgba.Pix[i+2], rgba.Pix[i]
	}
	return rgba.Pix, w, h
}

func (v *Root) syncDropFormats() {
	if v.surf == nil {
		return
	}
	var fmts []transfer.Format
	for id, dt := range v.dropTargets {
		if v.isDropTargetEligible(id) {
			for _, f := range dt.AcceptFormats {
				if !slices.Contains(fmts, f) {
					fmts = append(fmts, f)
				}
			}
		}
	}
	slices.Sort(fmts)
	if !slices.Equal(v.lastDropFormats, fmts) {
		v.lastDropFormats = append(v.lastDropFormats[:0], fmts...)
		fmtsCopy := append([]transfer.Format(nil), v.lastDropFormats...)
		v.eachSurface(func(s any) {
			if df, ok := s.(interface{ SetDropFormats([]transfer.Format) }); ok {
				df.SetDropFormats(fmtsCopy)
			}
		})
	}
}
