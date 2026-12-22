+++
title = "kit/overlay Reference"
nav_title = "kit/overlay"
description = "Exhaustive API reference for ekesti.dev/etch/kit/overlay: Dialog, AlertDialog, Sheet, Popover/AttachPopover, HoverCard/AttachHoverCard, Tooltip/TooltipGroup, Menu/ContextMenu/MenuBar/OS Flyout, Toaster/ToastStore, OnOpenChange, AnchorEnd, and Presence exit transitions."
+++

# `kit/overlay`

`import "ekesti.dev/etch/kit/overlay"` · :badge[L3]{variant="accent"} :badge[Headless]{variant="tip"} :badge[WAI-ARIA]{variant="info"} :badge[UI thread only]{variant="warning"}

Headless transient surfaces built on [`Node.Portal`](/reference/core/overlays), [`c.OpenFlyout`](/reference/core/overlays), and [`ui.Presence`](/reference/motion/presence-and-flip): dialogs, alert dialogs, edge sheets, popovers, interactive hover cards, tooltips with shared warmup groups, full menus/context menus/menu bars (in-window portals or OS-backed flyout windows), and stacked toasts. `ToastStore` methods (`Push`, `Update`, `Dismiss`, `DismissAll`, `Pause`, `Step`, `Len`) are :badge[Goroutine-safe]{variant="tip"}.

## When to Choose Each Overlay

| Need | Widget | Host Surface | Modal / Focus Trap | Dismiss Behavior |
| :--- | :--- | :--- | :---: | :--- |
| Centered blocking modal or form dialog | `Dialog` | `Node.Portal` | Modal + FocusTrap (unless `NonModal`/`NoFocusTrap`) | Backdrop click, :kbd[Esc], `Close()`, `Dismiss(r)` |
| Destructive confirmation requiring explicit choice | `AlertDialog` | `Node.Portal` | Modal + FocusTrap (`RoleAlertDialog`) | :kbd[Esc] / explicit action (**not** outside click) |
| Edge-docked inspector or drawer (`Right`/`Left`/`Top`/`Bottom`) | `Sheet` | `Node.Portal` | Modal + FocusTrap (same `DialogOpts`) | Backdrop click, :kbd[Esc], `Close()`, `Dismiss(r)` |
| Click-triggered anchored panel / inline form | `Popover` / `AttachPopover` | `Node.Portal` | Non-modal default (`Modal`/`FocusTrap` opt-in) | Outside click, trigger toggle, :kbd[Esc] |
| Hover-triggered interactive card (links/buttons inside) | `HoverCard` / `AttachHoverCard` | `Node.Portal` | Non-modal, interactive (not `PassThrough`) | Leave both trigger & card (`CloseDelay`), :kbd[Esc] |
| Non-interactive hover/focus hint | `Tooltip` / `AttachTooltip` | `Node.Portal` (`ZOrder: 20000`, `ModalExempt`, `PassThrough`) | None (`DescribedBy`) | Leave / blur / :kbd[Esc] (`Interactive: true` optional) |
| Action/checkbox/radio/submenu/palette dropdown | `Menu` / `AttachMenu` | `Node.Portal` or OS `ui.Flyout` (`Flyout: true`) or `OnNativeOpen` | Portal dismiss / OS flyout | Selection (`MenuCloseMode`), outside click, :kbd[Esc] |
| Right-click / :kbd[Ctrl]+Click / :kbd[⇧]:kbd[F10] menu | `ContextMenu` / `AttachContextMenu` / `PopupContextMenu` | `Node.Portal`, OS `ui.Flyout`, or `OnNativeOpen` | Portal dismiss / OS flyout | Selection, outside click, :kbd[Esc] |
| Horizontal top menu bar with hover-switch | `MenuBar` | `Node.Portal` or OS `ui.Flyout` | Roving `RoleMenuBar` | Selection, outside click, :kbd[Esc] |
| Auto-expiring stacked notifications | `Toaster` + `ToastStore` | `Node.Portal` (`ZOrder: 10000`, `ModalExempt`, `PassThrough`) | None (`RoleStatus` / `RoleAlert`) | Single-deadline `WakeAfter` timer, :kbd[Esc], `Dismiss()` |

## Shared Lifecycle Contracts

### `OverlayState` & `Presence` Exit Transitions

