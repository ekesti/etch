package control

import (
	"strconv"
	"time"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// CalendarMode selects single-date or date-range selection behavior.
type CalendarMode uint8

const (
	// CalendarSingle selects one date at a time.
	CalendarSingle CalendarMode = iota
	// CalendarRange selects an inclusive Start..End date range.
	CalendarRange
)

// DateRange represents an inclusive calendar date range. Zero Start or End
// indicates an unset bound.
type DateRange struct {
	Start time.Time
	End   time.Time
}

// NormalizeDate converts t to a date-only midnight timestamp in time.UTC.
// A zero time.Time is returned unchanged.
func NormalizeDate(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// NormalizeMonth returns the first day of t's month at midnight UTC.
// A zero time.Time is returned unchanged.
func NormalizeMonth(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	y, m, _ := t.Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

// MonthGrid returns the 6-week by 7-day calendar grid covering month, with
// each row starting on weekStart. Every returned date is normalized to
// midnight UTC.
func MonthGrid(month time.Time, weekStart time.Weekday) [6][7]time.Time {
	first := NormalizeMonth(month)
	if first.IsZero() {
		first = NormalizeMonth(time.Now())
	}
	offset := (int(first.Weekday()) - int(weekStart) + 7) % 7
	start := first.AddDate(0, 0, -offset)
	var grid [6][7]time.Time
	for r := range 6 {
		for col := range 7 {
			grid[r][col] = start.AddDate(0, 0, r*7+col)
		}
	}
	return grid
}

// CalendarCellState describes the live state of a single day cell in Calendar.
type CalendarCellState struct {
	Date         time.Time
	Row          int
	Col          int
	Selected     bool
	RangeStart   bool
	RangeEnd     bool
	InRange      bool
	Today        bool
	OutsideMonth bool
	Disabled     bool
	Focused      bool
}

// CalendarHeaderState describes the visible month and navigation callbacks
// passed to CalendarOpts.RenderHeader.
type CalendarHeaderState struct {
	Month     time.Time
	PrevMonth func()
	NextMonth func()
	PrevYear  func()
	NextYear  func()
	Disabled  bool
}

// CalendarOpts configures a headless Calendar grid.
type CalendarOpts struct {
	Mode          CalendarMode
	Selected      *ui.State[time.Time]
	Range         *ui.State[DateRange]
	Month         *ui.State[time.Time]
	DefaultMonth  time.Time
	FocusedDate   *ui.State[time.Time]
	Today         time.Time
	WeekStart     time.Weekday
	MinDate       time.Time
	MaxDate       time.Time
	IsDisabled    func(time.Time) bool
	Disabled      bool
	Label         string
	Description   string
	TestID        string
	OnSelect      func(time.Time)
	OnRangeSelect func(DateRange)
	OnEscape      func()
	OnDateFocus   func(time.Time)
	AutoFocus     bool
	RenderHeader  func(c *ui.Ctx, h ui.Node, st CalendarHeaderState)
	RenderWeekday func(c *ui.Ctx, h ui.Node, day time.Weekday)
	RenderCell    func(c *ui.Ctx, h ui.Node, st CalendarCellState)
}

type calendarMem struct {
	localSelected     ui.State[time.Time]
	localRange        ui.State[DateRange]
	localMonth        ui.State[time.Time]
	localFocus        ui.State[time.Time]
	defaultToday      time.Time
	cellRefs          [6][7]ui.Ref
	pendingFocus      bool
	pendingFocusQuiet bool
	pendingFocusDate  time.Time
	didAutoFocus      bool
	focusedCell       ui.State[time.Time]
}

// Calendar renders a headless, accessible month calendar grid supporting
// single-date and date-range selection inside an isolated ui.Scope.
// Callers own all visual styling via RenderHeader, RenderWeekday, and
// RenderCell; minimal headless defaults are used when renderers are nil.
func Calendar(c *ui.Ctx, opts ...CalendarOpts) ui.Node {
	var o CalendarOpts
	if len(opts) > 0 {
		o = opts[0]
	}

	root := ui.Col(c)
	if o.Disabled {
		root = root.Disabled(true)
	}
	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			mem := ui.Use(c, func(m *calendarMem) {
				today := NormalizeDate(o.Today)
				if today.IsZero() {
					today = NormalizeDate(time.Now())
				}
				var initSel time.Time
				if o.Selected != nil {
					initSel = NormalizeDate(o.Selected.Peek())
				}
				var initRange DateRange
				if o.Range != nil {
					initRange = normalizeDateRange(o.Range.Peek())
				}
				initMonth := NormalizeMonth(o.DefaultMonth)
				if o.Month != nil && !o.Month.Peek().IsZero() {
					initMonth = NormalizeMonth(o.Month.Peek())
				}
				if initMonth.IsZero() {
					switch {
					case !initSel.IsZero():
						initMonth = NormalizeMonth(initSel)
					case !initRange.Start.IsZero():
						initMonth = NormalizeMonth(initRange.Start)
					default:
						initMonth = NormalizeMonth(today)
					}
				}
				initFocus := initMonth
				if o.FocusedDate != nil && !o.FocusedDate.Peek().IsZero() {
					initFocus = NormalizeDate(o.FocusedDate.Peek())
				} else if !initSel.IsZero() && sameMonth(initSel, initMonth) {
					initFocus = initSel
				} else if !initRange.Start.IsZero() && sameMonth(initRange.Start, initMonth) {
					initFocus = initRange.Start
				} else if sameMonth(today, initMonth) {
					initFocus = today
				}
				m.localMonth.Set(initMonth)
				m.localFocus.Set(initFocus)
				m.defaultToday = today
			})

			today := NormalizeDate(o.Today)
			if today.IsZero() {
				today = mem.defaultToday
			}
			minDate := NormalizeDate(o.MinDate)
			maxDate := NormalizeDate(o.MaxDate)

			selState := o.Selected
			if selState == nil {
				selState = &mem.localSelected
			}
			rangeState := o.Range
			if rangeState == nil {
				rangeState = &mem.localRange
			}
			monthState := o.Month
			if monthState == nil {
				monthState = &mem.localMonth
			}
			focusState := o.FocusedDate
			if focusState == nil {
				focusState = &mem.localFocus
			}

			curSel := NormalizeDate(selState.Get(c))
			curRange := normalizeDateRange(rangeState.Get(c))
			curMonth := NormalizeMonth(monthState.Get(c))
			if curMonth.IsZero() {
				curMonth = NormalizeMonth(o.DefaultMonth)
				if curMonth.IsZero() {
					curMonth = NormalizeMonth(today)
				}
			}
			curFocus := NormalizeDate(focusState.Get(c))
			if curFocus.IsZero() {
				curFocus = curMonth
			}
			activeCell := NormalizeDate(mem.focusedCell.Get(c))

			if o.AutoFocus && !mem.didAutoFocus && !o.Disabled {
				mem.didAutoFocus = true
				mem.pendingFocus = true
				mem.pendingFocusQuiet = false
				mem.pendingFocusDate = curFocus
			}

			grid := MonthGrid(curMonth, o.WeekStart)

			isDateDisabled := func(d time.Time) bool {
				if o.Disabled {
					return true
				}
				nd := NormalizeDate(d)
				if !minDate.IsZero() && nd.Before(minDate) {
					return true
				}
				if !maxDate.IsZero() && nd.After(maxDate) {
					return true
				}
				if o.IsDisabled != nil && o.IsDisabled(nd) {
					return true
				}
				return false
			}

			selectDate := func(d time.Time, focusOnMonthSwitch, quiet bool) {
				nd := NormalizeDate(d)
				if nd.IsZero() || isDateDisabled(nd) {
					return
				}
				focusState.Set(nd)
				if !sameMonth(nd, curMonth) {
					monthState.Set(NormalizeMonth(nd))
					if focusOnMonthSwitch {
						mem.pendingFocus = true
						mem.pendingFocusQuiet = quiet
						mem.pendingFocusDate = nd
					}
				}
				if o.Mode == CalendarRange {
					cur := normalizeDateRange(rangeState.Peek())
					var next DateRange
					if cur.Start.IsZero() || !cur.End.IsZero() {
						next = DateRange{Start: nd}
					} else if nd.Before(cur.Start) {
						next = DateRange{Start: nd, End: cur.Start}
					} else {
						next = DateRange{Start: cur.Start, End: nd}
					}
					rangeState.Set(next)
					if o.OnRangeSelect != nil {
						o.OnRangeSelect(next)
					}
					return
				}
				selState.Set(nd)
				if o.OnSelect != nil {
					o.OnSelect(nd)
				}
			}

			moveFocusTo := func(target time.Time) {
				nt := NormalizeDate(target)
				if nt.IsZero() {
					return
				}
				focusState.Set(nt)
				targetMonth := NormalizeMonth(nt)
				if !sameMonth(targetMonth, curMonth) {
					monthState.Set(targetMonth)
					mem.pendingFocus = true
					mem.pendingFocusQuiet = false
					mem.pendingFocusDate = nt
					return
				}
				for r := range 6 {
					for col := range 7 {
						if sameDate(grid[r][col], nt) {
							mem.cellRefs[r][col].Focus()
							return
						}
					}
				}
				mem.pendingFocus = true
				mem.pendingFocusQuiet = false
				mem.pendingFocusDate = nt
			}

			shiftMonth := func(delta int) {
				if o.Disabled {
					return
				}
				base := NormalizeMonth(monthState.Peek())
				if base.IsZero() {
					base = curMonth
				}
				nextMonth := addMonthsClamped(base, delta)
				monthState.Set(nextMonth)
				f := NormalizeDate(focusState.Peek())
				if !f.IsZero() && !sameMonth(f, nextMonth) {
					focusState.Set(addMonthsClamped(f, delta))
				}
			}

			// Determine roving tab stop: curFocus if present in grid, else first day of curMonth.
			tabStop := curFocus
			inGrid := false
			for r := range 6 {
				for col := range 7 {
					if sameDate(grid[r][col], tabStop) {
						inGrid = true
						break
					}
				}
				if inGrid {
					break
				}
			}
			if !inGrid {
				tabStop = curMonth
			}

			handleCellKey := func(d time.Time, disabled bool, ev *ui.InputEvent) {
				if o.Disabled || ev == nil {
					return
				}
				if isPlainActivateKey(ev) {
					if !disabled {
						selectDate(d, true, false)
						ev.StopPropagation()
					}
					return
				}
				if isPlainKey(ev, input.KeyEscape) {
					if o.OnEscape != nil {
						o.OnEscape()
						ev.StopPropagation()
					}
					return
				}
				hasShift := ev.Mods&input.ModShift != 0
				switch {
				case isPlainKey(ev, input.KeyLeft):
					moveFocusTo(d.AddDate(0, 0, -1))
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyRight):
					moveFocusTo(d.AddDate(0, 0, 1))
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyUp):
					moveFocusTo(d.AddDate(0, 0, -7))
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyDown):
					moveFocusTo(d.AddDate(0, 0, 7))
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyHome):
					moveFocusTo(startOfWeek(d, o.WeekStart))
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyEnd):
					moveFocusTo(endOfWeek(d, o.WeekStart))
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyPageUp):
					if hasShift {
						moveFocusTo(addMonthsClamped(d, -12))
					} else {
						moveFocusTo(addMonthsClamped(d, -1))
					}
					ev.StopPropagation()
				case isPlainKey(ev, input.KeyPageDown):
					if hasShift {
						moveFocusTo(addMonthsClamped(d, 12))
					} else {
						moveFocusTo(addMonthsClamped(d, 1))
					}
					ev.StopPropagation()
				}
			}

			gridLabel := o.Label
			if gridLabel == "" {
				gridLabel = curMonth.Format("January 2006")
			}

			ui.Col(c).Body(func() {
				hdrState := CalendarHeaderState{
					Month:     curMonth,
					PrevMonth: func() { shiftMonth(-1) },
					NextMonth: func() { shiftMonth(1) },
					PrevYear:  func() { shiftMonth(-12) },
					NextYear:  func() { shiftMonth(12) },
					Disabled:  o.Disabled,
				}
				hdr := ui.Row(c)
				if o.RenderHeader != nil {
					o.RenderHeader(c, hdr, hdrState)
				} else {
					defaultCalendarHeader(c, hdr, hdrState)
				}

				var gridStates input.AccessStates
				if o.Disabled {
					gridStates |= input.AccessDisabled
				}
				ui.Col(c).
					Access(ui.Access{
						Role:        input.RoleGrid,
						Label:       gridLabel,
						Description: o.Description,
						TestID:      o.TestID,
						States:      gridStates,
						RowCount:    7,
						ColCount:    7,
					}).
					Body(func() {
						// Weekday header row (RowIndex 0).
						ui.Row(c).
							Access(ui.Access{
								Role:     input.RoleRow,
								RowIndex: 0,
							}).
							Body(func() {
								for col := range 7 {
									wd := time.Weekday((int(o.WeekStart) + col) % 7)
									ui.Key(c, col, func() {
										wh := ui.Row(c).Access(ui.Access{
											Role:     input.RoleColumnHeader,
											Label:    wd.String(),
											ColIndex: col,
										})
										if o.RenderWeekday != nil {
											o.RenderWeekday(c, wh, wd)
										} else {
											wh.Body(func() {
												ui.Text(c, wd.String()[:2], ui.TextStyle{})
											})
										}
									})
								}
							})

						// 6 week rows (RowIndex 1..6).
						for r := range 6 {
							rowIdx := r
							ui.Key(c, rowIdx, func() {
								ui.Row(c).
									Access(ui.Access{
										Role:     input.RoleRow,
										RowIndex: rowIdx + 1,
									}).
									Body(func() {
										for col := range 7 {
											colIdx := col
											d := grid[rowIdx][colIdx]
											ui.Key(c, rowIdx*7+colIdx, func() {
												cellRef := &mem.cellRefs[rowIdx][colIdx]
												cellDis := isDateDisabled(d)
												outside := !sameMonth(d, curMonth)
												isToday := sameDate(d, today)

												var selected, rangeStart, rangeEnd, inRange bool
												if o.Mode == CalendarRange {
													rangeStart = !curRange.Start.IsZero() && sameDate(d, curRange.Start)
													rangeEnd = !curRange.End.IsZero() && sameDate(d, curRange.End)
													if rangeStart || rangeEnd {
														selected = true
													}
													if !curRange.Start.IsZero() && !curRange.End.IsZero() {
														inRange = !d.Before(curRange.Start) && !d.After(curRange.End)
													} else if rangeStart {
														inRange = true
													}
												} else {
													selected = !curSel.IsZero() && sameDate(d, curSel)
												}

												var states input.AccessStates
												if !o.Disabled {
													states |= input.AccessFocusable
												}
												if cellDis {
													states |= input.AccessDisabled
												} else {
													states |= input.AccessSelectable
												}
												if selected {
													states |= input.AccessSelected
												}

												var current input.AccessCurrent
												if isToday {
													current = input.CurrentDate
												}

												var actions input.AccessActions
												if !cellDis {
													actions = input.ActionPress
												}

												tabIdx := -1
												if sameDate(d, tabStop) {
													tabIdx = 0
												}

												cell := ui.Row(c).
													Ref(cellRef).
													Focusable().
													Disabled(o.Disabled).
													TabIndex(tabIdx).
													Access(ui.Access{
														Role:     input.RoleCell,
														Label:    d.Format("Monday, January 2, 2006"),
														RowIndex: rowIdx + 1,
														ColIndex: colIdx,
														States:   states,
														Current:  current,
														Actions:  actions,
														OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
															if cellDis || kind != input.AccessPress {
																return false
															}
															selectDate(d, true, false)
															return true
														},
													}).
													OnFocus(func(bool) {
														mem.focusedCell.Set(d)
														focusState.Set(d)
														if o.OnDateFocus != nil {
															o.OnDateFocus(d)
														}
													}).
													OnBlur(func() {
														if sameDate(mem.focusedCell.Peek(), d) {
															mem.focusedCell.Set(time.Time{})
														}
													}).
													OnClick(func(*ui.InputEvent) {
														if !cellDis {
															selectDate(d, cellRef.IsFocused(nil), true)
														}
													}).
													OnKeyDown(func(ev *ui.InputEvent) {
														handleCellKey(d, cellDis, ev)
													})

												if !cellDis {
													cell = cell.Cursor(input.CursorPointer)
												}

												if mem.pendingFocus && sameDate(d, mem.pendingFocusDate) {
													mem.pendingFocus = false
													quiet := mem.pendingFocusQuiet
													mem.pendingFocusQuiet = false
													if quiet {
														cellRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
													} else {
														cellRef.Focus()
													}
												}

												cs := CalendarCellState{
													Date:         d,
													Row:          rowIdx,
													Col:          colIdx,
													Selected:     selected,
													RangeStart:   rangeStart,
													RangeEnd:     rangeEnd,
													InRange:      inRange,
													Today:        isToday,
													OutsideMonth: outside,
													Disabled:     cellDis,
													Focused:      sameDate(activeCell, d),
												}
												if o.RenderCell != nil {
													o.RenderCell(c, cell, cs)
												} else {
													cell.Body(func() {
														ui.Text(c, strconv.Itoa(d.Day()), ui.TextStyle{})
													})
												}
											})
										}
									})
							})
						}
					})
			})
		})
	})

	return root
}

