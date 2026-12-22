+++
title = "Menus, Dialogs, Clipboard & Transfer"
nav_title = "Menus, Dialogs & Clipboard"
description = "Exhaustive API reference for ekesti.dev/etch/sys/menu (incl. accelerator syntax and 29 roles), sys/dialog, sys/clipboard, and sys/transfer."
+++

# Menus, Dialogs, Clipboard & Transfer

Four portable :badge[CGO_ENABLED=0]{variant="accent"} packages handle native OS user-interaction surfaces and data exchange: `sys/menu`, `sys/dialog`, `sys/clipboard` :badge[System]{variant="info"}, and `sys/transfer` :badge[Leaf]{variant="tip"}.

For walkthroughs and recipes, see [Menus, Dialogs, and Clipboard Guide](/guides/platform-and-system/menus-dialogs-and-clipboard).

## Choosing the Right Surface

| Need | Use | Why / Trade-off |
| :--- | :--- | :--- |
| Native macOS screen-top bar, Windows per-window menu bar, Tray menu, or Dock menu | `sys/menu` (`SetAppMenu`, `SetWindowMenu`, `TrayOptions.Menu`, `macos.Dock.SetMenu`) | Native chrome, OS roles, localized standard items, macOS badges/palettes. On Linux, bar setters are no-ops (popups/tray work). |
| Custom-styled context menu, searchable command list, or identical Linux parity + `uitest` coverage | [`kit/overlay`](/reference/kit/overlay) (`Menu`, `ContextMenu`, `MenuBar`) | Full Etch styling, `Flyout: true` OS edge escape, testable inside headless `ui/uitest`. |
| Native OS file picker, save sheet, or system alert modal | `sys/dialog` (`Open`, `Save`, `SaveCopy`, `Message`, `Error`) | OS-native sheet/modal with sandbox/portal file access; blocks caller (use goroutine/`ui.Task` to avoid re-entrancy). |
| In-window app modal, multi-step form, or custom confirmation sheet | [`kit/overlay`](/reference/kit/overlay) (`Dialog`, `AlertDialog`, `Sheet`) | Non-blocking, styled in `ui.Root`, full focus trap and `ui/uitest` assertions. |
| Simple text/HTML/PNG/file clipboard read/write | `sys/clipboard` convenience helpers (`ReadText`, `WriteText`, `ReadImage`, `WriteImage`, `ReadFiles`, `WriteFiles`) | One-line calls; `ReadText()` normalizes Windows `CRLF` → `LF`. |
| Multi-format fallback (HTML + plain text + custom MIME), lazy serialization, or concealed secrets | `sys/clipboard.Write(transfer.Data, clipboard.Options{...})` | Advertises multiple formats via `transfer.Bytes` / `transfer.Lazy`; `Options.Concealed` hides passwords from clipboard history/sync. |
| Cross-app OS drag-and-drop payload | `sys/transfer` + `win.StartDataDrag` / `ui.Node.DragSource` (`Native: true`) / `DropTarget` | Pure-Go immutable byte model shared by clipboard and native DnD; never crosses OS boundary with Go pointers. |

---

## `sys/menu`

`ekesti.dev/etch/sys/menu` · :badge[System]{variant="info"} :badge[Thread-Safe Mutation]{variant="tip"} · Imports `etch`

Declarative native menus for application menu bars, per-window bars, context popups, tray menus, and macOS Dock menus.

### Platform Support Matrix

| Feature | macOS | Windows | Linux (Wayland) |
| :--- | :--- | :--- | :--- |
| `AppMenuSupported()` | `true` (default bar auto-installed when unset) | `true` | `false` (`SetAppMenu` is a no-op; handle shortcuts in-window) |
| `WindowMenuSupported()` | `false` (single screen-top app menu bar) | `true` (`win.SetAutoHideMenuBar(true)` reveals on Alt) | `false` (`SetWindowMenu` is a no-op) |
| Context popups (`Popup`, `PopupAt`, `c.PopupMenu`) | `true` | `true` | `true` |
| Icons (`NewMenuIcon`) | Every menu (supports `template` tinting) | Submenus and popups (check column on Win10; bar items show none) | Submenus, popups, tray where panel supports it (`template` ignored) |
| `Subtitle` | Second smaller line (macOS 14+); `"Label — Subtitle"` earlier | `"Label — Subtitle"` | `"Label — Subtitle"` |
| `Badge*` fields | Dedicated right-aligned monospaced-digit column; `KeepOpen` supports rounded/pill shapes | Appended inline; shape/colors ignored | Appended inline; shape/colors ignored |
| `KeepOpen` | `true` (custom-drawn; item and parent menus stay open on click) | Ignored | Ignored |
| `Palette` + `Swatch` | Inline color-swatch row in place of submenu | Normal submenu with swatch icons | Normal submenu with swatch icons |

