+++
title = "Headless Kit"
nav_title = "Headless Kit"
description = "Seven optional, unstyled, accessible L3 widget packages (kit/*) with WAI-ARIA behavior, roving focus, IME, and virtualization."
collapsed = true
+++

# Headless Kit (`kit/*`)

`ekesti.dev/etch/kit/*` provides seven optional, unstyled, accessible widget packages :badge[L3]{variant="accent"}. Every widget imports strictly public `ui`, `gfx`, and `sys` APIs — imposing **zero themes, colors, or fonts**.

## Guides

:::cards{cols=2}
::card{title="Controls (kit/control)" href="/guides/kit/control" badge="control" description="Button, ToggleButton, Link, Checkbox, Switch, RadioGroup, Slider, RangeSlider, Accordion, FormField, and ColorPicker."}
::
::card{title="Text Editing (kit/edit)" href="/guides/kit/edit" badge="edit" description="UTF-16 IME TextBuffer, TextInput, TextArea, NumberInput, and validated form composition."}
::
::card{title="Collections (kit/collection)" href="/guides/kit/collection" badge="collection" description="Virtualized Listbox, Select, Combobox, CommandPalette, Table with GridMode, TreeView, TagInput, and Sortable."}
::
::card{title="Navigation (kit/nav)" href="/guides/kit/nav" badge="nav" description="Tabs, spring-animated Segmented, Breadcrumb, Toolbar, and multi-view shell recipe."}
::
::card{title="Overlays and Focus" href="/guides/kit/overlays-and-focus" badge="overlay · focus" description="Dialog, AlertDialog, Sheet, Popover, Tooltip, Menu with OS Flyouts, Toaster, and kit/focus primitives."}
::
::card{title="Panes (kit/pane)" href="/guides/kit/pane" badge="pane" description="Headless ScrollArea with customizable scrollbars and resizable SplitPane containers."}
::
:::

## Public-API-Only L3 Boundary

`kit/*` handles WAI-ARIA roles/states, relationships (`Controls`, `DescribedBy`, `ErrorMessage`), live regions (`c.Announce`, `c.Alert`), roving tabindex, buffered typeahead, UTF-16 IME, safe-triangle submenu hover intent, focus restoration, and [`ui.ForN`](../core/layout.md) virtualization. Your design system owns 100% of spacing, typography, color, motion, and child layout.

```lineform
title "L3 Headless Kit Dependency Boundary (Zero internal/*)"

row gap=2.8 align=center {
  ds: box "Design System" fill=solid detail="Application owns 100% of visual craft, spacing, and motion"
  group l3 "L3 Headless Kit" badge="ZERO INTERNAL" {
    col gap=1.4 align=stretch {
      shared: box "control · collection · nav · overlay" detail="WAI-ARIA roles, state machines, and keyboard behavior"
      focus: box "kit/focus" accent detail="Shared roving tabindex, selection model, and typeahead"
      direct: box "edit · pane" fill=dots detail="UTF-16 IME text buffers, scrollbars, and split sashes"
    }
  }
  group pub "Public APIs Only" badge="L2..L0" {
    col gap=1.2 align=stretch {
      ui: box "ui" detail="Node, Scope, Portal, Flyout, and L1 Bind"
      gfx: box "gfx/*" detail="geom, text shaping, canvas, and SVG"
      sys: box "sys/*" detail="input, clipboard, transfer, and desktop services"
    }
  }
}

ds -> l3.shared style=signal
ds -> l3.direct
l3.shared -> l3.focus
l3.focus -> pub.ui style=signal
l3.direct -> pub.gfx
l3.direct -> pub.sys
```

## The Seven `kit/*` Packages

