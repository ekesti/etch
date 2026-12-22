package control_test

import (
	"strconv"
	"testing"
	"time"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func utcDate(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func TestCalendarNormalizeAndMonthGridMath(t *testing.T) {
	t.Parallel()

	// Zero values remain zero.
	if !control.NormalizeDate(time.Time{}).IsZero() {
		t.Fatal("NormalizeDate(zero) must be zero")
	}
	if !control.NormalizeMonth(time.Time{}).IsZero() {
		t.Fatal("NormalizeMonth(zero) must be zero")
	}

	// Non-UTC location with time-of-day normalizes to midnight UTC preserving Y/M/D.
	loc := time.FixedZone("UTC+9", 9*3600)
	src := time.Date(2026, time.April, 15, 23, 59, 59, 123, loc)
	if got, want := control.NormalizeDate(src), utcDate(2026, time.April, 15); !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("NormalizeDate = %v (%v), want %v (UTC)", got, got.Location(), want)
	}
	if got, want := control.NormalizeMonth(src), utcDate(2026, time.April, 1); !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("NormalizeMonth = %v (%v), want %v (UTC)", got, got.Location(), want)
	}

	cases := []struct {
		name      string
		month     time.Time
		weekStart time.Weekday
		wantFirst time.Time
		checkDate time.Time
		checkRow  int
		checkCol  int
	}{
		{
			name:      "leap_feb_2024_sun",
			month:     utcDate(2024, time.February, 1),
			weekStart: time.Sunday,
			wantFirst: utcDate(2024, time.January, 28),
			checkDate: utcDate(2024, time.February, 29),
			checkRow:  4,
			checkCol:  4,
		},
		{
			name:      "leap_feb_2024_mon",
			month:     utcDate(2024, time.February, 1),
			weekStart: time.Monday,
			wantFirst: utcDate(2024, time.January, 29),
			checkDate: utcDate(2024, time.February, 29),
			checkRow:  4,
			checkCol:  3,
		},
		{
			name:      "nonleap_feb_2026_sun",
			month:     utcDate(2026, time.February, 1),
			weekStart: time.Sunday,
			wantFirst: utcDate(2026, time.February, 1),
			checkDate: utcDate(2026, time.February, 28),
			checkRow:  3,
			checkCol:  6,
		},
		{
			name:      "nonleap_feb_2026_mon",
			month:     utcDate(2026, time.February, 1),
			weekStart: time.Monday,
			wantFirst: utcDate(2026, time.January, 26),
			checkDate: utcDate(2026, time.February, 28),
			checkRow:  4,
			checkCol:  5,
		},
		{
			name:      "30day_apr_2026_sun",
			month:     utcDate(2026, time.April, 1),
			weekStart: time.Sunday,
			wantFirst: utcDate(2026, time.March, 29),
			checkDate: utcDate(2026, time.April, 30),
			checkRow:  4,
			checkCol:  4,
		},
		{
			name:      "31day_may_2026_mon",
			month:     utcDate(2026, time.May, 1),
			weekStart: time.Monday,
			wantFirst: utcDate(2026, time.April, 27),
			checkDate: utcDate(2026, time.May, 31),
			checkRow:  4,
			checkCol:  6,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := control.MonthGrid(tc.month, tc.weekStart)
			if !g[0][0].Equal(tc.wantFirst) {
				t.Fatalf("grid[0][0] = %v, want %v", g[0][0], tc.wantFirst)
			}
			if g[0][0].Weekday() != tc.weekStart {
				t.Fatalf("grid[0][0].Weekday() = %v, want %v", g[0][0].Weekday(), tc.weekStart)
			}
			if !g[tc.checkRow][tc.checkCol].Equal(tc.checkDate) {
				t.Fatalf("grid[%d][%d] = %v, want %v", tc.checkRow, tc.checkCol, g[tc.checkRow][tc.checkCol], tc.checkDate)
			}
			// Verify strictly consecutive days across all 42 cells.
			for r := range 6 {
				for col := range 7 {
					want := tc.wantFirst.AddDate(0, 0, r*7+col)
					if !g[r][col].Equal(want) {
						t.Fatalf("grid[%d][%d] = %v, want %v", r, col, g[r][col], want)
					}
				}
			}
		})
	}
}

