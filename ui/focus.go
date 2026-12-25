package ui

import (
	"cmp"
	"math/bits"
	"slices"

	"ekesti.dev/etch/internal/rt/hit"
)

type FocusNode struct {
	TabIndex                                       int
	Disabled, Trap, RestoreFocus, CaptureShortcuts bool
	OnFocus                                        func(visible bool)
	OnBlur                                         func()
}

type focusTrapEntry struct {
	trap, restore            liveNode
	restoreKey               NodeKey
	restoreVis, restoreFocus bool
}

type pendingFocusReq struct {
	key     NodeKey
	ref     *Ref
	opts    FocusOpts
	blur    bool
	pending bool
}

func (v *Root) isDescendantOrEqual(child, ancestor NodeID) bool {
	for cur := child; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		if cur == ancestor {
			return true
		}
	}
	return false
}

func (v *Root) isLogicalDescendantOrEqual(child, ancestor NodeID) bool {
	cur := child
	for hops := 0; cur != 0 && int(cur) < v.nodeLen() && hops < 64; hops++ {
		if cur == ancestor {
			return true
		}
		if v.isPortalNode(cur) {
			if anchor := v.portals[cur].AnchorRef; anchor != nil {
				if aid := anchor.nodeID(); aid != 0 && aid != cur {
					if v.isDescendantOrEqual(cur, ancestor) {
						return true
					}
					cur = aid
					continue
				}
			}
		}
		cur = v.hdr(cur).Parent
	}
	return false
}

type pendingFocusRefSub struct {
	ref    *Ref
	scope  scopeID
	bound  liveNode
	within bool
}

func appendScopeIDUnique(list []scopeID, sc scopeID) []scopeID {
	if slices.Contains(list, sc) {
		return list
	}
	return append(list, sc)
}

func removeScopeID(list []scopeID, sc scopeID) []scopeID {
	if idx := slices.Index(list, sc); idx >= 0 {
		last := len(list) - 1
		list[idx] = list[last]
		return list[:last]
	}
	return list
}

func (v *Root) recordRefFocusRead(c *Ctx, r *Ref, id NodeID, within bool) {
	if v == nil || c == nil || !v.inScopeBuild || c.curScope == 0 || int(c.curScope) >= len(v.scopes) {
		return
	}
	var bound liveNode
	if id != 0 {
		v.subscribeScopeFocusNode(c.curScope, id, within)
		bound = v.liveHandle(id)
	}
	if r != nil {
		for i := range c.pendingFocusRefs {
			p := &c.pendingFocusRefs[i]
			if p.ref == r && p.scope == c.curScope && p.within == within {
				p.bound = bound
				return
			}
		}
		c.pendingFocusRefs = append(c.pendingFocusRefs, pendingFocusRefSub{ref: r, scope: c.curScope, bound: bound, within: within})
	}
}

func (v *Root) resolvePendingRefFocusSubs(c *Ctx, r *Ref, id NodeID) {
	if v == nil || c == nil || r == nil || id == 0 || len(c.pendingFocusRefs) == 0 {
		return
	}
	cur := v.liveHandle(id)
	out := c.pendingFocusRefs[:0]
	for _, p := range c.pendingFocusRefs {
		if p.ref == r {
			if p.bound != cur && int(p.scope) < len(v.scopes) && v.scopes[p.scope].alive {
				v.subscribeScopeFocusNode(p.scope, id, p.within)
			}
		} else {
			out = append(out, p)
		}
	}
	if len(out) < len(c.pendingFocusRefs) {
		clear(c.pendingFocusRefs[len(out):])
	}
	c.pendingFocusRefs = out
}

func (v *Root) insertFocusReader(sc scopeID, id NodeID, within bool) {
	if within {
		if v.focusWithinReaders == nil {
			v.focusWithinReaders = make(map[NodeID][]scopeID, 8)
		}
		v.focusWithinReaders[id] = appendScopeIDUnique(v.focusWithinReaders[id], sc)
	} else {
		if v.focusReaders == nil {
			v.focusReaders = make(map[NodeID][]scopeID, 8)
		}
		v.focusReaders[id] = appendScopeIDUnique(v.focusReaders[id], sc)
	}
}

func (v *Root) subscribeScopeFocusNode(sc scopeID, id NodeID, within bool) {
	cur := v.liveHandle(id)
	if !cur.valid() {
		return
	}
	ss := &v.scopes[sc]
	for i := range ss.focusSubs {
		e := &ss.focusSubs[i]
		if !e.global && e.node.id == cur.id && e.within == within {
			e.used = true
			if e.node.gen == cur.gen {
				return
			}
			e.node.gen = cur.gen
			v.insertFocusReader(sc, cur.id, within)
			return
		}
	}
	ss.focusSubs = append(ss.focusSubs, focusSubEntry{node: cur, within: within, used: true})
	v.insertFocusReader(sc, cur.id, within)
}

func (v *Root) recordGlobalFocusRead() {
	if v == nil || !v.inScopeBuild || v.ctx.curScope == 0 || int(v.ctx.curScope) >= len(v.scopes) {
		return
	}
	sc := v.ctx.curScope
	ss := &v.scopes[sc]
	for i := range ss.focusSubs {
		if ss.focusSubs[i].global {
			ss.focusSubs[i].used = true
			return
		}
	}
	ss.focusSubs = append(ss.focusSubs, focusSubEntry{global: true, used: true})
	v.globalFocusReaders = appendScopeIDUnique(v.globalFocusReaders, sc)
}

