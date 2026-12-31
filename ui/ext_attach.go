package ui

import (
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/sys/input"
)

type extOpKind uint8

const (
	extOpCustom extOpKind = iota
	extOpInput
	extOpOnClick
	extOpOnPointerDown
	extOpOnPointerZoom
	extOpOnHover
	extOpOnKeyDown
	extOpOnOutsidePress
	extOpOnFocus
	extOpOnBlur
	extOpCursor
	extOpHitSlop
	extOpHitFlag
	extOpFocusable
	extOpPassThroughSubtree
	extOpTabIndex
	extOpFocus
	extOpDisabled
	extOpDragSource
	extOpDropTarget
	extOpTextInput
	extOpAccess
	extOpUpdateAccess
	extOpAccessVirtual
	extOpAddAccessRel
	extOpSetInvalid
	extOpTestID
	extOpRef
	extOpOnLayout
	extOpSize
	extOpW
	extOpH
	extOpPad
	extOpPadStart
	extOpPadEnd
	extOpRowColGap
	extOpAlign
	extOpCross
	extOpJustify
	extOpAlignSelf
	extOpAlignContent
	extOpMinW
	extOpMinH
	extOpMaxW
	extOpMaxH
	extOpAspect
	extOpShrink
	extOpGridPlacement
	extOpSpan
	extOpCollapsed
	extOpDir
	extOpPos
	extOpAbsolute
	extOpInset
	extOpInsetBit
	extOpBgBrush
	extOpColor
	extOpOpacity
	extOpCorners
	extOpCornerStyle
	extOpBorder
	extOpShadow
	extOpClip
	extOpIsolate
	extOpZOrder
	extOpTranslate
	extOpTranslateX
	extOpTranslateY
	extOpScaleXY
	extOpRotate
	extOpTransformOrigin
	extOpTransform3D
	extOpBindOpacity
	extOpBindRadius
	extOpBindBorderWidth
	extOpBindBorderOpacity
	extOpBindShadowOpacity
	extOpBindTranslateX
	extOpBindTranslateY
	extOpBindScale
	extOpBindScaleX
	extOpBindScaleY
	extOpBindRotate
	extOpBindWidth
	extOpBindHeight
	extOpInteractive
)

type extOp struct {
	kind extOpKind
	b    bool
	i    int
	i2   int
	i3   int
	i4   int
	u    uint32
	u2   uint32
	f0   float32
	f1   float32
	f2   float32
	f3   float32
	sz   Size
	sz2  Size
	edge Edge
	col  Color
	ch   Channel
	str  string
	ref  *Ref
	refs []*Ref
	fn   any
}

type extScopeLane struct {
	scope scopeID
	gen   uint32
	ops   []extOp
}

type extOwnerBase struct {
	flags           uint32
	hitFlags        uint16
	zorder          int32
	clipMode        ClipMode
	cornerStyle     CornerStyle
	cursor          input.Cursor
	dir             Dir
	sty             layoutStyle
	vis             visualFacet
	hitSlop         [4]float32
	hasHitSlop      bool
	hasInteract     bool
	interact        interactNodeState
	sparseMask      uint32
	hasOutsidePress bool
	outsidePress    func(*InputEvent)
	hasOnLayout     bool
	onLayout        func(geom.RectF, geom.RectF)
	hasAccess       bool
	access          Access
	hasAccessProv   bool
	accessProv      AccessProvider
	hasTestID       bool
	testID          string
	hasAccessRel    bool
	accessRel       accessRelNode
	hasBorder       bool
	border          Border
	hasBrush        bool
	brush           Brush
	hasShadow       bool
	shadows         []Shadow
	hasColorBind    bool
	colorBind       colorBindNode
	hasFilter       bool
	filter          filterNodeState
	hasDragSource   bool
	dragSource      DragSource
	hasDropTarget   bool
	dropTarget      DropTarget
	hasTextInput    bool
	textInput       TextInputOpts
	hasAnim         bool
	anim            animNodeSpec
	hasMaterial     bool
	material        Material
	hasTransform    bool
	transform       transformNodeState
	hasLastInter    bool
	lastInter       lastInteractiveEntry
}

type extNodeAttach struct {
	ownerBase  extOwnerBase
	hasBase    bool
	deferDirty uint16
	lanes      []extScopeLane
}

type extTargetSnap struct {
	sty              layoutStyle
	vis              visualFacet
	colorBind        colorBindNode
	flags            uint32
	hitFlags         uint16
	zorder           int32
	clipMode         ClipMode
	cornerStyle      CornerStyle
	cursor           input.Cursor
	dir              Dir
	hitSlop          [4]float32
	hasHitSlop       bool
	sparseMask       uint32
	hadInteract      bool
	hasTabIndex      bool
	tabIndex         int
	hasFocusNode     bool
	focusDisabled    bool
	focusTrap        bool
	focusCapture     bool
	focusRestore     bool
	hasInteractive   bool
	interactiveHash  uint64
	sparseVisHash    uint64
	sparseBorderHash uint64
	accessHash       uint64
	dropTargetHash   uint64
	testID           string
}

