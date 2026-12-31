package ui

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/sys/input"
)

// DevRoot exposes Etch dev-mode tree inspection, audits, overrides, and diagnostics for ui.Root.
type DevRoot struct {
	v *Root
}

// Dev returns a zero-allocation dev tooling handle for v.
func (v *Root) Dev() DevRoot { return DevRoot{v: v} }

// FocusKey moves keyboard focus to the node matching key (for uitest / dev tooling).
func (dv DevRoot) FocusKey(key NodeKey, opts ...FocusOpts) {
	if dv.v != nil {
		dv.v.focusKey(key, opts...)
	}
}

// DevNodeInfo describes a retained UI node in inspector snapshots, DevTools Workbench, and uitest queries.
type DevNodeInfo struct {
	ID             NodeID              `json:"id"`
	Parent         NodeID              `json:"parent,omitzero"`
	Key            uint64              `json:"key,omitzero"`
	Kind           string              `json:"kind"`
	Bounds         geom.RectF          `json:"bounds"`
	ScreenBounds   geom.RectF          `json:"screen_bounds,omitzero"`
	VisibleRect    geom.RectF          `json:"visible_rect,omitzero"`
	Portal         bool                `json:"portal,omitzero"`
	ScopeID        uint32              `json:"scope_id,omitzero"`
	SegmentID      uint64              `json:"segment_id,omitzero"`
	TransformIdx   uint16              `json:"transform_idx,omitzero"`
	LayerID        uint32              `json:"layer_id,omitzero"`
	Focused        bool                `json:"focused,omitzero"`
	Hovered        bool                `json:"hovered,omitzero"`
	Pressed        bool                `json:"pressed,omitzero"`
	Disabled       bool                `json:"disabled,omitzero"`
	HitTarget      bool                `json:"hit_target,omitzero"`
	PassThrough    bool                `json:"pass_through,omitzero"`
	Visible        bool                `json:"visible"`
	Deferred       bool                `json:"deferred,omitzero"`
	OverrideActive bool                `json:"override_active,omitzero"`
	Text           string              `json:"text,omitempty"`
	TestID         string              `json:"test_id,omitempty"`
	Role           input.AccessRole    `json:"role,omitzero"`
	RoleName       string              `json:"role_name,omitempty"`
	Label          string              `json:"label,omitempty"`
	Value          string              `json:"value,omitempty"`
	States         input.AccessStates  `json:"states,omitzero"`
	Actions        input.AccessActions `json:"actions,omitzero"`
	Pad            [4]float32          `json:"pad,omitzero"`
	Border         [4]float32          `json:"border,omitzero"`
	Gap            float32             `json:"gap,omitzero"`
	FlexDir        string              `json:"flex_dir,omitempty"`
	MainAlign      string              `json:"main_align,omitempty"`
	CrossAlign     string              `json:"cross_align,omitempty"`
	Clip           string              `json:"clip,omitempty"`
	HasBg          bool                `json:"has_bg,omitzero"`
	BgHex          string              `json:"bg_hex,omitempty"`
	Radius         [4]float32          `json:"radius,omitzero"`
	Opacity        float32             `json:"opacity,omitzero"`
	Scrollable     bool                `json:"scrollable,omitzero"`
	ScrollX        float32             `json:"scroll_x,omitzero"`
	ScrollY        float32             `json:"scroll_y,omitzero"`
	ContentW       float32             `json:"content_w,omitzero"`
	ContentH       float32             `json:"content_h,omitzero"`
	ChildCount     int                 `json:"child_count,omitzero"`
	RebuildCount   uint64              `json:"rebuild_count,omitzero"`
	ActiveTasks    int                 `json:"active_tasks,omitzero"`
	Callsite       string              `json:"callsite,omitempty"`
}

type viewDevState struct {
	mu               sync.Mutex
	headlessCtlMu    sync.Mutex
	enabled          atomic.Bool
	ctlAttached      atomic.Bool
	callsitesEnabled atomic.Bool
	hasCallsites     atomic.Bool
	hasScopeData     atomic.Bool
	forceFullRebuild atomic.Bool
	callsites        map[NodeID]string
	scopeTriggers    map[scopeID]string
	scopeRebuildsMap map[scopeID]uint64
	scopeMetaMu      sync.RWMutex
	scopeMeta        map[scopeID]ctl.ScopeMeta
	warnings         []DevWarning
	warnSeen         map[string]struct{}
	capWarnBaseline  [capwarn.CodeCount]uint64
	drivenStreaks    map[scopeID]devDrivenStreak
	rootRebuildTimes [frequentRootRebuildThreshold]time.Duration
	rootRebuildHead  int
	rootRebuildCount int
	lastRootFrameSeq uint64
	scopeRebuilds    atomic.Uint64
	unsubs           []func()

	hasOverrides atomic.Bool
	overrides    map[NodeID]*devNodeOverride

	hasTasks  atomic.Bool
	tasksMu   sync.Mutex
	tasks     map[uint64]*devTaskRecord
	taskOrder []uint64
}

