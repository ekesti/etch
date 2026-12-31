package rt

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/internal/rt/pacing"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/motion"
)

// ErrDeviceLost mirrors GPU backend device-lost recovery signals.
var ErrDeviceLost = gpu.ErrDeviceLost

// EventKindHoverRefresh notifies L2 when L1 RefreshHover changes the hovered chain without pointer motion.
const EventKindHoverRefresh EventKind = EventKindChannelSettled + 1

// AdvanceResult summarizes L1 channel and transform state advanced by
// Surface.AdvanceChannels prior to Surface.RenderFrame.
type AdvanceResult struct {
	XFMutated  bool
	Animating  bool
	SparseWake bool
	NextWake   time.Duration
}

type pendingFrameStep struct {
	valid         bool
	probeOn       bool
	stepWallStart time.Time
	frameStart    time.Time
	animDur       time.Duration
	hadCommits    bool
	animating     bool
	sparseWake    bool
	nextWake      time.Duration
	scrollRem     time.Duration
	scrollActive  bool
	l2FollowUp    bool
	motionHint    bool
	bankChanged   bool
	mutated       int
	damage        geom.RectF
	xfMutated     bool
}

// Surface is the L1 compositor owning ChannelBank, HitIndex, Router, DirtyGrid,
// Pacer, Residency, RDGCompiler, SceneStore, and L0 gpu.Renderer.
type Surface struct {
	bank                                                                 *ChannelBank
	hitIdx                                                               *hit.Index
	router                                                               *hit.Router
	dirty                                                                DirtyGrid
	pacerMu, residencyMu, rendererMu, resMu, sparseWakeMu                sync.Mutex // pacerMu: wake() may hit pacer directly when Conn.Post is nil
	pacer                                                                pacing.Pacer
	clockZero, residencyAnchorWall                                       time.Time
	lastPacerNow, scrollSnapUntil, residencyDeadline, residencyAnchorNow time.Duration
	lastStepNow                                                          time.Duration
	residency                                                            pacing.Residency
	appliedResidency                                                     gpu.ResidencyTier
	renderer, residencyRenderer                                          gpu.Renderer
	ownedRenderer                                                        bool
	residencyTimer, sparseWakeTimer                                      *time.Timer
	residencyHostTimer                                                   driver.IdleTimerHost
	residencyGen, sparseWakeGen                                          uint64
	rdg                                                                  gpu.RDGCompiler
	plan                                                                 gpu.RDGPlan
	access                                                               *AccessSync
	connPtr                                                              atomic.Pointer[content.Conn]
	store                                                                SceneStore
	txnBuf                                                               SceneTxn
	sceneMeta                                                            SceneMeta
	curMeta                                                              *SceneMeta
	workScene                                                            scene.GPUScene
	dirtyRects                                                           []geom.RectF
	vpNeeds, vpPending                                                   []ViewportNeed
	compScratch                                                          []scene.CompositorLayer
	ovScratch                                                            []scene.DriverOverlayLayer
	lastOvSynced                                                         []scene.DriverOverlayLayer
	lastOvAnims                                                          []scene.OverlayAnim
	lastPtrX, lastPtrY                                                   float64
	events                                                               []Event
	eventSink                                                            func(Event)
	viewportNeedSink                                                     func(ViewportNeed)
	settledChans                                                         []ChannelID
	hoverChainTmp                                                        []uint64
	focusedNode                                                          uint64
	focusedGen                                                           uint32
	focusVisible                                                         bool
	blurSavedFocusNode                                                   uint64
	blurSavedFocusGen                                                    uint32
	blurSavedFocusVisible                                                bool
	hasBlurSavedFocus                                                    bool
	wakeFn                                                               atomic.Pointer[func()]
	wakeDrawableFn, readyWakeFn, postWakeFn, postFrameNowFn              func()
	onDetachHook, onAttachHook, onChangedHook                            func()
	defFn                                                                func(text string, x, y float64, family string, size float64, weight int, italic bool) bool
	onEnvHook                                                            func(input.Env, input.EnvMask)
	onEventHook                                                          func(input.SurfaceEvent) input.EventOutcome
	onFitHook                                                            func() bool
	wakePosted, wakeDiscrete, frameNowPosted                             atomic.Bool
	inReadyCall, syncReadyWake                                           atomic.Bool
	wakeSeq, renderedWakeSeq, resourceEpoch                              atomic.Uint64
	residencyFiredGen                                                    atomic.Uint64
	inStepFrame, residencyPosted, internalDragActive                     atomic.Bool
	accessActive, hasConn, motionActive, resourceDirty                   atomic.Bool
	width, height, scale                                                 float32
	env                                                                  input.Env
	res                                                                  gpu.Resources
	lastCacheResEpochs                                                   cacheResourceEpochs
	cursor                                                               input.Cursor
	textInput                                                            input.TextInputState
	motionScale                                                          float64
	motionStepPending, lastAccessFlush                                   time.Duration
	hasClockZero, residencyArmed, residencyDestroyed, hasLastStepNow     bool
	dirtyAccum, hasCommitted, hadCompSync, hadOvSync                     bool
	lastPtrValid, nextFrameFollowUp, lastMotionHint                      bool
	reducedMotion, motionPaused, accessBoundsDirty                       bool
	dirtyRender, forceRender, firstPresented                             bool
	hasAccessFlushed, pendingAccessFlush                                 bool
	lastBg                                                               driver.Color
	hasLastBg                                                            bool
	lastOpaque, hasLastOpaque                                            bool
	placedInit, hadPlacedViews                                           bool
	placedScratch, lastPlaced                                            []driver.ViewPlacement
	placedCoversScratch, lastPlacedCovers                                []driver.RectF
	placedCoverSpans                                                     [][2]int
	placedInertFlags                                                     []bool
	nvTestHost                                                           *nativeViewTestHost
	nvTestScratch                                                        []NativeViewPlacement
	lastBufferAge, bufferAgeHits                                         uint32
	FramesRendered, IdleSkips, DeviceLostCount                           uint64
	LastStats                                                            gpu.FrameStats
	lastStatsMu                                                          sync.RWMutex
	lastStatsSnap                                                        gpu.FrameStats
	dev                                                                  *surfaceDevState
	anchorIdx                                                            map[uint64]int
	dropTargetByNode                                                     map[uint64]DropTargetDesc
	dropTargetHitsBuf                                                    []hit.Region
	pendingStep                                                          pendingFrameStep
}

// RecordFrameStats stores the latest frame's GPU telemetry for read-only snapshots.
func (s *Surface) RecordFrameStats(stats gpu.FrameStats) {
	if s == nil {
		return
	}
	s.LastStats = stats
	s.lastStatsMu.Lock()
	s.lastStatsSnap = stats
	s.lastStatsMu.Unlock()
}

// FrameStats returns a read-only snapshot of the most recently rendered frame's
// GPU telemetry. Safe to call from any goroutine with zero allocations.
func (s *Surface) FrameStats() gpu.FrameStats {
	if s == nil {
		return gpu.FrameStats{}
	}
	s.lastStatsMu.RLock()
	st := s.lastStatsSnap
	s.lastStatsMu.RUnlock()
	return st
}

func physPixels(v, scale float32) int {
	return max(int(math.Round(float64(v)*float64(max(scale, 1)))), 1)
}

// NewSurface creates an L1 Surface hosting r at logical DIP size (w, h) and DPI scale.
func NewSurface(r gpu.Renderer, w, h, scale float32) *Surface {
	if scale <= 0 {
		scale = 1
	}
	s := &Surface{
		bank: NewChannelBank(), hitIdx: hit.NewIndex(), router: hit.NewRouter(),
		pacer: pacing.NewPacer(pacing.Config{}), clockZero: time.Now(), hasClockZero: true,
		residency:        pacing.NewResidency(pacing.ResidencyConfig{}),
		appliedResidency: gpu.ResidencyActive, residencyRenderer: r,
		access: NewAccessSync(), renderer: r, dirtyRects: make([]geom.RectF, 0, 16),
		width: w, height: h, scale: scale,
	}
	s.postFrameNowFn = func() {
		s.frameNowPosted.Store(false)
		if c := s.connPtr.Load(); c != nil && c.Surface != nil {
			c.Surface.FrameNow()
		}
	}
	s.wakeDrawableFn = func() {
		if s.invokeWakeFn() {
			return
		}
		conn := s.connPtr.Load()
		if conn == nil || conn.Surface == nil {
			return
		}
		if conn.Post != nil {
			if s.frameNowPosted.CompareAndSwap(false, true) {
				conn.Post(s.postFrameNowFn)
			}
			return
		}
		conn.Surface.FrameNow()
	}
	s.readyWakeFn = func() {
		if s.inReadyCall.Load() {
			s.syncReadyWake.Store(true)
			return
		}
		s.wakeDrawableFn()
	}
	s.postWakeFn = func() {
		s.wakePosted.Store(false)
		discrete := s.wakeDiscrete.Swap(false)
		// If a synchronous frame (e.g. WM_SIZE -> drawNow() or AppKit updateLayer)
		// already rendered after this wake was queued, skip the redundant RequestFrame.
		if s.wakeSeq.Load() == s.renderedWakeSeq.Load() && !s.dirtyRender && !s.forceRender && !s.resourceDirty.Load() && !s.bank.HasPendingChanges() {
			return
		}
		if c := s.connPtr.Load(); c != nil && c.Surface != nil {
			u := s.requestUrgency()
			if discrete {
				u = s.requestDiscreteUrgency()
			}
			c.Surface.RequestFrame(u)
		}
	}
	s.router.SetScrollCanConsume(s.canScrollChannel)
	s.dirty.Resize(w, h)
	if r != nil {
		r.Resize(physPixels(w, scale), physPixels(h, scale), scale)
	}
	return s
}

func (s *Surface) ChannelBank() *ChannelBank  { return s.bank }
func (s *Surface) HitIndex() *hit.Index       { return s.hitIdx }
func (s *Surface) Router() *hit.Router        { return s.router }
func (s *Surface) WorkScene() *scene.GPUScene { return &s.workScene }
func (s *Surface) ActiveMeta() *SceneMeta     { return s.curMeta }
func (s *Surface) Dirty() *DirtyGrid {
	if s == nil {
		return nil
	}
	return &s.dirty
}
func (s *Surface) Env() input.Env        { return s.env }
func (s *Surface) Scale() float32        { return s.scale }
func (s *Surface) AccessibilityOn() bool { return s.accessActive.Load() }

// SetFocusState updates L1's focused node and focus-visible flag, syncing Router and
// waking transient EventFocusVisible interactive leases without requiring an L2 rebuild.
func (s *Surface) SetFocusState(nodeID uint64, nodeGen uint32, focusVisible bool) {
	if s == nil {
		return
	}
	if nodeID == 0 {
		nodeGen = 0
		focusVisible = false
	}
	s.focusedNode, s.focusedGen, s.focusVisible = nodeID, nodeGen, focusVisible
	s.hasBlurSavedFocus, s.blurSavedFocusNode, s.blurSavedFocusGen, s.blurSavedFocusVisible = false, 0, 0, false
	s.router.SetFocused(nodeID, nodeGen)
	if s.curMeta != nil && s.syncInteractiveState() {
		s.dirtyRender = true
		if !s.inStepFrame.Load() {
			s.wake()
		}
	}
}

// FocusState returns the current L1 focused node, generation, and focus-visible state.
func (s *Surface) FocusState() (nodeID uint64, nodeGen uint32, focusVisible bool) {
	if s == nil {
		return 0, 0, false
	}
	return s.focusedNode, s.focusedGen, s.focusVisible
}

