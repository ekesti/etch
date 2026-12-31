package ui

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	igpu "ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/sys/transfer"
)

// RootOpts configures an L2 retained ui.Root.
type RootOpts struct {
	ReducedMotion     *bool
	RespectTextScale  *bool
	CornerStyle       CornerStyle // default CornerStyle for nodes with CornerAuto (defaults to CornerContinuous)
	Context           context.Context
	DisableTasks      bool
	DisableDevControl bool
}

// Root hosts a retained UI tree and renders frames into its attached surface.
type Root struct {
	surf    *rt.Surface
	enc     *rt.Encoder
	textSys *text.System
	rootFn  func(*Ctx)
	opts    RootOpts
	ctx     Ctx

	// Tables 1–4: 256-slot paged parallel slabs (index 0 = sentinel).
	headers pagedTable[nodeHeader]
	styles  pagedTable[layoutStyle]
	boxes   pagedTable[layoutBox]
	visuals pagedTable[visualFacet]
	caches  pagedTable[measureCacheSlot]
	// Table 5: 256-slot paged free-list pools for text/interact + sparse feature maps.
	textPool                                                                                                                           pagedTable[textNodeState]
	textFree                                                                                                                           []uint32
	interactPool                                                                                                                       pagedTable[interactNodeState]
	interactFree                                                                                                                       []uint32
	borderPool                                                                                                                         pagedTable[Border]
	borderFree                                                                                                                         []*Border
	borders                                                                                                                            map[NodeID]*Border
	outsetBorders                                                                                                                      map[NodeID]struct{}
	shadows                                                                                                                            map[NodeID][]Shadow
	brushes                                                                                                                            map[NodeID]Brush
	transforms                                                                                                                         map[NodeID]*transformNodeState
	colorBinds                                                                                                                         map[NodeID]colorBindNode
	hoverChannels                                                                                                                      map[NodeID]hoverChannelBind
	filters                                                                                                                            map[NodeID]filterNodeState
	grids                                                                                                                              map[NodeID]gridTracksState
	customs                                                                                                                            map[NodeID]CustomLayout
	draws                                                                                                                              map[NodeID]*drawNodeState
	drawCanvas                                                                                                                         *Canvas
	images                                                                                                                             map[NodeID]*imageNodeState
	svgs                                                                                                                               map[NodeID]*svgNodeState
	scrolls                                                                                                                            map[NodeID]*scrollNodeState
	stickies                                                                                                                           map[NodeID]StickyOpts
	stickyAncestors                                                                                                                    map[NodeID]struct{}
	floatParents                                                                                                                       map[NodeID]struct{}
	cullExemptAncestors                                                                                                                map[NodeID]struct{}
	accessEmittedGen                                                                                                                   map[NodeID]uint32
	accesses                                                                                                                           map[NodeID]Access
	accessProviders                                                                                                                    map[NodeID]AccessProvider
	testIDs                                                                                                                            map[NodeID]string
	accessRels                                                                                                                         map[NodeID]accessRelNode
	portals                                                                                                                            map[NodeID]PortalOpts
	anchors                                                                                                                            map[NodeID]anchorNodeState
	textInputs                                                                                                                         map[NodeID]TextInputOpts
	dragSources                                                                                                                        map[NodeID]DragSource
	dropTargets                                                                                                                        map[NodeID]DropTarget
	onLayouts                                                                                                                          map[NodeID]func(geom.RectF, geom.RectF)
	anims                                                                                                                              map[NodeID]animNodeSpec
	materials                                                                                                                          map[NodeID]Material
	nativeViews                                                                                                                        map[NodeID]*nativeViewNodeState
	rootNode                                                                                                                           NodeID
	builtOnce, detached, needsBuild, needsLayout, needsEmit, hasNextFrame, hasPendingDraws, hasPosts, hasDeferredScroll                atomic.Bool
	uiThreadGID                                                                                                                        atomic.Uint64
	inScopeBuild, inRebuildFrame, nonScopeLayoutDirty, hasFocusTraps, viewportResized, focusVisible, windowFocused, clockSynced        bool
	replayingExt, deferringExtReplay                                                                                                   bool
	extDeferDirtyDepth                                                                                                                 int
	hoverChainDirty, hasPointerPos, suppressNextTextInput, hasSuppressTextInputAt, imeActive, hitOrderDirty, lastShortcutCaptureActive bool
	suppressNextTextInputAt                                                                                                            time.Duration
	hasLastTextInput, inFrameClock, nextFrameRoot, hasEmittedOnce, lastEmitAccess, lastEmitOpaque, curFrameOpaque, pendingFullDamage   bool
	orderEmitDirty, nonLeafEmitDirty, deferClipActive, hasLastFit, hadInputSinceBuild, curBuildHadInputOrResize                        bool
	portalStackDirty, portalStackSynced, hasSyncedUIFont                                                                               bool
	scopes                                                                                                                             []scopeSlot
	freeScopes, asyncDirtyScopes, dirtyScopes, rebuiltScopes, scopeRunBuf, viewportScopes, scaleScopes, envScopes, nextFrameScopes     []scopeID
	asyncDirtySet                                                                                                                      map[scopeID]struct{}
	freeNodes, onLayoutNodes, customChildScratch, onLayoutScratch, hoverChain                                                          []NodeID
	pressedChain                                                                                                                       []liveNode
	shortcutCaptureNodes, focusTrapNodes, layoutHoverNodes, dropTargetNodes, dirtySegNodes                                             []NodeID
	liveNodes, liveScopes, layoutScratchHint, shortcutCapCount, layoutHoverCount, pointerZoomCount, eventDepth, activeTaskCount        int
	portalStackLastMapLen                                                                                                              int
	dirtyMu, timersMu, nextFrameMu, drivenMu, taskMu, postMu, shaderAssetsMu                                                           sync.Mutex
	shaderAssets                                                                                                                       map[shaderAssetKey]igpu.MaterialHandle
	nowNS, activeTasks, lastFrameNS                                                                                                    atomic.Int64
	buildDepth                                                                                                                         atomic.Int32
	seenKeyPool                                                                                                                        []map[NodeKey]NodeID
	layoutChildScratch                                                                                                                 []layoutChildItem
	layoutLineScratch                                                                                                                  []wrapLineItem
	gridTrackScratch                                                                                                                   []gridTrackState
	gridItemScratch                                                                                                                    []gridItemState
	gridOccScratch                                                                                                                     []uint64
	glyphInputScratch                                                                                                                  []scene.GlyphPosInput
	lastResizeVP, lastEmitVP                                                                                                           geom.RectF
	lastResizeScale, lastTextScale, lastPointerX, lastPointerY, downPointerX, downPointerY, lastEmitScale                              float32
	deferWinTop, deferWinBot, deferWinLeft, deferWinRight                                                                              float32
	baseTime                                                                                                                           time.Time
	hostClockOffset                                                                                                                    time.Duration
	frameSeq, snapGen, onLayoutGen, dragSeq, timerGen, wakeResetSeq, taskNextID, lastSentCurveVer, lastAtlasRepackEpoch                uint64
	portalStackSyncSeq, portalStackSyncs                                                                                               uint64
	lastSentCurveCompact                                                                                                               uint64
	lastSentCurveLens                                                                                                                  [4]int
	childScopeCounter                                                                                                                  uint64
	layoutGen, portalSeq, svgEmitCount                                                                                                 uint32
	intrCacheGen                                                                                                                       uint32
	intrCache                                                                                                                          map[intrCacheKey][2]float32
	focused, imeNode, osDropTarget                                                                                                     liveNode
	deferScrollNode                                                                                                                    NodeID
	focus                                                                                                                              focusOrderIndex
	focusReaders                                                                                                                       map[NodeID][]scopeID
	focusWithinReaders                                                                                                                 map[NodeID][]scopeID
	globalFocusReaders                                                                                                                 []scopeID
	trapStack                                                                                                                          []focusTrapEntry
	portalStack                                                                                                                        []portalEntry
	pendingFocus                                                                                                                       pendingFocusReq
	pendingScrolls                                                                                                                     []pendingScrollIntoReq
	imeComp                                                                                                                            input.InputComposition
	lastTextInput                                                                                                                      input.TextInputState
	outsidePress                                                                                                                       map[NodeID]func(*InputEvent)
	shortcuts                                                                                                                          []*shortcutEntry
	dragChX, dragChY                                                                                                                   rt.ChannelID
	zOrderParents                                                                                                                      map[NodeID]uint32
	inputAuxState                                                                                                                      viewInputAux
	dispatchL2Out                                                                                                                      input.EventOutcome
	dispatchHasL2Out                                                                                                                   bool
	lastDropFormats                                                                                                                    []transfer.Format
	eventScratch                                                                                                                       []InputEvent
	pendingDrag                                                                                                                        pendingDragReq
	activeDrag                                                                                                                         activeDragSession
	imeClient                                                                                                                          *viewTextInputClient
	settleScopes                                                                                                                       map[rt.ChannelID]settleScopeEntry
	settleCallbacks                                                                                                                    map[rt.ChannelID][]*settleObserver
	pendingSettles, pendingSettlesScratch                                                                                              []*settleObserver
	pendingSettleArms                                                                                                                  []rt.ChannelID
	floatChanExprs                                                                                                                     []floatExpr
	colorExprs                                                                                                                         []colorExprSlot
	colorExprMap                                                                                                                       map[colorExprKey]uint32
	colorExprFree                                                                                                                      []uint32
	colorExprNextSweep                                                                                                                 int
	timerHeap                                                                                                                          []*scheduledTimerSlot
	osTimer                                                                                                                            *time.Timer
	drivenChans                                                                                                                        []drivenChanEntry
	pendingDraws, flushDrawsScratch                                                                                                    []pendingDraw
	taskCtx                                                                                                                            context.Context
	taskCancel                                                                                                                         context.CancelFunc
	taskActiveRecs                                                                                                                     map[uint64]*devTaskRecord
	taskIdleCh                                                                                                                         chan struct{}
	postQueue                                                                                                                          []func()
	onLayoutMemos                                                                                                                      map[NodeID]onLayoutMemo
	extAttaches                                                                                                                        map[NodeID]*extNodeAttach
	presenceBases                                                                                                                      map[NodeID]presenceBaseState
	svgCurveTbl                                                                                                                        *scene.CurveTable
	devParamUnsub                                                                                                                      func()
	dev                                                                                                                                *viewDevState
	lastEmitClear                                                                                                                      [4]float32
	lastUIFont                                                                                                                         string
	lastFontRendering                                                                                                                  input.FontRendering
	glyphPathCache                                                                                                                     map[glyphPathKey][]text.PathSeg
	glyphCurveCmds                                                                                                                     []svg.PathCmd
	selRectScratch                                                                                                                     []text.Rect
	textDefaultFgSlots                                                                                                                 []uint32
	docInlineScratch                                                                                                                   []docEmitLine
	pendingEmitDamage                                                                                                                  []geom.RectF
	nextSegID                                                                                                                          rt.SegmentID
	chromeSegIDs, deletedSegIDs                                                                                                        []rt.SegmentID
	lastFitW, lastFitH                                                                                                                 float64
	dispatchScope                                                                                                                      scopeID
}

