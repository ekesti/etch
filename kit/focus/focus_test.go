package focus_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestRovingControllerArrowsLoopSkipDisabledAndTabIndex(t *testing.T) {
	t.Parallel()
	items := []string{"Alpha", "Beta", "Gamma", "Delta"}
	disabled := []bool{false, true, false, false}
	var refs [4]*ui.Ref
	var roving *focus.RovingController

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(300), ui.Px(40)).Body(func() {
			roving = focus.UseRovingController(c, focus.RovingOpts{
				Orientation: focus.Horizontal,
				Loop:        true,
			}, 0)
			roving.Begin(len(items))
			for i := range items {
				idx := i
				ui.Key(c, idx, func() {
					ref := ui.Use[ui.Ref](c)
					ui.Box(c).Ref(ref).Size(ui.Px(60), ui.Px(36)).
						Focusable().
						Disabled(disabled[i]).
						TabIndex(roving.TabIndex(c, idx)).
						OnKeyDown(func(ev *ui.InputEvent) {
							roving.HandleKey(c, idx, ev)
						})
					refs[i] = ref
					roving.Register(i, ref, disabled[i])
				})
			}
		})
	}, uitest.TestRootOpts{Width: 320, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	refs[0].Focus()
	if !refs[0].IsFocused(nil) {
		t.Fatal("item 0 did not receive initial focus")
	}

	// ArrowRight from 0 skips disabled index 1 -> focuses index 2.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !refs[2].IsFocused(nil) || roving.ActiveIndex() != 2 {
		t.Fatalf("expected focus on index 2 after skipping disabled, active=%d focused=%v",
			roving.ActiveIndex(), refs[2].IsFocused(nil))
	}

	// End -> index 3; ArrowRight wraps -> index 0.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.StepFrame(16 * time.Millisecond)
	if !refs[3].IsFocused(nil) {
		t.Fatal("End did not focus index 3")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !refs[0].IsFocused(nil) {
		t.Fatal("Loop ArrowRight from last did not wrap to index 0")
	}

	// ArrowLeft from 0 wraps backwards -> index 3.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if !refs[3].IsFocused(nil) {
		t.Fatal("Loop ArrowLeft from 0 did not wrap to index 3")
	}
}

func TestTypeaheadPrefixAndRepeatedCharCycle(t *testing.T) {
	t.Parallel()
	items := []string{"Apple", "Apricot", "Banana", "Blueberry", "Cherry"}
	disabled := []bool{false, false, true, false, false}
	var ta focus.Typeahead
	got := -1

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(200), ui.Px(40)).Focusable().
			OnKeyDown(func(ev *ui.InputEvent) {
				if idx, ok := ta.MatchKey(ev, len(items), got,
					func(i int) string { return items[i] },
					func(i int) bool { return disabled[i] },
				); ok {
					got = idx
					ev.StopPropagation()
				}
			})
	}, uitest.TestRootOpts{Width: 220, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	keyRoot, _ := tv.Root().FocusedKey()
	_ = keyRoot
	// Click to focus root box.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 20, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 20, Y: 20})
	tv.StepFrame(16 * time.Millisecond)

	// "ap" -> Apple (0), wait, type 'a' then 'p'+'r' -> Apricot (1).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Timestamp: 100 * time.Millisecond})
	if got != 0 {
		t.Fatalf("after 'a' got=%d, want 0 (Apple)", got)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyP, Timestamp: 150 * time.Millisecond})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyR, Timestamp: 200 * time.Millisecond})
	if got != 1 {
		t.Fatalf("after 'apr' got=%d, want 1 (Apricot)", got)
	}

	// After ResetDelay (>500ms), typing 'b' skips disabled Banana (2) -> Blueberry (3).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyB, Timestamp: 900 * time.Millisecond})
	if got != 3 {
		t.Fatalf("after reset+'b' got=%d, want 3 (Blueberry)", got)
	}

	// Repeated 'a' cycles Apple (0) -> Apricot (1).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Timestamp: 1600 * time.Millisecond})
	if got != 0 {
		t.Fatalf("first 'a' got=%d, want 0", got)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyA, Timestamp: 1700 * time.Millisecond})
	if got != 1 {
		t.Fatalf("second 'a' got=%d, want 1", got)
	}
}

