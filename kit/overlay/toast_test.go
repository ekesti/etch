package overlay_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestToasterVirtualClockPauseOnHoverFocusAndPresence(t *testing.T) {
	t.Parallel()
	store := overlay.NewToastStore()
	dismissedCount := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Toaster(c, store,
				func(c *ui.Ctx, p overlay.ToastParts) {
					h, item, dismiss := p.Handle, p.Item, p.Dismiss
					h.Size(ui.Px(180), ui.Px(40)).Body(func() {
						ui.Text(c, item.Spec.Title, text.Style{Size: 13})
					})
					_ = dismiss
				},
				overlay.ToasterOpts{
					Position: overlay.ToastBottomRight,
					Margin:   ui.EdgeAll(10),
				},
			)
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Idle Toaster holds zero active motion tracks.

	// Push an info toast with 100ms duration.
	store.Push(overlay.ToastSpec{
		Title:     "Saved",
		Severity:  overlay.ToastInfo,
		Duration:  100 * time.Millisecond,
		OnDismiss: func() { dismissedCount++ },
	})
	tv.StepFrame(16 * time.Millisecond)
	if store.Len() != 1 {
		t.Fatalf("Len = %d, want 1", store.Len())
	}

	// Verify RoleStatus + polite Announcement emitted once.
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		hasStatus := false
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleStatus && tree.Nodes[i].Label == "Saved" {
				hasStatus = true
			}
		}
		if !hasStatus {
			t.Fatal("expected RoleStatus node for ToastInfo")
		}
		if len(tree.Announcements) != 1 || tree.Announcements[0] != "Saved" {
			t.Fatalf("Announcements = %v, want [Saved]", tree.Announcements)
		}
	}

	// Hover the toast at bottom-right (320-10-180=130..310, 240-10-40=190..230) -> pauses countdown!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 200, Y: 210})
	for range 12 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if store.Len() != 1 || dismissedCount != 0 {
		t.Fatalf("toast expired while hovered: len=%d dismissed=%d", store.Len(), dismissedCount)
	}

	// Unhover -> timer resumes and dismisses toast, then exit Presence settles cleanly.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 20})
	for range 16 {
		tv.StepFrame(16 * time.Millisecond)
	}
	tv.Settle(30)
	tv.StepFrame(16 * time.Millisecond) // flush post-exit portal prune frame
	if store.Len() != 0 || dismissedCount != 1 {
		t.Fatalf("expected toast dismissed after unhover: len=%d dismissed=%d", store.Len(), dismissedCount)
	}
}

func TestToasterAlertPersistentMaxVisibleAndPauseOnFocus(t *testing.T) {
	t.Parallel()
	store := overlay.NewToastStore()
	var dismissFn func()
	var firstToastID uint64

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			overlay.Toaster(c, store,
				func(c *ui.Ctx, p overlay.ToastParts) {
					h, item, dismiss := p.Handle, p.Item, p.Dismiss
					h.Size(ui.Hug, ui.Hug).Body(func() {
						if item.ID == firstToastID {
							dismissFn = dismiss
						}
						ui.Box(c).Size(ui.Px(160), ui.Px(36)).Body(func() {
							ui.Text(c, item.Spec.Title, text.Style{Size: 12})
						})
					})
				},
				overlay.ToasterOpts{
					MaxVisible: 2,
					Position:   overlay.ToastTopLeft,
				},
			)
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Push 1 persistent Error toast + 2 timed toasts (MaxVisible=2).
	firstToastID = store.Push(overlay.ToastSpec{
		Title:    "Disk full",
		Severity: overlay.ToastError,
		Duration: -1,
	})
	store.Push(overlay.ToastSpec{
		Title:    "Uploading",
		Severity: overlay.ToastInfo,
		Duration: 80 * time.Millisecond,
	})
	store.Push(overlay.ToastSpec{
		Title:    "Queued third",
		Severity: overlay.ToastSuccess,
		Duration: -1,
	})
	tv.StepFrame(16 * time.Millisecond)

	// Check RoleAlert + assertive Alert emitted, and only 2 toasts rendered (MaxVisible=2).
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		alerts, statuses := 0, 0
		for i := range tree.Nodes {
			if tree.Nodes[i].Role == input.RoleAlert {
				alerts++
			}
			if tree.Nodes[i].Role == input.RoleStatus {
				statuses++
			}
		}
		if alerts != 1 || statuses != 1 {
			t.Fatalf("expected 1 RoleAlert + 1 RoleStatus with MaxVisible=2, got alerts=%d statuses=%d", alerts, statuses)
		}
		if len(tree.Alerts) != 1 || tree.Alerts[0] != "Disk full" {
			t.Fatalf("Alerts = %v, want [Disk full]", tree.Alerts)
		}
	}

	// Focus the second toast ("Uploading") via Tab twice -> PauseOnFocus prevents expiration!
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	for range 10 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if store.Len() != 3 {
		t.Fatalf("focused toast expired despite PauseOnFocus: len=%d", store.Len())
	}

	// Blur -> "Uploading" expires, "Queued third" becomes visible, persistent "Disk full" remains!
	tv.Root().Blur()
	for range 16 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if store.Len() != 2 {
		t.Fatalf("expected timed toast to expire leaving 2 persistent toasts, len=%d", store.Len())
	}

	// Explicit dismiss removes persistent toast; DismissAll clears remainder.
	if dismissFn != nil {
		dismissFn()
	}
	tv.StepFrame(16 * time.Millisecond)
	if store.Len() != 1 {
		t.Fatalf("expected Len=1 after dismissFn, got %d", store.Len())
	}
	store.DismissAll()
	tv.Settle(10)
}

