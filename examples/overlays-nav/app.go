package main

import (
	"fmt"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/ui"
)

type WorkspaceTab string

const (
	TabOverview  WorkspaceTab = "Overview"
	TabOverlays  WorkspaceTab = "Overlays"
	TabInspector WorkspaceTab = "Activity"
)

type DensityMode string

const (
	DensityCompact  DensityMode = "Compact"
	DensityCozy     DensityMode = "Cozy"
	DensitySpacious DensityMode = "Spacious"
)

var (
	allTabs      = []WorkspaceTab{TabOverview, TabOverlays, TabInspector}
	allDensities = []DensityMode{DensityCompact, DensityCozy, DensitySpacious}
	sidebarItems = []string{"Home", "Projects", "Design System", "Releases", "Settings"}
	quickPicks   = []string{"New Document", "Open Command Palette", "Toggle Inspector", "Export Snapshot"}
)

type navPalette struct {
	bg, surface, elevated, border, text, muted, accent, danger, success, warning ui.Color
}

func themePalette(dark bool) navPalette {
	if dark {
		return navPalette{
			bg:       ui.Hex(0x0B1120),
			surface:  ui.Hex(0x111827),
			elevated: ui.Hex(0x1E293B),
			border:   ui.Hex(0x334155),
			text:     ui.Hex(0xF8FAFC),
			muted:    ui.Hex(0x94A3B8),
			accent:   ui.Hex(0x6366F1),
			danger:   ui.Hex(0xEF4444),
			success:  ui.Hex(0x22C55E),
			warning:  ui.Hex(0xF59E0B),
		}
	}
	return navPalette{
		bg:       ui.Hex(0xF1F5F9),
		surface:  ui.Hex(0xFFFFFF),
		elevated: ui.Hex(0xF8FAFC),
		border:   ui.Hex(0xCBD5E1),
		text:     ui.Hex(0x0F172A),
		muted:    ui.Hex(0x64748B),
		accent:   ui.Hex(0x4F46E5),
		danger:   ui.Hex(0xDC2626),
		success:  ui.Hex(0x16A34A),
		warning:  ui.Hex(0xD97706),
	}
}

// Model holds all navigation, split-pane, overlay, and flyout state.
type Model struct {
	DarkMode      *ui.State[bool]
	ActiveTab     *ui.State[WorkspaceTab]
	ActiveSection *ui.State[string]
	Density       *ui.State[DensityMode]
	ShowInspector *ui.State[bool]
	SplitRatio    *ui.State[float32]
	MainRatio     *ui.State[float32]
	PopoverOpen   *ui.State[bool]
	DialogOpen    *ui.State[bool]
	AlertOpen     *ui.State[bool]
	SheetOpen     *ui.State[bool]
	LastAction    *ui.State[string]
	FlyoutPicked  *ui.State[string]
	Toasts        *overlay.ToastStore
	MainScroll    *ui.ScrollState
	FlyoutBtnRef  *ui.Ref
	activeFlyout  *ui.Flyout
}

// NewModel initializes deterministic state for overlays-nav.
func NewModel() *Model {
	return &Model{
		DarkMode:      ui.NewState(true),
		ActiveTab:     ui.NewState(TabOverview),
		ActiveSection: ui.NewState("Projects"),
		Density:       ui.NewState(DensityCozy),
		ShowInspector: ui.NewState(true),
		SplitRatio:    ui.NewState(float32(0.22)),
		MainRatio:     ui.NewState(float32(0.72)),
		PopoverOpen:   ui.NewState(false),
		DialogOpen:    ui.NewState(false),
		AlertOpen:     ui.NewState(false),
		SheetOpen:     ui.NewState(false),
		LastAction:    ui.NewState("Ready — explore menus, split panes, tooltips, popovers, and dialogs."),
		FlyoutPicked:  ui.NewState(""),
		Toasts:        overlay.NewToastStore(),
		MainScroll:    &ui.ScrollState{},
		FlyoutBtnRef:  &ui.Ref{},
	}
}

func (m *Model) notify(title, desc string, sev overlay.ToastSeverity) {
	m.LastAction.Set(title)
	m.Toasts.Push(overlay.ToastSpec{
		Title:       title,
		Description: desc,
		Severity:    sev,
		Duration:    4 * time.Second,
	})
}

