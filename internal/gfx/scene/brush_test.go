package scene_test

import (
	"math"
	"testing"

	"ekesti.dev/etch/internal/gfx/scene"
)

func TestOklabPremulLerpPreservesWideGamutDisplayP3(t *testing.T) {
	t.Parallel()
	// Display-P3 pure red in extended sRGB has R > 1 and G, B < 0.
	p3Red := [4]float32{1.0931, -0.2268, -0.1501, 1}
	got := scene.OklabPremulLerp(p3Red, p3Red, 0.5)
	for i := range 4 {
		if math.IsNaN(float64(got[i])) || math.Abs(float64(got[i]-p3Red[i])) > 1e-3 {
			t.Fatalf("OklabPremulLerp wide-gamut roundtrip ch %d = %v, want ~%v", i, got[i], p3Red[i])
		}
	}
	// Midpoint between Display-P3 red and white must retain R > 1 or smooth extended-sRGB gamut without NaN/clipping.
	mid := scene.OklabPremulLerp(p3Red, [4]float32{1, 1, 1, 1}, 0.1)
	if !(mid[0] > 1.0) {
		t.Fatalf("expected wide-gamut R > 1 to pass through unclipped, got %+v", mid)
	}
}

func TestBrushTableSetMultiStopNoOpSkipsDirty(t *testing.T) {
	t.Parallel()
	bt := scene.NewBrushTable()
	stops := []scene.GradientStopGPU{
		{Offset: 0, Color: [4]float32{1, 0, 0, 1}},
		{Offset: 0.5, Color: [4]float32{0, 1, 0, 1}},
		{Offset: 1, Color: [4]float32{0, 0, 1, 1}},
	}
	id, ok := bt.AllocMultiStopLinear(0, 0, 100, 0, scene.BrushSpreadClamp, stops)
	if !ok || id == 0 {
		t.Fatal("AllocMultiStopLinear failed")
	}
	_ = bt.DrainDirtyRanges()
	_ = bt.DrainStopsDirty()
	ver := bt.Version()

	// Repeating exact same descriptor + stops must not bump Version or mark dirty.
	b := scene.BrushGPU{
		Kind:  scene.BrushLinearGradient,
		Flags: scene.BrushSpreadClamp,
		P0:    [2]float32{0, 0},
		P1:    [2]float32{100, 0},
		Stops: [2]float32{0, 1},
	}
	if !bt.SetMultiStop(id, b, stops) {
		t.Fatal("SetMultiStop failed")
	}
	if bt.Version() != ver || bt.HasDirty() || bt.DrainStopsDirty() {
		t.Fatalf("expected no-op SetMultiStop to skip dirtying: ver=%d->%d hasDirty=%v", ver, bt.Version(), bt.HasDirty())
	}

	// Mutating a middle stop color must bump Version and mark stops dirty.
	stops2 := append([]scene.GradientStopGPU(nil), stops...)
	stops2[1].Color = [4]float32{1, 1, 0, 1}
	if !bt.SetMultiStop(id, b, stops2) {
		t.Fatal("SetMultiStop failed on update")
	}
	if bt.Version() == ver || !bt.HasDirty() || !bt.DrainStopsDirty() {
		t.Fatal("expected stop edit to mark BrushTable and Stops dirty")
	}
}

