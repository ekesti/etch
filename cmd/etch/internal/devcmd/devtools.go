package devcmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"ekesti.dev/etch/internal/devhost/host"
	"ekesti.dev/etch/internal/os/bootstrap"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

// RunDevTools launches the standalone visual DevTools Workbench window against
// a running non-live (or --live) Etch control socket, reusing internal/devhost/devtools.
func RunDevTools(args []string) int {
	return RunDevToolsIO(args, os.Stdout, os.Stderr)
}

// RunDevToolsIO parses flags and launches the standalone visual DevTools Workbench.
func RunDevToolsIO(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("devtools", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "", "control socket/address (auto-discovered if omitted)")
	title := fs.String("title", "Etch DevTools", "window title")
	width := fs.Int("width", 520, "initial window width in DIPs")
	height := fs.Int("height", 760, "initial window height in DIPs")
	interval := fs.Duration("interval", 500*time.Millisecond, "live refresh interval")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "etch devtools: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	wd, _ := os.Getwd()
	targetAddr, err := resolveDevToolsAddr(*addr, wd)
	if err != nil {
		fmt.Fprintf(stderr, "etch devtools: %v\n", err)
		return 1
	}

	runtime.LockOSThread()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dt, err := host.NewStandaloneDevTools(host.StandaloneDevToolsConfig{
		Backend:         bootstrap.NewBackend(),
		Addr:            targetAddr,
		Title:           *title,
		Width:           *width,
		Height:          *height,
		RefreshInterval: *interval,
	})
	if err != nil {
		fmt.Fprintf(stderr, "etch devtools: %v\n", err)
		return 1
	}
	if err := dt.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "etch devtools: %v\n", err)
		return 1
	}
	return 0
}

func resolveDevToolsAddr(explicit, wd string) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return s, nil
	}
	if env := ctl.EnvAddr(); env != "" {
		return env, nil
	}
	if wd != "" {
		localFile := filepath.Join(wd, ".etch", "dev.addr")
		if b, err := os.ReadFile(localFile); err == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				return s, nil
			}
		}
	}
	if s, err := ctl.ResolveSessionAddr(wd); err == nil && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s), nil
	}
	return "", errors.New("no running Etch dev/probe session found (pass --addr or start `etch dev`)")
}

// runNonLiveWithDevTools runs the non-live Build-Before-Swap supervisor in a
// background goroutine while hosting the standalone visual DevTools Workbench
// on the locked OS main thread.
func runNonLiveWithDevTools(ctx context.Context, stop context.CancelFunc, cfg supervisorConfig) int {
	runtime.LockOSThread()

	if cfg.CtlAddr == "" {
		cfg.CtlAddr = defaultControlAddr(cfg.WorkDir)
	}
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	dt, err := host.NewStandaloneDevTools(host.StandaloneDevToolsConfig{
		Backend: bootstrap.NewBackend(),
		Addr:    cfg.CtlAddr,
		Title:   "Etch DevTools · " + cfg.Pkg,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch dev --devtools: %v\n", err)
		return 1
	}

	prevSwap := cfg.OnSwap
	cfg.OnSwap = func(pid int, buildDur, swapDur time.Duration) {
		if prevSwap != nil {
			prevSwap(pid, buildDur, swapDur)
		}
		dt.NotifyReload()
	}

	sup, err := newDevSupervisor(cfg)
	if err != nil {
		dt.Close()
		fmt.Fprintf(os.Stderr, "etch dev --devtools: %v\n", err)
		return 1
	}

	supErrCh := make(chan error, 1)
	go func() {
		serr := sup.Run(runCtx)
		supErrCh <- serr
		dt.Close()
	}()

	dtErr := dt.Run(runCtx)
	// Closing the DevTools window leaves the supervised app running until Ctrl+C / quit.
	var supErr error
	select {
	case supErr = <-supErrCh:
	default:
		supErr = <-supErrCh
	}
	runCancel()
	if stop != nil {
		stop()
	}

	if dtErr != nil && !errors.Is(dtErr, context.Canceled) {
		fmt.Fprintf(os.Stderr, "etch dev --devtools: %v\n", dtErr)
		return 1
	}
	if supErr != nil && !errors.Is(supErr, context.Canceled) {
		fmt.Fprintf(os.Stderr, "etch dev --devtools: %v\n", supErr)
		return 1
	}
	return 0
}

func (s *devSupervisor) openDevToolsInspector() {
	if s.cfg.LiveMode {
		if _, err := s.ctlSimple(ctl.CmdMount + " open"); err != nil {
			s.ui.logWarn("devtools: " + err.Error())
		} else {
			s.ui.logAction("devtools", s.ui.st.Cyan("opened"))
		}
		return
	}

	s.devToolsMu.Lock()
	if s.devToolsCmd != nil && s.devToolsCmd.Process != nil {
		s.devToolsMu.Unlock()
		s.ui.logAction("devtools", s.ui.st.Dim("already open"))
		return
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		s.devToolsMu.Unlock()
		s.ui.logWarn("devtools: cannot locate etch executable")
		return
	}
	addr := s.cfg.PublicCtlAddr
	if addr == "" {
		addr = s.cfg.CtlAddr
	}
	cmd := exec.Command(exe, "devtools", "--addr", addr, "--title", "Etch DevTools · "+s.cfg.Pkg)
	cmd.Dir = s.cfg.WorkDir
	if err := cmd.Start(); err != nil {
		s.devToolsMu.Unlock()
		s.ui.logWarn("devtools: " + err.Error())
		return
	}
	s.devToolsCmd = cmd
	s.devToolsMu.Unlock()
	s.ui.logAction("devtools", s.ui.st.Cyan("attached to "+addr))

	go func(c *exec.Cmd) {
		_ = c.Wait()
		s.devToolsMu.Lock()
		if s.devToolsCmd == c {
			s.devToolsCmd = nil
		}
		s.devToolsMu.Unlock()
	}(cmd)
}

func (s *devSupervisor) stopDevToolsInspector() {
	s.devToolsMu.Lock()
	cmd := s.devToolsCmd
	s.devToolsCmd = nil
	s.devToolsMu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() {
			_, _ = cmd.Process.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(400 * time.Millisecond):
			_ = cmd.Process.Kill()
		}
	}
}
