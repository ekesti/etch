package devtools

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/internal/devhost/widgets"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/ui"
)

var (
	l1TabRenderer    func(c *ui.Ctx, st *Store)
	perfTabRenderer  func(c *ui.Ctx, st *Store)
	rootViewRenderer func(c *ui.Ctx, st *Store)
)

func RegisterL1Tab(fn func(c *ui.Ctx, st *Store)) { l1TabRenderer = fn }
func RenderL1Tab(c *ui.Ctx, st *Store) {
	if l1TabRenderer != nil {
		l1TabRenderer(c, st)
	}
}
func RegisterPerfTab(fn func(c *ui.Ctx, st *Store)) { perfTabRenderer = fn }
func RenderPerfTab(c *ui.Ctx, st *Store) {
	if perfTabRenderer != nil {
		perfTabRenderer(c, st)
	}
}
func RegisterRootRenderer(fn func(c *ui.Ctx, st *Store)) { rootViewRenderer = fn }
func RenderView(c *ui.Ctx, st *Store) {
	if rootViewRenderer != nil {
		rootViewRenderer(c, st)
	}
}

// TabID identifies the active DevTools workbench section.
type TabID string

const (
	TabElements TabID = "elements"
	TabL1       TabID = "l1"
	TabPerf     TabID = "perf"
	TabControls TabID = "controls"
	TabVault    TabID = "vault"
)

// TreeLens switches the left inspector pane between L2 UI nodes, L1 scopes/segments, and L0 GPUScene spans/items.
type TreeLens string

const (
	LensL2 TreeLens = "l2"
	LensL1 TreeLens = "l1"
	LensL0 TreeLens = "l0"
)

// JumpFocus tracks cross-pane navigation context so destination panes can spotlight
// the linked item and offer a one-click Return Back button.
type JumpFocus struct {
	Tab         TabID
	SubView     string
	TargetKey   string
	SourceLabel string
	BackTab     TabID
	BackSubView string
	Rev         uint64
}

// EnvState mirrors surface environment override status.
type EnvState struct {
	Dark         bool    `json:"dark"`
	ReduceMotion bool    `json:"reduce_motion"`
	RightToLeft  bool    `json:"right_to_left"`
	HighContrast bool    `json:"high_contrast"`
	Scale        float64 `json:"scale"`
	Locale       string  `json:"locale"`
}

// AtlasKindStats describes page count and byte occupancy of a GPU atlas tier.
type AtlasKindStats struct {
	Kind         string `json:"kind"`
	Pages        int    `json:"pages"`
	ActivePages  int    `json:"active_pages"`
	PinnedPages  int    `json:"pinned_pages"`
	UsedArea     int    `json:"used_area"`
	TotalArea    int    `json:"total_area"`
	BackingBytes int    `json:"backing_bytes"`
}

// AtlasSnapshot aggregates live GPU atlas & image cache telemetry.
type AtlasSnapshot struct {
	TotalBytes uint64           `json:"total_bytes"`
	Kinds      []AtlasKindStats `json:"kinds,omitempty"`
	ImageCount int              `json:"image_count,omitzero"`
	ImageBytes uint64           `json:"image_bytes,omitzero"`
}

// TokenSnapshot lists registered runtime DevColor and DevFloat design tokens.
type TokenSnapshot struct {
	Colors []string `json:"colors"`
	Floats []string `json:"floats"`
}

// MotionClockState mirrors L1 motion playback state returned by `ctl motion`.
type MotionClockState struct {
	Paused       bool    `json:"paused"`
	TimeScale    float64 `json:"time_scale"`
	MotionActive bool    `json:"motion_active"`
	TotalTracks  int     `json:"total_tracks"`
	ActiveTracks int     `json:"active_tracks"`
}

const (
	RefreshMaskNone        uint32 = 0
	RefreshMaskTree        uint32 = 1 << 0
	RefreshMaskAuditLayout uint32 = 1 << 1
	RefreshMaskPerf        uint32 = 1 << 2
	RefreshMaskControls    uint32 = 1 << 3
	RefreshMaskVault       uint32 = 1 << 4
	RefreshMaskTab         uint32 = 1 << 5
	RefreshMaskAll         uint32 = 1 << 6
	RefreshMaskL1          uint32 = 1 << 7
	RefreshMaskTasks       uint32 = 1 << 8
)

