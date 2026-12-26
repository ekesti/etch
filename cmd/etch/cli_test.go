package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/version"
)

func TestRootHelpGroupsAndColorControl(t *testing.T) {
	var out, errBuf bytes.Buffer
	t.Setenv("NO_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "1")

	code := executeCLI([]string{"--help"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("etch --help exited %d, stderr=%s", code, errBuf.String())
	}
	colored := out.String()
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("expected ANSI escape codes with CLICOLOR_FORCE=1")
	}
	for _, want := range []string{"Development", "Build & Release", "Tooling", "dev", "ctl", "build", "keygen", "shaders", "icon", "sign", "notarize", "package", "i18n", "completion"} {
		if !strings.Contains(colored, want) {
			t.Fatalf("root --help missing %q:\n%s", want, colored)
		}
	}

	// --no-color disables ANSI escapes cleanly.
	out.Reset()
	errBuf.Reset()
	code = executeCLI([]string{"--no-color", "--help"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("etch --no-color --help exited %d", code)
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("expected no ANSI codes with --no-color:\n%s", out.String())
	}
}

func TestSubcommandHelp(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("ETCH_CLI_INVOCATION", "go tool etch")
	for _, path := range []string{"version", "build", "shaders", "i18n", "ctl", "ctl tree", "completion"} {
		args := append(strings.Fields(path), "--help")
		var out, errBuf bytes.Buffer
		if code := executeCLI(args, &out, &errBuf); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, errBuf.String())
		}
		title, body, _ := strings.Cut(out.String(), "\n")
		if title != "  etch ╱ "+path || !strings.HasPrefix(body, "  ") || strings.HasPrefix(body, "   ") ||
			!strings.Contains(body, "\n  Usage\n    go tool etch "+path) {
			t.Fatalf("misaligned %s help:\n%s", path, out.String())
		}
	}
}

func TestCtlForwardedHelp(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	for _, tc := range []struct{ command, canonical string }{
		{"click", "input"},
		{"input scroll", "input"},
		{"when", "rule"},
	} {
		var got, want, stderr bytes.Buffer
		args := append([]string{"ctl"}, strings.Fields(tc.command)...)
		args = append(args, "--no-color", "-h")
		if code := executeCLI(args, &got, &stderr); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, stderr.String())
		}
		if code := executeCLI([]string{"ctl", tc.canonical, "--no-color", "-h"}, &want, &stderr); code != 0 {
			t.Fatalf("ctl %s -h exited %d: %s", tc.canonical, code, stderr.String())
		}
		if !strings.HasPrefix(got.String(), "  etch ╱ ctl "+tc.canonical+"\n") || !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("%v help differs from ctl %s:\n%s\nwant:\n%s", args, tc.canonical, got.String(), want.String())
		}
	}
}

func TestVersionOutput(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "")
	t.Setenv("FORCE_COLOR", "")
	run := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := executeCLI(args, &out, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%v exited %d: %s", args, code, stderr.String())
		}
		return out.String()
	}
	if got := run("version"); got != "etch "+version.String()+" "+runtime.GOOS+"/"+runtime.GOARCH+"\n" {
		t.Fatalf("unexpected version output: %q", got)
	}

	t.Setenv("FORCE_COLOR", "1")
	if got := run("--version"); got != "etch "+version.String()+"\n" {
		t.Fatalf("unexpected --version output: %q", got)
	}
	got := run("version", "--json")
	var info map[string]string
	if err := json.Unmarshal([]byte(got), &info); err != nil || info["version"] != version.Resolved() || info["os"] != runtime.GOOS || info["arch"] != runtime.GOARCH {
		t.Fatalf("unexpected version JSON: %q (%v)", got, err)
	}
}

func TestStyledErrorAndTypoSuggestions(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "1")

	var out, errBuf bytes.Buffer
	code := executeCLI([]string{"bild"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("etch bild exited %d, want 2", code)
	}
	stderr := errBuf.String()
	for _, want := range []string{"\x1b[", "Unknown command", `"bild"`, "Try ", "etch build"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("error output missing %q:\n%s", want, stderr)
		}
	}
	// Must not dump full multi-screen command list on typo.
	if strings.Contains(stderr, "Development") {
		t.Fatalf("typo error should print concise hint, not full usage wall:\n%s", stderr)
	}
}