func TestSelectionModelSingleMultipleRangeAndReactivity(t *testing.T) {
	t.Parallel()
	items := []string{"one", "two", "three", "four"}
	sel := focus.NewSelectionModel(focus.SelectionMultiple, "two")
	var changes [][]string
	sel.SetOnChange(func(cur []string) { changes = append(changes, cur) })

	// Reactive rebuild count check inside Scope.
	scopeBuilds := 0
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Scope(c, func(c *ui.Ctx) {
			scopeBuilds++
			_ = sel.Version(c)
		})
	}, uitest.TestRootOpts{Width: 100, Height: 40, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if !sel.IsSelected("two") || sel.Count() != 1 {
		t.Fatalf("initial selection = %v", sel.Items())
	}

	// Shift+Click "four" -> selects range [two, three, four]
	sel.HandleClick(items, "four", input.ModShift, nil)
	if !slices.Equal(sel.Items(), []string{"two", "three", "four"}) {
		t.Fatalf("Shift+Click range = %v", sel.Items())
	}

	// Ctrl+Click "three" -> removes "three"
	sel.HandleClick(items, "three", input.ModCtrl, nil)
	if !slices.Equal(sel.Items(), []string{"two", "four"}) {
		t.Fatalf("Ctrl+Click toggle = %v", sel.Items())
	}

	tv.StepFrame(16 * time.Millisecond)
	if scopeBuilds < 2 {
		t.Fatalf("expected reactive Version subscription rebuild, builds=%d", scopeBuilds)
	}

	sel.SelectAll(items, func(s string) bool { return s == "two" })
	if !slices.Equal(sel.Items(), []string{"one", "three", "four"}) {
		t.Fatalf("SelectAll with disabled = %v", sel.Items())
	}

	sel.SetMode(focus.SelectionSingle)
	if !slices.Equal(sel.Items(), []string{"one"}) {
		t.Fatalf("SetMode(Single) = %v, want [one]", sel.Items())
	}
	if len(changes) == 0 {
		t.Fatal("expected OnChange callbacks")
	}
}

func TestHoverDelayGroupWarmupAndCooldown(t *testing.T) {
	t.Parallel()
	grp := focus.NewHoverDelayGroup(focus.HoverDelayOpts{
		OpenDelay:  400 * time.Millisecond,
		CloseDelay: 50 * time.Millisecond,
		SkipDelay:  300 * time.Millisecond,
	})
	id1 := grp.AllocID()
	id2 := grp.AllocID()
	if grp.EffectiveOpenDelay(100*time.Millisecond) != 400*time.Millisecond {
		t.Fatal("cold group must wait OpenDelay")
	}
	grp.Activate(id1)
	if !grp.IsWarm(200*time.Millisecond) || grp.EffectiveOpenDelay(200*time.Millisecond) != 0 {
		t.Fatal("open group must be warm with 0 EffectiveOpenDelay")
	}
	grp.Deactivate(id1, 500*time.Millisecond)
	if grp.EffectiveOpenDelay(650*time.Millisecond) != 0 {
		t.Fatal("within SkipDelay cooldown must have 0 EffectiveOpenDelay")
	}
	grp.Activate(id2)
	if grp.ActiveID(nil) != id2 {
		t.Fatalf("ActiveID = %d, want %d", grp.ActiveID(nil), id2)
	}
	grp.Deactivate(id2, 700*time.Millisecond)
	if grp.EffectiveOpenDelay(1100*time.Millisecond) != 400*time.Millisecond {
		t.Fatal("after SkipDelay expires must reset to full OpenDelay")
	}
}

