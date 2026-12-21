+++
title = "Overlays and Focus Primitives"
nav_title = "Overlays and Focus"
description = "Transient overlay widgets in kit/overlay (Dialogs, Sheets, Popovers, Tooltips, Menus with OS-backed Flyout windows, Toasts) and reusable kit/focus primitives."
+++

# Overlays (`kit/overlay`) and Focus Primitives (`kit/focus`)

Transient overlays (`ekesti.dev/etch/kit/overlay`), OS-backed `ui.Flyout` menu windows, and standalone focus/selection primitives (`ekesti.dev/etch/kit/focus`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [L3 Kit Overview](./index.md) for headless architecture and composition patterns.

## Portal, Focus Trap and OS Flyout Layer Stack

Every overlay wraps its lifecycle in [`ui.Presence`](../motion/presence-and-flip.md) and passes `OverlayState` (`Open`, `Entering`, `Exiting`, `Progress`, `InFlyout`, `HasMaterial`) to its renderer.

```lineform
title "Portal, Focus Trap & OS Flyout Layer Stack"
projection iso
origin [10.5, 17]

stack dz=3.2 {
  app: plate "App Root" size=[8, 8] fill=solid detail="Host window scene"
  back: plate "Backdrop" size=[8, 8] fill=hatch detail="Dimmed click-to-dismiss backdrop (unless AlertDialog)"
  dlg: plate "Dialog / Popover" size=[8, 8] fill=grid detail="FocusTrap + automatic focus restoration on close"
  toast: plate "Toaster" size=[8, 8] fill=dots detail="ZOrder 10000 · ModalExempt · RoleStatus / RoleAlert"
  tip: plate "Tooltip" size=[8, 8] detail="ZOrder 20000 · ModalExempt · PassThrough"
  fly: plate "OS Flyout" size=[8, 8] accent detail="OS-backed ui.Flyout window escaping host frame with native shadow/material"
}

fly -> tip at=[7.2, 1.8] style=dashed
tip -> toast at=[7.2, 2.8] style=dashed
toast -> dlg at=[7.2, 3.8] style=dashed
dlg -> back at=[7.2, 4.8] style=signal
back -> app at=[7.2, 5.8] style=signal

note fly "Escapes frame · native shadow/material" side=e
note tip "ZOrder 20000 · ModalExempt · PassThrough" side=e
note toast "ZOrder 10000 · ModalExempt · RoleStatus/Alert" side=e
note dlg "FocusTrap · return focus on close" side=e
note back "Dimmed click-to-dismiss (unless Alert)" side=e
note app "Host window scene" side=e
```

```go [overlay_state.go]
type OverlayState struct {
	Open        bool
	Entering    bool
	Exiting     bool
	Progress    ui.Channel // L1 channel in [0..1]
	InFlyout    bool     // true inside an OS-backed ui.Flyout window
	HasMaterial bool     // true when native material vibrancy is active
}
```

## `kit/overlay`

### `Dialog`, `AlertDialog` and `Sheet`

```go [dialog_sigs.go]
func Dialog(c *ui.Ctx, open *ui.State[bool], render func(*ui.Ctx, DialogParts), opts ...DialogOpts)
func AlertDialog(c *ui.Ctx, open *ui.State[bool], render func(*ui.Ctx, DialogParts), opts ...DialogOpts)
func Sheet(c *ui.Ctx, open *ui.State[bool], side SheetSide, render func(*ui.Ctx, DialogParts), opts ...DialogOpts)
```

`Dialog` centers a `RoleDialog` modal; `AlertDialog` sets `Alert: true` (`RoleAlertDialog`) and `NoDismissOnOutside: true`; `Sheet` docks to `SheetRight`, `SheetLeft`, `SheetTop`, or `SheetBottom`. Style `d.Backdrop` directly (already mounted) and put children inside `d.Panel.Body(...)`.

::param-field
+++
name = "Label / Description / TestID"
type = 'string'
+++
Accessibility attributes on `RoleDialog`/`RoleAlertDialog`.
::

::param-field
+++
name = "Alert / NonModal"
type = 'bool'
default = "false"
+++
`NonModal` makes backdrop pass-through so background controls remain clickable.
::

::param-field
+++
name = "NoDismissOnOutside / NoDismissOnEscape / NoFocusTrap"
type = 'bool'
default = "false"
+++
Opt out of default dismissal or portal focus trapping.
::

::param-field
+++
name = "InitialFocus / ReturnFocus"
type = '*ui.Ref'
+++
Explicit open/close focus targets (or call `d.SetInitialFocus(ref)` inside `render`).
::

::param-field
+++
name = "ZOrder / Transition"
type = 'int32 / ui.TransitionSpec'
+++
Portal Z-order and enter/exit choreography.
::

::param-field
+++
name = "OnBeforeDismiss / OnDismiss"
type = 'func(ui.DismissReason) bool / func(ui.DismissReason)'
+++
Veto hook (return `false` to stay open) and post-close callback.
::

::callout
+++
type = "note"
title = "One-frame focus restoration"
+++
Even with zero-duration transitions, `Dialog` keeps its invisible untrapped portal alive for one frame when restoring focus so the trigger reliably regains focus.
::

::code-group

```go [dialog.go]
dialogOpen := ui.UseState(c, false)
cancelRef := ui.Use[ui.Ref](c)

overlay.Dialog(c, dialogOpen, func(c *ui.Ctx, d overlay.DialogParts) {
	d.Backdrop.Bg(ui.Mix(c, ui.Transparent(), ui.RGBA(0, 0, 0, 0.55), d.State.Progress))
	d.SetInitialFocus(cancelRef)

	panel := d.Panel.W(ui.Px(380)).PadAll(20).Gap(12).Radius(12).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155))).
		Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.45), Blur: 24, OffsetY: 10})
	panel.Bind().
		Opacity(d.State.Progress).
		Scale(ui.Lerp(c, 0.96, 1.0, d.State.Progress))
	panel.Body(func() {
			ui.Text(c, "Rename Project", ui.TextStyle{Size: 16, Weight: 600})
			ui.Text(c, "Choose a new display name for this workspace.", ui.TextStyle{Size: 13}).Fg(ui.Hex(0x94A3B8))
			ui.Row(c).W(ui.Fill).Justify(ui.AlignEnd).Gap(8).Body(func() {
				control.Button(c, d.Close, control.ButtonOpts{Label: "Cancel"}).
					Ref(cancelRef).PadXY(12, 7).Radius(6).Bg(ui.Hex(0x1E293B)).
					Body(func() { ui.Text(c, "Cancel", ui.TextStyle{Size: 13}) })
				control.Button(c, func() { saveName(); d.Close() }, control.ButtonOpts{Label: "Save"}).
					PadXY(12, 7).Radius(6).Bg(ui.Hex(0x2563EB)).
					Body(func() { ui.Text(c, "Save", ui.TextStyle{Size: 13}).Fg(ui.Hex(0xFFFFFF)) })
			})
		})
}, overlay.DialogOpts{
	Label:      "Rename Project",
	Transition: ui.TransitionDefault(),
})
```

```go [alert_dialog.go]
confirmDelete := ui.UseState(c, false)
overlay.AlertDialog(c, confirmDelete, func(c *ui.Ctx, d overlay.DialogParts) {
	d.Backdrop.Bg(ui.Mix(c, ui.Transparent(), ui.RGBA(0, 0, 0, 0.6), d.State.Progress))
	panel := d.Panel.W(ui.Px(340)).PadAll(20).Gap(12).Radius(12).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x7F1D1D)))
	panel.Bind().Opacity(d.State.Progress)
	panel.Body(func() {
			ui.Text(c, "Delete file permanently?", ui.TextStyle{Size: 15, Weight: 600})
			ui.Row(c).W(ui.Fill).Justify(ui.AlignEnd).Gap(8).Body(func() {
				control.Button(c, d.Close, control.ButtonOpts{Label: "Cancel"}).
					PadXY(12, 7).Radius(6).Bg(ui.Hex(0x1E293B)).
					Body(func() { ui.Text(c, "Cancel", ui.TextStyle{Size: 13}) })
				control.Button(c, func() { deleteFile(); d.Close() }, control.ButtonOpts{Label: "Delete"}).
					PadXY(12, 7).Radius(6).Bg(ui.Hex(0xDC2626)).
					Body(func() { ui.Text(c, "Delete", ui.TextStyle{Size: 13}).Fg(ui.Hex(0xFFFFFF)) })
			})
		})
}, overlay.DialogOpts{
	Label:      "Confirm deletion",
	Transition: ui.TransitionDefault(),
})
```

```go [sheet.go]
inspectorOpen := ui.UseState(c, false)
overlay.Sheet(c, inspectorOpen, overlay.SheetRight, func(c *ui.Ctx, d overlay.DialogParts) {
	d.Backdrop.Bg(ui.Mix(c, ui.Transparent(), ui.RGBA(0, 0, 0, 0.4), d.State.Progress))
	panel := d.Panel.W(ui.Px(320)).PadAll(16).Gap(12).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x1E293B)))
	panel.Bind().TranslateX(ui.Lerp(c, 320, 0, d.State.Progress))
	panel.Body(func() {
			ui.Text(c, "Inspector", ui.TextStyle{Size: 15, Weight: 600})
			renderInspectorFields(c)
		})
}, overlay.DialogOpts{
	Label:      "Inspector",
	Transition: ui.TransitionDefault(),
})
```

::

### `Popover` and `AttachPopover`

```go [popover_sigs.go]
func Popover(c *ui.Ctx, open *ui.State[bool], renderTrigger func(*ui.Ctx, ui.Node, bool), renderContent func(*ui.Ctx, PopoverContent), opts ...PopoverOpts) ui.Node
func AttachPopover(c *ui.Ctx, el ui.Node, open *ui.State[bool], renderContent func(*ui.Ctx, PopoverContent), opts ...PopoverOpts) ui.Node
```

Anchored (`AnchorBottom`, `AnchorStart`, `Offset: 4`, `Margin: 8`) with trigger click suppression (clicking trigger while open closes cleanly) and focus return on :kbd[Esc]. `AttachPopover` preserves and merges existing `Access` fields (e.g. from `control.Button`) instead of clobbering them. `PopoverContent{Node, State, TriggerKey, Close}`.

::param-field
+++
name = "Anchor / ZOrder"
type = 'ui.AnchorOpts / int32'
+++
Placement and portal layer order.
::

::param-field
+++
name = "Modal / FocusTrap / NoDismissOnOutside / NoDismissOnEscape"
type = 'bool'
default = "false"
+++
Modality, focus trap, and dismissal opts.
::

::param-field
+++
name = "HasPopup"
type = 'input.AccessPopup'
default = "PopupDialog"
+++
Selects content ARIA role automatically (`RoleMenu`, `RoleList`, `RoleTree`, `RoleGrid`, `RoleDialog`, `RolePopup`).
::

::param-field
+++
name = "Transition / OnOpenChange / OnBeforeDismiss / OnDismiss"
type = 'ui.TransitionSpec / funcs'
+++
Enter/exit choreography, synchronous open-state callback (`OnOpenChange func(bool)`), veto hook, and post-close dismiss callback.
::

::code-group

```go [popover.go]
filterOpen := ui.UseState(c, false)
overlay.Popover(c, filterOpen,
	func(c *ui.Ctx, h ui.Node, open bool) {
		h.PadXY(10, 6).Radius(6).Bg(ui.Hex(0x1E293B)).Body(func() {
			ui.Text(c, "Filters", ui.TextStyle{Size: 13})
		})
	},
	func(c *ui.Ctx, p overlay.PopoverContent) {
		pop := p.Node.W(ui.Px(220)).PadAll(12).Gap(8).Radius(8).
			Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155))).
			Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6})
		pop.Bind().Opacity(p.State.Progress)
		pop.Body(func() {
				ui.Text(c, "Filter by status", ui.TextStyle{Size: 12, Weight: 600})
				control.Button(c, p.Close, control.ButtonOpts{Label: "Apply"}).
					PadXY(10, 5).Radius(5).Bg(ui.Hex(0x2563EB)).
					Body(func() { ui.Text(c, "Apply", ui.TextStyle{Size: 12}).Fg(ui.Hex(0xFFFFFF)) })
			})
	},
	overlay.PopoverOpts{Label: "Filters", Transition: ui.TransitionDefault()},
)
```

```go [attach_popover.go]
infoOpen := ui.UseState(c, false)
badge := ui.Row(c).PadXY(8, 4).Radius(6).Bg(ui.Hex(0x1E293B)).Body(func() {
	ui.Text(c, "ℹ", ui.TextStyle{Size: 13})
})
overlay.AttachPopover(c, badge, infoOpen, func(c *ui.Ctx, p overlay.PopoverContent) {
	pop := p.Node.W(ui.Px(200)).PadAll(10).Radius(8).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))
	pop.Bind().Opacity(p.State.Progress)
	pop.Body(func() {
			ui.Text(c, "Synced 2 seconds ago.", ui.TextStyle{Size: 12})
		})
}, overlay.PopoverOpts{Label: "Sync status", Transition: ui.TransitionDefault()})
```

::

### `Tooltip`, `AttachTooltip` and `ProvideTooltipGroup`

```go [tooltip_sigs.go]
func Tooltip(c *ui.Ctx, renderTrigger func(*ui.Ctx, ui.Node), renderTip func(*ui.Ctx, ui.Node, OverlayState), opts ...TooltipOpts) ui.Node
func AttachTooltip(c *ui.Ctx, el ui.Node, renderTip func(*ui.Ctx, ui.Node, OverlayState), opts ...TooltipOpts) ui.Node
func ProvideTooltipGroup(c *ui.Ctx, opts focus.HoverDelayOpts, body func())
```

Virtual-clock hover/focus tooltips (`RoleTooltip`, `ModalExempt: true`, default `ZOrder: 20000`, `DescribedBy` linkage). Opens after `400ms` hover (`0ms` on sibling triggers during `300ms` `SkipDelay` warmup) or immediately on keyboard focus. Set `Interactive: true` + `BridgeGrace: 100ms` for hoverable tooltips; `HasOpenDelay: true` / `HasCloseDelay: true` allow explicit `0`.

```go [tooltip_group.go]
overlay.ProvideTooltipGroup(c, focus.HoverDelayOpts{
	OpenDelay: 400 * time.Millisecond,
	SkipDelay: 300 * time.Millisecond,
}, func() {
	ui.Row(c).Gap(6).Body(func() {
		overlay.Tooltip(c,
			func(c *ui.Ctx, h ui.Node) {
				h.PadXY(8, 6).Radius(6).Bg(ui.Hex(0x1E293B)).Body(func() {
					ui.Text(c, "⌘S", ui.TextStyle{Size: 12})
				})
			},
			func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
				tip := h.PadXY(8, 5).Radius(6).Bg(ui.Hex(0x020617)).
					Border(ui.Stroke(1, ui.Hex(0x334155)))
				tip.Bind().Opacity(st.Progress)
				tip.Body(func() {
					ui.Text(c, "Save document", ui.TextStyle{Size: 12}).Fg(ui.Hex(0xF8FAFC))
				})
			},
			overlay.TooltipOpts{Label: "Save document", Transition: ui.TransitionDefault()},
		)

		shareBtn := control.Button(c, onShare, control.ButtonOpts{Label: "Share"}).
			PadXY(8, 6).Radius(6).Bg(ui.Hex(0x1E293B)).
			Body(func() { ui.Text(c, "Share", ui.TextStyle{Size: 12}) })

		overlay.AttachTooltip(c, shareBtn, func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
			tip := h.PadXY(8, 5).Radius(6).Bg(ui.Hex(0x020617)).
				Border(ui.Stroke(1, ui.Hex(0x334155)))
			tip.Bind().Opacity(st.Progress)
			tip.Body(func() {
				ui.Text(c, "Copy shareable link", ui.TextStyle{Size: 12}).Fg(ui.Hex(0xF8FAFC))
			})
		}, overlay.TooltipOpts{Label: "Copy shareable link", Transition: ui.TransitionDefault()})
	})
})
```

### `Menu`, `ContextMenu`, `MenuBar` and OS `MenuFlyout`

Shared engine supporting 7 `MenuItemKind` entries (`MenuAction`, `MenuCheckbox`, `MenuRadio`, `MenuSeparator`, `MenuGroup`, `MenuSubmenu`, `MenuPalette`), safe-triangle submenu grace (`600ms` diagonal / `220ms` sibling), `MenuCloseMode` (`Default`, `Always`, `Never`), typeahead, and full arrow/:kbd[Home]/:kbd[End]/:kbd[PageUp]/:kbd[PageDown] navigation.

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `overlay.Menu` | `Menu(c, open, items, renderTrigger, renderItem, opts...) ui.Node` | Trigger-anchored dropdown menu (supports lazy `ItemsFunc` and `OnNativeOpen`) |
| `overlay.AttachMenu` | `AttachMenu(c, el, open, items, renderItem, opts...) ui.Node` | Attaches menu trigger behavior onto an existing `ui.Node` while preserving existing `Access` fields |
| `overlay.ContextMenu` | `ContextMenu(c, items, renderTarget, renderItem, opts...) ui.Node` | Right-click / :kbd[Ctrl]+Click (macOS) / :kbd[⇧] :kbd[F10]; optional `OnNativeOpen` and `ItemsFunc` |
| `overlay.AttachContextMenu` | `AttachContextMenu(c, el, items, renderItem, opts...) ui.Node` | Attaches trigger without altering `el`'s ARIA role |
| `overlay.PopupContextMenu` | `PopupContextMenu(c, PopupContextMenuOpts)` | Controlled menu at window DIP `(X, Y)` |
| `overlay.MenuBar` | `MenuBar(c, sections, renderTrigger, renderItem, opts...) ui.Node` | Horizontal `RoleMenuBar` with hover-switch while open |
| `overlay.EditMenuItems` | `EditMenuItems(enabled, run) []MenuItem` | Standard Cut / Copy / Paste / Select All with display `Shortcut` plus structured `ShortcutKey`/`ShortcutMods`/`Accelerator` (`NativeAccelerator()`) |

Setting `Flyout: true` upgrades root and nested submenus into OS-backed `ui.Flyout` windows via `c.OpenFlyout` (auto-falls back to `Node.Portal` in headless `uitest` or when unsupported).

::param-field
+++
name = "Flyout"
type = 'bool'
default = "false"
+++
Hosts root and nested submenus in OS child windows with native shadows and frame escape.
::

::param-field
+++
name = "FlyoutMaterial"
type = 'bool'
default = "false"
+++
Requests native translucent vibrancy; skip opaque `Bg` when `st.HasMaterial` is true.
::

::param-field
+++
name = "FlyoutRadius / FlyoutFadeIn / FlyoutSubmenuPad"
type = 'float32 / bool / float32'
+++
Corner radius mask, OS fade-in, and submenu vertical anchor padding.
::

::code-group

```go [menu_flyout.go]
overlay.Menu(c, menuOpen, items, renderTrigger, renderItem, overlay.MenuOpts{
	Label:          "File actions",
	Flyout:         true,
	FlyoutMaterial: true,
	FlyoutRadius:   8,
	FlyoutFadeIn:   true,
	RenderContainer: func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
		h = h.Radius(8).PadAll(4)
		if !st.HasMaterial {
			h = h.Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155)))
		}
		if !st.InFlyout {
			h = h.Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 16, OffsetY: 6})
		}
	},
})
```

```go [context_menu_flyout.go]
menuItems := []overlay.MenuItem{
	{ID: "rename", Kind: overlay.MenuAction, Label: "Rename", Shortcut: "F2", OnSelect: onRename},
	{ID: "dup", Kind: overlay.MenuAction, Label: "Duplicate", OnSelect: onDuplicate},
	{Kind: overlay.MenuSeparator},
	{ID: "del", Kind: overlay.MenuAction, Label: "Delete", OnSelect: onDelete},
}

renderMenuItem := func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, st overlay.MenuRenderItemState) {
	if it.Kind == overlay.MenuSeparator {
		h.W(ui.Fill).H(ui.Px(1)).Bg(ui.RGBA(1, 1, 1, 0.12))
		return
	}
	bg := ui.Transparent()
	if st.Highlighted {
		bg = ui.Hex(0x2563EB)
	}
	h.W(ui.Fill).PadXY(10, 6).Radius(4).Justify(ui.AlignSpaceBetween).Bg(bg).Body(func() {
		ui.Text(c, it.Label, ui.TextStyle{Size: 13})
		if it.Shortcut != "" {
			ui.Text(c, it.Shortcut, ui.TextStyle{Size: 11}).Fg(ui.Hex(0x94A3B8))
		}
	})
}

overlay.ContextMenu(c, menuItems,
	func(c *ui.Ctx, h ui.Node) {
		h.Size(ui.Px(260), ui.Px(120)).PadAll(12).Radius(8).Bg(ui.Hex(0x0F172A)).Body(func() {
			ui.Text(c, "Right-click anywhere on this card", ui.TextStyle{Size: 13})
		})
	},
	renderMenuItem,
	overlay.ContextMenuOpts{
		Label:          "Card actions",
		Flyout:         true,
		FlyoutMaterial: true,
		FlyoutRadius:   8,
		RenderContainer: func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
			h = h.W(ui.Px(180)).PadAll(4).Radius(8)
			if !st.HasMaterial {
				h = h.Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155)))
			}
			if !st.InFlyout {
				h = h.Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6})
			}
		},
	},
)
```

```go [attach_context_menu.go]
row := ui.Row(c).W(ui.Fill).PadXY(10, 6).Radius(6).Body(func() {
	ui.Text(c, "Quarterly Report.pdf", ui.TextStyle{Size: 13})
})
overlay.AttachContextMenu(c, row, menuItems, renderMenuItem, overlay.ContextMenuOpts{
	Label: "File actions",
	RenderContainer: func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
		h.W(ui.Px(180)).PadAll(4).Radius(8).
			Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155))).
			Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6})
	},
})
```

::

### `ToastStore` and `Toaster`

Thread-safe `ToastStore` (`Push`, `Update`, `Dismiss`) paired with a single-timer `Toaster` (zero 60 Hz polling). `ToastInfo`/`ToastSuccess` emit `RoleStatus` + `c.Announce`; `ToastWarning`/`ToastError` emit `RoleAlert` + `c.Alert`.

::param-field
+++
name = "MaxVisible"
type = 'int'
default = "5"
+++
Maximum simultaneously rendered toasts.
::

::param-field
+++
name = "ZOrder"
type = 'int32'
default = "10000"
+++
Portal Z-order.
::

::param-field
+++
name = "NoModalExempt / NoPauseOnHover / NoPauseOnFocus"
type = 'bool'
default = "false"
+++
Defaults keep toasts interactive above modals and pause timers on hover/focus.
::

::param-field
+++
name = "Position / Margin / Gap"
type = 'ToastPosition / ui.Edge / float32'
default = "BottomRight / 16 DIP / 8 DIP"
+++
Viewport corner/center edge anchor and stack spacing.
::

::param-field
+++
name = "Label / TestID / Transition"
type = 'string / ui.TransitionSpec'
default = '"Notifications"'
+++
Accessibility region label and enter/exit transition.
::

::code-group

```go [toast_store.go]
store := overlay.NewToastStore()
id := store.Push(overlay.ToastSpec{
	Title:       "Exporting…",
	Description: "Rendering 12 pages",
	Severity:    overlay.ToastInfo,
	Duration:    -1, // persistent until updated/dismissed (0 defaults to 4s)
})
store.Update(id, overlay.ToastSpec{
	Title:    "Export complete",
	Severity: overlay.ToastSuccess,
	Duration: 4 * time.Second,
})
```

```go [toaster.go]
overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
	accent := ui.Hex(0x3B82F6)
	switch p.Item.Spec.Severity {
	case overlay.ToastSuccess:
		accent = ui.Hex(0x22C55E)
	case overlay.ToastWarning:
		accent = ui.Hex(0xF59E0B)
	case overlay.ToastError:
		accent = ui.Hex(0xEF4444)
	}

	toast := p.Node.W(ui.Px(300)).PadXY(14, 10).Gap(10).Radius(8).Cross(ui.AlignCenter).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, accent)).
		Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6})
	toast.Bind().
		Opacity(p.State.Progress).
		TranslateY(ui.Lerp(c, 10, 0, p.State.Progress))
	toast.Body(func() {
			ui.Col(c).W(ui.Flex(1)).Gap(2).Body(func() {
				ui.Text(c, p.Item.Spec.Title, ui.TextStyle{Size: 13, Weight: 600}).Fg(ui.Hex(0xF8FAFC))
				if p.Item.Spec.Description != "" {
					ui.Text(c, p.Item.Spec.Description, ui.TextStyle{Size: 12}).Fg(ui.Hex(0x94A3B8))
				}
			})
			if !p.Item.Spec.NonDismissible {
				control.Button(c, p.Dismiss, control.ButtonOpts{Label: "Dismiss"}).
					PadXY(6, 4).Radius(4).Body(func() {
						ui.Text(c, "×", ui.TextStyle{Size: 14}).Fg(ui.Hex(0x94A3B8))
					})
			}
		})
}, overlay.ToasterOpts{
	Position:   overlay.ToastBottomRight,
	Margin:     ui.EdgeAll(16),
	Gap:        8,
	MaxVisible: 5,
	Transition: ui.TransitionDefault(),
})
```

::

## `kit/focus`

Standalone building blocks for custom accessible widgets (retain controllers via their co-located `Use*` helpers or [`ui.Use[T]`](../core/roots-scopes-and-state.md)):

| Symbol | Signature | Behavior |
| --- | --- | --- |
| `NewRovingController` | `NewRovingController(RovingOpts, activeIndex...)` | `Orientation`, `Loop`, `RTL`, `PageStep` (default `5`); methods `Begin`, `BeginVirtual`, `Register`, `TabIndex`, `ActiveIndex`, `TrackActive`, `SetActive`, `FocusItem`, `Move`, `FirstEnabled`, `LastEnabled`, `HandleKey` |
| `NewSelectionModel[T]` | `NewSelectionModel(mode, initial...)` / `NewKeyedSelectionModel(mode, keyFn, initial...)` | Modes `Single`/`Multiple`/`None`; zero-alloc `IsSelected`, `Version(c)`, `SetOnChange`, `HandleClick`, `SelectRange` (`O(1)` dense `int` range fast path without custom key) |
| `Typeahead` | `MatchKey(ev, ...)` / `MatchText(s, now, ...)` / `Clear()` | Buffered prefix matcher (`ResetDelay: 500ms`), repeated-char cycling, event-timestamp deterministic |
| `DismissReason` | `type DismissReason = ui.DismissReason` | `DismissProgrammatic`, `DismissEscape`, `DismissOutside`, `DismissSelection`, `DismissBlur` |
| `NewHoverDelayGroup` | `NewHoverDelayGroup(HoverDelayOpts{OpenDelay, CloseDelay, SkipDelay})` | Virtual-clock warmup/cooldown (`AllocID`, `EffectiveOpenDelay`, `IsWarm`, `ActiveID`, `Activate`, `Deactivate`) |
