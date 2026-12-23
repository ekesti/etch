package ui

import (
	"fmt"
	"math"
	"slices"
	"time"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/os/input"
)

type devTaskRecord struct {
	id, scopeID, nodeID, slotKey uint64
	key, keyType, callsite       string
	startedAtNS, endedAtNS       int64
	endReason                    string
	restarts                     uint32
	running                      bool
}

type taskLaunchMeta struct {
	scopeID  scopeID
	nodeID   NodeID
	slotKey  uint64
	key      string
	keyType  string
	restarts uint32
	callsite string
	tracked  bool
}

// AuditLayout inspects the live UI tree for zero-size interactive boxes, NaN/negative geometry,
// parent overflow (unclipped non-scroll containers), and clipped-to-empty visible boxes.
func (dv DevRoot) auditLayout() ctl.AuditLayoutResult {
	v := dv.v
	if v == nil || v.detached.Load() || v.rootNode == 0 {
		return ctl.AuditLayoutResult{}
	}
	var res ctl.AuditLayoutResult
	for i := 1; i < v.nodeLen(); i++ {
		id := NodeID(i)
		h := v.hdr(id)
		if !h.isAlive() {
			continue
		}
		res.NodeCount++
		if h.Flags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagDeferredLayout) != 0 {
			continue
		}
		ancestorHidden := false
		for p := h.Parent; p != 0 && v.nodeAlive(p); p = v.hdr(p).Parent {
			if v.hdr(p).Flags&(nodeFlagHidden|nodeFlagCollapsed|nodeFlagDeferredLayout) != 0 {
				ancestorHidden = true
				break
			}
		}
		if ancestorHidden {
			continue
		}
		b, vis := v.nodeBoundsAndVisible(id)
		if math.IsNaN(b.X) || math.IsNaN(b.Y) || math.IsNaN(b.W) || math.IsNaN(b.H) || b.W < 0 || b.H < 0 {
			info := v.buildDevNodeInfo(id)
			res.Issues = append(res.Issues, ctl.LayoutIssue{
				Kind:     "invalid_bounds",
				NodeID:   uint64(id),
				TestID:   info.TestID,
				Label:    info.Label,
				Detail:   fmt.Sprintf("invalid bounds %.1fx%.1f at (%.1f,%.1f)", b.W, b.H, b.X, b.Y),
				Bounds:   toCtlRect(b),
				Callsite: info.Callsite,
			})
			continue
		}
		in := v.nodeInteractIf(id)
		if (b.W <= 0 || b.H <= 0) && in != nil && h.Kind != nodeScope && h.Kind != nodeSpacer {
			info := v.buildDevNodeInfo(id)
			res.Issues = append(res.Issues, ctl.LayoutIssue{
				Kind:     "zero_size",
				NodeID:   uint64(id),
				TestID:   info.TestID,
				Label:    info.Label,
				Detail:   fmt.Sprintf("interactive %s collapsed to %.1fx%.1f", info.Kind, b.W, b.H),
				Bounds:   toCtlRect(b),
				Callsite: info.Callsite,
			})
			continue
		}
		if h.Parent != 0 && v.nodeAlive(h.Parent) && h.Flags&(nodeFlagPortal|nodeFlagFloat) == 0 {
			ph := v.hdr(h.Parent)
			ps := v.sty(h.Parent)
			pb, _ := v.nodeBoundsAndVisible(h.Parent)
			if ph.ClipMode == ClipNone && !ps.HasScroll && pb.W > 0 && pb.H > 0 && b.W > 0 && b.H > 0 {
				const eps = 1.5
				if b.X < pb.X-eps || b.Y < pb.Y-eps || b.X+b.W > pb.X+pb.W+eps || b.Y+b.H > pb.Y+pb.H+eps {
					info := v.buildDevNodeInfo(id)
					res.Issues = append(res.Issues, ctl.LayoutIssue{
						Kind:         "parent_overflow",
						NodeID:       uint64(id),
						TestID:       info.TestID,
						Label:        info.Label,
						Detail:       fmt.Sprintf("child exceeds unclipped parent by >1.5dp"),
						Bounds:       toCtlRect(b),
						ParentBounds: toCtlRect(pb),
						Callsite:     info.Callsite,
					})
				}
			}
		}
		if b.W > 0 && b.H > 0 && (vis.W <= 0 || vis.H <= 0) && in != nil && h.Kind != nodeScope {
			// Skip children inside scroll containers where offscreen scroll items naturally clip out.
			insideScroll := false
			for p := h.Parent; p != 0 && v.nodeAlive(p); p = v.hdr(p).Parent {
				if v.sty(p).HasScroll {
					insideScroll = true
					break
				}
			}
			if !insideScroll {
				info := v.buildDevNodeInfo(id)
				res.Issues = append(res.Issues, ctl.LayoutIssue{
					Kind:     "clipped_empty",
					NodeID:   uint64(id),
					TestID:   info.TestID,
					Label:    info.Label,
					Detail:   "visible interactive node completely clipped out of viewport",
					Bounds:   toCtlRect(b),
					Callsite: info.Callsite,
				})
			}
		}
	}
	return res
}

