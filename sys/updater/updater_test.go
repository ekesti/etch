package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/update"
)

func testTarget() string { return runtime.GOOS + "-" + runtime.GOARCH }

var oldCode, newCode = func() ([]byte, []byte) {
	r := rand.New(rand.NewPCG(1, 2))
	old := make([]byte, 64<<10)
	for i := range old {
		old[i] = byte(r.Uint32())
	}
	next := bytes.Clone(old)
	for range 20 {
		next[r.IntN(len(next))]++
	}
	return old, next
}()

func installedApp(t *testing.T) (target, main string) {
	t.Helper()
	dir := t.TempDir()
	target = dir
	if runtime.GOOS == "darwin" {
		target = filepath.Join(dir, "My App.app")
	}
	main = filepath.Join(target, "main")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "resource"), []byte("unchanged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "code"), oldCode, 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "darwin" {
		if err := update.WriteFileList(target, []string{"code", "main", "resource"}); err != nil {
			t.Fatal(err)
		}
	}
	return target, main
}

// updateServer serves a signed update whose app holds main with content,
// and with deltaFrom, a VCDIFF delta of it from that version of installedApp.
func updateServer(t *testing.T, version, content, deltaFrom string, seq uint64) (srv *httptest.Server, pubKey string, privKey ed25519.PrivateKey, m update.Manifest, requests func(string) int) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	app := "app"
	if runtime.GOOS == "darwin" {
		app = "Test.app"
	}
	mainPath := filepath.Join(src, app, "main")
	if err := os.MkdirAll(filepath.Dir(mainPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, app, "resource"), []byte("unchanged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, app, "code"), newCode, 0o644); err != nil {
		t.Fatal(err)
	}
	entries := []string{app}
	if runtime.GOOS != "darwin" {
		src, entries = filepath.Join(src, app), []string{"code", "main", "resource"}
	}
	var archive bytes.Buffer
	if err := update.WriteArchive(&archive, src, entries); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())

	var mu sync.Mutex
	counts := map[string]int{}
	mux := http.NewServeMux()
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.URL.Path]++
		mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	m = update.Manifest{
		Schema:   update.SchemaVersion,
		Target:   testTarget(),
		Channel:  DefaultChannel,
		Version:  version,
		Sequence: seq,
		Notes:    "- Faster",
		NotesByLang: map[string]string{
			"ja": "- 高速化",
		},
		Date: "2026-09-27T10:00:00Z",
		Artifact: update.Artifact{
			URL:       srv.URL + "/app.tar.zst",
			Size:      int64(archive.Len()),
			SHA256:    hex.EncodeToString(sum[:]),
			Signature: update.SignArtifact(priv, sum[:]),
		},
	}
	mux.HandleFunc("/app.tar.zst", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "app.tar.zst", time.Time{}, bytes.NewReader(archive.Bytes()))
	})
	if deltaFrom != "" {
		old, _ := installedApp(t)
		var delta bytes.Buffer
		if runtime.GOOS == "darwin" {
			if err := update.WriteDelta(&delta, deltaFrom, version, old, filepath.Join(src, entries[0]), nil); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := update.WriteDelta(&delta, deltaFrom, version, old, src, entries); err != nil {
				t.Fatal(err)
			}
		}
		dSum := sha256.Sum256(delta.Bytes())
		m.Deltas = []update.Delta{{
			From:      deltaFrom,
			URL:       srv.URL + "/app.delta",
			Size:      int64(delta.Len()),
			SHA256:    hex.EncodeToString(dSum[:]),
			Signature: update.SignArtifact(priv, dSum[:]),
		}}
		mux.HandleFunc("/app.delta", func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "app.delta", time.Time{}, bytes.NewReader(delta.Bytes()))
		})
	}
	signed, err := update.SignManifest([]ed25519.PrivateKey{priv}, &m)
	if err != nil {
		t.Fatal(err)
	}
	mux.HandleFunc("/update.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(signed)
	})
	return srv, base64.StdEncoding.EncodeToString(pub), priv, m, func(path string) int {
		mu.Lock()
		defer mu.Unlock()
		return counts[path]
	}
}

// startDummyProcess starts a short-lived /bin/sleep process on macOS so tests
// can verify the post-exit swapper waits for PID exit before swapping.
func startDummyProcess(t *testing.T, c *Client) (killAndWait func()) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return func() {}
	}
	app := exec.Command("/bin/sleep", "60")
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	c.pidOverride.Store(int64(app.Process.Pid))
	t.Cleanup(func() {
		c.pidOverride.Store(0)
		_ = app.Process.Kill()
		_ = app.Wait()
	})
	return func() {
		t.Helper()
		_ = app.Process.Kill()
		_ = app.Wait()
		c.pendingMu.Lock()
		sw := c.lastSwapper
		c.lastSwapper = nil
		c.pendingMu.Unlock()
		if sw == nil || sw.cmd == nil {
			t.Fatal("expected swapper command to have been spawned")
		}
		if err := sw.cmd.Wait(); err != nil {
			t.Fatalf("swapper failed: %v", err)
		}
	}
}

func TestCheckAndInstall(t *testing.T) {
	ctx := t.Context()
	srv, key, _, m, _ := updateServer(t, "1.2.0", "v2", "", 100)

	unconfigured := New(Options{})
	if unconfigured.Availability() != UnavailableUnconfigured || unconfigured.Enabled() {
		t.Fatalf("unconfigured availability = %v", unconfigured.Availability())
	}
	if _, err := unconfigured.Check(ctx, CheckOptions{}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("unconfigured Check = %v, want ErrDisabled", err)
	}

	target, mainPath := installedApp(t)
	c := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.1.9",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	if c.Availability() != Available || !c.Enabled() {
		t.Fatalf("availability = %v, want Available", c.Availability())
	}

	up, err := c.Check(ctx, CheckOptions{})
	if err != nil || up == nil || up.Version != "1.2.0" || up.Sequence != 100 || up.Notes != "- Faster" || up.Date.Year() != 2026 {
		t.Fatalf("Check = %+v, %v", up, err)
	}
	if got := up.NotesFor("ja"); got != "- 高速化" {
		t.Errorf("NotesFor(ja) = %q, want - 高速化", got)
	}
	if len(up.Sources) != 1 || up.Sources[0] != srv.URL+"/app.tar.zst" {
		t.Errorf("Sources = %v", up.Sources)
	}

	// Up-to-date and prerelease version checks.
	for _, current := range []string{"1.2.0", "1.10.0", "1.3.0-beta.1"} {
		c2 := New(Options{
			Feed:           srv.URL + "/update.json",
			PublicKeys:     key,
			Target:         testTarget(),
			CurrentVersion: current,
			CacheDir:       t.TempDir(),
			InstallTarget:  target,
		})
		if got, err := c2.Check(ctx, CheckOptions{}); got != nil || err != nil {
			t.Errorf("Check from %s = %+v, %v", current, got, err)
		}
	}
	cRC := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.2.0-rc.1",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	if got, err := cRC.Check(ctx, CheckOptions{}); err != nil || got == nil || got.Version != "1.2.0" {
		t.Errorf("Check from 1.2.0-rc.1 = %+v, %v", got, err)
	}

	// Plain non-loopback HTTP feed is rejected.
	cHTTP := New(Options{
		Feed:           "http://example.com/update.json",
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	if _, err := cHTTP.Check(ctx, CheckOptions{}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Errorf("plain HTTP check = %v, want HTTPS error", err)
	}

	// Wrong public key is rejected.
	otherPub, _, _ := ed25519.GenerateKey(nil)
	cWrongKey := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     base64.StdEncoding.EncodeToString(otherPub),
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	if _, err := cWrongKey.Check(ctx, CheckOptions{}); err == nil {
		t.Error("manifest verified under wrong key")
	}

	// Install & verify lazy macOS staging (or immediate swap on Linux/Windows).
	quit := startDummyProcess(t, c)
	var progress [2]int64
	if err := up.Install(ctx, func(n, total int64) { progress = [2]int64{n, total} }); err != nil {
		t.Fatal(err)
	}
	if progress != [2]int64{m.Artifact.Size, m.Artifact.Size} {
		t.Errorf("progress = %v, want %d", progress, m.Artifact.Size)
	}
	if runtime.GOOS == "darwin" {
		if !c.HasPending() {
			t.Fatal("expected HasPending() == true after macOS Install")
		}
		c.pendingMu.Lock()
		spawned := c.lastSwapper != nil
		c.pendingMu.Unlock()
		if spawned {
			t.Fatal("macOS Install spawned swapper eagerly; expected lazy swap on quit/relaunch")
		}
		// Trigger quit swapper and wait for dummy process exit.
		c.ApplyPendingOnQuit()
		if c.HasPending() {
			t.Fatal("expected HasPending() == false after ApplyPendingOnQuit")
		}
	}
	quit()

	if b, _ := os.ReadFile(mainPath); string(b) != "v2" {
		t.Errorf("after update main = %q, want v2", b)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".*")); runtime.GOOS == "darwin" && len(leftovers) > 0 {
		t.Errorf("left behind: %q", leftovers)
	}

	// Refused tampered digest/size changes nothing.
	target2, mainPath2 := installedApp(t)
	cBad := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.1.9",
		CacheDir:       t.TempDir(),
		InstallTarget:  target2,
	})
	bad := up.manifest
	bad.Artifact.SHA256 = strings.Repeat("0", 64)
	if err := cBad.installUpdate(ctx, cBad.httpGetRange, bad, up.keyring, up.current, target2, nil); err == nil {
		t.Errorf("bad sha256 succeeded")
	}
	short := up.manifest
	short.Artifact.Size++
	if err := cBad.installUpdate(ctx, cBad.httpGetRange, short, up.keyring, up.current, target2, nil); err == nil {
		t.Errorf("wrong size succeeded")
	}
	if b, _ := os.ReadFile(mainPath2); string(b) != "v1" {
		t.Errorf("refused update modified main to %q", b)
	}
}

