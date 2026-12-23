package ctl

import (
	"encoding/json/v2"
	"net"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
)

func TestPROBE13DynamicHooksPixelJankAndFallback(t *testing.T) {
	rec := probe.NewRecorderMask(probe.MaskAll)
	rec.SetJankBudget(5 * time.Millisecond)
	rec.Record(probe.FrameRecord{Frame: 1, Total: 12 * time.Millisecond, ItemCount: 42})

	t.Setenv("ETCH_DEV_CTL", "127.0.0.1:0")
	t.Setenv("ETCH_PROBE_ADDR", "")
	t.Setenv("ETCH_DEV_SUPERVISED", "1")
	srv, err := StartEnv(rec)
	if err != nil {
		t.Fatalf("StartEnv: %v", err)
	}
	defer func() { _ = CloseActive() }()

	// 1. With no hooks registered, StartEnv must NOT shadow built-in builders (and status.Runtime stays nil).
	resp := srv.ExecCommand("status")
	if !resp.OK {
		t.Fatalf("status failed: %+v", resp)
	}
	var st statusView
	if err := json.Unmarshal(resp.Data, &st, ctlJSONOptions); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.Runtime != nil {
		t.Fatalf("expected nil Runtime when no Info hook is registered, got %+v", st.Runtime)
	}

	l1Resp := srv.ExecCommand(CmdL1)
	if !l1Resp.OK {
		t.Fatalf("l1 failed: %+v", l1Resp)
	}
	var l1 L1Bundle
	if err := json.Unmarshal(l1Resp.Data, &l1, ctlJSONOptions); err != nil {
		t.Fatalf("unmarshal l1: %v", err)
	}
	if l1.Probe.TotalFrames == 0 {
		t.Fatalf("expected fallback buildL1Bundle to report recorded frames, got %+v", l1.Probe)
	}

	// 2. Registering Hooks{Pixel, Jank} must dispatch both dynamically!
	unreg := RegisterHooks(Hooks{
		Pixel: func(x, y float32) (ExplainPixelResult, error) {
			return ExplainPixelResult{X: x, Y: y, Hex: "#112233ff"}, nil
		},
		Jank: func(limit int) JankBundleResult {
			return JankBundleResult{ThresholdMS: 9.5, Frames: []JankFrameEntry{{Seq: 77, Cause: "hook-jank"}}}
		},
	})
	defer unreg()

	pxResp := srv.ExecCommand("pixel 12.5 34.5")
	if !pxResp.OK {
		t.Fatalf("pixel via RegisterHooks failed: %+v", pxResp)
	}
	var px ExplainPixelResult
	if err := json.Unmarshal(pxResp.Data, &px, ctlJSONOptions); err != nil {
		t.Fatalf("unmarshal pixel: %v", err)
	}
	if px.Hex != "#112233ff" || px.X != 12.5 || px.Y != 34.5 {
		t.Fatalf("unexpected pixel result: %+v", px)
	}

	jbResp := srv.ExecCommand("jank bundle --limit 5")
	if !jbResp.OK {
		t.Fatalf("jank bundle via RegisterHooks failed: %+v", jbResp)
	}
	var jb JankBundleResult
	if err := json.Unmarshal(jbResp.Data, &jb, ctlJSONOptions); err != nil {
		t.Fatalf("unmarshal jank bundle: %v", err)
	}
	if jb.ThresholdMS != 9.5 || len(jb.Frames) != 1 || jb.Frames[0].Cause != "hook-jank" {
		t.Fatalf("unexpected jank bundle result: %+v", jb)
	}
}

func TestPROBE14ExpandTemplateNestedJSONAndSnapshotBuildNSScaling(t *testing.T) {
	ctx := TemplateContext{Frame: 42, Seq: 99, RuleID: "r1"}

	// Nested JSON braces must not swallow {frame} or {seq}.
	got := ExpandTemplate(`screenshot {"out":"/tmp/jank-{frame}.png","meta":{"seq":"{seq}","keep":"{unknown}"}}`, ctx)
	want := `screenshot {"out":"/tmp/jank-42.png","meta":{"seq":"99","keep":"{unknown}"}}`
	if got != want {
		t.Fatalf("ExpandTemplate nested JSON:\n got: %s\nwant: %s", got, want)
	}
	// Plain JSON with no placeholders must pass through verbatim.
	plain := `{"a":{"b":1}}`
	if got := ExpandTemplate(plain, ctx); got != plain {
		t.Fatalf("ExpandTemplate plain JSON = %q, want %q", got, plain)
	}

	// snapshot_build_ns compares in raw nanoseconds: 2ms == 2_000_000 ns, 500us == 500_000 ns.
	predMS, err := CompileRulePred("frame", "snapshot_build_ns > 2ms")
	if err != nil {
		t.Fatalf("CompileRulePred(2ms): %v", err)
	}
	if predMS.EvalFrame(&probe.FrameRecord{SnapshotBuildNS: 1_500_000}) {
		t.Fatal("1.5ms should NOT match snapshot_build_ns > 2ms")
	}
	if !predMS.EvalFrame(&probe.FrameRecord{SnapshotBuildNS: 2_500_000}) {
		t.Fatal("2.5ms MUST match snapshot_build_ns > 2ms")
	}
	predUS, err := CompileRulePred("frame", "snapshot_build_ns >= 500us")
	if err != nil {
		t.Fatalf("CompileRulePred(500us): %v", err)
	}
	if predUS.EvalFrame(&probe.FrameRecord{SnapshotBuildNS: 400_000}) {
		t.Fatal("400us should NOT match >= 500us")
	}
	if !predUS.EvalFrame(&probe.FrameRecord{SnapshotBuildNS: 500_000}) {
		t.Fatal("500us MUST match >= 500us")
	}
	// Other _ms fields must remain millisecond-scaled.
	predTot, err := CompileRulePred("frame", "total_ms > 2ms")
	if err != nil {
		t.Fatalf("CompileRulePred(total_ms): %v", err)
	}
	if !predTot.EvalFrame(&probe.FrameRecord{Total: 3 * time.Millisecond}) {
		t.Fatal("3ms must match total_ms > 2ms")
	}
}

func TestPROBE15HandleStreamWriteDeadlineAndCleanEOFJoin(t *testing.T) {
	rec := probe.NewRecorderMask(probe.MaskFrame)
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}

	// Open a raw stream client that stays connected (idle on client->server reads) and verify
	// Server.Close() closes conn before joining eofCh and returns promptly without hanging.
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(srv.Addr(), "tcp://"), time.Second)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("stream 50\n")); err != nil {
		_ = srv.Close()
		t.Fatalf("write stream cmd: %v", err)
	}
	// Read at least one tick to confirm handleStream is active.
	buf := make([]byte, 4096)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buf)
	if err != nil || n == 0 {
		_ = srv.Close()
		t.Fatalf("failed reading initial stream tick: n=%d err=%v", n, err)
	}

	// Close server while client keeps its socket open: must finish quickly (no <-eofCh deadlock!).
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- srv.Close()
	}()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("srv.Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("srv.Close hung waiting on handleStream eofCh!")
	}
}
