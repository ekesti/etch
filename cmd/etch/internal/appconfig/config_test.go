package appconfig

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoadDefaultsWithoutFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "My Cool App")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load missing file: %v", err)
	}
	if cfg.HasFile() {
		t.Fatal("expected HasFile() == false")
	}
	if cfg.Name != "My Cool App" || cfg.Slug != "my-cool-app" {
		t.Fatalf("unexpected defaults: name=%q slug=%q", cfg.Name, cfg.Slug)
	}
	if cfg.Main != "." || cfg.Out != "dist" || cfg.Version != "0.1.0" {
		t.Fatalf("unexpected build defaults: %+v", cfg)
	}
}

func TestLoadValidManifestAndSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	raw := `{
  "$schema": "https://etch.dev/schema/etch.json",
  "name": "Notes",
  "id": "com.example.notes",
  "version": "1.0.0-alpha.12",
  "copyright": "Copyright © 2026 Example Studio",
  "license": "MIT",
  "main": "./cmd/notes",
  "i18n": { "dir": "locales", "source": "en", "lookup": true },
  "macos": { "icon": "assets/profile.icon" },
  "fileAssociations": [
    { "ext": ["md", "markdown"], "name": "Markdown", "mimeType": "text/markdown", "role": "Editor" }
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load valid: %v", err)
	}
	if !cfg.HasFile() {
		t.Fatal("expected HasFile() == true")
	}
	if cfg.Slug != "notes" || cfg.MacOS.MinVersion != "13.0" || !cfg.I18n.Lookup {
		t.Fatalf("unexpected parsed fields: %+v", cfg)
	}
	if got := cfg.PublisherName(); got != "Example Studio" {
		t.Fatalf("PublisherName() = %q, want Example Studio", got)
	}
}

func TestRejectUnknownFieldAndInvalidValues(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		json string
	}{
		{"unknown_field", `{"name":"App","bogus":1}`},
		{"bad_slug", `{"name":"App","slug":"Bad Slug!"}`},
		{"bad_i18n_source", `{"name":"App","i18n":{"dir":"locales","source":"en-XA"}}`},
		{"bad_i18n_dir", `{"name":"App","i18n":{"dir":"../outside","source":"en"}}`},
		{"bad_ext", `{"name":"App","fileAssociations":[{"ext":[".md"]}]}`},
		{"bad_macos_icon", `{"name":"App","macos":{"icon":"icon.bmp"}}`},
		{"bad_exclude", `{"name":"App","resourcesExclude":["foo/**bar"]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, FileName), []byte(tc.json), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(dir); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestDiscoverLanguagesAndCollectResources(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, rel := range []string{
		"locales/en.json",
		"locales/zh-Hans.json",
		"locales/ja.json",
		"locales/.i18n-state.json",
		"resources/data/theme.json",
		"resources/skip.go",
		"resources/design/raw.psd",
		"resources/darwin/helper.sh",
		"resources/darwin-arm64/arm.bin",
		"resources/darwin-amd64/x86.bin",
		"resources/linux/linux.so",
		"extra/notice.txt",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw := `{
  "name": "Demo",
  "i18n": {"dir": "locales", "source": "en"},
  "resources": ["extra/notice.txt"],
  "resourcesExclude": ["**/*.psd"]
}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	langs, err := cfg.DiscoverLanguages()
	if err != nil {
		t.Fatal(err)
	}
	wantLangs := []string{"en", "ja", "zh-Hans"}
	if !slices.Equal(langs, wantLangs) {
		t.Fatalf("DiscoverLanguages() = %v, want %v", langs, wantLangs)
	}

	res, err := cfg.CollectResources("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range res {
		got = append(got, r.RelPath)
	}
	slices.Sort(got)
	wantRes := []string{"arm.bin", "data/theme.json", "helper.sh", "notice.txt"}
	if !slices.Equal(got, wantRes) {
		t.Fatalf("CollectResources() = %v, want %v", got, wantRes)
	}
}

func TestUpdatesConfigValidationAndDefaults(t *testing.T) {
	t.Parallel()
	const validPub = "e4/9vEg7YHXubs0aHgZYBZ2zv+SiAXIcWgbzNg3N29g="

	// Valid production split-hosting config (Incipit shape).
	dir := t.TempDir()
	raw := `{
  "name": "Incipit",
  "slug": "incipit",
  "id": "fm.elm.incipit",
  "version": "1.0.0-alpha.15",
  "macos": {
    "signingIdentity": "Developer ID Application: Test (TEAM)",
    "signCommand": "scripts/sign.sh %1",
    "notarize": { "keychainProfile": "incipit-notarize" }
  },
  "linux": { "formats": ["deb", "rpm", "tar.gz"] },
  "updates": {
    "publicKey": "` + validPub + `",
    "feedUrl": "https://incipit.updates.elm.fm",
    "url": "https://incipit.data.elm.fm",
    "artifactsUrl": "https://incipit.data.elm.fm/releases/v{version}",
    "mirrors": ["https://github.com/caelyreth/incipit/releases/download/v{version}"],
    "changelog": "changelogs"
  }
}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load valid updates config: %v", err)
	}
	if cfg.Updates == nil || cfg.Updates.DeltasCount() != 3 || cfg.Updates.TagPrefix != "v" {
		t.Fatalf("unexpected updates defaults: %+v", cfg.Updates)
	}
	if cfg.MacOS.Notarize == nil || cfg.MacOS.Notarize.KeychainProfile != "incipit-notarize" {
		t.Fatalf("unexpected macos.notarize: %+v", cfg.MacOS.Notarize)
	}
	if cfg.Updates.EffectiveFeed() != "https://incipit.updates.elm.fm" ||
		cfg.Updates.EffectiveArtifacts() != "https://incipit.data.elm.fm/releases/v{version}" {
		t.Fatalf("unexpected effective URLs: feed=%q artifacts=%q", cfg.Updates.EffectiveFeed(), cfg.Updates.EffectiveArtifacts())
	}

	// Loopback HTTP URLs allowed for local mock servers / smoke tests.
	loopDir := t.TempDir()
	loopRaw := `{
  "name": "LocalTest",
  "updates": {
    "publicKeys": ["` + validPub + `"],
    "feedUrl": "http://127.0.0.1:8080",
    "url": "http://localhost:8080",
    "artifactsUrl": "http://127.0.0.1:8080/releases/v{version}",
    "deltas": 0
  }
}`
	if err := os.WriteFile(filepath.Join(loopDir, FileName), []byte(loopRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	loopCfg, err := Load(loopDir)
	if err != nil {
		t.Fatalf("Load loopback http config: %v", err)
	}
	if loopCfg.Updates.DeltasCount() != 0 {
		t.Fatalf("DeltasCount() = %d, want 0", loopCfg.Updates.DeltasCount())
	}

	// Invalid updates configs must be rejected.
	badCases := []struct {
		name string
		json string
	}{
		{"missing_key", `{"name":"A","updates":{"url":"https://dl.example.com"}}`},
		{"bad_key", `{"name":"A","updates":{"publicKey":"not-base64","url":"https://dl.example.com"}}`},
		{"missing_source", `{"name":"A","updates":{"publicKey":"` + validPub + `"}}`},
		{"both_github_and_url", `{"name":"A","updates":{"publicKey":"` + validPub + `","github":"o/r","url":"https://dl.example.com"}}`},
		{"bad_github", `{"name":"A","updates":{"publicKey":"` + validPub + `","github":"noslash"}}`},
		{"non_loopback_http", `{"name":"A","updates":{"publicKey":"` + validPub + `","url":"http://dl.example.com"}}`},
		{"url_with_query", `{"name":"A","updates":{"publicKey":"` + validPub + `","url":"https://dl.example.com?a=1"}}`},
		{"feed_query_no_placeholder", `{"name":"A","updates":{"publicKey":"` + validPub + `","feedUrl":"https://updates.example.com?a=1"}}`},
		{"artifacts_only_no_feed", `{"name":"A","updates":{"publicKey":"` + validPub + `","artifactsUrl":"https://dl.example.com/v{version}"}}`},
		{"negative_deltas", `{"name":"A","updates":{"publicKey":"` + validPub + `","url":"https://dl.example.com","deltas":-1}}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := t.TempDir()
			if err := os.WriteFile(filepath.Join(d, FileName), []byte(tc.json), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(d); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestCLI20UniversalResourceCollisionAndCLI12IconSlash(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, rel := range []string{
		"resources/darwin-arm64/helper",
		"resources/darwin-amd64/helper",
	} {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(rel), 0o755)
	}
	_ = os.WriteFile(filepath.Join(dir, FileName), []byte(`{
  "name": "Uni",
  "macos": { "icon": "assets/AppIcon.icon/" }
}`), 0o644)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load with trailing slash on macos.icon failed: %v", err)
	}
	if _, err := cfg.CollectResources("darwin", "universal"); err == nil {
		t.Fatal("expected darwin/universal resource collision error for identical darwin-amd64/helper and darwin-arm64/helper")
	}
	// Single-arch builds must still collect cleanly.
	if res, err := cfg.CollectResources("darwin", "arm64"); err != nil || len(res) != 1 {
		t.Fatalf("CollectResources(darwin, arm64) = %v err=%v", res, err)
	}
}
