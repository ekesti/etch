+++
title = "Input, Focus, IME, Drag-and-Drop, and Accessibility"
nav_title = "Input, Focus, and DnD"
description = "Handle pointer, wheel, and keyboard routing, hit-testing, shortcuts, focus scopes and traps, OS IME composition, internal and native Drag-and-Drop, and native accessibility trees."
+++

# Input, Focus, IME, Drag-and-Drop, and Accessibility

Unified pointer, keyboard, focus, IME, drag-and-drop, and assistive tree handling inside `ui.Root` :badge[L2]{variant="info"} and `rt.Surface` :badge[L1]{variant="tip"}, over `sys/input` and `sys/transfer`.

```lineform
title "Input Dispatch Flow (L1 HitIndex → L2 ui.Root)"

row gap=2.5 align=center {
  ev: box "OS Event" fill=solid detail="Pointer, keyboard, wheel, or pinch event from sys/input"
  hit: box "L1 HitIndex" accent detail="Evaluates ModalScope, Clip, HitSlop, Opaque, and PassThrough"
  col gap=2 align=stretch {
    group phases "L2 ui.Root Phases" badge="TREE" {
      row gap=1.5 {
        cap: box "PhaseCapture" detail="Walks root → target before target handler"
        tgt: box "PhaseTarget" accent detail="Invokes handlers on hit or focused node"
        bub: box "PhaseBubble" detail="Walks target → root unless StopPropagation()"
      }
    }
    row gap=1.5 {
      ptr: box "Pointer Capture" fill=dots detail="e.SetCapture() routes drag events directly to captor"
      trap: box "FocusNode.Trap" fill=hatch detail="Constrains Tab / Shift+Tab cycling inside active modal subtree"
    }
  }
}

ev -> hit style=signal
hit -> phases.cap style=signal
phases.cap -> phases.tgt style=signal
phases.tgt -> phases.bub style=signal
hit -> ptr "dragging" style=dashed
phases.tgt -> trap "Tab" style=dashed
```

## Pointer, Wheel, and Keyboard Handlers on `ui.Node`

### Quick Shorthand Modifiers

Multiple calls to any `On*` handler on the same `Node` **chain cleanly** rather than overwriting earlier listeners:

| Method | Signature | Notes |
| :--- | :--- | :--- |
| `.OnClick(fn)` | `func(*ui.InputEvent)` | Fires on release when press and release resolve to a shared clickable ancestor. Check `ev.Clicks` (`1` = single click, `2` = double click, `3` = triple click). |
| `.OnPointerDown(fn)` | `func(*ui.InputEvent)` | Fires on pointer press (`ev.Button`, `ev.Clicks`, `ev.LocalX`, `ev.LocalY`). |
| `.OnPointerZoom(fn)` | `func(*ui.InputEvent)` | Fires on trackpad pinch-to-zoom (`ev.Scale` multiplicative factor around `1.0`, `ev.LocalX`, `ev.LocalY`, `ev.Mods`). |
| `.OnHover(fn)` | `func(entered bool)` | Pointer enter/leave transition. (For pure visual hover styling, prefer zero-rebuild `.Interactive(...)`.) |
| `.OnKeyDown(fn)` | `func(*ui.InputEvent)` | Bubbles from the focused node up to root (`ev.Key`, `ev.PhysicalKey`, `ev.Code`, `ev.Mods`, `ev.Repeat`). |
| `.OnOutsidePress(fn)` | `func(*ui.InputEvent)` | Fires when a pointer press lands outside this node's subtree. |
| `.OnPan(opts)` | `ui.PanOpts` | Gesture recognizer for drag/pan with axis locking and velocity. See [Scroll and Pan](../motion/scroll-and-pan.md). |
| `.Cursor(cur)` | `sys/input.Cursor` | Sets OS pointer cursor (`CursorPointer`, `CursorText`, `CursorResizeEW`, etc.) and marks node hoverable. |
| `.DragWindow()` | — | Marks a custom title-bar region as an OS window drag handle (double-click maximizes/zooms natively). |

### Full `Node.Input(ui.Input)` Struct

For full lifecycle control (capture phase, move/up/cancel, wheel/scroll, key up, text input, OS edit commands, Look Up, layout hover, or custom hit-testing), attach `ui.Input`:

