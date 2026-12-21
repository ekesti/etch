// Package collection provides pure headless L3 collection and selection
// components (Listbox, Select, Combobox, CommandPalette, Table, TreeView,
// Sortable, TagInput) built strictly on Etch's public ui, sys/input,
// kit/focus, kit/overlay, and kit/edit APIs, with no hardcoded visual styling
// and full WAI-ARIA accessibility.
//
// Every widget accepts any item type T. Comparable T is identified by value
// with no extra options; non-comparable T (for example a struct holding a
// slice) sets ItemKey (RowKey for Table) to a func returning a stable string
// identity. Whether T is comparable is decided once per widget instance, and
// a non-comparable T without a key panics with a message naming the option.
// Table selection is keyed by RowKey, so it survives sorting and filtering.
//
// Styling hooks follow the *Parts convention: Select's trigger receives
// SelectTriggerParts, Table cells receive TableCellParts, and the
// RenderPopup/RenderInput options on SelectOpts and ComboboxOpts receive
// pre-wired handles to style.
package collection
