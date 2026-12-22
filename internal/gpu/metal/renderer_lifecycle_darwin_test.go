//go:build darwin

package metal

import "testing"

// TestRendererDestroyReleasesResidencySetAndIsIdempotent verifies that creating
// and destroying many Metal renderers in one process releases each renderer's
// MTLResidencySet from the shared MTLCommandQueue (exceeding Metal's per-queue
// residency-set cap if leaked) and that repeated Destroy calls are safe.
func TestRendererDestroyReleasesResidencySetAndIsIdempotent(t *testing.T) {
	if _, err := SharedDevice(); err != nil {
		t.Skipf("metal device unavailable: %v", err)
	}
	const cycles = 120
	for i := range cycles {
		r, err := NewOffscreenRenderer(64, 64, 1)
		if err != nil {
			t.Fatalf("cycle %d: NewOffscreenRenderer: %v", i, err)
		}
		r.Destroy()
		r.Destroy()
	}
}
