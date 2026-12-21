package pane_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestSidebarDragAndCollapseIsolateContentBody(t *testing.T) {
	t.Parallel()
	width := ui.NewState[float32](200)
	collapsed := ui.NewState(false)
	var contentBuilds int
	var contentBounds geom.RectF

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(606), ui.Px(200)).Body(func() {
			pane.Sidebar(c,
				func(c *ui.Ctx, h ui.Node, _ pane.SidebarAPI) {
					h.Bg(ui.Hex(0x111111))
				},
				func(c *ui.Ctx, h ui.Node) {
					contentBuilds++
					h.Bg(ui.Hex(0x222222)).OnLayout(func(b, _ geom.RectF) { contentBounds = b })
				},
				func(c *ui.Ctx, h ui.Node, _ pane.SidebarHandleState) {
					h.Bg(ui.Hex(0x444444))
				},
				pane.SidebarOpts{
					Width:      width,
					Collapsed:  collapsed,
					Resizable:  true,
					HandleSize: 6,
					MinWidth:   100,
					MaxWidth:   360,
				},
			).Fill()
		})
	}, uitest.TestRootOpts{Width: 606, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	if contentBuilds != 1 {
		t.Fatalf("initial contentBuilds = %d, want 1", contentBuilds)
	}

	// Drag sidebar resize handle at x=203 -> x=263 (+60px).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 203, Y: 100})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 263, Y: 100})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 263, Y: 100})
	tv.StepFrame(16 * time.Millisecond)

	if contentBuilds != 1 {
		t.Fatalf("Sidebar drag rebuilt content body: %d, want 1", contentBuilds)
	}
	if contentBounds.W < 338 || contentBounds.W > 342 {
		t.Fatalf("expected content width ~340 after drag, got %v", contentBounds.W)
	}

	// Collapse sidebar -> content body still does not rebuild while layout expands.
	collapsed.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	if contentBuilds != 1 {
		t.Fatalf("Sidebar collapse rebuilt content body: %d, want 1", contentBuilds)
	}
	if contentBounds.W < 598 {
		t.Fatalf("expected content width ~600 after collapse, got %v", contentBounds.W)
	}
}

func TestPanelGroupDragIsolatesUnchangedSiblingAndNoInitialBounce(t *testing.T) {
	t.Parallel()
	var builds [3]int
	var st *pane.PanelGroupState

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		specs := []pane.PanelSpec{
			{ID: "a", InitialSize: 0.25, MinSize: 0.1, Render: func(c *ui.Ctx, h ui.Node, _ pane.PanelState) {
				builds[0]++
				h.Bg(ui.Hex(0x111111))
			}},
			{ID: "b", InitialSize: 0.50, MinSize: 0.1, Render: func(c *ui.Ctx, h ui.Node, _ pane.PanelState) {
				builds[1]++
				h.Bg(ui.Hex(0x222222))
			}},
			{ID: "c", InitialSize: 0.25, MinSize: 0.1, Render: func(c *ui.Ctx, h ui.Node, _ pane.PanelState) {
				builds[2]++
				h.Bg(ui.Hex(0x333333))
			}},
		}
		st = pane.UsePanelGroupState(c, specs)
		ui.Box(c).Size(ui.Px(412), ui.Px(200)).Body(func() {
			pane.PanelGroup(c, st, specs, pane.PanelGroupOpts{HandleSize: 6}).Fill()
		})
	}, uitest.TestRootOpts{Width: 412, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.StepFrame(16 * time.Millisecond)

	// No 2-frame initial layout bounce: each panel built exactly once.
	if builds != [3]int{1, 1, 1} {
		t.Fatalf("initial panel builds = %v, want [1 1 1]", builds)
	}

	// Drag handle 0 (between panel a and b, at x=103) by +40px -> panel c must not rebuild!
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 103, Y: 100})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 143, Y: 100})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 143, Y: 100})
	tv.StepFrame(16 * time.Millisecond)

	if builds[2] != 1 {
		t.Fatalf("PanelGroup drag on handle 0 rebuilt untouched sibling panel c: builds=%v", builds)
	}
	if st.Sizes()[0] <= 0.30 {
		t.Fatalf("expected panel a share to grow after drag, got %v", st.Sizes())
	}
}
