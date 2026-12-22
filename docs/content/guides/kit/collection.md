+++
title = "Collections (kit/collection)"
nav_title = "Collections"
description = "Virtualized Listbox, Select, Combobox, CommandPalette, Table with GridMode, TreeView, TagInput, and Sortable widgets in ekesti.dev/etch/kit/collection."
+++

# Collections (`kit/collection`)

Headless data-display, selection, and reordering widgets (`ekesti.dev/etch/kit/collection`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](/guides/kit) for scope isolation and `ItemKey`/`RowKey` identity rules, and the [`kit/collection` API Reference](/reference/kit/collection) for exhaustive option structs, state controllers, and method signatures.

## Virtualized Viewport Windowing (`ui.ForN` and `refMountSlot`)

Passing both `Scroll *ui.ScrollState` and a fixed `ItemHeight` (or `RowHeight`) switches `Listbox`, `Select`, `Combobox`, `Table`, and `TreeView` to pull-based `O(visible)` rendering via [`ui.ForN`](/guides/core/layout). Only visible rows plus `Overscan` buffers mount; `focus.RovingController.BeginVirtual` tracks logical focus in `O(1)` memory, while a bounded `refMountSlot` map tracks live refs and evicts them on unmount so keyboard jumps (`pendingFocusIdx`) scroll offscreen rows into view and apply focus on mount without leaking memory.

```lineform
@title "Virtualized Viewport Windowing (O(visible) Rows)"

col gap=1.6 align=center {
  scroll: record "Virtual Scroll Window (ui.ForN)" accent detail="Realizes only visible rows + overscan buffers in O(visible) memory" {
    pre: "prefixH · unmounted (0 nodes)"
    ov1: "Top Overscan · mounted off-screen" color=blue
    vis: "Visible Viewport · Row i..i+k (refMountSlot)" color=cyan badge="LIVE"
    ov2: "Bottom Overscan · mounted off-screen" color=blue
    suf: "suffixH · unmounted (0 nodes)"
  }
  row gap=1.8 align=stretch {
    ctrl: box "RovingController" accent sub="BeginVirtual(N)\nO(1) focus memory" detail="Tracks logical active index without allocating an O(N) ref slice"
    slots: box "refMountSlot Map" color=cyan sub="Bounded live refs\nEvicts on unmount" detail="Tracks mounted row refs and evicts unmounted rows without leaking memory"
    jump: box "pendingFocusIdx" fill=hatch sub="Scroll into view\nFocus on mount" detail="Scrolls target row into viewport, then focuses once refMountSlot mounts it"
  }
}

ctrl#n -> scroll.vis#s "focus" style=signal
slots#n -> scroll.vis#s "live refs"
jump#w --> slots#e "on mount"
slots#w --> ctrl#e "restore"
jump#n --> scroll.ov2#s "scroll to row"
```

## `Listbox[T]`

`Listbox` builds a `RoleList` / `RoleListItem` container supporting single-select, multi-select (`Shift` range, `Cmd`/`Ctrl` toggle, `Cmd`/`Ctrl`+`A` select all), roving tabindex, typeahead search, and optional `ui.ForN` virtualization.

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

## `Select[T]`, `Combobox[T]` and `CommandPalette`

These three pickers share the same option-list mental model while differing in where keyboard focus lives while the popup is open:

- **`Select[T]`** pairs a `RolePopUpButton` trigger with an anchored listbox portal. While closed, printable typing runs closed-trigger typeahead; when open, roving focus moves into the popup list and returns cleanly to the trigger on :kbd[Enter], :kbd[Space], or :kbd[Esc].
- **`Combobox[T]`** composes `edit.TextInput` (`RoleComboBox` via `TextInputOpts.RenderText`) with an anchored portal (or `Inline: true` embedded list). Keyboard focus **stays in the input** so typing filters continuously while :kbd[↑]/:kbd[↓] move option highlight (`st.Highlighted`).
- **`CommandPalette`** composes [`overlay.Dialog`](/guides/kit/overlays-and-focus) (modal backdrop, focus trap, focus restoration) with `edit.TextInput` (full UTF-16 IME, caret, clipboard), keying filtered rows stably by `CommandItem.ID` and rendering optional section headers via `RenderGroup`.