type extTargetEntry struct {
	node     liveNode
	used     bool
	hasSnap  bool
	deferred bool
	preSnap  extTargetSnap
	ownerSeq uint64
}

func (v *Root) isScopeAncestor(anc, desc scopeID) bool {
	for cur := desc; cur != 0 && int(cur) < len(v.scopes); cur = v.scopes[cur].parent {
		if cur == anc {
			return true
		}
	}
	return false
}

func (v *Root) isExtTarget(id NodeID) bool {
	if v == nil || !v.inScopeBuild || v.replayingExt || v.ctx.curScope == 0 {
		return false
	}
	owner := v.hdr(id).Scope
	if owner == 0 || owner == v.ctx.curScope {
		return false
	}
	if int(owner) < len(v.scopes) && (v.scopes[owner].building || v.isScopeAncestor(owner, v.ctx.curScope)) {
		return false
	}
	return true
}

// isExtDirtyDeferred reports whether id's layout/emit/focus dirtying is deferred
// to markExtTargetDiff (or reusedChecks) during an external-attachment rebuild or
// lane replay, avoiding L2 dirty storms on unchanged parent rebuilds over skipped Memos.
func (v *Root) isExtDirtyDeferred(id NodeID) bool {
	if v == nil || (!v.deferringExtReplay && v.extDeferDirtyDepth == 0) {
		return false
	}
	if v.deferringExtReplay {
		return true
	}
	if ea := v.extAttaches[id]; ea != nil && ea.deferDirty > 0 {
		return true
	}
	return false
}

func (v *Root) withExtSuppress(fn func()) {
	prev := v.replayingExt
	v.replayingExt = true
	fn()
	v.replayingExt = prev
}

func hashExtVisual(h uint64, vis Visual) uint64 {
	h = fnvMixU32(h, uint32(vis.mask))
	h = fnvMixColor(fnvMixColor(h, vis.bg), vis.fg)
	h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(h, vis.opacity), vis.scaleX), vis.scaleY), vis.tx), vis.ty)
	h = hashBorder(vis.border) ^ fnvMixU64(h, 0x9e3779b97f4a7c15)
	if vis.hasOutSpring {
		h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixByte(h, 1), float32(vis.outSpring.Stiffness)), float32(vis.outSpring.Damping)), float32(vis.outSpring.Mass))
	}
	return h
}

func hashExtInteractive(spec Interactive) uint64 {
	h := fnvMixF32(fnvMixF32(fnvMixF32(fnvMixByte(fnvOffset64, byte(spec.Source)), float32(spec.Spring.Stiffness)), float32(spec.Spring.Damping)), float32(spec.Spring.Mass))
	h = hashExtVisual(h, spec.Hover)
	h = hashExtVisual(h, spec.Press)
	h = hashExtVisual(h, spec.Focus)
	return h
}

func hashExtRefs(h uint64, refs []*Ref) uint64 {
	h = fnvMixU32(h, uint32(len(refs)))
	for _, r := range refs {
		if r == nil {
			h = fnvMixU64(h, 0)
		} else {
			h = fnvMixU64(h, r.bound.Load())
		}
	}
	return h
}

func (v *Root) hashExtAccessState(id NodeID, mask uint32) uint64 {
	h := fnvOffset64
	if mask&sparseAccess != 0 {
		if a, ok := v.accesses[id]; ok {
			h = fnvMixByte(h, 1)
			h = fnvMixU32(h, uint32(a.Role))
			h = fnvMixStr(fnvMixStr(fnvMixStr(fnvMixStr(fnvMixStr(h, a.Label), a.Value), a.Placeholder), a.Description), a.TestID)
			h = fnvMixStr(fnvMixStr(h, a.KeyShortcuts), a.RoleDescription)
			h = fnvMixU64(fnvMixU64(h, uint64(a.States)), uint64(a.Actions))
			h = fnvMixF32(fnvMixF32(fnvMixF32(fnvMixF32(h, float32(a.Min)), float32(a.Max)), float32(a.Now)), float32(a.Step))
			h = fnvMixU32(fnvMixU32(fnvMixU32(fnvMixU32(fnvMixU32(h, uint32(a.SelStart)), uint32(a.SelEnd)), uint32(a.Level)), uint32(a.PosInSet)), uint32(a.SetSize))
			h = fnvMixU32(fnvMixU32(fnvMixU32(fnvMixU32(fnvMixU32(fnvMixU32(h, uint32(a.RowCount)), uint32(a.ColCount)), uint32(a.RowIndex)), uint32(a.ColIndex)), uint32(a.RowSpan)), uint32(a.ColSpan))
			h = fnvMixByte(fnvMixByte(fnvMixByte(h, byte(a.Current)), byte(a.AutoComplete)), byte(a.HasPopup))
			h = hashExtRefs(hashExtRefs(hashExtRefs(h, a.Controls), a.DescribedBy), a.ErrorMessage)
			h = fnvMixU32(fnvMixU32(h, uint32(len(a.TextRuns))), uint32(len(a.LineBoxes)))
		}
	}
	if mask&sparseAccessRel != 0 {
		if r, ok := v.accessRels[id]; ok {
			h = fnvMixByte(h, 2)
			if r.invalid {
				h = fnvMixByte(h, 1)
			} else {
				h = fnvMixByte(h, 0)
			}
			h = hashExtRefs(hashExtRefs(hashExtRefs(h, r.controls), r.describedBy), r.errorMessage)
		}
	}
	if mask&sparseAccessProvider != 0 {
		if p := v.accessProviders[id]; p != nil {
			h = fnvMixU32(fnvMixByte(h, 3), uint32(p.AccessChildCount()))
		}
	}
	return h
}

