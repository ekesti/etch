package input

import (
	"ekesti.dev/etch/gfx/geom"
	"slices"
	// AccessTree is the content of a surface for assistive technology, such as
	// screen readers: the elements a user can perceive and act on.
)

type AccessTree struct {
	// Nodes are the elements in tree order: a parent before its children.
	Nodes []AccessNode
	// Focus is the ID of the element with the keyboard focus, 0 for none.
	Focus uint64
	// Announcements are texts for assistive technology to read out once,
	// after what it is reading, as the title of a page shown or a toast:
	// news the focus does not bring.
	Announcements []string
	// Alerts are texts to read out at once, interrupting what is being
	// read: what an alert (RoleAlert) shows as it appears or changes, as
	// ARIA's assertive live regions.
	Alerts []string
}

// AccessChildOrder specifies an explicit sibling child sequence under ParentID
// (0 means top-level nodes) for incremental AccessDelta updates.
type AccessChildOrder struct {
	ParentID uint64
	Children []uint64
}

// AccessDelta describes an incremental accessibility update keyed by stable
// node ID so retained UI trees avoid full-tree rebuilds on small changes.
type AccessDelta struct {
	Reset         bool
	Upserts       []AccessNode
	Removes       []uint64
	Orders        []AccessChildOrder
	SetFocus      bool
	Focus         uint64
	Announcements []string
	Alerts        []string
}

// Apply builds an updated AccessTree by applying d to prev. Upserts match by
// stable node ID, Removes cascade to descendants, Orders reorders children under
// specified parents, and Parent indices are resolved in parent-before-child order.
func (d *AccessDelta) Apply(prev *AccessTree) *AccessTree {
	if d == nil {
		return prev
	}
	if !d.Reset && prev != nil && len(d.Removes) == 0 && len(d.Orders) == 0 && len(d.Upserts) <= 8 {
		if fast, ok := d.applySmall(prev); ok {
			return fast
		}
	}
	var out AccessTree
	if !d.Reset && prev != nil {
		out.Nodes = make([]AccessNode, len(prev.Nodes))
		copy(out.Nodes, prev.Nodes)
		for i := range out.Nodes {
			if out.Nodes[i].ParentID == 0 && out.Nodes[i].Parent >= 0 && out.Nodes[i].Parent < len(prev.Nodes) {
				out.Nodes[i].ParentID = prev.Nodes[out.Nodes[i].Parent].ID
			}
		}
		out.Focus = prev.Focus
	}
	if len(d.Removes) > 0 && len(out.Nodes) > 0 {
		removed := make(map[uint64]bool, len(d.Removes))
		for _, id := range d.Removes {
			removed[id] = true
		}
		// Cascade removal in tree order (and repeat if out-of-order parents existed).
		changed := true
		for changed {
			changed = false
			for _, n := range out.Nodes {
				if !removed[n.ID] && n.ParentID != 0 && removed[n.ParentID] {
					removed[n.ID] = true
					changed = true
				}
			}
		}
		kept := out.Nodes[:0]
		for _, n := range out.Nodes {
			if !removed[n.ID] {
				kept = append(kept, n)
			}
		}
		out.Nodes = kept
	}
	indexByID := make(map[uint64]int, len(out.Nodes)+len(d.Upserts))
	for i, n := range out.Nodes {
		indexByID[n.ID] = i
	}
	for _, u := range d.Upserts {
		if idx, ok := indexByID[u.ID]; ok {
			out.Nodes[idx] = u
		} else {
			indexByID[u.ID] = len(out.Nodes)
			out.Nodes = append(out.Nodes, u)
		}
	}
	d.finishApply(&out, indexByID)
	return &out
}

