//go:build windows && (amd64 || arm64)

package windows

import (
	"math"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
)

// accessTree returns a tree of a list of rows, each with a text, as the
// content describes a frame: rows are the IDs of the rows in order.
func accessTree(rows ...uint64) *driver.AccessTree {
	t := &driver.AccessTree{Nodes: []driver.AccessNode{{ID: 1, Parent: -1, Role: driver.RoleList}}}
	for _, id := range rows {
		t.Nodes = append(t.Nodes, driver.AccessNode{ID: id, Parent: 0, Role: driver.RoleListItem, Label: "row"})
		t.Nodes = append(t.Nodes, driver.AccessNode{ID: id << 8, Parent: len(t.Nodes) - 1, Role: driver.RoleText, Label: "text"})
	}
	return t
}

// newTestTree returns a tree as accessRoot makes it, without a window.
func newTestTree(t testing.TB, clients bool) *uiaTree {
	uiaOnce.Do(initUIA)
	saved := listening
	listening = func() bool { return clients }
	t.Cleanup(func() { listening = saved })
	tree := &uiaTree{nodes: map[uint64]*uiaElement{}}
	tree.root = newUIAElement(tree)
	tree.root.root = true
	return tree
}

func ids(es []*uiaElement) []uint64 {
	var out []uint64
	for _, e := range es {
		out = append(out, e.n.ID)
	}
	return out
}

// The elements of the tree follow the content's trees as it reuses the
// buffers of the last ones: rows coming, going and moving.
func TestUIATreeUpdate(t *testing.T) {
	tree := newTestTree(t, false)
	frames := [][]uint64{{2, 3, 4}, {2, 3, 4}, {3, 4, 5, 6}, {6, 3}, {6, 3}, {}, {7, 2}}
	var list *uiaElement
	for i, rows := range frames {
		tree.update(accessTree(rows...))
		if got := ids(tree.root.children); !slices.Equal(got, []uint64{1}) {
			t.Fatalf("frame %d: the root's children %v", i, got)
		}
		l := tree.nodes[1]
		if i > 0 && l != list {
			t.Fatalf("frame %d: the list is a new element", i)
		}
		list = l
		if got := ids(l.children); !slices.Equal(got, rows) {
			t.Fatalf("frame %d: the list's children %v, want %v", i, got, rows)
		}
		for _, row := range l.children {
			if row.parent != l || len(row.children) != 1 || row.children[0].n.ID != row.n.ID<<8 || row.children[0].parent != row {
				t.Fatalf("frame %d: row %d's links", i, row.n.ID)
			}
		}
		if len(tree.nodes) != 1+2*len(rows) || len(tree.order) != len(tree.nodes) {
			t.Fatalf("frame %d: %d nodes, %d in order", i, len(tree.nodes), len(tree.order))
		}
	}
	// Rows that left were let go of: none of the spare buffers holds them.
	for _, e := range tree.spareOrder[:cap(tree.spareOrder)] {
		if e != nil {
			t.Fatal("the spare order keeps an element")
		}
	}
	if len(tree.spareNodes) != 0 {
		t.Fatal("the spare map keeps elements")
	}
}

// The nodes with the announcer are let go of once the elements have them,
// as the strings of a tree that shrank would be kept past its length.
func TestUIATreeAnnouncer(t *testing.T) {
	tree := newTestTree(t, false)
	frame := accessTree(2, 3, 4)
	frame.Announcements = []string{"saved"}
	tree.update(frame)
	tree.update(accessTree(2))
	if e := tree.nodes[announcerID]; e == nil || e.n.Label != "saved" {
		t.Fatal("the announcer left the tree")
	}
	if got := ids(tree.root.children); !slices.Equal(got, []uint64{1, announcerID}) {
		t.Fatalf("the root's children %v", got)
	}
	// Alerts go into an assertive region of their own, after it.
	frame = accessTree(2)
	frame.Alerts = []string{"Name is required", "Too short"}
	tree.update(frame)
	tree.update(accessTree(2))
	e := tree.nodes[alerterID]
	if e == nil || e.n.Label != "Name is required Too short" {
		t.Fatal("the alerts' region left the tree")
	}
	var live variant
	if e.property(uiaLiveSettingProperty, &live); live.Val != 2 {
		t.Errorf("the alerts' live setting %d, want assertive", live.Val)
	}
	if got := ids(tree.root.children); !slices.Equal(got, []uint64{1, announcerID, alerterID}) {
		t.Fatalf("the root's children %v", got)
	}
	for _, n := range tree.withAnnouncer[:cap(tree.withAnnouncer)] {
		if n.Label != "" {
			t.Fatalf("the nodes with the announcer keep %q", n.Label)
		}
	}
	if tree.announcerTree.Nodes != nil || tree.announcerTree.Announcements != nil || tree.announcerTree.Alerts != nil {
		t.Fatal("the tree with the announcer is kept")
	}
}

