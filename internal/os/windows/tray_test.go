//go:build windows && (amd64 || arm64)

package windows

import (
	"bytes"
	"encoding/json/v2"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"syscall"
	"testing"

	"ekesti.dev/etch/internal/logging"
)

// TestTrayNumber numbers icons by their IDs, whatever order they come in,
// apart from the numbers NewTray counts.
func TestTrayNumber(t *testing.T) {
	number := func(ids ...string) map[string]uint32 {
		b := &Backend{trays: map[uint32]*tray{}}
		out := map[string]uint32{}
		for _, id := range ids {
			b.nextTray++
			tr := &tray{b: b, id: b.nextTray}
			b.trays[tr.id] = tr
			tr.SetID(id)
			if b.trays[tr.id] != tr || len(b.trays) != int(b.nextTray) {
				t.Fatalf("%q: the icons are %v", id, b.trays)
			}
			out[id] = tr.id
		}
		return out
	}
	a, b := number("app.cpu", "app.memory"), number("app.memory", "app.cpu")
	for id, n := range a {
		if b[id] != n {
			t.Errorf("%q is %#x, then %#x", id, n, b[id])
		}
		if n&(1<<31) == 0 {
			t.Errorf("%q is %#x, which NewTray may count to", id, n)
		}
	}
	if a["app.cpu"] == a["app.memory"] {
		t.Error("two IDs have one number")
	}
	// Without an ID, or with one another icon has, an icon keeps its own.
	if n := number("")[""]; n != 1 {
		t.Errorf("an icon without an ID is %#x", n)
	}
	if twice := number("app.cpu", "app.cpu"); twice["app.cpu"] != 2 {
		t.Errorf("an icon with the ID of another is %#x", twice["app.cpu"])
	}
}

// TestWhiten draws a template image white on a dark taskbar, as macOS
// tints it, keeping its shape.
func TestWhiten(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color.NRGBA{0, 0, 0, 255})
	src.SetNRGBA(1, 0, color.NRGBA{0, 0, 0, 56})
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	out, err := whiten(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	for x, a := range []uint8{255, 56} {
		if c := color.NRGBAModel.Convert(img.At(x, 0)).(color.NRGBA); c != (color.NRGBA{255, 255, 255, a}) {
			t.Errorf("pixel %d is %v", x, c)
		}
	}
}

// TestTrayRefused adds an icon the notification area refuses: it stays
// unadded, which the next add retries, and the log says so once, rather
// than every time.
func TestTrayRefused(t *testing.T) {
	orig := shellNotifyIcon
	t.Cleanup(func() { shellNotifyIcon = orig })
	calls := 0
	shellNotifyIcon = func(msg uintptr, d *notifyIconData) (uintptr, error) {
		calls++
		return 0, syscall.Errno(1460) // ERROR_TIMEOUT
	}
	var out bytes.Buffer
	logging.SetLogger(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { logging.SetLogger(nil) })
	b := &Backend{trays: map[uint32]*tray{}}
	tr := &tray{b: b, id: 1, tip: "private tooltip"}
	b.trays[tr.id] = tr
	tr.add()
	tr.add()
	if tr.added {
		t.Fatal("an icon the notification area refused is added")
	}
	if calls != 4 {
		t.Errorf("expected 4 Shell_NotifyIconW attempts (add+modify twice), got %d", calls)
	}
	var warning struct {
		Level     string `json:"level"`
		Subsystem string `json:"subsystem"`
		TrayID    uint32 `json:"tray_id"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &warning); err != nil {
		t.Fatalf("expected one tray warning, got %q: %v", out.String(), err)
	}
	if warning.Level != "WARN" || warning.Subsystem != "tray" || warning.TrayID != tr.id || warning.Error != syscall.Errno(1460).Error() {
		t.Errorf("unexpected tray warning: %+v", warning)
	}
	if bytes.Contains(out.Bytes(), []byte(tr.tip)) {
		t.Error("tray warning exposed the tooltip")
	}
	tr.Destroy()
}

// TestTraysAppearanceTemporary turns the taskbar dark or light while a
// notification's temporary icon shows: it has no handler to tell.
func TestTraysAppearanceTemporary(t *testing.T) {
	b := &Backend{trays: map[uint32]*tray{}}
	tr := &tray{b: b, id: 1, temporary: true}
	tr.dark = !tr.Dark()
	b.trays[tr.id] = tr
	b.traysAppearance()
}

// TestTrayMenuAt opens the menus of icons as Windows 11 opens its own:
// centered on the icon, away from the taskbar by the gap, on whichever
// side of the monitor the taskbar is.
func TestTrayMenuAt(t *testing.T) {
	const gap = 24
	for _, c := range []struct {
		name    string
		icon    rect
		bar     rect
		edge    uint32
		pt      point
		flags   uintptr
		exclude rect
	}{
		{"bottom", rect{1800, 2100, 1840, 2140}, rect{0, 2064, 3840, 2160}, 3,
			point{1820, 2040}, tpmCenterAlign | tpmBottomAlign | tpmVertical, rect{0, 2040, 3840, 2160}},
		{"top", rect{1800, 20, 1840, 60}, rect{0, 0, 3840, 96}, abeTop,
			point{1820, 120}, tpmCenterAlign | tpmVertical, rect{0, 0, 3840, 120}},
		{"left", rect{20, 1800, 60, 1840}, rect{0, 0, 96, 2160}, abeLeft,
			point{120, 1820}, tpmVCenterAlign, rect{0, 0, 120, 2160}},
		{"right", rect{3780, 1800, 3820, 1840}, rect{3744, 0, 3840, 2160}, abeRight,
			point{3720, 1820}, tpmRightAlign | tpmVCenterAlign, rect{3720, 0, 3840, 2160}},
		// A second monitor, left of the primary, with negative
		// coordinates.
		{"bottom, left monitor", rect{-200, 1040, -170, 1070}, rect{-1920, 1032, 0, 1080}, 3,
			point{-185, 1008}, tpmCenterAlign | tpmBottomAlign | tpmVertical, rect{-1920, 1008, 0, 1080}},
	} {
		pt, flags, exclude := trayMenuAt(c.icon, c.bar, c.edge, gap)
		if pt != c.pt || flags != c.flags || exclude != c.exclude {
			t.Errorf("%s: at %v, flags %#x, out of %v; want %v, %#x, %v", c.name, pt, flags, exclude, c.pt, c.flags, c.exclude)
		}
		if !overlaps(c.icon, c.bar) {
			t.Errorf("%s: the icon is not on the taskbar", c.name)
		}
	}
	if overlaps(rect{0, 0, 10, 10}, rect{10, 0, 20, 10}) {
		t.Error("rectangles that touch overlap")
	}
}
