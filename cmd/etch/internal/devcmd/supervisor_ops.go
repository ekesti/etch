package devcmd

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/buildcmd"
	"ekesti.dev/etch/cmd/etch/internal/ctlcmd"
	"ekesti.dev/etch/cmd/etch/internal/i18ncmd"
	"ekesti.dev/etch/cmd/etch/internal/term"
	"ekesti.dev/etch/cmd/etch/internal/tier0"
	"ekesti.dev/etch/internal/devparam"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func (s *devSupervisor) cancelInFlightBuild() {
	s.buildCancelMu.Lock()
	cancel := s.buildCancel
	s.buildCancel = nil
	s.buildCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *devSupervisor) compile(parent context.Context, outPath string) (string, error) {
	s.cancelInFlightBuild()
	ctx, cancel := context.WithCancel(parent)
	s.buildCancelMu.Lock()
	s.buildCancel = cancel
	s.buildCancelMu.Unlock()
	defer cancel()

	args := []string{"build"}
	buildTags := s.cfg.Tags
	if s.tier0 != nil {
		if ovPath, _, oerr := s.tier0.PrepareOverlay(ctx); oerr == nil && ovPath != "" {
			buildTags = tier0.BuildTags(buildTags)
			args = append(args, "-overlay", ovPath)
		}
	}
	if buildTags != "" {
		args = append(args, "-tags", buildTags)
	}
	args = append(args, "-o", outPath, s.cfg.Pkg)

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = s.cfg.WorkDir
	cmd.Env = devBuildEnv(os.Environ(), s.cfg.WorkDir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// devBuildEnv enforces Etch's pure-Go CGO_ENABLED=0 build contract and keeps
// PWD aligned with cmd.Dir so `go build -overlay` matches canonical file paths.
func devBuildEnv(env []string, workDir string) []string {
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if strings.HasPrefix(entry, "CGO_ENABLED=") || strings.HasPrefix(entry, "PWD=") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "CGO_ENABLED=0")
	if workDir != "" {
		out = append(out, "PWD="+workDir)
	}
	return out
}

func (s *devSupervisor) rebuildAndSwap(ctx context.Context, reason string, coldReset bool) {
	s.ui.startSpinner(reason)
	if s.cfg.OnBuilding != nil {
		s.cfg.OnBuilding(reason)
	}
	buildStart := time.Now()
	errOut, err := s.compile(ctx, s.nextBin)
	buildDur := time.Since(buildStart)
	if err != nil {
		if ctx.Err() != nil {
			s.ui.stopSpinner()
			return
		}
		s.buildErr = true
		s.ui.logError(fmt.Sprintf("compile failed in %s (keeping pid %d alive)", term.FormatDuration(buildDur), s.ChildPID()), errOut)
		if s.cfg.OnBuildError != nil {
			s.cfg.OnBuildError("Compile Error", errOut)
		}
		if s.cfg.OnBuildFailed != nil {
			s.cfg.OnBuildFailed(errOut)
		}
		return
	}
	s.buildErr = false

	swapStart := time.Now()
	var stateFile string
	if coldReset {
		s.clearReloadState()
	} else if s.cfg.ReloadState {
		stateFile = s.requestReloadState()
	}

	s.stopChildWithMode(true)
	if err := os.Rename(s.nextBin, s.activeBin); err != nil {
		s.ui.logError("binary swap failed", err.Error())
		if s.cfg.OnBuildError != nil {
			s.cfg.OnBuildError("Swap Failed", err.Error())
		}
		return
	}

	pid, err := s.startChild(stateFile)
	if err != nil {
		s.ui.logError("launch failed", err.Error())
		if s.cfg.OnBuildError != nil {
			s.cfg.OnBuildError("Launch Failed", err.Error())
		}
		return
	}
	s.reloads++
	s.reapplyDevOverrides()
	s.replayTraceAsync()
	swapDur := time.Since(swapStart)
	if s.cfg.OnSynced != nil {
		s.cfg.OnSynced(buildDur + swapDur)
	}
	s.ui.logSuccess(fmt.Sprintf("rebuilt in %s · swapped in %s %s",
		s.ui.st.BoldGreen(term.FormatDuration(buildDur)),
		s.ui.st.Cyan(term.FormatDuration(swapDur)),
		s.ui.st.Dim(fmt.Sprintf("(pid %d · #%d)", pid, s.reloads))))
	if s.cfg.OnSwap != nil {
		s.cfg.OnSwap(pid, buildDur, swapDur)
	}
}

func (s *devSupervisor) reapplyDevOverrides() {
	if !s.darkOverride && !s.rtlOverride && s.motionMode == 0 {
		return
	}
	// Child listens on ctl slightly asynchronously after App.WhenReady; retry briefly.
	go func(dark, rtl bool, mode int, addr string) {
		var cl *ctl.Client
		for range 20 {
			c, err := ctl.Dial(addr)
			if err == nil {
				cl = c
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if cl == nil {
			return
		}
		defer cl.Close()
		if dark || rtl {
			_, _ = cl.Command(fmt.Sprintf("env set dark=%t rtl=%t", dark, rtl))
		}
		switch mode {
		case 1:
			_, _ = cl.Command("motion scale 0.25")
		case 2:
			_, _ = cl.Command("motion pause")
		}
	}(s.darkOverride, s.rtlOverride, s.motionMode, s.cfg.CtlAddr)
}

func (s *devSupervisor) stopReplayTrace() {
	s.replayCancelMu.Lock()
	ch := s.replayCancel
	s.replayCancel = nil
	s.replayCancelMu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *devSupervisor) replayTraceAsync() {
	if s.replayJSON == "" || s.cfg.CtlAddr == "" {
		return
	}
	s.stopReplayTrace()
	stopCh := make(chan struct{})
	s.replayCancelMu.Lock()
	s.replayCancel = stopCh
	s.replayCancelMu.Unlock()

	go func(addr, payload string, stop <-chan struct{}) {
		deadline := time.Now().Add(5 * time.Second)
		var lastErr string
		for time.Now().Before(deadline) {
			select {
			case <-stop:
				return
			default:
			}
			cl, err := ctl.Dial(addr)
			if err != nil {
				lastErr = err.Error()
			} else {
				resp, cerr := cl.Command("trace replay " + payload)
				_ = cl.Close()
				if cerr == nil && resp.OK {
					return
				}
				if cerr != nil {
					lastErr = cerr.Error()
				} else {
					lastErr = resp.Error
				}
			}
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
		if lastErr != "" && s.cfg.Stderr != nil {
			fmt.Fprintf(s.cfg.Stderr, "etch dev: warning: --replay trace failed: %s\n", lastErr)
		}
	}(s.cfg.CtlAddr, s.replayJSON, stopCh)
}

func marshalCompactJSON(v any) (string, error) {
	b, err := json.Marshal(v, ctl.JSONOptions())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (s *devSupervisor) requestReloadState() string {
	cl, err := ctl.Dial(s.cfg.CtlAddr)
	if err != nil {
		return ""
	}
	defer cl.Close()

	resp, err := cl.Command("session reload-prepare noquit")
	if err != nil || !resp.OK || len(resp.Data) == 0 || string(resp.Data) == "null" {
		return ""
	}
	s.stateSeq++
	statePath := filepath.Join(s.tmpDir, fmt.Sprintf("reload-state-%d.json", s.stateSeq))
	if err := os.WriteFile(statePath, resp.Data, 0o600); err != nil {
		return ""
	}
	return statePath
}

func (s *devSupervisor) clearReloadState() {
	if cl, err := ctl.Dial(s.cfg.CtlAddr); err == nil {
		_, _ = cl.Command("session reload-clear")
		cl.Close()
	}
	if s.cfg.OnClearVault != nil {
		s.cfg.OnClearVault()
	}
}

func (s *devSupervisor) startHotPatch() func(ok bool, dur time.Duration) {
	if s.cfg.OnBeginHotPatch != nil {
		s.cfg.OnBeginHotPatch()
	}
	return func(ok bool, dur time.Duration) {
		if ok {
			if s.cfg.OnSynced != nil {
				s.cfg.OnSynced(dur)
			}
		} else if s.cfg.OnCancelHotPatch != nil {
			s.cfg.OnCancelHotPatch()
		}
	}
}

func (s *devSupervisor) applyTier0Patches(patches []devparam.Patch) (bool, string) {
	payload, err := json.Marshal(patches)
	if err != nil {
		return false, err.Error()
	}
	finish := s.startHotPatch()
	applied := false
	var dur time.Duration
	defer func() { finish(applied, dur) }()

	start := time.Now()
	cl, err := ctl.Dial(s.cfg.CtlAddr)
	if err != nil {
		return false, "ctl unreachable"
	}
	defer cl.Close()

	resp, err := cl.Command("devparam patch " + string(payload))
	if err != nil || !resp.OK {
		msg := ""
		if err != nil {
			msg = err.Error()
		} else {
			msg = resp.Error
		}
		return false, msg
	}
	var out struct {
		Applied int    `json:"applied"`
		Stale   bool   `json:"stale"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		return false, err.Error()
	}
	if out.Stale || out.Applied <= 0 {
		return false, out.Reason
	}
	if s.tier0 != nil {
		s.tier0.CommitPatches(patches)
	}
	dur = time.Since(start)
	applied = true
	s.reloads++
	if s.cfg.OnTier0Patch != nil {
		s.cfg.OnTier0Patch(out.Applied, dur)
	}
	s.ui.logAction("tier 0", fmt.Sprintf("hot-patched %d literal(s) in %s %s",
		out.Applied, s.ui.st.BoldCyan(term.FormatDuration(dur)), s.ui.st.Dim("(0 rebuilds)")))
	return true, ""
}

func (s *devSupervisor) applyTokenFiles(paths []string) {
	merged := make(map[string]any)
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			s.ui.logWarn(fmt.Sprintf("read token file %s: %v", p, err))
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			s.ui.logWarn(fmt.Sprintf("invalid token JSON %s: %v", p, err))
			continue
		}
		for k, v := range m {
			merged[k] = v
		}
	}
	if len(merged) == 0 {
		return
	}
	payload, err := json.Marshal(merged)
	if err != nil {
		return
	}
	finish := s.startHotPatch()
	applied := false
	var dur time.Duration
	defer func() { finish(applied, dur) }()

	start := time.Now()
	cl, err := ctl.Dial(s.cfg.CtlAddr)
	if err != nil {
		s.ui.logWarn(fmt.Sprintf("token push skipped (ctl unreachable): %v", err))
		return
	}
	defer cl.Close()

	resp, err := cl.Command("token apply " + string(payload))
	if err != nil || !resp.OK {
		msg := ""
		if !resp.OK {
			msg = resp.Error
		}
		s.ui.logError("token apply failed", fmt.Sprintf("%v %s", err, msg))
		return
	}
	dur = time.Since(start)
	applied = true
	s.ui.logAction("tokens", fmt.Sprintf("hot-patched %d key(s) in %s %s",
		len(merged), s.ui.st.BoldCyan(term.FormatDuration(dur)), s.ui.st.Dim("(0 rebuilds)")))
}

func (s *devSupervisor) ctlSimple(cmdLine string) (ctl.Response, error) {
	if s.ctlFn != nil {
		return s.ctlFn(cmdLine)
	}
	cl, err := ctl.Dial(s.cfg.CtlAddr)
	if err != nil {
		return ctl.Response{}, err
	}
	defer cl.Close()
	return cl.Command(cmdLine)
}

func (s *devSupervisor) cycleOverlay() {
	s.overlayIx = (s.overlayIx + 1) % len(overlayCycleOrder)
	next := overlayCycleOrder[s.overlayIx]
	resp, err := s.ctlSimple("probe overlay set " + next)
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("overlay %s failed: %v %s", next, err, resp.Error))
		return
	}
	s.cfg.Overlay = next
	s.ui.logAction("overlay", s.ui.st.BoldYellow(next))
}

func (s *devSupervisor) toggleDark() {
	s.darkOverride = !s.darkOverride
	resp, err := s.ctlSimple(fmt.Sprintf("env set dark=%t", s.darkOverride))
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("env dark toggle failed: %v %s", err, resp.Error))
		return
	}
	label := "light"
	if s.darkOverride {
		label = "dark"
	}
	s.ui.logAction("theme", s.ui.st.Magenta(label))
}

func (s *devSupervisor) toggleRTL() {
	s.rtlOverride = !s.rtlOverride
	resp, err := s.ctlSimple(fmt.Sprintf("env set rtl=%t", s.rtlOverride))
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("env rtl toggle failed: %v %s", err, resp.Error))
		return
	}
	label := "ltr"
	if s.rtlOverride {
		label = "rtl"
	}
	s.ui.logAction("direction", s.ui.st.Cyan(label))
}

func (s *devSupervisor) cycleMotion() {
	s.motionMode = (s.motionMode + 1) % 3
	var cmd, label string
	switch s.motionMode {
	case 0:
		cmd, label = "motion resume", "1.0x (resumed)"
		if resp, err := s.ctlSimple("motion scale 1.0"); err != nil || !resp.OK {
			s.ui.logWarn(fmt.Sprintf("motion scale failed: %v %s", err, resp.Error))
			return
		}
	case 1:
		cmd, label = "motion scale 0.25", "0.25x slow-mo"
		_, _ = s.ctlSimple("motion resume")
	case 2:
		cmd, label = "motion pause", "paused (press s to step)"
	}
	resp, err := s.ctlSimple(cmd)
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("motion update failed: %v %s", err, resp.Error))
		return
	}
	s.ui.logAction("motion", s.ui.st.Yellow(label))
}

func (s *devSupervisor) stepMotion() {
	if s.motionMode != 2 {
		s.motionMode = 2
		_, _ = s.ctlSimple("motion pause")
	}
	resp, err := s.ctlSimple("motion step 16.67")
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("motion step failed: %v %s", err, resp.Error))
		return
	}
	s.ui.logAction("motion", s.ui.st.Cyan("step +16.67ms"))
}

func (s *devSupervisor) printProbeSummary() {
	resp, err := s.ctlSimple("summary")
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("probe summary failed: %v %s", err, resp.Error))
		return
	}
	memResp, memErr := s.ctlSimple("memory gc")
	s.ui.stopSpinner()
	out := ctlcmd.FormatSummaryHuman(resp.Data, s.ui.st)
	if memErr == nil && memResp.OK {
		out += ctlcmd.FormatMemoryHuman(memResp.Data, s.ui.st)
	}
	s.ui.mu.Lock()
	_, _ = io.WriteString(s.ui.out, "\n"+out+"\n")
	s.ui.mu.Unlock()
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	for i, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		k := kv[:eq]
		match := k == key
		if runtime.GOOS == "windows" {
			match = strings.EqualFold(k, key)
		}
		if match {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

func (s *devSupervisor) buildChildEnv(base []string, statePath string) []string {
	env := slices.Clone(base)
	env = setEnvVar(env, "ETCH_DEV", "1")
	env = setEnvVar(env, "ETCH_DEV_SUPERVISED", "1")
	env = setEnvVar(env, "ETCH_DEV_CTL", s.cfg.CtlAddr)
	env = setEnvVar(env, "ETCH_PROBE_ADDR", s.cfg.CtlAddr)
	env = setEnvVar(env, "ETCH_PROBE", s.cfg.ProbeMask)
	env = setEnvVar(env, "ETCH_PROBE_OVERLAY", s.cfg.Overlay)
	if s.cfg.LiveHostAddr != "" {
		env = setEnvVar(env, "ETCH_DEV_HOST", s.cfg.LiveHostAddr)
	}
	if statePath != "" {
		env = setEnvVar(env, "ETCH_DEV_STATE", statePath)
	}
	return env
}

func (s *devSupervisor) startChild(statePath string) (int, error) {
	cmd := exec.Command(s.activeBin, s.cfg.AppArgs...)
	cmd.Dir = s.cfg.WorkDir
	cmd.Stdout = s.ui.wrappedStdout()
	stderrTail := &tailBuffer{max: 8192}
	cmd.Stderr = io.MultiWriter(s.ui.wrappedStderr(), stderrTail)
	configureChildCmd(cmd)

	cmd.Env = s.buildChildEnv(os.Environ(), statePath)

	if err := cmd.Start(); err != nil {
		return 0, err
	}
	detachChild := attachChildProcess(cmd)
	cp := &childProc{
		cmd:    cmd,
		pid:    cmd.Process.Pid,
		doneCh: make(chan error, 1),
	}
	go func() {
		werr := cmd.Wait()
		detachChild()
		cp.doneCh <- werr
		if werr != nil && s.cfg.OnChildCrash != nil {
			s.mu.Lock()
			stopped := cp.expectedStop
			s.mu.Unlock()
			if !stopped {
				msg := stderrTail.String()
				if msg == "" {
					msg = werr.Error()
				}
				s.cfg.OnChildCrash(msg)
			}
		}
	}()
	s.mu.Lock()
	s.child = cp
	s.mu.Unlock()
	return cp.pid, nil
}

func (s *devSupervisor) stopChild() {
	s.stopChildWithMode(false)
}

func (s *devSupervisor) stopChildWithMode(reloading bool) {
	s.stopReplayTrace()
	s.mu.Lock()
	cp := s.child
	if cp != nil {
		cp.expectedStop = true
	}
	s.child = nil
	s.mu.Unlock()
	if cp == nil {
		return
	}
	if s.cfg.CtlAddr != "" {
		cmd := "session quit"
		if reloading {
			cmd = "session quit reloading"
		}
		_, _ = s.ctlSimple(cmd)
	}
	waitExit := func(d time.Duration) bool {
		select {
		case <-cp.doneCh:
			return true
		case <-time.After(d):
			return false
		}
	}
	if waitExit(1500 * time.Millisecond) {
		return
	}
	terminateProcess(cp.cmd, waitExit, 1500*time.Millisecond)
}

func (s *devSupervisor) regenLocales(files []string) error {
	start := time.Now()
	seen := make(map[string]bool)
	totalMsgs := 0
	for _, f := range files {
		dir := filepath.Dir(f)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		res, err := i18ncmd.Generate(i18ncmd.GenOptions{
			Dir:    dir,
			Source: s.cfg.I18nSource,
			Lookup: s.cfg.I18nLookup,
		})
		if err != nil {
			return err
		}
		totalMsgs += res.Messages
	}
	s.lastLocaleGenAt = time.Now()
	if len(seen) > 0 {
		s.ui.logAction("i18n", fmt.Sprintf("compiled %d messages in %s",
			totalMsgs, s.ui.st.BoldCyan(term.FormatDuration(time.Since(start)))))
	}
	return nil
}

func (s *devSupervisor) isSelfLocaleGenEvent(ev watchEvent) bool {
	if s.lastLocaleGenAt.IsZero() || time.Since(s.lastLocaleGenAt) > 2*time.Second {
		return false
	}
	return ev.Kind == changeGo && len(ev.GoFiles) == 1 && filepath.Base(ev.GoFiles[0]) == "catalog_gen.go"
}

func (s *devSupervisor) regenShaders() error {
	start := time.Now()
	res, err := buildcmd.CompileShaders(buildcmd.ShaderOptions{
		WorkDir:         s.cfg.WorkDir,
		MacOSMinVersion: s.cfg.MacOSMinVersion,
	})
	if err != nil {
		return err
	}
	if len(res.Generated) > 0 {
		s.lastShaderGenAt = time.Now()
	}
	if len(res.Shaders) > 0 {
		s.ui.logAction("shaders", fmt.Sprintf("compiled %d shader(s) in %s",
			len(res.Shaders), s.ui.st.BoldCyan(term.FormatDuration(time.Since(start)))))
	}
	return nil
}

func (s *devSupervisor) isSelfShaderGenEvent(ev watchEvent) bool {
	if s.lastShaderGenAt.IsZero() || time.Since(s.lastShaderGenAt) > 2*time.Second {
		return false
	}
	if ev.Kind != changeGo || len(ev.GoFiles) == 0 {
		return false
	}
	for _, f := range ev.GoFiles {
		if !slices.Contains(buildcmd.GeneratedShaderFileNames, filepath.Base(f)) {
			return false
		}
	}
	return true
}

func (s *devSupervisor) cycleLocale() {
	resp, err := s.ctlSimple("i18n")
	if err != nil || !resp.OK {
		s.ui.logWarn(fmt.Sprintf("i18n status failed: %v %s", err, resp.Error))
		return
	}
	var snap struct {
		SupportedLanguages []string `json:"supported_languages"`
	}
	_ = json.Unmarshal(resp.Data, &snap)
	cycle := append([]string(nil), snap.SupportedLanguages...)
	cycle = append(cycle, "en-XA", "ar-XB", "reset")
	if len(cycle) == 0 {
		return
	}
	s.localeIx = (s.localeIx + 1) % len(cycle)
	next := cycle[s.localeIx]
	r2, cerr := s.ctlSimple("i18n locale " + next)
	if cerr != nil || !r2.OK {
		s.ui.logWarn(fmt.Sprintf("i18n locale %s failed: %v %s", next, cerr, r2.Error))
		return
	}
	label := next
	if label == "reset" {
		label = "reset (system)"
	}
	s.ui.logAction("locale", s.ui.st.BoldCyan(label))
}