func (v *Root) detachFocusSub(sc scopeID, e focusSubEntry) {
	if e.global {
		v.globalFocusReaders = removeScopeID(v.globalFocusReaders, sc)
		return
	}
	if !v.isLive(e.node) {
		return
	}
	var m map[NodeID][]scopeID
	if e.within {
		m = v.focusWithinReaders
	} else {
		m = v.focusReaders
	}
	if m == nil {
		return
	}
	if list, ok := m[e.node.id]; ok {
		list = removeScopeID(list, sc)
		if len(list) == 0 {
			delete(m, e.node.id)
		} else {
			m[e.node.id] = list
		}
	}
}

func (v *Root) detachAllScopeFocusSubs(sc scopeID) {
	if v == nil || sc == 0 || int(sc) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[sc]
	for i := range ss.focusSubs {
		v.detachFocusSub(sc, ss.focusSubs[i])
	}
	ss.focusSubs = ss.focusSubs[:0]
}

func (v *Root) markFocusReadersDirty(list []scopeID) bool {
	marked := false
	for _, sc := range list {
		if sc != 0 && int(sc) < len(v.scopes) && v.scopes[sc].alive && !v.scopes[sc].unmounting {
			v.markScopeDirtyFlag(sc)
			marked = true
		}
	}
	return marked
}

func (v *Root) markFocusWithinChainDirty(id NodeID) bool {
	if id == 0 || len(v.focusWithinReaders) == 0 {
		return false
	}
	marked := false
	cur := id
	for hops := 0; cur != 0 && int(cur) < v.nodeLen() && hops < 64; hops++ {
		if list := v.focusWithinReaders[cur]; len(list) > 0 {
			if v.markFocusReadersDirty(list) {
				marked = true
			}
		}
		if v.isPortalNode(cur) {
			if anchor := v.portals[cur].AnchorRef; anchor != nil {
				if aid := anchor.nodeID(); aid != 0 && aid != cur {
					// Also walk physical ancestors of the portal node.
					for p := v.hdr(cur).Parent; p != 0 && int(p) < v.nodeLen(); p = v.hdr(p).Parent {
						if list := v.focusWithinReaders[p]; len(list) > 0 {
							if v.markFocusReadersDirty(list) {
								marked = true
							}
						}
					}
					cur = aid
					continue
				}
			}
		}
		cur = v.hdr(cur).Parent
	}
	return marked
}

func (v *Root) notifyFocusTransition(oldID, newID NodeID) {
	if v == nil || v.detached.Load() {
		return
	}
	marked := false
	if oldID != 0 {
		if list := v.focusReaders[oldID]; len(list) > 0 && v.markFocusReadersDirty(list) {
			marked = true
		}
		if v.markFocusWithinChainDirty(oldID) {
			marked = true
		}
	}
	if newID != 0 && newID != oldID {
		if list := v.focusReaders[newID]; len(list) > 0 && v.markFocusReadersDirty(list) {
			marked = true
		}
		if v.markFocusWithinChainDirty(newID) {
			marked = true
		}
	}
	if len(v.globalFocusReaders) > 0 && v.markFocusReadersDirty(v.globalFocusReaders) {
		marked = true
	}
	if marked {
		v.markBuildDirty()
	}
}

func (v *Root) cleanupNodeFocusReaders(id NodeID) {
	if v == nil || id == 0 {
		return
	}
	if v.focused == v.liveHandle(id) {
		v.notifyFocusTransition(id, 0)
	}
	marked := false
	if len(v.focusReaders) > 0 {
		if list := v.focusReaders[id]; len(list) > 0 && v.markFocusReadersDirty(list) {
			marked = true
		}
		delete(v.focusReaders, id)
	}
	if len(v.focusWithinReaders) > 0 {
		if list := v.focusWithinReaders[id]; len(list) > 0 && v.markFocusReadersDirty(list) {
			marked = true
		}
		delete(v.focusWithinReaders, id)
	}
	if marked && !v.detached.Load() {
		v.markBuildDirty()
	}
}

func (v *Root) selfFocusSpec(id NodeID) (focusable bool, tabIndex int) {
	if v == nil || !v.nodeAlive(id) {
		return false, 0
	}
	hdr := v.hdr(id)
	if hdr.Flags&nodeFlagDisabled != 0 {
		return false, 0
	}
	if hdr.SparseMask&sparseNativeView != 0 {
		if nv := v.nativeViews[id]; nv != nil && (nv.handle == nil || nv.handle.IsDestroyed()) {
			return false, 0
		}
	}
	focusable = hdr.HitFlags&uint16(hit.FlagFocusable) != 0 ||
		(hdr.Flags&nodeFlagTextInput != 0 && (v.textInputs[id].Client != nil || v.textInputs[id].NoInputMethod))
	if in := v.nodeInteractIf(id); in != nil {
		if in.hasFocusNode && in.focusNode.Disabled {
			return false, 0
		}
		if focusable || in.hasFocusNode || in.hasTabIndex || in.onFocus != nil || in.onBlur != nil {
			focusable = true
			if in.hasTabIndex {
				tabIndex = in.tabIndex
			} else if in.hasFocusNode {
				tabIndex = in.focusNode.TabIndex
			}
		} else {
			focusable = false
		}
	}
	return focusable, tabIndex
}

func (v *Root) isNodeFocusable(id NodeID) bool {
	if v == nil || !v.isNodeVisibleInTree(id) || v.hasExitingAncestor(id) {
		return false
	}
	ok, _ := v.selfFocusSpec(id)
	return ok
}

func (v *Root) nodeTabIndex(id NodeID) int {
	_, ti := v.selfFocusSpec(id)
	return ti
}

func (v *Root) nodeShowsFocus(id NodeID) bool {
	_, hasTI := v.textInputs[id]
	return id != 0 && v.focused == v.liveHandle(id) && (v.focusVisible || hasTI)
}

func (v *Root) resolveNodeKey(key NodeKey) NodeID {
	for i := 1; v != nil && key != 0 && i < v.nodeLen(); i++ {
		if id := NodeID(i); v.hdr(id).isAlive() && v.hdr(id).Key == key {
			return id
		}
	}
	return 0
}

