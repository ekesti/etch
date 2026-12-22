+++
title = "Input, Focus, and Accessibility Reference"
nav_title = "Input, Focus, and Accessibility"
description = "Complete API reference for ui.Input, InputEvent, shorthand handlers, hit modifiers, OnWindowShortcut, FocusNode/FocusOpts (Quiet/FocusVisible), TextInputOpts IME, DragSource/DropTarget, and ui.Access/AccessVirtual."
+++

# Input, Focus, and Accessibility Reference

`import "ekesti.dev/etch/ui"` · :badge[L2]{variant="info"} :badge[L1]{variant="tip"} (hit routing) :badge[UI thread only]{variant="warning"}

Pointer, wheel, zoom, keyboard, shortcut, focus, IME, drag-and-drop, and native accessibility APIs in `ui` (built over [`ekesti.dev/etch/sys/input`](/reference/platform/input-and-a11y) and [`ekesti.dev/etch/sys/transfer`](/reference/platform/menus-dialogs-clipboard)). For interaction recipes, see [Input, Focus, and DnD Guide](/guides/core/input-focus-and-dnd).

## When to Choose Input, Hit-Test, DnD & Accessibility APIs

### Pointer, Keyboard & Gesture Chooser

| Need | API | L2 Rebuild? | Notes |
| :--- | :--- | :---: | :--- |
| Hover, press, or focus-visible visual styling only | `h.Interactive(ui.Interactive{...})` | **0** | Pure L1 hover/press/focus leases; never use `OnHover` + `State[bool]` for pure styling. |
| Simple click / key / hover / outside press | `.OnClick`, `.OnPointerDown`, `.OnKeyDown`, `.OnHover`, `.OnOutsidePress`, `.OnPointerZoom` | Handler only | Multiple calls on the same `Node` **chain** rather than overwrite. |
| Capture phase, move/up/cancel, wheel, edit commands, custom shape hit | `h.Input(ui.Input{...})` | Handler only | Full `PhaseCapture` → `PhaseTarget` → `PhaseBubble` access + `CustomHit`. |
| Drag / pan gesture with slop, capture & EMA velocity | `h.OnPan(ui.PanOpts{...})` | Handler only | Disambiguates drag vs click cleanly. See [Scroll and Pan Reference](/reference/motion/scroll-and-pan). |
| Window-level hotkey (`Cmd/Ctrl+K`, etc.) | `ui.OnWindowShortcut(c, key, mods, fn, opts...)` | Handler only | Scope-bound via `ui.Use`; auto-suppressed in modals and text inputs unless opted out. |

### Hit-Test Modifier Chooser

| Modifier | Blocks Pointer Hits Behind? | Fires Own Pointer Handlers? | Affects Descendants? | Affects Focus / A11y? |
| :--- | :---: | :---: | :---: | :---: |
| Default (unstyled container) | No | Only if handlers attached | No | No |
| `.Opaque()` | **Yes** | Yes | No | No |
| `.PassThrough()` | No | **No** (this node invisible) | No (children still hit) | No |
| `.PassThroughSubtree(enabled...)` | No | **No** | **Yes** (suppresses pointer/hover/drop on entire subtree — CSS `pointer-events: none`) | **No** (focus & a11y preserved) |
| `.Disabled(true)` | If opaque | Blocks click/shortcut | Via `ui.WithDisabled` | **Yes** (unfocusable + `AccessDisabled`) |
| `.HitSlop(Edge)` | Expands hit rect | Yes | No | No |
| `Input.CustomHit` | Custom predicate | Yes | No | No |

### Drag-and-Drop & Accessibility Choosers

| Need | Use |
| :--- | :--- |
| Reordering / moving Go values within one window with GPU-animated preview & 40 DIP auto-scroll | `Node.DragSource` (`DragPayload{Local: v, Native: false}`) + `Node.DropTarget` |
| Dragging files/text/images across windows or to Finder / Explorer / browsers | `Node.DragSource` (`DragPayload{Data: ..., Native: true}`) or `win.StartDataDrag(...)` |
| Window-level fallback when OS files drop outside any `DropTarget` | `win.OnFileDrop(func(*etch.FileDropEvent))` |
| Standard buttons, labels, text inputs | Automatic inference (`Text`→`RoleText`, `TextInput`→`RoleTextField`, `OnClick`→`RoleButton`, `Focusable`→`AccessFocusable`) |
| Custom ARIA roles, ranges, relations, or amending existing access metadata | `Node.Access(ui.Access{...})` / `Node.UpdateAccess(func(*ui.Access))` / `AddControls` / `AddDescribedBy` / `AddErrorMessage` |
| Canvas-rendered or virtualized items (grids, code editors, node graphs) | `Node.AccessVirtual(provider)` implementing `ui.AccessProvider` (+ optional `ui.AccessFocusedProvider`) |

