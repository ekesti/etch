package devtools

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"ekesti.dev/etch/internal/devhost/widgets"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func (s *Store) ExitScrub() {
	if s == nil {
		return
	}
	if s.ScrubMaxItem.Peek() < 0 && s.ScrubMaxSpan.Peek() < 0 {
		return
	}
	s.SetScrubLimit(-1, -1)
	s.bump()
}

func (s *Store) buildPerfTraceJSON() (txt, toast string, err error) {
	if s == nil {
		return "", "", fmt.Errorf("store is nil")
	}
	s.mu.RLock()
	frames := slices.Clone(s.Frames)
	janks := s.JankBundle
	janks.Frames = slices.Clone(s.JankBundle.Frames)
	caps := slices.Clone(s.Captures)
	activeCap := s.ActiveCapture
	l1 := s.L1State
	xray := s.Xray
	s.mu.RUnlock()

	sliceLabel := "all"
	exportFrames := frames
	if s.TimelineSelection != nil {
		sel := s.TimelineSelection.Peek().Normalized(len(frames))
		if sel.Active {
			exportFrames = frames[sel.Start : sel.End+1]
			sliceLabel = fmt.Sprintf("%d..%d", sel.Start+1, sel.End+1)
		}
	}

	payloadStruct := struct {
		ExportedAt    string                    `json:"exported_at"`
		Slice         string                    `json:"slice"`
		FrameCount    int                       `json:"frame_count"`
		Frames        []probe.FrameRecord       `json:"frames"`
		JankBundle    ctl.JankBundleResult      `json:"jank_bundle"`
		Captures      []ctl.FrameCaptureSummary `json:"captures,omitempty"`
		ActiveCapture ctl.FrameCaptureSummary   `json:"active_capture,omitzero"`
		L1State       ctl.L1Bundle              `json:"l1_bundle,omitzero"`
		Xray          ctl.XrayBundle            `json:"xray,omitzero"`
	}{
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		Slice:         sliceLabel,
		FrameCount:    len(exportFrames),
		Frames:        exportFrames,
		JankBundle:    janks,
		Captures:      caps,
		ActiveCapture: activeCap,
		L1State:       l1,
		Xray:          xray,
	}
	raw, err := json.Marshal(payloadStruct, ctl.JSONOptions(), jsontext.WithIndent("  "))
	if err != nil {
		return "", "", err
	}
	toast = fmt.Sprintf("Copied Perf JSON (%d frames [%s], %d janks · %.1f KB)",
		len(exportFrames), sliceLabel, len(janks.Frames), float64(len(raw))/1024.0)
	return string(raw), toast, nil
}

func (s *Store) ExportPerfTraceJSON() (string, error) {
	txt, toast, err := s.buildPerfTraceJSON()
	if err != nil {
		return "", err
	}
	s.CopyText(txt, toast)
	return txt, nil
}

// ExportPerfTraceJSONAsync marshals the Perf trace off the main thread and copies it
// to the OS clipboard on the main thread inside onDone.
func (s *Store) ExportPerfTraceJSONAsync() {
	if s == nil {
		return
	}
	var txt, toast string
	var err error
	s.Dispatch(func() {
		txt, toast, err = s.buildPerfTraceJSON()
	}, func() {
		if err != nil {
			s.recordAsyncError(err)
			return
		}
		s.CopyText(txt, toast)
	})
}

func (s *Store) buildCaptureJSON(captureID uint64) (txt, toast string, err error) {
	if s == nil {
		return "", "", fmt.Errorf("store is nil")
	}
	cli := s.Client()
	var dump ctl.FrameCaptureDump
	gotDump := false
	if cli != nil {
		cmd := ctl.CmdXray + " dump"
		if captureID != 0 {
			cmd = fmt.Sprintf("%s dump %d", ctl.CmdXray, captureID)
		}
		if err := cli.DoJSON(cmd, &dump); err == nil && (dump.Summary.CaptureID != 0 || len(dump.Items) > 0) {
			gotDump = true
		}
	}
	if !gotDump {
		s.mu.RLock()
		dump = s.ActiveDump
		if dump.Summary.CaptureID == 0 {
			dump = ctl.FrameCaptureDump{Summary: s.ActiveCapture}
		}
		s.mu.RUnlock()
	}
	raw, err := json.Marshal(dump, jsontext.WithIndent("  "))
	if err != nil {
		return "", "", err
	}
	toast = fmt.Sprintf("Copied Capture #%d (%d items, %d spans)", dump.Summary.CaptureID, len(dump.Items), len(dump.Spans))
	return string(raw), toast, nil
}

func (s *Store) ExportCaptureJSON(captureID uint64) (string, error) {
	txt, toast, err := s.buildCaptureJSON(captureID)
	if err != nil {
		return "", err
	}
	s.CopyText(txt, toast)
	return txt, nil
}

