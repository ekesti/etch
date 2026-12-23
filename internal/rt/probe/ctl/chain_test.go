package ctl

import (
	"encoding/json/v2"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
)

func TestChainConditionalsWaitFramesAndTemplates(t *testing.T) {
	rec := probe.NewRecorder(false)
	var idle atomic.Bool
	var calls atomic.Int32

	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			"mock-shot": func(args []string, _ string) (any, error) {
				n := calls.Add(1)
				path := ""
				if len(args) > 0 {
					path = args[0]
				}
				return map[string]any{"path": path, "shot_n": n}, nil
			},
			CmdAudit: func(args []string, _ string) (any, error) {
				if len(args) > 0 && args[0] == "idle" {
					return map[string]any{"idle": idle.Load()}, nil
				}
				return nil, fmt.Errorf("unexpected audit args: %v", args)
			},
			"fail-cmd": func(_ []string, _ string) (any, error) {
				return nil, fmt.Errorf("boom")
			},
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	// Feed 3 frames and flip idle=true asynchronously after a brief delay.
	go func() {
		time.Sleep(30 * time.Millisecond)
		for i := range 3 {
			rec.Record(probe.FrameRecord{Frame: uint64(i + 1), Total: time.Millisecond})
			time.Sleep(10 * time.Millisecond)
		}
		idle.Store(true)
	}()

	spec := ChainSpec{
		Vars: map[string]string{"dir": "/tmp/chain"},
		Steps: []ChainStep{
			{ID: "p", Cmd: "ping"},
			{If: "prev.pong == true", ID: "s1", Cmd: "mock-shot {vars.dir}/a.png"},
			{Unless: "step.s1.shot_n == 1", Cmd: "mock-shot should-skip"},
			{WaitFrames: 2},
			{WaitIdleMS: 2000},
			{If: "prev.idle == true", Cmd: "mock-shot {vars.dir}/after-idle-{step.s1.shot_n}.png"},
		},
	}
	rawSpec, _ := json.Marshal(spec)
	var res ChainResult
	if err := cl.DoJSON("chain "+string(rawSpec), &res); err != nil {
		t.Fatalf("chain DoJSON: %v", err)
	}
	if !res.OK || res.Succeeded != 5 || res.Skipped != 1 || res.Failed != 0 {
		t.Fatalf("unexpected ChainResult: %+v", res)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("mock-shot called %d times, want 2", got)
	}
	if res.Steps[5].Cmd != "mock-shot /tmp/chain/after-idle-1.png" {
		t.Fatalf("template mismatch: got %q", res.Steps[5].Cmd)
	}

	// Test stop_on_error vs on_error: continue
	errSpec := ChainSpec{
		Steps: []ChainStep{
			{Cmd: "fail-cmd"},
			{Cmd: "mock-shot unreachable"},
		},
	}
	rawErr, _ := json.Marshal(errSpec)
	var errRes ChainResult
	if err := cl.DoJSON("chain "+string(rawErr), &errRes); err != nil {
		t.Fatalf("chain errSpec: %v", err)
	}
	if errRes.OK || errRes.Failed != 1 || len(errRes.Steps) != 1 {
		t.Fatalf("expected abort after step 0: %+v", errRes)
	}

	contSpec := ChainSpec{
		Steps: []ChainStep{
			{Cmd: "fail-cmd", OnError: "continue"},
			{If: "prev.ok == false", Cmd: "mock-shot recovered"},
		},
	}
	rawCont, _ := json.Marshal(contSpec)
	var contRes ChainResult
	if err := cl.DoJSON("chain "+string(rawCont), &contRes); err != nil {
		t.Fatalf("chain contSpec: %v", err)
	}
	if contRes.OK || contRes.Succeeded != 1 || contRes.Failed != 1 || len(contRes.Steps) != 2 {
		t.Fatalf("unexpected continue ChainResult: %+v", contRes)
	}
}

func TestChainWaitUntilHostNotifyAndDepthGuard(t *testing.T) {
	var count atomic.Int32
	upSrv, err := ListenWithOptions("127.0.0.1:0", nil, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			"counter": func(_ []string, _ string) (any, error) {
				return map[string]any{"n": count.Add(1)}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("upstream: %v", err)
	}
	defer upSrv.Close()

	upCli, err := Dial(upSrv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer upCli.Close()

	// Aggregator server (rec == nil, DisableGlobals: true) proxying upstream.
	aggSrv, err := ListenWithOptions("127.0.0.1:0", nil, ServerOptions{
		DisableGlobals: true,
		Fallback: func(rawLine string) (Response, bool, error) {
			resp, err := upCli.Command(rawLine)
			if err != nil {
				return Response{}, false, err
			}
			return resp, true, nil
		},
	})
	if err != nil {
		t.Fatalf("agg: %v", err)
	}
	defer aggSrv.Close()

	go func() {
		time.Sleep(25 * time.Millisecond)
		aggSrv.NotifyHostFrame()
		aggSrv.NotifyHostFrame()
	}()

	cl, err := Dial(aggSrv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	spec := ChainSpec{
		Steps: []ChainStep{
			{WaitFrames: 2},
			{WaitUntil: &WaitUntilSpec{Cmd: "counter", Predicate: "n >= 3", TimeoutMS: 2000, IntervalMS: 10}},
			{Cmd: "wait-check", If: "prev.n < 0"}, // skipped
		},
	}
	raw, _ := json.Marshal(spec)
	var res ChainResult
	if err := cl.DoJSON("chain "+string(raw), &res); err != nil {
		t.Fatalf("chain wait_until: %v", err)
	}
	if !res.OK || res.Succeeded != 2 || res.Skipped != 1 {
		t.Fatalf("unexpected agg chain result: %+v", res)
	}

	// Verify recursion depth guard prevents infinite chain->chain loops.
	inner, _ := json.Marshal(ChainSpec{Steps: []ChainStep{{Cmd: "ping"}}})
	loopSpec := ChainSpec{
		Steps: []ChainStep{{Cmd: "chain " + string(inner)}},
	}
	for range maxChainDepth {
		b, _ := json.Marshal(loopSpec)
		loopSpec = ChainSpec{Steps: []ChainStep{{Cmd: "chain " + string(b)}}}
	}
	rawLoop, _ := json.Marshal(loopSpec)
	var loopRes ChainResult
	if err := cl.DoJSON("chain "+string(rawLoop), &loopRes); err != nil {
		t.Fatalf("deep chain DoJSON: %v", err)
	}
	if loopRes.OK {
		t.Fatalf("expected deep chain recursion guard to fail cleanly: %+v", loopRes)
	}
}

func TestPROBE17ChainWaitReportsNonZeroWaitedMS(t *testing.T) {
	t.Parallel()
	rec := probe.NewRecorder(false)
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	spec := ChainSpec{Steps: []ChainStep{{WaitMS: 15}}}
	raw, _ := json.Marshal(spec)
	var res ChainResult
	if err := cl.DoJSON("chain "+string(raw), &res); err != nil {
		t.Fatalf("chain wait: %v", err)
	}
	if !res.OK || len(res.Steps) != 1 {
		t.Fatalf("unexpected wait chain result: %+v", res)
	}
	var payload struct {
		WaitedMS float64 `json:"waited_ms"`
	}
	if err := json.Unmarshal(res.Steps[0].Data, &payload); err != nil {
		t.Fatalf("unmarshal wait data: %v", err)
	}
	if payload.WaitedMS <= 0 {
		t.Fatalf("expected waited_ms > 0, got %v (step duration_ms=%v)", payload.WaitedMS, res.Steps[0].DurationMS)
	}
}
