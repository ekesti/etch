package svgbridge_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gfx/svgbridge"
)

func buildGradientPaint(t *testing.T, stopCount int) svg.Paint {
	t.Helper()
	var sb strings.Builder
	sb.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><defs><linearGradient id="g">`)
	for i := range stopCount {
		pct := float64(i) * 100.0 / float64(max(stopCount-1, 1))
		r := (i * 255) / max(stopCount-1, 1)
		b := 255 - r
		fmt.Fprintf(&sb, `<stop offset="%.4f%%" stop-color="rgb(%d,0,%d)"/>`, pct, r, b)
	}
	sb.WriteString(`</linearGradient></defs><rect width="10" height="10" fill="url(#g)"/></svg>`)
	doc, err := svg.Parse([]byte(sb.String()))
	if err != nil {
		t.Fatalf("svg.Parse(%d stops) failed: %v", stopCount, err)
	}
	var got svg.Paint
	found := false
	doc.Emit(geom.RectF{W: 10, H: 10}, svg.DrawOptions{}, func(op *svg.Op) {
		if op.Kind == svg.OpFillPath && !found {
			got = op.Paint
			found = true
		}
	})
	if !found {
		t.Fatalf("expected gradient fill op for %d stops", stopCount)
	}
	return got
}

func TestPaintToBrushGPUCapsStopsAt255(t *testing.T) {
	for _, n := range []int{256, 300, 1200} {
		p := buildGradientPaint(t, n)
		if n <= 1024 && p.StopCount() != n {
			t.Fatalf("svg.Paint StopCount = %d, want %d", p.StopCount(), n)
		}
		if n > 1024 && p.StopCount() > 1024 {
			t.Fatalf("svg.Paint StopCount = %d, want capped <= 1024", p.StopCount())
		}

		var emitted []scene.GradientStopGPU
		brush, _, ok := svgbridge.PaintToBrushGPU(p, 7, 1.0, func(st scene.GradientStopGPU) {
			emitted = append(emitted, st)
		})
		if !ok {
			t.Fatalf("PaintToBrushGPU(%d stops) returned ok=false", n)
		}
		if len(emitted) != 255 {
			t.Fatalf("n=%d: emitted %d stops, want 255", n, len(emitted))
		}
		// Unpack uint8 stop count from BrushGPU.Flags (bits 24..31).
		packedCount := uint8(brush.Flags >> 24)
		if packedCount != 255 {
			t.Fatalf("n=%d: packed stop count = %d (wrapped!), want 255", n, packedCount)
		}
		packedStart := uint16((brush.Flags >> 8) & 0xFFFF)
		if packedStart != 7 {
			t.Fatalf("n=%d: packed stopStart = %d, want 7", n, packedStart)
		}
		// Endpoints must match first and last stops exactly.
		if math.Abs(float64(emitted[0].Offset-p.StopAt(0).Offset)) > 1e-5 || emitted[0].Color != p.StopAt(0).Color {
			t.Fatalf("n=%d: first emitted stop %+v != %+v", n, emitted[0], p.StopAt(0))
		}
		last := p.StopAt(p.StopCount() - 1)
		if math.Abs(float64(emitted[254].Offset-last.Offset)) > 1e-5 || emitted[254].Color != last.Color {
			t.Fatalf("n=%d: last emitted stop %+v != %+v", n, emitted[254], last)
		}
		if brush.Color0 != p.StopAt(0).Color || brush.Color1 != last.Color {
			t.Fatalf("n=%d: Color0/Color1 mismatch", n)
		}
	}

	// Verify 0 heap allocations during downsampled PaintToBrushGPU emission.
	p300 := buildGradientPaint(t, 300)
	noopEmit := func(scene.GradientStopGPU) {}
	allocs := testing.AllocsPerRun(50, func() {
		_, _, _ = svgbridge.PaintToBrushGPU(p300, 0, 1.0, noopEmit)
	})
	if allocs != 0 {
		t.Fatalf("PaintToBrushGPU(300 stops) allocs = %.1f, want 0", allocs)
	}
}