type glyphPathKey struct {
	font *text.Font
	id   uint32
}

type drivenChanEntry struct {
	ch              rt.ChannelID
	scope           scopeID
	lastVal         float32
	wasActive       bool
	used            bool
	callsiteChecked bool
	callsite        string
}

// Ctx is passed synchronously during UI scope execution.
type Ctx struct {
	v                *Root
	curScope         scopeID
	curParent        NodeID
	forceRebuild     bool
	buildFrames      []buildFrame
	oldSibScratch    []NodeID
	stashSibScratch  []NodeID
	reusedChecks     []reusedVisCheck
	keyCachePool     []map[NodeKey]int
	ctxStack         []contextEntry
	curScopeCtxBase  int
	scratchGen       uint32
	colorScratch     []colorExpr
	floatScratch     []floatExpr
	pendingFocusRefs []pendingFocusRefSub
	envDisabled      bool
	hasEnvTextStyle  bool
	envTextStyle     TextStyle
	hasEnvFg         bool
	envFg            Color
}

// New constructs a retained View driven by root with optional ViewOptions.
func New(root func(*Ctx), opts ...RootOpts) *Root {
	var o RootOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	return newView(nil, root, o)
}

func newView(surf *rt.Surface, root func(*Ctx), opts RootOpts) *Root {
	if surf == nil {
		surf = rt.NewSurface(nil, 800, 600, 1)
	}
	v, _ := bindSurface(root, opts, func() (*rt.Surface, error) { return surf, nil }, nil)
	return v
}