// AuditIdle reports active channels, hover leases, pending scopes, active tasks, and timers blocking idle settle.
func (dv DevRoot) auditIdle() ctl.AuditIdleResult {
	v := dv.v
	if v == nil || v.detached.Load() {
		return ctl.AuditIdleResult{Idle: true}
	}
	var out ctl.AuditIdleResult
	if v.surf != nil && v.surf.ChannelBank() != nil {
		activeCh, interLeases := v.surf.ChannelBank().ActiveCounts()
		out.ActiveChannels = activeCh
		out.ActiveInteractiveLeases = interLeases
		if activeCh > 0 {
			out.Blockers = append(out.Blockers, ctl.IdleBlocker{
				Kind:   "channels",
				ID:     fmt.Sprintf("%d", activeCh),
				Detail: "active motion/scroll channels stepping",
			})
		}
		if interLeases > 0 {
			out.Blockers = append(out.Blockers, ctl.IdleBlocker{
				Kind:   "interactive_leases",
				ID:     fmt.Sprintf("%d", interLeases),
				Detail: "active GPU interactive lease springs",
			})
		}
	}
	pendingScopes := 0
	for i := 1; i < len(v.scopes); i++ {
		if v.scopes[i].alive && v.scopes[i].dirty && !v.scopes[i].forDeferred {
			pendingScopes++
		}
	}
	v.dirtyMu.Lock()
	if len(v.asyncDirtyScopes) > 0 {
		var seenBuf [8]scopeID
		seen := seenBuf[:0]
		for _, scID := range v.asyncDirtyScopes {
			if scID == 0 || int(scID) >= len(v.scopes) || !v.scopes[scID].alive || v.scopes[scID].forDeferred {
				continue
			}
			if v.scopes[scID].dirty || slices.Contains(seen, scID) {
				continue
			}
			seen = append(seen, scID)
			pendingScopes++
		}
	}
	v.dirtyMu.Unlock()
	out.PendingScopes = pendingScopes
	if pendingScopes > 0 {
		out.Blockers = append(out.Blockers, ctl.IdleBlocker{
			Kind:   "dirty_scopes",
			ID:     fmt.Sprintf("%d", pendingScopes),
			Detail: "scopes waiting for rebuild",
		})
	}
	out.ActiveTasks = int(v.activeTasks.Load())
	if out.ActiveTasks > 0 {
		out.Blockers = append(out.Blockers, ctl.IdleBlocker{
			Kind:   "tasks",
			ID:     fmt.Sprintf("%d", out.ActiveTasks),
			Detail: "running ui.Task goroutines",
		})
	}
	v.timersMu.Lock()
	activeTimers := 0
	for _, tm := range v.timerHeap {
		if tm != nil && !tm.disposed && (!tm.oneShot || !tm.fired) {
			activeTimers++
		}
	}
	v.timersMu.Unlock()
	out.ActiveTimers = activeTimers
	if activeTimers > 0 {
		out.Blockers = append(out.Blockers, ctl.IdleBlocker{
			Kind:   "timers",
			ID:     fmt.Sprintf("%d", activeTimers),
			Detail: "armed UI timers",
		})
	}
	out.Idle = len(out.Blockers) == 0 && !v.needsBuild.Load() && !v.needsLayout.Load()
	return out
}

func (v *Root) recordTaskStart(id uint64, meta taskLaunchMeta) {
	if v == nil || v.dev == nil || !meta.tracked {
		return
	}
	d := v.dev
	if !d.enabled.Load() && !d.ctlAttached.Load() && ctl.Active() == nil {
		return
	}
	d.tasksMu.Lock()
	if d.tasks == nil {
		d.tasks = make(map[uint64]*devTaskRecord, 8)
	}
	rec := &devTaskRecord{
		id:          id,
		scopeID:     uint64(meta.scopeID),
		nodeID:      uint64(meta.nodeID),
		slotKey:     meta.slotKey,
		key:         meta.key,
		keyType:     meta.keyType,
		callsite:    meta.callsite,
		restarts:    meta.restarts,
		startedAtNS: time.Now().UnixNano(),
		running:     true,
	}
	d.tasks[id] = rec
	d.hasTasks.Store(true)
	d.taskOrder = append(d.taskOrder, id)
	if len(d.taskOrder) > 256 {
		old := d.taskOrder[0]
		d.taskOrder = d.taskOrder[1:]
		delete(d.tasks, old)
	}
	d.tasksMu.Unlock()
}

func (v *Root) recordTaskEnd(id uint64, reason string) {
	if v == nil || v.dev == nil || id == 0 || !v.dev.hasTasks.Load() {
		return
	}
	d := v.dev
	d.tasksMu.Lock()
	if rec := d.tasks[id]; rec != nil && rec.running {
		rec.running = false
		rec.endedAtNS = time.Now().UnixNano()
		rec.endReason = reason
	}
	d.tasksMu.Unlock()
}