func (m *Model) openQuickPickerFlyout(c *ui.Ctx) {
	if m.activeFlyout != nil {
		m.activeFlyout.Close()
		m.activeFlyout = nil
		return
	}
	anchor := geom.RectF{X: 320, Y: 72, W: 140, H: 32}
	if b, ok := m.FlyoutBtnRef.Bounds(); ok {
		anchor = b
	}
	dark := m.DarkMode.Peek()
	var f *ui.Flyout
	f = c.OpenFlyout(ui.FlyoutSpec{
		Anchor:    anchor,
		Side:      ui.AnchorBottom,
		Align:     ui.AnchorStart,
		Gap:       6,
		Focusable: true,
		Shadow:    true,
		Radius:    10,
		FadeIn:    true,
		MinWidth:  220,
		MaxWidth:  280,
	}, func(fc *ui.Ctx) {
		pal := themePalette(dark)
		ui.Col(fc).W(ui.Px(220)).Bg(pal.elevated).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(6).Gap(2).Body(func() {
			ui.Text(fc, "Quick Picker (Flyout)").FontSize(11).Weight(700).Fg(pal.muted).PadXY(8, 4)
			for _, item := range quickPicks {
				pick := item
				control.Button(fc, func() {
					m.FlyoutPicked.Set(pick)
					m.notify("Flyout: "+pick, "Selected from anchored OS flyout.", overlay.ToastInfo)
					if f != nil {
						f.Close()
					}
				}, control.ButtonOpts{Label: pick, TestID: "flyout-item-" + pick}).
					W(ui.Fill).PadXY(8, 6).Radius(6).Body(func() {
					ui.Text(fc, pick).FontSize(12).Fg(pal.text)
				})
			}
		})
	})
	if f != nil {
		m.activeFlyout = f
		f.OnClosed(func() {
			if m.activeFlyout == f {
				m.activeFlyout = nil
			}
		})
		f.Show(true)
	}
}

func renderMenuItem(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState, pal navPalette) {
	if item.Kind == overlay.MenuSeparator {
		h.W(ui.Fill).H(ui.Px(1)).Bg(pal.border).PadXY(0, 2)
		return
	}
	bg := ui.Color{}
	fg := pal.text
	if st.Highlighted || st.Focused {
		bg = pal.accent
		fg = ui.Hex(0xFFFFFF)
	}
	if st.Disabled {
		fg = pal.muted
	}
	prefix := ""
	if item.Kind == overlay.MenuCheckbox && st.Checked {
		prefix = "✓ "
	}
	h.W(ui.Fill).H(ui.Px(28)).Bg(bg).Radius(5).PadXY(10, 0).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
		ui.Text(c, prefix+item.Label).FontSize(12).Fg(fg)
		if item.Shortcut != "" {
			ui.Text(c, item.Shortcut).FontSize(11).Fg(pal.muted)
		}
	})
}

func renderTooltipBubble(c *ui.Ctx, h ui.Node, st overlay.OverlayState, msg string, pal navPalette) {
	h.Bg(pal.elevated).Radius(6).Border(ui.Stroke(1, pal.border)).PadXY(8, 5).
		Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.3), Blur: 10, OffsetY: 3}).
		Body(func() {
			ui.Text(c, msg).FontSize(11).Fg(pal.text)
		})
	h.Bind().Opacity(st.Progress)
}

