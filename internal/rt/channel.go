package rt

import (
	"math"
	"sync"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/motion"
)

// channelSlot is 100% Go-pointer-free so ChannelBank.slots triggers zero GC scan work.
type channelSlot struct {
	gen, scrollIdx                                       int32
	alive, active, dirty, notifySettle, fresh, freshWall bool
	kind                                                 ChannelKind
	exprOp                                               ExprOp
	value, prevValue                                     float32
	exprArgA, exprArgB, exprArgT                         ChannelID
	exprValA, exprValB                                   float32
	spring                                               motion.SpringState
	tween                                                motion.TweenState
	trans                                                motion.TransitionState
}

// ChannelBank owns L1's flat pointer-free channel slots, topological ChanExpr graph,
// Transient Interactive Leases (Hover + Press + FocusVisible), hierarchical TransformNode
// evaluation, generalized implicit property animation, and 2D L1 FLIP transitions.
type ChannelBank struct {
	// mu: Surface.Create/Set/Animate/ReleaseChannel (+ui SpringState/ScrollState) may run off-main, concurrent with StepFrame.
	mu         sync.Mutex
	slots      []channelSlot // index 0 reserved sentinel; ZERO Go pointers
	freeSlots  []uint32
	activeList []uint32
	inActive   []bool
	changed    []uint32

	// ScrollState contains SnapPoints []float32 so it lives outside pointer-free slots.
	scrolls     []motion.ScrollState
	freeScrolls []int32

	exprOrder []uint32
	topoDirty bool
	topoState []uint8

	xfDirtyGen          []uint32
	xfStepGen           uint32
	anyXFMutated        bool
	scrollGestureActive bool
	xfBindIdx           []int
	xfAnimIdx           []int
	xfHasInteractive    []bool
	xfAnimating         []bool
	prevXFAnimating     []bool
	previewMutated      []bool
	lastAppliedXFs      []scene.TransformGPU

	interactiveBindByNode map[uint64]int
	interactiveBindNext   []int
	interactiveLeases     []interactiveLease
	interTargets          []interactiveTargetKey
	lastInteractive       storedInteractiveState
	hoverChanBindByNode   map[uint64]int
	activeHoverChans      []uint64

	directBinds   []int
	boundSnap     uint64
	boundStoreVer uint64
	boundApplied  bool

	lastLayoutW, lastLayoutH float32
	prevXFBounds             map[uint64]geom.RectF
	activeXFKeys             map[uint64]struct{}

	animPrev             map[uint64]animSnapshot
	animCurr             map[uint64]animSnapshot
	animLeases           []propLease
	animNodeScratch      []int
	animMutItems         []uint32
	animMutParams        []uint32
	animMutLayers        []uint32
	animMutComp          []uint32
	directMutItems       []uint32
	directMutParams      []uint32
	directMutComp        []uint32
	animLayerBase        map[uint64]animLayerBaseEntry
	animAncestorBases    []animAncestorLayerBase
	animAncestorSnap     uint64
	animAncestorStoreVer uint64

	settledChannels []ChannelID

	ActiveChannelCount      int
	ActiveInteractiveLeases int
	ActiveAnimLeases        int
	DroppedStaleBinds       uint64
}

// NewChannelBank creates a ChannelBank with reserved slot 0.
func NewChannelBank() *ChannelBank {
	return &ChannelBank{
		slots:                 make([]channelSlot, 1, 64),
		inActive:              make([]bool, 1, 64),
		scrolls:               make([]motion.ScrollState, 1, 8),
		interactiveBindByNode: make(map[uint64]int, 32),
		hoverChanBindByNode:   make(map[uint64]int, 16),
		prevXFBounds:          make(map[uint64]geom.RectF, 16),
		activeXFKeys:          make(map[uint64]struct{}, 16),
		animPrev:              make(map[uint64]animSnapshot, 32),
		animCurr:              make(map[uint64]animSnapshot, 32),
	}
}

// ActiveCounts returns the active channel and interactive-lease counts safely under lock.
func (b *ChannelBank) ActiveCounts() (activeChannels, activeInteractiveLeases int) {
	if b == nil {
		return 0, 0
	}
	b.mu.Lock()
	ac, hl := b.ActiveChannelCount, b.ActiveInteractiveLeases
	b.mu.Unlock()
	return ac, hl
}

// ActiveAnimLeaseCount returns the number of active implicit property animation leases.
func (b *ChannelBank) ActiveAnimLeaseCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	n := b.ActiveAnimLeases
	b.mu.Unlock()
	return n
}

// ActiveInteractiveLeaseCount returns the number of active Hover/Press/FocusVisible leases.
func (b *ChannelBank) ActiveInteractiveLeaseCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	n := b.ActiveInteractiveLeases
	b.mu.Unlock()
	return n
}

// IsActive reports whether id currently resolves to an actively animating channel slot.
// For ChanExpr slots, IsActive propagates upstream activity across ArgA/ArgB/ArgT with a cycle guard.
func (b *ChannelBank) IsActive(id ChannelID) bool {
	if b == nil || !id.Valid() {
		return false
	}
	b.mu.Lock()
	active := b.isChannelActiveLocked(id)
	b.mu.Unlock()
	return active
}

func (b *ChannelBank) isChannelActiveLocked(id ChannelID) bool {
	if !id.Valid() {
		return false
	}
	s, slot := b.resolve(id)
	if s == nil {
		return false
	}
	if s.kind != ChanExpr {
		return s.active
	}
	var visited [64]uint32
	nVisited := 0
	return b.isExprActiveLocked(s, slot, &visited, &nVisited)
}

func (b *ChannelBank) isExprActiveLocked(s *channelSlot, slot uint32, visited *[64]uint32, nVisited *int) bool {
	for i := 0; i < *nVisited; i++ {
		if visited[i] == slot {
			return false
		}
	}
	if *nVisited >= len(visited) {
		return false
	}
	visited[*nVisited] = slot
	*nVisited++
	for _, dep := range [3]ChannelID{s.exprArgA, s.exprArgB, s.exprArgT} {
		if !dep.Valid() {
			continue
		}
		ds, dSlot := b.resolve(dep)
		if ds == nil {
			continue
		}
		if ds.kind == ChanExpr {
			if b.isExprActiveLocked(ds, dSlot, visited, nVisited) {
				return true
			}
		} else if ds.active {
			return true
		}
	}
	return false
}

// HasPendingChanges reports whether any channel slot or expression mutated its value in the current step.
func (b *ChannelBank) HasPendingChanges() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	changed := len(b.changed) > 0
	b.mu.Unlock()
	return changed
}

// HasImmediateMotion reports whether any active animation requires display-rate ticks
// (excludes ambient-paced Tween tracks so headless/test loops can rest between samples).
func (b *ChannelBank) HasImmediateMotion() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.animLeases {
		pl := &b.animLeases[i]
		if !pl.active() {
			continue
		}
		if pl.useTransition {
			if d, ok := pl.trans.NextWake(); !ok || d > 0 {
				continue
			}
		}
		return true
	}
	for i := range b.interactiveLeases {
		if b.interactiveLeases[i].spring.Active() {
			return true
		}
	}
	for _, slot := range b.activeList {
		if int(slot) >= len(b.slots) {
			continue
		}
		s := &b.slots[slot]
		if !s.alive || !s.active {
			continue
		}
		if s.kind == ChanTween {
			if s.tween.IsAmbientPaced() {
				continue
			}
			if d, ok := s.tween.NextWake(); !ok || d > 0 {
				continue
			}
		} else if s.kind == ChanTransition {
			if d, ok := s.trans.NextWake(); !ok || d > 0 {
				continue
			}
		}
		return true
	}
	return false
}

// NextWake returns the delay until the earliest active L1 channel or lease
// needs another step: (0, true) when any continuous/display-rate animation is
// active, (delay, true) when all active channels are sleeping until a sparse
// deadline (Delay or CurveStep plateau), and (0, false) when idle.
func (b *ChannelBank) NextWake() (time.Duration, bool) {
	if b == nil {
		return 0, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var minWake time.Duration
	hasSparse := false
	for i := range b.animLeases {
		pl := &b.animLeases[i]
		if !pl.active() {
			continue
		}
		if pl.useTransition {
			d, ok := pl.trans.NextWake()
			if !ok {
				continue
			}
			if d <= 0 {
				return 0, true
			}
			if !hasSparse || d < minWake {
				minWake, hasSparse = d, true
			}
			continue
		}
		return 0, true
	}
	for i := range b.interactiveLeases {
		if b.interactiveLeases[i].spring.Active() {
			return 0, true
		}
	}
	for _, slot := range b.activeList {
		if int(slot) >= len(b.slots) {
			continue
		}
		s := &b.slots[slot]
		if !s.alive || !s.active {
			continue
		}
		var d time.Duration
		var ok bool
		switch s.kind {
		case ChanTween:
			d, ok = s.tween.NextWake()
		case ChanTransition:
			d, ok = s.trans.NextWake()
		default:
			return 0, true
		}
		if !ok {
			continue
		}
		if d <= 0 {
			return 0, true
		}
		if !hasSparse || d < minWake {
			minWake, hasSparse = d, true
		}
	}
	return minWake, hasSparse
}

// SetNotifySettle arms or disarms a one-shot settle event when id becomes inactive.
func (b *ChannelBank) SetNotifySettle(id ChannelID, enable bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, _ := b.resolve(id)
	if s == nil {
		return
	}
	if !enable {
		s.notifySettle = false
		return
	}
	if !b.isChannelActiveLocked(id) {
		s.notifySettle = false
		b.settledChannels = append(b.settledChannels, id)
		return
	}
	if s.kind == ChanExpr {
		s.active = true
	}
	s.notifySettle = true
}

// TakeSettledChannels appends channels that settled since the last drain to dst and clears the buffer.
func (b *ChannelBank) TakeSettledChannels(dst []ChannelID) []ChannelID {
	b.mu.Lock()
	dst = append(dst, b.settledChannels...)
	b.settledChannels = b.settledChannels[:0]
	b.mu.Unlock()
	return dst
}

func (b *ChannelBank) markXFDirty(slot uint32) {
	if slot != 0 && int(slot) < len(b.xfDirtyGen) {
		b.xfDirtyGen[slot] = b.xfStepGen
		b.anyXFMutated = true
	}
}

func (b *ChannelBank) isXFDirty(slot uint16) bool {
	return slot != 0 && int(slot) < len(b.xfDirtyGen) && b.xfDirtyGen[slot] == b.xfStepGen
}

// AnyXFMutated reports whether any transform slot mutated during the most recent ApplyToScene call.
func (b *ChannelBank) AnyXFMutated() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	v := b.anyXFMutated
	b.mu.Unlock()
	return v
}

