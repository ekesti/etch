package ui

import (
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
)

// NodeID identifies a retained slot inside View's dense 5-table arena (0 is invalid).
type NodeID uint32

// liveNode pairs a retained NodeID with its allocation generation so stale
// handles cannot alias a same-build LIFO recycled node slot.
type liveNode struct {
	id  NodeID
	gen uint32
}

func (n liveNode) valid() bool { return n.id != 0 }

// scopeID identifies an incremental rebuild boundary inside View (0 is invalid; 1 is root).
type scopeID uint32

// NodeKey uniquely identifies a node or resource within its parent scope.
type NodeKey uint64

type nodeKind uint8

const (
	nodeNone nodeKind = iota
	nodeBox
	nodeRow
	nodeCol
	nodeWrap
	nodeGrid
	nodeZStack
	nodeSpacer
	nodeText
	nodeScope
)

const (
	nodeFlagAlive uint32 = 1 << iota
	nodeFlagExplicitPos
	nodeFlagHidden
	nodeFlagExplicitKey
	nodeFlagCollapsed
	nodeFlagFloat
	nodeFlagPortal
	nodeFlagAnchor
	nodeFlagFocusTrap
	nodeFlagDisabled
	nodeFlagTextInput
	nodeFlagAccess
	nodeFlagReusedBuild
	nodeFlagEmitted
	nodeFlagDeferredLayout
	nodeFlagSubtreeDeferred
	nodeFlagDirtySeg
	nodeFlagExiting
	nodeFlagPassThroughSubtree
	nodeFlagHasAux

	// nodeFlagsPersistent lists node header flags owned by node lifetime, layout deferral,
	// or emit scheduling rather than declarative builder calls. Every other flag resets on reuse.
	nodeFlagsPersistent = nodeFlagAlive | nodeFlagExplicitKey | nodeFlagReusedBuild |
		nodeFlagEmitted | nodeFlagDeferredLayout | nodeFlagSubtreeDeferred | nodeFlagDirtySeg |
		nodeFlagHasAux
)

const (
	nodeDirtyBuild uint8 = 1 << iota
	nodeDirtyLayout
	nodeDirtySubtreeLayout
	nodeDirtySubtreeEmit
	nodeDirtyPendingChildren
	nodeDirtyEmitSelf
)

const (
	sparseBorder uint32 = 1 << iota
	sparseShadow
	sparseBrush
	sparseTransform
	sparseColorBind
	sparseFilter
	sparseGrid
	sparseCustom
	sparseDraw
	sparseImage
	sparseSVG
	sparseScroll
	sparseAccess
	sparseAccessProvider
	sparseTestID
	sparseAccessRel
	sparsePortal
	sparseAnchor
	sparseTextInput
	sparseDragSource
	sparseDropTarget
	sparseOnLayout
	sparseZOrderParent
	sparseHoverChannel
	sparseAnim
	sparseSticky
	sparseMaterial
	sparseNativeView
	sparsePaintMask = sparseDraw | sparseImage | sparseSVG | sparseNativeView
)

// Table 1: nodeHeader holds dense tree topology, scope ownership, generation, and flags (0 Go pointers).
type nodeHeader struct {
	Key         NodeKey
	Parent      NodeID
	FirstChild  NodeID
	NextSibling NodeID
	Scope       scopeID
	OwnedScope  scopeID
	Gen         uint32
	TextIdx     uint32
	InteractIdx uint32
	Flags       uint32
	SparseMask  uint32
	ZOrder      int32
	Kind        nodeKind
	Dirty       uint8
	Dir         Dir
	ClipMode    ClipMode
	CornerStyle CornerStyle
	Cursor      input.Cursor
	HitFlags    uint16 // hit.NodeFlags
}

func (n *nodeHeader) isAlive() bool        { return n.Flags&nodeFlagAlive != 0 }
func (n *nodeHeader) layoutKind() nodeKind { return n.Kind }

// Table 2: layoutStyle holds dense layout constraints & grid placement (0 Go pointers).
type layoutStyle struct {
	W, H           Size
	MinW, MaxW     Size
	MinH, MaxH     Size
	Aspect         float32
	Pad            Edge
	PadLogicalMask uint8 // bit 0: PadStart, bit 1: PadEnd
	GapRow, GapCol float32
	Shrink         float32
	HasShrink      bool
	MainAlign      Align
	CrossAlign     Align
	AlignContent   Align
	AlignSelf      Align
	HasAlignSelf   bool
	PosX, PosY     float32
	Inset          Edge
	InsetMask      uint8 // 0=top, 1=right, 2=bottom, 3=left
	GridColStart   int16
	GridRowStart   int16
	GridColSpan    uint16
	GridRowSpan    uint16
	GridFlow       GridAutoFlow
	HasScroll      bool
	HasCustom      bool
	HasOnLayout    bool
}

