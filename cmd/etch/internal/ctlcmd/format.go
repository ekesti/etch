package ctlcmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"sort"
	"strings"
	"time"

	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

type ctlFormatOpts struct {
	Limit       int
	MaxDepth    int
	MaxChildren int
	Filter      string
	Width       int
}

func reportLabel(st term.Styler, label string) string {
	return term.Pad(st.Dim(label+":"), 12)
}

func writeFields(b *strings.Builder, st term.Styler, width int, label string, fields ...string) {
	prefix := "  " + reportLabel(st, label) + " "
	indent := strings.Repeat(" ", term.Width(prefix))
	b.WriteByte('\n')
	b.WriteString(term.Line(width, prefix, indent, "  ", fields...))
}

func columnHeadings(st term.Styler, cells ...string) []string {
	for i, cell := range cells {
		cells[i] = st.Dim(cell)
	}
	return cells
}

// Measure the displayed rows, including the headings. Long IDs, wide glyphs and
// styled values must all move the following column by the same number of cells.
func writeColumns(b *strings.Builder, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	widths := make([]int, len(rows[0])-1)
	for _, row := range rows {
		for i := range widths {
			widths[i] = max(widths[i], term.Width(row[i]))
		}
	}
	for _, row := range rows {
		b.WriteString("\n  ")
		for i, width := range widths {
			b.WriteString(term.Pad(row[i], width+2))
		}
		b.WriteString(row[len(row)-1])
	}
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
		return st.Success("ok")
	}

	switch sub {
	case "status":
		if out := formatStatusHuman(trimmed, st, opts.Width); out != "" {
			return out
		}
	case "summary":
		if out := FormatSummaryHuman(trimmed, st, opts.Width); out != "" {
			return out
		}
	case "memory":
		if out := FormatMemoryHuman(trimmed, st, opts.Width); out != "" {
			return out
		}
	case "frames":
		if out := formatFramesHuman(trimmed, st, opts.Limit); out != "" {
			return out
		}
	case ctl.CmdJank:
		if hasJSONKey(trimmed, "threshold_ms") {
			if out := formatJankBundleHuman(trimmed, st, opts); out != "" {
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
		if out := formatCapabilitiesHuman(trimmed, st, opts.Width); out != "" {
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
		if out := formatL1Human(trimmed, st, opts.Width); out != "" {
			return out
		}
	case ctl.CmdXray:
		if out := formatXrayHuman(trimmed, st, opts.Width); out != "" {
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
			if out := formatStatusHuman(trimmed, st, opts.Width); out != "" {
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

	out := formatGenericJSONHuman(trimmed, st, opts.Limit)
	if sub == "raw" || sub == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return out
	}
	return st.Title(strings.ToUpper(sub[:1])+sub[1:]) + "\n" + out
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
		state = st.Success("enabled")
	}
	return st.Title("Callsites") + "  " + state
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

func formatStatusHuman(data jsontext.Value, st term.Styler, width int) string {
	var s ctlStatusPayload
	if err := json.Unmarshal(data, &s); err != nil {
		return ""
	}
	if s.Overlay == "" {
		s.Overlay = "off"
	}
	if s.MaskNames == "" {
		s.MaskNames = "none"
	}
	trigger := s.Trigger.State
	if trigger == "" {
		trigger = "idle"
	}
	if s.Trigger.HasIncident {
		trigger = st.Accent(trigger + " (incident)")
	}
	capture := st.Dim("inactive")
	if s.Capture.Active {
		capture = st.Success("active")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Probe Status"), st.Dim(fmt.Sprintf("epoch %d", s.Epoch)))
	writeFields(&b, st, width, "activity", fmt.Sprintf("frames=%d", s.Frames), fmt.Sprintf("wakeups=%d", s.Wakeups),
		fmt.Sprintf("rebuilds=%d", s.RootRebuild), "jank="+formatJankCount(st, s.JankCount))
	writeFields(&b, st, width, "mask", s.MaskNames+st.Dim(fmt.Sprintf(" (0x%02x)", s.Mask)),
		fmt.Sprintf("storage=%v", s.HasStorage), "overlay="+s.Overlay)
	if s.Runtime != nil {
		writeFields(&b, st, width, "runtime", s.Runtime.Backend, fmt.Sprintf("surfaces=%d", s.Runtime.Surfaces))
	}
	writeFields(&b, st, width, "trigger", trigger, "budget="+term.FormatDuration(time.Duration(s.Trigger.BudgetNS)),
		fmt.Sprintf("post=%d", s.Trigger.PostFrames), fmt.Sprintf("one-shot=%v", s.Trigger.OneShot))
	writeFields(&b, st, width, "capture", capture, fmt.Sprintf("%d/%d", s.Capture.Count, s.Capture.Capacity),
		fmt.Sprintf("wrap=%v", s.Capture.Wrap))
	formatRenderTelemetryLines(&b, st, width, s.Telemetry)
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

func FormatSummaryHuman(data jsontext.Value, st term.Styler, width int) string {
	var s ctlSummaryPayload
	if err := json.Unmarshal(data, &s, ctl.JSONOptions()); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(term.Line(width, "", "  ", "  ", st.Title("Probe Summary"), st.Dim(fmt.Sprintf("epoch %d, %s buffered", s.Epoch, term.Count(s.Buffered, "frame")))))
	writeFields(&b, st, width, "activity", fmt.Sprintf("frames=%d", s.TotalFrames), fmt.Sprintf("wakeups=%d", s.Wakeups), fmt.Sprintf("root_rebuilds=%d", s.RootRebuilds), "jank="+formatJankCount(st, s.JankCount))
	writeFields(&b, st, width, "frame time", "p50="+term.FormatDuration(s.TotalP50),
		"p95="+colorDuration(st, s.TotalP95, 8*time.Millisecond, 16*time.Millisecond),
		"max="+colorDuration(st, s.TotalMax, 12*time.Millisecond, 20*time.Millisecond),
		"avg_upload="+term.FormatBytes(s.AvgUploadBytes))
	writeFields(&b, st, width, "pipeline", fmt.Sprintf("full_damage=%d", s.FullDamageCnt), fmt.Sprintf("cold_resume=%d", s.ColdResumeCnt), fmt.Sprintf("overlay_frames=%d", s.OverlayFrames))
	if s.ActiveIntervals > 0 {
		missedPct := 100 * float64(s.MissedVSyncCnt) / float64(s.ActiveIntervals)
		missed := fmt.Sprintf("%d/%d (%.1f%%)", s.MissedVSyncCnt, s.ActiveIntervals, missedPct)
		if s.MissedVSyncCnt > 0 {
			missed = st.Accent(missed)
		}
		writeFields(&b, st, width, "cadence", fmt.Sprintf("fps=%.1f", s.EffectiveFPS), "missed_vsync="+missed)
		writeFields(&b, st, width, "frame delta", "p50="+term.FormatDuration(s.DtP50),
			"p90="+colorDuration(st, s.DtP90, 9*time.Millisecond, 12*time.Millisecond),
			"p95="+colorDuration(st, s.DtP95, 10*time.Millisecond, 14*time.Millisecond),
			"max="+colorDuration(st, s.DtMax, 12*time.Millisecond, 18*time.Millisecond))
	}

	firstPhase := true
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
		if firstPhase {
			fmt.Fprintf(&b, "\n  %s", st.Dim("phases:"))
			firstPhase = false
		}
		fmt.Fprintf(&b, "\n    %s p95=%s max=%s", term.Pad(name, 11), term.Pad(term.FormatDuration(p95), 8), term.FormatDuration(mx))
	}

	var wakes []string
	for i, name := range probeWakeNames {
		if i < len(s.WakeHist) && s.WakeHist[i] > 0 {
			wakes = append(wakes, fmt.Sprintf("%s=%d", name, s.WakeHist[i]))
		}
	}
	if len(wakes) > 0 {
		writeFields(&b, st, width, "wakes", wakes...)
	}

	if len(s.ClipTierMax) >= 4 {
		writeFields(&b, st, width, "clip tiers", fmt.Sprintf("scissor=%d", s.ClipTierMax[0]), fmt.Sprintf("sdf=%d", s.ClipTierMax[1]), fmt.Sprintf("stencil=%d", s.ClipTierMax[2]), fmt.Sprintf("a8=%d", s.ClipTierMax[3]))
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

func FormatMemoryHuman(data jsontext.Value, st term.Styler, width int) string {
	var m ctlMemoryBundle
	if err := json.Unmarshal(data, &m); err != nil {
		return ""
	}
	s := m.Snapshot
	var b strings.Builder
	b.WriteString(term.Line(width, "", "  ", "  ", st.Title("Memory & Scene Residency"), st.Dim(fmt.Sprintf("frame %d, tier %d", s.Frame, s.ResidencyTier))))
	writeFields(&b, st, width, "gpu/atlas", "mask="+term.FormatBytes(s.AtlasMaskBytes), "shape="+term.FormatBytes(s.AtlasShapeBytes), "color="+term.FormatBytes(s.AtlasColorBytes))
	writeFields(&b, st, width, "cache", "images="+term.FormatBytes(s.ImageCacheBytes), "purgeable="+term.FormatBytes(s.PurgeableBytes))
	if s.ArenaNodeCap > 0 || s.ArenaTextCap > 0 || s.ArenaBytes > 0 {
		writeFields(&b, st, width, "ui arena", fmt.Sprintf("nodes=%d/%d", s.ArenaNodeLive, s.ArenaNodeCap), fmt.Sprintf("texts_cap=%d", s.ArenaTextCap), "bytes="+term.FormatBytes(s.ArenaBytes))
	}
	if s.HasGoMemStats {
		heap := []string{"heap_alloc=" + term.FormatBytes(s.HeapAlloc), "total_alloc=" + term.FormatBytes(s.TotalAlloc)}
		if s.HeapSys > 0 {
			heap = append(heap, "heap_sys="+term.FormatBytes(s.HeapSys))
		}
		writeFields(&b, st, width, "go heap", heap...)
		gc := []string{fmt.Sprintf("num_gc=%d", s.NumGC)}
		if s.LastPauseNS > 0 {
			gc = append(gc, "last_pause="+term.FormatDuration(time.Duration(s.LastPauseNS)))
		}
		if s.GCCPUFraction > 0 {
			gc = append(gc, fmt.Sprintf("gc_cpu=%.2f%%", s.GCCPUFraction*100))
		}
		writeFields(&b, st, width, "gc", gc...)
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
		return st.Title("Frames") + "  " + st.Dim("No frame records in buffer")
	}
	shown, total := sliceTrailing(frames, limit)
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Frames"), st.Dim(fmt.Sprintf("%d recorded", total)))
	rows := [][]string{columnHeadings(st, "Frame", "Seq", "Wake", "Total", "Draws", "Inst", "Dmg", "Flags")}
	for _, f := range shown {
		wake := "unknown"
		if int(f.Wake) < len(probeWakeNames) {
			wake = probeWakeNames[f.Wake]
		}
		var flags []string
		if f.Flags&(1<<2) != 0 {
			flags = append(flags, st.Accent("JANK"))
		}
		if f.Flags&(1<<0) != 0 {
			flags = append(flags, "cold")
		}
		if f.Flags&(1<<1) != 0 {
			flags = append(flags, "ovl")
		}
		if f.RootRebuild {
			flags = append(flags, "root")
		} else if f.RebuiltScopes > 0 {
			flags = append(flags, fmt.Sprintf("scopes:%d", f.RebuiltScopes))
		}
		if f.Skipped {
			flags = append(flags, st.Accent("skip"))
		}
		if f.WakeSource != "" {
			flags = append(flags, "src:"+f.WakeSource)
		}
		if f.GCCycles > 0 || f.GCPauseNS > 0 {
			flags = append(flags, fmt.Sprintf("gc=%d/%s", f.GCCycles, term.FormatDuration(time.Duration(f.GCPauseNS))))
		}
		if f.TextShapesCold > 0 || f.GlyphsRasterized > 0 {
			flags = append(flags, fmt.Sprintf("txt=%d/gly=%d", f.TextShapesCold, f.GlyphsRasterized))
		}
		if f.ItemCount > 0 || f.ActiveChannels > 0 || f.ScratchRTBytes > 0 || f.BufferAgeHits > 0 {
			cull := "cpu"
			if f.CullMode != 0 {
				cull = "gpu"
			}
			flags = append(flags, fmt.Sprintf("items=%d,ch=%d,cull=%s,age=%d", f.ItemCount, f.ActiveChannels, cull, f.BufferAgeHits))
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
			flags = append(flags, hTag)
		}
		dmg := fmt.Sprintf("%d", f.DamageRects)
		if f.FullDamage {
			dmg = "FULL"
		}
		flagStr := st.Dim("-")
		if len(flags) > 0 {
			flagStr = strings.Join(flags, " ")
		}
		rows = append(rows, []string{
			fmt.Sprint(f.Frame), fmt.Sprint(f.Seq), wake,
			colorDuration(st, f.Total, 8*time.Millisecond, 16*time.Millisecond),
			fmt.Sprint(f.Draws), fmt.Sprint(f.Instances), dmg, flagStr,
		})
	}
	writeColumns(&b, rows)
	if len(shown) < total {
		fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return b.String()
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
		return st.Title("Scope Rebuilds") + "  " + st.Dim("No rebuilds buffered")
	}
	reasons := [...]string{"dirty_scope", "env_change", "state_mutation", "structural_watch", "root_fallback"}
	shown, total := sliceTrailing(scopes, limit)
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", st.Title("Scope Rebuilds"), st.Dim(fmt.Sprintf("%d recorded", total)))
	var rows [][]string
	for _, s := range shown {
		reason := fmt.Sprintf("reason(%d)", s.Reason)
		if int(s.Reason) < len(reasons) {
			reason = reasons[s.Reason]
		}
		extra := ""
		if s.Label != "" {
			extra += "  " + s.Label
		}
		if s.Trigger != "" {
			extra += "  via=" + s.Trigger
		}
		if s.Callsite != "" {
			extra += "  " + st.Dim(s.Callsite)
		}
		rows = append(rows, []string{fmt.Sprintf("frame %d", s.Frame), fmt.Sprintf("seq %d", s.Seq), fmt.Sprintf("scope %d", s.ScopeID), reason + extra})
	}
	writeColumns(&b, rows)
	if len(shown) < total {
		fmt.Fprintf(&b, "\n  %s", st.Dim(fmt.Sprintf("… showing latest %d of %d (use --limit 0 for all)", len(shown), total)))
	}
	return b.String()
}

type ctlWindowPayload struct {
	ID             int    `json:"id"`
	Title          string `json:"title"`
	StateKey       string `json:"state_key,omitempty"`
	X              int    `json:"x"`
	Y              int    `json:"y"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Maximized      bool   `json:"maximized,omitempty"`
	FullScreen     bool   `json:"fullscreen,omitempty"`
	Focused        bool   `json:"focused,omitempty"`
	VirtualFocused bool   `json:"virtual_focused,omitempty"`
	Hidden         bool   `json:"hidden,omitempty"`
	Selected       bool   `json:"selected,omitempty"`
}

func formatWindowsHuman(data jsontext.Value, st term.Styler) string {
	var wins []ctlWindowPayload
	if err := json.Unmarshal(data, &wins); err != nil {
		return ""
	}
	if len(wins) == 0 {
		return st.Title("Windows") + "  " + st.Dim("No open windows")
	}
	var b strings.Builder
	b.WriteString(st.Title("Windows"))
	var rows [][]string
	for _, w := range wins {
		var flags []string
		if w.Selected {
			flags = append(flags, st.Accent("selected"))
		}
		if w.Focused {
			if w.VirtualFocused {
				flags = append(flags, st.Accent("focused (virtual)"))
			} else {
				flags = append(flags, st.Accent("focused"))
			}
		}
		if w.Hidden {
			flags = append(flags, st.Dim("hidden"))
		}
		if w.Maximized {
			flags = append(flags, "max")
		}
		if w.FullScreen {
			flags = append(flags, "fullscreen")
		}
		flagStr := ""
		if len(flags) > 0 {
			flagStr = "  [" + strings.Join(flags, ", ") + "]"
		}
		keyStr := ""
		if w.StateKey != "" {
			keyStr = " " + st.Dim("("+w.StateKey+")")
		}
		rows = append(rows, []string{fmt.Sprintf("#%d", w.ID), w.Title + keyStr, fmt.Sprintf("%dx%d @ (%d,%d)%s", w.Width, w.Height, w.X, w.Y, flagStr)})
	}
	writeColumns(&b, rows)
	return b.String()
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
	b.WriteString(st.Title("i18n & Locale"))
	dir := "LTR"
	if p.RightToLeft {
		dir = "RTL"
	}
	fmt.Fprintf(&b, "  %s  %s", p.Locale, dir)
	if p.DevOverride != "" {
		fmt.Fprintf(&b, "  dev_override=%s", p.DevOverride)
	}
	if p.ChosenLocale != "" {
		fmt.Fprintf(&b, "  chosen=%s", p.ChosenLocale)
	}
	if p.Pseudo {
		fmt.Fprintf(&b, "  %s", st.Accent("[pseudo]"))
	}
	if len(p.SupportedLanguages) > 0 {
		fmt.Fprintf(&b, "\n  %s %s", reportLabel(st, "supported"), strings.Join(p.SupportedLanguages, ", "))
	}
	if len(p.PreferredLanguages) > 0 {
		fmt.Fprintf(&b, "\n  %s %s", reportLabel(st, "preferred"), strings.Join(p.PreferredLanguages, ", "))
	}
	var rows [][]string
	for _, cat := range p.Catalogs {
		rows = append(rows, []string{reportLabel(st, "catalog") + " " + cat.Name, "source=" + cat.Source,
			fmt.Sprintf("messages=%d", cat.Messages), "langs=[" + strings.Join(cat.Languages, ", ") + "]"})
	}
	writeColumns(&b, rows)
	return b.String()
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
		return st.Title(title) + "  " + st.Dim("(empty)")
	}
	var b strings.Builder
	b.WriteString(st.Title(title))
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
				fmt.Fprintf(&b, "%s\n", st.Dim(fmt.Sprintf("[%d]", i)))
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
		b.WriteString(indent + st.Dim(k+":"))
		switch val := m[k].(type) {
		case map[string]any:
			if len(val) == 0 {
				fmt.Fprintln(b, " {}")
			} else {
				b.WriteByte('\n')
				writeKVMap(b, val, st, indent+"  ")
			}
		case []any:
			if len(val) <= 6 && isScalarSlice(val) {
				parts := make([]string, len(val))
				for i, item := range val {
					parts[i] = formatScalar(item, st)
				}
				fmt.Fprintf(b, " [%s]\n", strings.Join(parts, ", "))
			} else {
				fmt.Fprintf(b, " %s\n", st.Dim("("+term.Count(len(val), "item")+")"))
			}
		default:
			fmt.Fprintf(b, " %s\n", formatScalar(val, st))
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
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprint(int64(x))
		}
		return fmt.Sprintf("%.3g", x)
	case string:
		return term.TruncateEnd(x, 80)
	default:
		return fmt.Sprint(x)
	}
}

func formatJankCount(st term.Styler, count uint64) string {
	if count > 0 {
		return st.Accent(fmt.Sprint(count))
	}
	return "0"
}

func colorDuration(st term.Styler, d, warn, danger time.Duration) string {
	txt := term.FormatDuration(d)
	switch {
	case danger > 0 && d >= danger:
		return st.Failure(txt)
	case warn > 0 && d >= warn:
		return st.Accent(txt)
	default:
		return txt
	}
}
