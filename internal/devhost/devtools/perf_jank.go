package devtools

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"ekesti.dev/etch/internal/devhost/icon"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

func renderJankTabView(c *ui.Ctx, st *Store, snap perfSnapshot) {
	scrollSt := ui.Use[ui.ScrollState](c)
	pane.ScrollArea(c, scrollSt, func(c *ui.Ctx) {
		ui.Col(c).W(ui.Fill).H(ui.Hug).PadAll(10).Gap(10).Body(func() {
			renderJankTriageSection(c, st, snap)
		})
	}, pane.ScrollAreaOpts{
		Axes:          ui.ScrollVertical,
		ScrollbarSize: 7,
		Label:         "Jank Triage",
		TestID:        "perf-jank-scroll",
		RenderVBar:    devScrollVBar,
	}).W(ui.Fill).H(ui.Flex(1)).MinH(ui.Px(0))
}

// isOverlayActiveFrame reports whether rec was recorded while a GPU debug overlay was active.
func isOverlayActiveFrame(rec probe.FrameRecord) bool {
	return rec.Flags&probe.FrameFlagOverlayActive != 0
}

// filterJankFrames excludes jank entries corresponding to frames flagged with
// probe.FrameFlagOverlayActive so GPU debug overlays do not pollute jank triage
// or status badges. Zero allocations when no overlay-active frames exist.
func filterJankFrames(janks []ctl.JankFrameEntry, frames []probe.FrameRecord) []ctl.JankFrameEntry {
	if len(janks) == 0 || len(frames) == 0 {
		return janks
	}
	hasOverlay := false
	for i := range frames {
		if isOverlayActiveFrame(frames[i]) {
			hasOverlay = true
			break
		}
	}
	if !hasOverlay {
		return janks
	}
	var overlaySeqs map[uint64]struct{}
	var overlayFrames map[uint64]struct{}
	var overlayTS map[int64]struct{}
	for i := range frames {
		rec := frames[i]
		if !isOverlayActiveFrame(rec) {
			continue
		}
		if rec.Seq != 0 {
			if overlaySeqs == nil {
				overlaySeqs = make(map[uint64]struct{})
			}
			overlaySeqs[rec.Seq] = struct{}{}
		}
		if rec.Frame != 0 {
			if overlayFrames == nil {
				overlayFrames = make(map[uint64]struct{})
			}
			overlayFrames[rec.Frame] = struct{}{}
		}
		if rec.Timestamp > 0 {
			if overlayTS == nil {
				overlayTS = make(map[int64]struct{})
			}
			overlayTS[rec.Timestamp.Nanoseconds()] = struct{}{}
		}
	}
	out := make([]ctl.JankFrameEntry, 0, len(janks))
	for _, entry := range janks {
		if entry.Seq != 0 {
			if _, ok := overlaySeqs[entry.Seq]; ok {
				continue
			}
		}
		if entry.Frame != 0 {
			if _, ok := overlayFrames[entry.Frame]; ok {
				continue
			}
		}
		if entry.TimestampNS > 0 {
			if _, ok := overlayTS[entry.TimestampNS]; ok {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}

const (
	devtoolsCaptureMatchMaxDeltaNS = int64(250 * time.Millisecond)
	devtoolsCaptureSeqTieWindowNS  = int64(2 * time.Millisecond)
)

func findCaptureForFrame(rec probe.FrameRecord, jank ctl.JankBundleResult, captures []ctl.FrameCaptureSummary) (uint64, bool) {
	for _, jf := range jank.Frames {
		if jf.CaptureID != 0 && ((rec.Seq != 0 && jf.Seq == rec.Seq) || (rec.Timestamp > 0 && jf.TimestampNS == rec.Timestamp.Nanoseconds())) {
			return jf.CaptureID, true
		}
	}
	if rec.Timestamp > 0 && len(captures) > 0 {
		ts := rec.Timestamp.Nanoseconds()
		var bestID uint64
		bestDiff := int64(-1)
		bestSeqMatch := false
		for _, cp := range captures {
			if cp.CaptureID == 0 {
				continue
			}
			cts := cp.ClientTimestampNS
			if cts <= 0 {
				cts = cp.TimestampNS
			}
			if cts <= 0 {
				continue
			}
			d := cts - ts
			if d < 0 {
				d = -d
			}
			if d > devtoolsCaptureMatchMaxDeltaNS {
				continue
			}
			seqMatch := rec.Frame != 0 && cp.FrameSeq == rec.Frame
			if bestID == 0 {
				bestID, bestDiff, bestSeqMatch = cp.CaptureID, d, seqMatch
				continue
			}
			if seqMatch && !bestSeqMatch && d <= bestDiff+devtoolsCaptureSeqTieWindowNS {
				bestID, bestDiff, bestSeqMatch = cp.CaptureID, d, true
			} else if (!bestSeqMatch || seqMatch) && d < bestDiff {
				bestID, bestDiff, bestSeqMatch = cp.CaptureID, d, seqMatch
			} else if bestSeqMatch && !seqMatch && d+devtoolsCaptureSeqTieWindowNS < bestDiff {
				bestID, bestDiff, bestSeqMatch = cp.CaptureID, d, false
			}
		}
		if bestID != 0 {
			return bestID, true
		}
	}
	return 0, false
}

func jankEntryKey(entry ctl.JankFrameEntry, idx int) uint64 {
	if entry.Seq != 0 {
		return entry.Seq
	}
	if entry.TimestampNS > 0 {
		return uint64(entry.TimestampNS)
	}
	return uint64(idx + 1)
}

func renderJankTriageSection(c *ui.Ctx, st *Store, snap perfSnapshot) {
	thr := snap.janks.ThresholdMS
	if thr <= 0 {
		thr = 16.6
	}
	overlayMode := NormalizeOverlayMask(snap.overlayMask)
	overlayActive := overlayMode != "off"
	outCol, outBg := ColEmerald, ColEmeraldFill
	if !overlayActive && len(snap.janks.Frames) > 0 {
		outCol, outBg = ColCoral, ColCoralFill
	}
	var selJankSeq uint64
	if st.SelectedJankSeq != nil {
		selJankSeq = st.SelectedJankSeq.Peek()
	}

	DevCard(c, fmt.Sprintf("JANK OUTLIERS > %.1fms", thr), icon.Flame, true, func() {
		if overlayActive {
			DevBadge(c, fmt.Sprintf("OVERLAY: %s · MUTED", strings.ToUpper(overlayMode)), ColIce, ColIceFill, ColIce.WithAlpha(0.45))
			return
		}
		DevBadge(c, fmt.Sprintf("%d outliers", len(snap.janks.Frames)), outCol, outBg, outCol.WithAlpha(0.45))
	}, func() {
		if overlayActive {
			ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Cross(ui.AlignCenter).Body(func() {
				icon.Icon(c, icon.Eye, icon.IconOpts{Size: 13, Color: ColIce})
				ui.Text(c, fmt.Sprintf("GPU overlay (%s) active — overlay frames excluded from jank warnings.", overlayMode), StyleMonoSmall()).Fg(ColTextDim).Shrink(1)
			})
			if len(snap.janks.Frames) == 0 {
				return
			}
		}
		if len(snap.janks.Frames) == 0 {
			ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Cross(ui.AlignCenter).Body(func() {
				icon.Icon(c, icon.Check, icon.IconOpts{Size: 13, Color: ColEmerald})
				ui.Text(c, "No slow frames captured above budget.", StyleMonoSmall()).Fg(ColTextDim).Shrink(1)
			})
			return
		}

		for i, entry := range snap.janks.Frames {
			key := jankEntryKey(entry, i)
			isSel := selJankSeq != 0 && key == selJankSeq
			ui.Key(c, i, func() {
				renderJankRow(c, st, snap, i, key, entry, isSel)
				if isSel {
					ui.Key(c, "wf", func() {
						renderJankWaterfallDetailCard(c, st, snap, entry, thr)
					})
				}
				if i+1 < len(snap.janks.Frames) {
					HairlineH(c)
				}
			})
		}
	})
}

func renderJankRow(c *ui.Ctx, st *Store, snap perfSnapshot, idx int, key uint64, entry ctl.JankFrameEntry, selected bool) {
	totalMS := float64(entry.TotalNS) / 1e6
	phases := []struct {
		name string
		ns   int64
		col  ui.Color
	}{
		{"Build", entry.BuildNS, ColIce},
		{"Layout", entry.LayoutNS, ColViolet},
		{"Animate", entry.AnimateNS, ColBlue},
		{"Compile", entry.CompileNS, ColAmber},
		{"GPU", entry.RenderNS, ColEmerald},
	}

	topName := "GPU"
	var topNS int64
	for _, ph := range phases {
		if ph.ns > topNS {
			topNS = ph.ns
			topName = ph.name
		}
	}

	bg := ColPlate
	if selected {
		bg = ColActive
	}
	chev := icon.ChevronRight
	if selected {
		chev = icon.ChevronDown
	}
	toggleSelect := func() {
		if selected {
			st.SelectJank(0)
		} else {
			st.SelectJank(key)
		}
	}

	h := ui.Col(c).W(ui.Fill).H(ui.Hug).
		Bg(bg).
		Radius(CtrlRadius).
		PadXY(8, 7).
		Gap(5).
		Focusable().
		Cursor(input.CursorPointer).
		Access(ui.Access{
			Role:    input.RoleButton,
			Label:   fmt.Sprintf("Inspect Jank Frame %d", key),
			TestID:  fmt.Sprintf("perf-jank-card-%d", key),
			Actions: input.ActionPress,
			OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
				if kind == input.AccessPress {
					toggleSelect()
					return true
				}
				return false
			},
		}).
		OnClick(func(*ui.InputEvent) {
			toggleSelect()
		})
	if !selected {
		h = h.Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ColHover), Spring: ui.SpringSnappy()})
	}
	h.Body(func() {
		ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
			ui.Row(c).Gap(5).Cross(ui.AlignCenter).Shrink(1).Body(func() {
				icon.Icon(c, chev, icon.IconOpts{Size: 12, Color: ColTextMuted})
				ui.RichText(c,
					ui.TextSpan{Text: fmt.Sprintf("Seq #%d ", key), Color: ColTextStrong},
					ui.TextSpan{Text: fmt.Sprintf("%.2fms ", totalMS), Color: ColCoral},
					ui.TextSpan{Text: fmt.Sprintf("· Peak %s (%.1fms) · %dp/%db", topName, float64(topNS)/1e6, entry.PrimCount, entry.BatchCount), Color: ColTextMuted},
				).TextStyle(StyleMonoSmall()).Truncate(ui.TruncateEnd)
			})

			if entry.CaptureID != 0 {
				DevButton(c, fmt.Sprintf("Cap #%d", entry.CaptureID), BtnToggle, DevButtonOpts{
					Icon:      icon.Film,
					HasIcon:   true,
					Compact:   true,
					Active:    true,
					Accent:    ColIce,
					Fill:      ColIceFill,
					StopProp:  true,
					TestID:    fmt.Sprintf("perf-jank-inspect-%d", entry.CaptureID),
					AriaLabel: fmt.Sprintf("Inspect Capture #%d", entry.CaptureID),
				}, func() {
					st.JumpToCapture(entry.CaptureID)
				})
			}
		})

		if entry.Cause != "" {
			ui.Text(c, entry.Cause, StyleMonoSmall()).Fg(ColAmber).Truncate(ui.TruncateEnd).W(ui.Fill)
		}

		// Proportional 4px phase micro-bar.
		ui.Row(c).W(ui.Fill).H(ui.Px(4)).Radius(2).Bg(ColWell).Clip(ui.ClipRounded).Body(func() {
			hasPos := false
			for pi, ph := range phases {
				if ph.ns <= 0 {
					continue
				}
				hasPos = true
				ui.Key(c, pi, func() {
					ui.Box(c).W(ui.Flex(float32(ph.ns))).H(ui.Fill).Bg(ph.col)
				})
			}
			if !hasPos {
				ui.Box(c).Fill().Bg(ColCoral.WithAlpha(0.45))
			}
		})

		if len(entry.DirtyScopes) > 0 {
			ui.Wrap(c).W(ui.Fill).H(ui.Hug).Gap(4).Body(func() {
				for si, scope := range entry.DirtyScopes {
					sc := scope
					ui.Key(c, si, func() {
						DevButton(c, sc, BtnSecondary, DevButtonOpts{
							Compact:   true,
							StopProp:  true,
							TestID:    fmt.Sprintf("perf-jank-scope-%d-%d", idx, si),
							AriaLabel: "Scope " + sc,
						}, func() {
							selectScopeNodeOrFilter(st, snap.nodes, sc)
						})
					})
				}
			})
		}
	})
}

