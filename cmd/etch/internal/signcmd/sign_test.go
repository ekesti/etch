package signcmd

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestBuildCodesignArgs(t *testing.T) {
	t.Parallel()
	adhoc := buildCodesignArgs("/tmp/Demo.app", "-", "", false)
	if slices.Contains(adhoc, "runtime") || slices.Contains(adhoc, "--timestamp") {
		t.Fatalf("ad-hoc signing should not include hardened runtime or timestamp: %v", adhoc)
	}
	devID := buildCodesignArgs("/tmp/Demo.app", "Developer ID Application: Test (TEAM)", "/tmp/ent.plist", false)
	for _, want := range []string{"--force", "--sign", "Developer ID Application: Test (TEAM)", "--options", "runtime", "--timestamp", "--entitlements", "/tmp/ent.plist", "/tmp/Demo.app"} {
		if !slices.Contains(devID, want) {
			t.Fatalf("Developer ID args missing %q: %v", want, devID)
		}
	}
	// CLI-10: .dmg/.pkg Developer ID signing must omit --options runtime & --entitlements while keeping --timestamp.
	dmgArgs := buildCodesignArgsForArtifact("/tmp/Demo.dmg", "Developer ID Application: Test (TEAM)", "", false, false)
	if slices.Contains(dmgArgs, "--options") || slices.Contains(dmgArgs, "runtime") || slices.Contains(dmgArgs, "--entitlements") {
		t.Fatalf("DMG codesign args must not contain runtime or entitlements: %v", dmgArgs)
	}
	if !slices.Contains(dmgArgs, "--timestamp") {
		t.Fatalf("DMG Developer ID codesign args must retain --timestamp: %v", dmgArgs)
	}
}

func TestNotaryAuthMaterializationAndPrecedence(t *testing.T) {
	pem := "-----BEGIN PRIVATE KEY-----\nTESTKEYDATA\n-----END PRIVATE KEY-----"
	b64 := base64.StdEncoding.EncodeToString([]byte(pem))

	// Base64 key materializes as 0600 temp file and cleans up.
	args, cleanup, err := resolveNotaryAuthArgs(NotarizeOptions{
		Key:    b64,
		KeyID:  "KEY123",
		Issuer: "ISSUER456",
	})
	if err != nil {
		t.Fatalf("resolveNotaryAuthArgs(b64): %v", err)
	}
	var keyPath string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--key" {
			keyPath = args[i+1]
		}
	}
	if keyPath == "" {
		t.Fatalf("missing --key in %v", args)
	}
	st, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat temp .p8: %v", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("temp .p8 permissions = %v, want 0600", st.Mode().Perm())
	}
	data, _ := os.ReadFile(keyPath)
	if string(data) != pem {
		t.Fatalf("decoded key = %q, want %q", string(data), pem)
	}
	cleanup()
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp .p8 cleanup")
	}

	// Missing credentials returns clean error.
	t.Setenv("ETCH_APPLE_API_KEY", "")
	t.Setenv("ETCH_APPLE_API_KEY_ID", "")
	t.Setenv("ETCH_APPLE_ID", "")
	t.Setenv("ETCH_APPLE_KEYCHAIN_PROFILE", "")
	if _, _, err := resolveNotaryAuthArgs(NotarizeOptions{}); err == nil {
		t.Fatal("expected error when no notarization credentials exist")
	}
}

func TestParseNotaryResult(t *testing.T) {
	t.Parallel()
	raw := []byte("Conducting pre-submission checks...\n{\"id\":\"abc-123\",\"message\":\"Package Approved\",\"status\":\"Accepted\"}\n")
	res, ok := parseNotaryResult(raw)
	if !ok || res.ID != "abc-123" || res.Status != "Accepted" {
		t.Fatalf("unexpected parsed result: %+v ok=%v", res, ok)
	}

	// CLI-09: nested JSON object and trailing stderr text must still parse id/status cleanly.
	nested := []byte("Progress...\n{\"id\":\"def-456\",\"status\":\"Invalid\",\"message\":\"Failed\",\"meta\":{\"code\":42}}\nwarning: trailing text\n")
	res2, ok := parseNotaryResult(nested)
	if !ok || res2.ID != "def-456" || res2.Status != "Invalid" {
		t.Fatalf("nested/trailing parseNotaryResult = %+v ok=%v", res2, ok)
	}

	// CLI-09: materializePrivateKey must never echo secret material in errors.
	const secret = "SUPER_SECRET_INVALID_BASE64_TOKEN_!!!"
	_, cleanup, err := materializePrivateKey(secret)
	defer cleanup()
	if err == nil {
		t.Fatal("expected materializePrivateKey error for invalid base64")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("materializePrivateKey leaked secret into error: %v", err)
	}
}

