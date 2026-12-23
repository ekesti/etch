package ctl

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
)

func TestHandleStreamAtomicSnapshotLosslessAcrossConcurrentRings(t *testing.T) {
	rec := probe.NewRecorderMask(probe.MaskAll)
	rec.SetJankBudget(5 * time.Millisecond)
	tag := probe.RegisterSpanTag("ctl.stream.lossless")

	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	streamCl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer streamCl.Close()
	if err := streamCl.StartStream(10, 0); err != nil {
		t.Fatalf("StartStream: %v", err)
	}

	const totalEvents = 60
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for i := range totalEvents {
			rec.Record(probe.FrameRecord{
				Frame:     uint64(i + 1),
				Timestamp: time.Duration(i+1) * 16 * time.Millisecond,
				Total:     12 * time.Millisecond, // jank frame -> writes both ring and jankRing
			})
			rec.RecordInput(probe.InputRecord{Kind: 1, HitNodeID: uint64(i + 1)})
			rec.RecordScope(uint64(i+1), uint32(i+1), probe.ReasonDirtyScope)
			rec.RecordSpan(tag, uint64(i+1), time.Millisecond)
			time.Sleep(time.Millisecond)
		}
	}()

	seenFrames := make(map[uint64]bool, totalEvents)
	seenInputs := make(map[uint64]bool, totalEvents)
	seenScopes := make(map[uint64]bool, totalEvents)
	seenSpans := make(map[uint64]bool, totalEvents)
	var prevLastSeq uint64

	deadline := time.Now().Add(5 * time.Second)
	for len(seenFrames) < totalEvents || len(seenInputs) < totalEvents || len(seenScopes) < totalEvents || len(seenSpans) < totalEvents {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for lossless stream events: frames=%d inputs=%d scopes=%d spans=%d (want %d each)",
				len(seenFrames), len(seenInputs), len(seenScopes), len(seenSpans), totalEvents)
		}
		resp, rerr := streamCl.ReadNext()
		if rerr != nil || !resp.OK {
			t.Fatalf("ReadNext: err=%v resp=%+v", rerr, resp)
		}
		var tick streamTick
		if uerr := json.Unmarshal(resp.Data, &tick, ctlJSONOptions); uerr != nil {
			t.Fatalf("unmarshal tick: %v", uerr)
		}
		if tick.LastSeq < prevLastSeq {
			t.Fatalf("LastSeq regressed: %d < %d", tick.LastSeq, prevLastSeq)
		}
		prevLastSeq = tick.LastSeq
		for _, f := range tick.Frames {
			seenFrames[f.Frame] = true
		}
		for _, in := range tick.Inputs {
			seenInputs[in.HitNodeID] = true
		}
		for _, sc := range tick.Scopes {
			seenScopes[uint64(sc.ScopeID)] = true
		}
		for _, sp := range tick.Spans {
			seenSpans[sp.Frame] = true
		}
	}
	writerWG.Wait()
}

