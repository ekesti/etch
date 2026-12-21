package main

import (
	"testing"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui/uitest"
)

func TestTodoAddToggleFilterDeleteAndClear(t *testing.T) {
	tv, err := uitest.NewTestRoot(Root, uitest.TestRootOpts{
		Backend: uitest.BackendSoftware,
		Width:   520,
		Height:  600,
		Scale:   1,
	})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	t.Cleanup(tv.Close)

	tv.StepFrame(0)
	if got := tv.MustFindByTestID(t, "items-left").Text; got != "2 items left" {
		t.Fatalf("initial items-left = %q, want %q", got, "2 items left")
	}
	if got := tv.MustFindByTestID(t, "todo-summary").Text; got != "2 active · 1 done" {
		t.Fatalf("initial summary = %q, want %q", got, "2 active · 1 done")
	}
	r1 := tv.MustFindByTestID(t, "todo-row-1")
	r2 := tv.MustFindByTestID(t, "todo-row-2")
	if r2.Bounds.Y < r1.Bounds.Y+r1.Bounds.H {
		t.Fatalf("todo-row-2 (%v) overlaps todo-row-1 (%v)", r2.Bounds, r1.Bounds)
	}
	tv.AssertAuditRebuildParity(t, 0)

	// Add inline via Enter key submit.
	tv.TypeInto(t, "todo-input", "Ship Etch examples")
	tv.PressKey(input.KeyEnter)
	tv.Settle()

	if got := tv.TextInputState().Text; got != "" {
		t.Fatalf("draft after submit = %q, want empty", got)
	}
	if got := tv.MustFindByTestID(t, "items-left").Text; got != "3 items left" {
		t.Fatalf("items-left after add = %q, want %q", got, "3 items left")
	}
	if got := tv.MustFindByTestID(t, "todo-summary").Text; got != "3 active · 1 done" {
		t.Fatalf("summary after add = %q, want %q", got, "3 active · 1 done")
	}
	if got := tv.MustFindByTestID(t, "todo-title-4").Text; got != "Ship Etch examples" {
		t.Fatalf("new item title = %q, want %q", got, "Ship Etch examples")
	}

	// Toggle new item complete.
	tv.ClickTestID(t, "toggle-4")
	tv.Settle()
	if got := tv.MustFindByTestID(t, "items-left").Text; got != "2 items left" {
		t.Fatalf("items-left after toggle = %q, want %q", got, "2 items left")
	}
	if got := tv.MustFindByTestID(t, "todo-summary").Text; got != "2 active · 2 done" {
		t.Fatalf("summary after toggle = %q, want %q", got, "2 active · 2 done")
	}

	// Filter: Active should hide completed items (1 and 4).
	tv.ClickTestID(t, "filter-active")
	tv.Settle()
	if _, ok := tv.FindByTestID("todo-row-1"); ok {
		t.Fatal("expected completed row 1 to be hidden in Active filter")
	}
	if _, ok := tv.FindByTestID("todo-row-2"); !ok {
		t.Fatal("expected active row 2 to be visible in Active filter")
	}

	// Filter: Done should show only completed items (1 and 4).
	tv.ClickTestID(t, "filter-done")
	tv.Settle()
	if _, ok := tv.FindByTestID("todo-row-2"); ok {
		t.Fatal("expected active row 2 to be hidden in Done filter")
	}
	if _, ok := tv.FindByTestID("todo-row-4"); !ok {
		t.Fatal("expected completed row 4 to be visible in Done filter")
	}

	// Clear completed -> Done filter should display empty state.
	tv.ClickTestID(t, "clear-completed-btn")
	tv.Settle()
	if _, ok := tv.FindByTestID("empty-state"); !ok {
		t.Fatal("expected empty-state when Done filter has no completed items")
	}

	// Switch back to All and delete item 2.
	tv.ClickTestID(t, "filter-all")
	tv.Settle()
	tv.ClickTestID(t, "delete-2")
	tv.Settle()
	if got := tv.MustFindByTestID(t, "todo-summary").Text; got != "1 active · 0 done" {
		t.Fatalf("summary after delete = %q, want %q", got, "1 active · 0 done")
	}
	if got := tv.MustFindByTestID(t, "items-left").Text; got != "1 item left" {
		t.Fatalf("items-left after delete = %q, want %q", got, "1 item left")
	}

	tv.AssertNoDevWarnings(t)
}

func TestTodoEmptyStateAfterClearingAll(t *testing.T) {
	tv, err := uitest.NewTestRoot(Root, uitest.TestRootOpts{
		Backend: uitest.BackendNoop,
		Width:   480,
		Height:  400,
		Scale:   1,
	})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	t.Cleanup(tv.Close)

	tv.StepFrame(0)
	tv.ClickTestID(t, "toggle-2")
	tv.ClickTestID(t, "toggle-3")
	tv.ClickTestID(t, "clear-completed-btn")
	tv.Settle()

	if _, ok := tv.FindByTestID("empty-state"); !ok {
		t.Fatal("expected empty-state after clearing all tasks")
	}
	if _, ok := tv.FindByText("No tasks yet — add one above."); !ok {
		t.Fatal("expected All-filter empty message")
	}
	if got := tv.MustFindByTestID(t, "items-left").Text; got != "0 items left" {
		t.Fatalf("items-left = %q, want %q", got, "0 items left")
	}
	tv.AssertNoDevWarnings(t)
}
