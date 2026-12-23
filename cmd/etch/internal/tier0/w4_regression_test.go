package tier0

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCLI17Tier0ListEnvContract(t *testing.T) {
	t.Parallel()
	env := tier0ListEnv([]string{
		"PATH=/usr/bin",
		"CGO_ENABLED=1",
		"PWD=/some/other/dir",
		"KEEP=yes",
	}, "/work/app")

	var cgoVals, pwdVals []string
	hasKeep := false
	for _, kv := range env {
		switch {
		case strings.HasPrefix(kv, "CGO_ENABLED="):
			cgoVals = append(cgoVals, kv)
		case strings.HasPrefix(kv, "PWD="):
			pwdVals = append(pwdVals, kv)
		case kv == "KEEP=yes":
			hasKeep = true
		}
	}
	if !hasKeep {
		t.Fatal("expected unrelated env vars to be preserved")
	}
	if len(cgoVals) != 1 || cgoVals[0] != "CGO_ENABLED=0" {
		t.Fatalf("expected single CGO_ENABLED=0, got %v", cgoVals)
	}
	if len(pwdVals) != 1 || pwdVals[0] != "PWD=/work/app" {
		t.Fatalf("expected single PWD=/work/app, got %v", pwdVals)
	}
}

func TestCLI17InvalidateCacheAndFailedPrepareClearsStaleFiles(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping Tier 0 overlay test in -short mode")
	}
	repoRoot := tier0RepoRootDir(t)
	appDir := t.TempDir()
	ovDir := filepath.Join(t.TempDir(), "overlay")
	mainPath := writeTier0TestApp(t, appDir, repoRoot, sampleTier0Source)

	eng := NewEngine(appDir, ".", "", ovDir)
	ovJSON, slots, err := eng.PrepareOverlay(context.Background())
	if err != nil {
		t.Fatalf("PrepareOverlay: %v", err)
	}
	if ovJSON == "" || slots == 0 {
		t.Fatalf("expected valid overlay, got json=%q slots=%d", ovJSON, slots)
	}
	if _, canTier0, _ := eng.DiffFiles([]string{mainPath}); !canTier0 {
		t.Fatal("expected mainPath to be tracked before InvalidateCache")
	}

	// InvalidateCache must clear tracked files AND remove overlayDir.
	eng.InvalidateCache()
	if _, statErr := os.Stat(ovDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected overlayDir removed by InvalidateCache, err=%v", statErr)
	}
	if _, canTier0, _ := eng.DiffFiles([]string{mainPath}); canTier0 {
		t.Fatal("expected DiffFiles to return canTier0=false after InvalidateCache")
	}

	// Re-prepare, then break go.mod so PrepareOverlay fails and must clear stale files.
	if _, _, err := eng.PrepareOverlay(context.Background()); err != nil {
		t.Fatalf("second PrepareOverlay: %v", err)
	}
	if _, canTier0, _ := eng.DiffFiles([]string{mainPath}); !canTier0 {
		t.Fatal("expected mainPath to be tracked before failed PrepareOverlay")
	}
	if err := os.WriteFile(filepath.Join(appDir, "go.mod"), []byte("not valid go.mod syntax !!!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.PrepareOverlay(context.Background()); err == nil {
		t.Fatal("expected PrepareOverlay to fail with broken go.mod")
	}
	if _, canTier0, _ := eng.DiffFiles([]string{mainPath}); canTier0 {
		t.Fatal("expected failed PrepareOverlay to clear stale cached files")
	}
}

