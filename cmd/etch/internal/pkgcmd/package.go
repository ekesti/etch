package pkgcmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/clierr"
	"ekesti.dev/etch/cmd/etch/internal/signcmd"
)

// Options configures `etch package`.
type Options struct {
	Artifact   string
	Format     string
	Out        string
	Arch       string
	VolumeName string
	Sign       string
	ConfigPath string
	Notarize   bool
	Checksums  bool
	Warn       func(string)
}

// Package creates distributables and returns their paths, with SHA256SUMS last if requested.
func Package(opts Options) ([]string, error) {
	artifact := filepath.Clean(strings.TrimSpace(opts.Artifact))

	var cfg *appconfig.Config
	var err error
	if cfgPath := strings.TrimSpace(opts.ConfigPath); cfgPath != "" {
		cfg, err = appconfig.LoadFile(cfgPath)
	} else {
		cfg, err = appconfig.Load(".")
	}
	if err != nil {
		return nil, err
	}

	destDir := strings.TrimSpace(opts.Out)
	if destDir == "" {
		destDir = filepath.Dir(artifact)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}

	fmtList := parseFormats(opts.Format, artifact)
	slug := cfg.Slug
	ver := strings.TrimPrefix(cfg.Version, "v")
	archLabel := strings.TrimSpace(opts.Arch)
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
			effSignID := firstNonEmpty(opts.Sign, os.Getenv("ETCH_APPLE_SIGN_IDENTITY"), cfg.MacOS.SigningIdentity)
			out, err := BuildDMG(DMGOptions{
				AppPath:      artifact,
				OutPath:      filepath.Join(destDir, dmgName),
				VolumeName:   firstNonEmpty(opts.VolumeName, cfg.MacOS.DMGTitle, cfg.Name),
				SignIdentity: effSignID,
				Notarize:     opts.Notarize || cfg.MacOS.Notarize != nil,
				NotaryOpts:   notaryOpts,
				Warn:         opts.Warn,
			})
			if err != nil {
				return nil, fmt.Errorf("dmg: %w", err)
			}
			outputs = append(outputs, out)
		case "tar.gz":
			tarName := fmt.Sprintf("%s-%s-linux-%s.tar.gz", slug, ver, archLabel)
			out := filepath.Join(destDir, tarName)
			if err := BuildTarGz(artifact, out, slug); err != nil {
				return nil, fmt.Errorf("tar.gz: %w", err)
			}
			outputs = append(outputs, out)
		case "deb":
			debName := SanitizeReleaseFilename(fmt.Sprintf("%s-%s-linux-%s.deb", slug, debVersion(ver), archLabel))
			out := filepath.Join(destDir, debName)
			if err := BuildDeb(cfg, artifact, archLabel, out); err != nil {
				return nil, fmt.Errorf("deb: %w", err)
			}
			outputs = append(outputs, out)
		case "rpm":
			rpmArchName, ok := RPMArch(archLabel)
			if !ok {
				return nil, fmt.Errorf("unsupported RPM architecture %q", archLabel)
			}
			rpmName := fmt.Sprintf("%s-%s-%s.%s.rpm", slug, RPMVersion(ver), rpmRelease, rpmArchName)
			out := filepath.Join(destDir, rpmName)
			if err := BuildRPM(cfg, artifact, archLabel, out); err != nil {
				return nil, fmt.Errorf("rpm: %w", err)
			}
			outputs = append(outputs, out)
		case "zip":
			zipName := fmt.Sprintf("%s-%s-%s.zip", slug, ver, archLabel)
			out := filepath.Join(destDir, zipName)
			if err := BuildZip(artifact, out); err != nil {
				return nil, fmt.Errorf("zip: %w", err)
			}
			outputs = append(outputs, out)
		default:
			return nil, clierr.Usage(fmt.Sprintf("unsupported format %q (supported: dmg, tar.gz, deb, rpm, zip)", f))
		}
	}

	if opts.Checksums && len(outputs) > 0 {
		sumPath, err := WriteChecksums(destDir, outputs)
		if err != nil {
			return nil, fmt.Errorf("checksums: %w", err)
		}
		outputs = append(outputs, sumPath)
	}
	return outputs, nil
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