// ExportCaptureJSONAsync fetches/marshals capture JSON off the main thread and copies
// it to the OS clipboard on the main thread inside onDone.
func (s *Store) ExportCaptureJSONAsync(captureID uint64) {
	if s == nil {
		return
	}
	var txt, toast string
	var err error
	s.Dispatch(func() {
		txt, toast, err = s.buildCaptureJSON(captureID)
	}, func() {
		if err != nil {
			s.recordAsyncError(err)
			return
		}
		s.CopyText(txt, toast)
	})
}

func (s *Store) ApplyNodeOverride(patch ctl.NodeOverridePatch) {
	raw, err := json.Marshal(patch)
	if err != nil {
		return
	}
	s.Dispatch(func() {
		cli := s.Client()
		if cli == nil {
			return
		}
		var res ctl.NodeOverrideResult
		if err := cli.DoJSON("node override "+string(raw), &res); err == nil {
			s.mu.Lock()
			s.Overrides = res
			s.mu.Unlock()
		}
		_ = s.refreshTreeData(true)
	}, s.bump)
}

func (s *Store) ClearNodeOverride(nodeID uint64) {
	s.Dispatch(func() {
		cli := s.Client()
		if cli == nil {
			return
		}
		cmd := "node clear"
		if nodeID != 0 {
			cmd = fmt.Sprintf("node reset %d", nodeID)
		}
		var res ctl.NodeOverrideResult
		if err := cli.DoJSON(cmd, &res); err == nil {
			s.mu.Lock()
			s.Overrides = res
			s.mu.Unlock()
		}
		_ = s.refreshTreeData(true)
	}, s.bump)
}

func (s *Store) ClearVault() {
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(ctl.CmdVault + " clear")
			_ = s.refreshVaultData()
		}
	}, func() {
		s.ShowToast("Cleared Session State Vault")
		s.bump()
	})
}

func (s *Store) OverrideForNode(id uint64) (ctl.NodeOverridePatch, bool) {
	if s == nil || id == 0 {
		return ctl.NodeOverridePatch{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.Overrides.Active {
		if p.NodeID == id {
			return p, true
		}
	}
	return ctl.NodeOverridePatch{}, false
}

func (s *Store) FocusNodeUpstream(id uint64) {
	if s == nil || id == 0 {
		return
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(fmt.Sprintf("%s focus %d", ctl.CmdNode, id))
			_ = s.refreshTreeData(false)
		}
	}, s.bump)
}

func (s *Store) ApplyColorToken(name, hex string) {
	if s == nil || name == "" {
		return
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(fmt.Sprintf("token set %s %s", name, hex))
		}
	}, s.bump)
}

func (s *Store) ApplyFloatToken(name string, v float32) {
	if s == nil || name == "" {
		return
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(fmt.Sprintf("token set %s %.3f", name, v))
		}
	}, s.bump)
}

func (s *Store) TasksForScope(scopeID uint32) (active []ctl.TaskInfo, hist []ctl.TaskInfo) {
	if s == nil || scopeID == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.Tasks.Active {
		if uint32(t.ScopeID) == scopeID {
			active = append(active, t)
		}
	}
	for _, t := range s.Tasks.History {
		if uint32(t.ScopeID) == scopeID {
			hist = append(hist, t)
		}
	}
	return active, hist
}

func (s *Store) RefreshL1() {
	if s == nil {
		return
	}
	s.Dispatch(func() {
		_ = s.refreshL1Data()
	}, s.bump)
}

func (s *Store) HasL1State() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.L1State.Surface.Viewport[0] > 0 || s.L1State.Surface.Viewport[1] > 0 || len(s.L1State.Channels) > 0
}

func (s *Store) JumpToTasks() {
	if s == nil {
		return
	}
	s.JumpTo(TabPerf, "tasks", "", "Elements Props")
	s.RefreshMask(RefreshMaskTasks)
}

func (s *Store) JumpToL1() {
	if s == nil {
		return
	}
	s.JumpTo(TabL1, "", "", "Elements L0")
	s.RefreshMask(RefreshMaskL1)
}

var _ = strings.TrimSpace

func (s *Store) SyncTimelineViewport(vp widgets.TimelineViewport) {
	if s == nil {
		return
	}
	if s.TimelineViewport != nil {
		s.TimelineViewport.Set(vp)
	}
	if s.PerfLive != nil && s.PerfLive.Peek() != vp.FollowLive {
		s.PerfLive.Set(vp.FollowLive)
	}
	if s.PerfZoomWindow != nil && vp.Span > 0 {
		s.PerfZoomWindow.Set(max(int(math.Round(vp.Span)), 8))
	}
}

