+++
title = "Flyouts and Portals"
nav_title = "Flyouts and Portals"
description = "Choose between OS-backed child flyout windows (etch.NewFlyout, c.OpenFlyout, FitContent) and in-window Node.Portal layers, with 4-step WorkArea placement, modal stacks, focus traps, AnchorRef, and live-mode proxying."
+++

# Flyouts and Portals

Floating UI in Etch :badge[L2]{variant="info"} comes in two architectures:

1. **OS-backed Flyouts** (`c.OpenFlyout`, `etch.NewFlyout`) — Real borderless child OS windows (or tray popovers) that escape parent window edges, cast native shadows, and support macOS `NSPopover`/vibrancy.
2. **In-window Portals** (`Node.Portal`, `PortalOpts.AnchorRef`) — Retained subtrees inside the current `ui.Root` that break out of scroll/clip containers and join a managed z-order and modal stack.

For complete field tables (`FlyoutOptions`, `FlyoutSpec`, `*ui.Flyout`, `PortalOpts`, `DismissReason`, `AnchorOpts`) and z-order constants, see the [Overlays API Reference](/reference/core/overlays).

```lineform
@title "Overlay Z-Order Stack"
@projection iso
@origin [12, 16]

stack dz=3 {
  app: plate "App Root" size=[9, 6.5] fill=solid
  portal: plate "Portal (1000+seq)" size=[9, 6.5] fill=grid
  modal: plate "ModalScope" size=[9, 6.5] accent
  toast: plate "Toaster (10000)" size=[9, 6.5] fill=dots
  tip: plate "Tooltip (20000)" size=[9, 6.5] fill=hatch
  flyout: plate "OS Flyout Window" size=[9, 6.5] accent
}

flyout --> tip at=[7.8, 1.6]
tip --> toast at=[7.8, 2.6]
toast --> modal at=[7.8, 3.6]
modal -> portal at=[7.8, 4.6] style=signal
portal -> app at=[7.8, 5.6] style=signal

note flyout "Escapes window bounds (WorkArea clamp)" side=e
note tip "kit/overlay.Tooltip · ModalExempt" side=e
note toast "kit/overlay.Toaster · ModalExempt" side=e
note modal "Blocks pointer below; set FocusTrap for Tab" side=e
note portal "Viewport-relative when Inset* is set" side=e
note app "Base ui.Root surface" side=e
```

## Choosing Flyout vs. Portal

The core boundary is the **window edge**:

- **Use an OS Flyout** for context menus, select dropdowns near window edges, hover cards escaping compact toolbars, and system tray popovers (`FlyoutOptions.Tray`).
- **Use an In-Window Portal** for modal dialogs, sheets, drawers, command palettes, in-app toasts, and tooltips that fit inside the window and benefit from instant zero-latency L1 `ui.Presence` transitions.

::callout
+++
type = "tip"
title = "Use kit/overlay for standard dialogs, popovers, menus, tooltips, and toasts"
+++
Higher-level headless primitives in [Kit Overlays and Focus](/guides/kit/overlays-and-focus) ([API Reference](/reference/kit/overlay)) handle dismissal races, focus restoration, safe-triangle submenus, and `Flyout: true` upgrades so you rarely hand-roll raw portals or flyouts.
::

## OS-Backed Flyouts

Etch exposes two entry points:

- **`c.OpenFlyout(spec ui.FlyoutSpec, root func(*ui.Ctx)) *ui.Flyout`** (preferred inside `ui` code) — Opens a child flyout anchored to the current window or a parent `*ui.Flyout` (for cascading submenus), automatically enabling `FitContent: true` and sharing the parent's `*text.System`, GPU `Resources`, and active `ui.Provide` context.
- **`etch.NewFlyout(opts etch.FlyoutOptions) (*etch.Window, error)`** — Top-level `etch` API for system tray popovers (`Tray: tray.Anchor()`) or flyouts managed outside a `ui.Root`. Must specify **exactly one** of `Parent` or `Tray`.

