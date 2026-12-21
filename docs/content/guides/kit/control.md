+++
title = "Controls (kit/control)"
nav_title = "Controls"
description = "Headless buttons, links, checkboxes, switches, radio groups, sliders, accordions, form fields, and color pickers in kit/control."
+++

# Controls (`kit/control`)

Headless interactive controls (`ekesti.dev/etch/kit/control`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](./index.md) for composition patterns, scope isolation, and `ItemKey` rules.

## Buttons, Links and Toggles

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `control.Button` | `Button(c, onClick, opts ...ButtonOpts) ui.Node` | `RoleButton` (override via `Role`); click, :kbd[Enter], :kbd[Space], middle-click (`OnPress`), AT `AccessPress` |
| `control.ToggleButton` | `ToggleButton(c, pressed, render, opts ...ToggleButtonOpts) ui.Node` | `RoleToggleButton` + `AccessChecked` inside an isolated `ui.Scope` |
| `control.Link` | `Link(c, onNavigate, opts ...LinkOpts) ui.Node` | `RoleLink` (+ `Current`); click, :kbd[Enter], `AccessPress` (**not** :kbd[Space]) |
| `control.Checkbox` | `Checkbox(c, state *ui.State[CheckState], render, opts ...CheckboxOpts) ui.Node` | Tri-state (`CheckUnchecked`, `CheckChecked`, `CheckMixed`); `AllowMixedCycle` cycles all three |
| `control.Toggle` | `Toggle(c, checked *ui.State[bool], render, opts ...ToggleOpts) ui.Node` | Two-state (`RoleCheckBox` default; override via `Role`); click, :kbd[Space], :kbd[Enter] |
| `control.Switch` | `Switch(c, checked *ui.State[bool], render, opts ...SwitchOpts) ui.Node` | Thin wrapper over `Toggle` with `RoleSwitch` |
| `control.CheckboxGroup[T]` | `CheckboxGroup(c, sel, items, render, opts ...CheckboxGroupOpts[T]) ui.Node` | `RoleGroup` with per-item isolated `RoleCheckBox` (`PosInSet`/`SetSize`); pair with `GroupCheckState` |

:::accordion
::accordion-item{title="Shared ButtonOpts / ToggleButtonOpts / LinkOpts fields"}
- `Label`, `Description`, `TestID`, `KeyShortcuts`, `Disabled`, `DescribedBy` — common metadata and refs.
- `Busy`, `Role`, `States`, `OnAction func(input.AccessActionKind)` — `ButtonOpts` only.
- `PreserveFocus` (`ButtonOpts`, `ToggleButtonOpts`) — keeps focus on previous node (ideal for editor toolbars).
- `StopPropagation` (`ButtonOpts`, `ToggleButtonOpts`) — stops pointer-down, click, and key-down bubbling.
- `OnPress func(*ui.InputEvent)` (`ButtonOpts`, `LinkOpts`) — runs before `onClick`/`onNavigate` with button and modifiers.
- `OnChange func(bool)` (`ToggleButtonOpts`) — called after `pressed` flips.
- `Current input.AccessCurrent` (`LinkOpts`) — e.g. `input.CurrentPage`.
- Checkboxes/Toggles/Switches also honor `ReadOnly`, `Invalid`, `DescribedBy`, `ErrorMessage`.
::
:::

```go [switch_example.go]
notifications := ui.UseState(c, true)

control.Switch(c, notifications, func(c *ui.Ctx, h ui.Node, on bool) {
	t := float32(0)
	if on {
		t = 1
	}
	prog := ui.Spring(c, t, ui.SpringSnappy())
	trackBg := ui.Mix(c, ui.Hex(0x334155), ui.Hex(0x2563EB), prog)
	thumbX := ui.Lerp(c, 0, 16, prog)

	h.Gap(10).Cross(ui.AlignCenter).Body(func() {
		ui.Box(c).Size(ui.Px(36), ui.Px(20)).Radius(10).PadAll(2).Bg(trackBg).Body(func() {
			thumb := ui.Box(c).Size(ui.Px(16), ui.Px(16)).Radius(8).Bg(ui.Hex(0xF8FAFC))
			thumb.Bind().TranslateX(thumbX)
		})
		ui.Text(c, "Desktop notifications", ui.TextStyle{Size: 13})
	})
}, control.SwitchOpts{
	Label: "Desktop notifications",
})
```

## `RadioGroup[T]`

```go [radio_signature.go]
func RadioGroup[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, h ui.Node, item T, st RadioItemState),
	opts ...RadioGroupOpts[T],
) ui.Node
```

`RoleRadioGroup` with roving `RoleRadio` items (`RadioItemState{Selected, Focused, Disabled bool; Index, Count int}`). Arrows rove and immediately select (unless `ReadOnly`); :kbd[Home] / :kbd[End] jump to first/last enabled.

