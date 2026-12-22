+++
title = "Overlays and Focus Primitives"
nav_title = "Overlays and Focus"
description = "Understand the portal and OS flyout layer stack, Dialog focus restoration and Presence exit transitions, Popover and HoverCard, Menus with safe-triangle submenus and Flyout upgrades, Toaster scheduling, and kit/focus primitives."
+++

# Overlays (`kit/overlay`) and Focus Primitives (`kit/focus`)

Transient surfaces (`ekesti.dev/etch/kit/overlay`) and standalone WAI-ARIA focus, selection, typeahead, and hover-delay primitives (`ekesti.dev/etch/kit/focus`) :badge[L3]{variant="accent"} :badge[WAI-ARIA]{variant="info"}. See [Headless Kit](./index.md) for L3 composition patterns, and the [`kit/overlay` Reference](/reference/kit/overlay) and [`kit/focus` Reference](/reference/kit/focus) for exhaustive option structs and method tables.

## Portal, Focus Trap, and OS Flyout Layer Stack

Every overlay in `kit/overlay` wraps its lifecycle in [`ui.Presence`](/guides/motion/presence-and-flip) and passes `OverlayState` (`Open`, `Entering`, `Exiting`, `Progress`, `InFlyout`, `HasMaterial`) to its renderer. Bind enter/exit visuals directly to `st.Progress` with `.Bind()` or `ui.Mix` for zero L2 rebuilds during motion; while `st.Exiting` is true, `nodeFlagExiting` and overlay guards block late clicks and focus races until L1 settles and unmounts the subtree.

```lineform
@title "Portal, Focus Trap & OS Flyout Layer Stack"
@projection iso
@origin [10.5, 17]

stack dz=3.2 {
  app: plate "App Root" size=[8, 8] fill=solid detail="Host window scene"
  back: plate "Backdrop" size=[8, 8] fill=hatch detail="Dimmed click-to-dismiss backdrop (unless AlertDialog)"
  dlg: plate "Dialog / Popover" size=[8, 8] fill=grid detail="Dialog, Sheet, Popover, HoverCard — FocusTrap + focus restore"
  toast: plate "Toaster" size=[8, 8] fill=dots detail="ZOrder 10000 · ModalExempt · RoleStatus / RoleAlert"
  tip: plate "Tooltip" size=[8, 8] detail="ZOrder 20000 · ModalExempt · PassThrough"
  fly: plate "OS Flyout" size=[8, 8] accent detail="OS-backed ui.Flyout window escaping host frame with native shadow/material"
}

fly --> tip at=[7.2, 1.8]
tip --> toast at=[7.2, 2.8]
toast --> dlg at=[7.2, 3.8]
dlg -> back at=[7.2, 4.8] style=signal
back -> app at=[7.2, 5.8] style=signal

note fly "Escapes frame · native shadow/material" side=e
note tip "ZOrder 20000 · ModalExempt · PassThrough" side=e
note toast "ZOrder 10000 · ModalExempt · RoleStatus/Alert" side=e
note dlg "FocusTrap · return focus on close" side=e
note back "Dimmed click-to-dismiss (unless Alert)" side=e
note app "Host window scene" side=e
```

## `Dialog`, `AlertDialog`, and `Sheet`

`Dialog` centers a `RoleDialog` modal, `AlertDialog` locks outside-click dismissal (`RoleAlertDialog`, `NoDismissOnOutside: true`), and `Sheet` docks to `SheetRight`, `SheetLeft`, `SheetTop`, or `SheetBottom`. Style `d.Backdrop` directly (already mounted), put content inside `d.Panel.Body(...)`, and close with `d.Close()` (`DismissProgrammatic`) or `d.Dismiss(reason)`.

Three lifecycle safeguards prevent subtle modal bugs automatically:

- **`OnBeforeDismiss(reason) bool`** runs synchronously before committing a close—return `false` to veto (for example, prompting on unsaved changes).
- **`Presence` exit protection** disables interactive focus/clicks during exit animations (`nodeFlagExiting`) until settle unmounts the portal.
- **1-frame focus-restore `hold`:** Even with a zero-duration `Transition`, closing a modal dialog keeps an invisible, untrapped portal alive for 1 frame so Etch's focus trap reliably restores focus to `ReturnFocus` or the prior trigger—and **only** when focus was still inside the dialog.

