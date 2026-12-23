package devtools

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/internal/devhost/widgets"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

func init() {
	RegisterPerfTab(renderPerfTab)
}

type perfSnapshot struct {
	frames      []probe.FrameRecord
	hostTimes   map[uint64]ctl.HostFrameTiming
	janks       ctl.JankBundleResult
	overlayMask string
	captures    []ctl.FrameCaptureSummary
	activeCap   ctl.FrameCaptureSummary
	dump        ctl.FrameCaptureDump
	xray        ctl.XrayBundle
	l1          ctl.L1Bundle
	tasks       ctl.TasksResult
	warnings    ctl.DevWarningsResult
	pixel       ctl.ExplainPixelResult
	atlas       AtlasSnapshot
	nodes       []ui.DevNodeInfo
}

var perfSubTabs = []string{"timeline", "scrubber", "jank", "xray", "pixel", "tasks", "atlas"}

func perfSubLabel(k string) string {
	switch k {
	case "timeline":
		return "Timeline"
	case "scrubber":
		return "Scrubber"
	case "jank":
		return "Jank"
	case "xray":
		return "X-Ray"
	case "pixel":
		return "Pixel"
	case "tasks":
		return "Tasks"
	case "atlas":
		return "Atlas"
	default:
		return k
	}
}

func perfSubIcon(k string) (icon.Def, bool) {
	switch k {
	case "timeline":
		return icon.Activity, true
	case "scrubber":
		return icon.Film, true
	case "jank":
		return icon.Flame, true
	case "xray":
		return icon.Layers, true
	case "pixel":
		return icon.Target, true
	case "tasks":
		return icon.Cpu, true
	case "atlas":
		return icon.Grid, true
	default:
		return icon.Def{}, false
	}
}

func renderPerfTab(c *ui.Ctx, st *Store) {
	_ = st.Rev.Get(c)
	sub := st.PerfSubView.Get(c)
	recording := st.PerfRecording.Get(c)
	selFrame := st.SelectedPerfFrame.Get(c)
	selCapIdx := st.SelectedCaptureIdx.Get(c)
	scrubItem := st.ScrubMaxItem.Get(c)
	scrubSpan := st.ScrubMaxSpan.Get(c)
	_ = st.TimelineViewport.Get(c)
	_ = st.TimelineTool.Get(c)
	_ = st.TimelineSelection.Get(c)
	if st.PerfLive != nil {
		_ = st.PerfLive.Get(c)
	}
	if st.SelectedJankSeq != nil {
		_ = st.SelectedJankSeq.Get(c)
	}

	st.mu.RLock()
	frames := slices.Clone(st.Frames)
	janks := st.JankBundle
	janks.Frames = filterJankFrames(st.JankBundle.Frames, frames)
	snap := perfSnapshot{
		frames:      frames,
		hostTimes:   st.HostTimings,
		janks:       janks,
		overlayMask: NormalizeOverlayMask(st.OverlayMask),
		captures:    slices.Clone(st.Captures),
		activeCap:   st.ActiveCapture,
		dump:        st.ActiveDump,
		xray:        st.Xray,
		l1:          st.L1State,
		tasks:       st.Tasks,
		warnings:    st.Warnings,
		pixel:       st.PixelExplain,
		atlas:       st.Atlas,
		nodes:       slices.Clone(st.Nodes),
	}
	st.mu.RUnlock()

	devResponsive(c, func(c *ui.Ctx, vpW, _ float32) {
		compact := vpW < 560
		showIcons := vpW >= 640

		ui.Col(c).Fill().Bg(ColPlate).Body(func() {
			ui.Row(c).
				W(ui.Fill).
				H(ui.Px(SubbarH)).
				Bg(ColChrome).
				PadXY(8, 0).
				Gap(6).
				Align(ui.AlignSpaceBetween, ui.AlignCenter).
				Clip(ui.ClipRect).
				Body(func() {
					nav.Tabs(c, st.PerfSubView, perfSubTabs, func(c *ui.Ctx, api nav.TabsAPI[string]) {
						api.TabList(c, func(renderItems func(func(c *ui.Ctx, h ui.Node, item string, ts nav.TabState))) {
							renderItems(func(c *ui.Ctx, h ui.Node, item string, ts nav.TabState) {
								ico, hasIco := perfSubIcon(item)
								if !showIcons {
									hasIco = false
								}
								badge := ""
								if item == "jank" && snap.overlayMask == "off" && len(snap.janks.Frames) > 0 && !compact {
									badge = strconv.Itoa(len(snap.janks.Frames))
								}
								ui.Key(c, "psub-body", func() {
									StyleUnderlineTabHandle(c, h, perfSubLabel(item), ico, hasIco, ts.Selected, ColIce, badge, true)
								})
							})
						}).H(ui.Fill).Gap(2).Cross(ui.AlignCenter).Shrink(1)
					}, nav.TabsOpts[string]{
						Orientation: focus.Horizontal,
						Activation:  nav.TabAutomatic,
						ItemLabel:   perfSubLabel,
						ItemTestID:  func(k string) string { return "devtools-perf-sub-" + k },
						Label:       "Performance sub-views",
						TestID:      "devtools-perf-subtabs",
						OnChange: func(k string) {
							if k == "tasks" {
								st.RefreshMask(RefreshMaskTasks)
							} else if k == "xray" || k == "scrubber" || k == "atlas" {
								st.RefreshMask(RefreshMaskPerf)
							}
						},
					})

					ToolbarGroup(c, func() {
						if warnCnt := max(len(snap.warnings.Warnings), int(snap.warnings.Total)); warnCnt > 0 {
							DevButton(c, fmt.Sprintf("Warn %d", warnCnt), BtnToggle, DevButtonOpts{
								Icon:      icon.AlertTriangle,
								HasIcon:   !compact,
								Compact:   true,
								Active:    true,
								Accent:    ColAmber,
								Fill:      ColAmberFill,
								TestID:    "devtools-perf-warn-badge",
								AriaLabel: fmt.Sprintf("Inspect %d L2 warnings", warnCnt),
							}, func() {
								st.JumpToWarnings("Perf")
							})
						}
						ico := icon.Pause
						if !recording {
							ico = icon.Play
						}
						DevIconButton(c, ico, BtnToggle, DevButtonOpts{
							Compact:   true,
							Active:    recording,
							Accent:    ColEmerald,
							Fill:      ColEmeraldFill,
							TestID:    "devtools-perf-record-btn",
							AriaLabel: "Toggle Frame Recording",
						}, func() {
							st.PerfRecording.Set(!st.PerfRecording.Peek())
						})
						DevIconButton(c, icon.Camera, BtnSecondary, DevButtonOpts{
							Compact:   true,
							TestID:    "devtools-perf-snap-btn",
							AriaLabel: "Capture Frame Snapshot",
						}, func() {
							st.CaptureSnapshotAsync()
						})
						if !compact {
							DevButton(c, "Export", BtnQuiet, DevButtonOpts{
								Icon:      icon.Copy,
								HasIcon:   true,
								Compact:   true,
								TestID:    "devtools-perf-export-btn",
								AriaLabel: "Export Perf Trace JSON",
							}, func() {
								st.ExportPerfTraceJSONAsync()
							})
						}
					})
				})

			HairlineH(c)

			ui.Box(c).W(ui.Fill).H(ui.Flex(1)).MinH(ui.Px(0)).Clip(ui.ClipRect).Body(func() {
				ui.Key(c, sub, func() {
					switch sub {
					case "scrubber":
						renderScrubberSubView(c, st, snap, selCapIdx, scrubItem, scrubSpan)
					case "jank":
						renderJankTabView(c, st, snap)
					case "xray":
						renderXraySubView(c, st, snap)
					case "pixel":
						renderPixelSubView(c, st, snap)
					case "tasks":
						renderTasksSubView(c, st, snap)
					case "atlas":
						renderAtlasSubView(c, st, snap)
					default:
						renderTimelineSubView(c, st, snap, selFrame, vpW)
					}
				})
			})
		})
	})
}

