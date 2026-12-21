package devtools

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

func init() {
	renderControlsTab = renderControlsTabImpl
}

type motionSpeedOption string

const (
	speedPause motionSpeedOption = "pause"
	speed01x   motionSpeedOption = "0.1x"
	speed025x  motionSpeedOption = "0.25x"
	speed1x    motionSpeedOption = "1x"
)

var motionSpeedChoices = []motionSpeedOption{
	speedPause,
	speed01x,
	speed025x,
	speed1x,
}

var envScaleChoices = []string{"1x", "1.5x", "2x"}

type overlayModeSpec struct {
	mode  string
	label string
	color ui.Color
	fill  ui.Color
}

var overlayModes = []overlayModeSpec{
	{mode: "off", label: "Off", color: ColTextMuted, fill: ColWell},
	{mode: "damage", label: "Damage", color: ColCoral, fill: ColCoralFill},
	{mode: "layout", label: "Layout", color: ColViolet, fill: ColVioletFill},
	{mode: "hits", label: "Hits", color: ColIce, fill: ColIceFill},
	{mode: "rebuilds", label: "Rebuilds", color: ColEmerald, fill: ColEmeraldFill},
	{mode: "all", label: "All", color: ColOrange, fill: ColAmberFill},
}

type ctrlNavMem struct {
	bodyY       float32
	warnY       float32
	auditY      float32
	lastJumpRev uint64
}

func renderControlsTabImpl(c *ui.Ctx, st *Store) {
	ctrlScroll := ui.Use[ui.ScrollState](c)
	navMem := ui.Use[ctrlNavMem](c)

	ui.Col(c).Fill().Bg(ColWell).Body(func() {
		devResponsive(c, func(c *ui.Ctx, w, _ float32) {
			_ = st.Rev.Get(c)
			var jumpFocus JumpFocus
			if st.JumpFocus != nil {
				jumpFocus = st.JumpFocus.Get(c)
			}
			showAudit := st.ShowAuditOverlay != nil && st.ShowAuditOverlay.Get(c)
			callsites := st.CallsitesEnabled != nil && st.CallsitesEnabled.Get(c)
			pinCount := st.PinnedFlexCount()
			if st.PinnedFlexRev != nil {
				_ = st.PinnedFlexRev.Get(c)
			}

			st.mu.RLock()
			env := st.Env
			mot := st.Motion
			overlayMode := NormalizeOverlayMask(st.OverlayMask)
			auditIdle := st.AuditIdle
			auditLayout := st.AuditLayout
			auditParity := st.AuditParity
			warnings := st.Warnings
			inputs := st.Inputs.Events
			ctlHistory := append([]CtlActivityEvent(nil), st.CtlHistory...)
			st.mu.RUnlock()

			wide := w >= 480
			warnSpot := jumpFocus.Tab == TabControls && jumpFocus.TargetKey == "controls-warnings"
			auditSpot := jumpFocus.Tab == TabControls && jumpFocus.TargetKey == "controls-audit"
			if (warnSpot || auditSpot) && jumpFocus.Rev != navMem.lastJumpRev {
				navMem.lastJumpRev = jumpFocus.Rev
				targetY := navMem.auditY
				if warnSpot && navMem.warnY > navMem.bodyY {
					targetY = navMem.warnY
				}
				if targetY > navMem.bodyY {
					ctrlScroll.ScrollTo(0, max(targetY-navMem.bodyY, 0))
				}
			}

			pane.ScrollArea(c, ctrlScroll, func(c *ui.Ctx) {
				ui.Col(c).
					W(ui.Fill).
					H(ui.Hug).
					Bg(ColWell).
					PadXY(10, 8).
					Gap(8).
					OnLayout(func(b, _ geom.RectF) {
						navMem.bodyY = float32(b.Y)
					}).
					Body(func() {
						renderCtlActivitySection(c, st, ctlHistory)
						renderEnvSimSection(c, st, env, wide)
						renderMotionClockSection(c, st, mot, auditIdle, wide)
						renderOverlayMaskSection(c, st, overlayMode, showAudit, callsites, pinCount, wide)
						ui.Box(c).W(ui.Fill).H(ui.Hug).OnLayout(func(b, _ geom.RectF) {
							navMem.auditY = float32(b.Y)
						}).Body(func() {
							ui.Col(c).W(ui.Fill).Gap(8).Body(func() {
								if len(warnings.Warnings) > 0 {
									ui.Box(c).W(ui.Fill).H(ui.Hug).OnLayout(func(b, _ geom.RectF) {
										navMem.warnY = float32(b.Y)
									}).Body(func() {
										renderDevWarningsSection(c, st, warnings, warnSpot || auditSpot)
									})
								}
								renderAuditIssuesSection(c, st, auditLayout, auditParity, auditSpot)
							})
						})
						renderInputAttributionSection(c, st, inputs)
					})
			}, pane.ScrollAreaOpts{
				Axes:          ui.ScrollVertical,
				ScrollbarSize: 7,
				Label:         "DevTools controls",
				TestID:        "devtools-controls-scroll",
				RenderVBar:    devScrollVBar,
			}).W(ui.Fill).H(ui.Flex(1)).MinH(ui.Px(0))
		})
	})
}

