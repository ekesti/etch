package scene

import (
	"math"
	"testing"
)

func TestCurveBuilderPrimitives(t *testing.T) {
	t.Parallel()
	var b CurveBuilder
	b.Reset(false)
	b.MoveTo(0, 0)
	b.LineTo(10, 0)
	b.LineTo(10, 0) // duplicate point ignored
	b.QuadTo(15, 5, 10, 10)
	b.Close()
	if len(b.segs) != 3 {
		t.Fatalf("expected 3 segs (line, quad, close), got %d", len(b.segs))
	}
	// LineTo encodes midpoint control point.
	if b.segs[0].P1 != [2]float32{5, 0} {
		t.Fatalf("LineTo midpoint P1 = %v, want [5 0]", b.segs[0].P1)
	}
	// Close draws back to (0,0).
	if b.segs[2].P2 != [2]float32{0, 0} {
		t.Fatalf("Close P2 = %v, want [0 0]", b.segs[2].P2)
	}

	// CubicTo small third-derivative -> 2 quads; large -> 4 quads, C1-continuous join.
	b.Reset(false)
	b.MoveTo(0, 0)
	b.CubicTo(0.2, 0.2, 0.8, 0.2, 1, 0)
	if len(b.segs) != 2 {
		t.Fatalf("small CubicTo expected 2 quads, got %d", len(b.segs))
	}
	if b.segs[0].P2 != b.segs[1].P0 {
		t.Fatalf("CubicTo join mismatch: %v != %v", b.segs[0].P2, b.segs[1].P0)
	}

	b.Reset(false)
	b.MoveTo(0, 0)
	b.CubicTo(0, 20, 40, -20, 40, 0)
	if len(b.segs) != 4 {
		t.Fatalf("large CubicTo expected 4 quads, got %d", len(b.segs))
	}
}

func TestCurveTableBandsLengyelSortAndEps(t *testing.T) {
	t.Parallel()
	tbl := NewCurveTable()

	// Build a 36-segment polygon (nBands = min(max(36/2, 4), 16) = 16 H & 16 V bands).
	id, bbox, ok := tbl.Intern(101, true, func(b *CurveBuilder) {
		const n = 36
		for i := range n {
			ang := 2 * math.Pi * float64(i) / n
			x := float32(50 + 50*math.Cos(ang))
			y := float32(50 + 50*math.Sin(ang))
			if i == 0 {
				b.MoveTo(x, y)
			} else {
				b.LineTo(x, y)
			}
		}
	})
	if !ok || id == 0 {
		t.Fatalf("Intern failed: id=%d ok=%v", id, ok)
	}
	sh := tbl.Shapes()[id]
	if sh.HBandCount() != 16 || sh.VBandCount() != 16 || sh.SegCount() != 36 {
		t.Fatalf("counts = H:%d V:%d Segs:%d, want 16/16/36", sh.HBandCount(), sh.VBandCount(), sh.SegCount())
	}
	if bbox[0] > 0.1 || bbox[1] > 0.1 || bbox[2] < 99.9 || bbox[3] < 99.9 {
		t.Fatalf("unexpected circle bbox: %v", bbox)
	}

	bands := tbl.Bands()
	indices := tbl.Indices()
	segs := tbl.Segs()

	// H-bands sorted descending by max(P0.x, P1.x, P2.x)
	for b := range int(sh.HBandCount()) {
		band := bands[int(sh.HBandStart)+b]
		prevMax := float32(math.Inf(1))
		for k := range int(band.Count) {
			s := segs[indices[int(band.Start)+k]]
			curMax := max(s.P0[0], max(s.P1[0], s.P2[0]))
			if curMax > prevMax {
				t.Fatalf("HBand[%d] not descending max-X at k=%d: %v > %v", b, k, curMax, prevMax)
			}
			prevMax = curMax
		}
	}

	// V-bands sorted descending by max(P0.y, P1.y, P2.y)
	for b := range int(sh.VBandCount()) {
		band := bands[int(sh.VBandStart)+b]
		prevMax := float32(math.Inf(1))
		for k := range int(band.Count) {
			s := segs[indices[int(band.Start)+k]]
			curMax := max(s.P0[1], max(s.P1[1], s.P2[1]))
			if curMax > prevMax {
				t.Fatalf("VBand[%d] not descending max-Y at k=%d: %v > %v", b, k, curMax, prevMax)
			}
			prevMax = curMax
		}
	}

	// Verify SlugBandBBoxEps = 1e-3 padding captures boundary segment within 0.5*eps across bands,
	// while axis-aligned segments parallel to the ray direction are pruned from that band set.
	idEps, _, okEps := tbl.Intern(202, false, func(b *CurveBuilder) {
		// Unit bbox [0, 1] x [0, 1] -> 4 bands with step = 0.25, pad = max(0.25*1e-3, 1e-3) = 1e-3.
		b.MoveTo(0, 0)
		b.LineTo(0, 0.24)
		b.MoveTo(0.5, 0.25+0.5*SlugBandBBoxEps) // just outside band 0 top, inside band 0 + eps
		b.LineTo(0.5, 0.5)
		b.MoveTo(1, 0.5)
		b.LineTo(1, 1)
		// Purely horizontal segment inside band 0: never intersects horizontal winding rays.
		b.MoveTo(0, 0.1)
		b.LineTo(1, 0.1)
	})
	if !okEps {
		t.Fatal("Intern unit eps shape failed")
	}
	shEps := tbl.Shapes()[idEps]
	band0 := tbl.Bands()[shEps.HBandStart]
	if band0.Count != 2 {
		t.Fatalf("expected SlugBandBBoxEps padding to include 2 non-horizontal segments in HBand[0] (pruning horizontal), got count=%d", band0.Count)
	}
}

