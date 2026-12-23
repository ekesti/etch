//go:build windows

package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func encodeWinNotify(action uint32, rel string) []byte {
	u16, _ := windows.UTF16FromString(rel)
	if len(u16) > 0 && u16[len(u16)-1] == 0 {
		u16 = u16[:len(u16)-1]
	}
	headerSize := int(unsafe.Offsetof(windows.FileNotifyInformation{}.FileName))
	buf := make([]byte, headerSize+len(u16)*2)
	info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[0]))
	info.NextEntryOffset = 0
	info.Action = action
	info.FileNameLength = uint32(len(u16) * 2)
	if len(u16) > 0 {
		dst := unsafe.Slice(&info.FileName, len(u16))
		copy(dst, u16)
	}
	return buf
}

// TestSYS04WindowsIgnoreEvaluatesDirsWithIsDirTrue verifies SYS-04:
// live directories are passed to ignore(path, true) (not false), allowlist
// predicates do not drop directories, and previously observed ignored
// directories stay ignored on FILE_ACTION_REMOVED.
func TestSYS04WindowsIgnoreEvaluatesDirsWithIsDirTrue(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "pkg")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignoredDir := filepath.Join(root, "node_modules")
	if err := os.Mkdir(ignoredDir, 0o755); err != nil {
		t.Fatal(err)
	}

	w := &Watcher{
		roots: []watchedRoot{{abs: root, real: root}},
		// Allowlist only .go files, plus ignore node_modules directory.
		ignore: func(p string, isDir bool) bool {
			if isDir {
				return filepath.Base(p) == "node_modules"
			}
			return !strings.HasSuffix(p, ".go")
		},
		bufCap:    32,
		events:    make(chan Event, 32),
		notifyCh:  make(chan struct{}, 1),
		overflows: make(map[string]struct{}),
	}
	be := &windowsBackend{w: w}
	knownDirs := map[string]struct{}{}

	// 1. Live directory "pkg" must NOT be dropped by the file-extension allowlist.
	be.parseNotifications(w.roots[0], encodeWinNotify(windows.FILE_ACTION_ADDED, "pkg"), knownDirs)
	evs, _ := w.drainQueue()
	if len(evs) != 1 || evs[0].Path != subDir || !evs[0].IsDir {
		t.Fatalf("live dir event = %+v, want [{Path:%q IsDir:true}]", evs, subDir)
	}

	// 2. Live ignored directory "node_modules" is suppressed and remembered in knownDirs.
	be.parseNotifications(w.roots[0], encodeWinNotify(windows.FILE_ACTION_ADDED, "node_modules"), knownDirs)
	if evs, _ := w.drainQueue(); len(evs) != 0 {
		t.Fatalf("ignored dir emitted events: %+v", evs)
	}

	// 3. Removing "node_modules" after deletion must still classify isDir=true via knownDirs and suppress.
	_ = os.Remove(ignoredDir)
	be.parseNotifications(w.roots[0], encodeWinNotify(windows.FILE_ACTION_REMOVED, "node_modules"), knownDirs)
	if evs, _ := w.drainQueue(); len(evs) != 0 {
		t.Fatalf("removed ignored dir leaked events: %+v", evs)
	}
}
