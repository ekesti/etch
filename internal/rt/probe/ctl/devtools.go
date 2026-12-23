package ctl

import "ekesti.dev/etch/internal/rt/probe"

// Canonical DevTools control-plane command names shared by Tier 0 agents (etch ctl)
// and Tier 0.5 GUI (DevToolsView) across standalone Process B and --live Process A.
const (
	CmdCapabilities = "capabilities"
	CmdAudit        = "audit"
	CmdInput        = "input"
	CmdNode         = "node"
	CmdL1           = "l1"
	CmdXray         = "xray"
	CmdPixel        = "pixel"
	CmdJank         = "jank"
	CmdVault        = "vault"
	CmdMount        = "mount"
	CmdTasks        = "tasks"
	CmdCallsites    = "callsites"
	CmdWarnings     = "warnings"
	CmdPerf         = "perf"
	CmdFocus        = "focus"
	CmdDiag         = "diag"
	CmdProbe        = "probe"
	CmdSession      = "session"
	CmdScreenshot   = "screenshot"
	CmdCapture      = "capture"
	CmdChain        = "chain"
	CmdRule         = "rule"
	CmdComplete     = "complete"
)

// MountMode selects how the DevTools workbench is mounted.
type MountMode string

const (
	MountInWindow       MountMode = "in_window"
	MountAttachedPanel  MountMode = "attached_panel"
	MountDetachedWindow MountMode = "detached_window"
)

// MountConfig describes the desired or active DevTools mount placement.
type MountConfig struct {
	Mode   MountMode `json:"mode"`
	Edge   string    `json:"edge,omitempty"`
	Open   bool      `json:"open"`
	Width  int       `json:"width,omitzero"`
	Height int       `json:"height,omitzero"`
}

// Capabilities advertises which DevTools features the connected endpoint supports.
type Capabilities struct {
	LiveHost      bool     `json:"live_host"`
	AttachedPanel bool     `json:"attached_panel"`
	FrameCapture  bool     `json:"frame_capture"`
	ExplainPixel  bool     `json:"explain_pixel"`
	StateVault    bool     `json:"state_vault"`
	Screenshot    bool     `json:"screenshot,omitzero"`
	Chain         bool     `json:"chain,omitzero"`
	Rules         bool     `json:"rules,omitzero"`
	Commands      []string `json:"commands,omitempty"`
}

// DevClient is the minimal transport contract shared by etch ctl (Tier 0 CLI)
// and DevToolsView (Tier 0.5 GUI) across standalone Process B and --live Process A hosts.
type DevClient interface {
	Command(line string) (Response, error)
	DoJSON(line string, dst any) error
	Capabilities() (Capabilities, error)
}

// Rect is a lightweight JSON-serializable DIP rectangle for diagnostic payloads.
type Rect struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
	W float32 `json:"w"`
	H float32 `json:"h"`
}

// LayoutIssue describes a single layout, clipping, or visibility anomaly found by audit-layout.
type LayoutIssue struct {
	Kind         string `json:"kind"`
	NodeID       uint64 `json:"node_id"`
	TestID       string `json:"test_id,omitempty"`
	Label        string `json:"label,omitempty"`
	Detail       string `json:"detail"`
	Bounds       Rect   `json:"bounds"`
	ParentBounds Rect   `json:"parent_bounds,omitzero"`
	Callsite     string `json:"callsite,omitempty"`
}

// DevDiagnostic describes a structured dev-mode warning or pitfall surfaced proactively.
type DevDiagnostic struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	Message    string `json:"message"`
	Hint       string `json:"hint,omitempty"`
	NodeID     uint64 `json:"node_id,omitzero"`
	ScopeID    uint32 `json:"scope_id,omitzero"`
	Callsite   string `json:"callsite,omitempty"`
	Count      uint64 `json:"count"`
	LastSeenNS int64  `json:"last_seen_ns"`
}

