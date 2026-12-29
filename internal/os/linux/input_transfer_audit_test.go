//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	wldata "ekesti.dev/wlx/data"
	wlime "ekesti.dev/wlx/ime"
	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/zwp"
	wlxkb "ekesti.dev/wlx/xkb"
	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/linux/xdg"
	"ekesti.dev/etch/sys/transfer"
)

func registryIDFromReqs(t *testing.T, fc *fakeCompositor) uint32 {
	t.Helper()
	fc.mu.Lock()
	defer fc.mu.Unlock()
	for _, r := range fc.reqs {
		if r.Iface == core.DisplayInterface.Name && r.Name == "get_registry" && len(r.Args) > 0 {
			if id, ok := r.Args[0].(uint32); ok {
				return id
			}
		}
	}
	t.Fatal("fakeCompositor did not record wl_display.get_registry")
	return 0
}

type themeSpyAppHandler struct {
	noopAppHandler
	themeChanges atomic.Int32
}

func (h *themeSpyAppHandler) ThemeChanged() { h.themeChanges.Add(1) }

// TestInputTransferAuditCleanupOrderAndPortalGuard verifies Finding #1:
// Backend.cleanup sets quitting and joins xdgInitWG before closing windows,
// closes nested popups deepest-first, and suppresses onPortalSettingChanged
// once shutdown begins.
func TestInputTransferAuditCleanupOrderAndPortalGuard(t *testing.T) {
	fc := startFakeCompositor(t)
	ah := &themeSpyAppHandler{}
	b := New().(*Backend)
	if err := b.Init(ah, driver.AppOptions{Name: "CleanupOrder"}); err != nil {
		t.Fatalf("Init: %v", err)
	}

	var orderMu sync.Mutex
	var order []string
	record := func(ev string) {
		orderMu.Lock()
		order = append(order, ev)
		orderMu.Unlock()
	}

	parentH := &closeOrderWindowHandler{onClosed: func() { record("parent-closed") }}
	parentIface, err := b.NewWindow(&driver.WindowOptions{Title: "Parent", Width: 400, Height: 300, Surface: true}, parentH)
	if err != nil {
		t.Fatalf("NewWindow parent: %v", err)
	}
	pop1H := &closeOrderWindowHandler{onClosed: func() { record("pop1-closed") }}
	pop1Iface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  parentIface,
		Width:   180,
		Height:  120,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 10, Y: 10, Width: 20, Height: 20}},
		Surface: true,
	}, pop1H)
	if err != nil {
		t.Fatalf("NewWindow pop1: %v", err)
	}
	pop2H := &closeOrderWindowHandler{onClosed: func() { record("pop2-closed") }}
	_, err = b.NewWindow(&driver.WindowOptions{
		Parent:  pop1Iface,
		Width:   120,
		Height:  80,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 10, Y: 10, Width: 20, Height: 20}},
		Surface: true,
	}, pop2H)
	if err != nil {
		t.Fatalf("NewWindow pop2: %v", err)
	}
	roundtripOrFail(t, b)

	// Simulate an in-flight XDG startup goroutine still running when cleanup starts.
	b.xdgInitWG.Add(1)
	go func() {
		time.Sleep(25 * time.Millisecond)
		record("xdg-warmup-done")
		b.xdgInitWG.Done()
	}()

	// Mark stopping and verify onPortalSettingChanged is suppressed.
	b.quitting.Store(true)
	b.onPortalSettingChanged(xdg.AppearanceSettingsNS, "color-scheme", dbus.Variant{})
	if ah.themeChanges.Load() != 0 {
		t.Fatal("onPortalSettingChanged ran while Stopping()")
	}
	b.quitting.Store(false)

	b.cleanup()
	fc.assertNoViolations(t)

	orderMu.Lock()
	got := append([]string(nil), order...)
	orderMu.Unlock()
	if len(got) < 4 || got[0] != "xdg-warmup-done" {
		t.Fatalf("cleanup order = %v, want xdg-warmup-done before any window close", got)
	}
	pop2Idx := slices.Index(got, "pop2-closed")
	pop1Idx := slices.Index(got, "pop1-closed")
	parentIdx := slices.Index(got, "parent-closed")
	if pop2Idx < 0 || pop1Idx < 0 || parentIdx < 0 || !(pop2Idx < pop1Idx && pop1Idx < parentIdx) {
		t.Fatalf("popup teardown order = %v, want pop2 < pop1 < parent", got)
	}
}

