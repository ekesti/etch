package buildcmd

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/i18ncmd"
	"ekesti.dev/etch/cmd/etch/internal/iconcmd"
)

// Options configures `etch build`. Zero values fall back to etch.json and
// project conventions.
type Options struct {
	WorkDir       string
	ConfigPath    string
	Pkg           string
	Out           string
	Tags          string
	LDFlags       string
	Strip         bool
	Bundle        bool
	AppName       string
	BundleID      string
	Version       string
	TargetOS      string
	TargetArch    string
	Platform      string
	Icon          string
	MacOSIcon     string
	Console       bool
	URLSchemes    []string
	NoI18n        bool
	NoShaders     bool
	SkipSign      bool
	Release       bool
	Sign          string
	Notarize      bool
	SkipNotarize  bool
	SkipDMG       bool
	SkipInstaller bool
	UpdateKey     string

	outIsDir bool
}

// Run executes the `etch build` CLI subcommand.
func Run(args []string) int {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	out := fs.String("o", "", "output binary, bundle path, or directory")
	tags := fs.String("tags", "", "build tags forwarded to go build")
	ldflags := fs.String("ldflags", "", "additional ldflags")
	strip := fs.Bool("strip", true, "strip DWARF/symbol tables (-s -w)")
	bundle := fs.Bool("bundle", false, "package output for target OS (.app on macOS, .exe + resources on Windows, .AppDir on Linux)")
	appName := fs.String("name", "", "application display/bundle name (default from etch.json or directory)")
	bundleID := fs.String("id", "", "bundle identifier (default from etch.json or com.ekesti.etch.app)")
	version := fs.String("version", "", "bundle short version string (default from etch.json or 0.1.0)")
	icon := fs.String("icon", "", "application icon (.png, .icns, .ico, .svg, or .icon)")
	console := fs.Bool("console", false, "keep Windows console subsystem instead of -H=windowsgui")
	schemes := fs.String("url-scheme", "", "comma-separated custom URL schemes to register in bundle metadata")
	platform := fs.String("platform", "", "comma-separated target platforms GOOS/GOARCH (e.g. darwin/arm64,darwin/amd64 or darwin/universal)")
	cfgPath := fs.String("config", "", "path to etch.json (default <workdir>/etch.json)")
	noI18n := fs.Bool("no-i18n", false, "skip automatic i18n catalog compilation before building")
	noShaders := fs.Bool("no-shaders", false, "skip automatic *.etch.wgsl AOT shader compilation before building")
	skipSign := fs.Bool("skip-sign", false, "skip code signing and notarization")
	release := fs.Bool("release", false, "build full release deliverables (installers, signed update archives, deltas, manifests, SHA256SUMS)")
	sign := fs.String("sign", "", `macOS signing identity (default $ETCH_APPLE_SIGN_IDENTITY, macos.signingIdentity, or "-" ad-hoc)`)
	notarize := fs.Bool("notarize", false, "notarize macOS .app and .dmg with Apple notary service")
	skipNotarize := fs.Bool("skip-notarize", false, "skip notarization even when macos.notarize is configured")
	skipDMG := fs.Bool("skip-dmg", false, "skip macOS .dmg creation in release mode")
	skipInstaller := fs.Bool("skip-installer", false, "skip Windows NSIS installer creation in release mode")
	updateKey := fs.String("update-key", "", "Ed25519 update private key or key file path (overrides $ETCH_UPDATER_PRIVATE_KEY)")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	pkg := ""
	if fs.NArg() > 0 {
		pkg = fs.Arg(0)
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch build: getwd: %v\n", err)
		return 1
	}

	var schemeList []string
	if raw := strings.TrimSpace(*schemes); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if s := strings.TrimSpace(part); s != "" {
				schemeList = append(schemeList, s)
			}
		}
	}

	opts := Options{
		WorkDir:       wd,
		ConfigPath:    strings.TrimSpace(*cfgPath),
		Pkg:           pkg,
		Out:           strings.TrimSpace(*out),
		Tags:          strings.TrimSpace(*tags),
		LDFlags:       strings.TrimSpace(*ldflags),
		Strip:         *strip,
		Bundle:        *bundle,
		AppName:       strings.TrimSpace(*appName),
		BundleID:      strings.TrimSpace(*bundleID),
		Version:       strings.TrimSpace(*version),
		Platform:      strings.TrimSpace(*platform),
		Icon:          strings.TrimSpace(*icon),
		Console:       *console,
		URLSchemes:    schemeList,
		NoI18n:        *noI18n,
		NoShaders:     *noShaders,
		SkipSign:      *skipSign,
		Release:       *release,
		Sign:          strings.TrimSpace(*sign),
		Notarize:      *notarize,
		SkipNotarize:  *skipNotarize,
		SkipDMG:       *skipDMG,
		SkipInstaller: *skipInstaller,
		UpdateKey:     strings.TrimSpace(*updateKey),
	}
	res, err := ExecuteAll(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch build: %v\n", err)
		return 1
	}
	for _, a := range res.Artifacts {
		fmt.Printf("built %s\n", a)
	}
	return 0
}