### `FitContent` Sizing and 4-Step `WorkArea` Placement

Hidden OS windows do not receive display-link ticks, so `Window.Show()` / `ShowInactive()` synchronously runs `fitBeforeShow` on `FitContent: true` flyouts—measuring max-content width (bounded by `Min*`/`Max*` and `WorkArea`, ignoring `Absolute()` nodes) so the flyout appears at its exact size on frame 1 instead of flashing at `200×200`. Live content changes exceeding `0.25 DIP` post a resize and re-placement; scrollable regions inside the flyout scroll once `MaxHeight` or `WorkArea.Height` is reached.

Every placement runs a four-step fallback chain inside the display's `WorkArea`:

```lineform inspector
@title "FitContent & 4-Step WorkArea Placement Fallback"

manual {
  work: group "Display WorkArea (Safe Screen Bounds · fitAndPlaceFlyout)" border=solid color=blue padding=0.8 {
    col gap=1.0 {
      top_space: region "" size=[27.2, 5.4] border=none
      parent: group "Parent Window" fill=dots color=cyan padding=0.7 {
        row gap=0.8 {
          pane_lbl: region "Parent UI Surface" sub="Moves/resizes re-place" size=[11.4, 6.2] color=cyan
          pane_pad: region "" size=[13.6, 6.2] border=none
        }
      }
    }
  }
  anchor: box "Anchor" sub="Trigger rect" at=[16.0, 12.6] size=[6.2, 2.6] fill=solid accent detail="Anchor bounds in screen DIPs; call flyout.SetAnchor(bounds) when CanSetAnchor() is true"
  s1: region "1. Place (Overflow)" sub="Side: Bottom + Gap" at=[16.0, 16.4] size=[10.2, 2.8] border=dashed fill=hatch color=red detail="Initial placement below Anchor overflows Display WorkArea bottom edge"
  s2: box "2. Flip (Top)" sub="Overhangs right edge!" at=[25.0, 8.6] size=[10.2, 2.8] border=dashed fill=dots color=yellow detail="Flips to opposite side (Top), clearing bottom edge while overhanging right WorkArea edge"
  s3: box "3. Slide (Clamped)" sub="Shifted into WorkArea" at=[14.0, 8.6] size=[10.2, 2.8] fill=solid color=cyan accent detail="Slides along cross-axis to fit cleanly inside Display WorkArea (atomic on Invalidate+SetAnchor)"
  s4: box "4. Shrink + Scroll" sub="WorkArea.H + ScrollArea" at=[1.8, 2.6] size=[11.2, 3.6] fill=dots color=green detail="fitBeforeShow clamps to MaxHeight/WorkArea.Height on frame 1; inner ScrollArea scrolls"
}

dim work#n:0 .. work#n:1 "Display WorkArea Width (fitWorkArea)" offset=-1.4 color=blue
dim work#n:0 .. work#s:0 "WorkArea H" offset=-1.4 color=blue
mark target anchor#s:0.5 r=0.45 color=magenta
note s1 "Overflows WorkArea bottom" side=e n=1
note s4 "fitBeforeShow: frame-1 exact size" side=e n=2

@step "1. Place (Overflows Bottom)" focus=[anchor, s1] caption="Initial Side + Align + Gap placement below the anchor overflows the Display WorkArea bottom edge."
@step "2. Flip to Opposite Side" focus=[anchor, s2] caption="Step 2 flips to Side: Top above the anchor — clearing the bottom edge, though wide flyouts may overhang the right edge."
@step "3. Slide into WorkArea" focus=[anchor, s3] caption="Step 3 slides along the cross-axis so the flyout sits cleanly inside WorkArea bounds (atomic on Invalidate + SetAnchor)."
@step "4. Shrink & Inner Scroll" focus=[anchor, s4] caption="Step 4 clamps to Min*/Max* and WorkArea.Height via fitBeforeShow on frame 1 so inner scrollable content scrolls."
```