// TestInputTransferAuditDnDActionNegotiationAndMismatchRejection verifies Finding #5:
// Copy-only targets never advertise Move, compositor selecting Move on a Copy-only
// target is rejected without delivering DataDrop or calling Finish, and valid Copy
// or Move drops deliver the exact negotiated action and call Finish.
func TestInputTransferAuditDnDActionNegotiationAndMismatchRejection(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	var acceptOps transfer.Operation
	var droppedOps []transfer.Operation
	wh := &stateWindowHandler{shouldClose: true}
	wh.onEvent = func(ev driver.SurfaceEvent) driver.EventOutcome {
		switch ev.Kind {
		case driver.DataDragOver:
			if ev.Drag != nil {
				ev.Drag.Operation = acceptOps
			}
			return driver.OutcomeHandled
		case driver.DataDrop:
			if ev.Drag != nil {
				droppedOps = append(droppedOps, ev.Drag.Operation)
			}
			return driver.OutcomeHandled
		}
		return driver.OutcomeIgnored
	}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "DnDActions", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	// 1. Copy-only consumer over Copy|Move source must advertise ONLY Copy (never Move).
	acceptOps = transfer.Copy
	offer1, _ := fc.startServerDnDOffer(
		map[string][]byte{"text/plain": []byte("important-file")},
		w.surface.ID(), 50, 50,
		core.DataDeviceManagerDndActionCopy|core.DataDeviceManagerDndActionMove,
	)
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	var sawSetActions bool
	fc.mu.Lock()
	for _, r := range fc.reqs {
		if r.ObjID == offer1 && r.Name == "set_actions" {
			sawSetActions = true
			dndActions := r.Args[0].(uint32)
			pref := r.Args[1].(uint32)
			if dndActions != core.DataDeviceManagerDndActionCopy || pref != core.DataDeviceManagerDndActionCopy {
				fc.mu.Unlock()
				t.Fatalf("Copy-only consumer sent set_actions(%#x, %#x), want (Copy, Copy)", dndActions, pref)
			}
		}
	}
	fc.mu.Unlock()
	if !sawSetActions {
		t.Fatal("expected wl_data_offer.set_actions for offer1")
	}

	// Compositor sends mismatched action=Move right before drop -> must REJECT without delivery or finish!
	_ = fc.sendEvent(offer1, &core.DataOfferInterface, "action", uint32(core.DataDeviceManagerDndActionMove))
	_ = fc.sendEvent(fc.dataDevID, &core.DataDeviceInterface, "drop")
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	if len(droppedOps) != 0 {
		t.Fatalf("mismatched Move drop was delivered as %v, want rejected", droppedOps)
	}
	fc.mu.Lock()
	fin1 := fc.offerFinished[offer1]
	dest1 := fc.offerDestroyed[offer1]
	fc.mu.Unlock()
	if fin1 {
		t.Fatal("mismatched Move drop called wl_data_offer.finish")
	}
	if !dest1 {
		t.Fatal("mismatched Move drop leaked wl_data_offer (not destroyed)")
	}

	// 2. Source Move-only + consumer Copy-only -> intersection is 0 -> must reject with Accept("") + SetActions(0, 0).
	acceptOps = transfer.Copy
	offer2, _ := fc.startServerDnDOffer(
		map[string][]byte{"text/plain": []byte("move-only")},
		w.surface.ID(), 50, 50,
		core.DataDeviceManagerDndActionMove,
	)
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)
	fc.mu.Lock()
	acc2 := fc.offerAccepted[offer2]
	fc.mu.Unlock()
	if acc2 != "" {
		t.Fatalf("Move-only source accepted by Copy-only target: mime=%q, want empty", acc2)
	}
	_ = fc.sendEvent(fc.dataDevID, &core.DataDeviceInterface, "leave")
	roundtripOrFail(t, b)

	// 3. Consumer accepts Copy|Move; compositor chooses Move -> delivers Move and calls Finish!
	acceptOps = transfer.Copy | transfer.Move
	offer3, _ := fc.startServerDnDOffer(
		map[string][]byte{"text/plain": []byte("moved-data")},
		w.surface.ID(), 60, 60,
		core.DataDeviceManagerDndActionCopy|core.DataDeviceManagerDndActionMove,
	)
	roundtripOrFail(t, b)
	_ = fc.sendEvent(offer3, &core.DataOfferInterface, "action", uint32(core.DataDeviceManagerDndActionMove))
	_ = fc.sendEvent(fc.dataDevID, &core.DataDeviceInterface, "drop")
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	if len(droppedOps) != 1 || droppedOps[0] != transfer.Move {
		t.Fatalf("negotiated Move drop delivered ops=%v, want [Move]", droppedOps)
	}
	fc.mu.Lock()
	fin3 := fc.offerFinished[offer3]
	fc.mu.Unlock()
	if !fin3 {
		t.Fatal("accepted Move drop did not call wl_data_offer.finish")
	}
	fc.assertNoViolations(t)
}

// TestInputTransferAuditDropFormatsBoundsAndAsyncDelivery verifies Finding #7:
// - w.dropFormats restricts which MIMEs are fetched (ignoring arbitrary custom MIMEs)
// - empty w.dropFormats only fetches standard formats (never arbitrary custom MIMEs)
// - async drop completes off the event loop and delivers via loop.Post without blocking
// - readDropPipes / readDataBudget enforce byte limit and single aggregate deadline.
func TestInputTransferAuditDropFormatsBoundsAndAsyncDelivery(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	var droppedText string
	var droppedCount atomic.Int32
	wh := &stateWindowHandler{shouldClose: true}
	wh.onEvent = func(ev driver.SurfaceEvent) driver.EventOutcome {
		switch ev.Kind {
		case driver.DataDragOver:
			if ev.Drag != nil {
				ev.Drag.Operation = transfer.Copy
			}
			return driver.OutcomeHandled
		case driver.DataDrop:
			if ev.Drag != nil {
				if raw, err := ev.Drag.Data.Read(transfer.Text); err == nil {
					droppedText = string(raw)
				}
			}
			droppedCount.Add(1)
			return driver.OutcomeHandled
		}
		return driver.OutcomeIgnored
	}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "DropBounds", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	// 1. Honor w.dropFormats: only text/plain should receive wl_data_offer.receive,
	// never text/html or application/x-untrusted-blob.
	w.dropFormats = []transfer.Format{transfer.Text}
	offer1, _ := fc.startServerDnDOffer(
		map[string][]byte{
			"text/plain":                 []byte("wanted-text"),
			"text/html":                  []byte("<b>ignored-html</b>"),
			"application/x-untrusted-bg": []byte("evil-custom"),
		},
		w.surface.ID(), 40, 40,
		core.DataDeviceManagerDndActionCopy,
	)
	roundtripOrFail(t, b)
	_ = fc.sendEvent(fc.dataDevID, &core.DataDeviceInterface, "drop")
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	if droppedText != "wanted-text" {
		t.Fatalf("droppedText = %q, want wanted-text", droppedText)
	}
	fc.mu.Lock()
	var recv1 []string
	for _, r := range fc.reqs {
		if r.ObjID == offer1 && r.Name == "receive" {
			recv1 = append(recv1, r.Args[0].(string))
		}
	}
	fc.mu.Unlock()
	if !slices.Equal(recv1, []string{"text/plain"}) {
		t.Fatalf("offer1 receive MIMEs = %v, want [text/plain]", recv1)
	}

	// 2. Empty w.dropFormats must still never read arbitrary custom MIMEs.
	w.dropFormats = nil
	droppedText = ""
	offer2, _ := fc.startServerDnDOffer(
		map[string][]byte{
			"text/plain":                []byte("std-text"),
			"application/x-evil-blob-1": []byte("huge"),
			"application/x-evil-blob-2": []byte("huge"),
		},
		w.surface.ID(), 40, 40,
		core.DataDeviceManagerDndActionCopy,
	)
	roundtripOrFail(t, b)
	_ = fc.sendEvent(fc.dataDevID, &core.DataDeviceInterface, "drop")
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	var recv2 []string
	for _, r := range fc.reqs {
		if r.ObjID == offer2 && r.Name == "receive" {
			recv2 = append(recv2, r.Args[0].(string))
		}
	}
	fc.mu.Unlock()
	if !slices.Equal(recv2, []string{"text/plain"}) {
		t.Fatalf("offer2 receive MIMEs = %v, want [text/plain] only", recv2)
	}

	// 3. Pure async drop delivery via b.loop.Post (dropInlineWait < 0).
	b.clip.dropInlineWait = -1
	droppedText = ""
	beforeCount := droppedCount.Load()
	offer3, _ := fc.startServerDnDOffer(
		map[string][]byte{"text/plain": []byte("async-payload")},
		w.surface.ID(), 40, 40,
		core.DataDeviceManagerDndActionCopy,
	)
	roundtripOrFail(t, b)
	_ = fc.sendEvent(fc.dataDevID, &core.DataDeviceInterface, "drop")
	roundtripOrFail(t, b)

	// Step the loop until async drop completion posts and delivers on the main thread.
	deadline := time.Now().Add(2 * time.Second)
	for droppedCount.Load() == beforeCount && time.Now().Before(deadline) {
		if err := b.stepLoop(); err != nil {
			t.Fatalf("stepLoop: %v", err)
		}
	}
	roundtripOrFail(t, b)
	if droppedText != "async-payload" {
		t.Fatalf("async droppedText = %q, want async-payload", droppedText)
	}
	fc.mu.Lock()
	fin3 := fc.offerFinished[offer3]
	dest3 := fc.offerDestroyed[offer3]
	fc.mu.Unlock()
	if !fin3 || !dest3 {
		t.Fatalf("async offer3 finished=%v destroyed=%v, want true/true", fin3, dest3)
	}

	// 4. Bounded readDropPipes: oversized payload rejected & aggregate deadline respected.
	r1, w1, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = w1.Write(bytes.Repeat([]byte("A"), 2048))
		_ = w1.Close()
	}()
	oversizedRes := readDropPipes(
		[]dropPipe{{target: dropMIMETarget{mime: "text/plain", formats: []transfer.Format{transfer.Text}}, file: r1}},
		false, time.Now().Add(time.Second), 512, nil,
	)
	if oversizedRes.ok {
		t.Fatal("readDropPipes accepted payload exceeding byte budget")
	}

	// 3 stalling pipes must share one 80ms aggregate deadline, not 3x80ms.
	var stallPipes []dropPipe
	var stallWriters []*os.File
	for range 3 {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stallPipes = append(stallPipes, dropPipe{target: dropMIMETarget{mime: "text/plain", formats: []transfer.Format{transfer.Text}}, file: pr})
		stallWriters = append(stallWriters, pw)
	}
	defer func() {
		for _, pw := range stallWriters {
			_ = pw.Close()
		}
	}()
	start := time.Now()
	stallRes := readDropPipes(stallPipes, false, start.Add(80*time.Millisecond), 1024, nil)
	elapsed := time.Since(start)
	if stallRes.ok {
		t.Fatal("stalled drop unexpectedly succeeded")
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("3 stalled pipes waited %v, expected single ~80ms aggregate deadline", elapsed)
	}

	// 5. Bounded clipboard readDataBudget: oversized peer payload returns wldata.ErrOfferTooLarge.
	fc.sendSelectionOffer(map[string][]byte{"text/plain;charset=utf-8": bytes.Repeat([]byte("X"), 4096)})
	roundtripOrFail(t, b)
	if _, err := b.clip.readDataBudget([]transfer.Format{transfer.Text}, time.Second, 512); !errors.Is(err, wldata.ErrOfferTooLarge) {
		t.Fatalf("oversized clipboard readDataBudget err = %v, want wldata.ErrOfferTooLarge", err)
	}
	fc.assertNoViolations(t)
}