func renderEnvSimSection(c *ui.Ctx, st *Store, env EnvState, wide bool) {
	scaleStr := "1x"
	switch {
	case math.Abs(env.Scale-2) < 0.2:
		scaleStr = "2x"
	case math.Abs(env.Scale-1.5) < 0.2:
		scaleStr = "1.5x"
	}
	scaleState := ui.UseState(c, scaleStr)
	if scaleState.Peek() != scaleStr {
		scaleState.Set(scaleStr)
	}

	DevCard(c, "ENVIRONMENT OVERRIDES", icon.Sliders, true, func() {
		DevButton(c, "Reset", BtnQuiet, DevButtonOpts{
			Icon:      icon.RotateCcw,
			HasIcon:   true,
			Compact:   true,
			TestID:    "devtools-env-reset",
			AriaLabel: "Reset environment overrides",
		}, func() {
			_ = st.SetEnv("reset")
		})
	}, func() {
		ui.Row(c).W(ui.Fill).H(ui.Px(26)).Gap(8).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
			ui.Text(c, "Display Scale", StyleLabel()).Fg(ColTextStrong).NoWrap()
			DevSegmented(c, scaleState, envScaleChoices,
				func(s string) string { return s },
				nil,
				func(s string) string { return "devtools-env-scale-" + s },
				"devtools-env-scale",
				"Display scale override",
				true,
				func(s string) {
					_ = st.SetEnv("scale=" + strings.TrimSuffix(s, "x"))
				},
			)
		})

		HairlineH(c)

		renderSwitchCell := func(label string, on bool, accent ui.Color, testID, ariaLabel string, onToggle func()) ui.Node {
			return DevSettingRow(c, label, "", func() {
				DevSwitch(c, on, accent, testID, ariaLabel, onToggle)
			}).H(ui.Px(26))
		}

		if wide {
			ui.Key(c, "wide", func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(26)).Gap(14).Body(func() {
					renderSwitchCell("Dark Theme", env.Dark, ColIce, "devtools-env-dark", "Dark Theme", func() {
						st.SetEnvToggle("dark", !env.Dark)
					}).W(ui.Flex(1))
					renderSwitchCell("RTL Layout", env.RightToLeft, ColEmerald, "devtools-env-rtl", "RTL Layout", func() {
						st.SetEnvToggle("rtl", !env.RightToLeft)
					}).W(ui.Flex(1))
				})
				HairlineH(c)
				ui.Row(c).W(ui.Fill).H(ui.Px(26)).Gap(14).Body(func() {
					renderSwitchCell("Hi-Contrast", env.HighContrast, ColAmber, "devtools-env-contrast", "High Contrast", func() {
						st.SetEnvToggle("contrast", !env.HighContrast)
					}).W(ui.Flex(1))
					renderSwitchCell("Reduce Motion", env.ReduceMotion, ColViolet, "devtools-env-motion", "Reduced Motion", func() {
						st.SetEnvToggle("reduced-motion", !env.ReduceMotion)
					}).W(ui.Flex(1))
				})
			})
		} else {
			ui.Key(c, "narrow", func() {
				renderSwitchCell("Dark Theme", env.Dark, ColIce, "devtools-env-dark", "Dark Theme", func() {
					st.SetEnvToggle("dark", !env.Dark)
				})
				HairlineH(c)
				renderSwitchCell("RTL Layout", env.RightToLeft, ColEmerald, "devtools-env-rtl", "RTL Layout", func() {
					st.SetEnvToggle("rtl", !env.RightToLeft)
				})
				HairlineH(c)
				renderSwitchCell("Hi-Contrast", env.HighContrast, ColAmber, "devtools-env-contrast", "High Contrast", func() {
					st.SetEnvToggle("contrast", !env.HighContrast)
				})
				HairlineH(c)
				renderSwitchCell("Reduce Motion", env.ReduceMotion, ColViolet, "devtools-env-motion", "Reduced Motion", func() {
					st.SetEnvToggle("reduced-motion", !env.ReduceMotion)
				})
			})
		}
	})
}