// ApplyInPlaceIndexed mutates prev in place when non-nil, reusing its node
// slice and the caller-owned indexByID map to avoid full-tree copies on every
// accessibility update. It returns the updated tree and whether node IDs,
// parent links, or ordering changed (requiring callers to rebuild child indices).
// Callers must own prev exclusively while calling ApplyInPlaceIndexed.
func (d *AccessDelta) ApplyInPlaceIndexed(prev *AccessTree, indexByID map[uint64]int) (*AccessTree, bool) {
	if d == nil {
		return prev, false
	}
	if !d.Reset && prev != nil && len(d.Removes) == 0 && len(d.Orders) == 0 && len(indexByID) == len(prev.Nodes) {
		sameStruct := true
		for i := range d.Upserts {
			u := &d.Upserts[i]
			idx, ok := indexByID[u.ID]
			if !ok || idx < 0 || idx >= len(prev.Nodes) {
				sameStruct = false
				break
			}
			old := &prev.Nodes[idx]
			oldPID := old.ParentID
			if oldPID == 0 && old.Parent >= 0 && old.Parent < len(prev.Nodes) {
				oldPID = prev.Nodes[old.Parent].ID
			}
			if oldPID != u.ParentID {
				sameStruct = false
				break
			}
		}
		if sameStruct {
			for i := range d.Upserts {
				u := d.Upserts[i]
				idx := indexByID[u.ID]
				u.Parent = prev.Nodes[idx].Parent
				prev.Nodes[idx] = u
			}
			if d.SetFocus {
				prev.Focus = d.Focus
			} else if prev.Focus != 0 {
				if _, ok := indexByID[prev.Focus]; !ok {
					prev.Focus = 0
				}
			}
			prev.Announcements = prev.Announcements[:0]
			prev.Alerts = prev.Alerts[:0]
			if len(d.Announcements) > 0 {
				prev.Announcements = append(prev.Announcements, d.Announcements...)
			}
			if len(d.Alerts) > 0 {
				prev.Alerts = append(prev.Alerts, d.Alerts...)
			}
			return prev, false
		}
	}

	out := prev
	if out == nil {
		out = &AccessTree{}
	}
	if d.Reset {
		clear(out.Nodes)
		out.Nodes = out.Nodes[:0]
		out.Focus = 0
	} else {
		for i := range out.Nodes {
			if out.Nodes[i].ParentID == 0 && out.Nodes[i].Parent >= 0 && out.Nodes[i].Parent < len(out.Nodes) {
				out.Nodes[i].ParentID = out.Nodes[out.Nodes[i].Parent].ID
			}
		}
	}
	out.Announcements = out.Announcements[:0]
	out.Alerts = out.Alerts[:0]

	if len(d.Removes) > 0 && len(out.Nodes) > 0 {
		removed := make(map[uint64]bool, len(d.Removes))
		for _, id := range d.Removes {
			removed[id] = true
		}
		changed := true
		for changed {
			changed = false
			for i := range out.Nodes {
				n := &out.Nodes[i]
				if !removed[n.ID] && n.ParentID != 0 && removed[n.ParentID] {
					removed[n.ID] = true
					changed = true
				}
			}
		}
		prevLen := len(out.Nodes)
		kept := out.Nodes[:0]
		for i := range out.Nodes {
			if !removed[out.Nodes[i].ID] {
				kept = append(kept, out.Nodes[i])
			}
		}
		clear(out.Nodes[len(kept):prevLen])
		out.Nodes = kept
	}
	if indexByID == nil {
		indexByID = make(map[uint64]int, len(out.Nodes)+len(d.Upserts))
	} else {
		clear(indexByID)
	}
	for i := range out.Nodes {
		indexByID[out.Nodes[i].ID] = i
	}
	for i := range d.Upserts {
		u := d.Upserts[i]
		if idx, ok := indexByID[u.ID]; ok {
			out.Nodes[idx] = u
		} else {
			indexByID[u.ID] = len(out.Nodes)
			out.Nodes = append(out.Nodes, u)
		}
	}
	d.finishApply(out, indexByID)
	return out, true
}

