package probe

import (
	"slices"
	"strings"
	"time"
)

const (
	bucketCap         = 300 // 5 full minutes of 1-second rollups
	defaultPostFrames = 32
	maxPostFrames     = 128

	// MinCaptureFrames and MaxCaptureFrames bound on-demand deep RAM captures (~3.5 MiB max, pointer-free).
	MinCaptureFrames = 64
	MaxCaptureFrames = 16384
)

// SecondBucket aggregates one rendered second into a pointer-free 5-minute timeline.
// Advances purely from FrameRecord.Timestamp with zero background tickers.
type SecondBucket struct {
	SecIndex      int64
	Frames        uint32
	Skipped       uint32
	Janks         uint32
	RootRebuilds  uint32
	FullDamage    uint32
	ColdResumes   uint32
	TotalSum      time.Duration
	TotalMax      time.Duration
	PhaseMax      [PhaseCount]time.Duration
	UploadBytes   uint64
	MaxDraws      uint32
	MaxInstances  uint32
	MaxImageBytes uint64
}

// TriggerMask selects events that freeze a pre/post Dashcam IncidentSnapshot.
type TriggerMask uint8

const (
	TriggerNone TriggerMask = 0
	TriggerJank TriggerMask = 1 << iota
	TriggerRootRebuild
	TriggerFullDamage
	TriggerManual

	TriggerAll = TriggerJank | TriggerRootRebuild | TriggerFullDamage
)

// ParseTriggerMask parses comma-separated Dashcam trigger names.
func ParseTriggerMask(v string) TriggerMask {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "", "0", "false", "off", "none":
		return TriggerNone
	case "1", "true", "default", "jank":
		return TriggerJank
	case "all":
		return TriggerAll
	}
	var m TriggerMask
	for part := range strings.SplitSeq(s, ",") {
		switch strings.TrimSpace(part) {
		case "jank", "slow":
			m |= TriggerJank
		case "rebuild", "root", "rootrebuild":
			m |= TriggerRootRebuild
		case "full", "fulldamage", "damage":
			m |= TriggerFullDamage
		case "manual":
			m |= TriggerManual
		case "all":
			m |= TriggerAll
		}
	}
	return m
}

// TriggerState describes the Dashcam trigger lifecycle.
type TriggerState uint8

const (
	TriggerDisarmed TriggerState = iota
	TriggerArmed
	TriggerCollecting
	TriggerFrozen
)

func (s TriggerState) String() string {
	switch s {
	case TriggerDisarmed:
		return "disarmed"
	case TriggerArmed:
		return "armed"
	case TriggerCollecting:
		return "collecting"
	case TriggerFrozen:
		return "frozen"
	default:
		return "unknown"
	}
}

// TriggerSpec configures Dashcam freeze behavior.
type TriggerSpec struct {
	Mask       TriggerMask
	Budget     time.Duration // optional override for TriggerJank
	PostFrames uint16        // frames captured after trigger before freezing (0 = immediate)
	OneShot    bool          // true freezes once and waits until re-armed/cleared
}

// DefaultTriggerSpec returns a ready-to-arm OneShot jank Dashcam with 32 post-frames.
func DefaultTriggerSpec() TriggerSpec {
	return TriggerSpec{
		Mask:       TriggerJank,
		PostFrames: defaultPostFrames,
		OneShot:    true,
	}
}

// IncidentSnapshot holds a frozen crime-scene window around a Dashcam trigger.
type IncidentSnapshot struct {
	Seq           uint64
	TriggerFrame  uint64
	TriggerReason TriggerMask
	CapturedAt    time.Duration
	Frames        []FrameRecord
	Inputs        []InputRecord
	Attributions  []ScopeAttribution
	Spans         []SpanRecord
}

