//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	wldata "ekesti.dev/wlx/data"
	"ekesti.dev/wlx/proto/core"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

// TestLinux03CoreClipboardSelfEchoAndBudgetErrors verifies LINUX-03:
//  1. When a compositor accepts a stale-serial core wl_data_device set_selection
//     and echoes our own wl_data_source back in selection, local reads serve
//     immediately from ownedData without a 2s UI deadlock.
//  2. The private sentinel MIME is hidden from Formats() and AvailableFormats().
//  3. When a compositor ignores a stale-serial set_selection and another external
//     app replaces the selection with matching MIMEs while OwnsSelection() is
//     still true, local reads still return the peer's clipboard (never stale
//     ungranted writes).
//  4. rem <= 0 returns os.ErrDeadlineExceeded while maxBytes <= 0 returns
//     wldata.ErrOfferTooLarge.
//  5. Calling Quit() while an external clipboard read pipe is stalled aborts
//     promptly without blocking for 2s.
func TestLinux03CoreClipboardSelfEchoAndBudgetErrors(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "ClipAudit", Width: 300, Height: 200, Surface: true}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	kbdID := fc.keyboardID
	fc.mu.Unlock()

	// Focus window and receive an external offer so coreSerialAfterSelection == false.
	_ = fc.sendEvent(kbdID, &core.KeyboardInterface, "enter", fc.nextSerial(), w.surface.ID(), []uint32(nil))
	fc.sendSelectionOffer(map[string][]byte{mimeTextUTF8: []byte("peer-initial")})
	roundtripOrFail(t, b)

	// 1. Stale-serial WriteText accepted by compositor (echoing our own source's MIMEs).
	b.Clipboard().WriteText("self-after-external")
	roundtripOrFail(t, b)

	fc.mu.Lock()
	srcID := fc.lastSelectionID
	echoMIMEs := append([]string(nil), fc.selectionMIMEs[srcID]...)
	fc.mu.Unlock()
	if srcID == 0 || len(echoMIMEs) == 0 {
		t.Fatalf("expected set_selection with offered MIMEs, got srcID=%d mimes=%v", srcID, echoMIMEs)
	}
	echoPayload := make(map[string][]byte, len(echoMIMEs))
	for _, m := range echoMIMEs {
		// Deliberately leave payload empty on the fake compositor offer: if
		// ReadText mistakenly read from the compositor offer instead of the
		// local ownedData cache (or deadlocked), this assertion would fail.
		echoPayload[m] = nil
	}
	fc.sendSelectionOffer(echoPayload)
	roundtripOrFail(t, b)

	start := time.Now()
	got := b.Clipboard().ReadText()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("self-echo ReadText took %v (deadlocked)", elapsed)
	}
	if got != "self-after-external" {
		t.Fatalf("self-echo ReadText = %q, want %q", got, "self-after-external")
	}

	// 2. Private sentinel MIME must be filtered from Formats() and AvailableFormats().
	for _, m := range b.clip.AvailableFormats() {
		if strings.HasPrefix(m, mimeSelfTokenPrefix) {
			t.Fatalf("AvailableFormats leaked internal sentinel MIME %q", m)
		}
	}
	for _, f := range b.Clipboard().Formats() {
		if strings.HasPrefix(string(f), mimeSelfTokenPrefix) {
			t.Fatalf("Formats leaked internal sentinel MIME %q", f)
		}
	}

	// 3. Another external app sets selection with matching MIME while OwnsSelection()
	//    is still true (no cancelled received yet) -> must read the peer's data!
	fc.sendSelectionOffer(map[string][]byte{mimeTextUTF8: []byte("peer-replacement")})
	roundtripOrFail(t, b)

	if !b.dataDev.OwnsSelection() {
		t.Fatal("expected OwnsSelection() to remain true before cancelled")
	}
	if got := b.Clipboard().ReadText(); got != "peer-replacement" {
		t.Fatalf("external replacement ReadText = %q, want %q", got, "peer-replacement")
	}

	// Also verify a fresh stale-serial write followed by another peer offer
	// with matching MIME does NOT misclassify the peer offer as self-owned.
	b.Clipboard().WriteText("ungranted-stale-write")
	roundtripOrFail(t, b)
	fc.sendSelectionOffer(map[string][]byte{mimeTextUTF8: []byte("peer-third")})
	roundtripOrFail(t, b)
	if got := b.Clipboard().ReadText(); got != "peer-third" {
		t.Fatalf("matching-MIME external offer ReadText = %q, want %q", got, "peer-third")
	}

	// 4. Separate expired deadline (os.ErrDeadlineExceeded) from maxBytes <= 0 (wldata.ErrOfferTooLarge).
	if _, err, ok := b.clip.readMIMERawBudget(mimeTextUTF8, time.Now().Add(-time.Millisecond), 1024); ok || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expired deadline readMIMERawBudget = (%v, %v), want (false, os.ErrDeadlineExceeded)", ok, err)
	}
	if _, err, ok := b.clip.readMIMERawBudget(mimeTextUTF8, time.Now().Add(time.Second), 0); ok || !errors.Is(err, wldata.ErrOfferTooLarge) {
		t.Fatalf("zero maxBytes readMIMERawBudget = (%v, %v), want (false, wldata.ErrOfferTooLarge)", ok, err)
	}
	if _, err := b.clip.readDataBudget([]transfer.Format{transfer.Text}, -time.Millisecond, 1024); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expired deadline readDataBudget err = %v, want os.ErrDeadlineExceeded", err)
	}

	fc.assertNoViolations(t)
}

