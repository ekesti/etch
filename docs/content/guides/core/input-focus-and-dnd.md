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

```lineform
@title "Input Dispatch Flow (L1 HitIndex -> L2 ui.Root)"

col gap=1.6 align=stretch {
  row gap=1.8 align=center {
    ev: box "OS Event" sub="sys/input" fill=solid detail="Pointer, wheel, zoom, or key event from OS host"
    hit: box "L1 HitIndex & Router" sub="Clip · Modal · HitSlop" accent detail="Evaluates clipping, modal portals, HitSlop, Opaque, and PassThrough"
    l1fast: box "Pure-L1 Fast Path" sub="Hover / Wheel (0 L2)" color=green fill=dots detail="Interactive hover/press leases, cursor, and scroll inertia stay in L1"
  }
  phases: group "L2 ui.Root Event Phases" badge="TREE" {
    row gap=1.6 align=center {
      cap: box "PhaseCapture" sub="root -> target" detail="Runs ancestor capture handlers before target"
      tgt: box "PhaseTarget" sub="hit or focused" accent detail="Invokes listeners on the hit or focused node"
      bub: box "PhaseBubble" sub="StopPropagation?" detail="Bubbles target -> root unless stopped"
    }
  }
  row gap=2 align=center {
    ptr: box "Pointer Capture" sub="e.SetCapture() bypasses hit" fill=hatch detail="Delivers drag move/up/cancel directly to captor until release"
    trap: box "FocusNode.Trap & Keys" sub="Tab wrap · Shortcuts" fill=dots detail="Constrains Tab inside active modals and dispatches OnWindowShortcut"
  }
}

ev -> hit -> l1fast "visual / wheel" color=green style=signal
hit#s -> phases.cap#n "needs L2" style=signal accent
phases.cap -> phases.tgt -> phases.bub
phases.tgt#s -> ptr#n "SetCapture()" style=dashed
phases.bub#s -> trap#n "Tab / hotkey" style=dashed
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

```lineform
@title "FocusVisible Contract, TabIndex & FocusTrap Restore Stack"

col gap=1.6 align=stretch {
  vis: group "FocusVisible Contract (Pointer vs. Keyboard)" {
    grid cols=2 col_gap=2.2 row_gap=1.3 {
      ptr: box "Pointer Click / Hover\nFocusOpts{Quiet: true}" sub="No ring flash" row=1 col=1 detail="Mouse clicks and hover-switches keep FocusVisible false"
      quiet: box "FocusVisible = false" sub="PreserveFocus skips jump" color=cyan fill=dots row=1 col=2 detail="Toolbar buttons with .PreserveFocus() leave editor focus untouched"
      kbd: box "Tab / Arrows / A11y\nRef.Focus() default" sub="Keyboard navigation" row=2 col=1 detail="Keyboard traversal, AccessPress, and default imperative focus"
      ring: box "FocusVisible = true" sub="Shows keyboard ring" color=green accent fill=solid row=2 col=2 detail="Matches .Interactive(Focus) and ref.IsFocusVisible(c)"
    }
  }
  trap: group "TabIndex Ordering & FocusTrap Restore Stack" badge="MODAL" {
    row gap=1.8 align=center {
      trig: box "Trigger Node" sub="Saved in focusTrapEntry" detail="Records restoreID, restoreKey, and restoreVis on trap mount"
      modal: box "Trap Subtree" sub="TabIndex >0 then 0\n(<0 skipped by Tab)" accent fill=hatch detail="Wraps Tab / Shift+Tab inside modal; CaptureShortcuts blocks global hotkeys"
      rest: box "Trap Unmounts" sub="Restores trigger + vis" color=green fill=solid detail="Returns focus to trigger if still alive and focusable"
    }
  }
}

