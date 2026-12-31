package scene

import (
	"io"
	"log/slog"
	"math"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/logging"
)

func TestCurveTableOverflowEmitsRateLimitedCapWarn(t *testing.T) {
	capwarn.Reset()
	logging.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() {
		logging.SetLogger(nil)
		capwarn.Reset()
	})

	// 1. Per-shape segment limit (> 65,535 segments).
	ct := NewCurveTable()
	for range 5 {
		if id, _, ok := ct.Intern(0, false, func(b *CurveBuilder) {
			b.MoveTo(0, 0)
			for i := 1; i <= math.MaxUint16+2; i++ {
				b.LineTo(float32(i), float32(i&1))
			}
		}); ok || id != 0 {
			t.Fatalf("expected segment-cap failure, got id=%d ok=%v", id, ok)
		}
	}
	if got := capwarn.Count(capwarn.CurveSegs); got != 5 {
		t.Fatalf("CurveSegs count = %d, want 5", got)
	}
	if got := capwarn.LogCount(capwarn.CurveSegs); got != 1 {
		t.Fatalf("CurveSegs log count = %d, want 1 (rate-limited)", got)
	}

	// 2. Shape table limit (65,535 shapes).
	ct.shapes = make([]CurveShapeGPU, math.MaxUint16)
	ct.shapeGeom = make([]curveKey, math.MaxUint16)
	for i := range 4 {
		x := float32(i + 1)
		if id, _, ok := ct.Intern(0, true, func(b *CurveBuilder) {
			b.MoveTo(0, 0)
			b.LineTo(x, 0)
			b.LineTo(x, 1)
			b.Close()
		}); ok || id != 0 {
			t.Fatalf("expected shape-cap failure, got id=%d ok=%v", id, ok)
		}
	}
	if got := capwarn.Count(capwarn.CurveShapes); got != 4 {
		t.Fatalf("CurveShapes count = %d, want 4", got)
	}
	if got := capwarn.LogCount(capwarn.CurveShapes); got != 1 {
		t.Fatalf("CurveShapes log count = %d, want 1 (rate-limited)", got)
	}
}

func TestBrushTableOverflowEmitsRateLimitedCapWarn(t *testing.T) {
	capwarn.Reset()
	logging.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() {
		logging.SetLogger(nil)
		capwarn.Reset()
	})

	bt := NewBrushTable()
	bt.entries = make([]BrushGPU, math.MaxUint16)
	bt.stopSpans = make([]stopSpan, math.MaxUint16)
	bt.alive = make([]bool, math.MaxUint16)
	bt.dirtyFlags = make([]bool, math.MaxUint16)
	for range 3 {
		if id, ok := bt.Alloc(BrushGPU{Kind: BrushSolid}); ok || id != 0 {
			t.Fatalf("expected BrushTable.Alloc cap failure, got id=%d ok=%v", id, ok)
		}
	}
	if got := capwarn.Count(capwarn.Brushes); got != 3 {
		t.Fatalf("Brushes count = %d, want 3", got)
	}
	if got := capwarn.LogCount(capwarn.Brushes); got != 1 {
		t.Fatalf("Brushes log count = %d, want 1 (rate-limited)", got)
	}
}

func TestCPUDrawListClamps20BitDrawItemCapWithWarning(t *testing.T) {
	capwarn.Reset()
	logging.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() {
		logging.SetLogger(nil)
		capwarn.Reset()
	})

	// Build a scene with 5 items past MaxDrawItemIndex (1<<20), and a single span
	// starting right near the boundary so the test is fast and deterministic.
	const overflow = 5
	n := int(MaxDrawItemIndex) + 1 + overflow
	sc := &GPUScene{
		Scale:      1,
		Transforms: []TransformGPU{TransformGPUFrom2D(IdentityTransform(), 1, false)},
		Items:      make([]Item, n),
		Bounds:     make([]CullBounds, n),
		Spans: []SpanDesc{
			{FirstItem: MaxDrawItemIndex - 2, ItemCount: 3 + overflow},
		},
	}
	for i := MaxDrawItemIndex - 2; i < uint32(n); i++ {
		sc.Items[i] = Item{
			Geom:    [4]float32{0, 0, 10, 10},
			Color0:  [4]float32{1, 1, 1, 1},
			Kind:    PackItemKind(KindRect, 0, 0),
			ClipIdx: ClipNone,
		}
		sc.Bounds[i] = CullBounds{LX0: 0, LY0: 0, LX1: 10, LY1: 10, PSOBucket: BucketUnified}
	}

	var b CPUDrawListBuilder
	var dl CPUDrawList
	vp := geom.RectF{W: 100, H: 100}
	b.Build(sc, nil, vp, &dl)
	b.Build(sc, nil, vp, &dl)

	// Only indices [MaxDrawItemIndex-2, MaxDrawItemIndex] (3 items) may be emitted;
	// none may corrupt the upper 12 bits of DrawIndices.
	if len(dl.DrawIndices) != 3 {
		t.Fatalf("DrawIndices len = %d, want 3", len(dl.DrawIndices))
	}
	for idx, raw := range dl.DrawIndices {
		want := (MaxDrawItemIndex - 2) + uint32(idx)
		if raw != want {
			t.Fatalf("DrawIndices[%d] = 0x%x, want 0x%x", idx, raw, want)
		}
	}
	if got := capwarn.Count(capwarn.DrawItems); got != 2*overflow {
		t.Fatalf("DrawItems capwarn count = %d, want %d", got, 2*overflow)
	}
	if got := capwarn.LogCount(capwarn.DrawItems); got != 1 {
		t.Fatalf("DrawItems log count = %d, want 1 (rate-limited)", got)
	}
}