Every overlay in `kit/overlay` wraps visibility in `ui.Presence(c, shown, ui.PresenceTransition(spec), ...)` and passes `OverlayState` to its renderer:

- `Open`: logical open state (`false` during exit).
- `Entering` / `Exiting`: live transition phases (`Progress` is an L1 `ui.Channel` in `[0..1]` — bind opacity/scale/translate with `.Bind()` or `ui.Mix` for zero L2 rebuilds).
- **Exit race protection:** While `Exiting == true`, Etch sets `nodeFlagExiting` and menus/dialogs deactivate interactive handlers (`active := shown && !st.Exiting`), preventing late pointer clicks or focus jumps from re-entering a closing overlay before L1 settle unmounts the subtree.
- `InFlyout` / `HasMaterial`: true when a menu is hosted inside an OS-backed `ui.Flyout` window and when native translucent vibrancy is active — skip opaque `.Bg(...)` when `HasMaterial` is true and skip software `.Shadow(...)` when `InFlyout` is true (the OS draws native chrome/shadow).

### `OnOpenChange`, `OnBeforeDismiss` & `OnDismiss`

- **`OnBeforeDismiss(reason) bool`:** Consulted synchronously before closing (`DismissEscape`, `DismissOutside`, `DismissProgrammatic`, `DismissSelection`, `DismissBlur`); returning `false` vetoes the dismissal and keeps the overlay open. On menus, a vetoed selection still runs the item's `OnSelect`.
- **`OnOpenChange(bool)`** (`PopoverOpts`, `HoverCardOpts`, `MenuOpts`, `ContextMenuOpts`; `OnOpenChange(activeIndex int)` on `MenuBarOpts`): Fires synchronously on every open-state transition (trigger click/keyboard/AT, dismiss, or becoming `Disabled: true`) before the next parent rebuild so external non-`State` flags stay in sync.
- **`OnDismiss(reason)`:** Fires after dismissal commits with the exact `ui.DismissReason` / `focus.DismissReason`.

### `AnchorOpts`, `AnchorEnd` & RTL Flipping

| Overlay | Default `ui.AnchorOpts` |
| :--- | :--- |
| `Popover` / `HoverCard` / `Menu` | `Side: AnchorBottom, Align: AnchorStart, Offset: 4, Margin: 8` |
| `MenuBar` dropdowns | `Side: AnchorBottom, Align: AnchorStart, Margin: 8` |
| `Menu` submenus | `Side: SubmenuSide (default AnchorRight), Align: AnchorStart, Offset: 2, Margin: 8` |
| `Tooltip` | `Side: AnchorBottom, Align: AnchorCenter, Offset: 6, Margin: 6` |

- **`ui.AnchorEnd`:** Aligns the overlay's trailing edge flush with the trigger's trailing edge (e.g. `AnchorBottom` + `AnchorEnd` positions `X = trigger.X + trigger.W - overlay.W`), useful for right-edge toolbar buttons and account menus.
- **RTL flyout mirroring (`flyoutPlacementFromAnchor`):** For top/bottom-anchored OS flyout menus under RTL (`c.Env().RightToLeft`), `AnchorStart` and `AnchorEnd` flip automatically (`AnchorStart <-> AnchorEnd`), and context-menu flyouts switch from `AnchorStart` to `AnchorEnd`.

## Widget Mechanics & Key Options

### `Dialog`, `AlertDialog` & `Sheet`

- **`Dialog`**: Centered `RoleDialog` modal with full-viewport backdrop portal (`d.Backdrop` is already mounted — style directly; put dialog children inside `d.Panel.Body(...)`).
- **`AlertDialog`**: Sets `Alert: true` (`RoleAlertDialog`) and `NoDismissOnOutside: true` by default.
- **`Sheet`**: Docks to `SheetRight`, `SheetLeft`, `SheetTop`, or `SheetBottom`.
- **1-frame focus-restore `hold`:** Even with a zero-duration `Transition`, closing a modal dialog enters a 1-frame invisible, untrapped `hold` so Etch's focus trap reliably restores focus to `ReturnFocus` or the prior focused element — **only when focus is still inside the dialog** (so dismissing a `NonModal` dialog by clicking another control never steals focus back).
- **`DialogParts.Dismiss(reason)` vs `Close()`:** `Close()` dismisses with `DismissProgrammatic`; `Dismiss(r)` lets callers trigger dismissal with a specific `ui.DismissReason` (both consult `OnBeforeDismiss`).

