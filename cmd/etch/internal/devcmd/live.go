package devcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/devhost/host"
	"ekesti.dev/etch/internal/os/bootstrap"
)

func runLiveDevCmd(ctx context.Context, stop context.CancelFunc, cfg supervisorConfig) error {
	runtime.LockOSThread()

	shmDir, err := os.MkdirTemp("", "etch-live-*")
	if err != nil {
		return fmt.Errorf("create live session directory: %w", err)
	}
	defer os.RemoveAll(shmDir)

	if cfg.WorkDir == "" {
		if wd, werr := os.Getwd(); werr == nil {
			cfg.WorkDir = wd
		}
	}

	sockAddr := defaultLiveHostAddr()
	publicCtlAddr := cfg.CtlAddr
	if publicCtlAddr == "" {
		publicCtlAddr = defaultControlAddr(cfg.WorkDir)
	}
	childCtlAddr := defaultLiveChildCtlAddr(publicCtlAddr)
	if runtime.GOOS != "windows" {
		defer os.Remove(childCtlAddr)
	}

	appName := filepath.Base(cfg.WorkDir)
	if cfg.Pkg != "" && cfg.Pkg != "." {
		base := filepath.Base(cfg.Pkg)
		if base != "" && base != "." {
			appName = base
		}
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	liveHost, err := host.New(host.Config{
		Backend:         bootstrap.NewBackend(),
		Addr:            sockAddr,
		CtlAddr:         publicCtlAddr,
		UpstreamCtlAddr: childCtlAddr,
		SHMDir:          shmDir,
		AppName:         appName,
		Background:      cfg.Background,
		ShowDiff:        cfg.LiveDiff,
		AlwaysShowPill:  true,
		OnQuit: func() {
			runCancel()
			if stop != nil {
				stop()
			}
		},
	})
	if err != nil {
		return fmt.Errorf("start live host: %w", err)
	}

	cfg.PublicCtlAddr = liveHost.CtlAddr()
	if cfg.PublicCtlAddr == "" {
		cfg.PublicCtlAddr = publicCtlAddr
	}
	cfg.CtlAddr = childCtlAddr
	cfg.LiveHostAddr = liveHost.Addr()
	cfg.OnBuilding = func(reason string) {
		liveHost.SetBuilding(reason)
	}
	cfg.OnBuildError = func(title, errText string) {
		liveHost.SetError(title, errText)
	}
	cfg.OnSynced = func(totalDur time.Duration) {
		liveHost.SetSynced(totalDur)
	}
	cfg.OnChildCrash = func(stderrTail string) {
		liveHost.SetError("App Crashed", stderrTail)
	}
	cfg.OnToggleDiff = func() bool {
		next := !liveHost.DiffEnabled()
		liveHost.SetDiffEnabled(next)
		return next
	}
	cfg.OnClearVault = liveHost.ClearStateVault
	cfg.OnHostRestart = func(reason string) {
		liveHost.ClearStateVault()
		liveHost.SetBuilding("Tier 3 · " + reason)
	}
	cfg.OnBeginHotPatch = liveHost.BeginHotPatch
	cfg.OnCancelHotPatch = liveHost.CancelHotPatch

	sup, err := newDevSupervisor(cfg)
	if err != nil {
		liveHost.Quit()
		return err
	}

	supErrCh := make(chan error, 1)
	go func() {
		serr := sup.Run(runCtx)
		supErrCh <- serr
		liveHost.Quit()
	}()

	hostErr := liveHost.Run()
	runCancel()
	supErr := <-supErrCh

	if hostErr != nil && !errors.Is(hostErr, context.Canceled) {
		return fmt.Errorf("live host: %w", hostErr)
	}
	return supErr
}

func defaultLiveHostAddr() string {
	if runtime.GOOS == "windows" {
		return "127.0.0.1:0"
	}
	// Keep socket path well under macOS sun_path 104-byte limit.
	return fmt.Sprintf("/tmp/etch-live-%d.sock", os.Getpid())
}

var liveChildCtlSeq atomic.Uint64

func defaultLiveChildCtlAddr(publicCtlAddr string) string {
	if runtime.GOOS == "windows" {
		for range 4 {
			addr := defaultControlAddr("")
			if addr != publicCtlAddr {
				return addr
			}
		}
		return defaultControlAddr("")
	}
	seq := liveChildCtlSeq.Add(1)
	addr := fmt.Sprintf("/tmp/etch-live-child-%d-%d.sock", os.Getpid(), seq)
	if addr == publicCtlAddr {
		addr = fmt.Sprintf("/tmp/etch-live-child-%d-%d-b.sock", os.Getpid(), seq)
	}
	return addr
}
