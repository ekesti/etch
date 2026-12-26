package buildcmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/keygencmd"
	"ekesti.dev/etch/internal/update"
)

func TestUpdateLDFlagsContract(t *testing.T) {
	t.Parallel()
	const pub = "e4/9vEg7YHXubs0aHgZYBZ2zv+SiAXIcWgbzNg3N29g="
	cfg := &appconfig.Config{
		Name:    "Incipit",
		Slug:    "incipit",
		ID:      "fm.elm.incipit",
		Version: "1.0.0-alpha.15",
		Updates: &appconfig.UpdatesConfig{
			PublicKey: pub,
			FeedURL:   "https://incipit.updates.elm.fm",
			URL:       "https://incipit.data.elm.fm",
		},
	}

	flags, err := updateLDFlags(cfg, "darwin-arm64", "1.0.0-alpha.15", "fm.elm.incipit")
	if err != nil {
		t.Fatalf("updateLDFlags: %v", err)
	}
	for _, want := range []string{
		"-X ekesti.dev/etch/sys/updater.buildFeed=https://incipit.updates.elm.fm",
		"-X ekesti.dev/etch/sys/updater.buildKeys=" + pub,
		"-X ekesti.dev/etch/sys/updater.buildTarget=darwin-arm64",
		"-X ekesti.dev/etch/sys/updater.buildChannel=prerelease",
		"-X ekesti.dev/etch/sys/updater.buildVersion=1.0.0-alpha.15",
		"-X ekesti.dev/etch/sys/updater.buildIdentifier=fm.elm.incipit",
	} {
		if !strings.Contains(flags, want) {
			t.Fatalf("updateLDFlags missing %q:\n%s", want, flags)
		}
	}
}

func TestPackageLDFlagsContract(t *testing.T) {
	t.Parallel()
	cfg := &appconfig.Config{
		Name:       "My App",
		ID:         "com.example.myapp",
		Version:    "v1.2.3",
		URLSchemes: []string{"MyApp://", "etch+doc", "myapp"},
		FileAssociations: []appconfig.FileAssociation{
			{Ext: []string{".MD", "txt"}},
			{Ext: []string{"md", "Note"}},
		},
	}
	opts := Options{
		Bundle:   true,
		AppName:  "My App",
		BundleID: "com.example.myapp",
		Version:  "1.2.3",
	}
	flags, err := composeLDFlags(opts, cfg, "linux-amd64")
	if err != nil {
		t.Fatalf("composeLDFlags: %v", err)
	}
	for _, want := range []string{
		"-X 'ekesti.dev/etch.packageName=My App'",
		"-X ekesti.dev/etch.packageVersion=1.2.3",
		"-X ekesti.dev/etch.packageIdentifier=com.example.myapp",
		"-X ekesti.dev/etch.packageURLSchemes=myapp,etch+doc",
		"-X ekesti.dev/etch.packageFileExtensions=md,txt,note",
	} {
		if !strings.Contains(flags, want) {
			t.Fatalf("composeLDFlags missing %q:\n%s", want, flags)
		}
	}

	// Non-bundled, non-release build omits package* ldflags.
	plain, err := composeLDFlags(Options{Strip: true}, cfg, "linux-amd64")
	if err != nil {
		t.Fatalf("composeLDFlags plain: %v", err)
	}
	if strings.Contains(plain, "ekesti.dev/etch.package") {
		t.Fatalf("non-packaged build should not inject package* ldflags:\n%s", plain)
	}

	// Quoting with single and double quotes.
	if got := ldflagsQuote(`ekesti.dev/etch.packageName=Bob's "App"`); got != `"ekesti.dev/etch.packageName=Bob's \"App\""` {
		t.Fatalf("unexpected ldflagsQuote result: %s", got)
	}
}

