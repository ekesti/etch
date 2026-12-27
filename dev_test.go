package etch

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	hostdevparam "ekesti.dev/etch/internal/devhost/devparam"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func resetDevStateForTest(t *testing.T) {
	t.Helper()
	hostdevparam.ResetForTest()
	t.Cleanup(hostdevparam.ResetForTest)
}

func writeDevStateSnapshotFile(t *testing.T, dir string, snap devReloadSnapshot) string {
	t.Helper()
	path := filepath.Join(dir, "reload_state.json")
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write state file: %v", err)
	}
	return path
}

func TestDevModeInactiveZeroOverhead(t *testing.T) {
	t.Setenv("ETCH_DEV", "")
	t.Setenv("ETCH_DEV_CTL", "")
	t.Setenv("ETCH_PROBE_ADDR", "")
	t.Setenv("ETCH_DEV_STATE", "")
	t.Setenv("ETCH_DEV_HOST", "")
	resetDevStateForTest(t)

	if hostdevparam.IsDev() {
		t.Fatal("expected IsDev() == false when dev env vars are unset")
	}
	before := runtime.NumGoroutine()
	startDevControl()
	after := runtime.NumGoroutine()
	if ctl.Active() != nil {
		t.Fatal("expected ctl.Active() == nil when ETCH_DEV_CTL is unset")
	}
	if after > before {
		t.Fatalf("startDevControl leaked goroutines when inactive: before=%d after=%d", before, after)
	}
}

func TestDevIsDevDetectsHostEnv(t *testing.T) {
	t.Setenv("ETCH_DEV", "")
	t.Setenv("ETCH_DEV_CTL", "")
	t.Setenv("ETCH_DEV_STATE", "")
	t.Setenv("ETCH_DEV_HOST", "")
	if hostdevparam.IsDev() {
		t.Fatal("expected IsDev() == false")
	}
	t.Setenv("ETCH_DEV_HOST", "127.0.0.1:43210")
	if !hostdevparam.IsDev() {
		t.Fatal("expected IsDev() == true when ETCH_DEV_HOST is set")
	}
}

func TestDevOnReloadHandoverAndOneShotStateFile(t *testing.T) {
	resetDevStateForTest(t)
	tmp := t.TempDir()
	stateFile := writeDevStateSnapshotFile(t, tmp, devReloadSnapshot{
		Windows: map[string]WindowState{
			"main": {X: 120, Y: 140, Width: 960, Height: 640},
		},
		State: map[string]jsontext.Value{
			"app.route": jsontext.Value(`"/orders"`),
		},
	})

	t.Setenv("ETCH_DEV", "1")
	t.Setenv("ETCH_DEV_HOST", "")
	t.Setenv("ETCH_DEV_STATE", stateFile)
	if !hostdevparam.IsDev() {
		t.Fatal("expected IsDev() == true")
	}

	var restored string
	unreg := hostdevparam.OnReload("app.route",
		func() ([]byte, error) { return json.Marshal("/settings") },
		func(b []byte) error { return json.Unmarshal(b, &restored) },
	)
	defer unreg()

	if restored != "/orders" {
		t.Fatalf("restored route = %q, want %q", restored, "/orders")
	}
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("expected one-shot state file to be removed, stat err = %v", err)
	}

	popts := &driver.WindowOptions{Width: 600, Height: 400, Center: true}
	restoreDevWindowState("main", popts)
	if popts.Width != 960 || popts.Height != 640 || popts.Center {
		t.Fatalf("expected restored window geometry 960x640 (Center=false), got %+v", popts)
	}

	captured := captureDevReloadSnapshot()
	if string(captured.State["app.route"]) != `"/settings"` {
		t.Fatalf("captured OnReload state mismatch: %+v", captured.State)
	}
}