// newHeadlessView constructs a View bound to a headless GPU/software renderer.
func newHeadlessView(r igpu.Renderer, w, h, scale float32, root func(*Ctx), opts RootOpts) *Root {
	return newView(rt.NewSurface(r, w, h, scale), root, opts)
}

func bindSurface(root func(*Ctx), opts RootOpts, makeSurf func() (*rt.Surface, error), sharedText *text.System) (*Root, error) {
	surf, err := makeSurf()
	if err != nil {
		return nil, err
	}
	if surf == nil {
		surf = rt.NewSurface(nil, 800, 600, 1)
	}
	if sharedText == nil {
		sharedText = text.New()
	}
	wrappedRoot := root
	if root != nil {
		wrappedRoot = func(c *Ctx) {
			root(c)
			c.v.renderDragPreviewPortal(c)
		}
	}
	v := &Root{
		surf: surf, enc: rt.NewEncoder(), textSys: sharedText, rootFn: wrappedRoot, opts: opts,
		baseTime: input.FrameEpoch, scopes: make([]scopeSlot, 2, 16), lastTextScale: 1, windowFocused: true,
	}
	v.headers.ensure(1)
	v.styles.ensure(1)
	v.boxes.ensure(1)
	v.visuals.ensure(1)
	v.caches.ensure(1)
	v.recordUIThread()
	v.ctx.v, v.lastTextScale = v, v.textScale()
	if r := v.surf.Router(); r != nil {
		r.SetPolicy(hit.RouterPolicy{NoAutoFocusClear: true, NoAutoFocusSet: true})
		r.SetModalExempt(func(raw uint64) bool {
			return v.isInModalExemptPortalNoSync(v.resolveLiveNode(raw, 0))
		})
	}
	v.surf.SetContentHooks(v.onAttach, v.onEnvChanged, v.dispatchEvent, v.Detach)
	v.surf.SetFitHook(v.fitContentFrame)
	v.surf.SetChangedHook(v.onHostChanged)
	v.surf.SetEventSink(v.onSurfaceEvent)
	v.surf.SetViewportNeedSink(v.onViewportNeed)
	v.needsBuild.Store(true)
	v.needsLayout.Store(true)
	v.devParamUnsub = ctl.OnDevParamChange(func() {
		v.Post(func() {
			if v.detached.Load() {
				return
			}
			for i := 1; i < len(v.scopes); i++ {
				if v.scopes[i].alive {
					v.markScopeDirtyFlag(scopeID(i))
				}
			}
			v.markBuildDirty()
		})
	})
	v.attachDev()
	return v, nil
}
func (v *Root) Content() etch.Content {
	if v == nil || v.surf == nil {
		return etch.Content{}
	}
	if ct, ok := v.surf.MakeContent().(etch.Content); ok {
		return ct
	}
	return etch.Content{}
}
func (v *Root) WindowFocused() bool { return v != nil && v.windowFocused }
func (c *Ctx) WindowFocused() bool  { return c != nil && c.v.WindowFocused() }
func (v *Root) advanceClock(now time.Duration) time.Duration {
	for ns := now.Nanoseconds(); ; {
		if cur := v.nowNS.Load(); ns <= cur {
			return time.Duration(cur)
		} else if v.nowNS.CompareAndSwap(cur, ns) {
			return now
		}
	}
}
func (v *Root) Now() time.Duration {
	if v == nil {
		return 0
	}
	cur := time.Duration(v.nowNS.Load())
	if v.inFrameClock || (v.surf != nil && !v.surf.HasConn()) {
		return cur
	}
	if wall := time.Since(v.baseTime); wall > cur {
		return wall
	}
	return cur
}
func (c *Ctx) Now() time.Duration {
	if c == nil {
		return 0
	}
	return c.v.Now()
}

func (v *Root) RequestFrame() {
	if v == nil || v.detached.Load() {
		return
	}
	v.nextFrameMu.Lock()
	v.nextFrameRoot = true
	v.hasNextFrame.Store(true)
	v.nextFrameMu.Unlock()
	v.wakeSurface()
}
func (c *Ctx) RequestFrame() {
	if c == nil || c.v == nil || c.v.detached.Load() {
		return
	}
	if c.curScope == 0 {
		c.v.RequestFrame()
		return
	}
	v := c.v
	v.nextFrameMu.Lock()
	if !slices.Contains(v.nextFrameScopes, c.curScope) {
		v.nextFrameScopes = append(v.nextFrameScopes, c.curScope)
	}
	v.hasNextFrame.Store(true)
	v.nextFrameMu.Unlock()
	v.wakeSurface()
}
func (v *Root) registerDrivenChan(ch rt.ChannelID, sc scopeID, curVal float32, active bool) {
	if v == nil || !ch.Valid() || sc == 0 {
		return
	}
	if int(sc) < len(v.scopes) {
		v.scopes[sc].hasDrivenChans = true
	}
	v.drivenMu.Lock()
	for i := range v.drivenChans {
		if v.drivenChans[i].ch == ch && v.drivenChans[i].scope == sc {
			e := &v.drivenChans[i]
			e.lastVal = curVal
			e.wasActive = active
			e.used = true
			needCallsite := !e.callsiteChecked && v.devActive()
			v.drivenMu.Unlock()
			if needCallsite {
				loc := captureCallerLoc(3)
				v.drivenMu.Lock()
				for j := range v.drivenChans {
					if v.drivenChans[j].ch == ch && v.drivenChans[j].scope == sc {
						v.drivenChans[j].callsiteChecked = true
						if v.drivenChans[j].callsite == "" {
							v.drivenChans[j].callsite = loc
						}
						break
					}
				}
				v.drivenMu.Unlock()
			}
			return
		}
	}
	v.drivenMu.Unlock()

	var loc string
	checked := false
	if v.devActive() {
		loc = captureCallerLoc(3)
		checked = true
	}
	v.drivenMu.Lock()
	for i := range v.drivenChans {
		if v.drivenChans[i].ch == ch && v.drivenChans[i].scope == sc {
			v.drivenChans[i].lastVal = curVal
			v.drivenChans[i].wasActive = active
			v.drivenChans[i].used = true
			if checked {
				v.drivenChans[i].callsiteChecked = true
				if v.drivenChans[i].callsite == "" {
					v.drivenChans[i].callsite = loc
				}
			}
			v.drivenMu.Unlock()
			return
		}
	}
	v.drivenChans = append(v.drivenChans, drivenChanEntry{
		ch:              ch,
		scope:           sc,
		lastVal:         curVal,
		wasActive:       active,
		used:            true,
		callsiteChecked: checked,
		callsite:        loc,
	})
	v.drivenMu.Unlock()
}