func renderTimelineSubView(c *ui.Ctx, st *Store, snap perfSnapshot, selFrameIdx int, vpW float32) {
	scrollSt := ui.Use[ui.ScrollState](c)
	hoveredHistIdx := ui.UseState(c, -1)
	hoveredAllIdx := hoveredHistIdx.Get(c)

	vp := widgets.TimelineViewport{Span: 120, FollowLive: true}
	if st.TimelineViewport != nil {
		vp = st.TimelineViewport.Peek()
	}
	totalFrames := len(snap.frames)
	clamped := vp.Clamp(totalFrames, 8, float64(max(totalFrames, 8)))
	start := min(max(int(math.Floor(clamped.Start)), 0), totalFrames)
	end := min(max(int(math.Ceil(clamped.Start+clamped.Span)), start), totalFrames)
	if start == end && totalFrames > 0 {
		start = max(totalFrames-min(int(math.Round(clamped.Span)), totalFrames), 0)
		end = totalFrames
	}
	window := snap.frames[start:end]
	zoomWin := max(int(math.Round(clamped.Span)), 1)
	panOff := max(totalFrames-end, 0)
	if clamped.FollowLive {
		panOff = 0
	}

	ui.Col(c).Fill().Body(func() {
		renderPerfProfilerToolbar(c, st, totalFrames, zoomWin, panOff, clamped, vpW)
		HairlineH(c)

		pane.ScrollArea(c, scrollSt, func(c *ui.Ctx) {
			ui.Col(c).W(ui.Fill).H(ui.Hug).Body(func() {
				renderTimelineKPIStrip(c, snap, window, vpW)
				HairlineH(c)
				renderTimelineHistogramAndLegend(c, st, snap, selFrameIdx, hoveredHistIdx)
				HairlineH(c)
				renderInspectedFrameStrip(c, st, snap, hoveredAllIdx, selFrameIdx, vpW)
				HairlineH(c)
				ui.Box(c).W(ui.Fill).H(ui.Hug).Bg(ColWell).PadXY(10, 10).Body(func() {
					ui.Col(c).W(ui.Fill).Gap(10).Body(func() {
						if len(snap.warnings.Warnings) > 0 {
							renderDevWarningsSection(c, st, snap.warnings, false)
						}
						renderJankTriageSection(c, st, snap)
					})
				})
			})
		}, pane.ScrollAreaOpts{
			Axes:          ui.ScrollVertical,
			ScrollbarSize: 7,
			Label:         "Timeline view",
			TestID:        "perf-timeline-scroll",
			RenderVBar:    devScrollVBar,
		}).W(ui.Fill).H(ui.Flex(1)).MinH(ui.Px(0))
	})
}