When the parent window moves or resizes, Etch re-places open flyouts automatically. While scrolling or dragging an anchor element inside the parent—or reusing a live flyout for a sibling trigger—call `flyout.SetAnchor(bounds)` (or `win.SetAnchor(rect)`). When you call `flyout.Invalidate()` followed by `flyout.SetAnchor(bounds)` on a `FitContent` flyout, Etch flushes the pending invalidation, re-measures against the new anchor's `WorkArea`, and moves and resizes the window atomically in one placement step without a 1-frame size or flip jump. Check `flyout.CanSetAnchor()` when deciding whether in-place repositioning is available on the active backend.

### Focus, Dismissal, and Platform Chrome

- **`Focusable: true`** (menus, select lists, interactive popovers): Takes keyboard focus on show and auto-closes on outside press, focus loss, or app deactivation. While focused, the parent window keeps `c.Env().Active == true` so it does not dim. Opening a modal confirmation window (`WindowOptions{Parent: flyout, Modal: true}`) keeps the parent flyout open until the modal closes.
- **`Focusable: false`** (tooltips, hover cards, autocomplete): Never steals keyboard focus from the parent; stays open until you call `Close()`.
- **Unhandled :kbd[Escape]:** Closes either mode automatically when no UI handler or shortcut consumes :kbd[Escape].

Platform window managers differ on shadows, rounding, vibrancy, and outside clicks—adapt cleanly using `c.Env().ShowsMaterial`:

:::tabs{group="os" label="Platform"}
::tab{label="macOS" value="macos" badge="AppKit"}
`Shadow: true` draws a content-shaped shadow and hairline outline (avoid drawing a redundant outer border). `Popover: true` uses `NSPopover` with system material, arrow, and open/close animation. Outside clicks pass through to whatever sits underneath **except clicks on `Anchor`**, which are consumed so clicking the trigger button closes the flyout instead of immediately reopening it. When `c.Env().ShowsMaterial` is `true`, paint `ui.Transparent()` so OS glass shows through.
::
::tab{label="Windows 11" value="windows" badge="Win32"}
`Shadow: true` applies native menu corner rounding and an outline border automatically. Outside clicks dismiss the flyout without passing through.
::
::tab{label="Linux" value="linux" badge="Wayland"}
Wayland compositors do not clip flyouts to `CornerRadius`, draw menu borders, or honor `OnBeforeClose` vetoes on compositor-initiated popup dismissal, and compositors exposing `xdg_popup` below v3 cannot reposition a live popup in place (`CanSetAnchor()` returns `false`). Draw your own rounded background, border, and shadow whenever `!c.Env().ShowsMaterial`.
::
:::

### Opening and Tracking a Flyout from `ui.Ctx`

Retain the `*ui.Flyout` handle inside a `ui.Use[T]` struct with a `Dispose()` method so the child window closes deterministically on unmount, and guard against `nil` (returned when headless or in `uitest` without `tv.EnableFlyouts()`):

