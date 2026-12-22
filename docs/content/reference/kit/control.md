+++
title = "kit/control Reference"
nav_title = "kit/control"
description = "Exhaustive API reference for ekesti.dev/etch/kit/control: buttons, links, toggles, switches, checkboxes, radio groups, sliders, progress/meter, disclosures/accordions, ObservedText, FormField, ColorPicker, Calendar, and DatePicker."
+++

# `kit/control`

`import "ekesti.dev/etch/kit/control"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Headless interactive controls, gauges, collapsible disclosures, channel-observed text leaves, form field coordinators, HSV/Alpha color pickers, and single/range calendars and date pickers. Pure math/calendar helpers (`GroupCheckState`, `ClassifyMeter`, `HSVToRGB`, `RGBToHSV`, `FormatHexRGBA`, `MonthGrid`, `NormalizeDate`, `NormalizeMonth`) are side-effect-free and :badge[Goroutine-safe]{variant="tip"}.

## When to Choose Each Control

| Need | Widget | Pattern | Keyboard / Activation |
| :--- | :--- | :--- | :--- |
| Trigger an action or toolbar command | `Button` | Direct Node | Click, middle-click (`OnPress`), :kbd[Enter], :kbd[Space], `AccessPress` |
| Pressed/unpressed toolbar toggle | `ToggleButton` | Scoped Callback | Click, :kbd[Enter], :kbd[Space], `AccessPress` (`RoleToggleButton`) |
| Navigate to a route or external URL | `Link` | Direct Node | Click, middle-click (`OnPress`), :kbd[Enter], `AccessPress` (**not** :kbd[Space]) |
| Binary on/off setting (immediate effect) | `Switch` | Scoped Callback | Click, :kbd[Enter], :kbd[Space], `AccessPress` (`RoleSwitch`) |
| Binary checkbox or custom toggle role | `Toggle` | Scoped Callback | Click, :kbd[Enter], :kbd[Space], `AccessPress` (`RoleCheckBox` default) |
| Tri-state checkbox (`Unchecked`/`Checked`/`Mixed`) | `Checkbox` | Scoped Callback | Click, :kbd[Space], `AccessPress` (optional `AllowMixedCycle`) |
| Multi-select checkbox set with aggregate state | `CheckboxGroup[T]` + `GroupCheckState[T]` | Scoped Callback | Bound to `*focus.SelectionModel[T]` |
| Mutually exclusive single choice (list/stack) | `RadioGroup[T]` | Scoped Callback | Roving Arrows select immediately (unless `ReadOnly`), :kbd[Home]/:kbd[End] |
| Single value or dual-bound numeric range | `Slider` / `RangeSlider` | Lazy `*Parts` | Drag capture, Arrows (`Step`), :kbd[PageUp]/:kbd[PageDown] (`LargeStep`), :kbd[Home]/:kbd[End] |
| Task completion vs scalar threshold gauge | `Progress` / `Meter` (+ `ClassifyMeter`) | Direct Node | Display-only (`RoleProgress` / `RoleMeter`) |
| Live formatted text driven by an L1 `ui.Channel` | `ObservedText` | Direct Node | 1-node isolated `ui.Scope` calling `ch.Observe(c)` |
| Single collapsible section vs multi-section group | `Disclosure` / `Accordion[T]` | Scoped Callback | `RoleDisclosure` + `Controls`, `Presence` transition, optional `Fold: true` |
| Coordinate label, control, hint, and live error | `FormField` | Lazy `*Parts` | Label click focuses bound control; `DescribedBy`/`ErrorMessage`/`RoleAlert` |
| Interactive HSV + optional Alpha color selection | `ColorPicker` | Lazy `*Parts` | Immediate `OnPan` (`Slop: -1`) + fine/coarse arrow keys |
| Inline month grid vs anchored popup date picker | `Calendar` / `DatePicker` | Scoped Callback | Single date or inclusive `DateRange`, 2D arrow/:kbd[PageUp]/:kbd[PageDown] grid |

## Key Options & Mechanics

### Buttons, Links & Toggles

::param-field
+++
name = "ButtonOpts.PreserveFocus / ToggleButtonOpts.PreserveFocus"
type = "bool"
lang = "go"
default = "false"
+++
Calls `h.PreserveFocus()` on the button node so pointer clicks do not steal focus from an active editor or input (ideal for formatting toolbars).
::

::param-field
+++
name = "ButtonOpts.OnPress / LinkOpts.OnPress"
type = "func(*ui.InputEvent)"
lang = "go"
+++
Runs before `onClick` / `onNavigate` with the activating event (primary click, middle click, :kbd[Enter]/:kbd[Space], or a zero `*ui.InputEvent` for AT `AccessPress`) so callers can inspect modifiers or pointer button (e.g. `ModPrimary`/middle-click open-in-new-window). `onClick` may be `nil` when `OnPress` handles activation.
::

::param-field
+++
name = "CheckboxOpts.AllowMixedCycle"
type = "bool"
lang = "go"
default = "false"
+++
When `false`, activating `CheckMixed` transitions to `CheckChecked` and toggles between `CheckChecked` and `CheckUnchecked`. When `true`, cycles `CheckUnchecked -> CheckChecked -> CheckMixed -> CheckUnchecked`.
::

::param-field
+++
name = "RadioGroupOpts[T].Orientation / NoLoop / Dir / Segment"
type = "focus.Orientation / bool / ui.Dir / bool"
lang = "go"
default = "focus.Horizontal / false / ui.DirAuto / false"
+++
`DirAuto` inherits `c.Env().RightToLeft`. `Segment: true` adds `input.AccessSegment` to items. `Container func(*ui.Ctx) ui.Node` overrides the default `Row`/`Col` root container.
::

### `Slider` & `RangeSlider`

::param-field
+++
name = "Min / Max / HasMax"
type = "float64 / float64 / bool"
lang = "go"
default = "0 / 100 (when Min==0 && Max==0 && !HasMax)"
+++
Numeric bounds. Set `HasMax: true` to explicitly pass `Max: 0` when `Min == 0`.
::

::param-field
+++
name = "Step / LargeStep"
type = "float64"
lang = "go"
default = "1 (span > 1) or span/100 (0 < span <= 1)"
+++
Keyboard arrow step and :kbd[PageUp]/:kbd[PageDown] step increments. `RangeSliderOpts` adds `MinGap float64` (minimum separation between `low` and `high`), `LowLabel`, and `HighLabel`.
::

::param-field
+++
name = "SliderParts / RangeSliderParts"
type = "lazy slot builders"
lang = "go"
+++
`Track()`, `Thumb()` (or `LowThumb()` / `HighThumb()`) create nodes where invoked and are idempotent within a build pass. If `Track()` is never called, pointer positions map onto `Root`'s bounds. Nil `*ui.State[float64]` parameters use scope-retained internal state; a nil `render` builds bare default track and thumbs.
::

### `Progress` & `Meter`

- **`Progress`**: Default bounds are `[0, 100]` when `Min == 0 && Max == 0`. Setting `Indeterminate: true` emits `Now = Min - 1` per platform AT convention.
- **`Meter` & `ClassifyMeter`**: Default bounds are `[0, 100]` when `Min == 0 && Max == 0`. Thresholds `Low`, `High`, and `Optimum` require `HasLow: true` / `HasHigh: true` / `HasOptimum: true` (otherwise defaulting to `Min`, `Max`, and `(Min+Max)*0.5`). `ClassifyMeter` implements HTML `<meter>` optimum-region classification (`MeterOptimum`, `MeterSuboptimum`, `MeterCritical`).

### `Disclosure`, `Accordion[T]` & `ObservedText`

::param-field
+++
name = "DisclosureOpts.Fold / AccordionOpts[T].Fold"
type = "bool"
lang = "go"
default = "false"
+++
Smoothly animates clipped layout height (`ClipRect`, `H(Px(natH * p))`) during enter/exit by observing `ps.Progress` inside a tiny 2-node `ui.Scope` while wrapping the panel body in `ui.Memo(c, bodyGen, ...)` with an `OnLayout` natural-height probe. Heavy panel subtrees rebuild **zero times** during 120–144 Hz folding and snap cleanly under `ReduceMotion`.
::

::param-field
+++
name = "DisclosureOpts.Transition / KeepMounted"
type = "ui.TransitionSpec / bool"
lang = "go"
default = "instant / false"
+++
Forwarded to `ui.Presence`. When `KeepMounted: true`, the closed panel stays mounted and receives `.Collapsed()` so internal focus/scroll/input state survives collapse.
::

::param-field
+++
name = "AccordionOpts[T].Multiple / Collapsible"
type = "bool"
lang = "go"
default = "false / false"
+++
`Multiple: false` enforces single-open; `Collapsible: true` permits closing the last open section. `AccordionItemParts.RenderContent(c, body)` mounts each section's `DisclosureState`-driven panel.
::

::param-field
+++
name = "ObservedText"
type = "func(*ui.Ctx, ui.Channel, func(float32) string, ...ObservedTextOpts) ui.Node"
lang = "go"
+++
Wraps a single `ui.Text` leaf inside an isolated 1-node `ui.Scope` subscribing via `ch.Observe(c)`. Prevents `l2_anim_heavy_scope` warnings when rendering rolling counters, percentages, or scroll readouts. Defaults to `"%.0f"` when `format == nil`, inherits `ui.EnvTextStyle()` and `ui.EnvFg()` when `Style`/`Color` are zero, and returns the outer container `ui.Node` for layout styling.
::

### `FormField`

::param-field
+++
name = "FormFieldOpts"
type = "struct"
lang = "go"
+++
`Label` names the `RoleGroup` root; `Description` and `Error` enable `HasDescription`/`HasError` (a non-empty `Error` also forces `Invalid = true`). Non-empty `Error` transitions emit `c.Alert` unless `NoLiveError: true`. `LabelText`, `DescriptionText`, and `ErrorText` mirror the strings onto `FormFieldParts` so callers avoid duplicating copy.
::

::param-field
+++
name = "FormFieldParts.BindControl"
type = "func(ui.Node) ui.Node"
lang = "go"
+++
Attaches `ControlRef`, links `DescRef` via `AddDescribedBy`, links `ErrorRef` via `AddErrorMessage` + `SetInvalid`, and wires `Label()` clicks to focus the control. When `opts.Label == ""`, call `p.Label()` **before** `p.BindControl(...)` so the lazily allocated `LabelRef` is wired via `DescribedBy`.
::

### `ColorPicker`

- Uses immediate-response `Node.OnPan` (`Slop: -1`) and `ui.Canvas.FillBrush` GPU gradients on lazy slots `SVPlane()`, `HueBar()`, and optional `AlphaBar()` (`ShowAlpha: true`; returns a zero `ui.Node{}` when `ShowAlpha == false`).
- Preserves internal hue and saturation when `Val` or `Alpha` drops to `0`.
- **Keyboard stepping:** `SVPlane` arrows `±0.05` (:kbd[Shift]: `±0.01`); `HueBar` (`0..360`) arrows `±5°` (:kbd[Shift]: `±1°`); `AlphaBar` (`0..1`) arrows `±0.05` (:kbd[Shift]: `±0.01`); :kbd[Home] / :kbd[End] jump to bounds.
- **Color helpers:** `HSVToRGB(h, s, v, a)` returns premultiplied `ui.Color`; `RGBToHSV(c)` un-premultiplies to `h ∈ [0, 360), s ∈ [0, 1], v ∈ [0, 1]`; `FormatHexRGBA(c)` formats uppercase `#RRGGBBAA` straight-alpha hex.

