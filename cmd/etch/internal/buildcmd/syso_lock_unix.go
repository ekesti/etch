//go:build !windows

package buildcmd

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var (
	sysoLockMu sync.Mutex
	sysoLocks  = map[string]*sync.Mutex{}
)

func sysoLockKey(pkgDir, targetArch string) string {
	abs, err := filepath.Abs(pkgDir)
	if err != nil {
		abs = filepath.Clean(pkgDir)
	}
	sum := sha256.Sum256([]byte(abs + "\x00" + targetArch))
	return hex.EncodeToString(sum[:16])
}

func localSysoMutex(key string) *sync.Mutex {
	sysoLockMu.Lock()
	defer sysoLockMu.Unlock()
	m := sysoLocks[key]
	if m == nil {
		m = &sync.Mutex{}
		sysoLocks[key] = m
	}
	return m
}

func lockWindowsSyso(pkgDir, targetArch string) (func(), error) {
	key := sysoLockKey(pkgDir, targetArch)
	mu := localSysoMutex(key)
	mu.Lock()

	lockPath := filepath.Join(os.TempDir(), "etch-syso-"+key+".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		// Fall back to intra-process serialization if TempDir is unavailable.
		return func() { mu.Unlock() }, nil
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return func() { mu.Unlock() }, nil
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		mu.Unlock()
	}, nil
}
