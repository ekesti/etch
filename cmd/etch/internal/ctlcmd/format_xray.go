package ctlcmd

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/term"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func formatCapabilitiesHuman(data jsontext.Value, st term.Styler) string {
	var caps ctl.Capabilities
	if err := json.Unmarshal(data, &caps); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Capabilities"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d commands)", len(caps.Commands))))

	fmt.Fprintf(&b, "  %-12s live_host=%s  attached_panel=%s  frame_capture=%s  explain_pixel=%s  state_vault=%s  screenshot=%s  chain=%s  rules=%s",
		st.Gray("features:"),
		formatBoolFlag(st, caps.LiveHost),
		formatBoolFlag(st, caps.AttachedPanel),
		formatBoolFlag(st, caps.FrameCapture),
		formatBoolFlag(st, caps.ExplainPixel),
		formatBoolFlag(st, caps.StateVault),
		formatBoolFlag(st, caps.Screenshot),
		formatBoolFlag(st, caps.Chain),
		formatBoolFlag(st, caps.Rules),
	)
	if len(caps.Commands) > 0 {
		cmds := make([]string, len(caps.Commands))
		for i, c := range caps.Commands {
			cmds[i] = st.Cyan(c)
		}
		fmt.Fprintf(&b, "\n  %-12s %s", st.Gray("commands:"), strings.Join(cmds, ", "))
	}
	return b.String()
}