func (v *Root) attachDev() {
	if v == nil {
		return
	}
	v.dev = &viewDevState{}
	for c := range capwarn.CodeCount {
		v.dev.capWarnBaseline[c] = capwarn.Count(c)
	}
	if !v.opts.DisableDevControl {
		unsub := ctl.RegisterWarningsLookup(func() (ctl.DevWarningsResult, bool) {
			if v.detached.Load() || v.dev == nil {
				return ctl.DevWarningsResult{}, false
			}
			return v.Dev().warningsSnapshot(), true
		})
		v.dev.unsubs = append(v.dev.unsubs, unsub)
	}
	v.attachDevControl()
}

func (v *Root) devActive() bool {
	if v == nil || v.dev == nil {
		return false
	}
	return v.dev.enabled.Load() || v.dev.ctlAttached.Load() || ctl.Active() != nil
}

func (v *Root) devEmitItemNodesActive() bool {
	return v.devActive()
}

// Pick returns the topmost alive UI NodeID at surface coordinates (x, y).
func (dv DevRoot) Pick(x, y float32) (NodeID, bool) {
	v := dv.v
	if v == nil || v.surf == nil || v.surf.HitIndex() == nil {
		return 0, false
	}
	var xforms []scene.TransformGPU
	var clips []scene.ClipNode
	if ws := v.surf.WorkScene(); ws != nil {
		xforms, clips = ws.Transforms, ws.Clips
	}
	hits := v.surf.HitIndex().HitTest(float64(x), float64(y), xforms, clips, v.surf.DIPViewport(), nil)
	for i := range hits {
		if id := v.hitTargetNode(hits[i]); id != 0 {
			return id, true
		}
	}
	return 0, false
}

// TreeSnapshot returns a depth-first inspector snapshot of all live UI nodes.
func (dv DevRoot) TreeSnapshot() []DevNodeInfo {
	v := dv.v
	if v == nil || v.detached.Load() || v.rootNode == 0 {
		return nil
	}
	out := make([]DevNodeInfo, 0, min(v.liveNodes, 128))
	v.appendDevTreeDFS(v.rootNode, &out)
	return out
}

func (v *Root) appendDevTreeDFS(id NodeID, out *[]DevNodeInfo) {
	if id == 0 || int(id) >= v.nodeLen() {
		return
	}
	h := v.hdr(id)
	if !h.isAlive() {
		return
	}
	if h.Flags&nodeFlagDeferredLayout != 0 {
		v.realizeDeferredAncestors(id)
		h = v.hdr(id)
	}
	*out = append(*out, v.buildDevNodeInfo(id))
	if prov := v.accessProviders[id]; prov != nil {
		b, _ := v.nodeBoundsAndVisible(id)
		for i, cnt := 0, prov.AccessChildCount(); i < cnt; i++ {
			ch := prov.AccessChild(i)
			cn := ch.Access
			cb := ch.Bounds
			cb.X += b.X
			cb.Y += b.Y
			*out = append(*out, DevNodeInfo{
				ID:       NodeID(virtualAccessID(id, i)),
				Parent:   id,
				Kind:     "Virtual",
				Bounds:   cb,
				Visible:  true,
				Text:     cn.Label,
				TestID:   cn.TestID,
				Role:     cn.Role,
				RoleName: accessRoleName(cn.Role),
				Label:    cn.Label,
				Value:    cn.Value,
				States:   cn.States,
				Actions:  cn.Actions,
			})
		}
	}
	for ch := h.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		v.appendDevTreeDFS(ch, out)
	}
}

