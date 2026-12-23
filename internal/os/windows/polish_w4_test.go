//go:build windows && (amd64 || arm64)

package windows

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
)

func TestWIN13ToPxAndToDIPNegativeRounding(t *testing.T) {
	if got := toPx(-1, 96); got != -1 {
		t.Errorf("toPx(-1, 96) = %d, want -1", got)
	}
	if got := toPx(-100, 96); got != -100 {
		t.Errorf("toPx(-100, 96) = %d, want -100", got)
	}
	if got := toPx(-10, 144); got != -15 {
		t.Errorf("toPx(-10, 144) = %d, want -15", got)
	}
	if got := toDIP(-100, 96); got != -100 {
		t.Errorf("toDIP(-100, 96) = %d, want -100", got)
	}
	if got := toDIP(-15, 144); got != -10 {
		t.Errorf("toDIP(-15, 144) = %d, want -10", got)
	}
	if got := toDIP(-10, 0); got != -10 {
		t.Errorf("toDIP(-10, 0) = %d, want -10", got)
	}
}

func TestWIN14PreferredUILanguagesArgs(t *testing.T) {
	// Empty / nil / all-empty slices MUST return flags=0, buf=nil
	// (passing MUI_LANGUAGE_NAME with NULL fails with ERROR_INVALID_PARAMETER).
	for _, tags := range [][]string{nil, {}, {""}, {"", ""}} {
		flags, buf := preferredUILanguagesArgs(tags)
		if flags != 0 || buf != nil {
			t.Errorf("preferredUILanguagesArgs(%q) = (%#x, %v), want (0, nil)", tags, flags, buf)
		}
	}

	// Non-empty tags filter out "" and double-NUL terminate with muiLanguageName.
	flags, buf := preferredUILanguagesArgs([]string{"", "en-US", "", "ja-JP"})
	if flags != muiLanguageName {
		t.Fatalf("flags = %#x, want %#x", flags, muiLanguageName)
	}
	want := append(append(utf16z("en-US"), utf16z("ja-JP")...), 0)
	if !slices.Equal(buf, want) {
		t.Fatalf("buf = %v, want %v", buf, want)
	}
}

func TestWIN19CursorOwnedBySurface(t *testing.T) {
	const (
		surfHwnd    = uintptr(0x1001)
		overlayHwnd = uintptr(0x2002)
		otherHwnd   = uintptr(0x3003)
	)
	// Covered by another window (not captured) -> must NOT overwrite cursor.
	if cursorOwnedBySurface(surfHwnd, 0, overlayHwnd, otherHwnd, true) {
		t.Fatal("covered surface must not own cursor")
	}
	// Over our own surface inside client rect -> allowed.
	if !cursorOwnedBySurface(surfHwnd, 0, overlayHwnd, surfHwnd, true) {
		t.Fatal("uncovered surface inside client rect must own cursor")
	}
	// Over DComp overlay child HWND inside client rect -> allowed.
	if !cursorOwnedBySurface(surfHwnd, 0, overlayHwnd, overlayHwnd, true) {
		t.Fatal("surface with DComp overlay child must own cursor")
	}
	// Outside client rect without capture -> must NOT overwrite cursor.
	if cursorOwnedBySurface(surfHwnd, 0, overlayHwnd, surfHwnd, false) {
		t.Fatal("outside client rect without capture must not own cursor")
	}
	// Holding mouse capture -> allowed even outside client rect or over another window.
	if !cursorOwnedBySurface(surfHwnd, surfHwnd, overlayHwnd, otherHwnd, false) {
		t.Fatal("captured surface must own cursor during drag")
	}
}

func TestWIN09DestroyedTrayNeverResurrectsAndPersistentNotificationReclaims(t *testing.T) {
	orig := shellNotifyIcon
	defer func() { shellNotifyIcon = orig }()

	var calls []uintptr
	shellNotifyIcon = func(msg uintptr, d *notifyIconData) (uintptr, error) {
		calls = append(calls, msg)
		return 1, nil
	}

	b := &Backend{
		trays:         map[uint32]*tray{},
		notifications: map[string]*notification{},
	}
	tr := &tray{b: b, id: 1, menu: &driver.Menu{}}
	b.trays[1] = tr
	tr.Destroy()

	// Post-Destroy operations must never re-add or re-register the tray.
	tr.add()
	tr.SetID("resurrected")
	tr.SetToolTip("ghost")
	tr.SetMenu(&driver.Menu{})
	if _, ok := tr.rect(); ok {
		t.Fatal("destroyed tray rect() returned ok=true")
	}
	if tr.added || len(calls) != 0 || len(b.trays) != 0 {
		t.Fatalf("destroyed tray resurrected: added=%v calls=%v trays=%d", tr.added, calls, len(b.trays))
	}

	// Persistent tray notification slot reclaims after notificationLinger and clears shownAt.
	pTray := &tray{
		b:            b,
		id:           2,
		added:        true,
		temporary:    false,
		notification: "n1",
		shownAt:      time.Now().Add(-notificationLinger - time.Second),
	}
	b.trays[2] = pTray
	b.notifications["n1"] = &notification{tray: pTray}
	b.reclaimNotifications()
	if pTray.notification != "" || !pTray.shownAt.IsZero() || b.notifications["n1"] != nil {
		t.Fatalf("persistent tray notification not reclaimed: id=%q shownAt=%v map=%v", pTray.notification, pTray.shownAt, b.notifications)
	}
	if pTray.destroyed {
		t.Fatal("persistent tray must not be destroyed on notification reclaim")
	}
}

func TestWIN10MenuLoopDefersInstallAndCleanupBalancesHook(t *testing.T) {
	b := &Backend{
		menus:   newMenuTable(),
		windows: map[uintptr]*window{},
	}
	w := &window{
		b:             b,
		opts:          &driver.WindowOptions{},
		menuLoopDepth: 1,
	}
	nextMenu := &driver.Menu{Items: []*driver.MenuItem{{ID: 1, Label: "File", Visible: true, Enabled: true}}}
	w.installMenu(nextMenu)
	if !w.hasPendingMenu || w.pendingMenu != nextMenu {
		t.Fatal("installMenu did not defer while menuLoopDepth > 0")
	}
	if w.menu != nil {
		t.Fatal("installMenu replaced live w.menu while menuLoopDepth > 0")
	}

	// Simulate window cleanup while still in a menu loop: must balance hook depth.
	b.menuHookDepth = 2
	w.menuLoopDepth = 2
	w.cleanup()
	if w.menuLoopDepth != 0 {
		t.Fatalf("w.menuLoopDepth = %d after cleanup, want 0", w.menuLoopDepth)
	}
	if w.hasPendingMenu || w.pendingMenu != nil {
		t.Fatal("cleanup left pendingMenu set")
	}
}