func renderPerfProfilerToolbar(c *ui.Ctx, st *Store, totalFrames, zoomWin, panOff int, vp widgets.TimelineViewport, vpW float32) {
	perfLive := st.PerfLive != nil && st.PerfLive.Peek()
	curTool := widgets.TimelineDragPan
	if st.TimelineTool != nil {
		curTool = st.TimelineTool.Peek()
	}
	maxSpan := float64(max(totalFrames, 8))
	narrow := vpW < 500

	liveLbl := "Live"
	panLbl, selLbl := "Pan", "Select"
	if narrow {
		panLbl, selLbl = "Pan", "Sel"
	}

	ui.Col(c).W(ui.Fill).H(ui.Hug).Bg(ColChrome).PadXY(10, 6).Gap(5).Body(func() {
		ui.Row(c).W(ui.Fill).H(ui.Px(24)).Gap(4).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
			ToolbarGroup(c, func() {
				DevButton(c, liveLbl, BtnToggle, DevButtonOpts{
					Icon:      icon.Zap,
					HasIcon:   true,
					Compact:   true,
					Active:    perfLive,
					Accent:    ColEmerald,
					Fill:      ColEmeraldFill,
					TestID:    "perf-live-toggle",
					AriaLabel: "Toggle Live Frame Streaming",
				}, func() {
					if st.PerfLive != nil {
						next := !st.PerfLive.Peek()
						st.PerfLive.Set(next)
						if st.TimelineViewport != nil {
							curVP := st.TimelineViewport.Peek()
							curVP.FollowLive = next
							st.TimelineViewport.Set(curVP)
						}
						if next {
							st.RefreshMask(RefreshMaskPerf)
						}
					}
				})
				DevButton(c, panLbl, BtnToggle, DevButtonOpts{
					Compact:   true,
					Active:    curTool == widgets.TimelineDragPan,
					Accent:    ColIce,
					Fill:      ColIceFill,
					TestID:    "perf-tool-pan",
					AriaLabel: "Pan Timeline Drag Tool",
				}, func() {
					st.TimelineTool.Set(widgets.TimelineDragPan)
				})
				DevButton(c, selLbl, BtnToggle, DevButtonOpts{
					Compact:   true,
					Active:    curTool == widgets.TimelineDragSelect,
					Accent:    ColIce,
					Fill:      ColIceFill,
					TestID:    "perf-tool-range",
					AriaLabel: "Range Select Timeline Tool",
				}, func() {
					st.TimelineTool.Set(widgets.TimelineDragSelect)
				})
			})

			ToolbarGroup(c, func() {
				zoomPresets := []struct {
					win   int
					label string
				}{
					{60, "60f"},
					{120, "120f"},
					{240, "240f"},
					{480, "All"},
				}
				for i, zp := range zoomPresets {
					preset := zp
					active := zoomWin == preset.win || (preset.win == 480 && totalFrames > 0 && zoomWin >= totalFrames && preset.label == "All" && zoomWin > 240)
					ui.Key(c, i, func() {
						DevButton(c, preset.label, BtnToggle, DevButtonOpts{
							Compact:   true,
							Active:    active,
							TestID:    fmt.Sprintf("perf-zoom-%d", preset.win),
							AriaLabel: "Zoom " + preset.label,
						}, func() {
							next := vp
							if preset.win == 480 && totalFrames > 0 {
								next = vp.FitAll(totalFrames, 8)
							} else {
								next.Span = float64(preset.win)
							}
							st.SyncTimelineViewport(next)
						})
					})
				}

				DevIconButton(c, icon.ZoomIn, BtnSecondary, DevButtonOpts{
					Compact:   true,
					TestID:    "perf-zoom-in",
					AriaLabel: "Zoom in timeline",
				}, func() {
					st.SyncTimelineViewport(vp.ZoomAt(0.75, 0.5, totalFrames, 8, maxSpan))
				})
				DevIconButton(c, icon.ZoomOut, BtnSecondary, DevButtonOpts{
					Compact:   true,
					TestID:    "perf-zoom-out",
					AriaLabel: "Zoom out timeline",
				}, func() {
					st.SyncTimelineViewport(vp.ZoomAt(1.33, 0.5, totalFrames, 8, maxSpan))
				})
				panStep := max(vp.Span*0.25, 4)
				DevButton(c, "‹", BtnSecondary, DevButtonOpts{
					Compact:   true,
					TestID:    "perf-pan-prev",
					AriaLabel: "Pan earlier frames",
				}, func() {
					st.SyncTimelineViewport(vp.PanBy(-panStep, totalFrames, 8, maxSpan))
				})
				DevButton(c, "›", BtnSecondary, DevButtonOpts{
					Compact:   true,
					TestID:    "perf-pan-next",
					AriaLabel: "Pan newer frames",
				}, func() {
					st.SyncTimelineViewport(vp.PanBy(panStep, totalFrames, 8, maxSpan))
				})
				if !narrow {
					DevButton(c, "Clear", BtnQuiet, DevButtonOpts{
						Icon:      icon.Trash,
						HasIcon:   true,
						Compact:   true,
						TestID:    "perf-clear-btn",
						AriaLabel: "Clear Perf Timeline",
					}, func() {
						st.ClearPerf()
					})
				}
			})
		})
	})
	_ = panOff
}

