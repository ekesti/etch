package svg_test

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
)

func assertBalancedOps(t *testing.T, ops []svg.Op) {
	t.Helper()
	xf, clip, op := 0, 0, 0
	for i, o := range ops {
		switch o.Kind {
		case svg.OpPushTransform:
			xf++
		case svg.OpPopTransform:
			xf--
		case svg.OpPushClip:
			clip++
		case svg.OpPopClip:
			clip--
		case svg.OpPushOpacity:
			op++
		case svg.OpPopOpacity:
			op--
		}
		if xf < 0 || clip < 0 || op < 0 {
			t.Fatalf("negative stack depth at op %d (%+v): xf=%d clip=%d op=%d", i, o, xf, clip, op)
		}
	}
	if xf != 0 || clip != 0 || op != 0 {
		t.Fatalf("unbalanced emit ops: xf=%d clip=%d op=%d (total ops=%d)", xf, clip, op, len(ops))
	}
}

func TestSVGApplyDashingTinyAndExtremeNoHang(t *testing.T) {
	t.Parallel()

	// GFX-05: tiny dash <= 1e-9 must never hang or OOM.
	tinySVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
		<line x1="0" y1="50" x2="100" y2="50" fill="none" stroke="black" stroke-width="2" stroke-dasharray="1e-12"/>
	</svg>`)
	done := make(chan struct{})
	go func() {
		defer close(done)
		doc, err := svg.Parse(tinySVG)
		if err != nil {
			panic(err)
		}
		if doc.PathCount() != 1 {
			panic(fmt.Sprintf("expected 1 path op, got %d", doc.PathCount()))
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("svg.Parse hung on stroke-dasharray=\"1e-12\"")
	}

	line := svg.LinePath(0, 0, 100, 0)
	if svg.NeedsStrokeExpansion(svg.StrokeStyle{Width: 2, Cap: svg.CapRound, Join: svg.JoinRound, DashArray: []float32{1e-12}}) {
		t.Fatal("NeedsStrokeExpansion must treat dash=1e-12 as solid")
	}
	if cmds := svg.ExpandStroke(line, svg.StrokeStyle{Width: 2, Cap: svg.CapButt, DashArray: []float32{1e-12}}); len(cmds) == 0 {
		t.Fatal("ExpandStroke with dash=1e-12 should fall back to solid stroke")
	}

	// Many tiny entries whose sum > 1e-4 yet max(dash) <= 1e-9 must also not spin.
	manyTiny := make([]float32, 500)
	for i := range manyTiny {
		manyTiny[i] = 1e-10
	}
	if cmds := svg.ExpandStroke(line, svg.StrokeStyle{Width: 2, Cap: svg.CapButt, DashArray: manyTiny}); len(cmds) == 0 {
		t.Fatal("ExpandStroke with 500x 1e-10 dashes should fall back to solid stroke")
	}

	// Extreme segLen / period ratio falls back to solid stroke instead of OOM.
	hugeLine := svg.LinePath(0, 0, 100000, 0)
	if cmds := svg.ExpandStroke(hugeLine, svg.StrokeStyle{Width: 2, Cap: svg.CapButt, DashArray: []float32{1e-3, 1e-3}}); len(cmds) == 0 || len(cmds) > 1000 {
		t.Fatalf("expected solid fallback for extreme segLen/period, got %d cmds", len(cmds))
	}

	// Valid dotted stroke "0 4" with CapRound remains intact.
	dotted := svg.ExpandStroke(svg.LinePath(0, 10, 20, 10), svg.StrokeStyle{
		Width:     2,
		Cap:       svg.CapRound,
		DashArray: []float32{0, 4},
	})
	if len(dotted) < 10 {
		t.Fatalf("expected dotted stroke \"0 4\" to expand dots, got %d cmds", len(dotted))
	}
}

func TestSVGCyclicMarkerAndUseVarDoSBalancedOps(t *testing.T) {
	t.Parallel()

	// 1. Direct & mutual cyclic <marker> + <marker>-via-<use> recursion (GFX-06).
	cyclicMarkerSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 40">
		<defs>
			<marker id="m1" markerWidth="6" markerHeight="6" refX="3" refY="3">
				<path d="M0 0 L6 3 L0 6 Z" fill="red" stroke="black" stroke-width="1" marker-start="url(#m1)" marker-end="url(#m2)"/>
			</marker>
			<marker id="m2" markerWidth="6" markerHeight="6" refX="3" refY="3">
				<use href="#lineWithM1"/>
			</marker>
			<line id="lineWithM1" x1="0" y1="0" x2="5" y2="5" stroke="blue" marker-end="url(#m1)"/>
		</defs>
		<path d="M5 20 L35 20" stroke="black" stroke-width="2" marker-start="url(#m1)" marker-end="url(#m2)"/>
	</svg>`)
	doc, err := svg.Parse(cyclicMarkerSVG)
	if err != nil {
		t.Fatalf("cyclic marker Parse failed: %v", err)
	}
	if !slices.Contains(doc.Unsupported(), "marker-cycle") {
		t.Fatalf("expected marker-cycle reported, got %v", doc.Unsupported())
	}
	assertBalancedOps(t, collectOps(doc, geom.RectF{W: 40, H: 40}, svg.DrawOptions{}))

	// 2. Exponential <use> bomb (both shape-emitting and empty-<g> variants, light & dark).
	var useBomb strings.Builder
	useBomb.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
		<style>@media (prefers-color-scheme: dark) { rect { fill: white; } }</style>
		<defs>
			<g id="u0"><rect x="0" y="0" width="2" height="2" fill="red" opacity="0.5"/></g>
			<g id="e0"><g/></g>`)
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&useBomb, `<g id="u%d" transform="translate(1 0)"><use href="#u%d"/><use href="#u%d"/><use href="#u%d"/><use href="#u%d"/></g>`,
			i, i-1, i-1, i-1, i-1)
		fmt.Fprintf(&useBomb, `<g id="e%d"><use href="#e%d"/><use href="#e%d"/><use href="#e%d"/><use href="#e%d"/></g>`,
			i, i-1, i-1, i-1, i-1)
	}
	useBomb.WriteString(`</defs><use href="#u15"/><use href="#e15"/></svg>`)

	start := time.Now()
	uDoc, err := svg.Parse([]byte(useBomb.String()))
	if err != nil {
		t.Fatalf("exponential <use> Parse failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("exponential <use> took too long: %v", elapsed)
	}
	if !slices.Contains(uDoc.Unsupported(), "compile-budget-limit") {
		t.Fatalf("expected compile-budget-limit reported, got %v", uDoc.Unsupported())
	}
	assertBalancedOps(t, collectOps(uDoc, geom.RectF{W: 100, H: 100}, svg.DrawOptions{Dark: false}))
	assertBalancedOps(t, collectOps(uDoc, geom.RectF{W: 100, H: 100}, svg.DrawOptions{Dark: true}))

	// 3. Exponential CSS var() bomb + deeply nested @media recursion.
	var cssBomb strings.Builder
	cssBomb.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><style>:root { --v0: 1234567890; `)
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&cssBomb, `--v%d: var(--v%d) var(--v%d) var(--v%d) var(--v%d); `, i, i-1, i-1, i-1, i-1)
	}
	cssBomb.WriteString(`} rect { fill: var(--v14); } `)
	for range 32 {
		cssBomb.WriteString(`@media (prefers-color-scheme: dark) { `)
	}
	cssBomb.WriteString(`rect { stroke: blue; }`)
	for range 32 {
		cssBomb.WriteString(` }`)
	}
	cssBomb.WriteString(`</style><rect width="10" height="10"/></svg>`)

	start = time.Now()
	cDoc, err := svg.Parse([]byte(cssBomb.String()))
	if err != nil {
		t.Fatalf("CSS var/@media bomb Parse failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("CSS var/@media bomb took too long: %v", elapsed)
	}
	if !slices.Contains(cDoc.Unsupported(), "@media-depth-limit") {
		t.Fatalf("expected @media-depth-limit reported, got %v", cDoc.Unsupported())
	}
}