func (v *Root) beginScopeDrivenChans(sc scopeID) {
	if v == nil || sc == 0 {
		return
	}
	v.drivenMu.Lock()
	for i := range v.drivenChans {
		if v.drivenChans[i].scope == sc {
			v.drivenChans[i].used = false
		}
	}
	v.drivenMu.Unlock()
}

func (v *Root) sweepScopeDrivenChans(sc scopeID) {
	if v == nil || sc == 0 {
		return
	}
	v.drivenMu.Lock()
	v.drivenChans = slices.DeleteFunc(v.drivenChans, func(e drivenChanEntry) bool {
		return e.scope == sc && !e.used
	})
	v.drivenMu.Unlock()
}

func (v *Root) unregisterDrivenScope(sc scopeID) {
	if v == nil || sc == 0 {
		return
	}
	v.drivenMu.Lock()
	v.drivenChans = slices.DeleteFunc(v.drivenChans, func(e drivenChanEntry) bool {
		return e.scope == sc
	})
	v.drivenMu.Unlock()
}

func (v *Root) unregisterDrivenChan(ch rt.ChannelID) {
	if v == nil || !ch.Valid() {
		return
	}
	v.drivenMu.Lock()
	v.drivenChans = slices.DeleteFunc(v.drivenChans, func(e drivenChanEntry) bool { return e.ch == ch })
	v.drivenMu.Unlock()
}

func (v *Root) hasPendingDrivenUpdates() bool {
	if v == nil || v.surf == nil || v.surf.ChannelBank() == nil {
		return false
	}
	bank := v.surf.ChannelBank()
	v.drivenMu.Lock()
	defer v.drivenMu.Unlock()
	for _, e := range v.drivenChans {
		if e.scope == 0 || int(e.scope) >= len(v.scopes) || !v.scopes[e.scope].alive {
			continue
		}
		val, ok := bank.Value(e.ch)
		if !ok {
			continue
		}
		active := bank.IsActive(e.ch)
		if (val != e.lastVal && val == val) || (e.wasActive && !active) {
			return true
		}
	}
	return false
}

func (v *Root) promoteNextFrameScopes() bool {
	if v == nil || !v.hasNextFrame.Swap(false) {
		return false
	}
	var promotedRoot bool
	var promotedScopes [16]scopeID
	pSlice := promotedScopes[:0]

	v.nextFrameMu.Lock()
	if v.nextFrameRoot {
		promotedRoot = true
		v.nextFrameRoot = false
	}
	if len(v.nextFrameScopes) > 0 {
		pSlice = append(pSlice, v.nextFrameScopes...)
		v.nextFrameScopes = v.nextFrameScopes[:0]
	}
	v.nextFrameMu.Unlock()

	if !promotedRoot && len(pSlice) == 0 {
		return false
	}
	if promotedRoot {
		v.markScopeDirtyFlag(1)
	}
	for _, scID := range pSlice {
		v.markScopeDirtyFlag(scID)
	}
	v.needsBuild.Store(true)
	return true
}

func (v *Root) promoteDrivenScopes() bool {
	if v == nil || v.surf == nil || v.surf.ChannelBank() == nil {
		return false
	}
	var promotedScopes [16]scopeID
	pSlice := promotedScopes[:0]

	bank := v.surf.ChannelBank()
	v.drivenMu.Lock()
	out := v.drivenChans[:0]
	for _, e := range v.drivenChans {
		if e.scope == 0 || int(e.scope) >= len(v.scopes) || !v.scopes[e.scope].alive {
			continue
		}
		val, ok := bank.Value(e.ch)
		if !ok {
			continue
		}
		active := bank.IsActive(e.ch)
		changed := val != e.lastVal && val == val
		settledNow := e.wasActive && !active
		if changed || settledNow {
			e.lastVal = val
			e.wasActive = active
			if !slices.Contains(pSlice, e.scope) {
				pSlice = append(pSlice, e.scope)
			}
			ss := &v.scopes[e.scope]
			ss.drivenWake = true
			if ss.drivenCallsite == "" && e.callsite != "" {
				ss.drivenCallsite = e.callsite
			}
		} else if active && !e.wasActive {
			e.wasActive = true
		}
		out = append(out, e)
	}
	v.drivenChans = out
	v.drivenMu.Unlock()

	if len(pSlice) == 0 {
		return false
	}
	for _, scID := range pSlice {
		if v.dev != nil && int(scID) < len(v.scopes) && v.scopes[scID].drivenWake {
			v.devSetScopeTrigger(scID, "channel.observe")
		}
		v.markScopeDirtyFlag(scID)
	}
	v.needsBuild.Store(true)
	return true
}

var gidBufPool = sync.Pool{
	New: func() any {
		return new([64]byte)
	},
}