### Full API Surface (`sys/menu`)

```go [sys_menu.go]
// Capability probes (pre-Run safe, goroutine-safe)
func AppMenuSupported() bool
func WindowMenuSupported() bool

// Menu bar attachment (SetAppMenu is pre-Run safe; SetWindowMenu requires a *etch.Window)
func AppMenu() *Menu
func SetAppMenu(m *Menu)
func WindowMenu(w *etch.Window) *Menu
func SetWindowMenu(w *etch.Window, m *Menu)

// Construction & icons (pre-Run safe)
func NewMenu(items []*MenuItem) *Menu
func Separator() *MenuItem
func NewMenuIcon(data []byte, template bool) (*MenuIcon, error)

// *Menu methods (Popup/PopupAt are NeedsApp-gated; structural edits auto-reinstall active bars)
func (m *Menu) Items() []*MenuItem
func (m *Menu) ItemByID(id string) *MenuItem
func (m *Menu) Append(items ...*MenuItem)
func (m *Menu) Insert(pos int, item *MenuItem)
func (m *Menu) Remove(ids ...string)
func (m *Menu) Popup(win *etch.Window)
func (m *Menu) PopupAt(win *etch.Window, x, y int)

// Thread-safe *MenuItem getters & live mutators (send targeted UpdateMenuItem patches)
func (it *MenuItem) GetLabel() string
func (it *MenuItem) SetLabel(label string)
func (it *MenuItem) GetSubtitle() string
func (it *MenuItem) SetSubtitle(subtitle string)
func (it *MenuItem) GetBadge() string
func (it *MenuItem) SetBadge(badge string)
func (it *MenuItem) SetBadgeAlign(align BadgeAlignment)
func (it *MenuItem) SetBadgeShape(shape BadgeShape)
func (it *MenuItem) SetBadgeColor(color string)
func (it *MenuItem) SetBadgeTextColor(color string)
func (it *MenuItem) SetAccelerator(acc string)
func (it *MenuItem) SetIcon(icon *MenuIcon)
func (it *MenuItem) IsEnabled() bool
func (it *MenuItem) SetEnabled(v bool)
func (it *MenuItem) IsVisible() bool
func (it *MenuItem) SetVisible(v bool)
func (it *MenuItem) IsChecked() bool
func (it *MenuItem) SetChecked(v bool)
```

### `MenuItem` Template Fields

Fill exported fields when building a template for `NewMenu`; after insertion, mutate live state exclusively via `*MenuItem` setter methods.

::param-field
+++
name = "ID"
type = "string"
lang = "go"
default = '""'
+++
Stable identifier used by `Menu.ItemByID(id)` and `Menu.Remove(ids...)`.
::

::param-field
+++
name = "Label"
type = "string"
lang = "go"
default = '""'
+++
Display title. When empty and `Role` is set, defaults to the role's localized label (auto-updated on `sys/locale` changes).
::

::param-field
+++
name = "Type"
type = "MenuItemType"
lang = "go"
default = '"" (inferred)'
+++
`MenuItemNormal` (`"normal"`), `MenuItemSeparator` (`"separator"`), `MenuItemSubmenu` (`"submenu"`), `MenuItemCheckbox` (`"checkbox"`), or `MenuItemRadio` (`"radio"`). When empty, inferred as `MenuItemSubmenu` if `Submenu != nil`, else `MenuItemNormal`.
::

