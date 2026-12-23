package ui

import (
	"fmt"
	"time"

	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func (v *Root) buildDirty() {
	if v == nil || v.detached.Load() || v.rootFn == nil {
		return
	}
	if v.devActive() {
		ctl.EnterDevParamBuild()
		defer ctl.ExitDevParamBuild()
	}
	v.flushPendingDraws()
	v.frameSeq++
	v.rebuiltScopes = v.rebuiltScopes[:0]
	if len(v.ctx.pendingFocusRefs) > 0 {
		clear(v.ctx.pendingFocusRefs)
		v.ctx.pendingFocusRefs = v.ctx.pendingFocusRefs[:0]
	}

	// Drain L2 scope dirty notifications pushed from background State[T].Set() calls.
	v.drainAsyncDirtyScopes()

	hadInputOrResize := v.hadInputSinceBuild || v.viewportResized
	if !hadInputOrResize && v.surf != nil && v.builtOnce.Load() &&
		(v.surf.DIPViewport() != v.lastResizeVP || v.surf.Scale() != v.lastResizeScale) {
		hadInputOrResize = true
	}
	v.curBuildHadInputOrResize = hadInputOrResize
	defer func() {
		v.hadInputSinceBuild = false
		v.curBuildHadInputOrResize = false
	}()

	if !v.builtOnce.Load() || v.rootNode == 0 || int(v.rootNode) >= v.nodeLen() || !v.hdr(v.rootNode).isAlive() {
		if v.rootNode == 0 {
			v.rootNode = v.allocNode(1, derivePathComparableKey(fnvOffset64, "root"), nodeScope)
		}
		for len(v.scopes) <= 1 {
			v.scopes = append(v.scopes, scopeSlot{})
		}
		rootGen := v.scopes[1].gen + 1
		if rootGen == 0 {
			rootGen = 1
		}
		v.scopes[1] = scopeSlot{
			alive: true,
			dirty: true,
			depth: 0,
			gen:   rootGen,
			node:  v.rootNode,
			fn:    v.rootFn,
			key:   v.hdr(v.rootNode).Key,
		}
		v.liveScopes = max(v.liveScopes, 1)
		v.hdr(v.rootNode).OwnedScope = 1
		v.dirtyScopes = v.dirtyScopes[:0]
		v.runScopeBuild(&v.ctx, 1, false)
		v.builtOnce.Store(true)
		v.syncPortalStack()
		if v.surf != nil {
			v.lastResizeVP = v.surf.DIPViewport()
			v.lastResizeScale = v.surf.Scale()
		}
		v.flushDeferredSettles()
		return
	}

	forceAll := v.dev != nil && v.dev.forceFullRebuild.Swap(false)
	if forceAll || v.scopes[1].dirty {
		v.runScopeBuild(&v.ctx, 1, forceAll)
	}

	// Rebuild remaining dirty descendant scopes in parent-first depth order.
	for len(v.dirtyScopes) > 0 {
		v.scopeRunBuf = v.scopeRunBuf[:0]
		for _, scID := range v.dirtyScopes {
			if scID < 2 || int(scID) >= len(v.scopes) {
				continue
			}
			ss := &v.scopes[scID]
			if ss.alive && ss.dirty && ss.hasBuilder() && ss.node != 0 {
				v.scopeRunBuf = append(v.scopeRunBuf, scID)
			}
		}
		v.dirtyScopes = v.dirtyScopes[:0]
		if len(v.scopeRunBuf) == 0 {
			break
		}
		sortByViewDepth(v, v.scopeRunBuf, (*Root).scopeDepth)
		for _, scID := range v.scopeRunBuf {
			ss := &v.scopes[scID]
			if !ss.alive || !ss.dirty || !ss.hasBuilder() || ss.node == 0 {
				continue
			}
			wasDeferredLayout := ss.node != 0 && v.hdr(ss.node).Flags&nodeFlagDeferredLayout != 0
			baseDepth := len(v.ctx.ctxStack)
			v.ctx.ctxStack = v.assembleScopeContext(scID, v.ctx.ctxStack)
			addedCtx := len(v.ctx.ctxStack) > baseDepth
			if addedCtx {
				v.ctx.syncEnvCache()
			}
			v.runScopeBuild(&v.ctx, scID, false)
			if addedCtx {
				clear(v.ctx.ctxStack[baseDepth:])
				v.ctx.ctxStack = v.ctx.ctxStack[:baseDepth]
				v.ctx.syncEnvCache()
			}
			v.onStandaloneForScopeRebuilt(scID, wasDeferredLayout)
		}
	}
	v.syncPortalStack()
	v.flushDeferredSettles()
}

func (v *Root) runScopeBuild(c *Ctx, scID scopeID, force bool) {
	ss := &v.scopes[scID]
	ss.dirty = false
	ss.forDeferred = false
	if ss.node != 0 {
		v.hdr(ss.node).Flags &^= nodeFlagDeferredLayout
	}
	ss.readsViewport = false
	ss.readsScale = false
	ss.readsActiveDrag = false
	ss.readsDir = false
	ss.readsEnvMask = 0
	clear(ss.ctxReads)
	ss.ctxReads = ss.ctxReads[:0]
	clear(ss.ctxSubtreeReads)
	ss.ctxSubtreeReads = ss.ctxSubtreeReads[:0]
	ss.useCursor = 0
	ss.motionCursor = 0
	ss.hasWakeDelay = false
	ss.wakeDelay = 0

	prevUnsubs := len(ss.unsubs)
	prevFocusSubs := len(ss.focusSubs)
	prevUses := len(ss.uses)
	prevMots := len(ss.motions)
	prevHadDriven := ss.hasDrivenChans
	wasDrivenWake := ss.drivenWake
	drivenCallsite := ss.drivenCallsite
	ss.hasDrivenChans = false
	ss.drivenWake = false
	ss.drivenCallsite = ""
	if prevHadDriven {
		v.beginScopeDrivenChans(scID)
	}
	for i := range ss.unsubs {
		ss.unsubs[i].used = false
	}
	for i := range ss.focusSubs {
		ss.focusSubs[i].used = false
	}
	for i := range ss.uses {
		ss.uses[i].used = false
	}
	for i := range ss.motions {
		ss.motions[i].used = false
		ss.motions[i].snapped = false
	}

	prevScope := c.curScope
	prevForce := c.forceRebuild
	prevInScope := v.inScopeBuild
	prevCtxBase := c.curScopeCtxBase
	c.curScope = scID
	c.forceRebuild = force
	c.curScopeCtxBase = len(c.ctxStack)
	v.inScopeBuild = true
	v.scopes[scID].building = true
	v.beginScopeExtAttach(scID)
	if scID >= 2 {
		ss.lastRebuiltFrame = v.frameSeq
		ss.lastRebuiltIdx = len(v.rebuiltScopes)
		v.rebuiltScopes = append(v.rebuiltScopes, scID)
	} else {
		v.nonScopeLayoutDirty = true
	}

	devOn := v.devActive()
	rebuiltStart := len(v.rebuiltScopes)
	var buildStart time.Time
	if devOn {
		buildStart = time.Now()
	}

	v.pushParent(c, ss.node)
	if devOn {
		ctl.EnterDevParamBuild()
		ss.callBuilder(c)
		ctl.ExitDevParamBuild()
	} else {
		ss.callBuilder(c)
	}
	v.popParent(c)

	var buildDur time.Duration
	if devOn {
		buildDur = time.Since(buildStart)
	}

	v.scopes[scID].building = false
	v.endScopeExtAttach(scID)
	v.inScopeBuild = prevInScope
	c.curScope = prevScope
	c.forceRebuild = prevForce
	c.curScopeCtxBase = prevCtxBase

	ss = &v.scopes[scID]
	if len(ss.unsubs) > 0 || prevUnsubs > 0 {
		out := ss.unsubs[:0]
		for i := range ss.unsubs {
			if ss.unsubs[i].used {
				out = append(out, ss.unsubs[i])
			} else if ss.unsubs[i].unsub != nil {
				ss.unsubs[i].unsub(v, scID)
			}
		}
		if len(out) < len(ss.unsubs) {
			clear(ss.unsubs[len(out):])
		}
		ss.unsubs = out
	}

	if len(ss.focusSubs) > 0 || prevFocusSubs > 0 {
		out := ss.focusSubs[:0]
		for i := range ss.focusSubs {
			if ss.focusSubs[i].used {
				out = append(out, ss.focusSubs[i])
			} else {
				v.detachFocusSub(scID, ss.focusSubs[i])
			}
		}
		ss.focusSubs = out
	}

	if len(ss.uses) > 0 || prevUses > 0 {
		for i := len(ss.uses) - 1; i >= 0; i-- {
			if !ss.uses[i].used && ss.uses[i].dispose != nil {
				ss.uses[i].dispose()
			}
		}
		out := ss.uses[:0]
		for i := range ss.uses {
			if ss.uses[i].used {
				out = append(out, ss.uses[i])
			}
		}
		if len(out) < len(ss.uses) {
			clear(ss.uses[len(out):])
			if ss.useIndex != nil {
				clear(ss.useIndex)
				if len(out) > 8 {
					for i := range out {
						ss.useIndex[out[i].key] = i
					}
				} else {
					ss.useIndex = nil
				}
			}
		}
		ss.uses = out
	}

	if len(ss.motions) > 0 || prevMots > 0 {
		out := ss.motions[:0]
		for i := range ss.motions {
			if ss.motions[i].used {
				out = append(out, ss.motions[i])
			} else {
				if ch := ss.motions[i].ch; ch.Valid() {
					v.releaseChannelFull(ch)
				}
			}
		}
		if len(out) < len(ss.motions) {
			clear(ss.motions[len(out):])
			if ss.motionIndex != nil {
				clear(ss.motionIndex)
				if len(out) > 8 {
					for i := range out {
						ss.motionIndex[out[i].key] = i
					}
				} else {
					ss.motionIndex = nil
				}
			}
		}
		ss.motions = out
	}

	if prevHadDriven {
		v.sweepScopeDrivenChans(scID)
	}

	v.syncScopeWakeTimer(scID)

	if v.dev != nil {
		if !v.dev.ctlAttached.Load() && ctl.Active() != nil {
			v.attachDevControl()
			devOn = true
		}
		nodeCount := 0
		if devOn {
			nodeCount = v.countRebuiltScopeNodes(ss.node, scID, v.frameSeq, rebuiltStart)
		}
		v.devRecordScopeRebuild(scID, nodeCount, buildDur, v.curBuildHadInputOrResize)
		if devOn && wasDrivenWake {
			v.devRecordDrivenRebuild(scID, nodeCount, buildDur, drivenCallsite)
		}
	}
}

func (v *Root) countRebuiltScopeNodes(parent NodeID, scID scopeID, frameSeq uint64, rebuiltStart int) int {
	if parent == 0 || int(parent) >= v.nodeLen() {
		return 0
	}
	count := 0
	for ch := v.hdr(parent).FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		h := v.hdr(ch)
		if !h.isAlive() {
			continue
		}
		count++
		if h.OwnedScope != 0 && h.OwnedScope != scID {
			if int(h.OwnedScope) >= len(v.scopes) || v.scopes[h.OwnedScope].lastRebuiltFrame != frameSeq || v.scopes[h.OwnedScope].lastRebuiltIdx < rebuiltStart {
				continue
			}
		}
		if h.FirstChild != 0 {
			count += v.countRebuiltScopeNodes(ch, scID, frameSeq, rebuiltStart)
		}
	}
	return count
}

