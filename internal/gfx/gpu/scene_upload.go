package gpu

import (
	"hash/maphash"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/scene"
)

const maxSceneUploadSlots = 4

// SceneUploadMode selects the per-slot base-pool upload path for a frame.
type SceneUploadMode uint8

const (
	SceneUploadFull SceneUploadMode = iota
	SceneUploadDelta
	SceneUploadPatchOnly
)

type sceneUploadRingEntry struct {
	patchSlots  []uint32
	patchSeq    uint64
	dirtyItems  []scene.PoolRange
	dirtyGlyphs []scene.PoolRange
	storeVer    uint64
	itemsLen    int
	boundsLen   int
	glyphsLen   int
	fullDirty   bool
}

// SceneSlotState tracks what a single in-flight GPU slot has already uploaded
// for all GPUScene pools (base pools + epoch-tracked Transforms/Clips/Params).
type SceneSlotState struct {
	epoch, frameSeq, storeVer, curveVer, metricVer, brushVer uint64
	curveResetEpoch, metricResetEpoch                        uint64
	items, bounds, glyphs, gMetrics, curves, brushes, stops  int
	curveShapes, curveSegs, curveBands, curveIndices         int
	Pools                                                    PoolSlotState
}

// Invalidate forces the next upload for this slot to perform a full re-upload.
func (st *SceneSlotState) Invalidate() { *st = SceneSlotState{} }

// UploadedGlyphMetrics returns the count of GlyphMetrics previously uploaded to this slot.
func (st *SceneSlotState) UploadedGlyphMetrics() int { return st.gMetrics }

// SceneSlotFits reports whether the destination GPU buffers of a slot are
// resident, non-volatile, and large enough for the current scene without reallocation.
type SceneSlotFits struct {
	BaseOK        bool // items, bounds, glyphInsts buffers fit len(sc.Items/Bounds/Glyphs)
	BrushesOK     bool // brushes & gradStops buffers fit
	CurvesOK      bool // curveShapes/Segs/Bands/Indices buffers fit
	CurvesTailOK  bool // caller uploads Curve*Tail ranges when CurvesFull is false
	MetricsOK     bool // glyphMetrics buffer fits len(sc.GlyphMetrics)
	MetricsPrevOK bool // glyphMetrics buffer is valid for previously uploaded st.gMetrics
	ForceFull     bool // backend-specific full-upload trigger (e.g. Vulkan slot.sceneDirty)
}

// SceneUploadPlan describes the exact zero-alloc upload actions for one slot.
// Slices alias internal scratch storage in SceneUploadTracker and remain valid
// until the next Plan call.
type SceneUploadPlan struct {
	Mode             SceneUploadMode
	ItemRanges       []scene.PoolRange
	BoundRanges      []scene.PoolRange
	GlyphRanges      []scene.PoolRange
	PatchSlots       []uint32
	BrushesFull      bool
	CurvesFull       bool
	CurveShapesTail  scene.PoolRange
	CurveSegsTail    scene.PoolRange
	CurveBandsTail   scene.PoolRange
	CurveIndicesTail scene.PoolRange
	MetricsFull      bool
	MetricsTail      scene.PoolRange
}

// SceneUploadTracker unifies the per-frame in-flight slot/epoch/version/patch-ring
// upload state machine shared by Metal, Vulkan, and D3D12 (0 steady-state allocs).
type SceneUploadTracker struct {
	Pools        PoolSync
	lastSnapGen  uint64
	snapEpoch    uint64
	lastStoreVer uint64
	ring         [maxSceneUploadSlots]sceneUploadRingEntry

	hashSeed              maphash.Seed
	hashSeedInit          bool
	curveResetEpoch       uint64
	lastCurveVer          uint64
	lastCurveCompactEpoch uint64
	lastCurveLens         [4]int
	lastCurveHashes       [4]uint64

	metricResetEpoch uint64
	lastMetricVer    uint64
	lastMetricLen    int
	lastMetricHash   uint64

	itemRanges  []scene.PoolRange
	boundRanges []scene.PoolRange
	glyphRanges []scene.PoolRange
	patchSlots  []uint32
}

