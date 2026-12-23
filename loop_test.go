package etch

import (
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/testutil"
)

// TestLoopInsideQueuedFunction checks that a function on the main thread
// running a loop of its own, as a context menu does, runs the functions
// queued behind it, which it may be waiting for.
func TestLoopInsideQueuedFunction(t *testing.T) {
	done := make(chan struct{})
	waited := make(chan bool, 1)
	// Both at once, as when a test asks for the menu just as it opens.
	loop.mu.Lock()
	first := loop.pushLocked(func() {
		for deadline := time.Now().Add(testutil.Guard); time.Now().Before(deadline); {
			select {
			case <-done:
				waited <- true
				return
			default:
			}
			backend().Step()
		}
		waited <- false
	})
	loop.pushLocked(func() { close(done) })
	loop.mu.Unlock()
	if first {
		backend().Signal()
	}
	if !<-waited {
		t.Fatal("the function queued behind one running a loop did not run")
	}
}

func TestMainLoopSignalCoalescingAndReentrantDrain(t *testing.T) {
	var signals atomic.Int32
	var ml mainLoop
	ml.signalFn = func() { signals.Add(1) }

	ran := 0
	for i := 0; i < 100; i++ {
		if !ml.post(func() { ran++ }) {
			t.Fatal("post failed before shutdown")
		}
	}
	if got := signals.Load(); got != 1 {
		t.Fatalf("burst 100 posts emitted %d signals, want 1", got)
	}
	ml.drain()
	if ran != 100 {
		t.Fatalf("drained %d functions, want 100", ran)
	}
	if got := signals.Load(); got > 2 {
		t.Fatalf("burst 100 posts + drain emitted %d total signals, want <= 2", got)
	}

	// Single item burst should only signal once during post and 0 times during drain.
	signals.Store(0)
	singleRan := false
	ml.post(func() { singleRan = true })
	ml.drain()
	if !singleRan || signals.Load() != 1 {
		t.Fatalf("single post+drain: ran=%v signals=%d, want true / 1", singleRan, signals.Load())
	}

	// Re-entrant nested drain runs queued work while outer fn blocks.
	signals.Store(0)
	var order []int
	ml.post(func() {
		order = append(order, 1)
		ml.drain() // simulates nested modal loop dispatching queued work
		order = append(order, 3)
	})
	ml.post(func() {
		order = append(order, 2)
	})
	ml.drain()
	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("nested drain order = %v, want [1 2 3]", order)
	}
}

func TestMainLoopAbortDropsQueuedAndUnblocksWaiters(t *testing.T) {
	var ml mainLoop
	ml.signalFn = func() {}

	var ran atomic.Int32
	if !ml.post(func() { ran.Add(1) }) {
		t.Fatal("post failed before abort")
	}

	ok, closedCh := ml.postWithDone(func() { ran.Add(1) })
	if !ok || closedCh == nil {
		t.Fatal("postWithDone failed before abort")
	}

	unblocked := make(chan struct{})
	go func() {
		<-closedCh
		close(unblocked)
	}()

	ml.abort()

	select {
	case <-unblocked:
	case <-time.After(2 * time.Second):
		t.Fatal("abort() did not close done channel")
	}
	if got := ran.Load(); got != 0 {
		t.Fatalf("abort() executed %d queued closures, want 0", got)
	}
	if !ml.stopped() {
		t.Fatal("ml.stopped() = false after abort()")
	}
	if ml.post(func() { ran.Add(1) }) {
		t.Fatal("post succeeded after abort()")
	}
	// Idempotent second abort must not panic.
	ml.abort()
}
