package pkgcmd

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/signcmd"
)

// Run executes `etch package`.
func Run(args []string) int {
	fs := flag.NewFlagSet("package", flag.ContinueOnError)
	formats := fs.String("format", "", "comma-separated formats: dmg, tar.gz, deb, rpm, zip (default inferred from artifact)")
	outDir := fs.String("out", "", "output directory (default artifact parent directory)")
	arch := fs.String("arch", runtime.GOARCH, "target architecture label for filenames/deb/rpm (e.g. arm64, amd64, universal)")
	volName := fs.String("volume-name", "", "macOS DMG volume name (default from etch.json or app name)")
	signID := fs.String("sign", "", "signing identity for output package (macOS Developer ID)")
	notarize := fs.Bool("notarize", false, "notarize .app (before DMG) and resulting .dmg")
	checksums := fs.Bool("checksums", false, "write SHA256SUMS manifest in output directory")
	cfgPath := fs.String("config", "", "path to etch.json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "etch package: missing artifact path (usage: etch package [flags] <bundle-or-exe>)")
		return 2
	}
	artifact := strings.TrimSpace(fs.Arg(0))
	if artifact == "" {
		fmt.Fprintln(os.Stderr, "etch package: artifact path must not be empty")
		return 2
	}
	artifact = filepath.Clean(artifact)

	var cfg *appconfig.Config
	var err error
	if strings.TrimSpace(*cfgPath) != "" {
		cfg, err = appconfig.LoadFile(strings.TrimSpace(*cfgPath))
	} else {
		cfg, err = appconfig.Load(".")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "etch package: %v\n", err)
		return 1
	}

	destDir := strings.TrimSpace(*outDir)
	if destDir == "" {
		destDir = filepath.Dir(artifact)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "etch package: %v\n", err)
		return 1
	}

	fmtList := parseFormats(*formats, artifact)
	slug := cfg.Slug
	ver := strings.TrimPrefix(cfg.Version, "v")
	archLabel := strings.TrimSpace(*arch)
	var outputs []string

	for _, f := range fmtList {
		switch f {
		case "dmg":
			dmgName := fmt.Sprintf("%s-%s-%s.dmg", slug, ver, archLabel)
			if archLabel == "universal" || archLabel == "" {
				dmgName = fmt.Sprintf("%s-%s.dmg", slug, ver)
			}
			notaryOpts := signcmd.NotarizeOptions{}
			if cfg.MacOS.Notarize != nil {
				notaryOpts.KeychainProfile = cfg.MacOS.Notarize.KeychainProfile
				notaryOpts.Keychain = cfg.MacOS.Notarize.Keychain
			}
			effSignID := firstNonEmpty(*signID, os.Getenv("ETCH_APPLE_SIGN_IDENTITY"), cfg.MacOS.SigningIdentity)
			out, err := BuildDMG(DMGOptions{
				AppPath:      artifact,
				OutPath:      filepath.Join(destDir, dmgName),
				VolumeName:   firstNonEmpty(*volName, cfg.MacOS.DMGTitle, cfg.Name),
				SignIdentity: effSignID,
				Notarize:     *notarize || cfg.MacOS.Notarize != nil,
				NotaryOpts:   notaryOpts,
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "etch package (dmg): %v\n", err)
				return 1
			}
			outputs = append(outputs, out)
		case "tar.gz":
			tarName := fmt.Sprintf("%s-%s-linux-%s.tar.gz", slug, ver, archLabel)
			out := filepath.Join(destDir, tarName)
			if err := BuildTarGz(artifact, out, slug); err != nil {
				fmt.Fprintf(os.Stderr, "etch package (tar.gz): %v\n", err)
				return 1
			}
			outputs = append(outputs, out)
		case "deb":
			debName := SanitizeReleaseFilename(fmt.Sprintf("%s-%s-linux-%s.deb", slug, debVersion(ver), archLabel))
			out := filepath.Join(destDir, debName)
			if err := BuildDeb(cfg, artifact, archLabel, out); err != nil {
				fmt.Fprintf(os.Stderr, "etch package (deb): %v\n", err)
				return 1
			}
			outputs = append(outputs, out)
		case "rpm":
			rpmArchName, ok := RPMArch(archLabel)
			if !ok {
				fmt.Fprintf(os.Stderr, "etch package (rpm): unsupported RPM architecture %q\n", archLabel)
				return 1
			}
			rpmName := fmt.Sprintf("%s-%s-%s.%s.rpm", slug, RPMVersion(ver), rpmRelease, rpmArchName)
			out := filepath.Join(destDir, rpmName)
			if err := BuildRPM(cfg, artifact, archLabel, out); err != nil {
				fmt.Fprintf(os.Stderr, "etch package (rpm): %v\n", err)
				return 1
			}
			outputs = append(outputs, out)
		case "zip":
			zipName := fmt.Sprintf("%s-%s-%s.zip", slug, ver, archLabel)
			out := filepath.Join(destDir, zipName)
			if err := BuildZip(artifact, out); err != nil {
				fmt.Fprintf(os.Stderr, "etch package (zip): %v\n", err)
				return 1
			}
			outputs = append(outputs, out)
		default:
			fmt.Fprintf(os.Stderr, "etch package: unsupported format %q (supported: dmg, tar.gz, deb, rpm, zip)\n", f)
			return 2
		}
	}

	if *checksums && len(outputs) > 0 {
		sumPath, err := WriteChecksums(destDir, outputs)
		if err != nil {
			fmt.Fprintf(os.Stderr, "etch package (checksums): %v\n", err)
			return 1
		}
		outputs = append(outputs, sumPath)
	}
	for _, p := range outputs {
		fmt.Printf("packaged %s\n", p)
	}
	return 0
}

func parseFormats(raw, artifact string) []string {
	if strings.TrimSpace(raw) != "" {
		var out []string
		for _, p := range strings.Split(raw, ",") {
			if s := strings.TrimSpace(strings.ToLower(p)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	lower := strings.ToLower(artifact)
	switch {
	case strings.HasSuffix(lower, ".app"):
		return []string{"dmg"}
	case strings.HasSuffix(lower, ".appdir"):
		return []string{"tar.gz", "deb"}
	default:
		return []string{"zip"}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