// DevWarningsResult is returned by CmdWarnings.
type DevWarningsResult struct {
	Warnings []DevDiagnostic `json:"warnings"`
	Total    uint64          `json:"total"`
}

// PerfSummaryResult extends probe.Summary with active dev-warning counts and
// top warning codes so `etch ctl perf` and `etch ctl summary` surface L2
// performance faults immediately alongside frame/phase telemetry.
type PerfSummaryResult struct {
	probe.Summary
	WarningsCount uint64   `json:"warnings_count"`
	WarningCodes  []string `json:"warning_codes,omitempty"`
	TopWarning    string   `json:"top_warning,omitempty"`
}

// AuditLayoutResult is returned by CmdAuditLayout.
type AuditLayoutResult struct {
	NodeCount int           `json:"node_count"`
	Issues    []LayoutIssue `json:"issues"`
}

// IdleBlocker identifies an active motion track, dirty scope, or animation preventing idle settle.
type IdleBlocker struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Detail string `json:"detail,omitempty"`
}

// AuditIdleResult is returned by CmdAudit idle.
type AuditIdleResult struct {
	Idle              bool          `json:"idle"`
	ActiveChannels    int           `json:"active_channels,omitzero"`
	ActiveInteractiveLeases int           `json:"active_interactive_leases,omitzero"`
	PendingScopes     int           `json:"pending_scopes"`
	ActiveTasks       int           `json:"active_tasks,omitzero"`
	ActiveTimers      int           `json:"active_timers,omitzero"`
	Blockers          []IdleBlocker `json:"blockers,omitempty"`
}

// ScopeMeta describes human-readable identity and source attribution for a UI scope.
type ScopeMeta struct {
	ScopeID  uint32 `json:"scope_id"`
	Label    string `json:"label,omitempty"`
	Callsite string `json:"callsite,omitempty"`
	Trigger  string `json:"trigger,omitempty"`
}

// ScopeAttributionOut enriches probe.ScopeAttribution with optional UI ScopeMeta.
type ScopeAttributionOut struct {
	Seq      uint64                  `json:"Seq"`
	Frame    uint64                  `json:"Frame"`
	ScopeID  uint32                  `json:"ScopeID"`
	Reason   probe.AttributionReason `json:"Reason"`
	Label    string                  `json:"label,omitempty"`
	Callsite string                  `json:"callsite,omitempty"`
	Trigger  string                  `json:"trigger,omitempty"`
}

