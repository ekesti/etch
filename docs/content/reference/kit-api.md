+++
title = "L3 Kit API Reference"
nav_title = "Headless Kit"
description = "Symbol reference for all 7 headless L3 UI packages under ekesti.dev/etch/kit/*: control, edit, collection, nav, overlay, pane, and focus."
+++

# L3 Kit API Reference

Symbol reference for Etch's 7 headless L3 UI packages under `ekesti.dev/etch/kit/*` :badge[L3]{variant="accent"} (WAI-ARIA, zero `internal/*` imports).

::callout
+++
type = "note"
title = "Headless architecture and generic item keys"
+++
Every `kit/*` package supplies behavior, keyboard navigation, and WAI-ARIA semantics with zero forced visual theme and zero `internal/*` imports. Generic widgets match comparable `T` by `==`; non-comparable `T` must supply `ItemKey` (`RowKey` for `Table`).

Guides: [Headless Kit](../guides/kit/index.md) · [Controls](../guides/kit/control.md) · [Text Editing](../guides/kit/edit.md) · [Collections](../guides/kit/collection.md) · [Navigation](../guides/kit/nav.md) · [Overlays and Focus](../guides/kit/overlays-and-focus.md) · [Panes](../guides/kit/pane.md).
::

## `kit/control`

`ekesti.dev/etch/kit/control` · :badge[L3]{variant="accent"} · [Controls](../guides/kit/control.md)

Buttons, links, toggles, checkboxes, radios, sliders, progress/meter gauges, disclosure/accordion, form fields, HSV color picker, and calendar/date pickers.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `Button` / `ToggleButton` / `Link` | `func(*ui.Ctx, ..., ...Opts) ui.Node` | `RoleButton` (:kbd[Enter]/:kbd[Space]), pressable toggle, `RoleLink` (:kbd[Enter] only). |
| `Toggle` / `Switch` / `Checkbox` | `func(*ui.Ctx, *ui.State[...], render, ...Opts) ui.Node` | Two-state boolean, `RoleSwitch`, and tri-state (`Unchecked`/`Checked`/`Mixed`). |
| `CheckboxGroup` / `GroupCheckState` | generic multi-select group | Bound to `*focus.SelectionModel[T]` + aggregate tri-state helper. |
| `RadioGroup` | `func[T any](*ui.Ctx, *ui.State[T], []T, render, ...RadioGroupOpts[T]) ui.Node` | `RoleRadioGroup` with `RovingController` Arrow/:kbd[Home]/:kbd[End]. |
| `Slider` / `RangeSlider` | single / dual-thumb slider | Drag capture, keyboard stepping, `MinGap`, independent thumb a11y. |
| `Progress` / `Meter` / `ClassifyMeter` | `RoleProgress` / `RoleMeter` | Determinate/indeterminate progress and HTML `<meter>` optimum rules. |
| `Disclosure` / `Accordion` | expandable sections | `ChannelBank` enter/exit transitions; `Fold` clip-height reveal; `Multiple`/`Collapsible`/`KeepMounted`. |
| `ObservedText` | `func(*ui.Ctx, ui.Channel, func(float32) string, ...ObservedTextOpts) ui.Node` | Isolated 1-node `ui.Scope` formatting live `ui.Channel` text (`ch.Observe(c)`) without rebuilding parent scopes. |
| `FormField` | `func(*ui.Ctx, func(*ui.Ctx, FormFieldParts), ...FormFieldOpts) ui.Node` | Links `Label`, `Control`, `Description`, and `Error` with alerts. |
| `ColorPicker` / `HSVToRGB` / `RGBToHSV` / `FormatHexRGBA` | HSV/Alpha color picker | `SVPlane`, `HueBar`, optional `AlphaBar`, premultiplied color helpers. |
| `Calendar` / `DatePicker` | `func(*ui.Ctx, ...Opts) ui.Node` | Single-date and inclusive `DateRange` month grid + anchored portal picker. |
| `MonthGrid` / `NormalizeDate` / `NormalizeMonth` | pure calendar helpers | `6×7` UTC midnight grid and date/month normalization. |

### Key Configuration Fields

#### `SliderOpts` and `RangeSliderOpts`

::param-field
+++
name = "Min / Max / HasMax / Step / LargeStep"
type = "float64 / bool"
+++
Numeric range and keyboard step increments. `RangeSliderOpts` adds `MinGap` between thumbs.
::

::param-field
+++
name = "Orientation / Inverted"
type = "focus.Orientation / bool"
+++
Axis orientation and reversed track direction.
::

#### `CalendarOpts` and `DatePickerOpts`

::param-field
+++
name = "Mode"
type = "CalendarMode"
default = "CalendarSingle"
+++
`CalendarSingle` (one date) or `CalendarRange` (inclusive `DateRange{Start, End}`).
::

::param-field
+++
name = "WeekStart / MinDate / MaxDate / IsDisabled"
type = "time.Weekday / time.Time / func(time.Time) bool"
+++
First column weekday and selectable date bounds/predicate.
::

### Full API Surface

