// Package probe provides zero-overhead runtime-togglable frame telemetry,
// granular bitmask gating, lazy fixed rings, jank outlier capture,
// wakeup/rebuild attribution, input/memory/span diagnostics, and debug overlays.
// When disabled, checks compile down to a single atomic load with zero mutex
// acquisition, zero ring storage allocation, and zero heap allocations.
package probe

import (
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ringCap      = 256
	jankRingCap  = 32
	inputRingCap = 128
	memRingCap   = 64
	spanRingCap  = 256

	defaultJankBudget = time.Second / 60
)

// Mask selectively enables individual Probe telemetry subsystems at runtime.
type Mask uint32

const (
	MaskOff         Mask = 0
	MaskFrame       Mask = 1 << iota // frame totals, wake, dirty, draws, uploads
	MaskPhases                       // 9-phase timing breakdown
	MaskJank                         // sticky [32] outlier ring
	MaskAttribution                  // wake/dirty histograms + ScopeAttribution ring
	MaskMemory                       // lock-free atlas/image/scene counts + MemSample ring
	MaskInput                        // [128] pointer/key/focus/hit-test ring
	MaskSpans                        // [128] TagStats + [256] SpanRecord custom spans
	MaskGPU                          // L0/RDG GPU pass & telemetry counters

	MaskDefault = MaskFrame | MaskPhases | MaskJank | MaskAttribution | MaskGPU | MaskMemory
	MaskAll     = MaskFrame | MaskPhases | MaskJank | MaskAttribution | MaskGPU | MaskMemory | MaskInput | MaskSpans
)

// ParseMask parses ETCH_PROBE values ("0"/"off", "1"/"true"/"default", "all",
// or comma-separated feature names such as "frame,jank,input").
func ParseMask(v string) Mask {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "", "0", "false", "off", "no", "none":
		return MaskOff
	case "1", "true", "on", "yes", "default":
		return MaskDefault
	case "all":
		return MaskAll
	}
	var m Mask
	for part := range strings.SplitSeq(s, ",") {
		switch strings.TrimSpace(part) {
		case "frame", "frames":
			m |= MaskFrame
		case "phase", "phases":
			m |= MaskPhases | MaskFrame
		case "jank", "slow":
			m |= MaskJank | MaskFrame
		case "attr", "attribution", "scope", "scopes":
			m |= MaskAttribution | MaskFrame
		case "gpu", "clips", "clip":
			m |= MaskGPU | MaskFrame
		case "mem", "memory":
			m |= MaskMemory
		case "input", "hit":
			m |= MaskInput
		case "span", "spans":
			m |= MaskSpans
		case "default":
			m |= MaskDefault
		case "all":
			m |= MaskAll
		}
	}
	return m
}

// ParseMaskExact parses comma-separated feature names into their exact Mask bits
// without adding implied companion bits (e.g. "jank" parses to MaskJank only, not
// MaskJank|MaskFrame). Used by `probe mask clear` so clearing one subsystem never
// clobbers unrelated bits such as MaskFrame.
func ParseMaskExact(v string) Mask {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "", "0", "false", "off", "no", "none":
		return MaskOff
	case "1", "true", "on", "yes", "default":
		return MaskDefault
	case "all":
		return MaskAll
	}
	var m Mask
	for part := range strings.SplitSeq(s, ",") {
		switch strings.TrimSpace(part) {
		case "frame", "frames":
			m |= MaskFrame
		case "phase", "phases":
			m |= MaskPhases
		case "jank", "slow":
			m |= MaskJank
		case "attr", "attribution", "scope", "scopes":
			m |= MaskAttribution
		case "gpu", "clips", "clip":
			m |= MaskGPU
		case "mem", "memory":
			m |= MaskMemory
		case "input", "hit":
			m |= MaskInput
		case "span", "spans":
			m |= MaskSpans
		case "default":
			m |= MaskDefault
		case "all":
			m |= MaskAll
		}
	}
	return m
}

// Phase identifies a pipeline stage within a single rendered frame.
type Phase uint8

const (
	PhaseInput Phase = iota
	PhaseAnimate
	PhaseBuild
	PhaseLayout
	PhaseCompile
	PhaseGPUEncode
	PhaseGPUPresent
	PhaseAccess
	PhaseCount
)

func (p Phase) String() string {
	switch p {
	case PhaseInput:
		return "input"
	case PhaseAnimate:
		return "animate"
	case PhaseBuild:
		return "build"
	case PhaseLayout:
		return "layout"
	case PhaseCompile:
		return "compile"
	case PhaseGPUEncode:
		return "gpu-encode"
	case PhaseGPUPresent:
		return "gpu-present"
	case PhaseAccess:
		return "access"
	default:
		return "unknown"
	}
}

// WakeReason identifies why a frame was scheduled.
type WakeReason uint8

const (
	WakeNone WakeReason = iota
	WakeInput
	WakeMotion
	WakeDirty
	WakeEnv
	WakeResize
	WakeExplicit
	WakeCount
)

func (w WakeReason) String() string {
	switch w {
	case WakeNone:
		return "none"
	case WakeInput:
		return "input"
	case WakeMotion:
		return "motion"
	case WakeDirty:
		return "dirty"
	case WakeEnv:
		return "env"
	case WakeResize:
		return "resize"
	case WakeExplicit:
		return "explicit"
	default:
		return "unknown"
	}
}

// AttributionReason explains why a retained scope or root pass rebuilt.
type AttributionReason uint8