::param-field
+++
name = "Role"
type = "MenuRole"
lang = "go"
default = '""'
+++
Assigns one of the 29 predefined platform behaviors, localized default labels, and accelerators (see [Menu Roles](#menu-roles)).
::

::param-field
+++
name = "Accelerator"
type = "string"
lang = "go"
default = '""'
+++
Keyboard shortcut hint and binding using [Accelerator Syntax](#accelerator-syntax) (e.g. `"CmdOrCtrl+Shift+N"`). Defaults to `Role`'s accelerator when empty.
::

::param-field
+++
name = "Disabled / Hidden"
type = "bool"
lang = "go"
default = "false"
+++
Initial disabled or hidden state. Mutate live with `SetEnabled(!disabled)` / `SetVisible(!hidden)`.
::

::param-field
+++
name = "Checked"
type = "bool"
lang = "go"
default = "false"
+++
Checked state for `MenuItemCheckbox` and `MenuItemRadio`. Automatically toggled (or radio-switched among adjacent `MenuItemRadio` siblings) **before** `Click` runs.
::

::param-field
+++
name = "KeepOpen"
type = "bool"
lang = "go"
default = "false"
+++
macOS only: custom-draws the item so clicking it keeps the menu and ancestor menus open (ignored on submenus and on Windows/Linux).
::

::param-field
+++
name = "ToolTip"
type = "string"
lang = "go"
default = '""'
+++
Hover tooltip string where supported by the OS menu backend.
::

::param-field
+++
name = "Icon"
type = "*MenuIcon"
lang = "go"
default = "nil"
+++
Icon created via `NewMenuIcon(pngBytes, template)` (PNG decoded once and deduplicated by FNV-1a hash + `template` flag using weak references; provide at least 32×32 px for the 16×16 pt box).
::

::param-field
+++
name = "Subtitle"
type = "string"
lang = "go"
default = '""'
+++
Secondary line under `Label` on macOS 14+; formatted as `"Label — Subtitle"` on earlier macOS, Windows, and Linux.
::

::param-field
+++
name = "Badge / BadgeAlign / BadgeShape / BadgeColor / BadgeTextColor"
type = "string / BadgeAlignment / BadgeShape"
lang = "go"
default = '"" / BadgeAlignRight / ""'
+++
Trailing text badge (e.g., count or latency). `BadgeAlign`: `BadgeAlignLeft` (`"left"`), `BadgeAlignCenter` (`"center"`), `BadgeAlignRight` (`"right"`, default). `BadgeShape`: `BadgeShapeSquare` (`"square"`), `BadgeShapeRounded` (`"rounded"`), `BadgeShapePill` (`"pill"`). `BadgeColor` / `BadgeTextColor` accept CSS color strings (`""` auto-contrasts white/black against `BadgeColor`).
::

::param-field
+++
name = "Swatch / Palette"
type = "string / bool"
lang = "go"
default = '"" / false'
+++
`Swatch` is a CSS color string for palette items; setting `Palette: true` on a parent submenu renders its child `Swatch` items as an inline color strip on macOS (normal submenu elsewhere).
::

::param-field
+++
name = "Submenu"
type = "[]*MenuItem"
lang = "go"
default = "nil"
+++
Child items for a submenu entry.
::

::param-field
+++
name = "Click"
type = "func(item *MenuItem, win *etch.Window)"
lang = "go"
default = "nil"
+++
Invoked on the **main thread** after checkbox/radio toggle and built-in role action. `win` is the owning window for window bars/popups, or the focused window (may be `nil`) for app/tray/Dock menus.
::

### Menu Roles

`sys/menu` defines **29 `MenuRole` constants** (`12` are macOS-only and auto-hidden on Windows/Linux). On macOS, omitting `SetAppMenu` auto-installs a default bar containing `RoleAppMenu`, `RoleFileMenu`, `RoleEditMenu`, `RoleViewMenu`, and `RoleWindowMenu`.

| Role Constant | Value | Default Accelerator | Scope & Built-in Behavior |
| :--- | :--- | :--- | :--- |
| `RoleUndo` | `"undo"` | `CmdOrCtrl+Z` | All OSes · Dispatches `"undo"` content command. |
| `RoleRedo` | `"redo"` | `Ctrl+Y` (Win) / `Shift+CmdOrCtrl+Z` | All OSes · Dispatches `"redo"` content command. |
| `RoleCut` | `"cut"` | `CmdOrCtrl+X` | All OSes · Dispatches `"cut"` content command. |
| `RoleCopy` | `"copy"` | `CmdOrCtrl+C` | All OSes · Dispatches `"copy"` content command. |
| `RolePaste` | `"paste"` | `CmdOrCtrl+V` | All OSes · Dispatches `"paste"` content command. |
| `RolePasteAndMatchStyle` | `"pasteAndMatchStyle"` | `Shift+Alt+CmdOrCtrl+V` | **macOS only** · Dispatches `"pasteAndMatchStyle"` content command. |
| `RoleDelete` | `"delete"` | *(none)* | All OSes · Dispatches `"delete"` content command. |
| `RoleSelectAll` | `"selectAll"` | `CmdOrCtrl+A` | All OSes · Dispatches `"selectAll"` content command. |
| `RoleToggleFullScreen` | `"togglefullscreen"` | `Ctrl+Cmd+F` (macOS) / `F11` | All OSes · Toggles target window fullscreen state. |
| `RoleMinimize` | `"minimize"` | `CmdOrCtrl+M` | All OSes · Minimizes target window. |
| `RoleZoom` | `"zoom"` | *(none)* | All OSes · Toggles maximize/unmaximize on target window. |
| `RoleClose` | `"close"` | `CmdOrCtrl+W` | All OSes · Closes target window. |
| `RoleOpenRecent` | `"openRecent"` | *(none)* | All OSes · Dynamic submenu backed by `sys/shell.RecentDocuments()` + "Clear Menu"; triggers `etch.App.OnOpenFile`. |
| `RoleQuit` | `"quit"` | `Cmd+Q` (macOS) / `Ctrl+Q` (Linux) / *(none Win)* | All OSes · Calls `etch.App.Quit()`. |
| `RoleAbout` | `"about"` | *(none)* | **macOS only** · AppKit About panel. |
| `RoleHide` | `"hide"` | `Cmd+H` | **macOS only** · Hides app (`NSApplication.hide:`). |
| `RoleHideOthers` | `"hideOthers"` | `Alt+Cmd+H` | **macOS only** · Hides other apps. |
| `RoleUnhide` | `"unhide"` | *(none)* | **macOS only** · Shows all hidden apps. |
| `RoleFront` | `"front"` | *(none)* | **macOS only** · Brings all app windows to front. |
| `RoleServices` | `"services"` | *(none)* | **macOS only** · AppKit Services submenu. |
| `RoleStartSpeaking` | `"startSpeaking"` | *(none)* | **macOS only** · AppKit Speech start. |
| `RoleStopSpeaking` | `"stopSpeaking"` | *(none)* | **macOS only** · AppKit Speech stop. |
| `RoleWindow` | `"window"` | *(none)* | **macOS only** · AppKit dynamic open-windows submenu. |
| `RoleHelp` | `"help"` | *(none)* | **macOS only** · AppKit Help submenu with search field. |
| `RoleAppMenu` | `"appMenu"` | *(none)* | **macOS only** · Container: About, Services, Hide/HideOthers/Unhide, Quit. |
| `RoleFileMenu` | `"fileMenu"` | *(none)* | All OSes · Container: `RoleClose` (macOS) or `RoleQuit` (Windows/Linux). |
| `RoleEditMenu` | `"editMenu"` | *(none)* | All OSes · Container: Undo, Redo, Cut, Copy, Paste (+ PasteAndMatchStyle & Speech on macOS), Delete, SelectAll. |
| `RoleViewMenu` | `"viewMenu"` | *(none)* | All OSes · Container: `RoleToggleFullScreen`. |
| `RoleWindowMenu` | `"windowMenu"` | *(none)* | All OSes · Container: Minimize, Zoom, Front (macOS) or Minimize, Close (Windows/Linux). |

### Accelerator Syntax

Electron-style `+`-separated strings parsed by `internal/os/accel` and shared by `sys/menu` (`MenuItem.Accelerator`) and [`sys/shell.GlobalShortcut`](/reference/platform/shell-and-system). Parsing is case-insensitive and trims whitespace around `+`.

| Category | Accepted Tokens | Canonical Resolution |
| :--- | :--- | :--- |
| **Primary (portable)** | `CmdOrCtrl`, `CommandOrControl` | `Super` (:kbd[⌘]) on `darwin`/`ios`; `Ctrl` on Windows/Linux |
| **Super / Command** | `Command`, `Cmd`, `Super`, `Meta`, `Win` | `Super` |
| **Control** | `Control`, `Ctrl` | `Ctrl` |
| **Alt / Option** | `Alt`, `Option`, `AltGr` | `Alt` |
| **Shift** | `Shift` | `Shift` |
| **Single characters** | Any single rune (`A`–`Z`, `0`–`9`, `,`, `.`, `=`, `/`, `\`, `[`, `]`, etc.), plus `Plus` or trailing `++` (`"CmdOrCtrl++"`) | Lowercased single character (`"+"` for `Plus`/`++`) |
| **Function keys** | `F1` through `F24` | `F1`–`F24` |
| **Navigation & Editing** | `Enter`/`Return`, `Tab`, `Space`, `Backspace`, `Delete`/`Del`, `Insert`/`Ins`, `Escape`/`Esc`, `Up`, `Down`, `Left`, `Right`, `Home`, `End`, `PageUp`, `PageDown` | Canonical PascalCase name |
| **Numpad** | `Num0`–`Num9`, `NumDec`, `NumAdd`, `NumSub`, `NumMult`, `NumDiv` | Canonical `Num*` name |
| **Locks & Media** | `CapsLock`, `NumLock`, `ScrollLock`, `PrintScreen`, `VolumeUp`, `VolumeDown`, `VolumeMute`, `MediaNextTrack`, `MediaPreviousTrack`, `MediaStop`, `MediaPlayPause` | Canonical PascalCase name |

---

## `sys/dialog`

`ekesti.dev/etch/sys/dialog` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} · Imports `etch`

Native OS file open/save/save-copy pickers and modal alert/confirmation dialogs. All five functions are `NeedsApp`-gated (**panic on main thread before `App.Run()`**), block until dismissed, and return `etch.ErrLoopStopped` if the event loop exits while waiting.

::callout
+++
type = "important"
title = "Main-thread re-entrancy"
+++
When called on the **main thread**, Etch pumps native OS events while waiting for the dialog to close — other click/timer/window handlers may execute re-entrantly. Call `sys/dialog` from a background goroutine or [`ui.Task`](/reference/core/roots-scopes-and-state) if re-entrancy is undesirable, then publish results via `State.Set`, `root.Post`, or `etch.RunOnMain`.
::

### Full API Surface (`sys/dialog`)

```go [sys_dialog.go]
func Open(opts OpenOptions) ([]string, error)                          // nil, nil on cancel
func Save(opts SaveOptions) (string, error)                            // "", nil on cancel
func SaveCopy(path, name string, opts ...SaveCopyOptions) (string, error) // "", nil on cancel
func Message(opts MessageOptions) (MessageResult, error)
func Error(title, content string, opts ...ErrorOptions)

type FileFilter struct {
	Name       string
	Extensions []string // with or without dot ("png", ".png"), or "*"
	MIMETypes  []string // e.g. "image/png", "image/*" (UTType / GTK / Windows registry)
}

type MessageKind string
const (
	MessageNone     MessageKind = "none"
	MessageInfo     MessageKind = "info"
	MessageWarning  MessageKind = "warning"
	MessageError    MessageKind = "error"
	MessageQuestion MessageKind = "question"
)

type MessageResult struct {
	Button          int  // clicked button index, or -1 if dismissed with CancelButton == -1
	CheckboxChecked bool // final state of optional checkbox
}
```

### `OpenOptions`, `SaveOptions`, `SaveCopyOptions`, `ErrorOptions`

::param-field
+++
name = "Parent"
type = "*etch.Window"
lang = "go"
default = "nil"
+++
Shared by `OpenOptions`, `SaveOptions`, `SaveCopyOptions`, `MessageOptions`, and `ErrorOptions`. Attaches as a window sheet on macOS or modal owner on Windows/Linux.
::

::param-field
+++
name = "Title / DefaultPath / ButtonLabel / Message"
type = "string"
lang = "go"
default = '""'
+++
Dialog title, initial directory or suggested file path, custom confirm button text, and prompt text above the file list (macOS).
::

::param-field
+++
name = "NameFieldLabel"
type = "string"
lang = "go"
default = '""'
+++
`SaveOptions` only: replaces the label in front of the filename input field (macOS).
::

::param-field
+++
name = "Filters"
type = "[]FileFilter"
lang = "go"
default = "nil"
+++
Restricts visible files by `Extensions` and/or `MIMETypes` (mapped to macOS 11+ `UTType`, GTK MIME patterns, and Windows registry/PerceivedType extensions). Union of extensions and MIME types matches.
::

::param-field
+++
name = "Directory / Multiple"
type = "bool"
lang = "go"
default = "false"
+++
`OpenOptions` only: `Directory` picks folders instead of files (resolves Windows Libraries to their backing save folder); `Multiple` enables multi-selection.
::

::param-field
+++
name = "ShowHiddenFiles / CreateDirectories / TreatPackagesAsDirectories"
type = "bool"
lang = "go"
default = "false"
+++
Shared by `OpenOptions` and `SaveOptions`: show dotfiles, display macOS "New Folder" button, or allow browsing inside macOS `.app`/document package bundles.
::

### `MessageOptions`

::param-field
+++
name = "Type"
type = "MessageKind"
lang = "go"
default = "MessageNone"
+++
Dialog icon kind: `MessageNone`, `MessageInfo`, `MessageWarning`, `MessageError`, or `MessageQuestion`.
::

::param-field
+++
name = "Title / Message / Detail"
type = "string"
lang = "go"
default = '""'
+++
Window/sheet title, primary message text, and smaller secondary explanation (`Detail`).
::

::param-field
+++
name = "Buttons"
type = "[]string"
lang = "go"
default = '["OK"]'
+++
Ordered button labels. When empty, defaults to a single localized `"OK"` button.
::

::param-field
+++
name = "DefaultButton"
type = "int"
lang = "go"
default = "0"
+++
Index activated by :kbd[Enter]. `-1` disables Enter on macOS (maps to `0` on Windows; GTK gives Enter to the focused control).
::

::param-field
+++
name = "CancelButton / HasCancelButton"
type = "int / bool"
lang = "go"
default = "auto / false"
+++
Index activated by :kbd[Esc] (and :kbd[Cmd+.] on macOS). When `CancelButton == 0 && !HasCancelButton`, auto-selects the first button labeled `"Cancel"` or `"No"` (else index `0`, even if destructive). Set `HasCancelButton: true` to explicitly bind index `0` as Cancel. Set `CancelButton: -1` for no cancel binding (Esc does nothing on macOS; dismissing reports `MessageResult.Button == -1` on Windows task dialogs and Linux).
::

::param-field
+++
name = "DestructiveButtons"
type = "[]int"
lang = "go"
default = "nil"
+++
Button indices whose action is irreversible; styled destructively on macOS 11+ and Linux (macOS may prevent :kbd[Enter] from activating a destructive button even if set as `DefaultButton`).
::

::param-field
+++
name = "CheckboxLabel / CheckboxChecked"
type = "string / bool"
lang = "go"
default = '"" / false'
+++
Optional checkbox label and initial state; final value returns in `MessageResult.CheckboxChecked`.
::

---

## `sys/clipboard`

`ekesti.dev/etch/sys/clipboard` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"}

Multi-format OS clipboard read/write (eager or lazy `transfer.Data`), confidential `Concealed` writes, flush-on-exit persistence, and coalesced external change observation.

### Full API Surface (`sys/clipboard`)

```go [sys_clipboard.go]
// Sentinel errors
var ErrChanged     error // ownership changed mid-read (never mixes two owners' bytes)
var ErrPersistence error // Linux without clipboard manager; providers still materialized
var ErrReentrant   error // transfer.Lazy provider attempted to read or write clipboard

type Options struct {
	OnRelease func() // main thread, once, after native providers finish (replace/Clear/Flush/quit)
	Concealed bool   // marks confidential payload to skip clipboard history & cloud sync
}

// General multi-format API (all NeedsApp-gated)
func Formats() []transfer.Format
func Read(formats ...transfer.Format) (transfer.Data, error)
func ReadFormat(format transfer.Format) ([]byte, error)
func Write(data transfer.Data, options ...Options) error
func Clear()
func Flush() error

// Convenience helpers (all NeedsApp-gated)
func ReadText() string
func WriteText(text string) error
func ReadHTML() string
func WriteHTML(markup string) error
func ReadImage() []byte
func WriteImage(data []byte) error
func ReadFiles() ([]string, error)
func WriteFiles(paths ...string) error

// Change observation (WatchSupported is NeedsApp-gated; Watch queues until WhenReady)
func WatchSupported() bool
func Watch(fn func()) (off func())
```

### Behavioral Contracts (`sys/clipboard`)

| Function / Field | Contract & Platform Behavior |
| :--- | :--- |
| `Formats()` | Discovers advertised `transfer.Format`s **without** invoking remote lazy providers. Pair with `transfer.PreferredFormat(...)`. |
| `Read(formats...)` | With no args, reads all advertised formats (empty clipboard → empty `Data, nil`). With explicit formats, reads only matching alternatives and returns `transfer.ErrFormat` if none match. Returned `Data` is immutable, provider-free, and goroutine-safe. |
| `ReadText()` vs `Read(transfer.Text)` | `ReadText()` normalizes Windows `CRLF` → `LF`; use `Read(transfer.Text)` or `ReadFormat(transfer.Text)` to preserve raw bytes. |
| `WriteHTML(markup)` | Writes `text/html` only; to supply a plain-text fallback alongside HTML, call `Write` with both `transfer.HTML` and `transfer.Text` representations in one `transfer.Item`. |
| `WriteImage(png)` | Validates the PNG header before writing `image/png`. |
| `ReadFiles()` / `WriteFiles(paths...)` | `ReadFiles()` returns local paths only (remote URLs ignored; opens/modifies no files). `WriteFiles()` requires absolute paths. |
| `Options.Concealed` | **macOS:** `org.nspasteboard.ConcealedType` + current-host only (blocks Universal Clipboard). **Windows:** `ExcludeClipboardContentFromMonitorProcessing` (blocks Clipboard History & sync). **Linux:** `x-kde-passwordManagerHint`. Preserved across `Flush()`. |
| `Options.OnRelease` | Runs once on the **main thread** after outer native clipboard operations unwind (safe to write a new clipboard inside it). Never fires if `Write` fails; closing a window does **not** release app-owned clipboard ownership. |
| `Flush()` | Materializes lazy providers into native storage and releases provider resources on success (errors keep ownership intact). Called automatically on best-effort basis during `etch.App.Quit()`. Returns `ErrPersistence` on Linux without a clipboard manager. |
| `Watch(fn)` | Coalesces bursts and delivers `fn` on the **main thread**. Calling `off()` unregisters the listener and stops OS observation when the last listener is removed. Safe to call before `App.Run()` (defers activation to `WhenReady`). |

---

## `sys/transfer`

`ekesti.dev/etch/sys/transfer` · :badge[Leaf]{variant="tip"} :badge[Pure Go]{variant="tip"} · 0 Etch imports

Immutable, pure-stdlib data transfer model shared by `sys/clipboard`, `etch.Window.StartDataDrag`, and [`ui.Node.DragSource` / `DropTarget`](/reference/core/input-focus-and-access).

### Full API Surface (`sys/transfer`)

```go [sys_transfer.go]
var ErrFormat        error // requested item or representation unavailable
var ErrProviderPanic error // lazy provider panicked (contained at data boundary)

type Format string
const (
	Text     Format = "text/plain"
	HTML     Format = "text/html"
	URIList  Format = "text/uri-list"
	FileList Format = "application/x-etch-file-list" // exposed natively as OS file list + text/uri-list
	PNG      Format = "image/png"
	Markdown Format = "text/markdown"                // net.daringfireball.markdown on macOS
)
func PreferredFormat(offered []Format, preferred ...Format) (Format, bool)

type Operation uint8
const (
	None Operation = 0
	Copy Operation = 1
	Move Operation = 2
)
func (o Operation) Allowed() Operation // defaults 0 -> Copy; strips unsupported bits
func Negotiate(source, destination, suggested Operation) Operation

type Representation struct { /* unexported */ }
func Bytes(format Format, b []byte) Representation
func Lazy(format Format, provider func() ([]byte, error)) Representation

type Item struct { /* unexported */ }
func NewItem(reps ...Representation) Item // PANICS on duplicate formats or 0 reps
func (i Item) Formats() []Format
func (i Item) Read(format Format) ([]byte, error)

type Data struct { /* unexported */ }
func New(items ...Item) Data
func TextData(text string) Data
func URLData(raw string) (Data, error)
func FileData(paths ...string) (Data, error) // paths must be absolute; no I/O performed
func (d Data) Items() []Item
func (d Data) Formats() []Format
func (d Data) Preferred(formats ...Format) (Format, bool)
func (d Data) Read(format Format) ([]byte, error)
func (d Data) Files() ([]string, error) // local file:// paths only; remote authorities ignored
func (d Data) URLs() ([]string, error)  // ignores URI-list comments (#) and blank lines
func (d Data) Materialize(formats []Format) (Data, error)
func (d Data) Snapshot() Data

type Offer struct {
	Formats    []Format
	Operations Operation
	Suggested  Operation
}
func (o Offer) Preferred(formats ...Format) (Format, bool)

type DragOptions struct {
	Operations Operation
	Preview    image.Image // copied at drag start; 1..4096 px, displayed at 1 px per DIP
	Hotspot    image.Point // anchor in preview image pixels
	Done       func(Result) // main thread, called exactly once
}

type DropOptions struct {
	Formats    []Format   // empty accepts none
	Operations Operation  // 0 permits Copy
}

type Drop struct {
	Data      Data      // detached from native session; goroutine-safe
	Operation Operation
}

type Result struct {
	Operation Operation   // None means no drop occurred
	Canceled  bool        // drag ended without drop (released over no target or canceled)
	Escaped   bool        // explicitly aborted (Esc, CancelDataDrag, or source window closed)
	Point     image.Point // end cursor position in screen coordinates
	Err       error
}
```

### `Negotiate`, `Lazy`, and `Data.Read` Rules

- **`Negotiate(source, destination, suggested)`:** Intersects `source` and `destination`; if `suggested` is permitted by both, returns `suggested`; otherwise prefers `Copy`, then `Move`, else `None`.
- **`Lazy` providers:** Execute at most once per `Snapshot` (each `clipboard.Write` and `StartDataDrag` snapshots automatically); errors are cached too. Native integrations invoke `Lazy` **synchronously on the main thread** — never block on another main-thread action or access `sys/clipboard` (`ErrReentrant`). Panics inside `Lazy` are recovered and returned as `ErrProviderPanic` (one of only two internal panic boundaries in Etch).
- **`Data.Read(format)`:** Joins multi-item `Text` with `\n` and `URIList` with `\r\n`; other formats return the first matching item (macOS preserves multiple items natively).

---

## Invariants & Anti-Patterns

- **Never mutate `MenuItem` struct fields after `NewMenu`:** Direct field writes race with snapshots and skip `UpdateMenuItem` patches. Always call `item.SetEnabled`, `item.SetLabel`, `item.SetChecked`, etc.
- **Do not assume `sys/menu` app/window bars exist on Linux:** Check `menu.AppMenuSupported()` / `menu.WindowMenuSupported()` and handle shortcuts via `ui.OnWindowShortcut` or render a [`kit/overlay`](/reference/kit/overlay) menu bar when `false`.
- **Never delete drag-source files unconditionally:** Etch never deletes source files. Remove source items only in `DragOptions.Done` when `res.Err == nil && !res.Canceled && res.Operation == transfer.Move`.
- **Guard against `transfer.NewItem` panics:** Passing zero representations or duplicate `Format` keys to `transfer.NewItem` panics immediately.
- **Never call `sys/dialog` synchronously inside a re-entrancy-sensitive UI event handler without guarding state:** Because main-thread dialogs pump OS events, the same button could be clicked twice unless disabled or launched in a `ui.Task`/goroutine.
- **Never read/write `sys/clipboard` inside a `transfer.Lazy` callback:** Fails with `clipboard.ErrReentrant`.

## Verification Hooks (`etch ctl` & `ui/uitest`)

- **Menu shortcut dispatch in live mode:** `go tool etch ctl input key CmdOrCtrl+N` routes through the probe server's `MatchMenuShortcut` hook against active enabled/visible `sys/menu` items. See [`etch ctl` Reference](/reference/tooling/ctl).
- **Live role localization check:** Run `go tool etch ctl i18n locale ja` to verify that `sys/menu` role items (without custom `Label`) and built-in `sys/dialog` labels relabel immediately.
- **Headless testing (`ui/uitest`):** Native OS dialogs (`sys/dialog`), OS menu bars (`sys/menu`), and the live desktop clipboard (`sys/clipboard`) are outside `ui.Root`. Unit-test pure `sys/transfer` payloads (`New`, `Negotiate`, `Materialize`, `Lazy` panic containment) directly under `CGO_ENABLED=0 go test ./...`, and test in-window menus/dialogs/DnD via [`ui/uitest`](/reference/tooling/uitest) (`RightClick`, `Drag`, `EnableFlyouts`).
