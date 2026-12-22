+++
title = "Input, IME & Accessibility Vocabulary"
nav_title = "Input & Accessibility"
description = "Exhaustive API reference for ekesti.dev/etch/sys/input: layout Key vs. physical KeyCode, ModPrimary, 31 cursors, frozen 1.x UTF-16 TextInputClient IME protocol, and 63-role ARIA taxonomy."
+++

# Input, IME & Accessibility Vocabulary

`ekesti.dev/etch/sys/input` · :badge[System]{variant="info"} :badge[Frozen 1.x IME/A11y]{variant="accent"} :badge[Pre-Run Safe]{variant="tip"} :badge[CGO_ENABLED=0]{variant="accent"}

Pure user-facing vocabulary types shared by `etch`, `ui`, [`kit/*`](/reference/kit), and OS backends (imports only `gfx/geom`, `sys/transfer`, and `internal/os/input`). For `ui.Node` input handlers, focus traps, and `Node.Access` / `Node.AccessVirtual` attachment APIs, see [Input, Focus & Accessibility (`ui`)](/reference/core/input-focus-and-access) and the [Input, Focus, and DnD Guide](/guides/core/input-focus-and-dnd).

## Choosing the Right Input Representation

| Need | Use | Why |
| :--- | :--- | :--- |
| App keyboard shortcuts, navigation, editing commands | `input.Key` + `input.ModPrimary` | Follows active OS keyboard layout (QWERTY/AZERTY/Dvorak) and maps Command (:kbd[⌘]) on macOS vs. :kbd[Ctrl] on Windows/Linux. |
| Positional controls (WASD, piano keys), left vs. right modifiers, Numpad vs. top-row digits | `input.KeyCode` (`Code*`) | Physical USB HID usage ID (page `0x07`, W3C `KeyboardEvent.code`), invariant across keyboard layouts. |
| Committed character input (typing, dead keys, CJK IME commits) | `ev.Text` / `TextInputClient.ReplaceText` | Never synthesize typed text from `Key` + `ModShift`; let the OS layout and IME compose text. |
| Simple single-line/multi-line text field | [`kit/edit`](/reference/kit/edit) (`TextInput`, `TextArea`, `TextBuffer`) | Implements `TextInputClient`, UTF-16 projection, IME composition clauses, and undo automatically. |
| Custom editor canvas / code editor with native CJK/dead-key IME | `input.TextInputClient` + `TextInputState` | Direct synchronous UTF-16 bridge to macOS `NSTextInputClient`, Windows TSF, and Wayland `text-input-v3`. |
| Screen reader roles, states, actions, and rich text spans | `input.AccessRole`, `AccessStates`, `AccessActions`, `AccessTextRun` | Maps uniformly to macOS NSAccessibility, Windows UI Automation, and Linux AT-SPI. |

---

## Keyboard (`Key`, `KeyCode`, `Modifiers`, `ModPrimary`)

### Modifiers and `ModPrimary`

```go [sys_input_mods.go]
type Modifiers uint8

const (
	ModShift Modifiers = 1 << iota // 1
	ModCtrl                        // 2
	ModAlt                         // 4
	ModSuper                       // 8
)

// Compile-time platform primary shortcut modifier:
//   darwin / ios: ModSuper (Command)
//   windows / linux / other: ModCtrl (Control)
const ModPrimary = ...
```

### Layout-Aware `Key` (78 Constants)

`Key` (`uint16`) identifies keys according to the active keyboard layout.

| Group | Constants |
| :--- | :--- |
| **Unknown** | `KeyUnknown` (`0`) |
| **Control & Navigation** | `KeyEnter`, `KeyEscape`, `KeyBackspace`, `KeyTab`, `KeySpace`, `KeyDelete`, `KeyInsert`, `KeyHome`, `KeyEnd`, `KeyPageUp`, `KeyPageDown`, `KeyLeft`, `KeyRight`, `KeyUp`, `KeyDown` |
| **Function** | `KeyF1`, `KeyF2`, `KeyF3`, `KeyF4`, `KeyF5`, `KeyF6`, `KeyF7`, `KeyF8`, `KeyF9`, `KeyF10`, `KeyF11`, `KeyF12` |
| **Punctuation** | `KeyMinus`, `KeyEqual`, `KeyComma`, `KeyPeriod`, `KeySlash`, `KeySemicolon`, `KeyQuote`, `KeyBracketLeft`, `KeyBracketRight`, `KeyBackslash`, `KeyBackquote` |
| **Digits** | `Key0`–`Key9` |
| **Letters** | `KeyA`–`KeyZ` |
| **System / Browser** | `KeyContextMenu`, `KeyBack`, `KeyForward` |