func (v *Root) focusKey(key NodeKey, opts ...FocusOpts) {
	var o FocusOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if v != nil && !v.detached.Load() && key != 0 {
		v.setFocusedNode(v.resolveNodeKey(key), o, !o.Quiet)
	}
}
func (c *Ctx) Blur() {
	if c != nil {
		c.v.Blur()
	}
}
func (v *Root) Blur() {
	if v == nil || v.detached.Load() {
		return
	}
	if len(v.ctx.buildFrames) > 0 {
		v.pendingFocus = pendingFocusReq{blur: true, pending: true}
		v.markLayoutDirty()
		return
	}
	v.setFocusedNode(0, FocusOpts{Quiet: true, PreventScroll: true}, false)
}
func (v *Root) FocusedKey() (NodeKey, bool) {
	v.recordGlobalFocusRead()
	fid := v.focusedID()
	return nodeKeySafe(v, fid), fid != 0 && v.isNodeFocusable(fid)
}
func (c *Ctx) FocusTakesText() bool { return c != nil && c.v.FocusTakesText() }
func (v *Root) FocusTakesText() bool {
	v.recordGlobalFocusRead()
	fid := v.focusedID()
	if fid == 0 || !v.isNodeFocusable(fid) {
		return false
	}
	opts, ok := v.textInputs[fid]
	return ok && (opts.Client != nil || opts.NoInputMethod)
}

func (v *Root) flushPendingFocus() {
	if !v.pendingFocus.pending {
		return
	}
	req := v.pendingFocus
	v.pendingFocus = pendingFocusReq{}
	if req.blur {
		if req.ref != nil {
			if id := req.ref.nodeID(); id != 0 && v.focusedID() == id {
				v.setFocusedNode(0, FocusOpts{Quiet: true, PreventScroll: true}, false)
			}
			return
		}
		v.setFocusedNode(0, FocusOpts{Quiet: true, PreventScroll: true}, false)
		return
	}
	if req.ref != nil {
		if id := req.ref.nodeID(); id != 0 && v.isNodeFocusable(id) {
			v.setFocusedNode(id, req.opts, !req.opts.Quiet)
		}
		return
	}
	v.focusKey(req.key, req.opts)
}

type focusTransferMode uint8

const (
	focusTransferDirect focusTransferMode = iota
	focusTransferTabFwd
	focusTransferTabBack
	focusTransferPassive
)

func (v *Root) setFocusedNode(next NodeID, opts FocusOpts, visible bool) bool {
	return v.setFocusedNodeWithMode(next, opts, visible, focusTransferDirect)
}

func (v *Root) setFocusedNodeWithMode(next NodeID, opts FocusOpts, visible bool, mode focusTransferMode) bool {
	v.syncTrapStack(false)
	if next != 0 {
		v.realizeDeferredAncestors(next)
	}
	if next != 0 && !v.isNodeFocusable(next) {
		return false
	}
	prev, prevVis := v.focused, v.focusVisible
	nextLive := v.liveHandle(next)
	_, nextEV := v.nativeViewForNode(next)
	if prev == nextLive && (next == 0 || prevVis == visible) {
		if next != 0 && !opts.PreventScroll {
			v.execScrollIntoViewID(next, ScrollIntoOpts{Margin: EdgeAll(8)})
		}
		if nextEV != nil && mode != focusTransferPassive {
			switch mode {
			case focusTransferTabFwd:
				nextEV.TabInto(false)
			case focusTransferTabBack:
				nextEV.TabInto(true)
			default:
				nextEV.Focus()
			}
			return true
		}
		return false
	}
	prevAlive := v.isLive(prev)
	var prevEV interface{ Blur() }
	if prevAlive && prev != nextLive {
		_, prevEV = v.nativeViewForNode(prev.id)
	}
	v.focused, v.focusVisible = nextLive, next != 0 && visible
	if prev != nextLive {
		v.suppressNextTextInput = false
		v.hasSuppressTextInputAt = false
	}
	var prevNotifyID NodeID
	if prevAlive {
		prevNotifyID = prev.id
	}
	v.notifyFocusTransition(prevNotifyID, next)
	if v.surf != nil {
		v.surf.SetFocusState(uint64(nextLive.id), nextLive.gen, v.focusVisible)
	}
	if prevEV != nil && nextEV == nil {
		prevEV.Blur()
	}
	if prevAlive && prev != nextLive {
		if in := v.nodeInteractIf(prev.id); in != nil {
			for _, fn := range [2]func(){in.focusNode.OnBlur, in.onBlur} {
				if fn != nil {
					fn()
					if v.focused != nextLive {
						return true
					}
				}
			}
		}
	}
	if next != 0 && v.focused == nextLive {
		if in := v.nodeInteractIf(next); in != nil {
			for _, fn := range [2]func(bool){in.focusNode.OnFocus, in.onFocus} {
				if fn != nil && v.focused == nextLive {
					fn(v.focusVisible)
				}
			}
		}
	}
	if nextEV != nil && v.focused == nextLive && mode != focusTransferPassive {
		switch mode {
		case focusTransferTabFwd:
			nextEV.TabInto(false)
		case focusTransferTabBack:
			nextEV.TabInto(true)
		default:
			nextEV.Focus()
		}
	}
	if v.focused == nextLive {
		v.syncAccessFocusToSurface()
	}
	if v.focused == nextLive && next != 0 && !opts.PreventScroll {
		v.execScrollIntoViewID(next, ScrollIntoOpts{Margin: EdgeAll(8)})
	}
	v.syncShortcutCapture()
	v.syncTextInput()
	if v.surf != nil && v.surf.AccessibilityOn() {
		v.surf.RequestWake()
	}
	return true
}