func (d *AccessDelta) applySmall(prev *AccessTree) (*AccessTree, bool) {
	out := AccessTree{
		Nodes: make([]AccessNode, len(prev.Nodes), len(prev.Nodes)+len(d.Upserts)),
		Focus: prev.Focus,
	}
	copy(out.Nodes, prev.Nodes)
	for i := range out.Nodes {
		if out.Nodes[i].ParentID == 0 && out.Nodes[i].Parent >= 0 && out.Nodes[i].Parent < len(prev.Nodes) {
			out.Nodes[i].ParentID = prev.Nodes[out.Nodes[i].Parent].ID
		}
	}
	findID := func(id uint64) int {
		for i := range out.Nodes {
			if out.Nodes[i].ID == id {
				return i
			}
		}
		return -1
	}
	var touchedBuf [8]int
	touched := touchedBuf[:0]
	for _, u := range d.Upserts {
		if idx := findID(u.ID); idx >= 0 {
			out.Nodes[idx] = u
			touched = append(touched, idx)
		} else {
			idx = len(out.Nodes)
			out.Nodes = append(out.Nodes, u)
			touched = append(touched, idx)
		}
	}
	for _, idx := range touched {
		pid := out.Nodes[idx].ParentID
		if pid == 0 {
			out.Nodes[idx].Parent = -1
			continue
		}
		pi := findID(pid)
		if pi >= idx {
			// Out-of-order parent requires topological sort; fall back to full path.
			return nil, false
		}
		out.Nodes[idx].Parent = pi
	}
	if d.SetFocus {
		out.Focus = d.Focus
	} else if out.Focus != 0 && findID(out.Focus) < 0 {
		out.Focus = 0
	}
	d.applyMetadata(&out)
	return &out, true
}

func (d *AccessDelta) finishApply(out *AccessTree, indexByID map[uint64]int) {
	// Resolve Parent indices and enforce parent-before-child ordering when needed.
	needsSort := len(d.Orders) > 0
	for i := range out.Nodes {
		pid := out.Nodes[i].ParentID
		if pid == 0 {
			out.Nodes[i].Parent = -1
			continue
		}
		if pi, ok := indexByID[pid]; ok {
			out.Nodes[i].Parent = pi
			if pi >= i {
				needsSort = true
			}
		} else {
			out.Nodes[i].Parent = -1
		}
	}
	if needsSort {
		children := make(map[uint64][]int)
		for i, n := range out.Nodes {
			children[n.ParentID] = append(children[n.ParentID], i)
		}
		for _, ord := range d.Orders {
			cur := children[ord.ParentID]
			if len(cur) <= 1 || len(ord.Children) == 0 {
				continue
			}
			reordered := make([]int, 0, len(cur))
			used := make([]bool, len(cur))
			for _, cid := range ord.Children {
				if idx, ok := indexByID[cid]; ok {
					for pos, curIdx := range cur {
						if curIdx == idx && !used[pos] {
							used[pos] = true
							reordered = append(reordered, idx)
							break
						}
					}
				}
			}
			for pos, curIdx := range cur {
				if !used[pos] {
					reordered = append(reordered, curIdx)
				}
			}
			children[ord.ParentID] = reordered
		}
		ordered := make([]AccessNode, 0, len(out.Nodes))
		seen := make([]bool, len(out.Nodes))
		var emit func(pid uint64)
		emit = func(pid uint64) {
			for _, idx := range children[pid] {
				if seen[idx] {
					continue
				}
				seen[idx] = true
				n := out.Nodes[idx]
				ordered = append(ordered, n)
				emit(n.ID)
			}
		}
		emit(0)
		for i, n := range out.Nodes {
			if n.Parent < 0 && !seen[i] {
				seen[i] = true
				ordered = append(ordered, n)
				emit(n.ID)
			}
		}
		if len(ordered) < len(out.Nodes) {
			// Break any disconnected ParentID cycles as top-level nodes.
			for i, n := range out.Nodes {
				if seen[i] {
					continue
				}
				seen[i] = true
				n.Parent = -1
				n.ParentID = 0
				ordered = append(ordered, n)
				emit(n.ID)
			}
		}
		out.Nodes = ordered
		clear(indexByID)
		for i, n := range out.Nodes {
			indexByID[n.ID] = i
		}
		for i := range out.Nodes {
			if out.Nodes[i].ParentID == 0 {
				out.Nodes[i].Parent = -1
				continue
			}
			if pi, ok := indexByID[out.Nodes[i].ParentID]; ok {
				if pi < i {
					out.Nodes[i].Parent = pi
				} else {
					out.Nodes[i].Parent = -1
					out.Nodes[i].ParentID = 0
				}
			} else {
				out.Nodes[i].Parent = -1
			}
		}
	}
	if d.SetFocus {
		out.Focus = d.Focus
	} else if _, ok := indexByID[out.Focus]; !ok {
		out.Focus = 0
	}
	d.applyMetadata(out)
}

