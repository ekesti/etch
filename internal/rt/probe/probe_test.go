package probe

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecorderDisabledAndEnabledLifecycle(t *testing.T) {
	r := NewRecorder(false)
	SetEnabled(false)
	if r.Enabled() {
		t.Fatal("expected disabled recorder when both local and global flags are off")
	}

	r.NoteWakeup()
	r.Record(FrameRecord{Total: time.Millisecond, RootRebuild: true})
	r.RecordScope(1, 42, ReasonDirtyScope)
	if r.Frames() != 0 || r.Wakeups() != 0 || r.RootRebuilds() != 0 {
		t.Fatalf("disabled recorder recorded events: frames=%d wakeups=%d root=%d", r.Frames(), r.Wakeups(), r.RootRebuilds())
	}

	r.SetEnabled(true)
	for i := range 300 {
		rec := FrameRecord{
			Timestamp:     time.Duration(i) * 16 * time.Millisecond,
			Total:         time.Duration(100+i) * time.Microsecond,
			UploadedBytes: 64,
			Wake:          WakeInput,
			RootRebuild:   i%10 == 0,
			FullDamage:    i == 0,
		}
		rec.Phases[PhaseCompile] = time.Duration(10+i) * time.Microsecond
		r.Record(rec)
		r.RecordScope(uint64(i+1), uint32(i%8), ReasonStateMutation)
	}

	if got := r.Frames(); got != 300 {
		t.Fatalf("Frames() = %d, want 300", got)
	}
	if got := r.RootRebuilds(); got != 30 {
		t.Fatalf("RootRebuilds() = %d, want 30", got)
	}

	recent := r.Recent(nil)
	if len(recent) != ringCap {
		t.Fatalf("len(Recent) = %d, want %d", len(recent), ringCap)
	}
	if recent[0].Frame != 45 || recent[len(recent)-1].Frame != 300 {
		t.Fatalf("unexpected ring bounds: first=%d last=%d", recent[0].Frame, recent[len(recent)-1].Frame)
	}

	attrs := r.RecentAttributions(nil)
	if len(attrs) != ringCap || attrs[0].Frame != 45 || attrs[len(attrs)-1].Frame != 300 {
		t.Fatalf("unexpected attribution ring: len=%d", len(attrs))
	}

	sum := r.Summary()
	if sum.Buffered != ringCap || sum.TotalFrames != 300 || sum.AvgUploadBytes != 64 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	if sum.TotalMax < sum.TotalP95 || sum.TotalP95 < sum.TotalP50 {
		t.Fatalf("monotonic percentiles violated: %+v", sum)
	}
	if sum.PhaseMax[PhaseCompile] < sum.PhaseP95[PhaseCompile] || sum.PhaseP95[PhaseCompile] == 0 {
		t.Fatalf("unexpected compile phase summary: p95=%v max=%v", sum.PhaseP95[PhaseCompile], sum.PhaseMax[PhaseCompile])
	}

	r.Reset()
	if r.Frames() != 0 || len(r.Recent(recent)) != 0 || len(r.RecentAttributions(attrs)) != 0 {
		t.Fatal("Reset did not clear recorder state")
	}
}

func TestRecorderConcurrentRace(t *testing.T) {
	r := NewRecorder(true)
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			var scratch [ringCap]FrameRecord
			for i := range 200 {
				r.NoteWakeup()
				r.Record(FrameRecord{Total: time.Microsecond * time.Duration(i+1)})
				r.RecordScope(uint64(i+1), uint32(id), ReasonDirtyScope)
				if i%25 == 0 {
					_ = r.Summary()
					_ = r.Recent(scratch[:0])
				}
			}
		}(g)
	}
	wg.Wait()
	if got := r.Frames(); got != 800 {
		t.Fatalf("Frames() = %d, want 800", got)
	}
}

