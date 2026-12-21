package widgets_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/internal/devhost/widgets"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func findAccessByLabel(tree *uitest.AccessTree, label string) (uitest.AccessNode, bool) {
	if tree == nil {
		return uitest.AccessNode{}, false
	}
	for _, n := range tree.Nodes {
		if n.Label == label {
			return n, true
		}
	}
	return uitest.AccessNode{}, false
}

func makeStackedSamples(n int) []widgets.BarSample {
	out := make([]widgets.BarSample, n)
	for i := range out {
		base := float32(2 + (i % 5))
		out[i] = widgets.BarSample{
			ID: uint64(i + 1),
			Segments: []widgets.BarSegment{
				{Value: base, Color: ui.Hex(0x38BDF8), Label: "CPU"},
				{Value: 3, Color: ui.Hex(0xA855F7), Label: "GPU"},
				{Value: 1, Color: ui.Hex(0xF59E0B), Label: "Wait"},
			},
		}
	}
	return out
}

func TestStackedBarChart120BarsHoverSelectAndThreshold(t *testing.T) {
	t.Parallel()
	samples := makeStackedSamples(120)
	samplesState := ui.NewState(samples)
	rootBuilds := 0
	var hovered []int
	var selected []int
	var lastParts widgets.StackedBarChartParts
	var canvasRef *ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		widgets.StackedBarChart(c, samplesState.Get(c), func(c *ui.Ctx, parts widgets.StackedBarChartParts) {
			lastParts = parts
			canvasRef = ui.Use[ui.Ref](c)
			parts.Canvas.Ref(canvasRef).Size(ui.Px(480), ui.Px(100)).Pos(10, 10)
		}, widgets.StackedBarChartOpts{
			MaxValue:      20,
			BarGap:        1,
			Radius:        2,
			SelectedIndex: -1,
			SelectedColor: ui.RGBA(1, 1, 1, 0.35),
			HoverColor:    ui.RGBA(0, 1, 0, 0.25),
			Thresholds: []widgets.ThresholdLine{
				{Value: 10, Color: ui.Hex(0xFF0000), Label: "Budget"},
			},
			Label:    "Frame Times",
			TestID:   "fps-chart",
			OnHover:  func(idx int) { hovered = append(hovered, idx) },
			OnSelect: func(idx int) { selected = append(selected, idx) },
		})
	}, uitest.TestRootOpts{Width: 520, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if rootBuilds != 1 {
		t.Fatalf("initial rootBuilds = %d, want 1", rootBuilds)
	}
	if lastParts.MaxValue != 20 || lastParts.HoveredIndex != -1 || lastParts.SelectedIndex != -1 {
		t.Fatalf("unexpected initial StackedBarChartParts: %+v", lastParts)
	}

	// Verify single-canvas rendering (zero per-bar ui.Box tree nodes):
	// View has only root + scope + single canvas (<= 4 nodes total for 120 bars!).
	if nodes := tv.Root().Dev().TreeSnapshot(); len(nodes) > 6 {
		t.Fatalf("expected single-canvas tree without per-bar nodes, got len(DevTreeSnapshot)=%d", len(nodes))
	}

	// Verify threshold line at Value=10 (50% of MaxValue=20 -> y = 10 + 50 = 60) rendered in red,
	// and a bar segment at the bottom rendered with CPU blue.
	w, _, pix := tv.Readback()
	pxAt := func(x, y int) [4]uint8 {
		off := (y*w + x) * 4
		return [4]uint8{pix[off], pix[off+1], pix[off+2], pix[off+3]}
	}
	// Threshold line sits across x=10..490 at y=60 (above all bars since max sample sum is 10 -> y>=60).
	thPx := pxAt(150, 60)
	if thPx[0] < 200 || thPx[1] > 40 || thPx[2] > 40 {
		t.Fatalf("expected red threshold pixel at (150,60), got %v", thPx)
	}
	// Bottom of bar 0 (x=11, y=108): CPU blue #38BDF8 -> (56, 189, 248).
	barPx := pxAt(11, 108)
	if barPx[2] < 200 || barPx[0] > 80 {
		t.Fatalf("expected CPU blue bar pixel at (11,108), got %v", barPx)
	}

	// 1. Hover bar 0 (X=11, Y=30) -> HoveredIndex=0, zero parent rebuild!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 11, Y: 30})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.HoveredIndex != 0 {
		t.Fatalf("hover bar 0: HoveredIndex=%d, want 0", lastParts.HoveredIndex)
	}

	// 2. Hover bar 60 (midpoint X = 10 + 240 = 250) -> HoveredIndex ~ 60.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 251, Y: 30})
	tv.StepFrame(16 * time.Millisecond)
	midIdx := lastParts.HoveredIndex
	if midIdx < 58 || midIdx > 62 {
		t.Fatalf("hover midpoint bar: HoveredIndex=%d, want ~60", midIdx)
	}

	// Verify hover column highlight rendered at top of hovered bar (y=20, empty above bar).
	_, _, pix = tv.Readback()
	hovPx := pxAt(251, 20)
	if hovPx[1] == 0 {
		t.Fatalf("expected green hover highlight tint at (251,20), got %v", hovPx)
	}

	// 3. Click hovered bar -> SelectedIndex updates and OnSelect fires.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 251, Y: 30, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 251, Y: 30, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != midIdx || !slices.Equal(selected, []int{midIdx}) {
		t.Fatalf("click select: SelectedIndex=%d selected=%v, want %d", lastParts.SelectedIndex, selected, midIdx)
	}

	// 4. Pointer leave clears hover cleanly.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 2, Y: 2})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.HoveredIndex != -1 || hovered[len(hovered)-1] != -1 {
		t.Fatalf("pointer leave did not clear HoveredIndex: last=%d hovered=%v", lastParts.HoveredIndex, hovered)
	}
	if rootBuilds != 1 {
		t.Fatalf("StackedBarChart hover/select rebuilt parent scope: rootBuilds=%d, want 1", rootBuilds)
	}

	// 5. Keyboard navigation on focused Canvas.
	canvasRef.Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != midIdx+1 {
		t.Fatalf("KeyRight SelectedIndex=%d, want %d", lastParts.SelectedIndex, midIdx+1)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != 0 {
		t.Fatalf("KeyHome SelectedIndex=%d, want 0", lastParts.SelectedIndex)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != 119 {
		t.Fatalf("KeyEnd SelectedIndex=%d, want 119", lastParts.SelectedIndex)
	}

	// 6. Accessibility metadata present.
	tree, _ := tv.Harness().AccessTree()
	if an, ok := findAccessByLabel(tree, "Frame Times"); !ok || an.Role != input.RoleGroup || an.TestID != "fps-chart" {
		t.Fatalf("unexpected StackedBarChart AccessNode: ok=%v %+v", ok, an)
	}

	// 7. Stream 120Hz updates across multiple frames without node leaks or races.
	for frame := 0; frame < 30; frame++ {
		next := makeStackedSamples(120)
		next[0].Segments[0].Value = float32(frame%8 + 1)
		samplesState.Set(next)
		tv.StepFrame(8 * time.Millisecond)
	}
	if nodes := tv.Root().Dev().TreeSnapshot(); len(nodes) > 6 {
		t.Fatalf("node leak after 120Hz updates: len(DevTreeSnapshot)=%d", len(nodes))
	}

	// 8. Hover bar 10, then send explicit PointerLeave event -> clears hover.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 51, Y: 30})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.HoveredIndex < 0 {
		t.Fatalf("expected hover >= 0 before PointerLeave, got %d", lastParts.HoveredIndex)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerLeave})
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.HoveredIndex != -1 {
		t.Fatalf("explicit PointerLeave did not clear HoveredIndex: got %d", lastParts.HoveredIndex)
	}

	// 9. Shrink samples below SelectedIndex (119) -> clamps cleanly without panic.
	samplesState.Set(makeStackedSamples(4))
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.SelectedIndex != -1 || lastParts.HoveredIndex != -1 {
		t.Fatalf("shrunk samples did not clamp selection/hover: %+v", lastParts)
	}

	// 10. Empty samples renders cleanly without panic.
	samplesState.Set(nil)
	tv.StepFrame(16 * time.Millisecond)
	if lastParts.MaxValue != 20 {
		t.Fatalf("empty samples MaxValue = %v, want 20", lastParts.MaxValue)
	}
}