::param-field
+++
name = "Orientation / NoLoop / Dir"
type = 'focus.Orientation / bool / ui.Dir'
default = "Horizontal / false / DirAuto"
+++
Axis (`Row` vs `Col`), wrap disable, and direction override (`DirAuto` inherits `c.Env().RightToLeft`).
::

::param-field
+++
name = "Disabled / ReadOnly / Invalid / Segment"
type = 'bool'
+++
ARIA states (`Segment` adds `AccessSegment`).
::

::param-field
+++
name = "ItemKey / ItemLabel / ItemDisabled / ItemTestID"
type = 'funcs'
+++
Per-item callbacks (`ItemKey` required if `T` is non-comparable; see [L3 Kit Overview](./index.md)).
::

::param-field
+++
name = "Container / OnChange"
type = 'func(*ui.Ctx) ui.Node / func(T)'
+++
Optional root container builder and selection callback.
::

```go [radio_group.go]
plan := ui.UseState(c, "Pro")
plans := []string{"Free", "Pro", "Team"}

control.RadioGroup(c, plan, plans, func(c *ui.Ctx, h ui.Node, item string, st control.RadioItemState) {
	ringCol := ui.Hex(0x475569)
	if st.Selected {
		ringCol = ui.Hex(0x3B82F6)
	}
	h.Gap(8).PadXY(10, 6).Radius(6).Cross(ui.AlignCenter).
		Interactive(ui.Interactive{
			Hover:  ui.Visual{}.Bg(ui.RGBA(1, 1, 1, 0.05)),
			Spring: ui.SpringSnappy(),
		}).
		Body(func() {
			ui.Box(c).Size(ui.Px(16), ui.Px(16)).Radius(8).Center().
				Border(ui.Stroke(2, ringCol)).
				Body(func() {
					if st.Selected {
						ui.Box(c).Size(ui.Px(8), ui.Px(8)).Radius(4).Bg(ui.Hex(0x3B82F6))
					}
				})
			ui.Text(c, item, ui.TextStyle{Size: 13})
		})
}, control.RadioGroupOpts[string]{
	Orientation: focus.Vertical,
	Label:       "Billing plan",
}).Gap(4)
```

## `Slider` and `RangeSlider`

```go [slider_signatures.go]
func Slider(c *ui.Ctx, value *ui.State[float64], render func(*ui.Ctx, SliderParts), opts ...SliderOpts) ui.Node
func RangeSlider(c *ui.Ctx, low, high *ui.State[float64], render func(*ui.Ctx, RangeSliderParts), opts ...RangeSliderOpts) ui.Node
```

Lazy `*Parts` slot builders with pointer capture, track measurement, `RoleSlider`, and AT `ActionIncrement | ActionDecrement | ActionSetValue`. Arrows step by `Step`, :kbd[PageUp] / :kbd[PageDown] by `LargeStep`, :kbd[Home] / :kbd[End] jump to bounds.

::param-field
+++
name = "Min / Max / HasMax"
type = 'float64 / bool'
default = "0 / 100"
+++
Range bounds (`Max` defaults to `100` when `Min==0 && Max==0 && !HasMax`).
::

::param-field
+++
name = "Step / LargeStep"
type = 'float64'
default = "1 (span > 1) or span/100"
+++
Arrow and page step increments.
::

::param-field
+++
name = "Orientation / Inverted"
type = 'focus.Orientation / bool'
default = "Horizontal / false"
+++
Slider axis and inverted value direction.
::

::param-field
+++
name = "MinGap / LowLabel / HighLabel"
type = 'float64 / string'
+++
`RangeSliderOpts` minimum separation and thumb ARIA labels.
::

::param-field
+++
name = "ValueText / OnChange / OnChangeEnd"
type = 'funcs'
+++
Spoken AT label and continuous/commit callbacks (`RangeSlider` receives `(low, high)`).
::

Parts: `SliderParts{Root, Track(), Thumb(), Value, Fraction, Dragging, Disabled}` · `RangeSliderParts{Root, Track(), LowThumb(), HighThumb(), Low, High, LowFraction, HighFraction, DraggingLow, DraggingHigh, Disabled}`.

