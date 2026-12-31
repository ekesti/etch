//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"os"
	"reflect"
	"testing"

	"ekesti.dev/wlx"
	wlime "ekesti.dev/wlx/ime"
	"ekesti.dev/wlx/proto/core"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	wlseat "ekesti.dev/wlx/seat"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/linux/xdg"
	"ekesti.dev/etch/sys/transfer"
)

func fakeSurface(id uint32) core.Surface {
	return core.SurfaceFromObject(wlx.NewObject(nil, &core.SurfaceInterface, id, 1, 0, 1))
}

func fakeToplevel(id uint32) wlxdg.Toplevel {
	return wlxdg.ToplevelFromObject(wlx.NewObject(nil, &wlxdg.ToplevelInterface, id, 1, 0, 1))
}

type keySink struct {
	testWindowHandler
	got   []driver.SurfaceEvent
	taken func(driver.SurfaceEvent) bool
}

func (k *keySink) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	k.got = append(k.got, ev)
	if k.taken != nil && k.taken(ev) {
		return driver.OutcomeHandled
	}
	return driver.OutcomeIgnored
}

func checkKeyEvents(t *testing.T, got, want []driver.SurfaceEvent) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d:\n%+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != w.Kind || g.Key != w.Key || g.PhysicalKey != w.PhysicalKey ||
			g.Code != w.Code || g.Mods != w.Mods || g.Repeat != w.Repeat || g.Text != w.Text {
			t.Errorf("event %d:\n got %+v\nwant %+v", i, g, w)
		}
	}
}

func newKeyTestFixture() (*Backend, *window, *keySink) {
	b := New().(*Backend)
	sink := &keySink{}
	w := &window{b: b, h: sink}
	b.keyboardFocus = w
	b.pointerFocus = w
	return b, w, sink
}

// Ported from legacy key_event_test.go: lone Super tap reports ModifiersChanged + RawKey with side.
func TestKeyEventSuperTap(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	b.dispatchKeyEvent(w, 126, 0xffec, driver.KeyUnknown, "", true, false)  // Super_R press
	b.dispatchKeyEvent(w, 126, 0xffec, driver.KeyUnknown, "", false, false) // Super_R release
	checkKeyEvents(t, sink.got, []driver.SurfaceEvent{
		{Kind: driver.ModifiersChanged, Mods: driver.ModSuper},
		{Kind: driver.RawKeyPressed, Code: driver.CodeSuperRight, Mods: driver.ModSuper},
		{Kind: driver.ModifiersChanged},
		{Kind: driver.RawKeyReleased, Code: driver.CodeSuperRight},
	})
}

// Ported from legacy key_event_test.go: releasing one Shift while the other is held keeps ModShift.
func TestKeyEventBothShifts(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	b.dispatchKeyEvent(w, 42, 0xffe1, driver.KeyUnknown, "", true, false)  // Shift_L press
	b.dispatchKeyEvent(w, 54, 0xffe2, driver.KeyUnknown, "", true, false)  // Shift_R press
	b.dispatchKeyEvent(w, 42, 0xffe1, driver.KeyUnknown, "", false, false) // Shift_L release
	b.dispatchKeyEvent(w, 54, 0xffe2, driver.KeyUnknown, "", false, false) // Shift_R release
	checkKeyEvents(t, sink.got, []driver.SurfaceEvent{
		{Kind: driver.ModifiersChanged, Mods: driver.ModShift},
		{Kind: driver.RawKeyPressed, Code: driver.CodeShiftLeft, Mods: driver.ModShift},
		{Kind: driver.ModifiersChanged, Mods: driver.ModShift},
		{Kind: driver.RawKeyPressed, Code: driver.CodeShiftRight, Mods: driver.ModShift},
		{Kind: driver.ModifiersChanged, Mods: driver.ModShift},
		{Kind: driver.RawKeyReleased, Code: driver.CodeShiftLeft, Mods: driver.ModShift},
		{Kind: driver.ModifiersChanged},
		{Kind: driver.RawKeyReleased, Code: driver.CodeShiftRight},
	})
}

// Ported from legacy key_event_test.go: keys with no driver.Key come through as RawKey only.
func TestKeyEventRawKeys(t *testing.T) {
	for _, c := range []struct {
		name     string
		sym      uint32
		evdev    uint32
		code     driver.KeyCode
		physical driver.Key
	}{
		{"Caps Lock", 0xffe5, 58, driver.CodeCapsLock, driver.KeyUnknown},
		{"Num Lock", 0xff7f, 69, driver.CodeNumLock, driver.KeyUnknown},
		{"Scroll Lock", 0xff14, 70, driver.CodeScrollLock, driver.KeyUnknown},
		{"Print Screen", 0xff61, 99, driver.CodePrintScreen, driver.KeyUnknown},
		{"Pause", 0xff13, 119, driver.CodePause, driver.KeyUnknown},
		{"AltGr", 0xfe03, 100, driver.CodeAltRight, driver.KeyUnknown},
		{"102nd key", '<', 86, driver.CodeIntlBackslash, driver.KeyUnknown},
		{"keypad 5 without Num Lock", 0xff9d, 76, driver.CodeNumpad5, driver.KeyUnknown},
		{"keypad +", '+', 78, driver.CodeNumpadAdd, driver.KeyUnknown},
	} {
		b, w, sink := newKeyTestFixture()
		key := keysymToKey(c.sym, nil)
		b.dispatchKeyEvent(w, c.evdev, c.sym, key, "", true, false)
		b.dispatchKeyEvent(w, c.evdev, c.sym, key, "", false, false)
		checkKeyEvents(t, sink.got, []driver.SurfaceEvent{
			{Kind: driver.RawKeyPressed, Code: c.code, PhysicalKey: c.physical},
			{Kind: driver.RawKeyReleased, Code: c.code, PhysicalKey: c.physical},
		})
	}
}

