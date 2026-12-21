package pane_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestSplitPaneSashHoverFocusIsolatesPaneBodies(t *testing.T) {
	t.Parallel()
	ratio := ui.NewState[float32](0.5)
	var firstBuilds, secondBuilds, sashBuilds int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(406), ui.Px(200)).Body(func() {
			pane.SplitPane(c, ratio,
				func(c *ui.Ctx, h ui.Node) {
					firstBuilds++
					h.Bg(ui.Hex(0x111111))
				},
				func(c *ui.Ctx, h ui.Node) {
					secondBuilds++
					h.Bg(ui.Hex(0x222222))
				},
				func(c *ui.Ctx, h ui.Node, _ pane.SashState) {
					sashBuilds++
					h.Bg(ui.Hex(0x444444))
				},
				pane.SplitPaneOpts{SashSize: 6},
			).Fill()
		})
	}, uitest.TestRootOpts{Width: 406, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	baseFirst := firstBuilds
	baseSecond := secondBuilds
	baseSash := sashBuilds

	// Hover sash at center x=203, y=100 -> only sash rebuilds, panes stay untouched.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 203, Y: 100})
	tv.StepFrame(16 * time.Millisecond)

	if sashBuilds <= baseSash {
		t.Fatalf("expected sash to rebuild on hover: %d -> %d", baseSash, sashBuilds)
	}
	if firstBuilds != baseFirst || secondBuilds != baseSecond {
		t.Fatalf("SplitPane sash hover rebuilt pane bodies: first=%d->%d second=%d->%d",
			baseFirst, firstBuilds, baseSecond, secondBuilds)
	}
}

func TestSplitPaneDragAndInitialLayoutIsolatePaneBodies(t *testing.T) {
	t.Parallel()
	ratio := ui.NewState[float32](0.5)
	var firstBuilds, secondBuilds int
	var firstBounds, secondBounds geom.RectF

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(406), ui.Px(200)).Body(func() {
			pane.SplitPane(c, ratio,
				func(c *ui.Ctx, h ui.Node) {
					firstBuilds++
					h.Bg(ui.Hex(0x111111)).OnLayout(func(b, _ geom.RectF) { firstBounds = b })
				},
				func(c *ui.Ctx, h ui.Node) {
					secondBuilds++
					h.Bg(ui.Hex(0x222222)).OnLayout(func(b, _ geom.RectF) { secondBounds = b })
				},
				func(c *ui.Ctx, h ui.Node, _ pane.SashState) {
					h.Bg(ui.Hex(0x444444))
				},
				pane.SplitPaneOpts{SashSize: 6},
			).Fill()
		})
	}, uitest.TestRootOpts{Width: 406, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	// No 2-frame initial Flex -> Px bounce: each pane built exactly once on mount.
	if firstBuilds != 1 || secondBuilds != 1 {
		t.Fatalf("initial mount pane builds: first=%d second=%d, want 1, 1 (no 2-frame bounce)", firstBuilds, secondBuilds)
	}
	if firstBounds.W != 200 || secondBounds.W != 200 {
		t.Fatalf("initial bounds: first=%.1f second=%.1f, want 200, 200", firstBounds.W, secondBounds.W)
	}

	// Dragging sash across multiple pixels must resize both panes with ZERO pane rebuilds!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 203, Y: 100})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 203, Y: 100, Button: 0, Buttons: 1, Clicks: 1})
	for _, x := range []float64{180, 150, 120, 260, 300} {
		tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: x, Y: 100, Buttons: 1})
		tv.StepFrame(16 * time.Millisecond)
	}
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 300, Y: 100, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	if firstBounds.W < 290 || secondBounds.W > 110 {
		t.Fatalf("expected panes resized after drag, got first=%.1f second=%.1f", firstBounds.W, secondBounds.W)
	}
	if firstBuilds != 1 || secondBuilds != 1 {
		t.Fatalf("sash drag rebuilt pane subtrees: first=%d second=%d, want 1, 1", firstBuilds, secondBuilds)
	}
}
