+++
title = "Panes (kit/pane)"
nav_title = "Panes"
description = "Headless ScrollArea, SplitPane, Sidebar, and PanelGroup containers in ekesti.dev/etch/kit/pane."
+++

# Panes (`kit/pane`)

Headless scroll areas and resizable split panes (`ekesti.dev/etch/kit/pane`) :badge[L3]{variant="accent"}. Built on L1 [`Node.Scroll`](../motion/scroll-and-pan.md) and [`Node.OnPan`](../motion/scroll-and-pan.md) with zero internal imports. See [Headless Kit](./index.md) for composition patterns and scope isolation.

## `pane.ScrollArea`

```go
func ScrollArea(
	c *ui.Ctx,
	scroll *ui.ScrollState,
	renderContent func(c *ui.Ctx),
	opts ...ScrollAreaOpts,
) ui.Node
```

`RoleScroll` viewport with overlaid scrollbars bound directly to `scroll.ProgressY(c)` / `ProgressX(c)` (zero L2 rebuilds during wheel/trackpad scrolling). Track click jumps, thumb drag captures pointer, and RTL flips vertical bars to the left edge.

::param-field
+++
name = "Axes"
type = 'ui.ScrollAxes'
default = "ScrollVertical"
+++
Scrollable axes.
::

::param-field
+++
name = "Dir"
type = 'ui.Dir'
default = "DirAuto"
+++
Explicit LTR/RTL override (`DirAuto` reads `c.Env().RightToLeft`).
::

::param-field
+++
name = "MinThumbSize"
type = 'float32'
default = "24"
+++
Minimum thumb length in DIPs.
::

::param-field
+++
name = "ScrollbarSize"
type = 'float32'
default = "8"
+++
Track thickness in DIPs (or derived from `Scrollbar.Thickness`/`HoverThickness`).
::

::param-field
+++
name = "ScrollOpts"
type = 'ui.ScrollOpts'
+++
Physics, snap points, and `OnOffset` forwarded to `Node.Scroll`.
::

::param-field
+++
name = "Scrollbar"
type = 'pane.ScrollbarStyle'
+++
Built-in overlay config (`Enabled`, `ThumbColor`, `HoverColor`, `TrackColor`, `Thickness: 6`, `HoverThickness`, `Inset: 2`, `EndInset`, `Radius`, `AutoHide`, `IdleDelay: 800ms`, `FadeDuration: 200ms`, `ReserveGutter`).
::

::param-field
+++
name = "Label / Description / TestID"
type = 'string'
+++
Accessibility metadata on `RoleScroll`.
::

::param-field
+++
name = "RenderVBar / RenderHBar"
type = 'func(*ui.Ctx, ScrollbarParts)'
+++
Custom renderers receiving `ScrollbarParts{Orientation, Track, Thumb, Progress, Opacity, ThumbSize, ThumbOffset, MaxOffset, Visible, Dragging, Hovered, Active}`.
::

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
}).Fill()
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

## `pane.SplitPane`

```go
func SplitPane(
	c *ui.Ctx,
	ratio *ui.State[float32],
	renderFirst func(c *ui.Ctx, h ui.Node),
	renderSecond func(c *ui.Ctx, h ui.Node),
	renderSash func(c *ui.Ctx, h ui.Node, st SashState),
	opts ...SplitPaneOpts,
) ui.Node
```

Two-pane resizable container with a focusable `RoleSplitter` sash (`SashState{Ratio, Dragging, Hovered, Focused, Collapsed, Index}`). Pane bodies are isolated via `ui.Memo` + `ui.Flex` ratios so dragging the sash does not rebuild either pane subtree or bounce on mount.

::param-field
+++
name = "Orientation"
type = 'focus.Orientation'
default = "focus.Horizontal"
+++
`Horizontal` (left/right) or `Vertical` (top/bottom).
::

::param-field
+++
name = "MinFirst / MinSecond"
type = 'float32'
+++
Minimum DIP extents converted to live ratio bounds.
::

::param-field
+++
name = "MinRatio / MaxRatio"
type = 'float32'
default = "0 / 1"
+++
Ratio clamps in `[0..1]`.
::

::param-field
+++
name = "SashSize"
type = 'float32'
default = "6"
+++
Divider thickness in DIPs.
::

::param-field
+++
name = "Step / LargeStep"
type = 'float32'
default = "0.02 / 0.10"
+++
Arrow and :kbd[Shift]+Arrow keyboard step fractions.
::

::param-field
+++
name = "DefaultRatio"
type = 'float32'
default = "0.5"
+++
Fallback initial ratio and double-click reset target (`> 0`).
::

::param-field
+++
name = "Collapsible"
type = 'bool'
default = "false"
+++
Lets :kbd[Enter] or AT `AccessCollapse`/`AccessExpand` collapse the first pane to `0`.
::

::param-field
+++
name = "Disabled / Label / Description / TestID"
type = 'bool / string'
+++
Input lock and `RoleSplitter` accessibility metadata.
::

::param-field
+++
name = "OnChange / OnDragEnd"
type = 'func(float32)'
+++
Continuous ratio callback and pointer-release callback.
::

- **Inputs**: Drag captures pointer (`CursorResizeEW` / `CursorResizeNS`); double-click resets to `DefaultRatio`; :kbd[←] / :kbd[→] (or :kbd[↑] / :kbd[↓]) step by `Step` (+ :kbd[Shift] for `LargeStep`); :kbd[Home] / :kbd[End] jump to bounds; :kbd[Enter] toggles collapse.
- **AT**: `RoleSplitter` exposing `0..100%`, `ActionIncrement`, `ActionDecrement`, `ActionSetValue`, and `ActionExpand`/`ActionCollapse`.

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

## `pane.Sidebar` and `pane.PanelGroup`

- **`pane.Sidebar(c, renderSidebar, renderContent, renderHandle, opts...)`** — Collapsible leading or trailing sidebar (`NewSidebarState` / `UseSidebarState`) with optional `Resizable: true` handle, keyboard stepping, `CollapsedWidth`, and `SidebarAPI.ToggleButton(c)`. Both the sidebar and main content panes are isolated via `ui.Memo` so dragging the resize handle never rebuilds either pane subtree.
- **`pane.PanelGroup(c, state, specs, opts...)`** — Multi-pane resizable container (`NewPanelGroupState` / `UsePanelGroupState`) driven by normalized `ui.Flex` shares from frame 0 (no initial 2-frame layout bounce) with `ui.Memo`-isolated pane bodies so handle drags do not rebuild heavy pane subtrees unless a pane collapses or its parent rebuilds. See [Kit API Reference](../../reference/kit-api.md#kitpane) for full `SidebarOpts`, `PanelSpec`, and `PanelGroupOpts` signatures.
