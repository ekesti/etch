package devcmd

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestWatcherAndTierShaderChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	shDir := filepath.Join(dir, "shaders")
	if err := os.MkdirAll(shDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shFile := filepath.Join(shDir, "fx.etch.wgsl")
	if err := os.WriteFile(shFile, []byte("// etch:shader name=fx\nfn etch_main(frag: EtchFrag) -> vec4f { return frag.color; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := newWatcher(watcherConfig{
		Roots:    []string{dir},
		Poll:     25 * time.Millisecond,
		Debounce: 40 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evCh := make(chan watchEvent, 4)
	go w.run(ctx, evCh)

	if err := os.WriteFile(shFile, []byte("// etch:shader name=fx blend=add\nfn etch_main(frag: EtchFrag) -> vec4f { return frag.color; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var ev watchEvent
	select {
	case ev = <-evCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for .etch.wgsl watch event")
	}
	if ev.Kind != changeShader || len(ev.ShaderFiles) != 1 || ev.ShaderFiles[0] != filepath.Clean(shFile) {
		t.Fatalf("unexpected shader watch event: %+v", ev)
	}
	dec := classifyReloadEvent(ev, dir, nil)
	if dec.Tier != tier1ProcessSwap {
		t.Fatalf("classifyReloadEvent(.etch.wgsl) tier = %s, want tier1-swap", dec.Tier)
	}
}

func TestSupervisorShaderInitialBuildAndHotReload(t *testing.T) {
	dir := t.TempDir()
	writeTestModule(t, dir)

	shDir := filepath.Join(dir, "shaders")
	if err := os.MkdirAll(shDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shFile := filepath.Join(shDir, "tint.etch.wgsl")
	if err := os.WriteFile(shFile, []byte(`// etch:shader name=tint blend=premul textures=1
struct Params {
    gain: f32,
}
fn etch_main(frag: EtchFrag, p: Params) -> vec4f {
    return etch_sample(0, frag.uv) * frag.color * p.gain;
}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"ekesti.dev/etch/devharness/shaders"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type shaderStatus struct {
	Name  string ` + "`json:\"name\"`" + `
	Blend string ` + "`json:\"blend\"`" + `
	Valid bool   ` + "`json:\"valid\"`" + `
	Hash  uint64 ` + "`json:\"hash\"`" + `
}

func main() {
	done := make(chan struct{})
	var once sync.Once
	quit := func() { once.Do(func() { close(done) }) }

	ctl.RegisterCommand("shd", func(_ []string) (any, error) {
		_ = shaders.TintParams{Gain: 1.0}.Uniforms()
		return shaderStatus{
			Name:  shaders.Tint.Name(),
			Blend: shaders.Tint.BlendMode().String(),
			Valid: shaders.Tint.Valid(),
			Hash:  shaders.Tint.Hash(),
		}, nil
	})
	ctl.RegisterCommand(ctl.CmdSession, func(args []string) (any, error) {
		if len(args) > 0 && args[0] == "quit" {
			time.AfterFunc(10*time.Millisecond, quit)
			return map[string]bool{"quitting": true}, nil
		}
		return map[string]bool{"ok": true}, nil
	})

	if _, err := ctl.StartEnv(probe.Default()); err != nil {
		os.Exit(3)
	}
	defer func() { _ = ctl.CloseActive() }()

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-done:
	case <-sig:
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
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
		CtlAddr:     ctlAddr,
		Interval:    30 * time.Millisecond,
		ReloadState: false,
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

	var pid1 int
	select {
	case pid1 = <-swapCh:
	case rerr := <-runDone:
		t.Fatalf("supervisor exited early: %v\nstdout:\n%s\nstderr:\n%s", rerr, outBuf.String(), errBuf.String())
	case <-time.After(90 * time.Second):
		t.Fatalf("timed out waiting for initial child\nstdout:\n%s\nstderr:\n%s", outBuf.String(), errBuf.String())
	}

	queryShader := func() (name, blend string, valid bool, hash uint64, ok bool) {
		cl, err := ctl.Dial(ctlAddr)
		if err != nil {
			return "", "", false, 0, false
		}
		defer cl.Close()
		resp, cerr := cl.Command("shd")
		if cerr != nil || !resp.OK {
			return "", "", false, 0, false
		}
		var st struct {
			Name  string `json:"name"`
			Blend string `json:"blend"`
			Valid bool   `json:"valid"`
			Hash  uint64 `json:"hash"`
		}
		if json.Unmarshal(resp.Data, &st) != nil {
			return "", "", false, 0, false
		}
		return st.Name, st.Blend, st.Valid, st.Hash, true
	}

	var name, blend string
	var valid bool
	var hash1 uint64
	initDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(initDeadline) {
		var ok bool
		name, blend, valid, hash1, ok = queryShader()
		if ok {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if name != "tint" || blend != "premul" || !valid || hash1 == 0 {
		t.Fatalf("initial shader status = (name=%q blend=%q valid=%v hash=%x), want (tint, premul, true, !=0)", name, blend, valid, hash1)
	}

	// Broken WGSL edit keeps pid1 alive and triggers OnBuildFailed.
	if err := os.WriteFile(shFile, []byte("// etch:shader name=tint blend=add\nfn etch_main(frag: EtchFrag) -> vec4f { return nonexistent_fn(); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-failCh:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for shader compile failure")
	}
	if sup.ChildPID() != pid1 {
		t.Fatalf("child PID changed during broken shader edit: %d -> %d", pid1, sup.ChildPID())
	}

	// Fix shader with blend=add -> regenerates shaders*_gen.go, rebuilds, and swaps to pid2!
	if err := os.WriteFile(shFile, []byte(`// etch:shader name=tint blend=add textures=2
struct Params {
    gain: f32,
}
fn etch_main(frag: EtchFrag, p: Params) -> vec4f {
    return etch_sample_nv12(frag.uv, 0, false) * frag.color * p.gain;
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	var pid2 int
	select {
	case pid2 = <-swapCh:
	case <-time.After(60 * time.Second):
		t.Fatalf("timed out waiting for shader hot reload\nstdout:\n%s\nstderr:\n%s", outBuf.String(), errBuf.String())
	}
	if pid2 <= 0 || pid2 == pid1 {
		t.Fatalf("expected new PID after shader reload, got pid2=%d (pid1=%d)", pid2, pid1)
	}

	var hash2 uint64
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		name, blend, valid, hash2, ok = queryShader()
		if ok && blend == "add" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if name != "tint" || blend != "add" || !valid || hash2 == 0 || hash2 == hash1 {
		t.Fatalf("reloaded shader status = (name=%q blend=%q valid=%v hash=%x prev=%x), want (tint, add, true, new hash)", name, blend, valid, hash2, hash1)
	}
}
