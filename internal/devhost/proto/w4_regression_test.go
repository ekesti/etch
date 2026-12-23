package proto

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"ekesti.dev/etch/internal/gfx/scene"
)

func TestDEVHOST18DecodeSurfaceEventBoundsNoOOM(t *testing.T) {
	// Build a minimal valid base event (empty Text, 0 clauses, 0 files, no drag),
	// so the tail is: [ccnt:4B][fcnt:4B][hasDrag:1B].
	base := EncodeSurfaceEvent(SurfaceEventMsg{WinID: 1})
	hasDragOff := len(base) - 1
	fcntOff := len(base) - 5
	ccntOff := len(base) - 9

	// Huge ccnt
	badC := append([]byte(nil), base...)
	binary.LittleEndian.PutUint32(badC[ccntOff:ccntOff+4], 0x7fffffff)
	if _, err := DecodeSurfaceEvent(badC); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("huge ccnt: got %v, want ErrBadPayload", err)
	}

	// Huge fcnt
	badF := append([]byte(nil), base...)
	binary.LittleEndian.PutUint32(badF[fcntOff:fcntOff+4], 0x7fffffff)
	if _, err := DecodeSurfaceEvent(badF); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("huge fcnt: got %v, want ErrBadPayload", err)
	}

	// Drag section with huge fmtCnt
	badFmt := append([]byte(nil), base[:hasDragOff]...)
	badFmt = append(badFmt, 1)        // hasDrag = 1
	badFmt = apU32(badFmt, 0)         // session len = 0
	badFmt = apU32(badFmt, 0)         // operation
	badFmt = append(badFmt, 0, 0)     // hasFiles, resolved
	badFmt = apU32(badFmt, 0x7ffffff) // huge fmtCnt
	if _, err := DecodeSurfaceEvent(badFmt); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("huge fmtCnt: got %v, want ErrBadPayload", err)
	}

	// Drag section with huge icnt
	badItems := append([]byte(nil), base[:hasDragOff]...)
	badItems = append(badItems, 1)
	badItems = apU32(badItems, 0)
	badItems = apU32(badItems, 0)
	badItems = append(badItems, 0, 0)
	badItems = apU32(badItems, 0)         // fmtCnt = 0
	badItems = apU32(badItems, 0x7ffffff) // huge icnt
	if _, err := DecodeSurfaceEvent(badItems); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("huge icnt: got %v, want ErrBadPayload", err)
	}

	// Drag section with huge fc inside item 0
	badFC := append([]byte(nil), base[:hasDragOff]...)
	badFC = append(badFC, 1)
	badFC = apU32(badFC, 0)
	badFC = apU32(badFC, 0)
	badFC = append(badFC, 0, 0)
	badFC = apU32(badFC, 0)         // fmtCnt = 0
	badFC = apU32(badFC, 1)         // icnt = 1
	badFC = apU32(badFC, 0x7ffffff) // huge fc
	if _, err := DecodeSurfaceEvent(badFC); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("huge fc: got %v, want ErrBadPayload", err)
	}
}

func TestDEVHOST18OpenSnapUint64OverflowRejected(t *testing.T) {
	// Witness: indexOff = math.MaxUint64 - 31, count = 1 -> indexOff + 32 wraps to 0!
	hdr := make([]byte, snapHeaderBytes+64)
	copy(hdr[0:8], SnapMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], SnapVersion)
	binary.LittleEndian.PutUint64(hdr[16:24], math.MaxUint64-31)
	binary.LittleEndian.PutUint32(hdr[24:28], 1)
	if _, err := OpenSnap(hdr); !errors.Is(err, ErrBounds) {
		t.Fatalf("wraparound indexOff: got %v, want ErrBounds", err)
	}

	// Witness: fOff + fSz wraps around uint64 past indexOff.
	buf := make([]byte, snapHeaderBytes+snapIndexEntryByte)
	copy(buf[0:8], SnapMagic)
	binary.LittleEndian.PutUint32(buf[8:12], SnapVersion)
	binary.LittleEndian.PutUint64(buf[16:24], snapHeaderBytes)
	binary.LittleEndian.PutUint32(buf[24:28], 1)
	binary.LittleEndian.PutUint64(buf[snapHeaderBytes:snapHeaderBytes+8], math.MaxUint64-16)
	binary.LittleEndian.PutUint32(buf[snapHeaderBytes+8:snapHeaderBytes+12], frameHeaderBytes)
	if _, err := OpenSnap(buf); !errors.Is(err, ErrBounds) {
		t.Fatalf("wraparound fOff+fSz: got %v, want ErrBounds", err)
	}
}