func (v *Root) activeTaskCountForScope(sc scopeID) int {
	if v == nil || v.dev == nil || sc == 0 {
		return 0
	}
	d := v.dev
	d.tasksMu.Lock()
	defer d.tasksMu.Unlock()
	cnt := 0
	for _, r := range d.tasks {
		if r.running && r.scopeID == uint64(sc) {
			cnt++
		}
	}
	return cnt
}

// ClearTaskHistory deletes completed task records from v.Dev().
func (dv DevRoot) ClearTaskHistory() {
	if dv.v == nil || dv.v.dev == nil {
		return
	}
	d := dv.v.dev
	d.tasksMu.Lock()
	kept := d.taskOrder[:0]
	for _, id := range d.taskOrder {
		if rec := d.tasks[id]; rec != nil && rec.running {
			kept = append(kept, id)
		} else {
			delete(d.tasks, id)
		}
	}
	d.taskOrder = kept
	d.hasTasks.Store(len(d.tasks) > 0)
	d.tasksMu.Unlock()
}

// TasksSnapshot returns active and historical scope-bound ui.Task records.
func (dv DevRoot) tasksSnapshot(limit int) ctl.TasksResult {
	v := dv.v
	if v == nil || v.dev == nil {
		return ctl.TasksResult{}
	}
	d := v.dev
	d.tasksMu.Lock()
	defer d.tasksMu.Unlock()
	var out ctl.TasksResult
	nowNS := time.Now().UnixNano()
	for _, id := range d.taskOrder {
		r := d.tasks[id]
		if r == nil {
			continue
		}
		out.TotalStarted++
		out.TotalRestarts += uint64(r.restarts)
		durNS := nowNS - r.startedAtNS
		if !r.running && r.endedAtNS > r.startedAtNS {
			durNS = r.endedAtNS - r.startedAtNS
		}
		status := "running"
		if !r.running {
			if r.endReason == "completed" || r.endReason == "" {
				status = "completed"
				out.TotalCompleted++
			} else {
				status = "canceled"
				out.TotalCanceled++
			}
		} else {
			out.ActiveCount++
		}
		ti := ctl.TaskInfo{
			ID:           r.id,
			ScopeID:      uint32(r.scopeID),
			NodeID:       r.nodeID,
			SlotKey:      r.slotKey,
			Key:          r.key,
			KeyType:      r.keyType,
			Status:       status,
			CancelReason: r.endReason,
			StartedAtNS:  r.startedAtNS,
			EndedAtNS:    r.endedAtNS,
			DurationMS:   float64(max(durNS, 0)) / 1e6,
			Restarts:     r.restarts,
			Callsite:     r.callsite,
		}
		if r.running {
			ti.AgeMS = ti.DurationMS
			out.Active = append(out.Active, ti)
		} else {
			out.History = append(out.History, ti)
		}
	}
	if limit > 0 && len(out.History) > limit {
		out.History = out.History[len(out.History)-limit:]
	}
	return out
}

// AuditParity verifies incremental View output against a fresh offscreen Reference Oracle build.
func (dv DevRoot) AuditParity(maxDelta float64) error {
	v := dv.v
	if v == nil || v.surf == nil {
		return fmt.Errorf("ui.DevView: nil view")
	}
	v.rebuildFrame()
	if v.rootFn == nil || v.surf.Renderer() == nil {
		return nil
	}
	if _, ok := v.surf.Renderer().(gpu.ReadbackRenderer); !ok {
		return nil
	}
	vp := v.surf.DIPViewport()
	sc := max(v.surf.Scale(), 1)
	pw := max(int(math.Round(vp.W*float64(sc))), 1)
	ph := max(int(math.Round(vp.H*float64(sc))), 1)
	var gotBuf []byte
	gw, gh, got := gpu.ReadbackPixels(v.surf.Renderer(), pw, ph, &gotBuf)
	if len(got) == 0 || gw != pw || gh != ph {
		return nil
	}
	refR, err := rt.NewOffscreenRenderer("software", pw, ph, sc)
	if err != nil {
		return err
	}
	defer refR.Destroy()
	freshOpts := v.opts
	freshOpts.DisableTasks = true
	refV := newHeadlessView(refR, float32(vp.W), float32(vp.H), sc, v.rootFn, freshOpts)
	defer refV.Detach()
	refV.surf.SetEnv(v.surf.Env(), input.EnvAll)
	refV.rebuildFrame()
	_, _ = refV.surf.StepFrame(16*time.Millisecond, 16*time.Millisecond)
	var wantBuf []byte
	ww, wh, want := gpu.ReadbackPixels(refR, pw, ph, &wantBuf)
	if len(want) == 0 || ww != pw || wh != ph {
		return nil
	}
	tol := int(math.Max(math.Round(maxDelta), 0))
	for i := 0; i < len(got) && i < len(want); i += 4 {
		for c := range 4 {
			d := int(got[i+c]) - int(want[i+c])
			if d < 0 {
				d = -d
			}
			if d > tol {
				pxIdx := i / 4
				return fmt.Errorf("ui parity mismatch at (%d,%d) channel %d: got=%d want=%d (maxDelta=%d)", pxIdx%pw, pxIdx/pw, c, got[i+c], want[i+c], tol)
			}
		}
	}
	return nil
}