func TestDynamicCompleteServerAndShellScripts(t *testing.T) {
	t.Setenv("NO_COLOR", "1")

	// Set up a temporary workspace with etch.json + locales for project-aware completion.
	tmp := t.TempDir()
	t.Chdir(tmp)
	_ = os.WriteFile(filepath.Join(tmp, "etch.json"), []byte(`{"name":"Demo","i18n":{"dir":"locales","source":"en"}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(tmp, "locales"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "locales", "en.json"), []byte(`{"hi":"Hi"}`), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "locales", "ja.json"), []byte(`{"hi":"こんにちは"}`), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "locales", "zh-Hans.json"), []byte(`{"hi":"你好"}`), 0o644)

	runComplete := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		full := append([]string{"__complete"}, args...)
		code := executeCLI(full, &out, &errBuf)
		if code != 0 {
			t.Fatalf("__complete %v exited %d: stderr=%s", args, code, errBuf.String())
		}
		return out.String()
	}

	// Root command completion.
	rootComp := runComplete("")
	for _, want := range []string{"build\t", "ctl\t", "dev\t", "icon\t", "package\t"} {
		if !strings.Contains(rootComp, want) {
			t.Fatalf("root completion missing %q:\n%s", want, rootComp)
		}
	}

	// ctl subcommand completion.
	ctlComp := runComplete("ctl", "")
	for _, want := range []string{"status\t", "tree\t", "i18n\t", "windows\t", "env\t", "raw\t"} {
		if !strings.Contains(ctlComp, want) {
			t.Fatalf("ctl completion missing %q:\n%s", want, ctlComp)
		}
	}

	// Project-aware ctl i18n locale completion.
	locComp := runComplete("ctl", "i18n", "locale", "")
	for _, want := range []string{"en\t", "ja\t", "zh-Hans\t", "en-XA\t", "ar-XB\t", "reset\t"} {
		if !strings.Contains(locComp, want) {
			t.Fatalf("ctl i18n locale completion missing %q:\n%s", want, locComp)
		}
	}

	// build --platform completion.
	platComp := runComplete("build", "--platform", "")
	for _, want := range []string{"darwin/universal\t", "linux/amd64\t", "windows/arm64\t"} {
		if !strings.Contains(platComp, want) {
			t.Fatalf("build --platform completion missing %q:\n%s", want, platComp)
		}
	}

	// CSV flag completion for package --format.
	csvComp := runComplete("package", "--format", "dmg,")
	if strings.Contains(csvComp, "dmg,dmg") {
		t.Fatalf("CSV completion repeated already selected format:\n%s", csvComp)
	}
	for _, want := range []string{"dmg,tar.gz\t", "dmg,deb\t", "dmg,zip\t"} {
		if !strings.Contains(csvComp, want) {
			t.Fatalf("CSV completion missing %q:\n%s", want, csvComp)
		}
	}

	// dev --overlay completion.
	if ov := runComplete("dev", "--overlay", ""); !strings.Contains(ov, "damage\t") {
		t.Fatalf("dev --overlay completion missing damage:\n%s", ov)
	}

	// Generate completion scripts for all 4 shells and confirm they wire __complete.
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		var out, errBuf bytes.Buffer
		if code := executeCLI([]string{"completion", sh}, &out, &errBuf); code != 0 {
			t.Fatalf("completion %s exited %d: %s", sh, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "__complete") {
			t.Fatalf("completion %s script does not invoke __complete:\n%s", sh, out.String())
		}
	}

	// Ensure etch i18n check works end-to-end via Cobra reading etch.json.
	var chkOut, chkErr bytes.Buffer
	if code := executeCLI([]string{"i18n", "check"}, &chkOut, &chkErr); code != 0 {
		t.Fatalf("etch i18n check failed (%d): %s %s", code, chkOut.String(), chkErr.String())
	}
}

func TestGeneratedCtlCommandsHelpAndLiveCompletion(t *testing.T) {
	t.Setenv("NO_COLOR", "1")

	// 1. Grouped ctl --help shows all sections and utilities.
	var ctlHelp, errBuf bytes.Buffer
	if code := executeCLI([]string{"ctl", "--help"}, &ctlHelp, &errBuf); code != 0 {
		t.Fatalf("ctl --help exited %d: %s", code, errBuf.String())
	}
	for _, want := range []string{
		"Session & Server", "UI Inspection", "Performance & Telemetry", "Environment & Overrides", "Utilities",
		"tree", "windows", "sessions", "raw", ctl.CmdCapabilities, ctl.CmdAudit, ctl.CmdInput, ctl.CmdNode, ctl.CmdVault, ctl.CmdMount,
	} {
		if !strings.Contains(ctlHelp.String(), want) {
			t.Fatalf("ctl --help missing %q:\n%s", want, ctlHelp.String())
		}
	}

	// 2. Per-command ctl tree --help exposes only tree-relevant flags.
	var treeHelp bytes.Buffer
	if code := executeCLI([]string{"ctl", "tree", "--help"}, &treeHelp, &errBuf); code != 0 {
		t.Fatalf("ctl tree --help exited %d: %s", code, errBuf.String())
	}
	for _, want := range []string{"--filter", "--depth", "--max-children", "--interactive", "--flat", "--addr", "--json"} {
		if !strings.Contains(treeHelp.String(), want) {
			t.Fatalf("ctl tree --help missing %q:\n%s", want, treeHelp.String())
		}
	}
	if strings.Contains(treeHelp.String(), "--out") || strings.Contains(treeHelp.String(), "-1") {
		t.Fatalf("ctl tree --help advertises an invalid flag or limit:\n%s", treeHelp.String())
	}

	// 3. Typo suggestion works cleanly on ctl and i18n subcommands.
	var typoOut, typoErr bytes.Buffer
	if code := executeCLI([]string{"ctl", "tre"}, &typoOut, &typoErr); code != 2 {
		t.Fatalf("ctl tre exited %d, want 2", code)
	}
	if !strings.Contains(typoErr.String(), `Unknown command "tre"`) || !strings.Contains(typoErr.String(), "etch ctl tree") {
		t.Fatalf("expected a runnable tree suggestion, got:\n%s", typoErr.String())
	}

	var i18nTypoOut, i18nTypoErr bytes.Buffer
	if code := executeCLI([]string{"--no-color", "i18n", "chek"}, &i18nTypoOut, &i18nTypoErr); code != 2 {
		t.Fatalf("i18n chek exited %d, want 2", code)
	}
	if !strings.Contains(i18nTypoErr.String(), "Try ") || !strings.Contains(i18nTypoErr.String(), "etch i18n check") {
		t.Fatalf("expected a runnable check suggestion, got:\n%s", i18nTypoErr.String())
	}

	// 4. Live server completion probe returns runtime values and merges static fallbacks.
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", nil, ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			"my-custom-cmd": func(_ []string, _ string) (any, error) {
				return map[string]bool{"ok": true}, nil
			},
			"i18n": func(_ []string, _ string) (any, error) {
				return map[string]any{"supported_languages": []string{"en", "ko", "fr"}}, nil
			},
			"windows": func(_ []string, _ string) (any, error) {
				return []map[string]any{{"id": 42, "title": "Editor", "width": 1200, "height": 800}}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ctl.ListenWithOptions: %v", err)
	}
	defer srv.Close()

	runLiveComp := func(args ...string) string {
		t.Helper()
		var out, eb bytes.Buffer
		full := append([]string{"__complete", "ctl", "--addr", srv.Addr()}, args...)
		if code := executeCLI(full, &out, &eb); code != 0 {
			t.Fatalf("__complete ctl %v exited %d: %s", args, code, eb.String())
		}
		return out.String()
	}

	if got := runLiveComp("i18n", "locale", ""); !strings.Contains(got, "ko\t") || !strings.Contains(got, "fr\t") {
		t.Fatalf("live i18n locale completion missing ko/fr:\n%s", got)
	}
	if got := runLiveComp("windows", "resize", "800", "600", ""); !strings.Contains(got, "42\t") {
		t.Fatalf("live windows resize completion missing window ID 42:\n%s", got)
	}
	if got := runLiveComp("raw", ""); !strings.Contains(got, "my-custom-cmd\t") || !strings.Contains(got, "tree\t") {
		t.Fatalf("live raw completion missing custom/builtin commands:\n%s", got)
	}

	// 5. Fast fail when ctl socket is unreachable.
	start := time.Now()
	var deadOut, deadErr bytes.Buffer
	if code := executeCLI([]string{"__complete", "ctl", "--addr", "127.0.0.1:1", "probe", ""}, &deadOut, &deadErr); code != 0 {
		t.Fatalf("unreachable completion exited %d: %s", code, deadErr.String())
	}
	if !strings.Contains(deadOut.String(), "overlay\t") {
		t.Fatalf("expected static probe fallback when live server unreachable:\n%s", deadOut.String())
	}
	if dur := time.Since(start); dur > 500*time.Millisecond {
		t.Fatalf("unreachable completion took %v, expected fast fail", dur)
	}
}

func TestForwardChangedFlagsSlice(t *testing.T) {
	t.Parallel()
	cmd := newDevCmd()
	if err := cmd.ParseFlags([]string{
		"--watch", ".",
		"--watch", "/path/two",
		"--watch-tokens", "a.json,b.json",
		"--live",
	}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	got := forwardChangedFlags(cmd, "watch", "watch-tokens", "live")
	want := []string{
		"--watch", ".",
		"--watch", "/path/two",
		"--watch-tokens", "a.json",
		"--watch-tokens", "b.json",
		"--live",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("forwardChangedFlags = %#v, want %#v", got, want)
	}
}

func TestGoToolInvocationFormatting(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("ETCH_CLI_INVOCATION", "")

	for _, tc := range []struct {
		arg0 string
		want bool
	}{
		{"/var/folders/27/abc/T/go-build123456/b001/exe/etch", true},
		{"/Users/dev/Library/Caches/go-build/63/63685b-d/etch", true},
		{"/home/dev/.cache/go-build/ab/deadbeef-d/etch", true},
		{`C:\Users\dev\AppData\Local\go-build\ab\deadbeef-d\etch.exe`, true},
		{"/usr/local/bin/etch", false},
		{"/Users/dev/go/bin/etch", false},
		{"etch", false},
	} {
		if got := invokedViaGoTool(tc.arg0); got != tc.want {
			t.Errorf("invokedViaGoTool(%q) = %v, want %v", tc.arg0, got, tc.want)
		}
	}

	t.Setenv("ETCH_CLI_INVOCATION", "go tool etch")
	var out, errBuf bytes.Buffer
	if code := executeCLI([]string{"--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("go tool etch --help exited %d: %s", code, errBuf.String())
	}
	help := out.String()
	for _, want := range []string{
		"  etch ╱╱╱ " + version.String() + "\n  Build, run, and inspect Etch desktop apps.",
		"go tool etch <command> [flags]",
		"$ go tool etch dev",
		"$ go tool etch build --bundle",
		"Run 'go tool etch <command> --help'",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("go tool help missing %q:\n%s", want, help)
		}
	}

	// An explicit invocation in a shell function must not be expanded twice.
	out.Reset()
	if code := executeCLI([]string{"completion", "--help"}, &out, &errBuf); code != 0 ||
		!strings.Contains(out.String(), `etch() { go tool etch "$@"; }`) || strings.Contains(out.String(), "go tool go tool") {
		t.Fatalf("unexpected completion examples (exit %d):\n%s", code, out.String())
	}

	// Subcommand usage & error hints also render `go tool etch`.
	out.Reset()
	errBuf.Reset()
	if code := executeCLI([]string{"notarize", "--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("notarize --help exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "go tool etch notarize [flags]") ||
		!strings.Contains(out.String(), "ETCH_APPLE_API_KEY=... ETCH_APPLE_API_KEY_ID=... go tool etch notarize") {
		t.Fatalf("notarize help did not rewrite invocation prefix:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := executeCLI([]string{"bild"}, &out, &errBuf); code != 2 {
		t.Fatalf("typo exited %d, want 2", code)
	}
	if !strings.Contains(errBuf.String(), "Try go tool etch build.") {
		t.Fatalf("typo error hint missing go tool etch prefix:\n%s", errBuf.String())
	}
}

func TestKeygenAndSingleDashLongFlags(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	keyDir := filepath.Join(t.TempDir(), "keys")

	var out, errBuf bytes.Buffer
	if code := executeCLI([]string{"keygen", "-o", keyDir}, &out, &errBuf); code != 0 {
		t.Fatalf("etch keygen exited %d: stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"publicKey":`) || !strings.Contains(out.String(), "etch.json") {
		t.Fatalf("unexpected keygen output:\n%s", out.String())
	}
	// Single-dash long flag `-force` must work identically to `--force`.
	out.Reset()
	errBuf.Reset()
	if code := executeCLI([]string{"keygen", "-o", keyDir, "-force"}, &out, &errBuf); code != 0 {
		t.Fatalf("etch keygen -force exited %d: stderr=%s", code, errBuf.String())
	}

	// Single-dash long flag `-help` / build flags normalize cleanly.
	out.Reset()
	errBuf.Reset()
	if code := executeCLI([]string{"build", "-help"}, &out, &errBuf); code != 0 {
		t.Fatalf("etch build -help exited %d: stderr=%s", code, errBuf.String())
	}
	for _, want := range []string{"--release", "--sign", "--notarize", "--skip-notarize", "--skip-installer", "--update-key"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("build --help missing %q:\n%s", want, out.String())
		}
	}
}