func (s *Store) ClearPerf() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.Frames = nil
	s.JankBundle.Frames = nil
	s.mu.Unlock()
	if s.SelectedPerfFrame != nil {
		s.SelectedPerfFrame.Set(-1)
	}
	if s.SelectedJankSeq != nil {
		s.SelectedJankSeq.Set(0)
	}
	if s.TimelineSelection != nil {
		s.TimelineSelection.Set(widgets.TimelineSelection{})
	}
	s.bump()
}

func (s *Store) SelectJank(seq uint64) {
	if s != nil && s.SelectedJankSeq != nil {
		s.SelectedJankSeq.Set(seq)
	}
}

func (s *Store) JumpToCapture(captureID uint64) {
	if s == nil || captureID == 0 {
		return
	}
	s.mu.Lock()
	idx := -1
	for i, c := range s.Captures {
		if c.CaptureID == captureID {
			idx = i
			s.ActiveCapture = c
			break
		}
	}
	s.mu.Unlock()
	if idx >= 0 && s.SelectedCaptureIdx != nil {
		s.SelectedCaptureIdx.Set(idx)
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			var dump ctl.FrameCaptureDump
			if err := cli.DoJSON(fmt.Sprintf("%s dump %d", ctl.CmdXray, captureID), &dump); err == nil && (dump.Summary.CaptureID != 0 || len(dump.Items) > 0) {
				s.mu.Lock()
				s.ActiveCapture = dump.Summary
				s.ActiveDump = dump
				s.mu.Unlock()
			}
		}
	}, func() {
		s.JumpTo(TabPerf, "scrubber", fmt.Sprintf("Cap #%d", captureID), "Perf")
	})
}

func (s *Store) JumpToElement(nodeID uint64) {
	if s == nil || nodeID == 0 {
		return
	}
	s.SelectNode(nodeID)
	s.JumpTo(TabElements, "", fmt.Sprintf("node:%d", nodeID), "Perf")
}

func (s *Store) JumpToScope(scopeID uint32) {
	if s == nil || scopeID == 0 {
		return
	}
	var targetID uint64
	s.mu.RLock()
	for _, n := range s.Nodes {
		if n.ScopeID == scopeID {
			targetID = uint64(n.ID)
			break
		}
	}
	s.mu.RUnlock()
	if targetID != 0 {
		s.SelectNode(targetID)
		s.JumpTo(TabElements, "", fmt.Sprintf("node:%d", targetID), fmt.Sprintf("Scope S%d", scopeID))
		return
	}
	s.TreeFilter.Set(fmt.Sprintf("scope:%d", scopeID))
	s.SetTab(TabElements)
}

func (s *Store) RefreshTasks() {
	if s != nil {
		s.RefreshMask(RefreshMaskTasks)
	}
}

func (s *Store) ClearTaskHistory() {
	if s == nil {
		return
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, _ = cli.Command(ctl.CmdTasks + " clear")
			_ = s.refreshTasksData()
		}
	}, s.bump)
}

func (s *Store) JumpToAtlas(sourceLabel string) {
	if s != nil {
		s.JumpTo(TabPerf, "atlas", "atlas-panel", nonEmptyOr(sourceLabel, "Perf"))
	}
}

func (s *Store) SetEnv(spec string) error {
	trimmed := strings.TrimSpace(spec)
	if s == nil || trimmed == "" {
		return nil
	}
	s.mu.Lock()
	if strings.EqualFold(trimmed, "reset") {
		s.envOverrideActive = false
	} else {
		s.envOverrideActive = true
	}
	s.mu.Unlock()
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			_, err := cli.Command("env " + spec)
			if isAsync {
				asyncErr = err
			} else {
				syncErr = err
			}
			_ = s.refreshControlsData()
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) ToggleMotionPause() error {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	paused := s.Motion.Paused
	s.mu.RUnlock()
	cmd := "motion pause"
	if paused {
		cmd = "motion resume"
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			var mot MotionClockState
			if err := cli.DoJSON(cmd, &mot); err == nil {
				s.mu.Lock()
				s.Motion = mot
				s.mu.Unlock()
			} else if isAsync {
				asyncErr = err
			} else {
				syncErr = err
			}
			_ = s.refreshL1Data()
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) SetMotionScale(scale float64) error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			var mot MotionClockState
			if err := cli.DoJSON(fmt.Sprintf("motion scale %.3g", scale), &mot); err == nil {
				s.mu.Lock()
				s.Motion = mot
				s.mu.Unlock()
			} else if isAsync {
				asyncErr = err
			} else {
				syncErr = err
			}
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) StepMotion() error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			var mot MotionClockState
			if err := cli.DoJSON("motion step 16ms", &mot); err == nil {
				s.mu.Lock()
				s.Motion = mot
				s.mu.Unlock()
			} else if isAsync {
				asyncErr = err
			} else {
				syncErr = err
			}
			_ = s.refreshL1Data()
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) SetOverlayMask(mode string) error {
	if s == nil {
		return nil
	}
	norm := NormalizeOverlayMask(mode)
	s.mu.Lock()
	s.OverlayMask = norm
	needNodes := (norm == "layout" || norm == "hits" || norm == "rebuilds" || norm == "all") && len(s.Nodes) == 0
	needXray := (norm == "rebuilds" || norm == "all") && len(s.Xray.RecentScopes) == 0
	s.mu.Unlock()
	if s.OnOverlayPinsChange != nil {
		s.OnOverlayPinsChange()
	}
	s.bump()
	var (
		rpcErr     error
		didRefresh bool
	)
	isAsync := s.RunAsync != nil
	s.Dispatch(func() {
		cli := s.Client()
		if cli == nil {
			return
		}
		_, err := cli.Command(ctl.CmdProbe + " overlay " + norm)
		if !isAsync {
			rpcErr = err
		}
		if needNodes {
			if err := s.refreshTreeData(false); err == nil {
				s.mu.RLock()
				hasNodes := len(s.Nodes) > 0
				s.mu.RUnlock()
				if hasNodes {
					didRefresh = true
				}
			}
		}
		if needXray {
			if err := s.refreshXrayData(); err == nil {
				s.mu.RLock()
				hasScopes := len(s.Xray.RecentScopes) > 0
				s.mu.RUnlock()
				if hasScopes {
					didRefresh = true
				}
			}
		}
	}, func() {
		if didRefresh && s.OnOverlayPinsChange != nil {
			s.OnOverlayPinsChange()
		}
		s.bump()
	})
	return rpcErr
}

