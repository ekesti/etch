package nav_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestTabsHorizontalAutomaticSkipDisabledARIAAndZeroParentRebuild(t *testing.T) {
	t.Parallel()
	items := []string{"Overview", "Billing", "Security", "Audit"}
	active := ui.NewState("Overview")
	rootBuilds := 0
	var tabRefs [4]*ui.Ref
	var changes []string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		ui.Col(c).Size(ui.Px(400), ui.Px(200)).Body(func() {
			nav.Tabs(c, active, items, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(renderTabs func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
					renderTabs(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
						tabRefs[st.Index] = ui.Use[ui.Ref](c)
						h.Ref(tabRefs[st.Index]).Size(ui.Px(90), ui.Px(32)).Body(func() {
							ui.Text(c, item, text.Style{Size: 13})
							if st.Selected {
								ui.Box(c).Animate(ui.Anim{Key: 1, Props: ui.AnimPos}).Size(ui.Px(20), ui.Px(2))
							}
						})
					})
				}).Gap(4)

				for _, item := range items {
					api.Panel(c, item, func(c *ui.Ctx, h ui.Node, _ nav.TabPanelState) {
						ui.Box(c).Size(ui.Px(360), ui.Px(80)).Body(func() {
							ui.Text(c, "Panel:"+item, text.Style{Size: 14})
						})
					})
				}
			}, nav.TabsOpts[string]{
				Label:        "Settings",
				ItemDisabled: func(s string) bool { return s == "Billing" },
				ItemLabel:    func(s string) string { return s + " Label" },
				OnChange:     func(s string) { changes = append(changes, s) },
			})
		})
	}, uitest.TestRootOpts{Width: 400, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify ARIA RoleTabList, RoleTab (Selected/Checked/PosInSet/SetSize/Controls), RoleTabPanel.
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected non-nil AccessTree")
	}
	var tabListFound bool
	var activeTabNode, disabledTabNode, activePanelNode uitest.AccessNode
	var panelCount int
	for _, n := range tree.Nodes {
		switch n.Role {
		case input.RoleTabList:
			tabListFound = true
			if n.Label != "Settings" || n.States&input.AccessHorizontal == 0 {
				t.Fatalf("unexpected RoleTabList node: %+v", n)
			}
		case input.RoleTab:
			if n.Label == "Overview Label" {
				activeTabNode = n
			} else if n.Label == "Billing Label" {
				disabledTabNode = n
			}
		case input.RoleTabPanel:
			panelCount++
			activePanelNode = n
		}
	}
	if !tabListFound {
		t.Fatal("missing RoleTabList in AccessTree")
	}
	if panelCount != 1 || activePanelNode.Label != "Overview Label" {
		t.Fatalf("expected 1 active RoleTabPanel 'Overview Label', got count=%d node=%+v", panelCount, activePanelNode)
	}
	if activeTabNode.States&(input.AccessSelected|input.AccessChecked) != (input.AccessSelected | input.AccessChecked) {
		t.Fatalf("active tab missing AccessSelected|AccessChecked: %+v", activeTabNode)
	}
	if activeTabNode.PosInSet != 1 || activeTabNode.SetSize != 4 {
		t.Fatalf("active tab PosInSet/SetSize = %d/%d, want 1/4", activeTabNode.PosInSet, activeTabNode.SetSize)
	}
	if !slices.Equal(activeTabNode.Controls, []uint64{activePanelNode.ID}) {
		t.Fatalf("active tab Controls = %v, want [%d]", activeTabNode.Controls, activePanelNode.ID)
	}
	if disabledTabNode.States&input.AccessDisabled == 0 {
		t.Fatalf("expected disabled tab to have AccessDisabled: %+v", disabledTabNode)
	}

	// ArrowRight from Overview (0) skips disabled Billing (1) -> selects Security (2).
	tabRefs[0].Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.Settle(60)
	if active.Peek() != "Security" {
		t.Fatalf("ArrowRight active = %q, want Security", active.Peek())
	}
	if !tabRefs[2].IsFocused(nil) {
		t.Fatal("expected focus to move to Security tab (index 2)")
	}

	// ArrowRight -> Audit (3), then Loop ArrowRight -> Overview (0).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.Settle(60)
	if active.Peek() != "Audit" {
		t.Fatalf("ArrowRight active = %q, want Audit", active.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.Settle(60)
	if active.Peek() != "Overview" {
		t.Fatalf("loop ArrowRight active = %q, want Overview", active.Peek())
	}

	// End -> Audit (3), Home -> Overview (0).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.Settle(60)
	if active.Peek() != "Audit" {
		t.Fatalf("End active = %q, want Audit", active.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.Settle(60)
	if active.Peek() != "Overview" {
		t.Fatalf("Home active = %q, want Overview", active.Peek())
	}

	// Typeahead "sec" -> Security.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyS, Timestamp: 100 * time.Millisecond})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyE, Timestamp: 150 * time.Millisecond})
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyC, Timestamp: 200 * time.Millisecond})
	tv.Settle(60)
	if active.Peek() != "Security" {
		t.Fatalf("Typeahead 'sec' active = %q, want Security", active.Peek())
	}

	// Switching tabs must NOT rebuild parent scope.
	if rootBuilds != 1 {
		t.Fatalf("tab switches rebuilt parent scope: rootBuilds=%d, want 1", rootBuilds)
	}
	if len(changes) == 0 {
		t.Fatal("expected OnChange callbacks on tab switches")
	}
}

func TestTabsVerticalManualActivationAndClick(t *testing.T) {
	t.Parallel()
	items := []string{"First", "Second", "Third"}
	active := ui.NewState("First")
	var tabRefs [3]*ui.Ref
	var focusedStates [3]bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		nav.Tabs(c, active, items, func(c *ui.Ctx, api nav.TabsAPI[string]) {
			api.TabList(c, func(renderTabs func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
				renderTabs(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
					tabRefs[st.Index] = ui.Use[ui.Ref](c)
					focusedStates[st.Index] = st.Focused
					h.Ref(tabRefs[st.Index]).Size(ui.Px(100), ui.Px(30))
				})
			})
			for _, item := range items {
				api.Panel(c, item, func(c *ui.Ctx, h ui.Node, _ nav.TabPanelState) {
					ui.Box(c).Size(ui.Px(100), ui.Px(40))
				})
			}
		}, nav.TabsOpts[string]{
			Orientation: focus.Vertical,
			Activation:  nav.TabManual,
		})
	}, uitest.TestRootOpts{Width: 240, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Verify RoleTabList has AccessVertical.
	if tree, _ := tv.Harness().AccessTree(); tree != nil {
		found := false
		for _, n := range tree.Nodes {
			if n.Role == input.RoleTabList && n.States&input.AccessVertical != 0 {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("expected RoleTabList with AccessVertical")
		}
	}

	// Focus First, press ArrowDown -> moves focus to Second without changing active.
	tabRefs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyDown})
	tv.StepFrame(16 * time.Millisecond)
	if !tabRefs[1].IsFocused(nil) {
		t.Fatal("ArrowDown in vertical Tabs did not move focus to Second")
	}
	if active.Peek() != "First" {
		t.Fatalf("TabManual ArrowDown changed active to %q, want First", active.Peek())
	}
	if !focusedStates[1] {
		t.Fatal("expected TabState.Focused == true for focused tab index 1")
	}

	// ArrowRight in vertical mode is ignored.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !tabRefs[1].IsFocused(nil) {
		t.Fatal("ArrowRight should not move focus in vertical Tabs")
	}

	// KeySpace activates Second in manual mode.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeySpace})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Second" {
		t.Fatalf("Space in TabManual active = %q, want Second", active.Peek())
	}

	// Clicking Third (y = 60..90) activates Third.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 75})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 75, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 40, Y: 75})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Third" {
		t.Fatalf("click in TabManual active = %q, want Third", active.Peek())
	}
}

