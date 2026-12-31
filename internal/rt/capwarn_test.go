package rt

import (
	"io"
	"log/slog"
	"math"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
)

func TestEncoderUint16CapsEmitRateLimitedWarnings(t *testing.T) {
	capwarn.Reset()
	logging.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() {
		logging.SetLogger(nil)
		capwarn.Reset()
	})

	store := &SceneStore{}
	txn := store.BeginTxn(nil)
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 100, 100, 1
	enc := NewEncoder()
	enc.BeginScene(txn, true)
	defer enc.EndScene()

	// 1. Transform cap (65,536 total transforms: indices 0..65535).
	txn.Transforms = make([]scene.TransformGPU, math.MaxUint16+1)
	txn.TransformNodes = make([]TransformNode, math.MaxUint16+1)
	for range 4 {
		enc.PushLocalTransform2D(geom.Translate(1, 2), false)
		enc.PopTransform()
	}
	if got := capwarn.Count(capwarn.Transforms); got != 4 {
		t.Fatalf("Transforms capwarn count = %d, want 4", got)
	}
	if got := capwarn.LogCount(capwarn.Transforms); got != 1 {
		t.Fatalf("Transforms log count = %d, want 1", got)
	}

	// 2. Param cap (1-based uint16).
	enc.seg.ParamStart = 1
	enc.seg.Params = make([]scene.ParamEntry, math.MaxUint16)
	for range 3 {
		if pid := enc.AllocParam(scene.ParamEntry{}); pid != 0 {
			t.Fatalf("AllocParam past cap returned %d, want 0", pid)
		}
	}
	if got := capwarn.Count(capwarn.Params); got != 3 || capwarn.LogCount(capwarn.Params) != 1 {
		t.Fatalf("Params capwarn = (count=%d, logs=%d), want (3, 1)", capwarn.Count(capwarn.Params), capwarn.LogCount(capwarn.Params))
	}

	// 3. Brush cap (1-based uint16).
	enc.seg.BrushStart = 1
	enc.seg.Brushes = make([]scene.BrushGPU, math.MaxUint16)
	for range 3 {
		if bid := enc.AppendBrush(scene.BrushGPU{Kind: scene.BrushSolid}); bid != 0 {
			t.Fatalf("AppendBrush past cap returned %d, want 0", bid)
		}
	}
	if got := capwarn.Count(capwarn.Brushes); got != 3 || capwarn.LogCount(capwarn.Brushes) != 1 {
		t.Fatalf("Brushes capwarn = (count=%d, logs=%d), want (3, 1)", capwarn.Count(capwarn.Brushes), capwarn.LogCount(capwarn.Brushes))
	}

	// 4. Custom binding cap (1-based uint16).
	enc.seg.CustomBindStart = 1
	enc.seg.CustomBindings = make([]scene.CustomTexBinding, math.MaxUint16)
	for range 2 {
		if cid := enc.AllocCustomBinding(scene.CustomTexBinding{}); cid != 0 {
			t.Fatalf("AllocCustomBinding past cap returned %d, want 0", cid)
		}
	}
	if got := capwarn.Count(capwarn.CustomBindings); got != 2 || capwarn.LogCount(capwarn.CustomBindings) != 1 {
		t.Fatalf("CustomBindings capwarn = (count=%d, logs=%d), want (2, 1)", capwarn.Count(capwarn.CustomBindings), capwarn.LogCount(capwarn.CustomBindings))
	}

	// 5. GlyphMetrics cap (uint16).
	enc.seg.GlyphMetrics = make([]scene.GlyphMetric, math.MaxUint16)
	for i := range 2 {
		if mid := enc.ResolveGlyphMetric(scene.GlyphMetric{W: float32(i + 1)}); mid != math.MaxUint16 {
			t.Fatalf("ResolveGlyphMetric past cap returned %d, want MaxUint16", mid)
		}
	}
	if got := capwarn.Count(capwarn.GlyphMetrics); got != 2 || capwarn.LogCount(capwarn.GlyphMetrics) != 1 {
		t.Fatalf("GlyphMetrics capwarn = (count=%d, logs=%d), want (2, 1)", capwarn.Count(capwarn.GlyphMetrics), capwarn.LogCount(capwarn.GlyphMetrics))
	}
}
