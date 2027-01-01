package devcmd

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
	"ekesti.dev/etch/internal/version"
)

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func repoRootDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// file is .../etch/cmd/etch/dev_test.go -> two levels up is repo root.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func TestWatcherGoAndTokenChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	goFile := filepath.Join(dir, "main.go")
	tokFile := filepath.Join(dir, "tokens.json")
	vendorDir := filepath.Join(dir, "vendor")
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(vendorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokFile, []byte(`{"accent":"#112233"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Files under vendor/ and .git/ must be ignored.
	_ = os.WriteFile(filepath.Join(vendorDir, "note.go"), []byte("package ignore\n"), 0o644)
	_ = os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)

	w := newWatcher(watcherConfig{
		Roots:      []string{dir},
		TokenFiles: []string{tokFile},
		Poll:       25 * time.Millisecond,
		Debounce:   40 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evCh := make(chan watchEvent, 8)
	go w.run(ctx, evCh)

	// Excluded directory edits should not fire.
	_ = os.WriteFile(filepath.Join(vendorDir, "note.go"), []byte("package ignore2\n"), 0o644)
	select {
	case ev := <-evCh:
		t.Fatalf("unexpected event for excluded vendor dir: %+v", ev)
	case <-time.After(90 * time.Millisecond):
	}

	// Token file edit triggers changeToken only.
	if err := os.WriteFile(tokFile, []byte(`{"accent":"#445566"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-evCh:
		if ev.Kind != changeToken || len(ev.TokenFiles) != 1 || ev.TokenFiles[0] != filepath.Clean(tokFile) {
			t.Fatalf("unexpected token watch event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for token watch event")
	}

	// Go file edit triggers changeGo.
	if err := os.WriteFile(goFile, []byte("package main\nfunc helper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-evCh:
		if ev.Kind != changeGo || len(ev.GoFiles) != 1 || ev.GoFiles[0] != filepath.Clean(goFile) {
			t.Fatalf("unexpected Go watch event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Go watch event")
	}
}

func writeTestModule(t *testing.T, dir string) {
	t.Helper()
	root := repoRootDir(t)

	goSum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatalf("read repo go.sum: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), goSum, 0o644); err != nil {
		t.Fatal(err)
	}
	goModBytes, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read repo go.mod: %v", err)
	}
	var reqLines strings.Builder
	reqLines.WriteString("module ekesti.dev/etch/devharness\n\ngo 1.27.3\n\nrequire ekesti.dev/etch v0.0.0\n")
	for _, line := range strings.Split(string(goModBytes), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "github.com/") || strings.HasPrefix(trim, "golang.org/") {
			reqLines.WriteString("require " + trim + "\n")
		}
	}
	reqLines.WriteString("replace ekesti.dev/etch => " + root + "\n")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(reqLines.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorBuildBeforeSwapAndCtl(t *testing.T) {
	dir := t.TempDir()
	writeTestModule(t, dir)

	tokFile := filepath.Join(dir, "tokens.json")
	if err := os.WriteFile(tokFile, []byte(`{"accent":"#112233"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	childCode := func(buildTag string) string {
		return `package main

import (
	"encoding/json/v2"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type savedState struct {
	Build   string ` + "`json:\"build\"`" + `
	Counter int    ` + "`json:\"counter\"`" + `
	Accent  string ` + "`json:\"accent\"`" + `
}

func main() {
	var mu sync.Mutex
	cur := savedState{Build: ` + "`" + buildTag + "`" + `, Counter: 1, Accent: "#000000"}
	if path := os.Getenv("ETCH_DEV_STATE"); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			_ = os.Remove(path)
			var prev savedState
			if json.Unmarshal(data, &prev) == nil {
				cur.Counter = prev.Counter + 1
				if prev.Accent != "" {
					cur.Accent = prev.Accent
				}
			}
		}
	}

	done := make(chan struct{})
	var once sync.Once
	quit := func() { once.Do(func() { close(done) }) }

	ctl.RegisterCommand("state", func(_ []string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return cur, nil
	})
	ctl.RegisterRawCommand("token", func(_ []string, rawArgs string) (any, error) {
		var payload map[string]any
		if len(rawArgs) > 6 {
			_ = json.Unmarshal([]byte(rawArgs[6:]), &payload)
		}
		mu.Lock()
		if v, ok := payload["accent"].(string); ok {
			cur.Accent = v
		}
		mu.Unlock()
		return map[string]int{"applied": len(payload)}, nil
	})
	ctl.RegisterCommand(ctl.CmdSession, func(args []string) (any, error) {
		if len(args) > 0 && args[0] == "quit" {
			time.AfterFunc(10*time.Millisecond, quit)
			return map[string]bool{"quitting": true}, nil
		}
		mu.Lock()
		snap := cur
		mu.Unlock()
		time.AfterFunc(10*time.Millisecond, quit)
		return snap, nil
	})

	srv, err := ctl.StartEnv(probe.Default())
	if err != nil {
		os.Exit(3)
	}
	defer func() { _ = ctl.CloseActive() }()
	_ = srv

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-done:
	case <-sig:
	}
}
`
	}

	mainGo := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainGo, []byte(childCode("v1")), 0o644); err != nil {
		t.Fatal(err)
	}

	swapCh := make(chan int, 8)
	failCh := make(chan string, 8)
	ctlAddr := defaultControlAddr(dir)
	if runtime.GOOS != "windows" {
		t.Cleanup(func() { _ = os.Remove(ctlAddr) })
	}

	var outBuf, errBuf safeBuffer
	sup, err := newDevSupervisor(supervisorConfig{
		WorkDir:     dir,
		Pkg:         ".",
		WatchDirs:   []string{dir},
		TokenFiles:  []string{tokFile},
		NoColor:     true,
		CtlAddr:     ctlAddr,
		ProbeMask:   "default",
		Interval:    30 * time.Millisecond,
		ReloadState: true,
		Stdout:      &outBuf,
		Stderr:      &errBuf,
		OnSwap: func(pid int, _, _ time.Duration) {
			swapCh <- pid
		},
		OnBuildFailed: func(errText string) {
			failCh <- errText
		},
	})
	if err != nil {
		t.Fatalf("newDevSupervisor failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- sup.Run(ctx)
	}()

	var pid1 int
	select {
	case pid1 = <-swapCh:
	case rerr := <-runDone:
		t.Fatalf("supervisor exited early: %v\nstdout:\n%s\nstderr:\n%s", rerr, outBuf.String(), errBuf.String())
	case <-time.After(90 * time.Second):
		t.Fatalf("timed out waiting for initial child start\nstdout:\n%s\nstderr:\n%s", outBuf.String(), errBuf.String())
	}
	if pid1 <= 0 {
		t.Fatalf("expected valid pid1, got %d", pid1)
	}

	// Wait briefly until child control server is reachable.
	var cl *ctl.Client
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cl, err = ctl.Dial(ctlAddr)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("ctl.Dial(%s) failed: %v", ctlAddr, err)
	}
	if resp, err := cl.Command("ping"); err != nil || !resp.OK {
		cl.Close()
		t.Fatalf("ping failed: %v %+v", err, resp)
	}
	cl.Close()

	// Edit token file -> should push accent without changing PID!
	if err := os.WriteFile(tokFile, []byte(`{"accent":"#abcdef"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var accentSeen string
	for i := 0; i < 40; i++ {
		if c, derr := ctl.Dial(ctlAddr); derr == nil {
			resp, cerr := c.Command("state")
			c.Close()
			if cerr == nil && resp.OK {
				var st struct {
					Accent string `json:"accent"`
				}
				if json.Unmarshal(resp.Data, &st) == nil && st.Accent == "#abcdef" {
					accentSeen = st.Accent
					break
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if accentSeen != "#abcdef" {
		t.Fatalf("token hot-patch did not update running child accent (got %q)", accentSeen)
	}
	if sup.ChildPID() != pid1 {
		t.Fatalf("token hot-patch unexpectedly restarted child (%d -> %d)", pid1, sup.ChildPID())
	}

	// Introduce compile error -> Build-Before-Swap must keep pid1 alive!
	if err := os.WriteFile(mainGo, []byte("package main\nfunc main() { broken_syntax( }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-failCh:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for compile failure notification")
	}
	if sup.ChildPID() != pid1 {
		t.Fatalf("expected child PID to stay %d on compile error, got %d", pid1, sup.ChildPID())
	}
	if got := errBuf.String(); !strings.Contains(got, fmt.Sprintf("Build failed (pid %d still running)", pid1)) || !strings.Contains(got, "main.go:") {
		t.Fatalf("expected compiler diagnostic and retained PID: %s", got)
	}
	if got := outBuf.String(); !strings.Contains(got, "Patched 1 value in ") || strings.Contains(got, "[reload]") {
		t.Fatalf("a token patch and failed build are not reloads: %s", got)
	}
	cStillAlive, err := ctl.Dial(ctlAddr)
	if err != nil {
		t.Fatalf("child ctl unreachable during compile error: %v", err)
	}
	if resp, err := cStillAlive.Command("ping"); err != nil || !resp.OK {
		cStillAlive.Close()
		t.Fatalf("child ping failed during compile error: %v %+v", err, resp)
	}
	cStillAlive.Close()

	// Fix Go file -> should rebuild cleanly, capture state, swap PID, and hand over counter & accent!
	if err := os.WriteFile(mainGo, []byte(childCode("v2")), 0o644); err != nil {
		t.Fatal(err)
	}
	var pid2 int
	select {
	case pid2 = <-swapCh:
	case <-time.After(60 * time.Second):
		t.Fatal("timed out waiting for Build-Before-Swap reload")
	}
	if pid2 <= 0 || pid2 == pid1 {
		t.Fatalf("expected new PID after swap, got pid2=%d (pid1=%d)", pid2, pid1)
	}

	if got := outBuf.String(); strings.Count(got, "[reload]") != 1 || !strings.Contains(got, "[reload] main.go (") || strings.ContainsAny(got, "\r\x1b") {
		t.Fatalf("expected one append-only reload result with filename: %q", got)
	}
	var restored struct {
		Build   string `json:"build"`
		Counter int    `json:"counter"`
		Accent  string `json:"accent"`
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c2, derr := ctl.Dial(ctlAddr); derr == nil {
			resp, cerr := c2.Command("state")
			c2.Close()
			if cerr == nil && resp.OK && json.Unmarshal(resp.Data, &restored) == nil && restored.Build == "v2" {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if restored.Build != "v2" || restored.Counter != 2 || restored.Accent != "#abcdef" {
		t.Fatalf("unexpected state after Build-Before-Swap handover: %+v", restored)
	}

	cancel()
	select {
	case err := <-runDone:
		if err != nil && err != context.Canceled {
			t.Fatalf("supervisor exited with unexpected error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for supervisor shutdown")
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".etch-dev.addr")); !os.IsNotExist(statErr) {
		t.Fatalf("expected .etch-dev.addr cleanup on exit, stat err=%v", statErr)
	}
}

func TestParseDevConfigFlagOrdering(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		args       []string
		wantPkg    string
		wantLive   bool
		wantDiff   bool
		wantNoT0   bool
		wantBg     bool
		wantReplay string
		wantArgs   []string
	}{
		{
			name:       "flags_after_pkg",
			args:       []string{"--live", "./examples/showcase", "--args", "-window", "--replay", "/tmp/trace.json"},
			wantPkg:    "./examples/showcase",
			wantLive:   true,
			wantReplay: "/tmp/trace.json",
			wantArgs:   []string{"-window"},
		},
		{
			name:     "flags_before_pkg",
			args:     []string{"--live", "--live-diff", "--no-tier0", "--args", "-window -scenario idle", "./examples/showcase"},
			wantPkg:  "./examples/showcase",
			wantLive: true,
			wantDiff: true,
			wantNoT0: true,
			wantArgs: []string{"-window", "-scenario", "idle"},
		},
		{
			name:     "double_dash_passthrough",
			args:     []string{"--live", "./examples/showcase", "--", "-window", "-scenario", "idle"},
			wantPkg:  "./examples/showcase",
			wantLive: true,
			wantArgs: []string{"-window", "-scenario", "idle"},
		},
		{
			name:    "background_double_dash",
			args:    []string{"--background", "./examples/showcase"},
			wantPkg: "./examples/showcase",
			wantBg:  true,
		},
		{
			name:    "background_single_dash",
			args:    []string{"-background", "./examples/showcase"},
			wantPkg: "./examples/showcase",
			wantBg:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parseDevConfig(tc.args, "/tmp/work")
			if err != nil {
				t.Fatalf("parseDevConfig(%v): %v", tc.args, err)
			}
			if cfg.Pkg != tc.wantPkg || cfg.LiveMode != tc.wantLive || cfg.LiveDiff != tc.wantDiff || cfg.NoTier0 != tc.wantNoT0 || cfg.Background != tc.wantBg || cfg.ReplayTrace != tc.wantReplay || strings.Join(cfg.AppArgs, ",") != strings.Join(tc.wantArgs, ",") {
				t.Fatalf("got pkg=%q live=%v diff=%v noTier0=%v bg=%v replay=%q args=%v, want pkg=%q live=%v diff=%v noTier0=%v bg=%v replay=%q args=%v",
					cfg.Pkg, cfg.LiveMode, cfg.LiveDiff, cfg.NoTier0, cfg.Background, cfg.ReplayTrace, cfg.AppArgs, tc.wantPkg, tc.wantLive, tc.wantDiff, tc.wantNoT0, tc.wantBg, tc.wantReplay, tc.wantArgs)
			}
		})
	}

	supBG := &devSupervisor{cfg: supervisorConfig{CtlAddr: "127.0.0.1:0", ProbeMask: "default", Overlay: "off", Background: true}}
	envBG := supBG.buildChildEnv([]string{"PATH=/usr/bin"}, "")
	if !slices.Contains(envBG, "ETCH_BACKGROUND=1") {
		t.Fatalf("expected ETCH_BACKGROUND=1 in child env when Background=true, got %v", envBG)
	}
	supFG := &devSupervisor{cfg: supervisorConfig{CtlAddr: "127.0.0.1:0", ProbeMask: "default", Overlay: "off", Background: false}}
	envFG := supFG.buildChildEnv([]string{"PATH=/usr/bin"}, "")
	if slices.Contains(envFG, "ETCH_BACKGROUND=1") {
		t.Fatalf("unexpected ETCH_BACKGROUND=1 in child env when Background=false, got %v", envFG)
	}
}

func TestDevTUIStatusFormatting(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	s := &devSupervisor{
		cfg: supervisorConfig{Pkg: "./examples/dash", WorkDir: "/project", WatchDirs: []string{"/project"}, CtlAddr: "private.sock", PublicCtlAddr: "public.sock", LiveMode: true, Overlay: "damage", ProbeMask: "frames"},
		ui:  newDevTerminalUI(&out, &out, true), child: &childProc{pid: 4242},
		darkOverride: true, reloads: 2, readyDur: 350 * time.Millisecond,
	}
	s.handleKeyCommand(t.Context(), "c")
	banner := out.String()
	for _, want := range []string{
		"\n  etch ╱╱╱ " + version.String(), "./examples/dash", "live in 350ms",
		"\n  pid 4242", "watching ./", "control public.sock",
		"\n  r reload", "R cold reset", "c clear", "h help", "q quit",
		"\n  d theme", "l direction", "L locale", "m motion", "s step frame",
		"\n  o overlay", "f reload diff", "p probe",
	} {
		if !strings.Contains(banner, want) {
			t.Fatalf("banner missing %q:\n%s", want, banner)
		}
	}
	if strings.Contains(banner, "private.sock") || strings.ContainsAny(banner, "\r\x1b") {
		t.Fatalf("unexpected private address or control code: %q", banner)
	}
	out.Reset()
	s.handleKeyCommand(t.Context(), "h")
	for _, want := range []string{"2 reloads", "dark", "overlay damage", "probe frames", "locale system", "reload diff off"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help missing %q: %s", want, out.String())
		}
	}
}

func TestDevChildOutput(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	w := &uiAppWriter{w: &out, prefix: "  │ "}
	_, _ = w.Write([]byte("line one\npart"))
	_, _ = w.Write([]byte(" two\n"))
	if got, want := out.String(), "  │ line one\n  │ part two\n"; got != want {
		t.Fatalf("app writer output = %q, want %q", got, want)
	}

	out.Reset()
	_, stderr := newDevTerminalUI(&out, &out, true).childOutput()
	const record = "{\"level\":\"WARN\"}\n"
	_, _ = stderr.Write([]byte(record))
	if out.String() != record {
		t.Fatalf("redirected stderr = %q, want %q", out.String(), record)
	}
}

func TestDevShortcutWrapping(t *testing.T) {
	for _, cols := range []int{40, 48, 64, 80} {
		var b strings.Builder
		u := devTerminalUI{st: term.Styler{Enabled: true}}
		u.writeShortcuts(&b, cols, true)
		for line := range strings.Lines(b.String()) {
			if term.Width(line) > cols {
				t.Errorf("%d columns: %q", cols, line)
			}
		}
	}
}

func TestDevSupervisorGracefulReloadSendsQuitWithoutReloadState(t *testing.T) {
	dir := t.TempDir()
	quitLogPath := filepath.Join(dir, "quit.log")
	writeTestModule(t, dir)

	src := fmt.Sprintf(`package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func main() {
	done := make(chan struct{})
	var once sync.Once
	quit := func() { once.Do(func() { close(done) }) }

	ctl.RegisterCommand(ctl.CmdSession, func(args []string) (any, error) {
		if len(args) > 0 && args[0] == "quit" {
			_ = os.WriteFile(%q, []byte(strings.Join(args[1:], " ")), 0o644)
			time.AfterFunc(20*time.Millisecond, quit)
			return map[string]bool{"quitting": true}, nil
		}
		return map[string]bool{"ok": true}, nil
	})

	srv, err := ctl.StartEnv(probe.Default())
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = ctl.CloseActive() }()
	_ = srv

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-done:
	case s := <-sig:
		_ = os.WriteFile(%q, []byte(fmt.Sprintf("signal:%%v", s)), 0o644)
	}
}
`, quitLogPath, quitLogPath)

	mainGo := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainGo, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ctlAddr := defaultControlAddr(dir)
	if runtime.GOOS != "windows" {
		t.Cleanup(func() { _ = os.Remove(ctlAddr) })
	}

	var outBuf, errBuf safeBuffer
	swapCh := make(chan int, 4)
	sup, err := newDevSupervisor(supervisorConfig{
		WorkDir:     dir,
		Pkg:         ".",
		WatchDirs:   []string{dir},
		CtlAddr:     ctlAddr,
		ReloadState: false,
		Stdout:      &outBuf,
		Stderr:      &errBuf,
		OnSwap:      func(pid int, _, _ time.Duration) { swapCh <- pid },
	})
	if err != nil {
		t.Fatalf("newDevSupervisor: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- sup.Run(ctx)
		close(runDone)
	}()
	defer func() {
		cancel()
		for range runDone {
		}
	}()

	select {
	case <-swapCh:
	case rerr := <-runDone:
		t.Fatalf("supervisor exited early: %v\nstdout:\n%s\nstderr:\n%s", rerr, outBuf.String(), errBuf.String())
	case <-time.After(90 * time.Second):
		t.Fatalf("timed out waiting for initial child\nstdout:\n%s\nstderr:\n%s", outBuf.String(), errBuf.String())
	}

	// Wait for ctl listener, then trigger rebuildAndSwap with ReloadState=false.
	ctlDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(ctlDeadline) {
		if c, derr := ctl.Dial(ctlAddr); derr == nil {
			c.Close()
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	sup.rebuildAndSwap(ctx, "test reload", false)

	got, err := os.ReadFile(quitLogPath)
	if err != nil {
		t.Fatalf("expected graceful session quit log, got err: %v", err)
	}
	if string(got) != "reloading" {
		t.Fatalf("session quit args = %q, want %q", string(got), "reloading")
	}
}

func TestWatcherDotPrefixedRootDir(t *testing.T) {
	t.Parallel()
	projDir := filepath.Join(t.TempDir(), ".proj")
	subDir := filepath.Join(projDir, "sub")
	gitDir := filepath.Join(projDir, ".git")
	cacheDir := filepath.Join(projDir, ".cache")
	for _, d := range []string{subDir, gitDir, cacheDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mainGo := filepath.Join(projDir, "main.go")
	helperGo := filepath.Join(subDir, "helper.go")
	gitGo := filepath.Join(gitDir, "ignored.go")
	cacheGo := filepath.Join(cacheDir, "cached.go")
	for _, f := range []string{mainGo, helperGo, gitGo, cacheGo} {
		if err := os.WriteFile(f, []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w := newWatcher(watcherConfig{
		Roots:    []string{projDir},
		Poll:     25 * time.Millisecond,
		Debounce: 40 * time.Millisecond,
	})

	if _, ok := w.snapshots[filepath.Clean(mainGo)]; !ok {
		t.Fatalf("expected dot-prefixed root file %s to be watched", mainGo)
	}
	if _, ok := w.snapshots[filepath.Clean(helperGo)]; !ok {
		t.Fatalf("expected nested file %s under dot-prefixed root to be watched", helperGo)
	}
	if _, ok := w.snapshots[filepath.Clean(gitGo)]; ok {
		t.Fatalf("expected nested .git file %s to be excluded", gitGo)
	}
	if _, ok := w.snapshots[filepath.Clean(cacheGo)]; ok {
		t.Fatalf("expected nested .cache file %s to be excluded", cacheGo)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evCh := make(chan watchEvent, 8)
	go w.run(ctx, evCh)

	// Edits inside nested dot-prefixed subdirectories must still be ignored.
	_ = os.WriteFile(cacheGo, []byte("package main\n// updated\n"), 0o644)
	_ = os.WriteFile(gitGo, []byte("package main\n// updated\n"), 0o644)
	select {
	case ev := <-evCh:
		t.Fatalf("unexpected watch event for nested dot subdir: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}

	// Edits inside the dot-prefixed root itself must fire changeGo.
	if err := os.WriteFile(mainGo, []byte("package main\nfunc changed() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-evCh:
		if ev.Kind != changeGo || len(ev.GoFiles) != 1 || ev.GoFiles[0] != filepath.Clean(mainGo) {
			t.Fatalf("unexpected Go watch event in dot-prefixed root: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Go watch event in dot-prefixed root")
	}
}

func TestInteractiveHotkeyLocaleVsRTLDispatch(t *testing.T) {
	t.Parallel()

	runeCases := []struct {
		in   rune
		want string
	}{
		{'L', "L"},
		{'l', "l"},
		{'R', "R"},
		{'r', "r"},
		{'D', "d"},
		{'Q', "q"},
	}
	for _, tc := range runeCases {
		if got := normalizeInteractiveRune(tc.in); got != tc.want {
			t.Fatalf("normalizeInteractiveRune(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	lineCases := []struct {
		in   string
		want string
	}{
		{"L", "L"},
		{" L \n", "L"},
		{"l", "l"},
		{"R", "R"},
		{"r", "r"},
		{"LOCALE", "locale"},
		{"RTL", "rtl"},
	}
	for _, tc := range lineCases {
		if got := normalizeInteractiveLine(tc.in); got != tc.want {
			t.Fatalf("normalizeInteractiveLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	var sent []string
	sup := &devSupervisor{
		ui: newDevTerminalUI(&bytes.Buffer{}, &bytes.Buffer{}, true),
		ctlFn: func(cmdLine string) (ctl.Response, error) {
			sent = append(sent, cmdLine)
			if cmdLine == "i18n" {
				return ctl.Response{
					OK:   true,
					Data: jsontext.Value(`{"supported_languages":["en","ja"]}`),
				}, nil
			}
			return ctl.Response{OK: true}, nil
		},
	}

	ctx := context.Background()

	// Lowercase 'l' triggers toggleRTL(), not cycleLocale().
	if quit := sup.handleKeyCommand(ctx, normalizeInteractiveRune('l')); quit {
		t.Fatal("'l' unexpectedly requested quit")
	}
	if !sup.rtlOverride {
		t.Fatal("expected rtlOverride=true after 'l'")
	}
	if len(sent) != 1 || sent[0] != "env set rtl=true" {
		t.Fatalf("commands after 'l' = %v, want [env set rtl=true]", sent)
	}

	// Uppercase 'L' triggers cycleLocale(), not toggleRTL().
	sent = nil
	if quit := sup.handleKeyCommand(ctx, normalizeInteractiveRune('L')); quit {
		t.Fatal("'L' unexpectedly requested quit")
	}
	if !sup.rtlOverride {
		t.Fatal("'L' should not have toggled rtlOverride")
	}
	if len(sent) != 2 || sent[0] != "i18n" || sent[1] != "i18n locale ja" {
		t.Fatalf("commands after 'L' = %v, want [i18n, i18n locale ja]", sent)
	}

	// Line-mode "L" continues cycling locale.
	sent = nil
	sup.handleKeyCommand(ctx, normalizeInteractiveLine(" L "))
	if len(sent) != 2 || sent[0] != "i18n" || sent[1] != "i18n locale en-XA" {
		t.Fatalf("commands after line 'L' = %v, want [i18n, i18n locale en-XA]", sent)
	}

	// Line-mode "l" toggles RTL back off.
	sent = nil
	sup.handleKeyCommand(ctx, normalizeInteractiveLine("l"))
	if sup.rtlOverride {
		t.Fatal("expected rtlOverride=false after second 'l'")
	}
	if len(sent) != 1 || sent[0] != "env set rtl=false" {
		t.Fatalf("commands after line 'l' = %v, want [env set rtl=false]", sent)
	}
}

func TestMarshalCompactJSONTraceEvents(t *testing.T) {
	t.Parallel()
	in := []probe.TraceEvent{
		{
			OffsetNS: 12_500_000,
			Event: input.SurfaceEvent{
				Kind:          input.PointerDown,
				X:             42,
				Y:             84,
				Timestamp:     150 * time.Millisecond,
				TargetPresent: 166 * time.Millisecond,
				RefreshPeriod: 16666667 * time.Nanosecond,
			},
		},
	}
	raw, err := marshalCompactJSON(in)
	if err != nil {
		t.Fatalf("marshalCompactJSON(TraceEvent): %v", err)
	}
	var out []probe.TraceEvent
	if err := json.Unmarshal([]byte(raw), &out, ctl.JSONOptions()); err != nil {
		t.Fatalf("unmarshal compact TraceEvent JSON %q: %v", raw, err)
	}
	if len(out) != 1 || out[0].OffsetNS != in[0].OffsetNS || out[0].Event.Timestamp != in[0].Event.Timestamp || out[0].Event.TargetPresent != in[0].Event.TargetPresent || out[0].Event.RefreshPeriod != in[0].Event.RefreshPeriod {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", out, in)
	}
}