func (v *Root) handlePointerDownFocus(target NodeID) bool {
	for cur := target; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if v.hdr(cur).HitFlags&uint16(hit.FlagPreserveFocus) != 0 {
			return false
		}
		if v.isNodeFocusable(cur) {
			return v.setFocusedNode(cur, FocusOpts{Quiet: true, PreventScroll: true}, false)
		}
		if v.isModalPortalNode(cur) {
			break
		}
	}
	return v.focused.valid() && v.setFocusedNode(0, FocusOpts{Quiet: true, PreventScroll: true}, false)
}

func (v *Root) isTrapNode(id NodeID) (trap, restore bool) {
	if !v.nodeAlive(id) || !v.isNodeVisibleInTree(id) || v.hasExitingAncestor(id) {
		return false, false
	}
	in := v.nodeInteractIf(id)
	if v.hdr(id).Flags&nodeFlagFocusTrap != 0 {
		if in != nil && in.hasFocusNode {
			return true, in.focusNode.RestoreFocus
		}
		return true, true
	}
	if in != nil && in.hasFocusNode && in.focusNode.Trap {
		return true, in.focusNode.RestoreFocus
	}
	return false, false
}

func (v *Root) isTrapLive(n liveNode) (trap, restore bool) {
	if !v.isLive(n) {
		return false, false
	}
	return v.isTrapNode(n.id)
}

func (v *Root) syncTrapStack(allowRestore bool) {
	if !v.hasFocusTraps && len(v.trapStack) == 0 {
		return
	}
	var restoreBuf [4]focusTrapEntry
	restores, kept := restoreBuf[:0], v.trapStack[:0]
	for _, ent := range v.trapStack {
		if ok, restore := v.isTrapLive(ent.trap); ok {
			ent.restoreFocus = restore
			kept = append(kept, ent)
		} else if allowRestore && ent.restoreFocus {
			restores = append(restores, ent)
		}
	}
	v.trapStack = kept
	for i := len(restores) - 1; i >= 0; i-- {
		ent := restores[i]
		if v.isLive(v.focused) && (!v.isLive(ent.trap) || !v.isDescendantOrEqual(v.focused.id, ent.trap.id)) {
			continue
		}
		target := v.liveID(ent.restore)
		if target != 0 && !v.isNodeFocusable(target) {
			target = 0
		}
		if target == 0 && ent.restoreKey != 0 {
			target = v.resolveNodeKey(ent.restoreKey)
		}
		v.setFocusedNode(target, FocusOpts{Quiet: !ent.restoreVis, PreventScroll: true}, ent.restoreVis)
	}
	outTraps := v.focusTrapNodes[:0]
	for _, id := range v.focusTrapNodes {
		if !v.nodeAlive(id) {
			continue
		}
		isTrap, restore := v.isTrapNode(id)
		if !isTrap {
			if v.hdr(id).Flags&nodeFlagFocusTrap != 0 || (v.nodeInteractIf(id) != nil && v.nodeInteractIf(id).focusNode.Trap) {
				outTraps = append(outTraps, id)
			}
			continue
		}
		outTraps = append(outTraps, id)
		trapHandle := v.liveHandle(id)
		if j := slices.IndexFunc(v.trapStack, func(e focusTrapEntry) bool { return e.trap == trapHandle }); j >= 0 {
			v.trapStack[j].restoreFocus = restore
		} else {
			var restoreNode liveNode
			var restoreKey NodeKey
			if v.isLive(v.focused) {
				restoreNode = v.focused
				restoreKey = v.hdr(v.focused.id).Key
			}
			v.trapStack = append(v.trapStack, focusTrapEntry{
				trap:         trapHandle,
				restore:      restoreNode,
				restoreKey:   restoreKey,
				restoreVis:   v.focusVisible,
				restoreFocus: restore,
			})
		}
	}
	v.focusTrapNodes = outTraps
	v.hasFocusTraps = len(outTraps) > 0
}

func (v *Root) activeTrapRoot() NodeID {
	v.syncTrapStack(false)
	var trapRoot NodeID
	for i := len(v.trapStack) - 1; i >= 0; i-- {
		if ok, _ := v.isTrapLive(v.trapStack[i].trap); ok {
			trapRoot = v.trapStack[i].trap.id
			break
		}
	}
	if topModal := v.topModalPortal(); topModal != nil {
		if trapRoot != 0 && v.isDescendantOrEqual(trapRoot, topModal.node) {
			return trapRoot
		}
		return topModal.node
	}
	return cmp.Or(trapRoot, v.rootNode)
}

func (v *Root) handleTabNavigation(reverse bool) bool {
	trapRoot := v.activeTrapRoot()
	nextID := v.focus.nextFocusNode(v, trapRoot, v.focusedID(), reverse)
	if nextID == 0 {
		return false
	}
	mode := focusTransferTabFwd
	if reverse {
		mode = focusTransferTabBack
	}
	return v.setFocusedNodeWithMode(nextID, FocusOpts{}, true, mode)
}

func (v *Root) reconcileFocusState() {
	v.syncTrapStack(true)
	if v.focused.valid() && (!v.isLive(v.focused) || !v.isNodeFocusable(v.focused.id)) {
		v.setFocusedNode(0, FocusOpts{Quiet: true, PreventScroll: true}, false)
		return
	}
	v.syncShortcutCapture()
}

