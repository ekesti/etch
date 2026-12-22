+++
title = "kit/collection Reference"
nav_title = "kit/collection"
description = "Exhaustive API reference for ekesti.dev/etch/kit/collection: Listbox, Select, Combobox, CommandPalette, Table (and GridMode), TreeView, Sortable, and TagInput."
+++

# `kit/collection`

`import "ekesti.dev/etch/kit/collection"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Headless collection, selection, table/grid, tree, drag-reorder, and token-input widgets built strictly on public `ui`, `sys/input`, `kit/focus`, `kit/overlay`, and `kit/edit` APIs. Pure slice helper `MoveItem[T]` is :badge[Goroutine-safe]{variant="tip"}.

## When to Choose Each Collection Widget

| Need | Widget | Virtualized (`ui.ForN`)? | Primary ARIA Role(s) |
| :--- | :--- | :---: | :--- |
| Inline single- or multi-select option list | `Listbox[T]` | Yes (`Scroll` + `ItemHeight > 0`) | `RoleList` / `RoleListItem` |
| Closed button opening a single-select popup | `Select[T]` | Yes (`Scroll` + `ItemHeight > 0`) | `RolePopUpButton` + `RoleList` |
| Type-to-filter input with anchored or inline options | `Combobox[T]` | Yes (`Scroll` + `ItemHeight > 0`) | `RoleComboBox` + `RoleList` |
| Modal Cmd+K command launcher with groups & shortcuts | `CommandPalette` | No (filtered groups) | `RoleDialog` + `RoleComboBox` + `RoleList` |
| Columnar data with sticky header, sort, resize, row select | `Table[T]` (`GridMode: false`) | Yes (`Scroll` + `RowHeight > 0`) | `RoleTable` / `RoleRow` / `RoleCell` |
| Spreadsheet-style 2D keyboard cell focus | `Table[T]` (`GridMode: true`) | Yes (`Scroll` + `RowHeight > 0`) | `RoleGrid` / `RoleRow` / `RoleCell` |
| Hierarchical collapsible tree (file explorer, outline) | `TreeView[T]` | Yes (`Scroll` + `RowHeight > 0`) | `RoleTree` / `RoleTreeItem` |
| Drag-and-drop & :kbd[Alt]+Arrow reorderable list | `Sortable[T]` + `MoveItem[T]` | No | `RoleList` / `RoleListItem` |
| Multi-token chip field with delimiter commit & suggestions | `TagInput` | No | `RoleGroup` + `RoleTextField` + `RoleList` |

## Shared Virtualization & Identity Contracts

- **O(visible) virtualization (`ui.ForN` + `refMountSlot`):** Providing both `Scroll *ui.ScrollState` and a fixed `ItemHeight > 0` (or `RowHeight > 0` on `Table`/`TreeView`) switches `Listbox`, `Select`, `Combobox`, `Table`, and `TreeView` to pull-based `ui.ForN` windowing. `focus.RovingController.BeginVirtual` tracks logical focus in O(1) memory, while an internal `refMountSlot` map tracks only mounted refs and evicts them on unmount so keyboard jumps (`pendingFocusIdx`) scroll offscreen rows into view and transfer focus on mount without leaking memory.
- **Generic `[T any]` identity:** Comparable `T` matches via `==`; non-comparable `T` **must** pass `ItemKey func(T) string` (or `RowKey` on `TableOpts`), otherwise the widget panics naming the missing option. See [Generic Identity Rules](/reference/kit#generic-t-any-identity-rules-itemkey-and-rowkey).

## Widget Mechanics & Key Options

### `Listbox[T]`

- Supports `focus.SelectionSingle`, `focus.SelectionMultiple`, and `focus.SelectionNone` (or an external `*focus.SelectionModel[T]` via `Selection`, which overrides `SelectionMode`). When `ItemKey` is set, it is installed on `Selection` automatically.
- **Keys:** Arrows, :kbd[Home], :kbd[End], :kbd[PageUp], :kbd[PageDown], typeahead (default `500ms` reset); :kbd[Enter] / double-click fires `OnActivate`; in multi-select, :kbd[Shift]+Arrow/Click extends range, :kbd[⌘]/:kbd[Ctrl]+Click or :kbd[Space] toggles, :kbd[⌘]/:kbd[Ctrl]+:kbd[A] selects all.

::param-field
+++
name = "ListboxOpts[T].Scroll / ItemHeight / ViewportHeight / Overscan"
type = "*ui.ScrollState / float32 / float32 / int"
lang = "go"
+++
Setting `Scroll != nil && ItemHeight > 0` enables vertical `ui.ForN` virtualization. `ViewportHeight` fixes the virtual viewport height in DIPs when the parent does not constrain height.
::

### `Select[T]`

- Composes a `RolePopUpButton` trigger (`HasPopup: PopupListBox`, `AccessExpanded`, `Controls`) with an anchored `Node.Portal` listbox (default anchor: `AnchorBottom`, `AnchorStart`, `Offset: 4`, `Margin: 8`).
- Supports **closed-trigger typeahead** (typing while focused selects matching options without opening), outside-click trigger click suppression (clicking the trigger to close will not immediately reopen), quiet pointer focus return, and keyboard focus return on :kbd[Enter]/:kbd[Space]/:kbd[Esc].
- `SelectTriggerParts[T].Handle` is the trigger `ui.Node`; `SelectPopupParts.List` is the `RoleList` container — style it and call `p.List.Body(p.Options)`.

### `Combobox[T]`

- Composes `edit.TextInput` (`RoleComboBox` installed via `TextInputOpts.RenderText`) with an anchored portal list (or inline container when `Inline: true`). Focus remains in the input while :kbd[↑]/:kbd[↓] move highlight (`ComboboxItemState.Highlighted`), :kbd[Enter] commits, and :kbd[Esc] dismisses (also clearing query when `ClearOnEscape: true`).
- Default `Filter` performs case-insensitive substring matching against `ItemLabel` (or `fmt.Sprint`).

::param-field
+++
name = "ComboboxOpts[T].Inline / OpenOnFocus / AllowCustomValue / ClearOnEscape"
type = "bool"
lang = "go"
default = "false"
+++
`Inline: true` renders options in normal layout flow instead of a portal; `OpenOnFocus` opens on input focus; `AllowCustomValue` retains free-form text that does not match an option; `ClearOnEscape` clears the query state on :kbd[Esc].
::

### `CommandPalette`

- Composes `overlay.Dialog` (modal backdrop, focus trap, :kbd[Esc]/outside dismissal, focus restore) and `edit.TextInput` (full UTF-16 IME/CJK, caret, selection, clipboard).
- Keys filtered rows stably by `CommandItem.ID`, groups contiguous/matching `CommandItem.Group` labels via `RenderGroup`, filters case-insensitively on `Label` and `Keywords` by default, and navigates via :kbd[↑]/:kbd[↓]/:kbd[Home]/:kbd[End]/:kbd[Enter]/:kbd[Esc].
- By default selecting a command closes the palette and resets `query` (override via `KeepOpenOnSelect: true` / `NoResetQueryOnClose: true`).

### `Table[T]`, `TableColumn`, `TableState` & `GridMode`

- **Per-column width isolation:** `TableState` maintains an independent `*ui.State[float32]` signal per column so dragging a `ResizeHandle` rebuilds only that column's cells, never the whole table.
- **Sticky header & resizing:** The header row uses `ui.StickyTop(0)`. Default column width is `120` DIPs, default minimum width is `32` DIPs (`MaxWidth == 0` = unbounded). Keyboard resize on a focused `ResizeHandle` steps by `±10` DIPs (:kbd[Shift]: `±25` DIPs).
- **Sorting:** Clicking or activating a `Sortable: true` header cycles `SortNone -> SortAsc -> SortDesc`, calls `OnSort(colID, dir)`, and bumps `TableState.Version`.
- **`GridMode: true`:** Switches root role from `RoleTable` to `RoleGrid`, makes body cells focusable, and enables 2D :kbd[←]/:kbd[→]/:kbd[↑]/:kbd[↓]/:kbd[Home]/:kbd[End] cell navigation.

::param-field
+++
name = "TableOpts[T].RowKey / GridMode / RenderRow"
type = "func(T) string / bool / func(*ui.Ctx, TableRowParts[T], func())"
lang = "go"
+++
`RowKey` keys `TableState.Selection()` (`*focus.SelectionModel[string]`) so row selection survives sorting and filtering. `RenderRow` customizes row containers — call `renderCells()` inside `p.Handle.Body(...)`.
::

### `TreeView[T]` & `TreeState[T]`

- Flattens visible expanded descendants lazily on each build (cycle- and duplicate-safe) into `RoleTree` / `RoleTreeItem` with 1-based `Level`, `PosInSet`, and `SetSize`.
- **Keys:** :kbd[↑]/:kbd[↓]/:kbd[Home]/:kbd[End]/:kbd[PageUp]/:kbd[PageDown] rove (+ :kbd[Shift] multi-select); :kbd[→] expands collapsed node or moves to first child; :kbd[←] collapses expanded node or moves to parent; :kbd[*] expands all siblings at current level; :kbd[Space]/:kbd[Enter] selects/activates; typeahead jumps across visible nodes.
- **`TreeState.Reveal(item)`:** Schedules scrolling `item` into view on the next build (works for both virtualized `ScrollState` trees and plain trees once ancestors are expanded and viewport height is known).

### `Sortable[T]` & `MoveItem[T]`

- Supports `SortableVertical` (default) and `SortableHorizontal`, keyed items, pointer drag-and-drop with `DragPreview` and live `DropBefore`/`DropAfter`/`DropIndex` (`[0..Count]`, or `-1` when idle), optional `UseDragHandle: true` (wire a child element via `st.DragHandle(h)`), Arrow roving focus, and :kbd[Alt]+Arrow keyboard reordering (invoking `OnMove(from, to)`).
- `MoveItem[T](items, from, to)` returns a new slice with element `from` relocated to `to` (out-of-bounds or `from == to` returns a shallow clone).

### `TagInput`

- Inline removable tag chips (`TagChipParts.Remove(btnNode)` wires an accessible `RoleButton` `"Remove <tag>"`; `OnRemove()` removes directly) plus an embedded `edit.TextInput`.
- Commits tokens on :kbd[Enter] or any delimiter in `Delimiters` (defaults to `[","]`), splits pasted text on delimiters, pops the last tag on :kbd[Backspace] when draft is empty, and optionally displays an anchored suggestions popup (`Suggestions`, `FilterSuggestion`, :kbd[↑]/:kbd[↓]/:kbd[Enter]/:kbd[Esc]).
- **`OnReject(tag, reason)` exact reason strings:** `"empty"` (blank after `Trim`), `"max"` (`MaxTags` reached), `"duplicate"` (already present when `!AllowDuplicates`, honoring `CaseSensitive`).

## Exhaustive API Surface

```go [kit_collection.go]
package collection // import "ekesti.dev/etch/kit/collection"

