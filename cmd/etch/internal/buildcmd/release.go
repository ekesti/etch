package buildcmd

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/iconcmd"
	"ekesti.dev/etch/cmd/etch/internal/pkgcmd"
	"ekesti.dev/etch/cmd/etch/internal/signcmd"
	"ekesti.dev/etch/internal/update"
)

// Result holds the outputs produced by ExecuteAll.
type Result struct {
	Primary   string
	Artifacts []string
}

type targetSpec struct {
	goos   string
	goarch string
}

func (t targetSpec) String() string { return t.goos + "-" + t.goarch }

func parsePlatforms(opts Options) ([]targetSpec, error) {
	if strings.TrimSpace(opts.Platform) == "" {
		goos, goarch, err := effectiveTarget(opts)
		if err != nil {
			return nil, err
		}
		return []targetSpec{{goos: goos, goarch: goarch}}, nil
	}
	var out []targetSpec
	for _, raw := range strings.Split(opts.Platform, ",") {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		goos, goarch, ok := strings.Cut(p, "/")
		if !ok || goos == "" || goarch == "" || strings.Contains(goarch, "/") {
			return nil, fmt.Errorf("invalid -platform %q, want GOOS/GOARCH (or darwin/universal)", p)
		}
		out = append(out, targetSpec{goos: goos, goarch: goarch})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("invalid -platform %q: expected at least one GOOS/GOARCH target", opts.Platform)
	}
	return out, nil
}