func TestParseOverlayMode(t *testing.T) {
	cases := []struct {
		in   string
		want OverlayMode
	}{
		{"", OverlayOff},
		{"off", OverlayOff},
		{"none", OverlayOff},
		{"damage", OverlayDamage},
		{"rebuilds", OverlayRebuildHotspots},
		{"layout", OverlayLayout},
		{"boxes", OverlayLayout},
		{"hits", OverlayHits},
		{"1", OverlayAll},
		{"ALL", OverlayAll},
		{"unknown", OverlayOff},
	}
	for _, tc := range cases {
		if got := ParseOverlayMode(tc.in); got != tc.want {
			t.Fatalf("ParseOverlayMode(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, mode := range []OverlayMode{
		OverlayOff,
		OverlayDamage,
		OverlayRebuildHotspots,
		OverlayLayout,
		OverlayHits,
		OverlayAll,
	} {
		if got := ParseOverlayMode(mode.String()); got != mode {
			t.Fatalf("ParseOverlayMode(%q) = %v, want %v", mode.String(), got, mode)
		}
	}
	if got := OverlayMode(99).String(); got != "off" {
		t.Fatalf("OverlayMode(99).String() = %q, want \"off\"", got)
	}
}

func TestOverlayActiveTagsFrameAndSuppressesJank(t *testing.T) {
	r := NewRecorderMask(MaskAll)
	r.SetJankBudget(5 * time.Millisecond)

	// Active overlay automatically sets FrameFlagOverlayActive and suppresses jank capture.
	r.SetOverlay(OverlayDamage)
	r.Record(FrameRecord{Timestamp: 16 * time.Millisecond, Total: 30 * time.Millisecond})

	recs := r.Recent(nil)
	if len(recs) != 1 {
		t.Fatalf("len(Recent) = %d, want 1", len(recs))
	}
	if recs[0].Flags&FrameFlagOverlayActive == 0 {
		t.Fatalf("expected FrameFlagOverlayActive set while overlay active, flags=%v", recs[0].Flags)
	}
	if recs[0].Flags&FrameFlagJank != 0 {
		t.Fatalf("expected FrameFlagJank suppressed while overlay active, flags=%v", recs[0].Flags)
	}
	if r.JankCount() != 0 || len(r.RecentJank(nil, 0)) != 0 {
		t.Fatalf("overlay-active slow frame polluted jank telemetry: count=%d ring=%d", r.JankCount(), len(r.RecentJank(nil, 0)))
	}
	if sum := r.Summary(); sum.OverlayFrames != 1 || sum.JankCount != 0 {
		t.Fatalf("unexpected Summary with overlay active: OverlayFrames=%d JankCount=%d", sum.OverlayFrames, sum.JankCount)
	}
	if buckets := r.RecentBuckets(nil, -1); len(buckets) != 1 || buckets[0].Janks != 0 {
		t.Fatalf("overlay-active frame polluted SecondBucket.Janks: %+v", buckets)
	}

	// Turning overlay off still honors explicit FrameFlagOverlayActive on a record.
	r.SetOverlay(OverlayOff)
	r.Record(FrameRecord{Timestamp: 32 * time.Millisecond, Total: 30 * time.Millisecond, Flags: FrameFlagOverlayActive})
	if r.JankCount() != 0 {
		t.Fatalf("explicit FrameFlagOverlayActive should suppress jank, got count=%d", r.JankCount())
	}

	// Steady slow frame without overlay active records jank normally.
	r.Record(FrameRecord{Timestamp: 48 * time.Millisecond, Total: 30 * time.Millisecond})
	if r.JankCount() != 1 || len(r.RecentJank(nil, 0)) != 1 {
		t.Fatalf("expected steady slow frame to record jank, count=%d ring=%d", r.JankCount(), len(r.RecentJank(nil, 0)))
	}
	recs = r.Recent(nil)
	last := recs[len(recs)-1]
	if last.Flags&FrameFlagOverlayActive != 0 || last.Flags&FrameFlagJank == 0 {
		t.Fatalf("unexpected flags on steady slow frame: %v", last.Flags)
	}
}

func BenchmarkProbeDisabled(b *testing.B) {
	r := NewRecorder(false)
	SetEnabled(false)
	rec := FrameRecord{Total: time.Millisecond}
	b.ReportAllocs()
	for b.Loop() {
		r.Record(rec)
	}
}

func BenchmarkProbeRecordEnabled(b *testing.B) {
	r := NewRecorder(true)
	rec := FrameRecord{Total: time.Millisecond, DirtyMask: 1}
	b.ReportAllocs()
	for b.Loop() {
		r.Record(rec)
	}
}

func BenchmarkProbeHasMaskOff(b *testing.B) {
	r := NewRecorder(false)
	SetGlobalMask(MaskOff)
	b.ReportAllocs()
	for b.Loop() {
		if r.Has(MaskSpans) {
			b.Fatal("unexpected active span mask")
		}
	}
}

func BenchmarkProbeRecordInput(b *testing.B) {
	r := NewRecorderMask(MaskInput)
	rec := InputRecord{Kind: 1, X: 24, Y: 48, HitNodeID: 7, Flags: InputFlagHasHit}
	b.ReportAllocs()
	for b.Loop() {
		r.RecordInput(rec)
	}
}

func BenchmarkProbeRecordSpan(b *testing.B) {
	r := NewRecorderMask(MaskSpans)
	tag := RegisterSpanTag("bench.span")
	b.ReportAllocs()
	for b.Loop() {
		r.RecordSpan(tag, 1, 250*time.Nanosecond)
	}
}

func BenchmarkProbeRecordWithCaptureAndArmedTrigger(b *testing.B) {
	r := NewRecorderMask(MaskAll)
	r.StartCapture(4096, true)
	r.ArmTrigger(TriggerSpec{Mask: TriggerJank, Budget: time.Hour, PostFrames: 32, OneShot: true})
	rec := FrameRecord{
		Timestamp: 16 * time.Millisecond,
		Total:     250 * time.Microsecond,
		DirtyMask: 1,
	}
	b.ReportAllocs()
	for b.Loop() {
		r.Record(rec)
	}
}

func TestTimelineBucketsDashcamTriggerAndDeepCapture(t *testing.T) {
	r := NewRecorderMask(MaskAll)
	r.SetJankBudget(5 * time.Millisecond)

	// 1) 5-minute 1s timeline rollups across multiple seconds, keeping ColdResume out of TotalMax.
	r.Record(FrameRecord{Timestamp: 100 * time.Millisecond, Total: 50 * time.Millisecond, Flags: FrameFlagColdResume})
	r.Record(FrameRecord{Timestamp: 500 * time.Millisecond, Total: 400 * time.Microsecond, UploadedBytes: 128})
	r.Record(FrameRecord{Timestamp: 1500 * time.Millisecond, Total: 8 * time.Millisecond, Draws: 7})

	buckets := r.RecentBuckets(nil, -1)
	if len(buckets) != 2 {
		t.Fatalf("len(RecentBuckets) = %d, want 2: %+v", len(buckets), buckets)
	}
	if buckets[0].SecIndex != 0 || buckets[0].Frames != 2 || buckets[0].ColdResumes != 1 || buckets[0].TotalMax != 400*time.Microsecond {
		t.Fatalf("bucket[0] mismatch: %+v", buckets[0])
	}
	if buckets[1].SecIndex != 1 || buckets[1].Janks != 1 || buckets[1].TotalMax != 8*time.Millisecond || buckets[1].MaxDraws != 7 {
		t.Fatalf("bucket[1] mismatch: %+v", buckets[1])
	}
	if deltaB := r.RecentBuckets(nil, 0); len(deltaB) != 1 || deltaB[0].SecIndex != 1 {
		t.Fatalf("RecentBuckets(sinceSec=0) mismatch: %+v", deltaB)
	}

	// 2) Dashcam OneShot Trigger with 4 post-frames captures pre + trigger + post crime scene.
	r.Reset()
	r.ArmTrigger(TriggerSpec{Mask: TriggerJank, PostFrames: 4, OneShot: true})
	r.RecordInput(InputRecord{Kind: 1, HitNodeID: 55, Flags: InputFlagHasHit})
	r.RecordScope(1, 9, ReasonDirtyScope)
	r.Record(FrameRecord{Timestamp: 10 * time.Millisecond, Total: 200 * time.Microsecond})
	r.Record(FrameRecord{Timestamp: 20 * time.Millisecond, Total: 12 * time.Millisecond}) // triggers!
	state, _, hasInc := r.TriggerStatus()
	if state != TriggerCollecting || hasInc {
		t.Fatalf("expected TriggerCollecting before postFrames complete: state=%v hasInc=%v", state, hasInc)
	}
	for i := range 4 {
		r.Record(FrameRecord{Timestamp: time.Duration(30+i*10) * time.Millisecond, Total: 150 * time.Microsecond})
	}
	state, _, hasInc = r.TriggerStatus()
	if state != TriggerFrozen || !hasInc {
		t.Fatalf("expected TriggerFrozen with incident after 4 postFrames: state=%v hasInc=%v", state, hasInc)
	}
	inc, ok := r.Incident()
	if !ok || inc.TriggerReason != TriggerJank || inc.TriggerFrame != 2 || len(inc.Frames) != 6 || len(inc.Inputs) != 1 || len(inc.Attributions) != 1 {
		t.Fatalf("unexpected IncidentSnapshot: ok=%v inc=%+v", ok, inc)
	}
	r.ClearIncident()
	r.DisarmTrigger()

	// 3) Manual TriggerNow & Deep Capture (non-wrap auto-stop and wrap sliding window).
	r.StartCapture(MinCaptureFrames, false)
	for i := range MinCaptureFrames + 10 {
		r.Record(FrameRecord{Timestamp: time.Duration(i) * time.Millisecond, Total: 100 * time.Microsecond})
	}
	active, cnt, capN, wrap := r.CaptureStatus()
	if active || cnt != MinCaptureFrames || capN != MinCaptureFrames || wrap {
		t.Fatalf("expected auto-stopped non-wrap capture at %d: active=%v cnt=%d cap=%d wrap=%v", MinCaptureFrames, active, cnt, capN, wrap)
	}
	if got := r.CapturedFrames(nil, 0); len(got) != MinCaptureFrames {
		t.Fatalf("len(CapturedFrames) = %d, want %d", len(got), MinCaptureFrames)
	}
	r.TriggerNow()
	if inc2, ok := r.Incident(); !ok || inc2.TriggerReason != TriggerManual {
		t.Fatalf("TriggerNow failed: ok=%v inc=%+v", ok, inc2)
	}
	r.ReleaseCapture()
	if a2, c2, cap2, _ := r.CaptureStatus(); a2 || c2 != 0 || cap2 != 0 {
		t.Fatalf("ReleaseCapture did not reset cleanly: active=%v cnt=%d cap=%d", a2, c2, cap2)
	}

	r.Release()
	if r.HasStorage() {
		t.Fatal("Release did not clear store")
	}
}

func TestMaskParsingLazyStorageJankAndDeltas(t *testing.T) {
	if got := ParseMask("off"); got != MaskOff {
		t.Fatalf("ParseMask(off) = %v", got)
	}
	if got := ParseMask("true"); got != MaskDefault {
		t.Fatalf("ParseMask(true) = %v", got)
	}
	if got := ParseMask("frame,input,spans"); got != (MaskFrame | MaskInput | MaskSpans) {
		t.Fatalf("ParseMask(frame,input,spans) = %v", got)
	}

	r := NewRecorder(false)
	SetGlobalMask(MaskOff)
	if r.HasStorage() {
		t.Fatal("disabled recorder eagerly allocated storage")
	}
	r.NoteWakeupReason(WakeInput)
	r.RecordInput(InputRecord{HitNodeID: 1})
	tag := RegisterSpanTag("probe.unit.span")
	if tag == 0 || SpanTagName(tag) != "probe.unit.span" {
		t.Fatalf("RegisterSpanTag failed: tag=%d name=%q", tag, SpanTagName(tag))
	}
	r.RecordSpan(tag, 1, time.Microsecond)
	if r.HasStorage() {
		t.Fatal("recorder allocated storage while mask was MaskOff")
	}

	r.SetMask(MaskAll)
	r.SetJankBudget(5 * time.Millisecond)

	// Cold-resume spike must NOT enter jankRing or inflate steady Summary P95/Max.
	r.Record(FrameRecord{
		Total:     45 * time.Millisecond,
		Flags:     FrameFlagColdResume,
		DirtyMask: 0x01,
	})
	if len(r.RecentJank(nil, 0)) != 0 {
		t.Fatal("cold-resume frame should not enter jankRing")
	}
	r.RecordInput(InputRecord{HitNodeID: 1})
	r.RecordMemory(MemSample{}, true)
	r.RecordSpan(tag, 5, 4*time.Millisecond)

	if len(r.RecentInputs(nil, 0)) != 1 {
		t.Fatal("expected 1 input record")
	}
	mems := r.RecentMemory(nil, 0)
	if len(mems) != 1 || !mems[0].HasGoMemStats || mems[0].HeapAlloc == 0 {
		t.Fatalf("expected ReadMemStats populated in MemSample, got %+v", mems)
	}
	spans := r.RecentSpans(nil, 0)
	stats := r.SpanStats(nil)
	if len(spans) != 1 || len(stats) != 1 || stats[0].MaxNS != 4*time.Millisecond {
		t.Fatalf("span telemetry mismatch: spans=%+v stats=%+v", spans, stats)
	}

	prevEpoch := r.Epoch()
	r.Release()
	if r.HasStorage() || r.Epoch() != prevEpoch+1 || r.Frames() != 0 {
		t.Fatalf("Release did not clear store cleanly: hasStorage=%v epoch=%d frames=%d", r.HasStorage(), r.Epoch(), r.Frames())
	}
}

func TestProbeSummaryCadenceAndMissedVSync(t *testing.T) {
	t.Parallel()
	r := NewRecorderMask(MaskFrame)
	const budget = 8333333 * time.Nanosecond
	ts := time.Second
	dts := []time.Duration{
		8333 * time.Microsecond,
		8333 * time.Microsecond,
		16667 * time.Microsecond, // missed 120Hz VSync (> 8.33ms * 1.25)
		8333 * time.Microsecond,
		120 * time.Millisecond, // idle gap (>=50ms) ignored by active cadence
		8333 * time.Microsecond,
	}
	r.Record(FrameRecord{Timestamp: ts, FrameBudget: budget, Total: 500 * time.Microsecond})
	for _, dt := range dts {
		ts += dt
		r.Record(FrameRecord{Timestamp: ts, FrameBudget: budget, Total: 500 * time.Microsecond})
	}
	sum := r.Summary()
	if sum.ActiveIntervals != 5 {
		t.Fatalf("ActiveIntervals = %d, want 5", sum.ActiveIntervals)
	}
	if sum.MissedVSyncCnt != 1 {
		t.Fatalf("MissedVSyncCnt = %d, want 1", sum.MissedVSyncCnt)
	}
	if sum.DtMax != 16667*time.Microsecond {
		t.Fatalf("DtMax = %v, want 16.667ms", sum.DtMax)
	}
	if sum.EffectiveFPS <= 95 || sum.EffectiveFPS >= 115 {
		t.Fatalf("EffectiveFPS = %.2f, want ~100", sum.EffectiveFPS)
	}
}

func TestProbeJankGCAttribution(t *testing.T) {
	r := NewRecorderMask(MaskFrame | MaskJank)
	// Normal frame should not read MemStats or tag GC.
	r.Record(FrameRecord{Timestamp: 16 * time.Millisecond, FrameBudget: 16 * time.Millisecond, Total: 2 * time.Millisecond})
	// Establish jank GC baseline, then force a GC cycle before the next jank frame.
	r.Record(FrameRecord{Timestamp: 32 * time.Millisecond, FrameBudget: 16 * time.Millisecond, Total: 20 * time.Millisecond})
	runtime.GC()
	r.Record(FrameRecord{Timestamp: 64 * time.Millisecond, FrameBudget: 16 * time.Millisecond, Total: 24 * time.Millisecond})
	janks := r.RecentJank(nil, 0)
	if len(janks) < 2 {
		t.Fatalf("expected 2 jank frames, got %d", len(janks))
	}
	last := janks[len(janks)-1]
	// On Windows, coarse timer granularity can round a fast STW pause to 0ns
	// even though runtime.GC() completed a cycle (GCCycles >= 1).
	if last.GCCycles == 0 || (runtime.GOOS != "windows" && last.GCPauseNS == 0) {
		t.Fatalf("expected GC attribution on jank frame after runtime.GC(), got cycles=%d pause=%d", last.GCCycles, last.GCPauseNS)
	}
	var m MemSample
	FillGoMemStats(&m)
	if !m.HasGoMemStats || m.HeapSys == 0 || (runtime.GOOS != "windows" && m.LastPauseNS == 0) {
		t.Fatalf("expected HeapSys & LastPauseNS in FillGoMemStats, got %+v", m)
	}
}

func TestPROBE17SetOverlayOrderingAndReentrantUnregister(t *testing.T) {
	t.Parallel()
	r := NewRecorder(false)

	// 1. Re-entrant unregister inside OnOverlayChange callback must not deadlock.
	var calls int
	var unreg func()
	unreg = r.OnOverlayChange(func(m OverlayMode) {
		calls++
		unreg()
	})
	r.SetOverlay(OverlayDamage)
	r.SetOverlay(OverlayOff)
	if calls != 1 {
		t.Fatalf("re-entrant unregister callback calls = %d, want 1", calls)
	}

	// 2. Concurrent SetOverlay calls must deliver notifications strictly in final-state order
	// (no out-of-order callback leaving observer disagreeing with r.Overlay()).
	var lastSeen atomic.Uint32
	unreg2 := r.OnOverlayChange(func(m OverlayMode) {
		lastSeen.Store(uint32(m))
	})
	defer unreg2()

	var wg sync.WaitGroup
	modes := []OverlayMode{OverlayDamage, OverlayRebuildHotspots, OverlayLayout, OverlayHits, OverlayOff}
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 50 {
				r.SetOverlay(modes[(id+i)%len(modes)])
			}
		}(g)
	}
	wg.Wait()
	if got, want := OverlayMode(lastSeen.Load()), r.Overlay(); got != want {
		t.Fatalf("last notified overlay %v != final r.Overlay() %v (out-of-order notification)", got, want)
	}
}