func TestUseToastStoreRetainsAcrossRebuilds(t *testing.T) {
	t.Parallel()
	if s := overlay.UseToastStore(nil); s == nil {
		t.Fatal("UseToastStore(nil) returned nil")
	}
	tick := ui.NewState(0)
	var seen []*overlay.ToastStore
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		_ = tick.Get(c)
		s := overlay.UseToastStore(c)
		seen = append(seen, s)
	}, uitest.TestRootOpts{Width: 100, Height: 80, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tick.Set(1)
	tv.StepFrame(16 * time.Millisecond)
	if len(seen) < 2 || seen[0] == nil || seen[0] != seen[1] {
		t.Fatalf("UseToastStore did not retain same instance across rebuilds: %v", seen)
	}
	tv.AssertNoDevWarnings(t)
}

func TestToasterQueuedBeyondMaxVisibleDoesNotExpireAndHasRoleGroup(t *testing.T) {
	t.Parallel()
	store := overlay.NewToastStore()
	store.Push(overlay.ToastSpec{Title: "First", Duration: 500 * time.Millisecond})
	store.Push(overlay.ToastSpec{Title: "Second", Duration: 500 * time.Millisecond})
	store.Push(overlay.ToastSpec{Title: "Third", Duration: 500 * time.Millisecond})

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Body(func() {
			overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
				p.Handle.Size(ui.Px(160), ui.Px(32)).TestID("toast-" + p.Item.Spec.Title)
			}, overlay.ToasterOpts{
				MaxVisible: 1,
				Label:      "Alerts",
				TestID:     "toast-stack",
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	stack := tv.MustFindByTestID(t, "toast-stack")
	if stack.Role != input.RoleGroup {
		t.Fatalf("Toaster container Role = %v, want RoleGroup", stack.Role)
	}

	// Advance 600ms: only "First" (visible) should expire; "Second" and "Third" were queued hidden
	// and must still be alive with Elapsed == 0!
	tv.StepFrame(600 * time.Millisecond)
	tv.StepFrame(16 * time.Millisecond)
	items := store.Items(nil)
	if len(items) != 2 || items[0].Spec.Title != "Second" || items[1].Spec.Title != "Third" {
		t.Fatalf("expected Second & Third to survive while queued, got %+v", items)
	}
	if items[0].Elapsed != 0 || items[1].Elapsed != 0 {
		t.Fatalf("queued toasts ticked while hidden: elapsed=%v, %v", items[0].Elapsed, items[1].Elapsed)
	}
	tv.MustFindByTestID(t, "toast-Second")
}
