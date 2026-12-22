+++
title = "kit/edit Reference"
nav_title = "kit/edit"
description = "Exhaustive API reference for ekesti.dev/etch/kit/edit: TextBuffer (UTF-16/IME, undo/redo, 4096/16 KB promotion), L1 sparse caret blink, TextInput (RenderText vs Render), TextArea, NumberInput, and keyboard shortcuts."
+++

# `kit/edit`

`import "ekesti.dev/etch/kit/edit"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[UTF-16 IME]{variant="info"} :badge[UI thread only]{variant="warning"}

Headless `gfx/text`-backed text editing primitives implementing [`input.TextInputClient`](/reference/platform/input-and-a11y) with UTF-16 IME composition, word/line/grapheme navigation, undo/redo coalescing, L1 sparse caret blinking, clipboard and context-menu integration, and numeric stepper/scrubbing fields.

## When to Choose Each Primitive

| Need | Primitive | Pattern | Key Characteristics |
| :--- | :--- | :--- | :--- |
| Single-line form input, search box, password field | `TextInput` | Direct Node (`Row`) | Horizontal scroll (`ScrollX`), :kbd[Enter] submits (`OnSubmit`), optional `Password` masking (`'•'`), `RenderText` vs `Render` |
| Multi-line notes, comments, code/document editor | `TextArea` | Direct Node (`Box`) | Soft wrap (or `NoWrap`), `AcceptTab`, GPU `Scroll`, :kbd[⌘]/:kbd[Ctrl]+:kbd[Enter] submits, auto-promotes at `4096` UTF-16 / `16 KB` |
| Numeric value with +/- steppers, wheel, or drag scrub | `NumberInput` | Lazy `*Parts` | `RoleStepper`, `HasMin`/`HasMax`/`HasPrecision`, blur clamping, `ScrubHandle()` horizontal drag |
| Shared programmatic buffer, transactions, or custom editor | `TextBuffer` (`NewTextBuffer` / `UseTextBuffer`) | Controller | Reusable `input.TextInputClient`; attach to `TextInput`/`TextArea` via `opts.Buffer` without clobbering caller fields |
| Highlight tokens / override `Access` on `TextInput` without rewriting caret/IME | `TextInputOpts.RenderText` | Hook | Replaces only the text node (e.g. `ui.RichText` or `RoleComboBox`) while preserving selection rects, IME underlines, `ScrollX`, caret blink, and `OnTextLayout` |
| Full custom chrome & layout inside `TextInput`/`TextArea` | `TextInputOpts.Render` / `TextAreaOpts.Render` | Hook | Replaces the entire inner renderer; caller **must** wire `st.OnTextLayout` and bind `st.CaretOpacity` |

## Runtime Contracts: L1 Sparse Caret Blink & Large-Doc Promotion

### L1 Sparse Caret Blink (`530 ms`)

Both `TextInput` and `TextArea` animate caret opacity purely in L1 via `ui.Tween`:

- **Period & curve:** `caretBlinkInterval = 530ms`, creating a repeating step tween (`Duration: 2 * 530ms`, `Repeat: -1`, `CurveKind: motion.CurveStep`) exposed as `CaretOpacity ui.Channel`.
- **Zero L2/scene churn:** Between toggles, `rt.Surface` reports `HasImmediateMotion == false` and arms a single sparse `NextWake` timer; blinking off and on produces **0 Elem replacements, 0 scene-item count changes, and 0 offscreen layers**.
- **Pause & reset rules:** Blinking holds solid (`1.0`, no wakeups) while a selection is active (`HasSelection()`), while pointer-dragging (`dragActive`), or when `c.Env().Preferences.ReduceMotion` is true. Blur or `Disabled: true` sets `CaretVisible = false`, returns `ui.ConstChannel(0)`, and releases the L1 channel. Every edit or caret movement increments `blinkResetSeq`, resetting the caret solid for a full `530ms`.

### Large-Document Auto-Promotion (`4096` UTF-16 & `16 KB`)

Unmasked multiline `TextArea` buffers scale smoothly from small inputs to large documents without API changes:

| Document Size (Unmasked Multiline) | Text Rendering Path | Shaping / Hit-Test Path |
| :--- | :--- | :--- |
| `< 4096` UTF-16 code units | `ui.Text` | Single `*text.Layout` |
| `>= 4096` UTF-16 code units (`buf.Len() >= 4096`) | Incremental `ui.TextSource` (rope-backed `text.Source`) | Single `*text.Layout` (until `16 KB`) |
| `>= 16 KB` (`16 * 1024` UTF-16 units) with `\n` | Incremental `ui.TextSource` | Paragraph-cached `text.DocLayout` (`doc.SyncSource()`) for `BoundsForRange`, `LineBoxes`, and vertical/horizontal movement |

### External `Buffer` Ownership (`bufOwnership`)

Passing an external `*TextBuffer` via `TextInputOpts.Buffer` or `TextAreaOpts.Buffer` never clobbers caller-configured fields (`ReadOnly`, `MaxLength`, `MaskChar`, `Filter`, `OnChange`): only fields explicitly set in `opts` override the buffer, and if `opts` later stops setting a field, the prior caller value is restored.

### IME & UTF-16 Contract

- `TextBuffer` implements [`input.TextInputClient`](/reference/platform/input-and-a11y). All OS IME APIs (`Selection`, `MarkedRange`, `SetMarkedText`, `UnmarkText`, `ReplaceText`, `TextForRange`, `BoundsForRange`, `IndexForPoint`) use **UTF-16 code-unit offsets** (`Len()`), while Go callers working with runes can use `RuneCount()`, `RuneSelection()`, `DirectedRuneSelection()`, `SetSelectionRunes`, `RuneToUTF16`, and `UTF16ToRune`.
- IME commits collapse into a single undo step; active marked ranges render via `MarkedRects` (scrolled content-local DIPs).
- `Password: true` (on `TextInputOpts`) defaults `MaskChar` to `'•'`, sets `input.AccessPassword`, and blocks Cut/Copy while preserving real `Text()` for submission.
- Built-in edit context menus mount at `ZOrder: 30000` (using `overlay.EditMenuItems`). Set `RenderContextMenu` to replace both the drawn menu and native macOS popup; `TextContextMenuParts.MenuOpts()` returns pre-filled `overlay.PopupContextMenuOpts`.

## Key Options

### `TextBuffer` Exported Fields

::param-field
+++
name = "Multiline"
type = "bool"
lang = "go"
default = "false"
+++
Normalizes `\r\n` and `\r` to `\n`; strips newlines when `false`.
::

::param-field
+++
name = "ReadOnly"
type = "bool"
lang = "go"
default = "false"
+++
Blocks mutating edits while preserving focus, selection, navigation, and Copy.
::

::param-field
+++
name = "MaxLength"
type = "int"
lang = "go"
default = "0 (unlimited)"
+++
Maximum buffer length measured in Unicode runes.
::

::param-field
+++
name = "MaskChar"
type = "rune"
lang = "go"
default = "0"
+++
Non-zero rune masks `DisplayText()` (e.g. `'•'`) while preserving real `Text()`.
::

::param-field
+++
name = "MaxUndo"
type = "int"
lang = "go"
default = "100 (0 -> 100; < 0 disables undo)"
+++
Maximum undo history entries. Contiguous single-character edits coalesce automatically; wrap batch mutations in `BeginTransaction()` / `CommitHistory()`.
::

::param-field
+++
name = "Filter / OnChange"
type = "func(string) string / func(string)"
lang = "go"
+++
Transforms incoming text before insertion and fires on every mutating change (suppressed by `SetTextSilent`).
::

### `TextInputOpts` & `TextAreaOpts`

::param-field
+++
name = "RenderText"
type = "func(c *ui.Ctx, st TextInputRenderState) ui.Node"
lang = "go"
+++
`TextInputOpts` only. Customizes only the text leaf (return a non-zero `ui.Node` to replace default `ui.Text`, or zero `ui.Node{}` to keep it) while preserving selection rectangles, IME underlines, `TranslateX(-ScrollX)`, `CaretOpacity`, and `OnTextLayout`. Ignored when `Render` is set.
::

::param-field
+++
name = "Render"
type = "func(c *ui.Ctx, st TextInputRenderState) / func(c *ui.Ctx, st TextAreaRenderState)"
lang = "go"
+++
Replaces the entire inner renderer. Must attach `st.OnTextLayout` to the text node's `.OnLayout` so caret, selection, IME candidate window placement, and pointer hit-testing stay aligned.
::

::param-field
+++
name = "AcceptTab / NoWrap / Scroll"
type = "bool / bool / *ui.ScrollState"
lang = "go"
default = "false / false / nil"
+++
`TextAreaOpts` only. `AcceptTab` inserts literal `\t` instead of moving focus; `NoWrap` disables soft line wrapping; `Scroll` attaches GPU scrolling that automatically follows the caret.
::

::param-field
+++
name = "Purpose / Password / MaskChar"
type = "input.TextInputPurpose / bool / rune"
lang = "go"
+++
`TextInputOpts` only. Hints OS virtual keyboards/IME/AT (`TextPurposeSearch`, `TextPurposeEmail`, `TextPurposePassword`, etc.); `Password: true` masks display text and blocks Cut/Copy.
::

::param-field
+++
name = "ReadClipboard / WriteClipboard"
type = "func() string / func(string)"
lang = "go"
+++
Optional clipboard overrides (defaults to `sys/clipboard`; useful for deterministic headless tests or sandboxed fields).
::

### `NumberInputOpts`

::param-field
+++
name = "Min / Max / HasMin / HasMax"
type = "float64 / float64 / bool / bool"
lang = "go"
+++
Bounds are active when non-zero OR when `HasMin`/`HasMax` is `true` (required to clamp explicitly at `0`).
::

::param-field
+++
name = "Step / LargeStep"
type = "float64"
lang = "go"
default = "1 / 10 * Step"
+++
Increment for :kbd[↑]/:kbd[↓] (`Step`) and :kbd[PageUp]/:kbd[PageDown] (`LargeStep`). :kbd[Home]/:kbd[End] jump to `Min`/`Max` when bounded.
::

::param-field
+++
name = "Precision / HasPrecision"
type = "int / bool"
lang = "go"
default = "auto"
+++
Fixed decimal places (`HasPrecision: true, Precision: 0` formats integers without decimals).
::

::param-field
+++
name = "NoClampOnBlur / AllowWheel / AllowScrub / ScrubSensitivity"
type = "bool / bool / bool / float64"
lang = "go"
default = "false / false / false / 4 DIPs/step"
+++
By default blur reverts invalid text and clamps to `[Min, Max]`. `AllowWheel` steps on scroll wheel while focused. `AllowScrub` enables horizontal pointer dragging on `p.ScrubHandle()` (which is `.Collapsed()` when `AllowScrub == false`); hold :kbd[Shift] for `LargeStep` or :kbd[Alt] for `0.1 * Step`.
::

::param-field
+++
name = "Format / Parse / ValueText / OnChange"
type = "funcs"
lang = "go"
+++
Custom display formatting, text parsing, spoken AT value text, and numeric change callback. With a `nil` `render`, `NumberInput` builds `DecrementBtn`, `Input`, `IncrementBtn` in order.
::

## Platform Keyboard Shortcuts (`TextInput` & `TextArea`)

| Action | macOS | Windows / Linux |
| :--- | :--- | :--- |
| Character move / extend | :kbd[←] / :kbd[→] (+ :kbd[⇧] extend) | :kbd[←] / :kbd[→] (+ :kbd[⇧] extend) |
| Line move (multiline) | :kbd[↑] / :kbd[↓] (+ :kbd[⇧] extend) | :kbd[↑] / :kbd[↓] (+ :kbd[⇧] extend) |
| Word move / delete | :kbd[⌥] :kbd[←] / :kbd[→], :kbd[⌥] :kbd[Backspace] / :kbd[Delete] | :kbd[Ctrl] :kbd[←] / :kbd[→], :kbd[Ctrl] :kbd[Backspace] / :kbd[Delete] |
| Line start / end | :kbd[⌘] :kbd[←] / :kbd[→], :kbd[Home] / :kbd[End] | :kbd[Home] / :kbd[End] |
| Document start / end | :kbd[⌘] :kbd[↑] / :kbd[↓], :kbd[⌘] :kbd[Home] / :kbd[End] | :kbd[Ctrl] :kbd[Home] / :kbd[End] |
| Emacs bindings | :kbd[Ctrl] :kbd[A] (line start), :kbd[E] (line end), :kbd[B] (left), :kbd[F] (right), :kbd[P] (up/home), :kbd[N] (down/end), :kbd[D] (delete fwd), :kbd[H] (backspace), :kbd[K] (kill to line end) | — |
| Cut / Copy / Paste / Select All | :kbd[⌘] :kbd[X] / :kbd[C] / :kbd[V] / :kbd[A] | :kbd[Ctrl] :kbd[X] / :kbd[C] / :kbd[V] / :kbd[A] |
| Undo / Redo | :kbd[⌘] :kbd[Z] / :kbd[⌘] :kbd[⇧] :kbd[Z] | :kbd[Ctrl] :kbd[Z] / :kbd[Ctrl] :kbd[⇧] :kbd[Z] / :kbd[Ctrl] :kbd[Y] |
| Submit / Cancel | :kbd[Enter] (`TextInput`) · :kbd[⌘] :kbd[Enter] (`TextArea`) · :kbd[Esc] (`OnCancel`) | :kbd[Enter] (`TextInput`) · :kbd[Ctrl] :kbd[Enter] (`TextArea`) · :kbd[Esc] (`OnCancel`) |
| Context menu | Right-click, :kbd[Ctrl]+Click, :kbd[⇧] :kbd[F10], `KeyContextMenu` | Right-click, :kbd[⇧] :kbd[F10], `KeyContextMenu` |

## Exhaustive API Surface

```go [kit_edit.go]
package edit // import "ekesti.dev/etch/kit/edit"