func TestTabsKeepMountedAndPresenceTransition(t *testing.T) {
	t.Parallel()
	// Part 1: KeepMounted preserves inner panel state across tab switches.
	items := []string{"A", "B"}
	activeKM := ui.NewState("A")
	var panelCounters [2]*ui.State[int]

	tvKM, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(200), ui.Px(140)).Body(func() {
			nav.Tabs(c, activeKM, items, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(renderTabs func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
					renderTabs(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
						h.Size(ui.Px(80), ui.Px(30))
					})
				})
				for i, item := range items {
					idx := i
					api.Panel(c, item, func(c *ui.Ctx, h ui.Node, _ nav.TabPanelState) {
						cnt := ui.UseState(c, 0)
						panelCounters[idx] = cnt
						ui.Box(c).Size(ui.Px(160), ui.Px(60)).OnClick(func(*ui.InputEvent) {
							cnt.Set(cnt.Peek() + 1)
						})
					})
				}
			}, nav.TabsOpts[string]{KeepMounted: true})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView KeepMounted: %v", err)
	}
	defer tvKM.Close()
	tvKM.Harness().SetAccessibility(true)
	tvKM.StepFrame(0)

	// Click inside Panel A (y=50) to increment Panel A's local state.
	tvKM.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 50})
	tvKM.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 50, Clicks: 1})
	tvKM.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 40, Y: 50})
	tvKM.StepFrame(16 * time.Millisecond)
	if panelCounters[0].Peek() != 1 {
		t.Fatalf("Panel A counter = %d, want 1", panelCounters[0].Peek())
	}

	// Switch to B, verify only Panel B is in AccessTree, click Panel B at y=50, switch back to A.
	activeKM.Set("B")
	tvKM.StepFrame(16 * time.Millisecond)
	if tree, _ := tvKM.Harness().AccessTree(); tree != nil {
		var panels []string
		for _, n := range tree.Nodes {
			if n.Role == input.RoleTabPanel {
				panels = append(panels, n.Label)
			}
		}
		if !slices.Equal(panels, []string{"B"}) {
			t.Fatalf("KeepMounted active B RoleTabPanels = %v, want [B]", panels)
		}
	}
	tvKM.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 40, Y: 50})
	tvKM.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 40, Y: 50, Clicks: 1})
	tvKM.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 40, Y: 50})
	tvKM.StepFrame(16 * time.Millisecond)
	if panelCounters[1].Peek() != 1 {
		t.Fatalf("Panel B counter = %d, want 1", panelCounters[1].Peek())
	}

	activeKM.Set("A")
	tvKM.StepFrame(16 * time.Millisecond)
	if panelCounters[0].Peek() != 1 || panelCounters[1].Peek() != 1 {
		t.Fatalf("KeepMounted lost state: A=%d B=%d", panelCounters[0].Peek(), panelCounters[1].Peek())
	}

	// Part 2: Non-KeepMounted with Transition animates exit via ChannelBank and unmounts on settle.
	activeTr := ui.NewState("One")
	var lastExiting bool
	var lastProg ui.Channel
	tvTr, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(200), ui.Px(140)).Body(func() {
			nav.Tabs(c, activeTr, []string{"One", "Two"}, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(renderTabs func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
					renderTabs(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
						h.Size(ui.Px(80), ui.Px(30))
					})
				})
				for _, item := range []string{"One", "Two"} {
					api.Panel(c, item, func(c *ui.Ctx, h ui.Node, st nav.TabPanelState) {
						h.Bind().Opacity(st.Progress)
						if item == "One" {
							lastExiting = st.Exiting
							lastProg = st.Progress
						}
						ui.Box(c).Size(ui.Px(160), ui.Px(60))
					})
				}
			}, nav.TabsOpts[string]{
				Transition: ui.TransitionSpec{Duration: 150 * time.Millisecond},
			})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView Transition: %v", err)
	}
	defer tvTr.Close()
	tvTr.StepFrame(0)
	if n := uibridge.Surface(tvTr.Root()).ChannelBank().ActiveChannelCount; n != 0 {
		t.Fatalf("initial Tabs transition ActiveChannelCount = %d, want 0", n)
	}
	activeTr.Set("Two")
	tvTr.StepFrame(16 * time.Millisecond)
	if !lastExiting {
		t.Fatalf("expected One Exiting=true during switch to Two, prog=%v", lastProg.Value())
	}
	if n := uibridge.Surface(tvTr.Root()).ChannelBank().ActiveChannelCount; n == 0 {
		t.Fatal("expected active ChannelBank channels during Tabs panel switch")
	}
	tvTr.Settle(60)
	if n := uibridge.Surface(tvTr.Root()).ChannelBank().ActiveChannelCount; n != 0 {
		t.Fatalf("after settle Tabs ActiveChannelCount = %d, want 0", n)
	}
}