// Enums & Constants
type SortDir uint8
const (
	SortNone SortDir = iota
	SortAsc
	SortDesc
)

type SortableOrientation uint8
const (
	SortableVertical SortableOrientation = iota
	SortableHorizontal
)

// Widget Functions & Helpers
func Listbox[T any](c *ui.Ctx, active *ui.State[T], items []T, render func(c *ui.Ctx, h ui.Node, item T, st ListboxItemState), opts ...ListboxOpts[T]) ui.Node
func Select[T any](c *ui.Ctx, value *ui.State[T], items []T, renderTrigger func(c *ui.Ctx, p SelectTriggerParts[T]), renderOption func(c *ui.Ctx, h ui.Node, item T, st ListboxItemState), opts ...SelectOpts[T]) ui.Node
func Combobox[T any](c *ui.Ctx, value *ui.State[T], query *ui.State[string], items []T, renderOption func(c *ui.Ctx, h ui.Node, item T, st ComboboxItemState), opts ...ComboboxOpts[T]) ui.Node
func CommandPalette(c *ui.Ctx, open *ui.State[bool], query *ui.State[string], items []CommandItem, opts ...CommandPaletteOpts)
func Table[T any](c *ui.Ctx, rows []T, cols []TableColumn, state *TableState, renderHeader func(c *ui.Ctx, p TableHeaderCellParts), renderCell func(c *ui.Ctx, p TableCellParts[T]), opts ...TableOpts[T]) ui.Node
func TreeView[T any](c *ui.Ctx, roots []T, state *TreeState[T], renderNode func(c *ui.Ctx, h ui.Node, item T, st TreeNodeState), opts ...TreeOpts[T]) ui.Node
func Sortable[T any](c *ui.Ctx, items []T, render func(c *ui.Ctx, h ui.Node, item T, st SortableItemState), opts ...SortableOpts[T]) ui.Node
func MoveItem[T any](items []T, from, to int) []T
func TagInput(c *ui.Ctx, opts ...TagInputOpts) ui.Node