func (v *Root) snapExtTarget(id NodeID) extTargetSnap {
	hdr := v.hdr(id)
	box := v.box(id)
	mask := hdr.SparseMask &^ sparseZOrderParent
	snap := extTargetSnap{
		sty:         *v.sty(id),
		vis:         *v.vis(id),
		flags:       hdr.Flags &^ nodeFlagsPersistent,
		hitFlags:    hdr.HitFlags,
		zorder:      hdr.ZOrder,
		clipMode:    hdr.ClipMode,
		cornerStyle: hdr.CornerStyle,
		cursor:      hdr.Cursor,
		dir:         hdr.Dir,
		hitSlop:     box.HitSlop,
		hasHitSlop:  box.HasHitSlop,
		sparseMask:  mask,
		hadInteract: hdr.InteractIdx != 0,
	}
	if mask&sparseColorBind != 0 {
		snap.colorBind = v.colorBinds[id]
	}
	if mask&sparseVisualCheckMask != 0 {
		snap.sparseVisHash = v.hashSparseVisuals(id, mask)
	}
	if mask&sparseBorder != 0 {
		snap.sparseBorderHash = hashBorder(v.borderOf(id))
	}
	if mask&(sparseAccess|sparseAccessRel|sparseAccessProvider) != 0 {
		snap.accessHash = v.hashExtAccessState(id, mask)
	}
	if mask&sparseTestID != 0 {
		snap.testID = v.testIDs[id]
	}
	if mask&sparseDropTarget != 0 {
		if dt, ok := v.dropTargets[id]; ok {
			h := fnvMixU32(fnvOffset64, uint32(len(dt.AcceptFormats)))
			for _, f := range dt.AcceptFormats {
				h = fnvMixStr(h, string(f))
			}
			snap.dropTargetHash = h
		}
	}
	if in := v.nodeInteractIf(id); in != nil {
		snap.hasTabIndex = in.hasTabIndex
		snap.tabIndex = in.tabIndex
		if in.hasFocusNode {
			snap.hasFocusNode = true
			snap.focusDisabled = in.focusNode.Disabled
			snap.focusTrap = in.focusNode.Trap
			snap.focusCapture = in.focusNode.CaptureShortcuts
			snap.focusRestore = in.focusNode.RestoreFocus
		}
		if in.hasInteractive {
			snap.hasInteractive = true
			snap.interactiveHash = hashExtInteractive(in.interactive)
		}
	}
	return snap
}

