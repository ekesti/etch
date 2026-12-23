package edit

import (
	"math"
	"strconv"
	"strings"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// NumberInputOpts configures a pure headless edit.NumberInput stepper/field.
type NumberInputOpts struct {
	Min              float64 // active when != 0 or HasMin is true
	Max              float64 // active when != 0 or HasMax is true
	HasMin           bool    // set true to explicitly clamp at Min: 0
	HasMax           bool    // set true to explicitly clamp at Max: 0
	Step             float64 // defaults to 1 when <= 0
	LargeStep        float64 // defaults to 10*Step when <= 0
	Precision        int     // <= 0 auto unless HasPrecision is true; > 0 fixed decimal places
	HasPrecision     bool    // set true to explicitly format with Precision: 0
	Disabled         bool
	ReadOnly         bool
	Invalid          bool
	NoClampOnBlur    bool
	AllowWheel       bool
	AllowScrub       bool
	ScrubSensitivity float64 // DIPs per Step when scrubbing; defaults to 4 when <= 0
	Style            text.Style
	TextColor        ui.Color
	Placeholder      string
	Label            string
	Description      string
	TestID           string
	DescribedBy      []*ui.Ref
	ErrorMessage     []*ui.Ref
	ValueText        func(float64) string
	Format           func(float64) string
	Parse            func(string) (float64, bool)
	OnChange         func(float64)
}

// NumberInputParts exposes the pre-wired Root, lazy slot builders, and live
// state of a NumberInput to its render callback. Input, DecrementBtn,
// IncrementBtn, and ScrubHandle create their nodes where they are called, so
// the caller owns nesting and child order; slots that are never called are
// not built. Builders are idempotent and must be called during render.
// ScrubHandle is collapsed unless NumberInputOpts.AllowScrub is set.
type NumberInputParts struct {
	Root         ui.Node
	Input        func() ui.Node
	IncrementBtn func() ui.Node
	DecrementBtn func() ui.Node
	ScrubHandle  func() ui.Node
	Text         *ui.State[string]
	Value        float64
	CanIncrement bool
	CanDecrement bool
	Scrubbing    bool
}

type numberInputCtrl struct {
	text       ui.State[string]
	buf        *TextBuffer
	localVal   ui.State[float64]
	scrubbing  ui.State[bool]
	lastVal    float64
	hasSynced  bool
	inputRef   ui.Ref
	rootRef    ui.Ref
	scrubLastX float32
	scrubAccum float64
}

func initNumberInputCtrl(ctrl *numberInputCtrl, initialText string, initialVal float64) {
	ctrl.text.Set(initialText)
	ctrl.buf = NewTextBuffer(initialText)
	ctrl.localVal.Set(initialVal)
	ctrl.lastVal = initialVal
	ctrl.hasSynced = true
}

func decimalPlaces(v float64) int {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	s := strconv.FormatFloat(math.Abs(v), 'f', -1, 64)
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		return len(s) - dot - 1
	}
	return 0
}

func roundToDecimals(v float64, decimals int) float64 {
	if decimals <= 0 {
		v = math.Round(v)
	} else {
		pow := math.Pow10(decimals)
		v = math.Round(v*pow) / pow
	}
	if v == 0 {
		return 0
	}
	return v
}