const (
	ReasonDirtyScope AttributionReason = iota
	ReasonEnvChange
	ReasonStateMutation
	ReasonStructuralWatch
	ReasonRootFallback
)

// OverlayMode configures optional in-GPU debug visualizations rendered in L1.4.
type OverlayMode uint8

const (
	OverlayOff OverlayMode = iota
	OverlayDamage
	OverlayRebuildHotspots
	OverlayLayout
	OverlayHits
	OverlayAll
)

// String returns the canonical ctl/wire name for o.
func (o OverlayMode) String() string {
	switch o {
	case OverlayDamage:
		return "damage"
	case OverlayRebuildHotspots:
		return "rebuilds"
	case OverlayLayout:
		return "layout"
	case OverlayHits:
		return "hits"
	case OverlayAll:
		return "all"
	default:
		return "off"
	}
}

// ParseOverlayMode parses ETCH_PROBE_OVERLAY values.
func ParseOverlayMode(v string) OverlayMode {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "off", "no", "none":
		return OverlayOff
	case "damage":
		return OverlayDamage
	case "rebuilds", "rebuild", "hotspots":
		return OverlayRebuildHotspots
	case "layout", "boxes", "box":
		return OverlayLayout
	case "hits", "hit":
		return OverlayHits
	case "1", "true", "on", "yes", "all":
		return OverlayAll
	default:
		return OverlayOff
	}
}

// FrameFlags distinguishes steady-state frames from cold-resume/overlay/jank outliers.
type FrameFlags uint8

const (
	FrameFlagColdResume    FrameFlags = 1 << iota // first frame after resize, show, or device loss
	FrameFlagOverlayActive                        // GPU debug overlay primitives active this frame
	FrameFlagJank                                 // frame exceeded budget or skipped
)

// FrameRecord holds pointer-free per-frame telemetry sampled by Recorder.
type FrameRecord struct {
	Seq                uint64
	Frame              uint64
	Timestamp          time.Duration
	FrameBudget        time.Duration
	Total              time.Duration
	Phases             [PhaseCount]time.Duration
	DirtyMask          uint8
	Wake               WakeReason
	WakeSourceTag      SpanTag `json:"-"`
	Flags              FrameFlags
	ResidencyTier      uint8
	RebuiltScopes      uint32
	RootRebuild        bool
	Skipped            bool
	Draws              uint32
	Instances          uint32
	UploadedBytes      uint64
	DamageRects        uint32
	BlurPasses         uint32
	FullDamage         bool
	ImageCacheBytes    uint64
	PurgeableBytes     uint64
	GCCycles           uint32        `json:"gc_cycles,omitzero"`
	GCPauseNS          uint64        `json:"gc_pause_ns,omitzero"`
	TextShapesCold     uint32        `json:"text_shapes_cold,omitzero"`
	TextShapeNS        int64         `json:"text_shape_ns,omitzero"`
	GlyphsRasterized   uint32        `json:"glyphs_rasterized,omitzero"`
	LayoutNodesVisited uint32        `json:"layout_nodes_visited,omitzero"`
	UploadBytesSlab    uint64        `json:"upload_bytes_slab,omitzero"`
	UploadBytesAtlas   uint64        `json:"upload_bytes_atlas,omitzero"`
	HostWait           time.Duration `json:"host_wait_ns,omitzero"`
	ItemCount          uint32        `json:"item_count,omitzero"`
	ParamCount         uint32        `json:"param_count,omitzero"`
	TransformCount     uint32        `json:"transform_count,omitzero"`
	ClipCount          uint32        `json:"clip_count,omitzero"`
	GlyphRunCount      uint32        `json:"glyph_run_count,omitzero"`
	ActiveChannels     uint32        `json:"active_channels,omitzero"`
	ActiveInteractiveLeases uint32        `json:"active_interactive_leases,omitzero"`
	BufferAgeHits      uint32        `json:"buffer_age_hits,omitzero"`
	CullMode           uint8         `json:"cull_mode,omitzero"`
	MemorylessDepth    uint8         `json:"memoryless_depth,omitzero"`
	ScratchRTBytes     uint64        `json:"scratch_rt_bytes,omitzero"`
	SnapshotBuildNS    int64         `json:"snapshot_build_ns,omitzero"`
}

// ScopeAttribution records why a specific retained scope ran on a frame.
type ScopeAttribution struct {
	Seq     uint64
	Frame   uint64
	ScopeID uint32
	Reason  AttributionReason
}

// Summary aggregates p50/p95/max timings, clip tiers, and histograms over buffered frames.
type Summary struct {
	Epoch           uint64
	TotalFrames     uint64
	Wakeups         uint64
	RootRebuilds    uint64
	JankCount       uint64
	Buffered        int
	ColdResumeCnt   int
	OverlayFrames   int
	TotalP50        time.Duration
	TotalP95        time.Duration
	TotalMax        time.Duration
	PhaseP95        [PhaseCount]time.Duration
	PhaseMax        [PhaseCount]time.Duration
	AvgUploadBytes  uint64
	FullDamageCnt   int
	WakeHist        [WakeCount]uint64
	DirtyHist       [8]uint64
	ActiveIntervals int
	DtP50           time.Duration
	DtP90           time.Duration
	DtP95           time.Duration
	DtMax           time.Duration
	MissedVSyncCnt  int
	EffectiveFPS    float64
}