func renderMotionClockSection(c *ui.Ctx, st *Store, mot MotionClockState, auditIdle ctl.AuditIdleResult, wide bool) {
	curSpeed := speed1x
	switch {
	case mot.Paused:
		curSpeed = speedPause
	case mot.TimeScale > 0 && math.Abs(mot.TimeScale-0.1) < 0.03:
		curSpeed = speed01x
	case mot.TimeScale > 0 && math.Abs(mot.TimeScale-0.25) < 0.05:
		curSpeed = speed025x
	}
	speedState := ui.UseState(c, curSpeed)
	if speedState.Peek() != curSpeed {
		speedState.Set(curSpeed)
	}

	statusTxt := fmt.Sprintf("%.2gx · %d active", maxFloat(mot.TimeScale, 1), auditIdle.ActiveChannels)
	statusCol := ColTextMuted
	if mot.Paused {
		statusTxt = fmt.Sprintf("PAUSED · %d active", auditIdle.ActiveChannels)
		statusCol = ColAmber
	}

	DevCard(c, "MOTION CLOCK", icon.Play, true, func() {
		ui.Text(c, statusTxt, StyleMonoSmall()).Fg(statusCol).NoWrap()
	}, func() {
		renderSpeedSeg := func() {
			DevSegmented(c, speedState, motionSpeedChoices,
				func(opt motionSpeedOption) string {
					if opt == speedPause {
						return "Pause"
					}
					return string(opt)
				},
				func(opt motionSpeedOption) (icon.Def, bool) {
					if opt == speedPause {
						return icon.Pause, true
					}
					return icon.Def{}, false
				},
				func(opt motionSpeedOption) string {
					if opt == speedPause {
						return "devtools-motion-Pause"
					}
					return "devtools-motion-" + string(opt)
				},
				"devtools-motion-speed",
				"Motion timescale",
				true,
				func(m motionSpeedOption) {
					if m == speedPause {
						if !mot.Paused {
							_ = st.ToggleMotionPause()
						}
						return
					}
					if mot.Paused {
						_ = st.ToggleMotionPause()
					}
					switch m {
					case speed01x:
						_ = st.SetMotionScale(0.1)
					case speed025x:
						_ = st.SetMotionScale(0.25)
					case speed1x:
						_ = st.SetMotionScale(1.0)
					}
				},
			)
		}
		renderMotActs := func() {
			DevButton(c, "+16ms", BtnSecondary, DevButtonOpts{
				Icon:      icon.StepForward,
				HasIcon:   true,
				Compact:   true,
				TestID:    "devtools-motion-step",
				AriaLabel: "Step motion clock 16ms",
			}, func() {
				_ = st.StepMotion()
			})
			DevButton(c, "Idle Check", BtnQuiet, DevButtonOpts{
				Icon:      icon.Refresh,
				HasIcon:   true,
				Compact:   true,
				TestID:    "devtools-motion-audit",
				AriaLabel: "Run idle audit",
			}, func() {
				_ = st.RefreshAudits()
			})
			DevButton(c, "L1", BtnQuiet, DevButtonOpts{
				Icon:      icon.Cpu,
				HasIcon:   true,
				Compact:   true,
				TestID:    "devtools-motion-open-l1",
				AriaLabel: "Open L1 Runtime tab",
			}, func() {
				st.JumpToL1()
			})
		}

		if wide {
			ui.Key(c, "wide", func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(24)).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
					renderSpeedSeg()
					ToolbarGroup(c, renderMotActs)
				})
			})
		} else {
			ui.Key(c, "narrow", func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(24)).Gap(6).Cross(ui.AlignCenter).Body(renderSpeedSeg)
				ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(4).Cross(ui.AlignCenter).Body(renderMotActs)
			})
		}

		if auditIdle.Idle && len(auditIdle.Blockers) == 0 {
			ui.Row(c).W(ui.Fill).Gap(6).Cross(ui.AlignCenter).Body(func() {
				icon.Icon(c, icon.Check, icon.IconOpts{Size: 12, Color: ColEmerald})
				ui.Text(c, "Surface idle (0 active channels, 0 timers)", StyleMonoSmall()).Fg(ColEmerald).Truncate(ui.TruncateEnd)
			})
		} else if len(auditIdle.Blockers) == 0 {
			ui.Text(c, fmt.Sprintf("Ticking: %d channels, %d leases, %d timers, %d tasks",
				auditIdle.ActiveChannels, auditIdle.ActiveInteractiveLeases, auditIdle.ActiveTimers, auditIdle.ActiveTasks), StyleMonoSmall()).Fg(ColAmber).Truncate(ui.TruncateEnd)
		} else {
			limit := min(len(auditIdle.Blockers), 4)
			for i := range limit {
				b := auditIdle.Blockers[i]
				nid, hasNode := parseBlockerNodeID(b.ID)
				ui.Key(c, i, func() {
					row := ui.Row(c).W(ui.Fill).H(ui.Px(24)).PadXY(8, 0).Gap(6).Radius(CtrlRadius).Bg(ColWell).Border(ui.Stroke(1, ColHairline)).Align(ui.AlignSpaceBetween, ui.AlignCenter)
					if hasNode {
						row = row.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).Cursor(input.CursorPointer).OnClick(func(*ui.InputEvent) {
							st.JumpToElement(nid)
						})
					}
					row.Body(func() {
						ui.Row(c).Gap(6).Cross(ui.AlignCenter).Shrink(1).Body(func() {
							ui.Text(c, b.Kind, StyleMonoSmall()).Fg(ColAmber).NoWrap()
							idCol := ColText
							if hasNode {
								idCol = ColIce
							}
							ui.Text(c, b.ID, StyleMonoSmall()).Fg(idCol).NoWrap()
							if b.Detail != "" {
								ui.Text(c, b.Detail, StyleMonoSmall()).Fg(ColTextMuted).Truncate(ui.TruncateEnd)
							}
						})
						if hasNode {
							icon.Icon(c, icon.ArrowRight, icon.IconOpts{Size: 12, Color: ColIce})
						}
					})
				})
			}
		}
	})
}