```lineform
@title "Dialog Dismissal, OnBeforeDismiss Veto & 1-Frame Focus Restore"

col gap=1.5 align=center {
  row gap=1.8 align=center {
    ev: box "Close / Esc / Backdrop" sub="d.Close() or d.Dismiss(r)" fill=solid detail="DismissEscape, DismissOutside, or DismissProgrammatic"
    veto: diamond "OnBeforeDismiss\nreturns true?" detail="Synchronous veto hook before open state changes"
    stay: box "Vetoed (Stay Open)" sub="Dialog remains active" color=yellow fill=dots detail="Returning false cancels dismissal cleanly"
  }
  exit: group "Committed Dismissal + OnDismiss(reason)" accent {
    col gap=1.4 align=center {
      row gap=1.8 align=stretch {
        trans: box "With Transition" sub="ui.Presence exit\nnodeFlagExiting blocks input" color=cyan detail="Animates Progress -> 0 in L1 while rejecting stray clicks/focus"
        inst: box "Instant (0ms)" sub="1-frame invisible hold\nuntraps before unmount" color=green fill=hatch detail="Gives focus trap 1 clean frame to restore trigger focus"
      }
      rest: box "Focus Restored & Unmounted" sub="ReturnFocus or prior trigger (only if focus stayed inside)" fill=solid detail="NonModal dismiss by clicking another field never steals focus back"
    }
  }
}

ev -> veto "reason"
veto -> stay "false"
veto#s -> exit.trans#n "true · animated" style=signal accent
veto#s -> exit.inst#n "true · instant" style=signal
exit.trans -> exit.rest "on settle"
exit.inst -> exit.rest "after 1 frame"
```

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

## `Popover` and `HoverCard`

- **`Popover` / `AttachPopover`:** Click-triggered anchored panel (`AnchorBottom`, `AnchorStart`, `Offset: 4`, `Margin: 8`; set `Align: ui.AnchorEnd` for right-edge toolbar buttons). Clicking the trigger while open suppresses re-opening on the same click, `OnOpenChange(bool)` fires synchronously on every transition, and `AttachPopover` merges cleanly with an existing `ui.Node`'s `Access` metadata (such as a `control.Button`).
- **`HoverCard` / `AttachHoverCard`:** Interactive hover-triggered card (`OpenDelay: 300ms`, `CloseDelay: 200ms`; pass `HasOpenDelay: true`/`HasCloseDelay: true` for explicit `0ms`). Unlike `Tooltip`, a `HoverCard` is not `PassThrough`, so links and action buttons inside stay clickable while moving the cursor from trigger to card cancels dismissal.

::code-group

```go [attach_popover.go]
filterOpen := ui.UseState(c, false)
trigger := control.Button(c, nil, control.ButtonOpts{Label: "Filters"}).
	PadXY(10, 6).Radius(6).Bg(ui.Hex(0x1E293B)).
	Body(func() { ui.Text(c, "Filters", ui.TextStyle{Size: 13}) })

overlay.AttachPopover(c, trigger, filterOpen, func(c *ui.Ctx, p overlay.PopoverContent) {
	pop := p.Handle.W(ui.Px(220)).PadAll(12).Gap(8).Radius(8).
		Bg(ui.Hex(0x1E293B)).Border(ui.Stroke(1, ui.Hex(0x334155))).
		Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 6})
	pop.Bind().Opacity(p.State.Progress)
	pop.Body(func() {
		ui.Text(c, "Filter by status", ui.TextStyle{Size: 12, Weight: 600})
		control.Button(c, p.Close, control.ButtonOpts{Label: "Apply"}).
			PadXY(10, 5).Radius(5).Bg(ui.Hex(0x2563EB)).
			Body(func() { ui.Text(c, "Apply", ui.TextStyle{Size: 12}).Fg(ui.Hex(0xFFFFFF)) })
	})
}, overlay.PopoverOpts{
	Label:      "Filters",
	Anchor:     ui.AnchorOpts{Side: ui.AnchorBottom, Align: ui.AnchorEnd, Offset: 4},
	Transition: ui.TransitionDefault(),
})
```

