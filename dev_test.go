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
	"ekesti.dev/etch/internal/os/content"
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
	t.Cleanup(func() {
		ctl.SelectTarget(0)
		onMain(clearVirtualFocus)
	})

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

	// 6. windows focus <w2> shows quietly, virtually focuses, and selects Window #2.
	focRaw, err := handleDevWindowsCommand([]string{"focus", strconv.Itoa(w2.ID())})
	if err != nil {
		t.Fatalf("windows focus w2: %v", err)
	}
	focWins := focRaw.([]devWindowInfo)
	if len(focWins) != 1 || focWins[0].ID != w2.ID() || focWins[0].Hidden || !focWins[0].Selected || !focWins[0].Focused || !focWins[0].VirtualFocused {
		t.Fatalf("windows focus w2 = %+v, want visible focused virtual selected w2", focWins)
	}
	checkTree(w2.ID(), "Welcome")

	// Validation errors.
	for _, bad := range [][]string{{"select"}, {"select", "abc"}, {"select", "999999"}, {"focus"}, {"focus", "0"}, {"focus", "999999"}, {"focus", "--os"}, {"focus", "1", "--os", "extra"}} {
		if _, err := handleDevWindowsCommand(bad); err == nil {
			t.Fatalf("expected validation error for windows %v", bad)
		}
	}
}

type virtualFocusTestContent struct {
	conn         *content.Conn
	envFocused   []bool
	envActive    []bool
	surfaceEvts  []driver.SurfaceEventKind
	lastFocused  bool
	lastActive   bool
	lastOccluded bool
}

func (c *virtualFocusTestContent) AttachContent(conn *content.Conn) {
	c.conn = conn
	c.lastFocused = conn.Env.Focused
	c.lastActive = conn.Env.Active
	c.lastOccluded = conn.Env.Occluded
	conn.EnvChanged = func(env content.Env, mask content.EnvMask) {
		if mask&content.EnvFocused != 0 {
			c.lastFocused = env.Focused
			c.envFocused = append(c.envFocused, env.Focused)
		}
		if mask&content.EnvActive != 0 {
			c.lastActive = env.Active
			c.envActive = append(c.envActive, env.Active)
		}
		if mask&content.EnvOccluded != 0 {
			c.lastOccluded = env.Occluded
		}
	}
	conn.Event = func(ev driver.SurfaceEvent) driver.EventOutcome {
		c.surfaceEvts = append(c.surfaceEvts, ev.Kind)
		return driver.OutcomeHandled
	}
}

