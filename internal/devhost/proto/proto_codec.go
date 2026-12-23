package proto

import (
	"encoding/binary"
	"math"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/transfer"
)

type SurfaceEventMsg struct {
	WinID     uint32
	ReqID     uint64 // nonzero when Process A waits for SyncReply
	Event     driver.SurfaceEvent
	DragItems []DragItemWire // resolved data on DataDrop
}

func AppendSurfaceEvent(dst []byte, m SurfaceEventMsg) []byte {
	e := m.Event
	b := apU64(apU32(dst, m.WinID), m.ReqID)
	b = append(b, byte(e.Kind), byte(e.ScrollPhase), byte(e.Pointer), byte(e.Mods),
		boolToByte(e.Precise), boolToByte(e.Momentum), boolToByte(e.Swipe), boolToByte(e.Repeat),
		boolToByte(e.Replace), boolToByte(e.Canceled), boolToByte(e.Paced), 0)
	b = append(apU32(b, uint32(int32(e.Button))), e.Buttons)
	b = apU32(apU32(apU32(apU32(apU32(b, uint32(int32(e.Clicks))), uint32(e.Key)), uint32(e.PhysicalKey)), uint32(e.Code)), uint32(int32(e.Caret)))
	b = apU32(apU32(apU32(apU32(b, uint32(int32(e.CompositionSelStart))), uint32(int32(e.CompositionSelEnd))), uint32(int32(e.From))), uint32(int32(e.To)))
	b = append(apU64(b, e.ID), byte(e.Action))
	b = apU64(apU64(apU64(b, uint64(e.Timestamp)), uint64(e.TargetPresent)), uint64(e.RefreshPeriod))
	for _, f := range [9]float64{e.X, e.Y, e.DX, e.DY, e.Scale, e.Rotation, e.Pressure, e.Width, e.Height} {
		b = apU64(b, math.Float64bits(f))
	}
	b = apU32(appendStr(b, e.Text), uint32(len(e.CompositionClauses)))
	for _, cl := range e.CompositionClauses {
		b = append(apU32(apU32(b, uint32(int32(cl.Start))), uint32(int32(cl.End))), boolToByte(cl.Selected))
	}
	b = apU32(b, uint32(len(e.Files)))
	for _, fn := range e.Files {
		b = appendStr(b, fn)
	}
	if e.Drag == nil {
		return append(b, 0)
	}
	b = append(appendStr(append(b, 1), e.Drag.Session), 0, 0, 0, 0, boolToByte(e.Drag.HasFiles), boolToByte(e.Drag.Resolved))
	le.PutUint32(b[len(b)-6:len(b)-2], uint32(e.Drag.Operation))
	b = apU32(b, uint32(len(e.Drag.Formats)))
	for _, fmtID := range e.Drag.Formats {
		b = appendStr(b, string(fmtID))
	}
	b = apU32(b, uint32(len(m.DragItems)))
	for _, item := range m.DragItems {
		b = apU32(b, uint32(len(item.Formats)))
		for fmtID, data := range item.Formats {
			b = appendBytes(appendStr(b, string(fmtID)), data)
		}
	}
	return b
}

func EncodeSurfaceEvent(m SurfaceEventMsg) []byte { return AppendSurfaceEvent(make([]byte, 0, 192), m) }

