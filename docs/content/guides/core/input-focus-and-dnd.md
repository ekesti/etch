+++
title = "Input, Focus, IME, Drag-and-Drop, and Accessibility"
nav_title = "Input, Focus, and DnD"
description = "Understand L1/L2 input routing, pointer capture, hit-testing, window shortcuts, quiet vs. visible focus, FocusTrap restoration, UTF-16 IME composition, unified internal/native Drag-and-Drop, and lazy accessibility trees."
+++

# Input, Focus, IME, Drag-and-Drop, and Accessibility

`ui.Root` :badge[L2]{variant="info"} and `rt.Surface` :badge[L1]{variant="tip"} unify pointer, wheel, pinch-zoom, keyboard, focus, OS IME composition, internal and native Drag-and-Drop, and platform accessibility over `sys/input` and `sys/transfer`.

::callout{type="note" title="Looking for exhaustive structs and constant tables?"}
This guide covers the routing mental model, interaction recipes, and sharp corners. For full `ui.Input`, `InputEvent`, `FocusNode`, `TextInputOpts`, `DragSource`/`DropTarget`, and `ui.Access` signatures, see the [Input, Focus, and Accessibility Reference](/reference/core/input-focus-and-access); for `Key`/`KeyCode`, `TextInputClient`, UTF-16 helpers, and `Access*` vocabularies, see [Platform Input & A11y Reference](/reference/platform/input-and-a11y).
::

## Input Dispatch and Hit-Testing

Every OS pointer, wheel, zoom, or keyboard event enters through `rt.Surface`'s **L1 `HitIndex` and `Router`** before waking L2:

- **Pure-L1 fast path:** Visual hover/press leases (`.Interactive(...)`), cursor changes, and trackpad/wheel scrolling resolve directly inside L1 with **zero L2 Go wakeups**.
- **L2 three-phase dispatch:** Clicks, keys, focus transitions, drags, and nodes with L2 listeners traverse **Capture (`PhaseCapture`: root → target) → Target (`PhaseTarget`) → Bubble (`PhaseBubble`: target → root)** unless a handler calls `e.StopPropagation()`.
- **Pointer capture (`e.SetCapture()`):** Calling `e.SetCapture()` inside `OnPointerDown` routes all subsequent move, up, and cancel events straight to the capturing node even after the cursor leaves its bounds—essential for sliders, splitters, and canvas brushes.

```lineform inspector
@title "Input Dispatch Flow (L1 HitIndex -> L2 ui.Root)"
@port_labels

@style l1 { color=green style=signal }
@style l2 { style=signal accent }
@style cap { color=yellow style=dashed }

row gap=2.0 align=center {
  col gap=1.3 align=stretch {
    ev: box "OS Event" sub="Pointer · Wheel · Key" fill=solid detail="Raw sys/input event from AppKit, Win32, or Wayland host"
    hit: box "L1 HitIndex & Router" sub="Clip · Modal · HitSlop\nOpaque · PassThrough" size=[11.4, 5.4] accent ports=[
      { id="l1", side=e, label="hover/wheel", along=0.22 },
      { id="l2", side=e, label="NeedsL2", along=0.58 },
      { id="cap", side=s, label="captured", along=0.5 }
    ] detail="Evaluates rounded clips, 2D/3D transforms, ModalScope, HitSlop, and pointer capture before waking L2"
  }
  col gap=1.3 align=stretch {
    l1fast: box "Pure-L1 Fast Path" color=green fill=dots sub="Interactive leases · Cursor · Scroll (0 L2)" detail="Hover/press springs, cursor changes, and inertial scroll resolve in L1 with zero Go UI wakeups"
    phases: group "L2 ui.Root 3-Phase Dispatch" badge="TREE" padding=0.7 {
      row gap=1.1 align=center {
        cap: box "1. Capture" sub="root -> target" detail="Runs ancestor capture listeners before target"
        tgt: box "2. Target" accent sub="hit / focused" detail="Invokes listeners on hit or focused node"
        bub: box "3. Bubble" sub="StopPropagation?" detail="Bubbles target -> root; Tab wrap & OnWindowShortcut"
      }
    }
    ptr: box "Pointer Capture Bypass" color=yellow fill=hatch sub="e.SetCapture() -> direct move / up / cancel" detail="Armed in OnPointerDown; subsequent drag events bypass hit-testing directly to captor"
  }
}

ev#s -> hit#n id=w_ev style=signal
hit.l1 -> l1fast#w id=w_l1 use=l1
hit.l2 -> phases.cap#w id=w_l2 use=l2
phases.cap#e -> phases.tgt#w id=w_c2t use=l2
phases.tgt#e -> phases.bub#w id=w_t2b use=l2
phases.tgt#s -> ptr#n "SetCapture()" id=w_arm use=cap
hit.cap -> ptr#w "bypass hit" id=w_byp use=cap

@step "1. Pure-L1 Hover & Wheel Fast-Path" focus=[ev, hit, l1fast] wires=[w_ev, w_l1] caption="Visual .Interactive() hover/press leases, cursor updates, and trackpad/wheel scrolling run 100% in L1 with zero L2 wakeups."
@step "2. L2 Capture -> Target -> Bubble" focus=[ev, hit, phases.cap, phases.tgt, phases.bub] wires=[w_ev, w_l2, w_c2t, w_t2b] caption="Clicks, keys, drags, and L2 listeners traverse Capture (root->target), Target, and Bubble (unless e.StopPropagation() stops it)."
@step "3. SetCapture() Drag Bypass" focus=[ev, hit, phases.tgt, ptr] wires=[w_ev, w_arm, w_byp] caption="Calling e.SetCapture() in OnPointerDown routes subsequent move/up/cancel events directly to the captor even outside its bounds."
```