```go [kit_control.go]
type CheckState uint8    // CheckUnchecked, CheckChecked, CheckMixed
type MeterStatus uint8   // MeterOptimum, MeterSuboptimum, MeterCritical
type CalendarMode uint8  // CalendarSingle, CalendarRange

func Button(c *ui.Ctx, onClick func(), opts ...ButtonOpts) ui.Node
func ToggleButton(c *ui.Ctx, pressed *ui.State[bool], render func(*ui.Ctx, ui.Node, bool), opts ...ToggleButtonOpts) ui.Node
func Link(c *ui.Ctx, onNavigate func(), opts ...LinkOpts) ui.Node
func Toggle(c *ui.Ctx, checked *ui.State[bool], render func(*ui.Ctx, ui.Node, bool), opts ...ToggleOpts) ui.Node
func Switch(c *ui.Ctx, checked *ui.State[bool], render func(*ui.Ctx, ui.Node, bool), opts ...SwitchOpts) ui.Node
func Checkbox(c *ui.Ctx, state *ui.State[CheckState], render func(*ui.Ctx, ui.Node, CheckState), opts ...CheckboxOpts) ui.Node
func CheckboxGroup[T any](c *ui.Ctx, sel *focus.SelectionModel[T], items []T, render func(*ui.Ctx, ui.Node, T, bool), opts ...CheckboxGroupOpts[T]) ui.Node
func GroupCheckState[T any](sel *focus.SelectionModel[T], items []T, disabled func(T) bool) CheckState
func RadioGroup[T any](c *ui.Ctx, active *ui.State[T], items []T, render func(*ui.Ctx, ui.Node, T, RadioItemState), opts ...RadioGroupOpts[T]) ui.Node
func Slider(c *ui.Ctx, value *ui.State[float64], render func(*ui.Ctx, SliderParts), opts ...SliderOpts) ui.Node
func RangeSlider(c *ui.Ctx, low, high *ui.State[float64], render func(*ui.Ctx, RangeSliderParts), opts ...RangeSliderOpts) ui.Node
func Progress(c *ui.Ctx, value float64, opts ...ProgressOpts) ui.Node
func Meter(c *ui.Ctx, value float64, opts ...MeterOpts) ui.Node
func ClassifyMeter(val float64, opts MeterOpts) MeterStatus
func Disclosure(c *ui.Ctx, open *ui.State[bool], renderTrigger func(*ui.Ctx, ui.Node, bool), renderContent func(*ui.Ctx, ui.Node, DisclosureState), opts ...DisclosureOpts) ui.Node
func Accordion[T any](c *ui.Ctx, openItems *ui.State[[]T], items []T, renderItem func(*ui.Ctx, T, AccordionItemParts), opts ...AccordionOpts[T]) ui.Node
func ObservedText(c *ui.Ctx, ch ui.Channel, format func(float32) string, opts ...ObservedTextOpts) ui.Node
func FormField(c *ui.Ctx, render func(*ui.Ctx, FormFieldParts), opts ...FormFieldOpts) ui.Node
func ColorPicker(c *ui.Ctx, color *ui.State[ui.Color], render func(*ui.Ctx, ColorPickerParts), opts ...ColorPickerOpts) ui.Node
func HSVToRGB(h, s, v, a float32) ui.Color
func RGBToHSV(c ui.Color) (h, s, v float32)
func FormatHexRGBA(c ui.Color) string
func Calendar(c *ui.Ctx, opts ...CalendarOpts) ui.Node
func DatePicker(c *ui.Ctx, opts ...DatePickerOpts) ui.Node
func MonthGrid(month time.Time, weekStart time.Weekday) [6][7]time.Time
func NormalizeDate(t time.Time) time.Time
func NormalizeMonth(t time.Time) time.Time

type ButtonOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Role input.AccessRole; States input.AccessStates
	Disabled, Busy, PreserveFocus, StopPropagation bool
	DescribedBy []*ui.Ref
	OnAction func(input.AccessActionKind); OnPress func(*ui.InputEvent)
}
type ToggleButtonOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled, PreserveFocus, StopPropagation bool
	DescribedBy []*ui.Ref; OnChange func(bool)
}
type LinkOpts struct {
	Label, Description, TestID, KeyShortcuts string; Disabled bool
	Current input.AccessCurrent; DescribedBy []*ui.Ref; OnPress func(*ui.InputEvent)
}
type ToggleOpts struct {
	Role input.AccessRole; Label, Description, TestID, KeyShortcuts string
	Disabled, ReadOnly, Invalid bool; DescribedBy, ErrorMessage []*ui.Ref; OnChange func(bool)
}
type SwitchOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled, ReadOnly, Invalid bool; DescribedBy, ErrorMessage []*ui.Ref; OnChange func(bool)
}
type CheckboxOpts struct {
	Label, Description, TestID, KeyShortcuts string
	Disabled, ReadOnly, Invalid, AllowMixedCycle bool
	DescribedBy, ErrorMessage []*ui.Ref; OnChange func(CheckState)
}
type CheckboxGroupOpts[T any] struct {
	Orientation focus.Orientation; Disabled, ReadOnly, Invalid bool
	Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Container func(*ui.Ctx) ui.Node; OnChange func([]T)
}
type RadioGroupOpts[T any] struct {
	Orientation focus.Orientation; NoLoop bool; Dir ui.Dir; Disabled, ReadOnly, Invalid, Segment bool
	Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Container func(*ui.Ctx) ui.Node; OnChange func(T)
}
type RadioItemState struct { Selected, Focused, Disabled bool; Index, Count int }

type SliderOpts struct {
	Min, Max float64; HasMax bool; Step, LargeStep float64
	Orientation focus.Orientation; Inverted, Disabled, ReadOnly, Invalid bool
	Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	ValueText func(float64) string; OnChange, OnChangeEnd func(float64)
}
type SliderParts struct {
	Root ui.Node; Track, Thumb func() ui.Node
	Value float64; Fraction float32; Dragging, Disabled bool
}
type RangeSliderOpts struct {
	Min, Max float64; HasMax bool; Step, LargeStep, MinGap float64
	Orientation focus.Orientation; Inverted, Disabled, ReadOnly, Invalid bool
	Label, LowLabel, HighLabel, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	ValueText func(float64) string; OnChange, OnChangeEnd func(low, high float64)
}
type RangeSliderParts struct {
	Root ui.Node; Track, LowThumb, HighThumb func() ui.Node
	Low, High float64; LowFraction, HighFraction float32
	DraggingLow, DraggingHigh, Disabled bool
}

type ProgressOpts struct { Min, Max float64; Indeterminate bool; Label, ValueText, TestID, Description string }
type MeterOpts struct {
	Min, Max, Low, High, Optimum float64; HasLow, HasHigh, HasOptimum bool
	Label, ValueText, TestID, Description string
}
type DisclosureOpts struct {
	Label, Description, TestID string; Disabled, Fold, KeepMounted bool
	Transition ui.TransitionSpec; OnOpenChange func(bool)
}
type DisclosureState struct { Open, Entering, Exiting bool; Progress ui.Channel }
type AccordionOpts[T any] struct {
	Multiple, Collapsible, NoLoop, Disabled, Fold, KeepMounted bool
	Orientation focus.Orientation; Label, Description, TestID string
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Transition ui.TransitionSpec; OnOpenChange func([]T)
}
type AccordionItemParts struct {
	Header ui.Node; Open, Focused, Disabled bool; Index, Count int
	RenderContent func(c *ui.Ctx, body func(c *ui.Ctx, h ui.Node, st DisclosureState))
}
type ObservedTextOpts struct {
	Style ui.TextStyle; Color ui.Color
	Label, Description, TestID string; Role input.AccessRole; States input.AccessStates
}
type FormFieldOpts struct { Label, Description, Error, TestID string; Required, Disabled, Invalid, NoLiveError bool }
type FormFieldParts struct {
	Root ui.Node; Label, Description, Error func() ui.Node
	LabelText, DescriptionText, ErrorText string
	LabelRef, DescRef, ErrorRef, ControlRef *ui.Ref
	HasDescription, HasError, Invalid, Required, Disabled bool
	BindControl func(ui.Node) ui.Node
}
type ColorPickerOpts struct { ShowAlpha, Disabled bool; Label, TestID string; OnChange func(ui.Color) }
type ColorPickerParts struct {
	Root ui.Node; SVPlane, HueBar, AlphaBar func() ui.Node
	Color ui.Color; Hex string; Hue, Sat, Val, Alpha float32
}

type DateRange struct { Start, End time.Time }
type CalendarHeaderState struct { Month time.Time; PrevMonth, NextMonth, PrevYear, NextYear func(); Disabled bool }
type CalendarCellState struct {
	Date time.Time; Row, Col int
	Selected, RangeStart, RangeEnd, InRange, Today, OutsideMonth, Disabled, Focused bool
}
type CalendarOpts struct {
	Mode CalendarMode; Selected *ui.State[time.Time]; Range *ui.State[DateRange]
	Month *ui.State[time.Time]; DefaultMonth time.Time; FocusedDate *ui.State[time.Time]
	Today time.Time; WeekStart time.Weekday; MinDate, MaxDate time.Time
	IsDisabled func(time.Time) bool; Disabled, AutoFocus bool
	Label, Description, TestID string
	OnSelect func(time.Time); OnRangeSelect func(DateRange); OnEscape func(); OnDateFocus func(time.Time)
	RenderHeader func(*ui.Ctx, ui.Node, CalendarHeaderState)
	RenderWeekday func(*ui.Ctx, ui.Node, time.Weekday)
	RenderCell func(*ui.Ctx, ui.Node, CalendarCellState)
}
type DatePickerTriggerState struct { Open, Disabled bool; Selected time.Time; Range DateRange; Text string }
type DatePickerOpts struct {
	Mode CalendarMode; Selected *ui.State[time.Time]; Range *ui.State[DateRange]; Open *ui.State[bool]
	Month *ui.State[time.Time]; DefaultMonth time.Time; FocusedDate *ui.State[time.Time]
	Today time.Time; WeekStart time.Weekday; MinDate, MaxDate time.Time
	IsDisabled func(time.Time) bool; Disabled bool; Placeholder string; FormatDate func(time.Time) string
	Label, Description, TestID string; Anchor ui.AnchorOpts; ZOrder int32
	OnSelect func(time.Time); OnRangeSelect func(DateRange); OnOpenChange func(bool); OnDismiss func(focus.DismissReason)
	RenderTrigger func(*ui.Ctx, ui.Node, DatePickerTriggerState)
	RenderPopup func(*ui.Ctx, ui.Node, func())
	RenderHeader func(*ui.Ctx, ui.Node, CalendarHeaderState)
	RenderWeekday func(*ui.Ctx, ui.Node, time.Weekday)
	RenderCell func(*ui.Ctx, ui.Node, CalendarCellState)
}
```

## `kit/edit`

`ekesti.dev/etch/kit/edit` · :badge[L3]{variant="accent"} · [Text Editing](../guides/kit/edit.md)