func (v *Root) captureExtOwnerBase(id NodeID) extOwnerBase {
	hdr := v.hdr(id)
	box := v.box(id)
	mask := hdr.SparseMask &^ sparseZOrderParent
	base := extOwnerBase{
		flags:       hdr.Flags &^ nodeFlagsPersistent,
		hitFlags:    hdr.HitFlags,
		zorder:      hdr.ZOrder,
		clipMode:    hdr.ClipMode,
		cornerStyle: hdr.CornerStyle,
		cursor:      hdr.Cursor,
		dir:         hdr.Dir,
		sty:         *v.sty(id),
		vis:         *v.vis(id),
		hitSlop:     box.HitSlop,
		hasHitSlop:  box.HasHitSlop,
		sparseMask:  mask,
	}
	if in := v.nodeInteractIf(id); in != nil {
		base.hasInteract = true
		base.interact = *in
	}
	if hdr.HitFlags&hitFlagOutsidePress != 0 {
		if fn, ok := v.outsidePress[id]; ok {
			base.hasOutsidePress = true
			base.outsidePress = fn
		}
	}
	if mask&sparseOnLayout != 0 {
		if fn, ok := v.onLayouts[id]; ok {
			base.hasOnLayout = true
			base.onLayout = fn
		}
	}
	if mask&sparseAccess != 0 {
		if a, ok := v.accesses[id]; ok {
			base.hasAccess = true
			base.access = a
		}
	}
	if mask&sparseAccessProvider != 0 {
		if p, ok := v.accessProviders[id]; ok {
			base.hasAccessProv = true
			base.accessProv = p
		}
	}
	if mask&sparseTestID != 0 {
		if tid, ok := v.testIDs[id]; ok {
			base.hasTestID = true
			base.testID = tid
		}
	}
	if mask&sparseAccessRel != 0 {
		if r, ok := v.accessRels[id]; ok {
			base.hasAccessRel = true
			base.accessRel = accessRelNode{
				controls:     slices.Clone(r.controls),
				describedBy:  slices.Clone(r.describedBy),
				errorMessage: slices.Clone(r.errorMessage),
				invalid:      r.invalid,
			}
		}
	}
	if mask&sparseBorder != 0 {
		if b, ok := v.borders[id]; ok && b != nil {
			base.hasBorder = true
			base.border = *b
		}
	}
	if mask&sparseBrush != 0 {
		if b, ok := v.brushes[id]; ok {
			base.hasBrush = true
			base.brush = b
		}
	}
	if mask&sparseShadow != 0 {
		if sh, ok := v.shadows[id]; ok {
			base.hasShadow = true
			base.shadows = slices.Clone(sh)
		}
	}
	if mask&sparseColorBind != 0 {
		if cb, ok := v.colorBinds[id]; ok {
			base.hasColorBind = true
			base.colorBind = cb
		}
	}
	if mask&sparseFilter != 0 {
		if f, ok := v.filters[id]; ok {
			base.hasFilter = true
			base.filter = filterNodeState{
				filters:  slices.Clone(f.filters),
				backdrop: slices.Clone(f.backdrop),
			}
		}
	}
	if mask&sparseDragSource != 0 {
		if ds, ok := v.dragSources[id]; ok {
			base.hasDragSource = true
			base.dragSource = ds
		}
	}
	if mask&sparseDropTarget != 0 {
		if dt, ok := v.dropTargets[id]; ok {
			base.hasDropTarget = true
			base.dropTarget = dt
		}
	}
	if mask&sparseTextInput != 0 {
		if ti, ok := v.textInputs[id]; ok {
			base.hasTextInput = true
			base.textInput = ti
		}
	}
	if mask&sparseAnim != 0 {
		if an, ok := v.anims[id]; ok {
			base.hasAnim = true
			base.anim = an
		}
	}
	if mask&sparseMaterial != 0 {
		if mat, ok := v.materials[id]; ok {
			base.hasMaterial = true
			base.material = mat
		}
	}
	if mask&sparseTransform != 0 {
		if tr := v.transforms[id]; tr != nil {
			base.hasTransform = true
			base.transform = *tr
		}
	}
	if idx := hdr.InteractIdx; idx != 0 {
		if in := v.interactSlot(idx); in.lastInteractiveGen != 0 {
			base.hasLastInter = true
			base.lastInter = lastInteractiveEntry{gen: in.lastInteractiveGen, spec: in.interactive}
		}
	}
	return base
}

func (v *Root) restoreExtOwnerBase(id NodeID, base *extOwnerBase) {
	hdr := v.hdr(id)
	if hdr.ZOrder != base.zorder {
		v.setNodeZOrder(id, base.zorder)
	}
	curSparse := hdr.SparseMask &^ sparseZOrderParent
	if extra := curSparse &^ base.sparseMask; extra != 0 {
		v.clearSparseBits(id, extra)
	}
	hdr.Flags = (hdr.Flags & nodeFlagsPersistent) | (base.flags &^ nodeFlagsPersistent)
	hdr.HitFlags = base.hitFlags
	hdr.ClipMode = base.clipMode
	hdr.CornerStyle = base.cornerStyle
	hdr.Cursor = base.cursor
	hdr.Dir = base.dir
	hdr.SparseMask = (hdr.SparseMask & sparseZOrderParent) | base.sparseMask
	*v.sty(id) = base.sty
	*v.vis(id) = base.vis
	box := v.box(id)
	box.HitSlop = base.hitSlop
	box.HasHitSlop = base.hasHitSlop

	if base.hasInteract {
		if hdr.InteractIdx != 0 {
			v.resetInteractForReuse(id)
		}
		in := v.ensureInteract(id)
		*in = base.interact
		if in.hasFocusNode && in.focusNode.CaptureShortcuts {
			v.shortcutCapCount++
			addSparseNodeID(&v.shortcutCaptureNodes, id)
		}
		if in.hasInput && in.input.OnLayoutHover != nil {
			v.layoutHoverCount++
			addSparseNodeID(&v.layoutHoverNodes, id)
		}
		if in.hasInput && (in.input.OnPointerZoom != nil || in.input.OnCapture != nil) {
			v.pointerZoomCount++
		}
	} else if hdr.InteractIdx != 0 {
		v.freeInteract(id)
	}

	if base.hasOutsidePress {
		setSparse(&v.outsidePress, id, base.outsidePress)
		hdr.Flags |= nodeFlagHasAux
	} else {
		delSparse(v.outsidePress, id)
	}
	if base.hasOnLayout {
		setSparse(&v.onLayouts, id, base.onLayout)
	}
	if base.hasAccess {
		setSparse(&v.accesses, id, base.access)
	}
	if base.hasAccessProv {
		setSparse(&v.accessProviders, id, base.accessProv)
	}
	if base.hasTestID {
		setSparse(&v.testIDs, id, base.testID)
	}
	if base.hasAccessRel {
		setSparse(&v.accessRels, id, accessRelNode{
			controls:     slices.Clone(base.accessRel.controls),
			describedBy:  slices.Clone(base.accessRel.describedBy),
			errorMessage: slices.Clone(base.accessRel.errorMessage),
			invalid:      base.accessRel.invalid,
		})
	}
	if base.hasBorder {
		v.setNodeBorder(id, base.border)
	}
	if base.hasBrush {
		setSparse(&v.brushes, id, base.brush)
	}
	if base.hasShadow {
		setSparse(&v.shadows, id, slices.Clone(base.shadows))
	}
	if base.hasColorBind {
		setSparse(&v.colorBinds, id, base.colorBind)
	}
	if base.hasFilter {
		setSparse(&v.filters, id, filterNodeState{
			filters:  slices.Clone(base.filter.filters),
			backdrop: slices.Clone(base.filter.backdrop),
		})
	}
	if base.hasDragSource {
		setSparse(&v.dragSources, id, base.dragSource)
	}
	if base.hasDropTarget {
		setSparse(&v.dropTargets, id, base.dropTarget)
	}
	if base.hasTextInput {
		setSparse(&v.textInputs, id, base.textInput)
	}
	if base.hasAnim {
		setSparse(&v.anims, id, base.anim)
	}
	if base.hasMaterial {
		setSparse(&v.materials, id, base.material)
	}
	if base.hasTransform {
		tr := v.ensureTransform(id)
		*tr = base.transform
	}
	if base.hasLastInter {
		in := v.ensureInteract(id)
		in.lastInteractiveGen = base.lastInter.gen
		if !in.hasInteractive {
			in.interactive = base.lastInter.spec
		}
	} else if idx := hdr.InteractIdx; idx != 0 {
		v.interactSlot(idx).lastInteractiveGen = 0
	}
}