func (s *Surface) syncInteractiveState() bool {
	if s == nil || s.curMeta == nil {
		return false
	}
	s.hoverChainTmp = s.router.HoveredChain(s.hoverChainTmp[:0])
	return s.bank.SetInteractiveStateMeta(s.curMeta, InteractiveState{
		HoveredChain: s.hoverChainTmp,
		PressedNode:  s.router.Pressed(),
		PressedGen:   s.router.PressedGen(),
		FocusedNode:  s.focusedNode,
		FocusedGen:   s.focusedGen,
		FocusVisible: s.focusVisible,
	})
}

func (s *Surface) refreshAccessBounds() {
	if s == nil || !s.accessActive.Load() || !s.accessBoundsDirty || s.access == nil {
		return
	}
	s.accessBoundsDirty = false
	s.access.UpdateBounds(func(id uint64) (geom.RectF, bool) {
		if local, xfIdx, ok := s.lookupNodeGeo(id, 0, false, true); ok {
			return s.projectWithXF(xfIdx, local), true
		}
		return geom.RectF{}, false
	})
}

func (s *Surface) AccessTree() *input.AccessTree {
	if s == nil || !s.accessActive.Load() {
		return nil
	}
	s.refreshAccessBounds()
	return s.access.SnapshotTree()
}
func (s *Surface) Announce(msg string) {
	if s != nil && msg != "" {
		s.access.Announce(msg)
	}
}
func (s *Surface) Alert(msg string) {
	if s != nil && msg != "" {
		s.access.Alert(msg)
	}
}
func (s *Surface) TakeNotices() (announces, alerts []string) {
	if s == nil {
		return nil, nil
	}
	return s.access.TakeNotices()
}
func (s *Surface) DIPViewport() geom.RectF {
	return geom.RectF{W: float64(s.width), H: float64(s.height)}
}
func (s *Surface) RequestWake() { s.wake() }

// InvalidateResources marks the surface for a full redraw when a retained GPU
// resource (such as an in-place updated image) changes without an L2 scene
// rebuild. Safe to call concurrently from any goroutine.
func (s *Surface) InvalidateResources() {
	if s == nil {
		return
	}
	s.resourceEpoch.Add(1)
	s.resourceDirty.Store(true)
	s.wake()
}

func (s *Surface) snapshotResourceEpochs() cacheResourceEpochs {
	if s == nil {
		return cacheResourceEpochs{}
	}
	return snapshotCacheResourceEpochs(s.ResolvedResources(), s.resourceEpoch.Load())
}
func (s *Surface) SetWakeFunc(fn func()) {
	if fn == nil {
		s.wakeFn.Store(nil)
		return
	}
	s.wakeFn.Store(&fn)
}
func (s *Surface) invokeWakeFn() bool {
	if p := s.wakeFn.Load(); p != nil {
		(*p)()
		return true
	}
	return false
}
func (s *Surface) BeginSyncFrame() {
	if s != nil {
		s.inStepFrame.Store(true)
	}
}
func (s *Surface) EndSyncFrame() {
	if s != nil {
		s.inStepFrame.Store(false)
	}
}
func (s *Surface) SetNextFrameFollowUp(f bool) {
	if s != nil {
		s.nextFrameFollowUp = f
	}
}
func (s *Surface) SetRefreshPeriod(d time.Duration) {
	if s != nil && d > 0 {
		s.pacerMu.Lock()
		s.pacer.SetRefreshPeriod(d)
		s.pacerMu.Unlock()
	}
}
func (s *Surface) RefreshPeriod() time.Duration {
	if s == nil {
		return 0
	}
	s.pacerMu.Lock()
	d := s.pacer.RefreshPeriod()
	s.pacerMu.Unlock()
	return d
}
func (s *Surface) RequestPacedFrame() {
	if s != nil {
		s.requestFrame(input.FramePaced, true)
	}
}
func (s *Surface) SetDefinitionFunc(fn func(text string, x, y float64, family string, size float64, weight int, italic bool) bool) {
	if s != nil {
		s.defFn = fn
	}
}
func (s *Surface) SetReducedMotion(r bool) { s.reducedMotion = r }
func (s *Surface) SetMotionPaused(paused bool) {
	if s != nil {
		s.motionPaused = paused
		if !paused {
			s.motionStepPending = 0
			s.wake()
		}
	}
}
func (s *Surface) SetMotionScale(scale float64) {
	if s == nil {
		return
	}
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		scale = 1
	}
	s.motionScale = scale
	if !s.motionPaused {
		s.wake()
	}
}
func (s *Surface) StepMotion(dt time.Duration) {
	if s == nil {
		return
	}
	if dt <= 0 {
		dt = 16666667 * time.Nanosecond
	}
	s.motionPaused, s.motionStepPending, s.dirtyRender = true, s.motionStepPending+dt, true
	s.wake()
}
func (s *Surface) ResetMotionClock() {
	if s != nil {
		s.motionPaused, s.motionScale, s.motionStepPending = false, 1, 0
		s.wake()
	}
}
func (s *Surface) MotionClockState() (paused bool, scale float64) {
	if s == nil {
		return false, 1
	}
	if s.motionScale <= 0 {
		return s.motionPaused, 1
	}
	return s.motionPaused, s.motionScale
}
func (s *Surface) installRendererLocked(r gpu.Renderer) driver.IdleTimerHost {
	s.residencyMu.Lock()
	s.renderer, s.residencyRenderer, s.lastMotionHint, s.appliedResidency = r, r, false, gpu.ResidencyActive
	var cancelHost driver.IdleTimerHost
	if r == nil {
		cancelHost = s.stopResidencyTimerLocked()
	}
	curTier := s.residency.Tier()
	s.residencyMu.Unlock()
	if r != nil {
		if s.width > 0 && s.height > 0 {
			_ = r.Resize(physPixels(s.width, s.scale), physPixels(s.height, s.scale), s.scale)
		}
		if curTier != gpu.ResidencyActive {
			s.residencyMu.Lock()
			apply := !s.residencyDestroyed && s.residencyRenderer == r && s.residency.Tier() == curTier
			if apply {
				s.appliedResidency = curTier
			}
			s.residencyMu.Unlock()
			if apply {
				r.SetResidency(curTier)
			}
		}
		if s.motionActive.Load() {
			if mh, ok := r.(gpu.MotionHint); ok {
				mh.SetMotionActive(true)
				s.lastMotionHint = true
			}
		}
		if devR, ok := r.(interface{ SetDevItemToNode([]uint64) }); ok && s.curMeta != nil {
			devR.SetDevItemToNode(s.curMeta.DevItemToNode)
		}
	}
	return cancelHost
}

// recreateHostRendererLocked destroys a dead host renderer and recreates a fresh one
// via attachDefaultHostRenderer (or software fallback when forceSoftware is true or GPU init fails).
// Caller must hold s.rendererMu.
func (s *Surface) recreateHostRendererLocked(forceSoftware bool) bool {
	conn := s.connPtr.Load()
	if conn == nil || !canRecreateHostRenderer(conn.Surface) {
		return false
	}
	old := s.renderer
	s.ownedRenderer = false
	s.residencyMu.Lock()
	s.renderer, s.residencyRenderer = nil, nil
	s.residencyMu.Unlock()
	if old != nil {
		old.Destroy()
	}
	var newR gpu.Renderer
	if forceSoftware {
		if rh, ok := any(conn.Surface).(driver.RenderHost); ok {
			log.Warn("repeated device loss; using software rendering")
			newR = newSoftwareHostRenderer(rh)
		}
	} else {
		newR = attachDefaultHostRenderer(conn.Surface)
	}
	if newR == nil {
		if rh, ok := any(conn.Surface).(driver.RenderHost); ok {
			newR = newSoftwareHostRenderer(rh)
		}
	}
	if newR == nil {
		return false
	}
	s.ownedRenderer = true
	_ = s.installRendererLocked(newR)
	s.dirty.MarkFull()
	s.workScene.FullPoolDirty = true
	s.workScene.Patches = s.workScene.Patches[:0]
	s.workScene.DirtyRects = s.workScene.DirtyRects[:0]
	return true
}

func (s *Surface) SetRenderer(r gpu.Renderer) {
	s.setRenderer(r, false)
}

func (s *Surface) setRenderer(r gpu.Renderer, owned bool) {
	s.rendererMu.Lock()
	var oldOwned gpu.Renderer
	if s.ownedRenderer && s.renderer != nil && s.renderer != r {
		oldOwned = s.renderer
	}
	s.ownedRenderer = owned && r != nil
	cancelHost := s.installRendererLocked(r)
	s.rendererMu.Unlock()
	if cancelHost != nil {
		cancelHost.CancelIdleTimer()
	}
	if oldOwned != nil {
		oldOwned.Destroy()
	}
	s.dirty.MarkFull()
	s.dirtyRender = true
}

func (s *Surface) attachDefaultHostRenderer(surf driver.Surface) {
	if s == nil || surf == nil {
		return
	}
	s.rendererMu.Lock()
	skip := s.renderer != nil || s.residencyDestroyed
	s.rendererMu.Unlock()
	if skip {
		return
	}
	r := attachDefaultHostRenderer(surf)
	if r == nil {
		return
	}
	s.rendererMu.Lock()
	if s.renderer != nil || s.residencyDestroyed {
		s.rendererMu.Unlock()
		r.Destroy()
		return
	}
	s.ownedRenderer = true
	cancelHost := s.installRendererLocked(r)
	s.rendererMu.Unlock()
	if cancelHost != nil {
		cancelHost.CancelIdleTimer()
	}
	s.dirty.MarkFull()
	s.dirtyRender = true
}

func (s *Surface) destroyOwnedRenderer() {
	if s == nil {
		return
	}
	s.rendererMu.Lock()
	if !s.ownedRenderer || s.renderer == nil {
		s.rendererMu.Unlock()
		return
	}
	old := s.renderer
	s.ownedRenderer = false
	cancelHost := s.installRendererLocked(nil)
	s.rendererMu.Unlock()
	if cancelHost != nil {
		cancelHost.CancelIdleTimer()
	}
	old.Destroy()
}

// SetResidencyConfig configures the idle and hidden residency thresholds for this Surface.
func (s *Surface) SetResidencyConfig(cfg pacing.ResidencyConfig) {
	if s == nil {
		return
	}
	s.residencyMu.Lock()
	s.residency, s.appliedResidency = pacing.NewResidency(cfg), gpu.ResidencyActive
	cancelHost := s.stopResidencyTimerLocked()
	s.residencyMu.Unlock()
	if cancelHost != nil {
		cancelHost.CancelIdleTimer()
	}
}

// Destroy cancels pending background timers, detaches dev/host hooks, and
// destroys any host renderer owned by this Surface.
func (s *Surface) Destroy() {
	if s == nil {
		return
	}
	s.rendererMu.Lock()
	var oldOwned gpu.Renderer
	if s.ownedRenderer && s.renderer != nil {
		oldOwned = s.renderer
		s.renderer = nil
		s.ownedRenderer = false
	}
	s.residencyMu.Lock()
	s.residencyDestroyed, s.residencyRenderer = true, nil
	cancelHost := s.stopResidencyTimerLocked()
	s.residencyMu.Unlock()
	s.rendererMu.Unlock()
	if cancelHost != nil {
		cancelHost.CancelIdleTimer()
	}
	s.stopSparseWakeTimer()
	s.resetNativeViewState()
	s.DetachDev()
	if oldOwned != nil {
		oldOwned.Destroy()
	}
	s.AttachConn(nil)
}
func (s *Surface) BeginScene() *SceneTxn { return s.store.BeginTxn(&s.txnBuf) }
func (s *Surface) AbortScene(txn *SceneTxn) {
	if txn != nil {
		txn.Reset()
	}
}