```go [input_struct.go]
type Input struct {
	OnCapture, OnPointerDown, OnPointerMove, OnPointerUp, OnPointerCancel func(*InputEvent)
	OnClick, OnScroll, OnPointerZoom, OnPointerLookUp, OnKeyDown, OnKeyUp func(*InputEvent)
	OnTextInput, OnCommand, OnCommandEnabled                              func(*InputEvent)
	OnPointerHover, OnLayoutHover                                         func(entered bool, ev *InputEvent)
	HitSlop                                                               Edge
	Opaque, PassThrough, PreserveFocus                                    bool
	CustomHit                                                             func(localX, localY float32) bool
}
```

- **`OnPointerHover` vs. `OnLayoutHover`:** `OnPointerHover` responds to pointer movement; `OnLayoutHover` also updates when layout/scroll moves elements underneath a stationary pointer.
- **`OnCommand` / `OnCommandEnabled`:** Handles OS Edit-menu roles (`"copy"`, `"cut"`, `"paste"`, `"selectAll"`, `"undo"`, `"redo"`) routed from native menus.

### `*ui.InputEvent` Propagation and Pointer Capture

Events follow standard **Capture (`PhaseCapture`) -> Target (`PhaseTarget`) -> Bubble (`PhaseBubble`)** traversal:

| Method / Field | Behavior |
| :--- | :--- |
| `e.StopPropagation()` | Stops further capture/bubble traversal and marks `e.Handled() == true`. |
| `e.PreventDefault()` | Cancels default browser/framework behavior (e.g., scroll fallback or focus shift) and marks `e.Handled() == true`. |
| `e.Handled() bool` | Reports whether a handler marked the event handled. |
| `e.SetCapture()` | Captures all subsequent pointer move/up/cancel events directly to `e.currentID` until release or `e.ReleaseCapture()`—essential for sliders, splitters, and canvas brushes that drag outside their bounds. |
| `e.ReleaseCapture()` | Explicitly releases active pointer capture. |
| `e.LocalX`, `e.LocalY` | Coordinates in DIPs relative to the current handler node's top-left corner. |
| `e.WindowX`, `e.WindowY`, `e.DX`, `e.DY`, `e.Scale` | Surface-space DIPs, wheel/pan deltas, and pinch-to-zoom multiplicative scale factor (`EventPointerZoom`). |
| `e.Button`, `e.Buttons`, `e.Clicks` | Active button (`0` = primary), pressed button bitmask, and multi-click count (`2` = double-click). |

### Hit-Testing Modifiers

- **`.HitSlop(ui.EdgeAll(8))`**: Expands a small icon button's invisible hit box without affecting visual layout.
- **`.Opaque()`**: Stops hit-testing from passing through to nodes painted behind this node.
- **`.PassThrough()`**: Makes this node invisible to pointer hit-testing (events fall through to whatever sits underneath).
- **`.PreserveFocus()`**: Clicking this node (e.g., a formatting toolbar button) does **not** steal keyboard focus away from an active text editor.
- **`Input.CustomHit`**: Exact non-rectangular hit-testing predicate `func(localX, localY float32) bool`{.ts-type} (e.g., circular knobs or SVG polygons).

### Window-Level Shortcuts (`ui.OnWindowShortcut`)

Register scope-bound window shortcuts with automatic modal and text-input awareness:

```go [shortcut.go]
ui.OnWindowShortcut(c, sysinput.KeyK, sysinput.ModPrimary, func() {
	paletteOpen.Set(true)
}, ui.ShortcutOpts{
	AllowInTextInput: true, // Fire even while a text input is focused
	ModalExempt:      false, // Suppress when a modal portal is above this scope
})
```

`OnWindowShortcut` pins its entry via [`ui.Use`](./roots-scopes-and-state.md), so it **unregisters automatically** when its scope unmounts. Use `sysinput.ModPrimary` for cross-platform :kbd[⌘] (macOS) / :kbd[Ctrl] (Windows and Linux).

## Focus Management and Tab Navigation

### Making Nodes Focusable

