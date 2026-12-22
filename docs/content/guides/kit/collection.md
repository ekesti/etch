+++
title = "Collections (kit/collection)"
nav_title = "Collections"
description = "Virtualized Listbox, Select, Combobox, CommandPalette, Table with GridMode, TreeView, TagInput, and Sortable widgets in ekesti.dev/etch/kit/collection."
+++

# Collections (`kit/collection`)

Headless data-display and selection widgets (`ekesti.dev/etch/kit/collection`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](./index.md) for scope isolation and `ItemKey`/`RowKey` identity rules.

## Virtualized Viewport Windowing (`ui.ForN` + `refMountSlot`)

Passing `Scroll *ui.ScrollState` and a fixed `ItemHeight` / `RowHeight` switches `Listbox`, `Select`, `Combobox`, `Table`, and `TreeView` to `O(visible)` rendering. Only visible rows plus `Overscan` buffers mount; `refMountSlot` tracks live refs in a bounded map and evicts them on unmount so keyboard jumps (`pendingFocusIdx`) never leak memory.

```lineform
@title "Virtualized Viewport Windowing (O(visible) Rows)"

row gap=3.2 align=center {
  scroll: record "Virtual Scroll Window" accent detail="ui.ForN realizes only visible rows + overscan buffers in O(visible) memory" {
    pre: "prefixH · unmounted (0 nodes)"
    ov1: "Top Overscan · mounted off-screen" color=blue
    vis: "Visible Viewport · Row i..i+k (refMountSlot)" color=cyan badge="LIVE"
    ov2: "Bottom Overscan · mounted off-screen" color=blue
    suf: "suffixH · unmounted (0 nodes)"
  }
  col gap=1.8 align=stretch {
    ctrl: box "RovingController" accent detail="BeginVirtual(N) tracks logical focus in O(1) memory"
    jump: box "pendingFocusIdx" fill=hatch detail="Scrolls target row into view, then applies focus on mount"
  }
}

ctrl::w -> scroll.vis::e "focus" style=signal
jump --> ctrl "restore"
jump::w --> scroll.ov2::e "scroll into view"
```

## `collection.Listbox[T]`

```go [listbox_sig.go]
func Listbox[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, h ui.Node, item T, st ListboxItemState),
	opts ...ListboxOpts[T],
) ui.Node
```

`RoleList` / `RoleListItem` with single/multi-select, roving tabindex, typeahead, and optional virtualization. `ListboxItemState{Selected, Focused, Disabled bool; Index, Count int}`.

::param-field
+++
name = "Orientation / SelectionMode / Selection"
type = 'focus.Orientation / SelectionMode / *SelectionModel[T]'
default = "Vertical"
+++
Axis, selection mode (`Single`, `Multiple`, `None`), or external model (overrides `SelectionMode`).
::

::param-field
+++
name = "Scroll / ItemHeight / ViewportHeight / Overscan"
type = '*ui.ScrollState / float32 / int'
+++
Setting `Scroll != nil && ItemHeight > 0` enables vertical `ui.ForN` virtualization.
::

::param-field
+++
name = "ItemKey / ItemDisabled / ItemLabel / ItemTestID"
type = 'funcs'
+++
Identity, disable state, ARIA/typeahead label, and test ID.
::

::param-field
+++
name = "Loop / Disabled / Invalid / TypeaheadReset"
type = 'bool / time.Duration'
default = "500ms reset"
+++
Wrapping, ARIA states, and typeahead timeout.
::

::param-field
+++
name = "OnChange / OnActivate"
type = 'func([]T) / func(T)'
+++
Selection callback and :kbd[Enter] / double-click activation.
::

Keys: Arrows, :kbd[Home], :kbd[End], :kbd[PageUp], :kbd[PageDown]; in multi-select, :kbd[Shift]+Arrow/Click extends range, :kbd[⌘]/:kbd[Ctrl]+Click or :kbd[Space] toggles, :kbd[⌘]/:kbd[Ctrl]+:kbd[A] selects all.