func (v *Root) isShortcutCaptureActive() bool {
	if v == nil || (len(v.shortcutCaptureNodes) == 0 && v.shortcutCapCount == 0) {
		return false
	}
	hasCap := func(in *interactNodeState) bool {
		return in != nil && in.hasFocusNode && in.focusNode.CaptureShortcuts
	}
	for cur := v.focusedID(); cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if v.hdr(cur).Flags&(nodeFlagHidden|nodeFlagCollapsed) == 0 && !v.isNodeDisabled(cur) && !v.hasExitingAncestor(cur) && hasCap(v.nodeInteractIf(cur)) {
			return true
		}
	}
	outCaps := v.shortcutCaptureNodes[:0]
	for _, id := range v.shortcutCaptureNodes {
		if !v.nodeAlive(id) || v.hdr(id).InteractIdx == 0 {
			continue
		}
		if !hasCap(v.interactSlot(v.hdr(id).InteractIdx)) {
			continue
		}
		outCaps = append(outCaps, id)
	}
	v.shortcutCaptureNodes = outCaps
	v.shortcutCapCount = len(outCaps)
	return false
}

func (v *Root) syncShortcutCapture() {
	if v.surf == nil {
		return
	}
	active := v.isShortcutCaptureActive()
	if active == v.lastShortcutCaptureActive {
		return
	}
	v.lastShortcutCaptureActive = active
	v.eachSurface(func(s any) {
		if sc, ok := s.(interface{ SetShortcutCapture(bool) }); ok {
			sc.SetShortcutCapture(active)
		}
	})
}

const (
	focusBlockShift = 6
	focusBlockSize  = 1 << focusBlockShift
)

type focusSeg struct {
	nodeID     NodeID
	childScope scopeID
	tabIndex   int32
}
type focusBlock struct {
	count0, countPos int32
	posMask          uint64
}
type focusTrapSpan struct {
	node             NodeID
	segStart, segEnd uint32
}
type focusScope struct {
	segs             []focusSeg
	blocks           []focusBlock
	traps            []focusTrapSpan
	count0, countPos int32
	parent           scopeID
	parentSegIdx     uint32
	gen              uint32
	dirty, built     bool
}
type focusWalkFrame struct {
	nextChild NodeID
	trapSpan  int32
}
type focusPosEntry struct {
	id       NodeID
	tabIndex int32
	order    uint32
}
type focusOrderIndex struct {
	scopes                   []focusScope
	dirtyScopes              []scopeID
	walkStack                []focusWalkFrame
	posCheckScratch          []focusSeg
	posCache                 []focusPosEntry
	rootNode, cachedTrapRoot NodeID
	posEpoch, cachedPosEpoch uint64
	lastPosIdx               int
	initialized              bool
}

func (f *focusOrderIndex) reset() {
	for i := range f.scopes {
		sc := &f.scopes[i]
		sc.segs, sc.blocks, sc.traps = sc.segs[:0], sc.blocks[:0], sc.traps[:0]
		sc.count0, sc.countPos, sc.parent, sc.parentSegIdx, sc.gen, sc.dirty, sc.built = 0, 0, 0, 0, 0, false, false
	}
	f.dirtyScopes, f.walkStack, f.posCheckScratch, f.posCache = f.dirtyScopes[:0], f.walkStack[:0], f.posCheckScratch[:0], f.posCache[:0]
	f.rootNode, f.posEpoch, f.cachedTrapRoot, f.lastPosIdx, f.initialized = 0, f.posEpoch+1, 0, -1, false
}

func (f *focusOrderIndex) clearScopeSlot(scID scopeID) {
	if scID == 0 || int(scID) >= len(f.scopes) {
		return
	}
	sc := &f.scopes[scID]
	for _, seg := range sc.segs {
		if seg.childScope != 0 && int(seg.childScope) < len(f.scopes) && f.scopes[seg.childScope].parent == scID {
			f.scopes[seg.childScope].parent = 0
			f.scopes[seg.childScope].parentSegIdx = 0
		}
	}
	if sc.countPos > 0 {
		f.posEpoch++
	}
	sc.segs = sc.segs[:0]
	sc.blocks = sc.blocks[:0]
	sc.traps = sc.traps[:0]
	sc.count0, sc.countPos = 0, 0
	sc.parent, sc.parentSegIdx = 0, 0
	sc.gen = 0
	sc.dirty, sc.built = false, false
}
func (f *focusOrderIndex) ensureScope(scID scopeID) {
	if int(scID) >= len(f.scopes) {
		grown := make([]focusScope, max(int(scID)+1, len(f.scopes)*2))
		copy(grown, f.scopes)
		f.scopes = grown
	}
}
func (f *focusOrderIndex) markScopeDirty(scID scopeID) {
	if scID == 0 {
		return
	}
	f.ensureScope(scID)
	if !f.scopes[scID].dirty {
		f.scopes[scID].dirty = true
		f.dirtyScopes = append(f.dirtyScopes, scID)
	}
}
func (v *Root) focusScopeForNode(id NodeID) scopeID {
	if id == 0 || !v.nodeAlive(id) {
		return 0
	}
	hdr := v.hdr(id)
	if sc := hdr.OwnedScope; sc != 0 && int(sc) < len(v.scopes) && v.scopes[sc].alive {
		return sc
	}
	if sc := hdr.Scope; sc != 0 && int(sc) < len(v.scopes) && v.scopes[sc].alive {
		return sc
	}
	for cur := hdr.Parent; cur != 0 && v.nodeAlive(cur); cur = v.hdr(cur).Parent {
		if sc := v.hdr(cur).OwnedScope; sc != 0 && int(sc) < len(v.scopes) && v.scopes[sc].alive {
			return sc
		}
	}
	return 0
}
func (v *Root) markFocusNode(id NodeID) {
	if v != nil && id != 0 && v.focus.initialized && !v.isExtDirtyDeferred(id) {
		v.focus.markScopeDirty(v.focusScopeForNode(id))
	}
}
func (v *Root) markFocusParent(id NodeID, _ bool) { v.markFocusNode(id) }
func (v *Root) focusUnmountNode(id NodeID) {
	if v == nil || id == 0 || !v.focus.initialized {
		return
	}
	f := &v.focus
	if id == f.rootNode {
		f.reset()
		return
	}
	hdr := v.hdr(id)
	if hdr.OwnedScope != 0 && int(hdr.OwnedScope) < len(f.scopes) {
		oldParent := f.scopes[hdr.OwnedScope].parent
		f.clearScopeSlot(hdr.OwnedScope)
		if oldParent != 0 && int(oldParent) < len(v.scopes) && v.scopes[oldParent].alive && !v.scopes[oldParent].unmounting {
			f.markScopeDirty(oldParent)
		}
	}
	if hdr.Scope != 0 {
		if int(hdr.Scope) < len(v.scopes) && v.scopes[hdr.Scope].alive && !v.scopes[hdr.Scope].unmounting {
			f.markScopeDirty(hdr.Scope)
		}
	} else if pSc := v.focusScopeForNode(hdr.Parent); pSc != 0 && !v.scopes[pSc].unmounting {
		f.markScopeDirty(pSc)
	}
}