type probeStore struct {
	head  int
	count int
	ring  [ringCap]FrameRecord

	jankHead  int
	jankCount int
	jankRing  [jankRingCap]FrameRecord

	attrHead  int
	attrCount int
	attrRing  [ringCap]ScopeAttribution

	inputHead  int
	inputCount int
	inputRing  [inputRingCap]InputRecord

	memHead  int
	memCount int
	memRing  [memRingCap]MemSample

	spanHead  int
	spanCount int
	spanRing  [spanRingCap]SpanRecord
	spanStats [MaxSpanTags]SpanTagStats

	bucketHead  int
	bucketCount int
	buckets     [bucketCap]SecondBucket
}

var (
	globalMask atomic.Uint32
	defaultRec = NewRecorderMask(ParseMask(os.Getenv("ETCH_PROBE")))
)

func init() {
	if mode := ParseOverlayMode(os.Getenv("ETCH_PROBE_OVERLAY")); mode != OverlayOff {
		defaultRec.SetOverlay(mode)
	}
}

// Enabled reports whether global probe recording or the default recorder is active.
func Enabled() bool { return globalMask.Load() != 0 || defaultRec.Enabled() }

// SetEnabled enables (MaskDefault) or disables (MaskOff) global probe recording.
// Passing false clears both globalMask and the default recorder's local mask so
// ETCH_PROBE-initialized sessions can always be disabled cleanly at runtime.
func SetEnabled(v bool) {
	if v {
		globalMask.Store(uint32(MaskDefault))
		return
	}
	globalMask.Store(uint32(MaskOff))
	defaultRec.SetMask(MaskOff)
}

// GlobalMask returns the process-wide probe Mask.
func GlobalMask() Mask { return Mask(globalMask.Load()) }

// SetGlobalMask updates the process-wide probe Mask.
func SetGlobalMask(m Mask) { globalMask.Store(uint32(m)) }

// ClearGlobalMask clears the specified bits from the process-wide probe Mask
// without setting any new bits on non-default Recorder instances.
func ClearGlobalMask(bits Mask) {
	if bits == MaskOff {
		return
	}
	for {
		old := globalMask.Load()
		next := old &^ uint32(bits)
		if next == old || globalMask.CompareAndSwap(old, next) {
			return
		}
	}
}

// Default returns the process-wide default probe Recorder.
func Default() *Recorder { return defaultRec }

// Recorder captures lazily allocated, fixed-ring telemetry gated by an atomic Mask.
type Recorder struct {
	mask         atomic.Uint32
	overlay      atomic.Uint32
	jankBudgetNS atomic.Int64
	memStride    atomic.Uint64

	frames       atomic.Uint64
	wakeups      atomic.Uint64
	rootRebuilds atomic.Uint64
	jankTotal    atomic.Uint64
	seq          atomic.Uint64
	epoch        atomic.Uint64

	wakeHist  [WakeCount]atomic.Uint64
	dirtyHist [8]atomic.Uint64

	store atomic.Pointer[probeStore]
	mu    sync.Mutex

	overlayNotifyMu sync.Mutex
	overlayMu       sync.Mutex
	overlayNextID   uint64
	overlayHooks    []overlayListener

	// Live atomic-gated event observers (nil snapshot & 0 mask when idle).
	obsMask   atomic.Uint32
	obs       atomic.Pointer[observerSnapshot]
	obsMu     sync.Mutex
	obsNextID uint64
	obsList   []registeredObserver

	// T2 Dashcam trigger state (0 allocs once armed; nil incident when clear).
	trigState    atomic.Uint32
	trigSpec     TriggerSpec
	trigPostLeft uint16
	trigReason   TriggerMask
	trigFrame    uint64
	incident     *IncidentSnapshot

	// T3 on-demand deep RAM capture (nil slice when stopped/released).
	captureActive atomic.Bool
	captureBuf    []FrameRecord
	captureCap    int
	captureHead   int
	captureCount  int
	captureWrap   bool

	// GC pause attribution state (protected strictly by gcMu, NEVER nested with r.mu).
	gcMu               sync.Mutex
	gcStats            debug.GCStats
	hasJankGCWatermark bool
	lastJankNumGC      int64
	lastJankPauseEnd   time.Time
}

// NewRecorder creates a Recorder initialized to MaskDefault when enabled is true.
func NewRecorder(enabled bool) *Recorder {
	if enabled {
		return NewRecorderMask(MaskDefault)
	}
	return NewRecorderMask(MaskOff)
}

// NewRecorderMask creates a Recorder initialized to m (allocating zero ring storage while m == 0).
func NewRecorderMask(m Mask) *Recorder {
	r := &Recorder{}
	r.mask.Store(uint32(m))
	return r
}

// Mask returns the active telemetry Mask (combining local, global, and observer masks).
func (r *Recorder) Mask() Mask {
	if r == nil {
		return MaskOff
	}
	return Mask(r.mask.Load() | globalMask.Load() | r.obsMask.Load())
}

// Has reports whether any bit in bits is active on r.
func (r *Recorder) Has(bits Mask) bool {
	return r.Mask()&bits != 0
}

func (r *Recorder) triggerActive() bool {
	if r == nil {
		return false
	}
	st := TriggerState(r.trigState.Load())
	return st == TriggerArmed || st == TriggerCollecting
}

// Enabled reports whether frame telemetry, deep capture, an active Dashcam
// trigger (armed or collecting), or a frame observer is active on r.
func (r *Recorder) Enabled() bool {
	if r == nil {
		return false
	}
	return r.Mask() != MaskOff || r.captureActive.Load() || r.triggerActive() || r.hasFrameObservers()
}

// WantInput reports whether input telemetry should be recorded or observed.
func (r *Recorder) WantInput() bool {
	return r != nil && (r.Has(MaskInput) || r.hasInputObservers())
}

