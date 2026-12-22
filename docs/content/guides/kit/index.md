+++
title = "Headless Kit"
nav_title = "Headless Kit"
description = "Seven optional, unstyled, accessible L3 widget packages (kit/*) with WAI-ARIA behavior, roving focus, IME, and virtualization."
collapsed = true
+++

# Headless Kit (`kit/*`)

`ekesti.dev/etch/kit/*` provides seven optional, unstyled, accessible widget packages :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"}. Every widget imports strictly public `ui`, `motion`, `gfx/*`, `sys/*`, and `i18n` APIs — imposing **zero themes, colors, or fonts**.

::callout
+++
type = "note"
title = "Looking for exact signatures and option structs?"
+++
This section focuses on mental models, styling recipes, and composition patterns. For exhaustive signatures, defaults, invariants, and verification hooks, see the [Headless Kit API Reference](/reference/kit).
::

## Guides

:::cards{cols=2}
::card{title="Controls (kit/control)" href="/guides/kit/control" badge="control" description="Button, ToggleButton, Link, Checkbox, Switch, RadioGroup, Slider, RangeSlider, Disclosure Fold, ObservedText, FormField, ColorPicker, Calendar, and DatePicker."}
::
::card{title="Text Editing (kit/edit)" href="/guides/kit/edit" badge="edit" description="UTF-16 IME TextBuffer, L1 sparse caret blink, large-doc promotion, TextInput, TextArea, NumberInput, and validated form composition."}
::
::card{title="Collections (kit/collection)" href="/guides/kit/collection" badge="collection" description="Virtualized Listbox, Select, Combobox, CommandPalette, Table with GridMode, TreeView, TagInput, and Sortable."}
::
::card{title="Navigation (kit/nav)" href="/guides/kit/nav" badge="nav" description="Tabs, spring-animated Segmented, Breadcrumb, Toolbar, quiet pointer focus, and multi-view shell recipe."}
::
::card{title="Overlays and Focus" href="/guides/kit/overlays-and-focus" badge="overlay · focus" description="Dialog, AlertDialog, Sheet, Popover, HoverCard, Tooltip, Menu with OS Flyouts, Toaster, and kit/focus primitives."}
::
::card{title="Panes (kit/pane)" href="/guides/kit/pane" badge="pane" description="L1-bound ScrollArea with customizable scrollbars, SplitPane, Sidebar, and normalized PanelGroup."}
::
:::

## Public-API-Only L3 Boundary

`kit/*` handles WAI-ARIA roles and states, relationships (`Controls`, `DescribedBy`, `ErrorMessage`), live regions (`c.Announce`, `c.Alert`), roving tabindex, buffered typeahead, UTF-16 IME, safe-triangle submenu hover intent, focus restoration, and [`ui.ForN`](/guides/core/layout) virtualization. Your design system owns 100% of spacing, typography, color, motion, and child layout.

Enforced by `TestSemanticTierImportDAG`, `kit/*` can **never** import `internal/*`, `ui/uitest`, or root `ekesti.dev/etch` — OS flyouts and native popups go through `c.OpenFlyout` and `c.PopupMenu` on `*ui.Ctx`. Any custom widget in your app has the exact same capabilities as `kit/*`.