func (v *Root) recordExtOp(id NodeID, op extOp) {
	if !v.isExtTarget(id) {
		return
	}
	scID := v.ctx.curScope
	if int(scID) >= len(v.scopes) || !v.scopes[scID].alive {
		return
	}
	scGen := v.scopes[scID].gen
	if v.extAttaches == nil {
		v.extAttaches = make(map[NodeID]*extNodeAttach, 8)
	}
	ea := v.extAttaches[id]
	if ea == nil {
		ea = &extNodeAttach{
			ownerBase: v.captureExtOwnerBase(id),
			hasBase:   true,
		}
		v.extAttaches[id] = ea
		v.hdr(id).Flags |= nodeFlagHasAux
	} else if !ea.hasBase {
		ea.ownerBase = v.captureExtOwnerBase(id)
		ea.hasBase = true
	}

	laneIdx := -1
	for i := range ea.lanes {
		if ea.lanes[i].scope == scID {
			laneIdx = i
			ea.lanes[i].gen = scGen
			break
		}
	}
	if laneIdx < 0 {
		laneIdx = len(ea.lanes)
		ea.lanes = append(ea.lanes, extScopeLane{scope: scID, gen: scGen})
	}
	ea.lanes[laneIdx].ops = append(ea.lanes[laneIdx].ops, op)

	ss := &v.scopes[scID]
	target := v.liveHandle(id)
	found := false
	for i := range ss.extTargets {
		if ss.extTargets[i].node == target {
			ss.extTargets[i].used = true
			found = true
			break
		}
	}
	if !found {
		ss.extTargets = append(ss.extTargets, extTargetEntry{
			node:     target,
			used:     true,
			ownerSeq: v.frameSeq,
		})
	}
}

