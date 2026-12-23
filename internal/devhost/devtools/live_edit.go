package devtools

import (
	"fmt"
	"strings"

	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

type colorSyncMem struct {
	state  *ui.State[ui.Color]
	lastID uint64
	lastBg string
}

func renderStylesSubTab(c *ui.Ctx, st *Store, node ui.DevNodeInfo) {
	nodeID := uint64(node.ID)

	st.mu.RLock()
	overrides := st.Overrides
	tokens := st.Tokens
	st.mu.RUnlock()

	nodePatch, hasPatch := st.OverrideForNode(nodeID)

	pickerOpen := ui.UseState(c, false)
	tokenTarget := ui.UseState(c, "")
	copiedFlag := ui.UseState(c, false)

	isPickerOpen := pickerOpen.Get(c)
	curTokenTarget := tokenTarget.Get(c)
	isCopied := copiedFlag.Get(c)

	curBgHex := node.BgHex
	if hasPatch && nodePatch.Bg != nil {
		curBgHex = *nodePatch.Bg
	}
	curColor := ColChrome
	if parsed, ok := ui.ParseHex(curBgHex); ok {
		curColor = parsed
	}
	colMem := ui.Use[colorSyncMem](c, func(s *colorSyncMem) {
		s.state = ui.NewState(curColor)
		s.lastID = nodeID
		s.lastBg = curBgHex
	})
	if colMem.lastID != nodeID || (curTokenTarget == "" && colMem.lastBg != curBgHex) {
		colMem.lastID = nodeID
		colMem.lastBg = curBgHex
		colMem.state.Set(curColor)
	}

	isHidden := !node.Visible
	if hasPatch && nodePatch.Hidden != nil {
		isHidden = *nodePatch.Hidden
	}

	effOpacity := effectiveNodeOpacity(node, nodePatch, hasPatch)
	effRadius := node.Radius[0]
	if hasPatch && nodePatch.Radius != nil {
		effRadius = *nodePatch.Radius
	}
	effGap := node.Gap
	if hasPatch && nodePatch.Gap != nil {
		effGap = *nodePatch.Gap
	}
	effPad := node.Pad
	if hasPatch && nodePatch.Pad != nil {
		effPad = *nodePatch.Pad
	}
	effW := node.Bounds.W
	if hasPatch && nodePatch.W != nil {
		effW = float64(*nodePatch.W)
	}
	effH := node.Bounds.H
	if hasPatch && nodePatch.H != nil {
		effH = float64(*nodePatch.H)
	}

	ui.Col(c).W(ui.Fill).H(ui.Hug).Gap(6).Body(func() {
		// On-demand top diff strip — rendered when active overrides exist.
		if len(overrides.Active) > 0 {
			ui.Key(c, "diff-strip", func() {
				ui.Row(c).
					W(ui.Fill).
					H(ui.Px(26)).
					PadXY(8, 0).
					Gap(6).
					Radius(4).
					Bg(ColAmberFill).
					Border(ui.Stroke(1, ColAmber.WithAlpha(0.35))).
					Align(ui.AlignSpaceBetween, ui.AlignCenter).
					Body(func() {
						ui.Text(c, fmt.Sprintf("%d override(s)", len(overrides.Active)), StyleMonoSmall()).Fg(ColAmber).NoWrap().Shrink(1)
						ui.Row(c).Gap(4).Align(ui.AlignEnd, ui.AlignCenter).Body(func() {
							copyLbl := "Copy Go"
							copyIco := icon.Copy
							copyAccent := ColIce
							if isCopied {
								copyLbl = "Copied"
								copyIco = icon.Check
								copyAccent = ColEmerald
							}
							DevButton(c, copyLbl, BtnToggle, DevButtonOpts{
								Icon:      copyIco,
								HasIcon:   true,
								Compact:   true,
								Active:    true,
								Accent:    copyAccent,
								Fill:      ColWell,
								TestID:    "devtools-copy-snippet-btn",
								AriaLabel: "Copy Go override snippet",
							}, func() {
								if strings.TrimSpace(overrides.GoSnippet) != "" {
									st.CopyText(overrides.GoSnippet, "Copied Go override snippet")
									copiedFlag.Set(true)
								}
							})
							DevButton(c, "Reset", BtnDanger, DevButtonOpts{
								Icon:      icon.RotateCcw,
								HasIcon:   true,
								Compact:   true,
								TestID:    "devtools-override-reset-btn",
								AriaLabel: "Reset overrides for selected node",
							}, func() {
								copiedFlag.Set(false)
								st.ClearNodeOverride(nodeID)
							})
						})
					})
			})
		}

		// Monospace Chrome-style CSS/Etch rule block with inline scrubbable NumberInput tokens.
		ui.Col(c).
			W(ui.Fill).
			PadXY(8, 6).
			Gap(2).
			Radius(4).
			Bg(ColRuleBg).
			Border(ui.Stroke(1, ColHairline)).
			Body(func() {
				var selSpans [4]ui.TextSpan
				sn := 0
				selSpans[sn] = ui.TextSpan{Text: fmt.Sprintf("%s#%d", node.Kind, node.ID), Color: KindColor(node.Kind)}
				sn++
				if node.TestID != "" {
					selSpans[sn] = ui.TextSpan{Text: " ." + node.TestID, Color: ColIce}
					sn++
				}
				selSpans[sn] = ui.TextSpan{Text: " {", Color: ColTextDim}
				sn++
				ui.RichText(c, selSpans[:sn]...).TextStyle(StyleMonoSmall()).Truncate(ui.TruncateEnd).W(ui.Fill)

				renderRuleLine(c, "size", func() {
					renderInlineScrubToken(c, effW, 44, ColNum, "Edit Width", "devtools-edit-w", 0, 4096, 1, 0, false, func(v float64) {
						w := float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, W: &w})
					})
					ui.Text(c, "×", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
					renderInlineScrubToken(c, effH, 44, ColNum, "Edit Height", "devtools-edit-h", 0, 4096, 1, 0, false, func(v float64) {
						h := float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, H: &h})
					})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				renderRuleLine(c, "pad", func() {
					renderInlineScrubToken(c, float64(effPad[0]), 32, ColEmerald, "Pad Top", "devtools-pad-top", 0, 512, 1, 0, false, func(v float64) {
						p := effPad
						p[0] = float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Pad: &p})
					})
					renderInlineScrubToken(c, float64(effPad[1]), 32, ColEmerald, "Pad Right", "devtools-pad-right", 0, 512, 1, 0, false, func(v float64) {
						p := effPad
						p[1] = float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Pad: &p})
					})
					renderInlineScrubToken(c, float64(effPad[2]), 32, ColEmerald, "Pad Bottom", "devtools-pad-bottom", 0, 512, 1, 0, false, func(v float64) {
						p := effPad
						p[2] = float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Pad: &p})
					})
					renderInlineScrubToken(c, float64(effPad[3]), 32, ColEmerald, "Pad Left", "devtools-pad-left", 0, 512, 1, 0, false, func(v float64) {
						p := effPad
						p[3] = float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Pad: &p})
					})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				renderRuleLine(c, "gap", func() {
					renderInlineScrubToken(c, float64(effGap), 40, ColViolet, "Edit Gap", "devtools-edit-gap", 0, 256, 1, 0, false, func(v float64) {
						g := float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Gap: &g})
					})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				if node.FlexDir != "" {
					ui.Key(c, "ln-flex", func() {
						renderRuleLine(c, "flex", func() {
							flexVal := node.FlexDir
							if node.MainAlign != "" {
								flexVal += " · " + node.MainAlign
							}
							ui.Text(c, flexVal+";", StyleMonoSmall()).Fg(ColStr).Truncate(ui.TruncateEnd)
						})
					})
				}

				renderRuleLine(c, "radius", func() {
					renderInlineScrubToken(c, float64(effRadius), 40, ColNum, "Edit Radius", "devtools-edit-radius", 0, 256, 1, 0, false, func(v float64) {
						r := float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Radius: &r})
					})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				renderRuleLine(c, "opacity", func() {
					renderInlineScrubToken(c, float64(effOpacity), 44, ColAmber, "Edit Opacity", "devtools-edit-opacity", 0, 1, 0.05, 2, false, func(v float64) {
						op := float32(v)
						st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Opacity: &op})
					})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				renderRuleLine(c, "bg", func() {
					bgLabel := nonEmptyOr(curBgHex, "unset")
					ui.Row(c).
						Gap(4).
						Cross(ui.AlignCenter).
						Cursor(input.CursorPointer).
						Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).
						OnClick(func(*ui.InputEvent) {
							tokenTarget.Set("")
							pickerOpen.Set(!isPickerOpen)
						}).
						Access(ui.Access{
							Role:    input.RoleButton,
							Label:   "Background color " + bgLabel,
							TestID:  "devtools-override-color-btn",
							Actions: input.ActionPress,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if kind == input.AccessPress {
									tokenTarget.Set("")
									pickerOpen.Set(!isPickerOpen)
									return true
								}
								return false
							},
						}).
						Body(func() {
							ui.Box(c).Size(ui.Px(12), ui.Px(12)).Radius(2).Bg(curColor).Border(ui.Stroke(1, ColBorderHi))
							ui.Text(c, bgLabel, StyleMonoSmall()).Fg(ColStr).NoWrap()
						})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				renderRuleLine(c, "clip", func() {
					ui.Text(c, nonEmptyOr(node.Clip, "none")+";", StyleMonoSmall()).Fg(ColTextMuted).NoWrap()
				})

				renderRuleLine(c, "visible", func() {
					visStr := "true"
					visCol := ColEmerald
					if isHidden {
						visStr = "false"
						visCol = ColCoral
					}
					ui.Box(c).
						H(ui.Px(16)).
						PadXY(4, 0).
						Radius(2).
						Bg(ColWell).
						Border(ui.Stroke(1, ColHairline)).
						Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()}).
						Center().
						Cursor(input.CursorPointer).
						OnClick(func(*ui.InputEvent) {
							next := !isHidden
							st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Hidden: &next})
						}).
						Access(ui.Access{
							Role:    input.RoleButton,
							Label:   "Toggle visibility",
							TestID:  "devtools-override-visible",
							Actions: input.ActionPress,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if kind == input.AccessPress {
									next := !isHidden
									st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Hidden: &next})
									return true
								}
								return false
							},
						}).
						Body(func() {
							ui.Text(c, visStr, StyleMonoSmall()).Fg(visCol).NoWrap()
						})
					ui.Text(c, ";", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
				})

				ui.Text(c, "}", StyleMonoSmall()).Fg(ColTextDim).NoWrap()
			})

		// Interactive Sliders card.
		DevCard(c, "LIVE SLIDERS", icon.Sliders, true, nil, func() {
			renderOverrideSlider(c, "Opacity", effOpacity, 0, 1, 0.05, "devtools-slider-opacity", func(v float64) {
				f := float32(v)
				st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Opacity: &f})
			})
			renderOverrideSlider(c, "Corner Radius", effRadius, 0, 32, 1, "devtools-slider-radius", func(v float64) {
				f := float32(v)
				st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Radius: &f})
			})
		})

		// Collapsible inline ColorPicker.
		if isPickerOpen {
			ui.Key(c, "picker-popover", func() {
				ui.Col(c).
					W(ui.Fill).
					H(ui.Hug).
					PadAll(8).
					Gap(6).
					Radius(4).
					Bg(ColWell).
					Border(ui.Stroke(1, ColBorder)).
					Body(func() {
						targetLbl := fmt.Sprintf("Node #%d bg", nodeID)
						if curTokenTarget != "" {
							targetLbl = fmt.Sprintf("DevColor %q", curTokenTarget)
						}
						ui.Row(c).W(ui.Fill).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
							ui.Text(c, targetLbl, StyleMonoSmall()).Fg(ColIce).NoWrap().Shrink(1)
							DevIconButton(c, icon.Close, BtnQuiet, DevButtonOpts{
								Compact:   true,
								TestID:    "devtools-bg-picker-close",
								AriaLabel: "Close color picker",
							}, func() {
								pickerOpen.Set(false)
							})
						})

						control.ColorPicker(c, colMem.state, func(c *ui.Ctx, parts control.ColorPickerParts) {
							parts.Root.W(ui.Fill).H(ui.Hug).Gap(5)
							parts.SVPlane().W(ui.Fill).H(ui.Px(76)).Radius(3)
							parts.HueBar().W(ui.Fill).H(ui.Px(10)).Radius(3)
							parts.AlphaBar().W(ui.Fill).H(ui.Px(10)).Radius(3)
						}, control.ColorPickerOpts{
							ShowAlpha: true,
							Label:     "Live edit background color",
							TestID:    "devtools-color-picker",
							OnChange: func(col ui.Color) {
								hex := control.FormatHexRGBA(col)
								if curTokenTarget != "" {
									st.ApplyColorToken(curTokenTarget, hex)
								} else {
									st.ApplyNodeOverride(ctl.NodeOverridePatch{NodeID: nodeID, Bg: &hex})
								}
							},
						})
					})
			})
		}

		// Registered Design Tokens inline editor.
		if len(tokens.Colors) > 0 || len(tokens.Floats) > 0 {
			ui.Key(c, "tokens-box", func() {
				ui.Row(c).
					W(ui.Fill).
					H(ui.Hug).
					PadXY(8, 5).
					Gap(6).
					Radius(4).
					Bg(ColRuleBg).
					Border(ui.Stroke(1, ColHairline)).
					Cross(ui.AlignCenter).
					Body(func() {
						ui.Text(c, "TOKENS", StyleSection()).Fg(ColTextDim).NoWrap()
						ui.Wrap(c).W(ui.Flex(1)).Gap(5).Cross(ui.AlignCenter).Body(func() {
							ui.Key(c, "colors", func() {
								for i, cname := range tokens.Colors {
									name := cname
									activeTok := curTokenTarget == name
									ui.Key(c, i, func() {
										DevButton(c, name, BtnToggle, DevButtonOpts{
											Compact:   true,
											Active:    activeTok,
											Accent:    ColIce,
											Fill:      ColIceFill,
											TestID:    "devtools-token-color-" + name,
											AriaLabel: "Edit color token " + name,
										}, func() {
											tokenTarget.Set(name)
											pickerOpen.Set(true)
										})
									})
								}
							})
							ui.Key(c, "floats", func() {
								for i, fname := range tokens.Floats {
									name := fname
									ui.Key(c, i, func() {
										tokVal := ui.UseState[float64](c, 8)
										ui.Row(c).Gap(4).Cross(ui.AlignCenter).Body(func() {
											ui.Text(c, name+":", StyleMonoSmall()).Fg(ColAttr).NoWrap()
											renderInlineScrubToken(c, tokVal.Peek(), 40, ColViolet, "Token "+name, "devtools-token-float-"+name, -512, 1024, 1, 1, false, func(v float64) {
												tokVal.Set(v)
												st.ApplyFloatToken(name, float32(v))
											})
										})
									})
								}
							})
						})
					})
			})
		}
	})
}