func TestSVGPathCommandsAfterCloseAndDegenerateArc(t *testing.T) {
	t.Parallel()

	// GFX-11: commands following Z/z must implicitly begin a new subpath at (startX, startY).
	cmds, err := svg.ParsePath("M10 10 L20 10 L20 20 Z L30 30")
	if err != nil {
		t.Fatalf("ParsePath failed: %v", err)
	}
	// Expect: Move(10,10), Line(20,10), Line(20,20), Close, Move(10,10), Line(30,30)
	if len(cmds) != 6 || cmds[3].Op != svg.PathClose || cmds[4].Op != svg.PathMove ||
		cmds[4].X0 != 10 || cmds[4].Y0 != 10 || cmds[5].Op != svg.PathLine || cmds[5].X0 != 30 || cmds[5].Y0 != 30 {
		t.Fatalf("unexpected post-Z commands: %+v", cmds)
	}

	// Relative line after Z starts from (startX, startY).
	relCmds, err := svg.ParsePath("M10 10 L20 10 Z l5 5")
	if err != nil {
		t.Fatalf("ParsePath relative post-Z failed: %v", err)
	}
	if len(relCmds) != 5 || relCmds[3].Op != svg.PathMove || relCmds[3].X0 != 10 || relCmds[3].Y0 != 10 ||
		relCmds[4].Op != svg.PathLine || relCmds[4].X0 != 15 || relCmds[4].Y0 != 15 {
		t.Fatalf("unexpected relative post-Z commands: %+v", relCmds)
	}

	// Duplicate Z after Z does not emit redundant PathClose.
	dupZ, err := svg.ParsePath("M0 0 L10 0 Z Z")
	if err != nil {
		t.Fatalf("ParsePath duplicate Z failed: %v", err)
	}
	if len(dupZ) != 3 {
		t.Fatalf("expected 3 cmds for duplicate Z, got %d: %+v", len(dupZ), dupZ)
	}

	// Degenerate zero-displacement arc after Z must NOT emit an isolated PathMove
	// (which would create a spurious degenerate dot in ExpandStroke).
	degArc, err := svg.ParsePath("M10 10 L20 10 Z A 5 5 0 0 1 10 10")
	if err != nil {
		t.Fatalf("ParsePath degenerate post-Z arc failed: %v", err)
	}
	if len(degArc) != 3 || degArc[2].Op != svg.PathClose {
		t.Fatalf("degenerate post-Z arc emitted unexpected trailing move: %+v", degArc)
	}

	// Programmatic PathBuilder PathLine after PathClose in ExpandStroke must preserve segment from startPt.
	var pb svg.PathBuilder
	pb.MoveTo(10, 10)
	pb.LineTo(20, 10)
	pb.Close()
	pb.LineTo(20, 30)
	exp := svg.ExpandStroke(pb.Commands(), svg.StrokeStyle{Width: 2, Cap: svg.CapButt})
	bb := svg.PathBounds(exp)
	if bb.Y+bb.H < 29.5 || bb.X > 10.5 {
		t.Fatalf("ExpandStroke dropped post-Close PathLine segment: bounds=%+v", bb)
	}
}

