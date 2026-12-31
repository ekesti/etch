package ui

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/logging"
)

func TestCapWarnSurfacesDeduplicatedDevWarningWithCount(t *testing.T) {
	capwarn.Reset()
	logging.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() {
		logging.SetLogger(nil)
		capwarn.Reset()
	})

	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		Box(c).Size(Px(64), Px(64)).Bg(RGBA(0, 0, 0, 1))
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.Dev().SetDiagnostics(true)

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}
	if warns := v.Dev().Diagnostics().Warnings; len(warns) != 0 {
		t.Fatalf("expected 0 initial warnings, got %+v", warns)
	}

	// Simulate repeated cap overflows from encoder / GPU backends.
	capwarn.Add(capwarn.Transforms, 5)
	capwarn.Add(capwarn.GPUTextures, 3)

	snap := v.Dev().warningsSnapshot()
	if snap.Total != 2 || len(snap.Warnings) != 2 {
		t.Fatalf("warningsSnapshot = %+v, want 2 deduplicated warnings", snap)
	}
	byCode := map[string]uint64{}
	for _, w := range snap.Warnings {
		byCode[w.Code] = w.Count
	}
	if byCode["cap_transforms"] != 5 || byCode["gpu_texture_cap"] != 3 {
		t.Fatalf("warning counts = %+v, want cap_transforms=5 gpu_texture_cap=3", byCode)
	}

	// Additional hits update the existing warning count in place without duplicating entries.
	capwarn.Add(capwarn.Transforms, 7)
	snap = v.Dev().warningsSnapshot()
	if snap.Total != 2 || len(snap.Warnings) != 2 {
		t.Fatalf("warningsSnapshot after update = %+v, want still 2 deduplicated warnings", snap)
	}
	for _, w := range snap.Warnings {
		if w.Code == "cap_transforms" && w.Count != 12 {
			t.Fatalf("updated cap_transforms count = %d, want 12", w.Count)
		}
	}

	// ClearDiagnostics advances the baseline so prior overflows do not reappear.
	v.Dev().ClearDiagnostics()
	if warns := v.Dev().Diagnostics().Warnings; len(warns) != 0 {
		t.Fatalf("expected 0 warnings after ClearDiagnostics, got %+v", warns)
	}
	capwarn.Hit(capwarn.GPUCacheLayerSize)
	snap = v.Dev().warningsSnapshot()
	if len(snap.Warnings) != 1 || snap.Warnings[0].Code != "gpu_cache_layer_too_large" || snap.Warnings[0].Count != 1 {
		t.Fatalf("post-clear warning = %+v, want gpu_cache_layer_too_large count=1", snap.Warnings)
	}
}