func renderTimelineKPIStrip(c *ui.Ctx, snap perfSnapshot, window []probe.FrameRecord, vpW float32) {
	var lastMS, avgMS, p95MS, maxMS float32
	var fps float32
	var items, draws uint32
	hasFrames := len(window) > 0
	if hasFrames {
		var sum float32
		totals := make([]float32, len(window))
		for i, rec := range window {
			t := frameTotalMS(rec)
			totals[i] = t
			sum += t
			if t > maxMS {
				maxMS = t
			}
		}
		slices.Sort(totals)
		p95Idx := min(int(float64(len(totals)-1)*0.95), len(totals)-1)
		p95MS = totals[p95Idx]

		lastRec := window[len(window)-1]
		lastMS = frameTotalMS(lastRec)
		avgMS = sum / float32(len(window))
		if avgMS > 0 {
			fps = min(1000.0/avgMS, 240.0)
		}
		items = lastRec.ItemCount
		if items == 0 {
			items = lastRec.Instances
		}
		draws = lastRec.Draws
	} else {
		items = uint32(snap.activeCap.ItemCount)
		draws = uint32(snap.activeCap.SpanCount)
	}

	budgetMS := snap.janks.ThresholdMS
	if budgetMS <= 0 {
		budgetMS = 16.6
	}
	budgetCol := ColEmerald
	if snap.overlayMask == "off" && len(snap.janks.Frames) > 0 {
		budgetCol = ColCoral
	}

	lastStr, p95Str, maxStr, fpsStr := "--", "--", "--", "--"
	lastCol, avgCol, p95Col, maxCol := ColTextDim, ColTextDim, ColTextDim, ColTextDim
	if hasFrames {
		lastStr = fmt.Sprintf("%.2fms", lastMS)
		p95Str = fmt.Sprintf("%.2fms", p95MS)
		maxStr = fmt.Sprintf("%.2fms", maxMS)
		if fps > 0 {
			fpsStr = fmt.Sprintf("%.0f", fps)
		}
		lastCol = frameBudgetColor(lastMS)
		avgCol = frameBudgetColor(avgMS)
		p95Col = frameBudgetColor(p95MS)
		maxCol = frameBudgetColor(maxMS)
	}

	ui.Box(c).
		W(ui.Fill).
		H(ui.Hug).
		Bg(ColWell).
		PadXY(10, 8).
		Access(ui.Access{Role: input.RoleGroup, Label: "Performance KPI Strip", TestID: "perf-kpi-strip"}).
		Body(func() {
			if vpW >= 620 {
				ui.Key(c, "wide", func() {
					ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Body(func() {
						DevMetricCell(c, "FPS", fpsStr, avgCol)
						DevMetricCell(c, "LAST", lastStr, lastCol)
						DevMetricCell(c, "P95", p95Str, p95Col)
						DevMetricCell(c, "MAX", maxStr, maxCol)
						DevMetricCell(c, "BUDGET", fmt.Sprintf("%.1fms", budgetMS), budgetCol)
						DevMetricCell(c, "ITEMS/D", fmt.Sprintf("%d/%d", items, draws), ColBlue)
					})
				})
				return
			}
			ui.Key(c, "narrow", func() {
				ui.Col(c).W(ui.Fill).H(ui.Hug).Gap(6).Body(func() {
					ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Body(func() {
						DevMetricCell(c, "FPS", fpsStr, avgCol)
						DevMetricCell(c, "P95", p95Str, p95Col)
						DevMetricCell(c, "MAX", maxStr, maxCol)
					})
					ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Body(func() {
						DevMetricCell(c, "LAST", lastStr, lastCol)
						DevMetricCell(c, "BUDGET", fmt.Sprintf("%.1fms", budgetMS), budgetCol)
						DevMetricCell(c, "ITEMS/D", fmt.Sprintf("%d/%d", items, draws), ColBlue)
					})
				})
			})
		})
}

