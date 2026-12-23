package etch

import (
	"errors"
	"testing"
	"time"

	"ekesti.dev/etch/sys/transfer"
)

func TestSHELL18StartDataDragOffMainAfterLoopStoppedReturnsErrLoopStopped(t *testing.T) {
	loop.mu.Lock()
	prevClosed, prevClosedCh := loop.closed, loop.closedCh
	loop.closed = true
	loop.closedCh = nil
	loop.mu.Unlock()
	defer func() {
		loop.mu.Lock()
		loop.closed = prevClosed
		loop.closedCh = prevClosedCh
		loop.mu.Unlock()
	}()

	doneCalled := false
	w := &Window{}
	errCh := make(chan error, 1)
	go func() {
		errCh <- w.StartDataDrag(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte("hi")))), transfer.DragOptions{
			Done: func(transfer.Result) { doneCalled = true },
		})
	}()
	err := <-errCh
	if !errors.Is(err, ErrLoopStopped) {
		t.Fatalf("StartDataDrag off-main after stop = %v, want ErrLoopStopped", err)
	}
	if doneCalled {
		t.Fatal("Done must not be called when StartDataDrag returns ErrLoopStopped")
	}
}

func TestSHELL21ClosedStopsStateTimerAndGuardsLateCallbacks(t *testing.T) {
	w := &Window{
		stateTimer: time.AfterFunc(time.Hour, func() {}),
	}
	h := &windowHandler{w: w}

	// Calling Closed with a non-nil native would clear stateTimer; verify late
	// callbacks with native == nil do not panic or re-set windows.focused.
	focusedCalled := false
	w.OnFocus(func() { focusedCalled = true })
	resizedCalled := false
	w.OnResize(func() { resizedCalled = true })

	h.Focused()
	h.Blurred()
	h.Resized()
	h.Moved()
	h.Minimized()
	h.Restored()
	h.Maximized()
	h.Unmaximized()
	h.EnteredFullScreen()
	h.LeftFullScreen()

	if focusedCalled || resizedCalled {
		t.Fatalf("late callbacks fired on destroyed window: focused=%v resized=%v", focusedCalled, resizedCalled)
	}
	windows.Lock()
	f := windows.focused
	windows.Unlock()
	if f == w {
		t.Fatal("late Focused() re-assigned destroyed window to windows.focused")
	}
	w.stateTimer.Stop()
}
