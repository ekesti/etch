package ctlcmd

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"

	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

func formatCapabilitiesHuman(data jsontext.Value, st term.Styler, width int) string {
	var caps ctl.Capabilities
	if err := json.Unmarshal(data, &caps); err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Capabilities"), st.Dim(term.Count(len(caps.Commands), "command")))
	writeFields(&b, st, width, "features",
		"live_host="+yesNo(caps.LiveHost), "attached_panel="+yesNo(caps.AttachedPanel),
		"frame_capture="+yesNo(caps.FrameCapture), "explain_pixel="+yesNo(caps.ExplainPixel),
		"state_vault="+yesNo(caps.StateVault), "screenshot="+yesNo(caps.Screenshot),
		"chain="+yesNo(caps.Chain), "rules="+yesNo(caps.Rules))
	if len(caps.Commands) > 0 {
		writeFields(&b, st, width, "commands", caps.Commands...)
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
	fmt.Fprintf(&b, "%s  %s", st.Title("Layout Audit"), st.Dim(term.Count(res.NodeCount, "node")))
	if len(res.Issues) == 0 {
		fmt.Fprintf(&b, "  %s", st.Success("no layout issues detected"))
		return b.String()
	}
	shown, total := sliceLeading(res.Issues, limit)
	fmt.Fprintf(&b, "  %s", st.Accent(term.Count(total, "issue")))
	rows := [][]string{columnHeadings(st, "Kind", "Node", "Target", "Bounds", "Detail")}
	for _, iss := range shown {
		target := term.TruncateEnd(formatTargetLabel(iss.TestID, iss.Label), 18)
		if target == "" {
			target = st.Dim("-")
		}
		detail := term.TruncateEnd(iss.Detail, 60)
		if iss.ParentBounds.W > 0 || iss.ParentBounds.H > 0 {
			detail += " " + st.Dim("(parent "+formatRect(iss.ParentBounds)+")")
		}
		rows = append(rows, []string{st.Accent(iss.Kind), fmt.Sprintf("#%d", iss.NodeID), target, formatRect(iss.Bounds), detail})
	}
	writeColumns(&b, rows)
	if len(shown) < total {
		fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return b.String()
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
	state := st.Accent("BUSY")
	if res.Idle {
		state = st.Success("IDLE")
	}
	fmt.Fprintf(&b, "%s  %s  %s\n", st.Title("Idle Audit"), state, st.Dim(term.Count(len(res.Blockers), "blocker")))
	tasksSeg := ""
	if res.ActiveTasks > 0 {
		tasksSeg = fmt.Sprintf("  active_tasks=%d", res.ActiveTasks)
	}
	if res.ActiveTimers > 0 {
		tasksSeg += fmt.Sprintf("  active_timers=%d", res.ActiveTimers)
	}
	fmt.Fprintf(&b, "  active_channels=%d  interactive_leases=%d  pending_scopes=%d%s",
		res.ActiveChannels, res.ActiveInteractiveLeases, res.PendingScopes, tasksSeg)
	for _, blk := range res.Blockers {
		fmt.Fprintf(&b, "\n  %s  %s", st.Accent(blk.Kind), blk.ID)
		if blk.Detail != "" {
			fmt.Fprintf(&b, "  %s", st.Dim(term.TruncateEnd(blk.Detail, 60)))
		}
	}
	return b.String()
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
	status := st.Failure("FAIL")
	if res.OK {
		status = st.Success("PASS")
	}
	fmt.Fprintf(&b, "%s  %s  %s\n", st.Title("Parity Audit"), status, st.Dim(fmt.Sprintf("backend=%s %dx%d@%.2gx", res.Backend, res.Viewport[0], res.Viewport[1], res.Scale)))
	fmt.Fprintf(&b, "  %s checked=%v  max_delta=%d  mismatch=%d/%d (%.2f%%)",
		reportLabel(st, "pixels"), res.PixelChecked, res.MaxDelta, res.MismatchPixels, res.TotalPixels, res.MismatchPct,
	)
	if res.UnrenderedOverwrites > 0 || res.DrawableDeferrals > 0 || res.RenderErrors > 0 {
		fmt.Fprintf(&b, "\n  %s overwrites=%d  deferrals=%d  render_errs=%d",
			reportLabel(st, "sync"), res.UnrenderedOverwrites, res.DrawableDeferrals, res.RenderErrors,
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
		st.Title("Explain Pixel"), fmtCoord(res.X), fmtCoord(res.Y),
		st.Bold(res.Hex), res.RGBA[0], res.RGBA[1], res.RGBA[2], res.RGBA[3],
	)
	if res.L2TopTestID != "" || len(res.L2HitIDs) > 0 {
		fmt.Fprintf(&b, "\n  %s top=%s  hits=%v", reportLabel(st, "l2_hit"), res.L2TopTestID, res.L2HitIDs)
	}
	for _, p := range res.Primitives {
		fmt.Fprintf(&b, "\n  %s #%d %s node=#%d xf=%d bounds=%s",
			reportLabel(st, "prim"), p.Index, p.Kind, p.NodeID, p.Transform, formatRect(p.Bounds),
		)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatJankBundleHuman(data jsontext.Value, st term.Styler, opts ctlFormatOpts) string {
	var res ctl.JankBundleResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Jank Bundle"), st.Dim(fmt.Sprintf("threshold %.1fms", res.ThresholdMS)))
	if len(res.Frames) == 0 {
		fmt.Fprintf(&b, "  %s", st.Success("no jank frames recorded"))
		return b.String()
	}
	shown, total := sliceTrailing(res.Frames, opts.Limit)
	fmt.Fprintf(&b, "  %s\n", st.Dim(term.Count(total, "frame")))
	for _, f := range shown {
		fields := []string{
			fmt.Sprintf("seq=%d", f.Seq),
			"total=" + colorDuration(st, time.Duration(f.TotalNS), 8*time.Millisecond, 16*time.Millisecond),
			"build=" + term.FormatDuration(time.Duration(f.BuildNS)),
			"render=" + term.FormatDuration(time.Duration(f.RenderNS)),
			fmt.Sprintf("prims=%d", f.PrimCount), fmt.Sprintf("batches=%d", f.BatchCount),
		}
		if len(f.DirtyScopes) > 0 {
			fields = append(fields, "scopes="+strings.Join(f.DirtyScopes, ","))
		}
		fmt.Fprintln(&b, term.Line(opts.Width, "  ", "    ", "  ", fields...))
	}
	if len(shown) < total {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatRenderTelemetryLines(b *strings.Builder, st term.Styler, width int, t *ctl.RenderTelemetry) {
	if t == nil {
		return
	}
	cull := "cpu"
	if t.CullMode != 0 {
		cull = "gpu"
	}
	writeFields(b, st, width, "scene pools", fmt.Sprintf("items=%d", t.ItemCount), fmt.Sprintf("params=%d", t.ParamCount),
		fmt.Sprintf("transforms=%d", t.TransformCount), fmt.Sprintf("clips=%d", t.ClipCount), fmt.Sprintf("glyph_runs=%d", t.GlyphRunCount))
	writeFields(b, st, width, "channels", fmt.Sprintf("active_ch=%d", t.ActiveChannels),
		fmt.Sprintf("interactive_leases=%d", t.ActiveInteractiveLeases), fmt.Sprintf("buf_age_hits=%d", t.BufferAgeHits))
	writeFields(b, st, width, "rdg/gpu", "cull="+cull, fmt.Sprintf("memless_depth=%d", t.MemorylessDepth),
		"scratch="+term.FormatBytes(t.ScratchRTBytes), "snap_build="+term.FormatDuration(time.Duration(t.SnapshotBuildNS)))
}

func formatL1Human(data jsontext.Value, st term.Styler, width int) string {
	if !hasJSONKey(data, "surface", "pacer", "probe") {
		return ""
	}
	var res ctl.L1Bundle
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.Title("L1 Surface & Pipeline"))
	writeFields(&b, st, width, "probe", fmt.Sprintf("frame=%d", res.Surface.FrameSeq), fmt.Sprintf("frames=%d", res.Probe.TotalFrames),
		fmt.Sprintf("wakeups=%d", res.Probe.Wakeups), "jank="+formatJankCount(st, res.Probe.JankCount),
		"p95="+term.FormatDuration(time.Duration(res.Probe.TotalP95NS)))
	formatRenderTelemetryLines(&b, st, width, res.Telemetry)
	return strings.TrimRight(b.String(), "\n")
}

func formatXrayHuman(data jsontext.Value, st term.Styler, width int) string {
	if hasJSONKey(data, "telemetry") {
		var res ctl.XrayBundle
		if err := json.Unmarshal(data, &res); err != nil {
			return ""
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s  %s", st.Title("Scene X-Ray"), st.Dim(fmt.Sprintf("backend=%s surfaces=%d", res.Backend, res.Surfaces)))
		formatRenderTelemetryLines(&b, st, width, &res.Telemetry)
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
		b.WriteString(st.Title("Frame Captures"))
		if len(list) == 0 {
			fmt.Fprintf(&b, "  %s", st.Dim("no captures recorded"))
			return b.String()
		}
		shown, total := sliceTrailing(list, limit)
		fmt.Fprintf(&b, "  %s", st.Dim(term.Count(total, "capture")))
		rows := [][]string{columnHeadings(st, "ID", "Frame", "Viewport", "Items", "Spans", "Passes", "RDG")}
		for _, c := range shown {
			rows = append(rows, []string{
				fmt.Sprint(c.CaptureID),
				fmt.Sprint(c.FrameSeq),
				fmt.Sprintf("%dx%d@%.0fx", c.Viewport[0], c.Viewport[1], c.Scale),
				fmt.Sprint(c.ItemCount),
				fmt.Sprint(c.SpanCount),
				fmt.Sprint(c.PassCount),
				c.RDGMode,
			})
		}
		writeColumns(&b, rows)
		if len(shown) < total {
			fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d", len(shown), total)))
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
		fmt.Fprintf(&b, "%s  %s", st.Title(fmt.Sprintf("Frame Capture #%d", s.CaptureID)),
			st.Dim(fmt.Sprintf("frame=%d viewport=%dx%d@%.1fx items=%d spans=%d passes=%d", s.FrameSeq, s.Viewport[0], s.Viewport[1], s.Scale, s.ItemCount, s.SpanCount, len(dump.Passes))))
		for _, p := range dump.Passes {
			fmt.Fprintf(&b, "\n  pass[%d] %-16s spans=%d+%d target=%dx%d", p.Index, p.Kind, p.SpanStart, p.SpanCount, p.TargetW, p.TargetH)
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if hasJSONKey(data, "capture_id", "item_count") {
		var c ctl.FrameCaptureSummary
		if err := json.Unmarshal(data, &c); err != nil {
			return ""
		}
		return fmt.Sprintf("%s  frame=%d  viewport=%dx%d@%.1fx  items=%d  spans=%d  passes=%d  rdg=%s",
			st.Title(fmt.Sprintf("Capture #%d", c.CaptureID)), c.FrameSeq, c.Viewport[0], c.Viewport[1], c.Scale, c.ItemCount, c.SpanCount, c.PassCount, c.RDGMode)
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
	b.WriteString(st.Title("Input Attribution"))
	if len(events) == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("no input events recorded"))
		return b.String()
	}

	shown, total := sliceTrailing(events, limit)
	fmt.Fprintf(&b, "  %s", st.Dim(term.Count(total, "event")))
	rows := [][]string{columnHeadings(st, "Seq", "Kind", "Input", "Outcome", "Target", "Attribution")}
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
			attr = append(attr, fmt.Sprintf("cap=#%d", ev.CapturedBy))
		}
		if ev.BlockedBy != "" {
			attr = append(attr, "blocked="+ev.BlockedBy)
		}
		attrStr := st.Dim("-")
		if len(attr) > 0 {
			attrStr = strings.Join(attr, " ")
		}

		rows = append(rows, []string{fmt.Sprint(ev.Seq), ev.Kind, term.TruncateEnd(inputStr, 14),
			colorOutcome(st, ev.Outcome), term.TruncateEnd(target, 18), attrStr})
	}
	writeColumns(&b, rows)
	if len(shown) < total {
		fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return b.String()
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
	b.WriteString(st.Title("Node Overrides"))
	fmt.Fprintf(&b, "  %s\n", st.Dim(fmt.Sprintf("%d active", len(res.Active))))
	if len(res.Active) == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("no active node overrides"))
	} else {
		for _, p := range res.Active {
			idLabel := st.Bold(fmt.Sprintf("#%d", p.NodeID))
			if p.TestID != "" {
				idLabel += " (" + p.TestID + ")"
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
		fmt.Fprintf(&b, "  %s\n", st.Dim("Go snippet:"))
		for _, line := range strings.Split(strings.TrimRight(res.GoSnippet, "\n"), "\n") {
			fmt.Fprintf(&b, "    %s\n", line)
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
		return st.Title("State Vault") + "  " + formatScalar(v, st)
	}
}

func formatVaultSliceHuman(title string, items []any, meta map[string]any, st term.Styler, limit int) string {
	var b strings.Builder
	b.WriteString(st.Title(title))
	fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("entries: %d", len(items))))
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
					parts = append(parts, st.Dim(typ))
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
					fmt.Fprintf(&b, "  • %s  %s\n", key, strings.Join(parts, "  "))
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
	status := st.Success("Clean")
	if res.LeakSuspects > 0 {
		status = st.Accent(term.Count(res.LeakSuspects, "leak suspect"))
	} else if res.CancelingCount > 0 {
		status = st.Accent(fmt.Sprintf("%d canceling", res.CancelingCount))
	} else if res.ActiveCount > 0 {
		status = fmt.Sprintf("%d running", res.ActiveCount)
	}
	fmt.Fprintf(&b, "%s  %s\n", st.Title("Tasks X-Ray"), status)
	fmt.Fprintf(&b, "  active=%d  canceling=%d  started=%d  done=%d  canceled=%d  restarts=%d",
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
		rows := [][]string{columnHeadings(st, "ID", "Status", "Age/drain", "Restarts", "Owner", "Key")}
		for _, ti := range shown {
			state := ti.Status
			if ti.LeakSuspect {
				state = st.Accent("leak?")
			} else if ti.Status == "canceling" {
				state = st.Accent(ti.Status)
			}
			timing := fmt.Sprintf("%.1fms", ti.AgeMS)
			if ti.DrainMS > 0 {
				timing = fmt.Sprintf("%.0f/%.0fms", ti.AgeMS, ti.DrainMS)
			}
			keyStr := term.TruncateEnd(ti.Key, 36)
			if ti.CancelReason != "" {
				keyStr += " " + st.Dim("("+ti.CancelReason+")")
			}
			rows = append(rows, []string{fmt.Sprintf("T%d", ti.ID), state, timing, fmt.Sprint(ti.Restarts), formatOwner(ti), keyStr})
		}
		writeColumns(&b, rows)
		if len(shown) < total {
			fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing %d of %d active (use --limit 0 for all)", len(shown), total)))
		}
	} else {
		fmt.Fprintf(&b, "\n  %s", st.Dim("no active ui.Task goroutines"))
	}

	if len(res.History) > 0 {
		shown, total := sliceLeading(res.History, limit)
		fmt.Fprintf(&b, "\n  %s\n", st.Dim("Recent history:"))
		for _, ti := range shown {
			tag := st.Success("done")
			if ti.Status == "canceled" {
				reason := ti.CancelReason
				if reason == "" {
					reason = "-"
				}
				tag = "canceled: " + reason
			}
			fmt.Fprintf(&b, "    T%d %s  dur=%.1fms", ti.ID, tag, ti.DurationMS)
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
		state = st.Success("open")
	}
	mode := string(cfg.Mode)
	if mode == "" {
		mode = "unset"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", st.Title("DevTools Mount"), state)
	parts := []string{"mode=" + mode}
	if cfg.Edge != "" {
		parts = append(parts, "edge="+cfg.Edge)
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

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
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

func colorOutcome(st term.Styler, outcome string) string {
	low := strings.ToLower(outcome)
	switch {
	case strings.Contains(low, "fail"):
		return st.Failure(outcome)
	case strings.Contains(low, "block") || strings.Contains(low, "drop"):
		return st.Accent(outcome)
	case low == "handled" || low == "delivered" || low == "ok":
		return st.Success(outcome)
	default:
		return outcome
	}
}

func formatWarningsHuman(data jsontext.Value, st term.Styler, limit int) string {
	var res ctl.DevWarningsResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.Title("Dev Warnings"))
	if len(res.Warnings) == 0 && res.Total == 0 {
		fmt.Fprintf(&b, "  %s", st.Success("No warnings recorded"))
		return b.String()
	}
	shown, total := sliceLeading(res.Warnings, limit)
	fmt.Fprintf(&b, "  %s\n", st.Accent(fmt.Sprintf("%d unique, %d total", total, res.Total)))
	for _, w := range shown {
		loc := ""
		if w.Callsite != "" {
			loc = " " + st.Dim("@"+w.Callsite)
		}
		cnt := ""
		if w.Count > 1 {
			cnt = " " + st.Dim(fmt.Sprintf("(x%d)", w.Count))
		}
		fmt.Fprintf(&b, "  %s %s%s%s\n", st.Accent(w.Code+":"), w.Message, loc, cnt)
		if w.Hint != "" {
			fmt.Fprintf(&b, "    %s %s\n", st.Dim("Hint:"), w.Hint)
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
	b.WriteString(st.Title("Focus State"))
	if res.FocusedNodeID == 0 && res.RouterFocused == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("(none)"))
	} else {
		fmt.Fprintf(&b, "  node=#%d  router=#%d", res.FocusedNodeID, res.RouterFocused)
	}
	target := formatTargetLabel(res.TestID, res.Label)
	if res.Kind != "" || target != "" {
		fmt.Fprintf(&b, "\n  %s %s", reportLabel(st, "target"), strings.TrimSpace(res.Kind+" "+target))
	}
	fmt.Fprintf(&b, "\n  %s text_editing=%s  ime_active=%s",
		reportLabel(st, "input"),
		yesNo(res.TextEditing),
		yesNo(res.IMEActive),
	)
	if len(res.ModalStack) > 0 {
		fmt.Fprintf(&b, "  modals=%v", res.ModalStack)
	}
	if res.Bounds != nil {
		fmt.Fprintf(&b, "\n  %s %s", reportLabel(st, "bounds"), formatRect(*res.Bounds))
	}
	if res.ScreenBounds != nil {
		fmt.Fprintf(&b, "\n  %s %s", reportLabel(st, "screen"), formatRect(*res.ScreenBounds))
	}
	return b.String()
}

func formatInputActionHuman(data jsontext.Value, st term.Styler) string {
	var res ctl.InputActionResult
	if err := json.Unmarshal(data, &res); err != nil || res.Action == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.Title("Input " + res.Action))
	if res.NodeID != 0 {
		fmt.Fprintf(&b, " #%d", res.NodeID)
	}
	if res.TestID != "" {
		fmt.Fprintf(&b, " (%s)", res.TestID)
	}
	if res.Key != "" {
		fmt.Fprintf(&b, " key=%s", st.Accent(res.Key))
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
		fmt.Fprintf(&b, "  %s", colorOutcome(st, res.Outcome))
	}
	fmt.Fprintf(&b, "  %s", st.Dim(term.Count(res.Events, "event")))
	return b.String()
}