```go [sys_input_key_helpers.go]
func KeyForRune(r rune) Key            // maps ASCII rune to unshifted Key, else KeyUnknown
func (k Key) Name() (string, bool)     // canonical lowercase name: "a", "enter", "[", "left", "contextmenu"
func KeyNamed(name string) (Key, bool) // case-insensitive, whitespace-trimmed parser
```

**`KeyNamed` accepted aliases** (in addition to every canonical `Key.Name()`): `"return"` → `KeyEnter`, `"esc"` → `KeyEscape`, `"del"` → `KeyDelete`, `"ins"` → `KeyInsert`, `"page_up"` → `KeyPageUp`, `"page_down"` → `KeyPageDown`, `"minus"` → `KeyMinus`, `"equal"` → `KeyEqual`, `"comma"` → `KeyComma`, `"period"` → `KeyPeriod`, `"slash"` → `KeySlash`, `"semicolon"` → `KeySemicolon`, `"quote"` → `KeyQuote`, `"backslash"` → `KeyBackslash`, `"backquote"` → `KeyBackquote`, `"context_menu"` → `KeyContextMenu`.

### Physical `KeyCode` (133 Constants · USB HID Page `0x07`)

`KeyCode` (`uint16`) encodes physical key positions using USB HID keyboard usage IDs (`0x07`), matching W3C UI Events `KeyboardEvent.code`.

| HID Range | Constants |
| :--- | :--- |
| `0x00` | `CodeUnknown` |
| `0x04`–`0x31` | `CodeKeyA`–`CodeKeyZ`, `CodeDigit1`–`CodeDigit9`, `CodeDigit0`, `CodeEnter`, `CodeEscape`, `CodeBackspace`, `CodeTab`, `CodeSpace`, `CodeMinus`, `CodeEqual`, `CodeBracketLeft`, `CodeBracketRight`, `CodeBackslash` |
| `0x33`–`0x73` | `CodeSemicolon`, `CodeQuote`, `CodeBackquote`, `CodeComma`, `CodePeriod`, `CodeSlash`, `CodeCapsLock`, `CodeF1`–`CodeF12`, `CodePrintScreen`, `CodeScrollLock`, `CodePause`, `CodeInsert`, `CodeHome`, `CodePageUp`, `CodeDelete`, `CodeEnd`, `CodePageDown`, `CodeArrowRight`, `CodeArrowLeft`, `CodeArrowDown`, `CodeArrowUp`, `CodeNumLock`, `CodeNumpadDivide`, `CodeNumpadMultiply`, `CodeNumpadSubtract`, `CodeNumpadAdd`, `CodeNumpadEnter`, `CodeNumpad1`–`CodeNumpad9`, `CodeNumpad0`, `CodeNumpadDecimal`, `CodeIntlBackslash`, `CodeContextMenu`, `CodePower`, `CodeNumpadEqual`, `CodeF13`–`CodeF24` |
| `0x7F`–`0x81` | `CodeAudioVolumeMute`, `CodeAudioVolumeUp`, `CodeAudioVolumeDown` |
| `0x85`–`0x93` | `CodeNumpadComma` (`0x85`), `CodeIntlRo` (`0x87`), `CodeKanaMode` (`0x88`), `CodeIntlYen` (`0x89`), `CodeConvert` (`0x8A`), `CodeNonConvert` (`0x8B`), `CodeLang1`–`CodeLang4` (`0x90`–`0x93`) |
| `0xE0`–`0xE7` | `CodeControlLeft`, `CodeShiftLeft`, `CodeAltLeft`, `CodeSuperLeft`, `CodeControlRight`, `CodeShiftRight`, `CodeAltRight`, `CodeSuperRight` |

---

## Pointer, Scroll & Cursors