func TestCLI17ImportedMajorVersionShadowingAndGenericsCompile(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping Tier 0 overlay go build test in -short mode")
	}
	repoRoot := tier0RepoRootDir(t)
	appDir := t.TempDir()
	ovDir := filepath.Join(t.TempDir(), "overlay")

	// Subpackage whose import path ends in "/v2" and has a hyphenated parent segment,
	// while its actual Go package declaration is "custompkg" (NOT "v2").
	subDir := filepath.Join(appDir, "my-pkg", "v2")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subSrc := `package custompkg

type Score float32
type Scale[T any] float32
type AliasScore = Score
type GenericAlias[T any] = Scale[T]
`
	if err := os.WriteFile(filepath.Join(subDir, "types.go"), []byte(subSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"time"

	"ekesti.dev/etch"
	"tier0testapp/my-pkg/v2"
)

func consumeScore(s custompkg.Score) {}
func consumeScale(s custompkg.Scale[int]) {}
func consumeAlias(s custompkg.AliasScore) {}
func consumeGenericAlias(s custompkg.GenericAlias[int]) {}
func consumeDur(d time.Duration) {}
func consumeStr(s string) {}

func exercise() {
	// 1. Imported package whose path ends in "/v2" must qualify via real pkg name "custompkg", never "v2".
	consumeScore(42.5)
	consumeAlias(12.25)

	// 2. Generic named scalar types / generic aliases must be skipped (never emit uninstantiated Scale).
	consumeScale(1.5)
	consumeGenericAlias(2.5)

	// 3. Shadowed package qualifier ("time") must skip time.Duration literals safely.
	func() {
		d := time.Duration(10)
		consumeDur(d)
		time := 99
		_ = time
		var d2 = d + 20
		consumeDur(d2)
	}()

	// 4. Shadowed predeclared basic type ("string") must skip string literals safely.
	func() {
		string := 123
		_ = string
		consumeStr("shadowed-string-type")
	}()

	// 5. Function-local type declaration must compile cleanly.
	func() {
		type localScalar int
		var v localScalar = 7
		_ = v
	}()

	_ = etch.Version
}

func main() {
	exercise()
}
`
	writeTier0TestApp(t, appDir, repoRoot, mainSrc)

	eng := NewEngine(appDir, ".", "", ovDir)
	ovJSON, slots, err := eng.PrepareOverlay(context.Background())
	if err != nil {
		t.Fatalf("PrepareOverlay: %v", err)
	}
	if ovJSON == "" || slots == 0 {
		t.Fatalf("expected non-empty overlay with slots, got json=%q slots=%d", ovJSON, slots)
	}

	// Inspect instrumented main.go to verify real package name qualifier ("custompkg.Score")
	// was emitted and no bogus "v2." or uninstantiated "Scale" wrapper was generated.
	entries, err := os.ReadDir(ovDir)
	if err != nil {
		t.Fatal(err)
	}
	var instContent string
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), "_main.go") {
			b, rerr := os.ReadFile(filepath.Join(ovDir, ent.Name()))
			if rerr != nil {
				t.Fatal(rerr)
			}
			instContent = string(b)
			break
		}
	}
	if instContent == "" {
		t.Fatal("instrumented main.go overlay not found")
	}
	if !strings.Contains(instContent, "__etchdev.DevParam[custompkg.Score](") {
		t.Fatalf("expected custompkg.Score instrumentation, got:\n%s", instContent)
	}
	if strings.Contains(instContent, "DevParam[v2.") {
		t.Fatalf("overlay emitted invalid import-path suffix qualifier v2.*:\n%s", instContent)
	}
	if strings.Contains(instContent, "DevParam[custompkg.Scale]") || strings.Contains(instContent, "DevParam[custompkg.GenericAlias]") {
		t.Fatalf("overlay emitted uninstantiated generic scalar type:\n%s", instContent)
	}

	// Verify the generated overlay builds cleanly with CGO_ENABLED=0.
	outBin := filepath.Join(t.TempDir(), "tier0v2app")
	buildCmd := exec.Command("go", "build", "-tags", BuildTags(""), "-overlay", ovJSON, "-o", outBin, ".")
	buildCmd.Dir = appDir
	buildCmd.Env = tier0ListEnv(os.Environ(), appDir)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build -overlay failed: %v\n%s\n--- instrumented source ---\n%s", err, out, instContent)
	}

	// Verify concurrent PrepareOverlay + InvalidateCache is serialized by prepareMu with zero races.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _, _ = eng.PrepareOverlay(context.Background())
	}()
	go func() {
		defer wg.Done()
		eng.InvalidateCache()
	}()
	wg.Wait()
}