| Modifier | Effect |
| :--- | :--- |
| `.Focusable()` | Marks the node keyboard-focusable (`TabIndex` defaults to `0`). |
| `.TabIndex(idx int)` | Explicit tab order (`> 0` visited before `0`; `< 0` programmatically focusable via `Ref.Focus()` but skipped by :kbd[Tab]). |
| `.OnFocus(func(visible bool))` | Fires when focus enters this node; `visible` is `true` when keyboard focus rings should be drawn (keyboard navigation or programmatic non-quiet focus) and `false` on mouse click. |
| `.OnBlur(func())` | Fires when focus leaves this node. |
| `.Disabled(bool)` | Removes the node from focusability, disables click/shortcut activation, and sets `AccessDisabled` in the assistive tree. |
| `.Focus(ui.FocusNode{...})` | Combined struct configuring `TabIndex`, `Disabled`, `Trap` (constrains :kbd[Tab] / :kbd[Shift] + :kbd[Tab] inside this subtree), `RestoreFocus`, `CaptureShortcuts` (suppresses window-level shortcuts while focused, e.g. hotkey recorders), `OnFocus`, and `OnBlur`. |

### Focus Traps and Focus Restoration

When a node with `FocusNode{Trap: true, RestoreFocus: true}` mounts (or a portal with `ui.PortalOpts{FocusTrap: true}`, such as a modal dialog or popover):

1. Etch pushes a `focusTrapEntry` recording the previously focused node (`restoreID` / `restoreKey` / `restoreVis`).
2. :kbd[Tab] and :kbd[Shift] + :kbd[Tab] wrap cleanly within the active trap's focusable descendants (realizing deferred virtualized nodes if needed).
3. When the trap unmounts, focus automatically restores to the recorded trigger element if it is still alive and focusable.

### Imperative Focus Control and O(1) Targeted Focus Reads

Use `*ui.Ref`{.ts-type} (zero-value embeddable or retained via `ui.Use[ui.Ref](c)`) for imperative focus and targeted focus queries:

```go [focus_ref.go]
searchRef := ui.Use[ui.Ref](c)

// Goroutine-safe commands (safe during build, in event handlers, or from background goroutines):
searchRef.Focus()                                     // Shows focus ring + scrolls into view
searchRef.Focus(ui.FocusOpts{Quiet: true})            // Focus without keyboard focus ring
searchRef.Focus(ui.FocusOpts{PreventScroll: true})    // Do not auto-scroll ancestors
searchRef.Blur()

// O(1) targeted focus queries: pass c during build to subscribe ONLY this scope to
// searchRef's focus state, or pass nil in event handlers for a non-subscribing query:
focused := searchRef.IsFocused(c)
ringVisible := searchRef.IsFocusVisible(c)
subtreeFocused := searchRef.FocusWithin(c)
```

`*ui.Root` / `*ui.Ctx` also provide `c.Blur()`, `c.FocusTakesText()`, and `v.FocusedKey()`. (For deterministic `uitest` inspection by `NodeKey`, `v.Dev().FocusKey(key, opts...)` is available on `DevRoot`.)

## IME Composition and Text Input (`Node.TextInput`)

For everyday text inputs and multiline editors, use [`kit/edit`](../kit/control.md) (`TextInput` / `TextArea`). When building a custom text editor (code editor, rich document, terminal), attach `.TextInput(ui.TextInputOpts{...})` to connect your node to native OS Input Method Editors (CJK pinyin/kana, dead keys, macOS accent popup, Emoji picker, dictation, and touch keyboards):

```go [text_input_opts.go]
type TextInputOpts struct {
	Client        sysinput.TextInputClient  // Required: bridges OS IME queries & edits
	Purpose       sysinput.TextInputPurpose // Normal, Password, Email, Number, Search, etc.
	NoInputMethod bool                      // Disable IME composition (e.g. passwords, shortcut boxes)
	CaretInWindow bool                      // Set true if Client.BoundsForRange already returns window-space DIPs
}
```

### Implementing `sys/input.TextInputClient`

All offsets in `TextRange` and `TextSelection` are **absolute UTF-16 code units** (matching macOS `NSRange`, Win32 TSF/IMM32, and Linux Wayland IME protocols). Package `sys/input` provides zero-alloc helpers `UTF16Len`, `RunesInUTF16`, `UTF16ByteOffset`, and `NormalizeTextRange`.

