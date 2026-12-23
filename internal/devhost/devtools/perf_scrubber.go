package devtools

import (
	"fmt"
	"math"
	"strconv"

	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

func renderScrubberSubView(c *ui.Ctx, st *Store, snap perfSnapshot, selCapIdx, scrubItem, scrubSpan int) {
	scrollSt := ui.Use[ui.ScrollState](c)
	scrubbing := scrubItem >= 0 || scrubSpan >= 0
	capSum := snap.activeCap
	if capSum.CaptureID == 0 {
		capSum = snap.dump.Summary
	}
	itemMax := max(capSum.ItemCount, len(snap.dump.Items))
	spanMax := max(capSum.SpanCount, len(snap.dump.Spans))
	hasCap := capSum.CaptureID != 0 || itemMax > 0 || spanMax > 0

	ui.Col(c).Fill().Body(func() {
		// Status & Capture Control Header.
		ui.Col(c).W(ui.Fill).H(ui.Hug).Bg(ColChrome).PadXY(10, 7).Gap(6).Body(func() {
			ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
				if scrubbing {
					DevBadge(c, fmt.Sprintf("FROZEN SCRUB · Cap #%d", capSum.CaptureID), ColAmber, ColAmberFill, ColAmber.WithAlpha(0.7))
				} else if hasCap {
					DevBadge(c, fmt.Sprintf("LIVE · Cap #%d", capSum.CaptureID), ColIce, ColIceFill, ColIce.WithAlpha(0.5))
				} else {
					DevBadge(c, "NO CAPTURE", ColTextDim, ColWell, ColHairline)
				}
				DevBadge(c, fmt.Sprintf("%d captures", len(snap.captures)), ColTextMuted, ColWell, ColHairline)
			})

			ui.Wrap(c).W(ui.Fill).H(ui.Hug).Gap(5).Cross(ui.AlignCenter).Body(func() {
				DevButton(c, "Capture Now", BtnPrimary, DevButtonOpts{
					Icon:      icon.Camera,
					HasIcon:   true,
					Compact:   true,
					TestID:    "perf-capture-now",
					AriaLabel: "Capture Frame",
				}, func() {
					st.CaptureSnapshotAsync()
				})
				if hasCap {
					DevButton(c, "Export", BtnSecondary, DevButtonOpts{
						Icon:      icon.Copy,
						HasIcon:   true,
						Compact:   true,
						TestID:    "perf-scrub-export",
						AriaLabel: "Export Capture JSON",
					}, func() {
						st.ExportCaptureJSONAsync(capSum.CaptureID)
					})
				}
				resetVariant := BtnQuiet
				resetLbl := "Exit Scrub"
				if scrubbing {
					resetVariant = BtnDanger
					resetLbl = "Exit to Live"
				}
				DevButton(c, resetLbl, resetVariant, DevButtonOpts{
					Icon:      icon.RotateCcw,
					HasIcon:   true,
					Compact:   true,
					Disabled:  !scrubbing,
					TestID:    "perf-scrub-exit",
					AriaLabel: "Exit Scrubbing Mode",
				}, func() {
					st.ExitScrub()
				})

				for i, cp := range snap.captures {
					capEntry := cp
					active := capEntry.CaptureID == capSum.CaptureID || i == selCapIdx
					ui.Key(c, i, func() {
						DevButton(c, fmt.Sprintf("Cap #%d (%dI/%dS)", capEntry.CaptureID, capEntry.ItemCount, capEntry.SpanCount), BtnToggle, DevButtonOpts{
							Icon:      icon.Film,
							HasIcon:   true,
							Compact:   true,
							Active:    active,
							Accent:    ColIce,
							Fill:      ColIceFill,
							TestID:    fmt.Sprintf("perf-capture-chip-%d", capEntry.CaptureID),
							AriaLabel: fmt.Sprintf("Capture #%d", capEntry.CaptureID),
						}, func() {
							st.JumpToCapture(capEntry.CaptureID)
						})
					})
				}
			})
		})

		HairlineH(c)

		pane.ScrollArea(c, scrollSt, func(c *ui.Ctx) {
			ui.Col(c).W(ui.Fill).H(ui.Hug).PadAll(10).Gap(10).Body(func() {
				if !hasCap {
					DevCard(c, "GPUSCENE FRAME SCRUBBER", icon.Film, true, nil, func() {
						ui.Text(c, "Click Capture Now to freeze and scrub Process A GPUScene items & RDG spans.", StyleBody()).Fg(ColTextMuted)
					})
					return
				}

				// Summary metrics + EarlyZ progress bar.
				earlyZRatio := float32(0)
				if itemMax > 0 && capSum.EarlyZPrims > 0 {
					earlyZRatio = min(float32(capSum.EarlyZPrims)/float32(itemMax), 1)
				}
				ui.Col(c).W(ui.Fill).H(ui.Hug).Bg(ColTrackBg).PadXY(8, 6).Gap(5).Radius(CardRadius).Border(ui.Stroke(1, ColHairline)).Body(func() {
					ui.Wrap(c).W(ui.Fill).H(ui.Hug).Gap(10).Body(func() {
						renderMonoKV(c, "Cap", fmt.Sprintf("#%d", capSum.CaptureID), ColIce)
						renderMonoKV(c, "Items", strconv.Itoa(itemMax), ColTextStrong)
						renderMonoKV(c, "Spans", strconv.Itoa(spanMax), ColBlue)
						renderMonoKV(c, "Passes", strconv.Itoa(max(capSum.PassCount, len(snap.dump.Passes))), ColViolet)
						renderMonoKV(c, "EarlyZ", fmt.Sprintf("%.0f%%", earlyZRatio*100), ColEmerald)
						if capSum.Viewport[0] > 0 && capSum.Viewport[1] > 0 {
							renderMonoKV(c, "VP", fmt.Sprintf("%dx%d@%.1fx", capSum.Viewport[0], capSum.Viewport[1], capSum.Scale), ColTextMuted)
						}
					})
					control.Progress(c, float64(earlyZRatio), control.ProgressOpts{
						Min:    0,
						Max:    1,
						Label:  "EarlyZ Efficiency",
						TestID: "perf-earlyz-bar",
					}).W(ui.Fill).H(ui.Px(5)).Radius(3).Bg(ColWell).Clip(ui.ClipRounded).Body(func() {
						if earlyZRatio > 0 {
							ui.Box(c).W(ui.Pct(max(earlyZRatio, 0.01))).H(ui.Fill).Bg(ColEmerald)
						}
					})
				})

				// Dual Sliders: Draw-Order Item + Span replay window.
				DevCard(c, fmt.Sprintf("DRAW-ORDER SCRUB (Items 0..%d · Spans 0..%d)", itemMax, spanMax), icon.Film, true, func() {
					ToolbarGroup(c, func() {
						DevButton(c, "50% Draw", BtnSecondary, DevButtonOpts{Compact: true, TestID: "perf-scrub-half"}, func() {
							st.SetScrubLimit(max(itemMax/2, 1), -1)
						})
						DevButton(c, "Full", BtnSecondary, DevButtonOpts{Compact: true, TestID: "perf-scrub-full"}, func() {
							st.ExitScrub()
						})
					})
				}, func() {
					renderScrubberSlider(c, scrubberSliderCfg{
						title:       "Item",
						curVal:      scrubItem,
						maxVal:      itemMax,
						disabled:    itemMax <= 0,
						accent:      ColIce,
						label:       "Draw-Order Item Scrubber",
						testID:      "perf-item-scrubber",
						decTestID:   "perf-scrub-prev-item",
						incTestID:   "perf-scrub-next-item",
						valuePrefix: "0..",
						onSet: func(next int) {
							st.SetScrubLimit(next, -1)
						},
					})

					HairlineH(c)

					renderScrubberSlider(c, scrubberSliderCfg{
						title:       "Span",
						curVal:      scrubSpan,
						maxVal:      max(spanMax-1, 0),
						disabled:    spanMax <= 0,
						accent:      ColBlue,
						label:       "Draw-Order Span Scrubber",
						testID:      "perf-span-scrubber",
						decTestID:   "perf-scrub-prev-span",
						incTestID:   "perf-scrub-next-span",
						valuePrefix: "#",
						onSet: func(next int) {
							st.SetScrubLimit(-1, next)
						},
					})
				})

				if len(snap.dump.Spans) > 0 {
					DevCard(c, fmt.Sprintf("RDG / SCENE SPANS (%d)", len(snap.dump.Spans)), icon.Layers, true, nil, func() {
						for _, sp := range snap.dump.Spans {
							span := sp
							spanEnd := int(span.FirstItem + span.ItemCount)
							selected := scrubSpan == span.Index
							bg := ColWell
							if selected {
								bg = ColActive
							}
							ui.Key(c, span.Index, func() {
								h := ui.Row(c).
									W(ui.Fill).
									H(ui.Px(22)).
									PadXY(6, 0).
									Gap(6).
									Radius(4).
									Bg(bg).
									Cross(ui.AlignCenter).
									Cursor(input.CursorPointer).
									OnClick(func(*ui.InputEvent) {
										st.SetScrubLimit(spanEnd, span.Index)
									})
								if !selected {
									h = h.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()})
								}
								h.Body(func() {
									Chip(c, fmt.Sprintf("Span %d", span.Index), ColIce, ColIceFill)
									ui.Text(c, fmt.Sprintf("items [%d..%d)", span.FirstItem, spanEnd), StyleMonoSmall()).Fg(ColTextStrong).NoWrap()
									if span.DepthBiasPassA {
										Chip(c, "EarlyZ PassA", ColEmerald, ColEmeraldFill)
									}
									ui.Spacer(c).W(ui.Flex(1)).H(ui.Px(1))
									ui.Text(c, fmt.Sprintf("%.0f×%.0f", span.Bounds.W, span.Bounds.H), StyleMonoSmall()).Fg(ColTextDim).NoWrap()
								})
							})
						}
					})
				}

				if len(snap.dump.Items) > 0 {
					DevCard(c, fmt.Sprintf("CAPTURED ITEMS (%d)", len(snap.dump.Items)), icon.Grid, true, nil, func() {
						const rowH = float32(22)
						if len(snap.dump.Items) > 64 {
							itemScroll := ui.Use[ui.ScrollState](c)
							listH := min(float32(len(snap.dump.Items))*rowH, 220)
							ui.Col(c).W(ui.Fill).H(ui.Px(listH)).MinH(ui.Px(0)).
								Scroll(ui.ScrollOpts{State: itemScroll, Axes: ui.ScrollVertical}).
								Body(func() {
									ui.ForN(c, len(snap.dump.Items), func(c *ui.Ctx, idx int) {
										renderScrubItemRow(c, st, snap.dump.Items[idx], scrubItem)
									}, ui.ForOpts{UniformExtent: rowH, Overscan: 120})
								})
							return
						}
						for _, item := range snap.dump.Items {
							it := item
							ui.Key(c, it.Index, func() {
								renderScrubItemRow(c, st, it, scrubItem)
							})
						}
					})
				}
			})
		}, pane.ScrollAreaOpts{
			Axes:          ui.ScrollVertical,
			ScrollbarSize: 7,
			Label:         "Frame Scrubber Scroll",
			TestID:        "perf-scrubber-scroll",
			RenderVBar:    devScrollVBar,
		}).W(ui.Fill).H(ui.Flex(1)).MinH(ui.Px(0))
	})
}

