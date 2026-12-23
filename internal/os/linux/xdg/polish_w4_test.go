//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/accel"
	"ekesti.dev/etch/internal/os/driver"
)

func TestLINUX09KDEIdleDurationAndDesktopDetect(t *testing.T) {
	if got := screenSaverIdleDuration(10_000, true); got != 10*time.Second {
		t.Fatalf("KDE idle duration = %v, want 10s", got)
	}
	if got := screenSaverIdleDuration(10, false); got != 10*time.Second {
		t.Fatalf("standard idle duration = %v, want 10s", got)
	}
	if !isKDEDesktop("KDE") || !isKDEDesktop("ubuntu:plasma") || isKDEDesktop("GNOME") {
		t.Fatal("unexpected isKDEDesktop classification")
	}
}

func TestLINUX10TrayRunMainSkipsAfterDestroy(t *testing.T) {
	var queued []func()
	tr := &Tray{
		dispatch: func(fn func()) { queued = append(queued, fn) },
	}
	ran := false
	tr.runMain(func() { ran = true })
	if len(queued) != 1 {
		t.Fatalf("queued = %d, want 1", len(queued))
	}
	tr.Destroy()
	// Running the already-queued closure after Destroy must be a no-op.
	queued[0]()
	if ran {
		t.Fatal("runMain callback executed after Tray.Destroy()")
	}
	// New runMain calls after Destroy must not even enqueue.
	tr.runMain(func() { ran = true })
	if len(queued) != 1 {
		t.Fatalf("queued after Destroy = %d, want 1", len(queued))
	}
}

func TestLINUX12FileIconThemeInheritanceAndNegativeCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_DATA_DIRS", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)

	// Create custom theme "MyTheme" inheriting from "ParentTheme".
	myThemeDir := filepath.Join(dir, "icons", "MyTheme")
	parentIconDir := filepath.Join(dir, "icons", "ParentTheme", "32x32", "mimetypes")
	if err := os.MkdirAll(myThemeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(parentIconDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexTheme := "[Icon Theme]\nName=MyTheme\nInherits=ParentTheme,hicolor\n"
	if err := os.WriteFile(filepath.Join(myThemeDir, "index.theme"), []byte(indexTheme), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	img.SetNRGBA(0, 0, color.NRGBA{R: 12, G: 34, B: 56, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentIconDir, "text-x-generic.png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := TypeIconWithTheme(".txt", "MyTheme", 32)
	if err != nil || len(got) == 0 {
		t.Fatalf("TypeIconWithTheme via Inherits failed: len=%d err=%v", len(got), err)
	}

	// Missing icon must populate negative cache (use lookupIconPNGWithTheme so
	// mimeIconNames' text-x-generic fallback does not match the test fixture).
	iconCacheMu.Lock()
	clear(iconCache)
	iconCacheMu.Unlock()
	if _, ok := lookupIconPNGWithTheme([]string{"definitely-missing-etch-icon-xyz"}, "MyTheme", 32); ok {
		t.Fatal("expected miss for nonexistent icon name")
	}
	iconCacheMu.Lock()
	negEntries := 0
	for _, e := range iconCache {
		if !e.found {
			negEntries++
		}
	}
	iconCacheMu.Unlock()
	if negEntries == 0 {
		t.Fatal("missing icon did not populate negative cache")
	}
}

func TestLINUX14PortalFiltersLowercaseAndExecDoubleUnescape(t *testing.T) {
	// 1. buildPortalFilters emits lowercase + uppercase deduplicated patterns.
	filters := buildPortalFilters([]driver.FileFilter{
		{Name: "Mixed", Extensions: []string{".PNG", "JpEg"}},
	})
	if len(filters) != 1 {
		t.Fatalf("filters = %+v", filters)
	}
	var pats []string
	for _, r := range filters[0].Rules {
		pats = append(pats, r.Pattern)
	}
	wantPats := []string{"*.PNG", "*.png", "*.JpEg", "*.jpeg", "*.JPEG"}
	if !slices.Equal(pats, wantPats) {
		t.Fatalf("patterns = %v, want %v", pats, wantPats)
	}

	// 2. parseDesktopExec roundtrips deeplink.go's execArg double-escaping.
	origArgs := []string{`/opt/my app/bin`, `say "hi"`, `$HOME`, "`cmd`", `a\b\c`, `100%`}
	var parts []string
	for _, a := range origArgs {
		parts = append(parts, execArg(a))
	}
	execLine := ""
	for i, p := range parts {
		if i > 0 {
			execLine += " "
		}
		execLine += p
	}
	gotArgs := parseDesktopExec(execLine)
	if !slices.Equal(gotArgs, origArgs) {
		t.Fatalf("parseDesktopExec(%q) = %q, want %q", execLine, gotArgs, origArgs)
	}

	// 3. shortcutSpecsLocked assigns unique deterministic portal IDs on duplicate accelerators.
	a, err := accel.Parse("Ctrl+Shift+K", "linux")
	if err != nil {
		t.Fatal(err)
	}
	p := &Portal{}
	p.shortcuts.shortcuts = map[int]portalShortcut{
		7: {Accelerator: a, description: "First"},
		9: {Accelerator: a, description: "Second"},
	}
	specs := p.shortcutSpecsLocked()
	if len(specs) != 2 {
		t.Fatalf("specs = %d, want 2", len(specs))
	}
	if specs[0].ID != "Ctrl+Shift+K" || specs[1].ID != "Ctrl+Shift+K#9" {
		t.Fatalf("spec IDs = [%q, %q], want [Ctrl+Shift+K, Ctrl+Shift+K#9]", specs[0].ID, specs[1].ID)
	}
}