func (f *focusOrderIndex) segCounts(seg focusSeg) (int32, int32) {
	if seg.nodeID != 0 {
		if seg.tabIndex > 0 {
			return 0, 1
		}
		return 1, 0
	}
	if seg.childScope != 0 {
		cs := &f.scopes[seg.childScope]
		return cs.count0, cs.countPos
	}
	return 0, 0
}

func appendScopePosSegs(sc *focusScope, dst *[]focusSeg) {
	for b, blk := range sc.blocks {
		mask := blk.posMask
		base := b << focusBlockShift
		for mask != 0 {
			j := bits.TrailingZeros64(mask)
			mask &= mask - 1
			*dst = append(*dst, sc.segs[base+j])
		}
	}
}

func sameScopePosSegs(sc *focusScope, prev []focusSeg) bool {
	k := 0
	for b, blk := range sc.blocks {
		mask := blk.posMask
		base := b << focusBlockShift
		for mask != 0 {
			j := bits.TrailingZeros64(mask)
			mask &= mask - 1
			if k >= len(prev) || sc.segs[base+j] != prev[k] {
				return false
			}
			k++
		}
	}
	return k == len(prev)
}

func (f *focusOrderIndex) rebuildScope(v *Root, scID scopeID) {
	if scID == 0 || int(scID) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[scID]
	if !ss.alive || ss.node == 0 || !v.nodeAlive(ss.node) {
		f.scopes[scID].dirty = false
		return
	}
	f.ensureScope(scID)
	sc := &f.scopes[scID]
	old0, oldPos := sc.count0, sc.countPos

	f.posCheckScratch = f.posCheckScratch[:0]
	if oldPos > 0 {
		appendScopePosSegs(sc, &f.posCheckScratch)
	}
	for _, seg := range sc.segs {
		if seg.childScope != 0 && int(seg.childScope) < len(f.scopes) && f.scopes[seg.childScope].parent == scID {
			f.scopes[seg.childScope].parent = 0
			f.scopes[seg.childScope].parentSegIdx = 0
		}
	}
	sc.segs = sc.segs[:0]
	sc.traps = sc.traps[:0]

	root := ss.node
	rh := v.hdr(root)
	if rh.isAlive() && rh.Flags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagExiting) == 0 {
		if ok, ti := v.selfFocusSpec(root); ok && ti >= 0 {
			sc.segs = append(sc.segs, focusSeg{nodeID: root, tabIndex: int32(ti)})
		}
		if rh.FirstChild != 0 {
			f.walkStack = append(f.walkStack[:0], focusWalkFrame{nextChild: rh.FirstChild, trapSpan: -1})
			for len(f.walkStack) > 0 {
				top := &f.walkStack[len(f.walkStack)-1]
				ch := top.nextChild
				if ch == 0 {
					if top.trapSpan >= 0 {
						sc.traps[top.trapSpan].segEnd = uint32(len(sc.segs))
					}
					f.walkStack = f.walkStack[:len(f.walkStack)-1]
					continue
				}
				chHdr := v.hdr(ch)
				top.nextChild = chHdr.NextSibling
				if !chHdr.isAlive() {
					continue
				}
				if chHdr.Kind == nodeScope && chHdr.OwnedScope != 0 && int(chHdr.OwnedScope) < len(v.scopes) && v.scopes[chHdr.OwnedScope].alive {
					chSc := chHdr.OwnedScope
					idx := uint32(len(sc.segs))
					sc.segs = append(sc.segs, focusSeg{childScope: chSc})
					f.ensureScope(chSc)
					sc = &f.scopes[scID]
					cs := &f.scopes[chSc]
					cs.parent = scID
					cs.parentSegIdx = idx
					if !cs.built || cs.gen != v.scopes[chSc].gen {
						f.markScopeDirty(chSc)
					}
					continue
				}
				if chHdr.Flags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagExiting) != 0 {
					continue
				}
				trapSpan := int32(-1)
				if chHdr.Flags&(nodeFlagFocusTrap|nodeFlagPortal) != 0 ||
					(chHdr.InteractIdx != 0 && v.interactSlot(chHdr.InteractIdx).focusNode.Trap) {
					trapSpan = int32(len(sc.traps))
					sc.traps = append(sc.traps, focusTrapSpan{node: ch, segStart: uint32(len(sc.segs))})
				}
				if ok, ti := v.selfFocusSpec(ch); ok && ti >= 0 {
					sc.segs = append(sc.segs, focusSeg{nodeID: ch, tabIndex: int32(ti)})
				}
				if chHdr.FirstChild != 0 {
					f.walkStack = append(f.walkStack, focusWalkFrame{nextChild: chHdr.FirstChild, trapSpan: trapSpan})
				} else if trapSpan >= 0 {
					sc.traps[trapSpan].segEnd = uint32(len(sc.segs))
				}
			}
		}
	}

	nSeg := len(sc.segs)
	nBlk := (nSeg + focusBlockSize - 1) >> focusBlockShift
	if cap(sc.blocks) >= nBlk {
		sc.blocks = sc.blocks[:nBlk]
	} else {
		sc.blocks = make([]focusBlock, nBlk)
	}
	var tot0, totPos int32
	for b := range nBlk {
		start, end := b<<focusBlockShift, min((b+1)<<focusBlockShift, nSeg)
		var b0, bPos int32
		var mask uint64
		for i := start; i < end; i++ {
			s0, sPos := f.segCounts(sc.segs[i])
			b0, bPos = b0+s0, bPos+sPos
			if sPos > 0 {
				mask |= uint64(1) << uint(i-start)
			}
		}
		sc.blocks[b] = focusBlock{count0: b0, countPos: bPos, posMask: mask}
		tot0, totPos = tot0+b0, totPos+bPos
	}
	sc.count0, sc.countPos, sc.gen, sc.built, sc.dirty = tot0, totPos, ss.gen, true, false
	if oldPos != totPos || (totPos > 0 && !sameScopePosSegs(sc, f.posCheckScratch)) {
		f.posEpoch++
	}
	if d0, dPos := tot0-old0, totPos-oldPos; d0 != 0 || dPos != 0 {
		for cur, p, segIdx := scID, sc.parent, sc.parentSegIdx; p != 0; {
			if int(p) >= len(f.scopes) || int(p) >= len(v.scopes) || !v.scopes[p].alive {
				break
			}
			ps := &f.scopes[p]
			if !ps.built || ps.dirty || int(segIdx) >= len(ps.segs) || ps.segs[segIdx].childScope != cur || int(segIdx>>focusBlockShift) >= len(ps.blocks) {
				break
			}
			blk := &ps.blocks[segIdx>>focusBlockShift]
			blk.count0, blk.countPos = blk.count0+d0, blk.countPos+dPos
			bit := uint64(1) << uint(segIdx&(focusBlockSize-1))
			if f.scopes[cur].countPos > 0 {
				blk.posMask |= bit
			} else {
				blk.posMask &^= bit
			}
			ps.count0, ps.countPos = ps.count0+d0, ps.countPos+dPos
			cur, p, segIdx = p, ps.parent, ps.parentSegIdx
		}
	}
}
func (f *focusOrderIndex) sync(v *Root) {
	if v == nil || v.rootNode == 0 || !v.nodeAlive(v.rootNode) {
		if f.initialized {
			f.reset()
		}
		return
	}
	if f.initialized && f.rootNode != v.rootNode {
		f.reset()
	}
	if !f.initialized {
		f.initialized, f.rootNode = true, v.rootNode
		if rootSc := v.hdr(v.rootNode).OwnedScope; rootSc != 0 {
			f.markScopeDirty(rootSc)
		}
	}
	for i := 0; i < len(f.dirtyScopes); i++ {
		if scID := f.dirtyScopes[i]; int(scID) < len(f.scopes) && f.scopes[scID].dirty {
			f.rebuildScope(v, scID)
		}
	}
	f.dirtyScopes = f.dirtyScopes[:0]
}
func (f *focusOrderIndex) scopeSegRangeCounts(sc *focusScope, segStart, segEnd uint32) (c0, cPos int32) {
	if segStart >= segEnd {
		return 0, 0
	}
	if segStart == 0 && segEnd == uint32(len(sc.segs)) {
		return sc.count0, sc.countPos
	}
	for b := segStart >> focusBlockShift; b <= (segEnd-1)>>focusBlockShift; b++ {
		blkStart := b << focusBlockShift
		lo, hi := max(segStart, blkStart), min(segEnd, blkStart+focusBlockSize)
		if lo == blkStart && hi == blkStart+focusBlockSize {
			c0, cPos = c0+sc.blocks[b].count0, cPos+sc.blocks[b].countPos
			continue
		}
		for i := lo; i < hi; i++ {
			s0, sPos := f.segCounts(sc.segs[i])
			c0, cPos = c0+s0, cPos+sPos
		}
	}
	return c0, cPos
}

