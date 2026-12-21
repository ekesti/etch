+++
title = "Menus, Dialogs, and Clipboard"
nav_title = "Menus, Dialogs, and Clipboard"
description = "Native OS menus (sys/menu), file and alert dialogs (sys/dialog), rich and watched clipboard I/O (sys/clipboard), and cross-app drag-and-drop (sys/transfer)."
+++

# Menus, Dialogs, and Clipboard

Four portable packages :badge[sys/*]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"} handle user interaction with the OS (`sys/menu`, `sys/dialog`, `sys/clipboard`, `sys/transfer`): native menus, blocking file/alert dialogs, rich/watched clipboard I/O, and the shared cross-app drag-and-drop data model.

## 1. Native Menus (`sys/menu`)

`sys/menu` builds thread-safe native menus from `*menu.MenuItem` templates for app bars (`menu.SetAppMenu`), per-window bars (`menu.SetWindowMenu`), context popups (`m.Popup`, `m.PopupAt`, `c.PopupMenu`), system trays (`shell.Tray`), and the macOS Dock (`macos.Dock`).

### Platform Support Matrix

| Feature | macOS | Windows | Linux |
| :--- | :--- | :--- | :--- |
| `AppMenuSupported()` | Yes (default bar auto-installed) | Yes | No (no-op; handle shortcuts in-window) |
| `WindowMenuSupported()` | No (single app menu bar) | Yes (`AutoHideMenuBar` supported) | No (no-op) |
| Popups (`Popup`, `PopupAt`, `c.PopupMenu`) | Yes | Yes | Yes |
| Icons (`NewMenuIcon`) | Every menu (supports `template` tinting) | Submenus and popups (check column on Win10) | Submenus, popups, tray (template ignored) |
| `Subtitle` | Second line (macOS 14+); `"Label — Subtitle"` earlier | `"Label — Subtitle"` | `"Label — Subtitle"` |
| `Badge*` fields | Dedicated right-aligned monospaced column; `KeepOpen` supports rounded/pill shapes | Appended inline; shape/colors ignored | Appended inline; shape/colors ignored |
| `KeepOpen` | Yes (custom-drawn, stays open on click) | Ignored | Ignored |
| `Palette` + `Swatch` | Inline color-swatch strip | Normal submenu with swatch icons | Normal submenu with swatch icons |

::callout
+++
type = "tip"
title = "Pre-Run probes and macOS default bar"
+++
`menu.AppMenuSupported()`, `menu.WindowMenuSupported()`, `menu.NewMenu`, and `menu.SetAppMenu` are safe before `etch.App.Run` and from any goroutine. On macOS, omitting `SetAppMenu` auto-installs a default bar (`RoleAppMenu`, `RoleFileMenu`, `RoleEditMenu`, `RoleViewMenu`, `RoleWindowMenu`).
::

### Building Menus, Types and Roles

Use `menu.NewMenu([]*menu.MenuItem{...})` and `menu.Separator()`. Empty `Type` infers `MenuItemSubmenu` when `Submenu != nil`, else `MenuItemNormal`.

```go [app_menu.go]
func buildAppMenu(onNew func(*etch.Window), onToggleSidebar func(bool)) *menu.Menu {
	return menu.NewMenu([]*menu.MenuItem{
		{Role: menu.RoleAppMenu}, // hidden on Windows & Linux
		{
			Label: "File",
			Submenu: []*menu.MenuItem{
				{ID: "file.new", Label: "New Document", Accelerator: "CmdOrCtrl+N", Click: func(_ *menu.MenuItem, win *etch.Window) { onNew(win) }},
				{Role: menu.RoleOpenRecent}, // synced with sys/shell.RecentDocuments()
				menu.Separator(),
				{Role: menu.RoleClose},
				{Role: menu.RoleQuit},
			},
		},
		{Role: menu.RoleEditMenu},
		{
			Label: "View",
			Submenu: []*menu.MenuItem{
				{
					ID: "view.sidebar", Label: "Show Sidebar", Type: menu.MenuItemCheckbox,
					Checked: true, Accelerator: "CmdOrCtrl+\\",
					Click: func(it *menu.MenuItem, _ *etch.Window) { onToggleSidebar(it.IsChecked()) }, // already toggled
				},
				menu.Separator(),
				{ID: "density.compact", Label: "Compact", Type: menu.MenuItemRadio},
				{ID: "density.comfortable", Label: "Comfortable", Type: menu.MenuItemRadio, Checked: true},
				menu.Separator(),
				{Role: menu.RoleToggleFullScreen},
			},
		},
		{Role: menu.RoleWindowMenu},
	})
}
```

| Item Type | Constant | Behavior |
| :--- | :--- | :--- |
| Action | `MenuItemNormal` | Clickable item (default when `Submenu == nil`). |
| Divider | `MenuItemSeparator` | Visual divider (`menu.Separator()`). |
| Submenu | `MenuItemSubmenu` | Expands `Submenu` (default when `Submenu != nil`). |
| Toggle | `MenuItemCheckbox` | Toggles `Checked` before invoking `Click`. |
| Radio | `MenuItemRadio` | Checks clicked item and unchecks adjacent `MenuItemRadio` siblings before `Click`. |

Roles supply a localized default `Label` (auto-updated on [`sys/locale`](./i18n-and-localization.md) changes unless customized), platform `Accelerator`, and built-in handler. **macOS-only** roles are auto-hidden on Windows/Linux:

| Role Constant | Default Accelerator | Behavior |
| :--- | :--- | :--- |
| `RoleUndo` | `CmdOrCtrl+Z` | Sends `"undo"` content command. |
| `RoleRedo` | `Ctrl+Y` (Win) / `Shift+CmdOrCtrl+Z` | Sends `"redo"` content command. |
| `RoleCut`, `RoleCopy`, `RolePaste` | `CmdOrCtrl+X/C/V` | Sends `"cut"`, `"copy"`, `"paste"`. |
| `RolePasteAndMatchStyle` | `Shift+Alt+CmdOrCtrl+V` | macOS only; sends `"pasteAndMatchStyle"`. |
| `RoleDelete` | *(none)* | Sends `"delete"`. |
| `RoleSelectAll` | `CmdOrCtrl+A` | Sends `"selectAll"`. |
| `RoleToggleFullScreen` | `Ctrl+Cmd+F` (macOS) / `F11` | Toggles fullscreen. |
| `RoleMinimize` / `RoleZoom` / `RoleClose` | `CmdOrCtrl+M` / *(none)* / `CmdOrCtrl+W` | Minimizes, maximizes, or closes target window. |
| `RoleOpenRecent` | *(none)* | Dynamic submenu from `shell.RecentDocuments()` + "Clear Menu". |
| `RoleQuit` | `Cmd+Q` (macOS) / `Ctrl+Q` (Linux) / *(none Win)* | Calls `etch.App.Quit()`. |
| `RoleAbout`, `RoleHide` (`Cmd+H`), `RoleHideOthers` (`Alt+Cmd+H`), `RoleUnhide`, `RoleFront`, `RoleServices`, `RoleStartSpeaking`, `RoleStopSpeaking`, `RoleWindow`, `RoleHelp` | Per-role | macOS-only AppKit roles and submenus. |
| `RoleAppMenu`, `RoleFileMenu`, `RoleEditMenu`, `RoleViewMenu`, `RoleWindowMenu` | *(none)* | Standard container submenus (`RoleAppMenu` is macOS-only). |

::callout
+++
type = "note"
title = "Main-thread Click callbacks"
+++
`Click` runs on the **main thread**. On Windows/Linux, `win` is the window owning the menu bar or popup; for app-level or tray menus, `win` is the focused window (may be `nil`).
::

### Accelerator Syntax

Electron-style `+`-separated strings shared with `sys/shell.GlobalShortcut`:

- **Modifiers**: `CmdOrCtrl` / `CommandOrControl` (:kbd[⌘] on macOS/iOS, :kbd[Ctrl] on Windows/Linux), `Cmd` / `Command` / `Super`, `Ctrl` / `Control`, `Alt` / `Option`, `Shift`.
- **Keys**: `A`–`Z`, `0`–`9`, punctuation (`,`, `.`, `=`, `+`/`Plus`, etc.), `F1`–`F24`, `Enter`/`Return`, `Tab`, `Space`, `Backspace`, `Delete`/`Del`, `Insert`/`Ins`, `Escape`/`Esc`, `Up`/`Down`/`Left`/`Right`, `Home`/`End`/`PageUp`/`PageDown`, `Num0`–`Num9`, `NumDec`/`Add`/`Sub`/`Mult`/`Div`, locks, `PrintScreen`, and media/volume keys.

### Icons, Badges, Palettes and Live Updates

```go [menu_icon.go]
icon, err := menu.NewMenuIcon(folderPNG, true) // >=32x32 px PNG; template=true tints on macOS
if err == nil {
	item.SetIcon(icon)
}
```

`NewMenuIcon` deduplicates by FNV-1a hash + `template` flag using weak references. Badge fields: `BadgeAlign` (`BadgeAlignLeft`, `Center`, `Right`), `BadgeShape` (`BadgeShapeSquare`, `Rounded`, `Pill`), `BadgeColor`, and `BadgeTextColor` (CSS strings). Setting `Palette: true` displays child `Swatch` colors as an inline strip on macOS.

After adding a `MenuItem` to a `Menu`, **mutate only via setters** so native menus receive targeted `UpdateMenuItem` patches (structural calls re-snapshot automatically; popups snapshot per invocation):

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `SetEnabled` / `IsEnabled` | `SetEnabled(bool)`, `IsEnabled() bool` | Toggles item interactivity. |
| `SetVisible` / `IsVisible` | `SetVisible(bool)`, `IsVisible() bool` | Shows or hides the item. |
| `SetChecked` / `IsChecked` | `SetChecked(bool)`, `IsChecked() bool` | Updates check state (auto-unchecks radio siblings). |
| `SetLabel` / `GetLabel` | `SetLabel(string)`, `GetLabel() string` | Updates displayed title. |
| `SetSubtitle` / `GetSubtitle` | `SetSubtitle(string)`, `GetSubtitle() string` | Updates secondary line. |
| `SetBadge*` / `GetBadge` | `SetBadge(string)`, `SetBadgeAlign`, `SetBadgeShape`, `SetBadgeColor`, `SetBadgeTextColor` | Updates trailing badge text and style. |
| `SetAccelerator` / `SetIcon` | `SetAccelerator(string)`, `SetIcon(*MenuIcon)` | Updates shortcut hint or icon. |
| `Menu.Append` / `Insert` / `Remove` | `Append(...*MenuItem)`, `Insert(int, *MenuItem)`, `Remove(...string)` | Structural mutations; auto-reinstall active bars. |
| `Menu.ItemByID` / `Items` | `ItemByID(string) *MenuItem`, `Items() []*MenuItem` | Tree lookup or shallow copy. |

### Attaching and Presenting Context Menus

```go [attach_menus.go]
menu.SetAppMenu(appMenu)
if menu.WindowMenuSupported() {
	menu.SetWindowMenu(win, docMenu)
	win.SetAutoHideMenuBar(true) // reveal on Alt (Windows)
}
ctxMenu.Popup(win)            // at pointer; blocks until closed
ctxMenu.PopupAt(win, 120, 80) // (120, 80) DIPs from window top-left

// Recommended inside ui.Root:
func ContextArea(c *ui.Ctx, ctxMenu *menu.Menu) ui.Node {
	return ui.Box(c).Input(ui.Input{
		OnPointerDown: func(ev *ui.InputEvent) {
			if ev.Button == input.ButtonSecondary {
				c.PopupMenu(ctxMenu, float64(ev.WindowX), float64(ev.WindowY))
			}
		},
	})
}
```

### Native `sys/menu` vs. Headless `kit/overlay.Menu`

| Dimension | `sys/menu` | `kit/overlay.Menu` / `ContextMenu` |
| :--- | :--- | :--- |
| **App/Window Bars and Tray/Dock** | Yes | No (in-window or OS flyout) |
| **Styling and Content** | Native chrome, roles, macOS badges/swatches | Full custom Etch widgets, search, previews |
| **Window-Edge Escape** | Native OS surface | Set `Flyout: true` for OS-backed [`ui.Flyout`](../core/flyouts-and-portals.md) |
| **Linux Parity** | Popups/tray work; bars are no-ops | Identical across macOS, Windows, Linux Wayland |
| **Headless `ui/uitest`** | Not in `ui.Root` scene | Fully testable (`tv.EnableFlyouts()` for flyouts) |

## 2. Native Dialogs (`sys/dialog`)

::callout
+++
type = "important"
title = "Blocking and re-entrancy"
+++
All `sys/dialog` calls **block until dismissed** and are safe from any goroutine. On the **main thread**, Etch pumps OS events while waiting (other UI handlers may run re-entrantly). Run dialogs in a background goroutine (or [`ui.Task`](../core/roots-scopes-and-state.md)) to avoid re-entrancy, publishing results via `State.Set`, `v.Post`, or `etch.RunOnMain`. Loop exit returns `etch.ErrLoopStopped`.
::

### File Open and Directory Picker (`dialog.Open`)

::param-field{name="Parent" type="*etch.Window" default="nil"}
Owner window (sheet on macOS; modal owner on Windows/Linux).
::
::param-field{name="Directory" type="bool" default="false"}
Pick folders instead of files (resolves Windows Libraries to backing save folder).
::
::param-field{name="Multiple" type="bool" default="false"}
Allow selecting multiple entries.
::
::param-field{name="Filters" type="[]dialog.FileFilter" default="nil"}
`Extensions` (`"png"`, `".png"`, `"*"`) and/or `MIMETypes` (`"image/png"`, `"image/*"`, mapped to `UTType` / GTK / Windows registry).
::
::param-field{name="CreateDirectories" type="bool" default="false"}
Shows "New Folder" button (macOS).
::
::param-field{name="TreatPackagesAsDirectories" type="bool" default="false"}
Lets users browse inside `.app` or document bundles (macOS).
::

```go [open_dialog.go]
paths, err := dialog.Open(dialog.OpenOptions{
	Parent: win, Title: "Open Project Files", DefaultPath: lastDir,
	ButtonLabel: "Import", Message: "Choose Markdown or image files.",
	Multiple: true, CreateDirectories: true,
	Filters: []dialog.FileFilter{
		{Name: "Documents", Extensions: []string{"md", "txt"}},
		{Name: "Images", MIMETypes: []string{"image/*"}},
	},
})
if err != nil || len(paths) == 0 {
	return err // paths == nil, err == nil on cancel
}
```

### File Save and Save Copy (`dialog.Save`, `dialog.SaveCopy`)

`SaveOptions` shares `Parent`, `Title`, `DefaultPath`, `ButtonLabel`, `Message`, `Filters`, `ShowHiddenFiles`, `CreateDirectories`, and `TreatPackagesAsDirectories`, plus `NameFieldLabel` (macOS label before filename field). Empty string return means canceled.

```go [save_dialog.go]
dst, err := dialog.Save(dialog.SaveOptions{
	Parent: win, Title: "Export Report", DefaultPath: "report.pdf",
	ButtonLabel: "Export", NameFieldLabel: "Export As:",
	Filters: []dialog.FileFilter{{Name: "PDF Document", Extensions: []string{"pdf"}}},
})
if err != nil || dst == "" {
	return err
}
```

`dialog.SaveCopy(srcPath, suggestedName, dialog.SaveCopyOptions{Parent: win, Title: "Save Copy"})` prompts for a destination, copies preserving permissions, and handles same-file no-ops.

### Alert, Confirm and Error (`dialog.Message`, `dialog.Error`)

::param-field{name="Type" type="MessageKind" default="MessageNone"}
`MessageNone`, `MessageInfo`, `MessageWarning`, `MessageError`, or `MessageQuestion`.
::
::param-field{name="Buttons" type="[]string" default='["OK"]'}
Defaults to a single localized `"OK"` button when empty.
::
::param-field{name="DefaultButton" type="int" default="0"}
Button triggered by :kbd[Enter] (`-1` disables on macOS; maps to `0` on Windows; GTK uses focused control).
::
::param-field{name="CancelButton / HasCancelButton" type="int / bool" default="auto / false"}
Button triggered by :kbd[Esc] / :kbd[Cmd+.]. When `0` and `HasCancelButton == false`, auto-selects first `"Cancel"`/`"No"` button (else `0`). Set `-1` for none.
::
::param-field{name="DestructiveButtons" type="[]int" default="nil"}
Styled destructively on macOS 11+ and Linux (macOS may block :kbd[Enter] activation).
::
::param-field{name="CheckboxLabel / CheckboxChecked" type="string / bool" default='"" / false'}
Optional checkbox returned in `MessageResult.CheckboxChecked`.
::

```go [message_dialog.go]
res, err := dialog.Message(dialog.MessageOptions{
	Parent: win, Type: dialog.MessageWarning,
	Title: "Unsaved Changes", Message: "Discard changes to notes.md?",
	Buttons: []string{"Discard", "Cancel", "Save"},
	DefaultButton: 2, CancelButton: 1, DestructiveButtons: []int{0},
	CheckboxLabel: "Apply to all open documents",
})
if err == nil && res.Button == 0 {
	discardChanges(res.CheckboxChecked)
}

dialog.Error("Could Not Save File", err.Error(), dialog.ErrorOptions{Parent: win})
```

## 3. System Clipboard (`sys/clipboard`)

### Quick Convenience API

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `clipboard.ReadText` | `ReadText() string` | Reads plain text (normalizes `CRLF` -> `LF` on Windows; use `Read(transfer.Text)` for raw bytes). |
| `clipboard.WriteText` | `WriteText(text string) error` | Writes `text/plain`. |
| `clipboard.ReadHTML` | `ReadHTML() string` | Reads `text/html`. |
| `clipboard.WriteHTML` | `WriteHTML(markup string) error` | Writes `text/html` only (use `Write` to pair plain-text fallback). |
| `clipboard.ReadImage` | `ReadImage() []byte` | Reads clipboard image as PNG bytes, or `nil`. |
| `clipboard.WriteImage` | `WriteImage(png []byte) error` | Validates PNG header and writes `image/png`. |
| `clipboard.ReadFiles` | `ReadFiles() ([]string, error)` | Returns local paths from `FileList`/`URIList` (ignores remote URLs). |
| `clipboard.WriteFiles` | `WriteFiles(paths ...string) error` | Writes absolute paths as native file lists/URLs. |
| `clipboard.Formats` | `Formats() []transfer.Format` | Lists advertised formats without triggering remote lazy providers. |
| `clipboard.ReadFormat` | `ReadFormat(f transfer.Format) ([]byte, error)` | Reads one format; returns `transfer.ErrFormat` if absent. |
| `clipboard.Clear` | `Clear()` | Empties the clipboard. |

### Rich, Lazy, Concealed Writes and Negotiation

::code-group

```go [rich_write.go]
var customNoteFormat = transfer.Format("application/vnd.myapp.note+json")

data := transfer.New(transfer.NewItem(
	transfer.Bytes(customNoteFormat, serializedJSON),
	transfer.Lazy(transfer.HTML, func() ([]byte, error) { return renderNoteToHTML(note), nil }),
	transfer.Bytes(transfer.Text, []byte(note.PlainText)),
))
err := clipboard.Write(data, clipboard.Options{
	OnRelease: func() { /* main thread; fires once on replace/clear/flush/quit */ },
})
```

```go [concealed.go]
err := clipboard.Write(transfer.TextData(secretToken), clipboard.Options{
	Concealed: true,
})
```

```go [negotiate_read.go]
offered := clipboard.Formats()
if fmt, ok := transfer.PreferredFormat(offered, customNoteFormat, transfer.HTML, transfer.Text); ok {
	if raw, err := clipboard.ReadFormat(fmt); err == nil {
		handlePaste(fmt, raw)
	}
}
```

::

`Options.Concealed = true` marks confidential payloads for clipboard managers and cloud sync:

:::tabs{group="os" label="Platform"}
::tab{label="macOS" value="macos"}
Adds `org.nspasteboard.ConcealedType` and limits to current host (excludes Universal Clipboard).
::
::tab{label="Windows" value="windows"}
Adds `ExcludeClipboardContentFromMonitorProcessing` (excludes Clipboard History and sync).
::
::tab{label="Linux" value="linux"}
Offers KDE's `x-kde-passwordManagerHint`.
::
:::

### Flushing, Errors and Watching

`clipboard.Flush() error` materializes lazy providers so data persists after exit (called automatically on `etch.App.Quit()`; closing a window preserves ownership).

::param-field{name="clipboard.ErrReentrant" type="error"}
Returned when a `transfer.Lazy` provider reads or writes the clipboard while the OS fetches its bytes.
::
::param-field{name="clipboard.ErrChanged" type="error"}
Ownership changed mid-read; Etch fails instead of mixing two owners' bytes.
::
::param-field{name="clipboard.ErrPersistence" type="error"}
Linux without a clipboard manager: providers still materialize, but Wayland cannot persist data after exit.
::

```go [clipboard_watch.go]
if clipboard.WatchSupported() {
	off := clipboard.Watch(func() {
		updatePasteButtonState(clipboard.Formats()) // main thread, coalesced
	})
	defer off() // stops OS observation automatically when last listener unregisters
}
```

## 4. Transfer Data and Cross-App Drag-and-Drop (`sys/transfer`)

Immutable byte payloads shared by `sys/clipboard`, `etch.Window`, and `ui` DnD—never raw Go pointers across OS boundaries.

| Constant | MIME String | Behavior |
| :--- | :--- | :--- |
| `transfer.Text` | `"text/plain"` | Plain UTF-8 text. |
| `transfer.HTML` | `"text/html"` | HTML markup. |
| `transfer.Markdown` | `"text/markdown"` | RFC 7763 Markdown (`net.daringfireball.markdown` on macOS). |
| `transfer.PNG` | `"image/png"` | PNG image bytes. |
| `transfer.URIList` | `"text/uri-list"` | CRLF-separated URIs. |
| `transfer.FileList` | `"application/x-etch-file-list"` | Local file list; exposed natively as OS file lists + `text/uri-list`. |

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `transfer.Bytes` / `Lazy` | `Bytes(Format, []byte)`, `Lazy(Format, func() ([]byte, error))` | Representation builders; lazy runs at most once per snapshot on main thread (panics -> `ErrProviderPanic`). |
| `transfer.NewItem` / `New` | `NewItem(...Representation) Item`, `New(...Item) Data` | Builds immutable payload (panics on duplicate formats or empty item). |
| `transfer.TextData` / `URLData` / `FileData` | `TextData(string)`, `URLData(string)`, `FileData(...string)` | Convenience payload constructors. |
| `Data` helpers | `Items()`, `Formats()`, `Preferred(...)`, `Read(Format)`, `URLs()`, `Files()`, `Snapshot()`, `Materialize(...)` | Inspection and extraction (`Files()` accepts local `file://` URLs only). |
| `transfer.Negotiate` | `Negotiate(src, dst, suggested Operation) Operation` | Bitmask `None` (`0`), `Copy` (`1`), `Move` (`2`); `suggested` wins if allowed, else `Copy` > `Move` > `None`. |

