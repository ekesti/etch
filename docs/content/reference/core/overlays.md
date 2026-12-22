+++
title = "Overlays: Flyouts and Portals Reference"
nav_title = "Overlays"
description = "Complete API reference for OS-backed flyouts (etch.NewFlyout, FlyoutOptions, c.OpenFlyout, ui.FlyoutSpec, *ui.Flyout) and in-window portals (Node.Portal, PortalOpts, DismissReason, AnchorOpts, and z-order bands)."
+++

# Overlays: Flyouts and Portals Reference

`import "ekesti.dev/etch"` :badge[Main-Thread Marshaled]{variant="tip"} · `import "ekesti.dev/etch/ui"` :badge[L2]{variant="info"}

Two overlay architectures: OS-backed frameless child flyout windows (`etch.NewFlyout`, `c.OpenFlyout`) that escape parent window edges, and in-window retained portals (`Node.Portal`) that break out of scroll/clip containers inside a single `ui.Root`. For standard dialogs, sheets, popovers, menus, tooltips, and toasts built on top of these primitives, see [Kit Overlay Reference](/reference/kit/overlay). For conceptual recipes, see [Flyouts and Portals Guide](/guides/core/flyouts-and-portals).

## When to Choose Flyout vs. Portal

| Criterion | `c.OpenFlyout` (`ui.FlyoutSpec`) | `etch.NewFlyout` (`etch.FlyoutOptions`) | `Node.Portal` (`ui.PortalOpts`) |
| :--- | :--- | :--- | :--- |
| **Escapes parent window bounds?** | **Yes** (`WorkArea`-clamped) | **Yes** (`WorkArea`-clamped) | **No** (viewport-clamped) |
| **System tray popover (`TrayAnchor`)?** | No (parent window/flyout only) | **Yes** (`Tray: tray.Anchor()`) | No |
| **Native OS shadow & macOS `NSPopover` arrow?** | **Yes** (`Shadow`, `Popover`, `Material`) | **Yes** (`Shadow`, `Popover`, `Vibrancy`) | No (style via `ui.Shadow` / `Material`) |
| **Shares `ui.Root` GPU/text & `Provide`?** | **Yes** (child `ui.Root` auto-shares text, GPU & `Provide`; `FitContent: true`) | Separate `ui.Root` (manual wiring) | **Yes** (same `ui.Root`, single layout/paint pass) |
| **Zero-latency L1 animations & headless `uitest`?** | Requires `tv.EnableFlyouts()` (`MockFlyoutHost`) | OS window boundary | **Yes** (instant mount, `Presence`, direct hit-test) |
| **Best for** | Context menus, select dropdowns, cascading submenus, hover cards escaping toolbars | Menu-bar / system-tray popovers managed outside a `ui.Root` | Modal dialogs, sheets, drawers, command palettes, toasts, in-window tooltips |

### Flyout vs. Portal & Z-Order Contract

```lineform
@title "Flyout vs Portal & Z-Order Contract"

row gap=1.8 align=stretch {
  portals: group "In-Window Portals" badge="VIEWPORT" {
    col gap=0.8 align=stretch {
      drag: box "Drag · 1,000,000" sub="PassThroughSubtree" fill=dots
      tip: box "Tooltip · 20,000" sub="ModalExempt" fill=hatch
      toast: box "Toaster · 10,000" sub="ModalExempt" fill=hatch
      modal: box "Modal Portal" sub="ModalScope + Trap" accent
      auto: box "Portal · 1000+seq" sub="AnchorRef / Inset"
      base: box "App Root · Z=0" sub="flow & scroll clips" fill=solid
    }
  }
  flyouts: group "OS Flyout Window" badge="WORKAREA" {
    col gap=1.1 align=stretch {
      anchor: box "Anchor or Tray" sub="Parent / TrayAnchor" fill=solid
      place: box "WorkArea Fallback" sub="Place·Flip·Slide·Shrink" accent
      fit: box "FitContent & Chrome" sub="fitBeforeShow · Popover"
      child: box "Child ui.Root" sub="Shared Text·GPU·Env" fill=dots
    }
  }
}

portals.base#e -> flyouts.anchor#w "OpenFlyout" style=signal accent
flyouts.anchor#s -> flyouts.place#n -> flyouts.fit#n -> flyouts.child#n style=signal
portals.drag#s -- portals.tip#n -- portals.toast#n -- portals.modal#n -- portals.auto#n -- portals.base#n style=dashed
```

