package nav_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestSegmentedIndicatorSpringInterpolationARIAKeyboardAndZeroParentRebuild(t *testing.T) {
	t.Parallel()
	items := []string{"Day", "Week", "Month", "Year"}
	active := ui.NewState("Day")
	rootBuilds := 0
	segBuilds := 0
	var itemRefs [4]*ui.Ref
	var segStates [4]nav.SegmentedItemState
	var lastParts nav.SegmentedParts[string]
	var changes []string
	var rootKey, indKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		ui.Col(c).Size(ui.Px(420), ui.Px(120)).Body(func() {
			h := nav.Segmented(c, active, items, func(c *ui.Ctx, parts nav.SegmentedParts[string]) {
				segBuilds++
				lastParts = parts
				parts.Root.PadAll(4).Gap(6)
				ind := parts.Indicator()
				if again := parts.Indicator(); again.Key() != ind.Key() {
					t.Errorf("Indicator() not idempotent within a build: %d vs %d", ind.Key(), again.Key())
				}
				indKey = ind.Key()
				ind.Bg(ui.Hex(0x3366FF)).Radius(6)
				parts.RenderItems(func(c *ui.Ctx, ih ui.Node, item string, st nav.SegmentedItemState) {
					itemRefs[st.Index] = ui.Use[ui.Ref](c)
					ih.Ref(itemRefs[st.Index])
					segStates[st.Index] = st
					// Varying widths to verify both IndicatorX and IndicatorW animate smoothly.
					w := float32(60 + st.Index*15)
					ih.Size(ui.Px(w), ui.Px(32)).Body(func() {
						ui.Text(c, item, text.Style{Size: 13})
					})
				})
			}, nav.SegmentedOpts[string]{
				Label:        "Range",
				TestID:       "range-segmented",
				ItemLabel:    func(s string) string { return s + " View" },
				ItemDisabled: func(s string) bool { return s == "Week" },
				OnChange:     func(s string) { changes = append(changes, s) },
			})
			rootKey = h.Key()
		})
	}, uitest.TestRootOpts{Width: 420, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if rootKey == 0 || rootKey != lastParts.Root.Key() || indKey == 0 {
		t.Fatalf("invalid keys: root=%d partsRoot=%d ind=%d", rootKey, lastParts.Root.Key(), indKey)
	}

	// 1. Initial frame must snap cleanly with ZERO active spring tracks.
	if n := uibridge.Surface(tv.Root()).ChannelBank().ActiveChannelCount; n != 0 {
		t.Fatalf("initial ActiveChannelCount = %d, want 0", n)
	}
	if !lastParts.HasIndicator {
		t.Fatal("expected HasIndicator=true after initial layout")
	}
	// Item 0 ("Day"): PadLeft=4, PadTop=4, W=60, H=32.
	if lastParts.IndicatorX != 4 || lastParts.IndicatorY != 4 || lastParts.IndicatorW != 60 || lastParts.IndicatorH != 32 {
		t.Fatalf("initial indicator = (%.2f, %.2f, %.2f, %.2f), want (4, 4, 60, 32)",
			lastParts.IndicatorX, lastParts.IndicatorY, lastParts.IndicatorW, lastParts.IndicatorH)
	}

	// 2. Verify WAI-ARIA RoleRadioGroup + RoleRadio (AccessSegment, AccessChecked, AccessDisabled).
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected non-nil AccessTree")
	}
	var rgFound bool
	var dayNode, weekNode uitest.AccessNode
	for _, n := range tree.Nodes {
		switch n.Role {
		case input.RoleRadioGroup:
			if n.Label == "Range" && n.TestID == "range-segmented" {
				rgFound = true
				if n.States&input.AccessHorizontal == 0 {
					t.Fatalf("RoleRadioGroup missing AccessHorizontal: %+v", n)
				}
			}
		case input.RoleRadio:
			switch n.Label {
			case "Day View":
				dayNode = n
			case "Week View":
				weekNode = n
			}
		}
	}
	if !rgFound {
		t.Fatal("missing RoleRadioGroup node")
	}
	if dayNode.States&(input.AccessChecked|input.AccessSegment) != (input.AccessChecked|input.AccessSegment) ||
		dayNode.PosInSet != 1 || dayNode.SetSize != 4 {
		t.Fatalf("unexpected Day RoleRadio AccessNode: %+v", dayNode)
	}
	if weekNode.States&input.AccessDisabled == 0 {
		t.Fatalf("expected disabled Week RoleRadio to have AccessDisabled: %+v", weekNode)
	}

	// 3. ArrowRight from Day(0) skips disabled Week(1) -> selects Month(2) at X = 4 + 60 + 6 + 75 + 6 = 151, W = 90.
	itemRefs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	if !segStates[0].Focused {
		t.Fatal("expected Day Focused=true")
	}
	indBounds := func() geom.RectF {
		for _, n := range tv.Root().Dev().TreeSnapshot() {
			if n.Key == uint64(indKey) {
				return n.Bounds
			}
		}
		t.Fatalf("indicator node %d not found in TreeSnapshot", indKey)
		return geom.RectF{}
	}

	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	// Frame 1 starts retargeted spring, frame 2 anchors motion clock, frame 3 steps dt=16ms.
	tv.StepFrame(16 * time.Millisecond)
	buildsAfterStart := segBuilds
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(16 * time.Millisecond)

	if segBuilds != buildsAfterStart {
		t.Fatalf("expected 0 L2 Segmented rebuilds during L1 spring flight, got %d -> %d", buildsAfterStart, segBuilds)
	}
	if active.Peek() != "Month" {
		t.Fatalf("ArrowRight active = %q, want Month", active.Peek())
	}
	if !itemRefs[2].IsFocused(nil) {
		t.Fatal("expected focus on Month (index 2)")
	}
	if n := uibridge.Surface(tv.Root()).ChannelBank().ActiveChannelCount; n == 0 {
		t.Fatal("expected active spring channels mid-flight")
	}
	mid := indBounds()
	if !(mid.X > 4 && mid.X < 151) {
		t.Fatalf("expected mid-flight indicator X in (4, 151), got %+v", mid)
	}
	if !(mid.W > 60 && mid.W < 90) {
		t.Fatalf("expected mid-flight indicator W in (60, 90), got %+v", mid)
	}
	for i, xf := range uibridge.Surface(tv.Root()).WorkScene().Transforms {
		if xf.H[0][0] != 1 || xf.H[1][1] != 1 {
			t.Fatalf("expected unit transform scale on Segmented indicator (no border/radius distortion), got transform[%d]=(%.3f, %.3f)", i, xf.H[0][0], xf.H[1][1])
		}
	}

	// 4. Settle cleanly to Month(2) bounds (151, 4, 90, 32) with ActiveChannelCount == 0.
	tv.Settle(120)
	if n := uibridge.Surface(tv.Root()).ChannelBank().ActiveChannelCount; n != 0 {
		t.Fatalf("after settle ActiveChannelCount = %d, want 0", n)
	}
	if sb := indBounds(); sb != (geom.RectF{X: 151, Y: 4, W: 90, H: 32}) {
		t.Fatalf("settled Month indicator = %+v, want {151 4 90 32}", sb)
	}

	// 5. Clicking disabled Week(1) at X=90, Y=20 does nothing.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 90, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 90, Y: 20, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 90, Y: 20, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Month" {
		t.Fatalf("click on disabled item changed active to %q", active.Peek())
	}

	// 6. Clicking Year(3) at X=260, Y=20 selects Year(3) and animates smoothly to (247, 4, 105, 32).
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 260, Y: 20})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 260, Y: 20, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 260, Y: 20, Button: 0})
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(16 * time.Millisecond)
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Year" {
		t.Fatalf("click on Year active = %q, want Year", active.Peek())
	}
	if midY := indBounds(); !(midY.X > 151 && midY.X < 247) {
		t.Fatalf("expected mid-flight indicator X in (151, 247), got %+v", midY)
	}
	tv.Settle(120)
	if sb := indBounds(); sb.X != 247 || sb.W != 105 {
		t.Fatalf("settled Year indicator = %+v, want X=247 W=105", sb)
	}

	// 7. Wrap ArrowRight -> Day(0), End -> Year(3), ArrowLeft -> Month(2), Home -> Day(0).
	itemRefs[3].Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.Settle(120)
	if active.Peek() != "Day" {
		t.Fatalf("wrap ArrowRight = %q, want Day", active.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.Settle(120)
	if active.Peek() != "Year" {
		t.Fatalf("End = %q, want Year", active.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.Settle(120)
	if active.Peek() != "Month" {
		t.Fatalf("ArrowLeft = %q, want Month", active.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.Settle(120)
	if active.Peek() != "Day" {
		t.Fatalf("Home = %q, want Day", active.Peek())
	}

	// 8. All switches + animations must NEVER rebuild the parent scope.
	if rootBuilds != 1 {
		t.Fatalf("parent scope rebuilt during Segmented interactions: rootBuilds=%d, want 1", rootBuilds)
	}
	wantChanges := []string{"Month", "Year", "Day", "Year", "Month", "Day"}
	if !slices.Equal(changes, wantChanges) {
		t.Fatalf("OnChange sequence = %v, want %v", changes, wantChanges)
	}
}

func TestSegmentedVerticalDisabledAndInstantSpring(t *testing.T) {
	t.Parallel()
	items := []string{"A", "B", "C"}
	active := ui.NewState("A")
	disabled := ui.NewState(false)
	var itemRefs [3]*ui.Ref
	var lastParts nav.SegmentedParts[string]

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		nav.Segmented(c, active, items, func(c *ui.Ctx, parts nav.SegmentedParts[string]) {
			lastParts = parts
			parts.Root.PadAll(2).Gap(4)
			parts.RenderItems(func(c *ui.Ctx, ih ui.Node, item string, st nav.SegmentedItemState) {
				itemRefs[st.Index] = ui.Use[ui.Ref](c)
				ih.Ref(itemRefs[st.Index]).Size(ui.Px(80), ui.Px(28))
			})
		}, nav.SegmentedOpts[string]{
			Orientation: focus.Vertical,
			Disabled:    disabled.Get(c),
			Spring:      ui.SpringSpec{Instant: true},
			Label:       "VerticalSeg",
		})
	}, uitest.TestRootOpts{Width: 120, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify AccessVertical on root.
	tree, _ := tv.Harness().AccessTree()
	var found bool
	for _, n := range tree.Nodes {
		if n.Role == input.RoleRadioGroup && n.Label == "VerticalSeg" {
			found = true
			if n.States&input.AccessVertical == 0 {
				t.Fatalf("expected AccessVertical on vertical Segmented: %+v", n)
			}
		}
	}
	if !found {
		t.Fatal("missing VerticalSeg RoleRadioGroup node")
	}

	// Instant spring jumps immediately with 0 active tracks on ArrowDown.
	itemRefs[0].Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "B" {
		t.Fatalf("ArrowDown = %q, want B", active.Peek())
	}
	if n := uibridge.Surface(tv.Root()).ChannelBank().ActiveChannelCount; n != 0 {
		t.Fatalf("instant spring ActiveChannelCount = %d, want 0", n)
	}
	if lastParts.IndicatorY != 34 || lastParts.IndicatorX != 2 {
		t.Fatalf("instant vertical Indicator = (%.2f, %.2f), want (2, 34)", lastParts.IndicatorX, lastParts.IndicatorY)
	}

	// Disabling control blocks click and keyboard changes.
	disabled.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 70})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 20, Y: 70, Button: 0, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 20, Y: 70, Button: 0})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "B" {
		t.Fatalf("disabled Segmented changed active to %q", active.Peek())
	}

	// Space/Enter selection on focused item with uncontrolled active=nil and NoLoop=true.
	var uncontrolledParts nav.SegmentedParts[string]
	var uncontrolledRefs [2]*ui.Ref
	tv2, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		nav.Segmented(c, nil, []string{"One", "Two"}, func(c *ui.Ctx, parts nav.SegmentedParts[string]) {
			uncontrolledParts = parts
			parts.RenderItems(func(c *ui.Ctx, ih ui.Node, item string, st nav.SegmentedItemState) {
				uncontrolledRefs[st.Index] = ui.Use[ui.Ref](c)
				ih.Ref(uncontrolledRefs[st.Index]).Size(ui.Px(60), ui.Px(28))
			})
		}, nav.SegmentedOpts[string]{NoLoop: true})
	}, uitest.TestRootOpts{Width: 160, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView #2: %v", err)
	}
	defer tv2.Close()
	tv2.StepFrame(0)
	if uncontrolledParts.Active != "One" {
		t.Fatalf("uncontrolled initial Active = %q, want One", uncontrolledParts.Active)
	}
	uncontrolledRefs[1].Focus()
	tv2.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv2.Settle(120)
	if uncontrolledParts.Active != "Two" {
		t.Fatalf("Space on focused item Active = %q, want Two", uncontrolledParts.Active)
	}
	// Loop=false stops at Two on ArrowRight.
	tv2.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv2.Settle(120)
	if uncontrolledParts.Active != "Two" {
		t.Fatalf("Loop=false ArrowRight Active = %q, want Two", uncontrolledParts.Active)
	}
}