```go [menu_button.go]
type menuButtonState struct {
	Btn    ui.Ref
	Flyout ui.State[*ui.Flyout]
}

func (s *menuButtonState) Dispose() {
	if f := s.Flyout.Peek(); f != nil {
		f.Close()
	}
}

func MenuButton(c *ui.Ctx) {
	s := ui.Use[menuButtonState](c)

	ui.Box(c).Ref(&s.Btn).PadXY(12, 6).Radius(6).Bg(ui.Hex(0x334155)).
		OnLayout(func(bounds, _ geom.RectF) {
			if f := s.Flyout.Peek(); f != nil {
				f.SetAnchor(bounds) // Track live scroll/resize changes
			}
		}).
		OnClick(func(*ui.InputEvent) {
			if f := s.Flyout.Peek(); f != nil {
				f.Close()
				return
			}
			bounds, ok := s.Btn.Bounds()
			if !ok {
				return
			}
			f := c.OpenFlyout(ui.FlyoutSpec{
				Anchor:    bounds,
				Side:      ui.AnchorBottom,
				Align:     ui.AnchorStart,
				Gap:       6,
				Focusable: true,
				Shadow:    true,
				Material:  true,
				Radius:    8,
				FadeIn:    true,
				MinWidth:  180,
				MaxHeight: 320,
				OnClosed:  func() { s.Flyout.Set(nil) },
			}, func(fc *ui.Ctx) {
				bg := ui.Hex(0x1E293B)
				if fc.Env().ShowsMaterial {
					bg = ui.Transparent() // Let OS vibrancy show through
				}
				ui.Col(fc).Bg(bg).PadAll(6).Gap(2).Body(func() {
					ui.Text(fc, "New File").PadXY(10, 6)
					ui.Text(fc, "Open...").PadXY(10, 6)
				})
			})
			if f == nil {
				return // Headless host without EnableFlyouts()
			}
			s.Flyout.Set(f)
			f.Show(true)
		}).
		Body(func() {
			ui.Text(c, "Actions").Fg(ui.Hex(0xFFFFFF))
		})
}
```

For cascading submenus, pass `Parent: parentFlyout` in `ui.FlyoutSpec`.

### Live-Mode Proxying (`etch dev`)

Under [`go tool etch dev`](/guides/tooling-and-testing/live-mode-and-devtools) live mode, flyouts proxy transparently across the devhost IPC boundary (`internal/devhost/client`): `NewFlyout` forwards `ParentWinID` and the flyout descriptor, `PlaceFlyout` syncs anchor and `FitContent` updates via `WinOpPlaceFlyout`, and flyouts are excluded from dev hot-reload window-geometry snapshots.

## In-Window Portals (`Node.Portal`)

Calling `.Portal(opts)` pulls a node out of normal layout flow (`Absolute()`), makes it hit-test opaque, and inserts it into the root's z-ordered `portalStack` (auto-assigning `1000 + seq` when `ZOrder == 0`; `kit/overlay` reserves `10000` for `Toaster` and `20000` for `Tooltip`, and internal drag previews use `1000000`).

### Critical Portal Semantics

- **Viewport vs. parent coordinates:** Declaring **any** `Inset*` modifier (`Inset`, `InsetTop`, `InsetRight`, `InsetBottom`, `InsetLeft`) switches the portal to **full window viewport** coordinates even when declared inside a clipped or scrolled subtree. Without `Inset*` or `AnchorRef`, it lays out relative to its parent box.
- **`Modal: true` vs. `FocusTrap: true`:** `Modal: true` pushes a `hit.ModalScope` that blocks pointer hits below its `ZOrder` (except `ModalExempt: true` portals such as toasts and tooltips), but it does **not** trap :kbd[Tab] focus—always also set `FocusTrap: true` on modal dialogs so :kbd[Tab] wraps and focus restores on unmount.
- **`DismissOnOutside` is primary-button only:** Fires on left-click (`Button == 0`) outside the portal; right-clicks and middle-clicks do not dismiss.
- **Logical focus across `AnchorRef`:** `triggerRef.FocusWithin(c)` walks both physical parent chains and `PortalOpts.AnchorRef` chains, keeping anchored popovers and comboboxes logically connected to their trigger.

### Modal Dialog and Anchored Popover Recipes

::code-group