```go [sys_input_pointer.go]
// Canonical mouse button indices
const (
	ButtonPrimary   = 0 // left
	ButtonSecondary = 1 // right
	ButtonMiddle    = 2 // middle
)

type PointerKind uint8
const (
	PointerMouse PointerKind = iota
	PointerPen
	PointerTouch
)

type ScrollPhase uint8
const (
	ScrollPhaseNone ScrollPhase = iota
	ScrollPhaseMayBegin
	ScrollPhaseBegan
	ScrollPhaseChanged
	ScrollPhaseEnded
	ScrollPhaseCancelled
)
```

### Standard `Cursor` Shapes (31 Constants)

| Category | Constants (`input.Cursor`, `uint8`) |
| :--- | :--- |
| **General & Interactive** | `CursorDefault`, `CursorPointer`, `CursorContextMenu`, `CursorHelp`, `CursorProgress`, `CursorWait`, `CursorNone` |
| **Text & Selection** | `CursorText`, `CursorVerticalText`, `CursorCell`, `CursorCrosshair` |
| **Drag & Drop** | `CursorMove`, `CursorGrab`, `CursorGrabbing`, `CursorCopy`, `CursorAlias`, `CursorNoDrop`, `CursorNotAllowed` |
| **Resize** | `CursorResizeEW`, `CursorResizeNS`, `CursorResizeNWSE`, `CursorResizeNESW`, `CursorResizeN`, `CursorResizeE`, `CursorResizeS`, `CursorResizeW`, `CursorResizeColumn`, `CursorResizeRow` |
| **Zoom & Pan** | `CursorZoomIn`, `CursorZoomOut`, `CursorAllScroll` |

---

## IME, `TextInputClient` & UTF-16 Projection

Native OS input methods (macOS `NSTextInputClient`, Windows TSF, Wayland `text-input-v3`) address document positions in **UTF-16 code units**, independent of Go's UTF-8 string storage.

### Core IME Types & UTF-16 Helpers

```go [sys_input_ime.go]
type TextInputPurpose uint8
const (
	TextPurposeNormal TextInputPurpose = iota
	TextPurposePassword
	TextPurposeEmail
	TextPurposeURL
	TextPurposeNumber
	TextPurposeSearch
	TextPurposeMultiline
)

// Half-open range in UTF-16 code units (inclusive Start, exclusive End)
type TextRange struct{ Start, End int }
func NormalizeTextRange(r TextRange) TextRange // clamps to >= 0 and ensures Start <= End

type TextSelection struct {
	Range    TextRange
	Reversed bool // true puts caret at Range.Start; false puts caret at Range.End
}
func (s TextSelection) Caret() int

// Sub-range within an active IME composition string (RUNE offsets, not UTF-16)
type CompositionClause struct {
	Start, End int
	Selected   bool
}

// Zero-allocation UTF-16 <-> UTF-8 / rune projection helpers
func UTF16Len(s string) (n int)             // counts UTF-16 code units without allocating
func RunesInUTF16(s string, units int) int  // count of runes held by the first `units` UTF-16 code units
func UTF16ByteOffset(s string, offset int) int // rounds down inside surrogate pairs; <=0 -> 0; >=len -> len(s)
```

### `TextInputState`

::param-field
+++
name = "Active"
type = "bool"
lang = "go"
default = "false"
+++
`true` when a text-accepting element holds keyboard focus.
::

::param-field
+++
name = "Purpose"
type = "TextInputPurpose"
lang = "go"
default = "TextPurposeNormal"
+++
Semantic input hint (`Normal`, `Password`, `Email`, `URL`, `Number`, `Search`, `Multiline`) forwarded to OS IMEs and virtual keyboards.
::

::param-field
+++
name = "Caret"
type = "geom.RectF"
lang = "go"
default = "zero"
+++
Window-space caret rectangle in DIPs for IME candidate window placement.
::

::param-field
+++
name = "Text / Start / End"
type = "string / int / int"
lang = "go"
default = '"" / 0 / 0'
+++
Fallback text snapshot and selection bounds when `Client == nil`.
::

::param-field
+++
name = "Client"
type = "TextInputClient"
lang = "go"
default = "nil"
+++
Live bidirectional IME client for full composition, range queries, and hit-testing.
::

::param-field
+++
name = "NoInputMethod"
type = "bool"
lang = "go"
default = "false"
+++
Disables OS input method composition (e.g., for password fields or raw key-capture controls).
::

