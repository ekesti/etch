//go:build windows && (amd64 || arm64)

package windows

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
)

// TestWIN03RecomposeBufferCleanupAndBackoff verifies WIN-03 invariants:
//   - successful recompose releases comp.last (no RGBA buffer leak or stale overwrite),
//   - transient draw failure re-arms a 32ms retry when b.comp is still alive,
//   - device loss mid-recompose clears caption painted keys, breaks the loop,
//     and does NOT overwrite loseComposition()'s exponential backoff with 32ms.
func TestWIN03RecomposeBufferCleanupAndBackoff(t *testing.T) {
	// Case 0: nil Backend receiver must be a safe no-op in scheduleCompose.
	(*Backend)(nil).scheduleCompose(32 * time.Millisecond)

	b := New()
	b.appHwnd.Store(0x1234) // non-zero synthetic HWND; SetTimer/KillTimer are safe no-ops on invalid HWND

	dev := &composition{lostFn: func() bool { return false }}
	b.comp = dev

	capComp := newCompositor(b, 0x10)
	capComp.last = make([]byte, 64)
	capComp.stride, capComp.w, capComp.h = 16, 4, 4
	capBar := &captionBar{
		buttons: 0x10,
		comp:    capComp,
		painted: captionPaintKey{valid: true, width: 4, height: 4},
	}
	b.captions[0x10] = capBar

	surfComp := newCompositor(b, 0x20)
	surfComp.last = make([]byte, 64)
	surfComp.stride, surfComp.w, surfComp.h = 16, 4, 4
	b.surfaces[0x20] = &surface{comp: surfComp}

	// Case 1: successful recompose releases comp.last backing arrays and clears composeAt.
	capComp.drawFn = func(*composition, []byte, int, int32, int32) bool { return true }
	surfComp.drawFn = func(*composition, []byte, int, int32, int32) bool { return true }
	b.recompose()
	if capComp.last != nil || cap(capComp.last) != 0 {
		t.Fatalf("caption comp.last not released: len=%d cap=%d", len(capComp.last), cap(capComp.last))
	}
	if surfComp.last != nil || cap(surfComp.last) != 0 {
		t.Fatalf("surface comp.last not released: len=%d cap=%d", len(surfComp.last), cap(surfComp.last))
	}
	if !b.composeAt.IsZero() {
		t.Fatalf("composeAt unexpectedly armed after clean recompose: %v", b.composeAt)
	}

	// Case 2: transient non-device-loss failure re-arms a ~32ms retry.
	surfComp.last = make([]byte, 64)
	surfComp.drawFn = func(*composition, []byte, int, int32, int32) bool { return false }
	b.recompose()
	if b.composeAt.IsZero() {
		t.Fatal("expected 32ms retry timer to be armed on transient draw failure")
	}
	if len(surfComp.last) == 0 {
		t.Fatal("failed recompose cleared retry buffer")
	}

	// Case 3: device loss mid-recompose must clear caption.painted, stop looping,
	// and preserve exponential backoff (>32ms) instead of clobbering it with 32ms.
	b.compFails = 3 // next loseComposition schedules 400ms backoff
	capBar.painted = captionPaintKey{valid: true, width: 4, height: 4}
	capComp.last = make([]byte, 64)
	surfDrawCalls := 0
	capComp.drawFn = func(*composition, []byte, int, int32, int32) bool {
		b.loseComposition(errors.New("simulated TDR"))
		return false
	}
	surfComp.drawFn = func(*composition, []byte, int, int32, int32) bool {
		surfDrawCalls++
		return false
	}
	before := time.Now()
	b.recompose()
	if b.comp != nil {
		t.Fatal("expected b.comp == nil after device loss")
	}
	if capBar.painted.valid {
		t.Fatal("expected loseComposition to invalidate captionBar.painted")
	}
	if surfDrawCalls != 0 {
		t.Fatalf("expected recompose to break on device loss, but surface draw ran %d times", surfDrawCalls)
	}
	if got := b.composeAt.Sub(before); got < 200*time.Millisecond {
		t.Fatalf("loseComposition exponential backoff was clobbered: delay=%v, want >=200ms", got)
	}
}

// TestWIN12SignalRetryAndAppHwndAtomicity verifies WIN-12:
//   - transient PostMessageW failure resets b.signaled and retries via timer so
//     mainLoop.signaled in loop.go can never wedge permanently,
//   - concurrent Signal/Wake/appHwnd teardown is race-free.
func TestWIN12SignalRetryAndAppHwndAtomicity(t *testing.T) {
	b := New()
	b.appHwnd.Store(0x4321)
	b.signalRetryStep = 2 * time.Millisecond
	defer b.cancelSignalRetry(true)

	var attempts atomic.Int32
	delivered := make(chan struct{}, 1)
	b.postMsgFn = func(hwnd uintptr, m uint32, w, l uintptr) bool {
		if m != wmAppDispatch {
			return true
		}
		if attempts.Add(1) < 3 {
			return false
		}
		select {
		case delivered <- struct{}{}:
		default:
		}
		return true
	}

	// Simulate loop.go calling Signal() once after latching mainLoop.signaled=true.
	b.Signal()
	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatalf("Signal retry did not recover after transient PostMessageW failures (attempts=%d)", attempts.Load())
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	if !b.signaled.Load() {
		t.Fatal("expected b.signaled == true once retry PostMessageW succeeded")
	}

	// Simulate wmAppDispatch running on the UI thread.
	b.h = &noopAppHandler{}
	b.appMessage(wmAppDispatch, 0, 0)
	if b.signaled.Load() {
		t.Fatal("expected wmAppDispatch to clear b.signaled")
	}
	if b.dispatchSeq.Load() == 0 {
		t.Fatal("expected wmAppDispatch to advance dispatchSeq")
	}

	// Verify cancelSignalRetry(false) increments signalRetryGen so a stale
	// already-fired timer callback cannot overwrite a newer armed timer.
	b2 := New()
	b2.appHwnd.Store(0x4321)
	b2.postMsgFn = func(uintptr, uint32, uintptr, uintptr) bool { return false }
	b2.scheduleSignalRetry(0, time.Millisecond)
	firstGen := b2.signalRetryGen
	b2.cancelSignalRetry(false)
	b2.scheduleSignalRetry(1, time.Hour)
	newerTimer := b2.signalRetry
	if b2.signalRetryGen <= firstGen || newerTimer == nil {
		t.Fatalf("expected newer retry timer generation, got gen=%d timer=%v", b2.signalRetryGen, newerTimer)
	}
	time.Sleep(15 * time.Millisecond)
	b2.signalMu.Lock()
	kept := b2.signalRetry == newerTimer
	b2.signalMu.Unlock()
	b2.cancelSignalRetry(true)
	if !kept {
		t.Fatal("stale signal retry callback overwrote newer b.signalRetry timer")
	}

	// Concurrent Signal / Wake / appHwnd teardown race check.
	b.postMsgFn = func(uintptr, uint32, uintptr, uintptr) bool { return true }
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				b.Signal()
				b.Wake()
				b.signaled.Store(false)
			}
		}()
	}
	b.appHwnd.Store(0)
	b.cancelSignalRetry(true)
	wg.Wait()
}

type noopAppHandler struct {
	driver.AppHandler
}

func (*noopAppHandler) Dispatch() {}
