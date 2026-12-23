package proto

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sort"
)

// .etch-snap bundle format constants (time-travel ETCHFRM2 frame scrubber).
const (
	SnapMagic          = "ETCHSNAP"
	SnapVersion        = uint32(1)
	snapHeaderBytes    = 32
	snapIndexEntryByte = 32
)

var (
	ErrBadSnapMagic = errors.New("devhost/proto: invalid .etch-snap magic")
	ErrBadSnapIndex = errors.New("devhost/proto: .etch-snap frame index out of range")
)

// SnapMeta describes one indexed ETCHFRM2 frame inside an .etch-snap bundle.
type SnapMeta struct {
	Index       int
	Offset      uint64
	Size        uint32
	Flags       FrameFlags2
	FrameSeq    uint64
	TimestampNS int64
}

// SnapWriter appends encoded ETCHFRM2 frames to a sequential writer (such as an *os.File)
// and emits a trailing index directory upon Close.
type SnapWriter struct {
	w       io.WriteSeeker
	scratch []byte
	entries []SnapMeta
	written uint64
	closed  bool
}

// NewSnapWriter initializes an .etch-snap bundle writer at the current seeker position.
func NewSnapWriter(w io.WriteSeeker) (*SnapWriter, error) {
	if w == nil {
		return nil, errors.New("devhost/proto: nil writer")
	}
	var hdr [snapHeaderBytes]byte
	copy(hdr[0:8], SnapMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], SnapVersion)
	if _, err := w.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if err := writeFull(w, hdr[:]); err != nil {
		return nil, err
	}
	return &SnapWriter{
		w:       w,
		written: snapHeaderBytes,
	}, nil
}

// AppendPacket encodes pkt as ETCHFRM2 into the bundle using a reusable scratch buffer.
func (sw *SnapWriter) AppendPacket(pkt *FramePacket) error {
	if sw == nil || sw.closed {
		return ErrBadPayload
	}
	sw.scratch = AppendETCHFRM2(sw.scratch[:0], pkt)
	return sw.AppendFrameBytes(sw.scratch)
}

// AppendFrameBytes appends a pre-encoded ETCHFRM2 frame blob into the bundle.
func (sw *SnapWriter) AppendFrameBytes(frameBytes []byte) error {
	if sw == nil || sw.closed {
		return ErrBadPayload
	}
	if len(frameBytes) < frameHeaderBytes || string(frameBytes[0:8]) != FrameMagic2 {
		return ErrBadMagic2
	}
	seq := binary.LittleEndian.Uint64(frameBytes[16:24])
	ts := int64(binary.LittleEndian.Uint64(frameBytes[32:40]))
	fl := FrameFlags2(binary.LittleEndian.Uint32(frameBytes[12:16]))
	if err := writeFull(sw.w, frameBytes); err != nil {
		return err
	}
	sw.entries = append(sw.entries, SnapMeta{
		Index:       len(sw.entries),
		Offset:      sw.written,
		Size:        uint32(len(frameBytes)),
		Flags:       fl,
		FrameSeq:    seq,
		TimestampNS: ts,
	})
	sw.written += uint64(len(frameBytes))
	return nil
}

// Close writes the trailer directory and patches the .etch-snap header.
func (sw *SnapWriter) Close() error {
	if sw == nil || sw.closed {
		return nil
	}
	sw.closed = true
	indexOff := sw.written
	var rec [snapIndexEntryByte]byte
	for _, e := range sw.entries {
		binary.LittleEndian.PutUint64(rec[0:8], e.Offset)
		binary.LittleEndian.PutUint32(rec[8:12], e.Size)
		binary.LittleEndian.PutUint32(rec[12:16], uint32(e.Flags))
		binary.LittleEndian.PutUint64(rec[16:24], e.FrameSeq)
		binary.LittleEndian.PutUint64(rec[24:32], uint64(e.TimestampNS))
		if err := writeFull(sw.w, rec[:]); err != nil {
			return err
		}
	}
	var hdr [snapHeaderBytes]byte
	copy(hdr[0:8], SnapMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], SnapVersion)
	binary.LittleEndian.PutUint32(hdr[12:16], 0)
	binary.LittleEndian.PutUint64(hdr[16:24], indexOff)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(sw.entries)))
	binary.LittleEndian.PutUint32(hdr[28:32], 0)
	if _, err := sw.w.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return writeFull(sw.w, hdr[:])
}