// Listbox & Select Types
type ListboxItemState struct {
	Selected, Focused, Disabled bool
	Index, Count                int
}

type ListboxOpts[T any] struct {
	Orientation                focus.Orientation
	SelectionMode              focus.SelectionMode
	Selection                  *focus.SelectionModel[T]
	ItemKey                    func(T) string
	Scroll                     *ui.ScrollState
	ItemHeight, ViewportHeight float32
	Overscan                   int
	Loop, Disabled, Invalid    bool
	ItemDisabled               func(T) bool
	ItemLabel, ItemTestID      func(T) string
	Label, Description, TestID string
	DescribedBy, ErrorMessage  []*ui.Ref
	TypeaheadReset             time.Duration
	OnChange                   func([]T)
	OnActivate                 func(T)
}

type SelectTriggerParts[T any] struct {
	Handle                       ui.Node
	Value                        T
	HasValue                     bool
	Label, Placeholder           string
	Open, Disabled, ReadOnly     bool
	Invalid                      bool
}

type SelectPopupParts struct {
	List    ui.Node
	Options func()
	Count   int
}

type SelectOpts[T any] struct {
	Placeholder               string
	Anchor                    ui.AnchorOpts
	ZOrder                    int32
	Scroll                    *ui.ScrollState
	ItemHeight, MaxHeight     float32
	Overscan                  int
	Disabled, ReadOnly        bool
	Invalid                   bool
	ItemKey                   func(T) string
	ItemDisabled              func(T) bool
	ItemLabel, ItemTestID     func(T) string
	Label, Description        string
	TestID                    string
	DescribedBy, ErrorMessage []*ui.Ref
	TypeaheadReset            time.Duration
	OnChange                  func(T)
	OnDismiss                 func(focus.DismissReason)
	RenderPopup               func(c *ui.Ctx, p SelectPopupParts)
}