// CommitScene synchronously applies txn into L1 SceneStore, HitIndex, AccessSync, and ChannelBank.
func (s *Surface) CommitScene(txn *SceneTxn) CommitResult {
	if s == nil || txn == nil {
		return CommitResult{}
	}
	if !s.dirtyAccum {
		s.workScene.BeginPoolEpoch(scene.DirtyTrackAll)
	}
	s.bank.RestoreAnimAncestorLayers(&s.workScene)
	hadMeta := s.curMeta != nil
	prevOpaque := s.store.opaque
	prevClear := s.workScene.ClearColor
	dst := &s.sceneMeta
	res := s.store.ApplyTxn(txn, &s.workScene, dst, s.hitIdx, s.access, &s.dirty, s.dirtyAccum)
	s.curMeta = dst
	if txn.FullReplace || txn.FullDamage || txn.HasClearState || (txn.Opaque && txn.ClearColor != prevClear) {
		if txn.HasClearState && hadMeta && (txn.Opaque != prevOpaque || txn.ClearColor != prevClear) {
			s.dirty.MarkFull()
			res.AnyChange = true
		}
		s.store.clearColor = txn.ClearColor
		s.store.opaque = txn.Opaque
		s.workScene.ClearColor = txn.ClearColor
		s.curMeta.Opaque = txn.Opaque
	}
	s.syncSurfaceBackground()
	s.mergeResources(txn.Resources)
	resEpochs := s.snapshotResourceEpochs()
	resEpochsChanged := resEpochs != s.lastCacheResEpochs
	if s.curMeta != nil {
		var cacheGrid *DirtyGrid
		if resEpochsChanged {
			cacheGrid = &s.dirty
		}
		if cm, _ := syncCachedLayersWithResources(s.curMeta, &s.workScene, resEpochs, cacheGrid); resEpochsChanged && cm > 0 {
			res.AnyChange = true
			s.dirtyRender = true
		}
	}
	s.lastCacheResEpochs = resEpochs
	if len(s.workScene.Anchors) > 0 {
		if s.anchorIdx == nil {
			s.anchorIdx = make(map[uint64]int, max(len(s.workScene.Anchors), 8))
		} else {
			clear(s.anchorIdx)
		}
		for i, a := range s.workScene.Anchors {
			s.anchorIdx[a.NodeID] = i
		}
	} else if len(s.anchorIdx) > 0 {
		clear(s.anchorIdx)
	}
	if txn.HasFocusState {
		s.focusedNode = txn.FocusedNode
		s.focusedGen = txn.FocusedGen
		s.focusVisible = txn.FocusVisible && txn.FocusedNode != 0
		s.hasBlurSavedFocus, s.blurSavedFocusNode, s.blurSavedFocusGen, s.blurSavedFocusVisible = false, 0, 0, false
		s.router.SetFocused(s.focusedNode, s.focusedGen)
	}
	if res.StructuralBindsDiff && s.curMeta != nil {
		s.bank.InstallMeta(s.curMeta, &s.workScene)
		s.bank.ReapplyActiveLeases()
	}
	if (txn.HasFocusState || (res.StructuralBindsDiff && (s.router.Hovered() != 0 || s.router.Pressed() != 0 || (s.focusVisible && s.focusedNode != 0)))) && s.curMeta != nil {
		if s.syncInteractiveState() {
			res.AnyChange = true
		}
	}
	if res.DropTargetsChanged && s.curMeta != nil {
		s.rebuildDropTargets(s.curMeta.DropTargets)
	}
	if s.curMeta != nil && (res.AnyChange || res.StructuralBindsDiff) {
		// Apply live L1 transforms immediately so synchronous queries (ProjectNodeRect,
		// ResolveAnchor, AccessTree, HandleEvent) see live transforms before StepFrame
		// without clearing boundApplied or suppressing AnyXFMutated (RT-16, MT-22).
		s.bank.ApplyTransformsOnly(s.curMeta, &s.workScene)
	}
	if res.AnyChange {
		s.dirtyRender, s.dirtyAccum, s.hasCommitted, s.accessBoundsDirty = true, true, true, true
		if !s.inStepFrame.Load() {
			s.wakeWithUrgency(true)
		}
	}
	return res
}

// ApplyCompactedCurves remaps live curve shape IDs in-place across SceneStore and WorkScene
// after CurveTable compaction without re-emitting retained UI segments.
func (s *Surface) ApplyCompactedCurves(
	remap []uint16,
	shapes []scene.CurveShapeGPU,
	bands []scene.CurveBandGPU,
	indices []uint32,
	segs []scene.CurveSegGPU,
	curveVer, compactEpoch uint64,
) []SegmentID {
	if s == nil {
		return nil
	}
	evicted := s.store.ApplyCompactedCurves(remap, shapes, bands, indices, segs, curveVer, compactEpoch, &s.workScene)
	s.dirtyRender, s.dirtyAccum, s.hasCommitted = true, true, true
	return evicted
}

func (s *Surface) CreateChannel(kind ChannelKind, initial float32) ChannelID {
	if s == nil {
		return 0
	}
	return s.bank.Create(kind, initial)
}
func (s *Surface) wakeOn(ok bool) bool {
	if ok {
		s.wake()
	}
	return ok
}
func (s *Surface) SetChannel(id ChannelID, v float32) bool {
	return s != nil && id.Valid() && s.wakeOn(s.bank.Set(id, v))
}
func (s *Surface) AnimateChannel(id ChannelID, target float32, spec AnimSpec) bool {
	if s == nil || !id.Valid() {
		return false
	}
	if s.inStepFrame.Load() {
		return s.wakeOn(s.bank.AnimateFresh(id, target, spec))
	}
	return s.wakeOn(s.bank.Animate(id, target, spec))
}
func (s *Surface) ReleaseChannel(id ChannelID) bool {
	return s != nil && id.Valid() && s.bank.Release(id)
}
func (s *Surface) SetExpr(id ChannelID, op ExprOp, argA, argB, argT ChannelID, valA, valB float32) bool {
	return s != nil && id.Valid() && s.wakeOn(s.bank.SetExpr(id, op, argA, argB, argT, valA, valB))
}
func (s *Surface) ConfigureScroll(id ChannelID, spec motion.ScrollSpec) bool {
	return s != nil && id.Valid() && s.bank.ConfigureScroll(id, spec)
}
func (s *Surface) ApplyWheel(id ChannelID, delta float32, precise bool, phase input.ScrollPhase) bool {
	return s.ApplyWheelEvent(id, delta, precise, phase, input.ScrollPhaseNone, 0)
}
func (s *Surface) ApplyWheelEvent(id ChannelID, delta float32, precise bool, phase, momentum input.ScrollPhase, now time.Duration) bool {
	return s != nil && id.Valid() && s.wakeOn(s.bank.ApplyWheelEvent(id, delta, precise, phase, momentum, now))
}
func (s *Surface) SetChannelNotifySettle(id ChannelID, enable bool) bool {
	if s == nil || !id.Valid() {
		return false
	}
	s.bank.SetNotifySettle(id, enable)
	return true
}
func (s *Surface) canScrollChannel(raw uint32, delta float32) bool {
	b := s.bank
	b.mu.Lock()
	sl, _ := b.resolve(ChannelID(raw))
	var ok bool
	if sl != nil && sl.kind == ChanScroll && sl.scrollIdx > 0 {
		sc := &b.scrolls[sl.scrollIdx]
		sp := sc.Spec()
		if sp.MaxOffset > sp.MinOffset {
			if delta == 0 {
				ok = true
			} else if delta > 0 {
				ok = sc.Offset() < sp.MaxOffset-0.5
			} else {
				ok = sc.Offset() > sp.MinOffset+0.5
			}
		}
	}
	b.mu.Unlock()
	return ok
}
func splitScrollPhases(ev input.SurfaceEvent) (phase, momentum input.ScrollPhase) {
	if ev.Momentum {
		if ev.ScrollPhase == input.ScrollPhaseNone {
			return input.ScrollPhaseNone, input.ScrollPhaseChanged
		}
		return input.ScrollPhaseNone, ev.ScrollPhase
	}
	return ev.ScrollPhase, input.ScrollPhaseNone
}

// Resize updates surface logical DIP dimensions & scale, forcing a full redraw.
func (s *Surface) Resize(w, h, scale float32) {
	if w <= 0 || h <= 0 {
		return
	}
	if scale <= 0 {
		scale = s.scale
	}
	if w == s.width && h == s.height && scale == s.scale {
		return
	}
	scaleChanged := scale != s.scale
	s.width, s.height, s.scale = w, h, scale
	s.router.SetScrollCanConsume(s.canScrollChannel)
	s.dirty.Resize(w, h)
	if scaleChanged {
		s.dirty.Invalidate()
	}
	s.rendererMu.Lock()
	if s.renderer != nil {
		if rErr := s.renderer.Resize(physPixels(w, scale), physPixels(h, scale), scale); rErr != nil {
			if errors.Is(rErr, ErrDeviceLost) {
				s.DeviceLostCount++
				if !s.recreateHostRendererLocked(false) {
					log.Error("could not recreate the renderer after device loss during resize", "error", rErr)
				}
			} else {
				log.Error("could not resize the renderer", "error", rErr)
			}
			s.dirty.MarkFull()
			s.workScene.FullPoolDirty = true
		}
	}
	s.rendererMu.Unlock()
	s.dirtyRender = true
	if !s.inStepFrame.Load() && !s.inLiveResize() {
		s.wakeWithUrgency(true)
	}
}

func (s *Surface) inLiveResize() bool {
	if c := s.connPtr.Load(); c != nil {
		if lr, ok := c.Host.(interface{ InLiveResize() bool }); ok {
			return lr.InLiveResize()
		}
		if lr, ok := c.Surface.(interface{ InLiveResize() bool }); ok {
			return lr.InLiveResize()
		}
	}
	return false
}

