+++
title = "Headless Kit Reference (kit/*)"
nav_title = "Headless Kit"
description = "L3 public-API boundary, four composition patterns, ItemKey/RowKey generic identity rules, and widget chooser for all seven ekesti.dev/etch/kit/* packages."
collapsed = true
+++

# Headless Kit (`kit/*`)

`ekesti.dev/etch/kit/*` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Etch's optional L3 headless UI layer consists of the top-level documentation package `ekesti.dev/etch/kit` and seven runtime packages (`control`, `edit`, `collection`, `nav`, `overlay`, `pane`, `focus`). Every widget provides interaction state machines, keyboard navigation, WAI-ARIA roles/relationships, focus restoration, and virtualization while imposing **zero colors, fonts, spacing, or themes**.

## Packages in `kit/*`

:::cards{cols=2}
::card{title="kit/control" href="/reference/kit/control" badge="control" description="Buttons, links, toggles, switches, checkboxes, radio groups, sliders, progress/meter, disclosures/accordions, ObservedText, FormField, ColorPicker, Calendar, and DatePicker."}
::
::card{title="kit/edit" href="/reference/kit/edit" badge="edit" description="UTF-16/IME TextBuffer (with L1 sparse caret blink and 4096/16 KB promotion), TextInput, TextArea, NumberInput, and platform shortcut tables."}
::
::card{title="kit/collection" href="/reference/kit/collection" badge="collection" description="Virtualized Listbox, Select, Combobox, CommandPalette, Table/GridMode, TreeView, Sortable, and TagInput."}
::
::card{title="kit/nav" href="/reference/kit/nav" badge="nav" description="Tabs, L1 spring-animated Segmented, Breadcrumb, Toolbar (CurrentToolbar / RegisterToolbarItem), quiet pointer focus, and PreserveFocus."}
::
::card{title="kit/overlay" href="/reference/kit/overlay" badge="overlay" description="Dialog, AlertDialog, Sheet, Popover, HoverCard, Tooltip, Menu/ContextMenu/MenuBar/OS Flyout, Toaster, AnchorEnd, and Presence exit transitions."}
::
::card{title="kit/pane" href="/reference/kit/pane" badge="pane" description="L1-bound ScrollArea, Memo-isolated SplitPane, collapsible Sidebar, and normalized multi-pane PanelGroup."}
::
::card{title="kit/focus" href="/reference/kit/focus" badge="focus" description="RovingController (SetActive vs FocusItem, BeginVirtual), SelectionModel[T], Typeahead, DismissReason, and virtual-clock HoverDelayGroup."}
::
:::

## L3 Public-API Boundary (Import DAG Contract)

Enforced at test time by `TestSemanticTierImportDAG` (`imports_test.go`), every `kit/*` package sits strictly at **L3**:

| Import Target | Allowed from `kit/*`? | Contract |
| :--- | :---: | :--- |
| `ui`, `motion`, `gfx/*`, `sys/*`, `i18n`, `kit/*` | **Yes** | Public L2..L0 and sibling L3 packages only. |
| `internal/*` | **Forbidden** | Any custom widget you write can match `kit/*` capabilities using only public APIs. |
| `ekesti.dev/etch` (root) | **Forbidden** | `kit/*` never imports `etch.App`, `etch.Window`, or `etch.NewFlyout` directly; OS flyouts use `c.OpenFlyout` and popups use `c.PopupMenu` on `*ui.Ctx`. |
| `ui/uitest` | **Forbidden** | Test harness imports live in `*_test.go` only. |

## Widget & Composition Pattern Selector

```lineform
@title "Kit Widget & Composition Pattern Selector"

col gap=1.6 align=center {
  row gap=1.8 align=center {
    left: col gap=1.2 align=stretch {
      direct: box "1. Direct Node" color=blue sub="Returns ui.Node\nRoot first · keeps ui.Key" detail="Button, Link, Progress, Meter, Breadcrumb, Toolbar, TextInput, TextArea, ScrollArea"
      scoped: box "2. Scoped Callback" color=cyan sub="Inner ui.Scope\nIsolates state reads" detail="Toggle, Switch, Checkbox, RadioGroup, Listbox, TreeView, Tabs, Disclosure"
    }
    entry: box "Headless L3\nWidget" accent sub="Zero theme\nWAI-ARIA" detail="Every kit/* widget owns state, keyboarding, and ARIA while the caller owns 100% of visual styling"
    right: col gap=1.2 align=stretch {
      parts: box "3. Lazy *Parts" color=green sub="Idempotent slots\nOmitted = 0 nodes" detail="Slider, RangeSlider, ColorPicker, FormField, NumberInput, Segmented"
      attach: box "4. Attach* Overlay" color=magenta sub="Wires existing Node\nMerges Access" detail="AttachPopover, AttachMenu, AttachTooltip, AttachContextMenu, AttachHoverCard"
    }
  }
  row gap=2.0 align=stretch {
    focus: box "Shared Identity & Focus" color=cyan sub="ItemKey / RowKey\nkit/focus primitives" detail="RovingController, SelectionModel[T], Typeahead, HoverDelayGroup, DismissReason"
    pub: box "Public API Boundary" fill=dots sub="ui · motion · gfx/* · sys/*\nNo internal/* or root etch" detail="Enforced by TestSemanticTierImportDAG — kit/* never uses private engine hooks"
  }
}

entry#w -> [left.direct#e, left.scoped#e]
entry#e -> [right.parts#w, right.attach#w]
entry#s -> [focus#n, pub#n]
focus#e -> pub#w style=signal
```