func TestToolbarHeterogeneousRovingAndSeparatorARIA(t *testing.T) {
	t.Parallel()
	boldClicks := 0
	customClicks := 0
	var rBold, rItalic, rCustom *ui.Ref
	var kRoot, kSibling ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(360), ui.Px(120)).Body(func() {
			tb := nav.Toolbar(c, func(tb *nav.ToolbarScope) {
				rBold = ui.Use[ui.Ref](c)
				tb.Item(control.Button(c, func() { boldClicks++ })).Ref(rBold).Size(ui.Px(60), ui.Px(30))

				// Disabled button must be skipped by roving navigation.
				tb.Item(control.Button(c, nil, control.ButtonOpts{Disabled: true}), true).Size(ui.Px(60), ui.Px(30))

				rItalic = ui.Use[ui.Ref](c)
				tb.Item(control.Button(c, func() {})).Ref(rItalic).Size(ui.Px(60), ui.Px(30))

				tb.Separator(c).Size(ui.Px(1), ui.Px(20))

				rCustom = ui.Use[ui.Ref](c)
				tb.Item(ui.Box(c).OnClick(func(*ui.InputEvent) { customClicks++ })).Ref(rCustom).Size(ui.Px(60), ui.Px(30))
			}, nav.ToolbarOpts{
				Label: "Formatting",
			}).Gap(4).PadAll(4)
			kRoot = tb.Key()

			// Sibling after Toolbar must not inherit Toolbar's key.
			sib := ui.Box(c).Size(ui.Px(40), ui.Px(20))
			kSibling = sib.Key()
		})
	}, uitest.TestRootOpts{Width: 360, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if kRoot == 0 || kRoot == kSibling {
		t.Fatalf("expected non-zero distinct toolbar root key, got root=%d sibling=%d", kRoot, kSibling)
	}

	// Verify RoleToolbar (AccessHorizontal) + RoleSeparator (AccessVertical).
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	var toolbarFound, sepFound bool
	for _, n := range tree.Nodes {
		if n.Role == input.RoleToolbar && n.Label == "Formatting" && n.States&input.AccessHorizontal != 0 {
			toolbarFound = true
		}
		if n.Role == input.RoleSeparator && n.States&input.AccessVertical != 0 {
			sepFound = true
		}
	}
	if !toolbarFound || !sepFound {
		t.Fatalf("expected RoleToolbar(Horizontal) & RoleSeparator(Vertical): toolbar=%v sep=%v", toolbarFound, sepFound)
	}

	// Focus bold, verify kit.Button Enter works.
	rBold.Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	if boldClicks != 1 {
		t.Fatalf("boldClicks = %d, want 1", boldClicks)
	}

	// ArrowRight skips disabledBtn -> italic; ArrowRight skips separator -> custom; ArrowRight loops -> bold.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !rItalic.IsFocused(nil) {
		t.Fatal("ArrowRight from bold did not focus italic (skipping disabled)")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !rCustom.IsFocused(nil) {
		t.Fatal("ArrowRight from italic did not focus custom (skipping separator)")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyRight})
	tv.StepFrame(16 * time.Millisecond)
	if !rBold.IsFocused(nil) {
		t.Fatal("Loop ArrowRight from custom did not wrap to bold")
	}

	// End -> custom; Home -> bold; ArrowLeft wraps -> custom.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.StepFrame(16 * time.Millisecond)
	if !rCustom.IsFocused(nil) {
		t.Fatal("End did not focus custom")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.StepFrame(16 * time.Millisecond)
	if !rBold.IsFocused(nil) {
		t.Fatal("Home did not focus bold")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if !rCustom.IsFocused(nil) {
		t.Fatal("Loop ArrowLeft from bold did not wrap to custom")
	}

	// Clicking custom box fires its OnClick handler.
	// Layout x: padLeft(4) + bold(60) + gap(4) + disabled(60) + gap(4) + italic(60) + gap(4) + sep(1) + gap(4) = 201..261, y=4..34.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 220, Y: 18})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 220, Y: 18, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 220, Y: 18})
	tv.StepFrame(16 * time.Millisecond)
	if customClicks != 1 {
		t.Fatalf("customClicks = %d, want 1", customClicks)
	}

	// Vertical toolbar + horizontal separator ARIA check.
	tvV, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		nav.Toolbar(c, func(tb *nav.ToolbarScope) {
			tb.Item(ui.Box(c)).Size(ui.Px(30), ui.Px(30))
			tb.Separator(c).Size(ui.Px(20), ui.Px(1))
			tb.Item(ui.Box(c)).Size(ui.Px(30), ui.Px(30))
		}, nav.ToolbarOpts{Orientation: focus.Vertical, Label: "Tools"})
	}, uitest.TestRootOpts{Width: 100, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView vertical toolbar: %v", err)
	}
	defer tvV.Close()
	tvV.Harness().SetAccessibility(true)
	tvV.StepFrame(0)

	if treeV, _ := tvV.Harness().AccessTree(); treeV != nil {
		var tbV, sepH bool
		for _, n := range treeV.Nodes {
			if n.Role == input.RoleToolbar && n.States&input.AccessVertical != 0 {
				tbV = true
			}
			if n.Role == input.RoleSeparator && n.States&input.AccessHorizontal != 0 {
				sepH = true
			}
		}
		if !tbV || !sepH {
			t.Fatalf("expected RoleToolbar(Vertical) & RoleSeparator(Horizontal): tb=%v sep=%v", tbV, sepH)
		}
	}
}

