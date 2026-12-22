+++
title = "Controls (kit/control)"
nav_title = "Controls"
description = "Headless buttons, links, checkboxes, switches, radio groups, sliders, disclosures, ObservedText, form fields, color pickers, calendars, and date pickers in kit/control."
+++

# Controls (`kit/control`)

Headless interactive controls (`ekesti.dev/etch/kit/control`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](/guides/kit) for the four composition patterns and `ItemKey` rules, and the [`kit/control` API Reference](/reference/kit/control) for exhaustive option structs, defaults, and helper signatures.

## Buttons, Links, Switches and Checkboxes

`kit/control` splits interactive triggers by WAI-ARIA role and activation semantics:

- **`Button`** (`RoleButton`) activates on click, middle-click (`OnPress`), :kbd[Enter], :kbd[Space], and AT `AccessPress`. Set `PreserveFocus: true` for editor formatting buttons so clicking never steals focus from a text field.
- **`Link`** (`RoleLink`) activates on click, middle-click (`OnPress`), and :kbd[Enter] — **never** :kbd[Space] — and supports `Current: input.CurrentPage`.
- **`ToggleButton`**, **`Toggle`** (default `RoleCheckBox`), **`Switch`** (`RoleSwitch`), and tri-state **`Checkbox`** (`CheckUnchecked` / `CheckChecked` / `CheckMixed`, optional `AllowMixedCycle`) isolate their `*ui.State` reads inside an inner `ui.Scope` so toggling causes zero parent rebuilds.
- **`CheckboxGroup[T]`** binds a slice of items to a `*focus.SelectionModel[T]`; pair it with `control.GroupCheckState(sel, items, disabled)` to drive a "Select all" tri-state parent `Checkbox`.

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

`RadioGroup` pairs `RoleRadioGroup` / `RoleRadio` with [`focus.RovingController`](/reference/kit/focus). Arrow keys rove across enabled items and select immediately (unless `ReadOnly: true`), while :kbd[Home] and :kbd[End] jump to the first and last enabled item. Pass `ItemKey` when `T` is non-comparable.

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

`Slider` and dual-thumb `RangeSlider` use the **Lazy `*Parts`** pattern (`Root`, `Track()`, `Thumb()` / `LowThumb()` / `HighThumb()`). Track clicks jump to the pointer (or nearest thumb on `RangeSlider`), dragging captures the pointer, and thumbs expose independent `RoleSlider` accessibility with arrow (`Step`), :kbd[PageUp]/:kbd[PageDown] (`LargeStep`), and :kbd[Home]/:kbd[End] stepping.

- Use `MinGap` on `RangeSliderOpts` to enforce minimum separation between `low` and `high`.
- Set `HasMax: true` if you intentionally configure `Min: 0, Max: 0` (otherwise zero bounds default to `0..100`).
- Full `SliderOpts` and `RangeSliderOpts` field details live in the [`kit/control` API Reference](/reference/kit/control).

## `Progress`, `Meter`, `ObservedText`, `Disclosure` and `Accordion[T]`

- **`Progress` and `Meter`**: Direct-node gauges (`RoleProgress` and `RoleMeter`, defaulting to `0..100`). `ProgressOpts{Indeterminate: true}` reports `Now = Min - 1` per AT convention; `control.ClassifyMeter(val, opts)` evaluates HTML `<meter>` optimum/low/high thresholds (`MeterOptimum`, `MeterSuboptimum`, `MeterCritical`).
- **`ObservedText`**: Renders formatted live text from an L1 `ui.Channel` (rolling counters, percentages, scroll readouts) inside a dedicated 1-node `ui.Scope` calling `ch.Observe(c)` — zero parent rebuilds and zero [`l2_anim_heavy_scope`](/reference/tooling/diagnostics) warnings.
- **`Disclosure` and `Accordion[T]`**: Expandable sections (`RoleDisclosure` + `Controls`) backed by [`ui.Presence`](/guides/motion/presence-and-flip). Enable `Fold: true` to smoothly animate clipped layout height while wrapping the panel body in `ui.Memo` so complex forms inside never rebuild during 120–144 Hz folding (and snap cleanly under `ReduceMotion`). Set `KeepMounted: true` when closed panels must preserve internal scroll or draft state.

```lineform
@title "Disclosure Fold (ui.Memo) and ObservedText (1-Node Scope)"

row gap=2.0 align=stretch {
  fold: group "Disclosure / Accordion (Fold: true)" badge="0 BODY REBUILDS" {
    col gap=1.1 align=stretch {
      pres: box "ui.Presence" accent sub="L1 Progress [0..1]" detail="Drives enter/exit progress and ReduceMotion snapping"
      clip: box "2-Node Clip Scope" color=cyan sub="Progress.Observe(c)\nH = Px(natH * p)" detail="Tiny scope ticks height + Opacity binding at 120-144 Hz"
      memo: box "ui.Memo(bodyGen)" color=green sub="Caller Panel Subtree\n0 rebuilds while folding" detail="Measured once via OnLayout; stays frozen during height animation"
    }
  }
  obs: group "ObservedText" badge="1-NODE SCOPE" {
    col gap=1.1 align=stretch {
      parent: box "Parent View Scope" fill=solid sub="Rebuilds: 0 / frame" detail="Passes L1 ui.Channel without calling ch.Observe(c)"
      leaf: box "Inner 1-Node Scope" color=blue sub="ch.Observe(c) → fmt" detail="Formats live value (default %.0f), inherits EnvTextStyle & EnvFg"
      txt: box "ui.Text Leaf" fill=dots sub="Zero l2_anim_heavy_scope" detail="Safely under the 20-node animated leaf scope threshold"
    }
  }
}

fold.pres#s -> fold.clip#n "progress" style=signal
fold.clip#s -> fold.memo#n "cached body"
obs.parent#s -> obs.leaf#n "channel" style=signal
obs.leaf#s -> obs.txt#n "formatted"
```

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

