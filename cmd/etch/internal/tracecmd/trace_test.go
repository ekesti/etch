package tracecmd

import (
	"bytes"
	"encoding/json/v2"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
)

func TestTraceExportPerfettoAndGenUITest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	inPath := filepath.Join(dir, "trace.json")
	payload := map[string]any{
		"recording": false,
		"count":     10,
		"events": []probe.TraceEvent{
			{OffsetNS: 0, Event: input.SurfaceEvent{Kind: input.PointerMove, X: 25, Y: 40}},
			{OffsetNS: 8_000_000, Event: input.SurfaceEvent{Kind: input.PointerDown, X: 25, Y: 40, Button: 0, Clicks: 1}},
			{OffsetNS: 12_000_000, Event: input.SurfaceEvent{Kind: input.PointerUp, X: 25, Y: 40, Button: 0, Clicks: 1}},
			// Modified click must NOT merge into ClickAt (must preserve Mods).
			{OffsetNS: 14_000_000, Event: input.SurfaceEvent{Kind: input.PointerDown, X: 30, Y: 45, Button: 0, Clicks: 1, Mods: input.ModShift}},
			{OffsetNS: 15_000_000, Event: input.SurfaceEvent{Kind: input.PointerUp, X: 30, Y: 45, Button: 0, Clicks: 1, Mods: input.ModShift}},
			{OffsetNS: 16_000_000, Event: input.SurfaceEvent{Kind: input.PointerScroll, X: 25, Y: 40, DY: 18}},
			{OffsetNS: 32_000_000, Event: input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyEnter, PhysicalKey: input.KeyEnter, Code: 0x24, Repeat: true}},
			{OffsetNS: 40_000_000, Event: input.SurfaceEvent{Kind: input.KeyReleased, Key: input.KeyEnter}},
			{OffsetNS: 48_000_000, Event: input.SurfaceEvent{Kind: input.TextInput, Text: "hi"}},
			{OffsetNS: 52_000_000, Event: input.SurfaceEvent{Kind: input.TextInput, Text: "yo", Replace: true, From: 1, To: 3}},
		},
		"frames": []probe.FrameRecord{
			{Seq: 1, Timestamp: 10 * time.Millisecond, Total: 4 * time.Millisecond, Draws: 7},
		},
	}
	raw, err := json.Marshal(payload, durationNanoOpts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify both -o and --out work on export.
	for _, flagName := range []string{"-o", "--out"} {
		perfettoPath := filepath.Join(dir, "out-"+strings.TrimLeft(flagName, "-")+".perfetto.json")
		var stdout, stderr bytes.Buffer
		if code := runWithIO([]string{"export", inPath, flagName, perfettoPath}, &stdout, &stderr); code != 0 {
			t.Fatalf("export %s exit=%d stderr=%s", flagName, code, stderr.String())
		}
		pBytes, err := os.ReadFile(perfettoPath)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			TraceEvents []perfettoEvent `json:"traceEvents"`
		}
		if err := json.Unmarshal(pBytes, &doc); err != nil {
			t.Fatalf("unmarshal perfetto: %v", err)
		}
		if len(doc.TraceEvents) != 11 || doc.TraceEvents[0].Name != "PointerMove" || doc.TraceEvents[10].Ph != "X" || doc.TraceEvents[10].Dur != 4000 {
			t.Fatalf("unexpected perfetto events (want 10 input + 1 X frame slice): %+v", doc.TraceEvents)
		}
	}

	// Verify both -o and --out work on gen-test.
	goOut := filepath.Join(dir, "replay_test.go")
	var stdout, stderr bytes.Buffer
	if code := runWithIO([]string{"gen-test", "--out", goOut, "-pkg", "demo_test", "--", inPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("gen-test --out exit=%d stderr=%s", code, stderr.String())
	}
	src, err := os.ReadFile(goOut)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, goOut, src, parser.AllErrors); err != nil {
		t.Fatalf("generated Go test failed parser: %v\n%s", err, src)
	}
	text := string(src)
	for _, want := range []string{
		"package demo_test",
		"func replayTrace(t testing.TB, tv *uitest.TestRoot)",
		"tv.MoveTo(25, 40)",
		"tv.ClickAt(25, 40)",
		"tv.Scroll(25, 40, 0, 18)",
		`tv.TypeText("hi")`,
		"uitest.Event{Kind: uitest.PointerDown",
		"uitest.Event{Kind: uitest.KeyPressed",
		"PhysicalKey: input.Key(",
		"Code: input.KeyCode(36)",
		"Repeat: true",
		`Text: "yo", Replace: true, From: 1, To: 3`,
		`"ekesti.dev/etch/sys/input"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("generated code missing %q:\n%s", want, text)
		}
	}
	for _, forbid := range []string{"uitest.TestView", "input.SurfaceEvent", "input.SurfaceEventKind"} {
		if strings.Contains(text, forbid) {
			t.Fatalf("generated code still contains invalid symbol %q:\n%s", forbid, text)
		}
	}

	// Events that do not reference sys/input types (even SendEvent with Replace) must omit unused sys/input import.
	simpleCode, err := GenerateUITest([]probe.TraceEvent{
		{OffsetNS: 0, Event: input.SurfaceEvent{Kind: input.PointerDown, X: 10, Y: 20}},
		{OffsetNS: 10, Event: input.SurfaceEvent{Kind: input.PointerUp, X: 10, Y: 20}},
		{OffsetNS: 20, Event: input.SurfaceEvent{Kind: input.TextInput, Text: "abc", Replace: true, From: 0, To: 2}},
	}, "demo_test", "TestReplayFlow")
	if err != nil {
		t.Fatalf("GenerateUITest simple: %v", err)
	}
	if strings.Contains(string(simpleCode), "sys/input") {
		t.Fatalf("unexpected unused sys/input import in simple generated code:\n%s", simpleCode)
	}
	if !strings.Contains(string(simpleCode), "func replayTestReplayFlow(t testing.TB, tv *uitest.TestRoot)") {
		t.Fatalf("expected sanitized go-vet-clean helper name for TestReplayFlow:\n%s", simpleCode)
	}

	// End-to-end compile & go vet check against the real local ekesti.dev/etch/ui/uitest module.
	modRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve modRoot: %v", err)
	}
	if realRoot, rerr := filepath.EvalSymlinks(modRoot); rerr == nil {
		modRoot = realRoot
	}
	if _, err := os.Stat(filepath.Join(modRoot, "go.mod")); err != nil {
		t.Fatalf("expected go.mod at %s: %v", modRoot, err)
	}
	workDir := t.TempDir()
	if realWork, rerr := filepath.EvalSymlinks(workDir); rerr == nil {
		workDir = realWork
	}
	genPkgDir := filepath.Join(workDir, "genpkg")
	if err := os.MkdirAll(genPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genPkgDir, "go.mod"), []byte("module example.com/genreplaytest\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	workFile := filepath.Join(workDir, "go.work")
	workContent := "go 1.27.3\n\nuse (\n\t" + modRoot + "\n\t" + genPkgDir + "\n)\n"
	if err := os.WriteFile(workFile, []byte(workContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genPkgDir, "rich_replay_test.go"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genPkgDir, "simple_replay_test.go"), simpleCode, 0o644); err != nil {
		t.Fatal(err)
	}

	outBin := filepath.Join(workDir, "gen.test")
	env := append(os.Environ(), "GOWORK="+workFile)
	compileCmd := exec.Command("go", "test", "-c", "-o", outBin, ".")
	compileCmd.Dir = genPkgDir
	compileCmd.Env = env
	if out, err := compileCmd.CombinedOutput(); err != nil {
		t.Fatalf("generated uitest failed `go test -c`: %v\n%s\n--- rich ---\n%s\n--- simple ---\n%s", err, out, src, simpleCode)
	}
	vetCmd := exec.Command("go", "vet", ".")
	vetCmd.Dir = genPkgDir
	vetCmd.Env = env
	if out, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("generated uitest failed `go vet`: %v\n%s", err, out)
	}
}
