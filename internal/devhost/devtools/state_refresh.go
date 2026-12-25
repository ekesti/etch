package devtools

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/ui"
)

func fetchWarningsFromClient(cli ctl.DevClient) (ctl.DevWarningsResult, bool) {
	if cli == nil {
		return ctl.DevWarningsResult{}, false
	}
	resp, err := cli.Command(ctl.CmdWarnings)
	if err != nil || !resp.OK || len(resp.Data) == 0 {
		return ctl.DevWarningsResult{}, false
	}
	var warns ctl.DevWarningsResult
	if err := json.Unmarshal(resp.Data, &warns, ctl.JSONOptions()); err != nil {
		return ctl.DevWarningsResult{}, false
	}
	return warns, true
}

func atlasSnapshotFromCtl(src *ctl.AtlasStats) (AtlasSnapshot, bool) {
	if src == nil {
		return AtlasSnapshot{}, false
	}
	out := AtlasSnapshot{
		TotalBytes: src.TotalBytes,
		ImageCount: src.ImageCount,
		ImageBytes: src.ImageBytes,
	}
	if len(src.Kinds) > 0 {
		out.Kinds = make([]AtlasKindStats, len(src.Kinds))
		for i, k := range src.Kinds {
			out.Kinds[i] = AtlasKindStats{
				Kind:         k.Kind,
				Pages:        k.Pages,
				ActivePages:  k.ActivePages,
				PinnedPages:  k.PinnedPages,
				UsedArea:     k.UsedArea,
				TotalArea:    k.TotalArea,
				BackingBytes: k.BackingBytes,
			}
		}
	}
	return out, true
}

func (s *Store) recordAsyncError(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	s.LastError = err.Error()
	s.mu.Unlock()
	s.ShowToast(err.Error())
}