// XFWasMutated reports whether transform slot changed during the most recent ApplyToScene call.
func (b *ChannelBank) XFWasMutated(slot uint16) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	v := b.xfStepGen != 0 && b.isXFDirty(slot)
	b.mu.Unlock()
	return v
}

// Create allocates or recycles a channel slot with initial value and returns its ChannelID.
func (b *ChannelBank) Create(kind ChannelKind, initial float32) ChannelID {
	b.mu.Lock()
	defer b.mu.Unlock()
	var slot uint32
	if n := len(b.freeSlots); n > 0 {
		slot = b.freeSlots[n-1]
		b.freeSlots = b.freeSlots[:n-1]
	} else {
		slot = uint32(len(b.slots))
		b.slots = append(b.slots, channelSlot{gen: 1})
		b.inActive = append(b.inActive, false)
	}
	gen := uint32(b.slots[slot].gen)
	if gen == 0 {
		gen = 1
	}
	b.initSlot(slot, gen, kind, initial)
	return MakeChannelID(slot, gen)
}

func (b *ChannelBank) initSlot(slot, gen uint32, kind ChannelKind, initial float32) {
	s := &b.slots[slot]
	if s.scrollIdx > 0 {
		b.scrolls[s.scrollIdx] = motion.ScrollState{}
		b.freeScrolls = append(b.freeScrolls, s.scrollIdx)
	}
	var scrollIdx int32
	if kind == ChanScroll {
		scrollIdx = b.allocScroll()
	}
	*s = channelSlot{
		gen:       int32(gen),
		alive:     true,
		kind:      kind,
		value:     initial,
		prevValue: initial,
		scrollIdx: scrollIdx,
	}
	if kind == ChanExpr {
		b.topoDirty = true
	}
}

// Release immediately recycles a channel slot, bumping its 12-bit generation to prevent ABA reuse.
func (b *ChannelBank) Release(id ChannelID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, slot := b.resolve(id)
	if s == nil {
		return false
	}
	if s.kind == ChanExpr {
		b.topoDirty = true
	}
	if s.scrollIdx > 0 {
		b.scrolls[s.scrollIdx] = motion.ScrollState{}
		b.freeScrolls = append(b.freeScrolls, s.scrollIdx)
	}
	nextGen := (s.gen + 1) & 0xFFF
	if nextGen == 0 {
		nextGen = 1
	}
	*s = channelSlot{gen: nextGen}
	b.freeSlots = append(b.freeSlots, slot)
	return true
}

// Valid reports whether id currently resolves to a live generation-matching slot.
func (b *ChannelBank) Valid(id ChannelID) bool {
	if b == nil || !id.Valid() {
		return false
	}
	b.mu.Lock()
	s, _ := b.resolve(id)
	ok := s != nil
	b.mu.Unlock()
	return ok
}

// Value returns the current scalar value and validity of id.
func (b *ChannelBank) Value(id ChannelID) (float32, bool) {
	if b == nil || !id.Valid() {
		return 0, false
	}
	b.mu.Lock()
	v, ok := b.valueLocked(id)
	b.mu.Unlock()
	return v, ok
}

func (b *ChannelBank) valueLocked(id ChannelID) (float32, bool) {
	s, _ := b.resolve(id)
	if s == nil {
		return 0, false
	}
	return s.value, true
}

// Set assigns an immediate scalar value on a channel, stopping active motion.
func (b *ChannelBank) Set(id ChannelID, v float32) bool {
	b.mu.Lock()
	ok := b.setLocked(id, v)
	b.mu.Unlock()
	return ok
}

func (b *ChannelBank) setLocked(id ChannelID, v float32) bool {
	s, slot := b.resolve(id)
	if s == nil {
		return false
	}
	s.active = false
	s.fresh = false
	s.spring.Snap(float64(v))
	s.tween.Snap(v)
	s.trans.Snap(v)
	if s.kind == ChanScroll && s.scrollIdx > 0 {
		b.scrolls[s.scrollIdx].Snap(v)
	}
	if s.value != v {
		s.prevValue, s.value, s.dirty = s.value, v, true
		b.markChanged(slot)
	}
	return true
}

// Animate starts a zero-allocation Spring, Tween, or Transition on id.
func (b *ChannelBank) Animate(id ChannelID, target float32, spec AnimSpec) bool {
	b.mu.Lock()
	ok := b.animateLocked(id, target, spec, false)
	b.mu.Unlock()
	return ok
}

// AnimateFresh starts an animation on id that renders its initial value on the
// current frame (deferring time advancement until the next StepAllWithClock tick)
// so newly-armed animations during a sync frame do not consume pre-idle dt/wallDT.
func (b *ChannelBank) AnimateFresh(id ChannelID, target float32, spec AnimSpec) bool {
	b.mu.Lock()
	ok := b.animateLocked(id, target, spec, true)
	b.mu.Unlock()
	return ok
}

func (b *ChannelBank) animateLocked(id ChannelID, target float32, spec AnimSpec, deferFirstStep bool) bool {
	s, slot := b.resolve(id)
	if s == nil {
		return false
	}
	wasActive := s.active
	if s.kind == ChanScroll && s.scrollIdx > 0 {
		sc := &b.scrolls[s.scrollIdx]
		prev := sc.Offset()
		active := sc.AnimateToSpec(target, spec.Spring)
		s.active = sc.Active()
		s.fresh = deferFirstStep && s.active && (!wasActive || s.fresh)
		s.freshWall = s.active && (!wasActive || s.freshWall)
		if cur := sc.Offset(); cur != prev {
			s.prevValue, s.value, s.dirty = prev, cur, true
			b.markChanged(slot)
		}
		if s.active {
			s.dirty = true
			b.markChanged(slot)
			b.markActive(slot)
		}
		return active || sc.Offset() != prev
	}
	prevKind := s.kind
	if prevKind == ChanExpr && spec.Kind != ChanExpr {
		b.topoDirty = true
	}
	switch spec.Kind {
	case ChanSpring:
		s.kind = ChanSpring
		if prevKind != ChanSpring || !s.spring.Active() {
			s.spring = motion.NewSpringState(float64(s.value), spec.Spring)
		}
		s.spring.SetTarget(float64(target), spec.Spring)
		s.active = s.spring.Active()
		if !s.active {
			if nv := float32(s.spring.Value()); nv != s.value {
				s.prevValue, s.value = s.value, nv
			}
		}
	case ChanTween:
		s.kind = ChanTween
		s.tween.Start(s.value, target, spec.Tween)
		s.active = s.tween.Active()
		if !s.active && s.tween.Value() != s.value {
			s.prevValue, s.value = s.value, s.tween.Value()
		}
	case ChanTransition:
		s.kind = ChanTransition
		if prevKind != ChanTransition || !s.trans.Initialized() {
			s.trans = motion.NewTransitionState(s.value)
		}
		s.trans.SetTarget(target, spec.Transition)
		s.active = s.trans.Active()
		if !s.active && s.trans.Value() != s.value {
			s.prevValue, s.value = s.value, s.trans.Value()
		}
	default:
		return b.setLocked(id, target)
	}
	s.fresh = deferFirstStep && s.active && (!wasActive || s.fresh)
	s.freshWall = s.active && (!wasActive || s.freshWall || spec.Kind == ChanTween || (spec.Kind == ChanTransition && spec.Transition.Delay > 0))
	s.dirty = true
	b.markChanged(slot)
	b.markActive(slot)
	return true
}

// ConfigureScroll configures a ChanScroll channel's bounds and spec.
func (b *ChannelBank) ConfigureScroll(id ChannelID, spec motion.ScrollSpec) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, slot := b.resolve(id)
	if s == nil || s.kind != ChanScroll || s.scrollIdx <= 0 {
		return false
	}
	sc := &b.scrolls[s.scrollIdx]
	prev := sc.Offset()
	sc.Configure(spec)
	if cur := sc.Offset(); cur != prev {
		s.prevValue, s.value, s.dirty = prev, cur, true
		b.markChanged(slot)
		return true
	}
	return false
}

// ApplyWheel feeds a wheel event delta into a ChanScroll slot.
func (b *ChannelBank) ApplyWheel(id ChannelID, delta float32, precise bool, phase input.ScrollPhase) bool {
	return b.ApplyWheelEvent(id, delta, precise, phase, input.ScrollPhaseNone, 0)
}

// ApplyWheelEvent feeds a scroll event with momentum phase and timestamp into a ChanScroll slot.
func (b *ChannelBank) ApplyWheelEvent(id ChannelID, delta float32, precise bool, phase, momentum input.ScrollPhase, now time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, slot := b.resolve(id)
	if s == nil || s.kind != ChanScroll || s.scrollIdx <= 0 {
		return false
	}
	sc := &b.scrolls[s.scrollIdx]
	active := sc.ApplyWheelEvent(delta, precise, phase, momentum, now)
	if cur := sc.Offset(); cur != s.value || active {
		s.prevValue, s.value, s.dirty, s.active = s.value, cur, true, active
		b.markChanged(slot)
		if active {
			b.markActive(slot)
		}
	}
	return active
}

