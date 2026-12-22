+++
title = "kit/nav Reference"
nav_title = "kit/nav"
description = "Exhaustive API reference for ekesti.dev/etch/kit/nav: Tabs, spring-animated Segmented, Breadcrumb, Toolbar (CurrentToolbar / RegisterToolbarItem), quiet pointer focus, and PreserveFocus."
+++

# `kit/nav`

`import "ekesti.dev/etch/kit/nav"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Headless L3 navigation primitives — `Tabs`, L1 spring-animated `Segmented`, `Breadcrumb`, and `Toolbar` — built on [`kit/focus`](/reference/kit/focus) roving focus and public `ui` / `sys/input` APIs.

## When to Choose Each Navigation Primitive

| Need | Widget | Pattern | Primary ARIA Role(s) |
| :--- | :--- | :--- | :--- |
| Switchable content views with linked tab panels | `Tabs[T]` | Scoped API (`TabsAPI[T]`) | `RoleTabList` / `RoleTab` / `RoleTabPanel` |
| Compact mutually-exclusive mode switcher with sliding pill | `Segmented[T]` | Lazy `*Parts` (`SegmentedParts[T]`) | `RoleRadioGroup` / `RoleRadio` (`AccessSegment`) |
| Hierarchical location trail with current-page marker | `Breadcrumb[T]` | Direct Node (`Row`) | `RoleNavigation` / `RoleLink` (`CurrentPage`) |
| Heterogeneous row/column of actions with roving tabindex | `Toolbar` (+ `RegisterToolbarItem`) | Direct Node + `ui.Provide` | `RoleToolbar` / `RoleSeparator` |

## Quiet Pointer Focus & `PreserveFocus` Contract

Navigation controls in desktop apps must never flash keyboard focus rings on mouse clicks or steal focus from an active document editor when the caller opts into `PreserveFocus`:

- **Pointer clicks call `roving.SetActive(idx)` (not `FocusItem`).** In both `Tabs` and `Segmented`, clicking an enabled item updates the roving active index and selection without calling imperative `Ref.Focus()`. If the node has normal focusability, Etch's core pointer-focus path focuses it **quietly** (`FocusVisible == false`, no focus-ring flash).
- **`.PreserveFocus()` on tab/segment items:** Chaining `.PreserveFocus()` on a tab or segment item handle (`h.PreserveFocus()`) lets pointer clicks switch the active tab/segment and advance the roving `TabIndex(0)` target **without stealing keyboard focus** from an active `TextInput` or `TextArea`. Pressing :kbd[Tab] into the group still lands on the newly active item with `FocusVisible == true`.
- **Keyboard & AT activation set `FocusVisible == true`.** Arrow keys, :kbd[Home], :kbd[End], :kbd[PageUp], :kbd[PageDown], typeahead, and assistive-technology `AccessPress` call `roving.FocusItem(...)` (default visible focus), turning on `SegmentedItemState.FocusVisible` / `ref.IsFocusVisible(c)`.
- **Editor toolbars:** Pass `control.ButtonOpts{PreserveFocus: true}` (or `ToggleButtonOpts{PreserveFocus: true}`) on buttons registered in `nav.Toolbar` so clicking Bold/Italic keeps focus inside the active text buffer while roving keyboard navigation (:kbd[←]/:kbd[→]/:kbd[Home]/:kbd[End]) still moves cleanly across the toolbar.

## Widget Mechanics & Key Options

### `Tabs[T]`

- Wraps state reads inside an isolated `ui.Scope` so switching tabs rebuilds only the `Tabs` subtree.
- Links each `RoleTab` to its matching `RoleTabPanel` via `AddControls`.
- `api.Panel(c, item, body)` uses `ui.Presence` with `SkipInitialEnter: true`, optional `Transition`, and `KeepMounted: true` (inactive panels remain mounted with `.Collapsed()` to preserve scroll/input state).

::param-field
+++
name = "TabsOpts[T].Activation"
type = "TabActivationMode"
lang = "go"
default = "TabAutomatic"
+++
`TabAutomatic` activates tabs immediately on arrow navigation; `TabManual` moves roving focus on arrows and activates only on :kbd[Enter], :kbd[Space], click, or `AccessPress`.
::

::param-field
+++
name = "TabsOpts[T].Orientation / NoLoop / Dir / KeepMounted / Transition"
type = "focus.Orientation / bool / ui.Dir / bool / ui.TransitionSpec"
lang = "go"
default = "focus.Horizontal / false / ui.DirAuto / false / instant"
+++
`DirAuto` inherits `c.Env().RightToLeft`. `ItemKey` is required for non-comparable `T`.
::

### `Segmented[T]`

- Lazy `*Parts` control returning its root `ui.Node` (`RoleRadioGroup`) and passing `SegmentedParts[T]` to `render`.
- **L1 zero-rebuild indicator:** `p.Indicator()` lazily allocates a single floating, pass-through `ui.Box` bound via `Bind().TranslateX` / `TranslateY` / `Width` / `Height` to L1 `ui.Spring` channels targeting the active item's measured rect (`.Collapsed()` until the first rect is measured). `SegmentedOpts.Spring` is automatically scaled with `.ForDIP()`.
- Calling `p.Indicator()` multiple times in one build returns the same handle; omitting it allocates zero indicator nodes. **Call `p.Indicator()` before `p.RenderItems(...)`** so the pill paints beneath segment text.
- `SegmentedItemState` exposes `Selected`, `Focused`, `FocusVisible`, `Disabled`, `Index`, and `Count`.

::param-field
+++
name = "SegmentedOpts[T].Spring / Orientation / NoLoop / Dir"
type = "ui.SpringSpec / focus.Orientation / bool / ui.Dir"
lang = "go"
default = "zero (default spring) / focus.Horizontal / false / ui.DirAuto"
+++
`Spring` is adjusted with `.ForDIP()` automatically for crisp pixel-threshold settling across DIP animations. `ItemKey` is required for non-comparable `T`.
::

### `Breadcrumb[T]`

- Allocates a root `ui.Row` first (`RoleNavigation`, `Label` defaulting to `"Breadcrumb"`), renders each segment as `RoleLink`, marks the final item `Current: input.CurrentPage`, and wires earlier enabled items for click, :kbd[Enter] (**not** :kbd[Space]), and `AccessPress` invoking `OnNavigate(item, index)`.
- Emits optional separators between adjacent items via `RenderSeparator(c, index)`.

### `Toolbar`, `CurrentToolbar` & `RegisterToolbarItem`

- Allocates a horizontal (`ui.Row`) or vertical (`ui.Col`) root first with `RoleToolbar` and orientation ARIA state (`AccessHorizontal`, `AccessVertical`, or both for `focus.Both`).
- Provides `*ToolbarScope` to descendants through `ui.Provide` so reusable button components can call `nav.RegisterToolbarItem(c, btn)` (which is a safe no-op returning `btn` unchanged outside a `Toolbar`) or inspect `nav.CurrentToolbar(c)` without threading `tb` through every helper signature.
- **`tb.Item(h, disabled...)`:** Registers `h` for roving navigation. When `disabled` is omitted, an already-disabled node (`h.IsDisabled()`) remains disabled and is skipped by arrow navigation. Roving `TabIndex` assignments run inside an inner `ui.Scope` so arrowing through a toolbar never rebuilds the parent scope.
- **`tb.Separator(c)`:** Emits a `ui.Box` with `RoleSeparator` and the perpendicular orientation (`AccessVertical` in a horizontal toolbar, `AccessHorizontal` in a vertical toolbar).

## Exhaustive API Surface

```go [kit_nav.go]
package nav // import "ekesti.dev/etch/kit/nav"

