package focus_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// KIT-09: HoverDelayGroup.Deactivate for a non-active member must neither
// clobber an active warmup window nor fabricate warmup when nothing was open.
func TestHoverDelayGroupDeactivateIgnoresNonActive(t *testing.T) {
	t.Parallel()
	grp := focus.NewHoverDelayGroup(focus.HoverDelayOpts{
		OpenDelay: 400 * time.Millisecond,
		SkipDelay: 300 * time.Millisecond,
	})
	idA := grp.AllocID()
	idB := grp.AllocID()

	// Deactivating an inactive member must NOT fabricate warmup.
	grp.Deactivate(idB, 100*time.Millisecond)
	if grp.IsWarm(150 * time.Millisecond) {
		t.Fatal("Deactivate on inactive member fabricated warmup")
	}

	// Activate A, then deactivate A at 100ms -> warm through 400ms.
	grp.Activate(idA)
	grp.Deactivate(idA, 100*time.Millisecond)
	if !grp.IsWarm(200 * time.Millisecond) {
		t.Fatal("expected warmup active after active member deactivated")
	}

	// Deactivating inactive B at 0ms must NOT clobber A's warmup window.
	grp.Deactivate(idB, 0)
	if !grp.IsWarm(200 * time.Millisecond) {
		t.Fatal("Deactivate on inactive member clobbered existing warmup")
	}

	// While A is active, deactivating inactive B must NOT clear A's active state.
	grp.Activate(idA)
	grp.Deactivate(idB, 500*time.Millisecond)
	if grp.ActiveID(nil) != idA {
		t.Fatalf("inactive Deactivate cleared activeID: got %d want %d", grp.ActiveID(nil), idA)
	}
}

// KIT-15: IsStrictlyComparable rejects interface types and structs containing
// interface fields while accepting plain comparable value types.
func TestIsStrictlyComparable(t *testing.T) {
	t.Parallel()
	type plainStruct struct {
		ID   int
		Name string
	}
	type ifaceFieldStruct struct {
		ID   int
		Meta any
	}
	if !focus.IsStrictlyComparable[int]() || !focus.IsStrictlyComparable[string]() || !focus.IsStrictlyComparable[plainStruct]() {
		t.Fatal("expected plain comparable types to be strictly comparable")
	}
	if focus.IsStrictlyComparable[any]() {
		t.Fatal("expected any interface to be rejected")
	}
	if focus.IsStrictlyComparable[ifaceFieldStruct]() {
		t.Fatal("expected struct with any field to be rejected")
	}
	if focus.IsStrictlyComparable[[2]any]() {
		t.Fatal("expected array of any to be rejected")
	}
}

// KIT-17: RovingController.HandleKey ignores shortcut modifiers (Ctrl/Super/Alt),
// preserves ModShift, and clamps PageUp/PageDown without wrapping even when Loop=true.
func TestRovingHandleKeyModifiersAndPageClamp(t *testing.T) {
	t.Parallel()
	r := focus.NewRovingController(focus.RovingOpts{
		Orientation: focus.Vertical,
		Loop:        true,
		PageStep:    3,
	}, 0)
	r.Begin(5)
	for i := range 5 {
		r.Register(i, nil, false)
	}

	// Shortcut modifiers must not be consumed.
	for _, mod := range []input.Modifiers{input.ModCtrl, input.ModSuper, input.ModAlt} {
		ev := &ui.InputEvent{Key: input.KeyDown, Mods: mod}
		nxt, moved := r.HandleKey(nil, 1, ev)
		if moved || nxt != 1 {
			t.Fatalf("expected mod %v + KeyDown ignored, got nxt=%d moved=%v", mod, nxt, moved)
		}
	}

	// Shift+Down is allowed (used by multi-select collections).
	shiftEv := &ui.InputEvent{Key: input.KeyDown, Mods: input.ModShift}
	if nxt, moved := r.HandleKey(nil, 1, shiftEv); !moved || nxt != 2 {
		t.Fatalf("expected Shift+Down to move 1->2, got nxt=%d moved=%v", nxt, moved)
	}

	// PageDown from index 3 with step=3 must clamp to 4 (last enabled), NOT wrap around to 1.
	pgDn := &ui.InputEvent{Key: input.KeyPageDown}
	if nxt, moved := r.HandleKey(nil, 3, pgDn); !moved || nxt != 4 {
		t.Fatalf("PageDown from 3 with Loop=true: got nxt=%d moved=%v, want 4/true", nxt, moved)
	}
	// PageDown already at end does not wrap.
	pgDnEnd := &ui.InputEvent{Key: input.KeyPageDown}
	if nxt, moved := r.HandleKey(nil, 4, pgDnEnd); moved || nxt != 4 {
		t.Fatalf("PageDown at end wrapped: got nxt=%d moved=%v, want 4/false", nxt, moved)
	}
	// PageUp from 1 clamps to 0 without wrapping.
	pgUp := &ui.InputEvent{Key: input.KeyPageUp}
	if nxt, moved := r.HandleKey(nil, 1, pgUp); !moved || nxt != 0 {
		t.Fatalf("PageUp from 1 with Loop=true: got nxt=%d moved=%v, want 0/true", nxt, moved)
	}
}

