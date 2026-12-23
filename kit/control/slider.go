package control

import (
	"math"
	"strconv"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// SliderOpts configures a headless single-thumb Slider.
type SliderOpts struct {
	Min          float64
	Max          float64 // defaults to 100 when Min == 0 && Max == 0 && !HasMax
	HasMax       bool    // set true to explicitly pass Max: 0 when Min == 0
	Step         float64 // defaults to 1 when span > 1, or span/100 when 0 < span <= 1
	LargeStep    float64
	Orientation  focus.Orientation
	Inverted     bool
	Disabled     bool
	ReadOnly     bool
	Invalid      bool
	Label        string
	Description  string
	TestID       string
	DescribedBy  []*ui.Ref
	ErrorMessage []*ui.Ref
	ValueText    func(float64) string
	OnChange     func(float64)
	OnChangeEnd  func(float64)
}

// SliderParts exposes the pre-wired Root and lazy slot builders for a headless
// Slider. Track and Thumb create their nodes where they are called, so the
// caller owns nesting and child order (e.g. Thumb inside Track's Body). Each
// builder is idempotent and must be called during render; calls after render
// return the already-built (or zero) Handle. When Track is never built,
// pointer positions map onto Root's bounds instead.
type SliderParts struct {
	Root ui.Node
	// Track builds the measured, pointer-capturing track.
	Track func() ui.Node
	// Thumb builds the focusable RoleSlider thumb with keyboard stepping.
	Thumb    func() ui.Node
	Value    float64
	Fraction float32
	Dragging bool
	Disabled bool
}

// sliderGeom tracks live surface-space Refs used to map pointer positions to values.
type sliderGeom struct {
	trackRef  ui.Ref
	rootRef   ui.Ref
	trackLive bool
}

func (g *sliderGeom) bounds() (geom.RectF, bool) {
	if g.trackLive {
		if b, ok := g.trackRef.Bounds(); ok && (b.W > 0 || b.H > 0) {
			return b, true
		}
	}
	if b, ok := g.rootRef.Bounds(); ok && (b.W > 0 || b.H > 0) {
		return b, true
	}
	return geom.RectF{}, false
}

type sliderDragMem struct {
	sliderGeom
	dragging    ui.State[bool]
	fallbackVal ui.State[float64]
}

// Slider binds a continuous or stepped numeric value inside an isolated ui.Scope,
// returning the root ui.Handle. Root and Track receive pointer capture/drag
// handling; Thumb receives focus, keyboard stepping, cursor, and RoleSlider
// accessibility. A nil value uses internal state. With a nil render, a bare
// Track and Thumb are built.
func Slider(
	c *ui.Ctx,
	value *ui.State[float64],
	render func(c *ui.Ctx, parts SliderParts),
	opts ...SliderOpts,
) ui.Node {
	var o SliderOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	minVal, maxVal, step, largeStep := normalizeSliderRange(o.Min, o.Max, o.HasMax, o.Step, o.LargeStep)
	vertical := o.Orientation == focus.Vertical

	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		mem := ui.Use(c, func(m *sliderDragMem) {
			m.fallbackVal.Set(minVal)
		})
		valState := value
		if valState == nil {
			valState = &mem.fallbackVal
		}
		peekVal := func() float64 {
			return clampFloat64(valState.Peek(), minVal, maxVal)
		}

		curVal := clampFloat64(valState.Get(c), minVal, maxVal)
		dragging := mem.dragging.Get(c)
		if (o.Disabled || o.ReadOnly) && dragging {
			mem.dragging.Set(false)
			dragging = false
		}
		frac := valueToFraction(curVal, minVal, maxVal, o.Inverted)

		thumbRef := ui.Use[ui.Ref](c)
		parts := SliderParts{
			Root:     ui.Box(c),
			Value:    curVal,
			Fraction: frac,
			Dragging: dragging,
			Disabled: o.Disabled,
		}
		// Root's body runs the caller's render callback, so slot builders create
		// their nodes wherever the caller invokes them and a caller's
		// parts.Root.Body(...) composes rather than replaces.
		parts.Root.Body(func() {
			commitVal := func(next float64, fireEnd bool) {
				next = snapAndClampSlider(next, minVal, maxVal, step)
				if next != peekVal() {
					valState.Set(next)
					if o.OnChange != nil {
						o.OnChange(next)
					}
				}
				if fireEnd && o.OnChangeEnd != nil {
					o.OnChangeEnd(next)
				}
			}

			valueFromEvent := func(ev *ui.InputEvent) (float64, bool) {
				b, ok := mem.bounds()
				if !ok {
					return 0, false
				}
				u, ok := trackFractionFromPoint(b, ev.WindowX, ev.WindowY, vertical, o.Inverted)
				if !ok {
					return 0, false
				}
				return minVal + float64(u)*(maxVal-minVal), true
			}

			onDown := func(ev *ui.InputEvent) {
				if o.Disabled || o.ReadOnly || ev.Button != 0 {
					return
				}
				ev.SetCapture()
				ev.StopPropagation()
				ev.PreventDefault()
				thumbRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
				mem.dragging.Set(true)
				if v, ok := valueFromEvent(ev); ok {
					commitVal(v, false)
				}
			}
			onMove := func(ev *ui.InputEvent) {
				if !mem.dragging.Peek() {
					return
				}
				if o.Disabled || o.ReadOnly {
					ev.ReleaseCapture()
					mem.dragging.Set(false)
					return
				}
				ev.StopPropagation()
				if v, ok := valueFromEvent(ev); ok {
					commitVal(v, false)
				}
			}
			onUp := func(ev *ui.InputEvent) {
				if !mem.dragging.Peek() || ev.Button != 0 {
					return
				}
				ev.ReleaseCapture()
				ev.StopPropagation()
				mem.dragging.Set(false)
				if o.Disabled || o.ReadOnly {
					return
				}
				if v, ok := valueFromEvent(ev); ok {
					commitVal(v, true)
				} else if o.OnChangeEnd != nil {
					o.OnChangeEnd(peekVal())
				}
			}
			onCancel := func(ev *ui.InputEvent) {
				if !mem.dragging.Peek() {
					return
				}
				ev.ReleaseCapture()
				ev.StopPropagation()
				mem.dragging.Set(false)
				if !o.Disabled && !o.ReadOnly && o.OnChangeEnd != nil {
					o.OnChangeEnd(peekVal())
				}
			}
			pointer := ui.Input{
				Opaque:          true,
				OnPointerDown:   onDown,
				OnPointerMove:   onMove,
				OnPointerUp:     onUp,
				OnPointerCancel: onCancel,
			}

			parts.Root = parts.Root.
				Ref(&mem.rootRef).
				Input(pointer)
			if !o.Disabled {
				parts.Root = parts.Root.Cursor(input.CursorPointer)
			}

			var track, thumb ui.Node
			var trackBuilt, thumbBuilt, sealed bool
			parts.Track = func() ui.Node {
				if trackBuilt || sealed {
					return track
				}
				trackBuilt = true
				track = ui.Box(c).
					Ref(&mem.trackRef).
					Input(pointer)
				if !o.Disabled {
					track = track.Cursor(input.CursorPointer)
				}
				return track
			}
			parts.Thumb = func() ui.Node {
				if thumbBuilt || sealed {
					return thumb
				}
				thumbBuilt = true
				thumb = wireSliderThumb(ui.Box(c).Ref(thumbRef), sliderThumbConfig{
					label:        o.Label,
					description:  o.Description,
					testID:       o.TestID,
					invalid:      o.Invalid,
					describedBy:  o.DescribedBy,
					errorMessage: o.ErrorMessage,
					valueText:    o.ValueText,
					minVal:       minVal,
					maxVal:       maxVal,
					curVal:       curVal,
					step:         step,
					largeStep:    largeStep,
					vertical:     vertical,
					inverted:     o.Inverted,
					disabled:     o.Disabled,
					readOnly:     o.ReadOnly,
					pointer:      pointer,
					setVal:       func(next float64) { commitVal(next, true) },
					peekVal:      peekVal,
				})
				return thumb
			}

			if render != nil {
				render(c, parts)
			} else {
				parts.Track()
				parts.Thumb()
			}
			sealed = true
			mem.trackLive = trackBuilt
		})
		root = parts.Root
	})
	return root
}

