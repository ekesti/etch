package edit

import "testing"

func TestRedoStackBackingArrayClearedOnInvalidation(t *testing.T) {
	t.Parallel()
	b := NewTextBuffer("hello")
	b.Insert(" world")
	b.CommitHistory()
	b.Insert("!")
	if !b.Undo() || !b.Undo() {
		t.Fatal("expected two undos")
	}
	if len(b.redoStack) != 2 {
		t.Fatalf("redoStack len = %d, want 2", len(b.redoStack))
	}

	// New insert invalidates redoStack and must clear backing-array slice refs.
	b.Insert("x")
	full := b.redoStack[:cap(b.redoStack)]
	for i, d := range full {
		if d.oldUnits != nil || d.newUnits != nil {
			t.Fatalf("redoStack backing slot %d retained slice refs: %+v", i, d)
		}
	}

	// Coalesced insert must also clear redoStack backing refs.
	if !b.Undo() || len(b.redoStack) == 0 {
		t.Fatal("expected redo entry before coalesced insert check")
	}
	b.Insert("a")
	if !b.Undo() {
		t.Fatal("expected undo")
	}
	b.Insert("b")
	b.Insert("c")
	full = b.redoStack[:cap(b.redoStack)]
	for i, d := range full {
		if d.oldUnits != nil || d.newUnits != nil {
			t.Fatalf("redoStack backing slot %d retained slice refs after coalescing: %+v", i, d)
		}
	}
}
