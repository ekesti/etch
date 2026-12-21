package ui_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

type captureFailTB struct {
	testing.TB
	failed string
}

func (c *captureFailTB) Helper() {}
func (c *captureFailTB) Fatalf(format string, args ...any) {
	c.failed = fmt.Sprintf(format, args...)
}

func findWarning(warns []ui.DevWarning, kind string) (ui.DevWarning, bool) {
	for _, w := range warns {
		if w.Kind == kind {
			return w, true
		}
	}
	return ui.DevWarning{}, false
}

func TestDevGuardRootObserveHeavyScope(t *testing.T) {
	active := ui.NewState(false)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		ch := ui.Spring(c, target, ui.SpringGentle())
		v := ch.Observe(c)
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			ui.Text(c, fmt.Sprintf("v=%.2f", v), ui.TextStyle{Size: 12})
			for i := range 24 {
				ui.Key(c, i, func() {
					ui.Box(c).W(ui.Px(20)).H(ui.Px(8))
				})
			}
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	// Initial frame has settled spring (0 -> 0): no driven wake yet.
	tv.StepFrame(16 * time.Millisecond)

	// Retarget spring -> animated channel drives root scope rebuild (>20 nodes).
	active.Set(true)
	for range 4 {
		tv.StepFrame(16 * time.Millisecond)
	}

	w, ok := findWarning(tv.DevWarnings(), "l2_anim_heavy_scope")
	if !ok {
		t.Fatalf("expected l2_anim_heavy_scope warning on root Observe with >20 nodes, got %+v", tv.DevWarnings())
	}
	if w.ScopeID != 1 {
		t.Fatalf("expected ScopeID=1, got %d (%+v)", w.ScopeID, w)
	}
	if !strings.Contains(w.Callsite, "dev_guard_test.go:") {
		t.Fatalf("expected callsite in dev_guard_test.go, got %q", w.Callsite)
	}
	if !strings.Contains(w.Suggestion, "Node.Bind()") || !strings.Contains(w.Suggestion, "tiny ui.Scope") {
		t.Fatalf("unexpected suggestion: %q", w.Suggestion)
	}

	// Verify uitest.AssertNoDevWarnings fails on l2_anim_heavy_scope.
	mt := &captureFailTB{TB: t}
	tv.AssertNoDevWarnings(mt)
	if !strings.Contains(mt.failed, "l2_anim_heavy_scope") {
		t.Fatalf("expected AssertNoDevWarnings to fail with l2_anim_heavy_scope, got %q", mt.failed)
	}
}