// RangeSliderOpts configures a headless dual-thumb RangeSlider.
type RangeSliderOpts struct {
	Min          float64
	Max          float64 // defaults to 100 when Min == 0 && Max == 0 && !HasMax
	HasMax       bool    // set true to explicitly pass Max: 0 when Min == 0
	Step         float64 // defaults to 1 when span > 1, or span/100 when 0 < span <= 1
	LargeStep    float64
	MinGap       float64
	Orientation  focus.Orientation
	Inverted     bool
	Disabled     bool
	ReadOnly     bool
	Invalid      bool
	Label        string
	LowLabel     string
	HighLabel    string
	Description  string
	TestID       string
	DescribedBy  []*ui.Ref
	ErrorMessage []*ui.Ref
	ValueText    func(float64) string
	OnChange     func(low, high float64)
	OnChangeEnd  func(low, high float64)
}

// RangeSliderParts exposes the pre-wired Root and lazy slot builders for a
// headless RangeSlider. Track, LowThumb, and HighThumb create their nodes
// where they are called (idempotent within a build), so the caller owns
// nesting and child order.
type RangeSliderParts struct {
	Root         ui.Node
	Track        func() ui.Node
	LowThumb     func() ui.Node
	HighThumb    func() ui.Node
	Low          float64
	High         float64
	LowFraction  float32
	HighFraction float32
	DraggingLow  bool
	DraggingHigh bool
	Disabled     bool
}