func TestI18nOutputAndManifestDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	if err := os.Mkdir("strings", 0o755); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		"etch.json":       `{"i18n":{"dir":"strings","source":"ja","lookup":true}}`,
		"strings/fr.json": `{"hello":"Bonjour"}`,
	} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	if code := executeCLI([]string{"i18n", "gen", "--source", "fr", "--no-color"}, &out, &stderr); code != 0 || !strings.HasPrefix(out.String(), "  Generated ") || strings.Contains(out.String(), "\x1b") {
		t.Fatalf("gen exited %d: %q %q", code, out.String(), stderr.String())
	}
	if data, err := os.ReadFile("strings/catalog_gen.go"); err != nil || !bytes.Contains(data, []byte("Lookup(")) {
		t.Fatalf("missing lookup helpers: %v", err)
	}
	out.Reset()
	if code := executeCLI([]string{"i18n", "check"}, &out, &stderr); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "Error:") || !strings.Contains(stderr.String(), "\x1b[") {
		t.Fatalf("check exited %d: %q %q", code, out.String(), stderr.String())
	}
}

func TestTraceCLIEndToEndOutFlags(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "trace.json")
	traceJSON := `{"events":[{"offset_ns":0,"event":{"Kind":2,"X":12,"Y":34}},{"offset_ns":5000000,"event":{"Kind":3,"X":12,"Y":34}},{"offset_ns":9000000,"event":{"Kind":4,"X":12,"Y":34}}]}`
	if err := os.WriteFile(inPath, []byte(traceJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	for _, sub := range []string{"export", "gen-test"} {
		var out, stderr bytes.Buffer
		if code := executeCLI([]string{"trace", sub, inPath}, &out, &stderr); code != 0 || stderr.Len() != 0 || bytes.ContainsAny(out.Bytes(), "\x1b╱") {
			t.Fatalf("trace %s corrupted data stream: code=%d %q %q", sub, code, out.String(), stderr.String())
		}
		if sub == "export" {
			var doc struct {
				Events []map[string]any `json:"traceEvents"`
			}
			if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Events) != 3 {
				t.Fatalf("unexpected JSON: %v %s", err, out.String())
			}
		}
		if sub == "gen-test" && !strings.Contains(out.String(), "package app_test") {
			t.Fatalf("unexpected Go: %s", out.String())
		}
	}

	// Both -o and --out must succeed through Cobra for trace export and trace gen-test.
	for _, flag := range []string{"-o", "--out"} {
		perfPath := filepath.Join(dir, "perf-"+strings.TrimLeft(flag, "-")+".json")
		var out, errBuf bytes.Buffer
		if code := executeCLI([]string{"trace", "export", inPath, flag, perfPath}, &out, &errBuf); code != 0 {
			t.Fatalf("etch trace export %s exited %d: stderr=%s", flag, code, errBuf.String())
		}
		if b, err := os.ReadFile(perfPath); err != nil || !strings.Contains(string(b), "traceEvents") {
			t.Fatalf("missing exported perfetto file for %s: err=%v", flag, err)
		}

		genPath := filepath.Join(dir, "gen-"+strings.TrimLeft(flag, "-")+"_test.go")
		out.Reset()
		errBuf.Reset()
		if code := executeCLI([]string{"trace", "gen-test", inPath, flag, genPath, "--pkg", "demo_test", "-name", "TestReplayFlow"}, &out, &errBuf); code != 0 {
			t.Fatalf("etch trace gen-test %s exited %d: stderr=%s", flag, code, errBuf.String())
		}
		b, err := os.ReadFile(genPath)
		if err != nil {
			t.Fatalf("read generated file: %v", err)
		}
		if !strings.Contains(string(b), "*uitest.TestRoot") || strings.Contains(string(b), "TestView") {
			t.Fatalf("unexpected generated test contents:\n%s", b)
		}
	}
}