### `Calendar` & `DatePicker`

::param-field
+++
name = "Mode / Selected / Range"
type = "CalendarMode / *ui.State[time.Time] / *ui.State[DateRange]"
lang = "go"
default = "CalendarSingle"
+++
`CalendarSingle` selects one normalized UTC midnight date; `CalendarRange` selects an inclusive `DateRange{Start, End}` (zero bound means unset). Nil state pointers fall back to internal scope state.
::

::param-field
+++
name = "WeekStart / MinDate / MaxDate / IsDisabled / Today"
type = "time.Weekday / time.Time / func(time.Time) bool"
lang = "go"
default = "time.Sunday"
+++
First column weekday (`MonthGrid` builds a `[6][7]time.Time` UTC midnight grid), inclusive selectable bounds, custom disable predicate, and explicit `Today` override for deterministic testing.
::

::param-field
+++
name = "DatePickerOpts.Anchor / FormatDate / Placeholder / Label"
type = "ui.AnchorOpts / func(time.Time) string / string"
lang = "go"
default = 'AnchorBottom+Start (Offset 4, Margin 8) / "2006-01-02" / "Select date" / "Choose date"'
+++
`DatePicker` composes a trigger button and an anchored `Calendar` popup via `Node.Portal`, closes automatically on single selection or completed range, dismisses on :kbd[Escape] or outside click, and restores focus to the trigger.
::