func TestUIAAccessSelectedAndRangeSetValue(t *testing.T) {
	tree := newTestTree(t, false)
	tree.update(&driver.AccessTree{
		Nodes: []driver.AccessNode{
			{ID: 1, Parent: -1, Role: driver.RoleTable},
			{ID: 2, Parent: 0, Role: driver.RoleRow},
			{ID: 3, Parent: 1, Role: driver.RoleCell, Label: "CellA", States: driver.AccessSelectable | driver.AccessSelected},
			{ID: 4, Parent: 0, Role: driver.RoleSlider, Now: 25, Min: 0, Max: 100, Actions: driver.ActionSetValue},
		},
	})
	tbl := tree.nodes[1]
	chosen := tbl.chosen()
	if len(chosen) != 1 || chosen[0].n.ID != 3 {
		t.Fatalf("table.chosen() = %v, want node 3 (AccessSelected)", chosen)
	}
	slider := tree.nodes[4]
	hr, ev, _ := slider.prepareRangeValueLocked(72.5)
	if hr != sOK || ev.Action != driver.AccessSetValue || ev.Text != "72.5" {
		t.Fatalf("prepareRangeValueLocked(72.5) = (hr=%x, act=%v, text=%q), want (sOK, AccessSetValue, 72.5)", hr, ev.Action, ev.Text)
	}
	if hrNaN, _, _ := slider.prepareRangeValueLocked(math.NaN()); hrNaN != uiaInvalidOperation {
		t.Fatalf("prepareRangeValueLocked(NaN) = %x, want uiaInvalidOperation", hrNaN)
	}
	tree.update(&driver.AccessTree{
		Nodes: []driver.AccessNode{
			{ID: 4, Parent: -1, Role: driver.RoleSlider, Now: 25, Min: 0, Max: 100, States: driver.AccessReadOnly, Actions: driver.ActionSetValue},
		},
	})
	if hrRO, _, _ := tree.nodes[4].prepareRangeValueLocked(50); hrRO != uiaInvalidOperation {
		t.Fatalf("read-only prepareRangeValueLocked = %x, want uiaInvalidOperation", hrRO)
	}
}

// Landmarks are groups whose LandmarkType says which, and whose AriaRole
// names them: the navigation, search and form landmarks have types of
// their own, a region the custom one.
func TestUIALandmarks(t *testing.T) {
	for role, want := range map[driver.AccessRole]uint64{
		driver.RoleNavigation:    80003, // UIA_NavigationLandmarkTypeId
		driver.RoleSearch:        80004, // UIA_SearchLandmarkTypeId
		driver.RoleRegion:        80000, // UIA_CustomLandmarkTypeId
		driver.RoleMain:          80002, // UIA_MainLandmarkTypeId
		driver.RoleForm:          80001, // UIA_FormLandmarkTypeId
		driver.RoleBanner:        80000,
		driver.RoleContentInfo:   80000,
		driver.RoleComplementary: 80000,
	} {
		e := &uiaElement{n: driver.AccessNode{Role: role, Label: "Landmark"}}
		var v variant
		if e.property(uiaLandmarkTypeProperty, &v); v.VT != vtI4 || v.Val != want {
			t.Errorf("role %d: landmark type %d, want %d", role, v.Val, want)
		}
		if uiaControlTypes[role] != 50026 || ariaRoles[role] == "" {
			t.Errorf("role %d: control type %d, ARIA role %q", role, uiaControlTypes[role], ariaRoles[role])
		}
	}
}

// An article is a group that says it is one, but no landmark.
func TestUIAArticle(t *testing.T) {
	e := &uiaElement{n: driver.AccessNode{Role: driver.RoleArticle, Label: "Post by Ann"}}
	var v variant
	if e.property(uiaControlTypeProperty, &v); v.Val != 50026 {
		t.Errorf("control type %d, want Group", v.Val)
	}
	for _, id := range []int{uiaLocalizedControlProperty, uiaAriaRoleProperty} {
		v = variant{}
		if e.property(id, &v); v.VT != vtBSTR || bstrString(uintptr(v.Val)) != "article" {
			t.Errorf("property %d %+v, want \"article\"", id, v)
		}
	}
	v = variant{}
	if e.property(uiaLandmarkTypeProperty, &v); v.VT != vtEmpty {
		t.Errorf("an article's landmark type %+v, want none", v)
	}
}

// A tab panel is a pane that says it is one, no landmark.
func TestUIATabPanel(t *testing.T) {
	e := &uiaElement{n: driver.AccessNode{Role: driver.RoleTabPanel, Label: "Settings panel"}}
	var v variant
	if e.property(uiaControlTypeProperty, &v); v.Val != 50033 {
		t.Errorf("control type %d, want Pane", v.Val)
	}
	for id, want := range map[int]string{uiaLocalizedControlProperty: "tab panel", uiaAriaRoleProperty: "tabpanel"} {
		v = variant{}
		if e.property(id, &v); v.VT != vtBSTR || bstrString(uintptr(v.Val)) != want {
			t.Errorf("property %d %+v, want %q", id, v, want)
		}
	}
	v = variant{}
	if e.property(uiaLandmarkTypeProperty, &v); v.VT != vtEmpty {
		t.Errorf("a tab panel's landmark type %+v, want none", v)
	}
}