// WantScope reports whether scope attribution should be recorded or observed.
func (r *Recorder) WantScope() bool {
	return r != nil && (r.Has(MaskAttribution) || r.hasScopeObservers())
}

// SetEnabled toggles r's local mask between MaskDefault and MaskOff.
func (r *Recorder) SetEnabled(v bool) {
	if v {
		r.SetMask(MaskDefault)
		return
	}
	r.SetMask(MaskOff)
}

// SetMask sets r's local telemetry Mask.
func (r *Recorder) SetMask(m Mask) {
	if r != nil {
		r.mask.Store(uint32(m))
	}
}

// EnableMask turns on the specified bits in r's local Mask.
func (r *Recorder) EnableMask(bits Mask) {
	if r == nil || bits == MaskOff {
		return
	}
	for {
		old := r.mask.Load()
		next := old | uint32(bits)
		if next == old || r.mask.CompareAndSwap(old, next) {
			return
		}
	}
}

// DisableMask clears the specified bits in r's local Mask.
func (r *Recorder) DisableMask(bits Mask) {
	if r == nil || bits == MaskOff {
		return
	}
	for {
		old := r.mask.Load()
		next := old &^ uint32(bits)
		if next == old || r.mask.CompareAndSwap(old, next) {
			return
		}
	}
}

// HasStorage reports whether lazy ring storage is currently allocated on r.
func (r *Recorder) HasStorage() bool {
	return r != nil && r.store.Load() != nil
}

// SetJankBudget overrides the slow-frame capture threshold (<=0 uses per-frame RefreshPeriod / 16.67ms).
func (r *Recorder) SetJankBudget(d time.Duration) {
	if r != nil {
		r.jankBudgetNS.Store(d.Nanoseconds())
	}
}

// JankBudget returns the custom slow-frame budget override (0 = automatic).
func (r *Recorder) JankBudget() time.Duration {
	if r == nil {
		return 0
	}
	return time.Duration(r.jankBudgetNS.Load())
}

// SetMemSampleStride sets optional strided Go ReadMemStats cadence per N frames (0 = on-demand only).
func (r *Recorder) SetMemSampleStride(n uint64) {
	if r != nil {
		r.memStride.Store(n)
	}
}

// MemSampleStride returns the configured Go ReadMemStats cadence (0 = on-demand only).
func (r *Recorder) MemSampleStride() uint64 {
	if r == nil {
		return 0
	}
	return r.memStride.Load()
}

// Epoch returns the audit epoch incremented on every Reset/Release.
func (r *Recorder) Epoch() uint64 {
	if r == nil {
		return 0
	}
	return r.epoch.Load()
}

// Overlay returns the active debug overlay mode on r.
func (r *Recorder) Overlay() OverlayMode {
	if r == nil {
		return OverlayOff
	}
	return OverlayMode(r.overlay.Load())
}

// SetOverlay sets the debug overlay mode on r and notifies registered overlay listeners.
func (r *Recorder) SetOverlay(m OverlayMode) {
	if r == nil {
		return
	}
	r.overlayNotifyMu.Lock()
	defer r.overlayNotifyMu.Unlock()
	prev := OverlayMode(r.overlay.Swap(uint32(m)))
	if prev == m {
		return
	}
	r.overlayMu.Lock()
	var buf [8]func(OverlayMode)
	hooks := buf[:0]
	for i := range r.overlayHooks {
		if r.overlayHooks[i].fn != nil {
			hooks = append(hooks, r.overlayHooks[i].fn)
		}
	}
	r.overlayMu.Unlock()
	for _, fn := range hooks {
		fn(m)
	}
}

type overlayListener struct {
	id uint64
	fn func(OverlayMode)
}

// OnOverlayChange registers a callback invoked whenever SetOverlay changes the active
// overlay mode, returning an idempotent unregister function.
func (r *Recorder) OnOverlayChange(fn func(OverlayMode)) func() {
	if r == nil || fn == nil {
		return func() {}
	}
	r.overlayMu.Lock()
	r.overlayNextID++
	id := r.overlayNextID
	r.overlayHooks = append(r.overlayHooks, overlayListener{id: id, fn: fn})
	r.overlayMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.overlayMu.Lock()
			for i := range r.overlayHooks {
				if r.overlayHooks[i].id == id {
					r.overlayHooks = slices.Delete(r.overlayHooks, i, i+1)
					break
				}
			}
			r.overlayMu.Unlock()
		})
	}
}

// Frames returns total recorded frame count.
func (r *Recorder) Frames() uint64 {
	if r == nil {
		return 0
	}
	return r.frames.Load()
}

// Wakeups returns total wakeup count recorded on r.
func (r *Recorder) Wakeups() uint64 {
	if r == nil {
		return 0
	}
	return r.wakeups.Load()
}

// RootRebuilds returns total root rebuilds recorded on r.
func (r *Recorder) RootRebuilds() uint64 {
	if r == nil {
		return 0
	}
	return r.rootRebuilds.Load()
}

// JankCount returns total slow/skipped outlier frames observed (excluding cold-resume and overlay-active frames).
func (r *Recorder) JankCount() uint64 {
	if r == nil {
		return 0
	}
	return r.jankTotal.Load()
}

// NoteWakeup increments wakeup attribution when enabled using a lock-free atomic add.
func (r *Recorder) NoteWakeup() {
	r.NoteWakeupReason(WakeNone)
}