## The Four Composition Patterns

Every widget in `kit/*` follows one of four predictable signatures so callers know where to apply layout/visual modifiers, how `ui.Key` binds, and where scope boundaries sit:

| Pattern | Signature Shape | Scope & Allocation Behavior | Widgets |
| :--- | :--- | :--- | :--- |
| **1. Direct Node** | `Widget(c, ..., opts...) ui.Node` | Allocates its root `ui.Node` first so an enclosing `ui.Key(c, k, ...)` binds directly to the returned node; chain `.Size()`, `.Pad*()`, `.Bg()`, `.Body(...)` on the return value. | `Button`, `Link`, `Progress`, `Meter`, `ObservedText`, `TextInput`, `TextArea`, `Breadcrumb`, `Toolbar`, `ScrollArea`, `SplitPane`, `Sidebar`, `PanelGroup` |
| **2. Scoped Callback** | `Widget(c, state, ..., render(c, h, st), opts...) ui.Node` | Wraps `state.Get(c)` inside an inner `ui.Scope` (or `ui.Memo`) and hands `(c, h, st)` to `render`; toggling, hovering, or moving roving focus rebuilds only the widget, never the parent scope. | `Toggle`, `Switch`, `Checkbox`, `ToggleButton`, `CheckboxGroup`, `RadioGroup`, `Disclosure`, `Accordion`, `Calendar`, `DatePicker`, `Listbox`, `Select`, `Combobox`, `Table`, `TreeView`, `Sortable`, `TagInput`, `Tabs`, `Popover`, `HoverCard`, `Tooltip`, `Menu`, `ContextMenu`, `MenuBar` |
| **3. Lazy `*Parts` Slots** | `Widget(c, state, render(c, parts), opts...) ui.Node` | Passes `parts.Root` plus idempotent slot constructors (`Track()`, `Thumb()`, `Label()`, `Indicator()`, `Input()`, etc.). Slots allocate **zero nodes** if never called; call order defines paint/layout order. | `Slider`, `RangeSlider`, `ColorPicker`, `FormField`, `NumberInput`, `Segmented` |
| **4. `Attach*` Decorators** | `AttachX(c, el, ..., opts...) ui.Node` | Attaches overlay triggers directly onto an already-created `el` in the **same build pass**, preserving and merging existing `Access` fields (`Role`, `Label`, `States`, `OnAction`, etc.) and returning `el`. | `AttachPopover`, `AttachMenu`, `AttachTooltip`, `AttachContextMenu`, `AttachHoverCard` |

## Widget Chooser Matrix