// The landmarks of a window's main content, bar, footer and sidebar are
// groups: the main one with its own type, the others the custom one with
// the name they are called.
func TestUIAWindowLandmarks(t *testing.T) {
	for role, c := range map[driver.AccessRole]struct {
		landmark        uint64
		localized, aria string
	}{
		driver.RoleMain:          {80002, "", "main"},
		driver.RoleBanner:        {80000, "banner", "banner"},
		driver.RoleContentInfo:   {80000, "content information", "contentinfo"},
		driver.RoleComplementary: {80000, "complementary", "complementary"},
	} {
		e := &uiaElement{n: driver.AccessNode{Role: role, Label: "Landmark"}}
		var v variant
		if e.property(uiaControlTypeProperty, &v); v.Val != 50026 {
			t.Errorf("role %d: control type %d, want Group", role, v.Val)
		}
		v = variant{}
		if e.property(uiaLandmarkTypeProperty, &v); v.VT != vtI4 || v.Val != c.landmark {
			t.Errorf("role %d: landmark type %d, want %d", role, v.Val, c.landmark)
		}
		v = variant{}
		e.property(uiaLocalizedLandmarkType, &v)
		if c.localized == "" {
			if v.VT != vtEmpty {
				t.Errorf("role %d: localized landmark type %+v, want none", role, v)
			}
		} else if v.VT != vtBSTR || bstrString(uintptr(v.Val)) != c.localized {
			t.Errorf("role %d: localized landmark type %+v, want %q", role, v, c.localized)
		}
		v = variant{}
		if e.property(uiaAriaRoleProperty, &v); v.VT != vtBSTR || bstrString(uintptr(v.Val)) != c.aria {
			t.Errorf("role %d: AriaRole %+v, want %q", role, v, c.aria)
		}
	}
}

func TestChildChanges(t *testing.T) {
	e := func(id uint64) *uiaElement { return &uiaElement{n: driver.AccessNode{ID: id}} }
	a, b, c, d := e(1), e(2), e(3), e(4)
	added, removed := childChanges([]*uiaElement{a, b, c}, []*uiaElement{b, d, a}, nil, nil)
	if !slices.Equal(ids(added), []uint64{4}) || !slices.Equal(ids(removed), []uint64{3}) {
		t.Errorf("added %v, removed %v", ids(added), ids(removed))
	}
	added, removed = childChanges([]*uiaElement{a}, []*uiaElement{a}, added, removed)
	if len(added) != 0 || len(removed) != 0 {
		t.Errorf("unchanged children: added %v, removed %v", ids(added), ids(removed))
	}
}

// A frame like the last allocates nothing, whether clients listen or not:
// the content describes every frame once one asked for the window.
func TestUIATreeUpdateAllocations(t *testing.T) {
	for _, clients := range []bool{false, true} {
		tree := newTestTree(t, clients)
		frame := accessTree(2, 3, 4, 5, 6, 7, 8, 9)
		// The first tree, as a client asks for it, raises no events: they
		// would reach UI Automation, which has no window here.
		tree.quiet = true
		tree.update(frame)
		tree.quiet = false
		tree.update(frame)
		if n := testing.AllocsPerRun(20, func() { tree.update(frame) }); n != 0 {
			t.Errorf("clients listening %v: %v allocations a frame", clients, n)
		}
	}
}

func BenchmarkUIATreeUpdate(b *testing.B) {
	rows := make([]uint64, 400)
	for i := range rows {
		rows[i] = uint64(i + 2)
	}
	frame := accessTree(rows...)
	for _, clients := range []bool{false, true} {
		name := "quiet"
		if clients {
			name = "listening"
		}
		b.Run(name, func(b *testing.B) {
			tree := newTestTree(b, clients)
			tree.quiet = true
			tree.update(frame)
			tree.quiet = false
			b.ReportAllocs()
			for b.Loop() {
				tree.update(frame)
			}
		})
	}
}

// A range with a text for its value (aria-valuetext) gives it through the
// Value pattern beside RangeValue; one without has RangeValue alone.
func TestUIARangeValueText(t *testing.T) {
	for _, c := range []struct {
		value string
		want  bool
	}{{"30 percent", true}, {"", false}} {
		e := &uiaElement{n: driver.AccessNode{Role: driver.RoleSlider, Max: 100, Now: 30, Value: c.value}}
		if !e.supports(ifaceRangeValue) {
			t.Errorf("value %q: no RangeValue", c.value)
		}
		if got := e.supports(ifaceValue); got != c.want {
			t.Errorf("value %q: Value pattern %v, want %v", c.value, got, c.want)
		}
	}
}