func synthesizeJankCause(entry ctl.JankFrameEntry) string {
	if entry.Cause != "" {
		return entry.Cause
	}
	parts := make([]string, 0, 4)
	if entry.RootRebuild {
		parts = append(parts, "Root rebuild")
	} else if entry.RebuiltScopes > 0 {
		parts = append(parts, fmt.Sprintf("%d rebuilt scopes", entry.RebuiltScopes))
	}
	if entry.WakeReason != "" && entry.WakeReason != "none" {
		parts = append(parts, "Wake:"+entry.WakeReason)
	}
	if entry.FullDamage {
		parts = append(parts, "Full damage")
	}
	if entry.BlurPasses > 0 {
		parts = append(parts, fmt.Sprintf("%d blur passes", entry.BlurPasses))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("Frame exceeded budget with %dp / %db", entry.PrimCount, entry.BatchCount)
	}
	return strings.Join(parts, " · ")
}

func renderJankWaterfallDetailCard(c *ui.Ctx, st *Store, snap perfSnapshot, entry ctl.JankFrameEntry, thr float64) {
	totalNS := entry.TotalNS
	if totalNS <= 0 {
		totalNS = entry.InputNS + entry.AnimateNS + entry.BuildNS + entry.LayoutNS + entry.CompileNS + entry.RenderNS + entry.AccessNS
	}
	totalMS := float64(totalNS) / 1e6
	overMS := max(totalMS-thr, 0)

	type wfPhase struct {
		name string
		ns   int64
		col  ui.Color
	}
	phases := make([]wfPhase, 0, 7)
	if entry.InputNS > 0 {
		phases = append(phases, wfPhase{"Input", entry.InputNS, ColTextMuted})
	}
	if entry.AnimateNS > 0 {
		phases = append(phases, wfPhase{"Animate", entry.AnimateNS, ColLife})
	}
	phases = append(phases,
		wfPhase{"Build", entry.BuildNS, ColIce},
		wfPhase{"Layout", entry.LayoutNS, ColViolet},
		wfPhase{"Compile", entry.CompileNS, ColAmber},
		wfPhase{"GPU Render", entry.RenderNS, ColEmerald},
	)
	if entry.AccessNS > 0 {
		phases = append(phases, wfPhase{"Access", entry.AccessNS, ColOrange})
	}

	ui.Col(c).
		W(ui.Fill).
		H(ui.Hug).
		Bg(ColChrome).
		PadXY(10, 9).
		Gap(7).
		Radius(CtrlRadius).
		Border(ui.Stroke(1, ColCoral.WithAlpha(0.75))).
		Access(ui.Access{Role: input.RoleGroup, Label: fmt.Sprintf("Jank Waterfall Frame %d", entry.Seq), TestID: "perf-jank-waterfall"}).
		Body(func() {
			ui.Row(c).W(ui.Fill).H(ui.Hug).Gap(6).Align(ui.AlignSpaceBetween, ui.AlignCenter).Body(func() {
				ui.RichText(c,
					ui.TextSpan{Text: fmt.Sprintf("WATERFALL · Seq #%d ", entry.Seq), Color: ColIce},
					ui.TextSpan{Text: fmt.Sprintf("%.2fms ", totalMS), Color: ColCoral},
					ui.TextSpan{Text: fmt.Sprintf("(+%.2fms > %.1fms)", overMS, thr), Color: ColTextMuted},
				).TextStyle(StyleMonoSmall()).Truncate(ui.TruncateEnd)

				DevIconButton(c, icon.Close, BtnQuiet, DevButtonOpts{
					Compact:   true,
					StopProp:  true,
					TestID:    "perf-jank-waterfall-close",
					AriaLabel: "Close Waterfall Detail",
				}, func() {
					st.SelectJank(0)
				})
			})

			ui.Row(c).W(ui.Fill).H(ui.Hug).PadXY(8, 5).Gap(6).
				Radius(CtrlRadius - 1).
				Bg(ColCoralFill.WithAlpha(0.65)).
				Border(ui.Stroke(1, ColCoral.WithAlpha(0.4))).
				Cross(ui.AlignCenter).
				Body(func() {
					icon.Icon(c, icon.AlertTriangle, icon.IconOpts{Size: 13, Color: ColCoral})
					ui.Text(c, synthesizeJankCause(entry), StyleMonoSmall()).Fg(ColTextStrong).Shrink(1)
				})

			for pi, ph := range phases {
				pct := float32(0)
				if totalNS > 0 && ph.ns > 0 {
					pct = min(max(float32(ph.ns)/float32(totalNS), 0.02), 1)
				}
				phMS := float64(ph.ns) / 1e6
				pctWhole := float64(0)
				if totalNS > 0 {
					pctWhole = float64(ph.ns) * 100.0 / float64(totalNS)
				}
				ui.Key(c, pi, func() {
					ui.Row(c).W(ui.Fill).H(ui.Px(17)).Gap(6).Cross(ui.AlignCenter).Body(func() {
						ui.Text(c, ph.name, StyleMonoSmall()).W(ui.Px(74)).Fg(ColTextMuted).NoWrap()
						ui.Row(c).W(ui.Flex(1)).MinW(ui.Px(40)).H(ui.Px(7)).
							Radius(3).Bg(ColWell).Border(ui.Stroke(1, ColHairline)).Clip(ui.ClipRounded).
							Body(func() {
								if pct > 0 {
									ui.Box(c).W(ui.Pct(pct)).H(ui.Fill).Bg(ph.col)
								}
							})
						ui.Text(c, fmt.Sprintf("%.2fms (%2.0f%%)", phMS, pctWhole), StyleMonoSmall()).W(ui.Px(82)).Fg(ph.col).NoWrap()
					})
				})
			}

			if entry.Host != nil {
				ui.Text(c, fmt.Sprintf("Process A Host: queue=%.2fms · decode=%.2fms · render=%.2fms · present=%.2fms · draws=%d",
					float64(entry.Host.HostQueueWaitNS)/1e6, float64(entry.Host.HostDecodeNS)/1e6,
					float64(entry.Host.HostRenderAppNS)/1e6, float64(entry.Host.HostPresentNS)/1e6, entry.Host.HostDraws),
					StyleMonoSmall()).Fg(ColAmber)
			}

			ui.Wrap(c).W(ui.Fill).H(ui.Hug).Gap(5).Cross(ui.AlignCenter).Body(func() {
				renderMonoKV(c, "Scene", fmt.Sprintf("%dp / %db", entry.PrimCount, entry.BatchCount), ColTextStrong)
				if entry.ResidencyTier != "" {
					DevBadge(c, "Res:"+entry.ResidencyTier, ColEmerald, ColEmeraldFill, ColEmerald.WithAlpha(0.4))
				}
				if entry.UploadedBytes > 0 {
					DevBadge(c, "Up:"+fmtBytes(entry.UploadedBytes), ColAmber, ColAmberFill, ColAmber.WithAlpha(0.4))
				}
				for si, sid := range entry.ScopeIDs {
					scopeID := sid
					ui.Key(c, si, func() {
						DevButton(c, fmt.Sprintf("Scope S%d", scopeID), BtnToggle, DevButtonOpts{
							Compact:   true,
							Active:    true,
							Accent:    ColAmber,
							Fill:      ColAmberFill,
							StopProp:  true,
							TestID:    fmt.Sprintf("perf-waterfall-scope-%d", scopeID),
							AriaLabel: fmt.Sprintf("Inspect Scope S%d in Elements", scopeID),
						}, func() {
							st.JumpToScope(scopeID)
						})
					})
				}
			})

			ui.Wrap(c).W(ui.Fill).H(ui.Hug).Gap(6).Cross(ui.AlignCenter).Body(func() {
				if entry.CaptureID != 0 {
					DevButton(c, fmt.Sprintf("Scrub L0 Cap #%d", entry.CaptureID), BtnPrimary, DevButtonOpts{
						Icon:      icon.Film,
						HasIcon:   true,
						Compact:   true,
						StopProp:  true,
						TestID:    "perf-waterfall-inspect-cap",
						AriaLabel: "Inspect in Draw-Order Scrubber",
					}, func() {
						st.JumpToCapture(entry.CaptureID)
					})
				}
				DevButton(c, "L1 Runtime", BtnSecondary, DevButtonOpts{
					Icon:      icon.Cpu,
					HasIcon:   true,
					Compact:   true,
					StopProp:  true,
					TestID:    "perf-waterfall-l1",
					AriaLabel: "Open L1 Runtime tab",
				}, func() {
					st.JumpToL1()
				})
				DevButton(c, "Atlas Memory", BtnSecondary, DevButtonOpts{
					Icon:      icon.Grid,
					HasIcon:   true,
					Compact:   true,
					StopProp:  true,
					TestID:    "perf-waterfall-atlas",
					AriaLabel: "Open Atlas Memory",
				}, func() {
					st.JumpToAtlas(fmt.Sprintf("Perf Jank #%d", entry.Seq))
				})
				if len(snap.nodes) > 0 {
					firstID := uint64(snap.nodes[0].ID)
					DevButton(c, "Elements", BtnQuiet, DevButtonOpts{
						Icon:      icon.Layers,
						HasIcon:   true,
						Compact:   true,
						StopProp:  true,
						TestID:    "perf-waterfall-elements",
						AriaLabel: "Jump to Elements Tree",
					}, func() {
						id := st.SelectedNodeID.Peek()
						if id == 0 {
							id = firstID
						}
						st.JumpToElement(id)
					})
				}
			})
		})
}

func selectScopeNodeOrFilter(st *Store, nodes []ui.DevNodeInfo, scope string) {
	if st == nil {
		return
	}
	for _, n := range nodes {
		if n.TestID == scope || n.Label == scope {
			st.JumpToElement(uint64(n.ID))
			return
		}
	}
	trimmed := strings.TrimPrefix(scope, "node:")
	if id, err := strconv.ParseUint(trimmed, 10, 64); err == nil && id != 0 {
		st.JumpToElement(id)
		return
	}
	st.TreeFilter.Set(scope)
	st.SetTab(TabElements)
}
