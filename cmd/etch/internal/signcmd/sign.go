// Package signcmd implements composable code signing, verification, and
// Apple notarization with environment-driven credentials (no machine-local
// secrets in git manifests).
package signcmd

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
)

const codesignPatience = 15 * time.Second

var codesignWait = func() <-chan time.Time { return time.After(codesignPatience) }

// Options configures `etch sign`.
type Options struct {
	Artifact            string
	Identity            string
	Entitlements        string
	HelperEntitlements  map[string]string
	VerifyOnly          bool
	NoVerify            bool
	WindowsCert         string
	WindowsCertPassword string
	WindowsTimestampURL string
	ConfigPath          string
}

// Run executes `etch sign`.
func Run(args []string) int {
	fsFlag := flag.NewFlagSet("sign", flag.ContinueOnError)
	identity := fsFlag.String("identity", "", `signing identity (default $ETCH_APPLE_SIGN_IDENTITY, macos.signingIdentity, or "-" ad-hoc on macOS)`)
	ent := fsFlag.String("entitlements", "", "macOS entitlements plist path (default from etch.json)")
	verifyOnly := fsFlag.Bool("verify", false, "verify existing signature without re-signing")
	noVerify := fsFlag.Bool("no-verify", false, "skip strict verification after signing")
	winCert := fsFlag.String("cert", "", "Windows code signing certificate (.pfx, default $ETCH_WINDOWS_CERT)")
	winPass := fsFlag.String("cert-password", "", "Windows certificate password (default $ETCH_WINDOWS_CERT_PASSWORD)")
	winTS := fsFlag.String("timestamp-url", "", "RFC 3161 timestamp server URL")
	cfgPath := fsFlag.String("config", "", "path to etch.json")
	if err := fsFlag.Parse(args); err != nil {
		return 2
	}
	if fsFlag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "etch sign: missing artifact path (usage: etch sign [flags] <artifact>)")
		return 2
	}
	opts := Options{
		Artifact:            fsFlag.Arg(0),
		Identity:            strings.TrimSpace(*identity),
		Entitlements:        strings.TrimSpace(*ent),
		VerifyOnly:          *verifyOnly,
		NoVerify:            *noVerify,
		WindowsCert:         strings.TrimSpace(*winCert),
		WindowsCertPassword: *winPass,
		WindowsTimestampURL: strings.TrimSpace(*winTS),
		ConfigPath:          strings.TrimSpace(*cfgPath),
	}
	if err := Sign(opts); err != nil {
		fmt.Fprintf(os.Stderr, "etch sign: %v\n", err)
		return 1
	}
	if opts.VerifyOnly {
		fmt.Printf("verified %s\n", opts.Artifact)
	} else {
		fmt.Printf("signed %s\n", opts.Artifact)
	}
	return 0
}