func renderScrubItemRow(c *ui.Ctx, st *Store, it ctl.FrameCaptureItem, scrubItem int) {
	selected := scrubItem >= 0 && it.Index == scrubItem-1
	bg := ColWell
	if selected {
		bg = ColActive
	}
	h := ui.Row(c).
		W(ui.Fill).
		H(ui.Px(22)).
		PadXY(6, 0).
		Gap(6).
		Radius(4).
		Bg(bg).
		Cross(ui.AlignCenter).
		Cursor(input.CursorPointer).
		OnClick(func(*ui.InputEvent) {
			st.SetScrubLimit(it.Index+1, -1)
			if it.NodeID != 0 {
				st.SelectNode(it.NodeID)
			}
		})
	if !selected {
		h = h.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()})
	}
	h.Body(func() {
		ui.Text(c, fmt.Sprintf("#%d", it.Index), StyleMonoSmall()).Fg(ColTextDim).NoWrap()
		Chip(c, it.Kind, KindColor(it.Kind), ColChrome)
		ui.Text(c, fmt.Sprintf("%.0f×%.0f@(%.0f,%.0f)", it.Bounds.W, it.Bounds.H, it.Bounds.X, it.Bounds.Y), StyleMonoSmall()).Fg(ColTextMuted).Truncate(ui.TruncateEnd)
		ui.Spacer(c).W(ui.Flex(1)).H(ui.Px(1))
		if it.ClipIdx >= 0 {
			ui.Text(c, fmt.Sprintf("c:%d", it.ClipIdx), StyleMonoSmall()).Fg(ColAmber).NoWrap()
		}
		if it.NodeID != 0 {
			ui.Text(c, fmt.Sprintf("node #%d", it.NodeID), StyleMonoSmall()).Fg(ColEmerald).NoWrap()
		}
	})
}