func TestDevVirtualFocusLifecycleAndBackgroundMode(t *testing.T) {
	t.Cleanup(func() {
		ctl.SelectTarget(0)
		onMain(clearVirtualFocus)
		App.background.Store(false)
		onMain(func() { fb.SetActive(false) })
	})
	t.Setenv("ETCH_BACKGROUND", "")
	App.background.Store(false)
	onMain(func() { fb.SetActive(false) })

	c1 := &virtualFocusTestContent{}
	c2 := &virtualFocusTestContent{}
	w1, fw1 := testWindow(t, WindowOptions{
		Title:   "Workspace",
		Width:   900,
		Height:  600,
		Hidden:  true,
		Content: Content{attach: c1.AttachContent},
	})
	w2, fw2 := testWindow(t, WindowOptions{
		Title:   "Settings",
		Width:   600,
		Height:  400,
		Hidden:  true,
		Content: Content{attach: c2.AttachContent},
	})

	var focus1, blur1, focus2, blur2 int
	w1.OnFocus(func() { focus1++ })
	w1.OnBlur(func() { blur1++ })
	w2.OnFocus(func() { focus2++ })
	w2.OnBlur(func() { blur2++ })

	// 1. Zero effect when inactive: virtual focus is nil and OS focus/blur work normally.
	if ctlVirtualFocus.Load() != nil {
		t.Fatal("expected nil ctlVirtualFocus when inactive")
	}
	onMain(func() {
		fw1.ShowInactive()
		fw1.Focus()
	})
	if FocusedWindow() != w1 || focus1 != 1 || !c1.lastFocused {
		t.Fatalf("baseline OS focus failed: focused=%v focus1=%d envFocused=%v", FocusedWindow(), focus1, c1.lastFocused)
	}
	onMain(func() { fw1.Blur() })
	if FocusedWindow() != nil || blur1 != 1 || c1.lastFocused {
		t.Fatalf("baseline OS blur failed: focused=%v blur1=%d envFocused=%v", FocusedWindow(), blur1, c1.lastFocused)
	}

	// Reset call counters before testing simulated focus.
	onMain(func() {
		fb.ActivateCalls = 0
		fw2.ShowCalls = 0
		fw2.ShowInactiveCalls = 0
		fw2.FocusCalls = 0
	})

	// 2. `windows focus <w2>` engages simulated focus WITHOUT calling native Focus/Show/Activate.
	res, err := handleDevWindowsCommand([]string{"focus", strconv.Itoa(w2.ID())})
	if err != nil {
		t.Fatalf("windows focus w2: %v", err)
	}
	wins := res.([]devWindowInfo)
	if len(wins) != 1 || !wins[0].Focused || !wins[0].VirtualFocused || wins[0].Hidden || !wins[0].Selected {
		t.Fatalf("windows focus w2 = %+v, want focused=true virtual_focused=true hidden=false selected=true", wins)
	}
	if !w2.IsFocused() || w1.IsFocused() || FocusedWindow() != w2 {
		t.Fatalf("IsFocused mismatch: w2=%v w1=%v FocusedWindow=%v", w2.IsFocused(), w1.IsFocused(), FocusedWindow())
	}
	onMain(func() {
		if fb.ActivateCalls != 0 || fw2.ShowCalls != 0 || fw2.FocusCalls != 0 || fw2.ShowInactiveCalls != 1 {
			t.Fatalf("virtual focus unexpectedly invoked OS activation: activate=%d show=%d focus=%d showInactive=%d",
				fb.ActivateCalls, fw2.ShowCalls, fw2.FocusCalls, fw2.ShowInactiveCalls)
		}
		if !c2.lastFocused || !c2.lastActive || focus2 != 1 {
			t.Fatalf("virtual focus state on w2: envFocused=%v envActive=%v focus2=%d", c2.lastFocused, c2.lastActive, focus2)
		}
		if len(c2.surfaceEvts) == 0 || c2.surfaceEvts[len(c2.surfaceEvts)-1] != driver.SurfaceFocus {
			t.Fatalf("expected SurfaceFocus dispatched to w2 content, got %v", c2.surfaceEvts)
		}
	})

	// 3. Real OS Blurred(), SurfaceBlur, and SurfaceHidden MUST be ignored while virtually focused.
	onMain(func() {
		prevEvts := len(c2.surfaceEvts)
		fw2.Blur()
		(&windowHandler{w2}).SurfaceEvent(driver.SurfaceEvent{Kind: driver.SurfaceBlur})
		(&windowHandler{w2}).SurfaceEvent(driver.SurfaceEvent{Kind: driver.SurfaceHidden})
		if len(c2.surfaceEvts) != prevEvts {
			t.Fatalf("OS SurfaceBlur/SurfaceHidden leaked while virtually focused: %v", c2.surfaceEvts[prevEvts:])
		}
	})
	if !w2.IsFocused() || FocusedWindow() != w2 || blur2 != 0 || !c2.lastFocused || c2.lastOccluded {
		t.Fatalf("OS blur broke virtual focus: isFocused=%v focusedWin=%v blur2=%d envFocused=%v occluded=%v",
			w2.IsFocused(), FocusedWindow(), blur2, c2.lastFocused, c2.lastOccluded)
	}

	// 4. `ensureCtlInputFocus` switches simulated focus to w1 cleanly without OS activation.
	onMain(func() {
		fb.ActivateCalls = 0
		fw1.FocusCalls = 0
	})
	ensureCtlInputFocus(w1.ID())
	if !w1.IsFocused() || w2.IsFocused() || FocusedWindow() != w1 || !isVirtuallyFocused(w1) {
		t.Fatalf("ensureCtlInputFocus(w1) failed: w1=%v w2=%v focused=%v", w1.IsFocused(), w2.IsFocused(), FocusedWindow())
	}
	onMain(func() {
		if fb.ActivateCalls != 0 || fw1.FocusCalls != 0 {
			t.Fatalf("ensureCtlInputFocus invoked OS activation: activate=%d focus=%d", fb.ActivateCalls, fw1.FocusCalls)
		}
		if blur2 != 1 || c2.lastFocused || !c1.lastFocused {
			t.Fatalf("expected w2 blurred and w1 focused: blur2=%d c2=%v c1=%v", blur2, c2.lastFocused, c1.lastFocused)
		}
	})

	// 5. `windows focus off` releases virtual focus back to OS focus state.
	offRaw, err := handleDevWindowsCommand([]string{"focus", "off"})
	if err != nil {
		t.Fatalf("windows focus off: %v", err)
	}
	for _, wi := range offRaw.([]devWindowInfo) {
		if wi.VirtualFocused {
			t.Fatalf("window #%d still virtual_focused after focus off: %+v", wi.ID, wi)
		}
	}
	if w1.IsFocused() || FocusedWindow() != nil || c1.lastFocused {
		t.Fatalf("after focus off: w1.IsFocused=%v FocusedWindow=%v envFocused=%v", w1.IsFocused(), FocusedWindow(), c1.lastFocused)
	}

	// 6. Real OS Focused() reconciles cleanly when user physically clicks a window.
	if _, err := handleDevWindowsCommand([]string{"focus", strconv.Itoa(w1.ID())}); err != nil {
		t.Fatalf("windows focus w1: %v", err)
	}
	blur1BeforeClick := blur1
	focus2BeforeClick := focus2
	onMain(func() { fw2.Focus() }) // User physically clicks w2.
	if ctlVirtualFocus.Load() != nil {
		t.Fatal("real OS Focused() must release ctlVirtualFocus")
	}
	if FocusedWindow() != w2 || blur1 != blur1BeforeClick+1 || focus2 != focus2BeforeClick+1 {
		t.Fatalf("OS click reconciliation failed: focused=%v blur1=%d->%d focus2=%d->%d",
			FocusedWindow(), blur1BeforeClick, blur1, focus2BeforeClick, focus2)
	}
	// Subsequent real OS blur now works normally again.
	onMain(func() { fw2.Blur() })
	if FocusedWindow() != nil || c2.lastFocused {
		t.Fatalf("OS blur after virtual focus release failed: focused=%v envFocused=%v", FocusedWindow(), c2.lastFocused)
	}

	// 7. `windows focus <id> --os` explicitly activates OS app & native focus.
	onMain(func() {
		fb.ActivateCalls = 0
		fw1.FocusCalls = 0
	})
	osRaw, err := handleDevWindowsCommand([]string{"focus", strconv.Itoa(w1.ID()), "--os"})
	if err != nil {
		t.Fatalf("windows focus w1 --os: %v", err)
	}
	osWins := osRaw.([]devWindowInfo)
	if len(osWins) != 1 || osWins[0].VirtualFocused || !osWins[0].Selected {
		t.Fatalf("windows focus --os = %+v, want virtual_focused=false selected=true", osWins)
	}
	onMain(func() {
		if fb.ActivateCalls != 1 || fw1.FocusCalls != 1 {
			t.Fatalf("windows focus --os expected Activate=1 Focus=1, got activate=%d focus=%d", fb.ActivateCalls, fw1.FocusCalls)
		}
	})

	// 8. ETCH_BACKGROUND=1 startup auto-engages simulated focus on first shown non-flyout window
	// without OS Show/Focus, and hiding it transfers simulated focus to another visible non-flyout window.
	onMain(func() {
		fb.SetActive(false)
		fw1.Blur()
		fw2.Blur()
		w1.Hide()
		w2.Hide()
		clearVirtualFocus()
	})
	t.Setenv("ETCH_BACKGROUND", "1")
	c3 := &virtualFocusTestContent{}
	w3, fw3 := testWindow(t, WindowOptions{
		Title:   "BgFirst",
		Width:   640,
		Height:  480,
		Hidden:  true,
		Content: Content{attach: c3.AttachContent},
	})
	c4 := &virtualFocusTestContent{}
	w4, fw4 := testWindow(t, WindowOptions{
		Title:   "BgSecond",
		Width:   640,
		Height:  480,
		Hidden:  true,
		Content: Content{attach: c4.AttachContent},
	})
	w3.Show()
	onMain(func() {
		if fw3.ShowCalls != 0 || fw3.ShowInactiveCalls != 1 {
			t.Fatalf("ETCH_BACKGROUND=1 w3.Show() used Show=%d ShowInactive=%d, want 0/1", fw3.ShowCalls, fw3.ShowInactiveCalls)
		}
	})
	if !w3.IsFocused() || !isVirtuallyFocused(w3) || !c3.lastFocused {
		t.Fatalf("ETCH_BACKGROUND=1 failed to auto virtual-focus w3: isFocused=%v virtual=%v envFocused=%v",
			w3.IsFocused(), isVirtuallyFocused(w3), c3.lastFocused)
	}
	// Show second window while w3 is still visible; then hide w3 -> transfers virtual focus to w4.
	w4.Show()
	onMain(func() {
		if fw4.ShowCalls != 0 || fw4.ShowInactiveCalls != 1 {
			t.Fatalf("ETCH_BACKGROUND=1 w4.Show() used Show=%d ShowInactive=%d, want 0/1", fw4.ShowCalls, fw4.ShowInactiveCalls)
		}
	})
	w3.Hide()
	if !w4.IsFocused() || !isVirtuallyFocused(w4) || w3.IsFocused() || !c4.lastFocused {
		t.Fatalf("hiding virtually focused w3 did not transfer virtual focus to w4: w4=%v w3=%v c4=%v",
			w4.IsFocused(), w3.IsFocused(), c4.lastFocused)
	}
}

func TestStartDevControlRegistersCommandsBeforeAccepting(t *testing.T) {
	t.Setenv("ETCH_DEV_CTL", "127.0.0.1:0")
	t.Setenv("ETCH_PROBE_ADDR", "")
	t.Setenv("ETCH_DEV_SUPERVISED", "1")
	t.Cleanup(stopDevControl)

	startDevControl()
	srv := ctl.Active()
	if srv == nil {
		t.Fatal("expected active ctl server after startDevControl")
	}

	cl, err := ctl.Dial(srv.Addr())
	if err != nil {
		t.Fatalf("ctl.Dial(%s): %v", srv.Addr(), err)
	}
	defer cl.Close()

	for _, cmd := range []string{"ping", "windows", "i18n"} {
		resp, err := cl.Command(cmd)
		if err != nil || !resp.OK {
			t.Fatalf("ctl %q immediately after startDevControl failed: err=%v resp=%+v", cmd, err, resp)
		}
	}

	stopDevControl()
	if ctl.Active() != nil {
		t.Fatal("expected ctl.Active() == nil after stopDevControl")
	}
}