func TestCtlProbeMaskDefaultDisableAndIsolation(t *testing.T) {
	prevGlobal := probe.GlobalMask()
	prevDef := probe.Default().Mask()
	defer func() {
		probe.SetGlobalMask(prevGlobal)
		probe.Default().SetMask(prevDef)
	}()

	// Simulate ETCH_PROBE + explicit globalMask active simultaneously.
	probe.Default().SetMask(probe.MaskAll)
	probe.SetGlobalMask(probe.MaskAll)
	isolated := probe.NewRecorder(false)

	srv, err := ListenWithOptions("127.0.0.1:0", probe.Default(), ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	// `probe mask clear attr` must clear MaskAttribution ONLY without clobbering MaskFrame.
	if resp, err := cl.Command("probe mask clear attr"); err != nil || !resp.OK {
		t.Fatalf("probe mask clear attr: err=%v resp=%+v", err, resp)
	}
	if probe.Default().Has(probe.MaskAttribution) {
		t.Fatal("expected MaskAttribution cleared on probe.Default()")
	}
	if !probe.Default().Has(probe.MaskFrame) {
		t.Fatal("probe mask clear attr clobbered MaskFrame")
	}

	// `probe mask set off` must actually disable probe.Default() even when globalMask was set.
	if resp, err := cl.Command("probe mask set off"); err != nil || !resp.OK {
		t.Fatalf("probe mask set off: err=%v resp=%+v", err, resp)
	}
	if probe.Default().Enabled() || probe.Default().Mask() != probe.MaskOff {
		t.Fatalf("probe mask set off failed to disable defaultRec: mask=%v", probe.Default().Mask())
	}

	// `probe mask set all` on defaultRec must NOT enable unrelated NewRecorder(false) instances.
	if resp, err := cl.Command("probe mask set all"); err != nil || !resp.OK {
		t.Fatalf("probe mask set all: err=%v resp=%+v", err, resp)
	}
	if isolated.Enabled() {
		t.Fatal("probe mask set all on defaultRec leaked into isolated NewRecorder(false)")
	}
}

func TestWaitForFramesGateG06MaskOffAndSingleUpstreamBaselinePoll(t *testing.T) {
	prevGlobal := probe.GlobalMask()
	probe.SetGlobalMask(probe.MaskOff)
	defer probe.SetGlobalMask(prevGlobal)

	// Part 1: Local recorder with MaskOff -> wait_frames must succeed with ZERO ring allocation!
	rec := probe.NewRecorder(false)
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	go func() {
		time.Sleep(15 * time.Millisecond)
		for i := range 2 {
			if !rec.Enabled() {
				return
			}
			rec.Record(probe.FrameRecord{Frame: uint64(i + 1), Total: time.Millisecond})
			time.Sleep(5 * time.Millisecond)
		}
	}()

	if n, err := srv.waitForFrames(2, time.Now().Add(time.Second)); err != nil || n != 2 {
		t.Fatalf("waitForFrames(MaskOff) = (%d, %v), want (2, nil)", n, err)
	}
	if rec.HasStorage() {
		t.Fatal("waitForFrames allocated probeStore despite MaskOff observer")
	}

	// Part 2: Aggregator mode (rec == nil) -> pollUpstreamFrames must NOT double-poll on entry or poll on wakeCh!
	var statusPolls atomic.Int32
	aggSrv, err := ListenWithOptions("127.0.0.1:0", nil, ServerOptions{
		DisableGlobals: true,
		Fallback: func(rawLine string) (Response, bool, error) {
			if strings.TrimSpace(rawLine) == "status" {
				statusPolls.Add(1)
				return responseOK(map[string]any{"frames": 10}), true, nil
			}
			return Response{}, false, nil
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions agg: %v", err)
	}
	defer aggSrv.Close()

	go func() {
		time.Sleep(5 * time.Millisecond)
		aggSrv.NotifyHostFrame()
		aggSrv.NotifyHostFrame()
		aggSrv.NotifyHostFrame()
	}()

	if n, err := aggSrv.waitForFrames(3, time.Now().Add(time.Second)); err != nil || n != 3 {
		t.Fatalf("agg waitForFrames = (%d, %v), want (3, nil)", n, err)
	}
	if got := statusPolls.Load(); got != 1 {
		t.Fatalf("waitForFrames polled upstream status %d times on fast NotifyHostFrame path, want 1 (baseline only)", got)
	}
}

func TestSessionRegistryWorkerHelper(t *testing.T) {
	if os.Getenv("ETCH_CTL_SESSION_LOCK_WORKER") != "1" {
		return
	}
	addr := os.Getenv("ETCH_CTL_SESSION_LOCK_ADDR")
	pid, _ := strconv.Atoi(os.Getenv("ETCH_CTL_SESSION_LOCK_PID"))
	cwd := os.Getenv("ETCH_CTL_SESSION_LOCK_CWD")
	if err := RegisterSession(SessionRecord{
		PID:       pid,
		Addr:      addr,
		CWD:       cwd,
		App:       "worker",
		Mode:      "app",
		StartedAt: time.Now().UnixNano(),
	}); err != nil {
		fmt.Fprintf(os.Stderr, "RegisterSession failed: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestSessionRegistryPerUIDDefaultPathAndCrossProcessLock(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Setenv("ETCH_DEV_SESSIONS_FILE", "")
		got := sessionRegistryPath()
		wantSuffix := fmt.Sprintf("etch-dev-sessions-%d.json", os.Getuid())
		if !strings.HasSuffix(got, wantSuffix) {
			t.Fatalf("default Unix sessionRegistryPath() = %q, want suffix %q", got, wantSuffix)
		}
	}

	// Custom registry path inside a not-yet-created nested directory.
	nestedDir := filepath.Join(t.TempDir(), "nested", "sessions")
	regFile := filepath.Join(nestedDir, "sessions.json")
	t.Setenv("ETCH_DEV_SESSIONS_FILE", regFile)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	parentPID := strconv.Itoa(os.Getpid())
	cwd := t.TempDir()

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cmd := exec.Command(exe, "-test.run=^TestSessionRegistryWorkerHelper$")
			cmd.Env = append(os.Environ(),
				"ETCH_CTL_SESSION_LOCK_WORKER=1",
				"ETCH_DEV_SESSIONS_FILE="+regFile,
				fmt.Sprintf("ETCH_CTL_SESSION_LOCK_ADDR=127.0.0.1:%d", 61000+idx),
				"ETCH_CTL_SESSION_LOCK_PID="+parentPID,
				"ETCH_CTL_SESSION_LOCK_CWD="+cwd,
			)
			if out, cerr := cmd.CombinedOutput(); cerr != nil {
				errCh <- fmt.Errorf("worker %d: %v (%s)", idx, cerr, string(out))
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for werr := range errCh {
		t.Fatal(werr)
	}

	// All 8 concurrent cross-process registrations must survive without lost updates.
	sessions, err := ListSessions()
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != workers {
		t.Fatalf("cross-process concurrent RegisterSession lost updates: got %d sessions, want %d", len(sessions), workers)
	}
	if _, err := os.Stat(regFile + ".lock"); err != nil {
		t.Fatalf("expected sibling .lock file to remain in place (no flock unlink race): %v", err)
	}
}
