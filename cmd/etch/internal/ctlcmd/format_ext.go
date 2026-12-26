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

func formatScreenshotHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "width", "height", "sha256") {
		return ""
	}
	var res ctl.ScreenshotResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.Title("Screenshot"))
	if res.Path != "" {
		fmt.Fprintf(&b, "  %s", st.Bold(res.Path))
	} else if res.PNGBase64 != "" {
		fmt.Fprintf(&b, "  %s", st.Dim("(inline base64 PNG)"))
	}
	b.WriteByte('\n')

	fmt.Fprintf(&b, "  %s %dx%d", reportLabel(st, "image"), res.Width, res.Height)
	if res.FullWidth != res.Width || res.FullHeight != res.Height {
		fmt.Fprintf(&b, " %s", st.Dim(fmt.Sprintf("(cropped from %dx%d)", res.FullWidth, res.FullHeight)))
	}
	fmt.Fprintf(&b, " @ %.2gx  backend=%s  size=%.1f KB\n",
		res.Scale, res.Backend, float64(res.Bytes)/1024.0,
	)
	if res.NodeID > 0 || res.Crop != nil {
		fmt.Fprintf(&b, "  %s", reportLabel(st, "region"))
		if res.NodeID > 0 {
			fmt.Fprintf(&b, " node=#%d", res.NodeID)
		}
		if res.Crop != nil {
			fmt.Fprintf(&b, " crop=(%.1f,%.1f %.1fx%.1f)", res.Crop.X, res.Crop.Y, res.Crop.W, res.Crop.H)
		}
		b.WriteByte('\n')
	}
	shortSHA := res.SHA256
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	fmt.Fprintf(&b, "  %s sha256=%s  render=%.2fms  encode=%.2fms",
		reportLabel(st, "timing"), shortSHA, res.RenderMS, res.EncodeMS,
	)
	if res.FrameSeq > 0 {
		fmt.Fprintf(&b, "  frame=%d", res.FrameSeq)
	}
	return b.String()
}

func formatChainHuman(data jsontext.Value, st term.Styler) string {
	if !hasJSONKey(data, "executed", "succeeded", "steps") {
		return ""
	}
	var res ctl.ChainResult
	if err := json.Unmarshal(data, &res); err != nil {
		return ""
	}
	var b strings.Builder
	status := st.Success("OK")
	if !res.OK {
		status = st.Failure("FAIL")
	}
	fmt.Fprintf(&b, "%s  %s  %s", st.Title("Chain"), status,
		st.Dim(fmt.Sprintf("%d ok, %d skipped, %d failed in %.2fms", res.Succeeded, res.Skipped, res.Failed, res.DurationMS)))
	var rows [][]string
	for _, s := range res.Steps {
		label := s.Cmd
		if label == "" {
			label = s.Kind
		}
		label = term.TruncateEnd(label, 36)
		if s.ID != "" {
			label = st.Dim("["+s.ID+"]") + " " + label
		}
		rows = append(rows, []string{fmt.Sprintf("[%d]", s.Index), label, st.Dim(fmt.Sprintf("%.2fms", s.DurationMS)), summarizeStepOutcome(s, st)})
	}
	writeColumns(&b, rows)
	return b.String()
}

func summarizeStepOutcome(s ctl.ChainStepResult, st term.Styler) string {
	if s.Status == "skipped" {
		return st.Dim("skipped")
	}
	if !s.OK {
		return st.Failure("Error:") + " " + s.Error
	}
	if len(s.Data) == 0 {
		return st.Success("ok")
	}
	var m map[string]any
	if err := json.Unmarshal(s.Data, &m); err == nil {
		if path, ok := m["path"].(string); ok && path != "" {
			return "shot=" + path
		}
		if issues, ok := m["issues"].([]any); ok {
			return fmt.Sprintf("issues=%d", len(issues))
		}
		if idle, ok := m["idle"].(bool); ok {
			return fmt.Sprintf("idle=%v", idle)
		}
		if pong, ok := m["pong"].(bool); ok && pong {
			return st.Success("pong")
		}
	}
	return st.Dim(term.TruncateEnd(string(s.Data), 52))
}