```lineform
@title "Select, Combobox and CommandPalette Trigger-to-Portal Focus Flow"

col gap=1.4 align=center {
  hdr: box "Shared Option-List Picker Model (Focus Ownership While Open)" accent sub="Each picker wires trigger/input, anchored list, and dismiss/restore" detail="Select moves focus to popup; Combobox keeps focus in input; CommandPalette traps focus in modal dialog"
  row gap=1.2 align=stretch {
    sel: group "Select[T]" badge="POPUP FOCUS" {
      col gap=2.0 align=stretch {
        st: box "Trigger Button" color=blue sub="RolePopUpButton\nClosed typeahead" detail="Restores focus quietly on click or visibly on Enter/Esc"
        sp: box "Anchored Portal" color=cyan sub="RoleList moves focus\nEnter / Esc closes" detail="Suppresses trigger click on outside dismiss to prevent instant reopen"
      }
    }
    cb: group "Combobox[T]" badge="INPUT FOCUS" {
      col gap=2.0 align=stretch {
        ci: box "edit.TextInput" color=green sub="RoleComboBox\nKeeps focus & IME" detail="Typing filters options continuously; arrows move highlight only"
        cp: box "Portal / Inline" color=cyan sub="Highlighted row\nEnter commits" detail="Optional AllowCustomValue and ClearOnEscape"
      }
    }
    cmd: group "CommandPalette" badge="MODAL TRAP" {
      col gap=2.0 align=stretch {
        cd: box "overlay.Dialog" accent sub="FocusTrap + Backdrop\nReturnFocus on close" detail="Modal launcher invoked by shortcut or button"
        cl: box "Input + Groups" fill=dots sub="Keyed by Item.ID\nEsc / Enter closes" detail="Filters Label + Keywords; keeps focus in search input"
      }
    }
  }
}

hdr#s -> [sel.st#n, cb.ci#n, cmd.cd#n]
sel.st#s <-> sel.sp#n "open / restore" style=signal
cb.ci#s -> cb.cp#n "highlight" style=signal
cmd.cd#s -> cmd.cl#n "trap focus" style=signal
```

::code-group

```go [region_select.go]
region := ui.UseState(c, "us-east-1")
regions := []string{"us-east-1", "us-west-2", "eu-central-1", "ap-northeast-1"}

collection.Select(c, region, regions,
	func(c *ui.Ctx, p collection.SelectTriggerParts[string]) {
		label := p.Placeholder
		if p.HasValue {
			label = p.Label
		}
		p.Handle.Size(ui.Px(200), ui.Px(32)).PadXY(10, 0).Radius(6).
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

```go [command_palette.go]
open := ui.UseState(c, false)
query := ui.UseState(c, "")

collection.CommandPalette(c, open, query, commands, collection.CommandPaletteOpts{
	Label:       "Command palette",
	Placeholder: "Type a command…",
	Transition:  ui.TransitionDefault(),
	RenderPanel: func(c *ui.Ctx, p collection.CommandPaletteParts) {
		p.Backdrop.Bg(ui.Mix(c, ui.Transparent(), ui.RGBA(0, 0, 0, 0.5), p.State.Progress))
		panel := p.Panel.W(ui.Px(460)).PadAll(12).Gap(8).Radius(10).
			Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))
		panel.Bind().Opacity(p.State.Progress)
		panel.Body(func() {
			p.RenderInput()
			p.RenderList()
		})
	},
})
```

::

## `Table[T]`, `GridMode` and `TreeView[T]`

- **`Table[T]`** (`UseTableState`) builds a `RoleTable` (or `RoleGrid` with 2D arrow cell focus when `GridMode: true`) featuring a `ui.StickyTop(0)` header, `RowKey`-keyed selection that survives sorts and filters, and **per-column `ui.State[float32]` width signals** so dragging a column's `ResizeHandle` rebuilds only that column's cells (never adjacent columns).
- **`TreeView[T]`** (`UseTreeState` / `UseKeyedTreeState`) lazily flattens expanded descendants on each build (cycle- and duplicate-safe) into `RoleTree` / `RoleTreeItem` rows with 1-based `Level`, `PosInSet`, and `SetSize`. Call `treeSt.Reveal(item)` to scroll any expanded descendant into view — even inside a virtualized `ScrollState` tree.

```lineform
@title "Table Per-Column Resize Isolation and TreeView Lazy Flatten/Reveal"

row gap=1.8 align=stretch {
  tbl: group "Table[T] Column Isolation" badge="1 COL REBUILD" {
    col gap=1.1 align=stretch {
      drag: box "ResizeHandle Drag" accent sub="Col 1 State[float32]" detail="Keyboard ±10 DIP (Shift ±25) or pointer capture drag"
      c1: box "Col 1 Header + Cells" color=cyan sub="Subscribed → rebuilds" detail="Only cells in the resized column read its width signal"
      c0: box "Sibling Columns" fill=dots sub="0 rebuilds" detail="Other columns stay untouched during drag"
    }
  }
  tree: group "TreeView[T] Flatten & Reveal" badge="CYCLE-SAFE" {
    col gap=1.1 align=stretch {
      exp: box "TreeState[T]" color=blue sub="Expand / Collapse\nReveal(target)" detail="Keyed by ItemKey (or == for comparable T)"
      flat: box "Lazy Visible Slice" color=green sub="Expanded nodes only\n1-based Level/Pos" detail="Flattens visible hierarchy on demand and feeds ui.ForN"
      scr: box "Scroll / Mount Row" fill=dots sub="Reveals target row" detail="Adjusts ScrollState offset or scrolls plain row into view"
    }
  }
}