func renderOverlayMaskSection(c *ui.Ctx, st *Store, activeMode string, showAudit, callsites bool, pinCount int, wide bool) {
	activeMode = NormalizeOverlayMask(activeMode)
	badgeCol, badgeFill := ColTextMuted, ColWell
	for _, sp := range overlayModes {
		if sp.mode == activeMode {
			badgeCol, badgeFill = sp.color, sp.fill
			break
		}
	}

	DevCard(c, "GPU OVERLAYS & PINS", icon.Eye, true, func() {
		DevBadge(c, strings.ToUpper(activeMode), badgeCol, badgeFill, badgeCol.WithAlpha(0.45))
	}, func() {
		renderModeBtn := func(i int, sp overlayModeSpec) ui.Node {
			isSel := strings.EqualFold(activeMode, sp.mode)
			var h ui.Node
			ui.Key(c, i, func() {
				h = DevButton(c, sp.label, BtnToggle, DevButtonOpts{
					Compact:   true,
					Active:    isSel,
					Accent:    sp.color,
					Fill:      sp.fill,
					TestID:    "devtools-overlay-" + sp.mode,
					AriaLabel: "Overlay mode " + sp.label,
				}, func() {
					_ = st.SetOverlayMask(sp.mode)
				})
			})
			return h
		}

		if wide {
			ui.Key(c, "wide", func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(4).Cross(ui.AlignCenter).Body(func() {
					for i, sp := range overlayModes {
						renderModeBtn(i, sp).W(ui.Flex(1))
					}
				})
			})
		} else {
			ui.Key(c, "narrow", func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(4).Cross(ui.AlignCenter).Body(func() {
					for i := range 3 {
						renderModeBtn(i, overlayModes[i]).W(ui.Flex(1))
					}
				})
				ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(4).Cross(ui.AlignCenter).Body(func() {
					for i := 3; i < len(overlayModes); i++ {
						renderModeBtn(i, overlayModes[i]).W(ui.Flex(1))
					}
				})
			})
		}

		HairlineH(c)

		DevSettingRow(c, "Audit Outlines", "", func() {
			if pinCount > 0 {
				DevButton(c, fmt.Sprintf("Clear Flex (%d)", pinCount), BtnDanger, DevButtonOpts{
					Icon:      icon.Pin,
					HasIcon:   true,
					Compact:   true,
					TestID:    "devtools-clear-flex-pins",
					AriaLabel: "Clear pinned flex overlays",
				}, func() {
					st.ClearPinnedFlex()
				})
			}
			DevSwitch(c, showAudit, ColEmerald, "devtools-ctrl-audit-overlay", "Layout Audit Overlay", func() {
				st.SetShowAuditOverlay(!showAudit)
			})
		}).H(ui.Px(26))

		HairlineH(c)

		DevSettingRow(c, "Capture Go Callsites", "Record source file:line on newly built nodes", func() {
			DevSwitch(c, callsites, ColViolet, "devtools-ctrl-callsites", "Capture Go Callsites", func() {
				st.ToggleCallsites(!callsites)
			})
		})
	})
}