func executeRelease(opts Options, cfg *appconfig.Config, name string, targets []targetSpec, langs []string) (*Result, error) {
	// Ensure cfg carries effective version, name, slug, and ID for all packagers.
	cfgCopy := *cfg
	cfgCopy.Name = name
	if cfgCopy.Slug == "" {
		cfgCopy.Slug = appconfig.Slugify(name)
	}
	cfgCopy.Version = strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	if cfgCopy.Version == "" {
		cfgCopy.Version = "0.1.0"
	}
	cfgCopy.ID = opts.BundleID
	cfg = &cfgCopy

	// Determine macOS signing & notarization configuration upfront.
	if opts.SkipSign && opts.Notarize {
		return nil, fmt.Errorf("--skip-sign cannot be combined with --notarize")
	}
	signID := cmp.Or(strings.TrimSpace(opts.Sign), strings.TrimSpace(os.Getenv("ETCH_APPLE_SIGN_IDENTITY")), strings.TrimSpace(cfg.MacOS.SigningIdentity), "-")
	wantNotarize := (opts.Notarize || cfg.MacOS.Notarize != nil) && !opts.SkipNotarize && !opts.SkipSign
	hasDarwin := slices.ContainsFunc(targets, func(t targetSpec) bool { return t.goos == "darwin" })
	if hasDarwin && runtime.GOOS == "darwin" && wantNotarize && signID == "-" && strings.TrimSpace(cfg.MacOS.SignCommand) == "" {
		return nil, fmt.Errorf("notarization requires a Developer ID signing identity: set $ETCH_APPLE_SIGN_IDENTITY or macos.signingIdentity, pass --sign, or pass --skip-notarize")
	}

	outRoot := opts.Out
	if outRoot == "" {
		if cfg.HasFile() && cfg.Out != "" {
			outRoot = cfg.Path(cfg.Out)
		} else {
			outRoot = filepath.Join(opts.WorkDir, "dist")
		}
	} else if !filepath.IsAbs(outRoot) {
		outRoot = filepath.Join(opts.WorkDir, outRoot)
	}
	if err := os.MkdirAll(outRoot, 0o755); err != nil {
		return nil, err
	}

	workDir, err := os.MkdirTemp("", "etch-release-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)

	var allArtifacts []string
	var primary string

	for _, t := range targets {
		targetOpts := opts
		targetOpts.TargetOS = t.goos
		targetOpts.TargetArch = t.goarch

		arts, err := buildReleaseTarget(targetOpts, cfg, name, outRoot, workDir, langs, signID, wantNotarize)
		if err != nil {
			return nil, err
		}
		if primary == "" && len(arts) > 0 {
			primary = arts[0]
		}
		allArtifacts = append(allArtifacts, arts...)
	}

	if checksumTargets := filterChecksumTargets(allArtifacts); len(checksumTargets) > 0 {
		sumPath, err := pkgcmd.WriteChecksums(outRoot, checksumTargets)
		if err != nil {
			return nil, fmt.Errorf("writing SHA256SUMS: %w", err)
		}
		allArtifacts = append(allArtifacts, sumPath)
	}

	return &Result{Primary: primary, Artifacts: allArtifacts}, nil
}

func buildReleaseTarget(
	opts Options,
	cfg *appconfig.Config,
	name, outRoot, workDir string,
	langs []string,
	signID string,
	wantNotarize bool,
) ([]string, error) {
	goos, goarch := opts.TargetOS, opts.TargetArch
	target := goos + "-" + goarch

	stage, err := os.MkdirTemp(outRoot, ".staging-"+target+"-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err := os.Chmod(stage, 0o755); err != nil {
		return nil, err
	}

	ldflags, err := composeLDFlags(opts, cfg, target)
	if err != nil {
		return nil, err
	}

	var artifacts []string
	var installed []string

	switch goos {
	case "darwin":
		appPath := filepath.Join(stage, name+".app")
		appOpts := opts
		appOpts.Out = appPath
		appOpts.SkipSign = true // release mode performs full signing below
		builtApp, err := buildDarwinAppBundle(appOpts, cfg, name, ldflags, langs)
		if err != nil {
			return nil, err
		}
		if err := signReleaseDarwinApp(cfg, builtApp, signID, opts.SkipSign, opts.ConfigPath); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, builtApp)
		installed = []string{filepath.Base(builtApp)}

		notaryOpts := signcmd.NotarizeOptions{}
		if cfg.MacOS.Notarize != nil {
			notaryOpts.KeychainProfile = cfg.MacOS.Notarize.KeychainProfile
			notaryOpts.Keychain = cfg.MacOS.Notarize.Keychain
		}

		switch {
		case opts.SkipDMG:
			if wantNotarize && runtime.GOOS == "darwin" {
				na := notaryOpts
				na.Artifact = builtApp
				if err := signcmd.Notarize(na); err != nil {
					return nil, err
				}
			}
		case runtime.GOOS != "darwin":
			fmt.Fprintf(os.Stderr, "etch build: warning: skipping .dmg for %s: disk images require macOS\n", target)
		default:
			dmgName := fmt.Sprintf("%s-%s-%s.dmg", cfg.Slug, cfg.Version, goarch)
			if goarch == "universal" {
				dmgName = fmt.Sprintf("%s-%s.dmg", cfg.Slug, cfg.Version)
			}
			dmgSignID := signID
			if opts.SkipSign {
				dmgSignID = ""
			}
			dmgOut, err := pkgcmd.BuildDMG(pkgcmd.DMGOptions{
				AppPath:      builtApp,
				OutPath:      filepath.Join(stage, dmgName),
				VolumeName:   cmp.Or(cfg.MacOS.DMGTitle, cfg.Name),
				SignIdentity: dmgSignID,
				Notarize:     wantNotarize,
				NotaryOpts:   notaryOpts,
			})
			if err != nil {
				return nil, err
			}
			artifacts = append(artifacts, dmgOut)
		}

		updFiles, err := writeUpdateArtifacts(cfg, opts, stage, target, installed)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, updFiles...)

	case "windows":
		winLDFlags := ldflags
		if !opts.Console && !strings.Contains(winLDFlags, "-H=") && !strings.Contains(winLDFlags, "-H ") {
			if winLDFlags != "" {
				winLDFlags += " -H=windowsgui"
			} else {
				winLDFlags = "-H=windowsgui"
			}
		}
		exeName := name + ".exe"
		exePath := filepath.Join(stage, exeName)
		if err := buildWindowsExecutable(opts, cfg, name, exePath, winLDFlags); err != nil {
			return nil, err
		}
		resFiles, err := cfg.CollectResources(goos, goarch)
		if err != nil {
			return nil, err
		}
		if err := copyResources(resFiles, stage); err != nil {
			return nil, err
		}
		if !opts.SkipSign && runtime.GOOS == "windows" && strings.TrimSpace(os.Getenv("ETCH_WINDOWS_CERT")) != "" {
			if err := signcmd.Sign(signcmd.Options{Artifact: exePath, ConfigPath: opts.ConfigPath}); err != nil {
				return nil, err
			}
		}
		artifacts = append(artifacts, exePath)

		installed, err = recordInstalledFiles(stage)
		if err != nil {
			return nil, err
		}

		var builtSetup bool
		if !opts.SkipInstaller {
			setupPath, err := pkgcmd.WriteNSISInstaller(cfg, stage, workDir, exeName, goarch, installed, opts.Icon)
			if err != nil {
				return nil, err
			}
			if setupPath == "" {
				fmt.Fprintf(os.Stderr, "etch build: warning: skipping Windows installer for %s: makensis not found (install NSIS or pass --skip-installer)\n", target)
			} else {
				if !opts.SkipSign && runtime.GOOS == "windows" && strings.TrimSpace(os.Getenv("ETCH_WINDOWS_CERT")) != "" {
					if err := signcmd.Sign(signcmd.Options{Artifact: setupPath, ConfigPath: opts.ConfigPath}); err != nil {
						return nil, err
					}
				}
				artifacts = append(artifacts, setupPath)
				builtSetup = true
			}
		}

		updFiles, err := writeUpdateArtifacts(cfg, opts, stage, target, installed)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, updFiles...)

		if cfg.Updates != nil && builtSetup {
			ps1Path, err := pkgcmd.WriteInstallPS1(cfg, stage)
			if err != nil {
				return nil, err
			}
			artifacts = append(artifacts, ps1Path)
		}

	case "linux":
		execName := cfg.Slug
		exePath := filepath.Join(stage, execName)
		if err := runGoBuild(opts.WorkDir, opts.Pkg, exePath, opts.Tags, ldflags, goos, goarch); err != nil {
			return nil, err
		}
		if err := os.Chmod(exePath, 0o755); err != nil {
			return nil, err
		}
		desktopFiles, err := pkgcmd.WriteLinuxDesktopFiles(cfg, stage, execName, opts.Icon)
		if err != nil {
			return nil, err
		}
		resFiles, err := cfg.CollectResources(goos, goarch)
		if err != nil {
			return nil, err
		}
		if err := copyResources(resFiles, stage); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, exePath)
		artifacts = append(artifacts, desktopFiles...)

		installed, err = recordInstalledFiles(stage)
		if err != nil {
			return nil, err
		}

		if cfg.Linux.BuildsFormat("deb") {
			debPath, err := pkgcmd.BuildDebFlat(cfg, stage, execName, goarch, installed, opts.Icon)
			if err != nil {
				return nil, err
			}
			artifacts = append(artifacts, debPath)
		}
		if _, ok := pkgcmd.RPMArch(goarch); ok && cfg.Linux.BuildsFormat("rpm") {
			rpmPath, err := pkgcmd.BuildRPMFlat(cfg, stage, execName, goarch, installed, opts.Icon)
			if err != nil {
				return nil, err
			}
			artifacts = append(artifacts, rpmPath)
		}

		updFiles, err := writeUpdateArtifacts(cfg, opts, stage, target, installed)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, updFiles...)

		shPath, err := pkgcmd.WriteInstallScript(pkgcmd.InstallScriptOptions{
			Config:  cfg,
			Channel: effectiveChannel(cfg.Updates, cfg.Version),
		}, stage)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, shPath)

	default:
		return nil, fmt.Errorf("etch build --release: unsupported target OS %q (supported: darwin, windows, linux)", goos)
	}

	finalDir := filepath.Join(outRoot, target)
	if err := replacePath(stage, finalDir); err != nil {
		return nil, err
	}
	for i, a := range artifacts {
		artifacts[i] = filepath.Join(finalDir, filepath.Base(a))
	}
	return artifacts, nil
}