## Input Events, `ui.Input` & Shorthand Modifiers

### `EventKind`, `EventPhase`, `HoverSource` & `InputEvent`

```go [ui_input_events.go]
type EventKind uint8
const (
	EventPointerMove EventKind = iota + 1
	EventPointerDown
	EventPointerUp
	EventPointerCancel
	EventPointerLeave
	EventPointerScroll
	EventKeyDown
	EventKeyUp
	EventTextInput
	EventCommand
	EventCommandEnabled
	EventPointerLookUp
	EventPointerZoom
)

type EventPhase uint8
const (
	PhaseCapture EventPhase = iota + 1 // Root -> Target
	PhaseTarget                        // Hit or focused node
	PhaseBubble                        // Target -> Root (unless StopPropagation)
)

type HoverSource uint8
const (
	HoverPointer HoverSource = iota // Pointer movement
	HoverLayout                     // Layout or scroll moved node under stationary pointer
)

type InputEvent struct {
	Phase                           EventPhase
	Target, Current                 NodeKey
	Kind                            EventKind
	LocalX, LocalY                  float32            // DIPs relative to Current node top-left
	WindowX, WindowY, DX, DY, Scale float32            // Surface DIPs, scroll/pan deltas, pinch zoom factor (~1.0)
	Button, Clicks                  int                // Button 0 = primary; Clicks 1/2/3
	Buttons                         uint8              // Pressed mouse button bitmask
	Pointer                         input.PointerKind
	Key, PhysicalKey                input.Key
	Code                            input.KeyCode
	Mods                            input.Modifiers
	Repeat, Precise, Momentum       bool
	Text                            string             // Committed text or command name ("copy", "paste", ...)
	ScrollPhase                     input.ScrollPhase
	Timestamp                       time.Duration
	HoverSource                     HoverSource
}

func (e *InputEvent) StopPropagation() // Halts capture/bubble traversal & marks Handled()
func (e *InputEvent) PreventDefault()  // Cancels default behavior & marks Handled()
func (e *InputEvent) Handled() bool
func (e *InputEvent) SetCapture()      // Routes subsequent pointer move/up/cancel directly to Current
func (e *InputEvent) ReleaseCapture()
```

### `ui.Input`, Shorthand Modifiers & `OnWindowShortcut`

```go [ui_input_struct.go]
type Input struct {
	OnCapture, OnPointerDown, OnPointerMove, OnPointerUp, OnPointerCancel func(*InputEvent)
	OnClick, OnScroll, OnPointerZoom, OnPointerLookUp, OnKeyDown, OnKeyUp func(*InputEvent)
	OnTextInput, OnCommand, OnCommandEnabled                              func(*InputEvent)
	OnPointerHover, OnLayoutHover                                         func(entered bool, ev *InputEvent)
	HitSlop                                                               Edge
	Opaque, PassThrough, PreserveFocus                                    bool
	CustomHit                                                             func(localX, localY float32) bool
}

type ShortcutOpts struct {
	AllowInTextInput bool // Fire even while a TextInput node is focused
	ModalExempt      bool // Fire even when a modal Portal sits above this scope
}
func OnWindowShortcut(c *Ctx, key input.Key, mods input.Modifiers, fn func(), opts ...ShortcutOpts)
```