func renderTimelineHistogramAndLegend(c *ui.Ctx, st *Store, snap perfSnapshot, selFrameIdx int, hoveredHistIdx *ui.State[int]) {
	samples := make([]widgets.BarSample, len(snap.frames))
	var markers []widgets.TimelineMarker
	jankSeqByIdx := make(map[int]uint64, len(snap.janks.Frames))
	for _, jf := range snap.janks.Frames {
		if jf.Seq == 0 {
			continue
		}
		for fi, rec := range snap.frames {
			if rec.Seq == jf.Seq {
				jankSeqByIdx[fi] = jf.Seq
				break
			}
		}
	}

	var peakMS float32
	for i, rec := range snap.frames {
		bMS := durMS(rec.Phases[probe.PhaseBuild])
		lMS := durMS(rec.Phases[probe.PhaseLayout])
		anMS := durMS(rec.Phases[probe.PhaseAnimate])
		cpMS := durMS(rec.Phases[probe.PhaseCompile])
		encMS := durMS(rec.Phases[probe.PhaseGPUEncode])
		presMS := durMS(rec.Phases[probe.PhaseGPUPresent])
		sum := bMS + lMS + anMS + cpMS + encMS + presMS
		tot := durMS(rec.Total)
		if sum <= 0 && tot > 0 {
			encMS = tot
		}
		peakMS = max(peakMS, max(sum, tot))
		id := rec.Frame
		if id == 0 {
			id = rec.Seq
		}
		samples[i] = widgets.BarSample{
			ID:    id,
			Label: fmt.Sprintf("F%d", id),
			Segments: []widgets.BarSegment{
				{Value: bMS, Color: ColIce, Label: "Build"},
				{Value: lMS, Color: ColViolet, Label: "Layout"},
				{Value: anMS, Color: ColBlue, Label: "Animate"},
				{Value: cpMS, Color: ColAmber, Label: "Compile"},
				{Value: encMS, Color: ColEmerald, Label: "GPU Enc"},
				{Value: presMS, Color: ColOrange, Label: "Present"},
			},
		}
		if !isOverlayActiveFrame(rec) && (rec.Flags&probe.FrameFlagJank != 0 || jankSeqByIdx[i] != 0) {
			markers = append(markers, widgets.TimelineMarker{
				Index: i,
				Color: ColCoral,
				Label: fmt.Sprintf("Jank F%d", id),
			})
		}
	}

	chartMax := max(float32(20.0), peakMS*1.15)
	minSpan := 8.0
	maxSpan := float64(max(len(samples), 8))
	dragTool := widgets.TimelineDragPan
	if st.TimelineTool != nil {
		dragTool = st.TimelineTool.Peek()
	}
	var activeSel widgets.TimelineSelection
	if st.TimelineSelection != nil {
		activeSel = st.TimelineSelection.Peek().Normalized(len(snap.frames))
	}

	ui.Col(c).W(ui.Fill).H(ui.Hug).Bg(ColPlate).PadXY(10, 8).Gap(6).Body(func() {
		if len(samples) == 0 {
			ui.Box(c).W(ui.Fill).H(ui.Px(120)).Bg(ColWell).Radius(CtrlRadius).Border(ui.Stroke(1, ColHairline)).Center().Body(func() {
				ui.Text(c, "Waiting for probe frame samples…", StyleMuted()).Fg(ColTextDim)
			})
		} else {
			widgets.TimelineChart(c, samples, st.TimelineViewport, func(c *ui.Ctx, parts widgets.TimelineChartParts) {
				parts.Root.W(ui.Fill).H(ui.Px(172))
				parts.Canvas.
					Fill().
					Bg(ColWell).
					Radius(CtrlRadius).
					Border(ui.Stroke(1, ColHairline))
			}, widgets.TimelineChartOpts{
				MaxValue:       chartMax,
				MinSpan:        minSpan,
				MaxSpan:        maxSpan,
				BarGap:         1,
				Radius:         1.5,
				SelectedIndex:  selFrameIdx,
				DragTool:       dragTool,
				Selection:      activeSel,
				SelectionColor: ColIce.WithAlpha(0.22),
				SelectedColor:  ColIceFill,
				HoverColor:     ui.RGBA(1, 1, 1, 0.14),
				CrosshairColor: ColIce.WithAlpha(0.75),
				RulerBg:        ColChrome,
				MinimapBg:      ColPlate,
				TextColor:      ColTextMuted,
				AccentColor:    ColIce,
				ShowRuler:      true,
				ShowMinimap:    true,
				Thresholds: []widgets.ThresholdLine{
					{Value: 16.6, Color: ColCoral, Label: "16.6ms (60Hz)"},
					{Value: 8.3, Color: ColAmber, Label: "8.3ms (120Hz)"},
				},
				Markers: markers,
				Label:   "Interactive Frame Timeline",
				TestID:  "perf-frame-histogram",
				OnHover: func(idx int) {
					if hoveredHistIdx != nil && hoveredHistIdx.Peek() != idx {
						hoveredHistIdx.Set(idx)
					}
				},
				OnSelect: func(idx int) {
					st.SelectedPerfFrame.Set(idx)
					if seq := jankSeqByIdx[idx]; seq != 0 {
						st.SelectJank(seq)
					}
				},
				OnSelectionChange: func(sel widgets.TimelineSelection) {
					st.TimelineSelection.Set(sel)
				},
				OnMarkerClick: func(_ int, sampleIdx int) {
					st.SelectedPerfFrame.Set(sampleIdx)
					if seq := jankSeqByIdx[sampleIdx]; seq != 0 {
						st.SelectJank(seq)
					}
				},
				OnViewportChange: func(vp widgets.TimelineViewport) {
					st.SyncTimelineViewport(vp)
				},
			})
		}

		if activeSel.Active && activeSel.End < len(snap.frames) {
			ui.Key(c, "sel-bar", func() {
				renderTimelineSelectionBar(c, st, snap.frames, activeSel)
			})
		}

		renderPhaseLegendWrap(c)
		ui.Text(c, "Drag to pan (Select tool or Shift+Drag for range) · Wheel to zoom · Minimap to scrub", StyleMonoSmall()).Fg(ColTextDim).Truncate(ui.TruncateEnd)
	})
}

