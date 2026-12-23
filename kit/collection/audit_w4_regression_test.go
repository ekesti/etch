package collection_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestKITEDIT10TagInputPreservesTextInputAccess(t *testing.T) {
	t.Parallel()
	tags := ui.NewState([]string{"go"})
	draft := ui.NewState("hello")

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(300), ui.Px(80)).Body(func() {
			collection.TagInput(c, collection.TagInputOpts{
				Tags:        tags,
				Draft:       draft,
				Label:       "Labels",
				Style:       text.Style{Size: 13},
				Suggestions: []string{"golang", "rust", "zig"},
			}).Size(ui.Px(280), ui.Px(32))
		})
	}, uitest.TestRootOpts{Width: 320, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.SetAccessibility(true)
	tv.StepFrame(0)

	var comboID uint64
	tree := tv.AccessTree()
	for _, n := range tree.Nodes {
		if n.Role == input.RoleComboBox && n.Label == "Labels" {
			comboID = n.ID
			if n.Actions&input.ActionSetValue == 0 {
				t.Fatalf("expected TagInput RoleComboBox to preserve ActionSetValue, got actions=%v", n.Actions)
			}
			break
		}
	}
	if comboID == 0 {
		t.Fatal("expected TagInput RoleComboBox node")
	}

	// AccessSetValue and AccessSelectText must work through TagInput's preserved OnAction.
	tv.SendEvent(uitest.Event{Kind: uitest.AccessAction, ID: comboID, Action: input.AccessSetValue, Text: "rust"})
	tv.StepFrame(16 * time.Millisecond)
	if draft.Peek() != "rust" {
		t.Fatalf("after AccessSetValue draft = %q, want rust", draft.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.AccessAction, ID: comboID, Action: input.AccessSelectText, From: 1, To: 3})
	tv.StepFrame(16 * time.Millisecond)
	for _, n := range tv.AccessTree().Nodes {
		if n.ID == comboID {
			if n.SelStart != 1 || n.SelEnd != 3 {
				t.Fatalf("expected SelStart=1 SelEnd=3 after AccessSelectText, got %d..%d", n.SelStart, n.SelEnd)
			}
		}
	}
	tv.AssertNoDevWarnings(t)
}

func TestKITEDIT11StableKeysTableColumnsAndVirtualizedTreeFocus(t *testing.T) {
	t.Parallel()

	// 1. Prepending in Listbox must NOT remount existing items; duplicates emit no dev warnings.
	listItems := ui.NewState([]string{"alpha", "beta", "alpha"})
	mounts := make(map[string]int)
	tvList, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := listItems.Get(c)
		collection.Listbox(c, nil, items, func(c *ui.Ctx, h ui.Node, item string, _ collection.ListboxItemState) {
			ui.Use(c, func(m *bool) {
				*m = true
				mounts[item]++
			})
			h.Size(ui.Px(180), ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 13}) })
		})
	}, uitest.TestRootOpts{Width: 220, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot list: %v", err)
	}
	defer tvList.Close()
	tvList.StepFrame(0)
	if mounts["beta"] != 1 {
		t.Fatalf("initial beta mounts = %d, want 1", mounts["beta"])
	}
	listItems.Set([]string{"prepended", "alpha", "beta", "alpha"})
	tvList.StepFrame(16 * time.Millisecond)
	if mounts["beta"] != 1 {
		t.Fatalf("prepending remounted beta: mounts=%d, want 1", mounts["beta"])
	}
	tvList.AssertNoDevWarnings(t)

	// 2. Table column widths survive column prepend & reorder via stable col.ID.
	colsState := ui.NewState([]collection.TableColumn{
		{ID: "a", Label: "A", Width: 100, Resizable: true},
		{ID: "b", Label: "B", Width: 120, Resizable: true},
	})
	rows := []string{"r1", "r2"}
	tblState := collection.NewTableState(colsState.Peek(), focus.SelectionSingle)
	tvTbl, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cols := colsState.Get(c)
		collection.Table(c, rows, cols, tblState,
			func(c *ui.Ctx, p collection.TableHeaderCellParts) {
				p.Handle.Size(ui.Fill, ui.Px(24)).Body(func() {
					ui.Text(c, p.Column.Label, text.Style{Size: 12})
					p.ResizeHandle.Size(ui.Px(6), ui.Px(24))
				})
			},
			func(c *ui.Ctx, p collection.TableCellParts[string]) {
				p.Handle.Size(ui.Fill, ui.Px(24))
			},
		).Size(ui.Px(400), ui.Px(120))
	}, uitest.TestRootOpts{Width: 420, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot table: %v", err)
	}
	defer tvTbl.Close()
	tvTbl.StepFrame(0)

	// Drag column "b" resize handle (at x = 100 + 120 - 3 = 217) by +50 -> width 170.
	tvTbl.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: 217, Y: 12, Clicks: 1})
	tvTbl.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 267, Y: 12})
	tvTbl.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: 267, Y: 12})
	tvTbl.StepFrame(16 * time.Millisecond)
	if w := tblState.ColWidths(); w[1] != 170 {
		t.Fatalf("after drag col b width = %v, want 170", w)
	}

	// Prepend "z" and reorder to [z, b, a] -> widths must follow IDs: [80, 170, 100].
	colsState.Set([]collection.TableColumn{
		{ID: "z", Label: "Z", Width: 80, Resizable: true},
		{ID: "b", Label: "B", Width: 120, Resizable: true},
		{ID: "a", Label: "A", Width: 100, Resizable: true},
	})
	tvTbl.StepFrame(16 * time.Millisecond)
	if w := tblState.ColWidths(); !slices.Equal(w, []float32{80, 170, 100}) {
		t.Fatalf("after column prepend+reorder ColWidths = %v, want [80 170 100]", w)
	}
	tvTbl.AssertNoDevWarnings(t)

	// 3. Virtualized TreeView preserves keyboard focus when ancestor above focused node expands.
	roots := []string{"FolderA", "FolderB", "FolderC"}
	children := map[string][]string{
		"FolderA": {"A1", "A2", "A3", "A4"},
	}
	treeState := collection.NewTreeState[string](focus.SelectionSingle)
	var scroll ui.ScrollState
	var focusedItem string
	tvTree, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(220), ui.Px(240)).Body(func() {
			collection.TreeView(c, roots, treeState, func(c *ui.Ctx, h ui.Node, item string, st collection.TreeNodeState) {
				if st.Focused {
					focusedItem = item
				}
				h.Size(ui.Fill, ui.Px(24)).TestID("node-" + item).Body(func() {
					ui.Text(c, item, text.Style{Size: 12})
				})
			}, collection.TreeOpts[string]{
				Scroll:         &scroll,
				RowHeight:      24,
				ViewportHeight: 240,
				GetChildren:    func(s string) []string { return children[s] },
			}).Fill()
		})
	}, uitest.TestRootOpts{Width: 240, Height: 260, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tree: %v", err)
	}
	defer tvTree.Close()
	tvTree.StepFrame(0)

	// Focus FolderB (index 1, y=36).
	tvTree.ClickAt(40, 36)
	tvTree.StepFrame(16 * time.Millisecond)
	if focusedItem != "FolderB" {
		t.Fatalf("initial focusedItem = %q, want FolderB", focusedItem)
	}

	// Expand FolderA above FolderB -> FolderB shifts from index 1 to index 5 and MUST keep focus!
	treeState.Expand("FolderA")
	tvTree.Settle(10)
	fk, hasFocus := tvTree.Root().FocusedKey()
	if !hasFocus || fk == 0 || focusedItem != "FolderB" {
		t.Fatalf("expected focus retained on FolderB after FolderA expanded above it: hasFocus=%v focusedItem=%q", hasFocus, focusedItem)
	}
	tvTree.AssertNoDevWarnings(t)
}

