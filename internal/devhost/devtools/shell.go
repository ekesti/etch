package devtools

import (
	"fmt"
	"runtime"
	"time"

	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

func init() {
	RegisterRootRenderer(renderShell)
}

var workbenchTabs = []TabID{
	TabElements,
	TabL1,
	TabPerf,
	TabControls,
	TabVault,
}

func tabTestID(id TabID) string {
	switch id {
	case TabElements:
		return "devtools-tab-elements"
	case TabL1:
		return "devtools-tab-l1"
	case TabPerf:
		return "devtools-tab-perf"
	case TabControls:
		return "devtools-tab-controls"
	case TabVault:
		return "devtools-tab-vault"
	default:
		return "devtools-tab-" + string(id)
	}
}

func tabDisplayLabel(id TabID, compact, ultraCompact bool) string {
	switch id {
	case TabElements:
		if ultraCompact {
			return "L2"
		}
		if compact {
			return "Elem"
		}
		return "Elements"
	case TabL1:
		return "L1"
	case TabPerf:
		if ultraCompact {
			return "Prf"
		}
		return "Perf"
	case TabControls:
		if ultraCompact {
			return "Ctl"
		}
		if compact {
			return "Ctrl"
		}
		return "Controls"
	case TabVault:
		if ultraCompact {
			return "Vlt"
		}
		return "Vault"
	default:
		return string(id)
	}
}

func tabIcon(id TabID) (icon.Def, bool) {
	switch id {
	case TabElements:
		return icon.Layers, true
	case TabL1:
		return icon.Cpu, true
	case TabPerf:
		return icon.Activity, true
	case TabControls:
		return icon.Sliders, true
	case TabVault:
		return icon.Database, true
	default:
		return icon.Def{}, false
	}
}

func mountIcon(m ctl.MountMode) icon.Def {
	switch m {
	case ctl.MountAttachedPanel:
		return icon.PanelRight
	case ctl.MountDetachedWindow:
		return icon.AppWindow
	default:
		return icon.LayoutGrid
	}
}

var mountModes = []ctl.MountMode{
	ctl.MountInWindow,
	ctl.MountAttachedPanel,
	ctl.MountDetachedWindow,
}

func mountShortLabel(m ctl.MountMode) string {
	switch m {
	case ctl.MountInWindow:
		return "In"
	case ctl.MountAttachedPanel:
		return "Wing"
	case ctl.MountDetachedWindow:
		return "Win"
	default:
		return "In"
	}
}

func nextMountMode(cur ctl.MountMode, caps ctl.Capabilities) ctl.MountMode {
	var avail []ctl.MountMode
	for _, m := range mountModes {
		if m == ctl.MountAttachedPanel && !caps.AttachedPanel {
			continue
		}
		avail = append(avail, m)
	}
	if len(avail) == 0 {
		return ctl.MountInWindow
	}
	for i, m := range avail {
		if m == cur {
			return avail[(i+1)%len(avail)]
		}
	}
	return avail[0]
}

func renderShell(c *ui.Ctx, st *Store) {
	if c == nil || st == nil {
		return
	}

	_ = st.Rev.Get(c)
	activeTab := st.ActiveTab.Get(c)
	pickerOn := st.PickerActive.Get(c)
	curMount := st.Mount.Get(c)
	scrubItem := st.ScrubMaxItem.Get(c)
	scrubSpan := st.ScrubMaxSpan.Get(c)
	var jumpFocus JumpFocus
	if st.JumpFocus != nil {
		jumpFocus = st.JumpFocus.Get(c)
	}
	var toastMsg string
	if st.ToastMessage != nil {
		toastMsg = st.ToastMessage.Get(c)
	}

	st.mu.RLock()
	caps := st.Capabilities
	auditLayout := st.AuditLayout
	activeCap := st.ActiveCapture
	env := st.Env
	lastErr := st.LastError
	st.mu.RUnlock()

	scrubActive := scrubItem >= 0 || scrubSpan >= 0

	ui.Col(c).
		Fill().
		Bg(ColPlate).
		Access(ui.Access{
			Role:   input.RoleGroup,
			Label:  "Etch DevTools Workbench",
			TestID: "devtools-workbench",
		}).
		OnKeyDown(func(ev *ui.InputEvent) {
			if ev == nil || ev.Key != input.KeyEscape {
				return
			}
			if st.ScrubMaxItem.Peek() >= 0 || st.ScrubMaxSpan.Peek() >= 0 {
				st.ExitScrub()
				ev.StopPropagation()
				return
			}
			if st.ToastMessage != nil && st.ToastMessage.Peek() != "" {
				st.ToastMessage.Set("")
				ev.StopPropagation()
				return
			}
			if st.JumpFocus != nil && st.JumpFocus.Peek().TargetKey != "" {
				st.JumpFocus.Set(JumpFocus{})
				ev.StopPropagation()
			}
		}).
		Body(func() {
			closeDevTools := func() {
				cfg := st.Mount.Peek()
				if cfg.Mode == "" {
					cfg.Mode = ctl.MountInWindow
				}
				cfg.Open = false
				st.SetMountMode(cfg)
			}
			toggleMods := input.ModCtrl | input.ModShift
			if runtime.GOOS == "darwin" {
				toggleMods = input.ModSuper | input.ModAlt
			}
			ui.OnWindowShortcut(c, input.KeyF12, 0, closeDevTools, ui.ShortcutOpts{AllowInTextInput: true})
			ui.OnWindowShortcut(c, input.KeyI, toggleMods, closeDevTools, ui.ShortcutOpts{AllowInTextInput: true})
			ui.OnWindowShortcut(c, input.KeyW, input.ModPrimary, closeDevTools)
			ui.OnWindowShortcut(c, input.KeyC, input.ModPrimary|input.ModShift, func() {
				st.TogglePicker(!st.PickerActive.Peek())
			})
			ui.OnWindowShortcut(c, input.KeyR, input.ModPrimary, func() {
				_ = st.RefreshForTab(st.ActiveTab.Peek())
			})
			ui.OnWindowShortcut(c, input.KeyF5, 0, func() {
				_ = st.RefreshForTab(st.ActiveTab.Peek())
			})

			renderWorkbenchHeader(c, st, activeTab, pickerOn, curMount, caps, auditLayout, env)
			HairlineH(c)

			bannerSpec := ui.PresenceTransition(ui.TransitionSpec{
				Duration: 140 * time.Millisecond,
				Bezier:   [4]float32{0.22, 1, 0.36, 1},
			})
			bannerSpec.From = ui.PresenceVisual{}.Opacity(0).TranslateY(12)
			hasJumpBanner := jumpFocus.SourceLabel != "" && jumpFocus.TargetKey != "" && jumpFocus.BackTab != ""
			var scrubMsg string
			if scrubActive {
				if scrubSpan >= 0 {
					scrubMsg = fmt.Sprintf("SCRUBBING Cap #%d · Span #%d (Frozen)", activeCap.CaptureID, scrubSpan)
				} else {
					scrubMsg = fmt.Sprintf("SCRUBBING Cap #%d · Item 0..%d (Frozen)", activeCap.CaptureID, scrubItem)
				}
			}

			ui.ZStack(c).
				W(ui.Fill).
				H(ui.Flex(1)).
				MinH(ui.Px(0)).
				Clip(ui.ClipRect).
				Body(func() {
					ui.Box(c).
						Fill().
						Bg(ColPlate).
						Clip(ui.ClipRect).
						Body(func() {
							ui.Key(c, activeTab, func() {
								switch activeTab {
								case TabElements:
									renderElementsTab(c, st)
								case TabL1:
									RenderL1Tab(c, st)
								case TabPerf:
									RenderPerfTab(c, st)
								case TabControls:
									renderControlsTab(c, st)
								case TabVault:
									renderVaultTab(c, st)
								default:
									renderElementsTab(c, st)
								}
							})
						})

					// Floating banner dock at bottom-center: animated Presence pills never shift viewport layout.
					ui.Col(c).
						Fill().
						ZOrder(25).
						PassThrough().
						Align(ui.AlignEnd, ui.AlignCenter).
						PadXY(10, 10).
						Gap(6).
						Body(func() {
							ui.Presence(c, lastErr != "", bannerSpec, func(c *ui.Ctx, _ ui.PresenceState) {
								DevStatusBanner(
									c,
									icon.AlertTriangle,
									lastErr,
									ColCoral,
									ColCoralFill.WithAlpha(0.95),
									"devtools-error-banner",
									"", "", nil,
									"Dismiss error",
									"devtools-dismiss-err",
									func() {
										st.mu.Lock()
										st.LastError = ""
										st.mu.Unlock()
										st.bump()
									},
								).
									MaxW(ui.Px(460))
							})

							ui.Presence(c, toastMsg != "", bannerSpec, func(c *ui.Ctx, _ ui.PresenceState) {
								DevStatusBanner(
									c,
									icon.Check,
									toastMsg,
									ColEmerald,
									ColEmeraldFill.WithAlpha(0.95),
									"devtools-toast-banner",
									"", "", nil,
									"Dismiss notification",
									"devtools-toast-dismiss",
									func() {
										if st.ToastMessage != nil {
											st.ToastMessage.Set("")
										}
									},
								).
									MaxW(ui.Px(460))
							})

							ui.Presence(c, hasJumpBanner, bannerSpec, func(c *ui.Ctx, _ ui.PresenceState) {
								DevStatusBanner(
									c,
									icon.RotateCcw,
									"From "+jumpFocus.SourceLabel,
									ColIce,
									ColIceFill.WithAlpha(0.95),
									"devtools-jump-banner",
									"Back",
									"devtools-jump-back",
									func() {
										st.ReturnFromJump()
									},
									"Dismiss jump context",
									"devtools-jump-dismiss",
									func() {
										if st.JumpFocus != nil {
											st.JumpFocus.Set(JumpFocus{})
										}
									},
								).
									MaxW(ui.Px(460))
							})

							ui.Presence(c, scrubActive, bannerSpec, func(c *ui.Ctx, _ ui.PresenceState) {
								DevStatusBanner(
									c,
									icon.Film,
									scrubMsg,
									ColAmber,
									ColAmberFill.WithAlpha(0.95),
									"devtools-scrub-banner",
									"Exit to Live",
									"devtools-scrub-exit-banner",
									func() {
										st.ExitScrub()
									},
									"", "", nil,
								).
									MaxW(ui.Px(460))
							})
						})
				})
		})
}

func renderWorkbenchHeader(
	c *ui.Ctx,
	st *Store,
	activeTab TabID,
	pickerOn bool,
	curMount ctl.MountConfig,
	caps ctl.Capabilities,
	auditLayout ctl.AuditLayoutResult,
	env EnvState,
) {
	ui.Box(c).
		W(ui.Fill).
		H(ui.Px(HeaderH)).
		Bg(ColChrome).
		Body(func() {
			devResponsive(c, func(c *ui.Ctx, w, _ float32) {
				_ = st.Rev.Get(c)
				activeTab = st.ActiveTab.Get(c)
				pickerOn = st.PickerActive.Get(c)
				curMount = st.Mount.Get(c)
				st.mu.RLock()
				caps = st.Capabilities
				auditLayout = st.AuditLayout
				warnCount := max(len(st.Warnings.Warnings), int(st.Warnings.Total))
				ctlCount := len(st.CtlHistory)
				env = st.Env
				st.mu.RUnlock()

				ultraCompact := w < 380
				compact := w < 540
				showPickLabel := w >= 620
				showRTL := w >= 520
				showTabIcons := w >= 540
				issueCount := len(auditLayout.Issues) + warnCount

				hdrPadX := float32(8)
				hdrGap := float32(6)
				leftGap := float32(6)
				rightGap := float32(4)
				if ultraCompact {
					hdrPadX = 5
					hdrGap = 4
					leftGap = 3
					rightGap = 2
				}

				ui.Row(c).
					Fill().
					PadXY(hdrPadX, 0).
					Gap(hdrGap).
					Align(ui.AlignSpaceBetween, ui.AlignCenter).
					Bg(ColChrome).
					Body(func() {
						// Left cluster: Inspect picker | hairline | Starfield Icon Underline Tabs via nav.Tabs.
						ui.Row(c).
							W(ui.Flex(1)).
							H(ui.Fill).
							Gap(leftGap).
							Cross(ui.AlignCenter).
							Shrink(1).
							Clip(ui.ClipRect).
							Body(func() {
								pickLbl := ""
								if showPickLabel {
									pickLbl = "Inspect"
								}
								DevButton(c, pickLbl, BtnToggle, DevButtonOpts{
									Icon:         icon.Crosshair,
									HasIcon:      true,
									Compact:      true,
									Active:       pickerOn,
									Accent:       ColIce,
									Fill:         ColIceFill,
									TestID:       "devtools-pick-toggle",
									AriaLabel:    "Toggle element picker",
									KeyShortcuts: InspectorShortcutLabel(runtime.GOOS),
								}, func() {
									st.TogglePicker(!pickerOn)
								})

								ToolbarDivider(c)

								tabGap := float32(2)
								if ultraCompact {
									tabGap = 1
								}
								nav.Tabs(c, st.ActiveTab, workbenchTabs, func(c *ui.Ctx, api nav.TabsAPI[TabID]) {
									api.TabList(c, func(renderTabItems func(func(c *ui.Ctx, h ui.Node, item TabID, ts nav.TabState))) {
										renderTabItems(func(c *ui.Ctx, h ui.Node, tab TabID, ts nav.TabState) {
											lbl := tabDisplayLabel(tab, compact, ultraCompact)
											ico, hasIco := tabIcon(tab)
											if !showTabIcons {
												hasIco = false
											}
											badge := ""
											if tab == TabControls && !compact {
												if issueCount > 0 {
													badge = fmt.Sprintf("%d", issueCount)
												} else if ctlCount > 0 {
													badge = fmt.Sprintf("%d", ctlCount)
												}
											}
											ui.Key(c, "tab-body", func() {
												StyleUnderlineTabHandle(c, h, lbl, ico, hasIco, ts.Selected, ColIce, badge, compact)
											})
										})
									}).H(ui.Fill).Gap(tabGap).Cross(ui.AlignCenter).Shrink(1)
								}, nav.TabsOpts[TabID]{
									Orientation: focus.Horizontal,
									Activation:  nav.TabAutomatic,
									ItemLabel: func(t TabID) string {
										return tabDisplayLabel(t, compact, ultraCompact)
									},
									ItemTestID: tabTestID,
									Label:      "Workbench tabs",
									TestID:     "devtools-tabs",
									OnChange: func(t TabID) {
										st.SetTab(t)
									},
								})
							})

						// Right cluster inside L3 nav.Toolbar: Warn badge | RTL | Mount cycle | Refresh | Close.
						nav.Toolbar(c, func(tb *nav.ToolbarScope) {
							if warnCount > 0 {
								ui.Key(c, "warn-badge", func() {
									warnLbl := fmt.Sprintf("Warn %d", warnCount)
									if ultraCompact {
										warnLbl = fmt.Sprintf("!%d", warnCount)
									}
									tb.Item(DevButton(c, warnLbl, BtnToggle, DevButtonOpts{
										Icon:      icon.AlertTriangle,
										HasIcon:   !ultraCompact,
										Compact:   true,
										Active:    true,
										Accent:    ColAmber,
										Fill:      ColAmberFill,
										TestID:    "devtools-header-warn-badge",
										AriaLabel: fmt.Sprintf("Open %d L2 warnings", warnCount),
									}, func() {
										st.JumpToWarnings("Header")
									}))
								})
							}
							if showRTL {
								ui.Key(c, "rtl", func() {
									tb.Item(DevButton(c, "RTL", BtnToggle, DevButtonOpts{
										Compact:   true,
										Active:    env.RightToLeft,
										Accent:    ColIce,
										Fill:      ColIceFill,
										TestID:    "devtools-rtl-toggle",
										AriaLabel: "Toggle RTL layout",
									}, func() {
										st.SetEnvToggle("rtl", !env.RightToLeft)
									}))
								})
							}

							mMode := curMount.Mode
							if mMode == "" {
								mMode = ctl.MountInWindow
							}
							mLbl := mountShortLabel(mMode)
							if ultraCompact {
								mLbl = ""
							}
							tb.Item(DevButton(c, mLbl, BtnSecondary, DevButtonOpts{
								Icon:      mountIcon(mMode),
								HasIcon:   true,
								Compact:   true,
								TestID:    "devtools-mount-cycle",
								AriaLabel: "Cycle DevTools mount mode",
							}, func() {
								next := nextMountMode(mMode, caps)
								st.SetMountMode(ctl.MountConfig{
									Mode:   next,
									Edge:   curMount.Edge,
									Open:   true,
									Width:  curMount.Width,
									Height: curMount.Height,
								})
							}))

							tb.Separator(c).W(ui.Px(1)).H(ui.Px(16)).Bg(ColHairline)

							tb.Item(DevIconButton(c, icon.Refresh, BtnQuiet, DevButtonOpts{
								Compact:      true,
								TestID:       "devtools-refresh-btn",
								AriaLabel:    "Refresh telemetry",
								KeyShortcuts: RefreshShortcutKeyShortcuts(runtime.GOOS),
							}, func() {
								_ = st.RefreshForTab(activeTab)
							}))

							tb.Item(DevIconButton(c, icon.Close, BtnQuiet, DevButtonOpts{
								Compact:      true,
								TestID:       "devtools-close",
								AriaLabel:    "Close DevTools",
								KeyShortcuts: DevToolsToggleKeyShortcuts(runtime.GOOS),
							}, func() {
								cfg := curMount
								if cfg.Mode == "" {
									cfg.Mode = ctl.MountInWindow
								}
								cfg.Open = false
								st.SetMountMode(cfg)
							}))
						}, nav.ToolbarOpts{
							Orientation: focus.Horizontal,
							Label:       "Workbench actions",
							TestID:      "devtools-header-actions",
						}).H(ui.Fill).Gap(rightGap).Align(ui.AlignEnd, ui.AlignCenter).Clip(ui.ClipRect)
					})
			})
		})
}

var (
	renderControlsTab = func(c *ui.Ctx, st *Store) {
		ui.Box(c).Fill().Center().Body(func() {
			ui.Text(c, "Controls tab loading…", StyleMuted()).Fg(ColTextMuted)
		})
	}
	renderVaultTab = func(c *ui.Ctx, st *Store) {
		ui.Box(c).Fill().Center().Body(func() {
			ui.Text(c, "Vault tab loading…", StyleMuted()).Fg(ColTextMuted)
		})
	}
)