```go [virtualized_listbox.go]
active := ui.UseState(c, items[0])
scroll := ui.Use[ui.ScrollState](c)

collection.Listbox(c, active, items,
	func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
		bg := ui.Transparent()
		if st.Selected {
			bg = ui.Hex(0x1D4ED8)
		} else if st.Focused {
			bg = ui.RGBA(1, 1, 1, 0.08)
		}
		h.Size(ui.Fill, ui.Px(30)).PadXY(10, 0).Radius(6).Cross(ui.AlignCenter).
			Bg(bg).
			Body(func() {
				ui.Text(c, item, ui.TextStyle{Size: 13})
			})
	},
	collection.ListboxOpts[string]{
		Label:          "Channels",
		Scroll:         scroll,
		ItemHeight:     30,
		ViewportHeight: 240,
		OnActivate:     func(item string) { openChannel(item) },
	},
).W(ui.Px(220)).Radius(8).Bg(ui.Hex(0x0F172A))
```

## `collection.Select[T]`

```go [select_sig.go]
func Select[T any](
	c *ui.Ctx,
	value *ui.State[T],
	items []T,
	renderTrigger func(c *ui.Ctx, p SelectTriggerParts[T]),
	renderOption func(c *ui.Ctx, h ui.Node, item T, st ListboxItemState),
	opts ...SelectOpts[T],
) ui.Node
```

`RolePopUpButton` trigger (`HasPopup: PopupListBox`, `AccessExpanded`, `Controls`) paired with an anchored [`Node.Portal`](../core/flyouts-and-portals.md) listbox. Supports virtualization (`Scroll`, `ItemHeight`, `MaxHeight`), typeahead selection while closed, and focus restoration on :kbd[Enter]/:kbd[Space]/:kbd[Esc].

Parts: `SelectTriggerParts[T]{Handle, Value, HasValue, Label, Placeholder, Open, Disabled, ReadOnly, Invalid}` · `SelectPopupParts{List, Options(), Count}`.

```go [region_select.go]
region := ui.UseState(c, "us-east-1")
regions := []string{"us-east-1", "us-west-2", "eu-central-1", "ap-northeast-1"}

collection.Select(c, region, regions,
	func(c *ui.Ctx, p collection.SelectTriggerParts[string]) {
		label := p.Placeholder
		if p.HasValue {
			label = p.Label
		}
		p.Node.Size(ui.Px(200), ui.Px(32)).PadXY(10, 0).Radius(6).
			Cross(ui.AlignCenter).Justify(ui.AlignSpaceBetween).
			Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155))).
			Body(func() {
				ui.Text(c, label, ui.TextStyle{Size: 13})
				ui.Text(c, "▾", ui.TextStyle{Size: 11}).Fg(ui.Hex(0x94A3B8))
			})
	},
	func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
		bg := ui.Transparent()
		if st.Selected {
			bg = ui.Hex(0x1D4ED8)
		} else if st.Focused {
			bg = ui.RGBA(1, 1, 1, 0.08)
		}
		h.W(ui.Fill).PadXY(10, 6).Radius(4).Bg(bg).Body(func() {
			ui.Text(c, item, ui.TextStyle{Size: 13})
		})
	},
	collection.SelectOpts[string]{
		Label:       "Deployment region",
		Placeholder: "Choose region…",
		RenderPopup: func(c *ui.Ctx, p collection.SelectPopupParts) {
			p.List.W(ui.Px(200)).PadAll(4).Radius(8).
				Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155))).
				Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6}).
				Body(p.Options)
		},
	},
)
```

## `collection.Combobox[T]`

```go [combobox_sig.go]
func Combobox[T any](
	c *ui.Ctx,
	value *ui.State[T],
	query *ui.State[string],
	items []T,
	renderOption func(c *ui.Ctx, h ui.Node, item T, st ComboboxItemState),
	opts ...ComboboxOpts[T],
) ui.Node
```

Composes `edit.TextInput` (`RoleComboBox`, via `TextInputOpts.RenderText`) with a portal option list (or `Inline: true` for embedded pickers). Focus stays in the input while :kbd[↑] / :kbd[↓] highlight options (`ComboboxItemState{Highlighted, Selected, Disabled, Index, Count}`). Key options: `Filter` (default case-insensitive substring), `OpenOnFocus`, `AllowCustomValue`, `ClearOnEscape`, `RenderInput`, `RenderPopup`, `Scroll`/`ItemHeight`/`MaxHeight`.

