package etch

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

func TestNewWindowAndFlyoutErrors(t *testing.T) {
	if _, err := NewWindow(WindowOptions{BackgroundColor: "not-a-color"}); err == nil {
		t.Error("NewWindow accepted invalid BackgroundColor")
	}
	if _, err := NewWindow(WindowOptions{VibrancyTint: "not-a-color"}); err == nil {
		t.Error("NewWindow accepted invalid VibrancyTint")
	}

	parent, _ := testWindow(t, WindowOptions{Hidden: true})
	parent.Destroy()
	before := len(Windows())
	if w, err := NewWindow(WindowOptions{Parent: parent}); !errors.Is(err, ErrWindowClosed) {
		if w != nil {
			w.Destroy()
		}
		t.Errorf("NewWindow with destroyed parent = (%v, %v), want ErrWindowClosed", w, err)
	}
	if got := len(Windows()); got != before {
		t.Errorf("destroyed parent left orphaned window: before=%d after=%d", before, got)
	}

	if _, err := NewFlyout(FlyoutOptions{}); err == nil {
		t.Error("NewFlyout with neither Parent nor Tray succeeded")
	}
	live, _ := testWindow(t, WindowOptions{Hidden: true})
	if _, err := NewFlyout(FlyoutOptions{Parent: live, Side: AnchorSide(99)}); err == nil {
		t.Error("NewFlyout with unknown anchor side succeeded")
	}
	if _, err := NewFlyout(FlyoutOptions{Parent: live, Align: AnchorAlign(99)}); err == nil {
		t.Error("NewFlyout with unknown anchor align succeeded")
	}
	if _, err := NewFlyout(FlyoutOptions{Parent: parent}); !errors.Is(err, ErrWindowClosed) {
		t.Errorf("NewFlyout with destroyed parent = %v, want ErrWindowClosed", err)
	}
	deadTray := &TrayAnchor{get: func() (driver.Tray, bool) { return nil, false }}
	if _, err := NewFlyout(FlyoutOptions{Tray: deadTray}); err == nil {
		t.Error("NewFlyout with destroyed tray succeeded")
	}
}

func TestWindowCloseReentrantInOnClose(t *testing.T) {
	w, _ := testWindow(t, WindowOptions{Hidden: true})
	var calls atomic.Int32
	w.OnClose(func(e *CloseEvent) {
		if calls.Add(1) == 1 {
			// Re-entrant Close inside OnClose must not recurse or stack overflow.
			w.Close()
		}
	})
	w.Close()
	if !w.IsDestroyed() {
		t.Fatal("window was not closed")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("OnClose fired %d times, want 1", got)
	}
}

func TestWindowSetIconDestroyedReturnsErrWindowClosed(t *testing.T) {
	w, _ := testWindow(t, WindowOptions{Hidden: true})
	w.Destroy()
	if err := w.SetIcon([]byte("png")); !errors.Is(err, ErrWindowClosed) {
		t.Errorf("SetIcon on destroyed window = %v, want ErrWindowClosed", err)
	}
}

func TestStartDataDragCleansUpWhenConnCleared(t *testing.T) {
	w, _ := testWindow(t, WindowOptions{
		Hidden:  true,
		Content: Content{attach: func(*content.Conn) {}},
	})
	doneCh := make(chan transfer.Result, 2)
	var doneCount atomic.Int32
	onMain(func() {
		err := w.startDataDragPrepared(
			transfer.TextData("drag-payload"),
			nil,
			transfer.DragOptions{
				Operations: transfer.Copy,
				Done: func(r transfer.Result) {
					doneCount.Add(1)
					doneCh <- r
				},
			},
			0, 0, nil, 0, 0,
		)
		if err != nil {
			t.Errorf("startDataDragPrepared: %v", err)
			return
		}
		// Simulate content detaching before the posted drag callback executes.
		w.conn.Store(nil)
	})
	select {
	case res := <-doneCh:
		if !res.Canceled {
			t.Errorf("expected Canceled result, got %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for StartDataDrag Done callback")
	}
	onMain(func() {
		if activeDataDrag != nil {
			t.Error("activeDataDrag was not cleared")
		}
	})
	if got := doneCount.Load(); got != 1 {
		t.Errorf("Done called %d times, want 1", got)
	}
}

func TestScreenSnapshotNilSafe(t *testing.T) {
	s := &ScreenModule{}
	if ds := s.displays.Load(); ds != nil {
		t.Fatal("fresh ScreenModule should start uncached")
	}
	_ = Screen.snapshot()
	_ = Screen.rawSnapshot()
}

func TestResolveDataDragPreservesExternalDataAfterDragOver(t *testing.T) {
	sample := filepath.Join(t.TempDir(), "sample.png")
	files, err := transfer.FileData(sample)
	if err != nil {
		t.Fatal(err)
	}
	// External OS drop: DataDragOver sets Resolved=true on the reused event
	// before native code populates Data and dispatches DataDrop.
	ext := &driver.DataDragEvent{
		Offer:    transfer.Offer{Formats: files.Formats(), Operations: transfer.Copy},
		Formats:  files.Formats(),
		Data:     files,
		HasFiles: true,
		Resolved: true,
	}
	resolveDataDrag(ext)
	gotFiles, err := ext.Data.Files()
	if err != nil || len(gotFiles) != 1 || gotFiles[0] != sample {
		t.Fatalf("external Data.Files() = %v, err=%v; want [%s]", gotFiles, err, sample)
	}

	// Stale in-process session must still have its resolved data cleared.
	stale := &driver.DataDragEvent{
		Session:  "stale-session-token",
		Data:     transfer.TextData("secret"),
		Local:    "stale-local",
		Resolved: true,
	}
	resolveDataDrag(stale)
	if stale.Local != nil || stale.Resolved || len(stale.Data.Formats()) != 0 {
		t.Fatalf("stale session not cleared: local=%v resolved=%v formats=%v", stale.Local, stale.Resolved, stale.Data.Formats())
	}

	// Matching active in-process session resolves Local, Data, and Offer.Formats.
	prev := activeDataDrag
	activeDataDrag = &dataSource{
		token: "live-session-token",
		data:  transfer.TextData("live"),
		local: "live-local",
	}
	defer func() { activeDataDrag = prev }()
	live := &driver.DataDragEvent{Session: "live-session-token"}
	resolveDataDrag(live)
	if !live.Resolved || live.Local != "live-local" {
		t.Fatalf("live session not resolved: resolved=%v local=%v", live.Resolved, live.Local)
	}
	if b, err := live.Data.Read(transfer.Text); err != nil || string(b) != "live" {
		t.Fatalf("live Data.Read = %q, err=%v", b, err)
	}
}