// Store holds reactive DevTools workbench state decoupled from mount targets
// and communicates strictly via ctl.DevClient.
type Store struct {
	mu     sync.RWMutex
	client ctl.DevClient

	RunAsync func(work func(), onDone func())

	Rev                *ui.State[uint64]
	ActiveTab          *ui.State[TabID]
	ActiveLens         *ui.State[TreeLens]
	SelectedNodeID     *ui.State[uint64]
	HoveredNodeID      *ui.State[uint64]
	SelectedSegmentID  *ui.State[uint64]
	SelectedCaptureIdx *ui.State[int]
	SelectedPerfFrame  *ui.State[int]
	SelectedJankSeq    *ui.State[uint64]
	PerfLive           *ui.State[bool]
	PerfRecording      *ui.State[bool]
	PerfZoomWindow     *ui.State[int]
	PerfPanOffset      *ui.State[int]
	TimelineViewport   *ui.State[widgets.TimelineViewport]
	TimelineTool       *ui.State[widgets.TimelineDragTool]
	TimelineSelection  *ui.State[widgets.TimelineSelection]
	PerfSubView        *ui.State[string]
	JumpFocus          *ui.State[JumpFocus]
	ToastMessage       *ui.State[string]
	PickerActive       *ui.State[bool]
	ShowAuditOverlay   *ui.State[bool]
	CallsitesEnabled   *ui.State[bool]
	PinnedFlexRev      *ui.State[uint64]
	Mount              *ui.State[ctl.MountConfig]
	ScrubMaxItem       *ui.State[int]
	ScrubMaxSpan       *ui.State[int]
	TreeFilter         *ui.State[string]

	OnHoverNodeChange   func(node *ui.DevNodeInfo)
	OnSelectNodeChange  func(node *ui.DevNodeInfo)
	OnPickToggle        func(active bool)
	OnOverlayPinsChange func()
	OnMountRequest      func(cfg ctl.MountConfig)
	OnScrubChange       func(captureID uint64, maxItem, maxSpan int)
	OnCopyText          func(text string)
	OnFlashCtlHint      func(ev CtlActivityEvent)

	Capabilities ctl.Capabilities
	Nodes        []ui.DevNodeInfo
	NodeByID     map[uint64]ui.DevNodeInfo
	NodeChildren map[uint64][]uint64
	RootIDs      []uint64

	AuditLayout       ctl.AuditLayoutResult
	AuditIdle         ctl.AuditIdleResult
	AuditParity       ctl.AuditParityResult
	Overrides         ctl.NodeOverrideResult
	Frames            []probe.FrameRecord
	HostTimings       map[uint64]ctl.HostFrameTiming
	JankBundle        ctl.JankBundleResult
	Captures          []ctl.FrameCaptureSummary
	ActiveCapture     ctl.FrameCaptureSummary
	ActiveDump        ctl.FrameCaptureDump
	PixelExplain      ctl.ExplainPixelResult
	Env               EnvState
	envOverrideActive bool
	Motion            MotionClockState
	OverlayMask       string
	Inputs            ctl.ExplainInputResult
	VaultKeys         []string
	VaultBytes        int
	Atlas             AtlasSnapshot
	L1State           ctl.L1Bundle
	Xray              ctl.XrayBundle
	Tasks             ctl.TasksResult
	Warnings          ctl.DevWarningsResult
	Tokens            TokenSnapshot
	PinnedFlexIDs     map[uint64]struct{}
	CtlHistory        []CtlActivityEvent
	ctlActivitySeq    uint64
	LastError         string
	LastSync          time.Time
}