Headless `gfx/text`-backed UTF-16/IME text buffer plus single-line `TextInput`, multi-line `TextArea`, and numeric `NumberInput`.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `TextInput` | `func(*ui.Ctx, *ui.State[string], ...TextInputOpts) ui.Node` | Scope-isolated IME-aware single-line input. |
| `TextArea` | `func(*ui.Ctx, *ui.State[string], ...TextAreaOpts) ui.Node` | Multi-line scrollable input; :kbd[Cmd+Enter] / :kbd[Ctrl+Enter] submits. |
| `NumberInput` | `func(*ui.Ctx, *ui.State[float64], render, ...NumberInputOpts) ui.Node` | Numeric field with stepper buttons, wheel/scrubbing, `RoleStepper` a11y. |
| `NewTextBuffer` / `UseTextBuffer` | `func(initial string) *TextBuffer` | Implements `input.TextInputClient` (UTF-16 offsets, undo/redo, word boundaries). |

### Key Configuration Fields

#### `TextInputOpts` and `TextAreaOpts`

::param-field
+++
name = "Buffer"
type = "*TextBuffer"
+++
Optional external buffer; omit to let the component allocate and retain one internally.
::

::param-field
+++
name = "Password / MaskChar / MaxLength / Filter"
type = "bool / rune / int / func(string) string"
+++
Input masking, length cap, and live character filter (`TextAreaOpts` adds `AcceptTab`, `NoWrap`, `Scroll`).
::

### Full API Surface

```go [kit_edit.go]
func TextInput(c *ui.Ctx, value *ui.State[string], opts ...TextInputOpts) ui.Node
func TextArea(c *ui.Ctx, value *ui.State[string], opts ...TextAreaOpts) ui.Node
func NumberInput(c *ui.Ctx, value *ui.State[float64], render func(*ui.Ctx, NumberInputParts), opts ...NumberInputOpts) ui.Node

// TextBuffer (implements input.TextInputClient; exported fields: Multiline, ReadOnly bool;
// MaxLength int; MaskChar rune; MaxUndo int; Filter func(string) string; OnChange func(string)):
func NewTextBuffer(initial string) *TextBuffer
func UseTextBuffer(c *ui.Ctx, initial string) *TextBuffer
// State: BindState(*ui.State[string]); SyncFromState(string); Text() string; DisplayText() string;
//   SetText(string); SetTextSilent(string); Clear(); Len() int (UTF-16); RuneCount() int
// Edit & Undo: Insert(string); Backspace(); DeleteForward(); DeleteWordBackward(); DeleteWordForward();
//   ReplaceText(*input.TextRange, string); BeginTransaction(); CommitHistory();
//   Undo() bool; Redo() bool; CanUndo() bool; CanRedo() bool
// Selection & Nav: HasSelection() bool; SelectedText() string; Selection() input.TextSelection;
//   RuneSelection() [2]int; DirectedRuneSelection() (anchor, caret int);
//   SetSelection(anchor, caret int); SetSelectionRunes(anchor, caret int);
//   SetSelectionWithAffinity(anchor, caret int, aff text.Affinity);
//   SelectAll(); SelectWordAt(int); SelectLineAt(int); MoveLines(delta int, extend bool);
//   MoveLeft(extend bool); MoveRight(extend bool); MoveUp(extend bool); MoveDown(extend bool);
//   MoveHome(extend bool); MoveEnd(extend bool); MoveDocStart(extend bool); MoveDocEnd(extend bool);
//   MoveWordLeft(extend bool); MoveWordRight(extend bool)
// IME & UTF-16: MarkedRange() (input.TextRange, bool); UnmarkText();
//   SetMarkedText(*input.TextRange, string, input.TextRange);
//   TextForRange(input.TextRange) (string, input.TextRange); RuneToUTF16(int) int; UTF16ToRune(int) int
// Layout & Hit-Test: SetLayout(*text.Layout, scrollX, scrollY, lineHeight float32);
//   SetOrigin(ox, oy float32); SetCharAdvance(float32); CaretRect() geom.RectF;
//   SelectionRects() []geom.RectF; MarkedRects() []geom.RectF; LineCount() int;
//   LineBoxes(originX, originY float64) []input.AccessLineBox;
//   IndexForLocalPoint(x, y float32) int; IndexForPoint(x, y float64) (int, bool);
//   BoundsForRange(input.TextRange) (geom.RectF, input.TextRange, bool)

type TextContextMenuParts struct {
	Open *ui.State[bool]; IsOpen bool; X, Y float32
	Target *ui.Ref; TargetBounds geom.RectF; Items []overlay.MenuItem
	CanCommand func(cmd string) bool; RunCommand func(cmd string)
}
func (p TextContextMenuParts) MenuOpts() overlay.PopupContextMenuOpts

type TextInputOpts struct {
	Buffer *TextBuffer; Purpose input.TextInputPurpose; Dir ui.Dir; Placeholder string
	Style text.Style; TextColor, PlaceholderColor, CaretColor, SelectionColor ui.Color
	Disabled, ReadOnly, Invalid, Password bool; MaxLength int; MaskChar rune
	Filter func(string) string; Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	OnChange, OnSubmit func(string); OnCancel, OnBlur func(); OnFocus func(bool)
	OnKeyDown, OnTextInput func(*ui.InputEvent)
	ReadClipboard func() string; WriteClipboard func(string)
	Render func(*ui.Ctx, TextInputRenderState); RenderText func(*ui.Ctx, TextInputRenderState) ui.Node
	RenderContextMenu func(*ui.Ctx, TextContextMenuParts)
}
type TextInputRenderState struct {
	Handle ui.Node; Text, DisplayText, Placeholder string
	Empty, Focused, CaretVisible, HasMarked, Disabled, ReadOnly, Invalid bool
	CaretOpacity ui.Channel
	Selection, MarkedRange input.TextRange; RuneSelection [2]int
	CaretRect geom.RectF; ScrollX float32; SelectionRects, MarkedRects []geom.RectF
	Buffer *TextBuffer; OnTextLayout func(bounds geom.RectF)
}

type TextAreaOpts struct {
	Buffer *TextBuffer; Dir ui.Dir; Placeholder string
	Style text.Style; TextColor, PlaceholderColor, CaretColor, SelectionColor ui.Color
	Disabled, ReadOnly, Invalid, AcceptTab, NoWrap bool; MaxLength int
	Scroll *ui.ScrollState; Filter func(string) string
	Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	OnChange, OnSubmit func(string); OnCancel, OnBlur func(); OnFocus func(bool)
	OnKeyDown, OnTextInput func(*ui.InputEvent)
	ReadClipboard func() string; WriteClipboard func(string)
	Render func(*ui.Ctx, TextAreaRenderState); RenderContextMenu func(*ui.Ctx, TextContextMenuParts)
}
type TextAreaRenderState struct {
	/* Same fields as TextInputRenderState plus: */
	ScrollY float32; LineCount int; LineBoxes []input.AccessLineBox
}

type NumberInputOpts struct {
	Min, Max float64; HasMin, HasMax bool; Step, LargeStep float64
	Precision int; HasPrecision bool
	Disabled, ReadOnly, Invalid, NoClampOnBlur, AllowWheel, AllowScrub bool
	ScrubSensitivity float64; Style text.Style; TextColor ui.Color
	Placeholder, Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	ValueText, Format func(float64) string; Parse func(string) (float64, bool); OnChange func(float64)
}
type NumberInputParts struct {
	Root ui.Node; Input, IncrementBtn, DecrementBtn, ScrubHandle func() ui.Node
	Text *ui.State[string]; Value float64; CanIncrement, CanDecrement, Scrubbing bool
}
```

## `kit/collection`

`ekesti.dev/etch/kit/collection` · :badge[L3]{variant="accent"} · [Collections](../guides/kit/collection.md)