// Widget Functions
func TextInput(c *ui.Ctx, value *ui.State[string], opts ...TextInputOpts) ui.Node
func TextArea(c *ui.Ctx, value *ui.State[string], opts ...TextAreaOpts) ui.Node
func NumberInput(c *ui.Ctx, value *ui.State[float64], render func(c *ui.Ctx, parts NumberInputParts), opts ...NumberInputOpts) ui.Node

// TextBuffer (implements input.TextInputClient)
type TextBuffer struct {
	Multiline bool
	ReadOnly  bool
	MaxLength int  // max runes; 0 = unlimited
	MaskChar  rune // non-zero masks DisplayText while preserving real Text
	MaxUndo   int  // 0 defaults to 100; <0 disables undo
	Filter    func(string) string
	OnChange  func(string)
	// unexported fields
}

func NewTextBuffer(initial string) *TextBuffer
func UseTextBuffer(c *ui.Ctx, initial string) *TextBuffer

// State & Inspection
func (b *TextBuffer) BindState(st *ui.State[string])
func (b *TextBuffer) SyncFromState(placeholder string)
func (b *TextBuffer) Text() string
func (b *TextBuffer) DisplayText() string
func (b *TextBuffer) SetText(v string)
func (b *TextBuffer) SetTextSilent(v string)
func (b *TextBuffer) Clear()
func (b *TextBuffer) Len() int       // UTF-16 code units
func (b *TextBuffer) RuneCount() int // Unicode runes

