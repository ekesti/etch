package devcmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/tier0"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestCLI08DiscoveryFileCleanupDoesNotClobberNewerSession(t *testing.T) {
	dir := t.TempDir()
	addrA := "tcp://127.0.0.1:41111"
	addrB := "tcp://127.0.0.1:42222"

	supA := &devSupervisor{
		cfg: supervisorConfig{
			WorkDir: dir,
			Pkg:     ".",
			CtlAddr: addrA,
		},
	}
	cleanA := supA.writeDiscoveryFiles()
	localAddrFile := filepath.Join(dir, ".etch-dev.addr")

	got, err := os.ReadFile(localAddrFile)
	if err != nil {
		t.Fatalf("read local addr file: %v", err)
	}
	if strings.TrimSpace(string(got)) != addrA {
		t.Fatalf("expected %q, got %q", addrA, strings.TrimSpace(string(got)))
	}

	// Simulate a newer supervisor overwriting .etch-dev.addr before supA exits.
	if err := os.WriteFile(localAddrFile, []byte(addrB+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanA()

	gotAfter, err := os.ReadFile(localAddrFile)
	if err != nil {
		t.Fatalf("newer session's .etch-dev.addr was unexpectedly deleted: %v", err)
	}
	if strings.TrimSpace(string(gotAfter)) != addrB {
		t.Fatalf("expected %q to remain intact, got %q", addrB, strings.TrimSpace(string(gotAfter)))
	}

	// Now verify owning session's cleanup removes the file when its own addr is still present.
	supB := &devSupervisor{
		cfg: supervisorConfig{
			WorkDir: dir,
			Pkg:     ".",
			CtlAddr: addrB,
		},
	}
	cleanB := supB.writeDiscoveryFiles()
	cleanB()
	if _, err := os.Stat(localAddrFile); !os.IsNotExist(err) {
		t.Fatalf("expected owning session cleanup to remove %s, stat err=%v", localAddrFile, err)
	}
}

func TestCLI08ReapplyDevOverridesLocaleStepMotionAndCancel(t *testing.T) {
	t.Parallel()

	var (
		mu   sync.Mutex
		cmds []string
	)
	doneCh := make(chan struct{}, 4)

	srv, err := ctl.ListenWithOptions("127.0.0.1:0", probe.Default(), ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			"env": func(args []string, _ string) (any, error) {
				mu.Lock()
				cmds = append(cmds, "env "+strings.Join(args, " "))
				mu.Unlock()
				doneCh <- struct{}{}
				return map[string]any{"ok": true}, nil
			},
			"motion": func(args []string, _ string) (any, error) {
				mu.Lock()
				cmds = append(cmds, "motion "+strings.Join(args, " "))
				mu.Unlock()
				doneCh <- struct{}{}
				return map[string]any{"ok": true}, nil
			},
			"i18n": func(args []string, _ string) (any, error) {
				mu.Lock()
				cmds = append(cmds, "i18n "+strings.Join(args, " "))
				mu.Unlock()
				doneCh <- struct{}{}
				return map[string]any{"ok": true}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("start ctl server: %v", err)
	}
	defer func() { _ = srv.Close() }()

	sup := &devSupervisor{
		cfg: supervisorConfig{
			CtlAddr: srv.Addr(),
		},
		ui:             newDevTerminalUI(&safeBuffer{}, &safeBuffer{}, true),
		darkOverride:   true,
		rtlOverride:    true,
		motionMode:     1,
		localeOverride: "fr-FR",
	}
	defer sup.stopDevOverrideReapply()

	sup.reapplyDevOverrides()
	for range 3 {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for reapplyDevOverrides commands")
		}
	}

	mu.Lock()
	got := append([]string(nil), cmds...)
	mu.Unlock()

	want := map[string]bool{
		"env set dark=true rtl=true": false,
		"motion scale 0.25":          false,
		"i18n locale fr-FR":          false,
	}
	for _, c := range got {
		if _, ok := want[c]; ok {
			want[c] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Fatalf("missing reapplied override %q; received=%v", k, got)
		}
	}

	// Verify stepMotion uses 16.67ms (60Hz frame step), not truncated 16ms.
	var stepCmd string
	sup.ctlFn = func(cmd string) (ctl.Response, error) {
		stepCmd = cmd
		return ctl.Response{OK: true}, nil
	}
	sup.stepMotion()
	if stepCmd != "motion step 16.67ms" {
		t.Fatalf("stepMotion sent %q, want %q", stepCmd, "motion step 16.67ms")
	}

	// Verify stopDevOverrideReapply cleanly cancels a retry loop against an unreachable address.
	unreachableSup := &devSupervisor{
		cfg:          supervisorConfig{CtlAddr: "127.0.0.1:1"},
		ui:           newDevTerminalUI(&safeBuffer{}, &safeBuffer{}, true),
		darkOverride: true,
	}
	unreachableSup.reapplyDevOverrides()
	unreachableSup.stopDevOverrideReapply()
}

func TestCLI08AsyncRebuildSupersedesAndCleansUpOnShutdown(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Create a supervisor with an invalid workdir/pkg so compile fails fast if invoked,
	// and verify superseding pendingBuild preserves coldReset and waitInFlightBuild joins cleanly.
	sup := &devSupervisor{
		cfg: supervisorConfig{
			WorkDir: tmpDir,
			Pkg:     "./does-not-exist",
		},
		ui:          newDevTerminalUI(&safeBuffer{}, &safeBuffer{}, true),
		tmpDir:      tmpDir,
		activeBin:   filepath.Join(tmpDir, "app"),
		nextBin:     filepath.Join(tmpDir, "app.next"),
		buildDoneCh: make(chan buildResult, 1),
	}

	// Simulate an in-flight build holding buildRunning=true.
	canceledCh := make(chan struct{}, 1)
	sup.buildRunning = true
	sup.buildGen = 1
	sup.buildCancelMu.Lock()
	sup.buildCancel = func() {
		select {
		case canceledCh <- struct{}{}:
		default:
		}
	}
	sup.buildCancelMu.Unlock()

	// Request a cold reset while build 1 is running: must cancel build 1 and queue coldReset=true.
	sup.requestAsyncRebuild(ctx, "cold reset", true)
	select {
	case <-canceledCh:
	default:
		t.Fatal("expected requestAsyncRebuild to cancel in-flight build")
	}
	if sup.pendingBuild == nil || !sup.pendingBuild.coldReset || sup.pendingBuild.gen != 2 {
		t.Fatalf("unexpected pendingBuild after cold reset: %+v", sup.pendingBuild)
	}

	// A subsequent non-cold save must NOT downgrade pendingBuild.coldReset.
	sup.requestAsyncRebuild(ctx, "main.go", false)
	if sup.pendingBuild == nil || !sup.pendingBuild.coldReset || sup.pendingBuild.gen != 3 {
		t.Fatalf("expected coldReset to stay sticky on pendingBuild, got %+v", sup.pendingBuild)
	}

	// Put a stale artifact path in buildDoneCh and verify waitInFlightBuild drains and removes it.
	staleArtifact := filepath.Join(tmpDir, "app.next.1")
	if err := os.WriteFile(staleArtifact, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	sup.buildDoneCh <- buildResult{gen: 1, outPath: staleArtifact}
	sup.waitInFlightBuild()

	if sup.pendingBuild != nil {
		t.Fatalf("expected pendingBuild cleared by waitInFlightBuild, got %+v", sup.pendingBuild)
	}
	if _, err := os.Stat(staleArtifact); !os.IsNotExist(err) {
		t.Fatalf("expected waitInFlightBuild to remove orphaned build artifact, err=%v", err)
	}
}

func TestCLI19WatcherCustomLocaleDirAndDefaultFallback(t *testing.T) {
	t.Parallel()

	t.Run("custom_locale_dir", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		customDir := filepath.Join(root, "translations")
		defaultDir := filepath.Join(root, "locales")
		if err := os.MkdirAll(customDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(defaultDir, 0o755); err != nil {
			t.Fatal(err)
		}
		customFile := filepath.Join(customDir, "en.json")
		defaultFile := filepath.Join(defaultDir, "en.json")
		if err := os.WriteFile(customFile, []byte(`{"hi":"hello"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(defaultFile, []byte(`{"hi":"ignored"}`), 0o644); err != nil {
			t.Fatal(err)
		}

		w := newWatcher(watcherConfig{
			Roots:      []string{root},
			LocaleDirs: []string{customDir},
			Poll:       20 * time.Millisecond,
			Debounce:   30 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		evCh := make(chan watchEvent, 4)
		go w.run(ctx, evCh)

		// Unconfigured default "locales/" dir must NOT trigger when explicit LocaleDirs is set.
		if err := os.WriteFile(defaultFile, []byte(`{"hi":"still-ignored"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-evCh:
			t.Fatalf("unexpected event for non-configured locales dir: %+v", ev)
		case <-time.After(80 * time.Millisecond):
		}

		// Configured custom dir MUST trigger changeLocale.
		if err := os.WriteFile(customFile, []byte(`{"hi":"bonjour"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-evCh:
			if ev.Kind != changeLocale || len(ev.LocaleFiles) != 1 || ev.LocaleFiles[0] != filepath.Clean(customFile) {
				t.Fatalf("unexpected custom locale watch event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for custom locale watch event")
		}
	})

	t.Run("default_locales_dir_fallback", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		defaultDir := filepath.Join(root, "locales")
		if err := os.MkdirAll(defaultDir, 0o755); err != nil {
			t.Fatal(err)
		}
		locFile := filepath.Join(defaultDir, "en.json")
		if err := os.WriteFile(locFile, []byte(`{"hi":"hello"}`), 0o644); err != nil {
			t.Fatal(err)
		}

		w := newWatcher(watcherConfig{
			Roots:    []string{root},
			Poll:     20 * time.Millisecond,
			Debounce: 30 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		evCh := make(chan watchEvent, 4)
		go w.run(ctx, evCh)

		if err := os.WriteFile(locFile, []byte(`{"hi":"hola"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-evCh:
			if ev.Kind != changeLocale || len(ev.LocaleFiles) != 1 || ev.LocaleFiles[0] != filepath.Clean(locFile) {
				t.Fatalf("unexpected default locale watch event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for default locale watch event")
		}
	})
}

func TestCLI19SelfGenEventHashSuppressionAndManualEditDetection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	genFile := filepath.Join(dir, "catalog_gen.go")
	otherFile := filepath.Join(dir, "main.go")
	if err := os.WriteFile(genFile, []byte("package main\n// generated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sup := &devSupervisor{
		selfGenFiles: make(map[string]selfGenSig),
	}
	sup.recordSelfGenFiles(genFile)

	// 1. Exact generated file event is suppressed.
	if !sup.isSelfGenEvent(watchEvent{Kind: changeGo, GoFiles: []string{genFile}}) {
		t.Fatal("expected recorded self-generated file event to be suppressed")
	}

	// 2. Even if mtime changes well past 2 seconds (e.g. touch/editor stat), identical content stays suppressed.
	future := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(genFile, future, future); err != nil {
		t.Fatal(err)
	}
	if !sup.isSelfGenEvent(watchEvent{Kind: changeGo, GoFiles: []string{genFile}}) {
		t.Fatal("expected identical content with bumped mtime to remain suppressed by SHA-256")
	}

	// 3. Mixed event containing a real user Go file must NOT be suppressed.
	if sup.isSelfGenEvent(watchEvent{Kind: changeGo, GoFiles: []string{genFile, otherFile}}) {
		t.Fatal("expected event containing non-generated Go file NOT to be suppressed")
	}

	// 4. Genuine edit modifying the generated file's content must NOT be suppressed.
	if err := os.WriteFile(genFile, []byte("package main\n// manually edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sup.isSelfGenEvent(watchEvent{Kind: changeGo, GoFiles: []string{genFile}}) {
		t.Fatal("expected manually modified file NOT to be suppressed")
	}
}

func TestCLI08SupervisorAsyncBuildQuitAndCleanTeardown(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping end-to-end supervisor async build test in -short mode")
	}
	dir := t.TempDir()
	writeTestModule(t, dir)
	mainSrc := `package main

import (
	"os"
	"os/signal"
	"syscall"
)

func main() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	swappedCh := make(chan int, 2)
	buildingCh := make(chan string, 4)
	sup, err := newDevSupervisor(supervisorConfig{
		WorkDir:     dir,
		Pkg:         ".",
		WatchDirs:   []string{dir},
		CtlAddr:     "tcp://127.0.0.1:0",
		Interval:    50 * time.Millisecond,
		ReloadState: false,
		NoColor:     true,
		Stdout:      &safeBuffer{},
		Stderr:      &safeBuffer{},
		OnBuilding: func(reason string) {
			select {
			case buildingCh <- reason:
			default:
			}
		},
		OnSwap: func(pid int, _, _ time.Duration) {
			select {
			case swappedCh <- pid:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("newDevSupervisor: %v", err)
	}
	tmpDir := sup.tmpDir

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- sup.Run(ctx)
	}()

	// Wait for initial build + child launch.
	select {
	case pid := <-swappedCh:
		if pid <= 0 {
			t.Fatalf("expected positive child pid, got %d", pid)
		}
	case err := <-runErrCh:
		t.Fatalf("supervisor exited prematurely: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		t.Fatal("timed out waiting for initial child start")
	}

	// Trigger an async manual rebuild, then immediately send 'q' while the build is in flight.
	sup.keyCh <- "r"
	// Wait until OnBuilding sees "manual reload" so the async build goroutine is active.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case r := <-buildingCh:
			if r == "manual reload" {
				goto sendQuit
			}
		case <-deadline:
			cancel()
			t.Fatal("timed out waiting for async manual reload to start")
		}
	}

sendQuit:
	quitStart := time.Now()
	sup.keyCh <- "q"

	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("expected clean nil exit on 'q', got %v", err)
		}
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("supervisor did not exit promptly after 'q' during in-flight async build")
	}
	if dur := time.Since(quitStart); dur > 5*time.Second {
		t.Fatalf("quit during async build took too long: %s", dur)
	}

	// Verify tmpDir and local .etch-dev.addr were cleanly removed after in-flight build joined.
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("expected tmpDir %s removed after shutdown, err=%v", tmpDir, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".etch-dev.addr")); !os.IsNotExist(err) {
		t.Fatalf("expected .etch-dev.addr removed after shutdown, err=%v", err)
	}
}

func TestCLI08PreCanceledCmdNeverStartsAndLaunchRegistersCancelSynchronously(t *testing.T) {
	t.Parallel()

	// 1. Pre-canceled context must abort BEFORE exec.Cmd.Start (even with a bogus binary path).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := exec.Command("/nonexistent/etch-must-not-be-forked")
	if _, err := runCancellableCmd(canceledCtx, cmd); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled without starting process, got %v", err)
	}

	// 2. launchAsyncBuild must install s.buildCancel synchronously BEFORE OnBuilding fires,
	// so canceling inside OnBuilding (simulating a rapid edit or 'q') cancels the build immediately.
	tmpDir := t.TempDir()
	ovDir := filepath.Join(tmpDir, "overlay")
	if err := os.MkdirAll(ovDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t0 := tier0.NewEngine(tmpDir, ".", "", ovDir)

	var sawCancelRegistered bool
	sup := &devSupervisor{
		cfg: supervisorConfig{
			WorkDir: tmpDir,
			Pkg:     ".",
		},
		ui:          newDevTerminalUI(&safeBuffer{}, &safeBuffer{}, true),
		tmpDir:      tmpDir,
		activeBin:   filepath.Join(tmpDir, "app"),
		nextBin:     filepath.Join(tmpDir, "app.next"),
		tier0:       t0,
		buildDoneCh: make(chan buildResult, 1),
	}
	sup.cfg.OnBuilding = func(string) {
		sup.buildCancelMu.Lock()
		sawCancelRegistered = sup.buildCancel != nil
		sup.buildCancelMu.Unlock()
		sup.cancelInFlightBuild()
	}

	ctx := context.Background()
	sup.requestAsyncRebuild(ctx, "rapid-edit", false)
	if !sawCancelRegistered {
		t.Fatal("expected s.buildCancel to be registered synchronously before OnBuilding")
	}

	// Also verify sticky invalidateTier0 on pendingBuild is deferred until handleBuildResult.
	sup.requestAsyncRebuildWithOpts(ctx, "tier3", true, true)
	sup.requestAsyncRebuild(ctx, "follow-up", false)
	if sup.pendingBuild == nil || !sup.pendingBuild.coldReset || !sup.pendingBuild.invalidateTier0 {
		t.Fatalf("expected sticky coldReset & invalidateTier0 on pendingBuild, got %+v", sup.pendingBuild)
	}
	// Overlay dir must NOT be deleted while build 1 is still running.
	if _, err := os.Stat(ovDir); err != nil {
		t.Fatalf("expected overlayDir intact while in-flight build runs: %v", err)
	}

	select {
	case res := <-sup.buildDoneCh:
		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("expected canceled build result, got err=%v", res.err)
		}
		// Simulate canceling ctx before handling result so pendingBuild does not launch a real build,
		// after verifying deferred InvalidateCache runs when ctx is still active.
		sup.waitInFlightBuild()
		// Now test handleBuildResult with a pre-canceled next build via OnBuilding:
		sup.buildRunning = true
		sup.pendingBuild = &buildRequest{gen: 99, reason: "tier3", coldReset: true, invalidateTier0: true}
		sup.handleBuildResult(ctx, buildResult{gen: 1, err: context.Canceled})
		if _, err := os.Stat(ovDir); !os.IsNotExist(err) {
			t.Fatalf("expected deferred InvalidateCache in handleBuildResult to remove overlayDir, err=%v", err)
		}
		sup.waitInFlightBuild()
	case <-time.After(3 * time.Second):
		sup.waitInFlightBuild()
		t.Fatal("timed out waiting for canceled async build to finish")
	}
}
