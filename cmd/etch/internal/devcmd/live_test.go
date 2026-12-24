package devcmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/internal/devhost/host"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/mock"
)

func initLiveTestModule(t *testing.T, appDir, repoRoot string) {
	t.Helper()
	rootMod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("module ekesti.dev/etch/liveapp\n\n")
	for _, line := range strings.Split(string(rootMod), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "module ") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\nrequire ekesti.dev/etch v0.0.0\n\nreplace ekesti.dev/etch => %s\n", filepath.ToSlash(repoRoot))
	if err := os.WriteFile(filepath.Join(appDir, "go.mod"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	// Copy go.sum so offline/nix builds resolve identically.
	if sumBytes, err := os.ReadFile(filepath.Join(repoRoot, "go.sum")); err == nil {
		_ = os.WriteFile(filepath.Join(appDir, "go.sum"), sumBytes, 0o644)
	}
}

func TestLiveSupervisorTwoProcessReloadAndStateHandover(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping multi-process go build live reload test in -short mode")
	}

	repoRoot := repoRootDir(t)
	appDir := t.TempDir()
	shmDir := t.TempDir()
	initLiveTestModule(t, appDir, repoRoot)

	writeAppSource := func(tag string, hex uint32) {
		t.Helper()
		src := fmt.Sprintf(`package main

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/devhost/devparam"
	"ekesti.dev/etch/ui"
)

const tagLabel = %q

func main() {
	stateVal := tagLabel
	_ = devparam.OnReload("live-key", func() ([]byte, error) {
		return json.Marshal("saved-from-" + stateVal)
	}, func(raw []byte) error {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			stateVal = "restored:" + s
		}
		return nil
	})
	_ = os.WriteFile(filepath.Join(%q, "boot-"+tagLabel+".txt"), []byte(stateVal), 0o644)
	fmt.Printf("BOOT=%%s\n", stateVal)

	etch.App.WhenReady(func() {
		view := ui.New(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Px(320), ui.Px(200)).Bg(ui.Hex(0x%06x))
		})
		_, _ = etch.NewWindow(etch.WindowOptions{
			Title:   "LiveChild-" + tagLabel,
			Width:   320,
			Height:  200,
			Content: view.Content(),
		})
	})
	_ = etch.App.Run()
}
`, tag, appDir, hex)
		if err := os.WriteFile(filepath.Join(appDir, "main.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeAppSource("gen1", 0x1E5AD2)

	mockB := mock.New()
	liveHost, err := host.New(host.Config{
		Backend: mockB,
		Addr:    "127.0.0.1:0",
		SHMDir:  shmDir,
		GPUPref: "software",
		AppName: "LiveReloadE2E",
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	hostErrCh := make(chan error, 1)
	go func() { hostErrCh <- liveHost.Run() }()
	defer func() {
		liveHost.Quit()
		<-hostErrCh
	}()

	var mu sync.Mutex
	var swaps int
	swapCh := make(chan int, 4)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	buf := &safeBuffer{}
	ctlAddr := fmt.Sprintf("/tmp/etch-live-ctl-%d.sock", os.Getpid())
	if runtime.GOOS == "windows" {
		ctlAddr = defaultControlAddr("")
	} else {
		t.Cleanup(func() { _ = os.Remove(ctlAddr) })
	}
	sup, err := newDevSupervisor(supervisorConfig{
		WorkDir:      appDir,
		Pkg:          ".",
		WatchDirs:    []string{appDir},
		CtlAddr:      ctlAddr,
		Interval:     40 * time.Millisecond,
		ReloadState:  true,
		Interactive:  false,
		NoColor:      true,
		Stdout:       buf,
		Stderr:       buf,
		LiveMode:     true,
		LiveHostAddr: liveHost.Addr(),
		OnBuilding:   func(reason string) { liveHost.SetBuilding(reason) },
		OnBuildError: func(title, text string) {
			liveHost.SetError(title, text)
			t.Logf("OnBuildError %s:\n%s", title, text)
		},
		OnSynced:     func(d time.Duration) { liveHost.SetSynced(d) },
		OnChildCrash: func(tail string) { liveHost.SetError("App Crashed", tail) },
		OnSwap: func(pid int, _, _ time.Duration) {
			mu.Lock()
			swaps++
			n := swaps
			mu.Unlock()
			swapCh <- n
		},
	})
	if err != nil {
		t.Fatalf("newDevSupervisor: %v", err)
	}

	supDone := make(chan error, 1)
	go func() { supDone <- sup.Run(ctx) }()
	defer func() {
		cancel()
		<-supDone
	}()

	// Wait for gen1 launch + host connection.
	select {
	case <-swapCh:
	case <-time.After(90 * time.Second):
		t.Fatalf("timed out waiting for initial live child build & start; log:\n%s", buf.String())
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && (!liveHost.ActiveClientConnected() || len(mockB.Windows()) == 0) {
		time.Sleep(20 * time.Millisecond)
	}
	if !liveHost.ActiveClientConnected() || len(mockB.Windows()) != 1 {
		t.Fatalf("gen1 did not attach single host window: connected=%v wins=%d", liveHost.ActiveClientConnected(), len(mockB.Windows()))
	}

	// Give gen1 a moment to register ctl listener before triggering gen2 edit.
	time.Sleep(200 * time.Millisecond)

	// Trigger code edit -> rebuild gen2 -> state handover + persistent window reuse!
	writeAppSource("gen2", 0x28C86E)

	select {
	case n := <-swapCh:
		if n < 2 {
			t.Fatalf("unexpected swap count %d", n)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("timed out waiting for gen2 live reload swap")
	}

	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !liveHost.ActiveClientConnected() {
		time.Sleep(20 * time.Millisecond)
	}
	if !liveHost.ActiveClientConnected() {
		t.Fatal("gen2 did not reconnect to Process A live host")
	}
	if got := len(mockB.Windows()); got != 1 {
		t.Fatalf("mock backend window count = %d after reload, want 1 (same window preserved)", got)
	}

	// Note: gen2 inherits the already-visible persistent host window and gets an immediate Frame kickoff.
	// Verify OnReload state preserved from gen1 into gen2!
	boot2, err := os.ReadFile(filepath.Join(appDir, "boot-gen2.txt"))
	if err != nil {
		t.Fatalf("read boot-gen2.txt: %v", err)
	}
	if !strings.Contains(string(boot2), "restored:saved-from-gen1") {
		t.Fatalf("gen2 OnReload state = %q, want restored:saved-from-gen1", string(boot2))
	}
	// Verify gen2 renders its updated green pixel color cleanly on the persistent window.
	pixelDeadline := time.Now().Add(5 * time.Second)
	var gotPix [4]byte
	for time.Now().Before(pixelDeadline) {
		pix, stride, w, ht, ok := liveHost.LastPixels()
		if ok && w > 80 && ht > 100 {
			off := 100*stride + 80*4
			if off+4 <= len(pix) {
				gotPix = [4]byte{pix[off], pix[off+1], pix[off+2], pix[off+3]}
				if gotPix == [4]byte{40, 200, 110, 255} {
					break
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if gotPix != [4]byte{40, 200, 110, 255} {
		t.Fatalf("gen2 rendered pixel at (80,100) = %v, want [40 200 110 255]", gotPix)
	}
}

func TestLiveSupervisorTier0InstantPatchTier1PromotionAndColdReset(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping multi-tier E2E live reload test in -short mode")
	}

	repoRoot := repoRootDir(t)
	appDir := t.TempDir()
	shmDir := t.TempDir()

	writeSrc := func(title string, hex uint32) {
		t.Helper()
		src := fmt.Sprintf(`package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/devhost/devparam"
	"ekesti.dev/etch/ui"
)

func main() {
	stateVal := "fresh"
	_ = devparam.OnReload("live-counter", func() ([]byte, error) {
		return json.Marshal("saved-from-" + stateVal)
	}, func(raw []byte) error {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			stateVal = "restored:" + s
		}
		return nil
	})

	etch.App.WhenReady(func() {
		f, err := os.OpenFile(filepath.Join(%q, "boot-log.txt"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			_, _ = f.WriteString(stateVal + "\n")
			_ = f.Close()
		}
		view := ui.New(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Px(320), ui.Px(200)).Bg(ui.Hex(0x%06x))
		})
		_, _ = etch.NewWindow(etch.WindowOptions{
			Title:   %q,
			Width:   320,
			Height:  200,
			Content: view.Content(),
		})
	})
	_ = etch.App.Run()
}
`, appDir, hex, title)
		if err := os.WriteFile(filepath.Join(appDir, "main.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	initLiveTestModule(t, appDir, repoRoot)
	writeSrc("TierTest", 0x1E5AD2)

	mockB := mock.New()
	liveHost, err := host.New(host.Config{
		Backend: mockB,
		Addr:    "127.0.0.1:0",
		SHMDir:  shmDir,
		GPUPref: "software",
		AppName: "Tier0E2E",
	})
	if err != nil {
		t.Fatalf("host.New: %v", err)
	}
	hostErrCh := make(chan error, 1)
	go func() { hostErrCh <- liveHost.Run() }()
	defer func() {
		liveHost.Quit()
		<-hostErrCh
	}()

	var mu sync.Mutex
	var swaps int
	swapCh := make(chan int, 8)
	tier0Ch := make(chan int, 8)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	buf := &safeBuffer{}
	ctlAddr := fmt.Sprintf("/tmp/etch-live-t0-%d.sock", os.Getpid())
	if runtime.GOOS == "windows" {
		ctlAddr = defaultControlAddr("")
	} else {
		t.Cleanup(func() { _ = os.Remove(ctlAddr) })
	}

	sup, err := newDevSupervisor(supervisorConfig{
		WorkDir:          appDir,
		Pkg:              ".",
		WatchDirs:        []string{appDir},
		CtlAddr:          ctlAddr,
		Interval:         40 * time.Millisecond,
		ReloadState:      true,
		Interactive:      false,
		NoColor:          true,
		Stdout:           buf,
		Stderr:           buf,
		LiveMode:         true,
		LiveHostAddr:     liveHost.Addr(),
		OnBuilding:       func(reason string) { liveHost.SetBuilding(reason) },
		OnBuildError:     func(title, text string) { liveHost.SetError(title, text) },
		OnSynced:         func(d time.Duration) { liveHost.SetSynced(d) },
		OnChildCrash:     func(tail string) { liveHost.SetError("App Crashed", tail) },
		OnClearVault:     liveHost.ClearStateVault,
		OnHostRestart:    func(reason string) { liveHost.ClearStateVault(); liveHost.SetBuilding("Tier 3 · " + reason) },
		OnBeginHotPatch:  liveHost.BeginHotPatch,
		OnCancelHotPatch: liveHost.CancelHotPatch,
		OnTier0Patch:     func(n int, _ time.Duration) { tier0Ch <- n },
		OnSwap: func(_ int, _, _ time.Duration) {
			mu.Lock()
			swaps++
			n := swaps
			mu.Unlock()
			swapCh <- n
		},
	})
	if err != nil {
		t.Fatalf("newDevSupervisor: %v", err)
	}

	supDone := make(chan error, 1)
	go func() { supDone <- sup.Run(ctx) }()
	defer func() {
		cancel()
		<-supDone
	}()

	waitPixel := func(want [4]byte, desc string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		var got [4]byte
		for time.Now().Before(deadline) {
			pix, stride, w, ht, ok := liveHost.LastPixels()
			if ok && w > 80 && ht > 100 {
				off := 100*stride + 80*4
				if off+4 <= len(pix) {
					got = [4]byte{pix[off], pix[off+1], pix[off+2], pix[off+3]}
					if got == want {
						return
					}
				}
			}
			if len(mockB.Windows()) > 0 {
				mockB.Post(func() {
					for _, mw := range mockB.Windows() {
						if mw.H != nil {
							mw.H.SurfaceEvent(driver.SurfaceEvent{Kind: driver.SurfaceFrame})
						}
					}
				})
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("%s: timed out waiting for pixel %v, last=%v (connected=%v wins=%d)\nlog:\n%s",
			desc, want, got, liveHost.ActiveClientConnected(), len(mockB.Windows()), buf.String())
	}

	waitBootLine := func(idx int) string {
		t.Helper()
		logPath := filepath.Join(appDir, "boot-log.txt")
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(logPath); err == nil {
				lines := strings.Split(strings.TrimSpace(string(b)), "\n")
				if len(lines) > idx && lines[idx] != "" {
					return lines[idx]
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		b, _ := os.ReadFile(logPath)
		t.Fatalf("timed out waiting for boot-log line #%d; content=%q", idx, string(b))
		return ""
	}

	// 1. Wait for initial build + Frame 1 blue render (proves View build & ctl ready).
	select {
	case <-swapCh:
	case <-time.After(90 * time.Second):
		t.Fatalf("timed out waiting for initial launch; log:\n%s", buf.String())
	}
	if line0 := waitBootLine(0); line0 != "fresh" {
		t.Fatalf("boot #1 state = %q, want fresh", line0)
	}
	waitPixel([4]byte{30, 90, 210, 255}, "initial blue frame")
	pid1 := sup.ChildPID()
	if pid1 == 0 {
		t.Fatal("expected non-zero ChildPID")
	}

	// 2. Edit ONLY Ui color literal -> Tier 0 hot-patch (same PID, 0 rebuilds, pixel turns green!).
	writeSrc("TierTest", 0x28C86E)
	select {
	case n := <-tier0Ch:
		if n != 1 {
			t.Fatalf("expected 1 Tier 0 literal patch, got %d", n)
		}
	case n := <-swapCh:
		t.Fatalf("expected Tier 0 hot-patch without rebuild, got Tier 1 swap #%d; log:\n%s", n, buf.String())
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for Tier 0 patch; log:\n%s", buf.String())
	}
	if got := sup.ChildPID(); got != pid1 {
		t.Fatalf("Tier 0 changed PID: got %d, want %d", got, pid1)
	}
	if got := buf.String(); !strings.Contains(got, "Patched 1 value in main.go (") || strings.Contains(got, "[reload]") {
		t.Fatalf("live patch did not report the file or was labeled as a reload: %s", got)
	}
	waitPixel([4]byte{40, 200, 110, 255}, "Tier 0 patched green frame")

	// 3. Edit Window Title literal (outside View build) -> Process B reports stale=true -> promotes to Tier 1!
	writeSrc("TierTestV2", 0x28C86E)
	select {
	case n := <-swapCh:
		if n != 2 {
			t.Fatalf("expected Tier 1 promoted swap #2, got %d", n)
		}
	case <-time.After(60 * time.Second):
		t.Fatalf("timed out waiting for stale-slot Tier 1 promotion; log:\n%s", buf.String())
	}
	if pid2 := sup.ChildPID(); pid2 == 0 || pid2 == pid1 {
		t.Fatalf("expected new PID after Tier 1 promotion: pid1=%d pid2=%d", pid1, pid2)
	}
	if got := buf.String(); strings.Count(got, "[reload] main.go (") != 1 {
		t.Fatalf("expected one reload after patch promotion: %s", got)
	}
	if line1 := waitBootLine(1); !strings.Contains(line1, "restored:saved-from-fresh") {
		t.Fatalf("expected OnReload preserved across Tier 1 promotion, got %q", line1)
	}
	waitPixel([4]byte{40, 200, 110, 255}, "Tier 1 promoted green frame")

	// 4. Cold reset (Shift+R path) clears StateVault and boots fresh!
	sup.keyCh <- "R"
	select {
	case n := <-swapCh:
		if n != 3 {
			t.Fatalf("expected cold reset swap #3, got %d", n)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for cold reset swap; log:\n%s", buf.String())
	}
	if line2 := waitBootLine(2); line2 != "fresh" {
		t.Fatalf("expected clean fresh state after cold reset, got %q", line2)
	}
	waitPixel([4]byte{40, 200, 110, 255}, "cold reset green frame")
	if keys, _ := liveHost.StateVaultStats(); keys != 0 {
		t.Fatalf("expected empty Host StateVault after cold reset, got %d keys", keys)
	}
}