```go [attach_hovercard.go]
authorLink := ui.Row(c).PadXY(6, 2).Radius(4).Body(func() {
	ui.Text(c, "@caelyreth", ui.TextStyle{Size: 13}).Fg(ui.Hex(0x60A5FA))
})

overlay.AttachHoverCard(c, authorLink, func(c *ui.Ctx, hc overlay.HoverCardContent) {
	card := hc.Handle.W(ui.Px(240)).PadAll(12).Gap(6).Radius(10).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, ui.Hex(0x334155)))
	card.Bind().Opacity(hc.State.Progress)
	card.Body(func() {
		ui.Text(c, "Core Maintainer", ui.TextStyle{Size: 13, Weight: 600})
		ui.Text(c, "Graphics & L1 compositor", ui.TextStyle{Size: 12}).Fg(ui.Hex(0x94A3B8))
	})
}, overlay.HoverCardOpts{Label: "Author profile", Transition: ui.TransitionDefault()})
```

::

## `Menu`, `ContextMenu`, `MenuBar`, and OS `Flyout` Upgrades

`Menu`, `AttachMenu`, `ContextMenu`, `AttachContextMenu`, `PopupContextMenu`, and `MenuBar` share one engine supporting all 7 `MenuItemKind` entries (including `MenuPalette` horizontal swatch rows), typeahead, `EditMenuItems` (with structured `ShortcutKey`/`ShortcutMods`/`NativeAccelerator()`), lazy `ItemsFunc` allocation (including `MenuBarSection.ItemsFunc`), and optional `OnNativeOpen` delegation to `c.PopupMenu`.

Two desktop-grade behaviors make nested menus feel native:

- **Safe-triangle submenu grace:** Moving the pointer diagonally toward an open submenu grants a **`600 ms`** safe-triangle grace window before switching, while moving straight down to a sibling row closes the prior submenu after **`220 ms`**.
- **Seamless `Flyout: true` OS upgrade:** Setting `Flyout: true` hosts root menus and submenus in native OS child windows (`c.OpenFlyout`) that escape the host window frame with OS shadows, vibrancy (`FlyoutMaterial`), and automatic RTL `AnchorStart` / `AnchorEnd` mirroring—reusing the open submenu flyout window in place across sibling items via atomic `FitContent` re-anchoring (whenever `CanSetAnchor()` holds) to avoid window flicker and GPU surface churn, and falling back cleanly to `Node.Portal` in headless `uitest` unless `tv.EnableFlyouts()` is enabled.

```lineform
@title "Menu Safe-Triangle Submenu Grace & Flyout: true OS Upgrade"

col gap=1.6 align=stretch {
  tri: group "Submenu Hover Intent (Safe-Triangle Grace)" {
    row gap=1.8 align=center {
      diag: box "Diagonal Toward\nOpen Submenu" sub="600ms safe-triangle grace" color=green fill=hatch detail="Keeps submenu open while cursor cuts diagonally across sibling items"
      move: box "Pointer Leaves\nSubmenu Parent" fill=solid detail="Evaluates cursor trajectory toward active submenu bounds"
      sib: box "Straight to\nSibling Item" sub="220ms close delay" color=yellow fill=dots detail="Switches promptly when moving vertically down the list"
    }
  }
  host: group "Menu Host Selection (Flyout: true + RTL AnchorEnd)" {
    grid cols=2 col_gap=2.2 row_gap=1.4 {
      opts: box "Menu / ContextMenu\n/ MenuBar" sub="ItemsFunc · OnNativeOpen" fill=solid row=1 col=1 detail="Lazy ItemsFunc avoids allocating slices while closed"
      chk: diamond "Flyout: true &\nOpenFlyout ok?" row=1 col=2 detail="c.OpenFlyout returns nil in headless uitest unless tv.EnableFlyouts()"
      fly: box "OS ui.Flyout Window" sub="Escapes frame · native shadow\nSkip Bg if st.HasMaterial" color=cyan accent fill=solid row=2 col=1 detail="RTL mirrors AnchorStart <-> AnchorEnd automatically"
      port: box "In-Window Node.Portal" sub="Fallback in headless uitest\nPaint Bg + software Shadow" fill=dots row=2 col=2 detail="Same RenderItem & keyboard navigation inside the window"
    }
  }
}

tri.move -> tri.diag "toward panel" color=green
tri.move -> tri.sib "sibling row" style=dashed
host.opts -> host.chk
host.chk -> host.fly "yes" style=signal accent
host.chk -> host.port "no / nil" style=dashed
```

::code-group