func TestCalendarKeyboardNavigation(t *testing.T) {
	t.Parallel()

	month := ui.NewState(utcDate(2024, time.January, 1))
	focused := ui.NewState(utcDate(2024, time.January, 31))
	selected := ui.NewState(time.Time{})
	cellRefs := map[string]*ui.Ref{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Calendar(c, control.CalendarOpts{
			Month:       month,
			FocusedDate: focused,
			Selected:    selected,
			Today:       utcDate(2024, time.January, 15),
			WeekStart:   time.Monday,
			RenderCell: func(c *ui.Ctx, h ui.Node, st control.CalendarCellState) {
				key := st.Date.Format("2006-01-02")
				r, ok := cellRefs[key]
				if !ok {
					r = &ui.Ref{}
					cellRefs[key] = r
				}
				h.Ref(r).Size(ui.Px(28), ui.Px(24)).Body(func() {
					ui.Text(c, strconv.Itoa(st.Date.Day()), ui.TextStyle{})
				})
			},
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Focus Jan 31, 2024.
	cellRefs["2024-01-31"].Focus()
	tv.StepFrame(0)

	press := func(key input.Key, mods input.Modifiers, wantFocus, wantMonth string) {
		t.Helper()
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: key, Mods: mods})
		tv.StepFrame(16 * time.Millisecond)
		if got := focused.Peek().Format("2006-01-02"); got != wantFocus {
			t.Fatalf("after %v (mods=%v): focused = %s, want %s", key, mods, got, wantFocus)
		}
		if got := month.Peek().Format("2006-01-02"); got != wantMonth {
			t.Fatalf("after %v (mods=%v): month = %s, want %s", key, mods, got, wantMonth)
		}
	}

	// PageDown from Jan 31, 2024 clamps to leap Feb 29, 2024.
	press(input.KeyPageDown, 0, "2024-02-29", "2024-02-01")
	// Shift+PageDown from Feb 29, 2024 clamps to non-leap Feb 28, 2025.
	press(input.KeyPageDown, input.ModShift, "2025-02-28", "2025-02-01")
	// Shift+PageUp back 1 year -> Feb 28, 2024.
	press(input.KeyPageUp, input.ModShift, "2024-02-28", "2024-02-01")
	// PageUp back 1 month -> Jan 28, 2024.
	press(input.KeyPageUp, 0, "2024-01-28", "2024-01-01")
	// Home with Monday weekStart: Sun Jan 28 -> Mon Jan 22.
	press(input.KeyHome, 0, "2024-01-22", "2024-01-01")
	// End with Monday weekStart: Mon Jan 22 -> Sun Jan 28.
	press(input.KeyEnd, 0, "2024-01-28", "2024-01-01")
	// ArrowUp (-7 days): Jan 21.
	press(input.KeyUp, 0, "2024-01-21", "2024-01-01")
	// ArrowDown (+7 days): Jan 28.
	press(input.KeyDown, 0, "2024-01-28", "2024-01-01")
	// ArrowLeft (-1 day): Jan 27.
	press(input.KeyLeft, 0, "2024-01-27", "2024-01-01")
	// ArrowRight (+1 day): Jan 28.
	press(input.KeyRight, 0, "2024-01-28", "2024-01-01")
	// Cross month via ArrowRight: Jan 29, 30, 31, then Feb 1.
	press(input.KeyRight, 0, "2024-01-29", "2024-01-01")
	press(input.KeyRight, 0, "2024-01-30", "2024-01-01")
	press(input.KeyRight, 0, "2024-01-31", "2024-01-01")
	press(input.KeyRight, 0, "2024-02-01", "2024-02-01")

	// Plain Enter selects Feb 1, 2024.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if got := selected.Peek().Format("2006-01-02"); got != "2024-02-01" {
		t.Fatalf("after Enter selected = %s, want 2024-02-01", got)
	}

	// ArrowRight -> Feb 2, plain Space selects Feb 2.
	press(input.KeyRight, 0, "2024-02-02", "2024-02-01")
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv.StepFrame(16 * time.Millisecond)
	if got := selected.Peek().Format("2006-01-02"); got != "2024-02-02" {
		t.Fatalf("after Space selected = %s, want 2024-02-02", got)
	}

	tv.AssertNoDevWarnings(t)
}