// A grid built only where it shows gives Narrator its size and its
// cells' places as the app gave them, a table as its rows say which of
// all they are after its header: the Grid, GridItem, Table and TableItem
// patterns, through their vtables as UI Automation calls them.
func TestUIAGrid(t *testing.T) {
	tree := newTestTree(t, false)
	grid := &driver.AccessTree{Nodes: []driver.AccessNode{
		{ID: 1, Parent: -1, Role: driver.RoleGrid, Label: "Sheet", RowCount: 10001, ColCount: 3, States: driver.AccessSelectable | driver.AccessMultiselectable},
		{ID: 2, Parent: 0, Role: driver.RoleRow, RowIndex: 1},
		{ID: 3, Parent: 1, Role: driver.RoleColumnHeader, Label: "A"},
		{ID: 4, Parent: 1, Role: driver.RoleColumnHeader, Label: "B"},
		{ID: 5, Parent: 1, Role: driver.RoleColumnHeader, Label: "C"},
		{ID: 6, Parent: 0, Role: driver.RoleRow, RowIndex: 4122, States: driver.AccessSelectable | driver.AccessChecked},
		{ID: 7, Parent: 5, Role: driver.RoleCell, Label: "A4121"},
		{ID: 8, Parent: 5, Role: driver.RoleCell, Label: "C4121", ColIndex: 3},
	}}
	tree.update(grid)
	g, b, c := tree.nodes[1], tree.nodes[4], tree.nodes[8]
	for i, want := range map[int]bool{ifaceGrid: true, ifaceTable: true, ifaceSelection: true, ifaceGridItem: false} {
		if g.supports(i) != want {
			t.Errorf("the grid supports interface %d: %v", i, !want)
		}
	}
	if !c.supports(ifaceGridItem) || !c.supports(ifaceTableItem) || tree.nodes[6].supports(ifaceGridItem) {
		t.Error("cells and rows have the wrong patterns")
	}
	var v variant
	g.property(uiaControlTypeProperty, &v)
	if v.Val != 50028 {
		t.Errorf("the grid's control type %d", v.Val)
	}
	// The pointer is converted in the call itself, so go:uintptrescapes
	// puts n on the heap: on the stack, a callback that grows it would
	// write where n was before the stack moved.
	get := func(e *uiaElement, iface, method int) int32 {
		var n int32
		if hr := comCall(e.ptr(iface), method, uintptr(unsafe.Pointer(&n))); hr != sOK {
			t.Errorf("method %d of interface %d: %#x", method, iface, hr)
		}
		return n
	}
	// IUnknown's three methods come first.
	if rows, cols := get(g, ifaceGrid, 4), get(g, ifaceGrid, 5); rows != 10001 || cols != 3 {
		t.Errorf("the grid has %d rows and %d columns", rows, cols)
	}
	if row, col := get(c, ifaceGridItem, 3), get(c, ifaceGridItem, 4); row != 4121 || col != 2 {
		t.Errorf("C4121 is at row %d, column %d", row, col)
	}
	if row, col := get(b, ifaceGridItem, 3), get(b, ifaceGridItem, 4); row != 0 || col != 1 {
		t.Errorf("B is at row %d, column %d", row, col)
	}
	var item uintptr
	if hr := comCall(g.ptr(ifaceGrid), 3, 4121, 0, uintptr(unsafe.Pointer(&item))); hr != sOK || item != tree.nodes[7].ptr(ifaceSimple) {
		t.Errorf("GetItem(4121, 0): %#x, %#x", hr, item)
	}
	tree.nodes[7].release()
	if hr := comCall(g.ptr(ifaceGrid), 3, 9, 0, uintptr(unsafe.Pointer(&item))); hr != sOK || item != 0 {
		t.Errorf("GetItem of a row not built: %#x, %#x", hr, item)
	}
	if hr := comCall(g.ptr(ifaceGrid), 3, 10001, 0, uintptr(unsafe.Pointer(&item))); hr != eInvalidArg {
		t.Errorf("GetItem past the last row: %#x", hr)
	}
	if heads := ids(g.columnHeaders(-1, 0)); !slices.Equal(heads, []uint64{3, 4, 5}) {
		t.Errorf("the column headers %v", heads)
	}
	if heads := ids(g.columnHeaders(2, 1)); !slices.Equal(heads, []uint64{5}) {
		t.Errorf("C4121's column header %v", heads)
	}
	if chosen := ids(g.chosen()); !slices.Equal(chosen, []uint64{6}) {
		t.Errorf("the rows chosen %v", chosen)
	}

	// A table whose rows say which of all they are, below its header.
	tree.update(&driver.AccessTree{Nodes: []driver.AccessNode{
		{ID: 10, Parent: -1, Role: driver.RoleTable, SetSize: 500},
		{ID: 11, Parent: 0, Role: driver.RoleRow},
		{ID: 12, Parent: 1, Role: driver.RoleColumnHeader, Label: "Name"},
		{ID: 13, Parent: 1, Role: driver.RoleColumnHeader, Label: "Size"},
		{ID: 14, Parent: 0, Role: driver.RoleRow, PosInSet: 41, SetSize: 500},
		{ID: 15, Parent: 4, Role: driver.RoleCell, Label: "notes.txt"},
		{ID: 16, Parent: 4, Role: driver.RoleCell, Label: "2 KB"},
	}})
	table := tree.nodes[10]
	if rows, cols := table.rowCount(), table.colCount(); rows != 501 || cols != 2 {
		t.Errorf("the table has %d rows and %d columns", rows, cols)
	}
	if row, col := tree.nodes[16].place(); row != 41 || col != 1 {
		t.Errorf("2 KB is at row %d, column %d", row, col)
	}
	if e := table.cellAt(41, 0); e == nil || e.n.ID != 15 {
		t.Errorf("the cell at row 41, column 0: %v", e)
	}
}