// Reset drops all retained ring and epoch history (call on ResetSession).
func (t *SceneUploadTracker) Reset() {
	t.Pools.Reset()
	t.lastSnapGen = 0
	t.snapEpoch = 0
	t.lastStoreVer = 0
	t.curveResetEpoch = 0
	t.lastCurveVer = 0
	t.lastCurveCompactEpoch = 0
	t.lastCurveLens = [4]int{}
	t.lastCurveHashes = [4]uint64{}
	t.metricResetEpoch = 0
	t.lastMetricVer = 0
	t.lastMetricLen = 0
	t.lastMetricHash = 0
	for i := range t.ring {
		t.ring[i].patchSlots = t.ring[i].patchSlots[:0]
		t.ring[i].patchSeq = 0
		t.ring[i].dirtyItems = t.ring[i].dirtyItems[:0]
		t.ring[i].dirtyGlyphs = t.ring[i].dirtyGlyphs[:0]
		t.ring[i].storeVer = 0
		t.ring[i].itemsLen = 0
		t.ring[i].boundsLen = 0
		t.ring[i].glyphsLen = 0
		t.ring[i].fullDirty = false
	}
}

func sliceAsBytes[T any](s []T) []byte {
	if len(s) == 0 {
		return nil
	}
	var z T
	return unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), uintptr(len(s))*unsafe.Sizeof(z))
}

func (t *SceneUploadTracker) ensureSeed() {
	if !t.hashSeedInit {
		t.hashSeed = maphash.MakeSeed()
		t.hashSeedInit = true
	}
}

func (t *SceneUploadTracker) syncCurveContent(sc *scene.GPUScene, forceVerify bool) {
	n0, n1, n2, n3 := len(sc.CurveShapes), len(sc.CurveSegs), len(sc.CurveBands), len(sc.CurveIndices)
	needCheck := forceVerify || t.curveResetEpoch == 0 || sc.FullPoolDirty || sc.CurveVersion != t.lastCurveVer ||
		sc.CurveCompactEpoch != t.lastCurveCompactEpoch ||
		n0 != t.lastCurveLens[0] || n1 != t.lastCurveLens[1] || n2 != t.lastCurveLens[2] || n3 != t.lastCurveLens[3]
	if !needCheck {
		return
	}
	// O(1) epoch fast path: when CurveCompactEpoch is populated by SceneStore/CurveTable,
	// existing entries < prevLen are guaranteed immutable while CurveCompactEpoch is unchanged
	// and lengths do not shrink (CurveTable.Intern is strictly append-only).
	if sc.CurveCompactEpoch != 0 {
		if t.curveResetEpoch == 0 {
			t.curveResetEpoch = 1
		} else {
			p0, p1, p2, p3 := t.lastCurveLens[0], t.lastCurveLens[1], t.lastCurveLens[2], t.lastCurveLens[3]
			if sc.CurveCompactEpoch != t.lastCurveCompactEpoch || n0 < p0 || n1 < p1 || n2 < p2 || n3 < p3 {
				t.curveResetEpoch++
			}
		}
		t.lastCurveCompactEpoch = sc.CurveCompactEpoch
		t.lastCurveVer = sc.CurveVersion
		t.lastCurveLens = [4]int{n0, n1, n2, n3}
		return
	}
	t.ensureSeed()
	var h0, h1, h2, h3 uint64
	haveH0, haveH1, haveH2, haveH3 := false, false, false, false
	if t.curveResetEpoch == 0 {
		t.curveResetEpoch = 1
	} else if t.lastCurveCompactEpoch != 0 {
		t.curveResetEpoch++
	} else {
		p0, p1, p2, p3 := t.lastCurveLens[0], t.lastCurveLens[1], t.lastCurveLens[2], t.lastCurveLens[3]
		if n0 < p0 || n1 < p1 || n2 < p2 || n3 < p3 {
			t.curveResetEpoch++
		} else {
			ph0 := maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveShapes[:p0]))
			ph1 := maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveSegs[:p1]))
			ph2 := maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveBands[:p2]))
			ph3 := maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveIndices[:p3]))
			if ph0 != t.lastCurveHashes[0] || ph1 != t.lastCurveHashes[1] || ph2 != t.lastCurveHashes[2] || ph3 != t.lastCurveHashes[3] {
				t.curveResetEpoch++
			}
			if n0 == p0 {
				h0, haveH0 = ph0, true
			}
			if n1 == p1 {
				h1, haveH1 = ph1, true
			}
			if n2 == p2 {
				h2, haveH2 = ph2, true
			}
			if n3 == p3 {
				h3, haveH3 = ph3, true
			}
		}
	}
	if !haveH0 {
		h0 = maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveShapes))
	}
	if !haveH1 {
		h1 = maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveSegs))
	}
	if !haveH2 {
		h2 = maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveBands))
	}
	if !haveH3 {
		h3 = maphash.Bytes(t.hashSeed, sliceAsBytes(sc.CurveIndices))
	}
	t.lastCurveCompactEpoch = 0
	t.lastCurveVer = sc.CurveVersion
	t.lastCurveLens = [4]int{n0, n1, n2, n3}
	t.lastCurveHashes = [4]uint64{h0, h1, h2, h3}
}

