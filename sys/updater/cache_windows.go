//go:build windows

package updater

import (
	"os"
	"path/filepath"
)

func fallbackCacheDirPath(tag string) string {
	return filepath.Join(os.TempDir(), "etch-updates-"+tag)
}

func ensureSecureFallbackDir(dir string) string {
	_ = os.MkdirAll(dir, 0o700)
	return dir
}