## `Progress`, `Meter`, `ObservedText`, `Disclosure` and `Accordion[T]`

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `control.Progress` | `Progress(c, value float64, opts ...ProgressOpts) ui.Node` | `RoleProgress` (`0..100` default); `Indeterminate: true` sets `Now = Min - 1` |
| `control.Meter` | `Meter(c, value float64, opts ...MeterOpts) ui.Node` | `RoleMeter` with `Low`/`High`/`Optimum` (`Has*` flags for explicit `0`) |
| `control.ClassifyMeter` | `ClassifyMeter(val float64, opts MeterOpts) MeterStatus` | Classifies `MeterOptimum`, `MeterSuboptimum`, `MeterCritical` |
| `control.ObservedText` | `ObservedText(c, ch ui.Channel, format func(float32) string, opts ...ObservedTextOpts) ui.Node` | Isolated 1-node `ui.Scope` subscribing via `ch.Observe(c)` to format live L1 channels (rolling counters, percentages, scroll readouts) with zero parent rebuilds and zero `l2_anim_heavy_scope` warnings; defaults to `"%.0f"` when `format == nil`, inheriting `ui.EnvTextStyle()` and `ui.EnvFg()` |
| `control.Disclosure` | `Disclosure(c, open, renderHeader, renderPanel, opts ...DisclosureOpts)` | `RoleDisclosure` + `Controls` + [`ui.Presence`](../motion/presence-and-flip.md) (`Transition`, `Fold`, `KeepMounted`); `Fold: true` smoothly animates clipped layout height with a `ui.Memo`-isolated panel body (zero body rebuilds while folding) and snaps cleanly under `ReduceMotion` |
| `control.Accordion[T]` | `Accordion(c, openItems, items, renderItem, opts ...AccordionOpts[T])` | Roving `RoleDisclosure` sections; single-open unless `Multiple: true`, `Collapsible: true` allows closing last, and `Fold: true` enables smooth clip-height folding |

```go [observed_text_and_fold.go]
// Rolling percentage bound to an L1 spring without rebuilding the surrounding view:
prog := ui.Spring(c, pctTarget, ui.SpringSnappy())
control.ObservedText(c, prog, func(v float32) string {
	return fmt.Sprintf("%.0f%%", v*100)
}, control.ObservedTextOpts{Style: ui.TextStyle{Size: 13, Weight: 600}})

// Smooth clip-height fold disclosure (panel body is ui.Memo-isolated while folding):
control.Disclosure(c, open,
	func(c *ui.Ctx, h ui.Node, isOpen bool) {
		h.PadXY(12, 8).Body(func() { ui.Text(c, "Advanced options") })
	},
	func(c *ui.Ctx, h ui.Node, st control.DisclosureState) {
		h.PadAll(12).Body(func() { renderAdvancedForm(c) })
	},
	control.DisclosureOpts{Fold: true},
)
```

## `FormField`

Coordinates `Label()`, `Description()`, `Error()` (`RoleAlert`, auto `c.Alert` unless `NoLiveError`), `LabelText` / `DescriptionText` / `ErrorText` (raw strings mirrored from `FormFieldOpts` so callers never duplicate strings), and `BindControl(h)` (attaches `ControlRef`, `DescribedBy`, `SetInvalid`, `ErrorMessage`). Clicking `Label()` focuses the bound control.

::callout
+++
type = "important"
title = "Slot ordering when opts.Label is empty"
+++
Call **`p.Label()` before `p.BindControl(...)`** when `opts.Label == ""` so `BindControl` can link the lazily allocated label ref.
::

```go [email_field.go]
func EmailField(c *ui.Ctx, email *ui.State[string], errText string) {
	borderCol := ui.Hex(0x334155)
	if errText != "" {
		borderCol = ui.Hex(0xEF4444)
	}
	control.FormField(c, func(c *ui.Ctx, p control.FormFieldParts) {
		p.Root.Gap(4)
		p.Label().Body(func() {
			ui.Text(c, "Email address", ui.TextStyle{Size: 12, Weight: 500})
		})
		p.BindControl(
			edit.TextInput(c, email, edit.TextInputOpts{
				Placeholder: "you@example.com",
				Invalid:     p.Invalid,
				Style:       ui.TextStyle{Size: 13},
			}).W(ui.Fill).PadXY(10, 6).Radius(6).Border(ui.Stroke(1, borderCol)),
		)
		if p.HasError {
			p.Error().Body(func() {
				ui.Text(c, errText, ui.TextStyle{Size: 11}).Fg(ui.Hex(0xEF4444))
			})
		}
	}, control.FormFieldOpts{
		Label: "Email address",
		Error: errText,
	})
}
```

## `ColorPicker`

```go [color_picker_sig.go]
func ColorPicker(
	c *ui.Ctx,
	color *ui.State[ui.Color],
	render func(c *ui.Ctx, parts ColorPickerParts),
	opts ...ColorPickerOpts,
) ui.Node
```

HSV/Alpha picker using immediate [`Node.OnPan`](../motion/scroll-and-pan.md) (`Slop: -1`) and GPU gradient `FillBrush` slots: `SVPlane()`, `HueBar()`, optional `AlphaBar()` (`ShowAlpha: true`). Retains internal hue/sat when `Val`/`Alpha` hits `0`.

- **Keys**: `SVPlane` arrows `±0.05` (:kbd[Shift]: `±0.01`); `HueBar` (`0..360`) arrows `±5°` (:kbd[Shift]: `±1°`); `AlphaBar` (`0..100%`) arrows `±5%` (:kbd[Shift]: `±1%`); :kbd[Home] / :kbd[End] jump to bounds.
- **Helpers**: `control.RGBToHSV(c)`, `control.HSVToRGB(h, s, v, a)`, `control.FormatHexRGBA(c)`.