func renderDevWarningsSection(c *ui.Ctx, st *Store, res ctl.DevWarningsResult, spotlight bool) {
	DevSpotlightCard(c, fmt.Sprintf("L2 WARNINGS (%d)", len(res.Warnings)), icon.AlertTriangle, true, spotlight, func() {
		DevButton(c, "Clear", BtnQuiet, DevButtonOpts{
			Icon:      icon.RotateCcw,
			HasIcon:   true,
			Compact:   true,
			TestID:    "devtools-warnings-clear-btn",
			AriaLabel: "Clear L2 warnings",
		}, func() {
			st.ClearWarnings()
		})
	}, func() {
		ui.Col(c).W(ui.Fill).Gap(6).Access(ui.Access{Role: input.RoleList, Label: "L2 Warnings", TestID: "devtools-controls-warnings"}).Body(func() {
			limit := min(len(res.Warnings), 8)
			for i := range limit {
				w := res.Warnings[i]
				nid := w.NodeID
				sid := w.ScopeID
				ui.Key(c, i, func() {
					label := w.Code + " " + w.Message
					if w.Callsite != "" {
						label += " (" + w.Callsite + ")"
					}
					if w.Hint != "" {
						label += " — " + w.Hint
					}
					card := ui.Col(c).
						W(ui.Fill).
						H(ui.Hug).
						PadXY(8, 6).
						Gap(3).
						Radius(CtrlRadius).
						Bg(ColWell).
						Border(ui.Stroke(1, ColAmber.WithAlpha(0.45))).
						Access(ui.Access{Role: input.RoleListItem, Label: label, TestID: fmt.Sprintf("devtools-warning-row-%d", i)})
					if nid != 0 || sid != 0 {
						card = card.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).Cursor(input.CursorPointer).OnClick(func(*ui.InputEvent) {
							if nid != 0 {
								st.JumpToElement(nid)
							} else if sid != 0 {
								st.JumpToScope(sid)
							}
						})
					}
					card.Body(func() {
						ui.Row(c).W(ui.Fill).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
							ui.Row(c).Gap(6).Cross(ui.AlignCenter).Shrink(1).Body(func() {
								ui.Text(c, w.Code, StyleMonoSmall()).Fg(ColAmber).NoWrap()
								if nid != 0 {
									ui.Text(c, fmt.Sprintf("#%d", nid), StyleMonoSmall()).Fg(ColIce).NoWrap()
								} else if sid != 0 {
									ui.Text(c, fmt.Sprintf("S%d", sid), StyleMonoSmall()).Fg(ColIce).NoWrap()
								}
								if w.Callsite != "" {
									ui.Text(c, w.Callsite, StyleMonoSmall()).Fg(ColTextStrong).Truncate(ui.TruncateEnd)
								}
							})
							if nid != 0 || sid != 0 {
								icon.Icon(c, icon.ArrowRight, icon.IconOpts{Size: 12, Color: ColIce})
							}
						})
						if w.Message != "" {
							ui.Text(c, w.Message, StyleMonoSmall()).W(ui.Fill).Fg(ColText)
						}
						if w.Hint != "" {
							ui.Text(c, "Fix: "+w.Hint, StyleMonoSmall()).W(ui.Fill).Fg(ColAmber)
						}
					})
				})
			}
		})
	})
}