func (v *Root) replayExtOp(h Node, op extOp) {
	switch op.kind {
	case extOpCustom:
		if fn, ok := op.fn.(func(Node)); ok && fn != nil {
			fn(h)
		}
	case extOpInput:
		if inp, ok := op.fn.(Input); ok {
			h.Input(inp)
		}
	case extOpOnClick:
		if fn, ok := op.fn.(func(*InputEvent)); ok {
			h.OnClick(fn)
		}
	case extOpOnPointerDown:
		if fn, ok := op.fn.(func(*InputEvent)); ok {
			h.OnPointerDown(fn)
		}
	case extOpOnPointerZoom:
		if fn, ok := op.fn.(func(*InputEvent)); ok {
			h.OnPointerZoom(fn)
		}
	case extOpOnHover:
		if fn, ok := op.fn.(func(bool)); ok {
			h.OnHover(fn)
		}
	case extOpOnKeyDown:
		if fn, ok := op.fn.(func(*InputEvent)); ok {
			h.OnKeyDown(fn)
		}
	case extOpOnOutsidePress:
		if fn, ok := op.fn.(func(*InputEvent)); ok {
			h.OnOutsidePress(fn)
		}
	case extOpOnFocus:
		if fn, ok := op.fn.(func(bool)); ok {
			h.OnFocus(fn)
		}
	case extOpOnBlur:
		if fn, ok := op.fn.(func()); ok {
			h.OnBlur(fn)
		}
	case extOpCursor:
		h.Cursor(input.Cursor(op.u))
	case extOpHitSlop:
		h.HitSlop(op.edge)
	case extOpHitFlag:
		h.setHitFlag(hit.NodeFlags(op.u))
	case extOpFocusable:
		h.Focusable()
	case extOpPassThroughSubtree:
		h.PassThroughSubtree(op.b)
	case extOpTabIndex:
		h.TabIndex(op.i)
	case extOpFocus:
		if fn, ok := op.fn.(FocusNode); ok {
			h.Focus(fn)
		}
	case extOpDisabled:
		if op.b {
			h.c.v.hdr(h.id).Flags |= nodeFlagDisabled
		} else {
			h.c.v.hdr(h.id).Flags &^= nodeFlagDisabled
		}
		h.c.v.markFocusNode(h.id)
		h.c.v.markSemanticEmitDirty(h.id)
	case extOpDragSource:
		if ds, ok := op.fn.(DragSource); ok {
			h.DragSource(ds)
		}
	case extOpDropTarget:
		if dt, ok := op.fn.(DropTarget); ok {
			h.DropTarget(dt)
		}
	case extOpTextInput:
		if ti, ok := op.fn.(TextInputOpts); ok {
			h.TextInput(ti)
		}
	case extOpAccess:
		if a, ok := op.fn.(Access); ok {
			h.Access(a)
		}
	case extOpUpdateAccess:
		if fn, ok := op.fn.(func(*Access)); ok {
			h.UpdateAccess(fn)
		}
	case extOpAccessVirtual:
		if p, ok := op.fn.(AccessProvider); ok {
			h.AccessVirtual(p)
		}
	case extOpAddAccessRel:
		h.addAccessRel(op.i, op.refs)
	case extOpSetInvalid:
		h.SetInvalid(op.b)
	case extOpTestID:
		h.TestID(op.str)
	case extOpRef:
		h.Ref(op.ref)
	case extOpOnLayout:
		if fn, ok := op.fn.(func(geom.RectF, geom.RectF)); ok {
			h.OnLayout(fn)
		}
	case extOpSize:
		h.Size(op.sz, op.sz2)
	case extOpW:
		h.W(op.sz)
	case extOpH:
		h.H(op.sz)
	case extOpPad:
		h.Pad(op.edge)
	case extOpPadStart:
		h.PadStart(op.f0)
	case extOpPadEnd:
		h.PadEnd(op.f0)
	case extOpRowColGap:
		h.RowColGap(op.f0, op.f1)
	case extOpAlign:
		h.Align(Align(op.u), Align(op.u2))
	case extOpCross:
		h.Cross(Align(op.u))
	case extOpJustify:
		h.Justify(Align(op.u))
	case extOpAlignSelf:
		h.AlignSelf(Align(op.u))
	case extOpAlignContent:
		h.AlignContent(Align(op.u))
	case extOpMinW:
		h.MinW(op.sz)
	case extOpMinH:
		h.MinH(op.sz)
	case extOpMaxW:
		h.MaxW(op.sz)
	case extOpMaxH:
		h.MaxH(op.sz)
	case extOpAspect:
		h.Aspect(op.f0)
	case extOpShrink:
		h.Shrink(op.f0)
	case extOpGridPlacement:
		h.GridPlacement(op.i, op.i2, op.i3, op.i4)
	case extOpSpan:
		h.Span(op.i, op.i2)
	case extOpCollapsed:
		h.Collapsed()
	case extOpDir:
		h.Dir(Dir(op.u))
	case extOpPos:
		h.Pos(op.f0, op.f1)
	case extOpAbsolute:
		h.Absolute()
	case extOpInset:
		h.Inset(op.edge)
	case extOpInsetBit:
		h.setInsetBit(uint8(op.u), op.f0)
	case extOpBgBrush:
		if br, ok := op.fn.(Brush); ok {
			h.BgBrush(br)
		}
	case extOpColor:
		h.setColorFacet(op.col, op.b)
	case extOpOpacity:
		h.Opacity(op.f0)
	case extOpCorners:
		h.Corners(op.f0, op.f1, op.f2, op.f3)
	case extOpCornerStyle:
		h.CornerStyle(CornerStyle(op.u))
	case extOpBorder:
		if brd, ok := op.fn.(Border); ok {
			h.Border(brd)
		}
	case extOpShadow:
		if sh, ok := op.fn.([]Shadow); ok {
			h.Shadow(sh...)
		}
	case extOpClip:
		h.Clip(ClipMode(op.u))
	case extOpIsolate:
		h.Isolate(BlendMode(op.u))
	case extOpZOrder:
		h.ZOrder(int32(op.i))
	case extOpTranslate:
		h.Translate(op.f0, op.f1)
	case extOpTranslateX:
		h.TranslateX(op.f0)
	case extOpTranslateY:
		h.TranslateY(op.f0)
	case extOpScaleXY:
		h.ScaleXY(op.f0, op.f1)
	case extOpRotate:
		h.Rotate(op.f0)
	case extOpTransformOrigin:
		h.TransformOrigin(op.f0, op.f1)
	case extOpTransform3D:
		if m, ok := op.fn.([16]float32); ok {
			h.Transform3D(m)
		}
	case extOpBindOpacity:
		h.Bind().Opacity(op.ch)
	case extOpBindRadius:
		h.Bind().Radius(op.ch)
	case extOpBindBorderWidth:
		h.Bind().BorderWidth(op.ch)
	case extOpBindBorderOpacity:
		h.Bind().BorderOpacity(op.ch)
	case extOpBindShadowOpacity:
		h.Bind().ShadowOpacity(op.ch)
	case extOpBindTranslateX:
		h.Bind().TranslateX(op.ch)
	case extOpBindTranslateY:
		h.Bind().TranslateY(op.ch)
	case extOpBindScale:
		h.Bind().Scale(op.ch)
	case extOpBindScaleX:
		h.Bind().ScaleX(op.ch)
	case extOpBindScaleY:
		h.Bind().ScaleY(op.ch)
	case extOpBindRotate:
		h.Bind().Rotate(op.ch)
	case extOpBindWidth:
		h.Bind().Width(op.ch)
	case extOpBindHeight:
		h.Bind().Height(op.ch)
	case extOpInteractive:
		if spec, ok := op.fn.(Interactive); ok {
			h.Interactive(spec)
		}
	}
}

