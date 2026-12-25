//go:build darwin && !ios

package darwin

import (
	"slices"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

// VoiceOver and other assistive technology see the content of a surface
// as NSAccessibilityElements, one per node of the content's accessibility
// tree, which the surface view contains. Elements are kept from update to
// update by node ID, so that VoiceOver's cursor stays on them, and only
// what changed is set again. The content describes frames once AppKit
// first asks the view for its children. Lists are tables of rows, as AppKit's
// own lists, and VoiceOver reads their rows "row 5 of 10,000" from their
// index among all of their table's (AXIndex) and how many it has
// (AXRowCount), rather than from the rows built, as a list builds only those
// in view; the table says which rows show (AXVisibleRows) and which are
// chosen (AXSelectedRows). What is in a scroll container takes
// AXScrollToVisible.

// accessElement is the element of a node.
type accessElement struct {
	obj      id // EtchAccessibilityElement, owned
	s        *surface
	treeIdx  int
	node     driver.AccessNode
	parent   id
	children []uint64
	// view is the embedded view whose accessibility tree is the first child.
	view *window
	// rows, shown and chosen are the cached row slices of a list or table,
	// and count its rows, built or not.
	rows, shown, chosen []uint64
	count               int
	// chosenCells are the cells of a table that are chosen, and linked
	// the elements the element controls (AXLinkedUIElements).
	chosenCells []uint64
	linked      []id
	// cellRow says a row is chosen as it holds a chosen cell, and at
	// where a cell is in its table, its row and column from 1, 0 where
	// unknown, and how many rows and columns it covers.
	cellRow bool
	at      [4]int
	// headers are the column headers of a table, and header that of a
	// cell's column (AXColumnHeaderUIElements).
	headers []uint64
	header  uint64
}

type accessScratch struct {
	objs      []id
	children  [][]uint64
	childObjs [][]id
	top       []id
	topIDs    []uint64
	fresh     map[uint64]bool
	live      map[uint64]bool
	grafted   map[*window]bool
	headers   []uint64
	rows      []id
	rowIDs    []uint64
	shown     []id
	shownIDs  []uint64
	chosen    []id
	chosenIDs []uint64
	cells     []id
	cellIDs   []uint64
	linked    []id
}

func (sc *accessScratch) prepareTree(n int) {
	if cap(sc.objs) < n {
		sc.objs = make([]id, n)
	} else {
		sc.objs = sc.objs[:n]
	}
	if cap(sc.children) < n {
		grown := make([][]uint64, n)
		copy(grown, sc.children)
		sc.children = grown
	} else {
		sc.children = sc.children[:n]
	}
	if cap(sc.childObjs) < n {
		grown := make([][]id, n)
		copy(grown, sc.childObjs)
		sc.childObjs = grown
	} else {
		sc.childObjs = sc.childObjs[:n]
	}
	for i := range n {
		sc.children[i] = sc.children[i][:0]
		sc.childObjs[i] = sc.childObjs[i][:0]
	}
	sc.top = sc.top[:0]
	sc.topIDs = sc.topIDs[:0]
	clear(sc.fresh)
	clear(sc.live)
	clear(sc.grafted)
}

var (
	accessOnce     sync.Once
	postAccessNote uintptr // NSAccessibilityPostNotification
	// postAccessInfo is NSAccessibilityPostNotificationWithUserInfo.
	postAccessInfo uintptr
	// actionDescription is NSAccessibilityActionDescription.
	actionDescription uintptr
)

func loadAccess() {
	accessOnce.Do(func() {
		postAccessNote = mustDlsym(libAppKit, "NSAccessibilityPostNotification")
		postAccessInfo = mustDlsym(libAppKit, "NSAccessibilityPostNotificationWithUserInfo")
		actionDescription = mustDlsym(libAppKit, "NSAccessibilityActionDescription")
	})
}

// postNote posts an accessibility notification about obj.
func postNote(obj id, name string) {
	if obj != 0 {
		purego.SyscallN(postAccessNote, uintptr(obj), uintptr(nsString(name)))
	}
}

// announce asks VoiceOver to read text out, after what it is reading, or
// at once for an alert (NSAccessibilityAnnouncementRequestedNotification).
func announce(app id, text string, alert bool) {
	info := send(class("NSMutableDictionary"), "dictionary")
	send(info, "setObject:forKey:", uintptr(nsString(text)), uintptr(nsString("AXAnnouncementKey")))
	priority := 50 // NSAccessibilityPriorityMedium
	if alert {
		priority = 90 // NSAccessibilityPriorityHigh, which interrupts
	}
	send(info, "setObject:forKey:", uintptr(nsNumberInt(priority)), uintptr(nsString("AXPriorityKey")))
	purego.SyscallN(postAccessInfo, uintptr(app), uintptr(nsString("AXAnnouncementRequested")), uintptr(info))
}

// postSelectionChange tells VoiceOver that the selection of the text
// field obj moved, and how (AXSelectedTextChanged with WebKit's keys):
// without them VoiceOver reads the line the caret went to only once it
// polls the field, a second or so later.
func postSelectionChange(obj id, c driver.TextSelectionChange) {
	if obj == 0 {
		return
	}
	info := send(class("NSMutableDictionary"), "dictionary")
	for _, kv := range []struct {
		key   string
		value int
	}{{"AXTextStateChangeType", c.Type}, {"AXTextSelectionDirection", c.Direction}, {"AXTextSelectionGranularity", c.Granularity}} {
		send(info, "setObject:forKey:", uintptr(nsNumberInt(kv.value)), uintptr(nsString(kv.key)))
	}
	send(info, "setObject:forKey:", uintptr(nsBool(false)), uintptr(nsString("AXTextSelectionChangedFocus")))
	send(info, "setObject:forKey:", uintptr(obj), uintptr(nsString("AXTextChangeElement")))
	purego.SyscallN(postAccessInfo, uintptr(obj), uintptr(nsString("AXSelectedTextChanged")), uintptr(info))
}

// accessRoles are the roles and subroles of node roles.
var accessRoles = map[driver.AccessRole][2]string{
	driver.RoleGroup:        {"AXGroup", ""},
	driver.RoleText:         {"AXStaticText", ""},
	driver.RoleButton:       {"AXButton", ""},
	driver.RoleLink:         {"AXLink", ""},
	driver.RoleCheckBox:     {"AXCheckBox", ""},
	driver.RoleRadio:        {"AXRadioButton", ""},
	driver.RoleSwitch:       {"AXCheckBox", "AXSwitch"},
	driver.RoleSlider:       {"AXSlider", ""},
	driver.RoleProgress:     {"AXProgressIndicator", ""},
	driver.RoleTextField:    {"AXTextField", ""},
	driver.RoleImage:        {"AXImage", ""},
	driver.RoleList:         {"AXTable", ""},
	driver.RoleScroll:       {"AXScrollArea", ""},
	driver.RoleDialog:       {"AXGroup", "AXDialog"},
	driver.RolePopup:        {"AXPopover", ""},
	driver.RoleTooltip:      {"AXHelpTag", ""},
	driver.RolePopUpButton:  {"AXPopUpButton", ""},
	driver.RoleTabList:      {"AXTabGroup", ""},
	driver.RoleTab:          {"AXRadioButton", "AXTabButton"},
	driver.RoleSplitter:     {"AXSplitter", ""},
	driver.RoleStatus:       {"AXGroup", "AXApplicationStatus"},
	driver.RoleTable:        {"AXTable", ""},
	driver.RoleRow:          {"AXRow", "AXTableRow"},
	driver.RoleCell:         {"AXCell", ""},
	driver.RoleColumnHeader: {"AXCell", ""},
	driver.RoleTree:         {"AXOutline", ""},
	driver.RoleTreeItem:     {"AXRow", "AXOutlineRow"},
	driver.RoleListItem:     {"AXRow", "AXTableRow"},
	driver.RoleMenuButton:   {"AXMenuButton", ""},
	driver.RoleToolbar:      {"AXToolbar", ""},
	driver.RoleRadioGroup:   {"AXRadioGroup", ""},
	driver.RoleToggleButton: {"AXCheckBox", "AXToggle"},
	driver.RoleComboBox:     {"AXComboBox", ""},
	driver.RoleDisclosure:   {"AXDisclosureTriangle", ""},
	driver.RoleMeter:        {"AXLevelIndicator", ""},
	driver.RoleStepper:      {"AXIncrementor", ""},
	driver.RoleColorWell:    {"AXColorWell", ""},
	driver.RoleAlertDialog:  {"AXGroup", "AXApplicationAlertDialog"},
	driver.RoleMenu:         {"AXMenu", ""},
	driver.RoleMenuBar:      {"AXMenuBar", ""},
	// AppKit's items show a choice with a mark (AXMenuItemMarkChar).
	driver.RoleMenuItem:         {"AXMenuItem", ""},
	driver.RoleMenuItemCheckBox: {"AXMenuItem", ""},
	driver.RoleMenuItemRadio:    {"AXMenuItem", ""},
	// WebKit's headings, whose value is their level, and landmarks.
	driver.RoleHeading:    {"AXHeading", ""},
	driver.RoleNavigation: {"AXGroup", "AXLandmarkNavigation"},
	driver.RoleRegion:     {"AXGroup", "AXLandmarkRegion"},
	driver.RoleSearch:     {"AXGroup", "AXLandmarkSearch"},
	// The other landmarks, as WebKit's.
	driver.RoleMain:          {"AXGroup", "AXLandmarkMain"},
	driver.RoleBanner:        {"AXGroup", "AXLandmarkBanner"},
	driver.RoleContentInfo:   {"AXGroup", "AXLandmarkContentInfo"},
	driver.RoleComplementary: {"AXGroup", "AXLandmarkComplementary"},
	driver.RoleForm:          {"AXGroup", "AXLandmarkForm"},
	// An article, as WebKit's.
	driver.RoleArticle: {"AXGroup", "AXDocumentArticle"},
	// Live regions, as WebKit's, and a rule, as WebKit's separator.
	driver.RoleLog:       {"AXGroup", "AXApplicationLog"},
	driver.RoleTimer:     {"AXGroup", "AXApplicationTimer"},
	driver.RoleAlert:     {"AXGroup", "AXApplicationAlert"},
	driver.RoleSeparator: {"AXSplitter", ""},
	driver.RoleRowHeader: {"AXCell", ""},
	// Grids and tree grids are tables, as WebKit's.
	driver.RoleGrid:     {"AXTable", ""},
	driver.RoleTreeGrid: {"AXTable", ""},
	// Content removed and added, as WebKit's del and ins.
	driver.RoleDeletion:  {"AXGroup", "AXDeleteStyleGroup"},
	driver.RoleInsertion: {"AXGroup", "AXInsertStyleGroup"},
	// A tab panel is a group, which its role description names.
	driver.RoleTabPanel: {"AXGroup", ""},
}

// orientation returns the NSAccessibilityOrientation of a node, as
// aria-orientation: Vertical (1) or Horizontal (2) where the node says,
// else Horizontal for a slider or a rule, Unknown (0) for others.
func orientation(n driver.AccessNode) int {
	switch {
	case n.States&driver.AccessVertical != 0:
		return 1
	case n.States&driver.AccessHorizontal != 0, n.Role == driver.RoleSlider || n.Role == driver.RoleSeparator:
		return 2
	}
	return 0
}

// errorMessages reports whether a node points at the elements holding its
// error (AXErrorMessageElements, aria-errormessage): only while invalid.
func errorMessages(n driver.AccessNode) bool {
	return len(n.ErrorMessage) > 0 && n.States&driver.AccessInvalid != 0
}

// menuItem reports whether nodes of a role are items of a menu.
func menuItem(r driver.AccessRole) bool {
	return r == driver.RoleMenuItem || r == driver.RoleMenuItemCheckBox || r == driver.RoleMenuItemRadio
}

// markChar returns the mark an item of a menu shows for its choice, as
// AppKit's: a check mark when on, a dash when mixed, none otherwise.
func markChar(n driver.AccessNode) string {
	switch {
	case !menuItem(n.Role):
	case n.States&driver.AccessMixed != 0:
		return "-"
	case n.States&driver.AccessChecked != 0:
		return "✓"
	}
	return ""
}

// chooses reports whether a node is the row of a list, a table or an
// outline that its list chooses, or a cell of a table chosen or not, as
// ARIA's gridcells with aria-selected.
func chooses(n driver.AccessNode) bool {
	return (n.Role == driver.RoleListItem || n.Role == driver.RoleRow || n.Role == driver.RoleTreeItem || cell(n.Role)) && n.States&driver.AccessSelectable != 0
}

func nodeSelected(n driver.AccessNode) bool {
	return n.States&(driver.AccessSelected|driver.AccessChecked) != 0
}

// sortStates are the orders a column's header says its table's rows are
// sorted in.
const sortStates = driver.AccessSortAscending | driver.AccessSortDescending | driver.AccessSortOther

// showsMenu reports whether a node opens a popup as it is pressed, which
// AXShowMenu does, as WebKit's elements with aria-haspopup.
func showsMenu(n driver.AccessNode) bool {
	return n.HasPopup != driver.PopupNone && n.Actions&driver.ActionPress != 0
}

// cell reports whether nodes of a role are cells of a table, headers
// included.
func cell(r driver.AccessRole) bool {
	return r == driver.RoleCell || r == driver.RoleColumnHeader || r == driver.RoleRowHeader
}

// placeCells tells the cells of a table's row where they are, the row
// from 1 or 0 for its header, as NSTableView's cells say
// (AXRowIndexRange, AXColumnIndexRange), the ranges as long as the rows
// and columns they cover (aria-rowspan, aria-colspan), and the header of
// their column among headers, and reports whether one of them is chosen.
// A cell is in the column the app gave it (aria-colindex), else in the
// one after those the cell before it covers.
func (s *surface) placeCells(row *accessElement, index int, headers []uint64) (chosen bool) {
	col := 1
	for _, cid := range row.children {
		c := s.elements[cid]
		if c == nil || !cell(c.node.Role) {
			continue
		}
		if c.node.ColIndex > 0 {
			col = c.node.ColIndex
		}
		r := index
		if c.node.RowIndex > 0 && index > 0 {
			r = c.node.RowIndex
		}
		c.header = 0
		if c.node.Role != driver.RoleColumnHeader {
			for _, h := range headers {
				if hc := s.elements[h]; hc != nil && hc.at[1] > 0 && hc.at[1] <= col && col < hc.at[1]+hc.at[3] {
					c.header = h
					break
				}
			}
		}
		if at := [4]int{r, col, max(c.node.RowSpan, 1), max(c.node.ColSpan, 1)}; c.at != at {
			if r > 0 && (c.at[0] != r || c.at[2] != at[2]) {
				send(c.obj, "setAccessibilityRowIndexRange:", uintptr(r-1), uintptr(at[2]))
			}
			if c.at[1] != col || c.at[3] != at[3] {
				send(c.obj, "setAccessibilityColumnIndexRange:", uintptr(col-1), uintptr(at[3]))
			}
			c.at = at
		}
		col += c.at[3]
		chosen = chosen || chooses(c.node) && nodeSelected(c.node)
	}
	return chosen
}

// rowRole reports whether nodes of a role are rows of a list, a table or
// an outline.
func rowRole(r driver.AccessRole) bool {
	return r == driver.RoleRow || r == driver.RoleListItem || r == driver.RoleTreeItem
}

// ariaGrid returns the value of an attribute of a table's size or a row's
// or a cell's place in it that the app gave (aria-rowcount and the like),
// as WebKit gives them, 0 for none: a cell's row index is its row's unless
// it has one of its own.
func (el *accessElement) ariaGrid(attr string) int {
	n := &el.node
	switch attr {
	case "AXARIARowCount":
		if n.Role.Tabular() {
			return n.RowCount
		}
	case "AXARIAColumnCount":
		if n.Role.Tabular() {
			return n.ColCount
		}
	case "AXARIARowIndex":
		switch {
		case n.Role == driver.RoleRow:
			return n.RowIndex
		case cell(n.Role):
			if n.RowIndex > 0 {
				return n.RowIndex
			}
			if row := el.s.w.b.byAccess[el.parent]; row != nil && row.node.Role == driver.RoleRow {
				return row.node.RowIndex
			}
		}
	case "AXARIAColumnIndex":
		if cell(n.Role) {
			return n.ColIndex
		}
	}
	return 0
}

// ariaGridAttrs are the attributes ariaGrid answers.
var ariaGridAttrs = [...]string{"AXARIARowCount", "AXARIAColumnCount", "AXARIARowIndex", "AXARIAColumnIndex"}

// roleDescription is what the node's role is called: what the app says
// (aria-roledescription), else, for a role AppKit has no name for, the
// name WAI-ARIA gives it.
func roleDescription(n driver.AccessNode) string {
	switch {
	case n.RoleDescription != "":
		return n.RoleDescription
	case n.Role == driver.RoleTabPanel:
		return "tab panel"
	}
	return ""
}

func roleOf(n driver.AccessNode) (role, subrole string) {
	r := accessRoles[n.Role]
	role, subrole = r[0], r[1]
	if n.States&driver.AccessSegment != 0 {
		subrole = "AXSegment" // as NSSegmentedControl's
	}
	// The header of a column that sorts the rows, as NSTableHeaderView's
	// are: VoiceOver reads its sort direction.
	if n.Role == driver.RoleColumnHeader && (n.States&sortStates != 0 || n.Actions&driver.ActionPress != 0) {
		role, subrole = "AXButton", "AXSortButton"
	}
	if n.Role == driver.RoleTextField {
		switch {
		case n.States&driver.AccessSearch != 0:
			subrole = "AXSearchField"
		case n.States&driver.AccessPassword != 0:
			subrole = "AXSecureTextField"
		case n.States&driver.AccessMultiline != 0:
			role = "AXTextArea"
		}
	}
	return role, subrole
}

// expands reports whether a node opens and closes what it shows: the
// triggers of popups and disclosures, an item of a tree with children, or
// anything open.
func expands(n driver.AccessNode) bool {
	switch n.Role {
	case driver.RolePopUpButton, driver.RoleComboBox, driver.RoleDisclosure, driver.RoleMenuButton:
		return true
	}
	return n.States&(driver.AccessExpanded|driver.AccessExpandable) != 0
}

// titled reports whether elements of a role show their name as a title.
func titled(r driver.AccessRole) bool {
	switch r {
	case driver.RoleButton, driver.RoleLink, driver.RoleCheckBox, driver.RoleRadio, driver.RoleSwitch, driver.RolePopUpButton, driver.RoleTab,
		driver.RoleMenuButton, driver.RoleToggleButton, driver.RoleMenuItem, driver.RoleMenuItemCheckBox, driver.RoleMenuItemRadio:
		return true
	}
	return false
}

// secret reports whether n is a password field, whose text, as
// NSSecureTextField's, assistive technology never reads.
func secret(n driver.AccessNode) bool {
	return n.Role == driver.RoleTextField && n.States&driver.AccessPassword != 0
}

// textual reports whether elements of a role edit text: text fields and
// combo boxes.
func textual(r driver.AccessRole) bool {
	return r == driver.RoleTextField || r == driver.RoleComboBox
}

// toggle reports whether elements of a role have their state as their
// value.
func toggle(r driver.AccessRole) bool {
	switch r {
	case driver.RoleCheckBox, driver.RoleRadio, driver.RoleSwitch, driver.RoleTab, driver.RoleToggleButton:
		return true
	}
	return false
}

// valueText reports whether a node of a range has a text for its value, as
// aria-valuetext, which Core-AAM maps to AXValueDescription beside the
// number.
func valueText(n driver.AccessNode) bool { return n.Role.Ranged() && n.Value != "" }

// valueOf returns the value of a node as AppKit wants it: a number for
// toggles, disclosures and ranges, a string for texts.
func valueOf(n driver.AccessNode) id {
	switch {
	case n.Role == driver.RoleDisclosure:
		// 1 while open, as AppKit's disclosure triangles.
		return nsNumberInt(int(n.States&driver.AccessExpanded) / int(driver.AccessExpanded))
	case toggle(n.Role):
		v := 0
		switch {
		case n.States&driver.AccessMixed != 0:
			v = 2
		case n.States&driver.AccessChecked != 0:
			v = 1
		}
		return nsNumberInt(v)
	case n.Role.Ranged():
		if n.Now < n.Min {
			return 0 // a progress of unknown length
		}
		return msgFloatID(class("NSNumber"), sel("numberWithDouble:"), n.Now)
	case n.Role == driver.RoleText:
		return nsString(n.Label)
	case n.Role == driver.RoleHeading && n.Level > 0:
		return nsNumberInt(n.Level)
	}
	if n.Value != "" || textual(n.Role) {
		return nsString(n.Value)
	}
	return 0
}

// apply sets the properties of a node that changed, all of them for a new
// element, and reports whether its value changed.
func (el *accessElement) apply(n driver.AccessNode, fresh bool) (valueChanged bool) {
	o := el.node
	el.node = n
	obj := el.obj
	r, sr := roleOf(n)
	if or, osr := roleOf(o); fresh || r != or || sr != osr {
		if fresh || r != or {
			send(obj, "setAccessibilityRole:", uintptr(nsString(r)))
		}
		if fresh {
			if sr != "" {
				send(obj, "setAccessibilitySubrole:", uintptr(nsString(sr)))
			}
		} else if sr != osr {
			var sub id
			if sr != "" {
				sub = nsString(sr)
			}
			send(obj, "setAccessibilitySubrole:", uintptr(sub))
		}
	}
	if fresh {
		if n.Label != "" {
			if titled(n.Role) {
				send(obj, "setAccessibilityTitle:", uintptr(nsString(n.Label)))
			} else {
				send(obj, "setAccessibilityLabel:", uintptr(nsString(n.Label)))
			}
		}
	} else if n.Label != o.Label || n.Role != o.Role {
		// Controls show their name, which AppKit's own give as their
		// title; other elements are described by it.
		if titled(n.Role) {
			send(obj, "setAccessibilityTitle:", uintptr(nsString(n.Label)))
			send(obj, "setAccessibilityLabel:", 0)
		} else {
			send(obj, "setAccessibilityTitle:", 0)
			send(obj, "setAccessibilityLabel:", uintptr(nsString(n.Label)))
		}
	}
	if fresh || n.States&driver.AccessDisabled != o.States&driver.AccessDisabled {
		send(obj, "setAccessibilityEnabled:", boolArg(n.States&driver.AccessDisabled == 0))
	}
	// Only what opens says whether it is open, and what was open says it
	// closed: AppKit reports AXExpanded once it is set, and VoiceOver
	// then reads "collapsed" on lists and rows that never open.
	if was := !fresh && expands(o); expands(n) || was {
		if !was || n.States&driver.AccessExpanded != o.States&driver.AccessExpanded {
			send(obj, "setAccessibilityExpanded:", boolArg(n.States&driver.AccessExpanded != 0))
		}
	}
	if orient := orientation(n); orient != 0 && fresh || !fresh && orient != orientation(o) {
		send(obj, "setAccessibilityOrientation:", uintptr(orient))
	}
	if n.Role.Ranged() {
		if fresh || n.Min != o.Min || n.Max != o.Max {
			send(obj, "setAccessibilityMinValue:", uintptr(msgFloatID(class("NSNumber"), sel("numberWithDouble:"), n.Min)))
			send(obj, "setAccessibilityMaxValue:", uintptr(msgFloatID(class("NSNumber"), sel("numberWithDouble:"), n.Max)))
		}
	}
	// The state of a toggle is its value; a row's choice is not, which its
	// table tells (AXSelectedRowsChanged).
	toggled := toggle(n.Role) && n.States&(driver.AccessChecked|driver.AccessMixed) != o.States&(driver.AccessChecked|driver.AccessMixed) ||
		n.Role == driver.RoleDisclosure && n.States&driver.AccessExpanded != o.States&driver.AccessExpanded
	if fresh || n.Value != o.Value || n.Now != o.Now || toggled || n.Role == driver.RoleText && n.Label != o.Label ||
		n.Role == driver.RoleHeading && n.Level != o.Level {
		if val := valueOf(n); !fresh || val != 0 {
			send(obj, "setAccessibilityValue:", uintptr(val))
			valueChanged = !fresh
		}
	}
	if n.Level > 0 && n.Role != driver.RoleHeading && (fresh || n.Level != o.Level) {
		// How deep the row of an outline is, from 0.
		send(obj, "setAccessibilityDisclosureLevel:", uintptr(n.Level-1))
	}
	if n.Role == driver.RoleTreeItem && (fresh || n.States&driver.AccessExpanded != o.States&driver.AccessExpanded) {
		send(obj, "setAccessibilityDisclosed:", boolArg(n.States&driver.AccessExpanded != 0))
	}
	if n.PosInSet > 0 && (fresh || n.PosInSet != o.PosInSet) {
		send(obj, "setAccessibilityIndex:", uintptr(n.PosInSet-1))
	} else if n.PosInSet == 0 && n.RowIndex > 0 && rowRole(n.Role) && (fresh || n.RowIndex != o.RowIndex || o.PosInSet != 0) {
		// The row of a grid built only where it shows, which says which
		// of all it is (aria-rowindex).
		send(obj, "setAccessibilityIndex:", uintptr(n.RowIndex-1))
	}
	if chooses(n) && (fresh || !chooses(o) || nodeSelected(n) != nodeSelected(o)) {
		send(obj, "setAccessibilitySelected:", boolArg(nodeSelected(n)))
	}
	if fresh && n.TestID != "" || !fresh && n.TestID != o.TestID {
		var ident id
		if n.TestID != "" {
			ident = nsString(n.TestID)
		}
		send(obj, "setAccessibilityIdentifier:", uintptr(ident))
	}
	if fresh && n.Placeholder != "" || !fresh && n.Placeholder != o.Placeholder {
		var p id
		if n.Placeholder != "" {
			p = nsString(n.Placeholder)
		}
		send(obj, "setAccessibilityPlaceholderValue:", uintptr(p))
	}
	if (n.Role == driver.RoleColumnHeader || n.Role == driver.RoleRowHeader) && (fresh || n.States&sortStates != o.States&sortStates) {
		// NSAccessibilitySortDirection, Unknown for another order.
		dir := 0
		switch {
		case n.States&driver.AccessSortAscending != 0:
			dir = 1
		case n.States&driver.AccessSortDescending != 0:
			dir = 2
		}
		send(obj, "setAccessibilitySortDirection:", uintptr(dir))
	}
	if fresh && n.Description != "" || !fresh && n.Description != o.Description {
		// AppKit's help, which it gives tooltips as.
		var d id
		if n.Description != "" {
			d = nsString(n.Description)
		}
		send(obj, "setAccessibilityHelp:", uintptr(d))
	}
	if textual(n.Role) && (fresh || n.Value != o.Value || n.SelStart != o.SelStart || n.SelEnd != o.SelEnd) {
		text := []rune(n.Value)
		a, b := max(0, min(n.SelStart, len(text))), max(0, min(n.SelEnd, len(text)))
		send(obj, "setAccessibilityNumberOfCharacters:", uintptr(units(text)))
		send(obj, "setAccessibilitySelectedTextRange:", uintptr(units(text[:a])), uintptr(units(text[a:max(a, b)])))
	}
	return valueChanged
}

const accessLeaseTTL = 5 * time.Second

func (s *surface) nowTime() time.Time {
	if s.accessNow != nil {
		return s.accessNow()
	}
	return time.Now()
}

func (s *surface) voiceOverEnabled() bool {
	if s.accessVoiceOver != nil {
		return s.accessVoiceOver()
	}
	ws := workspace()
	return ws != 0 && respondsTo(ws, "isVoiceOverEnabled") && sendBool(ws, "isVoiceOverEnabled")
}

func (s *surface) touchAccess() {
	s.accessLastQuery.Store(s.nowTime().UnixNano())
}

func (s *surface) lastQueryTime() time.Time {
	return time.Unix(0, s.accessLastQuery.Load())
}

// accessRequested starts the content describing its frames when AppKit or an
// assistive technology client queries the surface, refreshing the lease.
func (s *surface) accessRequested() {
	if s.accessDead || s.w.closed {
		return
	}
	s.touchAccess()
	if !s.accessOn {
		s.accessOn = true
		s.send(driver.SurfaceEvent{Kind: driver.AccessibilityOn})
	}
	if s.accessTimer == nil {
		s.scheduleAccessRetire(accessLeaseTTL)
	}
}

func (s *surface) stopAccessTimer() {
	if s.accessTimer != nil {
		s.accessTimer.Stop()
		s.accessTimer = nil
	}
}

func (s *surface) scheduleAccessRetire(d time.Duration) {
	if s.accessDead || s.w == nil || s.w.closed || s.w.b == nil || !s.accessOn {
		return
	}
	s.stopAccessTimer()
	b := s.w.b
	s.accessTimer = time.AfterFunc(d, func() {
		b.post(func() {
			s.accessTimer = nil
			if !s.maybeRetireAccess() && s.accessOn && !s.accessDead && !s.w.closed {
				rem := accessLeaseTTL - s.nowTime().Sub(s.lastQueryTime())
				if rem <= 0 {
					rem = accessLeaseTTL
				}
				s.scheduleAccessRetire(rem)
			}
		})
	})
}

// maybeRetireAccess tears down the accessibility bridge once no VoiceOver
// session or client query has been seen within accessLeaseTTL.
func (s *surface) maybeRetireAccess() bool {
	if !s.accessOn || s.updating || s.accessDead || s.w.closed {
		return false
	}
	if s.voiceOverEnabled() {
		s.touchAccess()
		return false
	}
	if s.nowTime().Sub(s.lastQueryTime()) < accessLeaseTTL {
		return false
	}
	s.accessOn = false
	s.stopAccessTimer()
	s.accessPending = nil
	s.releaseAccessTree()
	s.send(driver.SurfaceEvent{Kind: driver.AccessibilityOff})
	return true
}

var _ driver.DeltaAccessSurface = (*surface)(nil)

// ApplyAccessibilityDelta incrementally applies delta to the surface's cached
// AccessTree and patches only the affected NSAccessibilityElements in place.
func (s *surface) ApplyAccessibilityDelta(delta *driver.AccessDelta) {
	if delta == nil || s.w.closed || s.accessDead {
		return
	}
	if s.tryPatchAccessibilityDelta(delta) {
		return
	}
	base := &s.access
	if s.updating && s.accessPending != nil {
		base = s.accessPending
	}
	next := delta.Apply(base)
	s.UpdateAccessibility(next)
}

type accessMoved struct {
	obj id
	c   driver.TextSelectionChange
}

func accessNodeParentID(n driver.AccessNode, nodes []driver.AccessNode) uint64 {
	if n.ParentID != 0 {
		return n.ParentID
	}
	if n.Parent >= 0 && n.Parent < len(nodes) {
		return nodes[n.Parent].ID
	}
	return 0
}

func isTabularOrListRole(r driver.AccessRole) bool {
	return r == driver.RoleList || r == driver.RoleTree || r.Tabular() ||
		rowRole(r) || cell(r) || r == driver.RoleColumnHeader
}

// tryPatchAccessibilityDelta updates existing cached elements and nodes in O(delta)
// when no structural hierarchy, role, or list/table membership changed.
func (s *surface) tryPatchAccessibilityDelta(delta *driver.AccessDelta) bool {
	if s.updating || delta.Reset || len(delta.Removes) > 0 || len(delta.Orders) > 0 ||
		len(s.elements) == 0 || len(s.access.Nodes) == 0 {
		return false
	}
	if delta.SetFocus && delta.Focus != 0 && s.elements[delta.Focus] == nil {
		return false
	}
	nodes := s.access.Nodes
	for _, u := range delta.Upserts {
		el := s.elements[u.ID]
		if el == nil || el.treeIdx < 0 || el.treeIdx >= len(nodes) || nodes[el.treeIdx].ID != u.ID {
			return false
		}
		old := nodes[el.treeIdx]
		if u.ParentID != accessNodeParentID(old, nodes) {
			return false
		}
		if u.Role != old.Role || u.View != old.View || !slices.Equal(u.Controls, old.Controls) {
			return false
		}
		if isTabularOrListRole(u.Role) {
			return false
		}
		if old.Parent >= 0 && old.Parent < len(nodes) && isTabularOrListRole(nodes[old.Parent].Role) {
			return false
		}
	}

	loadAccess()
	withPool(func() {
		view, win := retain(s.view), retain(s.w.win)
		defer release(view)
		defer release(win)
		s.updating = true
		defer func() {
			s.updating = false
			if s.accessDead {
				s.destroyAccess()
			}
		}()

		var valBuf, busyBuf [4]id
		var selBuf [4]accessMoved
		valueChanged := valBuf[:0]
		busyChanged := busyBuf[:0]
		selMoved := selBuf[:0]

		for _, u := range delta.Upserts {
			el := s.elements[u.ID]
			old := s.access.Nodes[el.treeIdx]
			u.Parent = old.Parent
			u.ParentID = accessNodeParentID(old, s.access.Nodes)

			wasBusy := el.node.States & driver.AccessBusy
			o := &el.node
			if textual(u.Role) && textual(o.Role) && u.Value == o.Value && (u.SelStart != o.SelStart || u.SelEnd != o.SelEnd) {
				selMoved = append(selMoved, accessMoved{el.obj, driver.SelectionChange(u.Value, o.SelStart, o.SelEnd, u.SelStart, u.SelEnd)})
			}
			if el.apply(u, false) {
				valueChanged = append(valueChanged, el.obj)
			}
			if u.States&driver.AccessBusy != wasBusy {
				busyChanged = append(busyChanged, el.obj)
			}
			s.access.Nodes[el.treeIdx] = u
		}

		prevFocus := s.access.Focus
		if delta.SetFocus {
			s.access.Focus = delta.Focus
		}
		if s.w.closed || s.accessDead {
			return
		}
		for _, obj := range valueChanged {
			postNote(obj, "AXValueChanged")
		}
		for _, m := range selMoved {
			postSelectionChange(m.obj, m.c)
		}
		for _, obj := range busyChanged {
			postNote(obj, "AXElementBusyChanged")
		}
		if delta.SetFocus && delta.Focus != prevFocus {
			if el := s.elements[delta.Focus]; el != nil {
				postNote(el.obj, "AXFocusedUIElementChanged")
			}
		}
		for _, text := range delta.Announcements {
			announce(s.w.b.app, text, false)
		}
		for _, text := range delta.Alerts {
			announce(s.w.b.app, text, true)
		}
	})
	if s.accessPending != nil && !s.w.closed && !s.accessDead {
		pending := s.accessPending
		s.accessPending = nil
		s.UpdateAccessibility(pending)
	}
	return true
}

func (s *surface) UpdateAccessibility(tree *driver.AccessTree) {
	if tree == nil || s.w.closed || s.accessDead {
		return
	}
	// AppKit may synchronously reenter through an accessibility notification.
	// Finish one tree before applying the newest nested update: a nested
	// prune must not remove elements the outer transaction still uses.
	if s.updating {
		s.accessPending = tree
		return
	}
	defer func() { s.accessPending = nil }()
	for tree != nil && !s.w.closed && !s.accessDead {
		s.accessPending = nil
		s.updateAccessibility(tree)
		tree = s.accessPending
	}
}

func (s *surface) updateAccessibility(tree *driver.AccessTree) {
	loadAccess()
	withPool(func() {
		// Closing a window during a native callback releases its surface.
		// Keep the receivers alive until this transaction unwinds.
		view, win := retain(s.view), retain(s.w.win)
		defer release(view)
		defer release(win)
		s.updating = true
		defer func() {
			s.updating = false
			if s.accessDead {
				s.destroyAccess()
			}
		}()
		if s.elements == nil {
			s.elements = map[uint64]*accessElement{}
		}
		changed := false
		sc := &s.accessScratch
		sc.prepareTree(len(tree.Nodes))
		objs := sc.objs
		var valueChanged, busyChanged []id
		var selMoved []accessMoved
		for i, n := range tree.Nodes {
			el := s.elements[n.ID]
			if el == nil {
				if sc.fresh == nil {
					sc.fresh = map[uint64]bool{}
				}
				sc.fresh[n.ID] = true
				el = &accessElement{obj: send(send(class("EtchAccessibilityElement"), "alloc"), "init"), s: s}
				s.elements[n.ID] = el
				s.w.b.byAccess[el.obj] = el
				el.apply(n, true)
				changed = true
			} else {
				wasBusy := el.node.States & driver.AccessBusy
				o := &el.node
				if textual(n.Role) && textual(o.Role) && n.Value == o.Value && (n.SelStart != o.SelStart || n.SelEnd != o.SelEnd) {
					selMoved = append(selMoved, accessMoved{el.obj, driver.SelectionChange(n.Value, o.SelStart, o.SelEnd, n.SelStart, n.SelEnd)})
				}
				if el.apply(n, false) {
					valueChanged = append(valueChanged, el.obj)
				}
				if n.States&driver.AccessBusy != wasBusy {
					busyChanged = append(busyChanged, el.obj)
				}
			}
			el.treeIdx = i
			objs[i] = el.obj
		}
		if s.w.closed || s.accessDead {
			return
		}
		children := sc.children
		childObjs := sc.childObjs
		top := sc.top
		topIDs := sc.topIDs
		for i, n := range tree.Nodes {
			if n.Parent < 0 || n.Parent >= len(tree.Nodes) {
				top = append(top, objs[i])
				topIDs = append(topIDs, n.ID)
				continue
			}
			children[n.Parent] = append(children[n.Parent], n.ID)
			childObjs[n.Parent] = append(childObjs[n.Parent], objs[i])
		}
		sc.top, sc.topIDs = top, topIDs
		for i, n := range tree.Nodes {
			el := s.elements[n.ID]
			parent := s.view
			if n.Parent >= 0 && n.Parent < len(tree.Nodes) {
				parent = objs[n.Parent]
			}
			if el.parent != parent {
				el.parent = parent
				send(el.obj, "setAccessibilityParent:", uintptr(parent))
			}
			// An embedded view is inside the element showing it.
			var embedded *window
			if v, ok := n.View.(*window); ok && v.host == s.w && !v.closed && !sc.grafted[v] {
				if sc.grafted == nil {
					sc.grafted = map[*window]bool{}
				}
				embedded, sc.grafted[v] = v, true
				v.accessParent = el.obj
			}
			if !slices.Equal(el.children, children[i]) || el.view != embedded {
				el.children, el.view = append(el.children[:0], children[i]...), embedded
				kids := childObjs[i]
				if embedded != nil {
					kids = append([]id{embedded.embeddedView}, kids...)
				}
				send(el.obj, "setAccessibilityChildren:", uintptr(nsArray(kids...)))
				changed = true
			}
		}
		if s.w.closed || s.accessDead {
			return
		}
		for _, v := range s.w.embeddedViews {
			if !sc.grafted[v] {
				v.accessParent = 0
			}
		}
		// Lists, tables and grids: their rows, those that show, those
		// chosen, and how many they have, built or not. A list's own rows
		// say where they are among all, as do those of a grid the app
		// says (aria-rowindex); the rows of other tables, where among
		// those.
		var selectionChanged, cellsChanged []*accessElement
		var chosenNews []string
		for i, n := range tree.Nodes {
			if n.Role != driver.RoleList && n.Role != driver.RoleTree && !n.Role.Tabular() {
				continue
			}
			el := s.elements[n.ID]
			// The column headers, in the first row that has them, which
			// VoiceOver reads with the cells of their columns.
			headers := sc.headers[:0]
			for _, rid := range children[i] {
				for _, cid := range s.elements[rid].children {
					if s.elements[cid].node.Role == driver.RoleColumnHeader {
						headers = append(headers, cid)
					}
				}
				if len(headers) > 0 {
					break
				}
			}
			sc.headers = headers
			if len(headers) == 0 {
				el.headers = el.headers[:0]
			} else if !slices.Equal(el.headers, headers) {
				el.headers = append(el.headers[:0], headers...)
			}
			rows, rowIDs := sc.rows[:0], sc.rowIDs[:0]
			shown, shownIDs := sc.shown[:0], sc.shownIDs[:0]
			chosen, chosenIDs := sc.chosen[:0], sc.chosenIDs[:0]
			itemsSet := 0
			for _, cid := range children[i] {
				c := s.elements[cid]
				if !rowRole(c.node.Role) || n.SetSize > 0 && c.node.PosInSet == 0 && c.node.RowIndex == 0 {
					if c.node.Role == driver.RoleRow {
						s.placeCells(c, 0, nil)
					}
					continue // a table's header
				}
				index := c.node.PosInSet - 1
				switch {
				case c.node.PosInSet > 0:
				case c.node.RowIndex > 0:
					index = c.node.RowIndex - 1 // set with the row (aria-rowindex)
				default:
					index = len(rows)
					send(c.obj, "setAccessibilityIndex:", uintptr(index))
				}
				rows = append(rows, c.obj)
				rowIDs = append(rowIDs, cid)
				if n.Role == driver.RoleList {
					// The set the items of a list of the app's own say
					// they are in (aria-setsize).
					itemsSet = max(itemsSet, c.node.SetSize)
				}
				if c.node.States&driver.AccessOffscreen == 0 {
					shown = append(shown, c.obj)
					shownIDs = append(shownIDs, cid)
				}
				// A row holding a chosen cell is chosen, as NSTableView
				// tells the cells chosen by their rows: VoiceOver reads a
				// table's choice by them.
				byCells := c.node.Role == driver.RoleRow && s.placeCells(c, index+1, el.headers) && !chooses(c.node)
				if byCells != c.cellRow {
					c.cellRow = byCells
					send(c.obj, "setAccessibilitySelected:", boolArg(byCells || chooses(c.node) && nodeSelected(c.node)))
				}
				if chooses(c.node) && nodeSelected(c.node) || byCells {
					chosen = append(chosen, c.obj)
					chosenIDs = append(chosenIDs, cid)
				}
			}
			sc.rows, sc.rowIDs = rows, rowIDs
			sc.shown, sc.shownIDs = shown, shownIDs
			sc.chosen, sc.chosenIDs = chosen, chosenIDs
			count := n.SetSize
			if count == 0 {
				count = n.RowCount
			}
			if count == 0 {
				count = max(itemsSet, len(rows))
			}
			if count != el.count {
				el.count = count
				send(el.obj, "setAccessibilityRowCount:", uintptr(count))
			}
			isFresh := sc.fresh[n.ID]
			if isFresh || !slices.Equal(el.rows, rowIDs) {
				el.rows = append(el.rows[:0], rowIDs...)
				send(el.obj, "setAccessibilityRows:", uintptr(nsArray(rows...)))
			}
			if isFresh || !slices.Equal(el.shown, shownIDs) {
				el.shown = append(el.shown[:0], shownIDs...)
				send(el.obj, "setAccessibilityVisibleRows:", uintptr(nsArray(shown...)))
			}
			if isFresh || !slices.Equal(el.chosen, chosenIDs) {
				if !isFresh { // a new list's choice did not change
					selectionChanged = append(selectionChanged, el)
				}
				el.chosen = append(el.chosen[:0], chosenIDs...)
				send(el.obj, "setAccessibilitySelectedRows:", uintptr(nsArray(chosen...)))
			}
			// The cells chosen, as a grid's selected gridcells, in its rows.
			cells, cellIDs := sc.cells[:0], sc.cellIDs[:0]
			for _, rid := range children[i] {
				for _, cid := range s.elements[rid].children {
					if c := s.elements[cid]; cell(c.node.Role) && chooses(c.node) && nodeSelected(c.node) {
						cells, cellIDs = append(cells, c.obj), append(cellIDs, cid)
					}
				}
			}
			sc.cells, sc.cellIDs = cells, cellIDs
			if !slices.Equal(el.chosenCells, cellIDs) {
				if !isFresh {
					cellsChanged = append(cellsChanged, el)
					// The cells whose choice changed tell it too, as
					// WebKit's gridcells do; VoiceOver reads it of
					// neither, so a cell chosen, not new, where the focus
					// is not is read out, as the focus would read it.
					for _, cid := range cellIDs {
						if !slices.Contains(el.chosenCells, cid) {
							cellsChanged = append(cellsChanged, s.elements[cid])
							if cid != tree.Focus && !sc.fresh[cid] && s.elements[cid].node.Label != "" {
								chosenNews = append(chosenNews, s.elements[cid].node.Label)
							}
						}
					}
					for _, cid := range el.chosenCells {
						if c := s.elements[cid]; c != nil && !slices.Contains(cellIDs, cid) {
							cellsChanged = append(cellsChanged, c)
						}
					}
				}
				el.chosenCells = append(el.chosenCells[:0], cellIDs...)
				send(el.obj, "setAccessibilitySelectedCells:", uintptr(nsArray(cells...)))
			}
		}
		if s.w.closed || s.accessDead {
			return
		}
		if s.topLevel == 0 || !slices.Equal(s.topIDs, topIDs) {
			release(s.topLevel)
			s.topLevel = retain(nsArray(top...))
			s.topIDs = append(s.topIDs[:0], topIDs...)
		}
		// Commit the updated tree before posting any synchronous AX
		// notification (including AXUIElementDestroyed) so VoiceOver
		// re-entrancy sees committed focus/bounds and nested deltas apply
		// against the new tree rather than rolling it back.
		prevFocus := s.access.Focus
		announcements, alerts := tree.Announcements, tree.Alerts
		s.access = *tree
		s.access.Announcements, s.access.Alerts = nil, nil
		if len(s.elements) != len(tree.Nodes) || len(sc.fresh) > 0 {
			if sc.live == nil {
				sc.live = make(map[uint64]bool, len(tree.Nodes))
			}
			for _, n := range tree.Nodes {
				sc.live[n.ID] = true
			}
			for nid, el := range s.elements {
				if !sc.live[nid] {
					postNote(el.obj, "AXUIElementDestroyed")
					delete(s.w.b.byAccess, el.obj)
					detachAccessElement(el.obj)
					release(el.obj)
					delete(s.elements, nid)
					changed = true
				}
			}
		}
		if s.w.closed || s.accessDead {
			return
		}
		// What the elements control (aria-controls), among those left.
		for _, n := range tree.Nodes {
			el := s.elements[n.ID]
			if el == nil || len(n.Controls) == 0 && len(el.linked) == 0 {
				continue
			}
			linked := sc.linked[:0]
			for _, cid := range n.Controls {
				if c := s.elements[cid]; c != nil {
					linked = append(linked, c.obj)
				}
			}
			sc.linked = linked
			if !slices.Equal(el.linked, linked) {
				el.linked = append(el.linked[:0], linked...)
				send(el.obj, "setAccessibilityLinkedUIElements:", uintptr(nsArray(linked...)))
			}
		}
		if s.w.closed || s.accessDead {
			return
		}
		if changed {
			postNote(s.view, "AXLayoutChanged")
		}
		for _, obj := range valueChanged {
			postNote(obj, "AXValueChanged")
		}
		for _, m := range selMoved {
			postSelectionChange(m.obj, m.c)
		}
		for _, el := range selectionChanged {
			postNote(el.obj, "AXSelectedRowsChanged")
		}
		for _, el := range cellsChanged {
			postNote(el.obj, "AXSelectedCellsChanged")
		}
		for _, obj := range busyChanged {
			postNote(obj, "AXElementBusyChanged")
		}
		if s.access.Focus != prevFocus {
			if el := s.elements[s.access.Focus]; el != nil {
				postNote(el.obj, "AXFocusedUIElementChanged")
			}
		}
		for _, text := range chosenNews {
			announce(s.w.b.app, text, false)
		}
		for _, text := range announcements {
			announce(s.w.b.app, text, false)
		}
		for _, text := range alerts {
			announce(s.w.b.app, text, true)
		}
	})
}

// detachAccessElement clears strong ObjC object-graph properties on an
// NSAccessibilityElement after AXUIElementDestroyed and before release so
// cyclic aria-controls or container references cannot leak native elements.
func detachAccessElement(obj id) {
	if obj == 0 {
		return
	}
	send(obj, "setAccessibilityChildren:", 0)
	send(obj, "setAccessibilityLinkedUIElements:", 0)
	send(obj, "setAccessibilityRows:", 0)
	send(obj, "setAccessibilityVisibleRows:", 0)
	send(obj, "setAccessibilitySelectedRows:", 0)
	send(obj, "setAccessibilitySelectedCells:", 0)
	send(obj, "setAccessibilityParent:", 0)
}

// destroyAccess permanently retires a closing surface before notifying AppKit.
// A notification may reenter this method or UpdateAccessibility, so detach
// ownership first and defer releasing elements that an active update uses.
func (s *surface) destroyAccess() {
	s.accessDead = true
	s.accessOn = false
	s.stopAccessTimer()
	s.accessPending = nil
	if s.updating {
		return
	}
	s.releaseAccessTree()
}

func (s *surface) releaseAccessTree() {
	elements, top := s.elements, s.topLevel
	s.elements, s.topLevel, s.topIDs, s.access, s.accessScratch = nil, 0, nil, driver.AccessTree{}, accessScratch{}
	for _, v := range s.w.embeddedViews {
		v.accessParent = 0
	}
	for _, el := range elements {
		delete(s.w.b.byAccess, el.obj)
		postNote(el.obj, "AXUIElementDestroyed")
		detachAccessElement(el.obj)
		release(el.obj)
	}
	release(top)
}

// accessAt returns the innermost element at a point of the view.
func (s *surface) accessAt(x, y float64) id {
	found := id(0)
	for _, n := range s.access.Nodes {
		b := n.Bounds
		if x >= b.X && y >= b.Y && x < b.X+b.W && y < b.Y+b.H {
			if el := s.elements[n.ID]; el != nil {
				found = el.obj // later nodes are deeper or above
			}
		}
	}
	return found
}

// screenRect converts a rectangle of the view to the screen.
func (s *surface) screenRect(b driver.RectF) NSRect {
	inWindow := msgConvertRectView(s.view, sel("convertRect:toView:"), NSRect{Origin: NSPoint{b.X, b.Y}, Size: NSSize{b.W, b.H}}, 0)
	return msgRectToRect(s.w.win, sel("convertRectToScreen:"), inWindow)
}

func (b *Backend) accessElementOf(obj id) *accessElement {
	el := b.byAccess[obj]
	if el == nil || el.s.w.closed {
		return nil
	}
	el.s.touchAccess()
	return el
}

// act sends an action of assistive technology to the content.
func (el *accessElement) act(a driver.AccessActionKind, text string) bool {
	if el.s.updating {
		return false
	}
	el.s.send(driver.SurfaceEvent{Kind: driver.AccessAction, ID: el.node.ID, Action: a, Text: text})
	return true
}

// legacyActions are the actions of nodes by their names in AppKit's older
// API: AXScrollToVisible is NSAccessibilityScrollToVisibleAction, which
// AppKit exports only since macOS 26.
var legacyActions = []struct {
	name   string
	action driver.AccessActions
	kind   driver.AccessActionKind
}{
	{"AXPress", driver.ActionPress, driver.AccessPress},
	{"AXIncrement", driver.ActionIncrement, driver.AccessIncrement},
	{"AXDecrement", driver.ActionDecrement, driver.AccessDecrement},
	{"AXScrollToVisible", driver.ActionScrollIntoView, driver.AccessScrollIntoView},
}

func registerAccessClass() {
	if hasClass("EtchAccessibilityElement") {
		return
	}
	b := func() *Backend { return theBackend }
	allowed := map[string]driver.AccessActions{
		"accessibilityPerformPress":     driver.ActionPress,
		"accessibilityPerformIncrement": driver.ActionIncrement,
		"accessibilityPerformDecrement": driver.ActionDecrement,
		"setAccessibilityValue:":        driver.ActionSetValue,
		"setAccessibilitySelectedText:": driver.ActionSetValue,
		"setAccessibilityFocused:":      driver.ActionFocus,
		"setAccessibilityDisclosed:":    driver.ActionExpand,
	}
	classDef("EtchAccessibilityElement", "NSAccessibilityElement", nil, []objc.MethodDef{
		method("accessibilityFrame", func(self id, _ objc.SEL) NSRect {
			if el := b().accessElementOf(self); el != nil {
				return el.s.screenRect(el.node.Bounds)
			}
			return NSRect{}
		}),
		// What the app calls the element's role, as WebKit says
		// aria-roledescription, else AppKit's name of it.
		method("accessibilityRoleDescription", func(self id, cmd objc.SEL) id {
			if el := b().accessElementOf(self); el != nil && roleDescription(el.node) != "" {
				return nsString(roleDescription(el.node))
			}
			return sendSuper(self, "EtchAccessibilityElement", cmd)
		}),
		method("isAccessibilityFocused", func(self id, _ objc.SEL) bool {
			el := b().accessElementOf(self)
			return el != nil && el.s.access.Focus == el.node.ID
		}),
		// AXInvalid, which the newer API lacks, says a value is not valid,
		// as WebKit's fields do, AXMenuItemMarkChar what an item of a
		// menu shows of its choice, AXElementBusy that the content is
		// about to change, AXARIACurrent which item of those around it the
		// element is the current one of, and AXAutocompleteValue what a
		// text field's suggestions complete, as WebKit's say aria-busy,
		// aria-current and aria-autocomplete.
		method("accessibilityAttributeNames", func(self id, cmd objc.SEL) id {
			names := sendSuper(self, "EtchAccessibilityElement", cmd)
			el := b().accessElementOf(self)
			if el == nil {
				return names
			}
			m := autorelease(send(names, "mutableCopy"))
			addAttr := func(s string) { sendSel1(m, sel("addObject:"), uintptr(cachedNSString(s))) }
			addAttrUnique := func(s string) {
				a := uintptr(cachedNSString(s))
				if byte(sendSel1(m, sel("containsObject:"), a)) == 0 {
					sendSel1(m, sel("addObject:"), a)
				}
			}
			if el.node.States&driver.AccessInvalid != 0 {
				addAttr("AXInvalid")
			}
			// The elements holding its error, as WebKit's say
			// aria-errormessage.
			if errorMessages(el.node) {
				addAttr("AXErrorMessageElements")
			}
			if menuItem(el.node.Role) {
				addAttr("AXMenuItemMarkChar")
			}
			// The kind of popup the element opens, as WebKit's say
			// aria-haspopup.
			if el.node.HasPopup != driver.PopupNone {
				addAttr("AXPopupValue")
			}
			addAttr("AXElementBusy")
			// Whether it can be used: the older API does not list or answer
			// AXEnabled for what setAccessibilityEnabled: set, and VoiceOver
			// would read every disabled control as available.
			addAttr("AXEnabled")
			// Where a cell is and whether it is chosen, and the cells a
			// table has chosen, which AppKit's names of an AXCell and an
			// AXTable leave out though their setters are called.
			switch r := el.node.Role; {
			case cell(r):
				addAttrUnique("AXRowIndexRange")
				addAttrUnique("AXColumnIndexRange")
				if chooses(el.node) {
					addAttrUnique("AXSelected")
				}
				if el.header != 0 {
					addAttrUnique("AXColumnHeaderUIElements")
				}
				if r != driver.RoleCell {
					addAttrUnique("AXSortDirection") // as WebKit's headers
				}
			case r.Tabular():
				addAttrUnique("AXSelectedRows")
				addAttrUnique("AXSelectedCells")
				if el.headers != nil {
					addAttrUnique("AXColumnHeaderUIElements")
				}
			}
			if roleDescription(el.node) != "" {
				addAttrUnique("AXRoleDescription")
			}
			// What describes it (Description, DescribedBy, ErrorMessage),
			// which the older API neither lists nor answers for what
			// setAccessibilityHelp: set, as it does AXEnabled.
			if el.node.Description != "" {
				addAttrUnique("AXHelp")
			}
			if el.node.Current != driver.CurrentNone {
				addAttr("AXARIACurrent")
			}
			if el.node.AutoComplete != driver.AutoCompleteNone {
				addAttr("AXAutocompleteValue")
			}
			// How a live region is read, as WebKit's say aria-live,
			// aria-atomic and aria-relevant.
			if live, _ := el.node.Role.Live(); live != "" {
				addAttr("AXARIALive")
				addAttr("AXARIAAtomic")
				addAttr("AXARIARelevant")
			}
			if valueText(el.node) {
				addAttr("AXValueDescription")
			}
			// The keys that press or focus it, as WebKit's elements say
			// aria-keyshortcuts.
			if el.node.KeyShortcuts != "" {
				addAttr("AXKeyShortcutsValue")
			}
			// The size of a grid, and the place of its rows and cells, as
			// WebKit's say aria-rowcount and the like.
			for _, attr := range ariaGridAttrs {
				if el.ariaGrid(attr) > 0 {
					addAttr(attr)
				}
			}
			return m
		}),
		method("accessibilityAttributeValue:", func(self id, cmd objc.SEL, attr id) id {
			if el := b().accessElementOf(self); el != nil {
				switch stringOf(attr) {
				case "AXInvalid":
					if el.node.States&driver.AccessInvalid != 0 {
						return nsString("true")
					}
				case "AXErrorMessageElements":
					if errorMessages(el.node) {
						objs := make([]id, 0, len(el.node.ErrorMessage))
						for _, mid := range el.node.ErrorMessage {
							if m := el.s.elements[mid]; m != nil {
								objs = append(objs, m.obj)
							}
						}
						return nsArray(objs...)
					}
				case "AXMenuItemMarkChar":
					if m := markChar(el.node); m != "" {
						return nsString(m)
					}
					if menuItem(el.node.Role) {
						return 0
					}
				case "AXPopupValue":
					if p := el.node.HasPopup; p != driver.PopupNone {
						return nsString(p.String())
					}
				case "AXElementBusy":
					return nsBool(el.node.States&driver.AccessBusy != 0)
				case "AXEnabled":
					return nsBool(el.node.States&driver.AccessDisabled == 0)
				// What describes it, as the newer API's accessibilityHelp:
				// its error first while invalid, then its description, a
				// line each.
				case "AXHelp":
					if el.node.Description != "" {
						return nsString(el.node.Description)
					}
					return 0
				// The role and subrole the newer API was given, so that
				// both APIs agree: AppKit's answer here missed a header
				// made a sort button, and a grid's table.
				case "AXRole", "AXSubrole":
					role, subrole := roleOf(el.node)
					if stringOf(attr) == "AXRole" {
						return nsString(role)
					}
					if subrole != "" {
						return nsString(subrole)
					}
					return 0
				// The role description the app gives, which AppKit's
				// answer here leaves out though accessibilityRoleDescription
				// gives it.
				case "AXRoleDescription":
					if roleDescription(el.node) != "" {
						return nsString(roleDescription(el.node))
					}
				case "AXSelected":
					if cell(el.node.Role) && chooses(el.node) {
						return nsBool(nodeSelected(el.node))
					}
					if el.cellRow {
						return nsBool(true)
					}
				case "AXRowIndexRange", "AXColumnIndexRange":
					i, n := el.at[0], el.at[2]
					if stringOf(attr) == "AXColumnIndexRange" {
						i, n = el.at[1], el.at[3]
					}
					if cell(el.node.Role) && i > 0 {
						return send(class("NSValue"), "valueWithRange:", uintptr(i-1), uintptr(n))
					}
				case "AXSelectedCells", "AXSelectedRows", "AXColumnHeaderUIElements":
					attrName := stringOf(attr)
					var ids []uint64
					switch {
					case el.node.Role.Tabular() && attrName == "AXSelectedCells":
						ids = el.chosenCells
					case el.node.Role.Tabular() && attrName == "AXSelectedRows":
						ids = el.chosen
					case el.node.Role.Tabular():
						ids = el.headers
					case cell(el.node.Role) && el.header != 0 && attrName == "AXColumnHeaderUIElements":
						ids = []uint64{el.header}
					default:
						return sendSuper(self, "EtchAccessibilityElement", cmd, uintptr(attr))
					}
					objs := make([]id, 0, len(ids))
					for _, cid := range ids {
						if c := el.s.elements[cid]; c != nil {
							objs = append(objs, c.obj)
						}
					}
					return nsArray(objs...)
				case "AXSortDirection":
					if r := el.node.Role; r == driver.RoleColumnHeader || r == driver.RoleRowHeader {
						switch {
						case el.node.States&driver.AccessSortAscending != 0:
							return nsString("AXAscendingSortDirection")
						case el.node.States&driver.AccessSortDescending != 0:
							return nsString("AXDescendingSortDirection")
						}
						return nsString("AXUnknownSortDirection")
					}
				case "AXARIACurrent":
					if c := el.node.Current; c != driver.CurrentNone {
						return nsString(c.String())
					}
				case "AXAutocompleteValue":
					if a := el.node.AutoComplete; a != driver.AutoCompleteNone {
						return nsString(a.String())
					}
				case "AXARIALive", "AXARIAAtomic", "AXARIARelevant":
					if live, atomic := el.node.Role.Live(); live != "" {
						switch stringOf(attr) {
						case "AXARIALive":
							return nsString(live)
						case "AXARIAAtomic":
							return nsBool(atomic)
						}
						return nsString("additions text") // ARIA's default
					}
				case "AXValueDescription":
					if valueText(el.node) {
						return nsString(el.node.Value)
					}
				case "AXKeyShortcutsValue":
					if el.node.KeyShortcuts != "" {
						return nsString(el.node.KeyShortcuts)
					}
				case "AXARIARowCount", "AXARIAColumnCount", "AXARIARowIndex", "AXARIAColumnIndex":
					if v := el.ariaGrid(stringOf(attr)); v > 0 {
						return nsNumberInt(v)
					}
				}
			}
			return sendSuper(self, "EtchAccessibilityElement", cmd, uintptr(attr))
		}),
		// The older API asks which attributes are settable, which
		// NSAccessibilityElement does not answer (calling super throws):
		// AppKit's answer without it is the attributes of the setters the
		// class overrides, AXValue, AXFocused and a row's AXDisclosing,
		// kept but for the value of a read-only element, which is not
		// settable, as WebKit's.
		method("accessibilityIsAttributeSettable:", func(self id, _ objc.SEL, attr id) bool {
			el := b().accessElementOf(self)
			if el == nil {
				return false
			}
			switch stringOf(attr) {
			case "AXValue":
				// Nor is the value of anything read-only (aria-readonly),
				// disabled, or without ActionSetValue settable.
				if el.node.States&(driver.AccessReadOnly|driver.AccessDisabled) != 0 {
					return false
				}
				return (textual(el.node.Role) || el.node.Role.Ranged()) && el.node.Actions&driver.ActionSetValue != 0
			case "AXSelectedText":
				return textual(el.node.Role) && el.node.Actions&driver.ActionSetValue != 0
			case "AXFocused":
				return true
			case "AXDisclosing":
				return el.node.Role == driver.RoleTreeItem
			}
			return false
		}),
		method("isAccessibilitySelectorAllowed:", func(self id, cmd objc.SEL, selector objc.SEL) bool {
			if el := b().accessElementOf(self); el != nil {
				if selector == sel("accessibilityPerformShowMenu") {
					return showsMenu(el.node)
				}
				for name, action := range allowed {
					if sel(name) == selector {
						return el.node.Actions&action != 0
					}
				}
			}
			return byte(sendSuper(self, "EtchAccessibilityElement", cmd, uintptr(selector))) != 0
		}),
		// Scrolling into view is an action of the older API alone, which
		// VoiceOver asks for as it moves to what is out of view: answering
		// it, an element answers for all its actions there.
		method("accessibilityActionNames", func(self id, _ objc.SEL) id {
			var names []id
			if el := b().accessElementOf(self); el != nil {
				for _, a := range legacyActions {
					if el.node.Actions&a.action != 0 {
						names = append(names, nsString(a.name))
					}
				}
				if showsMenu(el.node) {
					names = append(names, nsString("AXShowMenu"))
				}
			}
			return nsArray(names...)
		}),
		method("accessibilityActionDescription:", func(self id, _ objc.SEL, action id) id {
			r, _, _ := purego.SyscallN(actionDescription, uintptr(action))
			return id(r)
		}),
		method("accessibilityPerformAction:", func(self id, _ objc.SEL, action id) {
			el := b().accessElementOf(self)
			if el == nil {
				return
			}
			name := stringOf(action)
			for _, a := range legacyActions {
				if a.name == name && el.node.Actions&a.action != 0 {
					el.act(a.kind, "")
				}
			}
			if name == "AXShowMenu" && showsMenu(el.node) {
				el.act(driver.AccessPress, "")
			}
		}),
		method("accessibilityPerformPress", func(self id, _ objc.SEL) bool {
			el := b().accessElementOf(self)
			return el != nil && el.act(driver.AccessPress, "")
		}),
		// Opening the popup of an element having one (aria-haspopup),
		// which pressing it does.
		method("accessibilityPerformShowMenu", func(self id, _ objc.SEL) bool {
			el := b().accessElementOf(self)
			return el != nil && showsMenu(el.node) && el.act(driver.AccessPress, "")
		}),
		method("accessibilityPerformIncrement", func(self id, _ objc.SEL) bool {
			el := b().accessElementOf(self)
			return el != nil && el.act(driver.AccessIncrement, "")
		}),
		method("accessibilityPerformDecrement", func(self id, _ objc.SEL) bool {
			el := b().accessElementOf(self)
			return el != nil && el.act(driver.AccessDecrement, "")
		}),
		// Opening and closing a row of an outline, as VoiceOver does.
		method("setAccessibilityDisclosed:", func(self id, cmd objc.SEL, open bool) {
			sendSuper(self, "EtchAccessibilityElement", cmd, boolArg(open))
			if el := b().accessElementOf(self); el != nil && el.node.Actions&driver.ActionExpand != 0 {
				kind := driver.AccessCollapse
				if open {
					kind = driver.AccessExpand
				}
				el.act(kind, "")
			}
		}),
		method("setAccessibilityFocused:", func(self id, _ objc.SEL, focused bool) {
			if el := b().accessElementOf(self); el != nil && focused {
				el.act(driver.AccessFocus, "")
			}
		}),
		method("setAccessibilityValue:", func(self id, cmd objc.SEL, value id) {
			// What assistive technology writes to a password field is
			// not kept, or any other could read it back; the content's
			// own value, empty, still is.
			el := b().accessElementOf(self)
			if el == nil || !secret(el.node) || el.s.updating {
				sendSuper(self, "EtchAccessibilityElement", cmd, uintptr(value))
			}
			if el != nil && el.node.States&(driver.AccessReadOnly|driver.AccessDisabled) == 0 &&
				(textual(el.node.Role) || el.node.Role.Ranged()) && el.node.Actions&driver.ActionSetValue != 0 {
				var valStr string
				if value != 0 {
					if sendBool(value, "isKindOfClass:", uintptr(class("NSNumber"))) {
						valStr = goString(send(value, "stringValue"))
					} else {
						valStr = stringOf(value)
					}
				}
				el.act(driver.AccessSetValue, valStr)
			}
		}),
		// Typing into a text field over its selection, as Voice Control,
		// dictation and automation insert text (kAXSelectedTextAttribute).
		method("setAccessibilitySelectedText:", func(self id, cmd objc.SEL, text id) {
			el := b().accessElementOf(self)
			if el == nil || !secret(el.node) {
				sendSuper(self, "EtchAccessibilityElement", cmd, uintptr(text))
			}
			if el != nil && textual(el.node.Role) && el.node.Actions&driver.ActionSetValue != 0 {
				el.act(driver.AccessInsertText, stringOf(text))
			}
		}),
		// Moving the selection of a text field, as VoiceOver does.
		method("setAccessibilitySelectedTextRange:", func(self id, cmd objc.SEL, r nsRange) {
			sendSuper(self, "EtchAccessibilityElement", cmd, uintptr(r.Location), uintptr(r.Length))
			el := b().accessElementOf(self)
			if el == nil || !textual(el.node.Role) || el.s.updating {
				return
			}
			u := utf16.Encode([]rune(el.node.Value))
			lo := int(min(r.Location, uint(len(u))))
			hi := int(min(uint(lo)+r.Length, uint(len(u))))
			start := len(utf16.Decode(u[:lo]))
			end := start + len(utf16.Decode(u[lo:hi]))
			el.s.send(driver.SurfaceEvent{Kind: driver.AccessAction, ID: el.node.ID, Action: driver.AccessSelectText, From: start, To: end})
		}),
		// The text of text fields, for reading by characters and lines.
		method("accessibilityStringForRange:", func(self id, _ objc.SEL, r nsRange) id {
			el := b().accessElementOf(self)
			if el == nil {
				return 0
			}
			u := utf16.Encode([]rune(el.node.Value))
			lo := int(min(r.Location, uint(len(u))))
			hi := int(min(uint(lo)+r.Length, uint(len(u))))
			return nsString(string(utf16.Decode(u[lo:hi])))
		}),
		// The formats of a rich text's runs, as NSTextView gives them, in
		// accessibility's own keys: VoiceOver reads them as bold, italic,
		// links.
		method("accessibilityAttributedStringForRange:", func(self id, _ objc.SEL, r nsRange) id {
			el := b().accessElementOf(self)
			if el == nil {
				return 0
			}
			return attributedAccessString(&el.node, r)
		}),
		// Lines of the text, which VoiceOver reads by: a line ends after
		// its line feed, as the Windows and Linux bridges take lines.
		method("accessibilityLineForIndex:", func(self id, _ objc.SEL, i int) int {
			if el := b().accessElementOf(self); el != nil {
				return driver.LineOfUnit(el.node.Value, i)
			}
			return 0
		}),
		method("accessibilityRangeForLine:", func(self id, _ objc.SEL, line int) nsRange {
			if el := b().accessElementOf(self); el != nil {
				if start, n, ok := driver.LineUnits(el.node.Value, line); ok {
					return nsRange{Location: uint(start), Length: uint(n)}
				}
			}
			return nsRange{Location: nsNotFound}
		}),
		// The line the caret is on, which VoiceOver reads as it moves,
		// and the text in view, found as asked rather than every frame,
		// as they take a walk through the text.
		method("accessibilityInsertionPointLineNumber", func(self id, _ objc.SEL) int {
			el := b().accessElementOf(self)
			if el == nil {
				return 0
			}
			line, i := 0, 0
			for _, r := range el.node.Value {
				if i >= el.node.SelStart {
					break
				}
				if r == '\n' {
					line++
				}
				i++
			}
			return line
		}),
		method("accessibilityVisibleCharacterRange", func(self id, _ objc.SEL) nsRange {
			el := b().accessElementOf(self)
			if el == nil {
				return nsRange{}
			}
			n := &el.node
			if len(n.LineBoxes) == 0 {
				return nsRange{Length: uint(units([]rune(n.Value)))}
			}
			first, _, _ := driver.LineUnits(n.Value, n.LineBoxes[0].Line)
			start, count, _ := driver.LineUnits(n.Value, n.LineBoxes[len(n.LineBoxes)-1].Line)
			return nsRange{Location: uint(first), Length: uint(max(start+count-first, 0))}
		}),
		// Where a range shows, which VoiceOver's cursor outlines: the
		// lines it is on, as the content laid them out, else the element.
		method("accessibilityFrameForRange:", func(self id, _ objc.SEL, r nsRange) NSRect {
			if el := b().accessElementOf(self); el != nil {
				lo := int(min(r.Location, uint(1<<31)))
				n := int(min(r.Length, uint(1<<31)))
				return el.s.screenRect(driver.RangeBounds(&el.node, lo, n))
			}
			return NSRect{}
		}),
	})
}

// accessViewMethods are the methods of the surface view that make it the
// container of the elements.
func accessViewMethods() []objc.MethodDef {
	b := func() *Backend { return theBackend }
	return []objc.MethodDef{
		method("isAccessibilityElement", func(self id, _ objc.SEL) bool { return false }),
		method("accessibilityChildren", func(self id, _ objc.SEL) id {
			s := b().surfaceOf(self)
			if s == nil {
				return 0
			}
			s.accessRequested()
			if s.topLevel == 0 {
				return nsArray()
			}
			return s.topLevel
		}),
		method("accessibilityHitTest:", func(self id, _ objc.SEL, p NSPoint) id {
			s := b().surfaceOf(self)
			if s == nil {
				return self
			}
			loadAccess()
			s.accessRequested()
			inWindow := msgPointToPoint(s.w.win, sel("convertPointFromScreen:"), p)
			v := msgPointFromView(self, sel("convertPoint:fromView:"), inWindow, 0)
			if obj := s.accessAt(v.X, v.Y); obj != 0 {
				return obj
			}
			return self
		}),
		method("accessibilityFocusedUIElement", func(self id, _ objc.SEL) id {
			s := b().surfaceOf(self)
			if s == nil {
				return self
			}
			s.accessRequested()
			if el := s.elements[s.access.Focus]; el != nil {
				return el.obj
			}
			return self
		}),
	}
}
