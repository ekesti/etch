package ui

import (
	"cmp"
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/sys/input"
)

type Access struct {
	Role                                                     input.AccessRole
	Label, Value, Placeholder, Description, TestID           string
	KeyShortcuts, RoleDescription                            string
	States                                                   input.AccessStates
	Actions                                                  input.AccessActions
	Min, Max, Now, Step                                      float64
	SelStart, SelEnd, Level, PosInSet, SetSize               int
	RowCount, ColCount, RowIndex, ColIndex, RowSpan, ColSpan int
	TextRuns                                                 []input.AccessTextRun
	LineBoxes                                                []input.AccessLineBox
	Current                                                  input.AccessCurrent
	AutoComplete                                             input.AccessAutoComplete
	HasPopup                                                 input.AccessPopup
	Controls, DescribedBy, ErrorMessage                      []*Ref
	OnAction                                                 func(kind input.AccessActionKind, ev input.AccessActionEvent) bool
}

// AccessChild describes one virtual accessibility child supplied by an AccessProvider.
type AccessChild struct {
	Access Access
	Bounds geom.RectF
}

// AccessProvider supplies virtual accessibility children for custom widgets
// (such as editors or virtualized grids). Optional capabilities (like
// AccessFocusedProvider) are queried via side-interfaces so AccessProvider's
// core method set remains stable across 1.x.
type AccessProvider interface {
	AccessChildCount() int
	AccessChild(index int) AccessChild
	AccessAction(index int, action input.AccessActionKind, ev input.AccessActionEvent) bool
}

// AccessFocusedProvider is an optional side-interface implemented alongside
// AccessProvider to report which virtual child currently holds logical focus.
type AccessFocusedProvider interface{ AccessFocusedChild() (index int, ok bool) }

func virtualAccessID(hostID NodeID, index int) uint64 {
	return (uint64(hostID) << 32) | uint64(uint32(index)+1)
}
func decodeVirtualAccessID(id uint64) (NodeID, int, bool) {
	if id>>32 == 0 || uint32(id) == 0 {
		return 0, 0, false
	}
	return NodeID(id >> 32), int(uint32(id) - 1), true
}

func (c *Ctx) Announce(msg string)  { c.v.Announce(msg) }
func (v *Root) Announce(msg string) { v.sendAccessNotice(msg, false) }
func (c *Ctx) Alert(msg string)     { c.v.Alert(msg) }
func (v *Root) Alert(msg string)    { v.sendAccessNotice(msg, true) }

func (v *Root) sendAccessNotice(msg string, alert bool) {
	if v == nil || v.detached.Load() || v.surf == nil || !v.surf.AccessibilityOn() || msg == "" {
		return
	}
	if alert {
		v.surf.Alert(msg)
	} else {
		v.surf.Announce(msg)
	}
	v.surf.RequestWake()
}

func (v *Root) resolveAccessRefs(refs, extra []*Ref) []uint64 {
	var out []uint64
	for _, group := range [2][]*Ref{refs, extra} {
		for _, r := range group {
			if r != nil && r.v.Load() == v {
				if nid := r.nodeID(); nid != 0 && v.isNodeVisibleInTree(nid) && !slices.Contains(out, uint64(nid)) {
					out = append(out, uint64(nid))
				}
			}
		}
	}
	return out
}

func accessSemanticEqual(a, b Access) bool {
	return a.Role == b.Role &&
		a.Label == b.Label &&
		a.Value == b.Value &&
		a.Placeholder == b.Placeholder &&
		a.Description == b.Description &&
		a.TestID == b.TestID &&
		a.KeyShortcuts == b.KeyShortcuts &&
		a.RoleDescription == b.RoleDescription &&
		a.States == b.States &&
		a.Actions == b.Actions &&
		a.Min == b.Min && a.Max == b.Max && a.Now == b.Now && a.Step == b.Step &&
		a.SelStart == b.SelStart && a.SelEnd == b.SelEnd &&
		a.Level == b.Level && a.PosInSet == b.PosInSet && a.SetSize == b.SetSize &&
		a.RowCount == b.RowCount && a.ColCount == b.ColCount &&
		a.RowIndex == b.RowIndex && a.ColIndex == b.ColIndex &&
		a.RowSpan == b.RowSpan && a.ColSpan == b.ColSpan &&
		a.Current == b.Current && a.AutoComplete == b.AutoComplete && a.HasPopup == b.HasPopup &&
		slices.Equal(a.TextRuns, b.TextRuns) &&
		slices.Equal(a.LineBoxes, b.LineBoxes) &&
		slices.Equal(a.Controls, b.Controls) &&
		slices.Equal(a.DescribedBy, b.DescribedBy) &&
		slices.Equal(a.ErrorMessage, b.ErrorMessage)
}