// Editing & Undo/Redo
func (b *TextBuffer) Insert(txt string)
func (b *TextBuffer) Backspace()
func (b *TextBuffer) DeleteForward()
func (b *TextBuffer) DeleteWordBackward()
func (b *TextBuffer) DeleteWordForward()
func (b *TextBuffer) ReplaceText(r *input.TextRange, txt string)
func (b *TextBuffer) BeginTransaction()
func (b *TextBuffer) CommitHistory()
func (b *TextBuffer) Undo() bool
func (b *TextBuffer) Redo() bool
func (b *TextBuffer) CanUndo() bool
func (b *TextBuffer) CanRedo() bool

// Selection & Navigation
func (b *TextBuffer) HasSelection() bool
func (b *TextBuffer) SelectedText() string
func (b *TextBuffer) Selection() input.TextSelection
func (b *TextBuffer) RuneSelection() [2]int
func (b *TextBuffer) DirectedRuneSelection() (anchor, caret int)
func (b *TextBuffer) SetSelection(anchor, caret int)
func (b *TextBuffer) SetSelectionRunes(anchor, caret int)
func (b *TextBuffer) SetSelectionWithAffinity(anchor, caret int, aff text.Affinity)
func (b *TextBuffer) SelectAll()
func (b *TextBuffer) SelectWordAt(utf16Idx int)
func (b *TextBuffer) SelectLineAt(utf16Idx int)
func (b *TextBuffer) MoveLeft(extend bool)
func (b *TextBuffer) MoveRight(extend bool)
func (b *TextBuffer) MoveUp(extend bool)
func (b *TextBuffer) MoveDown(extend bool)
func (b *TextBuffer) MoveLines(delta int, extend bool)
func (b *TextBuffer) MoveHome(extend bool)
func (b *TextBuffer) MoveEnd(extend bool)
func (b *TextBuffer) MoveDocStart(extend bool)
func (b *TextBuffer) MoveDocEnd(extend bool)
func (b *TextBuffer) MoveWordLeft(extend bool)
func (b *TextBuffer) MoveWordRight(extend bool)