### Chaining Shorthands, Full `Node.Input`, and Hit Modifiers

Shorthand modifiers (`.OnClick`, `.OnPointerDown`, `.OnPointerZoom`, `.OnHover`, `.OnKeyDown`, `.OnOutsidePress`, `.OnPan`, `.Cursor`, `.DragWindow`) **chain cleanly** when called multiple times on the same `Node` instead of overwriting earlier handlers. Reach for `.Input(ui.Input{...})` when you need capture-phase listeners, pointer move/up/cancel, OS Edit-menu commands (`"copy"`, `"paste"`, `"undo"`), layout-driven hover (`OnLayoutHover`), or non-rectangular `CustomHit` predicates.

Five hit-testing modifiers cover nearly every layout edge case:

- **`.HitSlop(ui.EdgeAll(8))`** expands an icon button's invisible hit box without changing layout.
- **`.Opaque()`** blocks pointer hits from passing through to siblings painted behind this node.
- **`.PassThrough()`** makes only this node invisible to hit-testing (children remain clickable); **`.PassThroughSubtree()`** ignores pointer, hover, and drop events for the entire subtree while keeping keyboard focus and accessibility intact.
- **`.PreserveFocus()`** prevents clicking a node (such as a Bold/Italic toolbar button) from stealing keyboard focus away from an active text editor.

For drag/pan gestures with slop thresholds and EMA velocity, use `.OnPan(ui.PanOpts{...})` (see [Scroll and Pan](/guides/motion/scroll-and-pan)).

### Window-Level Shortcuts (`ui.OnWindowShortcut`)