// TestInputTransferAuditSeatHotplugAndCapabilityReset verifies Findings #12 & #20:
// - Capability loss releases held keys/mods/pointer buttons and cancels active touches so reused slots succeed.
// - Seat global_remove resets all input/IME/data state and rebinds cleanly to a replacement seat.
func TestInputTransferAuditSeatHotplugAndCapabilityReset(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "SeatReset", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	seatID := fc.seatID
	ptrID := fc.pointerID
	kbdID := fc.keyboardID
	touchID := fc.touchID
	fc.mu.Unlock()

	// Populate active pointer button, keyboard key + Shift mod, and 2 active touch slots.
	_ = fc.sendEvent(ptrID, &core.PointerInterface, "enter", fc.nextSerial(), w.surface.ID(), 20.0, 20.0)
	_ = fc.sendEvent(ptrID, &core.PointerInterface, "button", fc.nextSerial(), uint32(1), uint32(btnLeft), uint32(core.PointerButtonStatePressed))
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "enter", fc.nextSerial(), w.surface.ID(), []uint32{42})
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "modifiers", fc.nextSerial(), uint32(1), uint32(0), uint32(0), uint32(0))
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "key", fc.nextSerial(), uint32(2), uint32(30), uint32(core.KeyboardKeyStatePressed))
	_ = fc.sendEvent(touchID, &core.TouchInterface, "down", fc.nextSerial(), uint32(3), w.surface.ID(), int32(0), 10.0, 10.0)
	_ = fc.sendEvent(touchID, &core.TouchInterface, "down", fc.nextSerial(), uint32(4), w.surface.ID(), int32(1), 30.0, 30.0)
	roundtripOrFail(t, b)

	if b.pointerButtons == 0 || b.mods == 0 || len(b.touchPts.down) != 2 {
		t.Fatalf("pre-loss state: buttons=%#x mods=%v touches=%d", b.pointerButtons, b.mods, len(b.touchPts.down))
	}

	// Drop all seat capabilities -> must release buttons, keys, mods, and cancel touches.
	wh.mu.Lock()
	wh.events = nil
	wh.mu.Unlock()
	_ = fc.sendEvent(seatID, &core.SeatInterface, "capabilities", uint32(0))
	roundtripOrFail(t, b)

	if b.pointerButtons != 0 || b.mods != 0 || b.heldModSides != 0 || len(b.touchPts.down) != 0 || b.repeatActive {
		t.Fatalf("post-loss stale state: buttons=%#x mods=%v sides=%#x touches=%d repeat=%v",
			b.pointerButtons, b.mods, b.heldModSides, len(b.touchPts.down), b.repeatActive)
	}
	var sawPtrUp, sawPtrLeave, sawKeyUp, sawModClear bool
	var touchCancels int
	for _, ev := range wh.snapshot() {
		switch ev.Kind {
		case driver.PointerUp:
			sawPtrUp = true
		case driver.PointerLeave:
			sawPtrLeave = true
		case driver.KeyReleased:
			if ev.Key == driver.KeyA {
				sawKeyUp = true
			}
		case driver.ModifiersChanged:
			if ev.Mods == 0 {
				sawModClear = true
			}
		case driver.TouchCancel:
			touchCancels++
		}
	}
	if !sawPtrUp || !sawPtrLeave || !sawKeyUp || !sawModClear || touchCancels != 2 {
		t.Fatalf("capability loss events: ptrUp=%v ptrLeave=%v keyUp=%v modClear=%v touchCancels=%d",
			sawPtrUp, sawPtrLeave, sawKeyUp, sawModClear, touchCancels)
	}

	// Restore capabilities and verify slot 0 touch down succeeds (not rejected as duplicate).
	_ = fc.sendEvent(seatID, &core.SeatInterface, "capabilities",
		uint32(core.SeatCapabilityPointer|core.SeatCapabilityKeyboard|core.SeatCapabilityTouch))
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)
	fc.mu.Lock()
	newTouchID := fc.touchID
	fc.mu.Unlock()
	wh.mu.Lock()
	wh.events = nil
	wh.mu.Unlock()
	_ = fc.sendEvent(newTouchID, &core.TouchInterface, "down", fc.nextSerial(), uint32(5), w.surface.ID(), int32(0), 15.0, 15.0)
	roundtripOrFail(t, b)
	var sawTouchDown bool
	for _, ev := range wh.snapshot() {
		if ev.Kind == driver.TouchDown {
			sawTouchDown = true
		}
	}
	if !sawTouchDown {
		t.Fatal("slot 0 TouchDown was rejected after touch capability restore")
	}

	// Now remove seat global 5 and advertise replacement seat global 50.
	regID := registryIDFromReqs(t, fc)
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global_remove", uint32(5))
	roundtripOrFail(t, b)
	if !b.seat().IsZero() || b.dataDev.HasDataDevice() || len(b.touchPts.down) != 0 {
		t.Fatalf("after seat remove: seatZero=%v hasDataDev=%v touches=%d", b.seat().IsZero(), b.dataDev.HasDataDevice(), len(b.touchPts.down))
	}

	fc.mu.Lock()
	reqBeforeRepl := len(fc.reqs)
	fc.mu.Unlock()
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global", uint32(50), core.SeatInterface.Name, uint32(8))
	roundtripOrFail(t, b) // client receives global -> sends wl_registry.bind
	roundtripOrFail(t, b) // client receives capabilities -> sends wl_seat.get_keyboard
	roundtripOrFail(t, b) // server processes get_keyboard -> sends keymap to client
	if b.seat().IsZero() || !b.dataDev.HasDataDevice() || !b.seatMgr.HasKeyboard() {
		t.Fatalf("after replacement seat: seatZero=%v hasDataDev=%v hasKbd=%v", b.seat().IsZero(), b.dataDev.HasDataDevice(), b.seatMgr.HasKeyboard())
	}

	// Verify keyboard was bound on the replacement seat (libwayland may recycle object IDs after delete_id).
	fc.mu.Lock()
	replKbdID := fc.keyboardID
	var sawReplGetKeyboard bool
	for _, r := range fc.reqs[reqBeforeRepl:] {
		if r.Iface == core.SeatInterface.Name && r.Name == "get_keyboard" {
			sawReplGetKeyboard = true
		}
	}
	fc.mu.Unlock()
	if replKbdID == 0 || !sawReplGetKeyboard {
		t.Fatalf("expected replacement seat get_keyboard (id=%d saw=%v)", replKbdID, sawReplGetKeyboard)
	}
	wh.mu.Lock()
	wh.events = nil
	wh.mu.Unlock()
	_ = fc.sendEvent(replKbdID, &core.KeyboardInterface, "enter", fc.nextSerial(), w.surface.ID(), []uint32(nil))
	_ = fc.sendEvent(replKbdID, &core.KeyboardInterface, "key", fc.nextSerial(), uint32(10), uint32(30), uint32(core.KeyboardKeyStatePressed))
	roundtripOrFail(t, b)
	var sawNewKey bool
	for _, ev := range wh.snapshot() {
		if ev.Kind == driver.KeyPressed && ev.Key == driver.KeyA {
			sawNewKey = true
		}
	}
	if !sawNewKey {
		t.Fatalf("replacement seat did not deliver KeyA: %+v", wh.snapshot())
	}
	fc.assertNoViolations(t)
}