```go [confirm_modal.go]
func ConfirmModal(c *ui.Ctx, open *ui.State[bool], onConfirm func()) {
	if !open.Get(c) {
		return
	}
	closeModal := func() { open.Set(false) }

	// Full-viewport backdrop (Inset switches Portal to viewport coords) + centered card.
	ui.Box(c).Portal(ui.PortalOpts{
		Modal:           true,
		DismissOnEscape: true,
		FocusTrap:       true,
		OnDismiss:       func(ui.DismissReason) { closeModal() },
	}).Inset(ui.Edge{}).Bg(ui.RGBA(0, 0, 0, 0.45)).Center().
		OnClick(func(*ui.InputEvent) { closeModal() }).
		Body(func() {
			ui.Col(c).W(ui.Px(380)).Bg(ui.Hex(0x1E293B)).Radius(12).PadAll(20).Gap(16).
				OnClick(func(e *ui.InputEvent) { e.StopPropagation() }).
				Body(func() {
					ui.Text(c, "Delete project?").FontSize(16).Fg(ui.Hex(0xFFFFFF))
					ui.Text(c, "This action cannot be undone.").FontSize(13).Fg(ui.Hex(0x94A3B8))
					ui.Row(c).Justify(ui.AlignEnd).Gap(8).Body(func() {
						ui.Box(c).PadXY(14, 8).Radius(6).Bg(ui.Hex(0x334155)).
							OnClick(func(*ui.InputEvent) { closeModal() }).
							Body(func() { ui.Text(c, "Cancel").Fg(ui.Hex(0xFFFFFF)) })
						ui.Box(c).PadXY(14, 8).Radius(6).Bg(ui.Hex(0xEF4444)).
							OnClick(func(*ui.InputEvent) {
								onConfirm()
								closeModal()
							}).
							Body(func() { ui.Text(c, "Delete").Fg(ui.Hex(0xFFFFFF)) })
					})
				})
		})
}
```

```go [anchored_popover.go]
func AnchoredPopover(c *ui.Ctx, show *ui.State[bool]) {
	triggerRef := ui.Use[ui.Ref](c)

	ui.Box(c).Ref(triggerRef).PadXY(10, 6).Radius(6).Bg(ui.Hex(0x334155)).
		OnClick(func(*ui.InputEvent) { show.Update(func(v bool) bool { return !v }) }).
		Body(func() { ui.Text(c, "Toggle popover").Fg(ui.Hex(0xFFFFFF)) })

	if show.Get(c) {
		ui.Box(c).Portal(ui.PortalOpts{
			DismissOnOutside: true,
			DismissOnEscape:  true,
			AnchorRef:        triggerRef,
			Anchor: ui.AnchorOpts{
				Side:   ui.AnchorBottom,
				Align:  ui.AnchorStart,
				Offset: 6,
				Margin: 8,
			},
			OnDismiss: func(ui.DismissReason) { show.Set(false) },
		}).Bg(ui.Hex(0x0F172A)).Radius(8).PadAll(10).Body(func() {
			ui.Text(c, "Anchored popover content").Fg(ui.Hex(0xFFFFFF))
		})
	}
}
```

::

## Common Pitfalls

1. **Painting an opaque background inside a vibrant/popover flyout:** Check `c.Env().ShowsMaterial` and paint `ui.Transparent()` when `true`, falling back to an opaque fill only when `false` (Linux or reduced transparency).
2. **Leaking an open `*ui.Flyout` on unmount:** Always close it in a `ui.Use` `Dispose()` hook when the triggering scope unmounts.
3. **Forgetting `c.OpenFlyout` returns `nil` when headless:** Guard the handle before calling `Show`/`OnClosed`, and call `tv.EnableFlyouts()` in [UI Testing (`uitest`)](/reference/tooling/uitest).
4. **Assuming `Modal: true` traps :kbd[Tab]:** Set `FocusTrap: true` explicitly alongside `Modal: true`.
5. **Modal backdrop as portal root with `DismissOnOutside`:** Because the full-viewport backdrop *is* the portal subtree, clicking the backdrop counts as *inside* the portal—handle backdrop clicks directly on the backdrop with `e.StopPropagation()` on the dialog card (as in `confirm_modal.go` above), or place the backdrop in a sibling node below the card.
6. **Overwriting reserved z-order bands:** Avoid huge arbitrary `ZOrder` values that bury `Toaster` (`10000`), `Tooltip` (`20000`), or drag previews (`1000000`).