func (t *SceneUploadTracker) syncMetricContent(sc *scene.GPUScene, forceVerify bool) {
	n := len(sc.GlyphMetrics)
	// Fast path: monotonic SceneStore frames (forceVerify == false) with unchanged
	// MetricVersion, non-shrinking length, and no FullPoolDirty avoid re-hashing
	// the immutable prefix. Direct 0-version GPUScene callers and SnapGen changes
	// pass forceVerify=true so in-place mutations are always detected (GFX-07).
	if !forceVerify && t.metricResetEpoch != 0 && !sc.FullPoolDirty && sc.MetricVersion == t.lastMetricVer && n >= t.lastMetricLen {
		if n > t.lastMetricLen {
			t.ensureSeed()
			t.lastMetricLen = n
			t.lastMetricHash = maphash.Bytes(t.hashSeed, sliceAsBytes(sc.GlyphMetrics))
		}
		return
	}
	t.ensureSeed()
	var mh uint64
	haveMH := false
	if t.metricResetEpoch == 0 {
		t.metricResetEpoch = 1
	} else if n < t.lastMetricLen {
		t.metricResetEpoch++
	} else {
		ph := maphash.Bytes(t.hashSeed, sliceAsBytes(sc.GlyphMetrics[:t.lastMetricLen]))
		if ph != t.lastMetricHash {
			t.metricResetEpoch++
		}
		if n == t.lastMetricLen {
			mh, haveMH = ph, true
		}
	}
	if !haveMH {
		mh = maphash.Bytes(t.hashSeed, sliceAsBytes(sc.GlyphMetrics))
	}
	t.lastMetricVer = sc.MetricVersion
	t.lastMetricLen = n
	t.lastMetricHash = mh
}