func foldBucketLocked(st *probeStore, rec *FrameRecord, isJank bool) {
	sec := int64(rec.Timestamp / time.Second)
	if sec < 0 {
		sec = 0
	}
	if st.bucketCount == 0 {
		st.bucketHead = 0
		st.bucketCount = 1
		st.buckets[0] = SecondBucket{SecIndex: sec}
	} else if st.buckets[st.bucketHead].SecIndex != sec {
		st.bucketHead++
		if st.bucketHead >= bucketCap {
			st.bucketHead = 0
		}
		st.buckets[st.bucketHead] = SecondBucket{SecIndex: sec}
		if st.bucketCount < bucketCap {
			st.bucketCount++
		}
	}
	b := &st.buckets[st.bucketHead]
	b.Frames++
	if rec.Skipped {
		b.Skipped++
	}
	if isJank {
		b.Janks++
	}
	if rec.RootRebuild {
		b.RootRebuilds++
	}
	if rec.FullDamage {
		b.FullDamage++
	}
	b.UploadBytes += rec.UploadedBytes
	if rec.Draws > b.MaxDraws {
		b.MaxDraws = rec.Draws
	}
	if rec.Instances > b.MaxInstances {
		b.MaxInstances = rec.Instances
	}
	if rec.ImageCacheBytes > b.MaxImageBytes {
		b.MaxImageBytes = rec.ImageCacheBytes
	}
	if rec.Flags&FrameFlagColdResume != 0 {
		b.ColdResumes++
		return
	}
	b.TotalSum += rec.Total
	if rec.Total > b.TotalMax {
		b.TotalMax = rec.Total
	}
	for ph := range PhaseCount {
		if rec.Phases[ph] > b.PhaseMax[ph] {
			b.PhaseMax[ph] = rec.Phases[ph]
		}
	}
}

// RecentBuckets appends buffered 1-second timeline rollups with SecIndex > sinceSec
// into dst[:0]. Pass sinceSec < 0 to return all buffered buckets (up to 300s).
func (r *Recorder) RecentBuckets(dst []SecondBucket, sinceSec int64) []SecondBucket {
	dst = dst[:0]
	if r == nil {
		return dst
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.store.Load()
	if st == nil || st.bucketCount == 0 {
		return dst
	}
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
		if sinceSec < 0 || b.SecIndex > sinceSec {
			dst = append(dst, b)
		}
	}
	return dst
}

// ArmTrigger enables Dashcam snapshot capture on the next matching anomaly.
func (r *Recorder) ArmTrigger(spec TriggerSpec) {
	if r == nil {
		return
	}
	if spec.Mask == TriggerNone {
		r.DisarmTrigger()
		return
	}
	if spec.PostFrames > maxPostFrames {
		spec.PostFrames = maxPostFrames
	}
	r.mu.Lock()
	r.trigSpec = spec
	r.trigPostLeft = 0
	r.trigReason = TriggerNone
	r.trigFrame = 0
	r.trigState.Store(uint32(TriggerArmed))
	r.mu.Unlock()
}

// DisarmTrigger disarms Dashcam trigger monitoring cleanly (preserving any existing incident).
func (r *Recorder) DisarmTrigger() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.trigSpec.Mask = TriggerNone
	r.trigPostLeft = 0
	r.trigState.Store(uint32(TriggerDisarmed))
	r.mu.Unlock()
}

// TriggerNow freezes the current ring buffers into an IncidentSnapshot immediately.
func (r *Recorder) TriggerNow() {
	if r == nil {
		return
	}
	r.mu.Lock()
	st := r.ensureStoreLocked()
	r.trigReason = TriggerManual
	r.trigFrame = r.frames.Load()
	var ts time.Duration
	if st.count > 0 {
		lastIdx := (st.head - 1) & (ringCap - 1)
		ts = st.ring[lastIdx].Timestamp
	}
	r.freezeIncidentLocked(st, ts)
	if r.trigSpec.Mask == TriggerNone || r.trigSpec.OneShot {
		r.trigState.Store(uint32(TriggerFrozen))
	} else {
		r.trigState.Store(uint32(TriggerArmed))
	}
	r.mu.Unlock()
}

// TriggerStatus returns the current Dashcam state, active spec, and whether a frozen incident is waiting.
func (r *Recorder) TriggerStatus() (state TriggerState, spec TriggerSpec, hasIncident bool) {
	if r == nil {
		return TriggerDisarmed, TriggerSpec{}, false
	}
	r.mu.Lock()
	state = TriggerState(r.trigState.Load())
	spec = r.trigSpec
	hasIncident = r.incident != nil
	r.mu.Unlock()
	return state, spec, hasIncident
}