func (s *Store) RefreshForTab(tab TabID) error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		nextIdx   int
		updateIdx bool
		syncErr   error
		asyncErr  error
	)
	s.Dispatch(func() {
		idx, upd, err := s.refreshForTabData(tab)
		nextIdx = idx
		updateIdx = upd
		if isAsync {
			asyncErr = err
		} else {
			syncErr = err
		}
	}, func() {
		if updateIdx && s.SelectedCaptureIdx != nil {
			s.SelectedCaptureIdx.Set(nextIdx)
		}
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) RefreshForTabSync(tab TabID) error {
	nextIdx, updateIdx, err := s.refreshForTabData(tab)
	if updateIdx {
		s.SelectedCaptureIdx.Set(nextIdx)
	}
	s.bump()
	return err
}

func (s *Store) RefreshAll() error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		nextIdx   int
		updateIdx bool
		syncErr   error
		asyncErr  error
	)
	s.Dispatch(func() {
		var firstErr error
		for _, tab := range []TabID{TabElements, TabL1, TabPerf, TabControls, TabVault} {
			idx, upd, err := s.refreshForTabData(tab)
			if upd {
				nextIdx = idx
				updateIdx = true
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if isAsync {
			asyncErr = firstErr
		} else {
			syncErr = firstErr
		}
	}, func() {
		if updateIdx && s.SelectedCaptureIdx != nil {
			s.SelectedCaptureIdx.Set(nextIdx)
		}
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) RefreshMask(mask uint32) {
	if s == nil || mask == RefreshMaskNone {
		return
	}
	s.Dispatch(func() {
		s.RefreshMaskSync(mask)
	}, s.bump)
}

// RefreshMaskSync performs the masked data refresh synchronously on the caller's
// goroutine without scheduling an extra Dispatch or touching reactive UI state.
func (s *Store) RefreshMaskSync(mask uint32) {
	if s == nil || mask == RefreshMaskNone {
		return
	}
	if mask&(RefreshMaskTree|RefreshMaskAll) != 0 {
		_ = s.refreshTreeData(true)
	}
	if mask&(RefreshMaskAuditLayout|RefreshMaskAll) != 0 {
		_ = s.refreshAuditLayoutData()
	}
	if mask&(RefreshMaskL1|RefreshMaskAll) != 0 {
		_ = s.refreshL1Data()
	}
	if mask&(RefreshMaskPerf|RefreshMaskAll) != 0 {
		_, _, _ = s.refreshPerfData(true)
	}
	if mask&(RefreshMaskTasks|RefreshMaskAll) != 0 {
		_ = s.refreshTasksData()
	}
	if mask&(RefreshMaskControls|RefreshMaskAll) != 0 {
		_ = s.refreshControlsData()
		_ = s.refreshAuditsData()
	}
	if mask&(RefreshMaskVault|RefreshMaskAll) != 0 {
		_ = s.refreshVaultData()
	}
	if mask&RefreshMaskTab != 0 && s.ActiveTab != nil {
		_, _, _ = s.refreshForTabData(s.ActiveTab.Peek())
	}
}

func (s *Store) refreshForTabData(tab TabID) (nextIdx int, updateIdx bool, err error) {
	cli := s.Client()
	if cli == nil {
		return 0, false, nil
	}
	s.mu.RLock()
	needCaps := len(s.Capabilities.Commands) == 0 && !s.Capabilities.LiveHost
	needAudit := s.AuditLayout.NodeCount == 0 && len(s.AuditLayout.Issues) == 0
	needTasks := s.Tasks.TotalStarted == 0 && len(s.Tasks.Active) == 0 && len(s.Tasks.History) == 0
	needTokens := len(s.Tokens.Colors) == 0 && len(s.Tokens.Floats) == 0
	s.mu.RUnlock()
	if needCaps {
		if caps, cerr := cli.Capabilities(); cerr == nil {
			s.mu.Lock()
			s.Capabilities = caps
			s.mu.Unlock()
		}
	}
	switch tab {
	case TabL1:
		err = s.refreshL1Data()
	case TabPerf:
		nextIdx, updateIdx, err = s.refreshPerfData(false)
		if s.PerfSubView != nil && s.PerfSubView.Peek() == "tasks" {
			_ = s.refreshTasksData()
		}
	case TabControls:
		if cerr := s.refreshControlsData(); cerr != nil {
			err = cerr
		}
		if aerr := s.refreshAuditsData(); aerr != nil && err == nil {
			err = aerr
		}
		if verr := s.refreshVaultData(); verr != nil && err == nil {
			err = verr
		}
	case TabVault:
		err = s.refreshVaultData()
	default:
		if terr := s.refreshTreeData(true); terr != nil {
			err = terr
		}
		if needAudit {
			if lerr := s.refreshAuditLayoutData(); lerr != nil && err == nil {
				err = lerr
			}
		}
		if s.ActiveLens != nil {
			switch s.ActiveLens.Peek() {
			case LensL0:
				_ = s.refreshCapturesAndDump()
			case LensL1:
				_ = s.refreshL1Data()
			}
		}
		if needTokens {
			var toks TokenSnapshot
			if tokErr := cli.DoJSON("token list", &toks); tokErr == nil {
				s.mu.Lock()
				s.Tokens = toks
				s.mu.Unlock()
			}
		}
		if needTasks {
			_ = s.refreshTasksData()
		}
	}
	s.mu.Lock()
	s.LastSync = time.Now()
	if err != nil {
		s.LastError = err.Error()
	} else {
		s.LastError = ""
	}
	s.mu.Unlock()
	return nextIdx, updateIdx, err
}

func (s *Store) refreshTreeData(includeOverrides bool) error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var nodes []ui.DevNodeInfo
	if err := cli.DoJSON("tree", &nodes); err != nil {
		return err
	}
	byID := make(map[uint64]ui.DevNodeInfo, len(nodes))
	children := make(map[uint64][]uint64, len(nodes))
	var roots []uint64
	for _, n := range nodes {
		id := uint64(n.ID)
		byID[id] = n
		pid := uint64(n.Parent)
		if pid == 0 {
			roots = append(roots, id)
		} else {
			children[pid] = append(children[pid], id)
		}
	}
	var ov ctl.NodeOverrideResult
	if includeOverrides {
		_ = cli.DoJSON("node override", &ov)
	}
	warns, hasWarns := fetchWarningsFromClient(cli)

	s.mu.Lock()
	s.Nodes = nodes
	s.NodeByID = byID
	s.NodeChildren = children
	s.RootIDs = roots
	if includeOverrides {
		s.Overrides = ov
	}
	if hasWarns {
		s.Warnings = warns
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshAuditLayoutData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var layout ctl.AuditLayoutResult
	err := cli.DoJSON(ctl.CmdAudit+" layout", &layout)
	if err == nil {
		s.mu.Lock()
		s.AuditLayout = layout
		s.mu.Unlock()
	}
	return err
}

func (s *Store) refreshL1Data() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var bundle ctl.L1Bundle
	if err := cli.DoJSON(ctl.CmdL1, &bundle); err != nil {
		return err
	}
	var xray ctl.XrayBundle
	_ = cli.DoJSON(ctl.CmdXray, &xray)
	var mot MotionClockState
	motErr := cli.DoJSON("motion", &mot)
	warns, hasWarns := fetchWarningsFromClient(cli)

	s.mu.Lock()
	s.L1State = bundle
	if motErr == nil {
		s.Motion = mot
	}
	if hasWarns {
		s.Warnings = warns
	}
	if xray.Telemetry.ItemCount > 0 || xray.SceneStore != nil || len(xray.Passes) > 0 || len(xray.RecentScopes) > 0 || xray.Atlas != nil {
		s.Xray = xray
	}
	if atlasSnap, ok := atlasSnapshotFromCtl(xray.Atlas); ok {
		s.Atlas = atlasSnap
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshPerfData(includeCaptures bool) (int, bool, error) {
	cli := s.Client()
	if cli == nil {
		return 0, false, nil
	}
	var err error
	if s.PerfRecording == nil || s.PerfRecording.Peek() {
		var rawFrames []struct {
			probe.FrameRecord
			Host *ctl.HostFrameTiming `json:"host"`
		}
		if ferr := cli.DoJSON("frames --limit=240", &rawFrames); ferr != nil {
			err = ferr
		} else {
			frames := make([]probe.FrameRecord, 0, len(rawFrames))
			timings := make(map[uint64]ctl.HostFrameTiming, len(rawFrames))
			for _, rf := range rawFrames {
				fr := rf.FrameRecord
				if fr.Seq == 0 && fr.Frame > 0 {
					fr.Seq = fr.Frame
				}
				if rf.Host != nil && fr.Seq != 0 {
					timings[fr.Seq] = *rf.Host
				}
				frames = append(frames, fr)
			}
			s.mu.Lock()
			s.Frames = frames
			s.HostTimings = timings
			s.mu.Unlock()
		}
	}

	var jb ctl.JankBundleResult
	if jerr := cli.DoJSON(ctl.CmdJank+" bundle --limit=64", &jb); jerr == nil {
		s.mu.Lock()
		s.JankBundle = jb
		s.mu.Unlock()
	}

	if includeCaptures {
		_ = s.refreshCapturesAndDump()
	} else {
		s.mu.RLock()
		hasCaps := len(s.Captures) > 0
		s.mu.RUnlock()
		if !hasCaps {
			_ = s.refreshCapturesAndDump()
		}
	}

	var xray ctl.XrayBundle
	if xerr := cli.DoJSON(ctl.CmdXray, &xray); xerr == nil {
		s.mu.Lock()
		s.Xray = xray
		if atlasSnap, ok := atlasSnapshotFromCtl(xray.Atlas); ok {
			s.Atlas = atlasSnap
		}
		s.mu.Unlock()
	}
	if warns, ok := fetchWarningsFromClient(cli); ok {
		s.mu.Lock()
		s.Warnings = warns
		s.mu.Unlock()
	}

	s.mu.RLock()
	capLen := len(s.Captures)
	s.mu.RUnlock()
	curIdx := -1
	if s.SelectedCaptureIdx != nil {
		curIdx = s.SelectedCaptureIdx.Peek()
	}
	if capLen > 0 && (curIdx < 0 || curIdx >= capLen) {
		return capLen - 1, true, err
	}
	return curIdx, false, err
}

func (s *Store) refreshCapturesAndDump() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var caps []ctl.FrameCaptureSummary
	if err := cli.DoJSON(ctl.CmdCapture+" list", &caps); err != nil {
		return err
	}
	var dump ctl.FrameCaptureDump
	_ = cli.DoJSON(ctl.CmdXray+" dump", &dump)

	s.mu.Lock()
	s.Captures = caps
	if len(caps) > 0 {
		s.ActiveCapture = caps[len(caps)-1]
	} else {
		s.ActiveCapture = ctl.FrameCaptureSummary{}
	}
	if dump.Summary.CaptureID != 0 || len(dump.Items) > 0 || len(dump.Spans) > 0 {
		s.ActiveDump = dump
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshXrayData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var xray ctl.XrayBundle
	if err := cli.DoJSON(ctl.CmdXray, &xray); err != nil {
		return err
	}
	s.mu.Lock()
	s.Xray = xray
	if atlasSnap, ok := atlasSnapshotFromCtl(xray.Atlas); ok {
		s.Atlas = atlasSnap
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshTasksData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var tasks ctl.TasksResult
	if err := cli.DoJSON(ctl.CmdTasks, &tasks); err != nil {
		return err
	}
	s.mu.Lock()
	s.Tasks = tasks
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshControlsData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var env EnvState
	err := cli.DoJSON("env", &env)
	var inp ctl.ExplainInputResult
	_ = cli.DoJSON(ctl.CmdInput+" --limit=32", &inp)
	var toks TokenSnapshot
	tokErr := cli.DoJSON("token list", &toks)
	var mot MotionClockState
	motErr := cli.DoJSON("motion", &mot)
	var ov struct {
		Overlay string `json:"overlay"`
	}
	ovErr := cli.DoJSON(ctl.CmdProbe+" overlay", &ov)
	var overlayChanged, needNodes, needXray bool
	s.mu.Lock()
	if err == nil {
		s.Env = env
	}
	if tokErr == nil {
		s.Tokens = toks
	}
	if motErr == nil {
		s.Motion = mot
	}
	if ovErr == nil && ov.Overlay != "" {
		next := NormalizeOverlayMask(ov.Overlay)
		prev := NormalizeOverlayMask(s.OverlayMask)
		s.OverlayMask = next
		overlayChanged = next != prev
		if overlayChanged {
			needNodes = (next == "layout" || next == "hits" || next == "rebuilds" || next == "all") && len(s.Nodes) == 0
			needXray = (next == "rebuilds" || next == "all") && len(s.Xray.RecentScopes) == 0
		}
	}
	s.Inputs = inp
	s.mu.Unlock()
	if overlayChanged {
		if needNodes {
			_ = s.refreshTreeData(false)
		}
		if needXray {
			_ = s.refreshXrayData()
		}
		if s.OnOverlayPinsChange != nil {
			s.OnOverlayPinsChange()
		}
	}
	return err
}

func (s *Store) refreshAuditsData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	_ = s.refreshAuditLayoutData()
	var idle ctl.AuditIdleResult
	_ = cli.DoJSON(ctl.CmdAudit+" idle", &idle)
	warns, hasWarns := fetchWarningsFromClient(cli)

	s.mu.Lock()
	s.AuditIdle = idle
	if hasWarns {
		s.Warnings = warns
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshAuditParityData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	var parity ctl.AuditParityResult
	if err := cli.DoJSON(ctl.CmdAudit+" parity", &parity); err != nil {
		return err
	}
	s.mu.Lock()
	s.AuditParity = parity
	s.mu.Unlock()
	return nil
}

func (s *Store) refreshVaultData() error {
	cli := s.Client()
	if cli == nil {
		return nil
	}
	s.mu.RLock()
	hasVault := s.Capabilities.StateVault || slices.Contains(s.Capabilities.Commands, ctl.CmdVault)
	s.mu.RUnlock()
	if !hasVault {
		s.mu.Lock()
		s.VaultKeys = nil
		s.VaultBytes = 0
		s.mu.Unlock()
		return nil
	}
	var v struct {
		Keys       []string `json:"keys"`
		TotalBytes int      `json:"total_bytes"`
	}
	if err := cli.DoJSON(ctl.CmdVault+" list", &v); err != nil {
		return err
	}
	s.mu.Lock()
	s.VaultKeys = v.Keys
	s.VaultBytes = v.TotalBytes
	s.mu.Unlock()
	return nil
}

func (s *Store) captureSnapshotNowData() (ctl.FrameCaptureSummary, int, error) {
	cli := s.Client()
	if cli == nil {
		return ctl.FrameCaptureSummary{}, -1, fmt.Errorf("client unavailable")
	}
	var sum ctl.FrameCaptureSummary
	if err := cli.DoJSON(ctl.CmdCapture+" snap", &sum); err != nil {
		return ctl.FrameCaptureSummary{}, -1, err
	}
	_ = s.refreshCapturesAndDump()
	s.mu.RLock()
	idx := len(s.Captures) - 1
	s.mu.RUnlock()
	return sum, idx, nil
}

func (s *Store) CaptureSnapshotNow() error {
	sum, idx, err := s.captureSnapshotNowData()
	if err != nil {
		return err
	}
	if idx >= 0 && s.SelectedCaptureIdx != nil {
		s.SelectedCaptureIdx.Set(idx)
	}
	s.ShowToast(fmt.Sprintf("Captured frame #%d (%d items)", sum.CaptureID, sum.ItemCount))
	s.bump()
	return nil
}

func (s *Store) CaptureSnapshotAsync() {
	if s == nil {
		return
	}
	var (
		sum ctl.FrameCaptureSummary
		idx int
		err error
	)
	s.Dispatch(func() {
		sum, idx, err = s.captureSnapshotNowData()
	}, func() {
		if err != nil {
			s.recordAsyncError(err)
			s.bump()
			return
		}
		if idx >= 0 && s.SelectedCaptureIdx != nil {
			s.SelectedCaptureIdx.Set(idx)
		}
		s.ShowToast(fmt.Sprintf("Captured frame #%d (%d items)", sum.CaptureID, sum.ItemCount))
		s.bump()
	})
}

func (s *Store) InspectPixelAt(x, y float32) {
	s.Dispatch(func() {
		cli := s.Client()
		if cli == nil {
			return
		}
		var res ctl.ExplainPixelResult
		if err := cli.DoJSON(fmt.Sprintf("%s %.1f %.1f", ctl.CmdPixel, x, y), &res); err == nil {
			s.mu.Lock()
			s.PixelExplain = res
			s.mu.Unlock()
		}
	}, s.bump)
}

func (s *Store) SetEnvToggle(key string, on bool) {
	val := "off"
	if on {
		val = "on"
	}
	s.mu.Lock()
	s.envOverrideActive = true
	s.mu.Unlock()
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(fmt.Sprintf("env %s %s", key, val))
			_ = s.refreshControlsData()
		}
	}, s.bump)
}

func (s *Store) SetScaleOverride(scale float64) {
	s.mu.Lock()
	s.envOverrideActive = true
	s.mu.Unlock()
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(fmt.Sprintf("env scale %.2f", scale))
			_ = s.refreshControlsData()
		}
	}, s.bump)
}

