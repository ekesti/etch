package host

import (
	"context"
	"testing"
	"time"

	"ekesti.dev/etch/internal/devhost/devtools"
	"ekesti.dev/etch/internal/os/mock"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
)

func TestStandaloneDevToolsAttachesToNonLiveCtlWithZeroErrors(t *testing.T) {
	rec := probe.Default()
	prevMask := rec.Mask()
	rec.SetMask(probe.MaskAll)
	defer rec.SetMask(prevMask)

	t.Setenv("ETCH_PROBE_ADDR", "127.0.0.1:0")
	srv, err := ctl.StartEnv(rec)
	if err != nil || srv == nil {
		t.Fatalf("ctl.StartEnv: srv=%v err=%v", srv, err)
	}
	defer func() { _ = ctl.CloseActive() }()

	// Stand up a real non-live ui.Root + rt.Surface attached to ctl.Active().
	swR, err := rt.NewOffscreenRenderer("software", 320, 200, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer swR.Destroy()

	surf := rt.NewSurface(swR, 320, 200, 1)
	root := uibridge.NewView(surf, func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(320), ui.Px(200)).TestID("app-root").Body(func() {
			ui.Text(c, "Hello Non-Live DevTools", ui.TextStyle{Size: 16}).TestID("hello-label")
		})
	}, ui.RootOpts{}).(*ui.Root)
	defer root.Detach()

	uibridge.RebuildFrame(root)
	if _, err := surf.StepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame: %v", err)
	}

	b := mock.New()
	dt, err := NewStandaloneDevTools(StandaloneDevToolsConfig{
		Backend:         b,
		Addr:            srv.Addr(),
		RefreshInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewStandaloneDevTools: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- dt.Run(ctx)
	}()

	// Wait for the standalone DevTools window to sync capabilities, tree, L1, and X-Ray.
	deadline := time.Now().Add(3 * time.Second)
	st := dt.Store()
	for time.Now().Before(deadline) {
		caps := st.CapabilitiesSnapshot()
		nodes := st.NodesSnapshot()
		if caps.Screenshot && caps.FrameCapture && caps.ExplainPixel && len(nodes) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	caps := st.CapabilitiesSnapshot()
	if caps.LiveHost || caps.StateVault {
		t.Fatalf("expected non-live capabilities (LiveHost=false, StateVault=false), got %+v", caps)
	}
	if !caps.Screenshot || !caps.FrameCapture || !caps.ExplainPixel {
		t.Fatalf("expected non-live Screenshot/FrameCapture/ExplainPixel true, got %+v", caps)
	}
	if len(st.NodesSnapshot()) == 0 {
		t.Fatal("expected standalone DevTools to load non-live L2 node tree")
	}

	// Refreshing all tabs (including TabVault and TabControls) must produce ZERO errors
	// even though non-live has no `vault` command!
	if err := st.RefreshForTabSync(devtools.TabVault); err != nil {
		t.Fatalf("RefreshForTabSync(TabVault) in non-live mode failed: %v", err)
	}
	if err := st.RefreshForTabSync(devtools.TabControls); err != nil {
		t.Fatalf("RefreshForTabSync(TabControls) in non-live mode failed: %v", err)
	}
	if err := st.RefreshForTabSync(devtools.TabL1); err != nil {
		t.Fatalf("RefreshForTabSync(TabL1) in non-live mode failed: %v", err)
	}
	if err := st.RefreshForTabSync(devtools.TabPerf); err != nil {
		t.Fatalf("RefreshForTabSync(TabPerf) in non-live mode failed: %v", err)
	}
	if lastErr := st.LastErrorSnapshot(); lastErr != "" {
		t.Fatalf("unexpected DevTools error banner in non-live mode: %q", lastErr)
	}

	// Simulate a non-live Build-Before-Swap reload notification and verify clean exit.
	dt.NotifyReload()
	time.Sleep(80 * time.Millisecond)
	cancel()

	select {
	case runErr := <-runErrCh:
		if runErr != nil {
			t.Fatalf("StandaloneDevTools.Run returned error: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StandaloneDevTools.Run did not exit after ctx cancel")
	}
}