func TestPersistentETagAndColdLaunch304(t *testing.T) {
	pub1, _, _ := ed25519.GenerateKey(nil)
	pub2, priv2, _ := ed25519.GenerateKey(nil)
	m := update.Manifest{
		Schema:   update.SchemaVersion,
		Target:   testTarget(),
		Channel:  DefaultChannel,
		Version:  "2.0.0",
		Sequence: 42,
		Artifact: update.Artifact{
			URL:    "https://dl.example.com/2.0.0/app.tar.zst",
			Size:   10,
			SHA256: strings.Repeat("a", 64),
		},
	}
	signed, err := update.SignManifest([]ed25519.PrivateKey{priv2}, &m)
	if err != nil {
		t.Fatal(err)
	}
	ringRaw := update.EncodeKeyring([]ed25519.PublicKey{pub1, pub2})

	var calls, hits304 atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("If-None-Match") == `"v2-etag"` {
			hits304.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v2-etag"`)
		_, _ = w.Write(signed)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	target, _ := installedApp(t)

	// Launch 1: fetches 200 and writes state.json.
	c1 := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     ringRaw,
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       cacheDir,
		InstallTarget:  target,
	})
	up1, err := c1.Check(t.Context(), CheckOptions{Locale: "en"})
	if err != nil || up1 == nil || up1.Version != "2.0.0" || up1.Sequence != 42 {
		t.Fatalf("first check = %+v, %v", up1, err)
	}

	// Verify state.json was persisted on disk.
	stateFile := filepath.Join(cacheDir, "updates", "state.json")
	if _, err := os.Stat(stateFile); err != nil {
		t.Fatalf("expected persisted state.json at %s: %v", stateFile, err)
	}

	// Launch 2 (fresh Client sharing CacheDir): gets 304 Not Modified from cold start!
	c2 := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     ringRaw,
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       cacheDir,
		InstallTarget:  target,
	})
	up2, err := c2.Check(t.Context(), CheckOptions{Locale: "en"})
	if err != nil || up2 == nil || up2.Version != "2.0.0" || up2.Sequence != 42 {
		t.Fatalf("cold-launch 304 check = %+v, %v", up2, err)
	}

	// Launch 3 (up-to-date client): also gets 304 Not Modified and returns (nil, nil).
	c3 := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     ringRaw,
		Target:         testTarget(),
		CurrentVersion: "2.0.0",
		CacheDir:       cacheDir,
		InstallTarget:  target,
	})
	if up3, err := c3.Check(t.Context(), CheckOptions{}); err != nil || up3 != nil {
		t.Fatalf("up-to-date 304 check = %+v, %v", up3, err)
	}

	if calls.Load() != 3 || hits304.Load() != 2 {
		t.Errorf("calls=%d hits304=%d, want 3 and 2", calls.Load(), hits304.Load())
	}
}

func TestAntiRollbackSequence(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	keyRaw := base64.StdEncoding.EncodeToString(pub)

	makeSigned := func(ver string, seq uint64) []byte {
		m := update.Manifest{
			Schema:   update.SchemaVersion,
			Target:   testTarget(),
			Channel:  DefaultChannel,
			Version:  ver,
			Sequence: seq,
			Artifact: update.Artifact{
				URL:    "https://dl.example.com/" + ver + "/app.tar.zst",
				Size:   10,
				SHA256: strings.Repeat("b", 64),
			},
		}
		b, err := update.SignManifest([]ed25519.PrivateKey{priv}, &m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var mu sync.Mutex
	var currentPayload []byte
	var currentETag string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		p, etag := currentPayload, currentETag
		mu.Unlock()
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		_, _ = w.Write(p)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	target, _ := installedApp(t)
	newClient := func(curVer string) *Client {
		return New(Options{
			Feed:           srv.URL + "/update.json",
			PublicKeys:     keyRaw,
			Target:         testTarget(),
			CurrentVersion: curVer,
			CacheDir:       cacheDir,
			InstallTarget:  target,
		})
	}

	// 1. Observe Sequence 200.
	mu.Lock()
	currentPayload = makeSigned("2.1.0", 200)
	currentETag = `"seq-200"`
	mu.Unlock()
	up, err := newClient("2.0.0").Check(t.Context(), CheckOptions{})
	if err != nil || up == nil || up.Version != "2.1.0" || up.Sequence != 200 {
		t.Fatalf("seq 200 check = %+v, %v", up, err)
	}

	// 2. Compromised CDN replays older signed manifest with Sequence 199 (fresh Client!).
	mu.Lock()
	currentPayload = makeSigned("2.0.5", 199)
	currentETag = `"seq-199"`
	mu.Unlock()
	if _, err := newClient("2.0.0").Check(t.Context(), CheckOptions{}); !errors.Is(err, ErrRollback) {
		t.Fatalf("expected ErrRollback for seq 199 < 200, got %v", err)
	}

	// 3. Compromised CDN replays legacy unsequenced manifest (Sequence 0) after Sequence 200.
	mu.Lock()
	currentPayload = makeSigned("2.0.5", 0)
	currentETag = `"seq-0"`
	mu.Unlock()
	if _, err := newClient("2.0.0").Check(t.Context(), CheckOptions{}); !errors.Is(err, ErrRollback) {
		t.Fatalf("expected ErrRollback for seq 0 < 200, got %v", err)
	}

	// 4. Newer Sequence 201 succeeds and advances high-water mark.
	mu.Lock()
	currentPayload = makeSigned("2.2.0", 201)
	currentETag = `"seq-201"`
	mu.Unlock()
	up, err = newClient("2.0.0").Check(t.Context(), CheckOptions{})
	if err != nil || up == nil || up.Version != "2.2.0" || up.Sequence != 201 {
		t.Fatalf("seq 201 check = %+v, %v", up, err)
	}

	// 5. Legacy feed omitting Sequence (0) works cleanly when no non-zero sequence has been seen.
	legacyCache := t.TempDir()
	mu.Lock()
	currentPayload = makeSigned("1.1.0", 0)
	currentETag = `"legacy-1"`
	mu.Unlock()
	cLegacy := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     keyRaw,
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       legacyCache,
		InstallTarget:  target,
	})
	if up, err := cLegacy.Check(t.Context(), CheckOptions{}); err != nil || up == nil || up.Version != "1.1.0" {
		t.Fatalf("legacy seq=0 check 1 = %+v, %v", up, err)
	}
	mu.Lock()
	currentPayload = makeSigned("1.2.0", 0)
	currentETag = `"legacy-2"`
	mu.Unlock()
	if up, err := cLegacy.Check(t.Context(), CheckOptions{}); err != nil || up == nil || up.Version != "1.2.0" {
		t.Fatalf("legacy seq=0 check 2 = %+v, %v", up, err)
	}
}

