//go:build windows

package watch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winBufferSize = 64 * 1024

	winNotifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
		windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_ATTRIBUTES |
		windows.FILE_NOTIFY_CHANGE_SIZE |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
		windows.FILE_NOTIFY_CHANGE_CREATION |
		windows.FILE_NOTIFY_CHANGE_SECURITY
)

type winRootWatch struct {
	root    watchedRoot
	handle  windows.Handle
	ioEvent windows.Handle
}

type windowsBackend struct {
	w         *Watcher
	stopEvent windows.Handle
	watches   []winRootWatch
	stopping  atomic.Bool
	remaining atomic.Int32
	errMu     sync.Mutex
	firstErr  error
	wg        sync.WaitGroup
}

func backendSupported() bool      { return true }
func backendNativeCoalesce() bool { return false }

func startBackend(w *Watcher, _ config) (backend, error) {
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("watch: CreateEvent: %w", err)
	}

	watches := make([]winRootWatch, 0, len(w.roots))
	cleanup := func() {
		for _, rw := range watches {
			if rw.ioEvent != 0 {
				_ = windows.CloseHandle(rw.ioEvent)
			}
			if rw.handle != 0 && rw.handle != windows.InvalidHandle {
				_ = windows.CloseHandle(rw.handle)
			}
		}
		_ = windows.CloseHandle(stopEvent)
	}

	for _, r := range w.roots {
		pathPtr, err := windows.UTF16PtrFromString(r.real)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("watch: invalid path %q: %w", r.abs, err)
		}
		h, err := windows.CreateFile(
			pathPtr,
			windows.FILE_LIST_DIRECTORY,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err != nil {
			cleanup()
			if errors.Is(err, windows.ERROR_TOO_MANY_OPEN_FILES) {
				return nil, fmt.Errorf("%w: open %q: %w", ErrWatchLimit, r.abs, err)
			}
			return nil, fmt.Errorf("watch: open %q: %w", r.abs, err)
		}
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(h)
			cleanup()
			return nil, fmt.Errorf("watch: CreateEvent: %w", err)
		}
		watches = append(watches, winRootWatch{
			root:    r,
			handle:  h,
			ioEvent: ev,
		})
	}

	be := &windowsBackend{
		w:         w,
		stopEvent: stopEvent,
		watches:   watches,
	}
	be.remaining.Store(int32(len(watches)))

	ready := make(chan error, len(be.watches))
	for i := range be.watches {
		be.wg.Add(1)
		go be.watchRoot(&be.watches[i], ready)
	}
	var startErr error
	for range be.watches {
		if err := <-ready; err != nil && startErr == nil {
			startErr = err
		}
	}
	if startErr != nil {
		_ = be.close()
		return nil, startErr
	}
	return be, nil
}

const maxWinKnownDirs = 4096

