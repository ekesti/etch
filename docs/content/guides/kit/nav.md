+++
title = "Navigation (kit/nav)"
nav_title = "Navigation"
description = "Headless Tabs, spring-animated Segmented controls, Breadcrumb, Toolbar, and multi-view shell patterns in ekesti.dev/etch/kit/nav."
+++

# Navigation (`kit/nav`)

Headless navigation primitives (`ekesti.dev/etch/kit/nav`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](./index.md) for composition patterns and roving focus rules.

## `nav.Tabs[T]`

```go [tabs_sig.go]
func Tabs[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, api TabsAPI[T]),
	opts ...TabsOpts[T],
)
```

`RoleTabList` / `RoleTab` / `RoleTabPanel` with `Controls` linkage, `TabAutomatic` (default) vs `TabManual` activation, and [`ui.Presence`](../motion/presence-and-flip.md) panel transitions (`SkipInitialEnter: true`, `KeepMounted`, `Transition`).

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `api.Active` | `func() T` | Currently active tab value |
| `api.TabList` | `func(c, func(renderItems)) ui.Node` | Builds `RoleTabList` (`Row`/`Col`); `TabState{Selected, Focused, Disabled, Index, Count}` |
| `api.Panel` | `func(c, item, func(*Ctx, ui.Node, TabPanelState))` | Mounts `RoleTabPanel` with `TabPanelState{Shown, Entering, Exiting, Progress}` |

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
				h.Body(func() {
					renderTabContent(c, t)
				})
			})
		}
	})
}, nav.TabsOpts[string]{
	Label:      "Settings",
	Transition: ui.TransitionDefault(),
})
```

## `nav.Segmented[T]`

```go [segmented_sig.go]
func Segmented[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, parts SegmentedParts[T]),
	opts ...SegmentedOpts[T],
) ui.Node
```

`RoleRadioGroup` with `AccessSegment` items and a zero-rebuild L1 spring indicator (`Spring` is `.ForDIP()`-adjusted automatically).

::callout
+++
type = "important"
title = "Call p.Indicator() before p.RenderItems(...)"
+++
So the floating spring-driven pill paints beneath the segment labels instead of covering them.
::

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
		h.PadXY(12, 6).Radius(6).Center().Body(func() {
			ui.Text(c, item, ui.TextStyle{Size: 12, Weight: 500}).Fg(fg)
		})
	})
}, nav.SegmentedOpts[string]{
	Label:  "Time range",
	Spring: ui.SpringSnappy(),
})
```

## `nav.Breadcrumb[T]` and `nav.Toolbar`

```go [breadcrumb_toolbar_sigs.go]
func Breadcrumb[T any](c *ui.Ctx, items []T, render func(*ui.Ctx, ui.Node, T, BreadcrumbItemState), opts ...BreadcrumbOpts[T]) ui.Node
func Toolbar(c *ui.Ctx, body func(tb *ToolbarScope), opts ...ToolbarOpts) ui.Node
func CurrentToolbar(c *ui.Ctx) *ToolbarScope
func RegisterToolbarItem(c *ui.Ctx, h ui.Node, disabled ...bool) ui.Node
```

- **`Breadcrumb`**: `RoleNavigation` row of `RoleLink` entries; final entry gets `Current: input.CurrentPage`. Earlier entries invoke `OnNavigate(item, idx)`. Use `RenderSeparator` for slashes/chevrons.
- **`Toolbar`**: `RoleToolbar` roving across mixed controls via `tb.Item(h, disabled...)` (preserving existing `Disabled(true)` on controls when `disabled` is omitted, and isolating roving `TabIndex` inside an inner `ui.Scope`) and perpendicular `tb.Separator(c)`. `Toolbar` also provides its `*ToolbarScope` via `ui.Provide`, so reusable button widgets can call `nav.RegisterToolbarItem(c, btn)` (or inspect `nav.CurrentToolbar(c)`) to auto-register without threading `tb` down every call. `TabsOpts`, `SegmentedOpts`, and `ToolbarOpts` all accept `Dir ui.Dir` (`DirAuto` inherits `c.Env().RightToLeft`).

