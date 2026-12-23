package pane_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

// KIT-16, KIT-17, KIT-22: SplitPane does not uncollapse on 0px move, ignores
// shortcut-modified arrow keys, and reports ARIA Min <= Now while collapsed.
func TestSplitPaneZeroMoveModifierGuardAndCollapsedMin(t *testing.T) {
	t.Parallel()
	ratio := ui.NewState[float32](0.5)
	var sashRef ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		pane.SplitPane(c, ratio,
			func(c *ui.Ctx, h ui.Node) {},
			func(c *ui.Ctx, h ui.Node) {},
			func(c *ui.Ctx, h ui.Node, _ pane.SashState) { h.Ref(&sashRef) },
			pane.SplitPaneOpts{
				Orientation: focus.Horizontal,
				SashSize:    6,
				MinRatio:    0.2,
				MaxRatio:    0.8,
				Collapsible: true,
			},
		).Size(ui.Px(206), ui.Px(100))
	}, uitest.TestRootOpts{Width: 206, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Collapse via Enter.
	sashRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)
	if ratio.Peek() != 0 {
		t.Fatalf("expected collapsed ratio 0, got %v", ratio.Peek())
	}

	// While collapsed, ARIA Min must be <= Now (0 <= 0).
	tree, _ := tv.Harness().AccessTree()
	var spl uitest.AccessNode
	found := false
	for _, n := range tree.Nodes {
		if n.Role == input.RoleSplitter {
			spl = n
			found = true
			break
		}
	}
	if !found {
		t.Fatal("RoleSplitter missing")
	}
	if spl.Now < spl.Min {
		t.Fatalf("collapsed SplitPane reported Access.Now (%.1f) < Access.Min (%.1f)", spl.Now, spl.Min)
	}

	// 0px pointer press+move+up on collapsed sash must NOT uncollapse!
	b, _ := sashRef.Bounds()
	cx, cy := b.X+b.W/2, b.Y+b.H/2
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: cx, Y: cy, Button: 0})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: cx, Y: cy})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: cx, Y: cy, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if ratio.Peek() != 0 {
		t.Fatalf("0px move uncollapsed SplitPane: ratio=%v", ratio.Peek())
	}

	// Super+Right must NOT mutate SplitPane ratio.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight, Mods: input.ModSuper})
	tv.StepFrame(16 * time.Millisecond)
	if ratio.Peek() != 0 {
		t.Fatalf("SplitPane consumed Super+Right: ratio=%v", ratio.Peek())
	}
}

// KIT-16: PanelGroup resets dragHandle when specs shrink mid-drag so re-growing
// specs does not trigger a phantom drag on hover/move.
func TestPanelGroupShrinkMidDragResetsDragHandle(t *testing.T) {
	t.Parallel()
	count := ui.NewState(3)
	state := pane.NewPanelGroupState([]pane.PanelSpec{
		{ID: "a", InitialSize: 0.3},
		{ID: "b", InitialSize: 0.3},
		{ID: "c", InitialSize: 0.4},
	})
	var handleRefs [2]ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		n := count.Get(c)
		specs := make([]pane.PanelSpec, n)
		for i := range n {
			specs[i] = pane.PanelSpec{ID: string(rune('a' + i)), InitialSize: 1 / float32(n)}
		}
		pane.PanelGroup(c, state, specs, pane.PanelGroupOpts{
			HandleSize: 6,
			RenderHandle: func(c *ui.Ctx, h ui.Node, st pane.PanelHandleState) {
				if st.Index < len(handleRefs) {
					h.Ref(&handleRefs[st.Index])
				}
			},
		}).Size(ui.Px(312), ui.Px(100))
	}, uitest.TestRootOpts{Width: 312, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Start dragging handle 1 (between panel 1 and 2).
	b, _ := handleRefs[1].Bounds()
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: b.X + 3, Y: b.Y + 10, Button: 0})
	tv.StepFrame(16 * time.Millisecond)

	// Shrink to 2 panels mid-drag (handle 1 disappears), then grow back to 3 panels.
	count.Set(2)
	tv.StepFrame(16 * time.Millisecond)
	count.Set(3)
	tv.StepFrame(16 * time.Millisecond)

	before := state.Sizes()
	// Moving pointer over re-created handle 1 without pressing must NOT drag!
	b, _ = handleRefs[1].Bounds()
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: b.X + 40, Y: b.Y + 10})
	tv.StepFrame(16 * time.Millisecond)
	after := state.Sizes()
	for i := range before {
		assertNear32(t, "no phantom drag", after[i], before[i], 0.001)
	}
}

// KIT-22: ScrollArea keys vertical and horizontal scrollbars independently so
// toggling Axes does not alias horizontal scrollbar state onto vertical scrollbar.
func TestScrollAreaKeyedScrollbarsPreserveStateAcrossAxesToggle(t *testing.T) {
	t.Parallel()
	axes := ui.NewState(ui.ScrollHorizontal)
	scroll := &ui.ScrollState{}
	var hTok *int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		pane.ScrollArea(c, scroll, func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Px(400), ui.Px(400))
		}, pane.ScrollAreaOpts{
			Axes: axes.Get(c),
			RenderVBar: func(c *ui.Ctx, bar pane.ScrollbarParts) {
				_ = ui.Use(c, func(p *int) { *p = 10 })
				bar.Track.Size(ui.Px(8), ui.Fill)
			},
			RenderHBar: func(c *ui.Ctx, bar pane.ScrollbarParts) {
				tok := ui.Use(c, func(p *int) { *p = 20 })
				hTok = tok
				bar.Track.Size(ui.Fill, ui.Px(8))
			},
		}).Size(ui.Px(120), ui.Px(120))
	}, uitest.TestRootOpts{Width: 140, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	*hTok = 99
	axes.Set(ui.ScrollBoth)
	tv.StepFrame(16 * time.Millisecond)
	if *hTok != 99 {
		t.Fatalf("horizontal scrollbar lost retained state when vertical scrollbar mounted: got %d want 99", *hTok)
	}
}