Listbox, Select, Combobox, CommandPalette, Table/Grid, TreeView, reorderable `Sortable`, and `TagInput` token fields.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `Listbox` | `func[T any](*ui.Ctx, *ui.State[T], []T, render, ...ListboxOpts[T]) ui.Node` | Single/multi-select list with roving focus, typeahead, virtualization. |
| `Select` | `func[T any](*ui.Ctx, *ui.State[T], []T, trigger, option, ...SelectOpts[T]) ui.Node` | `RolePopUpButton` + anchored listbox portal. |
| `Combobox` | `func[T any](*ui.Ctx, *ui.State[T], *ui.State[string], []T, option, ...ComboboxOpts[T]) ui.Node` | Filterable `edit.TextInput` + anchored popup (`RoleComboBox`). |
| `CommandPalette` | `func(*ui.Ctx, *ui.State[bool], *ui.State[string], []CommandItem, ...CommandPaletteOpts)` | Modal `overlay.Dialog` + `edit.TextInput` (`RoleComboBox`) command launcher. |
| `Table` / `NewTableState` / `UseTableState` | sortable/resizable table | Optional `GridMode`, column resize, virtualization. |
| `TreeView` / `NewTreeState` / `UseTreeState` / `NewKeyedTreeState` / `UseKeyedTreeState` | hierarchical tree | Flattened visible-node tree, expand/collapse keyboarding, typeahead. |
| `Sortable` / `MoveItem` | `func[T any](*ui.Ctx, []T, render, ...SortableOpts[T]) ui.Node` | Reorderable list with DnD drop indicators, drag handles, :kbd[Alt+Arrow]. |
| `TagInput` | `func(*ui.Ctx, ...TagInputOpts) ui.Node` | Inline removable chips, delimiter commits, paste-to-split, suggestions popup. |

### Key Configuration Fields

#### `TableOpts[T]` and `TagInputOpts`

::param-field
+++
name = "TableOpts.RowKey / GridMode / RowHeight"
type = "func(T) string / bool / float32"
+++
`RowKey` identifies non-comparable row structs; `GridMode` switches to interactive grid a11y; `RowHeight` enables fixed-height virtualization.
::

::param-field
+++
name = "TagInputOpts.Delimiters / AllowDuplicates / MaxTags"
type = '[]string / bool / int'
default = '[","] / false / 0'
+++
Token commit delimiters (default `","`), duplicate rejection, and maximum chip cap.
::

### Full API Surface

```go [kit_collection.go]
type SortDir uint8             // SortNone, SortAsc, SortDesc
type SortableOrientation uint8 // SortableVertical, SortableHorizontal

func Listbox[T any](c *ui.Ctx, active *ui.State[T], items []T, render func(*ui.Ctx, ui.Node, T, ListboxItemState), opts ...ListboxOpts[T]) ui.Node
func Select[T any](c *ui.Ctx, value *ui.State[T], items []T, renderTrigger func(*ui.Ctx, SelectTriggerParts[T]), renderOption func(*ui.Ctx, ui.Node, T, ListboxItemState), opts ...SelectOpts[T]) ui.Node
func Combobox[T any](c *ui.Ctx, value *ui.State[T], query *ui.State[string], items []T, renderOption func(*ui.Ctx, ui.Node, T, ComboboxItemState), opts ...ComboboxOpts[T]) ui.Node
func CommandPalette(c *ui.Ctx, open *ui.State[bool], query *ui.State[string], items []CommandItem, opts ...CommandPaletteOpts)
func Table[T any](c *ui.Ctx, rows []T, cols []TableColumn, state *TableState, renderHeader func(*ui.Ctx, TableHeaderCellParts), renderCell func(*ui.Ctx, TableCellParts[T]), opts ...TableOpts[T]) ui.Node
func TreeView[T any](c *ui.Ctx, roots []T, state *TreeState[T], renderNode func(*ui.Ctx, ui.Node, T, TreeNodeState), opts ...TreeOpts[T]) ui.Node
func Sortable[T any](c *ui.Ctx, items []T, render func(*ui.Ctx, ui.Node, T, SortableItemState), opts ...SortableOpts[T]) ui.Node
func MoveItem[T any](items []T, from, to int) []T
func TagInput(c *ui.Ctx, opts ...TagInputOpts) ui.Node

type ListboxItemState struct { Selected, Focused, Disabled bool; Index, Count int }
type ListboxOpts[T any] struct {
	Orientation focus.Orientation; SelectionMode focus.SelectionMode; Selection *focus.SelectionModel[T]
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Scroll *ui.ScrollState; ItemHeight, ViewportHeight float32; Overscan int
	Loop, Disabled, Invalid bool; Label, Description, TestID string
	DescribedBy, ErrorMessage []*ui.Ref; TypeaheadReset time.Duration
	OnChange func([]T); OnActivate func(T)
}
type SelectTriggerParts[T any] struct {
	Handle ui.Node; Value T; HasValue, Open, Disabled, ReadOnly, Invalid bool
	Label, Placeholder string
}
type SelectPopupParts struct { List ui.Node; Options func(); Count int }
type SelectOpts[T any] struct {
	Placeholder string; Anchor ui.AnchorOpts; ZOrder int32
	Scroll *ui.ScrollState; ItemHeight, MaxHeight float32; Overscan int
	Disabled, ReadOnly, Invalid bool
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	TypeaheadReset time.Duration; OnChange func(T); OnDismiss func(focus.DismissReason)
	RenderPopup func(*ui.Ctx, SelectPopupParts)
}
type ComboboxInputParts struct { edit.TextInputRenderState; Open bool }
type ComboboxItemState struct { Highlighted, Selected, Disabled bool; Index, Count int }
type ComboboxPopupParts struct { List ui.Node; Options func(); Count int; Inline bool }
type ComboboxOpts[T any] struct {
	Placeholder string; AutoComplete input.AccessAutoComplete; Anchor ui.AnchorOpts; ZOrder int32
	Scroll *ui.ScrollState; ItemHeight, MaxHeight float32; Overscan int; Style text.Style
	Disabled, ReadOnly, Invalid, Inline, OpenOnFocus, AllowCustomValue, ClearOnEscape bool
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Filter func(query string, item T) bool; Label, Description, TestID string
	DescribedBy, ErrorMessage []*ui.Ref
	OnChange func(T, bool); OnInputChange func(string); OnDismiss func(focus.DismissReason)
	RenderInput func(*ui.Ctx, ComboboxInputParts); RenderPopup func(*ui.Ctx, ComboboxPopupParts)
}

type TableColumn struct { ID, Label string; Width, MinWidth, MaxWidth float32; Sortable, Resizable bool }
type TableHeaderCellParts struct { Handle, ResizeHandle ui.Node; Column TableColumn; ColIndex int; SortDir SortDir; Width float32 }
type TableRowParts[T any] struct { Handle ui.Node; Row T; RowIndex int; RowKey string; Selected bool; ColWidths []float32 }
type TableCellParts[T any] struct { Handle ui.Node; Row T; RowIndex int; RowKey string; Column TableColumn; ColIndex int; Width float32; Selected bool }
type TableOpts[T any] struct {
	RowKey func(T) string; Scroll *ui.ScrollState; RowHeight, ViewportHeight float32; Overscan int
	GridMode bool; Label, Description, TestID string
	OnSort func(colID string, dir SortDir); OnResize, OnResizeEnd func(colID string, width float32)
	OnRowClick, OnActivate func(idx int, row T)
	AccessRow, RowTestID func(idx int, row T) string
	RenderRow func(*ui.Ctx, TableRowParts[T], func())
}
type TableState struct { /* unexported */ }
func NewTableState(cols []TableColumn, mode focus.SelectionMode) *TableState
func UseTableState(c *ui.Ctx, cols []TableColumn, mode focus.SelectionMode) *TableState
// Selection() *focus.SelectionModel[string]; Sort(*ui.Ctx) (string, SortDir); SetSort(string, SortDir);
// ColWidths() []float32; Version(*ui.Ctx) uint64; BumpVersion()

type TreeNodeState struct {
	Level, PosInSet, SetSize int
	Expandable, Expanded, Selected, Focused, Disabled, HasChildren bool
}
type TreeOpts[T any] struct {
	ItemKey, ItemLabel, ItemTestID func(T) string
	GetChildren func(T) []T; IsExpandable, ItemDisabled func(T) bool
	Scroll *ui.ScrollState; RowHeight, ViewportHeight float32; Overscan int
	Disabled, Loop bool; SelectionMode focus.SelectionMode; TypeaheadReset time.Duration
	Label, Description, TestID string
	OnActivate func(T); OnChange func([]T); OnExpandChange func(T, bool)
}
type TreeState[T any] struct { /* unexported */ }
func NewTreeState[T any](mode focus.SelectionMode, initialExpanded ...T) *TreeState[T]
func UseTreeState[T any](c *ui.Ctx, mode focus.SelectionMode, initialExpanded ...T) *TreeState[T]
func NewKeyedTreeState[T any](mode focus.SelectionMode, key func(T) string, initialExpanded ...T) *TreeState[T]
func UseKeyedTreeState[T any](c *ui.Ctx, mode focus.SelectionMode, key func(T) string, initialExpanded ...T) *TreeState[T]
// Selection() *focus.SelectionModel[T]; SetItemKey(func(T) string); Expand(T) bool; Collapse(T) bool;
// Toggle(T) bool; IsExpanded(T) bool; ExpandAll([]T, func(T) []T); CollapseAll(); ExpandedItems() []T;
// Reveal(T); Version(*ui.Ctx) uint64

type SortableItemState struct {
	Index, Count int
	Focused, Dragging, DropBefore, DropAfter bool
	DropIndex int // [0..Count], or -1 when idle
	Disabled bool
	DragHandle func(ui.Node) ui.Node
}
type SortableOpts[T any] struct {
	Orientation SortableOrientation
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	UseDragHandle bool; DragThreshold float32; Loop bool; Dir ui.Dir; Disabled bool
	Label, Description, TestID string; DescribedBy []*ui.Ref
	DragPreview func(*ui.Ctx, T); OnMove func(from, to int)
}

type CommandItem struct { ID, Label, Group string; Keywords []string; Shortcut string; Disabled bool; OnSelect func() }
type CommandItemState struct { Active, Disabled bool; Index, Count int }
type CommandPaletteInputParts struct { edit.TextInputRenderState; Query string; SetQuery func(string) }
type CommandPaletteParts struct { Backdrop, Panel ui.Node; State overlay.OverlayState; Query string; Close, RenderInput, RenderList func() }
type CommandPaletteOpts struct {
	Label, Description, Placeholder string; Style text.Style; TextColor, PlaceholderColor, CaretColor, SelectionColor ui.Color
	ReadClipboard func() string; WriteClipboard func(string); TestID string; ZOrder int32
	NoDismissOnOutside, NoDismissOnEscape, NoFocusTrap, KeepOpenOnSelect, NoResetQueryOnClose bool
	Transition ui.TransitionSpec; ReturnFocus *ui.Ref; Filter func(query string, item CommandItem) bool
	RenderPanel func(*ui.Ctx, CommandPaletteParts); RenderInput func(*ui.Ctx, CommandPaletteInputParts)
	RenderList func(*ui.Ctx, ui.Node, func()); RenderGroup func(*ui.Ctx, ui.Node, string)
	RenderItem func(*ui.Ctx, ui.Node, CommandItem, CommandItemState)
	RenderEmpty func(*ui.Ctx, ui.Node, string)
	OnSelect func(CommandItem); OnQueryChange func(string)
	OnBeforeDismiss func(ui.DismissReason) bool; OnDismiss func(ui.DismissReason)
}

type TagChipParts struct {
	Handle ui.Node; Tag string; Index int; Disabled bool
	Remove func(ui.Node) ui.Node; OnRemove func()
}
type TagSuggestionState struct { Highlighted bool; Index, Count int }
type TagInputOpts struct {
	Tags *ui.State[[]string]; Draft *ui.State[string]; Placeholder string; Style text.Style
	Delimiters []string; AllowDuplicates, CaseSensitive bool; MaxTags int
	Disabled, ReadOnly, Invalid bool; Trim func(string) string
	Label, Description, TestID string; DescribedBy, ErrorMessage []*ui.Ref
	ReadClipboard func() string; WriteClipboard func(string)
	Suggestions []string; FilterSuggestion func(query, candidate string) bool
	MaxHeight float32; ZOrder int32; Anchor ui.AnchorOpts
	RenderTag func(*ui.Ctx, TagChipParts); RenderInput func(*ui.Ctx, edit.TextInputRenderState)
	RenderSuggestion func(*ui.Ctx, ui.Node, string, TagSuggestionState)
	RenderPopup func(*ui.Ctx, ui.Node, func())
	OnAdd func(string); OnRemove func(string, int); OnChange func([]string); OnReject func(tag, reason string)
}
```