func clearColorToDriver(c [4]float32) driver.Color {
	clamp := func(v float32) uint8 {
		if v <= 0 {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint8(math.Round(float64(v) * 255))
	}
	return driver.Color{R: clamp(c[0]), G: clamp(c[1]), B: clamp(c[2]), A: clamp(c[3])}
}

func (s *Surface) syncSurfaceBackground() {
	c := s.connPtr.Load()
	if c == nil || c.Host == nil || s.curMeta == nil {
		return
	}
	var want driver.Color
	if s.curMeta.Opaque && s.workScene.ClearColor[3] >= 0.999 {
		want = clearColorToDriver(s.workScene.ClearColor)
	}
	if s.hasLastBg && want == s.lastBg {
		return
	}
	if !s.hasLastBg && want.A != 255 {
		return
	}
	s.lastBg = want
	s.hasLastBg = true
	c.Host.SetBackground(want)
}

// HandleEvent processes a single OS/input SurfaceEvent synchronously in L1.
func (s *Surface) HandleEvent(ev input.SurfaceEvent, now time.Duration) input.EventOutcome {
	rec := probe.Default()
	wantInput := rec != nil && rec.Has(probe.MaskInput)
	var evStart time.Time
	if wantInput {
		evStart = time.Now()
	}
	switch ev.Kind {
	case input.SurfaceFocus, input.SurfaceBlur, input.SurfaceHidden, input.SurfaceShown, input.SurfaceLowMemory, driver.SurfaceMemoryNormal:
	default:
		s.markResidencyActive(now)
	}
	s.pacerMu.Lock()
	if ev.RefreshPeriod > 0 {
		s.pacer.SetRefreshPeriod(ev.RefreshPeriod)
	}
	if now > s.lastPacerNow {
		s.lastPacerNow = now
	}
	s.pacerMu.Unlock()
	switch ev.Kind {
	case input.SurfaceResize:
		w, h, sc := float32(ev.Width), float32(ev.Height), float32(ev.Scale)
		if w <= 0 || h <= 0 {
			if c := s.connPtr.Load(); c != nil && c.Surface != nil {
				sw, sh, ssc := c.Surface.Size()
				if sw > 0 && sh > 0 {
					w, h = float32(sw), float32(sh)
				}
				if sc <= 0 && ssc > 0 {
					sc = float32(ssc)
				}
			}
		}
		if sc <= 0 {
			sc = s.scale
		}
		if w > 0 && h > 0 {
			s.Resize(w, h, sc)
		}
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeHandled, 0, false, false, false, false)
		}
		return input.OutcomeHandled
	case input.SurfaceFocus, input.SurfaceBlur:
		focused := ev.Kind == input.SurfaceFocus
		if !focused {
			s.lastPtrValid = false
			if !s.hasBlurSavedFocus && s.focusedNode != 0 {
				s.blurSavedFocusNode = s.focusedNode
				s.blurSavedFocusGen = s.focusedGen
				s.blurSavedFocusVisible = s.focusVisible
				s.hasBlurSavedFocus = true
			}
		}
		s.setResidencyFocused(focused, now)
		res := s.router.Handle(ev, s.hitIdx, s.workScene.Transforms, s.workScene.Clips, s.DIPViewport())
		if !focused {
			if res.FocusChanged {
				s.focusedNode = s.router.Focused()
				s.focusedGen = 0
			}
			s.focusVisible = false
			if s.curMeta != nil && s.syncInteractiveState() {
				s.dirtyRender = true
				s.wake()
			}
			if res.CursorChanged {
				s.SetCursor(res.Cursor)
			}
		} else if s.hasBlurSavedFocus {
			savedNode, savedGen, savedVis := s.blurSavedFocusNode, s.blurSavedFocusGen, s.blurSavedFocusVisible
			s.hasBlurSavedFocus, s.blurSavedFocusNode, s.blurSavedFocusGen, s.blurSavedFocusVisible = false, 0, 0, false
			if savedNode != 0 && s.focusedNode == 0 {
				s.focusedNode, s.focusedGen, s.focusVisible = savedNode, savedGen, savedVis
				s.router.SetFocused(savedNode, savedGen)
				res.FocusChanged = true
				if s.curMeta != nil && s.syncInteractiveState() {
					s.dirtyRender = true
					s.wake()
				}
			} else if savedNode != 0 && s.focusedNode == savedNode && savedVis && !s.focusVisible {
				s.focusVisible = true
				if s.curMeta != nil && s.syncInteractiveState() {
					s.dirtyRender = true
					s.wake()
				}
			}
		}
		s.pushEvent(Event{Kind: EventKindInput, Input: ev, RouterRes: res})
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeHandled, 0, res.HoverChanged, res.PressChanged, res.FocusChanged, true)
		}
		return input.OutcomeHandled
	case input.SurfaceHidden:
		s.setResidencyHidden(true, now)
	case input.SurfaceShown:
		s.setResidencyHidden(false, now)
	case input.SurfaceLowMemory:
		s.setResidencyLowMemory(true, now)
	case driver.SurfaceMemoryNormal:
		s.setResidencyLowMemory(false, now)
	case input.AccessibilityOn, input.AccessibilityOff:
		on := ev.Kind == input.AccessibilityOn
		s.accessActive.Store(on)
		s.env.AccessibilityOn = on
		if s.onEnvHook != nil {
			s.onEnvHook(s.env, input.EnvAccessibility)
		}
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeHandled, 0, false, false, false, false)
		}
		return input.OutcomeHandled
	case input.KeyPressed:
		s.pushEvent(Event{Kind: EventKindInput, Input: ev})
		out := input.OutcomeHandled
		if s.textInput.Active && input.KeyMayProduceTextInput(ev) {
			out = input.OutcomeTextInput
		}
		if wantInput {
			s.recordProbeInput(ev, evStart, out, 0, false, false, false, true)
		}
		return out
	case input.SurfaceRenew:
		s.handleSurfaceRenew()
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeHandled, 0, false, false, false, false)
		}
		return input.OutcomeHandled
	case input.ViewPress:
		if ev.X == ev.X && ev.Y == ev.Y {
			s.lastPtrX, s.lastPtrY, s.lastPtrValid = ev.X, ev.Y, true
		}
		res := s.router.HandleViewPress(ev.X, ev.Y, s.hitIdx, s.workScene.Transforms, s.workScene.Clips, s.DIPViewport())
		if s.curMeta != nil && (res.HoverChanged || res.PressChanged) {
			if s.syncInteractiveState() {
				s.dirtyRender = true
				s.wake()
			}
		}
		s.pushEvent(Event{Kind: EventKindInput, Input: ev, RouterRes: res})
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeHandled, res.Hit.NodeID, res.HoverChanged, res.PressChanged, false, true)
		}
		return input.OutcomeHandled
	case input.ViewKey, input.ViewTabOut:
		s.pushEvent(Event{Kind: EventKindInput, Input: ev})
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeHandled, 0, false, false, false, true)
		}
		return input.OutcomeHandled
	case input.KeyReleased, input.ModifiersChanged, input.RawKeyPressed, input.RawKeyReleased,
		input.TextInput, input.TextComposition, input.AccessAction, input.SurfaceCommand, input.SurfaceCommandEnabled,
		input.PointerZoom, input.TouchDown, input.TouchMove, input.TouchUp, input.TouchCancel:
		s.pushEvent(Event{Kind: EventKindInput, Input: ev})
	case input.FileDragOver, input.FileDragLeave, input.FileDrop, input.DataDragOver, input.DataDragLeave, input.DataDrop:
		out := s.handleDragEventL1(ev)
		if wantInput {
			s.recordProbeInput(ev, evStart, out, 0, false, false, false, true)
		}
		return out
	case input.PointerScroll:
		if ev.X == ev.X && ev.Y == ev.Y {
			s.lastPtrX, s.lastPtrY, s.lastPtrValid = ev.X, ev.Y, true
		}
		if ev.Mods&input.ModShift != 0 && ev.DX == 0 && ev.DY != 0 {
			ev.DX, ev.DY = ev.DY, 0
		}
		res := s.router.Handle(ev, s.hitIdx, s.workScene.Transforms, s.workScene.Clips, s.DIPViewport())
		if res.ScrollHandled {
			ph, mom := splitScrollPhases(ev)
			if chY := ChannelID(res.ScrollChY); chY.Valid() && (ev.DY != 0 || ph != input.ScrollPhaseNone || mom != input.ScrollPhaseNone) {
				s.bank.ApplyWheelEvent(chY, float32(ev.DY), ev.Precise, ph, mom, now)
			}
			if chX := ChannelID(res.ScrollChX); chX.Valid() && (ev.DX != 0 || ph != input.ScrollPhaseNone || mom != input.ScrollPhaseNone) {
				s.bank.ApplyWheelEvent(chX, float32(ev.DX), ev.Precise, ph, mom, now)
			}
			s.noteScrollFrameEvent(now, ev.ScrollPhase, ev.Momentum, ev.Precise, ev.DX != 0 || ev.DY != 0, false)
			if wantInput {
				s.recordProbeInput(ev, evStart, input.OutcomeHandled, res.ScrollTarget, false, false, false, false)
			}
			return input.OutcomeHandled
		}
		if res.NeedsL2 {
			s.noteScrollFrameEvent(now, ev.ScrollPhase, ev.Momentum, ev.Precise, ev.DX != 0 || ev.DY != 0, true)
			s.pushEvent(Event{Kind: EventKindScroll, NodeID: res.ScrollTarget, NodeGen: res.ScrollGen, Input: ev, RouterRes: res})
			if wantInput {
				s.recordProbeInput(ev, evStart, input.OutcomeHandled, res.ScrollTarget, false, false, false, true)
			}
			return input.OutcomeHandled
		}
	}

	switch ev.Kind {
	case input.PointerMove, input.PointerDown, input.PointerUp, input.PointerCancel, input.PointerLeave, input.PointerLookUp:
		if ev.Kind == input.PointerLeave {
			s.lastPtrValid = false
		} else if ev.Kind != input.PointerCancel && ev.X == ev.X && ev.Y == ev.Y {
			s.lastPtrX, s.lastPtrY, s.lastPtrValid = ev.X, ev.Y, true
		}
		vp := geom.RectF{W: float64(s.width), H: float64(s.height)}
		res := s.router.Handle(ev, s.hitIdx, s.workScene.Transforms, s.workScene.Clips, vp)
		if res.FocusChanged {
			s.focusedNode = s.router.Focused()
			s.focusedGen = 0
			s.focusVisible = false
		}
		if s.curMeta != nil && (res.HoverChanged || res.PressChanged || res.FocusChanged) {
			if s.syncInteractiveState() {
				s.dirtyRender = true
				s.wake()
			}
		}
		if res.CursorChanged {
			s.SetCursor(res.Cursor)
		}
		internalDrag := s.internalDragActive.Load() && (ev.Kind == input.PointerMove || ev.Kind == input.PointerUp)
		attachDropHits := (internalDrag || res.DragExceeded || (ev.Buttons&1 != 0 && len(s.dropTargetByNode) > 0)) &&
			(ev.Kind == input.PointerMove || ev.Kind == input.PointerUp)
		if res.ClickedNode != 0 || res.PressChanged || res.DismissedModal != 0 || res.NeedsL2 || internalDrag || res.DragExceeded || ev.Kind == input.PointerDown || ev.Kind == input.PointerUp {
			kind, nid, ngen := EventKindInput, res.Hit.NodeID, res.Hit.Gen
			if res.ClickedNode != 0 {
				kind, nid, ngen = EventKindClick, res.ClickedNode, res.ClickedGen
			} else if res.DismissedModal != 0 {
				kind, nid, ngen = EventKindModalDismiss, res.DismissedModal, 0
			}
			outEv := Event{Kind: kind, NodeID: nid, NodeGen: ngen, Input: ev, RouterRes: res}
			if attachDropHits {
				var hitsTmp [4]DropHit
				hits := s.HitDropTargets(ev.X, ev.Y, nil, true, hitsTmp[:0])
				outEv.DropHitCount = uint8(min(len(hits), len(outEv.DropHits)))
				copy(outEv.DropHits[:], hits[:outEv.DropHitCount])
			}
			s.pushEvent(outEv)
		}
		if ev.Kind == input.PointerLookUp {
			out := input.OutcomeIgnored
			if res.NeedsL2 {
				out = input.OutcomeHandled
			}
			if wantInput {
				s.recordProbeInput(ev, evStart, out, res.Hit.NodeID, res.HoverChanged, res.PressChanged, res.FocusChanged, res.NeedsL2)
			}
			return out
		}
		if res.HasHit || res.HoverChanged || res.PressChanged || res.FocusChanged || res.CursorChanged || res.NeedsL2 || res.ClickedNode != 0 || internalDrag || res.DragExceeded {
			if wantInput {
				s.recordProbeInput(ev, evStart, input.OutcomeHandled, res.Hit.NodeID, res.HoverChanged, res.PressChanged, res.FocusChanged, res.NeedsL2)
			}
			return input.OutcomeHandled
		}
		if wantInput {
			s.recordProbeInput(ev, evStart, input.OutcomeIgnored, res.Hit.NodeID, res.HoverChanged, res.PressChanged, res.FocusChanged, res.NeedsL2)
		}
	}
	return input.OutcomeIgnored
}

func (s *Surface) syncMotionHint(animating bool) {
	s.motionActive.Store(animating)
	s.pacerMu.Lock()
	s.pacer.SetMotionActive(animating)
	s.pacerMu.Unlock()
	s.rendererMu.Lock()
	if s.renderer != nil && s.lastMotionHint != animating {
		s.lastMotionHint = animating
		if mh, ok := s.renderer.(gpu.MotionHint); ok {
			mh.SetMotionActive(animating)
		}
	}
	s.rendererMu.Unlock()
}
func (s *Surface) noteScrollFrame(now time.Duration, phase input.ScrollPhase) {
	s.noteScrollFrameWithMomentum(now, phase, false)
}
func (s *Surface) noteScrollFrameWithMomentum(now time.Duration, phase input.ScrollPhase, momentum bool) {
	s.noteScrollFrameEvent(now, phase, momentum, false, false, false)
}