func TestBreadcrumbCurrentPageSeparatorsNavigationAndZeroRootLeak(t *testing.T) {
	t.Parallel()
	crumbs := []string{"Home", "Projects", "Etch"}
	sepCalls := 0
	var navCalls []string
	var itemRefs [3]*ui.Ref
	var bcKey, nextSibKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		sepCalls = 0
		ui.Col(c).Size(ui.Px(320), ui.Px(100)).Body(func() {
			bc := nav.Breadcrumb(c, crumbs, func(c *ui.Ctx, h ui.Node, item string, st nav.BreadcrumbItemState) {
				itemRefs[st.Index] = ui.Use[ui.Ref](c)
				h.Ref(itemRefs[st.Index]).Size(ui.Px(70), ui.Px(24)).Body(func() {
					ui.Text(c, item, text.Style{Size: 12})
				})
			}, nav.BreadcrumbOpts[string]{
				OnNavigate: func(item string, idx int) {
					navCalls = append(navCalls, item)
				},
				RenderSeparator: func(c *ui.Ctx, idx int) {
					sepCalls++
					ui.Text(c, "/", text.Style{Size: 12})
				},
			})
			bcKey = bc.Key()

			// Sibling after Breadcrumb must not leak Breadcrumb's key.
			sib := ui.Box(c).Size(ui.Px(20), ui.Px(20))
			nextSibKey = sib.Key()
		})
	}, uitest.TestRootOpts{Width: 320, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	if sepCalls != len(crumbs)-1 {
		t.Fatalf("separator render count = %d, want %d", sepCalls, len(crumbs)-1)
	}
	if bcKey == 0 || bcKey == nextSibKey {
		t.Fatalf("unexpected bcKey=%d nextSibKey=%d", bcKey, nextSibKey)
	}

	// Verify ARIA: RoleNavigation("Breadcrumb"), RoleLink on items, CurrentPage on last item only.
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("expected AccessTree")
	}
	var navFound bool
	var links []uitest.AccessNode
	for _, n := range tree.Nodes {
		if n.Role == input.RoleNavigation && n.Label == "Breadcrumb" {
			navFound = true
		}
		if n.Role == input.RoleLink {
			links = append(links, n)
		}
	}
	if !navFound {
		t.Fatal("expected RoleNavigation with default Label 'Breadcrumb'")
	}
	if len(links) != 3 {
		t.Fatalf("expected 3 RoleLink nodes, got %d", len(links))
	}
	if links[0].Current != input.CurrentNone || links[1].Current != input.CurrentNone || links[2].Current != input.CurrentPage {
		t.Fatalf("unexpected Current values: %v, %v, %v", links[0].Current, links[1].Current, links[2].Current)
	}

	// Click "Home" (x=20, y=12) -> navigates to "Home".
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 12})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 20, Y: 12, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 20, Y: 12})
	tv.StepFrame(16 * time.Millisecond)

	// Focus "Projects" and press Enter -> navigates to "Projects".
	itemRefs[1].Focus()
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnter})
	tv.StepFrame(16 * time.Millisecond)

	// Clicking last item "Etch" (CurrentPage) must NOT trigger OnNavigate.
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 180, Y: 12})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 180, Y: 12, Clicks: 1})
	tv.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 180, Y: 12})
	tv.StepFrame(16 * time.Millisecond)

	if !slices.Equal(navCalls, []string{"Home", "Projects"}) {
		t.Fatalf("navCalls = %v, want [Home Projects]", navCalls)
	}

	// Disabled non-last item must not navigate, and single-item trail emits 0 separators.
	disSepCalls := 0
	disNavCalls := 0
	tvDis, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		disSepCalls = 0
		ui.Col(c).Size(ui.Px(200), ui.Px(80)).Body(func() {
			nav.Breadcrumb(c, []string{"Locked", "Current"}, func(c *ui.Ctx, h ui.Node, item string, st nav.BreadcrumbItemState) {
				h.Size(ui.Px(80), ui.Px(24))
			}, nav.BreadcrumbOpts[string]{
				Label:        "Path",
				ItemDisabled: func(s string) bool { return s == "Locked" },
				OnNavigate:   func(string, int) { disNavCalls++ },
			})
			nav.Breadcrumb(c, []string{"Only"}, func(c *ui.Ctx, h ui.Node, item string, st nav.BreadcrumbItemState) {
				h.Size(ui.Px(80), ui.Px(24))
			}, nav.BreadcrumbOpts[string]{
				RenderSeparator: func(*ui.Ctx, int) { disSepCalls++ },
			})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView disabled breadcrumb: %v", err)
	}
	defer tvDis.Close()
	tvDis.StepFrame(0)
	tvDis.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 20, Y: 12})
	tvDis.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 20, Y: 12, Clicks: 1})
	tvDis.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 20, Y: 12})
	tvDis.StepFrame(16 * time.Millisecond)
	if disNavCalls != 0 || disSepCalls != 0 {
		t.Fatalf("expected 0 disabled nav calls and 0 single-item separators, got nav=%d sep=%d", disNavCalls, disSepCalls)
	}
}

