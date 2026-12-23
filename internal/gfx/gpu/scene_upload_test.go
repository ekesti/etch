package gpu

import (
	"testing"

	"ekesti.dev/etch/internal/gfx/scene"
)

func TestSceneUploadTrackerStateMachine(t *testing.T) {
	const numSlots = 3
	var tr SceneUploadTracker
	var slots [numSlots]SceneSlotState
	allFit := SceneSlotFits{BaseOK: true, BrushesOK: true, CurvesOK: true, MetricsOK: true, MetricsPrevOK: true}

	sc := &scene.GPUScene{
		StoreVersion: 1,
		BrushVersion: 1,
		Items:        make([]scene.Item, 16),
		Bounds:       make([]scene.CullBounds, 16),
		Glyphs:       make([]scene.GlyphInst, 8),
		GlyphMetrics: make([]scene.GlyphMetric, 4),
		Brushes:      make([]scene.BrushGPU, 2),
		GradStops:    make([]scene.GradientStopGPU, 2),
	}

	var seq uint64
	step := func(slotIdx int, fits SceneSlotFits) SceneUploadPlan {
		seq++
		p := tr.Plan(slotIdx, numSlots, &slots[slotIdx], sc, seq, fits)
		tr.Commit(&slots[slotIdx], sc, seq, p.Mode)
		return p
	}

	// Warm all 3 slots -> must be SceneUploadFull.
	for s := range numSlots {
		if p := step(s, allFit); p.Mode != SceneUploadFull {
			t.Fatalf("warm slot %d: mode=%v, want Full", s, p.Mode)
		}
	}

	// Sparse StoreVersion bump without BrushVersion bump -> Delta, no brushes/curves/metrics.
	sc.StoreVersion = 2
	sc.DirtyItemRanges = []scene.PoolRange{{Start: 2, Count: 1}}
	p := step(0, allFit)
	if p.Mode != SceneUploadDelta || len(p.ItemRanges) != 1 || p.ItemRanges[0] != (scene.PoolRange{Start: 2, Count: 1}) {
		t.Fatalf("unexpected delta plan: %+v", p)
	}
	if p.BrushesFull || p.CurvesFull || p.MetricsFull || p.MetricsTail.Count != 0 {
		t.Fatalf("unexpected secondary pool upload on item-only bump: %+v", p)
	}

	// Next slot catches up on slot 0's item range AND picks up BrushVersion bump + appended GlyphMetrics.
	sc.StoreVersion = 3
	sc.BrushVersion = 2
	sc.DirtyItemRanges = []scene.PoolRange{{Start: 3, Count: 1}}
	sc.GlyphMetrics = append(sc.GlyphMetrics, scene.GlyphMetric{}, scene.GlyphMetric{})
	p1 := step(1, allFit)
	if p1.Mode != SceneUploadDelta || !p1.BrushesFull || p1.MetricsFull || p1.MetricsTail != (scene.PoolRange{Start: 4, Count: 2}) {
		t.Fatalf("slot 1 delta mismatch: %+v", p1)
	}
	if len(p1.ItemRanges) != 1 || p1.ItemRanges[0] != (scene.PoolRange{Start: 2, Count: 2}) {
		t.Fatalf("expected merged item range [2..4), got %+v", p1.ItemRanges)
	}

	// FullPoolDirty with SAME StoreVersion forces full upload on all 3 slots!
	sc.DirtyItemRanges = nil
	sc.FullPoolDirty = true
	for s := range numSlots {
		idx := (2 + s) % numSlots
		if s > 0 {
			sc.FullPoolDirty = false
		}
		if pf := step(idx, allFit); pf.Mode != SceneUploadFull {
			t.Fatalf("FullPoolDirty propagation slot %d: mode=%v, want Full", idx, pf.Mode)
		}
	}

	// Zero-alloc steady-state verification.
	sc.DirtyItemRanges = []scene.PoolRange{{Start: 1, Count: 2}}
	sc.Patches = []scene.PatchRec{{Slot: 5}}
	allocs := testing.AllocsPerRun(100, func() {
		sc.StoreVersion++
		seq++
		s := int(seq % numSlots)
		pl := tr.Plan(s, numSlots, &slots[s], sc, seq, allFit)
		tr.Commit(&slots[s], sc, seq, pl.Mode)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs in steady state, got %v", allocs)
	}
}

func TestSceneUploadTrackerShrinkAndCurveTail(t *testing.T) {
	const numSlots = 3
	var tr SceneUploadTracker
	var slots [numSlots]SceneSlotState
	allFitTail := SceneSlotFits{
		BaseOK: true, BrushesOK: true, CurvesOK: true, CurvesTailOK: true,
		MetricsOK: true, MetricsPrevOK: true,
	}

	sc := &scene.GPUScene{
		StoreVersion:  1,
		BrushVersion:  1,
		CurveVersion:  1,
		MetricVersion: 1,
		Items:         make([]scene.Item, 20),
		Bounds:        make([]scene.CullBounds, 20),
		Glyphs:        make([]scene.GlyphInst, 16),
		GlyphMetrics:  make([]scene.GlyphMetric, 8),
		CurveShapes:   make([]scene.CurveShapeGPU, 4),
		CurveSegs:     make([]scene.CurveSegGPU, 12),
		CurveBands:    make([]scene.CurveBandGPU, 6),
		CurveIndices:  make([]uint32, 10),
		Brushes:       make([]scene.BrushGPU, 2),
		GradStops:     make([]scene.GradientStopGPU, 2),
	}
	sc.CurveShapes[1].SegCount()
	sc.CurveShapes[1].SegStart = 3
	sc.CurveSegs[0].P0 = [2]float32{1, 2}

	var seq uint64
	step := func(slotIdx int, fits SceneSlotFits) SceneUploadPlan {
		seq++
		p := tr.Plan(slotIdx, numSlots, &slots[slotIdx], sc, seq, fits)
		tr.Commit(&slots[slotIdx], sc, seq, p.Mode)
		return p
	}

	// Warm all 3 slots.
	for s := range numSlots {
		p := step(s, allFitTail)
		if p.Mode != SceneUploadFull || !p.CurvesFull || !p.MetricsFull {
			t.Fatalf("warm slot %d: unexpected plan %+v", s, p)
		}
	}

	// 1. Shrinking Items/Bounds/Glyphs (e.g. Backspace or Field->Desk) stays in SceneUploadDelta!
	sc.StoreVersion++
	sc.Items = sc.Items[:12]
	sc.Bounds = sc.Bounds[:12]
	sc.Glyphs = sc.Glyphs[:10]
	sc.DirtyItemRanges = []scene.PoolRange{{Start: 4, Count: 1}}
	sc.DirtyGlyphRanges = []scene.PoolRange{{Start: 8, Count: 2}}
	pShrink := step(0, allFitTail)
	if pShrink.Mode != SceneUploadDelta || pShrink.CurvesFull || pShrink.MetricsFull || pShrink.BrushesFull {
		t.Fatalf("shrink must stay SceneUploadDelta without secondary full uploads: %+v", pShrink)
	}
	if len(pShrink.ItemRanges) != 1 || pShrink.ItemRanges[0] != (scene.PoolRange{Start: 4, Count: 1}) {
		t.Fatalf("unexpected shrink ItemRanges: %+v", pShrink.ItemRanges)
	}

	// 2. Subsequent growth after shrink uploads the regrown region [12..15) for slot 1 (which still had st.items=20!).
	sc.StoreVersion++
	sc.Items = append(sc.Items, make([]scene.Item, 3)...)
	sc.Bounds = append(sc.Bounds, make([]scene.CullBounds, 3)...)
	sc.DirtyItemRanges = nil
	sc.DirtyGlyphRanges = nil
	pRegrow := step(1, allFitTail)
	if pRegrow.Mode != SceneUploadDelta {
		t.Fatalf("regrow must stay SceneUploadDelta, got %+v", pRegrow)
	}
	if len(pRegrow.ItemRanges) != 2 || pRegrow.ItemRanges[0] != (scene.PoolRange{Start: 4, Count: 1}) || pRegrow.ItemRanges[1] != (scene.PoolRange{Start: 12, Count: 3}) {
		t.Fatalf("slot 1 must pick up shrink-frame dirty [4..5) AND regrown [12..15), got %+v", pRegrow.ItemRanges)
	}

	// 3. Append-only CurveTable growth uploads ONLY the tails when CurvesTailOK=true, and CurvesFull=true when CurvesTailOK=false.
	sc.StoreVersion++
	sc.CurveVersion++
	sc.CurveShapes = append(sc.CurveShapes, scene.CurveShapeGPU{SegStart: 12})
	sc.CurveSegs = append(sc.CurveSegs, scene.CurveSegGPU{P0: [2]float32{9, 9}}, scene.CurveSegGPU{})
	sc.CurveBands = append(sc.CurveBands, scene.CurveBandGPU{Start: 10, Count: 2})
	sc.CurveIndices = append(sc.CurveIndices, 12, 13)
	pTail := step(2, allFitTail)
	if pTail.Mode != SceneUploadDelta || pTail.CurvesFull {
		t.Fatalf("curve append with CurvesTailOK must not force CurvesFull: %+v", pTail)
	}
	if pTail.CurveShapesTail != (scene.PoolRange{Start: 4, Count: 1}) ||
		pTail.CurveSegsTail != (scene.PoolRange{Start: 12, Count: 2}) ||
		pTail.CurveBandsTail != (scene.PoolRange{Start: 6, Count: 1}) ||
		pTail.CurveIndicesTail != (scene.PoolRange{Start: 10, Count: 2}) {
		t.Fatalf("unexpected curve tails: %+v", pTail)
	}
	// Caller without CurvesTailOK (e.g. Metal) gets CurvesFull=true safely.
	noTailFits := allFitTail
	noTailFits.CurvesTailOK = false
	sc.StoreVersion++
	pNoTail := step(0, noTailFits)
	if pNoTail.Mode != SceneUploadDelta || !pNoTail.CurvesFull {
		t.Fatalf("caller without CurvesTailOK must get CurvesFull=true on curve append: %+v", pNoTail)
	}
	// Slot 1 still catches up via tails.
	sc.StoreVersion++
	pSlot1Tail := step(1, allFitTail)
	if pSlot1Tail.CurvesFull || pSlot1Tail.CurveShapesTail != (scene.PoolRange{Start: 4, Count: 1}) {
		t.Fatalf("slot 1 curve tail mismatch: %+v", pSlot1Tail)
	}

	// 4. FullPoolDirty + spurious CurveVersion/MetricVersion bump with identical content -> 0 curve/metric upload!
	sc.StoreVersion++
	sc.FullPoolDirty = true
	sc.CurveVersion++
	sc.MetricVersion++
	for s := range numSlots {
		idx := (2 + s) % numSlots
		if s > 0 {
			sc.FullPoolDirty = false
		}
		pf := step(idx, allFitTail)
		if pf.Mode != SceneUploadFull {
			t.Fatalf("FullPoolDirty slot %d: want SceneUploadFull, got %v", idx, pf.Mode)
		}
		if pf.CurvesFull || pf.CurveShapesTail.Count != 0 || pf.CurveSegsTail.Count != 0 {
			t.Fatalf("unchanged curves must not re-upload on FullPoolDirty slot %d: %+v", idx, pf)
		}
		if pf.MetricsFull || pf.MetricsTail.Count != 0 {
			t.Fatalf("unchanged metrics must not re-upload on FullPoolDirty slot %d: %+v", idx, pf)
		}
	}

	// 5. CurveTable compaction (shrink) or in-place mutation forces CurvesFull across all 3 slots!
	sc.StoreVersion++
	sc.CurveVersion++
	sc.CurveSegs[0].P0 = [2]float32{99, 99}
	for s := range numSlots {
		sc.StoreVersion++
		pm := step(s, allFitTail)
		if !pm.CurvesFull {
			t.Fatalf("in-place curve mutation must force CurvesFull on slot %d: %+v", s, pm)
		}
	}

	// 6. Partial curve growth (only CurveIndices grows while Shapes/Segs/Bands stay unchanged)
	// and in-place GlyphMetric mutation on FullPoolDirty must preserve exact hash tracking.
	sc.StoreVersion++
	sc.CurveVersion++
	sc.CurveIndices = append(sc.CurveIndices, 14)
	pIdxOnly := step(0, allFitTail)
	if pIdxOnly.CurvesFull || pIdxOnly.CurveIndicesTail != (scene.PoolRange{Start: 12, Count: 1}) ||
		pIdxOnly.CurveShapesTail.Count != 0 || pIdxOnly.CurveSegsTail.Count != 0 || pIdxOnly.CurveBandsTail.Count != 0 {
		t.Fatalf("partial curve growth mismatch: %+v", pIdxOnly)
	}

	sc.StoreVersion++
	sc.FullPoolDirty = true
	sc.GlyphMetrics[0].W += 1
	pMutMetric := step(1, allFitTail)
	sc.FullPoolDirty = false
	if !pMutMetric.MetricsFull {
		t.Fatalf("in-place GlyphMetrics mutation on FullPoolDirty must force MetricsFull: %+v", pMutMetric)
	}
}

func TestSceneUploadTrackerCurveCompactEpochFastPath(t *testing.T) {
	var tracker SceneUploadTracker
	var slots [2]SceneSlotState
	seq := uint64(0)
	allFitTail := SceneSlotFits{BaseOK: true, BrushesOK: true, CurvesOK: true, CurvesTailOK: true, MetricsOK: true, MetricsPrevOK: true}

	sc := &scene.GPUScene{
		SnapGen:           1,
		StoreVersion:      1,
		CurveVersion:      1,
		CurveCompactEpoch: 1,
		Items:             make([]scene.Item, 2),
		Bounds:            make([]scene.CullBounds, 2),
		CurveShapes:       make([]scene.CurveShapeGPU, 3),
		CurveSegs:         make([]scene.CurveSegGPU, 6),
		CurveBands:        make([]scene.CurveBandGPU, 6),
		CurveIndices:      make([]uint32, 6),
	}

	step := func(slotIdx int) SceneUploadPlan {
		seq++
		p := tracker.Plan(slotIdx, len(slots), &slots[slotIdx], sc, seq, allFitTail)
		tracker.Commit(&slots[slotIdx], sc, seq, p.Mode)
		return p
	}

	// Warm both slots.
	for s := range slots {
		if p := step(s); !p.CurvesFull {
			t.Fatalf("initial slot %d must upload full curves: %+v", s, p)
		}
	}

	// Append-only growth with same CurveCompactEpoch -> tail-only upload, CurvesFull=false.
	sc.StoreVersion++
	sc.CurveVersion++
	sc.CurveShapes = append(sc.CurveShapes, scene.CurveShapeGPU{SegStart: 6})
	sc.CurveSegs = append(sc.CurveSegs, scene.CurveSegGPU{}, scene.CurveSegGPU{})
	pTail := step(0)
	if pTail.CurvesFull || pTail.CurveShapesTail != (scene.PoolRange{Start: 3, Count: 1}) ||
		pTail.CurveSegsTail != (scene.PoolRange{Start: 6, Count: 2}) {
		t.Fatalf("expected append-only curve tail plan on same CurveCompactEpoch, got %+v", pTail)
	}

	// Compaction bumps CurveCompactEpoch -> forces CurvesFull across every slot even if lengths stay >= previous.
	sc.StoreVersion++
	sc.CurveVersion++
	sc.CurveCompactEpoch++
	for s := range slots {
		pComp := step(s)
		if !pComp.CurvesFull {
			t.Fatalf("slot %d: CurveCompactEpoch bump must force CurvesFull: %+v", s, pComp)
		}
	}
}

func TestSceneUploadTrackerZeroVersionMutationAndRingGaps(t *testing.T) {
	const numSlots = 3
	var tr SceneUploadTracker
	var slots [numSlots]SceneSlotState
	allFit := SceneSlotFits{BaseOK: true, BrushesOK: true, CurvesOK: true, CurvesTailOK: true, MetricsOK: true, MetricsPrevOK: true}

	// 1. Direct GPUScene caller with StoreVersion=0, MetricVersion=0, CurveVersion=0:
	// in-place mutations MUST be detected and force full uploads (GFX-07).
	sc := &scene.GPUScene{
		SnapGen:      1,
		Items:        make([]scene.Item, 4),
		Bounds:       make([]scene.CullBounds, 4),
		GlyphMetrics: []scene.GlyphMetric{{W: 8, H: 12}},
		CurveShapes:  []scene.CurveShapeGPU{{SegStart: 0}},
		CurveSegs:    []scene.CurveSegGPU{{P0: [2]float32{1, 2}}},
		CurveBands:   []scene.CurveBandGPU{{Start: 0, Count: 1}},
		CurveIndices: []uint32{0},
	}
	seq := uint64(0)
	step := func(slotIdx int, s uint64) SceneUploadPlan {
		p := tr.Plan(slotIdx, numSlots, &slots[slotIdx], sc, s, allFit)
		tr.Commit(&slots[slotIdx], sc, s, p.Mode)
		return p
	}
	for s := range numSlots {
		seq++
		step(s, seq)
	}
	// Mutate GlyphMetrics and CurveSegs in place without bumping any version field.
	sc.GlyphMetrics[0].W = 16
	sc.CurveSegs[0].P0 = [2]float32{42, 99}
	seq++
	p := step(0, seq)
	if p.Mode != SceneUploadFull || !p.MetricsFull || !p.CurvesFull {
		t.Fatalf("0-version in-place mutation must trigger Full + MetricsFull + CurvesFull, got %+v", p)
	}

	// 2. Non-contiguous seq gap must fall back to SceneUploadFull (never skip lost ring entries).
	tr.Reset()
	slots = [numSlots]SceneSlotState{}
	sc2 := &scene.GPUScene{
		StoreVersion: 1,
		Items:        make([]scene.Item, 8),
		Bounds:       make([]scene.CullBounds, 8),
	}
	p1 := tr.Plan(0, numSlots, &slots[0], sc2, 1, allFit)
	tr.Commit(&slots[0], sc2, 1, p1.Mode)
	// Skip seq=2 completely and jump straight to seq=3 (diff 2 <= numSlots, but ring[2] missing).
	sc2.StoreVersion = 2
	sc2.DirtyItemRanges = []scene.PoolRange{{Start: 1, Count: 1}}
	pGap := tr.Plan(0, numSlots, &slots[0], sc2, 3, allFit)
	if pGap.Mode != SceneUploadFull {
		t.Fatalf("non-contiguous seq gap (1 -> 3) must fall back to SceneUploadFull, got %+v", pGap)
	}
}