const (
	// scrollSnapMomentumGrace keeps ChanScroll pixel snapping deferred across slow
	// macOS trackpad momentum tail gaps (which often reach 90-180ms before
	// NSEventPhaseEnded) so settled text never snaps backwards/forwards mid-tail.
	scrollSnapMomentumGrace = 300 * time.Millisecond
	// scrollSnapFingerLiftGrace bridges finger lift (!Momentum && ScrollPhaseEnded)
	// into macOS momentum start (Momentum && ScrollPhaseBegan) without a 1-frame
	// snap-then-unsnap flash.
	scrollSnapFingerLiftGrace = 80 * time.Millisecond
)

func (s *Surface) scrollSnapRemainingLocked(now time.Duration) time.Duration {
	if s.scrollSnapUntil > 0 && now < s.scrollSnapUntil {
		return s.scrollSnapUntil - now
	}
	s.scrollSnapUntil = 0
	return 0
}

func (s *Surface) noteScrollFrameEvent(now time.Duration, phase input.ScrollPhase, momentum, precise, hasDelta, l2Handled bool) {
	gestureActive := phase == input.ScrollPhaseMayBegin ||
		phase == input.ScrollPhaseBegan ||
		phase == input.ScrollPhaseChanged ||
		(momentum && phase != input.ScrollPhaseEnded && phase != input.ScrollPhaseCancelled) ||
		(phase == input.ScrollPhaseNone && hasDelta && (precise || l2Handled))
	s.pacerMu.Lock()
	s.pacer.NoteScrollGesture(now, gestureActive)
	if now > s.lastPacerNow {
		s.lastPacerNow = now
	}
	scrollActive := s.pacer.ScrollGestureActive(now)
	switch {
	case phase == input.ScrollPhaseCancelled || (momentum && phase == input.ScrollPhaseEnded):
		s.scrollSnapUntil = 0
	case !momentum && phase == input.ScrollPhaseEnded:
		if s.scrollSnapUntil > now {
			if liftEnd := now + scrollSnapFingerLiftGrace; liftEnd < s.scrollSnapUntil {
				s.scrollSnapUntil = liftEnd
			}
		}
	case gestureActive:
		s.scrollSnapUntil = now + scrollSnapMomentumGrace
	}
	snapActive := s.scrollSnapRemainingLocked(now) > 0
	s.pacerMu.Unlock()
	s.bank.SetScrollGestureActive(snapActive)
	s.dirtyRender = true
	// Engage motion hint before calling Request(now) so the first scroll event out of idle
	// returns FramePaced and starts CADisplayLink immediately instead of FrameImmediate.
	s.syncMotionHint(s.motionActive.Load() || scrollActive)
	s.pacerMu.Lock()
	u := s.pacer.Request(now)
	s.pacerMu.Unlock()
	s.requestFrame(u, true)
}
func (s *Surface) pacerNowLocked() time.Duration {
	now := s.lastPacerNow
	if s.hasClockZero {
		if wall := time.Since(s.clockZero); wall > now {
			now = wall
		}
	}
	return now
}
func (s *Surface) requestUrgency() input.FrameUrgency {
	s.pacerMu.Lock()
	u := s.pacer.Request(s.pacerNowLocked())
	s.pacerMu.Unlock()
	return u
}
func (s *Surface) requestDiscreteUrgency() input.FrameUrgency {
	s.pacerMu.Lock()
	u := s.pacer.RequestDiscrete(s.pacerNowLocked())
	s.pacerMu.Unlock()
	return u
}
func (s *Surface) requestFrame(urgency input.FrameUrgency, triggerWakeFn bool) {
	if p := s.wakeFn.Load(); p != nil {
		if triggerWakeFn {
			(*p)()
		}
		return
	}
	if c := s.connPtr.Load(); c != nil && c.Surface != nil {
		c.Surface.RequestFrame(urgency)
	}
}
func (s *Surface) ReadyForPacedFrame() bool {
	if s == nil || !s.hasConn.Load() || (!s.dirtyRender && !s.forceRender && !s.resourceDirty.Load() && !s.motionActive.Load() && !s.bank.HasPendingChanges()) {
		return true
	}
	ready := true
	s.rendererMu.Lock()
	if fw, ok := s.renderer.(gpu.FrameWaiter); ok {
		s.syncReadyWake.Store(false)
		s.inReadyCall.Store(true)
		ready = fw.Ready(s.readyWakeFn)
		s.inReadyCall.Store(false)
	}
	s.rendererMu.Unlock()
	if s.syncReadyWake.Swap(false) {
		s.wakeDrawableFn()
	}
	return ready
}

// AdvanceChannels advances L1 channel clocks, leases, transforms, binds, and hover
// state without rendering, enabling callers (e.g. L2 anchored portals) to inspect
// live transforms and commit adjustments before RenderFrame renders the frame.
func (s *Surface) AdvanceChannels(dt, now time.Duration) AdvanceResult {
	if s == nil {
		return AdvanceResult{}
	}
	rec := probe.Default()
	probeOn := rec != nil && rec.Enabled()
	stepWallStart := time.Now()
	var frameStart, animStart time.Time
	var animDur time.Duration
	if probeOn {
		frameStart = stepWallStart
		animStart = stepWallStart
	}

	hadCommits := s.hasCommitted
	s.hasCommitted = false
	wallDT := dt
	if s.hasLastStepNow && now > s.lastStepNow {
		if d := now - s.lastStepNow; d > wallDT {
			wallDT = d
		}
	}
	s.lastStepNow, s.hasLastStepNow = now, true
	stepDT, wallStepDT := dt, wallDT
	if s.motionPaused {
		if s.motionStepPending > 0 {
			stepDT = s.motionStepPending
			wallStepDT = s.motionStepPending
			s.motionStepPending = 0
		} else {
			stepDT = 0
			wallStepDT = 0
		}
	} else if s.motionScale > 0 && s.motionScale != 1 {
		stepDT = time.Duration(float64(dt) * s.motionScale)
		wallStepDT = time.Duration(float64(wallDT) * s.motionScale)
	}
	_ = s.bank.StepAllWithClock(stepDT, wallStepDT, s.reducedMotion)
	nextWake, hasL1Wake := s.bank.NextWake()
	if s.motionPaused {
		nextWake, hasL1Wake = 0, false
	}
	animating := hasL1Wake && nextWake == 0
	sparseWake := hasL1Wake && nextWake > 0
	s.settledChans = s.bank.TakeSettledChannels(s.settledChans[:0])
	s.pacerMu.Lock()
	if now > s.lastPacerNow {
		s.lastPacerNow = now
	}
	scrollRem := s.pacer.ScrollGestureRemaining(now)
	scrollActive := scrollRem > 0
	snapRem := s.scrollSnapRemainingLocked(now)
	snapActive := snapRem > 0
	s.pacerMu.Unlock()
	s.bank.SetScrollGestureActive(snapActive)
	wakeScrollRem := scrollRem
	if wakeScrollRem == 0 && snapRem > 0 {
		wakeScrollRem = snapRem
	}
	l2FollowUp := s.nextFrameFollowUp
	s.nextFrameFollowUp = false
	motionHint := animating || scrollActive || l2FollowUp
	bankChanged := s.bank.HasPendingChanges()
	if !s.dirtyAccum {
		s.workScene.BeginPoolEpoch(scene.DirtyTrackAll)
		s.workScene.FullPoolDirty = false
		s.workScene.DirtyItemRanges, s.workScene.DirtyGlyphRanges = s.workScene.DirtyItemRanges[:0], s.workScene.DirtyGlyphRanges[:0]
		s.workScene.Patches = s.workScene.Patches[:0]
	}
	resDirty := s.resourceDirty.Swap(false)
	resEpochs := s.snapshotResourceEpochs()
	resEpochsChanged := resDirty || resEpochs != s.lastCacheResEpochs
	if resDirty {
		s.dirty.MarkFull()
		s.dirtyRender = true
	}
	mutated, damage := s.bank.applyMetaToSceneWithResources(s.curMeta, &s.workScene, &s.dirty, false, resEpochs, resEpochsChanged)
	s.lastCacheResEpochs = resEpochs
	xfMutated := s.bank.AnyXFMutated()
	if hadCommits {
		s.store.FlushLocalDamage(&s.workScene, &s.dirty)
	}
	if (hadCommits || xfMutated) && s.lastPtrValid && s.curMeta != nil {
		hres := s.router.RefreshHover(s.lastPtrX, s.lastPtrY, s.hitIdx, s.workScene.Transforms, s.workScene.Clips, s.DIPViewport())
		if hres.HoverChanged {
			if s.syncInteractiveState() {
				s.dirtyRender = true
				_ = s.bank.StepAll(0, s.reducedMotion)
				mut2, dmg2 := s.bank.applyMetaToSceneWithResources(s.curMeta, &s.workScene, &s.dirty, false, resEpochs, false)
				xfMutated = xfMutated || s.bank.AnyXFMutated()
				s.bank.setAnyXFMutated(xfMutated)
				if !s.motionPaused {
					nextWake, hasL1Wake = s.bank.NextWake()
					animating = hasL1Wake && nextWake == 0
					sparseWake = hasL1Wake && nextWake > 0
				}
				motionHint, mutated = animating || scrollActive || l2FollowUp, mutated+mut2
				if dmg2.W > 0 && dmg2.H > 0 {
					damage = unionRectF(damage, dmg2)
				}
				bankChanged = bankChanged || s.bank.HasPendingChanges()
			}
			s.pushEvent(Event{Kind: EventKindHoverRefresh, NodeID: hres.Hit.NodeID, NodeGen: hres.Hit.Gen, Input: input.SurfaceEvent{Kind: input.PointerMove, X: s.lastPtrX, Y: s.lastPtrY, Timestamp: now}, RouterRes: hres})
		}
		if hres.CursorChanged {
			s.SetCursor(hres.Cursor)
		}
	}
	if hadCommits || xfMutated {
		s.accessBoundsDirty = true
	}
	if hadCommits || bankChanged || mutated > 0 || damage.W > 0 || resDirty {
		// Preserve dirty pool ranges and patches across any inter-phase CommitScene
		// (e.g. syncAnchoredPortals) executed between AdvanceChannels and RenderFrame.
		s.dirtyAccum = true
	}
	if probeOn {
		animDur = time.Since(animStart)
	}
	s.pendingStep = pendingFrameStep{
		valid:         true,
		probeOn:       probeOn,
		stepWallStart: stepWallStart,
		frameStart:    frameStart,
		animDur:       animDur,
		hadCommits:    hadCommits,
		animating:     animating,
		sparseWake:    sparseWake,
		nextWake:      nextWake,
		scrollRem:     wakeScrollRem,
		scrollActive:  scrollActive,
		l2FollowUp:    l2FollowUp,
		motionHint:    motionHint,
		bankChanged:   bankChanged,
		mutated:       mutated,
		damage:        damage,
		xfMutated:     xfMutated,
	}
	return AdvanceResult{
		XFMutated:  xfMutated,
		Animating:  animating,
		SparseWake: sparseWake,
		NextWake:   nextWake,
	}
}