- **`Calendar` keyboard navigation:** :kbd[←] / :kbd[→] `±1` day, :kbd[↑] / :kbd[↓] `±7` days, :kbd[Home] / :kbd[End] start/end of week, :kbd[PageUp] / :kbd[PageDown] previous/next month (:kbd[Shift] for year), :kbd[Enter] / :kbd[Space] select focused date, :kbd[Escape] invokes `OnEscape`.

## Exhaustive API Surface

```go [kit_control.go]
package control // import "ekesti.dev/etch/kit/control"

// Enums & Constants
type CheckState uint8
const (
	CheckUnchecked CheckState = iota
	CheckChecked
	CheckMixed
)

type MeterStatus uint8
const (
	MeterOptimum MeterStatus = iota
	MeterSuboptimum
	MeterCritical
)

type CalendarMode uint8
const (
	CalendarSingle CalendarMode = iota
	CalendarRange
)

// Widget Functions
func Button(c *ui.Ctx, onClick func(), opts ...ButtonOpts) ui.Node
func ToggleButton(c *ui.Ctx, pressed *ui.State[bool], render func(c *ui.Ctx, h ui.Node, pressed bool), opts ...ToggleButtonOpts) ui.Node
func Link(c *ui.Ctx, onNavigate func(), opts ...LinkOpts) ui.Node
func Toggle(c *ui.Ctx, checked *ui.State[bool], render func(c *ui.Ctx, h ui.Node, on bool), opts ...ToggleOpts) ui.Node
func Switch(c *ui.Ctx, checked *ui.State[bool], render func(c *ui.Ctx, h ui.Node, on bool), opts ...SwitchOpts) ui.Node
func Checkbox(c *ui.Ctx, state *ui.State[CheckState], render func(c *ui.Ctx, h ui.Node, st CheckState), opts ...CheckboxOpts) ui.Node
func CheckboxGroup[T any](c *ui.Ctx, sel *focus.SelectionModel[T], items []T, render func(c *ui.Ctx, h ui.Node, item T, checked bool), opts ...CheckboxGroupOpts[T]) ui.Node
func RadioGroup[T any](c *ui.Ctx, active *ui.State[T], items []T, render func(c *ui.Ctx, h ui.Node, item T, st RadioItemState), opts ...RadioGroupOpts[T]) ui.Node
func Slider(c *ui.Ctx, value *ui.State[float64], render func(c *ui.Ctx, parts SliderParts), opts ...SliderOpts) ui.Node
func RangeSlider(c *ui.Ctx, low, high *ui.State[float64], render func(c *ui.Ctx, parts RangeSliderParts), opts ...RangeSliderOpts) ui.Node
func Progress(c *ui.Ctx, value float64, opts ...ProgressOpts) ui.Node
func Meter(c *ui.Ctx, value float64, opts ...MeterOpts) ui.Node
func Disclosure(c *ui.Ctx, open *ui.State[bool], renderTrigger func(c *ui.Ctx, h ui.Node, open bool), renderContent func(c *ui.Ctx, h ui.Node, st DisclosureState), opts ...DisclosureOpts) ui.Node
func Accordion[T any](c *ui.Ctx, openItems *ui.State[[]T], items []T, renderItem func(c *ui.Ctx, item T, parts AccordionItemParts), opts ...AccordionOpts[T]) ui.Node
func ObservedText(c *ui.Ctx, ch ui.Channel, format func(float32) string, opts ...ObservedTextOpts) ui.Node
func FormField(c *ui.Ctx, render func(c *ui.Ctx, p FormFieldParts), opts ...FormFieldOpts) ui.Node
func ColorPicker(c *ui.Ctx, color *ui.State[ui.Color], render func(c *ui.Ctx, parts ColorPickerParts), opts ...ColorPickerOpts) ui.Node
func Calendar(c *ui.Ctx, opts ...CalendarOpts) ui.Node
func DatePicker(c *ui.Ctx, opts ...DatePickerOpts) ui.Node

// Pure Helpers (Goroutine-safe)
func GroupCheckState[T any](sel *focus.SelectionModel[T], items []T, disabled func(T) bool) CheckState
func ClassifyMeter(val float64, opts MeterOpts) MeterStatus
func HSVToRGB(h, s, v, a float32) ui.Color
func RGBToHSV(c ui.Color) (h, s, v float32)
func FormatHexRGBA(c ui.Color) string
func MonthGrid(month time.Time, weekStart time.Weekday) [6][7]time.Time
func NormalizeDate(t time.Time) time.Time
func NormalizeMonth(t time.Time) time.Time

// Options & Parts Structs
type ButtonOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Role                                     input.AccessRole
	States                                   input.AccessStates
	Disabled, Busy                           bool
	PreserveFocus, StopPropagation           bool
	DescribedBy                              []*ui.Ref
	OnAction                                 func(input.AccessActionKind)
	OnPress                                  func(*ui.InputEvent)
}

type ToggleButtonOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled, PreserveFocus, StopPropagation bool
	DescribedBy                              []*ui.Ref
	OnChange                                 func(bool)
}

type LinkOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled                                 bool
	Current                                  input.AccessCurrent
	DescribedBy                              []*ui.Ref
	OnPress                                  func(*ui.InputEvent)
}

type ToggleOpts struct {
	Role                                     input.AccessRole
	Label, Description, TestID, KeyShortcuts string
	Disabled, ReadOnly, Invalid              bool
	DescribedBy, ErrorMessage                []*ui.Ref
	OnChange                                 func(bool)
}

type SwitchOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled, ReadOnly, Invalid              bool
	DescribedBy, ErrorMessage                []*ui.Ref
	OnChange                                 func(bool)
}

type CheckboxOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled, ReadOnly, Invalid              bool
	DescribedBy, ErrorMessage                []*ui.Ref
	AllowMixedCycle                          bool
	OnChange                                 func(CheckState)
}

type CheckboxGroupOpts[T any] struct {
	Orientation                 focus.Orientation
	Disabled, ReadOnly, Invalid bool
	Label, Description, TestID  string
	DescribedBy, ErrorMessage   []*ui.Ref
	ItemKey                     func(T) string
	ItemLabel                   func(T) string
	ItemDisabled                func(T) bool
	ItemTestID                  func(T) string
	Container                   func(c *ui.Ctx) ui.Node
	OnChange                    func([]T)
}

type RadioGroupOpts[T any] struct {
	Orientation                          focus.Orientation
	NoLoop                               bool
	Dir                                  ui.Dir
	Disabled, ReadOnly, Invalid, Segment bool
	Label, Description, TestID           string
	DescribedBy, ErrorMessage            []*ui.Ref
	ItemKey                              func(T) string
	ItemLabel                            func(T) string
	ItemDisabled                         func(T) bool
	ItemTestID                           func(T) string
	Container                            func(c *ui.Ctx) ui.Node
	OnChange                             func(T)
}

type RadioItemState struct {
	Selected, Focused, Disabled bool
	Index, Count                int
}

type SliderOpts struct {
	Min, Max                    float64
	HasMax                      bool
	Step, LargeStep             float64
	Orientation                 focus.Orientation
	Inverted                    bool
	Disabled, ReadOnly, Invalid bool
	Label, Description, TestID  string
	DescribedBy, ErrorMessage   []*ui.Ref
	ValueText                   func(float64) string
	OnChange, OnChangeEnd       func(float64)
}

type SliderParts struct {
	Root               ui.Node
	Track, Thumb       func() ui.Node
	Value              float64
	Fraction           float32
	Dragging, Disabled bool
}

type RangeSliderOpts struct {
	Min, Max                            float64
	HasMax                              bool
	Step, LargeStep, MinGap             float64
	Orientation                         focus.Orientation
	Inverted                            bool
	Disabled, ReadOnly, Invalid         bool
	Label, LowLabel, HighLabel          string
	Description, TestID                 string
	DescribedBy, ErrorMessage           []*ui.Ref
	ValueText                           func(float64) string
	OnChange, OnChangeEnd               func(low, high float64)
}

type RangeSliderParts struct {
	Root                             ui.Node
	Track, LowThumb, HighThumb       func() ui.Node
	Low, High                        float64
	LowFraction, HighFraction        float32
	DraggingLow, DraggingHigh        bool
	Disabled                         bool
}

type ProgressOpts struct {
	Min, Max                       float64
	Indeterminate                  bool
	Label, ValueText, TestID       string
	Description                    string
}

type MeterOpts struct {
	Min, Max, Low, High, Optimum   float64
	HasLow, HasHigh, HasOptimum    bool
	Label, ValueText, TestID       string
	Description                    string
}

type DisclosureOpts struct {
	Label, Description, TestID string
	Disabled                   bool
	Transition                 ui.TransitionSpec
	Fold, KeepMounted          bool
	OnOpenChange               func(bool)
}

type DisclosureState struct {
	Open, Entering, Exiting bool
	Progress                ui.Channel
}

type AccordionOpts[T any] struct {
	Multiple, Collapsible      bool
	Orientation                focus.Orientation
	NoLoop, Disabled           bool
	Label, Description, TestID string
	ItemKey                    func(T) string
	ItemDisabled               func(T) bool
	ItemLabel                  func(T) string
	ItemTestID                 func(T) string
	Transition                 ui.TransitionSpec
	Fold, KeepMounted          bool
	OnOpenChange               func([]T)
}

type AccordionItemParts struct {
	Header                      ui.Node
	Open, Focused, Disabled     bool
	Index, Count                int
	RenderContent               func(c *ui.Ctx, body func(c *ui.Ctx, h ui.Node, st DisclosureState))
}

type ObservedTextOpts struct {
	Style                   ui.TextStyle
	Color                   ui.Color
	Label, Description      string
	TestID                  string
	Role                    input.AccessRole
	States                  input.AccessStates
}

type FormFieldOpts struct {
	Label, Description, Error     string
	Required, Disabled, Invalid   bool
	TestID                        string
	NoLiveError                   bool
}

type FormFieldParts struct {
	Root                              ui.Node
	Label, Description, Error         func() ui.Node
	LabelText, DescriptionText        string
	ErrorText                         string
	LabelRef, DescRef                 *ui.Ref
	ErrorRef, ControlRef              *ui.Ref
	HasDescription, HasError          bool
	Invalid, Required, Disabled       bool
	BindControl                       func(ui.Node) ui.Node
}

type ColorPickerOpts struct {
	ShowAlpha, Disabled bool
	Label, TestID       string
	OnChange            func(ui.Color)
}

type ColorPickerParts struct {
	Root                       ui.Node
	SVPlane, HueBar, AlphaBar  func() ui.Node
	Color                      ui.Color
	Hex                        string
	Hue, Sat, Val, Alpha       float32
}

type DateRange struct {
	Start, End time.Time
}

type CalendarHeaderState struct {
	Month                            time.Time
	PrevMonth, NextMonth             func()
	PrevYear, NextYear               func()
	Disabled                         bool
}

type CalendarCellState struct {
	Date                                  time.Time
	Row, Col                              int
	Selected, RangeStart, RangeEnd        bool
	InRange, Today, OutsideMonth          bool
	Disabled, Focused                     bool
}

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

type DatePickerTriggerState struct {
	Open, Disabled bool
	Selected       time.Time
	Range          DateRange
	Text           string
}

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
```

