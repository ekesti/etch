+++
title = "Shell and Desktop Integration"
nav_title = "Shell and Desktop"
description = "Practical walkthroughs for capability probing, system tray, notifications, single-instance locking, URL schemes, OS keychain secrets, global hotkeys, paths, theme, spelling, file watching, HTTP proxy resolution, and self-updates."
+++

# Shell and Desktop Integration

Seven portable :badge[sys/*]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"} packages handle desktop OS integration outside your window canvas: `sys/shell`, `sys/paths`, `sys/theme`, `sys/spelling`, `sys/watch`, `sys/proxy`, and `sys/updater`.

For exhaustive API signatures, capability probe tables, all 14 `paths.Name` directories, `Availability` states, and option fields, see the [Shell & System Reference](/reference/platform/shell-and-system) and the [Platform Capability Probe Index](/reference/platform).

## 1. Capability-Probing Mindset (`sys/shell`)

Desktop capabilities are not uniform—Linux Wayland compositors expose tray icons, global hotkeys, notifications, and secret stores through optional D-Bus/XDG portals, while macOS login items require a bundled `.app` on macOS 13+. Treat every optional shell service as **probe-first inside `etch.App.WhenReady`**:

- Call `shell.*Supported()` and `shell.NewTray` inside `WhenReady` (calling them on the main thread before `etch.App.Run()` panics).
- Hide or downgrade UI toggles when a probe returns `false` instead of surfacing dead controls.
- Keep shell callbacks (`Tray.OnClick`, `Notification.OnClick`, `GlobalShortcut`, `Power.*`, `Network.OnChanged`, `OnSecondInstance`) non-blocking—they run on the **main thread**.

### System Tray, Notifications, and Shell Helpers

A system tray icon (`shell.NewTray`) can either open a native `sys/menu` or anchor a borderless OS flyout (`etch.FlyoutOptions{Tray: tray.Anchor()}`). On macOS, setting `IconIsTemplate: true` automatically adapts the icon to light/dark menu bars, and `MonospacedTitle: true` prevents horizontal jitter for numeric badges or timers.

::code-group

```go [tray_and_helpers.go]
etch.App.WhenReady(func() {
	if shell.TraySupported() {
		tray, err := shell.NewTray(shell.TrayOptions{
			ID: "com.example.notes.tray", Icon: trayIconPNG, IconIsTemplate: true,
			Title: "3", MonospacedTitle: true, ToolTip: "Notes — 3 reminders",
		})
		if err == nil {
			tray.OnClick(func() { toggleTrayFlyout(tray.Anchor()) })
			tray.OnAppearanceChange(func() { updateTrayIconForBar(tray.Dark()) })
		}
	}

	_ = shell.OpenExternal("https://example.com/docs")
	_ = shell.ShowItemInFolder(reportPath)
	if shell.PreviewItemSupported() {
		_ = shell.PreviewItem(diagramPath) // macOS Quick Look
	}
})
```

```go [notifications.go]
if shell.NotificationsSupported() {
	n := shell.NewNotification(shell.NotificationOptions{
		ID: "sync-complete", Title: "Workspace Synced", Subtitle: "3 notes updated",
		Body: "All changes were merged cleanly.", Group: "sync", Image: previewPNG,
		Sender: &shell.NotificationSender{ID: "user-42", Name: "Sam", Avatar: avatarPNG},
	})
	n.OnClick(func() { focusMainWindow() }) // or global etch.App.OnNotificationClick(func(id string))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := n.ShowContext(ctx); errors.Is(err, shell.ErrNotificationsDenied) {
		// user disabled notifications in OS settings
	}
}
```

::

### Single-Instance Locking, Deep Links, and Login Items

Call `etch.App.SetName(...)` and `shell.RequestSingleInstanceLock()` early in `main()`—before `etch.App.Run()`—so duplicate launches exit immediately after handing their command-line arguments and activation token over to the running primary process:

```lineform
@title "sys/shell Single-Instance Lock, Socket Handoff & Deep-Link Routing"

col gap=1.5 align=center {
  row gap=2.2 align=stretch {
    p1: group "Primary Instance" badge="LOCK HOLDER" {
      col gap=1.1 align=stretch {
        lk: box "flock / LockFileEx" color=green sub="Acquires exclusive lock"
        sock: box "Private Unix Socket" sub="0o600 · XDG_RUNTIME_DIR" accent
      }
    }
    p2: group "Second Launch" badge="FORWARDER" border=dashed {
      col gap=1.1 align=stretch {
        retry: box "Lock Busy?" color=yellow sub="Backoff up to 30s if exiting"
        fwd: box "Forward Payload" sub="Args · WD · ActivationToken"
        exit: chip "Return false, Exit" fill=dots
      }
    }
  }
  main: box "Primary Main Thread (Activation Context)" color=cyan sub="OnSecondInstance -> App.OnOpenURL / OnOpenFile -> win.Focus()" detail="Forwards XDG_ACTIVATION_TOKEN / DESKTOP_STARTUP_ID so Wayland & Windows allow focus stealing"
}

p1.lk#s -> p1.sock#n "listen" style=signal color=green
p2.retry#s -> p2.fwd#n "dial socket" style=signal
p2.fwd#s -> p2.exit#n "ack=1" style=dashed
p2.fwd#w -> p1.sock#e "JSON handoff" style=signal accent
p1.sock#s -> main#n "PostMain + WithActivationToken" style=signal color=cyan
```

```go [single_instance_and_deeplink.go]
func main() {
	etch.App.SetName("MyNotes") // set before RequestSingleInstanceLock
	primary, err := shell.RequestSingleInstanceLock()
	if err != nil {
		log.Fatal(err)
	}
	if !primary {
		return // args & activation token handed off to primary instance
	}

	shell.OnSecondInstance(func(args []string, workingDir string) {
		mainWin.Focus() // runs inside Wayland/Windows activation token context
		handleArgs(args, workingDir)
	})
	etch.App.OnOpenURL(func(rawURL string) { openNoteFromDeepLink(rawURL) })
	etch.App.OnOpenFile(func(path string) { openDocument(path) }) // also triggered by menu.RoleOpenRecent

	etch.App.WhenReady(func() {
		_ = shell.RegisterURLScheme("myapp") // Windows/Linux; macOS also needs etch.json urlSchemes
		if shell.WasOpenedAtLogin() {
			startMinimizedToTray()
		}
	})
	etch.App.Run()
}
```

On macOS, custom URL schemes also require `CFBundleURLTypes` in `Info.plist`—configure `"urlSchemes": ["myapp"]` in `etch.json` and bundle with `go tool etch build --bundle` ([`etch` CLI Reference](/reference/tooling/cli)). For recent files, `shell.AddRecentDocument(path)` persists up to 10 entries in `recent-documents.json` and refreshes `menu.RoleOpenRecent` automatically.

### Keychain Secrets, Power, Network, and Global Hotkeys

- **`shell.Secrets`** stores small credentials in macOS Keychain, Windows Credential Manager, or Linux Secret Service. Values are strictly capped at **`shell.MaxSecretSize` (2,560 bytes)**—store an encryption key in `Secrets` and keep larger encrypted files in `paths.UserData`. When called on the main thread, `Secrets.{Get,Set,Delete}` offload blocking keyring I/O while pumping native events so OS unlock prompts never deadlock your UI.
- **`shell.Power` and `shell.Network`** provide idempotent sleep/App-Nap assertions (`KeepAwake`, `KeepRunning`) and main-thread lifecycle hooks (`OnSuspend`, `OnResume`, `OnLockScreen`, `OnUnlockScreen`, `Network.OnChanged`).
- **`shell.GlobalShortcut`** registers system-wide hotkeys after `App.Run()` using [Accelerator Syntax](/reference/platform/menus-dialogs-clipboard#accelerator-syntax). Always use `RegisterWith` with a human-readable `Description` and `OnKeys` callback so Wayland's XDG GlobalShortcuts portal can display the action and report user-rebound combos.

```go [secrets_power_hotkeys.go]
if shell.SecretsSupported() {
	syncSecrets := shell.Secrets.Service("com.example.notes.sync")
	if err := syncSecrets.Set("refresh-token", []byte(tok)); err != nil {
		return err
	}
	raw, err := syncSecrets.Get("refresh-token")
	if errors.Is(err, shell.ErrSecretNotFound) { /* prompt sign-in */ }
	_ = raw
}