func formatAuditLayoutHuman(data jsontext.Value, st term.Styler, limit int) string {
	if !hasJSONKey(data, "node_count", "issues") {
		return ""
	}
	var res ctl.AuditLayoutResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Layout Audit"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d nodes, %d issues)", res.NodeCount, len(res.Issues))))
	if len(res.Issues) == 0 {
		fmt.Fprintf(&b, "  %s", st.BoldGreen("no layout issues detected"))
		return b.String()
	}

	shown, total := sliceLeading(res.Issues, limit)
	fmt.Fprintf(&b, "  %s\n", st.Gray("KIND              NODE    TARGET              BOUNDS              DETAIL"))
	for _, iss := range shown {
		kindRaw := fmt.Sprintf("%-16s", term.TruncateEnd(iss.Kind, 16))
		kindStr := st.Yellow(kindRaw)
		if strings.Contains(iss.Kind, "overflow") || strings.Contains(iss.Kind, "clip") || strings.Contains(iss.Kind, "overlap") {
			kindStr = st.BoldRed(kindRaw)
		}
		nodeStr := st.Bold(fmt.Sprintf("%-6s", fmt.Sprintf("#%d", iss.NodeID)))
		target := formatTargetLabel(iss.TestID, iss.Label)
		var targetStr string
		if target == "" {
			targetStr = st.Dim(fmt.Sprintf("%-18s", "-"))
		} else {
			targetStr = st.Cyan(fmt.Sprintf("%-18s", term.TruncateEnd(target, 18)))
		}
		bounds := formatRect(iss.Bounds)
		detail := term.TruncateEnd(iss.Detail, 60)
		if iss.ParentBounds.W > 0 || iss.ParentBounds.H > 0 {
			detail += " " + st.Dim("(parent "+formatRect(iss.ParentBounds)+")")
		}
		fmt.Fprintf(&b, "  %s  %s  %s  %-18s  %s\n",
			kindStr,
			nodeStr,
			targetStr,
			bounds,
			detail,
		)
	}
	if len(shown) < total {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatAuditIdleHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "idle", "pending_scopes", "blockers") {
		return ""
	}
	var res ctl.AuditIdleResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	stateBadge := st.BoldYellow("BUSY")
	if res.Idle {
		stateBadge = st.BoldGreen("IDLE")
	}
	fmt.Fprintf(&b, "%s  %s\n", st.BoldCyan("Idle Audit"), stateBadge)
	tasksSeg := ""
	if res.ActiveTasks > 0 {
		tasksSeg = fmt.Sprintf("  active_tasks=%d", res.ActiveTasks)
	}
	if res.ActiveTimers > 0 {
		tasksSeg += fmt.Sprintf("  active_timers=%d", res.ActiveTimers)
	}
	fmt.Fprintf(&b, "  %-12s active_channels=%d  active_hover=%d  pending_scopes=%d%s  blockers=%d",
		st.Gray("counters:"), res.ActiveChannels, res.ActiveInteractiveLeases, res.PendingScopes, tasksSeg, len(res.Blockers),
	)
	if len(res.Blockers) > 0 {
		fmt.Fprintf(&b, "\n  %s\n", st.Gray("blockers:"))
		for _, blk := range res.Blockers {
			detail := ""
			if blk.Detail != "" {
				detail = "  " + st.Dim(term.TruncateEnd(blk.Detail, 60))
			}
			fmt.Fprintf(&b, "    • [%s] %s%s\n", st.Yellow(blk.Kind), st.Bold(blk.ID), detail)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatAuditParityHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "backend", "pixel_checked") {
		return ""
	}
	var res ctl.AuditParityResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	badge := st.BoldRed("FAIL")
	if res.OK {
		badge = st.BoldGreen("PASS")
	}
	fmt.Fprintf(&b, "%s  %s  %s\n", st.BoldCyan("Parity Audit"), badge, st.Dim(fmt.Sprintf("backend=%s %dx%d@%.2gx", res.Backend, res.Viewport[0], res.Viewport[1], res.Scale)))
	fmt.Fprintf(&b, "  %-12s checked=%v  max_delta=%d  mismatch=%d/%d (%.2f%%)",
		st.Gray("pixels:"), res.PixelChecked, res.MaxDelta, res.MismatchPixels, res.TotalPixels, res.MismatchPct,
	)
	if res.UnrenderedOverwrites > 0 || res.DrawableDeferrals > 0 || res.RenderErrors > 0 {
		fmt.Fprintf(&b, "\n  %-12s overwrites=%d  deferrals=%d  render_errs=%d",
			st.Gray("sync:"), res.UnrenderedOverwrites, res.DrawableDeferrals, res.RenderErrors,
		)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatExplainPixelHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "rgba", "hex") {
		return ""
	}
	var res ctl.ExplainPixelResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s @(%s,%s)  %s  rgba=[%d %d %d %d]",
		st.BoldCyan("Explain Pixel"), fmtCoord(res.X), fmtCoord(res.Y),
		st.Bold(res.Hex), res.RGBA[0], res.RGBA[1], res.RGBA[2], res.RGBA[3],
	)
	if res.L2TopTestID != "" || len(res.L2HitIDs) > 0 {
		fmt.Fprintf(&b, "\n  %-12s top=%s  hits=%v", st.Gray("l2_hit:"), st.Cyan(res.L2TopTestID), res.L2HitIDs)
	}
	for _, p := range res.Primitives {
		fmt.Fprintf(&b, "\n  %-12s #%d %s node=#%d xf=%d bounds=%s",
			st.Gray("prim:"), p.Index, st.Cyan(p.Kind), p.NodeID, p.Transform, formatRect(p.Bounds),
		)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatJankBundleHuman(data jsontext.Value, st term.Styler, limit int) string {
	var res ctl.JankBundleResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", st.BoldCyan("Jank Bundle"), st.Dim(fmt.Sprintf("(threshold %.1fms, %d frames)", res.ThresholdMS, len(res.Frames))))
	if len(res.Frames) == 0 {
		fmt.Fprintf(&b, "  %s", st.BoldGreen("no jank frames recorded"))
		return b.String()
	}
	shown, total := sliceTrailing(res.Frames, limit)
	for _, f := range shown {
		fmt.Fprintf(&b, "  seq=%-4d  total=%s  build=%s  render=%s  prims=%d  batches=%d",
			f.Seq,
			colorDuration(st, time.Duration(f.TotalNS), 8*time.Millisecond, 16*time.Millisecond),
			term.FormatDuration(time.Duration(f.BuildNS)),
			term.FormatDuration(time.Duration(f.RenderNS)),
			f.PrimCount, f.BatchCount,
		)
		if len(f.DirtyScopes) > 0 {
			fmt.Fprintf(&b, "  scopes=%s", st.Cyan(strings.Join(f.DirtyScopes, ",")))
		}
		b.WriteByte('\n')
	}
	if len(shown) < total {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatRenderTelemetryLines(b *strings.Builder, st term.Styler, t *ctl.RenderTelemetry) {
	if t == nil {
		return
	}
	cull := "cpu"
	if t.CullMode != 0 {
		cull = "gpu"
	}
	fmt.Fprintf(b, "\n  %-12s items=%d  params=%d  transforms=%d  clips=%d  glyph_runs=%d",
		st.Gray("scene pools:"), t.ItemCount, t.ParamCount, t.TransformCount, t.ClipCount, t.GlyphRunCount,
	)
	fmt.Fprintf(b, "\n  %-12s active_ch=%d  interactive_leases=%d  buf_age_hits=%d",
		st.Gray("channels:"), t.ActiveChannels, t.ActiveInteractiveLeases, t.BufferAgeHits,
	)
	fmt.Fprintf(b, "\n  %-12s cull=%s  memless_depth=%d  scratch=%s  snap_build=%s",
		st.Gray("rdg/gpu:"), st.Cyan(cull), t.MemorylessDepth, term.FormatBytes(t.ScratchRTBytes), term.FormatDuration(time.Duration(t.SnapshotBuildNS)),
	)
}

func formatL1Human(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "surface", "pacer", "probe") {
		return ""
	}
	var res ctl.L1Bundle
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("L1 Surface & Pipeline"))
	fmt.Fprintf(&b, "\n  %-12s frame=%d  frames=%d  wakeups=%d  jank=%d  p95=%s",
		st.Gray("probe:"), res.Surface.FrameSeq, res.Probe.TotalFrames, res.Probe.Wakeups, res.Probe.JankCount,
		term.FormatDuration(time.Duration(res.Probe.TotalP95NS)),
	)
	formatRenderTelemetryLines(&b, st, res.Telemetry)
	return strings.TrimRight(b.String(), "\n")
}

func formatXrayHuman(data jsontext.Value, st term.Styler) string {
	if hasJSONKey(data, "telemetry") {
		var res ctl.XrayBundle
		if err := json.Unmarshal(data, &res); err != nil {
			return ""
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s  %s", st.BoldCyan("Scene X-Ray"), st.Dim(fmt.Sprintf("backend=%s surfaces=%d", res.Backend, res.Surfaces)))
		t := res.Telemetry
		formatRenderTelemetryLines(&b, st, &t)
		return strings.TrimRight(b.String(), "\n")
	}
	return formatCaptureHuman(data, st, 20)
}

func formatCaptureHuman(data jsontext.Value, st term.Styler, limit int) string {
	if len(data) == 0 {
		return ""
	}
	if data[0] == '[' {
		var list []ctl.FrameCaptureSummary
		if err := json.Unmarshal(data, &list); err != nil {
			return ""
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s %s\n", st.BoldCyan("Frame Captures"), st.Dim(fmt.Sprintf("(%d)", len(list))))
		if len(list) == 0 {
			fmt.Fprintf(&b, "  %s", st.Dim("no captures recorded"))
			return b.String()
		}
		shown, total := sliceTrailing(list, limit)
		fmt.Fprintf(&b, "  %s\n", st.Gray("ID    FRAME   VIEWPORT     ITEMS   SPANS  PASSES  RDG"))
		for _, c := range shown {
			fmt.Fprintf(&b, "  %-4d  %-6d  %-11s  %-6d  %-5d  %-6d  %s\n",
				c.CaptureID,
				c.FrameSeq,
				fmt.Sprintf("%dx%d@%.0fx", c.Viewport[0], c.Viewport[1], c.Scale),
				c.ItemCount,
				c.SpanCount,
				c.PassCount,
				c.RDGMode,
			)
		}
		if len(shown) < total {
			fmt.Fprintf(&b, "  %s\n", st.Dim(fmt.Sprintf("... showing last %d of %d", len(shown), total)))
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if hasJSONKey(data, "summary", "passes") {
		var dump ctl.FrameCaptureDump
		if err := json.Unmarshal(data, &dump); err != nil {
			return ""
		}
		s := dump.Summary
		var b strings.Builder
		fmt.Fprintf(&b, "%s  %s\n", st.BoldCyan(fmt.Sprintf("Frame Capture #%d", s.CaptureID)),
			st.Dim(fmt.Sprintf("frame=%d viewport=%dx%d@%.1fx items=%d spans=%d passes=%d", s.FrameSeq, s.Viewport[0], s.Viewport[1], s.Scale, s.ItemCount, s.SpanCount, len(dump.Passes))))
		for _, p := range dump.Passes {
			fmt.Fprintf(&b, "  pass[%d] %-16s spans=%d+%d target=%dx%d\n", p.Index, p.Kind, p.SpanStart, p.SpanCount, p.TargetW, p.TargetH)
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if hasJSONKey(data, "capture_id", "item_count") {
		var c ctl.FrameCaptureSummary
		if err := json.Unmarshal(data, &c); err != nil {
			return ""
		}
		return fmt.Sprintf("%s  frame=%d  viewport=%dx%d@%.1fx  items=%d  spans=%d  passes=%d  rdg=%s",
			st.BoldCyan(fmt.Sprintf("Capture #%d", c.CaptureID)), c.FrameSeq, c.Viewport[0], c.Viewport[1], c.Scale, c.ItemCount, c.SpanCount, c.PassCount, c.RDGMode)
	}
	return ""
}

func formatExplainInputHuman(data jsontext.Value, st term.Styler, limit int) string {
	var events []ctl.InputEventRecord
	switch {
	case data[0] == '[':
		if err := json.Unmarshal(data, &events); err != nil {
			return ""
		}
	case hasJSONKey(data, "events"):
		var res ctl.ExplainInputResult
		if err := json.Unmarshal(data, &res); err != nil {
			return ""
		}
		events = res.Events
	default:
		return ""
	}

	var b strings.Builder
	b.WriteString(st.BoldCyan("Input Attribution"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d events)", len(events))))
	if len(events) == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("no input events recorded"))
		return b.String()
	}

	shown, total := sliceTrailing(events, limit)
	fmt.Fprintf(&b, "  %s\n", st.Gray("SEQ    KIND            INPUT           OUTCOME     TARGET              ATTRIBUTION"))
	for _, ev := range shown {
		inputStr := fmt.Sprintf("(%s,%s)", fmtCoord(ev.X), fmtCoord(ev.Y))
		if ev.Key != "" {
			inputStr = ev.Key
			if ev.X != 0 || ev.Y != 0 {
				inputStr += fmt.Sprintf("@%s,%s", fmtCoord(ev.X), fmtCoord(ev.Y))
			}
		}
		target := "-"
		if ev.TargetNodeID != 0 || ev.TargetTestID != "" {
			if ev.TargetNodeID != 0 && ev.TargetTestID != "" {
				target = fmt.Sprintf("#%d (%s)", ev.TargetNodeID, ev.TargetTestID)
			} else if ev.TargetNodeID != 0 {
				target = fmt.Sprintf("#%d", ev.TargetNodeID)
			} else {
				target = ev.TargetTestID
			}
		}
		var attr []string
		if len(ev.HitStack) > 0 {
			stack := make([]string, len(ev.HitStack))
			for i, id := range ev.HitStack {
				stack[i] = fmt.Sprintf("%d", id)
			}
			attr = append(attr, "stack=["+strings.Join(stack, ">")+"]")
		}
		if ev.CapturedBy != 0 {
			attr = append(attr, st.Cyan(fmt.Sprintf("cap=#%d", ev.CapturedBy)))
		}
		if ev.BlockedBy != "" {
			attr = append(attr, st.Red("blocked="+ev.BlockedBy))
		}
		attrStr := st.Dim("-")
		if len(attr) > 0 {
			attrStr = strings.Join(attr, " ")
		}

		fmt.Fprintf(&b, "  %-5d  %s  %-14s  %s  %-18s  %s\n",
			ev.Seq,
			st.Cyan(fmt.Sprintf("%-14s", term.TruncateEnd(ev.Kind, 14))),
			term.TruncateEnd(inputStr, 14),
			colorOutcome(st, fmt.Sprintf("%-10s", term.TruncateEnd(ev.Outcome, 10)), ev.Outcome),
			term.TruncateEnd(target, 18),
			attrStr,
		)
	}
	if len(shown) < total {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatNodeOverrideHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "active", "go_snippet") {
		return formatKVTitle("Node Overrides", data, st)
	}
	var res ctl.NodeOverrideResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Node Overrides"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d active)", len(res.Active))))
	if len(res.Active) == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("no active node overrides"))
	} else {
		for _, p := range res.Active {
			idLabel := st.Bold(fmt.Sprintf("#%d", p.NodeID))
			if p.TestID != "" {
				idLabel += " " + st.Cyan("("+p.TestID+")")
			}
			var props []string
			if p.Pad != nil {
				props = append(props, fmt.Sprintf("pad=[%s,%s,%s,%s]", fmtCoord(p.Pad[0]), fmtCoord(p.Pad[1]), fmtCoord(p.Pad[2]), fmtCoord(p.Pad[3])))
			}
			if p.Gap != nil {
				props = append(props, "gap="+fmtCoord(*p.Gap))
			}
			if p.W != nil {
				props = append(props, "w="+fmtCoord(*p.W))
			}
			if p.H != nil {
				props = append(props, "h="+fmtCoord(*p.H))
			}
			if p.Radius != nil {
				props = append(props, "radius="+fmtCoord(*p.Radius))
			}
			if p.Opacity != nil {
				props = append(props, fmt.Sprintf("opacity=%.2f", *p.Opacity))
			}
			if p.Bg != nil {
				props = append(props, "bg="+*p.Bg)
			}
			if p.Hidden != nil {
				props = append(props, fmt.Sprintf("hidden=%v", *p.Hidden))
			}
			if len(props) == 0 {
				props = append(props, st.Dim("(none)"))
			}
			fmt.Fprintf(&b, "  %s  %s\n", idLabel, strings.Join(props, "  "))
		}
	}
	if res.GoSnippet != "" {
		if len(res.Active) == 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "  %s\n", st.Gray("go snippet:"))
		for _, line := range strings.Split(strings.TrimRight(res.GoSnippet, "\n"), "\n") {
			fmt.Fprintf(&b, "    %s\n", st.Green(line))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatVaultHuman(data jsontext.Value, st term.Styler, limit int) string {
	var val any
	if err := json.Unmarshal(data, &val); err != nil {
		return ""
	}
	switch v := val.(type) {
	case []any:
		return formatVaultSliceHuman("State Vault", v, nil, st, limit)
	case map[string]any:
		for _, listKey := range []string{"entries", "items", "keys"} {
			if rawList, ok := v[listKey]; ok {
				if items, okList := rawList.([]any); okList {
					meta := make(map[string]any, len(v))
					for k, mv := range v {
						if k != listKey {
							meta[k] = mv
						}
					}
					return formatVaultSliceHuman("State Vault", items, meta, st, limit)
				}
			}
		}
		return formatKVTitle("State Vault", data, st)
	default:
		return st.BoldCyan("State Vault") + "  " + formatScalar(v, st)
	}
}

func formatVaultSliceHuman(title string, items []any, meta map[string]any, st term.Styler, limit int) string {
	var b strings.Builder
	b.WriteString(st.BoldCyan(title))
	fmt.Fprintf(&b, " %s", st.Dim(fmt.Sprintf("(%d entries)", len(items))))
	if len(meta) > 0 {
		b.WriteByte('\n')
		writeKVMap(&b, meta, st, "  ")
	}
	if len(items) == 0 {
		if len(meta) == 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "  %s", st.Dim("(empty)"))
		return b.String()
	}
	if len(meta) == 0 {
		b.WriteByte('\n')
	}
	shown, total := sliceLeading(items, limit)
	for _, it := range shown {
		switch obj := it.(type) {
		case map[string]any:
			key, _ := obj["key"].(string)
			typ, _ := obj["type"].(string)
			if key != "" {
				var parts []string
				if typ != "" {
					parts = append(parts, st.Yellow(typ))
				}
				if bval, ok := obj["bytes"]; ok {
					parts = append(parts, fmt.Sprintf("bytes=%s", formatScalar(bval, st)))
				} else if sval, ok := obj["size"]; ok {
					parts = append(parts, fmt.Sprintf("size=%s", formatScalar(sval, st)))
				}
				if val, ok := obj["value"]; ok {
					parts = append(parts, "value="+formatScalar(val, st))
				}
				if len(parts) > 0 {
					fmt.Fprintf(&b, "  • %s  %s\n", st.Cyan(key), strings.Join(parts, "  "))
					continue
				}
			}
			fmt.Fprintf(&b, "  •\n")
			writeKVMap(&b, obj, st, "    ")
		default:
			fmt.Fprintf(&b, "  • %s\n", formatScalar(it, st))
		}
	}
	if len(shown) < total {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatTasksHuman(data jsontext.Value, st term.Styler, limit int) string {
	if !hasJSONKey(data, "active_count", "total_started") {
		return ""
	}
	var res ctl.TasksResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	badge := st.BoldGreen("CLEAN")
	if res.LeakSuspects > 0 {
		badge = st.BoldRed(fmt.Sprintf("%d LEAK SUSPECTS", res.LeakSuspects))
	} else if res.CancelingCount > 0 {
		badge = st.BoldYellow(fmt.Sprintf("%d CANCELING", res.CancelingCount))
	} else if res.ActiveCount > 0 {
		badge = st.BoldCyan(fmt.Sprintf("%d RUNNING", res.ActiveCount))
	}
	fmt.Fprintf(&b, "%s  %s\n", st.BoldCyan("Tasks X-Ray"), badge)
	fmt.Fprintf(&b, "  %-12s active=%d  canceling=%d  started=%d  done=%d  canceled=%d  restarts=%d\n",
		st.Gray("counters:"),
		res.ActiveCount, res.CancelingCount, res.TotalStarted, res.TotalCompleted, res.TotalCanceled, res.TotalRestarts,
	)

	formatOwner := func(ti ctl.TaskInfo) string {
		owner := fmt.Sprintf("S%d", ti.ScopeID)
		if ti.NodeID != 0 {
			owner = fmt.Sprintf("#%d/S%d", ti.NodeID, ti.ScopeID)
		}
		if lbl := formatTargetLabel(ti.TestID, ti.Label); lbl != "" {
			owner += " " + lbl
		}
		return term.TruncateEnd(owner, 26)
	}

	if len(res.Active) > 0 {
		shown, total := sliceLeading(res.Active, limit)
		fmt.Fprintf(&b, "  %s\n", st.Gray("ACTIVE:"))
		fmt.Fprintf(&b, "    %s\n", st.Gray("ID     STATUS       AGE/DRAIN    RESTARTS  OWNER                       KEY"))
		for _, ti := range shown {
			statusRaw := fmt.Sprintf("%-11s", strings.ToUpper(ti.Status))
			statusStr := st.BoldGreen(statusRaw)
			if ti.LeakSuspect {
				statusStr = st.BoldRed(fmt.Sprintf("%-11s", "LEAK?"))
			} else if ti.Status == "canceling" {
				statusStr = st.BoldYellow(statusRaw)
			}
			timing := fmt.Sprintf("%.1fms", ti.AgeMS)
			if ti.DrainMS > 0 {
				timing = fmt.Sprintf("%.0f/%.0fms", ti.AgeMS, ti.DrainMS)
			}
			keyStr := term.TruncateEnd(ti.Key, 36)
			if ti.CancelReason != "" {
				keyStr += " " + st.Dim("("+ti.CancelReason+")")
			}
			fmt.Fprintf(&b, "    %-5s  %s  %-11s  %-8d  %-26s  %s\n",
				fmt.Sprintf("T%d", ti.ID),
				statusStr,
				timing,
				ti.Restarts,
				formatOwner(ti),
				keyStr,
			)
		}
		if len(shown) < total {
			fmt.Fprintf(&b, "    %s\n", st.Dim(fmt.Sprintf("… showing %d of %d active (use --limit 0 for all)", len(shown), total)))
		}
	} else {
		fmt.Fprintf(&b, "  %s\n", st.Dim("no active ui.Task goroutines"))
	}

	if len(res.History) > 0 {
		shown, total := sliceLeading(res.History, limit)
		fmt.Fprintf(&b, "  %s\n", st.Gray("RECENT HISTORY:"))
		for _, ti := range shown {
			tag := st.Green("[done]")
			if ti.Status == "canceled" {
				reason := ti.CancelReason
				if reason == "" {
					reason = "-"
				}
				tag = st.Yellow("[canceled:" + reason + "]")
			}
			fmt.Fprintf(&b, "    • T%d %s  dur=%.1fms", ti.ID, tag, ti.DurationMS)
			if ti.DrainMS > 0 {
				fmt.Fprintf(&b, " drain=%.1fms", ti.DrainMS)
			}
			if ti.Restarts > 0 {
				fmt.Fprintf(&b, " restarts=%d", ti.Restarts)
			}
			fmt.Fprintf(&b, "  owner=%s  key=%s\n", formatOwner(ti), term.TruncateEnd(ti.Key, 32))
		}
		if len(shown) < total {
			fmt.Fprintf(&b, "    %s\n", st.Dim(fmt.Sprintf("… showing %d of %d history entries", len(shown), total)))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatDevMountHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "mode", "open", "edge") {
		return formatKVTitle("DevTools Mount", data, st)
	}
	var cfg ctl.MountConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ""
	}
	state := st.Dim("closed")
	if cfg.Open {
		state = st.BoldGreen("open")
	}
	mode := string(cfg.Mode)
	if mode == "" {
		mode = "unset"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", st.BoldCyan("DevTools Mount"), state)
	var parts []string
	parts = append(parts, "mode="+st.Cyan(mode))
	if cfg.Edge != "" {
		parts = append(parts, "edge="+st.Bold(cfg.Edge))
	}
	if cfg.Width > 0 || cfg.Height > 0 {
		parts = append(parts, fmt.Sprintf("size=%dx%d", cfg.Width, cfg.Height))
	}
	fmt.Fprintf(&b, "  %s", strings.Join(parts, "  "))
	return b.String()
}

func hasJSONKey(data jsontext.Value, keys ...string) bool {
	var m map[string]jsontext.Value
	if err := json.Unmarshal(data, &m); err != nil {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func sliceTrailing[T any](items []T, limit int) ([]T, int) {
	total := len(items)
	if limit > 0 && total > limit {
		return items[total-limit:], total
	}
	return items, total
}

func sliceLeading[T any](items []T, limit int) ([]T, int) {
	total := len(items)
	if limit > 0 && total > limit {
		return items[:limit], total
	}
	return items, total
}

func formatBoolFlag(st term.Styler, v bool) string {
	if v {
		return st.Green("yes")
	}
	return st.Dim("no")
}

func formatTargetLabel(testID, label string) string {
	if testID != "" && label != "" {
		return testID + " (" + label + ")"
	}
	if testID != "" {
		return testID
	}
	return label
}

func formatRect(r ctl.Rect) string {
	return fmt.Sprintf("%s,%s %sx%s", fmtCoord(r.X), fmtCoord(r.Y), fmtCoord(r.W), fmtCoord(r.H))
}

func fmtCoord(v float32) string {
	if v == float32(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func colorDurationPadded(st term.Styler, d, warn, danger time.Duration, width int) string {
	txt := fmt.Sprintf("%-*s", width, term.FormatDuration(d))
	switch {
	case danger > 0 && d >= danger:
		return st.BoldRed(txt)
	case warn > 0 && d >= warn:
		return st.Yellow(txt)
	default:
		return st.Green(txt)
	}
}

func colorOutcome(st term.Styler, padded, raw string) string {
	low := strings.ToLower(raw)
	switch {
	case strings.Contains(low, "block") || strings.Contains(low, "drop") || strings.Contains(low, "fail"):
		return st.Red(padded)
	case strings.Contains(low, "handl") || strings.Contains(low, "deliver") || strings.Contains(low, "ok"):
		return st.Green(padded)
	default:
		return st.Yellow(padded)
	}
}

func formatWarningsHuman(data jsontext.Value, st term.Styler, limit int) string {
	var res ctl.DevWarningsResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	badge := st.BoldGreen("0")
	if len(res.Warnings) > 0 {
		badge = st.BoldYellow(fmt.Sprintf("%d", len(res.Warnings)))
	}
	fmt.Fprintf(&b, "%s (%s unique, %d total)\n", st.BoldCyan("Dev Warnings"), badge, res.Total)
	if len(res.Warnings) == 0 {
		fmt.Fprintf(&b, "  %s", st.BoldGreen("no dev warnings recorded"))
		return b.String()
	}
	shown, total := sliceLeading(res.Warnings, limit)
	for _, w := range shown {
		loc := ""
		if w.Callsite != "" {
			loc = " " + st.Dim("@"+w.Callsite)
		}
		cnt := ""
		if w.Count > 1 {
			cnt = " " + st.Dim(fmt.Sprintf("(x%d)", w.Count))
		}
		fmt.Fprintf(&b, "  • [%s] %s%s%s\n", st.Yellow(w.Code), w.Message, loc, cnt)
		if w.Hint != "" {
			fmt.Fprintf(&b, "      %s %s\n", st.Gray("hint:"), st.Dim(w.Hint))
		}
	}
	if len(shown) < total {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatFocusHuman(data jsontext.Value, st term.Styler) string {
	var res ctl.FocusStateResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Focus State"))
	if res.FocusedNodeID == 0 && res.RouterFocused == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("(none)"))
	} else {
		fmt.Fprintf(&b, "  node=#%d  router=#%d", res.FocusedNodeID, res.RouterFocused)
	}
	target := formatTargetLabel(res.TestID, res.Label)
	if res.Kind != "" || target != "" {
		fmt.Fprintf(&b, "\n  %-12s %s %s", st.Gray("target:"), st.Cyan(res.Kind), target)
	}
	fmt.Fprintf(&b, "\n  %-12s text_editing=%s  ime_active=%s",
		st.Gray("input:"),
		formatBoolFlag(st, res.TextEditing),
		formatBoolFlag(st, res.IMEActive),
	)
	if len(res.ModalStack) > 0 {
		fmt.Fprintf(&b, "  modals=%v", res.ModalStack)
	}
	if res.Bounds != nil {
		fmt.Fprintf(&b, "\n  %-12s %s", st.Gray("bounds:"), formatRect(*res.Bounds))
	}
	if res.ScreenBounds != nil {
		fmt.Fprintf(&b, "\n  %-12s %s", st.Gray("screen:"), formatRect(*res.ScreenBounds))
	}
	return b.String()
}

func formatInputActionHuman(data jsontext.Value, st term.Styler) string {
	var res ctl.InputActionResult
	if err := json.Unmarshal(data, &res); err != nil || res.Action == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", st.BoldCyan("Input"), st.Bold(res.Action))
	if res.NodeID != 0 {
		fmt.Fprintf(&b, " #%d", res.NodeID)
	}
	if res.TestID != "" {
		fmt.Fprintf(&b, " (%s)", st.Yellow(res.TestID))
	}
	if res.Key != "" {
		fmt.Fprintf(&b, " key=%s", st.Cyan(res.Key))
	}
	if res.Text != "" {
		fmt.Fprintf(&b, " text=%q", res.Text)
	}
	if res.X != 0 || res.Y != 0 {
		fmt.Fprintf(&b, " @(%s,%s)", fmtCoord(res.X), fmtCoord(res.Y))
	}
	if res.DX != 0 || res.DY != 0 {
		fmt.Fprintf(&b, " delta=(%s,%s)", fmtCoord(res.DX), fmtCoord(res.DY))
	}
	if res.Outcome != "" {
		fmt.Fprintf(&b, " -> %s", colorOutcome(st, res.Outcome, res.Outcome))
	}
	fmt.Fprintf(&b, " %s", st.Dim(fmt.Sprintf("(%d events)", res.Events)))
	return b.String()
}