func NewStore(client ctl.DevClient) *Store {
	return &Store{
		client:             client,
		Rev:                ui.NewState[uint64](0),
		ActiveTab:          ui.NewState(TabElements),
		ActiveLens:         ui.NewState(LensL2),
		SelectedNodeID:     ui.NewState[uint64](0),
		HoveredNodeID:      ui.NewState[uint64](0),
		SelectedSegmentID:  ui.NewState[uint64](0),
		SelectedCaptureIdx: ui.NewState(-1),
		SelectedPerfFrame:  ui.NewState(-1),
		SelectedJankSeq:    ui.NewState[uint64](0),
		PerfLive:           ui.NewState(true),
		PerfRecording:      ui.NewState(true),
		PerfZoomWindow:     ui.NewState(120),
		PerfPanOffset:      ui.NewState(0),
		TimelineViewport:   ui.NewState(widgets.TimelineViewport{Span: 120, FollowLive: true}),
		TimelineTool:       ui.NewState(widgets.TimelineDragPan),
		TimelineSelection:  ui.NewState(widgets.TimelineSelection{}),
		PerfSubView:        ui.NewState("timeline"),
		JumpFocus:          ui.NewState(JumpFocus{}),
		ToastMessage:       ui.NewState(""),
		PickerActive:       ui.NewState(false),
		ShowAuditOverlay:   ui.NewState(false),
		CallsitesEnabled:   ui.NewState(false),
		PinnedFlexRev:      ui.NewState[uint64](0),
		Mount: ui.NewState(ctl.MountConfig{
			Mode:   ctl.MountInWindow,
			Edge:   "bottom",
			Width:  420,
			Height: 280,
		}),
		ScrubMaxItem:  ui.NewState(-1),
		ScrubMaxSpan:  ui.NewState(-1),
		TreeFilter:    ui.NewState(""),
		OverlayMask:   "off",
		NodeByID:      make(map[uint64]ui.DevNodeInfo),
		NodeChildren:  make(map[uint64][]uint64),
		HostTimings:   make(map[uint64]ctl.HostFrameTiming),
		PinnedFlexIDs: make(map[uint64]struct{}),
	}
}

func (s *Store) SetClient(c ctl.DevClient) {
	s.mu.Lock()
	s.client = c
	s.mu.Unlock()
	s.bump()
}

func (s *Store) Client() ctl.DevClient {
	s.mu.RLock()
	c := s.client
	s.mu.RUnlock()
	return c
}

func (s *Store) Dispatch(work func(), onDone func()) {
	if work == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	if s.RunAsync != nil {
		s.RunAsync(work, onDone)
		return
	}
	work()
	if onDone != nil {
		onDone()
	}
}

func (s *Store) bump() {
	if s != nil && s.Rev != nil {
		s.Rev.Set(s.Rev.Peek() + 1)
	}
}

// Bump increments the reactive DevTools store revision. Safe to call on UI thread.
func (s *Store) Bump() { s.bump() }

// ResetForReload clears session-scoped frame/node/capture state when Process B reloads.
func (s *Store) ResetForReload() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.Nodes = nil
	clear(s.NodeByID)
	clear(s.NodeChildren)
	s.RootIDs = nil
	s.Frames = nil
	clear(s.HostTimings)
	s.JankBundle = ctl.JankBundleResult{}
	s.Captures = nil
	s.ActiveCapture = ctl.FrameCaptureSummary{}
	s.ActiveDump = ctl.FrameCaptureDump{}
	s.Capabilities = ctl.Capabilities{}
	s.AuditLayout = ctl.AuditLayoutResult{}
	s.LastError = ""
	s.mu.Unlock()
	if s.SelectedCaptureIdx != nil {
		s.SelectedCaptureIdx.Set(-1)
	}
	if s.SelectedPerfFrame != nil {
		s.SelectedPerfFrame.Set(-1)
	}
	if s.SelectedJankSeq != nil {
		s.SelectedJankSeq.Set(0)
	}
	if s.ScrubMaxItem != nil {
		s.ScrubMaxItem.Set(-1)
	}
	if s.ScrubMaxSpan != nil {
		s.ScrubMaxSpan.Set(-1)
	}
	s.bump()
}

func (s *Store) JumpTo(tab TabID, subView, targetKey, sourceLabel string) {
	if s == nil {
		return
	}
	backTab := TabElements
	if s.ActiveTab != nil {
		backTab = s.ActiveTab.Peek()
	}
	backSub := ""
	if s.PerfSubView != nil {
		backSub = s.PerfSubView.Peek()
	}
	var nextRev uint64
	if s.JumpFocus != nil {
		nextRev = s.JumpFocus.Peek().Rev + 1
		s.JumpFocus.Set(JumpFocus{
			Tab:         tab,
			SubView:     subView,
			TargetKey:   targetKey,
			SourceLabel: sourceLabel,
			BackTab:     backTab,
			BackSubView: backSub,
			Rev:         nextRev,
		})
	}
	if s.ActiveTab != nil {
		s.ActiveTab.Set(tab)
	}
	if tab == TabPerf && subView != "" && s.PerfSubView != nil {
		s.PerfSubView.Set(subView)
	}
	s.bump()
}

