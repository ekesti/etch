package ctlcmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"sort"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/term"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type ctlFormatOpts struct {
	Limit       int
	MaxDepth    int
	MaxChildren int
	Filter      string
	Width       int
}

var probePhaseNames = [...]string{
	"input",
	"animate",
	"build",
	"layout",
	"compile",
	"gpu-encode",
	"gpu-present",
	"access",
}

var probeWakeNames = [...]string{
	"none",
	"input",
	"motion",
	"dirty",
	"env",
	"resize",
	"explicit",
}

func formatCtlResponse(sub string, data jsontext.Value, st term.Styler, opts ctlFormatOpts) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return st.Green("ok")
	}

	switch sub {
	case "status":
		if out := formatStatusHuman(trimmed, st); out != "" {
			return out
		}
	case "summary":
		if out := FormatSummaryHuman(trimmed, st); out != "" {
			return out
		}
	case "memory":
		if out := FormatMemoryHuman(trimmed, st); out != "" {
			return out
		}
	case "frames":
		if out := formatFramesHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdJank:
		if hasJSONKey(trimmed, "threshold_ms") {
			if out := formatJankBundleHuman(trimmed, st, opts.Limit); out != "" {
				return out
			}
		} else if out := formatFramesHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case "scopes":
		if out := formatScopesHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case "windows":
		if out := formatWindowsHuman(trimmed, st); out != "" {
			return out
		}
	case "i18n":
		if out := formatI18nHuman(trimmed, st); out != "" {
			return out
		}
	case "env":
		if out := formatEnvHuman(trimmed, st); out != "" {
			return out
		}
	case "motion":
		if out := formatMotionHuman(trimmed, st); out != "" {
			return out
		}
	case "pick":
		if out := formatPickHuman(trimmed, st); out != "" {
			return out
		}
	case "token":
		if out := formatTokenHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdCapabilities:
		if out := formatCapabilitiesHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdAudit:
		if out := formatAuditAllOrSubHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdInput:
		if hasJSONKey(trimmed, "action") {
			if out := formatInputActionHuman(trimmed, st); out != "" {
				return out
			}
		} else if out := formatExplainInputHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdPixel:
		if out := formatExplainPixelHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdL1:
		if out := formatL1Human(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdXray:
		if out := formatXrayHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdCapture:
		if out := formatCaptureHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdNode:
		if hasJSONKey(trimmed, "active", "go_snippet") {
			if out := formatNodeOverrideHuman(trimmed, st); out != "" {
				return out
			}
		}
	case ctl.CmdVault:
		if out := formatVaultHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdMount:
		if out := formatDevMountHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdFocus:
		if out := formatFocusHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdProbe, "mask", "overlay":
		if hasJSONKey(trimmed, "mask_names", "frames") {
			if out := formatStatusHuman(trimmed, st); out != "" {
				return out
			}
		}
	case ctl.CmdTasks:
		if out := formatTasksHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdCallsites:
		if out := formatCallsitesHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdWarnings:
		if out := formatWarningsHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdScreenshot:
		if out := formatScreenshotHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdChain:
		if out := formatChainHuman(trimmed, st); out != "" {
			return out
		}
	case ctl.CmdRule:
		if out := formatRuleHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	}

	return formatGenericJSONHuman(trimmed, st, opts.Limit)
}