| UI Requirement | Package & Widget | Pattern | Primary ARIA Role(s) |
| :--- | :--- | :--- | :--- |
| One-shot action / toolbar command | [`control.Button`](/reference/kit/control) | Direct Node | `RoleButton` (overridable) |
| Navigation hyperlink (:kbd[Enter] only) | [`control.Link`](/reference/kit/control) | Direct Node | `RoleLink` |
| Sticky pressed / boolean / tri-state / on-off | [`control.ToggleButton`](/reference/kit/control) · `Toggle` · `Checkbox` · `Switch` | Scoped Callback | `RoleToggleButton` · `RoleCheckBox` · `RoleSwitch` |
| Multi-check group / mutually exclusive choice | [`control.CheckboxGroup`](/reference/kit/control) · `RadioGroup` | Scoped Callback | `RoleGroup` · `RoleRadioGroup` / `RoleRadio` |
| Continuous scalar / dual-bound range | [`control.Slider`](/reference/kit/control) · `RangeSlider` | Lazy `*Parts` | `RoleSlider` |
| Determinate/indeterminate progress / scalar gauge | [`control.Progress`](/reference/kit/control) · `Meter` | Direct Node | `RoleProgress` · `RoleMeter` |
| Live formatted text from an L1 `ui.Channel` | [`control.ObservedText`](/reference/kit/control) | Direct Node | `RoleStaticText` (overridable) |
| Expandable section / multi-section group | [`control.Disclosure`](/reference/kit/control) · `Accordion` | Scoped Callback | `RoleDisclosure` / `RoleRegion` |
| Labeled field with description & live error | [`control.FormField`](/reference/kit/control) | Lazy `*Parts` | `RoleGroup` / `RoleAlert` |
| HSV/Alpha color selection / date & range picking | [`control.ColorPicker`](/reference/kit/control) · `Calendar` · `DatePicker` | Lazy `*Parts` / Scoped | `RoleSlider` / `RoleGrid` / `RolePopUpButton` |
| Single-line / multi-line UTF-16 IME text / number | [`edit.TextInput`](/reference/kit/edit) · `TextArea` · `NumberInput` | Direct / Lazy `*Parts` | `RoleTextField` / `RoleStepper` |
| Single/multi list / dropdown / filterable / launcher | [`collection.Listbox`](/reference/kit/collection) · `Select` · `Combobox` · `CommandPalette` | Scoped Callback | `RoleList` / `RolePopUpButton` / `RoleComboBox` / `RoleDialog` |
| Sortable/resizable data table or 2D interactive grid | [`collection.Table`](/reference/kit/collection) (`GridMode`) | Scoped Callback | `RoleTable` / `RoleGrid` |
| Hierarchical expandable tree / reorderable list / chips | [`collection.TreeView`](/reference/kit/collection) · `Sortable` · `TagInput` | Scoped Callback | `RoleTree` / `RoleList` |
| View tabs / animated segmented / path trail / toolbar | [`nav.Tabs`](/reference/kit/nav) · `Segmented` · `Breadcrumb` · `Toolbar` | Scoped / Lazy / Direct | `RoleTabList` / `RoleRadioGroup` / `RoleNavigation` / `RoleToolbar` |
| Modal / alert / edge drawer | [`overlay.Dialog`](/reference/kit/overlay) · `AlertDialog` · `Sheet` | Portal Callback | `RoleDialog` / `RoleAlertDialog` |
| Click popover / hover card / hover-focus tooltip | [`overlay.Popover`](/reference/kit/overlay) · `HoverCard` · `Tooltip` | Scoped / `Attach*` | `RoleDialog`/`RolePopup` · `RoleTooltip` |
| Dropdown / right-click / menu bar (portal or OS flyout) | [`overlay.Menu`](/reference/kit/overlay) · `ContextMenu` · `MenuBar` | Scoped / `Attach*` | `RoleMenu` / `RoleMenuBar` / `RoleMenuItem` |
| Auto-expiring stacked notifications | [`overlay.Toaster`](/reference/kit/overlay) + `ToastStore` | Portal Callback | `RoleStatus` / `RoleAlert` |
| Clipped scrollport / 2-pane / sidebar / N-pane split | [`pane.ScrollArea`](/reference/kit/pane) · `SplitPane` · `Sidebar` · `PanelGroup` | Direct Node | `RoleScroll` / `RoleSplitter` |
| Custom accessible widget building blocks | [`kit/focus`](/reference/kit/focus) | Controllers | Roving, Selection, Typeahead, HoverDelay |

## Generic `[T any]` Identity Rules (`ItemKey` and `RowKey`)

All generic widgets and controllers (`CheckboxGroup`, `RadioGroup`, `Accordion`, `Listbox`, `Select`, `Combobox`, `Table`, `TreeView`, `Sortable`, `Tabs`, `Segmented`, `SelectionModel`) share one identity contract:

- **Comparable `T`** (`string`, integers, enums, comparable structs): matched with `==` (stack-allocated, zero per-item allocations). Comparability is inspected **once** per controller/widget instance, never per item.
- **Non-comparable `T`** (structs containing slices, maps, or funcs): **must** provide `ItemKey func(T) string` (or `RowKey func(T) string` on `TableOpts`, or `NewKeyedSelectionModel` / `SetKey` on `focus.SelectionModel`, or `NewKeyedTreeState` / `SetItemKey` on `collection.TreeState`). Omitting it panics immediately with a descriptive message naming the exact required option.
- **Mutable comparable structs**: even when `T` is comparable, pass `ItemKey` / `RowKey` if non-identity fields (e.g., `UnreadCount`, `Timestamp`) mutate so selection, focus, and expansion follow logical identity across updates, sorts, and filters.
- **`TableOpts.RowKey` fallback**: when `RowKey` is nil on `collection.Table`, `string` rows are keyed by value and all other row types fall back to row index (`"0"`, `"1"`, …), meaning selection stays with row position across sorts until `RowKey` is supplied.

## Co-Located `New*` / `Use*` Controllers & Nil-State Safety