func (s *Store) ReturnFromJump() {
	if s == nil || s.JumpFocus == nil {
		return
	}
	jf := s.JumpFocus.Peek()
	if jf.BackTab != "" && s.ActiveTab != nil {
		s.ActiveTab.Set(jf.BackTab)
	}
	if jf.BackSubView != "" && s.PerfSubView != nil {
		s.PerfSubView.Set(jf.BackSubView)
	}
	s.JumpFocus.Set(JumpFocus{})
	s.bump()
}

func (s *Store) IsJumpSpotlight(tab TabID, subView, key string) bool {
	if s == nil || s.JumpFocus == nil {
		return false
	}
	jf := s.JumpFocus.Peek()
	if jf.Tab != tab || jf.TargetKey == "" {
		return false
	}
	if subView != "" && jf.SubView != "" && jf.SubView != subView {
		return false
	}
	return jf.TargetKey == key
}

func (s *Store) ShowToast(msg string) {
	if s == nil || s.ToastMessage == nil {
		return
	}
	s.ToastMessage.Set(msg)
}

func (s *Store) CopyText(text, toast string) {
	if s == nil {
		return
	}
	if s.OnCopyText != nil {
		s.OnCopyText(text)
	}
	if toast != "" {
		s.ShowToast(toast)
	}
}

func (s *Store) GetNode(id uint64) (ui.DevNodeInfo, bool) {
	if s == nil || id == 0 {
		return ui.DevNodeInfo{}, false
	}
	s.mu.RLock()
	n, ok := s.NodeByID[id]
	s.mu.RUnlock()
	return n, ok
}

func (s *Store) SelectNode(id uint64) {
	if s == nil {
		return
	}
	s.SelectedNodeID.Set(id)
	if s.OnSelectNodeChange != nil {
		if id == 0 {
			s.OnSelectNodeChange(nil)
		} else if n, ok := s.GetNode(id); ok {
			s.OnSelectNodeChange(&n)
		}
	}
}

func (s *Store) HoverNode(id uint64) {
	if s == nil {
		return
	}
	if s.HoveredNodeID.Peek() == id {
		return
	}
	s.HoveredNodeID.Set(id)
	if s.OnHoverNodeChange != nil {
		if id == 0 {
			s.OnHoverNodeChange(nil)
		} else if n, ok := s.GetNode(id); ok {
			s.OnHoverNodeChange(&n)
		}
	}
}

func (s *Store) HighlightNode(id uint64) {
	s.SelectNode(id)
	s.Dispatch(func() {
		cli := s.Client()
		if cli == nil {
			return
		}
		if id == 0 {
			_, _ = cli.Command("highlight clear")
		} else {
			_, _ = cli.Command(fmt.Sprintf("highlight %d", id))
		}
	}, nil)
}

func (s *Store) TogglePicker(on bool) {
	if s == nil {
		return
	}
	s.PickerActive.Set(on)
	if s.OnPickToggle != nil {
		s.OnPickToggle(on)
	}
}

func (s *Store) TogglePinFlex(id uint64) {
	if s == nil || id == 0 {
		return
	}
	s.mu.Lock()
	if _, ok := s.PinnedFlexIDs[id]; ok {
		delete(s.PinnedFlexIDs, id)
	} else {
		s.PinnedFlexIDs[id] = struct{}{}
	}
	s.mu.Unlock()
	s.PinnedFlexRev.Set(s.PinnedFlexRev.Peek() + 1)
	if s.OnOverlayPinsChange != nil {
		s.OnOverlayPinsChange()
	}
}

func (s *Store) IsFlexPinned(id uint64) bool {
	if s == nil || id == 0 {
		return false
	}
	s.mu.RLock()
	_, ok := s.PinnedFlexIDs[id]
	s.mu.RUnlock()
	return ok
}

func (s *Store) PinnedFlexNodes() []ui.DevNodeInfo {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.PinnedFlexIDs) == 0 {
		return nil
	}
	out := make([]ui.DevNodeInfo, 0, len(s.PinnedFlexIDs))
	for id := range s.PinnedFlexIDs {
		if n, ok := s.NodeByID[id]; ok {
			out = append(out, n)
		}
	}
	return out
}

func (s *Store) SetTab(tab TabID) {
	if s == nil {
		return
	}
	if s.ActiveTab.Peek() != tab {
		s.ActiveTab.Set(tab)
	}
	_ = s.RefreshForTab(tab)
}