type scrubberSliderCfg struct {
	title       string
	curVal      int
	maxVal      int
	disabled    bool
	accent      ui.Color
	label       string
	testID      string
	decTestID   string
	incTestID   string
	valuePrefix string
	onSet       func(int)
}

func renderScrubberSlider(c *ui.Ctx, cfg scrubberSliderCfg) {
	upper := max(cfg.maxVal, 0)
	desired := float64(upper)
	if cfg.curVal >= 0 {
		desired = min(max(float64(cfg.curVal), 0), float64(upper))
	}
	sliderVal := ui.UseState(c, desired)
	if sliderVal.Peek() != desired {
		sliderVal.Set(desired)
	}

	readout := fmt.Sprintf("All (%d)", upper)
	if cfg.disabled {
		readout = "None"
	} else if cfg.curVal >= 0 {
		readout = fmt.Sprintf("%s%d / %d", cfg.valuePrefix, cfg.curVal, upper)
	}

	effectiveCur := upper
	if cfg.curVal >= 0 {
		effectiveCur = min(cfg.curVal, upper)
	}

	ui.Col(c).W(ui.Fill).H(ui.Hug).Gap(4).Body(func() {
		ui.Row(c).W(ui.Fill).H(ui.Hug).Align(ui.AlignSpaceBetween, ui.AlignCenter).Gap(6).Body(func() {
			ui.RichText(c,
				ui.TextSpan{Text: cfg.title + " ", Color: ColTextMuted},
				ui.TextSpan{Text: readout, Color: cfg.accent},
			).TextStyle(StyleMonoSmall()).Truncate(ui.TruncateEnd)

			ToolbarGroup(c, func() {
				if upper >= 10 {
					DevButton(c, "-10", BtnSecondary, DevButtonOpts{
						Compact: true, Disabled: cfg.disabled, TestID: cfg.decTestID + "-10", AriaLabel: "Decrease " + cfg.title + " by 10",
					}, func() { cfg.onSet(max(effectiveCur-10, 0)) })
				}
				DevButton(c, "-", BtnSecondary, DevButtonOpts{
					Compact: true, Disabled: cfg.disabled, TestID: cfg.decTestID, AriaLabel: "Decrease " + cfg.title,
				}, func() { cfg.onSet(max(effectiveCur-1, 0)) })
				DevButton(c, "+", BtnSecondary, DevButtonOpts{
					Compact: true, Disabled: cfg.disabled, TestID: cfg.incTestID, AriaLabel: "Increase " + cfg.title,
				}, func() { cfg.onSet(min(effectiveCur+1, upper)) })
				if upper >= 10 {
					DevButton(c, "+10", BtnSecondary, DevButtonOpts{
						Compact: true, Disabled: cfg.disabled, TestID: cfg.incTestID + "-10", AriaLabel: "Increase " + cfg.title + " by 10",
					}, func() { cfg.onSet(min(effectiveCur+10, upper)) })
				}
			})
		})

		maxSlider := float64(max(upper, 1))
		ui.Box(c).W(ui.Fill).H(ui.Px(22)).Body(func() {
			devResponsive(c, func(c *ui.Ctx, rw, _ float32) {
				tw := max(rw, 48)
				control.Slider(c, sliderVal, func(c *ui.Ctx, parts control.SliderParts) {
					parts.Root.Size(ui.Px(tw), ui.Px(22))
					parts.Track().Absolute().Pos(0, 8).Size(ui.Px(tw), ui.Px(6)).
						Radius(3).
						Bg(ColTrackBg).
						Border(ui.Stroke(1, ColHairline)).
						Clip(ui.ClipRounded).
						Body(func() {
							if parts.Fraction > 0 {
								ui.Box(c).W(ui.Pct(parts.Fraction)).H(ui.Fill).Bg(cfg.accent)
							}
						})
					thumbCol := ColTextStrong
					if parts.Dragging {
						thumbCol = cfg.accent
					}
					thumbX := parts.Fraction * max(tw-14, 0)
					parts.Thumb().Absolute().Pos(thumbX, 4).Size(ui.Px(14), ui.Px(14)).Radius(7).
						Bg(thumbCol).Border(ui.Stroke(1.5, cfg.accent))
				}, control.SliderOpts{
					Min:      0,
					Max:      maxSlider,
					Step:     1,
					Disabled: cfg.disabled,
					Label:    cfg.label,
					TestID:   cfg.testID,
					ValueText: func(v float64) string {
						return fmt.Sprintf("%.0f / %d", v, upper)
					},
					OnChange: func(v float64) {
						cfg.onSet(int(math.Round(v)))
					},
				})
			})
		})
	})
}