func (v *Root) replayExtLanes(id NodeID, ea *extNodeAttach) {
	if ea == nil || len(ea.lanes) == 0 || !v.nodeAlive(id) {
		return
	}
	h := Node{c: &v.ctx, id: id, gen: v.hdr(id).Gen}
	prev := v.replayingExt
	prevDefer := v.deferringExtReplay
	v.replayingExt = true
	v.deferringExtReplay = true
	out := ea.lanes[:0]
	for i := range ea.lanes {
		lane := ea.lanes[i]
		if !v.scopeAliveGen(lane.scope, lane.gen) {
			clear(lane.ops)
			continue
		}
		for _, op := range lane.ops {
			v.replayExtOp(h, op)
		}
		out = append(out, lane)
	}
	if len(out) < len(ea.lanes) {
		clear(ea.lanes[len(out):])
	}
	ea.lanes = out
	v.replayingExt = prev
	v.deferringExtReplay = prevDefer
}

func (v *Root) markExtTargetDiff(id NodeID, pre extTargetSnap) {
	if !v.hasEmittedOnce || !v.nodeAlive(id) {
		return
	}
	cur := v.snapExtTarget(id)
	if cur == pre {
		return
	}
	const layoutFlagMask = nodeFlagCollapsed | nodeFlagFloat | nodeFlagExplicitPos | nodeFlagPortal | nodeFlagAnchor
	borderChanged := cur.vis.HasBorder != pre.vis.HasBorder || cur.sparseBorderHash != pre.sparseBorderHash
	if cur.sty != pre.sty || cur.dir != pre.dir ||
		(cur.flags&layoutFlagMask) != (pre.flags&layoutFlagMask) ||
		borderChanged {
		v.markNodeDirty(id, nodeDirtyLayout)
		if v.hdr(id).FirstChild != 0 && (cur.sty.GapRow != pre.sty.GapRow || cur.sty.GapCol != pre.sty.GapCol ||
			cur.sty.CrossAlign != pre.sty.CrossAlign || cur.sty.HasCustom != pre.sty.HasCustom || cur.dir != pre.dir) {
			v.invalidateChildScopeCaches(id)
		}
	}
	v.markNodeDirty(id, nodeDirtySubtreeEmit)
	v.hitOrderDirty = true
	focusChanged := cur.flags != pre.flags || cur.hitFlags != pre.hitFlags || cur.zorder != pre.zorder ||
		cur.hadInteract != pre.hadInteract || cur.hasTabIndex != pre.hasTabIndex || cur.tabIndex != pre.tabIndex ||
		cur.hasFocusNode != pre.hasFocusNode || cur.focusDisabled != pre.focusDisabled ||
		cur.focusTrap != pre.focusTrap || cur.focusCapture != pre.focusCapture || cur.focusRestore != pre.focusRestore
	if focusChanged {
		v.markFocusNode(id)
	}
	if cur.flags != pre.flags || cur.zorder != pre.zorder {
		v.orderEmitDirty = true
		if cur.flags != pre.flags && len(v.portals) > 0 {
			v.portalStackDirty = true
		}
	}
}