func TestLiveAdHocSignAndNestedHelperOrderOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS codesign verification test")
	}
	dir := t.TempDir()
	modDir := filepath.Join(dir, "src")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/signtest\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(modDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)

	appDir := filepath.Join(dir, "SignDemo.app")
	macOSDir := filepath.Join(appDir, "Contents", "MacOS")
	resBinDir := filepath.Join(appDir, "Contents", "Resources", "bin")
	_ = os.MkdirAll(macOSDir, 0o755)
	_ = os.MkdirAll(resBinDir, 0o755)

	mainBin := filepath.Join(macOSDir, "SignDemo")
	helperBin := filepath.Join(resBinDir, "helper")
	if cmd := exec.Command("go", "build", "-o", mainBin, "."); true {
		cmd.Dir = modDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build main: %v\n%s", err, out)
		}
	}
	if cmd := exec.Command("go", "build", "-o", helperBin, "."); true {
		cmd.Dir = modDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build helper: %v\n%s", err, out)
		}
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleExecutable</key><string>SignDemo</string>
	<key>CFBundleIdentifier</key><string>com.test.signdemo</string>
	<key>CFBundleName</key><string>SignDemo</string>
	<key>CFBundlePackageType</key><string>APPL</string>
</dict></plist>`
	_ = os.WriteFile(filepath.Join(appDir, "Contents", "Info.plist"), []byte(plist), 0o644)

	nested, err := findNestedSignables(appDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(nested) != 1 || !strings.HasSuffix(nested[0], "helper") {
		t.Fatalf("expected helper in nested signables (and not mainExec), got %v", nested)
	}
	if err := Sign(Options{Artifact: appDir, Identity: "-"}); err != nil {
		t.Fatalf("Sign(ad-hoc): %v", err)
	}
	if err := Verify(appDir); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestHelperEntitlementLookupRelativeAppPath(t *testing.T) {
	dir := t.TempDir()
	relApp := filepath.Join("dist", "RelDemo.app")
	helperPath := filepath.Join(dir, relApp, "Contents", "Resources", "bin", "helper.dylib")
	if err := os.MkdirAll(filepath.Dir(helperPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperPath, []byte("stub-dylib"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(dir)

	absArtifact, err := filepath.Abs(relApp)
	if err != nil {
		t.Fatal(err)
	}
	nested, err := findNestedSignables(absArtifact)
	if err != nil {
		t.Fatal(err)
	}
	if len(nested) != 1 {
		t.Fatalf("expected 1 nested signable, got %v", nested)
	}
	resDir := filepath.Join(absArtifact, "Contents", "Resources")
	wantEnt := filepath.Join(dir, "entitlements", "helper.plist")
	got := lookupHelperEntitlement(resDir, nested[0], map[string]string{
		"bin/helper.dylib": wantEnt,
	})
	if got != wantEnt {
		t.Fatalf("lookupHelperEntitlement(%q, %q) = %q, want %q", resDir, nested[0], got, wantEnt)
	}
}

func TestLiveAdHocSignRelativeAppPreservesHelperEntitlementsOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS codesign verification test")
	}
	dir := t.TempDir()
	modDir := filepath.Join(dir, "src")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/relsigntest\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(modDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)

	relApp := filepath.Join("dist", "RelSignDemo.app")
	appDir := filepath.Join(dir, relApp)
	macOSDir := filepath.Join(appDir, "Contents", "MacOS")
	resBinDir := filepath.Join(appDir, "Contents", "Resources", "bin")
	_ = os.MkdirAll(macOSDir, 0o755)
	_ = os.MkdirAll(resBinDir, 0o755)

	mainBin := filepath.Join(macOSDir, "RelSignDemo")
	helperBin := filepath.Join(resBinDir, "helper")
	for _, outPath := range []string{mainBin, helperBin} {
		cmd := exec.Command("go", "build", "-o", outPath, ".")
		cmd.Dir = modDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", outPath, err, out)
		}
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleExecutable</key><string>RelSignDemo</string>
	<key>CFBundleIdentifier</key><string>com.test.relsigndemo</string>
	<key>CFBundleName</key><string>RelSignDemo</string>
	<key>CFBundlePackageType</key><string>APPL</string>
</dict></plist>`
	_ = os.WriteFile(filepath.Join(appDir, "Contents", "Info.plist"), []byte(plist), 0o644)

	entDir := filepath.Join(dir, "entitlements")
	_ = os.MkdirAll(entDir, 0o755)
	entPlist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>com.apple.security.cs.allow-jit</key><true/>
</dict></plist>`
	_ = os.WriteFile(filepath.Join(entDir, "helper.plist"), []byte(entPlist), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "etch.json"), []byte(`{
  "name": "RelSignDemo",
  "id": "com.test.relsigndemo",
  "macos": {
    "helperEntitlements": {
      "bin/helper": "entitlements/helper.plist"
    }
  }
}`), 0o644)

	t.Chdir(dir)

	if err := Sign(Options{Artifact: relApp, Identity: "-"}); err != nil {
		t.Fatalf("Sign(relative %s): %v", relApp, err)
	}
	if err := Verify(relApp); err != nil {
		t.Fatalf("Verify(relative %s): %v", relApp, err)
	}
	out, err := exec.Command("codesign", "-d", "--entitlements", ":-", helperBin).CombinedOutput()
	if err != nil {
		t.Fatalf("codesign dump entitlements: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "com.apple.security.cs.allow-jit") {
		t.Fatalf("expected helper binary to preserve com.apple.security.cs.allow-jit entitlement, got:\n%s", string(out))
	}
}