func DecodeSurfaceEvent(src []byte) (SurfaceEventMsg, error) {
	if len(src) < 157 {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	var m SurfaceEventMsg
	off := 0
	m.WinID, m.ReqID = rdU32(src, &off), rdU64(src, &off)
	e := &m.Event
	e.Kind, e.ScrollPhase, e.Pointer, e.Mods = driver.SurfaceEventKind(src[12]), driver.ScrollPhase(src[13]), driver.PointerKind(src[14]), driver.Modifiers(src[15])
	e.Precise, e.Momentum, e.Swipe, e.Repeat, e.Replace, e.Canceled, e.Paced = src[16] != 0, src[17] != 0, src[18] != 0, src[19] != 0, src[20] != 0, src[21] != 0, src[22] != 0
	off = 24
	e.Button, e.Buttons = int(int32(rdU32(src, &off))), src[off]
	off++
	e.Clicks, e.Key, e.PhysicalKey, e.Code = int(int32(rdU32(src, &off))), driver.Key(rdU32(src, &off)), driver.Key(rdU32(src, &off)), input.KeyCode(rdU32(src, &off))
	e.Caret, e.CompositionSelStart, e.CompositionSelEnd, e.From, e.To = int(int32(rdU32(src, &off))), int(int32(rdU32(src, &off))), int(int32(rdU32(src, &off))), int(int32(rdU32(src, &off))), int(int32(rdU32(src, &off)))
	e.ID, e.Action = rdU64(src, &off), input.AccessActionKind(src[off])
	off++
	e.Timestamp, e.TargetPresent, e.RefreshPeriod = time.Duration(rdU64(src, &off)), time.Duration(rdU64(src, &off)), time.Duration(rdU64(src, &off))
	if off+72 > len(src) {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	e.X, e.Y, e.DX, e.DY, e.Scale, e.Rotation, e.Pressure, e.Width, e.Height = rdF64(src, &off), rdF64(src, &off), rdF64(src, &off), rdF64(src, &off), rdF64(src, &off), rdF64(src, &off), rdF64(src, &off), rdF64(src, &off), rdF64(src, &off)

	var ok bool
	if e.Text, ok = readStr(src, &off); !ok || off+4 > len(src) {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	ccntU := rdU32(src, &off)
	if uint64(ccntU)*9 > uint64(len(src)-off) {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	ccnt := int(ccntU)
	if ccnt > 0 {
		e.CompositionClauses = make([]driver.CompositionClause, ccnt)
		for i := range e.CompositionClauses {
			e.CompositionClauses[i] = driver.CompositionClause{Start: int(int32(rdU32(src, &off))), End: int(int32(rdU32(src, &off))), Selected: src[off] != 0}
			off++
		}
	}
	if off+4 > len(src) {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	fcntU := rdU32(src, &off)
	if uint64(fcntU)*4 > uint64(len(src)-off) {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	fcnt := int(fcntU)
	if fcnt > 0 {
		e.Files = make([]string, fcnt)
		for i := range e.Files {
			if e.Files[i], ok = readStr(src, &off); !ok {
				return SurfaceEventMsg{}, ErrBadPayload
			}
		}
	}
	if off >= len(src) {
		return SurfaceEventMsg{}, ErrBadPayload
	}
	if src[off] != 0 {
		off++
		sess, ok := readStr(src, &off)
		if !ok || off+10 > len(src) {
			return SurfaceEventMsg{}, ErrBadPayload
		}
		op, hasFiles, resolved := transfer.Operation(rdU32(src, &off)), src[off] != 0, src[off+1] != 0
		off += 2
		fmtCntU := rdU32(src, &off)
		if uint64(fmtCntU)*4 > uint64(len(src)-off) {
			return SurfaceEventMsg{}, ErrBadPayload
		}
		fmtCnt := int(fmtCntU)
		fmts := make([]transfer.Format, fmtCnt)
		if fmtCnt == 0 {
			fmts = nil
		}
		for i := range fmts {
			s, ok := readStr(src, &off)
			if !ok {
				return SurfaceEventMsg{}, ErrBadPayload
			}
			fmts[i] = transfer.Format(s)
		}
		if off+4 > len(src) {
			return SurfaceEventMsg{}, ErrBadPayload
		}
		icntU := rdU32(src, &off)
		if uint64(icntU)*4 > uint64(len(src)-off) {
			return SurfaceEventMsg{}, ErrBadPayload
		}
		icnt := int(icntU)
		var items []transfer.Item
		if icnt > 0 {
			m.DragItems, items = make([]DragItemWire, icnt), make([]transfer.Item, icnt)
			for i := range m.DragItems {
				if off+4 > len(src) {
					return SurfaceEventMsg{}, ErrBadPayload
				}
				fcU := rdU32(src, &off)
				if uint64(fcU)*8 > uint64(len(src)-off) {
					return SurfaceEventMsg{}, ErrBadPayload
				}
				fc := int(fcU)
				fmap := make(map[transfer.Format][]byte, fc)
				for range fc {
					fk, ok := readStr(src, &off)
					if !ok {
						return SurfaceEventMsg{}, ErrBadPayload
					}
					val, ok := readBytesCopy(src, &off)
					if !ok {
						return SurfaceEventMsg{}, ErrBadPayload
					}
					fmap[transfer.Format(fk)] = val
				}
				m.DragItems[i].Formats = fmap
				reps := make([]transfer.Representation, 0, len(fmap))
				for fk, val := range fmap {
					reps = append(reps, transfer.Bytes(fk, val))
				}
				items[i] = transfer.NewItem(reps...)
			}
		}
		e.Drag = &driver.DataDragEvent{Session: sess, Operation: op, Formats: fmts, HasFiles: hasFiles, Resolved: resolved, Data: transfer.New(items...)}
	}
	return m, nil
}

type SyncReply struct {
	ReqID   uint64
	Outcome driver.EventOutcome
	DragOp  transfer.Operation
	Bool    bool
}

func AppendSyncReply(dst []byte, r SyncReply) []byte {
	var b [14]byte
	binary.LittleEndian.PutUint64(b[0:8], r.ReqID)
	b[8] = byte(r.Outcome)
	binary.LittleEndian.PutUint32(b[9:13], uint32(r.DragOp))
	b[13] = boolToByte(r.Bool)
	return append(dst, b[:]...)
}

func EncodeSyncReply(r SyncReply) []byte {
	var b [14]byte
	binary.LittleEndian.PutUint64(b[0:8], r.ReqID)
	b[8] = byte(r.Outcome)
	binary.LittleEndian.PutUint32(b[9:13], uint32(r.DragOp))
	b[13] = boolToByte(r.Bool)
	return b[:]
}

func DecodeSyncReply(src []byte) (SyncReply, error) {
	if len(src) < 14 {
		return SyncReply{}, ErrBadPayload
	}
	return SyncReply{
		ReqID:   binary.LittleEndian.Uint64(src[0:8]),
		Outcome: driver.EventOutcome(src[8]),
		DragOp:  transfer.Operation(binary.LittleEndian.Uint32(src[9:13])),
		Bool:    src[13] != 0,
	}, nil
}

// StateEntry is a single key/value record stored in the host Session State Vault.
type StateEntry struct {
	Key   string
	Value []byte
}

// StatePut upserts or deletes a Session State Vault key from Process B -> Process A.
type StatePut struct {
	Key    string
	Value  []byte
	Delete bool
}

// StateGet queries one key or all keys (All == true) from the Session State Vault.
type StateGet struct {
	ReqID uint64
	All   bool
	Key   string
}

// StateReply returns matching entries from the host Session State Vault.
type StateReply struct {
	ReqID   uint64
	Found   bool
	Entries []StateEntry
}

func AppendStatePut(dst []byte, p StatePut) []byte {
	dst = append(dst, boolToByte(p.Delete))
	dst = appendStr(dst, p.Key)
	return appendBytes(dst, p.Value)
}

func EncodeStatePut(p StatePut) []byte {
	return AppendStatePut(make([]byte, 0, 9+len(p.Key)+len(p.Value)), p)
}

func DecodeStatePut(src []byte) (StatePut, error) {
	if len(src) < 9 {
		return StatePut{}, ErrBadPayload
	}
	del := src[0] != 0
	off := 1
	key, ok := readStr(src, &off)
	if !ok {
		return StatePut{}, ErrBadPayload
	}
	val, ok := readBytesCopy(src, &off)
	if !ok || off != len(src) {
		return StatePut{}, ErrBadPayload
	}
	return StatePut{Key: key, Value: val, Delete: del}, nil
}

func AppendStateGet(dst []byte, g StateGet) []byte {
	dst = binary.LittleEndian.AppendUint64(dst, g.ReqID)
	dst = append(dst, boolToByte(g.All))
	return appendStr(dst, g.Key)
}

func EncodeStateGet(g StateGet) []byte {
	return AppendStateGet(make([]byte, 0, 13+len(g.Key)), g)
}

func DecodeStateGet(src []byte) (StateGet, error) {
	if len(src) < 13 {
		return StateGet{}, ErrBadPayload
	}
	reqID := binary.LittleEndian.Uint64(src[0:8])
	all := src[8] != 0
	off := 9
	key, ok := readStr(src, &off)
	if !ok || off != len(src) {
		return StateGet{}, ErrBadPayload
	}
	return StateGet{ReqID: reqID, All: all, Key: key}, nil
}

func AppendStateReply(dst []byte, r StateReply) []byte {
	dst = binary.LittleEndian.AppendUint64(dst, r.ReqID)
	dst = append(dst, boolToByte(r.Found))
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(r.Entries)))
	for i := range r.Entries {
		dst = appendStr(dst, r.Entries[i].Key)
		dst = appendBytes(dst, r.Entries[i].Value)
	}
	return dst
}

func EncodeStateReply(r StateReply) []byte {
	n := 13
	for i := range r.Entries {
		n += 8 + len(r.Entries[i].Key) + len(r.Entries[i].Value)
	}
	return AppendStateReply(make([]byte, 0, n), r)
}

func DecodeStateReply(src []byte) (StateReply, error) {
	if len(src) < 13 {
		return StateReply{}, ErrBadPayload
	}
	reqID := binary.LittleEndian.Uint64(src[0:8])
	found := src[8] != 0
	cntU := binary.LittleEndian.Uint32(src[9:13])
	off := 13
	if uint64(cntU)*8 > uint64(len(src)-off) {
		return StateReply{}, ErrBadPayload
	}
	cnt := int(cntU)
	var entries []StateEntry
	if cnt > 0 {
		entries = make([]StateEntry, cnt)
		for i := range entries {
			k, ok := readStr(src, &off)
			if !ok {
				return StateReply{}, ErrBadPayload
			}
			v, ok := readBytesCopy(src, &off)
			if !ok {
				return StateReply{}, ErrBadPayload
			}
			entries[i] = StateEntry{Key: k, Value: v}
		}
	}
	if off != len(src) {
		return StateReply{}, ErrBadPayload
	}
	return StateReply{ReqID: reqID, Found: found, Entries: entries}, nil
}

func appendBytes(dst, b []byte) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(b)))
	return append(dst, b...)
}

func readBytesCopy(src []byte, off *int) ([]byte, bool) {
	if *off+4 > len(src) {
		return nil, false
	}
	nU := binary.LittleEndian.Uint32(src[*off : *off+4])
	*off += 4
	if uint64(nU) > maxPayloadBytes || uint64(nU) > uint64(len(src)-*off) {
		return nil, false
	}
	n := int(nU)
	if n == 0 {
		return nil, true
	}
	cp := make([]byte, n)
	copy(cp, src[*off:*off+n])
	*off += n
	return cp, true
}

func appendStr(dst []byte, s string) []byte {
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(s)))
	return append(dst, s...)
}

func readStr(src []byte, off *int) (string, bool) {
	if *off+4 > len(src) {
		return "", false
	}
	nU := binary.LittleEndian.Uint32(src[*off : *off+4])
	*off += 4
	if uint64(nU) > uint64(len(src)-*off) {
		return "", false
	}
	n := int(nU)
	if n == 0 {
		return "", true
	}
	s := string(src[*off : *off+n])
	*off += n
	return s, true
}

func boolToByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}