### Starting and Accepting Cross-App Drags

::param-field{name="Operations" type="transfer.Operation" default="transfer.Copy"}
Bitmask of allowed drag effects (`Copy`, `Move`).
::
::param-field{name="Preview" type="image.Image" default="nil"}
Copied at drag start (1..4096 px; displayed at 1 px per DIP).
::
::param-field{name="Hotspot" type="image.Point" default="zero"}
Cursor anchor in preview image pixels.
::
::param-field{name="Done" type="func(transfer.Result)" default="nil"}
Main-thread callback invoked exactly once; remove source only on confirmed `Move`.
::

::code-group

```go [window_drag.go]
data, err := transfer.FileData("/Users/alex/notes/spec.md")
if err != nil {
	return err
}
err = win.StartDataDrag(data, transfer.DragOptions{
	Operations: transfer.Copy | transfer.Move,
	Preview:    thumbnailRGBA,
	Hotspot:    image.Pt(16, 16),
	Done: func(res transfer.Result) {
		if res.Err == nil && !res.Canceled && res.Operation == transfer.Move {
			removeItemFromList() // Etch never deletes source files
		}
	},
})
// Cancel from any goroutine: win.CancelDataDrag()
```

```go [ui_dnd.go]
ui.Box(c).DragSource(ui.DragSource{
	OnDragStart: func(*ui.InputEvent) (ui.DragPayload, bool) {
		return ui.DragPayload{
			Data: transfer.TextData(note.Markdown), Local: note.ID,
			Operations: transfer.Copy | transfer.Move, Native: true,
		}, true
	},
})

ui.Box(c).DropTarget(ui.DropTarget{
	AcceptFormats: []transfer.Format{transfer.FileList, transfer.Text},
	OnDragOver:    func(ev *ui.DragEvent) transfer.Operation { return transfer.Negotiate(ev.Allowed, transfer.Copy, ev.Effect) },
	OnDrop: func(ev *ui.DragEvent) bool {
		if files, err := ev.Data.Files(); err == nil && len(files) > 0 {
			importFiles(files)
			return true
		}
		return false
	},
})
```

::

For whole-window OS file drops, subscribe to `win.OnFileDrop(func(e *etch.FileDropEvent) { ... })`.