// TestInputTransferAuditCoreClipboardFocusInvalidationAndStaleSerial verifies Findings #15 & #16:
// - Losing keyboard focus invalidates expired core wl_data_device selection offers.
// - Programmatic WriteText with stale serial after external clipboard change does not poison local reads.
// - Reentrant WriteData inside a released callback is not clobbered by the outer WriteData.
func TestInputTransferAuditCoreClipboardFocusInvalidationAndStaleSerial(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "CoreClip", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	kbdID := fc.keyboardID
	fc.mu.Unlock()

	// Focus window, receive user key press (serial 100), and receive external core selection.
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "enter", fc.nextSerial(), w.surface.ID(), []uint32(nil))
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "key", uint32(100), uint32(1), uint32(30), uint32(core.KeyboardKeyStatePressed))
	offer1 := fc.sendSelectionOffer(map[string][]byte{"text/plain;charset=utf-8": []byte("focused-clip")})
	roundtripOrFail(t, b)

	if got := b.Clipboard().ReadText(); got != "focused-clip" {
		t.Fatalf("focused ReadText = %q, want focused-clip", got)
	}

	// Finding #15: Lose keyboard focus -> core selection offer must be invalidated and destroyed!
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "leave", fc.nextSerial(), w.surface.ID())
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	if b.dataDev.Selection() != nil {
		t.Fatal("core selection offer survived wl_keyboard.leave")
	}
	if got := b.Clipboard().ReadText(); got != "" {
		t.Fatalf("unfocused core ReadText = %q, want empty", got)
	}
	fc.mu.Lock()
	dest1 := fc.offerDestroyed[offer1]
	fc.mu.Unlock()
	if !dest1 {
		t.Fatal("expired core selection offer was not destroyed on keyboard leave")
	}

	// Finding #16: Another app changed clipboard while unfocused; focus returns without new user input.
	// Programmatic WriteText uses stale serial 100; Mutter ignores it silently -> ReadText must still return peer value!
	fc.sendSelectionOffer(map[string][]byte{"text/plain;charset=utf-8": []byte("from-other-app")})
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "enter", fc.nextSerial(), w.surface.ID(), []uint32(nil))
	roundtripOrFail(t, b)

	b.Clipboard().WriteText("ungranted-programmatic")
	roundtripOrFail(t, b)
	if got := b.Clipboard().ReadText(); got != "from-other-app" {
		t.Fatalf("stale-serial ReadText = %q, want from-other-app (must not poison local reads)", got)
	}

	// Fresh user input serial inside current focus session makes WriteText eligible -> ReadText returns written value!
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "key", uint32(200), uint32(2), uint32(30), uint32(core.KeyboardKeyStatePressed))
	roundtripOrFail(t, b)

	var reentrantRan bool
	if err := b.Clipboard().WriteData(transfer.TextData("first-valid"), false, func() {
		reentrantRan = true
		_ = b.Clipboard().WriteData(transfer.TextData("reentrant-winner"), false, nil)
	}); err != nil {
		t.Fatalf("WriteData first-valid: %v", err)
	}
	if got := b.Clipboard().ReadText(); got != "first-valid" {
		t.Fatalf("eligible ReadText = %q, want first-valid", got)
	}

	// Replacing ownership triggers first-valid's released callback which reentrantly writes "reentrant-winner";
	// the outer WriteData("second-overridden") must NOT clobber "reentrant-winner"!
	if err := b.Clipboard().WriteData(transfer.TextData("second-overridden"), false, nil); err != nil {
		t.Fatalf("WriteData second-overridden: %v", err)
	}
	if !reentrantRan {
		t.Fatal("expected first-valid released callback to run")
	}
	if got := b.Clipboard().ReadText(); got != "reentrant-winner" {
		t.Fatalf("after reentrant WriteData, ReadText = %q, want reentrant-winner", got)
	}
	fc.assertNoViolations(t)
}