func (b *windowsBackend) watchRoot(rw *winRootWatch, ready chan<- error) {
	// Keep the goroutine pinned to one OS thread while overlapped I/O is
	// pending: Windows cancels a thread's in-flight overlapped requests if the
	// issuing OS thread exits.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Defer wg.Done BEFORE handle cleanup so LIFO closes and zeroes rw.handle
	// and rw.ioEvent strictly before wg.Wait() returns in b.close() (preventing
	// double-closing reused Win32 handles and releasing deleted-root locks
	// immediately instead of holding STATUS_DELETE_PENDING until Watcher.Close).
	defer b.wg.Done()

	buf := make([]byte, winBufferSize)
	ov := new(windows.Overlapped)
	handles := [2]windows.Handle{b.stopEvent, rw.ioEvent}
	knownDirs := make(map[string]struct{})

	armed := false
	signalReady := func(err error) {
		if !armed {
			armed = true
			ready <- err
		}
	}

	var rootErr error
	defer func() {
		if rw.ioEvent != 0 {
			_ = windows.CloseHandle(rw.ioEvent)
			rw.ioEvent = 0
		}
		if rw.handle != 0 && rw.handle != windows.InvalidHandle {
			_ = windows.CloseHandle(rw.handle)
			rw.handle = 0
		}
		signalReady(nil)
		if rootErr != nil && !b.stopping.Load() {
			// Notify consumers immediately when one root fails while sibling
			// roots remain active (matching macOS RootChanged / Linux DELETE_SELF).
			b.w.push(Event{
				Path:     rw.root.abs,
				Op:       OpRemove | OpOverflow,
				IsDir:    true,
				Overflow: true,
			})
			b.errMu.Lock()
			if b.firstErr == nil {
				b.firstErr = rootErr
			}
			b.errMu.Unlock()
		}
		if b.remaining.Add(-1) == 0 && !b.stopping.Load() {
			b.errMu.Lock()
			err := b.firstErr
			b.errMu.Unlock()
			if err != nil {
				b.w.fail(err)
			}
		}
	}()

	cancelOverlapped := func() {
		_ = windows.CancelIoEx(rw.handle, ov)
		var ignored uint32
		_ = windows.GetOverlappedResult(rw.handle, ov, &ignored, true)
		runtime.KeepAlive(buf)
		runtime.KeepAlive(ov)
	}

	for {
		if b.stopping.Load() {
			return
		}
		if err := windows.ResetEvent(rw.ioEvent); err != nil {
			err = fmt.Errorf("watch: ResetEvent: %w", err)
			if !armed {
				signalReady(err)
				return
			}
			rootErr = err
			return
		}
		*ov = windows.Overlapped{HEvent: rw.ioEvent}

		var retLen uint32
		err := windows.ReadDirectoryChanges(
			rw.handle,
			&buf[0],
			uint32(len(buf)),
			true,
			winNotifyFilter,
			&retLen,
			ov,
			0,
		)
		if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
			if errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) {
				b.emitOverflow(rw.root.abs)
				continue
			}
			if b.stopping.Load() || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
				return
			}
			err = fmt.Errorf("watch: ReadDirectoryChanges(%q): %w", rw.root.abs, err)
			if !armed {
				signalReady(err)
				return
			}
			rootErr = err
			return
		}
		signalReady(nil)

		idx, waitErr := windows.WaitForMultipleObjects(handles[:], false, windows.INFINITE)
		if waitErr != nil {
			// Overlapped ReadDirectoryChanges is still in flight; cancel and
			// drain completion before closing rw.handle or freeing buf/ov.
			cancelOverlapped()
			if !b.stopping.Load() {
				rootErr = fmt.Errorf("watch: WaitForMultipleObjects: %w", waitErr)
			}
			return
		}
		if idx == windows.WAIT_OBJECT_0 {
			// Stop requested: cancel the in-flight overlapped request and wait
			// for the kernel to release ov and buf before returning.
			cancelOverlapped()
			return
		}

		var bytesReturned uint32
		resErr := windows.GetOverlappedResult(rw.handle, ov, &bytesReturned, false)
		runtime.KeepAlive(buf)
		runtime.KeepAlive(ov)
		if resErr != nil {
			if errors.Is(resErr, windows.ERROR_NOTIFY_ENUM_DIR) {
				b.emitOverflow(rw.root.abs)
				continue
			}
			if b.stopping.Load() || errors.Is(resErr, windows.ERROR_OPERATION_ABORTED) {
				return
			}
			rootErr = fmt.Errorf("watch: GetOverlappedResult(%q): %w", rw.root.abs, resErr)
			return
		}
		if bytesReturned == 0 {
			// Per Win32 ReadDirectoryChangesW documentation, a zero byte count
			// indicates the kernel notification buffer overflowed.
			b.emitOverflow(rw.root.abs)
			continue
		}
		b.parseNotifications(rw.root, buf[:bytesReturned], knownDirs)
	}
}