### `input.TextInputClient` :badge[Frozen 1.x]{variant="accent"} :badge[UI Thread Only]{variant="warning"}

All eight methods are called **synchronously on the main thread**. All offsets and ranges are **absolute UTF-16 document code-unit offsets**, including any active marked (preedit) text. This method set is **frozen for 1.x** — future IME capabilities (such as reconversion or clause styling) will be queried via optional side-interfaces rather than added here.

::param-field
+++
name = "TextForRange"
type = "func(r TextRange) (string, TextRange)"
lang = "go"
+++
Returns the UTF-8 substring for requested UTF-16 range `r` and the clamped actual UTF-16 range returned.
::

::param-field
+++
name = "Selection"
type = "func() TextSelection"
lang = "go"
+++
Returns the primary selection in UTF-16 offsets and direction (`Reversed` puts `Caret()` at `Range.Start`).
::

::param-field
+++
name = "MarkedRange"
type = "func() (TextRange, bool)"
lang = "go"
+++
Returns the active IME preedit/composition UTF-16 range and `true`, or `(TextRange{}, false)` when idle.
::

::param-field
+++
name = "ReplaceText"
type = "func(r *TextRange, text string)"
lang = "go"
+++
Commits `text`, replacing `*r` when non-nil, or replacing the active marked range if present, otherwise the current selection.
::

::param-field
+++
name = "SetMarkedText"
type = "func(r *TextRange, text string, sel TextRange)"
lang = "go"
+++
Replaces `*r` (or marked range, else selection) with live preedit `text`, marks the inserted range, and sets selection to `sel` relative to the marked text.
::

::param-field
+++
name = "UnmarkText"
type = "func()"
lang = "go"
+++
Commits any active preedit text in place and clears the marked range.
::

::param-field
+++
name = "BoundsForRange"
type = "func(r TextRange) (geom.RectF, TextRange, bool)"
lang = "go"
+++
Returns the window-space DIP bounding box of UTF-16 range `r` (used to position IME candidate windows), the actual range measured, and whether it is visible/available.
::

::param-field
+++
name = "IndexForPoint"
type = "func(x, y float64) (int, bool)"
lang = "go"
+++
Maps window-space DIP point `(x, y)` to the nearest absolute UTF-16 document offset.
::

---

## Accessibility Vocabulary (`Access*`)

Mapped by Etch's OS drivers to macOS NSAccessibility (`AX*`), Windows UI Automation (`UIA_*`), and Linux AT-SPI. Attach to `ui.Node` via `h.Access(...)`, `h.UpdateAccess(...)`, or `h.AccessVirtual(...)` ([Core Input & Accessibility](/reference/core/input-focus-and-access)).

### `AccessRole` (63 Constants) & Role Classification Helpers

```go [sys_input_access_helpers.go]
func (r AccessRole) Tabular() bool             // true for RoleTable, RoleGrid, RoleTreeGrid
func (r AccessRole) Ranged() bool              // true for RoleSlider, RoleProgress, RoleMeter, RoleStepper
func (r AccessRole) Live() (live string, atomic bool)
// Exact Live() returns:
//   RoleStatus -> ("polite", true)
//   RoleLog    -> ("polite", false)
//   RoleAlert  -> ("assertive", true)
//   RoleTimer & all other roles -> ("", false)
```