func loadManifest(opts Options) (*appconfig.Config, error) {
	if opts.ConfigPath != "" {
		p := opts.ConfigPath
		if !filepath.IsAbs(p) {
			p = filepath.Join(opts.WorkDir, p)
		}
		return appconfig.LoadFile(p)
	}
	return appconfig.Load(opts.WorkDir)
}

func inferAppName(opts Options, cfg *appconfig.Config) string {
	if opts.AppName != "" {
		return opts.AppName
	}
	if cfg != nil && cfg.HasFile() && cfg.Name != "" {
		return cfg.Name
	}
	if opts.Pkg != "" && opts.Pkg != "." {
		base := filepath.Base(strings.TrimSuffix(opts.Pkg, "/"))
		if base != "." && base != ".." && base != "" {
			return base
		}
	}
	return filepath.Base(opts.WorkDir)
}

func effectiveTarget(opts Options) (string, string, error) {
	if opts.Platform != "" {
		goos, goarch, ok := strings.Cut(opts.Platform, "/")
		if !ok || goos == "" || goarch == "" || strings.Contains(goarch, "/") {
			return "", "", fmt.Errorf("invalid -platform %q, want GOOS/GOARCH (or darwin/universal)", opts.Platform)
		}
		return goos, goarch, nil
	}
	goos := strings.TrimSpace(opts.TargetOS)
	if goos == "" {
		goos = strings.TrimSpace(os.Getenv("GOOS"))
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.TargetArch)
	if goarch == "" {
		goarch = strings.TrimSpace(os.Getenv("GOARCH"))
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return goos, goarch, nil
}

// Execute runs a configured Etch build and returns the primary built binary or bundle path.
func Execute(opts Options) (string, error) {
	res, err := ExecuteAll(opts)
	if err != nil {
		return "", err
	}
	return res.Primary, nil
}

// ExecuteAll runs a configured Etch build (single target, multi-target, or full
// release packaging) and returns all built artifacts.
func ExecuteAll(opts Options) (*Result, error) {
	if opts.WorkDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		opts.WorkDir = wd
	}
	cfg, err := loadManifest(opts)
	if err != nil {
		return nil, err
	}

	if opts.Pkg == "" {
		if cfg.HasFile() && cfg.Main != "" {
			opts.Pkg = cfg.Main
		} else {
			opts.Pkg = "."
		}
	}
	if opts.BundleID == "" {
		if cfg.HasFile() && cfg.ID != "" {
			opts.BundleID = cfg.ID
		} else {
			opts.BundleID = "com.ekesti.etch.app"
		}
	}
	if opts.Version == "" {
		if cfg.HasFile() && cfg.Version != "" {
			opts.Version = cfg.Version
		} else {
			opts.Version = "0.1.0"
		}
	}
	opts.Version = strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	if opts.Icon == "" && cfg.HasFile() && cfg.Icon != "" {
		opts.Icon = cfg.ResolvePath(cfg.Icon)
	}
	if opts.MacOSIcon == "" && cfg.HasFile() && cfg.MacOS.Icon != "" {
		opts.MacOSIcon = cfg.ResolvePath(cfg.MacOS.Icon)
	}
	if !opts.Console && cfg.HasFile() && cfg.Windows.Console {
		opts.Console = true
	}
	if len(opts.URLSchemes) == 0 && cfg.HasFile() && len(cfg.URLSchemes) > 0 {
		opts.URLSchemes = append([]string(nil), cfg.URLSchemes...)
	}

	if opts.Icon != "" && !filepath.IsAbs(opts.Icon) {
		opts.Icon = filepath.Join(opts.WorkDir, opts.Icon)
	}
	if opts.MacOSIcon != "" && !filepath.IsAbs(opts.MacOSIcon) {
		opts.MacOSIcon = filepath.Join(opts.WorkDir, opts.MacOSIcon)
	}

	targets, err := parsePlatforms(opts)
	if err != nil {
		return nil, err
	}

	name := inferAppName(opts, cfg)
	if err := validateBundleName(name); err != nil {
		return nil, err
	}

	// Auto-compile i18n catalogs before go build when configured.
	var langs []string
	if cfg != nil && cfg.I18n != nil && !opts.NoI18n {
		dir := cfg.Path(cfg.I18n.Dir)
		srcFile := filepath.Join(dir, cfg.I18n.Source+".json")
		if _, serr := os.Stat(srcFile); serr == nil {
			res, gerr := i18ncmd.Generate(i18ncmd.GenOptions{
				Dir:    dir,
				Source: cfg.I18n.Source,
				Lookup: cfg.I18n.Lookup,
			})
			if gerr != nil {
				return nil, fmt.Errorf("i18n gen: %w", gerr)
			}
			langs = res.Languages
		}
	}
	if len(langs) == 0 && cfg != nil && cfg.I18n != nil {
		langs, _ = cfg.DiscoverLanguages()
	}

	// Auto-compile *.etch.wgsl custom shaders AOT before go build.
	if !opts.NoShaders {
		hasDarwin := slices.ContainsFunc(targets, func(t targetSpec) bool { return t.goos == "darwin" })
		minVer := "13.0"
		if cfg != nil && strings.TrimSpace(cfg.MacOS.MinVersion) != "" {
			minVer = cfg.MacOS.MinVersion
		}
		if _, serr := CompileShaders(ShaderOptions{
			WorkDir:         opts.WorkDir,
			MacOSMinVersion: minVer,
			DisableMTLLib:   !hasDarwin,
			PreserveDarwin:  !hasDarwin,
		}); serr != nil {
			return nil, fmt.Errorf("shaders gen: %w", serr)
		}
	}

	if opts.Release || (opts.Bundle && cfg.Updates != nil) {
		return executeRelease(opts, cfg, name, targets, langs)
	}

	var built []string
	for _, t := range targets {
		targetOpts := opts
		targetOpts.TargetOS = t.goos
		targetOpts.TargetArch = t.goarch
		if strings.HasSuffix(targetOpts.Out, "/") || strings.HasSuffix(targetOpts.Out, string(filepath.Separator)) {
			targetOpts.outIsDir = true
		}
		if targetOpts.Out == "" && cfg.HasFile() && cfg.Out != "" {
			// Inside etch.json ("out": "dist"), write into dist/<os>-<arch>/...
			targetOpts.Out = filepath.Join(cfg.Path(cfg.Out), t.goos+"-"+t.goarch)
			targetOpts.outIsDir = true
		} else if len(targets) > 1 && targetOpts.Out != "" {
			baseOut := targetOpts.Out
			if !filepath.IsAbs(baseOut) {
				baseOut = filepath.Join(targetOpts.WorkDir, baseOut)
			}
			targetOpts.Out = filepath.Join(baseOut, t.goos+"-"+t.goarch)
			targetOpts.outIsDir = true
		}

		ldflags, err := composeLDFlags(targetOpts, cfg, t.String())
		if err != nil {
			return nil, err
		}

		var outPath string
		if targetOpts.Bundle {
			switch t.goos {
			case "darwin":
				outPath, err = buildDarwinAppBundle(targetOpts, cfg, name, ldflags, langs)
			case "windows":
				outPath, err = buildWindowsBundle(targetOpts, cfg, name, ldflags)
			case "linux":
				outPath, err = buildLinuxAppDir(targetOpts, cfg, name, ldflags)
			default:
				return nil, fmt.Errorf("etch build --bundle: unsupported target OS %q (supported: darwin, windows, linux)", t.goos)
			}
			if err != nil {
				return nil, err
			}
			built = append(built, outPath)
			continue
		}

		outPath = targetOpts.Out
		if outPath == "" {
			outPath = filepath.Join(targetOpts.WorkDir, name)
			if t.goos == "windows" && !strings.HasSuffix(strings.ToLower(outPath), ".exe") {
				outPath += ".exe"
			}
		} else {
			if !filepath.IsAbs(outPath) {
				outPath = filepath.Join(targetOpts.WorkDir, outPath)
			}
			st, serr := os.Stat(outPath)
			if targetOpts.outIsDir || (serr == nil && st.IsDir()) || len(targets) > 1 {
				outPath = filepath.Join(outPath, name)
				if t.goos == "windows" && !strings.HasSuffix(strings.ToLower(outPath), ".exe") {
					outPath += ".exe"
				}
			}
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return nil, err
		}
		if t.goos == "darwin" && t.goarch == "universal" {
			if err := buildDarwinUniversalBinary(targetOpts, outPath, ldflags); err != nil {
				return nil, err
			}
		} else if err := runGoBuild(targetOpts.WorkDir, targetOpts.Pkg, outPath, targetOpts.Tags, ldflags, t.goos, t.goarch); err != nil {
			return nil, err
		}
		built = append(built, outPath)
	}
	primary := ""
	if len(built) > 0 {
		primary = built[0]
	}
	return &Result{Primary: primary, Artifacts: built}, nil
}