func (v *Root) scopeDepth(sc scopeID) int {
	return int(v.scopes[sc].depth)
}

func (v *Root) layoutPass() {
	if v == nil || v.detached.Load() {
		return
	}
	v.applyDevOverridesBeforeLayout()
	v.flushPendingDraws()
	v.layoutAll()
	for pass := 0; pass < 3; pass++ {
		v.onLayoutGen++
		if len(v.onLayoutNodes) == 0 || !v.dispatchOnLayoutHooks() {
			break
		}
		if !v.rebuildDirtyScopesInPlace() {
			break
		}
		v.flushPendingDraws()
		v.layoutAll()
		if pass == 2 && v.devActive() {
			v.onLayoutGen++
			if v.dispatchOnLayoutHooks() {
				v.emitDevWarning("layout_cycle", "warning",
					fmt.Sprintf("frame_cycle:%d", v.rootNode),
					"OnLayout state mutation exceeded 3 relayout passes in one frame",
					"avoid calling State.Set inside OnLayout without guarding unchanged bounds",
					v.rootNode, 0, "")
			}
		}
	}
	v.viewportResized = false
}

func (v *Root) drainAsyncDirtyScopes() {
	v.dirtyMu.Lock()
	if len(v.asyncDirtyScopes) > 0 {
		for _, scID := range v.asyncDirtyScopes {
			v.markScopeDirtyFlag(scID)
		}
		v.asyncDirtyScopes = v.asyncDirtyScopes[:0]
		if len(v.asyncDirtySet) > 0 {
			clear(v.asyncDirtySet)
		}
	}
	v.dirtyMu.Unlock()
}