func TestCtlFlagsForwardingUnknownFlagRejectionAndCompletion(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorderMask(probe.MaskAll)
	rec.Record(probe.FrameRecord{Frame: 1, Total: 4 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 2, Total: 5 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 3, Total: 6 * time.Millisecond})
	rec.RecordScope(1, 10, probe.ReasonDirtyScope)
	rec.RecordScope(2, 20, probe.ReasonStateMutation)
	rec.RecordScope(3, 30, probe.ReasonRootFallback)

	recs := rec.Recent(nil)
	if len(recs) < 3 {
		t.Fatalf("expected >=3 recorded frames, got %d", len(recs))
	}
	midFrameSeq := recs[1].Seq

	scopes := rec.RecentAttributionsSince(nil, 0)
	if len(scopes) < 3 {
		t.Fatalf("expected >=3 recorded scopes, got %d", len(scopes))
	}
	midScopeSeq := scopes[1].Seq

	var (
		mu          sync.Mutex
		lastShotReq ctl.ScreenshotRequest
		lastPixel   []string
		lastInput   []string
		lastTree    []string
	)
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", rec, ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			ctl.CmdScreenshot: func(args []string, rawArgs string) (any, error) {
				req, perr := ctl.ParseScreenshotArgs(args, rawArgs)
				if perr != nil {
					return nil, perr
				}
				mu.Lock()
				lastShotReq = req
				mu.Unlock()
				return ctl.ScreenshotResult{
					Path:       req.Out,
					Width:      100,
					Height:     80,
					FullWidth:  200,
					FullHeight: 160,
					Scale:      req.Scale,
					Backend:    req.Backend,
					Bytes:      512,
					PNGBase64:  "AAAA",
				}, nil
			},
			ctl.CmdPixel: func(args []string, _ string) (any, error) {
				mu.Lock()
				lastPixel = slices.Clone(args)
				mu.Unlock()
				return ctl.ExplainPixelResult{X: -10, Y: 20}, nil
			},
			ctl.CmdInput: func(args []string, _ string) (any, error) {
				mu.Lock()
				lastInput = slices.Clone(args)
				mu.Unlock()
				return ctl.InputActionResult{Action: "scroll", Events: 1}, nil
			},
			"tree": func(args []string, _ string) (any, error) {
				mu.Lock()
				lastTree = slices.Clone(args)
				mu.Unlock()
				return []map[string]any{{"id": 1, "kind": "Root", "visible": true}}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ctl.ListenWithOptions: %v", err)
	}
	defer srv.Close()

	run := func(args ...string) (int, string, string) {
		var out, eb bytes.Buffer
		code := executeCLI(args, &out, &eb)
		return code, out.String(), eb.String()
	}

	// 1. screenshot flags (--node, --pad, --crop, --crop-px, --backend, --scale, --inline) must all arrive intact.
	code, _, eb := run("ctl", "--addr", srv.Addr(), "--json", "screenshot",
		"--node", "42", "--pad", "8", "--crop", "1,2,30,40", "--crop-px", "0,0,60,80",
		"--backend", "software", "--scale", "2", "--inline")
	if code != 0 {
		t.Fatalf("ctl screenshot failed (%d): %s", code, eb)
	}
	mu.Lock()
	gotShot := lastShotReq
	mu.Unlock()
	if gotShot.NodeID != 42 || gotShot.Pad != 8 || gotShot.Backend != "software" || gotShot.Scale != 2 || !gotShot.Inline ||
		gotShot.Crop == nil || gotShot.Crop.W != 30 || gotShot.CropPx == nil || gotShot.CropPx[3] != 80 {
		t.Fatalf("screenshot flags were dropped or corrupted: %+v", gotShot)
	}

	// 2. chain flags (--continue-on-error, --var, --do, --file, --spec, --timeout) must all work through Cobra.
	code, outStr, eb := run("ctl", "--addr", srv.Addr(), "--json", "chain",
		"--timeout", "10s", "--continue-on-error", "--var", "a=1,2", "--do", "ping", "--do", "status")
	if code != 0 {
		t.Fatalf("ctl chain --do failed (%d): %s %s", code, outStr, eb)
	}
	var chainResp struct {
		OK   bool            `json:"ok"`
		Data ctl.ChainResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(outStr), &chainResp); err != nil || !chainResp.OK || !chainResp.Data.OK || chainResp.Data.Executed != 2 {
		t.Fatalf("unexpected chain response: err=%v out=%s", err, outStr)
	}

	specPath := filepath.Join(t.TempDir(), "chain.json")
	if err := os.WriteFile(specPath, []byte(`{"steps":[{"cmd":"ping"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, outStr, eb := run("ctl", "--addr", srv.Addr(), "--json", "chain", "--file", specPath); code != 0 {
		t.Fatalf("ctl chain --file failed (%d): %s %s", code, outStr, eb)
	}

	// 3. rule add flags (--on, --do, --once, --cooldown, --wait) must work through Cobra.
	go func() {
		time.Sleep(80 * time.Millisecond)
		rec.Record(probe.FrameRecord{Frame: 99, Total: 30 * time.Millisecond})
	}()
	code, outStr, eb = run("ctl", "--addr", srv.Addr(), "--json", "rule", "add",
		"--on", "frame.jank", "--once", "--cooldown", "100ms", "--do", "ping", "--wait", "2s")
	if code != 0 {
		t.Fatalf("ctl rule add --wait failed (%d): %s %s", code, outStr, eb)
	}
	if !strings.Contains(outStr, `"fire_id"`) {
		t.Fatalf("expected fired RuleFireRecord JSON, got:\n%s", outStr)
	}

	// 4. memory --gc must reach server without being dropped.
	if code, outStr, eb := run("ctl", "--addr", srv.Addr(), "--json", "memory", "--gc"); code != 0 || !strings.Contains(outStr, `"snapshot"`) {
		t.Fatalf("ctl memory --gc failed (%d): %s %s", code, outStr, eb)
	}

	// 5. frames --since and scopes --since must filter records strictly after watermark.
	code, outStr, eb = run("ctl", "--addr", srv.Addr(), "--json", "frames", "--since", jsonInt(midFrameSeq), "--limit", "10")
	if code != 0 {
		t.Fatalf("ctl frames --since failed (%d): %s %s", code, outStr, eb)
	}
	var framesResp struct {
		OK   bool                `json:"ok"`
		Data []probe.FrameRecord `json:"data"`
	}
	if err := json.Unmarshal([]byte(outStr), &framesResp, ctl.JSONOptions()); err != nil || !framesResp.OK || len(framesResp.Data) == 0 {
		t.Fatalf("unexpected frames --since response: err=%v out=%s", err, outStr)
	}
	for _, fr := range framesResp.Data {
		if fr.Seq <= midFrameSeq {
			t.Fatalf("frames --since %d returned stale frame seq=%d", midFrameSeq, fr.Seq)
		}
	}

	code, outStr, eb = run("ctl", "--addr", srv.Addr(), "--json", "scopes", "--since", jsonInt(midScopeSeq), "--limit", "10")
	if code != 0 {
		t.Fatalf("ctl scopes --since failed (%d): %s %s", code, outStr, eb)
	}
	var scopesResp struct {
		OK   bool                      `json:"ok"`
		Data []ctl.ScopeAttributionOut `json:"data"`
	}
	if err := json.Unmarshal([]byte(outStr), &scopesResp); err != nil || !scopesResp.OK || len(scopesResp.Data) != 1 || scopesResp.Data[0].Seq <= midScopeSeq {
		t.Fatalf("unexpected scopes --since response: err=%v out=%s", err, outStr)
	}

	// 6. Negative coordinates/deltas on pixel and input scroll must pass verbatim without `--`.
	if code, _, eb := run("ctl", "--addr", srv.Addr(), "pixel", "-10", "20"); code != 0 {
		t.Fatalf("ctl pixel -10 20 failed (%d): %s", code, eb)
	}
	mu.Lock()
	pxArgs := slices.Clone(lastPixel)
	mu.Unlock()
	if !slices.Equal(pxArgs, []string{"-10", "20"}) {
		t.Fatalf("pixel args = %v, want [-10 20]", pxArgs)
	}

	if code, _, eb := run("ctl", "--addr", srv.Addr(), "input", "scroll", "400", "420", "0", "-30"); code != 0 {
		t.Fatalf("ctl input scroll failed (%d): %s", code, eb)
	}
	mu.Lock()
	inArgs := slices.Clone(lastInput)
	mu.Unlock()
	if !slices.Equal(inArgs, []string{"scroll", "400", "420", "0", "-30"}) {
		t.Fatalf("input scroll args = %v, want [scroll 400 420 0 -30]", inArgs)
	}

	// 7. Single-dash long flag normalization after preceding `--addr <val>` and on aliases (`shot`).
	if code, _, eb := run("ctl", "--addr", srv.Addr(), "tree", "-depth", "3"); code != 0 {
		t.Fatalf("ctl --addr <addr> tree -depth 3 failed (%d): %s", code, eb)
	}
	_ = lastTree
	if code, _, eb := run("ctl", "--addr", srv.Addr(), "--json", "shot", "-inline"); code != 0 {
		t.Fatalf("ctl --addr <addr> shot -inline failed (%d): %s", code, eb)
	}
	mu.Lock()
	aliasInline := lastShotReq.Inline
	mu.Unlock()
	if !aliasInline {
		t.Fatal("alias shot -inline did not normalize to --inline")
	}

	// 8. Unknown flags must fail loudly (UnknownFlags: true removed).
	for _, bad := range [][]string{
		{"ctl", "--addr", srv.Addr(), "screenshot", "--nonexistent-flag", "1"},
		{"ctl", "--addr", srv.Addr(), "tree", "--since", "10"},
		{"ctl", "--addr", srv.Addr(), "chain", "--bogus-flag", "1"},
		{"ctl", "--addr", srv.Addr(), "rule", "--bogus-flag"},
		{"ctl", "--addr", srv.Addr(), "rule", "add", "--bogus-flag"},
	} {
		if code, _, _ := run(bad...); code == 0 {
			t.Fatalf("expected unknown flag command %v to fail, but exited 0", bad)
		}
	}

	// 9. Cobra __complete remains fully intact for flags and subcommands.
	code, compOut, eb := run("__complete", "ctl", "--addr", srv.Addr(), "screenshot", "--")
	if code != 0 {
		t.Fatalf("__complete ctl screenshot -- failed (%d): %s", code, eb)
	}
	for _, want := range []string{"--node", "--pad", "--crop", "--crop-px", "--backend", "--scale", "--inline"} {
		if !strings.Contains(compOut, want) {
			t.Fatalf("__complete ctl screenshot -- missing %q:\n%s", want, compOut)
		}
	}
	code, compOut, eb = run("__complete", "ctl", "--addr", srv.Addr(), "frames", "--")
	if code != 0 || !strings.Contains(compOut, "--since") || !strings.Contains(compOut, "--limit") {
		t.Fatalf("__complete ctl frames -- missing --since/--limit (code=%d err=%s):\n%s", code, eb, compOut)
	}

	// 10. Hidden ctl shortcut with leading negative numbers + trailing flags must NOT inject `--`.
	code, outStr, eb = run("ctl", "scroll", "-10", "-20", "--addr", srv.Addr(), "--json")
	if code != 0 {
		t.Fatalf("ctl scroll -10 -20 --addr --json failed (%d): %s %s", code, outStr, eb)
	}
	if !strings.Contains(outStr, `"ok":true`) {
		t.Fatalf("expected JSON output for ctl scroll shortcut, got:\n%s", outStr)
	}
	mu.Lock()
	shortcutScroll := slices.Clone(lastInput)
	mu.Unlock()
	if !slices.Equal(shortcutScroll, []string{"scroll", "-10", "-20"}) {
		t.Fatalf("scroll shortcut args = %v, want [scroll -10 -20]", shortcutScroll)
	}

	// 11. Supported compatibility flag aliases (--no-interactive, --step, --json-spec, --node-id, --node_id, --crop_px).
	if code, _, eb := run("ctl", "--addr", srv.Addr(), "tree", "--no-interactive"); code != 0 {
		t.Fatalf("ctl tree --no-interactive failed (%d): %s", code, eb)
	}
	if code, outStr, eb := run("ctl", "--addr", srv.Addr(), "--json", "chain", "--step", "ping", "--step", "status"); code != 0 || !strings.Contains(outStr, `"executed":2`) {
		t.Fatalf("ctl chain --step failed (%d): %s %s", code, outStr, eb)
	}
	if code, outStr, eb := run("ctl", "--addr", srv.Addr(), "--json", "chain", "--json-spec", `{"steps":[{"cmd":"ping"}]}`); code != 0 || !strings.Contains(outStr, `"executed":1`) {
		t.Fatalf("ctl chain --json-spec failed (%d): %s %s", code, outStr, eb)
	}
	if code, _, eb := run("ctl", "--addr", srv.Addr(), "--json", "screenshot", "--node-id", "77", "--crop_px", "1,2,30,40", "--inline"); code != 0 {
		t.Fatalf("ctl screenshot --node-id/--crop_px failed (%d): %s", code, eb)
	}
	mu.Lock()
	aliasShot := lastShotReq
	mu.Unlock()
	if aliasShot.NodeID != 77 || aliasShot.CropPx == nil || aliasShot.CropPx[2] != 30 {
		t.Fatalf("screenshot alias flags lost: %+v", aliasShot)
	}
	if code, _, eb := run("ctl", "--addr", srv.Addr(), "--json", "screenshot", "--node_id", "88", "--inline"); code != 0 {
		t.Fatalf("ctl screenshot --node_id failed (%d): %s", code, eb)
	}
	mu.Lock()
	aliasShot2 := lastShotReq
	mu.Unlock()
	if aliasShot2.NodeID != 88 {
		t.Fatalf("screenshot --node_id lost: %+v", aliasShot2)
	}

	// 12. jank bundle --since and probe capture dump --since/--limit forward flags cleanly.
	rec.SetJankBudget(5 * time.Millisecond)
	rec.StartCapture(64, true)
	rec.Record(probe.FrameRecord{Frame: 201, Total: 20 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 202, Total: 22 * time.Millisecond})
	rec.Record(probe.FrameRecord{Frame: 203, Total: 25 * time.Millisecond})
	rec.StopCapture()

	janks := rec.RecentJank(nil, 0)
	if len(janks) < 2 {
		t.Fatalf("expected >=2 jank records, got %d", len(janks))
	}
	jankWatermark := janks[len(janks)-2].Seq
	code, outStr, eb = run("ctl", "--addr", srv.Addr(), "--json", "jank", "bundle", "--since", jsonInt(jankWatermark), "--limit", "10")
	if code != 0 {
		t.Fatalf("ctl jank bundle --since failed (%d): %s %s", code, outStr, eb)
	}
	var jbResp struct {
		OK   bool                 `json:"ok"`
		Data ctl.JankBundleResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(outStr), &jbResp); err != nil || !jbResp.OK || len(jbResp.Data.Frames) != 1 || jbResp.Data.Frames[0].Seq <= jankWatermark {
		t.Fatalf("jank bundle --since %d did not filter: err=%v out=%s", jankWatermark, err, outStr)
	}

	capRecs := rec.CapturedFrames(nil, 0)
	if len(capRecs) < 3 {
		t.Fatalf("expected >=3 captured frames, got %d", len(capRecs))
	}
	capWatermark := capRecs[0].Seq
	code, outStr, eb = run("ctl", "--addr", srv.Addr(), "--json", "probe", "capture", "dump", "--since", jsonInt(capWatermark), "--limit", "1")
	if code != 0 {
		t.Fatalf("ctl probe capture dump --since --limit failed (%d): %s %s", code, outStr, eb)
	}
	var capResp struct {
		OK   bool                `json:"ok"`
		Data []probe.FrameRecord `json:"data"`
	}
	if err := json.Unmarshal([]byte(outStr), &capResp, ctl.JSONOptions()); err != nil || !capResp.OK || len(capResp.Data) != 1 || capResp.Data[0].Seq <= capWatermark {
		t.Fatalf("probe capture dump --since %d --limit 1 mismatch: err=%v out=%s", capWatermark, err, outStr)
	}
}

func jsonInt(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestDevToolsCLICommandAndNonLiveFlags(t *testing.T) {
	t.Parallel()
	run := func(args ...string) (int, string, string) {
		var out, eb bytes.Buffer
		code := executeCLI(args, &out, &eb)
		return code, out.String(), eb.String()
	}

	if code, out, eb := run("dev", "--help"); code != 0 || !strings.Contains(out, "--devtools") {
		t.Fatalf("etch dev --help missing --devtools: code=%d err=%q out=%s", code, eb, out)
	}
	if code, out, eb := run("devtools", "--help"); code != 0 || !strings.Contains(out, "--addr") {
		t.Fatalf("etch devtools --help failed: code=%d err=%q out=%s", code, eb, out)
	}
	if code, out, eb := run("ctl", "capture", "--help"); code != 0 || !strings.Contains(out, "scrub") {
		t.Fatalf("etch ctl capture --help failed: code=%d err=%q out=%s", code, eb, out)
	}
}