// isAccessEmitNode reports whether id has explicit or implicit accessibility
// semantics. Evaluated strictly under AccessibilityOn so non-AT frames never
// pay nodeFlagAccess penalties on retained leaves or spacers (MT-26).
func (v *Root) isAccessEmitNode(id NodeID, hdr *nodeHeader) bool {
	if hdr.Flags&nodeFlagAccess != 0 {
		return true
	}
	if hdr.SparseMask&(sparseAccess|sparseAccessRel|sparseTextInput|sparseNativeView) != 0 {
		return true
	}
	if hdr.SparseMask&sparseAccessProvider != 0 && v.accessProviders[id] != nil {
		return true
	}
	if hdr.SparseMask&sparseTestID != 0 && v.testIDs[id] != "" {
		return true
	}
	if hdr.Kind == nodeText {
		return textStringOf(v, id) != ""
	}
	if hdr.HitFlags&uint16(hit.FlagFocusable) != 0 && v.isNodeFocusable(id) {
		return true
	}
	if hdr.InteractIdx != 0 {
		if in := v.interactSlot(hdr.InteractIdx); in != nil {
			if in.onClick != nil || (in.hasInput && in.input.OnClick != nil) || (in.hasFocusNode && v.isNodeFocusable(id)) {
				return true
			}
		}
	}
	return false
}

// resolvedAccessFocusID returns the focused accessibility node ID, resolving
// optional AccessFocusedProvider virtual child focus when implemented.
func (v *Root) resolvedAccessFocusID() uint64 {
	fid := v.focusedID()
	if fid == 0 {
		return 0
	}
	if prov, ok := v.accessProviders[fid]; ok && prov != nil {
		if fp, okFP := prov.(AccessFocusedProvider); okFP {
			if idx, hasFocus := fp.AccessFocusedChild(); hasFocus && idx >= 0 && idx < prov.AccessChildCount() {
				return virtualAccessID(fid, idx)
			}
		}
	}
	return uint64(fid)
}

// syncAccessFocusToSurface commits a lightweight focus-only SceneTxn when
// AccessibilityOn is active and focus changed outside a full build/emit pass,
// keeping AccessTree().FocusID and OS AT bridges synced without L2 rebuild churn.
func (v *Root) syncAccessFocusToSurface() {
	if v == nil || v.surf == nil || !v.surf.AccessibilityOn() || !v.hasEmittedOnce || v.inScopeBuild || v.inRebuildFrame {
		return
	}
	axFocus := v.resolvedAccessFocusID()
	if meta := v.surf.ActiveMeta(); meta != nil && meta.AccessFocus == axFocus {
		return
	}
	txn := v.surf.BeginScene()
	v.snapGen++
	txn.Gen = v.snapGen
	txn.LayoutWidth = float32(v.lastEmitVP.W)
	txn.LayoutHeight = float32(v.lastEmitVP.H)
	txn.Scale = v.lastEmitScale
	txn.ClearColor = v.lastEmitClear
	txn.Opaque = v.lastEmitOpaque
	txn.HasAccessFocus = true
	txn.AccessFocus = axFocus
	txn.HasExplicitDamage = true
	txn.FullDamage = true
	v.surf.CommitScene(txn)
	v.surf.RequestWake()
}