| Package | Primitives | Guide |
| --- | --- | --- |
| `kit/focus` | `RovingController`, `Typeahead`, `SelectionModel[T]`, `DismissReason`, `HoverDelayGroup` | [Overlays and Focus](./overlays-and-focus.md) |
| `kit/control` | `Button`, `ToggleButton`, `Link`, `Checkbox`, `Toggle`, `Switch`, `CheckboxGroup`, `RadioGroup`, `Slider`, `RangeSlider`, `Progress`, `Meter`, `Disclosure`, `Accordion`, `FormField`, `ColorPicker` | [Controls](./control.md) |
| `kit/edit` | `TextBuffer`, `TextInput`, `TextArea`, `NumberInput` | [Text Editing](./edit.md) |
| `kit/collection` | `Listbox`, `Select`, `Combobox`, `CommandPalette`, `Table` (`GridMode`), `TreeView`, `TagInput`, `Sortable` | [Collections](./collection.md) |
| `kit/nav` | `Tabs`, `Segmented`, `Breadcrumb`, `Toolbar` (`CurrentToolbar`/`RegisterToolbarItem`) | [Navigation](./nav.md) |
| `kit/overlay` | `Dialog`, `AlertDialog`, `Sheet`, `Popover`, `Tooltip`, `Menu`, `AttachMenu`, `ContextMenu`, `MenuBar`, `MenuFlyout`, `ToastStore`, `Toaster` | [Overlays and Focus](./overlays-and-focus.md) |
| `kit/pane` | `ScrollArea` (`ScrollbarStyle`, `ScrollbarParts`), `SplitPane` (`SashState`) | [Panes](./pane.md) |

## Four Composition Patterns

:::tabs{label="Composition patterns"}
::tab{label="1. Direct Node" value="node" badge="Simple"}
`Button`, `Link`, `Progress`, `Meter`, `Breadcrumb`, `Toolbar`, `TextInput`, `TextArea` allocate their root node first (preserving enclosing `ui.Key`) and return a pre-wired `ui.Node`.

```go [primary_button.go]
func PrimaryButton(c *ui.Ctx, label string, onClick func()) ui.Node {
	return control.Button(c, onClick, control.ButtonOpts{Label: label}).
		PadXY(14, 8).
		Radius(6).
		Bg(ui.Hex(0x2563EB)).
		Interactive(ui.Interactive{
			Hover:  ui.Visual{}.Bg(ui.Hex(0x1D4ED8)),
			Spring: ui.SpringSnappy(),
		}).
		Body(func() {
			ui.Text(c, label, ui.TextStyle{Size: 13, Weight: 500}).Fg(ui.Hex(0xFFFFFF))
		})
}
```
::
::tab{label="2. Isolated Callback" value="callback" badge="Scoped"}
`Toggle`, `Switch`, `Checkbox`, `ToggleButton`, `RadioGroup`, `CheckboxGroup`, `Listbox`, `TreeView` wrap state reads in an inner `ui.Scope` and pass `(c, h, state)` so toggles and focus moves never rebuild the parent scope.
::
::tab{label="3. Lazy *Parts Slots" value="parts" badge="Multi-part"}
`Slider`, `RangeSlider`, `ColorPicker`, `FormField`, `NumberInput`, `Segmented` pass a `*Parts` struct with `Root` plus idempotent slot builders. Slots are created only where and when you call them — omitted slots are never allocated.

```go [volume_slider.go]
control.Slider(c, vol, func(c *ui.Ctx, p control.SliderParts) {
	p.Root.Size(ui.Px(220), ui.Px(24)).Cross(ui.AlignCenter).Body(func() {
		p.Track().W(ui.Fill).H(ui.Px(4)).Radius(2).Bg(ui.Hex(0x334155)).Body(func() {
			ui.Box(c).Size(ui.Pct(p.Fraction), ui.Fill).Radius(2).Bg(ui.Hex(0x3B82F6))
			p.Thumb().Absolute().Pos(0, -6).Size(ui.Px(16), ui.Px(16)).Radius(8).Bg(ui.Hex(0xF8FAFC))
		})
	})
}, control.SliderOpts{Label: "Volume", Min: 0, Max: 100})
```
::
::tab{label="4. Attach* Decorators" value="attach" badge="Overlays"}
`AttachPopover`, `AttachMenu`, `AttachTooltip`, `AttachContextMenu` wire overlay triggers onto an existing `ui.Node` in the same build pass (preserving and merging existing `Access` fields such as `control.Button` Role/Label/TestID/OnAction), keeping handlers in the caller's scope so open/close rebuilds never duplicate trigger listeners.
::
:::

