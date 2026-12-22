+++
title = "Quickstart"
nav_title = "Quickstart"
description = "Go from an empty directory to a GPU-rendered desktop application in pure Go—starting with a 25-line counter and upgrading to dark mode, fine-grained ui.Scope, accessible controls, GPU hover motion, native menus, live reload, and release bundles."
+++

# Quickstart

Build a 25-line GPU-rendered counter :badge[CGO_ENABLED=0]{variant="accent"} :badge[Go 1.27.3+]{variant="info"}, then upgrade it with dark mode, fine-grained `ui.Scope`, accessible buttons, L1 hover springs, native menus, live reload, and release bundles. Requires Go 1.27.3+ ([Installation](/guides/getting-started/installation)).

## 3-Part Etch App Anatomy

Every Etch application follows the same three-part structure:

1. **Application lifecycle ([`etch.App`](/guides/core/app-and-windows)):** Create windows inside `etch.App.WhenReady`, then call `etch.App.Run()` as the final statement of `main()`.
2. **Retained root (`ui.New`):** Pass a root builder `func(c *ui.Ctx)` to `ui.New` and attach `root.Content()` to `etch.WindowOptions.Content`.
3. **Reactive state (`ui.State[T]`):** Read inside builders with `st.Get(c)` to subscribe only the enclosing `ui.Scope`; mutate from any event handler or goroutine with atomic `st.Update(fn)` or `st.Set(v)`.

```lineform
@title "3-Part Etch App Anatomy"

row gap=2.2 align=stretch {
  host: group "1. etch.App" badge="HOST" {
    col gap=1.0 align=stretch {
      ready: box "App.WhenReady" sub="register startup callback" fill=solid
      win: box "etch.NewWindow" sub="attaches root.Content()"
      run: box "App.Run()" sub="drives OS event loop" fill=dots
    }
  }
  ui_g: group "2. ui.Root & 3. ui.State[T]" badge="L2" {
    col gap=1.0 align=stretch {
      root: box "2. ui.Root (ui.New)" sub="func(c *ui.Ctx) -> Content()" accent
      state: box "3. ui.State[T]" sub="Get(c) subscribes scope" fill=dots
      mut: box "Update(fn) / Set(v)" sub="handlers & goroutines"
    }
  }
}

host.ready#s -> host.win#n style=signal
host.win#s -> host.run#n style=signal
host.win#e -> ui_g.root#w "attaches Content" style=signal
ui_g.root#s -> ui_g.state#n "Get(c)" style=signal accent
ui_g.mut#n -> ui_g.state#s "mutate" style=signal
ui_g.state#e -> ui_g.root#e "wakes scope" style=dashed
```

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
:::step{title="Build a Minimal 25-Line Counter (etch and ui)"}
Create `main.go`:

```go [main.go]
package main

import (
	"log"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	count := ui.NewState(0)

	root := ui.New(func(c *ui.Ctx) {
		ui.Col(c).Fill().Center().Gap(16).Bg(ui.Hex(0xF8FAFC)).Body(func() {
			ui.Textf(c, "Count: %d", count.Get(c)).FontSize(36).Weight(700).Fg(ui.Hex(0x0F172A))
			ui.Box(c).PadXY(18, 10).Bg(ui.Hex(0x4F46E5)).Radius(10).
				OnClick(func(*ui.InputEvent) { count.Update(func(n int) int { return n + 1 }) }).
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

Run it immediately with:

```sh [terminal]
go tool etch dev
```

You now have a native, GPU-rendered desktop window that responds to clicks and hot-reloads whenever you save `main.go`.
:::
:::step{title="Upgrade to Production Polish"}
Now upgrade `main.go` to demonstrate how Etch separates **L2 reactive scope updates** from **L1 GPU motion**:

```lineform
@title "Counter Fine-Grained Scope & L1 Hover Isolation"