```go [text_input_client.go]
type TextInputClient interface {
	TextForRange(TextRange) (string, TextRange)
	Selection() TextSelection
	MarkedRange() (TextRange, bool)
	ReplaceText(*TextRange, string)          // nil range = replace marked range, else selection
	SetMarkedText(*TextRange, string, TextRange)
	UnmarkText()
	BoundsForRange(TextRange) (geom.RectF, TextRange, bool)
	IndexForPoint(x, y float64) (int, bool)
}
```

### IME Edge-Case Contract

- **Window blur clears composition:** When the window loses focus (`!windowFocused`), Etch immediately clears active IME state (`clearTextInputState`) and resets uncommitted composition so stale marked text never lingers across window switches.
- **`CaretInWindow: false` (default) vs. `CaretInWindow: true`:**
  - With `CaretInWindow: false`, `ui.Root` wraps your client in `viewTextInputClient`, which automatically projects `BoundsForRange` from node-local DIPs into window-space DIPs through L1 scroll offsets and GPU transforms (`ProjectNodeRect`), inverse-transforms `IndexForPoint` into node-local coordinates, and **automatically calls `SyncTextInput()`** after every `ReplaceText`, `SetMarkedText`, and `UnmarkText` callback.
  - With `CaretInWindow: true`, `viewTextInputClient` skips projection—your editor is responsible for applying ancestor scroll offsets and transforms in `BoundsForRange` and `IndexForPoint`.
- **Programmatic edits and caret moves:** Whenever your editor moves the caret, changes selection, or mutates text *outside* an IME callback, call `c.SyncTextInput()` (or `v.SyncTextInput()` on the UI thread) so the OS candidate window tracks the new caret rectangle.
- **Automatic defaults:** Calling `.TextInput(opts)` automatically sets `CursorText` (unless a custom cursor was already set) and makes the node focusable.

::callout
+++
type = "warning"
title = "UTF-16 surrogate-pair hazard"
+++
Supplementary-plane characters—such as emoji (`🚀`, ZWJ sequences) and CJK Extension B ideographs—occupy **2 UTF-16 code units** (a surrogate pair) for 1 Go `rune` (4 UTF-8 bytes). Never slice Go UTF-8 strings or `[]rune` directly with `TextRange` offsets; always convert through `sysinput.UTF16Len`, `RunesInUTF16`, `UTF16ByteOffset`, and `NormalizeTextRange`.
::

## Drag and Drop (`ui/dnd.go`, `etch/drag.go`, `sys/transfer`)

Etch supports **two seamlessly unified drag modes** sharing the same `Node.DragSource`, `Node.DropTarget`, and `sys/transfer` data model:

1. **In-window internal drag (`Payload.Native == false`):** Zero OS overhead, supports arbitrary Go values in `Payload.Local`, renders a live **GPU-translated declarative preview portal** (`DragSource.Preview func(*ui.Ctx)`{.ts-type} driven via L1 channels with zero L2 rebuilds during motion), and automatically **edge-scrolls** nested `Scroll` containers (`40 DIP` quadratic auto-scroll zones).
2. **Native cross-window / cross-app OS drag (`Payload.Native == true`, or `win.StartDataDrag`):** Starts a real OS drag session (AppKit `NSDraggingSession`, Windows OLE `DoDragDrop`, Linux Wayland DnD) carrying `sys/transfer.Data` formats (`Text`, `HTML`, `Markdown`, `PNG`, `URIList`, `FileList`, or custom MIME types) across windows and external apps (Finder, Explorer, browsers). Same-process drops still resolve `Payload.Local` securely via a random per-session token—never passing Go pointers through OS APIs.

### `sys/transfer` Data Model

`sys/transfer.Data` holds one or more `transfer.Item`s, each with ordered `transfer.Representation`s (`transfer.Bytes(format, b)` or `transfer.Lazy(format, provider)`):