func TestDevGuardTinyLeafScopeZeroWarnings(t *testing.T) {
	active := ui.NewState(false)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		ch := ui.Spring(c, target, ui.SpringSnappy())
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			// Heavy static sibling tree (>40 nodes) unaffected by the animating leaf.
			for i := range 40 {
				ui.Key(c, i, func() {
					ui.Box(c).W(ui.Px(20)).H(ui.Px(4))
				})
			}
			// Tiny 2-node leaf scope observing the channel.
			ui.Scope(c, func(sc *ui.Ctx) {
				val := ch.Observe(sc)
				ui.Box(sc).W(ui.Px(80)).H(ui.Px(20)).Body(func() {
					ui.Text(sc, fmt.Sprintf("%.2f", val), ui.TextStyle{Size: 12})
				})
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(16 * time.Millisecond)
	active.Set(true)
	for range 20 {
		tv.StepFrame(16 * time.Millisecond)
	}

	tv.AssertNoDevWarnings(t)
}

func TestDevGuardHeavyChildScopeThreeConsecutiveFrames(t *testing.T) {
	active := ui.NewState(false)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		ch := ui.Spring(c, target, ui.SpringGentle())
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			ui.Scope(c, func(sc *ui.Ctx) {
				val := ch.Observe(sc)
				ui.Col(sc).W(ui.Px(300)).Body(func() {
					ui.Text(sc, fmt.Sprintf("%.2f", val), ui.TextStyle{Size: 12})
					for i := range 36 {
						ui.Key(sc, i, func() {
							ui.Box(sc).W(ui.Px(20)).H(ui.Px(4))
						})
					}
				})
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	// Frame 0: initial build (spring settled at 0).
	tv.StepFrame(16 * time.Millisecond)
	tv.AssertNoDevWarnings(t)

	// Retarget spring on frame 1 (root rebuilds due to state change, spring arms at t=0).
	active.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	// First motion tick advances the newly-armed spring from t=0 so Observe sees a new value next frame.
	tv.StepFrame(16 * time.Millisecond)
	// Driven frame 1: streak = 1 (< 3), no warning yet.
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := findWarning(tv.DevWarnings(), "l2_anim_heavy_scope"); ok {
		t.Fatalf("unexpected l2_anim_heavy_scope after 1 driven frame: %+v", tv.DevWarnings())
	}
	// Driven frame 2: streak = 2 (< 3), no warning yet.
	tv.StepFrame(16 * time.Millisecond)
	if _, ok := findWarning(tv.DevWarnings(), "l2_anim_heavy_scope"); ok {
		t.Fatalf("unexpected l2_anim_heavy_scope after 2 driven frames: %+v", tv.DevWarnings())
	}
	// Driven frame 3: streak = 3 (>= 3), warning fires!
	tv.StepFrame(16 * time.Millisecond)
	w, ok := findWarning(tv.DevWarnings(), "l2_anim_heavy_scope")
	if !ok {
		t.Fatalf("expected l2_anim_heavy_scope on 3rd consecutive driven frame of heavy child scope, got %+v", tv.DevWarnings())
	}
	if w.ScopeID < 2 {
		t.Fatalf("expected child scope ID >= 2, got %d (%+v)", w.ScopeID, w)
	}
	if !strings.Contains(w.Callsite, "dev_guard_test.go:") {
		t.Fatalf("expected callsite in dev_guard_test.go, got %q", w.Callsite)
	}
}

func TestDevGuardFrequentRootRebuildWithoutInput(t *testing.T) {
	tick := ui.NewState(0)
	looping := ui.NewState(false)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		n := tick.Get(c)
		if looping.Get(c) {
			c.WakeAfter(16 * time.Millisecond)
		}
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			ui.Text(c, fmt.Sprintf("tick=%d", n), ui.TextStyle{Size: 12})
			for i := range 36 {
				ui.Key(c, i, func() {
					ui.Box(c).W(ui.Px(20)).H(ui.Px(4))
				})
			}
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	// Slow updates (every 50ms -> < 10 rebuilds per 250ms) must NOT trigger frequent_root_rebuild.
	tv.StepFrame(16 * time.Millisecond)
	for i := 1; i <= 8; i++ {
		tick.Set(i)
		tv.StepFrame(50 * time.Millisecond)
	}
	if _, ok := findWarning(tv.DevWarnings(), "frequent_root_rebuild"); ok {
		t.Fatalf("slow root rebuilds (20Hz) must not trigger frequent_root_rebuild: %+v", tv.DevWarnings())
	}

	// High-frequency 60Hz loop (>= 10 root rebuilds within 250ms without input/resize) MUST fire.
	looping.Set(true)
	for i := 1; i <= 12; i++ {
		tick.Set(100 + i)
		tv.StepFrame(16 * time.Millisecond)
	}
	w, ok := findWarning(tv.DevWarnings(), "frequent_root_rebuild")
	if !ok {
		t.Fatalf("expected frequent_root_rebuild after 12 root rebuilds in 192ms, got %+v", tv.DevWarnings())
	}
	if w.ScopeID != 1 {
		t.Fatalf("expected ScopeID=1, got %d", w.ScopeID)
	}
	if !strings.Contains(w.Suggestion, "ui.Scope") || !strings.Contains(w.Suggestion, "ui.Memo") {
		t.Fatalf("expected suggestion to mention ui.Scope and ui.Memo, got %q", w.Suggestion)
	}
}

func TestDevGuardWakeAfterRootLoopTriggersFrequentRebuild(t *testing.T) {
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		c.WakeAfter(16 * time.Millisecond)
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			for i := range 36 {
				ui.Key(c, i, func() {
					ui.Box(c).W(ui.Px(20)).H(ui.Px(4))
				})
			}
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	for range 12 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if _, ok := findWarning(tv.DevWarnings(), "frequent_root_rebuild"); !ok {
		t.Fatalf("expected frequent_root_rebuild from 60Hz c.WakeAfter root loop, got %+v", tv.DevWarnings())
	}
}

func TestDevGuardFrequentRootRebuildIgnoresInputBursts(t *testing.T) {
	clicks := ui.NewState(0)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		n := clicks.Get(c)
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			ui.Box(c).W(ui.Px(120)).H(ui.Px(32)).TestID("click-btn").OnClick(func(*ui.InputEvent) {
				clicks.Set(clicks.Peek() + 1)
			}).Body(func() {
				ui.Text(c, fmt.Sprintf("clicks=%d", n), ui.TextStyle{Size: 12})
			})
			for i := range 36 {
				ui.Key(c, i, func() {
					ui.Box(c).W(ui.Px(20)).H(ui.Px(4))
				})
			}
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(16 * time.Millisecond)
	btn, ok := tv.FindByTestID("click-btn")
	if !ok {
		t.Fatal("click-btn missing")
	}
	// Rapid user clicks within 250ms set hadInputOrResize=true and must NOT trigger frequent_root_rebuild.
	for range 12 {
		tv.Click(btn)
	}
	if _, ok := findWarning(tv.DevWarnings(), "frequent_root_rebuild"); ok {
		t.Fatalf("input-driven root rebuilds must not trigger frequent_root_rebuild: %+v", tv.DevWarnings())
	}
}

func TestDevGuardCtlStatusAndPerfExposeWarnings(t *testing.T) {
	rec := probe.Default()
	prevMask := rec.Mask()
	rec.SetMask(probe.MaskAll)
	defer rec.SetMask(prevMask)

	t.Setenv("ETCH_PROBE_ADDR", "127.0.0.1:0")
	srv, err := ctl.StartEnv(rec)
	if err != nil || srv == nil {
		t.Fatalf("ctl.StartEnv: %v", err)
	}
	defer func() { _ = ctl.CloseActive() }()

	active := ui.NewState(false)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		ch := ui.Spring(c, target, ui.SpringGentle())
		v := ch.Observe(c)
		ui.Col(c).W(ui.Px(320)).H(ui.Px(240)).Body(func() {
			ui.Text(c, fmt.Sprintf("v=%.2f", v), ui.TextStyle{Size: 12})
			for i := range 24 {
				ui.Key(c, i, func() {
					ui.Box(c).W(ui.Px(20)).H(ui.Px(8))
				})
			}
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(16 * time.Millisecond)
	active.Set(true)
	for range 4 {
		tv.StepFrame(16 * time.Millisecond)
	}

	cl, err := ctl.Dial(srv.Addr())
	if err != nil {
		t.Fatalf("ctl.Dial: %v", err)
	}
	defer func() { _ = cl.Close() }()

	var statusRes struct {
		WarningsCount uint64   `json:"warnings_count"`
		WarningCodes  []string `json:"warning_codes"`
		TopWarning    string   `json:"top_warning"`
	}
	if err := cl.DoJSON("status", &statusRes); err != nil {
		t.Fatalf("ctl status: %v", err)
	}
	if statusRes.WarningsCount == 0 || !slices.Contains(statusRes.WarningCodes, "l2_anim_heavy_scope") || !strings.Contains(statusRes.TopWarning, "l2_anim_heavy_scope") {
		t.Fatalf("expected ctl status to expose l2_anim_heavy_scope warning, got %+v", statusRes)
	}

	var perfRes ctl.PerfSummaryResult
	if err := cl.DoJSON(ctl.CmdPerf, &perfRes); err != nil {
		t.Fatalf("ctl perf: %v", err)
	}
	if perfRes.WarningsCount == 0 || !slices.Contains(perfRes.WarningCodes, "l2_anim_heavy_scope") || !strings.Contains(perfRes.TopWarning, "l2_anim_heavy_scope") {
		t.Fatalf("expected ctl perf to expose l2_anim_heavy_scope warning, got %+v", perfRes)
	}

	var warnRes ctl.DevWarningsResult
	if err := cl.DoJSON(ctl.CmdWarnings, &warnRes); err != nil {
		t.Fatalf("ctl warnings: %v", err)
	}
	if warnRes.Total == 0 || len(warnRes.Warnings) == 0 {
		t.Fatalf("expected ctl warnings non-empty, got %+v", warnRes)
	}

	if err := cl.DoJSON(ctl.CmdWarnings+" clear", &warnRes); err != nil {
		t.Fatalf("ctl warnings clear: %v", err)
	}
	statusRes = struct {
		WarningsCount uint64   `json:"warnings_count"`
		WarningCodes  []string `json:"warning_codes"`
		TopWarning    string   `json:"top_warning"`
	}{}
	if err := cl.DoJSON("status", &statusRes); err != nil {
		t.Fatalf("ctl status after clear: %v", err)
	}
	if statusRes.WarningsCount != 0 || len(statusRes.WarningCodes) != 0 {
		t.Fatalf("expected 0 warnings in ctl status after clear, got %+v", statusRes)
	}
}