func TestToolbarPreservesDisabledIsolatesRovingContextAndDirRTL(t *testing.T) {
	t.Parallel()
	rootBuilds := 0
	disabledClicks := 0
	var rFirst, rDis, rLast *ui.Ref
	var sawCurrentOutside, sawCurrentInside bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		rootBuilds++
		sawCurrentOutside = nav.CurrentToolbar(c) != nil
		ui.Col(c).Size(ui.Px(300), ui.Px(80)).Body(func() {
			nav.Toolbar(c, func(tb *nav.ToolbarScope) {
				sawCurrentInside = nav.CurrentToolbar(c) == tb

				rFirst = ui.Use[ui.Ref](c)
				// Reusable widget auto-registers via nav.RegisterToolbarItem without taking tb!
				nav.RegisterToolbarItem(c, control.Button(c, func() {})).Ref(rFirst).Size(ui.Px(60), ui.Px(28)).TestID("tb-first")

				// Pre-disabled Button passed to tb.Item(btn) WITHOUT repeating disabled=true
				// must stay disabled and be skipped by roving arrows!
				rDis = ui.Use[ui.Ref](c)
				tb.Item(control.Button(c, func() { disabledClicks++ }, control.ButtonOpts{
					Label:    "DisabledBtn",
					Disabled: true,
				})).Ref(rDis).Size(ui.Px(60), ui.Px(28)).TestID("tb-dis")

				rLast = ui.Use[ui.Ref](c)
				nav.RegisterToolbarItem(c, control.Button(c, func() {})).Ref(rLast).Size(ui.Px(60), ui.Px(28)).TestID("tb-last")
			}, nav.ToolbarOpts{Label: "Tools"})
		})
	}, uitest.TestRootOpts{Width: 300, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if sawCurrentOutside || !sawCurrentInside {
		t.Fatalf("CurrentToolbar: outside=%v inside=%v, want false, true", sawCurrentOutside, sawCurrentInside)
	}

	// Clicking the disabled button must not trigger onClick (it was NOT silently re-enabled!).
	tv.ClickTestID(t, "tb-dis")
	if disabledClicks != 0 {
		t.Fatalf("ToolbarScope.Item re-enabled disabled button: clicks=%d", disabledClicks)
	}

	// Roving ArrowRight skips tb-dis -> lands on rLast without rebuilding parent scope!
	baseBuilds := rootBuilds
	rFirst.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyRight)
	if !rLast.IsFocused(nil) {
		t.Fatal("expected ArrowRight to skip pre-disabled button and focus rLast")
	}
	if rootBuilds != baseBuilds {
		t.Fatalf("Toolbar roving arrow press rebuilt parent scope: %d -> %d", baseBuilds, rootBuilds)
	}

	// Inheriting Env.RightToLeft via Dir: ui.DirAuto reverses Left/Right arrows!
	tv.SetRTL(true)
	rFirst.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.PressKey(input.KeyLeft) // In RTL, ArrowLeft advances forward -> rLast
	if !rLast.IsFocused(nil) {
		t.Fatal("expected RTL ArrowLeft (inherited from Env.RightToLeft via DirAuto) to advance to rLast")
	}
	tv.AssertNoDevWarnings(t)
}