// Root builds the Overlays, Split Panes & Navigation showcase UI.
func Root(c *ui.Ctx, m *Model) {
	if m == nil {
		m = ui.Use[Model](c, func(dst *Model) { *dst = *NewModel() })
	}

	dark := m.DarkMode.Get(c)
	pal := themePalette(dark)
	showInsp := m.ShowInspector.Get(c)
	section := m.ActiveSection.Get(c)
	density := m.Density.Get(c)
	pad := float32(14)
	if density == DensityCompact {
		pad = 8
	} else if density == DensitySpacious {
		pad = 22
	}

	overlay.ProvideTooltipGroup(c, focus.HoverDelayOpts{OpenDelay: 250 * time.Millisecond, CloseDelay: 100 * time.Millisecond}, func() {
		ui.Col(c).Size(ui.Fill, ui.Fill).Bg(pal.bg).Body(func() {
			// MenuBar.
			sections := []overlay.MenuBarSection{
				{
					ID:    "file",
					Label: "File",
					Items: []overlay.MenuItem{
						{ID: "new", Label: "New Workspace", Shortcut: "⌘N", OnSelect: func() { m.notify("Created workspace", "New workspace initialized.", overlay.ToastSuccess) }},
						{ID: "open-dlg", Label: "Open Settings Dialog...", Shortcut: "⌘,", OnSelect: func() { m.DialogOpen.Set(true) }},
						{ID: "sep1", Kind: overlay.MenuSeparator},
						{ID: "alert", Label: "Delete Workspace...", OnSelect: func() { m.AlertOpen.Set(true) }},
					},
				},
				{
					ID:    "view",
					Label: "View",
					Items: []overlay.MenuItem{
						{ID: "inspector", Kind: overlay.MenuCheckbox, Label: "Show Inspector", Checked: showInsp, OnSelect: func() { m.ShowInspector.Set(!m.ShowInspector.Peek()) }},
						{ID: "dark", Kind: overlay.MenuCheckbox, Label: "Dark Theme", Checked: dark, OnSelect: func() { m.DarkMode.Set(!m.DarkMode.Peek()) }},
						{ID: "sep2", Kind: overlay.MenuSeparator},
						{ID: "sheet", Label: "Open Details Sheet", OnSelect: func() { m.SheetOpen.Set(true) }},
					},
				},
				{
					ID:    "help",
					Label: "Help",
					Items: []overlay.MenuItem{
						{ID: "toast", Label: "Send Test Toast", OnSelect: func() { m.notify("Hello from MenuBar!", "Modal-exempt toast notification.", overlay.ToastInfo) }},
					},
				},
			}
			ui.Row(c).W(ui.Fill).H(ui.Px(34)).Bg(pal.surface).Border(ui.Border{Sides: [4]float32{0, 0, 1, 0}, Color: pal.border}).PadXY(10, 0).Cross(ui.AlignCenter).Gap(12).Body(func() {
				ui.Text(c, "Etch Workspace").FontSize(13).Weight(700).Fg(pal.accent)
				overlay.MenuBar(c, sections, func(c *ui.Ctx, p overlay.MenuBarTriggerParts) {
					bg := ui.Color{}
					if p.Open {
						bg = pal.elevated
					}
					p.Handle.Bg(bg).Radius(5).PadXY(10, 4).Center().Body(func() {
						ui.Text(c, p.Section.Label).FontSize(12).Fg(pal.text)
					})
				}, func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
					renderMenuItem(c, h, item, st, pal)
				}, overlay.MenuBarOpts{Label: "Application menu", TestID: "menu-bar"})
				ui.Spacer(c)
				ui.Text(c, m.LastAction.Get(c)).FontSize(11).Fg(pal.muted).Truncate(ui.TruncateEnd)
			})

			// Toolbar with Breadcrumb, Attached Tooltip, Attached Popover, Flyout trigger, Segmented density control.
			ui.Row(c).W(ui.Fill).Bg(pal.surface).Border(ui.Border{Sides: [4]float32{0, 0, 1, 0}, Color: pal.border}).PadXY(12, 8).Gap(12).Cross(ui.AlignCenter).Body(func() {
				trail := []string{"Workspace", section, string(m.ActiveTab.Get(c))}
				nav.Breadcrumb(c, trail, func(c *ui.Ctx, h ui.Node, item string, st nav.BreadcrumbItemState) {
					fg := pal.muted
					wt := 400
					if st.IsCurrent {
						fg = pal.text
						wt = 600
					}
					h.PadXY(4, 2).Radius(4).Body(func() {
						ui.Text(c, item).FontSize(12).Weight(wt).Fg(fg)
					})
				}, nav.BreadcrumbOpts[string]{
					TestID: "breadcrumb",
					OnNavigate: func(item string, idx int) {
						if idx == 0 {
							m.ActiveSection.Set("Home")
						} else if idx == 1 {
							m.ActiveTab.Set(TabOverview)
						}
					},
					RenderSeparator: func(c *ui.Ctx, _ int) {
						ui.Text(c, "/").FontSize(12).Fg(pal.muted)
					},
				}).Gap(4).Cross(ui.AlignCenter)

				ui.Spacer(c)

				nav.Toolbar(c, func(tb *nav.ToolbarScope) {
					// AttachTooltip button.
					inspBtn := tb.Item(control.Button(c, func() {
						m.ShowInspector.Set(!m.ShowInspector.Peek())
					}, control.ButtonOpts{Label: "Toggle Inspector", TestID: "btn-toggle-inspector"}).
						Bg(pal.elevated).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(10, 5).Center().Body(func() {
						lbl := "Show Inspector"
						if showInsp {
							lbl = "Hide Inspector"
						}
						ui.Text(c, lbl).FontSize(12).Fg(pal.text)
					}))
					overlay.AttachTooltip(c, inspBtn, func(c *ui.Ctx, h ui.Node, st overlay.OverlayState) {
						renderTooltipBubble(c, h, st, "Collapse or expand the right inspector pane", pal)
					}, overlay.TooltipOpts{Label: "Toggle inspector tooltip"})

					// AttachPopover button.
					popBtn := tb.Item(ui.Row(c).TestID("btn-popover").Bg(pal.elevated).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(10, 5).Center().Body(func() {
						ui.Text(c, "Popover ▾").FontSize(12).Fg(pal.text)
					}))
					overlay.AttachPopover(c, popBtn, m.PopoverOpen, func(c *ui.Ctx, p overlay.PopoverContent) {
						p.Handle.W(ui.Px(230)).Bg(pal.elevated).Radius(8).Border(ui.Stroke(1, pal.border)).PadAll(12).Gap(8).
							Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 4}).
							Body(func() {
								ui.Text(c, "Anchored Popover").FontSize(13).Weight(700).Fg(pal.text)
								ui.Text(c, "Click outside or press Escape to dismiss.").FontSize(11).Fg(pal.muted)
								control.Button(c, p.Close, control.ButtonOpts{Label: "Done", TestID: "btn-popover-close"}).
									Bg(pal.accent).Radius(5).PadXY(10, 5).Center().Body(func() {
									ui.Text(c, "Close").FontSize(11).Weight(600).Fg(ui.Hex(0xFFFFFF))
								})
							})
						p.Handle.Bind().Opacity(p.State.Progress)
					}, overlay.PopoverOpts{Label: "Quick options popover"})

					// Anchored OS Flyout picker button.
					tb.Item(control.Button(c, func() {
						m.openQuickPickerFlyout(c)
					}, control.ButtonOpts{Label: "Open Flyout Picker", TestID: "btn-flyout"}).
						Ref(m.FlyoutBtnRef).Bg(pal.accent).Radius(6).PadXY(10, 5).Center().Body(func() {
						ui.Text(c, "Quick Picker").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
					}))

					tb.Separator(c).Size(ui.Px(1), ui.Px(20)).Bg(pal.border)

					// Segmented density control.
					nav.Segmented(c, m.Density, allDensities, func(c *ui.Ctx, sp nav.SegmentedParts[DensityMode]) {
						sp.Root.Bg(pal.elevated).Radius(6).PadAll(2).Gap(2).Body(func() {
							if sp.HasIndicator {
								sp.Indicator().Bg(pal.accent).Radius(5)
							}
							sp.RenderItems(func(c *ui.Ctx, h ui.Node, item DensityMode, st nav.SegmentedItemState) {
								fg := pal.muted
								if st.Selected {
									fg = ui.Hex(0xFFFFFF)
								}
								h.PadXY(8, 4).Radius(5).Center().Body(func() {
									ui.Text(c, string(item)).FontSize(11).Weight(600).Fg(fg)
								})
							})
						})
					}, nav.SegmentedOpts[DensityMode]{Label: "Density", TestID: "segmented-density"})
				}, nav.ToolbarOpts{Label: "Workspace toolbar", TestID: "toolbar"}).Gap(8).Cross(ui.AlignCenter)
			})

			// Outer SplitPane: Sidebar | (Main + optional Inspector).
			pane.SplitPane(c, m.SplitRatio, func(c *ui.Ctx, h ui.Node) {
				// Left Sidebar.
				h.H(ui.Fill).Bg(pal.surface).PadAll(10).Gap(4).Body(func() {
					ui.Text(c, "NAVIGATION").FontSize(10).Weight(700).Fg(pal.muted).PadXY(8, 4)
					for _, item := range sidebarItems {
						sec := item
						active := sec == section
						bg := ui.Color{}
						fg := pal.muted
						if active {
							bg = pal.elevated
							fg = pal.accent
						}
						control.Button(c, func() {
							m.ActiveSection.Set(sec)
							m.LastAction.Set("Switched to " + sec)
						}, control.ButtonOpts{Label: sec, TestID: "sidebar-" + sec}).
							W(ui.Fill).Bg(bg).Radius(6).PadXY(10, 7).Body(func() {
							ui.Text(c, sec).FontSize(12).Weight(func() int {
								if active {
									return 600
								}
								return 400
							}()).Fg(fg)
						})
					}
					ui.Spacer(c)
					control.Button(c, func() {
						m.notify("Toast pushed!", "Visible even when a modal Dialog is open.", overlay.ToastSuccess)
					}, control.ButtonOpts{Label: "Push Toast", TestID: "btn-toast"}).
						W(ui.Fill).Bg(pal.elevated).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(10, 7).Center().Body(func() {
						ui.Text(c, "Push Toast").FontSize(12).Fg(pal.text)
					})
				})
			}, func(c *ui.Ctx, h ui.Node) {
				// Right side: Main workspace + collapsible inspector SplitPane.
				if !showInsp {
					h.H(ui.Fill).Body(func() {
						renderMainWorkspace(c, m, pal, pad)
					})
					return
				}
				h.H(ui.Fill).Body(func() {
					pane.SplitPane(c, m.MainRatio, func(c *ui.Ctx, mh ui.Node) {
						mh.H(ui.Fill).Body(func() {
							renderMainWorkspace(c, m, pal, pad)
						})
					}, func(c *ui.Ctx, ih ui.Node) {
						ih.H(ui.Fill).Bg(pal.surface).PadAll(12).Gap(10).Body(func() {
							ui.Row(c).W(ui.Fill).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
								ui.Text(c, "Inspector").FontSize(13).Weight(700).Fg(pal.text)
								control.Button(c, func() { m.ShowInspector.Set(false) }, control.ButtonOpts{Label: "Close inspector", TestID: "btn-close-inspector"}).
									PadXY(6, 2).Radius(4).Bg(pal.elevated).Body(func() {
									ui.Text(c, "×").FontSize(13).Fg(pal.muted)
								})
							})
							ui.Box(c).W(ui.Fill).H(ui.Px(1)).Bg(pal.border)
							ui.Text(c, "Section: "+section).FontSize(12).Fg(pal.text)
							ui.Text(c, "Density: "+string(density)).FontSize(12).Fg(pal.muted)
							ui.Text(c, fmt.Sprintf("Sidebar split: %.0f%%", m.SplitRatio.Get(c)*100)).FontSize(12).Fg(pal.muted)
							if picked := m.FlyoutPicked.Get(c); picked != "" {
								ui.Text(c, "Last Flyout pick: "+picked).FontSize(12).Fg(pal.accent)
							}
							ui.Spacer(c)
							control.Button(c, func() { m.SheetOpen.Set(true) }, control.ButtonOpts{Label: "Open Sheet", TestID: "btn-sheet"}).
								W(ui.Fill).Bg(pal.elevated).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(10, 7).Center().Body(func() {
								ui.Text(c, "Open Details Sheet").FontSize(12).Fg(pal.text)
							})
						})
					}, func(c *ui.Ctx, sh ui.Node, st pane.SashState) {
						col := pal.border
						if st.Hovered || st.Dragging {
							col = pal.accent
						}
						sh.Bg(col)
					}, pane.SplitPaneOpts{MinFirst: 260, MinSecond: 180, SashSize: 4, Collapsible: true, Label: "Inspector split", TestID: "split-inspector"}).H(ui.Fill).W(ui.Fill)
				})
			}, func(c *ui.Ctx, sh ui.Node, st pane.SashState) {
				col := pal.border
				if st.Hovered || st.Dragging {
					col = pal.accent
				}
				sh.Bg(col)
			}, pane.SplitPaneOpts{MinFirst: 140, MinSecond: 320, SashSize: 4, Label: "Sidebar split", TestID: "split-sidebar"}).W(ui.Fill).H(ui.Flex(1))
		})
	})

	// Modal Dialog.
	overlay.Dialog(c, m.DialogOpen, func(c *ui.Ctx, d overlay.DialogParts) {
		d.Backdrop.Bg(ui.RGBA(0, 0, 0, 0.55)).Center().Body(func() {
			d.Panel.W(ui.Px(400)).Bg(pal.elevated).Radius(12).Border(ui.Stroke(1, pal.border)).PadAll(20).Gap(12).
				Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.45), Blur: 24, OffsetY: 8}).Body(func() {
				ui.Text(c, "Workspace Settings").FontSize(16).Weight(700).Fg(pal.text)
				ui.Text(c, "This modal dialog traps keyboard focus and dims the backdrop. Toasts pushed via Toaster remain interactive above it (ModalExempt).").FontSize(12).Fg(pal.muted)
				ui.Row(c).Gap(8).Justify(ui.AlignEnd).Body(func() {
					control.Button(c, func() {
						m.notify("Toast over modal!", "ModalExempt keeps notifications live.", overlay.ToastInfo)
					}, control.ButtonOpts{Label: "Show Toast", TestID: "btn-dialog-toast"}).
						Bg(pal.surface).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(12, 7).Body(func() {
						ui.Text(c, "Test Toast").FontSize(12).Fg(pal.text)
					})
					control.Button(c, d.Close, control.ButtonOpts{Label: "Close Dialog", TestID: "btn-dialog-close"}).
						Bg(pal.accent).Radius(6).PadXY(14, 7).Body(func() {
						ui.Text(c, "Done").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
					})
				})
			})
		})
		d.Backdrop.Bind().Opacity(d.State.Progress)
	}, overlay.DialogOpts{Label: "Workspace Settings", TestID: "modal-dialog"})

	// Destructive AlertDialog.
	overlay.AlertDialog(c, m.AlertOpen, func(c *ui.Ctx, d overlay.DialogParts) {
		d.Backdrop.Bg(ui.RGBA(0, 0, 0, 0.6)).Center().Body(func() {
			d.Panel.W(ui.Px(360)).Bg(pal.elevated).Radius(12).Border(ui.Stroke(1, pal.danger)).PadAll(20).Gap(12).Body(func() {
				ui.Text(c, "Delete Workspace?").FontSize(16).Weight(700).Fg(pal.danger)
				ui.Text(c, "Outside clicks are ignored on AlertDialog. Confirm or cancel explicitly.").FontSize(12).Fg(pal.muted)
				ui.Row(c).Gap(8).Justify(ui.AlignEnd).Body(func() {
					control.Button(c, d.Close, control.ButtonOpts{Label: "Cancel", TestID: "btn-alert-cancel"}).
						Bg(pal.surface).Border(ui.Stroke(1, pal.border)).Radius(6).PadXY(12, 7).Body(func() {
						ui.Text(c, "Cancel").FontSize(12).Fg(pal.text)
					})
					control.Button(c, func() {
						d.Close()
						m.notify("Confirmed delete", "Simulated destructive action completed.", overlay.ToastWarning)
					}, control.ButtonOpts{Label: "Confirm Delete", TestID: "btn-alert-confirm"}).
						Bg(pal.danger).Radius(6).PadXY(12, 7).Body(func() {
						ui.Text(c, "Delete").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
					})
				})
			})
		})
		d.Backdrop.Bind().Opacity(d.State.Progress)
	}, overlay.DialogOpts{Label: "Delete Workspace", TestID: "alert-dialog"})

	// Right-docked Sheet drawer.
	overlay.Sheet(c, m.SheetOpen, overlay.SheetRight, func(c *ui.Ctx, d overlay.DialogParts) {
		d.Backdrop.Bg(ui.RGBA(0, 0, 0, 0.45)).Bind().Opacity(d.State.Progress)
		d.Panel.W(ui.Px(300)).Bg(pal.elevated).Border(ui.Border{Sides: [4]float32{0, 0, 0, 1}, Color: pal.border}).PadAll(18).Gap(12).Body(func() {
			ui.Row(c).W(ui.Fill).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
				ui.Text(c, "Details Sheet").FontSize(16).Weight(700).Fg(pal.text)
				control.Button(c, d.Close, control.ButtonOpts{Label: "Close Sheet", TestID: "btn-sheet-close"}).
					Bg(pal.accent).Radius(6).PadXY(12, 6).Center().Body(func() {
					ui.Text(c, "Close").FontSize(12).Weight(600).Fg(ui.Hex(0xFFFFFF))
				})
			})
			ui.Text(c, "Edge-docked drawer powered by overlay.Sheet.").FontSize(12).Fg(pal.muted)
		})
	}, overlay.DialogOpts{Label: "Details Sheet", TestID: "sheet-drawer"})

	// Modal-exempt Toaster (default NoModalExempt: false).
	overlay.Toaster(c, m.Toasts, func(c *ui.Ctx, p overlay.ToastParts) {
		stripe := pal.accent
		switch p.Item.Spec.Severity {
		case overlay.ToastSuccess:
			stripe = pal.success
		case overlay.ToastWarning:
			stripe = pal.warning
		case overlay.ToastError:
			stripe = pal.danger
		}
		p.Handle.W(ui.Px(290)).Bg(pal.elevated).Radius(8).Border(ui.Stroke(1, stripe)).PadAll(12).Gap(4).
			Shadow(ui.Shadow{Color: ui.RGBA(0, 0, 0, 0.35), Blur: 14, OffsetY: 4}).
			Body(func() {
				ui.Row(c).W(ui.Fill).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
					ui.Text(c, p.Item.Spec.Title).FontSize(12).Weight(700).Fg(pal.text)
					control.Button(c, p.Dismiss, control.ButtonOpts{Label: "Dismiss toast"}).
						PadXY(4, 1).Radius(4).Body(func() {
						ui.Text(c, "×").FontSize(12).Fg(pal.muted)
					})
				})
				if p.Item.Spec.Description != "" {
					ui.Text(c, p.Item.Spec.Description).FontSize(11).Fg(pal.muted)
				}
			})
		p.Handle.Bind().Opacity(p.State.Progress)
	}, overlay.ToasterOpts{
		Position: overlay.ToastBottomRight,
		Margin:   ui.EdgeAll(16),
		Gap:      8,
		TestID:   "toaster",
	})
}