func (v *Root) buildAccessNode(id NodeID, bounds geom.RectF) (osinput.AccessNode, bool) {
	if v == nil || v.surf == nil || !v.surf.AccessibilityOn() || !v.nodeAlive(id) || !v.isNodeVisibleInTree(id) {
		return osinput.AccessNode{}, false
	}
	a, hasAccess := v.accesses[id]
	prov, hasProv := v.accessProviders[id]
	rel, hasRel := v.accessRels[id]
	testID, in := v.testIDs[id], v.nodeInteractIf(id)
	_, hasTI := v.textInputs[id]
	_, nvResolved := v.nativeViewForNode(id)
	focusable := v.isNodeFocusable(id)
	hasClick := in != nil && (in.onClick != nil || (in.hasInput && in.input.OnClick != nil))
	var textLabel string
	if v.hdr(id).Kind == nodeText {
		textLabel = textStringOf(v, id)
	}
	if !hasAccess && !(hasProv && prov != nil) && !focusable && !hasClick && !hasTI && nvResolved == nil && textLabel == "" && testID == "" && !hasRel {
		return osinput.AccessNode{}, false
	}
	var parentAX NodeID
	for p := v.hdr(id).Parent; p != 0 && v.nodeAlive(p); p = v.hdr(p).Parent {
		if ph := v.hdr(p); v.isAccessEmitNode(p, ph) {
			parentAX = p
			break
		}
	}
	an := osinput.AccessNode{ID: uint64(id), ParentID: uint64(parentAX), Parent: -1, Bounds: bounds, View: nvResolved}
	if hasAccess {
		an.Role, an.Label, an.Value, an.Placeholder = a.Role, a.Label, a.Value, a.Placeholder
		an.Description, an.TestID, an.KeyShortcuts, an.RoleDescription = a.Description, a.TestID, a.KeyShortcuts, a.RoleDescription
		an.States, an.Actions, an.Min, an.Max, an.Now, an.Step = a.States, a.Actions, a.Min, a.Max, a.Now, a.Step
		an.SelStart, an.SelEnd, an.TextRuns, an.LineBoxes = a.SelStart, a.SelEnd, a.TextRuns, a.LineBoxes
		an.Level, an.PosInSet, an.SetSize = a.Level, a.PosInSet, a.SetSize
		an.RowCount, an.ColCount, an.RowIndex, an.ColIndex, an.RowSpan, an.ColSpan = a.RowCount, a.ColCount, a.RowIndex, a.ColIndex, a.RowSpan, a.ColSpan
		an.Current, an.AutoComplete, an.HasPopup = a.Current, a.AutoComplete, a.HasPopup
	}
	if hasAccess || hasRel {
		an.Controls, an.DescribedBy, an.ErrorMessage = v.resolveAccessRefs(a.Controls, rel.controls), v.resolveAccessRefs(a.DescribedBy, rel.describedBy), v.resolveAccessRefs(a.ErrorMessage, rel.errorMessage)
	}
	if hasRel && rel.invalid {
		an.States |= input.AccessInvalid
	}
	an.TestID = cmp.Or(an.TestID, testID)
	if an.Label == "" && textLabel != "" {
		an.Label = textLabel
		if an.Role == 0 {
			an.Role = input.RoleText
		}
	}
	if !hasAccess && an.Role == 0 {
		switch {
		case hasTI:
			an.Role = input.RoleTextField
		case hasClick:
			an.Role = input.RoleButton
		default:
			an.Role = input.RoleGroup
		}
	}
	if v.isNodeDisabled(id) {
		an.States |= input.AccessDisabled
	}
	if focusable {
		an.States, an.Actions = an.States|input.AccessFocusable, an.Actions|input.ActionFocus
	}
	if hasClick && !v.isNodeDisabled(id) {
		an.Actions |= input.ActionPress
	}
	return an, true
}