func renderRuleLine(c *ui.Ctx, prop string, body func()) {
	ui.Row(c).
		W(ui.Fill).
		H(ui.Hug).
		Pad(ui.EdgeTRBL(0, 0, 0, 8)).
		Gap(4).
		Cross(ui.AlignCenter).
		Body(func() {
			ui.Text(c, prop+":", StyleMonoSmall()).W(ui.Px(52)).Fg(ColAttr).NoWrap()
			ui.Wrap(c).W(ui.Flex(1)).Gap(4).Cross(ui.AlignCenter).Body(body)
		})
}

type sliderSyncMem struct {
	lastCur     float32
	initialized bool
}

func renderOverrideSlider(c *ui.Ctx, label string, cur, minV, maxV, step float32, testID string, onCommit func(float64)) {
	valSt := ui.UseState(c, float64(cur))
	mem := ui.Use[sliderSyncMem](c)
	if !mem.initialized {
		mem.lastCur = cur
		mem.initialized = true
	} else if cur != mem.lastCur {
		mem.lastCur = cur
		if absF32(float32(valSt.Peek())-cur) > step*0.4 {
			valSt.Set(float64(cur))
		}
	}
	v := valSt.Get(c)
	ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(8).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
		ui.Text(c, label, StyleLabel()).W(ui.Px(84)).Fg(ColText).NoWrap()
		ui.Box(c).W(ui.Flex(1)).H(ui.Px(18)).Body(func() {
			devResponsive(c, func(c *ui.Ctx, rw, _ float32) {
				trackW := max(rw, 32)
				control.Slider(c, valSt, func(c *ui.Ctx, sp control.SliderParts) {
					sp.Root.Size(ui.Px(trackW), ui.Px(18))
					sp.Track().
						Absolute().
						Pos(0, 7).
						Size(ui.Px(trackW), ui.Px(4)).
						Radius(2).
						Bg(ColWell).
						Border(ui.Stroke(1, ColHairline)).
						Body(func() {
							ui.Box(c).W(ui.Pct(sp.Fraction)).H(ui.Fill).Radius(2).Bg(ColIce)
						})
					sp.Thumb().
						Absolute().
						Pos(sp.Fraction*max(trackW-12, 0), 3).
						Size(ui.Px(12), ui.Px(12)).
						Radius(6).
						Bg(ColTextStrong).
						Border(ui.Stroke(1, ColIce))
				}, control.SliderOpts{
					Min:         float64(minV),
					Max:         float64(maxV),
					Step:        float64(step),
					Label:       label,
					TestID:      testID,
					OnChangeEnd: onCommit,
				})
			})
		})
		ui.Text(c, fmt.Sprintf("%.2f", v), StyleMonoSmall()).W(ui.Px(38)).Fg(ColNum).NoWrap()
	})
}

func effectiveNodeOpacity(n ui.DevNodeInfo, p ctl.NodeOverridePatch, hasPatch bool) float32 {
	if hasPatch && p.Opacity != nil {
		return *p.Opacity
	}
	if n.Opacity <= 0 && n.Visible {
		return 1
	}
	return n.Opacity
}

func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
