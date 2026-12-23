//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
)

func TestWindowIdleTimerHost(t *testing.T) {
	fc := startFakeCompositor(t)
	defer fc.Close()
	b := withFakeBackend(t, fc, nil)

	w := &window{b: b}
	var host driver.IdleTimerHost = w

	fired := 0
	host.ScheduleIdleTimer(10*time.Millisecond, func() {
		fired++
		host.ScheduleIdleTimer(10*time.Millisecond, func() {
			fired += 10
		})
	})
	if w.idleTimer == nil {
		t.Fatal("expected idleTimer created via loop.AddTimer")
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for fired < 11 && time.Now().Before(deadline) {
		if err := b.loop.Step(); err != nil {
			t.Fatalf("b.loop.Step: %v", err)
		}
	}
	if fired != 11 {
		t.Fatalf("idle timer re-arm sequence fired = %d, want 11", fired)
	}

	// CancelIdleTimer disarms pending timer without firing callback.
	host.ScheduleIdleTimer(10*time.Millisecond, func() { fired += 100 })
	host.CancelIdleTimer()
	if w.idleTimerFn != nil {
		t.Fatal("CancelIdleTimer did not clear idleTimerFn")
	}

	// Closing window removes timer cleanly.
	w.close(false)
	if w.idleTimer != nil {
		t.Fatal("window.close did not remove idleTimer")
	}
}