```go [city_combobox.go]
city := ui.UseState(c, "")
query := ui.UseState(c, "")
cities := []string{"Berlin", "Boston", "Chicago", "Seattle", "Sydney", "Tokyo"}

collection.Combobox(c, city, query, cities,
	func(c *ui.Ctx, h ui.Node, item string, st collection.ComboboxItemState) {
		bg := ui.Transparent()
		if st.Highlighted {
			bg = ui.Hex(0x2563EB)
		} else if st.Selected {
			bg = ui.RGBA(1, 1, 1, 0.08)
		}
		h.W(ui.Fill).PadXY(10, 6).Radius(4).Bg(bg).Body(func() {
			ui.Text(c, item, ui.TextStyle{Size: 13})
		})
	},
	collection.ComboboxOpts[string]{
		Label:         "City",
		Placeholder:   "Search cities…",
		Style:         ui.TextStyle{Size: 13},
		OpenOnFocus:   true,
		ClearOnEscape: true,
		RenderPopup: func(c *ui.Ctx, p collection.ComboboxPopupParts) {
			p.List.W(ui.Px(220)).PadAll(4).Radius(8).
				Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155))).
				Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6}).
				Body(p.Options)
		},
	},
).Size(ui.Px(220), ui.Px(32)).PadXY(10, 6).Radius(6).
	Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))
```

## `collection.CommandPalette`

```go [command_palette_sig.go]
func CommandPalette(
	c *ui.Ctx,
	open *ui.State[bool],
	query *ui.State[string],
	items []CommandItem,
	opts ...CommandPaletteOpts,
)
```

Headless modal command palette composing `overlay.Dialog` (modal backdrop, focus trap, :kbd[Esc]/outside dismissal, focus restoration) and `edit.TextInput` (full UTF-16 IME/CJK, caret, selection, and clipboard support). Keys filtered rows stably by `CommandItem.ID`, exposes `RoleDialog`, `RoleComboBox`, `RoleList`, and `RoleListItem`, and supports grouped sections, custom `Filter`, and keyboard navigation (:kbd[↑]/:kbd[↓]/:kbd[Home]/:kbd[End]/:kbd[Enter]/:kbd[Esc]).

## `collection.Table[T]` and `GridMode`

```go [table_sig.go]
func Table[T any](
	c *ui.Ctx,
	rows []T,
	cols []TableColumn,
	state *TableState,
	renderHeader func(c *ui.Ctx, p TableHeaderCellParts),
	renderCell func(c *ui.Ctx, p TableCellParts[T]),
	opts ...TableOpts[T],
) ui.Node
```

`RoleTable` (or `RoleGrid` when `GridMode: true`) with sticky header (`ui.StickyTop(0)`), per-column width signals (resizing updates only that column; arrows ±10 DIP, :kbd[Shift] ±25 DIP), keyed row selection (`RowKey`), 2D cell navigation in `GridMode`, and virtualization (`Scroll != nil && RowHeight > 0`).

::param-field
+++
name = "ID / Label"
type = 'string'
+++
`TableColumn` identifier and header label.
::

::param-field
+++
name = "Width / MinWidth / MaxWidth"
type = 'float32'
default = "120 / 32 / 0"
+++
`TableColumn` width bounds in DIPs.
::

::param-field
+++
name = "Sortable / Resizable"
type = 'bool'
+++
Enables sort header toggling and `ResizeHandle` splitter.
::

::param-field
+++
name = "RowKey / Scroll / RowHeight / ViewportHeight / Overscan"
type = 'func / *ScrollState / float32 / int'
+++
`TableOpts[T]` identity and virtualization config.
::

::param-field
+++
name = "GridMode"
type = 'bool'
default = "false"
+++
Switches to `RoleGrid` with 2D arrow / :kbd[Home] / :kbd[End] cell focus.
::

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `NewTableState` | `NewTableState(cols, mode) *TableState` | Allocates sort, width, selection, and version state |
| `Sort` / `SetSort` | `Sort(c) (string, SortDir)` | Reactive sort column/direction (`SortNone`, `SortAsc`, `SortDesc`) |
| `Selection` | `Selection() *focus.SelectionModel[string]` | Keyed row selection surviving sorts/filters |
| `ColWidths` / `Version` / `BumpVersion` | controller helpers | Width signals and table data version |