func formatAuditAllOrSubHuman(data jsontext.Value, st term.Styler, limit int) string {
	if !hasJSONKey(data, "node_count", "issues", "active_channels", "backend", "pixel_checked") && hasJSONKey(data, "layout", "idle", "parity") {
		var all ctl.AuditAllResult
		if err := json.Unmarshal(data, &all); err != nil {
			return ""
		}
		var parts []string
		if all.Layout != nil {
			b, _ := json.Marshal(all.Layout)
			if s := formatAuditLayoutHuman(b, st, limit); s != "" {
				parts = append(parts, s)
			}
		}
		if all.Idle != nil {
			b, _ := json.Marshal(all.Idle)
			if s := formatAuditIdleHuman(b, st); s != "" {
				parts = append(parts, s)
			}
		}
		if all.Parity != nil {
			b, _ := json.Marshal(all.Parity)
			if s := formatAuditParityHuman(b, st); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	if hasJSONKey(data, "node_count", "issues") {
		return formatAuditLayoutHuman(data, st, limit)
	}
	if hasJSONKey(data, "idle", "pending_scopes") {
		return formatAuditIdleHuman(data, st)
	}
	if hasJSONKey(data, "backend", "pixel_checked") {
		return formatAuditParityHuman(data, st)
	}
	return ""
}

func formatCallsitesHuman(data jsontext.Value, st term.Styler) string {
	var cs struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(data, &cs); err != nil {
		return ""
	}
	state := st.Dim("disabled")
	if cs.Enabled {
		state = st.BoldGreen("enabled")
	}
	return fmt.Sprintf("%s %s", st.BoldCyan("Callsites:"), state)
}

type ctlStatusPayload struct {
	Mask        uint32 `json:"mask"`
	MaskNames   string `json:"mask_names"`
	Overlay     string `json:"overlay"`
	HasStorage  bool   `json:"has_storage"`
	Epoch       uint64 `json:"epoch"`
	Frames      uint64 `json:"frames"`
	Wakeups     uint64 `json:"wakeups"`
	RootRebuild uint64 `json:"root_rebuilds"`
	JankCount   uint64 `json:"jank_count"`
	Trigger     struct {
		State       string `json:"state"`
		Mask        uint8  `json:"mask"`
		PostFrames  uint16 `json:"post_frames"`
		BudgetNS    int64  `json:"budget_ns"`
		OneShot     bool   `json:"one_shot"`
		HasIncident bool   `json:"has_incident"`
	} `json:"trigger"`
	Capture struct {
		Active   bool `json:"active"`
		Count    int  `json:"count"`
		Capacity int  `json:"capacity"`
		Wrap     bool `json:"wrap"`
	} `json:"capture"`
	Runtime *struct {
		Backend  string `json:"backend"`
		Surfaces int    `json:"surfaces"`
	} `json:"runtime,omitempty"`
	Telemetry *ctl.RenderTelemetry `json:"telemetry,omitempty"`
}

func formatStatusHuman(data jsontext.Value, st term.Styler) string {
	var s ctlStatusPayload
	if err := json.Unmarshal(data, &s); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Probe Status"))
	b.WriteByte('\n')

	overlayVal := s.Overlay
	if overlayVal == "" {
		overlayVal = "off"
	}
	if overlayVal == "off" {
		overlayVal = st.Dim("off")
	} else {
		overlayVal = st.BoldGreen(overlayVal)
	}
	jankStr := st.Green("0")
	if s.JankCount > 0 {
		jankStr = st.BoldRed(fmt.Sprintf("%d", s.JankCount))
	}
	maskNames := s.MaskNames
	if maskNames == "" {
		maskNames = "none"
	}

	fmt.Fprintf(&b, "  %-14s %s %s  %s %s  %s %s  %s %s\n",
		st.Gray("counters:"),
		st.Dim("epoch"), st.Bold(fmt.Sprintf("%d", s.Epoch)),
		st.Dim("frames"), st.Bold(fmt.Sprintf("%d", s.Frames)),
		st.Dim("wakeups"), fmt.Sprintf("%d", s.Wakeups),
		st.Dim("jank"), jankStr,
	)
	fmt.Fprintf(&b, "  %-14s %d  %s %s\n",
		st.Gray("rebuilds:"),
		s.RootRebuild,
		st.Dim("overlay:"),
		overlayVal,
	)
	fmt.Fprintf(&b, "  %-14s %s %s  %s %v\n",
		st.Gray("mask:"),
		st.Cyan(maskNames),
		st.Dim(fmt.Sprintf("(0x%02x)", s.Mask)),
		st.Dim("storage:"), s.HasStorage,
	)
	if s.Runtime != nil {
		fmt.Fprintf(&b, "  %-14s %s  %s %d\n",
			st.Gray("runtime:"),
			st.BoldGreen(s.Runtime.Backend),
			st.Dim("surfaces:"), s.Runtime.Surfaces,
		)
	}
	trigState := s.Trigger.State
	if trigState == "" {
		trigState = "idle"
	}
	trigStyled := st.Dim(trigState)
	if s.Trigger.HasIncident {
		trigStyled = st.BoldYellow(trigState + " (incident)")
	}
	fmt.Fprintf(&b, "  %-14s %s  %s %s  %s %d  %s %v\n",
		st.Gray("trigger:"),
		trigStyled,
		st.Dim("budget:"), term.FormatDuration(time.Duration(s.Trigger.BudgetNS)),
		st.Dim("post:"), s.Trigger.PostFrames,
		st.Dim("one-shot:"), s.Trigger.OneShot,
	)
	capState := st.Dim("inactive")
	if s.Capture.Active {
		capState = st.BoldGreen("active")
	}
	fmt.Fprintf(&b, "  %-14s %s  %d/%d  %s %v",
		st.Gray("capture:"),
		capState,
		s.Capture.Count, s.Capture.Capacity,
		st.Dim("wrap:"), s.Capture.Wrap,
	)
	formatRenderTelemetryLines(&b, st, s.Telemetry)
	return b.String()
}

type ctlSummaryPayload struct {
	Epoch           uint64          `json:"Epoch"`
	TotalFrames     uint64          `json:"TotalFrames"`
	Wakeups         uint64          `json:"Wakeups"`
	RootRebuilds    uint64          `json:"RootRebuilds"`
	JankCount       uint64          `json:"JankCount"`
	Buffered        int             `json:"Buffered"`
	ColdResumeCnt   int             `json:"ColdResumeCnt"`
	OverlayFrames   int             `json:"OverlayFrames"`
	TotalP50        time.Duration   `json:"TotalP50"`
	TotalP95        time.Duration   `json:"TotalP95"`
	TotalMax        time.Duration   `json:"TotalMax"`
	PhaseP95        []time.Duration `json:"PhaseP95"`
	PhaseMax        []time.Duration `json:"PhaseMax"`
	AvgUploadBytes  uint64          `json:"AvgUploadBytes"`
	FullDamageCnt   int             `json:"FullDamageCnt"`
	ClipTierMax     []uint16        `json:"ClipTierMax"`
	WakeHist        []uint64        `json:"WakeHist"`
	ActiveIntervals int             `json:"ActiveIntervals"`
	DtP50           time.Duration   `json:"DtP50"`
	DtP90           time.Duration   `json:"DtP90"`
	DtP95           time.Duration   `json:"DtP95"`
	DtMax           time.Duration   `json:"DtMax"`
	MissedVSyncCnt  int             `json:"MissedVSyncCnt"`
	EffectiveFPS    float64         `json:"EffectiveFPS"`
}

func FormatSummaryHuman(data jsontext.Value, st term.Styler) string {
	var s ctlSummaryPayload
	if err := json.Unmarshal(data, &s, ctl.JSONOptions()); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Probe Summary"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(epoch %d, buffered %d frames)", s.Epoch, s.Buffered)))

	jankStr := st.Green(fmt.Sprintf("%d", s.JankCount))
	if s.JankCount > 0 {
		jankStr = st.BoldRed(fmt.Sprintf("%d", s.JankCount))
	}
	fmt.Fprintf(&b, "  %-12s frames=%s  wakeups=%d  root_rebuilds=%d  jank=%s\n",
		st.Gray("activity:"),
		st.Bold(fmt.Sprintf("%d", s.TotalFrames)),
		s.Wakeups, s.RootRebuilds, jankStr,
	)
	fmt.Fprintf(&b, "  %-12s p50=%s  p95=%s  max=%s  %s=%s\n",
		st.Gray("frame time:"),
		st.BoldGreen(term.FormatDuration(s.TotalP50)),
		colorDuration(st, s.TotalP95, 8*time.Millisecond, 16*time.Millisecond),
		colorDuration(st, s.TotalMax, 12*time.Millisecond, 20*time.Millisecond),
		st.Dim("avg_upload"), term.FormatBytes(s.AvgUploadBytes),
	)
	fmt.Fprintf(&b, "  %-12s full_damage=%d  cold_resume=%d  overlay_frames=%d",
		st.Gray("pipeline:"),
		s.FullDamageCnt, s.ColdResumeCnt, s.OverlayFrames,
	)
	if s.ActiveIntervals > 0 {
		missedPct := 100 * float64(s.MissedVSyncCnt) / float64(s.ActiveIntervals)
		missedStr := st.Green(fmt.Sprintf("%d/%d (%.1f%%)", s.MissedVSyncCnt, s.ActiveIntervals, missedPct))
		if s.MissedVSyncCnt > 0 {
			missedStr = st.BoldRed(fmt.Sprintf("%d/%d (%.1f%%)", s.MissedVSyncCnt, s.ActiveIntervals, missedPct))
		}
		fmt.Fprintf(&b, "\n  %-12s fps=%.1f  dt_p50=%s  dt_p90=%s  dt_p95=%s  dt_max=%s  missed_vsync=%s",
			st.Gray("cadence:"),
			s.EffectiveFPS,
			term.FormatDuration(s.DtP50),
			colorDuration(st, s.DtP90, 9*time.Millisecond, 12*time.Millisecond),
			colorDuration(st, s.DtP95, 10*time.Millisecond, 14*time.Millisecond),
			colorDuration(st, s.DtMax, 12*time.Millisecond, 18*time.Millisecond),
			missedStr,
		)
	}

	var phases []string
	for i, name := range probePhaseNames {
		var p95, mx time.Duration
		if i < len(s.PhaseP95) {
			p95 = s.PhaseP95[i]
		}
		if i < len(s.PhaseMax) {
			mx = s.PhaseMax[i]
		}
		if p95 == 0 && mx == 0 {
			continue
		}
		phases = append(phases, fmt.Sprintf("%-11s p95=%-8s max=%s",
			st.Cyan(name),
			term.FormatDuration(p95),
			term.FormatDuration(mx),
		))
	}
	if len(phases) > 0 {
		b.WriteByte('\n')
		b.WriteString(st.Gray("  phases:\n"))
		for _, p := range phases {
			fmt.Fprintf(&b, "    %s\n", p)
		}
		// trim trailing newline before wakes if needed
		trimmed := strings.TrimSuffix(b.String(), "\n")
		b.Reset()
		b.WriteString(trimmed)
	}

	var wakes []string
	for i, name := range probeWakeNames {
		if i < len(s.WakeHist) && s.WakeHist[i] > 0 {
			wakes = append(wakes, fmt.Sprintf("%s=%d", name, s.WakeHist[i]))
		}
	}
	if len(wakes) > 0 {
		fmt.Fprintf(&b, "\n  %-12s %s", st.Gray("wakes:"), strings.Join(wakes, "  "))
	}

	if len(s.ClipTierMax) >= 4 {
		fmt.Fprintf(&b, "\n  %-12s scissor=%d  sdf=%d  stencil=%d  a8=%d",
			st.Gray("clip tiers:"),
			s.ClipTierMax[0], s.ClipTierMax[1], s.ClipTierMax[2], s.ClipTierMax[3],
		)
	}
	return b.String()
}

