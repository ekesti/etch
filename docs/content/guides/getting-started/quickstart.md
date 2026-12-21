+++
title = "Quickstart"
nav_title = "Quickstart"
description = "Go from an empty directory to a GPU-rendered desktop application in pure Go—starting with a 25-line counter and upgrading to dark mode, accessible controls, GPU hover motion, native menus, live reload, and release bundles."
+++

# Quickstart

Build a 25-line GPU-rendered counter :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"}, upgrade it with dark mode, accessible buttons, hover springs, native menus, live reload, and release bundles. Requires Go 1.27.3+ ([Installation](./installation.md)).

::::steps
:::step{title="Create the Module"}
Create a new directory and add `ekesti.dev/etch` along with the project-scoped `etch` CLI tool:

```sh [terminal]
mkdir counter-app && cd counter-app
go mod init example.com/counter-app
go get ekesti.dev/etch
go get -tool ekesti.dev/etch/cmd/etch
```
:::
:::step{title="Build a Minimal 25-Line Counter (etch + ui)"}
Every Etch app follows the same three-part structure:

1. **Application lifecycle ([`etch.App`](../core/app-and-windows.md))**: Create your windows inside `etch.App.WhenReady`, then call `etch.App.Run()` as the final statement of `main()`.
2. **Retained root (`ui.New`)**: Pass a root builder function `func(c *ui.Ctx)`{.ts-type} to `ui.New`, then attach `root.Content()` to `etch.WindowOptions.Content`.
3. **Reactive state (`ui.State[T]`{.ts-type})**: Read state inside builders with `st.Get(c)` to subscribe; mutate state from any event handler or goroutine with `st.Set(v)` (or `st.Touch()` after an in-place mutation).

Create `main.go`:

```go [main.go]
package main

import (
	"fmt"
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	count := ui.NewState(0)

	root := ui.New(func(c *ui.Ctx) {
		ui.Col(c).Fill().Center().Gap(16).Bg(ui.Hex(0xF8FAFC)).Body(func() {
			ui.Text(c, fmt.Sprintf("Count: %d", count.Get(c))).FontSize(36).Weight(700).Fg(ui.Hex(0x0F172A))
			ui.Box(c).PadXY(18, 10).Bg(ui.Hex(0x4F46E5)).Radius(10).
				OnClick(func(*ui.InputEvent) { count.Set(count.Peek() + 1) }).
				Body(func() { ui.Text(c, "Increment +1").FontSize(14).Weight(600).Fg(ui.Hex(0xFFFFFF)) })
		})
	})

	etch.App.WhenReady(func() {
		if _, err := etch.NewWindow(etch.WindowOptions{Title: "Counter", Width: 360, Height: 240, Content: root.Content()}); err != nil {
			log.Fatal(err)
		}
	})
	log.Fatal(etch.App.Run())
}
```

Run it right away with:

```sh [terminal]
go tool etch dev
```

You now have a native, GPU-rendered desktop window that responds to clicks and automatically hot-reloads whenever you save `main.go`.
:::
:::step{title="Upgrade to Production Polish"}
Now upgrade `main.go` to a polished desktop app with:

- **Automatic Light/Dark theming** (`c.Env().Dark` + `BackgroundColor: "light-dark(...)"` to eliminate startup flash)
- **Fine-grained rebuild isolation** (`ui.Scope` so clicking `+` updates only the number, never the outer card)
- **Accessible headless buttons** (`kit/control.Button` for keyboard :kbd[Enter] / :kbd[Space], focus, cursor, and ARIA `RoleButton`)
- **Smooth hover animations** (`.Interactive(ui.Interactive{Hover: ..., Spring: ui.SpringSnappy()})` running on the GPU without rebuilding Go UI)
- **Native application menus and window shortcuts** (`sys/menu` + `ui.OnWindowShortcut`)

Replace `main.go` with:

```go [main.go]
package main

import (
	"fmt"
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/menu"
	"ekesti.dev/etch/ui"
)

func main() {
	etch.App.SetName("Counter")

	count := ui.NewState(0)
	increment := func() { count.Set(count.Peek() + 1) }
	decrement := func() { count.Set(count.Peek() - 1) }
	reset := func() { count.Set(0) }

	// Install a native application menu bar (macOS screen-top bar, Windows menu bar).
	// On Linux, SetAppMenu is a no-op and shortcuts run in-window via ui.OnWindowShortcut.
	menu.SetAppMenu(menu.NewMenu([]*menu.MenuItem{
		{Role: menu.RoleAppMenu},
		{
			Label: "Counter",
			Submenu: []*menu.MenuItem{
				{Label: "Increment", Accelerator: "CmdOrCtrl+=", Click: func(*menu.MenuItem, *etch.Window) { increment() }},
				{Label: "Decrement", Accelerator: "CmdOrCtrl+-", Click: func(*menu.MenuItem, *etch.Window) { decrement() }},
				menu.Separator(),
				{Label: "Reset", Accelerator: "CmdOrCtrl+R", Click: func(*menu.MenuItem, *etch.Window) { reset() }},
				menu.Separator(),
				{Role: menu.RoleClose},
			},
		},
		{Role: menu.RoleEditMenu},
	}))

	root := ui.New(func(c *ui.Ctx) {
		dark := c.Env().Dark
		bg, cardBg, fg, muted, border, accent, accentHover := palette(dark)

		// Modal- and text-input-aware window shortcuts (Cmd on macOS, Ctrl on Windows/Linux).
		ui.OnWindowShortcut(c, input.KeyEqual, input.ModPrimary, increment)
		ui.OnWindowShortcut(c, input.KeyMinus, input.ModPrimary, decrement)
		ui.OnWindowShortcut(c, input.KeyR, input.ModPrimary, reset)

		ui.Provide(c, ui.EnvFg(), fg, func() {
			ui.Col(c).Fill().Bg(bg).Center().PadAll(24).Body(func() {
				// Styled card with continuous squircle corners, subtle border, and analytic shadow.
				ui.Col(c).
					W(ui.Px(340)).
					Bg(cardBg).
					Radius(16).
					CornerStyle(ui.CornerContinuous).
					Border(ui.Stroke(1, border)).
					Shadow(ui.Shadow{
						Color:   ui.RGBA(0, 0, 0, 0.16),
						Blur:    24,
						OffsetY: 8,
					}).
					PadAll(24).
					Gap(18).
					Cross(ui.AlignCenter).
					Body(func() {
						ui.Text(c, "Etch 1.0 Counter").FontSize(13).Weight(600).Fg(muted)

						// Scope isolates counter reads so clicking buttons never rebuilds the outer card.
						// Text inherits fg reactively from ui.Provide(c, ui.EnvFg(), fg, ...) above on light/dark theme switches.
						ui.Scope(c, func(c *ui.Ctx) {
							n := count.Get(c)
							ui.Text(c, fmt.Sprintf("%d", n)).
								FontSize(56).
								Weight(700).
								TestID("counter-value")
						})

						ui.Row(c).Gap(10).Body(func() {
							actionButton(c, "−", "Decrement", "btn-dec", border, cardBg, fg, decrement)
							actionButton(c, "Reset", "Reset", "btn-reset", border, cardBg, fg, reset)
							primaryButton(c, "+", "Increment", "btn-inc", accent, accentHover, increment)
						})

						ui.Text(c, "Shortcuts: Cmd/Ctrl +, −, R").FontSize(11).Fg(muted)
					})
			})
		})
	})

	etch.App.WhenReady(func() {
		_, err := etch.NewWindow(etch.WindowOptions{
			Title:           "Counter",
			Width:           480,
			Height:          340,
			MinWidth:        380,
			MinHeight:       280,
			TitleBarStyle:   etch.TitleBarHiddenInset,
			BackgroundColor: "light-dark(#f8fafc, #0f172a)",
			Content:         root.Content(),
		})
		if err != nil {
			log.Fatalf("create window: %v", err)
		}
	})

	if err := etch.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func primaryButton(c *ui.Ctx, text, label, testID string, bg, hoverBg ui.Color, onClick func()) {
	control.Button(c, onClick, control.ButtonOpts{
		Label:  label,
		TestID: testID,
	}).
		MinW(ui.Px(72)).MinH(ui.Px(36)).
		PadXY(16, 0).
		Center().
		Bg(bg).
		Radius(10).
		CornerStyle(ui.CornerContinuous).
		// Smooth GPU hover animation without rebuilding the Go UI tree.
		Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(hoverBg), Spring: ui.SpringSnappy()}).
		Body(func() {
			ui.Text(c, text).FontSize(15).Weight(600).Fg(ui.Hex(0xFFFFFF))
		})
}

func actionButton(c *ui.Ctx, text, label, testID string, border, bg, fg ui.Color, onClick func()) {
	control.Button(c, onClick, control.ButtonOpts{
		Label:  label,
		TestID: testID,
	}).
		MinW(ui.Px(72)).MinH(ui.Px(36)).
		PadXY(14, 0).
		Center().
		Bg(bg).
		Border(ui.Stroke(1, border)).
		Radius(10).
		CornerStyle(ui.CornerContinuous).
		Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(fg.WithAlpha(0.08)), Spring: ui.SpringSnappy()}).
		Body(func() {
			ui.Text(c, text).FontSize(14).Weight(600).Fg(fg)
		})
}

func palette(dark bool) (bg, cardBg, fg, muted, border, accent, accentHover ui.Color) {
	if dark {
		return ui.Hex(0x0F172A), ui.Hex(0x1E293B), ui.Hex(0xF8FAFC),
			ui.Hex(0x94A3B8), ui.Hex(0x334155), ui.Hex(0x6366F1), ui.Hex(0x818CF8)
	}
	return ui.Hex(0xF8FAFC), ui.Hex(0xFFFFFF), ui.Hex(0x0F172A),
		ui.Hex(0x64748B), ui.Hex(0xE2E8F0), ui.Hex(0x4F46E5), ui.Hex(0x4338CA)
}
```
:::
:::step{title="Run with Live Reload and Inspect with go tool etch ctl"}
Edit any color, padding, or text in `main.go` and save. In Standard Dev Mode (`go tool etch dev`), Etch compiles your changes in the background (**Build-Before-Swap**): if there is a compile error, the running window stays open and interactive while errors print in your terminal; when the build succeeds, Etch swaps in the new binary and preserves window geometry, scroll positions, and focus automatically.