// Table 3: layoutBox holds dense resolved layout geometry, visible clip bounds, and hit slop (0 Go pointers).
type layoutBox struct {
	Rect               [4]float32 // parent-relative x, y, w, h DIPs
	AbsX, AbsY         float32    // surface-space x, y DIPs
	ContentW, ContentH float32
	Baseline           float32
	Visible            geom.RectF
	HitSlop            [4]float32
	HasHitSlop         bool
}

// Table 4: visualFacet holds dense background, foreground, radii, blend/mask/effect, Anim, and Export metadata.
type visualFacet struct {
	BgRGBA         [4]float32
	FgRGBA         [4]float32
	HasBg, HasFg   bool
	Radii          [4]float32
	Opacity        float32
	HasOpacity     bool
	Blend          BlendMode
	Isolate        bool
	ColorFilter    [4]float32
	HasColorFilter bool
	HasAnim        bool
	CacheMode      CacheMode
	ExportID       uint16
	ExportOnly     bool
	HasExport      bool
	HasShadow      bool
	HasBorder      bool
	HasBrush       bool
	HasTransform   bool
}

// Measure cache bits shared with layout_cache.go.
const (
	memoValid uint8 = 1 << iota
	memoForceW
	memoForceH
	memoHasBaseline
	memoRTL
	memoIndepW
	memoIndepH
	memoFitW
)

type measureCacheSlot struct {
	availW    float32
	availH    float32
	arrAvailW float32
	arrAvailH float32
	outW      float32
	outH      float32
	baseline  float32
	flags     uint8
	arrFlags  uint8
	_         [2]byte
}

// Table 5 sparse entries (allocated only on nodes using these features).
type textNodeState struct {
	str            string
	src            *text.Source
	srcVer         uint64
	style          TextStyle
	opts           TextOpts
	layout         *text.Layout
	doc            *text.DocLayout
	docBands       []docBandCache
	seg            retainedSeg
	segCol         [4]float32
	arrangedW      float32
	hasArrangedW   bool
	docClipped     bool
	spans          []TextSpan
	selectable     bool
	reusedPending  bool
	dirty          bool
	hasSel         bool
	selStart       int
	selEnd         int
	selColor       Color
	docScrollID    NodeID
	docBaseClip    geom.RectF
	docActiveFirst int
	docActiveLast  int
}

type transformNodeState struct {
	tx, ty, sx, sy, rot, ox, oy                 float32
	hasScale, hasRot                            bool
	hasOrigin, hasMat4                          bool
	hasBorderW, hasBorderOp, hasShadowOp        bool
	mat4                                        [16]float32
	chX, chY, chSX, chSY, chRot                 Channel
	chW, chH                                    Channel
	chOpacity                                   Channel
	chRadius, chBorderW, chBorderOp, chShadowOp Channel
}

type colorBindNode struct {
	bg, fg Color
}

type filterNodeState struct {
	filters  []Filter
	backdrop []Filter
}

type gridTracksState struct {
	cols, rows []Track
	autoRow    Track
	autoCol    Track
}

type animNodeSpec struct {
	key           uint64
	flags         rt.AnimFlags
	useTransition bool
	spring        SpringSpec
	transition    rt.AnimTransitionSpec
}

type interactNodeState struct {
	input              Input
	hasInput           bool
	focusNode          FocusNode
	hasFocusNode       bool
	tabIndex           int
	hasTabIndex        bool
	hasInteractive     bool
	interactive        Interactive
	lastInteractiveGen uint32
	onClick            func(*InputEvent)
	onPointerDown      func(*InputEvent)
	onHover            func(bool)
	onKeyDown          func(*InputEvent)
	onFocus            func(bool)
	onBlur             func()
}

func (in *interactNodeState) isEmpty() bool {
	return !in.hasInput && !in.hasFocusNode && !in.hasTabIndex &&
		!in.hasInteractive && in.onClick == nil &&
		in.onPointerDown == nil && in.onHover == nil && in.onKeyDown == nil &&
		in.onFocus == nil && in.onBlur == nil
}