func TestKITEDIT12VariableHeightAndHorizontalListboxVirtualization(t *testing.T) {
	t.Parallel()

	// 1. Variable-height virtualization via EstimatedItemHeight renders varying row heights cleanly.
	varItems := make([]string, 60)
	for i := range varItems {
		varItems[i] = fmt.Sprintf("Row %02d", i)
	}
	varScroll := &ui.ScrollState{}
	var varHeights [2]float64
	tvVar, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(220), ui.Px(160)).Body(func() {
			collection.Listbox(c, nil, varItems, func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
				rowH := float32(22)
				if st.Index%2 == 1 {
					rowH = 54
				}
				h = h.Size(ui.Fill, ui.Px(rowH))
				if st.Index < 2 {
					idx := st.Index
					h = h.OnLayout(func(b, _ geom.RectF) { varHeights[idx] = b.H })
				}
				h.Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
			}, collection.ListboxOpts[string]{
				Scroll:              varScroll,
				EstimatedItemHeight: 36,
				ViewportHeight:      160,
			}).Fill()
		})
	}, uitest.TestRootOpts{Width: 240, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot var: %v", err)
	}
	defer tvVar.Close()
	tvVar.StepFrame(0)
	if varHeights[0] != 22 || varHeights[1] != 54 {
		t.Fatalf("expected variable row heights [22 54], got %v", varHeights)
	}
	tvVar.AssertNoDevWarnings(t)

	// 2. Horizontal Listbox virtualization stays O(visible) and scrolls on KeyEnd.
	hItems := make([]string, 1000)
	for i := range hItems {
		hItems[i] = fmt.Sprintf("H%04d", i)
	}
	hScroll := &ui.ScrollState{}
	hSel := focus.NewSelectionModel[string](focus.SelectionSingle)
	mounted := make(map[int]struct{})
	tvHoriz, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(240), ui.Px(48)).Body(func() {
			collection.Listbox(c, nil, hItems, func(c *ui.Ctx, h ui.Node, item string, st collection.ListboxItemState) {
				mounted[st.Index] = struct{}{}
				h.Size(ui.Px(60), ui.Fill).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
			}, collection.ListboxOpts[string]{
				Orientation:   focus.Horizontal,
				Scroll:        hScroll,
				ItemWidth:     60,
				ViewportWidth: 240,
				Selection:     hSel,
			}).Fill()
		})
	}, uitest.TestRootOpts{Width: 260, Height: 60, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot horiz: %v", err)
	}
	defer tvHoriz.Close()
	tvHoriz.StepFrame(0)
	if len(mounted) == 0 || len(mounted) > 40 {
		t.Fatalf("expected horizontal Listbox virtualization to mount <= 40 of 1000 items, got %d", len(mounted))
	}

	tvHoriz.ClickAt(20, 20)
	tvHoriz.StepFrame(16 * time.Millisecond)
	tvHoriz.PressKey(input.KeyEnd)
	tvHoriz.Settle(10)
	tvHoriz.PressKey(input.KeyEnter)
	tvHoriz.StepFrame(16 * time.Millisecond)
	sx, _ := hScroll.Offset()
	if !hSel.IsSelected("H0999") || sx <= 50000 {
		t.Fatalf("expected horizontal End->Enter to scroll & select H0999: selected=%v scrollX=%.1f", hSel.Items(), sx)
	}
	tvHoriz.AssertNoDevWarnings(t)
}