`FormField` coordinates a field's label, control, hint, and validation error without forcing layout order: clicking `p.Label()` focuses the bound control, `p.Description()` wires `DescribedBy`, `p.Error()` renders a `RoleAlert` and announces non-empty transitions via `c.Alert` (unless `NoLiveError: true`), and `p.LabelText` / `p.DescriptionText` / `p.ErrorText` mirror the strings from `FormFieldOpts` so you never duplicate copy.

```lineform
@title "FormField Lazy Slots and WAI-ARIA Wiring"

col gap=1.5 align=center {
  root: box "FormField (p.Root)" accent sub="RoleGroup · LabelText · Invalid" detail="Coordinates refs and live error alerts across lazy slots"
  row gap=2.6 align=center {
    slots: group "Lazy ARIA Slots" badge="IDEMPOTENT" {
      col gap=1.1 align=stretch {
        lbl: box "p.Label()" color=blue sub="LabelRef · Click → focus" detail="When opts.Label is empty, links to control via DescribedBy"
        desc: box "p.Description()" color=cyan sub="DescRef · Omitted if unused" detail="Linked via AddDescribedBy when Description is non-empty"
        err: box "p.Error()" color=red sub="ErrorRef · RoleAlert · c.Alert" detail="Linked via AddErrorMessage and forces Invalid = true"
      }
    }
    ctrl: box "p.BindControl(h)" color=green sub="ControlRef · SetInvalid(p.Invalid)\nWires DescribedBy & ErrorMessage" detail="Attaches ControlRef, DescribedBy, and ErrorMessage to any L3 input"
  }
}

root#s -> [slots.lbl#n, ctrl#n]
slots.lbl#e -> ctrl#w "focus" style=signal
slots.desc#e -> ctrl#w "DescribedBy"
slots.err#e -> ctrl#w "ErrorMessage" style=signal
```

::callout
+++
type = "important"
title = "Slot ordering when opts.Label is empty"
+++
Call **`p.Label()` before `p.BindControl(...)`** when `FormFieldOpts.Label == ""` so `BindControl` can link the lazily allocated `LabelRef` via `DescribedBy`.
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
			ui.Text(c, p.LabelText, ui.TextStyle{Size: 12, Weight: 500})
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
				ui.Text(c, p.ErrorText, ui.TextStyle{Size: 11}).Fg(ui.Hex(0xEF4444))
			})
		}
	}, control.FormFieldOpts{
		Label: "Email address",
		Error: errText,
	})
}
```

## `ColorPicker`, `Calendar` and `DatePicker`

- **`ColorPicker`**: Lazy `*Parts` HSV/Alpha picker (`SVPlane()`, `HueBar()`, optional `AlphaBar()` when `ShowAlpha: true`) driven by immediate [`Node.OnPan`](/guides/motion/scroll-and-pan) (`Slop: -1`) and GPU `FillBrush` gradients. Retains internal hue and saturation when `Val` or `Alpha` hits `0`, and provides pure helpers `RGBToHSV`, `HSVToRGB`, and `FormatHexRGBA`.
- **`Calendar` and `DatePicker`**: Headless 6×7 month grid (`MonthGrid`) supporting `CalendarSingle` and inclusive `CalendarRange` (`DateRange{Start, End}`). All dates compare at UTC midnight (`NormalizeDate`, `NormalizeMonth`). `DatePicker` pairs a trigger button with an anchored `Node.Portal` calendar that closes automatically after a single selection or completed range and restores focus to the trigger.

```go [due_date_picker.go]
due := ui.UseState(c, time.Time{})

control.DatePicker(c, control.DatePickerOpts{
	Selected:    due,
	Label:       "Due date",
	Placeholder: "Pick a due date…",
	RenderTrigger: func(c *ui.Ctx, h ui.Node, st control.DatePickerTriggerState) {
		h.PadXY(10, 6).Radius(6).Bg(ui.Hex(0x0F172A)).
			Border(ui.Stroke(1, ui.Hex(0x334155))).
			Body(func() {
				ui.Text(c, st.Text, ui.TextStyle{Size: 13})
			})
	},
	RenderPopup: func(c *ui.Ctx, h ui.Node, calendar func()) {
		h.PadAll(10).Radius(8).Bg(ui.Hex(0x1E293B)).
			Border(ui.Stroke(1, ui.Hex(0x334155))).
			Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6}).
			Body(calendar)
	},
})
```

## Common Pitfalls

- **Visual-only `Bind().Height(...)` on disclosures:** Don't animate disclosure height with `Bind().Height` — it scales only the box visual without reflowing siblings. Use `DisclosureOpts{Fold: true}` or `AccordionOpts{Fold: true}`.
- **Calling `ch.Observe(c)` in a parent scope:** Always render animated numbers through `control.ObservedText` to avoid `l2_anim_heavy_scope` warnings.
- **Explicit zero bounds:** Set `HasMax: true` on `SliderOpts` / `RangeSliderOpts` and `HasLow` / `HasHigh` / `HasOptimum` on `MeterOpts` whenever passing `0` intentionally.
- **Deterministic `Calendar` tests:** Pass an explicit `CalendarOpts.Today` timestamp in `uitest` specs so tests never drift across time zones or midnight boundaries.

Full symbol signatures, option fields, keyboard bindings, and defaults: [`kit/control` API Reference](/reference/kit/control).
