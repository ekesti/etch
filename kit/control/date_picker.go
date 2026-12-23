package control

import (
	"time"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// DatePickerTriggerState describes the live trigger state passed to
// DatePickerOpts.RenderTrigger.
type DatePickerTriggerState struct {
	Open     bool
	Disabled bool
	Selected time.Time
	Range    DateRange
	Text     string
}

// DatePickerOpts configures a headless DatePicker composing a trigger handle
// and an anchored Calendar popup rendered via ui.Handle.Portal.
type DatePickerOpts struct {
	Mode          CalendarMode
	Selected      *ui.State[time.Time]
	Range         *ui.State[DateRange]
	Open          *ui.State[bool]
	Month         *ui.State[time.Time]
	DefaultMonth  time.Time
	FocusedDate   *ui.State[time.Time]
	Today         time.Time
	WeekStart     time.Weekday
	MinDate       time.Time
	MaxDate       time.Time
	IsDisabled    func(time.Time) bool
	Disabled      bool
	Placeholder   string
	FormatDate    func(time.Time) string
	Label         string
	Description   string
	TestID        string
	Anchor        ui.AnchorOpts
	ZOrder        int32
	OnSelect      func(time.Time)
	OnRangeSelect func(DateRange)
	OnOpenChange  func(bool)
	OnDismiss     func(focus.DismissReason)
	RenderTrigger func(c *ui.Ctx, h ui.Node, st DatePickerTriggerState)
	RenderPopup   func(c *ui.Ctx, h ui.Node, calendar func())
	RenderHeader  func(c *ui.Ctx, h ui.Node, st CalendarHeaderState)
	RenderWeekday func(c *ui.Ctx, h ui.Node, day time.Weekday)
	RenderCell    func(c *ui.Ctx, h ui.Node, st CalendarCellState)
}

type datePickerMem struct {
	localSelected        ui.State[time.Time]
	localRange           ui.State[DateRange]
	localOpen            ui.State[bool]
	trigRef              ui.Ref
	popupRef             ui.Ref
	justDismissedOutside bool
	suppressNextClick    bool
}

// DatePicker renders a headless, accessible date picker composing a trigger
// button and an anchored Calendar popup via ui.Handle.Portal. It supports both single
// date and date range picking, dismisses on Escape or outside press, restores
// focus to the trigger on Escape or selection close, and closes automatically
// after a single date selection or a completed range.
func DatePicker(c *ui.Ctx, opts ...DatePickerOpts) ui.Node {
	var o DatePickerOpts
	if len(opts) > 0 {
		o = opts[0]
	}

	anchor := o.Anchor
	if anchor == (ui.AnchorOpts{}) {
		anchor = ui.AnchorOpts{
			Side:   ui.AnchorBottom,
			Align:  ui.AnchorStart,
			Offset: 4,
			Margin: 8,
		}
	}
	fmtDate := o.FormatDate
	if fmtDate == nil {
		fmtDate = func(d time.Time) string {
			return d.Format("2006-01-02")
		}
	}
	placeholder := o.Placeholder
	if placeholder == "" {
		placeholder = "Select date"
	}
	label := o.Label
	if label == "" {
		label = "Choose date"
	}

	root := ui.Row(c)
	if o.Disabled {
		root = root.Disabled(true)
	}
	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			mem := ui.Use[datePickerMem](c)

			selState := o.Selected
			if selState == nil {
				selState = &mem.localSelected
			}
			rangeState := o.Range
			if rangeState == nil {
				rangeState = &mem.localRange
			}
			openState := o.Open
			if openState == nil {
				openState = &mem.localOpen
			}

			curSel := NormalizeDate(selState.Get(c))
			curRange := normalizeDateRange(rangeState.Get(c))
			isOpen := openState.Get(c)
			if o.Disabled && isOpen {
				openState.Set(false)
				isOpen = false
				if o.OnOpenChange != nil {
					o.OnOpenChange(false)
				}
			}
			if !isOpen {
				mem.justDismissedOutside = false
			}

			setOpen := func(next bool) {
				if o.Disabled && next {
					return
				}
				if openState.Peek() == next {
					return
				}
				openState.Set(next)
				if o.OnOpenChange != nil {
					o.OnOpenChange(next)
				}
			}

			dismiss := func(reason focus.DismissReason) bool {
				if !openState.Peek() {
					return false
				}
				openState.Set(false)
				if reason == focus.DismissEscape || reason == focus.DismissSelection {
					mem.trigRef.Focus()
				}
				if o.OnOpenChange != nil {
					o.OnOpenChange(false)
				}
				if o.OnDismiss != nil {
					o.OnDismiss(reason)
				}
				return true
			}

			toggle := func() {
				if o.Disabled {
					return
				}
				if openState.Peek() {
					dismiss(focus.DismissProgrammatic)
				} else {
					setOpen(true)
				}
			}

			var displayText string
			if o.Mode == CalendarRange {
				switch {
				case !curRange.Start.IsZero() && !curRange.End.IsZero():
					displayText = fmtDate(curRange.Start) + " – " + fmtDate(curRange.End)
				case !curRange.Start.IsZero():
					displayText = fmtDate(curRange.Start) + " – …"
				default:
					displayText = placeholder
				}
			} else {
				if !curSel.IsZero() {
					displayText = fmtDate(curSel)
				} else {
					displayText = placeholder
				}
			}

			var trigStates input.AccessStates
			if o.Disabled {
				trigStates |= input.AccessDisabled
			} else {
				trigStates |= input.AccessFocusable
			}
			if isOpen {
				trigStates |= input.AccessExpanded
			}
			var trigActions input.AccessActions
			if !o.Disabled {
				trigActions = input.ActionPress
			}

			trig := ui.Row(c).
				Ref(&mem.trigRef).
				Focusable().
				Disabled(o.Disabled).
				Access(ui.Access{
					Role:        input.RoleButton,
					Label:       label,
					Value:       displayText,
					Description: o.Description,
					TestID:      o.TestID,
					HasPopup:    input.PopupGrid,
					States:      trigStates,
					Actions:     trigActions,
					OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
						if o.Disabled || kind != input.AccessPress {
							return false
						}
						mem.suppressNextClick = false
						toggle()
						return true
					},
				}).
				Input(ui.Input{
					OnPointerDown: func(ev *ui.InputEvent) {
						if ev == nil || ev.Button != 0 {
							return
						}
						mem.suppressNextClick = mem.justDismissedOutside
						mem.justDismissedOutside = false
					},
					OnPointerCancel: func(*ui.InputEvent) {
						mem.suppressNextClick = false
					},
				}).
				OnClick(func(*ui.InputEvent) {
					if mem.suppressNextClick {
						mem.suppressNextClick = false
						return
					}
					toggle()
				}).
				OnKeyDown(func(ev *ui.InputEvent) {
					if o.Disabled || ev == nil {
						return
					}
					if isPlainActivateKey(ev) {
						mem.suppressNextClick = false
						toggle()
						ev.StopPropagation()
					} else if isPlainKey(ev, input.KeyEscape) && openState.Peek() {
						mem.suppressNextClick = false
						dismiss(focus.DismissEscape)
						ev.StopPropagation()
					}
				})

			if !o.Disabled {
				trig = trig.Cursor(input.CursorPointer)
			}

			ts := DatePickerTriggerState{
				Open:     isOpen,
				Disabled: o.Disabled,
				Selected: curSel,
				Range:    curRange,
				Text:     displayText,
			}
			if o.RenderTrigger != nil {
				o.RenderTrigger(c, trig, ts)
			} else {
				trig.Body(func() {
					ui.Text(c, displayText, ui.TextStyle{})
				})
			}

			if isOpen {
				trig.AddControls(&mem.popupRef)
				ui.Key(c, "date-picker-popup", func() {
					portal := ui.Box(c).Portal(ui.PortalOpts{
						ZOrder:           o.ZOrder,
						AnchorRef:        &mem.trigRef,
						Anchor:           anchor,
						DismissOnOutside: true,
						DismissOnEscape:  true,
						FocusTrap:        true,
						OnDismiss: func(r ui.DismissReason) {
							if dismiss(r) && r == ui.DismissOutside {
								mem.justDismissedOutside = true
							}
						},
					}).
						Ref(&mem.popupRef).
						Access(ui.Access{
							Role:        input.RoleDialog,
							Label:       label,
							Description: o.Description,
						}).
						OnKeyDown(func(ev *ui.InputEvent) {
							if isPlainKey(ev, input.KeyEscape) && openState.Peek() {
								mem.suppressNextClick = false
								dismiss(focus.DismissEscape)
								ev.StopPropagation()
							}
						})

					buildCalendar := func() {
						Calendar(c, CalendarOpts{
							Mode:         o.Mode,
							Selected:     selState,
							Range:        rangeState,
							Month:        o.Month,
							DefaultMonth: o.DefaultMonth,
							FocusedDate:  o.FocusedDate,
							Today:        o.Today,
							WeekStart:    o.WeekStart,
							MinDate:      o.MinDate,
							MaxDate:      o.MaxDate,
							IsDisabled:   o.IsDisabled,
							Disabled:     o.Disabled,
							AutoFocus:    true,
							OnSelect: func(d time.Time) {
								if o.OnSelect != nil {
									o.OnSelect(d)
								}
								dismiss(focus.DismissSelection)
							},
							OnRangeSelect: func(r DateRange) {
								if o.OnRangeSelect != nil {
									o.OnRangeSelect(r)
								}
								if !r.Start.IsZero() && !r.End.IsZero() {
									dismiss(focus.DismissSelection)
								}
							},
							OnEscape: func() {
								mem.suppressNextClick = false
								dismiss(focus.DismissEscape)
							},
							RenderHeader:  o.RenderHeader,
							RenderWeekday: o.RenderWeekday,
							RenderCell:    o.RenderCell,
						})
					}

					if o.RenderPopup != nil {
						o.RenderPopup(c, portal, buildCalendar)
					} else {
						portal.Body(buildCalendar)
					}
				})
			}
		})
	})

	return root
}