func (v *Root) buildDevNodeInfo(id NodeID) DevNodeInfo {
	h := v.hdr(id)
	st := v.sty(id)
	vis := v.vis(id)
	box := v.box(id)
	b, _ := v.nodeBoundsAndVisible(id)
	b = v.resolveDevNodeBounds(id, b)
	visRect := v.resolveDevNodeVisibleRect(id, b)

	var txt string
	var segID uint64
	if tx := v.nodeText(id); tx != nil {
		txt = tx.str
		if txt == "" && tx.src != nil {
			txt = tx.src.String()
		}
		segID = uint64(tx.seg.segID)
	}
	if h.OwnedScope != 0 && int(h.OwnedScope) < len(v.scopes) {
		if sid := v.scopes[h.OwnedScope].seg.segID; sid != 0 {
			segID = uint64(sid)
		}
	}

	var bgHex string
	if vis.HasBg {
		c := vis.BgRGBA
		r8 := uint8(min(max(c[0]/max(c[3], 1e-4)*255+0.5, 0), 255))
		g8 := uint8(min(max(c[1]/max(c[3], 1e-4)*255+0.5, 0), 255))
		b8 := uint8(min(max(c[2]/max(c[3], 1e-4)*255+0.5, 0), 255))
		a8 := uint8(min(max(c[3]*255+0.5, 0), 255))
		bgHex = fmt.Sprintf("#%02X%02X%02X%02X", r8, g8, b8, a8)
	}

	testID := v.testIDs[id]
	var role input.AccessRole
	var label, val string
	var states input.AccessStates
	var actions input.AccessActions
	if a, ok := v.accesses[id]; ok {
		role, label, val, states, actions = a.Role, a.Label, a.Value, a.States, a.Actions
		if testID == "" {
			testID = a.TestID
		}
	}
	if label == "" && txt != "" {
		label = txt
	}
	if an, ok := v.buildAccessNode(id, b); ok {
		role, label, val, states, actions = an.Role, an.Label, an.Value, an.States, an.Actions
		if testID == "" {
			testID = an.TestID
		}
	}

	var borderArr [4]float32
	if vis.HasBorder {
		if brd, ok := v.borders[id]; ok && brd.active() {
			if brd.Width > 0 {
				borderArr = [4]float32{brd.Width, brd.Width, brd.Width, brd.Width}
			} else {
				borderArr = brd.Sides
			}
		}
	}
	var sx, sy float32
	if st.HasScroll {
		sx, sy = v.nodeScrollOffset(id)
	}
	var flexDir string
	var gap float32
	switch h.layoutKind() {
	case nodeRow:
		flexDir = "row"
		gap = st.GapCol
	case nodeCol:
		flexDir = "col"
		gap = st.GapRow
	case nodeWrap:
		flexDir = "wrap"
		gap = st.GapCol
	case nodeGrid:
		flexDir = "grid"
		gap = st.GapRow
	}
	var childCount int
	for ch := h.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
		childCount++
	}
	var hovered, pressed bool
	if v.surf != nil && v.surf.Router() != nil {
		hovered = v.surf.Router().Hovered() == uint64(id)
		pressed = v.surf.Router().Pressed() == uint64(id)
	}
	var rebCnt uint64
	var callsite string
	var actTasks int
	var ovActive bool
	if v.dev != nil {
		v.dev.mu.Lock()
		if h.OwnedScope != 0 {
			rebCnt = v.dev.scopeRebuildsMap[h.OwnedScope]
		}
		if v.dev.hasCallsites.Load() {
			callsite = v.dev.callsites[id]
		}
		if v.dev.overrides != nil {
			if ov := v.dev.overrides[id]; ov != nil && ov.node == v.liveHandle(id) {
				ovActive = true
			}
		}
		v.dev.mu.Unlock()
		if h.OwnedScope != 0 {
			actTasks = v.activeTaskCountForScope(h.OwnedScope)
		}
	}
	visible := h.Flags&(nodeFlagHidden|nodeFlagCollapsed) == 0 && b.W > 0 && b.H > 0
	passThrough := h.HitFlags&uint16(hit.FlagPassThrough) != 0 || v.hasPassThroughSubtreeAncestor(id)
	in := v.nodeInteractIf(id)
	const activeHitMask = uint16(hit.FlagHoverable|hit.FlagPressable|hit.FlagFocusable|
		hit.FlagCapturable|hit.FlagDraggable|hit.FlagOpaque|hit.FlagScrollable|
		hit.FlagPreserveFocus|hit.FlagDropTarget|hit.FlagScrollHandler|hit.FlagDragWindow) |
		hitFlagOutsidePress
	hitTarget := visible && !passThrough && !v.hasExitingAncestor(id) &&
		(st.HasScroll || h.Cursor != 0 || h.HitFlags&activeHitMask != 0 || (in != nil && !in.isEmpty()))
	scopeIDVal := h.Scope
	if h.OwnedScope != 0 {
		scopeIDVal = h.OwnedScope
	}
	opacity := vis.Opacity
	if !vis.HasOpacity {
		opacity = 1
	}

	return DevNodeInfo{
		ID:             id,
		Parent:         h.Parent,
		Key:            uint64(h.Key),
		Kind:           h.layoutKind().String(),
		Bounds:         b,
		ScreenBounds:   b,
		VisibleRect:    visRect,
		Portal:         h.Flags&nodeFlagPortal != 0,
		ScopeID:        uint32(scopeIDVal),
		SegmentID:      segID,
		Focused:        v.focusedID() == id,
		Hovered:        hovered,
		Pressed:        pressed,
		Disabled:       v.isNodeDisabled(id),
		HitTarget:      hitTarget,
		PassThrough:    passThrough,
		Visible:        visible,
		Deferred:       h.Flags&nodeFlagDeferredLayout != 0,
		OverrideActive: ovActive,
		Text:           txt,
		TestID:         testID,
		Role:           role,
		RoleName:       accessRoleName(role),
		Label:          label,
		Value:          val,
		States:         states,
		Actions:        actions,
		Pad:            [4]float32{st.Pad.Top, st.Pad.Right, st.Pad.Bottom, st.Pad.Left},
		Border:         borderArr,
		Gap:            gap,
		FlexDir:        flexDir,
		MainAlign:      alignName(st.MainAlign),
		CrossAlign:     alignName(st.CrossAlign),
		Clip:           clipModeName(h.ClipMode),
		HasBg:          vis.HasBg,
		BgHex:          bgHex,
		Radius:         vis.Radii,
		Opacity:        opacity,
		Scrollable:     h.SparseMask&sparseScroll != 0,
		ScrollX:        sx,
		ScrollY:        sy,
		ContentW:       box.ContentW,
		ContentH:       box.ContentH,
		ChildCount:     childCount,
		RebuildCount:   rebCnt,
		ActiveTasks:    actTasks,
		Callsite:       callsite,
	}
}