func renderAuditIssuesSection(c *ui.Ctx, st *Store, audit ctl.AuditLayoutResult, parity ctl.AuditParityResult, spotlight bool) {
	DevSpotlightCard(c, fmt.Sprintf("RUNTIME AUDITS · %d ISSUES", len(audit.Issues)), icon.Check, true, spotlight, func() {
		ui.Row(c).Gap(6).Cross(ui.AlignCenter).Body(func() {
			DevButton(c, "Run Audits", BtnSecondary, DevButtonOpts{
				Icon:      icon.Search,
				HasIcon:   true,
				Compact:   true,
				TestID:    "devtools-run-audits-btn",
				AriaLabel: "Run layout and idle audits",
			}, func() {
				_ = st.RefreshAudits()
			})
			DevButton(c, "Run Parity", BtnQuiet, DevButtonOpts{
				Icon:      icon.Check,
				HasIcon:   true,
				Compact:   true,
				TestID:    "devtools-run-parity-btn",
				AriaLabel: "Run GPU vs software pixel parity audit",
			}, func() {
				_ = st.RunParityAudit()
			})
		})
	}, func() {
		if parity.Backend == "" {
			DevKVRow(c, "Oracle Parity", "Not run (click Run Parity)", ColTextDim)
		} else {
			pCol, pState := ColEmerald, "PASS"
			if !parity.OK {
				pCol, pState = ColCoral, "FAIL"
			}
			DevKVRow(c, "Oracle Parity", fmt.Sprintf("%s · %s max_delta=%d mismatch=%.2f%% errs=%d",
				pState, FormatBackendDisplayName(parity.Backend), parity.MaxDelta, parity.MismatchPct, parity.RenderErrors), pCol)
		}

		if len(audit.Issues) == 0 {
			ui.Row(c).W(ui.Fill).Gap(6).Cross(ui.AlignCenter).Body(func() {
				icon.Icon(c, icon.Check, icon.IconOpts{Size: 12, Color: ColEmerald})
				ui.Text(c, fmt.Sprintf("0 layout issues across %d nodes", audit.NodeCount), StyleMonoSmall()).Fg(ColEmerald).Truncate(ui.TruncateEnd)
			})
			return
		}
		limit := min(len(audit.Issues), 6)
		for i := range limit {
			iss := audit.Issues[i]
			nid := iss.NodeID
			ui.Key(c, i, func() {
				row := ui.Row(c).W(ui.Fill).H(ui.Px(22)).PadXY(8, 0).Gap(6).Radius(CtrlRadius).Bg(ColWell).Border(ui.Stroke(1, ColHairline)).Align(ui.AlignSpaceBetween, ui.AlignCenter)
				if nid != 0 {
					row = row.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).Cursor(input.CursorPointer).OnClick(func(*ui.InputEvent) {
						st.JumpToElement(nid)
					})
				}
				row.Body(func() {
					ui.Row(c).Gap(6).Cross(ui.AlignCenter).Shrink(1).Body(func() {
						ui.Text(c, iss.Kind, StyleMonoSmall()).Fg(ColCoral).NoWrap()
						if nid != 0 {
							ui.Text(c, fmt.Sprintf("#%d", nid), StyleMonoSmall()).Fg(ColIce).NoWrap()
						}
						ui.Text(c, iss.Detail, StyleMonoSmall()).Fg(ColTextMuted).Truncate(ui.TruncateEnd)
					})
					if nid != 0 {
						icon.Icon(c, icon.ArrowRight, icon.IconOpts{Size: 12, Color: ColIce})
					}
				})
			})
		}
	})
}