func (f *focusOrderIndex) rank0InRange(v *Root, focused NodeID, trapSc scopeID, trapStart, trapEnd uint32) (int, bool) {
	curSc := v.focusScopeForNode(focused)
	if curSc == 0 || int(curSc) >= len(f.scopes) || !f.scopes[curSc].built {
		return 0, false
	}
	sc := &f.scopes[curSc]
	lo, hi := uint32(0), uint32(len(sc.segs))
	if curSc == trapSc {
		lo, hi = trapStart, trapEnd
	}
	segIdx := hi
	for i := lo; i < hi; i++ {
		if sc.segs[i].nodeID == focused {
			segIdx = i
			break
		}
	}
	if segIdx == hi {
		return 0, false
	}
	r0, _ := f.scopeSegRangeCounts(sc, lo, segIdx)
	for curSc != trapSc {
		cs := &f.scopes[curSc]
		p := cs.parent
		if p == 0 {
			return 0, false
		}
		pIdx := cs.parentSegIdx
		pLo := uint32(0)
		if p == trapSc {
			if pIdx < trapStart || pIdx >= trapEnd {
				return 0, false
			}
			pLo = trapStart
		}
		add0, _ := f.scopeSegRangeCounts(&f.scopes[p], pLo, pIdx)
		r0 += add0
		curSc = p
	}
	return int(r0), true
}