## `kit/nav`

`ekesti.dev/etch/kit/nav` · :badge[L3]{variant="accent"} · [Navigation](../guides/kit/nav.md)

Navigation primitives: `Tabs`, spring-animated `Segmented` control, `Breadcrumb`, and `Toolbar`.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `Tabs` | `func[T any](*ui.Ctx, *ui.State[T], []T, func(*ui.Ctx, TabsAPI[T]), ...TabsOpts[T])` | Scope-isolated `RoleTabList` + `Panel` (`TabAutomatic`/`TabManual`). |
| `Segmented` | `func[T any](*ui.Ctx, *ui.State[T], []T, func(*ui.Ctx, SegmentedParts[T]), ...SegmentedOpts[T]) ui.Node` | `RoleRadioGroup` with spring-animated floating `Indicator()`. |
| `Breadcrumb` | `func[T any](*ui.Ctx, []T, render, ...BreadcrumbOpts[T]) ui.Node` | `RoleNavigation` trail marking last item `CurrentPage`. |
| `Toolbar` / `CurrentToolbar` / `RegisterToolbarItem` | `func(*ui.Ctx, func(*ToolbarScope), ...ToolbarOpts) ui.Node` | `RoleToolbar` with roving focus via `tb.Item(h)` / `tb.Separator(c)` and `ui.Provide` scope propagation. |

### Full API Surface

```go [kit_nav.go]
type TabActivationMode uint8 // TabAutomatic, TabManual
type TabState struct { Selected, Focused, Disabled bool; Index, Count int }
type TabPanelState struct { Shown, Entering, Exiting bool; Progress ui.Channel }
type TabsOpts[T any] struct {
	Orientation focus.Orientation; Activation TabActivationMode
	NoLoop bool; Dir ui.Dir; Disabled, KeepMounted bool
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Transition ui.TransitionSpec; Label, Description, TestID string; OnChange func(T)
}
type TabsAPI[T any] struct { /* unexported */ }
func (a TabsAPI[T]) Active() T
func (a TabsAPI[T]) TabList(c *ui.Ctx, body func(renderTabItems func(func(*ui.Ctx, ui.Node, T, TabState)))) ui.Node
func (a TabsAPI[T]) Panel(c *ui.Ctx, item T, body func(*ui.Ctx, ui.Node, TabPanelState))

type SegmentedItemState struct { Selected, Focused, FocusVisible, Disabled bool; Index, Count int }
type SegmentedOpts[T any] struct {
	Orientation focus.Orientation; NoLoop bool; Dir ui.Dir; Disabled bool
	ItemKey, ItemLabel, ItemTestID func(T) string; ItemDisabled func(T) bool
	Label, Description, TestID string; DescribedBy []*ui.Ref
	Spring ui.SpringSpec; OnChange func(T)
}
type SegmentedParts[T any] struct {
	Root ui.Node; IndicatorX, IndicatorY, IndicatorW, IndicatorH float32
	HasIndicator bool; Active T
}
func (p SegmentedParts[T]) Indicator() ui.Node
func (p SegmentedParts[T]) RenderItems(itemRender func(*ui.Ctx, ui.Node, T, SegmentedItemState))

type BreadcrumbItemState struct { Index, Count int; IsCurrent, Disabled bool }
type BreadcrumbOpts[T any] struct {
	Label, Description, TestID string; ItemLabel, ItemTestID func(T) string
	ItemDisabled func(T) bool; OnNavigate func(item T, index int)
	RenderSeparator func(c *ui.Ctx, index int)
}

type ToolbarOpts struct { Orientation focus.Orientation; NoLoop bool; Dir ui.Dir; Label, TestID string }
type ToolbarScope struct { /* unexported */ }
func CurrentToolbar(c *ui.Ctx) *ToolbarScope
func RegisterToolbarItem(c *ui.Ctx, h ui.Node, disabled ...bool) ui.Node
func (tb *ToolbarScope) Item(h ui.Node, disabled ...bool) ui.Node
func (tb *ToolbarScope) Separator(c *ui.Ctx) ui.Node
```