| `Node` Modifier | Signature | Behavior |
| :--- | :--- | :--- |
| `Input` | `Input(Input)` | Attaches full event callbacks and hit-test flags. |
| `OnClick` / `OnPointerDown` / `OnPointerZoom` | `func(func(*InputEvent)) Node` | Chaining pointer shorthand handlers (`OnClick` fires when press & release share a clickable ancestor). |
| `OnHover` | `func(func(entered bool)) Node` | Pointer hover enter/leave callback. |
| `OnKeyDown` | `func(func(*InputEvent)) Node` | Bubbles from focused node up to root. |
| `OnOutsidePress` | `func(func(*InputEvent)) Node` | Fires when a pointer press lands outside this node's subtree (even on `PreserveFocus` siblings). |
| `OnPan` | `func(PanOpts) Node` | Drag/pan recognizer. See [Scroll and Pan Reference](/reference/motion/scroll-and-pan). |
| `Cursor` | `func(input.Cursor) Node` | Sets OS pointer cursor and marks node hoverable. |
| `HitSlop` / `Opaque` / `PassThrough` / `PassThroughSubtree` | `HitSlop(Edge)`, `Opaque()`, `PassThrough()`, `PassThroughSubtree(enabled ...bool)` | Hit-test geometry and propagation modifiers (`PassThroughSubtree()` defaults `enabled` to `true`). |
| `PreserveFocus` | `func() Node` | Clicking this node does not steal keyboard focus from the currently focused editor/control. |
| `DragWindow` | `func() Node` | Marks a custom title-bar region as an OS window drag handle (double-click maximizes/zooms natively). |
| `Disabled` / `IsDisabled` | `Disabled(bool) Node`, `IsDisabled() bool` | Disables node interaction/focus/a11y; `IsDisabled()` reflects explicit `.Disabled` and `ui.EnvDisabled()`. |

## Focus Management (`FocusNode`, `FocusOpts`, `FocusVisible`)

```go [ui_focus.go]
type FocusNode struct {
	TabIndex         int                // >0 visited before 0; <0 programmatic Focus() only (skipped by Tab)
	Disabled         bool               // Excludes from focusability
	Trap             bool               // Constrains Tab / Shift+Tab inside this subtree
	RestoreFocus     bool               // Restores prior focused node when trap unmounts
	CaptureShortcuts bool               // Suppresses OnWindowShortcut while focused (e.g. hotkey recorder)
	OnFocus          func(visible bool) // visible == true when keyboard focus ring should show
	OnBlur           func()
}

type FocusOpts struct {
	Quiet         bool // Moves focus with FocusVisible == false (no keyboard focus ring flash)
	PreventScroll bool // Suppresses automatic ancestor ScrollIntoView
}
```

### `Node` & `Ref` Focus Modifiers

- **`Node`:** `.Focusable()` (`TabIndex: 0`), `.Focus(FocusNode)`, `.TabIndex(int)`, `.PreserveFocus()`, `.OnFocus(func(visible bool))`, `.OnBlur(func())`.
- **`*Ref`:** `r.Focus(opts ...FocusOpts)`, `r.Blur()`, `r.IsFocused(c *Ctx) bool`, `r.IsFocusVisible(c *Ctx) bool`, `r.FocusWithin(c *Ctx) bool` (walks both physical parent chain **and** `PortalOpts.AnchorRef` logical portal chains!).
- **`*Root` / `*Ctx`:** `Blur()`, `FocusTakesText() bool`, `(*Root).FocusedKey() (NodeKey, bool)`, `DevRoot.FocusKey(key, opts...)`.

### Pointer vs. Keyboard `FocusVisible` Contract

::callout
+++
type = "important"
title = "Quiet focus invariant for pointer-driven focus transfers"
+++
- **Pointer clicks and hover-switches** move focus **quietly** (`FocusVisible == false`), so clicking controls never flashes keyboard focus rings.
- **Keyboard :kbd[Tab] / Arrow navigation and assistive `AccessPress`** set **`FocusVisible == true`**.
- **Imperative `ref.Focus()`** defaults to `FocusVisible == true` and scrolls into view. For pointer-driven focus transfers or hover-switching (such as `MenuBar` or `Select` click restore), explicitly pass **`ref.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})`**.
- In roving widgets (`kit/focus.RovingController`) where a pointer click should update active state without jumping focus (or when `PreserveFocus` is set, e.g., `Segmented`, `Tabs`, `Toolbar`), call `roving.SetActive(idx)` instead of `roving.FocusItem(idx)`, or pass `ui.FocusOpts{Quiet: true}`. See [Kit Focus Reference](/reference/kit/focus).
::

## IME Composition (`TextInputOpts`)

```go [ui_text_input.go]
type TextInputOpts struct {
	Client        input.TextInputClient  // Required: UTF-16 OS IME bridge
	Purpose       input.TextInputPurpose // Normal, Password, Email, Number, Search, etc.
	NoInputMethod bool                   // Disables IME composition (passwords, shortcut boxes)
	CaretInWindow bool                   // True if Client.BoundsForRange already returns window-space DIPs
}
```