tbl.drag#s -> tbl.c1#n "width" style=signal
tbl.drag#s --> tbl.c0#n "isolated"
tree.exp#s -> tree.flat#n "visible" style=signal
tree.flat#s -> tree.scr#n "Reveal"
```

::code-group

```go [file_table.go]
func FileTable(c *ui.Ctx, sortedRows []FileRow, cols []collection.TableColumn, resort func(string, collection.SortDir)) {
	tblState := collection.UseTableState(c, cols, focus.SelectionMultiple)
	scroll := ui.Use[ui.ScrollState](c)

	collection.Table(c, sortedRows, cols, tblState,
		func(c *ui.Ctx, p collection.TableHeaderCellParts) {
			p.Handle.PadXY(8, 6).Body(func() {
				ui.Text(c, p.Column.Label, ui.TextStyle{Size: 12, Weight: 600})
			})
			p.ResizeHandle.Bg(ui.RGBA(1, 1, 1, 0.12))
		},
		func(c *ui.Ctx, p collection.TableCellParts[FileRow]) {
			p.Handle.PadXY(8, 0).Cross(ui.AlignCenter).Body(func() {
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

::

## `Sortable[T]` and `TagInput`

- **`Sortable[T]`** adds pointer drag-and-drop with live `DropBefore`/`DropAfter`/`DropIndex` indicators, optional explicit drag handles (`UseDragHandle: true` + `st.DragHandle(h)`), and :kbd[Alt]+Arrow keyboard reordering. Produce the reordered slice immutably with `collection.MoveItem(items, from, to)` inside `OnMove`.
- **`TagInput`** composes removable inline chips (`TagChipParts.Remove(btn)`) with an embedded `edit.TextInput`, committing tokens on :kbd[Enter] or configured `Delimiters` (default `","`), splitting pasted delimiter lists, popping the last tag on :kbd[Backspace] when empty, reporting rejected inputs (`"empty"`, `"max"`, `"duplicate"`) via `OnReject`, and supporting an optional anchored `Suggestions` popup.

```go [sortable_and_tags.go]
// Reorderable list using MoveItem:
collection.Sortable(c, items.Get(c), func(c *ui.Ctx, h ui.Node, item Task, st collection.SortableItemState) {
	h.PadXY(10, 6).Radius(6).Body(func() {
		ui.Text(c, item.Title, ui.TextStyle{Size: 13})
	})
}, collection.SortableOpts[Task]{
	ItemKey: func(t Task) string { return t.ID },
	OnMove: func(from, to int) {
		items.Set(collection.MoveItem(items.Peek(), from, to))
	},
})

// Token chip field with suggestions:
collection.TagInput(c, collection.TagInputOpts{
	Tags:        labels,
	Placeholder: "Add label…",
	Suggestions: []string{"bug", "docs", "performance", "ui"},
	MaxTags:     8,
})
```

## Common Pitfalls

- **Unbounded virtualized containers:** Always constrain height (`.Fill()`, `.H(...)`, `ViewportHeight`, or `MaxHeight`) when passing `Scroll` + `ItemHeight`/`RowHeight`, otherwise the scrollport expands to `1e6` DIPs and mounts every row.
- **Mismatched row heights:** Ensure rendered row heights match `ItemHeight` / `RowHeight` exactly so scrollbar travel and `Reveal` / keyboard-jump offsets stay aligned.
- **In-place table or sortable slice mutations:** Call `TableState.BumpVersion()` after in-place row edits, and always assign a new slice via `collection.MoveItem` inside `SortableOpts.OnMove`.
- **Expanding ancestors before `TreeState.Reveal`:** `Reveal(item)` scrolls `item` into view once it appears in the visible projection; expand parent nodes first.
- **`Handle` field on parts structs:** Use `p.Handle` (not `p.Node`) on `SelectTriggerParts`, `TableHeaderCellParts`, `TableRowParts`, `TableCellParts`, and `TagChipParts`.

Full option structs, state controllers, and method signatures: [`kit/collection` API Reference](/reference/kit/collection).
