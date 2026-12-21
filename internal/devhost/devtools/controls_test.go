package devtools

import (
	"slices"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
)

func TestControlsAndVaultTabsRenderCleanly(t *testing.T) {
	cli := &mockDevClient{
		caps: ctl.Capabilities{LiveHost: true, StateVault: true},
		resp: map[string]any{
			"env":                   EnvState{Dark: true, Scale: 2},
			ctl.CmdAudit + " layout": ctl.AuditLayoutResult{NodeCount: 5},
			ctl.CmdAudit + " idle":   ctl.AuditIdleResult{Idle: true, ActiveChannels: 1},
			ctl.CmdAudit + " parity": ctl.AuditParityResult{OK: true, Backend: "metal", MaxDelta: 0},
			ctl.CmdWarnings:          ctl.DevWarningsResult{Total: 1, Warnings: []ctl.DevDiagnostic{{Code: "perf", Message: "sample warning"}}},
			ctl.CmdInput + " --limit=32": ctl.ExplainInputResult{
				Events: []ctl.InputEventRecord{{Seq: 4, Kind: "key_down", Outcome: "handled", Key: "Tab"}},
			},
			ctl.CmdVault + " list": map[string]any{"keys": []string{"counter", "route"}, "total_bytes": 64},
		},
	}

	st := NewStore(cli)
	sr, err := rt.NewOffscreenRenderer("software", 960, 640, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	view := uibridge.NewHeadlessView(sr, 960, 640, 1, func(c *ui.Ctx) {
		RenderView(c, st)
	}, ui.RootOpts{}).(*ui.Root)
	defer view.Detach()

	st.ActiveTab.Set(TabControls)
	if err := st.RefreshForTabSync(TabControls); err != nil {
		t.Fatalf("RefreshForTabSync(TabControls): %v", err)
	}
	renderTestViewPass(t, view, "tab-controls")

	st.ActiveTab.Set(TabVault)
	if err := st.RefreshForTabSync(TabVault); err != nil {
		t.Fatalf("RefreshForTabSync(TabVault): %v", err)
	}
	renderTestViewPass(t, view, "tab-vault")

	st.SetEnvToggle("rtl", true)
	st.SetScaleOverride(1.5)
	st.ClearVault()
	for _, want := range []string{"env rtl on", "env scale 1.50", "vault clear"} {
		if !slices.Contains(cli.cmds, want) {
			t.Fatalf("missing command %q in %v", want, cli.cmds)
		}
	}
}

func TestControlsTabCtlActivityAnimatedHistoryAndFlash(t *testing.T) {
	cli := &mockDevClient{
		caps: ctl.Capabilities{LiveHost: true},
		resp: map[string]any{},
	}
	st := NewStore(cli)

	var flashed []CtlActivityEvent
	st.OnFlashCtlHint = func(ev CtlActivityEvent) {
		flashed = append(flashed, ev)
	}

	sr, err := rt.NewOffscreenRenderer("software", 640, 640, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	view := uibridge.NewHeadlessView(sr, 640, 640, 1, func(c *ui.Ctx) {
		RenderView(c, st)
	}, ui.RootOpts{}).(*ui.Root)
	defer view.Detach()

	st.ActiveTab.Set(TabControls)
	renderTestViewPass(t, view, "ctl-empty")

	// Record live ctl commands and verify animated rows render cleanly and settle.
	ev1 := st.RecordCtlActivity(CtlActivityEvent{
		Timestamp: time.Now(),
		Command:   ctl.CmdScreenshot,
		RawLine:   "screenshot --out /tmp/a.png",
		Summary:   "1280×800 (d3d12)",
		Category:  CtlCatCapture,
		OK:        true,
		Duration:  3 * time.Millisecond,
		HintKind:  CtlHintViewport,
	})
	ev2 := st.RecordCtlActivity(CtlActivityEvent{
		Timestamp:  time.Now(),
		Command:    ctl.CmdInput,
		Subcommand: "click",
		RawLine:    "input click 140 220",
		Summary:    "(140, 220) · #12",
		Category:   CtlCatInput,
		OK:         true,
		Duration:   650 * time.Microsecond,
		HintKind:   CtlHintPoint,
		HasPoint:   true,
		X:          140,
		Y:          220,
		HasRect:    true,
		Rect:       geom.RectF{X: 120, Y: 204, W: 80, H: 32},
		NodeID:     12,
	})
	st.Bump()
	renderTestViewPass(t, view, "ctl-populated")

	hist, _ := st.CtlActivitySnapshot()
	if len(hist) != 2 || hist[0].Seq != ev2.Seq || hist[1].Seq != ev1.Seq {
		t.Fatalf("unexpected ctl history: %+v", hist)
	}

	st.FlashCtlHint(ev2)
	if len(flashed) != 1 || flashed[0].Seq != ev2.Seq {
		t.Fatalf("expected OnFlashCtlHint invoked for ev2, got %+v", flashed)
	}

	st.ClearCtlHistory()
	if got := st.CtlActivityCount(); got != 0 {
		t.Fatalf("expected 0 history items after clear, got %d", got)
	}
	renderTestViewPass(t, view, "ctl-cleared")
}

func TestDevToolsWarningsBadgeAndSectionDisplay(t *testing.T) {
	cli := &mockDevClient{
		caps: ctl.Capabilities{LiveHost: true},
		resp: map[string]any{
			ctl.CmdWarnings: ctl.DevWarningsResult{
				Total: 2,
				Warnings: []ctl.DevDiagnostic{
					{
						Code:     "l2_anim_heavy_scope",
						Severity: "warning",
						Message:  "observed channel rebuilt root scope#1 (42 nodes, 120µs) during animation",
						Hint:     "Use ui.Spring/Transition + Node.Bind() or Node.Animate for visuals; if Go-side layout/text/Draw is required, wrap only the dynamic leaf in a tiny ui.Scope.",
						ScopeID:  1,
						Callsite: "app/main.go:54",
						Count:    1,
					},
					{
						Code:     "frequent_root_rebuild",
						Severity: "warning",
						Message:  "root scope rebuilt 10 times in 150ms (42 nodes) without input or resize",
						Hint:     "Isolate rapidly changing state inside a small ui.Scope, skip unchanged subtrees with ui.Memo, and drive visual animations with L1 channels.",
						ScopeID:  1,
						Callsite: "app/main.go:22",
						Count:    1,
					},
				},
			},
			ctl.CmdAudit + " layout": ctl.AuditLayoutResult{NodeCount: 42},
			ctl.CmdAudit + " idle":   ctl.AuditIdleResult{Idle: true},
			ctl.CmdAudit + " parity": ctl.AuditParityResult{OK: true, Backend: "metal"},
		},
	}

	st := NewStore(cli)
	if err := st.RefreshForTabSync(TabPerf); err != nil {
		t.Fatalf("RefreshForTabSync(TabPerf): %v", err)
	}
	warns, _, _ := st.StatusCounts()
	if warns != 2 {
		t.Fatalf("StatusCounts warnings = %d, want 2", warns)
	}

	sr, err := rt.NewOffscreenRenderer("software", 960, 640, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	view := uibridge.NewHeadlessView(sr, 960, 640, 1, func(c *ui.Ctx) {
		RenderView(c, st)
	}, ui.RootOpts{}).(*ui.Root)
	defer view.Detach()

	st.ActiveTab.Set(TabPerf)
	renderTestViewPass(t, view, "perf-with-warnings")

	snap := view.Dev().TreeSnapshot()
	var sawHeaderBadge, sawPerfBadge bool
	for _, n := range snap {
		if n.TestID == "devtools-header-warn-badge" {
			sawHeaderBadge = true
		}
		if n.TestID == "devtools-perf-warn-badge" {
			sawPerfBadge = true
		}
	}
	if !sawHeaderBadge || !sawPerfBadge {
		t.Fatalf("expected header (%v) and perf (%v) warn badges in DevTools UI", sawHeaderBadge, sawPerfBadge)
	}

	st.JumpToWarnings("Pill")
	if st.ActiveTab.Peek() != TabControls {
		t.Fatalf("JumpToWarnings tab = %s, want %s", st.ActiveTab.Peek(), TabControls)
	}
	if jf := st.JumpFocus.Peek(); jf.TargetKey != "controls-warnings" {
		t.Fatalf("JumpToWarnings TargetKey = %q, want controls-warnings", jf.TargetKey)
	}
	renderTestViewPass(t, view, "controls-warnings")

	snap = view.Dev().TreeSnapshot()
	var sawCode, sawCallsite, sawHint bool
	for _, n := range snap {
		if strings.Contains(n.Text, "l2_anim_heavy_scope") {
			sawCode = true
		}
		if strings.Contains(n.Text, "app/main.go:54") {
			sawCallsite = true
		}
		if strings.Contains(n.Text, "Node.Bind()") {
			sawHint = true
		}
	}
	if !sawCode || !sawCallsite || !sawHint {
		t.Fatalf("renderDevWarningsSection missing details: code=%v callsite=%v hint=%v", sawCode, sawCallsite, sawHint)
	}
}

func TestControlsRefreshSkipsParityAuditAndOverrideActiveTracksRealOverrides(t *testing.T) {
	cli := &mockDevClient{
		caps: ctl.Capabilities{LiveHost: true},
		resp: map[string]any{
			"env":                   EnvState{Dark: true, Scale: 2},
			ctl.CmdAudit + " layout": ctl.AuditLayoutResult{NodeCount: 4},
			ctl.CmdAudit + " idle":   ctl.AuditIdleResult{Idle: true},
			ctl.CmdAudit + " parity": ctl.AuditParityResult{OK: true, Backend: "metal", MaxDelta: 0},
		},
	}
	st := NewStore(cli)

	// Refreshing TabControls must NOT automatically invoke heavyweight `ctl audit parity`.
	if err := st.RefreshForTabSync(TabControls); err != nil {
		t.Fatalf("RefreshForTabSync(TabControls): %v", err)
	}
	if slices.Contains(cli.cmds, ctl.CmdAudit+" parity") {
		t.Fatalf("TabControls refresh must not auto-run ctl audit parity; cmds=%v", cli.cmds)
	}

	// StatusCounts must report overrideActive=false when only live surface Env (Dark/Scale=2) is reported.
	if _, _, ov := st.StatusCounts(); ov {
		t.Fatal("expected overrideActive=false with zero user overrides (even when live Scale=2 and Dark=true)")
	}

	// Explicit on-demand RunParityAudit invokes `ctl audit parity` and populates AuditParity.
	if err := st.RunParityAudit(); err != nil {
		t.Fatalf("RunParityAudit: %v", err)
	}
	if !slices.Contains(cli.cmds, ctl.CmdAudit+" parity") || !st.AuditParity.OK || st.AuditParity.Backend != "metal" {
		t.Fatalf("RunParityAudit did not run/store parity: cmds=%v parity=%+v", cli.cmds, st.AuditParity)
	}

	// Applying an env override sets overrideActive=true; resetting clears it back to false.
	st.SetEnvToggle("rtl", true)
	if _, _, ov := st.StatusCounts(); !ov {
		t.Fatal("expected overrideActive=true after SetEnvToggle")
	}
	_ = st.SetEnv("reset")
	if _, _, ov := st.StatusCounts(); ov {
		t.Fatal("expected overrideActive=false after SetEnv(reset)")
	}
}