func TestSegmentedAndTabsDirAutoInheritsEnvRTL(t *testing.T) {
	t.Parallel()
	segActive := ui.NewState("A")
	tabActive := ui.NewState("T1")
	var segRefs [2]*ui.Ref
	var tabRefs [2]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Body(func() {
			nav.Segmented(c, segActive, []string{"A", "B"}, func(c *ui.Ctx, parts nav.SegmentedParts[string]) {
				parts.RenderItems(func(c *ui.Ctx, ih ui.Node, item string, st nav.SegmentedItemState) {
					segRefs[st.Index] = ui.Use[ui.Ref](c)
					ih.Ref(segRefs[st.Index]).Size(ui.Px(50), ui.Px(24))
				})
			}, nav.SegmentedOpts[string]{Dir: ui.DirAuto})

			nav.Tabs(c, tabActive, []string{"T1", "T2"}, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(renderItems func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
					renderItems(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
						tabRefs[st.Index] = ui.Use[ui.Ref](c)
						h.Ref(tabRefs[st.Index]).Size(ui.Px(50), ui.Px(24))
					})
				})
			}, nav.TabsOpts[string]{Dir: ui.DirAuto})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetRTL(true)

	segRefs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyLeft)
	if segActive.Peek() != "B" {
		t.Fatalf("RTL Segmented ArrowLeft = %q, want B", segActive.Peek())
	}

	tabRefs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyLeft)
	if tabActive.Peek() != "T2" {
		t.Fatalf("RTL Tabs ArrowLeft = %q, want T2", tabActive.Peek())
	}
}
