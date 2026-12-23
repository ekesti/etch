package probe

import (
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"
)

func typeHasPointers(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.String, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan, reflect.Interface:
		return true
	case reflect.Array:
		return typeHasPointers(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if typeHasPointers(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

func TestProbeStoreAndFrameRecordPointerFreeNoScan(t *testing.T) {
	if typeHasPointers(reflect.TypeFor[FrameRecord]()) {
		t.Fatal("FrameRecord must be pointer-free (noscan)")
	}
	if typeHasPointers(reflect.TypeFor[probeStore]()) {
		t.Fatal("probeStore must be pointer-free (noscan)")
	}
}

func TestProbeJankGCAvoidsCumulativeMisattributionAndResetsWatermark(t *testing.T) {
	r := NewRecorderMask(MaskFrame | MaskJank)
	r.SetJankBudget(5 * time.Millisecond)

	// Establish initial jank watermark.
	r.Record(FrameRecord{Timestamp: 16 * time.Millisecond, Total: 20 * time.Millisecond})

	// Run GC well outside the next jank frame's recency window (~110ms > 50ms window).
	runtime.GC()
	time.Sleep(110 * time.Millisecond)

	r.Record(FrameRecord{Timestamp: 130 * time.Millisecond, Total: 20 * time.Millisecond})
	janks := r.RecentJank(nil, 0)
	if len(janks) < 2 {
		t.Fatalf("expected >=2 jank frames, got %d", len(janks))
	}
	if got := janks[len(janks)-1].GCCycles; got != 0 {
		t.Fatalf("stale GC from >100ms ago was misattributed to later jank frame: GCCycles=%d", got)
	}

	// Trigger a fresh GC immediately before a jank frame -> must be attributed.
	runtime.GC()
	r.Record(FrameRecord{Timestamp: 150 * time.Millisecond, Total: 24 * time.Millisecond})
	janks = r.RecentJank(nil, 0)
	if got := janks[len(janks)-1].GCCycles; got == 0 {
		t.Fatal("expected immediate runtime.GC() to be attributed to jank frame")
	}

	// Back-to-back jank frame without a new GC must NOT double-count prior pause.
	r.Record(FrameRecord{Timestamp: 170 * time.Millisecond, Total: 24 * time.Millisecond})
	janks = r.RecentJank(nil, 0)
	if got := janks[len(janks)-1].GCCycles; got != 0 {
		t.Fatalf("consecutive jank frame double-counted prior GC: GCCycles=%d", got)
	}

	// Reset and Release clear watermark cleanly.
	r.Reset()
	r.gcMu.Lock()
	if r.hasJankGCWatermark || r.lastJankNumGC != 0 {
		r.gcMu.Unlock()
		t.Fatal("Reset did not clear jank GC watermark")
	}
	r.gcMu.Unlock()

	r.Record(FrameRecord{Timestamp: 190 * time.Millisecond, Total: 20 * time.Millisecond})
	r.Release()
	r.gcMu.Lock()
	if r.hasJankGCWatermark || r.lastJankNumGC != 0 || r.gcStats.Pause != nil || r.gcStats.PauseEnd != nil {
		r.gcMu.Unlock()
		t.Fatal("Release did not clear jank GC watermark and buffers")
	}
	r.gcMu.Unlock()

	// Concurrent jank recording must be race-free under -race.
	r.SetMask(MaskFrame | MaskJank)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				r.Record(FrameRecord{
					Timestamp: time.Duration(i+1) * 16 * time.Millisecond,
					Total:     20 * time.Millisecond,
				})
			}
		}()
	}
	wg.Wait()
}