```go [menu_flyout.go]
overlay.Menu(c, menuOpen, nil, renderTrigger, renderMenuItem, overlay.MenuOpts{
	Label:          "File actions",
	Flyout:         true,
	FlyoutMaterial: true,
	FlyoutRadius:   8,
	FlyoutFadeIn:   true,
	ItemsFunc: func() []overlay.MenuItem {
		return buildFileMenuItems(doc) // Allocated only while menu is open
	},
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

```go [menubar.go]
sections := []overlay.MenuBarSection{
	{ID: "file", Label: "File", ItemsFunc: buildFileItems},
	{ID: "edit", Label: "Edit", ItemsFunc: func() []overlay.MenuItem {
		return overlay.EditMenuItems(canRunCmd, runCmd)
	}},
}

overlay.MenuBar(c, sections,
	func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
		bg := ui.Transparent()
		if p.Open {
			bg = ui.Hex(0x1E293B)
		}
		p.Handle.PadXY(10, 5).Radius(5).Bg(bg).Body(func() {
			ui.Text(c, p.Section.Label, ui.TextStyle{Size: 13})
		})
	},
	renderMenuItem,
	overlay.MenuBarOpts{Label: "App menu", Flyout: true, FlyoutMaterial: true, FlyoutRadius: 8},
)
```

::

## `Toaster`, `Tooltip`, and `HoverDelayGroup`

Both `Toaster` and `Tooltip` avoid background goroutines and 60 Hz polling loops:

- **`ToastStore` + `Toaster`:** Goroutine-safe `ToastStore` (`Push`, `Update`, `Dismiss`) feeds `Toaster`, which schedules a **single `c.WakeAfter` deadline** for the earliest unpaused toast (pausing automatically on hover/focus). `ToastInfo`/`ToastSuccess` emit `RoleStatus` + `c.Announce`; `ToastWarning`/`ToastError` emit `RoleAlert` + `c.Alert`.
- **`Tooltip` + `ProvideTooltipGroup`:** Wraps sibling triggers in a virtual-clock `focus.HoverDelayGroup` (`400 ms` cold open delay, `300 ms` `SkipDelay` warmup window for instant `0 ms` sibling handoff, immediate open on keyboard focus).

```lineform
@title "Toaster Single c.WakeAfter Deadline & HoverDelayGroup Warmup"

row gap=2 align=stretch {
  toast: group "Toaster Single-Deadline (0 Polling)" {
    col gap=1.3 align=stretch {
      st: store "ToastStore" sub="Goroutine-safe · 4s / <0" fill=solid detail="Call Push/Update/Dismiss from any ui.Task or service goroutine"
      wake: box "Single c.WakeAfter" sub="Earliest unpaused expiry" accent detail="Hover/Focus pauses countdown; zero timers and zero motion tracks when idle"
      aria: box "Live Region & Exit" sub="Status Announce · Alert" color=green fill=dots detail="ZOrder 10000 · ModalExempt keeps alerts reachable above modals"
    }
  }
  hdg: group "HoverDelayGroup (Virtual Clock)" {
    col gap=1.3 align=stretch {
      cold: box "Cold Trigger Hover" sub="OpenDelay: 400ms (0ms key)" fill=solid detail="Waits full OpenDelay on hover; opens immediately on keyboard focus"
      warm: box "Warm Group Active" sub="300ms SkipDelay -> 0ms" color=cyan accent fill=hatch detail="Instant 0ms handoff across sibling toolbar tooltips while warm"
      leave: box "All Triggers Left" sub="Cooldown expires -> cold" fill=dots detail="Virtual-clock timestamps only; deterministic in uitest"
    }
  }
}

toast.st -> toast.wake "Items(c)" -> toast.aria "expire / dismiss" style=signal accent
hdg.cold -> hdg.warm "Activate(id)" style=signal accent
hdg.warm -> hdg.leave "Deactivate + 300ms" style=dashed
```

::code-group

```go [toaster.go]
store := overlay.UseToastStore(c)

