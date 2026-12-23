package nav_test

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

// KIT-01 & KIT-07: Toolbar deduplicates child-scope item rebuilds, syncs roving
// active index on focus, preserves scoped controls (ToggleButton) across toggles
// via ui extAttach, and avoids rebuilding parent scopes on roving arrow presses.
func TestToolbarChildScopeDedupFocusSyncAndScopedControl(t *testing.T) {
	t.Parallel()
	childTick := ui.NewState(0)
	bold := ui.NewState(false)
	parentBuilds := 0
	childBuilds := 0
	var btnRefs [3]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		parentBuilds++
		nav.Toolbar(c, func(tb *nav.ToolbarScope) {
			b0 := tb.Item(control.Button(c, func() {}, control.ButtonOpts{Label: "Cut"}))
			btnRefs[0] = ui.Use[ui.Ref](c)
			b0.Ref(btnRefs[0]).Size(ui.Px(60), ui.Px(28))

			ui.Scope(c, func(sc *ui.Ctx) {
				childBuilds++
				_ = childTick.Get(sc)
				b1 := tb.Item(control.ToggleButton(sc, bold, func(c *ui.Ctx, h ui.Node, on bool) {
					h.Size(ui.Px(60), ui.Px(28)).Body(func() {
						ui.Text(c, "Bold", text.Style{Size: 12})
					})
				}, control.ToggleButtonOpts{Label: "Bold"}))
				btnRefs[1] = ui.Use[ui.Ref](sc)
				b1.Ref(btnRefs[1])
			})

			b2 := tb.Item(control.Button(c, func() {}, control.ButtonOpts{Label: "Copy"}))
			btnRefs[2] = ui.Use[ui.Ref](c)
			b2.Ref(btnRefs[2]).Size(ui.Px(60), ui.Px(28))
		}, nav.ToolbarOpts{Label: "Format"}).Size(ui.Px(220), ui.Px(32))
	}, uitest.TestRootOpts{Width: 260, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Rebuild child scope repeatedly -> must NOT append duplicate toolbar entries.
	for i := 1; i <= 4; i++ {
		childTick.Set(i)
		tv.StepFrame(16 * time.Millisecond)
	}
	// Toggle Bold inside its private scope -> Toolbar wiring (Ref/OnFocus/TabIndex) must survive (KIT-01).
	bold.Set(true)
	tv.StepFrame(16 * time.Millisecond)

	parentBefore := parentBuilds
	childBefore := childBuilds

	// Focus item 2 directly (e.g., pointer focus) -> roving active index must sync to 2,
	// so ArrowLeft moves cleanly to 1 and ArrowLeft again moves cleanly to 0 (no phantom entries).
	btnRefs[2].Focus()
	tv.StepFrame(16 * time.Millisecond)

	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if !btnRefs[1].IsFocused(nil) {
		t.Fatal("expected ArrowLeft from item 2 to focus item 1 (Bold)")
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if !btnRefs[0].IsFocused(nil) {
		t.Fatal("expected ArrowLeft from item 1 to focus item 0 (Cut)")
	}
	// Roving arrow presses must NOT trigger parent or child scope rebuild storms!
	if parentBuilds != parentBefore || childBuilds != childBefore {
		t.Fatalf("roving arrows rebuilt scopes: parent %d->%d child %d->%d", parentBefore, parentBuilds, childBefore, childBuilds)
	}
}

// KIT-14: Tabs and Segmented preserve per-item retained state on prepend via ItemKey,
// and Tabs wires ARIA Controls symmetrically even when Panel renders before TabList.
func TestTabsPanelBeforeTabListAndItemKeyIdentity(t *testing.T) {
	t.Parallel()
	type tabItem struct {
		ID    string
		Title string
	}
	itemsState := ui.NewState([]tabItem{{ID: "a", Title: "Alpha"}, {ID: "b", Title: "Beta"}})
	active := ui.NewState(tabItem{ID: "a", Title: "Alpha"})
	var alphaToken *int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := itemsState.Get(c)
		ui.Col(c).Size(ui.Px(300), ui.Px(160)).Body(func() {
			nav.Tabs(c, active, items, func(c *ui.Ctx, api nav.TabsAPI[tabItem]) {
				// Bottom-tab layout: Panels rendered BEFORE TabList.
				for _, it := range items {
					api.Panel(c, it, func(c *ui.Ctx, h ui.Node, _ nav.TabPanelState) {
						tok := ui.Use(c, func(p *int) { *p = 42 })
						if it.ID == "a" {
							alphaToken = tok
						}
						h.Size(ui.Px(280), ui.Px(60)).Body(func() {
							ui.Text(c, it.Title, text.Style{Size: 13})
						})
					})
				}
				api.TabList(c, func(render func(func(c *ui.Ctx, h ui.Node, it tabItem, st nav.TabState))) {
					render(func(c *ui.Ctx, h ui.Node, it tabItem, _ nav.TabState) {
						h.Size(ui.Px(80), ui.Px(28)).Body(func() {
							ui.Text(c, it.Title, text.Style{Size: 13})
						})
					})
				})
			}, nav.TabsOpts[tabItem]{
				ItemKey:   func(it tabItem) string { return it.ID },
				ItemLabel: func(it tabItem) string { return it.Title },
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	// Verify Tab "Alpha" has ARIA Controls pointing to Panel "Alpha" even though Panel rendered first.
	tree, _ := tv.Harness().AccessTree()
	var tabID, panelID uint64
	var tabControls []uint64
	for _, n := range tree.Nodes {
		if n.Role == input.RoleTab && n.Label == "Alpha" {
			tabID = n.ID
			tabControls = n.Controls
		}
		if n.Role == input.RoleTabPanel && n.Label == "Alpha" {
			panelID = n.ID
		}
	}
	if tabID == 0 || panelID == 0 || len(tabControls) != 1 || tabControls[0] != panelID {
		t.Fatalf("Tabs Panel-before-TabList missing Controls: tab=%d panel=%d controls=%v", tabID, panelID, tabControls)
	}

	// Mutate retained state in Alpha's panel, then prepend a new tab "Zero".
	*alphaToken = 99
	itemsState.Set([]tabItem{{ID: "z", Title: "Zero"}, {ID: "a", Title: "Alpha"}, {ID: "b", Title: "Beta"}})
	tv.StepFrame(16 * time.Millisecond)
	if *alphaToken != 99 {
		t.Fatalf("Alpha panel lost retained ui.Use state on prepend: got %d want 99", *alphaToken)
	}
}

// KIT-15: Tabs and Segmented fail fast when T is a struct with an `any` field and ItemKey is nil.
func TestNavStrictComparabilityRejectsInterfaceField(t *testing.T) {
	t.Parallel()
	type badItem struct {
		ID   string
		Meta any
	}
	assertPanics := func(name string, build func(c *ui.Ctx)) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic for struct with any field and nil ItemKey", name)
			}
		}()
		tv, err := uitest.NewTestRoot(build, uitest.TestRootOpts{Width: 200, Height: 100, Scale: 1, Backend: "software"})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(0)
	}

	assertPanics("Tabs", func(c *ui.Ctx) {
		nav.Tabs(c, nil, []badItem{{ID: "a", Meta: []int{1}}}, func(c *ui.Ctx, api nav.TabsAPI[badItem]) {})
	})
	assertPanics("Segmented", func(c *ui.Ctx) {
		nav.Segmented(c, nil, []badItem{{ID: "a", Meta: []int{1}}}, nil)
	})
}

// KIT-18: Dir: ui.DirRTL applies visual RTL layout direction matching RTL arrow keys
// across Tabs, Segmented, and Toolbar, and ancestor .Dir(ui.DirRTL) is honored on DirAuto.
func TestNavDirRTLVisualMatchesArrowKeys(t *testing.T) {
	t.Parallel()
	active := ui.NewState("First")
	var bounds [2]geom.RectF
	var refs [2]*ui.Ref

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Dir(ui.DirRTL).Size(ui.Px(240), ui.Px(100)).Body(func() {
			nav.Segmented(c, active, []string{"First", "Second"}, func(c *ui.Ctx, p nav.SegmentedParts[string]) {
				p.Root.Size(ui.Px(200), ui.Px(32))
				p.RenderItems(func(c *ui.Ctx, h ui.Node, item string, st nav.SegmentedItemState) {
					refs[st.Index] = ui.Use[ui.Ref](c)
					h.Ref(refs[st.Index]).Size(ui.Px(100), ui.Px(32)).OnLayout(func(b, _ geom.RectF) {
						bounds[st.Index] = b
					})
				})
			})
		})
	}, uitest.TestRootOpts{Width: 260, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Under ancestor .Dir(ui.DirRTL), item 0 ("First") sits to the RIGHT of item 1 ("Second").
	if bounds[0].X <= bounds[1].X {
		t.Fatalf("expected RTL visual layout First.X > Second.X, got First=%+v Second=%+v", bounds[0], bounds[1])
	}
	// ArrowLeft moves visually left: First (0) -> Second (1).
	refs[0].Focus()
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if active.Peek() != "Second" {
		t.Fatalf("expected ArrowLeft under ancestor DirRTL to select Second, got %q", active.Peek())
	}
}

func TestNavExplicitDirRTLAppliesLayoutDirection(t *testing.T) {
	t.Parallel()
	var tabBounds [2]geom.RectF
	var tbBounds [2]geom.RectF
	active := ui.NewState("One")

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(240), ui.Px(120)).Body(func() {
			nav.Tabs(c, active, []string{"One", "Two"}, func(c *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(c, func(render func(func(c *ui.Ctx, h ui.Node, s string, st nav.TabState))) {
					render(func(c *ui.Ctx, h ui.Node, s string, st nav.TabState) {
						h.Size(ui.Px(100), ui.Px(28)).OnLayout(func(b, _ geom.RectF) { tabBounds[st.Index] = b })
					})
				}).Size(ui.Px(200), ui.Px(28))
			}, nav.TabsOpts[string]{Dir: ui.DirRTL})

			nav.Toolbar(c, func(tb *nav.ToolbarScope) {
				tb.Item(control.Button(c, func() {})).Size(ui.Px(100), ui.Px(28)).OnLayout(func(b, _ geom.RectF) { tbBounds[0] = b })
				tb.Item(control.Button(c, func() {})).Size(ui.Px(100), ui.Px(28)).OnLayout(func(b, _ geom.RectF) { tbBounds[1] = b })
			}, nav.ToolbarOpts{Orientation: focus.Horizontal, Dir: ui.DirRTL}).Size(ui.Px(200), ui.Px(28))
		})
	}, uitest.TestRootOpts{Width: 260, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if tabBounds[0].X <= tabBounds[1].X {
		t.Fatalf("Tabs Dir:DirRTL did not apply visual RTL: %+v vs %+v", tabBounds[0], tabBounds[1])
	}
	if tbBounds[0].X <= tbBounds[1].X {
		t.Fatalf("Toolbar Dir:DirRTL did not apply visual RTL: %+v vs %+v", tbBounds[0], tbBounds[1])
	}
}