func TestBrushTableCompactStopsOrderAndOverflowPreservation(t *testing.T) {
	t.Parallel()
	bt := scene.NewBrushTable()

	mkStops := func(tag float32, n int) []scene.GradientStopGPU {
		out := make([]scene.GradientStopGPU, n)
		for i := range n {
			out[i] = scene.GradientStopGPU{
				Offset: float32(i) / float32(max(n-1, 1)),
				Color:  [4]float32{tag, float32(i) / 255.0, 0.5, 1},
			}
		}
		return out
	}

	// 1. Out-of-order stop offsets: allocate id1 (2 stops @0), id2 (40 stops @2),
	// then grow id1 to 50 stops (moves id1 AFTER id2 at offset 42), then create
	// dead space and trigger compactStops() -> id1 (smaller BrushID) has a HIGHER
	// offset than id2! compactStops MUST sort by offset ascending so id1 does not
	// overwrite id2 during compaction (GFX-04).
	id1, ok := bt.AllocMultiStopLinear(0, 0, 100, 0, scene.BrushSpreadClamp, mkStops(0.11, 2))
	if !ok {
		t.Fatal("Alloc id1 failed")
	}
	id2, ok := bt.AllocMultiStopLinear(0, 0, 100, 0, scene.BrushSpreadClamp, mkStops(0.22, 40))
	if !ok {
		t.Fatal("Alloc id2 failed")
	}
	idTmp, ok := bt.AllocMultiStopLinear(0, 0, 100, 0, scene.BrushSpreadClamp, mkStops(0.33, 120))
	if !ok {
		t.Fatal("Alloc idTmp failed")
	}
	bBase := scene.BrushGPU{Kind: scene.BrushLinearGradient, Flags: scene.BrushSpreadClamp, P1: [2]float32{100, 0}, Stops: [2]float32{0, 1}}
	// Grow id1 so it relocates to the end (offset 162 > id2's offset 2).
	if !bt.SetMultiStop(id1, bBase, mkStops(0.77, 50)) {
		t.Fatal("grow id1 failed")
	}
	// Free idTmp (120 dead stops > half of 212) and grow another brush to trigger compactStops.
	bt.Free(idTmp)
	id3, ok := bt.AllocMultiStopLinear(0, 0, 100, 0, scene.BrushSpreadClamp, mkStops(0.99, 10))
	if !ok {
		t.Fatal("Alloc id3 failed")
	}
	// Verify every live brush's compacted stop ramp is intact.
	stops := bt.Stops()
	entries := bt.Entries()
	checkBrush := func(id scene.BrushID, wantTag float32, wantCount int) {
		t.Helper()
		fl := entries[id].Flags
		off := int((fl >> 8) & 0xFFFF)
		cnt := int((fl >> 24) & 0xFF)
		if cnt != wantCount || off+cnt > len(stops) {
			t.Fatalf("brush %d bad span off=%d cnt=%d (want %d, len=%d)", id, off, cnt, wantCount, len(stops))
		}
		for i := range cnt {
			if stops[off+i].Color[0] != wantTag || stops[off+i].Color[1] != float32(i)/255.0 {
				t.Fatalf("brush %d stop[%d] corrupted: got %+v, want tag=%v idx=%d", id, i, stops[off+i], wantTag, i)
			}
		}
	}
	checkBrush(id1, 0.77, 50)
	checkBrush(id2, 0.22, 40)
	checkBrush(id3, 0.99, 10)

	// 2. Overflowing SetMultiStop (> 65535 live stops) MUST fail cleanly without
	// destroying id1's existing stop span.
	bt2 := scene.NewBrushTable()
	keepID, ok := bt2.AllocMultiStopLinear(0, 0, 10, 0, scene.BrushSpreadClamp, mkStops(0.42, 5))
	if !ok {
		t.Fatal("Alloc keepID failed")
	}
	// Fill 65520 stops across 257 brushes of 255 stops (256*255 = 65280) + 1 brush of 240 = 65520 (+ 5 in keepID = 65525).
	big := mkStops(0.5, 255)
	for range 256 {
		if _, ok := bt2.AllocMultiStopLinear(0, 0, 10, 0, scene.BrushSpreadClamp, big); !ok {
			t.Fatal("filler Alloc failed")
		}
	}
	if _, ok := bt2.AllocMultiStopLinear(0, 0, 10, 0, scene.BrushSpreadClamp, mkStops(0.5, 240)); !ok {
		t.Fatal("filler2 Alloc failed")
	}
	// Now liveOther = 65520; growing keepID from 5 to 20 needs 65540 > 65535 -> must fail AND keep keepID's 5 stops intact!
	if bt2.SetMultiStop(keepID, bBase, mkStops(0.88, 20)) {
		t.Fatal("expected SetMultiStop overflow > 65535 to return false")
	}
	fl := bt2.Entries()[keepID].Flags
	off, cnt := int((fl>>8)&0xFFFF), int((fl>>24)&0xFF)
	if cnt != 5 || bt2.Stops()[off].Color[0] != 0.42 {
		t.Fatalf("failed overflow SetMultiStop corrupted keepID span: off=%d cnt=%d first=%+v", off, cnt, bt2.Stops()[off])
	}
}