func (s *Store) ToggleCallsites(on bool) {
	s.CallsitesEnabled.Set(on)
	arg := "off"
	if on {
		arg = "on"
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(ctl.CmdCallsites + " " + arg)
		}
	}, s.bump)
}

func (s *Store) SetScrubLimit(maxItems, maxSpans int) {
	if s == nil {
		return
	}
	s.ScrubMaxItem.Set(maxItems)
	s.ScrubMaxSpan.Set(maxSpans)
	if maxItems < 0 && maxSpans < 0 {
		if s.OnScrubChange != nil {
			s.OnScrubChange(0, -1, -1)
			s.bump()
			return
		}
		s.Dispatch(func() {
			if cli := s.Client(); cli != nil {
				_, _ = cli.Command(ctl.CmdCapture + " exit")
			}
		}, s.bump)
		return
	}

	capID := s.activeCaptureID()
	if capID != 0 {
		if s.OnScrubChange != nil {
			s.OnScrubChange(capID, maxItems, maxSpans)
			s.bump()
			return
		}
		s.Dispatch(func() {
			if cli := s.Client(); cli != nil {
				_, _ = cli.Command(fmt.Sprintf("%s scrub %d %d %d", ctl.CmdCapture, capID, maxItems, maxSpans))
			}
		}, s.bump)
		return
	}

	// No capture exists yet: take one off the main thread, then apply scrub once.
	var (
		sum      ctl.FrameCaptureSummary
		idx      int
		capErr   error
		resolved uint64
	)
	hasLocalScrub := s.OnScrubChange != nil
	s.Dispatch(func() {
		sum, idx, capErr = s.captureSnapshotNowData()
		if capErr != nil {
			return
		}
		resolved = s.activeCaptureID()
		if !hasLocalScrub && resolved != 0 {
			if cli := s.Client(); cli != nil {
				_, _ = cli.Command(fmt.Sprintf("%s scrub %d %d %d", ctl.CmdCapture, resolved, maxItems, maxSpans))
			}
		}
	}, func() {
		if capErr != nil {
			s.recordAsyncError(capErr)
			s.bump()
			return
		}
		if idx >= 0 && s.SelectedCaptureIdx != nil {
			s.SelectedCaptureIdx.Set(idx)
		}
		if sum.CaptureID != 0 {
			s.ShowToast(fmt.Sprintf("Captured frame #%d (%d items)", sum.CaptureID, sum.ItemCount))
		}
		if hasLocalScrub && resolved != 0 {
			s.OnScrubChange(resolved, maxItems, maxSpans)
		}
		s.bump()
	})
}

func (s *Store) activeCaptureID() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ActiveCapture.CaptureID != 0 {
		return s.ActiveCapture.CaptureID
	}
	if len(s.Captures) > 0 {
		return s.Captures[len(s.Captures)-1].CaptureID
	}
	return 0
}

var _ = strings.TrimSpace