::param-field
+++
name = "DialogOpts.InitialFocus / ReturnFocus"
type = "*ui.Ref"
lang = "go"
+++
Explicit open and close focus targets. You can also call `d.SetInitialFocus(ref)` inside `render` when the target ref is scoped inside the dialog.
::

### `Popover` & `AttachPopover`

- `Popover` builds a trigger handle and anchored portal; `AttachPopover(c, el, open, renderContent, opts...)` attaches toggle/keyboard/AT trigger behavior to an existing `ui.Node` in the same build pass, **preserving and merging** existing `Access` fields (e.g. `Role`, `Label`, `TestID`, `States`, `OnAction` from `control.Button`).
- **Outside-click trigger suppression:** Clicking the trigger while the popover is open suppresses the immediately following `OnClick` so the popover closes cleanly instead of closing on pointer-down and immediately reopening on click.
- `HasPopup` defaults to `input.PopupDialog` and automatically selects the matching content ARIA role (`RoleMenu`, `RoleList`, `RoleTree`, `RoleGrid`, `RoleDialog`, `RolePopup`).

### `HoverCard` & `AttachHoverCard`

- Interactive, non-modal-exempt hover card (not `PassThrough` — links and buttons inside are clickable).
- Defaults: `OpenDelay: 300ms`, `CloseDelay: 200ms` (pass `HasOpenDelay: true` / `HasCloseDelay: true` to explicitly set `0`). Moving the pointer between trigger and card cancels pending dismissal.
- `AttachHoverCard` keys hook slots and the portal scope by `el.Key()` so conditional attachment never shifts sibling hook slots.

### `Tooltip`, `AttachTooltip`, `TooltipGroup` & `ProvideTooltipGroup`