func (s *Store) PinnedFlexCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := len(s.PinnedFlexIDs)
	s.mu.RUnlock()
	return n
}

func (s *Store) ClearPinnedFlex() {
	if s == nil {
		return
	}
	s.mu.Lock()
	clear(s.PinnedFlexIDs)
	s.mu.Unlock()
	if s.PinnedFlexRev != nil {
		s.PinnedFlexRev.Set(s.PinnedFlexRev.Peek() + 1)
	}
	if s.OnOverlayPinsChange != nil {
		s.OnOverlayPinsChange()
	}
	s.bump()
}

func (s *Store) SetShowAuditOverlay(on bool) {
	if s == nil {
		return
	}
	if s.ShowAuditOverlay != nil {
		s.ShowAuditOverlay.Set(on)
	}
	if s.OnOverlayPinsChange != nil {
		s.OnOverlayPinsChange()
	}
	s.bump()
}

func (s *Store) RefreshAudits() error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		err := s.refreshAuditsData()
		if isAsync {
			asyncErr = err
		} else {
			syncErr = err
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

// RunParityAudit explicitly runs the heavyweight GPU-vs-software pixel parity
// audit on demand rather than automatically during TabControls refresh.
func (s *Store) RunParityAudit() error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		err := s.refreshAuditParityData()
		if isAsync {
			asyncErr = err
		} else {
			syncErr = err
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) RefreshControls() error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		err := s.refreshControlsData()
		_ = s.refreshAuditsData()
		if isAsync {
			asyncErr = err
		} else {
			syncErr = err
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) RefreshVault() error {
	if s == nil {
		return nil
	}
	isAsync := s.RunAsync != nil
	var (
		syncErr  error
		asyncErr error
	)
	s.Dispatch(func() {
		err := s.refreshVaultData()
		if isAsync {
			asyncErr = err
		} else {
			syncErr = err
		}
	}, func() {
		if isAsync && asyncErr != nil {
			s.recordAsyncError(asyncErr)
		}
		s.bump()
	})
	return syncErr
}

func (s *Store) JumpToJank(seq uint64) {
	if s == nil {
		return
	}
	if seq != 0 && s.SelectedJankSeq != nil {
		s.SelectedJankSeq.Set(seq)
	}
	s.JumpTo(TabPerf, "jank", "", "L1 Runtime")
}

func (s *Store) JumpToL1Section(section, sourceLabel string) {
	if s == nil {
		return
	}
	s.JumpTo(TabL1, "", section, nonEmptyOr(sourceLabel, "Perf"))
}

func (s *Store) JumpToWarnings(sourceLabel string) {
	if s == nil {
		return
	}
	s.JumpTo(TabControls, "", "controls-warnings", nonEmptyOr(sourceLabel, "DevTools"))
	s.RefreshMask(RefreshMaskControls)
}

func (s *Store) ClearWarnings() {
	if s == nil {
		return
	}
	s.Dispatch(func() {
		if cli := s.Client(); cli != nil {
			var res ctl.DevWarningsResult
			_ = cli.DoJSON(ctl.CmdWarnings+" clear", &res)
			s.mu.Lock()
			s.Warnings = res
			s.mu.Unlock()
		}
	}, s.bump)
}