func TestMultiMirrorAndRangeResume(t *testing.T) {
	oldWait := mirrorRetryWait
	mirrorRetryWait = func(context.Context, time.Duration) bool { return true }
	t.Cleanup(func() { mirrorRetryWait = oldWait })

	payload := bytes.Repeat([]byte("etch-mirror-data-"), 4096)
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var m1Count, m2Count atomic.Int32
	var m2RangeHeader string
	m1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m1Count.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload[:10_000])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer m1.Close()

	m2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m2Count.Add(1)
		if rng := r.Header.Get("Range"); rng != "" {
			m2RangeHeader = rng
		}
		http.ServeContent(w, r, "app.tar.zst", time.Time{}, bytes.NewReader(payload))
	}))
	defer m2.Close()

	pub, priv, _ := ed25519.GenerateKey(nil)
	ring, _ := update.ParseKeyring(base64.StdEncoding.EncodeToString(pub))
	sig := update.SignArtifact(priv, sum[:])
	dst := filepath.Join(t.TempDir(), "downloaded.tar.zst")

	c := New(Options{CacheDir: t.TempDir()})
	var last [2]int64
	err := c.downloadMirrors(t.Context(), c.httpGetRange, []string{m1.URL + "/a.tar.zst", m2.URL + "/a.tar.zst"},
		int64(len(payload)), hexSum, sig, ring, testTarget(), dst, func(d, total int64) { last = [2]int64{d, total} })
	if err != nil {
		t.Fatal(err)
	}
	if m1Count.Load() != 1 || m2Count.Load() != 1 {
		t.Fatalf("mirror counts m1=%d m2=%d", m1Count.Load(), m2Count.Load())
	}
	if m2RangeHeader != "bytes=10000-" {
		t.Errorf("mirror 2 Range = %q, want bytes=10000-", m2RangeHeader)
	}
	if last != [2]int64{int64(len(payload)), int64(len(payload))} {
		t.Errorf("progress = %v", last)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, payload) {
		t.Error("resumed content mismatch")
	}
}

func TestDeltaApplyAndCorruptDeltaFallback(t *testing.T) {
	ctx := t.Context()
	srv, key, _, m, requests := updateServer(t, "1.2.0", "v2, a bigger version", "1.1.9", 5)

	install := func(current string, corrupt bool) (progress [][2]int64) {
		t.Helper()
		target, mainPath := installedApp(t)
		if corrupt {
			_ = os.WriteFile(filepath.Join(target, "code"), newCode[:1000], 0o644)
		}
		c := New(Options{
			Feed:           srv.URL + "/update.json",
			PublicKeys:     key,
			Target:         testTarget(),
			CurrentVersion: current,
			CacheDir:       t.TempDir(),
			InstallTarget:  target,
		})
		up, err := c.Check(ctx, CheckOptions{})
		if err != nil || up == nil {
			t.Fatalf("Check(%s) = %+v, %v", current, up, err)
		}
		quit := startDummyProcess(t, c)
		if err := up.Install(ctx, func(n, total int64) { progress = append(progress, [2]int64{n, total}) }); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "darwin" {
			c.ApplyPendingOnQuit()
		}
		quit()
		if b, _ := os.ReadFile(mainPath); string(b) != "v2, a bigger version" {
			t.Errorf("after update main = %q", b)
		}
		if b, _ := os.ReadFile(filepath.Join(target, "resource")); string(b) != "unchanged" {
			t.Errorf("after update resource = %q", b)
		}
		if b, _ := os.ReadFile(filepath.Join(target, "code")); !bytes.Equal(b, newCode) {
			t.Error("after update code does not match newCode")
		}
		return progress
	}

	delta := m.Deltas[0]
	if delta.Size > m.Artifact.Size/10 {
		t.Errorf("delta size %d too large vs archive %d", delta.Size, m.Artifact.Size)
	}

	// 1. Clean delta update: downloads only .delta, never .tar.zst.
	if progress := install("1.1.9", false); progress[len(progress)-1] != [2]int64{delta.Size, delta.Size} {
		t.Errorf("delta progress = %v, want %d", progress, delta.Size)
	}
	if requests("/app.delta") != 1 || requests("/app.tar.zst") != 0 {
		t.Errorf("requests: delta=%d archive=%d, want 1 and 0", requests("/app.delta"), requests("/app.tar.zst"))
	}

	// 2. Corrupted installed file: delta fails verification and falls back to full .tar.zst.
	if progress := install("1.1.9", true); progress[len(progress)-1] != [2]int64{m.Artifact.Size, m.Artifact.Size} {
		t.Errorf("fallback progress = %v, want %d", progress, m.Artifact.Size)
	}
	if requests("/app.delta") != 2 || requests("/app.tar.zst") != 1 {
		t.Errorf("requests: delta=%d archive=%d, want 2 and 1", requests("/app.delta"), requests("/app.tar.zst"))
	}

	// 3. Version with no matching delta goes straight to full .tar.zst.
	install("1.1.8", false)
	if requests("/app.delta") != 2 || requests("/app.tar.zst") != 2 {
		t.Errorf("requests: delta=%d archive=%d, want 2 and 2", requests("/app.delta"), requests("/app.tar.zst"))
	}
}

