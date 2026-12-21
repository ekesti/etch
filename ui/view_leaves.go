package ui

import "ekesti.dev/etch/internal/rt"

type pendingDraw struct {
	id  NodeID
	gen uint32
}

func (v *Root) registerSettleCallback(ch rt.ChannelID, obs *settleObserver) {
	if v == nil || !ch.Valid() || obs == nil {
		return
	}
	if v.settleCallbacks == nil {
		v.settleCallbacks = make(map[rt.ChannelID][]*settleObserver, 8)
	}
	list := v.settleCallbacks[ch]
	for _, existing := range list {
		if existing == obs {
			return
		}
	}
	v.settleCallbacks[ch] = append(list, obs)
}

func (v *Root) clearSettleCallback(ch rt.ChannelID) {
	if v == nil || !ch.Valid() || v.settleCallbacks == nil {
		return
	}
	if list, ok := v.settleCallbacks[ch]; ok {
		for _, obs := range list {
			if obs != nil {
				obs.armed = false
			}
		}
		delete(v.settleCallbacks, ch)
	}
}

func (v *Root) removeSettleCallback(ch rt.ChannelID, obs *settleObserver) {
	if v == nil || !ch.Valid() || obs == nil || v.settleCallbacks == nil {
		return
	}
	list := v.settleCallbacks[ch]
	for i, existing := range list {
		if existing == obs {
			last := len(list) - 1
			list[i] = list[last]
			list[last] = nil
			list = list[:last]
			if len(list) == 0 {
				delete(v.settleCallbacks, ch)
			} else {
				v.settleCallbacks[ch] = list
			}
			return
		}
	}
}

func (v *Root) triggerSettleCallback(ch rt.ChannelID) {
	if v == nil || !ch.Valid() || len(v.settleCallbacks) == 0 {
		return
	}
	list, ok := v.settleCallbacks[ch]
	if !ok {
		return
	}
	delete(v.settleCallbacks, ch)
	for _, obs := range list {
		if obs == nil {
			continue
		}
		obs.armed = false
		if obs.disposed || obs.fired || obs.ch != ch {
			continue
		}
		obs.fired = true
		if obs.fn != nil {
			obs.fn()
		}
	}
}

func (v *Root) enqueueDeferredSettle(obs *settleObserver) {
	if v == nil || obs == nil || obs.pending {
		return
	}
	obs.pending = true
	v.pendingSettles = append(v.pendingSettles, obs)
}

func (v *Root) flushDeferredSettles() {
	if v == nil || len(v.pendingSettles) == 0 {
		return
	}
	v.pendingSettlesScratch = append(v.pendingSettlesScratch[:0], v.pendingSettles...)
	clear(v.pendingSettles)
	v.pendingSettles = v.pendingSettles[:0]
	for _, obs := range v.pendingSettlesScratch {
		if obs == nil {
			continue
		}
		obs.pending = false
		if obs.disposed || obs.fn == nil {
			continue
		}
		obs.fn()
	}
	clear(v.pendingSettlesScratch)
	v.pendingSettlesScratch = v.pendingSettlesScratch[:0]
}

func (v *Root) armPendingSettles() {
	if v == nil || v.surf == nil || len(v.pendingSettleArms) == 0 {
		return
	}
	for _, ch := range v.pendingSettleArms {
		if !ch.Valid() {
			continue
		}
		if len(v.settleCallbacks[ch]) > 0 {
			v.surf.SetChannelNotifySettle(ch, true)
		}
	}
	v.pendingSettleArms = v.pendingSettleArms[:0]
}

func (v *Root) releaseScrollNodeChannels(id NodeID) {
	if v == nil || id == 0 {
		return
	}
	sn := v.scrolls[id]
	if sn == nil || sn.state != nil {
		return
	}
	if v.surf != nil {
		if sn.chX.Valid() {
			v.surf.ReleaseChannel(sn.chX)
		}
		if sn.chY.Valid() {
			v.surf.ReleaseChannel(sn.chY)
		}
	}
	sn.chX, sn.chY = 0, 0
}

func (v *Root) hasExitingAncestor(id NodeID) bool {
	for cur := id; cur != 0 && int(cur) < v.nodeLen(); cur = v.hdr(cur).Parent {
		if v.hdr(cur).Flags&nodeFlagExiting != 0 {
			return true
		}
	}
	return false
}

func (v *Root) enqueuePendingDraw(entry pendingDraw) {
	if v == nil || v.detached.Load() || entry.id == 0 {
		return
	}
	v.dirtyMu.Lock()
	coalesced := false
	for i := range v.pendingDraws {
		p := &v.pendingDraws[i]
		if p.id == entry.id && p.gen == entry.gen {
			coalesced = true
			break
		}
	}
	if !coalesced {
		v.pendingDraws = append(v.pendingDraws, entry)
	}
	v.hasPendingDraws.Store(true)
	v.dirtyMu.Unlock()
	v.markEmitDirty()
}

func (v *Root) flushPendingDraws() {
	if v == nil || v.detached.Load() || !v.hasPendingDraws.Load() {
		return
	}
	v.dirtyMu.Lock()
	v.flushDrawsScratch = append(v.flushDrawsScratch[:0], v.pendingDraws...)
	v.pendingDraws = v.pendingDraws[:0]
	v.hasPendingDraws.Store(false)
	v.dirtyMu.Unlock()

	for _, dr := range v.flushDrawsScratch {
		if v.resolveLiveNode(uint64(dr.id), dr.gen) != dr.id {
			continue
		}
		v.markNodeDirty(dr.id, nodeDirtySubtreeEmit)
	}
	v.flushDrawsScratch = v.flushDrawsScratch[:0]
}