// NoteWakeupReason increments wakeup totals and per-reason histogram lock-free.
func (r *Recorder) NoteWakeupReason(reason WakeReason) {
	m := r.Mask()
	if m == MaskOff {
		return
	}
	r.wakeups.Add(1)
	if m&MaskAttribution != 0 && reason < WakeCount {
		r.wakeHist[reason].Add(1)
	}
}

func (r *Recorder) ensureStoreLocked() *probeStore {
	if st := r.store.Load(); st != nil {
		return st
	}
	st := &probeStore{}
	r.store.Store(st)
	return st
}

// Record pushes rec into r's lazily allocated fixed rings if frame telemetry is enabled.
func (r *Recorder) Record(rec FrameRecord) {
	m := r.Mask()
	capturing := r != nil && r.captureActive.Load()
	trigActive := r.triggerActive()
	hasObs := r.hasFrameObservers()
	if m&(MaskFrame|MaskPhases|MaskJank|MaskAttribution|MaskGPU|MaskMemory) == 0 && !capturing && !trigActive && !hasObs {
		return
	}

	// Sample GC pause stats OUTSIDE r.mu (and using STW-free debug.ReadGCStats)
	// only when this frame qualifies as a non-cold, non-overlay jank outlier.
	var (
		sampledGC bool
		gcCycles  uint32
		gcPauseNS uint64
	)
	if m&MaskJank != 0 && r.Overlay() == OverlayOff && rec.Flags&(FrameFlagColdResume|FrameFlagOverlayActive) == 0 {
		budget := time.Duration(r.jankBudgetNS.Load())
		if budget <= 0 {
			budget = rec.FrameBudget
		}
		if budget <= 0 {
			budget = defaultJankBudget
		}
		if rec.Total > budget || rec.Skipped {
			gcCycles, gcPauseNS = r.sampleJankGC(rec.Total)
			sampledGC = true
		}
	}

	r.mu.Lock()
	m = r.Mask()
	capturing = r.captureActive.Load()
	trigActive = r.triggerActive()
	hasObs = r.hasFrameObservers()
	wantRing := m&(MaskFrame|MaskPhases|MaskJank|MaskAttribution|MaskGPU|MaskMemory) != 0 || capturing || trigActive
	if !wantRing && !hasObs {
		r.mu.Unlock()
		return
	}
	rec.Seq = r.seq.Add(1)
	if r.Overlay() != OverlayOff {
		rec.Flags |= FrameFlagOverlayActive
	}
	n := r.frames.Add(1)
	if rec.Frame == 0 {
		rec.Frame = n
	}
	if rec.RootRebuild {
		r.rootRebuilds.Add(1)
	}
	if wantRing {
		st := r.ensureStoreLocked()
		if m&MaskAttribution != 0 && rec.DirtyMask != 0 {
			for b := range 8 {
				if rec.DirtyMask&(1<<b) != 0 {
					r.dirtyHist[b].Add(1)
				}
			}
		}
		isJank := false
		if m&MaskJank != 0 && rec.Flags&(FrameFlagColdResume|FrameFlagOverlayActive) == 0 {
			budget := time.Duration(r.jankBudgetNS.Load())
			if budget <= 0 {
				budget = rec.FrameBudget
			}
			if budget <= 0 {
				budget = defaultJankBudget
			}
			if rec.Total > budget || rec.Skipped {
				isJank = true
				rec.Flags |= FrameFlagJank
				if sampledGC {
					rec.GCCycles = gcCycles
					rec.GCPauseNS = gcPauseNS
				}
				r.jankTotal.Add(1)
				st.jankRing[st.jankHead] = rec
				st.jankHead = (st.jankHead + 1) & (jankRingCap - 1)
				if st.jankCount < jankRingCap {
					st.jankCount++
				}
			}
		}
		foldBucketLocked(st, &rec, isJank)
		st.ring[st.head] = rec
		st.head = (st.head + 1) & (ringCap - 1)
		if st.count < ringCap {
			st.count++
		}
		if capturing {
			r.recordCaptureLocked(rec)
		}
		if trigActive {
			r.stepTriggerLocked(st, &rec, isJank)
		}
	}
	r.mu.Unlock()
	if hasObs {
		r.notifyFrame(rec)
	}
}

const gcStatsRingBufCap = 520 // >= 2*256+3 (515) avoids stdlib ReadGCStats slice reallocation

// sampleJankGC reads GC pause history via STW-free debug.ReadGCStats under gcMu
// (strictly outside r.mu) and attributes only pauses falling within this frame's
// recency window that have not already been attributed to a prior jank frame.
func (r *Recorder) sampleJankGC(frameTotal time.Duration) (cycles uint32, pauseNS uint64) {
	if r == nil {
		return 0, 0
	}
	r.gcMu.Lock()
	defer r.gcMu.Unlock()

	if cap(r.gcStats.Pause) < gcStatsRingBufCap {
		r.gcStats.Pause = make([]time.Duration, 0, gcStatsRingBufCap)
	}
	if cap(r.gcStats.PauseEnd) < gcStatsRingBufCap {
		r.gcStats.PauseEnd = make([]time.Time, 0, gcStatsRingBufCap)
	}
	r.gcStats.PauseQuantiles = nil

	now := time.Now()
	debug.ReadGCStats(&r.gcStats)

	if r.gcStats.NumGC <= 0 {
		r.hasJankGCWatermark = true
		r.lastJankNumGC = 0
		return 0, 0
	}

	n := min(len(r.gcStats.Pause), len(r.gcStats.PauseEnd))
	maxNew := n
	if r.hasJankGCWatermark {
		if r.gcStats.NumGC <= r.lastJankNumGC {
			return 0, 0
		}
		if diff := r.gcStats.NumGC - r.lastJankNumGC; diff < int64(maxNew) {
			maxNew = int(diff)
		}
	}

	win := max(frameTotal+25*time.Millisecond, 50*time.Millisecond)
	cutoff := now.Add(-win)

	for i := range maxNew {
		end := r.gcStats.PauseEnd[i]
		if end.IsZero() {
			break
		}
		if end.Before(cutoff) {
			break
		}
		// Tolerate minor backward wall-clock skew; skip only implausibly future timestamps.
		if end.Sub(now) > time.Second {
			continue
		}
		if r.hasJankGCWatermark && !r.lastJankPauseEnd.IsZero() && end.Before(r.lastJankPauseEnd) {
			break
		}
		cycles++
		if p := r.gcStats.Pause[i]; p > 0 {
			pauseNS += uint64(p)
		}
	}

	r.hasJankGCWatermark = true
	r.lastJankNumGC = r.gcStats.NumGC
	if len(r.gcStats.PauseEnd) > 0 {
		r.lastJankPauseEnd = r.gcStats.PauseEnd[0]
	}
	return cycles, pauseNS
}