// Enums & Constants
type TabActivationMode uint8
const (
	TabAutomatic TabActivationMode = iota
	TabManual
)

// Widget Functions & Toolbar Context Helpers
func Tabs[T any](c *ui.Ctx, active *ui.State[T], items []T, render func(c *ui.Ctx, api TabsAPI[T]), opts ...TabsOpts[T])
func Segmented[T any](c *ui.Ctx, active *ui.State[T], items []T, render func(c *ui.Ctx, parts SegmentedParts[T]), opts ...SegmentedOpts[T]) ui.Node
func Breadcrumb[T any](c *ui.Ctx, items []T, render func(c *ui.Ctx, h ui.Node, item T, st BreadcrumbItemState), opts ...BreadcrumbOpts[T]) ui.Node
func Toolbar(c *ui.Ctx, body func(tb *ToolbarScope), opts ...ToolbarOpts) ui.Node
func CurrentToolbar(c *ui.Ctx) *ToolbarScope
func RegisterToolbarItem(c *ui.Ctx, h ui.Node, disabled ...bool) ui.Node

// Tabs Types
type TabState struct {
	Selected, Focused, Disabled bool
	Index, Count                int
}

type TabPanelState struct {
	Shown, Entering, Exiting bool
	Progress                 ui.Channel
}

type TabsOpts[T any] struct {
	Orientation                focus.Orientation
	Activation                 TabActivationMode
	NoLoop                     bool
	Dir                        ui.Dir
	Disabled                   bool
	ItemDisabled               func(T) bool
	ItemLabel, ItemTestID      func(T) string
	ItemKey                    func(T) string
	KeepMounted                bool
	Transition                 ui.TransitionSpec
	Label, Description, TestID string
	OnChange                   func(T)
}