// Incident returns a safe copy of the frozen Dashcam IncidentSnapshot, if present.
func (r *Recorder) Incident() (IncidentSnapshot, bool) {
	if r == nil {
		return IncidentSnapshot{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.incident == nil {
		return IncidentSnapshot{}, false
	}
	out := IncidentSnapshot{
		Seq:           r.incident.Seq,
		TriggerFrame:  r.incident.TriggerFrame,
		TriggerReason: r.incident.TriggerReason,
		CapturedAt:    r.incident.CapturedAt,
		Frames:        slices.Clone(r.incident.Frames),
		Inputs:        slices.Clone(r.incident.Inputs),
		Attributions:  slices.Clone(r.incident.Attributions),
		Spans:         slices.Clone(r.incident.Spans),
	}
	return out, true
}

// ClearIncident drops the frozen IncidentSnapshot to reclaim its slice memory cleanly.
func (r *Recorder) ClearIncident() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.incident = nil
	if TriggerState(r.trigState.Load()) == TriggerFrozen {
		if r.trigSpec.Mask != TriggerNone {
			r.trigState.Store(uint32(TriggerArmed))
		} else {
			r.trigState.Store(uint32(TriggerDisarmed))
		}
	}
	r.mu.Unlock()
}

func (r *Recorder) stepTriggerLocked(st *probeStore, rec *FrameRecord, isJank bool) {
	state := TriggerState(r.trigState.Load())
	switch state {
	case TriggerArmed:
		if rec.Flags&FrameFlagColdResume != 0 {
			return
		}
		var reason TriggerMask
		if r.trigSpec.Mask&TriggerJank != 0 {
			triggeredJank := isJank
			if !triggeredJank {
				if r.trigSpec.Budget > 0 {
					triggeredJank = rec.Total > r.trigSpec.Budget || rec.Skipped
				} else if rec.Flags&FrameFlagOverlayActive == 0 {
					budget := time.Duration(r.jankBudgetNS.Load())
					if budget <= 0 {
						budget = rec.FrameBudget
					}
					if budget <= 0 {
						budget = defaultJankBudget
					}
					triggeredJank = rec.Total > budget || rec.Skipped
				}
			}
			if triggeredJank {
				reason |= TriggerJank
			}
		}
		if r.trigSpec.Mask&TriggerRootRebuild != 0 && rec.RootRebuild {
			reason |= TriggerRootRebuild
		}
		if r.trigSpec.Mask&TriggerFullDamage != 0 && rec.FullDamage {
			reason |= TriggerFullDamage
		}
		if reason == TriggerNone {
			return
		}
		r.trigReason = reason
		r.trigFrame = rec.Frame
		r.trigPostLeft = r.trigSpec.PostFrames
		if r.trigPostLeft == 0 {
			r.freezeIncidentLocked(st, rec.Timestamp)
			if r.trigSpec.OneShot {
				r.trigState.Store(uint32(TriggerFrozen))
			}
			return
		}
		r.trigState.Store(uint32(TriggerCollecting))

	case TriggerCollecting:
		if r.trigPostLeft > 0 {
			r.trigPostLeft--
		}
		if r.trigPostLeft == 0 {
			r.freezeIncidentLocked(st, rec.Timestamp)
			if r.trigSpec.OneShot {
				r.trigState.Store(uint32(TriggerFrozen))
			} else if r.trigSpec.Mask != TriggerNone {
				r.trigState.Store(uint32(TriggerArmed))
			} else {
				r.trigState.Store(uint32(TriggerDisarmed))
			}
		}
	}
}

func (r *Recorder) freezeIncidentLocked(st *probeStore, capturedAt time.Duration) {
	snap := &IncidentSnapshot{
		Seq:           r.seq.Add(1),
		TriggerFrame:  r.trigFrame,
		TriggerReason: r.trigReason,
		CapturedAt:    capturedAt,
	}
	if st.count > 0 {
		snap.Frames = make([]FrameRecord, st.count)
		start := (st.head - st.count) & (ringCap - 1)
		for i := range st.count {
			snap.Frames[i] = st.ring[(start+i)&(ringCap-1)]
		}
	}
	if st.inputCount > 0 {
		snap.Inputs = make([]InputRecord, st.inputCount)
		start := (st.inputHead - st.inputCount) & (inputRingCap - 1)
		for i := range st.inputCount {
			snap.Inputs[i] = st.inputRing[(start+i)&(inputRingCap-1)]
		}
	}
	if st.attrCount > 0 {
		snap.Attributions = make([]ScopeAttribution, st.attrCount)
		start := (st.attrHead - st.attrCount) & (ringCap - 1)
		for i := range st.attrCount {
			snap.Attributions[i] = st.attrRing[(start+i)&(ringCap-1)]
		}
	}
	if st.spanCount > 0 {
		snap.Spans = make([]SpanRecord, st.spanCount)
		start := (st.spanHead - st.spanCount) & (spanRingCap - 1)
		for i := range st.spanCount {
			snap.Spans[i] = st.spanRing[(start+i)&(spanRingCap-1)]
		}
	}
	r.incident = snap
}

// StartCapture allocates/reuses a bounded pointer-free frame buffer for lossless capture.
func (r *Recorder) StartCapture(maxFrames int, wrap bool) {
	if r == nil {
		return
	}
	if maxFrames < MinCaptureFrames {
		maxFrames = MinCaptureFrames
	}
	if maxFrames > MaxCaptureFrames {
		maxFrames = MaxCaptureFrames
	}
	r.mu.Lock()
	if cap(r.captureBuf) != maxFrames {
		r.captureBuf = make([]FrameRecord, maxFrames)
	}
	r.captureCap = maxFrames
	r.captureHead = 0
	r.captureCount = 0
	r.captureWrap = wrap
	r.captureActive.Store(true)
	r.mu.Unlock()
}

// StopCapture stops appending new frames while retaining captured frames for reading.
func (r *Recorder) StopCapture() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.captureActive.Store(false)
	r.mu.Unlock()
}

