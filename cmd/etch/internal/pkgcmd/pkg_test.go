package pkgcmd

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/clierr"
)

func TestDSStoreEncoding(t *testing.T) {
	t.Parallel()
	outPath := filepath.Join(t.TempDir(), ".DS_Store")
	if err := WriteDMGDSStore(outPath, "Demo.app"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("Bud1")) || !bytes.Contains(data, []byte("DSDB")) || !bytes.Contains(data, []byte("bplist00")) {
		t.Fatalf(".DS_Store missing Bud1/DSDB/bplist00 markers")
	}
}

func TestBuildDebAndTarGzFromAppDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	appDir := filepath.Join(dir, "Demo.AppDir")
	_ = os.MkdirAll(filepath.Join(appDir, "usr", "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(appDir, "usr", "share", "icons", "hicolor", "256x256", "apps"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "bin", "Demo"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "share", "icons", "hicolor", "256x256", "apps", "Demo.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "Demo.desktop"), []byte("[Desktop Entry]\nName=Demo\nExec=Demo %U\n"), 0o644)

	cfg := &appconfig.Config{
		Name:    "Demo",
		Slug:    "demo",
		Version: "1.0.0-alpha.1",
		Linux: appconfig.LinuxConfig{
			Comment: "Demo App",
			Command: []string{"demo", "dm"},
		},
	}

	tarOut := filepath.Join(dir, "demo.tar.gz")
	if err := BuildTarGz(appDir, tarOut, "demo"); err != nil {
		t.Fatalf("BuildTarGz: %v", err)
	}
	if _, err := os.Stat(tarOut); err != nil {
		t.Fatal(err)
	}

	debOut := filepath.Join(dir, "demo.deb")
	if err := BuildDeb(cfg, appDir, "amd64", debOut); err != nil {
		t.Fatalf("BuildDeb: %v", err)
	}
	raw, err := os.ReadFile(debOut)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("!<arch>\n")) {
		t.Fatalf("deb missing ar archive header")
	}
	members := parseArMembers(t, raw[len("!<arch>\n"):])
	if string(members["debian-binary"]) != "2.0\n" {
		t.Fatalf("debian-binary = %q", string(members["debian-binary"]))
	}
	ctlFiles := readTarGzMap(t, members["control.tar.gz"])
	ctl := string(ctlFiles["./control"])
	if !strings.Contains(ctl, "Package: demo\n") || !strings.Contains(ctl, "Version: 1.0.0~alpha.1\n") || !strings.Contains(ctl, "Architecture: amd64\n") {
		t.Fatalf("unexpected deb control:\n%s", ctl)
	}
	dataFiles := readTarGzMap(t, members["data.tar.gz"])
	for _, want := range []string{"opt/demo/Demo", "usr/share/applications/demo.desktop", "usr/bin/demo", "usr/bin/dm"} {
		if _, ok := dataFiles[want]; !ok {
			t.Fatalf("deb data.tar.gz missing %q", want)
		}
	}
}

func TestBuildDebEmitsParentDirectoryHeaders(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	appDir := filepath.Join(dir, "Demo.AppDir")
	_ = os.MkdirAll(filepath.Join(appDir, "usr", "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(appDir, "usr", "share", "icons", "hicolor", "256x256", "apps"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "bin", "Demo"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "share", "icons", "hicolor", "256x256", "apps", "Demo.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "Demo.desktop"), []byte("[Desktop Entry]\nName=Demo\nExec=Demo %U\n"), 0o644)

	cfg := &appconfig.Config{
		Name:    "Demo",
		Slug:    "demo",
		Version: "1.0.0",
		Linux: appconfig.LinuxConfig{
			Command: []string{"demo"},
		},
	}

	debOut := filepath.Join(dir, "demo.deb")
	if err := BuildDeb(cfg, appDir, "amd64", debOut); err != nil {
		t.Fatalf("BuildDeb: %v", err)
	}
	raw, err := os.ReadFile(debOut)
	if err != nil {
		t.Fatal(err)
	}
	members := parseArMembers(t, raw[len("!<arch>\n"):])
	gz, err := gzip.NewReader(bytes.NewReader(members["data.tar.gz"]))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	seenDirs := make(map[string]bool)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeDir {
			if seenDirs[hdr.Name] {
				t.Fatalf("duplicate directory header %q in data.tar.gz", hdr.Name)
			}
			seenDirs[hdr.Name] = true
			continue
		}
		parent := filepath.ToSlash(filepath.Dir(hdr.Name))
		if parent != "." && parent != "/" {
			wantDir := parent + "/"
			if !seenDirs[wantDir] {
				t.Fatalf("entry %q appeared before parent directory header %q", hdr.Name, wantDir)
			}
		}
	}

	for _, wantDir := range []string{
		"opt/",
		"opt/demo/",
		"usr/",
		"usr/bin/",
		"usr/share/",
		"usr/share/applications/",
		"usr/share/icons/",
		"usr/share/icons/hicolor/",
		"usr/share/icons/hicolor/256x256/",
		"usr/share/icons/hicolor/256x256/apps/",
	} {
		if !seenDirs[wantDir] {
			t.Fatalf("data.tar.gz missing explicit directory header %q (seen: %v)", wantDir, seenDirs)
		}
	}
}