// TestInputTransferAuditLegacyPreV3DragSourceRejectedCleanly verifies Finding #17:
// On wl_data_device_manager v1-2 (where dnd_finished does not exist), StartDataDrag
// finishes immediately with ErrUnsupported instead of leaking c.drag and icon SHM.
func TestInputTransferAuditLegacyPreV3DragSourceRejectedCleanly(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "LegacyDrag", Width: 300, Height: 200, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	// Replace wl_data_device_manager (name 9) with a v2 manager and rebind seat.
	regID := registryIDFromReqs(t, fc)
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global_remove", uint32(9))
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global_remove", uint32(5))
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global", uint32(90), core.DataDeviceManagerInterface.Name, uint32(2))
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global", uint32(50), core.SeatInterface.Name, uint32(8))
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	var gotRes transfer.Result
	var gotDone bool
	w.StartDataDrag(driver.DragRequest{
		Data:       transfer.TextData("drag-me"),
		Operations: transfer.Copy,
		Preview:    make([]byte, 16*16*4),
		Width:      16,
		Height:     16,
		Done: func(res transfer.Result) {
			gotRes = res
			gotDone = true
		},
	})
	if !gotDone || !gotRes.Canceled || !errors.Is(gotRes.Err, driver.ErrUnsupported) {
		t.Fatalf("v2 StartDataDrag result = (done=%v res=%+v), want Canceled+ErrUnsupported", gotDone, gotRes)
	}
	if b.clip.drag != nil {
		t.Fatal("v2 StartDataDrag left active c.drag hanging")
	}
	fc.assertNoViolations(t)
}

// TestInputTransferAuditGrabSerialAndCursorFallback verifies Findings #23 & #24:
// - grabSerial prefers a newer keyboard press serial over an older mouse press serial.
// - Without wp_cursor_shape_manager_v1, CursorNone -> CursorDefault attaches a non-null SHM cursor surface.
func TestInputTransferAuditGrabSerialAndCursorFallback(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "SerialCursor", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	// Finding #23: mouse press (100), mouse release (101), then keyboard press (200).
	b.onPointerButton(100, 1, btnLeft, true)
	b.onPointerButton(101, 2, btnLeft, false)
	if got := b.grabSerial(); got != 100 {
		t.Fatalf("grabSerial after click = %d, want 100", got)
	}
	b.onKeyboardKey(200, 3, 28, true)
	if got := b.grabSerial(); got != 200 {
		t.Fatalf("grabSerial after newer keyboard press = %d, want 200 (not stale mouse serial 100)", got)
	}
	b.onTouchDown(300, 4, w.surface, 0, 10, 10)
	if got := b.grabSerial(); got != 300 {
		t.Fatalf("grabSerial after newer touch down = %d, want 300", got)
	}
	b.onTouchCancel()

	// Finding #24: Remove wp_cursor_shape_manager_v1 (global 15) so HasCursorShape() == false.
	regID := registryIDFromReqs(t, fc)
	_ = fc.sendEvent(regID, &core.RegistryInterface, "global_remove", uint32(15))
	roundtripOrFail(t, b)
	if b.seatMgr.HasCursorShape() {
		t.Fatal("expected HasCursorShape()=false after removing cursor_shape_manager global")
	}

	fc.mu.Lock()
	ptrID := fc.pointerID
	fc.mu.Unlock()
	_ = fc.sendEvent(ptrID, &core.PointerInterface, "enter", uint32(400), w.surface.ID(), 50.0, 50.0)
	roundtripOrFail(t, b) // client handles enter and sends initial fallback set_cursor
	roundtripOrFail(t, b) // server records enter's set_cursor before snapshot

	// Clear reqs snapshot, then hide cursor and restore visible cursor.
	fc.mu.Lock()
	reqStart := len(fc.reqs)
	fc.mu.Unlock()

	w.SetCursor(driver.CursorNone)
	w.SetCursor(driver.CursorDefault)
	roundtripOrFail(t, b)

	var setCursorSurfs []uint32
	fc.mu.Lock()
	for _, r := range fc.reqs[reqStart:] {
		if r.Iface == core.PointerInterface.Name && r.Name == "set_cursor" {
			setCursorSurfs = append(setCursorSurfs, r.Args[1].(uint32))
		}
	}
	fc.mu.Unlock()

	if len(setCursorSurfs) < 2 || setCursorSurfs[0] != 0 || setCursorSurfs[1] == 0 {
		t.Fatalf("set_cursor surfaces for None->Default = %v, want [0, non-zero fallback surface]", setCursorSurfs)
	}
	if b.cursorSurf.IsZero() || setCursorSurfs[1] != b.cursorSurf.ID() {
		t.Fatalf("restored cursor surface %d does not match cached fallback cursorSurf %d", setCursorSurfs[1], b.cursorSurf.ID())
	}
	fc.assertNoViolations(t)
}

// TestInputTransferAuditNestedLoopKeyRepeatGuard verifies Finding #25:
// When a nested event loop releases the key or changes focus during KeyPressed
// dispatch, onKeyboardKey must not arm key repeat after returning.
func TestInputTransferAuditNestedLoopKeyRepeatGuard(t *testing.T) {
	b, w, sink := newKeyTestFixture()
	w.surface = fakeSurface(0x4001)
	b.windows[w.surface.ID()] = w
	b.repeatRate = 25
	b.repeatDelay = 200 * time.Millisecond

	// Simulate a nested loop releasing key 30 synchronously inside KeyPressed handler.
	sink.taken = func(ev driver.SurfaceEvent) bool {
		if ev.Kind == driver.KeyPressed {
			b.onKeyboardKey(11, 2, 30, false)
		}
		return true
	}
	b.onKeyboardKey(10, 1, 30, true)
	if b.repeatActive {
		t.Fatal("startKeyRepeat armed for a key already released during nested dispatch")
	}

	// Also verify focus loss during KeyPressed prevents arming repeat.
	sink.taken = func(ev driver.SurfaceEvent) bool {
		if ev.Kind == driver.KeyPressed {
			b.onKeyboardLeave(13, w.surface)
		}
		return true
	}
	b.keyboardFocus = w
	b.onKeyboardKey(12, 3, 30, true)
	if b.repeatActive {
		t.Fatal("startKeyRepeat armed after keyboard focus left during nested dispatch")
	}
}

type auditMutatingTextClient struct {
	u16    []uint16
	sel    driver.TextSelection
	mark   driver.TextRange
	marked bool
}

func newAuditTextClient(s string) *auditMutatingTextClient {
	u := utf16.Encode([]rune(s))
	return &auditMutatingTextClient{u16: u, sel: driver.TextSelection{Range: driver.TextRange{Start: len(u), End: len(u)}}}
}

func (c *auditMutatingTextClient) text() string { return string(utf16.Decode(c.u16)) }