// NumberInput creates a headless numeric input with increment/decrement
// stepper buttons, keyboard stepping (Up/Down/PageUp/PageDown/Home/End),
// optional wheel stepping and pointer scrubbing, blur/Enter clamping, and
// RoleStepper ARIA semantics. With a nil render, a "-" button, the input, and
// a "+" button are built in that order.
func NumberInput(
	c *ui.Ctx,
	value *ui.State[float64],
	render func(c *ui.Ctx, parts NumberInputParts),
	opts ...NumberInputOpts,
) ui.Node {
	var o NumberInputOpts
	if len(opts) > 0 {
		o = opts[0]
	}

	step := o.Step
	if step <= 0 {
		step = 1
	}
	largeStep := o.LargeStep
	if largeStep <= 0 {
		largeStep = 10 * step
	}
	clampOnBlur := !o.NoClampOnBlur

	fixedPrec := o.Precision > 0 || (o.HasPrecision && o.Precision == 0)
	prec := max(o.Precision, 0)

	formatVal := func(v float64) string {
		if v == 0 {
			v = 0
		}
		if o.Format != nil {
			return o.Format(v)
		}
		if fixedPrec {
			v = roundToDecimals(v, prec)
			return strconv.FormatFloat(v, 'f', prec, 64)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	}

	parseVal := func(s string) (float64, bool) {
		if o.Parse != nil {
			return o.Parse(s)
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return 0, false
		}
		v, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	}

	hasMin := o.HasMin || o.Min != 0
	hasMax := o.HasMax || o.Max != 0

	clampVal := func(v float64) float64 {
		if hasMin && v < o.Min {
			v = o.Min
		}
		if hasMax && v > o.Max {
			v = o.Max
		}
		if fixedPrec {
			v = roundToDecimals(v, prec)
		}
		if v == 0 {
			v = 0
		}
		return v
	}

	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		initVal := float64(0)
		if value != nil {
			initVal = value.Peek()
		}
		ctrl := ui.Use(c, func(s *numberInputCtrl) {
			initNumberInputCtrl(s, formatVal(initVal), initVal)
		})

		valState := value
		if valState == nil {
			valState = &ctrl.localVal
		}

		currentVal := func() float64 {
			return valState.Peek()
		}

		setNumericValue := func(next float64, clamp bool, syncText bool) {
			if clamp {
				next = clampVal(next)
			} else if fixedPrec {
				next = roundToDecimals(next, prec)
			}
			if next == 0 {
				next = 0
			}
			prev := currentVal()
			ctrl.lastVal = next
			valState.Set(next)
			if syncText {
				formatted := formatVal(next)
				if ctrl.text.Peek() != formatted {
					ctrl.text.Set(formatted)
				}
				if ctrl.buf != nil && ctrl.buf.Text() != formatted {
					ctrl.buf.SetText(formatted)
				}
			}
			if next != prev && o.OnChange != nil {
				o.OnChange(next)
			}
		}

		commitText := func(clamp bool) {
			if o.Disabled || o.ReadOnly {
				return
			}
			raw := ctrl.text.Peek()
			if parsed, ok := parseVal(raw); ok {
				setNumericValue(parsed, clamp, true)
				return
			}
			// Revert invalid/incomplete text back to current numeric value.
			formatted := formatVal(currentVal())
			if ctrl.text.Peek() != formatted {
				ctrl.text.Set(formatted)
			}
		}

		stepBy := func(delta float64) {
			if o.Disabled || o.ReadOnly {
				return
			}
			base := currentVal()
			if parsed, ok := parseVal(ctrl.text.Peek()); ok {
				base = parsed
			}
			next := base + delta
			if fixedPrec {
				next = roundToDecimals(next, prec)
			} else {
				decs := min(max(decimalPlaces(base), decimalPlaces(delta)), 10)
				next = roundToDecimals(next, decs)
			}
			setNumericValue(next, true, true)
		}

		buildStepperAccess := func(val float64) ui.Access {
			var states input.AccessStates
			if o.Disabled {
				states |= input.AccessDisabled
			}
			if o.ReadOnly {
				states |= input.AccessReadOnly
			}
			if o.Invalid {
				states |= input.AccessInvalid
			}
			var actions input.AccessActions
			if !o.Disabled && !o.ReadOnly {
				actions |= input.ActionIncrement | input.ActionDecrement | input.ActionSetValue
			}
			valStr := formatVal(val)
			if o.ValueText != nil {
				valStr = o.ValueText(val)
			}
			var errMsg []*ui.Ref
			if o.Invalid {
				errMsg = o.ErrorMessage
			}
			return ui.Access{
				Role:         input.RoleStepper,
				Label:        o.Label,
				Value:        valStr,
				Description:  o.Description,
				TestID:       o.TestID,
				States:       states,
				Actions:      actions,
				Min:          o.Min,
				Max:          o.Max,
				Now:          val,
				Step:         step,
				DescribedBy:  o.DescribedBy,
				ErrorMessage: errMsg,
				OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
					if o.Disabled || o.ReadOnly {
						return false
					}
					switch kind {
					case input.AccessIncrement:
						stepBy(step)
						return true
					case input.AccessDecrement:
						stepBy(-step)
						return true
					case input.AccessSetValue:
						if parsed, ok := parseVal(ev.Text); ok {
							setNumericValue(parsed, true, true)
							return true
						}
						return false
					}
					return false
				},
			}
		}

		cur := valState.Get(c)
		scrubbing := ctrl.scrubbing.Get(c)
		if !ctrl.hasSynced || cur != ctrl.lastVal {
			ctrl.lastVal = cur
			ctrl.hasSynced = true
			formatted := formatVal(cur)
			if ctrl.text.Peek() != formatted {
				ctrl.text.Set(formatted)
			}
			if ctrl.buf != nil && ctrl.buf.Text() != formatted {
				ctrl.buf.SetText(formatted)
			}
		}

		rootRef := &ctrl.rootRef
		root = ui.Row(c).Ref(rootRef)
		root = root.
			Disabled(o.Disabled).
			Input(ui.Input{
				OnScroll: func(ev *ui.InputEvent) {
					if !o.AllowWheel || o.Disabled || o.ReadOnly || ev.DY == 0 {
						return
					}
					focused := ctrl.inputRef.IsFocused(nil) || rootRef.IsFocused(nil)
					if !focused {
						return
					}
					if ev.DY < 0 {
						stepBy(step)
					} else {
						stepBy(-step)
					}
					ev.PreventDefault()
					ev.StopPropagation()
				},
			}).
			Access(buildStepperAccess(cur)).
			Body(func() {
				canIncNow := func(v float64) bool {
					return !o.Disabled && !o.ReadOnly && (!hasMax || v < o.Max)
				}
				canDecNow := func(v float64) bool {
					return !o.Disabled && !o.ReadOnly && (!hasMin || v > o.Min)
				}
				canInc := canIncNow(cur)
				canDec := canDecNow(cur)

				var decBtn, inp, incBtn ui.Node
				var decBuilt, inpBuilt, incBuilt, scrubBuilt, sealed bool
				var scrub ui.Node
				buildDec := func() ui.Node {
					if decBuilt || sealed {
						return decBtn
					}
					decBuilt = true
					var decStates input.AccessStates
					if !canDec {
						decStates |= input.AccessDisabled
					} else {
						decStates |= input.AccessFocusable
					}
					decBtn = ui.Row(c).
						Focusable().
						Disabled(!canDec).
						OnClick(func(*ui.InputEvent) {
							if canDecNow(currentVal()) {
								stepBy(-step)
							}
						}).
						OnKeyDown(func(ev *ui.InputEvent) {
							if canDecNow(currentVal()) && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0 && (ev.Key == input.KeyEnter || ev.Key == input.KeySpace) {
								stepBy(-step)
								ev.StopPropagation()
							}
						}).
						Access(ui.Access{
							Role:    input.RoleButton,
							Label:   "Decrement",
							States:  decStates,
							Actions: input.ActionPress,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if canDecNow(currentVal()) && kind == input.AccessPress {
									stepBy(-step)
									return true
								}
								return false
							},
						})
					if canDec {
						decBtn = decBtn.Cursor(input.CursorPointer)
					}
					return decBtn
				}
				buildInput := func() ui.Node {
					if inpBuilt || sealed {
						return inp
					}
					inpBuilt = true
					inpErrMsg := []*ui.Ref(nil)
					if o.Invalid {
						inpErrMsg = o.ErrorMessage
					}
					inp = TextInput(c, &ctrl.text, TextInputOpts{
						Buffer:       ctrl.buf,
						Purpose:      input.TextPurposeNumber,
						Placeholder:  o.Placeholder,
						Style:        o.Style,
						TextColor:    o.TextColor,
						Disabled:     o.Disabled,
						ReadOnly:     o.ReadOnly,
						Invalid:      o.Invalid,
						Label:        o.Label,
						Description:  o.Description,
						DescribedBy:  o.DescribedBy,
						ErrorMessage: inpErrMsg,
						OnBlur: func() {
							commitText(clampOnBlur)
						},
					}).OnKeyDown(func(ev *ui.InputEvent) {
						if o.Disabled || ev == nil {
							return
						}
						noMods := ev.Mods&(input.ModShift|input.ModCtrl|input.ModSuper|input.ModAlt) == 0
						switch ev.Key {
						case input.KeyUp:
							if noMods {
								stepBy(step)
								ev.StopPropagation()
							}
						case input.KeyDown:
							if noMods {
								stepBy(-step)
								ev.StopPropagation()
							}
						case input.KeyPageUp:
							if noMods {
								stepBy(largeStep)
								ev.StopPropagation()
							}
						case input.KeyPageDown:
							if noMods {
								stepBy(-largeStep)
								ev.StopPropagation()
							}
						case input.KeyHome:
							if noMods && hasMin && !o.ReadOnly {
								setNumericValue(o.Min, true, true)
								ev.StopPropagation()
							}
						case input.KeyEnd:
							if noMods && hasMax && !o.ReadOnly {
								setNumericValue(o.Max, true, true)
								ev.StopPropagation()
							}
						case input.KeyEnter:
							if ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0 {
								commitText(true)
								ev.StopPropagation()
							}
						}
					}).Ref(&ctrl.inputRef)

					return inp
				}
				buildInc := func() ui.Node {
					if incBuilt || sealed {
						return incBtn
					}
					incBuilt = true
					var incStates input.AccessStates
					if !canInc {
						incStates |= input.AccessDisabled
					} else {
						incStates |= input.AccessFocusable
					}
					incBtn = ui.Row(c).
						Focusable().
						Disabled(!canInc).
						OnClick(func(*ui.InputEvent) {
							if canIncNow(currentVal()) {
								stepBy(step)
							}
						}).
						OnKeyDown(func(ev *ui.InputEvent) {
							if canIncNow(currentVal()) && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0 && (ev.Key == input.KeyEnter || ev.Key == input.KeySpace) {
								stepBy(step)
								ev.StopPropagation()
							}
						}).
						Access(ui.Access{
							Role:    input.RoleButton,
							Label:   "Increment",
							States:  incStates,
							Actions: input.ActionPress,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if canIncNow(currentVal()) && kind == input.AccessPress {
									stepBy(step)
									return true
								}
								return false
							},
						})
					if canInc {
						incBtn = incBtn.Cursor(input.CursorPointer)
					}
					return incBtn
				}
				buildScrub := func() ui.Node {
					if scrubBuilt || sealed {
						return scrub
					}
					scrubBuilt = true
					scrub = ui.Box(c)
					if o.AllowScrub {
						sensitivity := o.ScrubSensitivity
						if sensitivity <= 0 {
							sensitivity = 4
						}
						applyScrubDelta := func(deltaX float64, mods input.Modifiers) {
							if o.Disabled || o.ReadOnly || deltaX == 0 {
								return
							}
							ctrl.scrubAccum += deltaX / sensitivity
							wholeSteps := math.Trunc(ctrl.scrubAccum)
							if wholeSteps == 0 {
								return
							}
							ctrl.scrubAccum -= wholeSteps
							unit := step
							if mods&input.ModShift != 0 {
								unit = largeStep
							} else if mods&input.ModAlt != 0 {
								unit = roundToDecimals(0.1*step, min(decimalPlaces(step)+1, 10))
							}
							stepDelta := roundToDecimals(wholeSteps*unit, min(decimalPlaces(unit), 10))
							if stepDelta != 0 {
								stepBy(stepDelta)
							}
						}
						scrub = scrub.OnPan(ui.PanOpts{
							Disabled:   o.Disabled || o.ReadOnly,
							Cursor:     input.CursorResizeEW,
							DragCursor: input.CursorResizeEW,
							OnPan: func(ev *ui.PanEvent) {
								if ev == nil {
									return
								}
								switch ev.Phase {
								case ui.PanStart:
									if o.Disabled || o.ReadOnly {
										return
									}
									ctrl.scrubbing.Set(true)
									ctrl.scrubAccum = 0
									ctrl.scrubLastX = ev.StartX
								case ui.PanMove:
									if o.Disabled || o.ReadOnly {
										return
									}
									deltaX := float64(ev.WindowX - ctrl.scrubLastX)
									ctrl.scrubLastX = ev.WindowX
									applyScrubDelta(deltaX, ev.Mods)
								case ui.PanEnd:
									if !o.Disabled && !o.ReadOnly {
										deltaX := float64(ev.WindowX - ctrl.scrubLastX)
										ctrl.scrubLastX = ev.WindowX
										applyScrubDelta(deltaX, ev.Mods)
									}
									ctrl.scrubbing.Set(false)
									ctrl.scrubAccum = 0
								case ui.PanCancel:
									ctrl.scrubbing.Set(false)
									ctrl.scrubAccum = 0
								}
							},
						})
					} else {
						scrub = scrub.Collapsed()
					}

					return scrub
				}

				if render != nil {
					render(c, NumberInputParts{
						Root:         root,
						Input:        buildInput,
						IncrementBtn: buildInc,
						DecrementBtn: buildDec,
						ScrubHandle:  buildScrub,
						Text:         &ctrl.text,
						Value:        cur,
						CanIncrement: canInc,
						CanDecrement: canDec,
						Scrubbing:    scrubbing,
					})
				} else {
					buildDec().Body(func() {
						ui.Text(c, "-", o.Style)
					})
					buildInput()
					buildInc().Body(func() {
						ui.Text(c, "+", o.Style)
					})
				}
				sealed = true
			})
	})

	return root
}