func (t *SceneUploadTracker) fillSecondaryPlan(plan *SceneUploadPlan, st *SceneSlotState, sc *scene.GPUScene, fits SceneSlotFits, forceBrushes bool) {
	if fits.ForceFull {
		plan.BrushesFull = true
		plan.CurvesFull = true
		plan.MetricsFull = true
		return
	}
	plan.BrushesFull = forceBrushes ||
		(sc.BrushVersion != 0 && sc.BrushVersion != st.brushVer) ||
		(sc.BrushVersion == 0 && (st.storeVer == 0 || sc.StoreVersion > st.storeVer) && (len(sc.Brushes) > 0 || len(sc.GradStops) > 0)) ||
		len(sc.Brushes) != st.brushes ||
		len(sc.GradStops) != st.stops ||
		!fits.BrushesOK

	// Curves: verify append-only prefix via curveResetEpoch so unchanged curves
	// (e.g. FullPoolDirty on Resize/shrink or prefixLen==0) upload 0 bytes, and
	// append-only CurveTable.Intern() uploads only the newly appended tail when CurvesTailOK.
	n0, n1, n2, n3 := len(sc.CurveShapes), len(sc.CurveSegs), len(sc.CurveBands), len(sc.CurveIndices)
	if n0 == 0 && n1 == 0 && n2 == 0 && n3 == 0 {
		plan.CurvesFull = st.curves != 0
	} else if st.curveResetEpoch != 0 && st.curveResetEpoch == t.curveResetEpoch && fits.CurvesOK &&
		n0 >= st.curveShapes && n1 >= st.curveSegs && n2 >= st.curveBands && n3 >= st.curveIndices {
		if n0 == st.curveShapes && n1 == st.curveSegs && n2 == st.curveBands && n3 == st.curveIndices {
			plan.CurvesFull = false
		} else if fits.CurvesTailOK {
			plan.CurvesFull = false
			if n0 > st.curveShapes {
				plan.CurveShapesTail = scene.PoolRange{Start: uint32(st.curveShapes), Count: uint32(n0 - st.curveShapes)}
			}
			if n1 > st.curveSegs {
				plan.CurveSegsTail = scene.PoolRange{Start: uint32(st.curveSegs), Count: uint32(n1 - st.curveSegs)}
			}
			if n2 > st.curveBands {
				plan.CurveBandsTail = scene.PoolRange{Start: uint32(st.curveBands), Count: uint32(n2 - st.curveBands)}
			}
			if n3 > st.curveIndices {
				plan.CurveIndicesTail = scene.PoolRange{Start: uint32(st.curveIndices), Count: uint32(n3 - st.curveIndices)}
			}
		} else {
			plan.CurvesFull = true
		}
	} else {
		plan.CurvesFull = true
	}

	// GlyphMetrics: preserve append-only tail uploads even across FullPoolDirty / MetricVersion bumps
	// when content prefix is verified identical.
	nM := len(sc.GlyphMetrics)
	if nM == 0 {
		plan.MetricsFull = st.gMetrics != 0
	} else if st.metricResetEpoch != 0 && st.metricResetEpoch == t.metricResetEpoch && nM >= st.gMetrics && fits.MetricsPrevOK {
		if nM > st.gMetrics {
			if fits.MetricsOK {
				plan.MetricsTail = scene.PoolRange{Start: uint32(st.gMetrics), Count: uint32(nM - st.gMetrics)}
			} else {
				plan.MetricsFull = true
			}
		}
	} else {
		plan.MetricsFull = true
	}
}

func (t *SceneUploadTracker) hasContiguousRing(fromSeq, toSeq uint64, maxSpan uint64) bool {
	if toSeq <= fromSeq || toSeq-fromSeq > maxSpan {
		return false
	}
	for s := fromSeq + 1; s <= toSeq; s++ {
		if t.ring[s%maxSceneUploadSlots].patchSeq != s {
			return false
		}
	}
	return true
}