Every stateful controller in `kit/*` ships paired `New*` (for app/model structs) and `Use*` (pinned to the active `ui.Scope` via `ui.Use`) constructors:

| Package | Paired Constructors |
| :--- | :--- |
| [`kit/focus`](/reference/kit/focus) | `NewRovingController` / `UseRovingController`, `NewSelectionModel` / `UseSelectionModel`, `NewKeyedSelectionModel` / `UseKeyedSelectionModel`, `NewHoverDelayGroup` / `UseHoverDelayGroup` |
| [`kit/edit`](/reference/kit/edit) | `NewTextBuffer` / `UseTextBuffer` |
| [`kit/collection`](/reference/kit/collection) | `NewTableState` / `UseTableState`, `NewTreeState` / `UseTreeState`, `NewKeyedTreeState` / `UseKeyedTreeState` |
| [`kit/overlay`](/reference/kit/overlay) | `NewToastStore` / `UseToastStore` |
| [`kit/pane`](/reference/kit/pane) | `NewSidebarState` / `UseSidebarState`, `NewPanelGroupState` / `UsePanelGroupState` |

Single-value controls (`ToggleButton`, `Toggle`, `Switch`, `Checkbox`, `Slider`, `RangeSlider`, `Disclosure`, `DatePicker`, `Calendar`, `TagInput`, `Sidebar`, `ContextMenu`) accept `nil` for optional `*ui.State[...]` parameters and automatically fall back to scope-retained uncontrolled state.

## Cross-Kit Invariants & Anti-Patterns

- **Never pass a widget built in one build pass to `Attach*` in a later build pass.** `AttachPopover`, `AttachMenu`, `AttachTooltip`, `AttachContextMenu`, and `AttachHoverCard` mutate and attach listeners to `el` in the same build pass that allocated it.
- **Never ignore `*Parts` slot-ordering rules.** Call `FormFieldParts.Label()` before `BindControl(...)` when `opts.Label == ""`, and call `SegmentedParts.Indicator()` before `RenderItems(...)` so the indicator paints behind the labels.
- **Do not duplicate `kit/*` state into parent `ui.State` reads.** Stateful `kit/*` widgets read their `*ui.State` inside inner scopes so typing, toggling, dragging, or hovering causes zero parent rebuilds; reading the same `*ui.State.Get(c)` in an outer container defeats that isolation.
- **Use `Handle`, not `Node`, on `*Parts` / `*Content` / `*RenderState` structs.** Multi-part structs expose their pre-wired `ui.Node` as `Handle` (`SelectTriggerParts.Handle`, `TableCellParts.Handle`, `PopoverContent.Handle`, `HoverCardContent.Handle`, `ToastParts.Handle`, `TextInputRenderState.Handle`, `TagChipParts.Handle`), while lazy-slot roots use `Root` (`SliderParts.Root`, `FormFieldParts.Root`, `ColorPickerParts.Root`, `NumberInputParts.Root`, `SegmentedParts.Root`).
- **Thread safety:** All widget build functions are :badge[UI thread only]{variant="warning"} (called inside `ui.New` / `ui.Scope` build passes). Only `ui.State[T]` setters (`Set`, `Update`, `Touch`) and `overlay.ToastStore` (`Push`, `Update`, `Dismiss`, `DismissAll`, `Pause`, `Step`, `Len`) are safe to call from background goroutines.

## Debugging & Verification Hooks

- **Headless verification ([`/reference/tooling/uitest`](/reference/tooling/uitest)):** Every `kit/*` widget exposes `TestID` and full `ui.Access` metadata. Assert roles, states, and focus using `tv.FindByTestID(...)`, `tv.FindByRole(...)`, `tv.FocusedNode()`, `tv.AccessTree()`, `tv.DispatchAccessAction(...)`, and `tv.AssertNoDevWarnings()`. Enable OS flyout testing in headless runs with `tv.EnableFlyouts()`.
- **Live probing ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Inspect mounted kit scopes, focus state, accessibility trees, and layout audits on a running app with:
  ```bash
  go tool etch ctl --json --no-color chain 'audit layout' 'audit idle' 'warnings' 'tree'
  ```
- **Dev warnings ([`/reference/tooling/diagnostics`](/reference/tooling/diagnostics)):** Watch for `l2_anim_heavy_scope` (use `control.ObservedText` or `DisclosureOpts{Fold: true}` instead of `ch.Observe(c)` in large scopes) and `duplicate_key` (provide unique `ItemKey` / `RowKey` strings).

Related guides: [Headless Kit Guide](/guides/kit) · [Package Map & Import DAG](/reference/packages) · [Core Roots, Scopes & State](/reference/core/roots-scopes-and-state).