func (d *AccessDelta) applyMetadata(out *AccessTree) {
	if len(d.Announcements) > 0 {
		out.Announcements = append([]string(nil), d.Announcements...)
	}
	if len(d.Alerts) > 0 {
		out.Alerts = append([]string(nil), d.Alerts...)
	}
}

// AccessNode is an element of an AccessTree.
// Fields are ordered to avoid unnecessary alignment padding.
type AccessNode struct {
	// Bounds is the element's visible box, in DIPs relative to the
	// surface.
	Bounds geom.RectF
	// Min, Max and Now are the range and the value of a slider or a
	// progress bar; Now is below Min for progress of unknown length. Step
	// is how far an increment moves the value, 0 for none.
	Min, Max, Now, Step float64
	// ID identifies the element from frame to frame.
	ID uint64
	// ParentID identifies the parent node by stable ID in AccessDelta updates
	// (0 for top-level nodes).
	ParentID uint64
	// Parent is the index of the parent node in AccessTree.Nodes, -1 for
	// the elements at the top.
	Parent int
	// Label names the element; Value is its value, as the text of a text
	// field, for elements that have one.
	Label, Value string
	// Placeholder is what a text field shows while empty.
	Placeholder string
	// Description tells more about the element than its name, as help
	// text read after it: a field's description and its error, or a
	// tooltip.
	Description string
	// TestID carries an optional stable automation/UI-testing identifier
	// (mapped to accessibilityIdentifier / UIA_AutomationId / atk_accessible_id).
	TestID string
	// KeyShortcuts are the keys that press or focus the element, as
	// ARIA's aria-keyshortcuts, written as the platform's menus write
	// them ("⌘K" on macOS, "Ctrl+K" elsewhere), separated by spaces.
	KeyShortcuts string
	// RoleDescription is what screen readers read for the element's role
	// in place of its own, as "carousel" for a group or "slide" for a tab
	// panel: ARIA's aria-roledescription. "" reads the role.
	RoleDescription string
	// Controls are the IDs of the nodes whose content or presence the
	// element controls, as the region a disclosure button opens: ARIA's
	// aria-controls.
	Controls []uint64
	// DescribedBy are the IDs of the nodes whose text describes the
	// element, as a hint below a field, which Description holds: ARIA's
	// aria-describedby. ErrorMessage are those of the nodes holding the
	// message of an element that is AccessInvalid, whose text Description
	// starts with: ARIA's aria-errormessage, given only while invalid.
	DescribedBy, ErrorMessage []uint64
	// View is the embedded view the node stands for, if any.
	View EmbeddedView
	// TextRuns are the formats of the runes of a text field's Value, as a
	// rich text editor's: runs in order, from rune Start to End, that
	// screen readers read as bold, italic, links and headings. Runes no
	// run holds take the text's default font. Empty for plain text.
	TextRuns []AccessTextRun
	// LineBoxes are where the lines of a text field's Value in view
	// show, as a code editor lays them out, in the order of the lines:
	// assistive technology finds where a range of the text is by them
	// (RangeBounds). Empty for a field that gives none, whose
	// Bounds then stand for any range.
	LineBoxes []AccessLineBox
	// SelStart and SelEnd are the selection of a text field, in runes.
	SelStart, SelEnd int
	// Level is how deep an item of a tree is, or the rank of a heading,
	// from 1; 0 for other nodes.
	Level int
	// PosInSet is the place of an item in its set, from 1, and SetSize
	// the size of the set, 0 when not given: a list's rows say which of
	// all they are, whether or not the others are built, and the list how
	// many rows it has.
	PosInSet, SetSize int
	// RowCount and ColCount are how many rows and columns a table, a grid
	// or a tree grid has, built or not, as ARIA's aria-rowcount and
	// aria-colcount; RowIndex and ColIndex are the place of a row or a
	// cell among them, from 1, header rows counted (aria-rowindex,
	// aria-colindex). 0 when the app gives none: a row's PosInSet and its
	// table's SetSize then tell its place, and the rows and cells built
	// the rest.
	RowCount, ColCount, RowIndex, ColIndex int
	// RowSpan and ColSpan are how many rows and columns of its table a
	// cell covers, as ARIA's aria-rowspan and aria-colspan: 0 for one.
	// The cell after one spanning columns in its row is in the column
	// after those it covers.
	RowSpan, ColSpan int
	States           AccessStates
	Role             AccessRole
	// Current says which item the element is the current one of, as the
	// page the user is on.
	Current AccessCurrent
	// AutoComplete says what the suggestions of a text field or a combo
	// box complete as the user types, as ARIA's aria-autocomplete.
	AutoComplete AccessAutoComplete
	// Actions are the actions the element takes in AccessAction events.
	Actions AccessActions
	// HasPopup is the kind of popup the element opens, as ARIA's
	// aria-haspopup.
	HasPopup AccessPopup
}