## `kit/overlay`

`ekesti.dev/etch/kit/overlay` · :badge[L3]{variant="accent"} · [Overlays and Focus](../guides/kit/overlays-and-focus.md)

Dialogs, sheets, popovers, interactive hover cards, tooltips, menus, menu bars, and pass-through toasts.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `Dialog` / `AlertDialog` / `Sheet` | modal / edge-docked overlays | Backdrop, focus trap, :kbd[Escape] dismiss, focus restoration. |
| `Popover` / `AttachPopover` | anchored portal overlay | Built-in trigger or attaches directly to an existing `ui.Node` (preserving `Access`). |
| `HoverCard` / `AttachHoverCard` | interactive hover card | Opens after `OpenDelay`; stays open while bridging trigger↔card. |
| `Tooltip` / `AttachTooltip` / `TooltipGroup` / `ProvideTooltipGroup` | non-interactive `RoleTooltip` | Virtual-clock hover/focus tooltip with `DescribedBy` and warmup group. |
| `Menu` / `AttachMenu` / `ContextMenu` / `AttachContextMenu` / `PopupContextMenu` / `MenuBar` / `EditMenuItems` | menu suite | Submenus, typeahead, lazy `ItemsFunc`, `OnNativeOpen`, OS `Flyout: true`, structured accelerators. |
| `Toaster` / `NewToastStore` / `UseToastStore` | toast portal and queue | Single-deadline timers, hover/focus pause, `Presence` transitions. |

### Key Configuration Fields

#### `HoverCardOpts` and `TooltipOpts`

::param-field
+++
name = "OpenDelay / CloseDelay"
type = "time.Duration"
default = "300ms / 200ms (HoverCard)"
+++
Set `HasOpenDelay: true` / `HasCloseDelay: true` to explicitly pass `0` for instant open/close.
::

::param-field
+++
name = "Interactive / Group"
type = "bool / *focus.HoverDelayGroup"
+++
`TooltipOpts` only: allow hovering inside the tooltip or share warmup/cooldown timing across siblings.
::

#### `MenuOpts`

::param-field
+++
name = "Flyout / FlyoutMaterial / FlyoutFadeIn"
type = "bool"
+++
Renders menus inside native OS-backed flyout windows that escape parent window bounds.
::

::param-field
+++
name = "ItemsFunc / OnNativeOpen"
type = "func() []MenuItem / func(geom.RectF) bool"
+++
Build items lazily only while open, and optionally delegate to a native OS popup menu (`c.PopupMenu`).
::

### Full API Surface