func renderTimelineSelectionBar(c *ui.Ctx, st *Store, frames []probe.FrameRecord, sel widgets.TimelineSelection) {
	slice := frames[sel.Start : sel.End+1]
	if len(slice) == 0 {
		return
	}
	var sum, maxV float32
	janks := 0
	vals := make([]float32, len(slice))
	for i, rec := range slice {
		v := frameTotalMS(rec)
		vals[i] = v
		sum += v
		if v > maxV {
			maxV = v
		}
		if !isOverlayActiveFrame(rec) && (rec.Flags&probe.FrameFlagJank != 0 || v > 16.6) {
			janks++
		}
	}
	slices.Sort(vals)
	avgV := sum / float32(len(slice))
	p95V := vals[min(int(float64(len(vals)-1)*0.95), len(vals)-1)]
	jankCol := ColEmerald
	if janks > 0 {
		jankCol = ColCoral
	}

	ui.Wrap(c).W(ui.Fill).H(ui.Hug).
		Bg(ColIceFill.WithAlpha(0.55)).
		PadXY(8, 5).
		Gap(6).
		Radius(CtrlRadius).
		Border(ui.Stroke(1, ColIce.WithAlpha(0.5))).
		Align(ui.AlignSpaceBetween, ui.AlignCenter).
		Access(ui.Access{Role: input.RoleGroup, Label: "Timeline Range Selection", TestID: "perf-selection-bar"}).
		Body(func() {
			ui.Wrap(c).Gap(8).Cross(ui.AlignCenter).Body(func() {
				DevBadge(c, fmt.Sprintf("Slice %d..%d (%df)", sel.Start+1, sel.End+1, len(slice)), ColIce, ColChrome, ColIce.WithAlpha(0.5))
				renderMonoKV(c, "Avg", fmt.Sprintf("%.2fms", avgV), ColTextStrong)
				renderMonoKV(c, "P95", fmt.Sprintf("%.2fms", p95V), frameBudgetColor(p95V))
				renderMonoKV(c, "Max", fmt.Sprintf("%.2fms", maxV), frameBudgetColor(maxV))
				renderMonoKV(c, "Sum", fmt.Sprintf("%.1fms", sum), ColTextMuted)
				renderMonoKV(c, "Jank", strconv.Itoa(janks), jankCol)
			})
			ToolbarGroup(c, func() {
				DevButton(c, "Zoom Slice", BtnPrimary, DevButtonOpts{
					Icon:      icon.ZoomIn,
					HasIcon:   true,
					Compact:   true,
					TestID:    "perf-sel-zoom",
					AriaLabel: "Zoom Timeline to Selected Range",
				}, func() {
					st.SyncTimelineViewport(widgets.TimelineViewport{
						Start:      float64(sel.Start),
						Span:       max(float64(sel.Count()), 8),
						FollowLive: false,
					})
				})
				DevButton(c, "Export", BtnSecondary, DevButtonOpts{
					Icon:      icon.Copy,
					HasIcon:   true,
					Compact:   true,
					TestID:    "perf-sel-export",
					AriaLabel: "Export Selected Range JSON",
				}, func() {
					st.ExportPerfTraceJSONAsync()
				})
				DevIconButton(c, icon.Close, BtnQuiet, DevButtonOpts{
					Compact:   true,
					TestID:    "perf-sel-clear",
					AriaLabel: "Clear Timeline Selection",
				}, func() {
					st.TimelineSelection.Set(widgets.TimelineSelection{})
				})
			})
		})
}