type rangeDragTarget uint8

const (
	rangeDragNone rangeDragTarget = iota
	rangeDragLow
	rangeDragHigh
)

type rangeSliderMem struct {
	sliderGeom
	activeThumb  rangeDragTarget
	draggingLow  ui.State[bool]
	draggingHigh ui.State[bool]
	fallbackLow  ui.State[float64]
	fallbackHigh ui.State[float64]
}

// RangeSlider binds dual lower/upper bounds inside an isolated ui.Scope, returning
// the root ui.Handle. Track clicks jump the nearest thumb; dragging clamps each
// thumb against Min, Max, and MinGap; LowThumb and HighThumb expose independent
// RoleSlider accessibility and keyboard controls. Nil low/high states use
// internal state. With a nil render, a bare Track and both thumbs are built.
func RangeSlider(
	c *ui.Ctx,
	low, high *ui.State[float64],
	render func(c *ui.Ctx, parts RangeSliderParts),
	opts ...RangeSliderOpts,
) ui.Node {
	var o RangeSliderOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	minVal, maxVal, step, largeStep := normalizeSliderRange(o.Min, o.Max, o.HasMax, o.Step, o.LargeStep)
	minGap := clampFloat64(o.MinGap, 0, maxVal-minVal)
	vertical := o.Orientation == focus.Vertical

	lowLabel := o.LowLabel
	if lowLabel == "" {
		if o.Label != "" {
			lowLabel = o.Label + " minimum"
		} else {
			lowLabel = "Minimum"
		}
	}
	highLabel := o.HighLabel
	if highLabel == "" {
		if o.Label != "" {
			highLabel = o.Label + " maximum"
		} else {
			highLabel = "Maximum"
		}
	}

	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		mem := ui.Use(c, func(m *rangeSliderMem) {
			m.fallbackLow.Set(minVal)
			m.fallbackHigh.Set(maxVal)
		})
		lowSt := low
		if lowSt == nil {
			lowSt = &mem.fallbackLow
		}
		highSt := high
		if highSt == nil {
			highSt = &mem.fallbackHigh
		}

		curLow := clampFloat64(lowSt.Get(c), minVal, maxVal-minGap)
		curHigh := clampFloat64(highSt.Get(c), curLow+minGap, maxVal)
		dragLow := mem.draggingLow.Get(c)
		dragHigh := mem.draggingHigh.Get(c)
		if (o.Disabled || o.ReadOnly) && (mem.activeThumb != rangeDragNone || dragLow || dragHigh) {
			mem.activeThumb = rangeDragNone
			if dragLow {
				mem.draggingLow.Set(false)
				dragLow = false
			}
			if dragHigh {
				mem.draggingHigh.Set(false)
				dragHigh = false
			}
		}

		lowRef := ui.Use[ui.Ref](c)
		highRef := ui.Use[ui.Ref](c)
		parts := RangeSliderParts{
			Root:         ui.Box(c),
			Low:          curLow,
			High:         curHigh,
			LowFraction:  valueToFraction(curLow, minVal, maxVal, o.Inverted),
			HighFraction: valueToFraction(curHigh, minVal, maxVal, o.Inverted),
			DraggingLow:  dragLow,
			DraggingHigh: dragHigh,
			Disabled:     o.Disabled,
		}
		parts.Root.Access(ui.Access{
			Role:        input.RoleGroup,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
		}).Body(func() {
			peekBounds := func() (float64, float64) {
				l := clampFloat64(lowSt.Peek(), minVal, maxVal-minGap)
				h := clampFloat64(highSt.Peek(), l+minGap, maxVal)
				return l, h
			}

			commitLow := func(next float64, fireEnd bool) {
				prevL, curH := peekBounds()
				next = snapAndClampSlider(next, minVal, curH-minGap, step)
				if next != prevL {
					lowSt.Set(next)
					if o.OnChange != nil {
						o.OnChange(next, curH)
					}
				}
				if fireEnd && o.OnChangeEnd != nil {
					o.OnChangeEnd(next, curH)
				}
			}

			commitHigh := func(next float64, fireEnd bool) {
				curL, prevH := peekBounds()
				next = snapAndClampSlider(next, curL+minGap, maxVal, step)
				if next != prevH {
					highSt.Set(next)
					if o.OnChange != nil {
						o.OnChange(curL, next)
					}
				}
				if fireEnd && o.OnChangeEnd != nil {
					o.OnChangeEnd(curL, next)
				}
			}

			valueFromEvent := func(ev *ui.InputEvent) (float64, bool) {
				b, ok := mem.bounds()
				if !ok {
					return 0, false
				}
				u, ok := trackFractionFromPoint(b, ev.WindowX, ev.WindowY, vertical, o.Inverted)
				if !ok {
					return 0, false
				}
				return minVal + float64(u)*(maxVal-minVal), true
			}

			beginDrag := func(target rangeDragTarget, ev *ui.InputEvent) {
				if o.Disabled || o.ReadOnly || ev.Button != 0 {
					return
				}
				ev.SetCapture()
				ev.StopPropagation()
				ev.PreventDefault()
				v, hasVal := valueFromEvent(ev)
				if target == rangeDragNone {
					if !hasVal {
						return
					}
					curL, curH := peekBounds()
					dLow := math.Abs(v - curL)
					dHigh := math.Abs(v - curH)
					if dHigh < dLow || (dHigh == dLow && v >= curH) {
						target = rangeDragHigh
					} else {
						target = rangeDragLow
					}
				}
				mem.activeThumb = target
				if target == rangeDragLow {
					mem.draggingLow.Set(true)
					lowRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
					if hasVal {
						commitLow(v, false)
					}
				} else {
					mem.draggingHigh.Set(true)
					highRef.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})
					if hasVal {
						commitHigh(v, false)
					}
				}
			}

			onMove := func(ev *ui.InputEvent) {
				if mem.activeThumb == rangeDragNone {
					return
				}
				if o.Disabled || o.ReadOnly {
					mem.activeThumb = rangeDragNone
					ev.ReleaseCapture()
					mem.draggingLow.Set(false)
					mem.draggingHigh.Set(false)
					return
				}
				ev.StopPropagation()
				v, ok := valueFromEvent(ev)
				if !ok {
					return
				}
				if mem.activeThumb == rangeDragLow {
					commitLow(v, false)
				} else {
					commitHigh(v, false)
				}
			}

			endDrag := func(ev *ui.InputEvent, applyPoint bool) {
				if mem.activeThumb == rangeDragNone || (applyPoint && ev.Button != 0) {
					return
				}
				target := mem.activeThumb
				mem.activeThumb = rangeDragNone
				ev.ReleaseCapture()
				ev.StopPropagation()
				mem.draggingLow.Set(false)
				mem.draggingHigh.Set(false)
				if o.Disabled || o.ReadOnly {
					return
				}
				if applyPoint {
					if v, ok := valueFromEvent(ev); ok {
						if target == rangeDragLow {
							commitLow(v, true)
						} else {
							commitHigh(v, true)
						}
						return
					}
				}
				if o.OnChangeEnd != nil {
					curL, curH := peekBounds()
					o.OnChangeEnd(curL, curH)
				}
			}
			onUp := func(ev *ui.InputEvent) { endDrag(ev, true) }
			onCancel := func(ev *ui.InputEvent) { endDrag(ev, false) }
			pointerFor := func(target rangeDragTarget) ui.Input {
				return ui.Input{
					Opaque:          true,
					OnPointerDown:   func(ev *ui.InputEvent) { beginDrag(target, ev) },
					OnPointerMove:   onMove,
					OnPointerUp:     onUp,
					OnPointerCancel: onCancel,
				}
			}
			trackPointer := pointerFor(rangeDragNone)

			parts.Root = parts.Root.
				Ref(&mem.rootRef).
				Input(trackPointer)
			if !o.Disabled {
				parts.Root = parts.Root.Cursor(input.CursorPointer)
			}

			var track, lowThumb, highThumb ui.Node
			var trackBuilt, lowBuilt, highBuilt, sealed bool
			parts.Track = func() ui.Node {
				if trackBuilt || sealed {
					return track
				}
				trackBuilt = true
				track = ui.Box(c).
					Ref(&mem.trackRef).
					Input(trackPointer)
				if !o.Disabled {
					track = track.Cursor(input.CursorPointer)
				}
				return track
			}
			parts.LowThumb = func() ui.Node {
				if lowBuilt || sealed {
					return lowThumb
				}
				lowBuilt = true
				lowThumb = wireSliderThumb(ui.Box(c).Ref(lowRef), sliderThumbConfig{
					label:        lowLabel,
					description:  o.Description,
					invalid:      o.Invalid,
					describedBy:  o.DescribedBy,
					errorMessage: o.ErrorMessage,
					valueText:    o.ValueText,
					minVal:       minVal,
					maxVal:       curHigh - minGap,
					curVal:       curLow,
					step:         step,
					largeStep:    largeStep,
					vertical:     vertical,
					inverted:     o.Inverted,
					disabled:     o.Disabled,
					readOnly:     o.ReadOnly,
					pointer:      pointerFor(rangeDragLow),
					setVal:       func(next float64) { commitLow(next, true) },
					peekVal:      func() float64 { l, _ := peekBounds(); return l },
				})
				return lowThumb
			}
			parts.HighThumb = func() ui.Node {
				if highBuilt || sealed {
					return highThumb
				}
				highBuilt = true
				highThumb = wireSliderThumb(ui.Box(c).Ref(highRef), sliderThumbConfig{
					label:        highLabel,
					description:  o.Description,
					invalid:      o.Invalid,
					describedBy:  o.DescribedBy,
					errorMessage: o.ErrorMessage,
					valueText:    o.ValueText,
					minVal:       curLow + minGap,
					maxVal:       maxVal,
					curVal:       curHigh,
					step:         step,
					largeStep:    largeStep,
					vertical:     vertical,
					inverted:     o.Inverted,
					disabled:     o.Disabled,
					readOnly:     o.ReadOnly,
					pointer:      pointerFor(rangeDragHigh),
					setVal:       func(next float64) { commitHigh(next, true) },
					peekVal:      func() float64 { _, h := peekBounds(); return h },
				})
				return highThumb
			}

			if render != nil {
				render(c, parts)
			} else {
				parts.Track()
				parts.LowThumb()
				parts.HighThumb()
			}
			sealed = true
			mem.trackLive = trackBuilt
		})
		root = parts.Root
	})
	return root
}

