+++
title = "Menus, Dialogs, and Clipboard"
nav_title = "Menus, Dialogs, and Clipboard"
description = "Mental models and recipes for native OS menus (sys/menu), blocking file and alert dialogs (sys/dialog), rich/lazy/concealed clipboard I/O (sys/clipboard), and cross-app drag-and-drop (sys/transfer)."
+++

# Menus, Dialogs, and Clipboard

Four portable packages :badge[sys/*]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"} connect your app to native user-interaction surfaces: `sys/menu` for OS menu bars and popups, `sys/dialog` for native file pickers and alerts, `sys/clipboard` for multi-format clipboard I/O, and `sys/transfer` (a zero-dependency leaf package) for immutable clipboard and cross-app drag-and-drop payloads.

For exhaustive symbol signatures, all 29 `MenuRole` constants, accelerator grammar, option fields, and sentinel errors, see the [Menus, Dialogs, Clipboard & Transfer Reference](/reference/platform/menus-dialogs-clipboard).

## 1. Native Menus (`sys/menu`)

`sys/menu` builds thread-safe native menus from `*menu.MenuItem` templates for application menu bars (`menu.SetAppMenu`), per-window bars (`menu.SetWindowMenu`), context popups (`c.PopupMenu`, `m.Popup`, `m.PopupAt`), tray menus (`shell.Tray`), and the macOS Dock (`macos.Dock`).

### Snapshot, Live Patching, and `kit/overlay.Menu`

Understanding how `sys/menu` stays in sync with OS widgets prevents two common mistakes: mutating struct fields after `NewMenu`, and expecting native menu bars on Linux.

- **Use `sys/menu`** for the macOS screen-top app bar, Windows per-window bars (`AutoHideMenuBar`), system tray menus, Dock menus, and OS-styled context menus that automatically honor platform roles and live locale relabeling.
- **Use [`kit/overlay`](/guides/kit/overlays-and-focus) (`Menu`, `ContextMenu`, `MenuBar`)** when you need custom Etch widgets inside menu items (search inputs, rich previews), identical menu bars on Linux Wayland, or full headless [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest) scene assertions.

### Building an App Menu with Roles and Live Updates

`menu.AppMenuSupported()`, `menu.WindowMenuSupported()`, `menu.NewMenu`, and `menu.SetAppMenu` are safe before `etch.App.Run()` and from any goroutine. On macOS, omitting `SetAppMenu` automatically installs a standard bar (`RoleAppMenu`, `RoleFileMenu`, `RoleEditMenu`, `RoleViewMenu`, `RoleWindowMenu`). On Linux, `AppMenuSupported()` and `WindowMenuSupported()` return `false` (bar setters are no-ops; popups and tray menus still work), so register in-window shortcuts via `ui.OnWindowShortcut` or provide an in-window menu bar.

Roles supply localized default labels (automatically updated when [`sys/locale`](/guides/platform-and-system/i18n-and-localization) changes unless you set a custom `Label`), platform-correct accelerators, and built-in actions. macOS-only roles (`RoleAppMenu`, `RoleAbout`, `RoleHide`, etc.) are automatically hidden on Windows and Linux.

```go [app_menu.go]
func buildAppMenu(onNew func(*etch.Window), onToggleSidebar func(bool)) *menu.Menu {
	return menu.NewMenu([]*menu.MenuItem{
		{Role: menu.RoleAppMenu}, // auto-hidden on Windows & Linux
		{
			Label: "File",
			Submenu: []*menu.MenuItem{
				{
					ID: "file.new", Label: "New Document", Accelerator: "CmdOrCtrl+N",
					Click: func(_ *menu.MenuItem, win *etch.Window) { onNew(win) },
				},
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
					Click: func(it *menu.MenuItem, _ *etch.Window) {
						onToggleSidebar(it.IsChecked()) // Checked toggled before Click runs
					},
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

After passing items to `menu.NewMenu`, **mutate them only through thread-safe setter methods** (`SetEnabled`, `SetVisible`, `SetChecked`, `SetLabel`, `SetSubtitle`, `SetBadge`, `SetIcon`, `SetAccelerator`) so mounted OS menus receive targeted `UpdateMenuItem` patches. Structural mutations (`Append`, `Insert`, `Remove`) re-snapshot installed bars automatically.

```go [menu_updates.go]
// Attach bars and update items live from any goroutine:
menu.SetAppMenu(appMenu)
if menu.WindowMenuSupported() {
	menu.SetWindowMenu(win, docMenu)
	win.SetAutoHideMenuBar(true) // Windows: reveal on Alt
}

if saveItem := appMenu.ItemByID("file.save"); saveItem != nil {
	saveItem.SetEnabled(hasUnsavedChanges)
	saveItem.SetBadge("•")
}
if icon, err := menu.NewMenuIcon(folderPNG, true); err == nil { // >=32x32 px PNG; template tints on macOS
	appMenu.ItemByID("file.new").SetIcon(icon)
}
```

Inside a `ui.Root`, present native context menus with `c.PopupMenu(ctxMenu, float64(ev.WindowX), float64(ev.WindowY))` on secondary pointer-down (`input.ButtonSecondary`), or call `ctxMenu.Popup(win)` / `ctxMenu.PopupAt(win, x, y)` from outside `ui`. See [Accelerator Syntax](/reference/platform/menus-dialogs-clipboard#accelerator-syntax) for the complete Electron-style shortcut grammar shared with `sys/shell.GlobalShortcut`.

## 2. Native Dialogs (`sys/dialog`)

`sys/dialog` presents native OS file open/directory pickers (`dialog.Open`), save sheets (`dialog.Save`, `dialog.SaveCopy`), and modal alerts/confirmations (`dialog.Message`, `dialog.Error`). Setting `Parent: win` attaches them as macOS window sheets or Windows/Linux modal children.

### Blocking and Main-Thread Re-entrancy

Every `sys/dialog` call **blocks until dismissed** and is safe to call from any goroutine once `etch.App.Run()` has initialized. Choose your calling thread deliberately:

```lineform inspector
@title "sys/dialog Blocking: Main-Thread Re-entrancy vs ui.Task / Goroutine"

sequence gap=1.2 {
  caller: box "Caller (UI / ui.Task)" color=blue detail="UI click handler or background ui.Task / goroutine calling dialog.*"
  loop: box "Main Event Loop" accent detail="OS event pump and 120 Hz Etch frame loop"
  os: box "OS Sheet / Modal" color=cyan detail="macOS sheet or Windows/Linux modal child (Parent: win)"

  alt "Main Thread (Re-entrant Pump — 2nd click fires!)" {
    caller -> loop "dialog.Open / Save / Message" id=w_mt_call
    loop -> os "present native modal sheet" id=w_mt_open
    loop -> caller "pumps clicks & timers!" id=w_reent style=dashed color=red
    os --> loop "user confirms / cancels" id=w_mt_done
    loop --> caller "result (nested stack)" id=w_mt_ret
  } else "ui.Task / Goroutine (Recommended — Non-blocking)" {
    caller -> os "block off-UI goroutine" id=w_bg_call color=green
    loop -> loop "normal 120 Hz frames" id=w_bg_run color=cyan
    os --> caller "result / nil on cancel" id=w_bg_done color=green
    caller -> loop "State.Set / root.Post" id=w_bg_pub color=cyan
  }
}

@step "1. Main-Thread Call (Re-entrant Event Pump)" focus=[caller, loop, os] wires=[w_mt_call, w_mt_open, w_reent, w_mt_done, w_mt_ret] caption="Calling dialog.* on the main thread pumps native events while blocked — clicks and timers can re-enter handlers; disable triggers first."
@step "2. ui.Task / Goroutine (Recommended)" focus=[caller, loop, os] wires=[w_bg_call, w_bg_run, w_bg_done, w_bg_pub] caption="Block in ui.Task or a goroutine so the main loop runs normally without nested stacks, then publish via State.Set or root.Post."
```

When the app quits while a dialog is waiting, `sys/dialog` returns `etch.ErrLoopStopped`. Canceling a file picker returns `(nil, nil)` for `Open` and `("", nil)` for `Save` / `SaveCopy`.

### File Pickers and Confirmation Recipes

::code-group

```go [file_dialogs.go]
// Run inside a goroutine or ui.Task to avoid main-thread re-entrancy:
paths, err := dialog.Open(dialog.OpenOptions{
	Parent: win, Title: "Import Project Files", DefaultPath: lastDir,
	Multiple: true, CreateDirectories: true,
	Filters: []dialog.FileFilter{
		{Name: "Markdown", Extensions: []string{"md", "txt"}},
		{Name: "Images", MIMETypes: []string{"image/*"}},
	},
})
if err != nil || len(paths) == 0 {
	return err // nil paths, nil err on cancel
}

dst, err := dialog.Save(dialog.SaveOptions{
	Parent: win, Title: "Export Report", DefaultPath: "report.pdf",
	NameFieldLabel: "Export As:",
	Filters:        []dialog.FileFilter{{Name: "PDF Document", Extensions: []string{"pdf"}}},
})
```

```go [confirm_dialog.go]
res, err := dialog.Message(dialog.MessageOptions{
	Parent: win, Type: dialog.MessageWarning,
	Title: "Unsaved Changes", Message: "Discard changes to notes.md?",
	Buttons:            []string{"Discard", "Cancel", "Save"},
	DefaultButton:      2,          // Enter activates "Save"
	CancelButton:       1,          // Esc / Cmd+. activates "Cancel"
	DestructiveButtons: []int{0},   // macOS 11+ & Linux destructive styling
	CheckboxLabel:      "Apply to all open documents",
})
if err == nil && res.Button == 0 {
	discardChanges(res.CheckboxChecked)
}

dialog.Error("Could Not Save File", err.Error(), dialog.ErrorOptions{Parent: win})
```

::

For complete option tables (`OpenOptions`, `SaveOptions`, `SaveCopyOptions`, `MessageOptions`, `CancelButton`/`HasCancelButton` auto-selection rules), see [`sys/dialog` Reference](/reference/platform/menus-dialogs-clipboard#sysdialog).

## 3. System Clipboard and Cross-App Transfer (`sys/clipboard` and `sys/transfer`)

Both `sys/clipboard` and native cross-app drag-and-drop share the immutable `sys/transfer` data model (`Format`, `Representation`, `Item`, `Data`, `Operation`). Payloads carry explicit serialized bytes—never Go pointers across OS boundaries.

### Lazy Materialization, `Flush`, and `Concealed` Writes

For simple reads and writes, use `clipboard.ReadText`, `WriteText`, `ReadImage`, `WriteImage`, `ReadFiles`, and `WriteFiles`. When copying rich content (custom JSON + HTML + plain-text fallback) or sensitive secrets, construct a `transfer.Data` payload and pass `clipboard.Options`:

```lineform inspector
@title "sys/clipboard Lazy Materialization, Quit Flush & Concealed Privacy"

sequence gap=1.2 {
  app: box "Your App (Main)" size=[9.6, 2.4] accent detail="Writes immutable transfer.Data + clipboard.Options"
  clip: box "OS Clipboard" size=[9.6, 2.4] color=blue detail="macOS NSPasteboard / Win32 Clipboard / Wayland data-control"
  dst: box "Target App (Paste)" size=[9.6, 2.4] color=cyan detail="Inspects Formats() first, then requests one preferred format"

  app -> clip "Write(Bytes, Lazy, Concealed)" id=w_write

  opt "On Paste -> Lazy runs once (ErrReentrant guard)" {
    dst -> clip "Formats() -> PreferredFormat" id=w_read color=cyan
    clip -> app "invoke Lazy() on main thread" id=w_lazy color=cyan
    app --> clip "bytes / ErrProviderPanic" id=w_bytes color=cyan
    clip --> dst "materialized paste payload" id=w_paste color=cyan
  }

  opt "App.Quit -> Flush() + OnRelease (Concealed preserved)" {
    app -> clip "Flush() materialize pending" id=w_flush color=green
    clip --> app "Options.OnRelease() (once)" id=w_rel color=yellow
  }
}

@step "1. Write Snapshot & Concealed Flag" focus=[app, clip] wires=[w_write] caption="clipboard.Write snapshots eager Bytes, Lazy hooks, and Concealed (macOS ConcealedType / Win ExcludeFromMonitor / KDE hint)."
@step "2. On-Demand Lazy Materialization" focus=[app, clip, dst] wires=[w_read, w_lazy, w_bytes, w_paste] caption="Target inspects Formats() first; Lazy() runs at most once on main thread (panics -> ErrProviderPanic; clipboard re-entry -> ErrReentrant)."
@step "3. App.Quit Flush() & OnRelease()" focus=[app, clip] wires=[w_flush, w_rel] caption="On Quit, Flush() materializes pending providers while preserving Concealed (ErrPersistence on Linux without manager); OnRelease runs once."
```

- **Avoid eager serialization on copy:** Wrap expensive exporters in `transfer.Lazy(format, fn)`. Native backends call `fn` at most once per write on the main thread when a pasting app actually asks for that format. Panics inside `Lazy` are recovered as `transfer.ErrProviderPanic` (one of only two internal panic boundaries in Etch), and attempting to read or write the clipboard from inside `Lazy` fails cleanly with `clipboard.ErrReentrant`.
- **Inspect formats before reading:** Call `clipboard.Formats()` with `transfer.PreferredFormat(...)` so checking paste availability never wakes remote lazy providers in other apps.
- **Observe changes without leaks:** Gate on `clipboard.WatchSupported()` inside `WhenReady`, then register `off := clipboard.Watch(fn)` and call `defer off()`—Etch stops OS polling/observation automatically when the last listener unregisters.

::code-group

```go [rich_and_concealed.go]
var customNoteFormat = transfer.Format("application/vnd.myapp.note+json")

// Multi-format write with lazy HTML export:
data := transfer.New(transfer.NewItem(
	transfer.Bytes(customNoteFormat, serializedJSON),
	transfer.Lazy(transfer.HTML, func() ([]byte, error) { return renderNoteToHTML(note), nil }),
	transfer.Bytes(transfer.Text, []byte(note.PlainText)),
))
_ = clipboard.Write(data, clipboard.Options{
	OnRelease: func() { /* main thread; safe to release backing snapshot */ },
})