func renderPhaseLegendWrap(c *ui.Ctx) {
	items := []struct {
		label string
		col   ui.Color
	}{
		{"Build", ColIce},
		{"Layout", ColViolet},
		{"Animate", ColBlue},
		{"Compile", ColAmber},
		{"GPU Enc", ColEmerald},
		{"Present", ColOrange},
		{"16.6ms", ColCoral},
		{"8.3ms", ColAmber},
	}
	ui.Wrap(c).W(ui.Fill).H(ui.Hug).Gap(8).Cross(ui.AlignCenter).Body(func() {
		for i, it := range items {
			item := it
			ui.Key(c, i, func() {
				ui.Row(c).H(ui.Hug).Gap(4).Cross(ui.AlignCenter).Body(func() {
					ui.Box(c).Size(ui.Px(6), ui.Px(6)).Radius(2).Bg(item.col)
					ui.Text(c, item.label, StyleMonoSmall()).Fg(ColTextMuted).NoWrap()
				})
			})
		}
	})
}

func renderInspectedFrameStrip(c *ui.Ctx, st *Store, snap perfSnapshot, hoveredIdx, selectedIdx int, vpW float32) {
	renderPhaseCell := func(name, val string, col ui.Color) {
		ui.Row(c).W(ui.Flex(1)).H(ui.Px(18)).Gap(3).Cross(ui.AlignCenter).Body(func() {
			ui.Box(c).Size(ui.Px(5), ui.Px(5)).Radius(2.5).Bg(col)
			ui.Text(c, name, StyleMonoSmall()).Fg(ColTextDim).NoWrap()
			ui.Text(c, val, StyleMonoSmall()).Fg(col).Truncate(ui.TruncateEnd)
		})
	}

	if len(snap.frames) == 0 {
		ui.Box(c).W(ui.Fill).H(ui.Px(34)).Bg(ColChrome).PadXY(10, 6).
			Access(ui.Access{Role: input.RoleGroup, Label: "Inspected Frame Breakdown", TestID: "perf-frame-breakdown"}).
			Body(func() {
				ui.Row(c).Fill().Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
					ui.Text(c, "No frames recorded yet — interact with app.", StyleMonoSmall()).Fg(ColTextDim).Truncate(ui.TruncateEnd)
					renderQuickSubButtons(c, st, true)
				})
			})
		return
	}

	idx := len(snap.frames) - 1
	tag, tagCol := "LATEST", ColTextMuted
	if hoveredIdx >= 0 && hoveredIdx < len(snap.frames) {
		idx, tag, tagCol = hoveredIdx, "HOVER", ColIce
	} else if selectedIdx >= 0 && selectedIdx < len(snap.frames) {
		idx, tag, tagCol = selectedIdx, "SELECT", ColViolet
	}

	rec := snap.frames[idx]
	totalMS := frameTotalMS(rec)
	totCol := frameBudgetColor(totalMS)
	capID, hasCap := findCaptureForFrame(rec, snap.janks, snap.captures)

	meta := fmt.Sprintf("#%d · %.2fms", max(rec.Frame, rec.Seq), totalMS)
	if rec.Wake != probe.WakeNone {
		meta += " · " + rec.Wake.String()
	}
	if rec.RebuiltScopes > 0 {
		meta += fmt.Sprintf(" · S:%d", rec.RebuiltScopes)
	}
	if rec.RootRebuild {
		meta += " · Root"
	}
	if isOverlayActiveFrame(rec) {
		meta += " · Overlay"
	}

	ui.Box(c).W(ui.Fill).H(ui.Hug).Bg(ColChrome).PadXY(10, 6).
		Access(ui.Access{Role: input.RoleGroup, Label: "Inspected Frame Breakdown", TestID: "perf-frame-breakdown"}).
		Body(func() {
			if vpW >= 660 {
				ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Clip(ui.ClipRect).Body(func() {
					ui.Row(c).W(ui.Flex(1)).MinW(ui.Px(0)).Gap(6).Cross(ui.AlignCenter).Shrink(1).Body(func() {
						DevBadge(c, tag, tagCol, ColWell, tagCol.WithAlpha(0.45))
						ui.Text(c, meta, StyleMonoSmall()).Fg(totCol).NoWrap()
						ui.Text(c, fmt.Sprintf("B:%.1f L:%.1f A:%.1f S:%.1f E:%.1f P:%.1f",
							durMS(rec.Phases[probe.PhaseBuild]),
							durMS(rec.Phases[probe.PhaseLayout]),
							durMS(rec.Phases[probe.PhaseAnimate]),
							durMS(rec.Phases[probe.PhaseCompile]),
							durMS(rec.Phases[probe.PhaseGPUEncode]),
							durMS(rec.Phases[probe.PhaseGPUPresent])),
							StyleMonoSmall()).Fg(ColTextMuted).Truncate(ui.TruncateEnd)
					})
					ToolbarGroup(c, func() {
						if hasCap {
							DevButton(c, fmt.Sprintf("Cap #%d", capID), BtnToggle, DevButtonOpts{
								Icon:      icon.Film,
								HasIcon:   true,
								Compact:   true,
								Active:    true,
								Accent:    ColIce,
								Fill:      ColIceFill,
								TestID:    "perf-frame-jump-capture",
								AriaLabel: fmt.Sprintf("Inspect Capture #%d", capID),
							}, func() {
								st.JumpToCapture(capID)
							})
						}
						renderQuickSubButtons(c, st, hasCap)
					})
				})
				return
			}
			ui.Col(c).W(ui.Fill).H(ui.Px(44)).Gap(4).Body(func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(22)).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Clip(ui.ClipRect).Body(func() {
					ui.Row(c).W(ui.Flex(1)).MinW(ui.Px(0)).Gap(6).Cross(ui.AlignCenter).Shrink(1).Body(func() {
						DevBadge(c, tag, tagCol, ColWell, tagCol.WithAlpha(0.45))
						ui.Text(c, meta, StyleMonoSmall()).Fg(totCol).Truncate(ui.TruncateEnd)
					})
					ToolbarGroup(c, func() {
						if hasCap {
							DevButton(c, fmt.Sprintf("#%d", capID), BtnToggle, DevButtonOpts{
								Icon:      icon.Film,
								HasIcon:   true,
								Compact:   true,
								Active:    true,
								Accent:    ColIce,
								Fill:      ColIceFill,
								TestID:    "perf-frame-jump-capture",
								AriaLabel: fmt.Sprintf("Inspect Capture #%d", capID),
							}, func() {
								st.JumpToCapture(capID)
							})
						}
						renderQuickSubButtons(c, st, true)
					})
				})
				ui.Row(c).W(ui.Fill).H(ui.Px(18)).Gap(4).Body(func() {
					renderPhaseCell("B", fmt.Sprintf("%.1f", durMS(rec.Phases[probe.PhaseBuild])), ColIce)
					renderPhaseCell("L", fmt.Sprintf("%.1f", durMS(rec.Phases[probe.PhaseLayout])), ColViolet)
					renderPhaseCell("A", fmt.Sprintf("%.1f", durMS(rec.Phases[probe.PhaseAnimate])), ColBlue)
					renderPhaseCell("S", fmt.Sprintf("%.1f", durMS(rec.Phases[probe.PhaseCompile])), ColAmber)
					renderPhaseCell("E", fmt.Sprintf("%.1f", durMS(rec.Phases[probe.PhaseGPUEncode])), ColEmerald)
					renderPhaseCell("P", fmt.Sprintf("%.1f", durMS(rec.Phases[probe.PhaseGPUPresent])), ColOrange)
				})
			})
		})
}

