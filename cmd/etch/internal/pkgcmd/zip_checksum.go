package pkgcmd

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// BuildZip creates a zip archive of srcPath (file or directory) at outPath.
func BuildZip(srcPath, outPath string) (retErr error) {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	outFile, err := os.Create(outPath)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(outFile)
	closed := false
	defer func() {
		if retErr != nil {
			if !closed {
				_ = zw.Close()
				_ = outFile.Close()
			}
			_ = os.Remove(outPath)
		}
	}()

	info, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if err := addZipEntry(zw, srcPath, filepath.Base(srcPath), info); err != nil {
			return err
		}
	} else {
		base := filepath.Base(srcPath)
		err = filepath.WalkDir(srcPath, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return werr
			}
			rel, err := filepath.Rel(srcPath, p)
			if err != nil {
				return err
			}
			finfo, err := d.Info()
			if err != nil {
				return err
			}
			return addZipEntry(zw, p, filepath.ToSlash(filepath.Join(base, rel)), finfo)
		})
		if err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = outFile.Close()
		closed = true
		return err
	}
	closed = true
	return outFile.Close()
}

func addZipEntry(zw *zip.Writer, srcPath, archiveName string, info fs.FileInfo) error {
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = archiveName
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(srcPath)
		if err != nil {
			return err
		}
		hdr.Method = zip.Store
		hdr.SetMode(info.Mode())
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, target)
		return err
	}
	hdr.Method = zip.Deflate
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// WriteChecksums computes SHA-256 sums for files and writes SHA256SUMS inside dir.
func WriteChecksums(dir string, files []string) (string, error) {
	sorted := slices.Clone(files)
	slices.SortFunc(sorted, func(a, b string) int {
		return strings.Compare(filepath.Base(a), filepath.Base(b))
	})
	var lines []string
	for _, f := range sorted {
		sum, err := fileSHA256Hex(f)
		if err != nil {
			return "", err
		}
		lines = append(lines, fmt.Sprintf("%s  %s", sum, filepath.Base(f)))
	}
	outPath := filepath.Join(dir, "SHA256SUMS")
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}
	if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return outPath, nil
}

// SanitizeReleaseFilename normalizes characters outside [A-Za-z0-9._-] to '.'
// (matching GitHub Releases asset rewriting).
func SanitizeReleaseFilename(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ('A' <= ch && ch <= 'Z') || ('a' <= ch && ch <= 'z') || ('0' <= ch && ch <= '9') || ch == '.' || ch == '_' || ch == '-' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('.')
		}
	}
	return b.String()
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
