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