// KIT-20: SelectionModel.SetSelected and SelectAll clear stale range anchors
// when resulting selection is empty and skip version bumps on empty->empty no-ops.
func TestSelectionModelEmptySetSelectedAndSelectAll(t *testing.T) {
	t.Parallel()
	sel := focus.NewSelectionModel[string](focus.SelectionMultiple)
	ordered := []string{"a", "b", "c"}
	changes := 0
	sel.SetOnChange(func([]string) { changes++ })

	// Empty -> empty SetSelected and SelectAll must not bump or fire OnChange.
	sel.SetSelected()
	sel.SelectAll(nil, nil)
	sel.SelectAll(ordered, func(string) bool { return true })
	if changes != 0 {
		t.Fatalf("expected 0 OnChange calls on empty->empty resets, got %d", changes)
	}

	// Select "b" (sets anchor="b"), then empty via SetSelected() -> anchor must clear.
	sel.Select("b")
	sel.SetSelected()
	if changes != 2 {
		t.Fatalf("expected 2 OnChange calls (select + non-empty->empty), got %d", changes)
	}
	// Shift-select "c" after empty reset should select only "c" (not "b".."c").
	sel.SelectFromAnchor(ordered, "c", nil)
	got := sel.Items()
	if len(got) != 1 || got[0] != "c" {
		t.Fatalf("stale anchor survived SetSelected(): got %v, want [c]", got)
	}

	// Empty via SelectAll with all disabled -> anchor must clear too.
	sel.SelectAll(ordered, func(string) bool { return true })
	sel.SelectFromAnchor(ordered, "a", nil)
	got = sel.Items()
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("stale anchor survived SelectAll(all disabled): got %v, want [a]", got)
	}
}

// KIT-23: Typeahead skips unshifted digit/punctuation fallback when ModShift is
// held and ev.Text is empty so Shift+1 doesn't falsely match "1" before TextInput("!") arrives.
func TestTypeaheadShiftedPunctuationIgnoredWithoutText(t *testing.T) {
	t.Parallel()
	var ta focus.Typeahead
	items := []string{"1Password", "!Important", "Beta"}
	labelAt := func(i int) string { return items[i] }

	ev := &ui.InputEvent{
		Key:       input.Key1,
		Mods:      input.ModShift,
		Timestamp: 100 * time.Millisecond,
	}
	if idx, ok := ta.MatchKey(ev, len(items), 0, labelAt, nil); ok || idx != -1 {
		t.Fatalf("Shift+1 with empty Text falsely matched %q (idx=%d)", items[idx], idx)
	}
	// Subsequent TextInput("!") matches "!Important" cleanly (not "1!").
	if idx, ok := ta.MatchText("!", 100*time.Millisecond, len(items), 0, labelAt, nil); !ok || idx != 1 {
		t.Fatalf("TextInput(!) after Shift+1: got idx=%d ok=%v, want 1/true", idx, ok)
	}
	// Shift+B with empty Text still matches "Beta".
	evB := &ui.InputEvent{
		Key:       input.KeyB,
		Mods:      input.ModShift,
		Timestamp: 700 * time.Millisecond,
	}
	if idx, ok := ta.MatchKey(evB, len(items), 0, labelAt, nil); !ok || idx != 2 {
		t.Fatalf("Shift+B failed to match Beta: got idx=%d ok=%v, want 2/true", idx, ok)
	}
}