func (v *Root) takeScopeDirty(scID scopeID) bool {
	if int(scID) < len(v.scopes) && v.scopes[scID].dirty {
		return true
	}
	return false
}

func (v *Root) hasAsyncDirtyScopes() bool {
	v.dirtyMu.Lock()
	has := len(v.asyncDirtyScopes) > 0
	v.dirtyMu.Unlock()
	return has
}

func (v *Root) enqueueDirtyScope(scope scopeID) {
	if v == nil || v.detached.Load() || scope == 0 {
		return
	}
	v.dirtyMu.Lock()
	dup := false
	if n := len(v.asyncDirtyScopes); n > 0 && v.asyncDirtyScopes[n-1] == scope {
		dup = true
	} else if n <= 16 {
		for _, sc := range v.asyncDirtyScopes {
			if sc == scope {
				dup = true
				break
			}
		}
	} else if v.asyncDirtySet != nil {
		_, dup = v.asyncDirtySet[scope]
	}
	if !dup {
		v.asyncDirtyScopes = append(v.asyncDirtyScopes, scope)
		if len(v.asyncDirtyScopes) > 16 {
			if v.asyncDirtySet == nil {
				v.asyncDirtySet = make(map[scopeID]struct{}, len(v.asyncDirtyScopes))
			}
			if len(v.asyncDirtySet) == 0 {
				for _, sc := range v.asyncDirtyScopes {
					v.asyncDirtySet[sc] = struct{}{}
				}
			} else {
				v.asyncDirtySet[scope] = struct{}{}
			}
		}
	}
	v.dirtyMu.Unlock()
	v.needsBuild.Store(true)
	if v.surf != nil {
		v.surf.RequestWake()
	}
}

func (v *Root) enqueueDirtyScopeWithTrigger(scope scopeID, trigger string) {
	if v == nil || v.detached.Load() || scope == 0 {
		return
	}
	if v.dev != nil && trigger != "" {
		v.devSetScopeTrigger(scope, trigger)
	}
	v.enqueueDirtyScope(scope)
}

func (v *Root) touchScopeSub(scope scopeID, ptr uintptr) bool {
	if int(scope) >= len(v.scopes) || !v.scopes[scope].alive {
		return false
	}
	subs := v.scopes[scope].unsubs
	for i := range subs {
		if subs[i].ptr == ptr {
			subs[i].used = true
			return true
		}
	}
	return false
}

func (v *Root) registerScopeUnsub(scope scopeID, ptr uintptr, fn func(*Root, scopeID)) {
	if int(scope) < len(v.scopes) && v.scopes[scope].alive {
		v.scopes[scope].unsubs = append(v.scopes[scope].unsubs, scopeSubSlot{
			ptr:   ptr,
			unsub: fn,
			used:  true,
		})
	}
}