row gap=2.2 align=stretch {
  l2: group "Click Path (L2 Leaf)" badge="ON CLICK" {
    col gap=1.0 align=stretch {
      c_ev: box "Button OnClick" sub="count.Update(+1)" fill=solid
      c_sc: box "Inner ui.Scope" sub="rebuilds ui.Textf only" accent
      c_seg: box "Retained Segment" sub="outer card untouched" fill=dots
    }
  }
  l1: group "Hover Path (L1 Only)" badge="ON HOVER" {
    col gap=1.0 align=stretch {
      h_ev: box "Pointer Enter" sub="L1 hit.Router" fill=solid
      h_int: box "Node.Interactive" sub="SpringSnappy lease" accent
      h_gpu: box "GPUScene Patch" sub="0 L2 Go rebuilds" fill=dots
    }
  }
}

l2.c_ev#s -> l2.c_sc#n -> l2.c_seg#n style=signal
l1.h_ev#s -> l1.h_int#n -> l1.h_gpu#n style=signal accent
```

- **Automatic Light/Dark theming** (`c.Env().Dark` + `BackgroundColor: "light-dark(...)"` to eliminate startup flash)
- **Fine-grained rebuild isolation** (`ui.Scope` so clicking `+` updates only `ui.Textf`, never the outer card)
- **Accessible headless buttons** (`kit/control.Button` for keyboard :kbd[Enter] / :kbd[Space], focus, cursor, and ARIA `RoleButton`)
- **Zero-rebuild hover springs** (`.Interactive(ui.Interactive{Hover: ..., Spring: ui.SpringSnappy()})`)
- **Native application menus and window shortcuts** (`sys/menu` + `ui.OnWindowShortcut`)

Replace `main.go` with:

```go [main.go]
package main

import (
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
	increment := func() { count.Update(func(n int) int { return n + 1 }) }
	decrement := func() { count.Update(func(n int) int { return n - 1 }) }
	reset := func() { count.Set(0) }

	// Native menu bar on macOS/Windows; Linux uses in-window ui.OnWindowShortcut below.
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

		ui.WithFg(c, fg, func() {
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

						// Scope isolates count reads so clicks never rebuild the outer card;
						// Textf inherits fg reactively from ui.WithFg above on light/dark toggles.
						ui.Scope(c, func(c *ui.Ctx) {
							ui.Textf(c, "%d", count.Get(c)).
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
Save any edit in `main.go`. In Standard Dev Mode (`go tool etch dev`), Etch compiles in the background (**Build-Before-Swap**), keeping the live window interactive on compile errors and preserving geometry, scroll, and focus across swaps. Pass `--live` to keep the OS window and GPU context alive in a host process while reloading the app worker over shared memory.

Both humans and coding agents can inspect and verify the live app from a second terminal using [`go tool etch ctl`](/guides/tooling-and-testing/ctl-automation-and-probing) ([CTL Reference](/reference/tooling/ctl)):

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
go tool etch ctl env dark on
go tool etch ctl env rtl on
go tool etch ctl env reset

# Run layout, idle, and warning audits in one call
go tool etch ctl --json --no-color chain 'audit layout' 'audit idle' 'warnings'
```

::
:::
:::step{title="Build a Release Binary or OS Bundle (go tool etch build)"}
Build a stripped standalone binary or cross-compile native OS bundles from any host (`CGO_ENABLED=0`; full flag list in [CLI Reference](/reference/tooling/cli)):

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

- **`c.Env().Dark`** auto-subscribes the active scope to OS light/dark toggles ([Styling and Chrome Reference](/reference/core/styling-and-chrome)).
- **`BackgroundColor: "light-dark(#f8fafc, #0f172a)"`** paints the native window before frame 0 (no startup flash).
- **`ui.Scope` + `ui.Textf`** isolates `count.Get(c)` so clicks never rebuild the outer card ([Roots, Scopes, and State Reference](/reference/core/roots-scopes-and-state)).
- **`control.Button`** wires focus, pointer click, :kbd[Enter] / :kbd[Space], cursor, and `RoleButton` ARIA while leaving styling to you ([Kit Control Reference](/reference/kit/control)).
- **`.Interactive(ui.Interactive{...})`** animates hover, press, and focus-visible states on L1 with **zero Go UI rebuilds** and zero idle channels ([Motion Guide](/guides/motion/motion)).

Next: build a complete multi-pane app with split panes, editors, FLIP lists, native dialogs, and headless tests in the [Notes App Tutorial](/guides/getting-started/tutorial-notes-app).