func TestKITEDIT13VirtualizedSelectOpenScrollTableKeyboardAndSortableRTL(t *testing.T) {
	t.Parallel()

	// 1. Virtualized Select: 1st open (vpH==0, contentH==0) AND 2nd open after list growth (stale contentH).
	makeOpts := func(n int) []string {
		out := make([]string, n)
		for i := range n {
			out[i] = fmt.Sprintf("Opt %03d", i)
		}
		return out
	}
	optsState := ui.NewState(makeOpts(100))
	selVal := ui.NewState("Opt 090")
	selScroll := &ui.ScrollState{}
	var trigKey ui.NodeKey

	tvSel, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := optsState.Get(c)
		ui.Box(c).Size(ui.Px(300), ui.Px(320)).Body(func() {
			trigKey = collection.Select(c, selVal, items,
				func(c *ui.Ctx, p collection.SelectTriggerParts[string]) {
					p.Handle.Pos(10, 10).Size(ui.Px(160), ui.Px(28)).Body(func() {
						ui.Text(c, p.Label, text.Style{Size: 13})
					})
				},
				func(c *ui.Ctx, h ui.Node, item string, _ collection.ListboxItemState) {
					h.Size(ui.Px(160), ui.Px(28)).Body(func() { ui.Text(c, item, text.Style{Size: 13}) })
				},
				collection.SelectOpts[string]{
					Scroll:     selScroll,
					ItemHeight: 28,
					MaxHeight:  168,
				},
			).Key()
		})
	}, uitest.TestRootOpts{Width: 320, Height: 340, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot select: %v", err)
	}
	defer tvSel.Close()
	tvSel.StepFrame(0)

	// 1st open with value at index 90 (below fold): must scroll to index 90 and focus it so ArrowUp -> Enter selects Opt 089!
	tvSel.Focus(trigKey)
	tvSel.PressKey(input.KeyDown)
	tvSel.Settle(10)
	_, sy1 := selScroll.Offset()
	if sy1 < 2000 {
		t.Fatalf("1st open virtualized Select scrollY = %.1f, want >= 2000 for Opt 090", sy1)
	}
	tvSel.PressKey(input.KeyUp)
	tvSel.StepFrame(16 * time.Millisecond)
	tvSel.PressKey(input.KeyEnter)
	tvSel.Settle(10)
	if selVal.Peek() != "Opt 089" {
		t.Fatalf("after 1st open Up+Enter val = %q, want Opt 089", selVal.Peek())
	}

	// Grow options to 500 and pick Opt 480; 2nd open must NOT clamp to stale 100-item contentH!
	optsState.Set(makeOpts(500))
	selVal.Set("Opt 480")
	tvSel.StepFrame(16 * time.Millisecond)
	tvSel.Focus(trigKey)
	tvSel.PressKey(input.KeyDown)
	tvSel.Settle(10)
	_, sy2 := selScroll.Offset()
	if sy2 < 12000 {
		t.Fatalf("2nd open after list growth scrollY = %.1f, want >= 12000 for Opt 480", sy2)
	}
	tvSel.PressKey(input.KeyDown)
	tvSel.StepFrame(16 * time.Millisecond)
	tvSel.PressKey(input.KeyEnter)
	tvSel.Settle(10)
	if selVal.Peek() != "Opt 481" {
		t.Fatalf("after 2nd open Down+Enter val = %q, want Opt 481", selVal.Peek())
	}
	tvSel.AssertNoDevWarnings(t)

	// 2. Table GridMode roving TabIndex + Ctrl+End/Home + Space/Enter.
	cols := []collection.TableColumn{
		{ID: "c0", Label: "C0", Width: 80},
		{ID: "c1", Label: "C1", Width: 80},
	}
	gridRows := []string{"R0", "R1", "R2", "R3"}
	gridState := collection.NewTableState(cols, focus.SelectionSingle)
	var cellKeys [4][2]ui.NodeKey
	var activatedRow int = -1
	tvGrid, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		collection.Table(c, gridRows, cols, gridState,
			func(c *ui.Ctx, p collection.TableHeaderCellParts) {
				p.Handle.Size(ui.Fill, ui.Px(24))
			},
			func(c *ui.Ctx, p collection.TableCellParts[string]) {
				cellKeys[p.RowIndex][p.ColIndex] = p.Handle.Key()
				p.Handle.Size(ui.Fill, ui.Px(24))
			},
			collection.TableOpts[string]{
				GridMode:   true,
				OnActivate: func(idx int, _ string) { activatedRow = idx },
			},
		).Size(ui.Px(200), ui.Px(160))
	}, uitest.TestRootOpts{Width: 220, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot grid: %v", err)
	}
	defer tvGrid.Close()
	tvGrid.StepFrame(0)

	tvGrid.Focus(cellKeys[0][0])
	tvGrid.StepFrame(16 * time.Millisecond)
	// Ctrl+End jumps to (3, 1); Space selects R3; Enter activates row 3.
	tvGrid.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd, Mods: input.ModCtrl})
	tvGrid.StepFrame(16 * time.Millisecond)
	if fk, _ := tvGrid.Root().FocusedKey(); fk != cellKeys[3][1] {
		t.Fatalf("after Ctrl+End focused=%d, want (3,1)=%d", fk, cellKeys[3][1])
	}
	tvGrid.PressKey(input.KeySpace)
	tvGrid.StepFrame(16 * time.Millisecond)
	if !gridState.Selection().IsSelected("R3") {
		t.Fatalf("expected Space in GridMode to select R3, got %v", gridState.Selection().Items())
	}
	tvGrid.PressKey(input.KeyEnter)
	tvGrid.StepFrame(16 * time.Millisecond)
	if activatedRow != 3 {
		t.Fatalf("expected Enter in GridMode to activate row 3, got %d", activatedRow)
	}
	tvGrid.AssertNoDevWarnings(t)

	// 3. Sortable roving TabIndex (Tab enters & exits in one stop instead of visiting every item).
	sortItems := []string{"S0", "S1", "S2"}
	var afterKey ui.NodeKey
	var sortKeys [3]ui.NodeKey
	tvSort, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(240), ui.Px(160)).Body(func() {
			collection.Sortable(c, sortItems, func(c *ui.Ctx, h ui.Node, item string, st collection.SortableItemState) {
				sortKeys[st.Index] = h.Key()
				h.Size(ui.Px(120), ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
			})
			afterKey = ui.Box(c).Focusable().Size(ui.Px(80), ui.Px(24)).Key()
		})
	}, uitest.TestRootOpts{Width: 260, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot sort: %v", err)
	}
	defer tvSort.Close()
	tvSort.StepFrame(0)

	tvSort.Focus(sortKeys[0])
	tvSort.PressKey(input.KeyTab)
	tvSort.StepFrame(16 * time.Millisecond)
	if fk, _ := tvSort.Root().FocusedKey(); fk != afterKey {
		t.Fatalf("expected Tab out of Sortable roving group to reach afterKey=%d, got %d", afterKey, fk)
	}
	tvSort.AssertNoDevWarnings(t)
}