## Part 1: OS-Backed Flyouts (`etch.NewFlyout` & `c.OpenFlyout`)

### Shared Anchor Enums & `etch.NewFlyout`

```go [etch_flyout.go]
type AnchorSide uint8
const (
	AnchorBottom AnchorSide = iota // Default
	AnchorTop
	AnchorLeft
	AnchorRight
)

type AnchorAlign uint8
const (
	AnchorStart AnchorAlign = iota // Default
	AnchorCenter
	AnchorEnd
)

type TrayAnchor struct { /* unexported; returned by sys/shell.(*Tray).Anchor() */ }

func NewFlyout(opts FlyoutOptions) (*Window, error) // Returns *Window with IsFlyout() == true
```

`etch.NewFlyout` creates a frameless, transparent, non-resizable, non-minimizable, non-maximizable, non-fullscreenable, `SkipTaskbar: true` `*etch.Window`. **Exactly one** of `Parent` or `Tray` must be non-nil (passing neither or both returns an error).

### Complete `etch.FlyoutOptions` Fields (23 Fields)

::param-field
+++
name = "Parent / Tray"
type = "*etch.Window / *etch.TrayAnchor"
required = true
lang = "go"
+++
Specify **exactly one**. `Parent` owns the flyout (ordered above `Parent`, follows move/resize, closes with it). `Tray` anchors to a system tray icon (`shell.Tray.Anchor()`).
::

::param-field
+++
name = "Anchor / Side / Align / Gap"
type = "etch.Rectangle / AnchorSide / AnchorAlign / int"
default = "Rectangle{} / AnchorBottom / AnchorStart / 0"
lang = "go"
+++
`Anchor` is in **content-area DIPs** relative to `Parent` (such as `Ref.Bounds()` or a zero-size point rect). `Gap` adds DIP spacing along `Side`.
::

::param-field
+++
name = "Width / Height"
type = "int / int"
default = "200 / 200"
lang = "go"
+++
Initial flyout size in DIPs when `FitContent` is `false`.
::

::param-field
+++
name = "FitContent / MinWidth / MinHeight / MaxWidth / MaxHeight"
type = "bool / int / int / int / int"
default = "false / 0 / 0 / 0 / 0"
lang = "go"
+++
`FitContent: true` auto-sizes the flyout to its `ui.Root` content (measuring max-content width within `[MinWidth, MaxWidth]` and height within `[MinHeight, MaxHeight]`, further clamped by `WorkArea`; `Absolute()` children do not inflate size). `Window.Show()` / `ShowInactive()` synchronously runs `fitBeforeShow` so hidden flyouts open at exact content size on frame 1; live content changes differing by `> 0.25 DIP` trigger `setFlyoutSize` + re-placement.
::

::param-field
+++
name = "Focusable / Hidden"
type = "bool / bool"
default = "false / false"
lang = "go"
+++
`Focusable: true` takes keyboard focus on show and auto-closes on outside press, focus loss, or app deactivation (menus, select lists, popovers). `Focusable: false` never steals focus and stays open until explicitly closed (tooltips, hover cards, autocomplete). Unhandled :kbd[Escape] closes both modes. `Hidden: true` creates without showing.
::

::param-field
+++
name = "Shadow / Popover / Vibrancy / CornerRadius / FadeIn"
type = "bool / bool / etch.Vibrancy / int / bool"
default = 'false / false / VibrancyNone / 0 / false'
lang = "go"
+++
Native chrome options. `Shadow` enables system shadow (macOS hairline outline + shape-following shadow; Windows 11 menu corners + outline). `Popover` renders a native macOS `NSPopover` with material, shadow, arrow, open/close animation, and popover keyboard dismissal (`Focusable` or not; ignores `Align`/`Gap`, highlights `Tray` icon; ignored on Windows/Linux). `Vibrancy` adds translucent backdrop behind content (`c.Env().ShowsMaterial` reports visibility). `CornerRadius` rounds corners in DIPs on macOS. `FadeIn` fades in on macOS (instant when Reduce Motion is active).
::

