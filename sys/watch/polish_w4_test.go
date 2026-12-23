package watch

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestSYS01OpenConcurrentContextCancelRace exercises concurrent context
// cancellation during watch.Open under -race to verify stopAfter has no race.
func TestSYS01OpenConcurrentContextCancelRace(t *testing.T) {
	dir := t.TempDir()
	for range 32 {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel()
		w, err := Open(ctx, []string{dir})
		if err == nil {
			_ = w.Close()
		}
		cancel()
	}
}

// TestSYS05CoalescedPumpCapsPendingAndEmitsOverflow verifies that pumpCoalesced
// enforces bufCap across multiple drainQueue cycles within one coalesce window
// and folds excess events into a root OpOverflow event without dropping it.
func TestSYS05CoalescedPumpCapsPendingAndEmitsOverflow(t *testing.T) {
	root := t.TempDir()
	w := &Watcher{
		roots:     []watchedRoot{{abs: root, real: root}},
		bufCap:    4,
		coalesce:  40 * time.Millisecond,
		events:    make(chan Event, 32),
		notifyCh:  make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
		fatalCh:   make(chan struct{}),
		pumpDone:  make(chan struct{}),
		overflows: make(map[string]struct{}),
		closeDone: make(chan struct{}),
	}
	go w.pump()
	defer func() {
		close(w.stopCh)
		<-w.pumpDone
	}()

	// Push 20 distinct paths in small waves within the 40ms coalesce window so
	// ingest() drains multiple times before timerCh fires.
	for i := range 20 {
		w.push(Event{Path: filepath.Join(root, fmt.Sprintf("f%02d.txt", i)), Op: OpCreate})
		if i%3 == 0 {
			time.Sleep(time.Millisecond)
		}
	}

	var got []Event
	deadline := time.After(2 * time.Second)
	sawOverflow := false
	for !sawOverflow {
		select {
		case ev := <-w.events:
			got = append(got, ev)
			if ev.Overflow && ev.Op.Has(OpOverflow) && ev.Path == root {
				sawOverflow = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for coalesced OpOverflow; got %d events: %+v", len(got), got)
		}
	}
	// At most bufCap normal paths + 1 root overflow should be emitted in one window.
	if len(got) > w.bufCap+1 {
		t.Fatalf("coalesced window emitted %d events (cap=%d + 1 overflow): %+v", len(got), w.bufCap, got)
	}
}