::param-field
+++
name = "TextInputOpts.CaretInWindow"
type = "bool"
default = "false"
lang = "go"
+++
When `false` (default), `ui.Root` wraps `Client` in `viewTextInputClient`, which automatically projects `BoundsForRange` from node-local DIPs into window-space DIPs through L1 scroll offsets and transforms, inverse-projects `IndexForPoint`, and automatically calls `SyncTextInput()` after every `ReplaceText`, `SetMarkedText`, and `UnmarkText`. Set `true` only if your editor handles full surface projection itself.
::

- Calling `.TextInput(opts)` automatically sets `CursorText` (if unset) and marks the node focusable.
- Window blur (`!windowFocused`) clears active OS IME composition automatically so stale marked text never lingers across window switches.
- After programmatic caret/selection/text changes outside IME callbacks, call `c.SyncTextInput()` (or `root.SyncTextInput()` on the UI thread).
- All `TextRange` and `TextSelection` offsets on `sys/input.TextInputClient` are **absolute UTF-16 code units**. See [Platform Input & A11y Reference](/reference/platform/input-and-a11y) for the full `TextInputClient` interface and UTF-16 conversion helpers.

## Drag and Drop (`DragSource`, `DropTarget`, `DragEvent`)

```go [ui_dnd.go]
type DragPayload struct {
	Data       transfer.Data      // Cross-app formats (Text, HTML, Markdown, URIList, FileList, PNG, custom MIME)
	Local      any                // Same-process Go value (resolved securely via session token even when Native: true)
	Operations transfer.Operation // Allowed ops bitmask (Copy | Move)
	Preview    image.Image        // Optional raster preview for native OS drags
	HotX, HotY int                // Preview hotspot in DIPs
	Native     bool               // false = in-window L1 preview portal; true = native OS drag session
}

type DragSource struct {
	Threshold   float32                                // DIPs before drag begins (0 = OS TouchSlop)
	OnDragStart func(*InputEvent) (DragPayload, bool)  // Return (_, false) to cancel drag
	OnDragEnd   func(transfer.Result)
	Preview     func(*Ctx)                             // Declarative L1-translated preview portal (internal drags)
}

type DragState struct {
	Active           bool
	SourceKey        NodeKey
	WindowX, WindowY float32
	Payload          DragPayload
	Effect           transfer.Operation
}

type DragEvent struct {
	LocalX, LocalY, WindowX, WindowY float32
	Data                             transfer.Data
	Local                            any
	Formats                          []transfer.Format
	Files                            []string
	Allowed, Effect                  transfer.Operation
}
func (e *DragEvent) HasFormat(fmt transfer.Format) bool
func (e *DragEvent) Preferred(formats ...transfer.Format) (transfer.Format, bool)

type DropTarget struct {
	AcceptFormats []transfer.Format                      // Synced to native OS window drop filter
	OnDragEnter   func(*DragEvent)
	OnDragOver    func(*DragEvent) transfer.Operation    // Return transfer.None to reject drop
	OnDragLeave   func()
	OnDrop        func(*DragEvent) bool
}
```

- **Internal drag (`Native: false`):** Renders `DragSource.Preview` inside an automatic `PassThroughSubtree()` portal at `ZOrder: 1000000` translated via L1 channels (0 L2 rebuilds during motion), with automatic `40 DIP` quadratic edge auto-scrolling inside ancestor `.Scroll()` containers.
- **Inspect active drag:** `state, ok := c.ActiveDrag()` (or `root.ActiveDrag()`).

## Accessibility (`ui.Access`, `UpdateAccess`, `AccessVirtual`)

Lazy native assistive tree (macOS NSAccessibility, Windows UI Automation, Linux AT-SPI2), activated automatically when `c.Env().AccessibilityOn == true` and throttled to 100 ms flush cadence during active motion.

```go [ui_access.go]
type Access struct {
	Role                                                     input.AccessRole
	Label, Value, Placeholder, Description, TestID           string
	KeyShortcuts, RoleDescription                            string
	States                                                   input.AccessStates
	Actions                                                  input.AccessActions
	Min, Max, Now, Step                                      float64
	SelStart, SelEnd, Level, PosInSet, SetSize               int
	RowCount, ColCount, RowIndex, ColIndex, RowSpan, ColSpan int
	TextRuns                                                 []input.AccessTextRun
	LineBoxes                                                []input.AccessLineBox
	Current                                                  input.AccessCurrent
	AutoComplete                                             input.AccessAutoComplete
	HasPopup                                                 input.AccessPopup
	Controls, DescribedBy, ErrorMessage                      []*Ref
	OnAction                                                 func(kind input.AccessActionKind, ev input.AccessActionEvent) bool
}

type AccessChild struct {
	Access Access
	Bounds geom.RectF
}

type AccessProvider interface {
	AccessChildCount() int
	AccessChild(index int) AccessChild
	AccessAction(index int, action input.AccessActionKind, ev input.AccessActionEvent) bool
}

// Optional side-interface alongside AccessProvider to report logical virtual focus:
type AccessFocusedProvider interface {
	AccessFocusedChild() (index int, ok bool)
}
```

