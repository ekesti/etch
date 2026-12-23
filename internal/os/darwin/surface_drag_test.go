//go:build darwin && !ios

package darwin

import (
	"bytes"
	"image/png"
	"runtime"
	"strings"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
	"github.com/ebitengine/purego/objc"
)

// Format translation needs Foundation/AppKit, but no application or window.
func TestDataDragFormatMappings(t *testing.T) {
	load()
	withPool(func() {
		registerDataDragClasses()
		for _, f := range []transfer.Format{transfer.Text, transfer.HTML, transfer.PNG, transfer.URIList, transfer.FileList, "application/vnd.etch.test+json"} {
			typ := macType(f)
			if got := macFormat(typ); got != f {
				t.Errorf("%s -> %s -> %s", f, typ, got)
			}
			item := autorelease(send(send(class("NSPasteboardItem"), "alloc"), "init"))
			if !sendBool(item, "setData:forType:", uintptr(nsData([]byte("a\r\nb"))), uintptr(nsString(typ))) {
				t.Errorf("pasteboard rejected type %s", typ)
			}
		}
		if macType(transfer.URIList) == "public.url" {
			t.Fatal("URI lists were narrowed to a single URL")
		}
		payload := []byte("https://example.com/a\r\nhttps://example.com/b")
		src := &macDataSource{r: driver.DragRequest{Data: transfer.New(transfer.NewItem(transfer.Bytes(transfer.URIList, payload)))}}
		item := src.pasteboardItems()[0]
		defer func() {
			for _, p := range src.providers {
				delete(macDragProviders, p)
				release(p)
			}
		}()
		actual := goBytes(send(item, "dataForType:", uintptr(nsString(macType(transfer.URIList)))))
		if !bytes.Equal(actual, payload) {
			t.Errorf("URI-list provider: %q", actual)
		}
		first := goBytes(send(item, "dataForType:", uintptr(nsString("public.url"))))
		if string(first) != "https://example.com/a" {
			t.Errorf("public URL fallback: %q", first)
		}
	})
}

// TestDataDragWithoutUTTypeFallsBackToHexMIME verifies DARWIN-09 Part 1:
// missing UTType class (macOS < 11) must not panic and must round-trip custom
// MIME formats via dev.etch.mime.<hex>.
func TestDataDragWithoutUTTypeFallsBackToHexMIME(t *testing.T) {
	load()
	prev := utTypeClass
	utTypeClass = func() id { return 0 }
	const custom transfer.Format = "application/vnd.etch.no-uttype+test"
	t.Cleanup(func() {
		utTypeClass = prev
		if typ := macDragTypes[custom]; typ != "" {
			delete(macDragFormats, typ)
		}
		delete(macDragTypes, custom)
	})
	delete(macDragTypes, custom)

	withPool(func() {
		typ := macType(custom)
		if !strings.HasPrefix(typ, "dev.etch.mime.") {
			t.Fatalf("macType without UTType = %q, want dev.etch.mime.* prefix", typ)
		}
		delete(macDragFormats, typ)
		if got := macFormat(typ); got != custom {
			t.Fatalf("macFormat(%q) without UTType = %q, want %q", typ, got, custom)
		}
	})
}

// TestDragPreviewPNGValidation verifies DARWIN-09 Part 2:
// malformed, undersized, or oversized preview buffers fall back cleanly to the
// default 32x32 icon without panicking.
func TestDragPreviewPNGValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		preview []byte
		w, h    int
	}{
		{"empty", nil, 16, 16},
		{"odd-bytes", []byte{1, 2, 3}, 1, 1},
		{"undersized", make([]byte, 4*2*2-1), 2, 2},
		{"zero-width", make([]byte, 16), 0, 2},
		{"neg-height", make([]byte, 16), 2, -1},
		{"oversized", make([]byte, 16), 4097, 1},
	} {
		data, w, h := dragPreviewPNG(tc.preview, tc.w, tc.h)
		if data != nil || w != 32 || h != 32 {
			t.Errorf("%s: got len=%d (%dx%d), want nil (32x32)", tc.name, len(data), w, h)
		}
	}

	// Valid 2x1 BGRA preview swaps B/R channels and encodes a readable PNG.
	bgra := []byte{10, 20, 30, 255, 40, 50, 60, 255}
	data, w, h := dragPreviewPNG(bgra, 2, 1)
	if len(data) == 0 || w != 2 || h != 1 {
		t.Fatalf("valid preview: got len=%d (%dx%d), want non-empty (2x1)", len(data), w, h)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 2 || b.Dy() != 1 {
		t.Fatalf("decoded bounds = %v, want 2x1", b)
	}
}

var testNilPasteboardInfoOnce sync.Once

// TestStartDataDragValidationAndNilPasteboardGuards verifies DARWIN-09 Part 2:
// StartDataDrag rejects closed surfaces, active-drag overwrites, and empty
// item lists before mutating macDragSources/s.dataDrag, and nativeDataEvent
// handles nil draggingInfo / nil draggingPasteboard safely.
func TestStartDataDragValidationAndNilPasteboardGuards(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	load()
	testNilPasteboardInfoOnce.Do(func() {
		classDef("EtchTestNilPasteboardInfo", "NSObject", nil, []objc.MethodDef{
			method("draggingPasteboard", func(self id, _ objc.SEL) id { return 0 }),
		})
	})

	b := &Backend{}
	w := &window{b: b, win: 1, lastMouseDown: 1}
	s := &surface{w: w, view: 1}
	sourcesBefore := len(macDragSources)

	// 1. Empty Data.Items() rejected cleanly before allocating/registering src.
	var res transfer.Result
	doneCalled := false
	s.StartDataDrag(driver.DragRequest{
		Data:    transfer.New(),
		Preview: []byte{1, 2, 3}, // malformed preview must not panic
		Width:   4,
		Height:  4,
		Done: func(r transfer.Result) {
			doneCalled = true
			res = r
		},
	})
	if !doneCalled || res.Err == nil || s.dataDrag != nil || len(macDragSources) != sourcesBefore {
		t.Fatalf("empty items drag failed guard: done=%v err=%v active=%v sources=%d/%d",
			doneCalled, res.Err, s.dataDrag, len(macDragSources), sourcesBefore)
	}

	// 2. Active drag must not be overwritten.
	existing := &macDataSource{}
	s.dataDrag = existing
	doneCalled, res = false, transfer.Result{}
	s.StartDataDrag(driver.DragRequest{
		Data: transfer.TextData("hello"),
		Done: func(r transfer.Result) {
			doneCalled = true
			res = r
		},
	})
	if !doneCalled || res.Err == nil || s.dataDrag != existing || len(macDragSources) != sourcesBefore {
		t.Fatalf("active drag overwrite guard failed: done=%v err=%v preserved=%v",
			doneCalled, res.Err, s.dataDrag == existing)
	}
	s.dataDrag = nil

	// 3. Closed window rejected cleanly (and nil Done does not panic).
	w.closed = true
	s.StartDataDrag(driver.DragRequest{Data: transfer.TextData("hello")})
	w.closed = false

	// 4. Nil draggingInfo and nil draggingPasteboard return false safely.
	if s.nativeDataEvent(0, driver.DataDragOver) {
		t.Fatal("nativeDataEvent(0) returned true")
	}
	withPool(func() {
		info := autorelease(send(send(class("EtchTestNilPasteboardInfo"), "alloc"), "init"))
		if s.nativeDataEvent(info, driver.DataDragOver) {
			t.Fatal("nativeDataEvent(nil pasteboard) returned true")
		}
	})
}
