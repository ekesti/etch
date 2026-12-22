+++
title = "Collections (kit/collection)"
nav_title = "Collections"
description = "Virtualized Listbox, Select, Combobox, CommandPalette, Table with GridMode, TreeView, TagInput, and Sortable widgets in ekesti.dev/etch/kit/collection."
+++

# Collections (`kit/collection`)

Headless data-display, selection, and reordering widgets (`ekesti.dev/etch/kit/collection`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](/guides/kit) for scope isolation and `ItemKey`/`RowKey` identity rules, and the [`kit/collection` API Reference](/reference/kit/collection) for exhaustive option structs, state controllers, and method signatures.

## Virtualized Viewport Windowing (`ui.ForN` and `refMountSlot`)

Passing both `Scroll *ui.ScrollState` and a fixed `ItemHeight` (or `RowHeight`) switches `Listbox`, `Select`, `Combobox`, `Table`, and `TreeView` to pull-based `O(visible)` rendering via [`ui.ForN`](/guides/core/layout). Only visible rows plus `Overscan` buffers mount; `focus.RovingController.BeginVirtual` tracks logical focus in `O(1)` memory, while a bounded `refMountSlot` map tracks live refs and evicts them on unmount so keyboard jumps (`pendingFocusIdx`) scroll offscreen rows into view and apply focus on mount without leaking memory.

```lineform inspector
@title "Virtualized Viewport Windowing (ui.ForN + refMountSlot)"

@style live { color=cyan style=signal }
@style jump { color=yellow style=dashed }

row gap=1.5 align=center {
  vp: group "Virtual Strip (ui.ForN · O(visible))" padding=0.7 {
    col gap=0.55 align=stretch {
      pre: region "prefixH · 0 nodes" fill=dots size=[9.4, 2.0] detail="Zero arena nodes allocated above overscan"
      ov1: region "Top Overscan (mounted)" color=blue size=[9.4, 2.0] detail="Mounted off-screen buffer above viewport"
      vis: box "Visible Viewport [i..i+k]" accent fill=solid sub="ItemHeight × k · live" size=[9.4, 3.4] detail="Only rows intersecting viewport + overscan materialize"
      ov2: region "Bottom Overscan" color=blue size=[9.4, 2.0] detail="Mounted off-screen buffer below viewport"
      suf: region "suffixH · 0 nodes" fill=dots size=[9.4, 2.0] detail="Zero arena nodes allocated below overscan"
    }
  }
  col gap=1.5 align=stretch {
    slots: record "refMountSlot (Bounded)" color=cyan badge="EVICTS" detail="Tracks mounted row refs and evicts them on unmount without leaking memory" {
      live: "Row i..i+k -> *ui.Ref" color=cyan badge="LIVE"
      evict: "Offscreen -> evicted" color=blue
    }
    roving: record "RovingController · O(1)" accent badge="BeginVirtual" detail="Tracks logical active index in O(1) memory without an O(N) ref slice" {
      active: "activeIdx -> logical" color=green
      pending: "pendingFocusIdx -> jump" color=yellow badge="JUMP"
    }
  }
}

vp.vis#e <-> slots.live#w "mount / evict" id=w_mount use=live
roving.active#n -> slots#s "lookup Ref" id=w_focus style=signal accent
roving.pending#w -> vp.ov2#e "scroll -> mount" id=w_jump use=jump

dim vp.vis#n:0 .. vp.vis#s:0 "Vis H" offset=-1.0 accent

@step "1. Steady Viewport (O(visible) Memory)" focus=[vp.ov1, vp.vis, vp.ov2, slots] wires=[w_mount] caption="ui.ForN realizes only visible rows plus overscan; refMountSlot tracks live refs and evicts unmounted rows automatically."
@step "2. Keyboard Jump (pendingFocusIdx)" focus=[roving, vp.ov2, vp.vis, slots] wires=[w_jump, w_mount, w_focus] caption="Jumping offscreen records pendingFocusIdx, scrolls the row into view, mounts it into refMountSlot, and applies focus on mount."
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