// emitVirtualAccessChildren emits virtual children AFTER their parent node has been
// added to the encoder so AccessTree preserves strict topological parent-before-child
// ordering (restoring AccessDelta.applySmall fast path) and projects initial bounds
// through the host's live transform matrix xf.
func (v *Root) emitVirtualAccessChildren(id NodeID, local, bounds geom.RectF, xf scene.TransformGPU, hasXF bool) {
	if v == nil || v.enc == nil {
		return
	}
	prov, hasProv := v.accessProviders[id]
	if !hasProv || prov == nil {
		return
	}
	for i, cnt := 0, prov.AccessChildCount(); i < cnt; i++ {
		ch := prov.AccessChild(i)
		ca := ch.Access
		localCN := geom.RectF{
			X: ch.Bounds.X + local.X,
			Y: ch.Bounds.Y + local.Y,
			W: ch.Bounds.W,
			H: ch.Bounds.H,
		}
		cnBounds := geom.RectF{
			X: ch.Bounds.X + bounds.X,
			Y: ch.Bounds.Y + bounds.Y,
			W: ch.Bounds.W,
			H: ch.Bounds.H,
		}
		if hasXF {
			if pr, okP := scene.ProjectRectH(xf, localCN); okP {
				cnBounds = pr
			}
		}
		cn := osinput.AccessNode{
			ID: virtualAccessID(id, i), ParentID: uint64(id), Parent: -1,
			Bounds: cnBounds,
			Role:   ca.Role, Label: ca.Label, Value: ca.Value, Placeholder: ca.Placeholder,
			Description: ca.Description, TestID: ca.TestID, KeyShortcuts: ca.KeyShortcuts, RoleDescription: ca.RoleDescription,
			States: ca.States, Actions: ca.Actions, Min: ca.Min, Max: ca.Max, Now: ca.Now, Step: ca.Step,
			SelStart: ca.SelStart, SelEnd: ca.SelEnd, TextRuns: ca.TextRuns, LineBoxes: ca.LineBoxes,
			Level: ca.Level, PosInSet: ca.PosInSet, SetSize: ca.SetSize,
			RowCount: ca.RowCount, ColCount: ca.ColCount, RowIndex: ca.RowIndex, ColIndex: ca.ColIndex, RowSpan: ca.RowSpan, ColSpan: ca.ColSpan,
			Current: ca.Current, AutoComplete: ca.AutoComplete, HasPopup: ca.HasPopup,
		}
		v.enc.AddAccessNodeAt(cn, localCN)
	}
}

func (v *Root) handleAccessAction(ev osinput.SurfaceEvent) bool {
	topModal := v.topModalPortal()
	accessOn := v.surf != nil && v.surf.AccessibilityOn()
	allowed := func(id NodeID) bool {
		if !v.nodeAlive(id) || !v.isNodeVisibleInTree(id) || v.hasExitingAncestor(id) {
			return false
		}
		if accessOn && v.hasEmittedOnce {
			if emGen, ok := v.accessEmittedGen[id]; !ok || emGen != v.hdr(id).Gen {
				return false
			}
		}
		return topModal == nil || v.isDescendantOrEqual(id, topModal.node) || v.isInModalExemptPortal(id)
	}
	aev := input.AccessActionEvent{Text: ev.Text, From: ev.From, To: ev.To}
	if hostID, idx, isVirt := decodeVirtualAccessID(ev.ID); isVirt {
		prov, ok := v.accessProviders[hostID]
		return allowed(hostID) && ok && prov != nil && idx >= 0 && idx < prov.AccessChildCount() && prov.AccessAction(idx, ev.Action, aev)
	}
	if ev.ID == 0 || ev.ID > math.MaxUint32 {
		return false
	}
	id := NodeID(ev.ID)
	if !allowed(id) {
		return false
	}
	if a, ok := v.accesses[id]; ok && a.OnAction != nil && a.OnAction(ev.Action, aev) {
		return true
	}
	switch ev.Action {
	case input.AccessFocus:
		return v.setFocusedNode(id, FocusOpts{}, true)
	case input.AccessScrollIntoView:
		v.execScrollIntoViewID(id, ScrollIntoOpts{Margin: EdgeAll(8)})
		return true
	case input.AccessPress:
		if !v.isNodeDisabled(id) {
			clickEv := ev
			clickEv.Kind = osinput.PointerUp
			handled, _ := v.dispatchInputPath(id, clickEv, true)
			return handled
		}
	}
	return false
}