func (f *focusOrderIndex) select0InRange(scID scopeID, segStart, segEnd uint32, k0 int32) NodeID {
	for segStart < segEnd {
		sc := &f.scopes[scID]
		bEnd := (segEnd - 1) >> focusBlockShift
		descended := false
		for b := segStart >> focusBlockShift; b <= bEnd; b++ {
			blkStart := b << focusBlockShift
			lo := max(segStart, blkStart)
			hi := min(segEnd, blkStart+focusBlockSize)
			if lo == blkStart && hi == blkStart+focusBlockSize && k0 >= sc.blocks[b].count0 {
				k0 -= sc.blocks[b].count0
				continue
			}
			for i := lo; i < hi; i++ {
				seg := sc.segs[i]
				s0, _ := f.segCounts(seg)
				if k0 < s0 {
					if seg.nodeID != 0 {
						return seg.nodeID
					}
					scID = seg.childScope
					segStart, segEnd = 0, uint32(len(f.scopes[scID].segs))
					descended = true
					break
				}
				k0 -= s0
			}
			if descended {
				break
			}
		}
		if !descended {
			return 0
		}
	}
	return 0
}

func (f *focusOrderIndex) collectPosRange(scID scopeID, segStart, segEnd uint32) {
	if segStart >= segEnd {
		return
	}
	sc := &f.scopes[scID]
	for b := segStart >> focusBlockShift; b <= (segEnd-1)>>focusBlockShift; b++ {
		mask := sc.blocks[b].posMask
		if mask == 0 {
			continue
		}
		blkStart := b << focusBlockShift
		if segStart > blkStart {
			mask &= ^uint64(0) << uint(segStart-blkStart)
		}
		if segEnd < blkStart+focusBlockSize {
			if hi := segEnd - blkStart; hi < 64 {
				mask &= (uint64(1) << hi) - 1
			}
		}
		for mask != 0 {
			j := uint32(bits.TrailingZeros64(mask))
			mask &= mask - 1
			seg := sc.segs[blkStart+j]
			if seg.nodeID != 0 {
				f.posCache = append(f.posCache, focusPosEntry{id: seg.nodeID, tabIndex: seg.tabIndex, order: uint32(len(f.posCache))})
			} else if seg.childScope != 0 {
				f.collectPosRange(seg.childScope, 0, uint32(len(f.scopes[seg.childScope].segs)))
			}
		}
	}
}
func (f *focusOrderIndex) ensurePosCache(trapRoot NodeID, trapSc scopeID, trapStart, trapEnd uint32) {
	if f.cachedPosEpoch == f.posEpoch && f.cachedTrapRoot == trapRoot {
		return
	}
	f.posCache = f.posCache[:0]
	f.collectPosRange(trapSc, trapStart, trapEnd)
	slices.SortFunc(f.posCache, func(a, b focusPosEntry) int {
		return cmp.Or(cmp.Compare(a.tabIndex, b.tabIndex), cmp.Compare(a.order, b.order))
	})
	f.cachedPosEpoch, f.cachedTrapRoot, f.lastPosIdx = f.posEpoch, trapRoot, -1
}
func (f *focusOrderIndex) findPosIdx(focused NodeID, ti int32) int {
	if i := f.lastPosIdx; i >= 0 && i < len(f.posCache) && f.posCache[i].id == focused {
		return i
	}
	i, _ := slices.BinarySearchFunc(f.posCache, focusPosEntry{tabIndex: ti}, func(a, b focusPosEntry) int { return cmp.Compare(a.tabIndex, b.tabIndex) })
	for ; i < len(f.posCache) && f.posCache[i].tabIndex == ti; i++ {
		if f.posCache[i].id == focused {
			return i
		}
	}
	return -1
}

func (f *focusOrderIndex) nextFocusNode(v *Root, trapRoot, focused NodeID, reverse bool) NodeID {
	f.sync(v)
	if !f.initialized || trapRoot == 0 || !v.nodeAlive(trapRoot) {
		return 0
	}

	var trapSc scopeID
	var trapStart, trapEnd uint32
	if owned := v.hdr(trapRoot).OwnedScope; owned != 0 {
		if int(owned) >= len(f.scopes) || !f.scopes[owned].built || f.scopes[owned].gen != v.scopes[owned].gen {
			return 0
		}
		trapSc, trapStart, trapEnd = owned, 0, uint32(len(f.scopes[owned].segs))
	} else {
		trapSc = v.focusScopeForNode(trapRoot)
		if trapSc == 0 || int(trapSc) >= len(f.scopes) || !f.scopes[trapSc].built {
			return 0
		}
		found := false
		for _, sp := range f.scopes[trapSc].traps {
			if sp.node == trapRoot {
				trapStart, trapEnd, found = sp.segStart, sp.segEnd, true
				break
			}
		}
		if !found {
			return 0
		}
	}

	count0, countPos := f.scopeSegRangeCounts(&f.scopes[trapSc], trapStart, trapEnd)
	total := int(countPos + count0)
	if total == 0 {
		return 0
	}

	curIdx := -1
	if focused != 0 && v.isNodeFocusable(focused) {
		_, ti := v.selfFocusSpec(focused)
		if ti > 0 && countPos > 0 {
			f.ensurePosCache(trapRoot, trapSc, trapStart, trapEnd)
			curIdx = f.findPosIdx(focused, int32(ti))
		} else if ti == 0 && count0 > 0 {
			if r0, ok := f.rank0InRange(v, focused, trapSc, trapStart, trapEnd); ok {
				curIdx = int(countPos) + r0
			}
		}
	}

	nextIdx := 0
	if reverse {
		nextIdx = total - 1
		if curIdx >= 0 {
			nextIdx = (curIdx - 1 + total) % total
		}
	} else if curIdx >= 0 {
		nextIdx = (curIdx + 1) % total
	}
	if nextIdx < int(countPos) {
		f.ensurePosCache(trapRoot, trapSc, trapStart, trapEnd)
		f.lastPosIdx = nextIdx
		return f.posCache[nextIdx].id
	}
	return f.select0InRange(trapSc, trapStart, trapEnd, int32(nextIdx)-countPos)
}