::param-field
+++
name = "Content / OnBeforeClose / OnClosed"
type = "etch.Content / func() bool / func()"
lang = "go"
+++
`Content` attaches a retained `ui.Root`. `OnBeforeClose` runs before close; returning `false` cancels closing (**except on Wayland**, where the compositor dismisses popups directly). `OnClosed` runs once after close.
::

### 4-Step `WorkArea` Placement & Per-OS Dismissal Parity

1. **Place:** Attempt requested `Side` + `Align` offset by `Gap`.
2. **Flip:** If overflowing the display's `WorkArea`, flip to the opposite side (or opposite alignment end) if it has room.
3. **Slide:** Slide back inside `WorkArea` along the overflow axis.
4. **Shrink:** Shrink to fit `WorkArea` if larger than the display (internal `.Scroll()` containers scroll naturally).

| Behavior | macOS (AppKit) | Windows 11 (Win32) | Linux (Wayland) |
| :--- | :--- | :--- | :--- |
| **Outside click on `Focusable` flyout** | Passes through to underlying target **except clicks on `Anchor`** (consumed so toggle button doesn't re-open) | Consumes click and closes flyout | Compositor consumes click and dismisses popup |
| **`OnBeforeClose` veto (`return false`)** | Supported | Supported | Ignored on compositor-initiated dismiss |
| **`Shadow: true` chrome** | Content-shaped shadow + subtle hairline (skip outer border) | System menu corner rounding + outline border | Draw own rounded background, border, and shadow |
| **`Popover: true` / `Vibrancy`** | Native `NSPopover` / vibrancy (`ShowsMaterial == true`) | `Popover` ignored; vibrancy on Win 11 22H2+ | Draw own surface when `!c.Env().ShowsMaterial` |
| **In-place `SetAnchor` (`CanSetAnchor`)** | Supported (`true`) | Supported (`true`) | Requires `xdg_popup` v3+ (`false` below v3) |
| **Parent active appearance** | Parent stays `c.Env().Active == true` while child flyout is focused | Parent stays `c.Env().Active == true` | Parent stays `c.Env().Active == true` |

### `ui.Ctx.OpenFlyout`, `ui.FlyoutSpec` (17 Fields) & `*ui.Flyout` (8 Methods)

Prefer `c.OpenFlyout` (or `root.OpenFlyout`) inside `ui` code: it automatically enables `FitContent: true`, sets `DisableDevControl: true`, and **shares the parent root's `*text.System`, GPU `Resources`, and active `ui.Provide` context** (captured from build stack or dispatch scope). Returns `nil` when headless or unsupported (in `uitest`, call `tv.EnableFlyouts()`).

```go [ui_flyout.go]
type AnchorSide = etch.AnchorSide
type AnchorAlign = etch.AnchorAlign

type FlyoutSpec struct {
	Parent                     *Flyout    // Non-nil anchors submenu above parent flyout (closes with it)
	Anchor                     geom.RectF // Content-area DIPs relative to parent
	Side                       AnchorSide
	Align                      AnchorAlign
	Gap                        int
	Material, FadeIn           bool       // Material requests OS vibrancy behind flyout
	Radius                     float32    // Corner radius in DIPs (macOS)
	Focusable, Popover, Shadow bool
	MinWidth, MinHeight        int
	MaxWidth, MaxHeight        int
	OnBeforeClose              func() bool
	OnClosed                   func()
}

func (c *Ctx) OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout
func (v *Root) OpenFlyout(spec FlyoutSpec, root func(*Ctx)) *Flyout

// *Flyout control methods (all nil/closed-safe):
func (h *Flyout) Show(focus bool)                       // focus=true -> Show(); focus=false -> ShowInactive()
func (h *Flyout) Focus()
func (h *Flyout) Close()
func (h *Flyout) Invalidate()
func (h *Flyout) CanSetAnchor() bool                    // false if closed or Wayland xdg_popup < v3
func (h *Flyout) SetAnchor(a geom.RectF)                // Atomic re-anchor (+ FitContent flush if invalidated)
func (h *Flyout) OnBeforeClose(fn func() bool) (off func())
func (h *Flyout) OnClosed(fn func()) (off func())
```

When a `FitContent` flyout's content and anchor change together, call `h.Invalidate()` followed by `h.SetAnchor(rect)`: `SetAnchor` synchronously flushes the pending invalidation, measures the updated content against the new anchor's `WorkArea`, and runs a single `placeFlyout` (`fitAndPlaceFlyout`) so the window moves and resizes atomically without a 1-frame size or flip jump. Closing or detaching a flyout synchronously destroys any owned host GPU renderer on its `Surface`.

### Live-Mode Proxying (`go tool etch dev`)

Under `etch dev --live`, flyouts proxy across IPC (`internal/devhost/client`) carrying `ParentWinID` and `driver.Flyout`, syncing `PlaceFlyout` / `FitContent` resizes via `WinOpPlaceFlyout`. Flyouts are excluded from dev hot-reload window-geometry snapshots and never overwrite the active main window ID.

## Part 2: In-Window Portals (`Node.Portal`)

Marking any node with `.Portal(opts PortalOpts)` automatically pulls it out of flow (`Absolute()`), marks it hit-test opaque (`hit.FlagOpaque`), and registers it in the root's managed portal stack sorted ascending by `(ZOrder, seq)`.

```go [ui_portal.go]
type DismissReason uint8
const (
	DismissProgrammatic DismissReason = iota
	DismissEscape
	DismissOutside
	DismissSelection
	DismissBlur
)

type AnchorOpts struct {
	Side        AnchorSide  // AnchorBottom (default), AnchorTop, AnchorLeft, AnchorRight
	Align       AnchorAlign // AnchorStart (default), AnchorCenter, AnchorEnd
	Offset      float32     // Primary-axis gap in DIPs
	CrossOffset float32     // Cross-axis shift in DIPs (negated automatically in RTL for Top/Bottom)
	NoFlip      bool        // Disable automatic opposite-side flip on viewport overflow
	NoClamp     bool        // Disable clamping inside [Margin, viewport - Margin]
	Margin      float32     // Viewport edge padding in DIPs
}

type PortalOpts struct {
	ZOrder           int32               // 0 auto-assigns 1000 + creation seq
	Modal            bool                // Pushes hit.ModalScope blocking pointer hits below ZOrder
	ModalExempt      bool                // Exempts portal from lower/sibling ModalScope blocking (e.g. toasts)
	DismissOnOutside bool                // Fires OnDismiss(DismissOutside) on primary-button (Button==0) outside press
	DismissOnEscape  bool                // Fires OnDismiss(DismissEscape) on unhandled Escape key
	FocusTrap        bool                // Traps Tab/Shift+Tab & restores prior focus on unmount
	AnchorRef        *Ref                // Anchors portal to target node via post-layout resolveAnchors
	Anchor           AnchorOpts          // Placement config when AnchorRef != nil
	OnDismiss        func(DismissReason)
}
```

### `PortalOpts` Field Reference

::param-field
+++
name = "ZOrder / Modal / ModalExempt"
type = "int32 / bool / bool"
default = "0 (1000 + seq) / false / false"
lang = "go"
+++
`ZOrder == 0` assigns `1000 + seq` so newer portals stack above older ones automatically. `Modal: true` pushes a `hit.ModalScope` blocking pointer input below `ZOrder` (except `ModalExempt: true` portals).
::

::param-field
+++
name = "DismissOnOutside / DismissOnEscape / OnDismiss"
type = "bool / bool / func(DismissReason)"
default = "false / false / nil"
lang = "go"
+++
On a **primary-button (`Button == 0`)** press outside a portal, Etch walks `portalStack` top-down and notifies each visible `DismissOnOutside` portal, stopping at the first `Modal` portal. On unhandled :kbd[Escape], Etch notifies the topmost visible `DismissOnEscape` portal (stopping at any `Modal` portal that opts out).
::

::param-field
+++
name = "FocusTrap"
type = "bool"
default = "false"
lang = "go"
+++
Installs `FocusNode{Trap: true, RestoreFocus: true}` so :kbd[Tab] / :kbd[Shift]+:kbd[Tab] wrap inside the portal and focus restores to the prior trigger element on unmount. **Not enabled automatically by `Modal: true`.**
::

::param-field
+++
name = "AnchorRef / Anchor"
type = "*ui.Ref / ui.AnchorOpts"
lang = "go"
+++
Post-layout `resolveAnchors` resolves `AnchorRef`'s world bounds (accounting for ancestor L1 scroll offsets), applies RTL-aware `Side`/`Align`/`Offset`/`CrossOffset`, flips to the opposite side if it overflows less (unless `NoFlip`), and clamps inside `[Margin, viewport - Margin]` (unless `NoClamp`). Also links logical focus for `AnchorRef.FocusWithin(c)`.
::

### Reserved Z-Order Bands

| Band (`ZOrder`) | Owner / Layer | `ModalExempt`? | Notes |
| :--- | :--- | :---: | :--- |
| `0` (and local sibling `ZOrder`) | Base `ui.Root` content | N/A | Normal flow & scroll-clipped subtrees. |
| `1000 + seq` | Auto-assigned `Node.Portal` (`ZOrder: 0`) | Configurable | Default band for custom popovers, menus, sheets, and dialogs. |
| `10000` | `kit/overlay.Toaster` | **Yes** | Toast notifications remain clickable above modal dialogs. |
| `20000` | `kit/overlay.Tooltip` | **Yes** | Tooltips render above dialogs and toasts. |
| `1000000` | Internal `DragSource.Preview` portal | N/A (`PassThroughSubtree`) | GPU-translated drag preview above all overlays. |
| OS window above `Parent` | `etch.NewFlyout` / `c.OpenFlyout` | Separate OS window | Always floats above in-window portals; clamped to display `WorkArea`. |

## Invariants & Anti-Patterns

::callout
+++
type = "warning"
title = "Overlay, flyout, and portal sharp corners"
+++
1. **`NewFlyout` requires XOR(`Parent`, `Tray`):** Setting neither or both returns an error.
2. **Always nil-check `c.OpenFlyout`:** Returns `nil` when headless or unsupported (including `uitest` unless `tv.EnableFlyouts()` is called).
3. **Always close `*ui.Flyout` on unmount:** Retain the handle inside a `ui.Use[T]` struct with a `Dispose()` method that calls `f.Close()`, or the child OS window (and its owned host GPU renderer) leaks when its trigger unmounts. Check `f.CanSetAnchor()` before reusing a live flyout across anchors on Wayland (`xdg_popup` < v3 requires close + reopen).
4. **Check `c.Env().ShowsMaterial` before painting `.Bg()` in vibrant/popover flyouts:** Paint `ui.Transparent()` when `true` so OS glass/popover material shows through; paint an opaque surface fallback when `false`.
5. **`Modal: true` does NOT trap :kbd[Tab] focus:** Always pair `Modal: true` with `FocusTrap: true` for modal dialogs.
6. **`DismissOnOutside` fires on primary button (`Button == 0`) only:** Right-clicks and middle-clicks do not dismiss.
7. **Any `Inset*` modifier switches a `Portal` to full-viewport coordinates:** Without any `Inset*` (and without `AnchorRef`), a portal lays out relative to its parent box.
8. **Modal backdrop click trap:** `DismissOnOutside` checks whether the press landed outside the portal's root subtree. If the full-viewport backdrop *is* the portal root, clicking the backdrop is *inside* the portal — either put `OnClick` on the backdrop + `e.StopPropagation()` on the card, or place the backdrop in a sibling below the card.
9. **Respect reserved z-order bands (`10000` Toaster, `20000` Tooltip, `1000000` Drag Preview):** Avoid arbitrary huge `ZOrder` values on dialogs that would bury toasts or tooltips.
::

## Debugging & Verification Hooks

- **Live `etch ctl` probes:** Inspect active portals (`portal: true`, `zOrder`, `bounds`) via `go tool etch ctl tree`, verify hit targets under modal scopes with `go tool etch ctl pick <x> <y>`, and visually verify placement with `go tool etch ctl screenshot`. See [CTL Reference](/reference/tooling/ctl).
- **Headless `uitest` verification:** Enable flyout simulation with `tv.EnableFlyouts()` (`MockFlyoutHost`), test outside-click and Escape dismissal via `tv.ClickAt(...)` / `tv.PressKey(input.KeyEscape)`, and inspect focus restoration via `tv.FocusedNode()`. See [UITest Reference](/reference/tooling/uitest).
- **Higher-level headless overlays:** See [Kit Overlay Reference](/reference/kit/overlay) for `Dialog`, `AlertDialog`, `Sheet`, `Popover`, `HoverCard`, `Tooltip`, `Menu`, `ContextMenu`, `MenuBar`, and `Toaster`.
