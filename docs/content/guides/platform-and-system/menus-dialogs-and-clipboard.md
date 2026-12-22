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

```lineform
@title "sys/menu Snapshot & Live Patch Flow vs kit/overlay.Menu"

col gap=1.6 align=stretch {
  nat: group "Native OS Menus (sys/menu)" badge="APP · TRAY · DOCK" {
    grid cols=3 col_gap=1.6 row_gap=1.1 {
      tpl: box "NewMenu(template)" sub="Pre-Run safe" fill=solid row=1 col=1
      snap: box "MenuSnapshot" sub="SetAppMenu · Popup" accent row=1 col=2
      cb: box "Click(it, win)" sub="Main thread" fill=dots row=1 col=3
      patch: box "item.SetEnabled / SetBadge" sub="Targeted UpdateMenuItem patch" row=2 col=2
    }
  }
  kit: group "Headless Menus (kit/overlay)" badge="STYLABLE · LINUX" {
    row gap=1.6 align=center {
      node: box "overlay.Menu" sub="Inside ui.Root" fill=solid
      host: box "Portal or Flyout" sub="Flyout: true escapes win" accent
      test: box "Full uitest Parity" sub="Identical on all 3 OSes" fill=dots
    }
  }
}

nat.tpl#e -> nat.snap#w -> nat.cb#w style=signal
nat.patch#n -> nat.snap#s "live mutate" style=dashed
kit.node#e -> kit.host#w -> kit.test#w style=signal
```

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

```lineform
@title "sys/dialog Main-Thread Re-entrancy Pump vs Background Goroutine"

col gap=1.5 align=center {
  call: box "dialog.Open / Save / Message" accent detail="All sys/dialog functions block until user confirms or cancels"
  row gap=2.2 align=stretch {
    mt: group "Called on Main Thread" badge="RE-ENTRANT" border=dashed {
      col gap=1.1 align=stretch {
        pump: box "Pumps Native Event Loop" color=yellow sub="UI stays responsive"
        risk: box "Re-entrant Handlers" color=red sub="Clicks & timers can fire" detail="Guard buttons or disable trigger while dialog is open"
      }
    }
    bg: group "Called via ui.Task / Goroutine" badge="RECOMMENDED" {
      col gap=1.1 align=stretch {
        wait: box "Goroutine Blocks" color=green sub="Main loop runs normally"
        pub: box "Publish Result" color=cyan sub="State.Set · root.Post" detail="Updates UI cleanly without nested main-thread stacks"
      }
    }
  }
}

call#s -> mt.pump#n "main thread" style=dashed color=yellow
mt.pump#s -> mt.risk#n style=signal color=red
call#s -> bg.wait#n "goroutine / ui.Task" style=signal color=green
bg.wait#s -> bg.pub#n "on dismiss" style=signal color=cyan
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

```lineform
@title "sys/clipboard & sys/transfer Lazy Materialization, Flush & Concealed Flow"

col gap=1.5 align=center {
  src: box "transfer.Data" sub="Bytes + Lazy + Options" accent detail="Snapshots once per Write or StartDataDrag"
  row gap=2.2 align=stretch {
    lazy: group "On Paste / Drop" badge="ON DEMAND" {
      col gap=1.1 align=stretch {
        req: box "OS Requests Format" sub="Negotiate via Formats()"
        run: box "Lazy Provider Runs" color=cyan sub="Once · Main Thread" detail="Panics caught -> ErrProviderPanic; clipboard access -> ErrReentrant"
      }
    }
    life: group "Quit & Privacy" badge="LIFETIME" {
      col gap=1.1 align=stretch {
        fl: box "Flush() on App.Quit" color=green sub="Materializes providers" detail="ErrPersistence on Linux without clipboard manager"
        rel: box "Options.OnRelease" sub="Runs once on main thread"
      }
    }
  }
  conc: box "Options.Concealed = true" color=yellow sub="macOS ConcealedType · Win ExcludeFromMonitor · Linux KDE Hint" fill=dots detail="Skips clipboard history and Universal Clipboard / cloud sync; preserved across Flush()"
}

src#s -> lazy.req#n "clipboard.Write / StartDataDrag" style=signal
lazy.req#s -> lazy.run#n style=signal color=cyan
src#s -> life.fl#n "replace · Clear · Quit" style=signal
life.fl#s -> life.rel#n style=signal
src#w --> conc#w "if confidential" style=dashed color=yellow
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