// Combobox Types
type ComboboxInputParts struct {
	edit.TextInputRenderState
	Open bool
}

type ComboboxItemState struct {
	Highlighted, Selected, Disabled bool
	Index, Count                    int
}

type ComboboxPopupParts struct {
	List    ui.Node
	Options func()
	Count   int
	Inline  bool
}

type ComboboxOpts[T any] struct {
	Placeholder                              string
	AutoComplete                             input.AccessAutoComplete
	Anchor                                   ui.AnchorOpts
	ZOrder                                   int32
	Scroll                                   *ui.ScrollState
	ItemHeight, MaxHeight                    float32
	Overscan                                 int
	Style                                    text.Style
	Disabled, ReadOnly, Invalid              bool
	Inline, OpenOnFocus                      bool
	AllowCustomValue, ClearOnEscape          bool
	ItemKey, ItemLabel, ItemTestID           func(T) string
	ItemDisabled                             func(T) bool
	Filter                                   func(query string, item T) bool
	Label, Description, TestID               string
	DescribedBy, ErrorMessage                []*ui.Ref
	OnChange                                 func(T, bool)
	OnInputChange                            func(string)
	OnDismiss                                func(focus.DismissReason)
	RenderInput                              func(c *ui.Ctx, p ComboboxInputParts)
	RenderPopup                              func(c *ui.Ctx, p ComboboxPopupParts)
}