func TestProbeGateG06ActivationAndNoTriggerFrozenLeak(t *testing.T) {
	prevGlobal := GlobalMask()
	SetGlobalMask(MaskOff)
	defer SetGlobalMask(prevGlobal)

	r := NewRecorder(false)
	if r.Enabled() || r.HasStorage() {
		t.Fatal("expected disabled fresh recorder")
	}

	// 1. StartCapture activates Enabled() and records frames; StopCapture deactivates it.
	r.StartCapture(MinCaptureFrames, false)
	if !r.Enabled() {
		t.Fatal("expected Enabled()=true while StartCapture is active")
	}
	r.Record(FrameRecord{Timestamp: 16 * time.Millisecond, Total: time.Millisecond})
	if got := len(r.CapturedFrames(nil, 0)); got != 1 {
		t.Fatalf("expected 1 captured frame, got %d", got)
	}
	r.StopCapture()
	if r.Enabled() {
		t.Fatal("expected Enabled()=false after StopCapture on MaskOff recorder")
	}
	r.Release()

	// 2. ArmTrigger with DefaultTriggerSpec (Budget==0, OneShot==true) activates Enabled()
	// during TriggerArmed and TriggerCollecting, fires on default jank budget, and NEVER leaks TriggerFrozen!
	r.ArmTrigger(TriggerSpec{Mask: TriggerJank, PostFrames: 2, OneShot: true})
	if !r.Enabled() {
		t.Fatal("expected Enabled()=true while TriggerArmed")
	}
	r.Record(FrameRecord{Timestamp: 16 * time.Millisecond, Total: 2 * time.Millisecond})
	r.Record(FrameRecord{Timestamp: 32 * time.Millisecond, Total: 25 * time.Millisecond}) // exceeds default 16.67ms budget
	st, _, _ := r.TriggerStatus()
	if st != TriggerCollecting {
		t.Fatalf("expected TriggerCollecting after slow frame, got %v", st)
	}
	if !r.Enabled() {
		t.Fatal("expected Enabled()=true while TriggerCollecting")
	}
	r.Record(FrameRecord{Timestamp: 48 * time.Millisecond, Total: time.Millisecond})
	r.Record(FrameRecord{Timestamp: 64 * time.Millisecond, Total: time.Millisecond})
	st, _, hasInc := r.TriggerStatus()
	if st != TriggerFrozen || !hasInc {
		t.Fatalf("expected TriggerFrozen with incident, got state=%v hasInc=%v", st, hasInc)
	}
	if r.Enabled() {
		t.Fatal("PROBE-03 regression: Enabled() leaked true during TriggerFrozen")
	}
	framesAtFreeze := r.Frames()
	r.Record(FrameRecord{Timestamp: 80 * time.Millisecond, Total: time.Millisecond})
	if r.Frames() != framesAtFreeze {
		t.Fatalf("Record() still recorded frame while TriggerFrozen: before=%d after=%d", framesAtFreeze, r.Frames())
	}
	r.Release()

	// 3. TriggerNow transitions to TriggerFrozen and must NOT leak Enabled()=true.
	r.TriggerNow()
	if r.Enabled() {
		t.Fatal("TriggerNow() leaked Enabled()=true in TriggerFrozen")
	}
	r.Release()

	// 4. Maskless frame observer activates Enabled() without allocating ring storage.
	var seen int
	unsubFrame := r.Observe(EventObserver{
		Mask:    MaskOff,
		OnFrame: func(FrameRecord) { seen++ },
	})
	if !r.Enabled() {
		t.Fatal("expected Enabled()=true for maskless OnFrame observer")
	}
	r.Record(FrameRecord{Timestamp: 16 * time.Millisecond, Total: time.Millisecond})
	if seen != 1 {
		t.Fatalf("maskless frame observer saw %d frames, want 1", seen)
	}
	if r.HasStorage() {
		t.Fatal("maskless frame observer unexpectedly allocated probeStore")
	}
	unsubFrame()
	if r.Enabled() {
		t.Fatal("expected Enabled()=false after unregistering maskless frame observer")
	}

	// 5. Maskless input-only and scope-only observers keep Enabled()==false (no StepFrame overhead)
	// while exposing WantInput()/WantScope().
	unsubIn := r.Observe(EventObserver{OnInput: func(InputRecord) {}})
	if r.Enabled() || !r.WantInput() || r.WantScope() {
		t.Fatalf("input-only observer mismatch: enabled=%v wantIn=%v wantScope=%v", r.Enabled(), r.WantInput(), r.WantScope())
	}
	unsubIn()

	unsubSc := r.Observe(EventObserver{OnScope: func(ScopeAttribution) {}})
	if r.Enabled() || r.WantInput() || !r.WantScope() {
		t.Fatalf("scope-only observer mismatch: enabled=%v wantIn=%v wantScope=%v", r.Enabled(), r.WantInput(), r.WantScope())
	}
	unsubSc()
}