// RecordScope pushes a scope rebuild attribution event if MaskAttribution is enabled.
func (r *Recorder) RecordScope(frame uint64, scopeID uint32, reason AttributionReason) {
	wantRing := r.Has(MaskAttribution)
	hasObs := r.hasScopeObservers()
	if !wantRing && !hasObs {
		return
	}
	var attr ScopeAttribution
	r.mu.Lock()
	wantRing = r.Has(MaskAttribution)
	hasObs = r.hasScopeObservers()
	if wantRing || hasObs {
		attr = ScopeAttribution{
			Seq:     r.seq.Add(1),
			Frame:   frame,
			ScopeID: scopeID,
			Reason:  reason,
		}
		if wantRing {
			st := r.ensureStoreLocked()
			st.attrRing[st.attrHead] = attr
			st.attrHead = (st.attrHead + 1) & (ringCap - 1)
			if st.attrCount < ringCap {
				st.attrCount++
			}
		}
	}
	r.mu.Unlock()
	if hasObs {
		r.notifyScope(attr)
	}
}

// Reset clears all buffered samples, histograms, and counters while retaining ring storage
// so starting a new audit epoch causes zero allocations.
func (r *Recorder) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if st := r.store.Load(); st != nil {
		st.head, st.count = 0, 0
		st.jankHead, st.jankCount = 0, 0
		st.attrHead, st.attrCount = 0, 0
		st.inputHead, st.inputCount = 0, 0
		st.memHead, st.memCount = 0, 0
		st.spanHead, st.spanCount = 0, 0
		st.bucketHead, st.bucketCount = 0, 0
		clear(st.spanStats[:])
	}
	r.captureHead = 0
	r.captureCount = 0
	r.frames.Store(0)
	r.wakeups.Store(0)
	r.rootRebuilds.Store(0)
	r.jankTotal.Store(0)
	for i := range r.wakeHist {
		r.wakeHist[i].Store(0)
	}
	for i := range r.dirtyHist {
		r.dirtyHist[i].Store(0)
	}
	r.epoch.Add(1)
	r.mu.Unlock()
	r.resetJankGCWatermark(false)
}

func (r *Recorder) resetJankGCWatermark(releaseBuf bool) {
	r.gcMu.Lock()
	r.hasJankGCWatermark = false
	r.lastJankNumGC = 0
	r.lastJankPauseEnd = time.Time{}
	if releaseBuf {
		r.gcStats.Pause = nil
		r.gcStats.PauseEnd = nil
		r.gcStats.PauseQuantiles = nil
	}
	r.gcMu.Unlock()
}

// Release clears all telemetry and drops the lazy probeStore, incident, and capture slice
// so memory overhead returns to 0 KB.
func (r *Recorder) Release() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.store.Store(nil)
	r.incident = nil
	r.trigSpec.Mask = TriggerNone
	r.trigPostLeft = 0
	r.trigState.Store(uint32(TriggerDisarmed))
	r.captureActive.Store(false)
	r.captureBuf = nil
	r.captureCap = 0
	r.captureHead = 0
	r.captureCount = 0
	r.frames.Store(0)
	r.wakeups.Store(0)
	r.rootRebuilds.Store(0)
	r.jankTotal.Store(0)
	for i := range r.wakeHist {
		r.wakeHist[i].Store(0)
	}
	for i := range r.dirtyHist {
		r.dirtyHist[i].Store(0)
	}
	r.epoch.Add(1)
	r.mu.Unlock()
	r.resetJankGCWatermark(true)
}

