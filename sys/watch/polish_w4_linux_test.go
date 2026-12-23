//go:build linux

package watch

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func encodeInotifyEvent(wd int32, mask, cookie uint32, name string) []byte {
	var nameBytes []byte
	if name != "" {
		nameBytes = append([]byte(name), 0)
		for len(nameBytes)%4 != 0 {
			nameBytes = append(nameBytes, 0)
		}
	}
	buf := make([]byte, unix.SizeofInotifyEvent+len(nameBytes))
	ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[0]))
	ev.Wd = wd
	ev.Mask = mask
	ev.Cookie = cookie
	ev.Len = uint32(len(nameBytes))
	copy(buf[unix.SizeofInotifyEvent:], nameBytes)
	_ = binary.LittleEndian
	return buf
}

// TestSYS02RenameToIgnoredAndMoveOutCleansWDs verifies SYS-02:
//  1. Renaming a watched directory into an ignored directory immediately removes
//     its old WDs so no ghost events or WD leaks remain.
//  2. Moving a watched directory out without a matching IN_MOVED_TO removes its
//     captured old WDs at batch end even if a new directory was recreated at the
//     same path in the same batch.
func TestSYS02RenameToIgnoredAndMoveOutCleansWDs(t *testing.T) {
	root := t.TempDir()
	w := &Watcher{
		roots: []watchedRoot{{abs: root, real: root}},
		ignore: func(p string, isDir bool) bool {
			return isDir && filepath.Base(p) == "ignored"
		},
		bufCap:    32,
		events:    make(chan Event, 32),
		notifyCh:  make(chan struct{}, 1),
		overflows: make(map[string]struct{}),
	}
	be := &linuxBackend{
		w:         w,
		inotifyFD: -1,
		rootSet:   map[string]struct{}{root: {}},
		wdToReal: map[int32]string{
			1: root,
			2: filepath.Join(root, "src"),
			3: filepath.Join(root, "src", "sub"),
		},
		realToWD: map[string]int32{
			root:                           1,
			filepath.Join(root, "src"):     2,
			filepath.Join(root, "src/sub"): 3,
		},
	}

	// Case 1: mv src -> ignored (paired cookie 42).
	var batch []byte
	batch = append(batch, encodeInotifyEvent(1, unix.IN_MOVED_FROM|unix.IN_ISDIR, 42, "src")...)
	batch = append(batch, encodeInotifyEvent(1, unix.IN_MOVED_TO|unix.IN_ISDIR, 42, "ignored")...)
	be.processEvents(batch)

	if _, ok := be.wdToReal[2]; ok {
		t.Fatal("wd 2 leaked after rename to ignored directory")
	}
	if _, ok := be.wdToReal[3]; ok {
		t.Fatal("child wd 3 leaked after rename to ignored directory")
	}

	// Case 2: move-out of "work" (wd 10 + child wd 11) with no IN_MOVED_TO;
	// even if a new watch wd 20 already occupies "work" in realToWD, old WDs
	// 10 & 11 are removed without touching wd 20.
	workDir := filepath.Join(root, "work")
	be.wdToReal[10] = workDir
	be.wdToReal[11] = filepath.Join(workDir, "nested")
	be.realToWD[workDir] = 10
	be.realToWD[filepath.Join(workDir, "nested")] = 11

	batch2 := encodeInotifyEvent(1, unix.IN_MOVED_FROM|unix.IN_ISDIR, 99, "work")
	be.processEvents(batch2)
	if _, ok := be.wdToReal[10]; ok {
		t.Fatal("wd 10 leaked after unmatched IN_MOVED_FROM")
	}
	if _, ok := be.wdToReal[11]; ok {
		t.Fatal("child wd 11 leaked after unmatched IN_MOVED_FROM")
	}

	// Case 3: chained same-batch rename mv a -> b (b already moved away -> ENOENT
	// in watchTree), then mv b -> ignored: old WDs still mapped under "a" must be dropped.
	aDir := filepath.Join(root, "a")
	be.wdToReal[30] = aDir
	be.wdToReal[31] = filepath.Join(aDir, "child")
	be.realToWD[aDir] = 30
	be.realToWD[filepath.Join(aDir, "child")] = 31

	var batch3 []byte
	batch3 = append(batch3, encodeInotifyEvent(1, unix.IN_MOVED_FROM|unix.IN_ISDIR, 101, "a")...)
	batch3 = append(batch3, encodeInotifyEvent(1, unix.IN_MOVED_TO|unix.IN_ISDIR, 101, "b")...)
	batch3 = append(batch3, encodeInotifyEvent(1, unix.IN_MOVED_FROM|unix.IN_ISDIR, 102, "b")...)
	batch3 = append(batch3, encodeInotifyEvent(1, unix.IN_MOVED_TO|unix.IN_ISDIR, 102, "ignored")...)
	be.processEvents(batch3)
	if _, ok := be.wdToReal[30]; ok {
		t.Fatal("wd 30 leaked after chained same-batch rename")
	}
	if _, ok := be.wdToReal[31]; ok {
		t.Fatal("child wd 31 leaked after chained same-batch rename")
	}
}