func (c *auditMutatingTextClient) TextForRange(r driver.TextRange) (string, driver.TextRange) {
	r = driver.NormalizeTextRange(r)
	r.Start, r.End = min(r.Start, len(c.u16)), min(r.End, len(c.u16))
	return string(utf16.Decode(c.u16[r.Start:r.End])), r
}

func (c *auditMutatingTextClient) Selection() driver.TextSelection       { return c.sel }
func (c *auditMutatingTextClient) MarkedRange() (driver.TextRange, bool) { return c.mark, c.marked }
func (c *auditMutatingTextClient) UnmarkText()                           { c.marked = false; c.mark = driver.TextRange{} }
func (c *auditMutatingTextClient) BoundsForRange(driver.TextRange) (geom.RectF, driver.TextRange, bool) {
	return geom.RectF{}, driver.TextRange{}, false
}
func (c *auditMutatingTextClient) IndexForPoint(float64, float64) (int, bool) { return 0, false }

func (c *auditMutatingTextClient) splice(r driver.TextRange, s string) int {
	r = driver.NormalizeTextRange(r)
	a, e := min(r.Start, len(c.u16)), min(r.End, len(c.u16))
	ins := utf16.Encode([]rune(s))
	next := make([]uint16, 0, a+len(ins)+(len(c.u16)-e))
	next = append(next, c.u16[:a]...)
	next = append(next, ins...)
	next = append(next, c.u16[e:]...)
	c.u16 = next
	return a + len(ins)
}

func (c *auditMutatingTextClient) ReplaceText(r *driver.TextRange, s string) {
	rep := c.sel.Range
	if r != nil {
		rep = *r
	} else if c.marked {
		rep = c.mark
	}
	caret := c.splice(rep, s)
	c.sel = driver.TextSelection{Range: driver.TextRange{Start: caret, End: caret}}
	c.marked = false
	c.mark = driver.TextRange{}
}

func (c *auditMutatingTextClient) SetMarkedText(r *driver.TextRange, s string, sel driver.TextRange) {
	rep := c.sel.Range
	if r != nil {
		rep = *r
	} else if c.marked {
		rep = c.mark
	}
	rep = driver.NormalizeTextRange(rep)
	a := min(rep.Start, len(c.u16))
	end := c.splice(rep, s)
	if end > a {
		c.marked = true
		c.mark = driver.TextRange{Start: a, End: end}
	} else {
		c.marked = false
		c.mark = driver.TextRange{}
	}
	c.sel = driver.TextSelection{Range: driver.TextRange{Start: a + sel.Start, End: a + sel.End}}
}

// TestInputTransferAuditIMEOrderStaleClientAndNULSync verifies Findings #26, #27, & #28:
// - #26: Preedit is physically removed before delete_surrounding_text, commit, and new preedit; empty commit removes preedit.
// - #27: Switching clients retires previous marked text; inactive/NoInputMethod ignores stale done events.
// - #28: Embedded NUL in surrounding text is omitted cleanly so compositor clears stale surrounding text; SyncErr failures never poison imeSync cache.
func TestInputTransferAuditIMEOrderStaleClientAndNULSync(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "IMEAudit", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	tiID := fc.textInputID
	fc.mu.Unlock()
	if tiID == 0 {
		t.Fatal("Backend did not bind zwp_text_input_v3")
	}

	// #26: Existing preedit + delete_surrounding_text + commit + new preedit.
	clientA := newAuditTextClient("hello")
	w.textInputState = driver.TextInputState{Active: true, Client: clientA}
	w.textInputGen = 1
	_ = fc.sendEvent(tiID, &zwp.TextInputV3Interface, "enter", w.surface.ID())
	roundtripOrFail(t, b)

	b.onTextInputDone(wlime.Event{HasPreedit: true, Preedit: "nihao", PreeditBeg: 0, PreeditEnd: 5})
	if clientA.text() != "hellonihao" || !clientA.marked {
		t.Fatalf("after preedit: text=%q marked=%v", clientA.text(), clientA.marked)
	}

	b.onTextInputDone(wlime.Event{
		HasDelete: true, DeleteBefore: 2,
		HasCommit: true, Commit: "你好",
		HasPreedit: true, Preedit: "ma", PreeditBeg: 0, PreeditEnd: 2,
	})
	if clientA.text() != "hel你好ma" || !clientA.marked || clientA.mark != (driver.TextRange{Start: 5, End: 7}) {
		t.Fatalf("after atomic delete+commit+preedit: text=%q marked=%v mark=%v, want hel你好ma [5,7)",
			clientA.text(), clientA.marked, clientA.mark)
	}

	// Empty commit with no new preedit must physically remove the old preedit "ma".
	b.onTextInputDone(wlime.Event{HasCommit: true, Commit: ""})
	if clientA.text() != "hel你好" || clientA.marked {
		t.Fatalf("after empty commit: text=%q marked=%v, want hel你好 / false", clientA.text(), clientA.marked)
	}

	// #27: Active preedit on clientA, then switch to clientB -> clientA's preedit must be removed!
	b.onTextInputDone(wlime.Event{HasPreedit: true, Preedit: "xyz", PreeditBeg: 0, PreeditEnd: 3})
	clientB := newAuditTextClient("fieldB")
	w.textInputState = driver.TextInputState{Active: true, Client: clientB}
	w.textInputGen = 2
	b.syncTextInput(w, true)
	if clientA.text() != "hel你好" || clientA.marked {
		t.Fatalf("switching client left stale preedit on clientA: text=%q marked=%v", clientA.text(), clientA.marked)
	}

	// NoInputMethod or Active=false must discard stale done events.
	w.textInputState = driver.TextInputState{Active: true, NoInputMethod: true, Client: clientB}
	w.textInputGen = 3
	b.onTextInputDone(wlime.Event{HasCommit: true, Commit: "SHOULD_NOT_INSERT"})
	if clientB.text() != "fieldB" {
		t.Fatalf("NoInputMethod client received stale commit: %q", clientB.text())
	}
	w.textInputState = driver.TextInputState{Active: false, Client: clientB}
	w.textInputGen = 4
	b.onTextInputDone(wlime.Event{HasCommit: true, Commit: "SHOULD_NOT_INSERT"})
	if clientB.text() != "fieldB" {
		t.Fatalf("inactive text client received stale commit: %q", clientB.text())
	}

	// #28: Embedded NUL in surrounding text must not fail marshalling or retain stale surrounding cache.
	w.textInputState = driver.TextInputState{Active: true, Text: "clean", Start: 5, End: 5}
	w.textInputGen = 5
	b.syncTextInput(w, true)
	roundtripOrFail(t, b)
	if !w.hasLastIMESurr || !b.imeSync.valid || !b.imeSync.state.HasSurrounding {
		t.Fatalf("clean surrounding sync failed: hasLast=%v valid=%v hasSurr=%v",
			w.hasLastIMESurr, b.imeSync.valid, b.imeSync.state.HasSurrounding)
	}

	fc.mu.Lock()
	reqIdx := len(fc.reqs)
	fc.mu.Unlock()
	w.textInputState = driver.TextInputState{Active: true, Text: "bad\x00nul", Start: 3, End: 3}
	b.syncTextInput(w, false)
	roundtripOrFail(t, b)
	if w.hasLastIMESurr || b.imeSync.state.HasSurrounding {
		t.Fatalf("embedded-NUL surrounding stayed cached: hasLast=%v hasSurr=%v",
			w.hasLastIMESurr, b.imeSync.state.HasSurrounding)
	}
	var sawEnableClear, sawBadSurr bool
	fc.mu.Lock()
	for _, r := range fc.reqs[reqIdx:] {
		if r.Iface == zwp.TextInputV3Interface.Name {
			if r.Name == "enable" {
				sawEnableClear = true
			}
			if r.Name == "set_surrounding_text" {
				sawBadSurr = true
			}
		}
	}
	fc.mu.Unlock()
	if !sawEnableClear || sawBadSurr {
		t.Fatalf("embedded-NUL sync wire requests: enable=%v set_surrounding=%v, want true/false", sawEnableClear, sawBadSurr)
	}

	// Deferred SyncErr inside Done (serial mismatch or deferred flush) must never poison imeSync cache.
	b.imeInDone = true
	w.textInputState = driver.TextInputState{Active: true, Text: "deferred-state", Start: 14, End: 14}
	b.syncTextInput(w, false)
	b.imeInDone = false
	if b.imeSync.valid {
		t.Fatalf("deferred sync inside Done poisoned imeSync cache: valid=%v", b.imeSync.valid)
	}
	// Because imeSync was not poisoned, calling syncTextInput after Done must still send the state.
	fc.mu.Lock()
	reqIdx = len(fc.reqs)
	fc.mu.Unlock()
	b.syncTextInput(w, false)
	roundtripOrFail(t, b)
	sawDeferredCommit := false
	fc.mu.Lock()
	for _, r := range fc.reqs[reqIdx:] {
		if r.Iface == zwp.TextInputV3Interface.Name && r.Name == "commit" {
			sawDeferredCommit = true
		}
	}
	fc.mu.Unlock()
	if !sawDeferredCommit || !b.imeSync.valid {
		t.Fatalf("post-Done sync after deferred sync did not commit/record: committed=%v valid=%v", sawDeferredCommit, b.imeSync.valid)
	}

	// Deferred sync error callback must invalidate imeSync and clear hasLastIMESurr.
	b.onTextInputSyncError(errors.New("deferred sync failed"))
	if b.imeSync.valid || w.hasLastIMESurr {
		t.Fatalf("onTextInputSyncError did not clear cache: valid=%v hasLast=%v", b.imeSync.valid, w.hasLastIMESurr)
	}

	// SyncErr failure (e.g. closed IME client) must invalidate imeSync and clear hasLastIMESurr.
	b.ime.Close()
	w.textInputState = driver.TextInputState{Active: true, Text: "after-close", Start: 5, End: 5}
	b.syncTextInput(w, false)
	if b.imeSync.valid || w.hasLastIMESurr {
		t.Fatalf("failed SyncErr poisoned cache: valid=%v hasLast=%v", b.imeSync.valid, w.hasLastIMESurr)
	}
	fc.assertNoViolations(t)
}

