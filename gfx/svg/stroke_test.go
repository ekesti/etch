package svg_test

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/svg"
)

func TestNeedsStrokeExpansion(t *testing.T) {
	t.Parallel()
	round := svg.StrokeStyle{Width: 2, Cap: svg.CapRound, Join: svg.JoinRound}
	if svg.NeedsStrokeExpansion(round) {
		t.Fatal("solid round+round stroke should not require expansion")
	}
	butt := round
	butt.Cap = svg.CapButt
	if !svg.NeedsStrokeExpansion(butt) {
		t.Fatal("CapButt should require stroke expansion")
	}
	miter := round
	miter.Join = svg.JoinMiter
	if !svg.NeedsStrokeExpansion(miter) {
		t.Fatal("JoinMiter should require stroke expansion")
	}
	dashed := round
	dashed.DashArray = []float32{4, 2}
	if !svg.NeedsStrokeExpansion(dashed) {
		t.Fatal("dashed stroke should require stroke expansion")
	}
}

func TestExpandStrokeCapsJoinsAndDashes(t *testing.T) {
	t.Parallel()
	line := svg.LinePath(10, 10, 30, 10)

	butt := svg.ExpandStroke(line, svg.StrokeStyle{Width: 4, Cap: svg.CapButt, Join: svg.JoinMiter})
	bb := svg.PathBounds(butt)
	if math.Abs(bb.X-10) > 1e-4 || math.Abs(bb.W-20) > 1e-4 || math.Abs(bb.Y-8) > 1e-4 || math.Abs(bb.H-4) > 1e-4 {
		t.Fatalf("unexpected CapButt bounds: %+v", bb)
	}

	sq := svg.ExpandStroke(line, svg.StrokeStyle{Width: 4, Cap: svg.CapSquare, Join: svg.JoinMiter})
	sb := svg.PathBounds(sq)
	if math.Abs(sb.X-8) > 1e-4 || math.Abs(sb.W-24) > 1e-4 {
		t.Fatalf("unexpected CapSquare bounds: %+v", sb)
	}

	corner := svg.MustParsePath("M 0 10 L 20 10 L 20 30")
	miter := svg.ExpandStroke(corner, svg.StrokeStyle{Width: 4, MiterLimit: 4, Cap: svg.CapButt, Join: svg.JoinMiter})
	mb := svg.PathBounds(miter)
	if mb.X > 1e-4 || mb.X+mb.W < 21.9 || mb.Y > 8.1 || mb.Y+mb.H < 29.9 {
		t.Fatalf("unexpected Miter corner bounds: %+v", mb)
	}

	hairpin := svg.MustParsePath("M 0 0 L 20 5 L 0 6")
	bevelFall := svg.ExpandStroke(hairpin, svg.StrokeStyle{Width: 4, MiterLimit: 1.5, Cap: svg.CapButt, Join: svg.JoinMiter})
	hb := svg.PathBounds(bevelFall)
	if hb.W > 26 {
		t.Fatalf("expected bevel fallback to clip miter spike, got bounds %+v", hb)
	}

	dashLine := svg.LinePath(0, 10, 24, 10)
	dashed := svg.ExpandStroke(dashLine, svg.StrokeStyle{
		Width:     2,
		Cap:       svg.CapButt,
		DashArray: []float32{4, 4},
	})
	closes := 0
	for _, c := range dashed {
		if c.Op == svg.PathClose {
			closes++
		}
	}
	if closes != 3 {
		t.Fatalf("expected 3 dash subpaths, got %d closes (%d cmds)", closes, len(dashed))
	}

	oddDash := svg.ExpandStroke(dashLine, svg.StrokeStyle{
		Width:      2,
		Cap:        svg.CapButt,
		DashArray:  []float32{4, 2, 2},
		DashOffset: -3,
	})
	if len(oddDash) == 0 {
		t.Fatal("expected non-empty odd dashed stroke")
	}

	dot := svg.MustParsePath("M 10 10 Z")
	dotSq := svg.ExpandStroke(dot, svg.StrokeStyle{Width: 4, Cap: svg.CapSquare})
	db := svg.PathBounds(dotSq)
	if math.Abs(db.W-4) > 1e-4 || math.Abs(db.H-4) > 1e-4 {
		t.Fatalf("expected 4x4 square cap for degenerate closed subpath, got %+v", db)
	}
	if got := svg.ExpandStroke(dot, svg.StrokeStyle{Width: 4, Cap: svg.CapButt}); got != nil {
		t.Fatalf("expected nil for degenerate CapButt subpath, got %d cmds", len(got))
	}

	// Smooth curved circle should expand into two compact continuous offset loops
	// (outer + inner) instead of per-segment quads + per-vertex pie-wedge joins.
	circle := svg.CirclePath(12, 12, 8)
	expCircle := svg.ExpandStroke(circle, svg.StrokeStyle{Width: 2, Cap: svg.CapRound, Join: svg.JoinRound})
	if len(expCircle) == 0 || len(expCircle) > 80 {
		t.Fatalf("expected compact continuous circle expansion (<=80 cmds), got %d cmds", len(expCircle))
	}
	cb := svg.PathBounds(expCircle)
	if math.Abs(cb.X-3) > 0.25 || math.Abs(cb.W-18) > 0.5 || math.Abs(cb.Y-3) > 0.25 || math.Abs(cb.H-18) > 0.5 {
		t.Fatalf("unexpected expanded circle bounds: %+v", cb)
	}
}