func renderInputAttributionSection(c *ui.Ctx, st *Store, events []ctl.InputEventRecord) {
	DevCard(c, fmt.Sprintf("RECENT INPUT DISPATCH (%d)", len(events)), icon.Target, true, func() {
		DevButton(c, "Refresh", BtnQuiet, DevButtonOpts{
			Icon:      icon.Refresh,
			HasIcon:   true,
			Compact:   true,
			TestID:    "devtools-inputs-refresh",
			AriaLabel: "Refresh input attribution",
		}, func() {
			_ = st.RefreshControls()
		})
	}, func() {
		if len(events) == 0 {
			ui.Text(c, "No recent pointer or keyboard events.", StyleMonoSmall()).Fg(ColTextDim)
			return
		}
		limit := min(len(events), 6)
		for i := range limit {
			ev := events[i]
			targetID := ev.TargetNodeID
			outCol := ColEmerald
			lowOut := strings.ToLower(ev.Outcome)
			if strings.Contains(lowOut, "block") || strings.Contains(lowOut, "miss") || ev.BlockedBy != "" {
				outCol = ColCoral
			}
			detail := fmt.Sprintf("(%.0f,%.0f)", ev.X, ev.Y)
			if ev.Key != "" {
				detail = "key:" + ev.Key
			}
			targetTxt := "—"
			if targetID != 0 {
				targetTxt = fmt.Sprintf("#%d %s", targetID, ev.TargetTestID)
			}
			ui.Key(c, i, func() {
				row := ui.Row(c).W(ui.Fill).H(ui.Px(22)).PadXY(8, 0).Gap(6).Radius(CtrlRadius).Bg(ColWell).Border(ui.Stroke(1, ColHairline)).Align(ui.AlignSpaceBetween, ui.AlignCenter)
				if targetID != 0 {
					row = row.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).Cursor(input.CursorPointer).OnClick(func(*ui.InputEvent) {
						st.JumpToElement(targetID)
					})
				}
				row.Body(func() {
					ui.Row(c).Gap(5).Cross(ui.AlignCenter).Shrink(1).Body(func() {
						ui.Text(c, fmt.Sprintf("#%d", ev.Seq), StyleMonoSmall()).Fg(ColTextDim).NoWrap()
						ui.Text(c, ev.Kind, StyleMonoSmall()).Fg(ColIce).NoWrap()
						ui.Text(c, ev.Outcome, StyleMonoSmall()).Fg(outCol).NoWrap()
						ui.Text(c, detail, StyleMonoSmall()).Fg(ColTextMuted).Truncate(ui.TruncateEnd)
					})
					ui.Text(c, strings.TrimSpace(targetTxt), StyleMonoSmall()).Fg(ColIce).Truncate(ui.TruncateEnd)
				})
			})
		}
	})
}

func parseBlockerNodeID(id string) (uint64, bool) {
	if !strings.HasPrefix(id, "node:") {
		return 0, false
	}
	raw := strings.TrimPrefix(id, "node:")
	if slash := strings.IndexByte(raw, '/'); slash >= 0 {
		raw = raw[:slash]
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return v, true
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