// A cell covering two columns, and a row header covering two rows, give
// their spans in GridItem, and the cells after them their columns: the
// grid finds a spanning cell at each place it covers, and its headers
// are those of its columns and rows.
func TestUIAGridSpans(t *testing.T) {
	tree := newTestTree(t, false)
	tree.update(&driver.AccessTree{Nodes: []driver.AccessNode{
		{ID: 1, Parent: -1, Role: driver.RoleGrid, Label: "Budget"},
		{ID: 2, Parent: 0, Role: driver.RoleRow},
		{ID: 3, Parent: 1, Role: driver.RoleColumnHeader, Label: "Team"},
		{ID: 4, Parent: 1, Role: driver.RoleColumnHeader, Label: "Q1"},
		{ID: 5, Parent: 1, Role: driver.RoleColumnHeader, Label: "Q2"},
		{ID: 6, Parent: 1, Role: driver.RoleColumnHeader, Label: "Total"},
		{ID: 7, Parent: 0, Role: driver.RoleRow},
		{ID: 8, Parent: 6, Role: driver.RoleRowHeader, Label: "Design", RowSpan: 2},
		{ID: 9, Parent: 6, Role: driver.RoleCell, Label: "First half", ColSpan: 2},
		{ID: 10, Parent: 6, Role: driver.RoleCell, Label: "9"},
		{ID: 11, Parent: 0, Role: driver.RoleRow},
		{ID: 12, Parent: 10, Role: driver.RoleCell, Label: "4", ColIndex: 2},
		{ID: 13, Parent: 10, Role: driver.RoleCell, Label: "5"},
	}})
	g, half, design := tree.nodes[1], tree.nodes[9], tree.nodes[8]
	get := func(e *uiaElement, iface, method int) int32 {
		var n int32
		if hr := comCall(e.ptr(iface), method, uintptr(unsafe.Pointer(&n))); hr != sOK {
			t.Errorf("method %d of interface %d: %#x", method, iface, hr)
		}
		return n
	}
	// Row, Column, RowSpan and ColumnSpan, after IUnknown's methods.
	for _, c := range []struct {
		e    *uiaElement
		want [4]int32
	}{
		{half, [4]int32{1, 1, 1, 2}},
		{design, [4]int32{1, 0, 2, 1}},
		{tree.nodes[10], [4]int32{1, 3, 1, 1}},
		{tree.nodes[13], [4]int32{2, 2, 1, 1}},
	} {
		got := [4]int32{get(c.e, ifaceGridItem, 3), get(c.e, ifaceGridItem, 4), get(c.e, ifaceGridItem, 5), get(c.e, ifaceGridItem, 6)}
		if got != c.want {
			t.Errorf("%q: row, column and spans %v, want %v", c.e.n.Label, got, c.want)
		}
	}
	if cols := g.colCount(); cols != 4 {
		t.Errorf("the grid has %d columns", cols)
	}
	for _, at := range [][2]int{{1, 1}, {1, 2}} {
		if e := g.cellAt(at[0], at[1]); e != half {
			t.Errorf("the cell at %v: %v", at, e)
		}
	}
	if e := g.cellAt(2, 0); e != design {
		t.Errorf("the cell at row 2, column 0: %v", e)
	}
	if heads := ids(g.columnHeaders(1, 2)); !slices.Equal(heads, []uint64{4, 5}) {
		t.Errorf("the first half's column headers %v", heads)
	}
	if heads := ids(g.rowHeaders(2, 1)); !slices.Equal(heads, []uint64{8}) {
		t.Errorf("the second row's row headers %v", heads)
	}
	if heads := ids(g.rowHeaders(-1, 0)); !slices.Equal(heads, []uint64{8}) {
		t.Errorf("the grid's row headers %v", heads)
	}
}

// Accessibility states as UI Automation reads them: a role description in
// LocalizedControlType, a popup in ExpandCollapse and AriaProperties, a sort in
// ItemStatus, what a button controls in ControllerFor, and a selected cell in its
// table's Selection.
func TestUIAStates(t *testing.T) {
	tree := newTestTree(t, false)
	tree.update(&driver.AccessTree{Nodes: []driver.AccessNode{
		{ID: 1, Parent: -1, Role: driver.RoleGroup, Label: "Highlights", RoleDescription: "carousel"},
		{ID: 2, Parent: -1, Role: driver.RoleButton, Label: "Fruit", HasPopup: driver.PopupListBox, Controls: []uint64{3, 99}},
		{ID: 3, Parent: -1, Role: driver.RoleTable, Label: "Days", States: driver.AccessSelectable},
		{ID: 4, Parent: 2, Role: driver.RoleRow},
		{ID: 5, Parent: 3, Role: driver.RoleColumnHeader, Label: "Day", States: driver.AccessSortOther},
		{ID: 6, Parent: 3, Role: driver.RoleCell, Label: "2", States: driver.AccessSelectable | driver.AccessChecked},
	}})
	text := func(id uint64, property int) string {
		var v variant
		tree.nodes[id].property(property, &v)
		if v.VT != vtBSTR {
			return ""
		}
		return bstrString(uintptr(v.Val))
	}
	if got := text(1, uiaLocalizedControlProperty); got != "carousel" {
		t.Errorf("the carousel's control type %q", got)
	}
	if got := text(2, uiaAriaPropertiesProperty); got != "haspopup=listbox" {
		t.Errorf("the button's ARIA properties %q", got)
	}
	if !tree.nodes[2].supports(ifaceExpandCollapse) {
		t.Error("the button opening a list box does not expand")
	}
	if got := text(5, uiaItemStatusProperty); got != "other" {
		t.Errorf("the header's item status %q", got)
	}
	var v variant
	if tree.nodes[2].property(uiaControllerForProperty, &v); v.VT != vtArray|vtUnknown || v.Val == 0 {
		t.Errorf("the button controls %+v", v)
	}
	if day := tree.nodes[6]; !day.supports(ifaceSelectionItem) || day.container() != tree.nodes[3] {
		t.Error("the day is not chosen in its table")
	}
	if chosen := tree.nodes[3].chosen(); len(chosen) != 1 || chosen[0].n.ID != 6 {
		t.Errorf("the table chose %v", ids(chosen))
	}
}

var procSafeArrayGetUBound = oleaut32.NewProc("SafeArrayGetUBound")