func TestStackedBarChartAutoMaxValue(t *testing.T) {
	t.Parallel()
	samples := []widgets.BarSample{
		{ID: 1, Segments: []widgets.BarSegment{{Value: 4, Color: ui.Hex(0x00FF00)}, {Value: 6, Color: ui.Hex(0x0000FF)}}},
		{ID: 2, Segments: []widgets.BarSegment{{Value: 12, Color: ui.Hex(0xFF0000)}}},
	}
	var gotMax float32

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		widgets.StackedBarChart(c, samples, func(c *ui.Ctx, parts widgets.StackedBarChartParts) {
			gotMax = parts.MaxValue
			parts.Canvas.Size(ui.Px(100), ui.Px(80))
		}, widgets.StackedBarChartOpts{
			BarGap:        200, // exercises excessive gap fallback clamping
			Radius:        4,
			SelectedIndex: 1,
			SelectedColor: ui.RGBA(1, 1, 1, 0.25),
			Thresholds:    []widgets.ThresholdLine{{Value: 15, Color: ui.Hex(0xFFFFFF)}},
		})
	}, uitest.TestRootOpts{Width: 120, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if gotMax != 15 {
		t.Fatalf("auto MaxValue = %.1f, want 15 (threshold exceeds max bar sum 12)", gotMax)
	}
	if err := tv.AuditRebuildParity(2); err != nil {
		t.Fatalf("StackedBarChart AuditRebuildParity: %v", err)
	}
}