func TestLazyMacOSSwapAndNoIdleHelper(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("lazy macOS bundle swap only applies on darwin")
	}
	ctx := t.Context()
	srv, key, _, _, _ := updateServer(t, "1.2.0", "v2", "", 10)
	target, mainPath := installedApp(t)
	c := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.1.9",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	up, err := c.Check(ctx, CheckOptions{})
	if err != nil || up == nil {
		t.Fatalf("Check = %+v, %v", up, err)
	}
	quit := startDummyProcess(t, c)

	// Install stages the bundle with ZERO helper processes spawned.
	if err := up.Install(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !c.HasPending() {
		t.Fatal("expected HasPending() == true")
	}
	c.pendingMu.Lock()
	stagedWork := c.pending.work
	helperBeforeQuit := c.lastSwapper
	c.pendingMu.Unlock()
	if helperBeforeQuit != nil {
		t.Fatal("expected zero swapper process spawned before quit/relaunch")
	}
	if _, err := os.Stat(filepath.Join(stagedWork, ".pending")); err != nil {
		t.Fatalf("expected .pending marker in %s: %v", stagedWork, err)
	}

	// Wait briefly and verify target is still v1 (untouched while running).
	time.Sleep(150 * time.Millisecond)
	if b, _ := os.ReadFile(mainPath); string(b) != "v1" {
		t.Fatalf("while app is running main = %q, want v1", b)
	}

	// A second Install replaces the pending staging dir cleanly (removing old work).
	if err := up.Install(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stagedWork); !os.IsNotExist(err) {
		t.Fatalf("expected previous staging dir %s to be cleaned up", stagedWork)
	}
	c.pendingMu.Lock()
	helperBeforeQuit = c.lastSwapper
	c.pendingMu.Unlock()
	if helperBeforeQuit != nil {
		t.Fatal("second Install spawned swapper eagerly")
	}

	// Now trigger ApplyPendingOnQuit: spawns swapper, still waits for PID exit!
	c.ApplyPendingOnQuit()
	if c.HasPending() {
		t.Fatal("expected HasPending() == false after ApplyPendingOnQuit")
	}
	time.Sleep(150 * time.Millisecond)
	if b, _ := os.ReadFile(mainPath); string(b) != "v1" {
		t.Fatalf("while app PID is still alive main = %q, want v1", b)
	}

	// Kill dummy PID -> swapper swaps bundle and removes staging work dir!
	quit()
	if b, _ := os.ReadFile(mainPath); string(b) != "v2" {
		t.Fatalf("after exit main = %q, want v2", b)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".*")); len(leftovers) > 0 {
		t.Errorf("staging leftovers remained: %q", leftovers)
	}
}

func TestRelaunchScriptEscapingAndSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell swapper is macOS/POSIX")
	}
	args := []string{"--reason", "it's an update", "a b", `$HOME "quoted" \ back`, "line\nbreak", ""}
	dir := t.TempDir()
	target := filepath.Join(dir, "A.app")
	bundle := filepath.Join(dir, "new", "A.app")
	work := filepath.Join(dir, "work")
	for _, d := range []string{target, bundle, work} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(target, "ver"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(bundle, "ver"), []byte("v2"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "relaunch"), []byte(setArgs(openArgs(target, args))), 0o644)

	exited := exec.Command("/bin/sh", "-c", "exit 0")
	_ = exited.Run()
	script := strings.Replace(installAfterExit, "exec /usr/bin/open", `printf '%s\0'`, 1)
	out, err := exec.Command("/bin/sh", "-c", script, "app-update", strconv.Itoa(exited.Process.Pid), target, bundle, work, "").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(string(out), "\x00")
	if want := openArgs(target, args); !slices.Equal(got[:len(got)-1], want) {
		t.Errorf("relaunch args = %q, want %q", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "ver")); string(b) != "v2" {
		t.Errorf("swapped bundle ver = %q, want v2", b)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Error("work dir left behind")
	}
}

func TestAvailabilityAndInstallMarkerGuard(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	keyRaw := base64.StdEncoding.EncodeToString(pub)

	// Dev mode.
	cDev := New(Options{Feed: "https://example.com", PublicKeys: keyRaw, IsDev: true, InstallTarget: t.TempDir()})
	if got := cDev.Availability(); got != UnavailableDev {
		t.Errorf("dev availability = %v, want UnavailableDev", got)
	}

	// Unconfigured / bad key.
	cBadKey := New(Options{Feed: "https://example.com", PublicKeys: "not-a-key", InstallTarget: t.TempDir()})
	if got := cBadKey.Availability(); got != UnavailableUnconfigured {
		t.Errorf("bad key availability = %v, want UnavailableUnconfigured", got)
	}

	// macOS translocated & non-bundle.
	if got := availabilityFor("darwin", "/private/var/folders/x/AppTranslocation/ABC/d/App.app/Contents/MacOS/App", ""); got != UnavailableTranslocated {
		t.Errorf("translocated = %v, want UnavailableTranslocated", got)
	}
	if got := availabilityFor("darwin", filepath.Join(t.TempDir(), "plain-bin"), ""); got != UnavailableNotBundle {
		t.Errorf("non-bundle = %v, want UnavailableNotBundle", got)
	}

	// macOS valid .app bundle in writable dir.
	bundleRoot := t.TempDir()
	macExe := filepath.Join(bundleRoot, "Demo.app", "Contents", "MacOS", "Demo")
	_ = os.MkdirAll(filepath.Dir(macExe), 0o755)
	_ = os.WriteFile(macExe, []byte("bin"), 0o755)
	if got := availabilityFor("darwin", macExe, ""); got != Available {
		t.Errorf("valid macOS bundle = %v, want Available", got)
	}

	// Windows & Linux .app-files install-marker guard.
	for _, goos := range []string{"linux", "windows"} {
		dir := t.TempDir()
		exe := filepath.Join(dir, "app")
		if goos == "windows" {
			exe = filepath.Join(dir, "app.exe")
		}
		_ = os.WriteFile(exe, []byte("bin"), 0o755)

		// Without .app-files -> UnavailableNotInstalled.
		if got := availabilityFor(goos, exe, ""); got != UnavailableNotInstalled {
			t.Errorf("%s without .app-files = %v, want UnavailableNotInstalled", goos, got)
		}

		// With explicit InstallTarget override -> Available even without .app-files.
		if got := availabilityFor(goos, exe, dir); got != Available {
			t.Errorf("%s with explicit InstallTarget = %v, want Available", goos, got)
		}

		// With .app-files present -> Available.
		if err := update.WriteFileList(dir, []string{filepath.Base(exe)}); err != nil {
			t.Fatal(err)
		}
		if got := availabilityFor(goos, exe, ""); got != Available {
			t.Errorf("%s with .app-files = %v, want Available", goos, got)
		}
	}

	// Linux AppImage guard.
	appDir := t.TempDir()
	appImageExe := filepath.Join(appDir, "usr", "bin", "app")
	_ = os.MkdirAll(filepath.Dir(appImageExe), 0o755)
	_ = os.WriteFile(appImageExe, []byte("bin"), 0o755)
	t.Setenv("APPIMAGE", "/tmp/App.AppImage")
	t.Setenv("APPDIR", appDir)
	if got := availabilityFor("linux", appImageExe, ""); got != UnavailableAppImage {
		t.Errorf("AppImage = %v, want UnavailableAppImage", got)
	}
}

func TestChannelAndSourceConcurrency(t *testing.T) {
	c := New(Options{DefaultChannel: DefaultChannel})
	if c.Channel() != DefaultChannel || c.DefaultChannel() != DefaultChannel {
		t.Fatalf("channel = %q / %q", c.Channel(), c.DefaultChannel())
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			_ = c.Channel()
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 100 {
			if i%2 == 0 {
				c.SetChannel(PrereleaseChannel)
			} else {
				c.SetChannel("nightly")
			}
		}
	}()
	wg.Wait()
	c.SetChannel("")
	if c.Channel() != DefaultChannel {
		t.Errorf("after reset Channel = %q", c.Channel())
	}
}

type customTestSource struct {
	srv     *httptest.Server
	raw     []byte
	queries []ManifestQuery
	opened  []string
}

func (s *customTestSource) Manifest(_ context.Context, q ManifestQuery) (ManifestResult, error) {
	s.queries = append(s.queries, q)
	return ManifestResult{Body: io.NopCloser(bytes.NewReader(s.raw))}, nil
}

