package ctl

import (
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
)

func TestRuleEngineJankPostFramesDebounceCooldownAndMaxFires(t *testing.T) {
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorder(false)

	var captures []string
	var shotN atomic.Int32
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			CmdScreenshot: func(args []string, rawArgs string) (any, error) {
				req, err := ParseScreenshotArgs(args, rawArgs)
				if err != nil {
					return nil, err
				}
				n := shotN.Add(1)
				captures = append(captures, req.Out)
				return ScreenshotResult{
					Path:   req.Out,
					Width:  100,
					Height: 80,
					Bytes:  int(100 + n),
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	// 1. One-shot rule capturing a conditional screenshot 2 frames AFTER a jank frame.
	dir := t.TempDir()
	spec := RuleSpec{
		ID:         "jank-shot",
		Name:       "Capture after jank",
		When:       "frame.jank",
		PostFrames: 2,
		MaxFires:   1,
		Actions: []ChainStep{
			{ID: "shot", Cmd: "screenshot out=" + filepath.Join(dir, "jank-{rule}-f{frame}-hit{hit}.png")},
			{If: "step.shot.bytes > 0", Cmd: "ping"},
		},
	}
	raw, _ := json.Marshal(spec)
	var st RuleStatus
	if err := cl.DoJSON("rule add "+string(raw), &st); err != nil {
		t.Fatalf("rule add: %v", err)
	}
	if !st.Enabled || st.Event != "frame" || !srv.HasActiveRules() || !rec.HasObservers() {
		t.Fatalf("unexpected initial rule status: %+v", st)
	}

	// Start rule wait in background before emitting frames.
	waitCh := make(chan RuleFireRecord, 1)
	waitErrCh := make(chan error, 1)
	go func() {
		wcl, derr := Dial(srv.Addr())
		if derr != nil {
			waitErrCh <- derr
			return
		}
		defer wcl.Close()
		var fr RuleFireRecord
		if werr := wcl.DoJSON("rule wait jank-shot 3000", &fr); werr != nil {
			waitErrCh <- werr
			return
		}
		waitCh <- fr
	}()
	time.Sleep(25 * time.Millisecond)

	// Cold-resume jank frame should NOT trigger when IncludeCold == false.
	rec.Record(probe.FrameRecord{Frame: 1, Total: 30 * time.Millisecond, Flags: probe.FrameFlagColdResume})
	// Normal frame should not trigger.
	rec.Record(probe.FrameRecord{Frame: 2, Total: 4 * time.Millisecond})
	// Real jank frame at Frame=3 -> arms post_frames=2 -> fires on Frame=5!
	rec.Record(probe.FrameRecord{Frame: 3, Total: 25 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 4, Total: 4 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 5, Total: 5 * time.Millisecond})
	// Extra jank frame should NOT fire because MaxFires == 1 auto-disabled the rule.
	rec.Record(probe.FrameRecord{Frame: 6, Total: 25 * time.Millisecond})

	select {
	case werr := <-waitErrCh:
		t.Fatalf("rule wait failed: %v", werr)
	case fr := <-waitCh:
		if fr.RuleID != "jank-shot" || fr.Frame != 5 || fr.Hit != 1 || !fr.Chain.OK {
			t.Fatalf("unexpected fire record: %+v", fr)
		}
		wantPath := filepath.Join(dir, "jank-jank-shot-f5-hit1.png")
		if len(captures) != 1 || captures[0] != wantPath {
			t.Fatalf("captures = %v, want [%s]", captures, wantPath)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for jank-shot rule fire")
	}

	// Because MaxFires==1 auto-disabled the only rule, observer and active flag must drop back to 0!
	if srv.HasActiveRules() || rec.HasObservers() {
		t.Fatalf("expected observer and HasActiveRules to clear after auto-disable (active=%v obs=%v)", srv.HasActiveRules(), rec.HasObservers())
	}

	// Verify DebounceFrames=2 + CooldownFrames=2
	debSpec := RuleSpec{
		ID:             "slow-deb",
		When:           "total_ms >= 10",
		DebounceFrames: 2,
		CooldownFrames: 2,
		Actions:        []ChainStep{{Cmd: "ping"}},
	}
	rawDeb, _ := json.Marshal(debSpec)
	if err := cl.DoJSON("rule add "+string(rawDeb), &st); err != nil {
		t.Fatalf("rule add slow-deb: %v", err)
	}
	// Single slow frame then fast -> streak resets
	rec.Record(probe.FrameRecord{Frame: 10, Total: 12 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 11, Total: 3 * time.Millisecond})
	// Two consecutive slow frames (12, 13) -> fires at 13; 14 within CooldownFrames=2 skipped; 15 & 16 -> fires at 16
	rec.Record(probe.FrameRecord{Frame: 12, Total: 12 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 13, Total: 12 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 14, Total: 12 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 15, Total: 12 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 16, Total: 12 * time.Millisecond})

	time.Sleep(50 * time.Millisecond)
	var debStatus RuleStatus
	if err := cl.DoJSON("rule get slow-deb", &debStatus); err != nil {
		t.Fatalf("rule get slow-deb: %v", err)
	}
	if debStatus.Fires != 2 {
		t.Fatalf("debStatus.Fires = %d, want 2", debStatus.Fires)
	}

	var hist []RuleFireRecord
	if err := cl.DoJSON("rule history slow-deb 10", &hist); err != nil {
		t.Fatalf("rule history: %v", err)
	}
	if len(hist) != 2 || hist[0].Frame != 13 || hist[1].Frame != 16 {
		t.Fatalf("unexpected history: %+v", hist)
	}

	// Test manual fire (`rule test`) and `clear`
	var testFire RuleFireRecord
	if err := cl.DoJSON("rule test jank-shot", &testFire); err != nil {
		t.Fatalf("rule test: %v", err)
	}
	if testFire.Event != "manual" || !testFire.Chain.OK {
		t.Fatalf("unexpected manual testFire: %+v", testFire)
	}

	var clr map[string]any
	if err := cl.DoJSON("rule clear", &clr); err != nil {
		t.Fatalf("rule clear: %v", err)
	}
	if srv.HasActiveRules() || rec.HasObservers() {
		t.Fatal("expected zero observers/active rules after clear")
	}
}

func TestRuleEngineInputScopeAndPollTriggers(t *testing.T) {
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorder(false)

	var layoutIssues atomic.Int32
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			CmdAudit: func(args []string, _ string) (any, error) {
				if len(args) > 0 && args[0] == "layout" {
					issues := []string{}
					if layoutIssues.Load() > 0 {
						issues = append(issues, "overflow")
					}
					return map[string]any{"issues": issues}, nil
				}
				return nil, fmt.Errorf("unexpected audit args: %v", args)
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	// Input & Scope rules + Poll rule
	for _, spec := range []RuleSpec{
		{ID: "hit-node", When: "input.has_hit && input.hit_node == 42", MaxFires: 1, Actions: []ChainStep{{Cmd: "ping"}}},
		{ID: "root-fb", When: "scope.reason == root_fallback", MaxFires: 1, Actions: []ChainStep{{Cmd: "ping"}}},
		{ID: "poll-layout", Event: "poll", PollCmd: CmdAudit + " layout", PollMS: 50, When: "issues.len > 0", MaxFires: 1, Actions: []ChainStep{{Cmd: "ping"}}},
	} {
		raw, _ := json.Marshal(spec)
		var st RuleStatus
		if err := cl.DoJSON("rule add "+string(raw), &st); err != nil {
			t.Fatalf("rule add %s: %v", spec.ID, err)
		}
	}

	rec.RecordInput(probe.InputRecord{Flags: probe.InputFlagHasHit, HitNodeID: 42})
	rec.RecordScope(7, 11, probe.ReasonRootFallback)
	layoutIssues.Store(1)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var hist []RuleFireRecord
		if err := cl.DoJSON("rule history", &hist); err == nil && len(hist) >= 3 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	var hist []RuleFireRecord
	_ = cl.DoJSON("rule history", &hist)
	t.Fatalf("expected 3 rule fires (input, scope, poll), got %d: %+v", len(hist), hist)
}

func BenchmarkRuleEngineHotFrame(b *testing.B) {
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorder(false)
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{DisableGlobals: true})
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	e := srv.getOrCreateRuleEngine()
	if _, err := e.add(RuleSpec{
		ID:      "jank",
		When:    "frame.jank || total_ms > 16.6",
		Actions: []ChainStep{{Cmd: "ping"}},
	}); err != nil {
		b.Fatal(err)
	}

	frame := probe.FrameRecord{Frame: 100, Seq: 100, Total: 3 * time.Millisecond, Draws: 20}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		e.onFrame(frame)
	}
}

func TestRuleEnginePollMaxFiresAndInActionClearNoSelfDeadlock(t *testing.T) {
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorder(false)

	var matchPoll atomic.Bool
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			"check": func(_ []string, _ string) (any, error) {
				return map[string]any{"hit": matchPoll.Load()}, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	// 1. Poll rule with MaxFires == 1 must auto-disable AND let pollLoop exit cleanly (no self-deadlock).
	pollSpec := RuleSpec{
		ID:       "poll-oneshot",
		Event:    "poll",
		PollCmd:  "check",
		PollMS:   50,
		When:     "hit == true",
		MaxFires: 1,
		Actions:  []ChainStep{{Cmd: "ping"}},
	}
	rawPoll, _ := json.Marshal(pollSpec)
	var st RuleStatus
	if err := cl.DoJSON("rule add "+string(rawPoll), &st); err != nil {
		t.Fatalf("rule add poll-oneshot: %v", err)
	}
	e := srv.ruleEngine()
	e.mu.Lock()
	pollDone := e.pollDone
	e.mu.Unlock()
	if pollDone == nil {
		t.Fatal("expected pollLoop to start for poll-oneshot")
	}

	matchPoll.Store(true)
	select {
	case <-pollDone:
	case <-time.After(2 * time.Second):
		t.Fatal("pollLoop deadlocked on MaxFires==1 auto-disable")
	}
	if srv.HasActiveRules() {
		t.Fatal("expected HasActiveRules()==false after poll-oneshot auto-disable")
	}

	// 2. Frame rule whose action invokes `rule test <id>` must fail cleanly without deadlocking workerLoop.
	testSelfSpec := RuleSpec{
		ID:       "self-test",
		When:     "frame.jank",
		MaxFires: 1,
		Actions:  []ChainStep{{Cmd: "rule test self-test"}},
	}
	rawSelfTest, _ := json.Marshal(testSelfSpec)
	if err := cl.DoJSON("rule add "+string(rawSelfTest), &st); err != nil {
		t.Fatalf("rule add self-test: %v", err)
	}
	rec.Record(probe.FrameRecord{Frame: 1, Total: 30 * time.Millisecond})

	deadline := time.Now().Add(2 * time.Second)
	var selfRec RuleFireRecord
	for time.Now().Before(deadline) {
		var hist []RuleFireRecord
		if err := cl.DoJSON("rule history self-test 5", &hist); err == nil && len(hist) > 0 {
			selfRec = hist[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if selfRec.RuleID != "self-test" {
		t.Fatal("timed out waiting for self-test action failure record (workerLoop may have deadlocked)")
	}
	if selfRec.Chain.OK || !strings.Contains(selfRec.Chain.Error, "cannot invoke from inside a rule action") {
		t.Fatalf("expected in-action rule test rejection, got chain=%+v", selfRec.Chain)
	}

	// 3. Frame rule whose action invokes `rule clear` must NOT deadlock workerLoop.
	clearSelfSpec := RuleSpec{
		ID:      "self-clear",
		When:    "frame.jank",
		Actions: []ChainStep{{Cmd: "rule clear"}},
	}
	rawClear, _ := json.Marshal(clearSelfSpec)
	if err := cl.DoJSON("rule add "+string(rawClear), &st); err != nil {
		t.Fatalf("rule add self-clear: %v", err)
	}
	e.mu.Lock()
	workerDone := e.workerDone
	e.mu.Unlock()
	if workerDone == nil {
		t.Fatal("expected workerLoop running")
	}
	rec.Record(probe.FrameRecord{Frame: 2, Total: 30 * time.Millisecond})
	select {
	case <-workerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("workerLoop deadlocked when rule action executed `rule clear`")
	}

	// 4. Poll rule whose PollCmd executes `rule clear` must NOT deadlock pollLoop.
	pollClearSpec := RuleSpec{
		ID:      "poll-self-clear",
		Event:   "poll",
		PollCmd: "rule clear",
		PollMS:  50,
		When:    "cleared == true",
		Actions: []ChainStep{{Cmd: "ping"}},
	}
	rawPollClear, _ := json.Marshal(pollClearSpec)
	if err := cl.DoJSON("rule add "+string(rawPollClear), &st); err != nil {
		t.Fatalf("rule add poll-self-clear: %v", err)
	}
	e.mu.Lock()
	pollDone2 := e.pollDone
	e.mu.Unlock()
	select {
	case <-pollDone2:
	case <-time.After(2 * time.Second):
		t.Fatal("pollLoop deadlocked when PollCmd executed `rule clear`")
	}
}

func TestRuleEngineOnRulesChangedNonReentrantAndDrainedOnClose(t *testing.T) {
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorder(false)

	var (
		closedAtomic atomic.Bool
		afterClose   atomic.Bool
		mu           sync.Mutex
		calls        []bool
		srv          *Server
	)
	var err error
	srv, err = ListenWithOptions("127.0.0.1:0", rec, ServerOptions{
		DisableGlobals: true,
		OnRulesChanged: func(active bool, _ probe.Mask) {
			if closedAtomic.Load() {
				afterClose.Store(true)
			}
			// Verify ruleEngine lock is NEVER held across OnRulesChanged by calling ExecCommand("rule list").
			if srv != nil {
				_ = srv.ExecCommand("rule list")
			}
			mu.Lock()
			calls = append(calls, active)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	spec := RuleSpec{
		ID:       "r-cb",
		When:     "frame.jank",
		MaxFires: 1,
		Actions:  []ChainStep{{Cmd: "ping"}},
	}
	raw, _ := json.Marshal(spec)
	if resp := srv.ExecCommand("rule add " + string(raw)); !resp.OK {
		t.Fatalf("rule add failed: %+v", resp)
	}
	rec.Record(probe.FrameRecord{Frame: 1, Total: 25 * time.Millisecond})

	// Close must drain the coalescing notifier completely before returning.
	if err := srv.Close(); err != nil {
		t.Fatalf("srv.Close: %v", err)
	}
	closedAtomic.Store(true)
	time.Sleep(30 * time.Millisecond)

	if afterClose.Load() {
		t.Fatal("OnRulesChanged fired after Server.Close() returned")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) == 0 || calls[len(calls)-1] != false {
		t.Fatalf("expected final OnRulesChanged call to deliver active=false, got %v", calls)
	}
}

func TestRuleEngineCloseVsRuleAddNoObserverLeakAndTestFireUnblocksOnClear(t *testing.T) {
	probe.SetGlobalMask(probe.MaskOff)

	// 1. Race Server.Close() against concurrent ExecCommand("rule add ...") — rec must have 0 observers post-Close.
	spec := RuleSpec{
		ID:      "race-add",
		When:    "frame.jank",
		Actions: []ChainStep{{Cmd: "ping"}},
	}
	rawSpec, _ := json.Marshal(spec)
	addCmd := "rule add " + string(rawSpec)

	for range 40 {
		rec := probe.NewRecorder(false)
		srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{DisableGlobals: true})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_ = srv.ExecCommand(addCmd)
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = srv.Close()
		}()
		close(start)
		wg.Wait()
		if rec.HasObservers() {
			t.Fatal("observer leaked on probe.Recorder after Server.Close() raced with rule add")
		}
	}

	// 2. Concurrent `rule clear` must unblock queued `rule test` rather than hanging until Server.Close().
	rec := probe.NewRecorder(false)
	blockCh := make(chan struct{})
	inSlow := make(chan struct{}, 1)
	srv, err := ListenWithOptions("127.0.0.1:0", rec, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			"slow": func(_ []string, _ string) (any, error) {
				select {
				case inSlow <- struct{}{}:
				default:
				}
				<-blockCh
				return map[string]bool{"ok": true}, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	slowSpec := RuleSpec{ID: "slow-r", When: "frame.jank", Actions: []ChainStep{{Cmd: "slow"}}}
	fastSpec := RuleSpec{ID: "fast-r", When: "frame.jank", Actions: []ChainStep{{Cmd: "ping"}}}
	rawSlow, _ := json.Marshal(slowSpec)
	rawFast, _ := json.Marshal(fastSpec)
	if resp := srv.ExecCommand("rule add " + string(rawSlow)); !resp.OK {
		t.Fatalf("add slow-r: %+v", resp)
	}
	if resp := srv.ExecCommand("rule add " + string(rawFast)); !resp.OK {
		t.Fatalf("add fast-r: %+v", resp)
	}

	// Start slow job on workerLoop.
	slowDone := make(chan Response, 1)
	go func() { slowDone <- srv.ExecCommand("rule test slow-r") }()
	select {
	case <-inSlow:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow action to enter workerLoop")
	}

	// Queue fast-r testFire behind slow-r in jobCh.
	queuedDone := make(chan Response, 1)
	go func() { queuedDone <- srv.ExecCommand("rule test fast-r") }()
	time.Sleep(25 * time.Millisecond)

	// Clear rules concurrently, then release slow-r so workerLoop exits and drains jobCh.
	clearDone := make(chan Response, 1)
	go func() { clearDone <- srv.ExecCommand("rule clear") }()
	time.Sleep(25 * time.Millisecond)
	close(blockCh)

	select {
	case resp := <-queuedDone:
		if resp.OK {
			t.Fatalf("expected queued rule test to fail after rule clear, got %+v", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued rule test hung after concurrent rule clear")
	}
	select {
	case <-clearDone:
	case <-time.After(2 * time.Second):
		t.Fatal("rule clear timed out")
	}
	<-slowDone

	// 3. Removing the last rule stops workerLoop cleanly.
	if resp := srv.ExecCommand("rule add " + string(rawFast)); !resp.OK {
		t.Fatalf("re-add fast-r: %+v", resp)
	}
	e := srv.ruleEngine()
	e.mu.Lock()
	wDone := e.workerDone
	e.mu.Unlock()
	if resp := srv.ExecCommand("rule remove fast-r"); !resp.OK {
		t.Fatalf("rule remove fast-r: %+v", resp)
	}
	select {
	case <-wDone:
	case <-time.After(2 * time.Second):
		t.Fatal("workerLoop leaked after removing last rule")
	}

	// 4. Direct `rule clear` and `rule remove <last>` must unblock immediately when
	// workerLoop is blocked inside `rule wait <id> 60000` (waiters closed BEFORE join).
	for _, op := range []string{"rule clear", "rule remove wait-r"} {
		waitSpec := RuleSpec{
			ID:      "wait-r",
			When:    "frame.jank",
			Actions: []ChainStep{{Cmd: "rule wait wait-r 60000"}},
		}
		rawWait, _ := json.Marshal(waitSpec)
		if resp := srv.ExecCommand("rule add " + string(rawWait)); !resp.OK {
			t.Fatalf("add wait-r (%s): %+v", op, resp)
		}
		rec.Record(probe.FrameRecord{Frame: 100, Total: 30 * time.Millisecond})

		// Wait until workerLoop has registered its waiter on "wait-r".
		regDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(regDeadline) {
			e.histMu.Lock()
			hasWaiter := len(e.waiters["wait-r"]) > 0
			e.histMu.Unlock()
			if hasWaiter {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		opDone := make(chan Response, 1)
		go func() { opDone <- srv.ExecCommand(op) }()
		select {
		case resp := <-opDone:
			if !resp.OK {
				t.Fatalf("%s failed: %+v", op, resp)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s deadlocked waiting on workerLoop blocked in rule wait", op)
		}
	}
}