type scrollNodeState struct {
	state             *ScrollState
	opts              ScrollOpts
	chX, chY          rt.ChannelID
	lastEmitScrollX   float32
	lastEmitScrollY   float32
	hasDeferred       bool
	hasClipSkipped    bool
	lastLayoutScrollX float32
	lastLayoutScrollY float32
	lastOverscanX     float32
	lastOverscan      float32
	vpScrollX         float32
	vpScrollY         float32
	hasVPScroll       bool
	lastNotifiedX     float32
	lastNotifiedY     float32
	notifiedOnce      bool
	lastOnLayoutX     float32
	lastOnLayoutY     float32
	onLayoutSynced    bool
	forWindows        []*forWindowState
}

type anchorNodeState struct {
	target *Ref
	opts   AnchorOpts
}

type accessRelNode struct {
	controls     []*Ref
	describedBy  []*Ref
	errorMessage []*Ref
	invalid      bool
}

type scopeSubSlot struct {
	ptr   uintptr
	unsub func(*Root, scopeID)
	used  bool
}

type focusSubEntry struct {
	node   liveNode
	within bool
	global bool
	used   bool
}

type scopeSlot struct {
	alive            bool
	dirty            bool
	forDeferred      bool
	forState         uint8
	unmounting       bool
	readsViewport    bool
	readsScale       bool
	readsActiveDrag  bool
	readsDir         bool
	inheritedDir     Dir
	envScopeIdx      int32 // 1-based index into Root.envScopes (0 = absent)
	vpScopeIdx       int32 // 1-based index into Root.viewportScopes (0 = absent)
	scaleScopeIdx    int32 // 1-based index into Root.scaleScopes (0 = absent)
	readsEnvMask     uint32
	depth            uint16
	gen              uint32
	lastRebuiltFrame uint64
	lastRebuiltIdx   int
	node             NodeID
	parent           scopeID
	key              NodeKey
	fn               func(*Ctx)
	memoRun          memoRunner
	forBox           forRunner
	forBoxFree       []forRunner
	forList          *forList
	forIdx           int32
	forExt           float32
	building         bool
	hasPresenceFrom  bool
	relayoutSigValid bool
	relayoutEmpty    bool
	relayoutFloat    bool
	relayoutEffW     Size
	relayoutEffH     Size
	relayoutBaseline float32
	localCtxDelta    []contextEntry
	ctxReads         []ctxReadSnap
	ctxSubtreeReads  []ctxReadSnap
	extTargets       []extTargetEntry
	unsubs           []scopeSubSlot
	focusSubs        []focusSubEntry
	uses             []useSlot
	useIndex         map[NodeKey]int
	useCursor        int
	motions          []motionSlot
	motionIndex      map[NodeKey]int
	motionCursor     int
	hasDrivenChans   bool
	drivenWake       bool
	drivenCallsite   string
	scratchGen       uint32
	colorScratch     []colorExpr
	floatScratch     []floatExpr
	wakeSlot         *scheduledTimerSlot
	wakeDelay        time.Duration
	hasWakeDelay     bool
	seg              retainedSeg
	segHasBounds     bool
	segInsideClip    bool
	segSkipped       bool
	segAccessOn      bool
	segZ             int32
	segBounds        geom.RectF
}

func (ss *scopeSlot) hasBuilder() bool { return ss.fn != nil || ss.forBox != nil || ss.memoRun != nil }
func (ss *scopeSlot) callBuilder(c *Ctx) {
	if ss.memoRun != nil {
		ss.memoRun.runMemo(c)
		return
	}
	if ss.forBox != nil {
		ss.forBox.runFor(c)
		return
	}
	if ss.fn != nil {
		ss.fn(c)
	}
}

type useSlot struct {
	key     NodeKey
	val     any
	used    bool
	dispose func()
}

type motionSlot struct {
	key         NodeKey
	kind        rt.ChannelKind
	ch          rt.ChannelID
	target      float32
	curVal      float32
	minBound    float32
	maxBound    float32
	used        bool
	snapped     bool
	tweenDur    time.Duration
	tweenDelay  time.Duration
	tweenBezier [4]float32
	tweenReset  uint64
	springSpec  SpringSpec
	transSpec   TransitionSpec
}

// devArenaStats reports 5-table node/scope occupancy and average bytes per node.
type devArenaStats struct {
	LiveNodes     int
	LiveScopes    int
	HotBytes      int
	ColdBytes     int
	TotalBytes    int
	BytesPerNode  float64
	HotNodeSizeOf int
}