// SetExpr binds a topological ChanExpr slot (`value = op(argA, argB, argT)`),
// reporting whether the evaluated output or active state changed.
func (b *ChannelBank) SetExpr(id ChannelID, op ExprOp, argA, argB, argT ChannelID, valA, valB float32) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, slot := b.resolve(id)
	if s == nil {
		return false
	}
	edgesChanged := s.kind != ChanExpr || s.exprArgA != argA || s.exprArgB != argB || s.exprArgT != argT
	specChanged := edgesChanged || s.exprOp != op || s.exprValA != valA || s.exprValB != valB
	active := b.isOperandActiveLocked(argA) || b.isOperandActiveLocked(argB) || b.isOperandActiveLocked(argT)
	out := b.evalExprLocked(op, argA, argB, argT, valA, valB)
	valChanged := out != s.value
	if !specChanged && !valChanged && s.active == active {
		return false
	}
	s.kind, s.exprOp = ChanExpr, op
	s.exprArgA, s.exprArgB, s.exprArgT = argA, argB, argT
	s.exprValA, s.exprValB = valA, valB
	s.active = active
	if edgesChanged {
		b.topoDirty = true
	}
	if valChanged {
		s.prevValue, s.value, s.dirty = s.value, out, true
		b.markChanged(slot)
	}
	return valChanged || active
}

func (b *ChannelBank) isOperandActiveLocked(id ChannelID) bool {
	return b.isChannelActiveLocked(id)
}

func (b *ChannelBank) evalExprLocked(op ExprOp, argA, argB, argT ChannelID, valA, valB float32) float32 {
	a, bv, t := b.evalOperand(argA, valA), b.evalOperand(argB, valB), b.evalOperand(argT, 0)
	switch op {
	case ExprLerp:
		return a + (bv-a)*t
	case ExprClamp:
		return min(max(t, a), bv)
	case ExprSmoothstep:
		var u float32
		if bv != a {
			u = min(max((t-a)/(bv-a), 0), 1)
		}
		return u * u * (3 - 2*u)
	case ExprAdd:
		return a + bv
	case ExprMul:
		return a * bv
	case ExprDiv:
		if bv != 0 {
			return a / bv
		}
	}
	return 0
}

func bindStableKey(cb *ChannelBind) uint64 {
	if cb.NodeID != 0 {
		return cb.NodeID
	}
	if cb.Channel != 0 {
		return uint64(cb.Channel) | (uint64(2) << 62)
	}
	if cb.ChannelY != 0 {
		return uint64(cb.ChannelY) | (uint64(3) << 62)
	}
	return uint64(cb.TargetSlot) | (uint64(1) << 61)
}

func sceneLayoutMetrics(work *scene.GPUScene) (layoutW, layoutH float32, nWorkXF int, storeVer uint64) {
	if work != nil {
		return work.LayoutWidth, work.LayoutHeight, len(work.Transforms), work.StoreVersion
	}
	return 0, 0, 0, 0
}

// InstallMeta indexes live SceneMeta binds against work's layout metrics, detects FLIP
// and generalized implicit property transitions, and reconciles active interactive leases.
func (b *ChannelBank) InstallMeta(meta *SceneMeta, work *scene.GPUScene) {
	layoutW, layoutH, nWorkXF, storeVer := sceneLayoutMetrics(work)
	b.mu.Lock()
	b.installMetaLocked(meta, layoutW, layoutH, nWorkXF, storeVer)
	b.mu.Unlock()
}

func (b *ChannelBank) installMetaLocked(meta *SceneMeta, layoutW, layoutH float32, nWorkXF int, storeVer uint64) {
	if meta == nil || (meta.SnapGen == b.boundSnap && b.boundSnap != 0 && storeVer == b.boundStoreVer) {
		return
	}
	resized := b.lastLayoutW > 0 && b.lastLayoutH > 0 && (layoutW != b.lastLayoutW || layoutH != b.lastLayoutH)
	b.lastLayoutW, b.lastLayoutH = layoutW, layoutH
	b.beginAnimInstallLocked(resized)

	b.boundSnap, b.boundStoreVer, b.boundApplied = meta.SnapGen, storeVer, false
	b.prevXFAnimating = b.prevXFAnimating[:0]
	clear(b.interactiveBindByNode)
	clear(b.activeXFKeys)
	b.directBinds = b.directBinds[:0]
	clear(b.hoverChanBindByNode)

	nXF := max(len(meta.TransformNodes), nWorkXF)
	if cap(b.xfBindIdx) < nXF {
		b.xfBindIdx = make([]int, nXF)
	} else {
		b.xfBindIdx = b.xfBindIdx[:nXF]
	}
	for i := range b.xfBindIdx {
		b.xfBindIdx[i] = -1
	}

	nBinds := len(meta.ChannelBinds)
	if cap(b.interactiveBindNext) < nBinds {
		b.interactiveBindNext = make([]int, nBinds)
	} else {
		b.interactiveBindNext = b.interactiveBindNext[:nBinds]
	}
	for i := range b.interactiveBindNext {
		b.interactiveBindNext[i] = -1
	}

	for i := nBinds - 1; i >= 0; i-- {
		cb := &meta.ChannelBinds[i]
		if cb.TargetKind == TargetHoverChannel {
			if cb.NodeID != 0 && cb.Channel.Valid() {
				b.hoverChanBindByNode[cb.NodeID] = i
			}
			continue
		}
		isXF := cb.TargetKind == TargetTransform2D || cb.TargetKind == TargetTransform3D
		hasCh := cb.Channel != 0 || cb.ChannelY != 0 || cb.ChannelScale != 0 || cb.ChannelScaleY != 0 || cb.ChannelRot != 0
		if cb.EventMask != EventDirect && !hasCh && cb.NodeID != 0 {
			if prev, exists := b.interactiveBindByNode[cb.NodeID]; exists {
				b.interactiveBindNext[i] = prev
			}
			b.interactiveBindByNode[cb.NodeID] = i
			if cb.TargetKind == TargetTransform2D && cb.TargetSlot != 0 {
				b.activeXFKeys[interactiveXFStableKey(cb.TargetSlot)] = struct{}{}
			}
			continue
		}
		hasChOrParent := hasCh || cb.ParentXF != 0
		if isXF && cb.TargetSlot != 0 && int(cb.TargetSlot) < len(b.xfBindIdx) {
			b.xfBindIdx[cb.TargetSlot] = i
			b.activeXFKeys[bindStableKey(cb)] = struct{}{}
		} else if hasChOrParent {
			b.directBinds = append(b.directBinds, i)
		}
	}
	for i := range meta.AnimNodes {
		b.recordAnimNodeLocked(&meta.AnimNodes[i], i, resized)
	}
	for k := range b.prevXFBounds {
		if _, ok := b.activeXFKeys[k]; !ok {
			delete(b.prevXFBounds, k)
		}
	}
	b.finishAnimInstallLocked(meta)
	b.reconcileInteractiveLeasesLocked(meta)
}

// StepAll advances active channels, topological ChanExpr nodes, transient hover leases,
// and L1 FLIP springs, returning whether another animation frame is active.
func (b *ChannelBank) StepAll(dt time.Duration, reducedMotion bool) bool {
	return b.StepAllWithClock(dt, dt, reducedMotion)
}

// StepAllWithClock advances active channels using clamped dt for continuous
// physics/interpolation and wallDT for sparse-scheduled holds (Delay and CurveStep).
func (b *ChannelBank) StepAllWithClock(dt, wallDT time.Duration, reducedMotion bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.topoDirty {
		b.rebuildTopo()
	}
	stillActive := false
	keptActive := b.activeList[:0]
	for _, slot := range b.activeList {
		if int(slot) >= len(b.slots) {
			continue
		}
		s := &b.slots[slot]
		if !s.alive || !s.active {
			b.inActive[slot] = false
			continue
		}
		prev := s.value
		slotDT, slotWallDT := dt, wallDT
		if s.fresh {
			s.fresh = false
			s.freshWall = false
			slotDT, slotWallDT = 0, 0
		} else if s.freshWall {
			s.freshWall = false
			slotWallDT = slotDT
		}
		switch s.kind {
		case ChanSpring:
			s.spring.Step(slotDT, reducedMotion)
			s.active, s.value = s.spring.Active(), float32(s.spring.Value())
		case ChanTween:
			s.tween.StepWithWall(slotDT, slotWallDT, reducedMotion)
			s.active, s.value = s.tween.Active(), s.tween.Value()
		case ChanTransition:
			s.trans.StepWithWall(slotDT, slotWallDT, reducedMotion)
			s.active, s.value = s.trans.Active(), s.trans.Value()
		case ChanScroll:
			if s.scrollIdx > 0 {
				sc := &b.scrolls[s.scrollIdx]
				sc.Step(slotDT, reducedMotion)
				s.active, s.value = sc.Active(), sc.Offset()
			} else {
				s.active = false
			}
		default:
			s.active = false
		}
		if s.value != prev {
			s.prevValue, s.dirty = prev, true
			b.markChanged(slot)
		}
		if s.active {
			stillActive = true
			keptActive = append(keptActive, slot)
		} else {
			b.inActive[slot] = false
			if s.notifySettle {
				s.notifySettle = false
				b.settledChannels = append(b.settledChannels, MakeChannelID(slot, uint32(s.gen)))
			}
		}
	}
	b.activeList = keptActive
	b.ActiveChannelCount = len(b.activeList)

	for _, slot := range b.exprOrder {
		s := &b.slots[slot]
		if !s.alive || s.kind != ChanExpr {
			continue
		}
		wasActive := s.active
		nowActive := b.isOperandActiveLocked(s.exprArgA) || b.isOperandActiveLocked(s.exprArgB) || b.isOperandActiveLocked(s.exprArgT)
		s.active = nowActive
		out := b.evalExprLocked(s.exprOp, s.exprArgA, s.exprArgB, s.exprArgT, s.exprValA, s.exprValB)
		if out != s.value {
			s.prevValue, s.value, s.dirty = s.value, out, true
			b.markChanged(slot)
		}
		if nowActive {
			stillActive = true
		} else if wasActive && s.notifySettle {
			s.notifySettle = false
			b.settledChannels = append(b.settledChannels, MakeChannelID(slot, uint32(s.gen)))
		}
	}

	if b.stepInteractiveLeasesLocked(dt, reducedMotion) {
		stillActive = true
	}
	if b.stepAnimLeasesLocked(dt, wallDT, reducedMotion) {
		stillActive = true
	}
	return stillActive
}