// Ported from legacy key_event_test.go: Shift+1 ('!') sends RawKeyPressed + KeyReleased with PhysicalKey+Code.
func TestKeyEventTypedNoKey(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	b.mods = driver.ModShift
	key := keysymToKey('!', nil)
	b.dispatchKeyEvent(w, 2, '!', key, "", true, false)
	b.dispatchKeyEvent(w, 2, '!', key, "", false, false)
	checkKeyEvents(t, sink.got, []driver.SurfaceEvent{
		{Kind: driver.RawKeyPressed, PhysicalKey: driver.Key1, Code: driver.CodeDigit1, Mods: driver.ModShift},
		{Kind: driver.KeyReleased, PhysicalKey: driver.Key1, Code: driver.CodeDigit1, Mods: driver.ModShift},
	})
}

// Ported from legacy key_event_test.go: named keys send KeyPressed/KeyReleased with PhysicalKey and Code.
func TestKeyEventNamedKeys(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	b.dispatchKeyEvent(w, 30, 'a', keysymToKey('a', nil), "", true, false)
	b.dispatchKeyEvent(w, 30, 'a', keysymToKey('a', nil), "", false, false)
	b.dispatchKeyEvent(w, 76, 0xffb5, keysymToKey(0xffb5, nil), "", true, false) // KP_5
	b.dispatchKeyEvent(w, 96, 0xff8d, keysymToKey(0xff8d, nil), "", true, false) // KP_Enter
	checkKeyEvents(t, sink.got, []driver.SurfaceEvent{
		{Kind: driver.KeyPressed, Key: driver.KeyA, PhysicalKey: driver.KeyA, Code: driver.CodeKeyA},
		{Kind: driver.KeyReleased, Key: driver.KeyA, PhysicalKey: driver.KeyA, Code: driver.CodeKeyA},
		{Kind: driver.KeyPressed, Key: driver.Key5, Code: driver.CodeNumpad5},
		{Kind: driver.KeyPressed, Key: driver.KeyEnter, Code: driver.CodeNumpadEnter},
	})
}

// Ported from legacy key_event_test.go: unknown evdev code produces no events; OutcomeHandled suppresses TextInput.
func TestKeyEventUnknownAndOutcomeHandled(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	b.dispatchKeyEvent(w, 300, 0xffffff, driver.KeyUnknown, "", true, false)
	if len(sink.got) != 0 {
		t.Fatalf("unknown key emitted events: %+v", sink.got)
	}

	sink.taken = func(ev driver.SurfaceEvent) bool { return ev.Kind == driver.KeyPressed }
	b.dispatchKeyEvent(w, 30, 'a', driver.KeyA, "a", true, false)
	for _, ev := range sink.got {
		if ev.Kind == driver.TextInput {
			t.Fatalf("OutcomeHandled did not suppress TextInput: %+v", sink.got)
		}
	}

	sink.got = nil
	sink.taken = nil
	b.dispatchKeyEvent(w, 30, 'a', driver.KeyA, "a", true, false)
	checkKeyEvents(t, sink.got, []driver.SurfaceEvent{
		{Kind: driver.KeyPressed, Key: driver.KeyA, PhysicalKey: driver.KeyA, Code: driver.CodeKeyA, Text: "a"},
		{Kind: driver.TextInput, Text: "a"},
	})
}

// Regression test: Etch maps Left=0 (1<<0), Right=1 (1<<1), Middle=2 (1<<2),
// side buttons -> KeyBack/KeyForward, and wl_pointer.enter never overwrites lastInputSerial.
func TestMouseButtonsSideKeysAndGrabSerial(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	w.surface = fakeSurface(0x1234)
	b.windows[w.surface.ID()] = w

	// Button press sets lastInputSerial = 100.
	b.onPointerButton(100, 10, btnRight, true)
	b.onPointerButton(101, 20, btnRight, false)
	b.onPointerButton(102, 30, btnMiddle, true)
	b.onPointerButton(103, 40, btnMiddle, false)
	b.onPointerButton(104, 50, btnSide, true)
	b.onPointerButton(105, 60, btnExtra, false)

	// Pointer enter with serial 999 must NOT clobber lastInputSerial (105).
	b.onPointerEnter(999, w.surface, 10, 20)
	if b.lastInputSerial != 105 {
		t.Fatalf("lastInputSerial = %d after enter(999), want 105", b.lastInputSerial)
	}
	if b.lastEnterSerial != 999 {
		t.Fatalf("lastEnterSerial = %d, want 999", b.lastEnterSerial)
	}

	if len(sink.got) < 6 {
		t.Fatalf("got %d events: %+v", len(sink.got), sink.got)
	}
	if sink.got[0].Kind != driver.PointerDown || sink.got[0].Button != 1 || sink.got[0].Buttons != 1<<1 {
		t.Errorf("right down = %+v, want Button=1 Buttons=0x2", sink.got[0])
	}
	if sink.got[1].Kind != driver.PointerUp || sink.got[1].Button != 1 || sink.got[1].Buttons != 0 {
		t.Errorf("right up = %+v, want Button=1 Buttons=0", sink.got[1])
	}
	if sink.got[2].Kind != driver.PointerDown || sink.got[2].Button != 2 || sink.got[2].Buttons != 1<<2 {
		t.Errorf("middle down = %+v, want Button=2 Buttons=0x4", sink.got[2])
	}
	if sink.got[4].Kind != driver.KeyPressed || sink.got[4].Key != driver.KeyBack {
		t.Errorf("side button = %+v, want KeyPressed KeyBack", sink.got[4])
	}
	if sink.got[5].Kind != driver.KeyReleased || sink.got[5].Key != driver.KeyForward {
		t.Errorf("extra button = %+v, want KeyReleased KeyForward", sink.got[5])
	}
}