func TestDEVHOST18ListenAndOpenSHMHardening(t *testing.T) {
	// Non-loopback TCP addresses must be refused.
	for _, badAddr := range []string{"0.0.0.0:0", "192.0.2.1:0", "tcp://0.0.0.0:0"} {
		if ln, _, err := Listen(badAddr); err == nil {
			_ = ln.Close()
			t.Fatalf("Listen(%q) unexpectedly succeeded; want loopback enforcement error", badAddr)
		}
	}

	if runtime.GOOS != "windows" {
		// Use short /tmp dir to stay well under Darwin's 104-byte sun_path limit.
		dir, err := os.MkdirTemp("/tmp", "etch-p-*")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		// Refuse to remove a non-socket file at a Unix socket target path.
		regPath := filepath.Join(dir, "not-a-socket.sock")
		if err := os.WriteFile(regPath, []byte("keep-me"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if ln, _, err := Listen(regPath); err == nil {
			_ = ln.Close()
			t.Fatal("Listen unexpectedly removed/overwrote a regular file")
		}
		data, err := os.ReadFile(regPath)
		if err != nil || string(data) != "keep-me" {
			t.Fatalf("regular file damaged: err=%v data=%q", err, data)
		}

		// Valid Unix socket gets 0600 permissions.
		sockPath := filepath.Join(dir, "ok.sock")
		ln, _, err := Listen(sockPath)
		if err != nil {
			t.Fatalf("Listen(%q): %v", sockPath, err)
		}
		fi, err := os.Lstat(sockPath)
		if err != nil {
			_ = ln.Close()
			t.Fatalf("Lstat: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			_ = ln.Close()
			t.Fatalf("unix socket mode = %#o, want 0600", perm)
		}
		_ = ln.Close()

		// OpenSHM rejects truncated file cleanly instead of mmapping into SIGBUS.
		truncPath := filepath.Join(dir, "trunc.shm")
		if err := os.WriteFile(truncPath, make([]byte, 16), 0o600); err != nil {
			t.Fatalf("WriteFile trunc: %v", err)
		}
		if shm, err := OpenSHM(truncPath, 4096); err == nil {
			shm.Close()
			t.Fatal("OpenSHM unexpectedly mapped truncated SHM file")
		}
	}
}

func TestDEVHOST20ETCHFRM2PoolEpochDirtyRangesAndLegacyCompat(t *testing.T) {
	pkt := &FramePacket{
		Header: FrameHeader2{FrameSeq: 11, LayoutWidth: 640, LayoutHeight: 480, Scale: 2},
		Scene: scene.GPUScene{
			StoreVersion:         7,
			PoolEpoch:            42,
			CurveCompactEpoch:    9,
			DirtyTracked:         scene.DirtyTrackTransforms | scene.DirtyTrackClips | scene.DirtyTrackParams,
			DirtyParamRanges:     []scene.PoolRange{{Start: 1, Count: 2}},
			DirtyTransformRanges: []scene.PoolRange{{Start: 0, Count: 3}, {Start: 5, Count: 1}},
			DirtyClipRanges:      []scene.PoolRange{{Start: 2, Count: 4}},
		},
	}

	raw := EncodeETCHFRM2(pkt)
	got, err := DecodeETCHFRM2(raw)
	if err != nil {
		t.Fatalf("DecodeETCHFRM2: %v", err)
	}
	if got.Scene.PoolEpoch != 42 || got.Scene.CurveCompactEpoch != 9 {
		t.Fatalf("epochs mismatch: PoolEpoch=%d CurveCompactEpoch=%d", got.Scene.PoolEpoch, got.Scene.CurveCompactEpoch)
	}
	if got.Scene.DirtyTracked != pkt.Scene.DirtyTracked {
		t.Fatalf("DirtyTracked = %#x, want %#x", got.Scene.DirtyTracked, pkt.Scene.DirtyTracked)
	}
	if len(got.Scene.DirtyTransformRanges) != 2 || got.Scene.DirtyTransformRanges[1] != (scene.PoolRange{Start: 5, Count: 1}) {
		t.Fatalf("DirtyTransformRanges mismatch: %+v", got.Scene.DirtyTransformRanges)
	}
	if len(got.Scene.DirtyClipRanges) != 1 || got.Scene.DirtyClipRanges[0] != (scene.PoolRange{Start: 2, Count: 4}) {
		t.Fatalf("DirtyClipRanges mismatch: %+v", got.Scene.DirtyClipRanges)
	}

	// Legacy compat: clearing secScenePoolsExtMeta flag in header must still decode cleanly with zeroed ext fields.
	legacy := append([]byte(nil), raw...)
	sec1FlagsOff := 72 + SecScenePools*16 + 12
	le.PutUint32(legacy[sec1FlagsOff:sec1FlagsOff+4], 0)
	gotLegacy, err := DecodeETCHFRM2(legacy)
	if err != nil {
		t.Fatalf("legacy DecodeETCHFRM2 failed: %v", err)
	}
	if gotLegacy.Scene.PoolEpoch != 0 || gotLegacy.Scene.DirtyTracked != 0 || len(gotLegacy.Scene.DirtyTransformRanges) != 0 {
		t.Fatalf("legacy frame unexpectedly populated ext fields: %+v", gotLegacy.Scene)
	}

	// Reused FramePacket compat: decoding a legacy frame into a FramePacket that
	// previously held an extended frame must explicitly clear PoolEpoch and ext metadata.
	reused := &FramePacket{}
	if err := DecodeETCHFRM2Into(raw, reused); err != nil {
		t.Fatalf("DecodeETCHFRM2Into(raw): %v", err)
	}
	if reused.Scene.PoolEpoch != 42 || reused.Scene.CurveCompactEpoch != 9 || len(reused.Scene.DirtyTransformRanges) != 2 {
		t.Fatalf("expected reused packet populated before legacy decode: %+v", reused.Scene)
	}
	if err := DecodeETCHFRM2Into(legacy, reused); err != nil {
		t.Fatalf("DecodeETCHFRM2Into(legacy, reused): %v", err)
	}
	if reused.Scene.PoolEpoch != 0 || reused.Scene.CurveCompactEpoch != 0 || reused.Scene.DirtyTracked != 0 ||
		len(reused.Scene.DirtyTransformRanges) != 0 || len(reused.Scene.DirtyClipRanges) != 0 {
		t.Fatalf("reused packet leaked stale ext fields on legacy decode: PoolEpoch=%d CurveCompactEpoch=%d DirtyTracked=%#x xf=%+v clip=%+v",
			reused.Scene.PoolEpoch, reused.Scene.CurveCompactEpoch, reused.Scene.DirtyTracked,
			reused.Scene.DirtyTransformRanges, reused.Scene.DirtyClipRanges)
	}
}