type ctlMemSample struct {
	Frame           uint64  `json:"Frame"`
	AtlasMaskBytes  uint64  `json:"AtlasMaskBytes"`
	AtlasShapeBytes uint64  `json:"AtlasShapeBytes"`
	AtlasColorBytes uint64  `json:"AtlasColorBytes"`
	ImageCacheBytes uint64  `json:"ImageCacheBytes"`
	PurgeableBytes  uint64  `json:"PurgeableBytes"`
	HeapAlloc       uint64  `json:"HeapAlloc"`
	HeapSys         uint64  `json:"HeapSys"`
	TotalAlloc      uint64  `json:"TotalAlloc"`
	NumGC           uint32  `json:"NumGC"`
	LastPauseNS     uint64  `json:"LastPauseNS"`
	GCCPUFraction   float64 `json:"GCCPUFraction"`
	ResidencyTier   uint8   `json:"ResidencyTier"`
	HasGoMemStats   bool    `json:"HasGoMemStats"`
	LiveChunks      uint32  `json:"LiveChunks"`
	LivePrims       uint32  `json:"LivePrims"`
	LiveLayers      uint32  `json:"LiveLayers"`
	LiveParams      uint32  `json:"LiveParams"`
	ActiveMotions   uint32  `json:"ActiveMotions"`
	HitRegions      uint32  `json:"HitRegions"`
	ArenaNodeCap    uint32  `json:"ArenaNodeCap"`
	ArenaNodeLive   uint32  `json:"ArenaNodeLive"`
	ArenaTextCap    uint32  `json:"ArenaTextCap"`
	ArenaBytes      uint64  `json:"ArenaBytes"`
}