// Plan records the current frame's scene delta into the sequence-indexed ring,
// records epoch-tracked pool ranges into t.Pools, and computes the minimal
// upload plan for slot state st.
func (t *SceneUploadTracker) Plan(curSlot, numSlots int, st *SceneSlotState, sc *scene.GPUScene, seq uint64, fits SceneSlotFits) SceneUploadPlan {
	_ = curSlot
	if numSlots <= 0 || numSlots > maxSceneUploadSlots {
		numSlots = maxSceneUploadSlots
	}
	cur := &t.ring[seq%maxSceneUploadSlots]
	cur.patchSlots = cur.patchSlots[:0]
	for i := range sc.Patches {
		cur.patchSlots = append(cur.patchSlots, sc.Patches[i].Slot)
	}
	cur.patchSeq = seq
	cur.dirtyItems = append(cur.dirtyItems[:0], sc.DirtyItemRanges...)
	cur.dirtyGlyphs = append(cur.dirtyGlyphs[:0], sc.DirtyGlyphRanges...)
	cur.storeVer = sc.StoreVersion
	cur.itemsLen = len(sc.Items)
	cur.boundsLen = len(sc.Bounds)
	cur.glyphsLen = len(sc.Glyphs)
	cur.fullDirty = sc.FullPoolDirty
	t.Pools.Record(sc)

	snapChanged := sc.SnapGen != 0 && sc.SnapGen != t.lastSnapGen
	if snapChanged {
		t.lastSnapGen = sc.SnapGen
		t.snapEpoch++
	}
	storeReset := sc.StoreVersion == 0 || t.lastStoreVer == 0 || sc.StoreVersion < t.lastStoreVer
	forceVerify := snapChanged || storeReset
	t.syncCurveContent(sc, forceVerify)
	t.syncMetricContent(sc, forceVerify)
	t.lastStoreVer = sc.StoreVersion

	curveCount := len(sc.CurveShapes) + len(sc.CurveSegs) + len(sc.CurveBands) + len(sc.CurveIndices)
	ringContiguous := t.hasContiguousRing(st.frameSeq, seq, uint64(numSlots))
	needFullForVer := sc.FullPoolDirty || fits.ForceFull
	if !needFullForVer && ringContiguous {
		for s := st.frameSeq + 1; s <= seq; s++ {
			if t.ring[s%maxSceneUploadSlots].fullDirty {
				needFullForVer = true
				break
			}
		}
	}
	storeSynced := sc.StoreVersion != 0 &&
		!needFullForVer &&
		ringContiguous &&
		st.storeVer != 0 &&
		sc.StoreVersion >= st.storeVer &&
		sc.StoreVersion-st.storeVer <= uint64(numSlots) &&
		fits.BaseOK
	sameSnap := !storeSynced &&
		sc.StoreVersion == 0 &&
		sc.SnapGen != 0 &&
		!needFullForVer &&
		ringContiguous &&
		st.epoch == t.snapEpoch &&
		fits.BaseOK && fits.BrushesOK && fits.CurvesOK && fits.MetricsOK &&
		len(sc.Items) == st.items &&
		len(sc.Bounds) == st.bounds &&
		len(sc.Glyphs) == st.glyphs &&
		len(sc.GlyphMetrics) == st.gMetrics &&
		len(sc.Brushes) == st.brushes &&
		len(sc.GradStops) == st.stops &&
		curveCount == st.curves &&
		st.curveResetEpoch == t.curveResetEpoch &&
		st.metricResetEpoch == t.metricResetEpoch &&
		(sc.CurveVersion == 0 || sc.CurveVersion == st.curveVer) &&
		(sc.MetricVersion == 0 || sc.MetricVersion == st.metricVer) &&
		(sc.BrushVersion == 0 || sc.BrushVersion == st.brushVer)

	if storeSynced {
		t.itemRanges, t.boundRanges, t.glyphRanges, t.patchSlots = t.itemRanges[:0], t.boundRanges[:0], t.glyphRanges[:0], t.patchSlots[:0]
		minItems, minBounds, minGlyphs := st.items, st.bounds, st.glyphs
		for s := st.frameSeq + 1; s <= seq; s++ {
			rk := &t.ring[s%maxSceneUploadSlots]
			if rk.itemsLen < minItems {
				minItems = rk.itemsLen
			}
			if rk.boundsLen < minBounds {
				minBounds = rk.boundsLen
			}
			if rk.glyphsLen < minGlyphs {
				minGlyphs = rk.glyphsLen
			}
		}
		for s := st.frameSeq + 1; s <= seq; s++ {
			rk := &t.ring[s%maxSceneUploadSlots]
			if rk.storeVer > st.storeVer || len(rk.dirtyItems) > 0 || len(rk.dirtyGlyphs) > 0 {
				for _, rg := range rk.dirtyItems {
					t.itemRanges = append(t.itemRanges, rg)
					t.boundRanges = append(t.boundRanges, rg)
				}
				for _, rg := range rk.dirtyGlyphs {
					t.glyphRanges = append(t.glyphRanges, rg)
				}
			}
			t.patchSlots = append(t.patchSlots, rk.patchSlots...)
		}
		if len(sc.Items) > minItems {
			t.itemRanges = append(t.itemRanges, scene.PoolRange{Start: uint32(minItems), Count: uint32(len(sc.Items) - minItems)})
		}
		if len(sc.Bounds) > minBounds {
			t.boundRanges = append(t.boundRanges, scene.PoolRange{Start: uint32(minBounds), Count: uint32(len(sc.Bounds) - minBounds)})
		}
		if len(sc.Glyphs) > minGlyphs {
			t.glyphRanges = append(t.glyphRanges, scene.PoolRange{Start: uint32(minGlyphs), Count: uint32(len(sc.Glyphs) - minGlyphs)})
		}
		plan := SceneUploadPlan{
			Mode:        SceneUploadDelta,
			ItemRanges:  mergePoolRanges(t.itemRanges, len(sc.Items)),
			BoundRanges: mergePoolRanges(t.boundRanges, len(sc.Bounds)),
			GlyphRanges: mergePoolRanges(t.glyphRanges, len(sc.Glyphs)),
			PatchSlots:  t.patchSlots,
		}
		t.fillSecondaryPlan(&plan, st, sc, fits, false)
		return plan
	}
	if sameSnap {
		t.patchSlots = t.patchSlots[:0]
		for s := st.frameSeq + 1; s <= seq; s++ {
			t.patchSlots = append(t.patchSlots, t.ring[s%maxSceneUploadSlots].patchSlots...)
		}
		return SceneUploadPlan{Mode: SceneUploadPatchOnly, PatchSlots: t.patchSlots}
	}
	plan := SceneUploadPlan{Mode: SceneUploadFull}
	t.fillSecondaryPlan(&plan, st, sc, fits, needFullForVer)
	return plan
}