const deadAcuteTestKeymap = `xkb_keymap {
	xkb_keycodes "evdev" {
		minimum = 8;
		maximum = 255;
		<LCTL> = 37;
		<AC01> = 38;
		<AC11> = 48;
		<LFSH> = 50;
		<AB03> = 54;
	};
	xkb_types "minimal" {
		virtual_modifiers NumLock;
		type "ONE_LEVEL" {
			modifiers = none;
			level_name[Level1] = "Any";
		};
		type "TWO_LEVEL" {
			modifiers = Shift;
			map[Shift] = Level2;
			level_name[Level1] = "Base";
			level_name[Level2] = "Shift";
		};
	};
	xkb_compatibility "minimal" {
		interpret Any+AnyOf(all) { action = SetMods(modifiers=modMapMods); };
	};
	xkb_symbols "minimal" {
		key <LCTL> { [ Control_L ] };
		key <AC01> { [ a, A ] };
		key <AC11> { [ dead_acute, dead_diaeresis ] };
		key <LFSH> { [ Shift_L ] };
		key <AB03> { [ c, C ] };
		modifier_map Shift   { <LFSH> };
		modifier_map Control { <LCTL> };
	};
};
`

// TestInputTransferAuditKeymapFallbackAndCompose verifies Findings #29 & #30:
// - #29: NO_KEYMAP or invalid keymap clears the previous layout and falls back to raw evdev with no stale text.
// - #30: Dead-key / Compose sequences (dead_acute + a -> "á") work on the direct keyboard path and reset on focus/shortcut/keymap change.
func TestInputTransferAuditKeymapFallbackAndCompose(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "XKBCompose", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	kbdID := fc.keyboardID
	fc.mu.Unlock()

	if !b.xkb.Ready() {
		t.Fatal("expected initial XKB keymap from fakeCompositor to be ready")
	}

	// Finding #29: send WL_KEYBOARD_KEYMAP_FORMAT_NO_KEYMAP (0) -> must clear stale keymap and fall back to raw evdev!
	fd, err := unix.MemfdCreate("no-keymap", unix.MFD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "keymap", uint32(core.KeyboardKeymapFormatNoKeymap), fd, uint32(0))
	_ = unix.Close(fd)
	roundtripOrFail(t, b)

	if b.xkb.Ready() {
		t.Fatal("NO_KEYMAP preserved previous XKB keymap")
	}
	_, keyA, textA := translateXKBKey(b.xkb, 30)
	_, keyEnter, textEnter := translateXKBKey(b.xkb, 28)
	if keyA != driver.KeyA || textA != "" || keyEnter != driver.KeyEnter || textEnter != "" {
		t.Fatalf("raw evdev fallback = (A=%v/%q Enter=%v/%q), want (KeyA/'', KeyEnter/'')", keyA, textA, keyEnter, textEnter)
	}

	// Finding #30: Dead-key Compose (dead_acute [evdev 40] + a [evdev 30] -> "á").
	if b.xkb == nil {
		xkbState, err := wlxkb.New()
		if err != nil {
			t.Skipf("libxkbcommon unavailable: %v", err)
		}
		b.xkb = xkbState
	}
	if err := b.xkb.SetKeymapErr([]byte(deadAcuteTestKeymap)); err != nil {
		t.Fatalf("SetKeymapErr(deadAcuteTestKeymap): %v", err)
	}
	if !b.xkb.HasCompose() {
		t.Skip("system libxkbcommon has no Compose table available")
	}

	b.onKeyboardEnter(1, w.surface, nil)
	wh.mu.Lock()
	wh.events = nil
	wh.mu.Unlock()

	// Press dead_acute (evdev 40) -> composing, must emit NO TextInput.
	b.onKeyboardKey(2, 10, 40, true)
	b.onKeyboardKey(3, 11, 40, false)
	for _, ev := range wh.snapshot() {
		if ev.Kind == driver.TextInput {
			t.Fatalf("dead_acute prematurely emitted TextInput: %+v", ev)
		}
	}

	// Press 'a' (evdev 30) -> must compose and emit "á"!
	b.onKeyboardKey(4, 12, 30, true)
	b.onKeyboardKey(5, 13, 30, false)
	var composed []string
	for _, ev := range wh.snapshot() {
		if ev.Kind == driver.TextInput {
			composed = append(composed, ev.Text)
		}
	}
	if !slices.Equal(composed, []string{"á"}) {
		t.Fatalf("dead_acute + a committed %q, want [\"á\"]", composed)
	}

	// Focus leave/re-enter resets in-progress compose: dead_acute -> leave -> enter -> a produces "a", not "á".
	wh.mu.Lock()
	wh.events = nil
	wh.mu.Unlock()
	b.onKeyboardKey(6, 14, 40, true)
	b.onKeyboardLeave(7, w.surface)
	b.onKeyboardEnter(8, w.surface, nil)
	b.onKeyboardKey(9, 15, 30, true)
	composed = nil
	for _, ev := range wh.snapshot() {
		if ev.Kind == driver.TextInput {
			composed = append(composed, ev.Text)
		}
	}
	if !slices.Equal(composed, []string{"a"}) {
		t.Fatalf("after focus reset, dead_acute + leave + enter + a committed %q, want [\"a\"]", composed)
	}

	// Ctrl+C shortcut resets in-progress compose: dead_acute -> Ctrl+C -> a produces "a".
	wh.mu.Lock()
	wh.events = nil
	wh.mu.Unlock()
	b.onKeyboardKey(10, 16, 40, true)
	b.mods = driver.ModCtrl
	b.onKeyboardKey(11, 17, 46, true)
	b.mods = 0
	b.onKeyboardKey(12, 18, 30, true)
	composed = nil
	for _, ev := range wh.snapshot() {
		if ev.Kind == driver.TextInput {
			composed = append(composed, ev.Text)
		}
	}
	if !slices.Equal(composed, []string{"a"}) {
		t.Fatalf("after shortcut reset, dead_acute + Ctrl+C + a committed %q, want [\"a\"]", composed)
	}

	// Invalid keymap clears layout and compose state too.
	if err := b.xkb.SetKeymapErr([]byte("not a valid xkb keymap")); err == nil {
		t.Fatal("expected invalid keymap to fail")
	}
	if b.xkb.Ready() {
		t.Fatal("invalid keymap left Ready()==true")
	}
	fc.assertNoViolations(t)
}