func TestCurveTableDeduplicationAndClear(t *testing.T) {
	t.Parallel()
	tbl := NewCurveTable()
	buildRect := func(b *CurveBuilder) {
		b.MoveTo(0, 0)
		b.LineTo(20, 0)
		b.LineTo(20, 10)
		b.LineTo(0, 10)
	}

	id1, bbox1, ok1 := tbl.Intern(1, true, buildRect)
	id2, bbox2, ok2 := tbl.Intern(2, true, buildRect) // different callerKey, identical geometry
	id3, _, ok3 := tbl.Intern(0, true, buildRect)     // callerKey=0, still deduped by geometry hash
	if !ok1 || !ok2 || !ok3 || id1 != id2 || id1 != id3 || bbox1 != bbox2 {
		t.Fatalf("deduplication failed: (%d,%v) (%d,%v) (%d,%v)", id1, ok1, id2, ok2, id3, ok3)
	}
	if len(tbl.Shapes()) != 2 { // slot 0 sentinel + 1 unique shape
		t.Fatalf("len(Shapes) = %d, want 2", len(tbl.Shapes()))
	}
	if gotID, gotBox, found := tbl.Lookup(2, true); !found || gotID != id1 || gotBox != bbox1 {
		t.Fatalf("Lookup failed: id=%d box=%v found=%v", gotID, gotBox, found)
	}

	epochBefore := tbl.CompactEpoch()
	verBefore := tbl.Version()
	_ = tbl.DrainDirty()
	tbl.Clear()

	if tbl.HasCurves() || tbl.Shapes() != nil || tbl.Segs() != nil || tbl.Bands() != nil || tbl.Indices() != nil {
		t.Fatal("Clear did not reset CurveTable slices")
	}
	if tbl.CompactEpoch() != epochBefore+1 || tbl.Version() != verBefore+1 || !tbl.DrainDirty() {
		t.Fatal("Clear did not advance epoch/version/dirty")
	}
	if _, _, found := tbl.Lookup(1, true); found {
		t.Fatal("Lookup unexpectedly succeeded after Clear")
	}
	// Re-interning after Clear works cleanly.
	idAfter, _, okAfter := tbl.Intern(1, true, buildRect)
	if !okAfter || idAfter != 1 {
		t.Fatalf("re-intern after Clear = (%d, %v), want (1, true)", idAfter, okAfter)
	}
}