func (s *customTestSource) Open(ctx context.Context, u string, offset int64) (io.ReadCloser, bool, error) {
	s.opened = append(s.opened, u)
	name, ok := strings.CutPrefix(u, "service:")
	if !ok {
		return nil, false, fmt.Errorf("%s is not a service URL", u)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.srv.URL+"/"+name, nil)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := s.srv.Client().Do(req)
	if err != nil {
		return nil, false, err
	}
	return resp.Body, resp.StatusCode == http.StatusPartialContent, nil
}

func TestUpdateWarningsOmitCredentials(t *testing.T) {
	var out bytes.Buffer
	logging.SetLogger(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { logging.SetLogger(nil) })
	oldWait := mirrorRetryWait
	mirrorRetryWait = nil
	t.Cleanup(func() { mirrorRetryWait = oldWait })

	srv, key, priv, m, _ := updateServer(t, "1.2.0", "v2", "1.1.9", 5)
	// The custom source returns the full URL in its error for non-service URLs.
	m.Deltas[0].URL = "https://example.com/delta?token=private-download"
	m.Artifact.URL = "service:app.tar.zst"
	raw, err := update.SignManifest([]ed25519.PrivateKey{priv}, &m)
	if err != nil {
		t.Fatal(err)
	}
	target, _ := installedApp(t)
	c := New(Options{
		Source:         &customTestSource{srv: srv, raw: raw},
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.1.9",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	state := `{"entries":{"feed:https://example.com?token=private-feed":{"maxSequence":"invalid"}}}`
	if err := os.WriteFile(c.statePath(), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	up, err := c.Check(t.Context(), CheckOptions{})
	if err != nil || up == nil {
		t.Fatalf("Check: %v, %v", up, err)
	}
	if err := up.Install(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); strings.Contains(s, "private-") || !strings.Contains(s, "byte_offset=") || !strings.Contains(s, "from=1.1.9") {
		t.Errorf("expected state and delta warnings without credentials, got %q", s)
	}
}

func TestCustomSourceAndManualUpdateRequired(t *testing.T) {
	ctx := t.Context()
	srv, key, _, _, _ := updateServer(t, "2.0.0", "v2", "", 7)
	resp, err := srv.Client().Get(srv.URL + "/update.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	ring, _ := update.ParseKeyring(key)
	m, err := update.VerifyManifest(ring, raw)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	m.Artifact.URL = "service:app.tar.zst"
	m.Artifact.Signature = ""
	m.MinVersion = "1.5.0"
	signed, err := update.SignManifest([]ed25519.PrivateKey{priv}, m)
	if err != nil {
		t.Fatal(err)
	}
	src := &customTestSource{srv: srv, raw: signed}
	target, mainPath := installedApp(t)

	// Older than MinVersion -> RequiresManualUpdate and Install returns ErrManualUpdateRequired.
	cOld := New(Options{
		PublicKeys:     base64.StdEncoding.EncodeToString(pub),
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
		Source:         src,
	})
	upOld, err := cOld.Check(ctx, CheckOptions{Channel: PrereleaseChannel, Locale: "en"})
	if err != nil || upOld == nil || !upOld.RequiresManualUpdate {
		t.Fatalf("Check old = %+v, %v", upOld, err)
	}
	if err := upOld.Install(ctx, nil); !errors.Is(err, ErrManualUpdateRequired) {
		t.Fatalf("Install manual required = %v, want ErrManualUpdateRequired", err)
	}

	// Satisfies MinVersion -> custom Source downloads & installs.
	cOK := New(Options{
		PublicKeys:     base64.StdEncoding.EncodeToString(pub),
		Target:         testTarget(),
		CurrentVersion: "1.6.0",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	cOK.SetSource(src)
	upOK, err := cOK.Check(ctx, CheckOptions{Channel: PrereleaseChannel, Locale: "en"})
	if err != nil || upOK == nil || upOK.RequiresManualUpdate {
		t.Fatalf("Check ok = %+v, %v", upOK, err)
	}
	quit := startDummyProcess(t, cOK)
	if err := upOK.Install(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		cOK.ApplyPendingOnQuit()
	}
	quit()
	if b, _ := os.ReadFile(mainPath); string(b) != "v2" {
		t.Errorf("after custom source update main = %q", b)
	}
	if len(src.opened) != 1 || src.opened[0] != "service:app.tar.zst" {
		t.Errorf("opened = %q", src.opened)
	}
}

func TestHTTPRetriesStallAndRedirect(t *testing.T) {
	defer func(r []time.Duration, s time.Duration) {
		httpRetries, httpStallTimeout = r, s
	}(httpRetries, httpStallTimeout)
	httpRetries = []time.Duration{time.Millisecond, time.Millisecond}

	c := New(Options{CacheDir: t.TempDir()})
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/missing":
			tries.Add(1)
			http.NotFound(w, r)
		case r.URL.Path == "/down":
			tries.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.URL.Path == "/downgrade":
			tries.Add(1)
			http.Redirect(w, r, "http://updates.example.invalid/feed.json", http.StatusFound)
		case tries.Add(1) < 3:
			w.WriteHeader(http.StatusGatewayTimeout)
		default:
			_, _ = io.WriteString(w, "ok")
		}
	}))
	defer srv.Close()

	body, err := c.httpGetPlain(t.Context(), srv.URL+"/file")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(body)
	body.Close()
	if string(b) != "ok" || tries.Load() != 3 {
		t.Errorf("read %q in %d tries", b, tries.Load())
	}
	tries.Store(0)
	if _, err := c.httpGetPlain(t.Context(), srv.URL+"/down"); err == nil || !strings.Contains(err.Error(), "503") || tries.Load() != 3 {
		t.Errorf("down: %v in %d tries", err, tries.Load())
	}
	tries.Store(0)
	if _, err := c.httpGetPlain(t.Context(), srv.URL+"/missing"); err == nil || tries.Load() != 1 {
		t.Errorf("missing: %v in %d tries", err, tries.Load())
	}
	tries.Store(0)
	if _, err := c.httpGetPlain(t.Context(), srv.URL+"/downgrade"); !errors.Is(err, errRedirect) || tries.Load() != 1 {
		t.Errorf("downgrade: %v in %d tries", err, tries.Load())
	}

	// Stall detection.
	httpStallTimeout = 80 * time.Millisecond
	block := make(chan struct{})
	stallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "start")
		w.(http.Flusher).Flush()
		<-block
	}))
	defer stallSrv.Close()
	defer close(block)

	sBody, err := c.httpGetPlain(t.Context(), stallSrv.URL+"/stall")
	if err != nil {
		t.Fatal(err)
	}
	defer sBody.Close()
	if _, err := io.ReadAll(sBody); err == nil || !strings.Contains(err.Error(), "stalled") {
		t.Fatalf("stall read = %v, want stalled error", err)
	}
}