// Ported from legacy touchpoint_test.go (#1879): monotonic IDs across reused slots,
// multi-finger tracking, unknown/duplicate guards, and reset.
func TestTouchPoints(t *testing.T) {
	type step struct {
		op   int // 0=begin, 1=move, 2=end, 3=reset
		slot int32
	}
	type out struct {
		kind driver.SurfaceEventKind
		id   uint64
	}
	for _, tc := range []struct {
		name  string
		steps []step
		want  []out
	}{
		{"one finger", []step{{0, 0}, {1, 0}, {2, 0}}, []out{{driver.TouchDown, 1}, {driver.TouchMove, 1}, {driver.TouchUp, 1}}},
		{"slot reused gets fresh ID", []step{{0, 0}, {2, 0}, {0, 0}, {2, 0}},
			[]out{{driver.TouchDown, 1}, {driver.TouchUp, 1}, {driver.TouchDown, 2}, {driver.TouchUp, 2}}},
		{"four fingers", []step{
			{0, 0}, {0, 1}, {0, 2}, {0, 3},
			{1, 2}, {1, 0}, {2, 1}, {2, 3},
		}, []out{
			{driver.TouchDown, 1}, {driver.TouchDown, 2}, {driver.TouchDown, 3}, {driver.TouchDown, 4},
			{driver.TouchMove, 3}, {driver.TouchMove, 1}, {driver.TouchUp, 2}, {driver.TouchUp, 4},
		}},
		{"reset cancels active", []step{{0, 0}, {0, 1}, {3, 0}, {0, 0}, {1, 1}},
			[]out{{driver.TouchDown, 1}, {driver.TouchDown, 2}, {driver.TouchCancel, 1}, {driver.TouchCancel, 2}, {driver.TouchDown, 3}}},
		{"unknown slot ignored", []step{{1, 5}, {2, 5}}, nil},
		{"duplicate begin ignored", []step{{0, 0}, {0, 0}}, []out{{driver.TouchDown, 1}}},
	} {
		var p touchPoints
		var got []out
		for _, s := range tc.steps {
			switch s.op {
			case 0:
				if id, ok := p.begin(s.slot, nil, 0, 0); ok {
					got = append(got, out{driver.TouchDown, id})
				}
			case 1:
				if pt, ok := p.move(s.slot, 0, 0); ok {
					got = append(got, out{driver.TouchMove, pt.id})
				}
			case 2:
				if pt, ok := p.end(s.slot); ok {
					got = append(got, out{driver.TouchUp, pt.id})
				}
			case 3:
				for _, pt := range p.reset() {
					got = append(got, out{driver.TouchCancel, pt.id})
				}
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %v\nwant %v", tc.name, got, tc.want)
		}
	}
}

// Regression test: CJK preedit byte->rune conversion, Escape cancel clearing preedit,
// surrounding rune->byte conversion, and delete_surrounding_text.
func TestIMECJKOffsetsCancelAndDeleteSurrounding(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	w.surface = fakeSurface(0x5678)
	b.windows[w.surface.ID()] = w
	w.textInputState = driver.TextInputState{Active: true, Text: "你好世界", Start: 2, End: 2}

	// Surrounding text must convert rune offset 2 in "你好世界" to UTF-8 byte offset 6.
	text, cur, anc, ok := surroundingForTextInput(w.textInputState)
	if !ok || text != "你好世界" || cur != 6 || anc != 6 {
		t.Fatalf("surroundingForTextInput = (%q, %d, %d, %v), want (%q, 6, 6, true)", text, cur, anc, ok, "你好世界")
	}

	b.onTextInputEnter(w.surface)

	// Wayland sends preedit "你好" (6 bytes, 2 runes) with cursor at byte 3..6 -> rune 1..2.
	b.onTextInputDone(wlime.Event{HasPreedit: true, Preedit: "你好", PreeditBeg: 3, PreeditEnd: 6})

	// User presses Escape: Wayland sends done with NO preedit_string -> must cancel composition.
	b.onTextInputDone(wlime.Event{})

	// IME deletes 3 UTF-8 bytes (1 CJK rune "好") before cursor at rune 2 -> Replace From=1 To=2.
	b.onTextInputDone(wlime.Event{HasDelete: true, DeleteBefore: 3})

	if len(sink.got) != 3 {
		t.Fatalf("got %d IME events, want 3: %+v", len(sink.got), sink.got)
	}
	if ev := sink.got[0]; ev.Kind != driver.TextComposition || ev.Text != "你好" || ev.Caret != 1 || ev.CompositionSelStart != 1 || ev.CompositionSelEnd != 2 {
		t.Errorf("preedit event = %+v, want Text=你好 Caret=1 Sel=[1,2]", ev)
	}
	if ev := sink.got[1]; ev.Kind != driver.TextComposition || ev.Text != "" || !ev.Canceled {
		t.Errorf("cancel event = %+v, want empty Canceled TextComposition", ev)
	}
	if ev := sink.got[2]; ev.Kind != driver.TextInput || !ev.Replace || ev.From != 1 || ev.To != 2 {
		t.Errorf("delete_surrounding event = %+v, want Replace From=1 To=2", ev)
	}
}

// Ported from legacy layer_test.go.
func TestOverlayWindow(t *testing.T) {
	overlay := func() driver.WindowOptions {
		return driver.WindowOptions{Level: driver.LevelFloating, SkipTaskbar: true, Frameless: true}
	}
	if o := overlay(); !overlayWindow(&o) {
		t.Error("frameless floating skip-taskbar window should be an overlay")
	}
	for name, change := range map[string]func(*driver.WindowOptions){
		"normal level":   func(o *driver.WindowOptions) { o.Level = driver.LevelNormal },
		"in the taskbar": func(o *driver.WindowOptions) { o.SkipTaskbar = false },
		"with a frame":   func(o *driver.WindowOptions) { o.Frameless = false },
		"a panel":        func(o *driver.WindowOptions) { o.Panel = true },
		"a flyout":       func(o *driver.WindowOptions) { o.Flyout = &driver.Flyout{} },
		"a child":        func(o *driver.WindowOptions) { o.Parent = &window{} },
	} {
		o := overlay()
		change(&o)
		if overlayWindow(&o) {
			t.Errorf("%s: unexpectedly treated as overlay", name)
		}
	}
}

// Ported from legacy signal_test.go (#1770): Signal before Init is a safe no-op.
func TestSignalBeforeInit(t *testing.T) {
	b := New().(*Backend)
	b.Signal()
	b.Wake()
}

// Ported from legacy menu_test.go (#1835): deterministic, collision-free tray IDs.
func TestTrayName(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("DBUS_SESSION_BUS_ADDRESS not set")
	}
	b := New().(*Backend)
	b.bus = xdg.NewBus(nil)
	defer b.bus.Close()

	if got := b.trayName("main", "notes", 1); got != "notes-main" {
		t.Errorf("trayName(main, notes, 1) = %q, want notes-main", got)
	}
	if got := b.trayName("main", "", 3); got != "etch-main" {
		t.Errorf("trayName(main, '', 3) = %q, want etch-main", got)
	}
	if got := b.trayName("", "notes", 4); got != "notes-4" {
		t.Errorf("trayName('', notes, 4) = %q, want notes-4", got)
	}
	if got := b.trayName("", "", 4); got != "etch-4" {
		t.Errorf("trayName('', '', 4) = %q, want etch-4", got)
	}

	t1, err := xdg.NewTray(b.bus, nil, "notes-main", noopTrayHandler{}, nil, nil)
	if err != nil {
		t.Fatalf("NewTray: %v", err)
	}
	defer t1.Destroy()
	b.trays = append(b.trays, t1)
	if got := b.trayName("main", "notes", 2); got != "notes-main-2" {
		t.Errorf("duplicate trayName = %q, want notes-main-2", got)
	}
	t2, err := xdg.NewTray(b.bus, nil, "notes-main-2", noopTrayHandler{}, nil, nil)
	if err != nil {
		t.Fatalf("NewTray 2: %v", err)
	}
	defer t2.Destroy()
	b.trays = append(b.trays, t2)
	if got := b.trayName("main", "notes", 3); got != "notes-main-3" {
		t.Errorf("third trayName = %q, want notes-main-3", got)
	}
	t1.Destroy()
	if got := b.trayName("main", "notes", 4); got != "notes-main" {
		t.Errorf("trayName after Destroy = %q, want notes-main", got)
	}
}