## Invariants & Anti-Patterns

- **Never call `ch.Observe(c)` in a large scope for animated text.** Use `control.ObservedText(c, ch, fmtFn)` so L2 rebuilds stay confined to a 1-node leaf scope and never trip [`l2_anim_heavy_scope`](/reference/tooling/diagnostics).
- **Do not manually animate `Disclosure` height with `Bind().Height(...)`.** `Bind().Height` is visual-only (it does not reflow sibling layout). Set `DisclosureOpts{Fold: true}` or `AccordionOpts{Fold: true}` instead so clip height reflows smoothly while `ui.Memo` isolates the inner panel subtree.
- **Set `HasMax: true` / `HasLow: true` / `HasHigh: true` / `HasOptimum: true` for explicit zero bounds.** Go zero values otherwise trigger defaults (`Max = 100` on `Slider`/`RangeSlider`; `Low = Min`, `High = Max`, `Optimum = midpoint` on `Meter`).
- **Call `p.Label()` before `p.BindControl(...)` when `FormFieldOpts.Label == ""`.** Calling `BindControl` first leaves `LabelRef` unallocated and drops the fallback `DescribedBy` link.
- **Do not call lazy `*Parts` slot builders after `render` returns.** Slot builders (`Track`, `Thumb`, `SVPlane`, `HueBar`, `AlphaBar`, `Label`, `Description`, `Error`) are idempotent during `render` and return the already-built (or zero) handle afterward.
- **Normalize calendar dates to UTC midnight.** `Calendar` and `DatePicker` compare dates via `NormalizeDate` (midnight UTC); pass explicit `CalendarOpts.Today` in tests so goldens and assertions do not drift across time zones or midnight rollovers.
- **Provide `ItemKey` for non-comparable `T`** on `CheckboxGroup`, `RadioGroup`, and `Accordion` (or configure `SelectionModel` with `NewKeyedSelectionModel` / `SetKey`), otherwise construction panics naming the required option.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Verify ARIA roles and values: `tv.FindByRole(input.RoleSlider)`, `tv.FindByRole(input.RoleSwitch)`, `tv.FindByRole(input.RoleProgress)`, `tv.AccessTree()`.
  - Drive assistive actions directly: `tv.DispatchAccessAction(node.Key, input.AccessIncrement)`, `input.AccessDecrement`, `input.AccessPress`.
  - Verify `Fold: true` and `ObservedText` emit zero `l2_anim_heavy_scope` warnings across `tv.StepFrame(...)` and `tv.AssertNoDevWarnings()`.
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'warnings' 'audit layout' 'tree'` to inspect `DescribedBy`/`ErrorMessage`/`Controls` wiring and confirm zero layout cycles during `Disclosure` fold measurement.

Related: [Controls Guide](/guides/kit/control) · [Headless Kit Reference](/reference/kit) · [`kit/focus`](/reference/kit/focus) · [Motion Presence & FLIP](/reference/motion/presence-and-flip).