func TestKITEDIT14TableStickyHeaderZOrderAndHorizontalScrollSync(t *testing.T) {
	t.Parallel()
	cols := []collection.TableColumn{
		{ID: "c0", Label: "Col0", Width: 150, Sortable: true},
		{ID: "c1", Label: "Col1", Width: 150, Sortable: true},
		{ID: "c2", Label: "Col2", Width: 150, Sortable: true},
	}
	rows := make([]string, 30)
	for i := range rows {
		rows[i] = fmt.Sprintf("Row %02d", i)
	}

	// 1. Ancestor scroll: sticky header with ZOrder(1) stays hit-testable above scrolled body rows.
	ancScroll := &ui.ScrollState{}
	ancState := collection.NewTableState(cols, focus.SelectionSingle)
	tvAnc, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(460), ui.Px(120)).Clip(ui.ClipRect).Scroll(ui.ScrollOpts{
			State: ancScroll,
			Axes:  ui.ScrollVertical,
		}).Body(func() {
			collection.Table(c, rows, cols, ancState,
				func(c *ui.Ctx, p collection.TableHeaderCellParts) {
					p.Handle.Size(ui.Fill, ui.Px(28)).Bg(ui.Hex(0xFFFFFF)).Body(func() {
						ui.Text(c, p.Column.Label, text.Style{Size: 12})
					})
				},
				func(c *ui.Ctx, p collection.TableCellParts[string]) {
					p.Handle.Size(ui.Fill, ui.Px(28)).Body(func() {
						ui.Text(c, p.Row, text.Style{Size: 12})
					})
				},
			)
		})
	}, uitest.TestRootOpts{Width: 480, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot anc: %v", err)
	}
	defer tvAnc.Close()
	tvAnc.StepFrame(0)

	ancScroll.ScrollTo(0, 140)
	tvAnc.StepFrame(16 * time.Millisecond)
	// Click at (40, 14) over the pinned header while body rows sit underneath.
	tvAnc.ClickAt(40, 14)
	tvAnc.StepFrame(16 * time.Millisecond)
	if col, dir := ancState.Sort(nil); col != "c0" || dir != collection.SortAsc {
		t.Fatalf("clicking sticky header under ancestor scroll did not hit header: sort=(%q,%d)", col, dir)
	}
	tvAnc.AssertNoDevWarnings(t)

	// 2. Scrollable wide Table (450px cols in 220px viewport): ScrollBoth + L1 header TranslateX sync.
	tblScroll := &ui.ScrollState{}
	wideState := collection.NewTableState(cols, focus.SelectionSingle)
	var hdrBuilds int
	tvWide, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(220), ui.Px(140)).Body(func() {
			collection.Table(c, rows, cols, wideState,
				func(c *ui.Ctx, p collection.TableHeaderCellParts) {
					hdrBuilds++
					p.Handle.Size(ui.Fill, ui.Px(28)).Body(func() {
						ui.Text(c, p.Column.Label, text.Style{Size: 12})
					})
				},
				func(c *ui.Ctx, p collection.TableCellParts[string]) {
					p.Handle.Size(ui.Fill, ui.Px(28)).Body(func() {
						ui.Text(c, p.Row, text.Style{Size: 12})
					})
				},
				collection.TableOpts[string]{
					Scroll:         tblScroll,
					RowHeight:      28,
					ViewportHeight: 112,
				},
			).Fill()
		})
	}, uitest.TestRootOpts{Width: 240, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot wide: %v", err)
	}
	defer tvWide.Close()
	tvWide.StepFrame(0)
	baseHdrBuilds := hdrBuilds

	// Scroll right by 180px: Col2 (originally X=[300..450]) shifts to viewport X=[120..270] at L1 (zero L2 header rebuilds!).
	tblScroll.ScrollTo(180, 0)
	tvWide.StepFrame(16 * time.Millisecond)
	sx, _ := tblScroll.Offset()
	if sx != 180 {
		t.Fatalf("expected ScrollBoth horizontal offset = 180, got %.1f", sx)
	}
	if hdrBuilds != baseHdrBuilds {
		t.Fatalf("horizontal scroll rebuilt header scopes (expected L1 sync): %d -> %d", baseHdrBuilds, hdrBuilds)
	}
	// Click X=160, Y=14 -> must hit Col2 (shifted from 300..450 to 120..270)!
	tvWide.ClickAt(160, 14)
	tvWide.StepFrame(16 * time.Millisecond)
	if col, dir := wideState.Sort(nil); col != "c2" || dir != collection.SortAsc {
		t.Fatalf("after ScrollTo(180,0) clicking X=160 hit sort=(%q,%d), want (c2, SortAsc)", col, dir)
	}
	tvWide.AssertNoDevWarnings(t)
}