func TestDevOnReloadClaimAndExpireTTL(t *testing.T) {
	resetDevStateForTest(t)
	now := time.Unix(1700000000, 0)
	t.Cleanup(hostdevparam.SetNowFnForTest(func() time.Time { return now }))

	tmp := t.TempDir()
	stateFile := writeDevStateSnapshotFile(t, tmp, devReloadSnapshot{
		State: map[string]jsontext.Value{
			"k.a":    jsontext.Value(`"alpha"`),
			"k.b":    jsontext.Value(`"beta"`),
			"k.fail": jsontext.Value(`"corrupt"`),
			"k.c":    jsontext.Value(`"gamma"`),
		},
	})

	t.Setenv("ETCH_DEV", "1")
	t.Setenv("ETCH_DEV_HOST", "")
	t.Setenv("ETCH_DEV_STATE", stateFile)

	var a, b, c string
	a = "initA"
	b = "initB"
	c = "initC"

	// Immediate claim for k.a.
	unregA := hostdevparam.OnReload("k.a", nil, func(raw []byte) error { return json.Unmarshal(raw, &a) })
	if a != "alpha" {
		t.Fatalf("k.a restored = %q, want alpha", a)
	}
	unregA()

	// Remounting k.a within TTL must not re-apply stale pre-reload state (at-most-once guard).
	a = "userChangedA"
	unregA2 := hostdevparam.OnReload("k.a", nil, func(raw []byte) error { return json.Unmarshal(raw, &a) })
	defer unregA2()
	if a != "userChangedA" {
		t.Fatalf("k.a remount overwrote user state with stale payload: got %q", a)
	}

	// Fault-isolated hook error must not block subsequent hooks.
	unregFail := hostdevparam.OnReload("k.fail", nil, func([]byte) error { return errors.New("schema mismatch") })
	defer unregFail()

	// Advance clock by 1s (< 3s TTL) and lazily mount k.b -> must still restore.
	now = now.Add(1 * time.Second)
	unregB := hostdevparam.OnReload("k.b", nil, func(raw []byte) error { return json.Unmarshal(raw, &b) })
	defer unregB()
	if b != "beta" {
		t.Fatalf("k.b lazy restore within TTL = %q, want beta", b)
	}

	// Advance clock past TTL (+3s more -> total 4s > 3s) -> k.c must expire cleanly.
	now = now.Add(3 * time.Second)
	unregC := hostdevparam.OnReload("k.c", nil, func(raw []byte) error { return json.Unmarshal(raw, &c) })
	defer unregC()
	if c != "initC" {
		t.Fatalf("k.c after TTL expiry = %q, want untouched initC", c)
	}
}

func TestHandleDevWindowsCommandValidation(t *testing.T) {
	if _, err := handleDevWindowsCommand([]string{"bogus"}); err == nil {
		t.Fatal("expected error for unknown windows subcommand")
	}
	for _, args := range [][]string{
		{"resize"},
		{"resize", "800"},
		{"resize", "800", "600", "1", "extra"},
		{"resize", "0", "600"},
		{"resize", "800", "-10"},
		{"resize", "abc", "600"},
		{"resize", "800", "600", "0"},
		{"resize", "800", "600", "bad"},
	} {
		if _, err := handleDevWindowsCommand(args); err == nil {
			t.Fatalf("expected validation error for args %v", args)
		}
	}
	if _, err := handleDevWindowsCommand([]string{"resize", "960", "850"}); err == nil {
		t.Fatal("expected error when no open window matches resize")
	}
}

func TestHandleDevI18nCommand(t *testing.T) {
	if _, err := handleDevI18nCommand([]string{"bogus"}); err == nil {
		t.Fatal("expected error for unknown i18n subcommand")
	}
	if _, err := handleDevI18nCommand([]string{"locale"}); err == nil {
		t.Fatal("expected usage error for i18n locale without arg")
	}
	res, err := handleDevI18nCommand(nil)
	if err != nil {
		t.Fatalf("handleDevI18nCommand(): %v", err)
	}
	info, ok := res.(devI18nInfo)
	if !ok {
		t.Fatalf("unexpected type %T", res)
	}
	_ = info
}