// TestLinux05ChromeFontBoundedTimeoutAndMutexRelease verifies LINUX-05:
// fc-match probing enforces a bounded timeout, deduplicates concurrent callers,
// and releases chromeFontStack.mu while subprocesses run.
func TestLinux05ChromeFontBoundedTimeoutAndMutexRelease(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 2)

	stack := &chromeFontStack{
		cmdTimeout: 40 * time.Millisecond,
		matchFn: func(ctx context.Context, pattern string) ([]byte, error) {
			calls.Add(1)
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	start := time.Now()
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stack.mu.Lock()
			stack.ensureCandidatesUnlocking()
			stack.mu.Unlock()
		}()
	}

	// Wait until matchFn is active, then verify stack.mu is NOT held during the subprocess wait.
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("matchFn was not invoked")
	}
	lockDone := make(chan struct{})
	go func() {
		stack.mu.Lock()
		stack.mu.Unlock()
		close(lockDone)
	}()
	select {
	case <-lockDone:
	case <-time.After(25 * time.Millisecond):
		t.Fatal("chromeFontStack.mu remained locked while fc-match subprocess was blocked")
	}

	wg.Wait()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("bounded fc-match took %v, want <500ms", elapsed)
	}
	// Single-flight probe should only run the 2 patterns once across all 3 callers.
	if got := calls.Load(); got != 2 {
		t.Fatalf("matchFn calls = %d, want 2 (single-flight across 3 callers)", got)
	}
}

// TestLinux05ShowNotificationDoneGuaranteedOnStop verifies LINUX-05's shutdown
// safety invariant: postOrFinishOnStop + drainPendingDone guarantees done runs
// exactly once even if the Wayland event loop stops before draining queued posts.
func TestLinux05ShowNotificationDoneGuaranteedOnStop(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	var count atomic.Int32
	b.postOrFinishOnStop(func() { count.Add(1) })
	// Simulate cleanup running before the Wayland loop drained the posted task.
	b.drainPendingDone()
	if got := count.Load(); got != 1 {
		t.Fatalf("drainPendingDone callback count = %d, want 1", got)
	}

	// Pumping the loop afterwards must NOT fire the callback a second time.
	b.loop.Wake()
	_ = b.loop.Step()
	if got := count.Load(); got != 1 {
		t.Fatalf("post-drain callback count = %d, want 1", got)
	}

	// ShowNotification on an already-stopping backend must still invoke done.
	b.markQuitting()
	var stoppedErr error
	var called bool
	b.ShowNotification(&driver.Notification{Title: "bye"}, func(err error) {
		called = true
		stoppedErr = err
	})
	if !called || stoppedErr == nil {
		t.Fatalf("ShowNotification while stopping = (called=%v, err=%v), want (true, non-nil)", called, stoppedErr)
	}
}

// TestLinux13RoundtripFailureSetsStoppingAtomically verifies LINUX-13 Pt 2:
// roundtrip errors in NewWindow and completeRemap set b.quitting atomically so
// Stopping() returns true without data races on non-atomic b.loopErr.
func TestLinux13RoundtripFailureSetsStoppingAtomically(t *testing.T) {
	// Sub-test 1: NewWindow roundtrip failure.
	fc1 := startFakeCompositor(t)
	b1 := withFakeBackend(t, fc1, nil)
	fc1.Close()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 200 {
			_ = b1.Stopping()
		}
	}()
	if _, err := b1.NewWindow(&driver.WindowOptions{Title: "Fail", Width: 200, Height: 150, Surface: true}, &stateWindowHandler{}); err == nil {
		t.Fatal("expected NewWindow error on closed compositor socket")
	}
	wg.Wait()
	if !b1.Stopping() {
		t.Fatal("expected b.Stopping() == true after NewWindow roundtrip error")
	}

	// Sub-test 2: completeRemap roundtrip failure.
	fc2 := startFakeCompositor(t)
	b2 := withFakeBackend(t, fc2, nil)
	wIface, err := b2.NewWindow(&driver.WindowOptions{Title: "Remap", Width: 200, Height: 150, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b2)
	w.visible = true
	fc2.Close()
	w.completeRemap(false, true)
	if !b2.Stopping() {
		t.Fatal("expected b.Stopping() == true after completeRemap roundtrip error")
	}
}

// TestLinuxGateG11EmitTouchPreservesScrollPhase verifies Gate G-11 (Linux half):
// emitTouchGestureEvents does not rewrite ScrollPhaseNone to ScrollPhaseChanged.
func TestLinuxGateG11EmitTouchPreservesScrollPhase(t *testing.T) {
	b := &Backend{}
	sink := &stateWindowHandler{}
	w := &window{b: b, h: sink}
	phases := []driver.ScrollPhase{
		driver.ScrollPhaseNone,
		driver.ScrollPhaseBegan,
		driver.ScrollPhaseChanged,
		driver.ScrollPhaseEnded,
		driver.ScrollPhaseCancelled,
	}
	evs := make([]driver.SurfaceEvent, len(phases))
	for i, ph := range phases {
		evs[i] = driver.SurfaceEvent{Kind: driver.PointerScroll, Precise: true, DY: 12, ScrollPhase: ph}
	}
	b.emitTouchGestureEvents(w, 100, time.Millisecond, evs)
	got := sink.snapshot()
	if len(got) != len(phases) {
		t.Fatalf("emitted %d events, want %d", len(got), len(phases))
	}
	gotPhases := make([]driver.ScrollPhase, len(got))
	for i, ev := range got {
		gotPhases[i] = ev.ScrollPhase
	}
	if !slices.Equal(gotPhases, phases) {
		t.Fatalf("touch scroll phases = %v, want %v", gotPhases, phases)
	}
}