- Standard formats: `transfer.Text`, `transfer.HTML`, `transfer.Markdown`, `transfer.URIList`, `transfer.FileList`, `transfer.PNG`.
- Operations bitmask: `transfer.None`, `transfer.Copy`, `transfer.Move` (negotiated via `transfer.Negotiate`).
- `transfer.Lazy` defers serializing expensive payloads until a drop target actually reads that format (runs at most once on the main thread; panics are contained as `transfer.ErrProviderPanic`).

### Declarative `DragSource` and `DropTarget`

::code-group

```go [drag_source.go]
// Draggable card (supports both internal fast preview & native OS drag):
ui.Box(c).PadAll(12).Radius(8).Bg(ui.Hex(0x1E293B)).
	DragSource(ui.DragSource{
		Threshold: 6, // DIPs before drag activates (default: OS TouchSlop)
		OnDragStart: func(e *ui.InputEvent) (ui.DragPayload, bool) {
			data := transfer.New(transfer.NewItem(
				transfer.Bytes(transfer.Text, []byte(card.Title)),
			))
			return ui.DragPayload{
				Data:       data,
				Local:      card,
				Operations: transfer.Copy | transfer.Move,
				Native:     false, // Set true to drag outside this window / into other apps
			}, true
		},
		Preview: func(c *ui.Ctx) {
			ui.Box(c).PadXY(12, 8).Radius(8).Bg(ui.Hex(0x4F46E5)).Opacity(0.9).Body(func() {
				ui.Text(c, card.Title).Fg(ui.Hex(0xFFFFFF))
			})
		},
		OnDragEnd: func(res transfer.Result) {
			if res.Operation == transfer.Move && !res.Canceled {
				removeCard(card.ID)
			}
		},
	}).
	Body(func() {
		ui.Text(c, card.Title)
	})
```

```go [drop_target.go]
// Drop zone accepting both internal cards and OS files dropped from Finder/Explorer:
hovered := ui.UseState(c, false)

ui.Box(c).Fill().Radius(12).
	Border(ui.Stroke(2, pickDropBorder(hovered.Get(c)))).
	DropTarget(ui.DropTarget{
		AcceptFormats: []transfer.Format{transfer.FileList, transfer.Text},
		OnDragEnter:   func(*ui.DragEvent) { hovered.Set(true) },
		OnDragLeave:   func() { hovered.Set(false) },
		OnDragOver: func(e *ui.DragEvent) transfer.Operation {
			if e.HasFormat(transfer.FileList) {
				return transfer.Copy
			}
			if _, ok := e.Local.(*Card); ok {
				return transfer.Move
			}
			return transfer.None // Reject drop
		},
		OnDrop: func(e *ui.DragEvent) bool {
			hovered.Set(false)
			if len(e.Files) > 0 {
				importFiles(e.Files)
				return true
			}
			if card, ok := e.Local.(*Card); ok {
				moveCardHere(card)
				return true
			}
			return false
		},
	})
```

::

- **Inspecting active drag state:** Call `state, ok := c.ActiveDrag()` (or `v.ActiveDrag()`) during build to dim the dragged source or highlight valid lanes.
- **Window-level fallback for OS file drops:** If files are dropped onto the window where no `DropTarget` accepts `transfer.FileList`, Etch falls back to `win.OnFileDrop(func(e *etch.FileDropEvent))`.
- **Imperative native drags:** Outside `ui.DragSource`, you can also initiate or cancel an OS drag directly via `win.StartDataDrag(data, transfer.DragOptions{...})` and `win.CancelDataDrag()`.

## Accessibility (`ui.Access`, Assistive Tree, and Live Regions)

Etch maintains a lazy, zero-overhead native assistive tree (macOS NSAccessibility, Windows UI Automation, Linux AT-SPI2) that activates automatically whenever a screen reader or assistive client attaches (`c.Env().AccessibilityOn == true`).

### Automatic Semantics + Explicit `Node.Access`

Even without explicit `.Access(...)`, Etch automatically infers basic accessibility nodes for:
- [`ui.Text`](./text-and-rich-text.md) -> `RoleText` with its string as `Label`.
- Nodes with `.TextInput(...)` -> `RoleTextField`.
- Nodes with `.OnClick(...)` -> `RoleButton` with `ActionPress`.
- Focusable nodes -> `AccessFocusable` + `ActionFocus`; disabled nodes -> `AccessDisabled`.