type sliderThumbConfig struct {
	label        string
	description  string
	testID       string
	invalid      bool
	describedBy  []*ui.Ref
	errorMessage []*ui.Ref
	valueText    func(float64) string
	minVal       float64
	maxVal       float64
	curVal       float64
	step         float64
	largeStep    float64
	vertical     bool
	inverted     bool
	disabled     bool
	readOnly     bool
	pointer      ui.Input
	setVal       func(float64)
	peekVal      func() float64
}

func wireSliderThumb(h ui.Node, cfg sliderThumbConfig) ui.Node {
	var states input.AccessStates
	if cfg.disabled {
		states |= input.AccessDisabled
	} else {
		states |= input.AccessFocusable
	}
	if cfg.readOnly {
		states |= input.AccessReadOnly
	}
	if cfg.invalid {
		states |= input.AccessInvalid
	}
	if cfg.vertical {
		states |= input.AccessVertical
	} else {
		states |= input.AccessHorizontal
	}
	var errMsg []*ui.Ref
	if cfg.invalid {
		errMsg = cfg.errorMessage
	}

	var actions input.AccessActions
	if !cfg.disabled && !cfg.readOnly {
		actions = input.ActionIncrement | input.ActionDecrement | input.ActionSetValue
	}

	var valueStr string
	if cfg.valueText != nil {
		valueStr = cfg.valueText(cfg.curVal)
	}

	h = h.
		Focusable().
		Disabled(cfg.disabled).
		Access(ui.Access{
			Role:         input.RoleSlider,
			Label:        cfg.label,
			Value:        valueStr,
			Description:  cfg.description,
			TestID:       cfg.testID,
			DescribedBy:  cfg.describedBy,
			ErrorMessage: errMsg,
			States:       states,
			Actions:      actions,
			Min:          cfg.minVal,
			Max:          cfg.maxVal,
			Now:          cfg.curVal,
			Step:         cfg.step,
			OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
				if cfg.disabled || cfg.readOnly {
					return false
				}
				switch kind {
				case input.AccessIncrement:
					cfg.setVal(cfg.peekVal() + cfg.step)
					return true
				case input.AccessDecrement:
					cfg.setVal(cfg.peekVal() - cfg.step)
					return true
				case input.AccessSetValue:
					if ev.Text == "" {
						return false
					}
					parsed, err := strconv.ParseFloat(ev.Text, 64)
					if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
						return false
					}
					cfg.setVal(parsed)
					return true
				}
				return false
			},
		}).
		Input(cfg.pointer).
		OnKeyDown(func(ev *ui.InputEvent) {
			if cfg.disabled || cfg.readOnly || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
				return
			}
			cur := cfg.peekVal()
			dir := float64(1)
			if cfg.inverted {
				dir = -1
			}
			switch ev.Key {
			case input.KeyRight:
				cfg.setVal(cur + dir*cfg.step)
				ev.StopPropagation()
			case input.KeyLeft:
				cfg.setVal(cur - dir*cfg.step)
				ev.StopPropagation()
			case input.KeyUp:
				if cfg.vertical {
					cfg.setVal(cur + dir*cfg.step)
				} else {
					cfg.setVal(cur + cfg.step)
				}
				ev.StopPropagation()
			case input.KeyDown:
				if cfg.vertical {
					cfg.setVal(cur - dir*cfg.step)
				} else {
					cfg.setVal(cur - cfg.step)
				}
				ev.StopPropagation()
			case input.KeyPageUp:
				cfg.setVal(cur + cfg.largeStep)
				ev.StopPropagation()
			case input.KeyPageDown:
				cfg.setVal(cur - cfg.largeStep)
				ev.StopPropagation()
			case input.KeyHome:
				cfg.setVal(cfg.minVal)
				ev.StopPropagation()
			case input.KeyEnd:
				cfg.setVal(cfg.maxVal)
				ev.StopPropagation()
			}
		})
	if !cfg.disabled {
		h = h.Cursor(input.CursorPointer)
	}
	return h
}