```go [kit_overlay.go]
var TooltipGroup ui.EnvKey[*focus.HoverDelayGroup]
func ProvideTooltipGroup(c *ui.Ctx, opts focus.HoverDelayOpts, body func())

func Dialog(c *ui.Ctx, open *ui.State[bool], render func(*ui.Ctx, DialogParts), opts ...DialogOpts)
func AlertDialog(c *ui.Ctx, open *ui.State[bool], render func(*ui.Ctx, DialogParts), opts ...DialogOpts)
func Sheet(c *ui.Ctx, open *ui.State[bool], side SheetSide, render func(*ui.Ctx, DialogParts), opts ...DialogOpts)
func Popover(c *ui.Ctx, open *ui.State[bool], renderTrigger func(*ui.Ctx, ui.Node, bool), renderContent func(*ui.Ctx, PopoverContent), opts ...PopoverOpts) ui.Node
func AttachPopover(c *ui.Ctx, el ui.Node, open *ui.State[bool], renderContent func(*ui.Ctx, PopoverContent), opts ...PopoverOpts) ui.Node
func HoverCard(c *ui.Ctx, renderTrigger func(*ui.Ctx, ui.Node, bool), renderContent func(*ui.Ctx, HoverCardContent), opts ...HoverCardOpts) ui.Node
func AttachHoverCard(c *ui.Ctx, el ui.Node, renderContent func(*ui.Ctx, HoverCardContent), opts ...HoverCardOpts) ui.Node
func Tooltip(c *ui.Ctx, renderTrigger func(*ui.Ctx, ui.Node), renderTip func(*ui.Ctx, ui.Node, OverlayState), opts ...TooltipOpts) ui.Node
func AttachTooltip(c *ui.Ctx, el ui.Node, renderTip func(*ui.Ctx, ui.Node, OverlayState), opts ...TooltipOpts) ui.Node
func Menu(c *ui.Ctx, open *ui.State[bool], items []MenuItem, renderTrigger func(*ui.Ctx, ui.Node, bool), renderItem func(*ui.Ctx, ui.Node, MenuItem, MenuRenderItemState), opts ...MenuOpts) ui.Node
func AttachMenu(c *ui.Ctx, el ui.Node, open *ui.State[bool], items []MenuItem, renderItem func(*ui.Ctx, ui.Node, MenuItem, MenuRenderItemState), opts ...MenuOpts) ui.Node
func ContextMenu(c *ui.Ctx, items []MenuItem, renderTarget func(*ui.Ctx, ui.Node), renderItem func(*ui.Ctx, ui.Node, MenuItem, MenuRenderItemState), opts ...ContextMenuOpts) ui.Node
func AttachContextMenu(c *ui.Ctx, el ui.Node, items []MenuItem, renderItem func(*ui.Ctx, ui.Node, MenuItem, MenuRenderItemState), opts ...ContextMenuOpts) ui.Node
func PopupContextMenu(c *ui.Ctx, opts PopupContextMenuOpts)
func MenuBar(c *ui.Ctx, sections []MenuBarSection, renderTrigger func(*ui.Ctx, MenuBarTriggerParts), renderItem func(*ui.Ctx, ui.Node, MenuItem, MenuRenderItemState), opts ...MenuBarOpts) ui.Node
func EditMenuItems(enabled func(cmd string) bool, run func(cmd string)) []MenuItem
func Toaster(c *ui.Ctx, store *ToastStore, renderToast func(*ui.Ctx, ToastParts), opts ...ToasterOpts)

type OverlayState struct { Open, Entering, Exiting, InFlyout, HasMaterial bool; Progress ui.Channel }
type SheetSide uint8     // SheetRight, SheetLeft, SheetTop, SheetBottom
type CtrlClickMode uint8 // CtrlClickAuto, CtrlClickEnable, CtrlClickDisable
type MenuCloseMode uint8 // MenuCloseDefault, MenuCloseAlways, MenuCloseNever
type MenuItemKind uint8  // MenuAction, MenuCheckbox, MenuRadio, MenuSeparator, MenuGroup, MenuSubmenu, MenuPalette

type DialogParts struct { Backdrop, Panel ui.Node; State OverlayState; Close func(); SetInitialFocus func(*ui.Ref) }
type DialogOpts struct {
	Label, Description, TestID string
	Alert, NonModal, NoDismissOnOutside, NoDismissOnEscape, NoFocusTrap bool
	InitialFocus, ReturnFocus *ui.Ref; ZOrder int32; Transition ui.TransitionSpec
	OnBeforeDismiss func(ui.DismissReason) bool; OnDismiss func(ui.DismissReason)
}
type PopoverContent struct { Handle ui.Node; State OverlayState; TriggerKey ui.NodeKey; Close func() }
type PopoverOpts struct {
	Anchor ui.AnchorOpts; ZOrder int32
	Modal, Disabled, NoDismissOnOutside, NoDismissOnEscape, FocusTrap bool
	HasPopup input.AccessPopup; Label, Description, TestID string; Transition ui.TransitionSpec
	OnOpenChange func(bool); OnBeforeDismiss func(ui.DismissReason) bool; OnDismiss func(ui.DismissReason)
}
type HoverCardContent struct { Handle ui.Node; State OverlayState; TriggerKey ui.NodeKey; Close func() }
type HoverCardOpts struct {
	OpenDelay, CloseDelay time.Duration; HasOpenDelay, HasCloseDelay bool
	OpenOnFocus, NoDismissOnEscape, Disabled bool; ZOrder int32
	Anchor ui.AnchorOpts; Label, Description, TestID string
	Transition ui.TransitionSpec; OnOpenChange func(bool)
}
type TooltipOpts struct {
	Group *focus.HoverDelayGroup
	OpenDelay, CloseDelay, BridgeGrace time.Duration; HasOpenDelay, HasCloseDelay, Interactive, Disabled bool
	ZOrder int32; Anchor ui.AnchorOpts; Label, Description, TestID string; Transition ui.TransitionSpec
}

type MenuItem struct {
	ID string; Kind MenuItemKind; Label, Shortcut, Accelerator, GroupLabel string
	ShortcutKey input.Key; ShortcutMods input.Modifiers
	Disabled, Checked bool; Swatch ui.Color; Children []MenuItem; Data any
	OnSelect func(); OnSelectEvent func(*ui.InputEvent)
}
// NativeAccelerator() string
type MenuRenderItemState struct {
	Highlighted, Focused, Disabled, Checked, SubmenuOpen bool
	PaletteIndex int; SelectSwatch func(swatchIndex int); Index, Count int
}
type MenuOpts struct {
	Anchor ui.AnchorOpts; ZOrder int32; Disabled, NoLoop bool
	CloseOnSelect MenuCloseMode; SubmenuSide ui.AnchorSide; TypeaheadReset time.Duration
	Label, Description, TestID string; Transition ui.TransitionSpec
	Flyout, FlyoutMaterial, FlyoutFadeIn bool; FlyoutRadius, FlyoutSubmenuPad float32
	ItemsFunc func() []MenuItem; OnNativeOpen func(anchor geom.RectF) bool
	RenderContainer func(*ui.Ctx, ui.Node, OverlayState)
	OnSelect func(MenuItem); OnOpenChange func(bool)
	OnBeforeDismiss func(focus.DismissReason) bool; OnDismiss func(focus.DismissReason)
}
type ContextMenuOpts struct {
	Open *ui.State[bool]; NonFocusable, Disabled, NoLoop bool; ZOrder int32
	CloseOnSelect MenuCloseMode; SubmenuSide ui.AnchorSide; TypeaheadReset time.Duration
	Label, Description, TestID string; CtrlClick CtrlClickMode; Transition ui.TransitionSpec
	Flyout, FlyoutMaterial, FlyoutFadeIn bool; FlyoutRadius, FlyoutSubmenuPad float32
	ItemsFunc func() []MenuItem; RenderContainer func(*ui.Ctx, ui.Node, OverlayState)
	OnNativeOpen func(x, y float32) bool; OnSelect func(MenuItem); OnOpenChange func(bool)
	OnBeforeDismiss func(focus.DismissReason) bool; OnDismiss func(focus.DismissReason)
}
type PopupContextMenuOpts struct {
	ContextMenuOpts; X, Y float32; Target *ui.Ref; TargetBounds geom.RectF
	Items []MenuItem; RenderItem func(*ui.Ctx, ui.Node, MenuItem, MenuRenderItemState)
}
type MenuBarSection struct { ID, Label string; Disabled bool; Items []MenuItem }
type MenuBarTriggerParts struct { Handle ui.Node; Section MenuBarSection; Index int; Open bool }
type MenuBarOpts struct {
	ZOrder int32; CloseOnSelect MenuCloseMode; NoLoop bool; SubmenuSide ui.AnchorSide
	TypeaheadReset time.Duration; Label, Description, TestID string; Transition ui.TransitionSpec
	Flyout, FlyoutMaterial, FlyoutFadeIn bool; FlyoutRadius, FlyoutSubmenuPad float32
	RenderContainer func(*ui.Ctx, ui.Node, OverlayState)
	OnSelect func(MenuBarSection, MenuItem); OnOpenChange func(activeIndex int)
}

type ToastSeverity uint8 // ToastInfo, ToastSuccess, ToastWarning, ToastError
type ToastPosition uint8 // ToastBottomRight, ToastBottomLeft, ToastTopRight, ToastTopLeft, ToastTopCenter, ToastBottomCenter
type ToastSpec struct { Title, Description string; Severity ToastSeverity; Duration time.Duration; Data any; NonDismissible bool; OnDismiss func() }
type ToastItem struct { ID uint64; Spec ToastSpec; Elapsed time.Duration; Paused bool }
type ToastParts struct { Handle ui.Node; Item ToastItem; State OverlayState; Dismiss func() }
type ToasterOpts struct {
	MaxVisible int; ZOrder int32; NoModalExempt, NoPauseOnHover, NoPauseOnFocus bool
	Position ToastPosition; Margin ui.Edge; Gap float32; Label, TestID string; Transition ui.TransitionSpec
}
type ToastStore struct { /* thread-safe reactive queue */ }
func NewToastStore() *ToastStore
func UseToastStore(c *ui.Ctx) *ToastStore
// Push(ToastSpec) uint64; Update(uint64, ToastSpec) bool; Dismiss(uint64); DismissAll();
// Pause(uint64, bool); Step(time.Duration); Items(*ui.Ctx) []ToastItem; Len() int
```

## `kit/pane`

`ekesti.dev/etch/kit/pane` · :badge[L3]{variant="accent"} · [Panes](../guides/kit/pane.md)

Split views, multi-pane resizable `PanelGroup`, collapsible `Sidebar`, and clipped GPU-scrollable `ScrollArea`.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `SplitPane` | `func(*ui.Ctx, *ui.State[float32], first, second, sash, ...SplitPaneOpts) ui.Node` | Two-pane ARIA splitter. |
| `PanelGroup` / `NewPanelGroupState` / `UsePanelGroupState` | multi-pane splitter | Normalized `ui.Flex` shares with `ui.Memo`-isolated pane bodies across drags and collapses. |
| `Sidebar` / `NewSidebarState` / `UseSidebarState` | collapsible sidebar | Leading/trailing `ui.Memo`-isolated sidebar with optional resize handle and `ToggleButton`. |
| `ScrollArea` | `func(*ui.Ctx, *ui.ScrollState, func(*ui.Ctx), ...ScrollAreaOpts) ui.Node` | GPU-scrollable container with headless or built-in overlay scrollbars. |

### Key Configuration Fields

#### `PanelSpec` and `ScrollAreaOpts`

::param-field
+++
name = "PanelSpec.InitialSize / MinSize / MaxSize"
type = "float32"
+++
Fractional shares in `[0, 1]` summing to `1.0` (or percentages summing to `100`, auto-normalized). All-zero distributes equally.
::

::param-field
+++
name = "ScrollAreaOpts.Scrollbar / RenderVBar / RenderHBar"
type = "ScrollbarStyle / render callbacks"
+++
Built-in overlay scrollbar styling (`AutoHide`, `IdleDelay`, `ReserveGutter`) or custom headless scrollbar renderers.
::

### Full API Surface