func markSceneDamage(grid *DirtyGrid, damage, r geom.RectF) geom.RectF {
	if r.W > 0 && r.H > 0 {
		damage = unionRectF(damage, r)
		if grid != nil {
			grid.MarkRect(r)
		}
	}
	return damage
}

func projectSceneDamage(work *scene.GPUScene, grid *DirtyGrid, damage geom.RectF, xfIdx uint16, r geom.RectF) geom.RectF {
	if r.W <= 0 || r.H <= 0 {
		return damage
	}
	if int(xfIdx) < len(work.Transforms) {
		if pr, ok := scene.ProjectRectH(work.Transforms[xfIdx], r); ok {
			return markSceneDamage(grid, damage, pr)
		}
	}
	return markSceneDamage(grid, damage, r)
}

func bindItemXF(work *scene.GPUScene, cb *ChannelBind) uint16 {
	if int(cb.ItemSlot) < len(work.Items) {
		xf, _ := scene.UnpackXFFlags(work.Items[cb.ItemSlot].XFFlags)
		return xf
	}
	return cb.ParentXF
}

// projectItemDamage projects work.Bounds[slot] through work.Items[slot].XFFlags so
// items carrying local sub-transforms (e.g. EmitSVG FitTransform / <g transform> or
// vector glyph offsets) never double-transform node-space fallbackRect.
func projectItemDamage(work *scene.GPUScene, grid *DirtyGrid, damage geom.RectF, slot uint32, fallbackXF uint16, fallbackRect geom.RectF) geom.RectF {
	if int(slot) < len(work.Items) {
		xf, _ := scene.UnpackXFFlags(work.Items[slot].XFFlags)
		if int(slot) < len(work.Bounds) {
			b := &work.Bounds[slot]
			if b.LX1 > b.LX0 && b.LY1 > b.LY0 {
				return projectSceneDamage(work, grid, damage, xf, cullBoundsRect(b))
			}
		}
		return projectSceneDamage(work, grid, damage, xf, fallbackRect)
	}
	return projectSceneDamage(work, grid, damage, fallbackXF, fallbackRect)
}

// applyMetaToScene mutates work in-place via topological TransformNode evaluation,
// changed channels, transient hover leases, and 2D L1 FLIP transitions, emitting minimal
// PatchRecs and marking world-projected bounds on DirtyGrid.
func (b *ChannelBank) applyMetaToScene(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid, resetPatches bool) (mutated int, damage geom.RectF) {
	return b.applyMetaToSceneWithResources(meta, work, grid, resetPatches, cacheResourceEpochs{}, false)
}

func (b *ChannelBank) applyMetaToSceneWithResources(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid, resetPatches bool, resEpochs cacheResourceEpochs, forceSyncCache bool) (mutated int, damage geom.RectF) {
	if meta == nil || work == nil {
		return 0, geom.RectF{}
	}
	layoutW, layoutH, nWorkXF, storeVer := sceneLayoutMetrics(work)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.installMetaLocked(meta, layoutW, layoutH, nWorkXF, storeVer)
	forceAll := !b.boundApplied
	b.boundApplied = true
	if resetPatches {
		work.Patches = work.Patches[:0]
	}

	b.anyXFMutated = false
	b.xfStepGen++
	if b.xfStepGen == 0 {
		clear(b.xfDirtyGen)
		b.xfStepGen = 1
	}
	nXFs := len(work.Transforms)
	if len(b.xfDirtyGen) < nXFs {
		b.xfDirtyGen = append(b.xfDirtyGen, make([]uint32, nXFs-len(b.xfDirtyGen))...)
	}
	if cap(b.xfAnimating) < nXFs {
		b.xfAnimating = make([]bool, nXFs)
	} else {
		b.xfAnimating = b.xfAnimating[:nXFs]
	}
	clear(b.xfAnimating)

	b.prepareXFAnimIdxLocked(meta, nXFs)
	b.prepareXFInteractiveLocked(meta, nXFs)

	// 1. Single topological pass over TransformNodes, then reproject LayerGeos/OverlayGeos
	//    before applying direct binds, implicit property animations (which may expand
	//    LayerOps bounds for shrinking AnimFlagSize nodes), and interactive leases.
	m1, d1 := b.applyTransforms(meta, work, grid, forceAll)
	var mGeo int
	var dGeo geom.RectF
	if (len(meta.LayerGeos) > 0 || len(meta.OverlayGeos) > 0) && (forceAll || m1 > 0) {
		mGeo, dGeo = b.reprojectLayerGeos(meta, work, grid, forceAll)
	}
	m2, d2 := b.applyDirectBinds(meta, work, grid, forceAll, mGeo > 0)
	m3, d3 := b.applyAnimPropsLocked(meta, work, grid)
	b.compactSettledAnimLeasesLocked()
	m4, d4 := b.applyInteractiveLeases(meta, work, grid)
	mutated = mutated + m1 + mGeo + m2 + m3 + m4
	damage = unionRectF(unionRectF(unionRectF(unionRectF(unionRectF(damage, d1), dGeo), d2), d3), d4)
	if forceAll || mutated > 0 || forceSyncCache {
		cm, cd := syncCachedLayersWithResources(meta, work, resEpochs, grid)
		if forceSyncCache && cm > 0 {
			mutated += cm
			damage = unionRectF(damage, cd)
		}
	}

	for _, slot := range b.changed {
		if int(slot) < len(b.slots) {
			b.slots[slot].dirty = false
		}
	}
	b.changed = b.changed[:0]
	return mutated, damage
}

func (b *ChannelBank) setAnyXFMutated(v bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.anyXFMutated = v
	b.mu.Unlock()
}

// SetScrollGestureActive records whether a pointer scroll gesture is actively
// in progress so ChanScroll transforms defer pixel snapping until the gesture
// settles instead of quantizing slow direct trackpad scrolling to whole pixels.
func (b *ChannelBank) SetScrollGestureActive(active bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.scrollGestureActive = active
	b.mu.Unlock()
}

// ApplyTransformsOnly evaluates live L1 channel, AnimNode, and interactive transforms
// into work.Transforms immediately after CommitScene so synchronous queries and events
// observe live transforms without clearing boundApplied, changed, or lease state.
func (b *ChannelBank) ApplyTransformsOnly(meta *SceneMeta, work *scene.GPUScene) {
	if b == nil || meta == nil || work == nil {
		return
	}
	layoutW, layoutH, nWorkXF, storeVer := sceneLayoutMetrics(work)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.installMetaLocked(meta, layoutW, layoutH, nWorkXF, storeVer)

	nXFs := len(work.Transforms)
	if nXFs <= 1 {
		b.previewMutated = b.previewMutated[:0]
		return
	}
	if cap(b.xfAnimating) < nXFs {
		b.xfAnimating = make([]bool, nXFs)
	} else {
		b.xfAnimating = b.xfAnimating[:nXFs]
	}
	clear(b.xfAnimating)
	oldLen := len(b.previewMutated)
	if cap(b.previewMutated) < nXFs {
		next := make([]bool, nXFs)
		copy(next, b.previewMutated)
		b.previewMutated = next
	} else {
		b.previewMutated = b.previewMutated[:nXFs]
		if nXFs > oldLen {
			clear(b.previewMutated[oldLen:nXFs])
		}
	}

	b.prepareXFAnimIdxLocked(meta, nXFs)
	b.prepareXFInteractiveLocked(meta, nXFs)

	for i := 1; i < nXFs; i++ {
		_, _, _, _, _, _, xfGPU, _ := b.evalTransformAtLocked(meta, work, i, false)
		if work.Transforms[i] != xfGPU {
			work.Transforms[i] = xfGPU
			work.MarkPoolDirty(scene.DirtyTrackTransforms, uint32(i), 1)
			b.previewMutated[i] = true
		}
	}
}