```lineform
@title "L3 Headless Kit Dependency Boundary (Zero internal/* or root etch)"

col gap=1.5 align=center {
  ds: box "Your Design System" fill=solid sub="100% of color · spacing · motion" detail="Application code styles every kit/* widget without fighting a theme layer"
  l3: group "L3 Headless Kit (kit/*)" badge="PUBLIC API ONLY" {
    row gap=2.6 align=stretch {
      widgets: box "control · collection\nnav · overlay" sub="WAI-ARIA & state" detail="Interactive widgets, virtualized lists, menus, dialogs, and navigation"
      focus: box "kit/focus" accent sub="Roving · Selection\nTypeahead · Delays" detail="Shared focus and selection primitives reused across kits and custom widgets"
      direct: box "edit · pane" fill=dots sub="UTF-16 IME · Scroll\nSplit & Sidebar" detail="TextBuffer, TextInput/Area, NumberInput, ScrollArea, SplitPane, PanelGroup"
    }
  }
  pub: group "Allowed Public Imports (L2..L0)" badge="NO internal/* · NO root etch" {
    row gap=2.6 align=stretch {
      ui: box "ui · motion" sub="Node · Scope · Portal\nFlyout · L1 Bind" detail="Public reactive UI, portals, OS flyouts, and GPU motion channels"
      gfx: box "gfx/*" sub="geom · text · svg" detail="Geometry, native shaping, DocLayout, and vector primitives"
      sys: box "sys/* · i18n" sub="input · clipboard\ntransfer · locale" detail="Keyboard/IME/ARIA vocab, clipboard, drag-and-drop, and localization"
    }
  }
}

ds#s -> [l3.widgets#n, l3.direct#n]
l3.widgets#e -> l3.focus#w
l3.focus#s -> pub.ui#n style=signal
l3.direct#s -> [pub.gfx#n, pub.sys#n]
```

## Four Composition Patterns

Every widget in `kit/*` follows one of four consistent API shapes so you always know how `ui.Key` binds, where reactive scopes sit, and how to style child elements.

```lineform
@title "Four Kit Composition Patterns Compared"

row gap=2.2 align=center {
  pick: box "Choose Pattern\nby Complexity" accent sub="Consistent styling\n& scope isolation" detail="Every kit/* widget implements one of these four shapes"
  pats: group "kit/* API Shapes" badge="4 PATTERNS" {
    grid cols=2 col_gap=1.8 row_gap=1.8 align=stretch {
      p1: box "1. Direct Node" row=1 col=1 color=blue sub="Returns ui.Node first\nPreserves ui.Key" detail="Button, Link, Progress, Meter, ObservedText, Breadcrumb, Toolbar, TextInput, TextArea, ScrollArea"
      p2: box "2. Scoped Callback" row=2 col=1 color=cyan sub="Inner ui.Scope\n(c, h, state)" detail="Toggle, Switch, Checkbox, RadioGroup, Listbox, TreeView, Tabs, Disclosure — zero parent rebuilds"
      p3: box "3. Lazy *Parts" row=1 col=2 color=green sub="Idempotent slot funcs\nOmitted = 0 nodes" detail="Slider, RangeSlider, ColorPicker, FormField, NumberInput, Segmented — caller owns hierarchy"
      p4: box "4. Attach* Overlay" row=2 col=2 color=magenta sub="Wires existing ui.Node\nMerges Access" detail="AttachPopover, AttachMenu, AttachTooltip, AttachContextMenu, AttachHoverCard — same build pass"
    }
  }
}

pick#e -> [pats.p1#w, pats.p2#w]
pats.p1#e -- pats.p3#w
pats.p2#e -- pats.p4#w
```

:::tabs{label="Composition patterns"}
::tab{label="1. Direct Node" value="node" badge="Simple"}
`Button`, `Link`, `Progress`, `Meter`, `ObservedText`, `Breadcrumb`, `Toolbar`, `TextInput`, `TextArea`, `ScrollArea`, `SplitPane`, `Sidebar`, and `PanelGroup` allocate their root node first (preserving enclosing `ui.Key`) and return a pre-wired `ui.Node`.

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
::tab{label="2. Scoped Callback" value="callback" badge="Scoped"}
`Toggle`, `Switch`, `Checkbox`, `ToggleButton`, `RadioGroup`, `CheckboxGroup`, `Disclosure`, `Accordion`, `Listbox`, `TreeView`, `Table`, and `Tabs` wrap state reads in an inner `ui.Scope` and pass `(c, h, state)` so toggles, selection changes, and focus moves never rebuild the parent scope.
::
::tab{label="3. Lazy *Parts Slots" value="parts" badge="Multi-part"}
`Slider`, `RangeSlider`, `ColorPicker`, `FormField`, `NumberInput`, and `Segmented` pass a `*Parts` struct with `Root` plus idempotent slot builders. Slots are created only where and when you call them — omitted slots allocate zero nodes, and call order controls child stacking.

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
`AttachPopover`, `AttachMenu`, `AttachTooltip`, `AttachContextMenu`, and `AttachHoverCard` wire overlay triggers onto an existing `ui.Node` in the same build pass — preserving and merging existing `Access` fields (such as `control.Button` Role, Label, TestID, and `OnAction`) while keeping listeners in the caller's scope.
::
:::