| Category | Constants (`input.AccessRole`, `uint8`) |
| :--- | :--- |
| **Structure & Document** | `RoleGroup`, `RoleText`, `RoleHeading` (uses `Level` 1..N), `RoleImage`, `RoleScroll`, `RoleSeparator`, `RoleArticle`, `RoleDeletion`, `RoleInsertion` |
| **Buttons & Links** | `RoleButton`, `RoleLink`, `RoleToggleButton` (`AccessChecked` when pressed), `RolePopUpButton`, `RoleMenuButton`, `RoleDisclosure` (`AccessExpanded`), `RoleColorWell` (`Value` = color) |
| **Selection & Form Controls** | `RoleCheckBox`, `RoleRadio`, `RoleRadioGroup`, `RoleSwitch`, `RoleTextField`, `RoleComboBox` (`AccessExpanded` while popup shown) |
| **Ranged (`Ranged() == true`)** | `RoleSlider`, `RoleProgress`, `RoleMeter`, `RoleStepper` (all carry `Min`, `Max`, `Now`) |
| **Lists, Trees & Tabular (`Tabular() == true`)** | `RoleList`, `RoleListItem`, `RoleTree`, `RoleTreeItem`, `RoleTable`, `RoleGrid`, `RoleTreeGrid`, `RoleRow`, `RoleCell`, `RoleColumnHeader`, `RoleRowHeader` |
| **Tabs, Toolbars & Splitters** | `RoleTabList`, `RoleTab`, `RoleTabPanel`, `RoleToolbar`, `RoleSplitter` |
| **Menus** | `RoleMenu`, `RoleMenuBar`, `RoleMenuItem`, `RoleMenuItemCheckBox`, `RoleMenuItemRadio` |
| **Overlays & Dialogs** | `RoleDialog`, `RoleAlertDialog`, `RolePopup`, `RoleTooltip` |
| **Landmarks** | `RoleMain`, `RoleBanner`, `RoleContentInfo`, `RoleComplementary`, `RoleNavigation`, `RoleSearch`, `RoleRegion` (landmark with name), `RoleForm` (landmark when named, group otherwise) |
| **Live Regions** | `RoleStatus` (`polite`, atomic), `RoleLog` (`polite`, incremental), `RoleAlert` (`assertive`, atomic), `RoleTimer` (read on navigation) |

### `AccessStates` (22-Bit Mask)

| Bit Flag (`input.AccessStates`, `uint32`) | Semantics |
| :--- | :--- |
| `AccessFocusable`, `AccessDisabled`, `AccessReadOnly`, `AccessOffscreen`, `AccessBusy` | Interactive availability, visibility outside scroll viewport, and `aria-busy` loading state. |
| `AccessChecked`, `AccessMixed`, `AccessSelected`, `AccessSelectable`, `AccessMultiselectable` | Toggle/choice states (`AccessChecked` marks the chosen item in tabs, trees, and `AccessSelectable` lists/tables; `AccessMixed` is indeterminate). |
| `AccessExpanded`, `AccessExpandable` | Disclosure/combo/tree expansion state (`AccessExpandable` indicates expandable tree node). |
| `AccessMultiline`, `AccessPassword`, `AccessSearch`, `AccessInvalid` | Text field and validation (`aria-invalid`) traits. |
| `AccessSortAscending`, `AccessSortDescending`, `AccessSortOther` | Table/grid column header sort state (`aria-sort`). |
| `AccessVertical`, `AccessHorizontal` | Explicit orientation (`aria-orientation`; sliders/separators with neither default to horizontal; other roles have no orientation). |
| `AccessSegment` | Marks segments in a segmented control or toggle group (AppKit `AXSegment`). |

### Popup, Current & AutoComplete Enums

| Type | Constants | `String()` Output (WAI-ARIA Attribute Value) |
| :--- | :--- | :--- |
| `AccessPopup` (`uint8`) | `PopupNone`, `PopupMenu`, `PopupListBox`, `PopupTree`, `PopupGrid`, `PopupDialog` | `""`, `"menu"`, `"listbox"`, `"tree"`, `"grid"`, `"dialog"` (`aria-haspopup`) |
| `AccessCurrent` (`uint8`) | `CurrentNone`, `CurrentItem`, `CurrentPage`, `CurrentStep`, `CurrentLocation`, `CurrentDate`, `CurrentTime` | `""`, `"true"`, `"page"`, `"step"`, `"location"`, `"date"`, `"time"` (`aria-current`) |
| `AccessAutoComplete` (`uint8`) | `AutoCompleteNone`, `AutoCompleteInline`, `AutoCompleteList`, `AutoCompleteBoth` | `""`, `"inline"`, `"list"`, `"both"` (`aria-autocomplete`) |

### `AccessActions` (9 Flags), `AccessActionKind` (11 Kinds) & `AccessActionEvent`