// IME & UTF-16 Conversion
func (b *TextBuffer) MarkedRange() (input.TextRange, bool)
func (b *TextBuffer) UnmarkText()
func (b *TextBuffer) SetMarkedText(r *input.TextRange, txt string, sel input.TextRange)
func (b *TextBuffer) TextForRange(r input.TextRange) (string, input.TextRange)
func (b *TextBuffer) RuneToUTF16(runeIdx int) int
func (b *TextBuffer) UTF16ToRune(utf16Idx int) int

// Layout & Hit-Testing
func (b *TextBuffer) SetLayout(lay *text.Layout, scrollX, scrollY, lineHeight float32)
func (b *TextBuffer) SetOrigin(ox, oy float32)
func (b *TextBuffer) SetCharAdvance(adv float32)
func (b *TextBuffer) CaretRect() geom.RectF
func (b *TextBuffer) SelectionRects() []geom.RectF
func (b *TextBuffer) MarkedRects() []geom.RectF
func (b *TextBuffer) LineCount() int
func (b *TextBuffer) LineBoxes(originX, originY float64) []input.AccessLineBox
func (b *TextBuffer) IndexForLocalPoint(x, y float32) int
func (b *TextBuffer) IndexForPoint(x, y float64) (int, bool)
func (b *TextBuffer) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool)