func TestResolveSigningKeysEnvErrors(t *testing.T) {
	k1, err := keygencmd.Generate(keygencmd.Options{OutDir: filepath.Join(t.TempDir(), "k1")})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &appconfig.Config{
		Updates: &appconfig.UpdatesConfig{
			PublicKey: k1.PublicKey,
			URL:       "https://dl.example.com",
		},
	}

	// Missing absolute .key path must report file read error, not key parse error.
	missingPath := filepath.Join(t.TempDir(), "missing.key")
	t.Setenv("ETCH_UPDATER_PRIVATE_KEY", missingPath)
	if _, err := resolveSigningKeys(cfg, ""); err == nil || !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "ETCH_UPDATER_PRIVATE_KEY") {
		t.Fatalf("expected fs.ErrNotExist reading ETCH_UPDATER_PRIVATE_KEY, got %v", err)
	}

	// Directory path must report file read error (non-ErrNotExist).
	dirPath := t.TempDir()
	t.Setenv("ETCH_UPDATER_PRIVATE_KEY", dirPath)
	if _, err := resolveSigningKeys(cfg, ""); err == nil || !strings.Contains(err.Error(), "reading ETCH_UPDATER_PRIVATE_KEY") {
		t.Fatalf("expected readKeyFile error for directory path, got %v", err)
	}

	// Malformed inline key (including slash-containing base64) must report key parse error.
	for _, badInline := range []string{"not-a-valid-key", "e4/9vEg7YHXubs0aHgZYBZ2zv+SiAXIcWgbzNg3N29"} {
		t.Setenv("ETCH_UPDATER_PRIVATE_KEY", badInline)
		if _, err := resolveSigningKeys(cfg, ""); err == nil || strings.Contains(err.Error(), "reading ETCH_UPDATER_PRIVATE_KEY") {
			t.Fatalf("expected key parse error for inline %q, got %v", badInline, err)
		}
	}

	// CLI-09: long malformed inline multi-key (>255 bytes -> ENAMETOOLONG on ReadFile) must not leak secret in error.
	longSecret := strings.Repeat("SECRETKEYMATERIAL", 20)
	t.Setenv("ETCH_UPDATER_PRIVATE_KEY", longSecret)
	if _, err := resolveSigningKeys(cfg, ""); err == nil {
		t.Fatal("expected error for malformed long inline key")
	} else if strings.Contains(err.Error(), longSecret) || strings.Contains(err.Error(), "reading ETCH_UPDATER_PRIVATE_KEY") {
		t.Fatalf("resolveSigningKeys leaked or misclassified long inline key: %v", err)
	}
	if _, err := resolveSigningKeys(cfg, longSecret); err == nil {
		t.Fatal("expected error for malformed --update-key inline key")
	} else if strings.Contains(err.Error(), longSecret) {
		t.Fatalf("--update-key leaked secret in error: %v", err)
	}
}

func TestCLI10SkipSignAndCLI11TransientHistoryError(t *testing.T) {
	// Save/restore retry sleep so 500 retries complete immediately.
	prevWait := updateRetryWait
	updateRetryWait = func(time.Duration) {}
	t.Cleanup(func() { updateRetryWait = prevWait })

	k1, err := keygencmd.Generate(keygencmd.Options{OutDir: filepath.Join(t.TempDir(), "k1")})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	proj := t.TempDir()
	_ = os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/cli11\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(proj, "etch.json"), []byte(fmt.Sprintf(`{
  "name": "Cli11",
  "slug": "cli11",
  "id": "com.example.cli11",
  "version": "1.1.0",
  "updates": {
    "publicKey": %q,
    "feedUrl": %q,
    "url": %q
  }
}`, k1.PublicKey, srv.URL, srv.URL)), 0o644)

	// CLI-10: --skip-sign combined with explicit --notarize must error.
	if _, err := ExecuteAll(Options{
		WorkDir:   proj,
		Release:   true,
		Platform:  "darwin/arm64",
		SkipSign:  true,
		Notarize:  true,
		NoI18n:    true,
		NoShaders: true,
	}); err == nil || !strings.Contains(err.Error(), "--skip-sign") {
		t.Fatalf("expected --skip-sign + --notarize conflict error, got %v", err)
	}

	// CLI-11: transient HTTP 500 fetching previous manifest must fail instead of silently wiping history.
	if _, err := ExecuteAll(Options{
		WorkDir:      proj,
		Release:      true,
		Platform:     "linux/amd64",
		NoI18n:       true,
		NoShaders:    true,
		SkipNotarize: true,
		UpdateKey:    k1.PrivateKeyPath,
	}); err == nil {
		t.Fatal("expected error on transient HTTP 500 fetching previous manifest")
	}

	// CLI-11: GitHub {version} feed in updateFeedFor must not panic with nil Getter.
	prevAPI := update.GitHubAPI
	update.GitHubAPI = srv.URL
	t.Cleanup(func() { update.GitHubAPI = prevAPI })
	ghFeedCfg := &appconfig.Config{
		Updates: &appconfig.UpdatesConfig{
			PublicKey: k1.PublicKey,
			FeedURL:   "https://github.com/acme/demo/releases/download/v{version}/update-linux-amd64.json",
		},
	}
	_ = updateFeedFor(ghFeedCfg, "linux-amd64", "prerelease")
}