overlay.Toaster(c, store, func(c *ui.Ctx, p overlay.ToastParts) {
	toast := p.Handle.W(ui.Px(300)).PadXY(14, 10).Gap(10).Radius(8).Cross(ui.AlignCenter).
		Bg(ui.Hex(0x0F172A)).Border(ui.Stroke(1, severityColor(p.Item.Spec.Severity)))
	toast.Bind().
		Opacity(p.State.Progress).
		TranslateY(ui.Lerp(c, 10, 0, p.State.Progress))
	toast.Body(func() {
		ui.Col(c).W(ui.Flex(1)).Gap(2).Body(func() {
			ui.Text(c, p.Item.Spec.Title, ui.TextStyle{Size: 13, Weight: 600})
			if p.Item.Spec.Description != "" {
				ui.Text(c, p.Item.Spec.Description, ui.TextStyle{Size: 12}).Fg(ui.Hex(0x94A3B8))
			}
		})
		if !p.Item.Spec.NonDismissible {
			control.Button(c, p.Dismiss, control.ButtonOpts{Label: "Dismiss"}).
				PadXY(6, 4).Radius(4).Body(func() { ui.Text(c, "×", ui.TextStyle{Size: 14}) })
		}
	})
}, overlay.ToasterOpts{Position: overlay.ToastBottomRight, Transition: ui.TransitionDefault()})
```

```go [tooltip_group.go]
overlay.ProvideTooltipGroup(c, focus.HoverDelayOpts{
	OpenDelay: 400 * time.Millisecond,
	SkipDelay: 300 * time.Millisecond,
}, func() {
	shareBtn := control.Button(c, onShare, control.ButtonOpts{Label: "Share"}).
		PadXY(8, 6).Radius(6).Bg(ui.Hex(0x1E293B)).
		Body(func() { ui.Text(c, "Share", ui.TextStyle{Size: 12}) })

	overlay.AttachTooltip(c, shareBtn, func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
		tip := h.PadXY(8, 5).Radius(6).Bg(ui.Hex(0x020617)).Border(ui.Stroke(1, ui.Hex(0x334155)))
		tip.Bind().Opacity(st.Progress)
		tip.Body(func() { ui.Text(c, "Copy shareable link", ui.TextStyle{Size: 12}) })
	}, overlay.TooltipOpts{Label: "Copy shareable link", Transition: ui.TransitionDefault()})
})
```

::

## Building Custom Widgets with `kit/focus`

When authoring your own accessible widgets, reach for `kit/focus`'s co-located `Use*` helpers (retained automatically across rebuilds):

- **`UseRovingController`:** Manages single-`TabIndex(0)` keyboard navigation (`Begin` for dense lists, `BeginVirtual` for O(1)-memory `ui.ForN` lists). Call **`SetActive(i)`** on pointer clicks (or `FocusItem(i, ui.FocusOpts{Quiet: true, PreventScroll: true})` for pointer-driven focus transfers) and bare **`FocusItem(i)`** only for keyboard/AT actions.
- **`UseSelectionModel[T]` / `UseKeyedSelectionModel[T]`:** Single, multi, and Shift-range selection with zero-alloc `IsSelected`, desktop modifier rules (`HandleClick`), `O(1)` dense `int` range selection, and narrow `Version(c)` subscriptions.
- **`Typeahead`, `DismissReason`, and `UseHoverDelayGroup`:** Deterministic event-timestamp prefix cycling (`500 ms` reset), unified dismiss reasons (alias of `ui.DismissReason`), and zero-goroutine hover warmup groups.

See the complete [`kit/focus` Reference](/reference/kit/focus) for all methods and invariants.

## Common Pitfalls

1. **Painting opaque `.Bg(...)` when `st.HasMaterial` is true or double-shadowing when `st.InFlyout` is true:** Inside `RenderContainer`, always guard `.Bg(...)` with `if !st.HasMaterial` and `.Shadow(...)` with `if !st.InFlyout`.
2. **Passing `OpenDelay: 0` without `HasOpenDelay: true`:** Zero durations fall back to defaults (`300 ms` on `HoverCard`, `400 ms` or group delay on `Tooltip`) unless `HasOpenDelay: true` / `HasCloseDelay: true` is set.
3. **Calling `Attach*` across build passes:** Always call `AttachPopover`, `AttachHoverCard`, `AttachTooltip`, `AttachMenu`, or `AttachContextMenu` in the same build pass that created `el`.
4. **Calling bare `roving.FocusItem(i)` in a pointer `OnClick` handler:** Flashes keyboard focus rings on mouse clicks—use `roving.SetActive(i)` or `ui.FocusOpts{Quiet: true, PreventScroll: true}`.
5. **Constructing `NewRovingController` / `NewSelectionModel` / `NewHoverDelayGroup` directly inside a builder:** Wipes active index and anchors on every rebuild; use the `Use*` helpers or store them on your model struct.