// LastFrame returns the most recently buffered FrameRecord without copying the ring.
func (r *Recorder) LastFrame() (FrameRecord, bool) {
	if r == nil {
		return FrameRecord{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.store.Load()
	if st == nil || st.count == 0 {
		return FrameRecord{}, false
	}
	return st.ring[(st.head-1)&(ringCap-1)], true
}

// StreamSnapshot holds an atomic cross-ring delta cut captured under a single r.mu acquisition.
type StreamSnapshot struct {
	Epoch      uint64
	LastSeq    uint64
	LastMemSeq uint64
	Summary    Summary
	Frames     []FrameRecord
	Janks      []FrameRecord
	Buckets    []SecondBucket
	Inputs     []InputRecord
	Scopes     []ScopeAttribution
	Spans      []SpanRecord
	Memory     []MemSample
}

// SnapshotSince captures all rings and summary inputs atomically under a single r.mu lock,
// then releases r.mu before computing summary percentiles so no records are dropped across
// shared sequence numbers and r.mu is never held during sorting or I/O.
func (r *Recorder) SnapshotSince(dst *StreamSnapshot, sinceSeq, sinceMemSeq uint64, sinceBucket int64) {
	if dst == nil {
		return
	}
	dst.Frames = dst.Frames[:0]
	dst.Janks = dst.Janks[:0]
	dst.Buckets = dst.Buckets[:0]
	dst.Inputs = dst.Inputs[:0]
	dst.Scopes = dst.Scopes[:0]
	dst.Spans = dst.Spans[:0]
	dst.Memory = dst.Memory[:0]
	dst.LastSeq = sinceSeq
	dst.LastMemSeq = sinceMemSeq
	dst.Summary = Summary{}
	if r == nil {
		dst.Epoch = 0
		return
	}

	var snap [ringCap]FrameRecord
	r.mu.Lock()
	dst.Epoch = r.epoch.Load()
	dst.Summary.Epoch = dst.Epoch
	dst.Summary.TotalFrames = r.frames.Load()
	dst.Summary.Wakeups = r.wakeups.Load()
	dst.Summary.RootRebuilds = r.rootRebuilds.Load()
	dst.Summary.JankCount = r.jankTotal.Load()
	for i := range dst.Summary.WakeHist {
		dst.Summary.WakeHist[i] = r.wakeHist[i].Load()
	}
	for i := range dst.Summary.DirtyHist {
		dst.Summary.DirtyHist[i] = r.dirtyHist[i].Load()
	}

	n := 0
	if st := r.store.Load(); st != nil {
		n = st.count
		if n > 0 {
			start := (st.head - n) & (ringCap - 1)
			for i := range n {
				rec := st.ring[(start+i)&(ringCap-1)]
				snap[i] = rec
				if rec.Seq > sinceSeq {
					dst.Frames = append(dst.Frames, rec)
					dst.LastSeq = max(dst.LastSeq, rec.Seq)
				}
			}
		}
		if st.jankCount > 0 {
			start := (st.jankHead - st.jankCount) & (jankRingCap - 1)
			for i := range st.jankCount {
				rec := st.jankRing[(start+i)&(jankRingCap-1)]
				if rec.Seq > sinceSeq {
					dst.Janks = append(dst.Janks, rec)
					dst.LastSeq = max(dst.LastSeq, rec.Seq)
				}
			}
		}
		if st.bucketCount > 0 {
			start := st.bucketHead - st.bucketCount + 1
			if start < 0 {
				start += bucketCap
			}
			for i := range st.bucketCount {
				idx := start + i
				if idx >= bucketCap {
					idx -= bucketCap
				}
				b := st.buckets[idx]
				if sinceBucket < 0 || b.SecIndex > sinceBucket {
					dst.Buckets = append(dst.Buckets, b)
				}
			}
		}
		if st.inputCount > 0 {
			start := (st.inputHead - st.inputCount) & (inputRingCap - 1)
			for i := range st.inputCount {
				rec := st.inputRing[(start+i)&(inputRingCap-1)]
				if rec.Seq > sinceSeq {
					dst.Inputs = append(dst.Inputs, rec)
					dst.LastSeq = max(dst.LastSeq, rec.Seq)
				}
			}
		}
		if st.attrCount > 0 {
			start := (st.attrHead - st.attrCount) & (ringCap - 1)
			for i := range st.attrCount {
				rec := st.attrRing[(start+i)&(ringCap-1)]
				if rec.Seq > sinceSeq {
					dst.Scopes = append(dst.Scopes, rec)
					dst.LastSeq = max(dst.LastSeq, rec.Seq)
				}
			}
		}
		if st.spanCount > 0 {
			start := (st.spanHead - st.spanCount) & (spanRingCap - 1)
			for i := range st.spanCount {
				rec := st.spanRing[(start+i)&(spanRingCap-1)]
				if rec.Seq > sinceSeq {
					dst.Spans = append(dst.Spans, rec)
					dst.LastSeq = max(dst.LastSeq, rec.Seq)
				}
			}
		}
		if st.memCount > 0 {
			start := (st.memHead - st.memCount) & (memRingCap - 1)
			for i := range st.memCount {
				rec := st.memRing[(start+i)&(memRingCap-1)]
				if rec.Seq > sinceMemSeq {
					dst.Memory = append(dst.Memory, rec)
					dst.LastMemSeq = max(dst.LastMemSeq, rec.Seq)
				}
			}
		}
	}
	r.mu.Unlock()

	computeSummary(&dst.Summary, &snap, n)
}

// Recent appends buffered FrameRecords in chronological order to dst[:0].
func (r *Recorder) Recent(dst []FrameRecord) []FrameRecord {
	return r.RecentSince(dst, 0)
}

// RecentSince appends buffered FrameRecords with Seq > sinceSeq in chronological order to dst[:0].
func (r *Recorder) RecentSince(dst []FrameRecord, sinceSeq uint64) []FrameRecord {
	dst = dst[:0]
	if r == nil {
		return dst
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.store.Load()
	if st == nil || st.count == 0 {
		return dst
	}
	start := (st.head - st.count) & (ringCap - 1)
	for i := range st.count {
		rec := st.ring[(start+i)&(ringCap-1)]
		if rec.Seq > sinceSeq {
			dst = append(dst, rec)
		}
	}
	return dst
}

// RecentJank appends sticky jank outlier FrameRecords with Seq > sinceSeq in chronological order.
func (r *Recorder) RecentJank(dst []FrameRecord, sinceSeq uint64) []FrameRecord {
	dst = dst[:0]
	if r == nil {
		return dst
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.store.Load()
	if st == nil || st.jankCount == 0 {
		return dst
	}
	start := (st.jankHead - st.jankCount) & (jankRingCap - 1)
	for i := range st.jankCount {
		rec := st.jankRing[(start+i)&(jankRingCap-1)]
		if rec.Seq > sinceSeq {
			dst = append(dst, rec)
		}
	}
	return dst
}

// RecentAttributions appends buffered ScopeAttributions in chronological order to dst[:0].
func (r *Recorder) RecentAttributions(dst []ScopeAttribution) []ScopeAttribution {
	return r.RecentAttributionsSince(dst, 0)
}

// RecentAttributionsSince appends buffered ScopeAttributions with Seq > sinceSeq in chronological order.
func (r *Recorder) RecentAttributionsSince(dst []ScopeAttribution, sinceSeq uint64) []ScopeAttribution {
	dst = dst[:0]
	if r == nil {
		return dst
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.store.Load()
	if st == nil || st.attrCount == 0 {
		return dst
	}
	start := (st.attrHead - st.attrCount) & (ringCap - 1)
	for i := range st.attrCount {
		rec := st.attrRing[(start+i)&(ringCap-1)]
		if rec.Seq > sinceSeq {
			dst = append(dst, rec)
		}
	}
	return dst
}

// Summary computes zero-allocation p50/p95/max timings over buffered steady-state frames
// (excluding FrameFlagColdResume outliers when steady frames exist).
func (r *Recorder) Summary() Summary {
	var s Summary
	if r == nil {
		return s
	}

	var snap [ringCap]FrameRecord
	r.mu.Lock()
	s.Epoch = r.epoch.Load()
	s.TotalFrames = r.frames.Load()
	s.Wakeups = r.wakeups.Load()
	s.RootRebuilds = r.rootRebuilds.Load()
	s.JankCount = r.jankTotal.Load()
	for i := range s.WakeHist {
		s.WakeHist[i] = r.wakeHist[i].Load()
	}
	for i := range s.DirtyHist {
		s.DirtyHist[i] = r.dirtyHist[i].Load()
	}
	st := r.store.Load()
	n := 0
	if st != nil {
		n = st.count
		if n > 0 {
			start := (st.head - n) & (ringCap - 1)
			for i := range n {
				snap[i] = st.ring[(start+i)&(ringCap-1)]
			}
		}
	}
	r.mu.Unlock()

	computeSummary(&s, &snap, n)
	return s
}

func computeSummary(s *Summary, snap *[ringCap]FrameRecord, n int) {
	s.Buffered = n
	if n == 0 {
		return
	}

	var buf [ringCap]time.Duration
	var steadyIdx [ringCap]int
	var uploadSum uint64
	steadyCount := 0
	for i := range n {
		rec := &snap[i]
		uploadSum += rec.UploadedBytes
		if rec.FullDamage {
			s.FullDamageCnt++
		}
		if rec.Flags&FrameFlagOverlayActive != 0 {
			s.OverlayFrames++
		}
		if rec.Flags&FrameFlagColdResume != 0 {
			s.ColdResumeCnt++
		} else {
			steadyIdx[steadyCount] = i
			steadyCount++
		}
	}
	s.AvgUploadBytes = uploadSum / uint64(n)

	// Exclude cold-resume frames from percentile latency when steady frames exist.
	sampleN := steadyCount
	if sampleN == 0 {
		sampleN = n
		for i := range n {
			steadyIdx[i] = i
		}
	}
	for i := range sampleN {
		buf[i] = snap[steadyIdx[i]].Total
	}
	slices.Sort(buf[:sampleN])
	p95Idx := min(max(((sampleN*95+99)/100)-1, 0), sampleN-1)
	s.TotalP50 = buf[(sampleN-1)/2]
	s.TotalP95 = buf[p95Idx]
	s.TotalMax = buf[sampleN-1]

	for ph := range PhaseCount {
		for i := range sampleN {
			buf[i] = snap[steadyIdx[i]].Phases[ph]
		}
		slices.Sort(buf[:sampleN])
		s.PhaseP95[ph] = buf[p95Idx]
		s.PhaseMax[ph] = buf[sampleN-1]
	}

	var dtSum time.Duration
	dtN := 0
	for i := 1; i < n; i++ {
		dt := snap[i].Timestamp - snap[i-1].Timestamp
		if dt <= 0 || dt >= 50*time.Millisecond {
			continue
		}
		buf[dtN] = dt
		dtN++
		dtSum += dt
		budget := snap[i].FrameBudget
		if budget <= 0 {
			budget = 16666667 * time.Nanosecond
		}
		if dt > budget+budget/4 {
			s.MissedVSyncCnt++
		}
	}
	if dtN > 0 {
		s.ActiveIntervals = dtN
		slices.Sort(buf[:dtN])
		dtP90Idx := min(max(((dtN*90+99)/100)-1, 0), dtN-1)
		dtP95Idx := min(max(((dtN*95+99)/100)-1, 0), dtN-1)
		s.DtP50 = buf[(dtN-1)/2]
		s.DtP90 = buf[dtP90Idx]
		s.DtP95 = buf[dtP95Idx]
		s.DtMax = buf[dtN-1]
		if avgNS := float64(dtSum.Nanoseconds()) / float64(dtN); avgNS > 0 {
			s.EffectiveFPS = 1e9 / avgNS
		}
	}
}