// RenderFrame renders the scene state prepared by AdvanceChannels (or runs a 0-dt
// AdvanceChannels first if called standalone), skipping GPU work when idle.
func (s *Surface) RenderFrame(now time.Duration) (rendered bool, err error) {
	if s == nil {
		return false, nil
	}
	if !s.pendingStep.valid {
		s.AdvanceChannels(0, now)
	}
	ps := s.pendingStep
	s.pendingStep = pendingFrameStep{}

	if s.nextFrameFollowUp {
		ps.l2FollowUp = true
		s.nextFrameFollowUp = false
		ps.motionHint = ps.animating || ps.scrollActive || ps.l2FollowUp
	}
	// Apply any inter-phase CommitScene (e.g. syncAnchoredPortals), resource invalidation,
	// or channel update performed between AdvanceChannels and RenderFrame.
	if s.hasCommitted || s.resourceDirty.Load() || s.bank.HasPendingChanges() {
		postCommit := s.hasCommitted
		s.hasCommitted = false
		ps.hadCommits = ps.hadCommits || postCommit
		resDirty := s.resourceDirty.Swap(false)
		resEpochs := s.snapshotResourceEpochs()
		resEpochsChanged := resDirty || resEpochs != s.lastCacheResEpochs
		if resDirty {
			s.dirty.MarkFull()
			s.dirtyRender = true
		}
		ps.bankChanged = ps.bankChanged || s.bank.HasPendingChanges()
		mut2, dmg2 := s.bank.applyMetaToSceneWithResources(s.curMeta, &s.workScene, &s.dirty, false, resEpochs, resEpochsChanged)
		s.lastCacheResEpochs = resEpochs
		ps.mutated += mut2
		if dmg2.W > 0 && dmg2.H > 0 {
			ps.damage = unionRectF(ps.damage, dmg2)
		}
		ps.xfMutated = ps.xfMutated || s.bank.AnyXFMutated()
		s.bank.setAnyXFMutated(ps.xfMutated)
		if postCommit {
			s.store.FlushLocalDamage(&s.workScene, &s.dirty)
			s.accessBoundsDirty = true
			if s.lastPtrValid && s.curMeta != nil {
				hres := s.router.RefreshHover(s.lastPtrX, s.lastPtrY, s.hitIdx, s.workScene.Transforms, s.workScene.Clips, s.DIPViewport())
				if hres.HoverChanged {
					if s.syncInteractiveState() {
						s.dirtyRender = true
						_ = s.bank.StepAll(0, s.reducedMotion)
						mut3, dmg3 := s.bank.applyMetaToSceneWithResources(s.curMeta, &s.workScene, &s.dirty, false, resEpochs, false)
						ps.xfMutated = ps.xfMutated || s.bank.AnyXFMutated()
						s.bank.setAnyXFMutated(ps.xfMutated)
						ps.mutated += mut3
						if dmg3.W > 0 && dmg3.H > 0 {
							ps.damage = unionRectF(ps.damage, dmg3)
						}
						ps.bankChanged = ps.bankChanged || s.bank.HasPendingChanges()
					}
					s.pushEvent(Event{Kind: EventKindHoverRefresh, NodeID: hres.Hit.NodeID, NodeGen: hres.Hit.Gen, Input: input.SurfaceEvent{Kind: input.PointerMove, X: s.lastPtrX, Y: s.lastPtrY, Timestamp: now}, RouterRes: hres})
				}
				if hres.CursorChanged {
					s.SetCursor(hres.Cursor)
				}
			}
		}
		if !s.motionPaused {
			nextWake, hasL1Wake := s.bank.NextWake()
			ps.nextWake = nextWake
			ps.animating = hasL1Wake && nextWake == 0
			ps.sparseWake = hasL1Wake && nextWake > 0
			ps.motionHint = ps.animating || ps.scrollActive || ps.l2FollowUp
		}
	}

	probeOn := ps.probeOn
	stepWallStart := ps.stepWallStart
	frameStart := ps.frameStart
	animDur := ps.animDur
	hadCommits := ps.hadCommits
	animating := ps.animating
	sparseWake := ps.sparseWake
	nextWake := ps.nextWake
	scrollRem := ps.scrollRem
	l2FollowUp := ps.l2FollowUp
	motionHint := ps.motionHint
	bankChanged := ps.bankChanged
	mutated := ps.mutated
	damage := ps.damage
	var compileDur, renderDur, presentDur, accessDur time.Duration

	if !s.dirtyRender && !bankChanged && mutated == 0 && damage.W <= 0 && !s.forceRender {
		s.dirtyAccum = false
		s.IdleSkips++
		s.syncMotionHint(motionHint)
		if animating || l2FollowUp || s.bank.HasPendingChanges() {
			s.stopSparseWakeTimer()
			s.requestFrame(input.FramePaced, l2FollowUp || s.bank.HasPendingChanges() || s.bank.HasImmediateMotion())
		} else {
			if wakeDelay := s.effectiveSparseWakeDelay(sparseWake, nextWake, scrollRem); wakeDelay > 0 {
				s.armSparseWakeTimerWall(wakeDelay)
			} else {
				s.stopSparseWakeTimer()
			}
			if s.pendingAccessFlush || !s.accessActive.Load() {
				s.syncAccess(now, false)
			}
			s.applyResidency(now)
		}
		s.flushSettledEvents()
		return false, nil
	}
	s.pacerMu.Lock()
	s.pacer.BeginFrame(now, 0)
	s.pacerMu.Unlock()
	s.syncMotionHint(motionHint)
	wakeSeqAtRender := s.wakeSeq.Load()
	s.dirtyRender, s.forceRender = false, false
	scheduleFollowUp := func(retry bool) {
		resDirty := s.resourceDirty.Load()
		if animating || l2FollowUp || s.dirtyRender || resDirty || s.bank.HasPendingChanges() || retry {
			s.stopSparseWakeTimer()
			u := s.requestUrgency()
			if animating || l2FollowUp {
				u = input.FramePaced
			}
			s.requestFrame(u, l2FollowUp || s.dirtyRender || resDirty || s.bank.HasPendingChanges() || retry || s.bank.HasImmediateMotion())
		} else if wakeDelay := s.effectiveSparseWakeDelay(sparseWake, nextWake, scrollRem); wakeDelay > 0 {
			s.armSparseWakeTimerWall(wakeDelay)
		} else {
			s.stopSparseWakeTimer()
		}
	}
	s.resolveNativeViews()
	s.syncSurfaceOpaqueBeforeRender()
	s.rendererMu.Lock()
	hasRenderer := s.renderer != nil
	s.rendererMu.Unlock()
	if hasRenderer && s.curMeta != nil {
		if s.hasConn.Load() && !s.firstPresented && !s.layoutMatchesSurface() {
			s.dirtyRender = true
			s.dirtyAccum = true
			s.requestFrame(s.requestUrgency(), true)
			s.pacerMu.Lock()
			s.pacer.EndFrame(now + time.Since(stepWallStart))
			s.pacerMu.Unlock()
			s.flushSettledEvents()
			return false, nil
		}
		if compileDur, renderDur, presentDur, err = s.renderCurrentTimed(probeOn); err != nil {
			skipped := errors.Is(err, gpu.ErrFrameSkipped)
			if !skipped {
				s.rendererMu.Lock()
				canSWFallback := !s.firstPresented && s.renderer != nil && s.renderer.Caps().Backend != gpu.BackendSoftware
				s.rendererMu.Unlock()
				if c := s.connPtr.Load(); canSWFallback && c != nil && c.Surface != nil {
					log.Warn("first frame failed; using software rendering", "error", err)
					s.rendererMu.Lock()
					old, wasOwned := s.renderer, s.ownedRenderer
					s.rendererMu.Unlock()
					sw := newSoftwareHostRenderer(c.Surface)
					if s.width > 0 && s.height > 0 {
						_ = sw.Resize(max(int(math.Round(float64(s.width*s.scale))), 1), max(int(math.Round(float64(s.height*s.scale))), 1), s.scale)
					}
					s.setRenderer(sw, true)
					if old != nil && !wasOwned {
						old.Destroy()
					}
					s.dirty.MarkFull()
					if compileDur, renderDur, presentDur, err = s.renderCurrentTimed(probeOn); err == nil {
						goto frameRendered
					}
					log.Error("software fallback frame failed", "error", err)
				} else {
					log.Error("frame rendering failed", "error", err)
				}
			}
			if skipped {
				s.dirtyRender = true
				s.dirtyAccum = true
			} else {
				s.dirtyAccum = false
			}
			s.pacerMu.Lock()
			s.pacer.EndFrame(now + time.Since(stepWallStart))
			s.pacerMu.Unlock()
			scheduleFollowUp(skipped)
			s.flushSettledEvents()
			return false, err
		}
	}
frameRendered:
	s.renderedWakeSeq.Store(wakeSeqAtRender)
	s.dirtyAccum = false
	s.FramesRendered++
	s.pacerMu.Lock()
	s.pacer.EndFrame(now + time.Since(stepWallStart))
	s.pacerMu.Unlock()
	var accessStart time.Time
	if probeOn {
		accessStart = time.Now()
	}
	s.syncPlatformAndViewports(now, motionHint)
	s.flushSettledEvents()
	s.recoverResidencyOnVisibleRender(now)
	if probeOn {
		accessDur = time.Since(accessStart)
		s.recordProbeStepFrame(now, frameStart, animDur, compileDur, renderDur, presentDur, accessDur, hadCommits, bankChanged, mutated, damage)
	}
	scheduleFollowUp(false)
	return true, nil
}

// StepFrame executes one L1 frame tick, skipping all GPU work when completely idle.
func (s *Surface) StepFrame(dt, now time.Duration) (rendered bool, err error) {
	s.AdvanceChannels(dt, now)
	return s.RenderFrame(now)
}
func (s *Surface) layoutMatchesSurface() bool {
	if s.curMeta == nil {
		return false
	}
	if s.workScene.LayoutWidth <= 0 || s.workScene.LayoutHeight <= 0 {
		return true
	}
	return math.Abs(float64(s.workScene.LayoutWidth-s.width)) <= 1 && math.Abs(float64(s.workScene.LayoutHeight-s.height)) <= 1 && math.Abs(float64(s.workScene.Scale-s.scale)) <= 0.01
}

func (s *Surface) SetEventSink(fn func(Event)) {
	if s != nil {
		s.eventSink = fn
	}
}
func (s *Surface) SetViewportNeedSink(fn func(ViewportNeed)) {
	if s != nil {
		s.viewportNeedSink = fn
	}
}
func (s *Surface) DrainEvents(dst []Event) []Event {
	if len(s.events) == 0 {
		return dst
	}
	dst = append(dst, s.events...)
	clear(s.events)
	s.events = s.events[:0]
	return dst
}
func (s *Surface) DrainViewportNeeds(dst []ViewportNeed) []ViewportNeed {
	if len(s.vpPending) == 0 {
		return dst
	}
	dst = append(dst, s.vpPending...)
	s.vpPending = s.vpPending[:0]
	return dst
}
func (s *Surface) CommitDirtyRects(bufferAge uint32, dst []geom.RectF) (rects []geom.RectF, areaFrac float32, full bool) {
	s.store.FlushLocalDamage(&s.workScene, &s.dirty)
	return s.dirty.CommitAndResolve(bufferAge, dst)
}

// ResolveDirtyRects flushes queued local damage and resolves dirty rects for bufferAge
// without advancing the DirtyGrid ring; pair with CommitDirty after Present succeeds.
func (s *Surface) ResolveDirtyRects(bufferAge uint32, dst []geom.RectF) (rects []geom.RectF, areaFrac float32, full bool) {
	if s == nil {
		return dst[:0], 1.0, true
	}
	s.store.FlushLocalDamage(&s.workScene, &s.dirty)
	return s.dirty.Resolve(bufferAge, dst)
}

// CommitDirty advances pending DirtyGrid damage into the swapchain history ring.
func (s *Surface) CommitDirty() {
	if s != nil {
		s.dirty.Commit()
	}
}