// CommandPalette Types
type CommandItem struct {
	ID, Label, Group string
	Keywords         []string
	Shortcut         string
	Disabled         bool
	OnSelect         func()
}

type CommandItemState struct {
	Active, Disabled bool
	Index, Count     int
}

type CommandPaletteInputParts struct {
	edit.TextInputRenderState
	Query    string
	SetQuery func(string)
}

type CommandPaletteParts struct {
	Backdrop, Panel           ui.Node
	State                     overlay.OverlayState
	Query                     string
	Close                     func()
	RenderInput, RenderList   func()
}

type CommandPaletteOpts struct {
	Label, Description, Placeholder string
	Style                           text.Style
	TextColor, PlaceholderColor     ui.Color
	CaretColor, SelectionColor      ui.Color
	ReadClipboard                   func() string
	WriteClipboard                  func(string)
	TestID                          string
	ZOrder                          int32
	NoDismissOnOutside              bool
	NoDismissOnEscape               bool
	NoFocusTrap                     bool
	KeepOpenOnSelect                bool
	NoResetQueryOnClose             bool
	Transition                      ui.TransitionSpec
	ReturnFocus                     *ui.Ref
	Filter                          func(query string, item CommandItem) bool
	RenderPanel                     func(c *ui.Ctx, p CommandPaletteParts)
	RenderInput                     func(c *ui.Ctx, p CommandPaletteInputParts)
	RenderList                      func(c *ui.Ctx, h ui.Node, body func())
	RenderGroup                     func(c *ui.Ctx, h ui.Node, group string)
	RenderItem                      func(c *ui.Ctx, h ui.Node, item CommandItem, st CommandItemState)
	RenderEmpty                     func(c *ui.Ctx, h ui.Node, query string)
	OnSelect                        func(CommandItem)
	OnQueryChange                   func(string)
	OnBeforeDismiss                 func(ui.DismissReason) bool
	OnDismiss                       func(ui.DismissReason)
}

// Table & TableState Types
type TableColumn struct {
	ID, Label                string
	Width, MinWidth, MaxWidth float32
	Sortable, Resizable      bool
}

type TableHeaderCellParts struct {
	Handle       ui.Node
	Column       TableColumn
	ColIndex     int
	SortDir      SortDir
	Width        float32
	ResizeHandle ui.Node
}

type TableRowParts[T any] struct {
	Handle    ui.Node
	Row       T
	RowIndex  int
	RowKey    string
	Selected  bool
	ColWidths []float32
}

type TableCellParts[T any] struct {
	Handle   ui.Node
	Row      T
	RowIndex int
	RowKey   string
	Column   TableColumn
	ColIndex int
	Width    float32
	Selected bool
}

type TableOpts[T any] struct {
	RowKey                    func(T) string
	Scroll                    *ui.ScrollState
	RowHeight, ViewportHeight float32
	Overscan                  int
	GridMode                  bool
	Label, Description        string
	TestID                    string
	OnSort                    func(colID string, dir SortDir)
	OnResize, OnResizeEnd     func(colID string, width float32)
	OnRowClick, OnActivate    func(idx int, row T)
	AccessRow, RowTestID      func(idx int, row T) string
	RenderRow                 func(c *ui.Ctx, p TableRowParts[T], renderCells func())
}