func (b *ChannelBank) evalTransformAtLocked(meta *SceneMeta, work *scene.GPUScene, i int, markApplied bool) (
	cb *ChannelBind, an *AnimNode, hasInterXF, chanDirty, isScroll bool,
	parGPU, xfGPU scene.TransformGPU, interBounds geom.RectF,
) {
	var node TransformNode
	if i < len(meta.TransformNodes) {
		node = meta.TransformNodes[i]
	} else {
		node = TransformNodeFromGPU(work.Transforms[i], false)
	}
	bindIdx := -1
	if i < len(b.xfBindIdx) {
		bindIdx = b.xfBindIdx[i]
	}
	if bindIdx >= 0 && bindIdx < len(meta.ChannelBinds) {
		cb = &meta.ChannelBinds[bindIdx]
		if node.Parent == 0 && cb.ParentXF != 0 {
			node.Parent = cb.ParentXF
		}
	}
	animIdx := -1
	if i < len(b.xfAnimIdx) {
		animIdx = b.xfAnimIdx[i]
	}
	if animIdx >= 0 && animIdx < len(meta.AnimNodes) {
		an = &meta.AnimNodes[animIdx]
		if node.Parent == 0 && an.ParentXF != 0 {
			node.Parent = an.ParentXF
		}
	}
	hasInterXF = i < len(b.xfHasInteractive) && b.xfHasInteractive[i]

	var s, sY, sScale, sScaleY, sRot *channelSlot
	var isAnimating bool
	if cb != nil {
		s, _ = b.resolve(cb.Channel)
		sY, _ = b.resolve(cb.ChannelY)
		sScale, _ = b.resolve(cb.ChannelScale)
		sScaleY, _ = b.resolve(cb.ChannelScaleY)
		sRot, _ = b.resolve(cb.ChannelRot)
		chanDirty = (s != nil && s.dirty) || (sY != nil && sY.dirty) || (sScale != nil && sScale.dirty) || (sScaleY != nil && sScaleY.dirty) || (sRot != nil && sRot.dirty)
		isAnimating = (s != nil && s.active) || (sY != nil && sY.active) || (sScale != nil && sScale.active) || (sScaleY != nil && sScaleY.active) || (sRot != nil && sRot.active)
		isScroll = (s != nil && s.kind == ChanScroll) || (sY != nil && sY.kind == ChanScroll)
		if isScroll && b.scrollGestureActive {
			isAnimating = true
		}
	}
	if int(node.Parent) < len(b.xfAnimating) && b.xfAnimating[node.Parent] {
		isAnimating = true
	}

	evalNode := node
	var bindDelta bindTransformDelta
	if cb != nil && cb.TargetKind == TargetTransform2D && !evalNode.Is3D {
		xf2d := cb.BaseTransform
		if xf2d == (scene.Transform2D{}) && evalNode.Local2D != (scene.Transform2D{}) {
			xf2d = evalNode.Local2D
		}
		scaleValCh := sScale
		if scaleValCh == nil && cb.HasScale && sScaleY == nil && !cb.IndependentScale {
			scaleValCh = s
		}
		if scaleValCh != nil || sScaleY != nil || sRot != nil {
			evalScale := func(v float32) float32 {
				sp := cb.ScaleSpan
				if sp == 0 && cb.ScaleBase == 0 {
					sp = 1
				}
				return cb.ScaleBase + sp*v
			}
			var baseSX, baseSY, c, sn float32
			c = 1
			if cb.HasBaseSRT {
				baseSX, baseSY = cb.BaseScaleX, cb.BaseScaleY
				rot := cb.BaseRot
				if sRot != nil {
					rot = sRot.value
				}
				if rot != 0 {
					c = float32(math.Cos(float64(rot)))
					sn = float32(math.Sin(float64(rot)))
				}
			} else {
				rawSX := float32(math.Hypot(float64(xf2d[0]), float64(xf2d[1])))
				rawSY := float32(math.Hypot(float64(xf2d[2]), float64(xf2d[3])))
				baseSX, baseSY = rawSX, rawSY
				if baseSX <= 1e-4 {
					baseSX = 1
				}
				if baseSY <= 1e-4 {
					baseSY = 1
				}
				if xf2d[0]*xf2d[3]-xf2d[1]*xf2d[2] < 0 {
					baseSY = -baseSY
				}
				if sRot != nil {
					c = float32(math.Cos(float64(sRot.value)))
					sn = float32(math.Sin(float64(sRot.value)))
				} else if rawSX > 1e-4 {
					c, sn = xf2d[0]/rawSX, xf2d[1]/rawSX
				} else if rawSY > 1e-4 {
					c, sn = xf2d[3]/rawSY, -xf2d[2]/rawSY
				}
			}
			sx, sy := baseSX, baseSY
			if scaleValCh != nil {
				sx = evalScale(scaleValCh.value)
				bindDelta.hasSX, bindDelta.sx = true, sx
				if !cb.IndependentScale && sScaleY == nil {
					if math.Abs(float64(baseSX)) > 1e-4 {
						sy = baseSY * (sx / baseSX)
					} else {
						sy = sx
					}
					bindDelta.hasSY, bindDelta.sy = true, sy
				}
			}
			if sScaleY != nil {
				sy = evalScale(sScaleY.value)
				bindDelta.hasSY, bindDelta.sy = true, sy
			}
			if sRot != nil {
				bindDelta.hasRot, bindDelta.rot = true, sRot.value
			}
			xf2d[0], xf2d[1], xf2d[2], xf2d[3] = c*sx, sn*sx, -sn*sy, c*sy
		}
		tx, ty := xf2d[4], xf2d[5]
		baseTX, baseTY := tx, ty
		if cb.HasSticky {
			if cb.FromScalar[3] != 0 {
				sxVal := float32(0)
				if s != nil {
					sxVal = s.value
				}
				tx += min(max(sxVal+cb.FromScalar[0], cb.FromScalar[1]), cb.FromScalar[2])
			}
			if cb.ToScalar[3] != 0 {
				syVal := float32(0)
				if sY != nil {
					syVal = sY.value
				}
				ty += min(max(syVal+cb.ToScalar[0], cb.ToScalar[1]), cb.ToScalar[2])
			}
		} else {
			if s != nil {
				tx += cb.AxisX * s.value
				if sY == nil {
					ty += cb.AxisY * s.value
				}
			}
			if sY != nil {
				ty += cb.AxisY * sY.value
			}
		}
		bindDelta.dx, bindDelta.dy = tx-baseTX, ty-baseTY
		bindDelta.hasBind = s != nil || sY != nil || scaleValCh != nil || sScaleY != nil || sRot != nil
		bindDelta.hasOrigin, bindDelta.originX, bindDelta.originY = cb.HasOrigin, cb.OriginX, cb.OriginY
		xf2d[4], xf2d[5] = tx, ty
		if cb.HasOrigin && (sScale != nil || sScaleY != nil || sRot != nil || cb.HasScale || cb.HasRot) {
			xf2d[4] += cb.OriginX - (xf2d[0]*cb.OriginX + xf2d[2]*cb.OriginY)
			xf2d[5] += cb.OriginY - (xf2d[1]*cb.OriginX + xf2d[3]*cb.OriginY)
		}
		evalNode.Local2D = xf2d
	}

	if an != nil {
		var animXFActive bool
		evalNode, animXFActive = b.evalAnimTransformLocked(an, animIdx, evalNode, bindDelta, markApplied)
		if animXFActive {
			isAnimating = true
		}
	}
	if hasInterXF {
		var interXFActive bool
		evalNode, interXFActive, interBounds = b.evalInteractiveTransformLocked(meta, uint32(i), evalNode, markApplied)
		if interXFActive {
			isAnimating = true
		}
	}
	b.xfAnimating[i] = isAnimating

	if int(evalNode.Parent) < len(work.Transforms) {
		parGPU = work.Transforms[evalNode.Parent]
	} else {
		parGPU = scene.TransformGPUFrom2D(scene.IdentityTransform(), work.Scale, false)
	}
	// Gate pixel snapping strictly when settled (!isAnimating).
	snapPermitted := evalNode.SnapPixels && !isAnimating
	xfGPU = ComposeTransformGPU(parGPU, evalNode, work.Scale, snapPermitted)
	return cb, an, hasInterXF, chanDirty, isScroll, parGPU, xfGPU, interBounds
}

func (b *ChannelBank) applyTransforms(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid, forceAll bool) (mutated int, damage geom.RectF) {
	nXFs := len(work.Transforms)
	for i := 1; i < nXFs; i++ {
		parentIdx := uint16(0)
		if i < len(meta.TransformNodes) {
			parentIdx = meta.TransformNodes[i].Parent
		}
		if i < len(b.xfBindIdx) && b.xfBindIdx[i] >= 0 && b.xfBindIdx[i] < len(meta.ChannelBinds) {
			if parentIdx == 0 && meta.ChannelBinds[b.xfBindIdx[i]].ParentXF != 0 {
				parentIdx = meta.ChannelBinds[b.xfBindIdx[i]].ParentXF
			}
		}
		if i < len(b.xfAnimIdx) && b.xfAnimIdx[i] >= 0 && b.xfAnimIdx[i] < len(meta.AnimNodes) {
			if parentIdx == 0 && meta.AnimNodes[b.xfAnimIdx[i]].ParentXF != 0 {
				parentIdx = meta.AnimNodes[b.xfAnimIdx[i]].ParentXF
			}
		}
		parentDirty := b.isXFDirty(parentIdx)
		previewChanged := i < len(b.previewMutated) && b.previewMutated[i]
		hasAnim := i < len(b.xfAnimIdx) && b.xfAnimIdx[i] >= 0
		hasInter := i < len(b.xfHasInteractive) && b.xfHasInteractive[i]
		if !forceAll && !parentDirty && !previewChanged && !hasAnim && !hasInter {
			var chanDirty, isAnimating bool
			if i < len(b.xfBindIdx) && b.xfBindIdx[i] >= 0 && b.xfBindIdx[i] < len(meta.ChannelBinds) {
				cb := &meta.ChannelBinds[b.xfBindIdx[i]]
				s, _ := b.resolve(cb.Channel)
				sY, _ := b.resolve(cb.ChannelY)
				sScale, _ := b.resolve(cb.ChannelScale)
				sScaleY, _ := b.resolve(cb.ChannelScaleY)
				sRot, _ := b.resolve(cb.ChannelRot)
				chanDirty = (s != nil && s.dirty) || (sY != nil && sY.dirty) || (sScale != nil && sScale.dirty) || (sScaleY != nil && sScaleY.dirty) || (sRot != nil && sRot.dirty)
				isAnimating = (s != nil && s.active) || (sY != nil && sY.active) || (sScale != nil && sScale.active) || (sScaleY != nil && sScaleY.active) || (sRot != nil && sRot.active)
				if b.scrollGestureActive && ((s != nil && s.kind == ChanScroll) || (sY != nil && sY.kind == ChanScroll)) {
					isAnimating = true
				}
			}
			if int(parentIdx) < len(b.xfAnimating) && b.xfAnimating[parentIdx] {
				isAnimating = true
			}
			settledNow := i < len(b.prevXFAnimating) && b.prevXFAnimating[i] && !isAnimating
			if !chanDirty && !settledNow {
				b.xfAnimating[i] = isAnimating
				continue
			}
		}

		cb, an, hasInterXF, chanDirty, isScroll, parGPU, xfGPU, interBounds := b.evalTransformAtLocked(meta, work, i, true)
		xfChanged := work.Transforms[i] != xfGPU
		if !xfChanged && previewChanged {
			xfChanged = i >= len(b.lastAppliedXFs) || b.lastAppliedXFs[i] != xfGPU || chanDirty || parentDirty
		}
		if xfChanged {
			work.Transforms[i] = xfGPU
			work.MarkPoolDirty(scene.DirtyTrackTransforms, uint32(i), 1)
			b.markXFDirty(uint32(i))
			mutated++
			damage = b.recordXFBoundsDamage(cb, xfGPU, parGPU, isScroll, true, grid, damage)
			if an != nil && an.Rect.W > 0 && an.Rect.H > 0 {
				damage = b.recordXFKeyBoundsDamage(animXFStableKey(an.Key), an.Rect, xfGPU, parGPU, false, false, true, grid, damage)
			}
			if hasInterXF && interBounds.W > 0 && interBounds.H > 0 {
				damage = b.recordXFKeyBoundsDamage(interactiveXFStableKey(uint32(i)), interBounds, xfGPU, parGPU, false, false, true, grid, damage)
			}
		} else if forceAll {
			damage = b.recordXFBoundsDamage(cb, xfGPU, parGPU, isScroll, false, grid, damage)
			if an != nil && an.Rect.W > 0 && an.Rect.H > 0 {
				damage = b.recordXFKeyBoundsDamage(animXFStableKey(an.Key), an.Rect, xfGPU, parGPU, false, false, false, grid, damage)
			}
			if hasInterXF && interBounds.W > 0 && interBounds.H > 0 {
				damage = b.recordXFKeyBoundsDamage(interactiveXFStableKey(uint32(i)), interBounds, xfGPU, parGPU, false, false, false, grid, damage)
			}
		}
	}
	clear(b.previewMutated)
	b.prevXFAnimating = append(b.prevXFAnimating[:0], b.xfAnimating...)
	b.lastAppliedXFs = append(b.lastAppliedXFs[:0], work.Transforms...)
	return mutated, damage
}