// ReleaseCapture stops capture and frees the capture slice back to 0 B.
func (r *Recorder) ReleaseCapture() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.captureActive.Store(false)
	r.captureBuf = nil
	r.captureCap = 0
	r.captureHead = 0
	r.captureCount = 0
	r.mu.Unlock()
}

// CaptureStatus reports whether deep capture is recording, stored frames, capacity, and wrap mode.
func (r *Recorder) CaptureStatus() (active bool, count, capacity int, wrap bool) {
	if r == nil {
		return false, 0, 0, false
	}
	r.mu.Lock()
	active = r.captureActive.Load()
	count = r.captureCount
	capacity = r.captureCap
	wrap = r.captureWrap
	r.mu.Unlock()
	return active, count, capacity, wrap
}

// CapturedFrames appends captured FrameRecords with Seq > sinceSeq into dst[:0].
func (r *Recorder) CapturedFrames(dst []FrameRecord, sinceSeq uint64) []FrameRecord {
	dst = dst[:0]
	if r == nil {
		return dst
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.captureCount == 0 || len(r.captureBuf) == 0 {
		return dst
	}
	start := r.captureHead - r.captureCount
	if start < 0 {
		start += r.captureCap
	}
	for i := range r.captureCount {
		idx := start + i
		if idx >= r.captureCap {
			idx -= r.captureCap
		}
		rec := r.captureBuf[idx]
		if rec.Seq > sinceSeq {
			dst = append(dst, rec)
		}
	}
	return dst
}

func (r *Recorder) recordCaptureLocked(rec FrameRecord) {
	if r.captureCap <= 0 || len(r.captureBuf) < r.captureCap {
		r.captureActive.Store(false)
		return
	}
	r.captureBuf[r.captureHead] = rec
	r.captureHead++
	if r.captureHead >= r.captureCap {
		r.captureHead = 0
	}
	if r.captureCount < r.captureCap {
		r.captureCount++
	}
	if !r.captureWrap && r.captureCount == r.captureCap {
		r.captureActive.Store(false)
	}
}