type ctlMemoryBundle struct {
	Snapshot ctlMemSample   `json:"snapshot"`
	Recent   []ctlMemSample `json:"recent"`
}

func FormatMemoryHuman(data jsontext.Value, st term.Styler) string {
	var m ctlMemoryBundle
	if err := json.Unmarshal(data, &m); err != nil {
		return ""
	}
	s := m.Snapshot
	var b strings.Builder
	b.WriteString(st.BoldCyan("Memory & Scene Residency"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(frame %d, tier %d)", s.Frame, s.ResidencyTier)))
	fmt.Fprintf(&b, "  %-12s mask=%s  shape=%s  color=%s  images=%s  purgeable=%s\n",
		st.Gray("gpu/atlas:"),
		st.Bold(term.FormatBytes(s.AtlasMaskBytes)),
		st.Bold(term.FormatBytes(s.AtlasShapeBytes)),
		st.Bold(term.FormatBytes(s.AtlasColorBytes)),
		term.FormatBytes(s.ImageCacheBytes),
		term.FormatBytes(s.PurgeableBytes),
	)
	if s.ArenaNodeCap > 0 || s.ArenaTextCap > 0 || s.ArenaBytes > 0 {
		fmt.Fprintf(&b, "\n  %-12s nodes=%d/%d  texts_cap=%d  bytes=%s",
			st.Gray("ui arena:"),
			s.ArenaNodeLive, s.ArenaNodeCap, s.ArenaTextCap, term.FormatBytes(s.ArenaBytes),
		)
	}
	if s.HasGoMemStats {
		extra := ""
		if s.HeapSys > 0 {
			extra += fmt.Sprintf("  heap_sys=%s", term.FormatBytes(s.HeapSys))
		}
		if s.LastPauseNS > 0 {
			extra += fmt.Sprintf("  last_pause=%s", term.FormatDuration(time.Duration(s.LastPauseNS)))
		}
		if s.GCCPUFraction > 0 {
			extra += fmt.Sprintf("  gc_cpu=%.2f%%", s.GCCPUFraction*100)
		}
		fmt.Fprintf(&b, "\n  %-12s heap_alloc=%s  total_alloc=%s  num_gc=%d%s",
			st.Gray("go heap:"),
			st.BoldGreen(term.FormatBytes(s.HeapAlloc)),
			term.FormatBytes(s.TotalAlloc),
			s.NumGC,
			extra,
		)
	}
	return b.String()
}

type ctlFramePayload struct {
	Seq                     uint64               `json:"Seq"`
	Frame                   uint64               `json:"Frame"`
	Total                   time.Duration        `json:"Total"`
	FrameBudget             time.Duration        `json:"FrameBudget"`
	Wake                    uint8                `json:"Wake"`
	WakeSource              string               `json:"wake_source"`
	Flags                   uint8                `json:"Flags"`
	RebuiltScopes           uint32               `json:"RebuiltScopes"`
	RootRebuild             bool                 `json:"RootRebuild"`
	Skipped                 bool                 `json:"Skipped"`
	Draws                   uint32               `json:"Draws"`
	Instances               uint32               `json:"Instances"`
	UploadedBytes           uint64               `json:"UploadedBytes"`
	DamageRects             uint32               `json:"DamageRects"`
	FullDamage              bool                 `json:"FullDamage"`
	GCCycles                uint32               `json:"gc_cycles"`
	GCPauseNS               uint64               `json:"gc_pause_ns"`
	TextShapesCold          uint32               `json:"text_shapes_cold"`
	GlyphsRasterized        uint32               `json:"glyphs_rasterized"`
	LayoutNodesVisited      uint32               `json:"layout_nodes_visited"`
	ItemCount               uint32               `json:"item_count,omitempty"`
	ParamCount              uint32               `json:"param_count,omitempty"`
	TransformCount          uint32               `json:"transform_count,omitempty"`
	ClipCount               uint32               `json:"clip_count,omitempty"`
	GlyphRunCount           uint32               `json:"glyph_run_count,omitempty"`
	ActiveChannels          uint32               `json:"active_channels,omitempty"`
	ActiveInteractiveLeases uint32               `json:"active_interactive_leases,omitempty"`
	BufferAgeHits           uint32               `json:"buffer_age_hits,omitempty"`
	CullMode                uint8                `json:"cull_mode,omitempty"`
	MemorylessDepth         uint8                `json:"memoryless_depth,omitempty"`
	ScratchRTBytes          uint64               `json:"scratch_rt_bytes,omitempty"`
	SnapshotBuildNS         int64                `json:"snapshot_build_ns,omitempty"`
	Host                    *ctl.HostFrameTiming `json:"host"`
}

func formatFramesHuman(data jsontext.Value, st term.Styler, limit int) string {
	var frames []ctlFramePayload
	if err := json.Unmarshal(data, &frames, ctl.JSONOptions()); err != nil {
		return ""
	}
	if len(frames) == 0 {
		return st.Dim("no frame records in buffer")
	}
	total := len(frames)
	start := 0
	if limit > 0 && total > limit {
		start = total - limit
	}
	shown := frames[start:]

	var b strings.Builder
	b.WriteString(st.BoldCyan("Frames"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d recorded)", total)))
	fmt.Fprintf(&b, "  %s\n", st.Gray("FRAME    SEQ    WAKE      TOTAL     DRAWS  INST   DMG   FLAGS"))
	for _, f := range shown {
		wake := "unknown"
		if int(f.Wake) < len(probeWakeNames) {
			wake = probeWakeNames[f.Wake]
		}
		var flags []string
		if f.Flags&(1<<2) != 0 {
			flags = append(flags, st.BoldRed("JANK"))
		}
		if f.Flags&(1<<0) != 0 {
			flags = append(flags, st.Yellow("cold"))
		}
		if f.Flags&(1<<1) != 0 {
			flags = append(flags, st.Magenta("ovl"))
		}
		if f.RootRebuild {
			flags = append(flags, st.Yellow("root"))
		} else if f.RebuiltScopes > 0 {
			flags = append(flags, st.Cyan(fmt.Sprintf("scopes:%d", f.RebuiltScopes)))
		}
		if f.Skipped {
			flags = append(flags, st.Red("skip"))
		}
		if f.WakeSource != "" {
			flags = append(flags, st.Blue("src:"+f.WakeSource))
		}
		if f.GCCycles > 0 || f.GCPauseNS > 0 {
			flags = append(flags, st.Red(fmt.Sprintf("gc=%d/%s", f.GCCycles, term.FormatDuration(time.Duration(f.GCPauseNS)))))
		}
		if f.TextShapesCold > 0 || f.GlyphsRasterized > 0 {
			flags = append(flags, st.Dim(fmt.Sprintf("txt=%d/gly=%d", f.TextShapesCold, f.GlyphsRasterized)))
		}
		if f.ItemCount > 0 || f.ActiveChannels > 0 || f.ScratchRTBytes > 0 || f.BufferAgeHits > 0 {
			cull := "cpu"
			if f.CullMode != 0 {
				cull = "gpu"
			}
			flags = append(flags, st.Cyan(fmt.Sprintf("items=%d,ch=%d,cull=%s,age=%d", f.ItemCount, f.ActiveChannels, cull, f.BufferAgeHits)))
		}
		if f.Host != nil {
			timing := fmt.Sprintf("%s/%s/%s",
				term.FormatDuration(time.Duration(f.Host.HostDecodeNS)),
				term.FormatDuration(time.Duration(f.Host.HostRenderAppNS)),
				term.FormatDuration(time.Duration(f.Host.HostPresentNS)),
			)
			hTag := "host=" + timing
			if f.Host.HostQueueWaitNS >= 500_000 {
				hTag = fmt.Sprintf("host=q:%s,%s",
					term.FormatDuration(time.Duration(f.Host.HostQueueWaitNS)),
					timing,
				)
			}
			if f.Host.DevToolsContended {
				hTag += "+dt"
			}
			flags = append(flags, st.Cyan(hTag))
		}
		dmg := fmt.Sprintf("%d", f.DamageRects)
		if f.FullDamage {
			dmg = st.Yellow("FULL")
		}
		flagStr := st.Dim("-")
		if len(flags) > 0 {
			flagStr = strings.Join(flags, ",")
		}
		fmt.Fprintf(&b, "  %-7d  %-5d  %-8s  %-8s  %-5d  %-5d  %-4s  %s\n",
			f.Frame, f.Seq, wake,
			colorDuration(st, f.Total, 8*time.Millisecond, 16*time.Millisecond),
			f.Draws, f.Instances, dmg, flagStr,
		)
	}
	if start > 0 {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

type ctlScopePayload struct {
	Seq      uint64 `json:"Seq"`
	Frame    uint64 `json:"Frame"`
	ScopeID  uint32 `json:"ScopeID"`
	Reason   uint8  `json:"Reason"`
	Label    string `json:"label"`
	Callsite string `json:"callsite"`
	Trigger  string `json:"trigger"`
}

func formatScopesHuman(data jsontext.Value, st term.Styler, limit int) string {
	var scopes []ctlScopePayload
	if err := json.Unmarshal(data, &scopes); err != nil {
		return ""
	}
	if len(scopes) == 0 {
		return st.Dim("no scope rebuild attributions buffered")
	}
	reasons := [...]string{"dirty_scope", "env_change", "state_mutation", "structural_watch", "root_fallback"}
	total := len(scopes)
	start := 0
	if limit > 0 && total > limit {
		start = total - limit
	}
	shown := scopes[start:]

	var b strings.Builder
	b.WriteString(st.BoldCyan("Scope Rebuilds"))
	fmt.Fprintf(&b, " %s\n", st.Dim(fmt.Sprintf("(%d recorded)", total)))
	for _, s := range shown {
		reason := fmt.Sprintf("reason(%d)", s.Reason)
		if int(s.Reason) < len(reasons) {
			reason = reasons[s.Reason]
		}
		extra := ""
		if s.Label != "" {
			extra += "  " + st.Cyan(s.Label)
		}
		if s.Trigger != "" {
			extra += "  " + st.Blue("via="+s.Trigger)
		}
		if s.Callsite != "" {
			extra += "  " + st.Dim(s.Callsite)
		}
		fmt.Fprintf(&b, "  frame %-6d seq %-5d scope %-4d %s%s\n",
			s.Frame, s.Seq, s.ScopeID, st.Yellow(reason), extra,
		)
	}
	if start > 0 {
		fmt.Fprintf(&b, "  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return strings.TrimRight(b.String(), "\n")
}

type ctlWindowPayload struct {
	ID         int    `json:"id"`
	Title      string `json:"title"`
	StateKey   string `json:"state_key,omitempty"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Maximized  bool   `json:"maximized,omitempty"`
	FullScreen bool   `json:"fullscreen,omitempty"`
	Focused    bool   `json:"focused,omitempty"`
}

func formatWindowsHuman(data jsontext.Value, st term.Styler) string {
	var wins []ctlWindowPayload
	if err := json.Unmarshal(data, &wins); err != nil {
		return ""
	}
	if len(wins) == 0 {
		return st.Dim("no open windows")
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("Windows"))
	b.WriteByte('\n')
	for _, w := range wins {
		var flags []string
		if w.Focused {
			flags = append(flags, st.Green("focused"))
		}
		if w.Maximized {
			flags = append(flags, st.Cyan("max"))
		}
		if w.FullScreen {
			flags = append(flags, st.Magenta("fullscreen"))
		}
		flagStr := ""
		if len(flags) > 0 {
			flagStr = "  [" + strings.Join(flags, ", ") + "]"
		}
		keyStr := ""
		if w.StateKey != "" {
			keyStr = " " + st.Dim("("+w.StateKey+")")
		}
		fmt.Fprintf(&b, "  #%d  %s%s  %dx%d @ (%d,%d)%s\n",
			w.ID, st.Bold(w.Title), keyStr, w.Width, w.Height, w.X, w.Y, flagStr,
		)
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatEnvHuman(data jsontext.Value, st term.Styler) string {
	return formatKVTitle("Environment Overrides", data, st)
}

func formatI18nHuman(data jsontext.Value, st term.Styler) string {
	var p struct {
		Locale             string   `json:"locale"`
		ChosenLocale       string   `json:"chosen_locale"`
		DevOverride        string   `json:"dev_override"`
		PreferredLanguages []string `json:"preferred_languages"`
		SupportedLanguages []string `json:"supported_languages"`
		RightToLeft        bool     `json:"right_to_left"`
		Pseudo             bool     `json:"pseudo"`
		Catalogs           []struct {
			Name      string   `json:"name"`
			Source    string   `json:"source"`
			Languages []string `json:"languages"`
			Messages  int      `json:"messages"`
		} `json:"catalogs"`
	}
	if err := json.Unmarshal(data, &p); err != nil || p.Locale == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan("i18n & Locale"))
	b.WriteByte('\n')
	dir := "LTR"
	if p.RightToLeft {
		dir = "RTL"
	}
	fmt.Fprintf(&b, "  locale=%s  dir=%s", st.Bold(p.Locale), dir)
	if p.DevOverride != "" {
		fmt.Fprintf(&b, "  dev_override=%s", st.Magenta(p.DevOverride))
	}
	if p.ChosenLocale != "" {
		fmt.Fprintf(&b, "  chosen=%s", p.ChosenLocale)
	}
	if p.Pseudo {
		fmt.Fprintf(&b, "  %s", st.Yellow("[pseudo]"))
	}
	b.WriteByte('\n')
	if len(p.SupportedLanguages) > 0 {
		fmt.Fprintf(&b, "  supported: %s\n", strings.Join(p.SupportedLanguages, ", "))
	}
	if len(p.PreferredLanguages) > 0 {
		fmt.Fprintf(&b, "  preferred: %s\n", strings.Join(p.PreferredLanguages, ", "))
	}
	for _, cat := range p.Catalogs {
		fmt.Fprintf(&b, "  catalog %-10s source=%s  messages=%d  langs=[%s]\n",
			cat.Name, cat.Source, cat.Messages, strings.Join(cat.Languages, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatMotionHuman(data jsontext.Value, st term.Styler) string {
	return formatKVTitle("Motion Clock", data, st)
}

func formatPickHuman(data jsontext.Value, st term.Styler) string {
	return formatKVTitle("Hit Pick", data, st)
}

func formatTokenHuman(data jsontext.Value, st term.Styler) string {
	return formatKVTitle("Theme Tokens", data, st)
}

func formatKVTitle(title string, data jsontext.Value, st term.Styler) string {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return ""
	}
	if len(obj) == 0 {
		return st.BoldCyan(title) + " " + st.Dim("(empty)")
	}
	var b strings.Builder
	b.WriteString(st.BoldCyan(title))
	b.WriteByte('\n')
	writeKVMap(&b, obj, st, "  ")
	return strings.TrimRight(b.String(), "\n")
}

func formatGenericJSONHuman(data jsontext.Value, st term.Styler, limit int) string {
	var val any
	if err := json.Unmarshal(data, &val); err != nil {
		return string(data)
	}
	switch v := val.(type) {
	case map[string]any:
		if len(v) == 0 {
			return st.Dim("(empty object)")
		}
		var b strings.Builder
		writeKVMap(&b, v, st, "")
		return strings.TrimRight(b.String(), "\n")
	case []any:
		if len(v) == 0 {
			return st.Dim("(empty list)")
		}
		total := len(v)
		shown := v
		if limit > 0 && total > limit {
			shown = v[:limit]
		}
		var b strings.Builder
		for i, item := range shown {
			switch obj := item.(type) {
			case map[string]any:
				fmt.Fprintf(&b, "%s\n", st.Gray(fmt.Sprintf("[%d]", i)))
				writeKVMap(&b, obj, st, "  ")
			default:
				fmt.Fprintf(&b, "  • %s\n", formatScalar(item, st))
			}
		}
		if len(shown) < total {
			fmt.Fprintf(&b, "%s\n", st.Dim(fmt.Sprintf("… showing %d of %d (use --limit 0 for all)", len(shown), total)))
		}
		return strings.TrimRight(b.String(), "\n")
	default:
		return formatScalar(v, st)
	}
}

func writeKVMap(b *strings.Builder, m map[string]any, st term.Styler, indent string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := m[k]
		switch nested := val.(type) {
		case map[string]any:
			if len(nested) == 0 {
				fmt.Fprintf(b, "%s%s: %s\n", indent, st.Cyan(k), st.Dim("{}"))
			} else {
				fmt.Fprintf(b, "%s%s:\n", indent, st.Cyan(k))
				writeKVMap(b, nested, st, indent+"  ")
			}
		case []any:
			if len(nested) == 0 {
				fmt.Fprintf(b, "%s%s: %s\n", indent, st.Cyan(k), st.Dim("[]"))
			} else if len(nested) <= 6 && isScalarSlice(nested) {
				parts := make([]string, len(nested))
				for i, item := range nested {
					parts[i] = formatScalar(item, st)
				}
				fmt.Fprintf(b, "%s%s: [%s]\n", indent, st.Cyan(k), strings.Join(parts, ", "))
			} else {
				fmt.Fprintf(b, "%s%s: %s\n", indent, st.Cyan(k), st.Dim(fmt.Sprintf("(%d items)", len(nested))))
			}
		default:
			fmt.Fprintf(b, "%s%s: %s\n", indent, st.Cyan(k), formatScalar(val, st))
		}
	}
}

func isScalarSlice(items []any) bool {
	for _, it := range items {
		switch it.(type) {
		case map[string]any, []any:
			return false
		}
	}
	return true
}

func formatScalar(v any, st term.Styler) string {
	switch x := v.(type) {
	case nil:
		return st.Dim("null")
	case bool:
		if x {
			return st.Green("true")
		}
		return st.Red("false")
	case float64:
		if x == float64(int64(x)) {
			return st.Yellow(fmt.Sprintf("%d", int64(x)))
		}
		return st.Yellow(fmt.Sprintf("%.3g", x))
	case string:
		return term.TruncateEnd(x, 80)
	default:
		return fmt.Sprint(x)
	}
}

func colorDuration(st term.Styler, d, warn, danger time.Duration) string {
	txt := term.FormatDuration(d)
	switch {
	case danger > 0 && d >= danger:
		return st.BoldRed(txt)
	case warn > 0 && d >= warn:
		return st.Yellow(txt)
	default:
		return st.Green(txt)
	}
}