// Commit updates st after the backend has executed plan and all PoolSync uploads.
func (t *SceneUploadTracker) Commit(st *SceneSlotState, sc *scene.GPUScene, seq uint64, mode SceneUploadMode) {
	switch mode {
	case SceneUploadPatchOnly:
		st.frameSeq = seq
	case SceneUploadDelta:
		st.storeVer, st.frameSeq = sc.StoreVersion, seq
		st.curveVer, st.metricVer, st.brushVer = sc.CurveVersion, sc.MetricVersion, sc.BrushVersion
		st.curveResetEpoch, st.metricResetEpoch = t.curveResetEpoch, t.metricResetEpoch
		st.items, st.bounds, st.glyphs = len(sc.Items), len(sc.Bounds), len(sc.Glyphs)
		st.gMetrics, st.brushes, st.stops = len(sc.GlyphMetrics), len(sc.Brushes), len(sc.GradStops)
		st.curveShapes, st.curveSegs, st.curveBands, st.curveIndices = len(sc.CurveShapes), len(sc.CurveSegs), len(sc.CurveBands), len(sc.CurveIndices)
		st.curves = st.curveShapes + st.curveSegs + st.curveBands + st.curveIndices
	default:
		if sc.SnapGen != 0 || sc.StoreVersion != 0 {
			st.epoch, st.frameSeq = t.snapEpoch, seq
			st.storeVer, st.curveVer, st.metricVer, st.brushVer = sc.StoreVersion, sc.CurveVersion, sc.MetricVersion, sc.BrushVersion
			st.curveResetEpoch, st.metricResetEpoch = t.curveResetEpoch, t.metricResetEpoch
			st.items, st.bounds, st.glyphs = len(sc.Items), len(sc.Bounds), len(sc.Glyphs)
			st.gMetrics, st.brushes, st.stops = len(sc.GlyphMetrics), len(sc.Brushes), len(sc.GradStops)
			st.curveShapes, st.curveSegs, st.curveBands, st.curveIndices = len(sc.CurveShapes), len(sc.CurveSegs), len(sc.CurveBands), len(sc.CurveIndices)
			st.curves = st.curveShapes + st.curveSegs + st.curveBands + st.curveIndices
		} else {
			st.epoch, st.storeVer, st.curveVer, st.metricVer, st.brushVer = 0, 0, 0, 0, 0
			st.curveResetEpoch, st.metricResetEpoch = 0, 0
		}
	}
	t.Pools.Commit(&st.Pools, sc)
}