func TestParseURIListNoDoubleUnescape(t *testing.T) {
	got := parseURIList("# comment\r\nfile:///tmp/hello%20world.txt\r\nfile:///tmp/100%2520.txt\nfile://remote.host/etc/passwd\nhttps://example.com/x\nfile:///tmp/nul.png\x00")
	want := []string{"/tmp/hello world.txt", "/tmp/100%20.txt", "/tmp/nul.png"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseURIList = %q, want %q", got, want)
	}
}

func TestTextInputContentTypeEnums(t *testing.T) {
	for _, tc := range []struct {
		p       driver.TextInputPurpose
		hint    uint32
		purpose uint32
	}{
		{driver.TextPurposeNormal, 0, 0},
		{driver.TextPurposeNumber, 0, 3},
		{driver.TextPurposeURL, 0, 5},
		{driver.TextPurposeEmail, 0, 6},
		{driver.TextPurposePassword, 0x40 | 0x80, 8},
		{driver.TextPurposeMultiline, 0x200, 0},
	} {
		h, p := textInputContentType(tc.p)
		if h != tc.hint || p != tc.purpose {
			t.Errorf("purpose=%v: got (%#x, %d), want (%#x, %d)", tc.p, h, p, tc.hint, tc.purpose)
		}
	}
}