func TestKITEDIT15ZeroOuterRebuildOnHighlightAndTableSelection(t *testing.T) {
	t.Parallel()

	// 1. Combobox arrow navigation must NOT re-run Filter or rebuild RenderInput.
	items := []string{"Alpha", "Beta", "Gamma", "Delta"}
	val := ui.NewState("")
	query := ui.NewState("")
	var filterCalls, inputBuilds int
	tvCombo, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(260), ui.Px(200)).Body(func() {
			collection.Combobox(c, val, query, items,
				func(c *ui.Ctx, h ui.Node, item string, _ collection.ComboboxItemState) {
					h.Size(ui.Px(180), ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
				},
				collection.ComboboxOpts[string]{
					Inline: true,
					Style:  text.Style{Size: 12},
					Filter: func(q, it string) bool {
						filterCalls++
						return true
					},
					RenderInput: func(c *ui.Ctx, p collection.ComboboxInputParts) {
						inputBuilds++
						p.Handle.Size(ui.Px(180), ui.Px(28)).Body(func() {
							ui.Text(c, p.DisplayText, text.Style{Size: 12})
						})
					},
				},
			).Size(ui.Px(180), ui.Px(160))
		})
	}, uitest.TestRootOpts{Width: 280, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot combo: %v", err)
	}
	defer tvCombo.Close()
	tvCombo.StepFrame(0)
	tvCombo.ClickAt(40, 14)
	tvCombo.StepFrame(16 * time.Millisecond)
	baseFilter, baseInput := filterCalls, inputBuilds

	tvCombo.PressKey(input.KeyDown)
	tvCombo.StepFrame(16 * time.Millisecond)
	tvCombo.PressKey(input.KeyDown)
	tvCombo.StepFrame(16 * time.Millisecond)
	if filterCalls != baseFilter || inputBuilds != baseInput {
		t.Fatalf("Combobox arrow navigation triggered outer filter/input rebuild: filter %d->%d, input %d->%d",
			baseFilter, filterCalls, baseInput, inputBuilds)
	}
	tvCombo.AssertNoDevWarnings(t)

	// 2. CommandPalette arrow navigation must NOT re-run Filter or rebuild RenderInput.
	open := ui.NewState(true)
	cpQuery := ui.NewState("")
	cmds := []collection.CommandItem{
		{ID: "c1", Label: "One"},
		{ID: "c2", Label: "Two"},
		{ID: "c3", Label: "Three"},
	}
	var cpFilterCalls, cpInputBuilds int
	tvCP, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.CommandPalette(c, open, cpQuery, cmds, collection.CommandPaletteOpts{
				Filter: func(q string, _ collection.CommandItem) bool {
					cpFilterCalls++
					return true
				},
				RenderInput: func(c *ui.Ctx, p collection.CommandPaletteInputParts) {
					cpInputBuilds++
					p.Handle.Size(ui.Px(220), ui.Px(28)).Body(func() { ui.Text(c, p.Query, text.Style{Size: 12}) })
				},
				RenderItem: func(c *ui.Ctx, h ui.Node, item collection.CommandItem, _ collection.CommandItemState) {
					h.Size(ui.Px(220), ui.Px(24)).Body(func() { ui.Text(c, item.Label, text.Style{Size: 12}) })
				},
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot cp: %v", err)
	}
	defer tvCP.Close()
	tvCP.Settle(10)
	baseCPFilter, baseCPInput := cpFilterCalls, cpInputBuilds

	tvCP.PressKey(input.KeyDown)
	tvCP.StepFrame(16 * time.Millisecond)
	tvCP.PressKey(input.KeyDown)
	tvCP.StepFrame(16 * time.Millisecond)
	if cpFilterCalls != baseCPFilter || cpInputBuilds != baseCPInput {
		t.Fatalf("CommandPalette arrow nav rebuilt filter/input: filter %d->%d, input %d->%d",
			baseCPFilter, cpFilterCalls, baseCPInput, cpInputBuilds)
	}
	tvCP.AssertNoDevWarnings(t)

	// 3. Table row selection must NOT rebuild header scopes.
	cols := []collection.TableColumn{{ID: "n", Label: "Name", Width: 140}}
	tblRows := []string{"RowA", "RowB", "RowC"}
	tblSt := collection.NewTableState(cols, focus.SelectionSingle)
	var tblHdrBuilds int
	tvTbl, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		collection.Table(c, tblRows, cols, tblSt,
			func(c *ui.Ctx, p collection.TableHeaderCellParts) {
				tblHdrBuilds++
				p.Handle.Size(ui.Fill, ui.Px(24))
			},
			func(c *ui.Ctx, p collection.TableCellParts[string]) {
				p.Handle.Size(ui.Fill, ui.Px(24))
			},
		).Size(ui.Px(200), ui.Px(120))
	}, uitest.TestRootOpts{Width: 220, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tbl: %v", err)
	}
	defer tvTbl.Close()
	tvTbl.StepFrame(0)
	baseTblHdr := tblHdrBuilds

	tvTbl.ClickAt(40, 36)
	tvTbl.StepFrame(16 * time.Millisecond)
	tvTbl.ClickAt(40, 60)
	tvTbl.StepFrame(16 * time.Millisecond)
	if tblHdrBuilds != baseTblHdr {
		t.Fatalf("Table row clicks rebuilt header scopes: %d -> %d", baseTblHdr, tblHdrBuilds)
	}
	tvTbl.AssertNoDevWarnings(t)
}

