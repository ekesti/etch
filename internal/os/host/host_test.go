package host

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/mock"
	"ekesti.dev/etch/internal/os/stub"
)

func TestAwaitOKExitsOnStoppedOrStoppingBackend(t *testing.T) {
	origBackend := Backend
	origIsMain := IsMainThread
	origStopped := Stopped
	origDone := Done
	t.Cleanup(func() {
		Backend = origBackend
		IsMainThread = origIsMain
		Stopped = origStopped
		Done = origDone
	})

	b := mock.New()
	Backend = func() driver.Backend { return b }
	IsMainThread = func() bool { return true }
	Stopped = func() bool { return false }
	Done = nil

	// StoppingBackend.Stopping() == true must exit without spinning.
	b.Quit()
	ch := make(chan int, 1)
	if v, ok := AwaitOK(ch); ok || v != 0 {
		t.Fatalf("AwaitOK after Quit = (%d, %v), want (0, false)", v, ok)
	}

	// stub.Backend reports Stopping() == true and must never spin on main thread.
	Backend = func() driver.Backend { return stub.New() }
	if v, ok := AwaitOK(ch); ok || v != 0 {
		t.Fatalf("AwaitOK on stub.Backend = (%d, %v), want (0, false)", v, ok)
	}

	// Stopped() == true must also exit immediately even if backend isn't quitting.
	b2 := mock.New()
	Backend = func() driver.Backend { return b2 }
	Stopped = func() bool { return true }
	if v, ok := AwaitOK(ch); ok || v != 0 {
		t.Fatalf("AwaitOK when Stopped = (%d, %v), want (0, false)", v, ok)
	}

	// Pre-buffered value still delivered even when stopped.
	ch <- 42
	if v, ok := AwaitOK(ch); !ok || v != 42 {
		t.Fatalf("AwaitOK with buffered value = (%d, %v), want (42, true)", v, ok)
	}
}

func TestAwaitOKNonMainUnblocksOnDoneAndStopping(t *testing.T) {
	origBackend := Backend
	origIsMain := IsMainThread
	origStopped := Stopped
	origDone := Done
	t.Cleanup(func() {
		Backend = origBackend
		IsMainThread = origIsMain
		Stopped = origStopped
		Done = origDone
	})

	b := mock.New()
	doneCh := make(chan struct{})
	Backend = func() driver.Backend { return b }
	IsMainThread = func() bool { return false }
	Stopped = func() bool { return false }
	Done = func() <-chan struct{} { return doneCh }

	ch := make(chan int, 1)
	type result struct {
		v  int
		ok bool
	}
	resCh := make(chan result, 1)
	go func() {
		v, ok := AwaitOK(ch)
		resCh <- result{v: v, ok: ok}
	}()

	// Closing Done must unblock off-main AwaitOK with (0, false).
	close(doneCh)
	select {
	case r := <-resCh:
		if r.ok || r.v != 0 {
			t.Fatalf("off-main AwaitOK after Done close = (%d, %v), want (0, false)", r.v, r.ok)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("off-main AwaitOK deadlocked after Done closed")
	}

	// Pre-buffered value wins even after Done closed.
	ch <- 77
	if v, ok := AwaitOK(ch); !ok || v != 77 {
		t.Fatalf("off-main AwaitOK buffered value after Done = (%d, %v), want (77, true)", v, ok)
	}

	// Off-main AwaitOK returns immediately when backend is Stopping() (e.g. stub.Backend).
	Done = nil
	Backend = func() driver.Backend { return stub.New() }
	if v, ok := AwaitOK(ch); ok || v != 0 {
		t.Fatalf("off-main AwaitOK on stub.Backend = (%d, %v), want (0, false)", v, ok)
	}
}