```go [sys_input_access_actions.go]
// Advertised action bitmask (9 bits)
type AccessActions uint32
const (
	ActionPress AccessActions = 1 << iota
	ActionFocus
	ActionIncrement
	ActionDecrement
	ActionSetValue
	ActionScrollIntoView
	ActionExpand
	ActionCollapse
	ActionShowMenu
)

// Dispatched accessibility action kinds (11 values)
type AccessActionKind uint8
const (
	AccessPress AccessActionKind = iota
	AccessFocus
	AccessIncrement
	AccessDecrement
	AccessSetValue
	AccessScrollIntoView
	AccessExpand
	AccessCollapse
	AccessSelectText // selects runes [From, To) of text field Value
	AccessInsertText // replaces selection (or inserts at caret) with Text
	AccessShowMenu
)

type AccessActionEvent struct {
	Text     string // payload for AccessSetValue / AccessInsertText
	From, To int    // rune offsets for AccessSelectText
}
```

### Rich Text Geometry & Run Attributes

```go [sys_input_access_text.go]
// Line box geometry for text field Value (DIPs relative to surface)
type AccessLineBox struct {
	Line   int        // 0-based line index (count of preceding '\n')
	Count  int        // lines represented (0 means 1; >1 for collapsed folds/diff separators)
	Bounds geom.RectF // full wrapped line box in surface DIPs
}

// Styled run within text field Value (Start/End are RUNE offsets)
type AccessTextRun struct {
	Family        string   // "" for system font
	Link          string   // target URL if linked
	Start, End    int      // rune offsets into Value
	Weight        int      // 100..900 (0 = 400)
	Heading       int      // heading level >= 1 (0 = body paragraph)
	Size          float32  // DIPs (0 = field default)
	Color         [4]uint8 // RGBA (transparent = unset)
	Background    [4]uint8 // RGBA (transparent = unset)
	Italic        bool
	Underline     bool
	Strikethrough bool
}
```

---

## Invariants & Anti-Patterns

- **Never mix UTF-16, UTF-8 byte, and rune offsets:**
  - `TextInputClient`, `TextRange`, `TextSelection`: **UTF-16 code units** (use `UTF16Len`, `UTF16ByteOffset`, `RunesInUTF16` — surrogate pairs like emoji are 2 UTF-16 units, 1 rune, 4 UTF-8 bytes!).
  - `CompositionClause`, `AccessTextRun.{Start,End}`, `AccessActionEvent.{From,To}`: **rune offsets**.
  - `sys/spelling.Issue.{From,To}`: **UTF-8 byte offsets**.
- **Honor `nil` replacement range in `TextInputClient`:** Both `ReplaceText(nil, s)` and `SetMarkedText(nil, s, sel)` mean "replace the active marked range if present, otherwise the current selection."
- **Do not hardcode `ModCtrl` or `ModSuper` for portable shortcuts:** Always compare against `input.ModPrimary` so macOS uses Command (:kbd[⌘]) and Windows/Linux use :kbd[Ctrl].
- **Use `Key` for shortcuts and `KeyCode` for physical layout-independent positions:** Checking `KeyCode` for `"S"` breaks Dvorak/Colemak users trying to save; checking `Key` for WASD game movement breaks AZERTY users.
- **Note the `AccessActions` vs. `AccessActionKind` asymmetry:** `AccessSelectText` and `AccessInsertText` are valid `AccessActionKind` events on text fields even though they do not have separate `Action*` mask bits.

## Verification Hooks (`etch ctl` & `ui/uitest`)

- **Live focus & IME probing:** Run `go tool etch ctl focus` to inspect the active focused element, key, and `TextInputState`, and inject synthetic input with `go tool etch ctl input key primary+s`, `ctl input type "hello"`, or `ctl input log`. See [`etch ctl` Reference](/reference/tooling/ctl).
- **Headless input, IME & accessibility testing (`ui/uitest`):**
  - Keyboard & pointer: `tv.PressKey(input.KeyS, input.ModPrimary)`, `tv.KeyDown`, `tv.KeyUp`, `tv.Tab`, `tv.TypeText`, `tv.TypeInto`, `tv.Cursor()`.
  - IME state: `tv.TextInputState()` returns the live `input.TextInputState` (including `Client`, `Caret`, `Purpose`, `Active`).
  - Accessibility tree & actions: `tv.AccessTree()`, `tv.FindByRole(input.RoleButton, "Save")`, `tv.DispatchAccessAction(node, input.AccessPress, input.AccessActionEvent{})`. See [`ui/uitest` Reference](/reference/tooling/uitest).