func TestSelectionModelDenseIntRangeZeroAlloc(t *testing.T) {
	sel := focus.NewSelectionModel[int](focus.SelectionMultiple)

	allocs := testing.AllocsPerRun(5, func() {
		if !sel.SelectRange(nil, 0, 999_999) {
			t.Fatal("SelectRange(nil, 0, 999_999) returned false")
		}
	})
	if allocs > 1 {
		t.Fatalf("expected O(1) dense SelectRange allocations, got %.1f allocs/run", allocs)
	}
	if sel.Count() != 1_000_000 {
		t.Fatalf("Count = %d, want 1000000", sel.Count())
	}
	if !sel.IsSelected(0) || !sel.IsSelected(500_000) || !sel.IsSelected(999_999) || sel.IsSelected(1_000_000) {
		t.Fatalf("unexpected IsSelected state across 1M range")
	}
	if first, ok := sel.First(); !ok || first != 0 {
		t.Fatalf("First = (%d,%v), want (0,true)", first, ok)
	}

	sel.Toggle(500_000)
	if sel.Count() != 999_999 || sel.IsSelected(500_000) {
		t.Fatalf("after Toggle(500000): Count=%d IsSelected=%v", sel.Count(), sel.IsSelected(500_000))
	}
	sel.Toggle(500_000)
	if sel.Count() != 1_000_000 || !sel.IsSelected(500_000) {
		t.Fatalf("after second Toggle(500000): Count=%d IsSelected=%v", sel.Count(), sel.IsSelected(500_000))
	}

	sel.Clear()
	if sel.Count() != 0 || sel.IsSelected(0) {
		t.Fatalf("after Clear: Count=%d IsSelected(0)=%v", sel.Count(), sel.IsSelected(0))
	}
}

func TestRovingControllerFocusItemOptsQuietAndVisible(t *testing.T) {
	t.Parallel()
	var refs [3]*ui.Ref
	var roving *focus.RovingController

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(240), ui.Px(40)).Body(func() {
			roving = focus.UseRovingController(c, focus.RovingOpts{
				Orientation: focus.Horizontal,
				Loop:        true,
			}, 0)
			roving.Begin(len(refs))
			for i := range refs {
				idx := i
				ui.Key(c, idx, func() {
					ref := ui.Use[ui.Ref](c)
					ui.Box(c).Ref(ref).Size(ui.Px(60), ui.Px(32)).
						Focusable().
						TabIndex(roving.TabIndex(c, idx)).
						OnKeyDown(func(ev *ui.InputEvent) {
							roving.HandleKey(c, idx, ev)
						})
					refs[idx] = ref
					roving.Register(idx, ref, false)
				})
			}
		})
	}, uitest.TestRootOpts{Width: 260, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if !roving.FocusItem(1, ui.FocusOpts{Quiet: true, PreventScroll: true}) {
		t.Fatal("FocusItem(1, Quiet) returned false")
	}
	tv.StepFrame(16 * time.Millisecond)
	if roving.ActiveIndex() != 1 || !refs[1].IsFocused(nil) || refs[1].IsFocusVisible(nil) {
		t.Fatalf("quiet FocusItem(1): active=%d focused=%v visible=%v, want 1/true/false",
			roving.ActiveIndex(), refs[1].IsFocused(nil), refs[1].IsFocusVisible(nil))
	}

	if !roving.FocusItem(2) {
		t.Fatal("FocusItem(2) returned false")
	}
	tv.StepFrame(16 * time.Millisecond)
	if roving.ActiveIndex() != 2 || !refs[2].IsFocused(nil) || !refs[2].IsFocusVisible(nil) {
		t.Fatalf("default FocusItem(2): active=%d focused=%v visible=%v, want 2/true/true",
			roving.ActiveIndex(), refs[2].IsFocused(nil), refs[2].IsFocusVisible(nil))
	}

	// Quiet focus on the already-focused item clears FocusVisible while keeping focus.
	if !roving.FocusItem(2, ui.FocusOpts{Quiet: true, PreventScroll: true}) {
		t.Fatal("quiet FocusItem(2) returned false")
	}
	tv.StepFrame(16 * time.Millisecond)
	if !refs[2].IsFocused(nil) || refs[2].IsFocusVisible(nil) {
		t.Fatalf("quiet re-focus(2): focused=%v visible=%v, want true/false",
			refs[2].IsFocused(nil), refs[2].IsFocusVisible(nil))
	}

	// Keyboard HandleKey restores FocusVisible=true.
	tv.PressKey(input.KeyLeft)
	if roving.ActiveIndex() != 1 || !refs[1].IsFocused(nil) || !refs[1].IsFocusVisible(nil) {
		t.Fatalf("HandleKey ArrowLeft: active=%d focused=%v visible=%v, want 1/true/true",
			roving.ActiveIndex(), refs[1].IsFocused(nil), refs[1].IsFocusVisible(nil))
	}
	tv.AssertNoDevWarnings(t)
}