// Confidential secret write (excluded from OS clipboard history & cloud sync):
_ = clipboard.Write(transfer.TextData(secretToken), clipboard.Options{Concealed: true})

// Receiver-priority negotiation without invoking unwanted remote providers:
if fmt, ok := transfer.PreferredFormat(clipboard.Formats(), customNoteFormat, transfer.HTML, transfer.Text); ok {
	if raw, err := clipboard.ReadFormat(fmt); err == nil {
		handlePaste(fmt, raw)
	}
}
```

```go [cross_app_dnd.go]
// Start a native file drag from an *etch.Window:
fileData, err := transfer.FileData("/Users/alex/notes/spec.md")
if err == nil {
	_ = win.StartDataDrag(fileData, transfer.DragOptions{
		Operations: transfer.Copy | transfer.Move,
		Preview:    thumbnailRGBA,
		Hotspot:    image.Pt(16, 16),
		Done: func(res transfer.Result) {
			if res.Err == nil && !res.Canceled && res.Operation == transfer.Move {
				removeItemFromList() // Etch never deletes source files
			}
		},
	})
}

// Or integrate inside ui.Root with Native: true:
ui.Box(c).DropTarget(ui.DropTarget{
	AcceptFormats: []transfer.Format{transfer.FileList, transfer.Text},
	OnDragOver: func(ev *ui.DragEvent) transfer.Operation {
		return transfer.Negotiate(ev.Allowed, transfer.Copy, ev.Effect)
	},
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

For whole-window OS file drops outside a specific `ui.Node`, subscribe to `win.OnFileDrop(func(e *etch.FileDropEvent) { ... })` ([App and Windows Guide](/guides/core/app-and-windows)).

## Common Pitfalls

- **Mutating `MenuItem` fields directly after `NewMenu`:** Direct field writes skip native `UpdateMenuItem` patches and race with snapshots; always use `SetLabel`, `SetEnabled`, `SetChecked`, etc.
- **Assuming native menu bars exist on Linux:** Check `menu.AppMenuSupported()` and handle shortcuts via `ui.OnWindowShortcut` or render a [`kit/overlay`](/guides/kit/overlays-and-focus) menu bar.
- **Triggering duplicate dialogs on the main thread:** Because main-thread `sys/dialog` pumps events, disable the trigger or call `dialog.*` from a `ui.Task`/goroutine so a user cannot click the same button twice while a sheet is open.
- **Deleting drag-source items prematurely:** Always wait for `DragOptions.Done` and check `res.Err == nil && !res.Canceled && res.Operation == transfer.Move`.
- **Reading or writing the clipboard inside `transfer.Lazy`:** Fails with `clipboard.ErrReentrant`; pre-capture any data the provider needs before calling `clipboard.Write`.