func buildDarwinUniversalBinary(opts Options, outPath, ldflags string) error {
	armOut := outPath + ".arm64.tmp"
	amdOut := outPath + ".amd64.tmp"
	defer os.Remove(armOut)
	defer os.Remove(amdOut)
	if err := runGoBuild(opts.WorkDir, opts.Pkg, armOut, opts.Tags, ldflags, "darwin", "arm64"); err != nil {
		return err
	}
	if err := runGoBuild(opts.WorkDir, opts.Pkg, amdOut, opts.Tags, ldflags, "darwin", "amd64"); err != nil {
		return err
	}
	return WriteUniversal(outPath, armOut, amdOut)
}

func buildDarwinAppBundle(opts Options, cfg *appconfig.Config, name, ldflags string, langs []string) (string, error) {
	finalDir := opts.Out
	if finalDir == "" {
		finalDir = filepath.Join(opts.WorkDir, name+".app")
	} else {
		if !filepath.IsAbs(finalDir) {
			finalDir = filepath.Join(opts.WorkDir, finalDir)
		}
		st, statErr := os.Stat(finalDir)
		isDir := opts.outIsDir || (statErr == nil && st.IsDir())
		if isDir && !strings.HasSuffix(finalDir, ".app") {
			finalDir = filepath.Join(finalDir, name+".app")
		} else if !strings.HasSuffix(finalDir, ".app") {
			finalDir += ".app"
		}
	}
	if err := os.MkdirAll(filepath.Dir(finalDir), 0o755); err != nil {
		return "", err
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(finalDir), ".staging-app-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	contentsDir := filepath.Join(stageDir, "Contents")
	macOSDir := filepath.Join(contentsDir, "MacOS")
	resDir := filepath.Join(contentsDir, "Resources")
	for _, d := range []string{macOSDir, resDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", err
		}
	}

	binPath := filepath.Join(macOSDir, name)
	if opts.TargetArch == "universal" {
		if err := buildDarwinUniversalBinary(opts, binPath, ldflags); err != nil {
			return "", err
		}
	} else {
		if err := runGoBuild(opts.WorkDir, opts.Pkg, binPath, opts.Tags, ldflags, opts.TargetOS, opts.TargetArch); err != nil {
			return "", err
		}
	}

	var iconFile, iconName string
	if opts.Icon != "" || opts.MacOSIcon != "" {
		minVer := "13.0"
		if cfg != nil && cfg.MacOS.MinVersion != "" {
			minVer = cfg.MacOS.MinVersion
		}
		resIcon, ierr := iconcmd.Resolve(iconcmd.ResolveOptions{
			TargetOS:         "darwin",
			Icon:             opts.Icon,
			MacOSIcon:        opts.MacOSIcon,
			MinSystemVersion: minVer,
			Warn:             func(m string) { fmt.Fprintf(os.Stderr, "etch build: warning: %s\n", m) },
		})
		if ierr != nil {
			return "", ierr
		}
		if len(resIcon.AssetsCar) > 0 {
			if err := os.WriteFile(filepath.Join(resDir, "Assets.car"), resIcon.AssetsCar, 0o644); err != nil {
				return "", err
			}
			iconName = resIcon.IconName
		}
		if len(resIcon.ICNS) > 0 {
			iconFile = resIcon.ICNSName
			if iconFile == "" {
				iconFile = "AppIcon.icns"
			}
			if err := os.WriteFile(filepath.Join(resDir, iconFile), resIcon.ICNS, 0o644); err != nil {
				return "", err
			}
		}
	}

	if cfg != nil {
		resFiles, err := cfg.CollectResources(opts.TargetOS, opts.TargetArch)
		if err != nil {
			return "", err
		}
		if err := copyResources(resFiles, resDir); err != nil {
			return "", err
		}
	}

	if len(langs) > 0 {
		if err := WriteLocalizations(resDir, langs); err != nil {
			return "", err
		}
	}

	plistBytes := BuildInfoPlist(opts, cfg, name, iconFile, iconName, langs)
	if err := os.WriteFile(filepath.Join(contentsDir, "Info.plist"), plistBytes, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(contentsDir, "PkgInfo"), []byte("APPL????"), 0o644); err != nil {
		return "", err
	}

	if runtime.GOOS == "darwin" && !opts.SkipSign {
		if out, serr := exec.Command("codesign", "--force", "--sign", "-", stageDir).CombinedOutput(); serr != nil {
			return "", fmt.Errorf("ad-hoc codesign failed: %w\n%s", serr, strings.TrimSpace(string(out)))
		}
	}

	if err := replacePath(stageDir, finalDir); err != nil {
		return "", err
	}
	return finalDir, nil
}