// WriteSnapFile writes frames into an .etch-snap file at path atomically-ish via create/truncate.
func WriteSnapFile(path string, frames ...*FramePacket) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	sw, err := NewSnapWriter(f)
	if err != nil {
		_ = f.Close()
		return err
	}
	for _, fr := range frames {
		if err := sw.AppendPacket(fr); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := sw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// SnapScrubber opens and scrubs indexed ETCHFRM2 frames inside an .etch-snap bundle.
type SnapScrubber struct {
	data    []byte
	entries []SnapMeta
}

// OpenSnap parses and bounds-checks an in-memory .etch-snap bundle.
func OpenSnap(data []byte) (*SnapScrubber, error) {
	if len(data) < snapHeaderBytes {
		return nil, ErrBadPayload
	}
	if string(data[0:8]) != SnapMagic {
		return nil, ErrBadSnapMagic
	}
	ver := binary.LittleEndian.Uint32(data[8:12])
	if ver != SnapVersion {
		return nil, ErrBadVersion
	}
	dataLen := uint64(len(data))
	indexOff := binary.LittleEndian.Uint64(data[16:24])
	countU := binary.LittleEndian.Uint32(data[24:28])
	if countU == 0 {
		return &SnapScrubber{data: data}, nil
	}
	dirBytes := uint64(countU) * snapIndexEntryByte
	if indexOff < snapHeaderBytes || indexOff > dataLen || dirBytes > dataLen-indexOff {
		return nil, ErrBounds
	}
	count := int(countU)
	entries := make([]SnapMeta, count)
	off := int(indexOff)
	for i := range count {
		rec := data[off : off+snapIndexEntryByte]
		off += snapIndexEntryByte
		fOff := binary.LittleEndian.Uint64(rec[0:8])
		fSz := binary.LittleEndian.Uint32(rec[8:12])
		if fOff < snapHeaderBytes || fSz < frameHeaderBytes || fOff > indexOff || uint64(fSz) > indexOff-fOff {
			return nil, ErrBounds
		}
		entries[i] = SnapMeta{
			Index:       i,
			Offset:      fOff,
			Size:        fSz,
			Flags:       FrameFlags2(binary.LittleEndian.Uint32(rec[12:16])),
			FrameSeq:    binary.LittleEndian.Uint64(rec[16:24]),
			TimestampNS: int64(binary.LittleEndian.Uint64(rec[24:32])),
		}
	}
	return &SnapScrubber{data: data, entries: entries}, nil
}

// ReadSnapFile loads and opens an .etch-snap file for scrubbing.
func ReadSnapFile(path string) (*SnapScrubber, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return OpenSnap(b)
}

func (s *SnapScrubber) Len() int {
	if s == nil {
		return 0
	}
	return len(s.entries)
}

func (s *SnapScrubber) Meta(idx int) (SnapMeta, error) {
	if s == nil || idx < 0 || idx >= len(s.entries) {
		return SnapMeta{}, ErrBadSnapIndex
	}
	return s.entries[idx], nil
}

// FrameBytes returns a zero-copy slice of the raw ETCHFRM2 blob for frame idx.
func (s *SnapScrubber) FrameBytes(idx int) ([]byte, error) {
	m, err := s.Meta(idx)
	if err != nil {
		return nil, err
	}
	return s.data[m.Offset : m.Offset+uint64(m.Size)], nil
}

// Scrub decodes frame idx into dst with zero allocations once dst capacities suffice.
func (s *SnapScrubber) Scrub(idx int, dst *FramePacket) error {
	raw, err := s.FrameBytes(idx)
	if err != nil {
		return err
	}
	return DecodeETCHFRM2Into(raw, dst)
}

// ScrubSeq locates the first frame with FrameSeq >= seq and decodes it into dst.
func (s *SnapScrubber) ScrubSeq(seq uint64, dst *FramePacket) (int, error) {
	if s == nil || len(s.entries) == 0 {
		return -1, ErrBadSnapIndex
	}
	idx := sort.Search(len(s.entries), func(i int) bool {
		return s.entries[i].FrameSeq >= seq
	})
	if idx >= len(s.entries) {
		idx = len(s.entries) - 1
	}
	return idx, s.Scrub(idx, dst)
}

// ScrubTime locates the latest frame with TimestampNS <= tsNS (or frame 0) and decodes it into dst.
func (s *SnapScrubber) ScrubTime(tsNS int64, dst *FramePacket) (int, error) {
	if s == nil || len(s.entries) == 0 {
		return -1, ErrBadSnapIndex
	}
	idx := sort.Search(len(s.entries), func(i int) bool {
		return s.entries[i].TimestampNS > tsNS
	}) - 1
	if idx < 0 {
		idx = 0
	}
	return idx, s.Scrub(idx, dst)
}