func renderQuickSubButtons(c *ui.Ctx, st *Store, iconCompact bool) {
	l1Lbl, scrubLbl, pixLbl := "L1", "Scrub", "Pixel"
	if iconCompact {
		l1Lbl, scrubLbl, pixLbl = "", "", ""
	}
	DevButton(c, l1Lbl, BtnQuiet, DevButtonOpts{
		Icon:      icon.Cpu,
		HasIcon:   true,
		Compact:   true,
		TestID:    "perf-quick-l1",
		AriaLabel: "Open L1 Runtime",
	}, func() {
		st.JumpToL1()
	})
	DevButton(c, scrubLbl, BtnQuiet, DevButtonOpts{
		Icon:      icon.Film,
		HasIcon:   true,
		Compact:   true,
		TestID:    "perf-quick-scrubber",
		AriaLabel: "Open Scrubber",
	}, func() {
		st.PerfSubView.Set("scrubber")
	})
	DevButton(c, pixLbl, BtnQuiet, DevButtonOpts{
		Icon:      icon.Target,
		HasIcon:   true,
		Compact:   true,
		TestID:    "perf-quick-pixel",
		AriaLabel: "Open Pixel Inspector",
	}, func() {
		st.PerfSubView.Set("pixel")
	})
}

func frameTotalMS(rec probe.FrameRecord) float32 {
	if t := durMS(rec.Total); t > 0 {
		return t
	}
	var sum time.Duration
	for _, ph := range rec.Phases {
		sum += ph
	}
	return durMS(sum)
}

func frameBudgetColor(ms float32) ui.Color {
	if ms > 16.6 {
		return ColCoral
	}
	if ms > 8.3 {
		return ColAmber
	}
	return ColEmerald
}

func durMS(d time.Duration) float32 {
	if d <= 0 {
		return 0
	}
	return float32(d) / float32(time.Millisecond)
}

func renderMonoKV(c *ui.Ctx, label, val string, valCol ui.Color) {
	ui.RichText(c,
		ui.TextSpan{Text: label + " ", Color: ColTextMuted},
		ui.TextSpan{Text: val, Color: valCol},
	).TextStyle(StyleMonoSmall()).NoWrap()
}