func renderMainWorkspace(c *ui.Ctx, m *Model, pal navPalette, pad float32) {
	nav.Tabs(c, m.ActiveTab, allTabs, func(c *ui.Ctx, api nav.TabsAPI[WorkspaceTab]) {
		ui.Col(c).Fill().Bg(pal.bg).PadAll(pad).Gap(12).Body(func() {
			api.TabList(c, func(render func(func(*ui.Ctx, ui.Node, WorkspaceTab, nav.TabState))) {
				render(func(c *ui.Ctx, h ui.Node, item WorkspaceTab, st nav.TabState) {
					bg := ui.Color{}
					fg := pal.muted
					if st.Selected {
						bg = pal.elevated
						fg = pal.text
					}
					h.Bg(bg).Radius(6).PadXY(14, 7).Center().Body(func() {
						ui.Text(c, string(item)).FontSize(12).Weight(600).Fg(fg)
					})
				})
			}).Gap(6).Bg(pal.surface).PadAll(4).Radius(8).Border(ui.Stroke(1, pal.border))

			pane.ScrollArea(c, m.MainScroll, func(c *ui.Ctx) {
				api.Panel(c, TabOverview, func(c *ui.Ctx, h ui.Node, st nav.TabPanelState) {
					h.Bind().Opacity(st.Progress)
					h.W(ui.Fill).Gap(12).Body(func() {
						// Context menu target card.
						ctxCard := ui.Col(c).W(ui.Fill).Bg(pal.surface).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(pad).Gap(6).TestID("context-menu-card").Body(func() {
							ui.Text(c, "Right-Click Context Menu Target").FontSize(14).Weight(700).Fg(pal.text)
							ui.Text(c, "Right-click anywhere on this card (or press Shift+F10) to open AttachContextMenu.").FontSize(12).Fg(pal.muted)
						})
						overlay.AttachContextMenu(c, ctxCard, []overlay.MenuItem{
							{ID: "dup", Label: "Duplicate Card", Shortcut: "⌘D", OnSelect: func() { m.notify("Duplicated card", "Triggered via AttachContextMenu.", overlay.ToastInfo) }},
							{ID: "dlg", Label: "Open Modal Dialog", OnSelect: func() { m.DialogOpen.Set(true) }},
							{ID: "sep", Kind: overlay.MenuSeparator},
							{ID: "del", Label: "Delete...", OnSelect: func() { m.AlertOpen.Set(true) }},
						}, func(c *ui.Ctx, h ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
							renderMenuItem(c, h, item, st, pal)
						}, overlay.ContextMenuOpts{Label: "Card context menu", TestID: "card-context-menu"})

						ui.Row(c).W(ui.Fill).Gap(10).Body(func() {
							for _, act := range []struct {
								title, desc, tid string
								onClick          func()
							}{
								{"Open Modal Dialog", "Focus trap & backdrop", "btn-open-dialog", func() { m.DialogOpen.Set(true) }},
								{"Open Alert Dialog", "Strict confirm dialog", "btn-open-alert", func() { m.AlertOpen.Set(true) }},
								{"Open Side Sheet", "Right-docked drawer", "btn-open-sheet", func() { m.SheetOpen.Set(true) }},
							} {
								a := act
								control.Button(c, a.onClick, control.ButtonOpts{Label: a.title, TestID: a.tid}).
									W(ui.Flex(1)).Bg(pal.surface).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(pad).Body(func() {
									ui.Col(c).Gap(4).Body(func() {
										ui.Text(c, a.title).FontSize(13).Weight(700).Fg(pal.text)
										ui.Text(c, a.desc).FontSize(11).Fg(pal.muted)
									})
								})
							}
						})

						// Tall content to showcase pane.ScrollArea scrollbar.
						for i := 1; i <= 8; i++ {
							ui.Row(c).W(ui.Fill).Bg(pal.surface).Radius(8).Border(ui.Stroke(1, pal.border)).PadXY(14, 10).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
								ui.Text(c, fmt.Sprintf("Scrollable Workspace Item #%d", i)).FontSize(12).Fg(pal.text)
								ui.Text(c, "pane.ScrollArea").FontSize(11).Fg(pal.muted)
							})
						}
					})
				})

				api.Panel(c, TabOverlays, func(c *ui.Ctx, h ui.Node, st nav.TabPanelState) {
					h.Bind().Opacity(st.Progress)
					h.W(ui.Fill).Bg(pal.surface).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(pad).Gap(10).Body(func() {
						ui.Text(c, "Overlay Primitives").FontSize(14).Weight(700).Fg(pal.text)
						ui.Text(c, "• MenuBar: Keyboard-navigable top application bar").FontSize(12).Fg(pal.muted)
						ui.Text(c, "• AttachTooltip: Shared HoverDelayGroup warmup").FontSize(12).Fg(pal.muted)
						ui.Text(c, "• AttachPopover: Anchored floating controls").FontSize(12).Fg(pal.muted)
						ui.Text(c, "• AttachContextMenu: Pointer & Shift+F10 menu").FontSize(12).Fg(pal.muted)
						ui.Text(c, "• Dialog / AlertDialog / Sheet: Focus-trapped portals").FontSize(12).Fg(pal.muted)
						ui.Text(c, "• Toaster: ModalExempt notification stack").FontSize(12).Fg(pal.muted)
						ui.Text(c, "• Ctx.OpenFlyout: Native anchored child OS flyout").FontSize(12).Fg(pal.muted)
					})
				})

				api.Panel(c, TabInspector, func(c *ui.Ctx, h ui.Node, st nav.TabPanelState) {
					h.Bind().Opacity(st.Progress)
					h.W(ui.Fill).Bg(pal.surface).Radius(10).Border(ui.Stroke(1, pal.border)).PadAll(pad).Gap(8).Body(func() {
						ui.Text(c, "Activity Log").FontSize(14).Weight(700).Fg(pal.text)
						ui.Text(c, "Latest action: "+m.LastAction.Get(c)).FontSize(12).Fg(pal.accent)
						if picked := m.FlyoutPicked.Get(c); picked != "" {
							ui.Text(c, "Flyout pick: "+picked).FontSize(12).Fg(pal.success)
						}
					})
				})
			}, pane.ScrollAreaOpts{
				Label: "Workspace scroll area",
				Scrollbar: pane.ScrollbarStyle{
					Enabled:    true,
					ThumbColor: pal.border,
					HoverColor: pal.muted,
					Thickness:  6,
					Radius:     3,
					AutoHide:   false,
				},
			}).W(ui.Fill).H(ui.Flex(1))
		})
	}, nav.TabsOpts[WorkspaceTab]{Label: "Workspace tabs", TestID: "workspace-tabs"})
}
