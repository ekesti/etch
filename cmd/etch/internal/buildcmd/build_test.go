package buildcmd

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestBuildBundleCreatesAppStructure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/bundleapp\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	iconSrc := filepath.Join(dir, "demo.icns")
	if err := os.WriteFile(iconSrc, []byte("icns-stub"), 0o644); err != nil {
		t.Fatal(err)
	}

	bundleOut, err := Execute(Options{
		WorkDir:    dir,
		Pkg:        ".",
		Bundle:     true,
		TargetOS:   "darwin",
		TargetArch: "arm64",
		AppName:    "Demo",
		BundleID:   "com.test.demo",
		Version:    "1.2.3",
		Icon:       iconSrc,
		URLSchemes: []string{"demo", "etch+app"},
		Strip:      true,
	})
	if err != nil {
		t.Fatalf("Execute --bundle failed: %v", err)
	}
	binPath := filepath.Join(bundleOut, "Contents", "MacOS", "Demo")
	if st, serr := os.Stat(binPath); serr != nil || st.IsDir() || st.Size() == 0 {
		t.Fatalf("missing bundled binary %s: st=%v err=%v", binPath, st, serr)
	}
	if _, err := os.Stat(filepath.Join(bundleOut, "Contents", "Resources", "demo.icns")); err != nil {
		t.Fatalf("missing Resources icon: %v", err)
	}
	plistBytes, err := os.ReadFile(filepath.Join(bundleOut, "Contents", "Info.plist"))
	if err != nil {
		t.Fatalf("read Info.plist failed: %v", err)
	}
	plist := string(plistBytes)
	for _, want := range []string{
		"<string>Demo</string>",
		"<string>com.test.demo</string>",
		"<string>1.2.3</string>",
		"<key>CFBundleIconFile</key>",
		"<string>demo.icns</string>",
		"<string>13.0</string>",
		"<string>etch+app</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("Info.plist missing %s:\n%s", want, plist)
		}
	}
}

func makeMinimalICO() []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&b, binary.LittleEndian, uint16(1)) // icon type
	_ = binary.Write(&b, binary.LittleEndian, uint16(1)) // 1 image
	// ICONDIRENTRY (16 bytes): 16x16, PNG payload at offset 22 (len=8)
	b.Write([]byte{16, 16, 0, 0})
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))  // planes
	_ = binary.Write(&b, binary.LittleEndian, uint16(32)) // bpp
	_ = binary.Write(&b, binary.LittleEndian, uint32(8))  // bytes in res
	_ = binary.Write(&b, binary.LittleEndian, uint32(22)) // offset
	b.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	return b.Bytes()
}

func utf16Bytes(s string) []byte {
	var out []byte
	for _, c := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, c)
	}
	return out
}

func TestBuildBundleWindowsEmbedsResourcesAndGUI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arch    string
		console bool
		wantSub uint16
	}{
		{"amd64", false, 2}, // IMAGE_SUBSYSTEM_WINDOWS_GUI
		{"arm64", true, 3},  // IMAGE_SUBSYSTEM_WINDOWS_CUI
	} {
		t.Run(tc.arch, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/winbundle\n\ngo 1.24\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			icoPath := filepath.Join(dir, "app.ico")
			if err := os.WriteFile(icoPath, makeMinimalICO(), 0o644); err != nil {
				t.Fatal(err)
			}

			exeOut, err := Execute(Options{
				WorkDir:    dir,
				Pkg:        ".",
				Bundle:     true,
				TargetOS:   "windows",
				TargetArch: tc.arch,
				AppName:    "WinDemo",
				BundleID:   "com.test.windemo",
				Version:    "2.3.4",
				Icon:       icoPath,
				Console:    tc.console,
				Strip:      true,
			})
			if err != nil {
				t.Fatalf("Execute windows --bundle failed: %v", err)
			}
			if !strings.HasSuffix(exeOut, ".exe") || strings.Contains(exeOut, ".app") {
				t.Fatalf("unexpected Windows bundle output path %q", exeOut)
			}
			// Temporary .syso must have been cleaned up.
			if matches, _ := filepath.Glob(filepath.Join(dir, "*.syso")); len(matches) != 0 {
				t.Fatalf("expected temporary .syso cleanup, left %v", matches)
			}

			pf, err := pe.Open(exeOut)
			if err != nil {
				t.Fatalf("pe.Open(%s): %v", exeOut, err)
			}
			defer pf.Close()
			if oh, ok := pf.OptionalHeader.(*pe.OptionalHeader64); !ok || oh.Subsystem != tc.wantSub {
				t.Fatalf("PE Subsystem = %#v, want %d", pf.OptionalHeader, tc.wantSub)
			}
			rsrc := pf.Section(".rsrc")
			if rsrc == nil {
				t.Fatal("expected .rsrc section in bundled Windows PE")
			}
			data, err := rsrc.Data()
			if err != nil {
				t.Fatalf("rsrc.Data: %v", err)
			}
			if !bytes.Contains(data, utf16Bytes("EtchIdentifier")) || !bytes.Contains(data, utf16Bytes("com.test.windemo")) {
				t.Fatal(".rsrc missing VS_VERSION_INFO EtchIdentifier / BundleID")
			}
			if !bytes.Contains(data, []byte("PerMonitorV2")) {
				t.Fatal(".rsrc missing PerMonitorV2 DPI manifest")
			}
		})
	}
}

func TestBuildBundleLinuxCreatesAppDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/linuxbundle\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svgPath := filepath.Join(dir, "app.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0o644); err != nil {
		t.Fatal(err)
	}

	appDir, err := Execute(Options{
		WorkDir:    dir,
		Pkg:        ".",
		Bundle:     true,
		TargetOS:   "linux",
		TargetArch: "amd64",
		AppName:    "LinuxDemo",
		BundleID:   "com.test.linuxdemo",
		Icon:       svgPath,
		URLSchemes: []string{"etch"},
		Strip:      true,
	})
	if err != nil {
		t.Fatalf("Execute linux --bundle failed: %v", err)
	}
	if !strings.HasSuffix(appDir, ".AppDir") {
		t.Fatalf("expected .AppDir suffix, got %q", appDir)
	}
	if st, err := os.Stat(filepath.Join(appDir, "usr", "bin", "LinuxDemo")); err != nil || st.Size() == 0 {
		t.Fatalf("missing AppDir binary: st=%v err=%v", st, err)
	}
	if _, err := os.Stat(filepath.Join(appDir, "usr", "share", "icons", "hicolor", "scalable", "apps", "LinuxDemo.svg")); err != nil {
		t.Fatalf("missing AppDir hicolor svg icon: %v", err)
	}
	desktop, err := os.ReadFile(filepath.Join(appDir, "LinuxDemo.desktop"))
	if err != nil {
		t.Fatalf("read .desktop: %v", err)
	}
	for _, want := range []string{"Name=LinuxDemo", "Exec=LinuxDemo %U", "StartupWMClass=com.test.linuxdemo", "MimeType=x-scheme-handler/etch;"} {
		if !strings.Contains(string(desktop), want) {
			t.Fatalf(".desktop missing %s:\n%s", want, string(desktop))
		}
	}

	// Reject unsupported --bundle TargetOS.
	if _, err := Execute(Options{WorkDir: dir, Pkg: ".", Bundle: true, TargetOS: "plan9", TargetArch: "amd64", AppName: "Bad"}); err == nil {
		t.Fatal("expected error for unsupported --bundle target OS")
	}
	// Reject path separators or control chars in AppName.
	if _, err := Execute(Options{WorkDir: dir, Pkg: ".", Bundle: true, TargetOS: "linux", TargetArch: "amd64", AppName: "Bad/Name"}); err == nil {
		t.Fatal("expected error for slash in AppName")
	}

	// Spaces in AppName + relative Icon + no-icon omission.
	appDirSp, err := Execute(Options{
		WorkDir:    dir,
		Pkg:        ".",
		Bundle:     true,
		TargetOS:   "linux",
		TargetArch: "amd64",
		AppName:    "My Demo App",
	})
	if err != nil {
		t.Fatalf("Execute linux --bundle with space name failed: %v", err)
	}
	deskSp, err := os.ReadFile(filepath.Join(appDirSp, "My Demo App.desktop"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(deskSp), `Exec="My Demo App" %U`) || strings.Contains(string(deskSp), "\nIcon=") {
		t.Fatalf("unexpected desktop entry for space-named iconless bundle:\n%s", string(deskSp))
	}
	appRun, err := os.ReadFile(filepath.Join(appDirSp, "AppRun"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appRun), `'My Demo App'`) {
		t.Fatalf("expected quoted binary name in AppRun:\n%s", string(appRun))
	}
}