vis.ptr -> vis.quiet
vis.kbd -> vis.ring style=signal accent
trap.trig -> trap.modal "push trap" -> trap.rest "pop & restore"
```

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
@title "IME UTF-16 viewTextInputClient Projection & Sync Flow"

col gap=1.6 align=stretch {
  os: box "OS IME Host (NSRange / TSF / Wayland)" sub="All TextRange & selection offsets in UTF-16 code units" fill=solid detail="Sends composition edits and queries caret rectangle for candidate popup"
  bridge: group "ui.Root IME Bridge & L1 Projection" badge="UTF-16" {
    grid cols=2 col_gap=3.0 row_gap=1.6 align=stretch {
      wrap: box "viewTextInputClient" sub="Wraps when !CaretInWindow\nBlur -> clearTextInputState" accent row=1 col=1 detail="Dispatches EventTextInput, forwards edits, and clears stale composition on window blur"
      proj: box "L1 Surface Projection" sub="ProjectNodeRect (local -> win)\nWorldToLocalNode (win -> local)" color=cyan fill=hatch row=1 col=2 detail="Applies L1 scroll and GPU transforms so candidate popups track scrolled editors"
      ed: box "Your TextInputClient" sub="UTF-16 <-> UTF-8 helpers\nNode-local DIPs" fill=dots row=2 col=1 detail="Your editor model implements sys/input.TextInputClient"
      sync: box "SyncTextInput()" sub="Auto after IME edit\nManual on caret move" color=green row=2 col=2 detail="Pushes updated caret rect and selection context back to OS IME"
    }
  }
}

os -> bridge.wrap "IME edit / query"
bridge.wrap <-> bridge.proj "scroll & xform" style=dashed
bridge.wrap -> bridge.ed "node-local UTF-16"
bridge.ed -> bridge.sync "edit / caret"
bridge.sync -> bridge.proj "project caret" style=signal accent
bridge.proj -> os "window-DIP caret" style=signal accent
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

```lineform
@title "Unified DnD: Internal L1 Preview vs. Native OS sys/transfer"

col gap=1.6 align=center {
  src: box "Node.DragSource" sub="Threshold (TouchSlop) -> OnDragStart" fill=solid detail="Starts drag after pointer moves past threshold"
  row gap=2.2 align=stretch {
    int: group "Internal Drag (Native: false)" badge="0-REBUILD" {
      col gap=1.3 align=stretch {
        prev: box "L1 Preview Portal" sub="ZOrder 1M · PassThrough" accent detail="Declarative Preview func(*ui.Ctx) translated in L1 without L2 rebuilds"
        scrl: box "Edge Auto-Scroll" sub="40 DIP quadratic · L1 scroll" color=cyan detail="Drives deepest ancestor .Scroll() channel automatically"
        loc: box "Payload.Local" sub="Direct Go value" detail="Zero serialization overhead inside the same window"
      }
    }
    nat: group "Native OS Drag (Native: true)" badge="CROSS-APP" {
      col gap=1.3 align=stretch {
        sess: box "OS Drag Session" sub="AppKit / OLE / Wayland" fill=dots detail="Drags across windows and into Finder, Explorer, or browsers"
        xfer: box "sys/transfer.Data" sub="Bytes / Lazy · FileList" color=green detail="Lazy providers materialize on drop and isolate panics"
        tok: box "Same-Process Token" sub="Resolves Local safely" detail="Never passes raw Go pointers across OS APIs"
      }
    }
  }
  dst: box "Node.DropTarget (or win.OnFileDrop)" sub="AcceptFormats synced via syncDropFormats · OnDragOver -> OnDrop" accent fill=solid detail="OnDragOver negotiates Copy/Move/None; unmatched OS files fall back to win.OnFileDrop"
}

src -> int.prev "in-window"
int.prev -> int.scrl -> int.loc -> dst
src -> nat.sess "cross-app"
nat.sess -> nat.xfer -> nat.tok -> dst
```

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

```lineform
@title "Lazy Assistive Tree & AccessVirtual Bridge"

col gap=1.6 align=center {
  gate: diamond "Env().AccessibilityOn?"
  row gap=2 align=stretch {
    off: box "Zero Overhead" sub="No tree build\nAnnounce / Alert no-op" fill=dots border=dashed detail="Default when no assistive client or uitest a11y flag is active"
    on: group "Active Assistive Sync (100 ms Motion Throttle)" accent {
      col gap=1.4 align=center {
        row gap=1.6 align=stretch {
          std: box "Arena Nodes" sub="Auto-infer +\nAccess / UpdateAccess" detail="Infers Text, TextField, Button, Focusable, Disabled + ARIA relations"
          virt: box "Node.AccessVirtual" sub="ID=(host<<32)|(idx+1)\nAccessFocusedProvider" color=cyan fill=hatch detail="Exposes canvas/grid items without creating arena nodes"
        }
        os: store "OS Assistive Host" sub="NSAccessibility · UIA · AT-SPI2" color=green fill=solid detail="Delivers tree updates, live announcements, and routes AccessAction back"
      }
    }
  }
}

gate -> off "false"
gate -> on.std "true" style=signal accent
gate -> on.virt "virtual host" style=signal
on.std -> on.os "tree & alerts"
on.virt <-> on.os "children / Action" style=dashed
```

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