```go [kit_pane.go]
type SidebarSide uint8          // SidebarLeading, SidebarTrailing
type ScrollbarOrientation uint8 // ScrollVertical, ScrollHorizontal

func SplitPane(c *ui.Ctx, ratio *ui.State[float32], renderFirst func(*ui.Ctx, ui.Node), renderSecond func(*ui.Ctx, ui.Node), renderSash func(*ui.Ctx, ui.Node, SashState), opts ...SplitPaneOpts) ui.Node
func PanelGroup(c *ui.Ctx, state *PanelGroupState, specs []PanelSpec, opts ...PanelGroupOpts) ui.Node
func Sidebar(c *ui.Ctx, renderSidebar func(*ui.Ctx, ui.Node, SidebarAPI), renderContent func(*ui.Ctx, ui.Node), renderHandle func(*ui.Ctx, ui.Node, SidebarHandleState), opts ...SidebarOpts) ui.Node
func ScrollArea(c *ui.Ctx, scroll *ui.ScrollState, renderContent func(*ui.Ctx), opts ...ScrollAreaOpts) ui.Node

type SashState struct { Ratio float32; Dragging, Hovered, Focused, Collapsed bool; Index int }
type SplitPaneOpts struct {
	Orientation focus.Orientation
	MinFirst, MinSecond, MinRatio, MaxRatio, SashSize, Step, LargeStep, DefaultRatio float32
	Collapsible, Disabled bool; Label, Description, TestID string; OnChange, OnDragEnd func(float32)
}

type PanelSpec struct {
	ID string; InitialSize, MinSize, MaxSize float32; Collapsed, Collapsible bool
	Label, TestID string; Render func(*ui.Ctx, ui.Node, PanelState)
}
type PanelState struct { ID string; Index int; Size, PixelSize float32; Collapsed bool }
type PanelHandleState struct { Index int; Dragging, Hovered, Focused bool }
type PanelGroupOpts struct {
	Orientation focus.Orientation; HandleSize, Step, LargeStep float32; Disabled bool
	Label, Description, TestID string; RenderHandle func(*ui.Ctx, ui.Node, PanelHandleState)
	HandleLabel func(int) string; OnChange, OnDragEnd func([]float32)
}
type PanelGroupState struct { /* unexported */ }
func NewPanelGroupState(specs []PanelSpec) *PanelGroupState
func UsePanelGroupState(c *ui.Ctx, specs []PanelSpec) *PanelGroupState
// Sizes() []float32; Collapsed() []bool; ToggleCollapse(idx int) bool; Reset()

type SidebarAPI struct { Collapsed bool; Width float32; Toggle func(); SetWidth func(float32) /* unexported */ }
func (a SidebarAPI) ToggleButton(c *ui.Ctx) ui.Node
type SidebarHandleState struct { Width float32; Dragging, Hovered, Focused, Collapsed bool }
type SidebarOpts struct {
	Side SidebarSide; Width *ui.State[float32]; Collapsed *ui.State[bool]
	DefaultWidth, MinWidth, MaxWidth, CollapsedWidth float32; Resizable bool
	HandleSize, Step, LargeStep float32; Disabled bool
	Label, HandleLabel, ToggleLabel, Description, TestID string
	OnWidthChange, OnDragEnd func(float32); OnCollapse func(bool)
}
type SidebarState struct { Width *ui.State[float32]; Collapsed *ui.State[bool] }
func NewSidebarState(defaultWidth float32, collapsed bool) *SidebarState
func UseSidebarState(c *ui.Ctx, defaultWidth float32, collapsed bool) *SidebarState

type ScrollbarParts struct {
	Orientation ScrollbarOrientation; Track, Thumb ui.Node
	Progress, Opacity ui.Channel; ThumbSize, ThumbOffset, MaxOffset float32
	Visible, Dragging, Hovered, Active bool
}
type ScrollbarStyle struct {
	Enabled bool; ThumbColor, HoverColor, TrackColor ui.Color
	Thickness, HoverThickness, Inset, EndInset, Radius float32
	AutoHide bool; IdleDelay, FadeDuration time.Duration; ReserveGutter bool
}
type ScrollAreaOpts struct {
	Axes ui.ScrollAxes; Dir ui.Dir; MinThumbSize, ScrollbarSize float32
	ScrollOpts ui.ScrollOpts; Scrollbar ScrollbarStyle; Label, Description, TestID string
	RenderVBar, RenderHBar func(*ui.Ctx, ScrollbarParts)
}
```

## `kit/focus`

`ekesti.dev/etch/kit/focus` · :badge[L3]{variant="accent"} · [Overlays and Focus](../guides/kit/overlays-and-focus.md)

Shared WAI-ARIA focus, selection, typeahead, dismiss reason, and tooltip hover-delay primitives used across `kit/*`.

### Symbol Index

| Symbol | Signature | Notes |
| :--- | :--- | :--- |
| `DismissReason` | `type DismissReason = ui.DismissReason` | Aliases `Programmatic`, `Escape`, `Outside`, `Selection`, `Blur`. |
| `NewRovingController` / `UseRovingController` | `func(RovingOpts, ...int) *RovingController` | Roving tabindex controller (`HandleKey`, `Move`, `BeginVirtual`). |
| `NewSelectionModel` / `UseSelectionModel` / `NewKeyedSelectionModel` / `UseKeyedSelectionModel` | reactive selection model | Single, multiple, or range selection with `HandleClick`. |
| `Typeahead` | `type Typeahead struct { ResetDelay time.Duration }` | Buffered prefix typeahead matcher (`MatchKey`, `MatchText`). |
| `NewHoverDelayGroup` / `UseHoverDelayGroup` | `func(...HoverDelayOpts) *HoverDelayGroup` | Shared warmup/cooldown timer group for sibling tooltips. |

### Full API Surface

```go [kit_focus.go]
type DismissReason = ui.DismissReason
const (DismissProgrammatic, DismissEscape, DismissOutside, DismissSelection, DismissBlur)

type Orientation uint8   // Horizontal, Vertical, Both
type SelectionMode uint8 // SelectionSingle, SelectionMultiple, SelectionNone

type RovingOpts struct { Orientation Orientation; Loop, RTL bool; PageStep int }
type RovingController struct { /* unexported */ }
func NewRovingController(opts RovingOpts, activeIndex ...int) *RovingController
func UseRovingController(c *ui.Ctx, opts RovingOpts, activeIndex ...int) *RovingController
// Begin(int); BeginVirtual(int, func(int) bool); Register(int, *ui.Ref, bool); SetOpts(RovingOpts);
// Count() int; RefAt(int) *ui.Ref; ActiveIndex() int; TrackActive(*ui.Ctx) int; SetActive(int);
// FocusItem(int) bool; TabIndex(*ui.Ctx, int) int; FirstEnabled() (int, bool); LastEnabled() (int, bool);
// Move(cur, step int) (int, bool); HandleKey(*ui.Ctx, int, *ui.InputEvent) (int, bool)

type SelectionModel[T any] struct { /* unexported */ }
func NewSelectionModel[T any](mode SelectionMode, initial ...T) *SelectionModel[T]
func UseSelectionModel[T any](c *ui.Ctx, mode SelectionMode, initial ...T) *SelectionModel[T]
func NewKeyedSelectionModel[T any](mode SelectionMode, key func(T) string, initial ...T) *SelectionModel[T]
func UseKeyedSelectionModel[T any](c *ui.Ctx, mode SelectionMode, key func(T) string, initial ...T) *SelectionModel[T]
// Mode() SelectionMode; SetMode(SelectionMode); HasKey() bool; SetKey(func(T) string);
// SetOnChange(func([]T)); Version(*ui.Ctx) uint64; Count() int; Items() []T; First() (T, bool);
// IsSelected(T) bool; Select(T); Deselect(T); Toggle(T); SetSelected(...T); Clear();
// SelectAll([]T, func(T) bool); SelectFromAnchor([]T, T, func(T) bool); SelectRange([]T, T, T) bool;
// HandleClick([]T, T, input.Modifiers, func(T) bool) bool

type Typeahead struct { ResetDelay time.Duration /* unexported */ }
func (t *Typeahead) Clear()
func (t *Typeahead) MatchKey(ev *ui.InputEvent, count, start int, label func(int) string, disabled func(int) bool) (int, bool)
func (t *Typeahead) MatchText(s string, now time.Duration, count, start int, label func(int) string, disabled func(int) bool) (int, bool)

type HoverDelayOpts struct { OpenDelay, CloseDelay, SkipDelay time.Duration }
type HoverDelayGroup struct { /* unexported */ }
func NewHoverDelayGroup(opts ...HoverDelayOpts) *HoverDelayGroup
func UseHoverDelayGroup(c *ui.Ctx, opts ...HoverDelayOpts) *HoverDelayGroup
// AllocID() uint64; Activate(uint64); Deactivate(uint64, time.Duration); ActiveID(*ui.Ctx) uint64;
// OpenDelay() time.Duration; CloseDelay() time.Duration; EffectiveOpenDelay(time.Duration) time.Duration; IsWarm(time.Duration) bool
```