func TestDownloadMirrorsTruncated200AndTrickleFailover(t *testing.T) {
	origAttempt, origRetry := httpAttemptTimeout, mirrorRetryWait
	httpAttemptTimeout = 60 * time.Millisecond
	mirrorRetryWait = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }
	defer func() { httpAttemptTimeout, mirrorRetryWait = origAttempt, origRetry }()

	payload := bytes.Repeat([]byte("valid-update-payload-"), 1024)
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	pub, priv, _ := ed25519.GenerateKey(nil)
	ring, _ := update.ParseKeyring(base64.StdEncoding.EncodeToString(pub))
	sig := update.SignArtifact(priv, sum[:])

	mTrunc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>error page</html>"))
	}))
	defer mTrunc.Close()

	mTrickle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		for range 20 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
				_, _ = w.Write([]byte("x"))
				if fl != nil {
					fl.Flush()
				}
			}
		}
	}))
	defer mTrickle.Close()

	mGood := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "app.tar.zst", time.Time{}, bytes.NewReader(payload))
	}))
	defer mGood.Close()

	c := New(Options{CacheDir: t.TempDir()})
	dst1 := filepath.Join(t.TempDir(), "u1.tar.zst")
	if err := c.downloadMirrors(t.Context(), c.httpGetRange, []string{mTrunc.URL + "/a.tar.zst", mGood.URL + "/a.tar.zst"},
		int64(len(payload)), hexSum, sig, ring, testTarget(), dst1, nil); err != nil {
		t.Fatalf("truncated 200 failover: %v", err)
	}
	if got, _ := os.ReadFile(dst1); !bytes.Equal(got, payload) {
		t.Error("dst1 mismatch")
	}

	c2 := New(Options{CacheDir: t.TempDir()})
	dst2 := filepath.Join(t.TempDir(), "u2.tar.zst")
	if err := c2.downloadMirrors(t.Context(), c2.httpGetRange, []string{mTrickle.URL + "/a.tar.zst", mGood.URL + "/a.tar.zst"},
		int64(len(payload)), hexSum, sig, ring, testTarget(), dst2, nil); err != nil {
		t.Fatalf("trickle failover: %v", err)
	}
	if got, _ := os.ReadFile(dst2); !bytes.Equal(got, payload) {
		t.Error("dst2 mismatch")
	}
}