func TestKITEDIT16CommandPaletteQueryHomeEndComboboxClampAndTagInputMultiBytePreserveFocus(t *testing.T) {
	t.Parallel()

	// 1. CommandPalette: Home/End with non-empty query moves query caret & Shift+Home selects text.
	open := ui.NewState(true)
	cpQuery := ui.NewState("abc")
	var activeID string
	var cpInputBuf *edit.TextBuffer
	cmds := []collection.CommandItem{
		{ID: "a1", Label: "abc one"},
		{ID: "a2", Label: "abc two"},
	}
	tvCP, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Body(func() {
			collection.CommandPalette(c, open, cpQuery, cmds, collection.CommandPaletteOpts{
				RenderInput: func(c *ui.Ctx, p collection.CommandPaletteInputParts) {
					cpInputBuf = p.Buffer
					p.Handle.Size(ui.Px(220), ui.Px(28)).Body(func() { ui.Text(c, p.Query, text.Style{Size: 12}) })
				},
				RenderItem: func(c *ui.Ctx, h ui.Node, item collection.CommandItem, st collection.CommandItemState) {
					if st.Active {
						activeID = item.ID
					}
					h.Size(ui.Px(220), ui.Px(24)).Body(func() { ui.Text(c, item.Label, text.Style{Size: 12}) })
				},
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 220, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot cp: %v", err)
	}
	defer tvCP.Close()
	tvCP.Settle(10)

	// Move active to a2, then press Home with non-empty query "abc": active stays a2 and caret moves to 0!
	tvCP.PressKey(input.KeyDown)
	tvCP.StepFrame(16 * time.Millisecond)
	if activeID != "a2" {
		t.Fatalf("after Down activeID = %q, want a2", activeID)
	}
	cpInputBuf.SetSelectionRunes(3, 3)
	tvCP.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tvCP.StepFrame(16 * time.Millisecond)
	if activeID != "a2" || cpInputBuf.RuneSelection()[0] != 0 {
		t.Fatalf("Home on non-empty query: activeID=%q sel=%v, want a2 and caret at 0", activeID, cpInputBuf.RuneSelection())
	}
	// Shift+End selects entire query "abc" (0..3).
	tvCP.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd, Mods: input.ModShift})
	tvCP.StepFrame(16 * time.Millisecond)
	if sel := cpInputBuf.RuneSelection(); sel != [2]int{0, 3} {
		t.Fatalf("Shift+End on query sel=%v, want [0 3]", sel)
	}
	// Programmatic close resets query cleanly with zero dev warnings.
	open.Set(false)
	tvCP.Settle(10)
	if cpQuery.Peek() != "" {
		t.Fatalf("programmatic close query = %q, want empty", cpQuery.Peek())
	}
	tvCP.AssertNoDevWarnings(t)

	// 2. Non-inline Combobox clamps out-of-range highlight so Enter commits remaining match.
	cItems := []string{"Apple", "Apricot", "Banana", "Cherry", "Date"}
	cVal := ui.NewState("")
	cQuery := ui.NewState("")
	tvCombo, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(260), ui.Px(220)).Body(func() {
			collection.Combobox(c, cVal, cQuery, cItems,
				func(c *ui.Ctx, h ui.Node, item string, _ collection.ComboboxItemState) {
					h.Size(ui.Px(180), ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
				},
				collection.ComboboxOpts[string]{Style: text.Style{Size: 12}},
			).Pos(10, 10).Size(ui.Px(180), ui.Px(28))
		})
	}, uitest.TestRootOpts{Width: 280, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot combo: %v", err)
	}
	defer tvCombo.Close()
	tvCombo.StepFrame(0)
	tvCombo.ClickAt(40, 24)
	tvCombo.StepFrame(16 * time.Millisecond)
	// Open and highlight last item ("Date", index 4).
	tvCombo.PressKey(input.KeyUp)
	tvCombo.StepFrame(16 * time.Millisecond)
	// Narrow query externally so only "Apple" matches (len=1 < old hilite 4), then press Enter.
	cQuery.Set("App")
	tvCombo.StepFrame(16 * time.Millisecond)
	tvCombo.PressKey(input.KeyEnter)
	tvCombo.StepFrame(16 * time.Millisecond)
	if cVal.Peek() != "Apple" {
		t.Fatalf("non-inline Combobox Enter after narrowing filter selected %q, want Apple", cVal.Peek())
	}
	tvCombo.AssertNoDevWarnings(t)

	// 3. TagInput: multi-byte delimiter '、' mid-string keeps remainder AND suggestion click preserves focus!
	tags := ui.NewState([]string(nil))
	draft := ui.NewState("")
	var suggBounds geom.RectF
	tvTag, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(300), ui.Px(220)).Body(func() {
			collection.TagInput(c, collection.TagInputOpts{
				Tags:        tags,
				Draft:       draft,
				Placeholder: "Add tag...",
				Delimiters:  []string{"、"},
				Style:       text.Style{Size: 13},
				Suggestions: []string{"golang", "rust"},
				MaxHeight:   80,
				RenderInput: func(c *ui.Ctx, st edit.TextInputRenderState) {
					st.Handle.Size(ui.Px(180), ui.Px(28)).Body(func() {
						ui.Text(c, st.DisplayText, text.Style{Size: 13})
					})
				},
				RenderSuggestion: func(c *ui.Ctx, h ui.Node, item string, _ collection.TagSuggestionState) {
					h = h.Size(ui.Px(160), ui.Px(24))
					if item == "golang" {
						h = h.OnLayout(func(b, _ geom.RectF) { suggBounds = b })
					}
					h.Body(func() { ui.Text(c, item, text.Style{Size: 13}) })
				},
			}).Pos(10, 10).Size(ui.Px(240), ui.Px(30))
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tag: %v", err)
	}
	defer tvTag.Close()
	tvTag.StepFrame(0)
	tvTag.ClickAt(40, 24)
	tvTag.StepFrame(16 * time.Millisecond)

	ti := tvTag.Harness().TextInputState()
	if !ti.Active {
		t.Fatal("expected TagInput TextInput active")
	}
	// Type "日本", move caret between 日 and 本, insert single 3-byte delimiter '、'.
	ti.Client.ReplaceText(nil, "日本")
	tvTag.StepFrame(16 * time.Millisecond)
	tvTag.PressKey(input.KeyLeft)
	tvTag.StepFrame(16 * time.Millisecond)
	ti.Client.ReplaceText(nil, "、")
	tvTag.StepFrame(16 * time.Millisecond)
	if !slices.Equal(tags.Peek(), []string{"日"}) || draft.Peek() != "本" {
		t.Fatalf("multi-byte delimiter mid-string: tags=%v draft=%q, want [日] and 本", tags.Peek(), draft.Peek())
	}

	// Clear draft so "golang" suggestion appears, click it, and verify input stays focused!
	draft.Set("")
	tvTag.StepFrame(16 * time.Millisecond)
	tvTag.ClickAt(suggBounds.X+10, suggBounds.Y+10)
	tvTag.StepFrame(16 * time.Millisecond)
	if !slices.Contains(tags.Peek(), "golang") {
		t.Fatalf("clicking suggestion did not add golang: tags=%v", tags.Peek())
	}
	if !tvTag.Harness().TextInputState().Active {
		t.Fatal("clicking TagInput suggestion blurred the input (expected PreserveFocus)")
	}
	tvTag.AssertNoDevWarnings(t)
}