func (b *windowsBackend) emitOverflow(root string) {
	b.w.push(Event{
		Path:     root,
		Op:       OpOverflow,
		IsDir:    true,
		Overflow: true,
	})
}

func (b *windowsBackend) parseNotifications(root watchedRoot, data []byte, knownDirs map[string]struct{}) {
	const headerSize = int(unsafe.Offsetof(windows.FileNotifyInformation{}.FileName))
	offset := 0
	for {
		if offset < 0 || offset+headerSize > len(data) {
			return
		}
		info := (*windows.FileNotifyInformation)(unsafe.Pointer(&data[offset]))
		nameBytes := int(info.FileNameLength)
		nameStart := offset + headerSize
		if nameBytes < 0 || nameBytes%2 != 0 || nameStart+nameBytes > len(data) {
			return
		}

		var rel string
		if nameBytes > 0 {
			u16 := unsafe.Slice(&info.FileName, nameBytes/2)
			rel = windows.UTF16ToString(u16)
		}
		full := root.abs
		if rel != "" {
			full = filepath.Clean(filepath.Join(root.abs, rel))
		}

		op := windowsActionToOp(info.Action)
		if op != 0 {
			// Skip entries inside ignored ancestor directories before calling
			// os.Lstat, avoiding unnecessary syscalls for ignored subtrees.
			if b.w.ignore != nil && b.w.isAncestorIgnored(full) {
				goto nextEntry
			}
			isDir := false
			removed := info.Action == windows.FILE_ACTION_REMOVED || info.Action == windows.FILE_ACTION_RENAMED_OLD_NAME
			if removed {
				if _, wasDir := knownDirs[full]; wasDir {
					isDir = true
					delete(knownDirs, full)
				}
			} else if fi, err := os.Lstat(full); err == nil && fi.IsDir() {
				isDir = true
				if knownDirs != nil {
					if len(knownDirs) >= maxWinKnownDirs {
						clear(knownDirs)
					}
					knownDirs[full] = struct{}{}
				}
			}
			if b.w.ignore != nil && b.w.ignore(full, isDir) {
				goto nextEntry
			}
			b.w.push(Event{
				Path:  full,
				Op:    op,
				IsDir: isDir,
			})
		}

	nextEntry:
		if info.NextEntryOffset == 0 {
			return
		}
		next := offset + int(info.NextEntryOffset)
		if next <= offset || next >= len(data) {
			return
		}
		offset = next
	}
}

func windowsActionToOp(action uint32) Op {
	switch action {
	case windows.FILE_ACTION_ADDED:
		return OpCreate
	case windows.FILE_ACTION_REMOVED:
		return OpRemove
	case windows.FILE_ACTION_MODIFIED:
		return OpWrite
	case windows.FILE_ACTION_RENAMED_OLD_NAME, windows.FILE_ACTION_RENAMED_NEW_NAME:
		return OpRename
	default:
		return 0
	}
}

func (b *windowsBackend) close() error {
	b.stopping.Store(true)
	if b.stopEvent != 0 {
		_ = windows.SetEvent(b.stopEvent)
	}
	b.wg.Wait()

	var firstErr error
	for i := range b.watches {
		if b.watches[i].ioEvent != 0 {
			if err := windows.CloseHandle(b.watches[i].ioEvent); err != nil && firstErr == nil {
				firstErr = err
			}
			b.watches[i].ioEvent = 0
		}
		if b.watches[i].handle != 0 && b.watches[i].handle != windows.InvalidHandle {
			if err := windows.CloseHandle(b.watches[i].handle); err != nil && firstErr == nil {
				firstErr = err
			}
			b.watches[i].handle = 0
		}
	}
	if b.stopEvent != 0 {
		if err := windows.CloseHandle(b.stopEvent); err != nil && firstErr == nil {
			firstErr = err
		}
		b.stopEvent = 0
	}
	return firstErr
}
