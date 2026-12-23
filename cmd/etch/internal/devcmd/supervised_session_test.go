package devcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestBuildChildEnvSetsSupervisedAndReplacesInheritedValues(t *testing.T) {
	sup := &devSupervisor{
		cfg: supervisorConfig{
			CtlAddr:      "127.0.0.1:41234",
			ProbeMask:    "frame,jank",
			Overlay:      "damage",
			LiveHostAddr: "127.0.0.1:41235",
		},
	}
	base := []string{
		"PATH=/usr/bin",
		"ETCH_DEV_SUPERVISED=",
		"ETCH_DEV_CTL=127.0.0.1:9999",
		"ETCH_PROBE=all",
	}
	env := sup.buildChildEnv(base, "/tmp/state.json")

	vals := make(map[string]int)
	got := make(map[string]string)
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		vals[k]++
		got[k] = v
	}

	if got["ETCH_DEV_SUPERVISED"] != "1" || vals["ETCH_DEV_SUPERVISED"] != 1 {
		t.Fatalf("ETCH_DEV_SUPERVISED = %q (count=%d), want \"1\" (count=1)", got["ETCH_DEV_SUPERVISED"], vals["ETCH_DEV_SUPERVISED"])
	}
	if got["ETCH_DEV_CTL"] != "127.0.0.1:41234" || vals["ETCH_DEV_CTL"] != 1 {
		t.Fatalf("ETCH_DEV_CTL = %q (count=%d), want replaced value (count=1)", got["ETCH_DEV_CTL"], vals["ETCH_DEV_CTL"])
	}
	if got["ETCH_PROBE"] != "frame,jank" || vals["ETCH_PROBE"] != 1 {
		t.Fatalf("ETCH_PROBE = %q (count=%d), want \"frame,jank\" (count=1)", got["ETCH_PROBE"], vals["ETCH_PROBE"])
	}
	if got["ETCH_DEV_HOST"] != "127.0.0.1:41235" || got["ETCH_DEV_STATE"] != "/tmp/state.json" {
		t.Fatalf("unexpected host/state env: host=%q state=%q", got["ETCH_DEV_HOST"], got["ETCH_DEV_STATE"])
	}
}

func TestSupervisedChildSkipsAutoRegisterAndCloseActiveUnregister(t *testing.T) {
	regFile := filepath.Join(t.TempDir(), "sessions.json")
	t.Setenv("ETCH_DEV_SESSIONS_FILE", regFile)

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	// Supervisor registers its own "dev" session at sharedCtlAddr.
	sharedCtlAddr := "127.0.0.1:0"
	t.Setenv("ETCH_PROBE_ADDR", sharedCtlAddr)
	t.Setenv("ETCH_DEV_CTL", "")
	t.Setenv("ETCH_DEV_SUPERVISED", "1")

	srv, err := ctl.StartEnv(probe.NewRecorder(false))
	if err != nil || srv == nil {
		t.Fatalf("StartEnv supervised: srv=%v err=%v", srv, err)
	}
	actualAddr := srv.Addr()

	// Supervised child MUST NOT have registered into sessions.json.
	sessions, err := ctl.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("supervised child unexpectedly registered session: %+v", sessions)
	}

	// Now simulate the supervisor having registered that exact addr with Mode="dev"
	// and same PID (worst case for CloseActive collision!).
	if err := ctl.RegisterSession(ctl.SessionRecord{
		PID:  os.Getpid(),
		Addr: actualAddr,
		CWD:  wd,
		Mode: "dev",
	}); err != nil {
		t.Fatalf("RegisterSession dev: %v", err)
	}

	// CloseActive while ETCH_DEV_SUPERVISED=1 MUST NOT unregister the supervisor's session!
	if err := ctl.CloseActive(); err != nil {
		t.Fatalf("CloseActive: %v", err)
	}
	sessions, err = ctl.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions after CloseActive: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Addr != actualAddr || sessions[0].Mode != "dev" {
		t.Fatalf("supervised CloseActive clobbered supervisor session: %+v", sessions)
	}

	// Standalone (unsupervised) app MUST still auto-register and auto-unregister on CloseActive,
	// while ResolveSessionAddr continues preferring "live" over "app" in the same CWD.
	t.Setenv("ETCH_DEV_SUPERVISED", "")
	t.Setenv("ETCH_PROBE_ADDR", "127.0.0.1:0")
	liveAddr := "127.0.0.1:59999"
	if err := ctl.RegisterSession(ctl.SessionRecord{
		PID:  os.Getpid(),
		Addr: liveAddr,
		CWD:  wd,
		Mode: "live",
	}); err != nil {
		t.Fatalf("RegisterSession live: %v", err)
	}

	standaloneSrv, err := ctl.StartEnv(probe.NewRecorder(false))
	if err != nil || standaloneSrv == nil {
		t.Fatalf("StartEnv standalone: srv=%v err=%v", standaloneSrv, err)
	}
	standaloneAddr := standaloneSrv.Addr()

	// ResolveSessionAddr must preserve "live" preference over "app" in the same CWD.
	resolved, err := ctl.ResolveSessionAddr(wd)
	if err != nil || resolved != liveAddr {
		t.Fatalf("ResolveSessionAddr(%q) = (%q, %v), want liveAddr %q", wd, resolved, err, liveAddr)
	}

	if err := ctl.CloseActive(); err != nil {
		t.Fatalf("CloseActive standalone: %v", err)
	}
	sessions, err = ctl.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions after standalone CloseActive: %v", err)
	}
	for _, s := range sessions {
		if s.Addr == standaloneAddr {
			t.Fatalf("standalone CloseActive failed to unregister %q: %+v", standaloneAddr, sessions)
		}
	}
}
