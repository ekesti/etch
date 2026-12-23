package pkgcmd

import (
	"archive/tar"
	"bytes"
	"crypto/md5"
	"encoding/xml"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/image/draw"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/iconcmd"
)

// WriteLinuxDesktopFiles writes the flat self-update Linux metadata files into
// dir: optional <execName>.png, optional <execName>.xml (for app-defined x-
// MIME types), and <execName>.desktop.
func WriteLinuxDesktopFiles(cfg *appconfig.Config, dir, execName, iconPath string) ([]string, error) {
	var files []string
	hasIcon := false
	if strings.TrimSpace(iconPath) != "" {
		resIcon, err := iconcmd.Resolve(iconcmd.ResolveOptions{
			TargetOS: "linux",
			Icon:     iconPath,
		})
		if err != nil {
			return nil, err
		}
		if len(resIcon.PNG) > 0 {
			p := filepath.Join(dir, execName+".png")
			if err := os.WriteFile(p, resIcon.PNG, 0o644); err != nil {
				return nil, err
			}
			files = append(files, p)
			hasIcon = true
		} else if len(resIcon.SVG) > 0 {
			p := filepath.Join(dir, execName+".svg")
			if err := os.WriteFile(p, resIcon.SVG, 0o644); err != nil {
				return nil, err
			}
			files = append(files, p)
			hasIcon = true
		}
	}
	if xmlData := MIMEPackageXML(cfg); xmlData != "" {
		p := filepath.Join(dir, execName+".xml")
		if err := os.WriteFile(p, []byte(xmlData), 0o644); err != nil {
			return nil, err
		}
		files = append(files, p)
	}
	desktopPath := filepath.Join(dir, execName+".desktop")
	if err := os.WriteFile(desktopPath, []byte(LinuxDesktopEntry(cfg, execName, execName, hasIcon)), 0o644); err != nil {
		return nil, err
	}
	files = append(files, desktopPath)
	return files, nil
}

// LinuxDesktopEntry renders a freedesktop.org .desktop file for a Linux app.
func LinuxDesktopEntry(cfg *appconfig.Config, execCmd, iconName string, hasIcon bool) string {
	wmClass := filepath.Base(execCmd)
	quotedExec := desktopExecQuote(execCmd)

	var b strings.Builder
	b.WriteString("[Desktop Entry]\n")
	b.WriteString("Type=Application\n")
	b.WriteString("Name=" + cfg.Name + "\n")
	if cfg.Linux.Comment != "" {
		b.WriteString("Comment=" + cfg.Linux.Comment + "\n")
	}

	var mimes []string
	for _, fa := range cfg.FileAssociations {
		mt, _ := cfg.MimeType(fa)
		if mt != "" && !slices.Contains(mimes, mt) {
			mimes = append(mimes, mt)
		}
	}
	for _, s := range cfg.URLSchemes {
		s = strings.TrimSpace(strings.TrimSuffix(s, "://"))
		if s != "" {
			mt := "x-scheme-handler/" + s
			if !slices.Contains(mimes, mt) {
				mimes = append(mimes, mt)
			}
		}
	}
	if len(mimes) > 0 {
		quotedExec += " %U"
	}
	b.WriteString("Exec=" + quotedExec + "\n")
	if hasIcon && iconName != "" {
		b.WriteString("Icon=" + iconName + "\n")
	} else {
		b.WriteString("Icon=\n")
	}
	cats := cfg.Linux.Categories
	if len(cats) == 0 {
		cats = []string{"Utility"}
	}
	b.WriteString("Categories=" + strings.Join(cats, ";") + ";\n")
	b.WriteString("Terminal=false\n")
	b.WriteString("StartupWMClass=" + wmClass + "\n")
	if len(mimes) > 0 {
		b.WriteString("MimeType=" + strings.Join(mimes, ";") + ";\n")
	}
	return b.String()
}