func TestKITEDIT13NonGridTableKeyboardAndSortableRTLHorizontalDrop(t *testing.T) {
	t.Parallel()

	// 1. Non-GridMode Table roving row keyboard nav without hijacking interactive child buttons.
	cols := []collection.TableColumn{{ID: "n", Label: "Name", Width: 180}}
	rows := []string{"R0", "R1", "R2"}
	st := collection.NewTableState(cols, focus.SelectionSingle)
	var btnClicks int
	var rowActivated = -1
	var btnKey ui.NodeKey
	var row0Key ui.NodeKey

	tvTbl, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		collection.Table(c, rows, cols, st,
			func(c *ui.Ctx, p collection.TableHeaderCellParts) {
				p.Handle.Size(ui.Fill, ui.Px(24))
			},
			func(c *ui.Ctx, p collection.TableCellParts[string]) {
				p.Handle.Size(ui.Fill, ui.Px(24)).Body(func() {
					if p.RowIndex == 0 {
						btnKey = ui.Box(c).Focusable().Size(ui.Px(40), ui.Px(20)).OnKeyDown(func(ev *ui.InputEvent) {
							if ev.Key == input.KeySpace || ev.Key == input.KeyEnter {
								btnClicks++
								ev.StopPropagation()
							}
						}).Key()
					}
				})
			},
			collection.TableOpts[string]{
				OnActivate: func(idx int, _ string) { rowActivated = idx },
				RenderRow: func(c *ui.Ctx, p collection.TableRowParts[string], renderCells func()) {
					if p.RowIndex == 0 {
						row0Key = p.Handle.Key()
					}
					p.Handle.Body(renderCells)
				},
			},
		).Size(ui.Px(200), ui.Px(120))
	}, uitest.TestRootOpts{Width: 220, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot non-grid table: %v", err)
	}
	defer tvTbl.Close()
	tvTbl.StepFrame(0)

	// Interactive child button inside cell handles Space/Enter without row hijacking.
	tvTbl.Focus(btnKey)
	tvTbl.PressKey(input.KeySpace)
	tvTbl.StepFrame(16 * time.Millisecond)
	if btnClicks != 1 || rowActivated != -1 || len(st.Selection().Items()) != 0 {
		t.Fatalf("inner button Space hijacked: btnClicks=%d rowActivated=%d sel=%v", btnClicks, rowActivated, st.Selection().Items())
	}

	// Focusing row 0 directly supports ArrowDown -> Space (select R1) -> Enter (activate R1).
	tvTbl.Focus(row0Key)
	tvTbl.PressKey(input.KeyDown)
	tvTbl.StepFrame(16 * time.Millisecond)
	tvTbl.PressKey(input.KeySpace)
	tvTbl.StepFrame(16 * time.Millisecond)
	tvTbl.PressKey(input.KeyEnter)
	tvTbl.StepFrame(16 * time.Millisecond)
	if !st.Selection().IsSelected("R1") || rowActivated != 1 {
		t.Fatalf("non-GridMode row keyboard nav failed: sel=%v activated=%d", st.Selection().Items(), rowActivated)
	}
	tvTbl.AssertNoDevWarnings(t)

	// 2. Sortable horizontal RTL drop midpoint (ancestor DirRTL): dragging item 0 onto LEFT half
	// of item 1 (index 1 sits to the left of index 0 in RTL) drops AFTER index 1 -> moves 0 -> 1!
	items := ui.NewState([]string{"First", "Second", "Third"})
	var rects [3]geom.RectF
	movedFrom, movedTo := -1, -1
	tvRTL, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cur := items.Get(c)
		ui.Box(c).Dir(ui.DirRTL).Size(ui.Px(300), ui.Px(60)).Body(func() {
			collection.Sortable(c, cur, func(c *ui.Ctx, h ui.Node, item string, st collection.SortableItemState) {
				idx := st.Index
				h.Size(ui.Px(100), ui.Px(40)).OnLayout(func(b, _ geom.RectF) {
					if idx < 3 {
						rects[idx] = b
					}
				}).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
			}, collection.SortableOpts[string]{
				Orientation: collection.SortableHorizontal,
				OnMove: func(from, to int) {
					movedFrom, movedTo = from, to
					items.Set(collection.MoveItem(items.Peek(), from, to))
				},
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot rtl sortable: %v", err)
	}
	defer tvRTL.Close()
	tvRTL.StepFrame(0)

	// Verify RTL visual layout: First (0) is rightmost, Third (2) is leftmost.
	if !(rects[0].X > rects[1].X && rects[1].X > rects[2].X) {
		t.Fatalf("expected RTL horizontal order rects[0].X > rects[1].X > rects[2].X, got %+v", rects)
	}
	// Drag First (center of rects[0]) to the LEFT half (trailing side in RTL) of Second (rects[1].X + 15).
	sx, sy := rects[0].X+50, rects[0].Y+20
	tx, ty := rects[1].X+15, rects[1].Y+20
	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: sx, Y: sy})
	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: sx, Y: sy, Button: 0, Clicks: 1})
	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: sx - 12, Y: sy})
	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: tx, Y: ty})
	tvRTL.StepFrame(16 * time.Millisecond)
	tvRTL.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: tx, Y: ty, Button: 0})
	tvRTL.StepFrame(16 * time.Millisecond)
	if movedFrom != 0 || movedTo != 1 || !slices.Equal(items.Peek(), []string{"Second", "First", "Third"}) {
		t.Fatalf("RTL horizontal drop onto left half of Second: moved=(%d->%d) items=%v, want (0->1) [Second First Third]",
			movedFrom, movedTo, items.Peek())
	}
	tvRTL.AssertNoDevWarnings(t)
}