func TestReleaseBuildMultiPlatformAndDeltaSequence(t *testing.T) {
	t.Parallel()

	// 1. Generate Ed25519 keypair via keygencmd.
	keyDir := filepath.Join(t.TempDir(), "keys")
	keyRes, err := keygencmd.Generate(keygencmd.Options{OutDir: keyDir})
	if err != nil {
		t.Fatalf("keygencmd.Generate: %v", err)
	}
	ring, err := update.ParseKeyring(keyRes.PublicKey)
	if err != nil {
		t.Fatalf("ParseKeyring: %v", err)
	}

	// 2. Start local mock server to serve v1.0.0 assets when building v1.1.0 deltas.
	var mu sync.RWMutex
	served := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		data, ok := served[r.URL.Path]
		mu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	// 3. Create minimal project with etch.json, icon, resources, and localized changelogs.
	proj := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(proj, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", []byte("module example.com/relapp\n\ngo 1.24\n"))
	mustWrite("main.go", []byte("package main\nimport \"fmt\"\nfunc main() { fmt.Println(\"v1.0.0\") }\n"))
	mustWrite("assets/icon.png", makeSquarePNGBytes(t, 128))
	mustWrite("resources/data.txt", []byte("payload-v1"))
	mustWrite("changelogs/en.md", []byte("## 1.0.0\n\n- Initial release.\n\n## 1.1.0\n\n- Added deltas.\n"))
	mustWrite("changelogs/ja.md", []byte("## 1.0.0\n\n- 初回リリース。\n\n## 1.1.0\n\n- 差分更新を追加。\n"))
	mustWrite("changelogs/zh-Hans.md", []byte("## 1.0.0\n\n- 首个版本。\n\n## 1.1.0\n\n- 新增增量更新。\n"))

	manifestJSON := fmt.Sprintf(`{
  "name": "RelApp",
  "slug": "relapp",
  "id": "com.example.relapp",
  "version": "1.0.0",
  "copyright": "Copyright © 2026 Example Inc.",
  "license": "MIT",
  "icon": "assets/icon.png",
  "out": "dist",
  "urlSchemes": ["relapp"],
  "fileAssociations": [{"ext": ["rel"], "name": "Rel Document"}],
  "linux": {"comment": "Release test app", "command": ["relapp"]},
  "updates": {
    "publicKey": %q,
    "feedUrl": %q,
    "url": %q,
    "artifactsUrl": "%s/releases/v{version}",
    "changelog": "changelogs"
  }
}`, keyRes.PublicKey, srv.URL, srv.URL, srv.URL)
	mustWrite("etch.json", []byte(manifestJSON))

	// 4. Build v1.0.0 across darwin/arm64, linux/amd64, and windows/amd64.
	var warnings []string
	res1, err := ExecuteAll(Options{
		WorkDir:       proj,
		Release:       true,
		Platform:      "darwin/arm64,linux/amd64,windows/amd64",
		Version:       "v1.0.0",
		NoI18n:        true,
		NoShaders:     true,
		SkipDMG:       runtime.GOOS == "darwin",
		SkipNotarize:  true,
		SkipInstaller: true,
		UpdateKey:     keyRes.PrivateKeyPath,
		Warn:          func(msg string) { warnings = append(warnings, msg) },
	})
	if err != nil {
		t.Fatalf("ExecuteAll v1.0.0 failed: %v", err)
	}
	if len(res1.Artifacts) == 0 {
		t.Fatal("expected release artifacts")
	}
	if runtime.GOOS != "darwin" && (len(warnings) != 1 || !strings.Contains(warnings[0], ".dmg for darwin-arm64")) {
		t.Fatalf("expected a warning about the skipped disk image, got %q", warnings)
	}

	// Verify darwin-arm64 outputs & signed manifest.
	darwinDir := filepath.Join(proj, "dist", "darwin-arm64")
	darwinManifestRaw, err := os.ReadFile(filepath.Join(darwinDir, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatalf("missing darwin manifest: %v", err)
	}
	mDarwin1, err := update.VerifyManifest(ring, darwinManifestRaw)
	if err != nil {
		t.Fatalf("VerifyManifest darwin 1.0.0: %v", err)
	}
	if mDarwin1.Version != "1.0.0" || mDarwin1.Channel != "release" || mDarwin1.Sequence == 0 {
		t.Fatalf("unexpected darwin manifest metadata: %+v", mDarwin1)
	}
	if !strings.Contains(mDarwin1.Notes, "Initial release.") ||
		!strings.Contains(mDarwin1.ResolveNotes("ja"), "初回リリース") ||
		!strings.Contains(mDarwin1.ResolveNotes("zh-Hans"), "首个版本") {
		t.Fatalf("unexpected localized notes: default=%q byLang=%v", mDarwin1.Notes, mDarwin1.NotesByLang)
	}

	// Verify linux-amd64 flat self-update layout + deb + rpm + tar.gz + tar.zst + install.sh.
	linuxDir := filepath.Join(proj, "dist", "linux-amd64")
	for _, rel := range []string{
		"relapp",
		"relapp.desktop",
		"relapp.png",
		"relapp.xml",
		".app-files",
		"data.txt",
		"relapp_1.0.0_amd64.deb",
		"relapp-1.0.0-1.x86_64.rpm",
		"relapp-1.0.0-linux-amd64.tar.gz",
		"relapp-1.0.0-linux-amd64.tar.zst",
		"install.sh",
		"update-linux-amd64.json",
		"history-linux-amd64.json",
	} {
		if _, err := os.Stat(filepath.Join(linuxDir, rel)); err != nil {
			t.Fatalf("missing linux-amd64 release file %s: %v", rel, err)
		}
	}
	linuxManifestRaw, err := os.ReadFile(filepath.Join(linuxDir, "update-linux-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	mLinux1, err := update.VerifyManifest(ring, linuxManifestRaw)
	if err != nil {
		t.Fatalf("VerifyManifest linux 1.0.0: %v", err)
	}
	if mLinux1.LegacyArchive == nil || !strings.HasSuffix(mLinux1.LegacyArchive.URL, ".tar.gz") {
		t.Fatalf("expected Linux LegacyArchive .tar.gz, got %+v", mLinux1.LegacyArchive)
	}
	// Verify Linux .tar.zst extracts flat layout with .app-files.
	zstFile, err := os.Open(filepath.Join(linuxDir, "relapp-1.0.0-linux-amd64.tar.zst"))
	if err != nil {
		t.Fatal(err)
	}
	extractDir := filepath.Join(t.TempDir(), "linux-extract")
	if err := update.ExtractArchive(zstFile, extractDir); err != nil {
		zstFile.Close()
		t.Fatalf("ExtractArchive linux tar.zst: %v", err)
	}
	zstFile.Close()
	if _, err := os.Stat(filepath.Join(extractDir, ".app-files")); err != nil {
		t.Fatalf("extracted linux archive missing .app-files: %v", err)
	}

	// Verify windows-amd64 flat layout + .app-files + tar.zst + manifest.
	winDir := filepath.Join(proj, "dist", "windows-amd64")
	for _, rel := range []string{
		"RelApp.exe",
		".app-files",
		"data.txt",
		"relapp-1.0.0-windows-amd64.tar.zst",
		"update-windows-amd64.json",
		"history-windows-amd64.json",
	} {
		if _, err := os.Stat(filepath.Join(winDir, rel)); err != nil {
			t.Fatalf("missing windows-amd64 release file %s: %v", rel, err)
		}
	}

	// Verify dist/SHA256SUMS only includes deliverables and hashes match.
	sumsRaw, err := os.ReadFile(filepath.Join(proj, "dist", "SHA256SUMS"))
	if err != nil {
		t.Fatalf("missing dist/SHA256SUMS: %v", err)
	}
	sumsStr := string(sumsRaw)
	if strings.Contains(sumsStr, "update-linux-amd64.json") || strings.Contains(sumsStr, "history-linux-amd64.json") {
		t.Fatalf("SHA256SUMS must not include manifests/history:\n%s", sumsStr)
	}
	for _, want := range []string{
		"relapp-1.0.0-darwin-arm64.tar.zst",
		"relapp-1.0.0-linux-amd64.tar.zst",
		"relapp-1.0.0-linux-amd64.tar.gz",
		"relapp_1.0.0_amd64.deb",
		"relapp-1.0.0-1.x86_64.rpm",
		"install.sh",
		"relapp-1.0.0-windows-amd64.tar.zst",
	} {
		if !strings.Contains(sumsStr, "  "+want+"\n") {
			t.Fatalf("SHA256SUMS missing %q:\n%s", want, sumsStr)
		}
	}

	// 5. Publish v1.0.0 linux-amd64 assets to mock server and build v1.1.0 with VCDIFF delta!
	linuxZstRaw, err := os.ReadFile(filepath.Join(linuxDir, "relapp-1.0.0-linux-amd64.tar.zst"))
	if err != nil {
		t.Fatal(err)
	}
	linuxHistRaw, err := os.ReadFile(filepath.Join(linuxDir, "history-linux-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	served["/release/update-linux-amd64.json"] = linuxManifestRaw
	served["/release/history-linux-amd64.json"] = linuxHistRaw
	served["/releases/v1.0.0/relapp-1.0.0-linux-amd64.tar.zst"] = linuxZstRaw
	mu.Unlock()

	// Modify app slightly so v1.1.0 differs from v1.0.0.
	mustWrite("main.go", []byte("package main\nimport \"fmt\"\nfunc main() { fmt.Println(\"v1.1.0\") }\n"))
	mustWrite("resources/data.txt", []byte("payload-v1.1-updated"))

	// Make a snapshot of v1.0.0 extracted dir before v1.1.0 replaces dist/linux-amd64.
	_, err = ExecuteAll(Options{
		WorkDir:      proj,
		Release:      true,
		Platform:     "linux/amd64",
		Version:      "1.1.0",
		NoI18n:       true,
		NoShaders:    true,
		SkipNotarize: true,
		UpdateKey:    keyRes.PrivateKeyPath,
	})
	if err != nil {
		t.Fatalf("ExecuteAll v1.1.0 failed: %v", err)
	}

	linuxManifest2Raw, err := os.ReadFile(filepath.Join(linuxDir, "update-linux-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	mLinux2, err := update.VerifyManifest(ring, linuxManifest2Raw)
	if err != nil {
		t.Fatalf("VerifyManifest linux 1.1.0: %v", err)
	}
	if mLinux2.Sequence <= mLinux1.Sequence {
		t.Fatalf("expected strictly monotonic Sequence: v1.1.0=%d <= v1.0.0=%d", mLinux2.Sequence, mLinux1.Sequence)
	}
	delta := mLinux2.Delta("1.0.0")
	if delta == nil {
		t.Fatalf("expected VCDIFF delta from 1.0.0 in manifest: %+v", mLinux2.Deltas)
	}
	deltaPath := filepath.Join(linuxDir, "relapp-1.0.0-to-1.1.0-linux-amd64.delta")
	deltaBytes, err := os.ReadFile(deltaPath)
	if err != nil {
		t.Fatalf("missing delta file %s: %v", deltaPath, err)
	}
	sum := sha256.Sum256(deltaBytes)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), delta.SHA256) {
		t.Fatalf("delta sha256 mismatch")
	}
	if err := update.VerifyArtifactAny(ring, sum[:], delta.Signature); err != nil {
		t.Fatalf("delta signature verify failed: %v", err)
	}

	// Apply the delta to v1.0.0 extracted directory and confirm v1.1.0 content!
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	patchedDir := filepath.Join(t.TempDir(), "patched")
	if err := update.ApplyDelta(df, int64(len(deltaBytes)), "1.0.0", "1.1.0", extractDir, patchedDir); err != nil {
		df.Close()
		t.Fatalf("ApplyDelta failed: %v", err)
	}
	df.Close()
	gotData, err := os.ReadFile(filepath.Join(patchedDir, "data.txt"))
	if err != nil || string(gotData) != "payload-v1.1-updated" {
		t.Fatalf("patched data.txt = %q (err=%v), want payload-v1.1-updated", string(gotData), err)
	}

	// Verify history-linux-amd64.json retains both 1.1.0 and 1.0.0.
	hist2Raw, err := os.ReadFile(filepath.Join(linuxDir, "history-linux-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx update.ReleaseIndex
	if err := json.Unmarshal(hist2Raw, &idx); err != nil {
		t.Fatalf("unmarshal history: %v", err)
	}
	if len(idx.History) != 2 || idx.History[0].Version != "1.1.0" || idx.History[1].Version != "1.0.0" {
		t.Fatalf("unexpected history: %+v", idx.History)
	}
}

func TestSigningKeyMismatchRejected(t *testing.T) {
	t.Parallel()
	dir1 := filepath.Join(t.TempDir(), "k1")
	dir2 := filepath.Join(t.TempDir(), "k2")
	k1, err := keygencmd.Generate(keygencmd.Options{OutDir: dir1})
	if err != nil {
		t.Fatal(err)
	}
	k2, err := keygencmd.Generate(keygencmd.Options{OutDir: dir2})
	if err != nil {
		t.Fatal(err)
	}

	cfg := &appconfig.Config{
		Updates: &appconfig.UpdatesConfig{
			PublicKey: k1.PublicKey,
			URL:       "https://dl.example.com",
		},
	}
	if _, err := resolveSigningKeys(cfg, k2.PrivateKeyPath); err == nil {
		t.Fatal("expected error when signing private key does not match updates.publicKey")
	}
}

func TestDarwinDeltaAndSignCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX printf in macos.signCommand")
	}
	t.Parallel()

	keyDir := filepath.Join(t.TempDir(), "keys")
	keyRes, err := keygencmd.Generate(keygencmd.Options{OutDir: keyDir})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := update.ParseKeyring(keyRes.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.RWMutex
	served := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		data, ok := served[r.URL.Path]
		mu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	proj := t.TempDir()
	signMarker := filepath.Join(proj, "signed.txt")
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(proj, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", []byte("module example.com/macdelta\n\ngo 1.24\n"))
	mustWrite("main.go", []byte("package main\nfunc main() { println(\"v1\") }\n"))
	mustWrite("resources/info.txt", []byte("v1-res"))

	signCmd := fmt.Sprintf("printf '%%s' \"%s\" > %q", "%1", signMarker)
	manifestJSON := fmt.Sprintf(`{
  "name": "MacDelta",
  "slug": "macdelta",
  "id": "com.example.macdelta",
  "version": "1.0.0",
  "out": "dist",
  "macos": {
    "signCommand": %q
  },
  "updates": {
    "publicKey": %q,
    "feedUrl": %q,
    "url": %q,
    "artifactsUrl": "%s/releases/v{version}"
  }
}`, signCmd, keyRes.PublicKey, srv.URL, srv.URL, srv.URL)
	mustWrite("etch.json", []byte(manifestJSON))

	// Build v1.0.0 with --bundle (auto-triggers release mode because updates is configured).
	if _, err := ExecuteAll(Options{
		WorkDir:      proj,
		Bundle:       true,
		Platform:     "darwin/arm64",
		Version:      "1.0.0",
		NoI18n:       true,
		NoShaders:    true,
		SkipDMG:      true,
		SkipNotarize: true,
		UpdateKey:    keyRes.PrivateKeyPath,
	}); err != nil {
		t.Fatalf("darwin v1.0.0: %v", err)
	}
	if got, err := os.ReadFile(signMarker); err != nil || !strings.HasSuffix(string(got), "MacDelta.app") {
		t.Fatalf("signCommand did not run as expected: %q err=%v", string(got), err)
	}

	darwinDir := filepath.Join(proj, "dist", "darwin-arm64")
	m1Raw, err := os.ReadFile(filepath.Join(darwinDir, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	h1Raw, err := os.ReadFile(filepath.Join(darwinDir, "history-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	z1Raw, err := os.ReadFile(filepath.Join(darwinDir, "macdelta-1.0.0-darwin-arm64.tar.zst"))
	if err != nil {
		t.Fatal(err)
	}
	m1, err := update.VerifyManifest(ring, m1Raw)
	if err != nil {
		t.Fatal(err)
	}

	// Extract v1.0.0 .app for delta application check.
	zf, err := os.Open(filepath.Join(darwinDir, "macdelta-1.0.0-darwin-arm64.tar.zst"))
	if err != nil {
		t.Fatal(err)
	}
	oldExtract := filepath.Join(t.TempDir(), "old")
	if err := update.ExtractArchive(zf, oldExtract); err != nil {
		zf.Close()
		t.Fatal(err)
	}
	zf.Close()

	mu.Lock()
	served["/release/update-darwin-arm64.json"] = m1Raw
	served["/release/history-darwin-arm64.json"] = h1Raw
	served["/releases/v1.0.0/macdelta-1.0.0-darwin-arm64.tar.zst"] = z1Raw
	mu.Unlock()

	mustWrite("main.go", []byte("package main\nfunc main() { println(\"v1.1\") }\n"))
	mustWrite("resources/info.txt", []byte("v1.1-res"))

	if _, err := ExecuteAll(Options{
		WorkDir:      proj,
		Release:      true,
		Platform:     "darwin/arm64",
		Version:      "1.1.0",
		NoI18n:       true,
		NoShaders:    true,
		SkipDMG:      true,
		SkipNotarize: true,
		UpdateKey:    keyRes.PrivateKeyPath,
	}); err != nil {
		t.Fatalf("darwin v1.1.0: %v", err)
	}

	m2Raw, err := os.ReadFile(filepath.Join(darwinDir, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	m2, err := update.VerifyManifest(ring, m2Raw)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Sequence <= m1.Sequence {
		t.Fatalf("expected monotonic Sequence on darwin: %d <= %d", m2.Sequence, m1.Sequence)
	}
	if m2.Delta("1.0.0") == nil {
		t.Fatalf("expected darwin delta from 1.0.0 in manifest: %+v", m2.Deltas)
	}
	deltaPath := filepath.Join(darwinDir, "macdelta-1.0.0-to-1.1.0-darwin-arm64.delta")
	deltaInfo, err := os.Stat(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	patchedApp := filepath.Join(t.TempDir(), "MacDelta.app")
	if err := update.ApplyDelta(df, deltaInfo.Size(), "1.0.0", "1.1.0", filepath.Join(oldExtract, "MacDelta.app"), patchedApp); err != nil {
		df.Close()
		t.Fatalf("darwin ApplyDelta failed: %v", err)
	}
	df.Close()
	gotRes, err := os.ReadFile(filepath.Join(patchedApp, "Contents", "Resources", "info.txt"))
	if err != nil || string(gotRes) != "v1.1-res" {
		t.Fatalf("patched app resource = %q (err=%v), want v1.1-res", string(gotRes), err)
	}
}