func composeLDFlags(opts Options, cfg *appconfig.Config, target string) (string, error) {
	var parts []string
	if opts.Strip {
		parts = append(parts, "-s -w")
	}
	if opts.Bundle || opts.Release {
		if pkg := packageLDFlags(opts, cfg); pkg != "" {
			parts = append(parts, pkg)
		}
	}
	if cfg != nil && cfg.Updates != nil {
		upd, err := updateLDFlags(cfg, target, opts.Version, opts.BundleID)
		if err != nil {
			return "", err
		}
		if upd != "" {
			parts = append(parts, upd)
		}
	}
	if strings.TrimSpace(opts.LDFlags) != "" {
		parts = append(parts, strings.TrimSpace(opts.LDFlags))
	}
	return strings.Join(parts, " "), nil
}

func signReleaseDarwinApp(cfg *appconfig.Config, appPath, signID string, skipSign bool, configPath string) error {
	if skipSign {
		return nil
	}
	if cmdTmpl := strings.TrimSpace(cfg.MacOS.SignCommand); cmdTmpl != "" {
		return runSignCommand(cfg.Root(), cmdTmpl, appPath)
	}
	if runtime.GOOS != "darwin" {
		return nil
	}
	if signID == "" || signID == "-" {
		if out, err := exec.Command("codesign", "--force", "--sign", "-", appPath).CombinedOutput(); err != nil {
			return fmt.Errorf("ad-hoc codesign failed: %w\n%s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return signcmd.Sign(signcmd.Options{
		Artifact:   appPath,
		Identity:   signID,
		ConfigPath: configPath,
	})
}

func runSignCommand(workDir, tmpl, appPath string) error {
	cmdLine := strings.ReplaceAll(tmpl, "%1", appPath)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/c", cmdLine)
	} else {
		cmd = exec.Command("/bin/sh", "-c", cmdLine)
	}
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "ETCH_SIGN_ARTIFACT="+appPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("macos.signCommand failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func buildWindowsExecutable(opts Options, cfg *appconfig.Config, name, outPath, ldflags string) error {
	var icoBytes []byte
	if opts.Icon != "" || opts.MacOSIcon != "" {
		resIcon, err := iconcmd.Resolve(iconcmd.ResolveOptions{
			TargetOS:  "windows",
			Icon:      opts.Icon,
			MacOSIcon: opts.MacOSIcon,
		})
		if err != nil {
			return err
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
		displayName = cfg.WindowsDisplayName()
		copyright = cfg.Copyright
	}
	sysoCleanup, err := writeWindowsSyso(pkgDir, opts.TargetArch, name, displayName, opts.BundleID, opts.Version, copyright, icoBytes)
	if err != nil {
		return err
	}
	defer sysoCleanup()

	return runGoBuild(opts.WorkDir, opts.Pkg, outPath, opts.Tags, ldflags, opts.TargetOS, opts.TargetArch)
}

func recordInstalledFiles(stage string) ([]string, error) {
	all, err := os.ReadDir(stage)
	if err != nil {
		return nil, err
	}
	var installed []string
	for _, e := range all {
		installed = append(installed, e.Name())
	}
	if err := update.WriteFileList(stage, installed); err != nil {
		return nil, err
	}
	return append(installed, update.FileList), nil
}

// filterChecksumTargets selects deliverables for SHA256SUMS, deduplicating
// root scripts (install.sh, install.ps1) across multi-arch builds and matching
// release pipeline expectations.
func filterChecksumTargets(artifacts []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, a := range artifacts {
		info, err := os.Stat(a)
		if err != nil || info.IsDir() {
			continue
		}
		name := filepath.Base(a)
		if !isChecksumTargetName(name) || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, a)
	}
	return out
}

func isChecksumTargetName(name string) bool {
	switch name {
	case pkgcmd.InstallScriptName, pkgcmd.InstallPS1Name:
		return true
	}
	switch {
	case strings.HasSuffix(name, ".dmg"),
		strings.HasSuffix(name, ".exe") && strings.Contains(name, pkgcmd.InstallerMark),
		strings.HasSuffix(name, ".deb"),
		strings.HasSuffix(name, ".rpm"),
		strings.HasSuffix(name, ".tar.gz"),
		strings.HasSuffix(name, ".tar.zst"),
		strings.HasSuffix(name, ".delta"):
		return true
	}
	return false
}