### How Lazy `*Parts` Slots Work

```lineform
@title "Lazy *Parts Slot Composition (control.Slider)"

row gap=1.8 align=center {
  fn: box "control.Slider" accent sub="Drag capture · keyboard\nsteps · RoleSlider" detail="Computes Fraction and supplies idempotent slot constructors"
  col gap=1.5 align=stretch {
    root: group "p.Root (caller-styled container)" badge="LAZY SLOTS" {
      row gap=1.4 align=stretch {
        track: group "p.Track() — built where called" {
          row gap=1.2 align=center {
            fillbox: box "fill Box" fill=dots sub="W = Pct(Fraction)" detail="Caller-owned visual fill bar"
            thumb: box "p.Thumb()" accent sub="Focusable handle" detail="Drag handle + RoleSlider AT node"
          }
        }
        omit: box "Omitted Slot" border=dashed sub="Never called\n→ 0 nodes" detail="Optional slots allocate nothing when unused"
      }
    }
    at: box "AT & Pointer Input" fill=solid sub="Linked automatically via refs" detail="Assistive actions and drag capture stay wired regardless of nesting"
  }
}

fn#e -> root.track.fillbox#w "fraction" style=signal
root.track.fillbox#e -> root.track.thumb#w
fn#e --> root.omit#n "skipped"
root.track.thumb#s -> at#n "refs"
```

## Scope Isolation and Performance

Every stateful `kit/*` widget isolates dynamic reads inside [`ui.Scope`](/guides/core/roots-scopes-and-state) or `ui.Memo`:

- Typing in `edit.TextInput` / `TextArea`, toggling `control.Switch`, dragging `control.Slider`, or hovering `overlay.Menu` rebuilds only that widget — never its parent scope.
- `control.ObservedText` isolates `ch.Observe(c)` to a single `ui.Text` node, and `control.Disclosure` / `Accordion` `Fold: true` wraps the panel body in `ui.Memo` so heavy subtrees never rebuild during 120–144 Hz clip-height folding.
- `collection.Table` uses per-column `ui.State[float32]` signals so dragging a column resize handle updates only that column.
- `overlay.Toaster` arms one `c.WakeAfter` deadline for the earliest expiring toast — zero 60 Hz polling.
- `nav.Segmented` animates its floating indicator pill via L1 [`ui.Spring`](/guides/motion/motion) + `Bind()` with zero L2 rebuilds, and `pane.SplitPane` / `Sidebar` / `PanelGroup` isolate pane bodies via `ui.Memo` during sash drags.

## Generic `[T any]` Identity (`ItemKey` and `RowKey`)

- **Comparable `T`** (`string`, `int`, enums, comparable structs): works automatically with stack-allocated `==` and zero per-item allocations.
- **Non-comparable `T`** (slices, maps, funcs, interfaces): provide `ItemKey func(T) string` (or `RowKey` on `TableOpts`, or `focus.NewKeyedSelectionModel` / `SetKey`). Comparability is checked once per controller and panics immediately with the exact option name if missing.

::callout
+++
type = "tip"
title = "Mutable comparable structs"
+++
Provide `ItemKey` or `RowKey` even for comparable structs if fields like `UnreadCount` or `UpdatedAt` mutate, so selection, focus, and tree expansion follow logical identity across updates, sorts, and filters.
::

## Next Steps

- Browse all seven packages and the full widget chooser matrix in the [Headless Kit API Reference](/reference/kit).
- Building a custom accessible widget? Compose [`kit/focus`](/reference/kit/focus) primitives (`RovingController`, `SelectionModel[T]`, `Typeahead`, `DismissReason`, `HoverDelayGroup`) directly — see the [Overlays and Focus Guide](/guides/kit/overlays-and-focus).