// MarkFrameSkipped restores dirtyRender and dirtyAccum after an external renderer
// (such as OffscreenView) receives gpu.ErrFrameSkipped so the next StepFrame retries
// rendering without losing pending WorkScene patches or dirty pool ranges.
func (s *Surface) MarkFrameSkipped() {
	if s == nil {
		return
	}
	s.dirtyRender = true
	s.dirtyAccum = true
}

// MotionActive reports whether continuous scroll/spring/animation motion is active on s.
func (s *Surface) MotionActive() bool { return s != nil && s.motionActive.Load() }

func (s *Surface) renderCurrentTimed(measure bool) (compileDur, renderDur, presentDur time.Duration, err error) {
	res := s.ResolvedResources()
	s.rendererMu.Lock()
	if s.renderer == nil {
		s.rendererMu.Unlock()
		return 0, 0, 0, nil
	}
	scrubbing := s.dev != nil && s.dev.scrubActive
	sc := &s.workScene
	if scrubbing {
		sc = &s.dev.scrubScene
	}
	age := s.renderer.BufferAge()
	s.lastBufferAge = age
	if age > 0 {
		s.bufferAgeHits++
	}
	var areaFrac float32 = 1
	if !scrubbing {
		var rects []geom.RectF
		rects, areaFrac, _ = s.dirty.Resolve(age, s.dirtyRects[:0])
		s.dirtyRects = rects
		if s.dev != nil {
			s.dev.mu.Lock()
			s.dev.lastAreaFrac = areaFrac
			s.dev.mu.Unlock()
		}
		sc.DirtyRects = append(sc.DirtyRects[:0], rects...)
	} else {
		sc.DirtyRects = nil
		sc.FullPoolDirty = true
	}
	caps := s.renderer.Caps()
	cull := SelectSceneCullMode(caps, sc, areaFrac, s.motionActive.Load())
	vp := geom.RectF{W: float64(s.width), H: float64(s.height)}
	var t0 time.Time
	if measure {
		t0 = time.Now()
	}
	s.rdg.Compile(sc, caps, cull, vp, &s.plan)
	if measure {
		compileDur = time.Since(t0)
		t0 = time.Now()
	}

	if !scrubbing {
		if devR, ok := s.renderer.(interface{ SetDevItemToNode([]uint64) }); ok && s.curMeta != nil {
			devR.SetDevItemToNode(s.curMeta.DevItemToNode)
		}
	}
	recoverDeviceLost := func(forceSoftware bool) (gpu.FrameStats, error) {
		s.DeviceLostCount++
		sc.Patches = sc.Patches[:0]
		s.dirty.MarkFull()
		sc.FullPoolDirty = true
		sc.DirtyRects = sc.DirtyRects[:0]
		s.recreateHostRendererLocked(forceSoftware)
		if s.renderer == nil {
			return gpu.FrameStats{}, ErrDeviceLost
		}
		recCull := SelectSceneCullMode(s.renderer.Caps(), sc, 1.0, s.motionActive.Load())
		s.rdg.Compile(sc, s.renderer.Caps(), recCull, vp, &s.plan)
		return s.renderer.Render(sc, &s.plan, res)
	}
	stats, err := s.renderer.Render(sc, &s.plan, res)
	if err != nil {
		if errors.Is(err, ErrDeviceLost) {
			stats, err = recoverDeviceLost(false)
			if errors.Is(err, ErrDeviceLost) && s.renderer != nil && s.renderer.Caps().Backend != gpu.BackendSoftware {
				if conn := s.connPtr.Load(); conn != nil && canRecreateHostRenderer(conn.Surface) {
					stats, err = recoverDeviceLost(true)
				}
			}
		}
		if err != nil {
			s.rendererMu.Unlock()
			return compileDur, renderDur, presentDur, err
		}
	}
	if measure {
		renderDur = time.Since(t0)
		t0 = time.Now()
	}
	if err = s.renderer.Present(); err != nil {
		if errors.Is(err, ErrDeviceLost) {
			if stats, err = recoverDeviceLost(false); err == nil {
				err = s.renderer.Present()
			}
			if errors.Is(err, ErrDeviceLost) && s.renderer != nil && s.renderer.Caps().Backend != gpu.BackendSoftware {
				if conn := s.connPtr.Load(); conn != nil && canRecreateHostRenderer(conn.Surface) {
					if stats, err = recoverDeviceLost(true); err == nil {
						err = s.renderer.Present()
					}
				}
			}
		}
		if err != nil {
			s.rendererMu.Unlock()
			return compileDur, renderDur, presentDur, err
		}
	}
	s.rendererMu.Unlock()
	if measure {
		presentDur = time.Since(t0)
	}
	if !scrubbing {
		s.dirty.Commit()
		if s.dev != nil && s.dev.xray != nil && s.dev.xray.Armed() {
			s.dev.xray.MaybeCapture(s.FramesRendered+1, s.lastStepNow.Nanoseconds(), s.plan.CullMode, &s.workScene, s.workSceneDevNodes(), &s.plan, time.Now().UnixNano())
		}
	}
	s.RecordFrameStats(stats)
	if !s.firstPresented {
		s.firstPresented = true
		if c := s.connPtr.Load(); c != nil && c.Ready != nil {
			c.Ready()
		}
	}
	return compileDur, renderDur, presentDur, nil
}

func (s *Surface) syncPlatformAndViewports(now time.Duration, scrollOrMotion bool) {
	if s.curMeta != nil {
		s.vpNeeds = s.bank.ViewportNeedsMeta(s.curMeta, s.vpNeeds[:0])
		for _, n := range s.vpNeeds {
			s.pushViewportNeed(n)
		}
	}
	s.syncPlacedViews()
	s.syncSurfaceOpaqueAfterPlace()
	c := s.connPtr.Load()
	if c == nil {
		return
	}
	s.syncSurfaceBackground()
	if c.SyncCompositor != nil {
		if len(s.workScene.CompositorLayers) > 0 {
			var clipIdxs []int32
			if s.curMeta != nil {
				clipIdxs = s.curMeta.CompositorClips
			}
			s.compScratch = s.projectCompositorLayers(s.compScratch[:0], s.workScene.CompositorLayers, clipIdxs)
			c.SyncCompositor(s.compScratch)
			s.hadCompSync = true
		} else if s.hadCompSync {
			c.SyncCompositor(nil)
			s.hadCompSync = false
		}
	}
	if c.SyncOverlays != nil && s.curMeta != nil {
		if len(s.curMeta.DriverOverlays) > 0 {
			s.ovScratch = s.projectDriverOverlays(s.ovScratch[:0], s.curMeta.DriverOverlays)
			if !s.hadOvSync || !driverOverlaysEqual(s.lastOvSynced, s.ovScratch) {
				if c.SyncOverlays(s.ovScratch) {
					s.saveLastOverlays(s.ovScratch)
					s.hadOvSync = true
				} else {
					s.lastOvSynced = s.lastOvSynced[:0]
					s.lastOvAnims = s.lastOvAnims[:0]
					s.hadOvSync = false
				}
			}
		} else if s.hadOvSync {
			c.SyncOverlays(nil)
			s.lastOvSynced = s.lastOvSynced[:0]
			s.lastOvAnims = s.lastOvAnims[:0]
			s.hadOvSync = false
		}
	}
	s.syncAccess(now, scrollOrMotion)
}

func (s *Surface) saveLastOverlays(src []scene.DriverOverlayLayer) {
	s.lastOvSynced = append(s.lastOvSynced[:0], src...)
	s.lastOvAnims = s.lastOvAnims[:0]
	for _, ov := range src {
		s.lastOvAnims = append(s.lastOvAnims, ov.Anims...)
	}
	off := 0
	for i := range s.lastOvSynced {
		n := len(s.lastOvSynced[i].Anims)
		if n > 0 {
			s.lastOvSynced[i].Anims = s.lastOvAnims[off : off+n : off+n]
			off += n
		} else {
			s.lastOvSynced[i].Anims = nil
		}
	}
}

func (s *Surface) projectRectXF(xfIdx uint16, r geom.RectF) geom.RectF {
	if xfIdx != 0 && int(xfIdx) < len(s.workScene.Transforms) {
		if pr, ok := scene.ProjectRectH(s.workScene.Transforms[xfIdx], r); ok {
			return pr
		}
	}
	return r
}
func (s *Surface) projectClipChain(clipIdx int32) (geom.RectF, bool) {
	if clipIdx < 0 || int(clipIdx) >= len(s.workScene.Clips) {
		return geom.RectF{}, false
	}
	var out geom.RectF
	has := false
	for ci, steps := clipIdx, 0; ci >= 0 && int(ci) < len(s.workScene.Clips) && steps < 64; steps++ {
		cn := s.workScene.Clips[ci]
		cr := geom.RectF{X: float64(cn.Rect[0]), Y: float64(cn.Rect[1]), W: float64(cn.Rect[2]), H: float64(cn.Rect[3])}
		pr := s.projectRectXF(uint16(cn.XFIdx), cr)
		if !has {
			out, has = pr, true
		} else {
			x0, y0 := max(out.X, pr.X), max(out.Y, pr.Y)
			x1, y1 := min(out.X+out.W, pr.X+pr.W), min(out.Y+out.H, pr.Y+pr.H)
			out = geom.RectF{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)}
		}
		if cn.ParentIdx == ci {
			break
		}
		ci = cn.ParentIdx
	}
	return out, has
}
func (s *Surface) projectCompositorLayers(dst []scene.CompositorLayer, src []scene.CompositorLayer, clipIdxs []int32) []scene.CompositorLayer {
	for i, cl := range src {
		cl.Rect = s.projectRectXF(cl.XFIdx, cl.Rect)
		clipIdx := int32(scene.ClipNone)
		if i < len(clipIdxs) {
			clipIdx = clipIdxs[i]
		}
		if worldClip, ok := s.projectClipChain(clipIdx); ok {
			cl.Flags |= scene.CompositorFlagClipped
			cl.Clip = worldClip
		} else if cl.Flags&scene.CompositorFlagClipped != 0 {
			cl.Clip = s.projectRectXF(cl.XFIdx, cl.Clip)
		}
		dst = append(dst, cl)
	}
	return dst
}
func (s *Surface) projectDriverOverlays(dst []scene.DriverOverlayLayer, src []scene.DriverOverlayLayer) []scene.DriverOverlayLayer {
	for _, ov := range src {
		ov.Rect = s.projectRectXF(ov.XFIdx, ov.Rect)
		if ov.HasClip {
			ov.ClipRect = s.projectRectXF(ov.XFIdx, ov.ClipRect)
		}
		dst = append(dst, ov)
	}
	return dst
}
func (s *Surface) syncAccess(now time.Duration, scrollOrMotion bool) {
	c := s.connPtr.Load()
	if c == nil || c.Surface == nil {
		return
	}
	if !s.accessActive.Load() {
		s.hasAccessFlushed, s.pendingAccessFlush = false, false
		s.access.flush(false, c.Surface)
		return
	}
	if scrollOrMotion && s.hasAccessFlushed && now-s.lastAccessFlush < 100*time.Millisecond {
		s.pendingAccessFlush = true
		return
	}
	s.refreshAccessBounds()
	s.access.flush(true, c.Surface)
	s.hasAccessFlushed, s.pendingAccessFlush, s.lastAccessFlush = true, false, now
}

type residencyTimerOp struct {
	cancelHost driver.IdleTimerHost
	schedHost  driver.IdleTimerHost
	delay      time.Duration
	gen        uint64
}

func (op residencyTimerOp) run(s *Surface) {
	if op.cancelHost != nil && op.cancelHost != op.schedHost {
		op.cancelHost.CancelIdleTimer()
	}
	if op.schedHost != nil {
		gen := op.gen
		op.schedHost.ScheduleIdleTimer(op.delay, func() { s.evalResidencyWall(gen, true, true) })
	}
}