releaseAwake := shell.Power.KeepAwake("Exporting video", true) // display=true keeps screen on
releaseRun := shell.Power.KeepRunning("Background indexing")   // prevents macOS App Nap
defer func() { releaseAwake(); releaseRun() }()

if shell.GlobalShortcutsSupported() {
	_ = shell.GlobalShortcut.RegisterWith("CmdOrCtrl+Alt+N", shell.GlobalShortcutOptions{
		Description: "Capture a quick note",
		OnKeys:      updateShortcutHint,
	}, openQuickNote)
}
```

## 2. Standard Paths, Theme, and Spell-Checking (`sys/paths`, `sys/theme`, `sys/spelling`)

- **`sys/paths`** is safe before `App.Run()`. `paths.UserData`, `paths.Cache`, and `paths.Logs` auto-create (`0o755`) on first `Get`; `paths.Resources` points to `Contents/Resources` inside a macOS `.app`, beside the binary on Windows/Linux, or `./resources` under `go run`/`go test`. Override any path for portable mode or isolated tests via `paths.Set(paths.UserData, dir)` (`""` clears).
- **`sys/theme`** exposes atomic appearance and accessibility reads (`IsDark`, `SystemIsDark`, `Preferences`, `SetSource`, `OnUpdated`) plus `WindowButtons()` for frameless custom titlebars (returns `Start=[Close,Min,Max]` on macOS, `End=[Min,Max,Close]` on Windows/Linux, and empty on tiling WMs). **Inside `ui.Root`, prefer `c.Env()`** over `sys/theme` so scopes subscribe and rebuild automatically.
- **`sys/spelling`** binds macOS `NSSpellChecker` (spelling/grammar `Issue`s using **UTF-8 byte offsets**, suggestions, shared user dictionary, and main-thread inline `Predict`). On Windows and Linux, `spelling.Available()` returns `false` and all calls act as safe no-ops.

```go [paths_theme_spelling.go]
userData, _ := paths.Get(paths.UserData)
theme.SetSource(theme.Dark) // theme.System | theme.Light | theme.Dark

