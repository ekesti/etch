package pkgcmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
)

var debArch = map[string]string{
	"amd64":   "amd64",
	"arm64":   "arm64",
	"386":     "i386",
	"arm":     "armhf",
	"riscv64": "riscv64",
}

// BuildTarGz writes a compressed .tar.gz archive containing appDir under rootName.
func BuildTarGz(appDir, outPath, rootName string) error {
	if rootName == "" {
		rootName = filepath.Base(appDir)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	err = filepath.WalkDir(appDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(appDir, p)
		if err != nil {
			return err
		}
		name := rootName
		if rel != "." {
			name = path.Join(rootName, filepath.ToSlash(rel))
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		var link string
		if info.Mode()&os.ModeSymlink != 0 {
			link, err = os.Readlink(p)
			if err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = name
		hdr.Uid = 0
		hdr.Gid = 0
		hdr.Uname = "root"
		hdr.Gname = "root"
		if d.IsDir() && !strings.HasSuffix(hdr.Name, "/") {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if _, err := tw.Write(data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		tw.Close()
		gz.Close()
		f.Close()
		_ = os.Remove(outPath)
		return err
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		f.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// BuildDeb builds a pure-Go Debian binary package (.deb `ar` archive) from a
// built Linux .AppDir bundle, installing under /opt/<slug> with desktop entry,
// hicolor icon, and /usr/bin symlinks.
func BuildDeb(cfg *appconfig.Config, appDir, goarch, outPath string) error {
	arch, ok := debArch[goarch]
	if !ok {
		return fmt.Errorf("unsupported Debian architecture %q", goarch)
	}
	if cfg == nil {
		cfg = &appconfig.Config{}
		cfg.ApplyDefaults()
	}
	slug := cfg.Slug
	if slug == "" {
		slug = appconfig.Slugify(cfg.Name)
	}
	ver := debVersion(cfg.Version)
	execName := cfg.ExecutableName()

	type debEntry struct {
		tarPath string
		mode    int64
		data    []byte
		link    string
		isDir   bool
	}
	var entries []debEntry
	seenDirs := make(map[string]bool)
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
			dirPath := cur + "/"
			if !seenDirs[dirPath] {
				seenDirs[dirPath] = true
				entries = append(entries, debEntry{tarPath: dirPath, mode: 0o755, isDir: true})
			}
		}
	}
	addFile := func(p string, mode int64, data []byte) {
		if dir := path.Dir(p); dir != "." && dir != "/" {
			addDir(dir)
		}
		entries = append(entries, debEntry{tarPath: p, mode: mode, data: data})
	}
	addLink := func(p, target string) {
		if dir := path.Dir(p); dir != "." && dir != "/" {
			addDir(dir)
		}
		entries = append(entries, debEntry{tarPath: p, mode: 0o777, link: target})
	}

	optDir := "opt/" + slug
	addDir("opt")
	addDir(optDir)

	var md5Lines []string
	var installedKB int64

	// Install binary into /opt/<slug>/<execName>.
	binDir := filepath.Join(appDir, "usr", "bin")
	binSrc := filepath.Join(binDir, execName)
	binData, err := os.ReadFile(binSrc)
	if err != nil {
		return fmt.Errorf("missing AppDir binary %s: %w", binSrc, err)
	}
	addFile(optDir+"/"+execName, 0o755, binData)
	installedKB += int64((len(binData) + 1023) / 1024)
	md5Lines = append(md5Lines, md5Line(optDir+"/"+execName, binData))

	// Copy co-located resources from AppDir/usr/bin/ (excluding the main executable)
	// into /opt/<slug>/ so paths.Get(paths.Resources) resolves them alongside the binary.
	// Also check legacy AppDir/usr/share/<slug>/ as a fallback for pre-existing AppDirs.
	addedOpt := map[string]bool{optDir + "/" + execName: true}
	copyAppDirResources := func(srcRoot string, skipName string) error {
		if _, serr := os.Stat(srcRoot); serr != nil {
			return nil
		}
		return filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || p == srcRoot {
				return werr
			}
			rel, rerr := filepath.Rel(srcRoot, p)
			if rerr != nil {
				return rerr
			}
			slashRel := filepath.ToSlash(rel)
			if skipName != "" && slashRel == skipName {
				return nil
			}
			target := optDir + "/" + slashRel
			if d.IsDir() {
				addDir(target)
				return nil
			}
			if addedOpt[target] {
				return nil
			}
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			info, _ := d.Info()
			mode := int64(0o644)
			if info != nil && info.Mode().Perm()&0o111 != 0 {
				mode = 0o755
			}
			addedOpt[target] = true
			addFile(target, mode, data)
			installedKB += int64((len(data) + 1023) / 1024)
			md5Lines = append(md5Lines, md5Line(target, data))
			return nil
		})
	}
	if err := copyAppDirResources(binDir, execName); err != nil {
		return err
	}
	if err := copyAppDirResources(filepath.Join(appDir, "usr", "share", slug), ""); err != nil {
		return err
	}

	// Desktop file in /usr/share/applications/<slug>.desktop
	if desktopData, err := os.ReadFile(filepath.Join(appDir, execName+".desktop")); err == nil {
		rewritten := strings.ReplaceAll(string(desktopData),
			"Exec="+execName,
			"Exec=/opt/"+slug+"/"+execName)
		rewritten = strings.ReplaceAll(rewritten,
			`Exec="`+execName+`"`,
			`Exec="/opt/`+slug+`/`+execName+`"`)
		desktopPath := "usr/share/applications/" + slug + ".desktop"
		addFile(desktopPath, 0o644, []byte(rewritten))
		installedKB += 1
		md5Lines = append(md5Lines, md5Line(desktopPath, []byte(rewritten)))
	}

	// Hicolor icons from AppDir/usr/share/icons/hicolor/...
	iconRoot := filepath.Join(appDir, "usr", "share", "icons", "hicolor")
	if _, err := os.Stat(iconRoot); err == nil {
		_ = filepath.WalkDir(iconRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return werr
			}
			rel, _ := filepath.Rel(filepath.Join(appDir, "usr"), p)
			target := "usr/" + filepath.ToSlash(rel)
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			addFile(target, 0o644, data)
			installedKB += int64((len(data) + 1023) / 1024)
			md5Lines = append(md5Lines, md5Line(target, data))
			return nil
		})
	}

	cmds := cfg.Linux.Command
	if len(cmds) == 0 {
		cmds = []string{slug}
	}
	for _, cmd := range cmds {
		addLink("usr/bin/"+cmd, "/opt/"+slug+"/"+execName)
	}

	dataTarGz, err := buildDebTarGz(func(tw *tar.Writer) error {
		now := time.Now().UTC()
		for _, e := range entries {
			if e.isDir {
				err := tw.WriteHeader(&tar.Header{
					Name:     e.tarPath,
					Mode:     e.mode,
					Typeflag: tar.TypeDir,
					ModTime:  now,
					Uname:    "root",
					Gname:    "root",
				})
				if err != nil {
					return err
				}
				continue
			}
			if e.link != "" {
				err := tw.WriteHeader(&tar.Header{
					Name:     e.tarPath,
					Mode:     e.mode,
					Typeflag: tar.TypeSymlink,
					Linkname: e.link,
					ModTime:  now,
					Uname:    "root",
					Gname:    "root",
				})
				if err != nil {
					return err
				}
				continue
			}
			err := tw.WriteHeader(&tar.Header{
				Name:     e.tarPath,
				Mode:     e.mode,
				Size:     int64(len(e.data)),
				Typeflag: tar.TypeReg,
				ModTime:  now,
				Uname:    "root",
				Gname:    "root",
			})
			if err != nil {
				return err
			}
			if _, err := tw.Write(e.data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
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
	control := fmt.Sprintf(
		"Package: %s\nVersion: %s\nSection: utils\nPriority: optional\nArchitecture: %s\nMaintainer: %s\nInstalled-Size: %d\nDescription: %s\n",
		slug, ver, arch, maintainer, max(installedKB, int64(1)), desc,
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
			if err := tw.WriteHeader(&tar.Header{
				Name:     f.name,
				Mode:     0o644,
				Size:     int64(len(f.data)),
				Typeflag: tar.TypeReg,
				ModTime:  now,
				Uname:    "root",
				Gname:    "root",
			}); err != nil {
				return err
			}
			if _, err := tw.Write(f.data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	var arBuf bytes.Buffer
	arBuf.WriteString("!<arch>\n")
	writeArMember(&arBuf, "debian-binary", []byte("2.0\n"))
	writeArMember(&arBuf, "control.tar.gz", controlTarGz)
	writeArMember(&arBuf, "data.tar.gz", dataTarGz)
	return os.WriteFile(outPath, arBuf.Bytes(), 0o644)
}

func buildDebTarGz(fn func(*tar.Writer) error) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := fn(tw); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeArMember(dst *bytes.Buffer, name string, data []byte) {
	hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n",
		name, time.Now().Unix(), 0, 0, 0o100644, len(data))
	dst.WriteString(hdr)
	dst.Write(data)
	if len(data)%2 != 0 {
		dst.WriteByte('\n')
	}
}

func md5Line(rel string, data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:]) + "  " + rel
}

func debVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return "0.1.0"
	}
	// Replace hyphen before prerelease tag with ~ so Debian sorts prereleases before final.
	if i := strings.IndexByte(v, '-'); i > 0 {
		return v[:i] + "~" + v[i+1:]
	}
	return v
}