func (s *Store) SetMountMode(cfg ctl.MountConfig) {
	if s == nil {
		return
	}
	if cfg.Mode == ctl.MountAttachedPanel && !s.Capabilities.AttachedPanel {
		cfg.Mode = ctl.MountInWindow
	}
	s.Mount.Set(cfg)
	if s.OnMountRequest != nil {
		s.OnMountRequest(cfg)
	}
}

func FormatNodeShort(n ui.DevNodeInfo) string {
	var b strings.Builder
	b.WriteString(n.Kind)
	if n.TestID != "" {
		b.WriteByte('#')
		b.WriteString(n.TestID)
	} else if n.Label != "" {
		b.WriteByte(' ')
		lbl := n.Label
		if len(lbl) > 22 {
			lbl = lbl[:22] + "…"
		}
		b.WriteString(fmt.Sprintf("%q", lbl))
	} else if n.Text != "" {
		b.WriteByte(' ')
		tx := n.Text
		if len(tx) > 22 {
			tx = tx[:22] + "…"
		}
		b.WriteString(fmt.Sprintf("%q", tx))
	}
	b.WriteString(fmt.Sprintf(" #%d", n.ID))
	return b.String()
}

func (s *Store) NodeChildrenIDs(id uint64) []uint64 {
	if s == nil || id == 0 {
		return nil
	}
	s.mu.RLock()
	ch := append([]uint64(nil), s.NodeChildren[id]...)
	s.mu.RUnlock()
	return ch
}

// NormalizeOverlayMask canonicalizes overlay mode strings (including "", "none" -> "off")
// into the standard wire tokens: "off", "damage", "layout", "hits", "rebuilds", "all".
func NormalizeOverlayMask(mode string) string {
	return probe.ParseOverlayMode(mode).String()
}

// OverlayMaskSnapshot returns the normalized active GPU overlay mode
// ("off", "damage", "layout", "hits", "rebuilds", "all").
func (s *Store) OverlayMaskSnapshot() string {
	if s == nil {
		return "off"
	}
	s.mu.RLock()
	m := s.OverlayMask
	s.mu.RUnlock()
	return NormalizeOverlayMask(m)
}

// NodesSnapshot returns a thread-safe shallow copy of the cached L2 node tree.
func (s *Store) NodesSnapshot() []ui.DevNodeInfo {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := slices.Clone(s.Nodes)
	s.mu.RUnlock()
	return out
}

// RecentScopesSnapshot returns a thread-safe shallow copy of recent L1/L2 scope
// rebuild attributions cached from X-Ray telemetry.
func (s *Store) RecentScopesSnapshot() []ctl.ScopeAttributionOut {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := slices.Clone(s.Xray.RecentScopes)
	s.mu.RUnlock()
	return out
}

func (s *Store) AuditIssuesSnapshot() []ctl.LayoutIssue {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	issues := append([]ctl.LayoutIssue(nil), s.AuditLayout.Issues...)
	s.mu.RUnlock()
	return issues
}

func (s *Store) StatusCounts() (warnings, janks int, overrideActive bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.RLock()
	warnings = max(len(s.Warnings.Warnings), int(s.Warnings.Total))
	if NormalizeOverlayMask(s.OverlayMask) == "off" {
		janks = len(filterJankFrames(s.JankBundle.Frames, s.Frames))
	}
	overrideActive = len(s.Overrides.Active) > 0 || s.envOverrideActive
	s.mu.RUnlock()
	return warnings, janks, overrideActive
}

func (s *Store) FrameCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := len(s.Frames)
	s.mu.RUnlock()
	return n
}

// SetCapabilities updates the cached DevTools host capabilities safely.
func (s *Store) SetCapabilities(caps ctl.Capabilities) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.Capabilities = caps
	s.mu.Unlock()
}

// CapabilitiesSnapshot returns a copy of the cached DevTools capabilities.
func (s *Store) CapabilitiesSnapshot() ctl.Capabilities {
	if s == nil {
		return ctl.Capabilities{}
	}
	s.mu.RLock()
	caps := s.Capabilities
	if len(caps.Commands) > 0 {
		caps.Commands = append([]string(nil), caps.Commands...)
	}
	s.mu.RUnlock()
	return caps
}

// LastErrorSnapshot returns the most recent sync error recorded by s.
func (s *Store) LastErrorSnapshot() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	msg := s.LastError
	s.mu.RUnlock()
	return msg
}