// Sign signs (or verifies when VerifyOnly is true) a built artifact.
func Sign(opts Options) error {
	if strings.TrimSpace(opts.Artifact) == "" {
		return errors.New("artifact path must not be empty")
	}
	opts.Artifact = filepath.Clean(strings.TrimSpace(opts.Artifact))
	if opts.VerifyOnly {
		return Verify(opts.Artifact)
	}

	var cfg *appconfig.Config
	var err error
	if opts.ConfigPath != "" {
		cfg, err = appconfig.LoadFile(opts.ConfigPath)
	} else {
		cfg, err = appconfig.Load(".")
	}
	if err != nil {
		return err
	}

	ext := strings.ToLower(filepath.Ext(opts.Artifact))
	if runtime.GOOS == "windows" || ext == ".exe" || ext == ".msi" {
		return signWindows(opts)
	}
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("code signing %s requires macOS (codesign) or Windows (signtool)", opts.Artifact)
	}

	identity := opts.Identity
	if identity == "" {
		identity = strings.TrimSpace(os.Getenv("ETCH_APPLE_SIGN_IDENTITY"))
	}
	if identity == "" && cfg != nil {
		identity = strings.TrimSpace(cfg.MacOS.SigningIdentity)
	}
	if identity == "" {
		identity = "-"
	}

	// Disk images (.dmg) and installer packages (.pkg) must not receive app
	// entitlements or --options runtime, while still keeping --timestamp for
	// Developer ID notarization.
	isContainerArtifact := ext == ".dmg" || ext == ".pkg"
	entitlements := ""
	if !isContainerArtifact {
		entitlements = opts.Entitlements
		if entitlements == "" && cfg != nil && cfg.MacOS.Entitlements != "" {
			entitlements = cfg.ResolvePath(cfg.MacOS.Entitlements)
		}
	}
	helpers := opts.HelperEntitlements
	if len(helpers) == 0 && cfg != nil && len(cfg.MacOS.HelperEntitlements) > 0 {
		helpers = make(map[string]string, len(cfg.MacOS.HelperEntitlements))
		for k, v := range cfg.MacOS.HelperEntitlements {
			helpers[filepath.ToSlash(k)] = cfg.ResolvePath(v)
		}
	}

	info, err := os.Stat(opts.Artifact)
	if err != nil {
		return err
	}
	if info.IsDir() {
		absArtifact, err := filepath.Abs(opts.Artifact)
		if err != nil {
			return err
		}
		nested, err := findNestedSignables(absArtifact)
		if err != nil {
			return err
		}
		resDir := filepath.Join(absArtifact, "Contents", "Resources")
		for _, item := range nested {
			helperEnt := lookupHelperEntitlement(resDir, item, helpers)
			args := buildCodesignArgs(item, identity, helperEnt, false)
			if out, cerr := runCodesignWithPatience(filepath.Base(item), identity, args...); cerr != nil {
				return fmt.Errorf("codesign nested %s: %w\n%s", item, cerr, strings.TrimSpace(string(out)))
			}
		}
	}

	args := buildCodesignArgsForArtifact(opts.Artifact, identity, entitlements, false, !isContainerArtifact)
	if out, cerr := runCodesignWithPatience(filepath.Base(opts.Artifact), identity, args...); cerr != nil {
		return fmt.Errorf("codesign %s: %w\n%s", opts.Artifact, cerr, strings.TrimSpace(string(out)))
	}

	if !opts.NoVerify {
		return Verify(opts.Artifact)
	}
	return nil
}

// Verify strictly validates a macOS bundle/binary or Windows Authenticode signature.
func Verify(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("artifact path must not be empty")
	}
	path = filepath.Clean(strings.TrimSpace(path))
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("codesign", "--verify", "--deep", "--strict", path).CombinedOutput()
		if err != nil {
			return fmt.Errorf("codesign verify %s: %w\n%s", path, err, strings.TrimSpace(string(out)))
		}
		return nil
	case "windows":
		signtool, err := findSigntool()
		if err != nil {
			return err
		}
		out, err := exec.Command(signtool, "verify", "/pa", "/v", path).CombinedOutput()
		if err != nil {
			return fmt.Errorf("signtool verify %s: %w\n%s", path, err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("signature verification on %s is only supported on macOS and Windows", runtime.GOOS)
	}
}

func lookupHelperEntitlement(resDir, item string, helpers map[string]string) string {
	if len(helpers) == 0 {
		return ""
	}
	rel, err := filepath.Rel(resDir, item)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return helpers[filepath.ToSlash(rel)]
}

func buildCodesignArgs(path, identity, entitlements string, deep bool) []string {
	return buildCodesignArgsForArtifact(path, identity, entitlements, deep, true)
}

func buildCodesignArgsForArtifact(path, identity, entitlements string, deep, runtimeOpt bool) []string {
	args := []string{"--force"}
	if deep {
		args = append(args, "--deep")
	}
	args = append(args, "--sign", identity)
	if identity != "" && identity != "-" {
		if runtimeOpt {
			args = append(args, "--options", "runtime")
		}
		args = append(args, "--timestamp")
	}
	if entitlements != "" {
		args = append(args, "--entitlements", entitlements)
	}
	return append(args, path)
}

func runCodesignWithPatience(what, identity string, args ...string) ([]byte, error) {
	cmd := exec.Command("codesign", args...)
	if identity == "-" {
		return cmd.CombinedOutput()
	}
	done := make(chan struct{})
	told := make(chan struct{})
	go func() {
		defer close(told)
		select {
		case <-done:
		case <-codesignWait():
			fmt.Fprintf(os.Stderr,
				"etch sign: codesign is still signing %s after %.0fs; it may be waiting on a keychain dialog. Run 'security unlock-keychain' / 'security set-key-partition-list' for non-interactive signing.\n",
				what, codesignPatience.Seconds())
		}
	}()
	out, err := cmd.CombinedOutput()
	close(done)
	<-told
	return out, err
}