func (b *ChannelBank) recordXFBoundsDamage(cb *ChannelBind, xfGPU, parGPU scene.TransformGPU, isScroll, alwaysDamage bool, grid *DirtyGrid, damage geom.RectF) geom.RectF {
	if cb == nil || cb.Bounds.W <= 0 || cb.Bounds.H <= 0 {
		return damage
	}
	return b.recordXFKeyBoundsDamage(bindStableKey(cb), cb.Bounds, xfGPU, parGPU, isScroll, cb.HasSticky, alwaysDamage, grid, damage)
}

func (b *ChannelBank) recordXFKeyBoundsDamage(key uint64, bounds geom.RectF, xfGPU, parGPU scene.TransformGPU, isScroll, hasSticky, alwaysDamage bool, grid *DirtyGrid, damage geom.RectF) geom.RectF {
	if bounds.W <= 0 || bounds.H <= 0 {
		return damage
	}
	prevB, hasPrev := b.prevXFBounds[key]
	projXF := xfGPU
	if isScroll && !hasSticky {
		projXF = parGPU
	}
	curBounds := bounds
	if pr, okProj := scene.ProjectRectH(projXF, bounds); okProj {
		curBounds = pr
	}
	b.prevXFBounds[key] = curBounds
	if alwaysDamage || (hasPrev && prevB != curBounds) {
		if hasPrev {
			damage = markSceneDamage(grid, damage, prevB)
		}
		damage = markSceneDamage(grid, damage, curBounds)
	}
	return damage
}