type policySpacingTextClient struct {
	*auditMutatingTextClient
	unmarkCalls  int
	replaceCalls int
	blockReplace bool
}

func (c *policySpacingTextClient) UnmarkText() {
	c.unmarkCalls++
	// Simulate an editor policy (such as CJK-Latin auto-spacing) that rewrites
	// committed text when UnmarkText turns raw ASCII preedit into typed text,
	// shifting UTF-16 offsets if a caller relies on a cached MarkedRange.
	if c.marked && c.mark.Start > 0 && c.mark.Start < c.mark.End {
		c.splice(driver.TextRange{Start: c.mark.Start, End: c.mark.Start}, " ")
	}
	c.auditMutatingTextClient.UnmarkText()
}

func (c *policySpacingTextClient) ReplaceText(r *driver.TextRange, s string) {
	c.replaceCalls++
	if c.blockReplace {
		return
	}
	c.auditMutatingTextClient.ReplaceText(r, s)
}

// TestLinuxIMECommitReplacesActivePreeditAtomically verifies that zwp_text_input_v3
// commits over an active preedit replace the marked range in one ReplaceText call
// without calling UnmarkText() first (preventing auto-spacing/formatting policies
// from rewriting raw preedit and corrupting ranges or double-recording undo).
func TestLinuxIMECommitReplacesActivePreeditAtomically(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "IMEAtomic", Width: 400, Height: 300, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	tiID := fc.textInputID
	fc.mu.Unlock()
	if tiID == 0 {
		t.Fatal("Backend did not bind zwp_text_input_v3")
	}

	client := &policySpacingTextClient{auditMutatingTextClient: newAuditTextClient("字")}
	w.textInputState = driver.TextInputState{Active: true, Client: client}
	w.textInputGen = 1
	_ = fc.sendEvent(tiID, &zwp.TextInputV3Interface, "enter", w.surface.ID())
	roundtripOrFail(t, b)

	// 1. Preedit "you de" next to CJK "字", then commit "有的".
	b.onTextInputDone(wlime.Event{HasPreedit: true, Preedit: "you de", PreeditBeg: 0, PreeditEnd: 6})
	if client.text() != "字you de" || !client.marked {
		t.Fatalf("after preedit: text=%q marked=%v", client.text(), client.marked)
	}
	b.onTextInputDone(wlime.Event{HasCommit: true, Commit: "有的"})
	if client.unmarkCalls != 0 {
		t.Fatalf("UnmarkText called %d times during atomic commit, want 0", client.unmarkCalls)
	}
	if client.replaceCalls != 1 {
		t.Fatalf("ReplaceText called %d times, want 1", client.replaceCalls)
	}
	if client.text() != "字有的" || client.marked {
		t.Fatalf("after commit: text=%q marked=%v, want 字有的 / false", client.text(), client.marked)
	}

	// 2. Chained commit + new preedit in a single done event.
	b.onTextInputDone(wlime.Event{HasPreedit: true, Preedit: "ren", PreeditBeg: 0, PreeditEnd: 3})
	b.onTextInputDone(wlime.Event{
		HasCommit: true, Commit: "人",
		HasPreedit: true, Preedit: "men", PreeditBeg: 0, PreeditEnd: 3,
	})
	if client.unmarkCalls != 0 {
		t.Fatalf("UnmarkText called %d times during chained commit, want 0", client.unmarkCalls)
	}
	if client.text() != "字有的人men" || !client.marked || client.mark != (driver.TextRange{Start: 4, End: 7}) {
		t.Fatalf("after chained commit+preedit: text=%q marked=%v mark=%v, want 字有的人men [4,7)",
			client.text(), client.marked, client.mark)
	}

	// 3. If ReplaceText is prevented/ignored, stranded preedit is still cancelled cleanly.
	client.blockReplace = true
	b.onTextInputDone(wlime.Event{HasCommit: true, Commit: "们"})
	if client.marked || client.text() != "字有的人" {
		t.Fatalf("after prevented commit: text=%q marked=%v, want 字有的人 / false", client.text(), client.marked)
	}
	fc.assertNoViolations(t)
}