func TestKeyReleasedClearsText(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	b.dispatchKeyEvent(w, 30, 'a', driver.KeyA, "a", true, false)
	b.dispatchKeyEvent(w, 30, 'a', driver.KeyA, "a", false, false)
	if len(sink.got) != 3 {
		t.Fatalf("got %d events: %+v", len(sink.got), sink.got)
	}
	if sink.got[2].Kind != driver.KeyReleased || sink.got[2].Text != "" {
		t.Fatalf("KeyReleased event = %+v, want empty Text", sink.got[2])
	}
}

func TestPreciseScrollPhases(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	send := func(dy float64, stopped bool) {
		b.onPointerAxis(wlseat.AxisFrame{
			HasAxis:   dy != 0,
			DY:        dy,
			HasSource: true,
			Source:    core.PointerAxisSourceFinger,
			StopX:     stopped,
			StopY:     stopped,
		})
	}
	send(10, false)
	send(12, false)
	send(0, true)
	send(5, false)

	want := []driver.ScrollPhase{
		driver.ScrollPhaseBegan,
		driver.ScrollPhaseChanged,
		driver.ScrollPhaseEnded,
		driver.ScrollPhaseBegan,
	}
	if len(sink.got) != len(want) {
		t.Fatalf("got %d scroll events, want %d: %+v", len(sink.got), len(want), sink.got)
	}
	for i, wp := range want {
		if sink.got[i].ScrollPhase != wp {
			t.Errorf("scroll[%d].ScrollPhase = %v, want %v", i, sink.got[i].ScrollPhase, wp)
		}
	}
	_ = w
}

func TestXDGPositionerAnchorsAndResizeEdge(t *testing.T) {
	f := driver.Flyout{Side: driver.SideTop, Align: driver.AlignEnd, Gap: 8}
	ra, wa, dx, dy := f.Gravities()
	if got := xdgPositionerAnchor(ra); got != 7 /* top_right */ {
		t.Errorf("SideTop+AlignEnd anchor = %d, want 7 (top_right)", got)
	}
	if got := xdgPositionerAnchor(driver.Gravity{X: -wa.X, Y: -wa.Y}); got != 5 /* top_left */ {
		t.Errorf("SideTop+AlignEnd gravity = %d, want 5 (top_left)", got)
	}
	if dx != 0 || dy != -8 {
		t.Errorf("SideTop+AlignEnd offset = (%d,%d), want (0,-8)", dx, dy)
	}

	w := &window{
		opts:        &driver.WindowOptions{Frameless: true},
		xdgToplevel: fakeToplevel(1),
		resizable:   true,
		width:       400,
		height:      300,
	}
	if got := w.resizeEdgeAt(2, 2); got != wlxdg.ToplevelResizeEdgeTopLeft {
		t.Errorf("top-left edge = %d, want %d", got, wlxdg.ToplevelResizeEdgeTopLeft)
	}
	if got := w.resizeEdgeAt(200, 150); got != wlxdg.ToplevelResizeEdgeNone {
		t.Errorf("interior edge = %d, want 0", got)
	}
	if got := w.resizeEdgeAt(398, 298); got != wlxdg.ToplevelResizeEdgeBottomRight {
		t.Errorf("bottom-right edge = %d, want %d", got, wlxdg.ToplevelResizeEdgeBottomRight)
	}
	w.tiled = true
	if got := w.resizeEdgeAt(2, 2); got != wlxdg.ToplevelResizeEdgeNone {
		t.Errorf("tiled window edge = %d, want 0", got)
	}

	ov := &windowButtonsOverlay{buttons: []string{"minimize", "maximize", "close"}, height: titleBarDefaultHeight}
	if got := ov.buttonAt(0, 10); got != -1 {
		t.Errorf("buttonAt(0, 10) = %d, want -1", got)
	}
	if got := ov.buttonAt(5.5, 10); got != -1 {
		t.Errorf("buttonAt(5.5, 10) = %d, want -1", got)
	}
	if got := ov.buttonAt(10, 10); got != 0 {
		t.Errorf("buttonAt(10, 10) = %d, want 0", got)
	}
	if got := ov.buttonAt(70, 10); got != 2 {
		t.Errorf("buttonAt(70, 10) = %d, want 2", got)
	}
	if got := ov.buttonAt(70, -1); got != -1 {
		t.Errorf("buttonAt(70, -1) = %d, want -1", got)
	}
	if got := ov.buttonAt(70, float64(titleBarDefaultHeight)); got != -1 {
		t.Errorf("buttonAt(70, height) = %d, want -1", got)
	}
}