func TestTakeLastInstallErrorAndCleanLeftovers(t *testing.T) {
	cacheDir := t.TempDir()
	c := New(Options{CacheDir: cacheDir})
	if err := c.TakeLastInstallError(); err != nil {
		t.Fatalf("initial error: %v", err)
	}
	p := c.lastInstallErrorPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("could not replace installed app: Operation not permitted\n"), 0o644)
	err := c.TakeLastInstallError()
	if err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("TakeLastInstallError = %v", err)
	}
	if err := c.TakeLastInstallError(); err != nil {
		t.Fatalf("error not cleared: %v", err)
	}

	// workHasLivePID
	liveDir := t.TempDir()
	if workHasLivePID(liveDir) {
		t.Fatal("empty dir reported live PID")
	}
	_ = os.WriteFile(filepath.Join(liveDir, ".active"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	if !workHasLivePID(liveDir) {
		t.Fatal("current PID should be alive")
	}
	_ = os.WriteFile(filepath.Join(liveDir, ".active"), []byte("99999999"), 0o600)
	if workHasLivePID(liveDir) {
		t.Fatal("dead PID should not be alive")
	}

	// CleanLeftovers skips unconfigured clients and cleans expired .part + stale stage dirs on configured ones.
	pub, _, _ := ed25519.GenerateKey(nil)
	targetDir := t.TempDir()
	oldPart := filepath.Join(cacheDir, "updates", "old.part")
	freshPart := filepath.Join(cacheDir, "updates", "fresh.part")
	_ = os.WriteFile(oldPart, []byte("x"), 0o644)
	_ = os.WriteFile(freshPart, []byte("y"), 0o644)
	past := time.Now().Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(oldPart, past, past)

	unconfigured := New(Options{CacheDir: cacheDir, InstallTarget: targetDir})
	unconfigured.CleanLeftovers()
	if _, err := os.Stat(oldPart); err != nil {
		t.Fatalf("unconfigured client removed .part file: %v", err)
	}

	configured := New(Options{
		Feed:          "https://example.com/update.json",
		PublicKeys:    base64.StdEncoding.EncodeToString(pub),
		CacheDir:      cacheDir,
		InstallTarget: targetDir,
	})
	configured.CleanLeftovers()
	if _, err := os.Stat(oldPart); !os.IsNotExist(err) {
		t.Errorf("expired .part was not removed")
	}
	if _, err := os.Stat(freshPart); err != nil {
		t.Errorf("fresh .part was removed")
	}
}

func TestIsUpdateLeftover(t *testing.T) {
	for name, want := range map[string]bool{
		".app.exe.old-1234":  true,
		".lib.so.old-7":      true,
		".app.exe.old-42":    false,
		".notes.old-backup":  false,
		".notes.old-12a":     false,
		".notes.old-":        false,
		".notes.old":         false,
		"notes.old-1234":     false,
		"..old-1234":         false,
		".old-1234":          false,
		".x.old-12345678901": false,
	} {
		if got := isUpdateLeftover(name, 42); got != want {
			t.Errorf("isUpdateLeftover(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestStalledBodyShortTimeout(t *testing.T) {
	defer func(d time.Duration) { httpStallTimeout = d }(httpStallTimeout)
	httpStallTimeout = time.Nanosecond
	for range 100 {
		ctx, cancel := context.WithCancel(t.Context())
		body := newStalledBody(io.NopCloser(strings.NewReader("")), cancel)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("stalled body did not cancel context")
		}
		_ = body.Close()
		if !body.stalled.Load() {
			t.Fatal("stalled body did not report stall")
		}
	}
}

func TestConcurrentCheckRaceSafety(t *testing.T) {
	srv, key, _, _, _ := updateServer(t, "2.0.0", "v2", "", 50)
	target, _ := installedApp(t)
	c := New(Options{
		Feed:           srv.URL + "/update.json",
		PublicKeys:     key,
		Target:         testTarget(),
		CurrentVersion: "1.0.0",
		CacheDir:       t.TempDir(),
		InstallTarget:  target,
	})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			up, err := c.Check(t.Context(), CheckOptions{})
			if err != nil {
				errs <- err
				return
			}
			if up == nil || up.Version != "2.0.0" {
				errs <- fmt.Errorf("unexpected update: %+v", up)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestWorkPattern(t *testing.T) {
	roots := []string{string(filepath.Separator), "."}
	if runtime.GOOS == "windows" {
		roots = append(roots, `D:\`, `\\server\share\`)
	}
	for _, target := range roots {
		pattern := workPattern(target)
		if strings.ContainsFunc(pattern, func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) }) {
			t.Errorf("workPattern(%q) = %q contains path separator", target, pattern)
		}
	}
	if got, want := workPattern(filepath.Join(t.TempDir(), "MyApp")), ".MyApp.update-"; got != want {
		t.Errorf("workPattern = %q, want %q", got, want)
	}
}

func TestDefaultClientHostHooks(t *testing.T) {
	c := Default()
	if c == nil {
		t.Fatal("Default() returned nil")
	}
	if c != Default() {
		t.Fatal("Default() did not return singleton")
	}
	if c.Availability() != UnavailableUnconfigured {
		t.Errorf("Default().Availability() = %v, want UnavailableUnconfigured", c.Availability())
	}
	if c.HasPending() {
		t.Error("expected no pending update on fresh Default()")
	}
	if c.ApplyPendingOnRelaunch(nil) {
		t.Error("expected ApplyPendingOnRelaunch == false when nothing pending")
	}
	c.ApplyPendingOnQuit()
}

func TestDownloadMirrorsRecoversFromHTTP416(t *testing.T) {
	oldWait := mirrorRetryWait
	mirrorRetryWait = func(context.Context, time.Duration) bool { return true }
	t.Cleanup(func() { mirrorRetryWait = oldWait })

	payload := bytes.Repeat([]byte("range-416-recovery-"), 1024)
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	pub, priv, _ := ed25519.GenerateKey(nil)
	ring, _ := update.ParseKeyring(base64.StdEncoding.EncodeToString(pub))
	sig := update.SignArtifact(priv, sum[:])

	var sawRange, sawClean atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			sawRange.Add(1)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		sawClean.Add(1)
		http.ServeContent(w, r, "app.tar.zst", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	c := New(Options{CacheDir: cacheDir})
	// Pre-seed a stale partial file so the first request sends Range and gets 416.
	partPath := filepath.Join(c.cacheDir(), fmt.Sprintf("%s-%s.part", testTarget(), hexSum[:16]))
	if err := os.WriteFile(partPath, []byte("stale-partial-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Also verify httpGetRange directly wraps errRangeNotSatisfiable on 416.
	if _, _, err := c.httpGetRange(t.Context(), srv.URL+"/a.tar.zst", 19); !errors.Is(err, errRangeNotSatisfiable) {
		t.Fatalf("httpGetRange on 416 = %v, want errRangeNotSatisfiable", err)
	}
	sawRange.Store(0)

	dst := filepath.Join(t.TempDir(), "recovered.tar.zst")
	if err := c.downloadMirrors(t.Context(), c.httpGetRange, []string{srv.URL + "/a.tar.zst"},
		int64(len(payload)), hexSum, sig, ring, testTarget(), dst, nil); err != nil {
		t.Fatalf("downloadMirrors 416 recovery failed: %v", err)
	}
	if sawRange.Load() != 1 || sawClean.Load() != 1 {
		t.Errorf("sawRange=%d sawClean=%d, want 1 and 1", sawRange.Load(), sawClean.Load())
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, payload) {
		t.Error("recovered payload mismatch")
	}
}

func TestManifestChannelValidation(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	keyRaw := base64.StdEncoding.EncodeToString(pub)

	makeSigned := func(ch, ver string, seq uint64) []byte {
		m := update.Manifest{
			Schema:   update.SchemaVersion,
			Target:   testTarget(),
			Channel:  ch,
			Version:  ver,
			Sequence: seq,
			Artifact: update.Artifact{
				URL:    "https://dl.example.com/" + ver + "/app.tar.zst",
				Size:   10,
				SHA256: strings.Repeat("c", 64),
			},
		}
		b, err := update.SignManifest([]ed25519.PrivateKey{priv}, &m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var mu sync.Mutex
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		p := body
		mu.Unlock()
		_, _ = w.Write(p)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	target, _ := installedApp(t)
	newClient := func(ch string) *Client {
		return New(Options{
			Feed:           srv.URL + "/update.json",
			PublicKeys:     keyRaw,
			Target:         testTarget(),
			DefaultChannel: ch,
			CurrentVersion: "1.0.0",
			CacheDir:       cacheDir,
			InstallTarget:  target,
		})
	}

	// 1. Replaying a validly signed prerelease manifest (Sequence 999) onto release is rejected.
	mu.Lock()
	body = makeSigned(PrereleaseChannel, "2.0.0-alpha.1", 999)
	mu.Unlock()
	if _, err := newClient(DefaultChannel).Check(t.Context(), CheckOptions{}); err == nil || !strings.Contains(err.Error(), "channel") {
		t.Fatalf("expected channel mismatch error, got %v", err)
	}

	// 2. Rejected prerelease manifest must NOT have poisoned release's MaxSequence.
	mu.Lock()
	body = makeSigned(DefaultChannel, "1.1.0", 10)
	mu.Unlock()
	if up, err := newClient(DefaultChannel).Check(t.Context(), CheckOptions{}); err != nil || up == nil || up.Version != "1.1.0" {
		t.Fatalf("release check after rejected prerelease = %+v, %v", up, err)
	}

	// 3. Prerelease client accepts a release manifest (promotion to stable).
	mu.Lock()
	body = makeSigned(DefaultChannel, "1.2.0", 20)
	mu.Unlock()
	if up, err := newClient(PrereleaseChannel).Check(t.Context(), CheckOptions{}); err != nil || up == nil || up.Version != "1.2.0" {
		t.Fatalf("prerelease->release promotion = %+v, %v", up, err)
	}

	// 4. Prerelease client rejects unrelated channel (e.g. nightly).
	mu.Lock()
	body = makeSigned("nightly", "1.3.0-nightly.1", 30)
	mu.Unlock()
	if _, err := newClient(PrereleaseChannel).Check(t.Context(), CheckOptions{}); err == nil || !strings.Contains(err.Error(), "channel") {
		t.Fatalf("expected channel mismatch for nightly on prerelease, got %v", err)
	}
}

func TestCheckRedirectPolicy(t *testing.T) {
	req := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	remoteVia := []*http.Request{req("https://updates.example.com/feed.json")}
	loopVia := []*http.Request{req("http://127.0.0.1:8080/feed.json")}

	if err := checkRedirect(req("https://cdn.example.com/feed.json"), remoteVia); err != nil {
		t.Errorf("HTTPS->HTTPS: %v", err)
	}
	if err := checkRedirect(req("http://cdn.example.com/feed.json"), remoteVia); !errors.Is(err, errRedirect) {
		t.Errorf("HTTPS->HTTP remote: %v, want errRedirect", err)
	}
	if err := checkRedirect(req("http://127.0.0.1:9000/feed.json"), remoteVia); !errors.Is(err, errRedirect) {
		t.Errorf("HTTPS remote->HTTP loopback: %v, want errRedirect", err)
	}
	if err := checkRedirect(req("http://LOCALHOST:9000/feed.json"), remoteVia); !errors.Is(err, errRedirect) {
		t.Errorf("HTTPS remote->HTTP LOCALHOST: %v, want errRedirect", err)
	}
	if err := checkRedirect(req("http://LOCALHOST:9000/feed.json"), loopVia); err != nil {
		t.Errorf("HTTP loopback->HTTP LOCALHOST: %v", err)
	}
	if err := checkRedirect(req("http://cdn.example.com/feed.json"), loopVia); !errors.Is(err, errRedirect) {
		t.Errorf("HTTP loopback->HTTP remote: %v, want errRedirect", err)
	}
	if !isLoopback("LOCALHOST") || !isLoopback("127.0.0.1") || !isLoopback("::1") || isLoopback("example.com") {
		t.Errorf("unexpected isLoopback results")
	}
}

func TestAvailabilityForNonDarwinWritableTargetUnderReadOnlyParent(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires POSIX non-root directory permissions")
	}
	parent := t.TempDir()
	target := filepath.Join(parent, "app")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(target, "myapp")
	if err := os.WriteFile(exe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := update.WriteFileList(target, []string{"myapp"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	for _, goos := range []string{"linux", "windows"} {
		if got := availabilityFor(goos, exe, ""); got != Available {
			t.Errorf("availabilityFor(%s) with read-only parent = %v, want Available", goos, got)
		}
		if got := availabilityFor(goos, exe, target); got != Available {
			t.Errorf("availabilityFor(%s, explicitTarget) with read-only parent = %v, want Available", goos, got)
		}
		if got := workDirParent(goos, target); got != target {
			t.Errorf("workDirParent(%s) = %q, want %q", goos, got, target)
		}
	}
	if got := workDirParent("darwin", target); got != parent {
		t.Errorf("workDirParent(darwin) = %q, want %q", got, parent)
	}
}

func TestCleanLeftoversRemovesStaleStageDir(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	cacheDir := t.TempDir()
	target := t.TempDir()
	stale := filepath.Join(workDirParent(runtime.GOOS, target), workPattern(target)+"stale")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	c := New(Options{
		Feed:          "https://example.com/update.json",
		PublicKeys:    base64.StdEncoding.EncodeToString(pub),
		CacheDir:      cacheDir,
		InstallTarget: target,
	})
	c.CleanLeftovers()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale stage dir %s was not removed (err=%v)", stale, err)
	}
}

func TestApplyPendingOnRelaunchRemovesWorkOnError(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin pending bundle path")
	}
	work := t.TempDir()
	// Make relaunch a directory so os.WriteFile fails.
	if err := os.Mkdir(filepath.Join(work, "relaunch"), 0o755); err != nil {
		t.Fatal(err)
	}
	errFile := filepath.Join(t.TempDir(), "last-err.txt")
	c := New(Options{CacheDir: t.TempDir()})
	c.pending = &stagedUpdate{
		work:    work,
		target:  filepath.Join(t.TempDir(), "App.app"),
		errFile: errFile,
	}
	if c.ApplyPendingOnRelaunch(nil) {
		t.Fatal("expected ApplyPendingOnRelaunch to return false on write error")
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("expected p.work %s to be removed on error, stat err = %v", work, err)
	}
	if b, err := os.ReadFile(errFile); err != nil || !strings.Contains(string(b), "relaunch") {
		t.Fatalf("expected recorded install error, got %q, %v", b, err)
	}
}

func TestStateCorruptAndPersistError(t *testing.T) {
	cacheDir := t.TempDir()
	stateFile := filepath.Join(cacheDir, "updates", "state.json")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := New(Options{CacheDir: cacheDir})
	if _, ok := c.getStateEntry("k"); ok {
		t.Fatal("expected empty state after corrupt state.json")
	}

	// Point CacheDir at a regular file so MkdirAll fails deterministically.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c2 := New(Options{CacheDir: blocker})
	if err := c2.checkAndRecordState("k", 5, "", nil, false); err == nil {
		t.Fatal("expected checkAndRecordState to return error when saveStateLocked fails")
	}
}

type customRoundTripper struct{ base http.RoundTripper }

func (c *customRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return c.base.RoundTrip(r)
}

func TestSYS06ConcurrentInstallSerializationAndCancel(t *testing.T) {
	c := New(Options{CacheDir: t.TempDir()})
	rel1, err := c.acquireInstall(context.Background())
	if err != nil {
		t.Fatalf("acquireInstall 1: %v", err)
	}
	// Second concurrent acquire with short timeout must respect ctx.Done().
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.acquireInstall(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded while install locked, got %v", err)
	}

	// Releasing first unblocks a waiting second acquire cleanly.
	acquired := make(chan struct{})
	go func() {
		rel2, err := c.acquireInstall(context.Background())
		if err == nil {
			close(acquired)
			rel2()
		}
	}()
	rel1()
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("second acquireInstall did not unblock after release")
	}
}

func TestSYS07MirrorFailoverCorruptPrefixAndCorruptTail(t *testing.T) {
	prevWait := mirrorRetryWait
	mirrorRetryWait = func(context.Context, time.Duration) bool { return true }
	t.Cleanup(func() { mirrorRetryWait = prevWait })

	payload := bytes.Repeat([]byte("GOODDATA"), 2048) // 16 KiB
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	// Scenario A: M0 serves 8 KiB corrupt bytes and drops with EOF; M1 is healthy.
	// Must fail over cleanly to M1 from offset 0 without ping-ponging back to M0.
	{
		cacheDir := t.TempDir()
		c := New(Options{CacheDir: cacheDir})
		dst := filepath.Join(t.TempDir(), "out-a")
		corruptPrefix := bytes.Repeat([]byte("B"), 8192)
		open := func(_ context.Context, u string, offset int64) (io.ReadCloser, bool, error) {
			if u == "https://m0/a" {
				return io.NopCloser(io.MultiReader(bytes.NewReader(corruptPrefix), errReader{io.ErrUnexpectedEOF})), false, nil
			}
			if offset > 0 {
				return io.NopCloser(bytes.NewReader(payload[offset:])), true, nil
			}
			return io.NopCloser(bytes.NewReader(payload)), false, nil
		}
		if err := c.downloadMirrors(context.Background(), open, []string{"https://m0/a", "https://m1/a"}, int64(len(payload)), hexSum, "", nil, "linux-amd64", dst, nil); err != nil {
			t.Fatalf("Scenario A (corrupt primary prefix + healthy backup) failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("Scenario A payload mismatch: err=%v len=%d", err, len(got))
		}
	}

	// Scenario B: M0 serves 8 KiB VALID prefix and drops once (healthy on clean retry); M1 serves corrupt data.
	// Must NOT wrongly blame M0 on resumed checksum mismatch — must fail M1 clean and succeed on M0 clean!
	{
		cacheDir := t.TempDir()
		c := New(Options{CacheDir: cacheDir})
		dst := filepath.Join(t.TempDir(), "out-b")
		var m0Calls atomic.Int32
		corruptFull := bytes.Repeat([]byte("X"), len(payload))
		open := func(_ context.Context, u string, offset int64) (io.ReadCloser, bool, error) {
			if u == "https://m0/b" {
				if m0Calls.Add(1) == 1 {
					return io.NopCloser(io.MultiReader(bytes.NewReader(payload[:8192]), errReader{io.ErrUnexpectedEOF})), false, nil
				}
				return io.NopCloser(bytes.NewReader(payload)), false, nil
			}
			if offset > 0 {
				return io.NopCloser(bytes.NewReader(corruptFull[offset:])), true, nil
			}
			return io.NopCloser(bytes.NewReader(corruptFull)), false, nil
		}
		if err := c.downloadMirrors(context.Background(), open, []string{"https://m0/b", "https://m1/b"}, int64(len(payload)), hexSum, "", nil, "linux-amd64", dst, nil); err != nil {
			t.Fatalf("Scenario B (healthy primary prefix + corrupt backup) failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("Scenario B payload mismatch: err=%v len=%d", err, len(got))
		}
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestSYS08TakeLastInstallErrorNoSideEffectAndFallbackIsolation(t *testing.T) {
	base := filepath.Join(t.TempDir(), "never-created")
	c := New(Options{CacheDir: base, Identifier: "com.example.app1"})
	if err := c.TakeLastInstallError(); err != nil {
		t.Fatalf("TakeLastInstallError: %v", err)
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatalf("TakeLastInstallError created directory %s unexpectedly", base)
	}

	c2 := New(Options{Identifier: "com.example.app2"})
	if c.fallbackCacheDir() == c2.fallbackCacheDir() {
		t.Fatalf("fallbackCacheDir collided across different app identifiers: %s", c.fallbackCacheDir())
	}
	fb := ensureSecureFallbackDir(filepath.Join(t.TempDir(), "fb"))
	if runtime.GOOS != "windows" {
		if info, err := os.Lstat(fb); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("fallback dir perm = %v err=%v, want 0700", info.Mode().Perm(), err)
		}
	}
}

func TestSYS09NonStandardDefaultTransportNoPanic(t *testing.T) {
	prev := http.DefaultTransport
	http.DefaultTransport = &customRoundTripper{base: prev}
	t.Cleanup(func() { http.DefaultTransport = prev })

	c := New(Options{CacheDir: t.TempDir()})
	hc := c.getHTTPClient()
	tr, ok := hc.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport fallback, got %T", hc.Transport)
	}
	if tr.Proxy == nil || !tr.ForceAttemptHTTP2 || tr.ResponseHeaderTimeout != httpHeaderTimeout {
		t.Fatalf("fallback transport missing defaults: proxy=%v h2=%v headerTimeout=%v", tr.Proxy != nil, tr.ForceAttemptHTTP2, tr.ResponseHeaderTimeout)
	}
}

func TestSYS10WorkHasLivePIDChecksSwapperMarker(t *testing.T) {
	work := t.TempDir()
	// Simulate an exited app (.active has a dead PID) while .swapper has a live PID.
	_ = os.WriteFile(filepath.Join(work, ".active"), []byte("999999999\n"), 0o600)
	_ = os.WriteFile(filepath.Join(work, ".swapper"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	if !workHasLivePID(work) {
		t.Fatal("workHasLivePID must return true when .swapper holds a live PID")
	}
}