func desktopExecQuote(s string) string {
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

// MIMEPackageXML returns a shared-mime-info XML document for any app-defined
// unregistered (x-) MIME types in cfg.FileAssociations, or "" if none.
func MIMEPackageXML(cfg *appconfig.Config) string {
	if cfg == nil {
		return ""
	}
	var b strings.Builder
	for _, fa := range cfg.FileAssociations {
		t, defined := cfg.MimeType(fa)
		if !defined || t == "" {
			continue
		}
		fmt.Fprintf(&b, "  <mime-type type=\"%s\">\n", xmlEscapeString(t))
		if fa.Name != "" {
			fmt.Fprintf(&b, "    <comment>%s</comment>\n", xmlEscapeString(fa.Name))
		}
		for _, ext := range fa.Ext {
			fmt.Fprintf(&b, "    <glob pattern=\"*.%s\"/>\n", xmlEscapeString(ext))
		}
		b.WriteString("  </mime-type>\n")
	}
	if b.Len() == 0 {
		return ""
	}
	return "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<mime-info xmlns=\"http://www.freedesktop.org/standards/shared-mime-info\">\n" + b.String() + "</mime-info>\n"
}

func xmlEscapeString(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// BuildDebFlat builds a pure-Go Debian binary package (.deb) from a flat Linux
// staging directory into <stageDir>/<slug>_<debVer>_<debArch>.deb.
func BuildDebFlat(cfg *appconfig.Config, stageDir, execName, goarch string, installed []string, iconPath string) (string, error) {
	arch, ok := debArch[goarch]
	if !ok {
		return "", fmt.Errorf("unsupported Debian architecture %q", goarch)
	}
	if cfg == nil {
		cfg = &appconfig.Config{}
		cfg.ApplyDefaults()
	}
	slug := cfg.Slug
	if slug == "" {
		slug = appconfig.Slugify(cfg.Name)
	}
	ver := debVersionFlat(cfg.Version)

	type debEntry struct {
		tarPath string
		mode    int64
		data    []byte
		link    string
		isDir   bool
	}
	var entries []debEntry
	seenDirs := map[string]bool{}
	addDir := func(p string) {
		p = strings.Trim(path.Clean(p), "/")
		if p == "" || p == "." {
			return
		}
		cur := ""
		for _, part := range strings.Split(p, "/") {
			if cur == "" {
				cur = part
			} else {
				cur += "/" + part
			}
			dp := "./" + cur + "/"
			if !seenDirs[dp] {
				seenDirs[dp] = true
				entries = append(entries, debEntry{tarPath: dp, mode: 0o755, isDir: true})
			}
		}
	}
	addFile := func(p string, mode int64, data []byte) {
		if dir := path.Dir(p); dir != "." && dir != "/" {
			addDir(dir)
		}
		entries = append(entries, debEntry{tarPath: "./" + strings.TrimPrefix(p, "/"), mode: mode, data: data})
	}
	addLink := func(p, target string) {
		if dir := path.Dir(p); dir != "." && dir != "/" {
			addDir(dir)
		}
		entries = append(entries, debEntry{tarPath: "./" + strings.TrimPrefix(p, "/"), mode: 0o777, link: target})
	}

	optDir := "opt/" + slug
	for _, d := range []string{"opt", optDir, "usr", "usr/share", "usr/share/applications"} {
		addDir(d)
	}

	var md5Lines []string
	var totalBytes int64
	for _, entry := range optEntries(installed, execName) {
		full := filepath.Join(stageDir, entry)
		err := filepath.WalkDir(full, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			rel, err := filepath.Rel(stageDir, p)
			if err != nil {
				return err
			}
			target := optDir + "/" + filepath.ToSlash(rel)
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			switch {
			case info.IsDir():
				addDir(target)
			case info.Mode()&os.ModeSymlink != 0:
				link, err := os.Readlink(p)
				if err != nil {
					return err
				}
				addLink(target, link)
			default:
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				mode := int64(0o644)
				if info.Mode().Perm()&0o111 != 0 {
					mode = 0o755
				}
				addFile(target, mode, data)
				totalBytes += int64(len(data))
				md5Lines = append(md5Lines, fmt.Sprintf("%x  %s", md5.Sum(data), target))
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}

	for _, cmd := range cfg.Linux.Command {
		addLink("usr/bin/"+cmd, "../../"+optDir+"/"+execName)
	}
	if xmlData := MIMEPackageXML(cfg); xmlData != "" {
		b := []byte(xmlData)
		target := "usr/share/mime/packages/" + slug + ".xml"
		addFile(target, 0o644, b)
		totalBytes += int64(len(b))
		md5Lines = append(md5Lines, fmt.Sprintf("%x  %s", md5.Sum(b), target))
	}

	icons, err := linuxHicolorIcons(iconPath)
	if err != nil {
		return "", err
	}
	hasIcon := len(icons) > 0
	desktop := []byte(LinuxDesktopEntry(cfg, "/"+optDir+"/"+execName, slug, hasIcon))
	desktopTarget := "usr/share/applications/" + slug + ".desktop"
	addFile(desktopTarget, 0o644, desktop)
	totalBytes += int64(len(desktop))
	md5Lines = append(md5Lines, fmt.Sprintf("%x  %s", md5.Sum(desktop), desktopTarget))

	for _, ic := range icons {
		target := ic.targetPath(slug)
		addFile(target, 0o644, ic.data)
		totalBytes += int64(len(ic.data))
		md5Lines = append(md5Lines, fmt.Sprintf("%x  %s", md5.Sum(ic.data), target))
	}

	dataTarGz, err := buildDebTarGz(func(tw *tar.Writer) error {
		now := time.Now().UTC()
		for _, e := range entries {
			switch {
			case e.isDir:
				if err := tw.WriteHeader(&tar.Header{Name: e.tarPath, Mode: e.mode, Typeflag: tar.TypeDir, ModTime: now, Uname: "root", Gname: "root"}); err != nil {
					return err
				}
			case e.link != "":
				if err := tw.WriteHeader(&tar.Header{Name: e.tarPath, Mode: e.mode, Typeflag: tar.TypeSymlink, Linkname: e.link, ModTime: now, Uname: "root", Gname: "root"}); err != nil {
					return err
				}
			default:
				if err := tw.WriteHeader(&tar.Header{Name: e.tarPath, Mode: e.mode, Size: int64(len(e.data)), Typeflag: tar.TypeReg, ModTime: now, Uname: "root", Gname: "root"}); err != nil {
					return err
				}
				if _, err := tw.Write(e.data); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	maintainer := strings.TrimSpace(cfg.Linux.Maintainer)
	if maintainer == "" {
		maintainer = cfg.PublisherName() + " <noreply@example.com>"
	}
	desc := strings.TrimSpace(cfg.Linux.Comment)
	if desc == "" {
		desc = cfg.Name
	}
	slices.Sort(md5Lines)
	installedKB := max((totalBytes+1023)/1024, int64(1))
	control := fmt.Sprintf(
		"Package: %s\nVersion: %s\nSection: utils\nPriority: optional\nArchitecture: %s\nMaintainer: %s\nInstalled-Size: %d\nDescription: %s\n %s is a desktop application.\n",
		slug, ver, arch, maintainer, installedKB, desc, cfg.Name,
	)
	md5Content := strings.Join(md5Lines, "\n")
	if md5Content != "" {
		md5Content += "\n"
	}

	controlTarGz, err := buildDebTarGz(func(tw *tar.Writer) error {
		now := time.Now().UTC()
		for _, f := range []struct {
			name string
			data []byte
		}{
			{"./control", []byte(control)},
			{"./md5sums", []byte(md5Content)},
		} {
			if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.data)), Typeflag: tar.TypeReg, ModTime: now, Uname: "root", Gname: "root"}); err != nil {
				return err
			}
			if _, err := tw.Write(f.data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	outPath := filepath.Join(stageDir, fmt.Sprintf("%s_%s_%s.deb", slug, ver, arch))
	var arBuf bytes.Buffer
	arBuf.WriteString("!<arch>\n")
	writeArMember(&arBuf, "debian-binary", []byte("2.0\n"))
	writeArMember(&arBuf, "control.tar.gz", controlTarGz)
	writeArMember(&arBuf, "data.tar.gz", dataTarGz)
	return outPath, os.WriteFile(outPath, arBuf.Bytes(), 0o644)
}

func debVersionFlat(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return "0.1.0"
	}
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v = v[:i] + "~" + strings.ReplaceAll(v[i+1:], "-", ".")
	}
	return strings.ReplaceAll(v, "+", "~")
}

func optEntries(installed []string, execName string) []string {
	var out []string
	for _, entry := range installed {
		if strings.HasSuffix(entry, ".desktop") || entry == execName+".png" || entry == execName+".svg" || entry == execName+".xml" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

type hicolorIcon struct {
	subDir string // e.g. "256x256/apps" or "scalable/apps"
	ext    string // ".png" or ".svg"
	data   []byte
}

func (i hicolorIcon) targetPath(slug string) string {
	return "usr/share/icons/hicolor/" + i.subDir + "/" + slug + i.ext
}

func linuxHicolorIcons(iconPath string) ([]hicolorIcon, error) {
	if strings.TrimSpace(iconPath) == "" {
		return nil, nil
	}
	resIcon, err := iconcmd.Resolve(iconcmd.ResolveOptions{
		TargetOS: "linux",
		Icon:     iconPath,
	})
	if err != nil {
		return nil, err
	}
	if len(resIcon.SVG) > 0 {
		return []hicolorIcon{{
			subDir: "scalable/apps",
			ext:    ".svg",
			data:   resIcon.SVG,
		}}, nil
	}
	if len(resIcon.PNG) == 0 {
		return nil, nil
	}
	src, err := png.Decode(bytes.NewReader(resIcon.PNG))
	if err != nil {
		return nil, fmt.Errorf("decode linux icon %s: %w", iconPath, err)
	}
	var out []hicolorIcon
	for _, px := range []int{256, 512} {
		dst := image.NewNRGBA(image.Rect(0, 0, px, px))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
		var b bytes.Buffer
		if err := png.Encode(&b, dst); err != nil {
			return nil, err
		}
		out = append(out, hicolorIcon{
			subDir: fmt.Sprintf("%dx%d/apps", px, px),
			ext:    ".png",
			data:   b.Bytes(),
		})
	}
	return out, nil
}