// Equal reports whether a and b have identical field and slice contents across
// all AccessNode fields.
func (a AccessNode) Equal(b AccessNode) bool {
	return a.ID == b.ID &&
		a.ParentID == b.ParentID &&
		a.Parent == b.Parent &&
		a.Bounds == b.Bounds &&
		a.Min == b.Min &&
		a.Max == b.Max &&
		a.Now == b.Now &&
		a.Step == b.Step &&
		a.Label == b.Label &&
		a.Value == b.Value &&
		a.Placeholder == b.Placeholder &&
		a.Description == b.Description &&
		a.TestID == b.TestID &&
		a.KeyShortcuts == b.KeyShortcuts &&
		a.RoleDescription == b.RoleDescription &&
		a.View == b.View &&
		a.Role == b.Role &&
		a.States == b.States &&
		a.Current == b.Current &&
		a.AutoComplete == b.AutoComplete &&
		a.Actions == b.Actions &&
		a.HasPopup == b.HasPopup &&
		a.SelStart == b.SelStart &&
		a.SelEnd == b.SelEnd &&
		a.Level == b.Level &&
		a.PosInSet == b.PosInSet &&
		a.SetSize == b.SetSize &&
		a.RowCount == b.RowCount &&
		a.ColCount == b.ColCount &&
		a.RowIndex == b.RowIndex &&
		a.ColIndex == b.ColIndex &&
		a.RowSpan == b.RowSpan &&
		a.ColSpan == b.ColSpan &&
		slices.Equal(a.Controls, b.Controls) &&
		slices.Equal(a.DescribedBy, b.DescribedBy) &&
		slices.Equal(a.ErrorMessage, b.ErrorMessage) &&
		slices.Equal(a.TextRuns, b.TextRuns) &&
		slices.Equal(a.LineBoxes, b.LineBoxes)
}
