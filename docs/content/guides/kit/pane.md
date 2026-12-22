+++
title = "Panes (kit/pane)"
nav_title = "Panes"
description = "Headless ScrollArea with L1-bound scrollbars and RTL flipping, plus ui.Memo-isolated SplitPane, Sidebar, and PanelGroup containers in ekesti.dev/etch/kit/pane."
+++

# Panes (`kit/pane`)

Headless scrollable viewports and resizable multi-pane containers (`ekesti.dev/etch/kit/pane`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"} built on L1 [`Node.Scroll`](/guides/motion/scroll-and-pan) and [`Node.OnPan`](/guides/motion/scroll-and-pan) with zero internal imports. See [Headless Kit](./index.md) for composition patterns and the [`kit/pane` Reference](/reference/kit/pane) for exhaustive options and structs.

## `pane.ScrollArea`

`pane.ScrollArea` wraps `renderContent` inside a clipped `RoleScroll` viewport and overlays vertical and/or horizontal scrollbars bound directly to L1 **`scroll.ProgressY(c)`** and **`scroll.ProgressX(c)`** channels:

- **Zero L2 rebuilds during wheel/trackpad scrolling:** Thumb position and auto-hide fade animate purely in L1 `ChannelBank`. Track clicks jump directly, and thumb drags capture the pointer cleanly.
- **Built-in overlay or custom headless bars:** Enable `ScrollbarStyle{Enabled: true, AutoHide: true}` for a ready-to-use overlay bar, or supply `RenderVBar`/`RenderHBar` (still inheriting `AutoHide`, `IdleDelay: 800ms`, `FadeDuration: 200ms`, and `ReserveGutter`).
- **Automatic RTL flipping:** Under `DirAuto` (default), RTL viewports (`c.Env().RightToLeft`) automatically flip the vertical scrollbar to the left edge.

::code-group

```go [builtin_overlay.go]
scroll := ui.Use[ui.ScrollState](c)

pane.ScrollArea(c, scroll, func(c *ui.Ctx) {
	renderDocument(c)
}, pane.ScrollAreaOpts{
	Axes:  ui.ScrollVertical,
	Label: "Document",
	Scrollbar: pane.ScrollbarStyle{
		Enabled:        true,
		AutoHide:       true,
		Thickness:      6,
		HoverThickness: 8,
		ReserveGutter:  false,
	},
}).Fill() // Always bound the ScrollArea!
```

```go [custom_headless.go]
scroll := ui.Use[ui.ScrollState](c)

pane.ScrollArea(c, scroll, renderDocument, pane.ScrollAreaOpts{
	Scrollbar: pane.ScrollbarStyle{AutoHide: true, ReserveGutter: true},
	RenderVBar: func(c *ui.Ctx, bar pane.ScrollbarParts) {
		if !bar.Visible {
			return
		}
		bar.Track.Bg(ui.RGBA(1, 1, 1, 0.04))
		col := ui.RGBA(1, 1, 1, 0.25)
		if bar.Hovered || bar.Dragging {
			col = ui.RGBA(1, 1, 1, 0.55)
		}
		bar.Thumb.PadXY(2, 0).Body(func() {
			ui.Box(c).Fill().Radius(3).Bg(col)
		})
	},
}).Fill()
```

::

## Resizable Panes: `SplitPane`, `Sidebar`, and `PanelGroup`

All three resizable pane containers isolate their pane bodies via **`ui.Memo`** so dragging a sash or resizing a sidebar updates flex shares or DIP widths smoothly with **zero pane-subtree rebuilds**:

- **`pane.SplitPane`:** Two-pane horizontal or vertical split driven by a `*ui.State[float32]` ratio in `[0..1]`, with a focusable `RoleSplitter` sash (pointer capture, double-click reset to `DefaultRatio`, Arrow / :kbd[Shift]+Arrow stepping, :kbd[Home]/:kbd[End] bounds, optional :kbd[Enter] collapse).
- **`pane.Sidebar`:** Collapsible `SidebarLeading` or `SidebarTrailing` pane (`UseSidebarState`) with DIP width bounds, optional `Resizable: true` handle, `CollapsedWidth`, and a pre-wired `SidebarAPI.ToggleButton(c)` (`AccessExpanded` + `AddControls`).
- **`pane.PanelGroup`:** Multi-pane (`2..N`) container (`UsePanelGroupState`) driven by **normalized `ui.Flex` shares from frame 0** (no initial 2-frame layout bounce), with proportional collapse redistribution via `state.ToggleCollapse(idx)`.

::code-group

```go [split_pane.go]
ratio := ui.UseState(c, float32(0.25))

pane.SplitPane(c, ratio,
	func(c *ui.Ctx, h ui.Node) {
		h.Bg(ui.Hex(0x0F172A)).Body(func() { renderSidebar(c) })
	},
	func(c *ui.Ctx, h ui.Node) {
		h.Bg(ui.Hex(0x111827)).Body(func() { renderEditor(c) })
	},
	func(c *ui.Ctx, h ui.Node, st pane.SashState) {
		col := ui.Hex(0x1E293B)
		if st.Dragging || st.Hovered || st.Focused {
			col = ui.Hex(0x3B82F6)
		}
		h.Bg(col)
	},
	pane.SplitPaneOpts{
		MinFirst:     180,
		MinSecond:    320,
		DefaultRatio: 0.25,
		Collapsible:  true,
		Label:        "Resize sidebar",
	},
).Fill()
```

```go [sidebar.go]
sb := pane.UseSidebarState(c, 240, false)

pane.Sidebar(c,
	func(c *ui.Ctx, h ui.Node, api pane.SidebarAPI) {
		h.PadAll(12).Gap(8).Bg(ui.Hex(0x0F172A)).Body(func() {
			api.ToggleButton(c).PadXY(8, 5).Radius(6).Bg(ui.Hex(0x1E293B)).Body(func() {
				ui.Text(c, "Toggle", ui.TextStyle{Size: 12})
			})
			if !api.Collapsed {
				renderNavTree(c)
			}
		})
	},
	func(c *ui.Ctx, h ui.Node) {
		h.Bg(ui.Hex(0x111827)).Body(func() { renderWorkspace(c) })
	},
	func(c *ui.Ctx, h ui.Node, st pane.SidebarHandleState) {
		col := ui.Hex(0x1E293B)
		if st.Dragging || st.Hovered || st.Focused {
			col = ui.Hex(0x3B82F6)
		}
		h.Bg(col)
	},
	pane.SidebarOpts{
		Width:          sb.Width,
		Collapsed:      sb.Collapsed,
		DefaultWidth:   240,
		MinWidth:       160,
		MaxWidth:       420,
		CollapsedWidth: 48,
		Resizable:      true,
	},
).Fill()
```

```go [panel_group.go]
specs := []pane.PanelSpec{
	{ID: "files", InitialSize: 20, MinSize: 12, Collapsible: true, Render: renderFilesPane},
	{ID: "editor", InitialSize: 55, MinSize: 30, Render: renderEditorPane},
	{ID: "inspector", InitialSize: 25, MinSize: 15, Collapsible: true, Render: renderInspectorPane},
}
groupState := pane.UsePanelGroupState(c, specs)

pane.PanelGroup(c, groupState, specs, pane.PanelGroupOpts{
	Orientation: focus.Horizontal,
	Label:       "Workspace panes",
	RenderHandle: func(c *ui.Ctx, h ui.Node, st pane.PanelHandleState) {
		col := ui.Hex(0x1E293B)
		if st.Dragging || st.Hovered || st.Focused {
			col = ui.Hex(0x3B82F6)
		}
		h.Bg(col)
	},
}).Fill()
```

::

## Common Pitfalls

1. **Forgetting to bound `ScrollArea`, `SplitPane`, `Sidebar`, or `PanelGroup`:** Always chain `.Fill()` or an explicit `.Size(...)` / `.H(...)` on the returned root `ui.Node`. An unbounded `ScrollArea` expands to its full content height instead of scrolling, and putting `Fill`/`Pct`/`Spacer` on the scroll axis inside `renderContent` violates the [`1e6` scrollport rule](/guides/core/layout).
2. **Reading `ratio.Get(c)` or `sb.Width.Get(c)` in the parent scope:** Reading live drag state outside the pane widget forces the entire parent to rebuild every drag frame, defeating `ui.Memo` isolation.
3. **Forgetting to check `bar.Visible` in custom `RenderVBar`/`RenderHBar`:** Return early when `!bar.Visible` so scrollbars disappear cleanly when content fits inside the viewport.
4. **Mismatched `PanelSpec` lengths with `PanelGroupState`:** Keep stable `ID`s and matching slice length between `specs` and `UsePanelGroupState(c, specs)`.

See the [`kit/pane` Reference](/reference/kit/pane) for full `ScrollbarStyle`, `ScrollAreaOpts`, `SplitPaneOpts`, `SidebarOpts`, `PanelSpec`, and `PanelGroupOpts` definitions.