// TestUIARelationsOrientationSearch reads, as Narrator does, a search
// field described by its hint (DescribedBy, FullDescription) and pointing
// at its error while invalid (ControllerFor, as Core-AAM maps
// aria-errormessage), content deleted and inserted (Text named
// "deletion" and "insertion"), and the orientation the app gives.
func TestUIARelationsOrientationSearch(t *testing.T) {
	tree := newTestTree(t, false)
	tree.update(&driver.AccessTree{Nodes: []driver.AccessNode{
		{ID: 1, Parent: -1, Role: driver.RoleTextField, Label: "Card", States: driver.AccessInvalid | driver.AccessSearch,
			Description: "Required 16 digits", DescribedBy: []uint64{2, 99}, ErrorMessage: []uint64{3}},
		{ID: 2, Parent: -1, Role: driver.RoleText, Label: "16 digits"},
		{ID: 3, Parent: -1, Role: driver.RoleText, Label: "Required"},
		{ID: 4, Parent: -1, Role: driver.RoleDeletion, Label: "$40"},
		{ID: 5, Parent: -1, Role: driver.RoleInsertion, Label: "$30"},
		{ID: 6, Parent: -1, Role: driver.RoleToolbar, Label: "Tools", States: driver.AccessVertical},
		{ID: 7, Parent: -1, Role: driver.RoleSlider, Label: "Volume"},
		{ID: 8, Parent: -1, Role: driver.RoleSeparator, States: driver.AccessHorizontal},
		{ID: 9, Parent: -1, Role: driver.RoleGroup, Label: "Panel"},
		{ID: 10, Parent: -1, Role: driver.RoleTextField, Label: "Email", ErrorMessage: []uint64{3}},
	}})
	text := func(id uint64, property int) string {
		var v variant
		tree.nodes[id].property(property, &v)
		if v.VT != vtBSTR {
			return ""
		}
		return bstrString(uintptr(v.Val))
	}
	count := func(id uint64, property int) int {
		var v variant
		if tree.nodes[id].property(property, &v); v.VT != vtArray|vtUnknown || v.Val == 0 {
			return 0
		}
		var ub int32
		procSafeArrayGetUBound.Call(uintptr(v.Val), 1, uintptr(unsafe.Pointer(&ub)))
		return int(ub) + 1
	}
	if got := text(1, uiaFullDescriptionProperty); got != "Required 16 digits" {
		t.Errorf("the field's description %q", got)
	}
	if n := count(1, uiaDescribedByProperty); n != 1 {
		t.Errorf("the field is described by %d elements, want its hint", n)
	}
	if n := count(1, uiaControllerForProperty); n != 1 {
		t.Errorf("the invalid field points at %d elements, want its error", n)
	}
	if n := count(10, uiaControllerForProperty); n != 0 {
		t.Errorf("the valid field points at %d elements", n)
	}
	var v variant
	if tree.nodes[1].property(uiaIsDataValidProperty, &v); v != boolVariant(false) {
		t.Errorf("the invalid field's IsDataValidForForm %+v", v)
	}
	if got, role := text(1, uiaLocalizedControlProperty), text(1, uiaAriaRoleProperty); got != "search box" || role != "searchbox" {
		t.Errorf("the search field's control type %q, ARIA role %q", got, role)
	}
	if got := text(10, uiaLocalizedControlProperty); got != "" {
		t.Errorf("a text field's control type %q", got)
	}
	for id, want := range map[uint64]string{4: "deletion", 5: "insertion"} {
		v = variant{}
		if tree.nodes[id].property(uiaControlTypeProperty, &v); v.Val != 50020 {
			t.Errorf("the %s's control type %d, want Text", want, v.Val)
		}
		if got, role := text(id, uiaLocalizedControlProperty), text(id, uiaAriaRoleProperty); got != want || role != want {
			t.Errorf("the %s's control type %q, ARIA role %q", want, got, role)
		}
	}
	for id, want := range map[uint64]variant{
		6: {VT: vtI4, Val: 2}, // OrientationType_Vertical
		7: {VT: vtI4, Val: 1}, // a slider, across
		8: {VT: vtI4, Val: 1},
		9: {}, // none
	} {
		v = variant{}
		if tree.nodes[id].property(uiaOrientationProperty, &v); v != want {
			t.Errorf("node %d's orientation %+v, want %+v", id, v, want)
		}
	}
}

func TestUIAAccessLeaseAndConcurrency(t *testing.T) {
	uiaOnce.Do(initUIA)
	savedListening := listening
	activeClient := false
	listening = func() bool { return activeClient }
	t.Cleanup(func() { listening = savedListening })

	sent := &sentEvents{}
	now := time.Unix(1_700_000_000, 0)
	s := &surface{
		w:         &window{h: sent},
		accessNow: func() time.Time { return now },
	}
	root := s.accessRoot()
	if root == nil || !s.accessOn || len(sent.events) != 1 || sent.events[0].Kind != driver.AccessibilityOn {
		t.Fatalf("expected AccessibilityOn from accessRoot, got on=%v events=%+v", s.accessOn, sent.events)
	}
	s.UpdateAccessibility(accessTree(2, 3))
	el := s.access.nodes[2]
	if el == nil {
		t.Fatal("expected node 2 in tree")
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				e := newUIAElement(s.access)
				e.addRef()
				r := newTextRange(e, 0, 2)
				r.addRef()
				r.release()
				r.release()
				e.release()
				e.release()
			}
		}()
	}
	wg.Wait()

	now = now.Add(accessLeaseTTL)
	if !s.maybeRetireAccess() || s.accessOn || s.accessDead || s.access != nil {
		t.Fatalf("expected idle lease retirement, got on=%v dead=%v tree=%v", s.accessOn, s.accessDead, s.access)
	}
	if got := sent.events[len(sent.events)-1].Kind; got != driver.AccessibilityOff {
		t.Fatalf("expected AccessibilityOff, got %v", got)
	}
}