btns := theme.WindowButtons()
if !btns.Empty() && btns.Has(theme.WindowButtonMaximize) {
	// render custom titlebar window controls on frameless Linux windows
}

if spelling.Available() { // safe pre-Run; macOS only
	for _, iss := range spelling.Check(text, true) {
		guesses := spelling.Guesses(text, iss.From, iss.To)
		_ = guesses
	}
}
```

## 3. File Watching, HTTP Proxy, and Self-Updates (`sys/watch`, `sys/proxy`, `sys/updater`)

All three packages are pure-Go (`CGO_ENABLED=0`), goroutine-safe, and pre-`Run` safe.

```lineform
@title "sys/watch Zero-CGO Backends & sys/proxy Precedence Chain"

row gap=2.2 align=stretch {
  w: group "sys/watch (Zero Idle Wakeups)" badge="RECURSIVE" {
    col gap=1.1 align=stretch {
      osw: box "Native OS Kernel Events" sub="FSEvents · ReadDirChangesW · inotify" fill=solid
      flt: box "WithIgnore & WithLatency" sub="default 50ms · avoids inotify limits"
      ch: box "Watcher.Events()" color=cyan sub="Op bitmask or OpOverflow -> rescan" accent
    }
  }
  p: group "sys/proxy Resolution Chain" badge="PRECEDENCE" {
    col gap=1.1 align=stretch {
      no: box "1. NO_PROXY / no_proxy" color=green sub="Match -> direct (nil, nil)"
      env: box "2. HTTP / HTTPS / ALL_PROXY" sub="If any set -> env only" accent
      osp: box "3. Native OS Proxy" sub="CFNetwork · WinHTTP · gsettings/KDE" fill=dots
    }
  }
}

