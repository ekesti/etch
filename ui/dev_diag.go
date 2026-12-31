package ui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

const (
	rootScope                    scopeID = 1
	drivenRootNodeThreshold              = 20
	drivenChildNodeThreshold             = 32
	drivenChildDurThreshold              = 500 * time.Microsecond
	drivenStreakThreshold                = 3
	drivenStreakGapMax                   = 250 * time.Millisecond
	frequentRootRebuildNodeMin           = 32
	frequentRootRebuildThreshold         = 10
	frequentRootRebuildWindow            = 250 * time.Millisecond

	l2AnimHeavyScopeSuggestion = "Use ui.Spring/Transition + Node.Bind() or Node.Animate for visuals; if Go-side layout/text/Draw is required, wrap only the dynamic leaf in a tiny ui.Scope."
	frequentRootSuggestion     = "Isolate rapidly changing state inside a small ui.Scope, skip unchanged subtrees with ui.Memo, and drive visual animations with L1 channels (ui.Spring/Transition + Node.Bind() or Node.Animate)."
)

type devDrivenStreak struct {
	streak    int
	lastFrame uint64
	lastTime  time.Duration
}

// DevWarning records a non-fatal runtime invariant warning captured in dev/uitest builds.
type DevWarning struct {
	Kind       string `json:"kind"`
	Severity   string `json:"severity"`
	Key        string `json:"key"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
	NodeID     NodeID `json:"node_id,omitzero"`
	ScopeID    uint32 `json:"scope_id,omitzero"`
	Callsite   string `json:"callsite,omitempty"`
	Count      uint64 `json:"count,omitzero"`
}

// DevDiagnostics holds captured runtime warnings and build metrics.
type DevDiagnostics struct {
	Warnings      []DevWarning
	ScopeRebuilds uint64
}

func (dv DevRoot) SetDiagnostics(on bool) {
	if dv.v == nil {
		return
	}
	if dv.v.dev == nil && on {
		dv.v.attachDev()
	}
	if dv.v.dev != nil {
		dv.v.dev.mu.Lock()
		dv.v.dev.enabled.Store(on)
		dv.v.dev.callsitesEnabled.Store(on)
		dv.v.dev.mu.Unlock()
	}
}

func (dv DevRoot) SetCallsites(on bool) {
	if dv.v == nil {
		return
	}
	if dv.v.dev == nil {
		if !on {
			return
		}
		dv.v.attachDev()
	}
	dv.v.dev.mu.Lock()
	dv.v.dev.callsitesEnabled.Store(on)
	if !on {
		clear(dv.v.dev.callsites)
		dv.v.dev.hasCallsites.Store(false)
	}
	dv.v.dev.mu.Unlock()
	if on {
		dv.v.dev.forceFullRebuild.Store(true)
		dv.v.enqueueDirtyScope(1)
		dv.v.markBuildDirty()
	}
}

func (dv DevRoot) CallsitesEnabled() bool {
	return dv.v != nil && dv.v.dev != nil && dv.v.dev.callsitesEnabled.Load()
}

func (dv DevRoot) ClearDiagnostics() {
	if dv.v == nil || dv.v.dev == nil {
		return
	}
	dv.v.dev.mu.Lock()
	dv.v.dev.warnings = dv.v.dev.warnings[:0]
	clear(dv.v.dev.warnSeen)
	for c := range capwarn.CodeCount {
		dv.v.dev.capWarnBaseline[c] = capwarn.Count(c)
	}
	clear(dv.v.dev.drivenStreaks)
	dv.v.dev.rootRebuildHead = 0
	dv.v.dev.rootRebuildCount = 0
	dv.v.dev.lastRootFrameSeq = 0
	dv.v.dev.mu.Unlock()
}

func (dv DevRoot) Diagnostics() DevDiagnostics {
	if dv.v == nil || dv.v.dev == nil {
		return DevDiagnostics{}
	}
	dv.v.syncCapWarnings()
	dv.v.dev.mu.Lock()
	warnings := append([]DevWarning(nil), dv.v.dev.warnings...)
	dv.v.dev.mu.Unlock()
	return DevDiagnostics{
		Warnings:      warnings,
		ScopeRebuilds: dv.v.dev.scopeRebuilds.Load(),
	}
}

// warningsSnapshot converts View.Dev().Diagnostics() into ctl.DevWarningsResult.
func (dv DevRoot) warningsSnapshot() ctl.DevWarningsResult {
	diag := dv.Diagnostics()
	out := ctl.DevWarningsResult{Total: uint64(len(diag.Warnings))}
	for _, w := range diag.Warnings {
		cnt := w.Count
		if cnt == 0 {
			cnt = 1
		}
		out.Warnings = append(out.Warnings, ctl.DevDiagnostic{
			Code:     w.Kind,
			Severity: w.Severity,
			Message:  w.Message,
			Hint:     w.Suggestion,
			NodeID:   uint64(w.NodeID),
			ScopeID:  uint32(w.ScopeID),
			Callsite: w.Callsite,
			Count:    cnt,
		})
	}
	return out
}

func (v *Root) syncCapWarnings() {
	if v == nil || v.dev == nil || !capwarn.HasAny() {
		return
	}
	v.dev.mu.Lock()
	defer v.dev.mu.Unlock()
	for c := range capwarn.CodeCount {
		cur := capwarn.Count(c)
		base := v.dev.capWarnBaseline[c]
		if cur <= base {
			continue
		}
		delta := cur - base
		m := capwarn.MetaOf(c)
		key := "capwarn:" + m.Name
		msg := fmt.Sprintf("%s (%d overflow event(s))", m.Summary, delta)
		if v.dev.warnSeen == nil {
			v.dev.warnSeen = make(map[string]struct{}, 16)
		}
		if _, seen := v.dev.warnSeen[key]; seen {
			for i := range v.dev.warnings {
				if v.dev.warnings[i].Key == key {
					v.dev.warnings[i].Message = msg
					v.dev.warnings[i].Count = delta
					break
				}
			}
		} else {
			v.dev.warnSeen[key] = struct{}{}
			v.dev.warnings = append(v.dev.warnings, DevWarning{
				Kind:       m.Name,
				Severity:   "warning",
				Key:        key,
				Message:    msg,
				Suggestion: m.Hint,
				Count:      delta,
			})
		}
	}
}

func (v *Root) devCallsiteSafe(id NodeID) string {
	if v == nil || v.dev == nil || !v.dev.hasCallsites.Load() {
		return ""
	}
	v.dev.mu.Lock()
	loc := v.dev.callsites[id]
	v.dev.mu.Unlock()
	return loc
}

func (v *Root) devRecordDrivenRebuild(sc scopeID, nodeCount int, buildDur time.Duration, callsite string) {
	if v == nil || v.dev == nil {
		return
	}
	if !v.dev.enabled.Load() && !v.dev.ctlAttached.Load() {
		return
	}

	// Tiny leaf scopes (<= 20 nodes, e.g. a 1-node rolling counter or custom Draw leaf)
	// are explicitly supported and must never trigger a false positive.
	if nodeCount <= drivenRootNodeThreshold {
		v.dev.mu.Lock()
		if v.dev.drivenStreaks != nil {
			delete(v.dev.drivenStreaks, sc)
		}
		v.dev.mu.Unlock()
		return
	}

	var nid NodeID
	if int(sc) < len(v.scopes) && v.scopes[sc].alive {
		nid = v.scopes[sc].node
	}

	if sc == rootScope {
		if callsite == "" {
			callsite = v.devCallsiteSafe(nid)
		}
		v.emitDevWarning(
			"l2_anim_heavy_scope",
			"warning",
			fmt.Sprintf("l2_anim_heavy_scope:%d", sc),
			fmt.Sprintf("observed channel rebuilt root scope#%d (%d nodes, %s) during animation", sc, nodeCount, buildDur.Round(time.Microsecond)),
			l2AnimHeavyScopeSuggestion,
			nid,
			sc,
			callsite,
		)
		return
	}

	heavy := nodeCount > drivenChildNodeThreshold || buildDur > drivenChildDurThreshold
	if !heavy {
		v.dev.mu.Lock()
		if v.dev.drivenStreaks != nil {
			delete(v.dev.drivenStreaks, sc)
		}
		v.dev.mu.Unlock()
		return
	}

	frame := v.frameSeq
	now := v.Now()
	v.dev.mu.Lock()
	if v.dev.drivenStreaks == nil {
		v.dev.drivenStreaks = make(map[scopeID]devDrivenStreak, 8)
	}
	st := v.dev.drivenStreaks[sc]
	switch {
	case st.lastFrame != 0 && frame == st.lastFrame:
		// Same build frame: avoid double counting relayout passes.
	case st.streak > 0 && (frame == 0 || frame <= st.lastFrame+1) && (now <= st.lastTime || now-st.lastTime <= drivenStreakGapMax):
		st.streak++
	default:
		st.streak = 1
	}
	st.lastFrame = frame
	st.lastTime = now
	v.dev.drivenStreaks[sc] = st
	v.dev.hasScopeData.Store(true)
	streak := st.streak
	v.dev.mu.Unlock()

	if streak >= drivenStreakThreshold {
		if callsite == "" {
			callsite = v.devCallsiteSafe(nid)
		}
		v.emitDevWarning(
			"l2_anim_heavy_scope",
			"warning",
			fmt.Sprintf("l2_anim_heavy_scope:%d", sc),
			fmt.Sprintf("observed channel rebuilt scope#%d (%d nodes, %s) for %d consecutive animated frames", sc, nodeCount, buildDur.Round(time.Microsecond), streak),
			l2AnimHeavyScopeSuggestion,
			nid,
			sc,
			callsite,
		)
	}
}

func (v *Root) devRecordScopeRebuild(sc scopeID, nodeCount int, buildDur time.Duration, hadInputOrResize bool) {
	if v == nil || v.dev == nil {
		return
	}
	v.dev.scopeRebuilds.Add(1)
	devActive := v.dev.enabled.Load() || v.dev.ctlAttached.Load()
	rec := probe.Default()
	attrOn := rec != nil && rec.Has(probe.MaskAttribution)
	if !devActive && !attrOn {
		return
	}
	var emitFreqRoot bool
	var freqSpan time.Duration
	v.dev.mu.Lock()
	if devActive {
		if v.dev.scopeRebuildsMap == nil {
			v.dev.scopeRebuildsMap = make(map[scopeID]uint64, 16)
		}
		v.dev.scopeRebuildsMap[sc]++
		v.dev.hasScopeData.Store(true)

		if sc == rootScope && nodeCount > frequentRootRebuildNodeMin && !hadInputOrResize {
			frame := v.frameSeq
			if frame == 0 || frame != v.dev.lastRootFrameSeq {
				v.dev.lastRootFrameSeq = frame
				now := v.Now()
				if v.dev.rootRebuildCount > 0 {
					prevIdx := (v.dev.rootRebuildHead + frequentRootRebuildThreshold - 1) % frequentRootRebuildThreshold
					if now < v.dev.rootRebuildTimes[prevIdx] {
						v.dev.rootRebuildHead = 0
						v.dev.rootRebuildCount = 0
					}
				}
				v.dev.rootRebuildTimes[v.dev.rootRebuildHead] = now
				v.dev.rootRebuildHead = (v.dev.rootRebuildHead + 1) % frequentRootRebuildThreshold
				if v.dev.rootRebuildCount < frequentRootRebuildThreshold {
					v.dev.rootRebuildCount++
				}
				if v.dev.rootRebuildCount == frequentRootRebuildThreshold {
					oldest := v.dev.rootRebuildTimes[v.dev.rootRebuildHead]
					if span := now - oldest; span >= 0 && span <= frequentRootRebuildWindow {
						emitFreqRoot = true
						freqSpan = span
					}
				}
			}
		}
	}
	trig := v.dev.scopeTriggers[sc]
	v.dev.mu.Unlock()
	if emitFreqRoot {
		v.emitDevWarning(
			"frequent_root_rebuild",
			"warning",
			"frequent_root_rebuild:root",
			fmt.Sprintf("root scope rebuilt %d times in %s (%d nodes, %s) without input or resize", frequentRootRebuildThreshold, freqSpan.Round(time.Millisecond), nodeCount, buildDur.Round(time.Microsecond)),
			frequentRootSuggestion,
			v.rootNode,
			rootScope,
			v.devCallsiteSafe(v.rootNode),
		)
	}
	if devActive && int(sc) < len(v.scopes) && v.scopes[sc].alive {
		nid := v.scopes[sc].node
		lbl := fmt.Sprintf("scope#%d", sc)
		if tid := v.testIDs[nid]; tid != "" {
			lbl = tid
		}
		meta := ctl.ScopeMeta{
			ScopeID:  uint32(sc),
			Label:    lbl,
			Callsite: v.devCallsiteSafe(nid),
			Trigger:  trig,
		}
		v.dev.scopeMetaMu.Lock()
		if v.dev.scopeMeta == nil {
			v.dev.scopeMeta = make(map[scopeID]ctl.ScopeMeta, 16)
		}
		v.dev.scopeMeta[sc] = meta
		v.dev.hasScopeData.Store(true)
		v.dev.scopeMetaMu.Unlock()
	}
	if attrOn {
		reason := probe.ReasonDirtyScope
		if trig == "env" {
			reason = probe.ReasonEnvChange
		} else if strings.Contains(strings.ToLower(trig), "state") {
			reason = probe.ReasonStateMutation
		}
		rec.RecordScope(v.frameSeq, uint32(sc), reason)
	}
}

func (v *Root) devSetScopeTrigger(sc scopeID, trigger string) {
	if v.dev == nil {
		return
	}
	rec := probe.Default()
	attrOn := rec != nil && rec.Has(probe.MaskAttribution)
	if !v.dev.enabled.Load() && !v.dev.ctlAttached.Load() && !attrOn {
		return
	}
	v.dev.mu.Lock()
	if v.dev.scopeTriggers == nil {
		v.dev.scopeTriggers = make(map[scopeID]string, 16)
	}
	v.dev.scopeTriggers[sc] = trigger
	v.dev.hasScopeData.Store(true)
	v.dev.mu.Unlock()
}

func (v *Root) devClearScope(sc scopeID) {
	if v == nil || v.dev == nil || !v.dev.hasScopeData.Load() {
		return
	}
	v.dev.mu.Lock()
	delete(v.dev.scopeRebuildsMap, sc)
	delete(v.dev.scopeTriggers, sc)
	delete(v.dev.drivenStreaks, sc)
	v.dev.mu.Unlock()

	v.dev.scopeMetaMu.Lock()
	delete(v.dev.scopeMeta, sc)
	v.dev.scopeMetaMu.Unlock()
}

func (v *Root) hasNodeCallsite(id NodeID) bool {
	if v.dev == nil || !v.dev.hasCallsites.Load() {
		return false
	}
	v.dev.mu.Lock()
	_, ok := v.dev.callsites[id]
	v.dev.mu.Unlock()
	return ok
}

func (v *Root) captureNodeCallsite(id NodeID) {
	if v.dev == nil || !v.dev.callsitesEnabled.Load() {
		return
	}
	loc := captureCallerLoc(3)
	if loc != "" {
		v.dev.mu.Lock()
		if v.dev.callsites == nil {
			v.dev.callsites = make(map[NodeID]string, 16)
		}
		v.dev.callsites[id] = loc
		v.dev.hasCallsites.Store(true)
		v.dev.mu.Unlock()
	}
}

func (v *Root) deleteNodeCallsite(id NodeID) {
	if v.dev != nil && v.dev.hasCallsites.Load() {
		v.dev.mu.Lock()
		delete(v.dev.callsites, id)
		v.dev.hasCallsites.Store(len(v.dev.callsites) > 0)
		v.dev.mu.Unlock()
	}
}

func (v *Root) emitDevWarning(kind, severity, key, msg, suggestion string, nid NodeID, scID scopeID, callsite string) {
	if v == nil || v.dev == nil {
		return
	}
	v.dev.mu.Lock()
	if v.dev.warnSeen == nil {
		v.dev.warnSeen = make(map[string]struct{}, 16)
	}
	if _, seen := v.dev.warnSeen[key]; !seen {
		v.dev.warnSeen[key] = struct{}{}
		v.dev.warnings = append(v.dev.warnings, DevWarning{
			Kind:       kind,
			Severity:   severity,
			Key:        key,
			Message:    msg,
			Suggestion: suggestion,
			NodeID:     nid,
			ScopeID:    uint32(scID),
			Callsite:   callsite,
		})
	}
	v.dev.mu.Unlock()
}

func captureCallerLoc(skip int) string {
	var pcs [20]uintptr
	n := runtime.Callers(skip, pcs[:])
	if n == 0 {
		return ""
	}
	frames := runtime.CallersFrames(pcs[:n])
	var kitLoc string
	for {
		fr, more := frames.Next()
		isRt := strings.HasPrefix(fr.Function, "runtime.") || strings.HasPrefix(fr.Function, "testing.")
		isTest := strings.HasSuffix(fr.File, "_test.go") || strings.Contains(fr.Function, ".Test") || strings.Contains(fr.Function, ".Benchmark")
		isUI := (strings.Contains(fr.Function, "ekesti.dev/etch/ui.") || strings.Contains(fr.Function, "ekesti.dev/etch/ui.(*")) && !isTest
		if !isRt && !isUI {
			file := filepath.Base(fr.File)
			if dir := filepath.Base(filepath.Dir(fr.File)); dir != "" && dir != "." {
				file = dir + "/" + file
			}
			loc := fmt.Sprintf("%s:%d", file, fr.Line)
			if !strings.Contains(fr.Function, "ekesti.dev/etch/kit/") {
				return loc
			}
			if kitLoc == "" {
				kitLoc = loc
			}
		}
		if !more {
			break
		}
	}
	return kitLoc
}