// FocusStateResult is returned by CmdFocus.
type FocusStateResult struct {
	FocusedNodeID uint64   `json:"focused_node_id,omitzero"`
	RouterFocused uint64   `json:"router_focused,omitzero"`
	TestID        string   `json:"test_id,omitempty"`
	Label         string   `json:"label,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	Role          string   `json:"role,omitempty"`
	TextEditing   bool     `json:"text_editing"`
	IMEActive     bool     `json:"ime_active,omitzero"`
	ModalStack    []uint64 `json:"modal_stack,omitempty"`
	Bounds        *Rect    `json:"bounds,omitempty"`
	ScreenBounds  *Rect    `json:"screen_bounds,omitempty"`
}

// AuditAllResult is returned by CmdAudit all.
type AuditAllResult struct {
	Layout *AuditLayoutResult `json:"layout,omitempty"`
	Idle   *AuditIdleResult   `json:"idle,omitempty"`
	Parity *AuditParityResult `json:"parity,omitempty"`
}

// TaskInfo describes one active or historical scope-bound ui.Task goroutine execution.
type TaskInfo struct {
	ID           uint64  `json:"id"`
	ScopeID      uint32  `json:"scope_id"`
	NodeID       uint64  `json:"node_id,omitzero"`
	TestID       string  `json:"test_id,omitempty"`
	Label        string  `json:"label,omitempty"`
	SlotKey      uint64  `json:"slot_key,omitzero"`
	Key          string  `json:"key"`
	KeyType      string  `json:"key_type,omitempty"`
	Status       string  `json:"status"`
	CancelReason string  `json:"cancel_reason,omitempty"`
	StartedAtNS  int64   `json:"started_at_ns"`
	CanceledAtNS int64   `json:"canceled_at_ns,omitzero"`
	EndedAtNS    int64   `json:"ended_at_ns,omitzero"`
	AgeMS        float64 `json:"age_ms,omitzero"`
	DurationMS   float64 `json:"duration_ms,omitzero"`
	DrainMS      float64 `json:"drain_ms,omitzero"`
	Restarts     uint32  `json:"restarts,omitzero"`
	LeakSuspect  bool    `json:"leak_suspect,omitzero"`
	Callsite     string  `json:"callsite,omitempty"`
}

// TasksResult is returned by CmdTasks with active goroutines, recent lifecycle history, and leak counters.
type TasksResult struct {
	ActiveCount    int        `json:"active_count"`
	CancelingCount int        `json:"canceling_count,omitzero"`
	LeakSuspects   int        `json:"leak_suspects,omitzero"`
	TotalStarted   uint64     `json:"total_started"`
	TotalCompleted uint64     `json:"total_completed"`
	TotalCanceled  uint64     `json:"total_canceled"`
	TotalRestarts  uint64     `json:"total_restarts"`
	Active         []TaskInfo `json:"active,omitempty"`
	History        []TaskInfo `json:"history,omitempty"`
}

// InputEventRecord captures pointer/key dispatch attribution for input log.
type InputEventRecord struct {
	Seq          uint64   `json:"seq"`
	TimestampNS  int64    `json:"ts_ns"`
	Kind         string   `json:"kind"`
	X            float32  `json:"x,omitzero"`
	Y            float32  `json:"y,omitzero"`
	Key          string   `json:"key,omitempty"`
	Outcome      string   `json:"outcome"`
	TargetNodeID uint64   `json:"target_node_id,omitzero"`
	TargetTestID string   `json:"target_test_id,omitempty"`
	HitStack     []uint64 `json:"hit_stack,omitempty"`
	CapturedBy   uint64   `json:"captured_by,omitzero"`
	BlockedBy    string   `json:"blocked_by,omitempty"`
}

// ExplainInputResult is returned by CmdInput log.
type ExplainInputResult struct {
	Events []InputEventRecord `json:"events"`
}

// NodeTargetQuery locates a UI node by NodeID, TestID, Label, or Text.
type NodeTargetQuery struct {
	NodeID uint64 `json:"node_id,omitzero"`
	TestID string `json:"test_id,omitempty"`
	Label  string `json:"label,omitempty"`
	Text   string `json:"text,omitempty"`
}

// NodeTargetMatch describes the resolved node target for input injection or bounds inspection.
type NodeTargetMatch struct {
	NodeID       uint64 `json:"node_id"`
	TestID       string `json:"test_id,omitempty"`
	Label        string `json:"label,omitempty"`
	Text         string `json:"text,omitempty"`
	Bounds       Rect   `json:"bounds"`
	ScreenBounds Rect   `json:"screen_bounds"`
}

// InputActionResult summarizes a synthesized pointer, key, or scroll action via CmdInput.
type InputActionResult struct {
	Action  string  `json:"action"`
	X       float32 `json:"x,omitzero"`
	Y       float32 `json:"y,omitzero"`
	DX      float32 `json:"dx,omitzero"`
	DY      float32 `json:"dy,omitzero"`
	NodeID  uint64  `json:"node_id,omitzero"`
	TestID  string  `json:"test_id,omitempty"`
	Key     string  `json:"key,omitempty"`
	Text    string  `json:"text,omitempty"`
	Events  int     `json:"events"`
	Outcome string  `json:"outcome,omitempty"`
}

// NodeOverridePatch specifies non-destructive live property tweaks applied in dev mode.
type NodeOverridePatch struct {
	NodeID  uint64      `json:"node_id"`
	TestID  string      `json:"test_id,omitempty"`
	Pad     *[4]float32 `json:"pad,omitzero"`
	Gap     *float32    `json:"gap,omitzero"`
	W       *float32    `json:"w,omitzero"`
	H       *float32    `json:"h,omitzero"`
	Radius  *float32    `json:"radius,omitzero"`
	Opacity *float32    `json:"opacity,omitzero"`
	Bg      *string     `json:"bg,omitzero"`
	Hidden  *bool       `json:"hidden,omitzero"`
}

// NodeOverrideResult is returned by CmdNodeOverride along with an exportable Go snippet.
type NodeOverrideResult struct {
	Active    []NodeOverridePatch `json:"active"`
	GoSnippet string              `json:"go_snippet,omitempty"`
}

// HostFrameTiming breaks down Process A compositor, decode, overlay, present, and DevTools timings.
type HostFrameTiming struct {
	FrameSeq            uint64 `json:"frame_seq"`
	HostDecodeNS        int64  `json:"host_decode_ns,omitzero"`
	HostRenderAppNS     int64  `json:"host_render_app_ns,omitzero"`
	HostRenderOverlayNS int64  `json:"host_render_overlay_ns,omitzero"`
	HostPresentNS       int64  `json:"host_present_ns,omitzero"`
	HostDevToolsNS      int64  `json:"host_devtools_ns,omitzero"`
	HostQueueWaitNS     int64  `json:"host_queue_wait_ns,omitzero"`
	HostDraws           uint32 `json:"host_draws,omitzero"`
	HostInstances       uint32 `json:"host_instances,omitzero"`
	DevToolsContended   bool   `json:"devtools_contended,omitzero"`
}

// JankFrameEntry summarizes one captured slow frame for Tier 0 triage and Tier 0.5 replay.
type JankFrameEntry struct {
	Seq           uint64           `json:"seq"`
	Frame         uint64           `json:"frame,omitzero"`
	TimestampNS   int64            `json:"ts_ns"`
	TotalNS       int64            `json:"total_ns"`
	InputNS       int64            `json:"input_ns,omitzero"`
	AnimateNS     int64            `json:"animate_ns,omitzero"`
	BuildNS       int64            `json:"build_ns"`
	LayoutNS      int64            `json:"layout_ns"`
	CompileNS     int64            `json:"compile_ns"`
	RenderNS      int64            `json:"render_ns"`
	AccessNS      int64            `json:"access_ns,omitzero"`
	WakeReason    string           `json:"wake_reason,omitempty"`
	WakeSource    string           `json:"wake_source,omitempty"`
	DirtyMask     []string         `json:"dirty_mask,omitempty"`
	RebuiltScopes uint32           `json:"rebuilt_scopes,omitzero"`
	RootRebuild   bool             `json:"root_rebuild,omitzero"`
	ResidencyTier string           `json:"residency_tier,omitempty"`
	UploadedBytes uint64           `json:"uploaded_bytes,omitzero"`
	DamageRects   uint32           `json:"damage_rects,omitzero"`
	BlurPasses    uint32           `json:"blur_passes,omitzero"`
	FullDamage    bool             `json:"full_damage,omitzero"`
	DirtyScopes   []string         `json:"dirty_scopes,omitempty"`
	ScopeIDs      []uint32         `json:"scope_ids,omitempty"`
	PrimCount     int              `json:"prim_count,omitzero"`
	BatchCount    int              `json:"batch_count,omitzero"`
	CaptureID     uint64           `json:"capture_id,omitzero"`
	GCCycles      uint32           `json:"gc_cycles,omitzero"`
	GCPauseNS     uint64           `json:"gc_pause_ns,omitzero"`
	Host          *HostFrameTiming `json:"host,omitempty"`
	Cause         string           `json:"cause,omitempty"`
}

// JankBundleResult is returned by CmdJankBundle.
type JankBundleResult struct {
	ThresholdMS float64          `json:"threshold_ms"`
	Frames      []JankFrameEntry `json:"frames"`
}

// L1TimerInfo describes a live scheduled timer registered on the Surface.
type L1TimerInfo struct {
	ID         uint64  `json:"id"`
	Name       string  `json:"name,omitempty"`
	RepeatMS   float64 `json:"repeat_ms,omitzero"`
	NextFireMS float64 `json:"next_fire_ms"`
}

// L1SurfaceInfo summarizes Surface viewport, residency, dirty state, and wake attribution.
type L1SurfaceInfo struct {
	Viewport         [2]int        `json:"viewport"`
	DIPViewport      Rect          `json:"dip_viewport"`
	Scale            float32       `json:"scale"`
	Visible          bool          `json:"visible"`
	Focused          bool          `json:"focused"`
	AccessOn         bool          `json:"access_on"`
	AXNodeCount      int           `json:"ax_node_count"`
	AXLastSyncReason string        `json:"ax_last_sync_reason,omitempty"`
	AXLastSyncNS     int64         `json:"ax_last_sync_ns,omitzero"`
	ResidencyTier    string        `json:"residency_tier"`
	ResidencyIdleNS  int64         `json:"residency_idle_ns,omitzero"`
	ResidencyNextNS  int64         `json:"residency_next_ns,omitzero"`
	DirtyBits        []string      `json:"dirty_bits,omitempty"`
	LastWakeReason   string        `json:"last_wake_reason,omitempty"`
	PendingScopes    int           `json:"pending_scopes,omitzero"`
	PendingScopeIDs  []uint32      `json:"pending_scope_ids,omitempty"`
	ActiveTimers     []L1TimerInfo `json:"active_timers,omitempty"`
	FrameSeq         uint64        `json:"frame_seq"`
}

// L1PacerInfo reports per-surface frame pacer metrics.
type L1PacerInfo struct {
	RefreshNS      int64   `json:"refresh_ns"`
	TargetHz       float64 `json:"target_hz"`
	P95NS          int64   `json:"p95_ns"`
	SafetyMarginNS int64   `json:"safety_margin_ns"`
	MotionActive   bool    `json:"motion_active"`
	Uncapped       bool    `json:"uncapped"`
	Frames         uint64  `json:"frames"`
	ColdWakes      uint64  `json:"cold_wakes"`
}

// L1MotionTrack describes a single live L1 animation or scroll track.
type L1MotionTrack struct {
	Kind     string  `json:"kind"`
	Slot     uint32  `json:"slot"`
	Gen      uint16  `json:"gen"`
	Active   bool    `json:"active"`
	Value    float32 `json:"value"`
	Target   float32 `json:"target"`
	Velocity float32 `json:"velocity,omitzero"`
	Dragging bool    `json:"dragging,omitzero"`
	Bouncing bool    `json:"bouncing,omitzero"`
}

// L1HitInfo reports L1 hit index size, router state, pointer coordinates, and recent inputs.
type L1HitInfo struct {
	RegionCount   int                `json:"region_count"`
	Hovered       uint64             `json:"hovered,omitzero"`
	HoveredChain  []uint64           `json:"hovered_chain,omitempty"`
	Pressed       uint64             `json:"pressed,omitzero"`
	Captured      uint64             `json:"captured,omitzero"`
	Focused       uint64             `json:"focused,omitzero"`
	ModalDepth    int                `json:"modal_depth,omitzero"`
	ActiveModalID uint64             `json:"active_modal_id,omitzero"`
	Cursor        string             `json:"cursor,omitempty"`
	HasPointerPos bool               `json:"has_pointer_pos"`
	PointerX      float32            `json:"pointer_x,omitzero"`
	PointerY      float32            `json:"pointer_y,omitzero"`
	RecentInput   []InputEventRecord `json:"recent_input,omitempty"`
}

// L1ScopeAttribution describes one recorded scope rebuild event.
type L1ScopeAttribution struct {
	Seq     uint64 `json:"seq"`
	Frame   uint64 `json:"frame"`
	ScopeID uint32 `json:"scope_id"`
	Reason  string `json:"reason"`
}

// L1ProbeInfo summarizes probe telemetry totals, wake histograms, and recent scope attributions.
type L1ProbeInfo struct {
	Enabled      bool                 `json:"enabled"`
	Mask         uint32               `json:"mask"`
	TotalFrames  uint64               `json:"total_frames"`
	Wakeups      uint64               `json:"wakeups"`
	RootRebuilds uint64               `json:"root_rebuilds"`
	JankCount    uint64               `json:"jank_count"`
	TotalP50NS   int64                `json:"total_p50_ns,omitzero"`
	TotalP95NS   int64                `json:"total_p95_ns,omitzero"`
	TotalMaxNS   int64                `json:"total_max_ns,omitzero"`
	WakeInput    uint64               `json:"wake_input,omitzero"`
	WakeMotion   uint64               `json:"wake_motion,omitzero"`
	WakeDirty    uint64               `json:"wake_dirty,omitzero"`
	WakeEnv      uint64               `json:"wake_env,omitzero"`
	WakeResize   uint64               `json:"wake_resize,omitzero"`
	WakeExplicit uint64               `json:"wake_explicit,omitzero"`
	Attributions []L1ScopeAttribution `json:"attributions,omitempty"`
}

// RenderTelemetry carries the 12 GPUScene, ChannelBank, and RDG metrics.
type RenderTelemetry struct {
	ItemCount         uint32 `json:"item_count"`
	ParamCount        uint32 `json:"param_count"`
	TransformCount    uint32 `json:"transform_count"`
	ClipCount         uint32 `json:"clip_count"`
	GlyphRunCount     uint32 `json:"glyph_run_count"`
	ActiveChannels    uint32 `json:"active_channels"`
	ActiveInteractiveLeases uint32 `json:"active_interactive_leases"`
	BufferAgeHits     uint32 `json:"buffer_age_hits"`
	CullMode          uint8  `json:"cull_mode"`
	MemorylessDepth   uint8  `json:"memoryless_depth"`
	ScratchRTBytes    uint64 `json:"scratch_rt_bytes"`
	SnapshotBuildNS   int64  `json:"snapshot_build_ns"`
}

// RenderTelemetryFromFrame extracts the 12 telemetry fields from a FrameRecord.
func RenderTelemetryFromFrame(f probe.FrameRecord) RenderTelemetry {
	return RenderTelemetry{
		ItemCount:         f.ItemCount,
		ParamCount:        f.ParamCount,
		TransformCount:    f.TransformCount,
		ClipCount:         f.ClipCount,
		GlyphRunCount:     f.GlyphRunCount,
		ActiveChannels:    f.ActiveChannels,
		ActiveInteractiveLeases: f.ActiveInteractiveLeases,
		BufferAgeHits:     f.BufferAgeHits,
		CullMode:          f.CullMode,
		MemorylessDepth:   f.MemorylessDepth,
		ScratchRTBytes:    f.ScratchRTBytes,
		SnapshotBuildNS:   f.SnapshotBuildNS,
	}
}

// SceneStoreStats summarizes L1 SceneStore retained segment & pool telemetry.
type SceneStoreStats struct {
	Segments       int    `json:"segments"`
	OrderLen       int    `json:"order_len"`
	StoreVersion   uint64 `json:"store_version"`
	FullPoolDirty  bool   `json:"full_pool_dirty,omitzero"`
	DirtyItemRange int    `json:"dirty_item_ranges,omitzero"`
}

// RDGPassSummary describes a compiled RDG pass for X-Ray & Scrubber views.
type RDGPassSummary struct {
	Index      int    `json:"index"`
	Kind       string `json:"kind"`
	Blend      string `json:"blend,omitempty"`
	Mask       string `json:"mask,omitempty"`
	SpanStart  uint32 `json:"span_start"`
	SpanCount  uint32 `json:"span_count"`
	TargetW    uint32 `json:"target_w,omitzero"`
	TargetH    uint32 `json:"target_h,omitzero"`
	Memoryless bool   `json:"memoryless,omitzero"`
}

// L1Bundle summarizes live L1 Surface, Pacer, ChannelBank, Hit, Probe, and GPU telemetry.
type L1Bundle struct {
	Surface       L1SurfaceInfo    `json:"surface"`
	Pacer         L1PacerInfo      `json:"pacer"`
	Channels      []L1MotionTrack  `json:"channels,omitempty"`
	Hit           L1HitInfo        `json:"hit"`
	Probe         L1ProbeInfo      `json:"probe"`
	SceneStore    *SceneStoreStats `json:"scene_store,omitempty"`
	DirtyAreaFrac float32          `json:"dirty_area_frac,omitzero"`
	Telemetry     *RenderTelemetry `json:"telemetry,omitempty"`
}

// AtlasKindStats summarizes page counts, area occupancy, and backing bytes of one GPU atlas tier.
type AtlasKindStats struct {
	Kind         string `json:"kind"`
	Pages        int    `json:"pages"`
	ActivePages  int    `json:"active_pages"`
	PinnedPages  int    `json:"pinned_pages"`
	UsedArea     int    `json:"used_area"`
	TotalArea    int    `json:"total_area"`
	BackingBytes int    `json:"backing_bytes"`
}

// AtlasStats aggregates live GPU atlas & decoded image cache memory telemetry.
type AtlasStats struct {
	TotalBytes uint64           `json:"total_bytes"`
	Kinds      []AtlasKindStats `json:"kinds,omitempty"`
	ImageCount int              `json:"image_count,omitzero"`
	ImageBytes uint64           `json:"image_bytes,omitzero"`
}

// XrayBundle summarizes live compositor/RDG/ChannelBank pipeline telemetry for `etch ctl xray`.
type XrayBundle struct {
	Backend      string                `json:"backend,omitempty"`
	Surfaces     int                   `json:"surfaces"`
	CullMode     string                `json:"cull_mode,omitempty"`
	RDGMode      string                `json:"rdg_mode,omitempty"`
	DirtyArea    float32               `json:"dirty_area_frac,omitzero"`
	Passes       []RDGPassSummary      `json:"passes,omitempty"`
	SceneStore   *SceneStoreStats      `json:"scene_store,omitempty"`
	Telemetry    RenderTelemetry       `json:"telemetry"`
	Atlas        *AtlasStats           `json:"atlas,omitempty"`
	Channels     []L1MotionTrack       `json:"channels,omitempty"`
	RecentInputs []InputEventRecord    `json:"recent_inputs,omitempty"`
	RecentScopes []ScopeAttributionOut `json:"recent_scopes,omitempty"`
}

// PixelPrimHit describes one GPUScene primitive covering the queried pixel under CmdPixel.
type PixelPrimHit struct {
	Index     int     `json:"index"`
	Kind      string  `json:"kind"`
	LayerID   uint32  `json:"layer_id,omitzero"`
	NodeID    uint64  `json:"node_id,omitzero"`
	Transform uint16  `json:"transform,omitzero"`
	Bounds    Rect    `json:"bounds"`
	Opacity   float32 `json:"opacity,omitzero"`
}

// ExplainPixelResult is returned by CmdPixel (`etch ctl pixel <x> <y>`).
type ExplainPixelResult struct {
	X           float32        `json:"x"`
	Y           float32        `json:"y"`
	RGBA        [4]uint8       `json:"rgba"`
	Hex         string         `json:"hex"`
	Primitives  []PixelPrimHit `json:"primitives,omitempty"`
	L2HitIDs    []uint64       `json:"l2_hit_ids,omitempty"`
	L2TopTestID string         `json:"l2_top_testid,omitempty"`
	L2TopLabel  string         `json:"l2_top_label,omitempty"`
}

// FrameCaptureSummary summarizes one captured L0 GPUScene + RDGPlan frame for X-Ray and Scrubber.
type FrameCaptureSummary struct {
	CaptureID         uint64  `json:"capture_id"`
	TimestampNS       int64   `json:"timestamp_ns"`
	ClientTimestampNS int64   `json:"client_ts_ns,omitzero"`
	FrameSeq          uint64  `json:"frame_seq"`
	Viewport       [2]int  `json:"viewport"`
	Scale          float32 `json:"scale"`
	ItemCount      int     `json:"item_count"`
	ParamCount     int     `json:"param_count"`
	TransformCount int     `json:"transform_count"`
	ClipCount      int     `json:"clip_count"`
	GlyphCount     int     `json:"glyph_count"`
	LayerOpCount   int     `json:"layer_op_count"`
	SpanCount      int     `json:"span_count"`
	PassCount      int     `json:"pass_count"`
	CullMode       string  `json:"cull_mode,omitempty"`
	RDGMode        string  `json:"rdg_mode,omitempty"`
	DirtyAreaFrac  float32 `json:"dirty_area_frac,omitzero"`
	DamageRects    int     `json:"damage_rects,omitzero"`
	FullDamage     bool    `json:"full_damage,omitzero"`
	ScratchRTBytes uint64  `json:"scratch_rt_bytes,omitzero"`
	EarlyZPrims    int     `json:"early_z_prims,omitzero"`
}

// FrameCaptureSpan summarizes one GPUScene draw span inside a captured frame.
type FrameCaptureSpan struct {
	Index          int    `json:"index"`
	LayerOpIdx     int32  `json:"layer_op_idx"`
	FirstItem      uint32 `json:"first_item"`
	ItemCount      uint32 `json:"item_count"`
	DepthBiasPassA bool   `json:"depth_bias_pass_a,omitzero"`
	Bounds         Rect   `json:"bounds"`
}

// FrameCaptureItem summarizes one GPUScene item inside a captured frame for the Scrubber/Inspector.
type FrameCaptureItem struct {
	Index   int     `json:"index"`
	Kind    string  `json:"kind"`
	Aux     uint16  `json:"aux,omitzero"`
	ClipIdx int32   `json:"clip_idx"`
	XFIdx   uint16  `json:"xf_idx"`
	NodeID  uint64  `json:"node_id,omitzero"`
	Bounds  Rect    `json:"bounds"`
	Opacity float32 `json:"opacity,omitzero"`
}

// FrameCaptureDump carries a full captured L0 frame breakdown for Scrubber and X-Ray views.
type FrameCaptureDump struct {
	Summary FrameCaptureSummary `json:"summary"`
	Spans   []FrameCaptureSpan  `json:"spans,omitempty"`
	Passes  []RDGPassSummary    `json:"passes,omitempty"`
	Items   []FrameCaptureItem  `json:"items,omitempty"`
}

// AuditParityResult is returned by CmdAuditParity to report FramePlan integrity,
// host GPU sync health counters, and offscreen cross-backend pixel parity.
type AuditParityResult struct {
	OK                   bool     `json:"ok"`
	Backend              string   `json:"backend"`
	Viewport             [2]int   `json:"viewport"`
	Scale                float32  `json:"scale"`
	PixelChecked         bool     `json:"pixel_checked"`
	MaxDelta             int      `json:"max_delta"`
	MismatchPixels       int      `json:"mismatch_pixels"`
	TotalPixels          int      `json:"total_pixels"`
	MismatchPct          float64  `json:"mismatch_pct"`
	FirstMismatchXY      [2]int   `json:"first_mismatch_xy,omitzero"`
	GotRGBA              [4]uint8 `json:"got_rgba,omitzero"`
	WantRGBA             [4]uint8 `json:"want_rgba,omitzero"`
	UnrenderedOverwrites uint64   `json:"unrendered_overwrites"`
	DrawableDeferrals    uint64   `json:"drawable_deferrals"`
	RenderErrors         uint64   `json:"render_errors"`
	IntegrityIssues      []string `json:"integrity_issues,omitempty"`
	Note                 string   `json:"note,omitempty"`
}