func findNestedSignables(bundleDir string) ([]string, error) {
	absBundle, err := filepath.Abs(bundleDir)
	if err != nil {
		return nil, err
	}
	mainExec := ""
	if strings.HasSuffix(absBundle, ".app") {
		base := strings.TrimSuffix(filepath.Base(absBundle), ".app")
		mainExec = filepath.Join(absBundle, "Contents", "MacOS", base)
	}

	var items []string
	err = filepath.WalkDir(absBundle, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || p == absBundle {
			return werr
		}
		if d.Name() == "_CodeSignature" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if d.IsDir() {
			switch ext {
			case ".app", ".appex", ".framework", ".bundle", ".xpc":
				items = append(items, p)
			}
			return nil
		}
		if p == mainExec {
			return nil
		}
		if ext == ".dylib" || ext == ".so" {
			items = append(items, p)
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if info.Mode().Perm()&0o111 != 0 && isMachOFile(p) {
			items = append(items, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Sign deepest items before their enclosing bundles.
	sort.SliceStable(items, func(i, j int) bool {
		di := strings.Count(items[i], string(filepath.Separator))
		dj := strings.Count(items[j], string(filepath.Separator))
		if di != dj {
			return di > dj
		}
		return items[i] < items[j]
	})
	return items, nil
}

func isMachOFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [4]byte
	if _, err := f.Read(buf[:]); err != nil {
		return false
	}
	le := binary.LittleEndian.Uint32(buf[:])
	be := binary.BigEndian.Uint32(buf[:])
	return le == 0xfeedfacf || le == 0xfeedface || be == 0xcafebabe || be == 0xfeedfacf || be == 0xfeedface
}

func signWindows(opts Options) error {
	if runtime.GOOS != "windows" {
		return errors.New("Windows Authenticode signing requires Windows signtool")
	}
	cert := opts.WindowsCert
	if cert == "" {
		cert = strings.TrimSpace(os.Getenv("ETCH_WINDOWS_CERT"))
	}
	if cert == "" {
		return errors.New("missing Windows signing certificate (--cert or $ETCH_WINDOWS_CERT)")
	}
	pass := opts.WindowsCertPassword
	if pass == "" {
		pass = os.Getenv("ETCH_WINDOWS_CERT_PASSWORD")
	}
	ts := opts.WindowsTimestampURL
	if ts == "" {
		ts = strings.TrimSpace(os.Getenv("ETCH_WINDOWS_TIMESTAMP_URL"))
	}
	if ts == "" {
		ts = "http://timestamp.digicert.com"
	}
	signtool, err := findSigntool()
	if err != nil {
		return err
	}
	args := []string{"sign", "/f", cert, "/fd", "sha256", "/tr", ts, "/td", "sha256"}
	if pass != "" {
		args = append(args, "/p", pass)
	}
	args = append(args, opts.Artifact)
	if out, err := exec.Command(signtool, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("signtool failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	if !opts.NoVerify {
		return Verify(opts.Artifact)
	}
	return nil
}

func findSigntool() (string, error) {
	if p, err := exec.LookPath("signtool"); err == nil {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		archDirs := []string{"x64", "arm64", "x86"}
		if runtime.GOARCH == "arm64" {
			archDirs = []string{"arm64", "x64", "x86"}
		}
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			kitsBin := filepath.Join(base, "Windows Kits", "10", "bin")
			for _, arch := range archDirs {
				matches, _ := filepath.Glob(filepath.Join(kitsBin, "*", arch, "signtool.exe"))
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				for _, m := range matches {
					if st, err := os.Stat(m); err == nil && !st.IsDir() {
						return m, nil
					}
				}
				direct := filepath.Join(kitsBin, arch, "signtool.exe")
				if st, err := os.Stat(direct); err == nil && !st.IsDir() {
					return direct, nil
				}
			}
		}
	}
	return "", errors.New("signtool not found in PATH or Windows Kits SDK directories")
}