func makeSquarePNGBytes(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			img.SetNRGBA(x, y, color.NRGBA{R: 60, G: 120, B: 220, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestBuildFromEtchJSONAndFeatures(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/manifestapp\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd/app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmd/app/main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets/icon.png"), makeSquarePNGBytes(t, 128), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "locales/en.json"), []byte(`{"hello":"Hello"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "locales/zh-Hans.json"), []byte(`{"hello":"你好"}`), 0o644)

	_ = os.MkdirAll(filepath.Join(dir, "resources/darwin"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "resources/linux"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "resources/common.txt"), []byte("common"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "resources/darwin/mac.txt"), []byte("mac"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "resources/linux/lin.txt"), []byte("lin"), 0o644)

	manifest := `{
  "name": "Manifest Demo",
  "slug": "manifest-demo",
  "id": "com.example.manifestdemo",
  "version": "3.4.5",
  "copyright": "Copyright © 2026 Etch Labs",
  "main": "./cmd/app",
  "out": "dist",
  "icon": "assets/icon.png",
  "i18n": {"dir": "locales", "source": "en"},
  "fileAssociations": [{"ext": ["note"], "name": "Note File", "mimeType": "application/x-note", "role": "Editor"}],
  "macos": {"minVersion": "14.0", "infoPlist": {"LSUIElement": true}}
}`
	if err := os.WriteFile(filepath.Join(dir, "etch.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	appPath, err := Execute(Options{
		WorkDir:  dir,
		Bundle:   true,
		Platform: "darwin/universal",
		Strip:    true,
	})
	if err != nil {
		t.Fatalf("Execute darwin/universal failed: %v", err)
	}
	if !strings.HasSuffix(appPath, filepath.Join("dist", "darwin-universal", "Manifest Demo.app")) {
		t.Fatalf("unexpected bundle path: %s", appPath)
	}
	// Verify auto-generated catalog_gen.go.
	if _, err := os.Stat(filepath.Join(dir, "locales", "catalog_gen.go")); err != nil {
		t.Fatalf("expected auto-generated locales/catalog_gen.go: %v", err)
	}
	// Verify fat universal Mach-O binary.
	binData, err := os.ReadFile(filepath.Join(appPath, "Contents", "MacOS", "Manifest Demo"))
	if err != nil {
		t.Fatal(err)
	}
	if len(binData) < 8 || binary.BigEndian.Uint32(binData[:4]) != 0xcafebabe || binary.BigEndian.Uint32(binData[4:8]) != 2 {
		t.Fatalf("expected universal fat Mach-O with 2 slices")
	}
	// Verify PNG -> ICNS conversion, localizations, and resources.
	for _, rel := range []string{
		"Contents/Resources/AppIcon.icns",
		"Contents/Resources/common.txt",
		"Contents/Resources/mac.txt",
		"Contents/Resources/en.lproj/InfoPlist.strings",
		"Contents/Resources/zh_CN.lproj/InfoPlist.strings",
	} {
		if _, err := os.Stat(filepath.Join(appPath, rel)); err != nil {
			t.Fatalf("missing bundle file %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents/Resources/lin.txt")); !os.IsNotExist(err) {
		t.Fatalf("linux resource should not be copied into darwin bundle")
	}
	plistBytes, err := os.ReadFile(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	plist := string(plistBytes)
	for _, want := range []string{
		"<string>com.example.manifestdemo</string>",
		"<string>14.0</string>",
		"<key>LSUIElement</key>",
		"<true/>",
		"<string>zh_CN</string>",
		"<string>note</string>",
		"<string>Copyright © 2026 Etch Labs</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("Info.plist missing %s:\n%s", want, plist)
		}
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("codesign", "--verify", "--deep", "--strict", appPath).CombinedOutput(); err != nil {
			t.Fatalf("ad-hoc codesign verify failed: %v\n%s", err, out)
		}
	}

	// Verify Windows PNG icon auto-conversion + stale .syso cleanup.
	stale := filepath.Join(dir, "cmd/app/rsrc_etch_stale_windows_amd64.syso")
	if err := os.WriteFile(stale, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	exeOut, err := Execute(Options{
		WorkDir:  dir,
		Bundle:   true,
		Platform: "windows/amd64",
		NoI18n:   true,
	})
	if err != nil {
		t.Fatalf("Execute windows/amd64 failed: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale .syso to be cleaned up")
	}
	pf, err := pe.Open(exeOut)
	if err != nil {
		t.Fatal(err)
	}
	defer pf.Close()
	rsrcData, err := pf.Section(".rsrc").Data()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(rsrcData, utf16Bytes("Copyright © 2026 Etch Labs")) {
		t.Fatalf("expected LegalCopyright in Windows .rsrc")
	}
	// Verify collected resources were copied beside the Windows exe (and non-windows ones excluded).
	winDir := filepath.Dir(exeOut)
	if got, err := os.ReadFile(filepath.Join(winDir, "common.txt")); err != nil || string(got) != "common" {
		t.Fatalf("expected common.txt beside Windows exe, got %q err=%v", string(got), err)
	}
	for _, excluded := range []string{"mac.txt", "lin.txt"} {
		if _, err := os.Stat(filepath.Join(winDir, excluded)); !os.IsNotExist(err) {
			t.Fatalf("non-windows resource %s should not be copied beside Windows exe", excluded)
		}
	}
}

func TestBuildWindowsBundlePropagatesResourceErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/winreserr\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "name": "WinResErr",
  "slug": "winreserr",
  "id": "com.example.winreserr",
  "resources": ["missing-file.dat"]
}`
	if err := os.WriteFile(filepath.Join(dir, "etch.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(Options{
		WorkDir:    dir,
		Bundle:     true,
		Platform:   "windows/amd64",
		NoI18n:     true,
		NoShaders:  true,
	}); err == nil || !strings.Contains(err.Error(), "missing-file.dat") {
		t.Fatalf("expected CollectResources error for missing-file.dat, got %v", err)
	}

	// Copy failure: pre-create a directory blocking the destination resource file.
	if err := os.WriteFile(filepath.Join(dir, "missing-file.dat"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	blockerDir := filepath.Join(dir, "dist", "windows-amd64", "missing-file.dat")
	if err := os.MkdirAll(blockerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(Options{
		WorkDir:    dir,
		Bundle:     true,
		Platform:   "windows/amd64",
		NoI18n:     true,
		NoShaders:  true,
	}); err == nil {
		t.Fatalf("expected copyResources error when destination is a directory")
	}
}

func TestBuildBundleLinuxWithEtchJSONOut(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/linuxmanifest\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "name": "Linux Manifest Demo",
  "slug": "linux-manifest-demo",
  "id": "com.example.linuxmanifest",
  "out": "dist"
}`
	if err := os.WriteFile(filepath.Join(dir, "etch.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	// First build when dist/linux-amd64 does not exist yet must create
	// dist/linux-amd64/<Name>.AppDir (not dist/linux-amd64.AppDir).
	appDir, err := Execute(Options{
		WorkDir:   dir,
		Bundle:    true,
		Platform:  "linux/amd64",
		NoI18n:    true,
		NoShaders: true,
	})
	if err != nil {
		t.Fatalf("Execute linux/amd64 failed: %v", err)
	}
	wantDir := filepath.Join(dir, "dist", "linux-amd64", "Linux Manifest Demo.AppDir")
	if appDir != wantDir {
		t.Fatalf("Linux bundle path = %q, want %q", appDir, wantDir)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist", "linux-amd64.AppDir")); !os.IsNotExist(err) {
		t.Fatalf("unexpected flat dist/linux-amd64.AppDir created")
	}
	if st, err := os.Stat(filepath.Join(appDir, "usr", "bin", "Linux Manifest Demo")); err != nil || st.Size() == 0 {
		t.Fatalf("missing bundled Linux binary: st=%v err=%v", st, err)
	}
}

func TestGateG15AppDirResourcesCoLocatedAndResizedIcon(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/g15\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "resources", "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "resources", "sub", "data.json"), []byte(`{"ok":true}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "icon.png"), makeSquarePNGBytes(t, 128), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "etch.json"), []byte(`{
  "name": "G15App",
  "slug": "g15app",
  "id": "com.example.g15app",
  "icon": "icon.png",
  "out": "dist"
}`), 0o644)

	appDir, err := Execute(Options{
		WorkDir:   dir,
		Bundle:    true,
		Platform:  "linux/amd64",
		NoI18n:    true,
		NoShaders: true,
	})
	if err != nil {
		t.Fatalf("Execute linux AppDir: %v", err)
	}
	// Gate G-15: resources must be co-located beside usr/bin/<name> so paths.Resources finds them.
	gotRes, err := os.ReadFile(filepath.Join(appDir, "usr", "bin", "sub", "data.json"))
	if err != nil || string(gotRes) != `{"ok":true}` {
		t.Fatalf("expected resource in AppDir/usr/bin/sub/data.json, got %q err=%v", string(gotRes), err)
	}
	if _, err := os.Stat(filepath.Join(appDir, "usr", "share", "g15app")); !os.IsNotExist(err) {
		t.Fatalf("unexpected legacy usr/share/g15app directory in AppDir")
	}
	// CLI-14: 128x128 PNG icon must be resized to 256x256 in hicolor/256x256/apps.
	hicolorIcon, err := os.ReadFile(filepath.Join(appDir, "usr", "share", "icons", "hicolor", "256x256", "apps", "G15App.png"))
	if err != nil {
		t.Fatalf("missing hicolor 256x256 icon: %v", err)
	}
	cfgPNG, err := png.DecodeConfig(bytes.NewReader(hicolorIcon))
	if err != nil || cfgPNG.Width != 256 || cfgPNG.Height != 256 {
		t.Fatalf("hicolor 256x256 icon dimensions = %dx%d (err=%v), want 256x256", cfgPNG.Width, cfgPNG.Height, err)
	}
}

func TestCLI05NonBundleOutDirAndMultiTargetOut(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/cli05\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "resources", "windows-amd64"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "resources", "windows-arm64"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "resources", "windows-amd64", "arch.txt"), []byte("amd64"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "resources", "windows-arm64", "arch.txt"), []byte("arm64"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "etch.json"), []byte(`{
  "name": "Cli05",
  "slug": "cli05",
  "id": "com.example.cli05",
  "out": "dist"
}`), 0o644)

	// Bare non-bundle build in etch.json project writes dist/linux-amd64/Cli05 (directory, not flat file).
	binOut, err := Execute(Options{
		WorkDir:   dir,
		Platform:  "linux/amd64",
		NoI18n:    true,
		NoShaders: true,
	})
	if err != nil {
		t.Fatalf("non-bundle Execute linux/amd64: %v", err)
	}
	wantBin := filepath.Join(dir, "dist", "linux-amd64", "Cli05")
	if binOut != wantBin {
		t.Fatalf("non-bundle output = %q, want %q", binOut, wantBin)
	}
	// Subsequent --bundle into the same dist/linux-amd64 must succeed (no ENOTDIR collision).
	appDir, err := Execute(Options{
		WorkDir:   dir,
		Bundle:    true,
		Platform:  "linux/amd64",
		NoI18n:    true,
		NoShaders: true,
	})
	if err != nil {
		t.Fatalf("bundle Execute after non-bundle failed: %v", err)
	}
	if appDir != filepath.Join(dir, "dist", "linux-amd64", "Cli05.AppDir") {
		t.Fatalf("bundle output = %q", appDir)
	}

	// Multi-target -o custom puts each Windows arch and its resources in isolated custom/<os>-<arch>/ dirs.
	res, err := ExecuteAll(Options{
		WorkDir:   dir,
		Out:       "custom",
		Bundle:    true,
		Platform:  "windows/amd64,windows/arm64",
		NoI18n:    true,
		NoShaders: true,
	})
	if err != nil {
		t.Fatalf("multi-target -o custom failed: %v", err)
	}
	if len(res.Artifacts) != 2 {
		t.Fatalf("expected 2 artifacts, got %v", res.Artifacts)
	}
	gotAMD, err := os.ReadFile(filepath.Join(dir, "custom", "windows-amd64", "arch.txt"))
	if err != nil || string(gotAMD) != "amd64" {
		t.Fatalf("windows-amd64 resource = %q err=%v, want amd64", string(gotAMD), err)
	}
	gotARM, err := os.ReadFile(filepath.Join(dir, "custom", "windows-arm64", "arch.txt"))
	if err != nil || string(gotARM) != "arm64" {
		t.Fatalf("windows-arm64 resource = %q err=%v, want arm64", string(gotARM), err)
	}
}