type TableState struct { /* unexported */ }
func NewTableState(cols []TableColumn, mode focus.SelectionMode) *TableState
func UseTableState(c *ui.Ctx, cols []TableColumn, mode focus.SelectionMode) *TableState
func (s *TableState) Selection() *focus.SelectionModel[string]
func (s *TableState) Sort(c *ui.Ctx) (colID string, dir SortDir)
func (s *TableState) SetSort(colID string, dir SortDir)
func (s *TableState) ColWidths() []float32
func (s *TableState) Version(c *ui.Ctx) uint64
func (s *TableState) BumpVersion()

// TreeView & TreeState Types
type TreeNodeState struct {
	Level, PosInSet, SetSize       int
	Expandable, Expanded, Selected bool
	Focused, Disabled, HasChildren bool
}

type TreeOpts[T any] struct {
	ItemKey, ItemLabel, ItemTestID func(T) string
	GetChildren                    func(T) []T
	IsExpandable, ItemDisabled     func(T) bool
	Scroll                         *ui.ScrollState
	RowHeight, ViewportHeight      float32
	Overscan                       int
	Disabled                       bool
	SelectionMode                  focus.SelectionMode
	Loop                           bool
	TypeaheadReset                 time.Duration
	Label, Description, TestID     string
	OnActivate                     func(T)
	OnChange                       func([]T)
	OnExpandChange                 func(T, bool)
}

type TreeState[T any] struct { /* unexported */ }
func NewTreeState[T any](mode focus.SelectionMode, initialExpanded ...T) *TreeState[T]
func UseTreeState[T any](c *ui.Ctx, mode focus.SelectionMode, initialExpanded ...T) *TreeState[T]
func NewKeyedTreeState[T any](mode focus.SelectionMode, key func(T) string, initialExpanded ...T) *TreeState[T]
func UseKeyedTreeState[T any](c *ui.Ctx, mode focus.SelectionMode, key func(T) string, initialExpanded ...T) *TreeState[T]
func (s *TreeState[T]) Selection() *focus.SelectionModel[T]
func (s *TreeState[T]) SetItemKey(key func(T) string)
func (s *TreeState[T]) Expand(item T) bool
func (s *TreeState[T]) Collapse(item T) bool
func (s *TreeState[T]) Toggle(item T) bool
func (s *TreeState[T]) IsExpanded(item T) bool
func (s *TreeState[T]) ExpandAll(roots []T, getChildren func(T) []T)
func (s *TreeState[T]) CollapseAll()
func (s *TreeState[T]) ExpandedItems() []T
func (s *TreeState[T]) Reveal(item T)
func (s *TreeState[T]) Version(c *ui.Ctx) uint64

// Sortable Types
type SortableItemState struct {
	Index, Count                  int
	Focused, Dragging             bool
	DropBefore, DropAfter         bool
	DropIndex                     int // [0..Count], or -1 when idle
	Disabled                      bool
	DragHandle                    func(ui.Node) ui.Node
}

type SortableOpts[T any] struct {
	Orientation               SortableOrientation
	ItemKey, ItemLabel        func(T) string
	ItemDisabled              func(T) bool
	ItemTestID                func(T) string
	UseDragHandle             bool
	DragThreshold             float32
	Loop                      bool
	Dir                       ui.Dir
	Disabled                  bool
	Label, Description        string
	TestID                    string
	DescribedBy               []*ui.Ref
	DragPreview               func(c *ui.Ctx, item T)
	OnMove                    func(from, to int)
}

