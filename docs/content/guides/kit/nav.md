+++
title = "Navigation (kit/nav)"
nav_title = "Navigation"
description = "Headless Tabs, spring-animated Segmented controls, Breadcrumb, Toolbar auto-registration, quiet pointer focus, and multi-view shell patterns in ekesti.dev/etch/kit/nav."
+++

# Navigation (`kit/nav`)

Headless L3 navigation primitives (`ekesti.dev/etch/kit/nav`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"} built strictly on public `ui`, `sys/input`, and [`kit/focus`](/reference/kit/focus) APIs. See [Headless Kit](./index.md) for composition patterns and [Kit Nav Reference](/reference/kit/nav) for exhaustive signatures and options.

## Quiet Pointer Focus and `PreserveFocus`

Desktop navigation widgets should feel crisp under keyboard navigation without flashing blue focus rings whenever a user clicks with a mouse—or stealing focus from an active document editor:

- **Mouse clicks stay quiet:** In `Tabs` and `Segmented`, pointer clicks call `roving.SetActive(idx)` instead of imperative `Ref.Focus()`. Normal focusable items focus quietly (`FocusVisible == false`), while chaining `.PreserveFocus()` on a tab, segment, or toolbar button keeps keyboard focus inside an active editor while still updating the active selection and roving `TabIndex(0)` target.
- **Keyboard and screen-reader actions show focus rings:** Arrow keys (reversing automatically under RTL when `Dir` is `ui.DirAuto`), :kbd[Home], :kbd[End], :kbd[PageUp], :kbd[PageDown], and `AccessPress` call `roving.FocusItem(...)` with `FocusVisible == true`.

## `nav.Tabs`

`nav.Tabs[T]` pairs an isolated `ui.Scope` with `RoleTabList` / `RoleTab` / `RoleTabPanel`, automatic `AddControls` linkage between each tab and its panel, `TabAutomatic` (default) vs. `TabManual` activation, and [`ui.Presence`](/guides/motion/presence-and-flip) panel transitions (`SkipInitialEnter: true`, optional `KeepMounted` + `.Collapsed()`).

```lineform
@title "Tabs TabList, Presence Panel & Quiet Pointer Focus"

col gap=1.6 align=center {
  row gap=2 align=stretch {
    ptr: box "Pointer Click" sub="roving.SetActive(i)\nFocusVisible = false" color=cyan fill=dots detail="Updates active tab quietly; .PreserveFocus() keeps editor focus intact"
    kbd: box "Arrows / Home / End\n& AccessPress" sub="roving.FocusItem(i)\nFocusVisible = true" color=green fill=solid detail="Honors Orientation, Loop, and RTL via DirAuto"
  }
  tabs: group "nav.Tabs[T] (Isolated ui.Scope)" accent {
    row gap=2 align=center {
      list: box "api.TabList" sub="RoleTabList · TabIndex(0/-1)\nAutomatic vs. Manual" detail="TabAutomatic activates on arrow move; TabManual waits for Enter/Space"
      pan: box "api.Panel" sub="RoleTabPanel · ui.Presence\nKeepMounted -> .Collapsed()" fill=hatch detail="Linked via AddControls; binds Opacity/Transform to st.Progress in L1"
    }
  }
}

ptr -> tabs.list "quiet / PreserveFocus"
kbd -> tabs.list "visible focus" style=signal accent
tabs.list -> tabs.pan "AddControls & active state" style=signal
```

```go [settings_tabs.go]
tab := ui.UseState(c, "general")
tabs := []string{"general", "editor", "shortcuts"}

nav.Tabs(c, tab, tabs, func(c *ui.Ctx, api nav.TabsAPI[string]) {
	ui.Col(c).Fill().Body(func() {
		api.TabList(c, func(renderItems func(func(*ui.Ctx, ui.Node, string, nav.TabState))) {
			renderItems(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
				bg := ui.Transparent()
				if st.Selected {
					bg = ui.Hex(0x1E293B)
				}
				h.PadXY(12, 6).Radius(6).Bg(bg).Body(func() {
					ui.Text(c, item, ui.TextStyle{Size: 13})
				})
			})
		}).Gap(4)

		for _, t := range tabs {
			api.Panel(c, t, func(c *ui.Ctx, h ui.Node, st nav.TabPanelState) {
				h = h.Fill()
				h.Bind().Opacity(st.Progress)
				h.Body(func() { renderTabContent(c, t) })
			})
		}
	})
}, nav.TabsOpts[string]{
	Label:      "Settings",
	Transition: ui.TransitionDefault(),
})
```

## `nav.Segmented` and `nav.Toolbar`

`nav.Segmented[T]` uses the lazy `*Parts` pattern (`RoleRadioGroup` + `AccessSegment`) with a zero-rebuild L1 spring indicator (`SegmentedOpts.Spring` is adjusted with `.ForDIP()` automatically). `nav.Toolbar` (`RoleToolbar`) provides its `*ToolbarScope` down the tree through `ui.Provide` and manages roving `TabIndex` inside an inner `ui.Scope` so arrowing through toolbar buttons never rebuilds the parent scope.

```lineform
@title "Segmented L1 Spring Indicator & Toolbar ui.Provide Registration"

col gap=1.5 align=stretch {
  seg: group "nav.Segmented[T] (L1 Spring)" badge="0 L2 REBUILDS" {
    row gap=1.4 align=stretch {
      meas: box "Active Item Rect" sub="Measured\nx, y, w, h" fill=solid detail="Captured from the selected segment's layout box"
      spr: box "Spring.ForDIP()" sub="L1 ChannelBank\n0 L2 rebuilds" accent fill=hatch detail="Pixel-threshold spring settles cleanly across DIP distances"
      ind: box "p.Indicator()" sub="Call BEFORE\nRenderItems" color=cyan detail="Lazy pass-through box bound via Translate + Size; omitted = 0 nodes"
    }
  }
  tb: group "nav.Toolbar (ui.Provide)" badge="ISOLATED SCOPE" {
    row gap=1.4 align=stretch {
      prov: box "Toolbar Root" sub="RoleToolbar\nui.Provide" fill=solid detail="Publishes *ToolbarScope via ui.Provide so helpers never thread tb"
      reg: box "RegisterToolbarItem" sub="Safe no-op\noutside bar" color=green detail="Preserves Disabled/PreserveFocus; also via nav.CurrentToolbar(c)"
      sc: box "Inner Roving Scope" sub="TabIndex(0/-1)\nisolated" fill=dots detail="Arrow, Home, and End navigation never rebuilds parent scope"
    }
  }
}

seg.meas#e -> seg.spr#w "target DIPs" style=signal accent
seg.spr#e -> seg.ind#w "L1 bind" style=signal accent
tb.prov#e -> tb.reg#w "CurrentToolbar(c)"
tb.reg#e -> tb.sc#w "roving arrows"
```

::callout{type="important" title="Call p.Indicator() before p.RenderItems(...)"}
`p.Indicator()` inserts a floating pass-through `ui.Box` into `p.Root` at call time. Calling it before `p.RenderItems(...)` ensures the sliding pill paints underneath the segment labels instead of covering them.
::

::code-group

```go [time_range_segmented.go]
rangeMode := ui.UseState(c, "Week")
ranges := []string{"Day", "Week", "Month", "Year"}

nav.Segmented(c, rangeMode, ranges, func(c *ui.Ctx, p nav.SegmentedParts[string]) {
	p.Root.PadAll(3).Gap(2).Radius(8).Bg(ui.Hex(0x0F172A))
	p.Indicator().Radius(6).Bg(ui.Hex(0x2563EB))
	p.RenderItems(func(c *ui.Ctx, h ui.Node, item string, st nav.SegmentedItemState) {
		fg := ui.Hex(0x94A3B8)
		if st.Selected {
			fg = ui.Hex(0xFFFFFF)
		}
		// Draw focus rings from st.FocusVisible (not st.Focused) so mouse clicks stay quiet:
		if st.FocusVisible {
			h = h.Border(ui.Stroke(1.5, ui.Hex(0x60A5FA)))
		}
		h.PadXY(12, 6).Radius(6).Center().Body(func() {
			ui.Text(c, item, ui.TextStyle{Size: 12, Weight: 500}).Fg(fg)
		})
	})
}, nav.SegmentedOpts[string]{
	Label:  "Time range",
	Spring: ui.SpringSnappy(),
})
```

```go [formatting_toolbar.go]
// Reusable button auto-registers if rendered inside nav.Toolbar (safe no-op elsewhere):
func ToolBtn(c *ui.Ctx, label string, onClick func()) ui.Node {
	btn := control.Button(c, onClick, control.ButtonOpts{
		Label:         label,
		PreserveFocus: true, // Keep keyboard focus inside the active text editor
	}).PadXY(8, 5).Radius(5).Body(func() {
		ui.Text(c, label, ui.TextStyle{Size: 12})
	})
	return nav.RegisterToolbarItem(c, btn)
}

func FormattingToolbar(c *ui.Ctx, onBold, onItalic, onLink func()) {
	nav.Toolbar(c, func(tb *nav.ToolbarScope) {
		ToolBtn(c, "Bold", onBold)
		ToolBtn(c, "Italic", onItalic)
		tb.Separator(c).Size(ui.Px(1), ui.Px(16)).Bg(ui.RGBA(1, 1, 1, 0.15))
		tb.Item(control.Button(c, onLink, control.ButtonOpts{Label: "Insert Link"}).PadAll(6))
	}, nav.ToolbarOpts{Label: "Formatting"}).Gap(4).Cross(ui.AlignCenter)
}
```

::

## `nav.Breadcrumb` and Multi-View Shell Recipe

`nav.Breadcrumb[T]` renders a `RoleNavigation` row of `RoleLink` entries, marking the final entry `CurrentPage` and wiring earlier entries for click, :kbd[Enter], and `AccessPress` via `OnNavigate(item, idx)`.

You do not need a separate router package to build a full desktop shell: combine `ui.State[navStack]`, `ui.Key` (reset transient views), `ui.Presence{KeepMounted: true}` + `.Collapsed()` (preserve editor drafts and scroll offsets), [`pane.SplitPane`](./pane.md), `nav.Breadcrumb`, and `ui.OnWindowShortcut` (`KeyBack`/`KeyForward` and :kbd[⌘]/:kbd[Ctrl]+:kbd[\[] / :kbd[\]]):

```go [app_shell.go]
type AppRoute int

const (
	RouteInbox AppRoute = iota
	RouteEditor
	RouteSettings
)

func (r AppRoute) Label() string {
	switch r {
	case RouteInbox:
		return "Inbox"
	case RouteEditor:
		return "Editor"
	default:
		return "Settings"
	}
}

type navStack struct {
	Entries []AppRoute
	Index   int
}

func (s navStack) Current() AppRoute { return s.Entries[s.Index] }
func (s navStack) CanBack() bool     { return s.Index > 0 }
func (s navStack) CanForward() bool  { return s.Index < len(s.Entries)-1 }

func AppShell(c *ui.Ctx) {
	history := ui.UseState(c, navStack{Entries: []AppRoute{RouteInbox}, Index: 0})
	splitRatio := ui.UseState(c, float32(0.24))

	navigate := func(next AppRoute) {
		history.Update(func(s navStack) navStack {
			if s.Current() == next {
				return s
			}
			entries := append(append([]AppRoute(nil), s.Entries[:s.Index+1]...), next)
			return navStack{Entries: entries, Index: len(entries) - 1}
		})
	}
	goBack := func() {
		history.Update(func(s navStack) navStack {
			if s.CanBack() {
				s.Index--
			}
			return s
		})
	}
	goForward := func() {
		history.Update(func(s navStack) navStack {
			if s.CanForward() {
				s.Index++
			}
			return s
		})
	}

	ui.OnWindowShortcut(c, input.KeyBack, 0, goBack)
	ui.OnWindowShortcut(c, input.KeyForward, 0, goForward)
	ui.OnWindowShortcut(c, input.KeyBracketLeft, input.ModPrimary, goBack)
	ui.OnWindowShortcut(c, input.KeyBracketRight, input.ModPrimary, goForward)

	cur := history.Get(c)
	route := cur.Current()

	pane.SplitPane(c, splitRatio,
		func(c *ui.Ctx, h ui.Node) {
			h.PadAll(10).Gap(4).Bg(ui.Hex(0x0F172A)).Body(func() {
				for _, r := range []AppRoute{RouteInbox, RouteEditor, RouteSettings} {
					item := r
					bg := ui.Transparent()
					if route == item {
						bg = ui.Hex(0x1E293B)
					}
					control.Button(c, func() { navigate(item) }, control.ButtonOpts{Label: item.Label()}).
						W(ui.Fill).PadXY(10, 7).Radius(6).Bg(bg).
						Body(func() { ui.Text(c, item.Label(), ui.TextStyle{Size: 13}) })
				}
			})
		},
		func(c *ui.Ctx, h ui.Node) {
			h.Bg(ui.Hex(0x111827)).Body(func() {
				ui.Col(c).Fill().Body(func() {
					ui.Row(c).W(ui.Fill).PadXY(14, 10).Gap(8).Cross(ui.AlignCenter).
						Border(ui.Stroke(1, ui.Hex(0x1E293B))).
						Body(func() {
							control.Button(c, goBack, control.ButtonOpts{Label: "Back", Disabled: !cur.CanBack()}).
								PadXY(8, 4).Radius(4).Body(func() { ui.Text(c, "←", ui.TextStyle{Size: 13}) })
							control.Button(c, goForward, control.ButtonOpts{Label: "Forward", Disabled: !cur.CanForward()}).
								PadXY(8, 4).Radius(4).Body(func() { ui.Text(c, "→", ui.TextStyle{Size: 13}) })

							nav.Breadcrumb(c, []string{"Workspace", route.Label()},
								func(c *ui.Ctx, bh ui.Node, seg string, _ nav.BreadcrumbItemState) {
									bh.Body(func() { ui.Text(c, seg, ui.TextStyle{Size: 13}) })
								},
								nav.BreadcrumbOpts[string]{
									RenderSeparator: func(c *ui.Ctx, _ int) {
										ui.Text(c, "/", ui.TextStyle{Size: 12}).Fg(ui.Hex(0x64748B)).PadXY(6, 0)
									},
									OnNavigate: func(_ string, idx int) {
										if idx == 0 {
											navigate(RouteInbox)
										}
									},
								},
							)
						})

					ui.Box(c).W(ui.Fill).H(ui.Flex(1)).Body(func() {
						// Keep editor mounted while hidden so cursor, undo stack, and scroll survive:
						ui.Presence(c, route == RouteEditor, ui.PresenceSpec{
							KeepMounted:      true,
							SkipInitialEnter: true,
						}, func(c *ui.Ctx, ps ui.PresenceState) {
							panel := ui.Box(c).Fill()
							panel.Bind().Opacity(ps.Progress)
							if ps.Closed {
								panel = panel.Collapsed()
							}
							panel.Body(func() { renderEditorScreen(c) })
						})

						if route != RouteEditor {
							ui.Key(c, route, func() {
								switch route {
								case RouteInbox:
									renderInboxScreen(c)
								case RouteSettings:
									renderSettingsScreen(c)
								}
							})
						}
					})
				})
			})
		},
		func(c *ui.Ctx, h ui.Node, st pane.SashState) {
			col := ui.Hex(0x1E293B)
			if st.Dragging || st.Hovered || st.Focused {
				col = ui.Hex(0x3B82F6)
			}
			h.Bg(col)
		},
		pane.SplitPaneOpts{MinFirst: 160, MinSecond: 320, DefaultRatio: 0.24, Label: "Resize sidebar"},
	).Fill()
}
```

## Common Pitfalls

1. **Calling `p.Indicator()` after `p.RenderItems(...)`:** Paints the sliding pill on top of segment labels. Always call `p.Indicator()` first.
2. **Drawing focus rings from `st.Focused` instead of `st.FocusVisible`:** Flashes keyboard rings on every mouse click. Gate rings on `st.FocusVisible` (or `ref.IsFocusVisible(c)`).
3. **Omitting `ItemKey` for non-comparable `T`:** Both `TabsOpts[T]` and `SegmentedOpts[T]` require `ItemKey` when `T` is a struct containing slices, maps, or funcs.
4. **Setting `TabIndex` manually inside `nav.Toolbar`:** Let `tb.Item(h)` or `nav.RegisterToolbarItem(c, h)` own roving `TabIndex` inside the toolbar's isolated scope.

For exhaustive options, structs, and verification hooks, see the [`kit/nav` Reference](/reference/kit/nav) and [`kit/focus` Reference](/reference/kit/focus).