func (b *ChannelBank) applyDirectBinds(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid, forceAll, reprojectedLayers bool) (mutated int, damage geom.RectF) {
	b.directMutItems = b.directMutItems[:0]
	b.directMutParams = b.directMutParams[:0]
	b.directMutComp = b.directMutComp[:0]
	for _, bindIdx := range b.directBinds {
		if bindIdx >= len(meta.ChannelBinds) {
			continue
		}
		cb := meta.ChannelBinds[bindIdx]
		if cb.TargetKind == TargetRectSize {
			sW, _ := b.resolve(cb.Channel)
			sH, _ := b.resolve(cb.ChannelY)
			if sW == nil && sH == nil {
				b.DroppedStaleBinds++
				continue
			}
			if !forceAll && !reprojectedLayers && (sW == nil || !sW.dirty) && (sH == nil || !sH.dirty) {
				continue
			}
			if int(cb.ItemSlot) < len(work.Items) && int(cb.ItemSlot) < len(work.Bounds) {
				it, bd := &work.Items[cb.ItemSlot], &work.Bounds[cb.ItemSlot]
				w, h := it.Geom[2], it.Geom[3]
				if sW != nil {
					w = max(sW.value+cb.FromScalar[0], 0)
				}
				if sH != nil {
					h = max(sH.value+cb.FromScalar[1], 0)
				}
				sizeChanged := w != it.Geom[2] || h != it.Geom[3]
				xfIdx := bindItemXF(work, &cb)
				if sizeChanged {
					oldLocal, padR, padB := cullBoundsRect(bd), max(bd.LX1-(it.Geom[0]+it.Geom[2]), 0), max(bd.LY1-(it.Geom[1]+it.Geom[3]), 0)
					it.Geom[2], it.Geom[3], bd.LX1, bd.LY1 = w, h, it.Geom[0]+w+padR, it.Geom[1]+h+padB
					b.emitItemPatch(work, cb.ItemSlot)
					mutated++
					damage = projectSceneDamage(work, grid, projectSceneDamage(work, grid, damage, xfIdx, oldLocal), xfIdx, cullBoundsRect(bd))
				}
				if sizeChanged || forceAll || reprojectedLayers {
					lm, ld := b.expandEnclosingLayerBounds(work, cb.ItemSlot, xfIdx, cullBoundsRect(bd), grid, damage)
					mutated += lm
					damage = ld
				}
			}
			continue
		}
		if cb.TargetKind == TargetClipSize {
			sW, _ := b.resolve(cb.Channel)
			sH, _ := b.resolve(cb.ChannelY)
			if sW == nil && sH == nil {
				b.DroppedStaleBinds++
				continue
			}
			if !forceAll && (sW == nil || !sW.dirty) && (sH == nil || !sH.dirty) {
				continue
			}
			if ci := int(cb.TargetSlot); ci >= 0 && ci < len(work.Clips) {
				cl := &work.Clips[ci]
				newW, newH := cl.Rect[2], cl.Rect[3]
				if sW != nil {
					newW = max(sW.value+cb.FromScalar[0], 0)
				}
				if sH != nil {
					newH = max(sH.value+cb.FromScalar[1], 0)
				}
				if cl.Rect[2] != newW || cl.Rect[3] != newH {
					oldR := geom.RectF{X: float64(cl.Rect[0]), Y: float64(cl.Rect[1]), W: float64(cl.Rect[2]), H: float64(cl.Rect[3])}
					cl.Rect[2], cl.Rect[3] = newW, newH
					if cl.Flags&uint32(scene.ClipFlagAxisRect) != 0 {
						cl.Flags &^= uint32(scene.ClipFlagAxisRect)
						syncAxisRectClipFlag(work)
					}
					newR := geom.RectF{X: float64(cl.Rect[0]), Y: float64(cl.Rect[1]), W: float64(newW), H: float64(newH)}
					work.MarkPoolDirty(scene.DirtyTrackClips, uint32(ci), 1)
					mutated++
					clipXF := uint16(cl.XFIdx)
					damage = projectSceneDamage(work, grid, projectSceneDamage(work, grid, damage, clipXF, oldR), clipXF, newR)
				}
			}
			continue
		}
		s, _ := b.resolve(cb.Channel)
		if s == nil {
			b.DroppedStaleBinds++
			continue
		}
		interActive := b.hasActiveInteractiveOnDirectBindLocked(meta, &cb)
		if !forceAll && !s.dirty && !interActive {
			continue
		}
		val := s.value
		switch cb.TargetKind {
		case TargetParamColor:
			col := mixBindColor(&cb, val)
			if pid := scene.ParamID(cb.TargetSlot); pid > 0 {
				if int(pid) < len(work.Params) {
					if work.Params[pid].Color != col {
						work.Params[pid].Color = col
						work.MarkPoolDirty(scene.DirtyTrackParams, uint32(pid), 1)
						mutated++
						damage = projectSceneDamage(work, grid, damage, cb.ParentXF, cb.Bounds)
					}
					if interActive || s.dirty || forceAll {
						b.directMutParams = append(b.directMutParams, uint32(pid))
					}
				}
			} else if int(cb.ItemSlot) < len(work.Items) {
				it := &work.Items[cb.ItemSlot]
				if it.Color0 != col {
					it.Color0 = col
					syncRectOpaqueAndAlphaBounds(work, cb.ItemSlot)
					b.emitItemPatch(work, cb.ItemSlot)
					mutated++
					damage = projectItemDamage(work, grid, damage, cb.ItemSlot, cb.ParentXF, cb.Bounds)
				} else if forceAll && syncRectOpaqueAndAlphaBounds(work, cb.ItemSlot) {
					b.emitItemPatch(work, cb.ItemSlot)
				}
				if interActive || s.dirty || forceAll {
					b.directMutItems = append(b.directMutItems, cb.ItemSlot)
				}
			}
		case TargetBorderColor:
			col := mixBindColor(&cb, val)
			if int(cb.ItemSlot) < len(work.Items) {
				it := &work.Items[cb.ItemSlot]
				aux := scene.PackBorderAlpha(col[3])
				k, pid, oldAux := scene.UnpackItemKind(it.Kind)
				if it.Param[1] != col[0] || it.Param[2] != col[1] || it.Param[3] != col[2] || oldAux != aux {
					it.Param[1], it.Param[2], it.Param[3] = col[0], col[1], col[2]
					it.Kind = scene.PackItemKind(k, pid, aux)
					syncRectOpaqueAndAlphaBounds(work, cb.ItemSlot)
					b.emitItemPatch(work, cb.ItemSlot)
					mutated++
					damage = projectSceneDamage(work, grid, damage, bindItemXF(work, &cb), cb.Bounds)
				} else if forceAll && syncRectOpaqueAndAlphaBounds(work, cb.ItemSlot) {
					b.emitItemPatch(work, cb.ItemSlot)
				}
				if interActive || s.dirty || forceAll {
					b.directMutItems = append(b.directMutItems, cb.ItemSlot)
				}
			}
		case TargetShaderUniform:
			if cb.UniformSlot < 4 {
				if int(cb.ItemSlot) < len(work.Items) {
					it := &work.Items[cb.ItemSlot]
					if it.Param[cb.UniformSlot] != val {
						it.Param[cb.UniformSlot] = val
						b.emitItemPatch(work, cb.ItemSlot)
						mutated++
						damage = projectItemDamage(work, grid, damage, cb.ItemSlot, cb.ParentXF, cb.Bounds)
					}
				}
			} else if cb.UniformSlot < 12 {
				if pid := scene.ParamID(cb.TargetSlot); pid > 0 && int(pid) < len(work.Params) {
					pe := &work.Params[pid]
					changed := false
					if cb.UniformSlot < 8 {
						idx := cb.UniformSlot - 4
						if pe.Color[idx] != val {
							pe.Color[idx] = val
							changed = true
						}
					} else {
						idx := cb.UniformSlot - 8
						if pe.Scalars[idx] != val {
							pe.Scalars[idx] = val
							changed = true
						}
					}
					if changed {
						work.MarkPoolDirty(scene.DirtyTrackParams, uint32(pid), 1)
						mutated++
						damage = projectSceneDamage(work, grid, damage, cb.ParentXF, cb.Bounds)
					}
				}
			}
		case TargetItemRadius:
			if int(cb.ItemSlot) < len(work.Items) && int(cb.ItemSlot) < len(work.Bounds) {
				rVal := max(val, 0)
				it, bd := &work.Items[cb.ItemSlot], &work.Bounds[cb.ItemSlot]
				xfIdx, flags := scene.UnpackXFFlags(it.XFFlags)
				clearedPacked := flags&scene.FlagRadii4Packed != 0
				if clearedPacked {
					it.XFFlags = scene.PackXFFlags(xfIdx, flags&^scene.FlagRadii4Packed)
					bd.XFFlags = it.XFFlags
				}
				if it.Extra0 != rVal || clearedPacked {
					it.Extra0 = rVal
					b.emitItemPatch(work, cb.ItemSlot)
					mutated++
					damage = projectSceneDamage(work, grid, damage, xfIdx, cb.Bounds)
				}
			}
		case TargetClipRadius:
			if ci := int(cb.TargetSlot); ci >= 0 && ci < len(work.Clips) {
				cl := &work.Clips[ci]
				rVal := max(val-cb.FromScalar[0], 0)
				newRadii := [4]float32{rVal, rVal, rVal, rVal}
				newFlags := (cl.Flags &^ uint32(scene.ClipFlagAxisRect)) | uint32(scene.ClipFlagUniform)
				if cl.Radii != newRadii || cl.Flags != newFlags {
					cl.Radii = newRadii
					cl.Flags = newFlags
					work.MarkPoolDirty(scene.DirtyTrackClips, uint32(ci), 1)
					mutated++
					damage = projectSceneDamage(work, grid, damage, cb.ParentXF, cb.Bounds)
				}
			}
		case TargetBorderWidth:
			if int(cb.ItemSlot) < len(work.Items) && int(cb.ItemSlot) < len(work.Bounds) {
				wVal := max(val, 0)
				it := &work.Items[cb.ItemSlot]
				if it.Param[0] != wVal {
					it.Param[0] = wVal
					syncRectOpaqueAndAlphaBounds(work, cb.ItemSlot)
					b.emitItemPatch(work, cb.ItemSlot)
					mutated++
					damage = projectSceneDamage(work, grid, damage, bindItemXF(work, &cb), cb.Bounds)
				}
			}
		case TargetLayerOpacity:
			if int(cb.TargetSlot) < len(work.LayerOps) {
				opVal := min(max(val, 0), 1)
				if work.LayerOps[cb.TargetSlot].Opacity != opVal {
					work.LayerOps[cb.TargetSlot].Opacity = opVal
					mutated++
					dmg := work.LayerOps[cb.TargetSlot].Bounds
					if dmg.W <= 0 || dmg.H <= 0 {
						damage = projectSceneDamage(work, grid, damage, cb.ParentXF, cb.Bounds)
					} else {
						damage = markSceneDamage(grid, damage, dmg)
					}
				}
			}
		case TargetCompositorOpacity:
			if idx := findCompositorLayer(work.CompositorLayers, cb.TargetSlot, uint32(cb.NodeID)); idx >= 0 {
				opVal := min(max(val, 0), 1)
				if work.CompositorLayers[idx].Opacity != opVal {
					work.CompositorLayers[idx].Opacity = opVal
					mutated++
					dmgXF := cb.ParentXF
					if dmgXF == 0 {
						dmgXF = work.CompositorLayers[idx].XFIdx
					}
					damage = projectSceneDamage(work, grid, damage, dmgXF, cb.Bounds)
				}
				if interActive || s.dirty || forceAll {
					b.directMutComp = append(b.directMutComp, work.CompositorLayers[idx].ID)
				}
			}
		}
	}
	return mutated, damage
}

func findCompositorLayer(layers []scene.CompositorLayer, hint uint32, id uint32) int {
	if int(hint) < len(layers) && (id == 0 || layers[hint].ID == id) {
		return int(hint)
	}
	if id != 0 {
		for i := range layers {
			if layers[i].ID == id {
				return i
			}
		}
	}
	return -1
}

func (b *ChannelBank) expandEnclosingLayerBounds(work *scene.GPUScene, itemSlot uint32, xfIdx uint16, localRect geom.RectF, grid *DirtyGrid, damage geom.RectF) (mutated int, outDamage geom.RectF) {
	outDamage = damage
	if len(work.LayerOps) == 0 || len(work.Spans) == 0 || localRect.W <= 0 || localRect.H <= 0 {
		return 0, outDamage
	}
	worldRect := localRect
	if int(xfIdx) < len(work.Transforms) {
		if pr, ok := scene.ProjectRectH(work.Transforms[xfIdx], localRect); ok {
			worldRect = pr
		}
	}
	if worldRect.W <= 0 || worldRect.H <= 0 {
		return 0, outDamage
	}
	type openLayer struct {
		opIdx     int
		startItem uint32
	}
	var stack [32]openLayer
	depth := 0
	expand := func(opIdx int) {
		op := &work.LayerOps[opIdx]
		if anc := b.findAnimAncestorBaseLocked(uint32(opIdx)); anc != nil && (!anc.restored || anc.reprojected) && op.Kind == anc.kind && op.SpanIdx == anc.spanIdx {
			anc.baseBounds = unionRectF(anc.baseBounds, worldRect)
			if anc.hasSpan {
				anc.baseSpanBounds = unionRectF(anc.baseSpanBounds, worldRect)
			}
		}
		expanded := unionRectF(op.Bounds, worldRect)
		if expanded != op.Bounds {
			outDamage = markSceneDamage(grid, markSceneDamage(grid, outDamage, op.Bounds), expanded)
			op.Bounds = expanded
			if int(op.SpanIdx) < len(work.Spans) {
				work.Spans[op.SpanIdx].Bounds = expanded
			}
			mutated++
		}
	}
	for opIdx := range work.LayerOps {
		op := &work.LayerOps[opIdx]
		switch op.Kind {
		case scene.LayerOpPush, scene.LayerOpEffect, scene.LayerOpMaskBegin:
			if int(op.SpanIdx) < len(work.Spans) && depth < len(stack) {
				stack[depth] = openLayer{opIdx: opIdx, startItem: work.Spans[op.SpanIdx].FirstItem}
				depth++
			}
		case scene.LayerOpPop, scene.LayerOpMaskEnd:
			if depth > 0 {
				depth--
				top := stack[depth]
				endItem := uint32(len(work.Items))
				if int(op.SpanIdx) < len(work.Spans) {
					endItem = work.Spans[op.SpanIdx].FirstItem
				}
				if itemSlot >= top.startItem && itemSlot < endItem {
					expand(top.opIdx)
				}
			}
		}
	}
	for i := 0; i < depth; i++ {
		if itemSlot >= stack[i].startItem {
			expand(stack[i].opIdx)
		}
	}
	return mutated, outDamage
}