func formatRuleHuman(data jsontext.Value, st term.Styler, limit int) string {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if strings.HasPrefix(trimmed, "[") {
		if strings.Contains(trimmed, `"fire_id"`) {
			var hist []ctl.RuleFireRecord
			if err := json.Unmarshal(data, &hist); err == nil {
				return formatRuleHistoryList(hist, st, limit)
			}
		}
		var list []ctl.RuleStatus
		if err := json.Unmarshal(data, &list); err == nil {
			return formatRuleStatusList(list, st)
		}
		return ""
	}
	if hasJSONKey(data, "fire_id", "rule_id", "chain") {
		var fr ctl.RuleFireRecord
		if err := json.Unmarshal(data, &fr); err == nil {
			return formatRuleFireRecord(fr, st)
		}
	}
	if hasJSONKey(data, "id", "enabled", "action_count") {
		var rs ctl.RuleStatus
		if err := json.Unmarshal(data, &rs); err == nil {
			return formatRuleSingleStatus(rs, st)
		}
	}
	var kv map[string]any
	if err := json.Unmarshal(data, &kv); err == nil {
		if cleared, ok := kv["cleared"].(bool); ok && cleared {
			return fmt.Sprintf("%s  %v cleared", st.Title("Rules"), kv["removed"])
		}
		if rm, ok := kv["removed"].(string); ok && rm != "" {
			return st.Title("Removed rule") + "  " + rm
		}
	}
	return ""
}

func formatRuleStatusList(list []ctl.RuleStatus, st term.Styler) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Rules"), st.Dim(fmt.Sprintf("%d registered", len(list))))
	if len(list) == 0 {
		return b.String()
	}
	rows := [][]string{columnHeadings(st, "ID", "State", "Event", "Fires", "Actions", "Condition")}
	for _, r := range list {
		state := "enabled"
		if !r.Enabled {
			state = st.Dim("disabled")
		}
		fires := fmt.Sprintf("%d", r.Fires)
		if r.MaxFires > 0 {
			fires = fmt.Sprintf("%d/%d", r.Fires, r.MaxFires)
		}
		cond := r.When
		if cond == "" {
			cond = "(always)"
		}
		rows = append(rows, []string{r.ID, state, r.Event, fires, fmt.Sprint(r.ActionCount), term.TruncateEnd(cond, 44)})
	}
	writeColumns(&b, rows)
	return b.String()
}

func formatRuleSingleStatus(r ctl.RuleStatus, st term.Styler) string {
	var b strings.Builder
	state := st.Success("enabled")
	if !r.Enabled {
		state = st.Dim("disabled")
	}
	fmt.Fprintf(&b, "%s  %s  %s\n", st.Title("Rule"), r.ID, state)
	fmt.Fprintf(&b, "  event=%s  when=%q  actions=%d  fires=%d", r.Event, r.When, r.ActionCount, r.Fires)
	if r.MaxFires > 0 {
		fmt.Fprintf(&b, "/%d", r.MaxFires)
	}
	if r.PostFrames > 0 {
		fmt.Fprintf(&b, "  post_frames=%d", r.PostFrames)
	}
	if r.DebounceFrames > 1 {
		fmt.Fprintf(&b, "  debounce=%d", r.DebounceFrames)
	}
	if r.CooldownMS > 0 {
		fmt.Fprintf(&b, "  cooldown=%dms", r.CooldownMS)
	}
	if r.CooldownFrames > 0 {
		fmt.Fprintf(&b, "  cooldown_frames=%d", r.CooldownFrames)
	}
	return b.String()
}

func formatRuleFireRecord(fr ctl.RuleFireRecord, st term.Styler) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  FIRED  %s\n",
		st.Title("Rule"),
		fr.RuleID,
		st.Dim(fmt.Sprintf("fire#%d hit=%d frame=%d event=%s", fr.FireID, fr.Hit, fr.Frame, fr.Event)),
	)
	chainRaw, _ := json.Marshal(fr.Chain)
	b.WriteString(formatChainHuman(chainRaw, st))
	return b.String()
}

func formatRuleHistoryList(hist []ctl.RuleFireRecord, st term.Styler, limit int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Rule History"), st.Dim(term.Count(len(hist), "fire")))
	shown, total := sliceLeading(hist, limit)
	var rows [][]string
	for _, fr := range shown {
		status := st.Success("OK")
		if !fr.Chain.OK {
			status = st.Failure("FAIL")
		}
		if fr.TimestampNS > 0 {
			status = term.Pad(status, 4) + "  " + st.Dim(time.Unix(0, fr.TimestampNS).Format(time.TimeOnly))
		}
		rows = append(rows, []string{fmt.Sprintf("#%d", fr.FireID), fr.RuleID, fmt.Sprintf("hit=%d", fr.Hit),
			fmt.Sprintf("frame=%d", fr.Frame), fr.Event, status})
	}
	writeColumns(&b, rows)
	if len(shown) < total {
		fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return b.String()
}