// Context Menu & Input/Area/Number Types
type TextContextMenuParts struct {
	Open         *ui.State[bool]
	IsOpen       bool
	X, Y         float32
	Target       *ui.Ref
	TargetBounds geom.RectF
	Items        []overlay.MenuItem // nil while closed
	CanCommand   func(cmd string) bool
	RunCommand   func(cmd string)
}
func (p TextContextMenuParts) MenuOpts() overlay.PopupContextMenuOpts

type TextInputOpts struct {
	Buffer           *TextBuffer
	Purpose          input.TextInputPurpose
	Dir              ui.Dir
	Placeholder      string
	Style            text.Style
	TextColor        ui.Color
	PlaceholderColor ui.Color
	CaretColor       ui.Color
	SelectionColor   ui.Color
	Disabled         bool
	ReadOnly         bool
	Invalid          bool
	MaxLength        int
	Password         bool
	MaskChar         rune
	Filter           func(string) string
	Label            string
	Description      string
	TestID           string
	DescribedBy      []*ui.Ref
	ErrorMessage     []*ui.Ref
	OnChange         func(string)
	OnSubmit         func(string)
	OnCancel         func()
	OnFocus          func(visible bool)
	OnBlur           func()
	OnKeyDown        func(*ui.InputEvent)
	OnTextInput      func(*ui.InputEvent)
	ReadClipboard    func() string
	WriteClipboard   func(string)
	Render           func(c *ui.Ctx, st TextInputRenderState)
	RenderText       func(c *ui.Ctx, st TextInputRenderState) ui.Node
	RenderContextMenu func(c *ui.Ctx, p TextContextMenuParts)
}

type TextInputRenderState struct {
	Handle         ui.Node
	Text           string
	DisplayText    string
	Placeholder    string
	Empty          bool
	Focused        bool
	CaretVisible   bool
	CaretOpacity   ui.Channel
	Selection      input.TextRange
	RuneSelection  [2]int
	CaretRect      geom.RectF
	ScrollX        float32
	SelectionRects []geom.RectF
	MarkedRange    input.TextRange
	MarkedRects    []geom.RectF
	HasMarked      bool
	Disabled       bool
	ReadOnly       bool
	Invalid        bool
	Buffer         *TextBuffer
	OnTextLayout   func(bounds geom.RectF)
}

type TextAreaOpts struct {
	Buffer            *TextBuffer
	Dir               ui.Dir
	Placeholder       string
	Style             text.Style
	TextColor         ui.Color
	PlaceholderColor  ui.Color
	CaretColor        ui.Color
	SelectionColor    ui.Color
	Disabled          bool
	ReadOnly          bool
	Invalid           bool
	MaxLength         int
	AcceptTab         bool
	NoWrap            bool
	Scroll            *ui.ScrollState
	Filter            func(string) string
	Label             string
	Description       string
	TestID            string
	DescribedBy       []*ui.Ref
	ErrorMessage      []*ui.Ref
	OnChange          func(string)
	OnSubmit          func(string) // Cmd/Ctrl+Enter
	OnCancel          func()
	OnFocus           func(visible bool)
	OnBlur            func()
	OnKeyDown         func(*ui.InputEvent)
	OnTextInput       func(*ui.InputEvent)
	ReadClipboard     func() string
	WriteClipboard    func(string)
	Render            func(c *ui.Ctx, st TextAreaRenderState)
	RenderContextMenu func(c *ui.Ctx, p TextContextMenuParts)
}