func TestClipboardWatchGenEmptyWriteAndFileListFormat(t *testing.T) {
	b := New().(*Backend)
	c := newClipboard(b)

	called := 0
	stop1, _ := c.WatchChanges(func() { called += 1 })
	stop2, _ := c.WatchChanges(func() { called += 10 })
	stop1() // stale stop must not remove the second watcher
	if c.watchFn == nil {
		t.Fatal("stale stop1 cleared newer watchFn")
	}
	c.watchFn()
	if called != 10 {
		t.Fatalf("called = %d, want 10", called)
	}
	stop2()
	if c.watchFn != nil {
		t.Fatal("stop2 did not clear watchFn")
	}

	released := false
	if err := c.WriteData(transfer.Data{}, false, func() { released = true }); err != nil {
		t.Fatalf("empty WriteData: %v", err)
	}
	if !released {
		t.Fatal("empty WriteData did not invoke released callback")
	}

	fmts := formatsFromMIMEs([]string{"text/uri-list", string(driver.DragSessionFormat)})
	hasURI, hasFile, hasSession := false, false, false
	for _, f := range fmts {
		if f == transfer.URIList {
			hasURI = true
		}
		if f == transfer.FileList {
			hasFile = true
		}
		if f == driver.DragSessionFormat {
			hasSession = true
		}
	}
	if !hasURI || !hasFile || hasSession {
		t.Fatalf("Formats() = %v, want URIList+FileList without DragSessionFormat", fmts)
	}
}

type fakeTextClient struct {
	marked     string
	markedSel  driver.TextRange
	hasMark    bool
	unmarked   int
	replaced   []string
	replaceRng []*driver.TextRange
}

func (f *fakeTextClient) TextForRange(r driver.TextRange) (string, driver.TextRange) { return "", r }
func (f *fakeTextClient) Selection() driver.TextSelection                            { return driver.TextSelection{} }
func (f *fakeTextClient) MarkedRange() (driver.TextRange, bool) {
	if !f.hasMark {
		return driver.TextRange{}, false
	}
	return driver.TextRange{Start: 0, End: driver.UTF16Len(f.marked)}, true
}
func (f *fakeTextClient) ReplaceText(r *driver.TextRange, s string) {
	f.replaceRng = append(f.replaceRng, r)
	f.replaced = append(f.replaced, s)
	f.hasMark = false
	f.marked = ""
}
func (f *fakeTextClient) SetMarkedText(_ *driver.TextRange, s string, sel driver.TextRange) {
	f.marked = s
	f.markedSel = sel
	f.hasMark = s != ""
}
func (f *fakeTextClient) UnmarkText() {
	f.unmarked++
	f.hasMark = false
}
func (f *fakeTextClient) BoundsForRange(driver.TextRange) (geom.RectF, driver.TextRange, bool) {
	return geom.RectF{}, driver.TextRange{}, false
}
func (f *fakeTextClient) IndexForPoint(float64, float64) (int, bool) { return 0, false }

func TestTextInputClientTypingAndIME(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	w.surface = fakeSurface(0x9999)
	b.windows[w.surface.ID()] = w
	client := &fakeTextClient{}
	w.textInputState = driver.TextInputState{Active: true, Client: client}

	// Regular key press routes text through TextInputClient.ReplaceText instead of TextInput event.
	b.dispatchKeyEvent(w, 30, 'a', driver.KeyA, "a", true, false)
	if len(client.replaced) != 1 || client.replaced[0] != "a" {
		t.Fatalf("typed client.replaced = %v, want [a]", client.replaced)
	}
	for _, ev := range sink.got {
		if ev.Kind == driver.TextInput {
			t.Fatalf("unexpected TextInput event when TextInputClient is active: %+v", ev)
		}
	}

	// IME preedit + commit replaces the active marked range atomically via ReplaceText(nil, commit).
	b.onTextInputEnter(w.surface)
	b.onTextInputDone(wlime.Event{HasPreedit: true, Preedit: "你好", PreeditBeg: 3, PreeditEnd: 6})
	if !client.hasMark || client.marked != "你好" || client.markedSel != (driver.TextRange{Start: 1, End: 2}) {
		t.Fatalf("marked = (%q, %+v, has=%v), want (你好, {1 2}, true)", client.marked, client.markedSel, client.hasMark)
	}

	b.onTextInputDone(wlime.Event{HasCommit: true, Commit: "世界"})
	if client.unmarked != 0 || client.hasMark || len(client.replaced) != 2 || client.replaced[1] != "世界" || client.replaceRng[1] != nil {
		t.Fatalf("after commit: unmarked=%d hasMark=%v replaced=%v rng=%+v", client.unmarked, client.hasMark, client.replaced, client.replaceRng)
	}
}

func TestCollectMultiItemMIMEs(t *testing.T) {
	// Multi-item FileData must keep all paths joined with CRLF, not just the first item.
	fd, err := transfer.FileData("/tmp/first.txt", "/tmp/second.txt")
	if err != nil {
		t.Fatal(err)
	}
	mimes, err := collectTransferMIMEs(fd)
	if err != nil {
		t.Fatal(err)
	}
	gotURIs := parseURIList(string(mimes["text/uri-list"]))
	wantURIs := []string{"/tmp/first.txt", "/tmp/second.txt"}
	if !reflect.DeepEqual(gotURIs, wantURIs) {
		t.Fatalf("collectTransferMIMEs(FilesData) URIs = %q, want %q", gotURIs, wantURIs)
	}
}

