//go:build windows && (amd64 || arm64)

package windows

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"testing"
	"unicode/utf16"
	"unsafe"

	"ekesti.dev/etch/sys/transfer"
)

func TestTransferDataUnicodeText(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dropOnce.Do(initDropTarget)

	const text = "中文 𠮷\n\n第二行\r\n\t😀\r末尾"
	const nativeText = "中文 𠮷\r\n\r\n第二行\r\n\t😀\r\n末尾"
	object := newTransferData(transfer.TextData(text), "", true, false)
	defer release(object)

	var want []byte
	for _, unit := range append(utf16.Encode([]rune(nativeText)), 0) {
		want = binary.LittleEndian.AppendUint16(want, unit)
	}
	if got, err := oleDataBytes(object, cfUnicodeText); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("CF_UNICODETEXT = %x, %v, want %x", got, err, want)
	}
	format := uint16(registerClipboardFormat(string(transfer.Text)))
	if got, err := oleDataBytes(object, format); err != nil || string(got) != text {
		t.Fatalf("text/plain = %q, %v, want %q", got, err, text)
	}
}

func TestTransferDataStreamPosition(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dropOnce.Do(initDropTarget)

	format := uint16(registerClipboardFormat("application/vnd.etch.stream-test"))
	for _, clipboard := range []bool{false, true} {
		for _, payload := range [][]byte{nil, {0, 1, 2, 0}, bytes.Repeat([]byte{1, 0}, 64<<10)} {
			checkTransferDataStream(t, format, clipboard, payload)
		}
	}
}

func checkTransferDataStream(t *testing.T, format uint16, clipboard bool, payload []byte) {
	t.Helper()
	data := transfer.New(transfer.NewItem(transfer.Bytes("application/vnd.etch.stream-test", payload)))
	object := newTransferData(data, "", clipboard, false)
	defer release(object)
	f := nativeFormat(format)
	f.Tymed = tymedStream
	var medium stgMedium
	if hr := comCall(object, dataGetData, uintptr(unsafe.Pointer(&f)), uintptr(unsafe.Pointer(&medium))); failed(hr) {
		t.Fatal(hresultError("IDataObject::GetData", hr))
	}
	defer procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&medium)))
	if medium.Tymed != tymedStream || medium.Handle == 0 {
		t.Fatalf("GetData returned an invalid stream: %+v", medium)
	}
	var position uint64
	if hr := comCall(medium.Handle, 5, 0, 1, uintptr(unsafe.Pointer(&position))); failed(hr) { // STREAM_SEEK_CUR
		t.Fatal(hresultError("IStream::Seek", hr))
	}
	if position != uint64(len(payload)) {
		t.Fatalf("clipboard=%t: GetData stream position %d, want payload length %d", clipboard, position, len(payload))
	}
	if got, err := readDragStream(medium.Handle); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("clipboard=%t: readDragStream returned %d bytes: %v; want %d", clipboard, len(got), err, len(payload))
	}
	if got, err := oleDataBytes(object, format); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("clipboard=%t: oleDataBytes returned %d bytes: %v; want %d", clipboard, len(got), err, len(payload))
	}
}

// TestDragCOMCallbackUpper32BitGarbage verifies WIN-02: 32-bit BOOL/DWORD/ULONG
// parameters in OLE drag/data COM callbacks ignore upper-32-bit register garbage.
func TestDragCOMCallbackUpper32BitGarbage(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dropOnce.Do(initDropTarget)

	const hiGarbage = uintptr(0xFFFF_FFFF_0000_0000)

	object := newTransferData(transfer.TextData("hello"), "", false, false)
	defer release(object)

	// IDataObject::EnumFormatEtc: DWORD dwDirection == 1 with upper-32-bit garbage.
	var enum uintptr
	if hr := comCall(object, dataEnumFormatEtc, hiGarbage|1, uintptr(unsafe.Pointer(&enum))); hr != sOK || enum == 0 {
		t.Fatalf("EnumFormatEtc(hiGarbage|1) = hr=%#x enum=%#x, want sOK + non-zero", hr, enum)
	}
	defer release(enum)

	// IEnumFormatEtc::Next: ULONG celt == 1 with sign bit set in upper 32 bits (must not panic).
	var f formatEtc
	var fetched uint32
	if hr := comCall(enum, 3, hiGarbage|1, uintptr(unsafe.Pointer(&f)), uintptr(unsafe.Pointer(&fetched))); hr != sOK || fetched != 1 {
		t.Fatalf("IEnumFormatEtc::Next(hiGarbage|1) = hr=%#x fetched=%d, want sOK + 1", hr, fetched)
	}

	// IEnumFormatEtc::Skip: ULONG celt == 1 with upper-32-bit garbage.
	if hr := comCall(enum, 4, hiGarbage|1); hr != sOK && hr != sFalse {
		t.Fatalf("IEnumFormatEtc::Skip(hiGarbage|1) = hr=%#x, want sOK or sFalse", hr)
	}

	// IDropSource::QueryContinueDrag: BOOL fEscapePressed == FALSE with upper-32-bit garbage.
	source := &oleDragSource{vtbl: &dragSourceVtbl, refs: 1}
	sp := uintptr(unsafe.Pointer(source))
	dragSources[sp] = source
	defer delete(dragSources, sp)
	if hr := comCall(sp, 3, hiGarbage|0, hiGarbage|1); hr != sOK {
		t.Fatalf("QueryContinueDrag(escape=hiGarbage|0, keys=hiGarbage|1) = %#x, want sOK", hr)
	}
}