### Lazy `*Parts` Slot Composition

```lineform
title "Lazy *Parts Slot Composition (control.Slider)"

row gap=2.5 align=center {
  fn: box "control.Slider" accent detail="Wires drag math, keyboard steps, and RoleSlider"
  group root "p.Root (caller-styled)" badge="LAZY SLOTS" {
    col gap=1.2 align=stretch {
      group track "p.Track() — created when called" {
        row gap=1.2 align=center {
          fillbox: box "fill Box" fill=dots detail="Width = Pct(p.Fraction)"
          thumb: box "p.Thumb()" accent detail="Drag handle positioned along track"
        }
      }
      omit: box "Omitted optional slot → 0 nodes" border=dashed detail="Idempotent slot getters allocate nothing if never invoked"
    }
  }
  at: box "AT / Pointer" fill=solid detail="Assistive tree and pointer handlers linked via refs"
}

fn -> root.track.fillbox "fraction" style=signal
root.track.fillbox -> root.track.thumb
fn -> root.omit "skipped" style=dashed
root.track.thumb -> at "refs" style=dashed
```

## Scope Isolation and Performance

Every stateful `kit/*` widget isolates its dynamic reads inside [`ui.Scope`](../core/roots-scopes-and-state.md) or `ui.Memo`:

- Typing in `edit.TextInput` / `TextArea`, toggling `control.Switch`, dragging `control.Slider`, or hovering `overlay.Menu` stays local to that widget.
- `collection.Table` uses per-column `ui.State[float32]` signals so column resizing updates only that column.
- `overlay.Toaster` arms one `c.WakeAfter` deadline for the earliest expiring toast — zero polling.
- `nav.Segmented` animates its indicator pill via L1 [`ui.Spring`](../motion/motion.md) + `h.Bind().TranslateX`/`TranslateY`/`Width`/`Height` with zero rebuilds.

## Generic `[T any]` Identity (`ItemKey` and `RowKey`)

- **Comparable `T`** (`string`, `int`, enums, comparable structs): works automatically with stack-allocated `==` and zero per-item allocations.
- **Non-comparable `T`** (slices, maps, funcs, interfaces): provide `ItemKey func(T) string` (or `RowKey` on `TableOpts`, or `focus.NewKeyedSelectionModel` / `SetKey`). Comparability is checked once per controller and panics immediately with the exact option name if missing.

::callout
+++
type = "tip"
title = "Mutable item structs"
+++
Provide `ItemKey` / `RowKey` even for comparable structs if fields like `Count` or `Unread` mutate, so selection and expansion track logical identity across sorts and filters.
::

## Shared Keyboard and Accessibility Model (`kit/focus`)

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `RovingController` | `focus.RovingController` | Keeps one item at `TabIndex(0)` and siblings at `-1`; handles arrows (RTL-aware), :kbd[Home], :kbd[End], :kbd[PageUp], :kbd[PageDown] |
| `BeginVirtual` | `BeginVirtual(count, isDisabled)` | Virtualized `O(1)`-memory roving mode for `Listbox`, `Select`, `TreeView` via bounded `refMountSlot` maps |
| `Typeahead` | `focus.Typeahead` | Printable prefix buffer (`500ms` default reset) with repeated-letter cycling |
| `DismissReason` | `type DismissReason = ui.DismissReason` | Unified close reason (`Programmatic`, `Escape`, `Outside`, `Selection`, `Blur`) + `OnBeforeDismiss` veto |
| `HoverDelayGroup` | `focus.HoverDelayGroup` | Virtual-clock warmup/cooldown (`400ms` open / `300ms` `SkipDelay`) for toolbar tooltip groups |