func TestAxisStopWithoutSourceTouchRemoveAndFrameTimerIsolation(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	// Start precise scroll, then deliver standalone axis_stop with HasSource=false.
	b.onPointerAxis(wlseat.AxisFrame{HasAxis: true, DY: 8, HasSource: true, Source: core.PointerAxisSourceFinger})
	b.onPointerAxis(wlseat.AxisFrame{StopY: true})
	if len(sink.got) != 2 || !sink.got[1].Precise || sink.got[1].ScrollPhase != driver.ScrollPhaseEnded {
		t.Fatalf("standalone axis_stop events = %+v", sink.got)
	}

	// Touch points belonging to a closed window must be purged.
	var tp touchPoints
	tp.begin(0, w, 10, 10)
	other := &window{}
	tp.begin(1, other, 20, 20)
	tp.removeWindow(w)
	if len(tp.down) != 1 || tp.down[0].win != other {
		t.Fatalf("touchPoints after removeWindow = %+v", tp.down)
	}

	// onFrameTimerTick must not clobber a window waiting on paced wl_surface.frame.
	pacedSink := &keySink{}
	pacedWin := &window{b: b, h: pacedSink, surface: fakeSurface(0x2222), configured: true, visible: true, frameRequested: true, frameImmediate: false}
	immSink := &keySink{}
	immWin := &window{b: b, h: immSink, surface: fakeSurface(0x3333), configured: true, visible: true, frameRequested: true, frameImmediate: true}
	b.windows[pacedWin.surface.ID()] = pacedWin
	b.windows[immWin.surface.ID()] = immWin
	b.onFrameTimerTick()
	if len(pacedSink.got) != 0 {
		t.Fatalf("paced window received timer frame: %+v", pacedSink.got)
	}
	if len(immSink.got) != 1 || immSink.got[0].Kind != driver.SurfaceFrame {
		t.Fatalf("immediate window events = %+v, want 1 SurfaceFrame", immSink.got)
	}

	// Multiline message box wrapping splits newlines and wraps long text.
	face := chromeFace()
	lines := wrapLines("First line\nSecond line with several words that should wrap cleanly", 160, func(s string) int { return measureText(face, s) })
	if len(lines) < 3 || lines[0] != "First line" {
		t.Fatalf("wrapLines = %q", lines)
	}

	// Window buttons respect Closable/Maximizable/Resizable/Minimizable flags.
	ctrlWin := &window{minimizable: true, maximizable: true, resizable: false, closable: false}
	if !ctrlWin.controlButtonEnabled(winBtnMinimize) || ctrlWin.controlButtonEnabled(winBtnMaximize) || ctrlWin.controlButtonEnabled(winBtnClose) {
		t.Fatalf("controlButtonEnabled mismatch: min=%v max=%v close=%v",
			ctrlWin.controlButtonEnabled(winBtnMinimize), ctrlWin.controlButtonEnabled(winBtnMaximize), ctrlWin.controlButtonEnabled(winBtnClose))
	}
}