func TestSVGCSSSelectorBacktrackingAndMemoization(t *testing.T) {
	t.Parallel()

	// GFX-12: .icon > g path must backtrack past the inner <g> to match <g class="icon"> > <g>.
	raw := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<style>.icon > g path { fill: #00ff00; }</style>
		<g class="icon"><g><g><path d="M0 0h10v10z" fill="#ff0000"/></g></g></g>
	</svg>`)
	doc, err := svg.Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	ops := collectOps(doc, geom.RectF{W: 24, H: 24}, svg.DrawOptions{})
	if len(ops) != 1 || ops[0].Paint.Color != ([4]float32{0, 1, 0, 1}) {
		t.Fatalf("selector backtracking failed: ops=%+v, want green fill", ops)
	}

	// Adversarial worst-case backtracking input: 120 nested <g> with failing 15-part selector.
	var dos strings.Builder
	dos.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
		<style>a g g g g g g g g g g g g g path { fill: lime; }</style>`)
	for range 120 {
		dos.WriteString(`<g>`)
	}
	dos.WriteString(`<path d="M0 0h5v5z" fill="red"/>`)
	for range 120 {
		dos.WriteString(`</g>`)
	}
	dos.WriteString(`</svg>`)

	start := time.Now()
	dosDoc, err := svg.Parse([]byte(dos.String()))
	if err != nil {
		t.Fatalf("memoized backtracking DoS SVG failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("CSS selector backtracking took too long (missing memoization?): %v", elapsed)
	}
	dosOps := collectOps(dosDoc, geom.RectF{W: 24, H: 24}, svg.DrawOptions{})
	if len(dosOps) != 1 || dosOps[0].Paint.Color != ([4]float32{1, 0, 0, 1}) {
		t.Fatalf("unexpected DoS selector result: %+v", dosOps)
	}
}

func TestSVGNonFiniteNumbersArcsAndAngles(t *testing.T) {
	t.Parallel()

	// GFX-15: float32 overflow in path numbers must error cleanly instead of producing +Inf.
	if _, err := svg.ParsePath("M0 0 L1e40 0"); err == nil {
		t.Fatal("expected ParsePath to reject float32-overflowing coordinate 1e40")
	}

	// Extreme arc radii must produce strictly finite commands and bounds.
	for _, d := range []string{
		"M0 0 A1e35 1e35 0 0 1 10 10",
		"M0 0 A1e-35 1e-35 0 0 1 10 10",
		"M0 0 A1e20 1e20 45 1 0 20 0",
	} {
		cmds, err := svg.ParsePath(d)
		if err != nil {
			t.Fatalf("ParsePath(%q) unexpected error: %v", d, err)
		}
		for i, c := range cmds {
			for _, v := range []float32{c.X0, c.Y0, c.X1, c.Y1, c.X2, c.Y2} {
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					t.Fatalf("ParsePath(%q) cmd %d has non-finite coord: %+v", d, i, c)
				}
			}
		}
		bb := svg.PathBounds(cmds)
		if math.IsNaN(bb.X) || math.IsNaN(bb.Y) || math.IsNaN(bb.W) || math.IsNaN(bb.H) ||
			math.IsInf(bb.W, 0) || math.IsInf(bb.H, 0) {
			t.Fatalf("ParsePath(%q) produced non-finite bounds: %+v", d, bb)
		}
	}

	// Non-finite marker orient / CSS angles / huge lengths must never inject NaN/Inf transforms.
	raw := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 40">
		<defs>
			<marker id="mInf" markerWidth="6" markerHeight="6" orient="Inf"><rect width="4" height="4" fill="red"/></marker>
			<marker id="mTurn" markerWidth="6" markerHeight="6" orient="1e308turn"><rect width="4" height="4" fill="blue"/></marker>
		</defs>
		<line x1="2" y1="20" x2="38" y2="20" stroke="hsl(Inf, 100%, 50%)" stroke-width="2" marker-start="url(#mInf)" marker-end="url(#mTurn)"/>
		<rect x="0" y="0" width="1e308in" height="10" fill="green"/>
	</svg>`)
	doc, err := svg.Parse(raw)
	if err != nil {
		t.Fatalf("non-finite attributes Parse failed: %v", err)
	}
	ops := collectOps(doc, geom.RectF{W: 40, H: 40}, svg.DrawOptions{})
	assertBalancedOps(t, ops)
	for i, op := range ops {
		if op.Kind == svg.OpPushTransform {
			for _, v := range op.Transform {
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					t.Fatalf("op %d has non-finite transform: %+v", i, op.Transform)
				}
			}
		}
	}
}