w.osw#s -> w.flt#n -> w.ch#n style=signal
p.no#s -> p.env#n "miss" style=signal
p.env#s -> p.osp#n "all unset" style=dashed
```

- **`sys/watch`:** Pass `WithIgnore` to skip large trees like `.git` or `node_modules`—on Linux this prevents allocating `inotify` descriptors and hitting `watch.ErrWatchLimit` (`ENOSPC`/`EMFILE`). Because `WithIgnore` executes on OS/background threads, keep it fast and thread-safe. Always check `ev.Overflow` and rescan `ev.Path` when kernel/buffer events drop.
- **`sys/proxy`:** Drop `proxy.Transport()` straight into `&http.Client{Transport: proxy.Transport()}` to respect both CLI proxy env vars and corporate macOS/Windows/Linux desktop proxy settings (including Windows WPAD/PAC).
- **`sys/updater`:** Configure `"updates"` in `etch.json` and sign releases with `go tool etch keygen` + `go tool etch build --release` ([`etch keygen` Reference](/reference/tooling/cli#etch-keygen)). At runtime, `updater.Default()` checks Ed25519 Envelope v2 manifests with ETag caching and anti-rollback `Sequence` protection, downloads VCDIFF `.delta` patches with HTTP `Range` resume (falling back to `.tar.zst`), stages new macOS `.app` bundles for post-exit swap on `etch.App.Relaunch` / `Quit`, and swaps Windows/Linux `.app-files` in place.

::code-group

```go [watch_and_proxy.go]
w, err := watch.Open(ctx, []string{workspaceDir},
	watch.WithLatency(50*time.Millisecond),
	watch.WithIgnore(func(path string, isDir bool) bool {
		return isDir && filepath.Base(path) == ".git"
	}),
)
if err == nil {
	defer w.Close()
	for ev := range w.Events() {
		if ev.Overflow {
			rescan(ev.Path)
			continue
		}
		handleChange(ev.Path, ev.Op)
	}
}

httpClient := &http.Client{Transport: proxy.Transport()}
```

```go [updater.go]
up := updater.Default()
if err := up.TakeLastInstallError(); err != nil {
	log.Printf("previous update failed: %v", err)
}
if up.Enabled() { // checks Availability() == updater.Available
	if next, err := up.Check(ctx, updater.CheckOptions{}); err == nil && next != nil {
		if err := next.Install(ctx, onProgress); err == nil {
			etch.App.Relaunch() // macOS runs post-exit swapper automatically
		}
	}
}
```

::

## Common Pitfalls

- **Calling `shell.NewTray` or `shell.*Supported()` before `WhenReady`:** Panics on the main thread; move all tray/capability initialization into `etch.App.WhenReady(...)`.
- **Storing tokens larger than 2,560 bytes in `shell.Secrets`:** Exceeding `shell.MaxSecretSize` returns an error; store a symmetric key in `Secrets` and encrypt larger data on disk.
- **Ignoring `watch.Event.Overflow`:** Dropped bursts collapse into an overflow event rather than blocking OS notification threads; omitting a rescan leaves file trees stale.
- **Reading `sys/theme.IsDark()` inside `ui.Root` builders:** Does not subscribe the scope; read `c.Env().Dark` so theme toggles and `etch ctl env dark` trigger live rebuilds.
- **Calling `RequestSingleInstanceLock()` before `App.SetName()`:** Lock and socket names derive from app identity; set the app name first.
