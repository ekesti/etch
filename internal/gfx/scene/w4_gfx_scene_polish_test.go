package scene

import "testing"

func TestGFX19ParamTableInternColorGeometricGrowth(t *testing.T) {
	pt := NewParamTable()
	const n = 512
	ids := make([]ParamID, n)
	for i := range n {
		c := [4]float32{float32(i) / n, 0.25, 0.5, 1}
		id, ok := pt.InternColor(c)
		if !ok || id == 0 {
			t.Fatalf("InternColor(%d) failed", i)
		}
		ids[i] = id
	}
	// Geometric growth guarantees len(p.interned) grows in powers-of-2 / doubled steps rather than n+1 every insert.
	if len(pt.interned) <= n {
		t.Fatalf("expected geometric growth len(interned) > %d, got %d", n, len(pt.interned))
	}
	// Verify refcounting and release still work accurately.
	c0 := [4]float32{0, 0.25, 0.5, 1}
	idDup, ok := pt.InternColor(c0)
	if !ok || idDup != ids[0] {
		t.Fatalf("duplicate InternColor = (%d, %v), want (%d, true)", idDup, ok, ids[0])
	}
	if !pt.ReleaseColor(ids[0]) || !pt.alive[ids[0]] {
		t.Fatal("first ReleaseColor should keep slot alive (refcount 2 -> 1)")
	}
	if !pt.ReleaseColor(ids[0]) || pt.alive[ids[0]] {
		t.Fatal("second ReleaseColor should free slot (refcount 1 -> 0)")
	}
}