// TestUIACOMCallbackUpper32BitGarbage verifies WIN-02: 32-bit UIA pattern,
// property, navigation, and text-range parameters ignore upper-32-bit garbage.
func TestUIACOMCallbackUpper32BitGarbage(t *testing.T) {
	const hiGarbage = uintptr(0xDEAD_BEEF_0000_0000)

	tree := newTestTree(t, true)
	tree.update(&driver.AccessTree{
		Nodes: []driver.AccessNode{
			{ID: 1, Parent: -1, Role: driver.RoleList},
			{ID: 2, Parent: 0, Role: driver.RoleTextField, Value: "hello world"},
		},
	})
	el := tree.nodes[2]
	if el == nil {
		t.Fatal("missing text field element")
	}

	// IRawElementProviderSimple::GetPatternProvider (TextPattern = 10014).
	var pat uintptr
	if hr := comCall(el.ptr(ifaceSimple), 4, hiGarbage|10014, uintptr(unsafe.Pointer(&pat))); hr != sOK || pat == 0 {
		t.Fatalf("GetPatternProvider(hiGarbage|10014) = hr=%#x pat=%#x, want sOK + non-zero", hr, pat)
	}
	release(pat)

	// IRawElementProviderSimple::GetPropertyValue (ControlType = 30003).
	var v variant
	if hr := comCall(el.ptr(ifaceSimple), 5, hiGarbage|uiaControlTypeProperty, uintptr(unsafe.Pointer(&v))); hr != sOK || v.VT != vtI4 {
		t.Fatalf("GetPropertyValue(hiGarbage|ControlType) = hr=%#x vt=%d, want sOK + vtI4", hr, v.VT)
	}

	// IRawElementProviderFragment::Navigate (FirstChild = 3).
	var child uintptr
	if hr := comCall(tree.root.ptr(ifaceFragment), 3, hiGarbage|3, uintptr(unsafe.Pointer(&child))); hr != sOK || child == 0 {
		t.Fatalf("Navigate(hiGarbage|FirstChild) = hr=%#x child=%#x, want sOK + non-zero", hr, child)
	}
	release(child)

	// ITextRangeProvider callbacks with polluted 32-bit enum/BOOL arguments.
	r := newTextRange(el, 0, 5)
	defer r.release()
	rp := r.ptr()

	var cmp int32
	if hr := comCall(rp, 5, hiGarbage|1, rp, hiGarbage|0, uintptr(unsafe.Pointer(&cmp))); hr != sOK || cmp != 5 {
		t.Fatalf("CompareEndpoints(hiGarbage|1, hiGarbage|0) = hr=%#x cmp=%d, want sOK + 5", hr, cmp)
	}
	if hr := comCall(rp, 6, hiGarbage|uintptr(unitWord)); hr != sOK {
		t.Fatalf("ExpandToEnclosingUnit(hiGarbage|unitWord) = %#x, want sOK", hr)
	}
	var moved int32
	if hr := comCall(rp, 13, hiGarbage|uintptr(unitCharacter), hiGarbage|1, uintptr(unsafe.Pointer(&moved))); hr != sOK || moved != 1 {
		t.Fatalf("Move(hiGarbage|unitCharacter, hiGarbage|1) = hr=%#x moved=%d, want sOK + 1", hr, moved)
	}
	if hr := comCall(rp, 14, hiGarbage|0, hiGarbage|uintptr(unitCharacter), hiGarbage|1, uintptr(unsafe.Pointer(&moved))); hr != sOK || moved != 1 {
		t.Fatalf("MoveEndpointByUnit(hiGarbage|0, hiGarbage|unitCharacter, hiGarbage|1) = hr=%#x moved=%d, want sOK + 1", hr, moved)
	}
	if hr := comCall(rp, 15, hiGarbage|0, rp, hiGarbage|1); hr != sOK || r.start != r.end {
		t.Fatalf("MoveEndpointByRange(hiGarbage|0, hiGarbage|1) = hr=%#x start=%d end=%d, want collapsed", hr, r.start, r.end)
	}
}