```go [formatting_toolbar.go]
func FormattingToolbar(c *ui.Ctx, onBold, onItalic, onLink func()) {
	nav.Toolbar(c, func(tb *nav.ToolbarScope) {
		tb.Item(control.Button(c, onBold, control.ButtonOpts{Label: "Bold", PreserveFocus: true}).PadAll(6))
		tb.Item(control.Button(c, onItalic, control.ButtonOpts{Label: "Italic", PreserveFocus: true}).PadAll(6))
		tb.Separator(c).Size(ui.Px(1), ui.Px(16)).Bg(ui.RGBA(1, 1, 1, 0.15))
		tb.Item(control.Button(c, onLink, control.ButtonOpts{Label: "Insert Link"}).PadAll(6))
	}, nav.ToolbarOpts{Label: "Formatting"}).Gap(4).Cross(ui.AlignCenter)
}
```

## Recipe: Multi-View Shell with History

No router package is needed: combine `ui.State[Route]`, `ui.Key` (reset transient views), `ui.Presence{KeepMounted: true}` + `.Collapsed()` (preserve editor scroll/draft), `pane.SplitPane`, `nav.Breadcrumb`, and `ui.OnWindowShortcut` (`KeyBack`/`KeyForward` + `Cmd/Ctrl+[` / `]`).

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
		s := history.Peek()
		if s.Current() == next {
			return
		}
		entries := append(append([]AppRoute(nil), s.Entries[:s.Index+1]...), next)
		history.Set(navStack{Entries: entries, Index: len(entries) - 1})
	}
	goBack := func() {
		s := history.Peek()
		if s.CanBack() {
			s.Index--
			history.Set(s)
		}
	}
	goForward := func() {
		s := history.Peek()
		if s.CanForward() {
			s.Index++
			history.Set(s)
		}
	}

	ui.OnWindowShortcut(c, input.KeyBack, 0, goBack)
	ui.OnWindowShortcut(c, input.KeyForward, 0, goForward)
	ui.OnWindowShortcut(c, input.KeyBracketLeft, input.ModPrimary, goBack)
	ui.OnWindowShortcut(c, input.KeyBracketRight, input.ModPrimary, goForward)

	cur := history.Get(c)
	route := cur.Current()
	sidebarItems := []AppRoute{RouteInbox, RouteEditor, RouteSettings}

	pane.SplitPane(c, splitRatio,
		func(c *ui.Ctx, h ui.Node) {
			h.PadAll(10).Gap(4).Bg(ui.Hex(0x0F172A)).Body(func() {
				for _, r := range sidebarItems {
					item := r
					bg := ui.Transparent()
					if route == item {
						bg = ui.Hex(0x1E293B)
					}
					control.Button(c, func() { navigate(item) }, control.ButtonOpts{
						Label: item.Label(),
					}).W(ui.Fill).PadXY(10, 7).Radius(6).Bg(bg).Body(func() {
						ui.Text(c, item.Label(), ui.TextStyle{Size: 13})
					})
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

							trail := []string{"Workspace", route.Label()}
							nav.Breadcrumb(c, trail, func(c *ui.Ctx, bh ui.Node, seg string, st nav.BreadcrumbItemState) {
								bh.Body(func() { ui.Text(c, seg, ui.TextStyle{Size: 13}) })
							}, nav.BreadcrumbOpts[string]{
								RenderSeparator: func(c *ui.Ctx, _ int) {
									ui.Text(c, "/", ui.TextStyle{Size: 12}).Fg(ui.Hex(0x64748B)).PadXY(6, 0)
								},
								OnNavigate: func(_ string, idx int) {
									if idx == 0 {
										navigate(RouteInbox)
									}
								},
							})
						})

					ui.Box(c).W(ui.Fill).H(ui.Flex(1)).Body(func() {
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