### `Node` Accessibility Modifiers & Announcements

| Method | Signature | Behavior |
| :--- | :--- | :--- |
| `Access` | `Access(Access) Node` | Replaces full accessibility metadata on this node. |
| `UpdateAccess` | `UpdateAccess(fn func(*Access)) Node` | Reads existing `Access` (or zero value), invokes `fn(&a)`, and stores the result — ideal for augmenting kit controls without clobbering their role/states. |
| `AccessVirtual` | `AccessVirtual(AccessProvider) Node` | Attaches virtual assistive children for custom canvas/grid widgets. |
| `AddControls` / `AddDescribedBy` / `AddErrorMessage` | `func(refs ...*Ref) Node` | Incrementally appends ARIA relationship targets. |
| `SetInvalid` | `func(inv bool) Node` | Sets or clears `input.AccessInvalid` state. |
| `TestID` | `func(id string) Node` | Stable identifier for `uitest` queries and `etch ctl` probes (also settable via `Access.TestID`). |
| `c.Announce(msg)` / `c.Alert(msg)` | `func(msg string)` | Polite / assertive live-region announcements (no-op when `!AccessibilityOn`). Also on `*Root`. |

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Input, focus, IME, and DnD sharp corners"
+++
1. **Call `e.SetCapture()` on drag-to-adjust controls:** Without capture in `OnPointerDown`, dragging outside a slider thumb or splitter stops delivering `OnPointerMove` and `OnPointerUp`.
2. **Add `.PreserveFocus()` to formatting toolbar buttons:** Prevents clicking Bold/Italic/Find buttons from stealing focus and clearing an editor's selection or IME composition.
3. **Pass `FocusOpts{Quiet: true}` for pointer-driven focus changes:** Avoids flashing keyboard focus rings on mouse clicks or hover-switches.
4. **Never treat IME `TextRange` as UTF-8 bytes or Go runes:** Emoji and CJK Extension B characters occupy **2 UTF-16 code units** for 1 rune (4 UTF-8 bytes). Always use `sys/input` UTF-16 helpers.
5. **Include `transfer.FileList` in `DropTarget.AcceptFormats` for Finder/Explorer drops:** Etch syncs the union of live `AcceptFormats` to the OS window (`syncDropFormats`).
6. **Populate `DragPayload.Data` when `Native: true`:** `DragPayload.Local` only resolves within the **same process**; external apps can only read `sys/transfer.Data` representations.
7. **Use `UpdateAccess` instead of `Access` when enriching existing controls:** `Node.Access(a)` overwrites the entire struct, whereas `Node.UpdateAccess(fn)` preserves previously wired roles, states, and relations.
::

## Debugging & Verification Hooks

- **Live `etch ctl` probes:** `go tool etch ctl pick <x> <y>`, `go tool etch ctl tree` (shows `focused`, `hovered`, `hit_target`, `pass_through`, `role_name`, `test_id`), `go tool etch ctl focus`, `go tool etch ctl click` / `key` / `type`. See [CTL Reference](/reference/tooling/ctl).
- **Headless `uitest` verification:** `tv.FindByTestID`, `tv.FindByRole`, `tv.AccessTree()`, `tv.FocusedNode()`, `tv.TextInputState()`, `tv.ClickTestID`, `tv.Tab()`, `tv.TypeInto`, `tv.DispatchAccessAction`, `tv.SetAccessibility(true)`. See [UITest Reference](/reference/tooling/uitest).
- **Platform input & transfer vocabularies:** Full `Key`/`KeyCode`/`Modifiers`/`Cursor`/`Access*`/`TextInputClient` reference at [Platform Input & A11y](/reference/platform/input-and-a11y) and `sys/transfer` at [Menus, Dialogs, Clipboard & Transfer](/reference/platform/menus-dialogs-clipboard).