func currentGoroutineID() uint64 {
	bp := gidBufPool.Get().(*[64]byte)
	n := runtime.Stack(bp[:], false)
	const prefix = "goroutine "
	var id uint64
	for i := len(prefix); i < n; i++ {
		c := bp[i]
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	gidBufPool.Put(bp)
	return id
}

func (v *Root) recordUIThread() {
	if v != nil && (v.surf == nil || !v.surf.HasConn() || host.Initialized == nil || !host.Initialized()) && v.uiThreadGID.Load() == 0 {
		v.uiThreadGID.Store(currentGoroutineID())
	}
}

func (v *Root) isUIThread() bool {
	if v == nil {
		return false
	}
	if v.surf != nil && v.surf.HasConn() && host.Initialized != nil && host.Initialized() {
		if host.IsMainThread != nil {
			return host.IsMainThread()
		}
	}
	gid := v.uiThreadGID.Load()
	return gid == 0 || gid == currentGoroutineID()
}

func (v *Root) rebuildFrame() {
	if v == nil || v.detached.Load() {
		return
	}
	v.recordUIThread()
	v.drainPosts()
	v.flushPendingDraws()
	v.syncForWindowScrolls()
	v.drainAsyncDirtyScopes()
	needBuild, needEmit := v.needsBuild.Swap(false), v.needsEmit.Swap(false)
	didBuild := !v.builtOnce.Load() || needBuild || len(v.dirtyScopes) > 0
	if didBuild {
		v.buildDirty()
	}
	didLayout := didBuild || v.needsLayout.Load() || v.viewportResized || len(v.rebuiltScopes) > 0
	if didLayout {
		v.layoutPass()
		v.reportFitContentSize()
	}
	if didLayout || needEmit {
		prevInRebuild := v.inRebuildFrame
		v.inRebuildFrame = true
		v.reconcileFocusState()
		v.flushPendingFocus()
		hadPendingScrolls := len(v.pendingScrolls) > 0
		v.resolvePendingFocusAndScroll()
		if didLayout || hadPendingScrolls {
			v.syncForWindowScrolls()
		}
		if v.rebuildDirtyScopesInPlace() {
			v.layoutPass()
			v.reportFitContentSize()
			v.reconcileFocusState()
			v.flushPendingFocus()
			v.resolvePendingFocusAndScroll()
		} else if hadPendingScrolls && v.needsLayout.Load() {
			v.layoutPass()
			v.reportFitContentSize()
		}
		v.inRebuildFrame = prevInRebuild
		v.emitSnapshot()
		v.syncPostFrameLifecycle()
	}
}
func (v *Root) syncPostFrameLifecycle() {
	if v == nil || v.detached.Load() {
		return
	}
	v.syncDropFormats()
	v.notifyScrollOffsets()
	v.syncTextInput()
}
func (v *Root) notifyScrollOffsets() {
	if len(v.scrolls) == 0 {
		return
	}
	type scrollCB struct {
		fn   func(float32, float32)
		x, y float32
	}
	var cbs [4]scrollCB
	toCall := cbs[:0]
	for id, sn := range v.scrolls {
		if sn == nil || sn.opts.OnOffset == nil || !v.nodeAlive(id) {
			continue
		}
		if sx, sy := v.scrollOffsetForLayout(id); !sn.notifiedOnce || sx != sn.lastNotifiedX || sy != sn.lastNotifiedY {
			sn.notifiedOnce, sn.lastNotifiedX, sn.lastNotifiedY = true, sx, sy
			toCall = append(toCall, scrollCB{sn.opts.OnOffset, sx, sy})
		}
	}
	for _, cb := range toCall {
		cb.fn(cb.x, cb.y)
	}
}
func (v *Root) syncUIFont(font string, allowClear bool) bool {
	if font == "" && !allowClear {
		return false
	}
	if v.hasSyncedUIFont && v.lastUIFont == font {
		return false
	}
	v.hasSyncedUIFont = true
	v.lastUIFont = font
	if v.textSys != nil {
		v.textSys.SetUIFamily(font)
	}
	text.Shared().SetUIFamily(font)
	return true
}

// The desktop settings may arrive after the first frame. A zero value
// leaves an unconfigured root alone but clears a previous preference.
func (v *Root) syncFontRendering(fr input.FontRendering) bool {
	if fr == v.lastFontRendering {
		return false
	}
	v.lastFontRendering = fr
	var aa text.Antialias
	switch fr.Antialias {
	case "none":
		aa = text.AntialiasNone
	case "gray":
		aa = text.AntialiasGray
	case "subpixel":
		aa = text.AntialiasSubpixel
	}
	var hint text.Hinting
	switch fr.Hinting {
	case "none":
		hint = text.HintingNone
	case "slight":
		hint = text.HintingSlight
	case "medium":
		hint = text.HintingMedium
	case "full":
		hint = text.HintingFull
	}
	var sub text.SubpixelOrder
	switch fr.Subpixels {
	case "rgb":
		sub = text.SubpixelRGB
	case "bgr":
		sub = text.SubpixelBGR
	case "vrgb":
		sub = text.SubpixelVRGB
	case "vbgr":
		sub = text.SubpixelVBGR
	}
	v.textSys.SetFontRendering(aa, hint, sub)
	text.Shared().SetFontRendering(aa, hint, sub)
	return true
}

func (v *Root) onAttach() {
	if v != nil && !v.detached.Load() {
		if v.surf != nil {
			if v.surf.HasConn() {
				v.advanceClock(time.Since(v.baseTime))
			}
			env := v.surf.Env()
			v.syncUIFont(env.UIFont, false)
			v.syncFontRendering(env.FontRendering)
		}
		v.rebuildFrame()
		v.armTimerScheduler()
	}
}
func (v *Root) hasPendingFrameWork() bool {
	return v.needsBuild.Load() || v.needsLayout.Load() || v.needsEmit.Load() || v.hasNextFrame.Load() || v.hasPosts.Load() || v.hasAsyncDirtyScopes()
}

// stepFrame drives one synchronous L2+L1 frame tick on the OS main thread.
func (v *Root) stepFrame(dt, now time.Duration) (bool, error) {
	if v == nil || v.detached.Load() {
		return false, nil
	}
	if v.surf != nil && !v.surf.HasConn() && v.dev != nil && v.dev.ctlAttached.Load() {
		v.dev.headlessCtlMu.Lock()
		defer v.dev.headlessCtlMu.Unlock()
		if v.detached.Load() {
			return false, nil
		}
	}
	v.recordUIThread()
	now = v.advanceClock(now)
	prevClock := v.inFrameClock
	v.inFrameClock = true
	defer func() {
		v.inFrameClock = prevClock
	}()
	if v.surf != nil {
		v.surf.BeginSyncFrame()
	}
	if v.surf != nil && !v.surf.HasConn() {
		v.advanceTimers(now)
	} else {
		v.advanceTimers(v.Now())
	}
	v.promoteNextFrameScopes()
	v.notifyViewportAndScaleScopes()
	v.drainPosts()
	didRebuild := !v.builtOnce.Load() || v.needsBuild.Load() || v.needsLayout.Load() || v.needsEmit.Load() || len(v.dirtyScopes) > 0 || v.hasAsyncDirtyScopes()
	if didRebuild {
		v.rebuildFrame()
	}
	autoScrolled := v.stepDragAutoScroll(dt, true)
	l2FollowUp := v.hasPendingFrameWork() || autoScrolled
	var adv rt.AdvanceResult
	if v.surf != nil {
		v.surf.SetNextFrameFollowUp(l2FollowUp)
		adv = v.surf.AdvanceChannels(dt, now)
	}
	if v.promoteDrivenScopes() {
		v.rebuildFrame()
		didRebuild = true
		if v.surf != nil && (v.hasPendingFrameWork() || autoScrolled) {
			l2FollowUp = true
			v.surf.SetNextFrameFollowUp(true)
		}
	}
	if v.syncAnchoredPortals() {
		v.emitSnapshot()
		didRebuild = true
	}
	rendered, err := v.surf.RenderFrame(now)
	xfMutated := adv.XFMutated || (v.surf != nil && v.surf.ChannelBank().AnyXFMutated())
	if didRebuild || rendered || xfMutated {
		v.refreshLayoutHover(v.lastPointerX, v.lastPointerY)
		if rendered || xfMutated {
			v.notifyScrollOffsets()
			v.syncScrollOnLayoutHooks()
			if v.imeActive || (v.focusedID() != 0 && v.windowFocused) {
				v.syncTextInput()
			}
			if autoScrolled && v.activeDrag.state.Active {
				v.stepInternalDrag(input.SurfaceEvent{Kind: input.PointerMove, X: float64(v.activeDrag.state.WindowX), Y: float64(v.activeDrag.state.WindowY), Timestamp: now}, false, nil)
			}
		}
	}
	if v.surf != nil {
		v.surf.EndSyncFrame()
		if (!l2FollowUp && v.hasPendingFrameWork()) || v.hasPendingDrivenUpdates() {
			v.surf.RequestPacedFrame()
		}
	}
	return rendered, err
}

// DispatchEvent handles host input.SurfaceEvents synchronously through L1 and L2.
func (v *Root) dispatchEvent(ev input.SurfaceEvent) input.EventOutcome {
	if v == nil || v.detached.Load() {
		return input.OutcomeIgnored
	}
	v.recordUIThread()
	if ev.Timestamp > 0 && v.surf != nil && v.surf.HasConn() {
		localNow := time.Since(v.baseTime)
		if !v.clockSynced {
			if diff := ev.Timestamp - localNow; diff < -50*time.Millisecond || diff > 50*time.Millisecond {
				v.hostClockOffset = localNow - ev.Timestamp
			}
			v.clockSynced = true
		}
		mappedTS := max(ev.Timestamp+v.hostClockOffset, 0)
		if mappedTS > localNow {
			v.baseTime = time.Now().Add(-mappedTS)
		}
		ev.Timestamp = v.advanceClock(mappedTS)
	}
	now := v.Now()
	if ev.Kind == input.SurfaceFrame {
		if ev.RefreshPeriod > 0 && v.surf != nil {
			v.surf.SetRefreshPeriod(ev.RefreshPeriod)
		}
		if ev.Paced && v.surf != nil && !v.surf.ReadyForPacedFrame() {
			return input.OutcomeDeferred
		}
		if ev.Timestamp > now {
			now = ev.Timestamp
		} else if wall := time.Since(v.baseTime); wall > now && (v.surf == nil || v.surf.HasConn()) {
			now = wall
		}
		dt := 8333 * time.Microsecond
		if v.surf != nil {
			if rp := v.surf.RefreshPeriod(); rp > 0 {
				dt = rp
			}
		}
		if prev := v.lastFrameNS.Swap(now.Nanoseconds()); prev > 0 {
			if v.surf == nil || v.surf.MotionActive() {
				dt = min(max(now-time.Duration(prev), time.Millisecond), 33*time.Millisecond)
			}
		}
		if _, err := v.stepFrame(dt, now); ev.Paced && errors.Is(err, igpu.ErrFrameSkipped) {
			return input.OutcomeDeferred
		}
		return input.OutcomeHandled
	}
	if ev.Kind == input.DragRegionAt {
		if v.isDragRegionAt(ev.X, ev.Y) {
			return input.OutcomeHandled
		}
		return input.OutcomeIgnored
	}
	switch ev.Kind {
	case input.PointerMove, input.PointerDown, input.ViewPress:
		v.lastPointerX, v.lastPointerY, v.hasPointerPos = float32(ev.X), float32(ev.Y), true
	case input.PointerLeave, input.SurfaceBlur:
		v.hasPointerPos = false
		if v.layoutHoverCount > 0 {
			v.clearLayoutHover(ev)
		}
	}
	v.hadInputSinceBuild = true
	prevOut, prevHas := v.dispatchL2Out, v.dispatchHasL2Out
	v.dispatchL2Out, v.dispatchHasL2Out = input.OutcomeIgnored, false
	out := v.surf.HandleEvent(ev, now)
	l2Out, hasL2 := v.dispatchL2Out, v.dispatchHasL2Out
	v.dispatchL2Out, v.dispatchHasL2Out = prevOut, prevHas
	if hasL2 {
		switch ev.Kind {
		case input.KeyPressed, input.KeyReleased, input.ModifiersChanged,
			input.RawKeyPressed, input.RawKeyReleased,
			input.SurfaceCommand, input.SurfaceCommandEnabled,
			input.PointerLookUp, input.PointerScroll, input.PointerZoom,
			input.ViewPress, input.ViewKey, input.ViewTabOut,
			input.DataDragOver, input.DataDrop, input.FileDragOver, input.FileDrop:
			return l2Out
		}
	}
	return out
}

func (v *Root) onSurfaceEvent(e rt.Event) {
	if v == nil || v.detached.Load() {
		return
	}
	if v.eventDepth == 0 {
		v.eventScratch = v.eventScratch[:0]
	}
	eo := v.handleL1Event(e)
	if e.Kind != rt.EventKindChannelSettled && e.Kind != rt.EventKindHoverRefresh {
		v.dispatchL2Out = eo
		v.dispatchHasL2Out = true
	}
}

func (v *Root) markBuildDirty()  { v.needsBuild.Store(true); v.wakeSurface() }
func (v *Root) markLayoutDirty() { v.needsLayout.Store(true); v.wakeSurface() }
func (v *Root) markEmitDirty()   { v.needsEmit.Store(true); v.wakeSurface() }
func (v *Root) wakeSurface() {
	if v.surf != nil {
		v.surf.RequestWake()
	}
}
func (v *Root) Post(fn func()) {
	if v == nil || fn == nil || v.detached.Load() {
		return
	}
	v.postMu.Lock()
	v.postQueue = append(v.postQueue, fn)
	v.hasPosts.Store(true)
	v.postMu.Unlock()
	v.wakeSurface()
}

func (v *Root) drainPosts() {
	v.postMu.Lock()
	if len(v.postQueue) == 0 {
		v.hasPosts.Store(false)
		v.postMu.Unlock()
		return
	}
	q := append(([]func())(nil), v.postQueue...)
	v.postQueue = v.postQueue[:0]
	v.hasPosts.Store(false)
	v.postMu.Unlock()
	for _, fn := range q {
		fn()
	}
}

// Detach unmounts all scopes, cancels running ui.Tasks, and releases L1 channels.
func (v *Root) Detach() {
	if v == nil || v.detached.Swap(true) {
		return
	}
	if v.surf != nil {
		v.releaseChannelFull(v.dragChX)
		v.releaseChannelFull(v.dragChY)
		v.dragChX, v.dragChY = 0, 0
		v.surf.SetEventSink(nil)
		v.surf.SetViewportNeedSink(nil)
		v.surf.StopResidencyTimer()
	}
	if v.devParamUnsub != nil {
		v.devParamUnsub()
		v.devParamUnsub = nil
	}
	v.stopTimers()
	v.taskMu.Lock()
	taskCancel := v.taskCancel
	v.taskCancel = nil
	v.taskMu.Unlock()
	if taskCancel != nil {
		taskCancel()
	}
	if v.rootNode != 0 {
		v.freeSubtree(v.rootNode)
		v.rootNode = 0
	}
	v.releaseShaderAssets()
	v.inputAuxState = viewInputAux{}
	v.dirtyMu.Lock()
	v.asyncDirtyScopes = v.asyncDirtyScopes[:0]
	clear(v.asyncDirtySet)
	v.dirtyMu.Unlock()
	v.detachDev()
	clear(v.onLayoutMemos)
	clear(v.extAttaches)
	v.extDeferDirtyDepth = 0
	clear(v.presenceBases)
	clear(v.intrCache)
	clear(v.floatParents)
	clear(v.cullExemptAncestors)
	clear(v.accessEmittedGen)
	clear(v.focusReaders)
	clear(v.focusWithinReaders)
	v.globalFocusReaders = v.globalFocusReaders[:0]
	clear(v.outsidePress)
	v.shortcuts = nil
	clear(v.settleCallbacks)
	v.pendingSettles = nil
	v.pendingSettlesScratch = nil
	v.pendingSettleArms = nil
	v.floatChanExprs = nil
	v.colorExprs = nil
	clear(v.colorExprMap)
	v.colorExprFree = nil
	v.colorExprNextSweep = 0
	clear(v.outsetBorders)
	clear(v.nativeViews)
}

func (v *Root) onHostChanged() {
	if v == nil || v.detached.Load() {
		return
	}
	v.markScopeDirtyFlag(1)
	v.markBuildDirty()
}

func (v *Root) onEnvChanged(env input.Env, mask input.EnvMask) {
	if v == nil || v.detached.Load() {
		return
	}
	uiFontChanged := mask&input.EnvUIFont != 0 && v.syncUIFont(env.UIFont, true)
	fontRenderingChanged := mask&input.EnvFontRendering != 0 && v.syncFontRendering(env.FontRendering)
	if !v.builtOnce.Load() || mask == 0 {
		return
	}
	v.hadInputSinceBuild = true
	if v.notifyEnvScopes(mask) {
		v.markBuildDirty()
	}
	if uiFontChanged || fontRenderingChanged {
		v.invalidateTextCaches()
		v.invalidateAllRetainedSegments()
		v.nonLeafEmitDirty = true
		v.orderEmitDirty = true
		v.markLayoutDirty()
		v.markEmitDirty()
	}
	if mask&input.EnvPreferences != 0 && v.textScale() != v.lastTextScale {
		v.markLayoutDirty()
	}
	if mask&input.EnvRightToLeft != 0 {
		v.markNodeDirty(v.rootNode, nodeDirtyLayout)
		v.markLayoutDirty()
	}
	if mask&input.EnvAccessibility != 0 {
		v.orderEmitDirty = true
		v.markEmitDirty()
	}
	if mask&input.EnvVibrancy != 0 {
		v.markEmitDirty()
	}
}

func (v *Root) textScale() float32 {
	if v == nil || v.surf == nil || (v.opts.RespectTextScale != nil && !*v.opts.RespectTextScale) {
		return 1
	}
	ts := v.surf.Env().Preferences.TextScale
	if ts <= 0 {
		return 1
	}
	return float32(min(max(ts, 0.5), 3.0))
}

const (
	colorExprSlotBits = 20
	colorExprSlotMask = (uint32(1) << colorExprSlotBits) - 1
	colorExprGenMask  = (uint32(1) << (28 - colorExprSlotBits)) - 1
)

type colorExprKey struct {
	kind            colorExprKind
	space           MixSpace
	ch              rt.ChannelID
	baseLit, mixLit [4]float32
}

type colorExprSlot struct {
	key   colorExprKey
	expr  colorExpr
	gen   uint8
	alive bool
}

func (v *Root) sweepDeadColorExprsLocked() {
	if v == nil || v.surf == nil || len(v.colorExprs) <= 1 {
		return
	}
	bank := v.surf.ChannelBank()
	live := 0
	for slot := 1; slot < len(v.colorExprs); slot++ {
		ent := &v.colorExprs[slot]
		if !ent.alive {
			continue
		}
		if bank == nil || !bank.Valid(ent.key.ch) {
			delete(v.colorExprMap, ent.key)
			ent.alive = false
			ent.gen = uint8((uint32(ent.gen) + 1) & colorExprGenMask)
			v.colorExprFree = append(v.colorExprFree, uint32(slot))
			continue
		}
		live++
	}
	v.colorExprNextSweep = max(256, live*2+64)
}

func (c *Ctx) allocColorExpr(e colorExpr) uint32 {
	if c == nil || c.v == nil || c.v.surf == nil {
		return 0
	}
	ch := e.mixFloat.ch
	if !ch.Valid() && e.mixFloat.handle != 0 {
		ch = rt.ChannelID(e.mixFloat.handle)
	}
	if !ch.Valid() || !c.v.surf.ChannelBank().Valid(ch) {
		return 0
	}
	v := c.v
	key := colorExprKey{
		kind:    e.kind,
		space:   e.space,
		ch:      ch,
		baseLit: e.baseLit,
		mixLit:  e.mixLit,
	}
	if h, ok := v.colorExprMap[key]; ok {
		slot := h & colorExprSlotMask
		gen := uint8((h >> colorExprSlotBits) & colorExprGenMask)
		if int(slot) < len(v.colorExprs) {
			ent := &v.colorExprs[slot]
			if ent.alive && ent.gen == gen {
				ent.expr = e
				return h
			}
		}
		delete(v.colorExprMap, key)
	}
	if len(v.colorExprs) == 0 {
		v.colorExprs = append(v.colorExprs, colorExprSlot{})
		v.colorExprNextSweep = 256
	}
	if v.colorExprMap == nil {
		v.colorExprMap = make(map[colorExprKey]uint32, 16)
	}
	if len(v.colorExprFree) == 0 && len(v.colorExprs) >= v.colorExprNextSweep {
		v.sweepDeadColorExprsLocked()
	}
	var slot uint32
	if n := len(v.colorExprFree); n > 0 {
		slot = v.colorExprFree[n-1]
		v.colorExprFree = v.colorExprFree[:n-1]
	} else {
		if uint32(len(v.colorExprs)) > colorExprSlotMask {
			v.sweepDeadColorExprsLocked()
			if n := len(v.colorExprFree); n > 0 {
				slot = v.colorExprFree[n-1]
				v.colorExprFree = v.colorExprFree[:n-1]
			} else {
				return 0
			}
		} else {
			slot = uint32(len(v.colorExprs))
			v.colorExprs = append(v.colorExprs, colorExprSlot{})
		}
	}
	gen := v.colorExprs[slot].gen
	h := (uint32(gen) << colorExprSlotBits) | slot
	v.colorExprs[slot] = colorExprSlot{key: key, expr: e, gen: gen, alive: true}
	v.colorExprMap[key] = h
	return h
}

func (c *Ctx) colorExprAt(h uint32) (colorExpr, bool) {
	var zero colorExpr
	h &= colorHandleMask
	slot := h & colorExprSlotMask
	if slot == 0 || c == nil || c.v == nil || c.v.surf == nil || int(slot) >= len(c.v.colorExprs) {
		return zero, false
	}
	gen := uint8((h >> colorExprSlotBits) & colorExprGenMask)
	ent := &c.v.colorExprs[slot]
	if !ent.alive || ent.gen != gen {
		return zero, false
	}
	if !c.v.surf.ChannelBank().Valid(ent.key.ch) {
		return zero, false
	}
	return ent.expr, true
}

func (c *Ctx) allocFloatExpr(e floatExpr) uint32 {
	if c == nil || c.v == nil || !e.ch.Valid() {
		return 0
	}
	slot := int(e.ch.Slot())
	if slot <= 0 {
		return 0
	}
	if slot >= len(c.v.floatChanExprs) {
		grow := max(slot+1, len(c.v.floatChanExprs)*2)
		next := make([]floatExpr, grow)
		copy(next, c.v.floatChanExprs)
		c.v.floatChanExprs = next
	}
	c.v.floatChanExprs[slot] = e
	return uint32(e.ch)
}

func (c *Ctx) floatExprAt(h uint32) (floatExpr, bool) {
	var zero floatExpr
	if h == 0 || c == nil || c.v == nil || c.v.surf == nil {
		return zero, false
	}
	ch := rt.ChannelID(h)
	if !ch.Valid() {
		return zero, false
	}
	val, valid := c.v.surf.ChannelBank().Value(ch)
	if !valid {
		return zero, false
	}
	slot := int(ch.Slot())
	if slot > 0 && slot < len(c.v.floatChanExprs) && c.v.floatChanExprs[slot].ch == ch {
		fe := c.v.floatChanExprs[slot]
		fe.val = val
		return fe, true
	}
	return floatExpr{kind: floatExprChannel, ch: ch, val: val}, true
}
func (v *Root) setNodeZOrder(id NodeID, z int32) {
	hdr := v.hdr(id)
	old := hdr.ZOrder
	if old == z {
		return
	}
	hdr.ZOrder = z
	if (old != 0) != (z != 0) && hdr.Parent != 0 {
		v.adjustZOrderParent(hdr.Parent, z != 0)
	}
}
func (v *Root) adjustZOrderParent(parent NodeID, inc bool) {
	if v.zOrderParents == nil {
		v.zOrderParents = make(map[NodeID]uint32, 4)
	}
	if inc {
		v.hdr(parent).SparseMask |= sparseZOrderParent
		v.zOrderParents[parent]++
	} else if c := v.zOrderParents[parent]; c <= 1 {
		v.hdr(parent).SparseMask &^= sparseZOrderParent
		delete(v.zOrderParents, parent)
	} else {
		v.zOrderParents[parent] = c - 1
	}
}
func (v *Root) resolvePendingFocusAndScroll() {
	v.flushPendingFocus()
	for _, ps := range v.pendingScrolls {
		if ps.ref != nil {
			if id := ps.ref.nodeID(); id != 0 {
				v.execScrollIntoViewID(id, ps.opts)
			}
		}
	}
	v.pendingScrolls = v.pendingScrolls[:0]
}
func (v *Root) rebuildDirtyScopesInPlace() bool {
	v.drainAsyncDirtyScopes()
	if len(v.dirtyScopes) == 0 && !v.needsBuild.Load() {
		return false
	}
	v.needsBuild.Store(false)
	v.buildDirty()
	return true
}
func (v *Root) nodeBoundsAndVisible(id NodeID) (geom.RectF, geom.RectF) {
	if id == 0 || int(id) >= v.nodeLen() {
		return geom.RectF{}, geom.RectF{}
	}
	b := v.box(id)
	return geom.RectF{X: float64(b.AbsX), Y: float64(b.AbsY), W: float64(b.Rect[2]), H: float64(b.Rect[3])}, b.Visible
}