For rich custom controls, supply `ui.Access` (using `sys/input` roles, states, and actions):

```go [access_slider.go]
labelRef := ui.Use[ui.Ref](c)
errRef := ui.Use[ui.Ref](c)

ui.Box(c).Focusable().
	Access(ui.Access{
		Role:         sysinput.RoleSlider,
		Label:        "Volume",
		Min:          0,
		Max:          100,
		Now:          volume,
		Step:         5,
		Actions:      sysinput.ActionIncrement | sysinput.ActionDecrement | sysinput.ActionSetValue,
		DescribedBy:  []*ui.Ref{labelRef},
		ErrorMessage: []*ui.Ref{errRef},
		TestID:       "volume-slider", // Also available standalone via .TestID("volume-slider")
		OnAction: func(kind sysinput.AccessActionKind, ev sysinput.AccessActionEvent) bool {
			switch kind {
			case sysinput.AccessIncrement:
				setVolume(min(volume+5, 100))
				return true
			case sysinput.AccessDecrement:
				setVolume(max(volume-5, 0))
				return true
			}
			return false
		},
	})
```

### Relationship and Validation Shorthands

You can also wire ARIA-style relationships incrementally onto any `Node` (especially useful when composing `kit` primitives):

- `.AddControls(refs ...*ui.Ref)`
- `.AddDescribedBy(refs ...*ui.Ref)`
- `.AddErrorMessage(refs ...*ui.Ref)`
- `.SetInvalid(bool)` (sets `input.AccessInvalid`)
- `.TestID(id string)` (stable identifier for `uitest` and `ctl` automation probes)

### Virtual Accessibility Children (`Node.AccessVirtual`)

For canvas-rendered or virtualized custom widgets (code editors, spreadsheets, node graphs) whose logical items are not individual arena nodes, implement `ui.AccessProvider` (and optionally `ui.AccessFocusedProvider` to report logical virtual focus) and attach it with `.AccessVirtual(provider)`:

```go [access_virtual.go]
type AccessProvider interface {
	AccessChildCount() int
	AccessChild(index int) AccessChild
	AccessAction(index int, action input.AccessActionKind, ev input.AccessActionEvent) bool
}

type AccessFocusedProvider interface {
	AccessFocusedChild() (index int, ok bool)
}
```

### Live Regions and Announcements

- **Polite announcement:** `c.Announce("3 search results found")` (or `v.Announce(msg)`) speaks after the screen reader finishes its current utterance.
- **Assertive alert:** `c.Alert("Connection lost")` (or `v.Alert(msg)`) interrupts immediately for urgent status changes.
- Both are safe no-ops when `c.Env().AccessibilityOn == false`.
- Structural live-region roles (`sysinput.RoleStatus`, `sysinput.RoleLog`, `sysinput.RoleTimer`, `sysinput.RoleAlert`) are also supported on `ui.Access.Role`.

## Common Pitfalls

1. **Forgetting `e.SetCapture()` on drag-to-adjust controls:** Without pointer capture, moving the mouse outside a slider thumb or splitter bar stops delivering `OnPointerMove` and `OnPointerUp`. Call `e.SetCapture()` in `OnPointerDown`.
2. **Toolbar buttons stealing focus from text editors:** Add `.PreserveFocus()` to formatting buttons (Bold, Italic, Find) so clicking them keeps the editor's selection and IME state intact.
3. **Treating `TextRange` as UTF-8 byte offsets:** `sys/input.TextInputClient` always speaks **UTF-16 code units**. Always convert to/from UTF-8 using `sys/input.UTF16Len`, `RunesInUTF16`, and `UTF16ByteOffset`—especially when emoji or CJK characters are present.
4. **Mutating `Payload.Local` across OS process boundaries:** `DragPayload.Local` is only resolved when dropping inside the **same process**. Always populate `DragPayload.Data` with `sys/transfer` representations when `Native: true` so external apps can read the drop.
5. **Forgetting `AcceptFormats` on OS file drop targets:** Etch syncs the union of live `DropTarget.AcceptFormats` to the native OS window (`syncDropFormats`). Include `transfer.FileList` in `AcceptFormats` if you want Finder/Explorer file drags to light up your drop zone.