func (s *Surface) idleTimerHost() driver.IdleTimerHost {
	if conn := s.connPtr.Load(); conn != nil && conn.Surface != nil {
		if h, ok := conn.Surface.(driver.IdleTimerHost); ok {
			return h
		}
	}
	return nil
}

func (s *Surface) stopResidencyTimerLocked() driver.IdleTimerHost {
	s.residencyGen++
	if s.residencyTimer != nil {
		s.residencyTimer.Stop()
		s.residencyTimer = nil
	}
	cancelHost := s.residencyHostTimer
	s.residencyHostTimer = nil
	s.residencyArmed = false
	return cancelHost
}
func (s *Surface) stopResidencyTimer() {
	if s != nil {
		s.residencyMu.Lock()
		cancelHost := s.stopResidencyTimerLocked()
		s.residencyMu.Unlock()
		if cancelHost != nil {
			cancelHost.CancelIdleTimer()
		}
	}
}

// StopResidencyTimer cancels any armed background residency idle timer on s.
func (s *Surface) StopResidencyTimer() { s.stopResidencyTimer() }

func (s *Surface) stopSparseWakeTimer() {
	if s == nil {
		return
	}
	s.sparseWakeMu.Lock()
	s.sparseWakeGen++
	if s.sparseWakeTimer != nil {
		s.sparseWakeTimer.Stop()
		s.sparseWakeTimer = nil
	}
	s.sparseWakeMu.Unlock()
}

func (s *Surface) effectiveSparseWakeDelay(sparseWake bool, nextWake, scrollRem time.Duration) time.Duration {
	var delay time.Duration
	if sparseWake && nextWake > 0 {
		d := nextWake
		if s.motionScale > 0 && s.motionScale != 1 {
			d = time.Duration(float64(d) / s.motionScale)
			if d < time.Millisecond {
				d = time.Millisecond
			}
		}
		delay = d
	}
	if scrollRem > 0 {
		// Scroll gesture grace expiry is unscaled wall-clock pacer time; never scale by
		// motionScale or suppress when motionPaused so motionActive cannot stick true.
		scrollDelay := scrollRem + time.Millisecond
		if delay == 0 || scrollDelay < delay {
			delay = scrollDelay
		}
	}
	return delay
}

func (s *Surface) armSparseWakeTimer(delay time.Duration) {
	if s == nil || delay <= 0 || !s.hasConn.Load() {
		s.stopSparseWakeTimer()
		return
	}
	if s.motionScale > 0 && s.motionScale != 1 {
		delay = time.Duration(float64(delay) / s.motionScale)
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
	}
	s.armSparseWakeTimerWall(delay)
}

func (s *Surface) armSparseWakeTimerWall(delay time.Duration) {
	if s == nil || delay <= 0 || !s.hasConn.Load() {
		s.stopSparseWakeTimer()
		return
	}
	s.sparseWakeMu.Lock()
	s.sparseWakeGen++
	gen := s.sparseWakeGen
	if s.sparseWakeTimer != nil {
		s.sparseWakeTimer.Stop()
	}
	s.sparseWakeTimer = time.AfterFunc(delay, func() { s.onSparseWakeTimer(gen) })
	s.sparseWakeMu.Unlock()
}

func (s *Surface) onSparseWakeTimer(gen uint64) {
	s.sparseWakeMu.Lock()
	match := gen == s.sparseWakeGen && s.hasConn.Load()
	if match {
		s.sparseWakeTimer = nil
	}
	s.sparseWakeMu.Unlock()
	if match {
		s.wake()
	}
}
func (s *Surface) armResidencyTimerLocked(now, nextCheck time.Duration, forceReset bool) residencyTimerOp {
	if s.residencyDestroyed || s.residencyRenderer == nil || nextCheck <= 0 {
		return residencyTimerOp{cancelHost: s.stopResidencyTimerLocked()}
	}
	s.residencyAnchorNow, s.residencyAnchorWall = now, time.Now()
	deadline := now + nextCheck
	idleHost := s.idleTimerHost()
	active := s.residencyTimer != nil || (idleHost != nil && s.residencyHostTimer == idleHost)
	if !forceReset && s.residencyArmed && active && s.residencyDeadline <= deadline {
		return residencyTimerOp{}
	}
	s.residencyGen++
	gen := s.residencyGen
	s.residencyDeadline, s.residencyArmed = deadline, true
	if s.residencyTimer != nil {
		s.residencyTimer.Stop()
		s.residencyTimer = nil
	}
	prevHost := s.residencyHostTimer
	if idleHost != nil {
		s.residencyHostTimer = idleHost
		return residencyTimerOp{cancelHost: prevHost, schedHost: idleHost, delay: nextCheck, gen: gen}
	}
	s.residencyHostTimer = nil
	s.residencyTimer = time.AfterFunc(nextCheck, func() { s.onResidencyTimer(gen) })
	return residencyTimerOp{cancelHost: prevHost}
}
func (s *Surface) applyResidencyTier(r gpu.Renderer, tier gpu.ResidencyTier, allowHost bool) {
	s.rendererMu.Lock()
	s.residencyMu.Lock()
	apply := !s.residencyDestroyed && s.residencyRenderer == r && s.residency.Tier() == tier && s.appliedResidency != tier
	if apply {
		s.appliedResidency = tier
	}
	s.residencyMu.Unlock()
	if apply {
		if r != nil {
			r.SetResidency(tier)
		}
		if allowHost {
			if conn := s.connPtr.Load(); conn != nil && conn.Surface != nil {
				if rh, ok := conn.Surface.(driver.RenderHost); ok {
					rh.SetResidency(driver.ResidencyTier(tier))
				}
			}
		}
	}
	s.rendererMu.Unlock()
}
func (s *Surface) updateResidency(now time.Duration, forceReset bool, eval func(*pacing.Residency) (gpu.ResidencyTier, time.Duration, bool)) {
	s.residencyMu.Lock()
	if s.residencyDestroyed {
		s.residencyMu.Unlock()
		return
	}
	tier, nextCheck, _ := eval(&s.residency)
	timerOp := s.armResidencyTimerLocked(now, nextCheck, forceReset)
	r, needApply := s.residencyRenderer, tier != s.appliedResidency && (s.residencyRenderer != nil || s.hasConn.Load())
	s.residencyMu.Unlock()
	timerOp.run(s)
	if needApply {
		s.applyResidencyTier(r, tier, true)
	}
}
func (s *Surface) markResidencyActive(now time.Duration) {
	s.updateResidency(now, false, func(r *pacing.Residency) (gpu.ResidencyTier, time.Duration, bool) { return r.MarkActive(now) })
}
func (s *Surface) recoverResidencyOnVisibleRender(now time.Duration) {
	s.updateResidency(now, false, func(r *pacing.Residency) (gpu.ResidencyTier, time.Duration, bool) {
		if r.LowMemory() && !r.Hidden() {
			_, _, _ = r.SetLowMemory(false, now)
		}
		return r.MarkActive(now)
	})
}
func (s *Surface) setResidencyFocused(focused bool, now time.Duration) {
	s.updateResidency(now, true, func(r *pacing.Residency) (gpu.ResidencyTier, time.Duration, bool) { return r.SetFocused(focused, now) })
}
func (s *Surface) setResidencyHidden(hidden bool, now time.Duration) {
	s.updateResidency(now, true, func(r *pacing.Residency) (gpu.ResidencyTier, time.Duration, bool) { return r.SetHidden(hidden, now) })
}
func (s *Surface) setResidencyLowMemory(low bool, now time.Duration) {
	s.updateResidency(now, true, func(r *pacing.Residency) (gpu.ResidencyTier, time.Duration, bool) { return r.SetLowMemory(low, now) })
}
func (s *Surface) applyResidency(now time.Duration) {
	s.updateResidency(now, false, func(r *pacing.Residency) (gpu.ResidencyTier, time.Duration, bool) { return r.Eval(now) })
}
func storeAtomicMaxUint64(dst *atomic.Uint64, v uint64) {
	for {
		cur := dst.Load()
		if v <= cur {
			return
		}
		if dst.CompareAndSwap(cur, v) {
			return
		}
	}
}
func (s *Surface) onResidencyTimer(gen uint64) {
	storeAtomicMaxUint64(&s.residencyFiredGen, gen)
	if conn := s.connPtr.Load(); conn != nil && conn.Post != nil {
		if s.residencyPosted.CompareAndSwap(false, true) {
			conn.Post(func() { s.residencyPosted.Store(false); s.evalResidencyWall(0, false, true) })
		}
		return
	}
	// time.AfterFunc runs off the main thread; skip driver.RenderHost.SetResidency when conn.Post is nil.
	s.evalResidencyWall(gen, true, false)
}
func (s *Surface) evalResidencyWall(gen uint64, checkGen, allowHost bool) {
	s.residencyMu.Lock()
	if s.residencyDestroyed || !s.residencyArmed || (checkGen && gen != s.residencyGen) {
		s.residencyMu.Unlock()
		return
	}
	now := s.residencyAnchorNow + time.Since(s.residencyAnchorWall)
	if !checkGen && now < s.residencyDeadline {
		if s.residencyFiredGen.Load() < s.residencyGen {
			// Newer future timer is still armed and has not fired yet; preserve it.
			s.residencyMu.Unlock()
			return
		}
		// Latest timer fired slightly early due to timer jitter; re-arm for remaining delay.
		rem := s.residencyDeadline - now
		timerOp := s.armResidencyTimerLocked(now, rem, true)
		s.residencyMu.Unlock()
		timerOp.run(s)
		return
	}
	if s.residencyTimer != nil {
		s.residencyTimer.Stop()
		s.residencyTimer = nil
	}
	prevHost := s.residencyHostTimer
	s.residencyArmed, s.residencyHostTimer = false, nil
	tier, nextCheck, _ := s.residency.Eval(now)
	timerOp := s.armResidencyTimerLocked(now, nextCheck, true)
	if timerOp.cancelHost == nil && prevHost != nil && prevHost != timerOp.schedHost {
		timerOp.cancelHost = prevHost
	}
	r, needApply := s.residencyRenderer, tier != s.appliedResidency && (s.residencyRenderer != nil || (allowHost && s.hasConn.Load()))
	s.residencyMu.Unlock()
	timerOp.run(s)
	if needApply {
		s.applyResidencyTier(r, tier, allowHost)
	}
}
func (s *Surface) pushEvent(ev Event) {
	if s.eventSink != nil {
		s.eventSink(ev)
		return
	}
	s.events = append(s.events, ev)
}
func (s *Surface) pushViewportNeed(vp ViewportNeed) {
	if s.viewportNeedSink != nil {
		s.viewportNeedSink(vp)
		return
	}
	s.vpPending = append(s.vpPending, vp)
}
func (s *Surface) flushSettledEvents() {
	for _, ch := range s.settledChans {
		s.pushEvent(Event{Kind: EventKindChannelSettled, Channel: ch})
	}
	s.settledChans = s.settledChans[:0]
}
func (s *Surface) wake() { s.wakeWithUrgency(false) }

func (s *Surface) wakeWithUrgency(discrete bool) {
	if s.inStepFrame.Load() {
		return
	}
	s.wakeSeq.Add(1)
	if s.invokeWakeFn() {
		return
	}
	conn := s.connPtr.Load()
	if conn == nil || conn.Surface == nil {
		return
	}
	if discrete {
		s.wakeDiscrete.Store(true)
	}
	if conn.Post != nil {
		if s.wakePosted.CompareAndSwap(false, true) {
			conn.Post(s.postWakeFn)
		}
		return
	}
	u := s.requestUrgency()
	if s.wakeDiscrete.Swap(false) {
		u = s.requestDiscreteUrgency()
	}
	conn.Surface.RequestFrame(u)
}