// beginScopeExtAttach clears scID's previous external-attachment lanes before scID
// rebuilds, restoring ownerBase + remaining live lanes on each target so skipped
// Memo children never accumulate duplicated chained handlers or stale removals.
func (v *Root) beginScopeExtAttach(scID scopeID) {
	if v == nil || int(scID) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[scID]
	if len(ss.extTargets) == 0 {
		return
	}
	for i := range ss.extTargets {
		t := &ss.extTargets[i]
		t.used = false
		t.hasSnap = false
		t.deferred = false
		id := v.liveID(t.node)
		if id == 0 {
			continue
		}
		ea := v.extAttaches[id]
		if ea == nil {
			continue
		}
		t.preSnap = v.snapExtTarget(id)
		t.hasSnap = true
		t.deferred = true
		t.ownerSeq = v.frameSeq
		ea.deferDirty++
		v.extDeferDirtyDepth++
		cleared := false
		for j := range ea.lanes {
			if ea.lanes[j].scope == scID {
				if len(ea.lanes[j].ops) > 0 {
					clear(ea.lanes[j].ops)
					ea.lanes[j].ops = ea.lanes[j].ops[:0]
					cleared = true
				}
				break
			}
		}
		if cleared && ea.hasBase {
			v.restoreExtOwnerBase(id, &ea.ownerBase)
			v.replayExtLanes(id, ea)
		}
	}
}

// endScopeExtAttach sweeps any targets scID stopped attaching to, enforces canonical
// lane replay order when multiple external scopes target the same node, and diffs
// layout/emit/focus dirtying for skipped Memo targets.
func (v *Root) endScopeExtAttach(scID scopeID) {
	if v == nil || int(scID) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[scID]
	if len(ss.extTargets) == 0 {
		return
	}
	out := ss.extTargets[:0]
	for i := range ss.extTargets {
		t := ss.extTargets[i]
		id := v.liveID(t.node)
		var ea *extNodeAttach
		if id != 0 {
			ea = v.extAttaches[id]
		}
		releaseDefer := func() {
			if t.deferred {
				t.deferred = false
				if v.extDeferDirtyDepth > 0 {
					v.extDeferDirtyDepth--
				}
				if ea != nil && ea.deferDirty > 0 {
					ea.deferDirty--
				}
			}
		}
		if id == 0 {
			releaseDefer()
			continue
		}
		if !t.used {
			if ea != nil {
				for j := range ea.lanes {
					if ea.lanes[j].scope == scID {
						clear(ea.lanes[j].ops)
						ea.lanes = slices.Delete(ea.lanes, j, j+1)
						break
					}
				}
				if len(ea.lanes) == 0 {
					delete(v.extAttaches, id)
				}
			}
			releaseDefer()
			if t.hasSnap && (ea == nil || ea.deferDirty == 0) {
				v.markExtTargetDiff(id, t.preSnap)
			}
			continue
		}
		if ea != nil && ea.hasBase {
			// If another non-empty external lane sits after scID, replay all lanes in
			// canonical order so outer modifiers never silently swap ahead of inner ones.
			needOrderReplay := false
			foundSelf := false
			for j := range ea.lanes {
				if ea.lanes[j].scope == scID {
					foundSelf = true
					continue
				}
				if foundSelf && len(ea.lanes[j].ops) > 0 {
					needOrderReplay = true
					break
				}
			}
			if needOrderReplay {
				v.restoreExtOwnerBase(id, &ea.ownerBase)
				v.replayExtLanes(id, ea)
			}
		}
		releaseDefer()
		if t.hasSnap && (ea == nil || ea.deferDirty == 0) {
			v.markExtTargetDiff(id, t.preSnap)
		}
		out = append(out, t)
	}
	if len(out) < len(ss.extTargets) {
		clear(ss.extTargets[len(out):])
	}
	ss.extTargets = out
}

// cleanupScopeExtAttach removes all external attachments owned by scID when scID
// unmounts, restoring ownerBase + remaining lanes on any surviving target nodes.
func (v *Root) cleanupScopeExtAttach(scID scopeID) {
	if v == nil || int(scID) >= len(v.scopes) {
		return
	}
	ss := &v.scopes[scID]
	if len(ss.extTargets) == 0 {
		return
	}
	for i := range ss.extTargets {
		id := v.liveID(ss.extTargets[i].node)
		if id == 0 {
			continue
		}
		ea := v.extAttaches[id]
		if ea == nil {
			continue
		}
		removed := false
		for j := range ea.lanes {
			if ea.lanes[j].scope == scID {
				clear(ea.lanes[j].ops)
				ea.lanes = slices.Delete(ea.lanes, j, j+1)
				removed = true
				break
			}
		}
		if !removed {
			continue
		}
		ownerSc := v.hdr(id).Scope
		ownerAlive := ownerSc == 0 || (int(ownerSc) < len(v.scopes) && v.scopes[ownerSc].alive && !v.scopes[ownerSc].unmounting)
		if ownerAlive && ea.hasBase {
			pre := v.snapExtTarget(id)
			v.restoreExtOwnerBase(id, &ea.ownerBase)
			v.replayExtLanes(id, ea)
			v.markExtTargetDiff(id, pre)
		}
		if len(ea.lanes) == 0 {
			delete(v.extAttaches, id)
		}
	}
	clear(ss.extTargets)
	ss.extTargets = nil
}