func TestVerifierFixesOffscreenFocusShiftNoStealAndSortableDuplicateRects(t *testing.T) {
	t.Parallel()

	// 1. Uniform-virtualized Listbox: shifting focused item offscreen must NOT keep a stale
	// pendingFocusKey that steals focus from an external button when scrolling later.
	base := make([]string, 80)
	for i := range base {
		base[i] = fmt.Sprintf("Item %03d", i)
	}
	itemsState := ui.NewState(base)
	lbScroll := &ui.ScrollState{}
	var extBtnKey ui.NodeKey
	tvLB, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		items := itemsState.Get(c)
		ui.Col(c).Size(ui.Px(220), ui.Px(160)).Body(func() {
			extBtnKey = ui.Box(c).Focusable().Size(ui.Px(100), ui.Px(24)).Key()
			collection.Listbox(c, nil, items, func(c *ui.Ctx, h ui.Node, item string, _ collection.ListboxItemState) {
				h.Size(ui.Fill, ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
			}, collection.ListboxOpts[string]{
				Scroll:         lbScroll,
				ItemHeight:     24,
				ViewportHeight: 120,
			}).Size(ui.Px(200), ui.Px(120))
		})
	}, uitest.TestRootOpts{Width: 240, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot lb: %v", err)
	}
	defer tvLB.Close()
	tvLB.StepFrame(0)

	// Focus Item 000 (below the 24px extBtn -> y ~ 36).
	tvLB.ClickAt(40, 36)
	tvLB.StepFrame(16 * time.Millisecond)

	// Prepend 60 items so Item 000 shifts far offscreen (index 60, y=1440 > 120).
	prep := make([]string, 0, 60+len(base))
	for i := range 60 {
		prep = append(prep, fmt.Sprintf("New %03d", i))
	}
	prep = append(prep, base...)
	itemsState.Set(prep)
	tvLB.Settle(5)

	// Focus external button, then scroll Listbox down to index 60 -> MUST NOT steal focus!
	tvLB.Focus(extBtnKey)
	tvLB.StepFrame(16 * time.Millisecond)
	lbScroll.ScrollTo(0, 60*24)
	tvLB.Settle(5)
	if fk, _ := tvLB.Root().FocusedKey(); fk != extBtnKey {
		t.Fatalf("stale Listbox pendingFocusKey stole focus from external button: got=%d want=%d", fk, extBtnKey)
	}
	tvLB.AssertNoDevWarnings(t)

	// 2. Uniform-virtualized TreeView: expanding 60 children above focused FolderB pushes it
	// offscreen; focusing external button and later scrolling to FolderB MUST NOT steal focus.
	roots := []string{"FolderA", "FolderB"}
	kids := make([]string, 60)
	for i := range kids {
		kids[i] = fmt.Sprintf("Child %03d", i)
	}
	treeSt := collection.NewTreeState[string](focus.SelectionSingle)
	treeScroll := &ui.ScrollState{}
	var treeExtKey ui.NodeKey
	tvTree, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(220), ui.Px(160)).Body(func() {
			treeExtKey = ui.Box(c).Focusable().Size(ui.Px(100), ui.Px(24)).Key()
			collection.TreeView(c, roots, treeSt, func(c *ui.Ctx, h ui.Node, item string, _ collection.TreeNodeState) {
				h.Size(ui.Fill, ui.Px(24)).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
			}, collection.TreeOpts[string]{
				Scroll:         treeScroll,
				RowHeight:      24,
				ViewportHeight: 120,
				GetChildren: func(s string) []string {
					if s == "FolderA" {
						return kids
					}
					return nil
				},
			}).Size(ui.Px(200), ui.Px(120))
		})
	}, uitest.TestRootOpts{Width: 240, Height: 180, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tree: %v", err)
	}
	defer tvTree.Close()
	tvTree.StepFrame(0)

	// Focus FolderB (index 1 -> below 24px button + 24px FolderA -> y ~ 60).
	tvTree.ClickAt(40, 60)
	tvTree.StepFrame(16 * time.Millisecond)

	// Expand FolderA (pushes FolderB to index 61, offscreen), focus external button, then scroll to index 61.
	treeSt.Expand("FolderA")
	tvTree.Settle(5)
	tvTree.Focus(treeExtKey)
	tvTree.StepFrame(16 * time.Millisecond)
	treeScroll.ScrollTo(0, 61*24)
	tvTree.Settle(5)
	if fk, _ := tvTree.Root().FocusedKey(); fk != treeExtKey {
		t.Fatalf("stale TreeView pendingFocusID stole focus from external button: got=%d want=%d", fk, treeExtKey)
	}
	tvTree.AssertNoDevWarnings(t)

	// 3. Sortable duplicate items: unmounting one duplicate must NOT wipe the survivor's cached itemRects.
	dupItems := ui.NewState([]string{"dup", "dup", "other"})
	var rects []geom.RectF
	movedFrom, movedTo := -1, -1
	tvDup, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		cur := dupItems.Get(c)
		rects = make([]geom.RectF, len(cur))
		collection.Sortable(c, cur, func(c *ui.Ctx, h ui.Node, item string, st collection.SortableItemState) {
			idx := st.Index
			h.Size(ui.Px(140), ui.Px(40)).OnLayout(func(b, _ geom.RectF) {
				if idx < len(rects) {
					rects[idx] = b
				}
			}).Body(func() { ui.Text(c, item, text.Style{Size: 12}) })
		}, collection.SortableOpts[string]{
			OnMove: func(from, to int) {
				movedFrom, movedTo = from, to
				dupItems.Set(collection.MoveItem(dupItems.Peek(), from, to))
			},
		})
	}, uitest.TestRootOpts{Width: 200, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot dup sortable: %v", err)
	}
	defer tvDup.Close()
	tvDup.StepFrame(0)

	// Remove the second "dup" -> unmounts {key:"dup", occ:1}, keeping {key:"dup", occ:0} intact!
	dupItems.Set([]string{"dup", "other"})
	tvDup.StepFrame(16 * time.Millisecond)

	// Drag "dup" (index 0) onto the BOTTOM half of "other" (index 1, y=70) -> moves 0 -> 1.
	// Also test dragging "other" (index 1) onto the BOTTOM half of surviving "dup" (y=30) -> would stay 1 (insertAt=1),
	// whereas dragging "other" onto TOP half (y=10) -> moves 1 -> 0! Let's drag "other" onto BOTTOM half of "dup"
	// with 3 items ["dup", "mid", "tail"]? Even simpler: keep ["other", "dup", "dup"] -> remove 2nd "dup" -> ["other", "dup"]
	// then drag "other" (0) onto BOTTOM half of surviving "dup" (1, y=70) -> requires survivor's itemRects[okKey].H > 0 to compute insertAt=2 -> moves 0 -> 1!
	dupItems.Set([]string{"other", "dup", "dup"})
	tvDup.StepFrame(16 * time.Millisecond)
	dupItems.Set([]string{"other", "dup"})
	tvDup.StepFrame(16 * time.Millisecond)

	sx, sy := 70.0, 20.0 // center of "other" (idx 0, y=[0..40])
	tx, ty := 70.0, 72.0 // bottom half of surviving "dup" (idx 1, y=[40..80])
	tvDup.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: sx, Y: sy})
	tvDup.SendEvent(uitest.Event{Kind: uitest.PointerDown, X: sx, Y: sy, Button: 0, Clicks: 1})
	tvDup.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: sx, Y: sy + 12})
	tvDup.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: tx, Y: ty})
	tvDup.StepFrame(16 * time.Millisecond)
	tvDup.SendEvent(uitest.Event{Kind: uitest.PointerUp, X: tx, Y: ty, Button: 0})
	tvDup.StepFrame(16 * time.Millisecond)
	if movedFrom != 0 || movedTo != 1 || !slices.Equal(dupItems.Peek(), []string{"dup", "other"}) {
		t.Fatalf("surviving duplicate itemRects lost on duplicate unmount: moved=(%d->%d) items=%v, want (0->1) [dup other]",
			movedFrom, movedTo, dupItems.Peek())
	}
	tvDup.AssertNoDevWarnings(t)
}