func TestTabsPointerClickQuietFocusPreserveFocusKeyboardAndAccessPress(t *testing.T) {
	t.Parallel()
	normItems := []string{"TabA", "TabB", "TabC"}
	presItems := []string{"PTabA", "PTabB"}
	normActive := ui.NewState("TabA")
	presActive := ui.NewState("PTabA")
	var editorRef *ui.Ref
	var normRefs [3]*ui.Ref
	var presRefs [2]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(360), ui.Px(160)).Gap(8).Body(func() {
			nav.Tabs(c, normActive, normItems, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(renderTabs func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
					renderTabs(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
						normRefs[st.Index] = ui.Use[ui.Ref](c)
						h.Ref(normRefs[st.Index]).Size(ui.Px(80), ui.Px(28)).Body(func() {
							ui.Text(c, item, text.Style{Size: 12})
						})
					})
				}).Gap(4)
			}, nav.TabsOpts[string]{
				Label:      "Normal Tabs",
				ItemTestID: func(s string) string { return "tab-" + s },
			})

			editorRef = ui.Use[ui.Ref](c)
			ui.Box(c).Ref(editorRef).Focusable().Size(ui.Px(120), ui.Px(28)).TestID("tabs-editor")

			nav.Tabs(c, presActive, presItems, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(renderTabs func(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState))) {
					renderTabs(func(c *ui.Ctx, h ui.Node, item string, st nav.TabState) {
						presRefs[st.Index] = ui.Use[ui.Ref](c)
						h.Ref(presRefs[st.Index]).PreserveFocus().Size(ui.Px(80), ui.Px(28)).Body(func() {
							ui.Text(c, item, text.Style{Size: 12})
						})
					})
				}).Gap(4)
			}, nav.TabsOpts[string]{
				Label:      "PreserveFocus Tabs",
				ItemTestID: func(s string) string { return "tab-" + s },
			})
		})
	}, uitest.TestRootOpts{Width: 360, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// 1. Clicking a normal tab focuses it quietly (IsFocusVisible == false).
	tv.ClickTestID(t, "tab-TabB")
	if normActive.Peek() != "TabB" || !normRefs[1].IsFocused(nil) || normRefs[1].IsFocusVisible(nil) {
		t.Fatalf("normal tab click: active=%q focused=%v visible=%v, want TabB/true/false",
			normActive.Peek(), normRefs[1].IsFocused(nil), normRefs[1].IsFocusVisible(nil))
	}

	// 2. ArrowRight from quietly focused tab sets IsFocusVisible == true.
	tv.PressKey(input.KeyRight)
	if normActive.Peek() != "TabC" || !normRefs[2].IsFocused(nil) || !normRefs[2].IsFocusVisible(nil) {
		t.Fatalf("ArrowRight tab: active=%q focused=%v visible=%v, want TabC/true/true",
			normActive.Peek(), normRefs[2].IsFocused(nil), normRefs[2].IsFocusVisible(nil))
	}

	// 3. PreserveFocus tab click updates selection & roving index without stealing focus.
	editorRef.Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.ClickTestID(t, "tab-PTabB")
	if presActive.Peek() != "PTabB" {
		t.Fatalf("PreserveFocus tab click active = %q, want PTabB", presActive.Peek())
	}
	if !editorRef.IsFocused(nil) || presRefs[1].IsFocused(nil) || presRefs[1].IsFocusVisible(nil) {
		t.Fatalf("PreserveFocus tab click stole focus: editor=%v tab=%v visible=%v",
			editorRef.IsFocused(nil), presRefs[1].IsFocused(nil), presRefs[1].IsFocusVisible(nil))
	}

	// 4. Tab from editor lands on active PreserveFocus tab (PTabB) with visible focus ring.
	tv.Tab(false)
	if !presRefs[1].IsFocused(nil) || !presRefs[1].IsFocusVisible(nil) {
		t.Fatalf("Tab into PreserveFocus Tabs: focused=%v visible=%v, want true/true",
			presRefs[1].IsFocused(nil), presRefs[1].IsFocusVisible(nil))
	}

	// 5. Accessibility AccessPress selects and sets IsFocusVisible == true.
	tabAAX := tv.MustFindByTestID(t, "tab-TabA")
	tv.DispatchAccessAction(tabAAX.ID, input.AccessPress)
	if normActive.Peek() != "TabA" || !normRefs[0].IsFocused(nil) || !normRefs[0].IsFocusVisible(nil) {
		t.Fatalf("AccessPress on tab: active=%q focused=%v visible=%v, want TabA/true/true",
			normActive.Peek(), normRefs[0].IsFocused(nil), normRefs[0].IsFocusVisible(nil))
	}
	tv.AssertNoDevWarnings(t)
}