var alignNames = [...]string{
	AlignStart:        "start",
	AlignCenter:       "center",
	AlignEnd:          "end",
	AlignStretch:      "stretch",
	AlignBaseline:     "baseline",
	AlignSpaceBetween: "between",
	AlignSpaceAround:  "around",
	AlignSpaceEvenly:  "evenly",
}

func alignName(a Align) string {
	if int(a) < len(alignNames) {
		return alignNames[a]
	}
	return ""
}

var clipModeNames = [...]string{
	ClipRect:    "rect",
	ClipRounded: "rounded",
}

func clipModeName(m ClipMode) string {
	if int(m) < len(clipModeNames) {
		return clipModeNames[m]
	}
	return ""
}

var accessRoleNames = [...]string{
	input.RoleGroup:       "group",
	input.RoleText:        "text",
	input.RoleButton:      "button",
	input.RoleLink:        "link",
	input.RoleCheckBox:    "checkbox",
	input.RoleRadio:       "radio",
	input.RoleSwitch:      "switch",
	input.RoleSlider:      "slider",
	input.RoleProgress:    "progress",
	input.RoleTextField:   "textfield",
	input.RoleImage:       "image",
	input.RoleList:        "list",
	input.RoleScroll:      "scrollarea",
	input.RoleDialog:      "dialog",
	input.RolePopup:       "popup",
	input.RoleTooltip:     "tooltip",
	input.RolePopUpButton: "popupbutton",
	input.RoleTabList:     "tablist",
	input.RoleTab:         "tab",
}

func accessRoleName(r input.AccessRole) string {
	if int(r) < len(accessRoleNames) && accessRoleNames[r] != "" {
		return accessRoleNames[r]
	}
	return fmt.Sprintf("role(%d)", uint8(r))
}

func (k nodeKind) String() string {
	switch k {
	case nodeBox:
		return "Box"
	case nodeRow:
		return "Row"
	case nodeCol:
		return "Col"
	case nodeWrap:
		return "Wrap"
	case nodeGrid:
		return "Grid"
	case nodeZStack:
		return "ZStack"
	case nodeSpacer:
		return "Spacer"
	case nodeText:
		return "Text"
	case nodeScope:
		return "Scope"
	default:
		return "None"
	}
}