For zero-flicker hot reload where the OS window and GPU context stay alive in a persistent host process while the app worker reloads over shared memory, pass `--live`. While running, open a second terminal to inspect the live app with [`go tool etch ctl`](../tooling-and-testing/ctl-automation-and-probing.md):

::code-group

```sh [Standard Dev Mode]
go tool etch dev
```

```sh [Zero-Flicker Live Mode]
go tool etch dev --live
```

```sh [Inspect with go tool etch ctl]
# Dump the live retained UI tree
go tool etch ctl tree

# Toggle dark mode or RTL dynamically without changing OS settings
go tool etch ctl env set dark
go tool etch ctl env set rtl
go tool etch ctl env reset

# Inspect frame timings and GPU backend diagnostics
go tool etch ctl status
```

::
:::
:::step{title="Build a Release Binary or OS Bundle (go tool etch build)"}
Build a stripped standalone executable, a native OS bundle (`.app` on macOS, `-H=windowsgui` `.exe` with embedded icon/version resources on Windows, `.AppDir` on Linux), or cross-compile for every platform from the same machine (`CGO_ENABLED=0`):

::code-group

```sh [Standalone binary]
go tool etch build
```

```sh [Native OS bundle]
go tool etch build --bundle --name Counter --id com.example.counter --version 1.0.0
```

```sh [Cross-compile all platforms]
go tool etch build --bundle --platform darwin/universal -o dist/Counter.app
go tool etch build --bundle --platform windows/amd64 -o dist/Counter.exe
go tool etch build --bundle --platform linux/amd64 -o dist/Counter.AppDir
```

::
:::
::::

## Key Mechanics

- **`c.Env().Dark`** auto-subscribes the active scope to OS light/dark toggles.
- **`BackgroundColor: "light-dark(#f8fafc, #0f172a)"`** paints the native window before frame 0 (no startup flash).
- **`ui.Scope`** isolates `count.Get(c)` so clicks never rebuild the outer card.
- **`control.Button`** wires focus, pointer click, :kbd[Enter] / :kbd[Space], cursor, and `RoleButton` ARIA while leaving styling to you.
- **`.Interactive(ui.Interactive{...})`** animates hover, press, and focus-visible states on L1 with **zero Go UI rebuilds** and zero idle channels (see [Motion](../motion/motion.md)).