```go [file_table.go]
func FileTable(c *ui.Ctx, sortedRows []FileRow, cols []collection.TableColumn, resort func(string, collection.SortDir)) {
	tblState := collection.UseTableState(c, cols, focus.SelectionMultiple)
	scroll := ui.Use[ui.ScrollState](c)

	collection.Table(c, sortedRows, cols, tblState,
		func(c *ui.Ctx, p collection.TableHeaderCellParts) {
			p.Node.PadXY(8, 6).Body(func() {
				ui.Text(c, p.Column.Label, ui.TextStyle{Size: 12, Weight: 600})
			})
			p.ResizeHandle.Bg(ui.RGBA(1, 1, 1, 0.12))
		},
		func(c *ui.Ctx, p collection.TableCellParts[FileRow]) {
			p.Node.PadXY(8, 0).Cross(ui.AlignCenter).Body(func() {
				ui.Text(c, cellText(p.Row, p.Column.ID), ui.TextStyle{Size: 13})
			})
		},
		collection.TableOpts[FileRow]{
			RowKey:    func(r FileRow) string { return r.ID },
			Scroll:    scroll,
			RowHeight: 28,
			Label:     "Files",
			OnSort:    resort,
		},
	).Fill()
}
```

## `collection.TreeView[T]` and `TreeState[T]`

```go [treeview_sig.go]
func TreeView[T any](
	c *ui.Ctx,
	roots []T,
	state *TreeState[T],
	renderNode func(c *ui.Ctx, h ui.Node, item T, st TreeNodeState),
	opts ...TreeOpts[T],
) ui.Node
```

Flattens visible expanded descendants on demand (cycle/duplicate-safe) into `RoleTree`/`RoleTreeItem` with optional virtualization (`Scroll != nil && RowHeight > 0`).

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `NewTreeState` / `NewKeyedTreeState` | `(mode, [keyFn,] initialExpanded...)` | Creates expansion + selection controller |
| `Expand` / `Collapse` / `Toggle` | `(item T)` | Mutates node expansion |
| `ExpandAll` / `CollapseAll` | `ExpandAll(roots, getChildren)` | Bulk expansion |
| `Reveal` | `Reveal(item T)` | Scrolls expanded descendant into view on next build (even when virtualized) |
| `IsExpanded` / `ExpandedItems` / `Selection` / `Version` | query/reactivity | Reads expansion and selection |

Keys: :kbd[↑]/:kbd[↓]/:kbd[Home]/:kbd[End]/:kbd[PageUp]/:kbd[PageDown] rove (+ :kbd[Shift] multi-select); :kbd[→] expands or enters first child; :kbd[←] collapses or moves to parent; :kbd[*] expands siblings; :kbd[Space]/:kbd[Enter] selects/activates; typeahead jumps.

```go [file_tree.go]
type FileNode struct {
	Path     string
	Name     string
	Children []FileNode
}

func FileTree(c *ui.Ctx, roots []FileNode, onOpen func(FileNode)) {
	keyFn := func(n FileNode) string { return n.Path }
	treeSt := collection.UseKeyedTreeState(c, focus.SelectionSingle, keyFn)
	scroll := ui.Use[ui.ScrollState](c)

	collection.TreeView(c, roots, treeSt,
		func(c *ui.Ctx, h ui.Node, node FileNode, st collection.TreeNodeState) {
			bg := ui.Transparent()
			if st.Selected {
				bg = ui.Hex(0x1D4ED8)
			} else if st.Focused {
				bg = ui.RGBA(1, 1, 1, 0.08)
			}
			chevron := "  "
			if st.Expandable {
				if st.Expanded {
					chevron = "▾ "
				} else {
					chevron = "▸ "
				}
			}
			h.Size(ui.Fill, ui.Px(26)).
				Pad(ui.Edge{Left: 8 + float32(st.Level-1)*16, Right: 8}).
				Radius(4).Cross(ui.AlignCenter).Bg(bg).
				Body(func() {
					ui.Text(c, chevron+node.Name, ui.TextStyle{Size: 13})
				})
		},
		collection.TreeOpts[FileNode]{
			Label:       "Workspace files",
			ItemKey:     keyFn,
			ItemLabel:   func(n FileNode) string { return n.Name },
			GetChildren: func(n FileNode) []FileNode { return n.Children },
			Scroll:      scroll,
			RowHeight:   26,
			OnActivate:  onOpen,
		},
	).Fill()
}
```