Register scope-bound hotkeys with `sysinput.ModPrimary` for cross-platform :kbd[⌘] (macOS) / :kbd[Ctrl] (Windows and Linux). `OnWindowShortcut` pins its entry via [`ui.Use`](/guides/core/roots-scopes-and-state#retaining-values-and-unmount-cleanup-uiuse), unregisters automatically on unmount, and automatically respects modal portals and active text inputs unless you opt out:

```go [shortcut.go]
ui.OnWindowShortcut(c, sysinput.KeyK, sysinput.ModPrimary, func() {
	paletteOpen.Set(true)
}, ui.ShortcutOpts{
	AllowInTextInput: true,  // Fire even while a text input is focused
	ModalExempt:      false, // Suppress when a modal portal sits above this scope
})
```

## Focus Management, Quiet Focus, and Traps

Focus in Etch separates **which node has focus** (`IsFocused`) from **whether a keyboard focus ring should be visible** (`IsFocusVisible`), keeping mouse interactions calm while making keyboard navigation unmistakable:

- **Pointer clicks and hover-switches are quiet (`FocusVisible == false`):** Clicking a button or switching menus with the mouse never flashes a keyboard focus ring.
- **Keyboard :kbd[Tab] / Arrow navigation and assistive `AccessPress` are visible (`FocusVisible == true`):** Shows the focus ring immediately.
- **Imperative `ref.Focus()` defaults to visible + scroll-into-view:** Pass `ref.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})` when transferring focus from a pointer click or hover-switch. In roving widgets (`kit/focus.RovingController`), call `roving.SetActive(idx)` on pointer clicks that preserve focus instead of jumping focus.
- **`TabIndex` ordering:** Positive `TabIndex` values (`> 0`) are visited before `0`; negative values (`< 0`) remain programmatically focusable via `Ref.Focus()` but are skipped by :kbd[Tab].
- **Focus traps and restoration:** Mounting a node with `FocusNode{Trap: true, RestoreFocus: true}` (or a modal `ui.PortalOpts{FocusTrap: true}`) pushes a `focusTrapEntry` capturing the prior focused node and visibility state, wraps :kbd[Tab] / :kbd[Shift]+:kbd[Tab] inside the trap (realizing deferred virtualized rows if needed), and automatically restores focus to the trigger when the trap unmounts.

Attach a `*ui.Ref` to read or drive focus with **O(1) targeted invalidation**—moving focus wakes only the losing and gaining scopes, and `ref.FocusWithin(c)` follows both physical ancestors and `PortalOpts.AnchorRef` logical portal chains:

```go [focus_ref.go]
searchRef := ui.Use[ui.Ref](c)

// Goroutine-safe focus commands (safe during build, handlers, or background goroutines):
searchRef.Focus()                                  // FocusVisible = true + scroll into view
searchRef.Focus(ui.FocusOpts{Quiet: true})         // Move focus without showing focus ring
searchRef.Focus(ui.FocusOpts{PreventScroll: true}) // Suppress ancestor ScrollIntoView
searchRef.Blur()

// O(1) targeted focus queries during build (pass nil in handlers for non-subscribing reads):
focused := searchRef.IsFocused(c)
ringVisible := searchRef.IsFocusVisible(c)
subtreeFocused := searchRef.FocusWithin(c)
```

For full `FocusNode`, `FocusOpts`, and `kit/focus` details, see [Input, Focus, and Accessibility Reference](/reference/core/input-focus-and-access) and [Kit Focus Reference](/reference/kit/focus).

## IME Composition and the UTF-16 Boundary

For standard single-line and multiline inputs, use [`kit/edit`](/guides/kit/edit) (`TextInput` and `TextArea`). When building a custom editor (code editor, rich document, terminal), attach `.TextInput(ui.TextInputOpts{...})` to bridge your node to native OS Input Method Editors (CJK pinyin/kana, dead keys, macOS accent popups, emoji pickers, dictation, and touch keyboards).

Calling `.TextInput(opts)` automatically applies `CursorText` (if unset) and marks the node focusable. Its runtime contract revolves around two clean boundaries:

1. **UTF-16 offsets everywhere:** Every `TextRange` and `TextSelection` offset on `sys/input.TextInputClient` is measured in **absolute UTF-16 code units** (matching macOS `NSRange`, Win32 TSF/IMM32, and Wayland IME). Convert to and from Go UTF-8 slices using `sys/input`'s zero-alloc helpers `UTF16Len`, `RunesInUTF16`, `UTF16ByteOffset`, and `NormalizeTextRange`.
2. **Automatic projection and sync (`viewTextInputClient`):** With the default `CaretInWindow: false`, `ui.Root` wraps your client in `viewTextInputClient`, which automatically projects `BoundsForRange` from node-local DIPs into window-space DIPs through L1 scroll offsets and GPU transforms (`ProjectNodeRect`), inverse-projects `IndexForPoint` (`WorldToLocalNode`), dispatches `EventTextInput` before `ReplaceText`, and calls `SyncTextInput()` after every IME mutation.

```lineform
@title "IME UTF-16 viewTextInputClient Projection & Sync"

sequence gap=0.9 {
  os: box "OS IME (UTF-16)" color=blue
  wrap: box "viewTextInputClient" accent
  l1: box "L1 Surface" color=cyan
  ed: box "Editor Client" color=green

  alt "Hit-Test & UTF-16 Edit" {
    os -> wrap "IndexForPoint(winDIP)" id=m1
    wrap -> l1 "WorldToLocalNode()" id=m2
    l1 --> wrap "nodeLocalDIP" id=m3
    wrap -> ed "ReplaceText(utf16)" id=m4
    ed -> wrap "SyncTextInput()" id=m5
  }
  opt "Candidate Popup (!CaretInWindow)" {
    os -> wrap "BoundsForRange(utf16)" id=m6
    wrap -> ed "localCaretRect" id=m7
    wrap -> l1 "ProjectNodeRect()" id=m8
    l1 --> wrap "winDIP (scroll+XF)" id=m9
    wrap --> os "CandidateRect" id=m10
  }
  opt "Window Blur (!windowFocused)" {
    os -> wrap "WindowBlur" id=m11
    wrap -> ed "clearTextInputState()" id=m12
    note ed "Discards uncommitted preedit"
  }
}

@step "1. Hit-Test & UTF-16 Edit" focus=[os, wrap, l1, ed] wires=[m1, m2, m3, m4, m5] caption="viewTextInputClient inverse-projects window DIPs via WorldToLocalNode, forwards UTF-16 ReplaceText, and auto-runs SyncTextInput()."
@step "2. L1 Caret Projection" focus=[os, wrap, l1, ed] wires=[m6, m7, m8, m9, m10] caption="ProjectNodeRect transforms node-local caret bounds through L1 scroll offsets and GPU transforms so candidate popups track scrolled editors."
@step "3. Window Blur Reset" focus=[os, wrap, ed] wires=[m11, m12] caption="Losing window focus triggers clearTextInputState() immediately so uncommitted marked text never lingers across window switches."
```

Two lifecycle rules keep custom editors rock-solid:

- **Programmatic edits and caret moves:** Whenever your editor moves the caret, updates selection, or edits text *outside* an IME callback, call `c.SyncTextInput()` (or `root.SyncTextInput()` on the UI thread) so the OS candidate window tracks the new caret position.
- **Window blur clears composition:** When the window loses focus (`!windowFocused`), Etch calls `clearTextInputState()` immediately so uncommitted marked text never lingers across window switches.

::callout{type="warning" title="UTF-16 surrogate-pair hazard"}
Supplementary-plane characters—such as emoji (`🚀`, ZWJ sequences) and CJK Extension B ideographs—occupy **2 UTF-16 code units** (a surrogate pair) for 1 Go `rune` (4 UTF-8 bytes). Never index Go UTF-8 strings or `[]rune` directly with `TextRange` offsets; always convert through `sys/input.UTF16Len`, `RunesInUTF16`, `UTF16ByteOffset`, and `NormalizeTextRange` (see [Platform Input & A11y Reference](/reference/platform/input-and-a11y)).
::

## Unified Drag and Drop

Etch unifies **in-window internal drags** and **native OS cross-app drags** behind the exact same `Node.DragSource`, `Node.DropTarget`, and [`sys/transfer`](/reference/platform/menus-dialogs-clipboard) data model:

1. **Internal drag (`Payload.Native == false`):** Zero OS session overhead, passes any Go value directly in `Payload.Local`, renders your declarative `DragSource.Preview` inside an automatic `PassThroughSubtree()` portal (`ZOrder: 1000000`) translated via L1 channels (**0 L2 rebuilds** during motion), and automatically **edge-scrolls** nested `.Scroll()` containers (`40 DIP` quadratic auto-scroll zone).
2. **Native OS drag (`Payload.Native == true`, or `win.StartDataDrag`):** Launches a real OS drag session (AppKit `NSDraggingSession`, Windows OLE `DoDragDrop`, Linux Wayland DnD) carrying `sys/transfer.Data` formats (`Text`, `HTML`, `Markdown`, `PNG`, `URIList`, `FileList`, or custom MIME types, eager `Bytes` or deferred `Lazy`). Same-process drops still resolve `Payload.Local` securely via a per-session token—never passing Go pointers through OS APIs.

::code-group

```go [drag_source.go]
// Draggable card supporting both L1 internal preview and native OS drag:
ui.Box(c).PadAll(12).Radius(8).Bg(ui.Hex(0x1E293B)).
	DragSource(ui.DragSource{
		Threshold: 6, // DIPs before drag begins (0 = OS TouchSlop)
		OnDragStart: func(e *ui.InputEvent) (ui.DragPayload, bool) {
			data := transfer.New(transfer.NewItem(
				transfer.Bytes(transfer.Text, []byte(card.Title)),
			))
			return ui.DragPayload{
				Data:       data,
				Local:      card,
				Operations: transfer.Copy | transfer.Move,
				Native:     false, // Set true to drag outside this window or to other apps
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
	Body(func() { ui.Text(c, card.Title) })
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
			return transfer.None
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

- Call `state, ok := c.ActiveDrag()` during build to dim the dragged source or highlight valid drop lanes.
- Etch automatically syncs the union of live `DropTarget.AcceptFormats` to the OS window (`syncDropFormats`). If OS files are dropped where no `DropTarget` accepts `transfer.FileList`, Etch falls back to `win.OnFileDrop`.

## Lazy Accessibility and Virtual Assistive Trees

Etch maintains a **lazy, zero-overhead native assistive tree** (macOS NSAccessibility, Windows UI Automation, Linux AT-SPI2). When no screen reader or assistive tool is connected (`c.Env().AccessibilityOn == false`), Etch builds zero accessibility nodes and treats `c.Announce`/`c.Alert` as no-ops. When a client attaches, Etch activates tree synchronization (throttled to a 100 ms flush cadence during continuous motion).

### Automatic Semantics, `Access`, and `UpdateAccess`

Even without explicit `.Access(...)`, Etch automatically infers semantics for [`ui.Text`](/guides/core/text-and-rich-text) (`RoleText`), `.TextInput(...)` (`RoleTextField`), `.OnClick(...)` (`RoleButton` + `ActionPress`), `.Focusable()` (`AccessFocusable`), and `.Disabled(true)` (`AccessDisabled`).

For rich custom controls, attach `.Access(ui.Access{...})`—or use **`.UpdateAccess(func(*ui.Access))`** and incremental shorthands (`.AddControls`, `.AddDescribedBy`, `.AddErrorMessage`, `.SetInvalid`, `.TestID`) when enriching existing `kit` controls so you never overwrite their role or states:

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
		TestID:       "volume-slider",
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

### Virtual Accessibility Children (`Node.AccessVirtual`) and Live Regions

For canvas-rendered or virtualized widgets (spreadsheets, code editors, node graphs) whose logical items are not arena nodes, attach `.AccessVirtual(provider)` implementing `ui.AccessProvider` (and optional `ui.AccessFocusedProvider` to report logical virtual focus). Etch encodes each virtual child under a stable 64-bit ID `(hostID << 32) | (index + 1)` and routes screen-reader actions straight back to `provider.AccessAction(index, kind, ev)`.

For dynamic status updates, use polite **`c.Announce(msg)`** (speaks after the current utterance) or assertive **`c.Alert(msg)`** (interrupts immediately), or structural live roles (`RoleStatus`, `RoleLog`, `RoleTimer`, `RoleAlert`). See the full `AccessProvider` and `ui.Access` API in the [Input, Focus, and Accessibility Reference](/reference/core/input-focus-and-access).

## Common Pitfalls

1. **Forgetting `e.SetCapture()` on drag-to-adjust controls:** Without pointer capture in `OnPointerDown`, dragging outside a slider thumb or splitter stops delivering `OnPointerMove` and `OnPointerUp`.
2. **Toolbar buttons stealing focus from editors:** Add `.PreserveFocus()` to formatting buttons (Bold, Italic, Find) so clicking them keeps the editor's selection and IME composition intact.
3. **Flashing keyboard focus rings on pointer clicks:** Use `ref.Focus(ui.FocusOpts{Quiet: true, PreventScroll: true})` for pointer-driven focus transfers or hover-switching (and `roving.SetActive(idx)` when a roving click should not move focus).
4. **Treating IME `TextRange` as UTF-8 bytes or Go runes:** Emoji and CJK Extension B characters take **2 UTF-16 code units** for 1 rune (4 UTF-8 bytes). Always convert through `sys/input` UTF-16 helpers.
5. **Omitting `Data` on native drags or `FileList` on file drop zones:** `Payload.Local` only resolves within the same process—populate `Payload.Data` when `Native: true`, and include `transfer.FileList` in `DropTarget.AcceptFormats` so Finder/Explorer drags activate your drop zone.
6. **Overwriting `kit` semantics with `.Access(...)`:** When enriching an existing control, use `.UpdateAccess(func(*ui.Access))` or `.AddDescribedBy(...)` so you preserve its built-in role, states, and actions.