// TestDevReloadSnapshotAndFlyoutResize verifies SHELL-17:
// maximized/fullscreen windows are preserved in captureDevReloadSnapshot,
// minimized windows without prior saved normal bounds never capture iconic
// bounds, and dev windows resize updates flyoutSize.
func TestDevReloadSnapshotAndFlyoutResize(t *testing.T) {
	wMax, fwMax := testWindow(t, WindowOptions{Width: 700, Height: 500, Hidden: true})
	onMain(func() { fwMax.Maximize() })

	wMin, fwMin := testWindow(t, WindowOptions{Width: 600, Height: 400, Hidden: true})
	onMain(func() {
		fwMin.SetBounds(driver.Rect{X: -32000, Y: -32000, Width: 160, Height: 28})
		fwMin.Minimize()
	})

	snap := onMainValue(captureDevReloadSnapshot)
	gotMax, ok := snap.Windows[devWindowKey(wMax)]
	if !ok || !gotMax.Maximized || gotMax.Width <= 0 || gotMax.Height <= 0 {
		t.Fatalf("maximized window missing or invalid in reload snapshot: ok=%v st=%+v", ok, gotMax)
	}
	if _, leakedMin := snap.Windows[devWindowKey(wMin)]; leakedMin {
		t.Fatalf("minimized window without saved bounds unexpectedly captured iconic rect: %+v", snap.Windows[devWindowKey(wMin)])
	}

	fl, err := NewFlyout(FlyoutOptions{Parent: wMax, Width: 180, Height: 120, Hidden: true})
	if err != nil {
		t.Fatalf("NewFlyout: %v", err)
	}
	t.Cleanup(func() { fl.Destroy() })
	if _, err := handleDevWindowsCommand([]string{"resize", "260", "190", strconv.Itoa(fl.ID())}); err != nil {
		t.Fatalf("handleDevWindowsCommand(resize flyout): %v", err)
	}
	if got := onMainValue(func() driver.Size { return fl.flyoutSize }); got != (driver.Size{Width: 260, Height: 190}) {
		t.Fatalf("flyoutSize after dev resize = %+v, want {260 190}", got)
	}
}