func TestPackageUnsupportedFormat(t *testing.T) {
	t.Parallel()
	_, err := Package(Options{Artifact: filepath.Join(t.TempDir(), "app.exe"), Format: "rar"})
	if _, ok := errors.AsType[clierr.Usage](err); !ok {
		t.Fatalf("expected usage error for unsupported format, got %v", err)
	}
}

func TestPackageZipAndChecksums(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(srcFile, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "etch.json")
	if err := os.WriteFile(cfgPath, []byte(`{"name":"Demo","version":"v1.2.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	paths, err := Package(Options{Artifact: srcFile, Arch: "arm64", ConfigPath: cfgPath, Checksums: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "demo-1.2.0-arm64.zip"), filepath.Join(dir, "SHA256SUMS")}
	if !slices.Equal(paths, want) {
		t.Fatalf("Package paths = %q, want %q", paths, want)
	}
	zr, err := zip.OpenReader(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 1 || zr.File[0].Name != "hello.txt" {
		t.Fatalf("unexpected zip entries: %+v", zr.File)
	}

	sumBytes, err := os.ReadFile(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sumBytes), "  demo-1.2.0-arm64.zip\n") {
		t.Fatalf("unexpected SHA256SUMS:\n%s", string(sumBytes))
	}
	if got := SanitizeReleaseFilename("foo~bar+1.deb"); got != "foo.bar.1.deb" {
		t.Fatalf("SanitizeReleaseFilename = %q", got)
	}
}

func TestGateG15BuildDebAndRPMCoLocatedResources(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	appDir := filepath.Join(dir, "Demo.AppDir")
	_ = os.MkdirAll(filepath.Join(appDir, "usr", "bin", "assets"), 0o755)
	_ = os.MkdirAll(filepath.Join(appDir, "usr", "share", "demo"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "bin", "Demo"), []byte("#!/bin/sh\necho ok\n"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "bin", "assets", "theme.json"), []byte(`{"v":1}`), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "usr", "share", "demo", "legacy.txt"), []byte("legacy"), 0o644)
	_ = os.WriteFile(filepath.Join(appDir, "Demo.desktop"), []byte("[Desktop Entry]\nName=Demo\nExec=Demo %U\n"), 0o644)

	cfg := &appconfig.Config{
		Name:    "Demo",
		Slug:    "demo",
		Version: "1.0.0",
		Linux:   appconfig.LinuxConfig{Command: []string{"demo"}},
	}

	debOut := filepath.Join(dir, "demo.deb")
	if err := BuildDeb(cfg, appDir, "amd64", debOut); err != nil {
		t.Fatalf("BuildDeb: %v", err)
	}
	rawDeb, _ := os.ReadFile(debOut)
	members := parseArMembers(t, rawDeb[len("!<arch>\n"):])
	dataFiles := readTarGzMap(t, members["data.tar.gz"])
	for _, want := range []string{"opt/demo/Demo", "opt/demo/assets/theme.json", "opt/demo/legacy.txt"} {
		if _, ok := dataFiles[want]; !ok {
			t.Fatalf("BuildDeb data.tar.gz missing %q (keys: %v)", want, dataFiles)
		}
	}
	if _, ok := dataFiles["usr/share/demo/legacy.txt"]; ok {
		t.Fatalf("BuildDeb should place resources in opt/demo/, not usr/share/demo/")
	}

	rpmOut := filepath.Join(dir, "demo.rpm")
	if err := BuildRPM(cfg, appDir, "amd64", rpmOut); err != nil {
		t.Fatalf("BuildRPM: %v", err)
	}
	rawRPM, err := os.ReadFile(rpmOut)
	if err != nil || !bytes.HasPrefix(rawRPM, []byte{0xed, 0xab, 0xee, 0xdb}) {
		t.Fatalf("BuildRPM produced invalid RPM: err=%v len=%d", err, len(rawRPM))
	}
}

func TestCLI14ZipSymlinksAndErrorCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix")
	}
	t.Parallel()
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "Demo.app")
	_ = os.MkdirAll(filepath.Join(srcDir, "Versions", "A"), 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "Versions", "A", "lib.txt"), []byte("ok"), 0o644)
	if err := os.Symlink("A", filepath.Join(srcDir, "Versions", "Current")); err != nil {
		t.Fatal(err)
	}

	zipOut := filepath.Join(dir, "demo.zip")
	if err := BuildZip(srcDir, zipOut); err != nil {
		t.Fatalf("BuildZip with dir symlink failed: %v", err)
	}
	zr, err := zip.OpenReader(zipOut)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	foundLink := false
	for _, f := range zr.File {
		if f.Name == "Demo.app/Versions/Current" && f.Mode()&os.ModeSymlink != 0 {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			if string(b) == "A" {
				foundLink = true
			}
		}
	}
	if !foundLink {
		t.Fatal("expected BuildZip to preserve directory symlink target 'A'")
	}

	badOut := filepath.Join(dir, "bad.zip")
	if err := BuildZip(filepath.Join(dir, "does-not-exist"), badOut); err == nil {
		t.Fatal("expected BuildZip error for missing source")
	}
	if _, err := os.Stat(badOut); !os.IsNotExist(err) {
		t.Fatalf("expected partial zip %s to be removed on error", badOut)
	}
}

func TestBuildLiveDMGOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("DMG creation requires macOS")
	}
	dir := t.TempDir()
	appDir := filepath.Join(dir, "DMGDemo.app")
	_ = os.MkdirAll(filepath.Join(appDir, "Contents", "MacOS"), 0o755)
	_ = os.MkdirAll(filepath.Join(appDir, "Contents", "Resources"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "Contents", "MacOS", "DMGDemo"), []byte("#!/bin/sh\necho ok\n"), 0o755)
	_ = os.WriteFile(filepath.Join(appDir, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleExecutable</key><string>DMGDemo</string><key>CFBundleIdentifier</key><string>com.test.dmgdemo</string><key>CFBundleName</key><string>DMGDemo</string></dict></plist>`), 0o644)

	dmgPath := filepath.Join(dir, "DMGDemo-1.0.dmg")
	out, err := BuildDMG(DMGOptions{
		AppPath:    appDir,
		OutPath:    dmgPath,
		VolumeName: "DMG Demo",
	})
	if err != nil {
		t.Fatalf("BuildDMG: %v", err)
	}
	if out != dmgPath {
		t.Fatalf("BuildDMG path = %q, want %q", out, dmgPath)
	}
	if verifyOut, verr := exec.Command("hdiutil", "verify", dmgPath).CombinedOutput(); verr != nil {
		t.Fatalf("hdiutil verify failed: %v\n%s", verr, verifyOut)
	}
}

func parseArMembers(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	for len(data) >= 60 {
		hdr := string(data[:60])
		name := strings.TrimSpace(hdr[:16])
		sizeStr := strings.TrimSpace(hdr[48:58])
		size, err := strconv.Atoi(sizeStr)
		if err != nil {
			t.Fatalf("invalid ar size %q: %v", sizeStr, err)
		}
		body := data[60 : 60+size]
		out[name] = body
		step := 60 + size
		if size%2 != 0 {
			step++
		}
		data = data[step:]
	}
	return out
}

func readTarGzMap(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		if hdr.Linkname != "" {
			b = []byte("-> " + hdr.Linkname)
		}
		out[hdr.Name] = b
	}
	return out
}
