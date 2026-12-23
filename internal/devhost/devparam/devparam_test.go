package devparam

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	lowdevparam "ekesti.dev/etch/internal/devparam"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestDevParamCtlPatchAndClearReset(t *testing.T) {
	ResetForTest()
	lowdevparam.Reset()
	t.Cleanup(func() {
		ResetForTest()
		lowdevparam.Reset()
	})

	t.Setenv("ETCH_DEV", "1")
	t.Setenv("ETCH_DEV_CTL", "127.0.0.1:0")
	t.Setenv("ETCH_DEV_STATE", "")
	t.Setenv("ETCH_DEV_HOST", "")

	lowdevparam.EnterBuild()
	_ = DevParam[float32](1, 16)
	lowdevparam.ExitBuild()

	unregCmd := ctl.RegisterRawCommand("devparam", lowdevparam.HandleCtlCommand)
	defer unregCmd()

	srv, err := ctl.StartEnv(probe.NewRecorderMask(probe.MaskDefault))
	if err != nil {
		t.Fatalf("StartEnv: %v", err)
	}
	defer func() { _ = ctl.CloseActive() }()

	cl, err := ctl.Dial(srv.Addr())
	if err != nil {
		t.Fatalf("ctl.Dial: %v", err)
	}
	defer cl.Close()

	resp, err := cl.Command(`devparam patch [{"id":1,"kind":"float","val":"24.5"}]`)
	if err != nil || !resp.OK {
		t.Fatalf("ctl devparam patch failed: err=%v resp=%+v", err, resp)
	}
	var res struct {
		Applied int    `json:"applied"`
		Stale   bool   `json:"stale"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(resp.Data, &res); err != nil {
		t.Fatalf("unmarshal devparam response: %v", err)
	}
	if res.Applied != 1 || res.Stale {
		t.Fatalf("unexpected devparam response: %+v", res)
	}
	if got := DevParam[float32](1, 16); got != 24.5 {
		t.Fatalf("slot 1 = %v, want 24.5", got)
	}

	ClearReloadState()
	if got := DevParam[float32](1, 16); got != 16 {
		t.Fatalf("expected ClearReloadState -> devparam.Reset to restore default 16, got %v", got)
	}
}

func BenchmarkDevParamReadUnpatched(b *testing.B) {
	lowdevparam.Reset()
	b.Cleanup(lowdevparam.Reset)
	lowdevparam.EnterBuild()
	_ = DevParam[float32](1, 16)
	lowdevparam.ExitBuild()

	b.ReportAllocs()
	b.ResetTimer()
	var sink float32
	for i := 0; i < b.N; i++ {
		sink += DevParam[float32](1, 16)
	}
	_ = sink
}

func BenchmarkDevParamReadPatched(b *testing.B) {
	lowdevparam.Reset()
	b.Cleanup(lowdevparam.Reset)
	lowdevparam.EnterBuild()
	_ = DevParam[float32](1, 16)
	lowdevparam.ExitBuild()
	_, _, _ = lowdevparam.ApplyPatches([]lowdevparam.Patch{{ID: 1, Kind: "float", Value: "24"}})

	b.ReportAllocs()
	b.ResetTimer()
	var sink float32
	for i := 0; i < b.N; i++ {
		sink += DevParam[float32](1, 16)
	}
	_ = sink
}

func TestDEVHOST19NonJSONAndBinaryOnReloadRoundTrip(t *testing.T) {
	ResetForTest()
	t.Cleanup(ResetForTest)

	t.Setenv("ETCH_DEV", "1")
	t.Setenv("ETCH_DEV_CTL", "")
	t.Setenv("ETCH_DEV_HOST", "")
	t.Setenv("ETCH_DEV_STATE", "")

	plainPayload := []byte("plain text without json quotes")
	binaryPayload := []byte{0xff, 0x00, 0xfe, 0x80, 0x42, 0x01}
	jsonStringPayload := []byte(`"already-json-string"`)

	u1 := OnReload("plain", func() ([]byte, error) { return plainPayload, nil }, nil)
	u2 := OnReload("bin", func() ([]byte, error) { return binaryPayload, nil }, nil)
	u3 := OnReload("jstr", func() ([]byte, error) { return jsonStringPayload, nil }, nil)
	defer u1()
	defer u2()
	defer u3()

	captured := CaptureState()
	rawFile, err := json.Marshal(reloadSnapshot{State: captured})
	if err != nil {
		t.Fatalf("marshal reloadSnapshot: %v", err)
	}
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(statePath, rawFile, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Simulate fresh Process B reading ETCH_DEV_STATE.
	ResetForTest()
	t.Setenv("ETCH_DEV_STATE", statePath)

	var gotPlain, gotBin, gotJSON []byte
	r1 := OnReload("plain", nil, func(b []byte) error { gotPlain = append([]byte(nil), b...); return nil })
	r2 := OnReload("bin", nil, func(b []byte) error { gotBin = append([]byte(nil), b...); return nil })
	r3 := OnReload("jstr", nil, func(b []byte) error { gotJSON = append([]byte(nil), b...); return nil })
	defer r1()
	defer r2()
	defer r3()

	if string(gotPlain) != string(plainPayload) {
		t.Fatalf("plain payload corrupted: got %q, want %q", gotPlain, plainPayload)
	}
	if len(gotBin) != len(binaryPayload) {
		t.Fatalf("binary payload len = %d, want %d (got %x)", len(gotBin), len(binaryPayload), gotBin)
	}
	for i := range binaryPayload {
		if gotBin[i] != binaryPayload[i] {
			t.Fatalf("binary payload byte %d = %#x, want %#x", i, gotBin[i], binaryPayload[i])
		}
	}
	if string(gotJSON) != string(jsonStringPayload) {
		t.Fatalf("JSON string payload mismatch: got %q, want %q", gotJSON, jsonStringPayload)
	}
}
