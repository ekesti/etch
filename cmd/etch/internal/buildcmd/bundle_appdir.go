package buildcmd

import (
	"bytes"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/iconcmd"
)

func buildLinuxAppDir(opts Options, cfg *appconfig.Config, name, ldflags string) (string, error) {
	finalDir := opts.Out
	if finalDir == "" {
		finalDir = filepath.Join(opts.WorkDir, name+".AppDir")
	} else {
		if !filepath.IsAbs(finalDir) {
			finalDir = filepath.Join(opts.WorkDir, finalDir)
		}
		st, statErr := os.Stat(finalDir)
		isDir := opts.outIsDir || (statErr == nil && st.IsDir())
		if isDir && !strings.HasSuffix(finalDir, ".AppDir") {
			finalDir = filepath.Join(finalDir, name+".AppDir")
		} else if !strings.HasSuffix(finalDir, ".AppDir") {
			finalDir += ".AppDir"
		}
	}
	if err := os.MkdirAll(filepath.Dir(finalDir), 0o755); err != nil {
		return "", err
	}
	stageDir, err := os.MkdirTemp(filepath.Dir(finalDir), ".staging-appdir-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	usrBin := filepath.Join(stageDir, "usr", "bin")
	if err := os.MkdirAll(usrBin, 0o755); err != nil {
		return "", err
	}
	binPath := filepath.Join(usrBin, name)
	if err := runGoBuild(opts.WorkDir, opts.Pkg, binPath, opts.Tags, ldflags, opts.TargetOS, opts.TargetArch); err != nil {
		return "", err
	}

	appRun := fmt.Sprintf("#!/bin/sh\nHERE=\"$(dirname \"$(readlink -f \"$0\")\")\"\nAPP_BIN=\"$HERE/usr/bin/\"%s\nexec \"$APP_BIN\" \"$@\"\n", posixSingleQuote(name))
	if err := os.WriteFile(filepath.Join(stageDir, "AppRun"), []byte(appRun), 0o755); err != nil {
		return "", err
	}

	var iconExt string
	var iconBytes []byte
	if opts.Icon != "" {
		resIcon, err := iconcmd.Resolve(iconcmd.ResolveOptions{
			TargetOS: "linux",
			Icon:     opts.Icon,
		})
		if err != nil {
			return "", err
		}
		var iconSubDir string
		switch {
		case len(resIcon.SVG) > 0:
			iconExt = ".svg"
			iconBytes = resIcon.SVG
			iconSubDir = filepath.Join(stageDir, "usr", "share", "icons", "hicolor", "scalable", "apps")
		case len(resIcon.PNG) > 0:
			iconExt = ".png"
			img, derr := png.Decode(bytes.NewReader(resIcon.PNG))
			if derr != nil {
				return "", fmt.Errorf("decode linux icon %q: %w", opts.Icon, derr)
			}
			var pngBuf bytes.Buffer
			if eerr := png.Encode(&pngBuf, iconcmd.ResizeSquare(img, 256)); eerr != nil {
				return "", fmt.Errorf("encode linux 256x256 icon %q: %w", opts.Icon, eerr)
			}
			iconBytes = pngBuf.Bytes()
			iconSubDir = filepath.Join(stageDir, "usr", "share", "icons", "hicolor", "256x256", "apps")
		default:
			return "", fmt.Errorf("linux AppDir icon %q must be .svg or .png", opts.Icon)
		}
		if err := os.MkdirAll(iconSubDir, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(iconSubDir, name+iconExt), iconBytes, 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(stageDir, name+iconExt), iconBytes, 0o644); err != nil {
			return "", err
		}
	}

	if cfg != nil {
		resFiles, err := cfg.CollectResources(opts.TargetOS, opts.TargetArch)
		if err != nil {
			return "", err
		}
		for _, r := range resFiles {
			if filepath.Clean(filepath.FromSlash(r.RelPath)) == name {
				return "", fmt.Errorf("linux AppDir resource %q collides with executable %q", r.RelPath, name)
			}
		}
		// Co-locate resources alongside usr/bin/<name> so sys/paths.Resources
		// (which resolves to filepath.Dir(os.Executable()) on Linux) finds them
		// directly inside .AppDir / AppImage bundles and BuildDeb packages.
		if err := copyResources(resFiles, usrBin); err != nil {
			return "", err
		}
	}

	desktop := buildLinuxDesktopFile(name, opts.BundleID, iconExt != "", opts.URLSchemes, cfg)
	if err := os.WriteFile(filepath.Join(stageDir, name+".desktop"), []byte(desktop), 0o644); err != nil {
		return "", err
	}

	if err := replacePath(stageDir, finalDir); err != nil {
		return "", err
	}
	return finalDir, nil
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func desktopExecArg(s string) string {
	const reserved = " \t\n\"'\\><~|&;$*?(#)`"
	if !strings.ContainsAny(s, reserved) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\', '$', '`':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}

func buildLinuxDesktopFile(name, bundleID string, hasIcon bool, schemes []string, cfg *appconfig.Config) string {
	var b strings.Builder
	b.WriteString("[Desktop Entry]\n")
	b.WriteString("Type=Application\n")
	fmt.Fprintf(&b, "Name=%s\n", name)
	if cfg != nil && cfg.Linux.Comment != "" {
		fmt.Fprintf(&b, "Comment=%s\n", cfg.Linux.Comment)
	}
	fmt.Fprintf(&b, "Exec=%s %%U\n", desktopExecArg(name))
	if hasIcon {
		fmt.Fprintf(&b, "Icon=%s\n", name)
	}
	if bundleID != "" {
		fmt.Fprintf(&b, "StartupWMClass=%s\n", bundleID)
	}
	cats := []string{"Utility"}
	if cfg != nil && len(cfg.Linux.Categories) > 0 {
		cats = cfg.Linux.Categories
	}
	b.WriteString("Categories=" + strings.Join(cats, ";") + ";\n")

	var mimes []string
	for _, s := range schemes {
		s = strings.TrimSpace(strings.TrimSuffix(s, "://"))
		if s != "" {
			mimes = append(mimes, "x-scheme-handler/"+s)
		}
	}
	if cfg != nil {
		slug := cfg.Slug
		if slug == "" {
			slug = appconfig.Slugify(name)
		}
		for _, fa := range cfg.FileAssociations {
			mt := fa.MimeType
			if mt == "" && len(fa.Ext) > 0 {
				mt = "application/x-" + slug + "-" + strings.ToLower(fa.Ext[0])
			}
			if mt != "" && !slices.Contains(mimes, mt) {
				mimes = append(mimes, mt)
			}
		}
	}
	if len(mimes) > 0 {
		b.WriteString("MimeType=" + strings.Join(mimes, ";") + ";\n")
	}
	return b.String()
}

func copyResources(res []appconfig.Resource, dstDir string) error {
	if len(res) == 0 {
		return nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	for _, r := range res {
		dst := filepath.Join(dstDir, filepath.FromSlash(r.RelPath))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		mode := r.Mode
		if mode == 0 {
			mode = 0o644
		}
		if err := copyFile(r.Src, dst, mode); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