type TabsAPI[T any] struct { /* unexported */ }
func (a TabsAPI[T]) Active() T
func (a TabsAPI[T]) TabList(c *ui.Ctx, body func(renderTabItems func(func(c *ui.Ctx, h ui.Node, item T, st TabState)))) ui.Node
func (a TabsAPI[T]) Panel(c *ui.Ctx, item T, body func(c *ui.Ctx, h ui.Node, st TabPanelState))

// Segmented Types
type SegmentedItemState struct {
	Selected, Focused, FocusVisible, Disabled bool
	Index, Count                              int
}

type SegmentedOpts[T any] struct {
	Orientation                focus.Orientation
	NoLoop                     bool
	Dir                        ui.Dir
	Disabled                   bool
	ItemDisabled               func(T) bool
	ItemLabel, ItemTestID      func(T) string
	ItemKey                    func(T) string
	Label, Description, TestID string
	DescribedBy                []*ui.Ref
	Spring                     ui.SpringSpec
	OnChange                   func(T)
}

type SegmentedParts[T any] struct {
	Root                                           ui.Node
	IndicatorX, IndicatorY, IndicatorW, IndicatorH float32
	HasIndicator                                   bool
	Active                                         T
	// unexported fields
}
func (p SegmentedParts[T]) Indicator() ui.Node
func (p SegmentedParts[T]) RenderItems(itemRender func(c *ui.Ctx, h ui.Node, item T, st SegmentedItemState))

// Breadcrumb Types
type BreadcrumbItemState struct {
	Index, Count        int
	IsCurrent, Disabled bool
}

type BreadcrumbOpts[T any] struct {
	Label, Description, TestID string
	ItemLabel, ItemTestID      func(T) string
	ItemDisabled               func(T) bool
	OnNavigate                 func(item T, index int)
	RenderSeparator            func(c *ui.Ctx, index int)
}

// Toolbar Types
type ToolbarOpts struct {
	Orientation focus.Orientation
	NoLoop      bool
	Dir         ui.Dir
	Label       string
	TestID      string
}

type ToolbarScope struct { /* unexported */ }
func (tb *ToolbarScope) Item(h ui.Node, disabled ...bool) ui.Node
func (tb *ToolbarScope) Separator(c *ui.Ctx) ui.Node
```

## Invariants & Anti-Patterns

- **Always call `p.Indicator()` before `p.RenderItems(...)` in `Segmented`.** Because `Indicator()` inserts an absolute sibling into `p.Root` at call time, invoking it after `RenderItems` paints the opaque pill over the segment text.
- **Do not draw focus rings unconditionally on `st.Focused`.** Use `st.FocusVisible` on `Segmented` (or `ref.IsFocusVisible(c)` on `Tabs`/`Toolbar`) so mouse clicks stay visually quiet while keyboard Tab/Arrow navigation shows a crisp focus ring.
- **Do not manually track `TabIndex` inside `Toolbar`.** Let `tb.Item(h)` or `nav.RegisterToolbarItem(c, h)` manage roving `TabIndex` inside the toolbar's inner `ui.Scope`.
- **Provide `ItemKey` for non-comparable `T`** in `TabsOpts[T]` and `SegmentedOpts[T]` — otherwise the widget panics naming `ItemKey`.
- **Keep `Tabs` panel calls inside `Tabs`'s render callback.** `api.Panel` links each panel's ref back to the tab's `AddControls` relation and isolates panel rebuilds within the `Tabs` scope.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Verify quiet pointer click vs keyboard focus visibility: click a tab or segment with `tv.ClickTestID(...)` and assert `ref.IsFocusVisible(nil) == false`, then send `tv.Tab(false)` or `tv.PressKey(input.KeyRight, 0)` and assert `FocusVisible == true`.
  - Verify `PreserveFocus`: focus a `TextInput`, click a `.PreserveFocus()` segment or toolbar button, and assert `tv.FocusedNode().TestID` stays on the input while the active state updated.
  - Verify `Segmented` indicator spring settles with `tv.Settle(...)` and zero `DevWarning`s (`tv.AssertNoDevWarnings()`).
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'focus' 'tree' 'warnings'` to verify `RoleTabList`/`Controls` links and toolbar roving `TabIndex` values (`0` on exactly one enabled item, `-1` on siblings).

Related: [Navigation Guide](/guides/kit/nav) · [`kit/focus`](/reference/kit/focus) · [Core Input, Focus & Access](/reference/core/input-focus-and-access) · [Motion Presence & FLIP](/reference/motion/presence-and-flip).