// TestUIATextProviderAndRangeRenewLease verifies WIN-07: pull-based AT clients
// querying ITextProvider or ITextRangeProvider renew the 5s access lease.
func TestUIATextProviderAndRangeRenewLease(t *testing.T) {
	uiaOnce.Do(initUIA)
	savedListening := listening
	listening = func() bool { return false }
	t.Cleanup(func() { listening = savedListening })

	now := time.Unix(1_700_000_000, 0)
	s := &surface{
		w:         &window{h: &sentEvents{}},
		accessNow: func() time.Time { return now },
	}
	_ = s.accessRoot()
	s.UpdateAccessibility(&driver.AccessTree{
		Nodes: []driver.AccessNode{
			{ID: 1, Parent: -1, Role: driver.RoleTextField, Value: "hello world"},
		},
	})
	el := s.access.nodes[1]
	if el == nil {
		t.Fatal("missing text field element")
	}

	// Advance close to TTL and call ITextProvider::get_DocumentRange (vtable slot 7).
	now = now.Add(accessLeaseTTL - time.Second)
	var docRange uintptr
	if hr := comCall(el.ptr(ifaceText), 7, uintptr(unsafe.Pointer(&docRange))); hr != sOK || docRange == 0 {
		t.Fatalf("ITextProvider::get_DocumentRange = hr=%#x ptr=%#x", hr, docRange)
	}
	defer release(docRange)
	if !s.lastQueryTime().Equal(now) {
		t.Fatalf("ITextProvider did not renew lease: got %v, want %v", s.lastQueryTime(), now)
	}

	// Advance past original deadline; ITextRangeProvider::GetText (slot 12) must renew lease.
	now = now.Add(accessLeaseTTL - time.Second)
	var bstrPtr uintptr
	if hr := comCall(docRange, 12, ^uintptr(0), uintptr(unsafe.Pointer(&bstrPtr))); hr != sOK {
		t.Fatalf("ITextRangeProvider::GetText = hr=%#x", hr)
	}
	if bstrPtr != 0 {
		procSysFreeString.Call(bstrPtr)
	}
	if !s.lastQueryTime().Equal(now) {
		t.Fatalf("ITextRangeProvider did not renew lease: got %v, want %v", s.lastQueryTime(), now)
	}
	if s.maybeRetireAccess() {
		t.Fatal("access tree retired despite active text range query")
	}
}

// TestUIAAccessRootRefPinnedAcrossDestroyOnAccessibilityOn verifies WIN-07:
// accessRootRef pins root across a re-entrant AccessibilityOn callback that
// destroys the surface, and getObject refuses to hand a dead root to UIA.
func TestUIAAccessRootRefPinnedAcrossDestroyOnAccessibilityOn(t *testing.T) {
	uiaOnce.Do(initUIA)
	var s *surface
	h := &destroyOnAccessHandler{
		onAccess: func() {
			s.w.closed = true
			s.destroyAccess()
		},
	}
	s = &surface{w: &window{h: h}}

	root, releaseRoot := s.accessRootRef()
	if root == nil || releaseRoot == nil {
		t.Fatal("expected pinned root from accessRootRef")
	}
	if !root.dead.Load() {
		t.Fatal("expected root to be marked dead after destroyAccess")
	}
	uiaElementsMu.Lock()
	pinned := uiaElements[root]
	uiaElementsMu.Unlock()
	if !pinned || root.refs.Load() != 1 {
		t.Fatalf("root not pinned across destroyAccess: inMap=%v refs=%d", pinned, root.refs.Load())
	}
	releaseRoot()
	uiaElementsMu.Lock()
	stillPinned := uiaElements[root]
	uiaElementsMu.Unlock()
	if stillPinned || root.refs.Load() != 0 {
		t.Fatalf("root leaked after releaseRoot: inMap=%v refs=%d", stillPinned, root.refs.Load())
	}

	// getObject must bail out cleanly without calling UiaReturnRawElementProvider.
	s2 := &surface{w: &window{}}
	s2.w.h = &destroyOnAccessHandler{
		onAccess: func() {
			s2.w.closed = true
			s2.destroyAccess()
		},
	}
	rootObjID := int32(uiaRootObjectID)
	if r, ok := s2.getObject(0, uintptr(uint32(rootObjID))); r != 0 || ok {
		t.Fatalf("getObject after re-entrant destroy = (%#x, %v), want (0, false)", r, ok)
	}
}

type destroyOnAccessHandler struct {
	driver.WindowHandler
	onAccess func()
}

func (h *destroyOnAccessHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind == driver.AccessibilityOn && h.onAccess != nil {
		h.onAccess()
	}
	return driver.OutcomeIgnored
}

// TestUIAAccessRetireTimerGenIgnoresStaleCallback verifies WIN-07: a queued
// timer callback from an older generation does not clear a newer accessTimer.
func TestUIAAccessRetireTimerGenIgnoresStaleCallback(t *testing.T) {
	var mu sync.Mutex
	var posted []func()
	b := New()
	b.h = &postCaptureAppHandler{onPost: func(fn func()) {
		mu.Lock()
		posted = append(posted, fn)
		mu.Unlock()
	}}
	s := &surface{
		w:        &window{b: b, h: &sentEvents{}},
		accessOn: true,
		accessNow: func() time.Time {
			return time.Unix(1_700_000_000, 0)
		},
	}
	s.touchAccess()
	s.scheduleAccessRetire(time.Millisecond)
	firstGen := s.accessTimerGen
	// Replace timer before first callback executes on the main thread.
	s.scheduleAccessRetire(time.Hour)
	newerTimer := s.accessTimer
	if s.accessTimerGen == firstGen || newerTimer == nil {
		t.Fatalf("expected new timer generation, got gen=%d timer=%v", s.accessTimerGen, newerTimer)
	}
	defer s.stopAccessTimer()

	// Wait briefly for the 1ms timer to post, then drain any stale callbacks.
	time.Sleep(15 * time.Millisecond)
	mu.Lock()
	cbs := append([]func(){}, posted...)
	mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
	if s.accessTimer != newerTimer {
		t.Fatal("stale retire timer callback overwrote newer s.accessTimer")
	}
}

type postCaptureAppHandler struct {
	driver.AppHandler
	onPost func(func())
}

func (h *postCaptureAppHandler) Post(fn func()) bool {
	if h.onPost != nil {
		h.onPost(fn)
	}
	return true
}
