//go:build !windows

package updater

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func fallbackCacheDirPath(tag string) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("etch-updates-%d-%s", os.Getuid(), tag))
}

func ensureSecureFallbackDir(dir string) string {
	if err := os.MkdirAll(dir, 0o700); err == nil {
		if info, lerr := os.Lstat(dir); lerr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Getuid() {
				if info.Mode().Perm()&0o077 != 0 {
					_ = os.Chmod(dir, 0o700)
				}
				return dir
			}
		}
	}
	if tmp, err := os.MkdirTemp("", "etch-updates-*"); err == nil {
		_ = os.Chmod(tmp, 0o700)
		return tmp
	}
	return dir
}