- Renders into a pass-through, `ModalExempt: true` portal at default `ZOrder: 20000` with `RoleTooltip` and `DescribedBy` linkage on the trigger.
- Uses virtual-clock timing (`400ms` open delay, `0ms` close delay, `300ms` `SkipDelay` warmup when nested inside `ProvideTooltipGroup` or passed via `TooltipOpts.Group`). Opens immediately on keyboard focus.
- Set `Interactive: true` (+ `BridgeGrace`) to let pointers enter the tooltip without dismissing. Pass `HasOpenDelay: true` / `HasCloseDelay: true` to pass explicit `0` (including overriding a group's `CloseDelay`).

### `Menu`, `AttachMenu`, `ContextMenu`, `AttachContextMenu`, `PopupContextMenu`, `MenuBar` & `EditMenuItems`

- **7 `MenuItemKind` entries:** `MenuAction`, `MenuCheckbox`, `MenuRadio`, `MenuSeparator`, `MenuGroup`, `MenuSubmenu`, and **`MenuPalette`** (horizontal swatch row navigated with :kbd[←]/:kbd[→], initialized to the checked swatch, skipping disabled children; `MenuRenderItemState.PaletteIndex` reports active swatch and `SelectSwatch(idx)` commits a swatch click).
- **Safe-triangle submenu intent:** `submenuCloseDelay = 220ms` when hovering a sibling item; `submenuSafeTriangleDelay = 600ms` when moving diagonally toward an open submenu.
- **Lazy items & native OS popup delegation:** Set `ItemsFunc func() []MenuItem` (`MenuOpts`, `ContextMenuOpts`, `MenuBarSection`) to allocate menu items only while open. Set `OnNativeOpen` to delegate to `c.PopupMenu` (return `true` if handled natively, `false` to fall back to the drawn menu).
- **OS-backed `Flyout: true`:** Hosts root and nested submenus in native OS child windows via `c.OpenFlyout` (`Focusable: true`, `Shadow: true`, `FlyoutMaterial`, `FlyoutRadius`, `FlyoutFadeIn`, `FlyoutSubmenuPad`). When switching across sibling submenus on the same side with `CanSetAnchor() == true`, `Menu` reuses the open submenu flyout window in place—closing only deeper levels, invalidating, and re-anchoring atomically via `SetAnchor` (`fitAndPlaceFlyout`) instead of tearing down and recreating the OS window and GPU surface (falling back to close + reopen when `CanSetAnchor()` is `false`, e.g. Wayland `xdg_popup` < v3). Automatically falls back to `Node.Portal` if `c.OpenFlyout` returns `nil` (e.g. headless `uitest` without `tv.EnableFlyouts()`).
- **`MenuBar`:** Horizontal `RoleMenuBar` with roving :kbd[←]/:kbd[→] navigation and hover-switching across sections while any dropdown is open (using quiet pointer focus transfer).
- **`EditMenuItems(enabled, run)`:** Returns standard `"Cut"`, `"Copy"`, `"Paste"`, `"Select All"` items populated with platform display `Shortcut`, structured `ShortcutKey`/`ShortcutMods`, and canonical `sys/menu` `Accelerator` (formatted via `MenuItem.NativeAccelerator()`).

::param-field
+++
name = "MenuOpts.CloseOnSelect / CtrlClick"
type = "MenuCloseMode / CtrlClickMode"
lang = "go"
default = "MenuCloseDefault / CtrlClickAuto"
+++
`MenuCloseDefault` closes on `MenuAction` and stays open on `MenuCheckbox`/`MenuRadio`; `MenuCloseAlways` closes on every selectable item; `MenuCloseNever` stays open. `CtrlClickAuto` enables :kbd[Ctrl]+primary-click on macOS (`darwin`) and disables it on Windows/Linux.
::

### `Toaster` & `ToastStore`

- Thread-safe `ToastStore` (`NewToastStore` / `UseToastStore`): `Push` defaults `Duration == 0` to `4s` (`Duration < 0` = persistent until updated/dismissed); `Update(id, spec)` replaces spec, restarts countdown, and re-announces when title/description changed.
- **Zero-polling deadline scheduling:** `Toaster` computes the earliest remaining expiry across non-paused toasts and schedules a single `c.WakeAfter` deadline (zero 60 Hz polling wakeups).
- Defaults: `MaxVisible: 5`, `ZOrder: 10000`, `ModalExempt: true` (disable via `NoModalExempt: true`), pause on hover/focus enabled (`NoPauseOnHover`/`NoPauseOnFocus` opt out), `Position: ToastBottomRight`, `Margin: EdgeAll(16)`, `Gap: 8`, `Label: "Notifications"`.
- **Severity -> ARIA:** `ToastInfo` and `ToastSuccess` emit `RoleStatus` + `c.Announce`; `ToastWarning` and `ToastError` emit `RoleAlert` + `c.Alert`.

## Exhaustive API Surface

```go [kit_overlay.go]
package overlay // import "ekesti.dev/etch/kit/overlay"

// Environment Key & Provider
var TooltipGroup = ui.NewEnvKey[*focus.HoverDelayGroup](nil)
func ProvideTooltipGroup(c *ui.Ctx, opts focus.HoverDelayOpts, body func())

// Enums & Constants
type SheetSide uint8
const (
	SheetRight SheetSide = iota
	SheetLeft
	SheetTop
	SheetBottom
)

type CtrlClickMode uint8
const (
	CtrlClickAuto CtrlClickMode = iota
	CtrlClickEnable
	CtrlClickDisable
)

type MenuCloseMode uint8
const (
	MenuCloseDefault MenuCloseMode = iota
	MenuCloseAlways
	MenuCloseNever
)

type MenuItemKind uint8
const (
	MenuAction MenuItemKind = iota
	MenuCheckbox
	MenuRadio
	MenuSeparator
	MenuGroup
	MenuSubmenu
	MenuPalette
)

type ToastSeverity uint8
const (
	ToastInfo ToastSeverity = iota
	ToastSuccess
	ToastWarning
	ToastError
)

type ToastPosition uint8
const (
	ToastBottomRight ToastPosition = iota
	ToastBottomLeft
	ToastTopRight
	ToastTopLeft
	ToastTopCenter
	ToastBottomCenter
)

// Widget Functions
func Dialog(c *ui.Ctx, open *ui.State[bool], render func(c *ui.Ctx, d DialogParts), opts ...DialogOpts)
func AlertDialog(c *ui.Ctx, open *ui.State[bool], render func(c *ui.Ctx, d DialogParts), opts ...DialogOpts)
func Sheet(c *ui.Ctx, open *ui.State[bool], side SheetSide, render func(c *ui.Ctx, d DialogParts), opts ...DialogOpts)
func Popover(c *ui.Ctx, open *ui.State[bool], renderTrigger func(c *ui.Ctx, h ui.Node, open bool), renderContent func(c *ui.Ctx, p PopoverContent), opts ...PopoverOpts) ui.Node
func AttachPopover(c *ui.Ctx, el ui.Node, open *ui.State[bool], renderContent func(c *ui.Ctx, p PopoverContent), opts ...PopoverOpts) ui.Node
func HoverCard(c *ui.Ctx, renderTrigger func(c *ui.Ctx, h ui.Node, open bool), renderContent func(c *ui.Ctx, hc HoverCardContent), opts ...HoverCardOpts) ui.Node
func AttachHoverCard(c *ui.Ctx, el ui.Node, renderContent func(c *ui.Ctx, hc HoverCardContent), opts ...HoverCardOpts) ui.Node
func Tooltip(c *ui.Ctx, renderTrigger func(c *ui.Ctx, h ui.Node), renderTip func(c *ui.Ctx, h ui.Node, st OverlayState), opts ...TooltipOpts) ui.Node
func AttachTooltip(c *ui.Ctx, el ui.Node, renderTip func(c *ui.Ctx, h ui.Node, st OverlayState), opts ...TooltipOpts) ui.Node
func Menu(c *ui.Ctx, open *ui.State[bool], items []MenuItem, renderTrigger func(c *ui.Ctx, h ui.Node, open bool), renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState), opts ...MenuOpts) ui.Node
func AttachMenu(c *ui.Ctx, el ui.Node, open *ui.State[bool], items []MenuItem, renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState), opts ...MenuOpts) ui.Node
func ContextMenu(c *ui.Ctx, items []MenuItem, renderTarget func(c *ui.Ctx, h ui.Node), renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState), opts ...ContextMenuOpts) ui.Node
func AttachContextMenu(c *ui.Ctx, el ui.Node, items []MenuItem, renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState), opts ...ContextMenuOpts) ui.Node
func PopupContextMenu(c *ui.Ctx, opts PopupContextMenuOpts)
func MenuBar(c *ui.Ctx, sections []MenuBarSection, renderTrigger func(c *ui.Ctx, p MenuBarTriggerParts), renderItem func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState), opts ...MenuBarOpts) ui.Node
func EditMenuItems(enabled func(cmd string) bool, run func(cmd string)) []MenuItem
func Toaster(c *ui.Ctx, store *ToastStore, renderToast func(c *ui.Ctx, p ToastParts), opts ...ToasterOpts)

// Shared Lifecycle State
type OverlayState struct {
	Open, Entering, Exiting bool
	Progress                ui.Channel
	InFlyout, HasMaterial   bool
}

// Dialog / AlertDialog / Sheet Types
type DialogParts struct {
	Backdrop, Panel ui.Node
	State           OverlayState
	Close           func()
	Dismiss         func(ui.DismissReason)
	SetInitialFocus func(*ui.Ref)
}

type DialogOpts struct {
	Label, Description, TestID         string
	Alert, NonModal                    bool
	NoDismissOnOutside                 bool
	NoDismissOnEscape, NoFocusTrap     bool
	InitialFocus, ReturnFocus          *ui.Ref
	ZOrder                             int32
	Transition                         ui.TransitionSpec
	OnBeforeDismiss                    func(ui.DismissReason) bool
	OnDismiss                          func(ui.DismissReason)
}

// Popover, HoverCard & Tooltip Types
type PopoverContent struct {
	Handle     ui.Node
	State      OverlayState
	TriggerKey ui.NodeKey
	Close      func()
}

type PopoverOpts struct {
	Anchor                         ui.AnchorOpts
	ZOrder                         int32
	Modal, Disabled                bool
	NoDismissOnOutside             bool
	NoDismissOnEscape, FocusTrap   bool
	HasPopup                       input.AccessPopup
	Label, Description, TestID     string
	Transition                     ui.TransitionSpec
	OnOpenChange                   func(bool)
	OnBeforeDismiss                func(ui.DismissReason) bool
	OnDismiss                      func(ui.DismissReason)
}

type HoverCardContent struct {
	Handle     ui.Node
	State      OverlayState
	TriggerKey ui.NodeKey
	Close      func()
}

type HoverCardOpts struct {
	OpenDelay, CloseDelay          time.Duration
	HasOpenDelay, HasCloseDelay    bool
	OpenOnFocus, NoDismissOnEscape bool
	ZOrder                         int32
	Anchor                         ui.AnchorOpts
	Disabled                       bool
	Label, Description, TestID     string
	Transition                     ui.TransitionSpec
	OnOpenChange                   func(bool)
}

type TooltipOpts struct {
	Group                       *focus.HoverDelayGroup
	OpenDelay, CloseDelay       time.Duration
	HasOpenDelay, HasCloseDelay bool
	Interactive                 bool
	BridgeGrace                 time.Duration
	ZOrder                      int32
	Anchor                      ui.AnchorOpts
	Disabled                    bool
	Label, Description, TestID  string
	Transition                  ui.TransitionSpec
}

// Menu, ContextMenu & MenuBar Types
type MenuItem struct {
	ID            string
	Kind          MenuItemKind
	Label         string
	Shortcut      string
	ShortcutKey   input.Key
	ShortcutMods  input.Modifiers
	Accelerator   string
	Disabled      bool
	Checked       bool
	Swatch        ui.Color
	GroupLabel    string
	Children      []MenuItem
	Data          any
	OnSelect      func()
	OnSelectEvent func(*ui.InputEvent)
}
func (it MenuItem) NativeAccelerator() string

type MenuRenderItemState struct {
	Highlighted, Focused, Disabled bool
	Checked, SubmenuOpen           bool
	PaletteIndex                   int
	SelectSwatch                   func(swatchIndex int)
	Index, Count                   int
}

type MenuOpts struct {
	Anchor                         ui.AnchorOpts
	ZOrder                         int32
	Disabled                       bool
	CloseOnSelect                  MenuCloseMode
	NoLoop                         bool
	SubmenuSide                    ui.AnchorSide
	TypeaheadReset                 time.Duration
	Label, Description, TestID     string
	Transition                     ui.TransitionSpec
	Flyout, FlyoutMaterial         bool
	FlyoutRadius                   float32
	FlyoutFadeIn                   bool
	FlyoutSubmenuPad               float32
	ItemsFunc                      func() []MenuItem
	OnNativeOpen                   func(anchor geom.RectF) bool
	RenderContainer                func(c *ui.Ctx, h ui.Node, st OverlayState)
	OnSelect                       func(MenuItem)
	OnOpenChange                   func(bool)
	OnBeforeDismiss                func(focus.DismissReason) bool
	OnDismiss                      func(focus.DismissReason)
}

type ContextMenuOpts struct {
	Open                           *ui.State[bool]
	NonFocusable, Disabled         bool
	ZOrder                         int32
	CloseOnSelect                  MenuCloseMode
	NoLoop                         bool
	SubmenuSide                    ui.AnchorSide
	TypeaheadReset                 time.Duration
	Label, Description, TestID     string
	CtrlClick                      CtrlClickMode
	Transition                     ui.TransitionSpec
	Flyout, FlyoutMaterial         bool
	FlyoutRadius                   float32
	FlyoutFadeIn                   bool
	FlyoutSubmenuPad               float32
	ItemsFunc                      func() []MenuItem
	RenderContainer                func(c *ui.Ctx, h ui.Node, st OverlayState)
	OnNativeOpen                   func(x, y float32) bool
	OnSelect                       func(MenuItem)
	OnOpenChange                   func(bool)
	OnBeforeDismiss                func(focus.DismissReason) bool
	OnDismiss                      func(focus.DismissReason)
}

type PopupContextMenuOpts struct {
	ContextMenuOpts
	X, Y         float32
	Target       *ui.Ref
	TargetBounds geom.RectF
	Items        []MenuItem
	RenderItem   func(c *ui.Ctx, h ui.Node, item MenuItem, st MenuRenderItemState)
}

type MenuBarSection struct {
	ID, Label string
	Disabled  bool
	Items     []MenuItem
	ItemsFunc func() []MenuItem
}

type MenuBarTriggerParts struct {
	Handle  ui.Node
	Section MenuBarSection
	Index   int
	Open    bool
}

type MenuBarOpts struct {
	ZOrder                         int32
	CloseOnSelect                  MenuCloseMode
	NoLoop                         bool
	SubmenuSide                    ui.AnchorSide
	TypeaheadReset                 time.Duration
	Label, Description, TestID     string
	Transition                     ui.TransitionSpec
	Flyout, FlyoutMaterial         bool
	FlyoutRadius                   float32
	FlyoutFadeIn                   bool
	FlyoutSubmenuPad               float32
	RenderContainer                func(c *ui.Ctx, h ui.Node, st OverlayState)
	OnSelect                       func(section MenuBarSection, item MenuItem)
	OnOpenChange                   func(activeIndex int)
}

// Toast Types & Thread-Safe ToastStore
type ToastSpec struct {
	Title, Description string
	Severity           ToastSeverity
	Duration           time.Duration // 0 -> 4s; <0 -> persistent
	Data               any
	NonDismissible     bool
	OnDismiss          func()
}

type ToastItem struct {
	ID      uint64
	Spec    ToastSpec
	Elapsed time.Duration
	Paused  bool
}

type ToastParts struct {
	Handle  ui.Node
	Item    ToastItem
	State   OverlayState
	Dismiss func()
}

type ToasterOpts struct {
	MaxVisible                     int
	ZOrder                         int32
	NoModalExempt                  bool
	NoPauseOnHover, NoPauseOnFocus bool
	Position                       ToastPosition
	Margin                         ui.Edge
	Gap                            float32
	Label, TestID                  string
	Transition                     ui.TransitionSpec
}

type ToastStore struct { /* thread-safe reactive queue */ }
func NewToastStore() *ToastStore
func UseToastStore(c *ui.Ctx) *ToastStore
func (s *ToastStore) Push(spec ToastSpec) uint64
func (s *ToastStore) Update(id uint64, spec ToastSpec) bool
func (s *ToastStore) Dismiss(id uint64)
func (s *ToastStore) DismissAll()
func (s *ToastStore) Pause(id uint64, paused bool)
func (s *ToastStore) Step(dt time.Duration)
func (s *ToastStore) Items(c *ui.Ctx) []ToastItem
func (s *ToastStore) Len() int
```

## Invariants & Anti-Patterns

- **Never paint an opaque `.Bg(...)` when `st.HasMaterial` is true, or double-shadow when `st.InFlyout` is true.** Inside `MenuOpts.RenderContainer`, guard `.Bg(...)` with `if !st.HasMaterial` and `.Shadow(...)` with `if !st.InFlyout` so native macOS/Windows vibrancy and window shadows show cleanly.
- **Do not assume `c.OpenFlyout` succeeds in headless `uitest`.** `c.OpenFlyout` returns `nil` in headless `TestRoot` unless `tv.EnableFlyouts()` is called; `Menu`/`ContextMenu`/`MenuBar` fall back cleanly to `Node.Portal` automatically.
- **Pass `HasOpenDelay: true` / `HasCloseDelay: true` when you want `0ms` delay.** A zero `OpenDelay` without `HasOpenDelay: true` falls back to defaults (`300ms` on `HoverCard`, `400ms` or group delay on `Tooltip`).
- **Always call `Attach*` in the same build pass that created `el`.** Attaching to a stale handle across builds breaks listener binding and `Access` merging.
- **Use `Handle` (not `Node`) on `PopoverContent`, `HoverCardContent`, `ToastParts`, and `MenuBarTriggerParts`.**
- **Prefer `ItemsFunc` for large dynamic menus.** Computing `[]MenuItem` inside `ItemsFunc` avoids allocating menu item slices on every closed frame.

## Debugging & Verification Hooks

- **`uitest` ([`/reference/tooling/uitest`](/reference/tooling/uitest)):**
  - Enable native flyout simulation with `tv.EnableFlyouts()` to test `Flyout: true` menus via `MockFlyoutHost`.
  - Advance virtual time with `tv.StepFrame(...)` / `tv.Advance(...)` to test `Tooltip`/`HoverCard` delays, `HoverDelayGroup` warmup, `Toaster` auto-dismissal (verify `tv.IdleStatus()` reports zero active tracks when idle), and `Presence` exit unmounting.
  - Test instant `Dialog` focus restoration by pressing `input.KeyEscape`, stepping 1 frame for the `hold` frame to clear, and verifying `tv.FocusedNode()` returned to the trigger.
- **`etch ctl` ([`/reference/tooling/ctl`](/reference/tooling/ctl)):** Run `go tool etch ctl --json chain 'tree' 'focus' 'audit idle' 'warnings'` to inspect active portals, `ZOrder` stacking, modal trap state, and confirm exiting overlays settle to 0 motion tracks.

Related: [Overlays & Focus Guide](/guides/kit/overlays-and-focus) · [Core Overlays (Flyouts & Portals)](/reference/core/overlays) · [`kit/focus`](/reference/kit/focus) · [Motion Presence & FLIP](/reference/motion/presence-and-flip).
