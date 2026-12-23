//go:build unix

package proto

import (
	"fmt"
	"math"
	"os"
	"syscall"
)

// SHMRing is a double-buffered mmap shared-memory ring file for zero-copy IPC
// frame transfers between Process B and Process A.
type SHMRing struct {
	file     *os.File
	data     []byte
	slotSize int
	owner    bool
	path     string
}

// CreateSHM creates and mmaps a 2-slot shared-memory ring at path.
func CreateSHM(path string, slotSize int) (*SHMRing, error) {
	if slotSize <= 0 {
		slotSize = DefaultSHMSlotBytes
	}
	if slotSize > math.MaxInt/2 {
		return nil, ErrBadPayload
	}
	_ = os.Remove(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	total := slotSize * 2
	if err := f.Truncate(int64(total)); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, total, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return &SHMRing{file: f, data: data, slotSize: slotSize, owner: true, path: path}, nil
}

// OpenSHM opens and mmaps an existing 2-slot shared-memory ring at path.
func OpenSHM(path string, slotSize int) (*SHMRing, error) {
	if path == "" || slotSize <= 0 || slotSize > math.MaxInt/2 {
		return nil, ErrBadPayload
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	total := slotSize * 2
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() < int64(total) {
		_ = f.Close()
		return nil, fmt.Errorf("%w: shm file %q invalid size/mode (%d < %d)", ErrBadPayload, path, fi.Size(), total)
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, total, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &SHMRing{file: f, data: data, slotSize: slotSize, owner: false, path: path}, nil
}

func (r *SHMRing) SlotSize() int {
	if r == nil {
		return 0
	}
	return r.slotSize
}

func (r *SHMRing) Path() string {
	if r == nil {
		return ""
	}
	return r.path
}

// SlotBytes returns the mutable slice backing slot (0 or 1).
func (r *SHMRing) SlotBytes(slot int) []byte {
	if r == nil || len(r.data) == 0 || slot < 0 || slot > 1 {
		return nil
	}
	start := slot * r.slotSize
	end := start + r.slotSize
	if end > len(r.data) {
		return nil
	}
	return r.data[start:end]
}

// Close unmaps the ring and removes the file if created by this process.
func (r *SHMRing) Close() {
	if r == nil {
		return
	}
	if len(r.data) > 0 {
		_ = syscall.Munmap(r.data)
		r.data = nil
	}
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
	if r.owner && r.path != "" {
		_ = os.Remove(r.path)
		r.owner = false
	}
}