func TestCalendarMinMaxAndIsDisabled(t *testing.T) {
	t.Parallel()

	selected := ui.NewState(time.Time{})
	var calls int
	cellRefs := map[string]*ui.Ref{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Calendar(c, control.CalendarOpts{
			DefaultMonth: utcDate(2026, time.April, 1),
			Today:        utcDate(2026, time.April, 10),
			MinDate:      utcDate(2026, time.April, 5),
			MaxDate:      utcDate(2026, time.April, 20),
			IsDisabled:   func(d time.Time) bool { return d.Day() == 12 },
			Selected:     selected,
			OnSelect:     func(time.Time) { calls++ },
			RenderCell: func(c *ui.Ctx, h ui.Node, st control.CalendarCellState) {
				key := st.Date.Format("2006-01-02")
				r, ok := cellRefs[key]
				if !ok {
					r = &ui.Ref{}
					cellRefs[key] = r
				}
				h.Ref(r).Size(ui.Px(28), ui.Px(24)).Body(func() {
					ui.Text(c, strconv.Itoa(st.Date.Day()), ui.TextStyle{})
				})
			},
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify AX AccessDisabled flags for below min, IsDisabled, and above max.
	tree, _ := tv.Harness().AccessTree()
	disabledLabels := map[string]bool{}
	for _, n := range tree.Nodes {
		if n.Role == input.RoleCell && n.States&input.AccessDisabled != 0 {
			disabledLabels[n.Label] = true
		}
	}
	for _, want := range []time.Time{
		utcDate(2026, time.April, 4),
		utcDate(2026, time.April, 12),
		utcDate(2026, time.April, 21),
	} {
		lbl := want.Format("Monday, January 2, 2006")
		if !disabledLabels[lbl] {
			t.Fatalf("expected %s to have AccessDisabled", lbl)
		}
	}

	// Attempt to select disabled dates via Enter & click -> blocked.
	for _, d := range []string{"2026-04-04", "2026-04-12", "2026-04-21"} {
		cellRefs[d].Focus()
		tv.StepFrame(0)
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
		tv.StepFrame(0)
		if b, ok := cellRefs[d].Bounds(); ok {
			cx, cy := b.X+b.W/2, b.Y+b.H/2
			tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: cx, Y: cy, Button: 0, Clicks: 1})
			tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: cx, Y: cy, Button: 0})
			tv.StepFrame(0)
		}
	}
	if calls != 0 || !selected.Peek().IsZero() {
		t.Fatalf("disabled dates must not select: calls=%d selected=%v", calls, selected.Peek())
	}

	// Enabled date selects cleanly.
	cellRefs["2026-04-15"].Focus()
	tv.StepFrame(0)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(0)
	if calls != 1 || selected.Peek().Format("2006-01-02") != "2026-04-15" {
		t.Fatalf("enabled date failed: calls=%d selected=%v", calls, selected.Peek())
	}

	tv.AssertNoDevWarnings(t)
}