func buildWindowsBundle(opts Options, cfg *appconfig.Config, name, ldflags string) (string, error) {
	outPath := opts.Out
	if outPath == "" {
		outPath = filepath.Join(opts.WorkDir, name+".exe")
	} else {
		if !filepath.IsAbs(outPath) {
			outPath = filepath.Join(opts.WorkDir, outPath)
		}
		st, statErr := os.Stat(outPath)
		isDir := opts.outIsDir || (statErr == nil && st.IsDir())
		if isDir {
			outPath = filepath.Join(outPath, name+".exe")
		} else if !strings.HasSuffix(strings.ToLower(outPath), ".exe") {
			outPath += ".exe"
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	if !opts.Console && !strings.Contains(ldflags, "-H=") && !strings.Contains(ldflags, "-H ") {
		if ldflags != "" {
			ldflags += " -H=windowsgui"
		} else {
			ldflags = "-H=windowsgui"
		}
	}

	var icoBytes []byte
	if opts.Icon != "" || opts.MacOSIcon != "" {
		resIcon, err := iconcmd.Resolve(iconcmd.ResolveOptions{
			TargetOS:  "windows",
			Icon:      opts.Icon,
			MacOSIcon: opts.MacOSIcon,
		})
		if err != nil {
			return "", err
		}
		icoBytes = resIcon.ICO
	}

	pkgDir, err := resolvePackageDir(opts.WorkDir, opts.Pkg, opts.Tags, opts.TargetOS, opts.TargetArch)
	if err != nil {
		pkgDir = opts.WorkDir
		if opts.Pkg != "" && opts.Pkg != "." {
			cand := opts.Pkg
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(opts.WorkDir, cand)
			}
			if st, serr := os.Stat(cand); serr == nil && st.IsDir() {
				pkgDir = cand
			}
		}
	}

	var displayName, copyright string
	if cfg != nil {
		displayName = cfg.Windows.DisplayName
		copyright = cfg.Copyright
	}
	sysoCleanup, err := writeWindowsSyso(pkgDir, opts.TargetArch, name, displayName, opts.BundleID, opts.Version, copyright, icoBytes)
	if err != nil {
		return "", err
	}
	defer sysoCleanup()

	stageDir, err := os.MkdirTemp(filepath.Dir(outPath), ".staging-win-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	stagedExe := filepath.Join(stageDir, filepath.Base(outPath))
	if err := runGoBuild(opts.WorkDir, opts.Pkg, stagedExe, opts.Tags, ldflags, opts.TargetOS, opts.TargetArch); err != nil {
		return "", err
	}
	if cfg != nil {
		resFiles, err := cfg.CollectResources(opts.TargetOS, opts.TargetArch)
		if err != nil {
			return "", err
		}
		if err := copyResources(resFiles, filepath.Dir(outPath)); err != nil {
			return "", err
		}
	}
	if err := replacePath(stagedExe, outPath); err != nil {
		return "", err
	}
	return outPath, nil
}

func runGoBuild(workDir, pkg, outPath, tags, ldflags, targetOS, targetArch string) error {
	args := []string{"build"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	if ldflags != "" {
		args = append(args, "-ldflags", ldflags)
	}
	args = append(args, "-o", outPath, pkg)

	cmd := exec.Command("go", args...)
	cmd.Dir = workDir
	if targetOS != "" || targetArch != "" {
		env := os.Environ()
		if targetOS != "" {
			env = append(env, "GOOS="+targetOS)
		}
		if targetArch != "" {
			env = append(env, "GOARCH="+targetArch)
		}
		cmd.Env = env
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func replacePath(src, dst string) error {
	old := ""
	if _, err := os.Lstat(dst); err == nil {
		old = filepath.Join(filepath.Dir(dst), fmt.Sprintf(".old-%d-%s", os.Getpid(), filepath.Base(dst)))
		_ = os.RemoveAll(old)
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		if old != "" {
			_ = os.Rename(old, dst)
		}
		return err
	}
	if old != "" {
		_ = os.RemoveAll(old)
	}
	return nil
}

func validateBundleName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("etch build: bundle name must not be empty")
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("etch build: invalid bundle name %q", name)
		}
	}
	return nil
}

func resolvePackageDir(workDir, pkg, tags, targetOS, targetArch string) (string, error) {
	if pkg == "" {
		pkg = "."
	}
	args := []string{"list"}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	args = append(args, "-f", "{{.Dir}}", pkg)
	cmd := exec.Command("go", args...)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "GOOS="+targetOS, "GOARCH="+targetArch)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", fmt.Errorf("empty package dir for %q", pkg)
	}
	return dir, nil
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}
