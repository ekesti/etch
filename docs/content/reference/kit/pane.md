+++
title = "kit/pane Reference"
nav_title = "kit/pane"
description = "Exhaustive API reference for ekesti.dev/etch/kit/pane: ScrollArea, SplitPane, Sidebar, and PanelGroup."
+++

# `kit/pane`

`import "ekesti.dev/etch/kit/pane"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Headless scrollable viewport and resizable multi-pane layout containers built on L1 [`Node.Scroll`](/reference/motion/scroll-and-pan) and [`Node.OnPan`](/reference/motion/scroll-and-pan), with `ui.Memo` pane isolation and zero `internal/*` imports.

## When to Choose Each Pane Container

| Need | Widget | Isolation / Motion Model | ARIA Role |
| :--- | :--- | :--- | :--- |
| Scrollable viewport with built-in or custom overlay scrollbars | `ScrollArea` | Scrollbar thumb bound directly to L1 `scroll.ProgressY`/`ProgressX` (0 L2 rebuilds during wheel/trackpad scrolling) | `RoleScroll` |
| Two panes separated by a single ratio-based sash (`[0..1]`) | `SplitPane` | Both pane bodies isolated via `ui.Memo` + `ui.Flex` ratios (0 pane rebuilds while dragging) | `RoleSplitter` |
| Collapsible leading or trailing sidebar with DIP width + optional resize | `Sidebar` (`SidebarState`) | Both sidebar and main content panes isolated via `ui.Memo` + `SidebarAPI.ToggleButton(c)` | `RoleRegion` + `RoleSplitter` |
| 2 to N panes sharing normalized fractional space with collapse redistribution | `PanelGroup` (`PanelGroupState`) | Normalized `ui.Flex` shares from frame 0 (no 2-frame bounce) + `ui.Memo`-isolated pane bodies | `RoleGroup` + `RoleSplitter` |
| Bare scrollable container without visual scrollbars | `ui.Col(c).Scroll(...)` ([`/reference/motion/scroll-and-pan`](/reference/motion/scroll-and-pan)) | L1 scroll only | — |

## Widget Mechanics & Key Options

### `ScrollArea`

- Wraps `renderContent` inside a clipped `RoleScroll` container and overlays vertical and/or horizontal scrollbar tracks whose thumbs bind directly to L1 `scroll.ProgressY(c)` / `scroll.ProgressX(c)` channels.
- Supports track click-to-jump, pointer-captured thumb dragging, `AutoHide` fade channels, optional gutter reservation (`ReserveGutter: true`), and automatic RTL vertical scrollbar flipping to the left edge (`DirAuto` reads `c.Env().RightToLeft`).
- The built-in styled renderer activates on an axis only when `Scrollbar.Enabled == true` AND the corresponding `RenderVBar` / `RenderHBar` is `nil`. Even when using custom `RenderVBar`/`RenderHBar`, `Scrollbar.AutoHide`, `IdleDelay`, `FadeDuration`, `ReserveGutter`, and `EndInset` still apply.

::param-field
+++
name = "ScrollAreaOpts.Axes / Dir / MinThumbSize / ScrollbarSize"
type = "ui.ScrollAxes / ui.Dir / float32 / float32"
lang = "go"
default = "ui.ScrollVertical / ui.DirAuto / 24 / 8 (or max(maxThick+inset*2, 10))"
+++
Scrollable axes, direction override, minimum thumb length in DIPs, and track thickness in DIPs.
::

::param-field
+++
name = "ScrollbarStyle"
type = "struct"
lang = "go"
default = "Thickness: 6, Inset: 2, IdleDelay: 800ms, FadeDuration: 200ms"
+++
Built-in overlay scrollbar visual & fade config (`Enabled`, `ThumbColor`, `HoverColor`, `TrackColor`, `Thickness`, `HoverThickness`, `Inset`, `EndInset`, `Radius`, `AutoHide`, `IdleDelay`, `FadeDuration`, `ReserveGutter`). `Radius <= 0` defaults to `thickness * 0.5`.
::

### `SplitPane`

- Two-pane container (`focus.Horizontal` left/right or `focus.Vertical` top/bottom) driven by `*ui.State[float32]` ratio in `[0..1]`.
- Isolates both `renderFirst` and `renderSecond` via `ui.Memo` + `ui.Flex` so dragging the sash updates layout ratios smoothly without rebuilding either pane subtree.
- **Inputs & AT:** Dragging captures pointer (`CursorResizeEW` / `CursorResizeNS`); double-click resets to `DefaultRatio` (`> 0`); arrow keys step by `Step` (:kbd[Shift]: `LargeStep`); :kbd[Home] / :kbd[End] jump to bounds; :kbd[Enter] (when `Collapsible: true`) collapses/restores the first pane. `RoleSplitter` exposes `0..100%` and `ActionIncrement | ActionDecrement | ActionSetValue | ActionExpand | ActionCollapse`.

::param-field
+++
name = "SplitPaneOpts.SashSize / Step / LargeStep / DefaultRatio"
type = "float32"
lang = "go"
default = "6 / 0.02 / 0.10 / 0.5"
+++
Divider thickness in DIPs, keyboard step fractions, and initial/double-click reset ratio. `MinFirst` and `MinSecond` enforce live DIP minimums converted to ratio clamps alongside `MinRatio` / `MaxRatio`.
::

### `Sidebar` & `SidebarState`

- Collapsible `SidebarLeading` or `SidebarTrailing` pane paired with a filling main content pane and optional `Resizable: true` `RoleSplitter` handle.
- Both the sidebar and main content panes are isolated via `ui.Memo`, so dragging the resize handle never rebuilds either subtree.
- `SidebarAPI.ToggleButton(c)` returns a pre-wired `RoleButton` with `AccessExpanded`, `AddControls` targeting the sidebar region, click/:kbd[Enter]/:kbd[Space], and `AccessPress`.
- Double-clicking the resize handle resets width to `DefaultWidth`.

::param-field
+++
name = "SidebarOpts.DefaultWidth / MinWidth / MaxWidth / CollapsedWidth"
type = "float32"
lang = "go"
default = "240 / 0 / max(defaultW*2, 480) / 0"
+++
Width bounds in DIPs. `HandleSize` defaults to `6`, `Step` to `10` DIPs, `LargeStep` to `40` DIPs, `Label` to `"Sidebar"`, and `HandleLabel` to `"Resize sidebar"`. Nil `Width`/`Collapsed` state pointers fall back to internal scope state.
::

### `PanelGroup` & `PanelGroupState`

- Multi-pane container (`Horizontal` or `Vertical`) driven by normalized fractional shares in `[0, 1]` summing to `1.0` (percentages summing to `100` are normalized proportionally; all-zero `InitialSize` distributes equally across panes).
- Uses normalized `ui.Flex` shares from frame 0 (eliminating initial layout bounce) and isolates each pane body via `ui.Memo` so dragging a handle never rebuilds pane subtrees unless a pane collapses or the parent rebuilds.
- `PanelGroupState.ToggleCollapse(idx)` collapses or expands a `Collapsible: true` panel only if at least one other panel remains expanded, proportionally redistributing its share across remaining expanded panels.

::param-field
+++
name = "PanelGroupOpts.HandleSize / Step / LargeStep"
type = "float32"
lang = "go"
default = "6 / 0.02 / 0.10"
+++
Handle thickness in DIPs and keyboard arrow / :kbd[Shift]+Arrow share increments.
::

## Exhaustive API Surface

```go [kit_pane.go]
package pane // import "ekesti.dev/etch/kit/pane"

// Enums & Constants
type ScrollbarOrientation uint8
const (
	ScrollVertical ScrollbarOrientation = iota
	ScrollHorizontal
)

type SidebarSide uint8
const (
	SidebarLeading SidebarSide = iota
	SidebarTrailing
)

// Widget Functions
func ScrollArea(c *ui.Ctx, scroll *ui.ScrollState, renderContent func(c *ui.Ctx), opts ...ScrollAreaOpts) ui.Node
func SplitPane(c *ui.Ctx, ratio *ui.State[float32], renderFirst func(c *ui.Ctx, h ui.Node), renderSecond func(c *ui.Ctx, h ui.Node), renderSash func(c *ui.Ctx, h ui.Node, st SashState), opts ...SplitPaneOpts) ui.Node
func Sidebar(c *ui.Ctx, renderSidebar func(c *ui.Ctx, h ui.Node, api SidebarAPI), renderContent func(c *ui.Ctx, h ui.Node), renderHandle func(c *ui.Ctx, h ui.Node, st SidebarHandleState), opts ...SidebarOpts) ui.Node
func PanelGroup(c *ui.Ctx, state *PanelGroupState, specs []PanelSpec, opts ...PanelGroupOpts) ui.Node

// ScrollArea Types
type ScrollbarParts struct {
	Orientation                ScrollbarOrientation
	Track, Thumb               ui.Node
	Progress, Opacity          ui.Channel
	ThumbSize, ThumbOffset     float32
	MaxOffset                  float32
	Visible, Dragging          bool
	Hovered, Active            bool
}

type ScrollbarStyle struct {
	Enabled                            bool
	ThumbColor, HoverColor, TrackColor ui.Color
	Thickness, HoverThickness          float32
	Inset, EndInset, Radius            float32
	AutoHide                           bool
	IdleDelay, FadeDuration            time.Duration
	ReserveGutter                      bool
}

type ScrollAreaOpts struct {
	Axes                       ui.ScrollAxes
	Dir                        ui.Dir
	MinThumbSize               float32
	ScrollbarSize              float32
	ScrollOpts                 ui.ScrollOpts
	Scrollbar                  ScrollbarStyle
	Label, Description, TestID string
	RenderVBar, RenderHBar     func(c *ui.Ctx, bar ScrollbarParts)
}

// SplitPane Types
type SashState struct {
	Ratio                              float32
	Dragging, Hovered, Focused         bool
	Collapsed                          bool
	Index                              int
}

type SplitPaneOpts struct {
	Orientation                focus.Orientation
	MinFirst, MinSecond        float32
	MinRatio, MaxRatio         float32
	SashSize                   float32
	Step, LargeStep            float32
	DefaultRatio               float32
	Collapsible, Disabled      bool
	Label, Description, TestID string
	OnChange, OnDragEnd        func(float32)
}

// Sidebar & SidebarState Types
type SidebarAPI struct {
	Collapsed bool
	Width     float32
	Toggle    func()
	SetWidth  func(float32)
	// unexported fields
}
func (a SidebarAPI) ToggleButton(c *ui.Ctx) ui.Node

type SidebarHandleState struct {
	Width                      float32
	Dragging, Hovered, Focused bool
	Collapsed                  bool
}

type SidebarOpts struct {
	Side                           SidebarSide
	Width                          *ui.State[float32]
	Collapsed                      *ui.State[bool]
	DefaultWidth, MinWidth         float32
	MaxWidth, CollapsedWidth       float32
	Resizable                      bool
	HandleSize, Step, LargeStep    float32
	Disabled                       bool
	Label, HandleLabel             string
	ToggleLabel, Description       string
	TestID                         string
	OnWidthChange, OnDragEnd       func(float32)
	OnCollapse                     func(bool)
}

type SidebarState struct {
	Width     *ui.State[float32]
	Collapsed *ui.State[bool]
}
func NewSidebarState(defaultWidth float32, collapsed bool) *SidebarState
func UseSidebarState(c *ui.Ctx, defaultWidth float32, collapsed bool) *SidebarState

// PanelGroup & PanelGroupState Types
type PanelSpec struct {
	ID                         string
	InitialSize, MinSize       float32
	MaxSize                    float32
	Collapsed, Collapsible     bool
	Label, TestID              string
	Render                     func(c *ui.Ctx, h ui.Node, st PanelState)
}

type PanelState struct {
	ID              string
	Index           int
	Size, PixelSize float32
	Collapsed       bool
}

type PanelHandleState struct {
	Index                      int
	Dragging, Hovered, Focused bool
}

type PanelGroupOpts struct {
	Orientation                focus.Orientation
	HandleSize                 float32
	Step, LargeStep            float32
	Disabled                   bool
	Label, Description, TestID string
	RenderHandle               func(c *ui.Ctx, h ui.Node, st PanelHandleState)
	HandleLabel                func(index int) string
	OnChange, OnDragEnd        func(sizes []float32)
}

type PanelGroupState struct { /* unexported */ }
func NewPanelGroupState(specs []PanelSpec) *PanelGroupState
func UsePanelGroupState(c *ui.Ctx, specs []PanelSpec) *PanelGroupState
func (s *PanelGroupState) Sizes() []float32
func (s *PanelGroupState) Collapsed() []bool
func (s *PanelGroupState) ToggleCollapse(idx int) bool
func (s *PanelGroupState) Reset()
```

## Invariants & Anti-Patterns

- **Always bound `ScrollArea`, `SplitPane`, `Sidebar`, and `PanelGroup`.** Chain `.Fill()` or explicit `.Size(...)` / `.H(...)` on the returned root `ui.Node`. Unbounded `ScrollArea` containers expand to their content height instead of scrolling, and placing `Fill`/`Pct`/`Spacer` on the scroll axis inside `renderContent` violates the [`1e6` scrollport invariant](/reference/motion/scroll-and-pan).
- **Do not read `ratio.Get(c)` or `sidebarState.Width.Get(c)` in the parent scope that builds `SplitPane` or `Sidebar`.** Both widgets isolate sash/handle drags from heavy pane subtrees using `ui.Memo`; reading the live width/ratio in the parent forces full parent rebuilds every drag frame.
- **Check `bar.Visible` inside custom `RenderVBar` / `RenderHBar`.** Return early when `!bar.Visible` so scrollbars do not paint when content fits within the viewport.
- **Keep `PanelGroup` `specs` length consistent with `PanelGroupState`.** `NewPanelGroupState`/`UsePanelGroupState` normalizes initial sizes against `specs`; pass stable `ID`s per `PanelSpec`.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Test sash dragging with `tv.Drag(...)`, double-click reset with `tv.DoubleClickTestID(...)`, and keyboard resizing with `tv.PressKey(input.KeyRight, 0)` / `input.ModShift` on `RoleSplitter` nodes.
  - Verify `ScrollArea` auto-hide fade and zero idle tracks with `tv.Scroll(...)`, `tv.StepFrame(800 * time.Millisecond)`, `tv.Settle(...)`, and `tv.IdleStatus()`.
  - Confirm `SplitPane` / `Sidebar` / `PanelGroup` pane isolation by incrementing a build counter inside pane render callbacks and asserting 0 increments during drag steps.
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'audit layout' 'scopes' 'warnings'` to verify zero unbounded scrollport overflows and confirm sash drags rebuild only the splitter scope.

Related: [Panes Guide](/guides/kit/pane) · [Motion Scroll & Pan](/reference/motion/scroll-and-pan) · [Core Layout](/reference/core/layout) · [Headless Kit Reference](/reference/kit).