func projectWorkClipChain(work *scene.GPUScene, clipIdx int32) (geom.RectF, bool) {
	if clipIdx < 0 || int(clipIdx) >= len(work.Clips) {
		return geom.RectF{}, false
	}
	var out geom.RectF
	has := false
	for ci, steps := clipIdx, 0; ci >= 0 && int(ci) < len(work.Clips) && steps < 64; steps++ {
		cn := work.Clips[ci]
		pr := geom.RectF{X: float64(cn.Rect[0]), Y: float64(cn.Rect[1]), W: float64(cn.Rect[2]), H: float64(cn.Rect[3])}
		if cn.XFIdx != 0 && int(cn.XFIdx) < len(work.Transforms) {
			if proj, okP := scene.ProjectRectH(work.Transforms[cn.XFIdx], pr); okP {
				pr = proj
			}
		}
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

func (b *ChannelBank) clipChainXFDirty(work *scene.GPUScene, clipIdx int32) bool {
	for ci, steps := clipIdx, 0; ci >= 0 && int(ci) < len(work.Clips) && steps < 64; steps++ {
		cn := work.Clips[ci]
		if cn.XFIdx != 0 && b.isXFDirty(uint16(cn.XFIdx)) {
			return true
		}
		if cn.ParentIdx == ci {
			break
		}
		ci = cn.ParentIdx
	}
	return false
}

func (b *ChannelBank) reprojectLayerGeos(meta *SceneMeta, work *scene.GPUScene, grid *DirtyGrid, forceAll bool) (mutated int, damage geom.RectF) {
	for _, lg := range meta.LayerGeos {
		if lg.Local.W <= 0 || lg.Local.H <= 0 || int(lg.OpIdx) >= len(work.LayerOps) || int(lg.XFIdx) >= len(work.Transforms) {
			continue
		}
		if !forceAll && !b.isXFDirty(lg.XFIdx) && (lg.ClipIdx < 0 || !b.clipChainXFDirty(work, lg.ClipIdx)) {
			continue
		}
		pr := lg.Local
		ok := true
		if lg.XFIdx != 0 {
			pr, ok = scene.ProjectRectH(work.Transforms[lg.XFIdx], lg.Local)
		}
		if ok && lg.ClipIdx >= 0 {
			if wc, okC := projectWorkClipChain(work, lg.ClipIdx); okC {
				x0, y0 := max(pr.X, wc.X), max(pr.Y, wc.Y)
				x1, y1 := min(pr.X+pr.W, wc.X+wc.W), min(pr.Y+pr.H, wc.Y+wc.H)
				pr = geom.RectF{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)}
			}
		}
		if ok {
			if op := &work.LayerOps[lg.OpIdx]; op != nil {
				if anc := b.findAnimAncestorBaseLocked(lg.OpIdx); anc != nil && op.Kind == anc.kind && op.SpanIdx == anc.spanIdx {
					anc.baseBounds = pr
					anc.hasSpan = int(op.SpanIdx) < len(work.Spans)
					if anc.hasSpan {
						anc.baseSpanBounds = pr
					} else {
						anc.baseSpanBounds = geom.RectF{}
					}
					anc.reprojected = true
					continue
				}
				if op.Bounds != pr {
					damage = markSceneDamage(grid, markSceneDamage(grid, damage, op.Bounds), pr)
					op.Bounds = pr
					if int(op.SpanIdx) < len(work.Spans) {
						work.Spans[op.SpanIdx].Bounds = pr
					}
					mutated++
				}
			}
		}
	}
	for _, og := range meta.OverlayGeos {
		if (!forceAll && !b.isXFDirty(og.XFIdx)) || int(og.LayerIdx) >= len(work.OverlayLayers) || int(og.XFIdx) >= len(work.Transforms) {
			continue
		}
		xf, ol := work.Transforms[og.XFIdx], &work.OverlayLayers[og.LayerIdx]
		if pr, ok := scene.ProjectRectH(xf, og.LocalRect); ok && ol.Rect != pr {
			ol.Rect, mutated = pr, mutated+1
		}
		if og.LocalClip.W > 0 && og.LocalClip.H > 0 {
			if pr, ok := scene.ProjectRectH(xf, og.LocalClip); ok && ol.Clip != pr {
				ol.Clip, mutated = pr, mutated+1
			}
		}
	}
	return mutated, damage
}

// ViewportNeedsMeta evaluates virtualized scroll windows from live SceneMeta against current ChanScroll values.
func (b *ChannelBank) ViewportNeedsMeta(meta *SceneMeta, dst []ViewportNeed) []ViewportNeed {
	dst = dst[:0]
	if meta == nil {
		return dst
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, vp := range meta.Viewports {
		ox, _ := b.valueLocked(vp.ScrollChannelX)
		oy, _ := b.valueLocked(vp.ScrollChannelY)
		if vp.TriggerThresholdPx > 0 {
			thresh := float64(vp.TriggerThresholdPx)
			if math.Abs(float64(ox-vp.OriginX)) <= thresh && math.Abs(float64(oy-vp.OriginY)) <= thresh {
				continue
			}
		}
		dst = append(dst, ViewportNeed{ViewportID: vp.ViewportID, OffsetX: ox, OffsetY: oy, ViewportW: vp.ViewportW, ViewportH: vp.ViewportH})
	}
	return dst
}

func (b *ChannelBank) emitItemPatch(work *scene.GPUScene, slot uint32) {
	if int(slot) < len(work.Items) {
		work.Patches = append(work.Patches, scene.PatchRec{Item: work.Items[slot], Slot: slot, Flags: uint32(scene.PatchItem)})
	}
}

// syncRectOpaqueAndAlphaBounds keeps FlagOpaqueRect in sync with live Item.Color0 alpha
// and collapses CullBounds to empty when both fill and border alpha reach 0 so CPU/GPU
// culling skips invisible leaf BindOpacity overlays (e.g. faded-out borders or veils).
func syncRectOpaqueAndAlphaBounds(work *scene.GPUScene, slot uint32) bool {
	if int(slot) >= len(work.Items) || int(slot) >= len(work.Bounds) {
		return false
	}
	it := &work.Items[slot]
	k, pid, aux := scene.UnpackItemKind(it.Kind)
	if k != scene.KindRect || pid != 0 {
		return false
	}
	bd := &work.Bounds[slot]
	changed := false
	xfIdx, flags := scene.UnpackXFFlags(it.XFFlags)
	if flags&(scene.FlagParamColor|scene.FlagSquircle|scene.FlagBevel) == 0 {
		wantOpq := it.Param[0] <= 0 && it.Color0[3] >= 0.999
		if hasOpq := flags&scene.FlagOpaqueRect != 0; wantOpq != hasOpq {
			if wantOpq {
				flags |= scene.FlagOpaqueRect
			} else {
				flags &^= scene.FlagOpaqueRect
			}
			packed := scene.PackXFFlags(xfIdx, flags)
			it.XFFlags, bd.XFFlags = packed, packed
			changed = true
		}
	}
	fillZero := it.Color0[3] <= 1e-4
	borderZero := it.Param[0] <= 0 || aux == 1
	if fillZero && borderZero {
		if bd.LX1 != bd.LX0 {
			bd.LX1 = bd.LX0
			changed = true
		}
	} else if bd.LX1 <= bd.LX0 && it.Geom[2] > 0 {
		bd.LX0 = it.Geom[0]
		bd.LX1 = it.Geom[0] + it.Geom[2]
		changed = true
	}
	return changed
}

func (b *ChannelBank) resolve(id ChannelID) (*channelSlot, uint32) {
	if !id.Valid() {
		return nil, 0
	}
	slot := id.Slot()
	if int(slot) >= len(b.slots) {
		return nil, 0
	}
	s := &b.slots[slot]
	if !s.alive || uint32(s.gen) != id.Gen() {
		return nil, 0
	}
	return s, slot
}

func (b *ChannelBank) markActive(slot uint32) {
	if int(slot) < len(b.inActive) && !b.inActive[slot] {
		b.inActive[slot] = true
		b.activeList = append(b.activeList, slot)
		b.ActiveChannelCount = len(b.activeList)
	}
}

func (b *ChannelBank) markChanged(slot uint32) { b.changed = append(b.changed, slot) }

func (b *ChannelBank) allocScroll() int32 {
	if n := len(b.freeScrolls); n > 0 {
		idx := b.freeScrolls[n-1]
		b.freeScrolls = b.freeScrolls[:n-1]
		b.scrolls[idx] = motion.ScrollState{}
		return idx
	}
	idx := int32(len(b.scrolls))
	b.scrolls = append(b.scrolls, motion.ScrollState{})
	return idx
}

func (b *ChannelBank) evalOperand(id ChannelID, fallback float32) float32 {
	if s, _ := b.resolve(id); s != nil {
		return s.value
	}
	return fallback
}

func (b *ChannelBank) rebuildTopo() {
	b.topoDirty = false
	b.exprOrder = b.exprOrder[:0]
	if cap(b.topoState) < len(b.slots) {
		b.topoState = make([]uint8, len(b.slots))
	} else {
		b.topoState = b.topoState[:len(b.slots)]
		clear(b.topoState)
	}
	for slot := 1; slot < len(b.slots); slot++ {
		if s := &b.slots[slot]; s.alive && s.kind == ChanExpr && b.topoState[slot] == 0 {
			b.visitExpr(uint32(slot))
		}
	}
}

func (b *ChannelBank) visitExpr(slot uint32) {
	if int(slot) >= len(b.slots) || b.topoState[slot] != 0 {
		return
	}
	b.topoState[slot] = 1
	s := &b.slots[slot]
	if s.alive && s.kind == ChanExpr {
		for _, dep := range [3]ChannelID{s.exprArgA, s.exprArgB, s.exprArgT} {
			if ds, dSlot := b.resolve(dep); ds != nil && ds.kind == ChanExpr && b.topoState[dSlot] == 0 {
				b.visitExpr(dSlot)
			}
		}
		b.exprOrder = append(b.exprOrder, slot)
	}
	b.topoState[slot] = 2
}

func mixBindColor(cb *ChannelBind, t float32) [4]float32 {
	if cb.MixOklab {
		return scene.OklabPremulLerp(cb.FromColor, cb.ToColor, min(max(t, 0), 1))
	}
	return mix4(cb.FromColor, cb.ToColor, t)
}

func mix4(a, b [4]float32, t float32) [4]float32 {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	return [4]float32{a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t, a[2] + (b[2]-a[2])*t, a[3] + (b[3]-a[3])*t}
}