type TextAreaRenderState struct {
	Handle         ui.Node
	Text           string
	DisplayText    string
	Placeholder    string
	Empty          bool
	Focused        bool
	CaretVisible   bool
	CaretOpacity   ui.Channel
	Selection      input.TextRange
	RuneSelection  [2]int
	CaretRect      geom.RectF
	ScrollX        float32
	ScrollY        float32
	SelectionRects []geom.RectF
	MarkedRange    input.TextRange
	MarkedRects    []geom.RectF
	HasMarked      bool
	Disabled       bool
	ReadOnly       bool
	Invalid        bool
	LineCount      int
	LineBoxes      []input.AccessLineBox
	Buffer         *TextBuffer
	OnTextLayout   func(bounds geom.RectF)
}

type NumberInputOpts struct {
	Min, Max         float64
	HasMin, HasMax   bool
	Step, LargeStep  float64
	Precision        int
	HasPrecision     bool
	Disabled         bool
	ReadOnly         bool
	Invalid          bool
	NoClampOnBlur    bool
	AllowWheel       bool
	AllowScrub       bool
	ScrubSensitivity float64
	Style            text.Style
	TextColor        ui.Color
	Placeholder      string
	Label            string
	Description      string
	TestID           string
	DescribedBy      []*ui.Ref
	ErrorMessage     []*ui.Ref
	ValueText        func(float64) string
	Format           func(float64) string
	Parse            func(string) (float64, bool)
	OnChange         func(float64)
}

type NumberInputParts struct {
	Root         ui.Node
	Input        func() ui.Node
	IncrementBtn func() ui.Node
	DecrementBtn func() ui.Node
	ScrubHandle  func() ui.Node
	Text         *ui.State[string]
	Value        float64
	CanIncrement bool
	CanDecrement bool
	Scrubbing    bool
}
```

## Invariants & Anti-Patterns

- **Never forget `st.OnTextLayout` in a custom `Render` callback.** Without attaching `st.OnTextLayout` to the text node's `.OnLayout`, caret rects, selection highlights, pointer click hit-testing, and OS IME candidate positioning drift out of sync. Prefer `RenderText` on `TextInput` whenever you only need custom text styling or `ui.RichText`.
- **Never confuse UTF-16 offsets with Go byte or rune offsets.** Surrogate pairs (emoji, supplementary CJK) take 2 UTF-16 code units for 1 rune and 4 UTF-8 bytes. Use `RuneToUTF16` / `UTF16ToRune` or `RuneSelection()` / `SetSelectionRunes()` whenever bridging Go rune indices and `input.TextRange`.
- **Always bound `TextArea` height when passing `Scroll`.** Because `.Scroll()` exposes `1e6` DIPs along the scroll axis ([`/reference/core/layout`](/reference/core/layout)), an unbounded `TextArea` will expand instead of scrolling.
- **Do not read `value.Get(c)` in the parent scope just to mirror `TextInput`.** `TextInput` and `TextArea` isolate `value.Get(c)` inside an inner scope so steady typing triggers zero parent rebuilds.
- **Set `HasMin`/`HasMax`/`HasPrecision` for explicit `0`.** Passing `Min: 0` without `HasMin: true` leaves the lower bound unbounded on `NumberInput`.
- **Do not animate caret blink with `c.WakeAfter` or `ui.State[bool]`.** Bind `st.CaretOpacity` via `caret.Bind().Opacity(st.CaretOpacity)` so caret blinking runs in L1 with sparse wakeups and zero L2 rebuilds.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Drive editing with `tv.TypeInto(testID, "hello")`, `tv.PressKey(input.KeyBackspace, 0)`, `tv.ClickTestID(...)`, and inspect live IME state with `tv.TextInputState()` (selection, marked range, purpose, text).
  - Verify L1 caret blink idle contract: advance `tv.StepFrame(530 * time.Millisecond)` and check `tv.IdleStatus()` confirms sparse wake scheduling and `tv.AssertNoDevWarnings()`.
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'focus' 'audit idle' 'warnings'` to confirm focused text fields hold zero continuous 60 Hz wakeups during caret blink holds.

Related: [Text Editing Guide](/guides/kit/edit) · [Core Text & `gfx/text`](/reference/core/text) · [Input & IME Reference](/reference/platform/input-and-a11y) · [Headless Kit Reference](/reference/kit).