func TestProbeSetEnabledFalseClearsDefaultAndIsolatesRecorders(t *testing.T) {
	prevGlobal := GlobalMask()
	prevDef := Default().Mask()
	defer func() {
		SetGlobalMask(prevGlobal)
		Default().SetMask(prevDef)
	}()

	// Simulate ETCH_PROBE=all on defaultRec while globalMask is MaskOff.
	SetGlobalMask(MaskOff)
	Default().SetMask(MaskAll)

	isolated := NewRecorder(false)
	if isolated.Enabled() {
		t.Fatal("non-default NewRecorder(false) should stay isolated when only defaultRec has mask")
	}
	if !Enabled() {
		t.Fatal("package Enabled() should reflect active defaultRec")
	}

	SetEnabled(false)
	if Enabled() || Default().Enabled() || GlobalMask() != MaskOff {
		t.Fatalf("SetEnabled(false) failed to disable defaultRec/globalMask: pkg=%v def=%v global=%v",
			Enabled(), Default().Enabled(), GlobalMask())
	}

	// ClearGlobalMask only clears requested bits without enabling isolated recorders.
	SetGlobalMask(MaskAll)
	ClearGlobalMask(MaskJank)
	if GlobalMask()&MaskJank != 0 || GlobalMask()&MaskFrame == 0 {
		t.Fatalf("ClearGlobalMask(MaskJank) unexpected global mask: %v", GlobalMask())
	}
}

func TestProbeLastFrameSnapshotSinceAndZeroAllocSummary(t *testing.T) {
	r := NewRecorderMask(MaskAll)
	if _, ok := r.LastFrame(); ok {
		t.Fatal("expected LastFrame ok=false on empty recorder")
	}
	r.SetJankBudget(5 * time.Millisecond)
	r.Record(FrameRecord{Frame: 1, Timestamp: 16 * time.Millisecond, Total: 2 * time.Millisecond})
	r.RecordInput(InputRecord{Kind: 1, HitNodeID: 7})
	r.RecordScope(1, 3, ReasonDirtyScope)
	tag := RegisterSpanTag("probe.snap.span")
	r.RecordSpan(tag, 1, time.Millisecond)
	r.Record(FrameRecord{Frame: 2, Timestamp: 32 * time.Millisecond, Total: 12 * time.Millisecond})

	last, ok := r.LastFrame()
	if !ok || last.Frame != 2 {
		t.Fatalf("LastFrame() = (%+v, %v), want Frame=2", last, ok)
	}

	var snap StreamSnapshot
	r.SnapshotSince(&snap, 0, 0, -1)
	if len(snap.Frames) != 2 || len(snap.Janks) != 1 || len(snap.Inputs) != 1 || len(snap.Scopes) != 1 || len(snap.Spans) != 1 {
		t.Fatalf("unexpected SnapshotSince counts: frames=%d janks=%d inputs=%d scopes=%d spans=%d",
			len(snap.Frames), len(snap.Janks), len(snap.Inputs), len(snap.Scopes), len(snap.Spans))
	}
	if snap.LastSeq < last.Seq {
		t.Fatalf("SnapshotSince LastSeq=%d < last.Seq=%d", snap.LastSeq, last.Seq)
	}

	// Subsequent delta cut from snap.LastSeq returns zero duplicates.
	r.SnapshotSince(&snap, snap.LastSeq, snap.LastMemSeq, -1)
	if len(snap.Frames) != 0 || len(snap.Janks) != 0 || len(snap.Inputs) != 0 || len(snap.Scopes) != 0 || len(snap.Spans) != 0 {
		t.Fatalf("expected empty delta after LastSeq cut, got frames=%d janks=%d inputs=%d scopes=%d spans=%d",
			len(snap.Frames), len(snap.Janks), len(snap.Inputs), len(snap.Scopes), len(snap.Spans))
	}

	// Summary and LastFrame must stay 0 allocs/op.
	if allocs := testing.AllocsPerRun(50, func() { _ = r.Summary() }); allocs != 0 {
		t.Fatalf("Summary() allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(50, func() { _, _ = r.LastFrame() }); allocs != 0 {
		t.Fatalf("LastFrame() allocs = %v, want 0", allocs)
	}
}