func TestDevMultiWindowCtlTargetingAndSelectFocus(t *testing.T) {
	t.Cleanup(func() { ctl.SelectTarget(0) })

	// Create visible focused Window #1 and hidden Window #2 (registered AFTER #1).
	w1, fw1 := testWindow(t, WindowOptions{Title: "Workspace", Width: 1280, Height: 820})
	onMain(func() {
		w1.show()
		fw1.Focus()
	})
	w2, _ := testWindow(t, WindowOptions{Title: "Welcome", Width: 740, Height: 480, Hidden: true})

	unregResolver := ctl.RegisterTargetResolver(resolveDevWindowTarget)
	defer unregResolver()
	unregTree1 := ctl.RegisterTargetCommand(w1.ID, "test-tree", func(_ []string) (any, error) {
		return map[string]any{"window": w1.ID(), "title": "Workspace"}, nil
	})
	defer unregTree1()
	unregHook1 := ctl.RegisterTargetHooks(w1.ID, ctl.Hooks{
		Info: func() ctl.RuntimeInfo { return ctl.RuntimeInfo{Backend: "metal", Surfaces: 1} },
	})
	defer unregHook1()
	unregTree2 := ctl.RegisterTargetCommand(w2.ID, "test-tree", func(_ []string) (any, error) {
		return map[string]any{"window": w2.ID(), "title": "Welcome"}, nil
	})
	defer unregTree2()
	unregHook2 := ctl.RegisterTargetHooks(w2.ID, ctl.Hooks{
		Info: func() ctl.RuntimeInfo { return ctl.RuntimeInfo{Backend: "software", Surfaces: 1} },
	})
	defer unregHook2()

	srv, err := ctl.Listen("127.0.0.1:0", nil, ctl.Hooks{})
	if err != nil {
		t.Fatalf("ctl.Listen: %v", err)
	}
	defer srv.Close()

	// 1. status reports surfaces == 2 and active window #1's backend.
	statusResp := srv.ExecCommand("status")
	if !statusResp.OK {
		t.Fatalf("status failed: %s", statusResp.Error)
	}
	var st struct {
		Runtime struct {
			Backend  string `json:"backend"`
			Surfaces int    `json:"surfaces"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(statusResp.Data, &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.Runtime.Surfaces != 2 || st.Runtime.Backend != "metal" {
		t.Fatalf("status runtime = %+v, want {Backend:metal Surfaces:2}", st.Runtime)
	}

	// 2. Default targeting resolves focused visible Window #1, NOT hidden Window #2!
	checkTree := func(wantID int, wantTitle string) {
		t.Helper()
		resp := srv.ExecCommand("test-tree")
		if !resp.OK {
			t.Fatalf("test-tree failed: %s", resp.Error)
		}
		var out struct {
			Window int    `json:"window"`
			Title  string `json:"title"`
		}
		if err := json.Unmarshal(resp.Data, &out); err != nil {
			t.Fatalf("unmarshal test-tree: %v", err)
		}
		if out.Window != wantID || out.Title != wantTitle {
			t.Fatalf("test-tree routed to %+v, want window=%d title=%q", out, wantID, wantTitle)
		}
	}
	checkTree(w1.ID(), "Workspace")

	// 3. windows list reports hidden flag on w2 and focused on w1.
	listRaw, err := handleDevWindowsCommand(nil)
	if err != nil {
		t.Fatalf("windows list: %v", err)
	}
	wins := listRaw.([]devWindowInfo)
	found1, found2 := false, false
	for _, w := range wins {
		if w.ID == w1.ID() {
			found1 = true
			if !w.Focused || w.Hidden {
				t.Fatalf("w1 info = %+v, want focused=true hidden=false", w)
			}
		}
		if w.ID == w2.ID() {
			found2 = true
			if !w.Hidden || w.Focused {
				t.Fatalf("w2 info = %+v, want hidden=true focused=false", w)
			}
		}
	}
	if !found1 || !found2 {
		t.Fatalf("expected both windows in list: %+v", wins)
	}

	// 4. windows select <w2> routes commands explicitly to hidden Window #2.
	selRaw, err := handleDevWindowsCommand([]string{"select", strconv.Itoa(w2.ID())})
	if err != nil {
		t.Fatalf("windows select w2: %v", err)
	}
	selWins := selRaw.([]devWindowInfo)
	if len(selWins) != 1 || selWins[0].ID != w2.ID() || !selWins[0].Selected {
		t.Fatalf("windows select w2 = %+v, want selected w2", selWins)
	}
	checkTree(w2.ID(), "Welcome")

	// 5. windows select auto restores focused visible Window #1 targeting.
	if _, err := handleDevWindowsCommand([]string{"select", "auto"}); err != nil {
		t.Fatalf("windows select auto: %v", err)
	}
	checkTree(w1.ID(), "Workspace")

	// 6. windows focus <w2> shows, focuses, and selects Window #2.
	focRaw, err := handleDevWindowsCommand([]string{"focus", strconv.Itoa(w2.ID())})
	if err != nil {
		t.Fatalf("windows focus w2: %v", err)
	}
	focWins := focRaw.([]devWindowInfo)
	if len(focWins) != 1 || focWins[0].ID != w2.ID() || focWins[0].Hidden || !focWins[0].Selected {
		t.Fatalf("windows focus w2 = %+v, want visible selected w2", focWins)
	}
	checkTree(w2.ID(), "Welcome")

	// Validation errors.
	for _, bad := range [][]string{{"select"}, {"select", "abc"}, {"select", "999999"}, {"focus"}, {"focus", "0"}, {"focus", "999999"}} {
		if _, err := handleDevWindowsCommand(bad); err == nil {
			t.Fatalf("expected validation error for windows %v", bad)
		}
	}
}