func defaultCalendarHeader(c *ui.Ctx, h ui.Node, st CalendarHeaderState) {
	h.Body(func() {
		Button(c, st.PrevYear, ButtonOpts{Label: "Previous year", Disabled: st.Disabled}).
			Body(func() { ui.Text(c, "«", ui.TextStyle{}) })
		Button(c, st.PrevMonth, ButtonOpts{Label: "Previous month", Disabled: st.Disabled}).
			Body(func() { ui.Text(c, "‹", ui.TextStyle{}) })
		ui.Text(c, st.Month.Format("January 2006"), ui.TextStyle{})
		Button(c, st.NextMonth, ButtonOpts{Label: "Next month", Disabled: st.Disabled}).
			Body(func() { ui.Text(c, "›", ui.TextStyle{}) })
		Button(c, st.NextYear, ButtonOpts{Label: "Next year", Disabled: st.Disabled}).
			Body(func() { ui.Text(c, "»", ui.TextStyle{}) })
	})
}

func sameDate(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func sameMonth(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	ay, am, _ := a.Date()
	by, bm, _ := b.Date()
	return ay == by && am == bm
}

func normalizeDateRange(r DateRange) DateRange {
	s := NormalizeDate(r.Start)
	e := NormalizeDate(r.End)
	if !s.IsZero() && !e.IsZero() && e.Before(s) {
		s, e = e, s
	}
	return DateRange{Start: s, End: e}
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func addMonthsClamped(d time.Time, months int) time.Time {
	nd := NormalizeDate(d)
	if nd.IsZero() {
		return time.Time{}
	}
	y, m, day := nd.Date()
	first := time.Date(y, m+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	maxDay := daysInMonth(first.Year(), first.Month())
	if day > maxDay {
		day = maxDay
	}
	return time.Date(first.Year(), first.Month(), day, 0, 0, 0, 0, time.UTC)
}

func startOfWeek(d time.Time, weekStart time.Weekday) time.Time {
	nd := NormalizeDate(d)
	offset := (int(nd.Weekday()) - int(weekStart) + 7) % 7
	return nd.AddDate(0, 0, -offset)
}

func endOfWeek(d time.Time, weekStart time.Weekday) time.Time {
	return startOfWeek(d, weekStart).AddDate(0, 0, 6)
}