func TestCalendarRangeSelectionAndNormalization(t *testing.T) {
	t.Parallel()

	rng := ui.NewState(control.DateRange{})
	var events []control.DateRange
	cellRefs := map[string]*ui.Ref{}
	cellStates := map[string]control.CalendarCellState{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Calendar(c, control.CalendarOpts{
			Mode:          control.CalendarRange,
			DefaultMonth:  utcDate(2026, time.April, 1),
			Today:         utcDate(2026, time.April, 10),
			Range:         rng,
			OnRangeSelect: func(r control.DateRange) { events = append(events, r) },
			RenderCell: func(c *ui.Ctx, h ui.Node, st control.CalendarCellState) {
				key := st.Date.Format("2006-01-02")
				cellStates[key] = st
				r, ok := cellRefs[key]
				if !ok {
					r = &ui.Ref{}
					cellRefs[key] = r
				}
				h.Ref(r).Size(ui.Px(28), ui.Px(24)).Body(func() {
					ui.Text(c, strconv.Itoa(st.Date.Day()), ui.TextStyle{})
				})
			},
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	selectKey := func(d string) {
		t.Helper()
		cellRefs[d].Focus()
		tv.StepFrame(0)
		tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
		tv.StepFrame(16 * time.Millisecond)
	}

	// Select Apr 18 first, then Apr 12 (end < start) -> must normalize to [Apr 12, Apr 18].
	selectKey("2026-04-18")
	if got := rng.Peek(); got.Start.Format("2006-01-02") != "2026-04-18" || !got.End.IsZero() {
		t.Fatalf("first click range = %+v, want Start=2026-04-18 End=zero", got)
	}
	selectKey("2026-04-12")
	got := rng.Peek()
	if got.Start.Format("2006-01-02") != "2026-04-12" || got.End.Format("2006-01-02") != "2026-04-18" {
		t.Fatalf("normalized range = %+v, want [2026-04-12, 2026-04-18]", got)
	}

	if !cellStates["2026-04-12"].RangeStart || !cellStates["2026-04-12"].Selected || !cellStates["2026-04-12"].InRange {
		t.Fatalf("expected Apr 12 RangeStart+Selected+InRange: %+v", cellStates["2026-04-12"])
	}
	if !cellStates["2026-04-15"].InRange || cellStates["2026-04-15"].Selected {
		t.Fatalf("expected Apr 15 InRange only: %+v", cellStates["2026-04-15"])
	}
	if !cellStates["2026-04-18"].RangeEnd || !cellStates["2026-04-18"].Selected || !cellStates["2026-04-18"].InRange {
		t.Fatalf("expected Apr 18 RangeEnd+Selected+InRange: %+v", cellStates["2026-04-18"])
	}
	if !cellStates["2026-03-31"].OutsideMonth {
		t.Fatalf("expected Mar 31 OutsideMonth=true")
	}
	if !cellStates["2026-04-10"].Today {
		t.Fatalf("expected Apr 10 Today=true")
	}

	// Clicking a third date starts a fresh range.
	selectKey("2026-04-22")
	if got := rng.Peek(); got.Start.Format("2006-01-02") != "2026-04-22" || !got.End.IsZero() {
		t.Fatalf("third click range = %+v, want fresh Start=2026-04-22 End=zero", got)
	}
	// Clicking same day twice completes a 1-day range.
	selectKey("2026-04-22")
	if got := rng.Peek(); got.Start.Format("2006-01-02") != "2026-04-22" || got.End.Format("2006-01-02") != "2026-04-22" {
		t.Fatalf("same-day range = %+v, want [2026-04-22, 2026-04-22]", got)
	}
	if len(events) != 4 {
		t.Fatalf("OnRangeSelect calls = %d, want 4", len(events))
	}

	tv.AssertNoDevWarnings(t)
}

func TestCalendarARIAGridSemantics(t *testing.T) {
	t.Parallel()

	selected := ui.NewState(utcDate(2026, time.April, 15))
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Calendar(c, control.CalendarOpts{
			DefaultMonth: utcDate(2026, time.April, 1),
			Today:        utcDate(2026, time.April, 10),
			WeekStart:    time.Monday,
			Label:        "Booking calendar",
			Selected:     selected,
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	tree, _ := tv.Harness().AccessTree()
	var grid *uitest.AccessNode
	var rows, colHeaders, cells int
	var firstColHeader string
	var foundSelected, foundToday bool
	for i := range tree.Nodes {
		n := &tree.Nodes[i]
		switch n.Role {
		case input.RoleGrid:
			grid = n
		case input.RoleRow:
			rows++
		case input.RoleColumnHeader:
			if colHeaders == 0 {
				firstColHeader = n.Label
			}
			colHeaders++
		case input.RoleCell:
			cells++
			if n.States&input.AccessSelected != 0 && n.Label == "Wednesday, April 15, 2026" {
				foundSelected = true
			}
			if n.Current == input.CurrentDate && n.Label == "Friday, April 10, 2026" {
				foundToday = true
			}
		}
	}
	if grid == nil || grid.Label != "Booking calendar" || grid.RowCount != 7 || grid.ColCount != 7 {
		t.Fatalf("unexpected RoleGrid node: %+v", grid)
	}
	if rows != 7 || colHeaders != 7 || cells != 42 {
		t.Fatalf("rows=%d colHeaders=%d cells=%d, want 7/7/42", rows, colHeaders, cells)
	}
	if firstColHeader != "Monday" {
		t.Fatalf("firstColHeader = %q, want Monday", firstColHeader)
	}
	if !foundSelected || !foundToday {
		t.Fatalf("foundSelected=%v foundToday=%v, want true/true", foundSelected, foundToday)
	}

	tv.AssertNoDevWarnings(t)
}

func TestCalendarIgnoresModifiedActivateKeys(t *testing.T) {
	t.Parallel()
	shortcutMods := []struct {
		name string
		mod  input.Modifiers
	}{
		{name: "ModPrimary", mod: input.ModPrimary},
		{name: "ModCtrl", mod: input.ModCtrl},
		{name: "ModSuper", mod: input.ModSuper},
		{name: "ModAlt", mod: input.ModAlt},
	}

	for _, sm := range shortcutMods {
		for _, key := range []input.Key{input.KeyEnter, input.KeySpace} {
			selected := 0
			shortcutHits := 0
			targetRef := &ui.Ref{}
			tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
				ui.OnWindowShortcut(c, key, sm.mod, func() { shortcutHits++ })
				control.Calendar(c, control.CalendarOpts{
					DefaultMonth: utcDate(2026, time.April, 1),
					Today:        utcDate(2026, time.April, 10),
					OnSelect:     func(time.Time) { selected++ },
					RenderCell: func(c *ui.Ctx, h ui.Node, st control.CalendarCellState) {
						if st.Today {
							h.Ref(targetRef)
						}
						h.Size(ui.Px(24), ui.Px(20)).Body(func() {
							ui.Text(c, strconv.Itoa(st.Date.Day()), ui.TextStyle{})
						})
					},
				})
			}, uitest.TestRootOpts{Width: 280, Height: 220, Scale: 1, Backend: "software"})
			if err != nil {
				t.Fatalf("NewTestView: %v", err)
			}
			tv.StepFrame(0)
			targetRef.Focus()
			tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: key, Mods: sm.mod})
			tv.StepFrame(0)
			tv.Close()

			if selected != 0 {
				t.Fatalf("%s+%v selected calendar cell (%d times), want 0", sm.name, key, selected)
			}
			if shortcutHits != 1 {
				t.Fatalf("%s+%v shortcutHits = %d, want 1", sm.name, key, shortcutHits)
			}
		}
	}
}

func TestCalendarOutsideMonthPointerClickQuietFocusAndPreserveFocus(t *testing.T) {
	t.Parallel()

	// 1. Normal calendar: clicking an outside-month date switches month and keeps quiet focus.
	month := ui.NewState(utcDate(2026, time.April, 1))
	selected := ui.NewState(time.Time{})
	cellRefs := map[string]*ui.Ref{}

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		control.Calendar(c, control.CalendarOpts{
			Month:     month,
			Selected:  selected,
			Today:     utcDate(2026, time.April, 10),
			WeekStart: time.Sunday,
			RenderCell: func(c *ui.Ctx, h ui.Node, st control.CalendarCellState) {
				key := st.Date.Format("2006-01-02")
				r, ok := cellRefs[key]
				if !ok {
					r = &ui.Ref{}
					cellRefs[key] = r
				}
				h.Ref(r).Size(ui.Px(28), ui.Px(24)).Body(func() {
					ui.Text(c, strconv.Itoa(st.Date.Day()), ui.TextStyle{})
				})
			},
		})
	}, uitest.TestRootOpts{Width: 320, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	b, ok := cellRefs["2026-03-31"].Bounds()
	if !ok {
		t.Fatal("missing bounds for outside-month date 2026-03-31")
	}
	tv.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	if got := month.Peek().Format("2006-01-02"); got != "2026-03-01" {
		t.Fatalf("month after clicking 2026-03-31 = %s, want 2026-03-01", got)
	}
	if !cellRefs["2026-03-31"].IsFocused(nil) || cellRefs["2026-03-31"].IsFocusVisible(nil) {
		t.Fatalf("outside-month click focus: focused=%v visible=%v, want true/false",
			cellRefs["2026-03-31"].IsFocused(nil), cellRefs["2026-03-31"].IsFocusVisible(nil))
	}

	// Keyboard ArrowRight from 2026-03-31 switches back to April 1 with visible keyboard focus.
	tv.PressKey(input.KeyRight)
	if got := month.Peek().Format("2006-01-02"); got != "2026-04-01" {
		t.Fatalf("month after ArrowRight = %s, want 2026-04-01", got)
	}
	if !cellRefs["2026-04-01"].IsFocused(nil) || !cellRefs["2026-04-01"].IsFocusVisible(nil) {
		t.Fatalf("keyboard ArrowRight cross-month focus: focused=%v visible=%v, want true/true",
			cellRefs["2026-04-01"].IsFocused(nil), cellRefs["2026-04-01"].IsFocusVisible(nil))
	}
	tv.AssertNoDevWarnings(t)

	// 2. PreserveFocus calendar cells: clicking an outside-month date does not steal focus.
	month2 := ui.NewState(utcDate(2026, time.April, 1))
	selected2 := ui.NewState(time.Time{})
	var editorRef *ui.Ref
	cellRefs2 := map[string]*ui.Ref{}

	tv2, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Gap(6).Body(func() {
			editorRef = ui.Use[ui.Ref](c)
			ui.Box(c).Ref(editorRef).Focusable().Size(ui.Px(120), ui.Px(24))
			control.Calendar(c, control.CalendarOpts{
				Month:     month2,
				Selected:  selected2,
				Today:     utcDate(2026, time.April, 10),
				WeekStart: time.Sunday,
				RenderCell: func(c *ui.Ctx, h ui.Node, st control.CalendarCellState) {
					key := st.Date.Format("2006-01-02")
					r, ok := cellRefs2[key]
					if !ok {
						r = &ui.Ref{}
						cellRefs2[key] = r
					}
					h.Ref(r).PreserveFocus().Size(ui.Px(28), ui.Px(24)).Body(func() {
						ui.Text(c, strconv.Itoa(st.Date.Day()), ui.TextStyle{})
					})
				},
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 300, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot #2: %v", err)
	}
	defer tv2.Close()
	tv2.StepFrame(0)

	editorRef.Focus()
	tv2.StepFrame(16 * time.Millisecond)
	b2, ok := cellRefs2["2026-03-31"].Bounds()
	if !ok {
		t.Fatal("missing bounds for PreserveFocus 2026-03-31")
	}
	tv2.ClickAt(b2.X+b2.W/2, b2.Y+b2.H/2)
	if got := selected2.Peek().Format("2006-01-02"); got != "2026-03-31" {
		t.Fatalf("PreserveFocus calendar selected = %s, want 2026-03-31", got)
	}
	if !editorRef.IsFocused(nil) || cellRefs2["2026-03-31"].IsFocused(nil) {
		t.Fatalf("PreserveFocus outside-month click stole focus: editor=%v cell=%v",
			editorRef.IsFocused(nil), cellRefs2["2026-03-31"].IsFocused(nil))
	}
	tv2.AssertNoDevWarnings(t)
}