func TestXKBShiftedSymbolKeyFallback(t *testing.T) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("WAYLAND_DISPLAY not set")
	}
	b := New().(*Backend)
	if err := b.Init(noopAppHandler{}, driver.AppOptions{Name: "EtchXKBShift"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer b.cleanup()
	if !b.xkb.Ready() {
		t.Skip("no XKB keymap received from compositor")
	}
	// Simulate Shift held (depressed bit 0 = Shift in standard XKB keymaps).
	b.xkb.UpdateModifiers(1, 0, 0, 0)
	defer b.xkb.UpdateModifiers(0, 0, 0, 0)
	// Evdev keycode 2 = '1' / '!' on US layout.
	_, key, text := translateXKBKey(b.xkb, 2)
	if key == driver.KeyUnknown {
		t.Fatalf("Shift+1 translated to KeyUnknown (text=%q)", text)
	}
}

func TestPopupMenuUpArrowPressDragAndScroll(t *testing.T) {
	pm := &popupMenu{
		width:         200,
		height:        60,
		contentHeight: 150,
		hoverIdx:      -1,
		pressedIdx:    -1,
		openSubIdx:    -1,
		rows: []popupMenuRow{
			{item: &driver.MenuItem{ID: 1, Enabled: true}, y: 6, h: 30},
			{sep: true, y: 36, h: 9},
			{item: &driver.MenuItem{ID: 2, Enabled: true}, y: 45, h: 30},
			{item: &driver.MenuItem{ID: 3, Enabled: true}, y: 75, h: 30},
		},
	}
	// Up Arrow with hoverIdx == -1 must select the last clickable item without panicking.
	pm.stepSelection(-1)
	if pm.hoverIdx != 3 {
		t.Fatalf("Up Arrow from -1 selected %d, want 3", pm.hoverIdx)
	}
	if pm.scrollY <= 0 {
		t.Fatalf("scrollY = %d after jumping to bottom row, want > 0", pm.scrollY)
	}
	pm.onPointerScroll(-200)
	if pm.scrollY != 0 {
		t.Fatalf("scrollY after scroll up = %d, want 0", pm.scrollY)
	}
	// Press inside row 0, release outside -> must NOT activate.
	pm.onPointerButton(etchMouseLeft, true, 20, 15, 0)
	pm.onPointerButton(etchMouseLeft, false, 250, 15, 0)
	if pm.chosenID != 0 || pm.done {
		t.Fatalf("outside release activated row: chosen=%d done=%v", pm.chosenID, pm.done)
	}
	// Release without press -> must NOT activate.
	pm.onPointerButton(etchMouseLeft, false, 20, 15, 0)
	if pm.chosenID != 0 || pm.done {
		t.Fatalf("unmatched release activated row: chosen=%d done=%v", pm.chosenID, pm.done)
	}
	// Press and release on same row -> activates.
	pm.onPointerButton(etchMouseLeft, true, 20, 15, 0)
	pm.onPointerButton(etchMouseLeft, false, 20, 15, 0)
	if pm.chosenID != 1 || !pm.done {
		t.Fatalf("matching click result: chosen=%d done=%v, want 1/true", pm.chosenID, pm.done)
	}
}

func TestClipboardReadMissingMIMESkipsPipeAndFlushContract(t *testing.T) {
	b := New().(*Backend)
	c := newClipboard(b)
	if got := c.ReadHTML(); got != "" {
		t.Fatalf("ReadHTML without selection = %q, want empty", got)
	}
	if got := c.ReadImage(); got != nil {
		t.Fatalf("ReadImage without selection = %v, want nil", got)
	}
	if err := c.Flush(); err != nil {
		t.Fatalf("Flush without owned clipboard = %v, want nil", err)
	}
	c.ownedData = map[string][]byte{"text/plain": []byte("hello")}
	c.ownedTransfer = transfer.TextData("hello")
	if got := c.ReadHTML(); got != "" {
		t.Fatalf("ReadHTML without text/html = %q, want empty", got)
	}
	if got := c.ReadImage(); got != nil {
		t.Fatalf("ReadImage without image/png = %v, want nil", got)
	}
	if err := c.Flush(); err != driver.ErrClipboardPersistence {
		t.Fatalf("Flush with owned clipboard = %v, want ErrClipboardPersistence", err)
	}
}

func TestTwoAxisScrollPasswordIMEAndCSDResize(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	// Diagonal touchpad scroll: stopping X alone must not end Y gesture.
	b.onPointerAxis(wlseat.AxisFrame{HasAxis: true, DX: 4, DY: 8, HasSource: true, Source: core.PointerAxisSourceFinger})
	b.onPointerAxis(wlseat.AxisFrame{HasAxis: true, DY: 6, StopX: true, HasSource: true, Source: core.PointerAxisSourceFinger})
	b.onPointerAxis(wlseat.AxisFrame{StopY: true})
	if len(sink.got) != 3 {
		t.Fatalf("two-axis scroll events = %d, want 3: %+v", len(sink.got), sink.got)
	}
	if sink.got[0].ScrollPhase != driver.ScrollPhaseBegan ||
		sink.got[1].ScrollPhase != driver.ScrollPhaseChanged ||
		sink.got[2].ScrollPhase != driver.ScrollPhaseEnded {
		t.Fatalf("two-axis scroll phases = %v,%v,%v", sink.got[0].ScrollPhase, sink.got[1].ScrollPhase, sink.got[2].ScrollPhase)
	}

	// Password IME must ignore delete_surrounding_text.
	sink.got = nil
	w.surface = fakeSurface(0x9999)
	b.windows[w.surface.ID()] = w
	w.textInputState = driver.TextInputState{Active: true, Purpose: driver.TextPurposePassword, Text: "secret", Start: 6, End: 6}
	b.onTextInputEnter(w.surface)
	b.onTextInputDone(wlime.Event{HasDelete: true, DeleteBefore: 3})
	if len(sink.got) != 0 {
		t.Fatalf("password IME emitted events on delete_surrounding_text: %+v", sink.got)
	}

	// CSD window allows bottom/left/right resize on content surface, and top/corner resize on CSD bar.
	csdWin := &window{b: b, xdgToplevel: fakeToplevel(1), csdMode: true, resizable: true, width: 400, height: 300}
	if got := csdWin.resizeEdgeAt(200, 2); got != wlxdg.ToplevelResizeEdgeNone {
		t.Fatalf("CSD content top edge = %d, want none (bar handles top)", got)
	}
	if got := csdWin.resizeEdgeAt(398, 298); got != wlxdg.ToplevelResizeEdgeBottomRight {
		t.Fatalf("CSD content bottom-right edge = %d, want %d", got, wlxdg.ToplevelResizeEdgeBottomRight)
	}
	bar := &csdTitleBar{w: csdWin, width: 400, height: csdTitleBarHeight}
	if got := bar.resizeEdgeAt(200, 1); got != wlxdg.ToplevelResizeEdgeTop {
		t.Fatalf("CSD bar top edge = %d, want %d", got, wlxdg.ToplevelResizeEdgeTop)
	}
	if got := bar.resizeEdgeAt(2, 2); got != wlxdg.ToplevelResizeEdgeTopLeft {
		t.Fatalf("CSD bar top-left edge = %d, want %d", got, wlxdg.ToplevelResizeEdgeTopLeft)
	}
	// Stale configure during unmapSync must be ignored.
	csdWin.unmapSync = core.CallbackFromObject(wlx.NewObject(nil, &core.CallbackInterface, 0x5555, 1, 0, 1))
	csdWin.pendingConf = true
	csdWin.pendingW, csdWin.pendingH = 800, 600
	csdWin.handleXdgSurfaceConfigure(99)
	if csdWin.configured || csdWin.width != 400 {
		t.Fatalf("configure during unmapSync was not ignored: configured=%v width=%d", csdWin.configured, csdWin.width)
	}
}