// TagInput Types
type TagChipParts struct {
	Handle   ui.Node
	Tag      string
	Index    int
	Disabled bool
	Remove   func(ui.Node) ui.Node
	OnRemove func()
}

type TagSuggestionState struct {
	Highlighted  bool
	Index, Count int
}

type TagInputOpts struct {
	Tags                      *ui.State[[]string]
	Draft                     *ui.State[string]
	Placeholder               string
	Style                     text.Style
	Delimiters                []string
	AllowDuplicates           bool
	CaseSensitive             bool
	MaxTags                   int
	Disabled, ReadOnly        bool
	Invalid                   bool
	Trim                      func(string) string
	Label, Description        string
	TestID                    string
	DescribedBy, ErrorMessage []*ui.Ref
	ReadClipboard             func() string
	WriteClipboard            func(string)
	Suggestions               []string
	FilterSuggestion          func(query, candidate string) bool
	MaxHeight                 float32
	ZOrder                    int32
	Anchor                    ui.AnchorOpts
	RenderTag                 func(c *ui.Ctx, p TagChipParts)
	RenderInput               func(c *ui.Ctx, st edit.TextInputRenderState)
	RenderSuggestion          func(c *ui.Ctx, h ui.Node, item string, st TagSuggestionState)
	RenderPopup               func(c *ui.Ctx, list ui.Node, renderItems func())
	OnAdd                     func(tag string)
	OnRemove                  func(tag string, index int)
	OnChange                  func(tags []string)
	OnReject                  func(tag, reason string)
}
```

## Invariants & Anti-Patterns

- **Always constrain virtualized containers.** When enabling virtualization (`Scroll` + `ItemHeight` / `RowHeight`), bound the container via `.H(...)` / `.Fill()` or `ViewportHeight` / `MaxHeight`. Unbounded scrollports expand to `1e6` DIPs and mount every row at once.
- **Match row heights to `ItemHeight` / `RowHeight`.** Virtualized scroll math assumes uniform extent; rows taller or shorter than the configured height cause scrollbar drift and jumpy `Reveal` / keyboard-jump alignment.
- **Call `TableState.BumpVersion()` after in-place row mutations.** Virtualized `Table` rows skip unchanged frames unless row slice/version updates; `SetSort` bumps version automatically, while external in-place data mutations should call `BumpVersion()`.
- **Do not mutate the input slice inside `SortableOpts.OnMove`.** Produce a new slice via `collection.MoveItem(items, from, to)` and write it to `*ui.State[[]T]` so Etch detects the slice change cleanly.
- **Expand ancestors before calling `TreeState.Reveal(item)`.** `Reveal` scrolls a node into view once it appears in the flattened visible projection; collapsed ancestors keep the node hidden until expanded.
- **Use `Handle` (not `Node`) on parts structs.** `SelectTriggerParts`, `TableHeaderCellParts`, `TableRowParts`, `TableCellParts`, and `TagChipParts` expose `Handle ui.Node`.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Verify virtualization efficiency by checking mounted `RoleListItem` / `RoleRow` / `RoleTreeItem` counts via `tv.FindAllByRole(...)` against total item count.
  - Test keyboard navigation (`tv.PressKey(input.KeyDown, 0)`, `input.KeyRight`, `input.KeyLeft`, `input.KeyEnter`, `input.KeyEscape`) and `tv.FocusedNode()` after virtualized jumps and `Select`/`Combobox` dismissal.
  - Inspect `TagInput` rejection reasons in unit tests via `OnReject`, and verify `Table` `GridMode` cell focus via `tv.FindByRole(input.RoleGrid)`.
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'audit layout' 'warnings' 'scopes'` to confirm column resizes rebuild only the resized column scope and virtualized tables produce zero `duplicate_key` warnings.

Related: [Collections Guide](/guides/kit/collection) · [`kit/focus`](/reference/kit/focus) · [`kit/edit`](/reference/kit/edit) · [`kit/overlay`](/reference/kit/overlay).