func normalizeSliderRange(minVal, maxVal float64, hasMax bool, step, largeStep float64) (outMin, outMax, outStep, outLarge float64) {
	if minVal == 0 && maxVal == 0 && !hasMax {
		maxVal = 100
	}
	if maxVal < minVal {
		maxVal = minVal
	}
	span := maxVal - minVal
	if step <= 0 {
		if span > 0 && span <= 1 {
			step = span / 100
		} else {
			step = 1
		}
	}
	if largeStep <= 0 {
		if span <= 0 {
			largeStep = step
		} else if step*10 <= span {
			largeStep = step * 10
		} else {
			largeStep = max(step, span*0.1)
			if largeStep > span {
				largeStep = span
			}
		}
	}
	return minVal, maxVal, step, largeStep
}

func clampFloat64(v, minVal, maxVal float64) float64 {
	if math.IsNaN(v) {
		return minVal
	}
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func snapAndClampSlider(v, minVal, maxVal, step float64) float64 {
	v = clampFloat64(v, minVal, maxVal)
	if step > 0 {
		steps := math.Round((v - minVal) / step)
		v = clampFloat64(minVal+steps*step, minVal, maxVal)
	}
	return v
}

func valueToFraction(v, minVal, maxVal float64, inverted bool) float32 {
	span := maxVal - minVal
	if span <= 0 {
		if inverted {
			return 1
		}
		return 0
	}
	f := float32((v - minVal) / span)
	if f < 0 {
		f = 0
	} else if f > 1 {
		f = 1
	}
	if inverted {
		f = 1 - f
	}
	return f
}

func trackFractionFromPoint(bounds geom.RectF, wx, wy float32, vertical, inverted bool) (float32, bool) {
	var u float32
	if vertical {
		if bounds.H <= 0 {
			return 0, false
		}
		u = (wy - float32(bounds.Y)) / float32(bounds.H)
	} else {
		if bounds.W <= 0 {
			return 0, false
		}
		u = (wx - float32(bounds.X)) / float32(bounds.W)
	}
	if u < 0 {
		u = 0
	} else if u > 1 {
		u = 1
	}
	if inverted {
		u = 1 - u
	}
	return u, true
}
